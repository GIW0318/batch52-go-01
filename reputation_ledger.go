package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	ErrInvalidFaction = errors.New("invalid faction id")
	ErrInvalidPlayer  = errors.New("invalid player id")
	ErrInvalidSource  = errors.New("unknown source class")
	ErrInvalidAmount  = errors.New("gain amount must be positive")
	ErrInvalidCap     = errors.New("daily cap must not be negative")
	ErrInvalidRate    = errors.New("conversion rate must be positive")
	ErrInvalidTier    = errors.New("tier thresholds must be strictly ascending")
	ErrDayBackwards   = errors.New("day moved backwards")
	ErrFactionOffline = errors.New("faction is offline")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// SourceClass identifies where a reputation gain came from.
type SourceClass string

const (
	SourceKill    SourceClass = "kill"
	SourceQuest   SourceClass = "quest"
	SourceItem    SourceClass = "item"
	SourceEvent   SourceClass = "event"
	SourceHistory SourceClass = "history"
)

// LedgerConfig bounds the per-faction source buckets.
type LedgerConfig struct {
	MaxSourceBuckets int
}

// GainResult reports how one reported gain was split.
type GainResult struct {
	Applied      int64
	Converted    int64
	Tokens       int64
	Duplicate    bool
	CrossedTiers []int64
}

// BucketView is one visible source bucket.
type BucketView struct {
	Class   SourceClass
	Total   int64
	LastDay int
}

type factionState struct {
	online    bool
	resumeDay int
	caps      map[SourceClass]int64
	rates     map[SourceClass]int64
	decay     []int64
	tiers     []int64
}

type sourceBucket struct {
	total   int64
	lastDay int
	seq     uint64
}

type seenEvent struct {
	class   SourceClass
	eventID string
}

type playerFactionState struct {
	hasDay    bool
	maxDay    int
	capDay    int
	hasCapDay bool
	used      map[SourceClass]int64
	active    map[SourceClass]*sourceBucket
	history   *sourceBucket
	nextSeq   uint64
	highWater int
	decayDay  int
	resumeDay int
	seen      map[seenEvent]struct{}
}

type playerState struct {
	mu       sync.Mutex
	tokens   int64
	factions map[string]*playerFactionState
}

// ReputationLedger keeps faction reputation, source caps and overflow tokens
// for every player.
type ReputationLedger struct {
	cfg LedgerConfig

	mu       sync.RWMutex
	factions map[string]*factionState
	players  map[string]*playerState
	day      atomic.Int64
}

const (
	maxSeenEventsPerPlayerGroup = 1 << 20
	snapshotVersion             = 1
)

func NewReputationLedger(cfg LedgerConfig) *ReputationLedger {
	if cfg.MaxSourceBuckets < 0 {
		cfg.MaxSourceBuckets = 0
	}
	l := &ReputationLedger{
		cfg:      cfg,
		factions: make(map[string]*factionState),
		players:  make(map[string]*playerState),
	}
	return l
}

func isValidSource(class SourceClass) bool {
	switch class {
	case SourceKill, SourceQuest, SourceItem, SourceEvent, SourceHistory:
		return true
	default:
		return false
	}
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func addSaturated(a, b int64) int64 {
	if b <= 0 {
		return a
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	if a > maxInt64-b {
		return maxInt64
	}
	return a + b
}

func (l *ReputationLedger) SetDailyCap(faction string, class SourceClass, limit int64) error {
	if isBlank(faction) {
		return ErrInvalidFaction
	}
	if !isValidSource(class) {
		return ErrInvalidSource
	}
	if limit < 0 {
		return ErrInvalidCap
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.factions[faction]
	if state == nil {
		state = &factionState{
			online: true,
			caps:   make(map[SourceClass]int64),
			rates:  make(map[SourceClass]int64),
		}
		l.factions[faction] = state
	}
	state.caps[class] = limit
	return nil
}

func (l *ReputationLedger) SetConversion(faction string, class SourceClass, rate int64) error {
	if isBlank(faction) {
		return ErrInvalidFaction
	}
	if !isValidSource(class) {
		return ErrInvalidSource
	}
	if rate <= 0 {
		return ErrInvalidRate
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.factions[faction]
	if state == nil {
		return ErrInvalidFaction
	}
	state.rates[class] = rate
	return nil
}

func (l *ReputationLedger) SetDecaySchedule(faction string, steps []int64) error {
	if isBlank(faction) {
		return ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.factions[faction]
	if state == nil {
		return ErrInvalidFaction
	}
	state.decay = append([]int64(nil), steps...)
	return nil
}

func (l *ReputationLedger) SetTiers(faction string, thresholds []int64) error {
	if isBlank(faction) {
		return ErrInvalidFaction
	}
	for i := 1; i < len(thresholds); i++ {
		if thresholds[i] <= thresholds[i-1] {
			return ErrInvalidTier
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.factions[faction]
	if state == nil {
		return ErrInvalidFaction
	}
	state.tiers = append([]int64(nil), thresholds...)
	for _, player := range l.players {
		player.mu.Lock()
		for factionID, pf := range player.factions {
			if factionID != faction {
				continue
			}
			reached := reachedTiers(state.tiers, pf.balance())
			if reached > pf.highWater {
				pf.highWater = reached
			}
			if pf.highWater > len(state.tiers) {
				pf.highWater = len(state.tiers)
			}
		}
		player.mu.Unlock()
	}
	return nil
}

func (l *ReputationLedger) AddGain(playerID, faction string, class SourceClass, amount int64, eventID string, day int) (GainResult, error) {
	if isBlank(playerID) {
		return GainResult{}, ErrInvalidPlayer
	}
	if isBlank(faction) {
		return GainResult{}, ErrInvalidFaction
	}
	if !isValidSource(class) {
		return GainResult{}, ErrInvalidSource
	}
	if amount <= 0 {
		return GainResult{}, ErrInvalidAmount
	}

	for {
		l.mu.RLock()
		factionState := l.factions[faction]
		if factionState == nil {
			l.mu.RUnlock()
			return GainResult{}, ErrInvalidFaction
		}
		if !factionState.online {
			l.mu.RUnlock()
			return GainResult{}, ErrFactionOffline
		}
		player := l.players[playerID]
		if player == nil {
			l.mu.RUnlock()
			l.mu.Lock()
			if l.players[playerID] == nil {
				l.players[playerID] = &playerState{factions: make(map[string]*playerFactionState)}
			}
			l.mu.Unlock()
			continue
		}

		player.mu.Lock()
		result, err := l.addGainLocked(player, factionState, faction, class, amount, eventID, day)
		player.mu.Unlock()
		l.mu.RUnlock()
		return result, err
	}
}

func (l *ReputationLedger) addGainLocked(player *playerState, factionState *factionState, faction string, class SourceClass, amount int64, eventID string, day int) (GainResult, error) {
	pf := player.factions[faction]
	if pf == nil {
		pf = &playerFactionState{
			active:    make(map[SourceClass]*sourceBucket),
			used:      make(map[SourceClass]int64),
			seen:      make(map[seenEvent]struct{}),
			resumeDay: factionState.resumeDay,
		}
		pf.highWater = reachedTiers(factionState.tiers, 0)
		player.factions[faction] = pf
	}

	if pf.hasDay && day < pf.maxDay {
		return GainResult{}, ErrDayBackwards
	}
	l.advanceDay(day)
	if !pf.hasDay || day > pf.maxDay {
		pf.maxDay = day
		pf.hasDay = true
	}

	key := seenEvent{class: class, eventID: eventID}
	if _, ok := pf.seen[key]; ok {
		return GainResult{Duplicate: true}, nil
	}

	if !pf.hasCapDay || pf.capDay != day {
		pf.capDay = day
		pf.hasCapDay = true
		pf.used = make(map[SourceClass]int64)
	}

	limit := factionState.caps[class]
	used := pf.used[class]
	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}
	applied := amount
	if applied > remaining {
		applied = remaining
	}
	converted := amount - applied
	pf.used[class] = addSaturated(used, applied)

	tokens := int64(0)
	if rate := factionState.rates[class]; rate > 0 {
		tokens = converted / rate
	}

	preBalance := pf.balance()
	if applied > 0 {
		pf.addToBucket(class, applied, day, l.cfg.MaxSourceBuckets)
	}
	postBalance := pf.balance()
	crossed := crossedTiers(factionState.tiers, preBalance, postBalance)
	if reached := reachedTiers(factionState.tiers, postBalance); reached > pf.highWater {
		pf.highWater = reached
	}
	if tokens > 0 {
		player.tokens = addSaturated(player.tokens, tokens)
	}
	if len(pf.seen) < maxSeenEventsPerPlayerGroup {
		pf.seen[key] = struct{}{}
	}

	return GainResult{
		Applied:      applied,
		Converted:    converted,
		Tokens:       tokens,
		CrossedTiers: crossed,
	}, nil
}

func (pf *playerFactionState) addToBucket(class SourceClass, amount int64, day, maxBuckets int) {
	if class == SourceHistory || maxBuckets <= 0 {
		if pf.history == nil {
			pf.history = &sourceBucket{}
		}
		pf.history.total = addSaturated(pf.history.total, amount)
		if pf.history.seq == 0 || day > pf.history.lastDay {
			pf.history.lastDay = day
		}
		pf.nextSeq++
		pf.history.seq = pf.nextSeq
		return
	}

	if bucket := pf.active[class]; bucket != nil {
		bucket.total = addSaturated(bucket.total, amount)
		bucket.lastDay = day
		pf.nextSeq++
		bucket.seq = pf.nextSeq
		return
	}

	for len(pf.active) >= maxBuckets {
		pf.mergeOldest()
	}
	pf.nextSeq++
	pf.active[class] = &sourceBucket{
		total:   amount,
		lastDay: day,
		seq:     pf.nextSeq,
	}
}

func (pf *playerFactionState) mergeOldest() {
	var (
		oldestClass SourceClass
		oldest      *sourceBucket
		found       bool
	)
	for class, bucket := range pf.active {
		if !found || bucket.lastDay < oldest.lastDay ||
			(bucket.lastDay == oldest.lastDay && bucket.seq < oldest.seq) {
			oldestClass = class
			oldest = bucket
			found = true
		}
	}
	if !found {
		return
	}
	delete(pf.active, oldestClass)
	if pf.history == nil {
		pf.history = &sourceBucket{}
	}
	pf.history.total = addSaturated(pf.history.total, oldest.total)
	if oldest.lastDay > pf.history.lastDay {
		pf.history.lastDay = oldest.lastDay
	}
	pf.nextSeq++
	pf.history.seq = pf.nextSeq
}

func (pf *playerFactionState) balance() int64 {
	var total int64
	for _, bucket := range pf.active {
		total = addSaturated(total, bucket.total)
	}
	if pf.history != nil {
		total = addSaturated(total, pf.history.total)
	}
	return total
}

func reachedTiers(thresholds []int64, balance int64) int {
	count := 0
	for _, threshold := range thresholds {
		if balance < threshold {
			break
		}
		count++
	}
	return count
}

func crossedTiers(thresholds []int64, before, after int64) []int64 {
	var crossed []int64
	for _, threshold := range thresholds {
		if before < threshold && threshold <= after {
			crossed = append(crossed, threshold)
		}
	}
	return crossed
}

func (l *ReputationLedger) advanceDay(day int) {
	for {
		current := l.day.Load()
		if int64(day) <= current {
			return
		}
		if l.day.CompareAndSwap(current, int64(day)) {
			return
		}
	}
}

func (l *ReputationLedger) Balance(playerID, faction string) int64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	player := l.players[playerID]
	if player == nil {
		return 0
	}
	player.mu.Lock()
	defer player.mu.Unlock()
	pf := player.factions[faction]
	if pf == nil {
		return 0
	}
	return pf.balance()
}

func (l *ReputationLedger) TokenBalance(playerID string) int64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	player := l.players[playerID]
	if player == nil {
		return 0
	}
	player.mu.Lock()
	defer player.mu.Unlock()
	return player.tokens
}

func (l *ReputationLedger) TierOf(playerID, faction string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	player := l.players[playerID]
	if player == nil {
		return 0
	}
	player.mu.Lock()
	defer player.mu.Unlock()
	pf := player.factions[faction]
	if pf == nil {
		return 0
	}
	return pf.highWater
}

func (l *ReputationLedger) Buckets(playerID, faction string) []BucketView {
	l.mu.RLock()
	defer l.mu.RUnlock()
	player := l.players[playerID]
	if player == nil {
		return nil
	}
	player.mu.Lock()
	defer player.mu.Unlock()
	pf := player.factions[faction]
	if pf == nil {
		return nil
	}

	classes := make([]SourceClass, 0, len(pf.active))
	for class := range pf.active {
		classes = append(classes, class)
	}
	sort.Slice(classes, func(i, j int) bool { return classes[i] < classes[j] })
	views := make([]BucketView, 0, len(classes)+1)
	for _, class := range classes {
		bucket := pf.active[class]
		views = append(views, BucketView{Class: class, Total: bucket.total, LastDay: bucket.lastDay})
	}
	if pf.history != nil {
		views = append(views, BucketView{Class: SourceHistory, Total: pf.history.total, LastDay: pf.history.lastDay})
	}
	return views
}

func (l *ReputationLedger) ApplyDecay(day int) int {
	l.mu.RLock()
	defer l.mu.RUnlock()

	var total int64
	for _, player := range l.players {
		player.mu.Lock()
		for factionID, pf := range player.factions {
			factionState := l.factions[factionID]
			if factionState == nil || !factionState.online {
				continue
			}
			if day <= pf.decayDay {
				continue
			}
			fromDay := pf.decayDay + 1
			for _, bucket := range pf.active {
				total = addSaturated(total, applyBucketDecay(bucket, factionState.decay, fromDay, day, pf.resumeDay))
			}
			if pf.history != nil {
				total = addSaturated(total, applyBucketDecay(pf.history, factionState.decay, fromDay, day, pf.resumeDay))
			}
			pf.decayDay = day
		}
		player.mu.Unlock()
	}
	l.advanceDay(day)
	return int(total)
}

func applyBucketDecay(bucket *sourceBucket, steps []int64, fromDay, toDay, resumeDay int) int64 {
	if bucket == nil || bucket.total <= 0 || len(steps) == 0 || toDay < fromDay {
		return 0
	}
	baseDay := bucket.lastDay
	if resumeDay > baseDay {
		baseDay = resumeDay
	}
	startDay := fromDay
	if baseDay+1 > startDay {
		startDay = baseDay + 1
	}
	if startDay > toDay {
		return 0
	}

	idleStart := int64(startDay) - int64(baseDay)
	idleEnd := int64(toDay) - int64(baseDay)
	if idleStart < 1 {
		idleStart = 1
	}
	if idleEnd < idleStart {
		return 0
	}

	indexStart := idleStart - 1
	indexEnd := idleEnd - 1
	lastIndex := int64(len(steps) - 1)
	cut := int64(0)
	limitIndex := indexEnd
	if limitIndex > lastIndex {
		limitIndex = lastIndex
	}
	for index := indexStart; index <= limitIndex; index++ {
		step := steps[int(index)]
		if step <= 0 {
			continue
		}
		if cut >= bucket.total {
			break
		}
		if step >= bucket.total-cut {
			cut = bucket.total
			break
		}
		cut += step
	}

	if cut < bucket.total && indexEnd > lastIndex {
		step := steps[len(steps)-1]
		if step > 0 {
			remainingDays := indexEnd - lastIndex
			remaining := bucket.total - cut
			if remainingDays > remaining/step {
				cut = bucket.total
			} else {
				cut += remainingDays * step
			}
		}
	}
	if cut > bucket.total {
		cut = bucket.total
	}
	bucket.total -= cut
	return cut
}

func (l *ReputationLedger) Rollover(day int) error {
	for {
		current := l.day.Load()
		if int64(day) < current {
			return ErrDayBackwards
		}
		if int64(day) == current {
			return nil
		}
		if l.day.CompareAndSwap(current, int64(day)) {
			return nil
		}
	}
}

func (l *ReputationLedger) SetFactionOnline(faction string, online bool) error {
	if isBlank(faction) {
		return ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	factionState := l.factions[faction]
	if factionState == nil {
		return ErrInvalidFaction
	}
	if factionState.online == online {
		return nil
	}
	factionState.online = online
	if !online {
		return nil
	}

	day := int(l.day.Load())
	if day < 0 {
		day = 0
	}
	factionState.resumeDay = day
	for _, player := range l.players {
		player.mu.Lock()
		pf := player.factions[faction]
		if pf != nil {
			if day > pf.decayDay {
				pf.decayDay = day
			}
			if day > pf.resumeDay {
				pf.resumeDay = day
			}
		}
		player.mu.Unlock()
	}
	return nil
}

type ledgerSnapshot struct {
	Version          int               `json:"version"`
	MaxSourceBuckets int               `json:"max_source_buckets"`
	Day              int64             `json:"day"`
	Factions         []factionSnapshot `json:"factions"`
	Players          []playerSnapshot  `json:"players"`
}

type factionSnapshot struct {
	ID        string                `json:"id"`
	Online    bool                  `json:"online"`
	ResumeDay int                   `json:"resume_day"`
	Caps      map[SourceClass]int64 `json:"caps,omitempty"`
	Rates     map[SourceClass]int64 `json:"rates,omitempty"`
	Decay     []int64               `json:"decay,omitempty"`
	Tiers     []int64               `json:"tiers,omitempty"`
}

type playerSnapshot struct {
	ID       string                  `json:"id"`
	Tokens   int64                   `json:"tokens"`
	Factions []playerFactionSnapshot `json:"factions"`
}

type playerFactionSnapshot struct {
	Faction   string                 `json:"faction"`
	HasDay    bool                   `json:"has_day"`
	MaxDay    int                    `json:"max_day"`
	CapDay    int                    `json:"cap_day"`
	HasCapDay bool                   `json:"has_cap_day"`
	Used      map[SourceClass]int64  `json:"used,omitempty"`
	NextSeq   uint64                 `json:"next_seq"`
	HighWater int                    `json:"high_water"`
	DecayDay  int                    `json:"decay_day"`
	ResumeDay int                    `json:"resume_day"`
	Active    []activeBucketSnapshot `json:"active,omitempty"`
	History   *bucketSnapshot        `json:"history,omitempty"`
	Seen      []seenSnapshot         `json:"seen,omitempty"`
}

type activeBucketSnapshot struct {
	Class   SourceClass `json:"class"`
	Total   int64       `json:"total"`
	LastDay int         `json:"last_day"`
	Seq     uint64      `json:"seq"`
}

type bucketSnapshot struct {
	Total   int64  `json:"total"`
	LastDay int    `json:"last_day"`
	Seq     uint64 `json:"seq"`
}

type seenSnapshot struct {
	Class   SourceClass `json:"class"`
	EventID string      `json:"event_id"`
}

func (l *ReputationLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := ledgerSnapshot{
		Version:          snapshotVersion,
		MaxSourceBuckets: l.cfg.MaxSourceBuckets,
		Day:              l.day.Load(),
		Factions:         make([]factionSnapshot, 0, len(l.factions)),
		Players:          make([]playerSnapshot, 0, len(l.players)),
	}
	factionIDs := make([]string, 0, len(l.factions))
	for faction := range l.factions {
		factionIDs = append(factionIDs, faction)
	}
	sort.Strings(factionIDs)
	for _, faction := range factionIDs {
		state := l.factions[faction]
		fs := factionSnapshot{
			ID:        faction,
			Online:    state.online,
			ResumeDay: state.resumeDay,
			Caps:      make(map[SourceClass]int64, len(state.caps)),
			Rates:     make(map[SourceClass]int64, len(state.rates)),
			Decay:     append([]int64(nil), state.decay...),
			Tiers:     append([]int64(nil), state.tiers...),
		}
		for class, cap := range state.caps {
			fs.Caps[class] = cap
		}
		for class, rate := range state.rates {
			fs.Rates[class] = rate
		}
		snap.Factions = append(snap.Factions, fs)
	}

	playerIDs := make([]string, 0, len(l.players))
	for playerID := range l.players {
		playerIDs = append(playerIDs, playerID)
	}
	sort.Strings(playerIDs)
	for _, playerID := range playerIDs {
		player := l.players[playerID]
		player.mu.Lock()
		ps := playerSnapshot{
			ID:       playerID,
			Tokens:   player.tokens,
			Factions: make([]playerFactionSnapshot, 0, len(player.factions)),
		}
		factions := make([]string, 0, len(player.factions))
		for faction := range player.factions {
			factions = append(factions, faction)
		}
		sort.Strings(factions)
		for _, faction := range factions {
			pf := player.factions[faction]
			fs := playerFactionSnapshot{
				Faction:   faction,
				HasDay:    pf.hasDay,
				MaxDay:    pf.maxDay,
				CapDay:    pf.capDay,
				HasCapDay: pf.hasCapDay,
				Used:      make(map[SourceClass]int64, len(pf.used)),
				NextSeq:   pf.nextSeq,
				HighWater: pf.highWater,
				DecayDay:  pf.decayDay,
				ResumeDay: pf.resumeDay,
				Active:    make([]activeBucketSnapshot, 0, len(pf.active)),
				Seen:      make([]seenSnapshot, 0, len(pf.seen)),
			}
			for class, used := range pf.used {
				fs.Used[class] = used
			}
			classes := make([]SourceClass, 0, len(pf.active))
			for class := range pf.active {
				classes = append(classes, class)
			}
			sort.Slice(classes, func(i, j int) bool { return classes[i] < classes[j] })
			for _, class := range classes {
				bucket := pf.active[class]
				fs.Active = append(fs.Active, activeBucketSnapshot{
					Class:   class,
					Total:   bucket.total,
					LastDay: bucket.lastDay,
					Seq:     bucket.seq,
				})
			}
			if pf.history != nil {
				fs.History = &bucketSnapshot{
					Total:   pf.history.total,
					LastDay: pf.history.lastDay,
					Seq:     pf.history.seq,
				}
			}
			seen := make([]seenSnapshot, 0, len(pf.seen))
			for event := range pf.seen {
				seen = append(seen, seenSnapshot{Class: event.class, EventID: event.eventID})
			}
			sort.Slice(seen, func(i, j int) bool {
				if seen[i].Class != seen[j].Class {
					return seen[i].Class < seen[j].Class
				}
				return seen[i].EventID < seen[j].EventID
			})
			fs.Seen = seen
			ps.Factions = append(ps.Factions, fs)
		}
		player.mu.Unlock()
		snap.Players = append(snap.Players, ps)
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (l *ReputationLedger) Restore(data []byte) error {
	var snap ledgerSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	maxBuckets := snap.MaxSourceBuckets
	if maxBuckets < 0 {
		return ErrBadSnapshot
	}

	factions := make(map[string]*factionState, len(snap.Factions))
	for _, fs := range snap.Factions {
		if isBlank(fs.ID) || factions[fs.ID] != nil {
			return ErrBadSnapshot
		}
		state := &factionState{
			online:    fs.Online,
			resumeDay: fs.ResumeDay,
			caps:      make(map[SourceClass]int64, len(fs.Caps)),
			rates:     make(map[SourceClass]int64, len(fs.Rates)),
			decay:     append([]int64(nil), fs.Decay...),
			tiers:     append([]int64(nil), fs.Tiers...),
		}
		for i := 1; i < len(state.tiers); i++ {
			if state.tiers[i] <= state.tiers[i-1] {
				return ErrBadSnapshot
			}
		}
		for class, cap := range fs.Caps {
			if !isValidSource(class) || cap < 0 {
				return ErrBadSnapshot
			}
			state.caps[class] = cap
		}
		for class, rate := range fs.Rates {
			if !isValidSource(class) || rate <= 0 {
				return ErrBadSnapshot
			}
			state.rates[class] = rate
		}
		factions[fs.ID] = state
	}

	players := make(map[string]*playerState, len(snap.Players))
	for _, ps := range snap.Players {
		if isBlank(ps.ID) || players[ps.ID] != nil || ps.Tokens < 0 {
			return ErrBadSnapshot
		}
		player := &playerState{
			tokens:   ps.Tokens,
			factions: make(map[string]*playerFactionState, len(ps.Factions)),
		}
		for _, fs := range ps.Factions {
			if fs.Faction == "" || player.factions[fs.Faction] != nil || factions[fs.Faction] == nil {
				return ErrBadSnapshot
			}
			pf := &playerFactionState{
				hasDay:    fs.HasDay,
				maxDay:    fs.MaxDay,
				capDay:    fs.CapDay,
				hasCapDay: fs.HasCapDay,
				used:      make(map[SourceClass]int64, len(fs.Used)),
				active:    make(map[SourceClass]*sourceBucket, len(fs.Active)),
				nextSeq:   fs.NextSeq,
				highWater: fs.HighWater,
				decayDay:  fs.DecayDay,
				resumeDay: fs.ResumeDay,
				seen:      make(map[seenEvent]struct{}, len(fs.Seen)),
			}
			if pf.highWater < 0 || pf.highWater > len(factions[fs.Faction].tiers) {
				return ErrBadSnapshot
			}
			for class, used := range fs.Used {
				if !isValidSource(class) || used < 0 {
					return ErrBadSnapshot
				}
				pf.used[class] = used
			}
			for _, bucket := range fs.Active {
				if bucket.Class == SourceHistory || !isValidSource(bucket.Class) || bucket.Total < 0 || pf.active[bucket.Class] != nil {
					return ErrBadSnapshot
				}
				pf.active[bucket.Class] = &sourceBucket{total: bucket.Total, lastDay: bucket.LastDay, seq: bucket.Seq}
			}
			if len(pf.active) > maxBuckets {
				return ErrBadSnapshot
			}
			if fs.History != nil {
				if fs.History.Total < 0 {
					return ErrBadSnapshot
				}
				pf.history = &sourceBucket{total: fs.History.Total, lastDay: fs.History.LastDay, seq: fs.History.Seq}
			}
			for _, seen := range fs.Seen {
				if !isValidSource(seen.Class) {
					return ErrBadSnapshot
				}
				key := seenEvent{class: seen.Class, eventID: seen.EventID}
				if len(pf.seen) < maxSeenEventsPerPlayerGroup {
					pf.seen[key] = struct{}{}
				}
			}
			player.factions[fs.Faction] = pf
		}
		players[ps.ID] = player
	}

	l.mu.Lock()
	l.cfg.MaxSourceBuckets = maxBuckets
	l.factions = factions
	l.players = players
	l.day.Store(snap.Day)
	l.mu.Unlock()
	return nil
}
