package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys-03"
)

var p3Now = time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC)

func p3Policy() impl.Policy {
	return impl.Policy{
		TTL:              time.Minute,
		ClaimTTL:         30 * time.Second,
		MaxOpenPerTenant: 4,
		MaxQueue:         16,
		DecisionTTL:      time.Minute,
		Defaults: map[string]impl.Verdict{
			"exe": {Action: impl.ActionDeny, Reason: "unscanned executable"},
		},
	}
}

func p3Broker(t *testing.T) *impl.OnAccessDecisionBroker {
	t.Helper()
	b := impl.NewOnAccessDecisionBroker()
	if err := b.Open(p3Policy()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	b.SetNow(p3Now)
	return b
}

func p3Submit(t *testing.T, b *impl.OnAccessDecisionBroker, object string) impl.Ticket {
	t.Helper()
	ticket, err := b.Submit(impl.AccessEvent{Object: object, Tenant: "tenant-a", Kind: "exe", At: p3Now})
	if err != nil {
		t.Fatalf("Submit(%s) failed: %v", object, err)
	}
	return ticket
}

func TestOpenRejectsInvalidPolicy(t *testing.T) {
	b := impl.NewOnAccessDecisionBroker()

	cfg := p3Policy()
	cfg.TTL = 0
	if err := b.Open(cfg); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("Open(zero ttl) error = %v, want ErrInvalidPolicy", err)
	}
}

func TestOpenRejectsPlainAllowDefault(t *testing.T) {
	b := impl.NewOnAccessDecisionBroker()

	cfg := p3Policy()
	cfg.Defaults["exe"] = impl.Verdict{Action: impl.ActionAllow}
	if err := b.Open(cfg); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("Open(allow default) error = %v, want ErrInvalidPolicy", err)
	}
}

func TestSubmitRejectsBlankFields(t *testing.T) {
	b := p3Broker(t)

	_, err := b.Submit(impl.AccessEvent{Object: " ", Tenant: "tenant-a", Kind: "exe", At: p3Now})
	if !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("Submit(blank object) error = %v, want ErrInvalidEvent", err)
	}
}

func TestSubmitCreatesTicketWithDeadline(t *testing.T) {
	b := p3Broker(t)

	ticket := p3Submit(t, b, "/usr/bin/tool")
	if ticket.ID == "" || ticket.Object != "/usr/bin/tool" || ticket.Tenant != "tenant-a" {
		t.Fatalf("ticket identity = %+v", ticket)
	}
	if ticket.State != impl.TicketOpen || ticket.Waiters != 1 {
		t.Fatalf("fresh ticket = %+v, want open with one waiter", ticket)
	}
	if !ticket.ExpiresAt.Equal(p3Now.Add(time.Minute)) {
		t.Fatalf("ticket deadline = %v, want %v", ticket.ExpiresAt, p3Now.Add(time.Minute))
	}
}

func TestSubmitEnforcesTenantLimit(t *testing.T) {
	b := impl.NewOnAccessDecisionBroker()
	cfg := p3Policy()
	cfg.MaxOpenPerTenant = 2
	if err := b.Open(cfg); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	b.SetNow(p3Now)

	p3Submit(t, b, "/usr/bin/a")
	p3Submit(t, b, "/usr/bin/b")
	_, err := b.Submit(impl.AccessEvent{Object: "/usr/bin/c", Tenant: "tenant-a", Kind: "exe", At: p3Now})
	if !errors.Is(err, impl.ErrTenantLimit) {
		t.Fatalf("third submit error = %v, want ErrTenantLimit", err)
	}
}

func TestClaimBindsScannerAndBlocksSecondClaim(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")

	claimed, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second)
	if err != nil {
		t.Fatalf("Claim(scanner-a) failed: %v", err)
	}
	if claimed.State != impl.TicketClaimed || claimed.ClaimedBy != "scanner-a" {
		t.Fatalf("claimed ticket = %+v, want claimed by scanner-a", claimed)
	}
	if _, err := b.Claim(ticket.ID, "scanner-b", 10*time.Second); !errors.Is(err, impl.ErrTicketClaimed) {
		t.Fatalf("second claim error = %v, want ErrTicketClaimed", err)
	}
}

func TestClaimRejectsUnknownTicket(t *testing.T) {
	b := p3Broker(t)

	if _, err := b.Claim("ticket-missing", "scanner-a", 10*time.Second); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Claim(unknown) error = %v, want ErrTicketNotFound", err)
	}
}

func TestClaimRejectsNonPositiveTTL(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")

	if _, err := b.Claim(ticket.ID, "scanner-a", 0); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("Claim(zero ttl) error = %v, want ErrInvalidTTL", err)
	}
}

func TestReplyRejectsUnclaimedTicket(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")

	_, err := b.Reply(ticket.ID, impl.Verdict{Action: impl.ActionAllow, Scanner: "scanner-a"})
	if !errors.Is(err, impl.ErrNotClaimed) {
		t.Fatalf("Reply on unclaimed ticket error = %v, want ErrNotClaimed", err)
	}
}

func TestReplyRejectsForeignScanner(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")
	if _, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}

	_, err := b.Reply(ticket.ID, impl.Verdict{Action: impl.ActionAllow, Scanner: "scanner-b"})
	if !errors.Is(err, impl.ErrNotClaimer) {
		t.Fatalf("Reply from scanner-b error = %v, want ErrNotClaimer", err)
	}
}

func TestReplyRejectsInvalidVerdict(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")
	if _, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}

	_, err := b.Reply(ticket.ID, impl.Verdict{Action: "maybe", Scanner: "scanner-a"})
	if !errors.Is(err, impl.ErrInvalidVerdict) {
		t.Fatalf("Reply(invalid action) error = %v, want ErrInvalidVerdict", err)
	}
}

func TestReplyAllowFinalizesTicket(t *testing.T) {
	b := p3Broker(t)
	first := p3Submit(t, b, "/usr/bin/tool")
	second := p3Submit(t, b, "/usr/bin/other")
	if first.ID == second.ID {
		t.Fatalf("distinct objects produced the same ticket %q", first.ID)
	}
	if _, err := b.Claim(first.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}

	outcome, err := b.Reply(first.ID, impl.Verdict{Action: impl.ActionAllow, Reason: "clean", Scanner: "scanner-a"})
	if err != nil {
		t.Fatalf("Reply(allow) failed: %v", err)
	}
	if outcome.Action != impl.ActionAllow || outcome.TicketID != first.ID || outcome.Defaulted {
		t.Fatalf("outcome = %+v, want a clean allow for %s", outcome, first.ID)
	}
	pending := b.Pending()
	if len(pending) != 1 || pending[0].ID != second.ID {
		t.Fatalf("pending = %+v, want only %s", pending, second.ID)
	}
	counters, err := b.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if counters.Decided != 1 {
		t.Fatalf("decided counter = %d, want 1", counters.Decided)
	}
}

func TestExpireUsesKindDefault(t *testing.T) {
	b := p3Broker(t)
	ticket := p3Submit(t, b, "/usr/bin/tool")
	if _, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}

	if expired := b.Expire(p3Now.Add(2 * time.Minute)); expired != 1 {
		t.Fatalf("Expire returned %d, want 1", expired)
	}
	settled, err := b.Lookup(ticket.ID)
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	if settled.State != impl.TicketExpired || settled.Verdict.Action != impl.ActionDeny {
		t.Fatalf("settled ticket = %+v, want expired with deny default", settled)
	}
	if settled.Verdict.Reason != "unscanned executable" {
		t.Fatalf("default reason = %q, want the kind default", settled.Verdict.Reason)
	}
	counters, err := b.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if counters.Defaulted != 1 {
		t.Fatalf("defaulted counter = %d, want 1", counters.Defaulted)
	}
}

func TestDrainStopsIntakeAndSettlesPending(t *testing.T) {
	b := p3Broker(t)
	first := p3Submit(t, b, "/usr/bin/a")
	second := p3Submit(t, b, "/usr/bin/b")
	for _, ticket := range []impl.Ticket{first, second} {
		if _, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second); err != nil {
			t.Fatalf("Claim(%s) failed: %v", ticket.ID, err)
		}
	}

	if err := b.Drain(2 * time.Second); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	for _, id := range []string{first.ID, second.ID} {
		settled, err := b.Lookup(id)
		if err != nil {
			t.Fatalf("Lookup(%s) failed: %v", id, err)
		}
		if settled.State != impl.TicketExpired || settled.Verdict.Action != impl.ActionDeny {
			t.Fatalf("drained ticket = %+v, want expired with deny", settled)
		}
	}
	_, err := b.Submit(impl.AccessEvent{Object: "/usr/bin/c", Tenant: "tenant-a", Kind: "exe", At: p3Now})
	if !errors.Is(err, impl.ErrDraining) {
		t.Fatalf("Submit while draining error = %v, want ErrDraining", err)
	}
	counters, err := b.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if counters.Defaulted != 2 {
		t.Fatalf("defaulted counter = %d, want 2", counters.Defaulted)
	}
}

func TestSnapshotRestoreKeepsClaimsAndDefaults(t *testing.T) {
	b := p3Broker(t)
	if err := b.SetDefault("exe", impl.Verdict{Action: impl.ActionAllow}); !errors.Is(err, impl.ErrInvalidDefault) {
		t.Fatalf("SetDefault(plain allow) error = %v, want ErrInvalidDefault", err)
	}
	if err := b.SetDefault("txt", impl.Verdict{Action: impl.ActionAllowUnchecked, Reason: "unscanned text"}); err != nil {
		t.Fatalf("SetDefault(txt) failed: %v", err)
	}
	ticket := p3Submit(t, b, "/usr/bin/tool")
	if _, err := b.Claim(ticket.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewOnAccessDecisionBroker()
	if err := restored.Open(p3Policy()); err != nil {
		t.Fatalf("Open on restored broker failed: %v", err)
	}
	restored.SetNow(p3Now)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	kept, err := restored.Lookup(ticket.ID)
	if err != nil {
		t.Fatalf("Lookup after restore failed: %v", err)
	}
	if kept.ClaimedBy != "scanner-a" {
		t.Fatalf("restored claim owner = %q, want scanner-a", kept.ClaimedBy)
	}
	if _, err := restored.Reply(ticket.ID, impl.Verdict{Action: impl.ActionAllow, Scanner: "scanner-a"}); err != nil {
		t.Fatalf("Reply after restore failed: %v", err)
	}

	textTicket, err := restored.Submit(impl.AccessEvent{Object: "notes.txt", Tenant: "tenant-a", Kind: "txt", At: p3Now})
	if err != nil {
		t.Fatalf("Submit(txt) after restore failed: %v", err)
	}
	if _, err := restored.Claim(textTicket.ID, "scanner-a", 10*time.Second); err != nil {
		t.Fatalf("Claim(txt) failed: %v", err)
	}
	restored.Expire(p3Now.Add(2 * time.Minute))
	settled, err := restored.Lookup(textTicket.ID)
	if err != nil {
		t.Fatalf("Lookup(txt) failed: %v", err)
	}
	if settled.Verdict.Action != impl.ActionAllowUnchecked || settled.Verdict.Reason != "unscanned text" {
		t.Fatalf("restored txt default = %+v, want allow_unchecked", settled.Verdict)
	}
}
