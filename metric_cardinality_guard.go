package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	defaultCardinalityLimit = 100
	seriesIDPrefix          = "s"
	snapshotVersion         = 1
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

type seriesRecord struct {
	id         SeriesID
	metric     string
	labels     map[string]string
	lastTouch  time.Time
	aggregated bool
	sequence   uint64
}

type seriesEntry struct {
	metric *metricState
	record *seriesRecord
}

type metricState struct {
	name       string
	limit      int
	dropLabels map[string]struct{}
	series     map[SeriesID]*seriesRecord
	byLabels   map[string]SeriesID
	aggregates map[string]SeriesID
	order      []SeriesID
}

// MetricCardinalityGuard caps the number of series per metric.
type MetricCardinalityGuard struct {
	mu           sync.RWMutex
	metrics      map[string]*metricState
	byID         map[SeriesID]*seriesEntry
	nextSequence uint64
	policy       string
	coldAfter    time.Duration
	rejected     int
	evicted      int
	merged       int
	dropped      int
}

// NewMetricCardinalityGuard creates an empty guard with default limits.
func NewMetricCardinalityGuard() *MetricCardinalityGuard {
	return &MetricCardinalityGuard{
		metrics: make(map[string]*metricState),
		byID:    make(map[SeriesID]*seriesEntry),
		policy:  PolicyReject,
	}
}

func (g *MetricCardinalityGuard) initLocked() {
	if g.metrics == nil {
		g.metrics = make(map[string]*metricState)
	}
	if g.byID == nil {
		g.byID = make(map[SeriesID]*seriesEntry)
	}
	if g.policy == "" {
		g.policy = PolicyReject
	}
}

func validateMetric(metric string) error {
	if strings.TrimSpace(metric) == "" {
		return ErrInvalidMetric
	}
	return nil
}

func validateLabels(labels map[string]string) error {
	for key, value := range labels {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return ErrInvalidLabels
		}
	}
	return nil
}

func validPolicy(policy string) bool {
	return policy == PolicyReject || policy == PolicyAggregate || policy == PolicyEvictOldest
}

func cloneLabels(labels map[string]string) map[string]string {
	cloned := make(map[string]string, len(labels))
	for key, value := range labels {
		cloned[key] = value
	}
	return cloned
}

func canonicalLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var builder strings.Builder
	for _, key := range keys {
		value := labels[key]
		builder.WriteString(strconv.Itoa(len(key)))
		builder.WriteByte(':')
		builder.WriteString(key)
		builder.WriteString(strconv.Itoa(len(value)))
		builder.WriteByte(':')
		builder.WriteString(value)
	}
	return builder.String()
}

func stripLabels(labels map[string]string, drop map[string]struct{}) map[string]string {
	stripped := make(map[string]string, len(labels))
	for key, value := range labels {
		if _, ok := drop[key]; ok {
			continue
		}
		stripped[key] = value
	}
	return stripped
}

func (g *MetricCardinalityGuard) metricLocked(metric string) *metricState {
	state := g.metrics[metric]
	if state != nil {
		return state
	}
	state = &metricState{
		name:       metric,
		limit:      defaultCardinalityLimit,
		dropLabels: make(map[string]struct{}),
		series:     make(map[SeriesID]*seriesRecord),
		byLabels:   make(map[string]SeriesID),
		aggregates: make(map[string]SeriesID),
	}
	g.metrics[metric] = state
	return state
}

func (g *MetricCardinalityGuard) allocateSeriesLocked(metric *metricState, labels map[string]string, lastTouch time.Time, aggregated bool) SeriesID {
	g.nextSequence++
	id := SeriesID(seriesIDPrefix + strconv.FormatUint(g.nextSequence, 10))
	record := &seriesRecord{
		id:         id,
		metric:     metric.name,
		labels:     cloneLabels(labels),
		lastTouch:  lastTouch,
		aggregated: aggregated,
		sequence:   g.nextSequence,
	}
	key := canonicalLabels(record.labels)
	metric.series[id] = record
	metric.byLabels[key] = id
	if aggregated {
		metric.aggregates[key] = id
	}
	metric.order = append(metric.order, id)
	g.byID[id] = &seriesEntry{metric: metric, record: record}
	return id
}

func (g *MetricCardinalityGuard) removeSeriesLocked(entry *seriesEntry) bool {
	if entry == nil || entry.metric == nil || entry.record == nil {
		return false
	}
	metric := entry.metric
	record := entry.record
	if current := metric.series[record.id]; current != record {
		return false
	}

	delete(metric.series, record.id)
	delete(g.byID, record.id)
	key := canonicalLabels(record.labels)
	if metric.byLabels[key] == record.id {
		delete(metric.byLabels, key)
	}
	if metric.aggregates[key] == record.id {
		delete(metric.aggregates, key)
	}
	for i, id := range metric.order {
		if id == record.id {
			copy(metric.order[i:], metric.order[i+1:])
			metric.order[len(metric.order)-1] = ""
			metric.order = metric.order[:len(metric.order)-1]
			break
		}
	}
	return true
}

func (g *MetricCardinalityGuard) rejectLocked() (SeriesID, error) {
	g.rejected++
	return "", ErrSeriesLimit
}

func (g *MetricCardinalityGuard) oldestOrdinaryLocked(metric *metricState) (SeriesID, bool) {
	var oldest seriesCandidate
	found := false
	for _, id := range metric.order {
		record := metric.series[id]
		if record == nil || record.aggregated {
			continue
		}
		if !found || record.lastTouch.Before(oldest.record.lastTouch) ||
			(record.lastTouch.Equal(oldest.record.lastTouch) && record.sequence < oldest.record.sequence) {
			oldest = seriesCandidate{id: id, record: record}
			found = true
		}
	}
	if !found {
		return "", false
	}
	return oldest.id, true
}

type seriesCandidate struct {
	id     SeriesID
	record *seriesRecord
}

func (g *MetricCardinalityGuard) aggregatedRegistrationLocked(metric *metricState, labels map[string]string) (SeriesID, error) {
	folded := stripLabels(labels, metric.dropLabels)
	key := canonicalLabels(folded)
	existingID := metric.aggregates[key]

	candidates := make([]SeriesID, 0)
	var lastTouch time.Time
	for _, id := range metric.order {
		record := metric.series[id]
		if record == nil || record.aggregated {
			continue
		}
		if canonicalLabels(stripLabels(record.labels, metric.dropLabels)) != key {
			continue
		}
		candidates = append(candidates, id)
		if record.lastTouch.After(lastTouch) {
			lastTouch = record.lastTouch
		}
	}
	if existingID == "" && len(candidates) == 0 {
		return g.rejectLocked()
	}

	if existingID != "" {
		if existing := metric.series[existingID]; existing != nil && lastTouch.After(existing.lastTouch) {
			existing.lastTouch = lastTouch
		}
		for _, id := range candidates {
			g.removeSeriesLocked(g.byID[id])
		}
		return existingID, nil
	}

	for _, id := range candidates {
		g.removeSeriesLocked(g.byID[id])
	}
	id := g.allocateSeriesLocked(metric, folded, lastTouch, true)
	g.merged++
	return id, nil
}

// Register returns the identifier of a label set, creating it when needed.
func (g *MetricCardinalityGuard) Register(metric string, labels map[string]string) (SeriesID, error) {
	if err := validateMetric(metric); err != nil {
		return "", err
	}
	if err := validateLabels(labels); err != nil {
		return "", err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()

	state := g.metricLocked(metric)
	key := canonicalLabels(labels)
	if id, ok := state.byLabels[key]; ok {
		return id, nil
	}

	if len(state.series) > state.limit {
		return g.rejectLocked()
	}
	if len(state.series) < state.limit {
		return g.allocateSeriesLocked(state, labels, time.Time{}, false), nil
	}

	switch g.policy {
	case PolicyEvictOldest:
		id, ok := g.oldestOrdinaryLocked(state)
		if !ok {
			return g.rejectLocked()
		}
		g.removeSeriesLocked(g.byID[id])
		g.evicted++
		return g.allocateSeriesLocked(state, labels, time.Time{}, false), nil
	case PolicyAggregate:
		return g.aggregatedRegistrationLocked(state, labels)
	default:
		return g.rejectLocked()
	}
}

// Touch records activity for one series.
func (g *MetricCardinalityGuard) Touch(id string, at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry := g.byID[SeriesID(id)]
	if entry == nil || entry.record == nil {
		return ErrUnknownSeries
	}
	if at.After(entry.record.lastTouch) {
		entry.record.lastTouch = at
	}
	return nil
}

// Drop removes one series from the guard.
func (g *MetricCardinalityGuard) Drop(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry := g.byID[SeriesID(id)]
	if entry == nil || !g.removeSeriesLocked(entry) {
		return ErrUnknownSeries
	}
	g.dropped++
	return nil
}

// Series lists the series of one metric in creation order.
func (g *MetricCardinalityGuard) Series(metric string) []SeriesInfo {
	g.mu.RLock()
	defer g.mu.RUnlock()

	state := g.metrics[metric]
	if state == nil {
		return nil
	}
	infos := make([]SeriesInfo, 0, len(state.order))
	for _, id := range state.order {
		record := state.series[id]
		if record == nil {
			continue
		}
		infos = append(infos, SeriesInfo{
			ID:         record.id,
			Metric:     record.metric,
			Labels:     cloneLabels(record.labels),
			LastTouch:  record.lastTouch,
			Aggregated: record.aggregated,
		})
	}
	return infos
}

// SetLimit changes the cardinality limit of one metric.
func (g *MetricCardinalityGuard) SetLimit(metric string, n int) error {
	if err := validateMetric(metric); err != nil {
		return err
	}
	if n < 1 {
		return ErrInvalidLimit
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()
	g.metricLocked(metric).limit = n
	return nil
}

// SetOverflow changes the overflow policy used at the limit.
func (g *MetricCardinalityGuard) SetOverflow(policy string) error {
	if !validPolicy(policy) {
		return ErrInvalidPolicy
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()
	g.policy = policy
	return nil
}

// SetDropLabels declares which labels are folded into the aggregate series.
func (g *MetricCardinalityGuard) SetDropLabels(metric string, labels []string) error {
	if err := validateMetric(metric); err != nil {
		return err
	}
	for _, label := range labels {
		if strings.TrimSpace(label) == "" {
			return ErrInvalidLabels
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()
	state := g.metricLocked(metric)
	state.dropLabels = make(map[string]struct{}, len(labels))
	for _, label := range labels {
		state.dropLabels[label] = struct{}{}
	}
	return nil
}

// Explain reports the limit and current cardinality of one metric.
func (g *MetricCardinalityGuard) Explain(metric string) (Limit, error) {
	if err := validateMetric(metric); err != nil {
		return Limit{}, err
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	state := g.metrics[metric]
	if state == nil {
		return Limit{}, ErrUnknownMetric
	}
	policy := g.policy
	if policy == "" {
		policy = PolicyReject
	}
	return Limit{
		Metric: metric,
		Max:    state.limit,
		Count:  len(state.series),
		Policy: policy,
	}, nil
}

func (g *MetricCardinalityGuard) removeColdLocked(at time.Time) int {
	if g.coldAfter <= 0 {
		return 0
	}
	removed := 0
	for _, state := range g.metrics {
		for _, id := range append([]SeriesID(nil), state.order...) {
			record := state.series[id]
			if record == nil || !at.After(record.lastTouch.Add(g.coldAfter)) {
				continue
			}
			if g.removeSeriesLocked(g.byID[id]) {
				g.evicted++
				removed++
			}
		}
	}
	return removed
}

func (g *MetricCardinalityGuard) mergeAggregateGroupsLocked(state *metricState) int {
	if len(state.series) <= state.limit {
		return 0
	}

	grouped := make(map[string][]SeriesID)
	for _, id := range state.order {
		record := state.series[id]
		if record == nil {
			continue
		}
		key := canonicalLabels(stripLabels(record.labels, state.dropLabels))
		grouped[key] = append(grouped[key], id)
	}

	keys := make([]string, 0, len(grouped))
	for key, ids := range grouped {
		if len(ids) > 1 {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := grouped[keys[i]], grouped[keys[j]]
		return state.series[left[0]].sequence < state.series[right[0]].sequence
	})

	removed := 0
	for _, key := range keys {
		if len(state.series) <= state.limit {
			break
		}
		ids := grouped[key]
		var labels map[string]string
		var lastTouch time.Time
		for _, id := range ids {
			record := state.series[id]
			if record == nil {
				continue
			}
			if labels == nil {
				labels = stripLabels(record.labels, state.dropLabels)
			}
			if record.lastTouch.After(lastTouch) {
				lastTouch = record.lastTouch
			}
		}
		if labels == nil {
			continue
		}
		for _, id := range ids {
			if g.removeSeriesLocked(g.byID[id]) {
				removed++
			}
		}
		g.allocateSeriesLocked(state, labels, lastTouch, true)
		g.merged++
	}
	return removed
}

func (g *MetricCardinalityGuard) evictForLimitLocked(state *metricState, includeAggregated bool) int {
	removed := 0
	for len(state.series) > state.limit {
		var oldest *seriesRecord
		for _, id := range state.order {
			record := state.series[id]
			if record == nil || (!includeAggregated && record.aggregated) {
				continue
			}
			if oldest == nil || record.lastTouch.Before(oldest.lastTouch) ||
				(record.lastTouch.Equal(oldest.lastTouch) && record.sequence < oldest.sequence) {
				oldest = record
			}
		}
		if oldest == nil {
			break
		}
		if g.removeSeriesLocked(g.byID[oldest.id]) {
			g.evicted++
			removed++
		}
	}
	return removed
}

// Compact removes cold series and trims metrics above their limit.
func (g *MetricCardinalityGuard) Compact(at time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()

	removed := g.removeColdLocked(at)
	for _, state := range g.metrics {
		for len(state.series) > state.limit {
			switch g.policy {
			case PolicyAggregate:
				mergedRemoved := g.mergeAggregateGroupsLocked(state)
				removed += mergedRemoved
				if len(state.series) <= state.limit {
					break
				}
				evicted := g.evictForLimitLocked(state, false)
				removed += evicted
				if evicted == 0 {
					fallback := g.evictForLimitLocked(state, true)
					removed += fallback
					if fallback == 0 {
						break
					}
				}
			case PolicyEvictOldest:
				evicted := g.evictForLimitLocked(state, false)
				removed += evicted
				if evicted == 0 {
					fallback := g.evictForLimitLocked(state, true)
					removed += fallback
					if fallback == 0 {
						break
					}
				}
			default:
				evicted := g.evictForLimitLocked(state, true)
				removed += evicted
				if evicted == 0 {
					break
				}
			}
		}
	}
	return removed
}

// SetColdAfter changes the interval after which an untouched series is cold.
func (g *MetricCardinalityGuard) SetColdAfter(d time.Duration) error {
	if d <= 0 {
		return ErrInvalidCold
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.initLocked()
	g.coldAfter = d
	return nil
}

// Stats returns a copy of the guard counters.
func (g *MetricCardinalityGuard) Stats() Stats {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.statsLocked()
}

func (g *MetricCardinalityGuard) statsLocked() Stats {
	stats := Stats{
		Metrics:  len(g.metrics),
		Rejected: g.rejected,
		Evicted:  g.evicted,
		Merged:   g.merged,
		Dropped:  g.dropped,
	}
	for _, state := range g.metrics {
		stats.Series += len(state.series)
	}
	return stats
}

type snapshotSeries struct {
	ID         string            `json:"id"`
	Labels     map[string]string `json:"labels"`
	LastTouch  time.Time         `json:"last_touch"`
	Aggregated bool              `json:"aggregated"`
	Sequence   uint64            `json:"sequence"`
}

type snapshotMetric struct {
	Name       string           `json:"name"`
	Limit      int              `json:"limit"`
	DropLabels []string         `json:"drop_labels"`
	Series     []snapshotSeries `json:"series"`
}

type guardSnapshot struct {
	Version      int              `json:"version"`
	NextSequence uint64           `json:"next_sequence"`
	Policy       string           `json:"policy"`
	ColdAfter    int64            `json:"cold_after"`
	Stats        Stats            `json:"stats"`
	Metrics      []snapshotMetric `json:"metrics"`
}

// Snapshot serialises the whole guard state.
func (g *MetricCardinalityGuard) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	names := make([]string, 0, len(g.metrics))
	for name := range g.metrics {
		names = append(names, name)
	}
	sort.Strings(names)

	policy := g.policy
	if policy == "" {
		policy = PolicyReject
	}
	snapshot := guardSnapshot{
		Version:      snapshotVersion,
		NextSequence: g.nextSequence,
		Policy:       policy,
		ColdAfter:    int64(g.coldAfter),
		Stats:        g.statsLocked(),
		Metrics:      make([]snapshotMetric, 0, len(names)),
	}
	for _, name := range names {
		state := g.metrics[name]
		if state == nil {
			continue
		}
		dropLabels := make([]string, 0, len(state.dropLabels))
		for label := range state.dropLabels {
			dropLabels = append(dropLabels, label)
		}
		sort.Strings(dropLabels)
		metricSnapshot := snapshotMetric{
			Name:       state.name,
			Limit:      state.limit,
			DropLabels: dropLabels,
			Series:     make([]snapshotSeries, 0, len(state.order)),
		}
		for _, id := range state.order {
			record := state.series[id]
			if record == nil {
				continue
			}
			metricSnapshot.Series = append(metricSnapshot.Series, snapshotSeries{
				ID:         string(record.id),
				Labels:     cloneLabels(record.labels),
				LastTouch:  record.lastTouch,
				Aggregated: record.aggregated,
				Sequence:   record.sequence,
			})
		}
		snapshot.Metrics = append(snapshot.Metrics, metricSnapshot)
	}
	return json.Marshal(snapshot)
}

func parseSeriesSequence(id SeriesID) (uint64, bool) {
	text := string(id)
	if !strings.HasPrefix(text, seriesIDPrefix) || len(text) == len(seriesIDPrefix) {
		return 0, false
	}
	sequence, err := strconv.ParseUint(text[len(seriesIDPrefix):], 10, 64)
	if err != nil || sequence == 0 {
		return 0, false
	}
	return sequence, true
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *MetricCardinalityGuard) Restore(data []byte) error {
	var snapshot guardSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || !validPolicy(snapshot.Policy) || snapshot.ColdAfter < 0 {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Metrics < 0 || snapshot.Stats.Series < 0 || snapshot.Stats.Rejected < 0 ||
		snapshot.Stats.Evicted < 0 || snapshot.Stats.Merged < 0 || snapshot.Stats.Dropped < 0 {
		return ErrBadSnapshot
	}

	metrics := make(map[string]*metricState, len(snapshot.Metrics))
	byID := make(map[SeriesID]*seriesEntry)
	liveSeries := 0
	var maxSequence uint64
	for _, metricSnapshot := range snapshot.Metrics {
		if err := validateMetric(metricSnapshot.Name); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := metrics[metricSnapshot.Name]; exists || metricSnapshot.Limit < 1 {
			return ErrBadSnapshot
		}
		state := &metricState{
			name:       metricSnapshot.Name,
			limit:      metricSnapshot.Limit,
			dropLabels: make(map[string]struct{}, len(metricSnapshot.DropLabels)),
			series:     make(map[SeriesID]*seriesRecord),
			byLabels:   make(map[string]SeriesID),
			aggregates: make(map[string]SeriesID),
		}
		for _, label := range metricSnapshot.DropLabels {
			if strings.TrimSpace(label) == "" {
				return ErrBadSnapshot
			}
			state.dropLabels[label] = struct{}{}
		}
		for _, seriesSnapshot := range metricSnapshot.Series {
			id := SeriesID(seriesSnapshot.ID)
			sequence, ok := parseSeriesSequence(id)
			if !ok || sequence != seriesSnapshot.Sequence || sequence > snapshot.NextSequence {
				return ErrBadSnapshot
			}
			if err := validateLabels(seriesSnapshot.Labels); err != nil {
				return ErrBadSnapshot
			}
			if _, exists := byID[id]; exists {
				return ErrBadSnapshot
			}
			record := &seriesRecord{
				id:         id,
				metric:     state.name,
				labels:     cloneLabels(seriesSnapshot.Labels),
				lastTouch:  seriesSnapshot.LastTouch,
				aggregated: seriesSnapshot.Aggregated,
				sequence:   sequence,
			}
			key := canonicalLabels(record.labels)
			if _, exists := state.byLabels[key]; exists {
				return ErrBadSnapshot
			}
			state.series[id] = record
			state.byLabels[key] = id
			if record.aggregated {
				state.aggregates[key] = id
			}
			state.order = append(state.order, id)
			byID[id] = &seriesEntry{metric: state, record: record}
			liveSeries++
			if sequence > maxSequence {
				maxSequence = sequence
			}
		}
		metrics[state.name] = state
	}
	if snapshot.NextSequence < maxSequence || snapshot.Stats.Metrics != len(metrics) || snapshot.Stats.Series != liveSeries {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.metrics = metrics
	g.byID = byID
	g.nextSequence = snapshot.NextSequence
	g.policy = snapshot.Policy
	g.coldAfter = time.Duration(snapshot.ColdAfter)
	g.rejected = snapshot.Stats.Rejected
	g.evicted = snapshot.Stats.Evicted
	g.merged = snapshot.Stats.Merged
	g.dropped = snapshot.Stats.Dropped
	return nil
}
