package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other2-01"
)

var registerNow = time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)

func newRegister() *impl.RiskExceptionRegister {
	return impl.NewRiskExceptionRegister(impl.RegisterConfig{
		MaxRenewals: 2,
		GracePeriod: 48 * time.Hour,
	})
}

func baseRequest() impl.ExceptionRequest {
	return impl.ExceptionRequest{
		RiskIDs:      []string{"RISK-1"},
		Assets:       []string{"asset-1"},
		Compensating: []string{"waf-block"},
		Owner:        "team-pay",
		RequestedAt:  registerNow,
		ExpiresAt:    registerNow.Add(24 * time.Hour),
	}
}

func approvedException(t *testing.T, r *impl.RiskExceptionRegister, req impl.ExceptionRequest) impl.Exception {
	t.Helper()
	ex, err := r.Submit(req)
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if _, err := r.Approve(ex.ID, "alice", req.RequestedAt); err != nil {
		t.Fatalf("first Approve failed: %v", err)
	}
	approved, err := r.Approve(ex.ID, "bob", req.RequestedAt)
	if err != nil {
		t.Fatalf("second Approve failed: %v", err)
	}
	if approved.State != impl.ExceptionApproved {
		t.Fatalf("approved state = %q, want %q", approved.State, impl.ExceptionApproved)
	}
	return approved
}

func TestSubmitValidatesRiskScopeAndCompensation(t *testing.T) {
	r := newRegister()

	noRisk := baseRequest()
	noRisk.RiskIDs = nil
	if _, err := r.Submit(noRisk); !errors.Is(err, impl.ErrInvalidRisk) {
		t.Fatalf("submit without risk id error = %v, want ErrInvalidRisk", err)
	}

	noScope := baseRequest()
	noScope.Assets = nil
	noScope.Tags = nil
	if _, err := r.Submit(noScope); !errors.Is(err, impl.ErrInvalidScope) {
		t.Fatalf("submit without scope error = %v, want ErrInvalidScope", err)
	}

	noMeasure := baseRequest()
	noMeasure.Compensating = nil
	if _, err := r.Submit(noMeasure); !errors.Is(err, impl.ErrMissingCompensation) {
		t.Fatalf("submit without compensation error = %v, want ErrMissingCompensation", err)
	}
}

func TestSubmitRejectsPastExpiry(t *testing.T) {
	r := newRegister()
	req := baseRequest()
	req.ExpiresAt = registerNow.Add(-time.Minute)

	if _, err := r.Submit(req); !errors.Is(err, impl.ErrInvalidExpiry) {
		t.Fatalf("submit with past expiry error = %v, want ErrInvalidExpiry", err)
	}
}

func TestApproveRequiresTwoDistinctApprovers(t *testing.T) {
	r := newRegister()
	ex, err := r.Submit(baseRequest())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if _, err := r.Approve(ex.ID, "  ", registerNow); !errors.Is(err, impl.ErrInvalidApprover) {
		t.Fatalf("blank approver error = %v, want ErrInvalidApprover", err)
	}

	first, err := r.Approve(ex.ID, "alice", registerNow)
	if err != nil {
		t.Fatalf("first Approve failed: %v", err)
	}
	if first.State != impl.ExceptionPendingSecond {
		t.Fatalf("state after first approval = %q, want %q", first.State, impl.ExceptionPendingSecond)
	}

	if _, err := r.Approve(ex.ID, "alice", registerNow); !errors.Is(err, impl.ErrDuplicateApprover) {
		t.Fatalf("duplicate approver error = %v, want ErrDuplicateApprover", err)
	}

	second, err := r.Approve(ex.ID, "bob", registerNow)
	if err != nil {
		t.Fatalf("second Approve failed: %v", err)
	}
	if second.State != impl.ExceptionApproved {
		t.Fatalf("state after second approval = %q, want %q", second.State, impl.ExceptionApproved)
	}
	if len(second.Approvals) != 2 {
		t.Fatalf("approval count = %d, want 2", len(second.Approvals))
	}
}

func TestMatchRequiresApproval(t *testing.T) {
	r := newRegister()
	ex, err := r.Submit(baseRequest())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if _, ok := r.Match("asset-1", "RISK-1"); ok {
		t.Fatal("pending exception must not match")
	}

	if _, err := r.Approve(ex.ID, "alice", registerNow); err != nil {
		t.Fatalf("first Approve failed: %v", err)
	}
	if _, err := r.Approve(ex.ID, "bob", registerNow); err != nil {
		t.Fatalf("second Approve failed: %v", err)
	}

	got, ok := r.Match("asset-1", "RISK-1")
	if !ok {
		t.Fatal("approved exception did not match its own asset and risk")
	}
	if got.ID != ex.ID {
		t.Fatalf("matched exception id = %q, want %q", got.ID, ex.ID)
	}
}

func TestMatchByTagScope(t *testing.T) {
	r := newRegister()
	req := baseRequest()
	req.Assets = nil
	req.Tags = []string{"pci"}
	ex := approvedException(t, r, req)

	if err := r.SetAssetTags("db-7", []string{"pci"}); err != nil {
		t.Fatalf("SetAssetTags failed: %v", err)
	}

	got, ok := r.Match("db-7", "RISK-1")
	if !ok {
		t.Fatal("asset carrying the scoped tag did not match")
	}
	if got.ID != ex.ID {
		t.Fatalf("matched exception id = %q, want %q", got.ID, ex.ID)
	}
}

func TestMatchPrefersExactAssetScope(t *testing.T) {
	r := newRegister()

	tagReq := baseRequest()
	tagReq.Assets = nil
	tagReq.Tags = []string{"pci"}
	tagEx := approvedException(t, r, tagReq)

	assetEx := approvedException(t, r, baseRequest())

	if tagEx.ID == assetEx.ID {
		t.Fatalf("tag scope and exact asset scope collapsed into one record %q", tagEx.ID)
	}
	if err := r.SetAssetTags("asset-1", []string{"pci"}); err != nil {
		t.Fatalf("SetAssetTags failed: %v", err)
	}

	got, ok := r.Match("asset-1", "RISK-1")
	if !ok {
		t.Fatal("no exception matched asset-1")
	}
	if got.ID != assetEx.ID {
		t.Fatalf("most specific match = %q, want exact asset record %q", got.ID, assetEx.ID)
	}
}

func TestMatchRejectsOtherRisk(t *testing.T) {
	r := newRegister()
	approvedException(t, r, baseRequest())

	if _, ok := r.Match("asset-1", "RISK-1"); !ok {
		t.Fatal("approved exception did not match its own risk")
	}
	if _, ok := r.Match("asset-1", "RISK-9"); ok {
		t.Fatal("exception matched an unrelated risk id")
	}
}

func TestDuplicateSubmitMergesIntoExisting(t *testing.T) {
	r := newRegister()
	first, err := r.Submit(baseRequest())
	if err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}

	second, err := r.Submit(baseRequest())
	if err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate submit created %q, want merge into %q", second.ID, first.ID)
	}
	if second.Generation != first.Generation {
		t.Fatalf("duplicate submit changed generation to %d, want %d", second.Generation, first.Generation)
	}
	if len(second.Assets) != 1 {
		t.Fatalf("merged asset list = %v, want one deduplicated asset", second.Assets)
	}
	if len(second.Compensating) != 1 {
		t.Fatalf("merged compensating list = %v, want one deduplicated measure", second.Compensating)
	}
}

func TestExpireStopsMatchingImmediately(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	if _, ok := r.Match("asset-1", "RISK-1"); !ok {
		t.Fatal("fresh approved exception did not match")
	}

	expireAt := ex.ExpiresAt.Add(time.Second)
	r.SetNow(expireAt)
	if n := r.ExpireAt(expireAt); n != 1 {
		t.Fatalf("ExpireAt returned %d, want 1", n)
	}
	if _, ok := r.Match("asset-1", "RISK-1"); ok {
		t.Fatal("expired exception still matched")
	}
	stored, ok := r.Get(ex.ID)
	if !ok {
		t.Fatalf("expired record %q disappeared", ex.ID)
	}
	if stored.State != impl.ExceptionExpired {
		t.Fatalf("state after expiry = %q, want %q", stored.State, impl.ExceptionExpired)
	}
}

func TestGracePeriodDoesNotExtendMatching(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	graceAt := ex.ExpiresAt.Add(time.Minute)
	r.SetNow(graceAt)
	if n := r.ExpireAt(graceAt); n != 1 {
		t.Fatalf("ExpireAt inside grace returned %d, want 1", n)
	}
	if _, ok := r.Match("asset-1", "RISK-1"); ok {
		t.Fatal("grace period extended matching past expiry")
	}
}

func TestRenewKeepsGenerationChain(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	renewAt := registerNow.Add(time.Hour)
	newExpiry := ex.ExpiresAt.Add(24 * time.Hour)
	r.SetNow(renewAt)
	renewed, err := r.Renew(ex.ID, "carol", renewAt, newExpiry)
	if err != nil {
		t.Fatalf("Renew failed: %v", err)
	}
	if renewed.Generation != ex.Generation+1 {
		t.Fatalf("generation after renewal = %d, want %d", renewed.Generation, ex.Generation+1)
	}
	if !renewed.EffectiveFrom.Equal(ex.ExpiresAt) {
		t.Fatalf("renewed effective from = %v, want old expiry %v", renewed.EffectiveFrom, ex.ExpiresAt)
	}
	if !renewed.ExpiresAt.Equal(newExpiry) {
		t.Fatalf("renewed expiry = %v, want %v", renewed.ExpiresAt, newExpiry)
	}
	if history := r.History(ex.ID); len(history) != 2 {
		t.Fatalf("renewal history length = %d, want 2", len(history))
	}
}

func TestRenewRespectsLimit(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	renewAt := registerNow.Add(time.Hour)
	expiry := ex.ExpiresAt
	for i := 0; i < 2; i++ {
		next, err := r.Renew(ex.ID, "carol", renewAt, expiry.Add(24*time.Hour))
		if err != nil {
			t.Fatalf("renewal %d failed: %v", i+1, err)
		}
		expiry = next.ExpiresAt
		renewAt = renewAt.Add(time.Hour)
	}

	if _, err := r.Renew(ex.ID, "carol", renewAt, expiry.Add(24*time.Hour)); !errors.Is(err, impl.ErrRenewalLimit) {
		t.Fatalf("third renewal error = %v, want ErrRenewalLimit", err)
	}
}

func TestRevokeStopsMatching(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	revokeAt := registerNow.Add(time.Hour)
	if err := r.Revoke(ex.ID, "secops", "asset decommissioned", revokeAt); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, ok := r.Match("asset-1", "RISK-1"); ok {
		t.Fatal("revoked exception still matched")
	}
	stored, ok := r.Get(ex.ID)
	if !ok {
		t.Fatalf("revoked record %q disappeared", ex.ID)
	}
	if stored.State != impl.ExceptionRevoked {
		t.Fatalf("state after revoke = %q, want %q", stored.State, impl.ExceptionRevoked)
	}
	if err := r.Revoke(ex.ID, "secops", "again", revokeAt); !errors.Is(err, impl.ErrAlreadyRevoked) {
		t.Fatalf("second Revoke error = %v, want ErrAlreadyRevoked", err)
	}
}

func TestConcurrentApproveSingleWinner(t *testing.T) {
	r := newRegister()
	ex, err := r.Submit(baseRequest())
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if _, err := r.Approve(ex.ID, "alice", registerNow); err != nil {
		t.Fatalf("first Approve failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var winners int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if _, err := r.Approve(ex.ID, fmt.Sprintf("signer-%d", idx), registerNow); err == nil {
				atomic.AddInt32(&winners, 1)
			}
		}(i)
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent second approvers = %d, want exactly 1", winners)
	}
	stored, ok := r.Get(ex.ID)
	if !ok {
		t.Fatalf("record %q disappeared after concurrent approval", ex.ID)
	}
	if stored.State != impl.ExceptionApproved || len(stored.Approvals) != 2 {
		t.Fatalf("record after concurrent approval = state %q approvals %v", stored.State, stored.Approvals)
	}
}

func TestSnapshotRestorePreservesChainAndMatch(t *testing.T) {
	r := newRegister()
	ex := approvedException(t, r, baseRequest())

	renewAt := registerNow.Add(time.Hour)
	newExpiry := ex.ExpiresAt.Add(24 * time.Hour)
	r.SetNow(renewAt)
	renewed, err := r.Renew(ex.ID, "carol", renewAt, newExpiry)
	if err != nil {
		t.Fatalf("Renew failed: %v", err)
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewRiskExceptionRegister(impl.RegisterConfig{MaxRenewals: 2, GracePeriod: 48 * time.Hour})
	restored.SetNow(registerNow.Add(2 * time.Hour))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	stored, ok := restored.Get(ex.ID)
	if !ok {
		t.Fatalf("restored record %q missing", ex.ID)
	}
	if stored.Generation != renewed.Generation {
		t.Fatalf("restored generation = %d, want %d", stored.Generation, renewed.Generation)
	}
	if _, ok := restored.Match("asset-1", "RISK-1"); !ok {
		t.Fatal("restored exception no longer matches")
	}
	if history := restored.History(ex.ID); len(history) != 2 {
		t.Fatalf("restored history length = %d, want 2", len(history))
	}
}
