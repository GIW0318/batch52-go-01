package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// FactionReputationLedger tracks lifetime reputation, spendable balance and
// daily caps per account and faction.
type FactionReputationLedger struct {
	cfg LedgerConfig
}

func NewFactionReputationLedger(cfg LedgerConfig) *FactionReputationLedger {
	return &FactionReputationLedger{cfg: cfg}
}

func (l *FactionReputationLedger) SetNow(now time.Time) {
}

func (l *FactionReputationLedger) SetLevel(accountID, charID string, level int) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) SetFactionLevel(factionID string, level int) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) Gain(accountID, factionID string, source Source, amount int64) (Result, error) {
	return Result{}, errNotImplemented
}

func (l *FactionReputationLedger) GainAs(accountID, charID, factionID string, source Source, amount int64) (Result, error) {
	return Result{}, errNotImplemented
}

func (l *FactionReputationLedger) SetTier(factionID string, tiers []Tier) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) TierOf(accountID, factionID string) (Tier, int64, error) {
	return Tier{}, 0, errNotImplemented
}

func (l *FactionReputationLedger) SetDailyCap(factionID string, cap int64) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) Share(accountID string, enabled bool) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) Decay(factionID string, at time.Time) (int64, error) {
	return 0, errNotImplemented
}

func (l *FactionReputationLedger) Buy(accountID, factionID, itemID string, cost int64) error {
	return errNotImplemented
}

func (l *FactionReputationLedger) Explain(accountID, factionID string) (Breakdown, error) {
	return Breakdown{}, errNotImplemented
}

func (l *FactionReputationLedger) CharReputation(accountID, charID, factionID string) (int64, error) {
	return 0, errNotImplemented
}

func (l *FactionReputationLedger) Purchases(accountID, factionID string) ([]Purchase, error) {
	return nil, errNotImplemented
}

func (l *FactionReputationLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *FactionReputationLedger) Restore(data []byte) error {
	return errNotImplemented
}
