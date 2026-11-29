package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-other2-02"
)

func tile(suit string, rank int) impl.Tile {
	return impl.Tile{Suit: suit, Rank: rank}
}

func scorerFixture(t *testing.T) *impl.MahjongHandScorer {
	t.Helper()
	s := impl.NewMahjongHandScorer()
	if err := s.SetRule(impl.Rule{PlayerCount: 4, MinHan: 1}); err != nil {
		t.Fatalf("SetRule failed: %v", err)
	}
	return s
}

func drawAll(t *testing.T, s *impl.MahjongHandScorer, tiles ...impl.Tile) {
	t.Helper()
	for _, x := range tiles {
		if err := s.Draw(x); err != nil {
			t.Fatalf("Draw(%v) failed: %v", x, err)
		}
	}
}

func yakuHan(ys []impl.Yaku) int {
	total := 0
	for _, y := range ys {
		total += y.Han
	}
	return total
}

func TestSetRuleRejectsInvalidConfig(t *testing.T) {
	s := impl.NewMahjongHandScorer()
	if err := s.SetRule(impl.Rule{PlayerCount: 3, MinHan: 1}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("three-player rule error = %v, want ErrInvalidRule", err)
	}
	if err := s.SetRule(impl.Rule{PlayerCount: 4, MinHan: 0}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("zero minimum han error = %v, want ErrInvalidRule", err)
	}
}

func TestDrawRejectsInvalidTileAndOverfullHand(t *testing.T) {
	s := scorerFixture(t)
	if err := s.Draw(impl.Tile{Suit: "x", Rank: 1}); !errors.Is(err, impl.ErrInvalidTile) {
		t.Fatalf("unknown suit error = %v, want ErrInvalidTile", err)
	}
	if err := s.Draw(impl.Tile{Suit: "z", Rank: 8}); !errors.Is(err, impl.ErrInvalidTile) {
		t.Fatalf("honor rank eight error = %v, want ErrInvalidTile", err)
	}
	for i := 0; i < 4; i++ {
		for _, r := range []int{1, 2, 3} {
			if err := s.Draw(tile("m", r)); err != nil {
				t.Fatalf("Draw(%dm) failed: %v", r, err)
			}
		}
	}
	drawAll(t, s, tile("m", 4), tile("m", 4))
	if err := s.Draw(tile("m", 5)); !errors.Is(err, impl.ErrHandFull) {
		t.Fatalf("fifteenth draw error = %v, want ErrHandFull", err)
	}
}

func TestDiscardRequiresHeldTile(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s, tile("m", 1), tile("m", 2), tile("m", 3))
	if err := s.Discard(tile("p", 5)); !errors.Is(err, impl.ErrTileNotHeld) {
		t.Fatalf("discard of unheld tile error = %v, want ErrTileNotHeld", err)
	}
}

func TestTenpaiReturnsSortedUniqueWaits(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 2), tile("m", 3),
		tile("m", 4), tile("m", 5), tile("m", 6),
		tile("m", 7), tile("m", 8), tile("m", 9),
		tile("p", 1), tile("p", 1), tile("p", 2), tile("p", 3),
	)
	waits, err := s.Tenpai()
	if err != nil {
		t.Fatalf("Tenpai failed: %v", err)
	}
	want := []impl.Tile{tile("p", 1), tile("p", 4)}
	if !reflect.DeepEqual(waits, want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
}

func TestWinTanyaoTsumoPayment(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 2), tile("m", 3), tile("m", 4),
		tile("m", 3), tile("m", 4), tile("m", 5),
		tile("p", 4), tile("p", 5), tile("p", 6),
		tile("p", 5),
		tile("s", 6), tile("s", 7), tile("s", 8),
	)
	res, err := s.Win(impl.WinContext{
		Tsumo:       true,
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("p", 5),
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 2 || res.Fu != 30 || res.Dealer {
		t.Fatalf("result = han %d fu %d dealer %v, want han 2 fu 30 non-dealer", res.Han, res.Fu, res.Dealer)
	}
	if len(res.Yaku) != 2 || yakuHan(res.Yaku) != 2 {
		t.Fatalf("yaku = %+v, want tanyao plus tsumo totaling 2 han", res.Yaku)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 2000 || pay.DealerPay != 1000 || pay.EachPay != 500 || pay.RonPay != 0 {
		t.Fatalf("payment = %+v, want total 2000 dealer 1000 each 500", pay)
	}
}

func TestWinRiichiIipeikouFu(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 2), tile("m", 3), tile("m", 4),
		tile("m", 2), tile("m", 3), tile("m", 4),
		tile("p", 5), tile("p", 6), tile("p", 7),
		tile("s", 7), tile("s", 8),
		tile("p", 9), tile("p", 9),
	)
	res, err := s.Win(impl.WinContext{
		Riichi:      true,
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("s", 6),
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 2 || res.Fu != 30 {
		t.Fatalf("result = han %d fu %d, want han 2 fu 30", res.Han, res.Fu)
	}
	if len(res.Yaku) != 2 {
		t.Fatalf("yaku = %+v, want riichi and iipeikou", res.Yaku)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 2000 || pay.RonPay != 2000 {
		t.Fatalf("payment = %+v, want non-dealer ron total 2000", pay)
	}
}

func TestWinYakuhaiToitoiSanankou(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("z", 1), tile("z", 1), tile("z", 1),
		tile("z", 2), tile("z", 2), tile("z", 2),
		tile("m", 3), tile("m", 3), tile("m", 3),
		tile("p", 4), tile("p", 4), tile("p", 4),
		tile("s", 5),
	)
	res, err := s.Win(impl.WinContext{
		SeatWind:    1,
		RoundWind:   2,
		WinningTile: tile("s", 5),
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 6 || res.Fu != 40 || res.Dealer {
		t.Fatalf("result = han %d fu %d, want han 6 fu 40", res.Han, res.Fu)
	}
	if yakuHan(res.Yaku) != 6 {
		t.Fatalf("yaku = %+v, want entries totaling 6 han", res.Yaku)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 12000 {
		t.Fatalf("payment total = %d, want 12000", pay.Total)
	}
}

func TestWinChiitoitsuUsesFixedFu(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 1),
		tile("m", 2), tile("m", 2),
		tile("p", 3), tile("p", 3),
		tile("p", 4), tile("p", 4),
		tile("s", 5), tile("s", 5),
		tile("s", 6), tile("s", 6),
		tile("z", 7),
	)
	res, err := s.Win(impl.WinContext{
		Riichi:      true,
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("z", 7),
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 3 || res.Fu != 25 {
		t.Fatalf("result = han %d fu %d, want han 3 fu 25", res.Han, res.Fu)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 3200 {
		t.Fatalf("payment total = %d, want 3200", pay.Total)
	}
}

func TestWinOpenHonitsuReducesHan(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 2), tile("m", 3), tile("m", 4),
		tile("m", 5), tile("m", 6), tile("m", 7),
		tile("m", 7), tile("m", 8), tile("m", 9),
		tile("m", 9),
	)
	res, err := s.Win(impl.WinContext{
		SeatWind:    3,
		RoundWind:   2,
		WinningTile: tile("m", 9),
		Melds: []impl.Meld{{
			Kind:  "pon",
			Tiles: []impl.Tile{tile("z", 1), tile("z", 1), tile("z", 1)},
		}},
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 2 || res.Fu != 30 {
		t.Fatalf("result = han %d fu %d, want open honitsu han 2 fu 30", res.Han, res.Fu)
	}
	if len(res.Yaku) != 1 || res.Yaku[0].Name != impl.YakuHonitsu || res.Yaku[0].Han != 2 {
		t.Fatalf("yaku = %+v, want single open honitsu worth 2 han", res.Yaku)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 2000 {
		t.Fatalf("payment total = %d, want 2000", pay.Total)
	}
}

func TestFuritenBlocksRon(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 2), tile("m", 3),
		tile("m", 4), tile("m", 5), tile("m", 6),
		tile("m", 7), tile("m", 8), tile("m", 9),
		tile("p", 1), tile("p", 1), tile("p", 2), tile("p", 3),
	)
	drawAll(t, s, tile("p", 1))
	if err := s.Discard(tile("p", 1)); err != nil {
		t.Fatalf("Discard failed: %v", err)
	}
	if !s.Furiten() {
		t.Fatal("Furiten() = false after discarding a wait tile")
	}
	_, err := s.Win(impl.WinContext{
		Riichi:      true,
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("p", 4),
	})
	if !errors.Is(err, impl.ErrFuriten) {
		t.Fatalf("ron while furiten error = %v, want ErrFuriten", err)
	}
}

func TestTsumoBypassesFuriten(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 2), tile("m", 3),
		tile("m", 4), tile("m", 5), tile("m", 6),
		tile("m", 7), tile("m", 8), tile("m", 9),
		tile("p", 1), tile("p", 1), tile("p", 2), tile("p", 3),
	)
	drawAll(t, s, tile("p", 1))
	if err := s.Discard(tile("p", 1)); err != nil {
		t.Fatalf("Discard failed: %v", err)
	}
	if !s.Furiten() {
		t.Fatal("Furiten() = false after discarding a wait tile")
	}
	res, err := s.Win(impl.WinContext{
		Tsumo:       true,
		Riichi:      true,
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("p", 4),
	})
	if err != nil {
		t.Fatalf("tsumo while furiten failed: %v", err)
	}
	if res.Han != 2 || res.Fu != 30 {
		t.Fatalf("result = han %d fu %d, want han 2 fu 30", res.Han, res.Fu)
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 2000 || pay.DealerPay != 1000 || pay.EachPay != 500 {
		t.Fatalf("payment = %+v, want total 2000 dealer 1000 each 500", pay)
	}
}

func TestDoraAddsHanWithoutBecomingYaku(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 2), tile("m", 3), tile("m", 4),
		tile("m", 3), tile("m", 4), tile("m", 5),
		tile("p", 4), tile("p", 5), tile("p", 6),
		tile("p", 5),
		tile("s", 6), tile("s", 7), tile("s", 8),
	)
	res, err := s.Win(impl.WinContext{
		Tsumo:          true,
		SeatWind:       2,
		RoundWind:      1,
		WinningTile:    tile("p", 5),
		DoraIndicators: []impl.Tile{tile("s", 5)},
	})
	if err != nil {
		t.Fatalf("Win failed: %v", err)
	}
	if res.Han != 3 {
		t.Fatalf("Han = %d, want 3 with one dora", res.Han)
	}
	if len(res.Yaku) != 2 {
		t.Fatalf("yaku = %+v, want only tanyao and tsumo entries", res.Yaku)
	}
	for _, y := range res.Yaku {
		if y.Name == "dora" {
			t.Fatalf("dora listed as yaku: %+v", res.Yaku)
		}
	}
	pay, err := s.Score(res)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if pay.Total != 4000 {
		t.Fatalf("payment total = %d, want 4000", pay.Total)
	}
}

func TestWinRejectsHandWithoutYaku(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 2), tile("m", 3),
		tile("m", 4), tile("m", 5), tile("m", 6),
		tile("p", 7), tile("p", 8), tile("p", 9),
		tile("s", 1), tile("s", 2), tile("s", 3),
		tile("z", 5),
	)
	_, err := s.Win(impl.WinContext{
		SeatWind:    2,
		RoundWind:   1,
		WinningTile: tile("z", 5),
	})
	if !errors.Is(err, impl.ErrNoYaku) {
		t.Fatalf("win without yaku error = %v, want ErrNoYaku", err)
	}
}

func TestSnapshotRestoreKeepsFuritenAndWaits(t *testing.T) {
	s := scorerFixture(t)
	drawAll(t, s,
		tile("m", 1), tile("m", 2), tile("m", 3),
		tile("m", 4), tile("m", 5), tile("m", 6),
		tile("m", 7), tile("m", 8), tile("m", 9),
		tile("p", 1), tile("p", 1), tile("p", 2), tile("p", 3),
	)
	drawAll(t, s, tile("p", 1))
	if err := s.Discard(tile("p", 1)); err != nil {
		t.Fatalf("Discard failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}
	restored := impl.NewMahjongHandScorer()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !restored.Furiten() {
		t.Fatal("restored scorer lost furiten flag")
	}
	waits, err := restored.Tenpai()
	if err != nil {
		t.Fatalf("Tenpai after Restore failed: %v", err)
	}
	want := []impl.Tile{tile("p", 1), tile("p", 4)}
	if !reflect.DeepEqual(waits, want) {
		t.Fatalf("restored waits = %v, want %v", waits, want)
	}
}

func TestSettleOrdersWinnersBySeat(t *testing.T) {
	s := scorerFixture(t)
	wins := []impl.WinSeat{
		{Seat: 2, Result: impl.Result{Han: 2, Fu: 30, Tsumo: false, Dealer: true}},
		{Seat: 0, Result: impl.Result{Han: 1, Fu: 30, Tsumo: false, Dealer: false}},
	}
	payments, err := s.Settle(wins, 1, 1)
	if err != nil {
		t.Fatalf("Settle failed: %v", err)
	}
	if len(payments) != 2 {
		t.Fatalf("Settle returned %d payments, want 2", len(payments))
	}
	if payments[0].Seat != 0 || payments[0].Total != 2300 {
		t.Fatalf("first payment = %+v, want seat 0 total 2300 with honba and riichi stick", payments[0])
	}
	if payments[1].Seat != 2 || payments[1].Total != 3200 {
		t.Fatalf("second payment = %+v, want seat 2 total 3200", payments[1])
	}
}
