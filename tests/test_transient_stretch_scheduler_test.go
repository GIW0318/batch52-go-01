package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-game-av2-05"
)

func constantBlock(n int, v float32) []float32 {
	b := make([]float32, n)
	for i := range b {
		b[i] = v
	}
	return b
}

func allEqual(buf []float32, v float32) bool {
	for _, x := range buf {
		if x != v {
			return false
		}
	}
	return true
}

func TestSetRateRejectsOutOfRange(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)

	if err := s.SetRate(0.49); !errors.Is(err, impl.ErrRateOutOfRange) {
		t.Fatalf("rate below minimum error = %v, want ErrRateOutOfRange", err)
	}
	if err := s.SetRate(2.01); !errors.Is(err, impl.ErrRateOutOfRange) {
		t.Fatalf("rate above maximum error = %v, want ErrRateOutOfRange", err)
	}
	for _, rate := range []float64{impl.MinRate, 1.0, impl.MaxRate} {
		if err := s.SetRate(rate); err != nil {
			t.Fatalf("SetRate(%v) failed: %v", rate, err)
		}
	}
}

func TestSetRateReportsCurrentRate(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)

	if err := s.SetRate(1.5); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if got := s.Stats().Rate; got != 1.5 {
		t.Fatalf("stats rate = %v, want 1.5", got)
	}
}

func TestSetWindowRejectsOutOfRange(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)

	if err := s.SetWindow(impl.MinWindowMs - 1); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("window below minimum error = %v, want ErrInvalidWindow", err)
	}
	if err := s.SetWindow(impl.MaxWindowMs + 1); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("window above maximum error = %v, want ErrInvalidWindow", err)
	}
	if err := s.SetWindow(impl.DefaultWindowMs); err != nil {
		t.Fatalf("valid window rejected: %v", err)
	}
}

func TestSetWindowUpdatesLatencyAndStats(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(40); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}

	if got := s.Latency(); got != 1920 {
		t.Fatalf("latency = %d, want 1920", got)
	}
	if got := s.Stats().Window; got != 1920 {
		t.Fatalf("stats window = %d, want 1920", got)
	}
}

func TestSetTransientSensitivityRejectsOutOfRange(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)

	if err := s.SetTransientSensitivity(-0.01); !errors.Is(err, impl.ErrInvalidSensitivity) {
		t.Fatalf("negative sensitivity error = %v, want ErrInvalidSensitivity", err)
	}
	if err := s.SetTransientSensitivity(1.01); !errors.Is(err, impl.ErrInvalidSensitivity) {
		t.Fatalf("sensitivity above one error = %v, want ErrInvalidSensitivity", err)
	}
	if err := s.SetTransientSensitivity(0.5); err != nil {
		t.Fatalf("valid sensitivity rejected: %v", err)
	}
}

func TestPushRejectsEmptyInput(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)

	if err := s.Push(nil); !errors.Is(err, impl.ErrEmptyInput) {
		t.Fatalf("nil input error = %v, want ErrEmptyInput", err)
	}
	if err := s.Push([]float32{}); !errors.Is(err, impl.ErrEmptyInput) {
		t.Fatalf("empty input error = %v, want ErrEmptyInput", err)
	}
}

func TestPushRejectsOverflow(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	big := constantBlock(impl.MaxBufferedSamples+1, 0.5)

	if err := s.Push(big); !errors.Is(err, impl.ErrInputOverflow) {
		t.Fatalf("overflow error = %v, want ErrInputOverflow", err)
	}
	if got := s.Stats().Buffered; got != 0 {
		t.Fatalf("buffered after overflow = %d, want 0", got)
	}
	if err := s.Push(constantBlock(1024, 0.5)); err != nil {
		t.Fatalf("normal push rejected after overflow: %v", err)
	}
}

func TestPullRejectsEmptyOutput(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.Push(constantBlock(4096, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	if _, err := s.Pull(nil); !errors.Is(err, impl.ErrInvalidOutput) {
		t.Fatalf("nil output error = %v, want ErrInvalidOutput", err)
	}
	if _, err := s.Pull([]float32{}); !errors.Is(err, impl.ErrInvalidOutput) {
		t.Fatalf("empty output error = %v, want ErrInvalidOutput", err)
	}
}

func TestPullWithoutInputMarksUnderrun(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	out := constantBlock(64, 0.25)

	n, err := s.Pull(out)
	if n != 0 {
		t.Fatalf("pulled %d samples without input, want 0", n)
	}
	if !errors.Is(err, impl.ErrUnderrun) {
		t.Fatalf("underrun error = %v, want ErrUnderrun", err)
	}
	if got := s.Stats().Underruns; got != 1 {
		t.Fatalf("underrun count = %d, want 1", got)
	}
	if !allEqual(out, 0.25) {
		t.Fatalf("output was overwritten without input")
	}
}

func TestPullPartialUnderrunLeavesTailUntouched(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	if err := s.Push(constantBlock(2000, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	out := constantBlock(3000, 0.25)

	n, err := s.Pull(out)
	if n != 960 {
		t.Fatalf("partial pull = %d samples, want 960", n)
	}
	if !errors.Is(err, impl.ErrUnderrun) {
		t.Fatalf("partial underrun error = %v, want ErrUnderrun", err)
	}
	if out[959] != 0.5 {
		t.Fatalf("sample 959 = %v, want 0.5", out[959])
	}
	if out[960] != 0.25 {
		t.Fatalf("sample 960 = %v, want untouched 0.25", out[960])
	}
	if got := s.Stats().Underruns; got != 1 {
		t.Fatalf("underrun count = %d, want 1", got)
	}
}

func TestPullConstantSignalAtDoubleRate(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	if err := s.Push(constantBlock(4800, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	out := make([]float32, 1000)

	n, err := s.Pull(out)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if n != 1000 {
		t.Fatalf("pulled %d samples, want 1000", n)
	}
	if !allEqual(out, 0.5) {
		t.Fatalf("output is not the constant input signal")
	}
	if got := s.Stats().Produced; got != 1000 {
		t.Fatalf("produced = %d, want 1000", got)
	}
}

func TestPullConstantSignalAtHalfRate(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(0.5); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	if err := s.Push(constantBlock(4800, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	out := make([]float32, 1000)

	n, err := s.Pull(out)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if n != 1000 {
		t.Fatalf("pulled %d samples, want 1000", n)
	}
	if !allEqual(out, 0.5) {
		t.Fatalf("output is not the constant input signal")
	}
}

func TestResetClearsBuffersAndCounters(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	if err := s.Push(constantBlock(4096, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if _, err := s.Pull(make([]float32, 500)); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	st := s.Stats()
	if st.Buffered != 0 || st.Produced != 0 || st.Underruns != 0 {
		t.Fatalf("stats after reset = %+v, want zeroed counters", st)
	}
	if st.Rate != 2.0 || st.Window != 960 {
		t.Fatalf("config after reset = rate %v window %d, want 2 and 960", st.Rate, st.Window)
	}
	if _, err := s.Pull(make([]float32, 16)); !errors.Is(err, impl.ErrUnderrun) {
		t.Fatalf("pull after reset error = %v, want ErrUnderrun", err)
	}
}

func TestSnapshotRestoreContinuesIdentically(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	in := make([]float32, 48000)
	for i := range in {
		in[i] = float32((i%97)-48) / 100
	}
	if err := s.Push(in); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if _, err := s.Pull(make([]float32, 1000)); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	snap, err := s.Snapshot()
	if err != nil || len(snap) == 0 {
		t.Fatalf("Snapshot failed: %v payload=%d", err, len(snap))
	}
	restored := impl.NewTransientStretchScheduler(48000)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st := restored.Stats()
	if st.Rate != 2.0 || st.Window != 960 {
		t.Fatalf("restored config = rate %v window %d, want 2 and 960", st.Rate, st.Window)
	}
	left := make([]float32, 250)
	right := make([]float32, 250)
	nl, err := s.Pull(left)
	if err != nil {
		t.Fatalf("Pull(original) failed: %v", err)
	}
	nr, err := restored.Pull(right)
	if err != nil {
		t.Fatalf("Pull(restored) failed: %v", err)
	}
	if nl != 250 || nr != 250 {
		t.Fatalf("pulled counts = %d and %d, want 250 and 250", nl, nr)
	}
	for i := range left {
		if left[i] != right[i] {
			t.Fatalf("sample %d differs: original=%v restored=%v", i, left[i], right[i])
		}
	}
}

func TestRateChangeKeepsConstantSignal(t *testing.T) {
	s := impl.NewTransientStretchScheduler(48000)
	if err := s.SetRate(2.0); err != nil {
		t.Fatalf("SetRate failed: %v", err)
	}
	if err := s.SetWindow(20); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	if err := s.Push(constantBlock(48000, 0.5)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	first := make([]float32, 500)
	if n, err := s.Pull(first); err != nil || n != 500 {
		t.Fatalf("first Pull = %d, %v, want 500 and nil", n, err)
	}
	if err := s.SetRate(0.5); err != nil {
		t.Fatalf("SetRate(0.5) failed: %v", err)
	}
	second := make([]float32, 500)
	if n, err := s.Pull(second); err != nil || n != 500 {
		t.Fatalf("second Pull = %d, %v, want 500 and nil", n, err)
	}
	if !allEqual(first, 0.5) || !allEqual(second, 0.5) {
		t.Fatalf("output deviates from the constant input signal")
	}
}
