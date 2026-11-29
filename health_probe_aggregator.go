package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidName       = errors.New("invalid name")
	ErrDuplicate         = errors.New("duplicate definition")
	ErrUnknownComponent  = errors.New("unknown component")
	ErrUnknownProbe      = errors.New("unknown probe")
	ErrInvalidProbe      = errors.New("invalid probe definition")
	ErrInvalidThreshold  = errors.New("invalid threshold")
	ErrInvalidDependency = errors.New("invalid dependency")
	ErrUnknownDependency = errors.New("unknown dependency")
	ErrInvalidSilence    = errors.New("invalid silence deadline")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrOutOfOrderSample  = errors.New("out of order sample")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	StatusUnknown   = "unknown"
	StatusHealthy   = "healthy"
	StatusDegraded  = "degraded"
	StatusUnhealthy = "unhealthy"

	ProbeLiveness  = "liveness"
	ProbeReadiness = "readiness"
	ProbeBlackbox  = "blackbox"

	MaxComponents         = 64
	MaxProbesPerComponent = 16
	MaxDependencyDepth    = 8
	MaxHistory            = 512
)

// Component is one monitored component. Optional marks a component that may be
// absent without turning its dependents unhealthy.
type Component struct {
	Name     string
	Optional bool
}

// Probe is one health probe bound to a component.
type Probe struct {
	Name      string
	Component string
	Kind      string
	TimeoutMs int64
}

// Result is one probe sample.
type Result struct {
	OK bool
	At int64
}

// Threshold controls consecutive sample counting and flap suppression.
type Threshold struct {
	Successes    int
	Failures     int
	FlapWindowMs int64
	FlapLimit    int
}

// ProbeState is the per-probe view inside a report.
type ProbeState struct {
	Probe           string
	OK              bool
	At              int64
	ConsecutiveOK   int
	ConsecutiveFail int
}

// Health is the aggregated conclusion for one component at a point in time.
type Health struct {
	Component string
	Status    string
	Since     int64
	Reason    string
}

// Transition is one recorded status change.
type Transition struct {
	Component string
	From      string
	To        string
	At        int64
	Notified  bool
}

// Report explains the current per-probe state of one component.
type Report struct {
	Component    string
	Status       string
	Probes       []ProbeState
	Dependencies []string
}

// HealthProbeAggregator aggregates liveness, readiness and blackbox probes.
type HealthProbeAggregator struct {
}

// NewHealthProbeAggregator returns an empty aggregator.
func NewHealthProbeAggregator() *HealthProbeAggregator {
	return &HealthProbeAggregator{}
}

// DefineComponent registers one component.
func (a *HealthProbeAggregator) DefineComponent(c Component) error {
	return errNotImplemented
}

// DefineProbe registers one probe against an existing component.
func (a *HealthProbeAggregator) DefineProbe(p Probe) error {
	return errNotImplemented
}

// Report feeds one probe sample into the aggregator.
func (a *HealthProbeAggregator) Report(probe string, r Result) error {
	return errNotImplemented
}

// Health returns the aggregated health of one component at the given time.
func (a *HealthProbeAggregator) Health(component string, at int64) (Health, error) {
	return Health{}, errNotImplemented
}

// SetDependencies replaces the dependency list of one component.
func (a *HealthProbeAggregator) SetDependencies(component string, deps []string) error {
	return errNotImplemented
}

// Silence suppresses notifications for a component until the given time.
func (a *HealthProbeAggregator) Silence(component string, until int64) error {
	return errNotImplemented
}

// SetThreshold replaces the consecutive-count and flap policy.
func (a *HealthProbeAggregator) SetThreshold(t Threshold) error {
	return errNotImplemented
}

// History returns transitions whose timestamps fall in the inclusive range.
func (a *HealthProbeAggregator) History(component string, from, to int64) ([]Transition, error) {
	return nil, errNotImplemented
}

// Explain returns the probe level report of one component.
func (a *HealthProbeAggregator) Explain(component string) (Report, error) {
	return Report{}, errNotImplemented
}

// Components lists defined component names in ascending order.
func (a *HealthProbeAggregator) Components() []string {
	return nil
}

// Snapshot serialises the whole aggregator state.
func (a *HealthProbeAggregator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole aggregator state from a snapshot payload.
func (a *HealthProbeAggregator) Restore(data []byte) error {
	return errNotImplemented
}
