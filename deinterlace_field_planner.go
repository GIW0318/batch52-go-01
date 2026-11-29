package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig  = errors.New("invalid planner config")
	ErrInvalidField   = errors.New("invalid field")
	ErrInvalidMotion  = errors.New("invalid motion sample")
	ErrDuplicateField = errors.New("field already present in the window")
	ErrNoBlocks       = errors.New("empty block statistics")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	OrderTFF = "tff"
	OrderBFF = "bff"

	ModeWeave     = "weave"
	ModeBob       = "bob"
	ModeReusePrev = "reuse_prev"

	CadenceNone = "none"
	Cadence32   = "3:2"
	Cadence22   = "2:2"
)

// PlannerConfig holds the decision thresholds.
type PlannerConfig struct {
	MinFramesForOrder int
	OrderFlipRun      int
	MotionThreshold   float64
	MaxStats          int
	CadenceRun        int
}

// Field is one interlaced field with its block motion samples.
type Field struct {
	FrameID     int
	Top         bool
	TimestampMs int64
	SceneCut    bool
	Repeat      bool
	Blocks      []float64
}

// Cadence describes the detected film cadence.
type Cadence struct {
	Kind       string
	Phase      int
	Repeats    int
	Confidence float64
}

// FieldStats aggregates the planner.
type FieldStats struct {
	Fields     int
	Frames     int
	Repeats    int
	Evicted    int
	Bob        int
	Weave      int
	Reuse      int
	Order      string
	Confidence float64
}

type DeinterlaceFieldPlanner struct {
	cfg PlannerConfig
}

func NewDeinterlaceFieldPlanner(cfg PlannerConfig) (*DeinterlaceFieldPlanner, error) {
	return nil, errNotImplemented
}

func (p *DeinterlaceFieldPlanner) PushField(f Field) error {
	return errNotImplemented
}

func (p *DeinterlaceFieldPlanner) FieldOrder() (string, bool) {
	return "", false
}

func (p *DeinterlaceFieldPlanner) ModeForFrame(frameID int) (string, bool) {
	return "", false
}

func (p *DeinterlaceFieldPlanner) CadenceState() Cadence {
	return Cadence{}
}

func (p *DeinterlaceFieldPlanner) SetThresholds(cfg PlannerConfig) error {
	return errNotImplemented
}

func (p *DeinterlaceFieldPlanner) MotionMedian(blocks []float64) (float64, error) {
	return 0, errNotImplemented
}

func (p *DeinterlaceFieldPlanner) Stats() FieldStats {
	return FieldStats{}
}

func (p *DeinterlaceFieldPlanner) Reset() {
}

func (p *DeinterlaceFieldPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *DeinterlaceFieldPlanner) Restore(data []byte) error {
	return errNotImplemented
}
