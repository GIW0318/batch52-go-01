package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth-04"
)

var mergeBase = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func newJournal() *impl.IdentityMergeJournal {
	j := impl.NewIdentityMergeJournal(impl.MergeConfig{ProposalTTL: time.Hour, RevertWindow: 24 * time.Hour})
	j.SetNow(mergeBase)
	return j
}

func registeredJournal(t *testing.T) *impl.IdentityMergeJournal {
	t.Helper()
	j := newJournal()
	if err := j.RegisterAccount("tenant-a", "primary", impl.Assets{
		Credentials: []impl.Credential{{Type: "password", Value: "p1"}, {Type: "totp", Value: "t1"}},
		Groups:      []string{"eng"},
		Devices:     []string{"d1"},
	}); err != nil {
		t.Fatalf("RegisterAccount(primary) failed: %v", err)
	}
	if err := j.RegisterAccount("tenant-a", "legacy", impl.Assets{
		Credentials: []impl.Credential{{Type: "certificate", Value: "c1"}},
		Groups:      []string{"eng", "ops"},
		Devices:     []string{"d1", "d2"},
	}); err != nil {
		t.Fatalf("RegisterAccount(legacy) failed: %v", err)
	}
	return j
}

func proposeMerge(t *testing.T, j *impl.IdentityMergeJournal) impl.MergeID {
	t.Helper()
	id, err := j.Propose("tenant-a", "primary", "legacy", []impl.Proof{{Kind: "hr", Value: "employee-42"}})
	if err != nil {
		t.Fatalf("Propose failed: %v", err)
	}
	return id
}

func approveMerge(t *testing.T, j *impl.IdentityMergeJournal) impl.MergeID {
	t.Helper()
	proposed := proposeMerge(t, j)
	approved, err := j.Approve(proposed.ID, "manager")
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	return approved
}

func executeMerge(t *testing.T, j *impl.IdentityMergeJournal) impl.Result {
	t.Helper()
	approved := approveMerge(t, j)
	result, err := j.Execute(approved.ID)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	return result
}

func TestRegisterAccountRejectsInvalidInput(t *testing.T) {
	j := newJournal()

	if err := j.RegisterAccount(" ", "primary", impl.Assets{}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := j.RegisterAccount("tenant-a", "  ", impl.Assets{}); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank subject error = %v, want ErrInvalidSubject", err)
	}
	if err := j.RegisterAccount("tenant-a", "primary", impl.Assets{}); err != nil {
		t.Fatalf("RegisterAccount failed: %v", err)
	}
	if err := j.RegisterAccount("tenant-a", "primary", impl.Assets{}); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("duplicate account error = %v, want ErrAccountExists", err)
	}
	if _, err := j.AssetsOf("tenant-a", "missing"); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
}

func TestProposeRejectsInvalidInput(t *testing.T) {
	j := registeredJournal(t)
	evidence := []impl.Proof{{Kind: "hr", Value: "employee-42"}}

	if _, err := j.Propose(" ", "primary", "legacy", evidence); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := j.Propose("tenant-a", " ", "legacy", evidence); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank primary error = %v, want ErrInvalidSubject", err)
	}
	if _, err := j.Propose("tenant-a", "primary", "primary", evidence); !errors.Is(err, impl.ErrSameSubject) {
		t.Fatalf("same subject error = %v, want ErrSameSubject", err)
	}
	if _, err := j.Propose("tenant-a", "primary", "ghost", evidence); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown secondary error = %v, want ErrAccountNotFound", err)
	}
	if _, err := j.Propose("tenant-a", "primary", "legacy", nil); !errors.Is(err, impl.ErrEvidenceRequired) {
		t.Fatalf("missing evidence error = %v, want ErrEvidenceRequired", err)
	}
}

func TestProposeReturnsProposedMerge(t *testing.T) {
	j := registeredJournal(t)

	proposed := proposeMerge(t, j)
	if proposed.ID == "" || proposed.State != impl.StateProposed {
		t.Fatalf("merge = %+v, want non-empty id in proposed state", proposed)
	}
	if proposed.Tenant != "tenant-a" || proposed.Primary != "primary" || proposed.Secondary != "legacy" {
		t.Fatalf("merge binding = %+v", proposed)
	}
	conflicts, err := j.Conflicts(proposed.ID)
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none for disjoint credentials", conflicts)
	}
	canonical, err := j.Resolve("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if canonical.Subject != "legacy" || canonical.Merged {
		t.Fatalf("canonical before execute = %+v, want legacy unmerged", canonical)
	}
}

func TestApproveRequiresProposedState(t *testing.T) {
	j := registeredJournal(t)

	if _, err := j.Approve("merge-missing", "manager"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("unknown merge error = %v, want ErrMergeNotFound", err)
	}
	proposed := proposeMerge(t, j)
	if _, err := j.Approve(proposed.ID, " "); !errors.Is(err, impl.ErrApproverRequired) {
		t.Fatalf("blank approver error = %v, want ErrApproverRequired", err)
	}
	approved, err := j.Approve(proposed.ID, "manager")
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if approved.State != impl.StateApproved {
		t.Fatalf("state = %q, want %q", approved.State, impl.StateApproved)
	}
	if _, err := j.Approve(proposed.ID, "manager"); !errors.Is(err, impl.ErrMergeState) {
		t.Fatalf("second approve error = %v, want ErrMergeState", err)
	}
}

func TestApproveRecordsApproverInHistory(t *testing.T) {
	j := registeredJournal(t)
	approved := approveMerge(t, j)

	events, err := j.History("primary")
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("history length = %d, want at least 2", len(events))
	}
	found := false
	lastSeq := 0
	for _, event := range events {
		if event.Seq <= lastSeq {
			t.Fatalf("history sequence not ascending: %+v", events)
		}
		lastSeq = event.Seq
		if event.Kind == impl.EventApproved {
			found = true
			if event.Actor != "manager" {
				t.Fatalf("approved event actor = %q, want manager", event.Actor)
			}
			if event.MergeID != approved.ID {
				t.Fatalf("approved event merge = %q, want %q", event.MergeID, approved.ID)
			}
		}
	}
	if !found {
		t.Fatalf("no approved event in history %+v", events)
	}
}

func TestExecuteRequiresApproval(t *testing.T) {
	j := registeredJournal(t)

	if _, err := j.Execute("merge-missing"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("unknown merge error = %v, want ErrMergeNotFound", err)
	}
	proposed := proposeMerge(t, j)
	if _, err := j.Execute(proposed.ID); !errors.Is(err, impl.ErrMergeState) {
		t.Fatalf("execute before approve error = %v, want ErrMergeState", err)
	}
}

func TestExecuteMergesAssetsAndAliases(t *testing.T) {
	j := registeredJournal(t)
	result := executeMerge(t, j)

	if result.MergeID == "" || result.Canonical != "primary" || result.Reverted {
		t.Fatalf("result = %+v", result)
	}
	if result.Credentials != 3 || result.Groups != 2 || result.Devices != 2 {
		t.Fatalf("result counts = %d/%d/%d, want 3/2/2", result.Credentials, result.Groups, result.Devices)
	}
	if !result.WindowEndsAt.Equal(mergeBase.Add(24 * time.Hour)) {
		t.Fatalf("window ends at = %v, want %v", result.WindowEndsAt, mergeBase.Add(24*time.Hour))
	}

	canonical, err := j.Resolve("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if canonical.Subject != "primary" || !canonical.Merged || canonical.MergeID != result.MergeID {
		t.Fatalf("canonical = %+v, want legacy merged into primary", canonical)
	}
	assets, err := j.AssetsOf("tenant-a", "primary")
	if err != nil {
		t.Fatalf("AssetsOf failed: %v", err)
	}
	if len(assets.Credentials) != 3 || len(assets.Groups) != 2 || len(assets.Devices) != 2 {
		t.Fatalf("merged assets = %d creds/%d groups/%d devices, want 3/2/2", len(assets.Credentials), len(assets.Groups), len(assets.Devices))
	}
}

func TestExecuteIsIdempotent(t *testing.T) {
	j := registeredJournal(t)
	first := executeMerge(t, j)

	second, err := j.Execute(first.MergeID)
	if err != nil {
		t.Fatalf("second Execute failed: %v", err)
	}
	if second.MergeID != first.MergeID || second.Credentials != first.Credentials {
		t.Fatalf("second result = %+v, want repeat of %+v", second, first)
	}
	assets, err := j.AssetsOf("tenant-a", "primary")
	if err != nil {
		t.Fatalf("AssetsOf failed: %v", err)
	}
	if len(assets.Credentials) != 3 {
		t.Fatalf("credentials after repeated execute = %d, want 3", len(assets.Credentials))
	}
}

func TestRevertRestoresOwnership(t *testing.T) {
	j := registeredJournal(t)
	result := executeMerge(t, j)

	reverted, err := j.Revert(result.MergeID, "wrong person")
	if err != nil {
		t.Fatalf("Revert failed: %v", err)
	}
	if !reverted.Reverted || reverted.Canonical != "primary" {
		t.Fatalf("revert result = %+v", reverted)
	}

	canonical, err := j.Resolve("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if canonical.Subject != "legacy" || canonical.Merged {
		t.Fatalf("canonical after revert = %+v, want legacy standalone", canonical)
	}
	primaryAssets, err := j.AssetsOf("tenant-a", "primary")
	if err != nil {
		t.Fatalf("AssetsOf(primary) failed: %v", err)
	}
	if len(primaryAssets.Credentials) != 2 || len(primaryAssets.Groups) != 1 || len(primaryAssets.Devices) != 1 {
		t.Fatalf("primary assets = %d/%d/%d, want 2/1/1", len(primaryAssets.Credentials), len(primaryAssets.Groups), len(primaryAssets.Devices))
	}
	legacyAssets, err := j.AssetsOf("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("AssetsOf(legacy) failed: %v", err)
	}
	if len(legacyAssets.Credentials) != 1 || len(legacyAssets.Groups) != 2 || len(legacyAssets.Devices) != 2 {
		t.Fatalf("legacy assets = %d/%d/%d, want 1/2/2", len(legacyAssets.Credentials), len(legacyAssets.Groups), len(legacyAssets.Devices))
	}
}

func TestRevertRejectsInvalidState(t *testing.T) {
	j := registeredJournal(t)

	if _, err := j.Revert("merge-missing", "typo"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("unknown merge error = %v, want ErrMergeNotFound", err)
	}
	proposed := proposeMerge(t, j)
	if _, err := j.Revert(proposed.ID, "typo"); !errors.Is(err, impl.ErrMergeState) {
		t.Fatalf("revert before execute error = %v, want ErrMergeState", err)
	}

	other := registeredJournal(t)
	result := executeMerge(t, other)
	if _, err := other.Revert(result.MergeID, "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
}

func TestHistoryKeepsPreexistingRecords(t *testing.T) {
	j := registeredJournal(t)
	executeMerge(t, j)

	events, err := j.History("legacy")
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(events) < 4 {
		t.Fatalf("history length = %d, want at least 4", len(events))
	}
	if events[0].Kind != impl.EventRegistered || events[0].Subject != "legacy" {
		t.Fatalf("first event = %+v, want the original registration", events[0])
	}
	kinds := map[string]bool{}
	for _, event := range events {
		if event.Subject != "legacy" {
			t.Fatalf("event for foreign subject in legacy history: %+v", event)
		}
		kinds[event.Kind] = true
	}
	for _, want := range []string{impl.EventRegistered, impl.EventProposed, impl.EventApproved, impl.EventExecuted} {
		if !kinds[want] {
			t.Fatalf("history missing %q event: %+v", want, events)
		}
	}
}

func TestPurgeRemovesJournalEntry(t *testing.T) {
	j := registeredJournal(t)

	proposed := proposeMerge(t, j)
	if err := j.Purge(proposed.ID); !errors.Is(err, impl.ErrMergeState) {
		t.Fatalf("purge pending merge error = %v, want ErrMergeState", err)
	}
	if err := j.Purge("merge-missing"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("purge unknown merge error = %v, want ErrMergeNotFound", err)
	}

	approved := approveMerge(t, j)
	result, err := j.Execute(approved.ID)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if err := j.Purge(result.MergeID); err != nil {
		t.Fatalf("Purge failed: %v", err)
	}
	if _, err := j.Approve(result.MergeID, "manager"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("approve after purge error = %v, want ErrMergeNotFound", err)
	}
	canonical, err := j.Resolve("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("Resolve after purge failed: %v", err)
	}
	if canonical.Subject != "primary" {
		t.Fatalf("canonical after purge = %+v, want primary", canonical)
	}
}

func TestSweepExpiresStaleProposals(t *testing.T) {
	j := newJournal()
	for _, subject := range []string{"alpha", "beta", "gamma", "delta"} {
		if err := j.RegisterAccount("tenant-a", subject, impl.Assets{}); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", subject, err)
		}
	}
	evidence := []impl.Proof{{Kind: "hr", Value: "employee-42"}}
	old, err := j.Propose("tenant-a", "alpha", "beta", evidence)
	if err != nil {
		t.Fatalf("Propose(old) failed: %v", err)
	}
	j.SetNow(mergeBase.Add(10 * time.Minute))
	fresh, err := j.Propose("tenant-a", "gamma", "delta", evidence)
	if err != nil {
		t.Fatalf("Propose(fresh) failed: %v", err)
	}

	if removed := j.Sweep(mergeBase.Add(65 * time.Minute)); removed != 1 {
		t.Fatalf("Sweep removed %d, want 1", removed)
	}
	if _, err := j.Approve(old.ID, "manager"); !errors.Is(err, impl.ErrMergeNotFound) {
		t.Fatalf("approve expired proposal error = %v, want ErrMergeNotFound", err)
	}
	if _, err := j.Approve(fresh.ID, "manager"); err != nil {
		t.Fatalf("approve fresh proposal failed: %v", err)
	}
}

func TestSnapshotRestorePreservesMergeState(t *testing.T) {
	j := registeredJournal(t)
	result := executeMerge(t, j)
	before, err := j.History("legacy")
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}

	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewIdentityMergeJournal(impl.MergeConfig{ProposalTTL: time.Hour, RevertWindow: 24 * time.Hour})
	restored.SetNow(mergeBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	canonical, err := restored.Resolve("tenant-a", "legacy")
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	if canonical.Subject != "primary" || !canonical.Merged {
		t.Fatalf("restored canonical = %+v", canonical)
	}
	assets, err := restored.AssetsOf("tenant-a", "primary")
	if err != nil {
		t.Fatalf("AssetsOf after restore failed: %v", err)
	}
	if len(assets.Credentials) != 3 {
		t.Fatalf("restored credentials = %d, want 3", len(assets.Credentials))
	}
	after, err := restored.History("legacy")
	if err != nil {
		t.Fatalf("History after restore failed: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("restored history length = %d, want %d", len(after), len(before))
	}
	again, err := restored.Execute(result.MergeID)
	if err != nil {
		t.Fatalf("Execute after restore failed: %v", err)
	}
	if again.Credentials != 3 {
		t.Fatalf("credentials after restored execute = %d, want 3", again.Credentials)
	}
}

func TestConcurrentExecuteMergesOnce(t *testing.T) {
	j := registeredJournal(t)
	approved := approveMerge(t, j)

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]int{}
	failures := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := j.Execute(approved.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				return
			}
			seen[result.MergeID]++
			if result.Credentials != 3 {
				failures++
			}
		}()
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("concurrent execute failures = %d, want 0", failures)
	}
	if len(seen) != 1 || seen[approved.ID] != workers {
		t.Fatalf("concurrent results = %v, want all %d under %s", seen, workers, approved.ID)
	}
	assets, err := j.AssetsOf("tenant-a", "primary")
	if err != nil {
		t.Fatalf("AssetsOf failed: %v", err)
	}
	if len(assets.Credentials) != 3 || len(assets.Groups) != 2 || len(assets.Devices) != 2 {
		t.Fatalf("assets after concurrent execute = %d/%d/%d, want 3/2/2", len(assets.Credentials), len(assets.Groups), len(assets.Devices))
	}
}
