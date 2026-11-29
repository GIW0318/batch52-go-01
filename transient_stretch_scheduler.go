package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSampleRate  = errors.New("invalid sample rate")
	ErrRateOutOfRange     = errors.New("playback rate out of range")
	ErrInvalidWindow      = errors.New("analysis window out of range")
	ErrInvalidSensitivity = errors.New("transient sensitivity out of range")
	ErrEmptyInput         = errors.New("empty input block")
	ErrInputOverflow      = errors.New("input buffer overflow")
	ErrInvalidOutput      = errors.New("empty output buffer")
	ErrUnderrun           = errors.New("not enough input samples")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	MinRate            = 0.5
	MaxRate            = 2.0
	MinWindowMs        = 5
	MaxWindowMs        = 100
	DefaultWindowMs    = 20
	MaxBufferedSamples = 1 << 20
)

// Stats is the externally visible scheduler state.
type Stats struct {
	Rate       float64
	Window     int
	Buffered   int
	Produced   int64
	Consumed   int64
	Underruns  int
	Transients int
	Flushed    int
}

// TransientStretchScheduler schedules transient protected time stretching.
type TransientStretchScheduler struct {
	sampleRate  int
	rate        float64
	windowMs    int
	windowLen   int
	sensitivity float64
	input       []float32
	readPos     int64
	queue       []float32
	produced    int64
	consumed    int64
	underruns   int
	transients  int
	flushed     int
	rampLeft    int
	prevEnergy  float64
	hotWindows  int
}

func NewTransientStretchScheduler(sampleRate int) *TransientStretchScheduler {
	return &TransientStretchScheduler{sampleRate: sampleRate}
}

func (s *TransientStretchScheduler) SetRate(rate float64) error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) Push(in []float32) error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) Pull(out []float32) (int, error) {
	return 0, errNotImplemented
}

func (s *TransientStretchScheduler) SetWindow(ms int) error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) SetTransientSensitivity(v float64) error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) Flush() error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) Latency() int {
	return 0
}

func (s *TransientStretchScheduler) Reset() error {
	return errNotImplemented
}

func (s *TransientStretchScheduler) Stats() Stats {
	return Stats{}
}

func (s *TransientStretchScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (s *TransientStretchScheduler) Restore(data []byte) error {
	return errNotImplemented
}
