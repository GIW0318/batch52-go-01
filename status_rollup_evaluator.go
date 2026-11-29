package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidComponent   = errors.New("invalid component")
	ErrDuplicateComponent = errors.New("duplicate component")
	ErrComponentLimit     = errors.New("component limit reached")
	ErrUnknownComponent   = errors.New("unknown component")
	ErrEdgeLimit          = errors.New("dependency edge limit reached")
	ErrDuplicateEdge      = errors.New("duplicate dependency edge")
	ErrCycle              = errors.New("dependency cycle")
	ErrInvalidSignal      = errors.New("invalid signal")
	ErrInvalidPolicy      = errors.New("invalid rollup policy")
	ErrInvalidMaintenance = errors.New("invalid maintenance window")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Status is the externally published state of a component.
type Status string

// Status values understood by the evaluator.
const (
	StatusOK          Status = "ok"
	StatusDegraded    Status = "degraded"
	StatusOutage      Status = "outage"
	StatusMaintenance Status = "maintenance"
	StatusUnknown     Status = "unknown"
)

// Component declares one node of the dependency graph.
type Component struct {
	ID           string
	OptionalDeps []string
}

// Signal is one reported state with its observation time.
type Signal struct {
	Level Status
	At    time.Time
}

// Policy controls freshness and state transition hysteresis.
type Policy struct {
	MinHits  int
	Sustain  time.Duration
	FreshFor time.Duration
}

// Stats reports evaluator counters.
type Stats struct {
	Components  int
	Edges       int
	Reports     int
	Transitions int
	Flaps       int
}

// StatusRollupEvaluator aggregates component signals along dependency edges.
type StatusRollupEvaluator struct{}

// NewStatusRollupEvaluator creates an empty evaluator; non-positive maxComponents selects the default.
func NewStatusRollupEvaluator(maxComponents int, p Policy) *StatusRollupEvaluator {
	return &StatusRollupEvaluator{}
}

// SetNow sets the clock used by StatusOf and maintenance checks.
func (e *StatusRollupEvaluator) SetNow(now time.Time) {}

// AddComponent registers one component.
func (e *StatusRollupEvaluator) AddComponent(c Component) error {
	return errNotImplemented
}

// AddEdge declares that from depends on to.
func (e *StatusRollupEvaluator) AddEdge(from, to string) error {
	return errNotImplemented
}

// Report records one signal for a component.
func (e *StatusRollupEvaluator) Report(component string, signal Signal, at time.Time) error {
	return errNotImplemented
}

// StatusOf returns the externally published status of one component.
func (e *StatusRollupEvaluator) StatusOf(component string) (Status, error) {
	return "", errNotImplemented
}

// Evaluate rolls the graph up and returns the overall status at the given time.
func (e *StatusRollupEvaluator) Evaluate(at time.Time) (Status, error) {
	return "", errNotImplemented
}

// SetPolicy replaces the freshness and hysteresis policy.
func (e *StatusRollupEvaluator) SetPolicy(p Policy) error {
	return errNotImplemented
}

// Maintenance pins a component in maintenance until the given time.
func (e *StatusRollupEvaluator) Maintenance(component string, until time.Time) error {
	return errNotImplemented
}

// Cycle reports a dependency cycle when one exists.
func (e *StatusRollupEvaluator) Cycle() ([]string, bool) {
	return nil, false
}

// Stats returns a copy of the evaluator counters.
func (e *StatusRollupEvaluator) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole evaluator state.
func (e *StatusRollupEvaluator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole evaluator state from a snapshot payload.
func (e *StatusRollupEvaluator) Restore(data []byte) error {
	return errNotImplemented
}
