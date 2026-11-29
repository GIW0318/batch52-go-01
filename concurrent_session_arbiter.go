package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSubject  = errors.New("invalid subject")
	ErrInvalidTenant   = errors.New("invalid tenant")
	ErrSessionNotFound = errors.New("session not found")
	ErrForeignSubject  = errors.New("session belongs to another subject")
	ErrNoEvictable     = errors.New("no evictable session for subject")
	ErrTenantQuota     = errors.New("tenant session quota exhausted")
	ErrInvalidPolicy   = errors.New("invalid session policy")
	ErrReasonRequired  = errors.New("reason required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// SessionRegistered is reported on a decision that created a fresh session.
const SessionRegistered = "registered"

// SessionEvictedOldest is reported when a fresh session replaced the least
// recently active session of the same subject.
const SessionEvictedOldest = "evicted_oldest"

// Defaults applied when the arbiter configuration leaves a field unset.
const (
	DefaultUserLimit     = 5
	DefaultTenantLimit   = 20
	DefaultTouchInterval = 30 * time.Second
	DefaultIdleTTL       = 30 * time.Minute
)

// ArbiterConfig carries the tenant-wide defaults of the ledger.
type ArbiterConfig struct {
	UserLimit     int
	TenantLimit   int
	TouchInterval time.Duration
	IdleTTL       time.Duration
}

// Policy overrides the default limits for a single tenant.
type Policy struct {
	UserLimit   int
	TenantLimit int
	IdleTTL     time.Duration
}

// SessionSpec is the client supplied description of a requested session.
type SessionSpec struct {
	Client          string
	Key             string
	Protected       bool
	ProtectedReason string
}

// Session is one occupied seat in the ledger.
type Session struct {
	ID              string
	Subject         string
	Tenant          string
	Client          string
	Key             string
	Protected       bool
	ProtectedReason string
	CreatedAt       time.Time
	LastActive      time.Time
}

// Decision is the outcome of a registration attempt.
type Decision struct {
	Allowed   bool
	SessionID string
	Evicted   []string
	Reason    string
}

// Usage reports the tenant wide occupancy of the ledger.
type Usage struct {
	Tenant      string
	Total       int
	Protected   int
	UserLimit   int
	TenantLimit int
	Remaining   int
}

// ConcurrentSessionArbiter keeps the per-subject and per-tenant session seats.
type ConcurrentSessionArbiter struct {
	cfg ArbiterConfig
}

// NewConcurrentSessionArbiter builds an empty ledger with the given defaults.
func NewConcurrentSessionArbiter(cfg ArbiterConfig) *ConcurrentSessionArbiter {
	return &ConcurrentSessionArbiter{cfg: cfg}
}

// SetNow injects the clock used by registration, touch and eviction.
func (a *ConcurrentSessionArbiter) SetNow(now time.Time) {
}

// Register occupies a seat for the subject inside the tenant.
func (a *ConcurrentSessionArbiter) Register(subject, tenant string, spec SessionSpec) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Touch refreshes the activity time of a session owned by the subject.
func (a *ConcurrentSessionArbiter) Touch(subject, sessionID string) error {
	return errNotImplemented
}

// Release frees a single session by identifier.
func (a *ConcurrentSessionArbiter) Release(sessionID string) error {
	return errNotImplemented
}

// SetPolicy replaces the limits applied to fresh registrations of a tenant.
func (a *ConcurrentSessionArbiter) SetPolicy(tenant string, p Policy) error {
	return errNotImplemented
}

// Terminate drops one session of the subject after checking ownership.
func (a *ConcurrentSessionArbiter) Terminate(subject, sessionID, reason string) error {
	return errNotImplemented
}

// TerminateAll drops every session of the subject and reports the count.
func (a *ConcurrentSessionArbiter) TerminateAll(subject, reason string) (int, error) {
	return 0, errNotImplemented
}

// Occupancy reports the tenant wide seat usage.
func (a *ConcurrentSessionArbiter) Occupancy(tenant string) (Usage, error) {
	return Usage{}, errNotImplemented
}

// Candidates lists the sessions of the subject ordered by activity.
func (a *ConcurrentSessionArbiter) Candidates(subject string) ([]Session, error) {
	return nil, errNotImplemented
}

// Session returns one session snapshot by identifier.
func (a *ConcurrentSessionArbiter) Session(id string) (Session, bool) {
	return Session{}, false
}

// Sweep drops idle unprotected sessions and reports the count.
func (a *ConcurrentSessionArbiter) Sweep(now time.Time) int {
	return 0
}

// Snapshot serialises the ledger together with the tenant policies.
func (a *ConcurrentSessionArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (a *ConcurrentSessionArbiter) Restore(data []byte) error {
	return errNotImplemented
}
