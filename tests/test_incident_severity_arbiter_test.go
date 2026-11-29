package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other2-05"
)

var arbiterNow = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func newArbiter() *impl.IncidentSeverityArbiter {
	return impl.NewIncidentSeverityArbiter(impl.ArbiterConfig{
		Sev1Deadline:       15 * time.Minute,
		Sev2Deadline:       time.Hour,
		Sev3Deadline:       4 * time.Hour,
		Sev4Deadline:       24 * time.Hour,
		MaxAutoEscalations: 2,
	})
}

func baseIncident() impl.IncidentRequest {
	return impl.IncidentRequest{
		Type:        "data-exfiltration",
		RootCause:   "token-leak",
		Assets:      []impl.AssetImpact{{AssetID: "api-1", TenantID: "tenant-a"}},
		DataClass:   impl.DataRestricted,
		Exploitable: false,
		ReportedAt:  arbiterNow,
	}
}

func incidentAssets(n, critical int) []impl.AssetImpact {
	assets := make([]impl.AssetImpact, 0, n)
	for i := 0; i < n; i++ {
		assets = append(assets, impl.AssetImpact{
			AssetID:  "asset-" + string(rune('a'+i)),
			TenantID: "tenant-a",
			Critical: i < critical,
		})
	}
	return assets
}

func declareIncident(t *testing.T, a *impl.IncidentSeverityArbiter, req impl.IncidentRequest) impl.Incident {
	t.Helper()
	inc, err := a.Declare(req)
	if err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	return inc
}

func hasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestDeclareValidatesTypeRootCauseAndAssets(t *testing.T) {
	a := newArbiter()

	noType := baseIncident()
	noType.Type = "  "
	if _, err := a.Declare(noType); !errors.Is(err, impl.ErrInvalidType) {
		t.Fatalf("blank type error = %v, want ErrInvalidType", err)
	}

	noCause := baseIncident()
	noCause.RootCause = ""
	if _, err := a.Declare(noCause); !errors.Is(err, impl.ErrInvalidRootCause) {
		t.Fatalf("blank root cause error = %v, want ErrInvalidRootCause", err)
	}

	noAssets := baseIncident()
	noAssets.Assets = nil
	if _, err := a.Declare(noAssets); !errors.Is(err, impl.ErrMissingAssets) {
		t.Fatalf("missing assets error = %v, want ErrMissingAssets", err)
	}
}

func TestDeclareRejectsUnknownDataClass(t *testing.T) {
	a := newArbiter()
	req := baseIncident()
	req.DataClass = "top-secret"

	if _, err := a.Declare(req); !errors.Is(err, impl.ErrInvalidDataClass) {
		t.Fatalf("unknown data class error = %v, want ErrInvalidDataClass", err)
	}
}

func TestDeclareSetsDeadlineFromLevel(t *testing.T) {
	a := newArbiter()
	req := baseIncident()
	req.DataClass = impl.DataConfidential
	req.Assets = incidentAssets(3, 1)
	req.Exploitable = true

	inc := declareIncident(t, a, req)
	if inc.Level != impl.Sev2 {
		t.Fatalf("level = %d, want Sev2", inc.Level)
	}
	wantDeadline := arbiterNow.Add(time.Hour)
	if !inc.Deadline.Equal(wantDeadline) {
		t.Fatalf("deadline = %v, want %v", inc.Deadline, wantDeadline)
	}
	if inc.State != impl.IncidentOpen {
		t.Fatalf("state = %q, want %q", inc.State, impl.IncidentOpen)
	}
}

func TestScoreWeightsDataClass(t *testing.T) {
	a := newArbiter()

	restrictedReq := baseIncident()
	restricted := declareIncident(t, a, restrictedReq)
	restrictedScore, err := a.Score(restricted.ID)
	if err != nil {
		t.Fatalf("Score(restricted) failed: %v", err)
	}
	if restrictedScore.DataScore != 40 {
		t.Fatalf("restricted data score = %d, want 40", restrictedScore.DataScore)
	}
	if restrictedScore.Total != 44 || restrictedScore.Level != impl.Sev3 {
		t.Fatalf("restricted score = %+v, want total 44 level Sev3", restrictedScore)
	}

	publicReq := baseIncident()
	publicReq.DataClass = impl.DataPublic
	publicReq.RootCause = "public-root"
	publicInc := declareIncident(t, a, publicReq)
	publicScore, err := a.Score(publicInc.ID)
	if err != nil {
		t.Fatalf("Score(public) failed: %v", err)
	}
	if publicScore.DataScore != 0 {
		t.Fatalf("public data score = %d, want 0", publicScore.DataScore)
	}
	if publicScore.Total != 4 || publicScore.Level != impl.Sev4 {
		t.Fatalf("public score = %+v, want total 4 level Sev4", publicScore)
	}
}

func TestScoreCountsAssetsAndExploitability(t *testing.T) {
	a := newArbiter()
	req := baseIncident()
	req.DataClass = impl.DataConfidential
	req.Assets = incidentAssets(3, 1)
	req.Exploitable = true

	inc := declareIncident(t, a, req)
	score, err := a.Score(inc.ID)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if score.DataScore != 25 {
		t.Fatalf("data score = %d, want 25", score.DataScore)
	}
	if score.AssetScore != 17 {
		t.Fatalf("asset score = %d, want 17", score.AssetScore)
	}
	if score.ExploitScore != 20 {
		t.Fatalf("exploit score = %d, want 20", score.ExploitScore)
	}
	if score.Total != 62 || score.Level != impl.Sev2 {
		t.Fatalf("total score = %+v, want total 62 level Sev2", score)
	}
}

func TestMergeKeepsMaxSeverityAndSources(t *testing.T) {
	a := newArbiter()
	primary := declareIncident(t, a, baseIncident())

	duplicateReq := baseIncident()
	duplicateReq.DataClass = impl.DataPublic
	duplicate := declareIncident(t, a, duplicateReq)

	merged, err := a.Merge(primary.ID, duplicate.ID, arbiterNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if merged.Level != impl.Sev3 {
		t.Fatalf("merged level = %d, want Sev3 (the higher severity)", merged.Level)
	}
	if !hasString(merged.Sources, duplicate.ID) {
		t.Fatalf("merged sources = %v, want duplicate %q", merged.Sources, duplicate.ID)
	}

	storedDuplicate, ok := a.Get(duplicate.ID)
	if !ok {
		t.Fatalf("duplicate %q missing", duplicate.ID)
	}
	if storedDuplicate.State != impl.IncidentMerged {
		t.Fatalf("duplicate state = %q, want %q", storedDuplicate.State, impl.IncidentMerged)
	}
	if storedDuplicate.MergedInto != primary.ID {
		t.Fatalf("duplicate merged into %q, want %q", storedDuplicate.MergedInto, primary.ID)
	}
}

func TestMergeRejectsDifferentRootCause(t *testing.T) {
	a := newArbiter()
	primary := declareIncident(t, a, baseIncident())

	otherReq := baseIncident()
	otherReq.RootCause = "misconfigured-bucket"
	other := declareIncident(t, a, otherReq)

	if _, err := a.Merge(primary.ID, other.ID, arbiterNow.Add(time.Hour)); !errors.Is(err, impl.ErrMergeInvalid) {
		t.Fatalf("merge with different root cause error = %v, want ErrMergeInvalid", err)
	}
}

func TestMergeRejectsAlreadyMerged(t *testing.T) {
	a := newArbiter()
	primary := declareIncident(t, a, baseIncident())

	duplicateReq := baseIncident()
	duplicateReq.DataClass = impl.DataPublic
	duplicate := declareIncident(t, a, duplicateReq)

	if _, err := a.Merge(primary.ID, duplicate.ID, arbiterNow.Add(time.Hour)); err != nil {
		t.Fatalf("first Merge failed: %v", err)
	}
	if _, err := a.Merge(primary.ID, duplicate.ID, arbiterNow.Add(2*time.Hour)); !errors.Is(err, impl.ErrAlreadyMerged) {
		t.Fatalf("second Merge error = %v, want ErrAlreadyMerged", err)
	}
}

func TestEscalateAfterDeadline(t *testing.T) {
	a := newArbiter()
	inc := declareIncident(t, a, baseIncident())
	if inc.Level != impl.Sev3 {
		t.Fatalf("initial level = %d, want Sev3", inc.Level)
	}

	escalateAt := inc.Deadline.Add(time.Minute)
	escalation, err := a.Escalate(inc.ID, escalateAt)
	if err != nil {
		t.Fatalf("Escalate failed: %v", err)
	}
	if escalation.From != impl.Sev3 || escalation.To != impl.Sev2 {
		t.Fatalf("escalation = %+v, want Sev3 to Sev2", escalation)
	}

	stored, ok := a.Get(inc.ID)
	if !ok {
		t.Fatalf("incident %q missing", inc.ID)
	}
	if stored.Level != impl.Sev2 || stored.Escalations != 1 {
		t.Fatalf("after escalation level=%d count=%d", stored.Level, stored.Escalations)
	}
	if !stored.Deadline.Equal(escalateAt.Add(time.Hour)) {
		t.Fatalf("new deadline = %v, want %v", stored.Deadline, escalateAt.Add(time.Hour))
	}
}

func TestEscalateCapsAtTwoLevels(t *testing.T) {
	a := newArbiter()
	inc := declareIncident(t, a, baseIncident())

	firstAt := inc.Deadline.Add(time.Minute)
	if _, err := a.Escalate(inc.ID, firstAt); err != nil {
		t.Fatalf("first Escalate failed: %v", err)
	}
	afterFirst, _ := a.Get(inc.ID)

	secondAt := afterFirst.Deadline.Add(time.Minute)
	if _, err := a.Escalate(inc.ID, secondAt); err != nil {
		t.Fatalf("second Escalate failed: %v", err)
	}
	afterSecond, _ := a.Get(inc.ID)
	if afterSecond.Level != impl.Sev1 {
		t.Fatalf("level after two escalations = %d, want Sev1", afterSecond.Level)
	}

	thirdAt := afterSecond.Deadline.Add(time.Minute)
	if _, err := a.Escalate(inc.ID, thirdAt); !errors.Is(err, impl.ErrEscalationLimit) {
		t.Fatalf("third Escalate error = %v, want ErrEscalationLimit", err)
	}
	stored, _ := a.Get(inc.ID)
	if stored.Level != impl.Sev1 || stored.Escalations != 2 {
		t.Fatalf("after capped escalation level=%d count=%d", stored.Level, stored.Escalations)
	}
}

func TestAcknowledgeStopsEscalation(t *testing.T) {
	a := newArbiter()
	inc := declareIncident(t, a, baseIncident())

	ack, err := a.Acknowledge(inc.ID, "oncall-1", inc.Deadline.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if ack.State != impl.IncidentAcknowledged {
		t.Fatalf("state after acknowledge = %q, want %q", ack.State, impl.IncidentAcknowledged)
	}
	if ack.AcknowledgedAt.IsZero() {
		t.Fatal("acknowledged time is zero")
	}

	if _, err := a.Escalate(inc.ID, inc.Deadline.Add(time.Minute)); !errors.Is(err, impl.ErrAlreadyAcknowledged) {
		t.Fatalf("Escalate after acknowledge error = %v, want ErrAlreadyAcknowledged", err)
	}
	stored, _ := a.Get(inc.ID)
	if stored.Level != impl.Sev3 || stored.Escalations != 0 {
		t.Fatalf("acknowledged incident changed to level=%d count=%d", stored.Level, stored.Escalations)
	}
}

func TestImpactIncreaseRescoresImmediately(t *testing.T) {
	a := newArbiter()
	inc := declareIncident(t, a, baseIncident())
	if inc.Level != impl.Sev3 {
		t.Fatalf("initial level = %d, want Sev3", inc.Level)
	}

	impactAt := arbiterNow.Add(time.Hour)
	updated, err := a.SetImpact(inc.ID, incidentAssets(5, 2), impactAt)
	if err != nil {
		t.Fatalf("SetImpact failed: %v", err)
	}
	if updated.Level != impl.Sev1 {
		t.Fatalf("level after impact increase = %d, want Sev1", updated.Level)
	}
	if !updated.Deadline.Equal(impactAt.Add(15 * time.Minute)) {
		t.Fatalf("deadline after impact increase = %v, want %v", updated.Deadline, impactAt.Add(15*time.Minute))
	}
}

func TestImpactDecreaseWaitsForReviewThenDowngrade(t *testing.T) {
	a := newArbiter()
	start := baseIncident()
	start.Assets = incidentAssets(5, 2)
	start.Exploitable = true
	inc := declareIncident(t, a, start)
	if inc.Level != impl.Sev1 {
		t.Fatalf("initial level = %d, want Sev1", inc.Level)
	}

	impactAt := arbiterNow.Add(time.Hour)
	updated, err := a.SetImpact(inc.ID, incidentAssets(1, 0), impactAt)
	if err != nil {
		t.Fatalf("SetImpact failed: %v", err)
	}
	if updated.Level != impl.Sev1 {
		t.Fatalf("level dropped to %d without review", updated.Level)
	}
	if !updated.ReviewPending {
		t.Fatal("impact decrease did not mark the incident for review")
	}

	downgraded, err := a.Downgrade(inc.ID, impl.Sev3, "reviewer-1", "impact contained", impactAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("Downgrade failed: %v", err)
	}
	if downgraded.Level != impl.Sev3 {
		t.Fatalf("level after downgrade = %d, want Sev3", downgraded.Level)
	}
	if downgraded.ReviewPending {
		t.Fatal("review flag still set after downgrade")
	}
}

func TestCloseRequiresDispositionAndRetrospective(t *testing.T) {
	a := newArbiter()
	inc := declareIncident(t, a, baseIncident())

	if err := a.Close(inc.ID, "lead", "", "no recurrence", arbiterNow.Add(time.Hour)); !errors.Is(err, impl.ErrCloseRequiresProof) {
		t.Fatalf("close without disposition error = %v, want ErrCloseRequiresProof", err)
	}
	if err := a.Close(inc.ID, "lead", "contained", "", arbiterNow.Add(time.Hour)); !errors.Is(err, impl.ErrCloseRequiresProof) {
		t.Fatalf("close without retrospective error = %v, want ErrCloseRequiresProof", err)
	}

	closeAt := arbiterNow.Add(2 * time.Hour)
	if err := a.Close(inc.ID, "lead", "contained", "no recurrence", closeAt); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	stored, ok := a.Get(inc.ID)
	if !ok {
		t.Fatalf("incident %q missing", inc.ID)
	}
	if stored.State != impl.IncidentClosed || !stored.ClosedAt.Equal(closeAt) {
		t.Fatalf("closed state=%q closedAt=%v", stored.State, stored.ClosedAt)
	}
	if err := a.Close(inc.ID, "lead", "contained", "no recurrence", closeAt.Add(time.Hour)); !errors.Is(err, impl.ErrIncidentClosed) {
		t.Fatalf("second Close error = %v, want ErrIncidentClosed", err)
	}
}

func TestSnapshotRestorePreservesTreeAndDeadlines(t *testing.T) {
	a := newArbiter()
	primary := declareIncident(t, a, baseIncident())

	duplicateReq := baseIncident()
	duplicateReq.DataClass = impl.DataPublic
	duplicate := declareIncident(t, a, duplicateReq)
	merged, err := a.Merge(primary.ID, duplicate.ID, arbiterNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	storedPrimary, ok := restored.Get(primary.ID)
	if !ok {
		t.Fatalf("restored primary %q missing", primary.ID)
	}
	if storedPrimary.Level != merged.Level {
		t.Fatalf("restored level = %d, want %d", storedPrimary.Level, merged.Level)
	}
	if !storedPrimary.Deadline.Equal(merged.Deadline) {
		t.Fatalf("restored deadline = %v, want %v", storedPrimary.Deadline, merged.Deadline)
	}
	if !hasString(storedPrimary.Sources, duplicate.ID) {
		t.Fatalf("restored sources = %v, want duplicate %q", storedPrimary.Sources, duplicate.ID)
	}

	storedDuplicate, ok := restored.Get(duplicate.ID)
	if !ok {
		t.Fatalf("restored duplicate %q missing", duplicate.ID)
	}
	if storedDuplicate.State != impl.IncidentMerged || storedDuplicate.MergedInto != primary.ID {
		t.Fatalf("restored duplicate = %+v", storedDuplicate)
	}
}
