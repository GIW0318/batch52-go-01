package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const defaultStaleAfter = 15 * time.Minute

// Stats reports the running counters of one roller.
type Stats struct {
	Series     int
	Samples    int
	Dropped    int
	Resets     int
	StaleMarks int
}

type sample struct {
	At    time.Time
	Value float64
}

type seriesState struct {
	name    string
	labels  map[string]string
	samples []sample
	staleAt []time.Time
}

// CounterRateRoller keeps monotonic counter samples per named series.
type CounterRateRoller struct {
	mu         sync.RWMutex
	series     map[string]*seriesState
	maxSeries  int
	staleAfter time.Duration

	samples    int
	dropped    int
	resets     int
	staleMarks int
}

type snapshotSample struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type snapshotSeries struct {
	Name    string            `json:"name"`
	Labels  map[string]string `json:"labels"`
	Samples []snapshotSample  `json:"samples"`
	StaleAt []time.Time       `json:"stale_at,omitempty"`
}

type snapshotPayload struct {
	Version    int              `json:"version"`
	MaxSeries  int              `json:"max_series"`
	StaleAfter time.Duration    `json:"stale_after"`
	Stats      Stats            `json:"stats"`
	Series     []snapshotSeries `json:"series"`
}

// NewCounterRateRoller creates an empty roller; a non-positive staleAfter selects the default.
func NewCounterRateRoller(staleAfter time.Duration) *CounterRateRoller {
	if staleAfter <= 0 {
		staleAfter = defaultStaleAfter
	}
	return &CounterRateRoller{
		series:     make(map[string]*seriesState),
		staleAfter: staleAfter,
	}
}

// Declare registers a series together with its label set.
func (r *CounterRateRoller) Declare(series string, labels map[string]string) error {
	name := strings.TrimSpace(series)
	if name == "" {
		return ErrInvalidSeries
	}
	cleanLabels, err := validateLabels(labels)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if existing, ok := r.series[name]; ok {
		if !sameLabels(existing.labels, cleanLabels) {
			return ErrSeriesConflict
		}
		return nil
	}
	if r.maxSeries > 0 && len(r.series) >= r.maxSeries {
		return ErrSeriesLimit
	}

	stored := make(map[string]string, len(cleanLabels))
	for k, v := range cleanLabels {
		stored[k] = v
	}
	r.series[name] = &seriesState{
		name:   name,
		labels: stored,
	}
	return nil
}

func validateLabels(labels map[string]string) (map[string]string, error) {
	clean := make(map[string]string, len(labels))
	for k, v := range labels {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, ErrInvalidLabels
		}
		clean[k] = v
	}
	return clean, nil
}

func sameLabels(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// Observe appends one counter sample for a series.
func (r *CounterRateRoller) Observe(series string, at time.Time, value float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	st, ok := r.series[series]
	if !ok {
		return ErrUnknownSeries
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return ErrInvalidSample
	}
	if len(st.samples) > 0 && !at.After(st.samples[len(st.samples)-1].At) {
		r.dropped++
		return nil
	}

	r.prune(st, at)

	if len(st.samples) > 0 && value < st.samples[len(st.samples)-1].Value {
		r.resets++
	}
	st.samples = append(st.samples, sample{At: at, Value: value})
	r.samples++
	return nil
}

// prune drops samples and stale marks older than the retained window so the
// per-series memory footprint stays bounded by staleAfter.
func (r *CounterRateRoller) prune(st *seriesState, now time.Time) {
	horizon := now.Add(-r.staleAfter)

	first := 0
	for first < len(st.samples) && st.samples[first].At.Before(horizon) {
		first++
	}
	if first > 0 {
		st.samples = append([]sample(nil), st.samples[first:]...)
	}

	keep := 0
	for keep < len(st.staleAt) && st.staleAt[keep].Before(horizon) {
		keep++
	}
	if keep > 0 {
		st.staleAt = append([]time.Time(nil), st.staleAt[keep:]...)
	}
}

// Rate returns the per-second increase inside the window.
func (r *CounterRateRoller) Rate(series string, window time.Duration) (float64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	samples, ok := r.windowSamples(series, window)
	if !ok || len(samples) < 2 {
		return 0, false
	}
	increase := sumIncrease(samples)
	span := samples[len(samples)-1].At.Sub(samples[0].At).Seconds()
	if span <= 0 {
		return 0, false
	}
	return increase / span, true
}

// Increase returns the total positive increment inside the window.
func (r *CounterRateRoller) Increase(series string, window time.Duration) (float64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	samples, ok := r.windowSamples(series, window)
	if !ok || len(samples) < 2 {
		return 0, false
	}
	return sumIncrease(samples), true
}

// windowSamples returns the samples that belong to [latest-window, latest],
// dropping anything on the stale side of a stale boundary inside the window.
func (r *CounterRateRoller) windowSamples(series string, window time.Duration) ([]sample, bool) {
	st, ok := r.series[series]
	if !ok || len(st.samples) == 0 {
		return nil, false
	}

	latest := st.samples[len(st.samples)-1].At
	cutoff := latest.Add(-window)

	boundary := cutoff
	staleBoundary := false
	for _, mark := range st.staleAt {
		if mark.Before(cutoff) {
			continue
		}
		boundary = mark
		staleBoundary = true
	}

	out := make([]sample, 0, len(st.samples))
	for _, s := range st.samples {
		if staleBoundary {
			if !s.At.After(boundary) {
				continue
			}
		} else if s.At.Before(boundary) {
			continue
		}
		out = append(out, s)
	}
	return out, true
}

func sumIncrease(samples []sample) float64 {
	var total float64
	for i := 1; i < len(samples); i++ {
		delta := samples[i].Value - samples[i-1].Value
		if delta < 0 {
			delta = samples[i].Value
		}
		total += delta
	}
	return total
}

// MarkStale records a stale boundary for a series.
func (r *CounterRateRoller) MarkStale(series string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	st, ok := r.series[series]
	if !ok {
		return ErrUnknownSeries
	}
	if len(st.samples) > 0 && at.Before(st.samples[len(st.samples)-1].At) {
		return ErrStaleBackwards
	}
	st.staleAt = append(st.staleAt, at)
	r.staleMarks++
	return nil
}

// Series lists every declared series in ascending name order.
func (r *CounterRateRoller) Series() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.series))
	for name := range r.series {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SetMaxSeries changes the hard cap on declared series.
func (r *CounterRateRoller) SetMaxSeries(n int) error {
	if n <= 0 {
		return ErrInvalidLimit
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.maxSeries = n
	return nil
}

// SetStaleAfter changes the default stale interval.
func (r *CounterRateRoller) SetStaleAfter(d time.Duration) error {
	if d <= 0 {
		return ErrInvalidStale
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.staleAfter = d
	return nil
}

// Stats returns a copy of the running counters.
func (r *CounterRateRoller) Stats() Stats {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return Stats{
		Series:     len(r.series),
		Samples:    r.samples,
		Dropped:    r.dropped,
		Resets:     r.resets,
		StaleMarks: r.staleMarks,
	}
}

// Snapshot serialises the whole roller state.
func (r *CounterRateRoller) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	payload := snapshotPayload{
		Version:    1,
		MaxSeries:  r.maxSeries,
		StaleAfter: r.staleAfter,
		Stats: Stats{
			Series:     len(r.series),
			Samples:    r.samples,
			Dropped:    r.dropped,
			Resets:     r.resets,
			StaleMarks: r.staleMarks,
		},
		Series: make([]snapshotSeries, 0, len(r.series)),
	}

	names := make([]string, 0, len(r.series))
	for name := range r.series {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		st := r.series[name]

		labels := make(map[string]string, len(st.labels))
		for k, v := range st.labels {
			labels[k] = v
		}
		samples := make([]snapshotSample, len(st.samples))
		for i, s := range st.samples {
			samples[i] = snapshotSample{At: s.At, Value: s.Value}
		}
		staleAt := make([]time.Time, len(st.staleAt))
		copy(staleAt, st.staleAt)

		payload.Series = append(payload.Series, snapshotSeries{
			Name:    st.name,
			Labels:  labels,
			Samples: samples,
			StaleAt: staleAt,
		})
	}

	return json.Marshal(payload)
}

// Restore replaces the whole roller state from a snapshot payload.
func (r *CounterRateRoller) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.StaleAfter <= 0 {
		return ErrBadSnapshot
	}

	restored := make(map[string]*seriesState, len(payload.Series))
	for _, snap := range payload.Series {
		name := strings.TrimSpace(snap.Name)
		if name == "" {
			return ErrBadSnapshot
		}
		if _, dup := restored[name]; dup {
			return ErrBadSnapshot
		}
		labels, err := validateLabels(snap.Labels)
		if err != nil {
			return ErrBadSnapshot
		}
		for _, s := range snap.Samples {
			if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) || s.Value < 0 {
				return ErrBadSnapshot
			}
		}

		samples := make([]sample, len(snap.Samples))
		for i, s := range snap.Samples {
			samples[i] = sample{At: s.At, Value: s.Value}
		}
		staleAt := make([]time.Time, len(snap.StaleAt))
		copy(staleAt, snap.StaleAt)

		restored[name] = &seriesState{
			name:    name,
			labels:  labels,
			samples: samples,
			staleAt: staleAt,
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.series = restored
	r.maxSeries = payload.MaxSeries
	r.staleAfter = payload.StaleAfter
	r.samples = payload.Stats.Samples
	r.dropped = payload.Stats.Dropped
	r.resets = payload.Stats.Resets
	r.staleMarks = payload.Stats.StaleMarks
	return nil
}
