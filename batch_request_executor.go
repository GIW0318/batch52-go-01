package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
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

const (
	phasePending     = "pending"
	phaseExecuting   = "executing"
	phaseRollingBack = "rolling_back"
	phaseFinished    = "finished"
	phaseCanceled    = "canceled"
)

const snapshotVersion = 1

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

type cachedResult struct {
	State    string `json:"state"`
	Output   string `json:"output"`
	Reason   string `json:"reason"`
	Attempts int    `json:"attempts"`
}

type keySlot struct {
	done   bool
	result cachedResult
	wait   chan struct{}
}

type batchState struct {
	mu    sync.Mutex
	run   sync.Mutex
	id    BatchID
	token string
	mode  Mode

	items   []Item
	results []ItemResult
	actual  []bool

	started       bool
	finished      bool
	canceled      bool
	phase         string
	rollbackOrder []int
	rollbackNext  int
	failureReason string
}

type batchSnapshot struct {
	ID            string       `json:"id"`
	Token         string       `json:"token,omitempty"`
	Mode          Mode         `json:"mode"`
	Items         []Item       `json:"items"`
	Results       []ItemResult `json:"results"`
	Actual        []bool       `json:"actual"`
	Started       bool         `json:"started"`
	Finished      bool         `json:"finished"`
	Canceled      bool         `json:"canceled"`
	Phase         string       `json:"phase"`
	RollbackOrder []int        `json:"rollback_order,omitempty"`
	RollbackNext  int          `json:"rollback_next,omitempty"`
	FailureReason string       `json:"failure_reason,omitempty"`
}

type stateSnapshot struct {
	Version int                     `json:"version"`
	Mode    Mode                    `json:"mode"`
	Limits  Limits                  `json:"limits"`
	Batches []batchSnapshot         `json:"batches"`
	Tokens  map[string]string       `json:"tokens"`
	Keys    map[string]cachedResult `json:"keys"`
}

// BatchRequestExecutor validates, orders and executes batches.
type BatchRequestExecutor struct {
	mu sync.RWMutex

	batches map[string]*batchState
	tokens  map[string]string
	keys    map[string]*keySlot

	handlers  map[string]Handler
	rollbacks map[string]Rollback

	mode   Mode
	limits Limits
}

var batchSequence uint64

func defaultLimits() Limits {
	return Limits{
		MaxBatches:         100000,
		MaxItemsPerBatch:   100000,
		MaxDependencyDepth: 100000,
		MaxPayloadBytes:    16 << 20,
	}
}

// NewBatchRequestExecutor returns an empty executor.
func NewBatchRequestExecutor() *BatchRequestExecutor {
	return &BatchRequestExecutor{
		batches:   make(map[string]*batchState),
		tokens:    make(map[string]string),
		keys:      make(map[string]*keySlot),
		handlers:  make(map[string]Handler),
		rollbacks: make(map[string]Rollback),
		mode:      ModeAllOrNothing,
		limits:    defaultLimits(),
	}
}

func (e *BatchRequestExecutor) ensure() {
	e.mu.Lock()
	e.ensureLocked()
	e.mu.Unlock()
}

func (e *BatchRequestExecutor) ensureLocked() {
	if e.batches == nil {
		e.batches = make(map[string]*batchState)
	}
	if e.tokens == nil {
		e.tokens = make(map[string]string)
	}
	if e.keys == nil {
		e.keys = make(map[string]*keySlot)
	}
	if e.handlers == nil {
		e.handlers = make(map[string]Handler)
	}
	if e.rollbacks == nil {
		e.rollbacks = make(map[string]Rollback)
	}
	if e.mode == "" {
		e.mode = ModeAllOrNothing
	}
	if e.limits == (Limits{}) {
		e.limits = defaultLimits()
	}
}

func validMode(m Mode) bool {
	return m == ModeAllOrNothing || m == ModePartial
}

func validLimits(l Limits) bool {
	return l.MaxBatches > 0 &&
		l.MaxItemsPerBatch > 0 &&
		l.MaxDependencyDepth > 0 &&
		l.MaxPayloadBytes > 0
}

func limitError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLimitExceeded, fmt.Sprintf(format, args...))
}

func operationName(op string) string {
	return strings.TrimSpace(op)
}

// RegisterHandler binds one operation name to its handler.
func (e *BatchRequestExecutor) RegisterHandler(op string, fn Handler) error {
	if fn == nil {
		return errors.New("nil operation handler")
	}
	op = operationName(op)
	if op == "" {
		return errors.New("empty operation name")
	}
	e.ensure()
	e.mu.Lock()
	e.handlers[op] = fn
	e.mu.Unlock()
	return nil
}

// RegisterRollback binds one operation name to its rollback handler.
func (e *BatchRequestExecutor) RegisterRollback(op string, fn Rollback) error {
	if fn == nil {
		return errors.New("nil rollback handler")
	}
	op = operationName(op)
	if op == "" {
		return errors.New("empty operation name")
	}
	e.ensure()
	e.mu.Lock()
	e.rollbacks[op] = fn
	e.mu.Unlock()
	return nil
}

// Submit registers one batch and returns its handle.
func (e *BatchRequestExecutor) Submit(batch Batch) (BatchID, error) {
	e.ensure()
	e.mu.Lock()
	defer e.mu.Unlock()

	token := strings.TrimSpace(batch.Token)
	if token != "" {
		if id, ok := e.tokens[token]; ok {
			return BatchID(id), nil
		}
	}

	mode := batch.Mode
	if mode == "" {
		mode = e.mode
	}
	if !validMode(mode) {
		return "", ErrInvalidMode
	}

	if _, _, _, err := prepareItems(batch.Items, e.limits); err != nil {
		return "", err
	}
	if len(e.batches) >= e.limits.MaxBatches {
		return "", limitError("maximum batch count is %d", e.limits.MaxBatches)
	}

	id := e.nextBatchIDLocked()
	items := cloneItems(batch.Items)
	results := make([]ItemResult, len(items))
	for i, item := range items {
		results[i] = ItemResult{Index: i, ID: item.ID, State: ItemPending}
	}
	b := &batchState{
		id:      id,
		token:   batch.Token,
		mode:    mode,
		items:   items,
		results: results,
		actual:  make([]bool, len(items)),
		phase:   phasePending,
	}
	e.batches[string(id)] = b
	if token != "" {
		e.tokens[token] = string(id)
	}
	return id, nil
}

func (e *BatchRequestExecutor) nextBatchIDLocked() BatchID {
	for {
		n := atomic.AddUint64(&batchSequence, 1)
		id := BatchID(fmt.Sprintf("batch-%d-%d", time.Now().UnixNano(), n))
		if _, exists := e.batches[string(id)]; !exists {
			return id
		}
	}
}

// Add appends one item to a batch that has not started.
func (e *BatchRequestExecutor) Add(batch string, item Item) error {
	e.ensure()
	e.mu.RLock()
	defer e.mu.RUnlock()

	b := e.batches[batch]
	if b == nil {
		return ErrBatchNotFound
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.canceled {
		return ErrBatchCanceled
	}
	if b.started {
		return ErrBatchStarted
	}
	if len(b.items)+1 > e.limits.MaxItemsPerBatch {
		return limitError("maximum item count is %d", e.limits.MaxItemsPerBatch)
	}
	if len(item.Payload) > e.limits.MaxPayloadBytes {
		return limitError("item payload is %d bytes, maximum is %d", len(item.Payload), e.limits.MaxPayloadBytes)
	}

	id := strings.TrimSpace(item.ID)
	if id == "" {
		return ErrInvalidItem
	}
	for i := range b.items {
		if strings.TrimSpace(b.items[i].ID) == id {
			return ErrInvalidItem
		}
	}
	for _, dep := range item.DependsOn {
		if dep < 0 || dep >= len(b.items) {
			return ErrInvalidItem
		}
	}

	prospective := make([]Item, len(b.items)+1)
	copy(prospective, b.items)
	prospective[len(b.items)] = cloneItem(item)
	if _, depth, cyclic, err := prepareItemsAllowCycle(prospective, e.limits); err != nil {
		return err
	} else if !cyclic && depth > e.limits.MaxDependencyDepth {
		return limitError("dependency depth is %d, maximum is %d", depth, e.limits.MaxDependencyDepth)
	}

	b.items = prospective
	b.results = append(b.results, ItemResult{Index: len(b.items) - 1, ID: item.ID, State: ItemPending})
	b.actual = append(b.actual, false)
	return nil
}

// Validate checks the batch graph without executing it.
func (e *BatchRequestExecutor) Validate(batch string) (Report, error) {
	e.ensure()
	e.mu.RLock()
	defer e.mu.RUnlock()

	b := e.batches[batch]
	if b == nil {
		return Report{}, ErrBatchNotFound
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	order, depth, cyclic, err := prepareItems(b.items, e.limits)
	if err != nil {
		return Report{Items: len(b.items)}, err
	}
	if cyclic {
		return Report{Items: len(b.items)}, ErrCycleDetected
	}
	return Report{Items: len(b.items), Order: order, Depth: depth}, nil
}

// Execute runs a batch in topological order.
func (e *BatchRequestExecutor) Execute(batch string) (Result, error) {
	e.ensure()
	b := e.lookupBatch(batch)
	if b == nil {
		return Result{}, ErrBatchNotFound
	}

	b.run.Lock()
	defer b.run.Unlock()

	e.mu.RLock()
	limits := e.limits
	handlers := cloneHandlers(e.handlers)
	rollbacks := cloneRollbacks(e.rollbacks)
	e.mu.RUnlock()

	b.mu.Lock()
	if b.canceled {
		res := resultLocked(b)
		b.mu.Unlock()
		return res, ErrBatchCanceled
	}
	if !b.started {
		_, depth, cyclic, err := prepareItems(b.items, limits)
		if err != nil {
			res := resultLocked(b)
			b.mu.Unlock()
			return res, err
		}
		if cyclic {
			res := resultLocked(b)
			b.mu.Unlock()
			return res, ErrCycleDetected
		}
		if depth > limits.MaxDependencyDepth {
			res := resultLocked(b)
			b.mu.Unlock()
			return res, limitError("dependency depth is %d, maximum is %d", depth, limits.MaxDependencyDepth)
		}
		if err := checkHandlersToRunLocked(b, handlers); err != nil {
			res := resultLocked(b)
			b.mu.Unlock()
			return res, err
		}
		b.started = true
		b.finished = false
		b.phase = phaseExecuting
	}
	if b.phase == phaseFinished {
		res := resultLocked(b)
		bErr := batchErrorLocked(b)
		b.mu.Unlock()
		return res, withDoneError(bErr)
	}
	if b.phase == phaseRollingBack {
		b.mu.Unlock()
		e.performRollback(b, rollbacks)
		b.mu.Lock()
		res := resultLocked(b)
		bErr := batchErrorLocked(b)
		b.mu.Unlock()
		return res, bErr
	}
	if b.phase == phaseExecuting {
		if _, aborted := firstFailedLocked(b); !(b.mode == ModeAllOrNothing && aborted) {
			if err := checkHandlersToRunLocked(b, handlers); err != nil {
				res := resultLocked(b)
				b.mu.Unlock()
				return res, err
			}
		}
	}
	order, _, cyclic := analyze(b.items)
	if cyclic {
		res := resultLocked(b)
		b.mu.Unlock()
		return res, ErrCycleDetected
	}
	b.mu.Unlock()

	return e.runExecution(b, order, handlers, rollbacks)
}

func (e *BatchRequestExecutor) lookupBatch(id string) *batchState {
	e.mu.RLock()
	b := e.batches[id]
	e.mu.RUnlock()
	return b
}

func checkHandlersToRunLocked(b *batchState, handlers map[string]Handler) error {
	for i := range b.items {
		switch b.results[i].State {
		case ItemPending, ItemRunning:
		default:
			continue
		}
		if _, ok := handlers[operationName(b.items[i].Op)]; !ok {
			return fmt.Errorf("%w: operation %q at item %d", ErrHandlerMissing, b.items[i].Op, i)
		}
	}
	return nil
}

func withDoneError(bErr error) error {
	if bErr == nil {
		return ErrBatchDone
	}
	return fmt.Errorf("%w: %w", ErrBatchDone, bErr)
}

func (e *BatchRequestExecutor) runExecution(b *batchState, order []int, handlers map[string]Handler, rollbacks map[string]Rollback) (Result, error) {
	b.mu.Lock()
	if b.mode == ModeAllOrNothing {
		if idx, ok := firstFailedLocked(b); ok {
			reason := b.results[idx].Reason
			if reason == "" {
				reason = fmt.Sprintf("item %d failed", idx)
			}
			b.mu.Unlock()
			return e.beginRollback(b, order, rollbacks, reason)
		}
	}
	b.mu.Unlock()

	for _, idx := range order {
		b.mu.Lock()
		result := b.results[idx]
		item := cloneItem(b.items[idx])
		switch result.State {
		case ItemSucceeded, ItemSkipped, ItemRolledBack, ItemRollbackFailed, ItemCanceled:
			b.mu.Unlock()
			continue
		case ItemFailed:
			b.mu.Unlock()
			if b.mode == ModeAllOrNothing {
				reason := result.Reason
				if reason == "" {
					reason = fmt.Sprintf("item %d failed", idx)
				}
				return e.beginRollback(b, order, rollbacks, reason)
			}
			continue
		}

		if reason := dependencyProblemLocked(b, idx); reason != "" {
			b.results[idx].State = ItemSkipped
			b.results[idx].Reason = reason
			b.mu.Unlock()
			continue
		}
		b.mu.Unlock()

		failed, err := e.executeItem(b, idx, item, handlers)
		if err != nil {
			b.mu.Lock()
			res := resultLocked(b)
			b.mu.Unlock()
			return res, err
		}
		if failed && b.mode == ModeAllOrNothing {
			b.mu.Lock()
			reason := b.results[idx].Reason
			if reason == "" {
				reason = fmt.Sprintf("item %d failed", idx)
			}
			b.mu.Unlock()
			return e.beginRollback(b, order, rollbacks, reason)
		}
	}

	b.mu.Lock()
	b.phase = phaseFinished
	b.finished = true
	res := resultLocked(b)
	err := batchErrorLocked(b)
	b.mu.Unlock()
	return res, err
}

func firstFailedLocked(b *batchState) (int, bool) {
	for i := range b.results {
		if b.results[i].State == ItemFailed {
			return i, true
		}
	}
	return 0, false
}

func dependencyProblemLocked(b *batchState, idx int) string {
	for _, dep := range b.items[idx].DependsOn {
		if dep < 0 || dep >= len(b.results) {
			return fmt.Sprintf("dependency %d is out of range", dep)
		}
		if b.results[dep].State != ItemSucceeded {
			return fmt.Sprintf("dependency %d is %s", dep, b.results[dep].State)
		}
	}
	return ""
}

func (e *BatchRequestExecutor) executeItem(b *batchState, idx int, item Item, handlers map[string]Handler) (bool, error) {
	fn, ok := handlers[operationName(item.Op)]
	if !ok {
		return false, fmt.Errorf("%w: operation %q at item %d", ErrHandlerMissing, item.Op, idx)
	}

	key := strings.TrimSpace(item.Key)
	var slot *keySlot
	if key != "" {
		cached, hit, ownerSlot := e.acquireKey(key)
		if hit {
			b.mu.Lock()
			b.results[idx].State = cached.State
			b.results[idx].Output = cached.Output
			b.results[idx].Reason = cached.Reason
			b.results[idx].Attempts = cached.Attempts
			b.mu.Unlock()
			return cached.State != ItemSucceeded, nil
		}
		slot = ownerSlot
	}

	b.mu.Lock()
	b.results[idx].State = ItemRunning
	b.results[idx].Output = ""
	b.results[idx].Reason = ""
	b.results[idx].Attempts++
	b.mu.Unlock()

	output, err := callHandler(fn, item)
	state := ItemSucceeded
	reason := ""
	if err != nil {
		state = ItemFailed
		reason = err.Error()
	}

	if slot != nil {
		e.mu.Lock()
	}
	b.mu.Lock()
	b.results[idx].State = state
	b.results[idx].Output = output
	b.results[idx].Reason = reason
	b.actual[idx] = true
	if slot != nil && !slot.done {
		slot.result = cachedResult{State: state, Output: output, Reason: reason, Attempts: b.results[idx].Attempts}
		slot.done = true
		close(slot.wait)
	}
	b.mu.Unlock()
	if slot != nil {
		e.mu.Unlock()
	}
	return err != nil, nil
}

func callHandler(fn Handler, item Item) (output string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("operation handler panic: %v", recovered)
		}
	}()
	return fn(item)
}

func callRollback(fn Rollback, item Item) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("rollback handler panic: %v", recovered)
		}
	}()
	return fn(item)
}

func (e *BatchRequestExecutor) acquireKey(key string) (cachedResult, bool, *keySlot) {
	for {
		e.mu.Lock()
		slot := e.keys[key]
		if slot == nil {
			slot = &keySlot{wait: make(chan struct{})}
			e.keys[key] = slot
			e.mu.Unlock()
			return cachedResult{}, false, slot
		}
		if slot.done {
			result := slot.result
			e.mu.Unlock()
			return result, true, nil
		}
		wait := slot.wait
		e.mu.Unlock()
		<-wait
	}
}

func (e *BatchRequestExecutor) beginRollback(b *batchState, order []int, rollbacks map[string]Rollback, reason string) (Result, error) {
	b.mu.Lock()
	if b.phase == phaseRollingBack {
		b.mu.Unlock()
		e.performRollback(b, rollbacks)
	} else if b.phase != phaseFinished {
		b.phase = phaseRollingBack
		b.failureReason = reason
		for i := range b.results {
			switch b.results[i].State {
			case ItemPending, ItemRunning:
				b.results[i].State = ItemSkipped
				b.results[i].Reason = "batch aborted after a failed item"
			}
		}
		rollbackOrder := make([]int, 0, len(order))
		for pos := len(order) - 1; pos >= 0; pos-- {
			idx := order[pos]
			if b.results[idx].State == ItemSucceeded && b.actual[idx] {
				rollbackOrder = append(rollbackOrder, idx)
			}
		}
		b.rollbackOrder = rollbackOrder
		b.rollbackNext = 0
		b.mu.Unlock()
		e.performRollback(b, rollbacks)
	} else {
		b.mu.Unlock()
	}

	b.mu.Lock()
	res := resultLocked(b)
	err := batchErrorLocked(b)
	b.mu.Unlock()
	return res, err
}

func (e *BatchRequestExecutor) performRollback(b *batchState, rollbacks map[string]Rollback) {
	for {
		b.mu.Lock()
		if b.phase != phaseRollingBack {
			b.mu.Unlock()
			return
		}
		if b.rollbackNext >= len(b.rollbackOrder) {
			b.phase = phaseFinished
			b.finished = true
			b.mu.Unlock()
			return
		}
		idx := b.rollbackOrder[b.rollbackNext]
		if idx < 0 || idx >= len(b.items) {
			b.rollbackNext++
			b.mu.Unlock()
			continue
		}
		item := cloneItem(b.items[idx])
		if b.results[idx].State != ItemSucceeded {
			b.rollbackNext++
			b.mu.Unlock()
			continue
		}
		b.mu.Unlock()

		fn, ok := rollbacks[operationName(item.Op)]
		var err error
		if !ok {
			err = fmt.Errorf("rollback handler missing for operation %q", item.Op)
		} else {
			err = callRollback(fn, item)
		}

		b.mu.Lock()
		if err != nil {
			b.results[idx].State = ItemRollbackFailed
			b.results[idx].Reason = err.Error()
		} else {
			b.results[idx].State = ItemRolledBack
			b.results[idx].Reason = ""
		}
		b.rollbackNext++
		b.mu.Unlock()
	}
}

// Item returns the recorded outcome of one sub operation.
func (e *BatchRequestExecutor) Item(batch string, idx int) (ItemResult, error) {
	e.ensure()
	b := e.lookupBatch(batch)
	if b == nil {
		return ItemResult{}, ErrBatchNotFound
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if idx < 0 || idx >= len(b.results) {
		return ItemResult{}, ErrItemNotFound
	}
	return b.results[idx], nil
}

// Cancel marks a not yet started batch as canceled.
func (e *BatchRequestExecutor) Cancel(batch string) error {
	e.ensure()
	b := e.lookupBatch(batch)
	if b == nil {
		return ErrBatchNotFound
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return ErrBatchStarted
	}
	if b.canceled {
		return nil
	}
	b.canceled = true
	b.phase = phaseCanceled
	for i := range b.results {
		b.results[i].State = ItemCanceled
		b.results[i].Reason = "batch canceled"
	}
	return nil
}

// Retry re-executes the selected failed items.
func (e *BatchRequestExecutor) Retry(batch string, idxs []int) (Result, error) {
	e.ensure()
	b := e.lookupBatch(batch)
	if b == nil {
		return Result{}, ErrBatchNotFound
	}

	b.run.Lock()
	defer b.run.Unlock()

	e.mu.RLock()
	handlers := cloneHandlers(e.handlers)
	rollbacks := cloneRollbacks(e.rollbacks)
	e.mu.RUnlock()

	b.mu.Lock()
	if b.canceled {
		res := resultLocked(b)
		b.mu.Unlock()
		return res, ErrBatchCanceled
	}
	if !b.started {
		res := resultLocked(b)
		b.mu.Unlock()
		return res, ErrBatchStarted
	}
	if b.phase == phaseRollingBack {
		b.mu.Unlock()
		e.performRollback(b, rollbacks)
		b.mu.Lock()
	}
	items := cloneItems(b.items)
	selection := make(map[int]bool)
	if len(idxs) == 0 {
		for i := range b.results {
			if b.results[i].State == ItemFailed {
				selection[i] = true
			}
		}
	} else {
		for _, idx := range idxs {
			if idx < 0 || idx >= len(b.items) {
				res := resultLocked(b)
				b.mu.Unlock()
				return res, ErrItemNotFound
			}
			if b.results[idx].State == ItemFailed {
				selection[idx] = true
			}
		}
	}
	if len(selection) == 0 {
		b.phase = phaseFinished
		b.finished = true
		res := resultLocked(b)
		err := batchErrorLocked(b)
		b.mu.Unlock()
		return res, err
	}
	for idx := range selection {
		if _, ok := handlers[operationName(b.items[idx].Op)]; !ok {
			res := resultLocked(b)
			b.mu.Unlock()
			return res, fmt.Errorf("%w: operation %q at item %d", ErrHandlerMissing, b.items[idx].Op, idx)
		}
	}
	b.mu.Unlock()

	order, _, cyclic := analyze(items)
	if cyclic {
		b.mu.Lock()
		res := resultLocked(b)
		b.mu.Unlock()
		return res, ErrCycleDetected
	}

	for _, idx := range order {
		if !selection[idx] {
			continue
		}
		b.mu.Lock()
		if b.results[idx].State != ItemFailed {
			b.mu.Unlock()
			continue
		}
		if reason := dependencyProblemLocked(b, idx); reason != "" {
			b.results[idx].Reason = reason
			b.mu.Unlock()
			continue
		}
		item := cloneItem(b.items[idx])
		b.mu.Unlock()

		if _, err := e.executeItem(b, idx, item, handlers); err != nil {
			b.mu.Lock()
			res := resultLocked(b)
			b.mu.Unlock()
			return res, err
		}
	}

	b.mu.Lock()
	b.phase = phaseFinished
	b.finished = true
	res := resultLocked(b)
	err := batchErrorLocked(b)
	b.mu.Unlock()
	return res, err
}

// SetMode sets the default execution mode of new batches.
func (e *BatchRequestExecutor) SetMode(m Mode) error {
	if !validMode(m) {
		return ErrInvalidMode
	}
	e.ensure()
	e.mu.Lock()
	e.mode = m
	e.mu.Unlock()
	return nil
}

// SetLimits replaces the executor caps.
func (e *BatchRequestExecutor) SetLimits(l Limits) error {
	if !validLimits(l) {
		return ErrInvalidLimits
	}
	e.ensure()
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(e.batches) > l.MaxBatches {
		return limitError("existing batch count %d exceeds maximum %d", len(e.batches), l.MaxBatches)
	}
	for _, b := range e.batches {
		b.mu.Lock()
		if len(b.items) > l.MaxItemsPerBatch {
			b.mu.Unlock()
			return limitError("batch %s has %d items, maximum is %d", b.id, len(b.items), l.MaxItemsPerBatch)
		}
		for i := range b.items {
			if len(b.items[i].Payload) > l.MaxPayloadBytes {
				b.mu.Unlock()
				return limitError("batch %s item %d payload is %d bytes, maximum is %d", b.id, i, len(b.items[i].Payload), l.MaxPayloadBytes)
			}
		}
		_, depth, cyclic := analyze(b.items)
		if !cyclic && depth > l.MaxDependencyDepth {
			b.mu.Unlock()
			return limitError("batch %s dependency depth is %d, maximum is %d", b.id, depth, l.MaxDependencyDepth)
		}
		b.mu.Unlock()
	}
	e.limits = l
	return nil
}

// Explain returns the planned order and depth of one batch.
func (e *BatchRequestExecutor) Explain(batch string) (Plan, error) {
	e.ensure()
	e.mu.RLock()
	defer e.mu.RUnlock()
	b := e.batches[batch]
	if b == nil {
		return Plan{}, ErrBatchNotFound
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	order, depth, cyclic, err := prepareItems(b.items, e.limits)
	if err != nil {
		return Plan{}, err
	}
	if cyclic {
		return Plan{}, ErrCycleDetected
	}
	return Plan{Order: order, Depth: depth}, nil
}

// ExportState serialises batches, item states and rollback progress.
func (e *BatchRequestExecutor) ExportState() ([]byte, error) {
	e.ensure()
	e.mu.RLock()
	defer e.mu.RUnlock()

	snap := stateSnapshot{
		Version: snapshotVersion,
		Mode:    e.mode,
		Limits:  e.limits,
		Tokens:  make(map[string]string, len(e.tokens)),
		Keys:    make(map[string]cachedResult),
	}
	for token, id := range e.tokens {
		snap.Tokens[token] = id
	}
	for key, slot := range e.keys {
		if slot.done {
			snap.Keys[key] = slot.result
		}
	}
	snap.Batches = make([]batchSnapshot, 0, len(e.batches))
	for _, b := range e.batches {
		b.mu.Lock()
		bs := batchSnapshot{
			ID:            string(b.id),
			Token:         b.token,
			Mode:          b.mode,
			Items:         cloneItems(b.items),
			Results:       append([]ItemResult(nil), b.results...),
			Actual:        append([]bool(nil), b.actual...),
			Started:       b.started,
			Finished:      b.finished,
			Canceled:      b.canceled,
			Phase:         b.phase,
			RollbackOrder: append([]int(nil), b.rollbackOrder...),
			RollbackNext:  b.rollbackNext,
			FailureReason: b.failureReason,
		}
		b.mu.Unlock()
		snap.Batches = append(snap.Batches, bs)
	}
	sort.Slice(snap.Batches, func(i, j int) bool { return snap.Batches[i].ID < snap.Batches[j].ID })
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ImportState replaces batches, item states and rollback progress.
func (e *BatchRequestExecutor) ImportState(data []byte) error {
	var snap stateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(snap); err != nil {
		return err
	}

	batches := make(map[string]*batchState, len(snap.Batches))
	tokens := make(map[string]string)
	for _, bs := range snap.Batches {
		items := cloneItems(bs.Items)
		results := append([]ItemResult(nil), bs.Results...)
		actual := append([]bool(nil), bs.Actual...)
		b := &batchState{
			id:            BatchID(bs.ID),
			token:         bs.Token,
			mode:          bs.Mode,
			items:         items,
			results:       results,
			actual:        actual,
			started:       bs.Started,
			finished:      bs.Finished,
			canceled:      bs.Canceled,
			phase:         bs.Phase,
			rollbackOrder: append([]int(nil), bs.RollbackOrder...),
			rollbackNext:  bs.RollbackNext,
			failureReason: bs.FailureReason,
		}
		batches[bs.ID] = b
		if token := strings.TrimSpace(bs.Token); token != "" {
			tokens[token] = bs.ID
		}
	}
	keys := make(map[string]*keySlot, len(snap.Keys))
	for key, cached := range snap.Keys {
		keys[key] = &keySlot{done: true, result: cached}
	}

	e.ensure()
	e.mu.Lock()
	e.batches = batches
	e.tokens = tokens
	e.keys = keys
	e.mode = snap.Mode
	e.limits = snap.Limits
	e.mu.Unlock()
	return nil
}

func validateSnapshot(snap stateSnapshot) error {
	if snap.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, snap.Version)
	}
	if !validMode(snap.Mode) {
		return fmt.Errorf("%w: invalid mode %q", ErrBadSnapshot, snap.Mode)
	}
	if !validLimits(snap.Limits) {
		return fmt.Errorf("%w: invalid limits", ErrBadSnapshot)
	}
	if len(snap.Batches) > snap.Limits.MaxBatches {
		return fmt.Errorf("%w: too many batches", ErrBadSnapshot)
	}

	ids := make(map[string]bool, len(snap.Batches))
	tokenIDs := make(map[string]string)
	expectedTokens := make(map[string]string)
	for _, bs := range snap.Batches {
		if bs.ID == "" || ids[bs.ID] {
			return fmt.Errorf("%w: invalid or duplicate batch ID", ErrBadSnapshot)
		}
		ids[bs.ID] = true
		if !validMode(bs.Mode) {
			return fmt.Errorf("%w: batch %s has invalid mode", ErrBadSnapshot, bs.ID)
		}
		if len(bs.Items) == 0 || len(bs.Items) > snap.Limits.MaxItemsPerBatch {
			return fmt.Errorf("%w: batch %s has invalid item count", ErrBadSnapshot, bs.ID)
		}
		if len(bs.Results) != len(bs.Items) || len(bs.Actual) != len(bs.Items) {
			return fmt.Errorf("%w: batch %s has inconsistent item state", ErrBadSnapshot, bs.ID)
		}
		seenIDs := make(map[string]bool, len(bs.Items))
		for i, item := range bs.Items {
			id := strings.TrimSpace(item.ID)
			if id == "" || seenIDs[id] {
				return fmt.Errorf("%w: batch %s has invalid item identity", ErrBadSnapshot, bs.ID)
			}
			seenIDs[id] = true
			if len(item.Payload) > snap.Limits.MaxPayloadBytes {
				return fmt.Errorf("%w: batch %s item %d payload is too large", ErrBadSnapshot, bs.ID, i)
			}
			for _, dep := range item.DependsOn {
				if dep < 0 || dep >= len(bs.Items) {
					return fmt.Errorf("%w: batch %s item %d has invalid dependency", ErrBadSnapshot, bs.ID, i)
				}
			}
			result := bs.Results[i]
			if result.Index != i || result.ID != item.ID || !validItemState(result.State) || result.Attempts < 0 {
				return fmt.Errorf("%w: batch %s item %d has invalid result", ErrBadSnapshot, bs.ID, i)
			}
		}
		if _, depth, cyclic := analyze(bs.Items); !cyclic {
			if depth > snap.Limits.MaxDependencyDepth {
				return fmt.Errorf("%w: batch %s dependency depth is too large", ErrBadSnapshot, bs.ID)
			}
		}
		switch bs.Phase {
		case phasePending, phaseExecuting, phaseRollingBack, phaseFinished, phaseCanceled:
		default:
			return fmt.Errorf("%w: batch %s has invalid phase", ErrBadSnapshot, bs.ID)
		}
		if bs.Canceled && bs.Started {
			return fmt.Errorf("%w: batch %s is both canceled and started", ErrBadSnapshot, bs.ID)
		}
		if bs.Finished && bs.Phase != phaseFinished {
			return fmt.Errorf("%w: batch %s has inconsistent finish state", ErrBadSnapshot, bs.ID)
		}
		if bs.Phase == phaseFinished && !bs.Finished {
			return fmt.Errorf("%w: batch %s has inconsistent finish state", ErrBadSnapshot, bs.ID)
		}
		switch bs.Phase {
		case phasePending:
			if bs.Started || bs.Finished || bs.Canceled {
				return fmt.Errorf("%w: batch %s has inconsistent pending state", ErrBadSnapshot, bs.ID)
			}
			for _, result := range bs.Results {
				if result.State != ItemPending {
					return fmt.Errorf("%w: batch %s has non-pending item in pending batch", ErrBadSnapshot, bs.ID)
				}
			}
		case phaseExecuting:
			if !bs.Started || bs.Finished || bs.Canceled {
				return fmt.Errorf("%w: batch %s has inconsistent executing state", ErrBadSnapshot, bs.ID)
			}
		case phaseRollingBack:
			if !bs.Started || bs.Finished || bs.Canceled {
				return fmt.Errorf("%w: batch %s has inconsistent rollback state", ErrBadSnapshot, bs.ID)
			}
		case phaseFinished:
			if !bs.Started || !bs.Finished || bs.Canceled {
				return fmt.Errorf("%w: batch %s has inconsistent finished state", ErrBadSnapshot, bs.ID)
			}
			if bs.RollbackNext != len(bs.RollbackOrder) {
				return fmt.Errorf("%w: batch %s has incomplete rollback progress", ErrBadSnapshot, bs.ID)
			}
			for _, result := range bs.Results {
				if result.State == ItemPending || result.State == ItemRunning {
					return fmt.Errorf("%w: batch %s has unfinished item in finished batch", ErrBadSnapshot, bs.ID)
				}
			}
		case phaseCanceled:
			if !bs.Canceled || bs.Started || bs.Finished {
				return fmt.Errorf("%w: batch %s has inconsistent canceled state", ErrBadSnapshot, bs.ID)
			}
			for _, result := range bs.Results {
				if result.State != ItemCanceled {
					return fmt.Errorf("%w: batch %s has non-canceled item in canceled batch", ErrBadSnapshot, bs.ID)
				}
			}
		}
		if bs.Phase == phaseRollingBack {
			if bs.RollbackNext < 0 || bs.RollbackNext > len(bs.RollbackOrder) {
				return fmt.Errorf("%w: batch %s has invalid rollback progress", ErrBadSnapshot, bs.ID)
			}
			seenRollback := make(map[int]bool, len(bs.RollbackOrder))
			for _, idx := range bs.RollbackOrder {
				if idx < 0 || idx >= len(bs.Items) || seenRollback[idx] {
					return fmt.Errorf("%w: batch %s has invalid rollback plan", ErrBadSnapshot, bs.ID)
				}
				seenRollback[idx] = true
			}
		}
		if token := strings.TrimSpace(bs.Token); token != "" {
			if previous, exists := tokenIDs[token]; exists && previous != bs.ID {
				return fmt.Errorf("%w: duplicate batch token", ErrBadSnapshot)
			}
			tokenIDs[token] = bs.ID
			expectedTokens[token] = bs.ID
		}
	}
	if len(snap.Tokens) != len(expectedTokens) {
		return fmt.Errorf("%w: token index is inconsistent", ErrBadSnapshot)
	}
	for token, id := range expectedTokens {
		if snap.Tokens[token] != id {
			return fmt.Errorf("%w: token index is inconsistent", ErrBadSnapshot)
		}
	}
	for key, cached := range snap.Keys {
		if strings.TrimSpace(key) == "" || (cached.State != ItemSucceeded && cached.State != ItemFailed) || cached.Attempts < 0 {
			return fmt.Errorf("%w: invalid idempotency cache entry", ErrBadSnapshot)
		}
	}
	return nil
}

func validItemState(state string) bool {
	switch state {
	case ItemPending, ItemRunning, ItemSucceeded, ItemFailed, ItemSkipped, ItemRolledBack, ItemRollbackFailed, ItemCanceled:
		return true
	default:
		return false
	}
}

func prepareItems(items []Item, limits Limits) ([]int, int, bool, error) {
	return prepareItemsAllowCycle(items, limits)
}

func prepareItemsAllowCycle(items []Item, limits Limits) ([]int, int, bool, error) {
	if len(items) == 0 {
		return nil, 0, false, ErrInvalidBatch
	}
	if err := validateItemDefinitions(items); err != nil {
		return nil, 0, false, err
	}
	if len(items) > limits.MaxItemsPerBatch {
		return nil, 0, false, limitError("item count is %d, maximum is %d", len(items), limits.MaxItemsPerBatch)
	}
	for i := range items {
		if len(items[i].Payload) > limits.MaxPayloadBytes {
			return nil, 0, false, limitError("item %d payload is %d bytes, maximum is %d", i, len(items[i].Payload), limits.MaxPayloadBytes)
		}
	}
	order, depth, cyclic := analyze(items)
	if !cyclic && depth > limits.MaxDependencyDepth {
		return nil, depth, false, limitError("dependency depth is %d, maximum is %d", depth, limits.MaxDependencyDepth)
	}
	return order, depth, cyclic, nil
}

func validateItemDefinitions(items []Item) error {
	seen := make(map[string]bool, len(items))
	for i := range items {
		id := strings.TrimSpace(items[i].ID)
		if id == "" || seen[id] {
			return ErrInvalidItem
		}
		seen[id] = true
		for _, dep := range items[i].DependsOn {
			if dep < 0 || dep >= len(items) {
				return ErrInvalidItem
			}
		}
	}
	return nil
}

func analyze(items []Item) ([]int, int, bool) {
	n := len(items)
	if n == 0 {
		return nil, 0, false
	}
	indegree := make([]int, n)
	depth := make([]int, n)
	next := make([][]int, n)
	for i := range items {
		seen := make(map[int]bool)
		for _, dep := range items[i].DependsOn {
			if dep < 0 || dep >= n || seen[dep] {
				continue
			}
			seen[dep] = true
			indegree[i]++
			next[dep] = append(next[dep], i)
		}
	}

	ready := &indexHeap{}
	heap.Init(ready)
	for i, degree := range indegree {
		if degree == 0 {
			depth[i] = 1
			heap.Push(ready, i)
		}
	}

	processed := 0
	for ready.Len() > 0 {
		idx := heap.Pop(ready).(int)
		processed++
		for _, successor := range next[idx] {
			if depth[idx]+1 > depth[successor] {
				depth[successor] = depth[idx] + 1
			}
			indegree[successor]--
			if indegree[successor] == 0 {
				heap.Push(ready, successor)
			}
		}
	}
	if processed != n {
		return nil, 0, true
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		left, right := order[i], order[j]
		if depth[left] != depth[right] {
			return depth[left] < depth[right]
		}
		return left < right
	})
	maxDepth := 0
	for _, itemDepth := range depth {
		if itemDepth > maxDepth {
			maxDepth = itemDepth
		}
	}
	return order, maxDepth, false
}

type indexHeap []int

func (h indexHeap) Len() int           { return len(h) }
func (h indexHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h indexHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *indexHeap) Push(x any)        { *h = append(*h, x.(int)) }
func (h *indexHeap) Pop() any {
	old := *h
	n := len(old)
	value := old[n-1]
	*h = old[:n-1]
	return value
}

func cloneItems(items []Item) []Item {
	result := make([]Item, len(items))
	for i := range items {
		result[i] = cloneItem(items[i])
	}
	return result
}

func cloneItem(item Item) Item {
	item.DependsOn = append([]int(nil), item.DependsOn...)
	return item
}

func cloneHandlers(handlers map[string]Handler) map[string]Handler {
	result := make(map[string]Handler, len(handlers))
	for op, fn := range handlers {
		result[op] = fn
	}
	return result
}

func cloneRollbacks(rollbacks map[string]Rollback) map[string]Rollback {
	result := make(map[string]Rollback, len(rollbacks))
	for op, fn := range rollbacks {
		result[op] = fn
	}
	return result
}

func resultLocked(b *batchState) Result {
	items := append([]ItemResult(nil), b.results...)
	return Result{Batch: string(b.id), Mode: b.mode, Items: items}
}

func batchErrorLocked(b *batchState) error {
	for i := range b.results {
		if b.results[i].State == ItemFailed {
			reason := b.results[i].Reason
			if reason == "" {
				reason = "handler failed"
			}
			return fmt.Errorf("%w: item %d: %s", ErrBatchFailed, i, reason)
		}
	}
	for i := range b.results {
		if b.results[i].State == ItemRollbackFailed {
			reason := b.results[i].Reason
			if reason == "" {
				reason = "rollback failed"
			}
			return fmt.Errorf("%w: item %d rollback failed: %s", ErrBatchFailed, i, reason)
		}
	}
	for i := range b.results {
		if b.results[i].State == ItemSkipped {
			reason := b.results[i].Reason
			if reason == "" {
				reason = "dependency unavailable"
			}
			return fmt.Errorf("%w: item %d skipped: %s", ErrBatchFailed, i, reason)
		}
	}
	for i := range b.results {
		if b.results[i].State == ItemRolledBack {
			return fmt.Errorf("%w: item %d was rolled back", ErrBatchFailed, i)
		}
	}
	for i := range b.results {
		if b.results[i].State == ItemPending || b.results[i].State == ItemRunning {
			return fmt.Errorf("%w: item %d is not complete", ErrBatchFailed, i)
		}
	}
	if b.canceled {
		return ErrBatchCanceled
	}
	return nil
}
