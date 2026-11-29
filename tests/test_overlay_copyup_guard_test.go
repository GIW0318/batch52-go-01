package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch52-go-safety-sys-01"
)

func p1Guard(t *testing.T) *impl.OverlayCopyUpGuard {
	t.Helper()
	g := impl.NewOverlayCopyUpGuard(impl.GuardConfig{
		MaxLayers:         4,
		MaxPathLen:        64,
		UpperLimitBytes:   4096,
		MaxHardlinkCopies: 2,
		OwnerMap:          map[int]int{1000: 0},
	})
	if err := g.AddLayer(impl.Layer{ID: "upper", Index: 0, Writable: true}); err != nil {
		t.Fatalf("AddLayer(upper) failed: %v", err)
	}
	if err := g.AddLayer(impl.Layer{ID: "lower", Index: 1}); err != nil {
		t.Fatalf("AddLayer(lower) failed: %v", err)
	}
	return g
}

func p1Entry(t *testing.T, g *impl.OverlayCopyUpGuard, layer string, e impl.Entry) {
	t.Helper()
	if err := g.AddEntry(layer, e); err != nil {
		t.Fatalf("AddEntry(%s, %s) failed: %v", layer, e.Path, err)
	}
}

func p1Plain(path string, body string) impl.Entry {
	return impl.Entry{Path: path, Mode: 0o644, Size: int64(len(body)), Content: []byte(body)}
}

func TestAddLayerEnforcesIndexOrderAndCap(t *testing.T) {
	g := impl.NewOverlayCopyUpGuard(impl.GuardConfig{MaxLayers: 3, MaxPathLen: 64, UpperLimitBytes: 4096, MaxHardlinkCopies: 2})
	if err := g.AddLayer(impl.Layer{ID: "upper", Index: 0, Writable: true}); err != nil {
		t.Fatalf("AddLayer(upper) failed: %v", err)
	}
	if err := g.AddLayer(impl.Layer{ID: "lower", Index: 2}); !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("out-of-order layer error = %v, want ErrInvalidLayer", err)
	}
	if err := g.AddLayer(impl.Layer{ID: "lower2", Index: 1, Writable: true}); !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("second writable layer error = %v, want ErrInvalidLayer", err)
	}

	capped := impl.NewOverlayCopyUpGuard(impl.GuardConfig{MaxLayers: 1, MaxPathLen: 64, UpperLimitBytes: 4096, MaxHardlinkCopies: 2})
	if err := capped.AddLayer(impl.Layer{ID: "upper", Index: 0, Writable: true}); err != nil {
		t.Fatalf("capped AddLayer(upper) failed: %v", err)
	}
	if err := capped.AddLayer(impl.Layer{ID: "lower", Index: 1}); !errors.Is(err, impl.ErrTooManyLayers) {
		t.Fatalf("layer over cap error = %v, want ErrTooManyLayers", err)
	}
}

func TestAddEntryRequiresKnownLayer(t *testing.T) {
	g := impl.NewOverlayCopyUpGuard(impl.GuardConfig{MaxLayers: 2, MaxPathLen: 64, UpperLimitBytes: 4096, MaxHardlinkCopies: 2})

	err := g.AddEntry("missing", p1Plain("etc/app.conf", "x"))
	if !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("AddEntry on unknown layer error = %v, want ErrInvalidLayer", err)
	}
}

func TestResolveReturnsTopMostLayer(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/app.conf", "hello"))

	layer, err := g.Resolve("etc/app.conf")
	if err != nil {
		t.Fatalf("Resolve(etc/app.conf) failed: %v", err)
	}
	if layer.ID != "lower" || layer.Index != 1 || layer.Writable {
		t.Fatalf("Resolve returned layer %+v, want the read-only lower layer", layer)
	}
	if _, err := g.Resolve("etc/missing.conf"); !errors.Is(err, impl.ErrPathNotFound) {
		t.Fatalf("Resolve(missing) error = %v, want ErrPathNotFound", err)
	}
}

func TestResolveStopsAtWhiteout(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/app.conf", "hello"))
	if err := g.Whiteout("etc/app.conf", impl.WhiteoutChar); err != nil {
		t.Fatalf("Whiteout(etc/app.conf) failed: %v", err)
	}

	if _, err := g.Resolve("etc/app.conf"); !errors.Is(err, impl.ErrWhiteoutBlocks) {
		t.Fatalf("Resolve behind whiteout error = %v, want ErrWhiteoutBlocks", err)
	}
}

func TestPlanReadNeverCopiesUp(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/app.conf", "hello"))

	plan, err := g.Plan("etc/app.conf", impl.OpRead)
	if err != nil {
		t.Fatalf("Plan(read) failed: %v", err)
	}
	if plan.Needed {
		t.Fatalf("read plan for lower entry needs copy-up: %+v", plan)
	}
	if plan.Source != "lower" {
		t.Fatalf("read plan source = %q, want lower", plan.Source)
	}
}

func TestPlanWriteOnLowerNeedsCopyUp(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/app.conf", "hello"))

	plan, err := g.Plan("etc/app.conf", impl.OpWrite)
	if err != nil {
		t.Fatalf("Plan(write) failed: %v", err)
	}
	if !plan.Needed || plan.Source != "lower" || plan.Target != "upper" {
		t.Fatalf("write plan = %+v, want copy-up from lower to upper", plan)
	}
}

func TestPlanWriteOnUpperNeedsNoCopyUp(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "upper", p1Plain("etc/app.conf", "hello"))

	plan, err := g.Plan("etc/app.conf", impl.OpWrite)
	if err != nil {
		t.Fatalf("Plan(write) failed: %v", err)
	}
	if plan.Needed || plan.Source != "upper" {
		t.Fatalf("upper write plan = %+v, want no copy-up from upper", plan)
	}
}

func TestAllowRejectsWhiteoutPath(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/app.conf", "hello"))
	if err := g.Whiteout("etc/app.conf", impl.WhiteoutXattr); err != nil {
		t.Fatalf("Whiteout failed: %v", err)
	}

	if err := g.Allow("etc/app.conf", impl.OpWrite); !errors.Is(err, impl.ErrWhiteoutBlocks) {
		t.Fatalf("Allow behind whiteout error = %v, want ErrWhiteoutBlocks", err)
	}
}

func TestAllowRejectsOverlongPath(t *testing.T) {
	g := p1Guard(t)

	err := g.Allow(strings.Repeat("a", 80), impl.OpWrite)
	if !errors.Is(err, impl.ErrPathTooLong) {
		t.Fatalf("Allow(overlong path) error = %v, want ErrPathTooLong", err)
	}
}

func TestCopyUpCarriesContentAndIsIdempotent(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("bin/tool", "payload"))

	res, err := g.CopyUp("bin/tool")
	if err != nil {
		t.Fatalf("CopyUp(bin/tool) failed: %v", err)
	}
	if !res.Copied || res.Source != "lower" || res.Target != "upper" || res.Bytes != 7 {
		t.Fatalf("CopyUp result = %+v, want copied 7 bytes from lower to upper", res)
	}
	copied, ok, err := g.EntryAt("bin/tool", impl.ViewUpper)
	if err != nil {
		t.Fatalf("EntryAt(upper) failed: %v", err)
	}
	if !ok || string(copied.Content) != "payload" {
		t.Fatalf("upper entry = %+v ok=%v, want copied payload", copied, ok)
	}

	again, err := g.CopyUp("bin/tool")
	if err != nil {
		t.Fatalf("second CopyUp failed: %v", err)
	}
	if again.Copied {
		t.Fatalf("second CopyUp copied again: %+v", again)
	}
}

func TestCopyUpEnforcesUpperByteLimit(t *testing.T) {
	g := impl.NewOverlayCopyUpGuard(impl.GuardConfig{MaxLayers: 2, MaxPathLen: 64, UpperLimitBytes: 4096, MaxHardlinkCopies: 2})
	if err := g.AddLayer(impl.Layer{ID: "upper", Index: 0, Writable: true}); err != nil {
		t.Fatalf("AddLayer(upper) failed: %v", err)
	}
	if err := g.AddLayer(impl.Layer{ID: "lower", Index: 1}); err != nil {
		t.Fatalf("AddLayer(lower) failed: %v", err)
	}
	big := make([]byte, 5000)
	p1Entry(t, g, "lower", impl.Entry{Path: "var/blob", Mode: 0o644, Size: 5000, Content: big})

	if _, err := g.CopyUp("var/blob"); !errors.Is(err, impl.ErrUpperFull) {
		t.Fatalf("CopyUp beyond upper limit error = %v, want ErrUpperFull", err)
	}
	if _, ok, err := g.EntryAt("var/blob", impl.ViewUpper); err != nil {
		t.Fatalf("EntryAt(upper) failed: %v", err)
	} else if ok {
		t.Fatalf("oversized entry reached the upper layer")
	}
}

func TestWhiteoutHidesLowerEntry(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/keep.conf", "hello"))
	if err := g.Whiteout("etc/keep.conf", impl.WhiteoutChar); err != nil {
		t.Fatalf("Whiteout failed: %v", err)
	}

	merged, err := g.Visible("etc/keep.conf", impl.ViewMerged)
	if err != nil {
		t.Fatalf("Visible(merged) failed: %v", err)
	}
	if merged {
		t.Fatalf("whiteouted path still visible in merged view")
	}
	upper, err := g.Visible("etc/keep.conf", impl.ViewUpper)
	if err != nil {
		t.Fatalf("Visible(upper) failed: %v", err)
	}
	if upper {
		t.Fatalf("whiteout marker exposed as a visible upper entry")
	}
}

func TestOpaqueHidesLowerChildren(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", impl.Entry{Path: "conf", Mode: 0o755, IsDir: true})
	p1Entry(t, g, "lower", p1Plain("conf/a.conf", "a"))
	p1Entry(t, g, "upper", impl.Entry{Path: "conf", Mode: 0o755, IsDir: true})
	if err := g.Opaque("conf"); err != nil {
		t.Fatalf("Opaque(conf) failed: %v", err)
	}

	visible, err := g.Visible("conf/a.conf", impl.ViewMerged)
	if err != nil {
		t.Fatalf("Visible(conf/a.conf) failed: %v", err)
	}
	if visible {
		t.Fatalf("lower child survived an opaque upper directory")
	}
}

func TestSweepDropsWhiteoutsForDetachedLayer(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("old/cache.bin", "x"))
	if err := g.Whiteout("old/cache.bin", impl.WhiteoutXattr); err != nil {
		t.Fatalf("Whiteout failed: %v", err)
	}
	if err := g.DetachLayer("lower"); err != nil {
		t.Fatalf("DetachLayer(lower) failed: %v", err)
	}

	if removed := g.Sweep(); removed != 1 {
		t.Fatalf("Sweep removed %d whiteouts, want 1", removed)
	}
	if removed := g.Sweep(); removed != 0 {
		t.Fatalf("second Sweep removed %d whiteouts, want 0", removed)
	}
}

func TestSnapshotRestoreKeepsUpperAndWhiteouts(t *testing.T) {
	g := p1Guard(t)
	p1Entry(t, g, "lower", p1Plain("etc/a.conf", "alpha"))
	p1Entry(t, g, "lower", p1Plain("etc/b.conf", "beta"))
	if _, err := g.CopyUp("etc/a.conf"); err != nil {
		t.Fatalf("CopyUp(etc/a.conf) failed: %v", err)
	}
	if err := g.Whiteout("etc/b.conf", impl.WhiteoutChar); err != nil {
		t.Fatalf("Whiteout(etc/b.conf) failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := p1Guard(t)
	p1Entry(t, restored, "lower", p1Plain("etc/a.conf", "alpha"))
	p1Entry(t, restored, "lower", p1Plain("etc/b.conf", "beta"))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	copied, ok, err := restored.EntryAt("etc/a.conf", impl.ViewUpper)
	if err != nil {
		t.Fatalf("EntryAt(restored upper) failed: %v", err)
	}
	if !ok || string(copied.Content) != "alpha" {
		t.Fatalf("restored upper entry = %+v ok=%v, want alpha", copied, ok)
	}
	visible, err := restored.Visible("etc/b.conf", impl.ViewMerged)
	if err != nil {
		t.Fatalf("Visible(restored whiteout) failed: %v", err)
	}
	if visible {
		t.Fatalf("whiteout lost across snapshot restore")
	}
}
