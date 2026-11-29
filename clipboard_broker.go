package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

	snapshotVersion = 1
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

type channelState struct {
	id          string
	sessionID   string
	tenant      string
	direction   string
	policy      Policy
	items       []Item
	stats       Stats
	nextSeq     int64
	closed      bool
	generation  uint64
	clearReason string
	sinks       []Sink

	deliveryMu   sync.Mutex
	deliveryCond *sync.Cond
	deliveryDone int64
}

type quarantineRecord struct {
	item   Item
	reason string
}

type clearRecord struct {
	ChannelID string    `json:"channel_id"`
	SessionID string    `json:"session_id"`
	Tenant    string    `json:"tenant"`
	Reason    string    `json:"reason"`
	At        time.Time `json:"at"`
}

// ClipboardBroker moves clipboard payloads between sessions and the host.
type ClipboardBroker struct {
	mu sync.Mutex

	now           time.Time
	sessions      map[string]string
	channels      map[string]*channelState
	quarantine    []quarantineRecord
	quarantineIDs map[string]struct{}
	clears        []clearRecord
	nextChannelID uint64
}

func NewClipboardBroker() *ClipboardBroker {
	return &ClipboardBroker{
		now:           time.Now(),
		sessions:      make(map[string]string),
		channels:      make(map[string]*channelState),
		quarantineIDs: make(map[string]struct{}),
	}
}

func (b *ClipboardBroker) SetNow(now time.Time) {
	b.mu.Lock()
	b.now = now
	b.mu.Unlock()
}

func (b *ClipboardBroker) RegisterSession(sessionID, tenant string) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(tenant) == "" {
		return ErrInvalidSession
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.sessions[sessionID]; ok {
		return ErrDuplicateSession
	}
	b.sessions[sessionID] = tenant
	return nil
}

func (b *ClipboardBroker) Open(sessionID string, policy Policy) (Channel, error) {
	if !validPolicy(policy) {
		return Channel{}, ErrInvalidPolicy
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	tenant, ok := b.sessions[sessionID]
	if !ok {
		return Channel{}, ErrUnknownSession
	}
	for _, c := range b.channels {
		if !c.closed && c.sessionID == sessionID && c.direction == policy.Direction {
			return Channel{}, ErrChannelExists
		}
	}

	channels := 0
	for _, c := range b.channels {
		if !c.closed && c.tenant == tenant {
			channels++
		}
	}
	if channels+1 > policy.MaxChannelsPerTenant {
		return Channel{}, ErrTenantQuota
	}

	var channelID string
	for {
		b.nextChannelID++
		channelID = fmt.Sprintf("ch-%d", b.nextChannelID)
		if _, exists := b.channels[channelID]; !exists {
			break
		}
	}
	c := &channelState{
		id:        channelID,
		sessionID: sessionID,
		tenant:    tenant,
		direction: policy.Direction,
		policy:    clonePolicy(policy),
		nextSeq:   1,
	}
	c.deliveryCond = sync.NewCond(&c.deliveryMu)
	b.channels[c.id] = c

	return Channel{
		ID:        c.id,
		SessionID: c.sessionID,
		Tenant:    c.tenant,
		Direction: c.direction,
		Policy:    clonePolicy(c.policy),
	}, nil
}

func (b *ClipboardBroker) Publish(channelID string, item Item) (Receipt, error) {
	receipt := Receipt{ChannelID: channelID}

	b.mu.Lock()
	c, ok := b.channels[channelID]
	if !ok {
		b.mu.Unlock()
		return receipt, ErrChannelClosed
	}
	if c.closed {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrChannelClosed), ErrChannelClosed
	}
	original := c
	generation := c.generation
	b.mu.Unlock()

	b.mu.Lock()
	c, ok = b.channels[channelID]
	if !ok {
		b.mu.Unlock()
		return receipt, ErrChannelClosed
	}
	if c != original {
		receipt.Dropped = true
		receipt.Reason = "channel state replaced"
		b.mu.Unlock()
		return receipt, nil
	}
	if c.closed {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrChannelClosed), ErrChannelClosed
	}
	if c.generation != generation {
		receipt.Dropped = true
		receipt.Reason = c.clearReason
		b.mu.Unlock()
		return receipt, nil
	}

	if strings.TrimSpace(item.Kind) == "" {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrInvalidItem), ErrInvalidItem
	}
	if item.Tenant != "" && item.Tenant != c.tenant {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrCrossTenant), ErrCrossTenant
	}
	if !kindAllowed(c.policy, item.Kind) {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrKindRejected), ErrKindRejected
	}

	data := item.Data
	truncated := len(data) > c.policy.MaxBytes
	if truncated {
		data = data[:c.policy.MaxBytes]
	}
	stored := Item{
		Kind:       item.Kind,
		Data:       append([]byte(nil), data...),
		Source:     item.Source,
		Tenant:     c.tenant,
		At:         item.At,
		Incomplete: item.Incomplete || truncated,
	}
	if stored.Source == "" {
		stored.Source = c.sessionID
	}
	if stored.At.IsZero() {
		stored.At = b.now
	}

	evict := len(c.items) + 1 - c.policy.MaxItems
	if evict < 0 {
		evict = 0
	}
	usage := b.usageLocked(c.tenant)
	var evictedBytes int64
	for i := 0; i < evict && i < len(c.items); i++ {
		evictedBytes += int64(len(c.items[i].Data))
	}
	if usage.Items-evict+1 > c.policy.MaxItemsPerTenant ||
		usage.Bytes-evictedBytes+int64(len(stored.Data)) > c.policy.MaxTenantBytes {
		c.stats.Rejected++
		b.mu.Unlock()
		return reject(&receipt, ErrTenantQuota), ErrTenantQuota
	}

	stored.Seq = c.nextSeq
	c.nextSeq++
	c.items = append(c.items, stored)
	if evict > 0 {
		kept := make([]Item, len(c.items)-evict)
		copy(kept, c.items[evict:])
		c.items = kept
		c.stats.Evicted += evict
	}
	c.stats.Published++
	if truncated {
		c.stats.Truncated++
	}
	receipt.Seq = stored.Seq
	receipt.Accepted = true
	receipt.Truncated = truncated
	sinks := append([]Sink(nil), c.sinks...)
	b.mu.Unlock()

	c.deliver(b, stored, sinks, generation)
	return receipt, nil
}

func (b *ClipboardBroker) Fetch(channelID string, kinds []string) (Item, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	c, ok := b.channels[channelID]
	if !ok || c.closed {
		return Item{}, ErrChannelClosed
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		if len(kinds) == 0 || contains(kinds, c.items[i].Kind) {
			return cloneItem(c.items[i]), nil
		}
	}
	return Item{}, ErrNoItem
}

func (b *ClipboardBroker) Subscribe(channelID string, sink Sink) error {
	if isNilSink(sink) {
		return ErrInvalidSink
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.channels[channelID]
	if !ok || c.closed {
		return ErrChannelClosed
	}
	c.sinks = append(c.sinks, sink)
	return nil
}

func (b *ClipboardBroker) SetPolicy(channelID string, p Policy) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	c, ok := b.channels[channelID]
	if !ok || c.closed {
		return ErrChannelClosed
	}
	if !validPolicy(p) || p.Direction != c.direction {
		return ErrInvalidPolicy
	}

	c.policy = clonePolicy(p)
	excess := len(c.items) - c.policy.MaxItems
	if excess > 0 {
		kept := make([]Item, len(c.items)-excess)
		copy(kept, c.items[excess:])
		c.items = kept
		c.stats.Evicted += excess
	}
	return nil
}

func (b *ClipboardBroker) Clear(channelID string, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	c, ok := b.channels[channelID]
	if !ok || c.closed {
		return ErrChannelClosed
	}
	c.generation++
	c.clearReason = reason
	c.items = nil
	c.stats.Cleared++
	b.clears = append(b.clears, clearRecord{
		ChannelID: c.id,
		SessionID: c.sessionID,
		Tenant:    c.tenant,
		Reason:    reason,
		At:        b.now,
	})
	return nil
}

func (b *ClipboardBroker) Close(channelID string) (Stats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	c, ok := b.channels[channelID]
	if !ok {
		return Stats{}, ErrChannelClosed
	}
	if c.closed {
		return c.stats, nil
	}

	c.closed = true
	c.generation++
	c.items = nil
	c.sinks = nil
	return c.stats, nil
}

func (b *ClipboardBroker) ChannelStats(channelID string) (Stats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	c, ok := b.channels[channelID]
	if !ok {
		return Stats{}, ErrChannelClosed
	}
	return c.stats, nil
}

func (b *ClipboardBroker) Usage(tenant string) (Usage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.usageLocked(tenant), nil
}

func (b *ClipboardBroker) Quarantine(item Item, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	if strings.TrimSpace(item.Kind) == "" {
		return ErrInvalidItem
	}

	stored := cloneItem(item)
	if stored.At.IsZero() {
		b.mu.Lock()
		stored.At = b.now
		b.mu.Unlock()
	}
	key := quarantineKey(stored)

	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.quarantineIDs[key]; exists {
		return ErrAlreadyQuarantined
	}
	b.quarantineIDs[key] = struct{}{}
	b.quarantine = append(b.quarantine, quarantineRecord{item: stored, reason: reason})
	return nil
}

func (b *ClipboardBroker) Quarantined() []Item {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]Item, len(b.quarantine))
	for i := range b.quarantine {
		out[i] = cloneItem(b.quarantine[i].item)
	}
	return out
}

type snapshotPayload struct {
	Version       int                  `json:"version"`
	NextChannelID uint64               `json:"next_channel_id"`
	Sessions      []snapshotSession    `json:"sessions"`
	Channels      []snapshotChannel    `json:"channels"`
	Quarantine    []snapshotQuarantine `json:"quarantine"`
	Clears        []clearRecord        `json:"clears,omitempty"`
}

type snapshotSession struct {
	ID     string `json:"id"`
	Tenant string `json:"tenant"`
}

type snapshotChannel struct {
	Channel     Channel `json:"channel"`
	Items       []Item  `json:"items"`
	Stats       Stats   `json:"stats"`
	NextSeq     int64   `json:"next_seq"`
	Closed      bool    `json:"closed"`
	ClearReason string  `json:"clear_reason,omitempty"`
	Generation  uint64  `json:"generation"`
}

type snapshotQuarantine struct {
	Item   Item   `json:"item"`
	Reason string `json:"reason"`
}

func (b *ClipboardBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Version:       snapshotVersion,
		NextChannelID: b.nextChannelID,
		Sessions:      make([]snapshotSession, 0, len(b.sessions)),
		Channels:      make([]snapshotChannel, 0, len(b.channels)),
		Quarantine:    make([]snapshotQuarantine, 0, len(b.quarantine)),
		Clears:        append([]clearRecord(nil), b.clears...),
	}
	for id, tenant := range b.sessions {
		payload.Sessions = append(payload.Sessions, snapshotSession{ID: id, Tenant: tenant})
	}
	sort.Slice(payload.Sessions, func(i, j int) bool {
		return payload.Sessions[i].ID < payload.Sessions[j].ID
	})
	for _, c := range b.channels {
		items := make([]Item, len(c.items))
		for i := range c.items {
			items[i] = cloneItem(c.items[i])
		}
		payload.Channels = append(payload.Channels, snapshotChannel{
			Channel: Channel{
				ID:        c.id,
				SessionID: c.sessionID,
				Tenant:    c.tenant,
				Direction: c.direction,
				Policy:    clonePolicy(c.policy),
			},
			Items:       items,
			Stats:       c.stats,
			NextSeq:     c.nextSeq,
			Closed:      c.closed,
			ClearReason: c.clearReason,
			Generation:  c.generation,
		})
	}
	sort.Slice(payload.Channels, func(i, j int) bool {
		return payload.Channels[i].Channel.ID < payload.Channels[j].Channel.ID
	})
	for _, q := range b.quarantine {
		payload.Quarantine = append(payload.Quarantine, snapshotQuarantine{
			Item:   cloneItem(q.item),
			Reason: q.reason,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (b *ClipboardBroker) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	sessions := make(map[string]string, len(payload.Sessions))
	for _, s := range payload.Sessions {
		if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.Tenant) == "" {
			return fmt.Errorf("%w: invalid session", ErrBadSnapshot)
		}
		if _, exists := sessions[s.ID]; exists {
			return fmt.Errorf("%w: duplicate session", ErrBadSnapshot)
		}
		sessions[s.ID] = s.Tenant
	}

	channels := make(map[string]*channelState, len(payload.Channels))
	for _, record := range payload.Channels {
		ch := record.Channel
		if strings.TrimSpace(ch.ID) == "" {
			return fmt.Errorf("%w: invalid channel", ErrBadSnapshot)
		}
		if _, exists := channels[ch.ID]; exists {
			return fmt.Errorf("%w: duplicate channel", ErrBadSnapshot)
		}
		tenant, exists := sessions[ch.SessionID]
		if !exists {
			return fmt.Errorf("%w: channel references unknown session", ErrBadSnapshot)
		}
		if ch.Tenant == "" {
			ch.Tenant = tenant
		} else if ch.Tenant != tenant {
			return fmt.Errorf("%w: channel tenant mismatch", ErrBadSnapshot)
		}
		if !validPolicy(ch.Policy) || ch.Direction != ch.Policy.Direction {
			return fmt.Errorf("%w: invalid channel policy", ErrBadSnapshot)
		}
		if !validStats(record.Stats) || record.NextSeq < 1 {
			return fmt.Errorf("%w: invalid channel counters", ErrBadSnapshot)
		}

		items := make([]Item, len(record.Items))
		var lastSeq int64
		for i, item := range record.Items {
			if strings.TrimSpace(item.Kind) == "" || item.Seq < 1 || item.Seq <= lastSeq {
				return fmt.Errorf("%w: invalid channel item", ErrBadSnapshot)
			}
			if item.Tenant == "" {
				item.Tenant = ch.Tenant
			} else if item.Tenant != ch.Tenant {
				return fmt.Errorf("%w: item tenant mismatch", ErrBadSnapshot)
			}
			items[i] = cloneItem(item)
			lastSeq = item.Seq
		}
		if record.NextSeq <= lastSeq {
			return fmt.Errorf("%w: channel sequence would regress", ErrBadSnapshot)
		}

		c := &channelState{
			id:           ch.ID,
			sessionID:    ch.SessionID,
			tenant:       ch.Tenant,
			direction:    ch.Direction,
			policy:       clonePolicy(ch.Policy),
			items:        items,
			stats:        record.Stats,
			nextSeq:      record.NextSeq,
			closed:       record.Closed,
			generation:   record.Generation,
			clearReason:  record.ClearReason,
			deliveryDone: record.NextSeq - 1,
		}
		c.deliveryCond = sync.NewCond(&c.deliveryMu)
		channels[ch.ID] = c
	}

	quarantine := make([]quarantineRecord, 0, len(payload.Quarantine))
	quarantineIDs := make(map[string]struct{}, len(payload.Quarantine))
	for _, q := range payload.Quarantine {
		if strings.TrimSpace(q.Reason) == "" || strings.TrimSpace(q.Item.Kind) == "" {
			return fmt.Errorf("%w: invalid quarantine entry", ErrBadSnapshot)
		}
		item := cloneItem(q.Item)
		key := quarantineKey(item)
		if _, exists := quarantineIDs[key]; exists {
			return fmt.Errorf("%w: duplicate quarantine entry", ErrBadSnapshot)
		}
		quarantineIDs[key] = struct{}{}
		quarantine = append(quarantine, quarantineRecord{item: item, reason: q.Reason})
	}

	clears := append([]clearRecord(nil), payload.Clears...)
	for _, record := range clears {
		if strings.TrimSpace(record.Reason) == "" {
			return fmt.Errorf("%w: invalid clear audit entry", ErrBadSnapshot)
		}
		if _, exists := channels[record.ChannelID]; !exists {
			return fmt.Errorf("%w: clear audit references unknown channel", ErrBadSnapshot)
		}
	}

	nextChannelID := payload.NextChannelID
	if nextChannelID == 0 && len(channels) > 0 {
		return fmt.Errorf("%w: invalid channel id counter", ErrBadSnapshot)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	for _, old := range b.channels {
		old.generation++
		old.closed = true
		old.sinks = nil
	}
	b.sessions = sessions
	b.channels = channels
	b.quarantine = quarantine
	b.quarantineIDs = quarantineIDs
	b.clears = clears
	b.nextChannelID = nextChannelID
	return nil
}

func (c *channelState) deliver(b *ClipboardBroker, item Item, sinks []Sink, generation uint64) {
	c.deliveryMu.Lock()
	defer c.deliveryMu.Unlock()

	for c.deliveryDone+1 < item.Seq {
		c.deliveryCond.Wait()
	}
	if c.deliveryDone >= item.Seq {
		return
	}

	b.mu.Lock()
	live := !c.closed && c.generation == generation
	b.mu.Unlock()
	if live {
		for _, sink := range sinks {
			err := deliverToSink(sink, cloneItem(item))
			b.mu.Lock()
			if err != nil {
				c.stats.SinkErrors++
			} else {
				c.stats.Delivered++
			}
			b.mu.Unlock()
		}
	}

	c.deliveryDone = item.Seq
	c.deliveryCond.Broadcast()
}

func deliverToSink(sink Sink, item Item) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("clipboard sink panic: %v", recovered)
		}
	}()
	return sink.Deliver(item)
}

func (b *ClipboardBroker) usageLocked(tenant string) Usage {
	usage := Usage{Tenant: tenant}
	for _, c := range b.channels {
		if c.closed || c.tenant != tenant {
			continue
		}
		usage.Channels++
		usage.Items += len(c.items)
		for i := range c.items {
			usage.Bytes += int64(len(c.items[i].Data))
		}
	}
	return usage
}

func validPolicy(p Policy) bool {
	if p.Direction != DirectionIn && p.Direction != DirectionOut {
		return false
	}
	if len(p.Kinds) == 0 {
		return false
	}
	for _, kind := range p.Kinds {
		if strings.TrimSpace(kind) == "" {
			return false
		}
	}
	return p.MaxBytes > 0 &&
		p.MaxItems > 0 &&
		p.MaxTenantBytes > 0 &&
		p.MaxChannelsPerTenant > 0 &&
		p.MaxItemsPerTenant > 0
}

func validStats(stats Stats) bool {
	return stats.Published >= 0 &&
		stats.Rejected >= 0 &&
		stats.Truncated >= 0 &&
		stats.Evicted >= 0 &&
		stats.Cleared >= 0 &&
		stats.Delivered >= 0 &&
		stats.SinkErrors >= 0
}

func kindAllowed(p Policy, kind string) bool {
	for _, allowed := range p.Kinds {
		if allowed == kind {
			return true
		}
	}
	return false
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func clonePolicy(p Policy) Policy {
	p.Kinds = append([]string(nil), p.Kinds...)
	return p
}

func cloneItem(item Item) Item {
	item.Data = append([]byte(nil), item.Data...)
	return item
}

func reject(receipt *Receipt, err error) Receipt {
	receipt.Accepted = false
	receipt.Reason = err.Error()
	return *receipt
}

func quarantineKey(item Item) string {
	h := sha256.New()
	_, _ = h.Write([]byte(item.Kind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(item.Data)
	return string(h.Sum(nil))
}

func isNilSink(sink Sink) bool {
	if sink == nil {
		return true
	}
	value := reflect.ValueOf(sink)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map,
		reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
