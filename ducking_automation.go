package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig     = errors.New("invalid ducking config")
	ErrInvalidRule       = errors.New("invalid duck rule")
	ErrRuleExists        = errors.New("duck rule already exists")
	ErrRuleNotFound      = errors.New("duck rule not found")
	ErrRuleLimit         = errors.New("duck rule limit reached for target bus")
	ErrInvalidLevel      = errors.New("invalid sidechain level")
	ErrInvalidTick       = errors.New("invalid tick duration")
	ErrInvalidAutomation = errors.New("invalid automation curve")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// DuckingConfig is fixed at construction time.
type DuckingConfig struct {
	Threshold         float64
	MaxRulesPerTarget int
}

// DuckRule links one sidechain source to one target bus.
type DuckRule struct {
	ID        string
	Target    string
	Source    string
	Depth     float64
	AttackMs  int
	ReleaseMs int
	Priority  int
}

// RuleState is the live envelope of a single rule.
type RuleState struct {
	ID        string
	Envelope  float64
	Gain      float64
	Triggered bool
	Preempted bool
}

// AutomationPoint is one breakpoint of a manual gain curve.
type AutomationPoint struct {
	AtMs int64
	Gain float64
}

// DuckingStats aggregates one target bus.
type DuckingStats struct {
	Ticks     int
	ElapsedMs int64
	Rules     int
	Active    int
	Preempted int
	Ducks     int
	Gain      float64
}

type duckRuleState struct {
	rule      DuckRule
	envelope  float64
	triggered bool
	preempted bool
}

type retiredRule struct {
	rule     DuckRule
	envelope float64
}

type DuckingAutomation struct {
	mu sync.Mutex

	cfg DuckingConfig

	nowMs int64
	ticks int

	rules    map[string]*duckRuleState
	targets  map[string]map[string]*duckRuleState
	retired  map[string]*retiredRule
	levels   map[string]float64
	pending  map[string]float64
	curves   map[string][]AutomationPoint
	ducks    map[string]int
	preempts map[string]int
}

const snapshotVersion = 1

type snapshotRule struct {
	Rule      DuckRule `json:"rule"`
	Envelope  float64  `json:"envelope"`
	Triggered bool     `json:"triggered,omitempty"`
	Preempted bool     `json:"preempted,omitempty"`
}

type snapshotPayload struct {
	Version   int                          `json:"version"`
	NowMs     int64                        `json:"now_ms"`
	Ticks     int                          `json:"ticks"`
	Rules     []snapshotRule               `json:"rules,omitempty"`
	Retired   []snapshotRule               `json:"retired,omitempty"`
	Levels    map[string]float64           `json:"levels,omitempty"`
	Pending   map[string]float64           `json:"pending_levels,omitempty"`
	Curves    map[string][]AutomationPoint `json:"curves,omitempty"`
	Ducks     map[string]int               `json:"ducks,omitempty"`
	Preempted map[string]int               `json:"preempted,omitempty"`
}

func NewDuckingAutomation(cfg DuckingConfig) (*DuckingAutomation, error) {
	if !(cfg.Threshold > 0 && cfg.Threshold <= 1) || math.IsNaN(cfg.Threshold) || math.IsInf(cfg.Threshold, 0) {
		return nil, ErrInvalidConfig
	}
	if cfg.MaxRulesPerTarget < 1 {
		return nil, ErrInvalidConfig
	}
	return &DuckingAutomation{
		cfg:      cfg,
		rules:    make(map[string]*duckRuleState),
		targets:  make(map[string]map[string]*duckRuleState),
		retired:  make(map[string]*retiredRule),
		levels:   make(map[string]float64),
		pending:  make(map[string]float64),
		curves:   make(map[string][]AutomationPoint),
		ducks:    make(map[string]int),
		preempts: make(map[string]int),
	}, nil
}

func validRule(rule DuckRule) bool {
	if strings.TrimSpace(rule.ID) == "" || strings.TrimSpace(rule.Target) == "" || strings.TrimSpace(rule.Source) == "" {
		return false
	}
	if !(rule.Depth > 0 && rule.Depth <= 1) || math.IsNaN(rule.Depth) || math.IsInf(rule.Depth, 0) {
		return false
	}
	if rule.AttackMs < 1 || rule.ReleaseMs < 1 || rule.Priority < 0 {
		return false
	}
	return true
}

func (d *DuckingAutomation) AddRule(rule DuckRule) error {
	if !validRule(rule) {
		return ErrInvalidRule
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, exists := d.rules[rule.ID]; exists {
		return ErrRuleExists
	}
	if len(d.targets[rule.Target]) >= d.cfg.MaxRulesPerTarget {
		return ErrRuleLimit
	}

	delete(d.retired, rule.ID)

	st := &duckRuleState{rule: rule}
	d.rules[rule.ID] = st
	if d.targets[rule.Target] == nil {
		d.targets[rule.Target] = make(map[string]*duckRuleState)
	}
	d.targets[rule.Target][rule.ID] = st
	d.recomputePreemption()
	return nil
}

func (d *DuckingAutomation) RemoveRule(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	st, exists := d.rules[id]
	if !exists {
		return ErrRuleNotFound
	}
	delete(d.rules, id)
	if targetRules := d.targets[st.rule.Target]; targetRules != nil {
		delete(targetRules, id)
		if len(targetRules) == 0 {
			delete(d.targets, st.rule.Target)
		}
	}
	if st.envelope > 0 {
		d.retired[id] = &retiredRule{rule: st.rule, envelope: st.envelope}
	} else {
		delete(d.retired, id)
	}
	d.recomputePreemption()
	return nil
}

func (d *DuckingAutomation) PushLevel(source string, level float64) error {
	if math.IsNaN(level) || math.IsInf(level, 0) || level < 0 || level > 1 {
		return ErrInvalidLevel
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if level == 0 {
		d.pending[source] = 0
	} else if current, exists := d.pending[source]; !exists || level > current {
		d.pending[source] = level
	}
	return nil
}

func (d *DuckingAutomation) Tick(dtMs int) error {
	if dtMs <= 0 {
		return ErrInvalidTick
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.ticks++
	d.nowMs += int64(dtMs)
	step := float64(dtMs)
	for source, level := range d.pending {
		d.levels[source] = level
	}
	d.pending = make(map[string]float64)

	for _, st := range d.rules {
		hit := d.levels[st.rule.Source] >= d.cfg.Threshold
		before := st.envelope
		if hit {
			st.envelope += step / float64(st.rule.AttackMs)
		} else {
			st.envelope -= step / float64(st.rule.ReleaseMs)
		}
		st.envelope = clampUnit(st.envelope)
		st.triggered = hit
		if before <= 0 && st.envelope > 0 {
			d.ducks[st.rule.Target]++
		}
	}

	for id, retired := range d.retired {
		retired.envelope -= step / float64(retired.rule.ReleaseMs)
		retired.envelope = clampUnit(retired.envelope)
		if retired.envelope <= 0 {
			delete(d.retired, id)
		}
	}

	d.recomputePreemption()
	for target, states := range d.byTarget() {
		for _, st := range states {
			if st.preempted {
				d.preempts[target]++
			}
		}
	}
	return nil
}

func clampUnit(value float64) float64 {
	if value <= 0 {
		return 0
	}
	if value >= 1 {
		return 1
	}
	return value
}

func (d *DuckingAutomation) byTarget() map[string][]*duckRuleState {
	groups := make(map[string][]*duckRuleState, len(d.targets))
	for _, states := range d.targets {
		for _, st := range states {
			if st.envelope > 0 {
				groups[st.rule.Target] = append(groups[st.rule.Target], st)
			}
		}
	}
	for _, retired := range d.retired {
		if retired.envelope > 0 {
			st := &duckRuleState{rule: retired.rule, envelope: retired.envelope}
			groups[retired.rule.Target] = append(groups[retired.rule.Target], st)
		}
	}
	return groups
}

func (d *DuckingAutomation) recomputePreemption() {
	for _, states := range d.byTarget() {
		maxPriority := 0
		for _, st := range states {
			if st.rule.Priority > maxPriority {
				maxPriority = st.rule.Priority
			}
		}
		for _, st := range states {
			if live, ok := d.rules[st.rule.ID]; ok && live == st {
				st.preempted = st.rule.Priority < maxPriority
			}
		}
	}
}

func (d *DuckingAutomation) SetAutomation(target string, points []AutomationPoint) error {
	if err := validateAutomation(points); err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if len(points) == 0 {
		delete(d.curves, target)
		return nil
	}
	curve := append([]AutomationPoint(nil), points...)
	d.curves[target] = curve
	return nil
}

func validateAutomation(points []AutomationPoint) error {
	var previous int64
	for index, point := range points {
		if point.AtMs < 0 || math.IsNaN(point.Gain) || math.IsInf(point.Gain, 0) || point.Gain < 0 || point.Gain > 1 {
			return ErrInvalidAutomation
		}
		if index > 0 && point.AtMs <= previous {
			return ErrInvalidAutomation
		}
		previous = point.AtMs
	}
	return nil
}

func (d *DuckingAutomation) GainAt(target string) float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.gainLocked(target)
}

func (d *DuckingAutomation) gainLocked(target string) float64 {
	automation := d.automationGainLocked(target)
	return math.Min(automation, d.duckGainLocked(target))
}

func (d *DuckingAutomation) automationGainLocked(target string) float64 {
	points := d.curves[target]
	if len(points) == 0 {
		return 1
	}
	if d.nowMs <= points[0].AtMs {
		return points[0].Gain
	}
	if d.nowMs >= points[len(points)-1].AtMs {
		return points[len(points)-1].Gain
	}

	right := sort.Search(len(points), func(i int) bool { return points[i].AtMs > d.nowMs })
	left := right - 1
	leftPoint := points[left]
	rightPoint := points[right]
	span := float64(rightPoint.AtMs - leftPoint.AtMs)
	offset := float64(d.nowMs - leftPoint.AtMs)
	return leftPoint.Gain + (rightPoint.Gain-leftPoint.Gain)*(offset/span)
}

func (d *DuckingAutomation) duckGainLocked(target string) float64 {
	states := d.byTarget()[target]
	if len(states) == 0 {
		return 1
	}

	maxPriority := 0
	for _, st := range states {
		if st.rule.Priority > maxPriority {
			maxPriority = st.rule.Priority
		}
	}

	best := 1.0
	for _, st := range states {
		if st.rule.Priority != maxPriority {
			continue
		}
		gain := 1 - st.envelope*(1-st.rule.Depth)
		if gain < best {
			best = gain
		}
	}
	return clampUnit(best)
}

func (d *DuckingAutomation) ActiveDucks(target string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.byTarget()[target])
}

func (d *DuckingAutomation) RuleState(id string) (RuleState, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	st, exists := d.rules[id]
	if !exists {
		return RuleState{}, false
	}
	return RuleState{
		ID:        st.rule.ID,
		Envelope:  st.envelope,
		Gain:      1 - st.envelope*(1-st.rule.Depth),
		Triggered: st.triggered,
		Preempted: st.preempted,
	}, true
}

func (d *DuckingAutomation) Stats(target string) DuckingStats {
	d.mu.Lock()
	defer d.mu.Unlock()

	active := len(d.byTarget()[target])
	return DuckingStats{
		Ticks:     d.ticks,
		ElapsedMs: d.nowMs,
		Rules:     len(d.targets[target]),
		Active:    active,
		Preempted: d.preempts[target],
		Ducks:     d.ducks[target],
		Gain:      d.gainLocked(target),
	}
}

func (d *DuckingAutomation) NowMs() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.nowMs
}

func (d *DuckingAutomation) Snapshot() ([]byte, error) {
	d.mu.Lock()
	payload := snapshotPayload{
		Version:   snapshotVersion,
		NowMs:     d.nowMs,
		Ticks:     d.ticks,
		Levels:    cloneFloatMap(d.levels),
		Pending:   cloneFloatMap(d.pending),
		Curves:    cloneCurves(d.curves),
		Ducks:     cloneIntMap(d.ducks),
		Preempted: cloneIntMap(d.preempts),
	}
	ids := make([]string, 0, len(d.rules))
	for id := range d.rules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		st := d.rules[id]
		payload.Rules = append(payload.Rules, snapshotRule{
			Rule:      st.rule,
			Envelope:  st.envelope,
			Triggered: st.triggered,
			Preempted: st.preempted,
		})
	}
	retiredIDs := make([]string, 0, len(d.retired))
	for id := range d.retired {
		retiredIDs = append(retiredIDs, id)
	}
	sort.Strings(retiredIDs)
	for _, id := range retiredIDs {
		retired := d.retired[id]
		payload.Retired = append(payload.Retired, snapshotRule{
			Rule:     retired.rule,
			Envelope: retired.envelope,
		})
	}
	d.mu.Unlock()

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func cloneFloatMap(source map[string]float64) map[string]float64 {
	if len(source) == 0 {
		return nil
	}
	clone := make(map[string]float64, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func cloneIntMap(source map[string]int) map[string]int {
	if len(source) == 0 {
		return nil
	}
	clone := make(map[string]int, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func cloneCurves(source map[string][]AutomationPoint) map[string][]AutomationPoint {
	if len(source) == 0 {
		return nil
	}
	clone := make(map[string][]AutomationPoint, len(source))
	for target, points := range source {
		clone[target] = append([]AutomationPoint(nil), points...)
	}
	return clone
}

func (d *DuckingAutomation) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.NowMs < 0 || payload.Ticks < 0 {
		return ErrBadSnapshot
	}

	rules := make(map[string]*duckRuleState, len(payload.Rules))
	targets := make(map[string]map[string]*duckRuleState)
	for _, snapshot := range payload.Rules {
		if !validRule(snapshot.Rule) || !validEnvelope(snapshot.Envelope) {
			return ErrBadSnapshot
		}
		if _, duplicate := rules[snapshot.Rule.ID]; duplicate {
			return ErrBadSnapshot
		}
		if len(targets[snapshot.Rule.Target]) >= d.cfg.MaxRulesPerTarget {
			return ErrBadSnapshot
		}
		st := &duckRuleState{
			rule:      snapshot.Rule,
			envelope:  snapshot.Envelope,
			triggered: snapshot.Triggered,
			preempted: snapshot.Preempted,
		}
		rules[st.rule.ID] = st
		if targets[st.rule.Target] == nil {
			targets[st.rule.Target] = make(map[string]*duckRuleState)
		}
		targets[st.rule.Target][st.rule.ID] = st
	}

	retired := make(map[string]*retiredRule, len(payload.Retired))
	for _, snapshot := range payload.Retired {
		if !validRule(snapshot.Rule) || !validEnvelope(snapshot.Envelope) {
			return ErrBadSnapshot
		}
		if snapshot.Envelope <= 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := rules[snapshot.Rule.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, duplicate := retired[snapshot.Rule.ID]; duplicate {
			return ErrBadSnapshot
		}
		retired[snapshot.Rule.ID] = &retiredRule{rule: snapshot.Rule, envelope: snapshot.Envelope}
	}

	levels := make(map[string]float64, len(payload.Levels))
	for source, level := range payload.Levels {
		if math.IsNaN(level) || math.IsInf(level, 0) || level < 0 || level > 1 {
			return ErrBadSnapshot
		}
		levels[source] = level
	}
	pending := make(map[string]float64, len(payload.Pending))
	for source, level := range payload.Pending {
		if math.IsNaN(level) || math.IsInf(level, 0) || level < 0 || level > 1 {
			return ErrBadSnapshot
		}
		pending[source] = level
	}

	curves := make(map[string][]AutomationPoint, len(payload.Curves))
	for target, points := range payload.Curves {
		if err := validateAutomation(points); err != nil {
			return ErrBadSnapshot
		}
		if len(points) > 0 {
			curves[target] = append([]AutomationPoint(nil), points...)
		}
	}

	ducks, ok := validCountMap(payload.Ducks)
	if !ok {
		return ErrBadSnapshot
	}
	preempts, ok := validCountMap(payload.Preempted)
	if !ok {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.nowMs = payload.NowMs
	d.ticks = payload.Ticks
	d.rules = rules
	d.targets = targets
	d.retired = retired
	d.levels = levels
	d.pending = pending
	d.curves = curves
	d.ducks = ducks
	d.preempts = preempts
	d.recomputePreemption()
	return nil
}

func validEnvelope(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1
}

func validCountMap(source map[string]int) (map[string]int, bool) {
	result := make(map[string]int, len(source))
	for key, value := range source {
		if value < 0 {
			return nil, false
		}
		result[key] = value
	}
	return result, true
}
