package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant  = errors.New("invalid tenant")
	ErrInvalidMode    = errors.New("invalid intercept mode")
	ErrInvalidPolicy  = errors.New("invalid intercept policy")
	ErrNoPolicy       = errors.New("tenant intercept policy missing")
	ErrInvalidConn    = errors.New("invalid connection info")
	ErrInvalidPinMode = errors.New("invalid pin mode")
	ErrPinNotFound    = errors.New("pin not found")
	ErrInvalidTTL     = errors.New("invalid bypass ttl")
	ErrTicketNotFound = errors.New("bypass ticket not found")
	ErrTicketExpired  = errors.New("bypass ticket expired")
	ErrTicketMismatch = errors.New("bypass ticket does not match connection")
	ErrTicketRedeemed = errors.New("bypass ticket already redeemed")
	ErrTicketQuota    = errors.New("bypass ticket quota exceeded")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Verdict actions.
const (
	ActionInspect = "inspect"
	ActionBypass  = "bypass"
	ActionDeny    = "deny"
)

// Verdict reasons.
const (
	ReasonPolicyInspect   = "policy_inspect"
	ReasonPolicyBypass    = "policy_bypass"
	ReasonPolicyDeny      = "policy_deny"
	ReasonCategoryDeny    = "category_deny"
	ReasonCategoryInspect = "category_inspect"
	ReasonPinned          = "pinned_exception"
	ReasonTicket          = "bypass_ticket"
)

// ConnInfo describes one outbound TLS connection.
type ConnInfo struct {
	ConnID   string
	ClientID string
	Host     string
	SNI      string
	Port     int
	Ticket   string
	Tenant   string
}

// InterceptPolicy is the per-tenant inspection policy.
type InterceptPolicy struct {
	Mode             string
	ForceInspect     bool
	Categories       map[string]string
	MaxBypassTickets int
}

// Verdict is the decision for one connection.
type Verdict struct {
	Action   string
	Reason   string
	Version  int
	Ticket   string
	ClientID string
	Host     string
}

// Trace explains how a verdict would be reached.
type Trace struct {
	Steps   []string
	Action  string
	Reason  string
	Version int
}

// Ticket is a one time bypass grant bound to a requester and a host.
type Ticket struct {
	ID        string
	Tenant    string
	Host      string
	Requester string
	ClientID  string
	ExpiresAt time.Time
	Redeemed  bool
}

// Version is the published policy version of one tenant.
type Version struct {
	Tenant      string
	Number      int
	PublishedAt time.Time
}

// Counters accumulates the verdict counters of one tenant.
type Counters struct {
	Decided            int
	Inspected          int
	Bypassed           int
	Denied             int
	Exceptions         int
	InFlightOldVersion int
	TicketsIssued      int
}

// TlsInterceptArbiter decides inspect, bypass or deny for outbound TLS flows.
type TlsInterceptArbiter struct {
}

// NewTlsInterceptArbiter returns an arbiter with no tenant policy loaded.
func NewTlsInterceptArbiter() *TlsInterceptArbiter {
	return &TlsInterceptArbiter{}
}

// SetNow fixes the clock used for ticket expiry.
func (a *TlsInterceptArbiter) SetNow(now time.Time) {
}

// SetPolicy installs or replaces the intercept policy of one tenant.
func (a *TlsInterceptArbiter) SetPolicy(tenant string, p InterceptPolicy) error {
	return errNotImplemented
}

// Decide returns the verdict for one connection of one tenant.
func (a *TlsInterceptArbiter) Decide(conn ConnInfo, tenant string) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Explain replays the evaluation order without changing counters.
func (a *TlsInterceptArbiter) Explain(conn ConnInfo) (Trace, error) {
	return Trace{}, errNotImplemented
}

// Pin registers a per-client bypass exception for one host.
func (a *TlsInterceptArbiter) Pin(clientID string, host string, mode string) error {
	return errNotImplemented
}

// Unpin removes a per-client bypass exception.
func (a *TlsInterceptArbiter) Unpin(clientID string, host string) error {
	return errNotImplemented
}

// GrantBypass issues a one time bypass ticket for one tenant host pair.
func (a *TlsInterceptArbiter) GrantBypass(tenant string, host string, requester string, ttl time.Duration) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// RedeemBypass consumes a bypass ticket for one connection.
func (a *TlsInterceptArbiter) RedeemBypass(ticket string, conn ConnInfo) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Publish advances the policy version of one tenant and drops cached verdicts.
func (a *TlsInterceptArbiter) Publish(tenant string) (Version, error) {
	return Version{}, errNotImplemented
}

// Stats returns the counters of one tenant.
func (a *TlsInterceptArbiter) Stats(tenant string) (Counters, error) {
	return Counters{}, errNotImplemented
}

// Snapshot serialises policies, pins, tickets and counters.
func (a *TlsInterceptArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads policies, pins, tickets and counters.
func (a *TlsInterceptArbiter) Restore(data []byte) error {
	return errNotImplemented
}
