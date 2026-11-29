package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch52-go-app-server2-05"
)

func projectionFixture(t *testing.T) *impl.FieldProjectionPlanner {
	t.Helper()
	p := impl.NewFieldProjectionPlanner()
	schema := impl.Schema{
		Name: "user",
		Fields: []impl.Field{
			{Name: "title", Type: "string"},
			{Name: "body", Type: "string"},
			{Name: "author", Type: "object", Fields: []impl.Field{
				{Name: "name", Type: "string"},
				{Name: "email", Type: "string"},
			}},
			{Name: "items", Type: "array", Fields: []impl.Field{
				{Name: "name", Type: "string"},
				{Name: "price", Type: "string"},
			}},
		},
	}
	if err := p.DefineSchema(schema); err != nil {
		t.Fatalf("DefineSchema(user) failed: %v", err)
	}
	return p
}

func projectionDocument() impl.Document {
	return impl.Document{
		Schema: "user",
		Values: []impl.DocumentValue{
			{Path: "body", Value: "b"},
			{Path: "author.email", Value: "e"},
			{Path: "title", Value: "t"},
			{Path: "items[1].name", Value: "second"},
			{Path: "items[1].price", Value: "20"},
			{Path: "items[0].name", Value: "first"},
			{Path: "items[0].price", Value: "10"},
			{Path: "author.name", Value: "Ada"},
		},
	}
}

func planFor(t *testing.T, p *impl.FieldProjectionPlanner, expr string, subject impl.Subject) impl.Plan {
	t.Helper()
	sel, err := p.Parse(expr)
	if err != nil {
		t.Fatalf("Parse(%q) failed: %v", expr, err)
	}
	plan, err := p.Plan("user", sel, subject)
	if err != nil {
		t.Fatalf("Plan(%q) failed: %v", expr, err)
	}
	if plan.ID == "" {
		t.Fatalf("Plan(%q) returned an empty plan ID", expr)
	}
	return plan
}

func projectionSignature(doc impl.Document) string {
	var b strings.Builder
	b.WriteString(doc.Schema)
	b.WriteString("#")
	for _, value := range doc.Values {
		b.WriteString(value.Path)
		b.WriteString("=")
		b.WriteString(value.Value)
		b.WriteString(";")
	}
	return b.String()
}

func TestDefineSchemaRejectsDuplicateField(t *testing.T) {
	p := impl.NewFieldProjectionPlanner()

	err := p.DefineSchema(impl.Schema{Name: "dup", Fields: []impl.Field{
		{Name: "title"},
		{Name: "title"},
	}})
	if !errors.Is(err, impl.ErrDuplicateField) {
		t.Fatalf("duplicate top level field error = %v, want ErrDuplicateField", err)
	}
	err = p.DefineSchema(impl.Schema{Name: "dup2", Fields: []impl.Field{
		{Name: "author", Type: "object", Fields: []impl.Field{
			{Name: "name"},
			{Name: "name"},
		}},
	}})
	if !errors.Is(err, impl.ErrDuplicateField) {
		t.Fatalf("duplicate nested field error = %v, want ErrDuplicateField", err)
	}
}

func TestDefineSchemaRejectsBlankAndDuplicateSchema(t *testing.T) {
	p := impl.NewFieldProjectionPlanner()

	if err := p.DefineSchema(impl.Schema{Name: " "}); !errors.Is(err, impl.ErrInvalidSchema) {
		t.Fatalf("blank schema error = %v, want ErrInvalidSchema", err)
	}
	if err := p.DefineSchema(impl.Schema{Name: "user", Fields: []impl.Field{{Name: " "}}}); !errors.Is(err, impl.ErrInvalidSchema) {
		t.Fatalf("blank field error = %v, want ErrInvalidSchema", err)
	}
	if err := p.DefineSchema(impl.Schema{Name: "user", Fields: []impl.Field{{Name: "title"}}}); err != nil {
		t.Fatalf("first DefineSchema(user) failed: %v", err)
	}
	if err := p.DefineSchema(impl.Schema{Name: "user", Fields: []impl.Field{{Name: "body"}}}); !errors.Is(err, impl.ErrDuplicateSchema) {
		t.Fatalf("duplicate schema error = %v, want ErrDuplicateSchema", err)
	}
}

func TestParseSupportsIncludeExcludeAndIndex(t *testing.T) {
	p := impl.NewFieldProjectionPlanner()

	sel, err := p.Parse("title, author.email, items[0].name")
	if err != nil {
		t.Fatalf("Parse(include) failed: %v", err)
	}
	want := []string{"title", "author.email", "items[0].name"}
	if len(sel.Include) != len(want) {
		t.Fatalf("include paths = %v, want %v", sel.Include, want)
	}
	for i := range want {
		if sel.Include[i] != want[i] {
			t.Fatalf("include paths = %v, want %v", sel.Include, want)
		}
	}

	sel, err = p.Parse("-body")
	if err != nil {
		t.Fatalf("Parse(exclude) failed: %v", err)
	}
	if len(sel.Exclude) != 1 || sel.Exclude[0] != "body" {
		t.Fatalf("exclude paths = %v, want [body]", sel.Exclude)
	}
}

func TestParseRejectsMalformedExpressions(t *testing.T) {
	p := impl.NewFieldProjectionPlanner()

	if _, err := p.Parse(""); !errors.Is(err, impl.ErrEmptySelection) {
		t.Fatalf("empty expression error = %v, want ErrEmptySelection", err)
	}
	if _, err := p.Parse("title..body"); !errors.Is(err, impl.ErrBadSelection) {
		t.Fatalf("empty segment error = %v, want ErrBadSelection", err)
	}
	if _, err := p.Parse("items["); !errors.Is(err, impl.ErrBadSelection) {
		t.Fatalf("unclosed index error = %v, want ErrBadSelection", err)
	}
	if _, err := p.Parse("-"); !errors.Is(err, impl.ErrBadSelection) {
		t.Fatalf("bare exclusion error = %v, want ErrBadSelection", err)
	}
}

func TestParseDeduplicatesKeepingFirstOrder(t *testing.T) {
	p := impl.NewFieldProjectionPlanner()

	sel, err := p.Parse("title, body, title")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(sel.Include) != 2 || sel.Include[0] != "title" || sel.Include[1] != "body" {
		t.Fatalf("deduped include = %v, want [title body]", sel.Include)
	}

	sel, err = p.Parse("-body, -body")
	if err != nil {
		t.Fatalf("Parse(exclude) failed: %v", err)
	}
	if len(sel.Exclude) != 1 || sel.Exclude[0] != "body" {
		t.Fatalf("deduped exclude = %v, want [body]", sel.Exclude)
	}
}

func TestPlanRejectsUnknownFieldAndBlankSubject(t *testing.T) {
	p := projectionFixture(t)

	if _, err := p.Plan("user", impl.Selection{Include: []string{"title"}}, impl.Subject{}); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank subject error = %v, want ErrInvalidSubject", err)
	}
	subject := impl.Subject{ID: "s1"}
	if _, err := p.Plan("user", impl.Selection{Include: []string{"nope"}}, subject); !errors.Is(err, impl.ErrUnknownField) {
		t.Fatalf("unknown field error = %v, want ErrUnknownField", err)
	}
	if _, err := p.Plan("user", impl.Selection{Include: []string{"author.nope"}}, subject); !errors.Is(err, impl.ErrUnknownField) {
		t.Fatalf("unknown nested field error = %v, want ErrUnknownField", err)
	}
	if _, err := p.Plan("missing", impl.Selection{Include: []string{"title"}}, subject); !errors.Is(err, impl.ErrUnknownSchema) {
		t.Fatalf("unknown schema error = %v, want ErrUnknownSchema", err)
	}
}

func TestProjectOrdersFieldsBySchemaDeclaration(t *testing.T) {
	p := projectionFixture(t)
	doc := projectionDocument()
	plan := planFor(t, p, "body,author.email,title", impl.Subject{ID: "s1"})

	out, err := p.Project(doc, plan.ID)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	if out.Schema != "user" {
		t.Fatalf("projected schema = %q, want user", out.Schema)
	}
	want := []impl.DocumentValue{
		{Path: "title", Value: "t"},
		{Path: "body", Value: "b"},
		{Path: "author.email", Value: "e"},
	}
	if len(out.Values) != len(want) {
		t.Fatalf("projected values = %v, want %v", out.Values, want)
	}
	for i := range want {
		if out.Values[i] != want[i] {
			t.Fatalf("projected value %d = %+v, want %+v", i, out.Values[i], want[i])
		}
	}
}

func TestProjectKeepsOnlyNestedSelection(t *testing.T) {
	p := projectionFixture(t)
	plan := planFor(t, p, "author.name", impl.Subject{ID: "s1"})

	out, err := p.Project(projectionDocument(), plan.ID)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	if len(out.Values) != 1 {
		t.Fatalf("projected values = %v, want one value", out.Values)
	}
	if out.Values[0].Path != "author.name" || out.Values[0].Value != "Ada" {
		t.Fatalf("projected value = %+v, want author.name=Ada", out.Values[0])
	}
}

func TestProjectRejectsUnknownPlan(t *testing.T) {
	p := projectionFixture(t)

	if _, err := p.Project(projectionDocument(), "plan-missing"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("unknown plan error = %v, want ErrPlanNotFound", err)
	}
}

func TestSetMaskUpdatesAllowed(t *testing.T) {
	p := projectionFixture(t)
	subject := impl.Subject{ID: "s1"}

	if !p.Allowed("user", "title", subject) {
		t.Fatalf("title must be allowed before masking")
	}
	if err := p.SetMask("user", subject, []string{"!author.email", "-items.price"}); err != nil {
		t.Fatalf("SetMask failed: %v", err)
	}
	if p.Allowed("user", "author.email", subject) {
		t.Fatalf("hidden author.email must not be allowed")
	}
	if p.Allowed("user", "items.price", subject) {
		t.Fatalf("omitted items.price must not be allowed")
	}
	if !p.Allowed("user", "title", subject) {
		t.Fatalf("title must stay allowed after masking other paths")
	}
	if !p.Allowed("user", "author.email", impl.Subject{ID: "s2"}) {
		t.Fatalf("mask of s1 must not affect s2")
	}
	if err := p.SetMask("user", subject, []string{"author"}); !errors.Is(err, impl.ErrBadMask) {
		t.Fatalf("prefix-less mask error = %v, want ErrBadMask", err)
	}
	if err := p.SetMask("user", subject, []string{"!missing"}); !errors.Is(err, impl.ErrUnknownField) {
		t.Fatalf("unknown mask path error = %v, want ErrUnknownField", err)
	}
}

func TestExplainAggregatesUnknownFields(t *testing.T) {
	p := projectionFixture(t)

	report, err := p.Explain("user", impl.Selection{Include: []string{"title", "nope"}})
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if report.Schema != "user" {
		t.Fatalf("report schema = %q, want user", report.Schema)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Path != "nope" {
		t.Fatalf("diagnostics = %+v, want one for nope", report.Diagnostics)
	}
	if report.Diagnostics[0].Reason == "" {
		t.Fatalf("diagnostic reason must not be empty")
	}
	if len(report.Order) != 1 || report.Order[0] != "title" {
		t.Fatalf("report order = %v, want [title]", report.Order)
	}
	if _, err := p.Explain("missing", impl.Selection{Include: []string{"title"}}); !errors.Is(err, impl.ErrUnknownSchema) {
		t.Fatalf("unknown schema explain error = %v, want ErrUnknownSchema", err)
	}
}

func TestLimitsRejectInvalidAndEnforceDepth(t *testing.T) {
	p := projectionFixture(t)

	if err := p.SetLimits(impl.Limits{MaxDepth: 1, MaxFieldsPerObject: 8, MaxOutputNodes: 64, MaxDiagnostics: 4}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := p.Plan("user", impl.Selection{Include: []string{"author.email"}}, impl.Subject{ID: "s1"}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("depth limit error = %v, want ErrLimitExceeded", err)
	}
	if err := p.SetLimits(impl.Limits{MaxDepth: 0, MaxFieldsPerObject: 8, MaxOutputNodes: 64, MaxDiagnostics: 4}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero depth limit error = %v, want ErrInvalidLimits", err)
	}

	wide := impl.Schema{Name: "wide"}
	for i := 0; i < 9; i++ {
		wide.Fields = append(wide.Fields, impl.Field{Name: "f" + string(rune('a'+i))})
	}
	if err := p.DefineSchema(wide); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("field count limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestStateRoundTripKeepsProjection(t *testing.T) {
	p := projectionFixture(t)
	plan := planFor(t, p, "title,author.email", impl.Subject{ID: "s1"})
	doc := projectionDocument()

	first, err := p.Project(doc, plan.ID)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	data, err := p.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	restored := impl.NewFieldProjectionPlanner()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	restoredPlan := planFor(t, restored, "title,author.email", impl.Subject{ID: "s1"})
	second, err := restored.Project(doc, restoredPlan.ID)
	if err != nil {
		t.Fatalf("Project after restore failed: %v", err)
	}
	if projectionSignature(first) != projectionSignature(second) {
		t.Fatalf("restored projection = %q, want %q", projectionSignature(second), projectionSignature(first))
	}
	if len(restoredPlan.Paths) != len(plan.Paths) {
		t.Fatalf("restored plan paths = %d, want %d", len(restoredPlan.Paths), len(plan.Paths))
	}
	for i := range plan.Paths {
		if restoredPlan.Paths[i] != plan.Paths[i] {
			t.Fatalf("restored plan path %d = %+v, want %+v", i, restoredPlan.Paths[i], plan.Paths[i])
		}
	}
}

func TestImportCorruptKeepsSchemas(t *testing.T) {
	p := projectionFixture(t)

	if err := p.ImportState([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	plan := planFor(t, p, "title", impl.Subject{ID: "s1"})
	out, err := p.Project(projectionDocument(), plan.ID)
	if err != nil {
		t.Fatalf("Project after rejected snapshot failed: %v", err)
	}
	if len(out.Values) != 1 || out.Values[0].Path != "title" {
		t.Fatalf("projected values after rejected snapshot = %v, want [title]", out.Values)
	}
}

func TestConcurrentProjectIsStable(t *testing.T) {
	p := projectionFixture(t)
	plan := planFor(t, p, "title,body,author.name", impl.Subject{ID: "s1"})
	doc := projectionDocument()

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	sigCh := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := p.Project(doc, plan.ID)
			if err != nil {
				errCh <- err
				return
			}
			sigCh <- projectionSignature(out)
		}()
	}
	wg.Wait()
	close(errCh)
	close(sigCh)
	for err := range errCh {
		t.Fatalf("concurrent Project failed: %v", err)
	}
	var first string
	count := 0
	for sig := range sigCh {
		count++
		if first == "" {
			first = sig
			continue
		}
		if sig != first {
			t.Fatalf("concurrent projections differ: %q vs %q", sig, first)
		}
	}
	if count != workers {
		t.Fatalf("concurrent projections = %d, want %d", count, workers)
	}
}
