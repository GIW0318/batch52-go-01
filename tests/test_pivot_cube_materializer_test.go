package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-data-analysis2-01"
)

func salesSpec() impl.CubeSpec {
	return impl.CubeSpec{
		Dims: []impl.DimSpec{
			{Name: "region"},
			{Name: "product"},
		},
		Measures: []impl.MeasureSpec{
			{Name: "amount", Kind: impl.MeasureSum},
			{Name: "orders", Kind: impl.MeasureCount},
			{Name: "low", Kind: impl.MeasureMin},
			{Name: "high", Kind: impl.MeasureMax},
			{Name: "buyers", Kind: impl.MeasureDistinct},
		},
	}
}

func salesRow(region, product string, amount, low, high float64, buyer string) impl.Row {
	return impl.Row{
		Members:  map[string]string{"region": region, "product": product},
		Measures: map[string]float64{"amount": amount, "low": low, "high": high},
		Distinct: map[string]string{"buyers": buyer},
	}
}

func cubeWithRows(t *testing.T, spec impl.CubeSpec, rows []impl.Row) *impl.PivotCubeMaterializer {
	t.Helper()
	m := impl.NewPivotCubeMaterializer()
	if err := m.DefineCube("sales", spec); err != nil {
		t.Fatalf("DefineCube(sales) failed: %v", err)
	}
	if err := m.Load("sales", rows); err != nil {
		t.Fatalf("Load(sales) failed: %v", err)
	}
	return m
}

func coordSet(region, product string) []impl.Coord {
	return []impl.Coord{
		{Dim: "region", Member: region},
		{Dim: "product", Member: product},
	}
}

func TestDefineCubeRejectsDuplicateDimensionAndUnknownMeasure(t *testing.T) {
	m := impl.NewPivotCubeMaterializer()

	dup := impl.CubeSpec{
		Dims:     []impl.DimSpec{{Name: "region"}, {Name: "region"}},
		Measures: []impl.MeasureSpec{{Name: "amount", Kind: impl.MeasureSum}},
	}
	if err := m.DefineCube("dup", dup); !errors.Is(err, impl.ErrDuplicateDimension) {
		t.Fatalf("duplicate dimension error = %v, want ErrDuplicateDimension", err)
	}

	badKind := impl.CubeSpec{
		Dims:     []impl.DimSpec{{Name: "region"}},
		Measures: []impl.MeasureSpec{{Name: "amount", Kind: "median"}},
	}
	if err := m.DefineCube("badkind", badKind); !errors.Is(err, impl.ErrUnknownMeasure) {
		t.Fatalf("unknown measure error = %v, want ErrUnknownMeasure", err)
	}

	if err := m.DefineCube("sales", salesSpec()); err != nil {
		t.Fatalf("DefineCube(sales) failed: %v", err)
	}
	if err := m.DefineCube("sales", salesSpec()); !errors.Is(err, impl.ErrCubeExists) {
		t.Fatalf("duplicate cube error = %v, want ErrCubeExists", err)
	}
}

func TestLoadAggregatesAllMeasureKinds(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 3, 7, "u1"),
		salesRow("east", "apple", 15, 1, 9, "u2"),
		salesRow("east", "apple", 5, 5, 5, "u1"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	cell, err := m.Cell("sales", coordSet("east", "apple"))
	if err != nil {
		t.Fatalf("Cell(east, apple) failed: %v", err)
	}
	want := map[string]float64{
		"amount": 30,
		"orders": 3,
		"low":    1,
		"high":   9,
		"buyers": 2,
	}
	for name, expected := range want {
		if got := cell.Measures[name]; got != expected {
			t.Fatalf("measure %s = %v, want %v", name, got, expected)
		}
	}
}

func TestLoadRejectsRowMissingDimensionWithoutChangingCube(t *testing.T) {
	m := cubeWithRows(t, salesSpec(), []impl.Row{salesRow("east", "apple", 10, 1, 2, "u1")})

	broken := salesRow("east", "apple", 99, 1, 2, "u9")
	delete(broken.Members, "product")
	if err := m.Load("sales", []impl.Row{broken}); !errors.Is(err, impl.ErrRowShape) {
		t.Fatalf("Load with missing dimension error = %v, want ErrRowShape", err)
	}
	stats := m.Stats()
	if stats.Rows != 1 || stats.Cells != 1 {
		t.Fatalf("cube mutated by rejected load: rows=%d cells=%d, want rows=1 cells=1", stats.Rows, stats.Cells)
	}
}

func TestCellRejectsIncompleteOrDuplicatedCoordinates(t *testing.T) {
	m := cubeWithRows(t, salesSpec(), []impl.Row{salesRow("east", "apple", 10, 1, 2, "u1")})

	if _, err := m.Cell("sales", []impl.Coord{{Dim: "region", Member: "east"}}); !errors.Is(err, impl.ErrCoordShape) {
		t.Fatalf("short coordinates error = %v, want ErrCoordShape", err)
	}
	if _, err := m.Cell("sales", []impl.Coord{
		{Dim: "region", Member: "east"},
		{Dim: "region", Member: "west"},
	}); !errors.Is(err, impl.ErrCoordShape) {
		t.Fatalf("duplicated dimension error = %v, want ErrCoordShape", err)
	}
	if _, err := m.Cell("sales", []impl.Coord{
		{Dim: "region", Member: "east"},
		{Dim: "channel", Member: "web"},
	}); !errors.Is(err, impl.ErrUnknownDimension) {
		t.Fatalf("unknown dimension error = %v, want ErrUnknownDimension", err)
	}
}

func TestCellReturnsExactAggregatePerCoordinate(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("east", "pear", 20, 2, 4, "u2"),
		salesRow("west", "apple", 5, 5, 8, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	pear, err := m.Cell("sales", []impl.Coord{
		{Dim: "product", Member: "pear"},
		{Dim: "region", Member: "east"},
	})
	if err != nil {
		t.Fatalf("Cell(east, pear) failed: %v", err)
	}
	if pear.Measures["amount"] != 20 || pear.Measures["orders"] != 1 {
		t.Fatalf("east/pear = amount %v orders %v, want 20 and 1", pear.Measures["amount"], pear.Measures["orders"])
	}

	west, err := m.Cell("sales", coordSet("west", "apple"))
	if err != nil {
		t.Fatalf("Cell(west, apple) failed: %v", err)
	}
	if west.Measures["amount"] != 5 || west.Measures["low"] != 5 || west.Measures["high"] != 8 {
		t.Fatalf("west/apple = %+v, want amount 5 low 5 high 8", west.Measures)
	}
}

func TestRetractRemovesOneRowAndThenReportsMissing(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("east", "pear", 20, 2, 4, "u2"),
		salesRow("east", "plum", 30, 3, 6, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	if err := m.Retract("sales", []impl.Row{rows[0]}); err != nil {
		t.Fatalf("Retract(apple) failed: %v", err)
	}
	cell, err := m.Cell("sales", coordSet("east", "apple"))
	if err != nil {
		t.Fatalf("Cell(east, apple) after retract failed: %v", err)
	}
	if cell.Measures["amount"] != 0 || cell.Measures["orders"] != 0 {
		t.Fatalf("retracted cell = amount %v orders %v, want 0 and 0", cell.Measures["amount"], cell.Measures["orders"])
	}
	if err := m.Retract("sales", []impl.Row{rows[0]}); !errors.Is(err, impl.ErrRowNotFound) {
		t.Fatalf("second Retract error = %v, want ErrRowNotFound", err)
	}
}

func TestSliceFiltersByFixedMember(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("east", "pear", 20, 2, 4, "u2"),
		salesRow("west", "apple", 5, 5, 8, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	east, err := m.Slice("sales", map[string]string{"region": "east"})
	if err != nil {
		t.Fatalf("Slice(region=east) failed: %v", err)
	}
	if east.Measures["amount"] != 30 || east.Measures["orders"] != 2 {
		t.Fatalf("east slice = amount %v orders %v, want 30 and 2", east.Measures["amount"], east.Measures["orders"])
	}

	apple, err := m.Slice("sales", map[string]string{"product": "apple"})
	if err != nil {
		t.Fatalf("Slice(product=apple) failed: %v", err)
	}
	if apple.Measures["amount"] != 15 {
		t.Fatalf("apple slice amount = %v, want 15", apple.Measures["amount"])
	}

	if _, err := m.Slice("sales", map[string]string{"channel": "web"}); !errors.Is(err, impl.ErrUnknownDimension) {
		t.Fatalf("unknown fixed dimension error = %v, want ErrUnknownDimension", err)
	}
}

func TestSliceFoldsLowRankMembersIntoBucket(t *testing.T) {
	spec := salesSpec()
	spec.Dims[1].Keep = 1
	rows := []impl.Row{
		salesRow("east", "apple", 100, 1, 1, "u1"),
		salesRow("east", "pear", 50, 1, 1, "u2"),
		salesRow("east", "plum", 10, 1, 1, "u3"),
	}
	m := cubeWithRows(t, spec, rows)

	grid, err := m.Pivot("sales", "product", "region", "amount")
	if err != nil {
		t.Fatalf("Pivot(product, region) failed: %v", err)
	}
	if len(grid.Rows) != 2 || grid.Rows[0] != "apple" || grid.Rows[1] != impl.OtherBucket {
		t.Fatalf("folded rows = %v, want [apple 其他]", grid.Rows)
	}
	if grid.Values[1][0] != 60 {
		t.Fatalf("其他 bucket amount = %v, want 60", grid.Values[1][0])
	}
	if !grid.Folded {
		t.Fatalf("folded grid not marked as folded")
	}
}

func TestPivotOrdersMembersAndFillsMissingWithZero(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("west", "pear", 5, 5, 8, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	grid, err := m.Pivot("sales", "product", "region", "amount")
	if err != nil {
		t.Fatalf("Pivot(product, region) failed: %v", err)
	}
	if len(grid.Rows) != 2 || grid.Rows[0] != "apple" || grid.Rows[1] != "pear" {
		t.Fatalf("grid rows = %v, want [apple pear]", grid.Rows)
	}
	if len(grid.Cols) != 2 || grid.Cols[0] != "east" || grid.Cols[1] != "west" {
		t.Fatalf("grid cols = %v, want [east west]", grid.Cols)
	}
	if grid.Values[0][0] != 10 || grid.Values[0][1] != 0 {
		t.Fatalf("apple row = %v, want [10 0]", grid.Values[0])
	}
	if grid.Values[1][0] != 0 || grid.Values[1][1] != 5 {
		t.Fatalf("pear row = %v, want [0 5]", grid.Values[1])
	}
}

func TestTopKOrdersMembersByPrimaryMeasure(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 100, 1, 2, "u1"),
		salesRow("west", "pear", 50, 2, 4, "u2"),
		salesRow("east", "plum", 10, 3, 6, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	top, err := m.TopK("sales", "product", 2)
	if err != nil {
		t.Fatalf("TopK(product, 2) failed: %v", err)
	}
	if len(top) != 2 {
		t.Fatalf("TopK returned %d members, want 2", len(top))
	}
	if top[0].Name != "apple" || top[0].Total != 100 {
		t.Fatalf("top[0] = %+v, want apple 100", top[0])
	}
	if top[1].Name != "pear" || top[1].Total != 50 {
		t.Fatalf("top[1] = %+v, want pear 50", top[1])
	}
	if _, err := m.TopK("sales", "product", 0); !errors.Is(err, impl.ErrInvalidK) {
		t.Fatalf("TopK with k=0 error = %v, want ErrInvalidK", err)
	}
}

func TestCellCapRejectsWholeBatch(t *testing.T) {
	m := impl.NewPivotCubeMaterializer()
	if err := m.DefineCube("sales", salesSpec()); err != nil {
		t.Fatalf("DefineCube(sales) failed: %v", err)
	}
	if err := m.SetCellCap(2); err != nil {
		t.Fatalf("SetCellCap(2) failed: %v", err)
	}
	rows := []impl.Row{
		salesRow("east", "apple", 1, 1, 1, "u1"),
		salesRow("east", "pear", 2, 1, 1, "u2"),
		salesRow("west", "apple", 3, 1, 1, "u3"),
	}
	if err := m.Load("sales", rows); !errors.Is(err, impl.ErrCellCapExceeded) {
		t.Fatalf("Load beyond cell cap error = %v, want ErrCellCapExceeded", err)
	}
	stats := m.Stats()
	if stats.Rows != 0 || stats.Cells != 0 {
		t.Fatalf("partial load committed: rows=%d cells=%d, want 0 and 0", stats.Rows, stats.Cells)
	}
}

func TestMemberCapRejectsWholeBatch(t *testing.T) {
	spec := salesSpec()
	spec.Dims[1].MaxMembers = 2
	m := impl.NewPivotCubeMaterializer()
	if err := m.DefineCube("sales", spec); err != nil {
		t.Fatalf("DefineCube(sales) failed: %v", err)
	}
	rows := []impl.Row{
		salesRow("east", "apple", 1, 1, 1, "u1"),
		salesRow("east", "pear", 2, 1, 1, "u2"),
		salesRow("east", "plum", 3, 1, 1, "u3"),
	}
	if err := m.Load("sales", rows); !errors.Is(err, impl.ErrMemberCapExceeded) {
		t.Fatalf("Load beyond member cap error = %v, want ErrMemberCapExceeded", err)
	}
	stats := m.Stats()
	if stats.Rows != 0 || stats.Members != 0 {
		t.Fatalf("partial load committed: rows=%d members=%d, want 0 and 0", stats.Rows, stats.Members)
	}
}

func TestStatsCountsCubesCellsMembersAndRows(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("east", "pear", 20, 2, 4, "u2"),
		salesRow("west", "apple", 5, 5, 8, "u3"),
	}
	m := cubeWithRows(t, salesSpec(), rows)

	stats := m.Stats()
	if stats.Cubes != 1 || stats.Cells != 3 || stats.Dims != 2 || stats.Rows != 3 {
		t.Fatalf("stats = %+v, want cubes=1 cells=3 dims=2 rows=3", stats)
	}
	if stats.Members != 4 {
		t.Fatalf("stats members = %d, want 4", stats.Members)
	}
}

func TestSnapshotRestoreKeepsAggregates(t *testing.T) {
	rows := []impl.Row{
		salesRow("east", "apple", 10, 1, 2, "u1"),
		salesRow("east", "pear", 20, 2, 4, "u2"),
	}
	m := cubeWithRows(t, salesSpec(), rows)
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewPivotCubeMaterializer()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	cell, err := restored.Cell("sales", coordSet("east", "pear"))
	if err != nil {
		t.Fatalf("Cell after restore failed: %v", err)
	}
	if cell.Measures["amount"] != 20 || cell.Measures["orders"] != 1 {
		t.Fatalf("restored cell = amount %v orders %v, want 20 and 1", cell.Measures["amount"], cell.Measures["orders"])
	}
	if got := restored.Stats(); got.Rows != 2 || got.Cells != 2 || got.Members != 3 {
		t.Fatalf("restored stats = %+v, want rows=2 cells=2 members=3", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	m := impl.NewPivotCubeMaterializer()
	if err := m.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated payload error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty payload error = %v, want ErrBadSnapshot", err)
	}
}
