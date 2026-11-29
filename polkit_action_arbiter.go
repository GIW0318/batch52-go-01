package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	ErrInvalidResult        = errors.New("unknown decision result")
	ErrInvalidRule          = errors.New("rule is malformed")
	ErrDuplicateRule        = errors.New("duplicate rule id")
	ErrInvalidPolicy        = errors.New("invalid action policy")
	ErrDuplicateAction      = errors.New("duplicate action policy")
	ErrUnknownAction        = errors.New("action is not registered")
	ErrSessionInactive      = errors.New("subject session is not active")
	ErrLeaseNotFound        = errors.New("lease not found")
	ErrLeaseSubjectMismatch = errors.New("lease is bound to another subject")
	ErrLeaseActionMismatch  = errors.New("lease is bound to another action")
	ErrLeaseExpired         = errors.New("lease expired")
	ErrLeaseExhausted       = errors.New("lease consumption limit reached")
	ErrLeaseRevoked         = errors.New("lease revoked")
	ErrInvalidLease         = errors.New("invalid lease request")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Decision results returned by Check.
const (
	ResultAllow = "allow"
	ResultDeny  = "deny"
	ResultAuth  = "auth"
)

// Subject is one authenticated principal with group membership and a session.
type Subject struct {
	ID      string
	Groups  []string
	Session string
	Active  bool
}

// Rule is one authorization rule for one action.
type Rule struct {
	ID       string
	Action   string
	Subject  string
	Group    string
	Details  map[string]string
	Result   string
	Priority int
}

// ActionPolicy carries per-action behaviour flags.
type ActionPolicy struct {
	ID           string
	ReuseSession bool
}

// Decision is the verdict for one Check call.
type Decision struct {
	Result      string
	RuleID      string
	Specificity int
	Matched     []string
	Conflict    bool
}

// Explanation is one rule that took part in an evaluation.
type Explanation struct {
	RuleID      string
	Result      string
	Priority    int
	Specificity int
	Matched     bool
}

// Lease is one temporary authorization issued after a successful challenge.
type Lease struct {
	ID        string
	Subject   string
	Action    string
	Session   string
	MaxUses   int
	Used      int
	IssuedAt  time.Time
	ExpiresAt time.Time
	Revoked   bool
}

// LeaseStatus reports the remaining capacity of one lease.
type LeaseStatus struct {
	Lease         Lease
	RemainingUses int
	Valid         bool
}

// ArbiterConfig carries the default verdict and lease ceilings.
type ArbiterConfig struct {
	DefaultResult string
	MaxLeaseUses  int
	MaxLeaseTTL   time.Duration
}

// ArbiterStats exposes the arbiter ledger.
type ArbiterStats struct {
	Rules   int
	Actions int
	Leases  int
	Checks  int
}

const snapshotMagic = "polkit-action-arbiter/v1"

// PolkitActionArbiter evaluates rules and manages temporary grants.
type PolkitActionArbiter struct {
	mu        sync.Mutex
	cfg       ArbiterConfig
	now       time.Time
	hasNow    bool
	actions   map[string]ActionPolicy
	rules     map[string]Rule
	ruleOrder []string
	leases    map[string]*Lease
	leaseSeq  int
	checks    int
}

func NewPolkitActionArbiter(cfg ArbiterConfig) *PolkitActionArbiter {
	return &PolkitActionArbiter{
		cfg:     cfg,
		actions: make(map[string]ActionPolicy),
		rules:   make(map[string]Rule),
		leases:  make(map[string]*Lease),
	}
}

func (a *PolkitActionArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
	a.hasNow = true
}

func (a *PolkitActionArbiter) currentTime() time.Time {
	if a.hasNow {
		return a.now
	}
	return time.Now()
}

func validResult(result string) bool {
	return result == ResultAllow || result == ResultDeny || result == ResultAuth
}

func ruleSpecificity(r Rule) int {
	if r.Subject != "" {
		return 2
	}
	if r.Group != "" {
		return 1
	}
	return 0
}

func ruleMatches(r Rule, s Subject, details map[string]string) bool {
	if r.Subject != "" {
		if r.Subject != s.ID {
			return false
		}
	} else if r.Group != "" {
		member := false
		for _, g := range s.Groups {
			if g == r.Group {
				member = true
				break
			}
		}
		if !member {
			return false
		}
	}
	for key, want := range r.Details {
		got, ok := details[key]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func (a *PolkitActionArbiter) AddAction(p ActionPolicy) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.ID == "" {
		return ErrInvalidPolicy
	}
	if _, exists := a.actions[p.ID]; exists {
		return ErrDuplicateAction
	}
	a.actions[p.ID] = p
	return nil
}

func (a *PolkitActionArbiter) AddRule(r Rule) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.ID == "" || r.Action == "" {
		return ErrInvalidRule
	}
	if !validResult(r.Result) {
		return ErrInvalidResult
	}
	if _, exists := a.rules[r.ID]; exists {
		return ErrDuplicateRule
	}
	if _, exists := a.actions[r.Action]; !exists {
		return ErrUnknownAction
	}
	a.rules[r.ID] = r
	a.ruleOrder = append(a.ruleOrder, r.ID)
	return nil
}

func (a *PolkitActionArbiter) RuleCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.rules)
}

// matchedRules returns the rules for action that match the subject, ordered by
// priority (desc), specificity (desc) and rule ID (asc) for determinism.
func (a *PolkitActionArbiter) matchedRules(s Subject, action string, details map[string]string) []Rule {
	var matched []Rule
	for _, id := range a.ruleOrder {
		r := a.rules[id]
		if r.Action != action {
			continue
		}
		if ruleMatches(r, s, details) {
			matched = append(matched, r)
		}
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].Priority != matched[j].Priority {
			return matched[i].Priority > matched[j].Priority
		}
		si, sj := ruleSpecificity(matched[i]), ruleSpecificity(matched[j])
		if si != sj {
			return si > sj
		}
		return matched[i].ID < matched[j].ID
	})
	return matched
}

func (a *PolkitActionArbiter) evaluate(s Subject, action string, details map[string]string) (Decision, error) {
	if _, ok := a.actions[action]; !ok {
		return Decision{}, ErrUnknownAction
	}
	matched := a.matchedRules(s, action, details)
	if len(matched) == 0 {
		result := a.cfg.DefaultResult
		if result == "" {
			result = ResultDeny
		}
		return Decision{Result: result}, nil
	}

	matchedIDs := make([]string, 0, len(matched))
	for _, r := range matched {
		matchedIDs = append(matchedIDs, r.ID)
	}

	top := matched[0]
	topSpecificity := ruleSpecificity(top)
	decision := Decision{
		Result:      top.Result,
		RuleID:      top.ID,
		Specificity: topSpecificity,
		Matched:     matchedIDs,
	}
	for _, r := range matched[1:] {
		if r.Priority != top.Priority || ruleSpecificity(r) != topSpecificity {
			break
		}
		if r.Result != top.Result {
			decision.Result = ResultDeny
			decision.RuleID = ""
			decision.Conflict = true
			break
		}
	}
	return decision, nil
}

// hasReusableLease reports whether the subject holds a live lease for the
// action that was issued in the same session.
func (a *PolkitActionArbiter) hasReusableLease(s Subject, action string) bool {
	now := a.currentTime()
	for _, l := range a.leases {
		if l.Subject == s.ID && l.Action == action && l.Session == s.Session &&
			!l.Revoked && now.Before(l.ExpiresAt) && l.Used < l.MaxUses {
			return true
		}
	}
	return false
}

func (a *PolkitActionArbiter) Check(s Subject, action string, details map[string]string) (Decision, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checks++
	decision, err := a.evaluate(s, action, details)
	if err != nil {
		return Decision{}, err
	}
	if decision.Result == ResultAuth {
		if policy, ok := a.actions[action]; ok && policy.ReuseSession && a.hasReusableLease(s, action) {
			decision.Result = ResultAllow
		}
	}
	return decision, nil
}

func (a *PolkitActionArbiter) Explain(s Subject, action string, details map[string]string) ([]Explanation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.actions[action]; !ok {
		return nil, ErrUnknownAction
	}
	var explanations []Explanation
	for _, id := range a.ruleOrder {
		r := a.rules[id]
		if r.Action != action {
			continue
		}
		explanations = append(explanations, Explanation{
			RuleID:      r.ID,
			Result:      r.Result,
			Priority:    r.Priority,
			Specificity: ruleSpecificity(r),
			Matched:     ruleMatches(r, s, details),
		})
	}
	sort.SliceStable(explanations, func(i, j int) bool {
		if explanations[i].Priority != explanations[j].Priority {
			return explanations[i].Priority > explanations[j].Priority
		}
		if explanations[i].Specificity != explanations[j].Specificity {
			return explanations[i].Specificity > explanations[j].Specificity
		}
		return explanations[i].RuleID < explanations[j].RuleID
	})
	return explanations, nil
}

func (a *PolkitActionArbiter) Issue(s Subject, action string, uses int, ttl time.Duration) (Lease, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.actions[action]; !ok {
		return Lease{}, ErrUnknownAction
	}
	if !s.Active {
		return Lease{}, ErrSessionInactive
	}
	if uses <= 0 || (a.cfg.MaxLeaseUses > 0 && uses > a.cfg.MaxLeaseUses) {
		return Lease{}, ErrInvalidLease
	}
	if ttl <= 0 || (a.cfg.MaxLeaseTTL > 0 && ttl > a.cfg.MaxLeaseTTL) {
		return Lease{}, ErrInvalidLease
	}
	now := a.currentTime()
	a.leaseSeq++
	lease := Lease{
		ID:        fmt.Sprintf("lease-%d", a.leaseSeq),
		Subject:   s.ID,
		Action:    action,
		Session:   s.Session,
		MaxUses:   uses,
		IssuedAt:  now,
		ExpiresAt: now.Add(ttl),
	}
	a.leases[lease.ID] = &lease
	return lease, nil
}

func (a *PolkitActionArbiter) Consume(leaseID string, s Subject, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	lease, ok := a.leases[leaseID]
	if !ok {
		return ErrLeaseNotFound
	}
	if lease.Revoked {
		return ErrLeaseRevoked
	}
	if lease.Subject != s.ID || lease.Session != s.Session {
		return ErrLeaseSubjectMismatch
	}
	if lease.Action != action {
		return ErrLeaseActionMismatch
	}
	if !a.currentTime().Before(lease.ExpiresAt) {
		return ErrLeaseExpired
	}
	if lease.Used >= lease.MaxUses {
		return ErrLeaseExhausted
	}
	lease.Used++
	return nil
}

func (a *PolkitActionArbiter) LeaseStatus(leaseID string) (LeaseStatus, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	lease, ok := a.leases[leaseID]
	if !ok {
		return LeaseStatus{}, false
	}
	remaining := lease.MaxUses - lease.Used
	valid := !lease.Revoked && a.currentTime().Before(lease.ExpiresAt)
	return LeaseStatus{
		Lease:         *lease,
		RemainingUses: remaining,
		Valid:         valid,
	}, true
}

func (a *PolkitActionArbiter) Revoke(subjectID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	revoked := 0
	for _, lease := range a.leases {
		if lease.Subject == subjectID && !lease.Revoked {
			lease.Revoked = true
			revoked++
		}
	}
	return revoked
}

func (a *PolkitActionArbiter) RevokeAction(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	revoked := 0
	for _, lease := range a.leases {
		if lease.Action == action && !lease.Revoked {
			lease.Revoked = true
			revoked++
		}
	}
	return revoked
}

func (a *PolkitActionArbiter) EndSession(sessionID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	revoked := 0
	for _, lease := range a.leases {
		if lease.Session == sessionID && !lease.Revoked {
			lease.Revoked = true
			revoked++
		}
	}
	return revoked
}

func (a *PolkitActionArbiter) Stats() ArbiterStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return ArbiterStats{
		Rules:   len(a.rules),
		Actions: len(a.actions),
		Leases:  len(a.leases),
		Checks:  a.checks,
	}
}

type arbiterSnapshot struct {
	Magic    string         `json:"magic"`
	Rules    []Rule         `json:"rules"`
	Actions  []ActionPolicy `json:"actions"`
	Leases   []Lease        `json:"leases"`
	LeaseSeq int            `json:"lease_seq"`
	Checks   int            `json:"checks"`
}

func (a *PolkitActionArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	snap := arbiterSnapshot{
		Magic:    snapshotMagic,
		Rules:    make([]Rule, 0, len(a.rules)),
		Actions:  make([]ActionPolicy, 0, len(a.actions)),
		Leases:   make([]Lease, 0, len(a.leases)),
		LeaseSeq: a.leaseSeq,
		Checks:   a.checks,
	}
	for _, id := range a.ruleOrder {
		snap.Rules = append(snap.Rules, a.rules[id])
	}
	for _, policy := range a.actions {
		snap.Actions = append(snap.Actions, policy)
	}
	for _, lease := range a.leases {
		snap.Leases = append(snap.Leases, *lease)
	}
	return json.Marshal(snap)
}

func (a *PolkitActionArbiter) Restore(data []byte) error {
	var snap arbiterSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic {
		return ErrBadSnapshot
	}
	for _, r := range snap.Rules {
		if r.ID == "" || r.Action == "" || !validResult(r.Result) {
			return ErrBadSnapshot
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = make(map[string]ActionPolicy, len(snap.Actions))
	for _, policy := range snap.Actions {
		a.actions[policy.ID] = policy
	}
	a.rules = make(map[string]Rule, len(snap.Rules))
	a.ruleOrder = a.ruleOrder[:0]
	for _, r := range snap.Rules {
		if _, exists := a.rules[r.ID]; exists {
			return ErrBadSnapshot
		}
		a.rules[r.ID] = r
		a.ruleOrder = append(a.ruleOrder, r.ID)
	}
	a.leases = make(map[string]*Lease, len(snap.Leases))
	for _, lease := range snap.Leases {
		l := lease
		a.leases[l.ID] = &l
	}
	a.leaseSeq = snap.LeaseSeq
	a.checks = snap.Checks
	return nil
}
