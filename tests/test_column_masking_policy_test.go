package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other-04"
)

var policyBase = time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

func policyConfig() impl.PolicyConfig {
	return impl.PolicyConfig{
		Roles:       map[string]string{"alice": "analyst", "bob": "auditor"},
		MaxGroups:   64,
		DefaultMode: impl.MaskFull,
	}
}

func policyRules() []impl.Rule {
	return []impl.Rule{
		{Column: "ssn", Roles: []string{"analyst"}, Purposes: []string{"audit"}, Mode: impl.MaskFull},
		{Column: "phone", Roles: []string{"analyst", "auditor"}, Purposes: []string{"audit"}, Mode: impl.MaskPartial},
		{Column: "score", Roles: []string{"analyst"}, Purposes: []string{"risk"}, Mode: impl.MaskBucket, Bucket: 10},
		{Column: "notes", Roles: []string{"analyst"}, Purposes: []string{"audit"}, Mode: impl.MaskNull},
		{Column: "balance", Mode: impl.MaskFull},
	}
}

func policySchema() impl.Schema {
	return impl.Schema{Table: "customers", Columns: []impl.Column{
		{Name: "ssn", Kind: impl.KindText},
		{Name: "phone", Kind: impl.KindText},
		{Name: "score", Kind: impl.KindNumber},
		{Name: "notes", Kind: impl.KindText},
		{Name: "balance", Kind: impl.KindNumber},
		{Name: "name", Kind: impl.KindText},
	}}
}

func newPolicy(t *testing.T) *impl.ColumnMaskingPolicy {
	t.Helper()
	p := impl.NewColumnMaskingPolicy(policyConfig())
	p.SetNow(policyBase)
	if err := p.Load("acme", policyRules()); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	return p
}

func specFor(t *testing.T, m impl.Masking, column string) impl.MaskSpec {
	t.Helper()
	for _, spec := range m.Specs {
		if spec.Column == column {
			return spec
		}
	}
	t.Fatalf("no mask spec for %q in %+v", column, m.Specs)
	return impl.MaskSpec{}
}

func decideSpec(t *testing.T, p *impl.ColumnMaskingPolicy, subject, purpose, column string) impl.MaskSpec {
	t.Helper()
	m, err := p.Decide(subject, purpose, []impl.Column{{Name: column, Kind: impl.KindText}})
	if err != nil {
		t.Fatalf("Decide(%q, %q, %q) returned error: %v", subject, purpose, column, err)
	}
	return specFor(t, m, column)
}

func TestLoadRejectsInvalidRule(t *testing.T) {
	p := impl.NewColumnMaskingPolicy(policyConfig())
	p.SetNow(policyBase)
	if err := p.Load("", policyRules()); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if err := p.Load("acme", []impl.Rule{{Mode: impl.MaskFull}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank rule column: got %v, want ErrInvalidRule", err)
	}
	if err := p.Load("acme", []impl.Rule{{Column: "ssn", Mode: "scramble"}}); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("unknown mode: got %v, want ErrInvalidMode", err)
	}
	if err := p.Load("acme", []impl.Rule{{Column: "ssn", Mode: impl.MaskBucket}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("bucket without width: got %v, want ErrInvalidRule", err)
	}
	if err := p.Load("acme", policyRules()); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	counters, err := p.Stats()
	if err != nil {
		t.Fatalf("Stats returned error: %v", err)
	}
	if counters.Loads != 1 {
		t.Fatalf("loads = %d, want 1", counters.Loads)
	}
}

func TestCompileRejectsDuplicateSchemaColumns(t *testing.T) {
	p := newPolicy(t)
	dup := impl.Schema{Table: "customers", Columns: []impl.Column{
		{Name: "ssn", Kind: impl.KindText},
		{Name: "ssn", Kind: impl.KindText},
	}}
	if _, err := p.Compile(dup); !errors.Is(err, impl.ErrDuplicateColumn) {
		t.Fatalf("duplicate column: got %v, want ErrDuplicateColumn", err)
	}
	if _, err := p.Compile(impl.Schema{Table: "customers"}); !errors.Is(err, impl.ErrInvalidSchema) {
		t.Fatalf("empty schema: got %v, want ErrInvalidSchema", err)
	}
	if _, err := p.Compile(impl.Schema{Columns: []impl.Column{{Name: "ssn", Kind: impl.KindText}}}); !errors.Is(err, impl.ErrInvalidSchema) {
		t.Fatalf("blank table: got %v, want ErrInvalidSchema", err)
	}
	if _, err := p.Compile(impl.Schema{Table: "customers", Columns: []impl.Column{{Name: "ssn", Kind: "blob"}}}); !errors.Is(err, impl.ErrInvalidSchema) {
		t.Fatalf("unknown kind: got %v, want ErrInvalidSchema", err)
	}
}

func TestCompileRejectsRuleForUnknownColumn(t *testing.T) {
	p := newPolicy(t)
	narrow := impl.Schema{Table: "customers", Columns: []impl.Column{{Name: "name", Kind: impl.KindText}}}
	if _, err := p.Compile(narrow); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("rule outside schema: got %v, want ErrUnknownColumn", err)
	}
	plan, err := p.Compile(policySchema())
	if err != nil {
		t.Fatalf("Compile returned error: %v", err)
	}
	if plan.Table != "customers" {
		t.Fatalf("plan table = %q, want customers", plan.Table)
	}
	if len(plan.Order) != 6 || plan.Order[0] != "ssn" || plan.Order[5] != "name" {
		t.Fatalf("plan order = %v, want schema order", plan.Order)
	}
	if plan.Rules["score"].Bucket != 10 {
		t.Fatalf("compiled score bucket = %d, want 10", plan.Rules["score"].Bucket)
	}
}

func TestDecideRejectsUnknownSubjectAndPurpose(t *testing.T) {
	p := newPolicy(t)
	cols := []impl.Column{{Name: "ssn", Kind: impl.KindText}}
	if _, err := p.Decide("ghost", "audit", cols); !errors.Is(err, impl.ErrUnknownSubject) {
		t.Fatalf("unknown subject: got %v, want ErrUnknownSubject", err)
	}
	if _, err := p.Decide("alice", " ", cols); !errors.Is(err, impl.ErrInvalidPurpose) {
		t.Fatalf("blank purpose: got %v, want ErrInvalidPurpose", err)
	}
	if _, err := p.Decide("alice", "audit", cols); !errors.Is(err, impl.ErrPurposeDenied) {
		t.Fatalf("unregistered purpose: got %v, want ErrPurposeDenied", err)
	}
	if err := p.SetPurpose("ghost", "audit"); !errors.Is(err, impl.ErrUnknownSubject) {
		t.Fatalf("SetPurpose unknown subject: got %v, want ErrUnknownSubject", err)
	}
	if err := p.SetPurpose("alice", " "); !errors.Is(err, impl.ErrInvalidPurpose) {
		t.Fatalf("SetPurpose blank purpose: got %v, want ErrInvalidPurpose", err)
	}
	if err := p.SetPurpose("alice", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	if _, err := p.Decide("alice", "audit", []impl.Column{{Name: " ", Kind: impl.KindText}}); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("blank column: got %v, want ErrUnknownColumn", err)
	}
}

func TestDecideUnmasksWhenRoleAndPurposeMatch(t *testing.T) {
	p := newPolicy(t)
	p.SetPurpose("alice", "audit")
	if _, err := p.Compile(policySchema()); err != nil {
		t.Fatalf("Compile returned error: %v", err)
	}
	m, err := p.Decide("alice", "audit", []impl.Column{
		{Name: "ssn", Kind: impl.KindText},
		{Name: "phone", Kind: impl.KindText},
	})
	if err != nil {
		t.Fatalf("Decide returned error: %v", err)
	}
	if m.Table != "customers" {
		t.Fatalf("masking table = %q, want customers", m.Table)
	}
	if got := specFor(t, m, "ssn"); got.Mode != impl.MaskAllow {
		t.Fatalf("ssn mode = %q, want %q", got.Mode, impl.MaskAllow)
	}
	if got := specFor(t, m, "phone"); got.Mode != impl.MaskAllow {
		t.Fatalf("phone mode = %q, want %q", got.Mode, impl.MaskAllow)
	}
}

func TestDecideMasksWhenRoleMisses(t *testing.T) {
	p := newPolicy(t)
	if err := p.SetPurpose("bob", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	got := decideSpec(t, p, "bob", "audit", "ssn")
	if got.Mode != impl.MaskFull {
		t.Fatalf("ssn mode for auditor = %q, want %q", got.Mode, impl.MaskFull)
	}
	if got.Reason == "" {
		t.Fatalf("masked decision must carry a reason")
	}
	phone := decideSpec(t, p, "bob", "audit", "phone")
	if phone.Mode != impl.MaskAllow {
		t.Fatalf("phone mode for auditor = %q, want %q", phone.Mode, impl.MaskAllow)
	}
}

func TestDecideMasksWhenPurposeMisses(t *testing.T) {
	p := newPolicy(t)
	if err := p.SetPurpose("alice", "support"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	got := decideSpec(t, p, "alice", "support", "ssn")
	if got.Mode != impl.MaskFull {
		t.Fatalf("ssn mode for support purpose = %q, want %q", got.Mode, impl.MaskFull)
	}
}

func TestDecideDefaultsToFullForUnruledColumn(t *testing.T) {
	p := newPolicy(t)
	if err := p.SetPurpose("alice", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	got := decideSpec(t, p, "alice", "audit", "name")
	if got.Mode != impl.MaskFull {
		t.Fatalf("unruled column mode = %q, want %q", got.Mode, impl.MaskFull)
	}
	if got.Reason == "" {
		t.Fatalf("unruled column decision must carry a reason")
	}
}

func TestApplyFullAndPartialModes(t *testing.T) {
	p := newPolicy(t)
	m := impl.Masking{Table: "customers", Specs: []impl.MaskSpec{
		{Column: "ssn", Mode: impl.MaskFull},
		{Column: "phone", Mode: impl.MaskPartial},
		{Column: "name", Mode: impl.MaskAllow},
	}}
	rows := []impl.Row{
		{Values: map[string]string{"ssn": "123-45-6789", "phone": "13800138000", "name": "alice"}},
		{Values: map[string]string{"ssn": "987-65-4321", "name": "bob"}},
	}
	out, err := p.Apply(rows, m)
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("row count = %d, want 2", len(out))
	}
	if out[0].Values["ssn"] != "****" {
		t.Fatalf("ssn = %q, want ****", out[0].Values["ssn"])
	}
	if out[0].Values["phone"] != "13***00" {
		t.Fatalf("phone = %q, want 13***00", out[0].Values["phone"])
	}
	if out[0].Values["name"] != "alice" {
		t.Fatalf("allowed column changed to %q", out[0].Values["name"])
	}
	if out[1].Values["ssn"] != "****" || out[1].Values["name"] != "bob" {
		t.Fatalf("second row = %+v", out[1].Values)
	}
	if _, ok := out[1].Values["phone"]; ok {
		t.Fatalf("row without phone gained a phone value: %+v", out[1].Values)
	}
}

func TestApplyBucketMode(t *testing.T) {
	p := newPolicy(t)
	m := impl.Masking{Specs: []impl.MaskSpec{{Column: "score", Mode: impl.MaskBucket, Bucket: 10}}}
	rows := []impl.Row{
		{Values: map[string]string{"score": "137"}},
		{Values: map[string]string{"score": "100"}},
		{Values: map[string]string{"score": "9"}},
	}
	out, err := p.Apply(rows, m)
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	want := []string{"130", "100", "0"}
	for i, expected := range want {
		if out[i].Values["score"] != expected {
			t.Fatalf("row %d score = %q, want %q", i, out[i].Values["score"], expected)
		}
	}
}

func TestApplyNullModeAndDoesNotMutateInput(t *testing.T) {
	p := newPolicy(t)
	original := map[string]string{"notes": "call back at noon"}
	rows := []impl.Row{{Values: original}}
	m := impl.Masking{Specs: []impl.MaskSpec{{Column: "notes", Mode: impl.MaskNull}}}
	out, err := p.Apply(rows, m)
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if out[0].Values["notes"] != "" {
		t.Fatalf("notes = %q, want empty", out[0].Values["notes"])
	}
	if original["notes"] != "call back at noon" {
		t.Fatalf("Apply mutated the caller map: %+v", original)
	}
	out[0].Values["notes"] = "tampered"
	if rows[0].Values["notes"] != "call back at noon" {
		t.Fatalf("Apply returned an aliased map: %+v", rows[0].Values)
	}
	if _, err := p.Apply(rows, impl.Masking{Specs: []impl.MaskSpec{{Column: "notes", Mode: impl.MaskReject}}}); !errors.Is(err, impl.ErrColumnRejected) {
		t.Fatalf("rejected column: got %v, want ErrColumnRejected", err)
	}
}

func TestExplainReportsDecision(t *testing.T) {
	p := newPolicy(t)
	if err := p.SetPurpose("alice", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	if err := p.SetPurpose("bob", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	trace, err := p.Explain("alice", "audit", "ssn")
	if err != nil {
		t.Fatalf("Explain returned error: %v", err)
	}
	if trace.Masked || trace.Mode != impl.MaskAllow || trace.Role != "analyst" || trace.Purpose != "audit" {
		t.Fatalf("analyst trace = %+v, want unmasked through analyst/audit", trace)
	}
	trace, err = p.Explain("bob", "audit", "ssn")
	if err != nil {
		t.Fatalf("Explain returned error: %v", err)
	}
	if !trace.Masked || trace.Mode != impl.MaskFull || trace.Role != "auditor" {
		t.Fatalf("auditor trace = %+v, want masked through full", trace)
	}
	if _, err := p.Explain("ghost", "audit", "ssn"); !errors.Is(err, impl.ErrUnknownSubject) {
		t.Fatalf("Explain unknown subject: got %v, want ErrUnknownSubject", err)
	}
	if _, err := p.Explain("alice", "audit", "ghost"); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("Explain unknown column: got %v, want ErrUnknownColumn", err)
	}
	if _, err := p.Decide("alice", "audit", []impl.Column{{Name: "ssn", Kind: impl.KindText}}); err != nil {
		t.Fatalf("Decide returned error: %v", err)
	}
	if _, err := p.Decide("bob", "audit", []impl.Column{{Name: "ssn", Kind: impl.KindText}}); err != nil {
		t.Fatalf("Decide returned error: %v", err)
	}
	counters, err := p.Stats()
	if err != nil {
		t.Fatalf("Stats returned error: %v", err)
	}
	if counters.Decisions != 2 || counters.Allowed != 1 || counters.Masked != 1 {
		t.Fatalf("counters = %+v, want 2 decisions with 1 allowed and 1 masked", counters)
	}
}

func TestAddExceptionUnmasksSingleColumn(t *testing.T) {
	p := newPolicy(t)
	if err := p.SetPurpose("bob", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	if got := decideSpec(t, p, "bob", "audit", "ssn"); got.Mode != impl.MaskFull {
		t.Fatalf("ssn before exception = %q, want %q", got.Mode, impl.MaskFull)
	}
	if err := p.AddException("bob", "ssn", "approved by dpo", 2*time.Hour); err != nil {
		t.Fatalf("AddException returned error: %v", err)
	}
	if got := decideSpec(t, p, "bob", "audit", "ssn"); got.Mode != impl.MaskAllow {
		t.Fatalf("ssn after exception = %q, want %q", got.Mode, impl.MaskAllow)
	}
	if got := decideSpec(t, p, "bob", "audit", "notes"); got.Mode != impl.MaskNull {
		t.Fatalf("notes must stay masked for bob, got %q", got.Mode)
	}
	if err := p.AddException("ghost", "ssn", "x", time.Hour); !errors.Is(err, impl.ErrUnknownSubject) {
		t.Fatalf("exception for unknown subject: got %v, want ErrUnknownSubject", err)
	}
	if err := p.AddException("bob", "ssn", " ", time.Hour); !errors.Is(err, impl.ErrInvalidException) {
		t.Fatalf("exception without reason: got %v, want ErrInvalidException", err)
	}
	if err := p.AddException("bob", " ", "x", time.Hour); !errors.Is(err, impl.ErrInvalidException) {
		t.Fatalf("exception without column: got %v, want ErrInvalidException", err)
	}
	if err := p.AddException("bob", "ssn", "x", 0); !errors.Is(err, impl.ErrInvalidException) {
		t.Fatalf("exception without ttl: got %v, want ErrInvalidException", err)
	}
}

func TestVerifyFlagsUnconditionallyMaskedColumn(t *testing.T) {
	p := newPolicy(t)
	if _, err := p.Compile(policySchema()); err != nil {
		t.Fatalf("Compile returned error: %v", err)
	}
	report, err := p.Verify("ssn=ssn, bal=balance")
	if err != nil {
		t.Fatalf("Verify returned error: %v", err)
	}
	if report.View != "ssn=ssn, bal=balance" {
		t.Fatalf("report view = %q", report.View)
	}
	if report.Checked != 2 {
		t.Fatalf("checked = %d, want 2", report.Checked)
	}
	if len(report.Leaks) != 1 || report.Leaks[0] != "balance" {
		t.Fatalf("leaks = %v, want [balance]", report.Leaks)
	}
	clean, err := p.Verify("ssn")
	if err != nil {
		t.Fatalf("Verify returned error: %v", err)
	}
	if clean.Checked != 1 || len(clean.Leaks) != 0 {
		t.Fatalf("clean report = %+v, want one checked column and no leaks", clean)
	}
	if _, err := p.Verify("ghost"); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("view with unknown column: got %v, want ErrUnknownColumn", err)
	}
}

func TestSnapshotRestorePreservesPolicy(t *testing.T) {
	p := newPolicy(t)
	if _, err := p.Compile(policySchema()); err != nil {
		t.Fatalf("Compile returned error: %v", err)
	}
	if err := p.SetPurpose("bob", "audit"); err != nil {
		t.Fatalf("SetPurpose returned error: %v", err)
	}
	if err := p.AddException("bob", "ssn", "approved by dpo", time.Hour); err != nil {
		t.Fatalf("AddException returned error: %v", err)
	}
	if _, err := p.Decide("bob", "audit", []impl.Column{{Name: "ssn", Kind: impl.KindText}}); err != nil {
		t.Fatalf("Decide returned error: %v", err)
	}
	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	restored := impl.NewColumnMaskingPolicy(policyConfig())
	restored.SetNow(policyBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore returned error: %v", err)
	}
	m, err := restored.Decide("bob", "audit", []impl.Column{
		{Name: "ssn", Kind: impl.KindText},
		{Name: "notes", Kind: impl.KindText},
	})
	if err != nil {
		t.Fatalf("Decide after restore returned error: %v", err)
	}
	if m.Table != "customers" {
		t.Fatalf("restored table = %q, want customers", m.Table)
	}
	if got := specFor(t, m, "ssn"); got.Mode != impl.MaskAllow {
		t.Fatalf("restored exception lost, ssn mode = %q", got.Mode)
	}
	if got := specFor(t, m, "notes"); got.Mode != impl.MaskNull {
		t.Fatalf("restored rules lost, notes mode = %q", got.Mode)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore: got %v, want ErrBadSnapshot", err)
	}
	if got := decideSpec(t, restored, "bob", "audit", "ssn"); got.Mode != impl.MaskAllow {
		t.Fatalf("state was damaged by a rejected restore, ssn mode = %q", got.Mode)
	}
}
