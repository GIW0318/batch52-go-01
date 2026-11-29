package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-render2-01"
)

func roomBox(x0, z0, x1, z1 float64) impl.Box {
	return impl.Box{
		Min: impl.Vec3{X: x0, Y: 0, Z: z0},
		Max: impl.Vec3{X: x1, Y: 3, Z: z1},
	}
}

func viewClip() impl.Quad {
	return impl.Quad{Min: impl.Vec2{U: 0, V: 0}, Max: impl.Vec2{U: 1, V: 1}}
}

func doorway(u0, v0, u1, v1 float64) impl.Quad {
	return impl.Quad{Min: impl.Vec2{U: u0, V: v0}, Max: impl.Vec2{U: u1, V: v1}}
}

func queryAt(t *testing.T, g *impl.PortalVisibilityGraph, pos impl.Vec3) impl.Visible {
	t.Helper()
	vis, err := g.Query(impl.Camera{Pos: pos, Clip: viewClip()}, impl.Budget{MaxDepth: 4, MaxCells: 16})
	if err != nil {
		t.Fatalf("Query at %+v failed: %v", pos, err)
	}
	return vis
}

func TestAddCellRejectsBlankIDAndInvertedBounds(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()

	if err := g.AddCell("", roomBox(0, 0, 4, 4)); !errors.Is(err, impl.ErrInvalidCell) {
		t.Fatalf("blank cell id error = %v, want ErrInvalidCell", err)
	}
	if err := g.AddCell("hall", roomBox(4, 4, 0, 0)); !errors.Is(err, impl.ErrInvalidCell) {
		t.Fatalf("inverted bounds error = %v, want ErrInvalidCell", err)
	}
	if err := g.AddCell("hall", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("valid AddCell failed: %v", err)
	}
}

func TestAddCellRejectsDuplicateAndOversizedTable(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.SetMaxCells(2); err != nil {
		t.Fatalf("SetMaxCells(2) failed: %v", err)
	}
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(4, 0, 8, 4)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddCell("a", roomBox(0, 0, 5, 5)); !errors.Is(err, impl.ErrDuplicateCell) {
		t.Fatalf("duplicate cell error = %v, want ErrDuplicateCell", err)
	}
	if err := g.AddCell("c", roomBox(8, 0, 12, 4)); !errors.Is(err, impl.ErrCellLimit) {
		t.Fatalf("over limit error = %v, want ErrCellLimit", err)
	}
}

func TestAddPortalRejectsUnknownEndpointsAndDuplicates(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "missing", doorway(0.2, 0.2, 0.8, 0.8)); !errors.Is(err, impl.ErrUnknownCell) {
		t.Fatalf("unknown endpoint error = %v, want ErrUnknownCell", err)
	}
	if err := g.AddCell("b", roomBox(4, 0, 8, 4)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("valid AddPortal failed: %v", err)
	}
	if err := g.AddPortal("p1", "b", "a", doorway(0.1, 0.1, 0.9, 0.9)); !errors.Is(err, impl.ErrDuplicatePortal) {
		t.Fatalf("duplicate portal error = %v, want ErrDuplicatePortal", err)
	}
	if err := g.SetPortalState("p9", false); !errors.Is(err, impl.ErrUnknownPortal) {
		t.Fatalf("unknown portal state error = %v, want ErrUnknownPortal", err)
	}
}

func TestQueryReturnsCameraCellWithFullClip(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 10, 10)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}

	vis := queryAt(t, g, impl.Vec3{X: 5, Y: 1, Z: 5})
	if !reflect.DeepEqual(vis.Cells, []string{"a"}) {
		t.Fatalf("cells = %v, want [a]", vis.Cells)
	}
	if vis.Depth["a"] != 0 {
		t.Fatalf("depth(a) = %d, want 0", vis.Depth["a"])
	}
	if vis.Clip["a"] != viewClip() {
		t.Fatalf("clip(a) = %+v, want the full viewport", vis.Clip["a"])
	}
	if vis.Generation == 0 {
		t.Fatalf("generation = 0, want a non-zero revision")
	}
}

func TestQueryTraversesOpenPortalWithIntersectedClip(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 10, 10)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(10, 0, 20, 10)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.25, 0.1, 0.75, 0.9)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}

	vis := queryAt(t, g, impl.Vec3{X: 5, Y: 1, Z: 5})
	if !reflect.DeepEqual(vis.Cells, []string{"a", "b"}) {
		t.Fatalf("cells = %v, want [a b]", vis.Cells)
	}
	if vis.Depth["b"] != 1 {
		t.Fatalf("depth(b) = %d, want 1", vis.Depth["b"])
	}
	if vis.Clip["b"] != doorway(0.25, 0.1, 0.75, 0.9) {
		t.Fatalf("clip(b) = %+v, want the portal opening", vis.Clip["b"])
	}
}

func TestQueryStopsWhenClipIntersectionIsEmpty(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 10, 10)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(10, 0, 20, 10)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(1.2, 1.2, 1.6, 1.7)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}

	vis := queryAt(t, g, impl.Vec3{X: 5, Y: 1, Z: 5})
	if !reflect.DeepEqual(vis.Cells, []string{"a"}) {
		t.Fatalf("cells = %v, want only [a] because the opening misses the viewport", vis.Cells)
	}
	if _, ok := vis.Depth["b"]; ok {
		t.Fatalf("cell b carries a depth entry after an empty clip intersection")
	}
}

func TestQueryStopsAtClosedPortal(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 10, 10)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(10, 0, 20, 10)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}
	if err := g.SetPortalState("p1", false); err != nil {
		t.Fatalf("SetPortalState(false) failed: %v", err)
	}
	if vis := queryAt(t, g, impl.Vec3{X: 5, Y: 1, Z: 5}); !reflect.DeepEqual(vis.Cells, []string{"a"}) {
		t.Fatalf("closed portal still exposes cells %v", vis.Cells)
	}

	if err := g.SetPortalState("p1", true); err != nil {
		t.Fatalf("SetPortalState(true) failed: %v", err)
	}
	if vis := queryAt(t, g, impl.Vec3{X: 5, Y: 1, Z: 5}); !reflect.DeepEqual(vis.Cells, []string{"a", "b"}) {
		t.Fatalf("reopened portal cells = %v, want [a b]", vis.Cells)
	}
}

func TestQueryRespectsDepthBudget(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	for _, c := range []struct {
		id  string
		box impl.Box
	}{
		{"a", roomBox(0, 0, 4, 4)},
		{"b", roomBox(4, 0, 8, 4)},
		{"c", roomBox(8, 0, 12, 4)},
	} {
		if err := g.AddCell(c.id, c.box); err != nil {
			t.Fatalf("AddCell(%s) failed: %v", c.id, err)
		}
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal(a,b) failed: %v", err)
	}
	if err := g.AddPortal("p2", "b", "c", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal(b,c) failed: %v", err)
	}

	vis, err := g.Query(impl.Camera{Pos: impl.Vec3{X: 2, Y: 1, Z: 2}, Clip: viewClip()}, impl.Budget{MaxDepth: 1, MaxCells: 16})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !reflect.DeepEqual(vis.Cells, []string{"a", "b"}) {
		t.Fatalf("cells = %v, want [a b] with depth budget 1", vis.Cells)
	}
	if _, ok := vis.Depth["c"]; ok {
		t.Fatalf("cell c entered the result past the depth budget")
	}
}

func TestQueryRespectsCellBudget(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	for _, id := range []string{"b", "c"} {
		if err := g.AddCell(id, roomBox(4, 0, 8, 4)); err != nil {
			t.Fatalf("AddCell(%s) failed: %v", id, err)
		}
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.1, 0.1, 0.4, 0.4)); err != nil {
		t.Fatalf("AddPortal(a,b) failed: %v", err)
	}
	if err := g.AddPortal("p2", "a", "c", doorway(0.6, 0.6, 0.9, 0.9)); err != nil {
		t.Fatalf("AddPortal(a,c) failed: %v", err)
	}

	vis, err := g.Query(impl.Camera{Pos: impl.Vec3{X: 2, Y: 1, Z: 2}, Clip: viewClip()}, impl.Budget{MaxDepth: 4, MaxCells: 2})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !reflect.DeepEqual(vis.Cells, []string{"a", "b"}) {
		t.Fatalf("cells = %v, want the two shallowest cells [a b]", vis.Cells)
	}
	if len(vis.Depth) != 2 || len(vis.Clip) != 2 {
		t.Fatalf("depth entries = %d, clip entries = %d, want 2 and 2", len(vis.Depth), len(vis.Clip))
	}
}

func TestQuerySortsCellsByDepthThenID(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("c", roomBox(4, 0, 8, 4)); err != nil {
		t.Fatalf("AddCell(c) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(0, 4, 4, 8)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p2", "a", "c", doorway(0.1, 0.1, 0.9, 0.9)); err != nil {
		t.Fatalf("AddPortal(a,c) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.1, 0.1, 0.9, 0.9)); err != nil {
		t.Fatalf("AddPortal(a,b) failed: %v", err)
	}

	vis := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 2})
	if !reflect.DeepEqual(vis.Cells, []string{"a", "b", "c"}) {
		t.Fatalf("cells = %v, want depth then id order [a b c]", vis.Cells)
	}
	again := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 2})
	if !reflect.DeepEqual(vis.Cells, again.Cells) {
		t.Fatalf("repeated query order changed: %v then %v", vis.Cells, again.Cells)
	}
}

func TestQueryRejectsNegativeBudget(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}

	_, err := g.Query(impl.Camera{Pos: impl.Vec3{X: 2, Y: 1, Z: 2}, Clip: viewClip()}, impl.Budget{MaxDepth: -1, MaxCells: 4})
	if !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("negative depth budget error = %v, want ErrInvalidBudget", err)
	}
	_, err = g.Query(impl.Camera{Pos: impl.Vec3{X: 2, Y: 1, Z: 2}, Clip: viewClip()}, impl.Budget{MaxDepth: 2, MaxCells: -3})
	if !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("negative cell budget error = %v, want ErrInvalidBudget", err)
	}
	if err := g.SetMaxDepth(-2); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("negative depth cap error = %v, want ErrInvalidDepth", err)
	}
}

func TestPathReturnsShortestChain(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	for _, id := range []string{"a", "b", "c", "d"} {
		if err := g.AddCell(id, roomBox(0, 0, 4, 4)); err != nil {
			t.Fatalf("AddCell(%s) failed: %v", id, err)
		}
	}
	links := []struct {
		id string
		a  string
		b  string
	}{
		{"p1", "a", "b"},
		{"p2", "b", "d"},
		{"p3", "a", "c"},
		{"p4", "c", "d"},
	}
	for _, l := range links {
		if err := g.AddPortal(l.id, l.a, l.b, doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
			t.Fatalf("AddPortal(%s,%s) failed: %v", l.a, l.b, err)
		}
	}

	path, err := g.Path("a", "d")
	if err != nil {
		t.Fatalf("Path(a,d) failed: %v", err)
	}
	if !reflect.DeepEqual(path, []string{"a", "b", "d"}) {
		t.Fatalf("path = %v, want the shortest lexicographic chain [a b d]", path)
	}
	if _, err := g.Path("a", "zzz"); !errors.Is(err, impl.ErrUnknownCell) {
		t.Fatalf("unknown target error = %v, want ErrUnknownCell", err)
	}
	if _, err := g.Path("b", "c"); !errors.Is(err, impl.ErrUnreachable) {
		t.Fatalf("unreachable pair error = %v, want ErrUnreachable", err)
	}
}

func TestMarkDirtyRebuildsOnlyAffectedCells(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 4, 4)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(4, 0, 8, 4)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddCell("c", roomBox(0, 8, 4, 12)); err != nil {
		t.Fatalf("AddCell(c) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}

	beforeA := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 2}).Generation
	beforeB := queryAt(t, g, impl.Vec3{X: 6, Y: 1, Z: 2}).Generation
	beforeC := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 10}).Generation

	if err := g.MarkDirty("b"); err != nil {
		t.Fatalf("MarkDirty(b) failed: %v", err)
	}
	if err := g.Rebuild(); err != nil {
		t.Fatalf("Rebuild failed: %v", err)
	}

	afterA := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 2}).Generation
	afterB := queryAt(t, g, impl.Vec3{X: 6, Y: 1, Z: 2}).Generation
	afterC := queryAt(t, g, impl.Vec3{X: 2, Y: 1, Z: 10}).Generation

	if afterB <= beforeB {
		t.Fatalf("revision of the dirty cell b did not advance: %d then %d", beforeB, afterB)
	}
	if afterA <= beforeA {
		t.Fatalf("revision of the adjacent cell a did not advance: %d then %d", beforeA, afterA)
	}
	if afterC != beforeC {
		t.Fatalf("revision of the untouched cell c moved: %d then %d", beforeC, afterC)
	}
}

func TestConcurrentQueriesStayWholeDuringRebuild(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 6, 6)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(6, 0, 12, 6)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}

	const readers = 8
	var wg sync.WaitGroup
	errs := make(chan string, readers*16)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 16; n++ {
				vis, err := g.Query(impl.Camera{Pos: impl.Vec3{X: 3, Y: 1, Z: 3}, Clip: viewClip()}, impl.Budget{MaxDepth: 3, MaxCells: 8})
				if err != nil {
					errs <- "query failed: " + err.Error()
					return
				}
				if len(vis.Cells) != 2 || vis.Cells[0] != "a" || vis.Cells[1] != "b" {
					errs <- "partial snapshot returned"
					return
				}
				if vis.Depth["b"] != 1 {
					errs <- "depth of b missing from snapshot"
					return
				}
			}
		}()
	}
	for n := 0; n < 4; n++ {
		if err := g.MarkDirty("a"); err != nil {
			t.Fatalf("MarkDirty(a) failed: %v", err)
		}
		if err := g.Rebuild(); err != nil {
			t.Fatalf("Rebuild failed: %v", err)
		}
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent reader: %s", msg)
	}
}

func TestSnapshotRestorePreservesPortalState(t *testing.T) {
	g := impl.NewPortalVisibilityGraph()
	if err := g.AddCell("a", roomBox(0, 0, 6, 6)); err != nil {
		t.Fatalf("AddCell(a) failed: %v", err)
	}
	if err := g.AddCell("b", roomBox(6, 0, 12, 6)); err != nil {
		t.Fatalf("AddCell(b) failed: %v", err)
	}
	if err := g.AddPortal("p1", "a", "b", doorway(0.2, 0.2, 0.8, 0.8)); err != nil {
		t.Fatalf("AddPortal failed: %v", err)
	}
	if err := g.SetPortalState("p1", false); err != nil {
		t.Fatalf("SetPortalState(false) failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := impl.NewPortalVisibilityGraph()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	vis, err := restored.Query(impl.Camera{Pos: impl.Vec3{X: 3, Y: 1, Z: 3}, Clip: viewClip()}, impl.Budget{MaxDepth: 3, MaxCells: 8})
	if err != nil {
		t.Fatalf("Query after Restore failed: %v", err)
	}
	if !reflect.DeepEqual(vis.Cells, []string{"a"}) {
		t.Fatalf("restored graph reports cells %v, want the closed portal to stay closed", vis.Cells)
	}
	if err := restored.SetPortalState("p1", true); err != nil {
		t.Fatalf("SetPortalState on restored graph failed: %v", err)
	}
	vis, err = restored.Query(impl.Camera{Pos: impl.Vec3{X: 3, Y: 1, Z: 3}, Clip: viewClip()}, impl.Budget{MaxDepth: 3, MaxCells: 8})
	if err != nil {
		t.Fatalf("Query after reopening failed: %v", err)
	}
	if !reflect.DeepEqual(vis.Cells, []string{"a", "b"}) {
		t.Fatalf("cells after reopening = %v, want [a b]", vis.Cells)
	}
}
