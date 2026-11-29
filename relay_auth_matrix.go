package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrNoRules             = errors.New("no relay rules loaded")
	ErrInvalidRule         = errors.New("invalid relay rule")
	ErrInvalidEnvelope     = errors.New("invalid envelope")
	ErrNotAuthenticated    = errors.New("client not authenticated")
	ErrSenderNotLocal      = errors.New("sender domain is not local")
	ErrRelayDenied         = errors.New("recipient domain not allowed")
	ErrSourceNotAuthorized = errors.New("source address not in an authorized network")
	ErrQuotaExceeded       = errors.New("quota exceeded")
	ErrPrincipalUnknown    = errors.New("principal unknown")
	ErrNotDeferred         = errors.New("envelope is not deferred")
	ErrInvalidSize         = errors.New("invalid size")
	ErrDeferLimit          = errors.New("deferral limit exhausted")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Verdict actions.
const (
	ActionLocal  = "local"
	ActionRelay  = "relay"
	ActionReject = "reject"
	ActionDefer  = "defer"
)

// Verdict reasons.
const (
	ReasonLocalDomain   = "local_domain"
	ReasonRelayed       = "relayed"
	ReasonUnknownDomain = "recipient_domain_not_allowed"
	ReasonSenderDomain  = "sender_domain_not_local"
	ReasonAuthRequired  = "authentication_required"
	ReasonSourceDenied  = "source_address_not_authorized"
	ReasonQuota         = "quota_exhausted"
)

// DeferRetryAfter is the retry hint returned together with a defer verdict.
const DeferRetryAfter = 5 * time.Minute

// Rule is one relay authorization rule of a tenant.
type Rule struct {
	ID             string
	LocalDomains   []string
	RelayDomains   []string
	AuthNets       []string
	AllowAnonymous bool
	QuotaBytes     int64
	MaxDeferrals   int
	MaxDeferWindow time.Duration
}

// Envelope is one mail transaction.
type Envelope struct {
	ID     string
	Tenant string
	From   string
	Rcpt   []string
	Size   int64
}

// ClientInfo describes the SMTP client asking for relay.
type ClientInfo struct {
	Addr     string
	AuthUser string
	AuthOK   bool
}

// Verdict is the relay decision.
type Verdict struct {
	Action     string
	Reason     string
	Principal  string
	QuotaLeft  int64
	RetryAfter time.Duration
}

// Principal is the normalized accounting identity of one client.
type Principal struct {
	Key  string
	User string
	Net  string
}

// Budget is the quota ledger of one principal.
type Budget struct {
	Principal string
	Limit     int64
	Used      int64
	Remaining int64
	Deferrals int
}

// Trace explains one relay decision.
type Trace struct {
	Steps     []string
	Action    string
	Reason    string
	Principal string
}

// RelayAuthMatrix decides whether a message may be relayed and charges quota.
type RelayAuthMatrix struct {
}

// NewRelayAuthMatrix returns an empty matrix.
func NewRelayAuthMatrix() *RelayAuthMatrix {
	return &RelayAuthMatrix{}
}

// SetNow fixes the clock used for deferral bookkeeping.
func (m *RelayAuthMatrix) SetNow(now time.Time) {
}

// Load installs or replaces the relay rules of one tenant.
func (m *RelayAuthMatrix) Load(tenant string, rules []Rule) error {
	return errNotImplemented
}

// Authorize evaluates one envelope against the tenant rules.
func (m *RelayAuthMatrix) Authorize(env Envelope, client ClientInfo) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Attribute normalizes the accounting identity of one client.
func (m *RelayAuthMatrix) Attribute(client ClientInfo) (Principal, error) {
	return Principal{}, errNotImplemented
}

// Quota returns the budget of one principal.
func (m *RelayAuthMatrix) Quota(principal string) (Budget, error) {
	return Budget{}, errNotImplemented
}

// Charge consumes quota of one principal.
func (m *RelayAuthMatrix) Charge(principal string, size int64) error {
	return errNotImplemented
}

// Defer parks one envelope until the given time.
func (m *RelayAuthMatrix) Defer(env Envelope, until time.Time) error {
	return errNotImplemented
}

// Release removes one deferred envelope.
func (m *RelayAuthMatrix) Release(env Envelope) error {
	return errNotImplemented
}

// Explain replays the decision of an envelope.
func (m *RelayAuthMatrix) Explain(env Envelope) (Trace, error) {
	return Trace{}, errNotImplemented
}

// Sweep drops deferred envelopes whose retry time has passed.
func (m *RelayAuthMatrix) Sweep(now time.Time) int {
	return 0
}

// Snapshot serialises rules, budgets and deferred envelopes.
func (m *RelayAuthMatrix) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads rules, budgets and deferred envelopes.
func (m *RelayAuthMatrix) Restore(data []byte) error {
	return errNotImplemented
}
