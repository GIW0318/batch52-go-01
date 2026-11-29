package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net-04"
)

const relayTenant = "tenant-a"

var relayNow = time.Date(2026, 11, 29, 10, 30, 0, 0, time.UTC)

func relayRule(relayDomain string) impl.Rule {
	return impl.Rule{
		ID:             "rule-main",
		LocalDomains:   []string{"corp.example"},
		RelayDomains:   []string{relayDomain},
		AuthNets:       []string{"10.0.0.0/8"},
		QuotaBytes:     1000,
		MaxDeferrals:   2,
		MaxDeferWindow: time.Hour,
	}
}

func relayClient() impl.ClientInfo {
	return impl.ClientInfo{Addr: "10.9.8.7", AuthUser: "Alice@Corp.Example", AuthOK: true}
}

func relayEnvelope(id string, rcpt string, size int64) impl.Envelope {
	return impl.Envelope{
		ID:     id,
		Tenant: relayTenant,
		From:   "sender@corp.example",
		Rcpt:   []string{rcpt},
		Size:   size,
	}
}

func relayFixture(t *testing.T) *impl.RelayAuthMatrix {
	t.Helper()
	m := impl.NewRelayAuthMatrix()
	m.SetNow(relayNow)
	if err := m.Load(relayTenant, []impl.Rule{relayRule("relay.example")}); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	return m
}

func TestLoadRejectsEmptyRules(t *testing.T) {
	m := impl.NewRelayAuthMatrix()

	if err := m.Load(relayTenant, nil); !errors.Is(err, impl.ErrNoRules) {
		t.Fatalf("empty rule set error = %v, want ErrNoRules", err)
	}
	if err := m.Load("   ", []impl.Rule{relayRule("relay.example")}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidRule", err)
	}
}

func TestLoadRejectsMalformedRule(t *testing.T) {
	m := impl.NewRelayAuthMatrix()

	badNet := relayRule("relay.example")
	badNet.AuthNets = []string{"10.0.0.0/33"}
	if err := m.Load(relayTenant, []impl.Rule{badNet}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("malformed cidr error = %v, want ErrInvalidRule", err)
	}

	blankID := relayRule("relay.example")
	blankID.ID = "  "
	if err := m.Load(relayTenant, []impl.Rule{blankID}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank rule id error = %v, want ErrInvalidRule", err)
	}

	noDomains := relayRule("relay.example")
	noDomains.LocalDomains = nil
	noDomains.RelayDomains = nil
	if err := m.Load(relayTenant, []impl.Rule{noDomains}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("domainless rule error = %v, want ErrInvalidRule", err)
	}
}

func TestLoadReplacesTenantRules(t *testing.T) {
	m := relayFixture(t)
	if err := m.Load(relayTenant, []impl.Rule{relayRule("relay.two")}); err != nil {
		t.Fatalf("second Load failed: %v", err)
	}

	if _, err := m.Authorize(relayEnvelope("env-1", "user@relay.one", 100), relayClient()); !errors.Is(err, impl.ErrRelayDenied) {
		t.Fatalf("old relay domain error = %v, want ErrRelayDenied", err)
	}
	if _, err := m.Authorize(relayEnvelope("env-2", "user@relay.two", 100), relayClient()); err != nil {
		t.Fatalf("new relay domain error = %v, want accepted relay", err)
	}
}

func TestAttributeNormalizesAuthenticatedUser(t *testing.T) {
	m := relayFixture(t)

	principal, err := m.Attribute(impl.ClientInfo{Addr: "10.9.8.7", AuthUser: "  Alice@Corp.Example  ", AuthOK: true})
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	if principal.Key != "alice@corp.example" || principal.User != "alice@corp.example" {
		t.Fatalf("principal = %+v, want normalized user key", principal)
	}
	if principal.Net != "10.9.8.0/24" {
		t.Fatalf("principal net = %q, want 10.9.8.0/24", principal.Net)
	}
}

func TestAttributeRejectsAnonymousClient(t *testing.T) {
	m := relayFixture(t)

	if _, err := m.Attribute(impl.ClientInfo{Addr: "10.9.8.7", AuthOK: false}); !errors.Is(err, impl.ErrNotAuthenticated) {
		t.Fatalf("anonymous attribute error = %v, want ErrNotAuthenticated", err)
	}
	if _, err := m.Attribute(impl.ClientInfo{Addr: "10.9.8.7", AuthUser: "  ", AuthOK: true}); !errors.Is(err, impl.ErrNotAuthenticated) {
		t.Fatalf("blank auth user error = %v, want ErrNotAuthenticated", err)
	}
}

func TestAuthorizeRejectsUnknownRecipientDomain(t *testing.T) {
	m := relayFixture(t)

	_, err := m.Authorize(relayEnvelope("env-1", "user@unknown.example", 100), relayClient())
	if !errors.Is(err, impl.ErrRelayDenied) {
		t.Fatalf("unknown recipient domain error = %v, want ErrRelayDenied", err)
	}
}

func TestAuthorizeAnonymousRejected(t *testing.T) {
	m := relayFixture(t)

	anonymous := relayClient()
	anonymous.AuthOK = false
	if _, err := m.Authorize(relayEnvelope("env-1", "user@relay.example", 100), anonymous); !errors.Is(err, impl.ErrNotAuthenticated) {
		t.Fatalf("anonymous relay error = %v, want ErrNotAuthenticated", err)
	}
}

func TestAuthorizeSourceOutsideAuthNetsRejected(t *testing.T) {
	m := relayFixture(t)

	offNet := relayClient()
	offNet.Addr = "192.0.2.10"
	if _, err := m.Authorize(relayEnvelope("env-1", "user@relay.example", 100), offNet); !errors.Is(err, impl.ErrSourceNotAuthorized) {
		t.Fatalf("off net source error = %v, want ErrSourceNotAuthorized", err)
	}
}

func TestAuthorizeRejectsForeignSender(t *testing.T) {
	m := relayFixture(t)

	env := relayEnvelope("env-1", "user@relay.example", 100)
	env.From = "bob@other.example"
	if _, err := m.Authorize(env, relayClient()); !errors.Is(err, impl.ErrSenderNotLocal) {
		t.Fatalf("foreign sender error = %v, want ErrSenderNotLocal", err)
	}
}

func TestAuthorizeLocalDeliveryDoesNotChargeQuota(t *testing.T) {
	m := relayFixture(t)

	verdict, err := m.Authorize(relayEnvelope("env-1", "user@corp.example", 400), relayClient())
	if err != nil {
		t.Fatalf("local Authorize failed: %v", err)
	}
	if verdict.Action != impl.ActionLocal || verdict.Reason != impl.ReasonLocalDomain {
		t.Fatalf("verdict = %+v, want local delivery", verdict)
	}
	if verdict.QuotaLeft != 1000 {
		t.Fatalf("quota left = %d, want untouched 1000", verdict.QuotaLeft)
	}
	principal, err := m.Attribute(relayClient())
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	budget, err := m.Quota(principal.Key)
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if budget.Used != 0 || budget.Remaining != 1000 {
		t.Fatalf("budget = %+v, want used 0 remaining 1000", budget)
	}
}

func TestAuthorizeRelayChargesQuota(t *testing.T) {
	m := relayFixture(t)

	verdict, err := m.Authorize(relayEnvelope("env-1", "user@relay.example", 250), relayClient())
	if err != nil {
		t.Fatalf("relay Authorize failed: %v", err)
	}
	if verdict.Action != impl.ActionRelay || verdict.Reason != impl.ReasonRelayed {
		t.Fatalf("verdict = %+v, want relayed", verdict)
	}
	if verdict.QuotaLeft != 750 {
		t.Fatalf("quota left = %d, want 750", verdict.QuotaLeft)
	}

	principal, err := m.Attribute(relayClient())
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	budget, err := m.Quota(principal.Key)
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if budget.Used != 250 || budget.Remaining != 750 || budget.Limit != 1000 {
		t.Fatalf("budget = %+v, want used 250 remaining 750 limit 1000", budget)
	}
}

func TestQuotaExhaustionReturnsDefer(t *testing.T) {
	m := relayFixture(t)

	verdict, err := m.Authorize(relayEnvelope("env-big", "user@relay.example", 1200), relayClient())
	if err != nil {
		t.Fatalf("oversized Authorize failed: %v", err)
	}
	if verdict.Action != impl.ActionDefer || verdict.Reason != impl.ReasonQuota {
		t.Fatalf("verdict = %+v, want defer with %q", verdict, impl.ReasonQuota)
	}
	if verdict.RetryAfter != impl.DeferRetryAfter {
		t.Fatalf("retry after = %v, want %v", verdict.RetryAfter, impl.DeferRetryAfter)
	}

	principal, err := m.Attribute(relayClient())
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	budget, err := m.Quota(principal.Key)
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if budget.Remaining != 1000 {
		t.Fatalf("remaining after defer = %d, want untouched 1000", budget.Remaining)
	}
}

func TestChargeRejectsNonPositiveSize(t *testing.T) {
	m := relayFixture(t)
	if _, err := m.Authorize(relayEnvelope("env-1", "user@corp.example", 10), relayClient()); err != nil {
		t.Fatalf("local Authorize failed: %v", err)
	}
	principal, err := m.Attribute(relayClient())
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}

	if err := m.Charge(principal.Key, 0); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("zero size error = %v, want ErrInvalidSize", err)
	}
	if err := m.Charge("ghost@corp.example", 100); !errors.Is(err, impl.ErrPrincipalUnknown) {
		t.Fatalf("unknown principal error = %v, want ErrPrincipalUnknown", err)
	}
	if err := m.Charge(principal.Key, 2000); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("over quota error = %v, want ErrQuotaExceeded", err)
	}
}

func TestDeferSweepAndRelease(t *testing.T) {
	m := relayFixture(t)

	first := relayEnvelope("env-first", "user@relay.example", 1200)
	if err := m.Defer(first, relayNow.Add(time.Hour)); err != nil {
		t.Fatalf("Defer failed: %v", err)
	}
	if swept := m.Sweep(relayNow); swept != 0 {
		t.Fatalf("Sweep before deadline = %d, want 0", swept)
	}
	if err := m.Release(first); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if err := m.Release(first); !errors.Is(err, impl.ErrNotDeferred) {
		t.Fatalf("second Release error = %v, want ErrNotDeferred", err)
	}

	second := relayEnvelope("env-second", "user@relay.example", 1200)
	if err := m.Defer(second, relayNow.Add(time.Hour)); err != nil {
		t.Fatalf("second Defer failed: %v", err)
	}
	if swept := m.Sweep(relayNow.Add(2 * time.Hour)); swept != 1 {
		t.Fatalf("Sweep after deadline = %d, want 1", swept)
	}
}

func TestSnapshotRestorePreservesQuotaAndRules(t *testing.T) {
	m := relayFixture(t)
	if _, err := m.Authorize(relayEnvelope("env-1", "user@relay.example", 250), relayClient()); err != nil {
		t.Fatalf("relay Authorize failed: %v", err)
	}
	if err := m.Defer(relayEnvelope("env-2", "user@relay.example", 1200), relayNow.Add(time.Hour)); err != nil {
		t.Fatalf("Defer failed: %v", err)
	}

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewRelayAuthMatrix()
	restored.SetNow(relayNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	principal, err := restored.Attribute(relayClient())
	if err != nil {
		t.Fatalf("Attribute after Restore failed: %v", err)
	}
	budget, err := restored.Quota(principal.Key)
	if err != nil {
		t.Fatalf("Quota after Restore failed: %v", err)
	}
	if budget.Used != 250 || budget.Remaining != 750 {
		t.Fatalf("restored budget = %+v, want used 250 remaining 750", budget)
	}

	verdict, err := restored.Authorize(relayEnvelope("env-3", "user@corp.example", 10), relayClient())
	if err != nil {
		t.Fatalf("Authorize after Restore failed: %v", err)
	}
	if verdict.Action != impl.ActionLocal {
		t.Fatalf("verdict after Restore = %+v, want local delivery from restored rules", verdict)
	}
	if swept := restored.Sweep(relayNow.Add(2 * time.Hour)); swept != 1 {
		t.Fatalf("restored Sweep = %d, want 1", swept)
	}
}
