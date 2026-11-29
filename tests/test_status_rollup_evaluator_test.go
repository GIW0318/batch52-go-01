package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-infra-sre-04"
)

var rollupBase = time.Date(2026, 11, 24, 13, 0, 0, 0, time.UTC)

func newRollup(t *testing.T) *impl.StatusRollupEvaluator {
	t.Helper()
	e := impl.NewStatusRollupEvaluator(16, impl.Policy{MinHits: 1, FreshFor: time.Hour})
	e.SetNow(rollupBase)
	return e
}

func mustAddComponent(t *testing.T, e *impl.StatusRollupEvaluator, c impl.Component) {
	t.Helper()
	if err := e.AddComponent(c); err != nil {
		t.Fatalf("AddComponent(%q) failed: %v", c.ID, err)
	}
}

func mustAddEdge(t *testing.T, e *impl.StatusRollupEvaluator, from, to string) {
	t.Helper()
	if err := e.AddEdge(from, to); err != nil {
		t.Fatalf("AddEdge(%q,%q) failed: %v", from, to, err)
	}
}

func mustReportSignal(t *testing.T, e *impl.StatusRollupEvaluator, id string, level impl.Status, offset time.Duration) {
	t.Helper()
	at := rollupBase.Add(offset)
	if err := e.Report(id, impl.Signal{Level: level, At: at}, at); err != nil {
		t.Fatalf("Report(%q,%q) failed: %v", id, level, err)
	}
}

func mustStatusOf(t *testing.T, e *impl.StatusRollupEvaluator, id string) impl.Status {
	t.Helper()
	s, err := e.StatusOf(id)
	if err != nil {
		t.Fatalf("StatusOf(%q) failed: %v", id, err)
	}
	return s
}

func mustEvaluate(t *testing.T, e *impl.StatusRollupEvaluator, at time.Time) impl.Status {
	t.Helper()
	s, err := e.Evaluate(at)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	return s
}

func TestAddComponentRejectsBlankDuplicateAndOverLimit(t *testing.T) {
	e := newRollup(t)

	if err := e.AddComponent(impl.Component{ID: "   "}); !errors.Is(err, impl.ErrInvalidComponent) {
		t.Fatalf("blank component error = %v, want ErrInvalidComponent", err)
	}
	mustAddComponent(t, e, impl.Component{ID: "api"})
	if err := e.AddComponent(impl.Component{ID: "api"}); !errors.Is(err, impl.ErrDuplicateComponent) {
		t.Fatalf("duplicate component error = %v, want ErrDuplicateComponent", err)
	}

	small := impl.NewStatusRollupEvaluator(2, impl.Policy{MinHits: 1, FreshFor: time.Hour})
	mustAddComponent(t, small, impl.Component{ID: "a"})
	mustAddComponent(t, small, impl.Component{ID: "b"})
	if err := small.AddComponent(impl.Component{ID: "c"}); !errors.Is(err, impl.ErrComponentLimit) {
		t.Fatalf("over-limit component error = %v, want ErrComponentLimit", err)
	}
	if got := small.Stats().Components; got != 2 {
		t.Fatalf("Stats().Components = %d, want 2", got)
	}
}

func TestAddEdgeRejectsUnknownComponent(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "api"})

	if err := e.AddEdge("api", "ghost"); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("edge to unknown component error = %v, want ErrUnknownComponent", err)
	}
	if err := e.AddEdge("ghost", "api"); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("edge from unknown component error = %v, want ErrUnknownComponent", err)
	}
}

func TestAddEdgeRejectsSelfLoop(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "api"})

	if err := e.AddEdge("api", "api"); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("self loop error = %v, want ErrCycle", err)
	}
	if got := e.Stats().Edges; got != 0 {
		t.Fatalf("Stats().Edges = %d after rejected self loop, want 0", got)
	}
}

func TestAddEdgeRejectsCycle(t *testing.T) {
	e := newRollup(t)
	for _, id := range []string{"a", "b", "c"} {
		mustAddComponent(t, e, impl.Component{ID: id})
	}
	mustAddEdge(t, e, "a", "b")
	mustAddEdge(t, e, "b", "c")
	if err := e.AddEdge("c", "a"); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("closing edge error = %v, want ErrCycle", err)
	}
	path, ok := e.Cycle()
	if ok || len(path) != 0 {
		t.Fatalf("Cycle() = %v,%v after rejected edge, want no cycle", path, ok)
	}
	if got := e.Stats().Edges; got != 2 {
		t.Fatalf("Stats().Edges = %d, want 2", got)
	}
}

func TestAddEdgeRejectsDuplicate(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "a"})
	mustAddComponent(t, e, impl.Component{ID: "b"})
	mustAddEdge(t, e, "a", "b")

	if err := e.AddEdge("a", "b"); !errors.Is(err, impl.ErrDuplicateEdge) {
		t.Fatalf("duplicate edge error = %v, want ErrDuplicateEdge", err)
	}
	if got := e.Stats().Edges; got != 1 {
		t.Fatalf("Stats().Edges = %d, want 1", got)
	}
}

func TestReportRejectsUnknownAndInvalidSignal(t *testing.T) {
	e := newRollup(t)

	if err := e.Report("ghost", impl.Signal{Level: impl.StatusOK, At: rollupBase}, rollupBase); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("report for unknown component error = %v, want ErrUnknownComponent", err)
	}
	mustAddComponent(t, e, impl.Component{ID: "api"})
	if err := e.Report("api", impl.Signal{Level: impl.StatusMaintenance, At: rollupBase}, rollupBase); !errors.Is(err, impl.ErrInvalidSignal) {
		t.Fatalf("maintenance level report error = %v, want ErrInvalidSignal", err)
	}
	if err := e.Report("api", impl.Signal{Level: impl.StatusOK}, rollupBase); !errors.Is(err, impl.ErrInvalidSignal) {
		t.Fatalf("zero signal time error = %v, want ErrInvalidSignal", err)
	}
	if got := e.Stats().Reports; got != 0 {
		t.Fatalf("Stats().Reports = %d after rejected reports, want 0", got)
	}
}

func TestReportPublishesWithSingleHitPolicy(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "api"})

	mustReportSignal(t, e, "api", impl.StatusDegraded, 0)
	if got := mustStatusOf(t, e, "api"); got != impl.StatusDegraded {
		t.Fatalf("StatusOf(api) = %q, want %q", got, impl.StatusDegraded)
	}
	st := e.Stats()
	if st.Transitions != 1 || st.Flaps != 0 {
		t.Fatalf("Stats() = %+v, want 1 transition and 0 flaps", st)
	}

	mustReportSignal(t, e, "api", impl.StatusOK, time.Minute)
	if got := mustStatusOf(t, e, "api"); got != impl.StatusOK {
		t.Fatalf("StatusOf(api) = %q, want %q", got, impl.StatusOK)
	}
	if got := e.Stats().Transitions; got != 2 {
		t.Fatalf("Stats().Transitions = %d, want 2", got)
	}
}

func TestStatusOfUnknownComponent(t *testing.T) {
	e := newRollup(t)

	if _, err := e.StatusOf("ghost"); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("StatusOf on unknown component error = %v, want ErrUnknownComponent", err)
	}
}

func TestPropagatesWorstStatusToDependents(t *testing.T) {
	e := newRollup(t)
	for _, id := range []string{"api", "db", "disk"} {
		mustAddComponent(t, e, impl.Component{ID: id})
	}
	mustAddEdge(t, e, "api", "db")
	mustAddEdge(t, e, "db", "disk")

	mustReportSignal(t, e, "disk", impl.StatusOutage, 0)
	if got := mustEvaluate(t, e, rollupBase); got != impl.StatusOutage {
		t.Fatalf("Evaluate = %q with disk outage, want %q", got, impl.StatusOutage)
	}

	mustReportSignal(t, e, "disk", impl.StatusOK, time.Minute)
	if got := mustEvaluate(t, e, rollupBase.Add(time.Minute)); got != impl.StatusOK {
		t.Fatalf("Evaluate = %q with disk ok, want %q", got, impl.StatusOK)
	}

	mustReportSignal(t, e, "db", impl.StatusDegraded, 2*time.Minute)
	if got := mustEvaluate(t, e, rollupBase.Add(2*time.Minute)); got != impl.StatusDegraded {
		t.Fatalf("Evaluate = %q with db degraded, want %q", got, impl.StatusDegraded)
	}
}

func TestStaleSignalTreatedAsUnknownInRollup(t *testing.T) {
	e := impl.NewStatusRollupEvaluator(16, impl.Policy{MinHits: 1, FreshFor: 10 * time.Minute})
	e.SetNow(rollupBase)
	mustAddComponent(t, e, impl.Component{ID: "api"})
	mustReportSignal(t, e, "api", impl.StatusOutage, 0)

	if got := mustEvaluate(t, e, rollupBase.Add(5*time.Minute)); got != impl.StatusOutage {
		t.Fatalf("Evaluate = %q for a fresh signal, want %q", got, impl.StatusOutage)
	}
	if got := mustEvaluate(t, e, rollupBase.Add(20*time.Minute)); got != impl.StatusDegraded {
		t.Fatalf("Evaluate = %q for a stale signal, want %q", got, impl.StatusDegraded)
	}
}

func TestEvaluateAllOKReturnsOk(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "api"})
	mustAddComponent(t, e, impl.Component{ID: "db"})
	mustAddEdge(t, e, "api", "db")

	if got := mustEvaluate(t, e, rollupBase); got != impl.StatusOK {
		t.Fatalf("Evaluate with no reports = %q, want %q", got, impl.StatusOK)
	}
	if got := mustStatusOf(t, e, "api"); got != impl.StatusOK {
		t.Fatalf("StatusOf(api) = %q, want %q", got, impl.StatusOK)
	}
}

func TestPolicyAndMaintenanceValidation(t *testing.T) {
	e := newRollup(t)

	if err := e.SetPolicy(impl.Policy{MinHits: -1, FreshFor: time.Minute}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative MinHits error = %v, want ErrInvalidPolicy", err)
	}
	if err := e.SetPolicy(impl.Policy{MinHits: 1, Sustain: -time.Second}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative Sustain error = %v, want ErrInvalidPolicy", err)
	}
	if err := e.SetPolicy(impl.Policy{MinHits: 1, FreshFor: -time.Second}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative FreshFor error = %v, want ErrInvalidPolicy", err)
	}
	if err := e.SetPolicy(impl.Policy{MinHits: 1, FreshFor: 2 * time.Hour}); err != nil {
		t.Fatalf("valid SetPolicy failed: %v", err)
	}
	if err := e.Maintenance("ghost", rollupBase.Add(time.Hour)); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("maintenance on unknown component error = %v, want ErrUnknownComponent", err)
	}
	mustAddComponent(t, e, impl.Component{ID: "api"})
	if err := e.Maintenance("api", time.Time{}); !errors.Is(err, impl.ErrInvalidMaintenance) {
		t.Fatalf("zero maintenance until error = %v, want ErrInvalidMaintenance", err)
	}
	if err := e.Maintenance("api", rollupBase.Add(time.Hour)); err != nil {
		t.Fatalf("valid Maintenance failed: %v", err)
	}
}

func TestStatsCountsReportsAndTransitions(t *testing.T) {
	e := newRollup(t)
	mustAddComponent(t, e, impl.Component{ID: "a"})
	mustAddComponent(t, e, impl.Component{ID: "b"})

	mustReportSignal(t, e, "a", impl.StatusOK, 0)
	mustReportSignal(t, e, "a", impl.StatusDegraded, time.Minute)
	mustReportSignal(t, e, "a", impl.StatusDegraded, 2*time.Minute)
	mustReportSignal(t, e, "a", impl.StatusOutage, 3*time.Minute)
	mustReportSignal(t, e, "b", impl.StatusDegraded, 0)

	st := e.Stats()
	if st.Components != 2 || st.Reports != 5 {
		t.Fatalf("Stats() = %+v, want 2 components and 5 reports", st)
	}
	if st.Transitions != 3 || st.Flaps != 0 {
		t.Fatalf("Stats() = %+v, want 3 transitions and 0 flaps", st)
	}
}

func TestSnapshotRestorePreservesGraphAndPolicy(t *testing.T) {
	e := newRollup(t)
	for _, id := range []string{"api", "db", "disk"} {
		mustAddComponent(t, e, impl.Component{ID: id})
	}
	mustAddEdge(t, e, "api", "db")
	mustAddEdge(t, e, "db", "disk")
	mustReportSignal(t, e, "disk", impl.StatusDegraded, 0)
	if err := e.SetPolicy(impl.Policy{MinHits: 1, FreshFor: 2 * time.Hour}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if err := e.Maintenance("db", rollupBase.Add(time.Hour)); err != nil {
		t.Fatalf("Maintenance(db) failed: %v", err)
	}

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStatusRollupEvaluator(4, impl.Policy{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored.SetNow(rollupBase)
	if got := mustStatusOf(t, restored, "disk"); got != impl.StatusDegraded {
		t.Fatalf("restored StatusOf(disk) = %q, want %q", got, impl.StatusDegraded)
	}
	if got := mustEvaluate(t, restored, rollupBase); got != impl.StatusDegraded {
		t.Fatalf("restored Evaluate = %q, want %q", got, impl.StatusDegraded)
	}
	if restored.Stats() != e.Stats() {
		t.Fatalf("restored Stats = %+v, want %+v", restored.Stats(), e.Stats())
	}
	if err := restored.Restore([]byte("junk payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := mustStatusOf(t, restored, "disk"); got != impl.StatusDegraded {
		t.Fatalf("state after rejected Restore = %q, want %q", got, impl.StatusDegraded)
	}
}

func TestConcurrentReportsAndEvaluate(t *testing.T) {
	e := newRollup(t)
	const components = 8
	const reportsPerComponent = 25
	for i := 0; i < components; i++ {
		mustAddComponent(t, e, impl.Component{ID: fmt.Sprintf("svc_%02d", i)})
	}

	var wg sync.WaitGroup
	for i := 0; i < components; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("svc_%02d", i)
			for j := 0; j < reportsPerComponent; j++ {
				at := rollupBase.Add(time.Duration(j) * time.Second)
				if err := e.Report(name, impl.Signal{Level: impl.StatusOK, At: at}, at); err != nil {
					t.Errorf("concurrent Report(%q) failed: %v", name, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	if got := e.Stats().Reports; got != components*reportsPerComponent {
		t.Fatalf("Stats().Reports = %d, want %d", got, components*reportsPerComponent)
	}
	if got := mustEvaluate(t, e, rollupBase); got != impl.StatusOK {
		t.Fatalf("Evaluate after concurrent reports = %q, want %q", got, impl.StatusOK)
	}
}
