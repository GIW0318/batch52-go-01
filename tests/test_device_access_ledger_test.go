package task

import (
	"errors"
	"slices"
	"sync"
	"testing"

	impl "gsb/batch52-go-sys-virt-03"
)

func ledgerConfig() impl.Config {
	return impl.Config{MaxRulesPerScope: 4, MaxScopes: 4}
}

func scopeFixture(t *testing.T) (*impl.DeviceAccessLedger, string) {
	t.Helper()
	l := impl.NewDeviceAccessLedger(ledgerConfig())
	if err := l.CreateScope("workload"); err != nil {
		t.Fatalf("CreateScope(workload) failed: %v", err)
	}
	return l, "workload"
}

func mustAddRule(t *testing.T, l *impl.DeviceAccessLedger, scope string, r impl.Rule) {
	t.Helper()
	if err := l.AddRule(scope, r); err != nil {
		t.Fatalf("AddRule(%s, %s) failed: %v", scope, r.ID, err)
	}
}

func TestNewLedgerHasRootScopeWithDenyDefault(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())

	st := l.Stats()
	if st.Scopes != 1 || st.Rules != 0 || st.Checks != 0 {
		t.Fatalf("fresh Stats() = %+v, want one scope and zero counters", st)
	}
	v, err := l.Check(impl.RootScope, impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 3})
	if err != nil {
		t.Fatalf("Check(root) failed: %v", err)
	}
	if v.Allowed || !v.Default || v.Action != impl.ActionDeny || v.RuleID != "" {
		t.Fatalf("default verdict = %+v, want denied by default rule", v)
	}
	st = l.Stats()
	if st.Checks != 1 || st.Denied != 1 || st.Allowed != 0 {
		t.Fatalf("Stats after one check = %+v, want 1 check and 1 denial", st)
	}
}

func TestCreateScopeValidatesNameDuplicateAndLimit(t *testing.T) {
	l := impl.NewDeviceAccessLedger(impl.Config{MaxRulesPerScope: 4, MaxScopes: 2})

	if err := l.CreateScope("s1"); err != nil {
		t.Fatalf("CreateScope(s1) failed: %v", err)
	}
	if err := l.CreateScope("s1"); !errors.Is(err, impl.ErrScopeExists) {
		t.Fatalf("duplicate scope error = %v, want ErrScopeExists", err)
	}
	for _, bad := range []string{"", "bad scope"} {
		if err := l.CreateScope(bad); !errors.Is(err, impl.ErrInvalidScope) {
			t.Fatalf("CreateScope(%q) error = %v, want ErrInvalidScope", bad, err)
		}
	}
	if err := l.CreateScope("s2"); !errors.Is(err, impl.ErrScopeLimit) {
		t.Fatalf("over-limit scope error = %v, want ErrScopeLimit", err)
	}
	if got := l.Stats().Scopes; got != 2 {
		t.Fatalf("Stats().Scopes = %d, want 2", got)
	}
}

func TestAddRuleKeepsDeclarationOrder(t *testing.T) {
	l, scope := scopeFixture(t)

	mustAddRule(t, l, scope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})
	mustAddRule(t, l, scope, impl.Rule{ID: "r2", Type: impl.DeviceBlock, Major: "8", Minor: "0", Action: impl.ActionDeny})
	rules := l.Rules(scope)
	if len(rules) != 2 || rules[0].ID != "r1" || rules[1].ID != "r2" {
		t.Fatalf("Rules(%s) = %+v, want r1 then r2", scope, rules)
	}
	mustAddRule(t, l, scope, impl.Rule{ID: "r3", Type: impl.DeviceChar, Major: "2", Minor: "2", Action: impl.ActionAllow})
	rules = l.Rules(scope)
	if len(rules) != 3 || rules[2].ID != "r3" {
		t.Fatalf("Rules after third add = %+v, want r3 last", rules)
	}
	if got := l.Stats().Rules; got != 3 {
		t.Fatalf("Stats().Rules = %d, want 3", got)
	}
}

func TestValidateRejectsMalformedRules(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())

	invalid := []impl.Rule{
		{ID: "", Type: impl.DeviceChar, Major: "1", Minor: "0", Action: impl.ActionAllow},
		{ID: "r", Type: "fifo", Major: "1", Minor: "0", Action: impl.ActionAllow},
		{ID: "r", Type: impl.DeviceChar, Major: "x", Minor: "0", Action: impl.ActionAllow},
		{ID: "r", Type: impl.DeviceChar, Major: "1", Minor: "-1", Action: impl.ActionAllow},
		{ID: "r", Type: impl.DeviceChar, Major: "1", Minor: "0", Action: "log"},
		{ID: "r", Type: impl.DeviceChar, Major: "", Minor: "0", Action: impl.ActionAllow},
	}
	for i, rule := range invalid {
		if err := l.Validate(rule); !errors.Is(err, impl.ErrInvalidRule) {
			t.Fatalf("Validate(invalid %d) error = %v, want ErrInvalidRule", i, err)
		}
	}
	valid := impl.Rule{ID: "r", Type: impl.DeviceChar, Major: impl.Wildcard, Minor: "3", Action: impl.ActionAllow}
	if err := l.Validate(valid); err != nil {
		t.Fatalf("Validate(valid) failed: %v", err)
	}
	if err := l.AddRule(impl.RootScope, invalid[1]); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("AddRule invalid error = %v, want ErrInvalidRule", err)
	}
	if got := l.Stats().Rules; got != 0 {
		t.Fatalf("Stats().Rules after rejected add = %d, want 0", got)
	}
}

func TestAddRuleRejectsDuplicateIDBeforeLimit(t *testing.T) {
	l := impl.NewDeviceAccessLedger(impl.Config{MaxRulesPerScope: 2, MaxScopes: 4})
	if err := l.CreateScope("s"); err != nil {
		t.Fatalf("CreateScope(s) failed: %v", err)
	}
	mustAddRule(t, l, "s", impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "0", Action: impl.ActionAllow})
	mustAddRule(t, l, "s", impl.Rule{ID: "r2", Type: impl.DeviceChar, Major: "1", Minor: "1", Action: impl.ActionAllow})

	if err := l.AddRule("s", impl.Rule{ID: "r2", Type: impl.DeviceChar, Major: "1", Minor: "2", Action: impl.ActionAllow}); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate rule error = %v, want ErrRuleExists", err)
	}
	if err := l.AddRule("s", impl.Rule{ID: "r3", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow}); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("over-limit rule error = %v, want ErrRuleLimit", err)
	}
	if got := l.Stats().Rules; got != 2 {
		t.Fatalf("Stats().Rules = %d, want 2", got)
	}
}

func TestRemoveRuleShiftsWithoutReorder(t *testing.T) {
	l, scope := scopeFixture(t)
	mustAddRule(t, l, scope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "1", Action: impl.ActionAllow})
	mustAddRule(t, l, scope, impl.Rule{ID: "r2", Type: impl.DeviceChar, Major: "1", Minor: "2", Action: impl.ActionDeny})
	mustAddRule(t, l, scope, impl.Rule{ID: "r3", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})

	if err := l.RemoveRule(scope, "r2"); err != nil {
		t.Fatalf("RemoveRule(r2) failed: %v", err)
	}
	rules := l.Rules(scope)
	if len(rules) != 2 || rules[0].ID != "r1" || rules[1].ID != "r3" {
		t.Fatalf("Rules after removal = %+v, want r1 then r3", rules)
	}
	m, ok := l.Explain(scope, impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 3})
	if !ok || m.Rule.ID != "r3" || m.Index != 1 {
		t.Fatalf("Explain(/dev/char/1:3) = %+v, %v; want r3 at index 1", m, ok)
	}
	if err := l.RemoveRule(scope, "r2"); !errors.Is(err, impl.ErrRuleNotFound) {
		t.Fatalf("second RemoveRule error = %v, want ErrRuleNotFound", err)
	}
	if err := l.RemoveRule("missing", "r1"); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("RemoveRule in missing scope error = %v, want ErrScopeNotFound", err)
	}
}

func TestCheckMatchesWildcardMajor(t *testing.T) {
	l, scope := scopeFixture(t)
	mustAddRule(t, l, scope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: impl.Wildcard, Minor: "3", Action: impl.ActionAllow})

	v, err := l.Check(scope, impl.Device{Type: impl.DeviceChar, Major: 5, Minor: 3})
	if err != nil {
		t.Fatalf("Check wildcard rule failed: %v", err)
	}
	if !v.Allowed || v.Action != impl.ActionAllow || v.RuleID != "r1" || v.Scope != scope || v.Default || v.Inherited {
		t.Fatalf("wildcard verdict = %+v, want allow via r1 in scope", v)
	}
	v, err = l.Check(scope, impl.Device{Type: impl.DeviceChar, Major: 5, Minor: 4})
	if err != nil {
		t.Fatalf("Check non-matching minor failed: %v", err)
	}
	if v.Allowed || !v.Default || v.RuleID != "" {
		t.Fatalf("minor mismatch verdict = %+v, want default deny", v)
	}
	v, err = l.Check(scope, impl.Device{Type: impl.DeviceBlock, Major: 5, Minor: 3})
	if err != nil {
		t.Fatalf("Check type mismatch failed: %v", err)
	}
	if v.Allowed || !v.Default {
		t.Fatalf("type mismatch verdict = %+v, want default deny", v)
	}
}

func TestCheckReportsAllowAndDenyRules(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())
	mustAddRule(t, l, impl.RootScope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})
	mustAddRule(t, l, impl.RootScope, impl.Rule{ID: "r2", Type: impl.DeviceBlock, Major: "8", Minor: "0", Action: impl.ActionDeny})

	v, err := l.Check(impl.RootScope, impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 3})
	if err != nil {
		t.Fatalf("Check(char 1:3) failed: %v", err)
	}
	if !v.Allowed || v.RuleID != "r1" || v.Action != impl.ActionAllow || v.Default {
		t.Fatalf("char 1:3 verdict = %+v, want allow via r1", v)
	}
	v, err = l.Check(impl.RootScope, impl.Device{Type: impl.DeviceBlock, Major: 8, Minor: 0})
	if err != nil {
		t.Fatalf("Check(block 8:0) failed: %v", err)
	}
	if v.Allowed || v.RuleID != "r2" || v.Action != impl.ActionDeny || v.Default {
		t.Fatalf("block 8:0 verdict = %+v, want deny via r2", v)
	}
	v, err = l.Check(impl.RootScope, impl.Device{Type: impl.DeviceBlock, Major: 8, Minor: 1})
	if err != nil {
		t.Fatalf("Check(block 8:1) failed: %v", err)
	}
	if v.Allowed || !v.Default || v.RuleID != "" {
		t.Fatalf("block 8:1 verdict = %+v, want default deny", v)
	}
}

func TestCheckRejectsMissingScopeAndInvalidDevice(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())

	if _, err := l.Check("missing", impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 0}); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("Check missing scope error = %v, want ErrScopeNotFound", err)
	}
	if got := l.Rules("missing"); len(got) != 0 {
		t.Fatalf("Rules(missing) = %+v, want empty", got)
	}
	if _, ok := l.Explain("missing", impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 0}); ok {
		t.Fatal("Explain(missing) reported a match")
	}
	badDevices := []impl.Device{
		{Type: "fifo", Major: 1, Minor: 0},
		{Type: impl.DeviceChar, Major: -1, Minor: 0},
		{Type: impl.DeviceChar, Major: 1, Minor: -1},
	}
	for i, dev := range badDevices {
		if _, err := l.Check(impl.RootScope, dev); !errors.Is(err, impl.ErrInvalidDevice) {
			t.Fatalf("Check(invalid device %d) error = %v, want ErrInvalidDevice", i, err)
		}
	}
}

func TestSetDefaultChangesUnmatchedVerdict(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())

	v, err := l.Check(impl.RootScope, impl.Device{Type: impl.DeviceChar, Major: 4, Minor: 4})
	if err != nil {
		t.Fatalf("initial Check failed: %v", err)
	}
	if v.Allowed || !v.Default || v.Action != impl.ActionDeny {
		t.Fatalf("initial default verdict = %+v, want deny", v)
	}
	if err := l.SetDefault(impl.RootScope, impl.ActionAllow); err != nil {
		t.Fatalf("SetDefault(allow) failed: %v", err)
	}
	v, err = l.Check(impl.RootScope, impl.Device{Type: impl.DeviceChar, Major: 4, Minor: 4})
	if err != nil {
		t.Fatalf("Check after SetDefault failed: %v", err)
	}
	if !v.Allowed || !v.Default || v.Action != impl.ActionAllow {
		t.Fatalf("default verdict after SetDefault = %+v, want allow", v)
	}
	if err := l.SetDefault(impl.RootScope, "log"); !errors.Is(err, impl.ErrInvalidAction) {
		t.Fatalf("invalid default action error = %v, want ErrInvalidAction", err)
	}
	if err := l.SetDefault("missing", impl.ActionAllow); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("SetDefault missing scope error = %v, want ErrScopeNotFound", err)
	}
	v, err = l.Check(impl.RootScope, impl.Device{Type: impl.DeviceChar, Major: 4, Minor: 4})
	if err != nil || !v.Allowed {
		t.Fatalf("verdict after rejected SetDefault = %+v, %v; want still allow", v, err)
	}
}

func TestInheritRejectsCyclesAndDuplicates(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())
	for _, name := range []string{"a", "b", "c"} {
		if err := l.CreateScope(name); err != nil {
			t.Fatalf("CreateScope(%s) failed: %v", name, err)
		}
	}

	if err := l.Inherit("a", "b"); err != nil {
		t.Fatalf("Inherit(a, b) failed: %v", err)
	}
	if err := l.Inherit("a", "b"); !errors.Is(err, impl.ErrAlreadyInherited) {
		t.Fatalf("second Inherit error = %v, want ErrAlreadyInherited", err)
	}
	if err := l.Inherit("b", "a"); !errors.Is(err, impl.ErrInheritCycle) {
		t.Fatalf("reverse Inherit error = %v, want ErrInheritCycle", err)
	}
	if err := l.Inherit("a", "a"); !errors.Is(err, impl.ErrInheritCycle) {
		t.Fatalf("self Inherit error = %v, want ErrInheritCycle", err)
	}
	if err := l.Inherit("a", "missing"); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("Inherit to missing child error = %v, want ErrScopeNotFound", err)
	}
	if err := l.Inherit("missing", "a"); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("Inherit from missing parent error = %v, want ErrScopeNotFound", err)
	}
}

func TestStatsCountsChecksAndRules(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())
	mustAddRule(t, l, impl.RootScope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})
	mustAddRule(t, l, impl.RootScope, impl.Rule{ID: "r2", Type: impl.DeviceBlock, Major: "8", Minor: "0", Action: impl.ActionDeny})

	checks := []impl.Device{
		{Type: impl.DeviceChar, Major: 1, Minor: 3},
		{Type: impl.DeviceChar, Major: 2, Minor: 2},
		{Type: impl.DeviceBlock, Major: 8, Minor: 0},
		{Type: impl.DeviceBlock, Major: 8, Minor: 1},
	}
	for _, dev := range checks {
		if _, err := l.Check(impl.RootScope, dev); err != nil {
			t.Fatalf("Check(%+v) failed: %v", dev, err)
		}
	}
	st := l.Stats()
	if st.Scopes != 1 || st.Rules != 2 || st.Checks != 4 || st.Allowed != 1 || st.Denied != 3 {
		t.Fatalf("Stats() = %+v, want 1 scope, 2 rules, 4 checks, 1 allow, 3 deny", st)
	}
}

func TestSnapshotRestorePreservesRulesAndDefaults(t *testing.T) {
	l := impl.NewDeviceAccessLedger(ledgerConfig())
	if err := l.CreateScope("child"); err != nil {
		t.Fatalf("CreateScope(child) failed: %v", err)
	}
	mustAddRule(t, l, impl.RootScope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})
	mustAddRule(t, l, "child", impl.Rule{ID: "c1", Type: impl.DeviceBlock, Major: "8", Minor: "0", Action: impl.ActionAllow})
	if err := l.SetDefault("child", impl.ActionAllow); err != nil {
		t.Fatalf("SetDefault(child) failed: %v", err)
	}
	if err := l.Inherit(impl.RootScope, "child"); err != nil {
		t.Fatalf("Inherit(root, child) failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewDeviceAccessLedger(ledgerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if rules := restored.Rules(impl.RootScope); len(rules) != 1 || rules[0].ID != "r1" {
		t.Fatalf("restored root rules = %+v, want r1", rules)
	}
	if rules := restored.Rules("child"); len(rules) != 1 || rules[0].ID != "c1" {
		t.Fatalf("restored child rules = %+v, want c1", rules)
	}
	v, err := restored.Check("child", impl.Device{Type: impl.DeviceBlock, Major: 8, Minor: 0})
	if err != nil {
		t.Fatalf("restored Check(child) failed: %v", err)
	}
	if !v.Allowed || v.RuleID != "c1" {
		t.Fatalf("restored child verdict = %+v, want allow via c1", v)
	}
	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if rules := restored.Rules(impl.RootScope); len(rules) != 1 {
		t.Fatalf("rejected Restore damaged root rules: %+v", rules)
	}
}

func TestConcurrentAddSameRuleHasSingleWinner(t *testing.T) {
	l, scope := scopeFixture(t)

	const workers = 8
	rule := impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow}
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	duplicates := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := l.AddRule(scope, rule)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrRuleExists):
				duplicates++
			}
		}()
	}
	wg.Wait()

	if winners != 1 || duplicates != workers-1 {
		t.Fatalf("concurrent AddRule winners=%d duplicates=%d, want 1 and %d", winners, duplicates, workers-1)
	}
	if got := l.Stats().Rules; got != 1 {
		t.Fatalf("Stats().Rules after concurrent adds = %d, want 1", got)
	}
}

func TestExplainReturnsMatchedRuleAndIndex(t *testing.T) {
	l, scope := scopeFixture(t)
	mustAddRule(t, l, scope, impl.Rule{ID: "r1", Type: impl.DeviceChar, Major: "1", Minor: "3", Action: impl.ActionAllow})
	mustAddRule(t, l, scope, impl.Rule{ID: "r2", Type: impl.DeviceBlock, Major: "8", Minor: "0", Action: impl.ActionDeny})

	m, ok := l.Explain(scope, impl.Device{Type: impl.DeviceChar, Major: 1, Minor: 3})
	if !ok || m.Rule.ID != "r1" || m.Scope != scope || m.Index != 0 || m.Inherited {
		t.Fatalf("Explain(char 1:3) = %+v, %v; want r1 at index 0", m, ok)
	}
	m, ok = l.Explain(scope, impl.Device{Type: impl.DeviceBlock, Major: 8, Minor: 0})
	if !ok || m.Rule.ID != "r2" || m.Index != 1 {
		t.Fatalf("Explain(block 8:0) = %+v, %v; want r2 at index 1", m, ok)
	}
	if _, ok := l.Explain(scope, impl.Device{Type: impl.DeviceChar, Major: 2, Minor: 2}); ok {
		t.Fatal("Explain reported a match for an unmatched device")
	}
	if ids := ruleIDs(l.Rules(scope)); !slices.Equal(ids, []string{"r1", "r2"}) {
		t.Fatalf("Rules ids = %v, want [r1 r2]", ids)
	}
}

func ruleIDs(rules []impl.Rule) []string {
	ids := make([]string, 0, len(rules))
	for _, r := range rules {
		ids = append(ids, r.ID)
	}
	return ids
}
