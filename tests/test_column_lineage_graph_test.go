package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-data-analysis2-03"
)

func lineageFixture(t *testing.T) *impl.ColumnLineageGraph {
	t.Helper()
	g := impl.NewColumnLineageGraph()
	datasets := []impl.Dataset{
		{Name: "raw", Columns: []string{"s1", "s2"}},
		{Name: "stage", Columns: []string{"m1", "m2"}},
		{Name: "mart", Columns: []string{"o1"}},
		{Name: "report", Columns: []string{"r1"}},
		{Name: "extra", Columns: []string{"e1"}},
	}
	for _, ds := range datasets {
		if err := g.RegisterDataset(ds); err != nil {
			t.Fatalf("RegisterDataset(%s) failed: %v", ds.Name, err)
		}
	}
	return g
}

func lineageEdge(fromDS, fromCol, toDS, toCol, kind string, v int64) impl.Edge {
	return impl.Edge{
		From:    impl.Node{Dataset: fromDS, Column: fromCol},
		To:      impl.Node{Dataset: toDS, Column: toCol},
		Kind:    kind,
		Version: impl.Version(v),
	}
}

func mustAddEdge(t *testing.T, g *impl.ColumnLineageGraph, e impl.Edge) {
	t.Helper()
	if err := g.AddEdge(e); err != nil {
		t.Fatalf("AddEdge(%s.%s -> %s.%s) failed: %v", e.From.Dataset, e.From.Column, e.To.Dataset, e.To.Column, err)
	}
}

func TestRegisterDatasetRejectsDuplicateAndEmpty(t *testing.T) {
	g := impl.NewColumnLineageGraph()
	if err := g.RegisterDataset(impl.Dataset{Name: "raw", Columns: []string{"s1"}}); err != nil {
		t.Fatalf("first RegisterDataset failed: %v", err)
	}
	if err := g.RegisterDataset(impl.Dataset{Name: "raw", Columns: []string{"s2"}}); !errors.Is(err, impl.ErrDatasetExists) {
		t.Fatalf("duplicate dataset error = %v, want ErrDatasetExists", err)
	}
	if err := g.RegisterDataset(impl.Dataset{Name: "empty"}); !errors.Is(err, impl.ErrEmptyDataset) {
		t.Fatalf("empty dataset error = %v, want ErrEmptyDataset", err)
	}
	if err := g.RegisterDataset(impl.Dataset{Name: "dups", Columns: []string{"c", "c"}}); !errors.Is(err, impl.ErrDuplicateColumn) {
		t.Fatalf("duplicate column error = %v, want ErrDuplicateColumn", err)
	}
}

func TestAddEdgeRejectsUnknownEndpointsAndBadKind(t *testing.T) {
	g := lineageFixture(t)

	if err := g.AddEdge(lineageEdge("ghost", "x", "stage", "m1", impl.KindDirect, 1)); !errors.Is(err, impl.ErrUnknownDataset) {
		t.Fatalf("unknown source dataset error = %v, want ErrUnknownDataset", err)
	}
	if err := g.AddEdge(lineageEdge("raw", "nope", "stage", "m1", impl.KindDirect, 1)); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("unknown source column error = %v, want ErrUnknownColumn", err)
	}
	if err := g.AddEdge(lineageEdge("raw", "s1", "stage", "m1", "synthetic", 1)); !errors.Is(err, impl.ErrInvalidEdgeKind) {
		t.Fatalf("invalid edge kind error = %v, want ErrInvalidEdgeKind", err)
	}
}

func TestAddEdgeIsIdempotentForSameKindAndVersion(t *testing.T) {
	g := lineageFixture(t)
	e := lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1)
	mustAddEdge(t, g, e)
	if err := g.AddEdge(e); err != nil {
		t.Fatalf("second identical AddEdge failed: %v", err)
	}
	up, err := g.Upstream("stage", "m1", 1)
	if err != nil {
		t.Fatalf("Upstream failed: %v", err)
	}
	if len(up) != 1 {
		t.Fatalf("Upstream returned %d nodes after duplicate add, want 1", len(up))
	}
}

func TestAddEdgeRejectsCycleAndKeepsGraph(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("stage", "m1", "mart", "o1", impl.KindDerived, 1))

	before, err := g.Downstream("raw", "s1", 3)
	if err != nil {
		t.Fatalf("Downstream before cycle add failed: %v", err)
	}
	if err := g.AddEdge(lineageEdge("mart", "o1", "raw", "s1", impl.KindAggregate, 1)); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("cycle edge error = %v, want ErrCycle", err)
	}
	after, err := g.Downstream("raw", "s1", 3)
	if err != nil {
		t.Fatalf("Downstream after rejected cycle failed: %v", err)
	}
	if len(after) != len(before) || len(after) != 2 {
		t.Fatalf("downstream after rejected cycle = %d nodes, want %d", len(after), len(before))
	}
}

func TestRemoveEdgeRequiresExistingEdge(t *testing.T) {
	g := lineageFixture(t)
	if err := g.RemoveEdge(lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1)); !errors.Is(err, impl.ErrEdgeNotFound) {
		t.Fatalf("removing absent edge error = %v, want ErrEdgeNotFound", err)
	}
}

func TestRemoveEdgeStopsTraversal(t *testing.T) {
	g := lineageFixture(t)
	e := lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1)
	mustAddEdge(t, g, e)
	if err := g.RemoveEdge(e); err != nil {
		t.Fatalf("RemoveEdge failed: %v", err)
	}
	up, err := g.Upstream("stage", "m1", 3)
	if err != nil {
		t.Fatalf("Upstream after remove failed: %v", err)
	}
	if len(up) != 0 {
		t.Fatalf("Upstream after remove = %v, want empty", up)
	}
}

func TestUpstreamRespectsDepthLimit(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("stage", "m1", "mart", "o1", impl.KindDerived, 2))
	mustAddEdge(t, g, lineageEdge("mart", "o1", "report", "r1", impl.KindAggregate, 3))

	deep, err := g.Upstream("report", "r1", 2)
	if err != nil {
		t.Fatalf("Upstream(depth=2) failed: %v", err)
	}
	if len(deep) != 2 {
		t.Fatalf("Upstream(depth=2) returned %d nodes, want 2", len(deep))
	}
	if deep[0].Dataset != "mart" || deep[0].Distance != 1 {
		t.Fatalf("deep[0] = %+v, want mart at distance 1", deep[0])
	}
	if deep[1].Dataset != "stage" || deep[1].Distance != 2 {
		t.Fatalf("deep[1] = %+v, want stage at distance 2", deep[1])
	}
	shallow, err := g.Upstream("report", "r1", 1)
	if err != nil {
		t.Fatalf("Upstream(depth=1) failed: %v", err)
	}
	if len(shallow) != 1 || shallow[0].Dataset != "mart" {
		t.Fatalf("Upstream(depth=1) = %v, want only mart", shallow)
	}
}

func TestDownstreamRespectsDepthLimit(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("stage", "m1", "mart", "o1", impl.KindDerived, 2))
	mustAddEdge(t, g, lineageEdge("mart", "o1", "report", "r1", impl.KindAggregate, 3))

	deep, err := g.Downstream("raw", "s1", 2)
	if err != nil {
		t.Fatalf("Downstream(depth=2) failed: %v", err)
	}
	if len(deep) != 2 {
		t.Fatalf("Downstream(depth=2) returned %d nodes, want 2", len(deep))
	}
	if deep[0].Dataset != "stage" || deep[0].Distance != 1 {
		t.Fatalf("deep[0] = %+v, want stage at distance 1", deep[0])
	}
	if deep[1].Dataset != "mart" || deep[1].Distance != 2 {
		t.Fatalf("deep[1] = %+v, want mart at distance 2", deep[1])
	}
}

func TestTraversalRejectsInvalidDepth(t *testing.T) {
	g := lineageFixture(t)
	if _, err := g.Upstream("stage", "m1", 0); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("Upstream(depth=0) error = %v, want ErrInvalidDepth", err)
	}
	if _, err := g.Downstream("raw", "s1", -3); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("Downstream(depth=-3) error = %v, want ErrInvalidDepth", err)
	}
	if _, err := g.Downstream("raw", "s1", 9); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("Downstream(depth=9) error = %v, want ErrDepthExceeded", err)
	}
}

func TestRenameRejectsUnknownColumnAndConflict(t *testing.T) {
	g := lineageFixture(t)
	if err := g.Rename("raw", "nope", "s2", 10); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("rename unknown column error = %v, want ErrUnknownColumn", err)
	}
	if err := g.Rename("raw", "s1", "s2", 10); err != nil {
		t.Fatalf("first Rename failed: %v", err)
	}
	if err := g.Rename("raw", "s1", "s2", 20); !errors.Is(err, impl.ErrAliasConflict) {
		t.Fatalf("second rename error = %v, want ErrAliasConflict", err)
	}
	if err := g.Rename("raw", "s1", "s2", 0); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("rename version 0 error = %v, want ErrInvalidVersion", err)
	}
}

func TestResolveRejectsUnknownNode(t *testing.T) {
	g := lineageFixture(t)
	if _, err := g.Resolve(impl.Node{Dataset: "ghost", Column: "x"}, 5); !errors.Is(err, impl.ErrUnknownDataset) {
		t.Fatalf("resolve unknown dataset error = %v, want ErrUnknownDataset", err)
	}
	if _, err := g.Resolve(impl.Node{Dataset: "raw", Column: "nope"}, 5); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("resolve unknown column error = %v, want ErrUnknownColumn", err)
	}
}

func TestImpactKeepsShortestDistancePerDataset(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("stage", "m1", "mart", "o1", impl.KindDerived, 2))
	mustAddEdge(t, g, lineageEdge("raw", "s1", "mart", "o1", impl.KindDirect, 1))

	report, err := g.Impact("raw", "s1")
	if err != nil {
		t.Fatalf("Impact failed: %v", err)
	}
	if len(report.Groups) != 2 {
		t.Fatalf("report groups = %d, want 2", len(report.Groups))
	}
	if report.Groups[0].Dataset != "mart" || report.Groups[0].Distance != 1 {
		t.Fatalf("groups[0] = %+v, want mart at distance 1", report.Groups[0])
	}
	if report.Groups[1].Dataset != "stage" || report.Groups[1].Distance != 1 {
		t.Fatalf("groups[1] = %+v, want stage at distance 1", report.Groups[1])
	}
	if report.Total != 2 || report.Truncated {
		t.Fatalf("report total=%d truncated=%v, want 2 and false", report.Total, report.Truncated)
	}
}

func TestImpactTruncatesAtEntryLimit(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("raw", "s1", "mart", "o1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("raw", "s1", "report", "r1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("raw", "s1", "extra", "e1", impl.KindDirect, 1))
	if err := g.SetLimits(impl.Limits{MaxDatasets: 8, MaxEdges: 64, MaxDepth: 8, MaxReportEntries: 2}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	report, err := g.Impact("raw", "s1")
	if err != nil {
		t.Fatalf("Impact failed: %v", err)
	}
	if len(report.Groups) != 2 || !report.Truncated {
		t.Fatalf("truncated report = %d groups truncated=%v, want 2 and true", len(report.Groups), report.Truncated)
	}
	if report.Available != 4 {
		t.Fatalf("report available = %d, want 4", report.Available)
	}
}

func TestSetLimitsRejectsInvalidAndTooSmall(t *testing.T) {
	g := lineageFixture(t)
	if err := g.SetLimits(impl.Limits{MaxDatasets: 8, MaxEdges: 0, MaxDepth: 4, MaxReportEntries: 8}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero edge limit error = %v, want ErrInvalidLimits", err)
	}
	if err := g.SetLimits(impl.Limits{MaxDatasets: 2, MaxEdges: 64, MaxDepth: 4, MaxReportEntries: 8}); !errors.Is(err, impl.ErrLimitTooSmall) {
		t.Fatalf("dataset limit below state error = %v, want ErrLimitTooSmall", err)
	}
}

func TestSnapshotRestoreKeepsEdges(t *testing.T) {
	g := lineageFixture(t)
	mustAddEdge(t, g, lineageEdge("raw", "s1", "stage", "m1", impl.KindDirect, 1))
	mustAddEdge(t, g, lineageEdge("stage", "m1", "mart", "o1", impl.KindDerived, 2))
	mustAddEdge(t, g, lineageEdge("mart", "o1", "report", "r1", impl.KindAggregate, 3))
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewColumnLineageGraph()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	up, err := restored.Upstream("report", "r1", 3)
	if err != nil {
		t.Fatalf("Upstream after restore failed: %v", err)
	}
	if len(up) != 3 {
		t.Fatalf("restored upstream = %d nodes, want 3", len(up))
	}
	if up[0].Dataset != "mart" || up[1].Dataset != "stage" || up[2].Dataset != "raw" {
		t.Fatalf("restored upstream order = %v, want mart, stage, raw", up)
	}
	if err := restored.Restore([]byte("[]")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}
