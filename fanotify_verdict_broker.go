package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidHandler   = errors.New("invalid handler registration")
	ErrDuplicateHandler = errors.New("duplicate handler id")
	ErrHandlerNotFound  = errors.New("handler not found")
	ErrInvalidEvent     = errors.New("invalid event")
	ErrQueueFull        = errors.New("handler queue is full")
	ErrEventNotFound    = errors.New("event not found")
	ErrHandlerMismatch  = errors.New("event is owned by another handler")
	ErrAlreadyResolved  = errors.New("event already has a verdict")
	ErrInvalidVerdict   = errors.New("invalid verdict value")
	ErrDeferExhausted   = errors.New("event already deferred once")
	ErrInvalidCacheKey  = errors.New("invalid cache key")
	ErrInvalidTTL       = errors.New("cache ttl out of range")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Verdicts a handler may return.
const (
	VerdictAllow = "allow"
	VerdictDeny  = "deny"
	VerdictDefer = "defer"
)

// Operations carried by permission events.
const (
	OpOpenRead  = "open_read"
	OpOpenWrite = "open_write"
	OpRename    = "rename"
	OpDelete    = "delete"
)

// BrokerConfig carries the timeout policy and queue ceilings.
type BrokerConfig struct {
	DefaultVerdict     string
	ResponseWindow     time.Duration
	DeferExtension     time.Duration
	MaxQueuePerHandler int
	MaxCacheTTL        time.Duration
}

// HandlerSpec is one registered verdict consumer.
type HandlerSpec struct {
	ID          string
	Prefixes    []string
	MaxInFlight int
}

// Event is one file access permission request.
type Event struct {
	Mount string
	Path  string
	Inode uint64
	Op    string
}

// SubmitResult is returned for every accepted event.
type SubmitResult struct {
	EventID   string
	HandlerID string
	Remaining time.Duration
	Queued    bool
	Resolved  bool
	Verdict   string
}

// PendingEvent describes one in-flight or queued event.
type PendingEvent struct {
	ID        string
	HandlerID string
	Event     Event
	Queued    bool
	Deadline  time.Time
	Defers    int
}

// CacheKey identifies one cached conclusion.
type CacheKey struct {
	HandlerID string
	Mount     string
	Inode     uint64
	Op        string
}

// BrokerStats exposes the broker ledger.
type BrokerStats struct {
	Submitted    int
	Resolved     int
	Expired      int
	Queued       int
	CacheEntries int
}

// FanotifyVerdictBroker routes permission events and collects verdicts.
type FanotifyVerdictBroker struct {
	cfg BrokerConfig
}

func NewFanotifyVerdictBroker(cfg BrokerConfig) *FanotifyVerdictBroker {
	return &FanotifyVerdictBroker{cfg: cfg}
}

func (b *FanotifyVerdictBroker) SetNow(now time.Time) {
}

func (b *FanotifyVerdictBroker) RegisterHandler(h HandlerSpec) error {
	return errNotImplemented
}

func (b *FanotifyVerdictBroker) UnregisterHandler(handlerID string) int {
	return 0
}

func (b *FanotifyVerdictBroker) RestartHandler(handlerID string) int {
	return 0
}

func (b *FanotifyVerdictBroker) Submit(ev Event) (SubmitResult, error) {
	return SubmitResult{}, errNotImplemented
}

func (b *FanotifyVerdictBroker) Pending(eventID string) (PendingEvent, bool) {
	return PendingEvent{}, false
}

func (b *FanotifyVerdictBroker) Verdict(eventID, handlerID, verdict string) error {
	return errNotImplemented
}

func (b *FanotifyVerdictBroker) Expire() int {
	return 0
}

func (b *FanotifyVerdictBroker) Result(eventID string) (string, bool) {
	return "", false
}

func (b *FanotifyVerdictBroker) Cache(key CacheKey, verdict string, ttl time.Duration) error {
	return errNotImplemented
}

func (b *FanotifyVerdictBroker) Lookup(key CacheKey) (string, bool) {
	return "", false
}

func (b *FanotifyVerdictBroker) InvalidateInode(mount string, inode uint64) int {
	return 0
}

func (b *FanotifyVerdictBroker) InFlight(handlerID string) int {
	return 0
}

func (b *FanotifyVerdictBroker) Stats() BrokerStats {
	return BrokerStats{}
}

func (b *FanotifyVerdictBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (b *FanotifyVerdictBroker) Restore(data []byte) error {
	return errNotImplemented
}
