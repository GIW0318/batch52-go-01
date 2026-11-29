package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSeries  = errors.New("invalid series name")
	ErrInvalidLabels  = errors.New("invalid label set")
	ErrSeriesConflict = errors.New("series already declared with different labels")
	ErrUnknownSeries  = errors.New("unknown series")
	ErrInvalidSample  = errors.New("invalid sample value")
	ErrSeriesLimit    = errors.New("series limit reached")
	ErrInvalidLimit   = errors.New("invalid series limit")
	ErrInvalidStale   = errors.New("invalid stale duration")
	ErrStaleBackwards = errors.New("stale mark precedes last sample")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Stats reports the running counters of one roller.
type Stats struct {
	Series     int
	Samples    int
	Dropped    int
	Resets     int
	StaleMarks int
}

// CounterRateRoller keeps monotonic counter samples per named series.
type CounterRateRoller struct{}

// NewCounterRateRoller creates an empty roller; a non-positive staleAfter selects the default.
func NewCounterRateRoller(staleAfter time.Duration) *CounterRateRoller {
	return &CounterRateRoller{}
}

// Declare registers a series together with its label set.
func (r *CounterRateRoller) Declare(series string, labels map[string]string) error {
	return errNotImplemented
}

// Observe appends one counter sample for a series.
func (r *CounterRateRoller) Observe(series string, at time.Time, value float64) error {
	return errNotImplemented
}

// Rate returns the per-second increase inside the window.
func (r *CounterRateRoller) Rate(series string, window time.Duration) (float64, bool) {
	return 0, false
}

// Increase returns the total positive increment inside the window.
func (r *CounterRateRoller) Increase(series string, window time.Duration) (float64, bool) {
	return 0, false
}

// MarkStale records a stale boundary for a series.
func (r *CounterRateRoller) MarkStale(series string, at time.Time) error {
	return errNotImplemented
}

// Series lists every declared series in ascending name order.
func (r *CounterRateRoller) Series() []string {
	return nil
}

// SetMaxSeries changes the hard cap on declared series.
func (r *CounterRateRoller) SetMaxSeries(n int) error {
	return errNotImplemented
}

// SetStaleAfter changes the default stale interval.
func (r *CounterRateRoller) SetStaleAfter(d time.Duration) error {
	return errNotImplemented
}

// Stats returns a copy of the running counters.
func (r *CounterRateRoller) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole roller state.
func (r *CounterRateRoller) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole roller state from a snapshot payload.
func (r *CounterRateRoller) Restore(data []byte) error {
	return errNotImplemented
}
