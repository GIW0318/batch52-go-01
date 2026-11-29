package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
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

const (
	maxHandTiles     = 14
	maxMeldCount     = 4
	maxDoraIndicator = 5
	tilesPerSuit     = 9
	honorKinds       = 7
	tileKinds        = 3*tilesPerSuit + honorKinds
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

type meldGroup struct {
	kind string
	tile Tile
}

type groupKind int

const (
	gShuntsu groupKind = iota
	gKoutsu
	gJantou
)

type group struct {
	kind groupKind
	tile Tile
}

type candidate struct {
	groups  []group
	pair    Tile
	han     int
	fu      int
	yaku    []Yaku
	chiitoi bool
}

type snapshotData struct {
	Rule        Rule   `json:"rule"`
	Hand        []Tile `json:"hand"`
	Melds       []Meld `json:"melds"`
	FuritenFlag bool   `json:"furiten"`
	LastDiscard *Tile  `json:"last_discard,omitempty"`
	HasRule     bool   `json:"has_rule"`
}

// MahjongHandScorer judges and scores one Japanese mahjong hand.
type MahjongHandScorer struct {
	mu          sync.Mutex
	rule        Rule
	ruleSet     bool
	hand        []Tile
	melds       []Meld
	furitenFlag bool
	lastDiscard *Tile
}

func suitOrder(suit string) int {
	switch suit {
	case "m":
		return 0
	case "p":
		return 1
	case "s":
		return 2
	case "z":
		return 3
	}
	return -1
}

func suitName(idx int) string {
	return []string{"m", "p", "s", "z"}[idx]
}

func validTile(t Tile) bool {
	order := suitOrder(t.Suit)
	if order < 0 {
		return false
	}
	if t.Suit == "z" {
		return t.Rank >= 1 && t.Rank <= honorKinds
	}
	return t.Rank >= 1 && t.Rank <= tilesPerSuit
}

func tileIndex(t Tile) int {
	return suitOrder(t.Suit)*tilesPerSuit + (t.Rank - 1)
}

func doraNext(t Tile) Tile {
	limit := tilesPerSuit
	if t.Suit == "z" {
		limit = honorKinds
	}
	rank := t.Rank + 1
	if rank > limit {
		rank = 1
	}
	return Tile{Suit: t.Suit, Rank: rank}
}

func sameTile(a, b Tile) bool {
	return a.Suit == b.Suit && a.Rank == b.Rank
}

func countTiles(tiles []Tile) ([tileKinds]int, error) {
	var counts [tileKinds]int
	for _, t := range tiles {
		if !validTile(t) {
			return counts, ErrInvalidTile
		}
		counts[tileIndex(t)]++
	}
	return counts, nil
}

func validRule(rule Rule) bool {
	return rule.PlayerCount == 4 && rule.MinHan >= 1 && rule.MinHan <= 13
}

func validMeld(m Meld) bool {
	switch m.Kind {
	case "chi":
		if len(m.Tiles) != 3 {
			return false
		}
		suit := m.Tiles[0].Suit
		if suit == "z" || suitOrder(suit) < 0 {
			return false
		}
		ranks := []int{m.Tiles[0].Rank, m.Tiles[1].Rank, m.Tiles[2].Rank}
		sort.Ints(ranks)
		if ranks[2]-ranks[0] != 2 || ranks[1]-ranks[0] != 1 {
			return false
		}
		for _, t := range m.Tiles {
			if t.Suit != suit {
				return false
			}
		}
		return true
	case "pon":
		if len(m.Tiles) != 3 {
			return false
		}
		base := m.Tiles[0]
		if !validTile(base) {
			return false
		}
		for _, t := range m.Tiles[1:] {
			if !sameTile(t, base) {
				return false
			}
		}
		return true
	case "kan":
		if len(m.Tiles) != 4 {
			return false
		}
		base := m.Tiles[0]
		if !validTile(base) {
			return false
		}
		for _, t := range m.Tiles[1:] {
			if !sameTile(t, base) {
				return false
			}
		}
		return true
	}
	return false
}

func meldToGroup(m Meld) meldGroup {
	return meldGroup{kind: m.Kind, tile: m.Tiles[0]}
}

func sevenPairsReady(counts [tileKinds]int) bool {
	pairs := 0
	for _, count := range counts {
		if count == 2 {
			pairs++
		} else if count != 0 {
			return false
		}
	}
	return pairs == 7
}

func enumeratePartitions(counts [tileKinds]int) [][]group {
	var results [][]group
	var recurse func(idx int, current []group)
	recurse = func(idx int, current []group) {
		for idx < tileKinds && counts[idx] == 0 {
			idx++
		}
		if idx == tileKinds {
			part := make([]group, len(current))
			copy(part, current)
			results = append(results, part)
			return
		}
		suitIdx := idx / tilesPerSuit
		rank := idx%tilesPerSuit + 1
		if counts[idx] >= 3 {
			counts[idx] -= 3
			recurse(idx, append(current, group{kind: gKoutsu, tile: Tile{Suit: suitName(suitIdx), Rank: rank}}))
			counts[idx] += 3
		}
		if suitIdx < 3 && rank <= 7 && counts[idx+1] > 0 && counts[idx+2] > 0 {
			counts[idx]--
			counts[idx+1]--
			counts[idx+2]--
			recurse(idx, append(current, group{kind: gShuntsu, tile: Tile{Suit: suitName(suitIdx), Rank: rank}}))
			counts[idx]++
			counts[idx+1]++
			counts[idx+2]++
		}
		if counts[idx] >= 2 {
			counts[idx] -= 2
			recurse(idx, append(current, group{kind: gJantou, tile: Tile{Suit: suitName(suitIdx), Rank: rank}}))
			counts[idx] += 2
		}
	}
	recurse(0, nil)
	return results
}

func isYakuhaiTile(t Tile, seatWind, roundWind int) bool {
	if t.Suit != "z" {
		return false
	}
	if t.Rank >= 5 && t.Rank <= 7 {
		return true
	}
	return t.Rank == seatWind || t.Rank == roundWind
}

func isSimple(t Tile) bool {
	return t.Suit != "z" && t.Rank >= 2 && t.Rank <= 8
}

func roundUpHundred(value int) int {
	return ((value + 99) / 100) * 100
}

func basePoints(han, fu int) int {
	switch {
	case han >= 13:
		return 8000
	case han >= 11:
		return 6000
	case han >= 8:
		return 4000
	case han >= 6:
		return 3000
	case han == 5:
		return 2000
	default:
		raw := fu * (1 << (han + 2))
		if raw > 2000 {
			return 2000
		}
		return raw
	}
}

// NewMahjongHandScorer creates an empty scorer.
func NewMahjongHandScorer() *MahjongHandScorer {
	return &MahjongHandScorer{}
}

func (m *MahjongHandScorer) SetRule(rule Rule) error {
	if !validRule(rule) {
		return ErrInvalidRule
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rule = rule
	m.ruleSet = true
	return nil
}

func (m *MahjongHandScorer) Draw(tile Tile) error {
	if !validTile(tile) {
		return ErrInvalidTile
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.hand) >= maxHandTiles {
		return ErrHandFull
	}
	counts, err := countTiles(m.hand)
	if err != nil {
		return err
	}
	if counts[tileIndex(tile)] >= 4 {
		return ErrTileCount
	}
	m.hand = append(m.hand, tile)
	return nil
}

func (m *MahjongHandScorer) Discard(tile Tile) error {
	if !validTile(tile) {
		return ErrInvalidTile
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pos := -1
	for i, held := range m.hand {
		if sameTile(held, tile) {
			pos = i
			break
		}
	}
	if pos < 0 {
		return ErrTileNotHeld
	}
	m.hand = append(m.hand[:pos], m.hand[pos+1:]...)
	discarded := tile
	m.lastDiscard = &discarded
	if len(m.hand) == 13 {
		waits, err := m.waitsLocked()
		if err == nil {
			for _, wait := range waits {
				if sameTile(wait, tile) {
					m.furitenFlag = true
					break
				}
			}
		}
	}
	return nil
}

func (m *MahjongHandScorer) waitsLocked() ([]Tile, error) {
	if len(m.hand) != 13 {
		return nil, ErrHandSize
	}
	counts, err := countTiles(m.hand)
	if err != nil {
		return nil, err
	}
	waitSet := make(map[int]Tile)
	for idx := 0; idx < tileKinds; idx++ {
		if counts[idx] >= 4 {
			continue
		}
		suitIdx := idx / tilesPerSuit
		rank := idx%tilesPerSuit + 1
		candidateTile := Tile{Suit: suitName(suitIdx), Rank: rank}
		trial := counts
		trial[idx]++
		if sevenPairsReady(trial) {
			waitSet[idx] = candidateTile
			continue
		}
		for _, partition := range enumeratePartitions(trial) {
			pairs := 0
			for _, grp := range partition {
				if grp.kind == gJantou {
					pairs++
				}
			}
			if len(partition) == 5 && pairs == 1 {
				waitSet[idx] = candidateTile
				break
			}
		}
	}
	waits := make([]Tile, 0, len(waitSet))
	for _, t := range waitSet {
		waits = append(waits, t)
	}
	sort.Slice(waits, func(i, j int) bool {
		si, sj := suitOrder(waits[i].Suit), suitOrder(waits[j].Suit)
		if si != sj {
			return si < sj
		}
		return waits[i].Rank < waits[j].Rank
	})
	return waits, nil
}

func (m *MahjongHandScorer) Tenpai() ([]Tile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.waitsLocked()
}

func (m *MahjongHandScorer) Furiten() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.furitenFlag
}

func (m *MahjongHandScorer) Reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hand = nil
	m.melds = nil
	m.furitenFlag = false
	m.lastDiscard = nil
	return nil
}

func evaluateStandard(part []group, melds []meldGroup, allTiles []Tile, ctx WinContext, menzen bool) candidate {
	cand := candidate{groups: part}
	pairCount := 0
	ankouCount := 0
	sequenceCount := 0
	allTanyao := true
	suits := make(map[string]bool)
	hasHonors := false

	for _, t := range allTiles {
		if !isSimple(t) {
			allTanyao = false
		}
		if t.Suit == "z" {
			hasHonors = true
		} else {
			suits[t.Suit] = true
		}
	}
	for _, grp := range part {
		switch grp.kind {
		case gJantou:
			pairCount++
			cand.pair = grp.tile
		case gKoutsu:
			ankouCount++
		case gShuntsu:
			sequenceCount++
		}
	}
	if pairCount != 1 {
		return cand
	}

	openKoutsu := 0
	openKan := 0
	yakuhaiGroups := 0
	for _, mg := range melds {
		switch mg.kind {
		case "pon":
			openKoutsu++
			if isYakuhaiTile(mg.tile, ctx.SeatWind, ctx.RoundWind) {
				yakuhaiGroups++
			}
		case "kan":
			openKan++
			if isYakuhaiTile(mg.tile, ctx.SeatWind, ctx.RoundWind) {
				yakuhaiGroups++
			}
		}
	}
	for _, grp := range part {
		if grp.kind == gKoutsu && isYakuhaiTile(grp.tile, ctx.SeatWind, ctx.RoundWind) {
			yakuhaiGroups++
		}
	}

	if menzen && ctx.Riichi {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuRiichi, Han: 1})
	}
	if menzen && ctx.Tsumo {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuTsumo, Han: 1})
	}
	if allTanyao {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuTanyao, Han: 1})
	}
	if menzen {
		seen := make(map[Tile]int)
		for _, grp := range part {
			if grp.kind == gShuntsu {
				seen[grp.tile]++
			}
		}
		for _, count := range seen {
			if count >= 2 {
				cand.yaku = append(cand.yaku, Yaku{Name: YakuIipeikou, Han: 1})
				break
			}
		}
	}
	if yakuhaiGroups > 0 {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuYakuhai, Han: yakuhaiGroups})
	}
	if sequenceCount == 0 {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuToitoi, Han: 2})
	}
	if ankouCount >= 3 {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuSanankou, Han: 2})
	}
	if len(suits) == 1 {
		if hasHonors {
			han := 3
			if !menzen {
				han = 2
			}
			cand.yaku = append(cand.yaku, Yaku{Name: YakuHonitsu, Han: han})
		} else {
			han := 6
			if !menzen {
				han = 5
			}
			cand.yaku = append(cand.yaku, Yaku{Name: YakuChinitsu, Han: han})
		}
	}

	yakuHan := 0
	for _, y := range cand.yaku {
		yakuHan += y.Han
	}

	fu := 20
	if menzen && !ctx.Tsumo {
		fu += 10
	}
	if ctx.Tsumo {
		fu += 2
	}
	fu += 2 * ankouCount
	fu += 2 * openKoutsu
	fu += 8 * openKan
	if isYakuhaiTile(cand.pair, ctx.SeatWind, ctx.RoundWind) {
		fu += 2
	}
	fu = ((fu + 9) / 10) * 10

	cand.han = yakuHan
	cand.fu = fu
	return cand
}

func evaluateChiitoitsu(counts [tileKinds]int, allTiles []Tile, ctx WinContext) candidate {
	cand := candidate{chiitoi: true, fu: 25}
	allTanyao := true
	suits := make(map[string]bool)
	hasHonors := false
	for _, t := range allTiles {
		if !isSimple(t) {
			allTanyao = false
		}
		if t.Suit == "z" {
			hasHonors = true
		} else {
			suits[t.Suit] = true
		}
	}
	if ctx.Riichi {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuRiichi, Han: 1})
	}
	if ctx.Tsumo {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuTsumo, Han: 1})
	}
	if allTanyao {
		cand.yaku = append(cand.yaku, Yaku{Name: YakuTanyao, Han: 1})
	}
	cand.yaku = append(cand.yaku, Yaku{Name: YakuChiitoitsu, Han: 2})
	if len(suits) == 1 {
		if hasHonors {
			han := 3
			cand.yaku = append(cand.yaku, Yaku{Name: YakuHonitsu, Han: han})
		} else {
			han := 6
			cand.yaku = append(cand.yaku, Yaku{Name: YakuChinitsu, Han: han})
		}
	}
	han := 0
	for _, y := range cand.yaku {
		han += y.Han
	}
	cand.han = han
	return cand
}

func betterCandidate(best, challenger candidate) candidate {
	if challenger.han != best.han {
		if challenger.han > best.han {
			return challenger
		}
		return best
	}
	if challenger.fu != best.fu {
		if challenger.fu > best.fu {
			return challenger
		}
		return best
	}
	if len(challenger.yaku) > len(best.yaku) {
		return challenger
	}
	return best
}

func (m *MahjongHandScorer) Win(ctx WinContext) (Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.ruleSet {
		return Result{}, ErrInvalidRule
	}
	if !validTile(ctx.WinningTile) {
		return Result{}, ErrInvalidTile
	}
	if len(ctx.Melds) > maxMeldCount || len(ctx.DoraIndicators) > maxDoraIndicator {
		return Result{}, ErrInvalidResult
	}
	for _, meld := range ctx.Melds {
		if !validMeld(meld) {
			return Result{}, ErrInvalidMeld
		}
	}
	for _, indicator := range ctx.DoraIndicators {
		if !validTile(indicator) {
			return Result{}, ErrInvalidTile
		}
	}
	if len(m.melds) != 0 {
		return Result{}, ErrInvalidMeld
	}

	totalCount := len(m.hand) + 1
	for _, meld := range ctx.Melds {
		totalCount += len(meld.Tiles)
	}
	if totalCount != maxHandTiles {
		return Result{}, ErrHandSize
	}

	fullTiles := make([]Tile, 0, maxHandTiles)
	fullTiles = append(fullTiles, m.hand...)
	fullTiles = append(fullTiles, ctx.WinningTile)
	for _, meld := range ctx.Melds {
		fullTiles = append(fullTiles, meld.Tiles...)
	}
	counts, err := countTiles(fullTiles)
	if err != nil {
		return Result{}, err
	}
	for _, count := range counts {
		if count > 4 {
			return Result{}, ErrTileCount
		}
	}

	if !ctx.Tsumo && m.furitenFlag {
		return Result{}, ErrFuriten
	}

	concealed := make([]Tile, 0, len(m.hand)+1)
	concealed = append(concealed, m.hand...)
	concealed = append(concealed, ctx.WinningTile)
	concealedCounts, err := countTiles(concealed)
	if err != nil {
		return Result{}, err
	}

	menzen := len(ctx.Melds) == 0
	meldGroups := make([]meldGroup, 0, len(ctx.Melds))
	for _, meld := range ctx.Melds {
		meldGroups = append(meldGroups, meldToGroup(meld))
	}

	partitions := enumeratePartitions(concealedCounts)
	best := candidate{han: -1}
	found := false
	for _, part := range partitions {
		pairs := 0
		for _, grp := range part {
			if grp.kind == gJantou {
				pairs++
			}
		}
		expectedGroups := 4 - len(ctx.Melds)
		if len(part) != expectedGroups+1 || pairs != 1 {
			continue
		}
		cand := evaluateStandard(part, meldGroups, fullTiles, ctx, menzen)
		if !found {
			best = cand
			found = true
		} else {
			best = betterCandidate(best, cand)
		}
	}

	if menzen && sevenPairsReady(concealedCounts) {
		cand := evaluateChiitoitsu(concealedCounts, fullTiles, ctx)
		if !found {
			best = cand
			found = true
		} else {
			best = betterCandidate(best, cand)
		}
	}

	if !found {
		return Result{}, ErrInvalidResult
	}

	yakuHan := 0
	for _, y := range best.yaku {
		yakuHan += y.Han
	}
	if yakuHan < m.rule.MinHan {
		return Result{}, ErrNoYaku
	}

	doraCount := 0
	for _, indicator := range ctx.DoraIndicators {
		doraTile := doraNext(indicator)
		doraCount += counts[tileIndex(doraTile)]
	}
	totalHan := yakuHan + doraCount

	return Result{
		Yaku:         append([]Yaku(nil), best.yaku...),
		Han:          totalHan,
		Fu:           best.fu,
		Tsumo:        ctx.Tsumo,
		Dealer:       ctx.SeatWind == ctx.RoundWind,
		WinningTile:  ctx.WinningTile,
		Honba:        ctx.Honba,
		RiichiSticks: ctx.RiichiSticks,
	}, nil
}

func scorePayment(result Result) Payment {
	base := basePoints(result.Han, result.Fu)
	payment := Payment{
		Seat:   0,
		Honba:  result.Honba,
		Sticks: result.RiichiSticks * 1000,
	}
	if result.Tsumo {
		if result.Dealer {
			each := roundUpHundred(base * 2)
			payment.DealerPay = 0
			payment.EachPay = each
			payment.Total = each*3 + result.Honba*300
		} else {
			dealerPay := roundUpHundred(base * 2)
			eachPay := roundUpHundred(base)
			payment.DealerPay = dealerPay
			payment.EachPay = eachPay
			payment.Total = dealerPay + eachPay*2 + result.Honba*300
		}
	} else {
		multiplier := 4
		if result.Dealer {
			multiplier = 6
		}
		ronPay := roundUpHundred(base * multiplier)
		payment.RonPay = ronPay
		payment.Total = ronPay + result.Honba*300
	}
	return payment
}

func (m *MahjongHandScorer) Score(result Result) (Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if result.Han <= 0 || result.Fu <= 0 {
		return Payment{}, ErrInvalidResult
	}
	payment := scorePayment(result)
	return payment, nil
}

func (m *MahjongHandScorer) Explain(result Result) ([]Yaku, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(result.Yaku) == 0 {
		return nil, ErrInvalidResult
	}
	return append([]Yaku(nil), result.Yaku...), nil
}

func (m *MahjongHandScorer) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data := snapshotData{
		Rule:        m.rule,
		Hand:        append([]Tile(nil), m.hand...),
		Melds:       append([]Meld(nil), m.melds...),
		FuritenFlag: m.furitenFlag,
		LastDiscard: m.lastDiscard,
		HasRule:     m.ruleSet,
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return payload, nil
}

func (m *MahjongHandScorer) Restore(payload []byte) error {
	var data snapshotData
	if err := json.Unmarshal(payload, &data); err != nil {
		return ErrBadSnapshot
	}
	if !data.HasRule || !validRule(data.Rule) {
		return ErrBadSnapshot
	}
	if len(data.Hand) > maxHandTiles || len(data.Melds) > maxMeldCount {
		return ErrBadSnapshot
	}
	for _, t := range data.Hand {
		if !validTile(t) {
			return ErrBadSnapshot
		}
	}
	handCounts, err := countTiles(data.Hand)
	if err != nil {
		return ErrBadSnapshot
	}
	for _, count := range handCounts {
		if count > 4 {
			return ErrBadSnapshot
		}
	}
	for _, meld := range data.Melds {
		if !validMeld(meld) {
			return ErrBadSnapshot
		}
	}
	if data.LastDiscard != nil && !validTile(*data.LastDiscard) {
		return ErrBadSnapshot
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.rule = data.Rule
	m.ruleSet = true
	m.hand = append([]Tile(nil), data.Hand...)
	m.melds = append([]Meld(nil), data.Melds...)
	m.furitenFlag = data.FuritenFlag
	if data.LastDiscard != nil {
		tileCopy := *data.LastDiscard
		m.lastDiscard = &tileCopy
	} else {
		m.lastDiscard = nil
	}
	return nil
}

func (m *MahjongHandScorer) Settle(wins []WinSeat, riichiSticks, honba int) ([]Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ordered := append([]WinSeat(nil), wins...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Seat < ordered[j].Seat
	})

	payments := make([]Payment, 0, len(ordered))
	for i, win := range ordered {
		if win.Result.Han <= 0 || win.Result.Fu <= 0 {
			return nil, ErrInvalidResult
		}
		result := win.Result
		result.Honba = honba
		if i == 0 {
			result.RiichiSticks = riichiSticks
		} else {
			result.RiichiSticks = 0
		}
		payment := scorePayment(result)
		payment.Seat = win.Seat
		payment.Total += payment.Sticks
		payments = append(payments, payment)
	}
	return payments, nil
}
