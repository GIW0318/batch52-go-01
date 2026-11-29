package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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
	mu sync.Mutex

	cfg      ExecutorConfig
	now      time.Time
	clockSet bool
	loaded   map[string]map[string]playbookDefinition
	runs     map[string]*runRecord
	events   map[eventKey]string
	nextRun  uint64
}

func NewSoarPlaybookExecutor(cfg ExecutorConfig) *SoarPlaybookExecutor {
	return &SoarPlaybookExecutor{
		cfg:    cfg,
		loaded: make(map[string]map[string]playbookDefinition),
		runs:   make(map[string]*runRecord),
		events: make(map[eventKey]string),
	}
}

func (e *SoarPlaybookExecutor) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = now
	e.clockSet = true
}

func (e *SoarPlaybookExecutor) Load(tenant string, pb Playbook) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	def, err := validatePlaybook(e.cfg, pb)
	if err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.loaded == nil {
		e.loaded = make(map[string]map[string]playbookDefinition)
	}
	if e.loaded[tenant] == nil {
		e.loaded[tenant] = make(map[string]playbookDefinition)
	}
	e.loaded[tenant][pb.Name] = def
	return nil
}

func (e *SoarPlaybookExecutor) Start(tenant, incident, playbook string) (Run, error) {
	if strings.TrimSpace(tenant) == "" {
		return Run{}, ErrInvalidTenant
	}
	if strings.TrimSpace(incident) == "" {
		return Run{}, ErrInvalidRun
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runs == nil {
		e.runs = make(map[string]*runRecord)
	}
	if e.events == nil {
		e.events = make(map[eventKey]string)
	}

	key := eventKey{tenant: tenant, incident: incident}
	if runID, ok := e.events[key]; ok {
		run := e.runs[runID]
		if run != nil {
			e.expireApprovalsLocked(run)
			return run.public(), nil
		}
		delete(e.events, key)
	}

	def, ok := e.loaded[tenant][playbook]
	if !ok {
		return Run{}, ErrUnknownPlaybook
	}
	e.expireTenantApprovalsLocked(tenant)
	if e.activeRunsLocked(tenant) >= e.cfg.MaxRunsPerTenant {
		return Run{}, ErrRunQuota
	}

	run := newRunRecord(e.nextRunIDLocked(), tenant, incident, playbook, def)
	e.runs[run.id] = run
	e.events[key] = run.id
	return run.public(), nil
}

func (e *SoarPlaybookExecutor) Step(runID, step string) (Outcome, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return Outcome{}, err
	}
	e.expireApprovalsLocked(run)

	runtimeStep, err := run.stepLocked(step)
	if err != nil {
		return Outcome{}, err
	}
	switch runtimeStep.status {
	case StepDone:
		return run.outcome(runtimeStep, false), nil
	case StepAwaiting:
		if run.phase != PhaseAwaitingApproval {
			return Outcome{}, ErrRunNotRunning
		}
		return run.outcome(runtimeStep, false), nil
	default:
		if run.phase != PhaseRunning {
			return Outcome{}, ErrRunNotRunning
		}
	}

	for _, dependency := range runtimeStep.def.DependsOn {
		dep, ok := run.stepsByName[dependency]
		if !ok || dep.status != StepDone {
			return Outcome{}, ErrDependencyPending
		}
	}

	if runtimeStep.def.NeedsApproval {
		runtimeStep.status = StepAwaiting
		runtimeStep.awaitingAt = e.clockNowLocked()
		run.phase = PhaseAwaitingApproval
		return run.outcome(runtimeStep, false), nil
	}
	return e.applyStepLocked(run, runtimeStep), nil
}

func (e *SoarPlaybookExecutor) Approve(runID, step, approver string) (Outcome, error) {
	if strings.TrimSpace(approver) == "" {
		return Outcome{}, ErrInvalidApprover
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return Outcome{}, err
	}
	e.expireApprovalsLocked(run)
	runtimeStep, err := run.stepLocked(step)
	if err != nil {
		return Outcome{}, err
	}
	if runtimeStep.status != StepAwaiting || run.phase != PhaseAwaitingApproval {
		return Outcome{}, ErrNotAwaiting
	}

	runtimeStep.approver = approver
	runtimeStep.awaitingAt = time.Time{}
	runtimeStep.status = StepPending
	return e.applyStepLocked(run, runtimeStep), nil
}

func (e *SoarPlaybookExecutor) Reject(runID, step, reason string) (Outcome, error) {
	if strings.TrimSpace(reason) == "" {
		return Outcome{}, ErrInvalidReason
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return Outcome{}, err
	}
	e.expireApprovalsLocked(run)
	runtimeStep, err := run.stepLocked(step)
	if err != nil {
		return Outcome{}, err
	}
	if runtimeStep.status != StepAwaiting || run.phase != PhaseAwaitingApproval {
		return Outcome{}, ErrNotAwaiting
	}

	runtimeStep.status = StepRejected
	runtimeStep.rejectWhy = reason
	runtimeStep.awaitingAt = time.Time{}
	run.phase = PhaseFailed
	return run.outcome(runtimeStep, false), nil
}

func (e *SoarPlaybookExecutor) Status(runID string) (State, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return State{}, err
	}
	e.expireApprovalsLocked(run)
	return run.state(), nil
}

func (e *SoarPlaybookExecutor) Retry(runID, step string) (Outcome, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return Outcome{}, err
	}
	e.expireApprovalsLocked(run)
	runtimeStep, err := run.stepLocked(step)
	if err != nil {
		return Outcome{}, err
	}
	if runtimeStep.status != StepFailed || run.phase != PhaseFailed {
		return Outcome{}, ErrNotRetryable
	}
	return e.applyStepLocked(run, runtimeStep), nil
}

func (e *SoarPlaybookExecutor) Compensate(runID string, reason string) (State, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return State{}, err
	}
	e.expireApprovalsLocked(run)
	if run.phase != PhaseFailed {
		return State{}, ErrNotFailed
	}
	if strings.TrimSpace(reason) == "" {
		return State{}, ErrInvalidReason
	}

	for i := len(run.completionOrder) - 1; i >= 0; i-- {
		runtimeStep := run.stepsByName[run.completionOrder[i]]
		if runtimeStep == nil || runtimeStep.status != StepDone || !runtimeStep.def.Compensable {
			continue
		}
		if runtimeStep.def.CompensationFails {
			runtimeStep.lastError = "compensation failed"
			run.phase = PhaseNeedsAttention
			run.setUncompensated()
			return run.state(), nil
		}
		runtimeStep.status = StepCompensated
		runtimeStep.lastError = ""
		run.compensated = append(run.compensated, runtimeStep.name)
	}

	run.phase = PhaseCompensated
	run.setUncompensated()
	return run.state(), nil
}

func (e *SoarPlaybookExecutor) Resume(runID string) (State, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return State{}, err
	}
	e.expireApprovalsLocked(run)
	if run.phase != PhaseNeedsAttention {
		return State{}, ErrNotResumable
	}
	run.phase = PhaseFailed
	return run.state(), nil
}

func (e *SoarPlaybookExecutor) Report(runID string) (Summary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	run, err := e.runLocked(runID)
	if err != nil {
		return Summary{}, err
	}
	e.expireApprovalsLocked(run)
	return run.summary(), nil
}

func (e *SoarPlaybookExecutor) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	data := snapshotData{
		Version:   snapshotVersion,
		NextRun:   e.nextRun,
		Playbooks: make([]snapshotPlaybook, 0),
		Runs:      make([]snapshotRun, 0, len(e.runs)),
	}
	for tenant, playbooks := range e.loaded {
		for _, def := range playbooks {
			data.Playbooks = append(data.Playbooks, snapshotPlaybook{
				Tenant:     tenant,
				Definition: clonePlaybook(def.pb),
			})
		}
	}
	sort.Slice(data.Playbooks, func(i, j int) bool {
		if data.Playbooks[i].Tenant == data.Playbooks[j].Tenant {
			return data.Playbooks[i].Definition.Name < data.Playbooks[j].Definition.Name
		}
		return data.Playbooks[i].Tenant < data.Playbooks[j].Tenant
	})
	for _, run := range e.runs {
		data.Runs = append(data.Runs, run.snapshot())
	}
	sort.Slice(data.Runs, func(i, j int) bool { return data.Runs[i].ID < data.Runs[j].ID })

	return json.Marshal(data)
}

func (e *SoarPlaybookExecutor) Restore(data []byte) error {
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	loaded, runs, events, nextRun, err := e.restoreState(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.loaded = loaded
	e.runs = runs
	e.events = events
	e.nextRun = nextRun
	return nil
}

const snapshotVersion = 1

type eventKey struct {
	tenant   string
	incident string
}

type playbookDefinition struct {
	pb          Playbook
	stepsByName map[string]StepDef
}

type runRecord struct {
	id              string
	tenant          string
	incident        string
	playbook        string
	phase           string
	steps           []*runtimeStep
	stepsByName     map[string]*runtimeStep
	completionOrder []string
	compensated     []string
	uncompensated   []string
}

type runtimeStep struct {
	def        StepDef
	name       string
	status     string
	attempts   int
	approver   string
	rejectWhy  string
	lastError  string
	awaitingAt time.Time
}

type snapshotData struct {
	Version   int                `json:"version"`
	NextRun   uint64             `json:"next_run"`
	Playbooks []snapshotPlaybook `json:"playbooks"`
	Runs      []snapshotRun      `json:"runs"`
}

type snapshotPlaybook struct {
	Tenant     string   `json:"tenant"`
	Definition Playbook `json:"definition"`
}

type snapshotRun struct {
	ID              string         `json:"id"`
	Tenant          string         `json:"tenant"`
	Incident        string         `json:"incident"`
	Playbook        string         `json:"playbook"`
	Phase           string         `json:"phase"`
	Steps           []snapshotStep `json:"steps"`
	CompletionOrder []string       `json:"completion_order"`
	Compensated     []string       `json:"compensated"`
	Uncompensated   []string       `json:"uncompensated"`
}

type snapshotStep struct {
	Definition StepDef   `json:"definition"`
	Status     string    `json:"status"`
	Attempts   int       `json:"attempts"`
	Approver   string    `json:"approver"`
	RejectWhy  string    `json:"reject_why"`
	LastError  string    `json:"last_error"`
	AwaitingAt time.Time `json:"awaiting_at"`
}

func validatePlaybook(cfg ExecutorConfig, pb Playbook) (playbookDefinition, error) {
	if strings.TrimSpace(pb.Name) == "" || len(pb.Steps) == 0 {
		return playbookDefinition{}, ErrInvalidPlaybook
	}
	if len(pb.Steps) > cfg.MaxStepsPerPlaybook {
		return playbookDefinition{}, ErrPlaybookTooLarge
	}

	steps := cloneSteps(pb.Steps)
	byName := make(map[string]StepDef, len(steps))
	indices := make(map[string]int, len(steps))
	for _, step := range steps {
		if strings.TrimSpace(step.Name) == "" || step.Failures < 0 {
			return playbookDefinition{}, ErrInvalidPlaybook
		}
		if step.NeedsApproval && step.ApprovalTTL <= 0 {
			return playbookDefinition{}, ErrInvalidPlaybook
		}
		if _, exists := byName[step.Name]; exists {
			return playbookDefinition{}, ErrDuplicateStep
		}
		byName[step.Name] = step
	}
	for i, step := range steps {
		indices[step.Name] = i
	}
	for _, step := range steps {
		for _, dependency := range step.DependsOn {
			if _, exists := byName[dependency]; !exists {
				return playbookDefinition{}, ErrUnknownDependency
			}
		}
	}

	colors := make([]uint8, len(steps))
	var visit func(int) bool
	visit = func(index int) bool {
		if colors[index] == 1 {
			return false
		}
		if colors[index] == 2 {
			return true
		}
		colors[index] = 1
		for _, dependency := range steps[index].DependsOn {
			dependencyIndex, ok := indices[dependency]
			if !ok || !visit(dependencyIndex) {
				return false
			}
		}
		colors[index] = 2
		return true
	}
	for i := range steps {
		if !visit(i) {
			return playbookDefinition{}, ErrDependencyCycle
		}
	}

	return playbookDefinition{
		pb:          Playbook{Name: pb.Name, Steps: cloneSteps(steps)},
		stepsByName: byName,
	}, nil
}

func clonePlaybook(pb Playbook) Playbook {
	return Playbook{Name: pb.Name, Steps: cloneSteps(pb.Steps)}
}

func cloneSteps(steps []StepDef) []StepDef {
	if steps == nil {
		return nil
	}
	cloned := make([]StepDef, len(steps))
	for i, step := range steps {
		cloned[i] = step
		if step.DependsOn != nil {
			cloned[i].DependsOn = append([]string(nil), step.DependsOn...)
		}
	}
	return cloned
}

func newRunRecord(id, tenant, incident, playbook string, def playbookDefinition) *runRecord {
	run := &runRecord{
		id:          id,
		tenant:      tenant,
		incident:    incident,
		playbook:    playbook,
		phase:       PhaseRunning,
		steps:       make([]*runtimeStep, 0, len(def.pb.Steps)),
		stepsByName: make(map[string]*runtimeStep, len(def.pb.Steps)),
	}
	for _, step := range def.pb.Steps {
		runtimeStep := &runtimeStep{
			def:    step,
			name:   step.Name,
			status: StepPending,
		}
		run.steps = append(run.steps, runtimeStep)
		run.stepsByName[step.Name] = runtimeStep
	}
	return run
}

func (e *SoarPlaybookExecutor) nextRunIDLocked() string {
	if e.runs == nil {
		e.runs = make(map[string]*runRecord)
	}
	for {
		e.nextRun++
		id := fmt.Sprintf("run-%d", e.nextRun)
		if _, exists := e.runs[id]; !exists {
			return id
		}
	}
}

func (e *SoarPlaybookExecutor) activeRunsLocked(tenant string) int {
	count := 0
	for _, run := range e.runs {
		if run.tenant == tenant && (run.phase == PhaseRunning || run.phase == PhaseAwaitingApproval) {
			count++
		}
	}
	return count
}

func (e *SoarPlaybookExecutor) runLocked(runID string) (*runRecord, error) {
	run, ok := e.runs[runID]
	if !ok {
		return nil, ErrRunNotFound
	}
	return run, nil
}

func (e *SoarPlaybookExecutor) expireApprovalsLocked(run *runRecord) {
	for _, runtimeStep := range run.steps {
		if runtimeStep.status != StepAwaiting || runtimeStep.def.ApprovalTTL <= 0 {
			continue
		}
		if !e.clockNowLocked().Before(runtimeStep.awaitingAt.Add(runtimeStep.def.ApprovalTTL)) {
			runtimeStep.status = StepRejected
			runtimeStep.rejectWhy = "approval timeout"
			runtimeStep.lastError = "approval timeout"
			runtimeStep.awaitingAt = time.Time{}
			run.phase = PhaseFailed
		}
	}
}

func (e *SoarPlaybookExecutor) clockNowLocked() time.Time {
	if e.clockSet {
		return e.now
	}
	return time.Now()
}

func (e *SoarPlaybookExecutor) expireTenantApprovalsLocked(tenant string) {
	for _, run := range e.runs {
		if run.tenant == tenant {
			e.expireApprovalsLocked(run)
		}
	}
}

func (e *SoarPlaybookExecutor) applyStepLocked(run *runRecord, runtimeStep *runtimeStep) Outcome {
	runtimeStep.attempts++
	if runtimeStep.attempts <= runtimeStep.def.Failures {
		runtimeStep.status = StepFailed
		runtimeStep.lastError = fmt.Sprintf("attempt %d failed", runtimeStep.attempts)
		run.recomputePhase()
		return run.outcome(runtimeStep, false)
	}

	runtimeStep.status = StepDone
	runtimeStep.lastError = ""
	runtimeStep.awaitingAt = time.Time{}
	if !containsString(run.completionOrder, runtimeStep.name) {
		run.completionOrder = append(run.completionOrder, runtimeStep.name)
	}
	run.recomputePhase()
	return run.outcome(runtimeStep, true)
}

func (run *runRecord) recomputePhase() {
	hasAwaiting := false
	hasFailure := false
	allDone := true
	for _, runtimeStep := range run.steps {
		switch runtimeStep.status {
		case StepAwaiting:
			hasAwaiting = true
			allDone = false
		case StepFailed, StepRejected:
			hasFailure = true
			allDone = false
		case StepDone:
		default:
			allDone = false
		}
	}
	switch {
	case hasAwaiting:
		run.phase = PhaseAwaitingApproval
	case hasFailure:
		run.phase = PhaseFailed
	case allDone:
		run.phase = PhaseDone
	default:
		run.phase = PhaseRunning
	}
}

func (run *runRecord) stepLocked(name string) (*runtimeStep, error) {
	runtimeStep, ok := run.stepsByName[name]
	if !ok {
		return nil, ErrUnknownStep
	}
	return runtimeStep, nil
}

func (run *runRecord) public() Run {
	return Run{
		ID:       run.id,
		Tenant:   run.tenant,
		Incident: run.incident,
		Playbook: run.playbook,
		Phase:    run.phase,
	}
}

func (run *runRecord) outcome(runtimeStep *runtimeStep, applied bool) Outcome {
	return Outcome{
		Step:     runtimeStep.name,
		Status:   runtimeStep.status,
		RunPhase: run.phase,
		Applied:  applied,
		Attempts: runtimeStep.attempts,
	}
}

func (run *runRecord) state() State {
	state := State{
		ID:            run.id,
		Tenant:        run.tenant,
		Incident:      run.incident,
		Playbook:      run.playbook,
		Phase:         run.phase,
		Steps:         make([]StepState, 0, len(run.steps)),
		Compensated:   append([]string(nil), run.compensated...),
		Uncompensated: run.uncompensatedState(),
	}
	for _, runtimeStep := range run.steps {
		state.Steps = append(state.Steps, StepState{
			Name:      runtimeStep.name,
			Status:    runtimeStep.status,
			Attempts:  runtimeStep.attempts,
			Approver:  runtimeStep.approver,
			RejectWhy: runtimeStep.rejectWhy,
			LastError: runtimeStep.lastError,
		})
	}
	return state
}

func (run *runRecord) summary() Summary {
	summary := Summary{
		RunID:         run.id,
		Phase:         run.phase,
		Completed:     make([]string, 0),
		Failed:        make([]string, 0),
		Compensated:   append([]string(nil), run.compensated...),
		Uncompensated: run.uncompensatedState(),
	}
	for _, runtimeStep := range run.steps {
		switch runtimeStep.status {
		case StepDone:
			summary.Completed = append(summary.Completed, runtimeStep.name)
		case StepFailed, StepRejected:
			summary.Failed = append(summary.Failed, runtimeStep.name)
		}
	}
	return summary
}

func (run *runRecord) setUncompensated() {
	run.uncompensated = run.calculateUncompensated()
}

func (run *runRecord) uncompensatedState() []string {
	if run.phase == PhaseFailed || run.phase == PhaseCompensated || run.phase == PhaseNeedsAttention {
		return run.calculateUncompensated()
	}
	return nil
}

func (run *runRecord) calculateUncompensated() []string {
	seen := make(map[string]bool, len(run.steps))
	result := make([]string, 0)
	for i := len(run.completionOrder) - 1; i >= 0; i-- {
		name := run.completionOrder[i]
		runtimeStep := run.stepsByName[name]
		if runtimeStep == nil || runtimeStep.status == StepCompensated || seen[name] {
			continue
		}
		result = append(result, name)
		seen[name] = true
	}
	for _, runtimeStep := range run.steps {
		if seen[runtimeStep.name] || runtimeStep.status == StepCompensated {
			continue
		}
		if runtimeStep.status == StepFailed || runtimeStep.status == StepRejected {
			result = append(result, runtimeStep.name)
			seen[runtimeStep.name] = true
		}
	}
	return result
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (run *runRecord) snapshot() snapshotRun {
	steps := make([]snapshotStep, 0, len(run.steps))
	for _, runtimeStep := range run.steps {
		steps = append(steps, snapshotStep{
			Definition: cloneSteps([]StepDef{runtimeStep.def})[0],
			Status:     runtimeStep.status,
			Attempts:   runtimeStep.attempts,
			Approver:   runtimeStep.approver,
			RejectWhy:  runtimeStep.rejectWhy,
			LastError:  runtimeStep.lastError,
			AwaitingAt: runtimeStep.awaitingAt,
		})
	}
	return snapshotRun{
		ID:              run.id,
		Tenant:          run.tenant,
		Incident:        run.incident,
		Playbook:        run.playbook,
		Phase:           run.phase,
		Steps:           steps,
		CompletionOrder: append([]string(nil), run.completionOrder...),
		Compensated:     append([]string(nil), run.compensated...),
		Uncompensated:   run.uncompensatedState(),
	}
}

func (e *SoarPlaybookExecutor) restoreState(snapshot snapshotData) (map[string]map[string]playbookDefinition, map[string]*runRecord, map[eventKey]string, uint64, error) {
	if snapshot.Version != snapshotVersion {
		return nil, nil, nil, 0, ErrBadSnapshot
	}

	loaded := make(map[string]map[string]playbookDefinition)
	for _, item := range snapshot.Playbooks {
		if strings.TrimSpace(item.Tenant) == "" {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		def, err := validatePlaybook(e.cfg, item.Definition)
		if err != nil {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		if loaded[item.Tenant] == nil {
			loaded[item.Tenant] = make(map[string]playbookDefinition)
		}
		if _, exists := loaded[item.Tenant][item.Definition.Name]; exists {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		loaded[item.Tenant][item.Definition.Name] = def
	}

	runs := make(map[string]*runRecord, len(snapshot.Runs))
	events := make(map[eventKey]string, len(snapshot.Runs))
	active := make(map[string]int)
	for _, item := range snapshot.Runs {
		if item.ID == "" || strings.TrimSpace(item.Tenant) == "" || strings.TrimSpace(item.Incident) == "" || item.Playbook == "" {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := runs[item.ID]; exists {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := loaded[item.Tenant][item.Playbook]; !exists {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		if !validPhase(item.Phase) {
			return nil, nil, nil, 0, ErrBadSnapshot
		}

		stepDefinitions := make([]StepDef, 0, len(item.Steps))
		for _, step := range item.Steps {
			stepDefinitions = append(stepDefinitions, cloneSteps([]StepDef{step.Definition})[0])
		}
		def, err := validatePlaybook(e.cfg, Playbook{Name: item.Playbook, Steps: stepDefinitions})
		if err != nil {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		run := newRunRecord(item.ID, item.Tenant, item.Incident, item.Playbook, def)
		run.phase = item.Phase
		for i, stepSnapshot := range item.Steps {
			runtimeStep := run.steps[i]
			if !validStepStatus(stepSnapshot.Status) || stepSnapshot.Attempts < 0 {
				return nil, nil, nil, 0, ErrBadSnapshot
			}
			runtimeStep.status = stepSnapshot.Status
			runtimeStep.attempts = stepSnapshot.Attempts
			runtimeStep.approver = stepSnapshot.Approver
			runtimeStep.rejectWhy = stepSnapshot.RejectWhy
			runtimeStep.lastError = stepSnapshot.LastError
			runtimeStep.awaitingAt = stepSnapshot.AwaitingAt
		}
		run.completionOrder = append([]string(nil), item.CompletionOrder...)
		run.compensated = append([]string(nil), item.Compensated...)
		run.uncompensated = append([]string(nil), item.Uncompensated...)
		if err := run.validateRestored(); err != nil {
			return nil, nil, nil, 0, ErrBadSnapshot
		}

		key := eventKey{tenant: item.Tenant, incident: item.Incident}
		if _, exists := events[key]; exists {
			return nil, nil, nil, 0, ErrBadSnapshot
		}
		events[key] = item.ID
		runs[item.ID] = run
		if run.phase == PhaseRunning || run.phase == PhaseAwaitingApproval {
			active[item.Tenant]++
			if active[item.Tenant] > e.cfg.MaxRunsPerTenant {
				return nil, nil, nil, 0, ErrBadSnapshot
			}
		}
	}

	return loaded, runs, events, snapshot.NextRun, nil
}

func (run *runRecord) validateRestored() error {
	seenCompletion := make(map[string]bool)
	for _, name := range run.completionOrder {
		runtimeStep := run.stepsByName[name]
		if runtimeStep == nil || seenCompletion[name] {
			return ErrBadSnapshot
		}
		if runtimeStep.status != StepDone && runtimeStep.status != StepCompensated {
			return ErrBadSnapshot
		}
		seenCompletion[name] = true
	}
	seenCompensated := make(map[string]bool)
	for _, name := range run.compensated {
		runtimeStep := run.stepsByName[name]
		if runtimeStep == nil || seenCompensated[name] || runtimeStep.status != StepCompensated || !seenCompletion[name] {
			return ErrBadSnapshot
		}
		seenCompensated[name] = true
	}
	seenUncompensated := make(map[string]bool)
	for _, name := range run.uncompensated {
		runtimeStep := run.stepsByName[name]
		if runtimeStep == nil || seenUncompensated[name] || runtimeStep.status == StepCompensated {
			return ErrBadSnapshot
		}
		seenUncompensated[name] = true
	}

	allDone := true
	hasAwaiting := false
	hasFailure := false
	for _, runtimeStep := range run.steps {
		if runtimeStep.status != StepDone {
			allDone = false
		}
		if runtimeStep.status == StepAwaiting {
			hasAwaiting = true
		}
		if runtimeStep.status == StepFailed || runtimeStep.status == StepRejected {
			hasFailure = true
		}
	}
	switch run.phase {
	case PhaseRunning:
		if hasAwaiting || hasFailure || allDone {
			return ErrBadSnapshot
		}
	case PhaseAwaitingApproval:
		if !hasAwaiting || hasFailure {
			return ErrBadSnapshot
		}
	case PhaseDone:
		if !allDone {
			return ErrBadSnapshot
		}
	case PhaseFailed, PhaseCompensated, PhaseNeedsAttention:
		if !hasFailure {
			return ErrBadSnapshot
		}
	default:
		return ErrBadSnapshot
	}
	return nil
}

func validPhase(phase string) bool {
	switch phase {
	case PhaseRunning, PhaseAwaitingApproval, PhaseDone, PhaseFailed, PhaseCompensated, PhaseNeedsAttention:
		return true
	default:
		return false
	}
}

func validStepStatus(status string) bool {
	switch status {
	case StepPending, StepAwaiting, StepDone, StepFailed, StepRejected, StepCompensated:
		return true
	default:
		return false
	}
}
