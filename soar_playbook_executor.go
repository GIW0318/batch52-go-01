package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant     = errors.New("tenant must not be blank")
	ErrInvalidPlaybook   = errors.New("playbook definition is invalid")
	ErrPlaybookTooLarge  = errors.New("playbook exceeds the step ceiling")
	ErrDuplicateStep     = errors.New("step name is defined twice")
	ErrUnknownDependency = errors.New("step depends on an unknown step")
	ErrDependencyCycle   = errors.New("step dependency graph contains a cycle")
	ErrInvalidRun        = errors.New("run request is invalid")
	ErrUnknownPlaybook   = errors.New("playbook is not loaded for this tenant")
	ErrRunQuota          = errors.New("tenant run quota exceeded")
	ErrRunNotFound       = errors.New("run is not known")
	ErrRunNotRunning     = errors.New("run is not accepting step execution")
	ErrUnknownStep       = errors.New("step is not part of the run")
	ErrDependencyPending = errors.New("a dependency has not completed")
	ErrNotAwaiting       = errors.New("step is not waiting for approval")
	ErrInvalidApprover   = errors.New("approver must not be blank")
	ErrInvalidReason     = errors.New("reason must not be blank")
	ErrNotRetryable      = errors.New("step cannot be retried")
	ErrNotFailed         = errors.New("run is not in a failed state")
	ErrNotResumable      = errors.New("run cannot be resumed from its current phase")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Run phases.
const (
	PhaseRunning          = "running"
	PhaseAwaitingApproval = "awaiting_approval"
	PhaseDone             = "done"
	PhaseFailed           = "failed"
	PhaseCompensated      = "compensated"
	PhaseNeedsAttention   = "needs_attention"
)

// Step statuses.
const (
	StepPending     = "pending"
	StepAwaiting    = "awaiting"
	StepDone        = "done"
	StepFailed      = "failed"
	StepRejected    = "rejected"
	StepCompensated = "compensated"
)

// ExecutorConfig fixes the playbook size and the tenant run ceiling.
type ExecutorConfig struct {
	MaxStepsPerPlaybook int
	MaxRunsPerTenant    int
}

// StepDef is one node of the dependency graph. Failures is the number of
// leading attempts that fail before the action succeeds.
type StepDef struct {
	Name              string
	DependsOn         []string
	NeedsApproval     bool
	ApprovalTTL       time.Duration
	Compensable       bool
	Failures          int
	CompensationFails bool
}

// Playbook is the loaded run definition.
type Playbook struct {
	Name  string
	Steps []StepDef
}

// Run is the handle returned by Start.
type Run struct {
	ID       string
	Tenant   string
	Incident string
	Playbook string
	Phase    string
}

// StepState is the durable state of one step in a run.
type StepState struct {
	Name      string
	Status    string
	Attempts  int
	Approver  string
	RejectWhy string
	LastError string
}

// State is the full status of a run.
type State struct {
	ID            string
	Tenant        string
	Incident      string
	Playbook      string
	Phase         string
	Steps         []StepState
	Compensated   []string
	Uncompensated []string
}

// Outcome is the result of one step oriented call.
type Outcome struct {
	Step     string
	Status   string
	RunPhase string
	Applied  bool
	Attempts int
}

// Summary is the closure report of a run.
type Summary struct {
	RunID         string
	Phase         string
	Completed     []string
	Failed        []string
	Compensated   []string
	Uncompensated []string
}

type SoarPlaybookExecutor struct {
	cfg ExecutorConfig
}

func NewSoarPlaybookExecutor(cfg ExecutorConfig) *SoarPlaybookExecutor {
	return &SoarPlaybookExecutor{cfg: cfg}
}

func (e *SoarPlaybookExecutor) SetNow(now time.Time) {
}

func (e *SoarPlaybookExecutor) Load(tenant string, pb Playbook) error {
	return errNotImplemented
}

func (e *SoarPlaybookExecutor) Start(tenant, incident, playbook string) (Run, error) {
	return Run{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Step(runID, step string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Approve(runID, step, approver string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Reject(runID, step, reason string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Status(runID string) (State, error) {
	return State{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Retry(runID, step string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Compensate(runID string, reason string) (State, error) {
	return State{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Resume(runID string) (State, error) {
	return State{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Report(runID string) (Summary, error) {
	return Summary{}, errNotImplemented
}

func (e *SoarPlaybookExecutor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *SoarPlaybookExecutor) Restore(data []byte) error {
	return errNotImplemented
}
