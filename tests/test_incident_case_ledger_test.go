package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other-02"
)

var ledgerBase = time.Date(2026, 4, 6, 8, 30, 0, 0, time.UTC)

func newLedger(t *testing.T) *impl.IncidentCaseLedger {
	t.Helper()
	l := impl.NewIncidentCaseLedger(impl.LedgerConfig{
		SLAs: map[impl.Level]time.Duration{
			impl.LevelLow:      24 * time.Hour,
			impl.LevelMedium:   8 * time.Hour,
			impl.LevelHigh:     4 * time.Hour,
			impl.LevelCritical: time.Hour,
		},
		MaxCasesPerTenant: 8,
	})
	l.SetNow(ledgerBase)
	return l
}

func openCase(t *testing.T, l *impl.IncidentCaseLedger, tenant, fp, title string) impl.Case {
	t.Helper()
	c, err := l.Open(tenant, impl.Report{Source: "siem", Fingerprint: fp, Title: title})
	if err != nil {
		t.Fatalf("Open(%q, %q) returned error: %v", tenant, fp, err)
	}
	return c
}

func triagedCase(t *testing.T, l *impl.IncidentCaseLedger, tenant, fp, title string, level impl.Level) impl.Case {
	t.Helper()
	c := openCase(t, l, tenant, fp, title)
	c, err := l.Triage(c.ID, level, "alice")
	if err != nil {
		t.Fatalf("Triage(%q) returned error: %v", c.ID, err)
	}
	return c
}

func TestOpenRejectsBlankTenant(t *testing.T) {
	l := newLedger(t)
	_, err := l.Open("", impl.Report{Source: "siem", Fingerprint: "fp-1", Title: "beaconing"})
	if !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
}

func TestOpenRejectsReportWithoutFingerprint(t *testing.T) {
	l := newLedger(t)
	if _, err := l.Open("acme", impl.Report{Source: "siem", Title: "beaconing"}); !errors.Is(err, impl.ErrInvalidReport) {
		t.Fatalf("missing fingerprint: got %v, want ErrInvalidReport", err)
	}
	if _, err := l.Open("acme", impl.Report{Source: "siem", Fingerprint: "fp-1"}); !errors.Is(err, impl.ErrInvalidReport) {
		t.Fatalf("missing title: got %v, want ErrInvalidReport", err)
	}
}

func TestOpenCreatesAcceptedCase(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "outbound beaconing")
	if c.ID == "" {
		t.Fatalf("opened case has an empty id")
	}
	if c.Stage != impl.StageAccepted {
		t.Fatalf("stage = %q, want %q", c.Stage, impl.StageAccepted)
	}
	if c.Tenant != "acme" || c.Fingerprint != "fp-1" || c.Title != "outbound beaconing" {
		t.Fatalf("case envelope = %+v", c)
	}
	if !c.DueAt.IsZero() {
		t.Fatalf("sla must not start before triage, due = %v", c.DueAt)
	}
	events, err := l.Timeline(c.ID)
	if err != nil {
		t.Fatalf("Timeline returned error: %v", err)
	}
	if len(events) != 1 || events[0].Kind != impl.EventOpened || events[0].Actor != "siem" {
		t.Fatalf("timeline = %+v, want one opened event from siem", events)
	}
	if _, err := l.Lookup("case-999"); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("lookup unknown case: got %v, want ErrCaseNotFound", err)
	}
}

func TestTriageSetsLevelAndSLA(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "credential stuffing")
	got, err := l.Triage(c.ID, impl.LevelHigh, "alice")
	if err != nil {
		t.Fatalf("Triage returned error: %v", err)
	}
	if got.Level != impl.LevelHigh || got.Owner != "alice" {
		t.Fatalf("triaged case = %+v, want level high owner alice", got)
	}
	if got.Stage != impl.StageTriaged {
		t.Fatalf("stage = %q, want %q", got.Stage, impl.StageTriaged)
	}
	want := ledgerBase.Add(4 * time.Hour)
	if !got.DueAt.Equal(want) {
		t.Fatalf("due = %v, want %v", got.DueAt, want)
	}
	events, err := l.Timeline(c.ID)
	if err != nil {
		t.Fatalf("Timeline returned error: %v", err)
	}
	if len(events) != 2 || events[1].Kind != impl.EventTriaged || events[1].Actor != "alice" {
		t.Fatalf("timeline = %+v, want opened then triaged by alice", events)
	}
}

func TestTriageRequiresOwner(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "stolen session")
	if _, err := l.Triage(c.ID, impl.LevelHigh, " "); !errors.Is(err, impl.ErrInvalidTriage) {
		t.Fatalf("blank owner: got %v, want ErrInvalidTriage", err)
	}
	if _, err := l.Triage(c.ID, impl.Level("sev1"), "alice"); !errors.Is(err, impl.ErrInvalidTriage) {
		t.Fatalf("unknown level: got %v, want ErrInvalidTriage", err)
	}
	if _, err := l.Triage(c.ID, impl.LevelHigh, "alice"); err != nil {
		t.Fatalf("Triage returned error: %v", err)
	}
	_, err := l.Triage(c.ID, impl.LevelLow, "bob")
	var se *impl.StageError
	if !errors.As(err, &se) {
		t.Fatalf("second triage: got %v, want StageError", err)
	}
	if se.Current != impl.StageTriaged || se.Requested != impl.StageTriaged {
		t.Fatalf("stage error = %+v, want triaged -> triaged", se)
	}
	if _, err := l.Lookup("case-999"); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("lookup unknown case: got %v, want ErrCaseNotFound", err)
	}
}

func TestAdvanceRejectsSkippedStage(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "data exfil")
	_, err := l.Advance(c.ID, impl.StageHandling)
	var se *impl.StageError
	if !errors.As(err, &se) {
		t.Fatalf("skipped stage: got %v, want StageError", err)
	}
	if se.Current != impl.StageAccepted || se.Requested != impl.StageHandling {
		t.Fatalf("stage error = %+v, want accepted -> handling", se)
	}
	if got, err := l.Lookup(c.ID); err != nil || got.Stage != impl.StageAccepted {
		t.Fatalf("rejected advance changed stage: %+v err=%v", got, err)
	}
	if _, err := l.Advance(c.ID, impl.StageTriaged); !errors.Is(err, impl.ErrInvalidStage) {
		t.Fatalf("advance to triaged: got %v, want ErrInvalidStage", err)
	}
	if _, err := l.Advance(c.ID, "archived"); !errors.Is(err, impl.ErrInvalidStage) {
		t.Fatalf("advance to unknown stage: got %v, want ErrInvalidStage", err)
	}
}

func TestAdvanceWalksAllStages(t *testing.T) {
	l := newLedger(t)
	c := triagedCase(t, l, "acme", "fp-1", "lateral movement", impl.LevelHigh)
	steps := []string{impl.StageHandling, impl.StageReview, impl.StageClosed}
	for _, stage := range steps {
		got, err := l.Advance(c.ID, stage)
		if err != nil {
			t.Fatalf("Advance(%q) returned error: %v", stage, err)
		}
		if got.Stage != stage {
			t.Fatalf("stage = %q, want %q", got.Stage, stage)
		}
	}
	if _, err := l.Advance(c.ID, impl.StageHandling); !errors.Is(err, impl.ErrCaseClosed) {
		t.Fatalf("advance closed case: got %v, want ErrCaseClosed", err)
	}
}

func TestLinkRejectsDuplicateRef(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "phishing wave")
	if err := l.Link(c.ID, "file-1", "artifact"); err != nil {
		t.Fatalf("Link returned error: %v", err)
	}
	if err := l.Link(c.ID, "file-1", "artifact"); !errors.Is(err, impl.ErrDuplicateRef) {
		t.Fatalf("duplicate ref: got %v, want ErrDuplicateRef", err)
	}
	if err := l.Link(c.ID, " ", "artifact"); !errors.Is(err, impl.ErrInvalidRef) {
		t.Fatalf("blank ref: got %v, want ErrInvalidRef", err)
	}
	if err := l.Link("case-999", "file-2", "artifact"); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("unknown case: got %v, want ErrCaseNotFound", err)
	}
	if err := l.Link(c.ID, "file-2", "artifact"); err != nil {
		t.Fatalf("second Link returned error: %v", err)
	}
	got, err := l.Lookup(c.ID)
	if err != nil {
		t.Fatalf("Lookup returned error: %v", err)
	}
	if len(got.Refs) != 2 || got.Refs[0].Name != "file-1" || got.Refs[1].Name != "file-2" {
		t.Fatalf("refs = %+v, want file-1 then file-2", got.Refs)
	}
	events, err := l.Timeline(c.ID)
	if err != nil {
		t.Fatalf("Timeline returned error: %v", err)
	}
	if len(events) != 3 || events[1].Kind != impl.EventLinked || events[1].Detail != "file-1" {
		t.Fatalf("timeline = %+v, want two linked events after opened", events)
	}
}

func TestMergeCombinesRefsAndTimeline(t *testing.T) {
	l := newLedger(t)
	primary := openCase(t, l, "acme", "fp-a", "suspicious login")
	secondary := openCase(t, l, "acme", "fp-b", "same login from tor")
	for _, pair := range [][2]string{{primary.ID, "host-a"}, {secondary.ID, "host-b"}} {
		if err := l.Link(pair[0], pair[1], "asset"); err != nil {
			t.Fatalf("Link(%q, %q) returned error: %v", pair[0], pair[1], err)
		}
	}
	merged, err := l.Merge(primary.ID, secondary.ID)
	if err != nil {
		t.Fatalf("Merge returned error: %v", err)
	}
	names := map[string]bool{}
	for _, ref := range merged.Refs {
		names[ref.Name] = true
	}
	if !names["host-a"] || !names["host-b"] || len(merged.Refs) != 2 {
		t.Fatalf("merged refs = %+v, want host-a and host-b", merged.Refs)
	}
	gotPrimary, err := l.Lookup(primary.ID)
	if err != nil {
		t.Fatalf("Lookup primary returned error: %v", err)
	}
	if len(gotPrimary.Refs) != 2 {
		t.Fatalf("primary refs = %+v, want two refs", gotPrimary.Refs)
	}
	gotSecondary, err := l.Lookup(secondary.ID)
	if err != nil {
		t.Fatalf("Lookup secondary returned error: %v", err)
	}
	if gotSecondary.MergedInto != primary.ID {
		t.Fatalf("secondary merged into %q, want %q", gotSecondary.MergedInto, primary.ID)
	}
	events, err := l.Timeline(primary.ID)
	if err != nil {
		t.Fatalf("Timeline returned error: %v", err)
	}
	if events[len(events)-1].Kind != impl.EventMerged {
		t.Fatalf("last primary event = %q, want %q", events[len(events)-1].Kind, impl.EventMerged)
	}
}

func TestMergeRejectsSelfAndCrossTenant(t *testing.T) {
	l := newLedger(t)
	a := openCase(t, l, "acme", "fp-a", "a")
	b := openCase(t, l, "globex", "fp-b", "b")
	if _, err := l.Merge(a.ID, a.ID); !errors.Is(err, impl.ErrMergeSelf) {
		t.Fatalf("merge self: got %v, want ErrMergeSelf", err)
	}
	if _, err := l.Merge(a.ID, b.ID); !errors.Is(err, impl.ErrTenantMismatch) {
		t.Fatalf("merge across tenants: got %v, want ErrTenantMismatch", err)
	}
	if _, err := l.Merge(a.ID, "case-999"); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("merge unknown case: got %v, want ErrCaseNotFound", err)
	}
	other := openCase(t, l, "acme", "fp-c", "c")
	if _, err := l.Merge(a.ID, other.ID); err != nil {
		t.Fatalf("Merge returned error: %v", err)
	}
	if _, err := l.Merge(a.ID, other.ID); !errors.Is(err, impl.ErrAlreadyMerged) {
		t.Fatalf("merge twice: got %v, want ErrAlreadyMerged", err)
	}
}

func TestSplitRejectsInvalidRequest(t *testing.T) {
	l := newLedger(t)
	c := openCase(t, l, "acme", "fp-1", "multi host incident")
	if _, err := l.Split("case-999", []string{"x"}); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("split unknown case: got %v, want ErrCaseNotFound", err)
	}
	if _, err := l.Split(c.ID, nil); !errors.Is(err, impl.ErrInvalidSplit) {
		t.Fatalf("split with no refs: got %v, want ErrInvalidSplit", err)
	}
	if err := l.Link(c.ID, "host-1", "asset"); err != nil {
		t.Fatalf("Link returned error: %v", err)
	}
	if err := l.Link(c.ID, "host-2", "asset"); err != nil {
		t.Fatalf("Link returned error: %v", err)
	}
	if _, err := l.Split(c.ID, []string{"host-9"}); !errors.Is(err, impl.ErrUnknownRef) {
		t.Fatalf("split unknown ref: got %v, want ErrUnknownRef", err)
	}
	parts, err := l.Split(c.ID, []string{"host-1"})
	if err != nil {
		t.Fatalf("Split returned error: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("split produced %d cases, want 2", len(parts))
	}
	if parts[0].ID != c.ID {
		t.Fatalf("first part id = %q, want original %q", parts[0].ID, c.ID)
	}
	if parts[1].ID == parts[0].ID || parts[1].ID == "" {
		t.Fatalf("split case id = %q, want a fresh id", parts[1].ID)
	}
	if len(parts[0].Refs) != 1 || parts[0].Refs[0].Name != "host-2" {
		t.Fatalf("original refs = %+v, want only host-2", parts[0].Refs)
	}
	if len(parts[1].Refs) != 1 || parts[1].Refs[0].Name != "host-1" {
		t.Fatalf("split refs = %+v, want only host-1", parts[1].Refs)
	}
	if parts[1].Tenant != "acme" || parts[1].Stage != c.Stage {
		t.Fatalf("split case envelope = %+v", parts[1])
	}
	if events, err := l.Timeline(parts[1].ID); err != nil || len(events) == 0 {
		t.Fatalf("split case timeline = %+v err=%v, want at least one event", events, err)
	}
}

func TestPauseResumeKeepsStage(t *testing.T) {
	l := newLedger(t)
	c := triagedCase(t, l, "acme", "fp-1", "vendor outage", impl.LevelHigh)
	if err := l.Pause("case-999", "waiting"); !errors.Is(err, impl.ErrCaseNotFound) {
		t.Fatalf("pause unknown case: got %v, want ErrCaseNotFound", err)
	}
	if err := l.Pause(c.ID, " "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("pause without reason: got %v, want ErrInvalidReason", err)
	}
	if err := l.Pause(c.ID, "waiting on vendor"); err != nil {
		t.Fatalf("Pause returned error: %v", err)
	}
	got, err := l.Lookup(c.ID)
	if err != nil {
		t.Fatalf("Lookup returned error: %v", err)
	}
	if !got.Paused || got.Stage != impl.StageTriaged {
		t.Fatalf("paused case = %+v, want paused and still triaged", got)
	}
	if err := l.Pause(c.ID, "again"); !errors.Is(err, impl.ErrAlreadyPaused) {
		t.Fatalf("second pause: got %v, want ErrAlreadyPaused", err)
	}
	resumed, err := l.Resume(c.ID)
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if resumed.Paused || resumed.Stage != impl.StageTriaged {
		t.Fatalf("resumed case = %+v, want running and still triaged", resumed)
	}
	if _, err := l.Resume(c.ID); !errors.Is(err, impl.ErrNotPaused) {
		t.Fatalf("second resume: got %v, want ErrNotPaused", err)
	}
	events, err := l.Timeline(c.ID)
	if err != nil {
		t.Fatalf("Timeline returned error: %v", err)
	}
	if events[len(events)-2].Kind != impl.EventPaused || events[len(events)-1].Kind != impl.EventResumed {
		t.Fatalf("tail of timeline = %+v, want paused then resumed", events[len(events)-2:])
	}
}

func TestDueOrdersByDeadlineAndSkipsClosed(t *testing.T) {
	l := newLedger(t)
	low := triagedCase(t, l, "acme", "fp-low", "low", impl.LevelLow)
	high := triagedCase(t, l, "acme", "fp-high", "high", impl.LevelHigh)
	critical := triagedCase(t, l, "acme", "fp-critical", "critical", impl.LevelCritical)
	due, err := l.Due(ledgerBase.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("Due returned error: %v", err)
	}
	if len(due) != 1 || due[0].ID != critical.ID {
		t.Fatalf("due at +2h = %+v, want only the critical case", due)
	}
	for _, stage := range []string{impl.StageHandling, impl.StageReview, impl.StageClosed} {
		if _, err := l.Advance(critical.ID, stage); err != nil {
			t.Fatalf("Advance(%q) returned error: %v", stage, err)
		}
	}
	due, err = l.Due(ledgerBase.Add(25 * time.Hour))
	if err != nil {
		t.Fatalf("Due returned error: %v", err)
	}
	if len(due) != 2 || due[0].ID != high.ID || due[1].ID != low.ID {
		t.Fatalf("due at +25h = %+v, want high then low", due)
	}
}

func TestCaseQuotaEnforced(t *testing.T) {
	l := impl.NewIncidentCaseLedger(impl.LedgerConfig{
		SLAs:              map[impl.Level]time.Duration{impl.LevelHigh: 4 * time.Hour},
		MaxCasesPerTenant: 2,
	})
	l.SetNow(ledgerBase)
	openCase(t, l, "acme", "fp-1", "one")
	openCase(t, l, "acme", "fp-2", "two")
	if _, err := l.Open("acme", impl.Report{Source: "siem", Fingerprint: "fp-3", Title: "three"}); !errors.Is(err, impl.ErrCaseQuota) {
		t.Fatalf("third case: got %v, want ErrCaseQuota", err)
	}
	if _, err := l.Open("globex", impl.Report{Source: "siem", Fingerprint: "fp-1", Title: "one"}); err != nil {
		t.Fatalf("other tenant must not be affected by the quota, got %v", err)
	}
}

func TestSnapshotRestorePreservesCaseState(t *testing.T) {
	l := newLedger(t)
	c := triagedCase(t, l, "acme", "fp-1", "token theft", impl.LevelCritical)
	if err := l.Link(c.ID, "host-1", "asset"); err != nil {
		t.Fatalf("Link returned error: %v", err)
	}
	if err := l.Pause(c.ID, "waiting on forensics"); err != nil {
		t.Fatalf("Pause returned error: %v", err)
	}
	snap, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	restored := impl.NewIncidentCaseLedger(impl.LedgerConfig{
		SLAs: map[impl.Level]time.Duration{
			impl.LevelLow:      24 * time.Hour,
			impl.LevelMedium:   8 * time.Hour,
			impl.LevelHigh:     4 * time.Hour,
			impl.LevelCritical: time.Hour,
		},
		MaxCasesPerTenant: 8,
	})
	restored.SetNow(ledgerBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore returned error: %v", err)
	}
	got, err := restored.Lookup(c.ID)
	if err != nil {
		t.Fatalf("Lookup after restore returned error: %v", err)
	}
	if got.Stage != impl.StageTriaged || got.Level != impl.LevelCritical || !got.Paused {
		t.Fatalf("restored case = %+v, want triaged, critical, paused", got)
	}
	if !got.DueAt.Equal(ledgerBase.Add(time.Hour)) {
		t.Fatalf("restored due = %v, want %v", got.DueAt, ledgerBase.Add(time.Hour))
	}
	if len(got.Refs) != 1 || got.Refs[0].Name != "host-1" {
		t.Fatalf("restored refs = %+v, want host-1", got.Refs)
	}
	events, err := restored.Timeline(c.ID)
	if err != nil {
		t.Fatalf("Timeline after restore returned error: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("restored timeline length = %d, want 4", len(events))
	}
	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore: got %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Resume(c.ID); err != nil {
		t.Fatalf("state was damaged by a rejected restore: %v", err)
	}
}
