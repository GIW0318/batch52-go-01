package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidGrant      = errors.New("invalid grant")
	ErrInvalidSourceKind = errors.New("invalid source kind")
	ErrSourceLimit       = errors.New("account source limit exceeded")
	ErrSourceNotFound    = errors.New("source record not found")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// SourceKind enumerates where an entitlement came from.
type SourceKind string

const (
	SourcePurchase     SourceKind = "purchase"
	SourceCampaign     SourceKind = "campaign"
	SourceSubscription SourceKind = "subscription"
	SourceFamily       SourceKind = "family"
)

// LedgerConfig bounds one entitlement ledger.
type LedgerConfig struct {
	MaxSourcesPerAccount int
}

// GrantInput is one grant or renewal request.
type GrantInput struct {
	AccountID     string
	EntitlementID string
	SourceID      string
	Kind          SourceKind
	GrantedAt     time.Time
	ExpiresAt     time.Time
	Period        time.Duration
}

// SourceRef is one contributing source record.
type SourceRef struct {
	SourceID  string
	Kind      SourceKind
	ExpiresAt time.Time
	ReadOnly  bool
	Active    bool
}

// Entitlement is one merged effective entitlement.
type Entitlement struct {
	EntitlementID string
	ExpiresAt     time.Time
	Permanent     bool
	ReadOnly      bool
}

// RevokeResult reports one revocation attempt.
type RevokeResult struct {
	Removed        bool
	StillEffective bool
	ReadOnly       bool
}

// ReconcileReport lists the two directions of a platform reconciliation.
type ReconcileReport struct {
	MissingOnPlatform []string
	MissingInLedger   []string
	PendingReview     []string
}

// EntitlementGrantLedger merges entitlements coming from many sources.
type EntitlementGrantLedger struct {
	cfg LedgerConfig
	now time.Time
}

func NewEntitlementGrantLedger(cfg LedgerConfig) *EntitlementGrantLedger {
	return &EntitlementGrantLedger{cfg: cfg}
}

func (l *EntitlementGrantLedger) SetNow(now time.Time) {}

func (l *EntitlementGrantLedger) Grant(in GrantInput) error { return errNotImplemented }

func (l *EntitlementGrantLedger) Revoke(accountID, entitlementID, sourceID string) (RevokeResult, error) {
	return RevokeResult{}, errNotImplemented
}

func (l *EntitlementGrantLedger) Effective(accountID string) []Entitlement { return nil }

func (l *EntitlementGrantLedger) Has(accountID, entitlementID string) bool { return false }

func (l *EntitlementGrantLedger) Sources(accountID, entitlementID string) []SourceRef {
	return nil
}

func (l *EntitlementGrantLedger) Expire(now time.Time) int { return 0 }

func (l *EntitlementGrantLedger) Reconcile(accountID string, platform []string) (ReconcileReport, error) {
	return ReconcileReport{}, errNotImplemented
}

func (l *EntitlementGrantLedger) Transferable(accountID, entitlementID string) (bool, error) {
	return false, errNotImplemented
}

func (l *EntitlementGrantLedger) LeaveFamily(accountID, sourceID, entitlementID string) error {
	return errNotImplemented
}

func (l *EntitlementGrantLedger) SourceCount(accountID string) int { return 0 }

func (l *EntitlementGrantLedger) Snapshot() ([]byte, error) { return nil, errNotImplemented }

func (l *EntitlementGrantLedger) Restore(data []byte) error { return errNotImplemented }
