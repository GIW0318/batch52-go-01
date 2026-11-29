package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch52-go-app-server2-01"
)

func plannerFixture(t *testing.T) *impl.ResourceExpansionPlanner {
	t.Helper()
	p := impl.NewResourceExpansionPlanner()
	types := []impl.Type{
		{Name: "article", Fields: []string{"title"}},
		{Name: "comment", Fields: []string{"body"}},
		{Name: "author", Fields: []string{"name"}},
		{Name: "tag", Fields: []string{"label"}},
	}
	for _, typ := range types {
		if err := p.DefineType(typ); err != nil {
			t.Fatalf("DefineType(%q) failed: %v", typ.Name, err)
		}
	}
	relations := []struct {
		from string
		to   string
		rel  impl.Relation
	}{
		{from: "article", to: "comment", rel: impl.Relation{Name: "comments", Many: true}},
		{from: "comment", to: "author", rel: impl.Relation{Name: "author"}},
		{from: "article", to: "tag", rel: impl.Relation{Name: "tags", Many: true}},
	}
	for _, item := range relations {
		if err := p.Relate(item.from, item.to, item.rel); err != nil {
			t.Fatalf("Relate(%q,%q,%q) failed: %v", item.from, item.to, item.rel.Name, err)
		}
	}
	return p
}

func plannerRoot() impl.Resource {
	return impl.Resource{
		Type:  "article",
		ID:    "a1",
		Attrs: map[string]string{"title": "Hello"},
		Links: []impl.Link{
			{Rel: "comments", Ref: impl.Resource{
				Type:  "comment",
				ID:    "c1",
				Attrs: map[string]string{"body": "Nice"},
				Links: []impl.Link{
					{Rel: "author", Ref: impl.Resource{Type: "author", ID: "u1", Attrs: map[string]string{"name": "Ada"}}},
				},
			}},
			{Rel: "tags", Ref: impl.Resource{Type: "tag", ID: "t1", Attrs: map[string]string{"label": "go"}}},
		},
	}
}

func plannerSelection() impl.Selection {
	return impl.Selection{Paths: []impl.SelectionPath{
		{Levels: []string{"comments", "author"}},
		{Levels: []string{"tags"}},
	}}
}

func documentSignature(doc impl.Document) string {
	var b strings.Builder
	for _, node := range doc.Nodes {
		b.WriteString(node.Path)
		b.WriteString("|")
		b.WriteString(node.Key.Type)
		b.WriteString(":")
		b.WriteString(node.Key.ID)
		b.WriteString(";")
	}
	return b.String()
}

func TestDefineTypeRejectsBlankAndDuplicate(t *testing.T) {
	p := impl.NewResourceExpansionPlanner()

	if err := p.DefineType(impl.Type{Name: "  "}); !errors.Is(err, impl.ErrInvalidType) {
		t.Fatalf("blank type error = %v, want ErrInvalidType", err)
	}
	if err := p.DefineType(impl.Type{Name: "article"}); err != nil {
		t.Fatalf("first DefineType(article) failed: %v", err)
	}
	if err := p.DefineType(impl.Type{Name: "article"}); !errors.Is(err, impl.ErrDuplicateType) {
		t.Fatalf("duplicate type error = %v, want ErrDuplicateType", err)
	}
}

func TestRelateRequiresDeclaredTypes(t *testing.T) {
	p := impl.NewResourceExpansionPlanner()
	if err := p.DefineType(impl.Type{Name: "article"}); err != nil {
		t.Fatalf("DefineType(article) failed: %v", err)
	}

	err := p.Relate("article", "comment", impl.Relation{Name: "comments"})
	if !errors.Is(err, impl.ErrUnknownType) {
		t.Fatalf("relation to undeclared type error = %v, want ErrUnknownType", err)
	}
}

func TestRelateRejectsDuplicateRelation(t *testing.T) {
	p := plannerFixture(t)

	err := p.Relate("article", "comment", impl.Relation{Name: "comments", Many: true})
	if !errors.Is(err, impl.ErrDuplicateRelation) {
		t.Fatalf("duplicate relation error = %v, want ErrDuplicateRelation", err)
	}
}

func TestParseBuildsNestedAndSiblingPaths(t *testing.T) {
	p := impl.NewResourceExpansionPlanner()

	sel, err := p.Parse("comments.author, tags")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(sel.Paths) != 2 {
		t.Fatalf("parsed paths = %d, want 2", len(sel.Paths))
	}
	if got := sel.Paths[0].Levels; len(got) != 2 || got[0] != "comments" || got[1] != "author" {
		t.Fatalf("first path levels = %v, want [comments author]", got)
	}
	if got := sel.Paths[1].Levels; len(got) != 1 || got[0] != "tags" {
		t.Fatalf("second path levels = %v, want [tags]", got)
	}
}

func TestParseRejectsEmptyAndMalformed(t *testing.T) {
	p := impl.NewResourceExpansionPlanner()

	if _, err := p.Parse(""); !errors.Is(err, impl.ErrEmptySelection) {
		t.Fatalf("empty include error = %v, want ErrEmptySelection", err)
	}
	if _, err := p.Parse("comments..author"); !errors.Is(err, impl.ErrBadSelection) {
		t.Fatalf("empty segment error = %v, want ErrBadSelection", err)
	}
	if _, err := p.Parse("comments."); !errors.Is(err, impl.ErrBadSelection) {
		t.Fatalf("trailing dot error = %v, want ErrBadSelection", err)
	}
}

func TestPlanOrdersStepsBySelection(t *testing.T) {
	p := plannerFixture(t)

	plan, err := p.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if plan.ID == "" {
		t.Fatalf("plan ID must not be empty")
	}
	want := []impl.PlanStep{
		{Key: impl.ResourceKey{Type: "comment", ID: "c1"}, Path: "comments", Rel: "comments"},
		{Key: impl.ResourceKey{Type: "author", ID: "u1"}, Path: "comments.author", Rel: "author"},
		{Key: impl.ResourceKey{Type: "tag", ID: "t1"}, Path: "tags", Rel: "tags"},
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("plan steps = %d, want %d", len(plan.Steps), len(want))
	}
	for i := range want {
		if plan.Steps[i] != want[i] {
			t.Fatalf("step %d = %+v, want %+v", i, plan.Steps[i], want[i])
		}
	}
}

func TestPlanRejectsUnknownRelation(t *testing.T) {
	p := plannerFixture(t)

	_, err := p.Plan(plannerRoot(), impl.Selection{Paths: []impl.SelectionPath{{Levels: []string{"missing"}}}})
	if !errors.Is(err, impl.ErrUnknownRelation) {
		t.Fatalf("unknown relation error = %v, want ErrUnknownRelation", err)
	}
}

func TestPlanEnforcesDepthLimit(t *testing.T) {
	p := plannerFixture(t)
	if err := p.SetLimits(impl.Limits{MaxDepth: 1, MaxBreadth: 8, MaxResources: 64, MaxRelations: 8}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}

	_, err := p.Plan(plannerRoot(), plannerSelection())
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("depth limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestPlanEnforcesBreadthAndResourceLimits(t *testing.T) {
	p := plannerFixture(t)
	if err := p.SetLimits(impl.Limits{MaxDepth: 4, MaxBreadth: 1, MaxResources: 64, MaxRelations: 8}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	wide := impl.Resource{
		Type: "article",
		ID:   "a2",
		Links: []impl.Link{
			{Rel: "comments", Ref: impl.Resource{Type: "comment", ID: "c1"}},
			{Rel: "comments", Ref: impl.Resource{Type: "comment", ID: "c2"}},
		},
	}
	breadthSel := impl.Selection{Paths: []impl.SelectionPath{{Levels: []string{"comments"}}}}
	if _, err := p.Plan(wide, breadthSel); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("breadth limit error = %v, want ErrLimitExceeded", err)
	}

	if err := p.SetLimits(impl.Limits{MaxDepth: 4, MaxBreadth: 8, MaxResources: 1, MaxRelations: 8}); err != nil {
		t.Fatalf("second SetLimits failed: %v", err)
	}
	if _, err := p.Plan(wide, breadthSel); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("resource limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestExpandMaterialisesPlannedNodes(t *testing.T) {
	p := plannerFixture(t)
	plan, err := p.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	doc, err := p.Expand(plan.ID)
	if err != nil {
		t.Fatalf("Expand failed: %v", err)
	}
	if doc.Root != (impl.ResourceKey{Type: "article", ID: "a1"}) {
		t.Fatalf("document root = %+v, want article:a1", doc.Root)
	}
	if len(doc.Nodes) != 3 {
		t.Fatalf("document nodes = %d, want 3", len(doc.Nodes))
	}
	if doc.Nodes[0].Key != (impl.ResourceKey{Type: "comment", ID: "c1"}) || doc.Nodes[0].Path != "comments" {
		t.Fatalf("node 0 = %+v, want comment:c1 at comments", doc.Nodes[0])
	}
	if doc.Nodes[0].Attrs["body"] != "Nice" {
		t.Fatalf("node 0 body = %q, want Nice", doc.Nodes[0].Attrs["body"])
	}
	if doc.Nodes[1].Key != (impl.ResourceKey{Type: "author", ID: "u1"}) || doc.Nodes[1].Path != "comments.author" {
		t.Fatalf("node 1 = %+v, want author:u1 at comments.author", doc.Nodes[1])
	}
	if doc.Nodes[2].Key != (impl.ResourceKey{Type: "tag", ID: "t1"}) || doc.Nodes[2].Path != "tags" {
		t.Fatalf("node 2 = %+v, want tag:t1 at tags", doc.Nodes[2])
	}
}

func TestExpandRejectsUnknownPlan(t *testing.T) {
	p := plannerFixture(t)

	if _, err := p.Expand("plan-does-not-exist"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("unknown plan error = %v, want ErrPlanNotFound", err)
	}
}

func TestPruneDropsTypesOutsideSubjectAllowList(t *testing.T) {
	p := plannerFixture(t)
	plan, err := p.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	subject := impl.Subject{ID: "svc-1", AllowedTypes: []string{"article", "comment"}}
	if err := p.Prune(plan.ID, subject); err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	doc, err := p.Expand(plan.ID)
	if err != nil {
		t.Fatalf("Expand after prune failed: %v", err)
	}
	if len(doc.Nodes) != 1 {
		t.Fatalf("pruned nodes = %d, want 1", len(doc.Nodes))
	}
	if doc.Nodes[0].Key.Type != "comment" {
		t.Fatalf("pruned node type = %q, want comment", doc.Nodes[0].Key.Type)
	}

	if err := p.Prune("plan-does-not-exist", subject); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("prune unknown plan error = %v, want ErrPlanNotFound", err)
	}
}

func TestSetLimitsRejectsNonPositiveValues(t *testing.T) {
	p := plannerFixture(t)

	err := p.SetLimits(impl.Limits{MaxDepth: 0, MaxBreadth: 8, MaxResources: 64, MaxRelations: 8})
	if !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero depth limit error = %v, want ErrInvalidLimits", err)
	}
	if _, planErr := p.Plan(plannerRoot(), plannerSelection()); planErr != nil {
		t.Fatalf("Plan after rejected SetLimits failed: %v", planErr)
	}
}

func TestStateRoundTripReproducesPlan(t *testing.T) {
	p := plannerFixture(t)
	first, err := p.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	data, err := p.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}

	restored := impl.NewResourceExpansionPlanner()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	second, err := restored.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan after restore failed: %v", err)
	}
	if len(first.Steps) != len(second.Steps) {
		t.Fatalf("restored steps = %d, want %d", len(second.Steps), len(first.Steps))
	}
	for i := range first.Steps {
		if first.Steps[i] != second.Steps[i] {
			t.Fatalf("restored step %d = %+v, want %+v", i, second.Steps[i], first.Steps[i])
		}
	}

	if err := restored.ImportState([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Plan(plannerRoot(), plannerSelection()); err != nil {
		t.Fatalf("Plan after rejected snapshot failed: %v", err)
	}
}

func TestConcurrentExpandIsStable(t *testing.T) {
	p := plannerFixture(t)
	plan, err := p.Plan(plannerRoot(), plannerSelection())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	sigCh := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			doc, err := p.Expand(plan.ID)
			if err != nil {
				errCh <- err
				return
			}
			sigCh <- documentSignature(doc)
		}()
	}
	wg.Wait()
	close(errCh)
	close(sigCh)
	for err := range errCh {
		t.Fatalf("concurrent Expand failed: %v", err)
	}
	var first string
	for sig := range sigCh {
		if first == "" {
			first = sig
			continue
		}
		if sig != first {
			t.Fatalf("concurrent Expand signatures differ: %q vs %q", sig, first)
		}
	}
	if first == "" {
		t.Fatalf("no concurrent Expand result collected")
	}
}
