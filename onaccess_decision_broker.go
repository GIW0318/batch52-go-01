package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	policy Policy
}

func NewOnAccessDecisionBroker() *OnAccessDecisionBroker {
	return &OnAccessDecisionBroker{}
}

func (b *OnAccessDecisionBroker) SetNow(now time.Time) {
}

func (b *OnAccessDecisionBroker) Open(cfg Policy) error {
	return errNotImplemented
}

func (b *OnAccessDecisionBroker) Submit(ev AccessEvent) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (b *OnAccessDecisionBroker) Claim(ticketID, scanner string, ttl time.Duration) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (b *OnAccessDecisionBroker) Reply(ticketID string, verdict Verdict) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

func (b *OnAccessDecisionBroker) Pending() []Ticket {
	return nil
}

func (b *OnAccessDecisionBroker) Lookup(ticketID string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (b *OnAccessDecisionBroker) Expire(now time.Time) int {
	return 0
}

func (b *OnAccessDecisionBroker) SetDefault(kind string, v Verdict) error {
	return errNotImplemented
}

func (b *OnAccessDecisionBroker) Stats() (Counters, error) {
	return Counters{}, errNotImplemented
}

func (b *OnAccessDecisionBroker) Drain(timeout time.Duration) error {
	return errNotImplemented
}

func (b *OnAccessDecisionBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (b *OnAccessDecisionBroker) Restore(data []byte) error {
	return errNotImplemented
}
