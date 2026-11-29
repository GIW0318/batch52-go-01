package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidMaster        = errors.New("invalid master identity")
	ErrInvalidPriorityRange = errors.New("invalid priority range")
	ErrUnpinnedMaster       = errors.New("master is not pinned or leaves its allowed priority range")
	ErrNoSelection          = errors.New("no master clock is selected")
	ErrForeignSync          = errors.New("sync message does not belong to the selected master")
	ErrSequenceRegression   = errors.New("sync sequence moved backwards")
	ErrOffsetTooLarge       = errors.New("offset exceeds the tenant gate")
	ErrInvalidTenant        = errors.New("invalid tenant")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// GuardConfig carries the stability and offset limits of the slave clock.
type GuardConfig struct {
	StablePeriods   int
	MaxOffset       time.Duration
	MaxStep         time.Duration
	AnnounceTimeout time.Duration
}

// MasterIdentity names one grandmaster candidate.
type MasterIdentity struct {
	ClockID string
	PortID  int
}

// AllowEntry pins one master clock and its allowed priority range.
type AllowEntry struct {
	ClockID     string
	MinPriority int
	MaxPriority int
	Tenant      string
}

// Announce is one received announce message.
type Announce struct {
	Master        MasterIdentity
	GrandmasterID string
	Priority1     int
	ClockClass    int
	Accuracy      int
	Priority2     int
	StepsRemoved  int
	UTCValid      bool
	UTCOffset     int
	ReceivedAt    time.Time
}

// SyncMessage is one received sync or follow up message.
type SyncMessage struct {
	Master        MasterIdentity
	SequenceID    uint32
	PreciseOrigin time.Time
	ReceivedAt    time.Time
}

// Selection is the effective master clock after one announcement.
type Selection struct {
	Master MasterIdentity
	Reason string
	Stable bool
}

// OffsetVerdict is the outcome of one local clock adjustment request.
type OffsetVerdict struct {
	Accepted bool
	Step     time.Duration
	Reason   string
}

// MasterState is the readable projection of one pinned master clock.
type MasterState struct {
	Master      MasterIdentity
	Priority    int
	StableCount int
	UTCOffset   int
	Holding     bool
	Announces   int
}

// PtpMasterGuard evaluates master clocks on the slave side.
type PtpMasterGuard struct {
	cfg GuardConfig
	mu  sync.Mutex
}

// NewPtpMasterGuard builds a guard with the given stability and offset limits.
func NewPtpMasterGuard(cfg GuardConfig) *PtpMasterGuard {
	return &PtpMasterGuard{cfg: cfg}
}

// SetNow injects the clock used for announce ageing.
func (g *PtpMasterGuard) SetNow(now time.Time) {
}

// Pin registers one master clock and its allowed priority range.
func (g *PtpMasterGuard) Pin(e AllowEntry) error {
	return errNotImplemented
}

// Unpin removes one master clock from the allow list.
func (g *PtpMasterGuard) Unpin(clockID string) error {
	return errNotImplemented
}

// IngestAnnounce evaluates one announce message against the pinned masters.
func (g *PtpMasterGuard) IngestAnnounce(a Announce) (Selection, error) {
	return Selection{}, errNotImplemented
}

// Select returns the currently effective master clock.
func (g *PtpMasterGuard) Select() (Selection, error) {
	return Selection{}, errNotImplemented
}

// CheckSync validates one sync message against the selected master.
func (g *PtpMasterGuard) CheckSync(s SyncMessage) (bool, error) {
	return false, errNotImplemented
}

// GuardOffset decides whether a local clock offset may be applied.
func (g *PtpMasterGuard) GuardOffset(tenant string, offset time.Duration) (OffsetVerdict, error) {
	return OffsetVerdict{}, errNotImplemented
}

// EnterHold puts one tenant into holdover mode.
func (g *PtpMasterGuard) EnterHold(tenant string) error {
	return errNotImplemented
}

// State returns the stored state of one pinned master clock.
func (g *PtpMasterGuard) State(clockID string) (MasterState, bool) {
	return MasterState{}, false
}

// Snapshot serialises masters, selection and offset evidence.
func (g *PtpMasterGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces masters, selection and offset evidence.
func (g *PtpMasterGuard) Restore(data []byte) error {
	return errNotImplemented
}
