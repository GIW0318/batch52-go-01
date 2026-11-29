package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev2-02"
)

var factionNow = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newLedger() *impl.FactionReputationLedger {
	l := impl.NewFactionReputationLedger(impl.LedgerConfig{
		MaxFactions:         8,
		MaxTiers:            6,
		MaxEntries:          64,
		LevelGapCap:         5,
		LevelGapStepPercent: 10,
		DayLocation:         time.UTC,
	})
	l.SetNow(factionNow)
	return l
}

func mustTiers(t *testing.T, l *impl.FactionReputationLedger, factionID string, tiers []impl.Tier) {
	t.Helper()
	if err := l.SetTier(factionID, tiers); err != nil {
		t.Fatalf("SetTier(%s) failed: %v", factionID, err)
	}
}

func mustGain(t *testing.T, l *impl.FactionReputationLedger, account, factionID string, amount int64) impl.Result {
	t.Helper()
	res, err := l.Gain(account, factionID, impl.Source{Kind: "quest", FactorBP: 10000}, amount)
	if err != nil {
		t.Fatalf("Gain(%s, %s, %d) failed: %v", account, factionID, amount, err)
	}
	return res
}

func standardTiers() []impl.Tier {
	return []impl.Tier{
		{Name: "neutral", Threshold: 0},
		{Name: "friendly", Threshold: 1000},
		{Name: "honored", Threshold: 3000},
	}
}

func TestGainAppliesSourceFactor(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())

	res, err := l.Gain("acc-1", "ember", impl.Source{Kind: "quest", FactorBP: 15000}, 1000)
	if err != nil {
		t.Fatalf("Gain failed: %v", err)
	}
	if res.Credited != 1500 || res.Dropped != 0 {
		t.Fatalf("Gain credited/dropped = %d/%d, want 1500/0", res.Credited, res.Dropped)
	}
	if res.Total != 1500 || res.Tier != "friendly" {
		t.Fatalf("Gain total/tier = %d/%s, want 1500/friendly", res.Total, res.Tier)
	}
}

func TestGainReducesForLevelGap(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetLevel("acc-1", "", 5); err != nil {
		t.Fatalf("SetLevel failed: %v", err)
	}
	if err := l.SetFactionLevel("ember", 2); err != nil {
		t.Fatalf("SetFactionLevel failed: %v", err)
	}

	res, err := l.Gain("acc-1", "ember", impl.Source{Kind: "quest", FactorBP: 10000}, 1000)
	if err != nil {
		t.Fatalf("Gain failed: %v", err)
	}
	if res.Credited != 700 {
		t.Fatalf("Gain with 3-level gap credited %d, want 700", res.Credited)
	}
}

func TestGainTruncatesAtDailyCap(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}

	first := mustGain(t, l, "acc-1", "ember", 800)
	if first.Credited != 800 || first.Capped {
		t.Fatalf("first gain = %+v, want 800 uncapped", first)
	}
	second := mustGain(t, l, "acc-1", "ember", 800)
	if second.Credited != 200 || second.Dropped != 600 {
		t.Fatalf("second gain credited/dropped = %d/%d, want 200/600", second.Credited, second.Dropped)
	}
	if !second.Capped || second.Total != 1000 {
		t.Fatalf("second gain capped/total = %v/%d, want true/1000", second.Capped, second.Total)
	}
}

func TestDailyCapDoesNotCarryOver(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}
	mustGain(t, l, "acc-1", "ember", 800)
	mustGain(t, l, "acc-1", "ember", 800)

	l.SetNow(factionNow.Add(24 * time.Hour))
	next := mustGain(t, l, "acc-1", "ember", 800)
	if next.Credited != 800 || next.Dropped != 0 {
		t.Fatalf("next-day gain credited/dropped = %d/%d, want 800/0", next.Credited, next.Dropped)
	}
}

func TestCharGainsPoolIntoAccountTotal(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())

	source := impl.Source{Kind: "event", FactorBP: 10000}
	if _, err := l.GainAs("acc-1", "char-1", "ember", source, 500); err != nil {
		t.Fatalf("GainAs(char-1) failed: %v", err)
	}
	if _, err := l.GainAs("acc-1", "char-2", "ember", source, 500); err != nil {
		t.Fatalf("GainAs(char-2) failed: %v", err)
	}

	tier, total, err := l.TierOf("acc-1", "ember")
	if err != nil {
		t.Fatalf("TierOf failed: %v", err)
	}
	if total != 1000 || tier.Name != "friendly" {
		t.Fatalf("TierOf = %s/%d, want friendly/1000", tier.Name, total)
	}
	own, err := l.CharReputation("acc-1", "char-1", "ember")
	if err != nil {
		t.Fatalf("CharReputation(char-1) failed: %v", err)
	}
	if own != 500 {
		t.Fatalf("CharReputation(char-1) = %d, want 500", own)
	}
}

func TestSetTierValidatesOrder(t *testing.T) {
	l := newLedger()
	err := l.SetTier("ember", []impl.Tier{
		{Name: "friendly", Threshold: 1000},
		{Name: "neutral", Threshold: 0},
	})
	if !errors.Is(err, impl.ErrInvalidTier) {
		t.Fatalf("SetTier out-of-order error = %v, want ErrInvalidTier", err)
	}
}

func TestTierOfReportsTierAndTotal(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	mustGain(t, l, "acc-1", "ember", 1200)

	tier, total, err := l.TierOf("acc-1", "ember")
	if err != nil {
		t.Fatalf("TierOf failed: %v", err)
	}
	if tier.Name != "friendly" || tier.Threshold != 1000 || total != 1200 {
		t.Fatalf("TierOf = %+v/%d, want friendly(1000)/1200", tier, total)
	}
}

func TestDecayResetsDailyCounters(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}
	mustGain(t, l, "acc-1", "ember", 900)
	mustGain(t, l, "acc-2", "ember", 900)

	nextDay := factionNow.Add(24 * time.Hour)
	l.SetNow(nextDay)
	reset, err := l.Decay("ember", nextDay)
	if err != nil {
		t.Fatalf("Decay failed: %v", err)
	}
	if reset != 2 {
		t.Fatalf("Decay reset %d buckets, want 2", reset)
	}
	after := mustGain(t, l, "acc-1", "ember", 900)
	if after.Credited != 900 {
		t.Fatalf("gain after Decay credited %d, want 900", after.Credited)
	}
}

func TestBuyDeductsBalanceAndKeepsTotal(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	mustGain(t, l, "acc-1", "ember", 4000)

	if err := l.Buy("acc-1", "ember", "tabard-01", 500); err != nil {
		t.Fatalf("Buy failed: %v", err)
	}
	view, err := l.Explain("acc-1", "ember")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if view.Total != 4000 || view.Balance != 3500 || view.Spent != 500 {
		t.Fatalf("after buy total/balance/spent = %d/%d/%d, want 4000/3500/500", view.Total, view.Balance, view.Spent)
	}
	tier, _, err := l.TierOf("acc-1", "ember")
	if err != nil {
		t.Fatalf("TierOf after buy failed: %v", err)
	}
	if tier.Name != "honored" {
		t.Fatalf("tier after buy = %s, want honored", tier.Name)
	}
	purchases, err := l.Purchases("acc-1", "ember")
	if err != nil {
		t.Fatalf("Purchases failed: %v", err)
	}
	if len(purchases) != 1 || purchases[0].ItemID != "tabard-01" || purchases[0].Cost != 500 {
		t.Fatalf("purchases = %+v, want one tabard-01 entry costing 500", purchases)
	}
}

func TestBuyRejectsInsufficientBalance(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	mustGain(t, l, "acc-1", "ember", 4000)

	err := l.Buy("acc-1", "ember", "mount-01", 5000)
	if !errors.Is(err, impl.ErrInsufficientBalance) {
		t.Fatalf("Buy oversized error = %v, want ErrInsufficientBalance", err)
	}
}

func TestBuyRejectsBelowTierFloor(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	mustGain(t, l, "acc-1", "ember", 4000)

	err := l.Buy("acc-1", "ember", "mount-01", 1500)
	if !errors.Is(err, impl.ErrTierFloor) {
		t.Fatalf("Buy below tier floor error = %v, want ErrTierFloor", err)
	}
}

func TestConcurrentGainKeepsCapExact(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}

	const workers = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	var credited, dropped int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := l.Gain("acc-1", "ember", impl.Source{Kind: "pvp", FactorBP: 10000}, 300)
			if err != nil {
				return
			}
			mu.Lock()
			credited += res.Credited
			dropped += res.Dropped
			mu.Unlock()
		}()
	}
	wg.Wait()

	if credited != 1000 {
		t.Fatalf("concurrent credited total = %d, want 1000", credited)
	}
	if dropped != 2000 {
		t.Fatalf("concurrent dropped total = %d, want 2000", dropped)
	}
}

func TestExplainBreaksDownStages(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}
	if err := l.SetLevel("acc-1", "", 4); err != nil {
		t.Fatalf("SetLevel failed: %v", err)
	}
	if err := l.SetFactionLevel("ember", 2); err != nil {
		t.Fatalf("SetFactionLevel failed: %v", err)
	}
	if _, err := l.Gain("acc-1", "ember", impl.Source{Kind: "raid", FactorBP: 15000}, 1000); err != nil {
		t.Fatalf("Gain failed: %v", err)
	}

	view, err := l.Explain("acc-1", "ember")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if view.Base != 1000 || view.AfterSource != 1500 || view.AfterLevel != 1200 {
		t.Fatalf("explain base/source/level = %d/%d/%d, want 1000/1500/1200", view.Base, view.AfterSource, view.AfterLevel)
	}
	if view.AfterCap != 1000 || view.Credited != 1000 || view.Dropped != 200 {
		t.Fatalf("explain cap/credited/dropped = %d/%d/%d, want 1000/1000/200", view.AfterCap, view.Credited, view.Dropped)
	}
}

func TestSnapshotRestorePreservesDailyShareAndTier(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	if err := l.SetDailyCap("ember", 1000); err != nil {
		t.Fatalf("SetDailyCap failed: %v", err)
	}
	if err := l.Share("acc-1", true); err != nil {
		t.Fatalf("Share failed: %v", err)
	}
	mustGain(t, l, "acc-1", "ember", 800)

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newLedger()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	tier, total, err := restored.TierOf("acc-1", "ember")
	if err != nil {
		t.Fatalf("TierOf after Restore failed: %v", err)
	}
	if total != 800 || tier.Name != "neutral" {
		t.Fatalf("restored tier/total = %s/%d, want neutral/800", tier.Name, total)
	}
	view, err := restored.Explain("acc-1", "ember")
	if err != nil {
		t.Fatalf("Explain after Restore failed: %v", err)
	}
	if !view.Shared {
		t.Fatal("share flag was not preserved by Restore")
	}
	res := mustGain(t, restored, "acc-1", "ember", 800)
	if res.Credited != 200 || res.Dropped != 600 {
		t.Fatalf("gain after Restore credited/dropped = %d/%d, want 200/600", res.Credited, res.Dropped)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	l := newLedger()
	mustTiers(t, l, "ember", standardTiers())
	mustGain(t, l, "acc-1", "ember", 500)

	if err := l.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	tier, total, err := l.TierOf("acc-1", "ember")
	if err != nil {
		t.Fatalf("TierOf after failed Restore: %v", err)
	}
	if total != 500 || tier.Name != "neutral" {
		t.Fatalf("live ledger after failed Restore = %s/%d, want neutral/500", tier.Name, total)
	}
}
