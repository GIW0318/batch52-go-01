package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-safety-vuln2-03"
)

func baseLimits() impl.Limits {
	return impl.Limits{
		MaxDepth:      10,
		MaxCost:       10000,
		MaxFields:     100,
		MaxAliases:    100,
		MaxFragments:  10,
		MaxQueryBytes: 4096,
	}
}

func newAuditor(t *testing.T, limits impl.Limits) *impl.GraphqlDepthAuditor {
	t.Helper()
	a, err := impl.NewGraphqlDepthAuditor(limits)
	if err != nil {
		t.Fatalf("NewGraphqlDepthAuditor(%+v) failed: %v", limits, err)
	}
	return a
}

func mustParse(t *testing.T, a *impl.GraphqlDepthAuditor, query string) impl.Document {
	t.Helper()
	doc, err := a.Parse(query, nil)
	if err != nil {
		t.Fatalf("Parse(%q) failed: %v", query, err)
	}
	return doc
}

func findingAt(findings []impl.Finding, path string) (impl.Finding, bool) {
	for _, f := range findings {
		if f.Path == path {
			return f, true
		}
	}
	return impl.Finding{}, false
}

func TestNewAuditorRejectsInvalidLimits(t *testing.T) {
	if _, err := impl.NewGraphqlDepthAuditor(impl.Limits{MaxDepth: 0, MaxCost: 100}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("MaxDepth=0 error = %v, want ErrInvalidLimits", err)
	}
	if _, err := impl.NewGraphqlDepthAuditor(impl.Limits{MaxDepth: 10, MaxCost: 100, MaxQueryBytes: -1}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("MaxQueryBytes=-1 error = %v, want ErrInvalidLimits", err)
	}
}

func TestParseRejectsEmptyQuery(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if _, err := a.Parse("   ", nil); !errors.Is(err, impl.ErrInvalidQuery) {
		t.Fatalf("empty query error = %v, want ErrInvalidQuery", err)
	}
	if _, err := a.Parse("query { user {", nil); !errors.Is(err, impl.ErrInvalidQuery) {
		t.Fatalf("unbalanced query error = %v, want ErrInvalidQuery", err)
	}
}

func TestDepthCountsNestedSelections(t *testing.T) {
	a := newAuditor(t, baseLimits())
	doc := mustParse(t, a, "query { user { profile { name } } }")
	depth, err := a.Depth(doc)
	if err != nil {
		t.Fatalf("Depth failed: %v", err)
	}
	if depth != 3 {
		t.Fatalf("Depth = %d, want 3", depth)
	}
}

func TestDepthIncludesInlineFragmentLevel(t *testing.T) {
	a := newAuditor(t, baseLimits())
	doc := mustParse(t, a, "query { user { ... on Admin { role } } }")
	depth, err := a.Depth(doc)
	if err != nil {
		t.Fatalf("Depth failed: %v", err)
	}
	if depth != 2 {
		t.Fatalf("Depth = %d, want 2 because the inline fragment inherits its parent level", depth)
	}
}

func TestAliasesCountSeparately(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if err := a.DefineField(impl.FieldSpec{Path: "users", Weight: 1, List: true, PageSize: 10}); err != nil {
		t.Fatalf("DefineField(users) failed: %v", err)
	}
	if err := a.DefineField(impl.FieldSpec{Path: "users.id", Weight: 2}); err != nil {
		t.Fatalf("DefineField(users.id) failed: %v", err)
	}
	doc := mustParse(t, a, "query { a: users { id } b: users { id } }")
	cost, err := a.Complexity(doc, baseLimits())
	if err != nil {
		t.Fatalf("Complexity failed: %v", err)
	}
	if cost.Total != 80 {
		t.Fatalf("Cost.Total = %d, want 80 with both aliases counted", cost.Total)
	}
	if cost.Fields != 4 {
		t.Fatalf("Cost.Fields = %d, want 4 field occurrences", cost.Fields)
	}
	if cost.Aliases != 2 {
		t.Fatalf("Cost.Aliases = %d, want 2", cost.Aliases)
	}
}

func TestComplexityAppliesFieldWeight(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if err := a.DefineField(impl.FieldSpec{Path: "user", Weight: 3}); err != nil {
		t.Fatalf("DefineField(user) failed: %v", err)
	}
	if err := a.DefineField(impl.FieldSpec{Path: "user.name", Weight: 5}); err != nil {
		t.Fatalf("DefineField(user.name) failed: %v", err)
	}
	doc := mustParse(t, a, "query { user { name } }")
	cost, err := a.Complexity(doc, baseLimits())
	if err != nil {
		t.Fatalf("Complexity failed: %v", err)
	}
	if cost.Total != 11 {
		t.Fatalf("Cost.Total = %d, want 3*(1+1) + 5 = 11", cost.Total)
	}
}

func TestComplexityAmplifiesListPageSize(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if err := a.DefineField(impl.FieldSpec{Path: "users", Weight: 1, List: true, PageSize: 10}); err != nil {
		t.Fatalf("DefineField(users) failed: %v", err)
	}
	if err := a.DefineField(impl.FieldSpec{Path: "users.id", Weight: 2}); err != nil {
		t.Fatalf("DefineField(users.id) failed: %v", err)
	}
	doc := mustParse(t, a, "query { users { id } }")
	cost, err := a.Complexity(doc, baseLimits())
	if err != nil {
		t.Fatalf("Complexity failed: %v", err)
	}
	if cost.Total != 40 {
		t.Fatalf("Cost.Total = %d, want page size 10 applied to both fields = 40", cost.Total)
	}
	if cost.Path != "users.id" {
		t.Fatalf("Cost.Path = %q, want users.id", cost.Path)
	}
}

func TestAuditRejectsOverDepthBudget(t *testing.T) {
	limits := baseLimits()
	limits.MaxDepth = 2
	a := newAuditor(t, limits)
	verdict, err := a.Audit("query { user { profile { name } } }", nil)
	if !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("Audit error = %v, want ErrBudgetExceeded", err)
	}
	if verdict.Allowed {
		t.Fatal("Verdict.Allowed = true for an over depth query")
	}
	if verdict.Reason != impl.ReasonDepth {
		t.Fatalf("Verdict.Reason = %q, want %q", verdict.Reason, impl.ReasonDepth)
	}
	if verdict.Path != "user.profile.name" {
		t.Fatalf("Verdict.Path = %q, want user.profile.name", verdict.Path)
	}
	if verdict.Depth != 3 {
		t.Fatalf("Verdict.Depth = %d, want 3", verdict.Depth)
	}
}

func TestMissingVariableWithoutDefaultFails(t *testing.T) {
	a := newAuditor(t, baseLimits())
	query := "query Q($n: Int!) { users(first: $n) { id } }"
	if _, err := a.Parse(query, nil); !errors.Is(err, impl.ErrMissingVariable) {
		t.Fatalf("Parse without $n error = %v, want ErrMissingVariable", err)
	}
	doc, err := a.Parse(query, map[string]any{"n": 5})
	if err != nil {
		t.Fatalf("Parse with $n failed: %v", err)
	}
	if _, err := a.Depth(doc); err != nil {
		t.Fatalf("Depth failed: %v", err)
	}
}

func TestQueryByteLimitEnforced(t *testing.T) {
	limits := baseLimits()
	limits.MaxQueryBytes = 20
	a := newAuditor(t, limits)
	if _, err := a.Parse("query { user { profile { name } } }", nil); !errors.Is(err, impl.ErrQueryTooLarge) {
		t.Fatalf("oversized query error = %v, want ErrQueryTooLarge", err)
	}
}

func TestFragmentCountLimitEnforced(t *testing.T) {
	limits := baseLimits()
	limits.MaxFragments = 1
	a := newAuditor(t, limits)
	query := "query { user { ...F1 } } fragment F1 on User { name } fragment F2 on User { email }"
	if _, err := a.Audit(query, nil); !errors.Is(err, impl.ErrTooManyFragments) {
		t.Fatalf("two fragments error = %v, want ErrTooManyFragments", err)
	}
}

func TestAuditCachesIdenticalQueries(t *testing.T) {
	a := newAuditor(t, baseLimits())
	query := "query { user { profile { name } } }"
	first, err := a.Audit(query, nil)
	if err != nil {
		t.Fatalf("first Audit failed: %v", err)
	}
	if first.Cached {
		t.Fatal("first Audit reported Cached=true")
	}
	second, err := a.Audit(query, nil)
	if err != nil {
		t.Fatalf("second Audit failed: %v", err)
	}
	if !second.Cached {
		t.Fatal("second Audit reported Cached=false, want a cache hit")
	}
	stats, err := a.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Entries != 1 || stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("Stats = %+v, want entries 1 hits 1 misses 1", stats)
	}
}

func TestAuditCacheDistinguishesVariableValues(t *testing.T) {
	a := newAuditor(t, baseLimits())
	query := "query Q($n: Int!) { users(first: $n) { id } }"
	if _, err := a.Audit(query, map[string]any{"n": 5}); err != nil {
		t.Fatalf("Audit with n=5 failed: %v", err)
	}
	other, err := a.Audit(query, map[string]any{"n": 7})
	if err != nil {
		t.Fatalf("Audit with n=7 failed: %v", err)
	}
	if other.Cached {
		t.Fatal("Audit with a different variable value reused the cache entry")
	}
	stats, err := a.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Hits != 0 || stats.Misses != 2 {
		t.Fatalf("Stats = %+v, want hits 0 misses 2", stats)
	}
}

func TestExplainReturnsDeepestPath(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if err := a.DefineField(impl.FieldSpec{Path: "user", Weight: 3}); err != nil {
		t.Fatalf("DefineField(user) failed: %v", err)
	}
	if err := a.DefineField(impl.FieldSpec{Path: "user.name", Weight: 5}); err != nil {
		t.Fatalf("DefineField(user.name) failed: %v", err)
	}
	findings, err := a.Explain("query { user { name } }")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("Explain returned %d findings, want 2", len(findings))
	}
	parent, ok := findingAt(findings, "user")
	if !ok || parent.Weight != 3 || parent.Kind != impl.FindingField {
		t.Fatalf("finding for user = %+v, want weight 3 and kind field", parent)
	}
	leaf, ok := findingAt(findings, "user.name")
	if !ok || leaf.Weight != 5 {
		t.Fatalf("finding for user.name = %+v, want weight 5", leaf)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newAuditor(t, baseLimits())
	if err := a.DefineField(impl.FieldSpec{Path: "user", Weight: 3}); err != nil {
		t.Fatalf("DefineField(user) failed: %v", err)
	}
	query := "query { user { name } }"
	if _, err := a.Audit(query, nil); err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAuditor(t, baseLimits())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats, err := restored.Stats()
	if err != nil {
		t.Fatalf("Stats after restore failed: %v", err)
	}
	if stats.Entries != 1 {
		t.Fatalf("restored cache entries = %d, want 1", stats.Entries)
	}
	verdict, err := restored.Audit(query, nil)
	if err != nil {
		t.Fatalf("Audit after restore failed: %v", err)
	}
	if !verdict.Cached {
		t.Fatal("Audit after restore missed the restored cache entry")
	}
	deep, err := restored.Explain("query { user { name } }")
	if err != nil {
		t.Fatalf("Explain after restore failed: %v", err)
	}
	if leaf, ok := findingAt(deep, "user.name"); !ok || leaf.Weight != 1 {
		t.Fatalf("restored field table lost the default weight for user.name: %+v", leaf)
	}
}
