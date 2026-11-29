package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidProfile  = errors.New("profile requires id, proxy and non-negative weight")
	ErrProfileLimit    = errors.New("profile registry capacity reached")
	ErrUnknownProfile  = errors.New("profile not registered")
	ErrInvalidCapacity = errors.New("capacity must be positive")
	ErrCapacity        = errors.New("context capacity reached")
	ErrCapacityBusy    = errors.New("capacity cannot shrink below live contexts")
	ErrUnknownContext  = errors.New("context handle is not active")
	ErrQueueTimeout    = errors.New("timed out waiting for a context")
	ErrInvalidReason   = errors.New("recycle reason is required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Profile is the browser identity bound to every context of a job family.
type Profile struct {
	ID     string
	Proxy  string
	Weight int
}

// Job asks for a context of one profile.
type Job struct {
	ProfileID string
	Write     bool
	Wait      time.Duration
}

// Ctx is the handle returned to the caller.
type Ctx struct {
	ID         string
	ProfileID  string
	Write      bool
	Generation uint64
	CreatedAt  time.Time
	IdleSince  time.Time
}

// State is the lifecycle state of one context handle.
type State int

const (
	StateBusy State = iota
	StateIdle
	StateCrashed
)

// Stats summarises the pool at one point in time.
type Stats struct {
	Live          int
	Busy          int
	Idle          int
	Recycled      int
	Cleared       int
	QueueTimeouts int
	Waiters       int
}

// Config bounds the context pool. Zero values fall back to defaults.
type Config struct {
	Capacity    int
	PerProfile  int
	IdleTTL     time.Duration
	QueueWait   time.Duration
	MaxProfiles int
}

// BrowserContextPool leases isolated browser contexts per profile.
type BrowserContextPool struct {
	cfg Config
}

func NewBrowserContextPool(cfg Config) *BrowserContextPool {
	return &BrowserContextPool{cfg: cfg}
}

func (p *BrowserContextPool) SetNow(now time.Time) {
}

func (p *BrowserContextPool) SetProfile(id string, profile Profile) error {
	return errNotImplemented
}

func (p *BrowserContextPool) Acquire(job Job) (Ctx, error) {
	return Ctx{}, errNotImplemented
}

func (p *BrowserContextPool) Release(ctx Ctx, keep bool) error {
	return errNotImplemented
}

func (p *BrowserContextPool) Reset(ctx Ctx) error {
	return errNotImplemented
}

func (p *BrowserContextPool) Health(ctx Ctx) (State, error) {
	return StateBusy, errNotImplemented
}

func (p *BrowserContextPool) Recycle(ctx Ctx, reason string) error {
	return errNotImplemented
}

func (p *BrowserContextPool) Stats() Stats {
	return Stats{}
}

func (p *BrowserContextPool) SetCapacity(n int) error {
	return errNotImplemented
}

func (p *BrowserContextPool) Sweep(now time.Time) int {
	return 0
}

func (p *BrowserContextPool) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *BrowserContextPool) Restore(data []byte) error {
	return errNotImplemented
}

// IsRetryable reports whether the caller may retry the failed acquisition.
func IsRetryable(err error) bool {
	return false
}
