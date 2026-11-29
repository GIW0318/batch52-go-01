package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidComponent   = errors.New("invalid component")
	ErrDuplicateComponent = errors.New("duplicate component")
	ErrComponentLimit     = errors.New("component limit reached")
	ErrUnknownComponent   = errors.New("unknown component")
	ErrEdgeLimit          = errors.New("dependency edge limit reached")
	ErrDuplicateEdge      = errors.New("duplicate dependency edge")
	ErrCycle              = errors.New("dependency cycle")
	ErrInvalidSignal      = errors.New("invalid signal")
	ErrInvalidPolicy      = errors.New("invalid rollup policy")
	ErrInvalidMaintenance = errors.New("invalid maintenance window")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	defaultMaxComponents = 1024
	snapshotVersion      = 1
)

// Status is the externally published state of a component.
type Status string

// Status values understood by the evaluator.
const (
	StatusOK          Status = "ok"
	StatusDegraded    Status = "degraded"
	StatusOutage      Status = "outage"
	StatusMaintenance Status = "maintenance"
	StatusUnknown     Status = "unknown"
)

// Component declares one node of the dependency graph.
type Component struct {
	ID           string
	OptionalDeps []string
}

// Signal is one reported state with its observation time.
type Signal struct {
	Level Status
	At    time.Time
}

// Policy controls freshness and state transition hysteresis.
type Policy struct {
	MinHits  int
	Sustain  time.Duration
	FreshFor time.Duration
}

// Stats reports evaluator counters.
type Stats struct {
	Components  int
	Edges       int
	Reports     int
	Transitions int
	Flaps       int
}

type edgeState struct {
	optional bool
}

type componentState struct {
	id               string
	optionalDeps     []string
	optionalSet      map[string]struct{}
	outgoing         map[string]edgeState
	signal           Signal
	hasSignal        bool
	published        Status
	maintenanceUntil time.Time
	pending          Status
	pendingHits      int
	pendingSince     time.Time
	pendingFlap      bool
}

// StatusRollupEvaluator aggregates component signals along dependency edges.
type StatusRollupEvaluator struct {
	mu            sync.Mutex
	maxComponents int
	maxEdges      int
	policy        Policy
	now           time.Time
	components    map[string]*componentState
	stats         Stats
}

// NewStatusRollupEvaluator creates an empty evaluator; non-positive maxComponents selects the default.
func NewStatusRollupEvaluator(maxComponents int, p Policy) *StatusRollupEvaluator {
	if maxComponents <= 0 {
		maxComponents = defaultMaxComponents
	}
	return &StatusRollupEvaluator{
		maxComponents: maxComponents,
		maxEdges:      maxComponents,
		policy:        sanitizeInitialPolicy(p),
		components:    make(map[string]*componentState),
	}
}

// SetNow sets the clock used by StatusOf and maintenance checks.
func (e *StatusRollupEvaluator) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.now = now
	for _, id := range e.sortedComponentIDsLocked() {
		e.reconcileMaintenanceLocked(e.components[id], now)
	}
}

// AddComponent registers one component.
func (e *StatusRollupEvaluator) AddComponent(c Component) error {
	id := strings.TrimSpace(c.ID)
	if id == "" {
		return ErrInvalidComponent
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.components[id]; ok {
		return ErrDuplicateComponent
	}
	if len(e.components) >= e.maxComponents {
		return ErrComponentLimit
	}

	optional := normalizeIDs(c.OptionalDeps)
	optionalSet := make(map[string]struct{}, len(optional))
	for _, dep := range optional {
		optionalSet[dep] = struct{}{}
	}
	e.components[id] = &componentState{
		id:           id,
		optionalDeps: optional,
		optionalSet:  optionalSet,
		outgoing:     make(map[string]edgeState),
		published:    StatusOK,
	}
	return nil
}

// AddEdge declares that from depends on to.
func (e *StatusRollupEvaluator) AddEdge(from, to string) error {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)

	e.mu.Lock()
	defer e.mu.Unlock()

	fromComponent, ok := e.components[from]
	if !ok {
		return ErrUnknownComponent
	}
	if _, ok := e.components[to]; !ok {
		return ErrUnknownComponent
	}
	if from == to {
		return ErrCycle
	}
	if _, ok := fromComponent.outgoing[to]; ok {
		return ErrDuplicateEdge
	}
	if e.pathExistsLocked(to, from) {
		return ErrCycle
	}
	if e.edgeCountLocked() >= e.maxEdges {
		return ErrEdgeLimit
	}

	_, optional := fromComponent.optionalSet[to]
	fromComponent.outgoing[to] = edgeState{optional: optional}
	return nil
}

// Report records one signal for a component.
func (e *StatusRollupEvaluator) Report(component string, signal Signal, at time.Time) error {
	id := strings.TrimSpace(component)

	e.mu.Lock()
	defer e.mu.Unlock()

	c, ok := e.components[id]
	if !ok {
		return ErrUnknownComponent
	}
	if !isReportableStatus(signal.Level) || signal.At.IsZero() {
		return ErrInvalidSignal
	}
	if at.IsZero() {
		at = signal.At
	}

	c.signal = signal
	c.hasSignal = true
	e.stats.Reports++

	if e.reconcileMaintenanceLocked(c, at) {
		return nil
	}
	e.observeLocked(c, e.rollupDesiredLocked(c, at), at, true)
	return nil
}

// StatusOf returns the externally published status of one component.
func (e *StatusRollupEvaluator) StatusOf(component string) (Status, error) {
	id := strings.TrimSpace(component)

	e.mu.Lock()
	defer e.mu.Unlock()

	c, ok := e.components[id]
	if !ok {
		return "", ErrUnknownComponent
	}
	e.reconcileMaintenanceLocked(c, e.now)
	return c.published, nil
}

// Evaluate rolls the graph up and returns the overall status at the given time.
func (e *StatusRollupEvaluator) Evaluate(at time.Time) (Status, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if at.IsZero() {
		at = e.now
	}
	if len(e.components) == 0 {
		return StatusOK, nil
	}

	for _, id := range e.topologicalOrderLocked() {
		c := e.components[id]
		if e.reconcileMaintenanceLocked(c, at) {
			continue
		}
		e.observeLocked(c, e.rollupDesiredLocked(c, at), at, false)
	}

	incoming := make(map[string]int, len(e.components))
	for _, c := range e.components {
		for to := range c.outgoing {
			incoming[to]++
		}
	}

	included := make(map[string]struct{}, len(e.components))
	stack := make([]string, 0, len(e.components))
	for _, id := range e.sortedComponentIDsLocked() {
		if incoming[id] == 0 {
			stack = append(stack, id)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, ok := included[id]; ok {
			continue
		}
		included[id] = struct{}{}
		for to, edge := range e.components[id].outgoing {
			if !edge.optional {
				stack = append(stack, to)
			}
		}
	}

	overall := StatusOK
	for _, id := range e.sortedComponentIDsLocked() {
		if _, ok := included[id]; !ok {
			continue
		}
		overall = worseStatus(overall, e.components[id].published)
	}
	if overall == StatusUnknown {
		overall = StatusDegraded
	}
	return overall, nil
}

// SetPolicy replaces the freshness and hysteresis policy.
func (e *StatusRollupEvaluator) SetPolicy(p Policy) error {
	if !validPolicy(p) {
		return ErrInvalidPolicy
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.policy = p
	return nil
}

// Maintenance pins a component in maintenance until the given time.
func (e *StatusRollupEvaluator) Maintenance(component string, until time.Time) error {
	id := strings.TrimSpace(component)

	e.mu.Lock()
	defer e.mu.Unlock()

	c, ok := e.components[id]
	if !ok {
		return ErrUnknownComponent
	}
	if until.IsZero() {
		return ErrInvalidMaintenance
	}

	c.maintenanceUntil = until
	e.reconcileMaintenanceLocked(c, e.now)
	return nil
}

// Cycle reports a dependency cycle when one exists.
func (e *StatusRollupEvaluator) Cycle() ([]string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	path := e.findCycleLocked()
	if len(path) == 0 {
		return nil, false
	}
	return path, true
}

// Stats returns a copy of the evaluator counters.
func (e *StatusRollupEvaluator) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()

	stats := e.stats
	stats.Components = len(e.components)
	stats.Edges = e.edgeCountLocked()
	return stats
}

type snapshotComponent struct {
	ID               string    `json:"id"`
	OptionalDeps     []string  `json:"optional_deps,omitempty"`
	Signal           Signal    `json:"signal"`
	HasSignal        bool      `json:"has_signal"`
	Published        Status    `json:"published"`
	MaintenanceUntil time.Time `json:"maintenance_until"`
	Pending          Status    `json:"pending,omitempty"`
	PendingHits      int       `json:"pending_hits,omitempty"`
	PendingSince     time.Time `json:"pending_since"`
	PendingFlap      bool      `json:"pending_flap,omitempty"`
}

type snapshotEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Optional bool   `json:"optional"`
}

type snapshotPayload struct {
	Version    int                 `json:"version"`
	Components []snapshotComponent `json:"components"`
	Edges      []snapshotEdge      `json:"edges"`
	Policy     Policy              `json:"policy"`
	Now        time.Time           `json:"now"`
	Stats      Stats               `json:"stats"`
}

// Snapshot serialises the whole evaluator state.
func (e *StatusRollupEvaluator) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Policy:  e.policy,
		Now:     e.now,
		Stats:   e.stats,
	}
	payload.Stats.Components = len(e.components)
	payload.Stats.Edges = e.edgeCountLocked()

	for _, id := range e.sortedComponentIDsLocked() {
		c := e.components[id]
		payload.Components = append(payload.Components, snapshotComponent{
			ID:               c.id,
			OptionalDeps:     append([]string(nil), c.optionalDeps...),
			Signal:           c.signal,
			HasSignal:        c.hasSignal,
			Published:        c.published,
			MaintenanceUntil: c.maintenanceUntil,
			Pending:          c.pending,
			PendingHits:      c.pendingHits,
			PendingSince:     c.pendingSince,
			PendingFlap:      c.pendingFlap,
		})
	}

	for _, from := range e.sortedComponentIDsLocked() {
		c := e.components[from]
		targets := make([]string, 0, len(c.outgoing))
		for to := range c.outgoing {
			targets = append(targets, to)
		}
		sort.Strings(targets)
		for _, to := range targets {
			payload.Edges = append(payload.Edges, snapshotEdge{
				From:     from,
				To:       to,
				Optional: c.outgoing[to].optional,
			})
		}
	}

	return json.Marshal(payload)
}

// Restore replaces the whole evaluator state from a snapshot payload.
func (e *StatusRollupEvaluator) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if !validPolicy(payload.Policy) || len(payload.Components) > e.maxComponents || len(payload.Edges) > e.maxEdges {
		return ErrBadSnapshot
	}
	if payload.Stats.Reports < 0 || payload.Stats.Transitions < 0 || payload.Stats.Flaps < 0 ||
		payload.Stats.Components != len(payload.Components) || payload.Stats.Edges != len(payload.Edges) {
		return ErrBadSnapshot
	}

	components := make(map[string]*componentState, len(payload.Components))
	for _, sc := range payload.Components {
		id := strings.TrimSpace(sc.ID)
		if id == "" || id != sc.ID {
			return ErrBadSnapshot
		}
		if _, ok := components[id]; ok {
			return ErrBadSnapshot
		}
		if !isPublishedStatus(sc.Published) || sc.PendingHits < 0 {
			return ErrBadSnapshot
		}
		if sc.Pending != "" && !isStatus(sc.Pending) {
			return ErrBadSnapshot
		}
		if sc.Pending == "" && (sc.PendingHits != 0 || sc.PendingFlap || !sc.PendingSince.IsZero()) {
			return ErrBadSnapshot
		}
		if sc.Published == StatusMaintenance && sc.MaintenanceUntil.IsZero() {
			return ErrBadSnapshot
		}
		if sc.HasSignal {
			if !isReportableStatus(sc.Signal.Level) || sc.Signal.At.IsZero() {
				return ErrBadSnapshot
			}
		} else if sc.Signal.Level != "" || !sc.Signal.At.IsZero() {
			return ErrBadSnapshot
		}

		optional := normalizeIDs(sc.OptionalDeps)
		optionalSet := make(map[string]struct{}, len(optional))
		for _, dep := range optional {
			optionalSet[dep] = struct{}{}
		}
		components[id] = &componentState{
			id:               id,
			optionalDeps:     optional,
			optionalSet:      optionalSet,
			outgoing:         make(map[string]edgeState),
			signal:           sc.Signal,
			hasSignal:        sc.HasSignal,
			published:        sc.Published,
			maintenanceUntil: sc.MaintenanceUntil,
			pending:          sc.Pending,
			pendingHits:      sc.PendingHits,
			pendingSince:     sc.PendingSince,
			pendingFlap:      sc.PendingFlap,
		}
	}

	for _, edge := range payload.Edges {
		from := strings.TrimSpace(edge.From)
		to := strings.TrimSpace(edge.To)
		if from != edge.From || to != edge.To {
			return ErrBadSnapshot
		}
		fromComponent, ok := components[from]
		if !ok {
			return ErrBadSnapshot
		}
		if _, ok := components[to]; !ok || from == to {
			return ErrBadSnapshot
		}
		if _, ok := fromComponent.outgoing[to]; ok {
			return ErrBadSnapshot
		}
		_, optional := fromComponent.optionalSet[to]
		if optional != edge.Optional {
			return ErrBadSnapshot
		}
		fromComponent.outgoing[to] = edgeState{optional: edge.Optional}
	}
	if graphHasCycle(components) {
		return ErrBadSnapshot
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.components = components
	e.policy = payload.Policy
	e.now = payload.Now
	e.stats = payload.Stats
	return nil
}

func sanitizeInitialPolicy(p Policy) Policy {
	if p.MinHits < 0 {
		p.MinHits = 0
	}
	if p.Sustain < 0 {
		p.Sustain = 0
	}
	if p.FreshFor < 0 {
		p.FreshFor = 0
	}
	return p
}

func validPolicy(p Policy) bool {
	return p.MinHits >= 0 && p.Sustain >= 0 && p.FreshFor >= 0
}

func normalizeIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func isReportableStatus(status Status) bool {
	return status == StatusOK || status == StatusDegraded || status == StatusOutage
}

func isPublishedStatus(status Status) bool {
	return status == StatusOK || status == StatusDegraded || status == StatusOutage ||
		status == StatusMaintenance || status == StatusUnknown
}

func isStatus(status Status) bool {
	return status == StatusOK || status == StatusDegraded || status == StatusOutage ||
		status == StatusMaintenance || status == StatusUnknown
}

func (e *StatusRollupEvaluator) sortedComponentIDsLocked() []string {
	ids := make([]string, 0, len(e.components))
	for id := range e.components {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (e *StatusRollupEvaluator) edgeCountLocked() int {
	count := 0
	for _, c := range e.components {
		count += len(c.outgoing)
	}
	return count
}

func (e *StatusRollupEvaluator) pathExistsLocked(start, target string) bool {
	visited := make(map[string]struct{})
	stack := []string{start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == target {
			return true
		}
		if _, ok := visited[id]; ok {
			continue
		}
		visited[id] = struct{}{}
		c := e.components[id]
		if c == nil {
			continue
		}
		for to := range c.outgoing {
			stack = append(stack, to)
		}
	}
	return false
}

func (e *StatusRollupEvaluator) topologicalOrderLocked() []string {
	ids := e.sortedComponentIDsLocked()
	state := make(map[string]uint8, len(ids))
	order := make([]string, 0, len(ids))
	var visit func(string)
	visit = func(id string) {
		if state[id] != 0 {
			return
		}
		state[id] = 1
		c := e.components[id]
		targets := make([]string, 0, len(c.outgoing))
		for to := range c.outgoing {
			targets = append(targets, to)
		}
		sort.Strings(targets)
		for _, to := range targets {
			visit(to)
		}
		state[id] = 2
		order = append(order, id)
	}
	for _, id := range ids {
		visit(id)
	}
	return order
}

func (e *StatusRollupEvaluator) maintenanceActive(c *componentState, at time.Time) bool {
	return !c.maintenanceUntil.IsZero() && at.Before(c.maintenanceUntil)
}

func (e *StatusRollupEvaluator) reconcileMaintenanceLocked(c *componentState, at time.Time) bool {
	if e.maintenanceActive(c, at) {
		e.forcePublishLocked(c, StatusMaintenance)
		return true
	}
	if !c.maintenanceUntil.IsZero() {
		c.maintenanceUntil = time.Time{}
		if c.published == StatusMaintenance {
			e.forcePublishLocked(c, e.rollupDesiredLocked(c, at))
		}
	}
	return false
}

func (e *StatusRollupEvaluator) signalStatusLocked(c *componentState, at time.Time) Status {
	if !c.hasSignal {
		return StatusOK
	}
	if at.After(c.signal.At) && at.Sub(c.signal.At) > e.policy.FreshFor {
		return StatusUnknown
	}
	return c.signal.Level
}

func (e *StatusRollupEvaluator) rollupDesiredLocked(c *componentState, at time.Time) Status {
	if e.maintenanceActive(c, at) {
		return StatusMaintenance
	}

	result := e.signalStatusLocked(c, at)
	for to, edge := range c.outgoing {
		if edge.optional {
			continue
		}
		dependency := e.components[to]
		if dependency == nil {
			continue
		}
		result = worseStatus(result, normalizeForParent(dependency.published))
	}
	return result
}

func normalizeForParent(status Status) Status {
	switch status {
	case StatusMaintenance:
		return StatusOK
	case StatusUnknown:
		return StatusDegraded
	default:
		return status
	}
}

func statusSeverity(status Status) int {
	switch status {
	case StatusOK:
		return 0
	case StatusMaintenance:
		return 1
	case StatusDegraded, StatusUnknown:
		return 2
	case StatusOutage:
		return 3
	default:
		return 2
	}
}

func worseStatus(a, b Status) Status {
	aRank := statusSeverity(a)
	bRank := statusSeverity(b)
	if bRank > aRank {
		return b
	}
	if bRank < aRank {
		return a
	}
	if a == StatusUnknown && b == StatusDegraded {
		return b
	}
	if b == StatusUnknown && a == StatusDegraded {
		return a
	}
	return a
}

func (e *StatusRollupEvaluator) observeLocked(c *componentState, desired Status, at time.Time, hit bool) {
	if desired == c.published {
		if c.pending != "" {
			c.pending = ""
			c.pendingHits = 0
			c.pendingSince = time.Time{}
			c.pendingFlap = false
		}
		return
	}

	if c.pending != desired {
		c.pending = desired
		c.pendingHits = 0
		c.pendingSince = at
		c.pendingFlap = true
		e.stats.Flaps++
	}
	if hit && c.pendingHits < int(^uint(0)>>1) {
		c.pendingHits++
	}

	met := e.policy.MinHits <= 1
	if !met && e.policy.MinHits > 0 && c.pendingHits >= e.policy.MinHits {
		met = true
	}
	if !met && e.policy.Sustain > 0 && !at.Before(c.pendingSince) &&
		at.Sub(c.pendingSince) >= e.policy.Sustain {
		met = true
	}
	if !met {
		return
	}

	if c.pendingFlap {
		if e.stats.Flaps > 0 {
			e.stats.Flaps--
		}
		c.pendingFlap = false
	}
	c.published = desired
	e.stats.Transitions++
	c.pending = ""
	c.pendingHits = 0
	c.pendingSince = time.Time{}
}

func (e *StatusRollupEvaluator) forcePublishLocked(c *componentState, status Status) {
	if c.published != status {
		c.published = status
		e.stats.Transitions++
	}
	c.pending = ""
	c.pendingHits = 0
	c.pendingSince = time.Time{}
	c.pendingFlap = false
}

func (e *StatusRollupEvaluator) findCycleLocked() []string {
	state := make(map[string]uint8, len(e.components))
	stack := make([]string, 0, len(e.components))
	position := make(map[string]int, len(e.components))

	var visit func(string) []string
	visit = func(id string) []string {
		state[id] = 1
		position[id] = len(stack)
		stack = append(stack, id)

		c := e.components[id]
		targets := make([]string, 0, len(c.outgoing))
		for to := range c.outgoing {
			targets = append(targets, to)
		}
		sort.Strings(targets)
		for _, to := range targets {
			switch state[to] {
			case 0:
				if cycle := visit(to); cycle != nil {
					return cycle
				}
			case 1:
				start := position[to]
				cycle := append([]string(nil), stack[start:]...)
				cycle = append(cycle, to)
				return cycle
			}
		}

		stack = stack[:len(stack)-1]
		delete(position, id)
		state[id] = 2
		return nil
	}

	for _, id := range e.sortedComponentIDsLocked() {
		if state[id] == 0 {
			if cycle := visit(id); cycle != nil {
				return cycle
			}
		}
	}
	return nil
}

func graphHasCycle(components map[string]*componentState) bool {
	state := make(map[string]uint8, len(components))
	ids := make([]string, 0, len(components))
	for id := range components {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var visit func(string) bool
	visit = func(id string) bool {
		state[id] = 1
		c := components[id]
		targets := make([]string, 0, len(c.outgoing))
		for to := range c.outgoing {
			targets = append(targets, to)
		}
		sort.Strings(targets)
		for _, to := range targets {
			switch state[to] {
			case 0:
				if visit(to) {
					return true
				}
			case 1:
				return true
			}
		}
		state[id] = 2
		return false
	}
	for _, id := range ids {
		if state[id] == 0 && visit(id) {
			return true
		}
	}
	return false
}
