package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidResource   = errors.New("invalid resource")
	ErrUnknownResource   = errors.New("unknown resource")
	ErrInvalidSpec       = errors.New("invalid spec")
	ErrInvalidMode       = errors.New("invalid mode")
	ErrInvalidIgnore     = errors.New("invalid ignore path")
	ErrInvalidGeneration = errors.New("invalid generation")
	ErrStalePlan         = errors.New("stale plan")
	ErrReportMode        = errors.New("writeback disabled in report mode")
	ErrUnknownPlan       = errors.New("unknown plan")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Mode selects between observation only and controlled writeback.
type Mode string

const (
	ModeReport Mode = "report"
	ModeAuto   Mode = "auto"

	ClassSensitive = "sensitive"
	ClassImmutable = "immutable"
	ClassMutable   = "mutable"

	MaxResources   = 64
	MaxFields      = 32
	MaxIgnorePaths = 16
	MaxHistory     = 128
)

// Spec is one side of a configuration comparison.
type Spec struct {
	Fields    map[string]string
	Defaults  map[string]string
	Immutable []string
}

// Change is one field level difference.
type Change struct {
	Path     string
	Desired  string
	Observed string
	Class    string
}

// Plan is the writeback plan bound to one desired generation.
type Plan struct {
	ID         string
	Kind       string
	Name       string
	Generation int64
	Changes    []Change
}

// Result is the outcome of applying one plan.
type Result struct {
	PlanID     string
	Applied    []Change
	Generation int64
}

// Drift is one recorded drift observation.
type Drift struct {
	Kind       string
	Name       string
	Generation int64
	At         int64
	Changes    []Change
}

// ConfigDriftReconciler compares desired and observed configuration.
type ConfigDriftReconciler struct {
}

// NewConfigDriftReconciler returns an empty reconciler in report mode.
func NewConfigDriftReconciler() *ConfigDriftReconciler {
	return &ConfigDriftReconciler{}
}

// SetDesired registers or updates the desired spec of one resource.
func (r *ConfigDriftReconciler) SetDesired(kind, name string, spec Spec) error {
	return errNotImplemented
}

// Report records the observed spec of one resource.
func (r *ConfigDriftReconciler) Report(kind, name string, observed Spec, at int64) error {
	return errNotImplemented
}

// Diff returns the drift of one resource sorted by path.
func (r *ConfigDriftReconciler) Diff(kind, name string) ([]Change, error) {
	return nil, errNotImplemented
}

// Plan builds the writeback plan of one resource.
func (r *ConfigDriftReconciler) Plan(kind, name string) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Apply executes one previously built plan.
func (r *ConfigDriftReconciler) Apply(planID string) (Result, error) {
	return Result{}, errNotImplemented
}

// Ignore adds one ignored path to a resource.
func (r *ConfigDriftReconciler) Ignore(kind, name, path string) error {
	return errNotImplemented
}

// SetMode switches between observation only and controlled writeback.
func (r *ConfigDriftReconciler) SetMode(mode Mode) error {
	return errNotImplemented
}

// History returns the recorded drift observations of one resource.
func (r *ConfigDriftReconciler) History(kind, name string) ([]Drift, error) {
	return nil, errNotImplemented
}

// Ack records a member acknowledgement for one desired generation.
func (r *ConfigDriftReconciler) Ack(kind, name string, gen int64) error {
	return errNotImplemented
}

// Snapshot serialises the whole reconciler state.
func (r *ConfigDriftReconciler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole reconciler state from a snapshot payload.
func (r *ConfigDriftReconciler) Restore(data []byte) error {
	return errNotImplemented
}
