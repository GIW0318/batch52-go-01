package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPort       = errors.New("invalid port configuration")
	ErrInvalidPolicy     = errors.New("invalid method policy")
	ErrPolicyMissing     = errors.New("tenant method policy missing")
	ErrUnknownSession    = errors.New("unknown session")
	ErrSessionClosed     = errors.New("session already closed")
	ErrMethodRejected    = errors.New("method not allowed for this session")
	ErrUpgradeRejected   = errors.New("method strength must not increase")
	ErrDuplicateMethod   = errors.New("method already selected on this session")
	ErrIdentityUnbound   = errors.New("inner identity not paired with registered outer identity")
	ErrFragmentEmpty     = errors.New("empty fragment payload")
	ErrFragmentBudget    = errors.New("fragment budget exceeded")
	ErrMethodNotSelected = errors.New("no method selected")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// EAP method names understood by the arbiter, ordered from strongest to weakest
// inside every MethodPolicy.
const (
	MethodPEAP = "peap"
	MethodTTLS = "ttls"
	MethodMD5  = "md5"
)

// Session stages reported by Session and Step.
const (
	StageNegotiate = "negotiate"
	StageFragment  = "fragment"
	StageSettled   = "settled"
	StageAborted   = "aborted"
)

// Verdict reasons.
const (
	ReasonAuthenticated = "authenticated"
	ReasonAuthFailed    = "authentication_failed"
)

// PortConfig describes the switch port where one 802.1X session is started.
type PortConfig struct {
	Port             string
	Tenant           string
	Allowed          []string
	AnonymousID      string
	MaxFragmentBytes int
	MaxFragments     int
}

// MethodPolicy lists the methods a tenant accepts, strongest first, plus the
// subset that is treated as a tunnelled method carrying an inner identity.
type MethodPolicy struct {
	Tenant  string
	Methods []string
	Tunnel  []string
}

// Session is the immutable view of one arbitration session.
type Session struct {
	ID          string
	Port        string
	Peer        string
	Tenant      string
	AnonymousID string
	Stage       string
	Method      string
	Bound       bool
	Bytes       int
	Parts       int
}

// Step reports the outcome of Select and Fragment.
type Step struct {
	SessionID string
	Stage     string
	Method    string
	Bytes     int
	Parts     int
	Remaining int
}

// Result is the peer-supplied authentication outcome handed to Finish.
type Result struct {
	Method  string
	Success bool
	Inner   string
}

// Verdict is the port decision produced by Finish.
type Verdict struct {
	Allowed bool
	Method  string
	Reason  string
}

// EapMethodArbiter arbitrates EAP method sequences for 802.1X sessions.
type EapMethodArbiter struct {
}

// NewEapMethodArbiter returns an arbiter with no tenant policy loaded.
func NewEapMethodArbiter() *EapMethodArbiter {
	return &EapMethodArbiter{}
}

// SetPolicy installs or replaces the method policy of one tenant.
func (a *EapMethodArbiter) SetPolicy(tenant string, p MethodPolicy) error {
	return errNotImplemented
}

// Policy returns a copy of the method policy installed for tenant.
func (a *EapMethodArbiter) Policy(tenant string) (MethodPolicy, error) {
	return MethodPolicy{}, errNotImplemented
}

// Begin opens a session for peer on the port described by cfg.
func (a *EapMethodArbiter) Begin(peer string, cfg PortConfig) (Session, error) {
	return Session{}, errNotImplemented
}

// Offer narrows the peer proposal to the port and policy allowed methods and
// returns them in policy order.
func (a *EapMethodArbiter) Offer(sessionID string, methods []string) ([]string, error) {
	return nil, errNotImplemented
}

// Select fixes the method of the session, refusing any strength increase.
func (a *EapMethodArbiter) Select(sessionID string, method string) (Step, error) {
	return Step{}, errNotImplemented
}

// Fragment appends one fragment to the session chain and charges the budget.
func (a *EapMethodArbiter) Fragment(sessionID string, part []byte) (Step, error) {
	return Step{}, errNotImplemented
}

// BindIdentity pairs the outer anonymous identity with the inner identity.
func (a *EapMethodArbiter) BindIdentity(sessionID string, outer string, inner string) error {
	return errNotImplemented
}

// Finish closes the session and turns the peer result into a port verdict.
func (a *EapMethodArbiter) Finish(sessionID string, result Result) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Abort closes the session with an operator supplied reason.
func (a *EapMethodArbiter) Abort(sessionID string, reason string) error {
	return errNotImplemented
}

// Active returns the current view of a session that is still open.
func (a *EapMethodArbiter) Active(sessionID string) (Session, bool) {
	return Session{}, false
}

// Snapshot serialises policies and open sessions.
func (a *EapMethodArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads policies and sessions from a snapshot payload.
func (a *EapMethodArbiter) Restore(data []byte) error {
	return errNotImplemented
}
