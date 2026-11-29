package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch52-go-game-av2-03"
)

func occluderFixture(t *testing.T) *impl.SpatialAudioOccluder {
	t.Helper()
	o := impl.NewSpatialAudioOccluder()
	if err := o.SetListener(impl.Vec3{}, impl.Vec3{Z: -1}); err != nil {
		t.Fatalf("SetListener failed: %v", err)
	}
	if err := o.SetRayBudget(8); err != nil {
		t.Fatalf("SetRayBudget failed: %v", err)
	}
	if err := o.SetMaterial("stone", impl.Material{ID: "stone", Attenuation: 1, RefThickness: 100}); err != nil {
		t.Fatalf("SetMaterial failed: %v", err)
	}
	if err := o.SetSmoothing(1); err != nil {
		t.Fatalf("SetSmoothing failed: %v", err)
	}
	return o
}

func addSource(t *testing.T, o *impl.SpatialAudioOccluder, id string, x, y, z float64) {
	t.Helper()
	if err := o.AddSource(id, impl.Vec3{X: x, Y: y, Z: z}, 1); err != nil {
		t.Fatalf("AddSource(%s) failed: %v", id, err)
	}
}

func addBox(t *testing.T, o *impl.SpatialAudioOccluder, id string, minX, maxX float64) {
	t.Helper()
	box := impl.Box{Min: impl.Vec3{X: minX, Y: -1, Z: -1}, Max: impl.Vec3{X: maxX, Y: 1, Z: 1}}
	if err := o.AddOccluder(id, box, "stone"); err != nil {
		t.Fatalf("AddOccluder(%s) failed: %v", id, err)
	}
}

func closeValue(t *testing.T, label string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestSetListenerRejectsZeroForward(t *testing.T) {
	o := impl.NewSpatialAudioOccluder()

	if err := o.SetListener(impl.Vec3{}, impl.Vec3{}); !errors.Is(err, impl.ErrInvalidListener) {
		t.Fatalf("zero forward error = %v, want ErrInvalidListener", err)
	}
	if err := o.SetListener(impl.Vec3{X: 1}, impl.Vec3{Z: -1}); err != nil {
		t.Fatalf("valid listener rejected: %v", err)
	}
}

func TestAddSourceRejectsInvalidRadiusAndDuplicate(t *testing.T) {
	o := occluderFixture(t)

	if err := o.AddSource("a", impl.Vec3{X: 10}, 0); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("zero radius error = %v, want ErrInvalidSource", err)
	}
	if err := o.AddSource("  ", impl.Vec3{X: 10}, 1); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("blank id error = %v, want ErrInvalidSource", err)
	}
	addSource(t, o, "a", 10, 0, 0)
	if err := o.AddSource("a", impl.Vec3{X: 20}, 1); !errors.Is(err, impl.ErrSourceExists) {
		t.Fatalf("duplicate source error = %v, want ErrSourceExists", err)
	}
}

func TestAddSourceRejectsOverLimit(t *testing.T) {
	o := occluderFixture(t)

	for i := 0; i < impl.MaxSources; i++ {
		addSource(t, o, "s"+string(rune('a'+i%26))+string(rune('a'+i/26)), float64(i+1), 0, 0)
	}
	err := o.AddSource("overflow", impl.Vec3{X: 99}, 1)
	if !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("source over limit error = %v, want ErrSourceLimit", err)
	}
}

func TestSetRayBudgetRejectsOutOfRange(t *testing.T) {
	o := occluderFixture(t)

	if err := o.SetRayBudget(0); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("zero budget error = %v, want ErrInvalidBudget", err)
	}
	if err := o.SetRayBudget(-3); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("negative budget error = %v, want ErrInvalidBudget", err)
	}
	if err := o.SetRayBudget(impl.MaxRayBudget + 1); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("budget over limit error = %v, want ErrInvalidBudget", err)
	}
	if err := o.SetRayBudget(4); err != nil {
		t.Fatalf("valid budget rejected: %v", err)
	}
}

func TestSetMaterialRejectsInvalidAndOverLimit(t *testing.T) {
	o := impl.NewSpatialAudioOccluder()

	if err := o.SetMaterial("bad", impl.Material{ID: "bad", Attenuation: 1.2, RefThickness: 100}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("attenuation above one error = %v, want ErrInvalidMaterial", err)
	}
	if err := o.SetMaterial("bad", impl.Material{ID: "bad", Attenuation: 0.5, RefThickness: 0}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("zero thickness error = %v, want ErrInvalidMaterial", err)
	}
	if err := o.SetMaterial("", impl.Material{Attenuation: 0.5, RefThickness: 100}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("blank material id error = %v, want ErrInvalidMaterial", err)
	}
	for i := 0; i < impl.MaxMaterials; i++ {
		id := "m" + string(rune('a'+i))
		if err := o.SetMaterial(id, impl.Material{ID: id, Attenuation: 0.5, RefThickness: 100}); err != nil {
			t.Fatalf("SetMaterial(%s) failed: %v", id, err)
		}
	}
	err := o.SetMaterial("m-over", impl.Material{ID: "m-over", Attenuation: 0.5, RefThickness: 100})
	if !errors.Is(err, impl.ErrMaterialLimit) {
		t.Fatalf("material over limit error = %v, want ErrMaterialLimit", err)
	}
}

func TestAddOccluderRejectsInvalidBoxAndLimit(t *testing.T) {
	o := occluderFixture(t)

	bad := impl.Box{Min: impl.Vec3{X: 10}, Max: impl.Vec3{X: 5}}
	if err := o.AddOccluder("bad", bad, "stone"); !errors.Is(err, impl.ErrInvalidOccluder) {
		t.Fatalf("inverted box error = %v, want ErrInvalidOccluder", err)
	}
	good := impl.Box{Min: impl.Vec3{X: 40, Y: -1, Z: -1}, Max: impl.Vec3{X: 60, Y: 1, Z: 1}}
	if err := o.AddOccluder("a", good, "missing"); !errors.Is(err, impl.ErrUnknownMaterial) {
		t.Fatalf("unknown material error = %v, want ErrUnknownMaterial", err)
	}
	if err := o.AddOccluder("a", good, "stone"); err != nil {
		t.Fatalf("valid occluder rejected: %v", err)
	}
	if err := o.AddOccluder("a", good, "stone"); !errors.Is(err, impl.ErrOccluderExists) {
		t.Fatalf("duplicate occluder error = %v, want ErrOccluderExists", err)
	}
	for i := 1; i < impl.MaxOccluders; i++ {
		box := impl.Box{Min: impl.Vec3{X: float64(100 + i), Y: -1, Z: -1}, Max: impl.Vec3{X: float64(101 + i), Y: 1, Z: 1}}
		if err := o.AddOccluder("o"+string(rune('a'+i)), box, "stone"); err != nil {
			t.Fatalf("AddOccluder #%d failed: %v", i, err)
		}
	}
	err := o.AddOccluder("overflow", good, "stone")
	if !errors.Is(err, impl.ErrOccluderLimit) {
		t.Fatalf("occluder over limit error = %v, want ErrOccluderLimit", err)
	}
}

func TestQueryRejectsUnknownSource(t *testing.T) {
	o := occluderFixture(t)

	if _, err := o.Query("missing"); !errors.Is(err, impl.ErrUnknownSource) {
		t.Fatalf("unknown source query error = %v, want ErrUnknownSource", err)
	}
	if _, err := o.Batch([]string{"missing"}); !errors.Is(err, impl.ErrUnknownSource) {
		t.Fatalf("unknown source batch error = %v, want ErrUnknownSource", err)
	}
}

func TestUnoccludedSourceKeepsFullVolume(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)

	occ, err := o.Query("s")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	closeValue(t, "attenuation", occ.Attenuation, 0)
	closeValue(t, "cutoff", occ.CutoffHz, impl.FullCutoffHz)
	closeValue(t, "volume", occ.Volume, 1)
	if occ.Stale {
		t.Fatalf("fresh query marked stale")
	}
}

func TestSingleOccluderAttenuatesByThickness(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)
	addBox(t, o, "wall", 40, 60)

	occ, err := o.Query("s")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	closeValue(t, "attenuation", occ.Attenuation, 0.2)
	closeValue(t, "cutoff", occ.CutoffHz, 16100)
	closeValue(t, "volume", occ.Volume, 0.8)
}

func TestSmoothingMovesHalfwayInFirstFrame(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)
	addBox(t, o, "wall", 40, 60)
	if err := o.SetSmoothing(0.5); err != nil {
		t.Fatalf("SetSmoothing failed: %v", err)
	}

	first, err := o.Query("s")
	if err != nil {
		t.Fatalf("first Query failed: %v", err)
	}
	closeValue(t, "first frame attenuation", first.Attenuation, 0.1)
	second, err := o.Query("s")
	if err != nil {
		t.Fatalf("second Query failed: %v", err)
	}
	closeValue(t, "second frame attenuation", second.Attenuation, 0.15)
}

func TestTwoOccludersKeepStrongestAttenuation(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)
	addBox(t, o, "thin", 40, 60)
	addBox(t, o, "thick", 30, 90)

	occ, err := o.Query("s")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	closeValue(t, "attenuation", occ.Attenuation, 0.6)
	closeValue(t, "cutoff", occ.CutoffHz, 8300)
}

func TestBatchMarksOverBudgetSourcesStale(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "near", 10, 0, 0)
	addSource(t, o, "mid", 20, 0, 0)
	addSource(t, o, "far", 30, 0, 0)

	if err := o.SetRayBudget(3); err != nil {
		t.Fatalf("SetRayBudget(3) failed: %v", err)
	}
	seeded, err := o.Batch([]string{"near", "mid", "far"})
	if err != nil {
		t.Fatalf("initial Batch failed: %v", err)
	}
	for _, id := range []string{"near", "mid", "far"} {
		if seeded[id].Stale {
			t.Fatalf("seeded %s marked stale", id)
		}
	}
	if err := o.SetRayBudget(2); err != nil {
		t.Fatalf("SetRayBudget(2) failed: %v", err)
	}
	got, err := o.Batch([]string{"near", "mid", "far"})
	if err != nil {
		t.Fatalf("second Batch failed: %v", err)
	}
	if got["near"].Stale || got["mid"].Stale {
		t.Fatalf("budgeted sources marked stale: near=%v mid=%v", got["near"].Stale, got["mid"].Stale)
	}
	if !got["far"].Stale {
		t.Fatalf("far source not marked stale")
	}
	closeValue(t, "stale attenuation", got["far"].Attenuation, seeded["far"].Attenuation)
}

func TestMoveSourceTeleportResetsSmoothing(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 50, 0)
	addBox(t, o, "wall", 40, 60)
	if err := o.SetSmoothing(0.5); err != nil {
		t.Fatalf("SetSmoothing failed: %v", err)
	}

	for i := 0; i < 3; i++ {
		occ, err := o.Query("s")
		if err != nil {
			t.Fatalf("Query #%d failed: %v", i, err)
		}
		closeValue(t, "pre-move attenuation", occ.Attenuation, 0)
	}
	if err := o.MoveSource("s", impl.Vec3{X: 100, Y: 0, Z: 0}); err != nil {
		t.Fatalf("MoveSource failed: %v", err)
	}
	occ, err := o.Query("s")
	if err != nil {
		t.Fatalf("Query after move failed: %v", err)
	}
	closeValue(t, "post-teleport attenuation", occ.Attenuation, 0.2)
}

func TestBatchRejectsInvalidIDsAndResetClearsSources(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)

	if _, err := o.Batch(nil); !errors.Is(err, impl.ErrInvalidIDs) {
		t.Fatalf("empty batch error = %v, want ErrInvalidIDs", err)
	}
	got, err := o.Batch([]string{"s", "s"})
	if err != nil {
		t.Fatalf("duplicate id batch failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("duplicate id batch size = %d, want 1", len(got))
	}
	if err := o.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if _, err := o.Query("s"); !errors.Is(err, impl.ErrUnknownSource) {
		t.Fatalf("query after reset error = %v, want ErrUnknownSource", err)
	}
}

func TestSnapshotRestorePreservesSmoothedState(t *testing.T) {
	o := occluderFixture(t)
	addSource(t, o, "s", 100, 0, 0)
	addBox(t, o, "wall", 30, 90)
	if err := o.SetSmoothing(0.5); err != nil {
		t.Fatalf("SetSmoothing failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := o.Query("s"); err != nil {
			t.Fatalf("Query #%d failed: %v", i, err)
		}
	}
	snap, err := o.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}
	restored := impl.NewSpatialAudioOccluder()
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	left, err := o.Query("s")
	if err != nil {
		t.Fatalf("Query(original) failed: %v", err)
	}
	right, err := restored.Query("s")
	if err != nil {
		t.Fatalf("Query(restored) failed: %v", err)
	}
	closeValue(t, "original attenuation", left.Attenuation, 0.5625)
	closeValue(t, "restored attenuation", right.Attenuation, 0.5625)
	closeValue(t, "restored cutoff", right.CutoffHz, left.CutoffHz)
}
