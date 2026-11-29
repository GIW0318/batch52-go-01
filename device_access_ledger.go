package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// DeviceAccessLedger keeps scoped device rules together with inheritance links.
type DeviceAccessLedger struct {
	cfg Config
}

func NewDeviceAccessLedger(cfg Config) *DeviceAccessLedger {
	return &DeviceAccessLedger{cfg: cfg}
}

func (l *DeviceAccessLedger) CreateScope(name string) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) AddRule(scope string, rule Rule) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) RemoveRule(scope, ruleID string) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) Check(scope string, dev Device) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (l *DeviceAccessLedger) Rules(scope string) []Rule {
	return nil
}

func (l *DeviceAccessLedger) SetDefault(scope, action string) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) Inherit(parent, child string) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) Validate(rule Rule) error {
	return errNotImplemented
}

func (l *DeviceAccessLedger) Explain(scope string, dev Device) (Match, bool) {
	return Match{}, false
}

func (l *DeviceAccessLedger) Stats() Stats {
	return Stats{}
}

func (l *DeviceAccessLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *DeviceAccessLedger) Restore(data []byte) error {
	return errNotImplemented
}
