package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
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

const (
	defaultBufferCap = 64
	defaultRetention = 256
)

// SubID identifies one subscription.
type SubID string

// Filter decides whether an event is delivered to a subscription.
type Filter struct {
	Prefix string
	Tag    string
}

func (f Filter) matches(ev Event) bool {
	if f.Prefix != "" && !strings.HasPrefix(ev.Subject, f.Prefix) {
		return false
	}
	if f.Tag != "" && ev.Tag != f.Tag {
		return false
	}
	return true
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

type topicState struct {
	Name string
	Last int64
	Log  []Event
}

type subState struct {
	ID          SubID
	Topic       string
	Consumer    string
	Filter      Filter
	Buffer      []Event
	Cursor      int64
	Acked       int64
	Dropped     int64
	DroppedUpTo int64
	Truncated   bool
}

// SubscriptionFanoutHub distributes topic events to filtered subscriptions.
type SubscriptionFanoutHub struct {
	mu        sync.Mutex
	topics    map[string]*topicState
	subs      map[SubID]*subState
	bufferCap int
	retention int
	subSeq    int64

	published     int64
	delivered     int64
	filtered      int64
	droppedOldest int64
	rejected      int64
}

func NewSubscriptionFanoutHub() *SubscriptionFanoutHub {
	return &SubscriptionFanoutHub{
		topics:    make(map[string]*topicState),
		subs:      make(map[SubID]*subState),
		bufferCap: defaultBufferCap,
		retention: defaultRetention,
	}
}

func (h *SubscriptionFanoutHub) CreateTopic(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(name) == "" {
		h.rejected++
		return ErrInvalidTopic
	}
	if _, ok := h.topics[name]; ok {
		h.rejected++
		return ErrTopicExists
	}
	h.topics[name] = &topicState{Name: name}
	return nil
}

func (h *SubscriptionFanoutHub) Subscribe(topic, consumer string, filter Filter) (SubID, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.topics[topic]; !ok {
		h.rejected++
		return "", ErrUnknownTopic
	}
	if strings.TrimSpace(consumer) == "" {
		h.rejected++
		return "", ErrInvalidConsumer
	}
	h.subSeq++
	id := SubID(fmt.Sprintf("sub-%d", h.subSeq))
	h.subs[id] = &subState{
		ID:       id,
		Topic:    topic,
		Consumer: consumer,
		Filter:   filter,
	}
	return id, nil
}

func (h *SubscriptionFanoutHub) Unsubscribe(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[SubID(id)]; !ok {
		h.rejected++
		return ErrUnknownSub
	}
	delete(h.subs, SubID(id))
	return nil
}

func (h *SubscriptionFanoutHub) Publish(topic string, ev Event) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tp, ok := h.topics[topic]
	if !ok {
		h.rejected++
		return 0, ErrUnknownTopic
	}
	tp.Last++
	ev.Seq = tp.Last
	ev.Topic = topic
	tp.Log = append(tp.Log, ev)
	if len(tp.Log) > h.retention {
		tp.Log = append([]Event(nil), tp.Log[len(tp.Log)-h.retention:]...)
	}
	h.published++

	matched := 0
	for _, sub := range h.subs {
		if sub.Topic != topic {
			continue
		}
		if !sub.Filter.matches(ev) {
			h.filtered++
			continue
		}
		matched++
		h.delivered++
		sub.Buffer = append(sub.Buffer, ev)
		for len(sub.Buffer) > h.bufferCap {
			dropped := sub.Buffer[0]
			sub.Buffer = sub.Buffer[1:]
			sub.Cursor = dropped.Seq
			sub.Dropped++
			if dropped.Seq > sub.DroppedUpTo {
				sub.DroppedUpTo = dropped.Seq
			}
			h.droppedOldest++
		}
	}
	return matched, nil
}

func (h *SubscriptionFanoutHub) Poll(id string, max int) ([]Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if max <= 0 {
		h.rejected++
		return nil, ErrInvalidLimit
	}
	sub, ok := h.subs[SubID(id)]
	if !ok {
		h.rejected++
		return nil, ErrUnknownSub
	}
	n := max
	if n > len(sub.Buffer) {
		n = len(sub.Buffer)
	}
	out := make([]Event, n)
	copy(out, sub.Buffer[:n])
	sub.Buffer = sub.Buffer[n:]
	if n > 0 {
		sub.Cursor = out[n-1].Seq
	}
	return out, nil
}

func (h *SubscriptionFanoutHub) Ack(id string, seq int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	sub, ok := h.subs[SubID(id)]
	if !ok {
		h.rejected++
		return ErrUnknownSub
	}
	if seq < 0 || seq > sub.Cursor || seq < sub.Acked {
		h.rejected++
		return ErrInvalidAck
	}
	sub.Acked = seq
	return nil
}

func (h *SubscriptionFanoutHub) Resume(id string, from int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	sub, ok := h.subs[SubID(id)]
	if !ok {
		h.rejected++
		return ErrUnknownSub
	}
	tp := h.topics[sub.Topic]
	if from <= 0 || from > tp.Last {
		h.rejected++
		return ErrInvalidResume
	}
	start := from
	if len(tp.Log) > 0 && start < tp.Log[0].Seq {
		start = tp.Log[0].Seq
		sub.Truncated = true
	}
	if start <= sub.DroppedUpTo {
		start = sub.DroppedUpTo + 1
		sub.Truncated = true
	}
	buf := make([]Event, 0, len(tp.Log))
	for _, ev := range tp.Log {
		if ev.Seq >= start && sub.Filter.matches(ev) {
			buf = append(buf, ev)
		}
	}
	sub.Buffer = buf
	sub.Cursor = start - 1
	return nil
}

func (h *SubscriptionFanoutHub) BufferStat(id string) BufferStat {
	h.mu.Lock()
	defer h.mu.Unlock()
	sub, ok := h.subs[SubID(id)]
	if !ok {
		return BufferStat{SubID: SubID(id)}
	}
	return BufferStat{
		SubID:     sub.ID,
		Pending:   len(sub.Buffer),
		Cursor:    sub.Cursor,
		Acked:     sub.Acked,
		Dropped:   sub.Dropped,
		Truncated: sub.Truncated,
	}
}

func (h *SubscriptionFanoutHub) SetBuffer(n int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n < 1 {
		h.rejected++
		return ErrInvalidBuffer
	}
	h.bufferCap = n
	for _, sub := range h.subs {
		for len(sub.Buffer) > h.bufferCap {
			dropped := sub.Buffer[0]
			sub.Buffer = sub.Buffer[1:]
			sub.Cursor = dropped.Seq
			sub.Dropped++
			if dropped.Seq > sub.DroppedUpTo {
				sub.DroppedUpTo = dropped.Seq
			}
			h.droppedOldest++
		}
	}
	return nil
}

func (h *SubscriptionFanoutHub) SetRetention(n int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n < 1 {
		h.rejected++
		return ErrInvalidRetention
	}
	h.retention = n
	for _, tp := range h.topics {
		if len(tp.Log) > h.retention {
			tp.Log = append([]Event(nil), tp.Log[len(tp.Log)-h.retention:]...)
		}
	}
	return nil
}

func (h *SubscriptionFanoutHub) Stats() Stats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Stats{
		Topics:        len(h.topics),
		Subs:          len(h.subs),
		Published:     h.published,
		Delivered:     h.delivered,
		Filtered:      h.filtered,
		DroppedOldest: h.droppedOldest,
		Rejected:      h.rejected,
	}
}

type snapshot struct {
	BufferCap     int                    `json:"buffer_cap"`
	Retention     int                    `json:"retention"`
	SubSeq        int64                  `json:"sub_seq"`
	Published     int64                  `json:"published"`
	Delivered     int64                  `json:"delivered"`
	Filtered      int64                  `json:"filtered"`
	DroppedOldest int64                  `json:"dropped_oldest"`
	Rejected      int64                  `json:"rejected"`
	Topics        map[string]*topicState `json:"topics"`
	Subs          map[SubID]*subState    `json:"subs"`
}

func (h *SubscriptionFanoutHub) Snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	snap := snapshot{
		BufferCap:     h.bufferCap,
		Retention:     h.retention,
		SubSeq:        h.subSeq,
		Published:     h.published,
		Delivered:     h.delivered,
		Filtered:      h.filtered,
		DroppedOldest: h.droppedOldest,
		Rejected:      h.rejected,
		Topics:        h.topics,
		Subs:          h.subs,
	}
	return json.Marshal(snap)
}

func (h *SubscriptionFanoutHub) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.BufferCap < 1 || snap.Retention < 1 || snap.Topics == nil || snap.Subs == nil {
		return ErrBadSnapshot
	}
	for _, tp := range snap.Topics {
		if tp == nil {
			return ErrBadSnapshot
		}
	}
	for _, sub := range snap.Subs {
		if sub == nil {
			return ErrBadSnapshot
		}
		if _, ok := snap.Topics[sub.Topic]; !ok {
			return ErrBadSnapshot
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bufferCap = snap.BufferCap
	h.retention = snap.Retention
	h.subSeq = snap.SubSeq
	h.published = snap.Published
	h.delivered = snap.Delivered
	h.filtered = snap.Filtered
	h.droppedOldest = snap.DroppedOldest
	h.rejected = snap.Rejected
	h.topics = snap.Topics
	h.subs = snap.Subs
	return nil
}
