package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys-02"
)

var p2Now = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func p2Planner(t *testing.T) *impl.SnapshotQuiescePlanner {
	t.Helper()
	p := impl.NewSnapshotQuiescePlanner(impl.PlannerConfig{MaxTargets: 8, PointTTL: time.Hour})
	p.SetNow(p2Now)
	return p
}

func p2Targets() []impl.Target {
	return []impl.Target{
		{Path: "/", Timeout: time.Second},
		{Path: "/var", Parent: "/", Timeout: time.Second},
		{Path: "/var/lib", Parent: "/var", Timeout: time.Second},
	}
}

func TestPlanRejectsDuplicateTargets(t *testing.T) {
	p := p2Planner(t)

	_, err := p.Plan([]impl.Target{
		{Path: "/data", Timeout: time.Second},
		{Path: "/data", Timeout: time.Second},
	})
	if !errors.Is(err, impl.ErrDuplicateTarget) {
		t.Fatalf("duplicate target error = %v, want ErrDuplicateTarget", err)
	}
}

func TestPlanRejectsUnknownParent(t *testing.T) {
	p := p2Planner(t)

	_, err := p.Plan([]impl.Target{
		{Path: "/data", Timeout: time.Second},
		{Path: "/data/sub", Parent: "/absent", Timeout: time.Second},
	})
	if !errors.Is(err, impl.ErrUnknownParent) {
		t.Fatalf("unknown parent error = %v, want ErrUnknownParent", err)
	}
}

func TestPlanRejectsDependencyCycle(t *testing.T) {
	p := p2Planner(t)

	_, err := p.Plan([]impl.Target{
		{Path: "/a", Parent: "/b", Timeout: time.Second},
		{Path: "/b", Parent: "/a", Timeout: time.Second},
	})
	if !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("cycle error = %v, want ErrCycle", err)
	}
}

func TestPlanOrdersParentsBeforeChildren(t *testing.T) {
	p := p2Planner(t)

	order, err := p.Plan([]impl.Target{
		{Path: "/var/lib", Parent: "/var", Timeout: time.Second},
		{Path: "/", Timeout: time.Second},
		{Path: "/var", Parent: "/", Timeout: time.Second},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	want := []string{"/", "/var", "/var/lib"}
	if len(order.Paths) != len(want) {
		t.Fatalf("plan order = %v, want %v", order.Paths, want)
	}
	for i := range want {
		if order.Paths[i] != want[i] {
			t.Fatalf("plan order = %v, want %v", order.Paths, want)
		}
	}
	if order.Plan.ID == "" {
		t.Fatalf("plan has no identity: %+v", order.Plan)
	}
}

func TestPlanRejectsTooManyTargets(t *testing.T) {
	p := impl.NewSnapshotQuiescePlanner(impl.PlannerConfig{MaxTargets: 2, PointTTL: time.Hour})
	p.SetNow(p2Now)

	_, err := p.Plan([]impl.Target{
		{Path: "/a", Timeout: time.Second},
		{Path: "/b", Timeout: time.Second},
		{Path: "/c", Timeout: time.Second},
	})
	if !errors.Is(err, impl.ErrTooManyTargets) {
		t.Fatalf("over-cap plan error = %v, want ErrTooManyTargets", err)
	}
}

func TestQuiesceFreezesInOrderAndReportsState(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	progress, err := p.Quiesce(order.Plan)
	if err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}
	if progress.Phase != impl.PhaseQuiesced {
		t.Fatalf("progress phase = %q, want %q", progress.Phase, impl.PhaseQuiesced)
	}
	want := []string{"/", "/var", "/var/lib"}
	if len(progress.Frozen) != len(want) {
		t.Fatalf("frozen = %v, want %v", progress.Frozen, want)
	}
	for i := range want {
		if progress.Frozen[i] != want[i] {
			t.Fatalf("frozen = %v, want %v", progress.Frozen, want)
		}
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseQuiesced || len(state.Frozen) != 3 {
		t.Fatalf("state = %+v, want quiesced with 3 frozen mounts", state)
	}
}

func TestQuiesceFailureRollsBackFrozenTargets(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan([]impl.Target{
		{Path: "/", Timeout: time.Second},
		{Path: "/var", Parent: "/", Timeout: time.Second, FailFreeze: true},
		{Path: "/var/lib", Parent: "/var", Timeout: time.Second},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	if _, err := p.Quiesce(order.Plan); !errors.Is(err, impl.ErrFreezeFailed) {
		t.Fatalf("Quiesce error = %v, want ErrFreezeFailed", err)
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseFailed {
		t.Fatalf("state phase = %q, want %q", state.Phase, impl.PhaseFailed)
	}
	if len(state.Frozen) != 0 {
		t.Fatalf("failed round left %v frozen, want none", state.Frozen)
	}
}

func TestQuiesceTimesOutSlowTarget(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan([]impl.Target{
		{Path: "/slow", Timeout: time.Second, Cost: 2 * time.Second},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	if _, err := p.Quiesce(order.Plan); !errors.Is(err, impl.ErrFreezeTimeout) {
		t.Fatalf("Quiesce error = %v, want ErrFreezeTimeout", err)
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseFailed || len(state.Frozen) != 0 {
		t.Fatalf("state after timeout = %+v, want failed with nothing frozen", state)
	}
}

func TestFlushRequiresQuiescedPlan(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	if _, err := p.Flush(order.Plan); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Flush before Quiesce error = %v, want ErrInvalidState", err)
	}
}

func TestFlushReportsFlushedTargets(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}

	progress, err := p.Flush(order.Plan)
	if err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if progress.Phase != impl.PhaseFlushed || len(progress.Flushed) != 3 {
		t.Fatalf("flush progress = %+v, want flushed phase with 3 targets", progress)
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseFlushed {
		t.Fatalf("state phase = %q, want %q", state.Phase, impl.PhaseFlushed)
	}
}

func TestCaptureBindsTagAndTargets(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}
	if _, err := p.Flush(order.Plan); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	point, err := p.Capture(order.Plan, "nightly")
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if point.Tag != "nightly" || point.PlanID != order.Plan.ID || len(point.Targets) != 3 {
		t.Fatalf("point = %+v, want tag nightly bound to 3 targets", point)
	}
	if !point.CreatedAt.Equal(p2Now) {
		t.Fatalf("point CreatedAt = %v, want %v", point.CreatedAt, p2Now)
	}
	if !point.ExpiresAt.Equal(p2Now.Add(time.Hour)) {
		t.Fatalf("point ExpiresAt = %v, want %v", point.ExpiresAt, p2Now.Add(time.Hour))
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseCaptured {
		t.Fatalf("state phase = %q, want %q", state.Phase, impl.PhaseCaptured)
	}
}

func TestAbortThawsInReverseOrder(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}

	state, err := p.Abort(order.Plan, "operator")
	if err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if state.Phase != impl.PhaseAborted {
		t.Fatalf("abort phase = %q, want %q", state.Phase, impl.PhaseAborted)
	}
	want := []string{"/var/lib", "/var", "/"}
	if len(state.Thawed) != len(want) {
		t.Fatalf("thawed = %v, want %v", state.Thawed, want)
	}
	for i := range want {
		if state.Thawed[i] != want[i] {
			t.Fatalf("thawed = %v, want %v", state.Thawed, want)
		}
	}
	again, err := p.Abort(order.Plan, "operator")
	if err != nil {
		t.Fatalf("second Abort failed: %v", err)
	}
	if again.Phase != impl.PhaseAborted {
		t.Fatalf("second abort phase = %q, want %q", again.Phase, impl.PhaseAborted)
	}
}

func TestResumeRetriesFailedRound(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan([]impl.Target{
		{Path: "/", Timeout: time.Second},
		{Path: "/var", Parent: "/", Timeout: time.Second, FailFreezeOnce: true},
		{Path: "/var/lib", Parent: "/var", Timeout: time.Second},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); !errors.Is(err, impl.ErrFreezeFailed) {
		t.Fatalf("first Quiesce error = %v, want ErrFreezeFailed", err)
	}

	progress, err := p.Resume(order.Plan)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if progress.Phase != impl.PhaseQuiesced || len(progress.Frozen) != 3 {
		t.Fatalf("resume progress = %+v, want quiesced with 3 frozen mounts", progress)
	}
	state, err := p.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Phase != impl.PhaseQuiesced {
		t.Fatalf("state after resume = %q, want %q", state.Phase, impl.PhaseQuiesced)
	}
}

func TestRecoverAfterRestartAbortsUncapturedPlan(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restarted := p2Planner(t)
	if err := restarted.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restarted.Recover()
	if err != nil {
		t.Fatalf("Recover failed: %v", err)
	}
	if state.Phase != impl.PhaseAborted || len(state.Thawed) != 3 {
		t.Fatalf("recovered state = %+v, want aborted with 3 thawed mounts", state)
	}
	after, err := restarted.Status(order.Plan)
	if err != nil {
		t.Fatalf("Status after recover failed: %v", err)
	}
	if after.Phase != impl.PhaseAborted {
		t.Fatalf("plan phase after recover = %q, want %q", after.Phase, impl.PhaseAborted)
	}
}

func TestVerifyRejectsExpiredPoint(t *testing.T) {
	p := p2Planner(t)
	order, err := p.Plan(p2Targets())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := p.Quiesce(order.Plan); err != nil {
		t.Fatalf("Quiesce failed: %v", err)
	}
	if _, err := p.Flush(order.Plan); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	point, err := p.Capture(order.Plan, "pre-upgrade")
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}

	report, err := p.Verify(point)
	if err != nil {
		t.Fatalf("Verify(fresh point) failed: %v", err)
	}
	if !report.Valid || report.Targets != 3 {
		t.Fatalf("fresh report = %+v, want valid with 3 targets", report)
	}

	p.SetNow(p2Now.Add(2 * time.Hour))
	report, err = p.Verify(point)
	if !errors.Is(err, impl.ErrPointExpired) {
		t.Fatalf("Verify(expired point) error = %v, want ErrPointExpired", err)
	}
	if report.Valid {
		t.Fatalf("expired point reported valid: %+v", report)
	}
	if len(report.Issues) == 0 {
		t.Fatalf("expired point reported no issues")
	}
}
