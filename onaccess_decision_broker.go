package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPolicy  = errors.New("invalid broker policy")
	ErrInvalidEvent   = errors.New("invalid access event")
	ErrDraining       = errors.New("broker is draining")
	ErrTicketNotFound = errors.New("ticket not found")
	ErrTicketClaimed  = errors.New("ticket already claimed")
	ErrTicketClosed   = errors.New("ticket already closed")
	ErrNotClaimed     = errors.New("ticket has no live claim")
	ErrNotClaimer     = errors.New("reply from a scanner that does not own the claim")
	ErrInvalidTTL     = errors.New("invalid claim ttl")
	ErrInvalidVerdict = errors.New("invalid verdict")
	ErrInvalidDefault = errors.New("invalid default verdict")
	ErrTenantLimit    = errors.New("tenant open ticket limit reached")
	ErrQueueFull      = errors.New("ticket queue is full")
	ErrInvalidTimeout = errors.New("invalid drain timeout")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	ActionAllow          = "allow"
	ActionDeny           = "deny"
	ActionAllowUnchecked = "allow_unchecked"

	TicketOpen    = "open"
	TicketClaimed = "claimed"
	TicketDecided = "decided"
	TicketExpired = "expired"
)

// Policy is the admission and timing policy of the broker.
type Policy struct {
	TTL              time.Duration
	ClaimTTL         time.Duration
	MaxOpenPerTenant int
	MaxQueue         int
	DecisionTTL      time.Duration
	Defaults         map[string]Verdict
}

// AccessEvent is one intercepted file access.
type AccessEvent struct {
	Object string
	Tenant string
	Kind   string
	At     time.Time
	Seq    int64
}

// Verdict is the scanner conclusion for one ticket.
type Verdict struct {
	Action  string
	Reason  string
	Scanner string
}

// Ticket is one pending or settled decision.
type Ticket struct {
	ID         string
	Object     string
	Tenant     string
	Kind       string
	State      string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	ClaimedBy  string
	ClaimUntil time.Time
	Waiters    int
	Verdict    Verdict
}

// Outcome is the answer handed back for one decided ticket.
type Outcome struct {
	TicketID  string
	Action    string
	Reason    string
	Waiters   int
	Duplicate bool
	Defaulted bool
}

// Counters is the cumulative broker ledger.
type Counters struct {
	Submitted int
	Coalesced int
	Claimed   int
	Decided   int
	Defaulted int
	Denied    int
	Rejected  int
}

// OnAccessDecisionBroker turns access events into scanner tickets.
type OnAccessDecisionBroker struct {
	mu sync.Mutex

	opened   bool
	policy   Policy
	now      time.Time
	nowSet   bool
	draining bool

	defaults map[string]Verdict
	tickets  map[string]*Ticket
	active   map[string]string
	tenants  map[string]int
	counters Counters
	nextID   uint64
}

const snapshotVersion = 1

type brokerSnapshot struct {
	Version      int                `json:"version"`
	Draining     bool               `json:"draining"`
	Defaults     map[string]Verdict `json:"defaults"`
	Counters     Counters           `json:"counters"`
	NextSequence uint64             `json:"next_sequence"`
	Tickets      []Ticket           `json:"tickets"`
}

func NewOnAccessDecisionBroker() *OnAccessDecisionBroker {
	return &OnAccessDecisionBroker{
		defaults: make(map[string]Verdict),
		tickets:  make(map[string]*Ticket),
		active:   make(map[string]string),
		tenants:  make(map[string]int),
	}
}

func (b *OnAccessDecisionBroker) SetNow(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.now = now
	b.nowSet = true
}

func (b *OnAccessDecisionBroker) Open(cfg Policy) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := validatePolicy(cfg); err != nil {
		return err
	}

	b.policy = cfg
	b.policy.Defaults = cloneDefaults(cfg.Defaults)
	b.defaults = cloneDefaults(cfg.Defaults)
	b.tickets = make(map[string]*Ticket)
	b.active = make(map[string]string)
	b.tenants = make(map[string]int)
	b.counters = Counters{}
	b.nextID = 0
	b.draining = false
	b.opened = true
	return nil
}

func (b *OnAccessDecisionBroker) Submit(ev AccessEvent) (Ticket, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return Ticket{}, ErrInvalidPolicy
	}
	if b.draining {
		b.counters.Rejected++
		return Ticket{}, ErrDraining
	}
	if strings.TrimSpace(ev.Object) == "" || strings.TrimSpace(ev.Tenant) == "" || strings.TrimSpace(ev.Kind) == "" {
		b.counters.Rejected++
		return Ticket{}, ErrInvalidEvent
	}

	now := b.currentTimeLocked()
	b.expireDueLocked(now)

	if ticketID, ok := b.active[ev.Object]; ok {
		ticket := b.tickets[ticketID]
		ticket.Waiters++
		b.counters.Submitted++
		b.counters.Coalesced++
		return *ticket, nil
	}

	if len(b.active) >= b.policy.MaxQueue {
		b.counters.Rejected++
		return Ticket{}, ErrQueueFull
	}
	if b.tenants[ev.Tenant] >= b.policy.MaxOpenPerTenant {
		b.counters.Rejected++
		return Ticket{}, ErrTenantLimit
	}

	id := b.newTicketIDLocked()
	ticket := &Ticket{
		ID:        id,
		Object:    ev.Object,
		Tenant:    ev.Tenant,
		Kind:      ev.Kind,
		State:     TicketOpen,
		CreatedAt: now,
		ExpiresAt: now.Add(b.policy.TTL),
		Waiters:   1,
	}
	b.tickets[id] = ticket
	b.active[ticket.Object] = id
	b.tenants[ticket.Tenant]++
	b.counters.Submitted++
	return *ticket, nil
}

func (b *OnAccessDecisionBroker) Claim(ticketID, scanner string, ttl time.Duration) (Ticket, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return Ticket{}, ErrInvalidPolicy
	}
	if ttl <= 0 {
		return Ticket{}, ErrInvalidTTL
	}
	if strings.TrimSpace(scanner) == "" {
		return Ticket{}, ErrInvalidEvent
	}

	now := b.currentTimeLocked()
	b.expireDueLocked(now)

	ticket, ok := b.tickets[ticketID]
	if !ok {
		return Ticket{}, ErrTicketNotFound
	}
	if !isActive(ticket.State) {
		return Ticket{}, ErrTicketClosed
	}
	if ticket.State == TicketClaimed && now.Before(ticket.ClaimUntil) {
		return Ticket{}, ErrTicketClaimed
	}

	ticket.State = TicketClaimed
	ticket.ClaimedBy = scanner
	ticket.ClaimUntil = now.Add(ttl)
	b.counters.Claimed++
	return *ticket, nil
}

func (b *OnAccessDecisionBroker) Reply(ticketID string, verdict Verdict) (Outcome, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return Outcome{}, ErrInvalidPolicy
	}

	now := b.currentTimeLocked()
	b.expireDueLocked(now)

	ticket, ok := b.tickets[ticketID]
	if !ok {
		return Outcome{}, ErrTicketNotFound
	}
	if ticket.State == TicketDecided {
		return duplicateOutcome(ticket), nil
	}
	if !isActive(ticket.State) {
		return Outcome{}, ErrTicketClosed
	}
	if !validVerdict(verdict) {
		return Outcome{}, ErrInvalidVerdict
	}
	if ticket.State != TicketClaimed || ticket.ClaimedBy == "" {
		return Outcome{}, ErrNotClaimed
	}
	if !now.Before(ticket.ClaimUntil) {
		return Outcome{}, ErrNotClaimed
	}
	if verdict.Scanner != ticket.ClaimedBy {
		return Outcome{}, ErrNotClaimer
	}

	b.finishWithScannerLocked(ticket, verdict)
	return Outcome{
		TicketID: ticket.ID,
		Action:   ticket.Verdict.Action,
		Reason:   ticket.Verdict.Reason,
		Waiters:  ticket.Waiters,
	}, nil
}

func (b *OnAccessDecisionBroker) Pending() []Ticket {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return nil
	}
	b.expireDueLocked(b.currentTimeLocked())

	pending := make([]Ticket, 0, len(b.active))
	for _, id := range b.active {
		pending = append(pending, *b.tickets[id])
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].CreatedAt.Equal(pending[j].CreatedAt) {
			return pending[i].ID < pending[j].ID
		}
		return pending[i].CreatedAt.Before(pending[j].CreatedAt)
	})
	return pending
}

func (b *OnAccessDecisionBroker) Lookup(ticketID string) (Ticket, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return Ticket{}, ErrInvalidPolicy
	}
	b.expireDueLocked(b.currentTimeLocked())

	ticket, ok := b.tickets[ticketID]
	if !ok {
		return Ticket{}, ErrTicketNotFound
	}
	return *ticket, nil
}

func (b *OnAccessDecisionBroker) Expire(now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return 0
	}
	return b.expireDueLocked(now)
}

func (b *OnAccessDecisionBroker) SetDefault(kind string, v Verdict) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(kind) == "" || !validDefault(v) {
		return ErrInvalidDefault
	}
	if b.defaults == nil {
		b.defaults = make(map[string]Verdict)
	}
	b.defaults[kind] = v
	return nil
}

func (b *OnAccessDecisionBroker) Stats() (Counters, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return Counters{}, ErrInvalidPolicy
	}
	b.expireDueLocked(b.currentTimeLocked())
	return b.counters, nil
}

func (b *OnAccessDecisionBroker) Drain(timeout time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return ErrInvalidPolicy
	}
	if timeout <= 0 {
		return ErrInvalidTimeout
	}

	b.draining = true
	for _, ticket := range b.tickets {
		if isActive(ticket.State) {
			b.finishWithDefaultLocked(ticket)
		}
	}
	return nil
}

func (b *OnAccessDecisionBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return nil, ErrInvalidPolicy
	}
	b.expireDueLocked(b.currentTimeLocked())

	snap := brokerSnapshot{
		Version:      snapshotVersion,
		Draining:     b.draining,
		Defaults:     cloneDefaults(b.defaults),
		Counters:     b.counters,
		NextSequence: b.nextID,
		Tickets:      make([]Ticket, 0, len(b.tickets)),
	}
	for _, ticket := range b.tickets {
		snap.Tickets = append(snap.Tickets, *ticket)
	}
	sort.Slice(snap.Tickets, func(i, j int) bool {
		return snap.Tickets[i].ID < snap.Tickets[j].ID
	})

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (b *OnAccessDecisionBroker) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.opened {
		return ErrInvalidPolicy
	}

	var snap brokerSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snap.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, snap.Version)
	}
	if snap.Counters.Submitted < 0 || snap.Counters.Coalesced < 0 || snap.Counters.Claimed < 0 ||
		snap.Counters.Decided < 0 || snap.Counters.Defaulted < 0 || snap.Counters.Denied < 0 || snap.Counters.Rejected < 0 {
		return fmt.Errorf("%w: negative counter", ErrBadSnapshot)
	}
	if err := validateDefaults(snap.Defaults); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	tickets := make(map[string]*Ticket, len(snap.Tickets))
	active := make(map[string]string)
	tenants := make(map[string]int)
	for _, item := range snap.Tickets {
		ticket := item
		if !validTicketForRestore(ticket) {
			return fmt.Errorf("%w: invalid ticket %q", ErrBadSnapshot, ticket.ID)
		}
		if _, exists := tickets[ticket.ID]; exists {
			return fmt.Errorf("%w: duplicate ticket id %q", ErrBadSnapshot, ticket.ID)
		}
		if isActive(ticket.State) {
			if previous, exists := active[ticket.Object]; exists {
				return fmt.Errorf("%w: duplicate active object %q (%s, %s)", ErrBadSnapshot, ticket.Object, previous, ticket.ID)
			}
			active[ticket.Object] = ticket.ID
			tenants[ticket.Tenant]++
		}
		tickets[ticket.ID] = &ticket
	}

	b.tickets = tickets
	b.active = active
	b.tenants = tenants
	b.defaults = cloneDefaults(snap.Defaults)
	b.policy.Defaults = cloneDefaults(snap.Defaults)
	b.counters = snap.Counters
	b.draining = snap.Draining
	b.nextID = snap.NextSequence
	return nil
}

func validatePolicy(cfg Policy) error {
	if cfg.TTL <= 0 {
		return fmt.Errorf("%w: ttl must be positive", ErrInvalidPolicy)
	}
	if cfg.ClaimTTL <= 0 {
		return fmt.Errorf("%w: claim ttl must be positive", ErrInvalidPolicy)
	}
	if cfg.MaxOpenPerTenant <= 0 {
		return fmt.Errorf("%w: per-tenant limit must be positive", ErrInvalidPolicy)
	}
	if cfg.MaxQueue <= 0 {
		return fmt.Errorf("%w: queue limit must be positive", ErrInvalidPolicy)
	}
	for kind, verdict := range cfg.Defaults {
		if strings.TrimSpace(kind) == "" || !validDefault(verdict) {
			return fmt.Errorf("%w: invalid default for %q", ErrInvalidPolicy, kind)
		}
	}
	return nil
}

func validateDefaults(defaults map[string]Verdict) error {
	for kind, verdict := range defaults {
		if strings.TrimSpace(kind) == "" || !validDefault(verdict) {
			return fmt.Errorf("invalid default for %q", kind)
		}
	}
	return nil
}

func validDefault(v Verdict) bool {
	return v.Action == ActionDeny || v.Action == ActionAllowUnchecked
}

func validVerdict(v Verdict) bool {
	return v.Action == ActionAllow || v.Action == ActionDeny || v.Action == ActionAllowUnchecked
}

func cloneDefaults(src map[string]Verdict) map[string]Verdict {
	dst := make(map[string]Verdict, len(src))
	for kind, verdict := range src {
		dst[kind] = verdict
	}
	return dst
}

func isActive(state string) bool {
	return state == TicketOpen || state == TicketClaimed
}

func validTicketForRestore(t Ticket) bool {
	if strings.TrimSpace(t.ID) == "" || strings.TrimSpace(t.Object) == "" || strings.TrimSpace(t.Tenant) == "" || strings.TrimSpace(t.Kind) == "" {
		return false
	}
	if t.Waiters < 1 {
		return false
	}
	switch t.State {
	case TicketOpen:
		return !t.ExpiresAt.IsZero()
	case TicketClaimed:
		return !t.ExpiresAt.IsZero() && strings.TrimSpace(t.ClaimedBy) != "" && !t.ClaimUntil.IsZero()
	case TicketDecided:
		return validVerdict(t.Verdict)
	case TicketExpired:
		return validDefault(t.Verdict)
	default:
		return false
	}
}

func (b *OnAccessDecisionBroker) currentTimeLocked() time.Time {
	if b.nowSet {
		return b.now
	}
	return time.Now()
}

func (b *OnAccessDecisionBroker) newTicketIDLocked() string {
	for {
		b.nextID++
		id := fmt.Sprintf("ticket-%016d", b.nextID)
		if _, exists := b.tickets[id]; !exists {
			return id
		}
	}
}

func (b *OnAccessDecisionBroker) expireDueLocked(now time.Time) int {
	expired := 0
	for _, ticket := range b.tickets {
		if !isActive(ticket.State) {
			continue
		}
		if !now.Before(ticket.ExpiresAt) {
			b.finishWithDefaultLocked(ticket)
			expired++
			continue
		}
		if ticket.State == TicketClaimed && !now.Before(ticket.ClaimUntil) {
			ticket.State = TicketOpen
			ticket.ClaimedBy = ""
			ticket.ClaimUntil = time.Time{}
		}
	}
	return expired
}

func (b *OnAccessDecisionBroker) finishWithDefaultLocked(ticket *Ticket) {
	if !isActive(ticket.State) {
		return
	}
	verdict, ok := b.defaults[ticket.Kind]
	if !ok {
		verdict = Verdict{Action: ActionDeny, Reason: "no default verdict configured"}
	}

	b.deactivateLocked(ticket)
	ticket.State = TicketExpired
	ticket.Verdict = verdict
	ticket.ClaimUntil = time.Time{}
	b.counters.Defaulted++
	if verdict.Action == ActionDeny {
		b.counters.Denied++
	}
}

func (b *OnAccessDecisionBroker) finishWithScannerLocked(ticket *Ticket, verdict Verdict) {
	b.deactivateLocked(ticket)
	ticket.State = TicketDecided
	ticket.Verdict = verdict
	ticket.ClaimUntil = time.Time{}
	b.counters.Decided++
	if verdict.Action == ActionDeny {
		b.counters.Denied++
	}
}

func (b *OnAccessDecisionBroker) deactivateLocked(ticket *Ticket) {
	if b.active[ticket.Object] == ticket.ID {
		delete(b.active, ticket.Object)
	}
	if count := b.tenants[ticket.Tenant]; count <= 1 {
		delete(b.tenants, ticket.Tenant)
	} else {
		b.tenants[ticket.Tenant] = count - 1
	}
}

func duplicateOutcome(ticket *Ticket) Outcome {
	return Outcome{
		TicketID:  ticket.ID,
		Action:    ticket.Verdict.Action,
		Reason:    ticket.Verdict.Reason,
		Waiters:   ticket.Waiters,
		Duplicate: true,
	}
}
