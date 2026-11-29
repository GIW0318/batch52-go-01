package task

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	ticketActive   = "active"
	ticketRevoked  = "revoked"
	ticketConsumed = "consumed"

	snapshotVersion = 1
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

type identityKey struct {
	Tenant  string
	Subject string
}

type ticketRecord struct {
	Ticket  LogoutTicket `json:"ticket"`
	LocalID string       `json:"local_id"`
	Status  string       `json:"status"`
}

type sessionRecord struct {
	Ref            SessionRef             `json:"ref"`
	State          string                 `json:"state"`
	Reason         string                 `json:"reason,omitempty"`
	Participants   map[string]Participant `json:"participants"`
	Receipts       map[string]Receipt     `json:"receipts"`
	CurrentTickets map[string]string      `json:"current_tickets"`
	CompletedAt    time.Time              `json:"completed_at,omitempty"`
}

type identityRecord struct {
	Tenant           string `json:"tenant"`
	Subject          string `json:"subject"`
	Generation       int    `json:"generation"`
	CurrentSessionID string `json:"current_session_id,omitempty"`
}

// SloParticipantLedger ties identity provider sessions to local sessions.
type SloParticipantLedger struct {
	mu sync.Mutex

	cfg      LedgerConfig
	now      time.Time
	clockSet bool

	sessions   map[string]*sessionRecord
	identities map[identityKey]*identityRecord
	tickets    map[string]*ticketRecord
	nextID     uint64
}

type snapshotState struct {
	Sessions   map[string]*sessionRecord `json:"sessions"`
	Identities []identityRecord          `json:"identities"`
	Tickets    map[string]*ticketRecord  `json:"tickets"`
	NextID     uint64                    `json:"next_id"`
}

type snapshotEnvelope struct {
	Version int             `json:"version"`
	Digest  string          `json:"digest"`
	Payload json.RawMessage `json:"payload"`
}

// NewSloParticipantLedger builds an empty ledger with the given limits.
func NewSloParticipantLedger(cfg LedgerConfig) *SloParticipantLedger {
	return &SloParticipantLedger{
		cfg:        normalizeConfig(cfg),
		sessions:   make(map[string]*sessionRecord),
		identities: make(map[identityKey]*identityRecord),
		tickets:    make(map[string]*ticketRecord),
	}
}

func normalizeConfig(cfg LedgerConfig) LedgerConfig {
	if cfg.MaxParticipants <= 0 {
		cfg.MaxParticipants = DefaultMaxParticipants
	}
	if cfg.MaxSessionTTL <= 0 {
		cfg.MaxSessionTTL = DefaultMaxSessionTTL
	}
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = DefaultTicketTTL
	}
	return cfg
}

func (l *SloParticipantLedger) currentTime() time.Time {
	if l.clockSet {
		return l.now
	}
	return time.Now()
}

func (l *SloParticipantLedger) newUniqueID(prefix string) string {
	for {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err == nil {
			id := prefix + hex.EncodeToString(raw[:])
			if _, exists := l.sessions[id]; !exists {
				return id
			}
			continue
		}
		l.nextID++
		return fmt.Sprintf("%s%d-%d", prefix, l.currentTime().UnixNano(), l.nextID)
	}
}

func (l *SloParticipantLedger) newToken() string {
	for {
		var raw [24]byte
		if _, err := rand.Read(raw[:]); err == nil {
			token := hex.EncodeToString(raw[:])
			if _, exists := l.tickets[token]; !exists {
				return token
			}
			continue
		}
		l.nextID++
		return fmt.Sprintf("ticket-%d-%d", l.currentTime().UnixNano(), l.nextID)
	}
}

// SetNow injects the clock used by the ledger.
func (l *SloParticipantLedger) SetNow(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
	l.clockSet = true
}

// OpenSession starts one identity provider session generation.
func (l *SloParticipantLedger) OpenSession(tenant, subject string, ttl time.Duration) (SessionRef, error) {
	if strings.TrimSpace(tenant) == "" {
		return SessionRef{}, ErrInvalidTenant
	}
	if strings.TrimSpace(subject) == "" {
		return SessionRef{}, ErrInvalidSubject
	}
	if ttl <= 0 {
		return SessionRef{}, ErrInvalidTTL
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if ttl > l.cfg.MaxSessionTTL {
		ttl = l.cfg.MaxSessionTTL
	}

	now := l.currentTime()
	key := identityKey{Tenant: tenant, Subject: subject}
	generation := 1
	if identity := l.identities[key]; identity != nil {
		generation = identity.Generation + 1
		if previous := l.sessions[identity.CurrentSessionID]; previous != nil {
			if previous.State == StateOpen || previous.State == StateLoggingOut {
				previous.State = StateSuperseded
			}
		}
	}

	ref := SessionRef{
		ID:         l.newUniqueID("sess-"),
		Tenant:     tenant,
		Subject:    subject,
		Generation: generation,
		ExpiresAt:  now.Add(ttl),
	}
	record := &sessionRecord{
		Ref:            ref,
		State:          StateOpen,
		Participants:   make(map[string]Participant),
		Receipts:       make(map[string]Receipt),
		CurrentTickets: make(map[string]string),
	}
	l.sessions[ref.ID] = record
	l.identities[key] = &identityRecord{
		Tenant:           tenant,
		Subject:          subject,
		Generation:       generation,
		CurrentSessionID: ref.ID,
	}
	return ref, nil
}

func (l *SloParticipantLedger) sessionForRef(ref SessionRef) (*sessionRecord, error) {
	session := l.sessions[ref.ID]
	if session == nil {
		return nil, ErrSessionNotFound
	}
	if (ref.Tenant != "" && ref.Tenant != session.Ref.Tenant) ||
		(ref.Subject != "" && ref.Subject != session.Ref.Subject) {
		return nil, ErrSessionNotFound
	}
	if ref.Generation != 0 && ref.Generation != session.Ref.Generation {
		return nil, ErrStaleGeneration
	}
	return session, nil
}

// Join registers a downstream local session on the given generation.
func (l *SloParticipantLedger) Join(ref SessionRef, sp, localID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(sp) == "" {
		return ErrInvalidParticipant
	}
	if session.State == StateSuperseded {
		return ErrStaleGeneration
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return ErrSessionClosed
	}

	if _, exists := session.Participants[sp]; !exists && len(session.Participants) >= l.cfg.MaxParticipants {
		return ErrParticipantLimit
	}
	if token := session.CurrentTickets[sp]; token != "" && session.Participants[sp].LocalID != localID {
		l.revokeTicket(token)
		delete(session.CurrentTickets, sp)
	}
	session.Participants[sp] = Participant{
		SP:         sp,
		LocalID:    localID,
		JoinedAt:   l.currentTime(),
		Generation: session.Ref.Generation,
	}
	return nil
}

func (l *SloParticipantLedger) revokeTicket(token string) {
	if record := l.tickets[token]; record != nil && record.Status == ticketActive {
		record.Status = ticketRevoked
	}
}

// Leave removes one downstream participant from the session.
func (l *SloParticipantLedger) Leave(ref SessionRef, sp, localID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return err
	}
	if session.State == StateSuperseded {
		return ErrStaleGeneration
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return ErrSessionClosed
	}
	participant, exists := session.Participants[sp]
	if !exists || participant.LocalID != localID {
		return ErrParticipantNotFound
	}

	if token := session.CurrentTickets[sp]; token != "" {
		l.revokeTicket(token)
		delete(session.CurrentTickets, sp)
	}
	delete(session.Participants, sp)
	return nil
}

// IssueLogout mints a one shot logout ticket for one application.
func (l *SloParticipantLedger) IssueLogout(ref SessionRef, sp string) (LogoutTicket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return LogoutTicket{}, err
	}
	if session.State == StateSuperseded {
		return LogoutTicket{}, ErrStaleGeneration
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return LogoutTicket{}, ErrSessionClosed
	}
	participant, exists := session.Participants[sp]
	if !exists {
		return LogoutTicket{}, ErrParticipantNotFound
	}
	if _, exists := session.Receipts[sp]; exists {
		return LogoutTicket{}, ErrReceiptExists
	}

	if previous := session.CurrentTickets[sp]; previous != "" {
		l.revokeTicket(previous)
	}

	now := l.currentTime()
	expiresAt := now.Add(l.cfg.TicketTTL)
	if expiresAt.After(session.Ref.ExpiresAt) {
		expiresAt = session.Ref.ExpiresAt
	}
	ticket := LogoutTicket{
		Token:      l.newToken(),
		SessionID:  session.Ref.ID,
		SP:         sp,
		Generation: session.Ref.Generation,
		IssuedAt:   now,
		ExpiresAt:  expiresAt,
	}
	l.tickets[ticket.Token] = &ticketRecord{
		Ticket:  ticket,
		LocalID: participant.LocalID,
		Status:  ticketActive,
	}
	session.CurrentTickets[sp] = ticket.Token
	session.State = StateLoggingOut
	return ticket, nil
}

// Redeem consumes a logout ticket exactly once.
func (l *SloParticipantLedger) Redeem(ticket string) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record := l.tickets[ticket]
	if record == nil {
		return Outcome{}, ErrTicketNotFound
	}
	record.Ticket.Attempts++
	switch record.Status {
	case ticketConsumed:
		return Outcome{}, ErrTicketConsumed
	case ticketRevoked:
		return Outcome{}, ErrTicketRevoked
	}

	session := l.sessions[record.Ticket.SessionID]
	if session == nil {
		return Outcome{}, ErrSessionNotFound
	}
	if identity := l.identities[identityKey{Tenant: session.Ref.Tenant, Subject: session.Ref.Subject}]; identity != nil && identity.Generation > record.Ticket.Generation {
		return Outcome{}, ErrGenerationExpired
	}
	if session.Ref.Generation > record.Ticket.Generation || session.State == StateSuperseded {
		return Outcome{}, ErrGenerationExpired
	}

	now := l.currentTime()
	if !now.Before(record.Ticket.ExpiresAt) {
		return Outcome{}, ErrTicketExpired
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return Outcome{}, ErrSessionClosed
	}

	participant, exists := session.Participants[record.Ticket.SP]
	if !exists || participant.LocalID != record.LocalID {
		record.Status = ticketRevoked
		if session.CurrentTickets[record.Ticket.SP] == record.Ticket.Token {
			delete(session.CurrentTickets, record.Ticket.SP)
		}
		return Outcome{}, ErrTicketRevoked
	}
	if _, exists := session.Receipts[record.Ticket.SP]; exists {
		return Outcome{}, ErrReceiptExists
	}

	receipt := Receipt{
		SP:         record.Ticket.SP,
		LocalID:    participant.LocalID,
		Generation: session.Ref.Generation,
		RecordedAt: now,
	}
	record.Status = ticketConsumed
	session.Receipts[receipt.SP] = receipt
	delete(session.CurrentTickets, receipt.SP)
	return Outcome{
		Ticket:     record.Ticket.Token,
		SP:         receipt.SP,
		LocalID:    receipt.LocalID,
		Generation: receipt.Generation,
		Receipt:    receipt,
	}, nil
}

// Fail records a failure receipt for one application.
func (l *SloParticipantLedger) Fail(ref SessionRef, sp, reason string) (Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return Receipt{}, err
	}
	if session.State == StateSuperseded {
		return Receipt{}, ErrStaleGeneration
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return Receipt{}, ErrSessionClosed
	}
	participant, exists := session.Participants[sp]
	if !exists {
		return Receipt{}, ErrParticipantNotFound
	}
	if _, exists := session.Receipts[sp]; exists {
		return Receipt{}, ErrReceiptExists
	}

	if token := session.CurrentTickets[sp]; token != "" {
		l.revokeTicket(token)
		delete(session.CurrentTickets, sp)
	}
	receipt := Receipt{
		SP:         sp,
		LocalID:    participant.LocalID,
		Generation: session.Ref.Generation,
		Failed:     true,
		Reason:     reason,
		RecordedAt: l.currentTime(),
	}
	session.Receipts[sp] = receipt
	session.State = StateLoggingOut
	return receipt, nil
}

// Complete seals the logout and returns the receipt report.
func (l *SloParticipantLedger) Complete(ref SessionRef) (Report, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return Report{}, err
	}
	if session.State == StateSuperseded {
		return Report{}, ErrStaleGeneration
	}
	if session.State == StateAbandoned {
		return Report{}, ErrSessionClosed
	}
	if session.State == StateCompleted {
		return reportFor(session), nil
	}

	for sp := range session.Participants {
		if _, exists := session.Receipts[sp]; !exists {
			return Report{}, ErrLogoutIncomplete
		}
	}
	session.State = StateCompleted
	session.CompletedAt = l.currentTime()
	return reportFor(session), nil
}

func reportFor(session *sessionRecord) Report {
	receipts := make([]Receipt, 0, len(session.Receipts))
	for _, receipt := range session.Receipts {
		receipts = append(receipts, receipt)
	}
	sort.Slice(receipts, func(i, j int) bool {
		return receipts[i].SP < receipts[j].SP
	})
	return Report{
		SessionID:   session.Ref.ID,
		Generation:  session.Ref.Generation,
		CompletedAt: session.CompletedAt,
		Receipts:    receipts,
	}
}

// Participants lists the applications joined to the session.
func (l *SloParticipantLedger) Participants(ref SessionRef) ([]Participant, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return nil, err
	}
	participants := make([]Participant, 0, len(session.Participants))
	for _, participant := range session.Participants {
		participants = append(participants, participant)
	}
	sort.Slice(participants, func(i, j int) bool {
		return participants[i].SP < participants[j].SP
	})
	return participants, nil
}

// Abandon closes a session without a complete logout.
func (l *SloParticipantLedger) Abandon(ref SessionRef, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return err
	}
	if session.State == StateSuperseded {
		return ErrStaleGeneration
	}
	if session.State != StateOpen && session.State != StateLoggingOut {
		return ErrSessionClosed
	}
	for _, token := range session.CurrentTickets {
		l.revokeTicket(token)
	}
	session.CurrentTickets = make(map[string]string)
	session.State = StateAbandoned
	session.Reason = reason
	return nil
}

// Session reports the state of one session generation.
func (l *SloParticipantLedger) Session(ref SessionRef) (SessionInfo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session, err := l.sessionForRef(ref)
	if err != nil {
		return SessionInfo{}, err
	}
	return SessionInfo{
		Ref:          session.Ref,
		State:        session.State,
		Participants: len(session.Participants),
		Reason:       session.Reason,
	}, nil
}

// Sweep drops expired sessions and reports the count.
func (l *SloParticipantLedger) Sweep(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	removed := 0
	for id, session := range l.sessions {
		if now.Before(session.Ref.ExpiresAt) {
			continue
		}
		for token := range l.tickets {
			if l.tickets[token].Ticket.SessionID == id {
				delete(l.tickets, token)
			}
		}
		delete(l.sessions, id)
		identity := l.identities[identityKey{Tenant: session.Ref.Tenant, Subject: session.Ref.Subject}]
		if identity != nil && identity.CurrentSessionID == id {
			identity.CurrentSessionID = ""
		}
		removed++
	}
	return removed
}

// Snapshot serialises sessions, participants, tickets and receipts.
func (l *SloParticipantLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	identities := make([]identityRecord, 0, len(l.identities))
	for _, identity := range l.identities {
		identities = append(identities, *identity)
	}
	sort.Slice(identities, func(i, j int) bool {
		if identities[i].Tenant != identities[j].Tenant {
			return identities[i].Tenant < identities[j].Tenant
		}
		return identities[i].Subject < identities[j].Subject
	})

	state := snapshotState{
		Sessions:   l.sessions,
		Identities: identities,
		Tickets:    l.tickets,
		NextID:     l.nextID,
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version: snapshotVersion,
		Digest:  hex.EncodeToString(digest[:]),
		Payload: payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the ledger from a snapshot payload.
func (l *SloParticipantLedger) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.sessions = state.Sessions
	l.tickets = state.Tickets
	l.identities = make(map[identityKey]*identityRecord, len(state.Identities))
	for i := range state.Identities {
		identity := state.Identities[i]
		l.identities[identityKey{Tenant: identity.Tenant, Subject: identity.Subject}] = &identity
	}
	l.nextID = state.NextID
	return nil
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	var envelope snapshotEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return nil, ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	expected, err := hex.DecodeString(envelope.Digest)
	if err != nil || len(expected) != len(digest) || subtle.ConstantTimeCompare(expected, digest[:]) != 1 {
		return nil, ErrBadSnapshot
	}

	var state snapshotState
	if err := decodeStrictJSON(envelope.Payload, &state); err != nil {
		return nil, ErrBadSnapshot
	}
	if state.Sessions == nil || state.Tickets == nil {
		return nil, ErrBadSnapshot
	}
	if err := validateSnapshot(&state); err != nil {
		return nil, ErrBadSnapshot
	}
	return &state, nil
}

func decodeStrictJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func validateSnapshot(state *snapshotState) error {
	seenIdentities := make(map[identityKey]bool, len(state.Identities))
	for i := range state.Identities {
		identity := &state.Identities[i]
		if strings.TrimSpace(identity.Tenant) == "" || strings.TrimSpace(identity.Subject) == "" || identity.Generation <= 0 {
			return ErrBadSnapshot
		}
		key := identityKey{Tenant: identity.Tenant, Subject: identity.Subject}
		if seenIdentities[key] {
			return ErrBadSnapshot
		}
		seenIdentities[key] = true
		if identity.CurrentSessionID != "" {
			session := state.Sessions[identity.CurrentSessionID]
			if session == nil || session.Ref.Tenant != identity.Tenant || session.Ref.Subject != identity.Subject || session.Ref.Generation != identity.Generation {
				return ErrBadSnapshot
			}
		}
	}

	for id, session := range state.Sessions {
		if session == nil || id == "" || session.Ref.ID != id || strings.TrimSpace(session.Ref.Tenant) == "" ||
			strings.TrimSpace(session.Ref.Subject) == "" || session.Ref.Generation <= 0 || !validState(session.State) {
			return ErrBadSnapshot
		}
		if session.Participants == nil || session.Receipts == nil || session.CurrentTickets == nil {
			return ErrBadSnapshot
		}
		for sp, participant := range session.Participants {
			if sp == "" || participant.SP != sp || participant.Generation != session.Ref.Generation {
				return ErrBadSnapshot
			}
		}
		for sp, receipt := range session.Receipts {
			if sp == "" || receipt.SP != sp || receipt.Generation != session.Ref.Generation {
				return ErrBadSnapshot
			}
		}
		for sp, token := range session.CurrentTickets {
			if sp == "" || token == "" {
				return ErrBadSnapshot
			}
			ticket := state.Tickets[token]
			if ticket == nil || ticket.Ticket.SessionID != id || ticket.Ticket.SP != sp ||
				ticket.Ticket.Generation != session.Ref.Generation || ticket.Status != ticketActive {
				return ErrBadSnapshot
			}
		}
	}

	for token, ticket := range state.Tickets {
		if ticket == nil || token == "" || ticket.Ticket.Token != token || ticket.Ticket.SessionID == "" ||
			ticket.Ticket.SP == "" || ticket.Ticket.Generation <= 0 || !validTicketStatus(ticket.Status) {
			return ErrBadSnapshot
		}
		if state.Sessions[ticket.Ticket.SessionID] == nil {
			return ErrBadSnapshot
		}
	}
	return nil
}

func validState(state string) bool {
	switch state {
	case StateOpen, StateLoggingOut, StateCompleted, StateAbandoned, StateSuperseded:
		return true
	default:
		return false
	}
}

func validTicketStatus(status string) bool {
	switch status {
	case ticketActive, ticketRevoked, ticketConsumed:
		return true
	default:
		return false
	}
}
