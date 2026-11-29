package task

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl-01"
)

var rotatorNow = time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)

func rotatorCfg() impl.RotatorConfig {
	return impl.RotatorConfig{
		MaxJarsPerSite:  2,
		MaxKeysPerJar:   2,
		LeaseTTL:        30 * time.Second,
		FailureLimit:    2,
		IsolationPeriod: time.Minute,
	}
}

func rotatorFixture(t *testing.T) *impl.SessionJarRotator {
	t.Helper()
	r := impl.NewSessionJarRotator(rotatorCfg())
	r.SetNow(rotatorNow)
	return r
}

func seedJar(t *testing.T, r *impl.SessionJarRotator, site, id, host string, secure bool, ttl time.Duration) {
	t.Helper()
	_, err := r.Upsert(site, impl.JarSpec{
		ID:    id,
		Scope: impl.Scope{Host: host, Port: 443, Secure: secure},
		TTL:   ttl,
	})
	if err != nil {
		t.Fatalf("Upsert(%s/%s) failed: %v", site, id, err)
	}
}

func takeJar(t *testing.T, r *impl.SessionJarRotator, site, host string) impl.Lease {
	t.Helper()
	lease, err := r.Lease(site, impl.Scope{Host: host, Port: 443, Secure: true})
	if err != nil {
		t.Fatalf("Lease(%s/%s) failed: %v", site, host, err)
	}
	return lease
}

func TestUpsertRejectsBlankIdentifiers(t *testing.T) {
	r := rotatorFixture(t)

	_, err := r.Upsert("  ", impl.JarSpec{
		ID:    "jar-1",
		Scope: impl.Scope{Host: "example.com", Port: 443, Secure: true},
		TTL:   time.Minute,
	})
	if !errors.Is(err, impl.ErrSiteRequired) {
		t.Fatalf("blank site error = %v, want ErrSiteRequired", err)
	}

	_, err = r.Upsert("site-a", impl.JarSpec{
		ID:    "",
		Scope: impl.Scope{Host: "example.com", Port: 443, Secure: true},
		TTL:   time.Minute,
	})
	if !errors.Is(err, impl.ErrJarRequired) {
		t.Fatalf("blank jar id error = %v, want ErrJarRequired", err)
	}

	_, err = r.Upsert("site-a", impl.JarSpec{
		ID:    "jar-1",
		Scope: impl.Scope{Host: "", Port: 443, Secure: true},
		TTL:   time.Minute,
	})
	if !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("blank host error = %v, want ErrInvalidScope", err)
	}
}

func TestUpsertReportsJarView(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, 2*time.Minute)

	view, ok := r.Jar("site-a", "jar-1")
	if !ok {
		t.Fatal("Jar(site-a/jar-1) not found after a successful Upsert")
	}
	if view.ID != "jar-1" || view.Site != "site-a" {
		t.Fatalf("view identity = %+v, want jar-1 on site-a", view)
	}
	if view.Scope.Host != "example.com" || view.Scope.Port != 443 || !view.Scope.Secure {
		t.Fatalf("view scope = %+v, want example.com:443 secure", view.Scope)
	}
	if view.Leased || view.Isolated || view.KeyCount != 0 || view.Failures != 0 {
		t.Fatalf("fresh jar state = %+v, want idle empty jar", view)
	}
	if view.Remaining != 2*time.Minute {
		t.Fatalf("Remaining = %v, want 2m", view.Remaining)
	}
}

func TestUpsertEvictsLeastRecentlyUsedJarAtCapacity(t *testing.T) {
	r := rotatorFixture(t)

	r.SetNow(rotatorNow)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, 10*time.Minute)
	r.SetNow(rotatorNow.Add(time.Second))
	seedJar(t, r, "site-a", "jar-2", "example.com", true, 10*time.Minute)

	r.SetNow(rotatorNow.Add(2 * time.Second))
	first := takeJar(t, r, "site-a", "example.com")
	if first.JarID != "jar-1" {
		t.Fatalf("first lease jar = %s, want jar-1", first.JarID)
	}
	if err := r.Release(first, true); err != nil {
		t.Fatalf("Release(jar-1) failed: %v", err)
	}

	r.SetNow(rotatorNow.Add(3 * time.Second))
	seedJar(t, r, "site-a", "jar-3", "example.com", true, 10*time.Minute)

	if _, ok := r.Jar("site-a", "jar-2"); ok {
		t.Fatal("jar-2 should have been evicted as the least recently used jar")
	}
	if _, ok := r.Jar("site-a", "jar-3"); !ok {
		t.Fatal("jar-3 should be present after Upsert")
	}
	stats, err := r.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats(site-a) failed: %v", err)
	}
	if stats.Jars != 2 {
		t.Fatalf("Stats.Jars = %d, want 2", stats.Jars)
	}
}

func TestUpsertRejectsWhenAllJarsAreLeased(t *testing.T) {
	r := impl.NewSessionJarRotator(impl.RotatorConfig{
		MaxJarsPerSite:  1,
		MaxKeysPerJar:   2,
		LeaseTTL:        time.Minute,
		FailureLimit:    2,
		IsolationPeriod: time.Minute,
	})
	r.SetNow(rotatorNow)

	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	takeJar(t, r, "site-a", "example.com")

	_, err := r.Upsert("site-a", impl.JarSpec{
		ID:    "jar-2",
		Scope: impl.Scope{Host: "example.com", Port: 443, Secure: true},
		TTL:   time.Hour,
	})
	if !errors.Is(err, impl.ErrSiteFull) {
		t.Fatalf("Upsert over a leased capacity error = %v, want ErrSiteFull", err)
	}
}

func TestLeaseMatchesParentDomainScope(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)

	lease, err := r.Lease("site-a", impl.Scope{Host: "a.example.com", Port: 443, Secure: true})
	if err != nil {
		t.Fatalf("Lease for subdomain failed: %v", err)
	}
	if lease.JarID != "jar-1" {
		t.Fatalf("subdomain lease jar = %s, want jar-1", lease.JarID)
	}
	if err := r.Release(lease, true); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	if _, err := r.Lease("site-a", impl.Scope{Host: "other.org", Port: 443, Secure: true}); !errors.Is(err, impl.ErrNoJar) {
		t.Fatalf("unrelated host error = %v, want ErrNoJar", err)
	}
	if _, err := r.Lease("site-a", impl.Scope{Host: "badexample.com", Port: 443, Secure: true}); !errors.Is(err, impl.ErrNoJar) {
		t.Fatalf("suffix without a dot boundary error = %v, want ErrNoJar", err)
	}
}

func TestLeaseSeparatesSecureScope(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	seedJar(t, r, "site-a", "jar-2", "example.com", false, time.Hour)

	secureLease, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true})
	if err != nil {
		t.Fatalf("secure Lease failed: %v", err)
	}
	if secureLease.JarID != "jar-1" {
		t.Fatalf("secure lease jar = %s, want jar-1", secureLease.JarID)
	}

	plainLease, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: false})
	if err != nil {
		t.Fatalf("plain Lease failed: %v", err)
	}
	if plainLease.JarID != "jar-2" {
		t.Fatalf("plain lease jar = %s, want jar-2", plainLease.JarID)
	}
}

func TestLeaseRotatesLeastRecentlyUsedJar(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	seedJar(t, r, "site-a", "jar-2", "example.com", true, time.Hour)

	r.SetNow(rotatorNow.Add(time.Second))
	first := takeJar(t, r, "site-a", "example.com")
	if first.JarID != "jar-1" {
		t.Fatalf("first lease jar = %s, want jar-1 on an insertion tie", first.JarID)
	}
	r.SetNow(rotatorNow.Add(2 * time.Second))
	second := takeJar(t, r, "site-a", "example.com")
	if second.JarID != "jar-2" {
		t.Fatalf("second lease jar = %s, want jar-2", second.JarID)
	}
	if _, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true}); !errors.Is(err, impl.ErrNoJar) {
		t.Fatalf("third lease error = %v, want ErrNoJar while both jars are out", err)
	}

	r.SetNow(rotatorNow.Add(3 * time.Second))
	if err := r.Release(first, true); err != nil {
		t.Fatalf("Release(jar-1) failed: %v", err)
	}
	r.SetNow(rotatorNow.Add(4 * time.Second))
	if err := r.Release(second, true); err != nil {
		t.Fatalf("Release(jar-2) failed: %v", err)
	}
	r.SetNow(rotatorNow.Add(5 * time.Second))
	third := takeJar(t, r, "site-a", "example.com")
	if third.JarID != "jar-1" {
		t.Fatalf("lease after both releases jar = %s, want jar-1 as the least recently used", third.JarID)
	}
}

func TestRenewKeepsLeaseIdentity(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	lease := takeJar(t, r, "site-a", "example.com")

	r.SetNow(rotatorNow.Add(10 * time.Second))
	renewed, err := r.Renew(lease)
	if err != nil {
		t.Fatalf("Renew failed: %v", err)
	}
	if renewed.JarID != lease.JarID || renewed.Token != lease.Token {
		t.Fatalf("renewed lease = %+v, want the same jar and token as %+v", renewed, lease)
	}
	if renewed.ExpiresIn != 30*time.Second {
		t.Fatalf("renewed ExpiresIn = %v, want 30s", renewed.ExpiresIn)
	}

	forged := lease
	forged.Token = "forged-token"
	if _, err := r.Renew(forged); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("Renew with a forged token error = %v, want ErrLeaseNotFound", err)
	}
}

func TestReleaseTracksJarFailures(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)

	first := takeJar(t, r, "site-a", "example.com")
	if err := r.Release(first, false); err != nil {
		t.Fatalf("Release(failure) failed: %v", err)
	}
	view, ok := r.Jar("site-a", "jar-1")
	if !ok {
		t.Fatal("jar-1 vanished after a failed release")
	}
	if view.Failures != 1 {
		t.Fatalf("jar Failures = %d, want 1", view.Failures)
	}
	stats, err := r.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.ConsecutiveFailures != 1 || stats.Isolated != 0 {
		t.Fatalf("site stats = %+v, want one failure and no isolation", stats)
	}

	second := takeJar(t, r, "site-a", "example.com")
	if err := r.Release(second, true); err != nil {
		t.Fatalf("Release(success) failed: %v", err)
	}
	view, _ = r.Jar("site-a", "jar-1")
	if view.Failures != 0 {
		t.Fatalf("jar Failures after success = %d, want 0", view.Failures)
	}
	stats, _ = r.Stats("site-a")
	if stats.ConsecutiveFailures != 0 {
		t.Fatalf("site ConsecutiveFailures after success = %d, want 0", stats.ConsecutiveFailures)
	}
}

func TestRepeatedJarFailuresEnterCooldown(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)

	first := takeJar(t, r, "site-a", "example.com")
	if err := r.Release(first, false); err != nil {
		t.Fatalf("first failure release failed: %v", err)
	}
	second := takeJar(t, r, "site-a", "example.com")
	if err := r.Release(second, false); err != nil {
		t.Fatalf("second failure release failed: %v", err)
	}

	stats, err := r.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Isolated != 1 {
		t.Fatalf("Stats.Isolated = %d, want 1 after reaching the failure limit", stats.Isolated)
	}
	if _, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true}); !errors.Is(err, impl.ErrNoJar) {
		t.Fatalf("lease during cooldown error = %v, want ErrNoJar", err)
	}

	r.SetNow(rotatorNow.Add(time.Minute))
	recovered := takeJar(t, r, "site-a", "example.com")
	if recovered.JarID != "jar-1" {
		t.Fatalf("lease after cooldown jar = %s, want jar-1", recovered.JarID)
	}
}

func TestSiteObservationAllowsSingleLease(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	seedJar(t, r, "site-a", "jar-2", "example.com", true, time.Hour)

	warm := takeJar(t, r, "site-a", "example.com")
	r.SetNow(rotatorNow.Add(time.Second))
	if err := r.Release(warm, true); err != nil {
		t.Fatalf("warm up release failed: %v", err)
	}
	r.SetNow(rotatorNow.Add(2 * time.Second))
	first := takeJar(t, r, "site-a", "example.com")
	if first.JarID == warm.JarID {
		t.Fatalf("second lease reused jar %s, want the other jar", first.JarID)
	}
	if err := r.Release(first, false); err != nil {
		t.Fatalf("first failure release failed: %v", err)
	}
	r.SetNow(rotatorNow.Add(3 * time.Second))
	second := takeJar(t, r, "site-a", "example.com")
	if second.JarID == first.JarID {
		t.Fatalf("third lease reused jar %s, want the other jar", second.JarID)
	}
	if err := r.Release(second, false); err != nil {
		t.Fatalf("second failure release failed: %v", err)
	}

	stats, err := r.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if !stats.Observation || stats.ConsecutiveFailures != 2 {
		t.Fatalf("site stats = %+v, want observation after two consecutive failures", stats)
	}

	single := takeJar(t, r, "site-a", "example.com")
	if _, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true}); !errors.Is(err, impl.ErrSiteObserved) {
		t.Fatalf("second lease under observation error = %v, want ErrSiteObserved", err)
	}
	if err := r.Release(single, true); err != nil {
		t.Fatalf("successful release failed: %v", err)
	}
	stats, _ = r.Stats("site-a")
	if stats.Observation || stats.ConsecutiveFailures != 0 {
		t.Fatalf("site stats after recovery = %+v, want observation cleared", stats)
	}

	r.SetNow(rotatorNow.Add(4 * time.Second))
	takeJar(t, r, "site-a", "example.com")
	takeJar(t, r, "site-a", "example.com")
}

func TestPutKeyEnforcesJarKeyLimit(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)
	lease := takeJar(t, r, "site-a", "example.com")

	if err := r.PutKey(lease, "a", "1"); err != nil {
		t.Fatalf("PutKey(a) failed: %v", err)
	}
	if err := r.PutKey(lease, "b", "2"); err != nil {
		t.Fatalf("PutKey(b) failed: %v", err)
	}
	if err := r.PutKey(lease, "c", "3"); err != nil {
		t.Fatalf("PutKey(c) failed: %v", err)
	}
	keys, err := r.Keys(lease)
	if err != nil {
		t.Fatalf("Keys failed: %v", err)
	}
	if len(keys) != 2 || keys["a"] != "" || keys["b"] != "2" || keys["c"] != "3" {
		t.Fatalf("keys after overflow = %v, want only b and c", keys)
	}

	if err := r.PutKey(lease, "b", "9"); err != nil {
		t.Fatalf("PutKey(b update) failed: %v", err)
	}
	if err := r.PutKey(lease, "d", "4"); err != nil {
		t.Fatalf("PutKey(d) failed: %v", err)
	}
	keys, err = r.Keys(lease)
	if err != nil {
		t.Fatalf("Keys failed: %v", err)
	}
	if len(keys) != 2 || keys["b"] != "9" || keys["d"] != "4" {
		t.Fatalf("keys after update = %v, want b=9 and d=4", keys)
	}

	if err := r.Release(lease, true); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, err := r.Keys(lease); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("Keys after release error = %v, want ErrLeaseNotFound", err)
	}
}

func TestInvalidateAndPurgeRemoveJars(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Minute)
	seedJar(t, r, "site-a", "jar-2", "example.com", true, time.Minute)

	if err := r.Invalidate("site-a", "jar-1"); err != nil {
		t.Fatalf("Invalidate(jar-1) failed: %v", err)
	}
	if _, ok := r.Jar("site-a", "jar-1"); ok {
		t.Fatal("jar-1 still visible after Invalidate")
	}
	if err := r.Invalidate("site-a", "jar-1"); !errors.Is(err, impl.ErrJarNotFound) {
		t.Fatalf("second Invalidate error = %v, want ErrJarNotFound", err)
	}

	r.SetNow(rotatorNow.Add(2 * time.Minute))
	if removed := r.Purge(); removed != 1 {
		t.Fatalf("Purge removed %d jars, want 1", removed)
	}
	stats, err := r.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Jars != 0 {
		t.Fatalf("Stats.Jars after Purge = %d, want 0", stats.Jars)
	}
}

func TestSnapshotRestorePreservesLeases(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, 5*time.Minute)
	seedJar(t, r, "site-a", "jar-2", "example.com", true, 5*time.Minute)

	lease := takeJar(t, r, "site-a", "example.com")
	if err := r.PutKey(lease, "k", "v"); err != nil {
		t.Fatalf("PutKey failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewSessionJarRotator(rotatorCfg())
	restored.SetNow(rotatorNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats, err := restored.Stats("site-a")
	if err != nil {
		t.Fatalf("Stats after Restore failed: %v", err)
	}
	if stats.Jars != 2 || stats.Leased != 1 {
		t.Fatalf("restored stats = %+v, want 2 jars with 1 leased", stats)
	}
	keys, err := restored.Keys(lease)
	if err != nil {
		t.Fatalf("Keys after Restore failed: %v", err)
	}
	if keys["k"] != "v" {
		t.Fatalf("restored keys = %v, want k=v", keys)
	}
	if err := restored.Release(lease, true); err != nil {
		t.Fatalf("Release after Restore failed: %v", err)
	}
	if _, err := restored.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true}); err != nil {
		t.Fatalf("Lease after Restore failed: %v", err)
	}

	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore of a damaged payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentLeaseHasSingleWinner(t *testing.T) {
	r := rotatorFixture(t)
	seedJar(t, r, "site-a", "jar-1", "example.com", true, time.Hour)

	const workers = 8
	var winners int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Lease("site-a", impl.Scope{Host: "example.com", Port: 443, Secure: true}); err == nil {
				atomic.AddInt32(&winners, 1)
			}
		}()
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent lease winners = %d, want exactly 1", winners)
	}
}
