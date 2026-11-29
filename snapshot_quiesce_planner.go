package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidConfig   = errors.New("invalid planner config")
	ErrEmptyTargets    = errors.New("no quiesce targets")
	ErrInvalidTarget   = errors.New("invalid quiesce target")
	ErrDuplicateTarget = errors.New("duplicate quiesce target")
	ErrUnknownParent   = errors.New("unknown parent mount")
	ErrCycle           = errors.New("mount dependency cycle")
	ErrTooManyTargets  = errors.New("too many quiesce targets")
	ErrUnknownPlan     = errors.New("unknown plan")
	ErrInvalidState    = errors.New("invalid state transition")
	ErrFreezeFailed    = errors.New("freeze failed")
	ErrFreezeTimeout   = errors.New("freeze timed out")
	ErrThawFailed      = errors.New("thaw failed")
	ErrFlushFailed     = errors.New("flush failed")
	ErrNotFlushed      = errors.New("plan not flushed")
	ErrInvalidTag      = errors.New("invalid capture tag")
	ErrPointExpired    = errors.New("capture point expired")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	PhaseNew      = "new"
	PhaseQuiesced = "quiesced"
	PhaseFlushed  = "flushed"
	PhaseCaptured = "captured"
	PhaseFailed   = "failed"
	PhaseAborted  = "aborted"
)

const (
	targetPending   = "pending"
	targetFrozen    = "frozen"
	targetSkipped   = "skipped"
	targetFailed    = "failed"
	snapshotVersion = 1

	errorFreeze        = "freeze"
	errorFreezeTimeout = "freeze_timeout"
	errorThaw          = "thaw"
	errorFlush         = "flush"
)

// PlannerConfig carries the hard limits of one planner instance.
type PlannerConfig struct {
	MaxTargets int
	PointTTL   time.Duration
}

// Target is one mount to quiesce before a snapshot.
type Target struct {
	Path            string
	Parent          string
	Timeout         time.Duration
	Cost            time.Duration
	InitiallyFrozen bool
	FailFreeze      bool
	FailFreezeOnce  bool
	FailThaw        bool
	FailFlush       bool
}

// Plan is the stable identity of one quiesce round.
type Plan struct {
	ID      string
	Targets []string
}

// Order is the frozen dependency order returned by Plan.
type Order struct {
	Plan  Plan
	Paths []string
}

// Progress reports what one round actually did.
type Progress struct {
	PlanID    string
	Order     []string
	Frozen    []string
	Skipped   []string
	Flushed   []string
	Phase     string
	Duplicate bool
	Elapsed   time.Duration
}

// State is the durable phase of a plan plus the mounts touched by it.
type State struct {
	PlanID string
	Phase  string
	Frozen []string
	Thawed []string
	Reason string
}

// Point is one captured consistency point.
type Point struct {
	ID        string
	Tag       string
	PlanID    string
	Targets   []string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Report is the verdict of Point verification.
type Report struct {
	PointID string
	Valid   bool
	Targets int
	Issues  []string
}

type targetRuntime struct {
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
}

type planRuntime struct {
	Plan            Plan
	Targets         []Target
	TargetStates    map[string]*targetRuntime
	Phase           string
	Frozen          []string
	Skipped         []string
	Thawed          []string
	Flushed         []string
	Reason          string
	Point           *Point
	Seq             uint64
	QuiesceProgress Progress
	FlushProgress   Progress
	LastErrorKind   string
	LastErrorText   string
	lastErr         error
}

// SnapshotQuiescePlanner freezes mounts around a consistency snapshot.
type SnapshotQuiescePlanner struct {
	mu          sync.Mutex
	cfg         PlannerConfig
	now         time.Time
	nextPlanSeq uint64
	plans       map[string]*planRuntime
}

type snapshotPayload struct {
	Version     int            `json:"version"`
	Config      PlannerConfig  `json:"config"`
	Now         time.Time      `json:"now"`
	NextPlanSeq uint64         `json:"next_plan_seq"`
	Plans       []snapshotPlan `json:"plans"`
}

type snapshotPlan struct {
	Seq             uint64                         `json:"seq"`
	Plan            Plan                           `json:"plan"`
	Targets         []Target                       `json:"targets"`
	TargetStates    map[string]snapshotTargetState `json:"target_states"`
	Phase           string                         `json:"phase"`
	Frozen          []string                       `json:"frozen"`
	Skipped         []string                       `json:"skipped"`
	Thawed          []string                       `json:"thawed"`
	Flushed         []string                       `json:"flushed"`
	Reason          string                         `json:"reason,omitempty"`
	Point           *Point                         `json:"point,omitempty"`
	QuiesceProgress Progress                       `json:"quiesce_progress"`
	FlushProgress   Progress                       `json:"flush_progress"`
	LastErrorKind   string                         `json:"last_error_kind,omitempty"`
	LastErrorText   string                         `json:"last_error_text,omitempty"`
}

type snapshotTargetState struct {
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
}

func NewSnapshotQuiescePlanner(cfg PlannerConfig) *SnapshotQuiescePlanner {
	return &SnapshotQuiescePlanner{
		cfg:   cfg,
		now:   time.Now(),
		plans: make(map[string]*planRuntime),
	}
}

func (p *SnapshotQuiescePlanner) SetNow(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = now
}

func (p *SnapshotQuiescePlanner) Plan(targets []Target) (Order, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cfg.MaxTargets <= 0 || p.cfg.PointTTL <= 0 {
		return Order{}, fmt.Errorf("%w: MaxTargets and PointTTL must be positive", ErrInvalidConfig)
	}
	if len(targets) == 0 {
		return Order{}, ErrEmptyTargets
	}
	if len(targets) > p.cfg.MaxTargets {
		return Order{}, fmt.Errorf("%w: got %d, limit %d", ErrTooManyTargets, len(targets), p.cfg.MaxTargets)
	}

	ordered, err := orderTargets(targets)
	if err != nil {
		return Order{}, err
	}

	id := planIDFor(ordered)
	if existing, ok := p.plans[id]; ok {
		return Order{Plan: clonePlan(existing.Plan), Paths: copyStrings(existing.Plan.Targets)}, nil
	}

	p.nextPlanSeq++
	plan := Plan{ID: id, Targets: pathsOf(ordered)}
	rt := &planRuntime{
		Plan:         plan,
		Targets:      cloneTargets(ordered),
		TargetStates: make(map[string]*targetRuntime, len(ordered)),
		Phase:        PhaseNew,
		Seq:          p.nextPlanSeq,
	}
	for _, target := range ordered {
		rt.TargetStates[target.Path] = &targetRuntime{Status: targetPending}
	}
	p.plans[id] = rt

	return Order{Plan: clonePlan(plan), Paths: copyStrings(plan.Targets)}, nil
}

func (p *SnapshotQuiescePlanner) Quiesce(plan Plan) (Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return Progress{}, err
	}

	switch rt.Phase {
	case PhaseNew:
		return p.quiesceLocked(rt)
	case PhaseQuiesced, PhaseFlushed, PhaseCaptured:
		return p.duplicateQuiesceProgressLocked(rt), nil
	case PhaseFailed:
		return p.duplicateQuiesceProgressLocked(rt), p.lastErrorLocked(rt)
	default:
		return Progress{}, fmt.Errorf("%w: cannot quiesce from %s", ErrInvalidState, rt.Phase)
	}
}

func (p *SnapshotQuiescePlanner) Flush(plan Plan) (Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return Progress{}, err
	}

	switch rt.Phase {
	case PhaseQuiesced:
		return p.flushLocked(rt)
	case PhaseFlushed, PhaseCaptured:
		progress := cloneProgress(rt.FlushProgress)
		if progress.PlanID == "" {
			progress = p.progressLocked(rt, rt.Phase, false, 0)
		}
		progress.Phase = rt.Phase
		progress.Duplicate = true
		return progress, nil
	default:
		return Progress{}, fmt.Errorf("%w: cannot flush from %s", ErrInvalidState, rt.Phase)
	}
}

func (p *SnapshotQuiescePlanner) Capture(plan Plan, tag string) (Point, error) {
	if strings.TrimSpace(tag) == "" {
		return Point{}, ErrInvalidTag
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return Point{}, err
	}

	switch rt.Phase {
	case PhaseCaptured:
		if rt.Point != nil && rt.Point.Tag == tag {
			return clonePoint(*rt.Point), nil
		}
		return Point{}, fmt.Errorf("%w: plan already captured", ErrInvalidState)
	case PhaseFlushed:
		point := Point{
			ID:        "point-" + rt.Plan.ID,
			Tag:       tag,
			PlanID:    rt.Plan.ID,
			Targets:   copyStrings(rt.Plan.Targets),
			CreatedAt: p.now,
			ExpiresAt: p.now.Add(p.cfg.PointTTL),
		}
		rt.Point = clonePointPtr(&point)
		rt.Phase = PhaseCaptured
		return clonePoint(point), nil
	default:
		return Point{}, fmt.Errorf("%w: cannot capture from %s", ErrNotFlushed, rt.Phase)
	}
}

func (p *SnapshotQuiescePlanner) Resume(plan Plan) (Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return Progress{}, err
	}

	switch rt.Phase {
	case PhaseNew, PhaseFailed:
		return p.quiesceLocked(rt)
	case PhaseQuiesced, PhaseFlushed, PhaseCaptured:
		return p.duplicateQuiesceProgressLocked(rt), nil
	default:
		return Progress{}, fmt.Errorf("%w: cannot resume from %s", ErrInvalidState, rt.Phase)
	}
}

func (p *SnapshotQuiescePlanner) Status(plan Plan) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return State{}, err
	}
	return p.stateLocked(rt), nil
}

func (p *SnapshotQuiescePlanner) Abort(plan Plan, reason string) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rt, err := p.lookupLocked(plan)
	if err != nil {
		return State{}, err
	}

	switch rt.Phase {
	case PhaseAborted:
		return p.stateLocked(rt), nil
	case PhaseCaptured:
		return State{}, fmt.Errorf("%w: captured plan cannot be aborted", ErrInvalidState)
	}

	if err := p.thawAllLocked(rt); err != nil {
		rt.Phase = PhaseFailed
		rt.Reason = err.Error()
		p.setLastErrorLocked(rt, err)
		return p.stateLocked(rt), err
	}

	rt.Phase = PhaseAborted
	rt.Reason = reason
	rt.lastErr = nil
	rt.LastErrorKind = ""
	rt.LastErrorText = ""
	return p.stateLocked(rt), nil
}

func (p *SnapshotQuiescePlanner) Verify(point Point) (Report, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	report := Report{PointID: point.ID, Targets: len(point.Targets)}
	if point.ID == "" {
		report.Issues = append(report.Issues, "point id is empty")
	}
	if strings.TrimSpace(point.Tag) == "" {
		report.Issues = append(report.Issues, "point tag is empty")
	}
	if point.PlanID == "" {
		report.Issues = append(report.Issues, "point plan id is empty")
	}
	if len(point.Targets) == 0 {
		report.Issues = append(report.Issues, "point has no targets")
	}
	if point.CreatedAt.IsZero() {
		report.Issues = append(report.Issues, "point creation time is missing")
	}
	if point.ExpiresAt.IsZero() {
		report.Issues = append(report.Issues, "point expiration time is missing")
	} else if !point.ExpiresAt.After(point.CreatedAt) {
		report.Issues = append(report.Issues, "point expiration is not after creation")
	}

	expired := !p.now.Before(point.ExpiresAt)
	if expired {
		report.Issues = append(report.Issues, fmt.Sprintf("point expired at %s", point.ExpiresAt.Format(time.RFC3339Nano)))
	}
	report.Valid = len(report.Issues) == 0
	if expired {
		return report, fmt.Errorf("%w: %s", ErrPointExpired, point.ExpiresAt.Format(time.RFC3339Nano))
	}
	return report, nil
}

func (p *SnapshotQuiescePlanner) Recover() (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	runtimes := sortedRuntimes(p.plans)
	var last State
	found := false
	var errs []error
	for _, rt := range runtimes {
		if rt.Phase == PhaseCaptured || rt.Phase == PhaseAborted || rt.Phase == PhaseNew {
			continue
		}
		if rt.Phase == PhaseFailed && len(rt.Frozen) == 0 {
			continue
		}

		if err := p.thawAllLocked(rt); err != nil {
			rt.Phase = PhaseFailed
			rt.Reason = "recover: " + err.Error()
			p.setLastErrorLocked(rt, err)
			last = p.stateLocked(rt)
			found = true
			errs = append(errs, err)
			continue
		}

		rt.Phase = PhaseAborted
		rt.Reason = "recovered uncaptured plan"
		rt.lastErr = nil
		rt.LastErrorKind = ""
		rt.LastErrorText = ""
		rt.QuiesceProgress = p.progressLocked(rt, PhaseAborted, false, 0)
		last = p.stateLocked(rt)
		found = true
	}

	if len(errs) > 0 {
		if !found {
			return State{}, errors.Join(errs...)
		}
		return last, errors.Join(errs...)
	}
	if !found {
		if len(runtimes) == 0 {
			return State{}, nil
		}
		return p.stateLocked(runtimes[len(runtimes)-1]), nil
	}
	return last, nil
}

func (p *SnapshotQuiescePlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Config:      p.cfg,
		Now:         p.now,
		NextPlanSeq: p.nextPlanSeq,
		Plans:       make([]snapshotPlan, 0, len(p.plans)),
	}
	for _, rt := range sortedRuntimes(p.plans) {
		targetStates := make(map[string]snapshotTargetState, len(rt.TargetStates))
		for path, state := range rt.TargetStates {
			if state == nil {
				continue
			}
			targetStates[path] = snapshotTargetState{Status: state.Status, Attempts: state.Attempts}
		}
		payload.Plans = append(payload.Plans, snapshotPlan{
			Seq:             rt.Seq,
			Plan:            clonePlan(rt.Plan),
			Targets:         cloneTargets(rt.Targets),
			TargetStates:    targetStates,
			Phase:           rt.Phase,
			Frozen:          copyStrings(rt.Frozen),
			Skipped:         copyStrings(rt.Skipped),
			Thawed:          copyStrings(rt.Thawed),
			Flushed:         copyStrings(rt.Flushed),
			Reason:          rt.Reason,
			Point:           clonePointPtr(rt.Point),
			QuiesceProgress: cloneProgress(rt.QuiesceProgress),
			FlushProgress:   cloneProgress(rt.FlushProgress),
			LastErrorKind:   rt.LastErrorKind,
			LastErrorText:   rt.LastErrorText,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return data, nil
}

func (p *SnapshotQuiescePlanner) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, payload.Version)
	}
	if len(payload.Plans) > 0 && (payload.Config.MaxTargets <= 0 || payload.Config.PointTTL <= 0) {
		return fmt.Errorf("%w: invalid config in payload", ErrBadSnapshot)
	}

	plans := make(map[string]*planRuntime, len(payload.Plans))
	seen := make(map[string]struct{}, len(payload.Plans))
	var maxSeq uint64
	for _, sp := range payload.Plans {
		rt, err := restorePlan(sp, payload.Config)
		if err != nil {
			return err
		}
		if _, ok := seen[rt.Plan.ID]; ok {
			return fmt.Errorf("%w: duplicate plan %q", ErrBadSnapshot, rt.Plan.ID)
		}
		seen[rt.Plan.ID] = struct{}{}
		if rt.Seq > maxSeq {
			maxSeq = rt.Seq
		}
		plans[rt.Plan.ID] = rt
	}

	nextSeq := payload.NextPlanSeq
	if nextSeq <= maxSeq {
		nextSeq = maxSeq + 1
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = payload.Config
	p.now = payload.Now
	p.nextPlanSeq = nextSeq
	p.plans = plans
	return nil
}

func (p *SnapshotQuiescePlanner) quiesceLocked(rt *planRuntime) (Progress, error) {
	start := p.now
	for _, path := range rt.Plan.Targets {
		state := rt.TargetStates[path]
		if state == nil {
			err := fmt.Errorf("%w: missing target state for %s", ErrInvalidState, path)
			rt.Phase = PhaseFailed
			rt.Reason = err.Error()
			p.setLastErrorLocked(rt, err)
			return p.progressLocked(rt, PhaseFailed, false, elapsedSince(start, p.now)), err
		}
		if state.Status == targetFrozen || state.Status == targetSkipped {
			continue
		}

		target, ok := targetAtPath(rt.Targets, path)
		if !ok {
			err := fmt.Errorf("%w: missing target %s", ErrInvalidState, path)
			rt.Phase = PhaseFailed
			rt.Reason = err.Error()
			p.setLastErrorLocked(rt, err)
			return p.progressLocked(rt, PhaseFailed, false, elapsedSince(start, p.now)), err
		}
		if state.Status == targetPending && target.InitiallyFrozen {
			state.Status = targetSkipped
			appendUnique(&rt.Skipped, path)
			continue
		}

		if err := p.freezeLocked(target, state); err != nil {
			state.Status = targetFailed
			rollbackErr := p.thawAllLocked(rt)
			rt.Phase = PhaseFailed
			rt.Reason = err.Error()
			combined := joinErrors(err, rollbackErr)
			p.setLastErrorLocked(rt, combined)
			progress := p.progressLocked(rt, PhaseFailed, false, elapsedSince(start, p.now))
			rt.QuiesceProgress = cloneProgress(progress)
			return progress, combined
		}

		state.Status = targetFrozen
		appendUnique(&rt.Frozen, path)
	}

	rt.Phase = PhaseQuiesced
	rt.Reason = ""
	rt.Flushed = nil
	rt.lastErr = nil
	rt.LastErrorKind = ""
	rt.LastErrorText = ""
	progress := p.progressLocked(rt, PhaseQuiesced, false, elapsedSince(start, p.now))
	rt.QuiesceProgress = cloneProgress(progress)
	return progress, nil
}

func (p *SnapshotQuiescePlanner) flushLocked(rt *planRuntime) (Progress, error) {
	rt.Flushed = nil
	for _, path := range rt.Plan.Targets {
		target, ok := targetAtPath(rt.Targets, path)
		if !ok {
			err := fmt.Errorf("%w: missing target %s", ErrInvalidState, path)
			rt.Phase = PhaseFailed
			rt.Reason = err.Error()
			p.setLastErrorLocked(rt, err)
			return p.progressLocked(rt, PhaseFailed, false, 0), err
		}
		if target.FailFlush {
			err := fmt.Errorf("%w: %s", ErrFlushFailed, path)
			rollbackErr := p.thawAllLocked(rt)
			rt.Phase = PhaseFailed
			rt.Reason = err.Error()
			combined := joinErrors(err, rollbackErr)
			p.setLastErrorLocked(rt, combined)
			progress := p.progressLocked(rt, PhaseFailed, false, 0)
			rt.QuiesceProgress = cloneProgress(progress)
			rt.FlushProgress = cloneProgress(progress)
			return progress, combined
		}
		appendUnique(&rt.Flushed, path)
	}

	rt.Phase = PhaseFlushed
	rt.Reason = ""
	rt.lastErr = nil
	rt.LastErrorKind = ""
	rt.LastErrorText = ""
	progress := p.progressLocked(rt, PhaseFlushed, false, 0)
	rt.FlushProgress = cloneProgress(progress)
	rt.QuiesceProgress.Phase = PhaseFlushed
	rt.QuiesceProgress.Flushed = copyStrings(rt.Flushed)
	return progress, nil
}

func (p *SnapshotQuiescePlanner) freezeLocked(target Target, state *targetRuntime) error {
	state.Attempts++
	if target.Cost > target.Timeout {
		p.now = p.now.Add(target.Timeout)
		return fmt.Errorf("%w: %s cost %s exceeds timeout %s", ErrFreezeTimeout, target.Path, target.Cost, target.Timeout)
	}
	if target.FailFreeze || (target.FailFreezeOnce && state.Attempts == 1) {
		p.now = p.now.Add(target.Cost)
		return fmt.Errorf("%w: %s", ErrFreezeFailed, target.Path)
	}
	p.now = p.now.Add(target.Cost)
	return nil
}

func (p *SnapshotQuiescePlanner) thawAllLocked(rt *planRuntime) error {
	if len(rt.Frozen) == 0 {
		return nil
	}

	toThaw := copyStrings(rt.Frozen)
	var firstErr error
	for i := len(toThaw) - 1; i >= 0; i-- {
		path := toThaw[i]
		target, ok := targetAtPath(rt.Targets, path)
		if !ok {
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: missing target %s", ErrThawFailed, path)
			}
			continue
		}
		if target.FailThaw {
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: %s", ErrThawFailed, path)
			}
			continue
		}
		if state := rt.TargetStates[path]; state != nil {
			state.Status = targetPending
		}
		appendUnique(&rt.Thawed, path)
	}

	remaining := make([]string, 0, len(rt.Frozen))
	for _, path := range rt.Frozen {
		state := rt.TargetStates[path]
		if state != nil && state.Status == targetFrozen {
			remaining = append(remaining, path)
		}
	}
	rt.Frozen = remaining
	return firstErr
}

func (p *SnapshotQuiescePlanner) lookupLocked(plan Plan) (*planRuntime, error) {
	if plan.ID == "" {
		return nil, ErrUnknownPlan
	}
	rt, ok := p.plans[plan.ID]
	if !ok || rt == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknownPlan, plan.ID)
	}
	return rt, nil
}

func (p *SnapshotQuiescePlanner) duplicateQuiesceProgressLocked(rt *planRuntime) Progress {
	progress := cloneProgress(rt.QuiesceProgress)
	if progress.PlanID == "" {
		progress = p.progressLocked(rt, rt.Phase, false, 0)
	}
	progress.Phase = rt.Phase
	progress.Frozen = copyStrings(rt.Frozen)
	progress.Skipped = copyStrings(rt.Skipped)
	progress.Flushed = copyStrings(rt.Flushed)
	progress.Duplicate = true
	return progress
}

func (p *SnapshotQuiescePlanner) progressLocked(rt *planRuntime, phase string, duplicate bool, elapsed time.Duration) Progress {
	return Progress{
		PlanID:    rt.Plan.ID,
		Order:     copyStrings(rt.Plan.Targets),
		Frozen:    copyStrings(rt.Frozen),
		Skipped:   copyStrings(rt.Skipped),
		Flushed:   copyStrings(rt.Flushed),
		Phase:     phase,
		Duplicate: duplicate,
		Elapsed:   elapsed,
	}
}

func (p *SnapshotQuiescePlanner) stateLocked(rt *planRuntime) State {
	return State{
		PlanID: rt.Plan.ID,
		Phase:  rt.Phase,
		Frozen: copyStrings(rt.Frozen),
		Thawed: copyStrings(rt.Thawed),
		Reason: rt.Reason,
	}
}

func (p *SnapshotQuiescePlanner) setLastErrorLocked(rt *planRuntime, err error) {
	rt.lastErr = err
	if err == nil {
		rt.LastErrorKind = ""
		rt.LastErrorText = ""
		return
	}
	rt.LastErrorKind = classifyError(err)
	rt.LastErrorText = err.Error()
}

func (p *SnapshotQuiescePlanner) lastErrorLocked(rt *planRuntime) error {
	if rt.lastErr != nil {
		return rt.lastErr
	}
	return errorFromSnapshot(rt.LastErrorKind, rt.LastErrorText)
}

func orderTargets(targets []Target) ([]Target, error) {
	if len(targets) == 0 {
		return nil, ErrEmptyTargets
	}

	index := make(map[string]int, len(targets))
	for i := range targets {
		target := targets[i]
		if target.Path == "" || target.Timeout <= 0 || target.Cost < 0 {
			return nil, fmt.Errorf("%w: %s", ErrInvalidTarget, target.Path)
		}
		if _, exists := index[target.Path]; exists {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateTarget, target.Path)
		}
		index[target.Path] = i
	}

	children := make(map[string][]string, len(targets))
	indegree := make(map[string]int, len(targets))
	for _, target := range targets {
		indegree[target.Path] = 0
	}
	for _, target := range targets {
		if target.Parent == "" {
			continue
		}
		if _, ok := index[target.Parent]; !ok {
			return nil, fmt.Errorf("%w: %s -> %s", ErrUnknownParent, target.Path, target.Parent)
		}
		children[target.Parent] = append(children[target.Parent], target.Path)
		indegree[target.Path]++
	}

	ready := make([]string, 0, len(targets))
	for _, target := range targets {
		if indegree[target.Path] == 0 {
			ready = append(ready, target.Path)
		}
	}

	paths := make([]string, 0, len(targets))
	for len(ready) > 0 {
		path := ready[0]
		ready = ready[1:]
		paths = append(paths, path)
		for _, child := range children[path] {
			indegree[child]--
			if indegree[child] == 0 {
				ready = insertByOriginalIndex(ready, child, index)
			}
		}
	}
	if len(paths) != len(targets) {
		return nil, ErrCycle
	}

	ordered := make([]Target, len(paths))
	for i, path := range paths {
		ordered[i] = targets[index[path]]
	}
	return ordered, nil
}

func insertByOriginalIndex(ready []string, path string, index map[string]int) []string {
	position := sort.Search(len(ready), func(i int) bool {
		return index[ready[i]] >= index[path]
	})
	ready = append(ready, "")
	copy(ready[position+1:], ready[position:])
	ready[position] = path
	return ready
}

func planIDFor(targets []Target) string {
	canonical := cloneTargets(targets)
	sort.Slice(canonical, func(i, j int) bool {
		return canonical[i].Path < canonical[j].Path
	})
	data, _ := json.Marshal(canonical)
	sum := sha256.Sum256(data)
	return "plan-" + hex.EncodeToString(sum[:16])
}

func restorePlan(sp snapshotPlan, cfg PlannerConfig) (*planRuntime, error) {
	if sp.Plan.ID == "" {
		return nil, fmt.Errorf("%w: plan id is empty", ErrBadSnapshot)
	}
	if cfg.MaxTargets <= 0 || cfg.PointTTL <= 0 {
		return nil, fmt.Errorf("%w: invalid config", ErrBadSnapshot)
	}
	if len(sp.Targets) == 0 || len(sp.Targets) > cfg.MaxTargets {
		return nil, fmt.Errorf("%w: plan %s has invalid target count", ErrBadSnapshot, sp.Plan.ID)
	}
	ordered, err := orderTargets(sp.Targets)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	orderedPaths := pathsOf(ordered)
	if !sameStrings(orderedPaths, sp.Plan.Targets) {
		return nil, fmt.Errorf("%w: plan %s target order mismatch", ErrBadSnapshot, sp.Plan.ID)
	}
	if !validPhase(sp.Phase) {
		return nil, fmt.Errorf("%w: plan %s has invalid phase %q", ErrBadSnapshot, sp.Plan.ID, sp.Phase)
	}
	if len(sp.TargetStates) != len(orderedPaths) {
		return nil, fmt.Errorf("%w: plan %s target state count mismatch", ErrBadSnapshot, sp.Plan.ID)
	}

	pathSet := make(map[string]struct{}, len(orderedPaths))
	for _, path := range orderedPaths {
		pathSet[path] = struct{}{}
	}
	if err := validateStringSet(sp.Frozen, pathSet, "frozen", sp.Plan.ID); err != nil {
		return nil, err
	}
	if err := validateStringSet(sp.Skipped, pathSet, "skipped", sp.Plan.ID); err != nil {
		return nil, err
	}
	if err := validateStringSet(sp.Thawed, pathSet, "thawed", sp.Plan.ID); err != nil {
		return nil, err
	}
	if err := validateStringSet(sp.Flushed, pathSet, "flushed", sp.Plan.ID); err != nil {
		return nil, err
	}

	frozenSet := stringSet(sp.Frozen)
	skippedSet := stringSet(sp.Skipped)
	states := make(map[string]*targetRuntime, len(orderedPaths))
	for _, path := range orderedPaths {
		state, ok := sp.TargetStates[path]
		if !ok {
			return nil, fmt.Errorf("%w: plan %s missing state for %s", ErrBadSnapshot, sp.Plan.ID, path)
		}
		if !validTargetStatus(state.Status) {
			return nil, fmt.Errorf("%w: plan %s has invalid state %q", ErrBadSnapshot, sp.Plan.ID, state.Status)
		}
		_, isFrozen := frozenSet[path]
		_, isSkipped := skippedSet[path]
		if isFrozen != (state.Status == targetFrozen) || isSkipped != (state.Status == targetSkipped) {
			return nil, fmt.Errorf("%w: plan %s inconsistent state for %s", ErrBadSnapshot, sp.Plan.ID, path)
		}
		states[path] = &targetRuntime{Status: state.Status, Attempts: state.Attempts}
	}

	if sp.Phase == PhaseCaptured {
		if sp.Point == nil {
			return nil, fmt.Errorf("%w: captured plan %s has no point", ErrBadSnapshot, sp.Plan.ID)
		}
		if sp.Point.PlanID != sp.Plan.ID || !sameStrings(sp.Point.Targets, orderedPaths) || strings.TrimSpace(sp.Point.Tag) == "" {
			return nil, fmt.Errorf("%w: plan %s has invalid point", ErrBadSnapshot, sp.Plan.ID)
		}
	} else if sp.Point != nil {
		return nil, fmt.Errorf("%w: plan %s has a point in phase %s", ErrBadSnapshot, sp.Plan.ID, sp.Phase)
	}

	return &planRuntime{
		Plan:            clonePlan(sp.Plan),
		Targets:         cloneTargets(ordered),
		TargetStates:    states,
		Phase:           sp.Phase,
		Frozen:          copyStrings(sp.Frozen),
		Skipped:         copyStrings(sp.Skipped),
		Thawed:          copyStrings(sp.Thawed),
		Flushed:         copyStrings(sp.Flushed),
		Reason:          sp.Reason,
		Point:           clonePointPtr(sp.Point),
		Seq:             sp.Seq,
		QuiesceProgress: cloneProgress(sp.QuiesceProgress),
		FlushProgress:   cloneProgress(sp.FlushProgress),
		LastErrorKind:   sp.LastErrorKind,
		LastErrorText:   sp.LastErrorText,
		lastErr:         errorFromSnapshot(sp.LastErrorKind, sp.LastErrorText),
	}, nil
}

func validPhase(phase string) bool {
	switch phase {
	case PhaseNew, PhaseQuiesced, PhaseFlushed, PhaseCaptured, PhaseFailed, PhaseAborted:
		return true
	default:
		return false
	}
}

func validTargetStatus(status string) bool {
	switch status {
	case targetPending, targetFrozen, targetSkipped, targetFailed:
		return true
	default:
		return false
	}
}

func validateStringSet(values []string, allowed map[string]struct{}, name, planID string) error {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, ok := allowed[value]; !ok {
			return fmt.Errorf("%w: plan %s %s contains unknown target %s", ErrBadSnapshot, planID, name, value)
		}
		if _, ok := seen[value]; ok {
			return fmt.Errorf("%w: plan %s %s contains duplicate %s", ErrBadSnapshot, planID, name, value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func errorFromSnapshot(kind, text string) error {
	var base error
	switch kind {
	case errorFreeze:
		base = ErrFreezeFailed
	case errorFreezeTimeout:
		base = ErrFreezeTimeout
	case errorThaw:
		base = ErrThawFailed
	case errorFlush:
		base = ErrFlushFailed
	}
	if text == "" {
		return base
	}
	if base == nil {
		return errors.New(text)
	}
	return fmt.Errorf("%w: %s", base, text)
}

func classifyError(err error) string {
	switch {
	case errors.Is(err, ErrFreezeTimeout):
		return errorFreezeTimeout
	case errors.Is(err, ErrFreezeFailed):
		return errorFreeze
	case errors.Is(err, ErrFlushFailed):
		return errorFlush
	case errors.Is(err, ErrThawFailed):
		return errorThaw
	default:
		return ""
	}
}

func joinErrors(primary, secondary error) error {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	return errors.Join(primary, secondary)
}

func elapsedSince(start, end time.Time) time.Duration {
	elapsed := end.Sub(start)
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

func targetAtPath(targets []Target, path string) (Target, bool) {
	for _, target := range targets {
		if target.Path == path {
			return target, true
		}
	}
	return Target{}, false
}

func pathsOf(targets []Target) []string {
	paths := make([]string, len(targets))
	for i, target := range targets {
		paths[i] = target.Path
	}
	return paths
}

func sortedRuntimes(plans map[string]*planRuntime) []*planRuntime {
	runtimes := make([]*planRuntime, 0, len(plans))
	for _, rt := range plans {
		if rt != nil {
			runtimes = append(runtimes, rt)
		}
	}
	sort.Slice(runtimes, func(i, j int) bool {
		if runtimes[i].Seq == runtimes[j].Seq {
			return runtimes[i].Plan.ID < runtimes[j].Plan.ID
		}
		return runtimes[i].Seq < runtimes[j].Seq
	})
	return runtimes
}

func appendUnique(values *[]string, value string) {
	for _, existing := range *values {
		if existing == value {
			return
		}
	}
	*values = append(*values, value)
}

func stringSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

func copyStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneTargets(targets []Target) []Target {
	if targets == nil {
		return nil
	}
	return append([]Target(nil), targets...)
}

func clonePlan(plan Plan) Plan {
	return Plan{ID: plan.ID, Targets: copyStrings(plan.Targets)}
}

func cloneProgress(progress Progress) Progress {
	progress.Order = copyStrings(progress.Order)
	progress.Frozen = copyStrings(progress.Frozen)
	progress.Skipped = copyStrings(progress.Skipped)
	progress.Flushed = copyStrings(progress.Flushed)
	return progress
}

func clonePoint(point Point) Point {
	point.Targets = copyStrings(point.Targets)
	return point
}

func clonePointPtr(point *Point) *Point {
	if point == nil {
		return nil
	}
	cloned := clonePoint(*point)
	return &cloned
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
