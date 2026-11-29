package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSPN               = errors.New("invalid service principal name")
	ErrNoTargets                = errors.New("service has no allowed targets")
	ErrInvalidDepth             = errors.New("invalid maximum chain depth")
	ErrServiceExists            = errors.New("service principal already registered")
	ErrUnknownService           = errors.New("service principal not registered")
	ErrInvalidUser              = errors.New("invalid user")
	ErrTargetNotAllowed         = errors.New("target service not allowed")
	ErrChainDepthExceeded       = errors.New("delegation chain too deep")
	ErrNotForwardable           = errors.New("ticket is not forwardable")
	ErrSensitiveAccount         = errors.New("account is marked sensitive and cannot be delegated")
	ErrProtocolTransitionDenied = errors.New("protocol transition not allowed")
	ErrRevoked                  = errors.New("delegation revoked for this service and user")
	ErrTicketNotFound           = errors.New("ticket not found")
	ErrTicketExpired            = errors.New("ticket expired")
	ErrUserQuota                = errors.New("user delegation quota exceeded")
	ErrBadSnapshot              = errors.New("malformed delegation ledger snapshot")
)

// LedgerConfig holds ticket lifetime and the ledger budgets.
type LedgerConfig struct {
	TicketTTL             time.Duration
	MaxTargetsPerService  int
	MaxDelegationsPerUser int
}

// ServiceSpec is the delegation policy of one service principal.
type ServiceSpec struct {
	Targets                 []string
	AllowProtocolTransition bool
	MaxChainDepth           int
}

// UserPolicy carries the account flags that gate delegation.
type UserPolicy struct {
	Delegable bool
	Sensitive bool
	MaxDepth  int
}

// Ticket is a service ticket issued to a service principal on behalf of a user.
type Ticket struct {
	ID          string
	User        string
	ServiceSPN  string
	TargetSPN   string
	Forwardable bool
	Depth       int
	IssuedAt    time.Time
	ExpiresAt   time.Time
}

// ProxyOptions selects the parent ticket and the transition mode of a proxy request.
type ProxyOptions struct {
	ProtocolTransition bool
	ParentTicketID     string
}

// Delegation is one edge of the delegation ledger.
type Delegation struct {
	User               string
	ServiceSPN         string
	TargetSPN          string
	TicketID           string
	Depth              int
	ProtocolTransition bool
	Revoked            bool
	CreatedAt          time.Time
	ExpiresAt          time.Time
}

// ServiceStats is the accounting of one service principal.
type ServiceStats struct {
	SPN         string
	Delegations int
	Revoked     int
	Failures    int
	Sequence    uint64
}

// S4uDelegationLedger decides and records constrained delegation chains.
type S4uDelegationLedger struct {
	cfg LedgerConfig
}

func NewS4uDelegationLedger(cfg LedgerConfig) *S4uDelegationLedger {
	return &S4uDelegationLedger{cfg: cfg}
}

func (l *S4uDelegationLedger) SetNow(now time.Time) {
}

func (l *S4uDelegationLedger) RegisterService(spn string, spec ServiceSpec) error {
	return errNotImplemented
}

func (l *S4uDelegationLedger) SetUserPolicy(user string, policy UserPolicy) error {
	return errNotImplemented
}

func (l *S4uDelegationLedger) AcquireSelf(user, serviceSPN string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (l *S4uDelegationLedger) AcquireProxy(user, serviceSPN, targetSPN string, opts ProxyOptions) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (l *S4uDelegationLedger) Revoke(user, serviceSPN string) int {
	return 0
}

func (l *S4uDelegationLedger) RevokeService(serviceSPN string) int {
	return 0
}

func (l *S4uDelegationLedger) Inspect(user string) ([]Delegation, error) {
	return nil, errNotImplemented
}

func (l *S4uDelegationLedger) Lookup(user, serviceSPN, targetSPN string) (Delegation, bool) {
	return Delegation{}, false
}

func (l *S4uDelegationLedger) Stats(serviceSPN string) (ServiceStats, error) {
	return ServiceStats{}, errNotImplemented
}

func (l *S4uDelegationLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *S4uDelegationLedger) Restore(data []byte) error {
	return errNotImplemented
}
