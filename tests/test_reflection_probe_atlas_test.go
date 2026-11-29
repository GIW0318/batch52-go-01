package task

import (
	"errors"
	"math"
	"testing"
	"time"

	impl "gsb/batch52-go-game-render2-02"
)

var atlasNow = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func cubeBox(cx, cy, cz float64) impl.Box {
	return impl.Box{
		Min: impl.Vec3{X: cx - 0.5, Y: cy - 0.5, Z: cz - 0.5},
		Max: impl.Vec3{X: cx + 0.5, Y: cy + 0.5, Z: cz + 0.5},
	}
}

func sixFaces(res int) [6]impl.Image {
	var faces [6]impl.Image
	for i := range faces {
		faces[i] = impl.Image{Width: res, Height: res, Pixels: make([]byte, 4)}
	}
	return faces
}

func TestSetPageBudgetRejectsNonPositive(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()

	for _, pages := range []int{0, -1, -64} {
		if err := a.SetPageBudget(pages); !errors.Is(err, impl.ErrInvalidBudget) {
			t.Fatalf("SetPageBudget(%d) error = %v, want ErrInvalidBudget", pages, err)
		}
	}
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	used, total := a.PageUse()
	if used != 0 || total != impl.PageBlocks {
		t.Fatalf("PageUse = (%d,%d), want (0,%d)", used, total, impl.PageBlocks)
	}
}

func TestRegisterRejectsBlankIDAndInvertedBox(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()

	if err := a.Register("", cubeBox(0, 0, 0), 128); !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("blank probe id error = %v, want ErrInvalidProbe", err)
	}
	flipped := impl.Box{Min: impl.Vec3{X: 2, Y: 2, Z: 2}, Max: impl.Vec3{X: 1, Y: 1, Z: 1}}
	if err := a.Register("probe-a", flipped, 128); !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("inverted probe box error = %v, want ErrInvalidProbe", err)
	}
}

func TestRegisterRejectsUnsupportedResolution(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()

	for _, res := range []int{16, 100, 512} {
		if err := a.Register("probe-a", cubeBox(0, 0, 0), res); !errors.Is(err, impl.ErrInvalidRes) {
			t.Fatalf("Register res=%d error = %v, want ErrInvalidRes", res, err)
		}
	}
}

func TestRegisterRejectsDuplicateProbe(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()

	if err := a.Register("probe-a", cubeBox(0, 0, 0), 128); err != nil {
		t.Fatalf("first Register failed: %v", err)
	}
	if err := a.Register("probe-a", cubeBox(4, 0, 0), 64); !errors.Is(err, impl.ErrDuplicateProbe) {
		t.Fatalf("duplicate Register error = %v, want ErrDuplicateProbe", err)
	}
	if probe, ok := a.Probe("probe-a"); !ok || probe.Res != 128 {
		t.Fatalf("probe after duplicate attempt = %+v ok=%v, want the original 128", probe, ok)
	}
}

func TestRegisterRespectsProbeLimit(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetMaxProbes(1); err != nil {
		t.Fatalf("SetMaxProbes(1) failed: %v", err)
	}

	if err := a.Register("probe-a", cubeBox(0, 0, 0), 64); err != nil {
		t.Fatalf("first Register failed: %v", err)
	}
	if err := a.Register("probe-b", cubeBox(4, 0, 0), 64); !errors.Is(err, impl.ErrProbeLimit) {
		t.Fatalf("second Register error = %v, want ErrProbeLimit", err)
	}
}

func TestRegisterAllocatesBlocksByResolution(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	if err := a.Register("probe-a", cubeBox(0, 0, 0), 128); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	used, total := a.PageUse()
	if used != 16 || total != 64 {
		t.Fatalf("PageUse = (%d,%d), want (16,64) for one 128px probe", used, total)
	}
	probe, ok := a.Probe("probe-a")
	if !ok {
		t.Fatalf("Probe(probe-a) missing after Register")
	}
	if probe.Res != 128 || probe.Blocks != 16 {
		t.Fatalf("probe residency = %+v, want res 128 with 16 blocks", probe)
	}
}

func TestRegisterDegradesResolutionWhenPageIsFull(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	if err := a.Register("probe-a", cubeBox(0, 0, 0), 128); err != nil {
		t.Fatalf("Register(probe-a) failed: %v", err)
	}
	if err := a.Register("probe-b", cubeBox(8, 0, 0), 256); err != nil {
		t.Fatalf("Register(probe-b) failed: %v", err)
	}

	probe, ok := a.Probe("probe-b")
	if !ok {
		t.Fatalf("Probe(probe-b) missing after a degraded allocation")
	}
	if probe.Res != 128 || probe.Blocks != 16 {
		t.Fatalf("degraded probe = %+v, want res 128 with 16 blocks", probe)
	}
	if used, total := a.PageUse(); used != 32 || total != 64 {
		t.Fatalf("PageUse = (%d,%d), want (32,64)", used, total)
	}
}

func TestRegisterFailsWhenNoBlocksRemain(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	if err := a.Register("probe-a", cubeBox(0, 0, 0), 256); err != nil {
		t.Fatalf("Register(probe-a) failed: %v", err)
	}

	if err := a.Register("probe-b", cubeBox(8, 0, 0), 256); !errors.Is(err, impl.ErrAtlasFull) {
		t.Fatalf("Register on a full atlas error = %v, want ErrAtlasFull", err)
	}
	if _, ok := a.Probe("probe-b"); ok {
		t.Fatalf("probe-b was registered even though no page block was free")
	}
	if used, _ := a.PageUse(); used != 64 {
		t.Fatalf("used blocks = %d, want the atlas to stay at 64", used)
	}
}

func TestCaptureNextOrdersByPriorityThenRequestOrder(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	for _, id := range []string{"probe-a", "probe-b"} {
		if err := a.Register(id, cubeBox(0, 0, 0), 32); err != nil {
			t.Fatalf("Register(%s) failed: %v", id, err)
		}
	}
	if _, err := a.CaptureNext(atlasNow); !errors.Is(err, impl.ErrNoCapturePending) {
		t.Fatalf("CaptureNext on empty queue error = %v, want ErrNoCapturePending", err)
	}

	if err := a.RequestCapture("probe-a", 5); err != nil {
		t.Fatalf("RequestCapture(probe-a) failed: %v", err)
	}
	if err := a.RequestCapture("probe-b", 9); err != nil {
		t.Fatalf("RequestCapture(probe-b) failed: %v", err)
	}

	first, err := a.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("first CaptureNext failed: %v", err)
	}
	if first.ProbeID != "probe-b" || first.Priority != 9 {
		t.Fatalf("first job = %+v, want probe-b at priority 9", first)
	}
	second, err := a.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("second CaptureNext failed: %v", err)
	}
	if second.ProbeID != "probe-a" {
		t.Fatalf("second job = %+v, want probe-a", second)
	}
	if _, err := a.CaptureNext(atlasNow); !errors.Is(err, impl.ErrNoCapturePending) {
		t.Fatalf("drained queue error = %v, want ErrNoCapturePending", err)
	}
}

func TestCaptureLimitBlocksSecondInFlight(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetMaxCapturesPerFrame(1); err != nil {
		t.Fatalf("SetMaxCapturesPerFrame(1) failed: %v", err)
	}
	for _, id := range []string{"probe-a", "probe-b"} {
		if err := a.Register(id, cubeBox(0, 0, 0), 32); err != nil {
			t.Fatalf("Register(%s) failed: %v", id, err)
		}
		if err := a.RequestCapture(id, 1); err != nil {
			t.Fatalf("RequestCapture(%s) failed: %v", id, err)
		}
	}

	job, err := a.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("first CaptureNext failed: %v", err)
	}
	if job.ProbeID != "probe-a" {
		t.Fatalf("first job = %+v, want the earlier request probe-a", job)
	}
	if _, err := a.CaptureNext(atlasNow); !errors.Is(err, impl.ErrCaptureLimit) {
		t.Fatalf("second CaptureNext error = %v, want ErrCaptureLimit", err)
	}
	if err := a.CommitCapture(job.ProbeID, sixFaces(32)); err != nil {
		t.Fatalf("CommitCapture(%s) failed: %v", job.ProbeID, err)
	}
	next, err := a.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("CaptureNext after commit failed: %v", err)
	}
	if next.ProbeID != "probe-b" {
		t.Fatalf("next job = %+v, want probe-b", next)
	}
}

func TestCommitCaptureRequiresRequestAndFullFaces(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.Register("probe-a", cubeBox(0, 0, 0), 64); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	if err := a.CommitCapture("probe-a", sixFaces(64)); !errors.Is(err, impl.ErrNoCapturePending) {
		t.Fatalf("commit without request error = %v, want ErrNoCapturePending", err)
	}
	if err := a.RequestCapture("probe-a", 3); err != nil {
		t.Fatalf("RequestCapture failed: %v", err)
	}
	if _, err := a.CaptureNext(atlasNow); err != nil {
		t.Fatalf("CaptureNext failed: %v", err)
	}

	broken := sixFaces(64)
	broken[4] = impl.Image{}
	if err := a.CommitCapture("probe-a", broken); !errors.Is(err, impl.ErrInvalidCapture) {
		t.Fatalf("commit with an empty face error = %v, want ErrInvalidCapture", err)
	}
	if probe, _ := a.Probe("probe-a"); probe.Captured {
		t.Fatalf("probe marked captured after an incomplete upload")
	}

	if err := a.CommitCapture("probe-a", sixFaces(64)); err != nil {
		t.Fatalf("valid CommitCapture failed: %v", err)
	}
	probe, _ := a.Probe("probe-a")
	if !probe.Captured || probe.Captures != 1 {
		t.Fatalf("probe after commit = %+v, want captured once", probe)
	}
}

func TestBlendAtNormalisesAndOrdersEqualDistances(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(2); err != nil {
		t.Fatalf("SetPageBudget(2) failed: %v", err)
	}
	if err := a.SetBlendRadius(8); err != nil {
		t.Fatalf("SetBlendRadius(8) failed: %v", err)
	}
	for _, p := range []struct {
		id string
		cx float64
	}{
		{"probe-b", 3},
		{"probe-a", -3},
	} {
		if err := a.Register(p.id, cubeBox(p.cx, 0, 0), 32); err != nil {
			t.Fatalf("Register(%s) failed: %v", p.id, err)
		}
		if err := a.RequestCapture(p.id, 1); err != nil {
			t.Fatalf("RequestCapture(%s) failed: %v", p.id, err)
		}
	}
	for i := 0; i < 2; i++ {
		job, err := a.CaptureNext(atlasNow)
		if err != nil {
			t.Fatalf("CaptureNext #%d failed: %v", i, err)
		}
		if err := a.CommitCapture(job.ProbeID, sixFaces(32)); err != nil {
			t.Fatalf("CommitCapture(%s) failed: %v", job.ProbeID, err)
		}
	}

	weights, err := a.BlendAt(impl.Vec3{X: 0, Y: 0, Z: 0})
	if err != nil {
		t.Fatalf("BlendAt failed: %v", err)
	}
	if len(weights) != 2 {
		t.Fatalf("weights = %v, want two contributions", weights)
	}
	if weights[0].ID != "probe-a" || weights[1].ID != "probe-b" {
		t.Fatalf("weight order = %v, want probe-a then probe-b", weights)
	}
	sum := 0.0
	for _, w := range weights {
		if w.Weight <= 0 || w.Weight >= 1 {
			t.Fatalf("weight %s = %f, want a value strictly inside (0,1)", w.ID, w.Weight)
		}
		sum += w.Weight
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("weight sum = %f, want 1", sum)
	}
	if math.Abs(weights[0].Weight-weights[1].Weight) > 1e-9 {
		t.Fatalf("equal distances produced unequal weights %f and %f", weights[0].Weight, weights[1].Weight)
	}
}

func TestBlendAtRejectsPositionBeyondRadius(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if _, err := a.BlendAt(impl.Vec3{X: 0, Y: 0, Z: 0}); !errors.Is(err, impl.ErrNoProbeAtPos) {
		t.Fatalf("BlendAt with no capture error = %v, want ErrNoProbeAtPos", err)
	}

	if err := a.Register("probe-a", cubeBox(0, 0, 0), 32); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := a.RequestCapture("probe-a", 1); err != nil {
		t.Fatalf("RequestCapture failed: %v", err)
	}
	if _, err := a.CaptureNext(atlasNow); err != nil {
		t.Fatalf("CaptureNext failed: %v", err)
	}
	if err := a.CommitCapture("probe-a", sixFaces(32)); err != nil {
		t.Fatalf("CommitCapture failed: %v", err)
	}
	if err := a.SetBlendRadius(2); err != nil {
		t.Fatalf("SetBlendRadius(2) failed: %v", err)
	}

	if _, err := a.BlendAt(impl.Vec3{X: 40, Y: 0, Z: 0}); !errors.Is(err, impl.ErrNoProbeAtPos) {
		t.Fatalf("far blend error = %v, want ErrNoProbeAtPos", err)
	}
	if _, err := a.BlendAt(impl.Vec3{X: 0, Y: 0, Z: 0}); err != nil {
		t.Fatalf("near blend failed: %v", err)
	}
}

func TestInvalidateAndEvictUpdateBlendAndBlocks(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	if err := a.SetBlendRadius(2); err != nil {
		t.Fatalf("SetBlendRadius(2) failed: %v", err)
	}
	for _, p := range []struct {
		id string
		cx float64
	}{
		{"probe-a", -4},
		{"probe-b", 4},
	} {
		if err := a.Register(p.id, cubeBox(p.cx, 0, 0), 128); err != nil {
			t.Fatalf("Register(%s) failed: %v", p.id, err)
		}
		if err := a.RequestCapture(p.id, 1); err != nil {
			t.Fatalf("RequestCapture(%s) failed: %v", p.id, err)
		}
	}
	for i := 0; i < 2; i++ {
		job, err := a.CaptureNext(atlasNow)
		if err != nil {
			t.Fatalf("CaptureNext #%d failed: %v", i, err)
		}
		if err := a.CommitCapture(job.ProbeID, sixFaces(128)); err != nil {
			t.Fatalf("CommitCapture(%s) failed: %v", job.ProbeID, err)
		}
	}

	weights, err := a.BlendAt(impl.Vec3{X: -4, Y: 0, Z: 0})
	if err != nil {
		t.Fatalf("BlendAt near probe-a failed: %v", err)
	}
	if len(weights) != 1 || weights[0].ID != "probe-a" {
		t.Fatalf("blend near probe-a = %v, want only probe-a", weights)
	}

	if err := a.Invalidate("probe-a"); err != nil {
		t.Fatalf("Invalidate(probe-a) failed: %v", err)
	}
	if _, err := a.BlendAt(impl.Vec3{X: -4, Y: 0, Z: 0}); !errors.Is(err, impl.ErrNoProbeAtPos) {
		t.Fatalf("blend after invalidation error = %v, want ErrNoProbeAtPos", err)
	}

	if removed := a.Evict(1); removed != 1 {
		t.Fatalf("Evict(1) = %d, want 1", removed)
	}
	if _, ok := a.Probe("probe-a"); ok {
		t.Fatalf("evicted probe-a is still registered")
	}
	if used, _ := a.PageUse(); used != 16 {
		t.Fatalf("used blocks after eviction = %d, want 16", used)
	}
}

func TestSnapshotRestorePreservesProbesAndQueue(t *testing.T) {
	a := impl.NewReflectionProbeAtlas()
	if err := a.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget(1) failed: %v", err)
	}
	if err := a.Register("probe-a", cubeBox(0, 0, 0), 128); err != nil {
		t.Fatalf("Register(probe-a) failed: %v", err)
	}
	if err := a.Register("probe-b", cubeBox(6, 0, 0), 64); err != nil {
		t.Fatalf("Register(probe-b) failed: %v", err)
	}
	if err := a.RequestCapture("probe-b", 9); err != nil {
		t.Fatalf("RequestCapture(probe-b) failed: %v", err)
	}
	if err := a.RequestCapture("probe-a", 3); err != nil {
		t.Fatalf("RequestCapture(probe-a) failed: %v", err)
	}
	job, err := a.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("CaptureNext failed: %v", err)
	}
	if err := a.CommitCapture(job.ProbeID, sixFaces(64)); err != nil {
		t.Fatalf("CommitCapture(%s) failed: %v", job.ProbeID, err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := impl.NewReflectionProbeAtlas()
	if err := restored.SetPageBudget(1); err != nil {
		t.Fatalf("SetPageBudget on restored atlas failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	probe, ok := restored.Probe("probe-b")
	if !ok || !probe.Captured || probe.Res != 64 {
		t.Fatalf("restored probe = %+v ok=%v, want a captured 64px probe", probe, ok)
	}
	if used, total := restored.PageUse(); used != 20 || total != 64 {
		t.Fatalf("restored PageUse = (%d,%d), want (20,64)", used, total)
	}
	next, err := restored.CaptureNext(atlasNow)
	if err != nil {
		t.Fatalf("CaptureNext after Restore failed: %v", err)
	}
	if next.ProbeID != "probe-a" || next.Priority != 3 {
		t.Fatalf("restored pending job = %+v, want probe-a at priority 3", next)
	}
}
