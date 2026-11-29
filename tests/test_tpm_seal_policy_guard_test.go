package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys2-05"
)

var tpmNow = time.Date(2026, 11, 27, 7, 30, 0, 0, time.UTC)

func newTpm(t *testing.T) *impl.TpmSealPolicyGuard {
	t.Helper()
	g := impl.NewTpmSealPolicyGuard(impl.GuardConfig{
		MaxAttempts:       5,
		GlobalMaxAttempts: 50,
		LockoutWindow:     time.Minute,
		MaxRecordsPerUser: 2,
	})
	g.SetNow(tpmNow)
	return g
}

func mustPcr(t *testing.T, g *impl.TpmSealPolicyGuard, index int, digest string) {
	t.Helper()
	if err := g.SetPcr(index, digest); err != nil {
		t.Fatalf("SetPcr(%d) failed: %v", index, err)
	}
}

func sealRecord(t *testing.T, g *impl.TpmSealPolicyGuard, id, user string, pcrs map[int]string) impl.SealRecord {
	t.Helper()
	rec, err := g.Seal(impl.SealRequest{
		RecordID: id,
		User:     user,
		PCRs:     pcrs,
		Payload:  []byte("top-secret-" + id),
	})
	if err != nil {
		t.Fatalf("Seal(%s) failed: %v", id, err)
	}
	return rec
}

func TestPolicyRejectsZeroMinAuth(t *testing.T) {
	g := newTpm(t)

	if err := g.Policy(impl.PolicySpec{ID: "bad", MinAuth: 0, AllowedAuth: []string{"password"}}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero min auth error = %v, want ErrInvalidPolicy", err)
	}
	if err := g.Policy(impl.PolicySpec{ID: "bad", MinAuth: 2, AllowedAuth: []string{"password"}}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("min auth above allowed error = %v, want ErrInvalidPolicy", err)
	}
	good := impl.PolicySpec{ID: "good", MinAuth: 1, AllowedAuth: []string{"password"}}
	if err := g.Policy(good); err != nil {
		t.Fatalf("valid Policy failed: %v", err)
	}
	if err := g.Policy(good); !errors.Is(err, impl.ErrDuplicatePolicy) {
		t.Fatalf("duplicate policy error = %v, want ErrDuplicatePolicy", err)
	}
}

func TestSealRejectsDuplicateRecordID(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})

	_, err := g.Seal(impl.SealRequest{RecordID: "rec-1", User: "bob", PCRs: map[int]string{0: "aaa"}, Payload: []byte("x")})
	if !errors.Is(err, impl.ErrDuplicateRecord) {
		t.Fatalf("duplicate record error = %v, want ErrDuplicateRecord", err)
	}
	if got := g.Usage("bob"); got != 0 {
		t.Fatalf("Usage(bob) = %d, want 0", got)
	}
}

func TestSealRequiresRegisteredPolicy(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")

	_, err := g.Seal(impl.SealRequest{
		RecordID:  "rec-1",
		User:      "alice",
		PCRs:      map[int]string{0: "aaa"},
		PolicyID:  "missing",
		AuthCount: 1,
		Payload:   []byte("x"),
	})
	if !errors.Is(err, impl.ErrUnknownPolicy) {
		t.Fatalf("unknown policy error = %v, want ErrUnknownPolicy", err)
	}
}

func TestSealEnforcesPerUserQuota(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})
	sealRecord(t, g, "rec-2", "alice", map[int]string{0: "aaa"})

	_, err := g.Seal(impl.SealRequest{RecordID: "rec-3", User: "alice", PCRs: map[int]string{0: "aaa"}, Payload: []byte("x")})
	if !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("quota error = %v, want ErrQuotaExceeded", err)
	}
	if got := g.Usage("alice"); got != 2 {
		t.Fatalf("Usage(alice) = %d, want 2", got)
	}
	if _, ok := g.Lookup("rec-1"); !ok {
		t.Fatalf("existing record was evicted by quota rejection")
	}
}

func TestUnsealSucceedsWithMatchingBaseline(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	mustPcr(t, g, 1, "bbb")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa", 1: "bbb"})

	payload, err := g.Unseal("rec-1", impl.Attempt{})
	if err != nil {
		t.Fatalf("Unseal failed: %v", err)
	}
	if string(payload) != "top-secret-rec-1" {
		t.Fatalf("payload = %q, want top-secret-rec-1", string(payload))
	}
	if got := g.Failures("rec-1"); got != 0 {
		t.Fatalf("Failures = %d, want 0", got)
	}
}

func TestUnsealRejectsChangedPcr(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})

	mustPcr(t, g, 0, "ccc")
	if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrPcrMismatch) {
		t.Fatalf("changed pcr error = %v, want ErrPcrMismatch", err)
	}
	if got := g.Failures("rec-1"); got != 1 {
		t.Fatalf("Failures = %d, want 1", got)
	}
}

func TestUnsealRequiresAllAuthWithoutConsumingThem(t *testing.T) {
	g := newTpm(t)
	if err := g.Policy(impl.PolicySpec{ID: "multi", MinAuth: 2, AllowedAuth: []string{"password", "pin"}}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Seal(impl.SealRequest{
		RecordID:  "rec-1",
		User:      "alice",
		PCRs:      map[int]string{0: "aaa"},
		PolicyID:  "multi",
		AuthCount: 2,
		Payload:   []byte("multi"),
	}); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	if _, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}}); !errors.Is(err, impl.ErrAuthMissing) {
		t.Fatalf("partial auth error = %v, want ErrAuthMissing", err)
	}
	payload, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password", "pin"}})
	if err != nil {
		t.Fatalf("full auth Unseal failed: %v", err)
	}
	if string(payload) != "multi" {
		t.Fatalf("payload = %q, want multi", string(payload))
	}
}

func TestUnsealRejectsMissingSignature(t *testing.T) {
	g := newTpm(t)
	if err := g.Policy(impl.PolicySpec{ID: "signed", MinAuth: 1, AllowedAuth: []string{"password"}, RequireSignature: true, SignatureKey: "good-signature"}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Seal(impl.SealRequest{
		RecordID:  "rec-1",
		User:      "alice",
		PCRs:      map[int]string{0: "aaa"},
		PolicyID:  "signed",
		AuthCount: 1,
		Payload:   []byte("signed"),
	}); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	if _, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}}); !errors.Is(err, impl.ErrSignatureRequired) {
		t.Fatalf("missing signature error = %v, want ErrSignatureRequired", err)
	}
}

func TestUnsealRejectsSignatureMismatch(t *testing.T) {
	g := newTpm(t)
	if err := g.Policy(impl.PolicySpec{ID: "signed", MinAuth: 1, AllowedAuth: []string{"password"}, RequireSignature: true, SignatureKey: "good-signature"}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Seal(impl.SealRequest{
		RecordID:  "rec-1",
		User:      "alice",
		PCRs:      map[int]string{0: "aaa"},
		PolicyID:  "signed",
		AuthCount: 1,
		Payload:   []byte("signed"),
	}); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	if _, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}, Signature: "forged"}); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("forged signature error = %v, want ErrSignatureMismatch", err)
	}
	if _, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}, Signature: "good-signature"}); err != nil {
		t.Fatalf("valid signature Unseal failed: %v", err)
	}
}

func TestRecordLocksAfterRepeatedFailures(t *testing.T) {
	g := impl.NewTpmSealPolicyGuard(impl.GuardConfig{
		MaxAttempts:       2,
		GlobalMaxAttempts: 100,
		LockoutWindow:     time.Minute,
		MaxRecordsPerUser: 4,
	})
	g.SetNow(tpmNow)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})

	mustPcr(t, g, 0, "zzz")
	for i := 0; i < 2; i++ {
		if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrPcrMismatch) {
			t.Fatalf("failure %d error = %v, want ErrPcrMismatch", i+1, err)
		}
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrRecordLocked) {
		t.Fatalf("locked record error = %v, want ErrRecordLocked", err)
	}
	rec, ok := g.Lookup("rec-1")
	if !ok || !rec.Locked || rec.Failures != 2 {
		t.Fatalf("record = %+v ok=%v, want locked with 2 failures", rec, ok)
	}
}

func TestGlobalLockoutBlocksCorrectBaseline(t *testing.T) {
	g := impl.NewTpmSealPolicyGuard(impl.GuardConfig{
		MaxAttempts:       10,
		GlobalMaxAttempts: 3,
		LockoutWindow:     time.Minute,
		MaxRecordsPerUser: 4,
	})
	g.SetNow(tpmNow)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})
	sealRecord(t, g, "rec-2", "alice", map[int]string{0: "aaa"})

	mustPcr(t, g, 0, "zzz")
	for i := 0; i < 3; i++ {
		if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrPcrMismatch) {
			t.Fatalf("failure %d error = %v, want ErrPcrMismatch", i+1, err)
		}
	}
	if state := g.LockState(); !state.Locked || state.GlobalFailures != 3 {
		t.Fatalf("lock state = %+v, want locked with 3 failures", state)
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrLocked) {
		t.Fatalf("locked unseal error = %v, want ErrLocked", err)
	}

	g.SetNow(tpmNow.Add(61 * time.Second))
	if state := g.LockState(); state.Locked {
		t.Fatalf("lock state after window = %+v, want unlocked", state)
	}
	if _, err := g.Unseal("rec-1", impl.Attempt{}); err != nil {
		t.Fatalf("Unseal after lockout window failed: %v", err)
	}
}

func TestExtendInvalidatesSealedRecord(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	sealRecord(t, g, "rec-1", "alice", map[int]string{0: "aaa"})
	if _, err := g.Unseal("rec-1", impl.Attempt{}); err != nil {
		t.Fatalf("baseline Unseal failed: %v", err)
	}

	if err := g.Extend(0, "bbb"); err != nil {
		t.Fatalf("Extend failed: %v", err)
	}
	if _, ok := g.Pcr(0); !ok {
		t.Fatal("Pcr(0) missing after Extend")
	}
	if _, err := g.Unseal("rec-1", impl.Attempt{}); !errors.Is(err, impl.ErrPcrMismatch) {
		t.Fatalf("Unseal after Extend error = %v, want ErrPcrMismatch", err)
	}
}

func TestSetPcrRejectsOutOfRangeIndex(t *testing.T) {
	g := newTpm(t)

	if err := g.SetPcr(24, "aaa"); !errors.Is(err, impl.ErrInvalidPcr) {
		t.Fatalf("index 24 error = %v, want ErrInvalidPcr", err)
	}
	if err := g.SetPcr(-1, "aaa"); !errors.Is(err, impl.ErrInvalidPcr) {
		t.Fatalf("index -1 error = %v, want ErrInvalidPcr", err)
	}
	if err := g.Extend(24, "aaa"); !errors.Is(err, impl.ErrInvalidPcr) {
		t.Fatalf("Extend index 24 error = %v, want ErrInvalidPcr", err)
	}
	if _, ok := g.Pcr(24); ok {
		t.Fatal("Pcr(24) reported a value")
	}
}

func TestSealCopiesBaselineFromRequest(t *testing.T) {
	g := newTpm(t)
	mustPcr(t, g, 0, "aaa")
	baseline := map[int]string{0: "aaa"}
	rec, err := g.Seal(impl.SealRequest{RecordID: "rec-1", User: "alice", PCRs: baseline, Payload: []byte("copy")})
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	baseline[0] = "tampered"
	rec.PCRs[0] = "tampered"

	payload, err := g.Unseal("rec-1", impl.Attempt{})
	if err != nil {
		t.Fatalf("Unseal after mutating request map failed: %v", err)
	}
	if string(payload) != "copy" {
		t.Fatalf("payload = %q, want copy", string(payload))
	}
}

func TestSnapshotRestorePreservesRecordsAndCounters(t *testing.T) {
	g := newTpm(t)
	if err := g.Policy(impl.PolicySpec{ID: "basic", MinAuth: 1, AllowedAuth: []string{"password"}}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	mustPcr(t, g, 0, "aaa")
	if _, err := g.Seal(impl.SealRequest{
		RecordID:  "rec-1",
		User:      "alice",
		PCRs:      map[int]string{0: "aaa"},
		PolicyID:  "basic",
		AuthCount: 1,
		Payload:   []byte("snap"),
	}); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	mustPcr(t, g, 0, "zzz")
	if _, err := g.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}}); !errors.Is(err, impl.ErrPcrMismatch) {
		t.Fatalf("setup failure error = %v, want ErrPcrMismatch", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newTpm(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if digest, ok := restored.Pcr(0); !ok || digest != "zzz" {
		t.Fatalf("restored pcr 0 = %q ok=%v, want zzz", digest, ok)
	}
	if got := restored.Failures("rec-1"); got != 1 {
		t.Fatalf("restored failures = %d, want 1", got)
	}
	if _, ok := restored.Lookup("rec-1"); !ok {
		t.Fatal("restored record missing")
	}
	mustPcr(t, restored, 0, "aaa")
	payload, err := restored.Unseal("rec-1", impl.Attempt{Auth: []string{"password"}})
	if err != nil {
		t.Fatalf("Unseal after Restore failed: %v", err)
	}
	if string(payload) != "snap" {
		t.Fatalf("restored payload = %q, want snap", string(payload))
	}

	broken := newTpm(t)
	if err := broken.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage Restore error = %v, want ErrBadSnapshot", err)
	}
}
