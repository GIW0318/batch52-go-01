package task

import (
	"errors"
	"math"
	"testing"
	"time"

	impl "gsb/batch52-go-game-av2-02"
)

func duckerFixture(t *testing.T) *impl.VoicePriorityDucker {
	t.Helper()
	d := impl.NewVoicePriorityDucker(impl.Config{
		FrameRate:     1000,
		GatePriority:  5,
		AttackFrames:  10,
		ReleaseFrames: 10,
		HoldFrames:    20,
	})
	for _, b := range []struct{ id, kind string }{
		{"voice-a", impl.BusVoice},
		{"voice-b", impl.BusVoice},
		{"music", impl.BusMusic},
		{"sfx", impl.BusSFX},
	} {
		if err := d.AddBus(b.id, b.kind); err != nil {
			t.Fatalf("AddBus(%s) failed: %v", b.id, err)
		}
	}
	return d
}

func closeGain(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("gain = %v, want %v", got, want)
	}
}

func TestAddBusRejectsUnknownKind(t *testing.T) {
	d := impl.NewVoicePriorityDucker(impl.Config{FrameRate: 1000})

	if err := d.AddBus("", impl.BusMusic); !errors.Is(err, impl.ErrInvalidBusID) {
		t.Fatalf("blank bus id error = %v, want ErrInvalidBusID", err)
	}
	if err := d.AddBus("music", "dialog"); !errors.Is(err, impl.ErrInvalidBusKind) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidBusKind", err)
	}
	if err := d.AddBus("music", impl.BusMusic); err != nil {
		t.Fatalf("valid bus rejected: %v", err)
	}
}

func TestAddBusRejectsDuplicateAndOverLimit(t *testing.T) {
	d := duckerFixture(t)

	if err := d.AddBus("music", impl.BusSFX); !errors.Is(err, impl.ErrBusExists) {
		t.Fatalf("duplicate bus error = %v, want ErrBusExists", err)
	}
	for _, id := range []string{"b5", "b6", "b7", "b8"} {
		if err := d.AddBus(id, impl.BusSFX); err != nil {
			t.Fatalf("AddBus(%s) failed: %v", id, err)
		}
	}
	if err := d.AddBus("b9", impl.BusSFX); !errors.Is(err, impl.ErrBusLimit) {
		t.Fatalf("bus over limit error = %v, want ErrBusLimit", err)
	}
}

func TestSetRouteRejectsUnknownBusAndDepth(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetRoute("missing", "music", 0.5); !errors.Is(err, impl.ErrUnknownBus) {
		t.Fatalf("unknown source error = %v, want ErrUnknownBus", err)
	}
	if err := d.SetRoute("voice-a", "missing", 0.5); !errors.Is(err, impl.ErrUnknownBus) {
		t.Fatalf("unknown target error = %v, want ErrUnknownBus", err)
	}
	if err := d.SetRoute("voice-a", "music", 0); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("zero depth error = %v, want ErrInvalidDepth", err)
	}
	if err := d.SetRoute("voice-a", "music", 1.5); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("depth above one error = %v, want ErrInvalidDepth", err)
	}
	if err := d.SetRoute("voice-a", "music", 0.5); err != nil {
		t.Fatalf("valid route rejected: %v", err)
	}
}

func TestSetRouteRejectsCycleAndKeepsGraph(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetRoute("voice-a", "music", 0.5); err != nil {
		t.Fatalf("SetRoute failed: %v", err)
	}
	if err := d.SetRoute("music", "voice-a", 0.2); !errors.Is(err, impl.ErrRouteCycle) {
		t.Fatalf("cycle error = %v, want ErrRouteCycle", err)
	}
	routes := d.Routes()
	if len(routes) != 1 {
		t.Fatalf("routes after cycle rejection = %+v, want one route", routes)
	}
	if routes[0].Source != "voice-a" || routes[0].Target != "music" || routes[0].Depth != 0.5 {
		t.Fatalf("kept route = %+v, want voice-a->music at 0.5", routes[0])
	}
	if err := d.SetRoute("sfx", "sfx", 0.2); !errors.Is(err, impl.ErrRouteCycle) {
		t.Fatalf("self route error = %v, want ErrRouteCycle", err)
	}
}

func TestTalkerBelowGatePriorityDoesNotDuck(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetRoute("voice-a", "music", 0.5); err != nil {
		t.Fatalf("SetRoute failed: %v", err)
	}
	if err := d.OpenTalker("voice-a", 3); err != nil {
		t.Fatalf("OpenTalker failed: %v", err)
	}
	if _, err := d.Process(15); err != nil {
		t.Fatalf("Process failed: %v", err)
	}
	g, err := d.Gain("music", 14)
	if err != nil {
		t.Fatalf("Gain failed: %v", err)
	}
	closeGain(t, g, 1.0)
}

func TestOpenTalkerRejectsDuplicateAndOverLimit(t *testing.T) {
	d := duckerFixture(t)

	if err := d.OpenTalker("voice-a", 10); err != nil {
		t.Fatalf("OpenTalker failed: %v", err)
	}
	if err := d.OpenTalker("voice-a", 10); !errors.Is(err, impl.ErrTalkerExists) {
		t.Fatalf("duplicate talker error = %v, want ErrTalkerExists", err)
	}
	if err := d.SetLimits(impl.Limits{MaxBuses: 8, MaxTalkers: 2, MaxStep: 1}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if err := d.OpenTalker("voice-b", 10); err != nil {
		t.Fatalf("OpenTalker(voice-b) failed: %v", err)
	}
	if err := d.AddBus("voice-c", impl.BusVoice); err != nil {
		t.Fatalf("AddBus(voice-c) failed: %v", err)
	}
	if err := d.OpenTalker("voice-c", 10); !errors.Is(err, impl.ErrTalkerLimit) {
		t.Fatalf("talker over limit error = %v, want ErrTalkerLimit", err)
	}
}

func TestCloseTalkerRejectsUnknown(t *testing.T) {
	d := duckerFixture(t)

	if err := d.CloseTalker("voice-a"); !errors.Is(err, impl.ErrUnknownTalker) {
		t.Fatalf("close closed talker error = %v, want ErrUnknownTalker", err)
	}
	if err := d.OpenTalker("voice-a", 10); err != nil {
		t.Fatalf("OpenTalker failed: %v", err)
	}
	if err := d.CloseTalker("voice-a"); err != nil {
		t.Fatalf("CloseTalker failed: %v", err)
	}
	if err := d.CloseTalker("voice-a"); !errors.Is(err, impl.ErrUnknownTalker) {
		t.Fatalf("second close error = %v, want ErrUnknownTalker", err)
	}
}

func TestTwoTalkersUseDeepestDuckNotProduct(t *testing.T) {
	d := impl.NewVoicePriorityDucker(impl.Config{
		FrameRate:     1000,
		GatePriority:  5,
		AttackFrames:  1,
		ReleaseFrames: 10,
		HoldFrames:    20,
	})
	for _, b := range []struct{ id, kind string }{
		{"voice-a", impl.BusVoice},
		{"voice-b", impl.BusVoice},
		{"music", impl.BusMusic},
	} {
		if err := d.AddBus(b.id, b.kind); err != nil {
			t.Fatalf("AddBus(%s) failed: %v", b.id, err)
		}
	}
	if err := d.SetRoute("voice-a", "music", 0.6); err != nil {
		t.Fatalf("SetRoute(voice-a) failed: %v", err)
	}
	if err := d.SetRoute("voice-b", "music", 0.3); err != nil {
		t.Fatalf("SetRoute(voice-b) failed: %v", err)
	}
	if err := d.OpenTalker("voice-a", 10); err != nil {
		t.Fatalf("OpenTalker(voice-a) failed: %v", err)
	}
	if err := d.OpenTalker("voice-b", 9); err != nil {
		t.Fatalf("OpenTalker(voice-b) failed: %v", err)
	}
	if _, err := d.Process(1); err != nil {
		t.Fatalf("Process failed: %v", err)
	}
	g, err := d.Gain("music", 0)
	if err != nil {
		t.Fatalf("Gain failed: %v", err)
	}
	closeGain(t, g, 0.4)
}

func TestProcessRejectsNonPositiveFrames(t *testing.T) {
	d := duckerFixture(t)

	if _, err := d.Process(0); !errors.Is(err, impl.ErrInvalidFrames) {
		t.Fatalf("zero frames error = %v, want ErrInvalidFrames", err)
	}
	if _, err := d.Process(-2); !errors.Is(err, impl.ErrInvalidFrames) {
		t.Fatalf("negative frames error = %v, want ErrInvalidFrames", err)
	}
	if _, err := d.Process(1); err != nil {
		t.Fatalf("valid frames rejected: %v", err)
	}
}

func TestGainRejectsFutureAndUnknownFrames(t *testing.T) {
	d := duckerFixture(t)

	if _, err := d.Process(2); err != nil {
		t.Fatalf("Process failed: %v", err)
	}
	if _, err := d.Gain("music", 2); !errors.Is(err, impl.ErrFutureFrame) {
		t.Fatalf("future gain error = %v, want ErrFutureFrame", err)
	}
	if _, err := d.Gain("music", -1); !errors.Is(err, impl.ErrFrameUnavailable) {
		t.Fatalf("negative frame error = %v, want ErrFrameUnavailable", err)
	}
	if _, err := d.Gain("missing", 0); !errors.Is(err, impl.ErrUnknownBus) {
		t.Fatalf("unknown bus gain error = %v, want ErrUnknownBus", err)
	}
}

func TestSetHoldRejectsNegativeDuration(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetHold(-time.Millisecond); !errors.Is(err, impl.ErrInvalidHold) {
		t.Fatalf("negative hold error = %v, want ErrInvalidHold", err)
	}
	if err := d.SetHold(50 * time.Millisecond); err != nil {
		t.Fatalf("valid hold rejected: %v", err)
	}
}

func TestSetLimitsRejectsInvalidValues(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetLimits(impl.Limits{MaxBuses: 0, MaxTalkers: 2, MaxStep: 1}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero buses error = %v, want ErrInvalidLimits", err)
	}
	if err := d.SetLimits(impl.Limits{MaxBuses: 4, MaxTalkers: 0, MaxStep: 1}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero talkers error = %v, want ErrInvalidLimits", err)
	}
	if err := d.SetLimits(impl.Limits{MaxBuses: 4, MaxTalkers: 2, MaxStep: 1.5}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("step above one error = %v, want ErrInvalidLimits", err)
	}
	if err := d.SetLimits(impl.Limits{MaxBuses: 4, MaxTalkers: 2, MaxStep: 0.25}); err != nil {
		t.Fatalf("valid limits rejected: %v", err)
	}
}

func TestMaxStepCapsSingleFrameChange(t *testing.T) {
	d := impl.NewVoicePriorityDucker(impl.Config{
		FrameRate:     1000,
		GatePriority:  5,
		AttackFrames:  1,
		ReleaseFrames: 1,
		HoldFrames:    10,
	})
	if err := d.AddBus("voice-a", impl.BusVoice); err != nil {
		t.Fatalf("AddBus failed: %v", err)
	}
	if err := d.AddBus("music", impl.BusMusic); err != nil {
		t.Fatalf("AddBus failed: %v", err)
	}
	if err := d.SetLimits(impl.Limits{MaxBuses: 8, MaxTalkers: 4, MaxStep: 0.1}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if err := d.SetRoute("voice-a", "music", 1.0); err != nil {
		t.Fatalf("SetRoute failed: %v", err)
	}
	if err := d.OpenTalker("voice-a", 10); err != nil {
		t.Fatalf("OpenTalker failed: %v", err)
	}
	if _, err := d.Process(1); err != nil {
		t.Fatalf("Process failed: %v", err)
	}
	g, err := d.Gain("music", 0)
	if err != nil {
		t.Fatalf("Gain failed: %v", err)
	}
	closeGain(t, g, 0.9)
}

func TestMuteBusRejectsUnknownAndReportsState(t *testing.T) {
	d := duckerFixture(t)

	if err := d.MuteBus("missing", true); !errors.Is(err, impl.ErrUnknownBus) {
		t.Fatalf("unknown mute error = %v, want ErrUnknownBus", err)
	}
	if err := d.MuteBus("music", true); err != nil {
		t.Fatalf("MuteBus failed: %v", err)
	}
	st, err := d.Status("music")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if !st.Muted || st.Kind != impl.BusMusic || st.ID != "music" {
		t.Fatalf("bus status = %+v, want muted music bus", st)
	}
}

func TestSnapshotRestorePreservesAttackProgress(t *testing.T) {
	d := duckerFixture(t)

	if err := d.SetRoute("voice-a", "music", 0.5); err != nil {
		t.Fatalf("SetRoute failed: %v", err)
	}
	if err := d.OpenTalker("voice-a", 10); err != nil {
		t.Fatalf("OpenTalker failed: %v", err)
	}
	if _, err := d.Process(4); err != nil {
		t.Fatalf("Process failed: %v", err)
	}
	snap, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}
	restored := impl.NewVoicePriorityDucker(impl.Config{
		FrameRate:     1000,
		GatePriority:  5,
		AttackFrames:  10,
		ReleaseFrames: 10,
		HoldFrames:    20,
	})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st, err := restored.Status("music")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	closeGain(t, st.Gain, 0.8)
	if _, err := d.Process(1); err != nil {
		t.Fatalf("Process(original) failed: %v", err)
	}
	if _, err := restored.Process(1); err != nil {
		t.Fatalf("Process(restored) failed: %v", err)
	}
	left, err := d.Gain("music", 4)
	if err != nil {
		t.Fatalf("Gain(original) failed: %v", err)
	}
	right, err := restored.Gain("music", 4)
	if err != nil {
		t.Fatalf("Gain(restored) failed: %v", err)
	}
	closeGain(t, left, 0.75)
	closeGain(t, right, 0.75)
}
