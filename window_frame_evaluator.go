package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

const (
	FrameRows  = "ROWS"
	FrameRange = "RANGE"

	BoundUnboundedPreceding = "unbounded_preceding"
	BoundCurrentRow         = "current_row"
	BoundPreceding          = "preceding"
	BoundFollowing          = "following"
	BoundUnboundedFollowing = "unbounded_following"

	NullsFirst = "first"
	NullsLast  = "last"

	AggSum   = "sum"
	AggCount = "count"
	AggMin   = "min"
	AggMax   = "max"
	AggAvg   = "avg"

	MaxPartitions    = 16
	DefaultRetention = 4096
)

type RankMethod string

const (
	RankSkip  RankMethod = "skip"
	RankDense RankMethod = "dense"
)

var (
	ErrWindowExists         = errors.New("window already defined")
	ErrUnknownWindow        = errors.New("unknown window")
	ErrEmptyOrderBy         = errors.New("order by is empty")
	ErrInvalidFrameMode     = errors.New("invalid frame mode")
	ErrInvalidNullsPosition = errors.New("invalid nulls position")
	ErrInvalidBoundKind     = errors.New("invalid frame bound kind")
	ErrInvalidOffset        = errors.New("invalid frame offset")
	ErrInvalidAgg           = errors.New("invalid aggregate")
	ErrEmptyFeed            = errors.New("empty feed")
	ErrDuplicateRowID       = errors.New("duplicate row id")
	ErrUnknownPartition     = errors.New("unknown partition")
	ErrIndexOutOfRange      = errors.New("frame index out of range")
	ErrRetentionExceeded    = errors.New("partition retention exceeded")
	ErrPartitionLimit       = errors.New("partition limit exceeded")
	ErrInvalidRetention     = errors.New("invalid retention")
	ErrInvalidRankMethod    = errors.New("invalid rank method")
	ErrEmptyKey             = errors.New("empty peer key")
	ErrIncomparableKey      = errors.New("incomparable range key")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Row is one row of a partition.
type Row struct {
	ID    int
	Keys  map[string]float64
	Nulls map[string]bool
	Value float64
}

// FrameBound is one end of a window frame.
type FrameBound struct {
	Kind   string
	Offset float64
}

// FrameSpec describes how a frame is built.
type FrameSpec struct {
	Mode  string
	Start FrameBound
	End   FrameBound
}

// WindowSpec is one named window definition.
type WindowSpec struct {
	OrderBy       []string
	NullsPosition string
	Frame         FrameSpec
	Agg           string
}

// Value is the aggregate computed for one frame.
type Value struct {
	Sum   float64
	Count int
	Min   float64
	Max   float64
	Avg   float64
	Has   bool
}

// Frame is a resolved frame in sorted row positions.
type Frame struct {
	Start int
	End   int
	Empty bool
}

// Plan is the evaluated plan of one window on one partition.
type Plan struct {
	Window  string
	Mode    string
	OrderBy []string
	Rows    []int
	Start   FrameBound
	End     FrameBound
	Agg     string
}

// WindowFrameEvaluator owns window definitions and fed partitions.
type WindowFrameEvaluator struct {
	mu         sync.Mutex
	windows    map[string]WindowSpec
	partitions map[string][]Row
	retention  int
}

// NewWindowFrameEvaluator creates an empty evaluator.
func NewWindowFrameEvaluator() *WindowFrameEvaluator {
	return &WindowFrameEvaluator{
		windows:    make(map[string]WindowSpec),
		partitions: make(map[string][]Row),
		retention:  DefaultRetention,
	}
}

// DefineWindow validates and registers one window definition.
func (w *WindowFrameEvaluator) DefineWindow(name string, spec WindowSpec) error {
	return errNotImplemented
}

// Feed appends rows to a partition.
func (w *WindowFrameEvaluator) Feed(partition string, rows []Row) error {
	return errNotImplemented
}

// Eval computes the frame aggregate for every row in sorted order.
func (w *WindowFrameEvaluator) Eval(partition, window string) ([]Value, error) {
	return nil, errNotImplemented
}

// Running computes the cumulative aggregate up to each row in sorted order.
func (w *WindowFrameEvaluator) Running(partition, window string) ([]Value, error) {
	return nil, errNotImplemented
}

// Rank assigns ranks to rows in sorted order.
func (w *WindowFrameEvaluator) Rank(partition, window string, method RankMethod) ([]int, error) {
	return nil, errNotImplemented
}

// FrameBounds resolves the frame of one sorted row position.
func (w *WindowFrameEvaluator) FrameBounds(partition, window string, idx int) (Frame, error) {
	return Frame{}, errNotImplemented
}

// Peers groups sorted row positions that share the given keys.
func (w *WindowFrameEvaluator) Peers(partition string, key []string) ([][]int, error) {
	return nil, errNotImplemented
}

// SetRetention caps the number of rows one partition may hold.
func (w *WindowFrameEvaluator) SetRetention(n int) error {
	return errNotImplemented
}

// Explain reports the sorted plan of one window on one partition.
func (w *WindowFrameEvaluator) Explain(partition, window string) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Snapshot serialises window definitions, sorted inputs and retention.
func (w *WindowFrameEvaluator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces window definitions and partitions from a snapshot.
func (w *WindowFrameEvaluator) Restore(data []byte) error {
	return errNotImplemented
}
