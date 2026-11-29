package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other2-02"
)

var ledgerNow = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func newLedger() *impl.DisclosureIntakeLedger {
	return impl.NewDisclosureIntakeLedger(impl.LedgerConfig{
		MaxSourcesPerCase: 16,
		EmbargoDefault:    7 * 24 * time.Hour,
	})
}

func baseReport() impl.Report {
	return impl.Report{
		AssetID:     "portal-api",
		DefectType:  "sql-injection",
		Fingerprint: "fp-9f2c",
		ReporterID:  "reporter-a",
		Channel:     "email",
		Materials: []impl.Material{
			{Name: "request.txt", Digest: "sha256:aa11", Sensitive: true},
		},
		ReportedAt:       ledgerNow,
		AffectedVersions: []string{"4.2.0"},
	}
}

func openCase(t *testing.T, l *impl.DisclosureIntakeLedger, report impl.Report) impl.Case {
	t.Helper()
	c, err := l.Intake(report)
	if err != nil {
		t.Fatalf("Intake failed: %v", err)
	}
	return c
}

func TestIntakeValidatesAssetDefectAndFingerprint(t *testing.T) {
	l := newLedger()

	noAsset := baseReport()
	noAsset.AssetID = " "
	if _, err := l.Intake(noAsset); !errors.Is(err, impl.ErrInvalidAsset) {
		t.Fatalf("blank asset error = %v, want ErrInvalidAsset", err)
	}

	noDefect := baseReport()
	noDefect.DefectType = ""
	if _, err := l.Intake(noDefect); !errors.Is(err, impl.ErrInvalidDefect) {
		t.Fatalf("blank defect error = %v, want ErrInvalidDefect", err)
	}

	noFingerprint := baseReport()
	noFingerprint.Fingerprint = "  "
	if _, err := l.Intake(noFingerprint); !errors.Is(err, impl.ErrInvalidFingerprint) {
		t.Fatalf("blank fingerprint error = %v, want ErrInvalidFingerprint", err)
	}

	noReporter := baseReport()
	noReporter.ReporterID = ""
	if _, err := l.Intake(noReporter); !errors.Is(err, impl.ErrInvalidReporter) {
		t.Fatalf("blank reporter error = %v, want ErrInvalidReporter", err)
	}
}

func TestIntakeCreatesOpenCaseWithSource(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())

	if c.ID == "" {
		t.Fatal("Intake returned an empty case id")
	}
	if c.State != impl.CaseOpen {
		t.Fatalf("new case state = %q, want %q", c.State, impl.CaseOpen)
	}
	if len(c.Sources) != 1 {
		t.Fatalf("source count = %d, want 1", len(c.Sources))
	}
	if c.Sources[0].ReporterID != "reporter-a" || c.Sources[0].Channel != "email" {
		t.Fatalf("source = %+v", c.Sources[0])
	}
	if c.Evidence != 1 {
		t.Fatalf("evidence count = %d, want 1", c.Evidence)
	}
	if len(c.Sources[0].Materials) != 1 || c.Sources[0].Materials[0].Digest != "sha256:aa11" {
		t.Fatalf("materials = %+v", c.Sources[0].Materials)
	}
	if !c.Sources[0].ReportedAt.Equal(ledgerNow) {
		t.Fatalf("source time = %v, want %v", c.Sources[0].ReportedAt, ledgerNow)
	}
}

func TestDedupeMergesSameFingerprintAcrossReporters(t *testing.T) {
	l := newLedger()
	first := openCase(t, l, baseReport())

	secondReport := baseReport()
	secondReport.ReporterID = "reporter-b"
	secondReport.Channel = "portal"
	second, err := l.Intake(secondReport)
	if err != nil {
		t.Fatalf("second Intake failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("parallel case %q created, want merge into %q", second.ID, first.ID)
	}
	if len(second.Sources) != 2 {
		t.Fatalf("merged source count = %d, want 2", len(second.Sources))
	}
	if second.Evidence != 2 {
		t.Fatalf("merged evidence count = %d, want 2", second.Evidence)
	}

	found, ok := l.Dedupe("portal-api", "sql-injection", "fp-9f2c")
	if !ok {
		t.Fatal("Dedupe did not find the merged case")
	}
	if found.ID != first.ID || len(found.Sources) != 2 {
		t.Fatalf("Dedupe returned %+v", found)
	}
}

func TestDedupeSeparatesDifferentDefectType(t *testing.T) {
	l := newLedger()
	first := openCase(t, l, baseReport())

	other := baseReport()
	other.DefectType = "stored-xss"
	second := openCase(t, l, other)

	if second.ID == first.ID {
		t.Fatalf("different defect type reused case %q", first.ID)
	}
	if _, ok := l.Dedupe("portal-api", "stored-xss", "fp-9f2c"); !ok {
		t.Fatal("Dedupe did not find the second case")
	}
}

func TestDedupeSeparatesDifferentFingerprint(t *testing.T) {
	l := newLedger()
	first := openCase(t, l, baseReport())

	other := baseReport()
	other.Fingerprint = "fp-other"
	second := openCase(t, l, other)

	if second.ID == first.ID {
		t.Fatalf("different fingerprint reused case %q", first.ID)
	}
	if first.Fingerprint == second.Fingerprint {
		t.Fatalf("both cases carry fingerprint %q", first.Fingerprint)
	}
}

func TestTriageAssignsDeadlineBySeverity(t *testing.T) {
	l := newLedger()
	cases := []struct {
		severity string
		window   time.Duration
	}{
		{impl.SeverityCritical, 24 * time.Hour},
		{impl.SeverityHigh, 72 * time.Hour},
		{impl.SeverityMedium, 7 * 24 * time.Hour},
		{impl.SeverityLow, 30 * 24 * time.Hour},
	}

	for i, tc := range cases {
		report := baseReport()
		report.AssetID = fmt.Sprintf("asset-%d", i)
		report.Fingerprint = fmt.Sprintf("fp-%d", i)
		c := openCase(t, l, report)

		triaged, err := l.Triage(c.ID, tc.severity, true, ledgerNow)
		if err != nil {
			t.Fatalf("Triage(%s) failed: %v", tc.severity, err)
		}
		if triaged.Severity != tc.severity {
			t.Fatalf("severity = %q, want %q", triaged.Severity, tc.severity)
		}
		if !triaged.Exploitable {
			t.Fatalf("Triage(%s) did not record exploitability", tc.severity)
		}
		if !triaged.Deadline.Equal(ledgerNow.Add(tc.window)) {
			t.Fatalf("deadline for %s = %v, want %v", tc.severity, triaged.Deadline, ledgerNow.Add(tc.window))
		}
		if triaged.State != impl.CaseTriaged {
			t.Fatalf("state after triage = %q, want %q", triaged.State, impl.CaseTriaged)
		}
	}
}

func TestTriageRejectsUnknownCaseAndSeverity(t *testing.T) {
	l := newLedger()

	if _, err := l.Triage("case-missing", impl.SeverityHigh, true, ledgerNow); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("unknown case error = %v, want ErrCaseNotFound", err)
	}

	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, "urgent", true, ledgerNow); !errors.Is(err, impl.ErrInvalidSeverity) {
		t.Fatalf("unknown severity error = %v, want ErrInvalidSeverity", err)
	}
}

func TestPublicSummaryRequiresApprovedSummary(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())

	if _, err := l.PublicSummary(c.ID, ledgerNow); !errors.Is(err, impl.ErrNoPublicSummary) {
		t.Fatalf("summary before embargo error = %v, want ErrNoPublicSummary", err)
	}
}

func TestPublicSummaryAvailableDuringEmbargo(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, impl.SeverityHigh, true, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}

	until := ledgerNow.Add(7 * 24 * time.Hour)
	summary := "已确认影响范围，修复版本筹备中"
	if _, err := l.Embargo(c.ID, until, summary, ledgerNow); err != nil {
		t.Fatalf("Embargo failed: %v", err)
	}

	got, err := l.PublicSummary(c.ID, ledgerNow.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("PublicSummary inside embargo failed: %v", err)
	}
	if got != summary {
		t.Fatalf("public summary = %q, want %q", got, summary)
	}

	stored, ok := l.Get(c.ID)
	if !ok {
		t.Fatalf("case %q missing", c.ID)
	}
	if !stored.EmbargoUntil.Equal(until) {
		t.Fatalf("embargo until = %v, want %v", stored.EmbargoUntil, until)
	}
}

func TestLinkVerificationMarksCaseFixed(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, impl.SeverityHigh, true, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}

	linked, err := l.Link(c.ID, "FIX-77", "passed", ledgerNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Link failed: %v", err)
	}
	if linked.FixTicket != "FIX-77" || linked.Verification != "passed" {
		t.Fatalf("link record = ticket %q verification %q", linked.FixTicket, linked.Verification)
	}
	if linked.State != impl.CaseFixed {
		t.Fatalf("state after passed verification = %q, want %q", linked.State, impl.CaseFixed)
	}
	if !linked.VerifiedAt.Equal(ledgerNow.Add(time.Hour)) {
		t.Fatalf("verified at = %v", linked.VerifiedAt)
	}
}

func TestCloseRequiresVerificationOrRiskAcceptance(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, impl.SeverityMedium, false, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}

	if err := l.Close(c.ID, "secops", ledgerNow); !errors.Is(err, impl.ErrCloseRequiresProof) {
		t.Fatalf("close without proof error = %v, want ErrCloseRequiresProof", err)
	}

	accepted, err := l.AcceptRisk(c.ID, "asset scheduled for decommission", "ciso", ledgerNow)
	if err != nil {
		t.Fatalf("AcceptRisk failed: %v", err)
	}
	if !accepted.RiskAccepted || accepted.RiskAcceptReason == "" {
		t.Fatalf("risk acceptance record = %+v", accepted)
	}

	if err := l.Close(c.ID, "secops", ledgerNow.Add(time.Hour)); err != nil {
		t.Fatalf("Close after risk acceptance failed: %v", err)
	}
	stored, ok := l.Get(c.ID)
	if !ok {
		t.Fatalf("case %q missing", c.ID)
	}
	if stored.State != impl.CaseClosed || stored.ClosedAt.IsZero() {
		t.Fatalf("closed case state = %q closedAt=%v", stored.State, stored.ClosedAt)
	}
}

func TestCloseRejectsSecondClose(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, impl.SeverityHigh, true, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}
	if _, err := l.Link(c.ID, "FIX-12", "passed", ledgerNow); err != nil {
		t.Fatalf("Link failed: %v", err)
	}
	if err := l.Close(c.ID, "secops", ledgerNow); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}

	if err := l.Close(c.ID, "secops", ledgerNow.Add(time.Hour)); !errors.Is(err, impl.ErrCaseClosed) {
		t.Fatalf("second Close error = %v, want ErrCaseClosed", err)
	}
}

func TestNotifyRecordsEachContact(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())
	if _, err := l.Triage(c.ID, impl.SeverityHigh, true, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}

	first, err := l.Notify(c.ID, "reporter-a", "email", "已受理，正在复现", ledgerNow)
	if err != nil {
		t.Fatalf("first Notify failed: %v", err)
	}
	second, err := l.Notify(c.ID, "reporter-a", "phone", "补充材料已收到", ledgerNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("second Notify failed: %v", err)
	}
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("notice ids = %q and %q", first.ID, second.ID)
	}
	if !first.At.Equal(ledgerNow) || !second.At.Equal(ledgerNow.Add(time.Hour)) {
		t.Fatalf("notice times = %v and %v", first.At, second.At)
	}

	stored, ok := l.Get(c.ID)
	if !ok {
		t.Fatalf("case %q missing", c.ID)
	}
	if len(stored.Notices) != 2 {
		t.Fatalf("notice count = %d, want 2", len(stored.Notices))
	}
	if stored.Notices[0].Confirmed || stored.Notices[1].Confirmed {
		t.Fatal("fresh notice must not be marked confirmed")
	}
}

func TestConcurrentIntakeDedupesToOneCase(t *testing.T) {
	l := newLedger()

	const workers = 8
	var wg sync.WaitGroup
	var successes int32
	ids := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := l.Intake(baseReport())
			if err == nil {
				atomic.AddInt32(&successes, 1)
				ids <- c.ID
			}
		}()
	}
	wg.Wait()
	close(ids)

	if successes != workers {
		t.Fatalf("successful concurrent intakes = %d, want %d", successes, workers)
	}
	distinct := map[string]bool{}
	for id := range ids {
		distinct[id] = true
	}
	if len(distinct) != 1 {
		t.Fatalf("concurrent intakes produced %d case ids, want 1", len(distinct))
	}

	stored, ok := l.Dedupe("portal-api", "sql-injection", "fp-9f2c")
	if !ok {
		t.Fatal("Dedupe did not find the concurrent case")
	}
	if len(stored.Sources) != 1 {
		t.Fatalf("same reporter source count = %d, want 1", len(stored.Sources))
	}
	if stored.Evidence != 1 {
		t.Fatalf("same report evidence count = %d, want 1", stored.Evidence)
	}
}

func TestSnapshotRestorePreservesSourcesEmbargoAndNotices(t *testing.T) {
	l := newLedger()
	c := openCase(t, l, baseReport())

	secondReport := baseReport()
	secondReport.ReporterID = "reporter-b"
	if _, err := l.Intake(secondReport); err != nil {
		t.Fatalf("second Intake failed: %v", err)
	}
	if _, err := l.Triage(c.ID, impl.SeverityHigh, true, ledgerNow); err != nil {
		t.Fatalf("Triage failed: %v", err)
	}
	until := ledgerNow.Add(7 * 24 * time.Hour)
	summary := "已确认影响范围，修复中"
	if _, err := l.Embargo(c.ID, until, summary, ledgerNow); err != nil {
		t.Fatalf("Embargo failed: %v", err)
	}
	if _, err := l.Notify(c.ID, "reporter-a", "email", "已受理", ledgerNow); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewDisclosureIntakeLedger(impl.LedgerConfig{
		MaxSourcesPerCase: 16,
		EmbargoDefault:    7 * 24 * time.Hour,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	stored, ok := restored.Dedupe("portal-api", "sql-injection", "fp-9f2c")
	if !ok {
		t.Fatal("restored case missing from dedupe index")
	}
	if len(stored.Sources) != 2 || stored.Evidence != 2 {
		t.Fatalf("restored sources=%d evidence=%d, want 2 and 2", len(stored.Sources), stored.Evidence)
	}
	if len(stored.Notices) != 1 {
		t.Fatalf("restored notice count = %d, want 1", len(stored.Notices))
	}
	got, err := restored.PublicSummary(c.ID, ledgerNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("PublicSummary after Restore failed: %v", err)
	}
	if got != summary {
		t.Fatalf("restored summary = %q, want %q", got, summary)
	}
}
