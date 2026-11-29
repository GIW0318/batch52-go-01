package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth-02"
)

var sloBase = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func newLedger(cfg impl.LedgerConfig) *impl.SloParticipantLedger {
	l := impl.NewSloParticipantLedger(cfg)
	l.SetNow(sloBase)
	return l
}

func defaultLedger() *impl.SloParticipantLedger {
	return newLedger(impl.LedgerConfig{
		MaxParticipants: 4,
		MaxSessionTTL:   2 * time.Hour,
		TicketTTL:       10 * time.Minute,
	})
}

func mustOpen(t *testing.T, l *impl.SloParticipantLedger, tenant, subject string) impl.SessionRef {
	t.Helper()
	ref, err := l.OpenSession(tenant, subject, time.Hour)
	if err != nil {
		t.Fatalf("OpenSession(%s,%s) failed: %v", tenant, subject, err)
	}
	return ref
}

func mustJoin(t *testing.T, l *impl.SloParticipantLedger, ref impl.SessionRef, sp, localID string) {
	t.Helper()
	if err := l.Join(ref, sp, localID); err != nil {
		t.Fatalf("Join(%s,%s) failed: %v", sp, localID, err)
	}
}

func mustIssue(t *testing.T, l *impl.SloParticipantLedger, ref impl.SessionRef, sp string) impl.LogoutTicket {
	t.Helper()
	ticket, err := l.IssueLogout(ref, sp)
	if err != nil {
		t.Fatalf("IssueLogout(%s) failed: %v", sp, err)
	}
	return ticket
}

func TestOpenSessionRejectsInvalidInput(t *testing.T) {
	l := defaultLedger()

	if _, err := l.OpenSession(" ", "alice", time.Hour); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := l.OpenSession("tenant-a", "", time.Hour); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank subject error = %v, want ErrInvalidSubject", err)
	}
	if _, err := l.OpenSession("tenant-a", "alice", 0); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidTTL", err)
	}
	if _, err := l.OpenSession("tenant-a", "alice", -time.Minute); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("negative ttl error = %v, want ErrInvalidTTL", err)
	}
}

func TestOpenSessionCapsTTLAndStartsFirstGeneration(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxParticipants: 4, MaxSessionTTL: time.Hour, TicketTTL: time.Minute})

	ref, err := l.OpenSession("tenant-a", "alice", 5*time.Hour)
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	if ref.ID == "" || ref.Tenant != "tenant-a" || ref.Subject != "alice" {
		t.Fatalf("ref = %+v", ref)
	}
	if ref.Generation != 1 {
		t.Fatalf("generation = %d, want 1", ref.Generation)
	}
	if !ref.ExpiresAt.Equal(sloBase.Add(time.Hour)) {
		t.Fatalf("expiry = %v, want %v", ref.ExpiresAt, sloBase.Add(time.Hour))
	}
}

func TestJoinRegistersParticipants(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")

	mustJoin(t, l, ref, "sp-b", "local-b")
	mustJoin(t, l, ref, "sp-a", "local-a")

	list, err := l.Participants(ref)
	if err != nil {
		t.Fatalf("Participants failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("participants = %d, want 2", len(list))
	}
	if list[0].SP != "sp-a" || list[1].SP != "sp-b" {
		t.Fatalf("participants order = %+v, want sp-a then sp-b", list)
	}
	if list[0].LocalID != "local-a" || list[0].Generation != 1 {
		t.Fatalf("participant binding = %+v", list[0])
	}
	if !list[0].JoinedAt.Equal(sloBase) {
		t.Fatalf("joined at = %v, want %v", list[0].JoinedAt, sloBase)
	}
	info, err := l.Session(ref)
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if info.State != impl.StateOpen || info.Participants != 2 {
		t.Fatalf("session info = %+v, want open with 2 participants", info)
	}
}

func TestJoinEnforcesParticipantLimit(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxParticipants: 2, MaxSessionTTL: time.Hour, TicketTTL: time.Minute})
	ref := mustOpen(t, l, "tenant-a", "alice")

	mustJoin(t, l, ref, "sp-a", "local-a")
	mustJoin(t, l, ref, "sp-b", "local-b")
	if err := l.Join(ref, "sp-c", "local-c"); !errors.Is(err, impl.ErrParticipantLimit) {
		t.Fatalf("third join error = %v, want ErrParticipantLimit", err)
	}
	list, err := l.Participants(ref)
	if err != nil {
		t.Fatalf("Participants failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("participants after rejected join = %d, want 2", len(list))
	}
}

func TestJoinAndIssueLogoutRejectUnknownTargets(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")

	unknown := ref
	unknown.ID = "session-missing"
	if err := l.Join(unknown, "sp-a", "local-a"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("join on missing session error = %v, want ErrSessionNotFound", err)
	}
	if err := l.Join(ref, " ", "local-a"); !errors.Is(err, impl.ErrInvalidParticipant) {
		t.Fatalf("blank app error = %v, want ErrInvalidParticipant", err)
	}
	if _, err := l.IssueLogout(ref, "sp-ghost"); !errors.Is(err, impl.ErrParticipantNotFound) {
		t.Fatalf("logout for absent app error = %v, want ErrParticipantNotFound", err)
	}
}

func TestLeaveRemovesParticipant(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")
	mustJoin(t, l, ref, "sp-b", "local-b")

	if err := l.Leave(ref, "sp-a", "local-a"); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	list, err := l.Participants(ref)
	if err != nil {
		t.Fatalf("Participants failed: %v", err)
	}
	if len(list) != 1 || list[0].SP != "sp-b" {
		t.Fatalf("participants after leave = %+v, want only sp-b", list)
	}
	if err := l.Leave(ref, "sp-a", "local-a"); !errors.Is(err, impl.ErrParticipantNotFound) {
		t.Fatalf("second leave error = %v, want ErrParticipantNotFound", err)
	}
	if err := l.Leave(ref, "sp-b", "stale-local"); !errors.Is(err, impl.ErrParticipantNotFound) {
		t.Fatalf("leave with stale local id error = %v, want ErrParticipantNotFound", err)
	}
}

func TestRedeemConsumesTicketOnce(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")

	ticket := mustIssue(t, l, ref, "sp-a")
	if ticket.Token == "" || ticket.SP != "sp-a" || ticket.Generation != 1 {
		t.Fatalf("ticket = %+v", ticket)
	}
	if !ticket.ExpiresAt.Equal(sloBase.Add(10 * time.Minute)) {
		t.Fatalf("ticket expiry = %v, want %v", ticket.ExpiresAt, sloBase.Add(10*time.Minute))
	}

	outcome, err := l.Redeem(ticket.Token)
	if err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	if outcome.SP != "sp-a" || outcome.LocalID != "local-a" || outcome.Receipt.Failed {
		t.Fatalf("outcome = %+v, want successful receipt for sp-a/local-a", outcome)
	}
	if _, err := l.Redeem(ticket.Token); !errors.Is(err, impl.ErrTicketConsumed) {
		t.Fatalf("second redeem error = %v, want ErrTicketConsumed", err)
	}
}

func TestRedeemRejectsUnknownAndExpired(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")

	if _, err := l.Redeem("ticket-missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown ticket error = %v, want ErrTicketNotFound", err)
	}
	ticket := mustIssue(t, l, ref, "sp-a")
	l.SetNow(sloBase.Add(11 * time.Minute))
	if _, err := l.Redeem(ticket.Token); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired ticket error = %v, want ErrTicketExpired", err)
	}
}

func TestReissueInvalidatesEarlierTicket(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")

	first := mustIssue(t, l, ref, "sp-a")
	l.SetNow(sloBase.Add(time.Minute))
	second := mustIssue(t, l, ref, "sp-a")
	if first.Token == second.Token {
		t.Fatalf("reissued ticket reused token %q", first.Token)
	}

	if _, err := l.Redeem(first.Token); !errors.Is(err, impl.ErrTicketRevoked) {
		t.Fatalf("stale ticket error = %v, want ErrTicketRevoked", err)
	}
	if _, err := l.Redeem(second.Token); err != nil {
		t.Fatalf("fresh ticket redeem failed: %v", err)
	}
}

func TestCompleteRequiresEveryParticipantReceipt(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")
	mustJoin(t, l, ref, "sp-b", "local-b")

	first := mustIssue(t, l, ref, "sp-a")
	second := mustIssue(t, l, ref, "sp-b")
	if _, err := l.Redeem(first.Token); err != nil {
		t.Fatalf("redeem sp-a failed: %v", err)
	}
	if _, err := l.Complete(ref); !errors.Is(err, impl.ErrLogoutIncomplete) {
		t.Fatalf("incomplete logout error = %v, want ErrLogoutIncomplete", err)
	}
	if _, err := l.Redeem(second.Token); err != nil {
		t.Fatalf("redeem sp-b failed: %v", err)
	}

	report, err := l.Complete(ref)
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if report.SessionID != ref.ID || report.Generation != 1 {
		t.Fatalf("report identity = %+v", report)
	}
	if len(report.Receipts) != 2 || report.Receipts[0].SP != "sp-a" || report.Receipts[1].SP != "sp-b" {
		t.Fatalf("report receipts = %+v, want sp-a then sp-b", report.Receipts)
	}
	if !report.CompletedAt.Equal(sloBase) {
		t.Fatalf("completed at = %v, want %v", report.CompletedAt, sloBase)
	}
	info, err := l.Session(ref)
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if info.State != impl.StateCompleted {
		t.Fatalf("state = %q, want %q", info.State, impl.StateCompleted)
	}
}

func TestFailRecordsFailureReceipt(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")
	mustJoin(t, l, ref, "sp-b", "local-b")

	first := mustIssue(t, l, ref, "sp-a")
	if _, err := l.Redeem(first.Token); err != nil {
		t.Fatalf("redeem sp-a failed: %v", err)
	}
	if _, err := l.Fail(ref, "sp-b", "sp_timeout"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if _, err := l.Fail(ref, "sp-b", "sp_timeout"); !errors.Is(err, impl.ErrReceiptExists) {
		t.Fatalf("second failure receipt error = %v, want ErrReceiptExists", err)
	}

	report, err := l.Complete(ref)
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if len(report.Receipts) != 2 {
		t.Fatalf("receipts = %+v, want 2", report.Receipts)
	}
	if report.Receipts[1].SP != "sp-b" || !report.Receipts[1].Failed || report.Receipts[1].Reason != "sp_timeout" {
		t.Fatalf("failure receipt = %+v", report.Receipts[1])
	}
}

func TestAbandonClosesSession(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")

	if err := l.Abandon(ref, " "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank abandon reason error = %v, want ErrReasonRequired", err)
	}
	if err := l.Abandon(ref, "idp outage"); err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	info, err := l.Session(ref)
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if info.State != impl.StateAbandoned || info.Reason != "idp outage" {
		t.Fatalf("session info = %+v, want abandoned with reason", info)
	}
	if err := l.Join(ref, "sp-b", "local-b"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("join after abandon error = %v, want ErrSessionClosed", err)
	}
	if _, err := l.Complete(ref); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("complete after abandon error = %v, want ErrSessionClosed", err)
	}
}

func TestSweepExpiresSessions(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxParticipants: 4, MaxSessionTTL: time.Hour, TicketTTL: time.Minute})
	ref, err := l.OpenSession("tenant-a", "alice", 5*time.Minute)
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	mustJoin(t, l, ref, "sp-a", "local-a")

	if removed := l.Sweep(sloBase.Add(4 * time.Minute)); removed != 0 {
		t.Fatalf("sweep before expiry removed %d, want 0", removed)
	}
	if removed := l.Sweep(sloBase.Add(6 * time.Minute)); removed != 1 {
		t.Fatalf("sweep after expiry removed %d, want 1", removed)
	}
	if _, err := l.Participants(ref); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("participants after sweep error = %v, want ErrSessionNotFound", err)
	}
}

func TestSnapshotRestorePreservesParticipantsAndTickets(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")
	ticket := mustIssue(t, l, ref, "sp-a")

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewSloParticipantLedger(impl.LedgerConfig{MaxParticipants: 4, MaxSessionTTL: time.Hour, TicketTTL: time.Minute})
	restored.SetNow(sloBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	list, err := restored.Participants(ref)
	if err != nil {
		t.Fatalf("Participants after restore failed: %v", err)
	}
	if len(list) != 1 || list[0].SP != "sp-a" || list[0].LocalID != "local-a" {
		t.Fatalf("restored participants = %+v", list)
	}
	info, err := restored.Session(ref)
	if err != nil {
		t.Fatalf("Session after restore failed: %v", err)
	}
	if info.Ref.Generation != 1 || info.State != impl.StateLoggingOut {
		t.Fatalf("restored session = %+v, want generation 1 in logging_out", info)
	}
	outcome, err := restored.Redeem(ticket.Token)
	if err != nil {
		t.Fatalf("Redeem after restore failed: %v", err)
	}
	if outcome.LocalID != "local-a" {
		t.Fatalf("restored outcome = %+v", outcome)
	}
}

func TestConcurrentRedeemHasSingleWinner(t *testing.T) {
	l := defaultLedger()
	ref := mustOpen(t, l, "tenant-a", "alice")
	mustJoin(t, l, ref, "sp-a", "local-a")
	ticket := mustIssue(t, l, ref, "sp-a")

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	consumed := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.Redeem(ticket.Token)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				winners++
			} else if errors.Is(err, impl.ErrTicketConsumed) {
				consumed++
			}
		}()
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent redeem winners = %d, want exactly 1", winners)
	}
	if consumed != workers-1 {
		t.Fatalf("concurrent consumed rejections = %d, want %d", consumed, workers-1)
	}
}
