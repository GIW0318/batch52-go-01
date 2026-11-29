package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-game-other-03"
)

var commT0 = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func newLedger() *impl.CommendationLedger {
	return impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2, 4, 6},
		BlockDeductPercent: 50,
	})
}

func TestOpenMatchRejectsDuplicateAndBadPlayers(t *testing.T) {
	l := newLedger()

	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch(m1) error = %v", err)
	}
	if err := l.OpenMatch("m1", []string{"a", "b"}); !errors.Is(err, impl.ErrMatchExists) {
		t.Fatalf("second OpenMatch(m1) error = %v, want ErrMatchExists", err)
	}
	if err := l.OpenMatch("m2", []string{"a", "a"}); !errors.Is(err, impl.ErrInvalidPlayers) {
		t.Fatalf("OpenMatch with duplicate players error = %v, want ErrInvalidPlayers", err)
	}
}

func TestCommendRejectsSelfCommendation(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}

	if _, err := l.Commend("m1", "a", "a", commT0); !errors.Is(err, impl.ErrSelfCommend) {
		t.Fatalf("Commend(a, a) error = %v, want ErrSelfCommend", err)
	}
}

func TestCommendRejectsUnknownMatch(t *testing.T) {
	l := newLedger()

	if _, err := l.Commend("ghost", "a", "b", commT0); !errors.Is(err, impl.ErrMatchNotFound) {
		t.Fatalf("Commend on unknown match error = %v, want ErrMatchNotFound", err)
	}
}

func TestCommendRejectsNonParticipant(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}

	if _, err := l.Commend("m1", "a", "c", commT0); !errors.Is(err, impl.ErrNotParticipant) {
		t.Fatalf("Commend to non participant error = %v, want ErrNotParticipant", err)
	}
}

func TestCommendEnforcesPerMatchGivenLimit(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 2,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2, 4, 6},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c", "d"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "c", commT0); err != nil {
		t.Fatalf("second Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "d", commT0); !errors.Is(err, impl.ErrCommendLimit) {
		t.Fatalf("third Commend error = %v, want ErrCommendLimit", err)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) = %d, want 1", got)
	}
}

func TestCommendCountsRepeatedPairOncePerCooldown(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}

	first, err := l.Commend("m1", "a", "b", commT0)
	if err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if !first.Counted || first.Duplicate {
		t.Fatalf("first Commend result = %+v, want counted non duplicate", first)
	}
	second, err := l.Commend("m1", "a", "b", commT0.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("duplicate Commend error = %v", err)
	}
	if second.Counted || !second.Duplicate {
		t.Fatalf("duplicate Commend result = %+v, want not counted duplicate", second)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) after duplicate = %d, want 1", got)
	}
	third, err := l.Commend("m1", "a", "b", commT0.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Commend after cooldown error = %v", err)
	}
	if !third.Counted || third.Duplicate {
		t.Fatalf("Commend after cooldown result = %+v, want counted", third)
	}
	if got := l.Score("b"); got != 2 {
		t.Fatalf("Score(b) after cooldown = %d, want 2", got)
	}
}

func TestCommendRejectsMutualOnlyWithinSameMatch(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch(m1) error = %v", err)
	}
	if err := l.OpenMatch("m2", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch(m2) error = %v", err)
	}

	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("Commend(a -> b) error = %v", err)
	}
	if _, err := l.Commend("m1", "b", "a", commT0); !errors.Is(err, impl.ErrMutualCommend) {
		t.Fatalf("reverse Commend in same match error = %v, want ErrMutualCommend", err)
	}
	if _, err := l.Commend("m2", "b", "a", commT0); err != nil {
		t.Fatalf("reverse Commend in another match error = %v", err)
	}
	if got := l.Score("a"); got != 1 {
		t.Fatalf("Score(a) = %d, want 1 from the second match", got)
	}
}

func TestRevokeRollsBackScoreBeforeSeal(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("Commend error = %v", err)
	}

	res, err := l.Revoke("m1", "a", "b")
	if err != nil {
		t.Fatalf("Revoke error = %v", err)
	}
	if !res.Revoked {
		t.Fatalf("RevokeResult = %+v, want revoked", res)
	}
	if got := l.Score("b"); got != 0 {
		t.Fatalf("Score(b) after revoke = %d, want 0", got)
	}
}

func TestRevokeRejectedAfterSeal(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("Commend error = %v", err)
	}
	if err := l.CloseMatch("m1"); err != nil {
		t.Fatalf("CloseMatch error = %v", err)
	}

	if _, err := l.Revoke("m1", "a", "b"); !errors.Is(err, impl.ErrMatchSealed) {
		t.Fatalf("Revoke after seal error = %v, want ErrMatchSealed", err)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) after rejected revoke = %d, want 1", got)
	}
}

func TestRevokeUnknownRecordIsRejected(t *testing.T) {
	l := newLedger()
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}

	if _, err := l.Revoke("m1", "a", "b"); !errors.Is(err, impl.ErrCommendNotFound) {
		t.Fatalf("Revoke of missing record error = %v, want ErrCommendNotFound", err)
	}
}

func TestDailyReceivedLimitConvertsToThankValue(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 1,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2, 4, 6},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}

	first, err := l.Commend("m1", "a", "b", commT0)
	if err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if !first.Counted {
		t.Fatalf("first Commend result = %+v, want counted", first)
	}
	second, err := l.Commend("m1", "c", "b", commT0)
	if err != nil {
		t.Fatalf("second Commend error = %v", err)
	}
	if second.Counted {
		t.Fatalf("second Commend result = %+v, want not counted after daily limit", second)
	}
	if second.ThankValue != 1 {
		t.Fatalf("second Commend ThankValue = %d, want 1", second.ThankValue)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) = %d, want 1", got)
	}
	if got := l.Stats("b").ThankValue; got != 1 {
		t.Fatalf("Stats(b).ThankValue = %d, want 1", got)
	}
}

func TestBlockDeductsScoreWithoutRollingBackLevel(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "c", "b", commT0); err != nil {
		t.Fatalf("second Commend error = %v", err)
	}
	if got := l.Level("b"); got != 1 {
		t.Fatalf("Level(b) = %d, want 1 before block", got)
	}

	deducted := l.Block("b", commT0)
	if deducted != 1 {
		t.Fatalf("Block(b) deducted = %d, want 1 from score 2 at 50 percent", deducted)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) after block = %d, want 1", got)
	}
	if got := l.Level("b"); got != 1 {
		t.Fatalf("Level(b) after block = %d, want the level kept", got)
	}
}

func TestTickDecaysScoreButKeepsLevel(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "c", "b", commT0); err != nil {
		t.Fatalf("second Commend error = %v", err)
	}

	if n := l.Tick(commT0); n != 0 {
		t.Fatalf("first Tick decayed %d players, want 0 while establishing the cursor", n)
	}
	if n := l.Tick(commT0.Add(7*24*time.Hour + time.Second)); n != 1 {
		t.Fatalf("Tick after one period decayed %d players, want 1", n)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) after decay = %d, want 1", got)
	}
	if got := l.Level("b"); got != 1 {
		t.Fatalf("Level(b) after decay = %d, want the level kept", got)
	}
}

func TestTickDoesNotDecayTwiceInOnePeriod(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "c", "b", commT0); err != nil {
		t.Fatalf("second Commend error = %v", err)
	}

	if n := l.Tick(commT0); n != 0 {
		t.Fatalf("first Tick = %d, want 0", n)
	}
	if n := l.Tick(commT0); n != 0 {
		t.Fatalf("repeated Tick at the same instant = %d, want 0", n)
	}
	if n := l.Tick(commT0.Add(3 * 24 * time.Hour)); n != 0 {
		t.Fatalf("Tick inside the period = %d, want 0", n)
	}
	if n := l.Tick(commT0.Add(7 * 24 * time.Hour)); n != 1 {
		t.Fatalf("Tick at the period boundary = %d, want 1", n)
	}
	if n := l.Tick(commT0.Add(7 * 24 * time.Hour)); n != 0 {
		t.Fatalf("Tick repeated after decay = %d, want 0", n)
	}
	if got := l.Score("b"); got != 1 {
		t.Fatalf("Score(b) = %d, want 1 after a single decay", got)
	}
}

func TestSnapshotRestoreKeepsSealAndDecayCursor(t *testing.T) {
	l := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2},
		BlockDeductPercent: 50,
	})
	if err := l.OpenMatch("m1", []string{"a", "b", "c"}); err != nil {
		t.Fatalf("OpenMatch error = %v", err)
	}
	if _, err := l.Commend("m1", "a", "b", commT0); err != nil {
		t.Fatalf("first Commend error = %v", err)
	}
	if _, err := l.Commend("m1", "c", "b", commT0); err != nil {
		t.Fatalf("second Commend error = %v", err)
	}
	if err := l.CloseMatch("m1"); err != nil {
		t.Fatalf("CloseMatch error = %v", err)
	}
	if n := l.Tick(commT0); n != 0 {
		t.Fatalf("first Tick = %d, want 0", n)
	}
	if n := l.Tick(commT0.Add(7 * 24 * time.Hour)); n != 1 {
		t.Fatalf("decay Tick = %d, want 1", n)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v", err)
	}

	restored := impl.NewCommendationLedger(impl.LedgerConfig{
		PerMatchGivenLimit: 3,
		DailyReceivedLimit: 10,
		CooldownWindow:     time.Hour,
		DecayPeriod:        7 * 24 * time.Hour,
		DecayNumerator:     1,
		DecayDenominator:   2,
		LevelThresholds:    []int{2},
		BlockDeductPercent: 50,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if n := restored.Tick(commT0.Add(7 * 24 * time.Hour)); n != 0 {
		t.Fatalf("Tick right after Restore = %d, want 0 without a second decay", n)
	}
	if _, err := restored.Revoke("m1", "a", "b"); !errors.Is(err, impl.ErrMatchSealed) {
		t.Fatalf("Revoke after Restore error = %v, want ErrMatchSealed", err)
	}
	if got := restored.Score("b"); got != 1 {
		t.Fatalf("Score(b) after Restore = %d, want 1", got)
	}
}
