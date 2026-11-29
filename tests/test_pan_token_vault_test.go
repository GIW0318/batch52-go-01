package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other-01"
)

var vaultBase = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func newVault(t *testing.T) *impl.PanTokenVault {
	t.Helper()
	v := impl.NewPanTokenVault(impl.VaultConfig{BinDigits: 6, MaxTokensPerTenant: 4, RewriteBatch: 2})
	v.SetNow(vaultBase)
	return v
}

func mustToken(t *testing.T, v *impl.PanTokenVault, tenant, pan string) impl.Token {
	t.Helper()
	tok, err := v.Tokenize(tenant, pan, impl.Meta{Holder: "alice", Labels: map[string]string{"channel": "ecom"}})
	if err != nil {
		t.Fatalf("Tokenize(%q, %q) returned error: %v", tenant, pan, err)
	}
	return tok
}

func TestTokenizeRejectsBlankTenant(t *testing.T) {
	v := newVault(t)
	_, err := v.Tokenize("", "4000056655665556", impl.Meta{Holder: "alice"})
	if !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if c := v.TokenCount(""); c != 0 {
		t.Fatalf("blank tenant must not create entries, token count = %d", c)
	}
}

func TestTokenizeRejectsMalformedPAN(t *testing.T) {
	v := newVault(t)
	bad := []string{"40000566", "4000-0566-5556-5556", "400005665566555X", "4000056655665557"}
	for _, pan := range bad {
		if _, err := v.Tokenize("acme", pan, impl.Meta{Holder: "alice"}); !errors.Is(err, impl.ErrInvalidPAN) {
			t.Fatalf("Tokenize with pan %q: got %v, want ErrInvalidPAN", pan, err)
		}
	}
	if _, err := v.Tokenize("acme", "4000056655665556", impl.Meta{}); !errors.Is(err, impl.ErrInvalidMeta) {
		t.Fatalf("blank holder: got %v, want ErrInvalidMeta", err)
	}
}

func TestTokenPreservesBinAndLast4(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if tok.Bin != "400005" {
		t.Fatalf("bin = %q, want 400005", tok.Bin)
	}
	if tok.Last4 != "5556" {
		t.Fatalf("last4 = %q, want 5556", tok.Last4)
	}
	if tok.Epoch != 1 {
		t.Fatalf("fresh token epoch = %d, want 1", tok.Epoch)
	}
	parts := strings.Split(tok.Value, ":")
	if len(parts) != 4 || parts[0] != impl.TokenPrefix {
		t.Fatalf("token value %q is not prefix:bin:cipher:last4", tok.Value)
	}
	if parts[1] != "400005" || parts[3] != "5556" {
		t.Fatalf("token value %q does not keep bin and last4", tok.Value)
	}
	if len(parts[2]) < 16 {
		t.Fatalf("cipher segment %q is too short", parts[2])
	}
	if strings.Contains(parts[2], "665566") {
		t.Fatalf("cipher segment %q leaks the pan middle digits", parts[2])
	}
	if strings.Contains(tok.Value, "4000056655665556") {
		t.Fatalf("token value %q contains the full pan", tok.Value)
	}
}

func TestCrossTenantTokensDiffer(t *testing.T) {
	v := newVault(t)
	a := mustToken(t, v, "acme", "4000056655665556")
	b := mustToken(t, v, "globex", "4000056655665556")
	if a.Tenant != "acme" || b.Tenant != "globex" {
		t.Fatalf("token tenants = %q/%q, want acme/globex", a.Tenant, b.Tenant)
	}
	if a.Value == b.Value {
		t.Fatalf("same pan in two tenants produced the same token %q", a.Value)
	}
}

func TestDetokenizeRequiresGrant(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Detokenize("acme", tok.Value, "support"); !errors.Is(err, impl.ErrPurposeDenied) {
		t.Fatalf("detokenize without grant: got %v, want ErrPurposeDenied", err)
	}
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	p, err := v.Detokenize("acme", tok.Value, "support")
	if err != nil {
		t.Fatalf("Detokenize with grant returned error: %v", err)
	}
	if p.Value != "4000056655665556" {
		t.Fatalf("pan = %q, want 4000056655665556", p.Value)
	}
	if p.Masked != "400005******5556" {
		t.Fatalf("masked = %q, want 400005******5556", p.Masked)
	}
	if p.Tenant != "acme" || p.Bin != "400005" || p.Last4 != "5556" {
		t.Fatalf("pan envelope = %+v", p)
	}
	if _, err := v.Detokenize("acme", tok.Value, ""); !errors.Is(err, impl.ErrInvalidPurpose) {
		t.Fatalf("blank purpose: got %v, want ErrInvalidPurpose", err)
	}
}

func TestDetokenizeUnknownTokenRejected(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	unknown := "ptk:400005:AAAAAAAAAAAAAAAAAAAAAAAAAA:5556"
	if _, err := v.Detokenize("acme", unknown, "support"); !errors.Is(err, impl.ErrUnknownToken) {
		t.Fatalf("unknown token: got %v, want ErrUnknownToken", err)
	}
	if _, err := v.Detokenize("acme", "garbage", "support"); !errors.Is(err, impl.ErrInvalidToken) {
		t.Fatalf("malformed token: got %v, want ErrInvalidToken", err)
	}
	if _, err := v.Detokenize("globex", tok.Value, "support"); !errors.Is(err, impl.ErrUnknownToken) {
		t.Fatalf("token of another tenant: got %v, want ErrUnknownToken", err)
	}
	meta, err := v.Lookup("acme", tok.Value)
	if err != nil {
		t.Fatalf("Lookup returned error: %v", err)
	}
	if meta.Holder != "alice" || meta.Labels["channel"] != "ecom" {
		t.Fatalf("lookup meta = %+v, want holder alice and channel ecom", meta)
	}
	if _, err := v.Lookup("globex", tok.Value); !errors.Is(err, impl.ErrUnknownToken) {
		t.Fatalf("lookup across tenant: got %v, want ErrUnknownToken", err)
	}
}

func TestRevokeBlocksDetokenize(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if err := v.Revoke("acme", "nobody"); !errors.Is(err, impl.ErrGrantNotFound) {
		t.Fatalf("revoke unknown subject: got %v, want ErrGrantNotFound", err)
	}
	if err := v.Revoke("acme", "alice"); err != nil {
		t.Fatalf("Revoke returned error: %v", err)
	}
	if err := v.Revoke("acme", "alice"); err != nil {
		t.Fatalf("second Revoke must be idempotent, got %v", err)
	}
	if _, err := v.Detokenize("acme", tok.Value, "support"); !errors.Is(err, impl.ErrGrantRevoked) {
		t.Fatalf("detokenize after revoke: got %v, want ErrGrantRevoked", err)
	}
}

func TestGrantValidationAndShape(t *testing.T) {
	v := newVault(t)
	if _, err := v.Grant("", "alice", []string{"support"}, time.Hour); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if _, err := v.Grant("acme", " ", []string{"support"}, time.Hour); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("blank subject: got %v, want ErrInvalidGrant", err)
	}
	if _, err := v.Grant("acme", "alice", nil, time.Hour); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("empty purposes: got %v, want ErrInvalidGrant", err)
	}
	if _, err := v.Grant("acme", "alice", []string{"support"}, 0); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("non positive ttl: got %v, want ErrInvalidGrant", err)
	}
	g, err := v.Grant("acme", "alice", []string{"support", "dispute", "support"}, 2*time.Hour)
	if err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if len(g.Purposes) != 2 || g.Purposes[0] != "dispute" || g.Purposes[1] != "support" {
		t.Fatalf("grant purposes = %v, want [dispute support]", g.Purposes)
	}
	if !g.ExpiresAt.Equal(vaultBase.Add(2 * time.Hour)) {
		t.Fatalf("grant expiry = %v, want %v", g.ExpiresAt, vaultBase.Add(2*time.Hour))
	}
	if g.Revoked {
		t.Fatalf("fresh grant must not be revoked")
	}
}

func TestTokenQuotaEnforced(t *testing.T) {
	v := impl.NewPanTokenVault(impl.VaultConfig{BinDigits: 6, MaxTokensPerTenant: 2, RewriteBatch: 2})
	v.SetNow(vaultBase)
	mustToken(t, v, "acme", "4000056655665556")
	mustToken(t, v, "acme", "4111111111111111")
	if _, err := v.Tokenize("acme", "5555555555554444", impl.Meta{Holder: "alice"}); !errors.Is(err, impl.ErrTokenQuota) {
		t.Fatalf("third token: got %v, want ErrTokenQuota", err)
	}
	if c := v.TokenCount("acme"); c != 2 {
		t.Fatalf("token count = %d, want 2", c)
	}
	if c := v.TokenCount("globex"); c != 0 {
		t.Fatalf("other tenant token count = %d, want 0", c)
	}
}

func TestReformatKeepsRequestedParts(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	last4, err := v.Reformat(tok.Value, impl.KeepLast4)
	if err != nil {
		t.Fatalf("Reformat last4 returned error: %v", err)
	}
	if last4.Bin != "" || last4.Last4 != "5556" {
		t.Fatalf("reformat last4 = %+v, want empty bin and last4 5556", last4)
	}
	if strings.Contains(last4.Value, "400005") {
		t.Fatalf("reformat last4 still carries bin: %q", last4.Value)
	}
	if !strings.HasSuffix(last4.Value, ":5556") {
		t.Fatalf("reformat last4 lost suffix: %q", last4.Value)
	}
	both, err := v.Reformat(tok.Value, impl.KeepBoth)
	if err != nil {
		t.Fatalf("Reformat both returned error: %v", err)
	}
	if both.Bin != "400005" || both.Last4 != "5556" || both.Value != tok.Value {
		t.Fatalf("reformat both = %+v, want unchanged token %q", both, tok.Value)
	}
	none, err := v.Reformat(tok.Value, impl.KeepNone)
	if err != nil {
		t.Fatalf("Reformat none returned error: %v", err)
	}
	if none.Bin != "" || none.Last4 != "" || strings.HasSuffix(none.Value, ":5556") {
		t.Fatalf("reformat none still keeps parts: %+v", none)
	}
	if _, err := v.Reformat(tok.Value, "middle"); !errors.Is(err, impl.ErrInvalidKeep) {
		t.Fatalf("unsupported keep: got %v, want ErrInvalidKeep", err)
	}
	if _, err := v.Reformat("nonsense", impl.KeepBoth); !errors.Is(err, impl.ErrInvalidToken) {
		t.Fatalf("malformed token: got %v, want ErrInvalidToken", err)
	}
}

func TestAuditRecordsOrderAndDenials(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if _, err := v.Detokenize("acme", tok.Value, "support"); err != nil {
		t.Fatalf("Detokenize returned error: %v", err)
	}
	if _, err := v.Detokenize("acme", tok.Value, "dispute"); !errors.Is(err, impl.ErrPurposeDenied) {
		t.Fatalf("denied detokenize: got %v, want ErrPurposeDenied", err)
	}
	events, err := v.Audit("acme")
	if err != nil {
		t.Fatalf("Audit returned error: %v", err)
	}
	want := []string{impl.EventTokenize, impl.EventGrant, impl.EventDetokenize, impl.EventDenied}
	if len(events) != len(want) {
		t.Fatalf("audit length = %d, want %d (%+v)", len(events), len(want), events)
	}
	for i, kind := range want {
		if events[i].Kind != kind {
			t.Fatalf("audit[%d].Kind = %q, want %q", i, events[i].Kind, kind)
		}
		if events[i].Seq != i+1 {
			t.Fatalf("audit[%d].Seq = %d, want %d", i, events[i].Seq, i+1)
		}
	}
	if events[1].Subject != "alice" {
		t.Fatalf("grant event subject = %q, want alice", events[1].Subject)
	}
	if events[3].Purpose != "dispute" {
		t.Fatalf("denied event purpose = %q, want dispute", events[3].Purpose)
	}
	empty, err := v.Audit("globex")
	if err != nil {
		t.Fatalf("Audit of quiet tenant returned error: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("quiet tenant audit length = %d, want 0", len(empty))
	}
}

func TestSweepExpiresGrants(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if n := v.Sweep(vaultBase.Add(30 * time.Minute)); n != 0 {
		t.Fatalf("Sweep before expiry removed %d, want 0", n)
	}
	v.SetNow(vaultBase.Add(2 * time.Hour))
	if n := v.Sweep(vaultBase.Add(2 * time.Hour)); n != 1 {
		t.Fatalf("Sweep after expiry removed %d, want 1", n)
	}
	if n := v.Sweep(vaultBase.Add(2 * time.Hour)); n != 0 {
		t.Fatalf("second Sweep removed %d, want 0", n)
	}
	if _, err := v.Detokenize("acme", tok.Value, "support"); !errors.Is(err, impl.ErrPurposeDenied) {
		t.Fatalf("detokenize after sweep: got %v, want ErrPurposeDenied", err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	v := newVault(t)
	tok := mustToken(t, v, "acme", "4000056655665556")
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	snap, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}
	restored := impl.NewPanTokenVault(impl.VaultConfig{BinDigits: 6, MaxTokensPerTenant: 4, RewriteBatch: 2})
	restored.SetNow(vaultBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore returned error: %v", err)
	}
	p, err := restored.Detokenize("acme", tok.Value, "support")
	if err != nil {
		t.Fatalf("Detokenize after restore returned error: %v", err)
	}
	if p.Value != "4000056655665556" {
		t.Fatalf("restored pan = %q, want 4000056655665556", p.Value)
	}
	if c := restored.TokenCount("acme"); c != 1 {
		t.Fatalf("restored token count = %d, want 1", c)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore: got %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Detokenize("acme", tok.Value, "support"); err != nil {
		t.Fatalf("state was damaged by a rejected restore: %v", err)
	}
}

func TestRotateAdvancesEpoch(t *testing.T) {
	v := newVault(t)
	mustToken(t, v, "acme", "4000056655665556")
	mustToken(t, v, "acme", "4111111111111111")
	ep, err := v.Rotate("acme")
	if err != nil {
		t.Fatalf("Rotate returned error: %v", err)
	}
	if ep.Tenant != "acme" || ep.From != 1 || ep.To != 2 {
		t.Fatalf("epoch = %+v, want tenant acme from 1 to 2", ep)
	}
	if ep.Rewritten > 2 {
		t.Fatalf("rewritten = %d exceeds the batch ceiling 2", ep.Rewritten)
	}
	fresh := mustToken(t, v, "acme", "5555555555554444")
	if fresh.Epoch != 2 {
		t.Fatalf("token minted after rotation has epoch %d, want 2", fresh.Epoch)
	}
	if _, err := v.Rotate("globex"); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("rotate unknown tenant: got %v, want ErrUnknownTenant", err)
	}
}

func TestConcurrentTokenizeAndDetokenize(t *testing.T) {
	v := impl.NewPanTokenVault(impl.VaultConfig{BinDigits: 6, MaxTokensPerTenant: 16, RewriteBatch: 4})
	v.SetNow(vaultBase)
	if _, err := v.Grant("acme", "alice", []string{"support"}, time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	pans := []string{"4000056655665556", "4111111111111111", "5555555555554444", "378282246310005"}
	var wg sync.WaitGroup
	problems := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			pan := pans[i%len(pans)]
			tok, err := v.Tokenize("acme", pan, impl.Meta{Holder: "alice"})
			if err != nil {
				problems <- fmt.Errorf("goroutine %d tokenize: %w", i, err)
				return
			}
			p, err := v.Detokenize("acme", tok.Value, "support")
			if err != nil {
				problems <- fmt.Errorf("goroutine %d detokenize: %w", i, err)
				return
			}
			if p.Value != pan {
				problems <- fmt.Errorf("goroutine %d pan = %q, want %q", i, p.Value, pan)
			}
		}(i)
	}
	wg.Wait()
	close(problems)
	for err := range problems {
		t.Fatalf("concurrent tokenize/detokenize failed: %v", err)
	}
}
