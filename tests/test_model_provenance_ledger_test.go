package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other2-04"
)

var provenanceNow = time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

func newProvenance() *impl.ModelProvenanceLedger {
	return impl.NewModelProvenanceLedger(impl.ProvenanceConfig{
		TrustedSigners: map[string][]string{
			impl.EnvHighRisk:   {"security-eval", "red-team-lead"},
			impl.EnvRestricted: {"security-eval"},
		},
		EvidenceMaxAge:  30 * 24 * time.Hour,
		MaxLineageDepth: 16,
	})
}

func baseDataset() impl.DatasetRef {
	return impl.DatasetRef{ID: "ds-train", Digest: "sha256:ds-1", Source: "vendor:internal"}
}

func baseRecord() impl.ModelRecord {
	return impl.ModelRecord{
		Digest:       "sha256:model-1",
		Name:         "ranker-v3",
		Datasets:     []impl.DatasetRef{baseDataset()},
		CodeCommit:   "commit-abc",
		BuildRecord:  "build-77",
		RegisteredAt: provenanceNow,
	}
}

func registerModel(t *testing.T, l *impl.ModelProvenanceLedger, rec impl.ModelRecord) impl.Model {
	t.Helper()
	m, err := l.Register(rec)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	return m
}

func validAttestation() impl.Attestation {
	return impl.Attestation{
		Name:      "safety-eval",
		Passed:    true,
		SignedBy:  "security-eval",
		IssuedAt:  provenanceNow,
		ExpiresAt: provenanceNow.Add(7 * 24 * time.Hour),
		RedTeam:   true,
	}
}

func reasonContains(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want || strings.Contains(reason, want) {
			return true
		}
	}
	return false
}

func TestRegisterRequiresCompleteProvenance(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}

	noDigest := baseRecord()
	noDigest.Digest = " "
	if _, err := l.Register(noDigest); !errors.Is(err, impl.ErrInvalidDigest) {
		t.Fatalf("blank digest error = %v, want ErrInvalidDigest", err)
	}

	noDatasets := baseRecord()
	noDatasets.Datasets = nil
	if _, err := l.Register(noDatasets); !errors.Is(err, impl.ErrMissingDatasets) {
		t.Fatalf("missing datasets error = %v, want ErrMissingDatasets", err)
	}

	noCode := baseRecord()
	noCode.CodeCommit = ""
	if _, err := l.Register(noCode); !errors.Is(err, impl.ErrMissingCode) {
		t.Fatalf("missing code error = %v, want ErrMissingCode", err)
	}

	noBuild := baseRecord()
	noBuild.BuildRecord = "  "
	if _, err := l.Register(noBuild); !errors.Is(err, impl.ErrMissingBuild) {
		t.Fatalf("missing build error = %v, want ErrMissingBuild", err)
	}
}

func TestRegisterRejectsDuplicateDigest(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}

	first := registerModel(t, l, baseRecord())
	again := registerModel(t, l, baseRecord())
	if again.ID != first.ID {
		t.Fatalf("identical re-register returned %q, want %q", again.ID, first.ID)
	}

	conflict := baseRecord()
	conflict.CodeCommit = "commit-different"
	if _, err := l.Register(conflict); !errors.Is(err, impl.ErrDigestConflict) {
		t.Fatalf("conflicting digest error = %v, want ErrDigestConflict", err)
	}
}

func TestRegisterRejectsDanglingDataset(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}

	rec := baseRecord()
	rec.Datasets = []impl.DatasetRef{{ID: "ds-missing", Digest: "sha256:missing", Source: "vendor:unknown"}}
	if _, err := l.Register(rec); !errors.Is(err, impl.ErrDanglingReference) {
		t.Fatalf("dangling dataset error = %v, want ErrDanglingReference", err)
	}
}

func TestRegisterRejectsCyclicDatasetSource(t *testing.T) {
	l := newProvenance()
	rec := baseRecord()
	cyclic := impl.DatasetRef{ID: "ds-cycle", Digest: "sha256:cycle", Source: "model:" + rec.Digest}
	if err := l.RegisterDataset(cyclic); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	rec.Datasets = []impl.DatasetRef{cyclic}

	if _, err := l.Register(rec); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("cyclic source error = %v, want ErrCycle", err)
	}
}

func TestAttestRequiresRegisteredModel(t *testing.T) {
	l := newProvenance()

	if err := l.Attest("model-missing", validAttestation(), provenanceNow); !errors.Is(err, impl.ErrModelNotFound) {
		t.Fatalf("unknown model attest error = %v, want ErrModelNotFound", err)
	}
}

func TestAttestRejectsExpiredEvidence(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())

	expired := validAttestation()
	expired.IssuedAt = provenanceNow.Add(-48 * time.Hour)
	expired.ExpiresAt = provenanceNow.Add(-time.Hour)
	if err := l.Attest(m.ID, expired, provenanceNow); !errors.Is(err, impl.ErrEvidenceExpired) {
		t.Fatalf("expired attestation error = %v, want ErrEvidenceExpired", err)
	}
}

func TestAdmitHighRiskRequiresPassedEvidence(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())

	admission, err := l.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if admission.Decision != impl.DecisionDeny {
		t.Fatalf("decision without evidence = %q, want %q", admission.Decision, impl.DecisionDeny)
	}
	if !reasonContains(admission.Reasons, "no_passed_evidence") {
		t.Fatalf("deny reasons = %v, want no_passed_evidence", admission.Reasons)
	}
}

func TestAdmitHighRiskRejectsExpiredEvidence(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())
	if err := l.Attest(m.ID, validAttestation(), provenanceNow); err != nil {
		t.Fatalf("Attest failed: %v", err)
	}

	admission, err := l.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(8*24*time.Hour))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if admission.Decision != impl.DecisionDeny {
		t.Fatalf("decision with expired evidence = %q, want %q", admission.Decision, impl.DecisionDeny)
	}
	if !reasonContains(admission.Reasons, "evidence_expired") {
		t.Fatalf("deny reasons = %v, want evidence_expired", admission.Reasons)
	}
}

func TestAdmitRestrictedAllowsIncompleteProvenance(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())

	admission, err := l.Admit(m.ID, impl.EnvRestricted, provenanceNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if admission.Decision != impl.DecisionAdmit {
		t.Fatalf("restricted decision = %q, want %q", admission.Decision, impl.DecisionAdmit)
	}
	if admission.Env != impl.EnvRestricted || admission.ModelID != m.ID {
		t.Fatalf("admission = %+v", admission)
	}
}

func TestAdmitDeniesRevokedModel(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())
	if err := l.Attest(m.ID, validAttestation(), provenanceNow); err != nil {
		t.Fatalf("Attest failed: %v", err)
	}

	before, err := l.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Admit before revoke failed: %v", err)
	}
	if before.Decision != impl.DecisionAdmit {
		t.Fatalf("valid model decision = %q, want %q", before.Decision, impl.DecisionAdmit)
	}

	revoked, err := l.Revoke(impl.RevokeTarget{Kind: impl.RevokeKindModel, ID: m.ID}, "leaked weights", provenanceNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if revoked != 1 {
		t.Fatalf("revoked model count = %d, want 1", revoked)
	}

	after, err := l.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("Admit after revoke failed: %v", err)
	}
	if after.Decision != impl.DecisionDeny {
		t.Fatalf("revoked model decision = %q, want %q", after.Decision, impl.DecisionDeny)
	}
	if !reasonContains(after.Reasons, "model_revoked") {
		t.Fatalf("deny reasons = %v, want model_revoked", after.Reasons)
	}
}

func TestRevokeDatasetInvalidatesReferencingModels(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	if err := l.RegisterDataset(impl.DatasetRef{ID: "ds-other", Digest: "sha256:ds-2", Source: "vendor:other"}); err != nil {
		t.Fatalf("RegisterDataset(ds-other) failed: %v", err)
	}

	first := baseRecord()
	first.Digest = "sha256:model-a"
	firstModel := registerModel(t, l, first)
	second := baseRecord()
	second.Digest = "sha256:model-b"
	second.Datasets = []impl.DatasetRef{{ID: "ds-other", Digest: "sha256:ds-2", Source: "vendor:other"}}
	secondModel := registerModel(t, l, second)

	for _, id := range []string{firstModel.ID, secondModel.ID} {
		if err := l.Attest(id, validAttestation(), provenanceNow); err != nil {
			t.Fatalf("Attest(%s) failed: %v", id, err)
		}
	}

	affected, err := l.Revoke(impl.RevokeTarget{Kind: impl.RevokeKindDataset, ID: "ds-train"}, "dataset withdrawn", provenanceNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("Revoke dataset failed: %v", err)
	}
	if affected != 1 {
		t.Fatalf("affected model count = %d, want 1", affected)
	}

	if _, ok := l.Status(firstModel.ID); !ok {
		t.Fatalf("first model %q missing", firstModel.ID)
	}
	storedFirst, _ := l.Status(firstModel.ID)
	if !storedFirst.Revoked {
		t.Fatal("model referencing the revoked dataset is not revoked")
	}
	storedSecond, _ := l.Status(secondModel.ID)
	if storedSecond.Revoked {
		t.Fatal("unrelated model was revoked with the dataset")
	}

	denied, err := l.Admit(firstModel.ID, impl.EnvHighRisk, provenanceNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if denied.Decision != impl.DecisionDeny {
		t.Fatalf("model with revoked dataset decision = %q, want %q", denied.Decision, impl.DecisionDeny)
	}
}

func TestTraceReturnsLineagePath(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())

	lineage, err := l.Trace(m.ID)
	if err != nil {
		t.Fatalf("Trace failed: %v", err)
	}
	if lineage.ModelID != m.ID {
		t.Fatalf("lineage model = %q, want %q", lineage.ModelID, m.ID)
	}
	if len(lineage.Datasets) != 1 || lineage.Datasets[0] != "ds-train" {
		t.Fatalf("lineage datasets = %v, want [ds-train]", lineage.Datasets)
	}
	if lineage.Code != "commit-abc" {
		t.Fatalf("lineage code = %q, want commit-abc", lineage.Code)
	}
	if lineage.Depth < 1 {
		t.Fatalf("lineage depth = %d, want at least 1", lineage.Depth)
	}
	joined := strings.Join(lineage.Path, ">")
	if !strings.Contains(joined, m.ID) || !strings.Contains(joined, "ds-train") {
		t.Fatalf("lineage path = %v, want model and dataset", lineage.Path)
	}
}

func TestSnapshotRestorePreservesRevocation(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())
	if err := l.Attest(m.ID, validAttestation(), provenanceNow); err != nil {
		t.Fatalf("Attest failed: %v", err)
	}
	if _, err := l.Revoke(impl.RevokeTarget{Kind: impl.RevokeKindModel, ID: m.ID}, "incident", provenanceNow.Add(time.Hour)); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newProvenance()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Status(m.ID)
	if !ok {
		t.Fatalf("restored model %q missing", m.ID)
	}
	if !stored.Revoked {
		t.Fatal("restored model lost its revocation state")
	}
	admission, err := restored.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Admit after restore failed: %v", err)
	}
	if admission.Decision != impl.DecisionDeny {
		t.Fatalf("restored revoked model decision = %q, want %q", admission.Decision, impl.DecisionDeny)
	}
}

func TestConcurrentRegisterSingleModel(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var successes int32
	ids := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := l.Register(baseRecord())
			if err == nil {
				atomic.AddInt32(&successes, 1)
				ids <- m.ID
			}
		}()
	}
	wg.Wait()
	close(ids)

	if successes != workers {
		t.Fatalf("successful concurrent registrations = %d, want %d", successes, workers)
	}
	distinct := map[string]bool{}
	for id := range ids {
		distinct[id] = true
	}
	if len(distinct) != 1 {
		t.Fatalf("concurrent registrations produced %d model ids, want 1", len(distinct))
	}
}

func TestConcurrentRevokeCountsSingleModel(t *testing.T) {
	l := newProvenance()
	if err := l.RegisterDataset(baseDataset()); err != nil {
		t.Fatalf("RegisterDataset failed: %v", err)
	}
	m := registerModel(t, l, baseRecord())
	if err := l.Attest(m.ID, validAttestation(), provenanceNow); err != nil {
		t.Fatalf("Attest failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var revokedTotal int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			n, err := l.Revoke(
				impl.RevokeTarget{Kind: impl.RevokeKindModel, ID: m.ID},
				fmt.Sprintf("reason-%d", idx),
				provenanceNow.Add(time.Hour),
			)
			if err == nil {
				atomic.AddInt32(&revokedTotal, int32(n))
			}
		}(i)
	}
	wg.Wait()

	if revokedTotal != 1 {
		t.Fatalf("concurrent revoke total = %d, want 1", revokedTotal)
	}
	admission, err := l.Admit(m.ID, impl.EnvHighRisk, provenanceNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if admission.Decision != impl.DecisionDeny {
		t.Fatalf("decision after concurrent revoke = %q, want %q", admission.Decision, impl.DecisionDeny)
	}
}
