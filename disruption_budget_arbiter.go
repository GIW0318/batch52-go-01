package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrNamespaceBlank  = errors.New("namespace is blank")
	ErrBudgetNameBlank = errors.New("budget name is blank")
	ErrBudgetInvalid   = errors.New("budget value is negative")
	ErrBudgetEmpty     = errors.New("either minAvailable or maxUnavailable is required")
	ErrBudgetConflict  = errors.New("minAvailable and maxUnavailable are mutually exclusive")
	ErrBudgetNotFound  = errors.New("budget not found")
	ErrPodNameBlank    = errors.New("pod name is blank")
	ErrPodExists       = errors.New("pod already registered")
	ErrPodNotFound     = errors.New("pod not found")
	ErrPodLimit        = errors.New("pod limit reached")
	ErrNodeBlank       = errors.New("node name is blank")
	ErrNodeUnknown     = errors.New("node has no registered pods")
	ErrWindowInvalid   = errors.New("maintenance window is invalid")
	ErrOutsideWindow   = errors.New("eviction outside maintenance window")
	ErrBudgetBlocked   = errors.New("disruption budget would be violated")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// MaxPodsPerBudget is the hard cap on pods tracked by one budget.
const MaxPodsPerBudget = 256

// Decision reasons reported by Evict and Drain.
const (
	ReasonAllowed          = "allowed"
	ReasonMinAvailable     = "ready pods would drop below minAvailable"
	ReasonMaxUnavailable   = "unavailable pods would exceed maxUnavailable"
	ReasonAlreadyDisrupted = "pod already carries an eviction reservation"
)

// Budget is one disruption budget definition.
type Budget struct {
	Namespace      string
	Name           string
	MinAvailable   int
	MaxUnavailable int
}

// Pod is one pod registered against a budget.
type Pod struct {
	Namespace string
	Name      string
	Pod       string
	Node      string
	Ready     bool
	Disrupted bool
}

// Decision is the outcome of a single eviction request.
type Decision struct {
	Namespace string
	Budget    string
	Pod       string
	Allowed   bool
	Reason    string
	At        int64
	Available int
	Disrupted int
}

// State is the externally visible usage of one budget.
type State struct {
	Namespace      string
	Name           string
	MinAvailable   int
	MaxUnavailable int
	Total          int
	Ready          int
	Disrupted      int
	Available      int
	HasWindow      bool
	WindowFrom     int64
	WindowTo       int64
}

// DisruptionBudgetArbiter arbitrates voluntary evictions per budget.
type DisruptionBudgetArbiter struct {
}

func NewDisruptionBudgetArbiter() *DisruptionBudgetArbiter {
	return &DisruptionBudgetArbiter{}
}

func (a *DisruptionBudgetArbiter) SetBudget(namespace, name string, minAvailable int, maxUnavailable int) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) Register(namespace, name, pod string, ready bool) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) SetNode(namespace, name, pod, node string) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) MarkReady(namespace, name, pod string, ready bool) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) Evict(namespace, name, pod string, at int64) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (a *DisruptionBudgetArbiter) Drain(node string, at int64) ([]Decision, error) {
	return nil, errNotImplemented
}

func (a *DisruptionBudgetArbiter) Window(namespace, name string, from, to int64) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) ClearWindow(namespace, name string) error {
	return errNotImplemented
}

func (a *DisruptionBudgetArbiter) State(namespace, name string) (State, error) {
	return State{}, errNotImplemented
}

func (a *DisruptionBudgetArbiter) Pods(namespace, name string) ([]Pod, error) {
	return nil, errNotImplemented
}

func (a *DisruptionBudgetArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *DisruptionBudgetArbiter) Restore(data []byte) error {
	return errNotImplemented
}
