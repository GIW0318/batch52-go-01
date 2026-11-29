package task

import (
	"errors"
	"reflect"
	"testing"
	"time"

	impl "gsb/batch52-go-game-other-05"
)

var entT0 = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

func newEntLedger(max int) *impl.EntitlementGrantLedger {
	l := impl.NewEntitlementGrantLedger(impl.LedgerConfig{MaxSourcesPerAccount: max})
	l.SetNow(entT0)
	return l
}

func purchaseGrant(account, entitlementID, sourceID string, grantedAt, expiresAt time.Time) impl.GrantInput {
	return impl.GrantInput{
		AccountID:     account,
		EntitlementID: entitlementID,
		SourceID:      sourceID,
		Kind:          impl.SourcePurchase,
		GrantedAt:     grantedAt,
		ExpiresAt:     expiresAt,
	}
}

func TestGrantRejectsBlankFields(t *testing.T) {
	l := newEntLedger(8)

	if err := l.Grant(impl.GrantInput{}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("Grant with empty input error = %v, want ErrInvalidGrant", err)
	}
	missingEntitlement := impl.GrantInput{AccountID: "a", SourceID: "s", Kind: impl.SourcePurchase, GrantedAt: entT0}
	if err := l.Grant(missingEntitlement); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("Grant without entitlement error = %v, want ErrInvalidGrant", err)
	}
}

func TestGrantRejectsUnknownSourceKind(t *testing.T) {
	l := newEntLedger(8)
	in := purchaseGrant("a", "skin", "s1", entT0, entT0.Add(24*time.Hour))
	in.Kind = "gift"

	if err := l.Grant(in); !errors.Is(err, impl.ErrInvalidSourceKind) {
		t.Fatalf("Grant with kind gift error = %v, want ErrInvalidSourceKind", err)
	}
}

func TestGrantEnforcesSourceLimit(t *testing.T) {
	l := newEntLedger(2)

	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, time.Time{})); err != nil {
		t.Fatalf("first Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, time.Time{})); err != nil {
		t.Fatalf("second Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "coins", "s3", entT0, time.Time{})); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("third Grant error = %v, want ErrSourceLimit", err)
	}
	if got := l.SourceCount("a"); got != 2 {
		t.Fatalf("SourceCount(a) = %d, want 2", got)
	}
}

func TestDuplicateGrantExtendsButNeverShortens(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("first Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, entT0.Add(20*24*time.Hour))); err != nil {
		t.Fatalf("extension Grant error = %v", err)
	}
	effective := l.Effective("a")
	if len(effective) != 1 {
		t.Fatalf("Effective(a) = %v, want exactly one entitlement", effective)
	}
	if !effective[0].ExpiresAt.Equal(entT0.Add(20 * 24 * time.Hour)) {
		t.Fatalf("Effective expiry = %v, want the extended expiry", effective[0].ExpiresAt)
	}
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, entT0.Add(5*24*time.Hour))); err != nil {
		t.Fatalf("shorter Grant error = %v", err)
	}
	effective = l.Effective("a")
	if !effective[0].ExpiresAt.Equal(entT0.Add(20 * 24 * time.Hour)) {
		t.Fatalf("Effective expiry after shorter grant = %v, want it unchanged", effective[0].ExpiresAt)
	}
	if got := l.SourceCount("a"); got != 1 {
		t.Fatalf("SourceCount(a) = %d, want 1 after duplicate grants", got)
	}
}

func TestPermanentEntitlementBeatsTimed(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, time.Time{})); err != nil {
		t.Fatalf("permanent Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "skin", "s2", entT0, entT0.Add(30*24*time.Hour))); err != nil {
		t.Fatalf("timed Grant error = %v", err)
	}

	effective := l.Effective("a")
	if len(effective) != 1 {
		t.Fatalf("Effective(a) = %v, want one merged entitlement", effective)
	}
	if !effective[0].Permanent {
		t.Fatalf("Effective(a)[0] = %+v, want permanent", effective[0])
	}
	if !effective[0].ExpiresAt.IsZero() {
		t.Fatalf("Effective expiry = %v, want zero for a permanent entitlement", effective[0].ExpiresAt)
	}
}

func TestTimedSourcesKeepLatestExpiry(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "pass", "s1", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("first Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, entT0.Add(20*24*time.Hour))); err != nil {
		t.Fatalf("second Grant error = %v", err)
	}

	effective := l.Effective("a")
	if len(effective) != 1 || effective[0].Permanent {
		t.Fatalf("Effective(a) = %v, want one timed entitlement", effective)
	}
	if !effective[0].ExpiresAt.Equal(entT0.Add(20 * 24 * time.Hour)) {
		t.Fatalf("Effective expiry = %v, want the latest expiry", effective[0].ExpiresAt)
	}
}

func TestRevokeIsIdempotentForLastSource(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("Grant error = %v", err)
	}

	first, err := l.Revoke("a", "skin", "s1")
	if err != nil {
		t.Fatalf("first Revoke error = %v", err)
	}
	if !first.Removed || first.StillEffective {
		t.Fatalf("first RevokeResult = %+v, want removed and no longer effective", first)
	}
	second, err := l.Revoke("a", "skin", "s1")
	if err != nil {
		t.Fatalf("second Revoke error = %v", err)
	}
	if second != first {
		t.Fatalf("second RevokeResult = %+v, want the same result as %+v", second, first)
	}
	if l.Has("a", "skin") {
		t.Fatal("Has(a, skin) still true after revoking the last source")
	}
}

func TestRevokeKeepsEntitlementWithRemainingSource(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "pass", "s1", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("first Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, entT0.Add(20*24*time.Hour))); err != nil {
		t.Fatalf("second Grant error = %v", err)
	}

	res, err := l.Revoke("a", "pass", "s1")
	if err != nil {
		t.Fatalf("Revoke error = %v", err)
	}
	if !res.StillEffective {
		t.Fatalf("RevokeResult = %+v, want still effective", res)
	}
	if !l.Has("a", "pass") {
		t.Fatal("Has(a, pass) false after revoking only one of two sources")
	}
	effective := l.Effective("a")
	if len(effective) != 1 || !effective[0].ExpiresAt.Equal(entT0.Add(20*24*time.Hour)) {
		t.Fatalf("Effective(a) = %v, want the remaining source expiry", effective)
	}
}

func TestRevokeUnknownSourceIsRejected(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("Grant error = %v", err)
	}

	if _, err := l.Revoke("a", "skin", "ghost"); !errors.Is(err, impl.ErrSourceNotFound) {
		t.Fatalf("Revoke of unknown source error = %v, want ErrSourceNotFound", err)
	}
	if !l.Has("a", "skin") {
		t.Fatal("Has(a, skin) false after a rejected revoke")
	}
}

func TestSubscriptionRenewalKeepsContinuousCoverage(t *testing.T) {
	l := newEntLedger(8)
	period := 30 * 24 * time.Hour
	first := impl.GrantInput{
		AccountID:     "a",
		EntitlementID: "pass",
		SourceID:      "sub",
		Kind:          impl.SourceSubscription,
		GrantedAt:     entT0,
		Period:        period,
	}
	if err := l.Grant(first); err != nil {
		t.Fatalf("first subscription Grant error = %v", err)
	}
	renewal := first
	renewal.GrantedAt = entT0.Add(period - 12*time.Hour)
	if err := l.Grant(renewal); err != nil {
		t.Fatalf("renewal Grant error = %v", err)
	}

	l.SetNow(entT0.Add(period + time.Second))
	if !l.Has("a", "pass") {
		t.Fatal("Has(a, pass) false right after the first period, want continuous coverage")
	}
	effective := l.Effective("a")
	if len(effective) != 1 {
		t.Fatalf("Effective(a) = %v, want one entitlement", effective)
	}
	if !effective[0].ExpiresAt.Equal(entT0.Add(2 * period)) {
		t.Fatalf("Effective expiry = %v, want the renewal stacked on the old expiry", effective[0].ExpiresAt)
	}
}

func TestExpireRemovesOnlyPassedTimedSources(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "short", "s1", entT0, entT0.Add(time.Hour))); err != nil {
		t.Fatalf("short Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "forever", "s2", entT0, time.Time{})); err != nil {
		t.Fatalf("permanent Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "later", "s3", entT0, entT0.Add(48*time.Hour))); err != nil {
		t.Fatalf("later Grant error = %v", err)
	}

	l.SetNow(entT0.Add(2 * time.Hour))
	if got := l.Expire(entT0.Add(2 * time.Hour)); got != 1 {
		t.Fatalf("Expire removed %d sources, want 1", got)
	}
	if l.Has("a", "short") {
		t.Fatal("Has(a, short) true after expiry")
	}
	if !l.Has("a", "forever") || !l.Has("a", "later") {
		t.Fatal("Expire removed a permanent or future source")
	}
	if got := l.SourceCount("a"); got != 2 {
		t.Fatalf("SourceCount(a) = %d, want 2", got)
	}
}

func TestFamilySourceIsNotTransferable(t *testing.T) {
	l := newEntLedger(8)
	family := impl.GrantInput{
		AccountID:     "a",
		EntitlementID: "skin",
		SourceID:      "family:owner",
		Kind:          impl.SourceFamily,
		GrantedAt:     entT0,
		ExpiresAt:     entT0.Add(30 * 24 * time.Hour),
	}
	if err := l.Grant(family); err != nil {
		t.Fatalf("family Grant error = %v", err)
	}
	ok, err := l.Transferable("a", "skin")
	if err != nil {
		t.Fatalf("Transferable(family skin) error = %v", err)
	}
	if ok {
		t.Fatal("Transferable(a, skin) = true for a family source")
	}

	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, time.Time{})); err != nil {
		t.Fatalf("purchase Grant error = %v", err)
	}
	ok, err = l.Transferable("a", "pass")
	if err != nil {
		t.Fatalf("Transferable(pass) error = %v", err)
	}
	if !ok {
		t.Fatal("Transferable(a, pass) = false for a purchase source")
	}
}

func TestLeaveFamilyMarksSourceReadOnly(t *testing.T) {
	l := newEntLedger(8)
	family := impl.GrantInput{
		AccountID:     "a",
		EntitlementID: "skin",
		SourceID:      "family:owner",
		Kind:          impl.SourceFamily,
		GrantedAt:     entT0,
		ExpiresAt:     entT0.Add(30 * 24 * time.Hour),
	}
	if err := l.Grant(family); err != nil {
		t.Fatalf("family Grant error = %v", err)
	}

	if err := l.LeaveFamily("a", "family:owner", "skin"); err != nil {
		t.Fatalf("LeaveFamily error = %v", err)
	}
	if l.Has("a", "skin") {
		t.Fatal("Has(a, skin) true after leaving the family share")
	}
	refs := l.Sources("a", "skin")
	if len(refs) != 1 {
		t.Fatalf("Sources(a, skin) = %v, want the retained read-only record", refs)
	}
	if !refs[0].ReadOnly || refs[0].Active {
		t.Fatalf("Sources(a, skin)[0] = %+v, want read only and inactive", refs[0])
	}
}

func TestReconcileReportsBothDirections(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, time.Time{})); err != nil {
		t.Fatalf("skin Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, entT0.Add(30*24*time.Hour))); err != nil {
		t.Fatalf("pass Grant error = %v", err)
	}

	report, err := l.Reconcile("a", []string{"pass", "coins"})
	if err != nil {
		t.Fatalf("Reconcile error = %v", err)
	}
	if !reflect.DeepEqual(report.MissingOnPlatform, []string{"skin"}) {
		t.Fatalf("MissingOnPlatform = %v, want [skin]", report.MissingOnPlatform)
	}
	if !reflect.DeepEqual(report.MissingInLedger, []string{"coins"}) {
		t.Fatalf("MissingInLedger = %v, want [coins]", report.MissingInLedger)
	}
}

func TestSnapshotRestoreRebuildsExpiryIndex(t *testing.T) {
	l := newEntLedger(8)
	if err := l.Grant(purchaseGrant("a", "skin", "s1", entT0, time.Time{})); err != nil {
		t.Fatalf("skin Grant error = %v", err)
	}
	if err := l.Grant(purchaseGrant("a", "pass", "s2", entT0, entT0.Add(10*24*time.Hour))); err != nil {
		t.Fatalf("pass Grant error = %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v", err)
	}

	if _, err := l.Revoke("a", "skin", "s1"); err != nil {
		t.Fatalf("Revoke before Restore error = %v", err)
	}
	l.SetNow(entT0.Add(11 * 24 * time.Hour))
	if got := l.Expire(entT0.Add(11 * 24 * time.Hour)); got != 1 {
		t.Fatalf("Expire before Restore removed %d, want 1", got)
	}

	restored := newEntLedger(8)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	restored.SetNow(entT0.Add(time.Hour))
	if !restored.Has("a", "skin") || !restored.Has("a", "pass") {
		t.Fatal("Restore did not bring back the saved sources")
	}
	if got := restored.Expire(entT0.Add(11 * 24 * time.Hour)); got != 1 {
		t.Fatalf("Expire after Restore removed %d, want 1 rebuilt from the source table", got)
	}
	if restored.Has("a", "pass") {
		t.Fatal("Has(a, pass) true after expiry following Restore")
	}
	if !restored.Has("a", "skin") {
		t.Fatal("Has(a, skin) false, want the permanent source kept")
	}
}
