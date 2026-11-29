package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-app-server-05"
)

func sagaStep(n int) impl.Step {
	id := fmt.Sprintf("s%d", n)
	return impl.Step{ID: id, Action: "do-" + id, Compensate: "undo-" + id}
}

func sagaSteps(n int) []impl.Step {
	steps := make([]impl.Step, 0, n)
	for i := 1; i <= n; i++ {
		steps = append(steps, sagaStep(i))
	}
	return steps
}

func newSagaPlanner(t *testing.T) *impl.SagaCompensationPlanner {
	t.Helper()
	p := impl.NewSagaCompensationPlanner()
	if err := p.SetMaxSteps(8); err != nil {
		t.Fatalf("SetMaxSteps failed: %v", err)
	}
	return p
}

func defineSaga(t *testing.T, p *impl.SagaCompensationPlanner, id string, steps []impl.Step) {
	t.Helper()
	if err := p.Define(impl.Saga{ID: id, Steps: steps}); err != nil {
		t.Fatalf("Define(%s) failed: %v", id, err)
	}
}

func mustBegin(t *testing.T, p *impl.SagaCompensationPlanner, sagaID, bizKey string) impl.Instance {
	t.Helper()
	inst, err := p.Begin(sagaID, bizKey)
	if err != nil {
		t.Fatalf("Begin(%s, %s) failed: %v", sagaID, bizKey, err)
	}
	return inst
}

func completeStep(t *testing.T, p *impl.SagaCompensationPlanner, instID, stepID string) {
	t.Helper()
	if err := p.Complete(instID, stepID, "ok-"+stepID); err != nil {
		t.Fatalf("Complete(%s) failed: %v", stepID, err)
	}
}

func TestDefineValidatesSaga(t *testing.T) {
	p := impl.NewSagaCompensationPlanner()

	if err := p.Define(impl.Saga{ID: "  ", Steps: sagaSteps(1)}); !errors.Is(err, impl.ErrInvalidSaga) {
		t.Fatalf("blank saga id error = %v, want ErrInvalidSaga", err)
	}
	if err := p.Define(impl.Saga{ID: "order"}); !errors.Is(err, impl.ErrInvalidSaga) {
		t.Fatalf("empty steps error = %v, want ErrInvalidSaga", err)
	}
	if err := p.Define(impl.Saga{ID: "order", Steps: []impl.Step{{ID: "", Action: "a"}}}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("blank step id error = %v, want ErrInvalidStep", err)
	}
	dup := []impl.Step{{ID: "s1", Action: "a"}, {ID: "s1", Action: "b"}}
	if err := p.Define(impl.Saga{ID: "order", Steps: dup}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("duplicate step id error = %v, want ErrInvalidStep", err)
	}
	if err := p.Define(impl.Saga{ID: "order", Steps: sagaSteps(2)}); err != nil {
		t.Fatalf("Define valid saga failed: %v", err)
	}
	if err := p.Define(impl.Saga{ID: "order", Steps: sagaSteps(1)}); !errors.Is(err, impl.ErrSagaExists) {
		t.Fatalf("duplicate saga error = %v, want ErrSagaExists", err)
	}
}

func TestSetMaxStepsAndDefineLimit(t *testing.T) {
	p := newSagaPlanner(t)

	if err := p.SetMaxSteps(2); err != nil {
		t.Fatalf("SetMaxSteps(2) failed: %v", err)
	}
	if err := p.Define(impl.Saga{ID: "big", Steps: sagaSteps(3)}); !errors.Is(err, impl.ErrTooManySteps) {
		t.Fatalf("three steps under limit two error = %v, want ErrTooManySteps", err)
	}
	if err := p.Define(impl.Saga{ID: "small", Steps: sagaSteps(2)}); err != nil {
		t.Fatalf("two steps under limit two failed: %v", err)
	}
	if err := p.SetMaxSteps(0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero step limit error = %v, want ErrInvalidConfig", err)
	}
}

func TestBeginRequiresDefinedSagaAndBizKey(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))

	if _, err := p.Begin("missing", "biz-1"); !errors.Is(err, impl.ErrUnknownSaga) {
		t.Fatalf("begin unknown saga error = %v, want ErrUnknownSaga", err)
	}
	if _, err := p.Begin("order", "   "); !errors.Is(err, impl.ErrInvalidBizKey) {
		t.Fatalf("blank biz key error = %v, want ErrInvalidBizKey", err)
	}
}

func TestBeginCreatesRunningInstance(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))

	inst := mustBegin(t, p, "order", "biz-1")
	if inst.ID == "" || inst.SagaID != "order" || inst.BizKey != "biz-1" || inst.State != impl.StateRunning {
		t.Fatalf("instance = %+v, want a running order instance", inst)
	}
	if len(inst.Steps) != 2 || inst.Next != 0 {
		t.Fatalf("instance steps=%d next=%d, want 2 and 0", len(inst.Steps), inst.Next)
	}
	if inst.Steps[0].State != impl.StepPending || inst.Steps[0].StepID != "s1" {
		t.Fatalf("first step = %+v, want pending s1", inst.Steps[0])
	}
}

func TestCompleteRejectsOutOfOrderStep(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(3))
	inst := mustBegin(t, p, "order", "biz-1")

	if err := p.Complete(inst.ID, "s2", "ok"); !errors.Is(err, impl.ErrStepOutOfOrder) {
		t.Fatalf("out of order complete error = %v, want ErrStepOutOfOrder", err)
	}
}

func TestCompleteAllStepsCommits(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(3))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	completeStep(t, p, inst.ID, "s2")
	if state, _ := p.Status(inst.ID); state != impl.StateRunning {
		t.Fatalf("state after two of three = %q, want running", state)
	}
	completeStep(t, p, inst.ID, "s3")
	state, err := p.Status(inst.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state != impl.StateCommitted {
		t.Fatalf("state after all steps = %q, want committed", state)
	}
	if got := p.Stats().Completed; got != 1 {
		t.Fatalf("Stats().Completed = %d, want 1", got)
	}
}

func TestCompleteTwiceRejected(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	if err := p.Complete(inst.ID, "s1", "again"); !errors.Is(err, impl.ErrStepAlreadyDone) {
		t.Fatalf("duplicate complete error = %v, want ErrStepAlreadyDone", err)
	}
}

func TestFailMovesToCompensating(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(3))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	if err := p.Fail(inst.ID, "s2", "stock rejected"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	state, err := p.Status(inst.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state != impl.StateCompensating {
		t.Fatalf("state after Fail = %q, want compensating", state)
	}
	if got := p.Stats().Failed; got != 1 {
		t.Fatalf("Stats().Failed = %d, want 1", got)
	}
}

func TestCompensatePlansReverseOrder(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(4))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	completeStep(t, p, inst.ID, "s2")
	completeStep(t, p, inst.ID, "s3")
	if err := p.Fail(inst.ID, "s4", "payment declined"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	actions, err := p.Compensate(inst.ID)
	if err != nil {
		t.Fatalf("Compensate failed: %v", err)
	}
	if len(actions) != 3 {
		t.Fatalf("actions len = %d, want 3", len(actions))
	}
	want := []string{"s3", "s2", "s1"}
	for i, action := range actions {
		if action.StepID != want[i] {
			t.Fatalf("action[%d] step = %s, want %s", i, action.StepID, want[i])
		}
		if action.State != impl.ActionPending {
			t.Fatalf("action[%d] state = %s, want pending", i, action.State)
		}
	}
}

func TestCompensateBeforeFailureRejected(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))
	inst := mustBegin(t, p, "order", "biz-1")
	completeStep(t, p, inst.ID, "s1")

	if _, err := p.Compensate(inst.ID); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("compensate while running error = %v, want ErrInvalidState", err)
	}
}

func TestConfirmCompensationCompletesInstance(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(3))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	completeStep(t, p, inst.ID, "s2")
	if err := p.Fail(inst.ID, "s3", "boom"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if _, err := p.Compensate(inst.ID); err != nil {
		t.Fatalf("Compensate failed: %v", err)
	}
	if err := p.Confirm(inst.ID, "s3"); !errors.Is(err, impl.ErrNoAction) {
		t.Fatalf("confirm missing action error = %v, want ErrNoAction", err)
	}
	if err := p.Confirm(inst.ID, "s2"); err != nil {
		t.Fatalf("Confirm(s2) failed: %v", err)
	}
	if state, _ := p.Status(inst.ID); state != impl.StateCompensating {
		t.Fatalf("state after one action = %q, want compensating", state)
	}
	if err := p.Confirm(inst.ID, "s1"); err != nil {
		t.Fatalf("Confirm(s1) failed: %v", err)
	}
	state, err := p.Status(inst.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state != impl.StateCompensated {
		t.Fatalf("state after all actions = %q, want compensated", state)
	}
	actions, err := p.Actions(inst.ID)
	if err != nil {
		t.Fatalf("Actions failed: %v", err)
	}
	for _, action := range actions {
		if action.State != impl.ActionDone {
			t.Fatalf("action %s state = %s, want done", action.StepID, action.State)
		}
	}
}

func TestFailCompensationMarksRetryWithoutBlockingOthers(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(3))
	inst := mustBegin(t, p, "order", "biz-1")

	completeStep(t, p, inst.ID, "s1")
	completeStep(t, p, inst.ID, "s2")
	if err := p.Fail(inst.ID, "s3", "boom"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if _, err := p.Compensate(inst.ID); err != nil {
		t.Fatalf("Compensate failed: %v", err)
	}
	if err := p.FailCompensation(inst.ID, "s2", "network"); err != nil {
		t.Fatalf("FailCompensation failed: %v", err)
	}
	actions, err := p.Actions(inst.ID)
	if err != nil {
		t.Fatalf("Actions failed: %v", err)
	}
	if len(actions) != 2 || actions[0].StepID != "s2" || actions[0].State != impl.ActionRetry {
		t.Fatalf("actions after failure = %+v, want s2 in retry", actions)
	}
	if err := p.Confirm(inst.ID, "s1"); err != nil {
		t.Fatalf("Confirm(s1) failed: %v", err)
	}
	if state, _ := p.Status(inst.ID); state != impl.StateCompensating {
		t.Fatalf("state while retry outstanding = %q, want compensating", state)
	}
	if err := p.Confirm(inst.ID, "s2"); err != nil {
		t.Fatalf("Confirm(s2) retry failed: %v", err)
	}
	if state, _ := p.Status(inst.ID); state != impl.StateCompensated {
		t.Fatalf("state after retry confirmed = %q, want compensated", state)
	}
	if got := p.Stats().Retries; got != 1 {
		t.Fatalf("Stats().Retries = %d, want 1", got)
	}
}

func TestStatusAndRecoverByBizKey(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))
	inst := mustBegin(t, p, "order", "biz-1")

	if _, err := p.Status("inst-missing"); !errors.Is(err, impl.ErrInstanceNotFound) {
		t.Fatalf("status unknown error = %v, want ErrInstanceNotFound", err)
	}
	found, ok := p.Recover("biz-1")
	if !ok || found.ID != inst.ID || found.SagaID != "order" {
		t.Fatalf("Recover(biz-1) = %+v ok=%v, want instance %s", found, ok, inst.ID)
	}
	if _, ok := p.Recover("biz-missing"); ok {
		t.Fatal("Recover returned true for an unknown business key")
	}
}

func TestStatsCountsCompletionAndCompensation(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(2))

	done := mustBegin(t, p, "order", "biz-done")
	completeStep(t, p, done.ID, "s1")
	completeStep(t, p, done.ID, "s2")

	rolled := mustBegin(t, p, "order", "biz-rolled")
	completeStep(t, p, rolled.ID, "s1")
	if err := p.Fail(rolled.ID, "s2", "boom"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if _, err := p.Compensate(rolled.ID); err != nil {
		t.Fatalf("Compensate failed: %v", err)
	}
	if err := p.Confirm(rolled.ID, "s1"); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}

	stats := p.Stats()
	if stats.Sagas != 1 || stats.Instances != 2 {
		t.Fatalf("stats = %+v, want sagas=1 instances=2", stats)
	}
	if stats.Completed != 1 || stats.Failed != 1 || stats.Compensations != 1 {
		t.Fatalf("stats = %+v, want completed=1 failed=1 compensations=1", stats)
	}
}

func TestSnapshotRestorePreservesProgress(t *testing.T) {
	p := newSagaPlanner(t)
	defineSaga(t, p, "order", sagaSteps(4))
	inst := mustBegin(t, p, "order", "biz-1")
	completeStep(t, p, inst.ID, "s1")
	completeStep(t, p, inst.ID, "s2")

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewSagaCompensationPlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.Status(inst.ID)
	if err != nil || state != impl.StateRunning {
		t.Fatalf("restored state = %q err=%v, want running", state, err)
	}
	completeStep(t, restored, inst.ID, "s3")
	completeStep(t, restored, inst.ID, "s4")
	if state, _ := restored.Status(inst.ID); state != impl.StateCommitted {
		t.Fatalf("restored state after completion = %q, want committed", state)
	}
	if found, ok := restored.Recover("biz-1"); !ok || found.ID != inst.ID {
		t.Fatalf("Recover after Restore = %+v ok=%v, want %s", found, ok, inst.ID)
	}
}
