package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTopic     = errors.New("invalid topic name")
	ErrTopicExists      = errors.New("topic already exists")
	ErrUnknownTopic     = errors.New("topic not found")
	ErrInvalidConsumer  = errors.New("invalid consumer name")
	ErrUnknownSub       = errors.New("subscription not found")
	ErrInvalidLimit     = errors.New("invalid poll limit")
	ErrInvalidAck       = errors.New("invalid acknowledgement position")
	ErrInvalidResume    = errors.New("invalid resume position")
	ErrInvalidBuffer    = errors.New("invalid buffer capacity")
	ErrInvalidRetention = errors.New("invalid retention capacity")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// SubID identifies one subscription.
type SubID string

// Filter decides whether an event is delivered to a subscription.
type Filter struct {
	Prefix string
	Tag    string
}

// Event is one published message.
type Event struct {
	Seq     int64
	Topic   string
	Subject string
	Tag     string
	Payload string
}

// BufferStat reports one subscription buffer and cursors.
type BufferStat struct {
	SubID     SubID
	Pending   int
	Cursor    int64
	Acked     int64
	Dropped   int64
	Truncated bool
}

// Stats reports hub counters.
type Stats struct {
	Topics        int
	Subs          int
	Published     int64
	Delivered     int64
	Filtered      int64
	DroppedOldest int64
	Rejected      int64
}

// SubscriptionFanoutHub distributes topic events to filtered subscriptions.
type SubscriptionFanoutHub struct {
	mu sync.Mutex
}

func NewSubscriptionFanoutHub() *SubscriptionFanoutHub {
	return &SubscriptionFanoutHub{}
}

func (h *SubscriptionFanoutHub) CreateTopic(name string) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) Subscribe(topic, consumer string, filter Filter) (SubID, error) {
	return "", errNotImplemented
}

func (h *SubscriptionFanoutHub) Unsubscribe(id string) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) Publish(topic string, ev Event) (int, error) {
	return 0, errNotImplemented
}

func (h *SubscriptionFanoutHub) Poll(id string, max int) ([]Event, error) {
	return nil, errNotImplemented
}

func (h *SubscriptionFanoutHub) Ack(id string, seq int64) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) Resume(id string, from int64) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) BufferStat(id string) BufferStat {
	return BufferStat{}
}

func (h *SubscriptionFanoutHub) SetBuffer(n int) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) SetRetention(n int) error {
	return errNotImplemented
}

func (h *SubscriptionFanoutHub) Stats() Stats {
	return Stats{}
}

func (h *SubscriptionFanoutHub) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (h *SubscriptionFanoutHub) Restore(data []byte) error {
	return errNotImplemented
}
