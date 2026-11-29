package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-data-analysis2-02"
)

func windowRow(id int, key, value float64) impl.Row {
	return impl.Row{
		ID:    id,
		Keys:  map[string]float64{"k": key},
		Value: value,
	}
}

func feedRows(t *testing.T, w *impl.WindowFrameEvaluator, partition string, rows []impl.Row) {
	t.Helper()
	if err := w.Feed(partition, rows); err != nil {
		t.Fatalf("Feed(%s) failed: %v", partition, err)
	}
}

func evaluatorWithWindow(t *testing.T, spec impl.WindowSpec) *impl.WindowFrameEvaluator {
	t.Helper()
	w := impl.NewWindowFrameEvaluator()
	if err := w.DefineWindow("w", spec); err != nil {
		t.Fatalf("DefineWindow(w) failed: %v", err)
	}
	return w
}

func rowsWindow() impl.WindowSpec {
	return impl.WindowSpec{
		OrderBy: []string{"k"},
		Frame: impl.FrameSpec{
			Mode:  impl.FrameRows,
			Start: impl.FrameBound{Kind: impl.BoundUnboundedPreceding},
			End:   impl.FrameBound{Kind: impl.BoundCurrentRow},
		},
		Agg: impl.AggSum,
	}
}

func TestDefineWindowRejectsUnknownFrameMode(t *testing.T) {
	w := impl.NewWindowFrameEvaluator()
	spec := rowsWindow()
	spec.Frame.Mode = "GROUPS"
	if err := w.DefineWindow("w", spec); !errors.Is(err, impl.ErrInvalidFrameMode) {
		t.Fatalf("unknown frame mode error = %v, want ErrInvalidFrameMode", err)
	}
}

func TestDefineWindowRejectsInvalidNullsPosition(t *testing.T) {
	w := impl.NewWindowFrameEvaluator()
	spec := rowsWindow()
	spec.NullsPosition = "middle"
	if err := w.DefineWindow("w", spec); !errors.Is(err, impl.ErrInvalidNullsPosition) {
		t.Fatalf("invalid nulls position error = %v, want ErrInvalidNullsPosition", err)
	}
}

func TestEvalRejectsUnknownWindowAndPartition(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{windowRow(1, 10, 1)})

	if _, err := w.Eval("p", "missing"); !errors.Is(err, impl.ErrUnknownWindow) {
		t.Fatalf("Eval with unknown window error = %v, want ErrUnknownWindow", err)
	}
	if _, err := w.Eval("nope", "w"); !errors.Is(err, impl.ErrUnknownPartition) {
		t.Fatalf("Eval on unknown partition error = %v, want ErrUnknownPartition", err)
	}
}

func TestExplainSortsRowsAndReportsDefaultFrame(t *testing.T) {
	w := impl.NewWindowFrameEvaluator()
	if err := w.DefineWindow("def", impl.WindowSpec{OrderBy: []string{"k"}}); err != nil {
		t.Fatalf("DefineWindow(def) failed: %v", err)
	}
	feedRows(t, w, "p", []impl.Row{
		windowRow(3, 30, 3),
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
	})
	plan, err := w.Explain("p", "def")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(plan.Rows) != 3 || plan.Rows[0] != 1 || plan.Rows[1] != 2 || plan.Rows[2] != 3 {
		t.Fatalf("plan rows = %v, want [1 2 3]", plan.Rows)
	}
	if plan.Mode != impl.FrameRange {
		t.Fatalf("default frame mode = %q, want %q", plan.Mode, impl.FrameRange)
	}
	if plan.Start.Kind != impl.BoundUnboundedPreceding || plan.End.Kind != impl.BoundCurrentRow {
		t.Fatalf("default frame bounds = %v..%v, want unbounded_preceding..current_row", plan.Start.Kind, plan.End.Kind)
	}
	if plan.Agg != impl.AggSum {
		t.Fatalf("default aggregate = %q, want %q", plan.Agg, impl.AggSum)
	}
}

func TestRunningAccumulatesInSortedOrder(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(2, 20, 2),
		windowRow(1, 10, 1),
		windowRow(3, 30, 3),
	})
	got, err := w.Running("p", "w")
	if err != nil {
		t.Fatalf("Running failed: %v", err)
	}
	want := []float64{1, 3, 6}
	if len(got) != len(want) {
		t.Fatalf("Running returned %d values, want %d", len(got), len(want))
	}
	for i, expected := range want {
		if got[i].Sum != expected || got[i].Count != i+1 {
			t.Fatalf("Running[%d] = sum %v count %d, want sum %v count %d", i, got[i].Sum, got[i].Count, expected, i+1)
		}
	}
}

func TestEvalRowsFrameBetweenOffsets(t *testing.T) {
	spec := rowsWindow()
	spec.Frame.Start = impl.FrameBound{Kind: impl.BoundPreceding, Offset: 1}
	spec.Frame.End = impl.FrameBound{Kind: impl.BoundFollowing, Offset: 1}
	w := evaluatorWithWindow(t, spec)
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 30, 3),
		windowRow(4, 40, 4),
	})
	got, err := w.Eval("p", "w")
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	wantSums := []float64{3, 6, 9, 7}
	wantCounts := []int{2, 3, 3, 2}
	for i := range wantSums {
		if got[i].Sum != wantSums[i] || got[i].Count != wantCounts[i] {
			t.Fatalf("Eval[%d] = sum %v count %d, want sum %v count %d", i, got[i].Sum, got[i].Count, wantSums[i], wantCounts[i])
		}
	}
}

func TestEvalRowsUnboundedPrecedingToCurrentRow(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 30, 3),
		windowRow(4, 40, 4),
	})
	got, err := w.Eval("p", "w")
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	want := []float64{1, 3, 6, 10}
	for i, expected := range want {
		if got[i].Sum != expected {
			t.Fatalf("Eval[%d].Sum = %v, want %v", i, got[i].Sum, expected)
		}
	}
}

func TestEvalEmptyFrameYieldsZeroAggregate(t *testing.T) {
	spec := rowsWindow()
	spec.Frame.Start = impl.FrameBound{Kind: impl.BoundFollowing, Offset: 2}
	spec.Frame.End = impl.FrameBound{Kind: impl.BoundFollowing, Offset: 3}
	w := evaluatorWithWindow(t, spec)
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 30, 3),
		windowRow(4, 40, 4),
	})
	got, err := w.Eval("p", "w")
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	if got[0].Sum != 7 || got[0].Count != 2 {
		t.Fatalf("Eval[0] = sum %v count %d, want sum 7 count 2", got[0].Sum, got[0].Count)
	}
	if got[3].Sum != 0 || got[3].Count != 0 || got[3].Has {
		t.Fatalf("Eval[3] = %+v, want empty aggregate", got[3])
	}
}

func TestFrameBoundsClampsToPartitionEdges(t *testing.T) {
	spec := rowsWindow()
	spec.Frame.Start = impl.FrameBound{Kind: impl.BoundPreceding, Offset: 5}
	w := evaluatorWithWindow(t, spec)
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 30, 3),
	})
	first, err := w.FrameBounds("p", "w", 0)
	if err != nil {
		t.Fatalf("FrameBounds(0) failed: %v", err)
	}
	if first.Start != 0 || first.End != 0 || first.Empty {
		t.Fatalf("FrameBounds(0) = %+v, want start 0 end 0 non-empty", first)
	}
	second, err := w.FrameBounds("p", "w", 1)
	if err != nil {
		t.Fatalf("FrameBounds(1) failed: %v", err)
	}
	if second.Start != 0 || second.End != 1 {
		t.Fatalf("FrameBounds(1) = %+v, want start 0 end 1", second)
	}
}

func TestFrameBoundsRejectsOutOfRangeIndex(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
	})
	if _, err := w.FrameBounds("p", "w", 2); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("FrameBounds(2) error = %v, want ErrIndexOutOfRange", err)
	}
	if _, err := w.FrameBounds("p", "w", -1); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("FrameBounds(-1) error = %v, want ErrIndexOutOfRange", err)
	}
}

func TestRankSkipLeavesGapsAfterPeers(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 20, 3),
		windowRow(4, 30, 4),
	})
	got, err := w.Rank("p", "w", impl.RankSkip)
	if err != nil {
		t.Fatalf("Rank(skip) failed: %v", err)
	}
	want := []int{1, 2, 2, 4}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Rank(skip)[%d] = %d, want %d (all: %v)", i, got[i], want[i], got)
		}
	}
}

func TestRankDensePacksPeers(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
		windowRow(3, 20, 3),
		windowRow(4, 30, 4),
	})
	got, err := w.Rank("p", "w", impl.RankDense)
	if err != nil {
		t.Fatalf("Rank(dense) failed: %v", err)
	}
	want := []int{1, 2, 2, 3}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Rank(dense)[%d] = %d, want %d (all: %v)", i, got[i], want[i], got)
		}
	}
	if _, err := w.Rank("p", "w", impl.RankMethod("lexical")); !errors.Is(err, impl.ErrInvalidRankMethod) {
		t.Fatalf("invalid rank method error = %v, want ErrInvalidRankMethod", err)
	}
}

func TestRetentionCapRejectsWholeFeed(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	if err := w.SetRetention(3); err != nil {
		t.Fatalf("SetRetention(3) failed: %v", err)
	}
	feedRows(t, w, "p", []impl.Row{
		windowRow(1, 10, 1),
		windowRow(2, 20, 2),
	})
	err := w.Feed("p", []impl.Row{
		windowRow(3, 30, 3),
		windowRow(4, 40, 4),
	})
	if !errors.Is(err, impl.ErrRetentionExceeded) {
		t.Fatalf("Feed beyond retention error = %v, want ErrRetentionExceeded", err)
	}
	plan, err := w.Explain("p", "w")
	if err != nil {
		t.Fatalf("Explain after rejected feed failed: %v", err)
	}
	if len(plan.Rows) != 2 {
		t.Fatalf("partition rows after rejected feed = %d, want 2", len(plan.Rows))
	}
}

func TestPartitionCapRejectsNewPartition(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	for i := 0; i <= impl.MaxPartitions; i++ {
		err := w.Feed(fmt.Sprintf("p%d", i), []impl.Row{windowRow(1, 10, 1)})
		if i < impl.MaxPartitions && err != nil {
			t.Fatalf("Feed(p%d) failed early: %v", i, err)
		}
		if i == impl.MaxPartitions && !errors.Is(err, impl.ErrPartitionLimit) {
			t.Fatalf("Feed beyond partition cap error = %v, want ErrPartitionLimit", err)
		}
	}
}

func TestSnapshotRestoreKeepsOrderAndRejectsGarbage(t *testing.T) {
	w := evaluatorWithWindow(t, rowsWindow())
	feedRows(t, w, "p", []impl.Row{
		windowRow(2, 20, 2),
		windowRow(1, 10, 1),
		windowRow(3, 30, 3),
	})
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWindowFrameEvaluator()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	plan, err := restored.Explain("p", "w")
	if err != nil {
		t.Fatalf("Explain after restore failed: %v", err)
	}
	if len(plan.Rows) != 3 || plan.Rows[0] != 1 || plan.Rows[1] != 2 || plan.Rows[2] != 3 {
		t.Fatalf("restored order = %v, want [1 2 3]", plan.Rows)
	}
	running, err := restored.Running("p", "w")
	if err != nil {
		t.Fatalf("Running after restore failed: %v", err)
	}
	if len(running) != 3 || running[2].Sum != 6 {
		t.Fatalf("restored running = %v, want cumulative sum 6 at last row", running)
	}
	if err := restored.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty payload error = %v, want ErrBadSnapshot", err)
	}
}
