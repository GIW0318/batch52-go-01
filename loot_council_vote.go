package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrNotLeader     = errors.New("caller is not the loot leader")
	ErrInvalidItem   = errors.New("invalid item id")
	ErrInvalidMember = errors.New("invalid member id")
	ErrInvalidAmount = errors.New("bid amount must be positive")
	ErrInvalidWeight = errors.New("attendance weight must not be negative")
	ErrUnknownMember = errors.New("member is not registered")
	ErrItemNotFound  = errors.New("item not found")
	ErrItemClosed    = errors.New("bidding already closed")
	ErrBidLimit      = errors.New("bid limit reached for item")
	ErrNoCandidates  = errors.New("no eligible candidates")
	ErrAwardExpired  = errors.New("pending award expired")
	ErrNotWinner     = errors.New("member is not the pending winner")
	ErrAlreadyActed  = errors.New("member already declined or forfeited")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// CouncilConfig carries the leader, bid cap and award ttl.
type CouncilConfig struct {
	LeaderID       string
	MaxBidsPerItem int
	AwardTTL       time.Duration
}

// Bid is one submitted bid.
type Bid struct {
	ItemID      string
	MemberID    string
	Amount      int
	Reason      string
	SubmittedAt time.Time
	Late        bool
}

// BidView is one bid as it appears in the ranked history.
type BidView struct {
	Rank       int
	MemberID   string
	Amount     int
	Weight     int
	WeeklyWins int
	Reason     string
	Late       bool
}

// AwardState is the lifecycle state of a pending or decided award.
type AwardState string

const (
	AwardPending    AwardState = "pending"
	AwardAccepted   AwardState = "accepted"
	AwardForfeited  AwardState = "forfeited"
	AwardUnassigned AwardState = "unassigned"
)

// Award is one item decision.
type Award struct {
	ItemID   string
	MemberID string
	State    AwardState
	Deadline time.Time
	Rank     int
}

// ItemState is the public snapshot of one loot item.
type ItemState struct {
	ItemID   string
	Open     bool
	Closed   bool
	WinnerID string
	Pending  bool
}

// LootCouncilVote runs the bid window and the deterministic total order.
type LootCouncilVote struct {
	cfg CouncilConfig
}

func NewLootCouncilVote(cfg CouncilConfig) *LootCouncilVote {
	return &LootCouncilVote{cfg: cfg}
}

func (v *LootCouncilVote) OpenItem(itemID, leaderID string, at time.Time) (ItemState, error) {
	return ItemState{}, errNotImplemented
}

func (v *LootCouncilVote) Bid(itemID, memberID string, amount int, reason string, at time.Time) (Bid, error) {
	return Bid{}, errNotImplemented
}

func (v *LootCouncilVote) CloseItem(itemID string, at time.Time) (Award, error) {
	return Award{}, errNotImplemented
}

func (v *LootCouncilVote) Accept(itemID, memberID string, at time.Time) (Award, error) {
	return Award{}, errNotImplemented
}

func (v *LootCouncilVote) Decline(itemID, memberID string, at time.Time) (Award, error) {
	return Award{}, errNotImplemented
}

func (v *LootCouncilVote) Forfeit(itemID, memberID string, at time.Time) error {
	return errNotImplemented
}

func (v *LootCouncilVote) Assign(itemID, leaderID, memberID string, at time.Time) (Award, error) {
	return Award{}, errNotImplemented
}

func (v *LootCouncilVote) ExpirePending(at time.Time) int {
	return 0
}

func (v *LootCouncilVote) History(itemID string) []BidView {
	return nil
}

func (v *LootCouncilVote) PendingAward(itemID string) (Award, bool) {
	return Award{}, false
}

func (v *LootCouncilVote) SetAttendance(memberID string, weight int) error {
	return errNotImplemented
}

func (v *LootCouncilVote) WeeklyWins(memberID string) int {
	return 0
}

func (v *LootCouncilVote) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (v *LootCouncilVote) Restore(data []byte) error {
	return errNotImplemented
}
