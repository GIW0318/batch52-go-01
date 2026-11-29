package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrProxyRequired  = errors.New("proxy id is required")
	ErrRegionRequired = errors.New("proxy region is required")
	ErrProxyExists    = errors.New("proxy already registered")
	ErrProxyNotFound  = errors.New("proxy not found")
	ErrProxyLeased    = errors.New("proxy still holds leases")
	ErrSiteRequired   = errors.New("site id is required")
	ErrTaskRequired   = errors.New("task id is required")
	ErrNoProxy        = errors.New("no available proxy")
	ErrLeaseNotFound  = errors.New("lease not found")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Outcome is the result reported when a lease is returned.
type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeHardFailure
	OutcomeSoftFailure
)

// AllocConfig bounds the proxy pool.
type AllocConfig struct {
	MaxLeasesPerProxy int
	StickyTTL         time.Duration
	CooldownBase      time.Duration
	CooldownCap       time.Duration
	WindowSize        int
	AllowCrossRegion  bool
}

// ProxySpec is one registered egress proxy.
type ProxySpec struct {
	ID        string
	Region    string
	Group     string
	LatencyMs int
}

// Requirement is one allocation request.
type Requirement struct {
	Site   string
	Task   string
	Region string
}

// Lease is one proxy reservation.
type Lease struct {
	ProxyID  string
	Site     string
	Task     string
	Token    string
	Degraded bool
	Sticky   bool
}

// ProxyHealth is the read only projection of one proxy.
type ProxyHealth struct {
	ID                  string
	Region              string
	Group               string
	Score               float64
	Leases              int
	Cooling             bool
	Draining            bool
	ConsecutiveFailures int
	HardFailures        int
	SoftFailures        int
	Successes           int
}

// PoolStats summarises the whole pool.
type PoolStats struct {
	Proxies  int
	Leased   int
	Cooling  int
	Draining int
	Degraded int
}

// ProxyPoolAllocator hands out egress proxies with health based cooldown.
type ProxyPoolAllocator struct {
	cfg AllocConfig
	now time.Time
}

func NewProxyPoolAllocator(cfg AllocConfig) *ProxyPoolAllocator {
	return &ProxyPoolAllocator{cfg: cfg}
}

func (a *ProxyPoolAllocator) SetNow(now time.Time) {
}

func (a *ProxyPoolAllocator) Add(spec ProxySpec) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) Remove(id string) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) SetAffinity(site, group string) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) Acquire(req Requirement) (Lease, error) {
	return Lease{}, errNotImplemented
}

func (a *ProxyPoolAllocator) Release(lease Lease, outcome Outcome) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) Report(id string) (ProxyHealth, bool) {
	return ProxyHealth{}, false
}

func (a *ProxyPoolAllocator) Health(id string) (float64, bool) {
	return 0, false
}

func (a *ProxyPoolAllocator) Drain(id string) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) Activate(id string) error {
	return errNotImplemented
}

func (a *ProxyPoolAllocator) Stats() PoolStats {
	return PoolStats{}
}

func (a *ProxyPoolAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *ProxyPoolAllocator) Restore(data []byte) error {
	return errNotImplemented
}
