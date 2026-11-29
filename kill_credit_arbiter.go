package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTarget    = errors.New("invalid target id")
	ErrTargetExists     = errors.New("target already registered")
	ErrUnknownTarget    = errors.New("target not registered")
	ErrInvalidPlayer    = errors.New("invalid player id or party id")
	ErrAlreadyMarked    = errors.New("target already has a first marker")
	ErrMarkWindowClosed = errors.New("first marker window closed")
	ErrInvalidAmount    = errors.New("damage amount must be positive")
	ErrNoCredit         = errors.New("no contributor reaches the credit threshold")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// KillConfig bounds one encounter ledger.
type KillConfig struct {
	ContributionThreshold int64
	MaxParticipants       int
	MaxEventsPerTarget    int
	PartyMergeWindow      int64
	MarkWindow            int64
}

// DamageEvent is one tick-scoped damage report against a target.
type DamageEvent struct {
	TargetID string
	SourceID string
	PartyID  string
	Amount   int64
	Tick     int64
}

// CreditEntry is one participant's slice of a kill.
type CreditEntry struct {
	PlayerID  string
	PartyID   string
	Damage    int64
	Share     float64
	FirstMark bool
}

// TeamCredit aggregates the parties that engaged inside one merge window.
type TeamCredit struct {
	Parties []string
	Members []string
	Damage  int64
}

// KillCredit is the frozen attribution of one target death.
type KillCredit struct {
	TargetID    string
	Generation  int
	FirstMarker string
	Teams       []TeamCredit
	Members     []CreditEntry
	TotalDamage int64
	ResolvedAt  int64
}

// KillCreditArbiter tracks first markers, contribution and party merging for
// the targets of a single encounter.
type KillCreditArbiter struct {
	cfg KillConfig
}

func NewKillCreditArbiter(cfg KillConfig) *KillCreditArbiter {
	return &KillCreditArbiter{cfg: cfg}
}

func (a *KillCreditArbiter) RegisterTarget(targetID string, tick int64) error {
	return errNotImplemented
}

func (a *KillCreditArbiter) MarkFirst(targetID, playerID, partyID string, tick int64) error {
	return errNotImplemented
}

func (a *KillCreditArbiter) RecordDamage(ev DamageEvent) error {
	return errNotImplemented
}

func (a *KillCreditArbiter) CreditOf(targetID, playerID string) (CreditEntry, bool) {
	return CreditEntry{}, false
}

func (a *KillCreditArbiter) Generation(targetID string) int {
	return 0
}

func (a *KillCreditArbiter) ResolveKill(targetID string, tick int64) (KillCredit, error) {
	return KillCredit{}, errNotImplemented
}

func (a *KillCreditArbiter) ExpireEncounter(targetID string) bool {
	return false
}

func (a *KillCreditArbiter) ActiveTargets() []string {
	return nil
}

func (a *KillCreditArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *KillCreditArbiter) Restore(data []byte) error {
	return errNotImplemented
}
