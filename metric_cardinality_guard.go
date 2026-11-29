package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidMetric = errors.New("invalid metric name")
	ErrInvalidLabels = errors.New("invalid label set")
	ErrInvalidPolicy = errors.New("invalid overflow policy")
	ErrInvalidLimit  = errors.New("invalid cardinality limit")
	ErrInvalidCold   = errors.New("invalid cold interval")
	ErrUnknownMetric = errors.New("unknown metric")
	ErrUnknownSeries = errors.New("unknown series")
	ErrSeriesLimit   = errors.New("cardinality limit reached")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Overflow policies applied when a metric reaches its cardinality limit.
const (
	PolicyReject      = "reject"
	PolicyAggregate   = "aggregate"
	PolicyEvictOldest = "evict_oldest"
)

// SeriesID is the opaque identifier of one registered label set.
type SeriesID string

// SeriesInfo describes one registered series.
type SeriesInfo struct {
	ID         SeriesID
	Metric     string
	Labels     map[string]string
	LastTouch  time.Time
	Aggregated bool
}

// Limit reports the configured cardinality limit of one metric.
type Limit struct {
	Metric string
	Max    int
	Count  int
	Policy string
}

// Stats reports guard counters.
type Stats struct {
	Metrics  int
	Series   int
	Rejected int
	Evicted  int
	Merged   int
	Dropped  int
}

// MetricCardinalityGuard caps the number of series per metric.
type MetricCardinalityGuard struct{}

// NewMetricCardinalityGuard creates an empty guard with default limits.
func NewMetricCardinalityGuard() *MetricCardinalityGuard {
	return &MetricCardinalityGuard{}
}

// Register returns the identifier of a label set, creating it when needed.
func (g *MetricCardinalityGuard) Register(metric string, labels map[string]string) (SeriesID, error) {
	return "", errNotImplemented
}

// Touch records activity for one series.
func (g *MetricCardinalityGuard) Touch(id string, at time.Time) error {
	return errNotImplemented
}

// Drop removes one series from the guard.
func (g *MetricCardinalityGuard) Drop(id string) error {
	return errNotImplemented
}

// Series lists the series of one metric in creation order.
func (g *MetricCardinalityGuard) Series(metric string) []SeriesInfo {
	return nil
}

// SetLimit changes the cardinality limit of one metric.
func (g *MetricCardinalityGuard) SetLimit(metric string, n int) error {
	return errNotImplemented
}

// SetOverflow changes the overflow policy used at the limit.
func (g *MetricCardinalityGuard) SetOverflow(policy string) error {
	return errNotImplemented
}

// SetDropLabels declares which labels are folded into the aggregate series.
func (g *MetricCardinalityGuard) SetDropLabels(metric string, labels []string) error {
	return errNotImplemented
}

// Explain reports the limit and current cardinality of one metric.
func (g *MetricCardinalityGuard) Explain(metric string) (Limit, error) {
	return Limit{}, errNotImplemented
}

// Compact removes cold series and trims metrics above their limit.
func (g *MetricCardinalityGuard) Compact(at time.Time) int {
	return 0
}

// SetColdAfter changes the interval after which an untouched series is cold.
func (g *MetricCardinalityGuard) SetColdAfter(d time.Duration) error {
	return errNotImplemented
}

// Stats returns a copy of the guard counters.
func (g *MetricCardinalityGuard) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole guard state.
func (g *MetricCardinalityGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *MetricCardinalityGuard) Restore(data []byte) error {
	return errNotImplemented
}
