package task

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other2-03"
)

var custodyNow = time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)

func newCustody() *impl.EvidenceCustodyLedger {
	return impl.NewEvidenceCustodyLedger(impl.CustodyConfig{
		Retention:    90 * 24 * time.Hour,
		MaxLoan:      72 * time.Hour,
		MaxOpenLoans: 4,
	})
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func acquireSealed(t *testing.T, l *impl.EvidenceCustodyLedger, content []byte) impl.Evidence {
	t.Helper()
	ev, err := l.Acquire(impl.Acquisition{
		Source:     "laptop-7",
		Collector:  "alice",
		AcquiredAt: custodyNow,
		Content:    content,
	})
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	sealed, err := l.Seal(ev.ID, sha256Hex(content), "vault-a/slot-1", custodyNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	return sealed
}

func TestAcquireComputesDigestAndID(t *testing.T) {
	l := newCustody()
	content := []byte("evidence-body")
	ev, err := l.Acquire(impl.Acquisition{
		Source:     "laptop-7",
		Collector:  "alice",
		AcquiredAt: custodyNow,
		Content:    content,
	})
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}

	if ev.ID == "" {
		t.Fatal("Acquire returned an empty evidence id")
	}
	if ev.ContentDigest != sha256Hex(content) {
		t.Fatalf("content digest = %q, want %q", ev.ContentDigest, sha256Hex(content))
	}
	if ev.State != impl.EvidenceAcquired {
		t.Fatalf("state = %q, want %q", ev.State, impl.EvidenceAcquired)
	}
	if ev.Holder != "alice" {
		t.Fatalf("holder = %q, want alice", ev.Holder)
	}
	if !ev.Usable {
		t.Fatal("freshly acquired evidence is marked unusable")
	}
	if !ev.RetentionUntil.Equal(custodyNow.Add(90 * 24 * time.Hour)) {
		t.Fatalf("retention until = %v, want %v", ev.RetentionUntil, custodyNow.Add(90*24*time.Hour))
	}
}

func TestAcquireValidatesSourceCollectorAndContent(t *testing.T) {
	l := newCustody()

	noSource := impl.Acquisition{Collector: "alice", AcquiredAt: custodyNow, Content: []byte("x")}
	if _, err := l.Acquire(noSource); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("blank source error = %v, want ErrInvalidSource", err)
	}

	noCollector := impl.Acquisition{Source: "laptop-7", AcquiredAt: custodyNow, Content: []byte("x")}
	if _, err := l.Acquire(noCollector); !errors.Is(err, impl.ErrInvalidCollector) {
		t.Fatalf("blank collector error = %v, want ErrInvalidCollector", err)
	}

	noContent := impl.Acquisition{Source: "laptop-7", Collector: "alice", AcquiredAt: custodyNow}
	if _, err := l.Acquire(noContent); !errors.Is(err, impl.ErrEmptyEvidence) {
		t.Fatalf("empty evidence error = %v, want ErrEmptyEvidence", err)
	}
}

func TestSealRequiresAcquiredState(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("sealed-once"))

	if _, err := l.Seal(ev.ID, sha256Hex([]byte("sealed-once")), "vault-b", custodyNow.Add(2*time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Seal error = %v, want ErrInvalidState", err)
	}
}

func TestSealStoresDigestLocationAndEvent(t *testing.T) {
	l := newCustody()
	content := []byte("seal-me")
	sealDigest := sha256Hex(content)
	ev := acquireSealed(t, l, content)

	if ev.State != impl.EvidenceSealed {
		t.Fatalf("state after Seal = %q, want %q", ev.State, impl.EvidenceSealed)
	}
	if ev.SealDigest != sealDigest {
		t.Fatalf("seal digest = %q, want %q", ev.SealDigest, sealDigest)
	}
	if ev.ContentDigest != sealDigest {
		t.Fatalf("content digest changed to %q, want %q", ev.ContentDigest, sealDigest)
	}
	if ev.Location != "vault-a/slot-1" {
		t.Fatalf("location = %q, want vault-a/slot-1", ev.Location)
	}

	chain := l.Chain(ev.ID)
	if len(chain) != 2 {
		t.Fatalf("chain length after acquire and seal = %d, want 2", len(chain))
	}
	if chain[0].Actor != "alice" || chain[1].Actor != "alice" {
		t.Fatalf("chain actors = %q and %q", chain[0].Actor, chain[1].Actor)
	}
	if chain[1].Digest != sealDigest {
		t.Fatalf("seal event digest = %q, want %q", chain[1].Digest, sealDigest)
	}
	if chain[1].At.Before(chain[0].At) {
		t.Fatalf("chain time went backwards: %v then %v", chain[0].At, chain[1].At)
	}
}

func TestTransferRequiresCurrentHolder(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("handover"))

	if _, err := l.Transfer(ev.ID, "bob", "carol", custodyNow.Add(time.Minute)); !errors.Is(err, impl.ErrNotHolder) {
		t.Fatalf("foreign holder transfer error = %v, want ErrNotHolder", err)
	}

	if _, err := l.Transfer(ev.ID, "alice", "  ", custodyNow.Add(time.Minute)); !errors.Is(err, impl.ErrInvalidRecipient) {
		t.Fatalf("blank recipient error = %v, want ErrInvalidRecipient", err)
	}

	transfer, err := l.Transfer(ev.ID, "alice", "bob", custodyNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	if transfer.ID == "" || transfer.State != impl.TransferPending {
		t.Fatalf("transfer = %+v", transfer)
	}
	stored, ok := l.Get(ev.ID)
	if !ok || stored.Holder != "alice" {
		t.Fatalf("pending transfer changed holder to %q", stored.Holder)
	}
}

func TestConfirmTransferMovesCustody(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("handover-confirm"))

	transfer, err := l.Transfer(ev.ID, "alice", "bob", custodyNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}

	confirmed, err := l.ConfirmTransfer(transfer.ID, "bob", custodyNow.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ConfirmTransfer failed: %v", err)
	}
	if confirmed.State != impl.TransferConfirmed {
		t.Fatalf("transfer state = %q, want %q", confirmed.State, impl.TransferConfirmed)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("evidence %q missing", ev.ID)
	}
	if stored.Holder != "bob" {
		t.Fatalf("holder after confirmation = %q, want bob", stored.Holder)
	}
	if stored.State != impl.EvidenceSealed {
		t.Fatalf("evidence state after confirmation = %q, want %q", stored.State, impl.EvidenceSealed)
	}
	if chain := l.Chain(ev.ID); len(chain) != 4 {
		t.Fatalf("chain length after confirmed transfer = %d, want 4", len(chain))
	}
}

func TestConcurrentTransferSingleWinner(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("race-handover"))

	const workers = 8
	var wg sync.WaitGroup
	var winners int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := l.Transfer(ev.ID, "alice", fmt.Sprintf("holder-%d", idx), custodyNow.Add(time.Minute))
			if err == nil {
				atomic.AddInt32(&winners, 1)
			}
		}(i)
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent transfers accepted = %d, want exactly 1", winners)
	}
	if pending := l.PendingTransfers(); len(pending) != 1 {
		t.Fatalf("pending transfers = %d, want 1", len(pending))
	}
}

func TestVerifyMatchesSealDigest(t *testing.T) {
	l := newCustody()
	content := []byte("intact-evidence")
	ev := acquireSealed(t, l, content)

	result, err := l.Verify(ev.ID, content)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !result.Match {
		t.Fatalf("matching content reported as %+v", result)
	}
	if result.Expected != sha256Hex(content) || result.Actual != sha256Hex(content) {
		t.Fatalf("digests = expected %q actual %q", result.Expected, result.Actual)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("evidence %q missing", ev.ID)
	}
	if stored.State != impl.EvidenceSealed {
		t.Fatalf("state after successful verify = %q, want %q", stored.State, impl.EvidenceSealed)
	}
	if !stored.Usable {
		t.Fatal("evidence marked unusable after successful verify")
	}
}

func TestVerifyMismatchMarksSuspectWithOffset(t *testing.T) {
	l := newCustody()
	original := []byte("abcdef")
	ev := acquireSealed(t, l, original)

	result, err := l.Verify(ev.ID, []byte("abXdef"))
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if result.Match {
		t.Fatal("tampered content reported as matching")
	}
	if result.FirstDiff != 2 {
		t.Fatalf("first differing offset = %d, want 2", result.FirstDiff)
	}
	if result.Expected != sha256Hex(original) {
		t.Fatalf("expected digest = %q", result.Expected)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("evidence %q missing", ev.ID)
	}
	if stored.State != impl.EvidenceSuspect {
		t.Fatalf("state after mismatch = %q, want %q", stored.State, impl.EvidenceSuspect)
	}
	if stored.Usable {
		t.Fatal("suspect evidence remains usable")
	}
}

func TestSuspectEvidenceCannotBeReleased(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("abcdef"))
	if _, err := l.Verify(ev.ID, []byte("abXdef")); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	if _, err := l.Release(ev.ID, "alice", "court", custodyNow.Add(time.Hour), custodyNow.Add(24*time.Hour)); !errors.Is(err, impl.ErrEvidenceUnusable) {
		t.Fatalf("release of suspect evidence error = %v, want ErrEvidenceUnusable", err)
	}
}

func TestReleaseRecordsLoanAndDue(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("loan-me"))

	releaseAt := custodyNow.Add(time.Hour)
	dueAt := releaseAt.Add(24 * time.Hour)
	loan, err := l.Release(ev.ID, "alice", "court hearing", releaseAt, dueAt)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if loan.EvidenceID != ev.ID || loan.Holder != "alice" || loan.Purpose != "court hearing" {
		t.Fatalf("loan = %+v", loan)
	}
	if !loan.DueAt.Equal(dueAt) || !loan.ReleasedAt.Equal(releaseAt) {
		t.Fatalf("loan times released=%v due=%v", loan.ReleasedAt, loan.DueAt)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("evidence %q missing", ev.ID)
	}
	if stored.State != impl.EvidenceOnLoan {
		t.Fatalf("state after release = %q, want %q", stored.State, impl.EvidenceOnLoan)
	}
}

func TestOverdueFreezesEvidence(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("late-return"))

	releaseAt := custodyNow.Add(time.Hour)
	dueAt := releaseAt.Add(24 * time.Hour)
	if _, err := l.Release(ev.ID, "alice", "court", releaseAt, dueAt); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	overdue := l.Overdue(dueAt.Add(time.Minute))
	if len(overdue) != 1 {
		t.Fatalf("overdue count = %d, want 1", len(overdue))
	}
	if overdue[0].ID != ev.ID {
		t.Fatalf("overdue evidence = %q, want %q", overdue[0].ID, ev.ID)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("evidence %q missing", ev.ID)
	}
	if stored.State != impl.EvidenceFrozen {
		t.Fatalf("state after overdue = %q, want %q", stored.State, impl.EvidenceFrozen)
	}
	if stored.Usable {
		t.Fatal("frozen evidence remains usable")
	}
}

func TestReturnClearsLoan(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("return-me"))

	releaseAt := custodyNow.Add(time.Hour)
	dueAt := releaseAt.Add(24 * time.Hour)
	if _, err := l.Release(ev.ID, "alice", "review", releaseAt, dueAt); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	returned, err := l.Return(ev.ID, "alice", releaseAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("Return failed: %v", err)
	}
	if returned.State != impl.EvidenceSealed {
		t.Fatalf("state after return = %q, want %q", returned.State, impl.EvidenceSealed)
	}
	if returned.Holder != "alice" {
		t.Fatalf("holder after return = %q, want alice", returned.Holder)
	}
}

func TestDestroyRequiresRetentionAndProducesCertificate(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("destroy-me"))

	early := ev.AcquiredAt.Add(89 * 24 * time.Hour)
	if _, err := l.Destroy(ev.ID, "records-officer", early); !errors.Is(err, impl.ErrRetentionNotMet) {
		t.Fatalf("early destroy error = %v, want ErrRetentionNotMet", err)
	}

	destroyAt := ev.AcquiredAt.Add(91 * 24 * time.Hour)
	destruction, err := l.Destroy(ev.ID, "records-officer", destroyAt)
	if err != nil {
		t.Fatalf("Destroy after retention failed: %v", err)
	}
	if destruction.Certificate == "" {
		t.Fatal("destroy certificate is empty")
	}
	if destruction.Digest != ev.ContentDigest {
		t.Fatalf("destroy digest = %q, want %q", destruction.Digest, ev.ContentDigest)
	}

	stored, ok := l.Get(ev.ID)
	if !ok {
		t.Fatalf("destroyed evidence %q disappeared", ev.ID)
	}
	if stored.State != impl.EvidenceDestroyed {
		t.Fatalf("state after destroy = %q, want %q", stored.State, impl.EvidenceDestroyed)
	}
	if _, err := l.Destroy(ev.ID, "records-officer", destroyAt.Add(time.Hour)); !errors.Is(err, impl.ErrEvidenceDestroyed) {
		t.Fatalf("second Destroy error = %v, want ErrEvidenceDestroyed", err)
	}
}

func TestSnapshotRestorePreservesChainAndPendingTransfer(t *testing.T) {
	l := newCustody()
	ev := acquireSealed(t, l, []byte("snapshot-me"))

	transfer, err := l.Transfer(ev.ID, "alice", "bob", custodyNow.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewEvidenceCustodyLedger(impl.CustodyConfig{
		Retention:    90 * 24 * time.Hour,
		MaxLoan:      72 * time.Hour,
		MaxOpenLoans: 4,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	stored, ok := restored.Get(ev.ID)
	if !ok {
		t.Fatalf("restored evidence %q missing", ev.ID)
	}
	if stored.Holder != "alice" || stored.State != impl.EvidenceSealed {
		t.Fatalf("restored holder=%q state=%q", stored.Holder, stored.State)
	}
	if chain := restored.Chain(ev.ID); len(chain) != 3 {
		t.Fatalf("restored chain length = %d, want 3", len(chain))
	}
	pending := restored.PendingTransfers()
	if len(pending) != 1 || pending[0].ID != transfer.ID || pending[0].To != "bob" {
		t.Fatalf("restored pending transfers = %+v", pending)
	}
}
