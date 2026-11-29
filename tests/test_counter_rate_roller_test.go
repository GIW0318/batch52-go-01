package task

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-infra-sre-01"
)

var rateBase = time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)

func newRoller(t *testing.T) *impl.CounterRateRoller {
	t.Helper()
	r := impl.NewCounterRateRoller(5 * time.Minute)
	if err := r.SetMaxSeries(64); err != nil {
		t.Fatalf("SetMaxSeries(64) failed: %v", err)
	}
	return r
}

func mustDeclare(t *testing.T, r *impl.CounterRateRoller, series string, labels map[string]string) {
	t.Helper()
	if err := r.Declare(series, labels); err != nil {
		t.Fatalf("Declare(%q) failed: %v", series, err)
	}
}

func mustObserve(t *testing.T, r *impl.CounterRateRoller, series string, offset time.Duration, value float64) {
	t.Helper()
	if err := r.Observe(series, rateBase.Add(offset), value); err != nil {
		t.Fatalf("Observe(%q, +%v, %v) failed: %v", series, offset, value, err)
	}
}

func requireSeries(t *testing.T, r *impl.CounterRateRoller, want []string) {
	t.Helper()
	got := r.Series()
	if len(got) != len(want) {
		t.Fatalf("Series() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Series() = %v, want %v", got, want)
		}
	}
}

func TestDeclareRejectsInvalidSeriesAndLabels(t *testing.T) {
	r := newRoller(t)

	if err := r.Declare("   ", nil); !errors.Is(err, impl.ErrInvalidSeries) {
		t.Fatalf("blank series error = %v, want ErrInvalidSeries", err)
	}
	if err := r.Declare("http_requests", map[string]string{"": "count"}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("empty label key error = %v, want ErrInvalidLabels", err)
	}
	if err := r.Declare("http_requests", map[string]string{"code": " "}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("blank label value error = %v, want ErrInvalidLabels", err)
	}
	if got := r.Stats().Series; got != 0 {
		t.Fatalf("Stats().Series = %d after rejected declarations, want 0", got)
	}
}

func TestDeclareSameLabelsIsIdempotent(t *testing.T) {
	r := newRoller(t)

	mustDeclare(t, r, "latency", map[string]string{"service": "api", "code": "200"})
	if err := r.Declare("latency", map[string]string{"code": "200", "service": "api"}); err != nil {
		t.Fatalf("repeat Declare with the same label set failed: %v", err)
	}
	requireSeries(t, r, []string{"latency"})
	if got := r.Stats().Series; got != 1 {
		t.Fatalf("Stats().Series = %d, want 1", got)
	}
}

func TestDeclareConflictingLabelsRejected(t *testing.T) {
	r := newRoller(t)

	mustDeclare(t, r, "cpu", map[string]string{"host": "node-a"})
	if err := r.Declare("cpu", map[string]string{"host": "node-b"}); !errors.Is(err, impl.ErrSeriesConflict) {
		t.Fatalf("conflicting labels error = %v, want ErrSeriesConflict", err)
	}
	requireSeries(t, r, []string{"cpu"})
}

func TestSeriesIsSortedByName(t *testing.T) {
	r := newRoller(t)

	mustDeclare(t, r, "z_job", map[string]string{"job": "z"})
	mustDeclare(t, r, "a_job", map[string]string{"job": "a"})
	mustDeclare(t, r, "m_job", map[string]string{"job": "m"})
	requireSeries(t, r, []string{"a_job", "m_job", "z_job"})
}

func TestObserveRejectsUnknownSeriesAndBadValues(t *testing.T) {
	r := newRoller(t)

	if err := r.Observe("missing", rateBase, 1); !errors.Is(err, impl.ErrUnknownSeries) {
		t.Fatalf("unknown series error = %v, want ErrUnknownSeries", err)
	}
	mustDeclare(t, r, "temp", map[string]string{"sensor": "board"})
	if err := r.Observe("temp", rateBase, math.NaN()); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("NaN sample error = %v, want ErrInvalidSample", err)
	}
	if err := r.Observe("temp", rateBase, -1); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("negative sample error = %v, want ErrInvalidSample", err)
	}
	if got := r.Stats().Samples; got != 0 {
		t.Fatalf("Stats().Samples = %d after rejected samples, want 0", got)
	}
}

func TestOutOfOrderSamplesAreDroppedAndCounted(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "queue_depth", map[string]string{"queue": "ingest"})
	mustObserve(t, r, "queue_depth", 10*time.Second, 100)

	if err := r.Observe("queue_depth", rateBase.Add(5*time.Second), 50); err != nil {
		t.Fatalf("older sample should be dropped silently, got error %v", err)
	}
	if err := r.Observe("queue_depth", rateBase.Add(10*time.Second), 120); err != nil {
		t.Fatalf("sample with an equal timestamp should be dropped silently, got error %v", err)
	}
	st := r.Stats()
	if st.Samples != 1 {
		t.Fatalf("Stats().Samples = %d, want 1", st.Samples)
	}
	if st.Dropped != 2 {
		t.Fatalf("Stats().Dropped = %d, want 2", st.Dropped)
	}
}

func TestRateUsesActualSampleSpan(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "hits", map[string]string{"route": "/"})
	mustObserve(t, r, "hits", 0, 100)
	mustObserve(t, r, "hits", 10*time.Second, 130)
	mustObserve(t, r, "hits", 20*time.Second, 180)

	got, ok := r.Rate("hits", 60*time.Second)
	if !ok {
		t.Fatalf("Rate over a sixty second window returned no value")
	}
	if math.Abs(got-4.0) > 1e-9 {
		t.Fatalf("Rate = %v, want 4 (80 increments over the 20s sample span)", got)
	}
	inc, ok := r.Increase("hits", 60*time.Second)
	if !ok {
		t.Fatalf("Increase over a sixty second window returned no value")
	}
	if math.Abs(inc-80.0) > 1e-9 {
		t.Fatalf("Increase = %v, want 80", inc)
	}
}

func TestRateHonoursWindowBoundary(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "bytes", map[string]string{"iface": "eth0"})
	mustObserve(t, r, "bytes", 0, 100)
	mustObserve(t, r, "bytes", 10*time.Second, 120)
	mustObserve(t, r, "bytes", 20*time.Second, 150)

	got, ok := r.Rate("bytes", 10*time.Second)
	if !ok {
		t.Fatalf("Rate over a ten second window returned no value")
	}
	if math.Abs(got-3.0) > 1e-9 {
		t.Fatalf("Rate = %v, want 3 (30 increments over 10s)", got)
	}
	inc, ok := r.Increase("bytes", 10*time.Second)
	if !ok || math.Abs(inc-30.0) > 1e-9 {
		t.Fatalf("Increase = %v ok=%v, want 30 true", inc, ok)
	}
}

func TestCounterDecreaseCountsAsReset(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "restarts", map[string]string{"unit": "api"})
	mustObserve(t, r, "restarts", 0, 100)
	mustObserve(t, r, "restarts", 10*time.Second, 40)

	st := r.Stats()
	if st.Resets != 1 {
		t.Fatalf("Stats().Resets = %d, want 1", st.Resets)
	}
	if st.Samples != 2 {
		t.Fatalf("Stats().Samples = %d, want 2", st.Samples)
	}
}

func TestMarkStaleValidatesSeriesAndTime(t *testing.T) {
	r := newRoller(t)

	if err := r.MarkStale("missing", rateBase); !errors.Is(err, impl.ErrUnknownSeries) {
		t.Fatalf("stale mark on unknown series error = %v, want ErrUnknownSeries", err)
	}
	mustDeclare(t, r, "disk", map[string]string{"device": "sda"})
	mustObserve(t, r, "disk", 10*time.Second, 500)
	if err := r.MarkStale("disk", rateBase.Add(5*time.Second)); !errors.Is(err, impl.ErrStaleBackwards) {
		t.Fatalf("backwards stale mark error = %v, want ErrStaleBackwards", err)
	}
	if err := r.MarkStale("disk", rateBase.Add(20*time.Second)); err != nil {
		t.Fatalf("MarkStale(disk) failed: %v", err)
	}
	if got := r.Stats().StaleMarks; got != 1 {
		t.Fatalf("Stats().StaleMarks = %d, want 1", got)
	}
}

func TestSeriesLimitRejectsNewSeriesWithoutEviction(t *testing.T) {
	r := newRoller(t)
	if err := r.SetMaxSeries(1); err != nil {
		t.Fatalf("SetMaxSeries(1) failed: %v", err)
	}
	mustDeclare(t, r, "a", map[string]string{"job": "a"})
	mustObserve(t, r, "a", 0, 10)
	mustObserve(t, r, "a", 10*time.Second, 20)

	if err := r.Declare("b", map[string]string{"job": "b"}); !errors.Is(err, impl.ErrSeriesLimit) {
		t.Fatalf("over-limit Declare error = %v, want ErrSeriesLimit", err)
	}
	requireSeries(t, r, []string{"a"})
	got, ok := r.Rate("a", time.Minute)
	if !ok || math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("Rate(a) = %v ok=%v, want 1 true; rejected series must not disturb existing data", got, ok)
	}
}

func TestLimitsRejectNonPositiveValues(t *testing.T) {
	r := newRoller(t)

	if err := r.SetMaxSeries(0); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetMaxSeries(0) error = %v, want ErrInvalidLimit", err)
	}
	if err := r.SetMaxSeries(-3); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetMaxSeries(-3) error = %v, want ErrInvalidLimit", err)
	}
	if err := r.SetStaleAfter(0); !errors.Is(err, impl.ErrInvalidStale) {
		t.Fatalf("SetStaleAfter(0) error = %v, want ErrInvalidStale", err)
	}
	if err := r.SetStaleAfter(-time.Second); !errors.Is(err, impl.ErrInvalidStale) {
		t.Fatalf("SetStaleAfter(-1s) error = %v, want ErrInvalidStale", err)
	}
	if err := r.SetStaleAfter(time.Minute); err != nil {
		t.Fatalf("SetStaleAfter(1m) failed: %v", err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "hits", map[string]string{"route": "/health"})
	mustDeclare(t, r, "errors", map[string]string{"route": "/health"})
	mustObserve(t, r, "hits", 0, 50)
	mustObserve(t, r, "hits", 10*time.Second, 70)

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	restored := impl.NewCounterRateRoller(time.Minute)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	want := r.Series()
	got := restored.Series()
	if len(got) != len(want) {
		t.Fatalf("restored Series() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("restored Series() = %v, want %v", got, want)
		}
	}
	rate, ok := restored.Rate("hits", time.Minute)
	if !ok || math.Abs(rate-2.0) > 1e-9 {
		t.Fatalf("restored Rate(hits) = %v ok=%v, want 2 true", rate, ok)
	}
	if restored.Stats() != r.Stats() {
		t.Fatalf("restored Stats() = %+v, want %+v", restored.Stats(), r.Stats())
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	r := newRoller(t)
	mustDeclare(t, r, "clock", map[string]string{"unit": "ns"})

	if err := r.Restore([]byte("this is not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	requireSeries(t, r, []string{"clock"})
}

func TestConcurrentObserveAcrossSeries(t *testing.T) {
	r := newRoller(t)
	const seriesCount = 8
	const samplesPerSeries = 25
	for i := 0; i < seriesCount; i++ {
		mustDeclare(t, r, fmt.Sprintf("worker_%02d", i), map[string]string{"worker": fmt.Sprintf("%02d", i)})
	}

	var wg sync.WaitGroup
	for i := 0; i < seriesCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("worker_%02d", i)
			for j := 0; j < samplesPerSeries; j++ {
				at := rateBase.Add(time.Duration(j) * time.Second)
				if err := r.Observe(name, at, float64(j*10)); err != nil {
					t.Errorf("concurrent Observe(%q, sample %d) failed: %v", name, j, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	st := r.Stats()
	if st.Series != seriesCount {
		t.Fatalf("Stats().Series = %d, want %d", st.Series, seriesCount)
	}
	if st.Samples != seriesCount*samplesPerSeries {
		t.Fatalf("Stats().Samples = %d, want %d", st.Samples, seriesCount*samplesPerSeries)
	}
	if st.Dropped != 0 {
		t.Fatalf("Stats().Dropped = %d, want 0", st.Dropped)
	}
}
