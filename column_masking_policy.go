package task

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant    = errors.New("tenant must not be blank")
	ErrInvalidRule      = errors.New("masking rule is invalid")
	ErrInvalidMode      = errors.New("masking mode is not supported")
	ErrInvalidSchema    = errors.New("schema definition is invalid")
	ErrDuplicateColumn  = errors.New("column is declared twice")
	ErrUnknownColumn    = errors.New("column has no schema entry")
	ErrUnknownSubject   = errors.New("subject is not mapped to a role")
	ErrInvalidPurpose   = errors.New("purpose must not be blank")
	ErrPurposeDenied    = errors.New("subject has no registered purpose")
	ErrInvalidException = errors.New("exception request is invalid")
	ErrColumnRejected   = errors.New("column is rejected for this result set")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Masking modes, plus the allow marker used when a column stays untouched.
const (
	MaskAllow   = "allow"
	MaskFull    = "full"
	MaskPartial = "partial"
	MaskBucket  = "bucket"
	MaskNull    = "null"
	MaskReject  = "reject"
)

const (
	KindText   = "text"
	KindNumber = "number"
)

// PolicyConfig maps subjects to roles, fixes the grouping cardinality ceiling
// and the fallback mode for columns without any rule.
type PolicyConfig struct {
	Roles       map[string]string
	MaxGroups   int
	DefaultMode string
}

// Rule describes who may see a column raw and how it is masked otherwise.
type Rule struct {
	Column   string
	Roles    []string
	Purposes []string
	Mode     string
	Bucket   int
}

// Column is one projected column; GroupBy and Cardinality drive the
// aggregation leakage check.
type Column struct {
	Name        string
	Kind        string
	GroupBy     bool
	Cardinality int
}

// Schema is the table shape a plan is compiled against.
type Schema struct {
	Table   string
	Columns []Column
}

// Plan is the compiled rule set for one schema.
type Plan struct {
	Table string
	Order []string
	Rules map[string]Rule
}

// MaskSpec is the decision for one column.
type MaskSpec struct {
	Column string
	Mode   string
	Bucket int
	Reason string
}

// Masking is the full decision for one projection.
type Masking struct {
	Table string
	Specs []MaskSpec
}

// Row is one result row keyed by column name.
type Row struct {
	Values map[string]string
}

// Trace explains one column decision.
type Trace struct {
	Column  string
	Role    string
	Purpose string
	Masked  bool
	Mode    string
	Reason  string
}

// Report is the outcome of checking a view definition.
type Report struct {
	View    string
	Checked int
	Leaks   []string
}

// Counters summarises policy activity.
type Counters struct {
	Loads      int
	Decisions  int
	Masked     int
	Allowed    int
	Exceptions int
}
var validModes = map[string]bool{
	MaskFull:    true,
	MaskPartial: true,
	MaskBucket:  true,
	MaskNull:    true,
}

// modeSeverity ranks masking modes so conflicts resolve to the strictest one.
var modeSeverity = map[string]int{
	MaskPartial: 1,
	MaskBucket:  2,
	MaskNull:    3,
	MaskFull:    4,
	MaskReject:  5,
}

type exception struct {
	Subject string
	Column  string
	Reason  string
	Expires time.Time
}

type ColumnMaskingPolicy struct {
	mu         sync.Mutex
	cfg        PolicyConfig
	now        time.Time
	hasNow     bool
	tenant     string
	rules      map[string][]Rule
	purposes   map[string]map[string]bool
	exceptions []exception
	plan       *Plan
	planCols   map[string]bool
	counters   Counters
}

func NewColumnMaskingPolicy(cfg PolicyConfig) *ColumnMaskingPolicy {
	return &ColumnMaskingPolicy{
		cfg:      cfg,
		rules:    map[string][]Rule{},
		purposes: map[string]map[string]bool{},
	}
}

func (p *ColumnMaskingPolicy) SetNow(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = now
	p.hasNow = true
}

func (p *ColumnMaskingPolicy) clock() time.Time {
	if p.hasNow {
		return p.now
	}
	return time.Now()
}

func validateRule(r Rule) error {
	if strings.TrimSpace(r.Column) == "" {
		return ErrInvalidRule
	}
	if !validModes[r.Mode] {
		return ErrInvalidMode
	}
	if r.Mode == MaskBucket && r.Bucket <= 0 {
		return ErrInvalidRule
	}
	return nil
}

func (p *ColumnMaskingPolicy) Load(tenant string, rules []Rule) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	fresh := make(map[string][]Rule, len(rules))
	for _, r := range rules {
		if err := validateRule(r); err != nil {
			return err
		}
		fresh[r.Column] = append(fresh[r.Column], r)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tenant = tenant
	p.rules = fresh
	p.counters.Loads++
	return nil
}

func strictest(rules []Rule) Rule {
	best := rules[0]
	for _, r := range rules[1:] {
		bs, rs := modeSeverity[best.Mode], modeSeverity[r.Mode]
		if rs > bs || (rs == bs && r.Mode == MaskBucket && r.Bucket > best.Bucket) {
			best = r
		}
	}
	return best
}

func (p *ColumnMaskingPolicy) Compile(schema Schema) (Plan, error) {
	if strings.TrimSpace(schema.Table) == "" || len(schema.Columns) == 0 {
		return Plan{}, ErrInvalidSchema
	}
	seen := make(map[string]bool, len(schema.Columns))
	order := make([]string, 0, len(schema.Columns))
	for _, c := range schema.Columns {
		if c.Kind != KindText && c.Kind != KindNumber {
			return Plan{}, ErrInvalidSchema
		}
		if seen[c.Name] {
			return Plan{}, ErrDuplicateColumn
		}
		seen[c.Name] = true
		order = append(order, c.Name)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	compiled := make(map[string]Rule, len(p.rules))
	for col, rs := range p.rules {
		if !seen[col] {
			return Plan{}, ErrUnknownColumn
		}
		compiled[col] = strictest(rs)
	}
	plan := Plan{Table: schema.Table, Order: order, Rules: compiled}
	p.plan = &plan
	p.planCols = seen
	return plan, nil
}

func (p *ColumnMaskingPolicy) knownColumnLocked(name string) bool {
	if _, ok := p.rules[name]; ok {
		return true
	}
	if p.planCols != nil {
		return p.planCols[name]
	}
	return false
}

func (p *ColumnMaskingPolicy) exceptionActiveLocked(subject, col string) bool {
	now := p.clock()
	for _, e := range p.exceptions {
		if e.Subject == subject && e.Column == col && now.Before(e.Expires) {
			return true
		}
	}
	return false
}

func ruleMatches(r Rule, role, purpose string) bool {
	roleOK, purposeOK := false, false
	for _, x := range r.Roles {
		if x == role {
			roleOK = true
			break
		}
	}
	for _, x := range r.Purposes {
		if x == purpose {
			purposeOK = true
			break
		}
	}
	return roleOK && purposeOK
}

func (p *ColumnMaskingPolicy) decideColumnLocked(subject, role, purpose, col string) MaskSpec {
	if p.exceptionActiveLocked(subject, col) {
		return MaskSpec{Column: col, Mode: MaskAllow, Reason: "active exception"}
	}
	rs, ok := p.rules[col]
	if !ok {
		mode := p.cfg.DefaultMode
		if mode == "" {
			mode = MaskFull
		}
		return MaskSpec{Column: col, Mode: mode, Reason: "no rule configured, default masking applies"}
	}
	for _, r := range rs {
		if ruleMatches(r, role, purpose) {
			return MaskSpec{Column: col, Mode: MaskAllow, Reason: "role and purpose permitted"}
		}
	}
	best := strictest(rs)
	return MaskSpec{
		Column: col,
		Mode:   best.Mode,
		Bucket: best.Bucket,
		Reason: "role " + role + " or purpose " + purpose + " not permitted to see raw values",
	}
}

func (p *ColumnMaskingPolicy) Decide(subject, purpose string, cols []Column) (Masking, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	role, ok := p.cfg.Roles[subject]
	if !ok {
		return Masking{}, ErrUnknownSubject
	}
	if strings.TrimSpace(purpose) == "" {
		return Masking{}, ErrInvalidPurpose
	}
	if !p.purposes[subject][purpose] {
		return Masking{}, ErrPurposeDenied
	}
	groupProduct := 1
	for _, c := range cols {
		if c.GroupBy {
			card := c.Cardinality
			if card < 1 {
				card = 1
			}
			groupProduct *= card
		}
	}
	overLimit := p.cfg.MaxGroups > 0 && groupProduct > p.cfg.MaxGroups
	m := Masking{Specs: make([]MaskSpec, 0, len(cols))}
	if p.plan != nil {
		m.Table = p.plan.Table
	}
	for _, c := range cols {
		if strings.TrimSpace(c.Name) == "" || (p.planCols != nil && !p.planCols[c.Name]) {
			return Masking{}, ErrUnknownColumn
		}
		spec := p.decideColumnLocked(subject, role, purpose, c.Name)
		if overLimit && !c.GroupBy && spec.Mode != MaskAllow {
			spec = MaskSpec{Column: c.Name, Mode: MaskReject, Reason: "grouping cardinality exceeds configured ceiling"}
		}
		if spec.Mode == MaskAllow {
			p.counters.Allowed++
		} else {
			p.counters.Masked++
		}
		m.Specs = append(m.Specs, spec)
	}
	p.counters.Decisions++
	return m, nil
}

func maskFull() string { return "****" }

func maskPartial(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return maskFull()
	}
	return string(r[:2]) + "***" + string(r[len(r)-2:])
}

func maskBucket(v string, width int) string {
	if width <= 0 {
		return maskFull()
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return maskFull()
	}
	floored := math.Floor(f/float64(width)) * float64(width)
	if floored == math.Trunc(floored) {
		return strconv.FormatInt(int64(floored), 10)
	}
	return strconv.FormatFloat(floored, 'f', -1, 64)
}

func (p *ColumnMaskingPolicy) Apply(rows []Row, m Masking) ([]Row, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, spec := range m.Specs {
		if spec.Mode == MaskReject {
			return nil, ErrColumnRejected
		}
	}
	out := make([]Row, len(rows))
	for i, row := range rows {
		copied := make(map[string]string, len(row.Values))
		for k, v := range row.Values {
			copied[k] = v
		}
		for _, spec := range m.Specs {
			v, ok := copied[spec.Column]
			if !ok {
				continue
			}
			switch spec.Mode {
			case MaskFull:
				copied[spec.Column] = maskFull()
			case MaskPartial:
				copied[spec.Column] = maskPartial(v)
			case MaskBucket:
				copied[spec.Column] = maskBucket(v, spec.Bucket)
			case MaskNull:
				copied[spec.Column] = ""
			}
		}
		out[i] = Row{Values: copied}
	}
	return out, nil
}

func (p *ColumnMaskingPolicy) Explain(subject, purpose, col string) (Trace, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	role, ok := p.cfg.Roles[subject]
	if !ok {
		return Trace{}, ErrUnknownSubject
	}
	if !p.knownColumnLocked(col) {
		return Trace{}, ErrUnknownColumn
	}
	spec := p.decideColumnLocked(subject, role, purpose, col)
	return Trace{
		Column:  col,
		Role:    role,
		Purpose: purpose,
		Masked:  spec.Mode != MaskAllow,
		Mode:    spec.Mode,
		Reason:  spec.Reason,
	}, nil
}

func (p *ColumnMaskingPolicy) SetPurpose(subject, purpose string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.cfg.Roles[subject]; !ok {
		return ErrUnknownSubject
	}
	if strings.TrimSpace(purpose) == "" {
		return ErrInvalidPurpose
	}
	if p.purposes[subject] == nil {
		p.purposes[subject] = map[string]bool{}
	}
	p.purposes[subject][purpose] = true
	return nil
}

func (p *ColumnMaskingPolicy) AddException(subject, col, reason string, ttl time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.cfg.Roles[subject]; !ok {
		return ErrUnknownSubject
	}
	if strings.TrimSpace(col) == "" || strings.TrimSpace(reason) == "" || ttl <= 0 {
		return ErrInvalidException
	}
	p.exceptions = append(p.exceptions, exception{
		Subject: subject,
		Column:  col,
		Reason:  reason,
		Expires: p.clock().Add(ttl),
	})
	p.counters.Exceptions++
	return nil
}

func (p *ColumnMaskingPolicy) Verify(view string) (Report, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.plan == nil {
		return Report{}, ErrInvalidSchema
	}
	report := Report{View: view}
	for _, item := range strings.Split(view, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		source := item
		if idx := strings.Index(item, "="); idx >= 0 {
			source = strings.TrimSpace(item[idx+1:])
		}
		if !p.planCols[source] {
			return Report{}, ErrUnknownColumn
		}
		report.Checked++
		leak := true
		for _, r := range p.rules[source] {
			if len(r.Roles) > 0 && len(r.Purposes) > 0 {
				leak = false
				break
			}
		}
		if leak {
			report.Leaks = append(report.Leaks, source)
		}
	}
	return report, nil
}

func (p *ColumnMaskingPolicy) Stats() (Counters, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counters, nil
}

type snapshotPayload struct {
	Tenant     string              `json:"tenant"`
	Rules      map[string][]Rule   `json:"rules"`
	Purposes   map[string][]string `json:"purposes"`
	Exceptions []exception         `json:"exceptions"`
	Plan       *Plan               `json:"plan"`
	PlanCols   []string            `json:"plan_cols"`
	Counters   Counters            `json:"counters"`
}

func (p *ColumnMaskingPolicy) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	payload := snapshotPayload{
		Tenant:     p.tenant,
		Rules:      p.rules,
		Exceptions: p.exceptions,
		Plan:       p.plan,
		Counters:   p.counters,
		Purposes:   map[string][]string{},
	}
	for subject, set := range p.purposes {
		for purpose := range set {
			payload.Purposes[subject] = append(payload.Purposes[subject], purpose)
		}
	}
	for col := range p.planCols {
		payload.PlanCols = append(payload.PlanCols, col)
	}
	return json.Marshal(payload)
}

func (p *ColumnMaskingPolicy) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	rules := payload.Rules
	if rules == nil {
		rules = map[string][]Rule{}
	}
	for _, rs := range rules {
		for _, r := range rs {
			if err := validateRule(r); err != nil {
				return ErrBadSnapshot
			}
		}
	}
	purposes := map[string]map[string]bool{}
	for subject, list := range payload.Purposes {
		if purposes[subject] == nil {
			purposes[subject] = map[string]bool{}
		}
		for _, purpose := range list {
			purposes[subject][purpose] = true
		}
	}
	var planCols map[string]bool
	if payload.Plan != nil {
		planCols = map[string]bool{}
		for _, col := range payload.PlanCols {
			planCols[col] = true
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tenant = payload.Tenant
	p.rules = rules
	p.purposes = purposes
	p.exceptions = payload.Exceptions
	p.plan = payload.Plan
	p.planCols = planCols
	p.counters = payload.Counters
	return nil
}
