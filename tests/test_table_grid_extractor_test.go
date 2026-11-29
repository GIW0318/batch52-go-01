package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch52-go-data-crawl-05"
)

func gridFixture(t *testing.T) *impl.TableGridExtractor {
	t.Helper()
	return impl.NewTableGridExtractor(impl.GridConfig{
		MaxBoxes:        20,
		MaxColumns:      6,
		ColumnGap:       20,
		RowTolerance:    6,
		SkewTolerance:   2,
		OverflowPenalty: 0.25,
	})
}

func addBox(t *testing.T, e *impl.TableGridExtractor, page string, box impl.Box) {
	t.Helper()
	if err := e.AddBox(page, box); err != nil {
		t.Fatalf("AddBox(%s/%s) failed: %v", page, box.ID, err)
	}
}

func buildGrid(t *testing.T, e *impl.TableGridExtractor, page string) *impl.TableGrid {
	t.Helper()
	grid, err := e.Build(page)
	if err != nil {
		t.Fatalf("Build(%s) failed: %v", page, err)
	}
	return grid
}

func TestAddBoxRejectsUnknownPage(t *testing.T) {
	e := gridFixture(t)

	box := impl.Box{ID: "b1", Text: "x", X: 0, Y: 0, W: 10, H: 10, Confidence: 1}
	if err := e.AddBox("missing", box); !errors.Is(err, impl.ErrPageNotFound) {
		t.Fatalf("AddBox on an unknown page error = %v, want ErrPageNotFound", err)
	}
	if err := e.AddBox("  ", box); !errors.Is(err, impl.ErrPageRequired) {
		t.Fatalf("AddBox on a blank page error = %v, want ErrPageRequired", err)
	}
}

func TestAddPageRejectsDuplicate(t *testing.T) {
	e := gridFixture(t)

	if err := e.AddPage(" "); !errors.Is(err, impl.ErrPageRequired) {
		t.Fatalf("blank page error = %v, want ErrPageRequired", err)
	}
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage(p1) failed: %v", err)
	}
	if err := e.AddPage("p1"); !errors.Is(err, impl.ErrPageExists) {
		t.Fatalf("duplicate page error = %v, want ErrPageExists", err)
	}
}

func TestBuildSplitsRowsAndColumns(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "h1", Text: "Name", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "h2", Text: "Score", X: 100, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d1", Text: "Ada", X: 0, Y: 30, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d2", Text: "42", X: 100, Y: 30, W: 90, H: 20, Confidence: 1})

	grid := buildGrid(t, e, "p1")
	if grid.Rows != 2 || grid.Cols != 2 {
		t.Fatalf("grid shape = %dx%d, want 2x2", grid.Rows, grid.Cols)
	}
	want := [][]string{{"Name", "Score"}, {"Ada", "42"}}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			cell, ok := e.CellAt("p1", r, c)
			if !ok {
				t.Fatalf("CellAt(%d,%d) missing", r, c)
			}
			if cell.Text != want[r][c] {
				t.Fatalf("CellAt(%d,%d) = %q, want %q", r, c, cell.Text, want[r][c])
			}
		}
	}
	cols := e.Columns("p1")
	if len(cols) != 2 {
		t.Fatalf("Columns() = %v, want two intervals", cols)
	}
	if cols[0][0] != 0 || cols[1][0] != 100 {
		t.Fatalf("column starts = %v, want 0 and 100", cols)
	}
}

func TestBuildClustersRowsByCenter(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "b1", Text: "a", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "b2", Text: "b", X: 100, Y: 2, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "b3", Text: "c", X: 0, Y: 30, W: 90, H: 20, Confidence: 1})

	grid := buildGrid(t, e, "p1")
	if grid.Rows != 2 {
		t.Fatalf("Rows = %d, want 2 after clustering the jittered centres together", grid.Rows)
	}
	first, _ := e.CellAt("p1", 0, 0)
	second, _ := e.CellAt("p1", 0, 1)
	if first.Text != "a" || second.Text != "b" {
		t.Fatalf("first row = %q,%q, want a,b", first.Text, second.Text)
	}
}

func TestBuildPreservesEmptyColumnPositions(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "h1", Text: "one", X: 0, Y: 0, W: 80, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "h2", Text: "two", X: 100, Y: 0, W: 80, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "h3", Text: "three", X: 200, Y: 0, W: 80, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d1", Text: "left", X: 0, Y: 30, W: 80, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d3", Text: "right", X: 200, Y: 30, W: 80, H: 20, Confidence: 1})

	grid := buildGrid(t, e, "p1")
	if grid.Rows != 2 || grid.Cols != 3 {
		t.Fatalf("grid shape = %dx%d, want 2x3", grid.Rows, grid.Cols)
	}
	if cell, _ := e.CellAt("p1", 1, 0); cell.Text != "left" {
		t.Fatalf("cell(1,0) = %q, want left", cell.Text)
	}
	if cell, _ := e.CellAt("p1", 1, 1); cell.Text != "" {
		t.Fatalf("cell(1,1) = %q, want an empty placeholder", cell.Text)
	}
	if cell, _ := e.CellAt("p1", 1, 2); cell.Text != "right" {
		t.Fatalf("cell(1,2) = %q, want right", cell.Text)
	}
}

func TestBuildIsOrderIndependent(t *testing.T) {
	boxes := []impl.Box{
		{ID: "h1", Text: "Name", X: 0, Y: 0, W: 90, H: 20, Confidence: 1},
		{ID: "h2", Text: "Score", X: 100, Y: 0, W: 90, H: 20, Confidence: 1},
		{ID: "d1", Text: "Ada", X: 0, Y: 30, W: 90, H: 20, Confidence: 1},
		{ID: "d2", Text: "42", X: 100, Y: 30, W: 90, H: 20, Confidence: 1},
	}

	forward := gridFixture(t)
	if err := forward.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	for _, box := range boxes {
		addBox(t, forward, "p1", box)
	}

	backward := gridFixture(t)
	if err := backward.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	for i := len(boxes) - 1; i >= 0; i-- {
		addBox(t, backward, "p1", boxes[i])
	}

	first := buildGrid(t, forward, "p1")
	second := buildGrid(t, backward, "p1")
	if first.Rows != second.Rows || first.Cols != second.Cols {
		t.Fatalf("shape mismatch %dx%d vs %dx%d", first.Rows, first.Cols, second.Rows, second.Cols)
	}
	for r := 0; r < first.Rows; r++ {
		for c := 0; c < first.Cols; c++ {
			a, _ := forward.CellAt("p1", r, c)
			b, _ := backward.CellAt("p1", r, c)
			if a.Text != b.Text {
				t.Fatalf("cell(%d,%d) differs: %q vs %q", r, c, a.Text, b.Text)
			}
		}
	}
}

func TestWideBoxBecomesMergedCell(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "h1", Text: "Header", X: 0, Y: 0, W: 200, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d1", Text: "A", X: 0, Y: 30, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d2", Text: "B", X: 100, Y: 30, W: 90, H: 20, Confidence: 1})

	grid := buildGrid(t, e, "p1")
	if grid.Rows != 2 || grid.Cols != 2 {
		t.Fatalf("grid shape = %dx%d, want 2x2", grid.Rows, grid.Cols)
	}
	spans := e.Spans("p1")
	if len(spans) != 1 {
		t.Fatalf("Spans = %+v, want exactly one merged cell", spans)
	}
	span := spans[0]
	if span.BoxID != "h1" || span.Row != 0 || span.Col != 0 || span.ColSpan != 2 || span.RowSpan != 1 {
		t.Fatalf("span = %+v, want h1 at 0,0 with ColSpan 2 and RowSpan 1", span)
	}
	if cell, _ := e.CellAt("p1", 0, 0); cell.Text != "Header" {
		t.Fatalf("cell(0,0) = %q, want Header", cell.Text)
	}
	if cell, _ := e.CellAt("p1", 0, 1); cell.Text != "" {
		t.Fatalf("covered cell(0,1) = %q, want empty", cell.Text)
	}
}

func TestLargestBoxWinsInSharedCell(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "big", Text: "wide", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "small", Text: "narrow", X: 0, Y: 0, W: 60, H: 20, Confidence: 1})

	buildGrid(t, e, "p1")
	cell, ok := e.CellAt("p1", 0, 0)
	if !ok {
		t.Fatal("CellAt(0,0) missing")
	}
	if cell.Text != "wide" {
		t.Fatalf("cell text = %q, want the larger box text", cell.Text)
	}
	if len(cell.Notes) != 1 || cell.Notes[0] != "narrow" {
		t.Fatalf("cell notes = %v, want the smaller box text as a note", cell.Notes)
	}
}

func TestOverflowColumnsMergeIntoLast(t *testing.T) {
	e := impl.NewTableGridExtractor(impl.GridConfig{
		MaxBoxes:        20,
		MaxColumns:      3,
		ColumnGap:       20,
		RowTolerance:    6,
		SkewTolerance:   2,
		OverflowPenalty: 0.25,
	})
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	for i := 0; i < 4; i++ {
		addBox(t, e, "p1", impl.Box{
			ID:         "c" + string(rune('0'+i)),
			Text:       "cell",
			X:          float64(i * 100),
			Y:          0,
			W:          80,
			H:          20,
			Confidence: 1,
		})
	}

	grid := buildGrid(t, e, "p1")
	if grid.Cols != 3 {
		t.Fatalf("Cols = %d, want the overflow column merged down to 3", grid.Cols)
	}
	if !grid.Overflow {
		t.Fatal("Overflow = false, want the page marked as overflowing")
	}
	if math.Abs(grid.Confidence-0.75) > 1e-9 {
		t.Fatalf("Confidence = %v, want 0.75 after the overflow penalty", grid.Confidence)
	}
}

func TestPageBoxCapRejectsExtraBoxes(t *testing.T) {
	e := impl.NewTableGridExtractor(impl.GridConfig{
		MaxBoxes:        3,
		MaxColumns:      6,
		ColumnGap:       20,
		RowTolerance:    6,
		SkewTolerance:   2,
		OverflowPenalty: 0.25,
	})
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		addBox(t, e, "p1", impl.Box{
			ID:         "b" + string(rune('0'+i)),
			Text:       "x",
			X:          float64(i * 100),
			Y:          0,
			W:          80,
			H:          20,
			Confidence: 1,
		})
	}
	err := e.AddBox("p1", impl.Box{ID: "b9", Text: "y", X: 300, Y: 0, W: 80, H: 20, Confidence: 1})
	if !errors.Is(err, impl.ErrPageFull) {
		t.Fatalf("AddBox over the page cap error = %v, want ErrPageFull", err)
	}
}

func TestCellAtRejectsOutOfRange(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "b1", Text: "a", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "b2", Text: "b", X: 100, Y: 0, W: 90, H: 20, Confidence: 1})
	buildGrid(t, e, "p1")

	if _, ok := e.CellAt("p1", 1, 0); ok {
		t.Fatal("CellAt(1,0) returned a cell past the last row")
	}
	if _, ok := e.CellAt("p1", 0, 2); ok {
		t.Fatal("CellAt(0,2) returned a cell past the last column")
	}
	if _, ok := e.CellAt("p1", -1, 0); ok {
		t.Fatal("CellAt(-1,0) returned a cell")
	}
}

func TestConfidenceAveragesBoxes(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "b1", Text: "a", X: 0, Y: 0, W: 90, H: 20, Confidence: 0.9})
	addBox(t, e, "p1", impl.Box{ID: "b2", Text: "b", X: 100, Y: 0, W: 90, H: 20, Confidence: 0.7})

	buildGrid(t, e, "p1")
	if got := e.Confidence("p1"); math.Abs(got-0.8) > 1e-9 {
		t.Fatalf("Confidence = %v, want 0.8", got)
	}
}

func TestValidateRequiresBuiltPage(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "b1", Text: "a", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})

	if err := e.Validate("p1"); !errors.Is(err, impl.ErrNotBuilt) {
		t.Fatalf("Validate before Build error = %v, want ErrNotBuilt", err)
	}
	buildGrid(t, e, "p1")
	if err := e.Validate("p1"); err != nil {
		t.Fatalf("Validate after Build failed: %v", err)
	}
	if err := e.Validate("missing"); !errors.Is(err, impl.ErrPageNotFound) {
		t.Fatalf("Validate on an unknown page error = %v, want ErrPageNotFound", err)
	}
}

func TestSnapshotRestoreKeepsGrid(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	addBox(t, e, "p1", impl.Box{ID: "h1", Text: "Name", X: 0, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "h2", Text: "Score", X: 100, Y: 0, W: 90, H: 20, Confidence: 1})
	addBox(t, e, "p1", impl.Box{ID: "d1", Text: "Ada", X: 0, Y: 30, W: 90, H: 20, Confidence: 1})
	buildGrid(t, e, "p1")

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := gridFixture(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	grid, ok := restored.Grid("p1")
	if !ok {
		t.Fatal("Grid(p1) missing after Restore")
	}
	if grid.Rows != 2 || grid.Cols != 2 {
		t.Fatalf("restored shape = %dx%d, want 2x2", grid.Rows, grid.Cols)
	}
	if cell, _ := restored.CellAt("p1", 1, 0); cell.Text != "Ada" {
		t.Fatalf("restored cell(1,0) = %q, want Ada", cell.Text)
	}

	addBox(t, restored, "p1", impl.Box{ID: "d2", Text: "42", X: 100, Y: 30, W: 90, H: 20, Confidence: 1})
	rebuilt := buildGrid(t, restored, "p1")
	if rebuilt.Rows != 2 || rebuilt.Cols != 2 {
		t.Fatalf("rebuilt shape = %dx%d, want 2x2", rebuilt.Rows, rebuilt.Cols)
	}
	if cell, _ := restored.CellAt("p1", 1, 1); cell.Text != "42" {
		t.Fatalf("rebuilt cell(1,1) = %q, want 42", cell.Text)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore of a damaged payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestBuildRejectsEmptyPage(t *testing.T) {
	e := gridFixture(t)
	if err := e.AddPage("p1"); err != nil {
		t.Fatalf("AddPage failed: %v", err)
	}
	if _, err := e.Build("p1"); !errors.Is(err, impl.ErrEmptyPage) {
		t.Fatalf("Build of an empty page error = %v, want ErrEmptyPage", err)
	}
	if _, err := e.Build("missing"); !errors.Is(err, impl.ErrPageNotFound) {
		t.Fatalf("Build of an unknown page error = %v, want ErrPageNotFound", err)
	}
}
