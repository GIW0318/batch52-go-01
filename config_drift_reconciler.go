package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidResource   = errors.New("invalid resource")
	ErrUnknownResource   = errors.New("unknown resource")
	ErrInvalidSpec       = errors.New("invalid spec")
	ErrInvalidMode       = errors.New("invalid mode")
	ErrInvalidIgnore     = errors.New("invalid ignore path")
	ErrInvalidGeneration = errors.New("invalid generation")
	ErrStalePlan         = errors.New("stale plan")
	ErrReportMode        = errors.New("writeback disabled in report mode")
	ErrUnknownPlan       = errors.New("unknown plan")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Mode selects between observation only and controlled writeback.
type Mode string

const (
	ModeReport Mode = "report"
	ModeAuto   Mode = "auto"

	ClassSensitive = "sensitive"
	ClassImmutable = "immutable"
	ClassMutable   = "mutable"

	MaxResources   = 64
	MaxFields      = 32
	MaxIgnorePaths = 16
	MaxHistory     = 128
)

// Spec is one side of a configuration comparison.
type Spec struct {
	Fields    map[string]string
	Defaults  map[string]string
	Immutable []string
}

// Change is one field level difference.
type Change struct {
	Path     string
	Desired  string
	Observed string
	Class    string
}

// Plan is the writeback plan bound to one desired generation.
type Plan struct {
	ID         string
	Kind       string
	Name       string
	Generation int64
	Changes    []Change
}

// Result is the outcome of applying one plan.
type Result struct {
	PlanID     string
	Applied    []Change
	Generation int64
}

// Drift is one recorded drift observation.
type Drift struct {
	Kind       string
	Name       string
	Generation int64
	At         int64
	Changes    []Change
}

type resourceState struct {
	kind       string
	name       string
	generation int64
	desired    Spec
	observed   Spec
	ignored    []string
	ignoreSet  map[string]struct{}
	history    []Drift
	ack        int64
}

type storedPlan struct {
	plan       Plan
	reportOnly bool
}

// ConfigDriftReconciler compares desired and observed configuration.
type ConfigDriftReconciler struct {
	mu          sync.RWMutex
	mode        Mode
	resources   map[string]*resourceState
	plans       map[string]*storedPlan
	nextPlanSeq uint64
}

// NewConfigDriftReconciler returns an empty reconciler in report mode.
func NewConfigDriftReconciler() *ConfigDriftReconciler {
	return &ConfigDriftReconciler{
		mode:      ModeReport,
		resources: make(map[string]*resourceState),
		plans:     make(map[string]*storedPlan),
	}
}

// SetDesired registers or updates the desired spec of one resource.
func (r *ConfigDriftReconciler) SetDesired(kind, name string, spec Spec) error {
	key, kind, name, err := makeResourceKey(kind, name)
	if err != nil {
		return err
	}
	normalized, err := normalizeSpec(spec)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	rs, ok := r.resources[key]
	if !ok {
		if len(r.resources) >= MaxResources {
			return ErrLimitExceeded
		}
		rs = &resourceState{
			kind:      kind,
			name:      name,
			ignoreSet: make(map[string]struct{}),
		}
		r.resources[key] = rs
	}
	rs.desired = normalized
	rs.generation++
	return nil
}

// Report records the observed spec of one resource.
func (r *ConfigDriftReconciler) Report(kind, name string, observed Spec, at int64) error {
	key, _, _, err := makeResourceKey(kind, name)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	rs, ok := r.resources[key]
	if !ok {
		return ErrUnknownResource
	}
	normalized, err := normalizeSpec(observed)
	if err != nil {
		return err
	}
	rs.observed = normalized
	changes := diffResource(rs)
	if len(changes) > 0 {
		appendHistory(rs, at, changes)
	}
	return nil
}

// Diff returns the drift of one resource sorted by path.
func (r *ConfigDriftReconciler) Diff(kind, name string) ([]Change, error) {
	key, _, _, err := makeResourceKey(kind, name)
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	rs, ok := r.resources[key]
	if !ok {
		return nil, ErrUnknownResource
	}
	return cloneChanges(diffResource(rs)), nil
}

// Plan builds the writeback plan of one resource.
func (r *ConfigDriftReconciler) Plan(kind, name string) (Plan, error) {
	key, kind, name, err := makeResourceKey(kind, name)
	if err != nil {
		return Plan{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	rs, ok := r.resources[key]
	if !ok {
		return Plan{}, ErrUnknownResource
	}
	changes := diffResource(rs)
	p := Plan{
		Kind:       kind,
		Name:       name,
		Generation: rs.generation,
		Changes:    cloneChanges(changes),
	}
	if len(changes) == 0 {
		return p, nil
	}

	p.ID = r.nextPlanIDLocked()
	r.plans[p.ID] = &storedPlan{
		plan:       clonePlan(p),
		reportOnly: r.mode != ModeAuto,
	}
	return clonePlan(p), nil
}

// Apply executes one previously built plan.
func (r *ConfigDriftReconciler) Apply(planID string) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	stored, ok := r.plans[planID]
	if !ok {
		return Result{}, ErrUnknownPlan
	}
	if stored.reportOnly || r.mode != ModeAuto {
		return Result{}, ErrReportMode
	}

	p := stored.plan
	key, _, _, err := makeResourceKey(p.Kind, p.Name)
	if err != nil {
		return Result{}, ErrUnknownPlan
	}
	rs, ok := r.resources[key]
	if !ok {
		return Result{}, ErrUnknownResource
	}
	if p.Generation != rs.generation {
		return Result{}, ErrStalePlan
	}

	applied := cloneChanges(p.Changes)
	if len(applied) > 0 && rs.observed.Fields == nil {
		rs.observed.Fields = make(map[string]string, len(applied))
	}
	for _, change := range applied {
		rs.observed.Fields[change.Path] = change.Desired
	}
	delete(r.plans, planID)

	return Result{
		PlanID:     planID,
		Applied:    applied,
		Generation: p.Generation,
	}, nil
}

// Ignore adds one ignored path to a resource.
func (r *ConfigDriftReconciler) Ignore(kind, name, path string) error {
	key, _, _, err := makeResourceKey(kind, name)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	rs, ok := r.resources[key]
	if !ok {
		return ErrUnknownResource
	}
	path = normalizeKey(path)
	if path == "" {
		return ErrInvalidIgnore
	}
	if _, exists := rs.ignoreSet[path]; exists {
		return nil
	}
	if len(rs.ignored) >= MaxIgnorePaths {
		return ErrLimitExceeded
	}
	rs.ignored = append(rs.ignored, path)
	rs.ignoreSet[path] = struct{}{}
	return nil
}

// SetMode switches between observation only and controlled writeback.
func (r *ConfigDriftReconciler) SetMode(mode Mode) error {
	if mode != ModeReport && mode != ModeAuto {
		return ErrInvalidMode
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()
	r.mode = mode
	return nil
}

// History returns the recorded drift observations of one resource.
func (r *ConfigDriftReconciler) History(kind, name string) ([]Drift, error) {
	key, _, _, err := makeResourceKey(kind, name)
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	rs, ok := r.resources[key]
	if !ok {
		return nil, ErrUnknownResource
	}
	return cloneDrifts(rs.history), nil
}

// Ack records a member acknowledgement for one desired generation.
func (r *ConfigDriftReconciler) Ack(kind, name string, gen int64) error {
	key, _, _, err := makeResourceKey(kind, name)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()

	rs, ok := r.resources[key]
	if !ok {
		return ErrUnknownResource
	}
	if gen <= 0 || gen > rs.generation {
		return ErrInvalidGeneration
	}
	if gen > rs.ack {
		rs.ack = gen
	}
	return nil
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version     int                `json:"version"`
	Mode        Mode               `json:"mode"`
	NextPlanSeq uint64             `json:"next_plan_seq"`
	Resources   []snapshotResource `json:"resources"`
	Plans       []Plan             `json:"plans"`
}

type snapshotResource struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Generation int64    `json:"generation"`
	Ack        int64    `json:"ack"`
	Desired    Spec     `json:"desired"`
	Observed   Spec     `json:"observed"`
	Ignored    []string `json:"ignored"`
	History    []Drift  `json:"history"`
}

// Snapshot serialises the whole reconciler state.
func (r *ConfigDriftReconciler) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Mode:        r.mode,
		NextPlanSeq: r.nextPlanSeq,
		Resources:   make([]snapshotResource, 0, len(r.resources)),
		Plans:       make([]Plan, 0, len(r.plans)),
	}
	if payload.Mode == "" {
		payload.Mode = ModeReport
	}

	keys := make([]string, 0, len(r.resources))
	for key := range r.resources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		rs := r.resources[key]
		ignored := append([]string(nil), rs.ignored...)
		sort.Strings(ignored)
		payload.Resources = append(payload.Resources, snapshotResource{
			Kind:       rs.kind,
			Name:       rs.name,
			Generation: rs.generation,
			Ack:        rs.ack,
			Desired:    cloneSpec(rs.desired),
			Observed:   cloneSpec(rs.observed),
			Ignored:    ignored,
			History:    cloneDrifts(rs.history),
		})
	}

	planIDs := make([]string, 0, len(r.plans))
	for id, stored := range r.plans {
		if !stored.reportOnly {
			planIDs = append(planIDs, id)
		}
	}
	sort.Strings(planIDs)
	for _, id := range planIDs {
		payload.Plans = append(payload.Plans, clonePlan(r.plans[id].plan))
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole reconciler state from a snapshot payload.
func (r *ConfigDriftReconciler) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || (payload.Mode != ModeReport && payload.Mode != ModeAuto) {
		return ErrBadSnapshot
	}
	if len(payload.Resources) > MaxResources {
		return ErrBadSnapshot
	}

	resources := make(map[string]*resourceState, len(payload.Resources))
	for _, saved := range payload.Resources {
		key, kind, name, err := makeResourceKey(saved.Kind, saved.Name)
		if err != nil || saved.Generation <= 0 || saved.Ack < 0 || saved.Ack > saved.Generation {
			return ErrBadSnapshot
		}
		if _, exists := resources[key]; exists {
			return ErrBadSnapshot
		}

		desired, err := normalizeSpec(saved.Desired)
		if err != nil {
			return ErrBadSnapshot
		}
		observed, err := normalizeSpecWithLimit(saved.Observed, -1)
		if err != nil {
			return ErrBadSnapshot
		}
		if len(saved.Ignored) > MaxIgnorePaths {
			return ErrBadSnapshot
		}
		ignored := make([]string, 0, len(saved.Ignored))
		ignoreSet := make(map[string]struct{}, len(saved.Ignored))
		for _, rawPath := range saved.Ignored {
			path := normalizeKey(rawPath)
			if path == "" {
				return ErrBadSnapshot
			}
			if _, exists := ignoreSet[path]; exists {
				continue
			}
			ignoreSet[path] = struct{}{}
			ignored = append(ignored, path)
		}

		if len(saved.History) > MaxHistory {
			return ErrBadSnapshot
		}
		history := make([]Drift, 0, len(saved.History))
		for _, drift := range saved.History {
			if drift.Generation <= 0 || drift.Generation > saved.Generation {
				return ErrBadSnapshot
			}
			if drift.Kind != "" && drift.Kind != kind {
				return ErrBadSnapshot
			}
			if drift.Name != "" && drift.Name != name {
				return ErrBadSnapshot
			}
			drift.Kind = kind
			drift.Name = name
			drift.Changes = cloneChanges(drift.Changes)
			history = append(history, drift)
		}

		resources[key] = &resourceState{
			kind:       kind,
			name:       name,
			generation: saved.Generation,
			desired:    desired,
			observed:   observed,
			ignored:    ignored,
			ignoreSet:  ignoreSet,
			history:    history,
			ack:        saved.Ack,
		}
	}

	plans := make(map[string]*storedPlan, len(payload.Plans))
	for _, saved := range payload.Plans {
		if saved.ID == "" || len(saved.Changes) == 0 {
			return ErrBadSnapshot
		}
		if _, exists := plans[saved.ID]; exists {
			return ErrBadSnapshot
		}
		key, kind, name, err := makeResourceKey(saved.Kind, saved.Name)
		if err != nil {
			return ErrBadSnapshot
		}
		rs, ok := resources[key]
		if !ok || saved.Generation <= 0 || saved.Generation > rs.generation {
			return ErrBadSnapshot
		}
		saved.Kind = kind
		saved.Name = name
		saved.Changes = cloneChanges(saved.Changes)
		plans[saved.ID] = &storedPlan{plan: saved}
	}

	nextPlanSeq := payload.NextPlanSeq
	if nextPlanSeq == 0 {
		nextPlanSeq = 1
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode = payload.Mode
	r.resources = resources
	r.plans = plans
	r.nextPlanSeq = nextPlanSeq
	return nil
}

func (r *ConfigDriftReconciler) initLocked() {
	if r.resources == nil {
		r.resources = make(map[string]*resourceState)
	}
	if r.plans == nil {
		r.plans = make(map[string]*storedPlan)
	}
	if r.mode == "" {
		r.mode = ModeReport
	}
}

func (r *ConfigDriftReconciler) nextPlanIDLocked() string {
	for {
		r.nextPlanSeq++
		id := fmt.Sprintf("plan-%d", r.nextPlanSeq)
		if _, exists := r.plans[id]; !exists {
			return id
		}
	}
}

func makeResourceKey(kind, name string) (string, string, string, error) {
	kind = strings.TrimSpace(kind)
	name = strings.TrimSpace(name)
	if kind == "" || name == "" {
		return "", "", "", ErrInvalidResource
	}
	return kind + "\x00" + name, kind, name, nil
}

var durationValuePattern = regexp.MustCompile(`(?i)^([+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+))(ms|s|m)$`)

func normalizeSpec(spec Spec) (Spec, error) {
	return normalizeSpecWithLimit(spec, MaxFields)
}

func normalizeSpecWithLimit(spec Spec, limit int) (Spec, error) {
	fields, err := normalizeFields(spec.Fields)
	if err != nil {
		return Spec{}, err
	}
	defaults, err := normalizeFields(spec.Defaults)
	if err != nil {
		return Spec{}, err
	}

	unique := make(map[string]struct{}, len(fields)+len(defaults))
	for path := range fields {
		unique[path] = struct{}{}
	}
	for path := range defaults {
		unique[path] = struct{}{}
	}
	if limit >= 0 && len(unique) > limit {
		return Spec{}, ErrLimitExceeded
	}

	immutable := make([]string, 0, len(spec.Immutable))
	seenImmutable := make(map[string]struct{}, len(spec.Immutable))
	for _, rawPath := range spec.Immutable {
		path := normalizeKey(rawPath)
		if path == "" {
			continue
		}
		if _, exists := seenImmutable[path]; exists {
			continue
		}
		seenImmutable[path] = struct{}{}
		immutable = append(immutable, path)
	}
	sort.Strings(immutable)

	return Spec{Fields: fields, Defaults: defaults, Immutable: immutable}, nil
}

func normalizeFields(fields map[string]string) (map[string]string, error) {
	if fields == nil {
		return nil, nil
	}
	out := make(map[string]string, len(fields))
	for rawKey, rawValue := range fields {
		key := normalizeKey(rawKey)
		if key == "" {
			return nil, ErrInvalidSpec
		}
		if _, exists := out[key]; exists {
			return nil, ErrInvalidSpec
		}
		out[key] = normalizeValue(rawValue)
	}
	return out, nil
}

func normalizeKey(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

func normalizeValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "true") {
		return "true"
	}
	if strings.EqualFold(value, "false") {
		return "false"
	}

	match := durationValuePattern.FindStringSubmatch(value)
	if match == nil {
		return value
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return value
	}
	var multiplier float64
	switch strings.ToLower(match[2]) {
	case "ms":
		multiplier = 1
	case "s":
		multiplier = 1000
	case "m":
		multiplier = 60 * 1000
	default:
		return value
	}
	return strconv.FormatFloat(number*multiplier, 'f', -1, 64) + "ms"
}

func diffResource(rs *resourceState) []Change {
	desired := effectiveValues(rs.desired, nil)
	observed := effectiveValues(rs.observed, rs.desired.Defaults)

	immutable := make(map[string]struct{}, len(rs.desired.Immutable))
	for _, path := range rs.desired.Immutable {
		immutable[path] = struct{}{}
	}

	paths := make([]string, 0, len(desired))
	for path := range desired {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	changes := make([]Change, 0)
	for _, path := range paths {
		if isIgnored(path, rs.ignoreSet) {
			continue
		}
		desiredValue := desired[path]
		observedValue := observed[path]
		if desiredValue == observedValue {
			continue
		}
		changes = append(changes, Change{
			Path:     path,
			Desired:  desiredValue,
			Observed: observedValue,
			Class:    classifyPath(path, immutable),
		})
	}
	return changes
}

func effectiveValues(spec Spec, fallback map[string]string) map[string]string {
	out := make(map[string]string, len(fallback)+len(spec.Defaults)+len(spec.Fields))
	for path, value := range fallback {
		out[path] = value
	}
	for path, value := range spec.Defaults {
		out[path] = value
	}
	for path, value := range spec.Fields {
		out[path] = value
	}
	return out
}

func isIgnored(path string, ignored map[string]struct{}) bool {
	for prefix := range ignored {
		if path == prefix || strings.HasPrefix(path, prefix+".") || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func classifyPath(path string, immutable map[string]struct{}) string {
	if strings.Contains(path, "password") || strings.Contains(path, "secret") || strings.Contains(path, "token") {
		return ClassSensitive
	}
	if _, ok := immutable[path]; ok {
		return ClassImmutable
	}
	return ClassMutable
}

func appendHistory(rs *resourceState, at int64, changes []Change) {
	rs.history = append(rs.history, Drift{
		Kind:       rs.kind,
		Name:       rs.name,
		Generation: rs.generation,
		At:         at,
		Changes:    cloneChanges(changes),
	})
	if len(rs.history) > MaxHistory {
		rs.history = append([]Drift(nil), rs.history[len(rs.history)-MaxHistory:]...)
	}
}

func cloneSpec(spec Spec) Spec {
	return Spec{
		Fields:    cloneStringMap(spec.Fields),
		Defaults:  cloneStringMap(spec.Defaults),
		Immutable: append([]string(nil), spec.Immutable...),
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneChanges(in []Change) []Change {
	if in == nil {
		return nil
	}
	return append([]Change(nil), in...)
}

func clonePlan(in Plan) Plan {
	in.Changes = cloneChanges(in.Changes)
	return in
}

func cloneDrifts(in []Drift) []Drift {
	if in == nil {
		return nil
	}
	out := make([]Drift, len(in))
	for i, drift := range in {
		out[i] = drift
		out[i].Changes = cloneChanges(drift.Changes)
	}
	return out
}
