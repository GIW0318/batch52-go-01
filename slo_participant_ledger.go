package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant       = errors.New("invalid tenant")
	ErrInvalidSubject      = errors.New("invalid subject")
	ErrInvalidTTL          = errors.New("invalid session ttl")
	ErrInvalidParticipant  = errors.New("invalid participant")
	ErrSessionNotFound     = errors.New("session not found")
	ErrStaleGeneration     = errors.New("stale session generation")
	ErrSessionClosed       = errors.New("session already closed")
	ErrParticipantNotFound = errors.New("participant not found")
	ErrParticipantLimit    = errors.New("participant limit reached")
	ErrTicketNotFound      = errors.New("logout ticket not found")
	ErrTicketExpired       = errors.New("logout ticket expired")
	ErrTicketConsumed      = errors.New("logout ticket already consumed")
	ErrTicketRevoked       = errors.New("logout ticket revoked")
	ErrGenerationExpired   = errors.New("logout ticket generation expired")
	ErrLogoutIncomplete    = errors.New("logout has participants without receipts")
	ErrReceiptExists       = errors.New("receipt already recorded for app")
	ErrReasonRequired      = errors.New("reason required")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Session lifecycle states reported by SessionInfo.State.
const (
	StateOpen       = "open"
	StateLoggingOut = "logging_out"
	StateCompleted  = "completed"
	StateAbandoned  = "abandoned"
	StateSuperseded = "superseded"
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultMaxParticipants = 8
	DefaultMaxSessionTTL   = 2 * time.Hour
	DefaultTicketTTL       = 10 * time.Minute
)

// LedgerConfig carries the hard limits of the ledger.
type LedgerConfig struct {
	MaxParticipants int
	MaxSessionTTL   time.Duration
	TicketTTL       time.Duration
}

// SessionRef identifies one identity provider session generation.
type SessionRef struct {
	ID         string
	Tenant     string
	Subject    string
	Generation int
	ExpiresAt  time.Time
}

// Participant is one downstream application joined to the session.
type Participant struct {
	SP         string
	LocalID    string
	JoinedAt   time.Time
	Generation int
}

// LogoutTicket is the one shot credential handed to a downstream application.
type LogoutTicket struct {
	Token      string
	SessionID  string
	SP         string
	Generation int
	IssuedAt   time.Time
	ExpiresAt  time.Time
	Attempts   int
}

// Receipt records how one application ended the logout.
type Receipt struct {
	SP         string
	LocalID    string
	Generation int
	Failed     bool
	Reason     string
	RecordedAt time.Time
}

// Outcome is returned when a logout ticket is redeemed.
type Outcome struct {
	Ticket     string
	SP         string
	LocalID    string
	Generation int
	Receipt    Receipt
}

// Report is the logout summary of one session generation.
type Report struct {
	SessionID   string
	Generation  int
	CompletedAt time.Time
	Receipts    []Receipt
}

// SessionInfo reports the state of one session generation.
type SessionInfo struct {
	Ref          SessionRef
	State        string
	Participants int
	Reason       string
}

// SloParticipantLedger ties identity provider sessions to local sessions.
type SloParticipantLedger struct {
	cfg LedgerConfig
}

// NewSloParticipantLedger builds an empty ledger with the given limits.
func NewSloParticipantLedger(cfg LedgerConfig) *SloParticipantLedger {
	return &SloParticipantLedger{cfg: cfg}
}

// SetNow injects the clock used by the ledger.
func (l *SloParticipantLedger) SetNow(now time.Time) {
}

// OpenSession starts one identity provider session generation.
func (l *SloParticipantLedger) OpenSession(tenant, subject string, ttl time.Duration) (SessionRef, error) {
	return SessionRef{}, errNotImplemented
}

// Join registers a downstream local session on the given generation.
func (l *SloParticipantLedger) Join(ref SessionRef, sp, localID string) error {
	return errNotImplemented
}

// Leave removes one downstream participant from the session.
func (l *SloParticipantLedger) Leave(ref SessionRef, sp, localID string) error {
	return errNotImplemented
}

// IssueLogout mints a one shot logout ticket for one application.
func (l *SloParticipantLedger) IssueLogout(ref SessionRef, sp string) (LogoutTicket, error) {
	return LogoutTicket{}, errNotImplemented
}

// Redeem consumes a logout ticket exactly once.
func (l *SloParticipantLedger) Redeem(ticket string) (Outcome, error) {
	return Outcome{}, errNotImplemented
}

// Fail records a failure receipt for one application.
func (l *SloParticipantLedger) Fail(ref SessionRef, sp, reason string) (Receipt, error) {
	return Receipt{}, errNotImplemented
}

// Complete seals the logout and returns the receipt report.
func (l *SloParticipantLedger) Complete(ref SessionRef) (Report, error) {
	return Report{}, errNotImplemented
}

// Participants lists the applications joined to the session.
func (l *SloParticipantLedger) Participants(ref SessionRef) ([]Participant, error) {
	return nil, errNotImplemented
}

// Abandon closes a session without a complete logout.
func (l *SloParticipantLedger) Abandon(ref SessionRef, reason string) error {
	return errNotImplemented
}

// Session reports the state of one session generation.
func (l *SloParticipantLedger) Session(ref SessionRef) (SessionInfo, error) {
	return SessionInfo{}, errNotImplemented
}

// Sweep drops expired sessions and reports the count.
func (l *SloParticipantLedger) Sweep(now time.Time) int {
	return 0
}

// Snapshot serialises sessions, participants, tickets and receipts.
func (l *SloParticipantLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *SloParticipantLedger) Restore(data []byte) error {
	return errNotImplemented
}
