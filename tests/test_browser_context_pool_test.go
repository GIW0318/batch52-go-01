package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl2-02"
)

var ctxNow = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

func newBrowserPool(t *testing.T) *impl.BrowserContextPool {
	t.Helper()
	return poolWith(t, impl.Config{
		Capacity:    4,
		PerProfile:  2,
		IdleTTL:     10 * time.Minute,
		QueueWait:   0,
		MaxProfiles: 4,
	})
}

func poolWith(t *testing.T, cfg impl.Config) *impl.BrowserContextPool {
	t.Helper()
	p := impl.NewBrowserContextPool(cfg)
	p.SetNow(ctxNow)
	return p
}

func addProfile(t *testing.T, p *impl.BrowserContextPool, id string) {
	t.Helper()
	if err := p.SetProfile(id, impl.Profile{ID: id, Proxy: "http://proxy-" + id, Weight: 1}); err != nil {
		t.Fatalf("SetProfile(%s) failed: %v", id, err)
	}
}

func acquireWrite(t *testing.T, p *impl.BrowserContextPool, profileID string) impl.Ctx {
	t.Helper()
	ctx, err := p.Acquire(impl.Job{ProfileID: profileID, Write: true})
	if err != nil {
		t.Fatalf("Acquire(%s) failed: %v", profileID, err)
	}
	return ctx
}

func TestSetProfileRejectsBlankFields(t *testing.T) {
	p := newBrowserPool(t)

	if err := p.SetProfile("", impl.Profile{ID: "", Proxy: "http://p", Weight: 1}); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("blank profile id error = %v, want ErrInvalidProfile", err)
	}
	if err := p.SetProfile("p1", impl.Profile{ID: "p1", Proxy: "   ", Weight: 1}); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("blank proxy error = %v, want ErrInvalidProfile", err)
	}
	if err := p.SetProfile("p1", impl.Profile{ID: "p1", Proxy: "http://p", Weight: -1}); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("negative weight error = %v, want ErrInvalidProfile", err)
	}
}

func TestSetProfileEnforcesMaxProfiles(t *testing.T) {
	p := newBrowserPool(t)

	addProfile(t, p, "p1")
	addProfile(t, p, "p2")
	addProfile(t, p, "p3")
	addProfile(t, p, "p4")
	if err := p.SetProfile("p5", impl.Profile{ID: "p5", Proxy: "http://p5"}); !errors.Is(err, impl.ErrProfileLimit) {
		t.Fatalf("fifth profile error = %v, want ErrProfileLimit", err)
	}
}

func TestAcquireRejectsUnknownProfile(t *testing.T) {
	p := newBrowserPool(t)

	if _, err := p.Acquire(impl.Job{ProfileID: "ghost", Write: true}); !errors.Is(err, impl.ErrUnknownProfile) {
		t.Fatalf("unknown profile error = %v, want ErrUnknownProfile", err)
	}
}

func TestAcquireReturnsBoundWriterContext(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	ctx := acquireWrite(t, p, "p1")
	if ctx.ID == "" {
		t.Fatal("context id is empty")
	}
	if ctx.ProfileID != "p1" || !ctx.Write {
		t.Fatalf("context binding = %+v, want profile p1 in write mode", ctx)
	}
	if ctx.Generation != 1 {
		t.Fatalf("first generation = %d, want 1", ctx.Generation)
	}
	stats := p.Stats()
	if stats.Live != 1 || stats.Busy != 1 {
		t.Fatalf("stats = %+v, want Live=1 Busy=1", stats)
	}
}

func TestAcquireEnforcesTotalCapacity(t *testing.T) {
	p := poolWith(t, impl.Config{Capacity: 1, PerProfile: 2, IdleTTL: time.Minute, MaxProfiles: 2})
	addProfile(t, p, "p1")
	addProfile(t, p, "p2")

	acquireWrite(t, p, "p1")
	_, err := p.Acquire(impl.Job{ProfileID: "p2", Write: true})
	if !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("second profile error = %v, want ErrCapacity", err)
	}
	if !impl.IsRetryable(err) {
		t.Fatalf("ErrCapacity should be retryable, got %v", err)
	}
	if got := p.Stats().Live; got != 1 {
		t.Fatalf("Stats().Live = %d, want 1", got)
	}
}

func TestSetCapacityRejectsShrinkBelowLive(t *testing.T) {
	p := poolWith(t, impl.Config{Capacity: 2, PerProfile: 2, IdleTTL: time.Minute, MaxProfiles: 2})
	addProfile(t, p, "p1")
	addProfile(t, p, "p2")
	acquireWrite(t, p, "p1")
	acquireWrite(t, p, "p2")

	if err := p.SetCapacity(0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidCapacity", err)
	}
	if err := p.SetCapacity(1); !errors.Is(err, impl.ErrCapacityBusy) {
		t.Fatalf("shrink error = %v, want ErrCapacityBusy", err)
	}
	if err := p.SetCapacity(3); err != nil {
		t.Fatalf("grow capacity failed: %v", err)
	}
	if got := p.Stats().Live; got != 2 {
		t.Fatalf("Stats().Live = %d, want 2", got)
	}
}

func TestReleaseKeepAllowsReuseAndBumpsGeneration(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	first := acquireWrite(t, p, "p1")
	if err := p.Release(first, true); err != nil {
		t.Fatalf("Release(keep) failed: %v", err)
	}
	if state, err := p.Health(first); err != nil || state != impl.StateIdle {
		t.Fatalf("health after keep = %v, err = %v, want StateIdle", state, err)
	}
	if got := p.Stats().Idle; got != 1 {
		t.Fatalf("Stats().Idle = %d, want 1", got)
	}

	second := acquireWrite(t, p, "p1")
	if second.ID != first.ID {
		t.Fatalf("reused context id = %q, want %q", second.ID, first.ID)
	}
	if second.Generation != first.Generation+1 {
		t.Fatalf("reused generation = %d, want %d", second.Generation, first.Generation+1)
	}
}

func TestReleaseDiscardCreatesFreshContext(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	first := acquireWrite(t, p, "p1")
	if err := p.Release(first, false); err != nil {
		t.Fatalf("Release(discard) failed: %v", err)
	}
	if got := p.Stats().Cleared; got != 1 {
		t.Fatalf("Stats().Cleared = %d, want 1", got)
	}
	if got := p.Stats().Live; got != 0 {
		t.Fatalf("Stats().Live after discard = %d, want 0", got)
	}

	second := acquireWrite(t, p, "p1")
	if second.ID == first.ID {
		t.Fatalf("fresh context reused discarded id %q", second.ID)
	}
	if got := p.Stats().Live; got != 1 {
		t.Fatalf("Stats().Live = %d, want 1", got)
	}
}

func TestReleaseRejectsUnknownContext(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	if err := p.Release(impl.Ctx{ID: "ctx-missing", ProfileID: "p1", Generation: 1}, true); !errors.Is(err, impl.ErrUnknownContext) {
		t.Fatalf("unknown release error = %v, want ErrUnknownContext", err)
	}
}

func TestResetClearsWriterForNextLease(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	ctx := acquireWrite(t, p, "p1")
	if err := p.Reset(ctx); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if state, err := p.Health(ctx); err != nil || state != impl.StateIdle {
		t.Fatalf("health after reset = %v, err = %v, want StateIdle", state, err)
	}
	next := acquireWrite(t, p, "p1")
	if next.ID != ctx.ID {
		t.Fatalf("context after reset = %q, want %q", next.ID, ctx.ID)
	}
	if got := p.Stats().Cleared; got != 1 {
		t.Fatalf("Stats().Cleared = %d, want 1", got)
	}
}

func TestRecycleFreesCapacityAndCounts(t *testing.T) {
	p := poolWith(t, impl.Config{Capacity: 2, PerProfile: 2, IdleTTL: time.Minute, MaxProfiles: 2})
	addProfile(t, p, "p1")
	addProfile(t, p, "p2")

	first := acquireWrite(t, p, "p1")
	if err := p.Recycle(first, "renderer crashed"); err != nil {
		t.Fatalf("Recycle failed: %v", err)
	}
	if got := p.Stats().Recycled; got != 1 {
		t.Fatalf("Stats().Recycled = %d, want 1", got)
	}
	acquireWrite(t, p, "p2")

	rebuilt := acquireWrite(t, p, "p1")
	if rebuilt.ID == first.ID {
		t.Fatalf("rebuilt context reused crashed id %q", rebuilt.ID)
	}
	if rebuilt.Generation != first.Generation+1 {
		t.Fatalf("rebuilt generation = %d, want %d", rebuilt.Generation, first.Generation+1)
	}
}

func TestHealthReportsBusyAndIdle(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	ctx := acquireWrite(t, p, "p1")
	if state, err := p.Health(ctx); err != nil || state != impl.StateBusy {
		t.Fatalf("busy health = %v, err = %v, want StateBusy", state, err)
	}
	if err := p.Release(ctx, true); err != nil {
		t.Fatalf("Release(keep) failed: %v", err)
	}
	if state, err := p.Health(ctx); err != nil || state != impl.StateIdle {
		t.Fatalf("idle health = %v, err = %v, want StateIdle", state, err)
	}
	if _, err := p.Health(impl.Ctx{ID: "ctx-missing", ProfileID: "p1"}); !errors.Is(err, impl.ErrUnknownContext) {
		t.Fatalf("unknown health error = %v, want ErrUnknownContext", err)
	}
}

func TestAcquireWriterConflictTimesOut(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	acquireWrite(t, p, "p1")
	_, err := p.Acquire(impl.Job{ProfileID: "p1", Write: true})
	if !errors.Is(err, impl.ErrQueueTimeout) {
		t.Fatalf("writer conflict error = %v, want ErrQueueTimeout", err)
	}
	if !impl.IsRetryable(err) {
		t.Fatalf("ErrQueueTimeout should be retryable, got %v", err)
	}
	if got := p.Stats().QueueTimeouts; got != 1 {
		t.Fatalf("Stats().QueueTimeouts = %d, want 1", got)
	}
}

func TestConcurrentAcquireSingleWriter(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	timeouts := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Acquire(impl.Job{ProfileID: "p1", Write: true})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				granted++
			case errors.Is(err, impl.ErrQueueTimeout):
				timeouts++
			}
		}()
	}
	wg.Wait()

	if granted != 1 {
		t.Fatalf("granted writers = %d, want exactly 1", granted)
	}
	if timeouts != workers-1 {
		t.Fatalf("writer timeouts = %d, want %d", timeouts, workers-1)
	}
}

func TestSnapshotRestoreKeepsBindingAndRejectsCorrupt(t *testing.T) {
	p := newBrowserPool(t)
	addProfile(t, p, "p1")
	ctx := acquireWrite(t, p, "p1")
	if err := p.Release(ctx, true); err != nil {
		t.Fatalf("Release(keep) failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newBrowserPool(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	again := acquireWrite(t, restored, "p1")
	if again.ID != ctx.ID || again.ProfileID != "p1" {
		t.Fatalf("restored context = %+v, want id %q bound to p1", again, ctx.ID)
	}
	if err := restored.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Live; got != 1 {
		t.Fatalf("Stats().Live after rejected restore = %d, want 1", got)
	}
}
