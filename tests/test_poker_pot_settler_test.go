package task

import (
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-other2-03"
)

func card(rank, suit int) impl.Card {
	return impl.Card{Rank: rank, Suit: suit}
}

func hand(cards ...impl.Card) impl.Hand {
	return impl.Hand{Cards: cards}
}

func pokerFixture(t *testing.T) *impl.PokerPotSettler {
	t.Helper()
	return impl.NewPokerPotSettler(impl.MaxSeats)
}

func postAll(t *testing.T, p *impl.PokerPotSettler, seat int, amount int64, kind string) {
	t.Helper()
	if err := p.Post(seat, amount, kind); err != nil {
		t.Fatalf("Post(%d,%d,%q) failed: %v", seat, amount, kind, err)
	}
}

func TestSetBlindsValidatesRatio(t *testing.T) {
	p := pokerFixture(t)
	if err := p.SetBlinds(50, 100); err != nil {
		t.Fatalf("SetBlinds(50,100) failed: %v", err)
	}
	if err := p.SetBlinds(50, 150); !errors.Is(err, impl.ErrInvalidBlinds) {
		t.Fatalf("SetBlinds(50,150) error = %v, want ErrInvalidBlinds", err)
	}
	if err := p.SetBlinds(0, 100); !errors.Is(err, impl.ErrInvalidBlinds) {
		t.Fatalf("SetBlinds(0,100) error = %v, want ErrInvalidBlinds", err)
	}
}

func TestPostValidatesSeatAmountAndKind(t *testing.T) {
	p := pokerFixture(t)
	if err := p.Post(impl.MaxSeats, 100, impl.KindCall); !errors.Is(err, impl.ErrInvalidSeat) {
		t.Fatalf("Post on seat %d error = %v, want ErrInvalidSeat", impl.MaxSeats, err)
	}
	if err := p.Post(-1, 100, impl.KindCall); !errors.Is(err, impl.ErrInvalidSeat) {
		t.Fatalf("Post on seat -1 error = %v, want ErrInvalidSeat", err)
	}
	if err := p.Post(0, 0, impl.KindCall); !errors.Is(err, impl.ErrAmountRange) {
		t.Fatalf("zero amount error = %v, want ErrAmountRange", err)
	}
	if err := p.Post(0, impl.MaxAmount+1, impl.KindCall); !errors.Is(err, impl.ErrAmountRange) {
		t.Fatalf("oversized amount error = %v, want ErrAmountRange", err)
	}
	if err := p.Post(0, 100, "bet"); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidKind", err)
	}
}

func TestPostAndAllInAccumulateIntoAudit(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindSmall)
	postAll(t, p, 1, 300, impl.KindRaise)
	if err := p.AllIn(2, 50); err != nil {
		t.Fatalf("AllIn failed: %v", err)
	}
	ledger, err := p.Audit()
	if err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	want := map[int]int64{0: 100, 1: 300, 2: 50}
	if !reflect.DeepEqual(ledger.Contributions, want) {
		t.Fatalf("contributions = %v, want %v", ledger.Contributions, want)
	}
	if ledger.Total != 450 || ledger.Seats != 3 {
		t.Fatalf("ledger total %d seats %d, want 450 and 3", ledger.Total, ledger.Seats)
	}
	if !reflect.DeepEqual(ledger.AllIn, []int{2}) {
		t.Fatalf("all-in seats = %v, want [2]", ledger.AllIn)
	}
}

func TestFoldRejectsDuplicateAndUnknownSeat(t *testing.T) {
	p := pokerFixture(t)
	if err := p.Fold(0); err != nil {
		t.Fatalf("first Fold failed: %v", err)
	}
	if err := p.Fold(0); !errors.Is(err, impl.ErrAlreadyFolded) {
		t.Fatalf("second Fold error = %v, want ErrAlreadyFolded", err)
	}
	if err := p.Fold(impl.MaxSeats); !errors.Is(err, impl.ErrInvalidSeat) {
		t.Fatalf("Fold on seat %d error = %v, want ErrInvalidSeat", impl.MaxSeats, err)
	}
}

func TestSidePotsBuildLayersFromContributions(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 300, impl.KindRaise)
	postAll(t, p, 2, 300, impl.KindCall)

	pots, err := p.SidePots()
	if err != nil {
		t.Fatalf("SidePots failed: %v", err)
	}
	want := []impl.Pot{
		{Layer: 100, Amount: 300, Eligible: []int{0, 1, 2}},
		{Layer: 300, Amount: 400, Eligible: []int{1, 2}},
	}
	if !reflect.DeepEqual(pots, want) {
		t.Fatalf("pots = %+v, want %+v", pots, want)
	}
}

func TestShowdownAwardsMainAndSidePots(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 300, impl.KindRaise)
	postAll(t, p, 2, 300, impl.KindCall)

	hands := map[int]impl.Hand{
		0: hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0), card(10, 0)),
		1: hand(card(9, 0), card(9, 1), card(9, 2), card(9, 3), card(2, 1)),
		2: hand(card(14, 0), card(14, 1), card(13, 0), card(13, 1), card(12, 2)),
	}
	settle, err := p.Showdown(hands)
	if err != nil {
		t.Fatalf("Showdown failed: %v", err)
	}
	if len(settle.Pots) != 2 {
		t.Fatalf("settled %d pots, want 2", len(settle.Pots))
	}
	if !reflect.DeepEqual(settle.Pots[0].Winners, []int{0}) || !reflect.DeepEqual(settle.Pots[1].Winners, []int{1}) {
		t.Fatalf("pot winners = %v and %v, want [0] and [1]", settle.Pots[0].Winners, settle.Pots[1].Winners)
	}
	if settle.Payouts[0] != 300 || settle.Payouts[1] != 400 || settle.Payouts[2] != 0 {
		t.Fatalf("payouts = %v, want 300/400/0", settle.Payouts)
	}
	if settle.Net[0] != 200 || settle.Net[1] != 100 || settle.Net[2] != -300 {
		t.Fatalf("net = %v, want 200/100/-300", settle.Net)
	}
	var sum int64
	for _, v := range settle.Net {
		sum += v
	}
	if sum != 0 {
		t.Fatalf("net sum = %d, want 0", sum)
	}
}

func TestShowdownSplitsTiedPotEvenly(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 100, impl.KindCall)
	postAll(t, p, 2, 100, impl.KindCall)

	hands := map[int]impl.Hand{
		0: hand(card(14, 0), card(14, 2), card(13, 0), card(12, 0), card(11, 1)),
		1: hand(card(2, 0), card(3, 1), card(4, 2), card(5, 3), card(7, 0)),
		2: hand(card(14, 1), card(14, 3), card(13, 1), card(12, 1), card(11, 2)),
	}
	settle, err := p.Showdown(hands)
	if err != nil {
		t.Fatalf("Showdown failed: %v", err)
	}
	if len(settle.Pots) != 1 {
		t.Fatalf("settled %d pots, want 1", len(settle.Pots))
	}
	winners := append([]int(nil), settle.Pots[0].Winners...)
	sort.Ints(winners)
	if !reflect.DeepEqual(winners, []int{0, 2}) {
		t.Fatalf("winners = %v, want seats 0 and 2", settle.Pots[0].Winners)
	}
	if settle.Payouts[0] != 150 || settle.Payouts[2] != 150 || settle.Payouts[1] != 0 {
		t.Fatalf("payouts = %v, want 150/0/150", settle.Payouts)
	}
	if settle.Net[0] != 50 || settle.Net[1] != -100 || settle.Net[2] != 50 {
		t.Fatalf("net = %v, want 50/-100/50", settle.Net)
	}
}

func TestShowdownRequiresCompleteValidHands(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 100, impl.KindCall)
	_, err := p.Showdown(map[int]impl.Hand{
		0: hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0), card(10, 0)),
	})
	if !errors.Is(err, impl.ErrMissingHand) {
		t.Fatalf("showdown missing hand error = %v, want ErrMissingHand", err)
	}

	q := pokerFixture(t)
	postAll(t, q, 0, 100, impl.KindCall)
	postAll(t, q, 1, 100, impl.KindCall)
	_, err = q.Showdown(map[int]impl.Hand{
		0: hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0)),
		1: hand(card(2, 0), card(3, 1), card(4, 2), card(5, 3), card(7, 0)),
	})
	if !errors.Is(err, impl.ErrInvalidHand) {
		t.Fatalf("showdown short hand error = %v, want ErrInvalidHand", err)
	}
}

func TestShowdownCannotRunTwice(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 100, impl.KindCall)
	hands := map[int]impl.Hand{
		0: hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0), card(10, 0)),
		1: hand(card(2, 0), card(3, 1), card(4, 2), card(5, 3), card(7, 0)),
	}
	if _, err := p.Showdown(hands); err != nil {
		t.Fatalf("first Showdown failed: %v", err)
	}
	if _, err := p.Showdown(hands); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("second Showdown error = %v, want ErrAlreadySettled", err)
	}
}

func TestCompareHandsRanksCategoriesAndKickers(t *testing.T) {
	p := pokerFixture(t)
	straightFlush := hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0), card(10, 0))
	quads := hand(card(9, 0), card(9, 1), card(9, 2), card(9, 3), card(2, 1))
	fullHouse := hand(card(8, 0), card(8, 1), card(8, 2), card(7, 0), card(7, 1))
	pairHighKicker := hand(card(14, 0), card(14, 1), card(13, 0), card(12, 0), card(11, 0))
	pairLowKicker := hand(card(14, 2), card(14, 3), card(13, 1), card(12, 1), card(10, 1))
	wheel := hand(card(14, 0), card(2, 1), card(3, 2), card(4, 3), card(5, 0))
	sixHigh := hand(card(2, 0), card(3, 1), card(4, 2), card(5, 3), card(6, 0))

	if cmp, err := p.CompareHands(straightFlush, quads); err != nil || cmp <= 0 {
		t.Fatalf("straight flush vs quads = %d, %v; want positive", cmp, err)
	}
	if cmp, err := p.CompareHands(quads, fullHouse); err != nil || cmp <= 0 {
		t.Fatalf("quads vs full house = %d, %v; want positive", cmp, err)
	}
	if cmp, err := p.CompareHands(pairHighKicker, pairLowKicker); err != nil || cmp <= 0 {
		t.Fatalf("pair kicker comparison = %d, %v; want positive", cmp, err)
	}
	if cmp, err := p.CompareHands(wheel, sixHigh); err != nil || cmp >= 0 {
		t.Fatalf("wheel vs six-high straight = %d, %v; want negative", cmp, err)
	}
	if cmp, err := p.CompareHands(pairHighKicker, pairHighKicker); err != nil || cmp != 0 {
		t.Fatalf("identical hands = %d, %v; want 0", cmp, err)
	}
}

func TestRefundReturnsUncalledExcessOnce(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 500, impl.KindRaise)
	postAll(t, p, 1, 200, impl.KindCall)
	postAll(t, p, 2, 200, impl.KindCall)

	refund, err := p.Refund(0)
	if err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	if refund != 300 {
		t.Fatalf("Refund(0) = %d, want 300", refund)
	}
	again, err := p.Refund(0)
	if err != nil {
		t.Fatalf("second Refund failed: %v", err)
	}
	if again != 0 {
		t.Fatalf("second Refund(0) = %d, want 0", again)
	}
	ledger, err := p.Audit()
	if err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	if ledger.Contributions[0] != 200 || ledger.Total != 600 {
		t.Fatalf("ledger after refund = %+v, want seat 0 at 200 and total 600", ledger)
	}
	pots, err := p.SidePots()
	if err != nil {
		t.Fatalf("SidePots failed: %v", err)
	}
	if len(pots) != 1 || pots[0].Amount != 600 {
		t.Fatalf("pots after refund = %+v, want one pot of 600", pots)
	}
}

func TestRefundRejectedAfterShowdown(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 100, impl.KindCall)
	hands := map[int]impl.Hand{
		0: hand(card(14, 0), card(13, 0), card(12, 0), card(11, 0), card(10, 0)),
		1: hand(card(2, 0), card(3, 1), card(4, 2), card(5, 3), card(7, 0)),
	}
	if _, err := p.Showdown(hands); err != nil {
		t.Fatalf("Showdown failed: %v", err)
	}
	if _, err := p.Refund(0); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("Refund after Showdown error = %v, want ErrAlreadySettled", err)
	}
}

func TestPostRejectsSeatBeyondConfiguredTable(t *testing.T) {
	p := impl.NewPokerPotSettler(6)
	if err := p.Post(6, 100, impl.KindCall); !errors.Is(err, impl.ErrInvalidSeat) {
		t.Fatalf("Post on seat 6 of six-seat table error = %v, want ErrInvalidSeat", err)
	}
	if err := p.Post(-1, 100, impl.KindCall); !errors.Is(err, impl.ErrInvalidSeat) {
		t.Fatalf("Post on negative seat error = %v, want ErrInvalidSeat", err)
	}
}

func TestSnapshotRestoreKeepsTableState(t *testing.T) {
	p := pokerFixture(t)
	postAll(t, p, 0, 100, impl.KindCall)
	postAll(t, p, 1, 300, impl.KindRaise)
	if err := p.AllIn(2, 50); err != nil {
		t.Fatalf("AllIn failed: %v", err)
	}
	if err := p.SetBlinds(50, 100); err != nil {
		t.Fatalf("SetBlinds failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPokerPotSettler(impl.MaxSeats)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	before, err := p.Audit()
	if err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	after, err := restored.Audit()
	if err != nil {
		t.Fatalf("restored Audit failed: %v", err)
	}
	if !reflect.DeepEqual(before.Contributions, after.Contributions) {
		t.Fatalf("contributions before %v, after %v", before.Contributions, after.Contributions)
	}
	if before.Total != after.Total || before.Seats != after.Seats {
		t.Fatalf("ledger totals before %+v, after %+v", before, after)
	}
	if before.SmallBlind != after.SmallBlind || before.BigBlind != after.BigBlind {
		t.Fatalf("blinds before %d/%d, after %d/%d", before.SmallBlind, before.BigBlind, after.SmallBlind, after.BigBlind)
	}
	if !reflect.DeepEqual(before.AllIn, after.AllIn) || len(before.Folded) != len(after.Folded) {
		t.Fatalf("seats before %+v, after %+v", before, after)
	}
	left, err := p.SidePots()
	if err != nil {
		t.Fatalf("SidePots failed: %v", err)
	}
	right, err := restored.SidePots()
	if err != nil {
		t.Fatalf("restored SidePots failed: %v", err)
	}
	if !reflect.DeepEqual(left, right) {
		t.Fatalf("pots before %+v, after %+v", left, right)
	}
}

func TestConcurrentPostsDoNotLoseChips(t *testing.T) {
	p := pokerFixture(t)
	const workers = 8
	var wg sync.WaitGroup
	for seat := 0; seat < workers; seat++ {
		wg.Add(1)
		go func(s int) {
			defer wg.Done()
			_ = p.Post(s, 100, impl.KindCall)
		}(seat)
	}
	wg.Wait()
	ledger, err := p.Audit()
	if err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	if ledger.Total != 800 {
		t.Fatalf("total = %d, want 800", ledger.Total)
	}
	for seat := 0; seat < workers; seat++ {
		if ledger.Contributions[seat] != 100 {
			t.Fatalf("seat %d contribution = %d, want 100", seat, ledger.Contributions[seat])
		}
	}
}
