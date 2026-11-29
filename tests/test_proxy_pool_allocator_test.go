package task

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl-04"
)

var allocNow = time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)

func allocFixture(t *testing.T) *impl.ProxyPoolAllocator {
	t.Helper()
	a := impl.NewProxyPoolAllocator(impl.AllocConfig{
		MaxLeasesPerProxy: 2,
		StickyTTL:         2 * time.Minute,
		CooldownBase:      time.Second,
		CooldownCap:       8 * time.Second,
		WindowSize:        8,
	})
	a.SetNow(allocNow)
	return a
}

func singleLeaseFixture(t *testing.T) *impl.ProxyPoolAllocator {
	t.Helper()
	a := impl.NewProxyPoolAllocator(impl.AllocConfig{
		MaxLeasesPerProxy: 1,
		StickyTTL:         2 * time.Minute,
		CooldownBase:      time.Second,
		CooldownCap:       8 * time.Second,
		WindowSize:        8,
	})
	a.SetNow(allocNow)
	return a
}

func addProxy(t *testing.T, a *impl.ProxyPoolAllocator, id, region, group string, latency int) {
	t.Helper()
	if err := a.Add(impl.ProxySpec{ID: id, Region: region, Group: group, LatencyMs: latency}); err != nil {
		t.Fatalf("Add(%s) failed: %v", id, err)
	}
}

func grab(t *testing.T, a *impl.ProxyPoolAllocator, site, task, region string) impl.Lease {
	t.Helper()
	lease, err := a.Acquire(impl.Requirement{Site: site, Task: task, Region: region})
	if err != nil {
		t.Fatalf("Acquire(%s/%s) failed: %v", site, task, err)
	}
	return lease
}

func TestAddRejectsInvalidProxy(t *testing.T) {
	a := allocFixture(t)

	if err := a.Add(impl.ProxySpec{ID: "", Region: "eu"}); !errors.Is(err, impl.ErrProxyRequired) {
		t.Fatalf("blank proxy id error = %v, want ErrProxyRequired", err)
	}
	if err := a.Add(impl.ProxySpec{ID: "p1", Region: " "}); !errors.Is(err, impl.ErrRegionRequired) {
		t.Fatalf("blank region error = %v, want ErrRegionRequired", err)
	}
	addProxy(t, a, "p1", "eu", "", 20)
	if err := a.Add(impl.ProxySpec{ID: "p1", Region: "eu"}); !errors.Is(err, impl.ErrProxyExists) {
		t.Fatalf("duplicate proxy error = %v, want ErrProxyExists", err)
	}
}

func TestAcquireRespectsPerProxyCap(t *testing.T) {
	a := allocFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	grab(t, a, "shop", "task-1", "eu")
	grab(t, a, "shop", "task-2", "eu")
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-3", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("lease over the per proxy cap error = %v, want ErrNoProxy", err)
	}
	stats := a.Stats()
	if stats.Proxies != 1 || stats.Leased != 2 {
		t.Fatalf("pool stats = %+v, want one proxy with two leases", stats)
	}
}

func TestAcquirePrefersSiteGroup(t *testing.T) {
	a := allocFixture(t)
	addProxy(t, a, "p1", "eu", "g1", 20)
	addProxy(t, a, "p2", "eu", "", 20)
	if err := a.SetAffinity("shop", "g1"); err != nil {
		t.Fatalf("SetAffinity failed: %v", err)
	}

	lease := grab(t, a, "shop", "task-1", "eu")
	if lease.ProxyID != "p1" {
		t.Fatalf("lease proxy = %s, want p1 from the site group", lease.ProxyID)
	}
	if lease.Degraded {
		t.Fatal("a site group hit must not be marked as degraded")
	}
}

func TestAcquireDegradesToGeneralGroup(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "g1", 20)
	addProxy(t, a, "p2", "eu", "", 20)
	if err := a.SetAffinity("shop", "g1"); err != nil {
		t.Fatalf("SetAffinity failed: %v", err)
	}

	first := grab(t, a, "shop", "task-1", "eu")
	if first.ProxyID != "p1" {
		t.Fatalf("first lease proxy = %s, want p1", first.ProxyID)
	}
	second := grab(t, a, "shop", "task-2", "eu")
	if second.ProxyID != "p2" {
		t.Fatalf("degraded lease proxy = %s, want p2 from the general group", second.ProxyID)
	}
	if !second.Degraded {
		t.Fatal("a general group fallback must be marked as degraded")
	}
}

func TestStickyLeaseReturnsSameProxy(t *testing.T) {
	a := allocFixture(t)
	addProxy(t, a, "p1", "eu", "", 10)
	addProxy(t, a, "p2", "eu", "", 10)

	first := grab(t, a, "shop", "task-1", "eu")
	if err := a.Release(first, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	second := grab(t, a, "shop", "task-1", "eu")
	if second.ProxyID != first.ProxyID {
		t.Fatalf("sticky lease proxy = %s, want the previous %s", second.ProxyID, first.ProxyID)
	}
	if !second.Sticky {
		t.Fatal("second lease inside the sticky window must be marked sticky")
	}
	if err := a.Release(second, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	a.SetNow(allocNow.Add(2*time.Minute + time.Second))
	third := grab(t, a, "shop", "task-1", "eu")
	if third.Sticky {
		t.Fatalf("lease after the sticky window expired is still marked sticky for %s", third.ProxyID)
	}
}

func TestReleaseFreesSlot(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	first := grab(t, a, "shop", "task-1", "eu")
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("second lease error = %v, want ErrNoProxy", err)
	}
	if err := a.Release(first, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); err != nil {
		t.Fatalf("Acquire after Release failed: %v", err)
	}
}

func TestFailureEntersCooldown(t *testing.T) {
	a := allocFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)
	addProxy(t, a, "p2", "eu", "", 20)

	lease := grab(t, a, "shop", "task-1", "eu")
	if lease.ProxyID != "p1" {
		t.Fatalf("first lease proxy = %s, want p1", lease.ProxyID)
	}
	if err := a.Release(lease, impl.OutcomeHardFailure); err != nil {
		t.Fatalf("Release(hard failure) failed: %v", err)
	}
	health, ok := a.Report("p1")
	if !ok {
		t.Fatal("Report(p1) not found after a failed release")
	}
	if !health.Cooling {
		t.Fatalf("p1 health = %+v, want the proxy to be cooling", health)
	}
	next := grab(t, a, "shop", "task-2", "eu")
	if next.ProxyID != "p2" {
		t.Fatalf("lease during cooldown proxy = %s, want p2", next.ProxyID)
	}
}

func TestCooldownGrowsAndCaps(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	fail := func(at time.Time) {
		t.Helper()
		a.SetNow(at)
		lease := grab(t, a, "shop", "task-1", "eu")
		if err := a.Release(lease, impl.OutcomeHardFailure); err != nil {
			t.Fatalf("Release(hard failure) at %v failed: %v", at, err)
		}
	}
	expectBlocked := func(at time.Time) {
		t.Helper()
		a.SetNow(at)
		if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
			t.Fatalf("Acquire at %v error = %v, want ErrNoProxy inside the cooldown", at, err)
		}
	}
	expectOpen := func(at time.Time) {
		t.Helper()
		a.SetNow(at)
		health, ok := a.Report("p1")
		if !ok {
			t.Fatalf("Report(p1) at %v not found", at)
		}
		if health.Cooling {
			t.Fatalf("p1 still cooling at %v, want the cooldown to be over", at)
		}
	}

	fail(allocNow)
	expectBlocked(allocNow.Add(time.Second - time.Millisecond))
	expectOpen(allocNow.Add(time.Second))

	fail(allocNow.Add(time.Second))
	expectBlocked(allocNow.Add(3*time.Second - time.Millisecond))
	expectOpen(allocNow.Add(3 * time.Second))

	fail(allocNow.Add(3 * time.Second))
	expectBlocked(allocNow.Add(7*time.Second - time.Millisecond))
	expectOpen(allocNow.Add(7 * time.Second))

	fail(allocNow.Add(7 * time.Second))
	expectBlocked(allocNow.Add(15*time.Second - time.Millisecond))
	expectOpen(allocNow.Add(15 * time.Second))

	fail(allocNow.Add(15 * time.Second))
	expectBlocked(allocNow.Add(23*time.Second - time.Millisecond))
	expectOpen(allocNow.Add(23 * time.Second))
}

func TestSuccessResetsFailureStreak(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	first := grab(t, a, "shop", "task-1", "eu")
	if err := a.Release(first, impl.OutcomeHardFailure); err != nil {
		t.Fatalf("Release(hard failure) failed: %v", err)
	}

	a.SetNow(allocNow.Add(time.Second))
	second := grab(t, a, "shop", "task-2", "eu")
	if err := a.Release(second, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release(success) failed: %v", err)
	}
	health, ok := a.Report("p1")
	if !ok {
		t.Fatal("Report(p1) not found")
	}
	if health.ConsecutiveFailures != 0 {
		t.Fatalf("ConsecutiveFailures = %d, want 0 after a success", health.ConsecutiveFailures)
	}

	a.SetNow(allocNow.Add(2 * time.Second))
	third := grab(t, a, "shop", "task-3", "eu")
	if err := a.Release(third, impl.OutcomeHardFailure); err != nil {
		t.Fatalf("Release(hard failure) failed: %v", err)
	}

	a.SetNow(allocNow.Add(3*time.Second - time.Millisecond))
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-4", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("Acquire inside the first step cooldown error = %v, want ErrNoProxy", err)
	}
	a.SetNow(allocNow.Add(3 * time.Second))
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-4", Region: "eu"}); err != nil {
		t.Fatalf("Acquire after the reset step failed: %v", err)
	}
}

func TestDrainStopsNewLeases(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	held := grab(t, a, "shop", "task-1", "eu")
	if err := a.Drain("p1"); err != nil {
		t.Fatalf("Drain(p1) failed: %v", err)
	}
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("Acquire from a draining proxy error = %v, want ErrNoProxy", err)
	}
	health, ok := a.Report("p1")
	if !ok || !health.Draining {
		t.Fatalf("health = %+v ok=%v, want draining", health, ok)
	}
	if err := a.Release(held, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release of an existing lease during drain failed: %v", err)
	}
	if err := a.Activate("p1"); err != nil {
		t.Fatalf("Activate(p1) failed: %v", err)
	}
	if _, err := a.Acquire(impl.Requirement{Site: "shop", Task: "task-3", Region: "eu"}); err != nil {
		t.Fatalf("Acquire after Activate failed: %v", err)
	}
}

func TestRemoveRejectsLeasedProxy(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	lease := grab(t, a, "shop", "task-1", "eu")
	if err := a.Remove("p1"); !errors.Is(err, impl.ErrProxyLeased) {
		t.Fatalf("Remove of a leased proxy error = %v, want ErrProxyLeased", err)
	}
	if err := a.Release(lease, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if err := a.Remove("p1"); err != nil {
		t.Fatalf("Remove after Release failed: %v", err)
	}
	if _, ok := a.Report("p1"); ok {
		t.Fatal("removed proxy is still reported")
	}
	if err := a.Remove("p1"); !errors.Is(err, impl.ErrProxyNotFound) {
		t.Fatalf("second Remove error = %v, want ErrProxyNotFound", err)
	}
}

func TestHealthScoreCombinesSuccessAndLatency(t *testing.T) {
	a := impl.NewProxyPoolAllocator(impl.AllocConfig{
		MaxLeasesPerProxy: 4,
		StickyTTL:         time.Minute,
		CooldownBase:      time.Second,
		CooldownCap:       8 * time.Second,
		WindowSize:        8,
	})
	a.SetNow(allocNow)
	addProxy(t, a, "fast", "eu", "g1", 10)
	addProxy(t, a, "slow", "eu", "g2", 400)
	addProxy(t, a, "flaky", "eu", "g3", 10)
	for site, group := range map[string]string{"s1": "g1", "s2": "g2", "s3": "g3"} {
		if err := a.SetAffinity(site, group); err != nil {
			t.Fatalf("SetAffinity(%s) failed: %v", site, err)
		}
	}

	for i := 0; i < 3; i++ {
		lease := grab(t, a, "s1", "fast-task", "eu")
		if err := a.Release(lease, impl.OutcomeSuccess); err != nil {
			t.Fatalf("Release(fast) failed: %v", err)
		}
		lease = grab(t, a, "s2", "slow-task", "eu")
		if err := a.Release(lease, impl.OutcomeSuccess); err != nil {
			t.Fatalf("Release(slow) failed: %v", err)
		}
	}

	flakyLease := grab(t, a, "s3", "flaky-task", "eu")
	if err := a.Release(flakyLease, impl.OutcomeHardFailure); err != nil {
		t.Fatalf("Release(flaky failure) failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		a.SetNow(allocNow.Add(time.Duration(i+1) * time.Second))
		lease := grab(t, a, "s3", "flaky-task", "eu")
		if err := a.Release(lease, impl.OutcomeSuccess); err != nil {
			t.Fatalf("Release(flaky success) failed: %v", err)
		}
	}

	fast, ok := a.Health("fast")
	if !ok {
		t.Fatal("Health(fast) missing")
	}
	slow, ok := a.Health("slow")
	if !ok {
		t.Fatal("Health(slow) missing")
	}
	flaky, ok := a.Health("flaky")
	if !ok {
		t.Fatal("Health(flaky) missing")
	}
	if !(fast > slow) {
		t.Fatalf("health fast=%v slow=%v, want the low latency proxy to score higher", fast, slow)
	}
	if !(slow > flaky) {
		t.Fatalf("health slow=%v flaky=%v, want the reliable proxy to score higher", slow, flaky)
	}
}

func TestSetAffinityRebindsSite(t *testing.T) {
	a := allocFixture(t)
	addProxy(t, a, "p1", "eu", "g1", 20)
	addProxy(t, a, "p2", "eu", "g2", 20)

	if err := a.SetAffinity("shop", "g1"); err != nil {
		t.Fatalf("SetAffinity(g1) failed: %v", err)
	}
	first := grab(t, a, "shop", "task-1", "eu")
	if first.ProxyID != "p1" {
		t.Fatalf("first lease proxy = %s, want p1", first.ProxyID)
	}
	if err := a.Release(first, impl.OutcomeSuccess); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	if err := a.SetAffinity("shop", "g2"); err != nil {
		t.Fatalf("SetAffinity(g2) failed: %v", err)
	}
	second := grab(t, a, "shop", "task-2", "eu")
	if second.ProxyID != "p2" {
		t.Fatalf("lease after rebinding proxy = %s, want p2", second.ProxyID)
	}
}

func TestSnapshotRestoreKeepsCooldown(t *testing.T) {
	a := singleLeaseFixture(t)
	addProxy(t, a, "p1", "eu", "", 20)

	lease := grab(t, a, "shop", "task-1", "eu")
	if err := a.Release(lease, impl.OutcomeHardFailure); err != nil {
		t.Fatalf("Release(hard failure) failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := singleLeaseFixture(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); !errors.Is(err, impl.ErrNoProxy) {
		t.Fatalf("Acquire right after Restore error = %v, want ErrNoProxy while the cooldown remains", err)
	}
	restored.SetNow(allocNow.Add(time.Second))
	if _, err := restored.Acquire(impl.Requirement{Site: "shop", Task: "task-2", Region: "eu"}); err != nil {
		t.Fatalf("Acquire after the restored cooldown failed: %v", err)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore of a damaged payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentAcquireRespectsCap(t *testing.T) {
	a := impl.NewProxyPoolAllocator(impl.AllocConfig{
		MaxLeasesPerProxy: 3,
		StickyTTL:         time.Minute,
		CooldownBase:      time.Second,
		CooldownCap:       8 * time.Second,
		WindowSize:        8,
	})
	a.SetNow(allocNow)
	addProxy(t, a, "p1", "eu", "", 20)

	const workers = 8
	var winners int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			req := impl.Requirement{Site: "shop", Task: "task-" + string(rune('a'+worker)), Region: "eu"}
			if _, err := a.Acquire(req); err == nil {
				atomic.AddInt32(&winners, 1)
			}
		}(i)
	}
	wg.Wait()

	if winners != 3 {
		t.Fatalf("concurrent acquire winners = %d, want exactly 3", winners)
	}
}
