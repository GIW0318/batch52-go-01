package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-dev2-03"
)

func newAggregator() *impl.CombatMetricAggregator {
	return impl.NewCombatMetricAggregator(impl.AggregatorConfig{
		MaxMembers:  8,
		MaxEvents:   64,
		MaxSegments: 8,
	})
}

func beginFight(t *testing.T, a *impl.CombatMetricAggregator, encounterID string, members ...impl.Member) {
	t.Helper()
	if err := a.Begin(encounterID, members); err != nil {
		t.Fatalf("Begin(%s) failed: %v", encounterID, err)
	}
}

func standardMembers() []impl.Member {
	return []impl.Member{
		{ID: "p1", Name: "Tank"},
		{ID: "p2", Name: "Healer"},
	}
}

func TestBeginEnforcesMemberLimit(t *testing.T) {
	a := impl.NewCombatMetricAggregator(impl.AggregatorConfig{MaxMembers: 2, MaxEvents: 16, MaxSegments: 4})
	err := a.Begin("enc-1", []impl.Member{
		{ID: "p1"}, {ID: "p2"}, {ID: "p3"},
	})
	if !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Begin over member limit error = %v, want ErrMemberLimit", err)
	}
}

func TestHitCreditsEffectiveDamageAndOverkill(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)

	err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 1000, Overkill: 200})
	if err != nil {
		t.Fatalf("Hit failed: %v", err)
	}
	dealer, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if dealer.Damage != 800 || dealer.Overkill != 200 || dealer.Hits != 1 {
		t.Fatalf("dealer metric = %+v, want damage 800 overkill 200 hits 1", dealer)
	}
	victim, err := a.Total("p2")
	if err != nil {
		t.Fatalf("Total(p2) failed: %v", err)
	}
	if victim.DamageTaken != 800 {
		t.Fatalf("victim damage taken = %d, want 800", victim.DamageTaken)
	}
}

func TestHealClampsOverheal(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)

	if err := a.Heal(impl.HealEvent{Seq: 1, SourceID: "p2", TargetID: "p1", Amount: 500, Overheal: 100}); err != nil {
		t.Fatalf("Heal failed: %v", err)
	}
	healer, err := a.Total("p2")
	if err != nil {
		t.Fatalf("Total(p2) failed: %v", err)
	}
	if healer.Healing != 400 || healer.Overheal != 100 || healer.Heals != 1 {
		t.Fatalf("healer metric = %+v, want healing 400 overheal 100 heals 1", healer)
	}
	target, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if target.HealingReceived != 400 {
		t.Fatalf("healing received = %d, want 400", target.HealingReceived)
	}
}

func TestAbsorbCreditsSeparateField(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)

	if err := a.Absorb(impl.AbsorbEvent{Seq: 1, ShieldID: "shield-1", SourceID: "p1", TargetID: "p2", Amount: 400}); err != nil {
		t.Fatalf("Absorb failed: %v", err)
	}
	target, err := a.Total("p2")
	if err != nil {
		t.Fatalf("Total(p2) failed: %v", err)
	}
	if target.Absorbed != 400 || target.Absorbs != 1 {
		t.Fatalf("absorb metric = %+v, want absorbed 400 absorbs 1", target)
	}
}

func TestDuplicateSeqCountedOnce(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	ev := impl.HitEvent{Seq: 7, SourceID: "p1", TargetID: "p2", Amount: 300}

	if err := a.Hit(ev); err != nil {
		t.Fatalf("first Hit failed: %v", err)
	}
	if err := a.Hit(ev); err != nil {
		t.Fatalf("duplicate Hit must be idempotent, got error: %v", err)
	}
	dealer, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if dealer.Damage != 300 || dealer.Hits != 1 {
		t.Fatalf("metric after duplicate = %+v, want damage 300 hits 1", dealer)
	}
}

func TestConcurrentDuplicateSeqCountedOnce(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	ev := impl.HitEvent{Seq: 9, SourceID: "p1", TargetID: "p2", Amount: 500}

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = a.Hit(ev)
		}()
	}
	wg.Wait()

	dealer, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if dealer.Damage != 500 || dealer.Hits != 1 {
		t.Fatalf("concurrent metric = %+v, want damage 500 hits 1", dealer)
	}
}

func TestPetDamageCreditedToOwner(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", impl.Member{ID: "p1", Name: "Hunter"}, impl.Member{ID: "pet-1", Name: "Wolf", Pet: true})
	if err := a.Attribute("pet-1", "p1"); err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "pet-1", TargetID: "p1", Amount: 250}); err != nil {
		t.Fatalf("pet Hit failed: %v", err)
	}
	owner, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if owner.Damage != 250 {
		t.Fatalf("owner damage = %d, want 250 credited from the pet", owner.Damage)
	}
}

func TestPetHitWithoutOwnerRejected(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", impl.Member{ID: "p1"}, impl.Member{ID: "pet-1", Pet: true})

	err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "pet-1", TargetID: "p1", Amount: 100})
	if !errors.Is(err, impl.ErrUnknownOwner) {
		t.Fatalf("unattributed pet hit error = %v, want ErrUnknownOwner", err)
	}
}

func TestSegmentSplitsReports(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 100}); err != nil {
		t.Fatalf("first Hit failed: %v", err)
	}

	closed, err := a.Segment("phase-2")
	if err != nil {
		t.Fatalf("Segment failed: %v", err)
	}
	if closed.Name != "opening" || closed.Total.Damage != 100 {
		t.Fatalf("closed segment = %s/%d, want opening/100", closed.Name, closed.Total.Damage)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 200}); err != nil {
		t.Fatalf("second Hit failed: %v", err)
	}

	report, err := a.Finish()
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if len(report.Segments) != 2 {
		t.Fatalf("segment count = %d, want 2", len(report.Segments))
	}
	if report.Segments[0].Total.Damage != 100 || report.Segments[1].Total.Damage != 200 {
		t.Fatalf("segment damages = %d/%d, want 100/200", report.Segments[0].Total.Damage, report.Segments[1].Total.Damage)
	}
	if report.Players["p1"].Damage != 300 {
		t.Fatalf("player total damage = %d, want 300", report.Players["p1"].Damage)
	}
}

func TestDotTickStaysInStartingSegment(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 100, DotID: "dot-1"}); err != nil {
		t.Fatalf("dot Hit failed: %v", err)
	}
	if _, err := a.Segment("phase-2"); err != nil {
		t.Fatalf("Segment failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 50, DotID: "dot-1"}); err != nil {
		t.Fatalf("dot tick failed: %v", err)
	}

	report, err := a.Finish()
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if len(report.Segments) != 2 {
		t.Fatalf("segment count = %d, want 2", len(report.Segments))
	}
	if report.Segments[0].Total.Damage != 150 {
		t.Fatalf("opening segment damage = %d, want 150 including the later dot tick", report.Segments[0].Total.Damage)
	}
	if report.Segments[1].Total.Damage != 0 {
		t.Fatalf("phase-2 damage = %d, want 0", report.Segments[1].Total.Damage)
	}
}

func TestMergeDeduplicatesEvents(t *testing.T) {
	a := newAggregator()
	b := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	beginFight(t, b, "enc-1", standardMembers()...)

	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 100}); err != nil {
		t.Fatalf("a.Hit(1) failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 200}); err != nil {
		t.Fatalf("a.Hit(2) failed: %v", err)
	}
	if err := b.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 200}); err != nil {
		t.Fatalf("b.Hit(2) failed: %v", err)
	}
	if err := b.Hit(impl.HitEvent{Seq: 3, SourceID: "p1", TargetID: "p2", Amount: 300}); err != nil {
		t.Fatalf("b.Hit(3) failed: %v", err)
	}
	if err := a.Merge(b); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}

	dealer, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if dealer.Damage != 600 || dealer.Hits != 3 {
		t.Fatalf("merged metric = %+v, want damage 600 hits 3", dealer)
	}
}

func TestFinishedEncounterRejectsLateEvents(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	report, err := a.Finish()
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if !report.Finished || report.EncounterID != "enc-1" {
		t.Fatalf("report = %+v, want finished enc-1", report)
	}
	err = a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 10})
	if !errors.Is(err, impl.ErrEncounterClosed) {
		t.Fatalf("Hit after Finish error = %v, want ErrEncounterClosed", err)
	}
}

func TestEventLimitEnforced(t *testing.T) {
	a := impl.NewCombatMetricAggregator(impl.AggregatorConfig{MaxMembers: 4, MaxEvents: 2, MaxSegments: 2})
	beginFight(t, a, "enc-1", standardMembers()...)
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 10}); err != nil {
		t.Fatalf("first Hit failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 10}); err != nil {
		t.Fatalf("second Hit failed: %v", err)
	}
	err := a.Hit(impl.HitEvent{Seq: 3, SourceID: "p1", TargetID: "p2", Amount: 10})
	if !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("third Hit error = %v, want ErrEventLimit", err)
	}
}

func TestSnapshotRestorePreservesDedupeAndAttribution(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", impl.Member{ID: "p1"}, impl.Member{ID: "pet-1", Pet: true})
	if err := a.Attribute("pet-1", "p1"); err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	if _, err := a.Segment("phase-1"); err != nil {
		t.Fatalf("Segment failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p1", Amount: 100}); err != nil {
		t.Fatalf("plain Hit failed: %v", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "pet-1", TargetID: "p1", Amount: 50}); err != nil {
		t.Fatalf("pet Hit failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newAggregator()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if err := restored.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p1", Amount: 100}); err != nil {
		t.Fatalf("replayed Hit must be idempotent: %v", err)
	}
	if err := restored.Hit(impl.HitEvent{Seq: 3, SourceID: "pet-1", TargetID: "p1", Amount: 70}); err != nil {
		t.Fatalf("pet Hit after Restore failed: %v", err)
	}
	report, err := restored.Finish()
	if err != nil {
		t.Fatalf("Finish after Restore failed: %v", err)
	}
	if got := report.Players["p1"].Damage; got != 220 {
		t.Fatalf("damage after Restore = %d, want 220", got)
	}
	if owner := report.Pets["pet-1"]; owner != "p1" {
		t.Fatalf("restored pet owner = %q, want p1", owner)
	}
	if len(report.Segments) != 2 || report.Segments[1].Name != "phase-1" {
		t.Fatalf("restored segments = %+v, want opening plus the open phase-1 segment", report.Segments)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	a := newAggregator()
	beginFight(t, a, "enc-1", standardMembers()...)
	if err := a.Hit(impl.HitEvent{Seq: 1, SourceID: "p1", TargetID: "p2", Amount: 100}); err != nil {
		t.Fatalf("Hit failed: %v", err)
	}

	if err := a.Restore([]byte("broken-encounter")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Hit(impl.HitEvent{Seq: 2, SourceID: "p1", TargetID: "p2", Amount: 50}); err != nil {
		t.Fatalf("Hit after failed Restore: %v", err)
	}
	dealer, err := a.Total("p1")
	if err != nil {
		t.Fatalf("Total(p1) failed: %v", err)
	}
	if dealer.Damage != 150 || dealer.Hits != 2 {
		t.Fatalf("metric after failed Restore = %+v, want damage 150 hits 2", dealer)
	}
}
