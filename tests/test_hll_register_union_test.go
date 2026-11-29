package task

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch52-go-data-analysis-01"
)

func mustSketch(t *testing.T, precision uint8) *impl.HllRegisterUnion {
	t.Helper()
	s, err := impl.New(precision)
	if err != nil {
		t.Fatalf("New(%d) failed: %v", precision, err)
	}
	return s
}

func fill(s *impl.HllRegisterUnion, prefix string, n int) {
	for i := 0; i < n; i++ {
		_ = s.Add(fmt.Sprintf("%s-%d", prefix, i))
	}
}

func TestNewRejectsOutOfRangePrecision(t *testing.T) {
	if _, err := impl.New(3); !errors.Is(err, impl.ErrInvalidPrecision) {
		t.Fatalf("New(3) error = %v, want ErrInvalidPrecision", err)
	}
	if _, err := impl.New(17); !errors.Is(err, impl.ErrInvalidPrecision) {
		t.Fatalf("New(17) error = %v, want ErrInvalidPrecision", err)
	}
	s := mustSketch(t, 12)
	if got := s.Precision(); got != 12 {
		t.Fatalf("Precision() = %d, want 12", got)
	}
	if got := s.Stats().Registers; got != 4096 {
		t.Fatalf("Registers = %d, want 4096", got)
	}
}

func TestAddRejectsOversizedKey(t *testing.T) {
	s := mustSketch(t, 12)
	key := strings.Repeat("k", impl.MaxKeyBytes+1)

	if err := s.Add(key); !errors.Is(err, impl.ErrKeyTooLong) {
		t.Fatalf("Add(oversized) error = %v, want ErrKeyTooLong", err)
	}
	if got := s.Stats().Adds; got != 0 {
		t.Fatalf("Adds after rejected key = %d, want 0", got)
	}
	if got := s.Stats().NonZero; got != 0 {
		t.Fatalf("NonZero after rejected key = %d, want 0", got)
	}
	if err := s.Add(strings.Repeat("k", impl.MaxKeyBytes)); err != nil {
		t.Fatalf("Add(key at limit) failed: %v", err)
	}
}

func TestDuplicateAddIsIdempotent(t *testing.T) {
	s := mustSketch(t, 12)
	fill(s, "dup", 40)
	before, _ := s.Estimate()

	if err := s.Add("dup-0"); err != nil {
		t.Fatalf("duplicate Add failed: %v", err)
	}
	after, _ := s.Estimate()
	if before != after {
		t.Fatalf("estimate changed after duplicate add: %d -> %d", before, after)
	}
	if got := s.Stats().Adds; got != 41 {
		t.Fatalf("Adds = %d, want 41", got)
	}
}

func TestEstimateEmptySketchIsZero(t *testing.T) {
	s := mustSketch(t, 10)
	est, rel := s.Estimate()
	if est != 0 {
		t.Fatalf("Estimate() = %d, want 0", est)
	}
	if rel != 0 {
		t.Fatalf("relative error for empty sketch = %v, want 0", rel)
	}
}

func TestEstimateSmallRangeWithinTolerance(t *testing.T) {
	s := mustSketch(t, 14)
	fill(s, "user", 50)

	est, rel := s.Estimate()
	if delta := math.Abs(float64(est) - 50); delta > 7.5 {
		t.Fatalf("Estimate() = %d, want within 15%% of 50", est)
	}
	want := 1.04 / math.Sqrt(float64(1<<14))
	if math.Abs(rel-want) > 1e-9 {
		t.Fatalf("relative error = %v, want %v", rel, want)
	}
}

func TestStatsCountsAddsAndMerges(t *testing.T) {
	a := mustSketch(t, 12)
	b := mustSketch(t, 12)
	_ = a.Add("x")
	_ = a.Add("y")
	_ = b.Add("z")

	if err := a.Merge(b); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	st := a.Stats()
	if st.Adds != 2 || st.Merges != 1 || st.Resets != 0 {
		t.Fatalf("counters = adds %d merges %d resets %d, want 2/1/0", st.Adds, st.Merges, st.Resets)
	}
	if st.Precision != 12 || st.Registers != 4096 {
		t.Fatalf("shape = precision %d registers %d, want 12/4096", st.Precision, st.Registers)
	}
}

func TestMergeRejectsPrecisionMismatch(t *testing.T) {
	a := mustSketch(t, 12)
	b := mustSketch(t, 13)

	if err := a.Merge(b); !errors.Is(err, impl.ErrPrecisionMismatch) {
		t.Fatalf("Merge mismatched error = %v, want ErrPrecisionMismatch", err)
	}
	if err := a.Merge(nil); !errors.Is(err, impl.ErrNilSketch) {
		t.Fatalf("Merge(nil) error = %v, want ErrNilSketch", err)
	}
	if err := a.Merge(a); !errors.Is(err, impl.ErrSelfMerge) {
		t.Fatalf("Merge(self) error = %v, want ErrSelfMerge", err)
	}
	if got := a.Precision(); got != 12 {
		t.Fatalf("Precision() after rejected merges = %d, want 12", got)
	}
}

func TestMergeTakesRegisterMaximum(t *testing.T) {
	a := mustSketch(t, 12)
	b := mustSketch(t, 12)
	fill(a, "left", 300)
	left, _ := a.Estimate()
	fill(b, "right", 300)

	if err := a.Merge(b); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	merged, _ := a.Estimate()
	if merged < left {
		t.Fatalf("merged estimate %d dropped below single sketch %d", merged, left)
	}
	if delta := math.Abs(float64(merged) - 600); delta > 90 {
		t.Fatalf("merged estimate = %d, want within 15%% of 600", merged)
	}
	if got := a.Stats().Merges; got != 1 {
		t.Fatalf("Merges = %d, want 1", got)
	}
}

func TestDowngradeRejectsNonLowerPrecision(t *testing.T) {
	s := mustSketch(t, 12)

	if err := s.Downgrade(12); !errors.Is(err, impl.ErrInvalidDowngrade) {
		t.Fatalf("Downgrade(same) error = %v, want ErrInvalidDowngrade", err)
	}
	if err := s.Downgrade(15); !errors.Is(err, impl.ErrInvalidDowngrade) {
		t.Fatalf("Downgrade(higher) error = %v, want ErrInvalidDowngrade", err)
	}
	if err := s.Downgrade(3); !errors.Is(err, impl.ErrInvalidPrecision) {
		t.Fatalf("Downgrade(out of range) error = %v, want ErrInvalidPrecision", err)
	}
	if got := s.Precision(); got != 12 {
		t.Fatalf("Precision() after rejected downgrades = %d, want 12", got)
	}
}

func TestResetClearsRegisters(t *testing.T) {
	s := mustSketch(t, 12)
	fill(s, "reset", 100)
	if est, _ := s.Estimate(); est == 0 {
		t.Fatalf("Estimate() before Reset = 0, want non zero")
	}

	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if got := s.Stats().NonZero; got != 0 {
		t.Fatalf("NonZero after Reset = %d, want 0", got)
	}
	if est, _ := s.Estimate(); est != 0 {
		t.Fatalf("Estimate() after Reset = %d, want 0", est)
	}
	if got := s.Stats().Resets; got != 1 {
		t.Fatalf("Resets = %d, want 1", got)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	src := mustSketch(t, 12)
	fill(src, "rt", 200)

	payload, err := src.Encode()
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if len(payload) > impl.MaxEncodedBytes {
		t.Fatalf("encoded size = %d, exceeds MaxEncodedBytes", len(payload))
	}

	dst := mustSketch(t, 12)
	if err := dst.Decode(payload); err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	want, _ := src.Estimate()
	got, _ := dst.Estimate()
	if got != want {
		t.Fatalf("decoded estimate = %d, want %d", got, want)
	}
	if dst.Stats().NonZero != src.Stats().NonZero {
		t.Fatalf("decoded NonZero = %d, want %d", dst.Stats().NonZero, src.Stats().NonZero)
	}

	other := mustSketch(t, 13)
	if err := other.Decode(payload); !errors.Is(err, impl.ErrPrecisionMismatch) {
		t.Fatalf("Decode into other precision error = %v, want ErrPrecisionMismatch", err)
	}
}

func TestEncodeDeterministicAcrossInsertionOrder(t *testing.T) {
	a := mustSketch(t, 13)
	b := mustSketch(t, 13)
	keys := make([]string, 0, 150)
	for i := 0; i < 150; i++ {
		keys = append(keys, fmt.Sprintf("order-%d", i))
	}
	for _, k := range keys {
		_ = a.Add(k)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		_ = b.Add(keys[i])
	}

	left, err := a.Encode()
	if err != nil {
		t.Fatalf("Encode(a) failed: %v", err)
	}
	right, err := b.Encode()
	if err != nil {
		t.Fatalf("Encode(b) failed: %v", err)
	}
	if !bytes.Equal(left, right) {
		t.Fatalf("encoded payloads differ for identical register content")
	}
}

func TestDecodeRejectsMalformedPayload(t *testing.T) {
	dst := mustSketch(t, 12)
	fill(dst, "keep", 20)
	keep, _ := dst.Estimate()

	cases := [][]byte{
		nil,
		[]byte("not-a-sketch"),
		make([]byte, impl.MaxEncodedBytes+1),
	}
	for _, payload := range cases {
		if err := dst.Decode(payload); !errors.Is(err, impl.ErrBadSketch) {
			t.Fatalf("Decode(%d bytes) error = %v, want ErrBadSketch", len(payload), err)
		}
	}

	good, err := dst.Encode()
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	truncated := append([]byte(nil), good[:len(good)-3]...)
	if err := dst.Decode(truncated); !errors.Is(err, impl.ErrBadSketch) {
		t.Fatalf("Decode(truncated) error = %v, want ErrBadSketch", err)
	}
	if est, _ := dst.Estimate(); est != keep {
		t.Fatalf("estimate after rejected decodes = %d, want %d", est, keep)
	}
}

func TestSnapshotRestoreRoundTripAndRejectsCorruption(t *testing.T) {
	s := mustSketch(t, 12)
	fill(s, "snap", 120)
	before, _ := s.Estimate()

	payload, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	fill(s, "extra", 60)
	drifted, _ := s.Estimate()
	if drifted == before {
		t.Fatalf("estimate did not change before restore")
	}

	if err := s.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored, _ := s.Estimate()
	if restored != before {
		t.Fatalf("restored estimate = %d, want %d", restored, before)
	}

	if err := s.Restore([]byte{9, 9, 9}); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if est, _ := s.Estimate(); est != before {
		t.Fatalf("estimate after rejected restore = %d, want %d", est, before)
	}
}

func TestConcurrentAddsConverge(t *testing.T) {
	s := mustSketch(t, 12)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if err := s.Add(fmt.Sprintf("w%d-%d", worker, i)); err != nil {
					t.Errorf("Add failed: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	est, _ := s.Estimate()
	if delta := math.Abs(float64(est) - 800); delta > 120 {
		t.Fatalf("concurrent estimate = %d, want within 15%% of 800", est)
	}
	if got := s.Stats().Adds; got != 800 {
		t.Fatalf("Adds = %d, want 800", got)
	}
}
