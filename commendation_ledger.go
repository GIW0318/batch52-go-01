package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	ErrSelfCommend     = errors.New("self commendation is not allowed")
	ErrMutualCommend   = errors.New("mutual commendation is not allowed")
	ErrCommendLimit    = errors.New("commendation given limit reached")
	ErrMatchSealed     = errors.New("match already sealed")
	ErrCommendNotFound = errors.New("commendation record not found")
	ErrMatchExists     = errors.New("match already opened")
	ErrMatchNotFound   = errors.New("match not found")
	ErrNotParticipant  = errors.New("player is not part of the match")
	ErrInvalidPlayers  = errors.New("invalid player list")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// LedgerConfig bounds one ledger instance.
type LedgerConfig struct {
	PerMatchGivenLimit int
	DailyReceivedLimit int
	CooldownWindow     time.Duration
	DecayPeriod        time.Duration
	DecayNumerator     int
	DecayDenominator   int
	LevelThresholds    []int
	BlockDeductPercent int
}

// CommendResult reports one commendation attempt.
type CommendResult struct {
	Counted    bool
	Duplicate  bool
	ThankValue int
	Level      int
	NewLevels  []int
}

// RevokeResult reports one revocation attempt.
type RevokeResult struct {
	Revoked bool
	Score   int
}

// PlayerStats is one player's public counters.
type PlayerStats struct {
	Score         int
	Level         int
	ReceivedToday int
	Credited      int
	ThankValue    int
}

type commendRecord struct {
	matchID   string
	from      string
	to        string
	at        time.Time
	counted   bool
	thank     int
	revoked   bool
	insertSeq uint64
}

type dayStat struct {
	received int
	thanked  int
}

type playerState struct {
	score      int
	peak       int
	credited   int
	thankValue int
	days       map[string]*dayStat
}

type matchState struct {
	id      string
	players map[string]struct{}
	sealed  bool
	given   map[string]int
	records []*commendRecord
}

// CommendationLedger records post-match commendations.
type CommendationLedger struct {
	mu sync.Mutex

	cfg LedgerConfig

	matches map[string]*matchState
	players map[string]*playerState

	decayStarted bool
	decayCursor  time.Time

	clock    time.Time
	hasClock bool

	nextSeq uint64
}

func NewCommendationLedger(cfg LedgerConfig) *CommendationLedger {
	cfg.LevelThresholds = append([]int(nil), cfg.LevelThresholds...)
	sort.Ints(cfg.LevelThresholds)
	return &CommendationLedger{
		cfg:     cfg,
		matches: make(map[string]*matchState),
		players: make(map[string]*playerState),
	}
}

func (l *CommendationLedger) OpenMatch(matchID string, players []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.matches[matchID]; exists {
		return ErrMatchExists
	}
	if len(players) == 0 {
		return ErrInvalidPlayers
	}

	m := &matchState{
		id:      matchID,
		players: make(map[string]struct{}, len(players)),
		given:   make(map[string]int),
	}
	for _, playerID := range players {
		if playerID == "" {
			return ErrInvalidPlayers
		}
		if _, exists := m.players[playerID]; exists {
			return ErrInvalidPlayers
		}
		m.players[playerID] = struct{}{}
	}
	l.matches[matchID] = m
	return nil
}

func (l *CommendationLedger) CloseMatch(matchID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	m, ok := l.matches[matchID]
	if !ok {
		return ErrMatchNotFound
	}
	m.sealed = true
	return nil
}

func (l *CommendationLedger) Commend(matchID, from, to string, at time.Time) (CommendResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.observeTime(at)

	m, ok := l.matches[matchID]
	if !ok {
		return CommendResult{}, ErrMatchNotFound
	}
	if from == to {
		return CommendResult{}, ErrSelfCommend
	}
	if _, ok := m.players[from]; !ok {
		return CommendResult{}, ErrNotParticipant
	}
	if _, ok := m.players[to]; !ok {
		return CommendResult{}, ErrNotParticipant
	}
	if m.sealed {
		return CommendResult{}, ErrMatchSealed
	}

	if previous := l.latestPairRecord(from, to); previous != nil {
		insideCooldown := at.Sub(previous.at) < l.cfg.CooldownWindow
		sameDayOtherMatch := previous.matchID != matchID && dayKey(previous.at) == dayKey(at)
		if insideCooldown || sameDayOtherMatch {
			return CommendResult{
				Duplicate: true,
				Level:     l.levelOf(to),
			}, nil
		}
	}

	if m.given[from] >= l.cfg.PerMatchGivenLimit {
		return CommendResult{}, ErrCommendLimit
	}

	for _, record := range m.records {
		if !record.revoked && record.from == to && record.to == from {
			return CommendResult{}, ErrMutualCommend
		}
	}

	recipient := l.ensurePlayer(to)
	day := recipient.day(dayKey(at))
	result := CommendResult{Level: l.levelForScore(recipient.peak)}

	record := &commendRecord{
		matchID:   matchID,
		from:      from,
		to:        to,
		at:        at,
		insertSeq: l.nextSeq,
	}
	l.nextSeq++

	if day.received < l.cfg.DailyReceivedLimit {
		oldLevel := l.levelForScore(recipient.peak)
		recipient.score++
		recipient.credited++
		day.received++
		if recipient.score > recipient.peak {
			recipient.peak = recipient.score
		}
		newLevel := l.levelForScore(recipient.peak)
		result.Counted = true
		result.Level = newLevel
		result.NewLevels = levelsBetween(oldLevel, newLevel)
		record.counted = true
	} else {
		recipient.thankValue++
		day.thanked++
		record.thank = 1
		result.ThankValue = 1
	}

	m.records = append(m.records, record)
	m.given[from]++
	return result, nil
}

func (l *CommendationLedger) Revoke(matchID, from, to string) (RevokeResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	m, ok := l.matches[matchID]
	if !ok {
		return RevokeResult{}, ErrMatchNotFound
	}
	if m.sealed {
		return RevokeResult{}, ErrMatchSealed
	}

	record := latestRecord(m.records, from, to)
	if record == nil {
		return RevokeResult{}, ErrCommendNotFound
	}

	l.rollback(m, record)

	// A mutual pair should never be committed, but accepting a restored or
	// legacy state means a revocation must also remove the opposite record.
	if opposite := latestRecord(m.records, to, from); opposite != nil {
		l.rollback(m, opposite)
	}

	score := 0
	if player := l.players[to]; player != nil {
		score = player.score
	}
	return RevokeResult{Revoked: true, Score: score}, nil
}

func (l *CommendationLedger) Score(playerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	if player := l.players[playerID]; player != nil {
		return player.score
	}
	return 0
}

func (l *CommendationLedger) Level(playerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.levelOf(playerID)
}

func (l *CommendationLedger) Tick(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.observeTime(now)
	if !l.decayStarted {
		l.decayStarted = true
		l.decayCursor = now
		return 0
	}

	if l.cfg.DecayPeriod <= 0 || now.Sub(l.decayCursor) < l.cfg.DecayPeriod {
		return 0
	}

	l.decayCursor = now
	if l.cfg.DecayNumerator <= 0 || l.cfg.DecayDenominator <= 0 {
		return 0
	}

	decayed := 0
	for _, player := range l.players {
		if player.score <= 0 {
			continue
		}
		deduction := int((int64(player.score) * int64(l.cfg.DecayNumerator)) / int64(l.cfg.DecayDenominator))
		if deduction <= 0 {
			continue
		}
		if deduction > player.score {
			deduction = player.score
		}
		player.score -= deduction
		decayed++
	}
	return decayed
}

func (l *CommendationLedger) Block(playerID string, at time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.observeTime(at)
	player := l.players[playerID]
	if player == nil || player.score <= 0 || l.cfg.BlockDeductPercent <= 0 {
		return 0
	}

	deduction := (player.score * l.cfg.BlockDeductPercent) / 100
	if deduction > player.score {
		deduction = player.score
	}
	player.score -= deduction
	return deduction
}

func (l *CommendationLedger) Stats(playerID string) PlayerStats {
	l.mu.Lock()
	defer l.mu.Unlock()

	player := l.players[playerID]
	if player == nil {
		return PlayerStats{}
	}

	receivedToday := 0
	if l.hasClock {
		if day := player.days[dayKey(l.clock)]; day != nil {
			receivedToday = day.received
		}
	}
	return PlayerStats{
		Score:         player.score,
		Level:         l.levelForScore(player.peak),
		ReceivedToday: receivedToday,
		Credited:      player.credited,
		ThankValue:    player.thankValue,
	}
}

func (l *CommendationLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	data := snapshotData{
		Version:      snapshotVersion,
		DecayStarted: l.decayStarted,
		DecayCursor:  l.decayCursor,
		Clock:        l.clock,
		HasClock:     l.hasClock,
		NextSeq:      l.nextSeq,
	}

	matchIDs := make([]string, 0, len(l.matches))
	for matchID := range l.matches {
		matchIDs = append(matchIDs, matchID)
	}
	sort.Strings(matchIDs)
	for _, matchID := range matchIDs {
		m := l.matches[matchID]
		sm := snapshotMatch{
			ID:      m.id,
			Sealed:  m.sealed,
			Players: make([]string, 0, len(m.players)),
			Given:   make(map[string]int, len(m.given)),
			Records: make([]snapshotRecord, 0, len(m.records)),
		}
		for playerID := range m.players {
			sm.Players = append(sm.Players, playerID)
		}
		sort.Strings(sm.Players)
		for playerID, count := range m.given {
			sm.Given[playerID] = count
		}
		for _, record := range m.records {
			sm.Records = append(sm.Records, snapshotRecord{
				From:       record.from,
				To:         record.to,
				At:         record.at,
				Counted:    record.counted,
				ThankValue: record.thank,
				Revoked:    record.revoked,
				InsertSeq:  record.insertSeq,
			})
		}
		data.Matches = append(data.Matches, sm)
	}

	playerIDs := make([]string, 0, len(l.players))
	for playerID := range l.players {
		playerIDs = append(playerIDs, playerID)
	}
	sort.Strings(playerIDs)
	for _, playerID := range playerIDs {
		player := l.players[playerID]
		sp := snapshotPlayer{
			ID:         playerID,
			Score:      player.score,
			Peak:       player.peak,
			Credited:   player.credited,
			ThankValue: player.thankValue,
			Days:       make(map[string]snapshotDay, len(player.days)),
		}
		for day, stat := range player.days {
			sp.Days[day] = snapshotDay{Received: stat.received, ThankValue: stat.thanked}
		}
		data.Players = append(data.Players, sp)
	}

	return json.Marshal(data)
}

func (l *CommendationLedger) Restore(data []byte) error {
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	matches := make(map[string]*matchState, len(snapshot.Matches))
	for _, sm := range snapshot.Matches {
		if sm.ID == "" {
			return fmt.Errorf("%w: empty match id", ErrBadSnapshot)
		}
		if _, exists := matches[sm.ID]; exists {
			return fmt.Errorf("%w: duplicate match id", ErrBadSnapshot)
		}
		if len(sm.Players) == 0 {
			return fmt.Errorf("%w: match has no players", ErrBadSnapshot)
		}
		m := &matchState{
			id:      sm.ID,
			players: make(map[string]struct{}, len(sm.Players)),
			sealed:  sm.Sealed,
			given:   make(map[string]int),
			records: make([]*commendRecord, 0, len(sm.Records)),
		}
		for _, playerID := range sm.Players {
			if playerID == "" {
				return fmt.Errorf("%w: empty player id", ErrBadSnapshot)
			}
			if _, exists := m.players[playerID]; exists {
				return fmt.Errorf("%w: duplicate player id", ErrBadSnapshot)
			}
			m.players[playerID] = struct{}{}
		}
		for _, sr := range sm.Records {
			if _, ok := m.players[sr.From]; !ok {
				return fmt.Errorf("%w: record sender is not a participant", ErrBadSnapshot)
			}
			if _, ok := m.players[sr.To]; !ok {
				return fmt.Errorf("%w: record recipient is not a participant", ErrBadSnapshot)
			}
			if sr.From == sr.To {
				return fmt.Errorf("%w: self commendation record", ErrBadSnapshot)
			}
			if sr.Counted && sr.ThankValue != 0 || !sr.Counted && sr.ThankValue < 0 {
				return fmt.Errorf("%w: invalid record effect", ErrBadSnapshot)
			}
			record := &commendRecord{
				matchID:   sm.ID,
				from:      sr.From,
				to:        sr.To,
				at:        sr.At,
				counted:   sr.Counted,
				thank:     sr.ThankValue,
				revoked:   sr.Revoked,
				insertSeq: sr.InsertSeq,
			}
			m.records = append(m.records, record)
			if !record.revoked {
				m.given[record.from]++
			}
		}
		matches[sm.ID] = m
	}

	players := make(map[string]*playerState, len(snapshot.Players))
	for _, sp := range snapshot.Players {
		if sp.ID == "" {
			return fmt.Errorf("%w: empty player id", ErrBadSnapshot)
		}
		if _, exists := players[sp.ID]; exists {
			return fmt.Errorf("%w: duplicate player id", ErrBadSnapshot)
		}
		if sp.Score < 0 || sp.Credited < 0 || sp.ThankValue < 0 || sp.Peak < sp.Score {
			return fmt.Errorf("%w: invalid player counters", ErrBadSnapshot)
		}
		player := &playerState{
			score:      sp.Score,
			peak:       sp.Peak,
			credited:   sp.Credited,
			thankValue: sp.ThankValue,
			days:       make(map[string]*dayStat, len(sp.Days)),
		}
		for day, stat := range sp.Days {
			if day == "" || stat.Received < 0 || stat.ThankValue < 0 {
				return fmt.Errorf("%w: invalid daily counters", ErrBadSnapshot)
			}
			player.days[day] = &dayStat{received: stat.Received, thanked: stat.ThankValue}
		}
		players[sp.ID] = player
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.matches = matches
	l.players = players
	l.decayStarted = snapshot.DecayStarted
	l.decayCursor = snapshot.DecayCursor
	l.clock = snapshot.Clock
	l.hasClock = snapshot.HasClock
	l.nextSeq = snapshot.NextSeq
	return nil
}

func (l *CommendationLedger) observeTime(at time.Time) {
	if !l.hasClock || at.After(l.clock) {
		l.clock = at
		l.hasClock = true
	}
}

func (l *CommendationLedger) ensurePlayer(playerID string) *playerState {
	player := l.players[playerID]
	if player == nil {
		player = &playerState{days: make(map[string]*dayStat)}
		l.players[playerID] = player
	}
	return player
}

func (l *CommendationLedger) levelOf(playerID string) int {
	player := l.players[playerID]
	if player == nil {
		return 0
	}
	return l.levelForScore(player.peak)
}

func (l *CommendationLedger) levelForScore(score int) int {
	level := 0
	for _, threshold := range l.cfg.LevelThresholds {
		if score < threshold {
			break
		}
		level++
	}
	return level
}

func (p *playerState) day(key string) *dayStat {
	day := p.days[key]
	if day == nil {
		day = &dayStat{}
		p.days[key] = day
	}
	return day
}

func (l *CommendationLedger) latestPairRecord(from, to string) *commendRecord {
	var latest *commendRecord
	for _, m := range l.matches {
		for _, record := range m.records {
			if record.revoked || record.from != from || record.to != to {
				continue
			}
			if latest == nil || record.at.After(latest.at) ||
				(record.at.Equal(latest.at) && record.insertSeq > latest.insertSeq) {
				latest = record
			}
		}
	}
	return latest
}

func latestRecord(records []*commendRecord, from, to string) *commendRecord {
	var latest *commendRecord
	for _, record := range records {
		if record.revoked || record.from != from || record.to != to {
			continue
		}
		if latest == nil || record.at.After(latest.at) ||
			(record.at.Equal(latest.at) && record.insertSeq > latest.insertSeq) {
			latest = record
		}
	}
	return latest
}

func (l *CommendationLedger) rollback(m *matchState, record *commendRecord) {
	record.revoked = true
	if m.given[record.from] > 0 {
		m.given[record.from]--
	}

	player := l.players[record.to]
	if player == nil {
		return
	}
	day := player.days[dayKey(record.at)]
	if record.counted {
		if player.score > 0 {
			player.score--
		}
		if player.credited > 0 {
			player.credited--
		}
		if day != nil && day.received > 0 {
			day.received--
		}
	}
	if record.thank > 0 {
		player.thankValue -= record.thank
		if player.thankValue < 0 {
			player.thankValue = 0
		}
		if day != nil {
			day.thanked -= record.thank
			if day.thanked < 0 {
				day.thanked = 0
			}
		}
	}
}

func levelsBetween(oldLevel, newLevel int) []int {
	if newLevel <= oldLevel {
		return nil
	}
	levels := make([]int, 0, newLevel-oldLevel)
	for level := oldLevel + 1; level <= newLevel; level++ {
		levels = append(levels, level)
	}
	return levels
}

func dayKey(at time.Time) string {
	return at.Format("2006-01-02")
}

const snapshotVersion = 1

type snapshotData struct {
	Version      int              `json:"version"`
	Matches      []snapshotMatch  `json:"matches"`
	Players      []snapshotPlayer `json:"players"`
	DecayStarted bool             `json:"decay_started"`
	DecayCursor  time.Time        `json:"decay_cursor"`
	Clock        time.Time        `json:"clock"`
	HasClock     bool             `json:"has_clock"`
	NextSeq      uint64           `json:"next_seq"`
}

type snapshotMatch struct {
	ID      string           `json:"id"`
	Players []string         `json:"players"`
	Sealed  bool             `json:"sealed"`
	Given   map[string]int   `json:"given"`
	Records []snapshotRecord `json:"records"`
}

type snapshotRecord struct {
	From       string    `json:"from"`
	To         string    `json:"to"`
	At         time.Time `json:"at"`
	Counted    bool      `json:"counted"`
	ThankValue int       `json:"thank_value"`
	Revoked    bool      `json:"revoked"`
	InsertSeq  uint64    `json:"insert_seq"`
}

type snapshotPlayer struct {
	ID         string                 `json:"id"`
	Score      int                    `json:"score"`
	Peak       int                    `json:"peak"`
	Credited   int                    `json:"credited"`
	ThankValue int                    `json:"thank_value"`
	Days       map[string]snapshotDay `json:"days"`
}

type snapshotDay struct {
	Received   int `json:"received"`
	ThankValue int `json:"thank_value"`
}
