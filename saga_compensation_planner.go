package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// SagaCompensationPlanner drives saga steps and plans reverse compensation.
type SagaCompensationPlanner struct {
	mu sync.Mutex
}

func NewSagaCompensationPlanner() *SagaCompensationPlanner {
	return &SagaCompensationPlanner{}
}

func (p *SagaCompensationPlanner) Define(saga Saga) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) SetMaxSteps(n int) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) Begin(sagaID, bizKey string) (Instance, error) {
	return Instance{}, errNotImplemented
}

func (p *SagaCompensationPlanner) Complete(instID, stepID, result string) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) Fail(instID, stepID, reason string) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) Compensate(instID string) ([]Action, error) {
	return nil, errNotImplemented
}

func (p *SagaCompensationPlanner) Confirm(instID, stepID string) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) FailCompensation(instID, stepID, reason string) error {
	return errNotImplemented
}

func (p *SagaCompensationPlanner) Actions(instID string) ([]Action, error) {
	return nil, errNotImplemented
}

func (p *SagaCompensationPlanner) Status(instID string) (State, error) {
	return "", errNotImplemented
}

func (p *SagaCompensationPlanner) Recover(bizKey string) (Instance, bool) {
	return Instance{}, false
}

func (p *SagaCompensationPlanner) Stats() Stats {
	return Stats{}
}

func (p *SagaCompensationPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *SagaCompensationPlanner) Restore(data []byte) error {
	return errNotImplemented
}
