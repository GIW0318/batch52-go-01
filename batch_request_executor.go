package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidBatch   = errors.New("invalid batch")
	ErrInvalidItem    = errors.New("invalid batch item")
	ErrBatchNotFound  = errors.New("batch not found")
	ErrBatchStarted   = errors.New("batch already started")
	ErrBatchCanceled  = errors.New("batch canceled")
	ErrBatchDone      = errors.New("batch already finished")
	ErrCycleDetected  = errors.New("dependency cycle detected")
	ErrInvalidMode    = errors.New("invalid execution mode")
	ErrInvalidLimits  = errors.New("invalid limits")
	ErrLimitExceeded  = errors.New("batch limit exceeded")
	ErrHandlerMissing = errors.New("operation handler missing")
	ErrItemNotFound   = errors.New("batch item not found")
	ErrBatchFailed    = errors.New("batch item failed")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Mode selects how a batch reacts to item failures.
type Mode string

const (
	ModeAllOrNothing Mode = "all_or_nothing"
	ModePartial      Mode = "partial"
)

const (
	ItemPending        = "pending"
	ItemRunning        = "running"
	ItemSucceeded      = "succeeded"
	ItemFailed         = "failed"
	ItemSkipped        = "skipped"
	ItemRolledBack     = "rolled_back"
	ItemRollbackFailed = "rollback_failed"
	ItemCanceled       = "canceled"
)

// Item is one sub operation of a batch.
type Item struct {
	ID        string
	Op        string
	DependsOn []int
	Payload   string
	Key       string
}

// Batch is one submitted unit of work.
type Batch struct {
	Token string
	Mode  Mode
	Items []Item
}

// BatchID is the registry handle of one batch.
type BatchID string

// ItemResult is the recorded outcome of one sub operation.
type ItemResult struct {
	Index    int
	ID       string
	State    string
	Output   string
	Reason   string
	Attempts int
}

// Report is the result of a dry validation pass.
type Report struct {
	Items    int
	Order    []int
	Depth    int
	Problems []string
}

// Result is the outcome of one execution.
type Result struct {
	Batch string
	Mode  Mode
	Items []ItemResult
}

// Plan describes the execution order of one batch.
type Plan struct {
	Order []int
	Depth int
}

// Limits carries the hard caps of the executor.
type Limits struct {
	MaxBatches         int
	MaxItemsPerBatch   int
	MaxDependencyDepth int
	MaxPayloadBytes    int
}

// Handler executes one sub operation.
type Handler func(Item) (string, error)

// Rollback undoes one previously succeeded sub operation.
type Rollback func(Item) error

// BatchRequestExecutor validates, orders and executes batches.
type BatchRequestExecutor struct {
}

// NewBatchRequestExecutor returns an empty executor.
func NewBatchRequestExecutor() *BatchRequestExecutor {
	return &BatchRequestExecutor{}
}

// RegisterHandler binds one operation name to its handler.
func (e *BatchRequestExecutor) RegisterHandler(op string, fn Handler) error {
	return errNotImplemented
}

// RegisterRollback binds one operation name to its rollback handler.
func (e *BatchRequestExecutor) RegisterRollback(op string, fn Rollback) error {
	return errNotImplemented
}

// Submit registers one batch and returns its handle.
func (e *BatchRequestExecutor) Submit(batch Batch) (BatchID, error) {
	return "", errNotImplemented
}

// Add appends one item to a batch that has not started.
func (e *BatchRequestExecutor) Add(batch string, item Item) error {
	return errNotImplemented
}

// Validate checks the batch graph without executing it.
func (e *BatchRequestExecutor) Validate(batch string) (Report, error) {
	return Report{}, errNotImplemented
}

// Execute runs a batch in topological order.
func (e *BatchRequestExecutor) Execute(batch string) (Result, error) {
	return Result{}, errNotImplemented
}

// Item returns the recorded outcome of one sub operation.
func (e *BatchRequestExecutor) Item(batch string, idx int) (ItemResult, error) {
	return ItemResult{}, errNotImplemented
}

// Cancel marks a not yet started batch as canceled.
func (e *BatchRequestExecutor) Cancel(batch string) error {
	return errNotImplemented
}

// Retry re-executes the selected failed items.
func (e *BatchRequestExecutor) Retry(batch string, idxs []int) (Result, error) {
	return Result{}, errNotImplemented
}

// SetMode sets the default execution mode of new batches.
func (e *BatchRequestExecutor) SetMode(m Mode) error {
	return errNotImplemented
}

// SetLimits replaces the executor caps.
func (e *BatchRequestExecutor) SetLimits(l Limits) error {
	return errNotImplemented
}

// Explain returns the planned order and depth of one batch.
func (e *BatchRequestExecutor) Explain(batch string) (Plan, error) {
	return Plan{}, errNotImplemented
}

// ExportState serialises batches, item states and rollback progress.
func (e *BatchRequestExecutor) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces batches, item states and rollback progress.
func (e *BatchRequestExecutor) ImportState(data []byte) error {
	return errNotImplemented
}
