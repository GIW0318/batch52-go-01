package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-render2-03"
)

func flatMask(w, h int, v float64) impl.Mask {
	m := impl.Mask{W: w, H: h, Values: make([]float64, w*h)}
	for i := range m.Values {
		m.Values[i] = v
	}
	return m
}

func chunkBox(side float64) impl.Box {
	return impl.Box{
		Min: impl.Vec3{X: 0, Y: 0, Z: 0},
		Max: impl.Vec3{X: side, Y: 2, Z: side},
	}
}

func plannerChunk(t *testing.T, id string, side float64, density float64) *impl.FoliageScatterPlanner {
	t.Helper()
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk(id, chunkBox(side)); err != nil {
		t.Fatalf("SetChunk(%s) failed: %v", id, err)
	}
	if err := p.PaintDensity(id, flatMask(int(side), int(side), density)); err != nil {
		t.Fatalf("PaintDensity(%s) failed: %v", id, err)
	}
	return p
}

func TestSetChunkRejectsBlankAndInvertedBounds(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()

	if err := p.SetChunk("", chunkBox(8)); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("blank chunk id error = %v, want ErrInvalidChunk", err)
	}
	flipped := impl.Box{Min: impl.Vec3{X: 4, Y: 4, Z: 4}, Max: impl.Vec3{X: 0, Y: 0, Z: 0}}
	if err := p.SetChunk("meadow", flipped); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("inverted chunk bounds error = %v, want ErrInvalidChunk", err)
	}
	if err := p.SetChunk("meadow", chunkBox(8)); err != nil {
		t.Fatalf("valid SetChunk failed: %v", err)
	}
	if got := p.ChunkCount(); got != 1 {
		t.Fatalf("ChunkCount = %d, want 1", got)
	}
}

func TestSetChunkRejectsDuplicate(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk("meadow", chunkBox(8)); err != nil {
		t.Fatalf("first SetChunk failed: %v", err)
	}
	if err := p.SetChunk("meadow", chunkBox(12)); !errors.Is(err, impl.ErrDuplicateChunk) {
		t.Fatalf("duplicate SetChunk error = %v, want ErrDuplicateChunk", err)
	}
	if got := p.ChunkCount(); got != 1 {
		t.Fatalf("ChunkCount after duplicate = %d, want 1", got)
	}
}

func TestPaintDensityRejectsUnknownChunk(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()

	if err := p.PaintDensity("missing", flatMask(4, 4, 1)); !errors.Is(err, impl.ErrChunkNotFound) {
		t.Fatalf("PaintDensity on missing chunk error = %v, want ErrChunkNotFound", err)
	}
	if _, err := p.Scatter("missing", 1); !errors.Is(err, impl.ErrChunkNotFound) {
		t.Fatalf("Scatter on missing chunk error = %v, want ErrChunkNotFound", err)
	}
}

func TestPaintDensityRejectsMaskSizeMismatch(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk("meadow", chunkBox(4)); err != nil {
		t.Fatalf("SetChunk failed: %v", err)
	}

	short := impl.Mask{W: 4, H: 4, Values: make([]float64, 8)}
	if err := p.PaintDensity("meadow", short); !errors.Is(err, impl.ErrMaskSize) {
		t.Fatalf("short mask error = %v, want ErrMaskSize", err)
	}
	degenerate := impl.Mask{W: 0, H: 4, Values: nil}
	if err := p.PaintDensity("meadow", degenerate); !errors.Is(err, impl.ErrMaskSize) {
		t.Fatalf("zero width mask error = %v, want ErrMaskSize", err)
	}
}

func TestScatterRequiresDensityMask(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk("meadow", chunkBox(4)); err != nil {
		t.Fatalf("SetChunk failed: %v", err)
	}

	if _, err := p.Scatter("meadow", 1); !errors.Is(err, impl.ErrNoDensity) {
		t.Fatalf("Scatter without a mask error = %v, want ErrNoDensity", err)
	}
}

func TestScatterIsDeterministicForSameSeed(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 0.6)

	first, err := p.Scatter("meadow", 42)
	if err != nil {
		t.Fatalf("first Scatter failed: %v", err)
	}
	second, err := p.Scatter("meadow", 42)
	if err != nil {
		t.Fatalf("second Scatter failed: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("same seed produced different instance lists:\n%v\n%v", first, second)
	}
	if len(first) == 0 {
		t.Fatalf("half density produced no instances")
	}
	for i := 1; i < len(first); i++ {
		if first[i].Index <= first[i-1].Index {
			t.Fatalf("instance indices are not ascending: %d then %d", first[i-1].Index, first[i].Index)
		}
	}
}

func TestScatterRespondsToSeedChange(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 0.5)

	first, err := p.Scatter("meadow", 7)
	if err != nil {
		t.Fatalf("Scatter seed 7 failed: %v", err)
	}
	second, err := p.Scatter("meadow", 8)
	if err != nil {
		t.Fatalf("Scatter seed 8 failed: %v", err)
	}
	if reflect.DeepEqual(first, second) {
		t.Fatalf("two different seeds produced the same instance list")
	}
}

func TestScatterZeroDensityProducesNothing(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 0)

	got, err := p.Scatter("meadow", 5)
	if err != nil {
		t.Fatalf("Scatter on a zero density chunk failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("zero density produced %d instances", len(got))
	}
}

func TestScatterRespectsBudget(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 1)

	if err := p.SetBudget("meadow", 0); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("SetBudget(0) error = %v, want ErrInvalidBudget", err)
	}
	if err := p.SetBudget("meadow", 10); err != nil {
		t.Fatalf("SetBudget(10) failed: %v", err)
	}
	got, err := p.Scatter("meadow", 3)
	if err != nil {
		t.Fatalf("Scatter failed: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("instances = %d, want the budget of 10", len(got))
	}
	for _, inst := range got {
		if inst.Scale != 1 {
			t.Fatalf("full density instance scale = %v, want 1", inst.Scale)
		}
	}
}

func TestScatterThinsByHashNotTailTruncation(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 1)
	if err := p.SetBudget("meadow", 10); err != nil {
		t.Fatalf("SetBudget(10) failed: %v", err)
	}

	got, err := p.Scatter("meadow", 11)
	if err != nil {
		t.Fatalf("Scatter failed: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("instances = %d, want 10", len(got))
	}
	deep := false
	for _, inst := range got {
		if inst.Index%impl.IndexStride >= 10 {
			deep = true
		}
	}
	if !deep {
		t.Fatalf("kept instances only come from the first ten candidates, the list was truncated instead of thinned")
	}
}

func TestLodForUsesDistanceBands(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk("meadow", chunkBox(8)); err != nil {
		t.Fatalf("SetChunk failed: %v", err)
	}
	if err := p.SetLodBands([]float64{10, 20, 30}); err != nil {
		t.Fatalf("SetLodBands failed: %v", err)
	}

	cases := []struct {
		dist float64
		want int
	}{
		{5, 0},
		{15, 1},
		{25, 2},
		{35, 3},
	}
	for _, c := range cases {
		if got := p.LodFor("meadow", c.dist); got != c.want {
			t.Fatalf("LodFor(%v) = %d, want %d", c.dist, got, c.want)
		}
	}
	if err := p.SetLodBands([]float64{20, 10}); !errors.Is(err, impl.ErrInvalidBands) {
		t.Fatalf("descending bands error = %v, want ErrInvalidBands", err)
	}
}

func TestLodHysteresisSuppressesFlapping(t *testing.T) {
	p := impl.NewFoliageScatterPlanner()
	if err := p.SetChunk("meadow", chunkBox(8)); err != nil {
		t.Fatalf("SetChunk failed: %v", err)
	}
	if err := p.SetLodBands([]float64{10, 20}); err != nil {
		t.Fatalf("SetLodBands failed: %v", err)
	}
	if err := p.SetHysteresis(2); err != nil {
		t.Fatalf("SetHysteresis(2) failed: %v", err)
	}

	if got := p.LodFor("meadow", 9); got != 0 {
		t.Fatalf("LodFor(9) = %d, want 0", got)
	}
	if got := p.LodFor("meadow", 11); got != 0 {
		t.Fatalf("LodFor(11) = %d, want the previous level 0 inside the hysteresis margin", got)
	}
	if got := p.LodFor("meadow", 13); got != 1 {
		t.Fatalf("LodFor(13) = %d, want 1 after leaving the margin", got)
	}
	if got := p.LodFor("meadow", 9); got != 1 {
		t.Fatalf("LodFor(9) = %d, want the previous level 1 inside the hysteresis margin", got)
	}
	if got := p.LodFor("meadow", 7); got != 0 {
		t.Fatalf("LodFor(7) = %d, want 0 after leaving the margin", got)
	}
}

func TestVisibleFiltersByFrustum(t *testing.T) {
	p := plannerChunk(t, "meadow", 8, 1)
	if _, err := p.Scatter("meadow", 21); err != nil {
		t.Fatalf("Scatter failed: %v", err)
	}

	box := impl.Frustum{
		Min: impl.Vec3{X: 0, Y: -1, Z: 0},
		Max: impl.Vec3{X: 4, Y: 3, Z: 8},
	}
	got, err := p.Visible("meadow", box)
	if err != nil {
		t.Fatalf("Visible failed: %v", err)
	}
	if len(got) != 32 {
		t.Fatalf("visible instances = %d, want the 32 candidates in the left half", len(got))
	}
	for i, inst := range got {
		if inst.Pos.X >= 4 {
			t.Fatalf("instance %d at x=%v is outside the frustum", inst.Index, inst.Pos.X)
		}
		if i > 0 && got[i].Index <= got[i-1].Index {
			t.Fatalf("visible list is not ordered by index: %d then %d", got[i-1].Index, got[i].Index)
		}
	}
}

func TestRebuildKeepsOtherChunksIntact(t *testing.T) {
	p := plannerChunk(t, "north", 4, 1)
	if err := p.SetChunk("south", chunkBox(4)); err != nil {
		t.Fatalf("SetChunk(south) failed: %v", err)
	}
	if err := p.PaintDensity("south", flatMask(4, 4, 1)); err != nil {
		t.Fatalf("PaintDensity(south) failed: %v", err)
	}
	northBefore, err := p.Scatter("north", 4)
	if err != nil {
		t.Fatalf("Scatter(north) failed: %v", err)
	}
	southBefore, err := p.Scatter("south", 5)
	if err != nil {
		t.Fatalf("Scatter(south) failed: %v", err)
	}

	if err := p.Rebuild("north"); err != nil {
		t.Fatalf("Rebuild(north) failed: %v", err)
	}
	northAfter, err := p.Scatter("north", 4)
	if err != nil {
		t.Fatalf("re-Scatter(north) failed: %v", err)
	}
	if !reflect.DeepEqual(northBefore, northAfter) {
		t.Fatalf("rebuild changed the north instances")
	}
	southAfter, err := p.Visible("south", impl.Frustum{Min: impl.Vec3{X: -1, Y: -1, Z: -1}, Max: impl.Vec3{X: 5, Y: 3, Z: 5}})
	if err != nil {
		t.Fatalf("Visible(south) failed: %v", err)
	}
	if !reflect.DeepEqual(southBefore, southAfter) {
		t.Fatalf("rebuilding north disturbed south")
	}

	if err := p.PaintDensity("north", flatMask(4, 4, 0)); err != nil {
		t.Fatalf("repaint north failed: %v", err)
	}
	if err := p.Rebuild("north"); err != nil {
		t.Fatalf("second Rebuild(north) failed: %v", err)
	}
	northEmpty, err := p.Visible("north", impl.Frustum{Min: impl.Vec3{X: -1, Y: -1, Z: -1}, Max: impl.Vec3{X: 5, Y: 3, Z: 5}})
	if err != nil {
		t.Fatalf("Visible(north) failed: %v", err)
	}
	if len(northEmpty) != 0 {
		t.Fatalf("north still reports %d instances after its density was cleared", len(northEmpty))
	}
	southStill, err := p.Visible("south", impl.Frustum{Min: impl.Vec3{X: -1, Y: -1, Z: -1}, Max: impl.Vec3{X: 5, Y: 3, Z: 5}})
	if err != nil {
		t.Fatalf("Visible(south) after north rebuild failed: %v", err)
	}
	if len(southStill) != len(southBefore) {
		t.Fatalf("second rebuild of north changed the south population from %d to %d", len(southBefore), len(southStill))
	}
	for i := range southStill {
		if southStill[i].Pos != southBefore[i].Pos || southStill[i].Scale != southBefore[i].Scale {
			t.Fatalf("second rebuild of north moved south instance %d", i)
		}
	}
}

func TestSnapshotRestorePreservesScatter(t *testing.T) {
	p := plannerChunk(t, "meadow", 4, 1)
	before, err := p.Scatter("meadow", 7)
	if err != nil {
		t.Fatalf("Scatter failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := impl.NewFoliageScatterPlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.ChunkCount(); got != 1 {
		t.Fatalf("restored ChunkCount = %d, want 1", got)
	}
	after, err := restored.Scatter("meadow", 7)
	if err != nil {
		t.Fatalf("Scatter after Restore failed: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("restored scatter differs from the original:\n%v\n%v", before, after)
	}
	visible, err := restored.Visible("meadow", impl.Frustum{Min: impl.Vec3{X: -1, Y: -1, Z: -1}, Max: impl.Vec3{X: 5, Y: 5, Z: 5}})
	if err != nil {
		t.Fatalf("Visible after Restore failed: %v", err)
	}
	if len(visible) != len(before) {
		t.Fatalf("restored visible count = %d, want %d", len(visible), len(before))
	}
}
