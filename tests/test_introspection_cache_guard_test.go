package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth2-05"
)

var guardNow = time.Date(2026, 11, 28, 9, 45, 0, 0, time.UTC)

func guardConfig() impl.GuardConfig {
	return impl.GuardConfig{
		MaxEntries:             8,
		DefaultTTL:             time.Minute,
		NegativeTTL:            15 * time.Second,
		MaxConsecutiveFailures: 3,
	}
}

type upstreamCounter struct {
	mu       sync.Mutex
	calls    int
	delay    time.Duration
	verdicts map[string]impl.Verdict
}

func (u *upstreamCounter) fn(token, audience string) (impl.Verdict, error) {
	u.mu.Lock()
	u.calls++
	delay := u.delay
	u.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	verdict, ok := u.verdicts[token]
	if !ok {
		return impl.Verdict{}, errors.New("unknown token")
	}
	return verdict, nil
}

func (u *upstreamCounter) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

func newGuard(t *testing.T) *impl.IntrospectionCacheGuard {
	t.Helper()
	guard := impl.NewIntrospectionCacheGuard(guardConfig())
	guard.SetNow(guardNow)
	return guard
}

func activeVerdict(issuer, clientID, subject string, expires time.Time) impl.Verdict {
	return impl.Verdict{
		Active:    true,
		Issuer:    issuer,
		ClientID:  clientID,
		Subject:   subject,
		ExpiresAt: expires,
	}
}

func TestIntrospectRequiresUpstreamAndIdentifiers(t *testing.T) {
	guard := newGuard(t)

	if _, err := guard.Introspect("access.token-a", "aud-a"); !errors.Is(err, impl.ErrNoUpstream) {
		t.Fatalf("missing upstream error = %v, want ErrNoUpstream", err)
	}
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)
	if _, err := guard.Introspect("  ", "aud-a"); !errors.Is(err, impl.ErrInvalidToken) {
		t.Fatalf("blank token error = %v, want ErrInvalidToken", err)
	}
	if _, err := guard.Introspect("access.token-a", " "); !errors.Is(err, impl.ErrInvalidAudience) {
		t.Fatalf("blank audience error = %v, want ErrInvalidAudience", err)
	}
}

func TestIntrospectCachesUpstreamVerdict(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)

	first, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect failed: %v", err)
	}
	if !first.Active || first.Subject != "user-a" || first.Issuer != "iss-a" || first.ClientID != "client-a" {
		t.Fatalf("verdict = %+v", first)
	}
	if first.Audience != "aud-a" {
		t.Fatalf("audience = %q, want aud-a", first.Audience)
	}
	if len(first.TokenDigest) != 64 {
		t.Fatalf("digest length = %d, want 64 hex characters", len(first.TokenDigest))
	}
	if first.Source != impl.SourceUpstream || first.Negative {
		t.Fatalf("verdict source = %q negative = %v, want upstream positive", first.Source, first.Negative)
	}
	if !first.CachedUntil.Equal(guardNow.Add(time.Minute)) {
		t.Fatalf("cached until = %v, want %v", first.CachedUntil, guardNow.Add(time.Minute))
	}

	second, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("second Introspect failed: %v", err)
	}
	if second.Source != impl.SourceCache {
		t.Fatalf("second source = %q, want cache", second.Source)
	}
	if upstream.count() != 1 {
		t.Fatalf("upstream calls = %d, want 1", upstream.count())
	}
}

func TestIntrospectHonorsTokenExpiryOverTTL(t *testing.T) {
	guard := newGuard(t)
	expires := guardNow.Add(30 * time.Second)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", expires),
	}}
	guard.SetUpstream(upstream.fn)
	if err := guard.SetTTL("access", 5*time.Minute); err != nil {
		t.Fatalf("SetTTL failed: %v", err)
	}

	first, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect failed: %v", err)
	}
	if !first.CachedUntil.Equal(expires) {
		t.Fatalf("cached until = %v, want token expiry %v", first.CachedUntil, expires)
	}
	guard.SetNow(guardNow.Add(31 * time.Second))
	second, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after expiry failed: %v", err)
	}
	if second.Source != impl.SourceUpstream {
		t.Fatalf("source after token expiry = %q, want upstream", second.Source)
	}
	if upstream.count() != 2 {
		t.Fatalf("upstream calls = %d, want 2", upstream.count())
	}
}

func TestSetTTLValidatesInput(t *testing.T) {
	guard := newGuard(t)

	if err := guard.SetTTL("  ", time.Minute); !errors.Is(err, impl.ErrInvalidTokenType) {
		t.Fatalf("blank token type error = %v, want ErrInvalidTokenType", err)
	}
	if err := guard.SetTTL("access", 0); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidTTL", err)
	}
	if err := guard.SetTTL("access", -time.Second); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("negative ttl error = %v, want ErrInvalidTTL", err)
	}
}

func TestInvalidateByTokenDropsEveryAudienceEntry(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": activeVerdict("iss-a", "client-b", "user-b", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)
	if _, err := guard.Introspect("access.token-a", "aud-a"); err != nil {
		t.Fatalf("Introspect(token-a) failed: %v", err)
	}
	if _, err := guard.Introspect("access.token-b", "aud-a"); err != nil {
		t.Fatalf("Introspect(token-b) failed: %v", err)
	}

	if removed := guard.InvalidateByToken("access.token-a"); removed != 1 {
		t.Fatalf("InvalidateByToken returned %d, want 1", removed)
	}
	if removed := guard.InvalidateByToken("access.token-missing"); removed != 0 {
		t.Fatalf("InvalidateByToken(unknown) returned %d, want 0", removed)
	}
	first, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after invalidate failed: %v", err)
	}
	if first.Source != impl.SourceUpstream {
		t.Fatalf("invalidated token source = %q, want upstream", first.Source)
	}
	second, err := guard.Introspect("access.token-b", "aud-a")
	if err != nil {
		t.Fatalf("Introspect(token-b) failed: %v", err)
	}
	if second.Source != impl.SourceCache {
		t.Fatalf("untouched token source = %q, want cache", second.Source)
	}
	if upstream.count() != 3 {
		t.Fatalf("upstream calls = %d, want 3", upstream.count())
	}
}

func TestBumpEpochInvalidatesIssuerEntries(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": activeVerdict("iss-a", "client-b", "user-b", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)
	for _, token := range []string{"access.token-a", "access.token-b"} {
		if _, err := guard.Introspect(token, "aud-a"); err != nil {
			t.Fatalf("Introspect(%s) failed: %v", token, err)
		}
	}

	epoch, err := guard.BumpEpoch(impl.ScopeIssuer, "iss-a")
	if err != nil {
		t.Fatalf("BumpEpoch failed: %v", err)
	}
	if epoch != 1 {
		t.Fatalf("bumped epoch = %d, want 1", epoch)
	}
	for _, token := range []string{"access.token-a", "access.token-b"} {
		verdict, err := guard.Introspect(token, "aud-a")
		if err != nil {
			t.Fatalf("Introspect(%s) after bump failed: %v", token, err)
		}
		if verdict.Source != impl.SourceUpstream {
			t.Fatalf("%s source after bump = %q, want upstream", token, verdict.Source)
		}
		if verdict.Epoch != 1 {
			t.Fatalf("%s epoch = %d, want 1", token, verdict.Epoch)
		}
	}
	if upstream.count() != 4 {
		t.Fatalf("upstream calls = %d, want 4", upstream.count())
	}
}

func TestBumpEpochInvalidatesClientEntries(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)
	if _, err := guard.Introspect("access.token-a", "aud-a"); err != nil {
		t.Fatalf("Introspect failed: %v", err)
	}

	epoch, err := guard.BumpEpoch(impl.ScopeClient, "client-a")
	if err != nil {
		t.Fatalf("BumpEpoch failed: %v", err)
	}
	if epoch != 1 {
		t.Fatalf("client epoch = %d, want 1", epoch)
	}
	verdict, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after client bump failed: %v", err)
	}
	if verdict.Source != impl.SourceUpstream {
		t.Fatalf("source after client bump = %q, want upstream", verdict.Source)
	}
	if upstream.count() != 2 {
		t.Fatalf("upstream calls = %d, want 2", upstream.count())
	}
}

func TestBumpEpochRejectsInvalidScope(t *testing.T) {
	guard := newGuard(t)

	if _, err := guard.BumpEpoch("tenant", "iss-a"); !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("unknown scope error = %v, want ErrInvalidScope", err)
	}
	if _, err := guard.BumpEpoch(impl.ScopeIssuer, "  "); !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("blank scope id error = %v, want ErrInvalidScope", err)
	}
}

func TestStatsReportsHitsMissesAndCalls(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": activeVerdict("iss-b", "client-b", "user-b", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)
	for _, token := range []string{"access.token-a", "access.token-b"} {
		for i := 0; i < 2; i++ {
			if _, err := guard.Introspect(token, "aud-a"); err != nil {
				t.Fatalf("Introspect(%s) failed: %v", token, err)
			}
		}
	}

	stats := guard.Stats()
	if stats.Hits != 2 || stats.Misses != 2 || stats.UpstreamCalls != 2 {
		t.Fatalf("stats = %+v, want 2 hits, 2 misses, 2 upstream calls", stats)
	}
	if stats.Entries != 2 || stats.NegativeEntries != 0 {
		t.Fatalf("stats entries = %+v, want 2 positive entries", stats)
	}
}

func TestNegativeVerdictUsesNegativeTTL(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": {Active: false, Issuer: "iss-a", ClientID: "client-a", ExpiresAt: guardNow.Add(time.Hour)},
	}}
	guard.SetUpstream(upstream.fn)

	first, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect failed: %v", err)
	}
	if first.Active || !first.Negative {
		t.Fatalf("verdict = %+v, want a negative verdict", first)
	}
	if !first.CachedUntil.Equal(guardNow.Add(15 * time.Second)) {
		t.Fatalf("negative cached until = %v, want %v", first.CachedUntil, guardNow.Add(15*time.Second))
	}
	if _, err := guard.Introspect("access.token-a", "aud-a"); err != nil {
		t.Fatalf("second Introspect failed: %v", err)
	}
	stats := guard.Stats()
	if stats.NegativeEntries != 1 {
		t.Fatalf("negative entries = %d, want 1", stats.NegativeEntries)
	}
	guard.SetNow(guardNow.Add(16 * time.Second))
	third, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after negative ttl failed: %v", err)
	}
	if third.Source != impl.SourceUpstream {
		t.Fatalf("source after negative ttl = %q, want upstream", third.Source)
	}
	if upstream.count() != 2 {
		t.Fatalf("upstream calls = %d, want 2", upstream.count())
	}
}

func TestCapacityEvictsOldestEpochEntry(t *testing.T) {
	cfg := guardConfig()
	cfg.MaxEntries = 2
	guard := impl.NewIntrospectionCacheGuard(cfg)
	guard.SetNow(guardNow)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": activeVerdict("iss-b", "client-b", "user-b", guardNow.Add(time.Hour)),
		"access.token-c": activeVerdict("iss-a", "client-c", "user-c", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)

	if _, err := guard.BumpEpoch(impl.ScopeIssuer, "iss-a"); err != nil {
		t.Fatalf("BumpEpoch failed: %v", err)
	}
	for _, token := range []string{"access.token-a", "access.token-b", "access.token-c"} {
		if _, err := guard.Introspect(token, "aud-a"); err != nil {
			t.Fatalf("Introspect(%s) failed: %v", token, err)
		}
	}

	stats := guard.Stats()
	if stats.Entries != 2 || stats.Evictions != 1 || stats.UpstreamCalls != 3 {
		t.Fatalf("stats = %+v, want 2 entries, 1 eviction, 3 calls", stats)
	}
	hit, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect(token-a) failed: %v", err)
	}
	if hit.Source != impl.SourceCache {
		t.Fatalf("epoch fresh token source = %q, want cache", hit.Source)
	}
	miss, err := guard.Introspect("access.token-b", "aud-a")
	if err != nil {
		t.Fatalf("Introspect(token-b) failed: %v", err)
	}
	if miss.Source != impl.SourceUpstream {
		t.Fatalf("evicted token source = %q, want upstream", miss.Source)
	}
	if upstream.count() != 4 {
		t.Fatalf("upstream calls = %d, want 4", upstream.count())
	}
}

func TestConcurrentMissCallsUpstreamOnce(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{
		delay: 30 * time.Millisecond,
		verdicts: map[string]impl.Verdict{
			"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		},
	}
	guard.SetUpstream(upstream.fn)

	const workers = 8
	verdicts := make([]impl.Verdict, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			verdicts[slot], errs[slot] = guard.Introspect("access.token-a", "aud-a")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Introspect %d failed: %v", i, err)
		}
		if !verdicts[i].Active || verdicts[i].Subject != "user-a" {
			t.Fatalf("verdict %d = %+v", i, verdicts[i])
		}
	}
	if upstream.count() != 1 {
		t.Fatalf("upstream calls = %d, want exactly 1", upstream.count())
	}
	if stats := guard.Stats(); stats.UpstreamCalls != 1 || stats.Misses != 1 {
		t.Fatalf("stats = %+v, want a single miss and a single upstream call", stats)
	}
}

func TestSweepDropsExpiredEntries(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": {Active: false, Issuer: "iss-b", ClientID: "client-b", ExpiresAt: guardNow.Add(time.Hour)},
	}}
	guard.SetUpstream(upstream.fn)
	for _, token := range []string{"access.token-a", "access.token-b"} {
		if _, err := guard.Introspect(token, "aud-a"); err != nil {
			t.Fatalf("Introspect(%s) failed: %v", token, err)
		}
	}

	later := guardNow.Add(2 * time.Minute)
	guard.SetNow(later)
	if removed := guard.Sweep(later); removed != 2 {
		t.Fatalf("Sweep removed %d entries, want 2", removed)
	}
	stats := guard.Stats()
	if stats.Entries != 0 || stats.NegativeEntries != 0 {
		t.Fatalf("stats after sweep = %+v, want an empty cache", stats)
	}
	verdict, err := guard.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after sweep failed: %v", err)
	}
	if verdict.Source != impl.SourceUpstream {
		t.Fatalf("source after sweep = %q, want upstream", verdict.Source)
	}
}

func TestSnapshotRestoreKeepsEpochAndNegative(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
		"access.token-b": {Active: false, Issuer: "iss-b", ClientID: "client-b", ExpiresAt: guardNow.Add(time.Hour)},
	}}
	guard.SetUpstream(upstream.fn)
	for _, token := range []string{"access.token-a", "access.token-b"} {
		if _, err := guard.Introspect(token, "aud-a"); err != nil {
			t.Fatalf("Introspect(%s) failed: %v", token, err)
		}
	}
	if _, err := guard.BumpEpoch(impl.ScopeIssuer, "iss-a"); err != nil {
		t.Fatalf("BumpEpoch failed: %v", err)
	}

	data, err := guard.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restoredUpstream := &upstreamCounter{verdicts: upstream.verdicts}
	restored := impl.NewIntrospectionCacheGuard(guardConfig())
	restored.SetNow(guardNow)
	restored.SetUpstream(restoredUpstream.fn)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.NegativeEntries != 1 {
		t.Fatalf("restored negative entries = %d, want 1", stats.NegativeEntries)
	}
	fresh, err := restored.Introspect("access.token-a", "aud-a")
	if err != nil {
		t.Fatalf("Introspect after Restore failed: %v", err)
	}
	if fresh.Source != impl.SourceUpstream || fresh.Epoch != 1 {
		t.Fatalf("restored verdict = %+v, want upstream at epoch 1", fresh)
	}
	cached, err := restored.Introspect("access.token-b", "aud-a")
	if err != nil {
		t.Fatalf("Introspect(token-b) failed: %v", err)
	}
	if cached.Source != impl.SourceCache {
		t.Fatalf("restored negative source = %q, want cache", cached.Source)
	}
	if restoredUpstream.count() != 1 {
		t.Fatalf("upstream calls after Restore = %d, want 1", restoredUpstream.count())
	}
	if err := restored.Restore([]byte("[[[[")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken payload error = %v, want ErrBadSnapshot", err)
	}
	cached, err = restored.Introspect("access.token-b", "aud-a")
	if err != nil || cached.Source != impl.SourceCache {
		t.Fatalf("cache damaged by rejected Restore: %+v %v", cached, err)
	}
}

func TestLookupDoesNotTouchUpstream(t *testing.T) {
	guard := newGuard(t)
	upstream := &upstreamCounter{verdicts: map[string]impl.Verdict{
		"access.token-a": activeVerdict("iss-a", "client-a", "user-a", guardNow.Add(time.Hour)),
	}}
	guard.SetUpstream(upstream.fn)

	if _, ok := guard.Lookup("access.token-a", "aud-a"); ok {
		t.Fatal("Lookup reported a hit before the first introspection")
	}
	if upstream.count() != 0 {
		t.Fatalf("Lookup triggered %d upstream calls, want 0", upstream.count())
	}
	if _, err := guard.Introspect("access.token-a", "aud-a"); err != nil {
		t.Fatalf("Introspect failed: %v", err)
	}
	verdict, ok := guard.Lookup("access.token-a", "aud-a")
	if !ok || !verdict.Active {
		t.Fatalf("Lookup = %+v ok=%v, want the cached positive verdict", verdict, ok)
	}
	if removed := guard.InvalidateByToken("access.token-a"); removed != 1 {
		t.Fatalf("InvalidateByToken returned %d, want 1", removed)
	}
	if _, ok := guard.Lookup("access.token-a", "aud-a"); ok {
		t.Fatal("Lookup still reports the invalidated entry")
	}
	if upstream.count() != 1 {
		t.Fatalf("upstream calls = %d, want 1", upstream.count())
	}
}
