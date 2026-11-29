package task

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch52-go-game-av-01"
)

func stretchConfig() impl.SchedulerConfig {
	return impl.SchedulerConfig{WindowSize: 8, Overlap: 2, SearchRadius: 0, MaxOutput: 64, MaxWindows: 32}
}

func newScheduler(t *testing.T, cfg impl.SchedulerConfig) *impl.TimeStretchScheduler {
	t.Helper()
	s, err := impl.NewTimeStretchScheduler(cfg)
	if err != nil {
		t.Fatalf("NewTimeStretchScheduler(%+v) failed: %v", cfg, err)
	}
	if s == nil {
		t.Fatalf("NewTimeStretchScheduler(%+v) returned nil", cfg)
	}
	return s
}

func rampSamples(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = float64(i)
	}
	return out
}

func onesSamples(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 1
	}
	return out
}

func requireNear(t *testing.T, got, want float64, label string) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	bad := []impl.SchedulerConfig{
		{WindowSize: 0, Overlap: 0, MaxOutput: 8, MaxWindows: 4},
		{WindowSize: 8, Overlap: -1, MaxOutput: 8, MaxWindows: 4},
		{WindowSize: 8, Overlap: 4, MaxOutput: 8, MaxWindows: 4},
		{WindowSize: 8, Overlap: 2, SearchRadius: -1, MaxOutput: 8, MaxWindows: 4},
		{WindowSize: 8, Overlap: 2, MaxOutput: 0, MaxWindows: 4},
		{WindowSize: 8, Overlap: 2, MaxOutput: 8, MaxWindows: 0},
	}
	for _, cfg := range bad {
		if _, err := impl.NewTimeStretchScheduler(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewTimeStretchScheduler(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	if _, err := impl.NewTimeStretchScheduler(stretchConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestDefaultRateAndRangeGuard(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	requireNear(t, s.Rate(), 1.0, "default Rate()")

	for _, rate := range []float64{0, 0.2, 4.25, -1} {
		if err := s.SetRate(rate); !errors.Is(err, impl.ErrRateOutOfRange) {
			t.Fatalf("SetRate(%v) error = %v, want ErrRateOutOfRange", rate, err)
		}
		requireNear(t, s.Rate(), 1.0, "Rate() after rejected SetRate")
	}
	if err := s.SetRate(0.25); err != nil {
		t.Fatalf("SetRate(0.25) failed: %v", err)
	}
	requireNear(t, s.Rate(), 0.25, "Rate() after SetRate(0.25)")
	if err := s.SetRate(4.0); err != nil {
		t.Fatalf("SetRate(4.0) failed: %v", err)
	}
	requireNear(t, s.Rate(), 4.0, "Rate() after SetRate(4.0)")
}

func TestConstantInputStaysConstant(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.Push(onesSamples(40)); err != nil {
		t.Fatalf("Push(40) failed: %v", err)
	}
	if got := s.Stats().Windows; got != 6 {
		t.Fatalf("Windows = %d, want 6", got)
	}
	out := s.Pull(36)
	if len(out) != 36 {
		t.Fatalf("Pull(36) returned %d samples, want 36", len(out))
	}
	for i, v := range out {
		if math.Abs(v-1) > 1e-9 {
			t.Fatalf("constant output sample %d = %v, want 1", i, v)
		}
	}
}

func TestOverlapCrossfadeUsesPreviousTail(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.Push(rampSamples(20)); err != nil {
		t.Fatalf("Push(20) failed: %v", err)
	}
	out := s.Pull(18)
	want := []float64{
		0, 1, 2, 3, 4, 5,
		14.0 / 3.0, 19.0 / 3.0, 8, 9, 10, 11,
		32.0 / 3.0, 37.0 / 3.0, 14, 15, 16, 17,
	}
	if len(out) != len(want) {
		t.Fatalf("Pull(18) returned %d samples, want %d", len(out), len(want))
	}
	for i := range want {
		requireNear(t, out[i], want[i], "crossfaded sample")
	}
}

func TestRateScalesInputAdvance(t *testing.T) {
	fast := newScheduler(t, stretchConfig())
	if err := fast.SetRate(2.0); err != nil {
		t.Fatalf("SetRate(2.0) failed: %v", err)
	}
	if err := fast.Push(onesSamples(44)); err != nil {
		t.Fatalf("Push(44) failed: %v", err)
	}
	st := fast.Stats()
	if st.Windows != 4 || st.Produced != 24 || st.Consumed != 44 {
		t.Fatalf("rate 2 Stats() = %+v, want Windows=4 Produced=24 Consumed=44", st)
	}

	slow := newScheduler(t, stretchConfig())
	if err := slow.SetRate(0.5); err != nil {
		t.Fatalf("SetRate(0.5) failed: %v", err)
	}
	if err := slow.Push(onesSamples(35)); err != nil {
		t.Fatalf("Push(35) failed: %v", err)
	}
	st = slow.Stats()
	if st.Windows != 10 || st.Produced != 60 || st.Consumed != 35 {
		t.Fatalf("rate 0.5 Stats() = %+v, want Windows=10 Produced=60 Consumed=35", st)
	}
}

func TestWaitsForCompleteWindow(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.Push(onesSamples(8)); err != nil {
		t.Fatalf("Push(8) failed: %v", err)
	}
	if st := s.Stats(); st.Windows != 1 || st.Produced != 6 || st.Consumed != 8 {
		t.Fatalf("after one window Stats() = %+v, want Windows=1 Produced=6 Consumed=8", st)
	}
	if got := s.Pending(); got != 6 {
		t.Fatalf("Pending() = %d, want 6", got)
	}
	if err := s.Push(onesSamples(5)); err != nil {
		t.Fatalf("Push(5) failed: %v", err)
	}
	if st := s.Stats(); st.Windows != 1 || st.Produced != 6 {
		t.Fatalf("short of one window Stats() = %+v, want Windows=1 Produced=6", st)
	}
	if err := s.Push(onesSamples(1)); err != nil {
		t.Fatalf("Push(1) failed: %v", err)
	}
	if st := s.Stats(); st.Windows != 2 || st.Produced != 12 {
		t.Fatalf("after second window Stats() = %+v, want Windows=2 Produced=12", st)
	}
}

func TestFractionalRateKeepsDriftBounded(t *testing.T) {
	cfg := stretchConfig()
	cfg.MaxOutput = 1024
	cfg.MaxWindows = 200
	s := newScheduler(t, cfg)
	if err := s.SetRate(0.7); err != nil {
		t.Fatalf("SetRate(0.7) failed: %v", err)
	}
	if err := s.Push(onesSamples(500)); err != nil {
		t.Fatalf("Push(500) failed: %v", err)
	}
	st := s.Stats()
	if st.Windows != 118 {
		t.Fatalf("Windows = %d, want 118", st.Windows)
	}
	if st.Produced != 708 {
		t.Fatalf("Produced = %d, want 708", st.Produced)
	}
	if st.Consumed != 499 {
		t.Fatalf("Consumed = %d, want 499", st.Consumed)
	}
	if st.MaxDrift > 1.0 {
		t.Fatalf("MaxDrift = %v, want at most 1 sample", st.MaxDrift)
	}
	if st.MaxDrift <= 0.3 {
		t.Fatalf("MaxDrift = %v, want the fractional remainder to be visible", st.MaxDrift)
	}
}

func TestAnchorRegistrationAndLookup(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.SetAnchor(1, 1000, false); err != nil {
		t.Fatalf("SetAnchor(1,1000) failed: %v", err)
	}
	if pos, ok := s.AnchorOutput(1); !ok || pos != 1000 {
		t.Fatalf("AnchorOutput(1) = (%d,%v), want (1000,true)", pos, ok)
	}
	if err := s.SetAnchor(1, 2000, false); !errors.Is(err, impl.ErrAnchorExists) {
		t.Fatalf("duplicate SetAnchor error = %v, want ErrAnchorExists", err)
	}
	if err := s.SetAnchor(2, -1, true); !errors.Is(err, impl.ErrInvalidAnchor) {
		t.Fatalf("negative SetAnchor error = %v, want ErrInvalidAnchor", err)
	}
	if _, ok := s.AnchorOutput(99); ok {
		t.Fatalf("AnchorOutput(99) reported an unknown anchor")
	}
}

func TestLoopAnchorRelocatesInputCursor(t *testing.T) {
	cfg := stretchConfig()
	cfg.MaxOutput = 4096
	cfg.MaxWindows = 512
	s := newScheduler(t, cfg)
	if err := s.SetRate(0.7); err != nil {
		t.Fatalf("SetRate(0.7) failed: %v", err)
	}
	if err := s.SetAnchor(7, 1000, true); err != nil {
		t.Fatalf("SetAnchor loop failed: %v", err)
	}
	if err := s.Push(onesSamples(709)); err != nil {
		t.Fatalf("Push(709) failed: %v", err)
	}
	st := s.Stats()
	if st.Compensations != 1 {
		t.Fatalf("Compensations = %d, want 1 after crossing the loop anchor", st.Compensations)
	}
	if st.Consumed != 708 {
		t.Fatalf("Consumed = %d, want 708 after realigning to round(1000*0.7)", st.Consumed)
	}
	if st.Produced != 1008 {
		t.Fatalf("Produced = %d, want 1008", st.Produced)
	}
}

func TestOutputBufferDropsOldestSamples(t *testing.T) {
	cfg := stretchConfig()
	cfg.MaxOutput = 5
	s := newScheduler(t, cfg)
	if err := s.Push(rampSamples(20)); err != nil {
		t.Fatalf("Push(20) failed: %v", err)
	}
	st := s.Stats()
	if st.Produced != 18 || st.Dropped != 13 {
		t.Fatalf("Stats() = %+v, want Produced=18 Dropped=13", st)
	}
	if got := s.Pending(); got != 5 {
		t.Fatalf("Pending() = %d, want the capped 5", got)
	}
	out := s.Pull(5)
	want := []float64{37.0 / 3.0, 14, 15, 16, 17}
	if len(out) != len(want) {
		t.Fatalf("Pull(5) returned %d samples, want %d", len(out), len(want))
	}
	for i := range want {
		requireNear(t, out[i], want[i], "surviving sample")
	}
}

func TestSeekValidatesAndResetsCursor(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.Push(rampSamples(20)); err != nil {
		t.Fatalf("Push(20) failed: %v", err)
	}
	if err := s.Seek(-0.5); !errors.Is(err, impl.ErrSeekOutOfRange) {
		t.Fatalf("Seek(-0.5) error = %v, want ErrSeekOutOfRange", err)
	}
	if err := s.Seek(21); !errors.Is(err, impl.ErrSeekOutOfRange) {
		t.Fatalf("Seek(21) error = %v, want ErrSeekOutOfRange", err)
	}
	if err := s.Seek(0); err != nil {
		t.Fatalf("Seek(0) failed: %v", err)
	}
	if got := s.Pending(); got != 0 {
		t.Fatalf("Pending() after Seek = %d, want 0", got)
	}
	if got := s.Stats().Windows; got != 0 {
		t.Fatalf("Windows after Seek = %d, want 0", got)
	}
	if err := s.Push(rampSamples(14)); err != nil {
		t.Fatalf("Push after Seek failed: %v", err)
	}
	out := s.Pull(6)
	want := []float64{0, 1, 2, 3, 4, 5}
	if len(out) != len(want) {
		t.Fatalf("Pull(6) after Seek returned %d samples, want %d", len(out), len(want))
	}
	for i := range want {
		requireNear(t, out[i], want[i], "replayed sample")
	}
}

func TestPushBeyondWindowBudgetRejected(t *testing.T) {
	cfg := stretchConfig()
	cfg.MaxWindows = 2
	s := newScheduler(t, cfg)
	if err := s.Push(onesSamples(8)); err != nil {
		t.Fatalf("Push(8) failed: %v", err)
	}
	if err := s.Push(onesSamples(6)); err != nil {
		t.Fatalf("Push(6) failed: %v", err)
	}
	if err := s.Push(onesSamples(6)); !errors.Is(err, impl.ErrInputBacklog) {
		t.Fatalf("third Push error = %v, want ErrInputBacklog", err)
	}
	st := s.Stats()
	if st.Windows != 2 || st.Produced != 12 {
		t.Fatalf("Stats() after rejected Push = %+v, want Windows=2 Produced=12", st)
	}
	if got := s.Pending(); got != 12 {
		t.Fatalf("Pending() after rejected Push = %d, want 12", got)
	}
}

func TestSnapshotRestoreContinuesStream(t *testing.T) {
	s := newScheduler(t, stretchConfig())
	if err := s.Push(rampSamples(20)); err != nil {
		t.Fatalf("Push(20) failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newScheduler(t, stretchConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got, want := restored.Pending(), s.Pending(); got != want {
		t.Fatalf("restored Pending = %d, want %d", got, want)
	}
	if got, want := restored.Stats(), s.Stats(); got != want {
		t.Fatalf("restored Stats = %+v, want %+v", got, want)
	}
	before := s.Pull(6)
	after := restored.Pull(6)
	if len(before) != len(after) {
		t.Fatalf("restored Pull length = %d, want %d", len(after), len(before))
	}
	for i := range before {
		requireNear(t, after[i], before[i], "restored sample")
	}
	fresh := newScheduler(t, stretchConfig())
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentPushAndPull(t *testing.T) {
	cfg := stretchConfig()
	cfg.MaxOutput = 4096
	cfg.MaxWindows = 512
	s := newScheduler(t, cfg)

	var pulled atomic.Int64
	stop := make(chan struct{})
	var consumer sync.WaitGroup
	consumer.Add(1)
	go func() {
		defer consumer.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if s.Pending() > 0 {
				pulled.Add(int64(len(s.Pull(1))))
			}
		}
	}()

	var producers sync.WaitGroup
	for g := 0; g < 8; g++ {
		producers.Add(1)
		go func() {
			defer producers.Done()
			for i := 0; i < 5; i++ {
				if err := s.Push(onesSamples(10)); err != nil {
					t.Errorf("concurrent Push failed: %v", err)
					return
				}
			}
		}()
	}
	producers.Wait()
	close(stop)
	consumer.Wait()

	rest := s.Pending()
	tail := s.Pull(rest)
	total := pulled.Load() + int64(len(tail))
	if total != 396 {
		t.Fatalf("samples accounted = %d, want 396", total)
	}
	st := s.Stats()
	if st.Windows != 66 || st.Produced != 396 || st.Dropped != 0 {
		t.Fatalf("Stats() = %+v, want Windows=66 Produced=396 Dropped=0", st)
	}
}

func TestAlignOffsetPicksBestShift(t *testing.T) {
	prev := []float64{0, 0, 1, 0, 0}
	next := []float64{0, 0, 0, 1, 0}
	got, err := impl.AlignOffset(prev, next, 2)
	if err != nil {
		t.Fatalf("AlignOffset failed: %v", err)
	}
	if got != -1 {
		t.Fatalf("AlignOffset(prev,next,2) = %d, want -1", got)
	}
	tie, err := impl.AlignOffset([]float64{1, 0, 1}, []float64{0, 1, 0}, 1)
	if err != nil {
		t.Fatalf("AlignOffset tie case failed: %v", err)
	}
	if tie != -1 {
		t.Fatalf("AlignOffset tie = %d, want the smaller offset -1", tie)
	}
	if _, err := impl.AlignOffset(prev, next, -1); !errors.Is(err, impl.ErrInvalidSearchRadius) {
		t.Fatalf("AlignOffset negative radius error = %v, want ErrInvalidSearchRadius", err)
	}
	if _, err := impl.AlignOffset(nil, next, 1); !errors.Is(err, impl.ErrEmptyWindow) {
		t.Fatalf("AlignOffset empty prev error = %v, want ErrEmptyWindow", err)
	}
}
