package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net-03"
)

const tlsTenant = "corp-tenant"

var tlsNow = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

func tlsPolicy(mode string) impl.InterceptPolicy {
	return impl.InterceptPolicy{Mode: mode, MaxBypassTickets: 4}
}

func tlsConn(host string) impl.ConnInfo {
	return impl.ConnInfo{
		ConnID:   "conn-" + host,
		ClientID: "client-a",
		Host:     host,
		SNI:      host,
		Port:     443,
		Tenant:   tlsTenant,
	}
}

func tlsFixture(t *testing.T, p impl.InterceptPolicy) *impl.TlsInterceptArbiter {
	t.Helper()
	a := impl.NewTlsInterceptArbiter()
	a.SetNow(tlsNow)
	if err := a.SetPolicy(tlsTenant, p); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if _, err := a.Publish(tlsTenant); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	return a
}

func TestDecideRequiresPolicyForTenant(t *testing.T) {
	a := impl.NewTlsInterceptArbiter()
	a.SetNow(tlsNow)

	if _, err := a.Decide(tlsConn("portal.example"), tlsTenant); !errors.Is(err, impl.ErrNoPolicy) {
		t.Fatalf("Decide without policy error = %v, want ErrNoPolicy", err)
	}
	if _, err := a.Decide(tlsConn("portal.example"), "  "); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("Decide with blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := a.Decide(impl.ConnInfo{Host: "  "}, tlsTenant); !errors.Is(err, impl.ErrInvalidConn) {
		t.Fatalf("Decide with blank host error = %v, want ErrInvalidConn", err)
	}
}

func TestSetPolicyRejectsUnknownMode(t *testing.T) {
	a := impl.NewTlsInterceptArbiter()

	if err := a.SetPolicy("  ", tlsPolicy(impl.ActionInspect)); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := a.SetPolicy(tlsTenant, tlsPolicy("monitor")); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("unknown mode error = %v, want ErrInvalidMode", err)
	}
	badCategory := tlsPolicy(impl.ActionBypass)
	badCategory.Categories = map[string]string{"bank.example": "audit"}
	if err := a.SetPolicy(tlsTenant, badCategory); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("unknown category action error = %v, want ErrInvalidMode", err)
	}
}

func TestDecideInspectMode(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))

	verdict, err := a.Decide(tlsConn("portal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionInspect || verdict.Reason != impl.ReasonPolicyInspect {
		t.Fatalf("verdict = %+v, want inspect with %q", verdict, impl.ReasonPolicyInspect)
	}
	if verdict.Version != 1 {
		t.Fatalf("verdict version = %d, want 1", verdict.Version)
	}
}

func TestDecideDenyMode(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionDeny))

	verdict, err := a.Decide(tlsConn("blocked.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionDeny || verdict.Reason != impl.ReasonPolicyDeny {
		t.Fatalf("verdict = %+v, want deny with %q", verdict, impl.ReasonPolicyDeny)
	}
}

func TestCategoryDenyOverridesBypassMode(t *testing.T) {
	p := tlsPolicy(impl.ActionBypass)
	p.Categories = map[string]string{"bank.example": impl.ActionDeny}
	a := tlsFixture(t, p)

	verdict, err := a.Decide(tlsConn("online.bank.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionDeny || verdict.Reason != impl.ReasonCategoryDeny {
		t.Fatalf("verdict = %+v, want deny with %q", verdict, impl.ReasonCategoryDeny)
	}

	verdict, err = a.Decide(tlsConn("portal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide untagged host failed: %v", err)
	}
	if verdict.Action != impl.ActionBypass {
		t.Fatalf("untagged host verdict = %+v, want bypass from policy mode", verdict)
	}
}

func TestCategoryInspectOverridesBypassMode(t *testing.T) {
	p := tlsPolicy(impl.ActionBypass)
	p.Categories = map[string]string{"corp.example": impl.ActionInspect}
	a := tlsFixture(t, p)

	verdict, err := a.Decide(tlsConn("wiki.corp.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionInspect || verdict.Reason != impl.ReasonCategoryInspect {
		t.Fatalf("verdict = %+v, want inspect with %q", verdict, impl.ReasonCategoryInspect)
	}
}

func TestPinnedClientBypassesInspect(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))
	if err := a.Pin("client-a", "internal.example", impl.ActionBypass); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}

	verdict, err := a.Decide(tlsConn("internal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionBypass || verdict.Reason != impl.ReasonPinned {
		t.Fatalf("verdict = %+v, want bypass with %q", verdict, impl.ReasonPinned)
	}

	trace, err := a.Explain(tlsConn("internal.example"))
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if trace.Action != impl.ActionBypass || trace.Reason != impl.ReasonPinned || len(trace.Steps) == 0 {
		t.Fatalf("trace = %+v, want pinned bypass with steps", trace)
	}
}

func TestUnpinRestoresPolicyAction(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))
	if err := a.Pin("client-a", "internal.example", impl.ActionBypass); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if err := a.Unpin("client-a", "internal.example"); err != nil {
		t.Fatalf("Unpin failed: %v", err)
	}

	verdict, err := a.Decide(tlsConn("internal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionInspect {
		t.Fatalf("verdict after Unpin = %+v, want inspect", verdict)
	}
	if err := a.Unpin("client-a", "internal.example"); !errors.Is(err, impl.ErrPinNotFound) {
		t.Fatalf("second Unpin error = %v, want ErrPinNotFound", err)
	}
}

func TestPinRejectsUnknownMode(t *testing.T) {
	a := impl.NewTlsInterceptArbiter()

	if err := a.Pin("client-a", "internal.example", impl.ActionInspect); !errors.Is(err, impl.ErrInvalidPinMode) {
		t.Fatalf("inspect pin mode error = %v, want ErrInvalidPinMode", err)
	}
	if err := a.Pin("  ", "internal.example", impl.ActionBypass); !errors.Is(err, impl.ErrInvalidConn) {
		t.Fatalf("blank client error = %v, want ErrInvalidConn", err)
	}
	if err := a.Pin("client-a", "internal.example", impl.ActionBypass); err != nil {
		t.Fatalf("valid Pin failed: %v", err)
	}
}

func TestBypassTicketBindsClientAndHost(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))

	ticket, err := a.GrantBypass(tlsTenant, "pay.example", "client-a", 5*time.Minute)
	if err != nil {
		t.Fatalf("GrantBypass failed: %v", err)
	}
	if ticket.ID == "" || ticket.ClientID != "client-a" || ticket.Host != "pay.example" {
		t.Fatalf("ticket = %+v, want bound to client-a and pay.example", ticket)
	}

	foreign := impl.ConnInfo{ClientID: "client-b", Host: "pay.example"}
	if _, err := a.RedeemBypass(ticket.ID, foreign); !errors.Is(err, impl.ErrTicketMismatch) {
		t.Fatalf("foreign client error = %v, want ErrTicketMismatch", err)
	}
	wrongHost := impl.ConnInfo{ClientID: "client-a", Host: "other.example"}
	if _, err := a.RedeemBypass(ticket.ID, wrongHost); !errors.Is(err, impl.ErrTicketMismatch) {
		t.Fatalf("wrong host error = %v, want ErrTicketMismatch", err)
	}

	verdict, err := a.RedeemBypass(ticket.ID, impl.ConnInfo{ClientID: "client-a", Host: "pay.example"})
	if err != nil {
		t.Fatalf("RedeemBypass failed: %v", err)
	}
	if verdict.Action != impl.ActionBypass || verdict.Reason != impl.ReasonTicket {
		t.Fatalf("verdict = %+v, want bypass from ticket", verdict)
	}
}

func TestBypassTicketExpiresUnused(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))

	ticket, err := a.GrantBypass(tlsTenant, "pay.example", "client-a", time.Minute)
	if err != nil {
		t.Fatalf("GrantBypass failed: %v", err)
	}
	a.SetNow(tlsNow.Add(2 * time.Minute))
	if _, err := a.RedeemBypass(ticket.ID, impl.ConnInfo{ClientID: "client-a", Host: "pay.example"}); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired ticket error = %v, want ErrTicketExpired", err)
	}
}

func TestGrantBypassEnforcesTTLAndQuota(t *testing.T) {
	p := tlsPolicy(impl.ActionInspect)
	p.MaxBypassTickets = 2
	a := tlsFixture(t, p)

	if _, err := a.GrantBypass(tlsTenant, "pay.example", "client-a", 0); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidTTL", err)
	}
	if _, err := a.GrantBypass(tlsTenant, "pay.example", "client-a", time.Minute); err != nil {
		t.Fatalf("first grant failed: %v", err)
	}
	if _, err := a.GrantBypass(tlsTenant, "mail.example", "client-b", time.Minute); err != nil {
		t.Fatalf("second grant failed: %v", err)
	}
	if _, err := a.GrantBypass(tlsTenant, "cdn.example", "client-c", time.Minute); !errors.Is(err, impl.ErrTicketQuota) {
		t.Fatalf("third grant error = %v, want ErrTicketQuota", err)
	}
}

func TestPublishClearsCachedVerdicts(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))

	verdict, err := a.Decide(tlsConn("portal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("first Decide failed: %v", err)
	}
	if verdict.Action != impl.ActionInspect || verdict.Version != 1 {
		t.Fatalf("first verdict = %+v, want inspect at version 1", verdict)
	}

	if err := a.SetPolicy(tlsTenant, tlsPolicy(impl.ActionDeny)); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	cached, err := a.Decide(tlsConn("portal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("second Decide failed: %v", err)
	}
	if cached.Action != impl.ActionInspect || cached.Version != 1 {
		t.Fatalf("cached verdict = %+v, want the untouched inspect verdict at version 1", cached)
	}

	version, err := a.Publish(tlsTenant)
	if err != nil {
		t.Fatalf("second Publish failed: %v", err)
	}
	if version.Number != 2 {
		t.Fatalf("published version = %d, want 2", version.Number)
	}
	fresh, err := a.Decide(tlsConn("portal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("third Decide failed: %v", err)
	}
	if fresh.Action != impl.ActionDeny || fresh.Version != 2 {
		t.Fatalf("fresh verdict = %+v, want deny at version 2", fresh)
	}
}

func TestStatsCountsByAction(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))

	if _, err := a.Decide(tlsConn("portal.example"), tlsTenant); err != nil {
		t.Fatalf("inspect Decide failed: %v", err)
	}
	if err := a.Pin("client-a", "internal.example", impl.ActionBypass); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if _, err := a.Decide(tlsConn("internal.example"), tlsTenant); err != nil {
		t.Fatalf("bypass Decide failed: %v", err)
	}
	if err := a.SetPolicy(tlsTenant, tlsPolicy(impl.ActionDeny)); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if _, err := a.Publish(tlsTenant); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if _, err := a.Decide(tlsConn("blocked.example"), tlsTenant); err != nil {
		t.Fatalf("deny Decide failed: %v", err)
	}

	counters, err := a.Stats(tlsTenant)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if counters.Decided != 3 || counters.Inspected != 1 || counters.Bypassed != 1 || counters.Denied != 1 {
		t.Fatalf("counters = %+v, want 3 decided with 1/1/1", counters)
	}
}

func TestSnapshotRestorePreservesPoliciesPinsAndTickets(t *testing.T) {
	a := tlsFixture(t, tlsPolicy(impl.ActionInspect))
	if err := a.Pin("client-a", "internal.example", impl.ActionBypass); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	ticket, err := a.GrantBypass(tlsTenant, "pay.example", "client-a", 5*time.Minute)
	if err != nil {
		t.Fatalf("GrantBypass failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewTlsInterceptArbiter()
	restored.SetNow(tlsNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	verdict, err := restored.Decide(tlsConn("internal.example"), tlsTenant)
	if err != nil {
		t.Fatalf("Decide after Restore failed: %v", err)
	}
	if verdict.Action != impl.ActionBypass || verdict.Reason != impl.ReasonPinned {
		t.Fatalf("restored pin verdict = %+v, want pinned bypass", verdict)
	}

	redeemed, err := restored.RedeemBypass(ticket.ID, impl.ConnInfo{ClientID: "client-a", Host: "pay.example"})
	if err != nil {
		t.Fatalf("RedeemBypass after Restore failed: %v", err)
	}
	if redeemed.Action != impl.ActionBypass || redeemed.Reason != impl.ReasonTicket {
		t.Fatalf("restored ticket verdict = %+v", redeemed)
	}

	version, err := restored.Publish(tlsTenant)
	if err != nil {
		t.Fatalf("Publish after Restore failed: %v", err)
	}
	if version.Number != 2 {
		t.Fatalf("version after Restore = %d, want 2", version.Number)
	}
}
