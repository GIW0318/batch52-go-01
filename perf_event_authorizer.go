package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPolicy         = errors.New("invalid tenant policy")
	ErrDuplicatePolicy       = errors.New("tenant policy already set")
	ErrUnknownTenant         = errors.New("tenant has no policy")
	ErrUnauthorizedRequester = errors.New("requester is not allowed for this tenant")
	ErrEventDenied           = errors.New("event type is not permitted")
	ErrKernelDenied          = errors.New("kernel sampling is not permitted")
	ErrSampleHzTooHigh       = errors.New("sample rate above policy ceiling")
	ErrSampleBudget          = errors.New("aggregate sample budget exceeded")
	ErrInvalidSampleHz       = errors.New("sample rate is negative")
	ErrCounterQuota          = errors.New("tenant counter quota exceeded")
	ErrCounterNotFound       = errors.New("counter not found")
	ErrNoSuchTarget          = errors.New("target process is not tracked")
	ErrTenantLeaked          = errors.New("tenant has leaked counters")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// Event types the authorizer knows about.
const (
	EventCPUCycles = "cpu-cycles"
	EventCacheMiss = "cache-misses"
	EventSyscall   = "syscall-trace"
)

// TenantPolicy is the per-tenant budget and allow list.
type TenantPolicy struct {
	Tenant            string
	AllowedEvents     []string
	AllowedRequesters []string
	AllowKernel       bool
	MaxCounters       int
	MaxSampleHz       int
	MaxAggregateHz    int
}

// Target is one observable process identity.
type Target struct {
	PID int
	UID int
}

// OpenRequest is one counter allocation request.
type OpenRequest struct {
	Tenant    string
	Requester string
	PID       int
	EventType string
	Kernel    bool
	SampleHz  int
}

// TenantMeter reports the current tenant ledger.
type TenantMeter struct {
	Tenant     string
	Counters   int
	ActiveHz   int
	Opened     int
	Closed     int
	SampleLoss int
	Leaked     int
	Rejections map[string]int
}

// AuthorizerConfig carries the settlement window and the global ceiling.
type AuthorizerConfig struct {
	SettlementWindow     time.Duration
	MaxCountersPerTenant int
}

// AuthorizerStats exposes the authorizer ledger.
type AuthorizerStats struct {
	Tenants  int
	Targets  int
	Counters int
	Leaked   int
}

// PerfEventAuthorizer authorizes counter opens and tracks tenant budgets.
type PerfEventAuthorizer struct {
	cfg AuthorizerConfig
}

func NewPerfEventAuthorizer(cfg AuthorizerConfig) *PerfEventAuthorizer {
	return &PerfEventAuthorizer{cfg: cfg}
}

func (a *PerfEventAuthorizer) SetNow(now time.Time) {
}

func (a *PerfEventAuthorizer) SetPolicy(p TenantPolicy) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) TrackTarget(t Target) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) SwitchIdentity(pid, uid int) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) Open(req OpenRequest) (int, error) {
	return 0, errNotImplemented
}

func (a *PerfEventAuthorizer) Close(counterID int) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) Adjust(counterID int, hz int) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) ExitTarget(pid int) int {
	return 0
}

func (a *PerfEventAuthorizer) Sweep() int {
	return 0
}

func (a *PerfEventAuthorizer) NoteLoss(counterID int, lost int) error {
	return errNotImplemented
}

func (a *PerfEventAuthorizer) Meter(tenant string) (TenantMeter, error) {
	return TenantMeter{}, errNotImplemented
}

func (a *PerfEventAuthorizer) DeleteTenant(tenant string) int {
	return 0
}

func (a *PerfEventAuthorizer) Settle() int {
	return 0
}

func (a *PerfEventAuthorizer) Stats() AuthorizerStats {
	return AuthorizerStats{}
}

func (a *PerfEventAuthorizer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *PerfEventAuthorizer) Restore(data []byte) error {
	return errNotImplemented
}
