package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRule   = errors.New("invalid rule set")
	ErrInvalidTile   = errors.New("invalid tile")
	ErrHandFull      = errors.New("hand already holds fourteen tiles")
	ErrHandSize      = errors.New("unexpected concealed hand size")
	ErrTileNotHeld   = errors.New("tile not held in hand")
	ErrInvalidMeld   = errors.New("invalid meld")
	ErrInvalidResult = errors.New("invalid result")
	ErrNoYaku        = errors.New("hand has no yaku")
	ErrFuriten       = errors.New("furiten blocks ron")
	ErrTileCount     = errors.New("tile appears more than four times")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

const (
	YakuRiichi     = "riichi"
	YakuTsumo      = "tsumo"
	YakuTanyao     = "tanyao"
	YakuIipeikou   = "iipeikou"
	YakuYakuhai    = "yakuhai"
	YakuToitoi     = "toitoi"
	YakuChiitoitsu = "chiitoitsu"
	YakuSanankou   = "sanankou"
	YakuHonitsu    = "honitsu"
	YakuChinitsu   = "chinitsu"
)

// Tile is one suited or honor tile. Honors use suit "z" with ranks 1 to 7.
type Tile struct {
	Suit string
	Rank int
}

// Meld is one called set. Kind is "chi", "pon" or "kan".
type Meld struct {
	Kind  string
	Tiles []Tile
}

// Rule carries the table rule used for validation and minimum hand value.
type Rule struct {
	PlayerCount int
	MinHan      int
}

// WinContext describes the winning declaration around the concealed hand.
type WinContext struct {
	Tsumo          bool
	Riichi         bool
	SeatWind       int
	RoundWind      int
	WinningTile    Tile
	Melds          []Meld
	DoraIndicators []Tile
	Honba          int
	RiichiSticks   int
}

// Yaku is one scored pattern.
type Yaku struct {
	Name string
	Han  int
}

// Result is the scored hand returned by Win.
type Result struct {
	Yaku         []Yaku
	Han          int
	Fu           int
	Tsumo        bool
	Dealer       bool
	WinningTile  Tile
	Honba        int
	RiichiSticks int
}

// Payment is the point transfer produced by Score.
type Payment struct {
	Seat      int
	Total     int
	DealerPay int
	EachPay   int
	RonPay    int
	Honba     int
	Sticks    int
}

// WinSeat binds one finished result to the seat that declared it.
type WinSeat struct {
	Seat   int
	Result Result
}

// MahjongHandScorer judges and scores one Japanese mahjong hand.
type MahjongHandScorer struct {
}

func NewMahjongHandScorer() *MahjongHandScorer {
	return &MahjongHandScorer{}
}

func (m *MahjongHandScorer) SetRule(rule Rule) error {
	return errNotImplemented
}

func (m *MahjongHandScorer) Draw(tile Tile) error {
	return errNotImplemented
}

func (m *MahjongHandScorer) Discard(tile Tile) error {
	return errNotImplemented
}

func (m *MahjongHandScorer) Tenpai() ([]Tile, error) {
	return nil, errNotImplemented
}

func (m *MahjongHandScorer) Win(ctx WinContext) (Result, error) {
	return Result{}, errNotImplemented
}

func (m *MahjongHandScorer) Score(result Result) (Payment, error) {
	return Payment{}, errNotImplemented
}

func (m *MahjongHandScorer) Furiten() bool {
	return false
}

func (m *MahjongHandScorer) Explain(result Result) ([]Yaku, error) {
	return nil, errNotImplemented
}

func (m *MahjongHandScorer) Reset() error {
	return errNotImplemented
}

func (m *MahjongHandScorer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (m *MahjongHandScorer) Restore(data []byte) error {
	return errNotImplemented
}

func (m *MahjongHandScorer) Settle(wins []WinSeat, riichiSticks, honba int) ([]Payment, error) {
	return nil, errNotImplemented
}
