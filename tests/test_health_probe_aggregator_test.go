package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-sre2-01"
)

func newAgg(t *testing.T) *impl.HealthProbeAggregator {
	t.Helper()
	a := impl.NewHealthProbeAggregator()
	if err := a.SetThreshold(impl.Threshold{Successes: 2, Failures: 2}); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	return a
}

func addComponent(t *testing.T, a *impl.HealthProbeAggregator, name string, optional bool) {
	t.Helper()
	if err := a.DefineComponent(impl.Component{Name: name, Optional: optional}); err != nil {
		t.Fatalf("DefineComponent(%q) failed: %v", name, err)
	}
}

func addProbe(t *testing.T, a *impl.HealthProbeAggregator, name, component, kind string, timeoutMs int64) {
	t.Helper()
	if err := a.DefineProbe(impl.Probe{Name: name, Component: component, Kind: kind, TimeoutMs: timeoutMs}); err != nil {
		t.Fatalf("DefineProbe(%q) failed: %v", name, err)
	}
}

func reportSample(t *testing.T, a *impl.HealthProbeAggregator, probe string, ok bool, at int64) {
	t.Helper()
	if err := a.Report(probe, impl.Result{OK: ok, At: at}); err != nil {
		t.Fatalf("Report(%q, ok=%v, at=%d) failed: %v", probe, ok, at, err)
	}
}

func healthAt(t *testing.T, a *impl.HealthProbeAggregator, component string, at int64) impl.Health {
	t.Helper()
	h, err := a.Health(component, at)
	if err != nil {
		t.Fatalf("Health(%q, %d) failed: %v", component, at, err)
	}
	return h
}

func explain(t *testing.T, a *impl.HealthProbeAggregator, component string) impl.Report {
	t.Helper()
	r, err := a.Explain(component)
	if err != nil {
		t.Fatalf("Explain(%q) failed: %v", component, err)
	}
	return r
}

func history(t *testing.T, a *impl.HealthProbeAggregator, component string, from, to int64) []impl.Transition {
	t.Helper()
	hs, err := a.History(component, from, to)
	if err != nil {
		t.Fatalf("History(%q, %d, %d) failed: %v", component, from, to, err)
	}
	return hs
}

func TestDefineComponentValidation(t *testing.T) {
	a := newAgg(t)

	if err := a.DefineComponent(impl.Component{Name: "   "}); !errors.Is(err, impl.ErrInvalidName) {
		t.Fatalf("blank component error = %v, want ErrInvalidName", err)
	}
	addComponent(t, a, "api", false)
	if err := a.DefineComponent(impl.Component{Name: "api"}); !errors.Is(err, impl.ErrDuplicate) {
		t.Fatalf("duplicate component error = %v, want ErrDuplicate", err)
	}

	got := a.Components()
	if len(got) != 1 || got[0] != "api" {
		t.Fatalf("Components() = %v, want [api]", got)
	}
}

func TestDefineProbeValidation(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)

	if err := a.DefineProbe(impl.Probe{Name: "p", Component: "missing", Kind: impl.ProbeLiveness, TimeoutMs: 100}); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("probe on unknown component error = %v, want ErrUnknownComponent", err)
	}
	if err := a.DefineProbe(impl.Probe{Name: "p", Component: "api", Kind: "tcp", TimeoutMs: 100}); !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("unknown probe kind error = %v, want ErrInvalidProbe", err)
	}
	if err := a.DefineProbe(impl.Probe{Name: "p", Component: "api", Kind: impl.ProbeReadiness, TimeoutMs: 0}); !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("zero timeout error = %v, want ErrInvalidProbe", err)
	}
	addProbe(t, a, "p", "api", impl.ProbeReadiness, 100)
	if err := a.DefineProbe(impl.Probe{Name: "p", Component: "api", Kind: impl.ProbeBlackbox, TimeoutMs: 100}); !errors.Is(err, impl.ErrDuplicate) {
		t.Fatalf("duplicate probe error = %v, want ErrDuplicate", err)
	}

	rep := explain(t, a, "api")
	if len(rep.Probes) != 1 || rep.Probes[0].Probe != "p" {
		t.Fatalf("probes = %+v, want exactly probe p", rep.Probes)
	}
}

func TestReportValidationAndDeduplication(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 1000)

	if err := a.Report("missing", impl.Result{OK: true, At: 1}); !errors.Is(err, impl.ErrUnknownProbe) {
		t.Fatalf("unknown probe error = %v, want ErrUnknownProbe", err)
	}
	reportSample(t, a, "p", true, 1)
	if err := a.Report("p", impl.Result{OK: true, At: 1}); err != nil {
		t.Fatalf("duplicate sample at same instant must be idempotent, got %v", err)
	}
	rep := explain(t, a, "api")
	if rep.Probes[0].ConsecutiveOK != 1 || rep.Probes[0].At != 1 {
		t.Fatalf("after duplicate sample probe state = %+v, want ConsecutiveOK=1 At=1", rep.Probes[0])
	}
	if err := a.Report("p", impl.Result{OK: true, At: 0}); !errors.Is(err, impl.ErrOutOfOrderSample) {
		t.Fatalf("backwards sample error = %v, want ErrOutOfOrderSample", err)
	}
	rep = explain(t, a, "api")
	if rep.Probes[0].ConsecutiveOK != 1 || rep.Probes[0].At != 1 {
		t.Fatalf("rejected sample changed probe state: %+v", rep.Probes[0])
	}
}

func TestHealthUnknownBeforeSamples(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeReadiness, 100)

	if got := healthAt(t, a, "api", 10); got.Status != impl.StatusUnknown {
		t.Fatalf("status before samples = %q, want %q", got.Status, impl.StatusUnknown)
	}
}

func TestHealthRequiresConsecutiveSuccesses(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 1000)

	reportSample(t, a, "p", true, 1)
	if got := healthAt(t, a, "api", 1); got.Status != impl.StatusUnknown {
		t.Fatalf("status after one success = %q, want %q", got.Status, impl.StatusUnknown)
	}
	reportSample(t, a, "p", true, 2)
	got := healthAt(t, a, "api", 2)
	if got.Status != impl.StatusHealthy {
		t.Fatalf("status after two successes = %q, want %q", got.Status, impl.StatusHealthy)
	}
	if got.Since != 2 {
		t.Fatalf("Since = %d, want 2", got.Since)
	}
}

func TestFailureBelowThresholdKeepsStatus(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 1000)

	reportSample(t, a, "p", true, 1)
	reportSample(t, a, "p", true, 2)
	reportSample(t, a, "p", false, 3)

	if got := healthAt(t, a, "api", 3); got.Status != impl.StatusHealthy {
		t.Fatalf("status after one failure = %q, want %q", got.Status, impl.StatusHealthy)
	}
	state := explain(t, a, "api").Probes[0]
	if state.ConsecutiveOK != 0 || state.ConsecutiveFail != 1 {
		t.Fatalf("probe counters = %+v, want ConsecutiveOK=0 ConsecutiveFail=1", state)
	}
}

func TestFailureThresholdFlipsToUnhealthy(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeBlackbox, 1000)

	reportSample(t, a, "p", true, 1)
	reportSample(t, a, "p", true, 2)
	reportSample(t, a, "p", false, 3)
	reportSample(t, a, "p", false, 4)

	got := healthAt(t, a, "api", 4)
	if got.Status != impl.StatusUnhealthy {
		t.Fatalf("status after two failures = %q, want %q", got.Status, impl.StatusUnhealthy)
	}
	if got.Since != 4 {
		t.Fatalf("Since = %d, want 4", got.Since)
	}
	hs := history(t, a, "api", 0, 100)
	if len(hs) != 2 {
		t.Fatalf("history = %+v, want two transitions", hs)
	}
	last := hs[len(hs)-1]
	if last.From != impl.StatusHealthy || last.To != impl.StatusUnhealthy || last.At != 4 {
		t.Fatalf("last transition = %+v, want healthy->unhealthy at 4", last)
	}
}

func TestStaleProbeTreatedAsFailure(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 100)

	reportSample(t, a, "p", true, 0)
	reportSample(t, a, "p", true, 10)
	if got := healthAt(t, a, "api", 110); got.Status != impl.StatusHealthy {
		t.Fatalf("status at exact timeout boundary = %q, want %q", got.Status, impl.StatusHealthy)
	}
	if got := healthAt(t, a, "api", 111); got.Status != impl.StatusUnhealthy {
		t.Fatalf("status past timeout = %q, want %q", got.Status, impl.StatusUnhealthy)
	}
}

func TestRequiredDependencyAggregatesWorst(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addComponent(t, a, "db", false)
	addProbe(t, a, "dbp", "db", impl.ProbeReadiness, 1000)

	reportSample(t, a, "dbp", false, 1)
	reportSample(t, a, "dbp", false, 2)

	if err := a.SetDependencies("api", []string{"db"}); err != nil {
		t.Fatalf("SetDependencies failed: %v", err)
	}
	if got := healthAt(t, a, "api", 2); got.Status != impl.StatusUnhealthy {
		t.Fatalf("status with unhealthy required dependency = %q, want %q", got.Status, impl.StatusUnhealthy)
	}
}

func TestOptionalDependencyDegradesOnly(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addComponent(t, a, "cache", true)
	addProbe(t, a, "cachep", "cache", impl.ProbeReadiness, 1000)

	reportSample(t, a, "cachep", false, 1)
	reportSample(t, a, "cachep", false, 2)

	if err := a.SetDependencies("api", []string{"cache"}); err != nil {
		t.Fatalf("SetDependencies failed: %v", err)
	}
	if got := healthAt(t, a, "api", 2); got.Status != impl.StatusDegraded {
		t.Fatalf("status with unhealthy optional dependency = %q, want %q", got.Status, impl.StatusDegraded)
	}
}

func TestSetDependenciesValidation(t *testing.T) {
	a := newAgg(t)
	for i := 0; i < 10; i++ {
		addComponent(t, a, fmt.Sprintf("n%d", i), false)
	}

	if err := a.SetDependencies("n0", []string{"absent"}); !errors.Is(err, impl.ErrUnknownDependency) {
		t.Fatalf("unknown dependency error = %v, want ErrUnknownDependency", err)
	}
	if err := a.SetDependencies("n0", []string{"n0"}); !errors.Is(err, impl.ErrInvalidDependency) {
		t.Fatalf("self dependency error = %v, want ErrInvalidDependency", err)
	}

	for i := 8; i >= 1; i-- {
		if err := a.SetDependencies(fmt.Sprintf("n%d", i), []string{fmt.Sprintf("n%d", i+1)}); err != nil {
			t.Fatalf("chain link n%d->n%d failed: %v", i, i+1, err)
		}
	}
	if err := a.SetDependencies("n0", []string{"n1"}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("over deep dependency chain error = %v, want ErrLimitExceeded", err)
	}

	rep := explain(t, a, "n8")
	if len(rep.Dependencies) != 1 || rep.Dependencies[0] != "n9" {
		t.Fatalf("n8 dependencies = %v, want [n9]", rep.Dependencies)
	}
}

func TestHistoryRangeFilter(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 10000)
	if err := a.SetThreshold(impl.Threshold{Successes: 1, Failures: 1}); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	reportSample(t, a, "p", true, 10)
	reportSample(t, a, "p", false, 20)
	reportSample(t, a, "p", true, 30)

	hs := history(t, a, "api", 20, 30)
	if len(hs) != 2 {
		t.Fatalf("history in [20,30] = %+v, want two entries", hs)
	}
	if hs[0].From != impl.StatusHealthy || hs[0].To != impl.StatusUnhealthy || hs[0].At != 20 {
		t.Fatalf("first entry = %+v, want healthy->unhealthy at 20", hs[0])
	}
	if hs[1].From != impl.StatusUnhealthy || hs[1].To != impl.StatusHealthy || hs[1].At != 30 {
		t.Fatalf("second entry = %+v, want unhealthy->healthy at 30", hs[1])
	}
	if got := history(t, a, "api", 0, 5); len(got) != 0 {
		t.Fatalf("history in [0,5] = %+v, want none", got)
	}
}

func TestHistoryCapKeepsMostRecent(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 100000)
	if err := a.SetThreshold(impl.Threshold{Successes: 1, Failures: 1}); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	const samples = 1100
	for i := 1; i <= samples; i++ {
		reportSample(t, a, "p", i%2 == 1, int64(i))
	}

	hs := history(t, a, "api", 0, samples)
	if len(hs) != impl.MaxHistory {
		t.Fatalf("history length = %d, want %d", len(hs), impl.MaxHistory)
	}
	if hs[0].At != samples-impl.MaxHistory+1 {
		t.Fatalf("oldest kept transition at = %d, want %d", hs[0].At, samples-impl.MaxHistory+1)
	}
	if hs[len(hs)-1].At != samples {
		t.Fatalf("newest transition at = %d, want %d", hs[len(hs)-1].At, samples)
	}
}

func TestComponentAndProbeLimits(t *testing.T) {
	a := newAgg(t)
	for i := 0; i < impl.MaxComponents; i++ {
		addComponent(t, a, fmt.Sprintf("c%03d", i), false)
	}
	if err := a.DefineComponent(impl.Component{Name: "overflow"}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("component overflow error = %v, want ErrLimitExceeded", err)
	}

	for i := 0; i < impl.MaxProbesPerComponent; i++ {
		addProbe(t, a, fmt.Sprintf("p%03d", i), "c000", impl.ProbeLiveness, 100)
	}
	if err := a.DefineProbe(impl.Probe{Name: "overflow", Component: "c000", Kind: impl.ProbeLiveness, TimeoutMs: 100}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("probe overflow error = %v, want ErrLimitExceeded", err)
	}
}

func TestSnapshotRestoreKeepsCounters(t *testing.T) {
	a := newAgg(t)
	addComponent(t, a, "api", false)
	addProbe(t, a, "p", "api", impl.ProbeLiveness, 1000)
	reportSample(t, a, "p", true, 1)

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewHealthProbeAggregator()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	reportSample(t, restored, "p", true, 2)

	got := healthAt(t, restored, "api", 2)
	if got.Status != impl.StatusHealthy {
		t.Fatalf("status after restore and second success = %q, want %q", got.Status, impl.StatusHealthy)
	}
	if got.Since != 2 {
		t.Fatalf("Since after restore = %d, want 2", got.Since)
	}
	if hs := history(t, restored, "api", 0, 10); len(hs) != 1 {
		t.Fatalf("history after restore = %+v, want one transition", hs)
	}
	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage payload error = %v, want ErrBadSnapshot", err)
	}
}
