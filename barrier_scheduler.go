package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidResource   = errors.New("invalid resource declaration")
	ErrInvalidLifetime   = errors.New("invalid resource lifetime")
	ErrDuplicateResource = errors.New("duplicate resource")
	ErrUnknownResource   = errors.New("unknown resource")
	ErrResourceLimit     = errors.New("resource count limit exceeded")
	ErrInvalidUsage      = errors.New("invalid resource usage state")
	ErrPassLimit         = errors.New("pass count limit exceeded")
	ErrUnknownPass       = errors.New("pass is not listed in the build order")
	ErrInvalidAlias      = errors.New("invalid alias pair")
	ErrAliasOverlap      = errors.New("alias lifetimes overlap")
	ErrAliasLimit        = errors.New("alias group limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	// BarrierTransition is a state only transition inside one queue.
	BarrierTransition = "transition"
	// BarrierRelease hands a resource out of its current queue.
	BarrierRelease = "release"
	// BarrierAcquire takes a resource ownership on a new queue.
	BarrierAcquire = "acquire"

	// IssueLifetime flags a use outside the declared lifetime.
	IssueLifetime = "usage-outside-lifetime"
	// IssueUnknownPass flags a recorded use on a pass missing from the order.
	IssueUnknownPass = "pass-not-listed"
)

// Resource is declared once per frame together with its lifetime range.
// First and Last are inclusive pass indexes; ReadState is the state every
// read expects the resource to be in.
type Resource struct {
	ID        string
	First     int
	Last      int
	ReadState string
}

// Usage is one resource state together with the queue that owns it.
type Usage struct {
	State string
	Queue string
}

// Pass is one render pass in build order; Queue may be empty when the queue
// was assigned with SetQueue.
type Pass struct {
	ID    string
	Queue string
}

// Barrier is one emitted barrier.
type Barrier struct {
	PassID string
	ResID  string
	Kind   string
	From   string
	To     string
	Queue  string
}

// Reason explains one barrier of a resource.
type Reason struct {
	PassID string
	Kind   string
	From   string
	To     string
}

// Issue is one validation finding.
type Issue struct {
	Code   string
	ResID  string
	PassID string
}

// BarrierScheduler owns the resource declarations, alias groups and the
// recorded per pass usage.
type BarrierScheduler struct{}

// NewBarrierScheduler returns an empty scheduler.
func NewBarrierScheduler() *BarrierScheduler {
	return &BarrierScheduler{}
}

// Declare registers a resource with its initial usage.
func (s *BarrierScheduler) Declare(res Resource, usage Usage) error {
	return errNotImplemented
}

// Read records that a pass reads a resource.
func (s *BarrierScheduler) Read(passID, resID string) error {
	return errNotImplemented
}

// Write records that a pass writes a resource in the given usage.
func (s *BarrierScheduler) Write(passID, resID string, usage Usage) error {
	return errNotImplemented
}

// Build derives the barrier list for one pass order.
func (s *BarrierScheduler) Build(passes []Pass) ([]Barrier, error) {
	return nil, errNotImplemented
}

// Alias groups two resources whose lifetimes must not overlap.
func (s *BarrierScheduler) Alias(a, b string) error {
	return errNotImplemented
}

// SetQueue assigns the queue of a pass when Pass.Queue is empty.
func (s *BarrierScheduler) SetQueue(passID, queue string) error {
	return errNotImplemented
}

// Explain reports the barriers emitted for one resource.
func (s *BarrierScheduler) Explain(resID string) ([]Reason, error) {
	return nil, errNotImplemented
}

// Validate reports declaration and usage problems.
func (s *BarrierScheduler) Validate() ([]Issue, error) {
	return nil, errNotImplemented
}

// Reset clears the frame records and keeps declarations and aliases.
func (s *BarrierScheduler) Reset() error {
	return errNotImplemented
}

// SetMaxPasses caps the number of recorded passes.
func (s *BarrierScheduler) SetMaxPasses(n int) error {
	return errNotImplemented
}

// SetMaxResources caps the number of declared resources.
func (s *BarrierScheduler) SetMaxResources(n int) error {
	return errNotImplemented
}

// SetMaxAliasGroups caps the number of alias groups.
func (s *BarrierScheduler) SetMaxAliasGroups(n int) error {
	return errNotImplemented
}

// Snapshot serialises declarations, alias groups and limits.
func (s *BarrierScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the scheduler contents from a snapshot payload.
func (s *BarrierScheduler) Restore(data []byte) error {
	return errNotImplemented
}
