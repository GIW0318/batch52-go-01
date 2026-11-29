package task

import (
	"errors"
	"math"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-av-02"
)

func duckConfig() impl.DuckingConfig {
	return impl.DuckingConfig{Threshold: 0.5, MaxRulesPerTarget: 3}
}

func newDucker(t *testing.T, cfg impl.DuckingConfig) *impl.DuckingAutomation {
	t.Helper()
	d, err := impl.NewDuckingAutomation(cfg)
	if err != nil {
		t.Fatalf("NewDuckingAutomation(%+v) failed: %v", cfg, err)
	}
	if d == nil {
		t.Fatalf("NewDuckingAutomation(%+v) returned nil", cfg)
	}
	return d
}

func voiceRule() impl.DuckRule {
	return impl.DuckRule{ID: "r1", Target: "voice", Source: "sfx", Depth: 0.25, AttackMs: 100, ReleaseMs: 200, Priority: 1}
}

func requireDuckNear(t *testing.T, got, want float64, label string) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	bad := []impl.DuckingConfig{
		{Threshold: 0, MaxRulesPerTarget: 2},
		{Threshold: 1.5, MaxRulesPerTarget: 2},
		{Threshold: math.NaN(), MaxRulesPerTarget: 2},
		{Threshold: 0.5, MaxRulesPerTarget: 0},
	}
	for _, cfg := range bad {
		if _, err := impl.NewDuckingAutomation(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewDuckingAutomation(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	if _, err := impl.NewDuckingAutomation(duckConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestAddRuleValidatesFields(t *testing.T) {
	d := newDucker(t, duckConfig())
	bad := []impl.DuckRule{
		{ID: "", Target: "voice", Source: "sfx", Depth: 0.5, AttackMs: 10, ReleaseMs: 10},
		{ID: "r1", Target: " ", Source: "sfx", Depth: 0.5, AttackMs: 10, ReleaseMs: 10},
		{ID: "r1", Target: "voice", Source: "", Depth: 0.5, AttackMs: 10, ReleaseMs: 10},
		{ID: "r1", Target: "voice", Source: "sfx", Depth: 0, AttackMs: 10, ReleaseMs: 10},
		{ID: "r1", Target: "voice", Source: "sfx", Depth: 1.5, AttackMs: 10, ReleaseMs: 10},
		{ID: "r1", Target: "voice", Source: "sfx", Depth: 0.5, AttackMs: 0, ReleaseMs: 10},
		{ID: "r1", Target: "voice", Source: "sfx", Depth: 0.5, AttackMs: 10, ReleaseMs: 0},
		{ID: "r1", Target: "voice", Source: "sfx", Depth: 0.5, AttackMs: 10, ReleaseMs: 10, Priority: -1},
	}
	for _, rule := range bad {
		if err := d.AddRule(rule); !errors.Is(err, impl.ErrInvalidRule) {
			t.Fatalf("AddRule(%+v) error = %v, want ErrInvalidRule", rule, err)
		}
	}
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}
}

func TestAddRuleRejectsDuplicateAndLimit(t *testing.T) {
	cfg := duckConfig()
	cfg.MaxRulesPerTarget = 1
	d := newDucker(t, cfg)
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("first rule rejected: %v", err)
	}
	if err := d.AddRule(voiceRule()); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate id error = %v, want ErrRuleExists", err)
	}
	second := voiceRule()
	second.ID = "r2"
	second.Source = "music"
	if err := d.AddRule(second); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("second rule on same target error = %v, want ErrRuleLimit", err)
	}
	third := voiceRule()
	third.ID = "r3"
	third.Target = "music"
	third.Source = "sfx"
	if err := d.AddRule(third); err != nil {
		t.Fatalf("rule on another target rejected: %v", err)
	}
	if got := d.Stats("voice").Rules; got != 1 {
		t.Fatalf("Stats(voice).Rules = %d, want 1", got)
	}
}

func TestPushLevelValidatesRange(t *testing.T) {
	d := newDucker(t, duckConfig())
	for _, level := range []float64{-0.1, 1.1, math.NaN()} {
		if err := d.PushLevel("sfx", level); !errors.Is(err, impl.ErrInvalidLevel) {
			t.Fatalf("PushLevel(%v) error = %v, want ErrInvalidLevel", level, err)
		}
	}
	if err := d.PushLevel("sfx", 0); err != nil {
		t.Fatalf("PushLevel(0) failed: %v", err)
	}
	if err := d.PushLevel("sfx", 1); err != nil {
		t.Fatalf("PushLevel(1) failed: %v", err)
	}
}

func TestTickRejectsNonPositiveDuration(t *testing.T) {
	d := newDucker(t, duckConfig())
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	for _, dt := range []int{0, -10} {
		if err := d.Tick(dt); !errors.Is(err, impl.ErrInvalidTick) {
			t.Fatalf("Tick(%d) error = %v, want ErrInvalidTick", dt, err)
		}
	}
	if got := d.Stats("voice").Ticks; got != 0 {
		t.Fatalf("Ticks = %d after rejected ticks, want 0", got)
	}
	if got := d.NowMs(); got != 0 {
		t.Fatalf("NowMs() = %d after rejected ticks, want 0", got)
	}
}

func TestAttackEnvelopeAdvancesPerTick(t *testing.T) {
	d := newDucker(t, duckConfig())
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	if err := d.PushLevel("sfx", 1); err != nil {
		t.Fatalf("PushLevel failed: %v", err)
	}
	if err := d.Tick(50); err != nil {
		t.Fatalf("Tick(50) failed: %v", err)
	}
	st, ok := d.RuleState("r1")
	if !ok {
		t.Fatal("RuleState(r1) missing after AddRule")
	}
	requireDuckNear(t, st.Envelope, 0.5, "envelope after one 50ms tick")
	requireDuckNear(t, st.Gain, 0.625, "rule gain after one 50ms tick")
	if !st.Triggered {
		t.Fatal("rule reported not triggered while the sidechain is above the threshold")
	}
	requireDuckNear(t, d.Stats("voice").Gain, 0.625, "bus gain after one tick")
	if got := d.ActiveDucks("voice"); got != 1 {
		t.Fatalf("ActiveDucks(voice) = %d, want 1", got)
	}
	if got := d.Stats("voice").Ducks; got != 1 {
		t.Fatalf("Stats(voice).Ducks = %d, want 1 edge", got)
	}
	if err := d.Tick(50); err != nil {
		t.Fatalf("Tick(50) second failed: %v", err)
	}
	st, _ = d.RuleState("r1")
	requireDuckNear(t, st.Envelope, 1, "envelope at the end of the attack")
	requireDuckNear(t, st.Gain, 0.25, "rule gain at full attack")
	if got := d.Stats("voice").Ducks; got != 1 {
		t.Fatalf("Stats(voice).Ducks = %d after holding the level, want the edge count 1", got)
	}
}

func TestReleaseReturnsToUnityAndRetriggers(t *testing.T) {
	d := newDucker(t, duckConfig())
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	if err := d.PushLevel("sfx", 1); err != nil {
		t.Fatalf("PushLevel failed: %v", err)
	}
	if err := d.Tick(100); err != nil {
		t.Fatalf("Tick(100) failed: %v", err)
	}
	if err := d.PushLevel("sfx", 0); err != nil {
		t.Fatalf("PushLevel(0) failed: %v", err)
	}
	if err := d.Tick(50); err != nil {
		t.Fatalf("Tick(50) release failed: %v", err)
	}
	st, _ := d.RuleState("r1")
	requireDuckNear(t, st.Envelope, 0.75, "envelope during release")
	requireDuckNear(t, st.Gain, 0.4375, "gain during release")
	if st.Triggered {
		t.Fatal("rule still reported triggered after the sidechain level dropped")
	}
	if err := d.Tick(200); err != nil {
		t.Fatalf("Tick(200) release failed: %v", err)
	}
	st, _ = d.RuleState("r1")
	requireDuckNear(t, st.Envelope, 0, "envelope after the release finished")
	requireDuckNear(t, st.Gain, 1, "gain after the release finished")
	if got := d.ActiveDucks("voice"); got != 0 {
		t.Fatalf("ActiveDucks(voice) = %d after full release, want 0", got)
	}
	if err := d.PushLevel("sfx", 1); err != nil {
		t.Fatalf("PushLevel re-trigger failed: %v", err)
	}
	if err := d.Tick(100); err != nil {
		t.Fatalf("Tick re-trigger failed: %v", err)
	}
	if got := d.Stats("voice").Ducks; got != 2 {
		t.Fatalf("Stats(voice).Ducks = %d after a second attack, want 2", got)
	}
}

func TestSamePriorityTakesDeepestDuck(t *testing.T) {
	d := newDucker(t, duckConfig())
	first := impl.DuckRule{ID: "a", Target: "bus", Source: "s1", Depth: 0.5, AttackMs: 100, ReleaseMs: 100, Priority: 2}
	second := impl.DuckRule{ID: "b", Target: "bus", Source: "s2", Depth: 0.2, AttackMs: 100, ReleaseMs: 100, Priority: 2}
	if err := d.AddRule(first); err != nil {
		t.Fatalf("AddRule(a) failed: %v", err)
	}
	if err := d.AddRule(second); err != nil {
		t.Fatalf("AddRule(b) failed: %v", err)
	}
	if err := d.PushLevel("s1", 1); err != nil {
		t.Fatalf("PushLevel(s1) failed: %v", err)
	}
	if err := d.PushLevel("s2", 1); err != nil {
		t.Fatalf("PushLevel(s2) failed: %v", err)
	}
	if err := d.Tick(100); err != nil {
		t.Fatalf("Tick(100) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.2, "bus gain with two equal-priority rules")
	if got := d.Stats("bus").Preempted; got != 0 {
		t.Fatalf("Preempted = %d for equal priorities, want 0", got)
	}
	if got := d.ActiveDucks("bus"); got != 2 {
		t.Fatalf("ActiveDucks(bus) = %d, want 2", got)
	}
}

func TestHigherPriorityPreemptsLowerRule(t *testing.T) {
	d := newDucker(t, duckConfig())
	winner := impl.DuckRule{ID: "a", Target: "bus", Source: "s1", Depth: 0.6, AttackMs: 100, ReleaseMs: 100, Priority: 5}
	loser := impl.DuckRule{ID: "b", Target: "bus", Source: "s2", Depth: 0.2, AttackMs: 100, ReleaseMs: 100, Priority: 1}
	if err := d.AddRule(winner); err != nil {
		t.Fatalf("AddRule(a) failed: %v", err)
	}
	if err := d.AddRule(loser); err != nil {
		t.Fatalf("AddRule(b) failed: %v", err)
	}
	if err := d.PushLevel("s1", 1); err != nil {
		t.Fatalf("PushLevel(s1) failed: %v", err)
	}
	if err := d.PushLevel("s2", 1); err != nil {
		t.Fatalf("PushLevel(s2) failed: %v", err)
	}
	if err := d.Tick(100); err != nil {
		t.Fatalf("Tick(100) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.6, "bus gain must follow the higher priority rule")
	if got := d.Stats("bus").Preempted; got != 1 {
		t.Fatalf("Preempted = %d, want 1 for the lower priority rule", got)
	}
	if got := d.ActiveDucks("bus"); got != 2 {
		t.Fatalf("ActiveDucks(bus) = %d, want both envelopes active", got)
	}
	winState, ok := d.RuleState("a")
	if !ok || winState.Preempted {
		t.Fatalf("RuleState(a) = %+v ok=%v, want an unopposed rule", winState, ok)
	}
	loserState, ok := d.RuleState("b")
	if !ok || !loserState.Preempted {
		t.Fatalf("RuleState(b) = %+v ok=%v, want the suppressed rule", loserState, ok)
	}
	requireDuckNear(t, loserState.Envelope, 1, "suppressed rule still advances its envelope")
}

func TestAutomationInterpolatesOverTime(t *testing.T) {
	d := newDucker(t, duckConfig())
	points := []impl.AutomationPoint{{AtMs: 0, Gain: 1.0}, {AtMs: 1000, Gain: 0.5}}
	if err := d.SetAutomation("bus", points); err != nil {
		t.Fatalf("SetAutomation failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 1.0, "automation gain at time zero")
	if err := d.Tick(500); err != nil {
		t.Fatalf("Tick(500) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.75, "automation gain halfway")
	if err := d.Tick(500); err != nil {
		t.Fatalf("Tick(500) second failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.5, "automation gain at the last point")
	if err := d.Tick(1000); err != nil {
		t.Fatalf("Tick(1000) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.5, "automation gain past the last point")
	if got := d.NowMs(); got != 2000 {
		t.Fatalf("NowMs() = %d, want 2000", got)
	}
}

func TestAutomationGainTakesMinimumWithDuck(t *testing.T) {
	d := newDucker(t, duckConfig())
	shallow := impl.DuckRule{ID: "a", Target: "a-bus", Source: "sa", Depth: 0.25, AttackMs: 100, ReleaseMs: 100, Priority: 1}
	deep := impl.DuckRule{ID: "b", Target: "b-bus", Source: "sb", Depth: 0.25, AttackMs: 100, ReleaseMs: 100, Priority: 1}
	if err := d.AddRule(shallow); err != nil {
		t.Fatalf("AddRule(a) failed: %v", err)
	}
	if err := d.AddRule(deep); err != nil {
		t.Fatalf("AddRule(b) failed: %v", err)
	}
	if err := d.SetAutomation("a-bus", []impl.AutomationPoint{{AtMs: 0, Gain: 0.4}, {AtMs: 1000, Gain: 0.4}}); err != nil {
		t.Fatalf("SetAutomation(a-bus) failed: %v", err)
	}
	if err := d.SetAutomation("b-bus", []impl.AutomationPoint{{AtMs: 0, Gain: 0.1}, {AtMs: 1000, Gain: 0.1}}); err != nil {
		t.Fatalf("SetAutomation(b-bus) failed: %v", err)
	}
	if err := d.PushLevel("sa", 1); err != nil {
		t.Fatalf("PushLevel(sa) failed: %v", err)
	}
	if err := d.PushLevel("sb", 1); err != nil {
		t.Fatalf("PushLevel(sb) failed: %v", err)
	}
	if err := d.Tick(100); err != nil {
		t.Fatalf("Tick(100) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("a-bus"), 0.25, "duck gain must beat the shallower automation")
	requireDuckNear(t, d.GainAt("b-bus"), 0.1, "automation must beat the shallower duck")
}

func TestSetAutomationValidatesCurve(t *testing.T) {
	d := newDucker(t, duckConfig())
	bad := [][]impl.AutomationPoint{
		{{AtMs: 100, Gain: 0.5}, {AtMs: 50, Gain: 0.6}},
		{{AtMs: 0, Gain: 0.5}, {AtMs: 0, Gain: 0.6}},
		{{AtMs: 0, Gain: 1.5}},
		{{AtMs: -1, Gain: 0.5}},
		{{AtMs: 0, Gain: math.NaN()}},
	}
	for _, points := range bad {
		if err := d.SetAutomation("bus", points); !errors.Is(err, impl.ErrInvalidAutomation) {
			t.Fatalf("SetAutomation(%+v) error = %v, want ErrInvalidAutomation", points, err)
		}
	}
	if err := d.SetAutomation("bus", []impl.AutomationPoint{{AtMs: 0, Gain: 0.5}}); err != nil {
		t.Fatalf("SetAutomation(single point) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 0.5, "single point automation gain")
	if err := d.SetAutomation("bus", nil); err != nil {
		t.Fatalf("SetAutomation(nil) failed: %v", err)
	}
	requireDuckNear(t, d.GainAt("bus"), 1, "gain after the automation curve was cleared")
}

func TestRemoveRuleRejectsUnknownAndDropsRule(t *testing.T) {
	d := newDucker(t, duckConfig())
	if err := d.RemoveRule("missing"); !errors.Is(err, impl.ErrRuleNotFound) {
		t.Fatalf("RemoveRule(missing) error = %v, want ErrRuleNotFound", err)
	}
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	if err := d.RemoveRule("r1"); err != nil {
		t.Fatalf("RemoveRule(r1) failed: %v", err)
	}
	if got := d.Stats("voice").Rules; got != 0 {
		t.Fatalf("Stats(voice).Rules = %d after removal, want 0", got)
	}
	if err := d.RemoveRule("r1"); !errors.Is(err, impl.ErrRuleNotFound) {
		t.Fatalf("second RemoveRule(r1) error = %v, want ErrRuleNotFound", err)
	}
}

func TestSnapshotRestoreKeepsEnvelopes(t *testing.T) {
	d := newDucker(t, duckConfig())
	if err := d.AddRule(voiceRule()); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	if err := d.SetAutomation("voice", []impl.AutomationPoint{{AtMs: 0, Gain: 0.8}, {AtMs: 100, Gain: 0.55}}); err != nil {
		t.Fatalf("SetAutomation failed: %v", err)
	}
	if err := d.PushLevel("sfx", 1); err != nil {
		t.Fatalf("PushLevel failed: %v", err)
	}
	if err := d.Tick(50); err != nil {
		t.Fatalf("Tick(50) failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newDucker(t, duckConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got, want := restored.NowMs(), d.NowMs(); got != want {
		t.Fatalf("restored NowMs = %d, want %d", got, want)
	}
	before, ok := d.RuleState("r1")
	if !ok {
		t.Fatal("RuleState(r1) missing")
	}
	after, ok := restored.RuleState("r1")
	if !ok {
		t.Fatal("restored RuleState(r1) missing")
	}
	requireDuckNear(t, after.Envelope, before.Envelope, "restored envelope")
	requireDuckNear(t, after.Gain, before.Gain, "restored rule gain")
	if got, want := restored.Stats("voice"), d.Stats("voice"); got != want {
		t.Fatalf("restored Stats = %+v, want %+v", got, want)
	}
	fresh := newDucker(t, duckConfig())
	if err := fresh.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentTicksAcrossBuses(t *testing.T) {
	d := newDucker(t, duckConfig())
	buses := []string{"bus-a", "bus-b", "bus-c", "bus-d"}
	for _, bus := range buses {
		rule := impl.DuckRule{
			ID:        "rule-" + bus,
			Target:    bus,
			Source:    "src-" + bus,
			Depth:     0.4,
			AttackMs:  100,
			ReleaseMs: 200,
			Priority:  1,
		}
		if err := d.AddRule(rule); err != nil {
			t.Fatalf("AddRule(%s) failed: %v", bus, err)
		}
	}

	var wg sync.WaitGroup
	for _, bus := range buses {
		bus := bus
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := 0; step < 10; step++ {
				if err := d.PushLevel("src-"+bus, 1); err != nil {
					t.Errorf("PushLevel(%s) failed: %v", bus, err)
					return
				}
				if err := d.Tick(25); err != nil {
					t.Errorf("Tick(25) failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	st := d.Stats("bus-a")
	if st.Ticks != 40 || st.ElapsedMs != 1000 {
		t.Fatalf("Stats(bus-a) = %+v, want Ticks=40 ElapsedMs=1000", st)
	}
	for _, bus := range buses {
		requireDuckNear(t, d.GainAt(bus), 0.4, "saturated duck gain on "+bus)
		if got := d.ActiveDucks(bus); got != 1 {
			t.Fatalf("ActiveDucks(%s) = %d, want 1", bus, got)
		}
	}
}
