package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-cloud-04"
)

func newLedger(t *testing.T) *impl.QuotaAdmissionLedger {
	t.Helper()
	return impl.NewQuotaAdmissionLedger(impl.LedgerConfig{MaxTicketsPerOwner: 8})
}

func computeQuota() impl.Quota {
	return impl.Quota{
		Name:     "compute",
		Requests: map[string]int64{"cpu": 4},
		Limits:   map[string]int64{"cpu": 4},
	}
}

func defineQuota(t *testing.T, l *impl.QuotaAdmissionLedger, q impl.Quota) {
	t.Helper()
	if err := l.DefineQuota(q); err != nil {
		t.Fatalf("DefineQuota(%s) failed: %v", q.Name, err)
	}
}

func admission(cpuRequests, cpuLimits int64) impl.Request {
	return impl.Request{
		Owner:         "team-a",
		Namespace:     "prod",
		PriorityClass: "high",
		Quota:         "compute",
		Requests:      map[string]int64{"cpu": cpuRequests},
		Limits:        map[string]int64{"cpu": cpuLimits},
	}
}

func admit(t *testing.T, l *impl.QuotaAdmissionLedger, req impl.Request) impl.Decision {
	t.Helper()
	decision, err := l.Admit(req)
	if err != nil {
		t.Fatalf("Admit(%+v) failed: %v", req, err)
	}
	if !decision.Allowed || decision.Ticket == "" {
		t.Fatalf("Admit(%+v) = %+v, want an allowed decision with a ticket", req, decision)
	}
	return decision
}

func TestDefineQuotaRejectsInvalidInput(t *testing.T) {
	l := newLedger(t)

	blank := computeQuota()
	blank.Name = "  "
	if err := l.DefineQuota(blank); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("blank quota name error = %v, want ErrInvalidQuota", err)
	}
	empty := impl.Quota{Name: "compute"}
	if err := l.DefineQuota(empty); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("empty limits error = %v, want ErrInvalidQuota", err)
	}
	negative := computeQuota()
	negative.Requests = map[string]int64{"cpu": -1}
	if err := l.DefineQuota(negative); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("negative hard limit error = %v, want ErrInvalidQuota", err)
	}
}

func TestDefineQuotaRejectsDuplicateName(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())

	if err := l.DefineQuota(computeQuota()); !errors.Is(err, impl.ErrQuotaExists) {
		t.Fatalf("duplicate quota error = %v, want ErrQuotaExists", err)
	}
}

func TestDefineQuotaRejectsUnknownScope(t *testing.T) {
	l := newLedger(t)
	q := computeQuota()
	q.Scope = "missing-scope"

	if err := l.DefineQuota(q); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("unknown scope error = %v, want ErrScopeNotFound", err)
	}
}

func TestAdmitRejectsUnknownQuota(t *testing.T) {
	l := newLedger(t)
	req := admission(1, 1)
	req.Quota = "missing"

	if _, err := l.Admit(req); !errors.Is(err, impl.ErrQuotaNotFound) {
		t.Fatalf("unknown quota error = %v, want ErrQuotaNotFound", err)
	}
}

func TestAdmitRejectsBlankOwner(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())
	req := admission(1, 1)
	req.Owner = "   "

	if _, err := l.Admit(req); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank owner error = %v, want ErrInvalidRequest", err)
	}
}

func TestAdmitAllowsRequestWithinHardLimit(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())

	decision, err := l.Admit(admission(2, 2))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("decision = %+v, want allowed", decision)
	}
	if decision.Ticket == "" || decision.Owner != "team-a" || decision.Quota != "compute" {
		t.Fatalf("decision = %+v, want ticket, owner team-a and quota compute", decision)
	}
}

func TestAdmitDeniesOversizedRequest(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())

	decision, err := l.Admit(admission(5, 1))
	if !errors.Is(err, impl.ErrExceeded) {
		t.Fatalf("oversized admission error = %v, want ErrExceeded", err)
	}
	if decision.Allowed {
		t.Fatalf("decision = %+v, want denied", decision)
	}
	if decision.Reason != impl.ReasonExceeded {
		t.Fatalf("decision reason = %q, want %q", decision.Reason, impl.ReasonExceeded)
	}
}

func TestAdmitChecksLimitsSeparatelyFromRequests(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())

	decision, err := l.Admit(admission(1, 9))
	if !errors.Is(err, impl.ErrExceeded) {
		t.Fatalf("limit-heavy admission error = %v, want ErrExceeded", err)
	}
	if decision.Allowed {
		t.Fatalf("decision = %+v, want denied on the limits ledger", decision)
	}
}

func TestCommitRejectsUnknownTicket(t *testing.T) {
	l := newLedger(t)

	if err := l.Commit("ticket-missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Commit(unknown ticket) error = %v, want ErrTicketNotFound", err)
	}
}

func TestCancelRejectsUnknownTicket(t *testing.T) {
	l := newLedger(t)

	if err := l.Cancel("ticket-missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Cancel(unknown ticket) error = %v, want ErrTicketNotFound", err)
	}
}

func TestReleaseRejectsUnknownOwner(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())
	decision := admit(t, l, admission(1, 1))
	if err := l.Commit(decision.Ticket); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if err := l.Release("team-missing"); !errors.Is(err, impl.ErrOwnerNotFound) {
		t.Fatalf("Release(unknown owner) error = %v, want ErrOwnerNotFound", err)
	}
}

func TestUsageReportsCommittedTotals(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())
	first := admit(t, l, admission(1, 1))
	second := admit(t, l, admission(1, 1))
	if err := l.Commit(first.Ticket); err != nil {
		t.Fatalf("Commit(first) failed: %v", err)
	}
	if err := l.Commit(second.Ticket); err != nil {
		t.Fatalf("Commit(second) failed: %v", err)
	}

	usage, err := l.Usage("compute")
	if err != nil {
		t.Fatalf("Usage(compute) failed: %v", err)
	}
	if usage.Requests["cpu"] != 2 {
		t.Fatalf("usage requests cpu = %d, want 2", usage.Requests["cpu"])
	}
	if usage.Limits["cpu"] != 2 {
		t.Fatalf("usage limits cpu = %d, want 2", usage.Limits["cpu"])
	}
}

func TestSetScopeRejectsInvalidScope(t *testing.T) {
	l := newLedger(t)

	if err := l.SetScope(impl.Scope{Name: "  ", Namespace: "prod"}); !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("blank scope name error = %v, want ErrInvalidScope", err)
	}
	if err := l.SetScope(impl.Scope{Name: "prod-scope"}); !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("scope without criteria error = %v, want ErrInvalidScope", err)
	}
	if err := l.SetScope(impl.Scope{Name: "prod-scope", Namespace: "prod"}); err != nil {
		t.Fatalf("valid scope rejected: %v", err)
	}
}

func TestReconcileRejectsNegativeUsage(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())

	if err := l.Reconcile(map[string]int64{"cpu": -2}); !errors.Is(err, impl.ErrInvalidUsage) {
		t.Fatalf("negative observed usage error = %v, want ErrInvalidUsage", err)
	}
	if err := l.Reconcile(map[string]int64{"cpu": 3}); err != nil {
		t.Fatalf("Reconcile(cpu=3) failed: %v", err)
	}
	usage, err := l.Usage("compute")
	if err != nil {
		t.Fatalf("Usage(compute) failed: %v", err)
	}
	if usage.Requests["cpu"] != 3 {
		t.Fatalf("usage after reconcile = %d, want 3", usage.Requests["cpu"])
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	l := newLedger(t)
	defineQuota(t, l, computeQuota())
	decision := admit(t, l, admission(1, 1))
	if err := l.Commit(decision.Ticket); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewQuotaAdmissionLedger(impl.LedgerConfig{MaxTicketsPerOwner: 8})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	usage, err := restored.Usage("compute")
	if err != nil {
		t.Fatalf("Usage after Restore failed: %v", err)
	}
	if usage.Requests["cpu"] != 1 {
		t.Fatalf("restored usage cpu = %d, want 1", usage.Requests["cpu"])
	}
	if _, err := restored.Admit(admission(4, 4)); !errors.Is(err, impl.ErrExceeded) {
		t.Fatalf("admission over the restored usage error = %v, want ErrExceeded", err)
	}
}
