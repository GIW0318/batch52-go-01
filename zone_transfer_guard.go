package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidZonePolicy  = errors.New("invalid zone policy")
	ErrTransferDenied     = errors.New("zone transfer denied")
	ErrKeyMismatch        = errors.New("transfer key does not match the zone policy")
	ErrIncrementalDenied  = errors.New("incremental transfer is not enabled for this zone")
	ErrTicketNotFound     = errors.New("transfer ticket not found")
	ErrTicketUsed         = errors.New("transfer ticket already consumed")
	ErrTicketQueued       = errors.New("transfer ticket is still queued behind an active transfer")
	ErrNonMonotonicSerial = errors.New("end serial precedes start serial")
	ErrRecordBudget       = errors.New("record budget exceeded")
	ErrByteBudget         = errors.New("byte budget exceeded")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// GuardConfig carries the hard transfer budgets shared by every zone.
type GuardConfig struct {
	MaxRecordsPerTransfer int
	MaxBytesPerTransfer   int
	PerClientConcurrency  int
	HistoryLimit          int
}

// ZonePolicy is the admission policy of one zone.
type ZonePolicy struct {
	Zone               string
	AllowedPrefixes    []string
	KeyName            string
	IncrementalAllowed bool
	MaxRecords         int
}

// Ticket is the one shot authorisation handed to an allowed client.
type Ticket struct {
	ID          string
	Zone        string
	Client      string
	Incremental bool
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Used        bool
	Queued      bool
}

// TransferState is the live counter bundle of one running transfer.
type TransferState struct {
	TicketID       string
	Zone           string
	Client         string
	Records        int
	Bytes          int
	Incremental    bool
	StartSerial    uint32
	Finished       bool
	Aborted        string
	KeyGenerations []uint32
}

// TransferResult is the closed record of one transfer.
type TransferResult struct {
	TicketID string
	Zone     string
	Client   string
	Records  int
	Bytes    int
	Outcome  string
	Reason   string
}

// DeltaCheck is the verdict of an incremental serial window.
type DeltaCheck struct {
	Monotonic bool
	Fallback  bool
	Reason    string
}

// ZoneTransferGuard authorises and meters zone transfers.
type ZoneTransferGuard struct {
	cfg GuardConfig
	mu  sync.Mutex
}

// NewZoneTransferGuard builds a guard with the given hard budgets.
func NewZoneTransferGuard(cfg GuardConfig) *ZoneTransferGuard {
	return &ZoneTransferGuard{cfg: cfg}
}

// SetNow injects the clock used for ticket expiry.
func (g *ZoneTransferGuard) SetNow(now time.Time) {
}

// SetZonePolicy registers or replaces the policy of one zone.
func (g *ZoneTransferGuard) SetZonePolicy(p ZonePolicy) error {
	return errNotImplemented
}

// Authorize validates the client and key and issues a one shot ticket.
func (g *ZoneTransferGuard) Authorize(zone, client, keyName string, incremental bool, at time.Time) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// Begin opens the transfer stream behind one ticket.
func (g *ZoneTransferGuard) Begin(ticketID string, startSerial uint32) (TransferState, error) {
	return TransferState{}, errNotImplemented
}

// Append adds records and bytes to a running transfer.
func (g *ZoneTransferGuard) Append(ticketID string, records, bytes int) (TransferState, error) {
	return TransferState{}, errNotImplemented
}

// Finish closes a transfer and advances the zone serial watermark.
func (g *ZoneTransferGuard) Finish(ticketID string, endSerial uint32) (TransferResult, error) {
	return TransferResult{}, errNotImplemented
}

// VerifyDelta checks the monotonicity of an incremental serial window.
func (g *ZoneTransferGuard) VerifyDelta(zone string, startSerial, endSerial uint32) (DeltaCheck, error) {
	return DeltaCheck{}, errNotImplemented
}

// RotateKey records a key generation switch point inside a running transfer.
func (g *ZoneTransferGuard) RotateKey(ticketID string, generation uint32) error {
	return errNotImplemented
}

// History returns the most recent transfer results of one zone.
func (g *ZoneTransferGuard) History(zone string) []TransferResult {
	return nil
}

// ActiveStreams returns how many transfers are currently running.
func (g *ZoneTransferGuard) ActiveStreams() int {
	return 0
}

// Snapshot serialises policies, serial watermarks and live tickets.
func (g *ZoneTransferGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces policies, serial watermarks and live tickets.
func (g *ZoneTransferGuard) Restore(data []byte) error {
	return errNotImplemented
}
