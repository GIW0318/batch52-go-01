package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth2-02"
)

var vaultNow = time.Date(2026, 11, 25, 10, 15, 0, 0, time.UTC)

const (
	testIssuer = "https://idp.example/metadata"
	testACS    = "https://sp.example/saml/acs"
)

func vaultConfig() impl.VaultConfig {
	return impl.VaultConfig{
		ArtifactTTL:            5 * time.Minute,
		MaxPerIssuer:           3,
		TombstoneTTL:           10 * time.Minute,
		MaxTombstonesPerIssuer: 8,
	}
}

func newVault(t *testing.T) *impl.SamlArtifactVault {
	t.Helper()
	v := impl.NewSamlArtifactVault(vaultConfig())
	v.SetNow(vaultNow)
	return v
}

func issueArtifact(t *testing.T, v *impl.SamlArtifactVault, issuer, requestID, assertionID string) impl.Artifact {
	t.Helper()
	artifact, err := v.Issue(issuer, testACS, requestID, assertionID, "user-a")
	if err != nil {
		t.Fatalf("Issue(%s) failed: %v", assertionID, err)
	}
	return artifact
}

func TestIssueValidatesBinding(t *testing.T) {
	v := newVault(t)

	if _, err := v.Issue("  ", testACS, "req-1", "assert-1", "user-a"); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("blank issuer error = %v, want ErrInvalidIssuer", err)
	}
	if _, err := v.Issue(testIssuer, "http://sp.example/saml/acs", "req-1", "assert-1", "user-a"); !errors.Is(err, impl.ErrInvalidACS) {
		t.Fatalf("plain http acs error = %v, want ErrInvalidACS", err)
	}
	if _, err := v.Issue(testIssuer, testACS, "req-1", "", "user-a"); !errors.Is(err, impl.ErrInvalidAssertion) {
		t.Fatalf("blank assertion error = %v, want ErrInvalidAssertion", err)
	}
	if _, err := v.Issue(testIssuer, testACS, "req-1", "assert-1", "   "); !errors.Is(err, impl.ErrInvalidAssertion) {
		t.Fatalf("blank subject error = %v, want ErrInvalidAssertion", err)
	}
}

func TestIssueBuildsArtifact(t *testing.T) {
	v := newVault(t)

	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")
	if len(artifact.ID) < 6 || artifact.ID[:6] != "SAML2-" {
		t.Fatalf("artifact id = %q, want a SAML2 prefixed id", artifact.ID)
	}
	if artifact.Type != impl.ArtifactTypeSAML2 {
		t.Fatalf("artifact type = %q, want %q", artifact.Type, impl.ArtifactTypeSAML2)
	}
	if artifact.Issuer != testIssuer || artifact.ACS != testACS || artifact.RequestID != "req-1" {
		t.Fatalf("artifact binding = %+v", artifact)
	}
	if artifact.AssertionID != "assert-1" || artifact.Subject != "user-a" {
		t.Fatalf("artifact assertion = %+v", artifact)
	}
	if len(artifact.Digest) != 64 {
		t.Fatalf("digest length = %d, want 64 hex characters", len(artifact.Digest))
	}
	if !artifact.ExpiresAt.Equal(vaultNow.Add(5 * time.Minute)) {
		t.Fatalf("expiry = %v, want %v", artifact.ExpiresAt, vaultNow.Add(5*time.Minute))
	}
	if artifact.Redeemed {
		t.Fatal("fresh artifact marked redeemed")
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.State != impl.StatePending {
		t.Fatalf("peek = %+v ok=%v, want pending", state, ok)
	}
	if state.Remaining != 5*time.Minute {
		t.Fatalf("remaining = %v, want 5m", state.Remaining)
	}
}

func TestIssueEnforcesPerIssuerCapacity(t *testing.T) {
	cfg := vaultConfig()
	cfg.MaxPerIssuer = 2
	v := impl.NewSamlArtifactVault(cfg)
	v.SetNow(vaultNow)

	issueArtifact(t, v, testIssuer, "req-1", "assert-1")
	issueArtifact(t, v, testIssuer, "req-2", "assert-2")
	if _, err := v.Issue(testIssuer, testACS, "req-3", "assert-3", "user-a"); !errors.Is(err, impl.ErrIssuerCapacity) {
		t.Fatalf("third issue error = %v, want ErrIssuerCapacity", err)
	}
	if _, err := v.Issue("https://other.example/metadata", testACS, "req-4", "assert-4", "user-b"); err != nil {
		t.Fatalf("issue for another issuer failed: %v", err)
	}
	if _, err := v.Issue(testIssuer, testACS, "req-5", "assert-5", "user-a"); !errors.Is(err, impl.ErrIssuerCapacity) {
		t.Fatalf("capacity leaked to another issue, error = %v, want ErrIssuerCapacity", err)
	}
}

func TestResolveReturnsAssertionOnce(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	assertion, err := v.Resolve(artifact.ID, testIssuer, testACS)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if assertion.ArtifactID != artifact.ID || assertion.AssertionID != "assert-1" || assertion.Subject != "user-a" {
		t.Fatalf("assertion = %+v", assertion)
	}
	if assertion.Digest != artifact.Digest {
		t.Fatalf("assertion digest = %q, want %q", assertion.Digest, artifact.Digest)
	}
	if assertion.Remaining != 5*time.Minute {
		t.Fatalf("assertion remaining = %v, want 5m", assertion.Remaining)
	}
	if !assertion.ConsumedAt.Equal(vaultNow) {
		t.Fatalf("consumed at = %v, want %v", assertion.ConsumedAt, vaultNow)
	}

	again, err := v.Resolve(artifact.ID, testIssuer, testACS)
	if !errors.Is(err, impl.ErrArtifactRedeemed) {
		t.Fatalf("second Resolve error = %v, want ErrArtifactRedeemed", err)
	}
	if again.AssertionID != "" || again.Subject != "" {
		t.Fatalf("second Resolve leaked assertion %+v", again)
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.State != impl.StateRedeemed {
		t.Fatalf("peek after Resolve = %+v ok=%v, want redeemed", state, ok)
	}
}

func TestResolveRejectsUnknownArtifact(t *testing.T) {
	v := newVault(t)

	_, err := v.Resolve("SAML2-unknown", testIssuer, testACS)
	if !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("unknown artifact error = %v, want ErrArtifactUnknown", err)
	}
}

func TestResolveRejectsTypeMismatch(t *testing.T) {
	v := newVault(t)
	issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	_, err := v.Resolve("SAML1-deadbeef", testIssuer, testACS)
	if !errors.Is(err, impl.ErrArtifactType) {
		t.Fatalf("SAML1 artifact error = %v, want ErrArtifactType", err)
	}
}

func TestResolveRejectsIssuerMismatchWithoutConsuming(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	if _, err := v.Resolve(artifact.ID, "https://evil.example/metadata", testACS); !errors.Is(err, impl.ErrIssuerMismatch) {
		t.Fatalf("issuer mismatch error = %v, want ErrIssuerMismatch", err)
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.State != impl.StatePending {
		t.Fatalf("artifact consumed by issuer mismatch, state = %+v ok=%v", state, ok)
	}
	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve after issuer mismatch failed: %v", err)
	}
}

func TestResolveRejectsACSMismatchWithoutConsuming(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	if _, err := v.Resolve(artifact.ID, testIssuer, "https://sp.example/other/acs"); !errors.Is(err, impl.ErrACSMismatch) {
		t.Fatalf("acs mismatch error = %v, want ErrACSMismatch", err)
	}
	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve after acs mismatch failed: %v", err)
	}
}

func TestResolveRejectsExpiredArtifact(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")
	v.SetNow(vaultNow.Add(6 * time.Minute))

	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); !errors.Is(err, impl.ErrArtifactExpired) {
		t.Fatalf("expired artifact error = %v, want ErrArtifactExpired", err)
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.State != impl.StateExpired {
		t.Fatalf("peek expired = %+v ok=%v, want expired", state, ok)
	}
	if state.Remaining != 0 {
		t.Fatalf("expired remaining = %v, want 0", state.Remaining)
	}
}

func TestResolveRequiresBoundRequest(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "", "assert-1")

	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); !errors.Is(err, impl.ErrRequestIDRequired) {
		t.Fatalf("unbound artifact error = %v, want ErrRequestIDRequired", err)
	}
	if err := v.BindRequest(artifact.ID, "req-9"); err != nil {
		t.Fatalf("BindRequest failed: %v", err)
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.RequestID != "req-9" {
		t.Fatalf("bound request id = %+v ok=%v, want req-9", state, ok)
	}
	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve after BindRequest failed: %v", err)
	}
}

func TestBindRequestOnlyOnce(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	if err := v.BindRequest(artifact.ID, "req-2"); !errors.Is(err, impl.ErrRequestAlreadyBound) {
		t.Fatalf("second bind error = %v, want ErrRequestAlreadyBound", err)
	}
	if err := v.BindRequest(artifact.ID, " "); !errors.Is(err, impl.ErrRequestIDRequired) {
		t.Fatalf("blank bind error = %v, want ErrRequestIDRequired", err)
	}
}

func TestPeekDoesNotConsumeArtifact(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	for i := 0; i < 2; i++ {
		state, ok := v.Peek(artifact.ID)
		if !ok || state.State != impl.StatePending || state.Issuer != testIssuer {
			t.Fatalf("peek %d = %+v ok=%v, want pending", i, state, ok)
		}
	}
	if _, err := v.Resolve(artifact.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve after peeks failed: %v", err)
	}
	state, ok := v.Peek(artifact.ID)
	if !ok || state.State != impl.StateRedeemed {
		t.Fatalf("peek after Resolve = %+v ok=%v, want redeemed", state, ok)
	}
}

func TestConcurrentResolveHasSingleWinner(t *testing.T) {
	v := newVault(t)
	artifact := issueArtifact(t, v, testIssuer, "req-1", "assert-1")

	const workers = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	losers := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assertion, err := v.Resolve(artifact.ID, testIssuer, testACS)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
				if assertion.Digest != artifact.Digest {
					t.Errorf("winner digest = %q, want %q", assertion.Digest, artifact.Digest)
				}
			case errors.Is(err, impl.ErrArtifactRedeemed):
				losers++
				if assertion.AssertionID != "" {
					t.Errorf("loser received assertion %+v", assertion)
				}
			default:
				t.Errorf("unexpected resolve error: %v", err)
			}
		}()
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("resolve winners = %d, want exactly 1", winners)
	}
	if losers != workers-1 {
		t.Fatalf("redeemed losers = %d, want %d", losers, workers-1)
	}
}

func TestReapRemovesExpiredEntries(t *testing.T) {
	v := newVault(t)
	first := issueArtifact(t, v, testIssuer, "req-1", "assert-1")
	issueArtifact(t, v, testIssuer, "req-2", "assert-2")
	v.SetNow(vaultNow.Add(6 * time.Minute))

	report, err := v.Reap(vaultNow.Add(6 * time.Minute))
	if err != nil {
		t.Fatalf("Reap failed: %v", err)
	}
	if report.Expired != 2 {
		t.Fatalf("reaped expired = %d, want 2", report.Expired)
	}
	if report.Remaining != 0 {
		t.Fatalf("remaining after reap = %d, want 0", report.Remaining)
	}
	if _, ok := v.Peek(first.ID); ok {
		t.Fatal("reaped artifact still visible")
	}
	if _, err := v.Issue(testIssuer, testACS, "req-3", "assert-3", "user-a"); err != nil {
		t.Fatalf("issue after reap failed: %v", err)
	}
}

func TestSnapshotRestoreKeepsTombstoneAndPending(t *testing.T) {
	v := newVault(t)
	redeemed := issueArtifact(t, v, testIssuer, "req-1", "assert-1")
	pending := issueArtifact(t, v, testIssuer, "req-2", "assert-2")
	if _, err := v.Resolve(redeemed.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewSamlArtifactVault(vaultConfig())
	restored.SetNow(vaultNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Resolve(redeemed.ID, testIssuer, testACS); !errors.Is(err, impl.ErrArtifactRedeemed) {
		t.Fatalf("redeemed tombstone lost, error = %v", err)
	}
	if err := restored.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken payload error = %v, want ErrBadSnapshot", err)
	}
	state, ok := restored.Peek(pending.ID)
	if !ok || state.State != impl.StatePending {
		t.Fatalf("pending artifact damaged by rejected Restore: %+v ok=%v", state, ok)
	}
	if _, err := restored.Resolve(pending.ID, testIssuer, testACS); err != nil {
		t.Fatalf("Resolve of pending artifact after Restore failed: %v", err)
	}
}
