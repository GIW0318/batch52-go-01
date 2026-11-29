package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSession     = errors.New("invalid session")
	ErrDuplicateSession   = errors.New("duplicate session")
	ErrUnknownSession     = errors.New("unknown session")
	ErrInvalidPolicy      = errors.New("invalid clipboard policy")
	ErrChannelClosed      = errors.New("clipboard channel closed")
	ErrChannelExists      = errors.New("clipboard channel already open")
	ErrInvalidItem        = errors.New("invalid clipboard item")
	ErrKindRejected       = errors.New("clipboard kind not allowed")
	ErrNoItem             = errors.New("no clipboard item")
	ErrCrossTenant        = errors.New("cross tenant clipboard transfer rejected")
	ErrTenantQuota        = errors.New("tenant clipboard quota exceeded")
	ErrInvalidSink        = errors.New("invalid clipboard sink")
	ErrAlreadyQuarantined = errors.New("clipboard item already quarantined")
	ErrInvalidReason      = errors.New("invalid quarantine reason")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// Policy is the per-channel clipboard rule set.
type Policy struct {
	Direction            string
	Kinds                []string
	MaxBytes             int
	MaxItems             int
	MaxTenantBytes       int64
	MaxChannelsPerTenant int
	MaxItemsPerTenant    int
}

// Item is one clipboard payload.
type Item struct {
	Kind       string
	Data       []byte
	Source     string
	Tenant     string
	At         time.Time
	Seq        int64
	Incomplete bool
}

// Channel is one session direction of the clipboard.
type Channel struct {
	ID        string
	SessionID string
	Tenant    string
	Direction string
	Policy    Policy
}

// Receipt is the outcome of one Publish call.
type Receipt struct {
	ChannelID string
	Seq       int64
	Accepted  bool
	Truncated bool
	Dropped   bool
	Reason    string
}

// Sink receives published items.
type Sink interface {
	Deliver(item Item) error
}

// Stats is the per-channel ledger.
type Stats struct {
	Published  int
	Rejected   int
	Truncated  int
	Evicted    int
	Cleared    int
	Delivered  int
	SinkErrors int
}

// Usage is the per-tenant clipboard footprint.
type Usage struct {
	Tenant   string
	Channels int
	Items    int
	Bytes    int64
}

// ClipboardBroker moves clipboard payloads between sessions and the host.
type ClipboardBroker struct {
	now time.Time
}

func NewClipboardBroker() *ClipboardBroker {
	return &ClipboardBroker{}
}

func (b *ClipboardBroker) SetNow(now time.Time) {
}

func (b *ClipboardBroker) RegisterSession(sessionID, tenant string) error {
	return errNotImplemented
}

func (b *ClipboardBroker) Open(sessionID string, policy Policy) (Channel, error) {
	return Channel{}, errNotImplemented
}

func (b *ClipboardBroker) Publish(channelID string, item Item) (Receipt, error) {
	return Receipt{}, errNotImplemented
}

func (b *ClipboardBroker) Fetch(channelID string, kinds []string) (Item, error) {
	return Item{}, errNotImplemented
}

func (b *ClipboardBroker) Subscribe(channelID string, sink Sink) error {
	return errNotImplemented
}

func (b *ClipboardBroker) SetPolicy(channelID string, p Policy) error {
	return errNotImplemented
}

func (b *ClipboardBroker) Clear(channelID string, reason string) error {
	return errNotImplemented
}

func (b *ClipboardBroker) Close(channelID string) (Stats, error) {
	return Stats{}, errNotImplemented
}

func (b *ClipboardBroker) ChannelStats(channelID string) (Stats, error) {
	return Stats{}, errNotImplemented
}

func (b *ClipboardBroker) Usage(tenant string) (Usage, error) {
	return Usage{}, errNotImplemented
}

func (b *ClipboardBroker) Quarantine(item Item, reason string) error {
	return errNotImplemented
}

func (b *ClipboardBroker) Quarantined() []Item {
	return nil
}

func (b *ClipboardBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (b *ClipboardBroker) Restore(data []byte) error {
	return errNotImplemented
}
