package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// ChaosExperimentGuard drives the chaos experiment lifecycle.
type ChaosExperimentGuard struct{}

// NewChaosExperimentGuard creates an empty guard; non-positive maxExperiments selects the default.
func NewChaosExperimentGuard(maxExperiments int) *ChaosExperimentGuard {
	return &ChaosExperimentGuard{}
}

// SetNow sets the clock used for freeze window checks.
func (g *ChaosExperimentGuard) SetNow(now time.Time) {}

// Register validates and stores an experiment definition.
func (g *ChaosExperimentGuard) Register(exp Experiment) error {
	return errNotImplemented
}

// Arm opens an armed run for an experiment.
func (g *ChaosExperimentGuard) Arm(id string, at time.Time) (Run, error) {
	return Run{}, errNotImplemented
}

// Start moves an armed run into running once the steady gate is satisfied.
func (g *ChaosExperimentGuard) Start(runID string) error {
	return errNotImplemented
}

// Observe feeds one probe result into a run.
func (g *ChaosExperimentGuard) Observe(runID string, probe ProbeResult) error {
	return errNotImplemented
}

// Abort stops a run with the given reason.
func (g *ChaosExperimentGuard) Abort(runID, reason string) error {
	return errNotImplemented
}

// Finish closes a running run and returns its outcome.
func (g *ChaosExperimentGuard) Finish(runID string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

// Run returns the current state of one run.
func (g *ChaosExperimentGuard) Run(runID string) (Run, error) {
	return Run{}, errNotImplemented
}

// BlastRadius reports the computed blast radius of an experiment.
func (g *ChaosExperimentGuard) BlastRadius(id string) (Radius, error) {
	return Radius{}, errNotImplemented
}

// SetWindow replaces the change freeze window.
func (g *ChaosExperimentGuard) SetWindow(w Window) error {
	return errNotImplemented
}

// Stats returns a copy of the guard counters.
func (g *ChaosExperimentGuard) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole guard state.
func (g *ChaosExperimentGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *ChaosExperimentGuard) Restore(data []byte) error {
	return errNotImplemented
}
