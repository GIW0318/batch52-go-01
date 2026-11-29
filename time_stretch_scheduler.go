package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig       = errors.New("invalid scheduler config")
	ErrRateOutOfRange      = errors.New("rate out of supported range")
	ErrInvalidAnchor       = errors.New("invalid anchor position")
	ErrAnchorExists        = errors.New("anchor already registered")
	ErrSeekOutOfRange      = errors.New("seek position out of range")
	ErrInputBacklog        = errors.New("input backlog exceeds window budget")
	ErrInvalidSearchRadius = errors.New("invalid search radius")
	ErrEmptyWindow         = errors.New("empty overlap window")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	MinRate = 0.25
	MaxRate = 4.0
)

// SchedulerConfig fixed at construction time: analysis window, overlap,
// splice search radius and the two hard buffers.
type SchedulerConfig struct {
	WindowSize   int
	Overlap      int
	SearchRadius int
	MaxOutput    int
	MaxWindows   int
}

// SchedulerStats is a cumulative snapshot of the splicing pipeline.
type SchedulerStats struct {
	Windows       int
	Produced      int
	Consumed      int
	Dropped       int
	Compensations int
	MaxDrift      float64
}

// Anchor marks one beat position on the output timeline.
type Anchor struct {
	ID        int
	OutputPos int
	Loop      bool
}

type TimeStretchScheduler struct {
	cfg SchedulerConfig
}

func NewTimeStretchScheduler(cfg SchedulerConfig) (*TimeStretchScheduler, error) {
	return nil, errNotImplemented
}

func (s *TimeStretchScheduler) SetRate(rate float64) error {
	return errNotImplemented
}

func (s *TimeStretchScheduler) Rate() float64 {
	return 0
}

func (s *TimeStretchScheduler) Push(samples []float64) error {
	return errNotImplemented
}

func (s *TimeStretchScheduler) Pull(n int) []float64 {
	return nil
}

func (s *TimeStretchScheduler) Pending() int {
	return 0
}

func (s *TimeStretchScheduler) SetAnchor(id, outputPos int, loop bool) error {
	return errNotImplemented
}

func (s *TimeStretchScheduler) AnchorOutput(id int) (int, bool) {
	return 0, false
}

func (s *TimeStretchScheduler) Seek(sample float64) error {
	return errNotImplemented
}

func (s *TimeStretchScheduler) Reset() {
}

func (s *TimeStretchScheduler) Stats() SchedulerStats {
	return SchedulerStats{}
}

func (s *TimeStretchScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (s *TimeStretchScheduler) Restore(data []byte) error {
	return errNotImplemented
}

func AlignOffset(prev, next []float64, radius int) (int, error) {
	return 0, errNotImplemented
}
