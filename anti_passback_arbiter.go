package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant      = errors.New("tenant does not match the loaded deck")
	ErrInvalidZone        = errors.New("zone definition is invalid")
	ErrDuplicateZone      = errors.New("zone id is defined twice")
	ErrUnknownZone        = errors.New("zone is not configured")
	ErrInvalidMode        = errors.New("anti passback mode is not supported")
	ErrCapacityBelowUsage = errors.New("zone capacity is below current occupancy")
	ErrInvalidEvent       = errors.New("badge event is incomplete")
	ErrInvalidDirection   = errors.New("direction must be in or out")
	ErrInvalidCardStatus  = errors.New("card status is not supported")
	ErrCardUnknown        = errors.New("card has never been presented")
	ErrNotPresent         = errors.New("card is not inside any zone")
	ErrInvalidPermit      = errors.New("escort permit request is invalid")
	ErrInvalidReason      = errors.New("reset reason must not be blank")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	DirectionIn  = "in"
	DirectionOut = "out"

	ModeHard = "hard"
	ModeSoft = "soft"

	CardActive  = "active"
	CardBlocked = "blocked"
	CardLost    = "lost"
)

// Verdict reasons for rejected or flagged swipes.
const (
	ReasonCardBlocked       = "card_blocked"
	ReasonPassback          = "passback"
	ReasonNoEntry           = "no_entry"
	ReasonZoneFull          = "zone_full"
	ReasonEscortRequired    = "escort_required"
	ReasonEscortUnavailable = "escort_unavailable"
	ReasonEscortExpired     = "escort_expired"
)

// ArbiterConfig holds the default anti passback mode for zones without a rule.
type ArbiterConfig struct {
	DefaultMode string
}

// Zone is one controlled area.
type Zone struct {
	ID             string
	Capacity       int
	EscortRequired bool
}

// Rule overrides the anti passback mode of a zone at load time.
type Rule struct {
	Zone string
	Mode string
}

// BadgeEvent is one badge reader sample.
type BadgeEvent struct {
	EventID   string
	Tenant    string
	CardID    string
	Zone      string
	Direction string
	Status    string
	At        time.Time
}

// Verdict is the decision for a single badge event.
type Verdict struct {
	EventID   string
	CardID    string
	Zone      string
	Direction string
	Allowed   bool
	Reason    string
	Violation bool
	Occupancy int
}

// Usage reports the live occupancy of a zone.
type Usage struct {
	Zone     string
	Count    int
	Capacity int
	Mode     string
}

// Permit authorises one visitor to enter a zone with an escort.
type Permit struct {
	CardID    string
	Zone      string
	Escorter  string
	ExpiresAt time.Time
}

// Delta is the difference between the arbiter count and a supplied count.
type Delta struct {
	Zone     string
	Expected int
	Actual   int
	Diff     int
}

type AntiPassbackArbiter struct {
	cfg ArbiterConfig
}

func NewAntiPassbackArbiter(cfg ArbiterConfig) *AntiPassbackArbiter {
	return &AntiPassbackArbiter{cfg: cfg}
}

func (a *AntiPassbackArbiter) SetNow(now time.Time) {
}

func (a *AntiPassbackArbiter) Load(tenant string, zones []Zone, rules []Rule) error {
	return errNotImplemented
}

func (a *AntiPassbackArbiter) Swipe(ev BadgeEvent) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (a *AntiPassbackArbiter) Where(cardID string) (Zone, error) {
	return Zone{}, errNotImplemented
}

func (a *AntiPassbackArbiter) Occupancy(zone string) (Usage, error) {
	return Usage{}, errNotImplemented
}

func (a *AntiPassbackArbiter) SetMode(zone, mode string) error {
	return errNotImplemented
}

func (a *AntiPassbackArbiter) Grant(cardID, zone, escorter string, ttl time.Duration) (Permit, error) {
	return Permit{}, errNotImplemented
}

func (a *AntiPassbackArbiter) Reset(cardID, reason string) error {
	return errNotImplemented
}

func (a *AntiPassbackArbiter) Reconcile(counts map[string]int) ([]Delta, error) {
	return nil, errNotImplemented
}

func (a *AntiPassbackArbiter) Sweep(now time.Time) int {
	return 0
}

func (a *AntiPassbackArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *AntiPassbackArbiter) Restore(data []byte) error {
	return errNotImplemented
}
