package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch52-go-infra-sre-02"
)

func newLedger(t *testing.T) *impl.RunbookExecutionLedger {
	t.Helper()
	return impl.NewRunbookExecutionLedger(64)
}

func mustDefine(t *testing.T, l *impl.RunbookExecutionLedger, rb impl.Runbook) {
	t.Helper()
	if err := l.Define(rb); err != nil {
		t.Fatalf("Define(%q) failed: %v", rb.ID, err)
	}
}

func mustStart(t *testing.T, l *impl.RunbookExecutionLedger, rbID string) impl.Run {
	t.Helper()
	run, err := l.Start(rbID, nil)
	if err != nil {
		t.Fatalf("Start(%q) failed: %v", rbID, err)
	}
	if run.ID == "" {
		t.Fatalf("Start(%q) returned a run without an identifier", rbID)
	}
	return run
}

func mustStepStatus(t *testing.T, l *impl.RunbookExecutionLedger, runID, stepID string) string {
	t.Helper()
	st, err := l.StepState(runID, stepID)
	if err != nil {
		t.Fatalf("StepState(%q,%q) failed: %v", runID, stepID, err)
	}
	return st.Status
}

func mustRunState(t *testing.T, l *impl.RunbookExecutionLedger, runID string) string {
	t.Helper()
	s, err := l.RunState(runID)
	if err != nil {
		t.Fatalf("RunState(%q) failed: %v", runID, err)
	}
	return s
}

func linearRunbook() impl.Runbook {
	return impl.Runbook{ID: "deploy", Steps: []impl.Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"b"}},
	}}
}

func TestDefineRejectsInvalidDefinitions(t *testing.T) {
	l := newLedger(t)

	if err := l.Define(impl.Runbook{ID: "   "}); !errors.Is(err, impl.ErrInvalidRunbook) {
		t.Fatalf("blank runbook id error = %v, want ErrInvalidRunbook", err)
	}
	if err := l.Define(impl.Runbook{ID: "empty"}); !errors.Is(err, impl.ErrEmptyRunbook) {
		t.Fatalf("empty runbook error = %v, want ErrEmptyRunbook", err)
	}
	steps := make([]impl.Step, 0, 65)
	for i := 0; i < 65; i++ {
		steps = append(steps, impl.Step{ID: fmt.Sprintf("s%02d", i)})
	}
	if err := l.Define(impl.Runbook{ID: "huge", Steps: steps}); !errors.Is(err, impl.ErrTooManySteps) {
		t.Fatalf("oversized runbook error = %v, want ErrTooManySteps", err)
	}
	if err := l.Define(impl.Runbook{ID: "blank-step", Steps: []impl.Step{{ID: " "}}}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("blank step id error = %v, want ErrInvalidStep", err)
	}
	if got := l.Stats().Runbooks; got != 0 {
		t.Fatalf("Stats().Runbooks = %d after rejected definitions, want 0", got)
	}
}

func TestDefineRejectsDuplicateAndUnknownDependencies(t *testing.T) {
	l := newLedger(t)

	dup := impl.Runbook{ID: "dup", Steps: []impl.Step{{ID: "a"}, {ID: "a"}}}
	if err := l.Define(dup); !errors.Is(err, impl.ErrDuplicateStep) {
		t.Fatalf("duplicate step error = %v, want ErrDuplicateStep", err)
	}
	missing := impl.Runbook{ID: "missing", Steps: []impl.Step{{ID: "a", DependsOn: []string{"ghost"}}}}
	if err := l.Define(missing); !errors.Is(err, impl.ErrUnknownStep) {
		t.Fatalf("unknown dependency error = %v, want ErrUnknownStep", err)
	}
	if got := l.Stats().Runbooks; got != 0 {
		t.Fatalf("Stats().Runbooks = %d after rejected definitions, want 0", got)
	}
}

func TestDefineRejectsDependencyCycle(t *testing.T) {
	l := newLedger(t)

	cycle := impl.Runbook{ID: "cycle", Steps: []impl.Step{
		{ID: "a", DependsOn: []string{"b"}},
		{ID: "b", DependsOn: []string{"a"}},
	}}
	if err := l.Define(cycle); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("two node cycle error = %v, want ErrDependencyCycle", err)
	}
	self := impl.Runbook{ID: "self", Steps: []impl.Step{{ID: "a", DependsOn: []string{"a"}}}}
	if err := l.Define(self); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("self dependency error = %v, want ErrDependencyCycle", err)
	}
}

func TestStartRequiresDefinedRunbook(t *testing.T) {
	l := newLedger(t)

	if _, err := l.Start("ghost", nil); !errors.Is(err, impl.ErrUnknownRunbook) {
		t.Fatalf("Start for unknown runbook error = %v, want ErrUnknownRunbook", err)
	}
	if _, err := l.StepState("run-1", "a"); !errors.Is(err, impl.ErrUnknownRun) {
		t.Fatalf("StepState for unknown run error = %v, want ErrUnknownRun", err)
	}
	if _, err := l.RunState("run-1"); !errors.Is(err, impl.ErrUnknownRun) {
		t.Fatalf("RunState for unknown run error = %v, want ErrUnknownRun", err)
	}
}

func TestStartSeedsReadyPendingAndApprovalSteps(t *testing.T) {
	l := newLedger(t)
	rb := impl.Runbook{ID: "gated", Steps: []impl.Step{
		{ID: "fetch"},
		{ID: "build", DependsOn: []string{"fetch"}},
		{ID: "publish", NeedsApproval: true},
	}}
	mustDefine(t, l, rb)
	run := mustStart(t, l, "gated")

	if got := mustStepStatus(t, l, run.ID, "fetch"); got != impl.StepReady {
		t.Fatalf("fetch status = %q, want %q", got, impl.StepReady)
	}
	if got := mustStepStatus(t, l, run.ID, "build"); got != impl.StepPending {
		t.Fatalf("build status = %q, want %q", got, impl.StepPending)
	}
	if got := mustStepStatus(t, l, run.ID, "publish"); got != impl.StepAwaitingApproval {
		t.Fatalf("publish status = %q, want %q", got, impl.StepAwaitingApproval)
	}
	progress := l.Progress(run.ID)
	if len(progress) != 3 {
		t.Fatalf("Progress returned %d steps, want 3", len(progress))
	}
	for i, want := range []string{"fetch", "build", "publish"} {
		if progress[i].StepID != want {
			t.Fatalf("Progress[%d].StepID = %q, want %q", i, progress[i].StepID, want)
		}
	}
}

func TestCompletePromotesDependentStep(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, linearRunbook())
	run := mustStart(t, l, "deploy")

	if got := mustStepStatus(t, l, run.ID, "b"); got != impl.StepPending {
		t.Fatalf("b status before a completes = %q, want %q", got, impl.StepPending)
	}
	if err := l.Complete(run.ID, "a", "applied"); err != nil {
		t.Fatalf("Complete(a) failed: %v", err)
	}
	st, err := l.StepState(run.ID, "a")
	if err != nil {
		t.Fatalf("StepState(a) failed: %v", err)
	}
	if st.Status != impl.StepSucceeded || st.Result != "applied" {
		t.Fatalf("a state = %+v, want succeeded with result applied", st)
	}
	if got := mustStepStatus(t, l, run.ID, "b"); got != impl.StepReady {
		t.Fatalf("b status after a completes = %q, want %q", got, impl.StepReady)
	}
	if got := l.Stats().StepsSucceeded; got != 1 {
		t.Fatalf("Stats().StepsSucceeded = %d, want 1", got)
	}
}

func TestCompleteRejectsStepThatIsNotReady(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, linearRunbook())
	run := mustStart(t, l, "deploy")

	if err := l.Complete(run.ID, "b", "too early"); !errors.Is(err, impl.ErrStepNotReady) {
		t.Fatalf("Complete(b) error = %v, want ErrStepNotReady", err)
	}
	if got := mustStepStatus(t, l, run.ID, "b"); got != impl.StepPending {
		t.Fatalf("b status after rejected completion = %q, want %q", got, impl.StepPending)
	}
	if _, err := l.StepState(run.ID, "ghost"); !errors.Is(err, impl.ErrUnknownStep) {
		t.Fatalf("StepState(ghost) error = %v, want ErrUnknownStep", err)
	}
}

func TestApprovalGateBlocksUntilApproved(t *testing.T) {
	l := newLedger(t)
	rb := impl.Runbook{ID: "release", Steps: []impl.Step{
		{ID: "scan"},
		{ID: "promote", NeedsApproval: true},
	}}
	mustDefine(t, l, rb)
	run := mustStart(t, l, "release")

	if err := l.Complete(run.ID, "promote", "forced"); !errors.Is(err, impl.ErrStepNotReady) {
		t.Fatalf("Complete before approval error = %v, want ErrStepNotReady", err)
	}
	if err := l.Approve(run.ID, "promote", "alice"); err != nil {
		t.Fatalf("Approve(promote) failed: %v", err)
	}
	st, err := l.StepState(run.ID, "promote")
	if err != nil {
		t.Fatalf("StepState(promote) failed: %v", err)
	}
	if st.Status != impl.StepReady || st.ApprovedBy != "alice" {
		t.Fatalf("promote state after approval = %+v, want ready and approved by alice", st)
	}
	if err := l.Complete(run.ID, "promote", "done"); err != nil {
		t.Fatalf("Complete after approval failed: %v", err)
	}
	if got := l.Stats().Approvals; got != 1 {
		t.Fatalf("Stats().Approvals = %d, want 1", got)
	}
}

func TestApproveRejectsInvalidRequests(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, impl.Runbook{ID: "plain", Steps: []impl.Step{{ID: "a"}}})
	plainRun := mustStart(t, l, "plain")

	if err := l.Approve(plainRun.ID, "a", "alice"); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("Approve on an ungated step error = %v, want ErrInvalidTransition", err)
	}
	mustDefine(t, l, impl.Runbook{ID: "gated", Steps: []impl.Step{{ID: "p", NeedsApproval: true}}})
	gatedRun := mustStart(t, l, "gated")
	if err := l.Approve(gatedRun.ID, "p", "   "); !errors.Is(err, impl.ErrInvalidApprover) {
		t.Fatalf("blank approver error = %v, want ErrInvalidApprover", err)
	}
	if err := l.Approve("run-999", "p", "alice"); !errors.Is(err, impl.ErrUnknownRun) {
		t.Fatalf("Approve on unknown run error = %v, want ErrUnknownRun", err)
	}
}

func TestFailRollsBackSucceededSteps(t *testing.T) {
	l := newLedger(t)
	rb := impl.Runbook{ID: "release", Steps: []impl.Step{
		{ID: "a", HasRollback: true},
		{ID: "b", DependsOn: []string{"a"}, HasRollback: true},
		{ID: "c", DependsOn: []string{"b"}},
		{ID: "d", DependsOn: []string{"c"}, HasRollback: true},
	}}
	mustDefine(t, l, rb)
	run := mustStart(t, l, "release")
	for _, step := range []string{"a", "b", "c"} {
		if err := l.Complete(run.ID, step, "ok"); err != nil {
			t.Fatalf("Complete(%s) failed: %v", step, err)
		}
	}
	if got := mustStepStatus(t, l, run.ID, "d"); got != impl.StepReady {
		t.Fatalf("d status before failure = %q, want %q", got, impl.StepReady)
	}
	if err := l.Fail(run.ID, "d", "health probe never recovered"); err != nil {
		t.Fatalf("Fail(d) failed: %v", err)
	}
	if got := mustRunState(t, l, run.ID); got != impl.RunFailed {
		t.Fatalf("run state after failure = %q, want %q", got, impl.RunFailed)
	}
	if got := mustStepStatus(t, l, run.ID, "a"); got != impl.StepRolledBack {
		t.Fatalf("a status after rollback = %q, want %q", got, impl.StepRolledBack)
	}
	if got := mustStepStatus(t, l, run.ID, "b"); got != impl.StepRolledBack {
		t.Fatalf("b status after rollback = %q, want %q", got, impl.StepRolledBack)
	}
	if got := mustStepStatus(t, l, run.ID, "d"); got != impl.StepFailed {
		t.Fatalf("d status = %q, want %q", got, impl.StepFailed)
	}
	if got := l.Stats().FailedRuns; got != 1 {
		t.Fatalf("Stats().FailedRuns = %d, want 1", got)
	}
}

func TestCancelSkipsRemainingStepsAndStopsRun(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, linearRunbook())
	run := mustStart(t, l, "deploy")

	if err := l.Cancel(run.ID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if got := mustRunState(t, l, run.ID); got != impl.RunCancelled {
		t.Fatalf("run state after cancel = %q, want %q", got, impl.RunCancelled)
	}
	if got := mustStepStatus(t, l, run.ID, "a"); got != impl.StepSkipped {
		t.Fatalf("a status after cancel = %q, want %q", got, impl.StepSkipped)
	}
	if err := l.Cancel(run.ID); !errors.Is(err, impl.ErrRunFinished) {
		t.Fatalf("second Cancel error = %v, want ErrRunFinished", err)
	}
}

func TestRollbackOnActiveRunReturnsRolledBackStates(t *testing.T) {
	l := newLedger(t)
	rb := impl.Runbook{ID: "stage", Steps: []impl.Step{
		{ID: "a", HasRollback: true},
		{ID: "b", DependsOn: []string{"a"}, HasRollback: true},
		{ID: "c", DependsOn: []string{"b"}},
	}}
	mustDefine(t, l, rb)
	run := mustStart(t, l, "stage")
	if err := l.Complete(run.ID, "a", "ok"); err != nil {
		t.Fatalf("Complete(a) failed: %v", err)
	}
	if err := l.Complete(run.ID, "b", "ok"); err != nil {
		t.Fatalf("Complete(b) failed: %v", err)
	}
	states, err := l.Rollback(run.ID)
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if got := mustRunState(t, l, run.ID); got != impl.RunRolledBack {
		t.Fatalf("run state after rollback = %q, want %q", got, impl.RunRolledBack)
	}
	seen := map[string]string{}
	for _, st := range states {
		seen[st.StepID] = st.Status
	}
	for _, step := range []string{"a", "b"} {
		if seen[step] != impl.StepRolledBack {
			t.Fatalf("rollback state for %s = %q, want %q", step, seen[step], impl.StepRolledBack)
		}
	}
}

func TestSnapshotRestoreContinuesRun(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, linearRunbook())
	run := mustStart(t, l, "deploy")
	if err := l.Complete(run.ID, "a", "applied"); err != nil {
		t.Fatalf("Complete(a) failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRunbookExecutionLedger(64)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := mustStepStatus(t, restored, run.ID, "a"); got != impl.StepSucceeded {
		t.Fatalf("restored a status = %q, want %q", got, impl.StepSucceeded)
	}
	if got := mustStepStatus(t, restored, run.ID, "b"); got != impl.StepReady {
		t.Fatalf("restored b status = %q, want %q", got, impl.StepReady)
	}
	if err := restored.Complete(run.ID, "b", "done"); err != nil {
		t.Fatalf("Complete(b) after restore failed: %v", err)
	}
	if err := restored.Complete(run.ID, "c", "done"); err != nil {
		t.Fatalf("Complete(c) after restore failed: %v", err)
	}
	if got := mustRunState(t, restored, run.ID); got != impl.RunSucceeded {
		t.Fatalf("restored run state = %q, want %q", got, impl.RunSucceeded)
	}
	st := restored.Stats()
	if st.Runs != 1 || st.StepsSucceeded != 3 || st.CompletedRuns != 1 {
		t.Fatalf("restored Stats = %+v, want 1 run, 3 succeeded steps and 1 completed run", st)
	}
	if err := restored.Restore([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := mustStepStatus(t, restored, run.ID, "c"); got != impl.StepSucceeded {
		t.Fatalf("state after rejected Restore = %q, want %q", got, impl.StepSucceeded)
	}
}

func TestRunLimitRejectsExtraRuns(t *testing.T) {
	l := impl.NewRunbookExecutionLedger(2)
	mustDefine(t, l, linearRunbook())
	mustStart(t, l, "deploy")
	mustStart(t, l, "deploy")

	if _, err := l.Start("deploy", nil); !errors.Is(err, impl.ErrTooManyRuns) {
		t.Fatalf("third Start error = %v, want ErrTooManyRuns", err)
	}
	if got := l.Stats().Runs; got != 2 {
		t.Fatalf("Stats().Runs = %d, want 2", got)
	}
}

func TestConcurrentStartsAllocateDistinctRuns(t *testing.T) {
	l := newLedger(t)
	mustDefine(t, l, linearRunbook())

	const workers = 8
	var wg sync.WaitGroup
	ids := make(chan string, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run, err := l.Start("deploy", nil)
			if err != nil {
				errs <- err
				return
			}
			ids <- run.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Start failed: %v", err)
	}
	unique := map[string]bool{}
	for id := range ids {
		unique[id] = true
	}
	if len(unique) != workers {
		t.Fatalf("concurrent Start produced %d unique run ids, want %d", len(unique), workers)
	}
	if got := l.Stats().Runs; got != workers {
		t.Fatalf("Stats().Runs = %d, want %d", got, workers)
	}
}
