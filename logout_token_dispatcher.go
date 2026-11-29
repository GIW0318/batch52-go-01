package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidClient        = errors.New("invalid logout client id")
	ErrUnknownClient        = errors.New("logout client not registered")
	ErrClientExists         = errors.New("logout client already registered")
	ErrInvalidEndpoint      = errors.New("invalid logout endpoint")
	ErrInvalidKeyGeneration = errors.New("invalid signing key generation")
	ErrInvalidSubject       = errors.New("invalid session subject")
	ErrInvalidSession       = errors.New("invalid session id")
	ErrNoClients            = errors.New("session has no dependent clients")
	ErrSessionUnknown       = errors.New("session index not found")
	ErrReasonRequired       = errors.New("termination reason required")
	ErrEventNotFound        = errors.New("logout event not found")
	ErrClientMismatch       = errors.New("logout event belongs to another client")
	ErrAlreadyAcknowledged  = errors.New("logout event already acknowledged")
	ErrEventSettled         = errors.New("logout event already settled")
	ErrBadSnapshot          = errors.New("malformed dispatcher snapshot")
)

// DispatcherConfig holds the delivery budget and retry ladder of one dispatcher.
type DispatcherConfig struct {
	MaxPendingPerClient int
	MaxRetries          int
	BackoffBase         time.Duration
	BackoffMax          time.Duration
	SessionIndexTTL     time.Duration
}

// SessionIndex maps a terminated session onto the opaque index shared with clients.
type SessionIndex struct {
	Index      string
	SessionID  string
	Subject    string
	Clients    []string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Terminated bool
}

// Delivery is one backend logout event queued for a single client.
type Delivery struct {
	EventID       string
	ClientID      string
	SessionID     string
	SessionIndex  string
	KeyGeneration string
	Reason        string
	Attempts      int
	Tier          int
	NextRetry     time.Time
	Acknowledged  bool
	Compensated   bool
}

// ClientStat summarises the delivery ledger of one client.
type ClientStat struct {
	ClientID     string
	Pending      int
	Acknowledged int
	Compensated  int
	Backpressure int
}

// LogoutTokenDispatcher fans a session termination out to every dependent client.
type LogoutTokenDispatcher struct {
	cfg DispatcherConfig
}

func NewLogoutTokenDispatcher(cfg DispatcherConfig) *LogoutTokenDispatcher {
	return &LogoutTokenDispatcher{cfg: cfg}
}

func (d *LogoutTokenDispatcher) SetNow(now time.Time) {
}

func (d *LogoutTokenDispatcher) RegisterClient(clientID, endpoint, keyGeneration string, requireSessionIndex bool) error {
	return errNotImplemented
}

func (d *LogoutTokenDispatcher) BeginSession(sessionID, subject string, clients []string) (SessionIndex, error) {
	return SessionIndex{}, errNotImplemented
}

func (d *LogoutTokenDispatcher) SessionIndexFor(sessionID string) (SessionIndex, bool) {
	return SessionIndex{}, false
}

func (d *LogoutTokenDispatcher) Terminate(sessionID, reason string) ([]Delivery, error) {
	return nil, errNotImplemented
}

func (d *LogoutTokenDispatcher) Ack(clientID, eventID string) error {
	return errNotImplemented
}

func (d *LogoutTokenDispatcher) Retry(clientID, eventID string) (Delivery, error) {
	return Delivery{}, errNotImplemented
}

func (d *LogoutTokenDispatcher) Reject(clientID, eventID, code string) error {
	return errNotImplemented
}

func (d *LogoutTokenDispatcher) Pending(clientID string) ([]Delivery, error) {
	return nil, errNotImplemented
}

func (d *LogoutTokenDispatcher) ClientStat(clientID string) (ClientStat, error) {
	return ClientStat{}, errNotImplemented
}

func (d *LogoutTokenDispatcher) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *LogoutTokenDispatcher) Restore(data []byte) error {
	return errNotImplemented
}
