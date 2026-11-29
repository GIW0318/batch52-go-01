package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSeat    = errors.New("seat outside table")
	ErrInvalidKind    = errors.New("unsupported bet kind")
	ErrAmountRange    = errors.New("chip amount out of range")
	ErrAlreadyFolded  = errors.New("seat already folded")
	ErrAlreadySettled = errors.New("hand already settled")
	ErrMissingHand    = errors.New("active seat has no hand")
	ErrInvalidHand    = errors.New("hand must contain five valid cards")
	ErrInvalidBlinds  = errors.New("big blind must be twice the small blind")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	MaxSeats  = 9
	MaxAmount = int64(1000000000)

	KindAnte  = "ante"
	KindSmall = "sb"
	KindBig   = "bb"
	KindCall  = "call"
	KindRaise = "raise"
)

// Card is one playing card. Rank is 2 through 14, suit is 0 through 3.
type Card struct {
	Rank int
	Suit int
}

// Hand is the five-card hand shown at showdown.
type Hand struct {
	Cards []Card
}

// Pot is one contribution layer computed before showdown.
type Pot struct {
	Layer    int64
	Amount   int64
	Eligible []int
}

// PotResult is one settled layer.
type PotResult struct {
	Amount   int64
	Eligible []int
	Winners  []int
	Payouts  map[int]int64
}

// Settlement reports every layer and the resulting seat balances.
type Settlement struct {
	Pots    []PotResult
	Payouts map[int]int64
	Net     map[int]int64
}

// Ledger is the audit view of the current table.
type Ledger struct {
	Contributions map[int]int64
	Folded        []int
	AllIn         []int
	Seats         int
	Total         int64
	SmallBlind    int64
	BigBlind      int64
}

// PokerPotSettler tracks contributions and settles a finished hand.
type PokerPotSettler struct {
}

func NewPokerPotSettler(maxSeats int) *PokerPotSettler {
	return &PokerPotSettler{}
}

func (p *PokerPotSettler) Post(seat int, amount int64, kind string) error {
	return errNotImplemented
}

func (p *PokerPotSettler) AllIn(seat int, amount int64) error {
	return errNotImplemented
}

func (p *PokerPotSettler) Fold(seat int) error {
	return errNotImplemented
}

func (p *PokerPotSettler) Showdown(hands map[int]Hand) (Settlement, error) {
	return Settlement{}, errNotImplemented
}

func (p *PokerPotSettler) SidePots() ([]Pot, error) {
	return nil, errNotImplemented
}

func (p *PokerPotSettler) Refund(seat int) (int64, error) {
	return 0, errNotImplemented
}

func (p *PokerPotSettler) SetBlinds(sb, bb int64) error {
	return errNotImplemented
}

func (p *PokerPotSettler) Audit() (Ledger, error) {
	return Ledger{}, errNotImplemented
}

func (p *PokerPotSettler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *PokerPotSettler) Restore(data []byte) error {
	return errNotImplemented
}

func (p *PokerPotSettler) CompareHands(a, b Hand) (int, error) {
	return 0, errNotImplemented
}
