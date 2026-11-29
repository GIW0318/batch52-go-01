package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid ledger config")
	ErrInvalidContent  = errors.New("invalid content id")
	ErrInvalidKey      = errors.New("invalid key id")
	ErrInvalidTime     = errors.New("invalid timestamp")
	ErrInvalidEpoch    = errors.New("invalid epoch id")
	ErrEpochExists     = errors.New("epoch id already registered")
	ErrEpochConflict   = errors.New("epoch boundary conflicts with an existing one")
	ErrEpochNotFound   = errors.New("epoch not found")
	ErrEpochRevoked    = errors.New("epoch already revoked")
	ErrInvalidSegment  = errors.New("invalid segment range")
	ErrSegmentExists   = errors.New("segment index already registered")
	ErrSegmentOverlap  = errors.New("segment overlaps another segment")
	ErrSegmentNotFound = errors.New("segment not found")
	ErrInvalidWindow   = errors.New("invalid license window")
	ErrNoEpoch         = errors.New("no epoch covers the requested window")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// LedgerConfig fixes the number of live epochs kept per content.
type LedgerConfig struct {
	MaxEpochsPerContent int
}

// Epoch is one key generation of a content item.
type Epoch struct {
	ID        int64
	ContentID string
	KeyID     string
	NotBefore int64
	Revoked   bool
	Retired   bool
}

// Segment is one shard of the content timeline.
type Segment struct {
	ContentID string
	Index     int
	StartMs   int64
	EndMs     int64
	Open      bool
}

// Coverage is one span of a segment annotated with the epoch it needs.
type Coverage struct {
	SegmentIndex int
	EpochID      int64
	StartMs      int64
	EndMs        int64
	Decryptable  bool
}

// License is the usable window and the epochs a client needs.
type License struct {
	ContentID string
	StartMs   int64
	EndMs     int64
	EpochIDs  []int64
}

// PlanRange is one span that must be re-encrypted to the target epoch.
type PlanRange struct {
	SegmentIndex int
	StartMs      int64
	EndMs        int64
	FromEpoch    int64
	ToEpoch      int64
}

// Plan is the ordered re-encryption work list for one content item.
type Plan struct {
	ContentID string
	Target    int64
	Ranges    []PlanRange
}

// LedgerStats aggregates one content item.
type LedgerStats struct {
	Epochs    int
	Active    int
	Retired   int
	Revoked   int
	Segments  int
	Pieces    int
	Uncovered int
}

type KeyRotationLedger struct {
	cfg LedgerConfig
}

func NewKeyRotationLedger(cfg LedgerConfig) (*KeyRotationLedger, error) {
	return nil, errNotImplemented
}

func (l *KeyRotationLedger) AddEpoch(contentID string, epochID int64, keyID string, notBefore int64) error {
	return errNotImplemented
}

func (l *KeyRotationLedger) Rotate(contentID, keyID string, at int64) (int64, error) {
	return 0, errNotImplemented
}

func (l *KeyRotationLedger) EpochAt(contentID string, at int64) (Epoch, bool) {
	return Epoch{}, false
}

func (l *KeyRotationLedger) Epochs(contentID string) []Epoch {
	return nil
}

func (l *KeyRotationLedger) AddSegment(contentID string, index int, startMs, endMs int64) error {
	return errNotImplemented
}

func (l *KeyRotationLedger) OpenSegment(contentID string, index int, startMs int64) error {
	return errNotImplemented
}

func (l *KeyRotationLedger) CloseSegment(contentID string, index int, endMs int64) error {
	return errNotImplemented
}

func (l *KeyRotationLedger) SegmentCoverage(contentID string) ([]Coverage, error) {
	return nil, errNotImplemented
}

func (l *KeyRotationLedger) LicenseWindow(contentID string, startMs, endMs int64) (License, error) {
	return License{}, errNotImplemented
}

func (l *KeyRotationLedger) Revoke(contentID string, epochID int64) error {
	return errNotImplemented
}

func (l *KeyRotationLedger) ReencryptPlan(contentID string, targetEpoch int64) (Plan, error) {
	return Plan{}, errNotImplemented
}

func (l *KeyRotationLedger) Stats(contentID string) LedgerStats {
	return LedgerStats{}
}

func (l *KeyRotationLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *KeyRotationLedger) Restore(data []byte) error {
	return errNotImplemented
}
