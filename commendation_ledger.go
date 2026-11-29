package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// CommendationLedger records post-match commendations.
type CommendationLedger struct {
	cfg LedgerConfig
}

func NewCommendationLedger(cfg LedgerConfig) *CommendationLedger {
	return &CommendationLedger{cfg: cfg}
}

func (l *CommendationLedger) OpenMatch(matchID string, players []string) error {
	return errNotImplemented
}

func (l *CommendationLedger) CloseMatch(matchID string) error { return errNotImplemented }

func (l *CommendationLedger) Commend(matchID, from, to string, at time.Time) (CommendResult, error) {
	return CommendResult{}, errNotImplemented
}

func (l *CommendationLedger) Revoke(matchID, from, to string) (RevokeResult, error) {
	return RevokeResult{}, errNotImplemented
}

func (l *CommendationLedger) Score(playerID string) int { return 0 }

func (l *CommendationLedger) Level(playerID string) int { return 0 }

func (l *CommendationLedger) Tick(now time.Time) int { return 0 }

func (l *CommendationLedger) Block(playerID string, at time.Time) int { return 0 }

func (l *CommendationLedger) Stats(playerID string) PlayerStats { return PlayerStats{} }

func (l *CommendationLedger) Snapshot() ([]byte, error) { return nil, errNotImplemented }

func (l *CommendationLedger) Restore(data []byte) error { return errNotImplemented }
