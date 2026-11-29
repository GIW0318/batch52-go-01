package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidGuild        = errors.New("invalid guild id")
	ErrInvalidPlayer       = errors.New("invalid player id")
	ErrInvalidPolicy       = errors.New("invalid guild policy")
	ErrInvalidTTL          = errors.New("invite ttl must be positive")
	ErrInvalidNote         = errors.New("application note is too long")
	ErrGuildLimit          = errors.New("guild limit reached")
	ErrGuildUnknown        = errors.New("guild is not registered")
	ErrGuildExists         = errors.New("guild already has a founder")
	ErrGuildFull           = errors.New("guild member limit reached")
	ErrAlreadyMember       = errors.New("player is already a member")
	ErrNotMember           = errors.New("player is not a member")
	ErrInviterNotMember    = errors.New("inviter is not a guild member")
	ErrPendingLimit        = errors.New("pending application limit reached")
	ErrApplicationCooldown = errors.New("application cooldown still active")
	ErrTicketNotFound      = errors.New("application ticket not found")
	ErrTicketClosed        = errors.New("application ticket is no longer pending")
	ErrTicketExpired       = errors.New("application ticket expired")
	ErrTokenNotFound       = errors.New("invite token not found")
	ErrTokenExpired        = errors.New("invite token expired")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	TicketPending   = "pending"
	TicketDeclined  = "declined"
	TicketWithdrawn = "withdrawn"
	TicketExpired   = "expired"
	TicketAccepted  = "accepted"
)

// Policy is the per-guild admission rule set.
type Policy struct {
	MaxMembers          int
	ApplicationCooldown time.Duration
	ApplicationTTL      time.Duration
}

// Ticket is one membership application.
type Ticket struct {
	ID        string
	GuildID   string
	PlayerID  string
	Note      string
	State     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Token is one single-use invitation.
type Token struct {
	ID        string
	GuildID   string
	PlayerID  string
	InviterID string
	ExpiresAt time.Time
}

// Member is one accepted guild member.
type Member struct {
	GuildID   string
	PlayerID  string
	Title     string
	JoinedAt  time.Time
	ViaInvite bool
}

// DeskConfig bounds the desk.
type DeskConfig struct {
	MaxPendingPerPlayer int
	MaxGuilds           int
}

// GuildApplicationDesk owns guild policies, applications, invitations and the
// membership roster.
type GuildApplicationDesk struct {
	cfg DeskConfig
}

func NewGuildApplicationDesk(cfg DeskConfig) *GuildApplicationDesk {
	return &GuildApplicationDesk{cfg: cfg}
}

func (d *GuildApplicationDesk) SetNow(now time.Time) {
}

func (d *GuildApplicationDesk) SetPolicy(guildID string, p Policy) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) Found(guildID, playerID, title string) (Member, error) {
	return Member{}, errNotImplemented
}

func (d *GuildApplicationDesk) Apply(guildID, playerID string, note string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

func (d *GuildApplicationDesk) Invite(guildID, playerID, inviterID string, ttl time.Duration) (Token, error) {
	return Token{}, errNotImplemented
}

func (d *GuildApplicationDesk) Accept(ref string) (Member, error) {
	return Member{}, errNotImplemented
}

func (d *GuildApplicationDesk) Decline(ticket string, reason string) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) Withdraw(playerID string) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) Kick(guildID, playerID string) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) SetTitle(guildID, playerID, title string) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) Disband(guildID string) error {
	return errNotImplemented
}

func (d *GuildApplicationDesk) Members(guildID string) ([]Member, error) {
	return nil, errNotImplemented
}

func (d *GuildApplicationDesk) Expire(now time.Time) int {
	return 0
}

func (d *GuildApplicationDesk) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *GuildApplicationDesk) Restore(data []byte) error {
	return errNotImplemented
}
