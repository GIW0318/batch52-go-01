package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidProxy   = errors.New("proxy requires id, host and region")
	ErrInvalidRegion  = errors.New("region is required")
	ErrInvalidHost    = errors.New("site host is required")
	ErrInvalidQuota   = errors.New("quota must be positive")
	ErrDuplicateProxy = errors.New("proxy already registered")
	ErrProxyLimit     = errors.New("proxy capacity reached")
	ErrUnknownProxy   = errors.New("proxy not registered")
	ErrUnknownLease   = errors.New("lease is not active")
	ErrNoProxy        = errors.New("no eligible proxy for site")
	ErrQuotaExceeded  = errors.New("region lease quota exceeded")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Region names the network region of an exit.
type Region string

const (
	RegionAny Region = ""
	RegionCN  Region = "cn"
	RegionUS  Region = "us"
	RegionEU  Region = "eu"
)

// Outcome is the result reported for one finished lease.
type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeTimeout
	OutcomeConnError
	OutcomeBlocked
)

// Proxy is one registered exit.
type Proxy struct {
	ID     string
	Host   string
	Region Region
}

// Lease is the grant handed to one crawler worker.
type Lease struct {
	ID         string
	ProxyID    string
	Host       string
	Region     Region
	Generation uint64
	ExpiresAt  time.Time
}

// Stats is a point-in-time summary of the pool.
type Stats struct {
	Proxies      int
	Leased       int
	Healthy      int
	Backoff      int
	Banned       int
	Reclaimed    int
	QuotaRejects int
}

// Config bounds the pool. Zero values fall back to the documented defaults.
type Config struct {
	MaxProxies    int
	MaxPerSite    int
	LeaseTTL      time.Duration
	FailThreshold int
	BackoffBase   time.Duration
	BackoffMax    time.Duration
	DefaultQuota  int
	SiteBan       time.Duration
}

// ProxyPoolBroker hands out exits, tracks their health and enforces quotas.
type ProxyPoolBroker struct {
	cfg Config
}

func NewProxyPoolBroker(cfg Config) *ProxyPoolBroker {
	return &ProxyPoolBroker{cfg: cfg}
}

func (b *ProxyPoolBroker) SetNow(now time.Time) {
}

func (b *ProxyPoolBroker) Register(p Proxy) error {
	return errNotImplemented
}

func (b *ProxyPoolBroker) Lease(host string, need Region) (Lease, error) {
	return Lease{}, errNotImplemented
}

func (b *ProxyPoolBroker) Report(id string, outcome Outcome) error {
	return errNotImplemented
}

func (b *ProxyPoolBroker) Release(lease Lease) error {
	return errNotImplemented
}

func (b *ProxyPoolBroker) Ban(id string, d time.Duration) error {
	return errNotImplemented
}

func (b *ProxyPoolBroker) SetQuota(region string, n int) error {
	return errNotImplemented
}

func (b *ProxyPoolBroker) Score(id string) (int, error) {
	return 0, errNotImplemented
}

func (b *ProxyPoolBroker) Stats() Stats {
	return Stats{}
}

func (b *ProxyPoolBroker) Sweep(now time.Time) int {
	return 0
}

func (b *ProxyPoolBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (b *ProxyPoolBroker) Restore(data []byte) error {
	return errNotImplemented
}
