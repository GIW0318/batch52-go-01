package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

var (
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

	maxTotal       = int64(MaxSeats) * MaxAmount
	snapshotFormat = 1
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
	mu sync.Mutex

	maxSeats      int
	contributions [MaxSeats]int64
	folded        [MaxSeats]bool
	allIn         [MaxSeats]bool
	touched       [MaxSeats]bool
	total         int64
	smallBlind    int64
	bigBlind      int64
	settled       bool
}

func NewPokerPotSettler(maxSeats int) *PokerPotSettler {
	if maxSeats < 0 {
		maxSeats = 0
	}
	if maxSeats > MaxSeats {
		maxSeats = MaxSeats
	}
	return &PokerPotSettler{maxSeats: maxSeats}
}

func (p *PokerPotSettler) validSeat(seat int) bool {
	return seat >= 0 && seat < p.maxSeats
}

func validAmount(amount int64) bool {
	return amount >= 1 && amount <= MaxAmount
}

func validKind(kind string) bool {
	switch kind {
	case KindAnte, KindSmall, KindBig, KindCall, KindRaise:
		return true
	default:
		return false
	}
}

func (p *PokerPotSettler) Post(seat int, amount int64, kind string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.validSeat(seat) {
		return ErrInvalidSeat
	}
	if !validAmount(amount) {
		return ErrAmountRange
	}
	if !validKind(kind) {
		return ErrInvalidKind
	}
	if p.settled {
		return ErrAlreadySettled
	}
	if p.folded[seat] {
		return ErrAlreadyFolded
	}
	if amount > maxTotal-p.total {
		return ErrAmountRange
	}

	p.contributions[seat] += amount
	p.total += amount
	p.touched[seat] = true
	return nil
}

func (p *PokerPotSettler) AllIn(seat int, amount int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.validSeat(seat) {
		return ErrInvalidSeat
	}
	if !validAmount(amount) {
		return ErrAmountRange
	}
	if p.settled {
		return ErrAlreadySettled
	}
	if p.folded[seat] {
		return ErrAlreadyFolded
	}
	if amount > maxTotal-p.total {
		return ErrAmountRange
	}

	p.contributions[seat] += amount
	p.total += amount
	p.allIn[seat] = true
	p.touched[seat] = true
	return nil
}

func (p *PokerPotSettler) Fold(seat int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.validSeat(seat) {
		return ErrInvalidSeat
	}
	if p.settled {
		return ErrAlreadySettled
	}
	if p.folded[seat] {
		return ErrAlreadyFolded
	}

	p.folded[seat] = true
	p.touched[seat] = true
	return nil
}

func sortedContributionLevels(contributions [MaxSeats]int64, maxSeats int) []int64 {
	levels := make([]int64, 0, maxSeats)
	for seat := 0; seat < maxSeats; seat++ {
		amount := contributions[seat]
		if amount <= 0 {
			continue
		}
		seen := false
		for _, level := range levels {
			if level == amount {
				seen = true
				break
			}
		}
		if !seen {
			levels = append(levels, amount)
		}
	}
	sort.Slice(levels, func(i, j int) bool { return levels[i] < levels[j] })
	return levels
}

func (p *PokerPotSettler) buildPotsLocked() []Pot {
	levels := sortedContributionLevels(p.contributions, p.maxSeats)
	pots := make([]Pot, 0, len(levels))
	var previous int64
	var carried int64

	for _, level := range levels {
		var amount int64
		eligible := make([]int, 0, p.maxSeats)
		for seat := 0; seat < p.maxSeats; seat++ {
			contribution := p.contributions[seat]
			if contribution > previous {
				step := contribution
				if step > level {
					step = level
				}
				amount += step - previous
			}
			if !p.folded[seat] && contribution >= level {
				eligible = append(eligible, seat)
			}
		}

		if len(eligible) == 0 {
			carried += amount
			previous = level
			continue
		}

		amount += carried
		carried = 0
		pots = append(pots, Pot{Layer: level, Amount: amount, Eligible: eligible})
		previous = level
	}

	if carried > 0 {
		if len(pots) > 0 {
			pots[len(pots)-1].Amount += carried
		} else if len(levels) > 0 {
			pots = append(pots, Pot{Layer: levels[len(levels)-1], Amount: carried, Eligible: []int{}})
		}
	}
	return pots
}

func (p *PokerPotSettler) SidePots() ([]Pot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buildPotsLocked(), nil
}

func cloneInts(values []int) []int {
	if values == nil {
		return nil
	}
	return append([]int(nil), values...)
}

func (p *PokerPotSettler) participantSeatsLocked() []int {
	seats := make([]int, 0, p.maxSeats)
	for seat := 0; seat < p.maxSeats; seat++ {
		if p.touched[seat] || p.contributions[seat] > 0 || p.folded[seat] || p.allIn[seat] {
			seats = append(seats, seat)
		}
	}
	return seats
}

func (p *PokerPotSettler) Showdown(hands map[int]Hand) (Settlement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.settled {
		return Settlement{}, ErrAlreadySettled
	}

	active := make([]int, 0, p.maxSeats)
	for seat := 0; seat < p.maxSeats; seat++ {
		if (p.touched[seat] || p.contributions[seat] > 0) && !p.folded[seat] {
			active = append(active, seat)
		}
	}

	for _, seat := range active {
		if _, ok := hands[seat]; !ok {
			return Settlement{}, ErrMissingHand
		}
	}

	ranks := make(map[int]handRank, len(active))
	for _, seat := range active {
		rank, err := evaluateHand(hands[seat])
		if err != nil {
			return Settlement{}, err
		}
		ranks[seat] = rank
	}

	participants := p.participantSeatsLocked()
	payouts := make(map[int]int64, len(participants))
	for _, seat := range participants {
		payouts[seat] = 0
	}

	basePots := p.buildPotsLocked()
	results := make([]PotResult, 0, len(basePots))

	if len(active) == 0 {
		var total int64
		resultPayouts := make(map[int]int64)
		for _, seat := range participants {
			amount := p.contributions[seat]
			if amount > 0 {
				resultPayouts[seat] = amount
				payouts[seat] += amount
				total += amount
			}
		}
		if total > 0 {
			results = append(results, PotResult{
				Amount:   total,
				Eligible: []int{},
				Winners:  []int{},
				Payouts:  resultPayouts,
			})
		}
	} else {
		for _, pot := range basePots {
			if len(pot.Eligible) == 0 {
				continue
			}
			best := ranks[pot.Eligible[0]]
			winners := make([]int, 0, len(pot.Eligible))
			for _, seat := range pot.Eligible {
				cmp := compareRanks(ranks[seat], best)
				if cmp > 0 {
					best = ranks[seat]
					winners = winners[:0]
					winners = append(winners, seat)
				} else if cmp == 0 {
					winners = append(winners, seat)
				}
			}

			sort.Ints(winners)
			resultPayouts := make(map[int]int64, len(winners))
			share := pot.Amount / int64(len(winners))
			extra := pot.Amount % int64(len(winners))
			for index, seat := range winners {
				won := share
				if int64(index) < extra {
					won++
				}
				resultPayouts[seat] = won
				payouts[seat] += won
			}
			results = append(results, PotResult{
				Amount:   pot.Amount,
				Eligible: cloneInts(pot.Eligible),
				Winners:  cloneInts(winners),
				Payouts:  resultPayouts,
			})
		}
	}

	net := make(map[int]int64, len(participants))
	for _, seat := range participants {
		net[seat] = payouts[seat] - p.contributions[seat]
	}

	settlement := Settlement{
		Pots:    results,
		Payouts: payouts,
		Net:     net,
	}
	p.settled = true
	return settlement, nil
}

func (p *PokerPotSettler) Refund(seat int) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.validSeat(seat) {
		return 0, ErrInvalidSeat
	}
	if p.settled {
		return 0, ErrAlreadySettled
	}
	if p.folded[seat] {
		return 0, ErrAlreadyFolded
	}

	var highestOther int64
	for other := 0; other < p.maxSeats; other++ {
		if other != seat && p.contributions[other] > highestOther {
			highestOther = p.contributions[other]
		}
	}

	excess := p.contributions[seat] - highestOther
	if excess <= 0 {
		return 0, nil
	}

	p.contributions[seat] -= excess
	p.total -= excess
	return excess, nil
}

func (p *PokerPotSettler) SetBlinds(sb, bb int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.settled {
		return ErrAlreadySettled
	}
	if sb <= 0 || sb > int64(^uint64(0)>>1)/2 || bb != sb*2 {
		return ErrInvalidBlinds
	}

	p.smallBlind = sb
	p.bigBlind = bb
	return nil
}

func (p *PokerPotSettler) Audit() (Ledger, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	participants := p.participantSeatsLocked()
	contributions := make(map[int]int64, len(participants))
	folded := make([]int, 0)
	allIn := make([]int, 0)
	for _, seat := range participants {
		contributions[seat] = p.contributions[seat]
		if p.folded[seat] {
			folded = append(folded, seat)
		}
		if p.allIn[seat] {
			allIn = append(allIn, seat)
		}
	}

	return Ledger{
		Contributions: contributions,
		Folded:        folded,
		AllIn:         allIn,
		Seats:         len(participants),
		Total:         p.total,
		SmallBlind:    p.smallBlind,
		BigBlind:      p.bigBlind,
	}, nil
}

type tableSnapshot struct {
	MaxSeats      int     `json:"maxSeats"`
	Contributions []int64 `json:"contributions"`
	Folded        []bool  `json:"folded"`
	AllIn         []bool  `json:"allIn"`
	Touched       []bool  `json:"touched"`
	Total         int64   `json:"total"`
	SmallBlind    int64   `json:"smallBlind"`
	BigBlind      int64   `json:"bigBlind"`
	Settled       bool    `json:"settled"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

func (p *PokerPotSettler) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := tableSnapshot{
		MaxSeats:      p.maxSeats,
		Contributions: append([]int64(nil), p.contributions[:p.maxSeats]...),
		Folded:        append([]bool(nil), p.folded[:p.maxSeats]...),
		AllIn:         append([]bool(nil), p.allIn[:p.maxSeats]...),
		Touched:       append([]bool(nil), p.touched[:p.maxSeats]...),
		Total:         p.total,
		SmallBlind:    p.smallBlind,
		BigBlind:      p.bigBlind,
		Settled:       p.settled,
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Version:  snapshotFormat,
		Payload:  json.RawMessage(payload),
		Checksum: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing data")
		}
		return err
	}
	return nil
}

func validateSnapshot(state tableSnapshot) error {
	if state.MaxSeats < 0 || state.MaxSeats > MaxSeats {
		return ErrBadSnapshot
	}
	n := state.MaxSeats
	if len(state.Contributions) != n || len(state.Folded) != n || len(state.AllIn) != n || len(state.Touched) != n {
		return ErrBadSnapshot
	}
	if state.Total < 0 || state.Total > maxTotal {
		return ErrBadSnapshot
	}

	var sum int64
	for seat := 0; seat < n; seat++ {
		amount := state.Contributions[seat]
		if amount < 0 || amount > maxTotal-sum {
			return ErrBadSnapshot
		}
		sum += amount
		activeState := amount > 0 || state.Folded[seat] || state.AllIn[seat]
		if activeState && !state.Touched[seat] {
			return ErrBadSnapshot
		}
	}
	if sum != state.Total {
		return ErrBadSnapshot
	}

	if state.SmallBlind < 0 || state.BigBlind < 0 {
		return ErrBadSnapshot
	}
	if state.SmallBlind == 0 {
		if state.BigBlind != 0 {
			return ErrBadSnapshot
		}
	} else if state.SmallBlind > int64(^uint64(0)>>1)/2 || state.BigBlind != state.SmallBlind*2 {
		return ErrBadSnapshot
	}
	return nil
}

func (p *PokerPotSettler) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotFormat || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || !bytes.Equal(checksum, sum[:]) {
		return ErrBadSnapshot
	}

	var state tableSnapshot
	if err := decodeStrict(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(state); err != nil {
		return ErrBadSnapshot
	}

	var contributions [MaxSeats]int64
	var folded [MaxSeats]bool
	var allIn [MaxSeats]bool
	var touched [MaxSeats]bool
	copy(contributions[:], state.Contributions)
	copy(folded[:], state.Folded)
	copy(allIn[:], state.AllIn)
	copy(touched[:], state.Touched)

	p.maxSeats = state.MaxSeats
	p.contributions = contributions
	p.folded = folded
	p.allIn = allIn
	p.touched = touched
	p.total = state.Total
	p.smallBlind = state.SmallBlind
	p.bigBlind = state.BigBlind
	p.settled = state.Settled
	return nil
}

type handRank struct {
	category int
	tie      [5]int
}

func validateHand(cards []Card) error {
	if len(cards) != 5 {
		return ErrInvalidHand
	}
	for _, card := range cards {
		if card.Rank < 2 || card.Rank > 14 || card.Suit < 0 || card.Suit > 3 {
			return ErrInvalidHand
		}
	}
	return nil
}

func evaluateHand(hand Hand) (handRank, error) {
	if err := validateHand(hand.Cards); err != nil {
		return handRank{}, err
	}

	ranks := make([]int, 5)
	counts := make(map[int]int, 5)
	flush := true
	for index, card := range hand.Cards {
		ranks[index] = card.Rank
		counts[card.Rank]++
		if index > 0 && card.Suit != hand.Cards[0].Suit {
			flush = false
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ranks)))

	straight, straightHigh := isStraight(ranks)
	if straight && flush {
		return handRank{category: 9, tie: [5]int{straightHigh}}, nil
	}

	type group struct {
		rank  int
		count int
	}
	groups := make([]group, 0, len(counts))
	for rank, count := range counts {
		groups = append(groups, group{rank: rank, count: count})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].count != groups[j].count {
			return groups[i].count > groups[j].count
		}
		return groups[i].rank > groups[j].rank
	})

	switch {
	case groups[0].count == 4:
		return handRank{category: 8, tie: [5]int{groups[0].rank, groups[1].rank}}, nil
	case groups[0].count == 3 && groups[1].count == 2:
		return handRank{category: 7, tie: [5]int{groups[0].rank, groups[1].rank}}, nil
	case flush:
		return handRank{category: 6, tie: [5]int{ranks[0], ranks[1], ranks[2], ranks[3], ranks[4]}}, nil
	case straight:
		return handRank{category: 5, tie: [5]int{straightHigh}}, nil
	case groups[0].count == 3:
		return handRank{category: 4, tie: [5]int{groups[0].rank, groups[1].rank, groups[2].rank}}, nil
	case groups[0].count == 2 && groups[1].count == 2:
		return handRank{category: 3, tie: [5]int{groups[0].rank, groups[1].rank, groups[2].rank}}, nil
	case groups[0].count == 2:
		return handRank{category: 2, tie: [5]int{groups[0].rank, groups[1].rank, groups[2].rank, groups[3].rank}}, nil
	default:
		return handRank{category: 1, tie: [5]int{ranks[0], ranks[1], ranks[2], ranks[3], ranks[4]}}, nil
	}
}

func isStraight(ranks []int) (bool, int) {
	high := ranks[0]
	if ranks[0] == 14 && ranks[1] == 5 && ranks[2] == 4 && ranks[3] == 3 && ranks[4] == 2 {
		return true, 5
	}
	for index := 0; index < len(ranks)-1; index++ {
		if ranks[index]-1 != ranks[index+1] {
			return false, 0
		}
	}
	return true, high
}

func compareRanks(a, b handRank) int {
	if a.category < b.category {
		return -1
	}
	if a.category > b.category {
		return 1
	}
	for index := 0; index < len(a.tie); index++ {
		if a.tie[index] < b.tie[index] {
			return -1
		}
		if a.tie[index] > b.tie[index] {
			return 1
		}
	}
	return 0
}

func (p *PokerPotSettler) CompareHands(a, b Hand) (int, error) {
	left, err := evaluateHand(a)
	if err != nil {
		return 0, err
	}
	right, err := evaluateHand(b)
	if err != nil {
		return 0, err
	}
	return compareRanks(left, right), nil
}
