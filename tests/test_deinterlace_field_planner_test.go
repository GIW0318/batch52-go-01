package task

import (
	"errors"
	"math"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-av-05"
)

func plannerConfig() impl.PlannerConfig {
	return impl.PlannerConfig{
		MinFramesForOrder: 4,
		OrderFlipRun:      3,
		MotionThreshold:   2,
		MaxStats:          32,
		CadenceRun:        10,
	}
}

func newPlanner(t *testing.T, cfg impl.PlannerConfig) *impl.DeinterlaceFieldPlanner {
	t.Helper()
	p, err := impl.NewDeinterlaceFieldPlanner(cfg)
	if err != nil {
		t.Fatalf("NewDeinterlaceFieldPlanner(%+v) failed: %v", cfg, err)
	}
	if p == nil {
		t.Fatalf("NewDeinterlaceFieldPlanner(%+v) returned nil", cfg)
	}
	return p
}

func makeField(frame int, top bool, ts int64, blocks []float64) impl.Field {
	return impl.Field{FrameID: frame, Top: top, TimestampMs: ts, Blocks: blocks}
}

func pushFrame(t *testing.T, p *impl.DeinterlaceFieldPlanner, frame int, topBlocks, bottomBlocks []float64) {
	t.Helper()
	base := int64(frame) * 40
	if err := p.PushField(makeField(frame, true, base, topBlocks)); err != nil {
		t.Fatalf("PushField(frame %d top) failed: %v", frame, err)
	}
	if err := p.PushField(makeField(frame, false, base+20, bottomBlocks)); err != nil {
		t.Fatalf("PushField(frame %d bottom) failed: %v", frame, err)
	}
}

func pushFrameWithRepeat(t *testing.T, p *impl.DeinterlaceFieldPlanner, frame int, repeat bool) {
	t.Helper()
	pushFrameCadence(t, p, frame, false, repeat)
}

func pushFrameCadence(t *testing.T, p *impl.DeinterlaceFieldPlanner, frame int, repeatTop, repeatBottom bool) {
	t.Helper()
	base := int64(frame) * 40
	top := makeField(frame, true, base, []float64{1, 1})
	top.Repeat = repeatTop
	if err := p.PushField(top); err != nil {
		t.Fatalf("PushField(frame %d top) failed: %v", frame, err)
	}
	bottom := makeField(frame, false, base+20, []float64{1, 1})
	bottom.Repeat = repeatBottom
	if err := p.PushField(bottom); err != nil {
		t.Fatalf("PushField(frame %d bottom) failed: %v", frame, err)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	bad := []impl.PlannerConfig{
		{MinFramesForOrder: 1, OrderFlipRun: 2, MotionThreshold: 1, MaxStats: 8, CadenceRun: 10},
		{MinFramesForOrder: 4, OrderFlipRun: 0, MotionThreshold: 1, MaxStats: 8, CadenceRun: 10},
		{MinFramesForOrder: 4, OrderFlipRun: 2, MotionThreshold: -0.5, MaxStats: 8, CadenceRun: 10},
		{MinFramesForOrder: 4, OrderFlipRun: 2, MotionThreshold: math.NaN(), MaxStats: 8, CadenceRun: 10},
		{MinFramesForOrder: 4, OrderFlipRun: 2, MotionThreshold: 1, MaxStats: 0, CadenceRun: 10},
		{MinFramesForOrder: 4, OrderFlipRun: 2, MotionThreshold: 1, MaxStats: 8, CadenceRun: 4},
	}
	for _, cfg := range bad {
		if _, err := impl.NewDeinterlaceFieldPlanner(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewDeinterlaceFieldPlanner(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	if _, err := impl.NewDeinterlaceFieldPlanner(plannerConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestSetThresholdsValidates(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	bad := plannerConfig()
	bad.MaxStats = 0
	if err := p.SetThresholds(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("SetThresholds(invalid) error = %v, want ErrInvalidConfig", err)
	}
	raised := plannerConfig()
	raised.MotionThreshold = 5
	if err := p.SetThresholds(raised); err != nil {
		t.Fatalf("SetThresholds(valid) failed: %v", err)
	}
	pushFrame(t, p, 0, []float64{4, 4}, []float64{4, 4})
	mode, ok := p.ModeForFrame(0)
	if !ok || mode != impl.ModeWeave {
		t.Fatalf("ModeForFrame(0) = %q ok=%v, want weave under the raised threshold", mode, ok)
	}
}

func TestPushFieldValidates(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	if err := p.PushField(impl.Field{FrameID: -1, Top: true, TimestampMs: 0, Blocks: []float64{1}}); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("negative frame id error = %v, want ErrInvalidField", err)
	}
	if err := p.PushField(impl.Field{FrameID: 0, Top: true, TimestampMs: -1, Blocks: []float64{1}}); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("negative timestamp error = %v, want ErrInvalidField", err)
	}
	if err := p.PushField(impl.Field{FrameID: 0, Top: true, TimestampMs: 0}); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("empty blocks error = %v, want ErrInvalidField", err)
	}
	if err := p.PushField(impl.Field{FrameID: 0, Top: true, TimestampMs: 0, Blocks: []float64{-1}}); !errors.Is(err, impl.ErrInvalidMotion) {
		t.Fatalf("negative block error = %v, want ErrInvalidMotion", err)
	}
	if err := p.PushField(makeField(0, true, 0, []float64{1})); err != nil {
		t.Fatalf("valid field rejected: %v", err)
	}
	if got := p.Stats().Fields; got != 1 {
		t.Fatalf("Stats().Fields = %d, want 1", got)
	}
	if err := p.PushField(makeField(0, true, 0, []float64{1})); !errors.Is(err, impl.ErrDuplicateField) {
		t.Fatalf("duplicate field error = %v, want ErrDuplicateField", err)
	}
}

func TestMotionMedianOddAndEven(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	median, err := p.MotionMedian([]float64{3, 1, 2})
	if err != nil {
		t.Fatalf("MotionMedian(odd) failed: %v", err)
	}
	if math.Abs(median-2) > 1e-9 {
		t.Fatalf("MotionMedian([3,1,2]) = %v, want 2", median)
	}
	median, err = p.MotionMedian([]float64{4, 1, 3, 2})
	if err != nil {
		t.Fatalf("MotionMedian(even) failed: %v", err)
	}
	if math.Abs(median-2.5) > 1e-9 {
		t.Fatalf("MotionMedian([4,1,3,2]) = %v, want 2.5", median)
	}
	if _, err := p.MotionMedian(nil); !errors.Is(err, impl.ErrNoBlocks) {
		t.Fatalf("MotionMedian(nil) error = %v, want ErrNoBlocks", err)
	}
	if _, err := p.MotionMedian([]float64{-1, 2}); !errors.Is(err, impl.ErrInvalidMotion) {
		t.Fatalf("MotionMedian(negative) error = %v, want ErrInvalidMotion", err)
	}
	if _, err := p.MotionMedian([]float64{1, math.NaN()}); !errors.Is(err, impl.ErrInvalidMotion) {
		t.Fatalf("MotionMedian(NaN) error = %v, want ErrInvalidMotion", err)
	}
}

func TestOrderUnknownBeforeMinFrames(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	pushFrame(t, p, 0, []float64{1}, []float64{1})
	pushFrame(t, p, 1, []float64{1}, []float64{1})
	if order, ok := p.FieldOrder(); ok || order != "" {
		t.Fatalf("FieldOrder() = (%q,%v), want unknown before the minimum frame count", order, ok)
	}
	if got := p.Stats().Order; got != "" {
		t.Fatalf("Stats().Order = %q, want empty while undecided", got)
	}
}

func TestOrderConfirmedAfterMinFrames(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	for i := 0; i < 4; i++ {
		pushFrame(t, p, i, []float64{1}, []float64{1})
	}
	order, ok := p.FieldOrder()
	if !ok || order != impl.OrderTFF {
		t.Fatalf("FieldOrder() = (%q,%v), want tff", order, ok)
	}
	st := p.Stats()
	if st.Order != impl.OrderTFF || math.Abs(st.Confidence-1) > 1e-9 {
		t.Fatalf("Stats() = %+v, want order tff with full confidence", st)
	}
}

func TestOrderFlipNeedsRunOfContradictions(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	for i := 0; i < 4; i++ {
		pushFrame(t, p, i, []float64{1}, []float64{1})
	}
	pushReversed := func(frame int) {
		t.Helper()
		base := int64(frame) * 40
		if err := p.PushField(makeField(frame, false, base, []float64{1})); err != nil {
			t.Fatalf("PushField reversed bottom failed: %v", err)
		}
		if err := p.PushField(makeField(frame, true, base+20, []float64{1})); err != nil {
			t.Fatalf("PushField reversed top failed: %v", err)
		}
	}
	pushReversed(10)
	if order, _ := p.FieldOrder(); order != impl.OrderTFF {
		t.Fatalf("FieldOrder() after one contradiction = %q, want tff", order)
	}
	pushReversed(11)
	if order, _ := p.FieldOrder(); order != impl.OrderTFF {
		t.Fatalf("FieldOrder() after two contradictions = %q, want tff", order)
	}
	pushReversed(12)
	if order, _ := p.FieldOrder(); order != impl.OrderBFF {
		t.Fatalf("FieldOrder() after three contradictions = %q, want bff", order)
	}
}

func TestModeWeaveForStaticFrame(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	pushFrame(t, p, 0, []float64{1, 1, 1, 1}, []float64{1, 1, 1, 1})
	mode, ok := p.ModeForFrame(0)
	if !ok || mode != impl.ModeWeave {
		t.Fatalf("ModeForFrame(0) = (%q,%v), want weave", mode, ok)
	}
	if got := p.Stats().Weave; got != 1 {
		t.Fatalf("Stats().Weave = %d, want 1", got)
	}
	if _, ok := p.ModeForFrame(9); ok {
		t.Fatal("ModeForFrame(9) reported a frame that was never pushed")
	}
}

func TestModeBobForMovingFrame(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	pushFrame(t, p, 0, []float64{10, 10, 10}, []float64{9, 9, 9})
	mode, ok := p.ModeForFrame(0)
	if !ok || mode != impl.ModeBob {
		t.Fatalf("ModeForFrame(0) = (%q,%v), want bob", mode, ok)
	}
	if got := p.Stats().Bob; got != 1 {
		t.Fatalf("Stats().Bob = %d, want 1", got)
	}
}

func TestRepeatedFrameReusesPrevious(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	pushFrameWithRepeat(t, p, 0, false)
	pushFrameWithRepeat(t, p, 1, true)
	first, ok := p.ModeForFrame(0)
	if !ok || first != impl.ModeWeave {
		t.Fatalf("ModeForFrame(0) = (%q,%v), want weave", first, ok)
	}
	second, ok := p.ModeForFrame(1)
	if !ok || second != impl.ModeReusePrev {
		t.Fatalf("ModeForFrame(1) = (%q,%v), want reuse_prev", second, ok)
	}
	if got := p.Stats().Reuse; got != 1 {
		t.Fatalf("Stats().Reuse = %d, want 1", got)
	}
}

func TestCadenceDetectsThreeTwo(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	for frame := 0; frame < 8; frame++ {
		// Repeats land on field indices 3, 8 and 13: one every five fields.
		repeatTop := frame == 4
		repeatBottom := frame == 1 || frame == 6
		pushFrameCadence(t, p, frame, repeatTop, repeatBottom)
	}
	cadence := p.CadenceState()
	if cadence.Kind != impl.Cadence32 {
		t.Fatalf("CadenceState().Kind = %q, want 3:2", cadence.Kind)
	}
	if cadence.Confidence < 0.9 {
		t.Fatalf("CadenceState().Confidence = %v, want a confident detection", cadence.Confidence)
	}
}

func TestCadenceResetsAfterSceneCut(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	for frame := 0; frame < 8; frame++ {
		repeatTop := frame == 4
		repeatBottom := frame == 1 || frame == 6
		pushFrameCadence(t, p, frame, repeatTop, repeatBottom)
	}
	cut := makeField(8, true, 8*40, []float64{1, 1})
	cut.SceneCut = true
	if err := p.PushField(cut); err != nil {
		t.Fatalf("PushField(scene cut) failed: %v", err)
	}
	if err := p.PushField(makeField(8, false, 8*40+20, []float64{1, 1})); err != nil {
		t.Fatalf("PushField(after cut) failed: %v", err)
	}
	for frame := 9; frame < 15; frame++ {
		pushFrameWithRepeat(t, p, frame, false)
	}
	if got := p.CadenceState().Kind; got != impl.CadenceNone {
		t.Fatalf("CadenceState().Kind after the scene cut = %q, want none", got)
	}
}

func TestEvictionCountsAndBoundsWindow(t *testing.T) {
	cfg := plannerConfig()
	cfg.MaxStats = 16
	p := newPlanner(t, cfg)
	for frame := 0; frame < 20; frame++ {
		pushFrame(t, p, frame, []float64{1}, []float64{1})
	}
	st := p.Stats()
	if st.Fields != 40 || st.Frames != 20 {
		t.Fatalf("Stats() = %+v, want Fields=40 Frames=20", st)
	}
	if st.Evicted != 24 {
		t.Fatalf("Stats().Evicted = %d, want 40-16 = 24", st.Evicted)
	}
}

func TestSnapshotRestorePreservesOrderAndModes(t *testing.T) {
	p := newPlanner(t, plannerConfig())
	for i := 0; i < 4; i++ {
		pushFrame(t, p, i, []float64{1}, []float64{1})
	}
	pushFrame(t, p, 4, []float64{10}, []float64{10})
	if err := p.PushField(makeField(5, true, 5*40, []float64{1})); err != nil {
		t.Fatalf("PushField failed: %v", err)
	}
	repeated := makeField(5, false, 5*40+20, []float64{1})
	repeated.Repeat = true
	if err := p.PushField(repeated); err != nil {
		t.Fatalf("PushField repeated failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newPlanner(t, plannerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	orderBefore, okBefore := p.FieldOrder()
	orderAfter, okAfter := restored.FieldOrder()
	if !okBefore || !okAfter || orderAfter != orderBefore {
		t.Fatalf("restored FieldOrder = (%q,%v), want (%q,%v)", orderAfter, okAfter, orderBefore, okBefore)
	}
	for _, frame := range []int{0, 4, 5} {
		want, _ := p.ModeForFrame(frame)
		got, ok := restored.ModeForFrame(frame)
		if !ok || got != want {
			t.Fatalf("restored ModeForFrame(%d) = (%q,%v), want %q", frame, got, ok, want)
		}
	}
	if got, want := restored.Stats(), p.Stats(); got != want {
		t.Fatalf("restored Stats = %+v, want %+v", got, want)
	}
	fresh := newPlanner(t, plannerConfig())
	if err := fresh.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentFieldPushAndQueries(t *testing.T) {
	p := newPlanner(t, plannerConfig())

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
				_, _ = p.FieldOrder()
				_ = p.Stats()
				_, _ = p.ModeForFrame(0)
			}
		}
	}()

	var writers sync.WaitGroup
	for frame := 0; frame < 8; frame++ {
		frame := frame
		writers.Add(1)
		go func() {
			defer writers.Done()
			base := int64(frame) * 40
			if err := p.PushField(makeField(frame, true, base, []float64{1, 1})); err != nil {
				t.Errorf("concurrent top push for frame %d failed: %v", frame, err)
				return
			}
			if err := p.PushField(makeField(frame, false, base+20, []float64{1, 1})); err != nil {
				t.Errorf("concurrent bottom push for frame %d failed: %v", frame, err)
				return
			}
		}()
	}
	writers.Wait()
	close(stop)
	reader.Wait()

	st := p.Stats()
	if st.Fields != 16 || st.Frames != 8 {
		t.Fatalf("Stats() = %+v, want Fields=16 Frames=8", st)
	}
	order, ok := p.FieldOrder()
	if !ok || order != impl.OrderTFF {
		t.Fatalf("FieldOrder() = (%q,%v), want tff", order, ok)
	}
}
