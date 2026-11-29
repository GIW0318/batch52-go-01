package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidAccount    = errors.New("invalid account id")
	ErrInvalidRole       = errors.New("invalid role id")
	ErrInvalidNickname   = errors.New("invalid nickname")
	ErrForbiddenNickname = errors.New("nickname is forbidden")
	ErrNicknameTaken     = errors.New("nickname already claimed")
	ErrTicketNotFound    = errors.New("ticket not found")
	ErrTicketExpired     = errors.New("ticket expired")
	ErrTicketCommitted   = errors.New("ticket already committed")
	ErrTicketReleased    = errors.New("ticket already released")
	ErrPendingExists     = errors.New("account already holds a pending reservation")
	ErrInvalidTTL        = errors.New("ttl must be positive")
	ErrNoCurrentClaim    = errors.New("account has no committed claim")
	ErrSameNickname      = errors.New("new nickname equals current nickname")
	ErrRenameCooldown    = errors.New("rename cooldown still active")
	ErrRenameQuota       = errors.New("rename quota exhausted")
	ErrRoleNotFound      = errors.New("role is not bound to the account")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// RegistryConfig carries the rename budget shared by every role of an account.
type RegistryConfig struct {
	RenameCooldown time.Duration
	MaxRenames     int
	MaxClaims      int
}

// TicketState is the lifecycle state of a reservation ticket.
type TicketState string

const (
	TicketPending   TicketState = "pending"
	TicketCommitted TicketState = "committed"
	TicketReleased  TicketState = "released"
)

// Ticket is a pending or already settled nickname reservation.
type Ticket struct {
	ID        string
	AccountID string
	RoleID    string
	Key       string
	Raw       string
	State     TicketState
	ExpiresAt time.Time
}

// Claim is a committed nickname held by an account or one of its roles.
type Claim struct {
	Key       string
	AccountID string
	RoleID    string
	Raw       string
	Since     time.Time
}

// RenameStats reports the rename budget of one account.
type RenameStats struct {
	Used          int
	Remaining     int
	CooldownUntil time.Time
}

// NicknameClaimRegistry owns reservation tickets, committed claims and the
// per-account rename budget.
type NicknameClaimRegistry struct {
	cfg RegistryConfig
}

func NewNicknameClaimRegistry(cfg RegistryConfig) *NicknameClaimRegistry {
	return &NicknameClaimRegistry{cfg: cfg}
}

func (r *NicknameClaimRegistry) SetNow(now time.Time) {
}

func (r *NicknameClaimRegistry) BindRole(accountID, roleID string) error {
	return errNotImplemented
}

func (r *NicknameClaimRegistry) SetForbidden(words []string) error {
	return errNotImplemented
}

func (r *NicknameClaimRegistry) SetHomoglyphs(pairs map[string]string) error {
	return errNotImplemented
}

func (r *NicknameClaimRegistry) Normalize(raw string) (string, error) {
	return "", errNotImplemented
}

func (r *NicknameClaimRegistry) Reserve(accountID, raw string, ttl time.Duration) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (r *NicknameClaimRegistry) Commit(ticket Ticket) error {
	return errNotImplemented
}

func (r *NicknameClaimRegistry) Release(ticket Ticket) error {
	return errNotImplemented
}

func (r *NicknameClaimRegistry) Lookup(raw string) (Claim, bool) {
	return Claim{}, false
}

func (r *NicknameClaimRegistry) TicketByID(id string) (Ticket, bool) {
	return Ticket{}, false
}

func (r *NicknameClaimRegistry) ClaimRole(accountID, roleID, raw string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (r *NicknameClaimRegistry) Rename(accountID, raw string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (r *NicknameClaimRegistry) RenameRole(accountID, roleID, raw string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (r *NicknameClaimRegistry) Stats(accountID string) (RenameStats, error) {
	return RenameStats{}, errNotImplemented
}

func (r *NicknameClaimRegistry) Sweep(now time.Time) int {
	return 0
}

func (r *NicknameClaimRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *NicknameClaimRegistry) Restore(data []byte) error {
	return errNotImplemented
}
