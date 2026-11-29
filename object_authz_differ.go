package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidOptions   = errors.New("invalid differ options")
	ErrMissingTransport = errors.New("response transport is not configured")
	ErrInvalidIdentity  = errors.New("invalid identity registration")
	ErrInvalidObject    = errors.New("invalid object template")
	ErrUnknownIdentity  = errors.New("identity is not registered")
	ErrInvalidRule      = errors.New("invalid noise rule")
	ErrEmptyPlan        = errors.New("probe plan is empty")
	ErrFailedRecord     = errors.New("record carries a failed probe")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Comparison kinds reported by Compare.
const (
	CompareIdentical  = "identical"
	CompareFieldLeak  = "field_leak"
	CompareStatusDiff = "status_diff"
	CompareShapeDiff  = "shape_diff"
)

// Verdict values reported by Classify.
const (
	VerdictExposed = "exposed"
	VerdictNormal  = "normal_share"
	VerdictUnknown = "unknown"
)

// Action names used by plans and probes.
const (
	ActionRead  = "read"
	ActionWrite = "write"
)

// Expected reachability labels attached to probes.
const (
	ExpectAllowed = "allowed"
	ExpectDenied  = "denied"
	ExpectUnknown = "unknown"
)

// Session is one independent identity session used for replay.
type Session struct {
	SessionID  string
	Credential string
	Region     string
}

// Object is one object template the matrix is generated from.
type Object struct {
	ID       string
	Path     string
	Method   string
	Owner    string
	Priority int
	Regions  []string
}

// Probe is one cell of the detection matrix.
type Probe struct {
	ObjectID string
	Identity string
	Action   string
	Region   string
	Expected string
	Priority int
}

// Request is the controlled replay request handed to the transport.
type Request struct {
	ObjectID  string
	Identity  string
	SessionID string
	Action    string
	Method    string
	Path      string
	Region    string
}

// Response is one captured reply.
type Response struct {
	Status    int
	Length    int
	Shape     string
	Fields    map[string]string
	Exists    bool
	RequestID string
	ServerAt  string
	Region    string
}

// Transport sends one request and returns the captured response.
type Transport interface {
	Do(req Request) (Response, error)
}

// Record is the normalized observation of one probe.
type Record struct {
	ObjectID string
	Identity string
	Action   string
	Region   string
	Status   int
	Length   int
	Shape    string
	Fields   map[string]string
	Exists   bool
	Failed   bool
	Detail   string
}

// Comparison is the difference between a baseline and a probe record.
type Comparison struct {
	Kind              string
	ObjectID          string
	Identity          string
	Region            string
	FieldOnly         []string
	Structural        bool
	ExistenceEvidence bool
	Detail            string
}

// Conclusion is the three state judgement of one probe cell.
type Conclusion struct {
	ObjectID string
	Identity string
	Region   string
	Verdict  string
	Reason   string
	Evidence []string
}

// NoiseRule marks one response field as a dynamic value to normalize away.
type NoiseRule struct {
	Field       string
	Kind        string
	Replacement string
}

// Options configures one differ instance.
type Options struct {
	MaxProbes     int
	DefaultRegion string
}

// Coverage reports how much of the planned matrix was actually executed.
type Coverage struct {
	Planned   int
	Executed  int
	Truncated int
	Uncovered []string
}

// ObjectAuthzDiffer replays object requests under several identities and
// compares the captured responses.
type ObjectAuthzDiffer struct {
	mu            sync.RWMutex
	maxProbes     int
	defaultRegion string
	transport     Transport
	identities    map[string]Session
	identityOrder []string
	objects       map[string]Object
	objectOrder   []string
	rules         []NoiseRule
	conclusions   map[string]Conclusion
	planned       int
	executed      int
	truncated     int
	uncovered     []string
	plan          []Probe
	nextProbe     int
	executedCells map[string]bool
	generation    uint64
}

// NewObjectAuthzDiffer validates the options and returns an empty differ.
func NewObjectAuthzDiffer(opts Options) (*ObjectAuthzDiffer, error) {
	if opts.MaxProbes <= 0 {
		return nil, ErrInvalidOptions
	}
	return &ObjectAuthzDiffer{
		maxProbes:     opts.MaxProbes,
		defaultRegion: opts.DefaultRegion,
		identities:    make(map[string]Session),
		objects:       make(map[string]Object),
		conclusions:   make(map[string]Conclusion),
		plan:          []Probe{},
		uncovered:     []string{},
		executedCells: make(map[string]bool),
	}, nil
}

// SetTransport installs the transport used by Execute.
func (d *ObjectAuthzDiffer) SetTransport(t Transport) error {
	if t == nil {
		return ErrMissingTransport
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.transport = t
	return nil
}

// AddIdentity registers one identity with its own session.
func (d *ObjectAuthzDiffer) AddIdentity(id string, s Session) error {
	if id == "" || s.SessionID == "" {
		return ErrInvalidIdentity
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.identities[id]; !exists {
		d.identityOrder = append(d.identityOrder, id)
	}
	d.identities[id] = s
	return nil
}

// AddObject registers one object template.
func (d *ObjectAuthzDiffer) AddObject(o Object) error {
	if o.ID == "" || o.Path == "" {
		return ErrInvalidObject
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.objects[o.ID]; !exists {
		d.objectOrder = append(d.objectOrder, o.ID)
	}
	d.objects[o.ID] = cloneObject(o)
	return nil
}

// Plan generates the probe matrix for the registered objects.
func (d *ObjectAuthzDiffer) Plan(identities, actions []string) ([]Probe, error) {
	if len(identities) == 0 || len(actions) == 0 {
		return nil, ErrEmptyPlan
	}

	d.mu.RLock()
	knownIdentities := cloneSessions(d.identities)
	knownObjects := cloneObjects(d.objects)
	defaultRegion := d.defaultRegion
	maxProbes := d.maxProbes
	d.mu.RUnlock()

	for _, identity := range identities {
		if _, ok := knownIdentities[identity]; !ok {
			return nil, ErrUnknownIdentity
		}
	}

	objects := make([]Object, 0, len(knownObjects))
	for _, object := range knownObjects {
		objects = append(objects, cloneObject(object))
	}
	sort.Slice(objects, func(i, j int) bool {
		if objects[i].Priority != objects[j].Priority {
			return objects[i].Priority > objects[j].Priority
		}
		return objects[i].ID < objects[j].ID
	})

	full := make([]Probe, 0)
	for _, object := range objects {
		declaredRegions := cloneStrings(object.Regions)
		if len(declaredRegions) == 0 && defaultRegion != "" {
			declaredRegions = []string{defaultRegion}
		}
		for _, identity := range identities {
			session := knownIdentities[identity]
			regions := declaredRegions
			if len(regions) == 0 && session.Region != "" {
				regions = []string{session.Region}
			}
			if len(regions) == 0 {
				regions = []string{""}
			}
			expected := ExpectUnknown
			if object.Owner != "" && object.Owner == identity {
				expected = ExpectAllowed
			}
			for _, action := range actions {
				for _, region := range regions {
					full = append(full, Probe{
						ObjectID: object.ID,
						Identity: identity,
						Action:   action,
						Region:   region,
						Expected: expected,
						Priority: object.Priority,
					})
				}
			}
		}
	}
	if len(full) == 0 {
		return nil, ErrEmptyPlan
	}

	limit := maxProbes
	if limit > len(full) {
		limit = len(full)
	}
	plannedProbes := cloneProbes(full[:limit])

	fullPerObject := make(map[string]int)
	keptPerObject := make(map[string]int)
	for _, probe := range full {
		fullPerObject[probe.ObjectID]++
	}
	for _, probe := range plannedProbes {
		keptPerObject[probe.ObjectID]++
	}
	uncovered := make([]string, 0)
	for objectID, total := range fullPerObject {
		if keptPerObject[objectID] < total {
			uncovered = append(uncovered, objectID)
		}
	}
	sort.Strings(uncovered)

	d.mu.Lock()
	samePlan := d.planned == len(full) &&
		d.truncated == len(full)-len(plannedProbes) &&
		equalProbes(d.plan, plannedProbes)
	d.planned = len(full)
	d.truncated = len(full) - len(plannedProbes)
	d.uncovered = cloneStrings(uncovered)
	d.plan = cloneProbes(plannedProbes)
	if !samePlan {
		d.nextProbe = 0
		d.executed = 0
		d.executedCells = make(map[string]bool)
		d.generation++
	}
	d.mu.Unlock()

	return cloneProbes(plannedProbes), nil
}

// Execute replays the probes in the order they are given.
func (d *ObjectAuthzDiffer) Execute(probes []Probe) ([]Record, error) {
	d.mu.RLock()
	transport := d.transport
	if transport == nil {
		d.mu.RUnlock()
		return nil, ErrMissingTransport
	}
	sessions := cloneSessions(d.identities)
	objects := cloneObjects(d.objects)
	rules := cloneRules(d.rules)
	defaultRegion := d.defaultRegion
	generation := d.generation
	d.mu.RUnlock()

	records := make([]Record, 0, len(probes))
	for _, probe := range probes {
		record := Record{
			ObjectID: probe.ObjectID,
			Identity: probe.Identity,
			Action:   probe.Action,
			Region:   probe.Region,
			Fields:   make(map[string]string),
		}

		session, identityOK := sessions[probe.Identity]
		object, objectOK := objects[probe.ObjectID]
		if record.Region == "" {
			if len(object.Regions) > 0 {
				record.Region = object.Regions[0]
			} else {
				record.Region = defaultRegion
			}
			if record.Region == "" {
				record.Region = session.Region
			}
		}

		if !identityOK {
			record.Failed = true
			record.Detail = "identity is not registered"
			records = append(records, record)
			continue
		}
		if !objectOK {
			object = Object{}
		}

		request := Request{
			ObjectID:  probe.ObjectID,
			Identity:  probe.Identity,
			SessionID: session.SessionID,
			Action:    probe.Action,
			Method:    object.Method,
			Path:      object.Path,
			Region:    record.Region,
		}
		response, err := transport.Do(request)
		if err != nil {
			record.Failed = true
			record.Detail = err.Error()
			records = append(records, record)
			continue
		}

		record.Status = response.Status
		record.Length = response.Length
		record.Shape = response.Shape
		record.Exists = response.Exists
		record.Fields = cloneFields(response.Fields)
		removeRuleFields(record.Fields, rules)
		records = append(records, record)
	}

	d.mu.Lock()
	if generation == d.generation {
		if d.executedCells == nil {
			d.executedCells = make(map[string]bool)
		}
		for _, record := range records {
			d.executedCells[probeKey(Probe{
				ObjectID: record.ObjectID,
				Identity: record.Identity,
				Action:   record.Action,
				Region:   record.Region,
			})] = true
		}
		d.executed = len(d.executedCells)
		for d.nextProbe < len(d.plan) && d.executedCells[probeKey(d.plan[d.nextProbe])] {
			d.nextProbe++
		}
	}
	d.mu.Unlock()

	return records, nil
}

// Compare normalizes two records and reports their difference.
func (d *ObjectAuthzDiffer) Compare(baseline, probe Record) (Comparison, error) {
	if baseline.Failed || probe.Failed {
		return Comparison{}, ErrFailedRecord
	}

	d.mu.RLock()
	rules := cloneRules(d.rules)
	d.mu.RUnlock()

	baselineFields := normalizedFields(baseline.Fields, rules)
	probeFields := normalizedFields(probe.Fields, rules)
	comparison := Comparison{
		ObjectID:          probe.ObjectID,
		Identity:          probe.Identity,
		Region:            probe.Region,
		FieldOnly:         []string{},
		ExistenceEvidence: baseline.Exists && probe.Exists,
	}
	if comparison.ObjectID == "" {
		comparison.ObjectID = baseline.ObjectID
	}
	if comparison.Identity == "" {
		comparison.Identity = baseline.Identity
	}
	if comparison.Region == "" {
		comparison.Region = baseline.Region
	}

	if baseline.Status != probe.Status {
		comparison.Kind = CompareStatusDiff
		comparison.Detail = fmt.Sprintf("status differs: baseline=%d probe=%d", baseline.Status, probe.Status)
		return comparison, nil
	}
	if baseline.Shape != probe.Shape {
		comparison.Kind = CompareShapeDiff
		comparison.Structural = true
		comparison.Detail = fmt.Sprintf("shape differs: baseline=%q probe=%q", baseline.Shape, probe.Shape)
		return comparison, nil
	}

	for field, probeValue := range probeFields {
		baselineValue, exists := baselineFields[field]
		if !exists || baselineValue != probeValue {
			comparison.FieldOnly = append(comparison.FieldOnly, field)
		}
	}
	sort.Strings(comparison.FieldOnly)
	if len(comparison.FieldOnly) > 0 {
		comparison.Kind = CompareFieldLeak
		comparison.Detail = "probe exposes fields not present or different in baseline: " + strings.Join(comparison.FieldOnly, ", ")
		return comparison, nil
	}

	comparison.Kind = CompareIdentical
	comparison.Detail = "status, shape, and fields match"
	return comparison, nil
}

// Classify turns one comparison into a three state conclusion and keeps it.
func (d *ObjectAuthzDiffer) Classify(c Comparison) (Conclusion, error) {
	d.mu.RLock()
	defaultRegion := d.defaultRegion
	d.mu.RUnlock()

	region := c.Region
	if region == "" {
		region = defaultRegion
	}

	conclusion := Conclusion{
		ObjectID: c.ObjectID,
		Identity: c.Identity,
		Region:   region,
		Evidence: []string{},
	}

	switch c.Kind {
	case CompareIdentical:
		conclusion.Verdict = VerdictNormal
		conclusion.Reason = "baseline and probe are identical"
		if c.Detail != "" {
			conclusion.Evidence = append(conclusion.Evidence, c.Detail)
		}
	case CompareFieldLeak:
		conclusion.Verdict = VerdictExposed
		conclusion.Evidence = append(conclusion.Evidence, cloneStrings(c.FieldOnly)...)
		conclusion.Reason = "probe returned fields that the baseline did not expose"
		if len(c.FieldOnly) > 0 {
			conclusion.Reason += ": " + strings.Join(c.FieldOnly, ", ")
		}
	case CompareStatusDiff:
		if c.ExistenceEvidence {
			conclusion.Verdict = VerdictExposed
			conclusion.Reason = "statuses differ and both responses provide evidence that the object exists"
			conclusion.Evidence = append(conclusion.Evidence, "object existence is confirmed for both responses")
		} else {
			conclusion.Verdict = VerdictUnknown
			conclusion.Reason = "statuses differ but there is insufficient evidence that the object exists"
			conclusion.Evidence = append(conclusion.Evidence, "object existence is not confirmed for both responses")
		}
		if c.Detail != "" {
			conclusion.Evidence = append(conclusion.Evidence, c.Detail)
		}
	case CompareShapeDiff:
		conclusion.Verdict = VerdictUnknown
		conclusion.Reason = "response shape differs without decisive field-level exposure evidence"
		if c.Detail != "" {
			conclusion.Evidence = append(conclusion.Evidence, c.Detail)
		}
	default:
		return Conclusion{}, fmt.Errorf("unknown comparison kind %q", c.Kind)
	}

	key := conclusionKey(conclusion.ObjectID, conclusion.Identity, conclusion.Region)
	d.mu.Lock()
	if previous, exists := d.conclusions[key]; exists && previous.Verdict != conclusion.Verdict {
		conclusion.Reason += fmt.Sprintf("; verdict changed from %s to %s", previous.Verdict, conclusion.Verdict)
	}
	d.conclusions[key] = cloneConclusion(conclusion)
	d.mu.Unlock()

	return cloneConclusion(conclusion), nil
}

// Suppress registers one dynamic field rule.
func (d *ObjectAuthzDiffer) Suppress(rule NoiseRule) error {
	field := strings.TrimSpace(rule.Field)
	kind := strings.TrimSpace(rule.Kind)
	if field == "" || kind != "dynamic" {
		return ErrInvalidRule
	}
	rule.Field = field
	rule.Kind = kind

	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.rules {
		if d.rules[i].Field == field {
			d.rules[i] = rule
			return nil
		}
	}
	d.rules = append(d.rules, rule)
	return nil
}

// Conclusions returns the latest conclusion per object, identity and region.
func (d *ObjectAuthzDiffer) Conclusions() []Conclusion {
	d.mu.RLock()
	defer d.mu.RUnlock()

	conclusions := make([]Conclusion, 0, len(d.conclusions))
	for _, conclusion := range d.conclusions {
		conclusions = append(conclusions, cloneConclusion(conclusion))
	}
	sort.Slice(conclusions, func(i, j int) bool {
		if conclusions[i].ObjectID != conclusions[j].ObjectID {
			return conclusions[i].ObjectID < conclusions[j].ObjectID
		}
		if conclusions[i].Identity != conclusions[j].Identity {
			return conclusions[i].Identity < conclusions[j].Identity
		}
		return conclusions[i].Region < conclusions[j].Region
	})
	return conclusions
}

// Coverage reports the planned and executed matrix sizes.
func (d *ObjectAuthzDiffer) Coverage() Coverage {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return Coverage{
		Planned:   d.planned,
		Executed:  d.executed,
		Truncated: d.truncated,
		Uncovered: cloneStrings(d.uncovered),
	}
}

// Snapshot serializes registrations, rules and conclusions.
func (d *ObjectAuthzDiffer) Snapshot() ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	executedCells := make([]string, 0, len(d.executedCells))
	for key := range d.executedCells {
		executedCells = append(executedCells, key)
	}
	sort.Strings(executedCells)

	payload := snapshotPayload{
		Version:       snapshotVersion,
		MaxProbes:     d.maxProbes,
		DefaultRegion: d.defaultRegion,
		Identities:    cloneSessions(d.identities),
		IdentityOrder: cloneStrings(d.identityOrder),
		Objects:       cloneObjects(d.objects),
		ObjectOrder:   cloneStrings(d.objectOrder),
		Rules:         cloneRules(d.rules),
		Plan:          cloneProbes(d.plan),
		NextProbe:     d.nextProbe,
		ExecutedCells: executedCells,
		Planned:       d.planned,
		Executed:      d.executed,
		Truncated:     d.truncated,
		Uncovered:     cloneStrings(d.uncovered),
		Conclusions:   cloneConclusions(d.conclusions),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the differ state from a snapshot payload.
func (d *ObjectAuthzDiffer) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != snapshotVersion || payload.MaxProbes <= 0 {
		return fmt.Errorf("%w: unsupported or invalid snapshot version/options", ErrBadSnapshot)
	}
	if payload.Identities == nil || payload.Objects == nil || payload.Conclusions == nil {
		return fmt.Errorf("%w: missing registered state", ErrBadSnapshot)
	}
	if payload.Planned < 0 || payload.Executed < 0 || payload.Truncated < 0 {
		return fmt.Errorf("%w: invalid coverage counters", ErrBadSnapshot)
	}
	for id, session := range payload.Identities {
		if id == "" || session.SessionID == "" {
			return fmt.Errorf("%w: invalid identity %q", ErrBadSnapshot, id)
		}
	}
	for id, object := range payload.Objects {
		if id == "" || object.ID != id || object.Path == "" {
			return fmt.Errorf("%w: invalid object %q", ErrBadSnapshot, id)
		}
	}
	for _, rule := range payload.Rules {
		if strings.TrimSpace(rule.Field) == "" || strings.TrimSpace(rule.Kind) != "dynamic" {
			return fmt.Errorf("%w: invalid noise rule %q", ErrBadSnapshot, rule.Field)
		}
	}
	for key, conclusion := range payload.Conclusions {
		if conclusionKey(conclusion.ObjectID, conclusion.Identity, conclusion.Region) != key {
			return fmt.Errorf("%w: conclusion key does not match conclusion", ErrBadSnapshot)
		}
	}
	if payload.NextProbe < 0 || payload.NextProbe > len(payload.Plan) {
		return fmt.Errorf("%w: matrix position is out of range", ErrBadSnapshot)
	}
	if payload.Executed != len(payload.ExecutedCells) {
		return fmt.Errorf("%w: executed counter does not match matrix progress", ErrBadSnapshot)
	}
	executedCells := make(map[string]bool, len(payload.ExecutedCells))
	for _, key := range payload.ExecutedCells {
		executedCells[key] = true
	}

	identityOrder := orderedIDs(payload.IdentityOrder, payload.Identities)
	objectOrder := orderedIDs(payload.ObjectOrder, payload.Objects)
	conclusions := make(map[string]Conclusion, len(payload.Conclusions))
	for key, conclusion := range payload.Conclusions {
		conclusions[key] = cloneConclusion(conclusion)
	}

	d.mu.Lock()
	d.maxProbes = payload.MaxProbes
	d.defaultRegion = payload.DefaultRegion
	d.identities = cloneSessions(payload.Identities)
	d.identityOrder = identityOrder
	d.objects = cloneObjects(payload.Objects)
	d.objectOrder = objectOrder
	d.rules = cloneRules(payload.Rules)
	d.plan = cloneProbes(payload.Plan)
	d.nextProbe = payload.NextProbe
	d.executedCells = executedCells
	d.planned = payload.Planned
	d.executed = payload.Executed
	d.truncated = payload.Truncated
	d.uncovered = cloneStrings(payload.Uncovered)
	d.conclusions = conclusions
	d.generation++
	d.mu.Unlock()
	return nil
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version       int                   `json:"version"`
	MaxProbes     int                   `json:"max_probes"`
	DefaultRegion string                `json:"default_region"`
	Identities    map[string]Session    `json:"identities"`
	IdentityOrder []string              `json:"identity_order"`
	Objects       map[string]Object     `json:"objects"`
	ObjectOrder   []string              `json:"object_order"`
	Rules         []NoiseRule           `json:"rules"`
	Plan          []Probe               `json:"plan"`
	NextProbe     int                   `json:"next_probe"`
	ExecutedCells []string              `json:"executed_cells"`
	Planned       int                   `json:"planned"`
	Executed      int                   `json:"executed"`
	Truncated     int                   `json:"truncated"`
	Uncovered     []string              `json:"uncovered"`
	Conclusions   map[string]Conclusion `json:"conclusions"`
}

func cloneObject(object Object) Object {
	object.Regions = cloneStrings(object.Regions)
	return object
}

func cloneObjects(objects map[string]Object) map[string]Object {
	cloned := make(map[string]Object, len(objects))
	for id, object := range objects {
		cloned[id] = cloneObject(object)
	}
	return cloned
}

func cloneSessions(sessions map[string]Session) map[string]Session {
	cloned := make(map[string]Session, len(sessions))
	for id, session := range sessions {
		cloned[id] = session
	}
	return cloned
}

func cloneProbes(probes []Probe) []Probe {
	if probes == nil {
		return nil
	}
	return append([]Probe(nil), probes...)
}

func cloneRules(rules []NoiseRule) []NoiseRule {
	if rules == nil {
		return nil
	}
	return append([]NoiseRule(nil), rules...)
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneFields(fields map[string]string) map[string]string {
	cloned := make(map[string]string, len(fields))
	for field, value := range fields {
		cloned[field] = value
	}
	return cloned
}

func cloneConclusion(conclusion Conclusion) Conclusion {
	conclusion.Evidence = cloneStrings(conclusion.Evidence)
	return conclusion
}

func cloneConclusions(conclusions map[string]Conclusion) map[string]Conclusion {
	cloned := make(map[string]Conclusion, len(conclusions))
	for key, conclusion := range conclusions {
		cloned[key] = cloneConclusion(conclusion)
	}
	return cloned
}

func removeRuleFields(fields map[string]string, rules []NoiseRule) {
	for _, rule := range rules {
		delete(fields, rule.Field)
	}
}

func normalizedFields(fields map[string]string, rules []NoiseRule) map[string]string {
	normalized := cloneFields(fields)
	removeRuleFields(normalized, rules)
	delete(normalized, "RequestID")
	delete(normalized, "ServerAt")
	return normalized
}

func conclusionKey(objectID, identity, region string) string {
	return objectID + "\x00" + identity + "\x00" + region
}

func probeKey(probe Probe) string {
	return probe.ObjectID + "\x00" + probe.Identity + "\x00" + probe.Action + "\x00" + probe.Region
}

func equalProbes(left, right []Probe) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func orderedIDs[T any](saved []string, values map[string]T) []string {
	ordered := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, id := range saved {
		if _, ok := values[id]; ok && !seen[id] {
			ordered = append(ordered, id)
			seen[id] = true
		}
	}
	missing := make([]string, 0)
	for id := range values {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	return append(ordered, missing...)
}
