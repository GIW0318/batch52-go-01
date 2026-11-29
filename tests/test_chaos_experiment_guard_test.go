package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-infra-sre-05"
)

var chaosBase = time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC)

func newChaos(t *testing.T) *impl.ChaosExperimentGuard {
	t.Helper()
	g := impl.NewChaosExperimentGuard(32)
	g.SetNow(chaosBase)
	return g
}

func baseExperiment(id string) impl.Experiment {
	return impl.Experiment{
		ID:            id,
		Targets:       []string{"instance-1"},
		ImpactPercent: 100,
		ImpactMax:     5,
		Probes:        []string{"health"},
		SteadyHits:    1,
		FailStreak:    3,
	}
}

func mustRegisterExperiment(t *testing.T, g *impl.ChaosExperimentGuard, exp impl.Experiment) {
	t.Helper()
	if err := g.Register(exp); err != nil {
		t.Fatalf("Register(%q) failed: %v", exp.ID, err)
	}
}

func mustArmExperiment(t *testing.T, g *impl.ChaosExperimentGuard, id string) impl.Run {
	t.Helper()
	run, err := g.Arm(id, chaosBase)
	if err != nil {
		t.Fatalf("Arm(%q) failed: %v", id, err)
	}
	if run.ID == "" {
		t.Fatalf("Arm(%q) returned a run without an identifier", id)
	}
	return run
}

func mustObserveProbe(t *testing.T, g *impl.ChaosExperimentGuard, runID, probe string, ok bool, offset time.Duration) {
	t.Helper()
	at := chaosBase.Add(offset)
	if err := g.Observe(runID, impl.ProbeResult{Probe: probe, OK: ok, At: at}); err != nil {
		t.Fatalf("Observe(%q,%q,%v) failed: %v", runID, probe, ok, err)
	}
}

func mustStartAfterSteady(t *testing.T, g *impl.ChaosExperimentGuard, runID string, probes []string) {
	t.Helper()
	for _, probe := range probes {
		mustObserveProbe(t, g, runID, probe, true, 0)
	}
	if err := g.Start(runID); err != nil {
		t.Fatalf("Start(%q) failed: %v", runID, err)
	}
}

func mustGetRun(t *testing.T, g *impl.ChaosExperimentGuard, runID string) impl.Run {
	t.Helper()
	run, err := g.Run(runID)
	if err != nil {
		t.Fatalf("Run(%q) failed: %v", runID, err)
	}
	return run
}

func TestRegisterRejectsInvalidAndDuplicate(t *testing.T) {
	g := newChaos(t)

	if err := g.Register(impl.Experiment{ID: "  ", Targets: []string{"i"}, ImpactPercent: 100, ImpactMax: 1, Probes: []string{"p"}}); !errors.Is(err, impl.ErrInvalidExperiment) {
		t.Fatalf("blank experiment error = %v, want ErrInvalidExperiment", err)
	}
	if err := g.Register(impl.Experiment{ID: "no-probes", Targets: []string{"i"}, ImpactPercent: 100, ImpactMax: 1}); !errors.Is(err, impl.ErrNoProbes) {
		t.Fatalf("experiment without probes error = %v, want ErrNoProbes", err)
	}
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	if err := g.Register(baseExperiment("cpu")); !errors.Is(err, impl.ErrDuplicateExperiment) {
		t.Fatalf("duplicate experiment error = %v, want ErrDuplicateExperiment", err)
	}

	small := impl.NewChaosExperimentGuard(1)
	small.SetNow(chaosBase)
	mustRegisterExperiment(t, small, baseExperiment("a"))
	if err := small.Register(baseExperiment("b")); !errors.Is(err, impl.ErrExperimentLimit) {
		t.Fatalf("over-limit experiment error = %v, want ErrExperimentLimit", err)
	}
	if got := g.Stats().Experiments; got != 1 {
		t.Fatalf("Stats().Experiments = %d, want 1", got)
	}
}

func TestRegisterRejectsInvalidRadiusAndTargets(t *testing.T) {
	g := newChaos(t)

	zeroPercent := baseExperiment("zero-percent")
	zeroPercent.ImpactPercent = 0
	if err := g.Register(zeroPercent); !errors.Is(err, impl.ErrInvalidRadius) {
		t.Fatalf("zero percent error = %v, want ErrInvalidRadius", err)
	}
	overPercent := baseExperiment("over-percent")
	overPercent.ImpactPercent = 101
	if err := g.Register(overPercent); !errors.Is(err, impl.ErrInvalidRadius) {
		t.Fatalf("101 percent error = %v, want ErrInvalidRadius", err)
	}
	zeroMax := baseExperiment("zero-max")
	zeroMax.ImpactMax = 0
	if err := g.Register(zeroMax); !errors.Is(err, impl.ErrInvalidRadius) {
		t.Fatalf("zero max error = %v, want ErrInvalidRadius", err)
	}
	noTargets := baseExperiment("no-targets")
	noTargets.Targets = nil
	if err := g.Register(noTargets); !errors.Is(err, impl.ErrInvalidTargets) {
		t.Fatalf("empty targets error = %v, want ErrInvalidTargets", err)
	}

	tooMany := baseExperiment("too-many-probes")
	tooMany.Probes = nil
	for i := 0; i < 33; i++ {
		tooMany.Probes = append(tooMany.Probes, fmt.Sprintf("p%02d", i))
	}
	if err := g.Register(tooMany); !errors.Is(err, impl.ErrTooManyProbes) {
		t.Fatalf("too many probes error = %v, want ErrTooManyProbes", err)
	}
	duplicate := baseExperiment("duplicate-probe")
	duplicate.Probes = []string{"a", "a"}
	if err := g.Register(duplicate); !errors.Is(err, impl.ErrDuplicateProbe) {
		t.Fatalf("duplicate probe error = %v, want ErrDuplicateProbe", err)
	}
}

func TestArmRequiresRegisteredExperiment(t *testing.T) {
	g := newChaos(t)

	if _, err := g.Arm("ghost", chaosBase); !errors.Is(err, impl.ErrUnknownExperiment) {
		t.Fatalf("Arm on unknown experiment error = %v, want ErrUnknownExperiment", err)
	}
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	if _, err := g.Arm("cpu", time.Time{}); !errors.Is(err, impl.ErrInvalidTime) {
		t.Fatalf("Arm without a timestamp error = %v, want ErrInvalidTime", err)
	}
}

func TestArmRejectsSecondActiveRun(t *testing.T) {
	g := newChaos(t)
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	mustArmExperiment(t, g, "cpu")

	if _, err := g.Arm("cpu", chaosBase.Add(time.Minute)); !errors.Is(err, impl.ErrRunActive) {
		t.Fatalf("second Arm error = %v, want ErrRunActive", err)
	}
	if got := g.Stats().Armed; got != 1 {
		t.Fatalf("Stats().Armed = %d, want 1", got)
	}
}

func TestStartRequiresArmedRun(t *testing.T) {
	g := newChaos(t)

	if err := g.Start("run-999"); !errors.Is(err, impl.ErrUnknownRun) {
		t.Fatalf("Start on unknown run error = %v, want ErrUnknownRun", err)
	}
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	run := mustArmExperiment(t, g, "cpu")
	mustStartAfterSteady(t, g, run.ID, []string{"health"})
	out, err := g.Finish(run.ID)
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if out.State != impl.OutcomeSucceeded {
		t.Fatalf("Outcome.State = %q, want %q", out.State, impl.OutcomeSucceeded)
	}
	if err := g.Start(run.ID); !errors.Is(err, impl.ErrInvalidRunState) {
		t.Fatalf("Start on finished run error = %v, want ErrInvalidRunState", err)
	}
}

func TestStartBlockedByFreezeWindow(t *testing.T) {
	g := newChaos(t)
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	run := mustArmExperiment(t, g, "cpu")
	mustObserveProbe(t, g, run.ID, "health", true, 0)
	if err := g.SetWindow(impl.Window{FreezeFrom: chaosBase, FreezeUntil: chaosBase.Add(time.Hour)}); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}

	g.SetNow(chaosBase.Add(30 * time.Minute))
	if err := g.Start(run.ID); !errors.Is(err, impl.ErrFrozen) {
		t.Fatalf("Start inside the freeze window error = %v, want ErrFrozen", err)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunArmed {
		t.Fatalf("run state after frozen Start = %q, want %q", got, impl.RunArmed)
	}

	g.SetNow(chaosBase.Add(2 * time.Hour))
	if err := g.Start(run.ID); err != nil {
		t.Fatalf("Start after the freeze window failed: %v", err)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunRunning {
		t.Fatalf("run state after Start = %q, want %q", got, impl.RunRunning)
	}
}

func TestObserveRequiresKnownRunAndProbe(t *testing.T) {
	g := newChaos(t)

	if err := g.Observe("run-999", impl.ProbeResult{Probe: "health", OK: true, At: chaosBase}); !errors.Is(err, impl.ErrUnknownRun) {
		t.Fatalf("Observe on unknown run error = %v, want ErrUnknownRun", err)
	}
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	run := mustArmExperiment(t, g, "cpu")
	if err := g.Observe(run.ID, impl.ProbeResult{Probe: "ghost", OK: true, At: chaosBase}); !errors.Is(err, impl.ErrUnknownProbe) {
		t.Fatalf("unknown probe error = %v, want ErrUnknownProbe", err)
	}
	if err := g.Observe(run.ID, impl.ProbeResult{Probe: "   ", OK: true, At: chaosBase}); !errors.Is(err, impl.ErrUnknownProbe) {
		t.Fatalf("blank probe error = %v, want ErrUnknownProbe", err)
	}
	if got := g.Stats().Probes; got != 0 {
		t.Fatalf("Stats().Probes = %d after rejected observations, want 0", got)
	}
}

func TestObserveOnRunningRunCountsResults(t *testing.T) {
	g := newChaos(t)
	exp := baseExperiment("net")
	exp.Probes = []string{"p1", "p2"}
	exp.SteadyHits = 1
	exp.FailStreak = 5
	mustRegisterExperiment(t, g, exp)
	run := mustArmExperiment(t, g, "net")
	mustStartAfterSteady(t, g, run.ID, []string{"p1", "p2"})

	mustObserveProbe(t, g, run.ID, "p1", true, time.Second)
	mustObserveProbe(t, g, run.ID, "p2", true, 2*time.Second)
	mustObserveProbe(t, g, run.ID, "p1", true, 3*time.Second)

	if got := g.Stats().Probes; got != 5 {
		t.Fatalf("Stats().Probes = %d, want 5", got)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunRunning {
		t.Fatalf("run state = %q, want %q", got, impl.RunRunning)
	}
}

func TestConsecutiveFailuresAbortRun(t *testing.T) {
	g := newChaos(t)
	exp := baseExperiment("disk")
	exp.FailStreak = 2
	mustRegisterExperiment(t, g, exp)
	run := mustArmExperiment(t, g, "disk")
	mustStartAfterSteady(t, g, run.ID, []string{"health"})

	mustObserveProbe(t, g, run.ID, "health", false, time.Second)
	mustObserveProbe(t, g, run.ID, "health", false, 2*time.Second)

	if got := mustGetRun(t, g, run.ID).State; got != impl.RunAborted {
		t.Fatalf("run state after failing streak = %q, want %q", got, impl.RunAborted)
	}
	if got := g.Stats().Aborted; got != 1 {
		t.Fatalf("Stats().Aborted = %d, want 1", got)
	}
}

func TestAbortRequiresReasonAndMarksRun(t *testing.T) {
	g := newChaos(t)
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	run := mustArmExperiment(t, g, "cpu")

	if err := g.Abort(run.ID, "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank abort reason error = %v, want ErrReasonRequired", err)
	}
	if err := g.Abort(run.ID, "operator stopped the drill"); err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunAborted {
		t.Fatalf("run state after abort = %q, want %q", got, impl.RunAborted)
	}
	if got := g.Stats().Aborted; got != 1 {
		t.Fatalf("Stats().Aborted = %d, want 1", got)
	}
}

func TestFinishReturnsOutcomeWithCounts(t *testing.T) {
	g := newChaos(t)
	exp := baseExperiment("app")
	exp.FailStreak = 5
	mustRegisterExperiment(t, g, exp)
	run := mustArmExperiment(t, g, "app")
	mustStartAfterSteady(t, g, run.ID, []string{"health"})

	mustObserveProbe(t, g, run.ID, "health", true, time.Second)
	mustObserveProbe(t, g, run.ID, "health", false, 2*time.Second)
	mustObserveProbe(t, g, run.ID, "health", true, 3*time.Second)

	out, err := g.Finish(run.ID)
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if out.RunID != run.ID {
		t.Fatalf("Outcome.RunID = %q, want %q", out.RunID, run.ID)
	}
	if out.Observed != 3 || out.Failed != 1 {
		t.Fatalf("Outcome = %+v, want 3 observed and 1 failed", out)
	}
	if out.State != impl.OutcomeFailed {
		t.Fatalf("Outcome.State = %q, want %q", out.State, impl.OutcomeFailed)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunFinished {
		t.Fatalf("run state after finish = %q, want %q", got, impl.RunFinished)
	}
	if got := g.Stats().Finished; got != 1 {
		t.Fatalf("Stats().Finished = %d, want 1", got)
	}
}

func TestFinishTwiceReturnsSameOutcome(t *testing.T) {
	g := newChaos(t)
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	run := mustArmExperiment(t, g, "cpu")
	mustStartAfterSteady(t, g, run.ID, []string{"health"})
	mustObserveProbe(t, g, run.ID, "health", true, time.Second)

	first, err := g.Finish(run.ID)
	if err != nil {
		t.Fatalf("first Finish failed: %v", err)
	}
	second, err := g.Finish(run.ID)
	if err != nil {
		t.Fatalf("second Finish failed: %v", err)
	}
	if first != second {
		t.Fatalf("second Finish = %+v, want the recorded outcome %+v", second, first)
	}
	if got := g.Stats().Finished; got != 1 {
		t.Fatalf("Stats().Finished = %d, want 1", got)
	}
}

func TestBlastRadiusRejectsUnknownExperiment(t *testing.T) {
	g := newChaos(t)

	if _, err := g.BlastRadius("ghost"); !errors.Is(err, impl.ErrUnknownExperiment) {
		t.Fatalf("BlastRadius on unknown experiment error = %v, want ErrUnknownExperiment", err)
	}
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	if _, err := g.BlastRadius("cpu"); err != nil {
		t.Fatalf("BlastRadius on known experiment failed: %v", err)
	}
}

func TestSnapshotRestorePreservesRunsAndWindow(t *testing.T) {
	g := newChaos(t)
	mustRegisterExperiment(t, g, baseExperiment("cpu"))
	if err := g.SetWindow(impl.Window{FreezeFrom: chaosBase.Add(10 * time.Hour), FreezeUntil: chaosBase.Add(11 * time.Hour)}); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	run := mustArmExperiment(t, g, "cpu")
	mustStartAfterSteady(t, g, run.ID, []string{"health"})
	mustObserveProbe(t, g, run.ID, "health", true, time.Second)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewChaosExperimentGuard(4)
	restored.SetNow(chaosBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := mustGetRun(t, restored, run.ID).State; got != impl.RunRunning {
		t.Fatalf("restored run state = %q, want %q", got, impl.RunRunning)
	}
	if restored.Stats() != g.Stats() {
		t.Fatalf("restored Stats = %+v, want %+v", restored.Stats(), g.Stats())
	}
	out, err := restored.Finish(run.ID)
	if err != nil {
		t.Fatalf("Finish after restore failed: %v", err)
	}
	if out.State != impl.OutcomeSucceeded || out.Observed != 1 {
		t.Fatalf("outcome after restore = %+v, want succeeded with 1 observation", out)
	}
	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := mustGetRun(t, restored, run.ID).State; got != impl.RunFinished {
		t.Fatalf("run state after rejected Restore = %q, want %q", got, impl.RunFinished)
	}
}

func TestConcurrentObservationsAreCounted(t *testing.T) {
	g := newChaos(t)
	probes := make([]string, 0, 8)
	exp := baseExperiment("fanout")
	exp.SteadyHits = 1
	exp.FailStreak = 100
	exp.Probes = nil
	for i := 0; i < 8; i++ {
		probe := fmt.Sprintf("p%02d", i)
		probes = append(probes, probe)
		exp.Probes = append(exp.Probes, probe)
	}
	mustRegisterExperiment(t, g, exp)
	run := mustArmExperiment(t, g, "fanout")
	mustStartAfterSteady(t, g, run.ID, probes)

	var wg sync.WaitGroup
	for i := 0; i < len(probes); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				at := chaosBase.Add(time.Duration(j+1) * time.Second)
				if err := g.Observe(run.ID, impl.ProbeResult{Probe: probes[i], OK: true, At: at}); err != nil {
					t.Errorf("concurrent Observe(%q) failed: %v", probes[i], err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	if got := g.Stats().Probes; got != 8+8*10 {
		t.Fatalf("Stats().Probes = %d, want 88", got)
	}
	if got := mustGetRun(t, g, run.ID).State; got != impl.RunRunning {
		t.Fatalf("run state = %q, want %q", got, impl.RunRunning)
	}
	out, err := g.Finish(run.ID)
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if out.Observed != 80 || out.Failed != 0 || out.State != impl.OutcomeSucceeded {
		t.Fatalf("Outcome = %+v, want 80 observed, 0 failed, succeeded", out)
	}
}
