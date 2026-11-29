package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-data-analysis-04"
)

func flatSchema() impl.Schema {
	return impl.Schema{Fields: []impl.Field{
		{Name: "id", Kind: impl.KindScalar},
		{Name: "name", Kind: impl.KindScalar},
		{Name: "user", Kind: impl.KindStruct, Fields: []impl.Field{
			{Name: "name", Kind: impl.KindScalar},
			{Name: "age", Kind: impl.KindScalar},
		}},
		{Name: "tags", Kind: impl.KindList, Element: &impl.Field{Name: "element", Kind: impl.KindScalar}},
		{Name: "orders", Kind: impl.KindList, Element: &impl.Field{Name: "element", Kind: impl.KindStruct, Fields: []impl.Field{
			{Name: "sku", Kind: impl.KindScalar},
			{Name: "items", Kind: impl.KindList, Element: &impl.Field{Name: "element", Kind: impl.KindScalar}},
		}}},
	}}
}

func declaredPlanner(t *testing.T) *impl.NestedShredPlanner {
	t.Helper()
	p := impl.NewNestedShredPlanner()
	if err := p.Declare(flatSchema()); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	return p
}

func mustPlan(t *testing.T, p *impl.NestedShredPlanner, paths ...string) impl.Projection {
	t.Helper()
	proj, err := p.Plan(paths)
	if err != nil {
		t.Fatalf("Plan(%v) failed: %v", paths, err)
	}
	return proj
}

func scalars(items ...string) []impl.Value {
	out := make([]impl.Value, len(items))
	for i, s := range items {
		out[i] = impl.Value{Kind: impl.ValScalar, Scalar: s}
	}
	return out
}

func eqInts(t *testing.T, label string, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

func eqStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

func eqBools(t *testing.T, label string, got, want []bool) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

func TestDeclareRejectsInvalidSchema(t *testing.T) {
	p := impl.NewNestedShredPlanner()

	if err := p.Declare(impl.Schema{}); !errors.Is(err, impl.ErrNoFields) {
		t.Fatalf("empty schema error = %v, want ErrNoFields", err)
	}
	blank := impl.Schema{Fields: []impl.Field{{Name: " ", Kind: impl.KindScalar}}}
	if err := p.Declare(blank); !errors.Is(err, impl.ErrBlankField) {
		t.Fatalf("blank field error = %v, want ErrBlankField", err)
	}
	dup := impl.Schema{Fields: []impl.Field{
		{Name: "a", Kind: impl.KindScalar},
		{Name: "a", Kind: impl.KindScalar},
	}}
	if err := p.Declare(dup); !errors.Is(err, impl.ErrDuplicateField) {
		t.Fatalf("duplicate field error = %v, want ErrDuplicateField", err)
	}
	emptyStruct := impl.Schema{Fields: []impl.Field{{Name: "s", Kind: impl.KindStruct}}}
	if err := p.Declare(emptyStruct); !errors.Is(err, impl.ErrInvalidFieldKind) {
		t.Fatalf("empty struct error = %v, want ErrInvalidFieldKind", err)
	}
	listNoElement := impl.Schema{Fields: []impl.Field{{Name: "l", Kind: impl.KindList}}}
	if err := p.Declare(listNoElement); !errors.Is(err, impl.ErrMissingElement) {
		t.Fatalf("list without element error = %v, want ErrMissingElement", err)
	}
	if got := p.Stats().Declared; got {
		t.Fatalf("Declared after rejected schemas = true, want false")
	}
}

func TestDeclareRejectsListOfList(t *testing.T) {
	p := impl.NewNestedShredPlanner()
	schema := impl.Schema{Fields: []impl.Field{
		{Name: "grid", Kind: impl.KindList, Element: &impl.Field{
			Name: "element", Kind: impl.KindList,
			Element: &impl.Field{Name: "element", Kind: impl.KindScalar},
		}},
	}}

	if err := p.Declare(schema); !errors.Is(err, impl.ErrUnsupportedShape) {
		t.Fatalf("list of list error = %v, want ErrUnsupportedShape", err)
	}
}

func TestPlanRejectsUnknownPath(t *testing.T) {
	p := declaredPlanner(t)

	if _, err := p.Plan([]string{"missing"}); !errors.Is(err, impl.ErrUnknownPath) {
		t.Fatalf("unknown root error = %v, want ErrUnknownPath", err)
	}
	if _, err := p.Plan([]string{"user.missing"}); !errors.Is(err, impl.ErrUnknownPath) {
		t.Fatalf("unknown child error = %v, want ErrUnknownPath", err)
	}
	if _, err := p.Plan([]string{"user"}); !errors.Is(err, impl.ErrNotScalar) {
		t.Fatalf("struct path error = %v, want ErrNotScalar", err)
	}
	if _, err := p.Plan([]string{"tags"}); err != nil {
		t.Fatalf("list of scalars path failed: %v", err)
	}
}

func TestPlanRejectsMalformedPath(t *testing.T) {
	p := declaredPlanner(t)

	if _, err := p.Plan(nil); !errors.Is(err, impl.ErrNoPaths) {
		t.Fatalf("empty path list error = %v, want ErrNoPaths", err)
	}
	if _, err := p.Plan([]string{""}); !errors.Is(err, impl.ErrMalformedPath) {
		t.Fatalf("blank path error = %v, want ErrMalformedPath", err)
	}
	if _, err := p.Plan([]string{"user..name"}); !errors.Is(err, impl.ErrMalformedPath) {
		t.Fatalf("double dot error = %v, want ErrMalformedPath", err)
	}
	if _, err := p.Plan([]string{"user."}); !errors.Is(err, impl.ErrMalformedPath) {
		t.Fatalf("trailing dot error = %v, want ErrMalformedPath", err)
	}
	if _, err := p.Plan([]string{"user\\"}); !errors.Is(err, impl.ErrMalformedPath) {
		t.Fatalf("trailing escape error = %v, want ErrMalformedPath", err)
	}
	if _, err := p.Plan([]string{"id", "id"}); !errors.Is(err, impl.ErrDuplicatePath) {
		t.Fatalf("duplicate path error = %v, want ErrDuplicatePath", err)
	}
}

func TestDepthReportsNesting(t *testing.T) {
	p := declaredPlanner(t)

	cases := []struct {
		path string
		want int
	}{
		{"id", 1},
		{"user.name", 2},
		{"tags", 1},
		{"orders.sku", 2},
		{"orders.items", 2},
	}
	for _, c := range cases {
		got, err := p.Depth(c.path)
		if err != nil {
			t.Fatalf("Depth(%s) failed: %v", c.path, err)
		}
		if got != c.want {
			t.Fatalf("Depth(%s) = %d, want %d", c.path, got, c.want)
		}
	}
	if _, err := p.Depth("nope"); !errors.Is(err, impl.ErrUnknownPath) {
		t.Fatalf("Depth(nope) error = %v, want ErrUnknownPath", err)
	}
}

func TestColumnsReportsRequestedOrderAndLevels(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "orders.items", "id", "tags")

	metas := p.Columns(proj)
	if len(metas) != 3 {
		t.Fatalf("Columns length = %d, want 3", len(metas))
	}
	if metas[0].Path != "orders.items" || metas[0].MaxRep != 2 || metas[0].MaxDef != 4 {
		t.Fatalf("meta[0] = %+v, want orders.items rep 2 def 4", metas[0])
	}
	if metas[1].Path != "id" || metas[1].MaxRep != 0 || metas[1].MaxDef != 1 {
		t.Fatalf("meta[1] = %+v, want id rep 0 def 1", metas[1])
	}
	if metas[2].Path != "tags" || metas[2].MaxRep != 1 || metas[2].MaxDef != 2 {
		t.Fatalf("meta[2] = %+v, want tags rep 1 def 2", metas[2])
	}

	proj2 := mustPlan(t, p, "tags", "id")
	metas2 := p.Columns(proj2)
	if metas2[0].Path != "tags" || metas2[1].Path != "id" {
		t.Fatalf("second projection order = %+v, want tags then id", metas2)
	}
}

func TestSetLimitsRejectsNonPositiveLimits(t *testing.T) {
	p := impl.NewNestedShredPlanner()

	if err := p.SetLimits(impl.Limits{}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero limits error = %v, want ErrInvalidLimits", err)
	}
	bad := impl.Limits{MaxDepth: 4, MaxRepLevel: 0, MaxPaths: 8}
	if err := p.SetLimits(bad); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero rep limit error = %v, want ErrInvalidLimits", err)
	}
	good := impl.Limits{MaxDepth: 5, MaxRepLevel: 2, MaxPaths: 10}
	if err := p.SetLimits(good); err != nil {
		t.Fatalf("SetLimits(valid) failed: %v", err)
	}
	st := p.Stats()
	if st.MaxDepth != 5 || st.MaxRepLevel != 2 || st.MaxPaths != 10 {
		t.Fatalf("Stats limits = %+v, want depth 5 rep 2 paths 10", st)
	}
}

func TestShredFlatScalarColumn(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "id")
	row := impl.Row{Fields: map[string]impl.Value{
		"id":   {Kind: impl.ValScalar, Scalar: "u1"},
		"name": {Kind: impl.ValScalar, Scalar: "first"},
	}}

	chunk, err := p.Shred(row, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	if len(chunk.Columns) != 1 {
		t.Fatalf("columns = %d, want 1", len(chunk.Columns))
	}
	col := chunk.Columns[0]
	if col.Path != "id" {
		t.Fatalf("column path = %s, want id", col.Path)
	}
	eqInts(t, "Rep", col.Rep, []int{0})
	eqInts(t, "Def", col.Def, []int{1})
	eqStrings(t, "Values", col.Values, []string{"u1"})
	eqBools(t, "Valid", col.Valid, []bool{true})
}

func TestShredNullLeafLowersDefinitionLevel(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "user.name")

	shred := func(row impl.Row) impl.Column {
		t.Helper()
		chunk, err := p.Shred(row, proj)
		if err != nil {
			t.Fatalf("Shred failed: %v", err)
		}
		return chunk.Columns[0]
	}

	missing := shred(impl.Row{Fields: map[string]impl.Value{}})
	eqInts(t, "missing Def", missing.Def, []int{0})
	eqBools(t, "missing Valid", missing.Valid, []bool{false})

	nullUser := shred(impl.Row{Fields: map[string]impl.Value{
		"user": {Kind: impl.ValNull},
	}})
	eqInts(t, "null user Def", nullUser.Def, []int{0})

	nullLeaf := shred(impl.Row{Fields: map[string]impl.Value{
		"user": {Kind: impl.ValStruct, Fields: map[string]impl.Value{
			"name": {Kind: impl.ValNull},
			"age":  {Kind: impl.ValScalar, Scalar: "30"},
		}},
	}})
	eqInts(t, "null leaf Def", nullLeaf.Def, []int{1})
	eqBools(t, "null leaf Valid", nullLeaf.Valid, []bool{false})

	present := shred(impl.Row{Fields: map[string]impl.Value{
		"user": {Kind: impl.ValStruct, Fields: map[string]impl.Value{
			"name": {Kind: impl.ValScalar, Scalar: "amy"},
		}},
	}})
	eqInts(t, "present Def", present.Def, []int{2})
	eqStrings(t, "present Values", present.Values, []string{"amy"})
}

func TestShredListProducesRepetitionLevels(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "tags")

	chunk, err := p.Shred(impl.Row{Fields: map[string]impl.Value{
		"tags": {Kind: impl.ValList, List: scalars("a", "b", "c")},
	}}, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	col := chunk.Columns[0]
	eqInts(t, "Rep", col.Rep, []int{0, 1, 1})
	eqInts(t, "Def", col.Def, []int{2, 2, 2})
	eqStrings(t, "Values", col.Values, []string{"a", "b", "c"})
	eqBools(t, "Valid", col.Valid, []bool{true, true, true})

	nullList, err := p.Shred(impl.Row{Fields: map[string]impl.Value{
		"tags": {Kind: impl.ValNull},
	}}, proj)
	if err != nil {
		t.Fatalf("Shred(null list) failed: %v", err)
	}
	eqInts(t, "null list Def", nullList.Columns[0].Def, []int{0})
	eqBools(t, "null list Valid", nullList.Columns[0].Valid, []bool{false})
}

func TestShredNestedListsUseTwoRepetitionDepths(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "orders.items")

	row := impl.Row{Fields: map[string]impl.Value{
		"orders": {Kind: impl.ValList, List: []impl.Value{
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"items": {Kind: impl.ValList, List: scalars("x", "y")},
			}},
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"items": {Kind: impl.ValList, List: scalars("z")},
			}},
		}},
	}}
	chunk, err := p.Shred(row, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	col := chunk.Columns[0]
	eqInts(t, "Rep", col.Rep, []int{0, 2, 1})
	eqInts(t, "Def", col.Def, []int{4, 4, 4})
	eqStrings(t, "Values", col.Values, []string{"x", "y", "z"})
}

func TestShredMissingParentEmitsSingleEntry(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "orders.sku")

	chunk, err := p.Shred(impl.Row{Fields: map[string]impl.Value{}}, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	col := chunk.Columns[0]
	eqInts(t, "Rep", col.Rep, []int{0})
	eqInts(t, "Def", col.Def, []int{0})
	eqBools(t, "Valid", col.Valid, []bool{false})

	nullSku, err := p.Shred(impl.Row{Fields: map[string]impl.Value{
		"orders": {Kind: impl.ValList, List: []impl.Value{
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"sku": {Kind: impl.ValNull},
			}},
		}},
	}}, proj)
	if err != nil {
		t.Fatalf("Shred(null sku) failed: %v", err)
	}
	eqInts(t, "null sku Def", nullSku.Columns[0].Def, []int{2})
}

func TestAssembleRoundTripFlatRow(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "id", "user.name", "tags")
	row := impl.Row{Fields: map[string]impl.Value{
		"id":   {Kind: impl.ValScalar, Scalar: "u1"},
		"name": {Kind: impl.ValScalar, Scalar: "ignored"},
		"user": {Kind: impl.ValStruct, Fields: map[string]impl.Value{
			"name": {Kind: impl.ValScalar, Scalar: "amy"},
			"age":  {Kind: impl.ValScalar, Scalar: "30"},
		}},
		"tags": {Kind: impl.ValList, List: scalars("a", "b")},
	}}

	chunk, err := p.Shred(row, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	back, err := p.Assemble([]impl.Chunk{chunk}, proj)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	id, ok := back.Fields["id"]
	if !ok || id.Kind != impl.ValScalar || id.Scalar != "u1" {
		t.Fatalf("rebuilt id = %+v ok=%v, want u1", id, ok)
	}
	user, ok := back.Fields["user"]
	if !ok || user.Kind != impl.ValStruct {
		t.Fatalf("rebuilt user = %+v ok=%v, want struct", user, ok)
	}
	name := user.Fields["name"]
	if name.Scalar != "amy" {
		t.Fatalf("rebuilt user.name = %+v, want amy", name)
	}
	if _, ok := user.Fields["age"]; ok {
		t.Fatalf("unprojected sibling age leaked into the rebuilt row")
	}
	tags, ok := back.Fields["tags"]
	if !ok || tags.Kind != impl.ValList || len(tags.List) != 2 || tags.List[1].Scalar != "b" {
		t.Fatalf("rebuilt tags = %+v, want [a b]", tags)
	}
}

func TestAssembleRoundTripNestedRow(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "orders.sku", "orders.items")

	row := impl.Row{Fields: map[string]impl.Value{
		"orders": {Kind: impl.ValList, List: []impl.Value{
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"sku":   {Kind: impl.ValScalar, Scalar: "s1"},
				"items": {Kind: impl.ValList, List: scalars("a", "b")},
			}},
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"sku":   {Kind: impl.ValScalar, Scalar: "s2"},
				"items": {Kind: impl.ValList, List: scalars("c")},
			}},
		}},
	}}

	chunk, err := p.Shred(row, proj)
	if err != nil {
		t.Fatalf("Shred failed: %v", err)
	}
	if len(chunk.Columns) != 2 {
		t.Fatalf("columns = %d, want 2", len(chunk.Columns))
	}
	back, err := p.Assemble([]impl.Chunk{chunk}, proj)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	orders, ok := back.Fields["orders"]
	if !ok || orders.Kind != impl.ValList || len(orders.List) != 2 {
		t.Fatalf("rebuilt orders = %+v, want two elements", orders)
	}
	first := orders.List[0]
	if first.Kind != impl.ValStruct || first.Fields["sku"].Scalar != "s1" {
		t.Fatalf("first order = %+v, want sku s1", first)
	}
	items := first.Fields["items"]
	if items.Kind != impl.ValList || len(items.List) != 2 || items.List[1].Scalar != "b" {
		t.Fatalf("first order items = %+v, want [a b]", items)
	}
	second := orders.List[1]
	if second.Fields["sku"].Scalar != "s2" || len(second.Fields["items"].List) != 1 {
		t.Fatalf("second order = %+v, want sku s2 with one item", second)
	}
}

func TestSnapshotRestoreRoundTripAndRejectsCorruption(t *testing.T) {
	p := declaredPlanner(t)
	proj := mustPlan(t, p, "orders.items")
	row := impl.Row{Fields: map[string]impl.Value{
		"orders": {Kind: impl.ValList, List: []impl.Value{
			{Kind: impl.ValStruct, Fields: map[string]impl.Value{
				"items": {Kind: impl.ValList, List: scalars("x")},
			}},
		}},
	}}
	before, err := p.Shred(row, proj)
	if err != nil {
		t.Fatalf("Shred before snapshot failed: %v", err)
	}

	payload, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewNestedShredPlanner()
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !restored.Stats().Declared {
		t.Fatalf("restored planner is not declared")
	}
	restoredProj := mustPlan(t, restored, "orders.items")
	after, err := restored.Shred(row, restoredProj)
	if err != nil {
		t.Fatalf("Shred after restore failed: %v", err)
	}
	eqInts(t, "restored Rep", after.Columns[0].Rep, before.Columns[0].Rep)
	eqInts(t, "restored Def", after.Columns[0].Def, before.Columns[0].Def)
	eqStrings(t, "restored Values", after.Columns[0].Values, before.Columns[0].Values)

	if err := restored.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if !restored.Stats().Declared {
		t.Fatalf("rejected restore dropped the live schema")
	}
}
