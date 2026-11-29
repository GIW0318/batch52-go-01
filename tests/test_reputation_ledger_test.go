package task

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-dev-02"
)

func reputationLedger(maxBuckets int) *impl.ReputationLedger {
	return impl.NewReputationLedger(impl.LedgerConfig{MaxSourceBuckets: maxBuckets})
}

func mustCap(t *testing.T, l *impl.ReputationLedger, faction string, class impl.SourceClass, limit int64) {
	t.Helper()
	if err := l.SetDailyCap(faction, class, limit); err != nil {
		t.Fatalf("SetDailyCap(%q, %q, %d) error = %v, want nil", faction, class, limit, err)
	}
}

func mustGain(t *testing.T, l *impl.ReputationLedger, player, faction string, class impl.SourceClass, amount int64, eventID string, day int) impl.GainResult {
	t.Helper()
	res, err := l.AddGain(player, faction, class, amount, eventID, day)
	if err != nil {
		t.Fatalf("AddGain(%q, %q, %q, %d, %q, %d) error = %v, want nil", player, faction, class, amount, eventID, day, err)
	}
	return res
}

func bucketTotal(views []impl.BucketView, class impl.SourceClass) (int64, bool) {
	for _, v := range views {
		if v.Class == class {
			return v.Total, true
		}
	}
	return 0, false
}

func TestSetDailyCapValidatesFactionClassAndLimit(t *testing.T) {
	l := reputationLedger(4)

	if err := l.SetDailyCap("", impl.SourceKill, 10); !errors.Is(err, impl.ErrInvalidFaction) {
		t.Fatalf("blank faction error = %v, want ErrInvalidFaction", err)
	}
	if err := l.SetDailyCap("ember", impl.SourceClass("raid"), 10); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("unknown class error = %v, want ErrInvalidSource", err)
	}
	if err := l.SetDailyCap("ember", impl.SourceKill, -1); !errors.Is(err, impl.ErrInvalidCap) {
		t.Fatalf("negative cap error = %v, want ErrInvalidCap", err)
	}
	mustCap(t, l, "ember", impl.SourceKill, 100)
}

func TestAddGainRejectsBlankPlayerFactionAndUnknownClass(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)

	if _, err := l.AddGain("", "ember", impl.SourceKill, 10, "evt-1", 1); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank player error = %v, want ErrInvalidPlayer", err)
	}
	if _, err := l.AddGain("p1", " ", impl.SourceKill, 10, "evt-1", 1); !errors.Is(err, impl.ErrInvalidFaction) {
		t.Fatalf("blank faction error = %v, want ErrInvalidFaction", err)
	}
	if _, err := l.AddGain("p1", "ember", impl.SourceClass("raid"), 10, "evt-1", 1); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("unknown class error = %v, want ErrInvalidSource", err)
	}
}

func TestAddGainRejectsNonPositiveAmount(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)

	if _, err := l.AddGain("p1", "ember", impl.SourceKill, 0, "evt-1", 1); !errors.Is(err, impl.ErrInvalidAmount) {
		t.Fatalf("zero amount error = %v, want ErrInvalidAmount", err)
	}
	if _, err := l.AddGain("p1", "ember", impl.SourceKill, -5, "evt-2", 1); !errors.Is(err, impl.ErrInvalidAmount) {
		t.Fatalf("negative amount error = %v, want ErrInvalidAmount", err)
	}
}

func TestAddGainRespectsDailyCap(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)

	first := mustGain(t, l, "p1", "ember", impl.SourceKill, 80, "evt-1", 1)
	if first.Applied != 80 || first.Converted != 0 {
		t.Fatalf("first gain = %+v, want applied 80 converted 0", first)
	}
	second := mustGain(t, l, "p1", "ember", impl.SourceKill, 50, "evt-2", 1)
	if second.Applied != 20 || second.Converted != 30 {
		t.Fatalf("second gain = %+v, want applied 20 converted 30", second)
	}
	if got := l.Balance("p1", "ember"); got != 100 {
		t.Fatalf("balance = %d, want 100", got)
	}
}

func TestAddGainConvertsOverflowToTokens(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)

	if err := l.SetConversion("ember", impl.SourceKill, 0); !errors.Is(err, impl.ErrInvalidRate) {
		t.Fatalf("zero rate error = %v, want ErrInvalidRate", err)
	}
	if err := l.SetConversion("ember", impl.SourceKill, 10); err != nil {
		t.Fatalf("SetConversion error = %v, want nil", err)
	}
	res := mustGain(t, l, "p1", "ember", impl.SourceKill, 250, "evt-1", 1)
	if res.Applied != 100 || res.Converted != 150 || res.Tokens != 15 {
		t.Fatalf("gain = %+v, want applied 100 converted 150 tokens 15", res)
	}
	if got := l.TokenBalance("p1"); got != 15 {
		t.Fatalf("token balance = %d, want 15", got)
	}
	if got := l.Balance("p1", "ember"); got != 100 {
		t.Fatalf("balance = %d, want 100", got)
	}
}

func TestAddGainDuplicateEventIsIdempotent(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 500)

	mustGain(t, l, "p1", "ember", impl.SourceKill, 40, "evt-1", 1)
	repeat := mustGain(t, l, "p1", "ember", impl.SourceKill, 40, "evt-1", 1)
	if !repeat.Duplicate {
		t.Fatalf("repeat gain = %+v, want duplicate", repeat)
	}
	if repeat.Applied != 0 {
		t.Fatalf("duplicate applied = %d, want 0", repeat.Applied)
	}
	if got := l.Balance("p1", "ember"); got != 40 {
		t.Fatalf("balance = %d, want 40", got)
	}
}

func TestBalanceAggregatesAcrossSourceClasses(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 500)
	mustCap(t, l, "ember", impl.SourceQuest, 500)

	mustGain(t, l, "p1", "ember", impl.SourceKill, 40, "evt-kill", 1)
	mustGain(t, l, "p1", "ember", impl.SourceQuest, 60, "evt-quest", 1)

	if got := l.Balance("p1", "ember"); got != 100 {
		t.Fatalf("balance = %d, want 100", got)
	}
	views := l.Buckets("p1", "ember")
	if len(views) != 2 {
		t.Fatalf("buckets = %d, want 2: %+v", len(views), views)
	}
	if total, ok := bucketTotal(views, impl.SourceKill); !ok || total != 40 {
		t.Fatalf("kill bucket = %d (ok=%v), want 40", total, ok)
	}
	if total, ok := bucketTotal(views, impl.SourceQuest); !ok || total != 60 {
		t.Fatalf("quest bucket = %d (ok=%v), want 60", total, ok)
	}
}

func TestTierOfCountsReachedThresholds(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 1000)
	if err := l.SetTiers("ember", []int64{100, 300}); err != nil {
		t.Fatalf("SetTiers error = %v, want nil", err)
	}

	mustGain(t, l, "p1", "ember", impl.SourceKill, 100, "evt-1", 1)
	if got := l.TierOf("p1", "ember"); got != 1 {
		t.Fatalf("tier after 100 = %d, want 1", got)
	}
	mustGain(t, l, "p1", "ember", impl.SourceKill, 250, "evt-2", 1)
	if got := l.TierOf("p1", "ember"); got != 2 {
		t.Fatalf("tier after 350 = %d, want 2", got)
	}
}

func TestAddGainReportsCrossedThresholds(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 10000)
	if err := l.SetTiers("ember", []int64{100, 200, 500}); err != nil {
		t.Fatalf("SetTiers error = %v, want nil", err)
	}

	first := mustGain(t, l, "p1", "ember", impl.SourceKill, 250, "evt-1", 1)
	if !reflect.DeepEqual(first.CrossedTiers, []int64{100, 200}) {
		t.Fatalf("crossed tiers = %v, want [100 200]", first.CrossedTiers)
	}
	second := mustGain(t, l, "p1", "ember", impl.SourceKill, 300, "evt-2", 1)
	if !reflect.DeepEqual(second.CrossedTiers, []int64{500}) {
		t.Fatalf("crossed tiers = %v, want [500]", second.CrossedTiers)
	}
}

func TestTierNeverDowngradesAfterDecay(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 1000)
	if err := l.SetTiers("ember", []int64{100}); err != nil {
		t.Fatalf("SetTiers error = %v, want nil", err)
	}
	if err := l.SetDecaySchedule("ember", []int64{200}); err != nil {
		t.Fatalf("SetDecaySchedule error = %v, want nil", err)
	}

	mustGain(t, l, "p1", "ember", impl.SourceKill, 150, "evt-1", 1)
	if got := l.TierOf("p1", "ember"); got != 1 {
		t.Fatalf("tier before decay = %d, want 1", got)
	}
	if got := l.ApplyDecay(2); got != 150 {
		t.Fatalf("decayed = %d, want 150", got)
	}
	if got := l.Balance("p1", "ember"); got != 0 {
		t.Fatalf("balance after decay = %d, want 0", got)
	}
	if got := l.TierOf("p1", "ember"); got != 1 {
		t.Fatalf("tier after decay = %d, want 1 (high-water)", got)
	}
	if got := l.ApplyDecay(2); got != 0 {
		t.Fatalf("second decay on same day = %d, want 0", got)
	}
}

func TestRolloverStartsNewDailyCapWindow(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)

	mustGain(t, l, "p1", "ember", impl.SourceKill, 100, "evt-1", 1)
	stale := mustGain(t, l, "p1", "ember", impl.SourceKill, 20, "evt-2", 1)
	if stale.Applied != 0 {
		t.Fatalf("gain after cap exhausted applied = %d, want 0", stale.Applied)
	}
	if err := l.Rollover(2); err != nil {
		t.Fatalf("Rollover(2) error = %v, want nil", err)
	}
	fresh := mustGain(t, l, "p1", "ember", impl.SourceKill, 100, "evt-3", 2)
	if fresh.Applied != 100 {
		t.Fatalf("gain on new day applied = %d, want 100", fresh.Applied)
	}
	if got := l.Balance("p1", "ember"); got != 200 {
		t.Fatalf("balance = %d, want 200", got)
	}
}

func TestBucketsMergeOldestIntoHistory(t *testing.T) {
	l := reputationLedger(2)
	mustCap(t, l, "ember", impl.SourceKill, 1000)
	mustCap(t, l, "ember", impl.SourceQuest, 1000)
	mustCap(t, l, "ember", impl.SourceItem, 1000)

	mustGain(t, l, "p1", "ember", impl.SourceKill, 10, "evt-1", 1)
	mustGain(t, l, "p1", "ember", impl.SourceQuest, 20, "evt-2", 2)
	mustGain(t, l, "p1", "ember", impl.SourceItem, 30, "evt-3", 3)

	views := l.Buckets("p1", "ember")
	if len(views) != 3 {
		t.Fatalf("buckets = %d, want 2 active plus 1 history: %+v", len(views), views)
	}
	if _, ok := bucketTotal(views, impl.SourceKill); ok {
		t.Fatalf("kill bucket should have been folded into history: %+v", views)
	}
	if total, ok := bucketTotal(views, impl.SourceHistory); !ok || total != 10 {
		t.Fatalf("history bucket = %d (ok=%v), want 10", total, ok)
	}
	if got := l.Balance("p1", "ember"); got != 60 {
		t.Fatalf("balance = %d, want 60", got)
	}
}

func TestConcurrentGainsKeepBalanceExact(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100000)

	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for worker := 0; worker < 2; worker++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for n := 0; n < 50; n++ {
				eventID := fmt.Sprintf("worker-%d-evt-%d", w, n)
				if _, err := l.AddGain("p1", "ember", impl.SourceKill, 1, eventID, 1); err != nil {
					errs <- err
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent AddGain error = %v", err)
	}
	if got := l.Balance("p1", "ember"); got != 100 {
		t.Fatalf("balance = %d, want 100", got)
	}
}

func TestSnapshotRestorePreservesCapsTokensAndSeenEvents(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)
	if err := l.SetConversion("ember", impl.SourceKill, 10); err != nil {
		t.Fatalf("SetConversion error = %v, want nil", err)
	}
	if err := l.SetTiers("ember", []int64{50}); err != nil {
		t.Fatalf("SetTiers error = %v, want nil", err)
	}
	mustGain(t, l, "p1", "ember", impl.SourceKill, 120, "evt-1", 1)

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v, want nil", err)
	}
	restored := reputationLedger(4)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v, want nil", err)
	}
	if got := restored.Balance("p1", "ember"); got != 100 {
		t.Fatalf("restored balance = %d, want 100", got)
	}
	if got := restored.TokenBalance("p1"); got != 2 {
		t.Fatalf("restored tokens = %d, want 2", got)
	}
	if got := restored.TierOf("p1", "ember"); got != 1 {
		t.Fatalf("restored tier = %d, want 1", got)
	}
	dup := mustGain(t, restored, "p1", "ember", impl.SourceKill, 10, "evt-1", 1)
	if !dup.Duplicate {
		t.Fatalf("seen event not carried through snapshot: %+v", dup)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestTokenBalanceAccumulatesAcrossFactions(t *testing.T) {
	l := reputationLedger(4)
	mustCap(t, l, "ember", impl.SourceKill, 100)
	mustCap(t, l, "tide", impl.SourceQuest, 50)
	if err := l.SetConversion("ember", impl.SourceKill, 10); err != nil {
		t.Fatalf("SetConversion(ember) error = %v, want nil", err)
	}
	if err := l.SetConversion("tide", impl.SourceQuest, 25); err != nil {
		t.Fatalf("SetConversion(tide) error = %v, want nil", err)
	}

	first := mustGain(t, l, "p1", "ember", impl.SourceKill, 150, "evt-1", 1)
	if first.Tokens != 5 {
		t.Fatalf("ember tokens = %d, want 5", first.Tokens)
	}
	second := mustGain(t, l, "p1", "tide", impl.SourceQuest, 100, "evt-2", 1)
	if second.Applied != 50 || second.Converted != 50 || second.Tokens != 2 {
		t.Fatalf("tide gain = %+v, want applied 50 converted 50 tokens 2", second)
	}
	if got := l.TokenBalance("p1"); got != 7 {
		t.Fatalf("token balance = %d, want 7", got)
	}
}
