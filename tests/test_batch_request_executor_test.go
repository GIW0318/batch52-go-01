package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch52-go-app-server2-04"
)

func executorFixture(t *testing.T) *impl.BatchRequestExecutor {
	t.Helper()
	e := impl.NewBatchRequestExecutor()
	if err := e.SetLimits(impl.Limits{
		MaxBatches:         100,
		MaxItemsPerBatch:   16,
		MaxDependencyDepth: 8,
		MaxPayloadBytes:    256,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	return e
}

func diamondBatch() impl.Batch {
	return impl.Batch{
		Token: "diamond",
		Mode:  impl.ModeAllOrNothing,
		Items: []impl.Item{
			{ID: "i0", Op: "op"},
			{ID: "i1", Op: "op"},
			{ID: "i2", Op: "op", DependsOn: []int{0, 1}},
			{ID: "i3", Op: "op", DependsOn: []int{2}},
		},
	}
}

func TestSubmitRejectsInvalidBatch(t *testing.T) {
	e := impl.NewBatchRequestExecutor()

	if _, err := e.Submit(impl.Batch{Token: "b1"}); !errors.Is(err, impl.ErrInvalidBatch) {
		t.Fatalf("empty batch error = %v, want ErrInvalidBatch", err)
	}
	if _, err := e.Submit(impl.Batch{Token: "b2", Items: []impl.Item{{ID: " ", Op: "op"}}}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("blank item ID error = %v, want ErrInvalidItem", err)
	}
}

func TestSubmitIsIdempotentByToken(t *testing.T) {
	e := executorFixture(t)
	batch := impl.Batch{Token: "tok-1", Items: []impl.Item{{ID: "i0", Op: "noop"}}}

	first, err := e.Submit(batch)
	if err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	second, err := e.Submit(batch)
	if err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}
	if first != second {
		t.Fatalf("duplicate token returned %q then %q", first, second)
	}
	report, err := e.Validate(string(first))
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if report.Items != 1 {
		t.Fatalf("items after duplicate submit = %d, want 1", report.Items)
	}
}

func TestSubmitEnforcesBatchAndPayloadLimits(t *testing.T) {
	e := executorFixture(t)
	if err := e.SetLimits(impl.Limits{
		MaxBatches:         1,
		MaxItemsPerBatch:   16,
		MaxDependencyDepth: 8,
		MaxPayloadBytes:    256,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := e.Submit(impl.Batch{Token: "one", Items: []impl.Item{{ID: "i0", Op: "noop"}}}); err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	if _, err := e.Submit(impl.Batch{Token: "two", Items: []impl.Item{{ID: "i0", Op: "noop"}}}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("batch limit error = %v, want ErrLimitExceeded", err)
	}

	if err := e.SetLimits(impl.Limits{
		MaxBatches:         10,
		MaxItemsPerBatch:   16,
		MaxDependencyDepth: 8,
		MaxPayloadBytes:    4,
	}); err != nil {
		t.Fatalf("second SetLimits failed: %v", err)
	}
	if _, err := e.Submit(impl.Batch{Token: "big", Items: []impl.Item{{ID: "i0", Op: "noop", Payload: "12345"}}}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("payload limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestAddValidatesDependencyAndIdentity(t *testing.T) {
	e := executorFixture(t)
	id, err := e.Submit(impl.Batch{Token: "add", Items: []impl.Item{{ID: "i0", Op: "noop"}}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if err := e.Add(string(id), impl.Item{ID: "i1", Op: "noop", DependsOn: []int{5}}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("out of range dependency error = %v, want ErrInvalidItem", err)
	}
	if err := e.Add(string(id), impl.Item{ID: "i0", Op: "noop"}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("duplicate item ID error = %v, want ErrInvalidItem", err)
	}
	if err := e.Add(string(id), impl.Item{ID: "i1", Op: "noop", DependsOn: []int{0}}); err != nil {
		t.Fatalf("valid Add failed: %v", err)
	}
	if err := e.Add("batch-missing", impl.Item{ID: "i9", Op: "noop"}); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch Add error = %v, want ErrBatchNotFound", err)
	}
	report, err := e.Validate(string(id))
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if report.Items != 2 {
		t.Fatalf("items after Add = %d, want 2", report.Items)
	}
}

func TestAddRejectedAfterExecution(t *testing.T) {
	e := executorFixture(t)
	if err := e.RegisterHandler("op", func(it impl.Item) (string, error) { return "out", nil }); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	id, err := e.Submit(impl.Batch{Token: "started", Items: []impl.Item{{ID: "i0", Op: "op"}}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if _, err := e.Execute(string(id)); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if err := e.Add(string(id), impl.Item{ID: "i1", Op: "op"}); !errors.Is(err, impl.ErrBatchStarted) {
		t.Fatalf("Add after Execute error = %v, want ErrBatchStarted", err)
	}
}

func TestValidateDetectsDependencyCycle(t *testing.T) {
	e := executorFixture(t)
	id, err := e.Submit(impl.Batch{Token: "cycle", Items: []impl.Item{
		{ID: "i0", Op: "op", DependsOn: []int{1}},
		{ID: "i1", Op: "op", DependsOn: []int{0}},
	}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if _, err := e.Validate(string(id)); !errors.Is(err, impl.ErrCycleDetected) {
		t.Fatalf("cycle validation error = %v, want ErrCycleDetected", err)
	}
	if _, err := e.Execute(string(id)); !errors.Is(err, impl.ErrCycleDetected) {
		t.Fatalf("cycle execution error = %v, want ErrCycleDetected", err)
	}
}

func TestValidateOrdersDiamondAndExplainMatches(t *testing.T) {
	e := executorFixture(t)
	id, err := e.Submit(diamondBatch())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	report, err := e.Validate(string(id))
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	want := []int{0, 1, 2, 3}
	if len(report.Order) != len(want) {
		t.Fatalf("order = %v, want %v", report.Order, want)
	}
	for i := range want {
		if report.Order[i] != want[i] {
			t.Fatalf("order = %v, want %v", report.Order, want)
		}
	}
	if report.Depth != 3 {
		t.Fatalf("depth = %d, want 3", report.Depth)
	}
	plan, err := e.Explain(string(id))
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(plan.Order) != len(want) {
		t.Fatalf("plan order = %v, want %v", plan.Order, want)
	}
	for i := range want {
		if plan.Order[i] != want[i] {
			t.Fatalf("plan order = %v, want %v", plan.Order, want)
		}
	}
	if plan.Depth != 3 {
		t.Fatalf("plan depth = %d, want 3", plan.Depth)
	}
}

func TestExecuteRunsTopologicalOrder(t *testing.T) {
	e := executorFixture(t)
	var seen []string
	if err := e.RegisterHandler("op", func(it impl.Item) (string, error) {
		seen = append(seen, it.ID)
		return "out-" + it.ID, nil
	}); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	id, err := e.Submit(diamondBatch())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	res, err := e.Execute(string(id))
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(res.Items) != 4 {
		t.Fatalf("result items = %d, want 4", len(res.Items))
	}
	for i, item := range res.Items {
		if item.State != impl.ItemSucceeded {
			t.Fatalf("item %d state = %q, want succeeded", i, item.State)
		}
		if item.Output != "out-i"+fmt.Sprint(i) {
			t.Fatalf("item %d output = %q", i, item.Output)
		}
	}
	wantSeen := []string{"i0", "i1", "i2", "i3"}
	if len(seen) != len(wantSeen) {
		t.Fatalf("handler order = %v, want %v", seen, wantSeen)
	}
	for i := range wantSeen {
		if seen[i] != wantSeen[i] {
			t.Fatalf("handler order = %v, want %v", seen, wantSeen)
		}
	}
}

func TestExecutePartialModeRecordsFailure(t *testing.T) {
	e := executorFixture(t)
	if err := e.RegisterHandler("boom", func(it impl.Item) (string, error) {
		return "", errors.New("kaboom")
	}); err != nil {
		t.Fatalf("RegisterHandler(boom) failed: %v", err)
	}
	if err := e.RegisterHandler("ok", func(it impl.Item) (string, error) { return "done", nil }); err != nil {
		t.Fatalf("RegisterHandler(ok) failed: %v", err)
	}
	id, err := e.Submit(impl.Batch{Token: "partial", Mode: impl.ModePartial, Items: []impl.Item{
		{ID: "i0", Op: "boom"},
		{ID: "i1", Op: "ok"},
	}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	res, err := e.Execute(string(id))
	if !errors.Is(err, impl.ErrBatchFailed) {
		t.Fatalf("partial execution error = %v, want ErrBatchFailed", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("result items = %d, want 2", len(res.Items))
	}
	if res.Items[0].State != impl.ItemFailed {
		t.Fatalf("first item state = %q, want failed", res.Items[0].State)
	}
	if res.Items[1].State != impl.ItemSucceeded || res.Items[1].Output != "done" {
		t.Fatalf("second item = %+v, want succeeded with done", res.Items[1])
	}
	failed, err := e.Item(string(id), 0)
	if err != nil {
		t.Fatalf("Item failed: %v", err)
	}
	if failed.Reason == "" {
		t.Fatalf("failed item reason must not be empty")
	}
}

func TestExecuteRejectsMissingHandler(t *testing.T) {
	e := executorFixture(t)
	id, err := e.Submit(impl.Batch{Token: "missing", Items: []impl.Item{{ID: "i0", Op: "nope"}}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if _, err := e.Execute(string(id)); !errors.Is(err, impl.ErrHandlerMissing) {
		t.Fatalf("missing handler error = %v, want ErrHandlerMissing", err)
	}
	item, err := e.Item(string(id), 0)
	if err != nil {
		t.Fatalf("Item failed: %v", err)
	}
	if item.State != impl.ItemPending {
		t.Fatalf("item state after missing handler = %q, want pending", item.State)
	}
}

func TestSetModeRejectsUnknownMode(t *testing.T) {
	e := executorFixture(t)

	if err := e.SetMode(impl.Mode("eventual")); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("unknown mode error = %v, want ErrInvalidMode", err)
	}
	if err := e.SetMode(impl.ModePartial); err != nil {
		t.Fatalf("SetMode(partial) failed: %v", err)
	}
}

func TestCancelMarksPendingBatch(t *testing.T) {
	e := executorFixture(t)
	id, err := e.Submit(impl.Batch{Token: "cancel", Items: []impl.Item{
		{ID: "i0", Op: "op"},
		{ID: "i1", Op: "op"},
	}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if err := e.Cancel(string(id)); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	item, err := e.Item(string(id), 0)
	if err != nil {
		t.Fatalf("Item failed: %v", err)
	}
	if item.State != impl.ItemCanceled {
		t.Fatalf("item state after Cancel = %q, want canceled", item.State)
	}
	if _, err := e.Execute(string(id)); !errors.Is(err, impl.ErrBatchCanceled) {
		t.Fatalf("Execute canceled batch error = %v, want ErrBatchCanceled", err)
	}
}

func TestItemQueriesOutcomeAndBounds(t *testing.T) {
	e := executorFixture(t)
	if err := e.RegisterHandler("only", func(it impl.Item) (string, error) { return "done", nil }); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	id, err := e.Submit(impl.Batch{Token: "query", Items: []impl.Item{{ID: "i0", Op: "only"}}})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if _, err := e.Item("batch-missing", 0); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch error = %v, want ErrBatchNotFound", err)
	}
	if _, err := e.Execute(string(id)); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	item, err := e.Item(string(id), 0)
	if err != nil {
		t.Fatalf("Item failed: %v", err)
	}
	if item.State != impl.ItemSucceeded || item.Output != "done" {
		t.Fatalf("item = %+v, want succeeded with done", item)
	}
	if _, err := e.Item(string(id), 5); !errors.Is(err, impl.ErrItemNotFound) {
		t.Fatalf("out of range item error = %v, want ErrItemNotFound", err)
	}
}

func TestStateRoundTripKeepsItemOutcomes(t *testing.T) {
	e := executorFixture(t)
	if err := e.RegisterHandler("op", func(it impl.Item) (string, error) { return "out-" + it.ID, nil }); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	id, err := e.Submit(diamondBatch())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if _, err := e.Execute(string(id)); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	data, err := e.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}

	restored := impl.NewBatchRequestExecutor()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	for idx := 0; idx < 4; idx++ {
		item, err := restored.Item(string(id), idx)
		if err != nil {
			t.Fatalf("restored Item(%d) failed: %v", idx, err)
		}
		if item.State != impl.ItemSucceeded || item.Output != "out-i"+fmt.Sprint(idx) {
			t.Fatalf("restored item %d = %+v", idx, item)
		}
	}
	plan, err := restored.Explain(string(id))
	if err != nil {
		t.Fatalf("restored Explain failed: %v", err)
	}
	if len(plan.Order) != 4 || plan.Order[0] != 0 || plan.Order[3] != 3 {
		t.Fatalf("restored plan order = %v, want 0..3", plan.Order)
	}

	if err := restored.ImportState([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	item, err := restored.Item(string(id), 0)
	if err != nil {
		t.Fatalf("Item after rejected snapshot failed: %v", err)
	}
	if item.State != impl.ItemSucceeded {
		t.Fatalf("item state after rejected snapshot = %q, want succeeded", item.State)
	}
}

func TestConcurrentSubmitReturnsUniqueIDs(t *testing.T) {
	e := executorFixture(t)

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	idCh := make(chan impl.BatchID, workers)
	for i := 0; i < workers; i++ {
		index := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := e.Submit(impl.Batch{
				Token: fmt.Sprintf("tok-%d", index),
				Items: []impl.Item{{ID: "i0", Op: "noop"}},
			})
			if err != nil {
				errCh <- err
				return
			}
			idCh <- id
		}()
	}
	wg.Wait()
	close(errCh)
	close(idCh)
	for err := range errCh {
		t.Fatalf("concurrent Submit failed: %v", err)
	}
	seen := make(map[impl.BatchID]bool)
	for id := range idCh {
		if id == "" {
			t.Fatalf("concurrent Submit returned an empty ID")
		}
		if seen[id] {
			t.Fatalf("duplicate batch ID %q", id)
		}
		seen[id] = true
	}
	if len(seen) != workers {
		t.Fatalf("unique batch IDs = %d, want %d", len(seen), workers)
	}
}
