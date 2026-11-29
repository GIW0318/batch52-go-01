package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidName       = errors.New("invalid name")
	ErrDuplicate         = errors.New("duplicate definition")
	ErrUnknownComponent  = errors.New("unknown component")
	ErrUnknownProbe      = errors.New("unknown probe")
	ErrInvalidProbe      = errors.New("invalid probe definition")
	ErrInvalidThreshold  = errors.New("invalid threshold")
	ErrInvalidDependency = errors.New("invalid dependency")
	ErrUnknownDependency = errors.New("unknown dependency")
	ErrInvalidSilence    = errors.New("invalid silence deadline")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrOutOfOrderSample  = errors.New("out of order sample")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	StatusUnknown   = "unknown"
	StatusHealthy   = "healthy"
	StatusDegraded  = "degraded"
	StatusUnhealthy = "unhealthy"

	ProbeLiveness  = "liveness"
	ProbeReadiness = "readiness"
	ProbeBlackbox  = "blackbox"

	MaxComponents         = 64
	MaxProbesPerComponent = 16
	MaxDependencyDepth    = 8
	MaxHistory            = 512
)

// Component is one monitored component. Optional marks a component that may be
// absent without turning its dependents unhealthy.
type Component struct {
	Name     string
	Optional bool
}

// Probe is one health probe bound to a component.
type Probe struct {
	Name      string
	Component string
	Kind      string
	TimeoutMs int64
}

// Result is one probe sample.
type Result struct {
	OK bool
	At int64
}

// Threshold controls consecutive sample counting and flap suppression.
type Threshold struct {
	Successes    int
	Failures     int
	FlapWindowMs int64
	FlapLimit    int
}

// ProbeState is the per-probe view inside a report.
type ProbeState struct {
	Probe           string
	OK              bool
	At              int64
	ConsecutiveOK   int
	ConsecutiveFail int
}

// Health is the aggregated conclusion for one component at a point in time.
type Health struct {
	Component string
	Status    string
	Since     int64
	Reason    string
}

// Transition is one recorded status change.
type Transition struct {
	Component string
	From      string
	To        string
	At        int64
	Notified  bool
}

// Report explains the current per-probe state of one component.
type Report struct {
	Component    string
	Status       string
	Probes       []ProbeState
	Dependencies []string
}

type componentState struct {
	name         string
	optional     bool
	probes       []string
	dependencies []string
	status       string
	since        int64
	reason       string
	history      []Transition
	silenceUntil int64
	lastEvalAt   int64
	flapTimes    []int64
	pendingTo    string
	pendingAt    int64
}

type probeState struct {
	name            string
	component       string
	kind            string
	timeoutMs       int64
	consecutiveOK   int
	consecutiveFail int
	lastAt          int64
	lastOK          bool
	hasSample       bool
	status          string
}

type evaluation struct {
	status string
	reason string
}

// HealthProbeAggregator aggregates liveness, readiness and blackbox probes.
type HealthProbeAggregator struct {
	mu         sync.Mutex
	components map[string]*componentState
	probes     map[string]*probeState
	threshold  Threshold
}

// NewHealthProbeAggregator returns an empty aggregator.
func NewHealthProbeAggregator() *HealthProbeAggregator {
	return &HealthProbeAggregator{
		components: make(map[string]*componentState),
		probes:     make(map[string]*probeState),
		threshold:  Threshold{Successes: 1, Failures: 1},
	}
}

// DefineComponent registers one component.
func (a *HealthProbeAggregator) DefineComponent(c Component) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	name := strings.TrimSpace(c.Name)
	if name == "" {
		return ErrInvalidName
	}
	if _, ok := a.components[name]; ok {
		return ErrDuplicate
	}
	if len(a.components) >= MaxComponents {
		return ErrLimitExceeded
	}

	a.components[name] = &componentState{
		name:     name,
		optional: c.Optional,
		status:   StatusUnknown,
	}
	return nil
}

// DefineProbe registers one probe against an existing component.
func (a *HealthProbeAggregator) DefineProbe(p Probe) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	name := strings.TrimSpace(p.Name)
	component := strings.TrimSpace(p.Component)
	kind := strings.TrimSpace(p.Kind)
	if name == "" || (kind != ProbeLiveness && kind != ProbeReadiness && kind != ProbeBlackbox) || p.TimeoutMs <= 0 {
		return ErrInvalidProbe
	}
	c, ok := a.components[component]
	if !ok {
		return ErrUnknownComponent
	}
	if _, ok := a.probes[name]; ok {
		return ErrDuplicate
	}
	if len(c.probes) >= MaxProbesPerComponent {
		return ErrLimitExceeded
	}

	ps := &probeState{
		name:      name,
		component: component,
		kind:      kind,
		timeoutMs: p.TimeoutMs,
		status:    StatusUnknown,
	}
	a.probes[name] = ps
	c.probes = append(c.probes, name)
	return nil
}

// Report feeds one probe sample into the aggregator.
func (a *HealthProbeAggregator) Report(probe string, r Result) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ps, ok := a.probes[strings.TrimSpace(probe)]
	if !ok {
		return ErrUnknownProbe
	}
	if ps.hasSample {
		if r.At == ps.lastAt {
			return nil
		}
		if r.At < ps.lastAt {
			return ErrOutOfOrderSample
		}
	}

	if r.OK {
		ps.consecutiveOK++
		ps.consecutiveFail = 0
	} else {
		ps.consecutiveFail++
		ps.consecutiveOK = 0
	}
	ps.lastAt = r.At
	ps.lastOK = r.OK
	ps.hasSample = true
	ps.status = a.probeThresholdStatusLocked(ps)

	a.refreshAllLocked(r.At)
	return nil
}

// Health returns the aggregated health of one component at the given time.
func (a *HealthProbeAggregator) Health(component string, at int64) (Health, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	name := strings.TrimSpace(component)
	c, ok := a.components[name]
	if !ok {
		return Health{}, ErrUnknownComponent
	}

	if at >= c.lastEvalAt {
		a.refreshAllLocked(at)
	} else {
		return a.historicalHealthLocked(c, at), nil
	}
	return Health{
		Component: c.name,
		Status:    c.status,
		Since:     c.since,
		Reason:    c.reason,
	}, nil
}

// SetDependencies replaces the dependency list of one component.
func (a *HealthProbeAggregator) SetDependencies(component string, deps []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	name := strings.TrimSpace(component)
	c, ok := a.components[name]
	if !ok {
		return ErrUnknownComponent
	}

	next := make([]string, 0, len(deps))
	for _, raw := range deps {
		dep := strings.TrimSpace(raw)
		if dep == name {
			return ErrInvalidDependency
		}
		if dep == "" {
			return ErrUnknownDependency
		}
		if _, ok := a.components[dep]; !ok {
			return ErrUnknownDependency
		}
		next = append(next, dep)
	}
	if err := a.validateDependencyDepthLocked(name, next); err != nil {
		return err
	}

	c.dependencies = next
	return nil
}

// Silence suppresses notifications for a component until the given time.
func (a *HealthProbeAggregator) Silence(component string, until int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	c, ok := a.components[strings.TrimSpace(component)]
	if !ok {
		return ErrUnknownComponent
	}
	if until <= 0 {
		return ErrInvalidSilence
	}
	c.silenceUntil = until
	return nil
}

// SetThreshold replaces the consecutive-count and flap policy.
func (a *HealthProbeAggregator) SetThreshold(t Threshold) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validThreshold(t) {
		return ErrInvalidThreshold
	}
	a.threshold = t
	return nil
}

// History returns transitions whose timestamps fall in the inclusive range.
func (a *HealthProbeAggregator) History(component string, from, to int64) ([]Transition, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	c, ok := a.components[strings.TrimSpace(component)]
	if !ok {
		return nil, ErrUnknownComponent
	}
	out := make([]Transition, 0)
	for _, tr := range c.history {
		if tr.At >= from && tr.At <= to {
			out = append(out, tr)
		}
	}
	return out, nil
}

// Explain returns the probe level report of one component.
func (a *HealthProbeAggregator) Explain(component string) (Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	c, ok := a.components[strings.TrimSpace(component)]
	if !ok {
		return Report{}, ErrUnknownComponent
	}

	a.refreshAllLocked(a.latestTimestampLocked())
	probes := make([]ProbeState, 0, len(c.probes))
	for _, name := range c.probes {
		ps := a.probes[name]
		probes = append(probes, ProbeState{
			Probe:           ps.name,
			OK:              ps.lastOK,
			At:              ps.lastAt,
			ConsecutiveOK:   ps.consecutiveOK,
			ConsecutiveFail: ps.consecutiveFail,
		})
	}
	deps := append([]string(nil), c.dependencies...)
	return Report{
		Component:    c.name,
		Status:       c.status,
		Probes:       probes,
		Dependencies: deps,
	}, nil
}

// Components lists defined component names in ascending order.
func (a *HealthProbeAggregator) Components() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	out := make([]string, 0, len(a.components))
	for name := range a.components {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (a *HealthProbeAggregator) probeThresholdStatusLocked(ps *probeState) string {
	if ps.consecutiveOK >= a.threshold.Successes {
		return StatusHealthy
	}
	if ps.consecutiveFail >= a.threshold.Failures {
		return StatusUnhealthy
	}
	return ps.status
}

func (a *HealthProbeAggregator) probeStatusAtLocked(ps *probeState, at int64) string {
	if !ps.hasSample {
		return StatusUnknown
	}
	if at-ps.lastAt > ps.timeoutMs {
		return StatusUnhealthy
	}
	return a.probeThresholdStatusLocked(ps)
}

func (a *HealthProbeAggregator) refreshAllLocked(at int64) {
	names := make([]string, 0, len(a.components))
	for name := range a.components {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		a.refreshComponentLocked(a.components[name], at)
	}
}

func (a *HealthProbeAggregator) refreshComponentLocked(c *componentState, at int64) {
	if at < c.lastEvalAt {
		return
	}
	a.materializePendingLocked(c, at)

	ev := a.evaluateComponentLocked(c.name, at, make(map[string]bool), 0, false)
	if ev.status == c.status {
		c.pendingTo = ""
		c.pendingAt = 0
		c.lastEvalAt = at
		return
	}

	if allowedAt, limited := a.flapAllowedLocked(c, at); limited {
		c.pendingTo = ev.status
		if c.pendingAt == 0 || allowedAt < c.pendingAt {
			c.pendingAt = allowedAt
		}
		c.lastEvalAt = at
		return
	}

	a.recordTransitionLocked(c, ev.status, ev.reason, at)
	c.pendingTo = ""
	c.pendingAt = 0
	c.lastEvalAt = at
}

func (a *HealthProbeAggregator) materializePendingLocked(c *componentState, at int64) {
	if c.pendingTo == "" || at < c.pendingAt {
		return
	}

	ev := a.evaluateComponentLocked(c.name, at, make(map[string]bool), 0, false)
	if ev.status == c.status {
		c.pendingTo = ""
		c.pendingAt = 0
		return
	}

	transitionAt := c.pendingAt
	if transitionAt < c.lastEvalAt {
		transitionAt = at
	}
	a.recordTransitionLocked(c, ev.status, ev.reason, transitionAt)
	c.pendingTo = ""
	c.pendingAt = 0
}

func (a *HealthProbeAggregator) recordTransitionLocked(c *componentState, to, reason string, at int64) {
	if to == c.status {
		return
	}
	from := c.status
	if from == "" {
		from = StatusUnknown
	}
	notified := c.silenceUntil <= 0 || at >= c.silenceUntil
	c.history = append(c.history, Transition{
		Component: c.name,
		From:      from,
		To:        to,
		At:        at,
		Notified:  notified,
	})
	if len(c.history) > MaxHistory {
		keep := len(c.history) - MaxHistory
		copy(c.history, c.history[keep:])
		c.history = c.history[:MaxHistory]
	}
	c.status = to
	c.since = at
	c.reason = reason

	if a.threshold.FlapWindowMs > 0 && a.threshold.FlapLimit > 0 {
		c.flapTimes = append(c.flapTimes, at)
		if len(c.flapTimes) > MaxHistory {
			keep := len(c.flapTimes) - MaxHistory
			copy(c.flapTimes, c.flapTimes[keep:])
			c.flapTimes = c.flapTimes[:MaxHistory]
		}
	}
}

func (a *HealthProbeAggregator) flapAllowedLocked(c *componentState, at int64) (int64, bool) {
	t := a.threshold
	if t.FlapWindowMs <= 0 || t.FlapLimit <= 0 {
		return at, false
	}

	cutoff := at - t.FlapWindowMs
	first := 0
	for first < len(c.flapTimes) && c.flapTimes[first] <= cutoff {
		first++
	}
	if first > 0 {
		c.flapTimes = append([]int64(nil), c.flapTimes[first:]...)
	}
	if len(c.flapTimes) < t.FlapLimit {
		return at, false
	}
	return c.flapTimes[len(c.flapTimes)-t.FlapLimit] + t.FlapWindowMs, true
}

func (a *HealthProbeAggregator) evaluateComponentLocked(name string, at int64, visited map[string]bool, depth int, honorPending bool) evaluation {
	c, ok := a.components[name]
	if !ok || visited[name] || depth > MaxDependencyDepth {
		return evaluation{status: StatusUnknown}
	}
	if honorPending && c.pendingTo != "" && at < c.pendingAt {
		return evaluation{status: c.status, reason: c.reason}
	}
	visited[name] = true

	ev := evaluation{status: StatusUnknown}
	for _, probeName := range c.probes {
		ps := a.probes[probeName]
		status := a.probeStatusAtLocked(ps, at)
		reason := ""
		if status == StatusUnhealthy {
			if ps.hasSample && at-ps.lastAt > ps.timeoutMs {
				reason = "probe " + ps.name + " stale"
			} else {
				reason = "probe " + ps.name + " unhealthy"
			}
		}
		if worseStatus(ev.status, status) == status && status != StatusUnknown {
			ev = evaluation{status: status, reason: reason}
		}
	}

	for _, depName := range c.dependencies {
		if visited[depName] {
			continue
		}
		dep := a.components[depName]
		if dep == nil {
			continue
		}
		depEval := a.evaluateComponentLocked(depName, at, visited, depth+1, true)
		status := depEval.status
		reason := depEval.reason
		if dep.optional {
			if status == StatusUnhealthy || status == StatusDegraded {
				status = StatusDegraded
				reason = "optional dependency " + dep.name + " " + depEval.status
			}
		}
		if worseStatus(ev.status, status) == status && status != StatusUnknown {
			ev = evaluation{status: status, reason: reason}
		}
	}
	return ev
}

func worseStatus(a, b string) string {
	if a == StatusUnknown {
		return b
	}
	if b == StatusUnknown {
		return a
	}
	if statusSeverity(b) > statusSeverity(a) {
		return b
	}
	return a
}

func statusSeverity(status string) int {
	switch status {
	case StatusUnhealthy:
		return 3
	case StatusDegraded:
		return 2
	case StatusHealthy:
		return 1
	default:
		return 0
	}
}

func (a *HealthProbeAggregator) validateDependencyDepthLocked(root string, candidate []string) error {
	path := make(map[string]bool)
	var visit func(name string, depth int) error
	visit = func(name string, depth int) error {
		if path[name] {
			return nil
		}
		if depth > MaxDependencyDepth {
			return ErrLimitExceeded
		}
		path[name] = true
		defer delete(path, name)

		c, ok := a.components[name]
		if !ok {
			return ErrUnknownDependency
		}
		deps := c.dependencies
		if name == root {
			deps = candidate
		}
		for _, dep := range deps {
			if err := visit(dep, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(root, 0)
}

func (a *HealthProbeAggregator) latestTimestampLocked() int64 {
	var latest int64
	for _, ps := range a.probes {
		if ps.hasSample && ps.lastAt > latest {
			latest = ps.lastAt
		}
	}
	for _, c := range a.components {
		if c.lastEvalAt > latest {
			latest = c.lastEvalAt
		}
		if len(c.history) > 0 && c.history[len(c.history)-1].At > latest {
			latest = c.history[len(c.history)-1].At
		}
	}
	return latest
}

func (a *HealthProbeAggregator) historicalHealthLocked(c *componentState, at int64) Health {
	status := StatusUnknown
	var since int64
	for _, tr := range c.history {
		if tr.At > at {
			break
		}
		status = tr.To
		since = tr.At
	}
	return Health{Component: c.name, Status: status, Since: since}
}

type snapshotData struct {
	Version    int                 `json:"version"`
	Threshold  Threshold           `json:"threshold"`
	Components []snapshotComponent `json:"components"`
	Probes     []snapshotProbe     `json:"probes"`
}

type snapshotComponent struct {
	Name         string       `json:"name"`
	Optional     bool         `json:"optional"`
	Probes       []string     `json:"probes"`
	Dependencies []string     `json:"dependencies"`
	Status       string       `json:"status"`
	Since        int64        `json:"since"`
	Reason       string       `json:"reason"`
	History      []Transition `json:"history"`
	SilenceUntil int64        `json:"silence_until"`
	LastEvalAt   int64        `json:"last_eval_at"`
	FlapTimes    []int64      `json:"flap_times"`
	PendingTo    string       `json:"pending_to"`
	PendingAt    int64        `json:"pending_at"`
}

type snapshotProbe struct {
	Name            string `json:"name"`
	Component       string `json:"component"`
	Kind            string `json:"kind"`
	TimeoutMs       int64  `json:"timeout_ms"`
	ConsecutiveOK   int    `json:"consecutive_ok"`
	ConsecutiveFail int    `json:"consecutive_fail"`
	LastAt          int64  `json:"last_at"`
	LastOK          bool   `json:"last_ok"`
	HasSample       bool   `json:"has_sample"`
	Status          string `json:"status"`
}

// Snapshot serialises the whole aggregator state.
func (a *HealthProbeAggregator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	s := snapshotData{
		Version:   1,
		Threshold: a.threshold,
	}
	names := make([]string, 0, len(a.components))
	for name := range a.components {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		c := a.components[name]
		s.Components = append(s.Components, snapshotComponent{
			Name:         c.name,
			Optional:     c.optional,
			Probes:       append([]string(nil), c.probes...),
			Dependencies: append([]string(nil), c.dependencies...),
			Status:       c.status,
			Since:        c.since,
			Reason:       c.reason,
			History:      append([]Transition(nil), c.history...),
			SilenceUntil: c.silenceUntil,
			LastEvalAt:   c.lastEvalAt,
			FlapTimes:    append([]int64(nil), c.flapTimes...),
			PendingTo:    c.pendingTo,
			PendingAt:    c.pendingAt,
		})
	}
	probeNames := make([]string, 0, len(a.probes))
	for name := range a.probes {
		probeNames = append(probeNames, name)
	}
	sort.Strings(probeNames)
	for _, name := range probeNames {
		ps := a.probes[name]
		s.Probes = append(s.Probes, snapshotProbe{
			Name:            ps.name,
			Component:       ps.component,
			Kind:            ps.kind,
			TimeoutMs:       ps.timeoutMs,
			ConsecutiveOK:   ps.consecutiveOK,
			ConsecutiveFail: ps.consecutiveFail,
			LastAt:          ps.lastAt,
			LastOK:          ps.lastOK,
			HasSample:       ps.hasSample,
			Status:          ps.status,
		})
	}
	return json.Marshal(s)
}

// Restore replaces the whole aggregator state from a snapshot payload.
func (a *HealthProbeAggregator) Restore(data []byte) error {
	var s snapshotData
	if err := json.Unmarshal(data, &s); err != nil || s.Version != 1 {
		return ErrBadSnapshot
	}
	if !validThreshold(s.Threshold) || len(s.Components) > MaxComponents || len(s.Probes) > MaxComponents*MaxProbesPerComponent {
		return ErrBadSnapshot
	}

	components := make(map[string]*componentState, len(s.Components))
	probes := make(map[string]*probeState, len(s.Probes))
	for _, sc := range s.Components {
		name := strings.TrimSpace(sc.Name)
		if name == "" || name != sc.Name {
			return ErrBadSnapshot
		}
		if _, ok := components[name]; ok {
			return ErrBadSnapshot
		}
		if !validStatus(sc.Status, true) || len(sc.Probes) > MaxProbesPerComponent || len(sc.History) > MaxHistory {
			return ErrBadSnapshot
		}
		if sc.SilenceUntil < 0 || sc.PendingAt < 0 {
			return ErrBadSnapshot
		}
		if sc.PendingTo != "" && !validStatus(sc.PendingTo, true) {
			return ErrBadSnapshot
		}
		history := append([]Transition(nil), sc.History...)
		for i, tr := range history {
			if tr.Component != name || !validStatus(tr.From, true) || !validStatus(tr.To, true) {
				return ErrBadSnapshot
			}
			if i > 0 && tr.At < history[i-1].At {
				return ErrBadSnapshot
			}
		}
		flapTimes := append([]int64(nil), sc.FlapTimes...)
		for i, ts := range flapTimes {
			if i > 0 && ts < flapTimes[i-1] {
				return ErrBadSnapshot
			}
		}
		components[name] = &componentState{
			name:         name,
			optional:     sc.Optional,
			probes:       append([]string(nil), sc.Probes...),
			dependencies: append([]string(nil), sc.Dependencies...),
			status:       sc.Status,
			since:        sc.Since,
			reason:       sc.Reason,
			history:      history,
			silenceUntil: sc.SilenceUntil,
			lastEvalAt:   sc.LastEvalAt,
			flapTimes:    flapTimes,
			pendingTo:    sc.PendingTo,
			pendingAt:    sc.PendingAt,
		}
	}

	for _, sp := range s.Probes {
		name := strings.TrimSpace(sp.Name)
		component := strings.TrimSpace(sp.Component)
		if name == "" || name != sp.Name || (sp.Kind != ProbeLiveness && sp.Kind != ProbeReadiness && sp.Kind != ProbeBlackbox) || sp.TimeoutMs <= 0 {
			return ErrBadSnapshot
		}
		if _, ok := probes[name]; ok {
			return ErrBadSnapshot
		}
		c, ok := components[component]
		if !ok {
			return ErrBadSnapshot
		}
		if sp.ConsecutiveOK < 0 || sp.ConsecutiveFail < 0 || !validStatus(sp.Status, true) {
			return ErrBadSnapshot
		}
		probes[name] = &probeState{
			name:            name,
			component:       component,
			kind:            sp.Kind,
			timeoutMs:       sp.TimeoutMs,
			consecutiveOK:   sp.ConsecutiveOK,
			consecutiveFail: sp.ConsecutiveFail,
			lastAt:          sp.LastAt,
			lastOK:          sp.LastOK,
			hasSample:       sp.HasSample,
			status:          sp.Status,
		}
		if !containsString(c.probes, name) {
			return ErrBadSnapshot
		}
	}
	for _, c := range components {
		seen := make(map[string]bool, len(c.probes))
		for _, probeName := range c.probes {
			ps, ok := probes[probeName]
			if !ok || ps.component != c.name || seen[probeName] {
				return ErrBadSnapshot
			}
			seen[probeName] = true
		}
		for _, dep := range c.dependencies {
			if dep == c.name {
				return ErrBadSnapshot
			}
			if _, ok := components[dep]; !ok {
				return ErrBadSnapshot
			}
		}
	}

	check := &HealthProbeAggregator{components: components, probes: probes, threshold: s.Threshold}
	for _, c := range components {
		if err := check.validateDependencyDepthLocked(c.name, c.dependencies); err != nil {
			return ErrBadSnapshot
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.components = components
	a.probes = probes
	a.threshold = s.Threshold
	return nil
}

func validThreshold(t Threshold) bool {
	return t.Successes > 0 && t.Failures > 0 && t.FlapWindowMs >= 0 && t.FlapLimit >= 0
}

func validStatus(status string, allowUnknown bool) bool {
	switch status {
	case StatusHealthy, StatusDegraded, StatusUnhealthy:
		return true
	case StatusUnknown:
		return allowUnknown
	default:
		return false
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
