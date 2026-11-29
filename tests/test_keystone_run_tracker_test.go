package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev-03"
)

var runStart = time.Date(2026, 11, 2, 19, 0, 0, 0, time.UTC)

func isoWeek(at time.Time) int {
	_, week := at.ISOWeek()
	return week
}

func keystoneTracker() *impl.KeystoneRunTracker {
	return impl.NewKeystoneRunTracker(impl.KeystoneConfig{
		MinLevel:   2,
		MaxLevel:   15,
		MaxAffixes: 2,
		VaultSlots: 3,
	})
}

func mustSetKey(t *testing.T, k *impl.KeystoneRunTracker, teamID string, level int) {
	t.Helper()
	if err := k.SetKey(teamID, level); err != nil {
		t.Fatalf("SetKey(%q, %d) error = %v, want nil", teamID, level, err)
	}
}

func mustStartRun(t *testing.T, k *impl.KeystoneRunTracker, runID, teamID string, members []string) impl.Run {
	t.Helper()
	run, err := k.StartRun(runID, teamID, members, runStart, 30*time.Minute)
	if err != nil {
		t.Fatalf("StartRun(%q, %q) error = %v, want nil", runID, teamID, err)
	}
	return run
}

func TestSetKeyValidatesTeamAndLevel(t *testing.T) {
	k := keystoneTracker()

	if err := k.SetKey("", 5); !errors.Is(err, impl.ErrInvalidTeam) {
		t.Fatalf("blank team error = %v, want ErrInvalidTeam", err)
	}
	if err := k.SetKey("raiders", 1); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("below minimum error = %v, want ErrInvalidLevel", err)
	}
	if err := k.SetKey("raiders", 16); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("above maximum error = %v, want ErrInvalidLevel", err)
	}
	mustSetKey(t, k, "raiders", 5)
	if got := k.KeyLevel("raiders"); got != 5 {
		t.Fatalf("key level = %d, want 5", got)
	}
}

func TestStartRunRequiresKeystoneAndValidInput(t *testing.T) {
	k := keystoneTracker()

	if _, err := k.StartRun("run-0", "raiders", []string{"a"}, runStart, 30*time.Minute); !errors.Is(err, impl.ErrNoKeystone) {
		t.Fatalf("start without keystone error = %v, want ErrNoKeystone", err)
	}
	mustSetKey(t, k, "raiders", 5)
	if _, err := k.StartRun("run-1", "raiders", nil, runStart, 30*time.Minute); !errors.Is(err, impl.ErrInvalidMember) {
		t.Fatalf("empty members error = %v, want ErrInvalidMember", err)
	}
	if _, err := k.StartRun("run-2", "raiders", []string{"a"}, runStart, 0); !errors.Is(err, impl.ErrInvalidDuration) {
		t.Fatalf("zero limit error = %v, want ErrInvalidDuration", err)
	}
}

func TestStartRunRejectsBusyTeam(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a", "b"})

	if _, err := k.StartRun("run-2", "raiders", []string{"a"}, runStart, 30*time.Minute); !errors.Is(err, impl.ErrTeamBusy) {
		t.Fatalf("second run error = %v, want ErrTeamBusy", err)
	}
}

func TestStartRunRejectsDuplicateRunID(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustSetKey(t, k, "wardens", 7)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	if _, err := k.StartRun("run-1", "wardens", []string{"b"}, runStart, 30*time.Minute); !errors.Is(err, impl.ErrRunExists) {
		t.Fatalf("duplicate run id error = %v, want ErrRunExists", err)
	}
}

func TestAddAffixRejectsBlankAndDuplicate(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	if err := k.AddAffix("run-1", "tyrannical"); err != nil {
		t.Fatalf("AddAffix(tyrannical) error = %v, want nil", err)
	}
	if err := k.AddAffix("run-1", "tyrannical"); !errors.Is(err, impl.ErrDuplicateAffix) {
		t.Fatalf("duplicate affix error = %v, want ErrDuplicateAffix", err)
	}
	if err := k.AddAffix("run-1", "   "); !errors.Is(err, impl.ErrInvalidAffix) {
		t.Fatalf("blank affix error = %v, want ErrInvalidAffix", err)
	}
	if err := k.AddAffix("run-missing", "bursting"); !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("unknown run error = %v, want ErrRunNotFound", err)
	}
}

func TestAddAffixLimitEnforced(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	if err := k.AddAffix("run-1", "tyrannical"); err != nil {
		t.Fatalf("AddAffix(first) error = %v, want nil", err)
	}
	if err := k.AddAffix("run-1", "bursting"); err != nil {
		t.Fatalf("AddAffix(second) error = %v, want nil", err)
	}
	if err := k.AddAffix("run-1", "fortified"); !errors.Is(err, impl.ErrAffixLimit) {
		t.Fatalf("third affix error = %v, want ErrAffixLimit", err)
	}
}

func TestTimeRemainingClampsAtZero(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	if got := k.TimeRemaining("run-1", runStart.Add(10*time.Minute)); got != 20*time.Minute {
		t.Fatalf("time remaining = %v, want 20m", got)
	}
	if got := k.TimeRemaining("run-1", runStart.Add(45*time.Minute)); got != 0 {
		t.Fatalf("expired time remaining = %v, want 0", got)
	}
	if got := k.TimeRemaining("run-missing", runStart); got != 0 {
		t.Fatalf("unknown run time remaining = %v, want 0", got)
	}
}

func TestCompleteRunTimedRaisesKeyLevel(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a", "b"})

	result, err := k.CompleteRun("run-1", runStart.Add(20*time.Minute))
	if err != nil {
		t.Fatalf("CompleteRun error = %v, want nil", err)
	}
	if !result.Timed {
		t.Fatalf("timed flag = false, want true")
	}
	if result.LevelBefore != 5 || result.LevelAfter != 6 {
		t.Fatalf("levels = %d -> %d, want 5 -> 6", result.LevelBefore, result.LevelAfter)
	}
	if got := k.KeyLevel("raiders"); got != 6 {
		t.Fatalf("key level = %d, want 6", got)
	}
	if k.Depleted("raiders") {
		t.Fatalf("depleted = true after a timed run, want false")
	}
}

func TestCompleteRunUntimedLowersKeyLevel(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 10)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	result, err := k.CompleteRun("run-1", runStart.Add(31*time.Minute))
	if err != nil {
		t.Fatalf("CompleteRun error = %v, want nil", err)
	}
	if result.Timed {
		t.Fatalf("timed flag = true, want false")
	}
	if result.LevelBefore != 10 || result.LevelAfter != 9 {
		t.Fatalf("levels = %d -> %d, want 10 -> 9", result.LevelBefore, result.LevelAfter)
	}
	if got := k.KeyLevel("raiders"); got != 9 {
		t.Fatalf("key level = %d, want 9", got)
	}
}

func TestCompleteRunAtMinimumLevelMarksDepleted(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 2)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	result, err := k.CompleteRun("run-1", runStart.Add(40*time.Minute))
	if err != nil {
		t.Fatalf("CompleteRun error = %v, want nil", err)
	}
	if result.LevelAfter != 2 {
		t.Fatalf("level after = %d, want 2", result.LevelAfter)
	}
	if !result.Depleted {
		t.Fatalf("result depleted = false, want true")
	}
	if !k.Depleted("raiders") {
		t.Fatalf("tracker depleted = false, want true")
	}
}

func TestCompleteRunIsIdempotent(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})
	week := isoWeek(runStart)

	first, err := k.CompleteRun("run-1", runStart.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("first CompleteRun error = %v, want nil", err)
	}
	second, err := k.CompleteRun("run-1", runStart.Add(25*time.Minute))
	if err != nil {
		t.Fatalf("repeat CompleteRun error = %v, want nil", err)
	}
	if !second.AlreadySettled {
		t.Fatalf("repeat result AlreadySettled = false, want true")
	}
	if second.LevelAfter != first.LevelAfter {
		t.Fatalf("repeat level after = %d, want %d", second.LevelAfter, first.LevelAfter)
	}
	if got := k.KeyLevel("raiders"); got != 6 {
		t.Fatalf("key level = %d, want 6 after repeat submission", got)
	}
	if got := k.VaultCredit("raiders", "a", week); got != 1 {
		t.Fatalf("vault credit = %d, want 1 after repeat submission", got)
	}
}

func TestAbandonRunReleasesTeamWithoutReward(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})

	if err := k.AbandonRun("run-1"); err != nil {
		t.Fatalf("AbandonRun error = %v, want nil", err)
	}
	if got := k.KeyLevel("raiders"); got != 5 {
		t.Fatalf("key level after abandon = %d, want 5", got)
	}
	if got := k.VaultCredit("raiders", "a", isoWeek(runStart)); got != 0 {
		t.Fatalf("vault credit after abandon = %d, want 0", got)
	}
	if err := k.AbandonRun("run-1"); !errors.Is(err, impl.ErrRunSettled) {
		t.Fatalf("repeat abandon error = %v, want ErrRunSettled", err)
	}
	if _, err := k.CompleteRun("run-1", runStart.Add(5*time.Minute)); !errors.Is(err, impl.ErrRunSettled) {
		t.Fatalf("complete abandoned run error = %v, want ErrRunSettled", err)
	}
	mustStartRun(t, k, "run-2", "raiders", []string{"a"})
}

func TestVaultCreditForEveryMember(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a", "b"})
	week := isoWeek(runStart)

	result, err := k.CompleteRun("run-1", runStart.Add(12*time.Minute))
	if err != nil {
		t.Fatalf("CompleteRun error = %v, want nil", err)
	}
	if result.VaultWeek != week {
		t.Fatalf("vault week = %d, want %d", result.VaultWeek, week)
	}
	if len(result.VaultCredits) != 2 {
		t.Fatalf("vault credits = %+v, want two members", result.VaultCredits)
	}
	for _, member := range []string{"a", "b"} {
		if result.VaultCredits[member] != 1 {
			t.Fatalf("result credit for %q = %d, want 1", member, result.VaultCredits[member])
		}
		if got := k.VaultCredit("raiders", member, week); got != 1 {
			t.Fatalf("vault credit for %q = %d, want 1", member, got)
		}
	}
}

func TestSnapshotRestorePreservesActiveRun(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})
	if err := k.AddAffix("run-1", "tyrannical"); err != nil {
		t.Fatalf("AddAffix error = %v, want nil", err)
	}

	data, err := k.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v, want nil", err)
	}
	restored := keystoneTracker()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v, want nil", err)
	}
	if got := restored.KeyLevel("raiders"); got != 5 {
		t.Fatalf("restored key level = %d, want 5", got)
	}
	if got := restored.TimeRemaining("run-1", runStart.Add(5*time.Minute)); got != 25*time.Minute {
		t.Fatalf("restored time remaining = %v, want 25m", got)
	}
	result, err := restored.CompleteRun("run-1", runStart.Add(9*time.Minute))
	if err != nil {
		t.Fatalf("CompleteRun after Restore error = %v, want nil", err)
	}
	if result.LevelAfter != 6 {
		t.Fatalf("restored level after = %d, want 6", result.LevelAfter)
	}
	if err := restored.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestResetWeekVoidsActiveRunsAndKeepsKey(t *testing.T) {
	k := keystoneTracker()
	mustSetKey(t, k, "raiders", 5)
	mustStartRun(t, k, "run-1", "raiders", []string{"a"})
	nextWeek := isoWeek(runStart) + 1

	if got := k.ResetWeek(nextWeek); got != 1 {
		t.Fatalf("voided runs = %d, want 1", got)
	}
	if reason := k.VoidReason("run-1"); reason == "" {
		t.Fatalf("void reason is empty, want reset reason")
	}
	if got := k.KeyLevel("raiders"); got != 5 {
		t.Fatalf("key level after reset = %d, want 5", got)
	}
	if got := k.ResetWeek(nextWeek); got != 0 {
		t.Fatalf("second reset voided = %d, want 0", got)
	}
	if _, err := k.CompleteRun("run-1", runStart.Add(20*time.Minute)); !errors.Is(err, impl.ErrRunSettled) {
		t.Fatalf("complete voided run error = %v, want ErrRunSettled", err)
	}
	mustStartRun(t, k, "run-2", "raiders", []string{"a"})
}
