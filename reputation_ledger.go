package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ReputationLedger keeps faction reputation, source caps and overflow tokens
// for every player.
type ReputationLedger struct {
	cfg LedgerConfig
}

func NewReputationLedger(cfg LedgerConfig) *ReputationLedger {
	return &ReputationLedger{cfg: cfg}
}

func (l *ReputationLedger) SetDailyCap(faction string, class SourceClass, cap int64) error {
	return errNotImplemented
}

func (l *ReputationLedger) SetConversion(faction string, class SourceClass, rate int64) error {
	return errNotImplemented
}

func (l *ReputationLedger) SetDecaySchedule(faction string, steps []int64) error {
	return errNotImplemented
}

func (l *ReputationLedger) SetTiers(faction string, thresholds []int64) error {
	return errNotImplemented
}

func (l *ReputationLedger) AddGain(playerID, faction string, class SourceClass, amount int64, eventID string, day int) (GainResult, error) {
	return GainResult{}, errNotImplemented
}

func (l *ReputationLedger) Balance(playerID, faction string) int64 {
	return 0
}

func (l *ReputationLedger) TokenBalance(playerID string) int64 {
	return 0
}

func (l *ReputationLedger) TierOf(playerID, faction string) int {
	return 0
}

func (l *ReputationLedger) Buckets(playerID, faction string) []BucketView {
	return nil
}

func (l *ReputationLedger) ApplyDecay(day int) int {
	return 0
}

func (l *ReputationLedger) Rollover(day int) error {
	return errNotImplemented
}

func (l *ReputationLedger) SetFactionOnline(faction string, online bool) error {
	return errNotImplemented
}

func (l *ReputationLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *ReputationLedger) Restore(data []byte) error {
	return errNotImplemented
}
