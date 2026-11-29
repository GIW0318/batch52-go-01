package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRunbook    = errors.New("invalid runbook")
	ErrEmptyRunbook      = errors.New("runbook has no steps")
	ErrTooManySteps      = errors.New("too many steps in runbook")
	ErrTooManyRuns       = errors.New("too many runs")
	ErrInvalidStep       = errors.New("invalid step")
	ErrDuplicateStep     = errors.New("duplicate step id")
	ErrUnknownStep       = errors.New("unknown step")
	ErrDependencyCycle   = errors.New("dependency cycle")
	ErrRunbookConflict   = errors.New("runbook already defined with a different shape")
	ErrUnknownRunbook    = errors.New("unknown runbook")
	ErrUnknownRun        = errors.New("unknown run")
	ErrStepNotReady      = errors.New("step is not ready")
	ErrInvalidTransition = errors.New("invalid state transition")
	ErrInvalidApprover   = errors.New("approver is required")
	ErrReasonRequired    = errors.New("reason is required")
	ErrRunFinished       = errors.New("run already finished")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Step status values reported by StepState and Progress.
const (
	StepPending          = "pending"
	StepReady            = "ready"
	StepAwaitingApproval = "awaiting_approval"
	StepSucceeded        = "succeeded"
	StepFailed           = "failed"
	StepRolledBack       = "rolled_back"
	StepRollbackFailed   = "rollback_failed"
	StepSkipped          = "skipped"
)

// Run states reported by RunState.
const (
	RunActive     = "active"
	RunSucceeded  = "succeeded"
	RunFailed     = "failed"
	RunRolledBack = "rolled_back"
	RunCancelled  = "cancelled"
)

// Step is one declared step of a runbook.
type Step struct {
	ID            string
	DependsOn     []string
	NeedsApproval bool
	HasRollback   bool
	RollbackFails bool
}

// Runbook is the declared execution order graph.
type Runbook struct {
	ID    string
	Steps []Step
}

// Run identifies one execution of a runbook.
type Run struct {
	ID        string
	RunbookID string
	State     string
	StartedAt time.Time
}

// StepState is the observable state of one step inside a run.
type StepState struct {
	StepID     string
	Status     string
	Result     string
	ApprovedBy string
	Reason     string
}

// Stats reports ledger counters.
type Stats struct {
	Runbooks       int
	Runs           int
	ActiveRuns     int
	CompletedRuns  int
	FailedRuns     int
	StepsSucceeded int
	StepsFailed    int
	Approvals      int
	Rollbacks      int
}

// RunbookExecutionLedger drives one runbook at a time and records step state.
type RunbookExecutionLedger struct{}

// NewRunbookExecutionLedger creates an empty ledger; non-positive maxRuns selects the default.
func NewRunbookExecutionLedger(maxRuns int) *RunbookExecutionLedger {
	return &RunbookExecutionLedger{}
}

// Define validates and stores a runbook definition.
func (l *RunbookExecutionLedger) Define(rb Runbook) error {
	return errNotImplemented
}

// Start opens a new run for a defined runbook.
func (l *RunbookExecutionLedger) Start(rbID string, params map[string]string) (Run, error) {
	return Run{}, errNotImplemented
}

// StepState returns one step state of a run.
func (l *RunbookExecutionLedger) StepState(runID, stepID string) (StepState, error) {
	return StepState{}, errNotImplemented
}

// RunState returns the lifecycle state of a run.
func (l *RunbookExecutionLedger) RunState(runID string) (string, error) {
	return "", errNotImplemented
}

// Approve releases an approval-gated step.
func (l *RunbookExecutionLedger) Approve(runID, stepID, by string) error {
	return errNotImplemented
}

// Reject refuses an approval-gated step and fails the run.
func (l *RunbookExecutionLedger) Reject(runID, stepID, reason string) error {
	return errNotImplemented
}

// Complete reports one step as finished successfully.
func (l *RunbookExecutionLedger) Complete(runID, stepID, result string) error {
	return errNotImplemented
}

// Fail reports one step as failed and triggers rollback.
func (l *RunbookExecutionLedger) Fail(runID, stepID, reason string) error {
	return errNotImplemented
}

// Rollback rolls back the run or returns the recorded rollback states.
func (l *RunbookExecutionLedger) Rollback(runID string) ([]StepState, error) {
	return nil, errNotImplemented
}

// Cancel stops an active run and rolls back its succeeded steps.
func (l *RunbookExecutionLedger) Cancel(runID string) error {
	return errNotImplemented
}

// Progress lists every step state in declaration order.
func (l *RunbookExecutionLedger) Progress(runID string) []StepState {
	return nil
}

// Stats returns a copy of the ledger counters.
func (l *RunbookExecutionLedger) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole ledger state.
func (l *RunbookExecutionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state from a snapshot payload.
func (l *RunbookExecutionLedger) Restore(data []byte) error {
	return errNotImplemented
}
