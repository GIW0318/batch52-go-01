package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-av-03"
)

func edlConfig() impl.EDLConfig {
	return impl.EDLConfig{MaxClips: 8, Ripple: false}
}

func newEDL(t *testing.T, cfg impl.EDLConfig) *impl.EditDecisionList {
	t.Helper()
	e, err := impl.NewEditDecisionList(cfg)
	if err != nil {
		t.Fatalf("NewEditDecisionList(%+v) failed: %v", cfg, err)
	}
	if e == nil {
		t.Fatalf("NewEditDecisionList(%+v) returned nil", cfg)
	}
	return e
}

func plainClip(id string, frames int) impl.Clip {
	return impl.Clip{ID: id, SourceIn: 0, SourceOut: frames, RateNum: 1, RateDen: 1}
}

func mustAppend(t *testing.T, e *impl.EditDecisionList, clip impl.Clip) {
	t.Helper()
	if err := e.Append(clip); err != nil {
		t.Fatalf("Append(%s) failed: %v", clip.ID, err)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	for _, cfg := range []impl.EDLConfig{{MaxClips: 0}, {MaxClips: -3}} {
		if _, err := impl.NewEditDecisionList(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewEditDecisionList(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	if _, err := impl.NewEditDecisionList(edlConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestAppendRejectsInvalidClip(t *testing.T) {
	e := newEDL(t, edlConfig())
	bad := []impl.Clip{
		{ID: "", SourceIn: 0, SourceOut: 10, RateNum: 1, RateDen: 1},
		{ID: "a", SourceIn: 10, SourceOut: 10, RateNum: 1, RateDen: 1},
		{ID: "a", SourceIn: 10, SourceOut: 5, RateNum: 1, RateDen: 1},
		{ID: "a", SourceIn: 0, SourceOut: 10, RateNum: 0, RateDen: 1},
		{ID: "a", SourceIn: 0, SourceOut: 10, RateNum: 1, RateDen: 0},
	}
	for _, clip := range bad {
		if err := e.Append(clip); !errors.Is(err, impl.ErrInvalidClip) {
			t.Fatalf("Append(%+v) error = %v, want ErrInvalidClip", clip, err)
		}
	}
	mustAppend(t, e, plainClip("a", 10))
	if got := e.ClipCount(); got != 1 {
		t.Fatalf("ClipCount() = %d, want 1", got)
	}
}

func TestAppendEnforcesClipLimit(t *testing.T) {
	cfg := edlConfig()
	cfg.MaxClips = 2
	e := newEDL(t, cfg)
	mustAppend(t, e, plainClip("a", 10))
	mustAppend(t, e, plainClip("b", 10))
	if err := e.Append(plainClip("c", 10)); !errors.Is(err, impl.ErrClipLimit) {
		t.Fatalf("third Append error = %v, want ErrClipLimit", err)
	}
	if got := e.ClipCount(); got != 2 {
		t.Fatalf("ClipCount() = %d after rejected Append, want 2", got)
	}
}

func TestPlacementsUseCeilForVariableRate(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, impl.Clip{ID: "a", SourceIn: 0, SourceOut: 100, RateNum: 3, RateDen: 2})
	mustAppend(t, e, impl.Clip{ID: "b", SourceIn: 0, SourceOut: 100, RateNum: 2, RateDen: 1})
	placements := e.Placements()
	if len(placements) != 2 {
		t.Fatalf("Placements() returned %d entries, want 2", len(placements))
	}
	if placements[0].Frames != 67 || placements[0].OutStart != 0 || placements[0].OutEnd != 67 {
		t.Fatalf("first placement = %+v, want 67 output frames", placements[0])
	}
	if placements[1].Frames != 50 || placements[1].OutStart != 67 || placements[1].OutEnd != 117 {
		t.Fatalf("second placement = %+v, want 50 output frames at 67", placements[1])
	}
	if got := e.Duration(); got != 117 {
		t.Fatalf("Duration() = %d, want 117", got)
	}
}

func TestTransitionOverlapShiftsIncomingStart(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 10}); err != nil {
		t.Fatalf("SetTransition failed: %v", err)
	}
	placements := e.Placements()
	if placements[1].OutStart != 90 || placements[1].OutEnd != 190 || placements[1].Overlap != 10 {
		t.Fatalf("incoming placement = %+v, want [90,190) with overlap 10", placements[1])
	}
	if placements[0].OutEnd != 100 || placements[0].Overlap != 0 {
		t.Fatalf("first placement = %+v, want [0,100) without overlap", placements[0])
	}
	if got := e.Duration(); got != 190 {
		t.Fatalf("Duration() = %d, want 190", got)
	}
}

func TestTransitionLengthValidated(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 50}); err != nil {
		t.Fatalf("SetTransition(50) rejected: %v", err)
	}
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 51}); !errors.Is(err, impl.ErrTransitionTooLong) {
		t.Fatalf("SetTransition(51) error = %v, want ErrTransitionTooLong", err)
	}
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: -1}); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("negative transition error = %v, want ErrInvalidTransition", err)
	}
	if err := e.SetTransition(1, impl.Transition{Kind: "cut", Frames: 5}); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("cut with frames error = %v, want ErrInvalidTransition", err)
	}
	if err := e.SetTransition(0, impl.Transition{Kind: "dissolve", Frames: 5}); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("SetTransition(0) error = %v, want ErrIndexOutOfRange", err)
	}
	if err := e.SetTransition(9, impl.Transition{Kind: "dissolve", Frames: 5}); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("SetTransition(9) error = %v, want ErrIndexOutOfRange", err)
	}
}

func TestOutputFrameAtPrefersIncomingClip(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 10}); err != nil {
		t.Fatalf("SetTransition failed: %v", err)
	}
	if p, ok := e.OutputFrameAt(95); !ok || p.ID != "b" {
		t.Fatalf("OutputFrameAt(95) = %+v ok=%v, want clip b", p, ok)
	}
	if p, ok := e.OutputFrameAt(89); !ok || p.ID != "a" {
		t.Fatalf("OutputFrameAt(89) = %+v ok=%v, want clip a", p, ok)
	}
	if p, ok := e.OutputFrameAt(189); !ok || p.ID != "b" {
		t.Fatalf("OutputFrameAt(189) = %+v ok=%v, want clip b", p, ok)
	}
	if _, ok := e.OutputFrameAt(190); ok {
		t.Fatal("OutputFrameAt(190) reported a clip past the timeline end")
	}
	if _, ok := e.OutputFrameAt(-1); ok {
		t.Fatal("OutputFrameAt(-1) reported a clip")
	}
}

func TestSourceAtMapsVariableRate(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, impl.Clip{ID: "a", SourceIn: 100, SourceOut: 200, RateNum: 2, RateDen: 1})
	cases := []struct {
		out    int
		source int
	}{
		{0, 100},
		{10, 120},
		{49, 198},
	}
	for _, c := range cases {
		got, ok := e.SourceAt(c.out)
		if !ok || got.SourceFrame != c.source || got.ClipIndex != 0 {
			t.Fatalf("SourceAt(%d) = %+v ok=%v, want source %d", c.out, got, ok, c.source)
		}
	}
	if _, ok := e.SourceAt(50); ok {
		t.Fatal("SourceAt(50) reported a frame past the timeline end")
	}
}

func TestInsertRecomputesLaterPlacements(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	mustAppend(t, e, plainClip("c", 100))
	if err := e.Insert(1, plainClip("d", 50)); err != nil {
		t.Fatalf("Insert(1) failed: %v", err)
	}
	placements := e.Placements()
	if len(placements) != 4 {
		t.Fatalf("Placements() returned %d entries, want 4", len(placements))
	}
	wantIDs := []string{"a", "d", "b", "c"}
	wantStarts := []int{0, 100, 150, 250}
	for i := range wantIDs {
		if placements[i].ID != wantIDs[i] || placements[i].OutStart != wantStarts[i] {
			t.Fatalf("placement %d = %+v, want id %s at %d", i, placements[i], wantIDs[i], wantStarts[i])
		}
	}
	if got := e.Duration(); got != 350 {
		t.Fatalf("Duration() = %d, want 350", got)
	}
	if err := e.Insert(9, plainClip("z", 10)); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Insert(9) error = %v, want ErrIndexOutOfRange", err)
	}
}

func TestRemoveRippleShiftsFollowingClips(t *testing.T) {
	cfg := edlConfig()
	cfg.Ripple = true
	e := newEDL(t, cfg)
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	mustAppend(t, e, plainClip("c", 100))
	if err := e.Remove(1); err != nil {
		t.Fatalf("Remove(1) failed: %v", err)
	}
	placements := e.Placements()
	if len(placements) != 2 || placements[1].ID != "c" || placements[1].OutStart != 100 {
		t.Fatalf("placements after ripple remove = %+v", placements)
	}
	if got := e.Duration(); got != 200 {
		t.Fatalf("Duration() = %d, want 200", got)
	}
	if p, ok := e.OutputFrameAt(150); !ok || p.ID != "c" {
		t.Fatalf("OutputFrameAt(150) = %+v ok=%v, want clip c", p, ok)
	}
}

func TestRemovePreserveLeavesGap(t *testing.T) {
	cfg := edlConfig()
	cfg.Ripple = false
	e := newEDL(t, cfg)
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	mustAppend(t, e, plainClip("c", 100))
	if err := e.Remove(1); err != nil {
		t.Fatalf("Remove(1) failed: %v", err)
	}
	if got := e.Duration(); got != 300 {
		t.Fatalf("Duration() = %d, want the gap preserved at 300", got)
	}
	if _, ok := e.OutputFrameAt(150); ok {
		t.Fatal("OutputFrameAt(150) reported a clip inside the preserved gap")
	}
	if p, ok := e.OutputFrameAt(250); !ok || p.ID != "c" {
		t.Fatalf("OutputFrameAt(250) = %+v ok=%v, want clip c", p, ok)
	}
	if got := e.ClipCount(); got != 2 {
		t.Fatalf("ClipCount() = %d, want 2", got)
	}
}

func TestSpliceTightensEvenWhenPreserve(t *testing.T) {
	cfg := edlConfig()
	cfg.Ripple = false
	e := newEDL(t, cfg)
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	mustAppend(t, e, plainClip("c", 100))
	if err := e.Splice(1); err != nil {
		t.Fatalf("Splice(1) failed: %v", err)
	}
	if got := e.Duration(); got != 200 {
		t.Fatalf("Duration() = %d after Splice, want 200", got)
	}
	if p, ok := e.OutputFrameAt(150); !ok || p.ID != "c" {
		t.Fatalf("OutputFrameAt(150) = %+v ok=%v, want clip c", p, ok)
	}
	if err := e.Splice(5); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Splice(5) error = %v, want ErrIndexOutOfRange", err)
	}
}

func TestValidateReportsFirstOffendingIndex(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, plainClip("b", 100))
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 10}); err != nil {
		t.Fatalf("SetTransition failed: %v", err)
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("Validate() on a healthy timeline = %v, want nil", err)
	}

	mustAppend(t, e, plainClip("c", 100))
	if err := e.SetTransition(2, impl.Transition{Kind: "dissolve", Frames: 40}); err != nil {
		t.Fatalf("SetTransition(2) failed: %v", err)
	}
	if err := e.Insert(2, plainClip("short", 20)); err != nil {
		t.Fatalf("Insert(short) failed: %v", err)
	}
	err := e.Validate()
	if err == nil {
		t.Fatal("Validate() accepted a transition longer than half of the shorter neighbour")
	}
	var invalid *impl.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("Validate() error type = %T, want *ValidationError", err)
	}
	if invalid.Index != 3 {
		t.Fatalf("ValidationError.Index = %d, want 3", invalid.Index)
	}
	if invalid.Reason == "" {
		t.Fatal("ValidationError.Reason is empty")
	}
}

func TestSnapshotRestorePreservesTimeline(t *testing.T) {
	e := newEDL(t, edlConfig())
	mustAppend(t, e, plainClip("a", 100))
	mustAppend(t, e, impl.Clip{ID: "b", SourceIn: 50, SourceOut: 150, RateNum: 2, RateDen: 1})
	if err := e.SetTransition(1, impl.Transition{Kind: "dissolve", Frames: 12}); err != nil {
		t.Fatalf("SetTransition failed: %v", err)
	}
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newEDL(t, edlConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !reflect.DeepEqual(restored.Placements(), e.Placements()) {
		t.Fatalf("restored Placements() = %+v, want %+v", restored.Placements(), e.Placements())
	}
	if got, want := restored.Duration(), e.Duration(); got != want {
		t.Fatalf("restored Duration() = %d, want %d", got, want)
	}
	before, ok := e.SourceAt(95)
	if !ok {
		t.Fatal("SourceAt(95) missing on the original timeline")
	}
	after, ok := restored.SourceAt(95)
	if !ok || after != before {
		t.Fatalf("restored SourceAt(95) = %+v ok=%v, want %+v", after, ok, before)
	}
	fresh := newEDL(t, edlConfig())
	if err := fresh.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentAppendKeepsTimeline(t *testing.T) {
	cfg := edlConfig()
	cfg.MaxClips = 64
	e := newEDL(t, cfg)

	stop := make(chan struct{})
	var reader sync.WaitGroup
	reader.Add(1)
	go func() {
		defer reader.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = e.Duration()
				_, _ = e.OutputFrameAt(5)
			}
		}
	}()

	var writers sync.WaitGroup
	for g := 0; g < 8; g++ {
		g := g
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := 0; i < 8; i++ {
				clip := plainClip("clip", 10)
				clip.ID = clip.ID + string(rune('a'+g)) + string(rune('a'+i))
				if err := e.Append(clip); err != nil {
					t.Errorf("concurrent Append failed: %v", err)
					return
				}
			}
		}()
	}
	writers.Wait()
	close(stop)
	reader.Wait()

	if got := e.ClipCount(); got != 64 {
		t.Fatalf("ClipCount() = %d, want 64", got)
	}
	if got := e.Duration(); got != 640 {
		t.Fatalf("Duration() = %d, want 640", got)
	}
	if got := len(e.Placements()); got != 64 {
		t.Fatalf("len(Placements()) = %d, want 64", got)
	}
}
