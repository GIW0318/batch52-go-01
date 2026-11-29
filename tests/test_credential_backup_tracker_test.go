package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth2-04"
)

var backupNow = time.Date(2026, 11, 27, 11, 5, 0, 0, time.UTC)

func trackerConfig() impl.TrackerConfig {
	return impl.TrackerConfig{
		MaxCredentialsPerUser: 4,
		StaleWindow:           time.Hour,
	}
}

func newTracker(t *testing.T) *impl.CredentialBackupTracker {
	t.Helper()
	tracker := impl.NewCredentialBackupTracker(trackerConfig())
	tracker.SetNow(backupNow)
	return tracker
}

func enrollCredential(t *testing.T, tracker *impl.CredentialBackupTracker, e impl.Enrollment) impl.Credential {
	t.Helper()
	cred, err := tracker.Enroll(e)
	if err != nil {
		t.Fatalf("Enroll(%s) failed: %v", e.CredentialID, err)
	}
	return cred
}

func enrollment(credentialID, user, tenant string, eligible bool) impl.Enrollment {
	return impl.Enrollment{
		CredentialID:    credentialID,
		User:            user,
		Tenant:          tenant,
		AuthenticatorID: "auth-1",
		Model:           "model-x",
		BackupEligible:  eligible,
	}
}

func TestEnrollValidatesIdentifiers(t *testing.T) {
	tracker := newTracker(t)

	blankCredential := enrollment("", "user-a", "tenant-a", true)
	if _, err := tracker.Enroll(blankCredential); !errors.Is(err, impl.ErrInvalidCredential) {
		t.Fatalf("blank credential error = %v, want ErrInvalidCredential", err)
	}
	blankUser := enrollment("cred-1", "   ", "tenant-a", true)
	if _, err := tracker.Enroll(blankUser); !errors.Is(err, impl.ErrInvalidUser) {
		t.Fatalf("blank user error = %v, want ErrInvalidUser", err)
	}
	blankTenant := enrollment("cred-1", "user-a", "", true)
	if _, err := tracker.Enroll(blankTenant); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	blankAuthenticator := enrollment("cred-1", "user-a", "tenant-a", true)
	blankAuthenticator.AuthenticatorID = " "
	if _, err := tracker.Enroll(blankAuthenticator); !errors.Is(err, impl.ErrInvalidAuthenticator) {
		t.Fatalf("blank authenticator error = %v, want ErrInvalidAuthenticator", err)
	}
}

func TestEnrollRejectsDuplicateCredential(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))

	duplicate := enrollment("cred-1", "user-a", "tenant-a", true)
	if _, err := tracker.Enroll(duplicate); !errors.Is(err, impl.ErrCredentialExists) {
		t.Fatalf("duplicate credential error = %v, want ErrCredentialExists", err)
	}
}

func TestEnrollEnforcesPerUserQuota(t *testing.T) {
	cfg := trackerConfig()
	cfg.MaxCredentialsPerUser = 2
	tracker := impl.NewCredentialBackupTracker(cfg)
	tracker.SetNow(backupNow)

	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))
	enrollCredential(t, tracker, enrollment("cred-2", "user-a", "tenant-a", true))
	if _, err := tracker.Enroll(enrollment("cred-3", "user-a", "tenant-a", true)); !errors.Is(err, impl.ErrUserQuota) {
		t.Fatalf("third credential error = %v, want ErrUserQuota", err)
	}
	if _, err := tracker.Enroll(enrollment("cred-4", "user-b", "tenant-a", true)); err != nil {
		t.Fatalf("enrollment for another user failed: %v", err)
	}
}

func TestEnrollRejectsInconsistentBackupState(t *testing.T) {
	tracker := newTracker(t)
	e := enrollment("cred-1", "user-a", "tenant-a", false)
	e.BackupState = true

	if _, err := tracker.Enroll(e); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("inconsistent enrollment error = %v, want ErrInvalidTransition", err)
	}
}

func TestClassifyMapsThreeClasses(t *testing.T) {
	tracker := newTracker(t)

	single := enrollment("cred-single", "user-a", "tenant-a", false)
	enrollCredential(t, tracker, single)
	synced := enrollment("cred-synced", "user-a", "tenant-a", true)
	synced.BackupState = true
	enrollCredential(t, tracker, synced)
	unknown := enrollment("cred-unknown", "user-a", "tenant-a", true)
	enrollCredential(t, tracker, unknown)

	cases := []struct {
		id   string
		want impl.Class
	}{
		{"cred-single", impl.ClassSingleDevice},
		{"cred-synced", impl.ClassSynced},
		{"cred-unknown", impl.ClassUnknown},
	}
	for _, tc := range cases {
		got, err := tracker.Classify(tc.id)
		if err != nil {
			t.Fatalf("Classify(%s) failed: %v", tc.id, err)
		}
		if got != tc.want {
			t.Fatalf("Classify(%s) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestClassifyUnknownAndRevoked(t *testing.T) {
	tracker := newTracker(t)

	if _, err := tracker.Classify("cred-missing"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown credential error = %v, want ErrCredentialUnknown", err)
	}
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))
	if err := tracker.Revoke("cred-1"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := tracker.Classify("cred-1"); !errors.Is(err, impl.ErrRevoked) {
		t.Fatalf("revoked credential error = %v, want ErrRevoked", err)
	}
	if err := tracker.Revoke("cred-1"); !errors.Is(err, impl.ErrAlreadyRevoked) {
		t.Fatalf("second Revoke error = %v, want ErrAlreadyRevoked", err)
	}
}

func TestObserveRejectsEligibilityUpgrade(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", false))

	_, err := tracker.Observe("cred-1", 1, true, true)
	if !errors.Is(err, impl.ErrEligibilityImmutable) {
		t.Fatalf("eligibility upgrade error = %v, want ErrEligibilityImmutable", err)
	}
	class, err := tracker.Classify("cred-1")
	if err != nil || class != impl.ClassSingleDevice {
		t.Fatalf("class after rejected observation = %v, %v", class, err)
	}
	stats, err := tracker.Stats("user-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.LastSeq != 0 || stats.Ignored != 0 {
		t.Fatalf("stats after rejected observation = %+v, want untouched sequence", stats)
	}
}

func TestObserveIgnoresDuplicateSequence(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))

	if _, err := tracker.Observe("cred-1", 2, true, true); err != nil {
		t.Fatalf("first Observe failed: %v", err)
	}
	if _, err := tracker.Observe("cred-1", 2, true, false); !errors.Is(err, impl.ErrStaleObservation) {
		t.Fatalf("duplicate sequence error = %v, want ErrStaleObservation", err)
	}
	class, err := tracker.Classify("cred-1")
	if err != nil || class != impl.ClassSynced {
		t.Fatalf("class after duplicate observation = %v, %v, want synced", class, err)
	}
	stats, err := tracker.Stats("user-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Ignored != 1 || stats.LastSeq != 2 {
		t.Fatalf("stats = %+v, want one ignored observation at sequence 2", stats)
	}
}

func TestObserveMovesBackupStateBothWays(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))

	backed, err := tracker.Observe("cred-1", 2, true, true)
	if err != nil {
		t.Fatalf("Observe(backed) failed: %v", err)
	}
	if !backed.BackupState || backed.LastSeq != 2 {
		t.Fatalf("credential after backed observation = %+v", backed)
	}
	if !backed.LastObserved.Equal(backupNow) {
		t.Fatalf("last observed = %v, want %v", backed.LastObserved, backupNow)
	}
	unbacked, err := tracker.Observe("cred-1", 3, true, false)
	if err != nil {
		t.Fatalf("Observe(unbacked) failed: %v", err)
	}
	if unbacked.BackupState || unbacked.LastSeq != 3 {
		t.Fatalf("credential after unbacked observation = %+v", unbacked)
	}
	class, err := tracker.Classify("cred-1")
	if err != nil || class != impl.ClassUnknown {
		t.Fatalf("class after unbacked observation = %v, %v, want unknown", class, err)
	}
}

func TestAllowDeniesStaleCredential(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", false))
	if err := tracker.Policy("tenant-a", impl.TenantPolicy{AllowSynced: true, Operations: []string{"payment"}, MaxStale: 5 * time.Minute}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	tracker.SetNow(backupNow.Add(10 * time.Minute))

	decision, err := tracker.Allow("tenant-a", "cred-1", "payment")
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if decision.Allowed || decision.Reason != impl.ReasonStale {
		t.Fatalf("decision = %+v, want stale denial", decision)
	}
	if decision.Class != impl.ClassSingleDevice {
		t.Fatalf("decision class = %v, want single device", decision.Class)
	}
}

func TestAllowGatesSyncedOperations(t *testing.T) {
	tracker := newTracker(t)
	synced := enrollment("cred-synced", "user-a", "tenant-a", true)
	synced.BackupState = true
	enrollCredential(t, tracker, synced)
	enrollCredential(t, tracker, enrollment("cred-single", "user-a", "tenant-a", false))
	other := enrollment("cred-other", "user-b", "tenant-b", true)
	other.BackupState = true
	enrollCredential(t, tracker, other)

	if err := tracker.Policy("tenant-a", impl.TenantPolicy{AllowSynced: true, Operations: []string{"payment"}, MaxStale: time.Hour}); err != nil {
		t.Fatalf("Policy(tenant-a) failed: %v", err)
	}
	if err := tracker.Policy("tenant-b", impl.TenantPolicy{AllowSynced: false, Operations: []string{"payment"}, MaxStale: time.Hour}); err != nil {
		t.Fatalf("Policy(tenant-b) failed: %v", err)
	}

	decision, err := tracker.Allow("tenant-a", "cred-synced", "payment")
	if err != nil || !decision.Allowed || decision.Reason != impl.ReasonAllowed {
		t.Fatalf("synced payment decision = %+v err=%v, want allowed", decision, err)
	}
	decision, err = tracker.Allow("tenant-a", "cred-synced", "export")
	if err != nil {
		t.Fatalf("Allow(export) failed: %v", err)
	}
	if decision.Allowed || decision.Reason != impl.ReasonOperationDenied {
		t.Fatalf("synced export decision = %+v, want operation denial", decision)
	}
	decision, err = tracker.Allow("tenant-a", "cred-single", "export")
	if err != nil || !decision.Allowed || decision.Class != impl.ClassSingleDevice {
		t.Fatalf("single device decision = %+v err=%v, want allowed", decision, err)
	}
	decision, err = tracker.Allow("tenant-b", "cred-other", "payment")
	if err != nil {
		t.Fatalf("Allow(tenant-b) failed: %v", err)
	}
	if decision.Allowed || decision.Reason != impl.ReasonSyncDisabled {
		t.Fatalf("tenant-b decision = %+v, want sync disabled denial", decision)
	}
}

func TestAllowTreatsUnknownStateStrictly(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))
	if err := tracker.Policy("tenant-a", impl.TenantPolicy{AllowSynced: true, Operations: []string{"payment"}, MaxStale: time.Hour}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}

	decision, err := tracker.Allow("tenant-a", "cred-1", "payment")
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if decision.Allowed || decision.Reason != impl.ReasonUnknownState {
		t.Fatalf("decision = %+v, want unknown state denial", decision)
	}
	if decision.Class != impl.ClassUnknown {
		t.Fatalf("decision class = %v, want unknown", decision.Class)
	}
}

func TestAllowRejectsCrossTenantAndUnknown(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", false))
	if err := tracker.Policy("tenant-a", impl.TenantPolicy{AllowSynced: true, Operations: []string{"payment"}, MaxStale: time.Hour}); err != nil {
		t.Fatalf("Policy failed: %v", err)
	}

	if _, err := tracker.Allow("tenant-a", "cred-missing", "payment"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown credential error = %v, want ErrCredentialUnknown", err)
	}
	if _, err := tracker.Allow("tenant-b", "cred-1", "payment"); !errors.Is(err, impl.ErrTenantMismatch) {
		t.Fatalf("cross tenant error = %v, want ErrTenantMismatch", err)
	}
	if _, err := tracker.Allow("tenant-a", "cred-1", "  "); !errors.Is(err, impl.ErrInvalidOperation) {
		t.Fatalf("blank operation error = %v, want ErrInvalidOperation", err)
	}
	if _, err := tracker.Allow("tenant-c", "cred-1", "payment"); !errors.Is(err, impl.ErrPolicyMissing) {
		t.Fatalf("missing policy error = %v, want ErrPolicyMissing", err)
	}
}

func TestConcurrentObserveKeepsHighestSequence(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))

	const workers = 8
	var wg sync.WaitGroup
	for seq := uint64(1); seq <= workers; seq++ {
		wg.Add(1)
		go func(n uint64) {
			defer wg.Done()
			_, _ = tracker.Observe("cred-1", n, true, n%2 == 0)
		}(seq)
	}
	wg.Wait()

	stats, err := tracker.Stats("user-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.LastSeq != workers {
		t.Fatalf("last sequence = %d, want %d", stats.LastSeq, workers)
	}
	class, err := tracker.Classify("cred-1")
	if err != nil || class != impl.ClassSynced {
		t.Fatalf("class = %v, %v, want synced state of the newest observation", class, err)
	}
}

func TestSnapshotRestoreKeepsStateAndTombstones(t *testing.T) {
	tracker := newTracker(t)
	enrollCredential(t, tracker, enrollment("cred-1", "user-a", "tenant-a", true))
	enrollCredential(t, tracker, enrollment("cred-2", "user-a", "tenant-a", true))
	if _, err := tracker.Observe("cred-1", 2, true, true); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := tracker.Revoke("cred-2"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}

	data, err := tracker.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewCredentialBackupTracker(trackerConfig())
	restored.SetNow(backupNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	class, err := restored.Classify("cred-1")
	if err != nil || class != impl.ClassSynced {
		t.Fatalf("restored class = %v, %v, want synced", class, err)
	}
	if _, err := restored.Classify("cred-2"); !errors.Is(err, impl.ErrRevoked) {
		t.Fatalf("restored tombstone error = %v, want ErrRevoked", err)
	}
	stats, err := restored.Stats("user-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Synced != 1 || stats.Revoked != 1 {
		t.Fatalf("restored stats = %+v, want one synced and one revoked", stats)
	}
	if err := restored.Restore([]byte("}{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken payload error = %v, want ErrBadSnapshot", err)
	}
	class, err = restored.Classify("cred-1")
	if err != nil || class != impl.ClassSynced {
		t.Fatalf("state damaged by rejected Restore: %v, %v", class, err)
	}
}
