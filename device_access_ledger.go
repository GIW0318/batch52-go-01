package task

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"unicode"
)

var (
	ErrInvalidScope     = errors.New("invalid scope name")
	ErrScopeExists      = errors.New("scope already exists")
	ErrScopeNotFound    = errors.New("scope not found")
	ErrScopeLimit       = errors.New("scope count limit exceeded")
	ErrInvalidRule      = errors.New("invalid device rule")
	ErrRuleExists       = errors.New("rule id already exists in scope")
	ErrRuleNotFound     = errors.New("rule not found")
	ErrRuleLimit        = errors.New("rule count limit exceeded")
	ErrInvalidAction    = errors.New("invalid action")
	ErrInvalidDevice    = errors.New("invalid device")
	ErrAlreadyInherited = errors.New("scope already inherits from another scope")
	ErrInheritCycle     = errors.New("inheritance would create a cycle")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	RootScope = "root"

	DeviceChar  = "char"
	DeviceBlock = "block"
	Wildcard    = "*"

	ActionAllow = "allow"
	ActionDeny  = "deny"
)

// Config carries the per-scope and global hard limits.
type Config struct {
	MaxRulesPerScope int
	MaxScopes        int
}

// Rule is one declared device access rule; Major and Minor may be "*".
type Rule struct {
	ID     string
	Type   string
	Major  string
	Minor  string
	Action string
}

// Device is a concrete device node presented to the ledger.
type Device struct {
	Type  string
	Major int
	Minor int
}

// Verdict is the outcome of one access check.
type Verdict struct {
	Allowed   bool
	Action    string
	RuleID    string
	Scope     string
	Inherited bool
	Default   bool
}

// Match identifies the rule that decided one check.
type Match struct {
	Rule      Rule
	Scope     string
	Index     int
	Inherited bool
}

// Stats is a snapshot of the ledger counters.
type Stats struct {
	Scopes  int
	Rules   int
	Checks  int
	Allowed int
	Denied  int
}

type scopeEntry struct {
	name      string
	rules     []Rule
	def       string
	parent    string
	hasParent bool
}

// DeviceAccessLedger keeps scoped device rules together with inheritance links.
type DeviceAccessLedger struct {
	mu      sync.Mutex
	cfg     Config
	scopes  map[string]*scopeEntry
	order   []string
	checks  int
	allowed int
	denied  int
}

func NewDeviceAccessLedger(cfg Config) *DeviceAccessLedger {
	l := &DeviceAccessLedger{
		cfg:    cfg,
		scopes: make(map[string]*scopeEntry),
	}
	l.scopes[RootScope] = &scopeEntry{name: RootScope, rules: []Rule{}, def: ActionDeny}
	l.order = []string{RootScope}
	return l
}

func validScopeName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func validNumberField(v string) bool {
	if v == Wildcard {
		return true
	}
	if v == "" {
		return false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return false
	}
	return true
}

func ValidateRule(rule Rule) error {
	if rule.ID == "" {
		return ErrInvalidRule
	}
	if rule.Type != DeviceChar && rule.Type != DeviceBlock {
		return ErrInvalidRule
	}
	if !validNumberField(rule.Major) || !validNumberField(rule.Minor) {
		return ErrInvalidRule
	}
	if rule.Action != ActionAllow && rule.Action != ActionDeny {
		return ErrInvalidRule
	}
	return nil
}

func validDevice(dev Device) bool {
	if dev.Type != DeviceChar && dev.Type != DeviceBlock {
		return false
	}
	return dev.Major >= 0 && dev.Minor >= 0
}

func numberMatches(ruleValue string, deviceValue int) bool {
	if ruleValue == Wildcard {
		return true
	}
	n, err := strconv.Atoi(ruleValue)
	if err != nil {
		return false
	}
	return n == deviceValue
}

func ruleMatches(rule Rule, dev Device) bool {
	if rule.Type != dev.Type {
		return false
	}
	if !numberMatches(rule.Major, dev.Major) {
		return false
	}
	return numberMatches(rule.Minor, dev.Minor)
}

func (l *DeviceAccessLedger) CreateScope(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validScopeName(name) {
		return ErrInvalidScope
	}
	if _, ok := l.scopes[name]; ok {
		return ErrScopeExists
	}
	if l.cfg.MaxScopes > 0 && len(l.scopes) >= l.cfg.MaxScopes {
		return ErrScopeLimit
	}
	l.scopes[name] = &scopeEntry{name: name, rules: []Rule{}, def: ActionDeny}
	l.order = append(l.order, name)
	return nil
}

func (l *DeviceAccessLedger) AddRule(scope string, rule Rule) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	sc, ok := l.scopes[scope]
	if !ok {
		return ErrScopeNotFound
	}
	if err := ValidateRule(rule); err != nil {
		return err
	}
	for _, existing := range sc.rules {
		if existing.ID == rule.ID {
			return ErrRuleExists
		}
	}
	if l.cfg.MaxRulesPerScope > 0 && len(sc.rules) >= l.cfg.MaxRulesPerScope {
		return ErrRuleLimit
	}
	sc.rules = append(sc.rules, rule)
	return nil
}

func (l *DeviceAccessLedger) RemoveRule(scope, ruleID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	sc, ok := l.scopes[scope]
	if !ok {
		return ErrScopeNotFound
	}
	for i, existing := range sc.rules {
		if existing.ID == ruleID {
			sc.rules = append(sc.rules[:i], sc.rules[i+1:]...)
			return nil
		}
	}
	return ErrRuleNotFound
}

// findMatch walks the scope chain from the queried scope up through its
// parents and returns the first matching rule in declaration order.
func (l *DeviceAccessLedger) findMatch(scope string, dev Device) (Match, bool) {
	current := scope
	inherited := false
	for {
		sc := l.scopes[current]
		for i, rule := range sc.rules {
			if ruleMatches(rule, dev) {
				return Match{
					Rule:      rule,
					Scope:     current,
					Index:     i,
					Inherited: inherited,
				}, true
			}
		}
		if !sc.hasParent {
			return Match{}, false
		}
		current = sc.parent
		inherited = true
	}
}

func (l *DeviceAccessLedger) Check(scope string, dev Device) (Verdict, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	sc, ok := l.scopes[scope]
	if !ok {
		return Verdict{}, ErrScopeNotFound
	}
	if !validDevice(dev) {
		return Verdict{}, ErrInvalidDevice
	}

	l.checks++

	if match, hit := l.findMatch(scope, dev); hit {
		allowed := match.Rule.Action == ActionAllow
		if allowed {
			l.allowed++
		} else {
			l.denied++
		}
		return Verdict{
			Allowed:   allowed,
			Action:    match.Rule.Action,
			RuleID:    match.Rule.ID,
			Scope:     match.Scope,
			Inherited: match.Inherited,
			Default:   false,
		}, nil
	}

	allowed := sc.def == ActionAllow
	if allowed {
		l.allowed++
	} else {
		l.denied++
	}
	return Verdict{
		Allowed:   allowed,
		Action:    sc.def,
		RuleID:    "",
		Scope:     scope,
		Inherited: false,
		Default:   true,
	}, nil
}

func (l *DeviceAccessLedger) Rules(scope string) []Rule {
	l.mu.Lock()
	defer l.mu.Unlock()

	sc, ok := l.scopes[scope]
	if !ok {
		return nil
	}
	out := make([]Rule, len(sc.rules))
	copy(out, sc.rules)
	return out
}

func (l *DeviceAccessLedger) SetDefault(scope, action string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	sc, ok := l.scopes[scope]
	if !ok {
		return ErrScopeNotFound
	}
	if action != ActionAllow && action != ActionDeny {
		return ErrInvalidAction
	}
	sc.def = action
	return nil
}

func (l *DeviceAccessLedger) Inherit(parent, child string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	parentScope, ok := l.scopes[parent]
	if !ok {
		return ErrScopeNotFound
	}
	childScope, ok := l.scopes[child]
	if !ok {
		return ErrScopeNotFound
	}
	if childScope.hasParent {
		return ErrAlreadyInherited
	}
	if parent == child {
		return ErrInheritCycle
	}

	// Walk the parent's own ancestor chain: attaching child there would
	// close a loop once child reaches parent through its new edge.
	walker := parentScope
	for {
		if walker.name == child {
			return ErrInheritCycle
		}
		if !walker.hasParent {
			break
		}
		walker = l.scopes[walker.parent]
	}

	childScope.hasParent = true
	childScope.parent = parent
	return nil
}

func (l *DeviceAccessLedger) Validate(rule Rule) error {
	return ValidateRule(rule)
}

func (l *DeviceAccessLedger) Explain(scope string, dev Device) (Match, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.scopes[scope]; !ok {
		return Match{}, false
	}
	if !validDevice(dev) {
		return Match{}, false
	}
	return l.findMatch(scope, dev)
}

func (l *DeviceAccessLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()

	totalRules := 0
	for _, name := range l.order {
		totalRules += len(l.scopes[name].rules)
	}
	return Stats{
		Scopes:  len(l.scopes),
		Rules:   totalRules,
		Checks:  l.checks,
		Allowed: l.allowed,
		Denied:  l.denied,
	}
}

type snapshotScope struct {
	Name      string `json:"name"`
	Rules     []Rule `json:"rules"`
	Default   string `json:"default"`
	Parent    string `json:"parent,omitempty"`
	HasParent bool   `json:"has_parent"`
}

type snapshotPayload struct {
	Scopes  []snapshotScope `json:"scopes"`
	Checks  int             `json:"checks"`
	Allowed int             `json:"allowed"`
	Denied  int             `json:"denied"`
}

func (l *DeviceAccessLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	payload := snapshotPayload{
		Scopes:  make([]snapshotScope, 0, len(l.order)),
		Checks:  l.checks,
		Allowed: l.allowed,
		Denied:  l.denied,
	}
	for _, name := range l.order {
		sc := l.scopes[name]
		rules := make([]Rule, len(sc.rules))
		copy(rules, sc.rules)
		payload.Scopes = append(payload.Scopes, snapshotScope{
			Name:      name,
			Rules:     rules,
			Default:   sc.def,
			Parent:    sc.parent,
			HasParent: sc.hasParent,
		})
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (l *DeviceAccessLedger) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	newScopes := make(map[string]*scopeEntry, len(payload.Scopes))
	newOrder := make([]string, 0, len(payload.Scopes))
	hasRoot := false

	for _, snap := range payload.Scopes {
		if !validScopeName(snap.Name) {
			return ErrBadSnapshot
		}
		if _, dup := newScopes[snap.Name]; dup {
			return ErrBadSnapshot
		}
		if snap.Default != ActionAllow && snap.Default != ActionDeny {
			return ErrBadSnapshot
		}
		if l.cfg.MaxRulesPerScope > 0 && len(snap.Rules) > l.cfg.MaxRulesPerScope {
			return ErrBadSnapshot
		}
		seenIDs := make(map[string]struct{}, len(snap.Rules))
		rules := make([]Rule, len(snap.Rules))
		for i, rule := range snap.Rules {
			if err := ValidateRule(rule); err != nil {
				return ErrBadSnapshot
			}
			if _, dup := seenIDs[rule.ID]; dup {
				return ErrBadSnapshot
			}
			seenIDs[rule.ID] = struct{}{}
			rules[i] = rule
		}
		if snap.Name == RootScope {
			hasRoot = true
		}
		newScopes[snap.Name] = &scopeEntry{
			name:      snap.Name,
			rules:     rules,
			def:       snap.Default,
			parent:    snap.Parent,
			hasParent: snap.HasParent,
		}
		newOrder = append(newOrder, snap.Name)
	}

	if !hasRoot {
		return ErrBadSnapshot
	}
	if l.cfg.MaxScopes > 0 && len(newScopes) > l.cfg.MaxScopes {
		return ErrBadSnapshot
	}

	// Validate every inheritance edge and make sure the chain is acyclic.
	for _, name := range newOrder {
		sc := newScopes[name]
		if !sc.hasParent {
			if sc.parent != "" {
				return ErrBadSnapshot
			}
			continue
		}
		if sc.parent == "" {
			return ErrBadSnapshot
		}
		visited := map[string]bool{name: true}
		walker := sc
		for walker.hasParent {
			next, ok := newScopes[walker.parent]
			if !ok {
				return ErrBadSnapshot
			}
			if visited[next.name] {
				return ErrBadSnapshot
			}
			visited[next.name] = true
			walker = next
		}
	}

	if payload.Checks < 0 || payload.Allowed < 0 || payload.Denied < 0 {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.scopes = newScopes
	l.order = newOrder
	l.checks = payload.Checks
	l.allowed = payload.Allowed
	l.denied = payload.Denied
	return nil
}
