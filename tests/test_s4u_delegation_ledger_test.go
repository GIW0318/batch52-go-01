package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth2-03"
)

var ledgerNow = time.Date(2026, 11, 26, 14, 20, 0, 0, time.UTC)

const (
	svcA = "HTTP/svc-a.example@REALM"
	svcB = "HTTP/svc-b.example@REALM"
	svcC = "HTTP/svc-c.example@REALM"
)

func ledgerConfig() impl.LedgerConfig {
	return impl.LedgerConfig{
		TicketTTL:             10 * time.Minute,
		MaxTargetsPerService:  4,
		MaxDelegationsPerUser: 8,
	}
}

func registerService(t *testing.T, l *impl.S4uDelegationLedger, spn string, spec impl.ServiceSpec) {
	t.Helper()
	if err := l.RegisterService(spn, spec); err != nil {
		t.Fatalf("RegisterService(%s) failed: %v", spn, err)
	}
}

func newLedger(t *testing.T) *impl.S4uDelegationLedger {
	t.Helper()
	l := impl.NewS4uDelegationLedger(ledgerConfig())
	l.SetNow(ledgerNow)
	registerService(t, l, svcA, impl.ServiceSpec{Targets: []string{svcB, svcC}, MaxChainDepth: 2})
	registerService(t, l, svcB, impl.ServiceSpec{Targets: []string{svcC}, AllowProtocolTransition: true, MaxChainDepth: 2})
	return l
}

func TestRegisterServiceValidatesSpec(t *testing.T) {
	l := impl.NewS4uDelegationLedger(ledgerConfig())
	l.SetNow(ledgerNow)

	if err := l.RegisterService("  ", impl.ServiceSpec{Targets: []string{svcB}, MaxChainDepth: 1}); !errors.Is(err, impl.ErrInvalidSPN) {
		t.Fatalf("blank spn error = %v, want ErrInvalidSPN", err)
	}
	if err := l.RegisterService(svcA, impl.ServiceSpec{MaxChainDepth: 1}); !errors.Is(err, impl.ErrNoTargets) {
		t.Fatalf("empty targets error = %v, want ErrNoTargets", err)
	}
	if err := l.RegisterService(svcA, impl.ServiceSpec{Targets: []string{svcB}}); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("zero depth error = %v, want ErrInvalidDepth", err)
	}
}

func TestRegisterServiceRejectsDuplicate(t *testing.T) {
	l := newLedger(t)

	err := l.RegisterService(svcA, impl.ServiceSpec{Targets: []string{svcC}, MaxChainDepth: 3})
	if !errors.Is(err, impl.ErrServiceExists) {
		t.Fatalf("duplicate service error = %v, want ErrServiceExists", err)
	}
}

func TestAcquireSelfRequiresKnownServiceAndUser(t *testing.T) {
	l := newLedger(t)

	if _, err := l.AcquireSelf("user-a", "HTTP/svc-missing@REALM"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown service error = %v, want ErrUnknownService", err)
	}
	if _, err := l.AcquireSelf("   ", svcA); !errors.Is(err, impl.ErrInvalidUser) {
		t.Fatalf("blank user error = %v, want ErrInvalidUser", err)
	}
}

func TestAcquireSelfIssuesForwardableTicket(t *testing.T) {
	l := newLedger(t)

	ticket, err := l.AcquireSelf("user-a", svcA)
	if err != nil {
		t.Fatalf("AcquireSelf failed: %v", err)
	}
	if ticket.ID == "" {
		t.Fatal("AcquireSelf returned an empty ticket id")
	}
	if ticket.User != "user-a" || ticket.ServiceSPN != svcA {
		t.Fatalf("self ticket binding = %+v", ticket)
	}
	if !ticket.Forwardable || ticket.Depth != 0 {
		t.Fatalf("self ticket flags = forwardable %v depth %d, want true/0", ticket.Forwardable, ticket.Depth)
	}
	if !ticket.ExpiresAt.Equal(ledgerNow.Add(10 * time.Minute)) {
		t.Fatalf("self ticket expiry = %v, want %v", ticket.ExpiresAt, ledgerNow.Add(10*time.Minute))
	}
}

func TestAcquireSelfReusesTicket(t *testing.T) {
	l := newLedger(t)

	first, err := l.AcquireSelf("user-a", svcA)
	if err != nil {
		t.Fatalf("first AcquireSelf failed: %v", err)
	}
	second, err := l.AcquireSelf("user-a", svcA)
	if err != nil {
		t.Fatalf("second AcquireSelf failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second self ticket = %q, want reuse of %q", second.ID, first.ID)
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Sequence != 0 {
		t.Fatalf("self tickets advanced delegation sequence to %d, want 0", stats.Sequence)
	}
}

func TestAcquireProxyRejectsTargetOutsideWhitelist(t *testing.T) {
	l := newLedger(t)

	_, err := l.AcquireProxy("user-a", svcA, "HTTP/db.example@REALM", impl.ProxyOptions{})
	if !errors.Is(err, impl.ErrTargetNotAllowed) {
		t.Fatalf("target error = %v, want ErrTargetNotAllowed", err)
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Failures != 1 || stats.Sequence != 0 || stats.Delegations != 0 {
		t.Fatalf("stats after rejected target = %+v, want 1 failure and no edge", stats)
	}
}

func TestAcquireProxyCreatesDelegationEdge(t *testing.T) {
	l := newLedger(t)

	ticket, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
	if err != nil {
		t.Fatalf("AcquireProxy failed: %v", err)
	}
	if ticket.ID == "" || ticket.User != "user-a" || ticket.ServiceSPN != svcA || ticket.TargetSPN != svcB {
		t.Fatalf("proxy ticket = %+v", ticket)
	}
	if ticket.Depth != 1 || !ticket.Forwardable {
		t.Fatalf("proxy ticket depth = %d forwardable = %v, want 1/true", ticket.Depth, ticket.Forwardable)
	}
	edge, ok := l.Lookup("user-a", svcA, svcB)
	if !ok {
		t.Fatal("delegation edge not recorded")
	}
	if edge.TicketID != ticket.ID || edge.Depth != 1 || edge.Revoked {
		t.Fatalf("edge = %+v, want active edge bound to %q", edge, ticket.ID)
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Sequence != 1 || stats.Delegations != 1 || stats.Failures != 0 {
		t.Fatalf("stats = %+v, want one edge and one sequence", stats)
	}
}

func TestAcquireProxyReusesEdgeTicket(t *testing.T) {
	l := newLedger(t)

	first, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
	if err != nil {
		t.Fatalf("first AcquireProxy failed: %v", err)
	}
	second, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
	if err != nil {
		t.Fatalf("second AcquireProxy failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second ticket = %q, want reuse of %q", second.ID, first.ID)
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Sequence != 1 || stats.Delegations != 1 {
		t.Fatalf("stats after reuse = %+v, want a single edge", stats)
	}
}

func TestAcquireProxyEnforcesChainDepth(t *testing.T) {
	l := impl.NewS4uDelegationLedger(ledgerConfig())
	l.SetNow(ledgerNow)
	registerService(t, l, svcA, impl.ServiceSpec{Targets: []string{svcB}, MaxChainDepth: 1})
	registerService(t, l, svcB, impl.ServiceSpec{Targets: []string{svcC}, MaxChainDepth: 2})

	first, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
	if err != nil {
		t.Fatalf("first hop failed: %v", err)
	}
	_, err = l.AcquireProxy("user-a", svcB, svcC, impl.ProxyOptions{ParentTicketID: first.ID})
	if !errors.Is(err, impl.ErrChainDepthExceeded) {
		t.Fatalf("second hop error = %v, want ErrChainDepthExceeded", err)
	}
	origin, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats(svcA) failed: %v", err)
	}
	if origin.Sequence != 1 {
		t.Fatalf("origin sequence = %d, want 1", origin.Sequence)
	}
	next, err := l.Stats(svcB)
	if err != nil {
		t.Fatalf("Stats(svcB) failed: %v", err)
	}
	if next.Sequence != 0 {
		t.Fatalf("rejected hop consumed sequence %d", next.Sequence)
	}
}

func TestAcquireProxyRejectsNonForwardableParent(t *testing.T) {
	l := newLedger(t)
	if err := l.SetUserPolicy("user-x", impl.UserPolicy{Delegable: false}); err != nil {
		t.Fatalf("SetUserPolicy failed: %v", err)
	}
	self, err := l.AcquireSelf("user-x", svcA)
	if err != nil {
		t.Fatalf("AcquireSelf failed: %v", err)
	}
	if self.Forwardable {
		t.Fatal("ticket for a non delegable account is forwardable")
	}

	_, err = l.AcquireProxy("user-x", svcA, svcB, impl.ProxyOptions{ParentTicketID: self.ID})
	if !errors.Is(err, impl.ErrNotForwardable) {
		t.Fatalf("non forwardable parent error = %v, want ErrNotForwardable", err)
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Sequence != 0 {
		t.Fatalf("rejected hop advanced sequence to %d, want 0", stats.Sequence)
	}
}

func TestAcquireProxyGatesProtocolTransition(t *testing.T) {
	l := newLedger(t)

	_, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{ProtocolTransition: true})
	if !errors.Is(err, impl.ErrProtocolTransitionDenied) {
		t.Fatalf("transition error = %v, want ErrProtocolTransitionDenied", err)
	}
	if _, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{}); err != nil {
		t.Fatalf("plain AcquireProxy failed: %v", err)
	}
	if _, err := l.AcquireProxy("user-a", svcB, svcC, impl.ProxyOptions{ProtocolTransition: true}); err != nil {
		t.Fatalf("allowed transition failed: %v", err)
	}
	edge, ok := l.Lookup("user-a", svcB, svcC)
	if !ok || !edge.ProtocolTransition {
		t.Fatalf("edge = %+v ok=%v, want protocol transition recorded", edge, ok)
	}
}

func TestAcquireProxyRejectsMissingAndExpiredParent(t *testing.T) {
	l := newLedger(t)

	_, err := l.AcquireProxy("user-a", svcB, svcC, impl.ProxyOptions{ParentTicketID: "ticket-missing"})
	if !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing parent error = %v, want ErrTicketNotFound", err)
	}
	parent, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
	if err != nil {
		t.Fatalf("first hop failed: %v", err)
	}
	l.SetNow(ledgerNow.Add(11 * time.Minute))
	_, err = l.AcquireProxy("user-a", svcB, svcC, impl.ProxyOptions{ParentTicketID: parent.ID})
	if !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired parent error = %v, want ErrTicketExpired", err)
	}
}

func TestRevokeBlocksFurtherAcquisition(t *testing.T) {
	l := newLedger(t)
	if _, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{}); err != nil {
		t.Fatalf("AcquireProxy failed: %v", err)
	}

	if revoked := l.Revoke("user-a", svcA); revoked != 1 {
		t.Fatalf("Revoke returned %d, want 1", revoked)
	}
	edge, ok := l.Lookup("user-a", svcA, svcB)
	if !ok || !edge.Revoked {
		t.Fatalf("edge = %+v ok=%v, want a revoked tombstone", edge, ok)
	}
	if _, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{}); !errors.Is(err, impl.ErrRevoked) {
		t.Fatalf("acquisition after revoke error = %v, want ErrRevoked", err)
	}
	edges, err := l.Inspect("user-a")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("active edges after revoke = %d, want 0", len(edges))
	}
	if revoked := l.Revoke("user-a", svcA); revoked != 0 {
		t.Fatalf("second Revoke returned %d, want 0", revoked)
	}
}

func TestConcurrentAcquireProxyKeepsOneEdge(t *testing.T) {
	l := newLedger(t)

	const workers = 8
	tickets := make([]impl.Ticket, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			tickets[slot], errs[slot] = l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{})
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent AcquireProxy %d failed: %v", i, err)
		}
		if tickets[i].ID != tickets[0].ID {
			t.Fatalf("ticket %d id = %q, want %q", i, tickets[i].ID, tickets[0].ID)
		}
	}
	stats, err := l.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Sequence != 1 || stats.Delegations != 1 {
		t.Fatalf("stats = %+v, want a single edge", stats)
	}
}

func TestSnapshotRestoreKeepsRevocation(t *testing.T) {
	l := newLedger(t)
	if _, err := l.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{}); err != nil {
		t.Fatalf("AcquireProxy failed: %v", err)
	}
	if revoked := l.Revoke("user-a", svcA); revoked != 1 {
		t.Fatalf("Revoke returned %d, want 1", revoked)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewS4uDelegationLedger(ledgerConfig())
	restored.SetNow(ledgerNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	edge, ok := restored.Lookup("user-a", svcA, svcB)
	if !ok || !edge.Revoked {
		t.Fatalf("restored edge = %+v ok=%v, want a revoked tombstone", edge, ok)
	}
	if _, err := restored.AcquireProxy("user-a", svcA, svcB, impl.ProxyOptions{}); !errors.Is(err, impl.ErrRevoked) {
		t.Fatalf("acquisition after restore error = %v, want ErrRevoked", err)
	}
	stats, err := restored.Stats(svcA)
	if err != nil {
		t.Fatalf("Stats after Restore failed: %v", err)
	}
	if stats.Sequence != 1 {
		t.Fatalf("restored sequence = %d, want 1", stats.Sequence)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken payload error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Lookup("user-a", svcA, svcB); !ok {
		t.Fatal("ledger damaged by rejected Restore")
	}
}
