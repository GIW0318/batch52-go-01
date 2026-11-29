package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net2-03"
)

var zoneNow = time.Date(2026, 11, 24, 11, 0, 0, 0, time.UTC)

func zoneConfig(historyLimit int) impl.GuardConfig {
	return impl.GuardConfig{
		MaxRecordsPerTransfer: 1000,
		MaxBytesPerTransfer:   1 << 20,
		PerClientConcurrency:  1,
		HistoryLimit:          historyLimit,
	}
}

func zonePolicy() impl.ZonePolicy {
	return impl.ZonePolicy{
		Zone:               "example.internal.",
		AllowedPrefixes:    []string{"10.1.0.0/16", "192.0.2.0/24"},
		KeyName:            "xfr-key-1",
		IncrementalAllowed: true,
		MaxRecords:         500,
	}
}

func newZoneGuard(t *testing.T, historyLimit int) *impl.ZoneTransferGuard {
	t.Helper()
	g := impl.NewZoneTransferGuard(zoneConfig(historyLimit))
	g.SetNow(zoneNow)
	if err := g.SetZonePolicy(zonePolicy()); err != nil {
		t.Fatalf("SetZonePolicy failed: %v", err)
	}
	return g
}

func authorizeTicket(t *testing.T, g *impl.ZoneTransferGuard, client string, incremental bool) impl.Ticket {
	t.Helper()
	ticket, err := g.Authorize("example.internal.", client, "xfr-key-1", incremental, zoneNow)
	if err != nil {
		t.Fatalf("Authorize(%s) failed: %v", client, err)
	}
	return ticket
}

func TestSetZonePolicyRejectsBlankZone(t *testing.T) {
	g := impl.NewZoneTransferGuard(zoneConfig(4))
	g.SetNow(zoneNow)

	policy := zonePolicy()
	policy.Zone = "   "
	if err := g.SetZonePolicy(policy); !errors.Is(err, impl.ErrInvalidZonePolicy) {
		t.Fatalf("blank zone error = %v, want ErrInvalidZonePolicy", err)
	}
}

func TestSetZonePolicyRejectsBadPrefixAndZeroBudget(t *testing.T) {
	g := impl.NewZoneTransferGuard(zoneConfig(4))
	g.SetNow(zoneNow)

	badPrefix := zonePolicy()
	badPrefix.AllowedPrefixes = []string{"10.1.0.0/40"}
	if err := g.SetZonePolicy(badPrefix); !errors.Is(err, impl.ErrInvalidZonePolicy) {
		t.Fatalf("bad prefix error = %v, want ErrInvalidZonePolicy", err)
	}

	noPrefix := zonePolicy()
	noPrefix.AllowedPrefixes = nil
	if err := g.SetZonePolicy(noPrefix); !errors.Is(err, impl.ErrInvalidZonePolicy) {
		t.Fatalf("empty prefix list error = %v, want ErrInvalidZonePolicy", err)
	}

	zeroBudget := zonePolicy()
	zeroBudget.MaxRecords = 0
	if err := g.SetZonePolicy(zeroBudget); !errors.Is(err, impl.ErrInvalidZonePolicy) {
		t.Fatalf("zero record budget error = %v, want ErrInvalidZonePolicy", err)
	}
}

func TestAuthorizeDeniesUnknownZoneAndForeignSourceAlike(t *testing.T) {
	g := newZoneGuard(t, 4)

	_, unknownZone := g.Authorize("other.internal.", "10.1.2.3", "xfr-key-1", false, zoneNow)
	_, foreignClient := g.Authorize("example.internal.", "203.0.113.9", "xfr-key-1", false, zoneNow)

	if !errors.Is(unknownZone, impl.ErrTransferDenied) {
		t.Fatalf("unknown zone error = %v, want ErrTransferDenied", unknownZone)
	}
	if !errors.Is(foreignClient, impl.ErrTransferDenied) {
		t.Fatalf("foreign client error = %v, want ErrTransferDenied", foreignClient)
	}
	if unknownZone.Error() != foreignClient.Error() {
		t.Fatalf("denials leak the zone state: %q vs %q", unknownZone.Error(), foreignClient.Error())
	}
}

func TestAuthorizeRejectsIncrementalWhenDisabled(t *testing.T) {
	g := impl.NewZoneTransferGuard(zoneConfig(4))
	g.SetNow(zoneNow)
	policy := zonePolicy()
	policy.IncrementalAllowed = false
	if err := g.SetZonePolicy(policy); err != nil {
		t.Fatalf("SetZonePolicy failed: %v", err)
	}

	if _, err := g.Authorize("example.internal.", "10.1.2.3", "xfr-key-1", true, zoneNow); !errors.Is(err, impl.ErrIncrementalDenied) {
		t.Fatalf("incremental request error = %v, want ErrIncrementalDenied", err)
	}
}

func TestAuthorizeRejectsWrongKeyName(t *testing.T) {
	g := newZoneGuard(t, 4)

	if _, err := g.Authorize("example.internal.", "10.1.2.3", "xfr-key-2", false, zoneNow); !errors.Is(err, impl.ErrKeyMismatch) {
		t.Fatalf("wrong key error = %v, want ErrKeyMismatch", err)
	}
}

func TestAuthorizeIssuesSingleUseTicket(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)

	if ticket.ID == "" || ticket.Zone != "example.internal." || ticket.Client != "10.1.2.3" {
		t.Fatalf("ticket identity = %+v, want id, zone and client filled in", ticket)
	}
	if ticket.Used || ticket.Incremental {
		t.Fatalf("fresh ticket flags = %+v, want unused full transfer", ticket)
	}
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("first Begin failed: %v", err)
	}
	if _, err := g.Begin(ticket.ID, 0); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("second Begin error = %v, want ErrTicketUsed", err)
	}
}

func TestBeginRejectsUnknownTicket(t *testing.T) {
	g := newZoneGuard(t, 4)

	if _, err := g.Begin("ticket-missing", 0); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown ticket error = %v, want ErrTicketNotFound", err)
	}
}

func TestAppendEnforcesRecordBudget(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	state, err := g.Append(ticket.ID, 501, 2048)
	if !errors.Is(err, impl.ErrRecordBudget) {
		t.Fatalf("record budget error = %v, want ErrRecordBudget", err)
	}
	if state.Aborted != "record-budget" || state.Records != 501 {
		t.Fatalf("aborted state = %+v, want reason record-budget and 501 records", state)
	}

	history := g.History("example.internal.")
	if len(history) != 1 || history[0].Outcome != "aborted" || history[0].Reason != "record-budget" {
		t.Fatalf("history = %+v, want one aborted record-budget entry", history)
	}
	if got := g.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after abort = %d, want 0", got)
	}
}

func TestAppendEnforcesByteBudget(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	state, err := g.Append(ticket.ID, 10, 1<<21)
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("byte budget error = %v, want ErrByteBudget", err)
	}
	if state.Aborted != "byte-budget" || state.Bytes != 1<<21 {
		t.Fatalf("aborted state = %+v, want reason byte-budget and the counted bytes", state)
	}
}

func TestFinishReportsCompletedResultAndClearsStream(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if got := g.ActiveStreams(); got != 1 {
		t.Fatalf("ActiveStreams during transfer = %d, want 1", got)
	}
	if _, err := g.Append(ticket.ID, 10, 100); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	result, err := g.Finish(ticket.ID, 42)
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if result.Outcome != "complete" || result.Records != 10 || result.Bytes != 100 {
		t.Fatalf("result = %+v, want complete with 10 records and 100 bytes", result)
	}
	if got := g.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after Finish = %d, want 0", got)
	}
}

func TestVerifyDeltaRejectsNonMonotonicSerial(t *testing.T) {
	g := newZoneGuard(t, 4)

	check, err := g.VerifyDelta("example.internal.", 50, 30)
	if !errors.Is(err, impl.ErrNonMonotonicSerial) {
		t.Fatalf("regressed serial error = %v, want ErrNonMonotonicSerial", err)
	}
	if check.Monotonic {
		t.Fatalf("regressed window reported as monotonic: %+v", check)
	}
}

func TestVerifyDeltaAcceptsMonotonicWindow(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if _, err := g.Finish(ticket.ID, 42); err != nil {
		t.Fatalf("Finish failed: %v", err)
	}

	check, err := g.VerifyDelta("example.internal.", 10, 42)
	if err != nil {
		t.Fatalf("VerifyDelta failed: %v", err)
	}
	if !check.Monotonic || check.Fallback {
		t.Fatalf("monotonic window verdict = %+v, want monotonic without fallback", check)
	}
}

func TestConcurrencyQuotaQueuesSecondTransfer(t *testing.T) {
	g := newZoneGuard(t, 4)
	first := authorizeTicket(t, g, "10.1.2.3", false)
	second := authorizeTicket(t, g, "10.1.2.3", false)

	if first.Queued {
		t.Fatalf("first ticket queued, want a free slot")
	}
	if !second.Queued {
		t.Fatalf("second ticket not queued, want it to wait behind the first")
	}

	if _, err := g.Begin(first.ID, 0); err != nil {
		t.Fatalf("Begin(first) failed: %v", err)
	}
	if _, err := g.Begin(second.ID, 0); !errors.Is(err, impl.ErrTicketQueued) {
		t.Fatalf("Begin(second) error = %v, want ErrTicketQueued", err)
	}
	if _, err := g.Finish(first.ID, 10); err != nil {
		t.Fatalf("Finish(first) failed: %v", err)
	}
	if _, err := g.Begin(second.ID, 0); err != nil {
		t.Fatalf("Begin(second) after the first finished failed: %v", err)
	}
}

func TestHistoryIsBoundedAndNewestFirst(t *testing.T) {
	g := newZoneGuard(t, 2)

	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		ticket := authorizeTicket(t, g, "10.1.2.3", false)
		ids = append(ids, ticket.ID)
		if _, err := g.Begin(ticket.ID, 0); err != nil {
			t.Fatalf("Begin %d failed: %v", i, err)
		}
		if _, err := g.Finish(ticket.ID, uint32(i+1)); err != nil {
			t.Fatalf("Finish %d failed: %v", i, err)
		}
	}

	history := g.History("example.internal.")
	if len(history) != 2 {
		t.Fatalf("history length = %d, want 2", len(history))
	}
	if history[0].TicketID != ids[2] || history[1].TicketID != ids[1] {
		t.Fatalf("history order = %v, want newest first", []string{history[0].TicketID, history[1].TicketID})
	}
}

func TestSnapshotRestorePreservesWatermarkAndTickets(t *testing.T) {
	g := newZoneGuard(t, 4)
	ticket := authorizeTicket(t, g, "10.1.2.3", false)
	if _, err := g.Begin(ticket.ID, 0); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if _, err := g.Append(ticket.ID, 5, 50); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewZoneTransferGuard(zoneConfig(4))
	restored.SetNow(zoneNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	result, err := restored.Finish(ticket.ID, 77)
	if err != nil {
		t.Fatalf("Finish after Restore failed: %v", err)
	}
	if result.Records != 5 || result.Bytes != 50 || result.Outcome != "complete" {
		t.Fatalf("restored result = %+v, want the live counters to survive", result)
	}

	check, err := restored.VerifyDelta("example.internal.", 70, 77)
	if err != nil {
		t.Fatalf("VerifyDelta after Restore failed: %v", err)
	}
	if !check.Monotonic {
		t.Fatalf("watermark lost across Restore: %+v", check)
	}
}
