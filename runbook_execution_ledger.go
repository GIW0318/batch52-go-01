package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	maxRunbookSteps = 64
	defaultMaxRuns  = 64
	snapshotVersion = 1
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

type runbookDefinition struct {
	ID    string
	Steps []Step
}

type rollbackRecord struct {
	StepID     string `json:"stepID"`
	Status     string `json:"status"`
	Result     string `json:"result,omitempty"`
	ApprovedBy string `json:"approvedBy,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func (r rollbackRecord) state() StepState {
	return StepState{
		StepID:     r.StepID,
		Status:     r.Status,
		Result:     r.Result,
		ApprovedBy: r.ApprovedBy,
		Reason:     r.Reason,
	}
}

type runRecord struct {
	ID             string
	RunbookID      string
	State          string
	StartedAt      time.Time
	Params         map[string]string
	Steps          []StepState
	CompletedOrder []string
	Rollbacks      []rollbackRecord
}

// RunbookExecutionLedger drives one runbook at a time and records step state.
type RunbookExecutionLedger struct {
	mu         sync.Mutex
	maxRuns    int
	nextRunSeq int
	runbooks   map[string]*runbookDefinition
	runs       map[string]*runRecord
}

// NewRunbookExecutionLedger creates an empty ledger; non-positive maxRuns selects the default.
func NewRunbookExecutionLedger(maxRuns int) *RunbookExecutionLedger {
	if maxRuns <= 0 {
		maxRuns = defaultMaxRuns
	}
	return &RunbookExecutionLedger{
		maxRuns:    maxRuns,
		nextRunSeq: 0,
		runbooks:   make(map[string]*runbookDefinition),
		runs:       make(map[string]*runRecord),
	}
}

func (l *RunbookExecutionLedger) ensureInitLocked() {
	if l.maxRuns <= 0 {
		l.maxRuns = defaultMaxRuns
	}
	if l.runbooks == nil {
		l.runbooks = make(map[string]*runbookDefinition)
	}
	if l.runs == nil {
		l.runs = make(map[string]*runRecord)
	}
}

func cloneSteps(steps []Step) []Step {
	if steps == nil {
		return nil
	}
	cloned := make([]Step, len(steps))
	for i, step := range steps {
		cloned[i] = step
		if step.DependsOn != nil {
			cloned[i].DependsOn = append([]string(nil), step.DependsOn...)
		}
	}
	return cloned
}

func cloneStepStates(states []StepState) []StepState {
	if states == nil {
		return nil
	}
	return append([]StepState(nil), states...)
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneParams(params map[string]string) map[string]string {
	if params == nil {
		return nil
	}
	cloned := make(map[string]string, len(params))
	for key, value := range params {
		cloned[key] = value
	}
	return cloned
}

func cloneRollbacks(records []rollbackRecord) []rollbackRecord {
	if records == nil {
		return nil
	}
	return append([]rollbackRecord(nil), records...)
}

func normalizeRunbook(rb Runbook) (Runbook, error) {
	id := strings.TrimSpace(rb.ID)
	if id == "" {
		return Runbook{}, ErrInvalidRunbook
	}
	if len(rb.Steps) == 0 {
		return Runbook{}, ErrEmptyRunbook
	}
	if len(rb.Steps) > maxRunbookSteps {
		return Runbook{}, ErrTooManySteps
	}

	normalized := Runbook{ID: id, Steps: make([]Step, len(rb.Steps))}
	seen := make(map[string]struct{}, len(rb.Steps))
	for i, step := range rb.Steps {
		stepID := strings.TrimSpace(step.ID)
		if stepID == "" {
			return Runbook{}, ErrInvalidStep
		}
		if _, exists := seen[stepID]; exists {
			return Runbook{}, ErrDuplicateStep
		}
		seen[stepID] = struct{}{}

		deps := make([]string, 0, len(step.DependsOn))
		for _, dep := range step.DependsOn {
			deps = append(deps, strings.TrimSpace(dep))
		}
		normalized.Steps[i] = Step{
			ID:            stepID,
			DependsOn:     deps,
			NeedsApproval: step.NeedsApproval,
			HasRollback:   step.HasRollback,
			RollbackFails: step.RollbackFails,
		}
	}

	stepsByID := make(map[string]Step, len(normalized.Steps))
	for _, step := range normalized.Steps {
		stepsByID[step.ID] = step
	}
	for _, step := range normalized.Steps {
		for _, dep := range step.DependsOn {
			if _, exists := stepsByID[dep]; !exists {
				return Runbook{}, ErrUnknownStep
			}
		}
	}

	const (
		visiting = 1
		visited  = 2
	)
	colors := make(map[string]int, len(normalized.Steps))
	var visit func(string) bool
	visit = func(stepID string) bool {
		switch colors[stepID] {
		case visiting:
			return true
		case visited:
			return false
		}
		colors[stepID] = visiting
		for _, dep := range stepsByID[stepID].DependsOn {
			if visit(dep) {
				return true
			}
		}
		colors[stepID] = visited
		return false
	}
	for _, step := range normalized.Steps {
		if visit(step.ID) {
			return Runbook{}, ErrDependencyCycle
		}
	}

	return normalized, nil
}

func sameRunbookShape(a, b Runbook) bool {
	if a.ID != b.ID || len(a.Steps) != len(b.Steps) {
		return false
	}
	for i := range a.Steps {
		left, right := a.Steps[i], b.Steps[i]
		if left.ID != right.ID ||
			left.NeedsApproval != right.NeedsApproval ||
			left.HasRollback != right.HasRollback ||
			left.RollbackFails != right.RollbackFails ||
			len(left.DependsOn) != len(right.DependsOn) {
			return false
		}
		for j := range left.DependsOn {
			if left.DependsOn[j] != right.DependsOn[j] {
				return false
			}
		}
	}
	return true
}

// Define validates and stores a runbook definition.
func (l *RunbookExecutionLedger) Define(rb Runbook) error {
	normalized, err := normalizeRunbook(rb)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	if existing, exists := l.runbooks[normalized.ID]; exists {
		if sameRunbookShape(existingRunbook(existing), normalized) {
			return nil
		}
		return ErrRunbookConflict
	}
	l.runbooks[normalized.ID] = &runbookDefinition{
		ID:    normalized.ID,
		Steps: cloneSteps(normalized.Steps),
	}
	return nil
}

func existingRunbook(def *runbookDefinition) Runbook {
	return Runbook{ID: def.ID, Steps: def.Steps}
}

// Start opens a new run for a defined runbook.
func (l *RunbookExecutionLedger) Start(rbID string, params map[string]string) (Run, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	normalizedID := strings.TrimSpace(rbID)
	def, exists := l.runbooks[normalizedID]
	if !exists {
		return Run{}, ErrUnknownRunbook
	}
	if len(l.runs) >= l.maxRuns {
		return Run{}, ErrTooManyRuns
	}

	for {
		l.nextRunSeq++
		if l.nextRunSeq <= 0 {
			l.nextRunSeq = 1
		}
		runID := fmt.Sprintf("run-%d", l.nextRunSeq)
		if _, collision := l.runs[runID]; !collision {
			break
		}
	}

	run := &runRecord{
		ID:        fmt.Sprintf("run-%d", l.nextRunSeq),
		RunbookID: def.ID,
		State:     RunActive,
		StartedAt: time.Now().UTC(),
		Params:    cloneParams(params),
		Steps:     make([]StepState, len(def.Steps)),
	}
	for i, step := range def.Steps {
		status := StepPending
		if len(step.DependsOn) == 0 {
			if step.NeedsApproval {
				status = StepAwaitingApproval
			} else {
				status = StepReady
			}
		}
		run.Steps[i] = StepState{StepID: step.ID, Status: status}
	}
	l.runs[run.ID] = run

	return Run{
		ID:        run.ID,
		RunbookID: run.RunbookID,
		State:     run.State,
		StartedAt: run.StartedAt,
	}, nil
}

func (l *RunbookExecutionLedger) runLocked(runID string) (*runRecord, error) {
	run, exists := l.runs[strings.TrimSpace(runID)]
	if !exists {
		return nil, ErrUnknownRun
	}
	return run, nil
}

func (l *RunbookExecutionLedger) stepIndexLocked(run *runRecord, stepID string) (int, error) {
	normalizedID := strings.TrimSpace(stepID)
	for i := range run.Steps {
		if run.Steps[i].StepID == normalizedID {
			return i, nil
		}
	}
	return -1, ErrUnknownStep
}

func runbookStepIndex(def *runbookDefinition, stepID string) int {
	for i := range def.Steps {
		if def.Steps[i].ID == stepID {
			return i
		}
	}
	return -1
}

// StepState returns one step state of a run.
func (l *RunbookExecutionLedger) StepState(runID, stepID string) (StepState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return StepState{}, err
	}
	index, err := l.stepIndexLocked(run, stepID)
	if err != nil {
		return StepState{}, err
	}
	return run.Steps[index], nil
}

// RunState returns the lifecycle state of a run.
func (l *RunbookExecutionLedger) RunState(runID string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return "", err
	}
	return run.State, nil
}

// Approve releases an approval-gated step.
func (l *RunbookExecutionLedger) Approve(runID, stepID, by string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return err
	}
	index, err := l.stepIndexLocked(run, stepID)
	if err != nil {
		return err
	}
	if run.State != RunActive || run.Steps[index].Status != StepAwaitingApproval {
		return ErrInvalidTransition
	}
	approver := strings.TrimSpace(by)
	if approver == "" {
		return ErrInvalidApprover
	}
	run.Steps[index].ApprovedBy = approver
	run.Steps[index].Status = StepReady
	return nil
}

// Reject refuses an approval-gated step and fails the run.
func (l *RunbookExecutionLedger) Reject(runID, stepID, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return err
	}
	index, err := l.stepIndexLocked(run, stepID)
	if err != nil {
		return err
	}
	if run.State != RunActive || run.Steps[index].Status != StepAwaitingApproval {
		return ErrInvalidTransition
	}
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		return ErrReasonRequired
	}

	run.Steps[index].Status = StepFailed
	run.Steps[index].Reason = trimmedReason
	run.State = RunFailed
	l.rollbackRunLocked(run)
	return nil
}

// Complete reports one step as finished successfully.
func (l *RunbookExecutionLedger) Complete(runID, stepID, result string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return err
	}
	index, err := l.stepIndexLocked(run, stepID)
	if err != nil {
		return err
	}
	if run.Steps[index].Status == StepSucceeded {
		return nil
	}
	if run.State != RunActive || run.Steps[index].Status != StepReady {
		return ErrStepNotReady
	}

	run.Steps[index].Status = StepSucceeded
	run.Steps[index].Result = result
	run.CompletedOrder = append(run.CompletedOrder, run.Steps[index].StepID)
	l.promoteReadyLocked(run)
	if l.allStepsSucceededLocked(run) {
		run.State = RunSucceeded
	}
	return nil
}

// Fail reports one step as failed and triggers rollback.
func (l *RunbookExecutionLedger) Fail(runID, stepID, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return err
	}
	index, err := l.stepIndexLocked(run, stepID)
	if err != nil {
		return err
	}
	if run.State != RunActive || run.Steps[index].Status != StepReady {
		return ErrStepNotReady
	}
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		return ErrReasonRequired
	}

	run.Steps[index].Status = StepFailed
	run.Steps[index].Reason = trimmedReason
	run.State = RunFailed
	l.rollbackRunLocked(run)
	return nil
}

func (l *RunbookExecutionLedger) promoteReadyLocked(run *runRecord) {
	def := l.runbooks[run.RunbookID]
	if def == nil {
		return
	}
	for i := range run.Steps {
		if run.Steps[i].Status != StepPending {
			continue
		}
		stepDef := def.Steps[i]
		ready := true
		for _, depID := range stepDef.DependsOn {
			depIndex := runbookStepIndex(def, depID)
			if depIndex < 0 || run.Steps[depIndex].Status != StepSucceeded {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		if stepDef.NeedsApproval {
			run.Steps[i].Status = StepAwaitingApproval
		} else {
			run.Steps[i].Status = StepReady
		}
	}
}

func (l *RunbookExecutionLedger) allStepsSucceededLocked(run *runRecord) bool {
	for _, step := range run.Steps {
		if step.Status != StepSucceeded {
			return false
		}
	}
	return true
}

func (l *RunbookExecutionLedger) rollbackRunLocked(run *runRecord) {
	def := l.runbooks[run.RunbookID]
	if def == nil {
		return
	}
	for i := len(run.CompletedOrder) - 1; i >= 0; i-- {
		stepID := run.CompletedOrder[i]
		index := runbookStepIndex(def, stepID)
		if index < 0 {
			continue
		}
		stateIndex := -1
		for j := range run.Steps {
			if run.Steps[j].StepID == stepID {
				stateIndex = j
				break
			}
		}
		if stateIndex < 0 || run.Steps[stateIndex].Status != StepSucceeded {
			continue
		}
		stepDef := def.Steps[index]
		if !stepDef.HasRollback {
			continue
		}

		status := StepRolledBack
		reason := ""
		if stepDef.RollbackFails {
			status = StepRollbackFailed
			reason = "rollback failed"
		}
		run.Steps[stateIndex].Status = status
		run.Steps[stateIndex].Reason = reason
		state := run.Steps[stateIndex]
		run.Rollbacks = append(run.Rollbacks, rollbackRecord{
			StepID:     state.StepID,
			Status:     state.Status,
			Result:     state.Result,
			ApprovedBy: state.ApprovedBy,
			Reason:     state.Reason,
		})
	}
}

func (l *RunbookExecutionLedger) progressLocked(run *runRecord) []StepState {
	return cloneStepStates(run.Steps)
}

func (l *RunbookExecutionLedger) rollbackStatesLocked(run *runRecord) []StepState {
	states := make([]StepState, 0, len(run.Rollbacks))
	for _, record := range run.Rollbacks {
		states = append(states, record.state())
	}
	return states
}

// Rollback rolls back the run or returns the recorded rollback states.
func (l *RunbookExecutionLedger) Rollback(runID string) ([]StepState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return nil, err
	}

	switch run.State {
	case RunActive:
		l.rollbackRunLocked(run)
		run.State = RunRolledBack
		return l.progressLocked(run), nil
	case RunFailed, RunCancelled, RunRolledBack:
		return l.rollbackStatesLocked(run), nil
	case RunSucceeded:
		return nil, ErrInvalidTransition
	default:
		return nil, ErrInvalidTransition
	}
}

// Cancel stops an active run and rolls back its succeeded steps.
func (l *RunbookExecutionLedger) Cancel(runID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return err
	}
	if run.State != RunActive {
		return ErrRunFinished
	}

	for i := range run.Steps {
		switch run.Steps[i].Status {
		case StepPending, StepReady, StepAwaitingApproval:
			run.Steps[i].Status = StepSkipped
		}
	}
	run.State = RunCancelled
	l.rollbackRunLocked(run)
	return nil
}

// Progress lists every step state in declaration order.
func (l *RunbookExecutionLedger) Progress(runID string) []StepState {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	run, err := l.runLocked(runID)
	if err != nil {
		return nil
	}
	return l.progressLocked(run)
}

// Stats returns a copy of the ledger counters.
func (l *RunbookExecutionLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	stats := Stats{Runbooks: len(l.runbooks), Runs: len(l.runs)}
	for _, run := range l.runs {
		switch run.State {
		case RunActive:
			stats.ActiveRuns++
		case RunSucceeded:
			stats.CompletedRuns++
		case RunFailed:
			stats.FailedRuns++
		}
		stats.StepsSucceeded += len(run.CompletedOrder)
		stats.Rollbacks += len(run.Rollbacks)
		for _, step := range run.Steps {
			if step.Status == StepFailed {
				stats.StepsFailed++
			}
			if step.ApprovedBy != "" {
				stats.Approvals++
			}
		}
	}
	return stats
}

type ledgerSnapshot struct {
	Version    int               `json:"version"`
	MaxRuns    int               `json:"maxRuns"`
	NextRunSeq int               `json:"nextRunSeq"`
	Runbooks   []runbookSnapshot `json:"runbooks"`
	Runs       []runSnapshot     `json:"runs"`
}

type runbookSnapshot struct {
	ID    string `json:"id"`
	Steps []Step `json:"steps"`
}

type runSnapshot struct {
	ID             string            `json:"id"`
	RunbookID      string            `json:"runbookID"`
	State          string            `json:"state"`
	StartedAt      time.Time         `json:"startedAt"`
	Params         map[string]string `json:"params,omitempty"`
	Steps          []StepState       `json:"steps"`
	CompletedOrder []string          `json:"completedOrder"`
	Rollbacks      []rollbackRecord  `json:"rollbacks"`
}

// Snapshot serialises the whole ledger state.
func (l *RunbookExecutionLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	runbookIDs := make([]string, 0, len(l.runbooks))
	for id := range l.runbooks {
		runbookIDs = append(runbookIDs, id)
	}
	sort.Strings(runbookIDs)

	runIDs := make([]string, 0, len(l.runs))
	for id := range l.runs {
		runIDs = append(runIDs, id)
	}
	sort.Strings(runIDs)

	snapshot := ledgerSnapshot{
		Version:    snapshotVersion,
		MaxRuns:    l.maxRuns,
		NextRunSeq: l.nextRunSeq,
		Runbooks:   make([]runbookSnapshot, 0, len(runbookIDs)),
		Runs:       make([]runSnapshot, 0, len(runIDs)),
	}
	for _, id := range runbookIDs {
		def := l.runbooks[id]
		snapshot.Runbooks = append(snapshot.Runbooks, runbookSnapshot{
			ID:    def.ID,
			Steps: cloneSteps(def.Steps),
		})
	}
	for _, id := range runIDs {
		run := l.runs[id]
		snapshot.Runs = append(snapshot.Runs, runSnapshot{
			ID:             run.ID,
			RunbookID:      run.RunbookID,
			State:          run.State,
			StartedAt:      run.StartedAt,
			Params:         cloneParams(run.Params),
			Steps:          cloneStepStates(run.Steps),
			CompletedOrder: cloneStrings(run.CompletedOrder),
			Rollbacks:      cloneRollbacks(run.Rollbacks),
		})
	}

	return json.Marshal(snapshot)
}

func validStepStatus(status string) bool {
	switch status {
	case StepPending, StepReady, StepAwaitingApproval, StepSucceeded, StepFailed,
		StepRolledBack, StepRollbackFailed, StepSkipped:
		return true
	default:
		return false
	}
}

func validRunState(state string) bool {
	switch state {
	case RunActive, RunSucceeded, RunFailed, RunRolledBack, RunCancelled:
		return true
	default:
		return false
	}
}

func runSequenceFromID(id string) (int, bool) {
	if !strings.HasPrefix(id, "run-") {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimPrefix(id, "run-"))
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

func restoreSnapshot(data []byte) (*ledgerSnapshot, error) {
	var snapshot ledgerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.MaxRuns <= 0 || snapshot.NextRunSeq < 0 {
		return nil, ErrBadSnapshot
	}
	return &snapshot, nil
}

// Restore replaces the whole ledger state from a snapshot payload.
func (l *RunbookExecutionLedger) Restore(data []byte) error {
	snapshot, err := restoreSnapshot(data)
	if err != nil {
		return err
	}

	runbooks := make(map[string]*runbookDefinition, len(snapshot.Runbooks))
	for _, saved := range snapshot.Runbooks {
		normalized, normalizeErr := normalizeRunbook(Runbook{ID: saved.ID, Steps: saved.Steps})
		if normalizeErr != nil {
			return ErrBadSnapshot
		}
		if _, duplicate := runbooks[normalized.ID]; duplicate {
			return ErrBadSnapshot
		}
		runbooks[normalized.ID] = &runbookDefinition{
			ID:    normalized.ID,
			Steps: cloneSteps(normalized.Steps),
		}
	}

	runs := make(map[string]*runRecord, len(snapshot.Runs))
	for _, saved := range snapshot.Runs {
		runID := strings.TrimSpace(saved.ID)
		if runID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := runs[runID]; duplicate {
			return ErrBadSnapshot
		}
		runbookID := strings.TrimSpace(saved.RunbookID)
		def, exists := runbooks[runbookID]
		if !exists || !validRunState(saved.State) || len(saved.Steps) != len(def.Steps) {
			return ErrBadSnapshot
		}

		steps := make([]StepState, len(saved.Steps))
		for i, savedStep := range saved.Steps {
			if strings.TrimSpace(savedStep.StepID) != def.Steps[i].ID || !validStepStatus(savedStep.Status) {
				return ErrBadSnapshot
			}
			steps[i] = StepState{
				StepID:     def.Steps[i].ID,
				Status:     savedStep.Status,
				Result:     savedStep.Result,
				ApprovedBy: savedStep.ApprovedBy,
				Reason:     savedStep.Reason,
			}
		}

		completed := make(map[string]struct{}, len(saved.CompletedOrder))
		completedOrder := make([]string, 0, len(saved.CompletedOrder))
		for _, rawStepID := range saved.CompletedOrder {
			stepID := strings.TrimSpace(rawStepID)
			index := runbookStepIndex(def, stepID)
			if index < 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := completed[stepID]; duplicate {
				return ErrBadSnapshot
			}
			status := steps[index].Status
			if status != StepSucceeded && status != StepRolledBack && status != StepRollbackFailed {
				return ErrBadSnapshot
			}
			completed[stepID] = struct{}{}
			completedOrder = append(completedOrder, stepID)
		}
		for i := range steps {
			switch steps[i].Status {
			case StepSucceeded, StepRolledBack, StepRollbackFailed:
				if _, ok := completed[steps[i].StepID]; !ok {
					return ErrBadSnapshot
				}
			}
		}

		rollbacks := make([]rollbackRecord, 0, len(saved.Rollbacks))
		rolledBack := make(map[string]struct{}, len(saved.Rollbacks))
		for _, savedRecord := range saved.Rollbacks {
			stepID := strings.TrimSpace(savedRecord.StepID)
			index := runbookStepIndex(def, stepID)
			if index < 0 || (savedRecord.Status != StepRolledBack && savedRecord.Status != StepRollbackFailed) {
				return ErrBadSnapshot
			}
			if _, duplicate := rolledBack[stepID]; duplicate {
				return ErrBadSnapshot
			}
			if steps[index].Status != savedRecord.Status {
				return ErrBadSnapshot
			}
			if _, ok := completed[stepID]; !ok {
				return ErrBadSnapshot
			}
			record := savedRecord
			record.StepID = stepID
			rollbacks = append(rollbacks, record)
			rolledBack[stepID] = struct{}{}
		}
		for i := range steps {
			switch steps[i].Status {
			case StepRolledBack, StepRollbackFailed:
				if _, ok := rolledBack[steps[i].StepID]; !ok {
					return ErrBadSnapshot
				}
			}
		}

		switch saved.State {
		case RunActive:
			for _, step := range steps {
				switch step.Status {
				case StepFailed, StepSkipped, StepRolledBack, StepRollbackFailed:
					return ErrBadSnapshot
				}
			}
			if len(completed) == len(steps) {
				return ErrBadSnapshot
			}
		case RunSucceeded:
			if len(completed) != len(steps) {
				return ErrBadSnapshot
			}
			for _, step := range steps {
				if step.Status != StepSucceeded {
					return ErrBadSnapshot
				}
			}
			if len(rollbacks) != 0 {
				return ErrBadSnapshot
			}
		case RunFailed:
			failed := false
			for _, step := range steps {
				if step.Status == StepFailed {
					failed = true
					break
				}
			}
			if !failed {
				return ErrBadSnapshot
			}
		case RunCancelled:
			for _, step := range steps {
				switch step.Status {
				case StepPending, StepReady, StepAwaitingApproval, StepFailed:
					return ErrBadSnapshot
				}
			}
		case RunRolledBack:
			for _, step := range steps {
				if step.Status == StepFailed || step.Status == StepSkipped {
					return ErrBadSnapshot
				}
			}
		}

		runs[runID] = &runRecord{
			ID:             runID,
			RunbookID:      runbookID,
			State:          saved.State,
			StartedAt:      saved.StartedAt,
			Params:         cloneParams(saved.Params),
			Steps:          steps,
			CompletedOrder: completedOrder,
			Rollbacks:      rollbacks,
		}
	}

	nextRunSeq := snapshot.NextRunSeq
	for runID := range runs {
		if sequence, ok := runSequenceFromID(runID); ok && sequence >= nextRunSeq {
			nextRunSeq = sequence + 1
		}
	}
	if nextRunSeq < 0 {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitLocked()

	effectiveMaxRuns := snapshot.MaxRuns
	if effectiveMaxRuns > l.maxRuns {
		effectiveMaxRuns = l.maxRuns
	}
	if effectiveMaxRuns <= 0 || len(runs) > effectiveMaxRuns {
		return ErrBadSnapshot
	}

	l.runbooks = runbooks
	l.runs = runs
	l.maxRuns = effectiveMaxRuns
	l.nextRunSeq = nextRunSeq
	return nil
}
