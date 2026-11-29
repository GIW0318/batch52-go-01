package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys2-03"
)

var brokerNow = time.Date(2026, 11, 25, 14, 0, 0, 0, time.UTC)

func newBroker() *impl.FanotifyVerdictBroker {
	b := impl.NewFanotifyVerdictBroker(impl.BrokerConfig{
		DefaultVerdict:     impl.VerdictDeny,
		ResponseWindow:     10 * time.Second,
		DeferExtension:     5 * time.Second,
		MaxQueuePerHandler: 1,
		MaxCacheTTL:        time.Hour,
	})
	b.SetNow(brokerNow)
	return b
}

func newHandler(id string, prefix string) impl.HandlerSpec {
	return impl.HandlerSpec{ID: id, Prefixes: []string{prefix}, MaxInFlight: 1}
}

func readEvent(path string, inode uint64) impl.Event {
	return impl.Event{Mount: "/mnt", Path: path, Inode: inode, Op: impl.OpOpenRead}
}

func TestRegisterHandlerRejectsDuplicateID(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("first RegisterHandler failed: %v", err)
	}
	if err := b.RegisterHandler(newHandler("scan", "/var")); !errors.Is(err, impl.ErrDuplicateHandler) {
		t.Fatalf("duplicate handler error = %v, want ErrDuplicateHandler", err)
	}
	if got := b.InFlight("scan"); got != 0 {
		t.Fatalf("InFlight after duplicate = %d, want 0", got)
	}
}

func TestRegisterHandlerRejectsIncompleteSpec(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(impl.HandlerSpec{ID: "", Prefixes: []string{"/srv"}, MaxInFlight: 1}); !errors.Is(err, impl.ErrInvalidHandler) {
		t.Fatalf("empty id error = %v, want ErrInvalidHandler", err)
	}
	if err := b.RegisterHandler(impl.HandlerSpec{ID: "scan", Prefixes: nil, MaxInFlight: 1}); !errors.Is(err, impl.ErrInvalidHandler) {
		t.Fatalf("missing prefix error = %v, want ErrInvalidHandler", err)
	}
	if err := b.RegisterHandler(impl.HandlerSpec{ID: "scan", Prefixes: []string{"/srv"}, MaxInFlight: 0}); !errors.Is(err, impl.ErrInvalidHandler) {
		t.Fatalf("zero in-flight error = %v, want ErrInvalidHandler", err)
	}
}

func TestSubmitRoutesByLongestPrefix(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("root", "/srv")); err != nil {
		t.Fatalf("RegisterHandler root failed: %v", err)
	}
	if err := b.RegisterHandler(newHandler("data", "/srv/data")); err != nil {
		t.Fatalf("RegisterHandler data failed: %v", err)
	}

	deep, err := b.Submit(readEvent("/srv/data/blob", 101))
	if err != nil {
		t.Fatalf("Submit deep failed: %v", err)
	}
	if deep.HandlerID != "data" || deep.Resolved {
		t.Fatalf("deep submit = %+v, want handler data pending", deep)
	}
	if deep.EventID == "" {
		t.Fatal("deep submit returned empty event id")
	}
	if deep.Remaining != 10*time.Second {
		t.Fatalf("deep remaining = %v, want 10s", deep.Remaining)
	}

	shallow, err := b.Submit(readEvent("/srv/etc", 102))
	if err != nil {
		t.Fatalf("Submit shallow failed: %v", err)
	}
	if shallow.HandlerID != "root" {
		t.Fatalf("shallow handler = %q, want root", shallow.HandlerID)
	}
	if shallow.EventID == deep.EventID {
		t.Fatalf("event ids collide: %q", shallow.EventID)
	}
}

func TestSubmitResolvesWithoutHandler(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("root", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}

	res, err := b.Submit(readEvent("/opt/tool", 201))
	if err != nil {
		t.Fatalf("Submit without handler failed: %v", err)
	}
	if !res.Resolved || res.Verdict != impl.VerdictDeny || res.HandlerID != "" {
		t.Fatalf("submit result = %+v, want default deny resolution", res)
	}
	if res.EventID == "" {
		t.Fatal("resolved event has empty id")
	}
	got, ok := b.Result(res.EventID)
	if !ok || got != impl.VerdictDeny {
		t.Fatalf("Result = %q ok=%v, want deny", got, ok)
	}
}

func TestSubmitPromotesQueuedEvent(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}

	first, err := b.Submit(readEvent("/srv/a", 301))
	if err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	if first.Queued {
		t.Fatalf("first submit queued: %+v", first)
	}
	second, err := b.Submit(readEvent("/srv/b", 302))
	if err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}
	if !second.Queued {
		t.Fatalf("second submit = %+v, want queued", second)
	}
	if got := b.Stats().Queued; got != 1 {
		t.Fatalf("Stats.Queued = %d, want 1", got)
	}

	if err := b.Verdict(first.EventID, "scan", impl.VerdictAllow); err != nil {
		t.Fatalf("Verdict first failed: %v", err)
	}
	if got := b.Stats().Queued; got != 0 {
		t.Fatalf("Stats.Queued after verdict = %d, want 0", got)
	}
	if got := b.InFlight("scan"); got != 1 {
		t.Fatalf("InFlight after promotion = %d, want 1", got)
	}

	if err := b.Verdict(second.EventID, "scan", impl.VerdictDeny); err != nil {
		t.Fatalf("Verdict promoted event failed: %v", err)
	}
	if got := b.InFlight("scan"); got != 0 {
		t.Fatalf("InFlight after second verdict = %d, want 0", got)
	}
}

func TestSubmitRejectsWhenQueueFull(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	if _, err := b.Submit(readEvent("/srv/a", 401)); err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	if _, err := b.Submit(readEvent("/srv/b", 402)); err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}
	if _, err := b.Submit(readEvent("/srv/c", 403)); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("third Submit error = %v, want ErrQueueFull", err)
	}
	if got := b.Stats().Submitted; got != 2 {
		t.Fatalf("Stats.Submitted = %d, want 2", got)
	}
}

func TestSubmitRejectsMalformedEvent(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}

	if _, err := b.Submit(impl.Event{Mount: "/mnt", Path: "", Inode: 1, Op: impl.OpOpenRead}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("empty path error = %v, want ErrInvalidEvent", err)
	}
	if _, err := b.Submit(impl.Event{Mount: "/mnt", Path: "/srv/a", Inode: 1, Op: "chmod"}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("unknown op error = %v, want ErrInvalidEvent", err)
	}
	if _, err := b.Submit(impl.Event{Mount: "", Path: "/srv/a", Inode: 1, Op: impl.OpOpenRead}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("empty mount error = %v, want ErrInvalidEvent", err)
	}
}

func TestVerdictRequiresOwningHandler(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler scan failed: %v", err)
	}
	if err := b.RegisterHandler(newHandler("other", "/var")); err != nil {
		t.Fatalf("RegisterHandler other failed: %v", err)
	}
	res, err := b.Submit(readEvent("/srv/a", 501))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if err := b.Verdict(res.EventID, "other", impl.VerdictAllow); !errors.Is(err, impl.ErrHandlerMismatch) {
		t.Fatalf("foreign handler error = %v, want ErrHandlerMismatch", err)
	}
	if err := b.Verdict("evt-missing", "scan", impl.VerdictAllow); !errors.Is(err, impl.ErrEventNotFound) {
		t.Fatalf("missing event error = %v, want ErrEventNotFound", err)
	}
	if _, ok := b.Result(res.EventID); ok {
		t.Fatalf("rejected verdicts resolved the event")
	}
}

func TestVerdictRejectsSecondVerdict(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	res, err := b.Submit(readEvent("/srv/a", 601))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if err := b.Verdict(res.EventID, "scan", "maybe"); !errors.Is(err, impl.ErrInvalidVerdict) {
		t.Fatalf("invalid verdict error = %v, want ErrInvalidVerdict", err)
	}
	if err := b.Verdict(res.EventID, "scan", impl.VerdictAllow); err != nil {
		t.Fatalf("first valid Verdict failed: %v", err)
	}
	if err := b.Verdict(res.EventID, "scan", impl.VerdictDeny); !errors.Is(err, impl.ErrAlreadyResolved) {
		t.Fatalf("second Verdict error = %v, want ErrAlreadyResolved", err)
	}
	got, ok := b.Result(res.EventID)
	if !ok || got != impl.VerdictAllow {
		t.Fatalf("Result = %q ok=%v, want allow", got, ok)
	}
}

func TestExpireAppliesDefaultActionOnce(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	first, err := b.Submit(readEvent("/srv/a", 701))
	if err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	second, err := b.Submit(readEvent("/srv/b", 702))
	if err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}

	b.SetNow(brokerNow.Add(11 * time.Second))
	if got := b.Expire(); got != 2 {
		t.Fatalf("Expire = %d, want 2", got)
	}
	if got := b.Expire(); got != 0 {
		t.Fatalf("second Expire = %d, want 0", got)
	}
	for _, id := range []string{first.EventID, second.EventID} {
		got, ok := b.Result(id)
		if !ok || got != impl.VerdictDeny {
			t.Fatalf("Result(%s) = %q ok=%v, want deny", id, got, ok)
		}
		if err := b.Verdict(id, "scan", impl.VerdictAllow); !errors.Is(err, impl.ErrAlreadyResolved) {
			t.Fatalf("late Verdict(%s) error = %v, want ErrAlreadyResolved", id, err)
		}
	}
	if got := b.Stats().Expired; got != 2 {
		t.Fatalf("Stats.Expired = %d, want 2", got)
	}
}

func TestVerdictDeferExtendsDeadlineOnce(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	res, err := b.Submit(readEvent("/srv/a", 801))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	b.SetNow(brokerNow.Add(8 * time.Second))
	if err := b.Verdict(res.EventID, "scan", impl.VerdictDefer); err != nil {
		t.Fatalf("first defer failed: %v", err)
	}
	if pending, ok := b.Pending(res.EventID); !ok || pending.Defers != 1 {
		t.Fatalf("pending after defer = %+v ok=%v, want 1 defer", pending, ok)
	}
	if err := b.Verdict(res.EventID, "scan", impl.VerdictDefer); !errors.Is(err, impl.ErrDeferExhausted) {
		t.Fatalf("second defer error = %v, want ErrDeferExhausted", err)
	}

	b.SetNow(brokerNow.Add(14 * time.Second))
	if got := b.Expire(); got != 0 {
		t.Fatalf("Expire inside extension = %d, want 0", got)
	}
	if err := b.Verdict(res.EventID, "scan", impl.VerdictAllow); err != nil {
		t.Fatalf("Verdict inside extension failed: %v", err)
	}
	if got, ok := b.Result(res.EventID); !ok || got != impl.VerdictAllow {
		t.Fatalf("Result = %q ok=%v, want allow", got, ok)
	}
}

func TestCacheIsolatesHandlers(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler scan failed: %v", err)
	}
	if err := b.RegisterHandler(newHandler("index", "/srv")); err != nil {
		t.Fatalf("RegisterHandler index failed: %v", err)
	}

	scanKey := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 901, Op: impl.OpOpenRead}
	indexKey := impl.CacheKey{HandlerID: "index", Mount: "/mnt", Inode: 901, Op: impl.OpOpenRead}
	if err := b.Cache(scanKey, impl.VerdictAllow, 30*time.Second); err != nil {
		t.Fatalf("Cache scan failed: %v", err)
	}
	if got, ok := b.Lookup(indexKey); ok {
		t.Fatalf("lookup of other handler returned %q, want miss", got)
	}
	if err := b.Cache(indexKey, impl.VerdictDeny, 30*time.Second); err != nil {
		t.Fatalf("Cache index failed: %v", err)
	}
	if got, ok := b.Lookup(scanKey); !ok || got != impl.VerdictAllow {
		t.Fatalf("scan lookup = %q ok=%v, want allow", got, ok)
	}
	if got, ok := b.Lookup(indexKey); !ok || got != impl.VerdictDeny {
		t.Fatalf("index lookup = %q ok=%v, want deny", got, ok)
	}
}

func TestCacheExpiresByTTL(t *testing.T) {
	b := newBroker()
	key := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 902, Op: impl.OpOpenWrite}
	if err := b.Cache(key, impl.VerdictAllow, 30*time.Second); err != nil {
		t.Fatalf("Cache failed: %v", err)
	}
	if _, ok := b.Lookup(key); !ok {
		t.Fatal("fresh cache entry missing")
	}
	b.SetNow(brokerNow.Add(31 * time.Second))
	if got, ok := b.Lookup(key); ok {
		t.Fatalf("expired lookup returned %q ok=true", got)
	}
	if err := b.Cache(key, impl.VerdictAllow, 2*time.Hour); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("oversized ttl error = %v, want ErrInvalidTTL", err)
	}
	if err := b.Cache(key, impl.VerdictDefer, 10*time.Second); !errors.Is(err, impl.ErrInvalidVerdict) {
		t.Fatalf("defer cache error = %v, want ErrInvalidVerdict", err)
	}
	if err := b.Cache(impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 0, Op: impl.OpOpenWrite}, impl.VerdictAllow, 10*time.Second); !errors.Is(err, impl.ErrInvalidCacheKey) {
		t.Fatalf("zero inode error = %v, want ErrInvalidCacheKey", err)
	}
}

func TestInvalidateInodeDropsEveryOperation(t *testing.T) {
	b := newBroker()
	readKey := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 903, Op: impl.OpOpenRead}
	writeKey := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 903, Op: impl.OpOpenWrite}
	otherKey := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 904, Op: impl.OpOpenRead}
	for _, key := range []impl.CacheKey{readKey, writeKey, otherKey} {
		if err := b.Cache(key, impl.VerdictAllow, 30*time.Second); err != nil {
			t.Fatalf("Cache %+v failed: %v", key, err)
		}
	}

	if got := b.InvalidateInode("/mnt", 903); got != 2 {
		t.Fatalf("InvalidateInode = %d, want 2", got)
	}
	if _, ok := b.Lookup(readKey); ok {
		t.Fatal("read entry survived invalidation")
	}
	if _, ok := b.Lookup(writeKey); ok {
		t.Fatal("write entry survived invalidation")
	}
	if got, ok := b.Lookup(otherKey); !ok || got != impl.VerdictAllow {
		t.Fatalf("unrelated entry = %q ok=%v, want allow", got, ok)
	}
}

func TestSnapshotRestorePreservesPendingAndCache(t *testing.T) {
	b := newBroker()
	if err := b.RegisterHandler(newHandler("scan", "/srv")); err != nil {
		t.Fatalf("RegisterHandler failed: %v", err)
	}
	res, err := b.Submit(readEvent("/srv/a", 1001))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	key := impl.CacheKey{HandlerID: "scan", Mount: "/mnt", Inode: 1002, Op: impl.OpOpenRead}
	if err := b.Cache(key, impl.VerdictAllow, 30*time.Second); err != nil {
		t.Fatalf("Cache failed: %v", err)
	}

	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newBroker()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	pending, ok := restored.Pending(res.EventID)
	if !ok || pending.HandlerID != "scan" || pending.Event.Inode != 1001 {
		t.Fatalf("restored pending = %+v ok=%v", pending, ok)
	}
	if got, ok := restored.Lookup(key); !ok || got != impl.VerdictAllow {
		t.Fatalf("restored cache = %q ok=%v, want allow", got, ok)
	}
	if err := restored.Verdict(res.EventID, "scan", impl.VerdictAllow); err != nil {
		t.Fatalf("Verdict after Restore failed: %v", err)
	}
	if got := restored.InFlight("scan"); got != 0 {
		t.Fatalf("InFlight after verdict = %d, want 0", got)
	}

	broken := newBroker()
	if err := broken.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage Restore error = %v, want ErrBadSnapshot", err)
	}
}
