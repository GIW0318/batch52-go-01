package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-infra-sre-03"
)

var guardBase = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func newGuard(t *testing.T) *impl.MetricCardinalityGuard {
	t.Helper()
	g := impl.NewMetricCardinalityGuard()
	if err := g.SetColdAfter(time.Hour); err != nil {
		t.Fatalf("SetColdAfter(1h) failed: %v", err)
	}
	return g
}

func mustRegisterLabels(t *testing.T, g *impl.MetricCardinalityGuard, metric string, labels map[string]string) impl.SeriesID {
	t.Helper()
	id, err := g.Register(metric, labels)
	if err != nil {
		t.Fatalf("Register(%q, %v) failed: %v", metric, labels, err)
	}
	if id == "" {
		t.Fatalf("Register(%q, %v) returned an empty series id", metric, labels)
	}
	return id
}

func mustTouch(t *testing.T, g *impl.MetricCardinalityGuard, id impl.SeriesID, at time.Time) {
	t.Helper()
	if err := g.Touch(string(id), at); err != nil {
		t.Fatalf("Touch(%q) failed: %v", id, err)
	}
}

func TestRegisterRejectsInvalidMetricAndLabels(t *testing.T) {
	g := newGuard(t)

	if _, err := g.Register("   ", nil); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("blank metric error = %v, want ErrInvalidMetric", err)
	}
	if _, err := g.Register("http_requests", map[string]string{"": "count"}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("empty label key error = %v, want ErrInvalidLabels", err)
	}
	if _, err := g.Register("http_requests", map[string]string{"path": "  "}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("blank label value error = %v, want ErrInvalidLabels", err)
	}
	if got := g.Stats().Series; got != 0 {
		t.Fatalf("Stats().Series = %d after rejected registrations, want 0", got)
	}
}

func TestRegisterDeduplicatesSameLabelSet(t *testing.T) {
	g := newGuard(t)

	first := mustRegisterLabels(t, g, "http_requests", map[string]string{"code": "200", "path": "/a"})
	second := mustRegisterLabels(t, g, "http_requests", map[string]string{"path": "/a", "code": "200"})
	if first != second {
		t.Fatalf("same label set produced ids %q and %q, want one id", first, second)
	}
	if got := g.Stats().Series; got != 1 {
		t.Fatalf("Stats().Series = %d, want 1", got)
	}
	if got := len(g.Series("http_requests")); got != 1 {
		t.Fatalf("Series(http_requests) has %d entries, want 1", got)
	}
}

func TestRegisterAssignsDistinctIDs(t *testing.T) {
	g := newGuard(t)

	seen := map[impl.SeriesID]bool{}
	for _, host := range []string{"node-a", "node-b", "node-c"} {
		id := mustRegisterLabels(t, g, "cpu_seconds", map[string]string{"host": host})
		seen[id] = true
	}
	if len(seen) != 3 {
		t.Fatalf("three label sets produced %d distinct ids, want 3", len(seen))
	}
	if got := g.Stats().Series; got != 3 {
		t.Fatalf("Stats().Series = %d, want 3", got)
	}
}

func TestRegisterRejectsBeyondLimit(t *testing.T) {
	g := newGuard(t)

	if err := g.SetLimit("mq_depth", 2); err != nil {
		t.Fatalf("SetLimit(mq_depth, 2) failed: %v", err)
	}
	mustRegisterLabels(t, g, "mq_depth", map[string]string{"queue": "a"})
	mustRegisterLabels(t, g, "mq_depth", map[string]string{"queue": "b"})
	if _, err := g.Register("mq_depth", map[string]string{"queue": "c"}); !errors.Is(err, impl.ErrSeriesLimit) {
		t.Fatalf("over-limit Register error = %v, want ErrSeriesLimit", err)
	}
	if got := g.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if got := len(g.Series("mq_depth")); got != 2 {
		t.Fatalf("Series(mq_depth) has %d entries after rejection, want 2", got)
	}
}

func TestSetLimitValidatesAndFeedsExplain(t *testing.T) {
	g := newGuard(t)

	if err := g.SetLimit("  ", 3); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("blank metric limit error = %v, want ErrInvalidMetric", err)
	}
	if err := g.SetLimit("api", 0); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetLimit(api, 0) error = %v, want ErrInvalidLimit", err)
	}
	if err := g.SetLimit("api", -2); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetLimit(api, -2) error = %v, want ErrInvalidLimit", err)
	}
	if err := g.SetLimit("api", 3); err != nil {
		t.Fatalf("SetLimit(api, 3) failed: %v", err)
	}
	lim, err := g.Explain("api")
	if err != nil {
		t.Fatalf("Explain(api) failed: %v", err)
	}
	if lim.Metric != "api" || lim.Max != 3 {
		t.Fatalf("Explain(api) = %+v, want metric api with max 3", lim)
	}
}

func TestOverflowPolicyValidation(t *testing.T) {
	g := newGuard(t)

	if err := g.SetOverflow("bogus"); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("unknown policy error = %v, want ErrInvalidPolicy", err)
	}
	for _, policy := range []string{impl.PolicyReject, impl.PolicyAggregate, impl.PolicyEvictOldest} {
		if err := g.SetOverflow(policy); err != nil {
			t.Fatalf("SetOverflow(%q) failed: %v", policy, err)
		}
	}
	if err := g.SetDropLabels("http_requests", []string{"pod"}); err != nil {
		t.Fatalf("SetDropLabels(http_requests) failed: %v", err)
	}
	if err := g.SetDropLabels("  ", []string{"pod"}); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("blank metric drop labels error = %v, want ErrInvalidMetric", err)
	}
}

func TestTouchUnknownSeriesRejected(t *testing.T) {
	g := newGuard(t)

	if err := g.Touch("series-missing", guardBase); !errors.Is(err, impl.ErrUnknownSeries) {
		t.Fatalf("Touch on unknown series error = %v, want ErrUnknownSeries", err)
	}
}

func TestTouchMovesLastTouchForwardOnly(t *testing.T) {
	g := newGuard(t)
	id := mustRegisterLabels(t, g, "latency", map[string]string{"route": "/x"})

	mustTouch(t, g, id, guardBase.Add(2*time.Hour))
	if err := g.Touch(string(id), guardBase.Add(time.Hour)); err != nil {
		t.Fatalf("backwards Touch should be ignored without error, got %v", err)
	}
	infos := g.Series("latency")
	if len(infos) != 1 {
		t.Fatalf("Series(latency) has %d entries, want 1", len(infos))
	}
	if !infos[0].LastTouch.Equal(guardBase.Add(2 * time.Hour)) {
		t.Fatalf("LastTouch = %v after backwards touch, want %v", infos[0].LastTouch, guardBase.Add(2*time.Hour))
	}
	mustTouch(t, g, id, guardBase.Add(3*time.Hour))
	infos = g.Series("latency")
	if !infos[0].LastTouch.Equal(guardBase.Add(3 * time.Hour)) {
		t.Fatalf("LastTouch = %v after forward touch, want %v", infos[0].LastTouch, guardBase.Add(3*time.Hour))
	}
}

func TestDropRemovesSeriesAndCounts(t *testing.T) {
	g := newGuard(t)
	id := mustRegisterLabels(t, g, "sessions", map[string]string{"tenant": "acme"})

	if err := g.Drop(string(id)); err != nil {
		t.Fatalf("Drop failed: %v", err)
	}
	if got := g.Stats().Dropped; got != 1 {
		t.Fatalf("Stats().Dropped = %d, want 1", got)
	}
	if got := len(g.Series("sessions")); got != 0 {
		t.Fatalf("Series(sessions) has %d entries after drop, want 0", got)
	}
	if err := g.Drop(string(id)); !errors.Is(err, impl.ErrUnknownSeries) {
		t.Fatalf("second Drop error = %v, want ErrUnknownSeries", err)
	}
}

func TestExplainReportsLimitAndCount(t *testing.T) {
	g := newGuard(t)

	if err := g.SetLimit("http", 5); err != nil {
		t.Fatalf("SetLimit(http, 5) failed: %v", err)
	}
	mustRegisterLabels(t, g, "http", map[string]string{"path": "/a"})
	mustRegisterLabels(t, g, "http", map[string]string{"path": "/b"})
	lim, err := g.Explain("http")
	if err != nil {
		t.Fatalf("Explain(http) failed: %v", err)
	}
	if lim.Metric != "http" || lim.Max != 5 || lim.Count != 2 || lim.Policy != impl.PolicyReject {
		t.Fatalf("Explain(http) = %+v, want metric http, max 5, count 2, reject policy", lim)
	}
	if _, err := g.Explain("ghost_metric"); !errors.Is(err, impl.ErrUnknownMetric) {
		t.Fatalf("Explain on unknown metric error = %v, want ErrUnknownMetric", err)
	}
}

func TestCompactEvictsColdSeries(t *testing.T) {
	g := newGuard(t)
	a := mustRegisterLabels(t, g, "cold_metric", map[string]string{"shard": "a"})
	b := mustRegisterLabels(t, g, "cold_metric", map[string]string{"shard": "b"})
	mustTouch(t, g, a, guardBase)
	mustTouch(t, g, b, guardBase)

	if got := g.Compact(guardBase.Add(2 * time.Hour)); got != 2 {
		t.Fatalf("Compact removed %d series, want 2", got)
	}
	if got := g.Stats().Evicted; got != 2 {
		t.Fatalf("Stats().Evicted = %d, want 2", got)
	}
	if got := len(g.Series("cold_metric")); got != 0 {
		t.Fatalf("Series(cold_metric) has %d entries after compaction, want 0", got)
	}
	if got := g.Compact(guardBase.Add(2 * time.Hour)); got != 0 {
		t.Fatalf("second Compact removed %d series, want 0", got)
	}
}

func TestEvictOldestPolicyAcceptsNewSeries(t *testing.T) {
	g := newGuard(t)
	if err := g.SetLimit("containers", 1); err != nil {
		t.Fatalf("SetLimit(containers, 1) failed: %v", err)
	}
	if err := g.SetOverflow(impl.PolicyEvictOldest); err != nil {
		t.Fatalf("SetOverflow(evict_oldest) failed: %v", err)
	}
	first := mustRegisterLabels(t, g, "containers", map[string]string{"pod": "a"})
	mustTouch(t, g, first, guardBase)
	second := mustRegisterLabels(t, g, "containers", map[string]string{"pod": "b"})
	mustTouch(t, g, second, guardBase.Add(time.Minute))

	if got := g.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
	if got := len(g.Series("containers")); got != 1 {
		t.Fatalf("Series(containers) has %d entries, want 1", got)
	}
}

func TestSeriesReturnsCreationOrder(t *testing.T) {
	g := newGuard(t)
	first := mustRegisterLabels(t, g, "orders", map[string]string{"state": "new"})
	second := mustRegisterLabels(t, g, "orders", map[string]string{"state": "paid"})
	third := mustRegisterLabels(t, g, "orders", map[string]string{"state": "done"})

	infos := g.Series("orders")
	if len(infos) != 3 {
		t.Fatalf("Series(orders) has %d entries, want 3", len(infos))
	}
	want := []impl.SeriesID{first, second, third}
	for i := range want {
		if infos[i].ID != want[i] {
			t.Fatalf("Series(orders)[%d].ID = %q, want %q", i, infos[i].ID, want[i])
		}
	}
	if infos[0].Metric != "orders" || infos[0].Labels["state"] != "new" {
		t.Fatalf("first series info = %+v, want metric orders and state new", infos[0])
	}
}

func TestSnapshotRestoreKeepsSeriesAndCounters(t *testing.T) {
	g := newGuard(t)
	if err := g.SetLimit("http", 7); err != nil {
		t.Fatalf("SetLimit(http, 7) failed: %v", err)
	}
	id := mustRegisterLabels(t, g, "http", map[string]string{"path": "/a", "code": "200"})
	mustTouch(t, g, id, guardBase.Add(time.Minute))

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMetricCardinalityGuard()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	lim, err := restored.Explain("http")
	if err != nil || lim.Max != 7 {
		t.Fatalf("restored Explain(http) = %+v err=%v, want max 7", lim, err)
	}
	infos := restored.Series("http")
	if len(infos) != 1 || infos[0].ID != id {
		t.Fatalf("restored Series(http) = %+v, want the original series %q", infos, id)
	}
	if restored.Stats() != g.Stats() {
		t.Fatalf("restored Stats = %+v, want %+v", restored.Stats(), g.Stats())
	}
	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := len(restored.Series("http")); got != 1 {
		t.Fatalf("restored series count after rejected Restore = %d, want 1", got)
	}
}

func TestConcurrentRegisterSameLabelsYieldsOneID(t *testing.T) {
	g := newGuard(t)

	const workers = 8
	var wg sync.WaitGroup
	ids := make(chan impl.SeriesID, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := g.Register("sys_metric", map[string]string{"host": "node-a"})
			if err != nil {
				errs <- err
				return
			}
			ids <- id
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Register failed: %v", err)
	}
	seen := map[impl.SeriesID]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("concurrent Register produced %d distinct ids, want 1", len(seen))
	}
	if got := g.Stats().Series; got != 1 {
		t.Fatalf("Stats().Series = %d, want 1", got)
	}
}
