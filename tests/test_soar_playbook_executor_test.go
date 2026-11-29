package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other-05"
)

var soarBase = time.Date(2026, 7, 20, 11, 0, 0, 0, time.UTC)

func soarConfig() impl.ExecutorConfig {
	return impl.ExecutorConfig{MaxStepsPerPlaybook: 6, MaxRunsPerTenant: 8}
}

func containPlaybook() impl.Playbook {
	return impl.Playbook{Name: "contain", Steps: []impl.StepDef{
		{Name: "isolate", Compensable: true},
		{Name: "disable-user", DependsOn: []string{"isolate"}, Compensable: true},
		{Name: "notify", DependsOn: []string{"disable-user"}},
	}}
}

func approvalPlaybook() impl.Playbook {
	return impl.Playbook{Name: "approve-block", Steps: []impl.StepDef{
		{Name: "collect", Compensable: true},
		{Name: "block", DependsOn: []string{"collect"}, NeedsApproval: true, ApprovalTTL: 10 * time.Minute},
	}}
}

func failingPlaybook() impl.Playbook {
	return impl.Playbook{Name: "escalate", Steps: []impl.StepDef{
		{Name: "isolate", Compensable: true},
		{Name: "disable-user", DependsOn: []string{"isolate"}, Compensable: true},
		{Name: "wipe", DependsOn: []string{"disable-user"}, Failures: 5},
	}}
}

func newExecutor(t *testing.T) *impl.SoarPlaybookExecutor {
	t.Helper()
	ex := impl.NewSoarPlaybookExecutor(soarConfig())
	ex.SetNow(soarBase)
	if err := ex.Load("acme", containPlaybook()); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	return ex
}

func loadPlaybook(t *testing.T, ex *impl.SoarPlaybookExecutor, pb impl.Playbook) {
	t.Helper()
	if err := ex.Load("acme", pb); err != nil {
		t.Fatalf("Load(%q) returned error: %v", pb.Name, err)
	}
}

func startRun(t *testing.T, ex *impl.SoarPlaybookExecutor, incident, playbook string) impl.Run {
	t.Helper()
	run, err := ex.Start("acme", incident, playbook)
	if err != nil {
		t.Fatalf("Start(%q, %q) returned error: %v", incident, playbook, err)
	}
	if run.ID == "" {
		t.Fatalf("Start returned an empty run id")
	}
	return run
}

func runStep(t *testing.T, ex *impl.SoarPlaybookExecutor, runID, step string) impl.Outcome {
	t.Helper()
	out, err := ex.Step(runID, step)
	if err != nil {
		t.Fatalf("Step(%q, %q) returned error: %v", runID, step, err)
	}
	return out
}

func runState(t *testing.T, ex *impl.SoarPlaybookExecutor, runID string) impl.State {
	t.Helper()
	st, err := ex.Status(runID)
	if err != nil {
		t.Fatalf("Status(%q) returned error: %v", runID, err)
	}
	return st
}

func TestLoadRejectsDuplicateSteps(t *testing.T) {
	ex := impl.NewSoarPlaybookExecutor(soarConfig())
	ex.SetNow(soarBase)
	dup := impl.Playbook{Name: "dup", Steps: []impl.StepDef{{Name: "scan"}, {Name: "scan"}}}
	if err := ex.Load("acme", dup); !errors.Is(err, impl.ErrDuplicateStep) {
		t.Fatalf("duplicate step: got %v, want ErrDuplicateStep", err)
	}
	nameless := impl.Playbook{Name: " ", Steps: []impl.StepDef{{Name: "scan"}}}
	if err := ex.Load("acme", nameless); !errors.Is(err, impl.ErrInvalidPlaybook) {
		t.Fatalf("blank playbook name: got %v, want ErrInvalidPlaybook", err)
	}
	empty := impl.Playbook{Name: "empty"}
	if err := ex.Load("acme", empty); !errors.Is(err, impl.ErrInvalidPlaybook) {
		t.Fatalf("empty playbook: got %v, want ErrInvalidPlaybook", err)
	}
	if err := ex.Load("", containPlaybook()); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	negative := impl.Playbook{Name: "negative", Steps: []impl.StepDef{{Name: "scan", Failures: -1}}}
	if err := ex.Load("acme", negative); !errors.Is(err, impl.ErrInvalidPlaybook) {
		t.Fatalf("negative failure count: got %v, want ErrInvalidPlaybook", err)
	}
	noGate := impl.Playbook{Name: "nogate", Steps: []impl.StepDef{{Name: "scan", NeedsApproval: true}}}
	if err := ex.Load("acme", noGate); !errors.Is(err, impl.ErrInvalidPlaybook) {
		t.Fatalf("approval step without ttl: got %v, want ErrInvalidPlaybook", err)
	}
}

func TestLoadRejectsUnknownDependency(t *testing.T) {
	ex := impl.NewSoarPlaybookExecutor(impl.ExecutorConfig{MaxStepsPerPlaybook: 4, MaxRunsPerTenant: 2})
	ex.SetNow(soarBase)
	dangling := impl.Playbook{Name: "dangling", Steps: []impl.StepDef{{Name: "scan", DependsOn: []string{"ghost"}}}}
	if err := ex.Load("acme", dangling); !errors.Is(err, impl.ErrUnknownDependency) {
		t.Fatalf("unknown dependency: got %v, want ErrUnknownDependency", err)
	}
	big := impl.Playbook{Name: "big", Steps: []impl.StepDef{
		{Name: "s1"}, {Name: "s2"}, {Name: "s3"}, {Name: "s4"}, {Name: "s5"},
	}}
	if err := ex.Load("acme", big); !errors.Is(err, impl.ErrPlaybookTooLarge) {
		t.Fatalf("oversized playbook: got %v, want ErrPlaybookTooLarge", err)
	}
}

func TestLoadRejectsCycle(t *testing.T) {
	ex := impl.NewSoarPlaybookExecutor(soarConfig())
	ex.SetNow(soarBase)
	cycle := impl.Playbook{Name: "cycle", Steps: []impl.StepDef{
		{Name: "a", DependsOn: []string{"b"}},
		{Name: "b", DependsOn: []string{"a"}},
	}}
	if err := ex.Load("acme", cycle); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("two node cycle: got %v, want ErrDependencyCycle", err)
	}
	self := impl.Playbook{Name: "self", Steps: []impl.StepDef{{Name: "a", DependsOn: []string{"a"}}}}
	if err := ex.Load("acme", self); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("self dependency: got %v, want ErrDependencyCycle", err)
	}
}

func TestStartRejectsUnknownPlaybook(t *testing.T) {
	ex := newExecutor(t)
	if _, err := ex.Start("acme", "inc-1", "ghost"); !errors.Is(err, impl.ErrUnknownPlaybook) {
		t.Fatalf("unknown playbook: got %v, want ErrUnknownPlaybook", err)
	}
	if _, err := ex.Start("acme", " ", "contain"); !errors.Is(err, impl.ErrInvalidRun) {
		t.Fatalf("blank incident: got %v, want ErrInvalidRun", err)
	}
	if _, err := ex.Start(" ", "inc-1", "contain"); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	run := startRun(t, ex, "inc-1", "contain")
	if run.Phase != impl.PhaseRunning {
		t.Fatalf("fresh run phase = %q, want %q", run.Phase, impl.PhaseRunning)
	}
	if run.Tenant != "acme" || run.Incident != "inc-1" || run.Playbook != "contain" {
		t.Fatalf("run envelope = %+v", run)
	}
	quotaEx := impl.NewSoarPlaybookExecutor(impl.ExecutorConfig{MaxStepsPerPlaybook: 6, MaxRunsPerTenant: 1})
	quotaEx.SetNow(soarBase)
	loadPlaybook(t, quotaEx, containPlaybook())
	startRun(t, quotaEx, "inc-1", "contain")
	if _, err := quotaEx.Start("acme", "inc-2", "contain"); !errors.Is(err, impl.ErrRunQuota) {
		t.Fatalf("second run: got %v, want ErrRunQuota", err)
	}
}

func TestStepRejectsUnknownStep(t *testing.T) {
	ex := newExecutor(t)
	run := startRun(t, ex, "inc-1", "contain")
	if _, err := ex.Step("run-999", "isolate"); !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("unknown run: got %v, want ErrRunNotFound", err)
	}
	if _, err := ex.Step(run.ID, "ghost"); !errors.Is(err, impl.ErrUnknownStep) {
		t.Fatalf("unknown step: got %v, want ErrUnknownStep", err)
	}
	if _, err := ex.Status("run-999"); !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("status of unknown run: got %v, want ErrRunNotFound", err)
	}
}

func TestStepRequiresDependenciesDone(t *testing.T) {
	ex := newExecutor(t)
	run := startRun(t, ex, "inc-1", "contain")
	if _, err := ex.Step(run.ID, "disable-user"); !errors.Is(err, impl.ErrDependencyPending) {
		t.Fatalf("step before dependency: got %v, want ErrDependencyPending", err)
	}
	first := runStep(t, ex, run.ID, "isolate")
	if !first.Applied || first.Status != impl.StepDone || first.RunPhase != impl.PhaseRunning {
		t.Fatalf("isolate outcome = %+v, want applied done while running", first)
	}
	second := runStep(t, ex, run.ID, "disable-user")
	if !second.Applied || second.Status != impl.StepDone {
		t.Fatalf("disable-user outcome = %+v, want applied done", second)
	}
	state := runState(t, ex, run.ID)
	if state.Steps[0].Status != impl.StepDone || state.Steps[1].Status != impl.StepDone {
		t.Fatalf("step states = %+v, want first two done", state.Steps)
	}
}

func TestStepCompletesOnceAndIsIdempotent(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, impl.Playbook{Name: "single", Steps: []impl.StepDef{{Name: "only"}}})
	run := startRun(t, ex, "inc-1", "single")
	first := runStep(t, ex, run.ID, "only")
	if !first.Applied || first.Status != impl.StepDone || first.Attempts != 1 || first.RunPhase != impl.PhaseDone {
		t.Fatalf("first outcome = %+v, want applied done with one attempt", first)
	}
	second := runStep(t, ex, run.ID, "only")
	if second.Applied {
		t.Fatalf("second outcome re-applied the step: %+v", second)
	}
	if second.Status != impl.StepDone || second.Attempts != 1 {
		t.Fatalf("second outcome = %+v, want done with one attempt", second)
	}
	state := runState(t, ex, run.ID)
	if state.Phase != impl.PhaseDone || state.Steps[0].Attempts != 1 {
		t.Fatalf("state = %+v, want done phase and one attempt", state)
	}
}

func TestApprovalGateHoldsStep(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, approvalPlaybook())
	run := startRun(t, ex, "inc-1", "approve-block")
	runStep(t, ex, run.ID, "collect")
	out := runStep(t, ex, run.ID, "block")
	if out.Applied || out.Status != impl.StepAwaiting || out.RunPhase != impl.PhaseAwaitingApproval {
		t.Fatalf("approval outcome = %+v, want awaiting without apply", out)
	}
	state := runState(t, ex, run.ID)
	if state.Phase != impl.PhaseAwaitingApproval || state.Steps[1].Status != impl.StepAwaiting {
		t.Fatalf("state = %+v, want awaiting approval on block", state)
	}
	again := runStep(t, ex, run.ID, "block")
	if again.Applied || again.Status != impl.StepAwaiting {
		t.Fatalf("second gate call = %+v, want still awaiting", again)
	}
}

func TestApproveAppliesStep(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, approvalPlaybook())
	run := startRun(t, ex, "inc-1", "approve-block")
	runStep(t, ex, run.ID, "collect")
	runStep(t, ex, run.ID, "block")
	if _, err := ex.Approve(run.ID, "collect", "alice"); !errors.Is(err, impl.ErrNotAwaiting) {
		t.Fatalf("approve completed step: got %v, want ErrNotAwaiting", err)
	}
	if _, err := ex.Approve(run.ID, "block", " "); !errors.Is(err, impl.ErrInvalidApprover) {
		t.Fatalf("blank approver: got %v, want ErrInvalidApprover", err)
	}
	out, err := ex.Approve(run.ID, "block", "alice")
	if err != nil {
		t.Fatalf("Approve returned error: %v", err)
	}
	if !out.Applied || out.Status != impl.StepDone || out.RunPhase != impl.PhaseDone {
		t.Fatalf("approve outcome = %+v, want applied done", out)
	}
	state := runState(t, ex, run.ID)
	if state.Steps[1].Approver != "alice" || state.Steps[1].Status != impl.StepDone {
		t.Fatalf("block state = %+v, want done by alice", state.Steps[1])
	}
	if _, err := ex.Approve(run.ID, "block", "bob"); !errors.Is(err, impl.ErrNotAwaiting) {
		t.Fatalf("second approve: got %v, want ErrNotAwaiting", err)
	}
}

func TestRejectFailsRun(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, approvalPlaybook())
	run := startRun(t, ex, "inc-1", "approve-block")
	runStep(t, ex, run.ID, "collect")
	runStep(t, ex, run.ID, "block")
	if _, err := ex.Reject(run.ID, "block", " "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("reject without reason: got %v, want ErrInvalidReason", err)
	}
	out, err := ex.Reject(run.ID, "block", "change window not approved")
	if err != nil {
		t.Fatalf("Reject returned error: %v", err)
	}
	if out.Status != impl.StepRejected || out.Applied || out.RunPhase != impl.PhaseFailed {
		t.Fatalf("reject outcome = %+v, want rejected step in failed run", out)
	}
	state := runState(t, ex, run.ID)
	if state.Phase != impl.PhaseFailed || state.Steps[1].Status != impl.StepRejected {
		t.Fatalf("state = %+v, want failed run with rejected block", state)
	}
	if state.Steps[1].RejectWhy != "change window not approved" {
		t.Fatalf("reject reason = %q", state.Steps[1].RejectWhy)
	}
}

func TestRetryOnlyFailedSteps(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, impl.Playbook{Name: "flaky", Steps: []impl.StepDef{{Name: "scan", Failures: 1}}})
	run := startRun(t, ex, "inc-1", "flaky")
	failed := runStep(t, ex, run.ID, "scan")
	if failed.Applied || failed.Status != impl.StepFailed || failed.Attempts != 1 || failed.RunPhase != impl.PhaseFailed {
		t.Fatalf("failing attempt = %+v, want failed on first attempt", failed)
	}
	out, err := ex.Retry(run.ID, "scan")
	if err != nil {
		t.Fatalf("Retry returned error: %v", err)
	}
	if !out.Applied || out.Status != impl.StepDone || out.Attempts != 2 || out.RunPhase != impl.PhaseDone {
		t.Fatalf("retry outcome = %+v, want applied done on second attempt", out)
	}
	if _, err := ex.Retry(run.ID, "scan"); !errors.Is(err, impl.ErrNotRetryable) {
		t.Fatalf("retry completed step: got %v, want ErrNotRetryable", err)
	}
	other := startRun(t, ex, "inc-2", "flaky")
	if _, err := ex.Retry(other.ID, "scan"); !errors.Is(err, impl.ErrNotRetryable) {
		t.Fatalf("retry pending step: got %v, want ErrNotRetryable", err)
	}
}

func TestCompensateReversesCompletedSteps(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, failingPlaybook())
	run := startRun(t, ex, "inc-1", "escalate")
	runStep(t, ex, run.ID, "isolate")
	runStep(t, ex, run.ID, "disable-user")
	failed := runStep(t, ex, run.ID, "wipe")
	if failed.Status != impl.StepFailed || failed.RunPhase != impl.PhaseFailed {
		t.Fatalf("wipe outcome = %+v, want failed run", failed)
	}
	state, err := ex.Compensate(run.ID, "containment failed")
	if err != nil {
		t.Fatalf("Compensate returned error: %v", err)
	}
	if state.Phase != impl.PhaseCompensated {
		t.Fatalf("phase after compensation = %q, want %q", state.Phase, impl.PhaseCompensated)
	}
	if len(state.Compensated) != 2 || state.Compensated[0] != "disable-user" || state.Compensated[1] != "isolate" {
		t.Fatalf("compensated order = %v, want [disable-user isolate]", state.Compensated)
	}
	if len(state.Uncompensated) != 1 || state.Uncompensated[0] != "wipe" {
		t.Fatalf("uncompensated = %v, want [wipe]", state.Uncompensated)
	}
	if state.Steps[0].Status != impl.StepCompensated || state.Steps[1].Status != impl.StepCompensated || state.Steps[2].Status != impl.StepFailed {
		t.Fatalf("step states = %+v, want two compensated and one failed", state.Steps)
	}
	summary, err := ex.Report(run.ID)
	if err != nil {
		t.Fatalf("Report returned error: %v", err)
	}
	if len(summary.Completed) != 0 {
		t.Fatalf("completed = %v, want empty after compensation", summary.Completed)
	}
	if len(summary.Failed) != 1 || summary.Failed[0] != "wipe" {
		t.Fatalf("failed = %v, want [wipe]", summary.Failed)
	}
	if len(summary.Compensated) != 2 || summary.Compensated[0] != "disable-user" {
		t.Fatalf("summary compensated = %v", summary.Compensated)
	}
	if len(summary.Uncompensated) != 1 || summary.Uncompensated[0] != "wipe" {
		t.Fatalf("summary uncompensated = %v", summary.Uncompensated)
	}
}

func TestCompensateRequiresFailedRun(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, failingPlaybook())
	run := startRun(t, ex, "inc-1", "escalate")
	if _, err := ex.Compensate(run.ID, "boom"); !errors.Is(err, impl.ErrNotFailed) {
		t.Fatalf("compensate running run: got %v, want ErrNotFailed", err)
	}
	runStep(t, ex, run.ID, "isolate")
	runStep(t, ex, run.ID, "disable-user")
	runStep(t, ex, run.ID, "wipe")
	if _, err := ex.Compensate(run.ID, " "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("compensate without reason: got %v, want ErrInvalidReason", err)
	}
	if _, err := ex.Compensate(run.ID, "boom"); err != nil {
		t.Fatalf("Compensate returned error: %v", err)
	}
	if _, err := ex.Compensate(run.ID, "again"); !errors.Is(err, impl.ErrNotFailed) {
		t.Fatalf("second compensate: got %v, want ErrNotFailed", err)
	}
}

func TestResumeRejectsSettledRuns(t *testing.T) {
	ex := newExecutor(t)
	loadPlaybook(t, ex, failingPlaybook())
	run := startRun(t, ex, "inc-1", "escalate")
	if _, err := ex.Resume(run.ID); !errors.Is(err, impl.ErrNotResumable) {
		t.Fatalf("resume running run: got %v, want ErrNotResumable", err)
	}
	if _, err := ex.Resume("run-999"); !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("resume unknown run: got %v, want ErrRunNotFound", err)
	}
	runStep(t, ex, run.ID, "isolate")
	runStep(t, ex, run.ID, "disable-user")
	runStep(t, ex, run.ID, "wipe")
	if _, err := ex.Compensate(run.ID, "boom"); err != nil {
		t.Fatalf("Compensate returned error: %v", err)
	}
	if _, err := ex.Resume(run.ID); !errors.Is(err, impl.ErrNotResumable) {
		t.Fatalf("resume compensated run: got %v, want ErrNotResumable", err)
	}
}

func TestSnapshotRestorePreservesRuns(t *testing.T) {
	ex := newExecutor(t)
	run := startRun(t, ex, "inc-1", "contain")
	runStep(t, ex, run.ID, "isolate")
	snap, err := ex.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	restored := impl.NewSoarPlaybookExecutor(soarConfig())
	restored.SetNow(soarBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore returned error: %v", err)
	}
	state := runState(t, restored, run.ID)
	if state.Phase != impl.PhaseRunning || len(state.Steps) != 3 {
		t.Fatalf("restored state = %+v, want running with three steps", state)
	}
	if state.Steps[0].Status != impl.StepDone {
		t.Fatalf("restored isolate status = %q, want done", state.Steps[0].Status)
	}
	out := runStep(t, restored, run.ID, "disable-user")
	if !out.Applied || out.Status != impl.StepDone {
		t.Fatalf("step after restore = %+v, want applied done", out)
	}
	if err := restored.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore: got %v, want ErrBadSnapshot", err)
	}
	state = runState(t, restored, run.ID)
	if state.Steps[1].Status != impl.StepDone {
		t.Fatalf("state was damaged by a rejected restore: %+v", state.Steps)
	}
}
