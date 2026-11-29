package task

import (
	"encoding/json"
	"errors"
	"math"
	"math/bits"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	ErrInvalidAccount      = errors.New("invalid account id")
	ErrInvalidChar         = errors.New("invalid character id")
	ErrInvalidFaction      = errors.New("invalid faction id")
	ErrInvalidAmount       = errors.New("amount must be positive")
	ErrInvalidSource       = errors.New("invalid reputation source")
	ErrInvalidLevel        = errors.New("level must not be negative")
	ErrInvalidTier         = errors.New("invalid tier table")
	ErrInvalidCap          = errors.New("daily cap must not be negative")
	ErrInvalidCost         = errors.New("cost must be positive")
	ErrFactionNotFound     = errors.New("faction is not registered")
	ErrFactionLimit        = errors.New("faction limit reached")
	ErrTierLimit           = errors.New("tier count exceeds the configured limit")
	ErrInsufficientBalance = errors.New("not enough spendable reputation")
	ErrTierFloor           = errors.New("purchase would drop below the current tier floor")
	ErrLedgerFull          = errors.New("reputation ledger entry limit reached")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	snapshotVersion = 1
	maxSourceFactor = int64(100000)
)

// Source describes where a reputation gain comes from and its basis-point
// multiplier (10000 means 100 percent).
type Source struct {
	Kind     string
	FactorBP int64
}

// Tier is one rank of a faction ladder; Threshold is inclusive.
type Tier struct {
	Name      string
	Threshold int64
}

// LedgerConfig bounds the ledger and controls level-gap falloff.
type LedgerConfig struct {
	MaxFactions         int
	MaxTiers            int
	MaxEntries          int
	LevelGapCap         int
	LevelGapStepPercent int64
	DayLocation         *time.Location
}

// Result is the outcome of one Gain call.
type Result struct {
	Credited int64
	Dropped  int64
	Total    int64
	Tier     string
	Capped   bool
}

// Breakdown exposes every conversion stage of the most recent accounting view.
type Breakdown struct {
	Base        int64
	AfterSource int64
	AfterLevel  int64
	AfterCap    int64
	Credited    int64
	Dropped     int64
	Total       int64
	Balance     int64
	Spent       int64
	Tier        string
	Shared      bool
	PerChar     map[string]int64
}

// Purchase is one redemption record kept for audit.
type Purchase struct {
	ItemID string
	Cost   int64
	At     time.Time
}

type factionState struct {
	level    int
	tiers    []Tier
	dailyCap int64
}

type gainStages struct {
	base        int64
	afterSource int64
	afterLevel  int64
	afterCap    int64
	credited    int64
	dropped     int64
}

type accountFactionState struct {
	total      int64
	balance    int64
	spent      int64
	dailyDay   string
	dailyUsed  int64
	charTotals map[string]int64
	purchases  []Purchase
	lastGain   gainStages
}

type accountState struct {
	shared   bool
	factions map[string]*accountFactionState
}

// FactionReputationLedger tracks lifetime reputation, spendable balance and
// daily caps per account and faction.
type FactionReputationLedger struct {
	mu         sync.Mutex
	cfg        LedgerConfig
	now        time.Time
	factions   map[string]*factionState
	accounts   map[string]*accountState
	levels     map[string]map[string]int
	entryCount int64
}

type factionSnapshot struct {
	Level    int    `json:"level"`
	Tiers    []Tier `json:"tiers"`
	DailyCap int64  `json:"daily_cap"`
}

type gainStagesSnapshot struct {
	Base        int64 `json:"base"`
	AfterSource int64 `json:"after_source"`
	AfterLevel  int64 `json:"after_level"`
	AfterCap    int64 `json:"after_cap"`
	Credited    int64 `json:"credited"`
	Dropped     int64 `json:"dropped"`
}

type accountFactionSnapshot struct {
	Total      int64              `json:"total"`
	Balance    int64              `json:"balance"`
	Spent      int64              `json:"spent"`
	DailyDay   string             `json:"daily_day"`
	DailyUsed  int64              `json:"daily_used"`
	CharTotals map[string]int64   `json:"char_totals"`
	Purchases  []Purchase         `json:"purchases"`
	LastGain   gainStagesSnapshot `json:"last_gain"`
}

type accountSnapshot struct {
	Shared   bool                              `json:"shared"`
	Factions map[string]accountFactionSnapshot `json:"factions"`
}

type ledgerSnapshot struct {
	Version    int                        `json:"version"`
	Now        time.Time                  `json:"now"`
	EntryCount int64                      `json:"entry_count"`
	Factions   map[string]factionSnapshot `json:"factions"`
	Accounts   map[string]accountSnapshot `json:"accounts"`
	Levels     map[string]map[string]int  `json:"levels"`
}

func NewFactionReputationLedger(cfg LedgerConfig) *FactionReputationLedger {
	if cfg.DayLocation == nil {
		cfg.DayLocation = time.UTC
	}
	return &FactionReputationLedger{
		cfg:      cfg,
		now:      time.Now(),
		factions: make(map[string]*factionState),
		accounts: make(map[string]*accountState),
		levels:   make(map[string]map[string]int),
	}
}

func (l *FactionReputationLedger) SetNow(now time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

func (l *FactionReputationLedger) SetLevel(accountID, charID string, level int) error {
	if !validIdentifier(accountID) {
		return ErrInvalidAccount
	}
	if charID != "" && !validIdentifier(charID) {
		return ErrInvalidChar
	}
	if level < 0 {
		return ErrInvalidLevel
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	chars := l.levels[accountID]
	if chars == nil {
		chars = make(map[string]int)
		l.levels[accountID] = chars
	}
	chars[charID] = level
	return nil
}

func (l *FactionReputationLedger) SetFactionLevel(factionID string, level int) error {
	if !validIdentifier(factionID) {
		return ErrInvalidFaction
	}
	if level < 0 {
		return ErrInvalidLevel
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		return ErrFactionNotFound
	}
	faction.level = level
	return nil
}

func (l *FactionReputationLedger) Gain(accountID, factionID string, source Source, amount int64) (Result, error) {
	if !validIdentifier(accountID) {
		return Result{}, ErrInvalidAccount
	}
	if !validIdentifier(factionID) {
		return Result{}, ErrInvalidFaction
	}
	if amount <= 0 {
		return Result{}, ErrInvalidAmount
	}
	if !validSource(source) {
		return Result{}, ErrInvalidSource
	}
	return l.gain(accountID, "", factionID, source, amount)
}

func (l *FactionReputationLedger) GainAs(accountID, charID, factionID string, source Source, amount int64) (Result, error) {
	if !validIdentifier(accountID) {
		return Result{}, ErrInvalidAccount
	}
	if !validIdentifier(charID) {
		return Result{}, ErrInvalidChar
	}
	if !validIdentifier(factionID) {
		return Result{}, ErrInvalidFaction
	}
	if amount <= 0 {
		return Result{}, ErrInvalidAmount
	}
	if !validSource(source) {
		return Result{}, ErrInvalidSource
	}
	return l.gain(accountID, charID, factionID, source, amount)
}

func (l *FactionReputationLedger) SetTier(factionID string, tiers []Tier) error {
	if !validIdentifier(factionID) {
		return ErrInvalidFaction
	}
	if !validTiers(tiers) {
		return ErrInvalidTier
	}
	if len(tiers) > l.cfg.MaxTiers {
		return ErrTierLimit
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		if len(l.factions) >= l.cfg.MaxFactions {
			return ErrFactionLimit
		}
		faction = &factionState{}
		l.factions[factionID] = faction
	}
	faction.tiers = append([]Tier(nil), tiers...)
	return nil
}

func (l *FactionReputationLedger) TierOf(accountID, factionID string) (Tier, int64, error) {
	if !validIdentifier(accountID) {
		return Tier{}, 0, ErrInvalidAccount
	}
	if !validIdentifier(factionID) {
		return Tier{}, 0, ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		return Tier{}, 0, ErrFactionNotFound
	}
	total := l.totalLocked(accountID, factionID)
	return tierAt(faction.tiers, total), total, nil
}

func (l *FactionReputationLedger) SetDailyCap(factionID string, cap int64) error {
	if !validIdentifier(factionID) {
		return ErrInvalidFaction
	}
	if cap < 0 {
		return ErrInvalidCap
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		return ErrFactionNotFound
	}
	faction.dailyCap = cap
	return nil
}

func (l *FactionReputationLedger) Share(accountID string, enabled bool) error {
	if !validIdentifier(accountID) {
		return ErrInvalidAccount
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	account := l.accountLocked(accountID)
	account.shared = enabled
	return nil
}

func (l *FactionReputationLedger) Decay(factionID string, at time.Time) (int64, error) {
	if !validIdentifier(factionID) {
		return 0, ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.factions[factionID] == nil {
		return 0, ErrFactionNotFound
	}

	day := l.dayKey(at)
	var reset int64
	for _, account := range l.accounts {
		bucket := account.factions[factionID]
		if bucket == nil || bucket.dailyDay == "" || bucket.dailyDay == day {
			continue
		}
		bucket.dailyDay = day
		bucket.dailyUsed = 0
		reset++
	}
	l.now = at
	return reset, nil
}

func (l *FactionReputationLedger) Buy(accountID, factionID, itemID string, cost int64) error {
	if !validIdentifier(accountID) {
		return ErrInvalidAccount
	}
	if !validIdentifier(factionID) {
		return ErrInvalidFaction
	}
	if cost <= 0 {
		return ErrInvalidCost
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		return ErrFactionNotFound
	}

	bucket := l.bucketLocked(accountID, factionID, false)
	var balance, total int64
	if bucket != nil {
		balance = bucket.balance
		total = bucket.total
	}
	if balance < cost {
		return ErrInsufficientBalance
	}
	floor := tierAt(faction.tiers, total).Threshold
	if balance-cost < floor {
		return ErrTierFloor
	}
	if l.entryCount >= int64(l.cfg.MaxEntries) {
		return ErrLedgerFull
	}

	bucket.balance -= cost
	bucket.spent += cost
	bucket.purchases = append(bucket.purchases, Purchase{
		ItemID: itemID,
		Cost:   cost,
		At:     l.now,
	})
	l.entryCount++
	return nil
}

func (l *FactionReputationLedger) Explain(accountID, factionID string) (Breakdown, error) {
	if !validIdentifier(accountID) {
		return Breakdown{}, ErrInvalidAccount
	}
	if !validIdentifier(factionID) {
		return Breakdown{}, ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	faction := l.factions[factionID]
	if faction == nil {
		return Breakdown{}, ErrFactionNotFound
	}

	account := l.accounts[accountID]
	shared := true
	if account != nil {
		shared = account.shared
	}
	view := Breakdown{
		Tier:    tierAt(faction.tiers, l.totalLocked(accountID, factionID)).Name,
		Shared:  shared,
		PerChar: make(map[string]int64),
	}
	if account != nil {
		if bucket := account.factions[factionID]; bucket != nil {
			view.Base = bucket.lastGain.base
			view.AfterSource = bucket.lastGain.afterSource
			view.AfterLevel = bucket.lastGain.afterLevel
			view.AfterCap = bucket.lastGain.afterCap
			view.Credited = bucket.lastGain.credited
			view.Dropped = bucket.lastGain.dropped
			view.Total = bucket.total
			view.Balance = bucket.balance
			view.Spent = bucket.spent
			for charID, reputation := range bucket.charTotals {
				view.PerChar[charID] = reputation
			}
		}
	}
	return view, nil
}

func (l *FactionReputationLedger) CharReputation(accountID, charID, factionID string) (int64, error) {
	if !validIdentifier(accountID) {
		return 0, ErrInvalidAccount
	}
	if !validIdentifier(charID) {
		return 0, ErrInvalidChar
	}
	if !validIdentifier(factionID) {
		return 0, ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.factions[factionID] == nil {
		return 0, ErrFactionNotFound
	}
	account := l.accounts[accountID]
	if account == nil {
		return 0, nil
	}
	bucket := account.factions[factionID]
	if bucket == nil {
		return 0, nil
	}
	return bucket.charTotals[charID], nil
}

func (l *FactionReputationLedger) Purchases(accountID, factionID string) ([]Purchase, error) {
	if !validIdentifier(accountID) {
		return nil, ErrInvalidAccount
	}
	if !validIdentifier(factionID) {
		return nil, ErrInvalidFaction
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.factions[factionID] == nil {
		return nil, ErrFactionNotFound
	}
	account := l.accounts[accountID]
	if account == nil {
		return []Purchase{}, nil
	}
	bucket := account.factions[factionID]
	if bucket == nil {
		return []Purchase{}, nil
	}
	return append([]Purchase(nil), bucket.purchases...), nil
}

func (l *FactionReputationLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := ledgerSnapshot{
		Version:    snapshotVersion,
		Now:        l.now,
		EntryCount: l.entryCount,
		Factions:   make(map[string]factionSnapshot, len(l.factions)),
		Accounts:   make(map[string]accountSnapshot, len(l.accounts)),
		Levels:     make(map[string]map[string]int, len(l.levels)),
	}
	for factionID, faction := range l.factions {
		snapshot.Factions[factionID] = factionSnapshot{
			Level:    faction.level,
			Tiers:    append([]Tier(nil), faction.tiers...),
			DailyCap: faction.dailyCap,
		}
	}
	for accountID, account := range l.accounts {
		entry := accountSnapshot{
			Shared:   account.shared,
			Factions: make(map[string]accountFactionSnapshot, len(account.factions)),
		}
		for factionID, bucket := range account.factions {
			chars := make(map[string]int64, len(bucket.charTotals))
			for charID, reputation := range bucket.charTotals {
				chars[charID] = reputation
			}
			entry.Factions[factionID] = accountFactionSnapshot{
				Total:      bucket.total,
				Balance:    bucket.balance,
				Spent:      bucket.spent,
				DailyDay:   bucket.dailyDay,
				DailyUsed:  bucket.dailyUsed,
				CharTotals: chars,
				Purchases:  append([]Purchase(nil), bucket.purchases...),
				LastGain: gainStagesSnapshot{
					Base:        bucket.lastGain.base,
					AfterSource: bucket.lastGain.afterSource,
					AfterLevel:  bucket.lastGain.afterLevel,
					AfterCap:    bucket.lastGain.afterCap,
					Credited:    bucket.lastGain.credited,
					Dropped:     bucket.lastGain.dropped,
				},
			}
		}
		snapshot.Accounts[accountID] = entry
	}
	for accountID, chars := range l.levels {
		levels := make(map[string]int, len(chars))
		for charID, level := range chars {
			levels[charID] = level
		}
		snapshot.Levels[accountID] = levels
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (l *FactionReputationLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot ledgerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.validateSnapshot(snapshot); err != nil {
		return ErrBadSnapshot
	}

	factions := make(map[string]*factionState, len(snapshot.Factions))
	for factionID, saved := range snapshot.Factions {
		factions[factionID] = &factionState{
			level:    saved.Level,
			tiers:    append([]Tier(nil), saved.Tiers...),
			dailyCap: saved.DailyCap,
		}
	}
	accounts := make(map[string]*accountState, len(snapshot.Accounts))
	for accountID, saved := range snapshot.Accounts {
		account := &accountState{
			shared:   saved.Shared,
			factions: make(map[string]*accountFactionState, len(saved.Factions)),
		}
		for factionID, savedBucket := range saved.Factions {
			chars := make(map[string]int64, len(savedBucket.CharTotals))
			for charID, reputation := range savedBucket.CharTotals {
				chars[charID] = reputation
			}
			account.factions[factionID] = &accountFactionState{
				total:      savedBucket.Total,
				balance:    savedBucket.Balance,
				spent:      savedBucket.Spent,
				dailyDay:   savedBucket.DailyDay,
				dailyUsed:  savedBucket.DailyUsed,
				charTotals: chars,
				purchases:  append([]Purchase(nil), savedBucket.Purchases...),
				lastGain: gainStages{
					base:        savedBucket.LastGain.Base,
					afterSource: savedBucket.LastGain.AfterSource,
					afterLevel:  savedBucket.LastGain.AfterLevel,
					afterCap:    savedBucket.LastGain.AfterCap,
					credited:    savedBucket.LastGain.Credited,
					dropped:     savedBucket.LastGain.Dropped,
				},
			}
		}
		accounts[accountID] = account
	}
	levels := make(map[string]map[string]int, len(snapshot.Levels))
	for accountID, savedLevels := range snapshot.Levels {
		chars := make(map[string]int, len(savedLevels))
		for charID, level := range savedLevels {
			chars[charID] = level
		}
		levels[accountID] = chars
	}

	l.now = snapshot.Now
	l.entryCount = snapshot.EntryCount
	l.factions = factions
	l.accounts = accounts
	l.levels = levels
	return nil
}

func (l *FactionReputationLedger) gain(accountID, charID, factionID string, source Source, amount int64) (Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	faction := l.factions[factionID]
	if faction == nil {
		return Result{}, ErrFactionNotFound
	}
	if l.entryCount >= int64(l.cfg.MaxEntries) {
		return Result{}, ErrLedgerFull
	}

	base := amount
	afterSource := mulDivClamp(amount, source.FactorBP, 10000)
	afterLevel := afterSource
	charLevel := l.levelLocked(accountID, charID)
	if charLevel > faction.level {
		gap := charLevel - faction.level
		if gap > l.cfg.LevelGapCap {
			afterLevel = 0
		} else if l.cfg.LevelGapStepPercent > 0 {
			penalty := gapPercent(gap, l.cfg.LevelGapStepPercent)
			if penalty >= 100 {
				afterLevel = 0
			} else {
				afterLevel = afterSource - mulDivClamp(afterSource, penalty, 100)
			}
		}
	}

	bucket := l.bucketLocked(accountID, factionID, true)
	day := l.dayKey(l.now)
	if bucket.dailyDay != day {
		bucket.dailyDay = day
		bucket.dailyUsed = 0
	}

	afterCap := afterLevel
	credited := afterLevel
	dropped := int64(0)
	capped := false
	if faction.dailyCap > 0 {
		remaining := faction.dailyCap - bucket.dailyUsed
		if remaining < 0 {
			remaining = 0
		}
		if afterLevel > remaining {
			credited = remaining
			dropped = afterLevel - remaining
			capped = true
		}
		afterCap = credited
	}
	bucket.dailyUsed = addClamp(bucket.dailyUsed, credited)

	if credited > 0 {
		bucket.total = addClamp(bucket.total, credited)
		bucket.balance = addClamp(bucket.balance, credited)
		if charID != "" {
			if bucket.charTotals == nil {
				bucket.charTotals = make(map[string]int64)
			}
			bucket.charTotals[charID] = addClamp(bucket.charTotals[charID], credited)
		}
	}
	bucket.lastGain = gainStages{
		base:        base,
		afterSource: afterSource,
		afterLevel:  afterLevel,
		afterCap:    afterCap,
		credited:    credited,
		dropped:     dropped,
	}
	l.entryCount++

	tier := tierAt(faction.tiers, bucket.total)
	return Result{
		Credited: credited,
		Dropped:  dropped,
		Total:    bucket.total,
		Tier:     tier.Name,
		Capped:   capped,
	}, nil
}

func (l *FactionReputationLedger) accountLocked(accountID string) *accountState {
	account := l.accounts[accountID]
	if account == nil {
		account = &accountState{shared: true, factions: make(map[string]*accountFactionState)}
		l.accounts[accountID] = account
	}
	return account
}

func (l *FactionReputationLedger) bucketLocked(accountID, factionID string, create bool) *accountFactionState {
	account := l.accounts[accountID]
	if account == nil {
		if !create {
			return nil
		}
		account = l.accountLocked(accountID)
	}
	bucket := account.factions[factionID]
	if bucket == nil && create {
		bucket = &accountFactionState{charTotals: make(map[string]int64)}
		account.factions[factionID] = bucket
	}
	return bucket
}

func (l *FactionReputationLedger) totalLocked(accountID, factionID string) int64 {
	account := l.accounts[accountID]
	if account == nil {
		return 0
	}
	bucket := account.factions[factionID]
	if bucket == nil {
		return 0
	}
	return bucket.total
}

func (l *FactionReputationLedger) levelLocked(accountID, charID string) int {
	chars := l.levels[accountID]
	if chars == nil {
		return 0
	}
	if charID != "" {
		if level, ok := chars[charID]; ok {
			return level
		}
	}
	return chars[""]
}

func (l *FactionReputationLedger) dayKey(t time.Time) string {
	location := l.cfg.DayLocation
	if location == nil {
		location = time.UTC
	}
	return t.In(location).Format("2006-01-02")
}

func (l *FactionReputationLedger) validateSnapshot(snapshot ledgerSnapshot) error {
	if snapshot.Version != snapshotVersion || snapshot.EntryCount < 0 ||
		snapshot.Factions == nil || snapshot.Accounts == nil || snapshot.Levels == nil {
		return ErrBadSnapshot
	}
	if snapshot.EntryCount > int64(l.cfg.MaxEntries) || len(snapshot.Factions) > l.cfg.MaxFactions {
		return ErrBadSnapshot
	}
	for factionID, saved := range snapshot.Factions {
		if !validIdentifier(factionID) || saved.Level < 0 || saved.DailyCap < 0 {
			return ErrBadSnapshot
		}
		if !validTiers(saved.Tiers) || len(saved.Tiers) > l.cfg.MaxTiers {
			return ErrBadSnapshot
		}
	}
	for accountID, saved := range snapshot.Accounts {
		if !validIdentifier(accountID) {
			return ErrBadSnapshot
		}
		for factionID, bucket := range saved.Factions {
			faction := snapshot.Factions[factionID]
			if !validIdentifier(factionID) || faction.Tiers == nil {
				return ErrBadSnapshot
			}
			if bucket.Total < 0 || bucket.Balance < 0 || bucket.Spent < 0 {
				return ErrBadSnapshot
			}
			if bucket.Total != addClamp(bucket.Balance, bucket.Spent) || bucket.DailyUsed < 0 {
				return ErrBadSnapshot
			}
			if bucket.DailyDay != "" {
				if _, err := time.ParseInLocation("2006-01-02", bucket.DailyDay, l.dayLocation()); err != nil {
					return ErrBadSnapshot
				}
			}
			var spent int64
			for _, purchase := range bucket.Purchases {
				if purchase.Cost <= 0 || spent > math.MaxInt64-purchase.Cost {
					return ErrBadSnapshot
				}
				spent += purchase.Cost
			}
			if spent != bucket.Spent || int64(len(bucket.Purchases)) > snapshot.EntryCount {
				return ErrBadSnapshot
			}
			for charID, reputation := range bucket.CharTotals {
				if !validIdentifier(charID) || reputation < 0 {
					return ErrBadSnapshot
				}
			}
			last := bucket.LastGain
			if last.Base < 0 || last.AfterSource < 0 || last.AfterLevel < 0 ||
				last.AfterCap < 0 || last.Credited < 0 || last.Dropped < 0 {
				return ErrBadSnapshot
			}
		}
	}
	for accountID, chars := range snapshot.Levels {
		if !validIdentifier(accountID) {
			return ErrBadSnapshot
		}
		for charID, level := range chars {
			if (charID != "" && !validIdentifier(charID)) || level < 0 {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

func (l *FactionReputationLedger) dayLocation() *time.Location {
	if l.cfg.DayLocation == nil {
		return time.UTC
	}
	return l.cfg.DayLocation
}

func validIdentifier(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validSource(source Source) bool {
	if strings.TrimSpace(source.Kind) == "" {
		return false
	}
	return source.FactorBP >= 0 && source.FactorBP <= maxSourceFactor
}

func validTiers(tiers []Tier) bool {
	if len(tiers) == 0 || tiers[0].Threshold != 0 {
		return false
	}
	names := make(map[string]struct{}, len(tiers))
	var previous int64
	for i, tier := range tiers {
		name := strings.TrimSpace(tier.Name)
		if name == "" {
			return false
		}
		if _, exists := names[name]; exists {
			return false
		}
		names[name] = struct{}{}
		if i > 0 && tier.Threshold <= previous {
			return false
		}
		previous = tier.Threshold
	}
	return true
}

func tierAt(tiers []Tier, total int64) Tier {
	if len(tiers) == 0 {
		return Tier{}
	}
	tier := tiers[0]
	for _, candidate := range tiers[1:] {
		if candidate.Threshold > total {
			break
		}
		tier = candidate
	}
	return tier
}

func gapPercent(gap int, step int64) int64 {
	if gap <= 0 || step <= 0 {
		return 0
	}
	if int64(gap) > math.MaxInt64/step {
		return math.MaxInt64
	}
	return int64(gap) * step
}

func addClamp(left, right int64) int64 {
	if right > 0 && left > math.MaxInt64-right {
		return math.MaxInt64
	}
	return left + right
}

func mulDivClamp(value, multiplier, divisor int64) int64 {
	if value <= 0 || multiplier <= 0 {
		return 0
	}
	high, low := bits.Mul64(uint64(value), uint64(multiplier))
	if high >= uint64(divisor) {
		return math.MaxInt64
	}
	quotient, _ := bits.Div64(high, low, uint64(divisor))
	if quotient > uint64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(quotient)
}
