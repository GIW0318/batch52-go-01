package task

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-dev-01"
)

func arbiterFixture() *impl.KillCreditArbiter {
	return impl.NewKillCreditArbiter(impl.KillConfig{
		ContributionThreshold: 5,
		MaxParticipants:       4,
		MaxEventsPerTarget:    8,
		PartyMergeWindow:      10,
		MarkWindow:            20,
	})
}

func mustRegisterTarget(t *testing.T, a *impl.KillCreditArbiter, targetID string) {
	t.Helper()
	if err := a.RegisterTarget(targetID, 100); err != nil {
		t.Fatalf("RegisterTarget(%q) error = %v, want nil", targetID, err)
	}
}

func mustMarkFirst(t *testing.T, a *impl.KillCreditArbiter, targetID, playerID, partyID string, tick int64) {
	t.Helper()
	if err := a.MarkFirst(targetID, playerID, partyID, tick); err != nil {
		t.Fatalf("MarkFirst(%q, %q, %q) error = %v, want nil", targetID, playerID, partyID, err)
	}
}

func mustRecordDamage(t *testing.T, a *impl.KillCreditArbiter, targetID, playerID, partyID string, amount, tick int64) {
	t.Helper()
	ev := impl.DamageEvent{TargetID: targetID, SourceID: playerID, PartyID: partyID, Amount: amount, Tick: tick}
	if err := a.RecordDamage(ev); err != nil {
		t.Fatalf("RecordDamage(%q, %q, %d) error = %v, want nil", targetID, playerID, amount, err)
	}
}

func TestRegisterTargetRejectsBlankAndDuplicate(t *testing.T) {
	a := arbiterFixture()

	if err := a.RegisterTarget("  ", 100); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("RegisterTarget(blank) error = %v, want ErrInvalidTarget", err)
	}
	if err := a.RegisterTarget("boss", 100); err != nil {
		t.Fatalf("RegisterTarget(boss) error = %v, want nil", err)
	}
	if err := a.RegisterTarget("boss", 101); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("RegisterTarget(duplicate) error = %v, want ErrTargetExists", err)
	}
}

func TestMarkFirstOnlyFirstMarkerWins(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "tank-1", "party-a", 105)

	err := a.MarkFirst("boss", "mage-9", "party-b", 106)
	if !errors.Is(err, impl.ErrAlreadyMarked) {
		t.Fatalf("second MarkFirst error = %v, want ErrAlreadyMarked", err)
	}
}

func TestMarkFirstWindowClosesAfterMarkWindow(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")

	if err := a.MarkFirst("boss", "tank-1", "party-a", 121); !errors.Is(err, impl.ErrMarkWindowClosed) {
		t.Fatalf("late MarkFirst error = %v, want ErrMarkWindowClosed", err)
	}
	mustMarkFirst(t, a, "boss", "tank-1", "party-a", 120)
}

func TestRecordDamageValidatesAmountAndTarget(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")

	zero := impl.DamageEvent{TargetID: "boss", SourceID: "p1", PartyID: "party-a", Amount: 0, Tick: 101}
	if err := a.RecordDamage(zero); !errors.Is(err, impl.ErrInvalidAmount) {
		t.Fatalf("zero damage error = %v, want ErrInvalidAmount", err)
	}
	negative := impl.DamageEvent{TargetID: "boss", SourceID: "p1", PartyID: "party-a", Amount: -3, Tick: 101}
	if err := a.RecordDamage(negative); !errors.Is(err, impl.ErrInvalidAmount) {
		t.Fatalf("negative damage error = %v, want ErrInvalidAmount", err)
	}
	unknown := impl.DamageEvent{TargetID: "ghost", SourceID: "p1", PartyID: "party-a", Amount: 10, Tick: 101}
	if err := a.RecordDamage(unknown); !errors.Is(err, impl.ErrUnknownTarget) {
		t.Fatalf("unknown target error = %v, want ErrUnknownTarget", err)
	}
}

func TestRecordDamageAccumulatesPerPlayer(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 6, 102)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 4, 103)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 30, 104)

	entry, ok := a.CreditOf("boss", "p1")
	if !ok {
		t.Fatalf("CreditOf(boss, p1) not found")
	}
	if entry.Damage != 10 {
		t.Fatalf("p1 damage = %d, want 10", entry.Damage)
	}
	if entry.PartyID != "party-a" {
		t.Fatalf("p1 party = %q, want party-a", entry.PartyID)
	}
	if math.Abs(entry.Share-0.25) > 1e-9 {
		t.Fatalf("p1 share = %v, want 0.25", entry.Share)
	}
	other, ok := a.CreditOf("boss", "p2")
	if !ok {
		t.Fatalf("CreditOf(boss, p2) not found")
	}
	if other.Damage != 30 {
		t.Fatalf("p2 damage = %d, want 30", other.Damage)
	}
}

func TestContributionThresholdFiltersLowDamage(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 4, 101)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 12, 102)

	credit, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if len(credit.Members) != 1 {
		t.Fatalf("members = %d, want 1", len(credit.Members))
	}
	if credit.Members[0].PlayerID != "p2" {
		t.Fatalf("credited player = %q, want p2", credit.Members[0].PlayerID)
	}
	if credit.TotalDamage != 12 {
		t.Fatalf("total damage = %d, want 12", credit.TotalDamage)
	}
}

func TestResolveKillWithoutQualifiedCreditFails(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 2, 101)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 3, 102)

	if _, err := a.ResolveKill("boss", 200); !errors.Is(err, impl.ErrNoCredit) {
		t.Fatalf("ResolveKill below threshold error = %v, want ErrNoCredit", err)
	}
}

func TestResolveKillFreezesAndIsIdempotent(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 20, 101)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 30, 103)

	first, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("first ResolveKill error = %v, want nil", err)
	}
	if first.TotalDamage != 50 {
		t.Fatalf("total damage = %d, want 50", first.TotalDamage)
	}
	if first.ResolvedAt != 200 {
		t.Fatalf("resolved at = %d, want 200", first.ResolvedAt)
	}
	if len(first.Members) != 2 || first.Members[0].PlayerID != "p2" {
		t.Fatalf("members not ordered by damage: %+v", first.Members)
	}
	second, err := a.ResolveKill("boss", 900)
	if err != nil {
		t.Fatalf("second ResolveKill error = %v, want nil", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeat ResolveKill changed credit:\nfirst=%+v\nsecond=%+v", first, second)
	}
}

func TestTeamMergeWindowSplitsSeparateEngagements(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 10, 100)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 20, 108)
	mustRecordDamage(t, a, "boss", "p3", "party-c", 30, 130)

	credit, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if len(credit.Teams) != 2 {
		t.Fatalf("teams = %d, want 2: %+v", len(credit.Teams), credit.Teams)
	}
	if !reflect.DeepEqual(credit.Teams[0].Parties, []string{"party-a", "party-b"}) {
		t.Fatalf("first team parties = %v, want [party-a party-b]", credit.Teams[0].Parties)
	}
	if credit.Teams[0].Damage != 30 {
		t.Fatalf("first team damage = %d, want 30", credit.Teams[0].Damage)
	}
	if !reflect.DeepEqual(credit.Teams[1].Parties, []string{"party-c"}) {
		t.Fatalf("second team parties = %v, want [party-c]", credit.Teams[1].Parties)
	}
}

func TestTeamAggregationKeepsIndividualShares(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 30, 100)
	mustRecordDamage(t, a, "boss", "p2", "party-a", 10, 102)
	mustRecordDamage(t, a, "boss", "p3", "party-b", 60, 104)

	credit, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if len(credit.Teams) != 1 {
		t.Fatalf("teams = %d, want 1: %+v", len(credit.Teams), credit.Teams)
	}
	if credit.Teams[0].Damage != 100 {
		t.Fatalf("team damage = %d, want 100", credit.Teams[0].Damage)
	}
	if len(credit.Members) != 3 {
		t.Fatalf("members = %d, want 3", len(credit.Members))
	}
	wantShares := map[string]float64{"p3": 0.6, "p1": 0.3, "p2": 0.1}
	markerFound := false
	for _, m := range credit.Members {
		want, ok := wantShares[m.PlayerID]
		if !ok {
			t.Fatalf("unexpected member %q", m.PlayerID)
		}
		if math.Abs(m.Share-want) > 1e-9 {
			t.Fatalf("%s share = %v, want %v", m.PlayerID, m.Share, want)
		}
		if m.PlayerID == "p1" {
			markerFound = true
			if !m.FirstMark {
				t.Fatalf("first marker flag missing on p1 entry: %+v", m)
			}
		} else if m.FirstMark {
			t.Fatalf("non marker %q carried the first marker flag", m.PlayerID)
		}
	}
	if !markerFound {
		t.Fatalf("p1 missing from credited members: %+v", credit.Members)
	}
}

func TestParticipantCapDropsLowestContributor(t *testing.T) {
	a := impl.NewKillCreditArbiter(impl.KillConfig{
		ContributionThreshold: 1,
		MaxParticipants:       3,
		MaxEventsPerTarget:    32,
		PartyMergeWindow:      1000,
		MarkWindow:            1000,
	})
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 40, 100)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 30, 101)
	mustRecordDamage(t, a, "boss", "p3", "party-c", 10, 102)
	mustRecordDamage(t, a, "boss", "p4", "party-d", 2, 103)

	if _, ok := a.CreditOf("boss", "p4"); ok {
		t.Fatalf("p4 should have been evicted by the participant cap")
	}
	credit, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if len(credit.Members) != 3 {
		t.Fatalf("members = %d, want 3", len(credit.Members))
	}
	if credit.TotalDamage != 80 {
		t.Fatalf("total damage = %d, want 80", credit.TotalDamage)
	}
}

func TestEventCapDropsLowestContributorEvent(t *testing.T) {
	a := impl.NewKillCreditArbiter(impl.KillConfig{
		ContributionThreshold: 1,
		MaxParticipants:       8,
		MaxEventsPerTarget:    3,
		PartyMergeWindow:      1000,
		MarkWindow:            1000,
	})
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 1, 101)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 10, 102)
	mustRecordDamage(t, a, "boss", "p3", "party-c", 5, 103)
	mustRecordDamage(t, a, "boss", "p4", "party-d", 2, 104)

	if _, ok := a.CreditOf("boss", "p4"); ok {
		t.Fatalf("p4 event should have been dropped by the event cap")
	}
	credit, err := a.ResolveKill("boss", 200)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if credit.TotalDamage != 16 {
		t.Fatalf("total damage = %d, want 16", credit.TotalDamage)
	}
}

func TestExpireEncounterDropsOnlyUnresolvedTargets(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustRegisterTarget(t, a, "add")

	if !a.ExpireEncounter("boss") {
		t.Fatalf("ExpireEncounter(boss) = false, want true")
	}
	if a.ExpireEncounter("boss") {
		t.Fatalf("second ExpireEncounter(boss) = true, want false")
	}
	if a.ExpireEncounter("ghost") {
		t.Fatalf("ExpireEncounter(ghost) = true, want false")
	}
	mustMarkFirst(t, a, "add", "p1", "party-a", 100)
	mustRecordDamage(t, a, "add", "p1", "party-a", 10, 101)
	if _, err := a.ResolveKill("add", 200); err != nil {
		t.Fatalf("ResolveKill(add) error = %v, want nil", err)
	}
	if a.ExpireEncounter("add") {
		t.Fatalf("resolved target should be kept for idempotent resolution")
	}
}

func TestSnapshotRestorePreservesPendingLedger(t *testing.T) {
	a := arbiterFixture()
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p1", "party-a", 100)
	mustRecordDamage(t, a, "boss", "p1", "party-a", 20, 101)
	mustRecordDamage(t, a, "boss", "p2", "party-b", 30, 102)

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v, want nil", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}
	restored := arbiterFixture()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v, want nil", err)
	}
	entry, ok := restored.CreditOf("boss", "p2")
	if !ok || entry.Damage != 30 {
		t.Fatalf("restored p2 entry = %+v, ok=%v, want damage 30", entry, ok)
	}
	credit, err := restored.ResolveKill("boss", 300)
	if err != nil {
		t.Fatalf("ResolveKill after Restore error = %v, want nil", err)
	}
	if credit.TotalDamage != 50 {
		t.Fatalf("restored total damage = %d, want 50", credit.TotalDamage)
	}
	if err := restored.Restore([]byte("{\"targets\":oops}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentRecordDamageTotalsExactly(t *testing.T) {
	a := impl.NewKillCreditArbiter(impl.KillConfig{
		ContributionThreshold: 1,
		MaxParticipants:       4,
		MaxEventsPerTarget:    128,
		PartyMergeWindow:      1000,
		MarkWindow:            1000,
	})
	mustRegisterTarget(t, a, "boss")
	mustMarkFirst(t, a, "boss", "p0", "party-p0", 100)

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			player := fmt.Sprintf("p%d", n%4)
			ev := impl.DamageEvent{
				TargetID: "boss",
				SourceID: player,
				PartyID:  "party-" + player,
				Amount:   2,
				Tick:     100 + int64(n),
			}
			if err := a.RecordDamage(ev); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RecordDamage error = %v", err)
	}

	credit, err := a.ResolveKill("boss", 500)
	if err != nil {
		t.Fatalf("ResolveKill error = %v, want nil", err)
	}
	if credit.TotalDamage != 80 {
		t.Fatalf("total damage = %d, want 80", credit.TotalDamage)
	}
	if len(credit.Members) != 4 {
		t.Fatalf("members = %d, want 4", len(credit.Members))
	}
}
