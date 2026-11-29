package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDep     = errors.New("invalid dependency name")
	ErrInvalidConfig  = errors.New("invalid breaker configuration")
	ErrDuplicateDep   = errors.New("dependency already registered")
	ErrUnknownDep     = errors.New("dependency not registered")
	ErrCircuitOpen    = errors.New("circuit is open")
	ErrProbeExhausted = errors.New("half-open probe quota exhausted")
	ErrInvalidTicket  = errors.New("unknown ticket")
	ErrTicketUsed     = errors.New("ticket already used")
	ErrTicketExpired  = errors.New("ticket expired")
	ErrStaleTicket    = errors.New("ticket belongs to a stale state")
	ErrInvalidKind    = errors.New("failure kind is blank")
	ErrInvalidReason  = errors.New("trip reason is blank")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// State is one breaker state.
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

// Config carries the per-dependency breaker settings.
type Config struct {
	WindowSize        int
	MinRequests       int
	FailureRatio      float64
	OpenBackoff       time.Duration
	HalfOpenProbes    int
	HalfOpenSuccesses int
	TicketTTL         time.Duration
	IgnoredKinds      []string
}

// Ticket is a single admitted call.
type Ticket struct {
	ID        string
	Dep       string
	ExpiresAt time.Time
	HalfOpen  bool
}

// Stats reports registry counters.
type Stats struct {
	Deps      int
	Issued    int64
	Successes int64
	Failures  int64
	Ignored   int64
	Rejected  int64
	Trips     int64
}

// CircuitBreakerRegistry owns the breaker state of several dependencies.
type CircuitBreakerRegistry struct {
	mu sync.Mutex
}

func NewCircuitBreakerRegistry() *CircuitBreakerRegistry {
	return &CircuitBreakerRegistry{}
}

func (r *CircuitBreakerRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
}

func (r *CircuitBreakerRegistry) Register(dep string, cfg Config) error {
	return errNotImplemented
}

func (r *CircuitBreakerRegistry) Allow(dep string, at time.Time) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (r *CircuitBreakerRegistry) Success(ticket string) error {
	return errNotImplemented
}

func (r *CircuitBreakerRegistry) Failure(ticket string, kind string) error {
	return errNotImplemented
}

func (r *CircuitBreakerRegistry) State(dep string, at time.Time) (State, error) {
	return "", errNotImplemented
}

func (r *CircuitBreakerRegistry) Trip(dep, reason string) error {
	return errNotImplemented
}

func (r *CircuitBreakerRegistry) Reset(dep string) error {
	return errNotImplemented
}

func (r *CircuitBreakerRegistry) HalfOpenQuota(dep string) (int, error) {
	return 0, errNotImplemented
}

func (r *CircuitBreakerRegistry) Stats() Stats {
	return Stats{}
}

func (r *CircuitBreakerRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *CircuitBreakerRegistry) Restore(data []byte) error {
	return errNotImplemented
}
