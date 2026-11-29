package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl2-01"
)

var poolNow = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func poolConfig() impl.Config {
	return impl.Config{
		MaxProxies:    4,
		MaxPerSite:    1,
		LeaseTTL:      30 * time.Second,
		FailThreshold: 3,
		BackoffBase:   2 * time.Second,
		BackoffMax:    16 * time.Second,
		DefaultQuota:  2,
		SiteBan:       5 * time.Minute,
	}
}

func newPool(t *testing.T) *impl.ProxyPoolBroker {
	t.Helper()
	b := impl.NewProxyPoolBroker(poolConfig())
	b.SetNow(poolNow)
	return b
}

func registerProxy(t *testing.T, b *impl.ProxyPoolBroker, id, host string, region impl.Region) {
	t.Helper()
	if err := b.Register(impl.Proxy{ID: id, Host: host, Region: region}); err != nil {
		t.Fatalf("Register(%s) failed: %v", id, err)
	}
}

func leaseFor(t *testing.T, b *impl.ProxyPoolBroker, host string, region impl.Region) impl.Lease {
	t.Helper()
	lease, err := b.Lease(host, region)
	if err != nil {
		t.Fatalf("Lease(%s) failed: %v", host, err)
	}
	return lease
}

func reportLease(t *testing.T, b *impl.ProxyPoolBroker, id string, outcome impl.Outcome) {
	t.Helper()
	if err := b.Report(id, outcome); err != nil {
		t.Fatalf("Report(%s) failed: %v", id, err)
	}
}

func TestRegisterRejectsBlankProxy(t *testing.T) {
	b := newPool(t)

	if err := b.Register(impl.Proxy{ID: "", Host: "exit-1", Region: impl.RegionCN}); !errors.Is(err, impl.ErrInvalidProxy) {
		t.Fatalf("blank id error = %v, want ErrInvalidProxy", err)
	}
	if err := b.Register(impl.Proxy{ID: "p1", Host: "   ", Region: impl.RegionCN}); !errors.Is(err, impl.ErrInvalidProxy) {
		t.Fatalf("blank host error = %v, want ErrInvalidProxy", err)
	}
	if err := b.Register(impl.Proxy{ID: "p2", Host: "exit-2", Region: impl.Region("")}); !errors.Is(err, impl.ErrInvalidRegion) {
		t.Fatalf("blank region error = %v, want ErrInvalidRegion", err)
	}
}

func TestRegisterRejectsDuplicateAndOverLimit(t *testing.T) {
	b := newPool(t)

	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)
	if err := b.Register(impl.Proxy{ID: "p1", Host: "exit-1b", Region: impl.RegionCN}); !errors.Is(err, impl.ErrDuplicateProxy) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateProxy", err)
	}
	registerProxy(t, b, "p2", "exit-2", impl.RegionCN)
	registerProxy(t, b, "p3", "exit-3", impl.RegionCN)
	registerProxy(t, b, "p4", "exit-4", impl.RegionCN)
	if err := b.Register(impl.Proxy{ID: "p5", Host: "exit-5", Region: impl.RegionCN}); !errors.Is(err, impl.ErrProxyLimit) {
		t.Fatalf("over-limit error = %v, want ErrProxyLimit", err)
	}
	if got := b.Stats().Proxies; got != 4 {
		t.Fatalf("Stats().Proxies = %d, want 4", got)
	}
}

func TestLeaseRejectsBlankHostAndMissingRegion(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	if _, err := b.Lease("  ", impl.RegionCN); !errors.Is(err, impl.ErrInvalidHost) {
		t.Fatalf("blank host error = %v, want ErrInvalidHost", err)
	}
	if _, err := b.Lease("shop.example", impl.RegionUS); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("missing region error = %v, want ErrNoProxy", err)
	}
}

func TestLeasePrefersHealthiestProxy(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)
	registerProxy(t, b, "p2", "exit-2", impl.RegionCN)

	first := leaseFor(t, b, "shop.example", impl.RegionCN)
	if first.ProxyID != "p1" {
		t.Fatalf("first lease proxy = %q, want p1 (lowest id wins the tie)", first.ProxyID)
	}
	reportLease(t, b, first.ID, impl.OutcomeTimeout)

	second := leaseFor(t, b, "shop.example", impl.RegionCN)
	if second.ProxyID != "p2" {
		t.Fatalf("lease after p1 degradation proxy = %q, want p2", second.ProxyID)
	}
	reportLease(t, b, second.ID, impl.OutcomeTimeout)

	third := leaseFor(t, b, "shop.example", impl.RegionCN)
	if third.ProxyID != "p1" {
		t.Fatalf("tied lease proxy = %q, want p1", third.ProxyID)
	}
}

func TestLeaseRespectsPerSiteCap(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	leaseFor(t, b, "shop.example", impl.RegionCN)
	if _, err := b.Lease("shop.example", impl.RegionCN); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("second lease on same site error = %v, want ErrNoProxy", err)
	}
	leaseFor(t, b, "news.example", impl.RegionCN)
}

func TestLeaseEnforcesRegionQuota(t *testing.T) {
	cfg := poolConfig()
	cfg.MaxPerSite = 3
	b := impl.NewProxyPoolBroker(cfg)
	b.SetNow(poolNow)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	leaseFor(t, b, "shop.example", impl.RegionCN)
	leaseFor(t, b, "news.example", impl.RegionCN)
	if _, err := b.Lease("blog.example", impl.RegionCN); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("third lease error = %v, want ErrQuotaExceeded", err)
	}
	if got := b.Stats().QuotaRejects; got != 1 {
		t.Fatalf("Stats().QuotaRejects = %d, want 1", got)
	}
}

func TestQuotaIsCountedPerRegion(t *testing.T) {
	cfg := poolConfig()
	cfg.DefaultQuota = 1
	b := impl.NewProxyPoolBroker(cfg)
	b.SetNow(poolNow)
	if err := b.SetQuota("cn", 1); err != nil {
		t.Fatalf("SetQuota(cn) failed: %v", err)
	}
	if err := b.SetQuota("us", 2); err != nil {
		t.Fatalf("SetQuota(us) failed: %v", err)
	}
	registerProxy(t, b, "p-cn", "exit-cn", impl.RegionCN)
	registerProxy(t, b, "p-us", "exit-us", impl.RegionUS)

	leaseFor(t, b, "shop.example", impl.RegionCN)
	if _, err := b.Lease("news.example", impl.RegionCN); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("second cn lease error = %v, want ErrQuotaExceeded", err)
	}
	leaseFor(t, b, "shop.example", impl.RegionUS)
}

func TestConsecutiveFailuresEnterBackoff(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	for i := 0; i < 3; i++ {
		lease := leaseFor(t, b, "shop.example", impl.RegionCN)
		reportLease(t, b, lease.ID, impl.OutcomeTimeout)
	}
	if got := b.Stats().Backoff; got != 1 {
		t.Fatalf("Stats().Backoff = %d, want 1", got)
	}
	if _, err := b.Lease("shop.example", impl.RegionCN); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("lease during backoff error = %v, want ErrNoProxy", err)
	}
}

func TestBackoffExpiresAfterDeadline(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	for i := 0; i < 3; i++ {
		lease := leaseFor(t, b, "shop.example", impl.RegionCN)
		reportLease(t, b, lease.ID, impl.OutcomeTimeout)
	}
	if _, err := b.Lease("shop.example", impl.RegionCN); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("lease during backoff error = %v, want ErrNoProxy", err)
	}
	b.SetNow(poolNow.Add(3 * time.Second))
	leaseFor(t, b, "shop.example", impl.RegionCN)
}

func TestHealthScoreFollowsOutcomeWeights(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	if got, err := b.Score("p1"); err != nil || got != 100 {
		t.Fatalf("fresh score = %d, err = %v, want 100", got, err)
	}

	steps := []struct {
		outcome impl.Outcome
		want    int
	}{
		{impl.OutcomeTimeout, 92},
		{impl.OutcomeTimeout, 84},
		{impl.OutcomeSuccess, 88},
		{impl.OutcomeTimeout, 80},
		{impl.OutcomeTimeout, 72},
	}
	for i, step := range steps {
		lease := leaseFor(t, b, "shop.example", impl.RegionCN)
		reportLease(t, b, lease.ID, step.outcome)
		if got, err := b.Score("p1"); err != nil || got != step.want {
			t.Fatalf("step %d score = %d, err = %v, want %d", i, got, err, step.want)
		}
	}
	if got := b.Stats().Backoff; got != 0 {
		t.Fatalf("Stats().Backoff = %d, want 0 after a success reset", got)
	}
}

func TestReportRejectsUnknownLease(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	if err := b.Report("lease-missing", impl.OutcomeSuccess); !errors.Is(err, impl.ErrUnknownLease) {
		t.Fatalf("unknown lease report error = %v, want ErrUnknownLease", err)
	}
}

func TestReleaseFreesLeaseAndBumpsGeneration(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	first := leaseFor(t, b, "shop.example", impl.RegionCN)
	if err := b.Release(first); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if got := b.Stats().Leased; got != 0 {
		t.Fatalf("Stats().Leased after release = %d, want 0", got)
	}
	if err := b.Release(first); !errors.Is(err, impl.ErrUnknownLease) {
		t.Fatalf("double release error = %v, want ErrUnknownLease", err)
	}

	second := leaseFor(t, b, "shop.example", impl.RegionCN)
	if second.Generation <= first.Generation {
		t.Fatalf("generation after re-lease = %d, want > %d", second.Generation, first.Generation)
	}
}

func TestSweepReclaimsExpiredLeases(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	leaseFor(t, b, "shop.example", impl.RegionCN)
	later := poolNow.Add(31 * time.Second)
	b.SetNow(later)
	if removed := b.Sweep(later); removed != 1 {
		t.Fatalf("Sweep returned %d, want 1", removed)
	}
	if got := b.Stats().Leased; got != 0 {
		t.Fatalf("Stats().Leased after sweep = %d, want 0", got)
	}
	if got := b.Stats().Reclaimed; got != 1 {
		t.Fatalf("Stats().Reclaimed = %d, want 1", got)
	}
	leaseFor(t, b, "shop.example", impl.RegionCN)
}

func TestConcurrentLeaseHonorsQuota(t *testing.T) {
	cfg := poolConfig()
	cfg.MaxPerSite = 5
	b := impl.NewProxyPoolBroker(cfg)
	b.SetNow(poolNow)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	quotaRejected := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.Lease("shop.example", impl.RegionCN)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				granted++
			case errors.Is(err, impl.ErrQuotaExceeded):
				quotaRejected++
			}
		}()
	}
	wg.Wait()

	if granted != 2 {
		t.Fatalf("granted leases = %d, want exactly 2", granted)
	}
	if quotaRejected != workers-2 {
		t.Fatalf("quota rejections = %d, want %d", quotaRejected, workers-2)
	}
}

func TestSnapshotRestoreKeepsBackoff(t *testing.T) {
	b := newPool(t)
	registerProxy(t, b, "p1", "exit-1", impl.RegionCN)
	for i := 0; i < 3; i++ {
		lease := leaseFor(t, b, "shop.example", impl.RegionCN)
		reportLease(t, b, lease.ID, impl.OutcomeTimeout)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewProxyPoolBroker(poolConfig())
	restored.SetNow(poolNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Stats().Backoff; got != 1 {
		t.Fatalf("restored Stats().Backoff = %d, want 1", got)
	}
	if _, err := restored.Lease("shop.example", impl.RegionCN); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("lease after restore error = %v, want ErrNoProxy", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Backoff; got != 1 {
		t.Fatalf("Stats().Backoff after rejected restore = %d, want 1", got)
	}
}
