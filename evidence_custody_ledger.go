package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSource     = errors.New("custody: source is required")
	ErrInvalidCollector  = errors.New("custody: collector is required")
	ErrEmptyEvidence     = errors.New("custody: evidence content is required")
	ErrInvalidLocation   = errors.New("custody: storage location is required")
	ErrInvalidSealDigest = errors.New("custody: seal digest is required")
	ErrEvidenceNotFound  = errors.New("custody: evidence not found")
	ErrInvalidState      = errors.New("custody: operation not allowed in current state")
	ErrNotHolder         = errors.New("custody: caller is not the current holder")
	ErrInvalidRecipient  = errors.New("custody: transfer recipient is required")
	ErrTransferPending   = errors.New("custody: a transfer is already pending")
	ErrTransferNotFound  = errors.New("custody: transfer not found")
	ErrEvidenceUnusable  = errors.New("custody: evidence is not usable")
	ErrLoanTooLong       = errors.New("custody: loan exceeds the configured maximum")
	ErrRetentionNotMet   = errors.New("custody: retention period has not elapsed")
	ErrEvidenceDestroyed = errors.New("custody: evidence is destroyed")
	ErrBadSnapshot       = errors.New("custody: malformed snapshot payload")
)

const (
	EvidenceAcquired  = "acquired"
	EvidenceSealed    = "sealed"
	EvidenceOnLoan    = "on_loan"
	EvidenceFrozen    = "frozen"
	EvidenceSuspect   = "suspect"
	EvidenceDestroyed = "destroyed"

	TransferPending   = "pending"
	TransferConfirmed = "confirmed"
	TransferRejected  = "rejected"
)

// CustodyConfig bounds retention, loan length and concurrent loans.
type CustodyConfig struct {
	Retention    time.Duration
	MaxLoan      time.Duration
	MaxOpenLoans int
}

// FileEntry is the digest of one logical file inside an evidence bundle.
type FileEntry struct {
	Name   string
	Digest string
	Size   int64
}

// Acquisition describes how evidence entered custody.
type Acquisition struct {
	Source     string
	Collector  string
	AcquiredAt time.Time
	Content    []byte
	Files      []FileEntry
	Container  string
}

// Evidence is one exhibit and its current custody state.
type Evidence struct {
	ID             string
	Source         string
	Collector      string
	AcquiredAt     time.Time
	ContentDigest  string
	SealDigest     string
	Location       string
	State          string
	Holder         string
	ChainBroken    bool
	Usable         bool
	RetentionUntil time.Time
	Files          []FileEntry
	ManifestDigest string
	DestroyedAt    time.Time
}

// CustodyEvent is one append-only entry of the custody chain.
type CustodyEvent struct {
	Kind   string
	Actor  string
	At     time.Time
	Detail string
	Digest string
}

// Transfer is one two-party handover awaiting the receiver confirmation.
type Transfer struct {
	ID           string
	EvidenceID   string
	From         string
	To           string
	RequestedAt  time.Time
	ConfirmedAt  time.Time
	State        string
	RejectReason string
}

// Loan records a temporary release of evidence.
type Loan struct {
	EvidenceID string
	Holder     string
	Purpose    string
	ReleasedAt time.Time
	DueAt      time.Time
	ReturnedAt time.Time
	Overdue    bool
}

// VerifyResult reports the digest comparison and the first differing offset.
type VerifyResult struct {
	Match      bool
	Expected   string
	Actual     string
	FirstDiff  int
	Incomplete bool
}

// Destruction is the certificate kept after an exhibit is destroyed.
type Destruction struct {
	EvidenceID  string
	Actor       string
	At          time.Time
	Digest      string
	Certificate string
}

type EvidenceCustodyLedger struct {
	cfg CustodyConfig
}

func NewEvidenceCustodyLedger(cfg CustodyConfig) *EvidenceCustodyLedger {
	return &EvidenceCustodyLedger{cfg: cfg}
}

func (l *EvidenceCustodyLedger) Acquire(req Acquisition) (Evidence, error) {
	return Evidence{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Seal(evidenceID, sealDigest, location string, at time.Time) (Evidence, error) {
	return Evidence{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Transfer(evidenceID, from, to string, at time.Time) (Transfer, error) {
	return Transfer{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) ConfirmTransfer(transferID, holder string, at time.Time) (Transfer, error) {
	return Transfer{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) RejectTransfer(transferID, holder, reason string, at time.Time) error {
	return errNotImplemented
}

func (l *EvidenceCustodyLedger) Verify(evidenceID string, content []byte) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Release(evidenceID, holder, purpose string, at, dueAt time.Time) (Loan, error) {
	return Loan{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Return(evidenceID, holder string, at time.Time) (Evidence, error) {
	return Evidence{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Overdue(now time.Time) []Evidence {
	return nil
}

func (l *EvidenceCustodyLedger) Destroy(evidenceID, actor string, at time.Time) (Destruction, error) {
	return Destruction{}, errNotImplemented
}

func (l *EvidenceCustodyLedger) Get(evidenceID string) (Evidence, bool) {
	return Evidence{}, false
}

func (l *EvidenceCustodyLedger) Chain(evidenceID string) []CustodyEvent {
	return nil
}

func (l *EvidenceCustodyLedger) PendingTransfers() []Transfer {
	return nil
}

func (l *EvidenceCustodyLedger) ReportUnregisteredTransfer(evidenceID, note string, at time.Time) error {
	return errNotImplemented
}

func (l *EvidenceCustodyLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *EvidenceCustodyLedger) Restore(data []byte) error {
	return errNotImplemented
}
