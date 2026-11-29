package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidSaga       = errors.New("invalid saga definition")
	ErrInvalidStep       = errors.New("invalid saga step")
	ErrSagaExists        = errors.New("saga already defined")
	ErrUnknownSaga       = errors.New("saga not defined")
	ErrInvalidBizKey     = errors.New("invalid business key")
	ErrTooManySteps      = errors.New("saga exceeds step limit")
	ErrInvalidConfig     = errors.New("invalid planner configuration")
	ErrInstanceNotFound  = errors.New("saga instance not found")
	ErrStepOutOfOrder    = errors.New("step completed out of order")
	ErrStepAlreadyDone   = errors.New("step already completed")
	ErrInvalidState      = errors.New("invalid instance state")
	ErrCallbackDiscarded = errors.New("callback discarded after compensation started")
	ErrNoAction          = errors.New("no compensation action for step")
	ErrActionAlreadyDone = errors.New("compensation action already done")
	ErrInvalidReason     = errors.New("reason is blank")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// State is one saga instance state.
type State string

const (
	StateRunning      State = "running"
	StateCommitted    State = "committed"
	StateCompensating State = "compensating"
	StateCompensated  State = "compensated"
)

// StepState is one forward step state.
type StepState string

const (
	StepPending StepState = "pending"
	StepDone    StepState = "done"
	StepFailed  StepState = "failed"
)

// ActionState is one compensation action state.
type ActionState string

const (
	ActionPending ActionState = "pending"
	ActionDone    ActionState = "done"
	ActionRetry   ActionState = "retry"
)

// Step describes one forward action and its compensation.
type Step struct {
	ID         string
	Action     string
	Compensate string
}

// Saga is a named ordered step list.
type Saga struct {
	ID    string
	Steps []Step
}

// StepProgress is the runtime state of one step.
type StepProgress struct {
	StepID     string
	Action     string
	Compensate string
	State      StepState
	Result     string
	Reason     string
}

// Instance is one saga execution.
type Instance struct {
	ID     string
	SagaID string
	BizKey string
	State  State
	Steps  []StepProgress
	Next   int
}

// Action is one planned compensation action.
type Action struct {
	StepID string
	Name   string
	State  ActionState
	Reason string
}

// Stats reports planner counters.
type Stats struct {
	Sagas         int
	Instances     int
	Completed     int64
	Failed        int64
	Compensations int64
	Retries       int64
	Discarded     int64
	Rejected      int64
}

const (
	defaultMaxSteps = 64
	snapshotVersion = 1
)

type plannerInstance struct {
	instance  Instance
	actions   []Action
	planReady bool
}

// SagaCompensationPlanner drives saga steps and plans reverse compensation.
type SagaCompensationPlanner struct {
	mu sync.Mutex

	maxSteps  int
	nextID    uint64
	sagas     map[string]Saga
	instances map[string]*plannerInstance
	bizIndex  map[string]string
	stats     Stats
}

func NewSagaCompensationPlanner() *SagaCompensationPlanner {
	p := &SagaCompensationPlanner{}
	p.initLocked()
	return p
}

func (p *SagaCompensationPlanner) initLocked() {
	if p.maxSteps < 1 {
		p.maxSteps = defaultMaxSteps
	}
	if p.nextID == 0 {
		p.nextID = 1
	}
	if p.sagas == nil {
		p.sagas = make(map[string]Saga)
	}
	if p.instances == nil {
		p.instances = make(map[string]*plannerInstance)
	}
	if p.bizIndex == nil {
		p.bizIndex = make(map[string]string)
	}
}

func (p *SagaCompensationPlanner) Define(saga Saga) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	if strings.TrimSpace(saga.ID) == "" {
		return ErrInvalidSaga
	}
	if _, exists := p.sagas[saga.ID]; exists {
		return ErrSagaExists
	}
	if len(saga.Steps) == 0 {
		return ErrInvalidSaga
	}

	seen := make(map[string]struct{}, len(saga.Steps))
	steps := make([]Step, len(saga.Steps))
	for i, step := range saga.Steps {
		if strings.TrimSpace(step.ID) == "" || strings.TrimSpace(step.Action) == "" {
			return ErrInvalidStep
		}
		if _, exists := seen[step.ID]; exists {
			return ErrInvalidStep
		}
		seen[step.ID] = struct{}{}
		steps[i] = step
	}
	if len(steps) > p.maxSteps {
		return ErrTooManySteps
	}

	p.sagas[saga.ID] = Saga{ID: saga.ID, Steps: steps}
	return nil
}

func (p *SagaCompensationPlanner) SetMaxSteps(n int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	if n < 1 {
		return ErrInvalidConfig
	}
	p.maxSteps = n
	return nil
}

func (p *SagaCompensationPlanner) Begin(sagaID, bizKey string) (Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	saga, exists := p.sagas[sagaID]
	if !exists {
		return Instance{}, ErrUnknownSaga
	}
	if strings.TrimSpace(bizKey) == "" {
		return Instance{}, ErrInvalidBizKey
	}

	if instID, exists := p.bizIndex[bizKey]; exists {
		rec, ok := p.instances[instID]
		if !ok {
			return Instance{}, ErrInstanceNotFound
		}
		return cloneInstance(rec.instance), nil
	}
	if len(saga.Steps) > p.maxSteps {
		return Instance{}, ErrTooManySteps
	}

	id := p.allocateInstanceIDLocked()
	steps := make([]StepProgress, len(saga.Steps))
	for i, step := range saga.Steps {
		steps[i] = StepProgress{
			StepID:     step.ID,
			Action:     step.Action,
			Compensate: step.Compensate,
			State:      StepPending,
		}
	}
	instance := Instance{
		ID:     id,
		SagaID: saga.ID,
		BizKey: bizKey,
		State:  StateRunning,
		Steps:  steps,
		Next:   0,
	}
	p.instances[id] = &plannerInstance{instance: instance}
	p.bizIndex[bizKey] = id
	return cloneInstance(instance), nil
}

func (p *SagaCompensationPlanner) Complete(instID, stepID, result string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return ErrInstanceNotFound
	}
	if rec.instance.State == StateCompensating || rec.instance.State == StateCompensated {
		p.stats.Discarded++
		return ErrCallbackDiscarded
	}

	index := stepIndex(rec.instance.Steps, stepID)
	if index < 0 {
		return ErrInvalidStep
	}
	step := &rec.instance.Steps[index]
	if step.State == StepDone {
		return ErrStepAlreadyDone
	}
	if rec.instance.State != StateRunning {
		return ErrInvalidState
	}
	if index != rec.instance.Next {
		return ErrStepOutOfOrder
	}

	step.State = StepDone
	step.Result = result
	step.Reason = ""
	rec.instance.Next++
	if rec.instance.Next == len(rec.instance.Steps) {
		rec.instance.State = StateCommitted
		p.stats.Completed++
	}
	return nil
}

func (p *SagaCompensationPlanner) Fail(instID, stepID, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return ErrInstanceNotFound
	}
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	if rec.instance.State != StateRunning {
		return ErrInvalidState
	}

	index := stepIndex(rec.instance.Steps, stepID)
	if index < 0 {
		return ErrInvalidStep
	}
	if index != rec.instance.Next {
		return ErrStepOutOfOrder
	}

	step := &rec.instance.Steps[index]
	step.State = StepFailed
	step.Reason = reason
	rec.instance.State = StateCompensating
	p.stats.Failed++
	return nil
}

func (p *SagaCompensationPlanner) Compensate(instID string) ([]Action, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return nil, ErrInstanceNotFound
	}
	if rec.instance.State != StateCompensating && rec.instance.State != StateCompensated {
		return nil, ErrInvalidState
	}
	if rec.planReady {
		return cloneActions(rec.actions), nil
	}

	actions := make([]Action, 0, len(rec.instance.Steps))
	for i := len(rec.instance.Steps) - 1; i >= 0; i-- {
		step := rec.instance.Steps[i]
		if step.State != StepDone || strings.TrimSpace(step.Compensate) == "" {
			continue
		}
		actions = append(actions, Action{
			StepID: step.StepID,
			Name:   step.Compensate,
			State:  ActionPending,
		})
	}

	rec.actions = actions
	rec.planReady = true
	p.stats.Compensations += int64(len(actions))
	if len(actions) == 0 {
		rec.instance.State = StateCompensated
	}
	return cloneActions(actions), nil
}

func (p *SagaCompensationPlanner) Confirm(instID, stepID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return ErrInstanceNotFound
	}
	action := actionForStep(rec.actions, stepID)
	if action == nil {
		return ErrNoAction
	}
	if action.State == ActionDone {
		return ErrActionAlreadyDone
	}

	action.State = ActionDone
	action.Reason = ""
	if allActionsDone(rec.actions) {
		rec.instance.State = StateCompensated
	}
	return nil
}

func (p *SagaCompensationPlanner) FailCompensation(instID, stepID, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return ErrInstanceNotFound
	}
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	action := actionForStep(rec.actions, stepID)
	if action == nil {
		return ErrNoAction
	}
	if action.State == ActionDone {
		return ErrActionAlreadyDone
	}

	action.State = ActionRetry
	action.Reason = reason
	p.stats.Retries++
	return nil
}

func (p *SagaCompensationPlanner) Actions(instID string) ([]Action, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return nil, ErrInstanceNotFound
	}
	return cloneActions(rec.actions), nil
}

func (p *SagaCompensationPlanner) Status(instID string) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	rec, exists := p.instances[instID]
	if !exists {
		return "", ErrInstanceNotFound
	}
	return rec.instance.State, nil
}

func (p *SagaCompensationPlanner) Recover(bizKey string) (Instance, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	instID, exists := p.bizIndex[bizKey]
	if !exists {
		return Instance{}, false
	}
	rec, exists := p.instances[instID]
	if !exists {
		return Instance{}, false
	}
	return cloneInstance(rec.instance), true
}

func (p *SagaCompensationPlanner) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	stats := p.stats
	stats.Sagas = len(p.sagas)
	stats.Instances = len(p.instances)
	return stats
}

type persistedPlanner struct {
	Version   int                 `json:"version"`
	MaxSteps  int                 `json:"maxSteps"`
	NextID    uint64              `json:"nextId"`
	Sagas     []Saga              `json:"sagas"`
	Instances []persistedInstance `json:"instances"`
	BizIndex  map[string]string   `json:"bizIndex"`
	Stats     Stats               `json:"stats"`
}

type persistedInstance struct {
	Instance  Instance `json:"instance"`
	Actions   []Action `json:"actions"`
	PlanReady bool     `json:"planReady"`
}

func (p *SagaCompensationPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	sagaIDs := make([]string, 0, len(p.sagas))
	for id := range p.sagas {
		sagaIDs = append(sagaIDs, id)
	}
	sort.Strings(sagaIDs)

	snapshot := persistedPlanner{
		Version:  snapshotVersion,
		MaxSteps: p.maxSteps,
		NextID:   p.nextID,
		Sagas:    make([]Saga, 0, len(sagaIDs)),
		BizIndex: make(map[string]string, len(p.bizIndex)),
		Stats:    p.stats,
	}
	snapshot.Stats.Sagas = len(p.sagas)
	snapshot.Stats.Instances = len(p.instances)
	for _, id := range sagaIDs {
		saga := p.sagas[id]
		snapshot.Sagas = append(snapshot.Sagas, Saga{
			ID:    saga.ID,
			Steps: append([]Step(nil), saga.Steps...),
		})
	}

	instanceIDs := make([]string, 0, len(p.instances))
	for id := range p.instances {
		instanceIDs = append(instanceIDs, id)
	}
	sort.Strings(instanceIDs)
	snapshot.Instances = make([]persistedInstance, 0, len(instanceIDs))
	for _, id := range instanceIDs {
		rec := p.instances[id]
		snapshot.Instances = append(snapshot.Instances, persistedInstance{
			Instance:  cloneInstance(rec.instance),
			Actions:   cloneActions(rec.actions),
			PlanReady: rec.planReady,
		})
	}
	for bizKey, instID := range p.bizIndex {
		snapshot.BizIndex[bizKey] = instID
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (p *SagaCompensationPlanner) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot persistedPlanner
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.MaxSteps < 1 || snapshot.NextID == 0 {
		return ErrBadSnapshot
	}

	sagas := make(map[string]Saga, len(snapshot.Sagas))
	for _, saga := range snapshot.Sagas {
		if strings.TrimSpace(saga.ID) == "" || len(saga.Steps) == 0 {
			return ErrBadSnapshot
		}
		if _, exists := sagas[saga.ID]; exists {
			return ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(saga.Steps))
		steps := make([]Step, len(saga.Steps))
		for i, step := range saga.Steps {
			if strings.TrimSpace(step.ID) == "" || strings.TrimSpace(step.Action) == "" {
				return ErrBadSnapshot
			}
			if _, exists := seen[step.ID]; exists {
				return ErrBadSnapshot
			}
			seen[step.ID] = struct{}{}
			steps[i] = step
		}
		sagas[saga.ID] = Saga{ID: saga.ID, Steps: steps}
	}

	instances := make(map[string]*plannerInstance, len(snapshot.Instances))
	bizIndex := make(map[string]string, len(snapshot.BizIndex))
	for _, persisted := range snapshot.Instances {
		inst := persisted.Instance
		saga, exists := sagas[inst.SagaID]
		if !exists || strings.TrimSpace(inst.ID) == "" || strings.TrimSpace(inst.BizKey) == "" {
			return ErrBadSnapshot
		}
		if _, exists := instances[inst.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := bizIndex[inst.BizKey]; exists {
			return ErrBadSnapshot
		}
		if !validPersistedInstance(inst, saga, persisted.Actions, persisted.PlanReady) {
			return ErrBadSnapshot
		}

		instances[inst.ID] = &plannerInstance{
			instance:  cloneInstance(inst),
			actions:   cloneActions(persisted.Actions),
			planReady: persisted.PlanReady,
		}
		bizIndex[inst.BizKey] = inst.ID
	}

	if len(snapshot.BizIndex) != len(bizIndex) {
		return ErrBadSnapshot
	}
	for bizKey, instID := range snapshot.BizIndex {
		if bizIndex[bizKey] != instID {
			return ErrBadSnapshot
		}
	}
	if snapshot.Stats.Sagas != len(sagas) || snapshot.Stats.Instances != len(instances) {
		return ErrBadSnapshot
	}
	if !validStats(snapshot.Stats) {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.maxSteps = snapshot.MaxSteps
	p.nextID = snapshot.NextID
	p.sagas = sagas
	p.instances = instances
	p.bizIndex = bizIndex
	p.stats = snapshot.Stats
	p.stats.Sagas = len(sagas)
	p.stats.Instances = len(instances)
	return nil
}

func (p *SagaCompensationPlanner) allocateInstanceIDLocked() string {
	for {
		id := fmt.Sprintf("inst-%d", p.nextID)
		p.nextID++
		if _, exists := p.instances[id]; !exists {
			return id
		}
	}
}

func stepIndex(steps []StepProgress, stepID string) int {
	for i, step := range steps {
		if step.StepID == stepID {
			return i
		}
	}
	return -1
}

func actionForStep(actions []Action, stepID string) *Action {
	for i := range actions {
		if actions[i].StepID == stepID {
			return &actions[i]
		}
	}
	return nil
}

func allActionsDone(actions []Action) bool {
	for _, action := range actions {
		if action.State != ActionDone {
			return false
		}
	}
	return true
}

func cloneInstance(instance Instance) Instance {
	instance.Steps = append([]StepProgress(nil), instance.Steps...)
	return instance
}

func cloneActions(actions []Action) []Action {
	if actions == nil {
		return nil
	}
	cloned := make([]Action, len(actions))
	copy(cloned, actions)
	return cloned
}

func validStats(stats Stats) bool {
	return stats.Completed >= 0 &&
		stats.Failed >= 0 &&
		stats.Compensations >= 0 &&
		stats.Retries >= 0 &&
		stats.Discarded >= 0 &&
		stats.Rejected >= 0
}

func validPersistedInstance(inst Instance, saga Saga, actions []Action, planReady bool) bool {
	if inst.SagaID != saga.ID || len(inst.Steps) != len(saga.Steps) {
		return false
	}
	if inst.Next < 0 || inst.Next > len(inst.Steps) {
		return false
	}
	if !planReady && len(actions) != 0 {
		return false
	}

	failedIndex := -1
	for i, step := range inst.Steps {
		definition := saga.Steps[i]
		if step.StepID != definition.ID || step.Action != definition.Action || step.Compensate != definition.Compensate {
			return false
		}
		switch step.State {
		case StepPending:
		case StepDone:
		case StepFailed:
			if failedIndex >= 0 {
				return false
			}
			failedIndex = i
		default:
			return false
		}
	}

	switch inst.State {
	case StateRunning:
		if failedIndex >= 0 || planReady || inst.Next >= len(inst.Steps) {
			return false
		}
		for i, step := range inst.Steps {
			if i < inst.Next && step.State != StepDone {
				return false
			}
			if i >= inst.Next && step.State != StepPending {
				return false
			}
		}
	case StateCommitted:
		if failedIndex >= 0 || planReady || inst.Next != len(inst.Steps) {
			return false
		}
		for _, step := range inst.Steps {
			if step.State != StepDone {
				return false
			}
		}
	case StateCompensating, StateCompensated:
		if failedIndex < 0 || inst.Next != failedIndex {
			return false
		}
		for i, step := range inst.Steps {
			switch {
			case i < failedIndex && step.State != StepDone:
				return false
			case i == failedIndex && step.State != StepFailed:
				return false
			case i > failedIndex && step.State != StepPending:
				return false
			}
		}
		if !validPersistedActions(inst.Steps, actions, planReady, inst.State) {
			return false
		}
	default:
		return false
	}
	return true
}

func validPersistedActions(steps []StepProgress, actions []Action, planReady bool, state State) bool {
	if !planReady {
		return state == StateCompensating
	}

	expected := make([]StepProgress, 0, len(steps))
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		if step.State == StepDone && strings.TrimSpace(step.Compensate) != "" {
			expected = append(expected, step)
		}
	}
	if len(actions) != len(expected) {
		return false
	}
	for i, action := range actions {
		if action.StepID != expected[i].StepID || action.Name != expected[i].Compensate {
			return false
		}
		switch action.State {
		case ActionPending:
			if action.Reason != "" {
				return false
			}
		case ActionDone:
		case ActionRetry:
			if strings.TrimSpace(action.Reason) == "" {
				return false
			}
		default:
			return false
		}
	}

	if state == StateCompensated {
		return allActionsDone(actions)
	}
	return len(actions) > 0 && !allActionsDone(actions)
}
