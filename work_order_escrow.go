package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidOrder     = errors.New("invalid order id")
	ErrInvalidPlayer    = errors.New("invalid player id")
	ErrInvalidMaterials = errors.New("invalid material batch")
	ErrInvalidQuality   = errors.New("unknown quality tier")
	ErrInvalidExpiry    = errors.New("expiry must be after creation")
	ErrOrderExists      = errors.New("order id already used")
	ErrPlayerQuota      = errors.New("poster open order quota exceeded")
	ErrCrafterQuota     = errors.New("crafter held order quota exceeded")
	ErrOrderNotFound    = errors.New("order not found")
	ErrOrderLocked      = errors.New("order is locked by another crafter")
	ErrStateConflict    = errors.New("order state conflict")
	ErrRenewLimit       = errors.New("lock already renewed once")
	ErrLockExpired      = errors.New("crafter lock expired")
	ErrNotPoster        = errors.New("caller is not the poster")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// OrderState is the lifecycle state of one work order.
type OrderState string

const (
	OrderOpen      OrderState = "open"
	OrderHeld      OrderState = "held"
	OrderCompleted OrderState = "completed"
	OrderCancelled OrderState = "cancelled"
	OrderExpired   OrderState = "expired"
)

// QualityTier selects the payout grade of a work order.
type QualityTier string

const (
	QualityCoarse QualityTier = "coarse"
	QualityFine   QualityTier = "fine"
	QualityMaster QualityTier = "master"
)

// EscrowConfig bounds quotas, lock ttl and the fee schedule.
type EscrowConfig struct {
	MaxOpenPerPlayer  int
	MaxHeldPerCrafter int
	LockTTL           time.Duration
	MinFee            int64
	FeeRateBp         int64
}

// MaterialBatch is one escrowed material line.
type MaterialBatch struct {
	ItemID   string
	Required int
	Provided int
}

// MaterialReturn is the surplus handed back to the poster.
type MaterialReturn struct {
	ItemID string
	Count  int
}

// PostRequest carries everything needed to escrow a new order.
type PostRequest struct {
	OrderID    string
	PosterID   string
	Materials  []MaterialBatch
	Commission int64
	Quality    QualityTier
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// WorkOrder is one escrowed crafting commission.
type WorkOrder struct {
	OrderID     string
	PosterID    string
	CrafterID   string
	Materials   []MaterialBatch
	Commission  int64
	Fee         int64
	Quality     QualityTier
	State       OrderState
	ExpiresAt   time.Time
	LockedUntil time.Time
	Renewed     bool
}

// CompleteResult is the settlement handed back on completion.
type CompleteResult struct {
	OrderID        string
	CrafterID      string
	CommissionPaid int64
	Fee            int64
	Returned       []MaterialReturn
}

// WorkOrderEscrow holds the escrow ledger and the claim locks.
type WorkOrderEscrow struct {
	cfg EscrowConfig
}

func NewWorkOrderEscrow(cfg EscrowConfig) *WorkOrderEscrow {
	return &WorkOrderEscrow{cfg: cfg}
}

func (e *WorkOrderEscrow) Post(req PostRequest) (WorkOrder, error) {
	return WorkOrder{}, errNotImplemented
}

func (e *WorkOrderEscrow) Claim(orderID, crafterID string, at time.Time) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

func (e *WorkOrderEscrow) Release(orderID, crafterID string) error {
	return errNotImplemented
}

func (e *WorkOrderEscrow) Renew(orderID, crafterID string, at time.Time) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

func (e *WorkOrderEscrow) Complete(orderID, crafterID string, at time.Time) (CompleteResult, error) {
	return CompleteResult{}, errNotImplemented
}

func (e *WorkOrderEscrow) Cancel(orderID, posterID string, at time.Time) error {
	return errNotImplemented
}

func (e *WorkOrderEscrow) Expire(at time.Time) int {
	return 0
}

func (e *WorkOrderEscrow) Order(orderID string) (WorkOrder, bool) {
	return WorkOrder{}, false
}

func (e *WorkOrderEscrow) ListByCrafter(crafterID string) []string {
	return nil
}

func (e *WorkOrderEscrow) EscrowOf(posterID, itemID string) int {
	return 0
}

func (e *WorkOrderEscrow) FeesCollected() int64 {
	return 0
}

func (e *WorkOrderEscrow) PendingPickup(crafterID string) []string {
	return nil
}

func (e *WorkOrderEscrow) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *WorkOrderEscrow) Restore(data []byte) error {
	return errNotImplemented
}
