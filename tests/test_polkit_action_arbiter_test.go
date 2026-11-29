package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys2-02"
)

var arbiterNow = time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)

func newArbiter(t *testing.T) *impl.PolkitActionArbiter {
	t.Helper()
	a := impl.NewPolkitActionArbiter(impl.ArbiterConfig{
		DefaultResult: impl.ResultDeny,
		MaxLeaseUses:  4,
		MaxLeaseTTL:   10 * time.Minute,
	})
	a.SetNow(arbiterNow)
	return a
}

func registerAction(t *testing.T, a *impl.PolkitActionArbiter, id string) {
	t.Helper()
	if err := a.AddAction(impl.ActionPolicy{ID: id}); err != nil {
		t.Fatalf("AddAction(%s) failed: %v", id, err)
	}
}

func alice() impl.Subject {
	return impl.Subject{ID: "alice", Groups: []string{"wheel", "storage"}, Session: "sess-1", Active: true}
}

func TestAddRuleRejectsUnknownResult(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "pkg.install")

	err := a.AddRule(impl.Rule{ID: "r1", Action: "pkg.install", Subject: "alice", Result: "maybe", Priority: 5})
	if !errors.Is(err, impl.ErrInvalidResult) {
		t.Fatalf("unknown result error = %v, want ErrInvalidResult", err)
	}
	if a.RuleCount() != 0 {
		t.Fatalf("RuleCount = %d, want 0", a.RuleCount())
	}
}

func TestAddRuleRejectsDuplicateID(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "pkg.install")

	first := impl.Rule{ID: "same", Action: "pkg.install", Subject: "alice", Result: impl.ResultAllow, Priority: 5}
	if err := a.AddRule(first); err != nil {
		t.Fatalf("first AddRule failed: %v", err)
	}
	second := impl.Rule{ID: "same", Action: "pkg.install", Subject: "bob", Result: impl.ResultDeny, Priority: 5}
	if err := a.AddRule(second); !errors.Is(err, impl.ErrDuplicateRule) {
		t.Fatalf("duplicate rule error = %v, want ErrDuplicateRule", err)
	}
	if a.RuleCount() != 1 {
		t.Fatalf("RuleCount = %d, want 1", a.RuleCount())
	}
}

func TestCheckDeniesWithoutMatchingRule(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "svc.stop")
	if err := a.AddRule(impl.Rule{ID: "r1", Action: "svc.stop", Subject: "alice", Result: impl.ResultAllow, Priority: 10}); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}

	bob := impl.Subject{ID: "bob", Session: "sess-2", Active: true}
	decision, err := a.Check(bob, "svc.stop", nil)
	if err != nil {
		t.Fatalf("Check for unmatched subject failed: %v", err)
	}
	if decision.Result != impl.ResultDeny {
		t.Fatalf("unmatched result = %q, want %q", decision.Result, impl.ResultDeny)
	}
	if decision.RuleID != "" {
		t.Fatalf("unmatched RuleID = %q, want empty", decision.RuleID)
	}

	if _, err := a.Check(bob, "svc.missing", nil); !errors.Is(err, impl.ErrUnknownAction) {
		t.Fatalf("unknown action error = %v, want ErrUnknownAction", err)
	}
}

func TestCheckHonorsRulePriority(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "pkg.install")
	if err := a.AddRule(impl.Rule{ID: "allow", Action: "pkg.install", Subject: "alice", Result: impl.ResultAllow, Priority: 20}); err != nil {
		t.Fatalf("AddRule allow failed: %v", err)
	}
	if err := a.AddRule(impl.Rule{ID: "deny", Action: "pkg.install", Subject: "alice", Result: impl.ResultDeny, Priority: 10}); err != nil {
		t.Fatalf("AddRule deny failed: %v", err)
	}

	decision, err := a.Check(alice(), "pkg.install", nil)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if decision.Result != impl.ResultAllow || decision.RuleID != "allow" {
		t.Fatalf("decision = %+v, want allow via rule allow", decision)
	}
	if decision.Conflict {
		t.Fatalf("decision marked conflict: %+v", decision)
	}
}

func TestCheckSamePriorityConflictDenies(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "fs.mount")
	if err := a.AddRule(impl.Rule{ID: "grant", Action: "fs.mount", Subject: "alice", Result: impl.ResultAllow, Priority: 30}); err != nil {
		t.Fatalf("AddRule grant failed: %v", err)
	}
	if err := a.AddRule(impl.Rule{ID: "block", Action: "fs.mount", Subject: "alice", Result: impl.ResultDeny, Priority: 30}); err != nil {
		t.Fatalf("AddRule block failed: %v", err)
	}

	decision, err := a.Check(alice(), "fs.mount", nil)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if decision.Result != impl.ResultDeny {
		t.Fatalf("conflict result = %q, want deny", decision.Result)
	}
	if !decision.Conflict {
		t.Fatalf("decision = %+v, want Conflict true", decision)
	}
	if len(decision.Matched) != 2 {
		t.Fatalf("matched rules = %v, want both rules", decision.Matched)
	}
}

func TestCheckPrefersSubjectSpecificity(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "net.firewall")
	if err := a.AddRule(impl.Rule{ID: "group", Action: "net.firewall", Group: "wheel", Result: impl.ResultAuth, Priority: 7}); err != nil {
		t.Fatalf("AddRule group failed: %v", err)
	}
	if err := a.AddRule(impl.Rule{ID: "subject", Action: "net.firewall", Subject: "alice", Result: impl.ResultAllow, Priority: 7}); err != nil {
		t.Fatalf("AddRule subject failed: %v", err)
	}

	decision, err := a.Check(alice(), "net.firewall", nil)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if decision.Result != impl.ResultAllow || decision.RuleID != "subject" {
		t.Fatalf("decision = %+v, want allow via subject rule", decision)
	}
}

func TestCheckRequiresMatchingDetails(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "log.read")
	if err := a.AddRule(impl.Rule{
		ID:       "detail",
		Action:   "log.read",
		Group:    "wheel",
		Details:  map[string]string{"unit": "audit"},
		Result:   impl.ResultAllow,
		Priority: 3,
	}); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}

	wrong, err := a.Check(alice(), "log.read", map[string]string{"unit": "nginx"})
	if err != nil {
		t.Fatalf("Check wrong detail failed: %v", err)
	}
	if wrong.Result != impl.ResultDeny {
		t.Fatalf("wrong detail result = %q, want deny", wrong.Result)
	}

	missing, err := a.Check(alice(), "log.read", nil)
	if err != nil {
		t.Fatalf("Check missing detail failed: %v", err)
	}
	if missing.Result != impl.ResultDeny {
		t.Fatalf("missing detail result = %q, want deny", missing.Result)
	}

	right, err := a.Check(alice(), "log.read", map[string]string{"unit": "audit"})
	if err != nil {
		t.Fatalf("Check right detail failed: %v", err)
	}
	if right.Result != impl.ResultAllow || right.RuleID != "detail" {
		t.Fatalf("right detail decision = %+v, want allow", right)
	}
}

func TestCheckMatchesGroupMembership(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "storage.format")
	if err := a.AddRule(impl.Rule{ID: "storage", Action: "storage.format", Group: "storage", Result: impl.ResultAllow, Priority: 4}); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}

	allowed, err := a.Check(alice(), "storage.format", nil)
	if err != nil {
		t.Fatalf("Check member failed: %v", err)
	}
	if allowed.Result != impl.ResultAllow {
		t.Fatalf("member result = %q, want allow", allowed.Result)
	}

	outsider := impl.Subject{ID: "carol", Groups: []string{"wheel"}, Session: "sess-3", Active: true}
	denied, err := a.Check(outsider, "storage.format", nil)
	if err != nil {
		t.Fatalf("Check outsider failed: %v", err)
	}
	if denied.Result != impl.ResultDeny {
		t.Fatalf("outsider result = %q, want deny", denied.Result)
	}
}

func TestIssueRequiresActiveSession(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "svc.restart")

	inactive := alice()
	inactive.Active = false
	if _, err := a.Issue(inactive, "svc.restart", 1, time.Minute); !errors.Is(err, impl.ErrSessionInactive) {
		t.Fatalf("inactive session error = %v, want ErrSessionInactive", err)
	}
	if _, err := a.Issue(alice(), "svc.restart", 0, time.Minute); !errors.Is(err, impl.ErrInvalidLease) {
		t.Fatalf("zero uses error = %v, want ErrInvalidLease", err)
	}
	if _, err := a.Issue(alice(), "svc.restart", 1, time.Hour); !errors.Is(err, impl.ErrInvalidLease) {
		t.Fatalf("oversized ttl error = %v, want ErrInvalidLease", err)
	}
	if _, err := a.Issue(alice(), "svc.missing", 1, time.Minute); !errors.Is(err, impl.ErrUnknownAction) {
		t.Fatalf("unknown action issue error = %v, want ErrUnknownAction", err)
	}
}

func TestConsumeEnforcesUseLimit(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "fs.mount")

	lease, err := a.Issue(alice(), "fs.mount", 2, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if lease.ID == "" || lease.Subject != "alice" || lease.Action != "fs.mount" || lease.Session != "sess-1" {
		t.Fatalf("lease binding = %+v", lease)
	}
	if lease.MaxUses != 2 || lease.Used != 0 {
		t.Fatalf("lease uses = %+v, want max 2 used 0", lease)
	}

	if err := a.Consume(lease.ID, alice(), "fs.mount"); err != nil {
		t.Fatalf("first Consume failed: %v", err)
	}
	if err := a.Consume(lease.ID, alice(), "fs.mount"); err != nil {
		t.Fatalf("second Consume failed: %v", err)
	}
	if err := a.Consume(lease.ID, alice(), "fs.mount"); !errors.Is(err, impl.ErrLeaseExhausted) {
		t.Fatalf("third Consume error = %v, want ErrLeaseExhausted", err)
	}

	status, ok := a.LeaseStatus(lease.ID)
	if !ok {
		t.Fatalf("LeaseStatus missing after issue")
	}
	if status.Lease.Used != 2 || status.RemainingUses != 0 || !status.Valid {
		t.Fatalf("lease status = %+v, want used 2 remaining 0 valid", status)
	}
}

func TestConsumeRejectsForeignSubjectAndAction(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "fs.mount")
	registerAction(t, a, "fs.unmount")

	lease, err := a.Issue(alice(), "fs.mount", 1, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	bob := impl.Subject{ID: "bob", Session: "sess-9", Active: true}
	if err := a.Consume(lease.ID, bob, "fs.mount"); !errors.Is(err, impl.ErrLeaseSubjectMismatch) {
		t.Fatalf("foreign subject error = %v, want ErrLeaseSubjectMismatch", err)
	}
	if err := a.Consume(lease.ID, alice(), "fs.unmount"); !errors.Is(err, impl.ErrLeaseActionMismatch) {
		t.Fatalf("foreign action error = %v, want ErrLeaseActionMismatch", err)
	}
	if err := a.Consume("lease-missing", alice(), "fs.mount"); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("missing lease error = %v, want ErrLeaseNotFound", err)
	}
	if status, ok := a.LeaseStatus(lease.ID); !ok || status.Lease.Used != 0 {
		t.Fatalf("rejected consumes mutated lease: %+v", status)
	}
}

func TestConsumeRejectsExpiredLease(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "svc.restart")

	lease, err := a.Issue(alice(), "svc.restart", 1, time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	a.SetNow(arbiterNow.Add(2 * time.Minute))
	if err := a.Consume(lease.ID, alice(), "svc.restart"); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired lease error = %v, want ErrLeaseExpired", err)
	}
}

func TestRevokeInvalidatesLeaseImmediately(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "svc.restart")

	lease, err := a.Issue(alice(), "svc.restart", 2, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if revoked := a.Revoke("alice"); revoked != 1 {
		t.Fatalf("Revoke returned %d, want 1", revoked)
	}
	if err := a.Consume(lease.ID, alice(), "svc.restart"); !errors.Is(err, impl.ErrLeaseRevoked) {
		t.Fatalf("revoked lease error = %v, want ErrLeaseRevoked", err)
	}
	if status, ok := a.LeaseStatus(lease.ID); !ok || status.Valid {
		t.Fatalf("revoked lease status = %+v ok=%v, want invalid", status, ok)
	}
}

func TestRuleUpdateKeepsIssuedLeaseValid(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "svc.restart")

	lease, err := a.Issue(alice(), "svc.restart", 1, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if err := a.AddRule(impl.Rule{ID: "later-deny", Action: "svc.restart", Subject: "alice", Result: impl.ResultDeny, Priority: 100}); err != nil {
		t.Fatalf("AddRule after issue failed: %v", err)
	}

	if err := a.Consume(lease.ID, alice(), "svc.restart"); err != nil {
		t.Fatalf("Consume after rule update failed: %v", err)
	}
	decision, err := a.Check(alice(), "svc.restart", nil)
	if err != nil {
		t.Fatalf("Check after rule update failed: %v", err)
	}
	if decision.Result != impl.ResultDeny || decision.RuleID != "later-deny" {
		t.Fatalf("decision after rule update = %+v, want deny via later-deny", decision)
	}
}

func TestSnapshotRestorePreservesLeasesAndCounts(t *testing.T) {
	a := newArbiter(t)
	registerAction(t, a, "fs.mount")
	if err := a.AddRule(impl.Rule{ID: "rule", Action: "fs.mount", Subject: "alice", Result: impl.ResultAllow, Priority: 1}); err != nil {
		t.Fatalf("AddRule failed: %v", err)
	}
	lease, err := a.Issue(alice(), "fs.mount", 2, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if err := a.Consume(lease.ID, alice(), "fs.mount"); err != nil {
		t.Fatalf("Consume failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newArbiter(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.RuleCount() != 1 {
		t.Fatalf("restored RuleCount = %d, want 1", restored.RuleCount())
	}
	status, ok := restored.LeaseStatus(lease.ID)
	if !ok || status.Lease.Used != 1 || status.RemainingUses != 1 {
		t.Fatalf("restored lease status = %+v ok=%v, want used 1 remaining 1", status, ok)
	}
	if err := restored.Consume(lease.ID, alice(), "fs.mount"); err != nil {
		t.Fatalf("Consume after Restore failed: %v", err)
	}
	if err := restored.Consume(lease.ID, alice(), "fs.mount"); !errors.Is(err, impl.ErrLeaseExhausted) {
		t.Fatalf("exhausted after Restore error = %v, want ErrLeaseExhausted", err)
	}
	decision, err := restored.Check(alice(), "fs.mount", nil)
	if err != nil || decision.Result != impl.ResultAllow {
		t.Fatalf("restored Check = %+v err=%v, want allow", decision, err)
	}

	broken := newArbiter(t)
	if err := broken.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage Restore error = %v, want ErrBadSnapshot", err)
	}
}
