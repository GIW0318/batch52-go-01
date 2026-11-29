package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid planner config")
	ErrEmptyTargets    = errors.New("no quiesce targets")
	ErrInvalidTarget   = errors.New("invalid quiesce target")
	ErrDuplicateTarget = errors.New("duplicate quiesce target")
	ErrUnknownParent   = errors.New("unknown parent mount")
	ErrCycle           = errors.New("mount dependency cycle")
	ErrTooManyTargets  = errors.New("too many quiesce targets")
	ErrUnknownPlan     = errors.New("unknown plan")
	ErrInvalidState    = errors.New("invalid state transition")
	ErrFreezeFailed    = errors.New("freeze failed")
	ErrFreezeTimeout   = errors.New("freeze timed out")
	ErrThawFailed      = errors.New("thaw failed")
	ErrFlushFailed     = errors.New("flush failed")
	ErrNotFlushed      = errors.New("plan not flushed")
	ErrInvalidTag      = errors.New("invalid capture tag")
	ErrPointExpired    = errors.New("capture point expired")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	PhaseNew      = "new"
	PhaseQuiesced = "quiesced"
	PhaseFlushed  = "flushed"
	PhaseCaptured = "captured"
	PhaseFailed   = "failed"
	PhaseAborted  = "aborted"
)

// PlannerConfig carries the hard limits of one planner instance.
type PlannerConfig struct {
	MaxTargets int
	PointTTL   time.Duration
}

// Target is one mount to quiesce before a snapshot.
type Target struct {
	Path            string
	Parent          string
	Timeout         time.Duration
	Cost            time.Duration
	InitiallyFrozen bool
	FailFreeze      bool
	FailFreezeOnce  bool
	FailThaw        bool
	FailFlush       bool
}

// Plan is the stable identity of one quiesce round.
type Plan struct {
	ID      string
	Targets []string
}

// Order is the frozen dependency order returned by Plan.
type Order struct {
	Plan  Plan
	Paths []string
}

// Progress reports what one round actually did.
type Progress struct {
	PlanID    string
	Order     []string
	Frozen    []string
	Skipped   []string
	Flushed   []string
	Phase     string
	Duplicate bool
	Elapsed   time.Duration
}

// State is the durable phase of a plan plus the mounts touched by it.
type State struct {
	PlanID string
	Phase  string
	Frozen []string
	Thawed []string
	Reason string
}

// Point is one captured consistency point.
type Point struct {
	ID        string
	Tag       string
	PlanID    string
	Targets   []string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Report is the verdict of Point verification.
type Report struct {
	PointID string
	Valid   bool
	Targets int
	Issues  []string
}

// SnapshotQuiescePlanner freezes mounts around a consistency snapshot.
type SnapshotQuiescePlanner struct {
	cfg PlannerConfig
}

func NewSnapshotQuiescePlanner(cfg PlannerConfig) *SnapshotQuiescePlanner {
	return &SnapshotQuiescePlanner{cfg: cfg}
}

func (p *SnapshotQuiescePlanner) SetNow(now time.Time) {
}

func (p *SnapshotQuiescePlanner) Plan(targets []Target) (Order, error) {
	return Order{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Quiesce(plan Plan) (Progress, error) {
	return Progress{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Flush(plan Plan) (Progress, error) {
	return Progress{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Capture(plan Plan, tag string) (Point, error) {
	return Point{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Resume(plan Plan) (Progress, error) {
	return Progress{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Status(plan Plan) (State, error) {
	return State{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Abort(plan Plan, reason string) (State, error) {
	return State{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Verify(point Point) (Report, error) {
	return Report{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Recover() (State, error) {
	return State{}, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *SnapshotQuiescePlanner) Restore(data []byte) error {
	return errNotImplemented
}
