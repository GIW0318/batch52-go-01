package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant      = errors.New("invalid tenant")
	ErrInvalidSubject     = errors.New("invalid subject")
	ErrAccountNotFound    = errors.New("account not found")
	ErrAccountExists      = errors.New("account already registered")
	ErrSameSubject        = errors.New("primary and secondary subjects must differ")
	ErrEvidenceRequired   = errors.New("merge evidence required")
	ErrApproverRequired   = errors.New("approver required")
	ErrMergeNotFound      = errors.New("merge not found")
	ErrMergeState         = errors.New("merge is not in the required state")
	ErrMergeInProgress    = errors.New("account is part of another open merge")
	ErrMergeConflict      = errors.New("merge rejected by credential conflict")
	ErrRevertWindowClosed = errors.New("revert window closed")
	ErrReasonRequired     = errors.New("reason required")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Merge lifecycle states.
const (
	StateProposed = "proposed"
	StateApproved = "approved"
	StateExecuted = "executed"
	StateReverted = "reverted"
)

// Event kinds recorded in the journal.
const (
	EventRegistered = "registered"
	EventProposed   = "proposed"
	EventApproved   = "approved"
	EventExecuted   = "executed"
	EventReverted   = "reverted"
)

// Defaults applied when the journal configuration leaves a field unset.
const (
	DefaultProposalTTL  = time.Hour
	DefaultRevertWindow = 24 * time.Hour
)

// MergeConfig carries the proposal lifetime and the split window.
type MergeConfig struct {
	ProposalTTL  time.Duration
	RevertWindow time.Duration
}

// Proof is one piece of evidence attached to a merge proposal.
type Proof struct {
	Kind  string
	Value string
}

// Credential is one credential of a local account.
type Credential struct {
	Type  string
	Value string
}

// Assets are the movable parts of a local account.
type Assets struct {
	Credentials []Credential
	Groups      []string
	Devices     []string
}

// MergeID identifies one merge journal entry.
type MergeID struct {
	ID        string
	Tenant    string
	Primary   string
	Secondary string
	State     string
}

// Result reports the effect of an execute or a revert.
type Result struct {
	MergeID      string
	Tenant       string
	Canonical    string
	Credentials  int
	Groups       int
	Devices      int
	Reverted     bool
	WindowEndsAt time.Time
}

// Canonical is the subject an alias currently resolves to.
type Canonical struct {
	Tenant  string
	Subject string
	Merged  bool
	MergeID string
}

// Conflict is one same type credential clash between both accounts.
type Conflict struct {
	Kind      string
	Type      string
	Primary   string
	Secondary string
}

// Event is one journal entry of an account or a merge.
type Event struct {
	Seq     int
	Kind    string
	Subject string
	MergeID string
	Actor   string
	Reason  string
	At      time.Time
}

// IdentityMergeJournal merges local accounts and keeps a replayable journal.
type IdentityMergeJournal struct {
	cfg MergeConfig
}

// NewIdentityMergeJournal builds an empty journal with the given limits.
func NewIdentityMergeJournal(cfg MergeConfig) *IdentityMergeJournal {
	return &IdentityMergeJournal{cfg: cfg}
}

// SetNow injects the clock used by the journal.
func (j *IdentityMergeJournal) SetNow(now time.Time) {
}

// RegisterAccount stores the movable assets of a local account.
func (j *IdentityMergeJournal) RegisterAccount(tenant, subject string, assets Assets) error {
	return errNotImplemented
}

// AssetsOf returns the assets an account currently owns.
func (j *IdentityMergeJournal) AssetsOf(tenant, subject string) (Assets, error) {
	return Assets{}, errNotImplemented
}

// Propose opens a merge proposal between two local accounts.
func (j *IdentityMergeJournal) Propose(tenant string, primary, secondary string, evidence []Proof) (MergeID, error) {
	return MergeID{}, errNotImplemented
}

// Approve marks a proposal as approved by the given approver.
func (j *IdentityMergeJournal) Approve(mergeID, approver string) (MergeID, error) {
	return MergeID{}, errNotImplemented
}

// Execute merges the secondary account into the primary one.
func (j *IdentityMergeJournal) Execute(mergeID string) (Result, error) {
	return Result{}, errNotImplemented
}

// Revert splits an executed merge back into the two original accounts.
func (j *IdentityMergeJournal) Revert(mergeID, reason string) (Result, error) {
	return Result{}, errNotImplemented
}

// Resolve returns the account a subject currently belongs to.
func (j *IdentityMergeJournal) Resolve(tenant, subject string) (Canonical, error) {
	return Canonical{}, errNotImplemented
}

// Conflicts lists the credential clashes detected for a merge.
func (j *IdentityMergeJournal) Conflicts(mergeID string) ([]Conflict, error) {
	return nil, errNotImplemented
}

// History returns the journal entries of a subject ordered by sequence.
func (j *IdentityMergeJournal) History(subject string) ([]Event, error) {
	return nil, errNotImplemented
}

// Purge removes a finished merge from the journal.
func (j *IdentityMergeJournal) Purge(mergeID string) error {
	return errNotImplemented
}

// Sweep drops proposals past their lifetime and reports the count.
func (j *IdentityMergeJournal) Sweep(now time.Time) int {
	return 0
}

// Snapshot serialises accounts, aliases, merges and journal entries.
func (j *IdentityMergeJournal) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the journal from a snapshot payload.
func (j *IdentityMergeJournal) Restore(data []byte) error {
	return errNotImplemented
}
