package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// PolkitActionArbiter evaluates rules and manages temporary grants.
type PolkitActionArbiter struct {
	cfg ArbiterConfig
}

func NewPolkitActionArbiter(cfg ArbiterConfig) *PolkitActionArbiter {
	return &PolkitActionArbiter{cfg: cfg}
}

func (a *PolkitActionArbiter) SetNow(now time.Time) {
}

func (a *PolkitActionArbiter) AddAction(p ActionPolicy) error {
	return errNotImplemented
}

func (a *PolkitActionArbiter) AddRule(r Rule) error {
	return errNotImplemented
}

func (a *PolkitActionArbiter) RuleCount() int {
	return 0
}

func (a *PolkitActionArbiter) Check(s Subject, action string, details map[string]string) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (a *PolkitActionArbiter) Explain(s Subject, action string, details map[string]string) ([]Explanation, error) {
	return nil, errNotImplemented
}

func (a *PolkitActionArbiter) Issue(s Subject, action string, uses int, ttl time.Duration) (Lease, error) {
	return Lease{}, errNotImplemented
}

func (a *PolkitActionArbiter) Consume(leaseID string, s Subject, action string) error {
	return errNotImplemented
}

func (a *PolkitActionArbiter) LeaseStatus(leaseID string) (LeaseStatus, bool) {
	return LeaseStatus{}, false
}

func (a *PolkitActionArbiter) Revoke(subjectID string) int {
	return 0
}

func (a *PolkitActionArbiter) RevokeAction(action string) int {
	return 0
}

func (a *PolkitActionArbiter) EndSession(sessionID string) int {
	return 0
}

func (a *PolkitActionArbiter) Stats() ArbiterStats {
	return ArbiterStats{}
}

func (a *PolkitActionArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *PolkitActionArbiter) Restore(data []byte) error {
	return errNotImplemented
}
