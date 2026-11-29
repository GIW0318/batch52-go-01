package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev-05"
)

var voteNow = time.Date(2026, 11, 7, 20, 0, 0, 0, time.UTC)

func councilFixture(maxBids int) *impl.LootCouncilVote {
	return impl.NewLootCouncilVote(impl.CouncilConfig{
		LeaderID:       "leader",
		MaxBidsPerItem: maxBids,
		AwardTTL:       10 * time.Minute,
	})
}

func mustAttend(t *testing.T, v *impl.LootCouncilVote, memberID string, weight int) {
	t.Helper()
	if err := v.SetAttendance(memberID, weight); err != nil {
		t.Fatalf("SetAttendance(%q, %d) error = %v, want nil", memberID, weight, err)
	}
}

func mustOpenItem(t *testing.T, v *impl.LootCouncilVote, itemID string, at time.Time) {
	t.Helper()
	if _, err := v.OpenItem(itemID, "leader", at); err != nil {
		t.Fatalf("OpenItem(%q) error = %v, want nil", itemID, err)
	}
}

func mustBid(t *testing.T, v *impl.LootCouncilVote, itemID, memberID string, amount int, at time.Time) {
	t.Helper()
	if _, err := v.Bid(itemID, memberID, amount, "upgrade", at); err != nil {
		t.Fatalf("Bid(%q, %q, %d) error = %v, want nil", itemID, memberID, amount, err)
	}
}

func mustCloseItem(t *testing.T, v *impl.LootCouncilVote, itemID string, at time.Time) impl.Award {
	t.Helper()
	award, err := v.CloseItem(itemID, at)
	if err != nil {
		t.Fatalf("CloseItem(%q) error = %v, want nil", itemID, err)
	}
	return award
}

func TestOpenItemRequiresLeaderAndItemID(t *testing.T) {
	v := councilFixture(8)

	if _, err := v.OpenItem("item-1", "member-a", voteNow); !errors.Is(err, impl.ErrNotLeader) {
		t.Fatalf("non leader open error = %v, want ErrNotLeader", err)
	}
	if _, err := v.OpenItem("  ", "leader", voteNow); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("blank item error = %v, want ErrInvalidItem", err)
	}
	state, err := v.OpenItem("item-1", "leader", voteNow)
	if err != nil {
		t.Fatalf("OpenItem error = %v, want nil", err)
	}
	if !state.Open || state.Closed {
		t.Fatalf("item state = %+v, want open and not closed", state)
	}
}

func TestBidValidatesItemMemberAndAmount(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustOpenItem(t, v, "item-1", voteNow)

	if _, err := v.Bid("item-missing", "member-a", 10, "reason", voteNow); !errors.Is(err, impl.ErrItemNotFound) {
		t.Fatalf("unknown item error = %v, want ErrItemNotFound", err)
	}
	if _, err := v.Bid("item-1", "  ", 10, "reason", voteNow); !errors.Is(err, impl.ErrInvalidMember) {
		t.Fatalf("blank member error = %v, want ErrInvalidMember", err)
	}
	if _, err := v.Bid("item-1", "stranger", 10, "reason", voteNow); !errors.Is(err, impl.ErrUnknownMember) {
		t.Fatalf("unregistered member error = %v, want ErrUnknownMember", err)
	}
	if _, err := v.Bid("item-1", "member-a", 0, "reason", voteNow); !errors.Is(err, impl.ErrInvalidAmount) {
		t.Fatalf("zero bid error = %v, want ErrInvalidAmount", err)
	}
}

func TestBidLimitCountsDistinctMembers(t *testing.T) {
	v := councilFixture(2)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustAttend(t, v, "member-c", 5)
	mustOpenItem(t, v, "item-1", voteNow)

	mustBid(t, v, "item-1", "member-a", 10, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	if _, err := v.Bid("item-1", "member-c", 40, "late arrival", voteNow); !errors.Is(err, impl.ErrBidLimit) {
		t.Fatalf("third distinct bidder error = %v, want ErrBidLimit", err)
	}
}

func TestBidReplacesEarlierBid(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustOpenItem(t, v, "item-1", voteNow)

	mustBid(t, v, "item-1", "member-a", 10, voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow.Add(time.Minute))
	award := mustCloseItem(t, v, "item-1", voteNow.Add(2*time.Minute))
	if award.MemberID != "member-a" {
		t.Fatalf("winner = %q, want member-a", award.MemberID)
	}
	history := v.History("item-1")
	if len(history) != 1 {
		t.Fatalf("history entries = %d, want 1 (last bid wins)", len(history))
	}
	if history[0].Amount != 30 {
		t.Fatalf("history amount = %d, want 30", history[0].Amount)
	}
	if history[0].Rank != 1 {
		t.Fatalf("history rank = %d, want 1", history[0].Rank)
	}
}

func TestCloseItemRanksByAttendanceWeight(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 10)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 100, voteNow)
	mustBid(t, v, "item-1", "member-b", 10, voteNow)

	award := mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))
	if award.MemberID != "member-b" {
		t.Fatalf("winner = %q, want member-b (higher attendance weight)", award.MemberID)
	}
}

func TestCloseItemBreaksTieByWeeklyWins(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)

	mustOpenItem(t, v, "item-0", voteNow)
	mustBid(t, v, "item-0", "member-a", 10, voteNow)
	mustCloseItem(t, v, "item-0", voteNow.Add(time.Minute))
	if _, err := v.Accept("item-0", "member-a", voteNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("Accept(item-0) error = %v, want nil", err)
	}

	mustOpenItem(t, v, "item-1", voteNow.Add(3*time.Minute))
	mustBid(t, v, "item-1", "member-a", 100, voteNow.Add(3*time.Minute))
	mustBid(t, v, "item-1", "member-b", 50, voteNow.Add(3*time.Minute))
	award := mustCloseItem(t, v, "item-1", voteNow.Add(4*time.Minute))
	if award.MemberID != "member-b" {
		t.Fatalf("winner = %q, want member-b (fewer weekly wins)", award.MemberID)
	}
}

func TestCloseItemBreaksTieByAmount(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 50, voteNow)
	mustBid(t, v, "item-1", "member-b", 70, voteNow)

	award := mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))
	if award.MemberID != "member-b" {
		t.Fatalf("winner = %q, want member-b (higher bid)", award.MemberID)
	}
}

func TestCloseItemFinalTieByMemberSequence(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-first", 5)
	mustAttend(t, v, "member-second", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-second", 50, voteNow)
	mustBid(t, v, "item-1", "member-first", 50, voteNow)

	award := mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))
	if award.MemberID != "member-first" {
		t.Fatalf("winner = %q, want member-first (lower member sequence)", award.MemberID)
	}
}

func TestCloseItemWithoutBidsFails(t *testing.T) {
	v := councilFixture(8)
	mustOpenItem(t, v, "item-1", voteNow)

	if _, err := v.CloseItem("item-1", voteNow.Add(time.Minute)); !errors.Is(err, impl.ErrNoCandidates) {
		t.Fatalf("close without bids error = %v, want ErrNoCandidates", err)
	}
	mustAttend(t, v, "member-a", 5)
	mustBid(t, v, "item-1", "member-a", 10, voteNow.Add(2*time.Minute))
	if _, err := v.CloseItem("item-1", voteNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("CloseItem after bid error = %v, want nil", err)
	}
}

func TestAcceptIncrementsWeeklyWins(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 10, voteNow)
	mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))

	award, err := v.Accept("item-1", "member-a", voteNow.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("Accept error = %v, want nil", err)
	}
	if award.State != impl.AwardAccepted || award.MemberID != "member-a" {
		t.Fatalf("award = %+v, want accepted by member-a", award)
	}
	if got := v.WeeklyWins("member-a"); got != 1 {
		t.Fatalf("weekly wins = %d, want 1", got)
	}
	if _, ok := v.PendingAward("item-1"); ok {
		t.Fatalf("PendingAward still present after accept")
	}
}

func TestDeclinePassesDownToNextCandidate(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustAttend(t, v, "member-c", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustBid(t, v, "item-1", "member-c", 10, voteNow)
	mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))

	award, err := v.Decline("item-1", "member-a", voteNow.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("Decline error = %v, want nil", err)
	}
	if award.MemberID != "member-b" || award.State != impl.AwardPending {
		t.Fatalf("award after decline = %+v, want pending for member-b", award)
	}
	if got := v.WeeklyWins("member-a"); got != 0 {
		t.Fatalf("weekly wins after decline = %d, want 0", got)
	}
	pending, ok := v.PendingAward("item-1")
	if !ok || pending.MemberID != "member-b" {
		t.Fatalf("pending award = %+v (ok=%v), want member-b", pending, ok)
	}
}

func TestDeclineDoesNotCountAsWin(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))
	if _, err := v.Decline("item-1", "member-a", voteNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("Decline error = %v, want nil", err)
	}
	if _, err := v.Accept("item-1", "member-b", voteNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("Accept by next candidate error = %v, want nil", err)
	}
	if got := v.WeeklyWins("member-a"); got != 0 {
		t.Fatalf("declined member weekly wins = %d, want 0", got)
	}
	if got := v.WeeklyWins("member-b"); got != 1 {
		t.Fatalf("accepted member weekly wins = %d, want 1", got)
	}
}

func TestForfeitRollsBackWeeklyWins(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))
	if _, err := v.Accept("item-1", "member-a", voteNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("Accept error = %v, want nil", err)
	}
	if got := v.WeeklyWins("member-a"); got != 1 {
		t.Fatalf("weekly wins before forfeit = %d, want 1", got)
	}

	if err := v.Forfeit("item-1", "member-a", voteNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("Forfeit error = %v, want nil", err)
	}
	if got := v.WeeklyWins("member-a"); got != 0 {
		t.Fatalf("weekly wins after forfeit = %d, want 0", got)
	}
	pending, ok := v.PendingAward("item-1")
	if !ok || pending.MemberID != "member-b" {
		t.Fatalf("pending award after forfeit = %+v (ok=%v), want member-b", pending, ok)
	}
}

func TestExpirePendingPassesDown(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustCloseItem(t, v, "item-1", voteNow)

	if got := v.ExpirePending(voteNow.Add(5 * time.Minute)); got != 0 {
		t.Fatalf("early expire pending count = %d, want 0", got)
	}
	if got := v.ExpirePending(voteNow.Add(11 * time.Minute)); got != 1 {
		t.Fatalf("expire pending count = %d, want 1", got)
	}
	pending, ok := v.PendingAward("item-1")
	if !ok || pending.MemberID != "member-b" || pending.State != impl.AwardPending {
		t.Fatalf("pending award = %+v (ok=%v), want pending for member-b", pending, ok)
	}
}

func TestSnapshotRestorePreservesPendingAward(t *testing.T) {
	v := councilFixture(8)
	mustAttend(t, v, "member-a", 5)
	mustAttend(t, v, "member-b", 5)
	mustOpenItem(t, v, "item-1", voteNow)
	mustBid(t, v, "item-1", "member-a", 30, voteNow)
	mustBid(t, v, "item-1", "member-b", 20, voteNow)
	mustCloseItem(t, v, "item-1", voteNow.Add(time.Minute))

	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v, want nil", err)
	}
	restored := councilFixture(8)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v, want nil", err)
	}
	pending, ok := restored.PendingAward("item-1")
	if !ok || pending.MemberID != "member-a" {
		t.Fatalf("restored pending award = %+v (ok=%v), want member-a", pending, ok)
	}
	award, err := restored.Accept("item-1", "member-a", voteNow.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("Accept after Restore error = %v, want nil", err)
	}
	if award.State != impl.AwardAccepted {
		t.Fatalf("award state = %q, want accepted", award.State)
	}
	if got := restored.WeeklyWins("member-a"); got != 1 {
		t.Fatalf("weekly wins = %d, want 1", got)
	}
	if err := restored.Restore([]byte("<xml/>")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
}
