package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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
	ErrFeeTooLow        = errors.New("commission below minimum fee")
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
	mu     sync.Mutex
	cfg    EscrowConfig
	orders map[string]*WorkOrder
	escrow map[string]map[string]int
	fees   int64
	pickup map[string][]string
}

func NewWorkOrderEscrow(cfg EscrowConfig) *WorkOrderEscrow {
	return &WorkOrderEscrow{
		cfg:    cfg,
		orders: make(map[string]*WorkOrder),
		escrow: make(map[string]map[string]int),
		pickup: make(map[string][]string),
	}
}

func validQuality(q QualityTier) bool {
	switch q {
	case QualityCoarse, QualityFine, QualityMaster:
		return true
	}
	return false
}

func (e *WorkOrderEscrow) Post(req PostRequest) (WorkOrder, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if strings.TrimSpace(req.OrderID) == "" {
		return WorkOrder{}, ErrInvalidOrder
	}
	if strings.TrimSpace(req.PosterID) == "" {
		return WorkOrder{}, ErrInvalidPlayer
	}
	if _, exists := e.orders[req.OrderID]; exists {
		return WorkOrder{}, ErrOrderExists
	}
	if len(req.Materials) == 0 {
		return WorkOrder{}, ErrInvalidMaterials
	}
	for _, m := range req.Materials {
		if strings.TrimSpace(m.ItemID) == "" || m.Required < 1 || m.Provided < m.Required {
			return WorkOrder{}, ErrInvalidMaterials
		}
	}
	if !validQuality(req.Quality) {
		return WorkOrder{}, ErrInvalidQuality
	}
	if !req.ExpiresAt.After(req.CreatedAt) {
		return WorkOrder{}, ErrInvalidExpiry
	}
	if req.Commission < e.cfg.MinFee {
		return WorkOrder{}, ErrFeeTooLow
	}
	open := 0
	for _, o := range e.orders {
		if o.PosterID == req.PosterID && (o.State == OrderOpen || o.State == OrderHeld) {
			open++
		}
	}
	if e.cfg.MaxOpenPerPlayer > 0 && open >= e.cfg.MaxOpenPerPlayer {
		return WorkOrder{}, ErrPlayerQuota
	}

	fee := req.Commission * e.cfg.FeeRateBp / 10000
	order := &WorkOrder{
		OrderID:    req.OrderID,
		PosterID:   req.PosterID,
		Materials:  append([]MaterialBatch(nil), req.Materials...),
		Commission: req.Commission,
		Fee:        fee,
		Quality:    req.Quality,
		State:      OrderOpen,
		ExpiresAt:  req.ExpiresAt,
	}
	e.orders[order.OrderID] = order
	for _, m := range order.Materials {
		e.addEscrow(order.PosterID, m.ItemID, m.Provided)
	}
	return *order, nil
}

func (e *WorkOrderEscrow) addEscrow(playerID, itemID string, count int) {
	bal, ok := e.escrow[playerID]
	if !ok {
		bal = make(map[string]int)
		e.escrow[playerID] = bal
	}
	bal[itemID] += count
}

func (e *WorkOrderEscrow) removeEscrow(playerID, itemID string, count int) {
	bal, ok := e.escrow[playerID]
	if !ok {
		return
	}
	bal[itemID] -= count
	if bal[itemID] <= 0 {
		delete(bal, itemID)
	}
	if len(bal) == 0 {
		delete(e.escrow, playerID)
	}
}

func (e *WorkOrderEscrow) refundEscrow(o *WorkOrder) {
	for _, m := range o.Materials {
		e.removeEscrow(o.PosterID, m.ItemID, m.Provided)
	}
}

func (e *WorkOrderEscrow) releaseLock(o *WorkOrder) {
	o.State = OrderOpen
	o.CrafterID = ""
	o.LockedUntil = time.Time{}
	o.Renewed = false
}

func (e *WorkOrderEscrow) Claim(orderID, crafterID string, at time.Time) (time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return time.Time{}, ErrOrderNotFound
	}
	switch o.State {
	case OrderHeld:
		return time.Time{}, ErrOrderLocked
	case OrderOpen:
		if !at.Before(o.ExpiresAt) {
			return time.Time{}, ErrStateConflict
		}
	default:
		return time.Time{}, ErrStateConflict
	}
	held := 0
	for _, other := range e.orders {
		if other.State == OrderHeld && other.CrafterID == crafterID {
			held++
		}
	}
	if e.cfg.MaxHeldPerCrafter > 0 && held >= e.cfg.MaxHeldPerCrafter {
		return time.Time{}, ErrCrafterQuota
	}
	o.State = OrderHeld
	o.CrafterID = crafterID
	o.LockedUntil = at.Add(e.cfg.LockTTL)
	o.Renewed = false
	return o.LockedUntil, nil
}

func (e *WorkOrderEscrow) Release(orderID, crafterID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return ErrOrderNotFound
	}
	if o.State != OrderHeld {
		return ErrStateConflict
	}
	if o.CrafterID != crafterID {
		return ErrStateConflict
	}
	e.releaseLock(o)
	return nil
}

func (e *WorkOrderEscrow) Renew(orderID, crafterID string, at time.Time) (time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return time.Time{}, ErrOrderNotFound
	}
	if o.State != OrderHeld || o.CrafterID != crafterID {
		return time.Time{}, ErrStateConflict
	}
	if o.Renewed {
		return time.Time{}, ErrRenewLimit
	}
	if at.After(o.LockedUntil) {
		return time.Time{}, ErrLockExpired
	}
	o.Renewed = true
	o.LockedUntil = at.Add(e.cfg.LockTTL)
	return o.LockedUntil, nil
}

func (e *WorkOrderEscrow) Complete(orderID, crafterID string, at time.Time) (CompleteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return CompleteResult{}, ErrOrderNotFound
	}
	if o.State != OrderHeld || o.CrafterID != crafterID {
		return CompleteResult{}, ErrStateConflict
	}
	if at.After(o.LockedUntil) {
		e.pickup[crafterID] = append(e.pickup[crafterID], orderID)
		e.releaseLock(o)
		return CompleteResult{}, ErrLockExpired
	}
	returned := make([]MaterialReturn, 0, len(o.Materials))
	for _, m := range o.Materials {
		e.removeEscrow(o.PosterID, m.ItemID, m.Provided)
		if surplus := m.Provided - m.Required; surplus > 0 {
			returned = append(returned, MaterialReturn{ItemID: m.ItemID, Count: surplus})
		}
	}
	e.fees += o.Fee
	o.State = OrderCompleted
	return CompleteResult{
		OrderID:        o.OrderID,
		CrafterID:      crafterID,
		CommissionPaid: o.Commission - o.Fee,
		Fee:            o.Fee,
		Returned:       returned,
	}, nil
}

func (e *WorkOrderEscrow) Cancel(orderID, posterID string, at time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return ErrOrderNotFound
	}
	if o.PosterID != posterID {
		return ErrNotPoster
	}
	switch o.State {
	case OrderHeld:
		return ErrOrderLocked
	case OrderOpen:
	default:
		return ErrStateConflict
	}
	e.refundEscrow(o)
	e.fees += o.Fee
	o.State = OrderCancelled
	return nil
}

func (e *WorkOrderEscrow) Expire(at time.Time) int {
	e.mu.Lock()
	defer e.mu.Unlock()

	processed := 0
	for _, o := range e.orders {
		switch o.State {
		case OrderOpen:
			if !at.Before(o.ExpiresAt) {
				e.refundEscrow(o)
				e.fees += o.Fee
				o.State = OrderExpired
				processed++
			}
		case OrderHeld:
			if !at.Before(o.ExpiresAt) {
				e.refundEscrow(o)
				e.fees += o.Fee
				o.State = OrderExpired
				o.CrafterID = ""
				o.LockedUntil = time.Time{}
				o.Renewed = false
				processed++
			} else if at.After(o.LockedUntil) {
				e.releaseLock(o)
			}
		}
	}
	return processed
}

func (e *WorkOrderEscrow) Order(orderID string) (WorkOrder, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	o, ok := e.orders[orderID]
	if !ok {
		return WorkOrder{}, false
	}
	cp := *o
	cp.Materials = append([]MaterialBatch(nil), o.Materials...)
	return cp, true
}

func (e *WorkOrderEscrow) ListByCrafter(crafterID string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	var ids []string
	for _, o := range e.orders {
		if o.State == OrderHeld && o.CrafterID == crafterID {
			ids = append(ids, o.OrderID)
		}
	}
	sort.Strings(ids)
	return ids
}

func (e *WorkOrderEscrow) EscrowOf(posterID, itemID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.escrow[posterID][itemID]
}

func (e *WorkOrderEscrow) FeesCollected() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.fees
}

func (e *WorkOrderEscrow) PendingPickup(crafterID string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	ids := append([]string(nil), e.pickup[crafterID]...)
	sort.Strings(ids)
	return ids
}

type snapshotPayload struct {
	Orders []*WorkOrder              `json:"orders"`
	Escrow map[string]map[string]int `json:"escrow"`
	Fees   int64                     `json:"fees"`
	Pickup map[string][]string       `json:"pickup"`
}

func (e *WorkOrderEscrow) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	payload := snapshotPayload{
		Orders: make([]*WorkOrder, 0, len(e.orders)),
		Escrow: make(map[string]map[string]int, len(e.escrow)),
		Fees:   e.fees,
		Pickup: make(map[string][]string, len(e.pickup)),
	}
	ids := make([]string, 0, len(e.orders))
	for id := range e.orders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cp := *e.orders[id]
		cp.Materials = append([]MaterialBatch(nil), cp.Materials...)
		payload.Orders = append(payload.Orders, &cp)
	}
	for player, bal := range e.escrow {
		cp := make(map[string]int, len(bal))
		for item, n := range bal {
			cp[item] = n
		}
		payload.Escrow[player] = cp
	}
	for crafter, list := range e.pickup {
		payload.Pickup[crafter] = append([]string(nil), list...)
	}
	return json.Marshal(payload)
}

func (e *WorkOrderEscrow) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	orders := make(map[string]*WorkOrder, len(payload.Orders))
	for _, o := range payload.Orders {
		if o == nil || o.OrderID == "" {
			return ErrBadSnapshot
		}
		switch o.State {
		case OrderOpen, OrderHeld, OrderCompleted, OrderCancelled, OrderExpired:
		default:
			return ErrBadSnapshot
		}
		if _, dup := orders[o.OrderID]; dup {
			return ErrBadSnapshot
		}
		cp := *o
		cp.Materials = append([]MaterialBatch(nil), o.Materials...)
		orders[cp.OrderID] = &cp
	}
	escrow := make(map[string]map[string]int, len(payload.Escrow))
	for player, bal := range payload.Escrow {
		cp := make(map[string]int, len(bal))
		for item, n := range bal {
			if n < 0 {
				return ErrBadSnapshot
			}
			cp[item] = n
		}
		escrow[player] = cp
	}
	pickup := make(map[string][]string, len(payload.Pickup))
	for crafter, list := range payload.Pickup {
		pickup[crafter] = append([]string(nil), list...)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.orders = orders
	e.escrow = escrow
	e.fees = payload.Fees
	e.pickup = pickup
	return nil
}
