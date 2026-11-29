package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidExperiment   = errors.New("invalid experiment")
	ErrDuplicateExperiment = errors.New("duplicate experiment")
	ErrExperimentLimit     = errors.New("experiment limit reached")
	ErrUnknownExperiment   = errors.New("unknown experiment")
	ErrInvalidRadius       = errors.New("invalid blast radius")
	ErrInvalidTargets      = errors.New("invalid target list")
	ErrNoProbes            = errors.New("experiment has no probes")
	ErrTooManyProbes       = errors.New("too many probes")
	ErrDuplicateProbe      = errors.New("duplicate probe")
	ErrInvalidTime         = errors.New("invalid timestamp")
	ErrRunActive           = errors.New("experiment already has an active run")
	ErrUnknownRun          = errors.New("unknown run")
	ErrInvalidRunState     = errors.New("invalid run state")
	ErrBlastRadius         = errors.New("target list exceeds the blast radius")
	ErrFrozen              = errors.New("change freeze window is active")
	ErrInvalidWindow       = errors.New("invalid freeze window")
	ErrUnknownProbe        = errors.New("unknown probe")
	ErrReasonRequired      = errors.New("reason is required")
	ErrSteadyNotReached    = errors.New("steady state probes have not passed yet")
	ErrRunFinished         = errors.New("run already finished")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Run states.
const (
	RunArmed    = "armed"
	RunRunning  = "running"
	RunAborted  = "aborted"
	RunFinished = "finished"
)

// Outcome states reported by Finish.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeAborted   = "aborted"
)

const (
	defaultMaxExperiments  = 64
	maxProbesPerExperiment = 32
	snapshotVersion        = 1
	probeFailureReason     = "probe failure"
)

// Experiment declares one chaos experiment.
type Experiment struct {
	ID            string
	Targets       []string
	ImpactPercent int
	ImpactMax     int
	Probes        []string
	SteadyHits    int
	FailStreak    int
}

// Run is one armed or running instance of an experiment.
type Run struct {
	ID           string
	ExperimentID string
	State        string
	ArmedAt      time.Time
}

// ProbeResult is one steady state or live probe observation.
type ProbeResult struct {
	Probe string
	OK    bool
	At    time.Time
}

// Radius describes the computed blast radius of an experiment.
type Radius struct {
	Percent   int
	Max       int
	Effective int
}

// Window is the change freeze interval during which starts are refused.
type Window struct {
	FreezeFrom  time.Time
	FreezeUntil time.Time
}

// Outcome is the final report of one run.
type Outcome struct {
	RunID    string
	State    string
	Reason   string
	Observed int
	Failed   int
}

// Stats reports guard counters.
type Stats struct {
	Experiments int
	Runs        int
	Armed       int
	Running     int
	Aborted     int
	Finished    int
	Rejected    int
	Probes      int
}

type experimentState struct {
	experiment Experiment
	probes     map[string]struct{}
}

type runState struct {
	run      Run
	steady   map[string]int
	failures map[string]int
	observed int
	failed   int
	reason   string
	outcome  *Outcome
}

// ChaosExperimentGuard drives the chaos experiment lifecycle.
type ChaosExperimentGuard struct {
	mu             sync.Mutex
	now            time.Time
	maxExperiments int
	runSeq         int
	experiments    map[string]*experimentState
	runs           map[string]*runState
	window         Window
	windowSet      bool
	stats          Stats
}

// NewChaosExperimentGuard creates an empty guard; non-positive maxExperiments selects the default.
func NewChaosExperimentGuard(maxExperiments int) *ChaosExperimentGuard {
	if maxExperiments <= 0 {
		maxExperiments = defaultMaxExperiments
	}
	return &ChaosExperimentGuard{
		maxExperiments: maxExperiments,
		experiments:    make(map[string]*experimentState),
		runs:           make(map[string]*runState),
	}
}

// SetNow sets the clock used for freeze window checks.
func (g *ChaosExperimentGuard) SetNow(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = now
}

// Register validates and stores an experiment definition.
func (g *ChaosExperimentGuard) Register(exp Experiment) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	exp.ID = strings.TrimSpace(exp.ID)
	if exp.ID == "" {
		return ErrInvalidExperiment
	}
	if len(exp.Probes) == 0 {
		return ErrNoProbes
	}
	if len(exp.Probes) > maxProbesPerExperiment {
		return ErrTooManyProbes
	}
	probeSet := make(map[string]struct{}, len(exp.Probes))
	for _, name := range exp.Probes {
		name = strings.TrimSpace(name)
		if _, dup := probeSet[name]; dup {
			return ErrDuplicateProbe
		}
		probeSet[name] = struct{}{}
	}
	if len(exp.Targets) == 0 {
		return ErrInvalidTargets
	}
	if exp.ImpactPercent < 1 || exp.ImpactPercent > 100 || exp.ImpactMax <= 0 {
		return ErrInvalidRadius
	}
	if _, exists := g.experiments[exp.ID]; exists {
		return ErrDuplicateExperiment
	}
	if len(g.experiments) >= g.maxExperiments {
		return ErrExperimentLimit
	}

	g.experiments[exp.ID] = &experimentState{experiment: exp, probes: probeSet}
	g.stats.Experiments++
	return nil
}

// effectiveRadius computes min(percent-affected targets, absolute cap).
func effectiveRadius(exp Experiment) int {
	affected := (len(exp.Targets)*exp.ImpactPercent + 99) / 100
	if affected < 1 {
		affected = 1
	}
	if exp.ImpactMax < affected {
		return exp.ImpactMax
	}
	return affected
}

func steadyThreshold(exp Experiment) int {
	if exp.SteadyHits <= 0 {
		return 1
	}
	return exp.SteadyHits
}

// Arm opens an armed run for an experiment.
func (g *ChaosExperimentGuard) Arm(id string, at time.Time) (Run, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	exp, ok := g.experiments[id]
	if !ok {
		return Run{}, ErrUnknownExperiment
	}
	if at.IsZero() {
		return Run{}, ErrInvalidTime
	}
	if len(exp.experiment.Targets) > effectiveRadius(exp.experiment) {
		g.stats.Rejected++
		return Run{}, ErrBlastRadius
	}
	for _, r := range g.runs {
		if r.run.ExperimentID == id && (r.run.State == RunArmed || r.run.State == RunRunning) {
			return Run{}, ErrRunActive
		}
	}

	g.runSeq++
	run := Run{
		ID:           fmt.Sprintf("run-%d", g.runSeq),
		ExperimentID: id,
		State:        RunArmed,
		ArmedAt:      at,
	}
	g.runs[run.ID] = &runState{
		run:      run,
		steady:   make(map[string]int),
		failures: make(map[string]int),
	}
	g.stats.Runs++
	g.stats.Armed++
	return run, nil
}

// Start moves an armed run into running once the steady gate is satisfied.
func (g *ChaosExperimentGuard) Start(runID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.runs[runID]
	if !ok {
		return ErrUnknownRun
	}
	if r.run.State != RunArmed {
		return ErrInvalidRunState
	}
	if g.windowSet && !g.now.Before(g.window.FreezeFrom) && g.now.Before(g.window.FreezeUntil) {
		return ErrFrozen
	}
	exp := g.experiments[r.run.ExperimentID]
	threshold := steadyThreshold(exp.experiment)
	for _, name := range exp.experiment.Probes {
		if r.steady[strings.TrimSpace(name)] < threshold {
			return ErrSteadyNotReached
		}
	}

	r.run.State = RunRunning
	g.stats.Armed--
	g.stats.Running++
	return nil
}

// Observe feeds one probe result into a run.
func (g *ChaosExperimentGuard) Observe(runID string, probe ProbeResult) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.runs[runID]
	if !ok {
		return ErrUnknownRun
	}
	if r.run.State == RunAborted || r.run.State == RunFinished {
		return nil
	}
	name := strings.TrimSpace(probe.Probe)
	exp := g.experiments[r.run.ExperimentID]
	if name == "" {
		return ErrUnknownProbe
	}
	if _, declared := exp.probes[name]; !declared {
		return ErrUnknownProbe
	}
	if probe.At.IsZero() {
		return ErrInvalidTime
	}

	g.stats.Probes++
	if r.run.State == RunArmed {
		if probe.OK {
			r.steady[name]++
		} else {
			r.steady[name] = 0
		}
		return nil
	}

	r.observed++
	if probe.OK {
		r.failures[name] = 0
		return nil
	}
	r.failed++
	r.failures[name]++
	if streak := exp.experiment.FailStreak; streak > 0 && r.failures[name] >= streak {
		g.abortLocked(r, probeFailureReason)
	}
	return nil
}

// abortLocked transitions a live run into the aborted state; caller holds the lock.
func (g *ChaosExperimentGuard) abortLocked(r *runState, reason string) {
	if r.run.State == RunArmed {
		g.stats.Armed--
	} else if r.run.State == RunRunning {
		g.stats.Running--
	}
	r.run.State = RunAborted
	r.reason = reason
	r.outcome = &Outcome{
		RunID:    r.run.ID,
		State:    OutcomeAborted,
		Reason:   reason,
		Observed: r.observed,
		Failed:   r.failed,
	}
	g.stats.Aborted++
}

// Abort stops a run with the given reason.
func (g *ChaosExperimentGuard) Abort(runID, reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.runs[runID]
	if !ok {
		return ErrUnknownRun
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrReasonRequired
	}
	if r.run.State == RunAborted || r.run.State == RunFinished {
		return nil
	}
	g.abortLocked(r, reason)
	return nil
}

// Finish closes a running run and returns its outcome.
func (g *ChaosExperimentGuard) Finish(runID string) (Outcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.runs[runID]
	if !ok {
		return Outcome{}, ErrUnknownRun
	}
	if r.run.State == RunArmed {
		return Outcome{}, ErrInvalidRunState
	}
	if r.outcome != nil {
		return *r.outcome, nil
	}

	state := OutcomeSucceeded
	if r.failed > 0 {
		state = OutcomeFailed
	}
	outcome := Outcome{
		RunID:    r.run.ID,
		State:    state,
		Observed: r.observed,
		Failed:   r.failed,
	}
	r.run.State = RunFinished
	r.outcome = &outcome
	g.stats.Running--
	g.stats.Finished++
	return outcome, nil
}

// Run returns the current state of one run.
func (g *ChaosExperimentGuard) Run(runID string) (Run, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.runs[runID]
	if !ok {
		return Run{}, ErrUnknownRun
	}
	return r.run, nil
}

// BlastRadius reports the computed blast radius of an experiment.
func (g *ChaosExperimentGuard) BlastRadius(id string) (Radius, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	exp, ok := g.experiments[id]
	if !ok {
		return Radius{}, ErrUnknownExperiment
	}
	return Radius{
		Percent:   exp.experiment.ImpactPercent,
		Max:       exp.experiment.ImpactMax,
		Effective: effectiveRadius(exp.experiment),
	}, nil
}

// SetWindow replaces the change freeze window.
func (g *ChaosExperimentGuard) SetWindow(w Window) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if w.FreezeFrom.IsZero() || w.FreezeUntil.IsZero() || !w.FreezeFrom.Before(w.FreezeUntil) {
		return ErrInvalidWindow
	}
	g.window = w
	g.windowSet = true
	return nil
}

// Stats returns a copy of the guard counters.
func (g *ChaosExperimentGuard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

type snapshotRun struct {
	Run      Run
	Steady   map[string]int
	Failures map[string]int
	Observed int
	Failed   int
	Reason   string
	Outcome  *Outcome
}

type snapshotPayload struct {
	Version        int
	Now            time.Time
	MaxExperiments int
	RunSeq         int
	Experiments    []Experiment
	Runs           []snapshotRun
	Window         *Window
	Stats          Stats
}

// Snapshot serialises the whole guard state.
func (g *ChaosExperimentGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{
		Version:        snapshotVersion,
		Now:            g.now,
		MaxExperiments: g.maxExperiments,
		RunSeq:         g.runSeq,
		Experiments:    make([]Experiment, 0, len(g.experiments)),
		Runs:           make([]snapshotRun, 0, len(g.runs)),
		Stats:          g.stats,
	}
	for _, exp := range g.experiments {
		payload.Experiments = append(payload.Experiments, exp.experiment)
	}
	for _, r := range g.runs {
		payload.Runs = append(payload.Runs, snapshotRun{
			Run:      r.run,
			Steady:   r.steady,
			Failures: r.failures,
			Observed: r.observed,
			Failed:   r.failed,
			Reason:   r.reason,
			Outcome:  r.outcome,
		})
	}
	if g.windowSet {
		w := g.window
		payload.Window = &w
	}
	return json.Marshal(payload)
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *ChaosExperimentGuard) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	experiments := make(map[string]*experimentState, len(payload.Experiments))
	for _, exp := range payload.Experiments {
		probeSet := make(map[string]struct{}, len(exp.Probes))
		for _, name := range exp.Probes {
			probeSet[strings.TrimSpace(name)] = struct{}{}
		}
		experiments[exp.ID] = &experimentState{experiment: exp, probes: probeSet}
	}
	runs := make(map[string]*runState, len(payload.Runs))
	for _, sr := range payload.Runs {
		steady := sr.Steady
		if steady == nil {
			steady = make(map[string]int)
		}
		failures := sr.Failures
		if failures == nil {
			failures = make(map[string]int)
		}
		runs[sr.Run.ID] = &runState{
			run:      sr.Run,
			steady:   steady,
			failures: failures,
			observed: sr.Observed,
			failed:   sr.Failed,
			reason:   sr.Reason,
			outcome:  sr.Outcome,
		}
	}
	maxExperiments := payload.MaxExperiments
	if maxExperiments <= 0 {
		maxExperiments = defaultMaxExperiments
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = payload.Now
	g.maxExperiments = maxExperiments
	g.runSeq = payload.RunSeq
	g.experiments = experiments
	g.runs = runs
	g.stats = payload.Stats
	if payload.Window != nil {
		g.window = *payload.Window
		g.windowSet = true
	} else {
		g.window = Window{}
		g.windowSet = false
	}
	return nil
}
