package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant       = errors.New("invalid tenant")
	ErrInvalidClient       = errors.New("invalid client")
	ErrInvalidSubject      = errors.New("invalid subject")
	ErrInvalidDetail       = errors.New("invalid authorization detail")
	ErrDuplicateDetailType = errors.New("duplicate detail type")
	ErrBadDetailJSON       = errors.New("malformed authorization detail payload")
	ErrTemplateNotFound    = errors.New("authorization template not found")
	ErrClientNotBound      = errors.New("client is not bound to a subject")
	ErrUnknownDetailType   = errors.New("detail type not registered for client")
	ErrDetailEscalation    = errors.New("detail exceeds the registered template")
	ErrGrantNotFound       = errors.New("authorization grant not found")
	ErrNotSubset           = errors.New("details are not a subset of the grant")
	ErrExceedsGranted      = errors.New("usage exceeds the granted amount")
	ErrGrantRevoked        = errors.New("authorization grant revoked")
	ErrGrantExpired        = errors.New("authorization grant expired")
	ErrReasonRequired      = errors.New("reason required")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultGrantTTL = 15 * time.Minute
)

// LedgerConfig carries the hard limits of the ledger.
type LedgerConfig struct {
	GrantTTL time.Duration
}

// Detail is one structured authorization detail.
type Detail struct {
	Type      string
	Actions   []string
	Locations []string
	Amount    int64
	Quantity  int64
	Currency  string
}

// Grant is one issued authorization grant.
type Grant struct {
	ID          string
	Tenant      string
	Client      string
	Subject     string
	Requested   []Detail
	Details     []Detail
	Consumed    []Detail
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Constrained bool
	Revoked     bool
	Reason      string
	Expired     bool
}

// BalanceLine reports the granted, consumed and remaining amounts of a type.
type BalanceLine struct {
	Type      string
	Granted   int64
	Consumed  int64
	Remaining int64
}

// Balance is the per type consumption snapshot of a grant.
type Balance struct {
	GrantID string
	Lines   []BalanceLine
}

// RichAuthorizationLedger aligns structured details with client templates.
type RichAuthorizationLedger struct {
	cfg LedgerConfig
}

// NewRichAuthorizationLedger builds an empty ledger with the given limits.
func NewRichAuthorizationLedger(cfg LedgerConfig) *RichAuthorizationLedger {
	return &RichAuthorizationLedger{cfg: cfg}
}

// SetNow injects the clock used by the ledger.
func (l *RichAuthorizationLedger) SetNow(now time.Time) {
}

// RegisterTemplate stores the detail whitelist of one tenant client.
func (l *RichAuthorizationLedger) RegisterTemplate(tenant, client string, tmpl []Detail) error {
	return errNotImplemented
}

// BindSubject attaches the client to the subject it acts for.
func (l *RichAuthorizationLedger) BindSubject(tenant, client, subject string) error {
	return errNotImplemented
}

// Parse decodes a submitted authorization detail payload.
func (l *RichAuthorizationLedger) Parse(raw []byte) ([]Detail, error) {
	return nil, errNotImplemented
}

// Request issues a grant for the wanted details.
func (l *RichAuthorizationLedger) Request(tenant, client string, want []Detail) (Grant, error) {
	return Grant{}, errNotImplemented
}

// Constrain narrows an issued grant to an approved subset.
func (l *RichAuthorizationLedger) Constrain(grantID string, allowed []Detail) (Grant, error) {
	return Grant{}, errNotImplemented
}

// Consume books usage against a grant and returns the new balance.
func (l *RichAuthorizationLedger) Consume(grantID string, usage []Detail) (Balance, error) {
	return Balance{}, errNotImplemented
}

// Revoke invalidates a grant with a reason.
func (l *RichAuthorizationLedger) Revoke(grantID, reason string) error {
	return errNotImplemented
}

// Inspect returns one grant by identifier.
func (l *RichAuthorizationLedger) Inspect(grantID string) (Grant, error) {
	return Grant{}, errNotImplemented
}

// List returns the grants issued for a subject ordered by issue time.
func (l *RichAuthorizationLedger) List(subject string) ([]Grant, error) {
	return nil, errNotImplemented
}

// Expire removes grants past their lifetime and reports the count.
func (l *RichAuthorizationLedger) Expire(now time.Time) int {
	return 0
}

// Snapshot serialises templates, bindings, grants and consumption.
func (l *RichAuthorizationLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *RichAuthorizationLedger) Restore(data []byte) error {
	return errNotImplemented
}
