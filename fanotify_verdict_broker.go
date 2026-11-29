package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type handlerState struct {
	spec     HandlerSpec
	prefixes []string
	queue    []string
	inFlight int
}

type eventState struct {
	id        string
	event     Event
	handlerID string
	queued    bool
	deadline  time.Time
	defers    int
	resolved  bool
	verdict   string
	seq       uint64
}

type cacheEntry struct {
	verdict   string
	expiresAt time.Time
}

// FanotifyVerdictBroker routes permission events and collects verdicts.
type FanotifyVerdictBroker struct {
	mu         sync.Mutex
	cfg        BrokerConfig
	now        time.Time
	nextSeq    uint64
	handlers   map[string]*handlerState
	handlerIDs []string
	events     map[string]*eventState
	cache      map[CacheKey]cacheEntry
	submitted  int
	resolved   int
	expired    int
}

func NewFanotifyVerdictBroker(cfg BrokerConfig) *FanotifyVerdictBroker {
	if cfg.DefaultVerdict != VerdictAllow && cfg.DefaultVerdict != VerdictDeny {
		cfg.DefaultVerdict = VerdictDeny
	}
	return &FanotifyVerdictBroker{
		cfg:      cfg,
		handlers: make(map[string]*handlerState),
		events:   make(map[string]*eventState),
		cache:    make(map[CacheKey]cacheEntry),
	}
}

func (b *FanotifyVerdictBroker) SetNow(now time.Time) {
	b.mu.Lock()
	b.now = now
	b.mu.Unlock()
}

func (b *FanotifyVerdictBroker) RegisterHandler(h HandlerSpec) error {
	if h.ID == "" || len(h.Prefixes) == 0 || h.MaxInFlight <= 0 {
		return ErrInvalidHandler
	}
	prefixes := make([]string, len(h.Prefixes))
	for i, prefix := range h.Prefixes {
		if prefix == "" {
			return ErrInvalidHandler
		}
		prefixes[i] = cleanPath(prefix)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.handlers[h.ID]; exists {
		return ErrDuplicateHandler
	}
	h.Prefixes = append([]string(nil), h.Prefixes...)
	b.handlers[h.ID] = &handlerState{spec: h, prefixes: prefixes}
	b.handlerIDs = append(b.handlerIDs, h.ID)
	return nil
}

func (b *FanotifyVerdictBroker) UnregisterHandler(handlerID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	h, ok := b.handlers[handlerID]
	if !ok {
		return 0
	}
	count := 0
	for _, ev := range b.events {
		if !ev.resolved && ev.handlerID == handlerID {
			b.resolveLocked(ev, b.cfg.DefaultVerdict, false)
			count++
		}
	}
	h.inFlight = 0
	h.queue = nil
	delete(b.handlers, handlerID)
	b.removeHandlerIDLocked(handlerID)
	return count
}

func (b *FanotifyVerdictBroker) RestartHandler(handlerID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	h, ok := b.handlers[handlerID]
	if !ok {
		return 0
	}
	pending := make([]*eventState, 0)
	for _, ev := range b.events {
		if !ev.resolved && ev.handlerID == handlerID {
			pending = append(pending, ev)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].seq < pending[j].seq })

	now := b.nowLocked()
	h.inFlight = 0
	h.queue = nil
	affected := len(pending)
	ready := make([]*eventState, 0, len(pending))
	for _, ev := range pending {
		if !ev.deadline.After(now) {
			ev.queued = false
			b.resolveLocked(ev, b.cfg.DefaultVerdict, true)
			continue
		}
		ev.queued = false
		ready = append(ready, ev)
	}
	for _, ev := range ready {
		if h.inFlight < h.spec.MaxInFlight {
			h.inFlight++
			ev.queued = false
			continue
		}
		ev.queued = true
		h.queue = append(h.queue, ev.id)
	}
	return affected
}

func (b *FanotifyVerdictBroker) Submit(ev Event) (SubmitResult, error) {
	if !validEvent(ev) {
		return SubmitResult{}, ErrInvalidEvent
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.nowLocked()
	h := b.matchHandlerLocked(ev.Path)
	if h == nil {
		id := b.newEventIDLocked()
		deadline := now.Add(b.cfg.ResponseWindow)
		b.events[id] = &eventState{
			id:       id,
			event:    ev,
			deadline: deadline,
			resolved: true,
			verdict:  b.cfg.DefaultVerdict,
			seq:      b.nextSeq,
		}
		b.submitted++
		b.resolved++
		return SubmitResult{
			EventID:  id,
			Resolved: true,
			Verdict:  b.cfg.DefaultVerdict,
		}, nil
	}

	queued := h.inFlight >= h.spec.MaxInFlight
	if queued && len(h.queue) >= b.cfg.MaxQueuePerHandler {
		return SubmitResult{}, ErrQueueFull
	}

	id := b.newEventIDLocked()
	deadline := now.Add(b.cfg.ResponseWindow)
	event := &eventState{
		id:        id,
		event:     ev,
		handlerID: h.spec.ID,
		queued:    queued,
		deadline:  deadline,
		seq:       b.nextSeq,
	}
	b.events[id] = event
	b.submitted++
	if queued {
		h.queue = append(h.queue, id)
	} else {
		h.inFlight++
	}

	if ev.Op == OpOpenWrite || ev.Op == OpRename || ev.Op == OpDelete {
		b.invalidateInodeLocked(ev.Mount, ev.Inode)
	}

	return SubmitResult{
		EventID:   id,
		HandlerID: h.spec.ID,
		Remaining: deadline.Sub(now),
		Queued:    queued,
	}, nil
}

func (b *FanotifyVerdictBroker) Pending(eventID string) (PendingEvent, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ev, ok := b.events[eventID]
	if !ok || ev.resolved {
		return PendingEvent{}, false
	}
	return PendingEvent{
		ID:        ev.id,
		HandlerID: ev.handlerID,
		Event:     ev.event,
		Queued:    ev.queued,
		Deadline:  ev.deadline,
		Defers:    ev.defers,
	}, true
}

func (b *FanotifyVerdictBroker) Verdict(eventID, handlerID, verdict string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	ev, ok := b.events[eventID]
	if !ok {
		return ErrEventNotFound
	}
	if ev.resolved {
		return ErrAlreadyResolved
	}
	if ev.handlerID != handlerID {
		return ErrHandlerMismatch
	}
	if !b.nowLocked().Before(ev.deadline) {
		b.resolveLocked(ev, b.cfg.DefaultVerdict, true)
		return ErrAlreadyResolved
	}
	switch verdict {
	case VerdictAllow, VerdictDeny:
		b.resolveLocked(ev, verdict, false)
		return nil
	case VerdictDefer:
		if ev.defers >= 1 {
			return ErrDeferExhausted
		}
		ev.defers++
		ev.deadline = ev.deadline.Add(b.cfg.DeferExtension)
		return nil
	default:
		return ErrInvalidVerdict
	}
}

func (b *FanotifyVerdictBroker) Expire() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.nowLocked()
	count := 0
	for _, ev := range b.events {
		if ev.resolved || ev.deadline.After(now) {
			continue
		}
		b.resolveLocked(ev, b.cfg.DefaultVerdict, true)
		count++
	}
	return count
}

func (b *FanotifyVerdictBroker) Result(eventID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ev, ok := b.events[eventID]
	if !ok || !ev.resolved {
		return "", false
	}
	return ev.verdict, true
}

func (b *FanotifyVerdictBroker) Cache(key CacheKey, verdict string, ttl time.Duration) error {
	if !validCacheKey(key) {
		return ErrInvalidCacheKey
	}
	if verdict != VerdictAllow && verdict != VerdictDeny {
		return ErrInvalidVerdict
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if ttl <= 0 || ttl > b.cfg.MaxCacheTTL {
		return ErrInvalidTTL
	}
	b.cache[key] = cacheEntry{verdict: verdict, expiresAt: b.nowLocked().Add(ttl)}
	return nil
}

func (b *FanotifyVerdictBroker) Lookup(key CacheKey) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.cache[key]
	if !ok {
		return "", false
	}
	if !b.nowLocked().Before(entry.expiresAt) {
		delete(b.cache, key)
		return "", false
	}
	return entry.verdict, true
}

func (b *FanotifyVerdictBroker) InvalidateInode(mount string, inode uint64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.invalidateInodeLocked(mount, inode)
}

func (b *FanotifyVerdictBroker) InFlight(handlerID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	h, ok := b.handlers[handlerID]
	if !ok {
		return 0
	}
	return h.inFlight
}

func (b *FanotifyVerdictBroker) Stats() BrokerStats {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.purgeExpiredCacheLocked(b.nowLocked())
	queued := 0
	for _, ev := range b.events {
		if !ev.resolved && ev.queued {
			queued++
		}
	}
	return BrokerStats{
		Submitted:    b.submitted,
		Resolved:     b.resolved,
		Expired:      b.expired,
		Queued:       queued,
		CacheEntries: len(b.cache),
	}
}

const snapshotVersion = 1

type handlerSnapshot struct {
	ID          string   `json:"id"`
	Prefixes    []string `json:"prefixes"`
	MaxInFlight int      `json:"max_in_flight"`
	Queue       []string `json:"queue"`
}

type eventSnapshot struct {
	ID        string    `json:"id"`
	Mount     string    `json:"mount"`
	Path      string    `json:"path"`
	Inode     uint64    `json:"inode"`
	Op        string    `json:"op"`
	HandlerID string    `json:"handler_id"`
	Queued    bool      `json:"queued"`
	Deadline  time.Time `json:"deadline"`
	Defers    int       `json:"defers"`
	Resolved  bool      `json:"resolved"`
	Verdict   string    `json:"verdict"`
	Seq       uint64    `json:"seq"`
}

type cacheSnapshot struct {
	Key       CacheKey  `json:"key"`
	Verdict   string    `json:"verdict"`
	ExpiresAt time.Time `json:"expires_at"`
}

type counterSnapshot struct {
	Submitted int `json:"submitted"`
	Resolved  int `json:"resolved"`
	Expired   int `json:"expired"`
}

type brokerSnapshot struct {
	Version  int               `json:"version"`
	Config   BrokerConfig      `json:"config"`
	Now      time.Time         `json:"now"`
	NextSeq  uint64            `json:"next_seq"`
	Handlers []handlerSnapshot `json:"handlers"`
	Events   []eventSnapshot   `json:"events"`
	Cache    []cacheSnapshot   `json:"cache"`
	Counters counterSnapshot   `json:"counters"`
}

type snapshotEnvelope struct {
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

func (b *FanotifyVerdictBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s := brokerSnapshot{
		Version: snapshotVersion,
		Config:  b.cfg,
		Now:     b.now,
		NextSeq: b.nextSeq,
		Counters: counterSnapshot{
			Submitted: b.submitted,
			Resolved:  b.resolved,
			Expired:   b.expired,
		},
	}
	for _, id := range b.handlerIDs {
		h := b.handlers[id]
		if h == nil {
			continue
		}
		s.Handlers = append(s.Handlers, handlerSnapshot{
			ID:          h.spec.ID,
			Prefixes:    append([]string(nil), h.spec.Prefixes...),
			MaxInFlight: h.spec.MaxInFlight,
			Queue:       append([]string(nil), h.queue...),
		})
	}

	events := make([]*eventState, 0, len(b.events))
	for _, ev := range b.events {
		events = append(events, ev)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].seq < events[j].seq })
	for _, ev := range events {
		s.Events = append(s.Events, eventSnapshot{
			ID:        ev.id,
			Mount:     ev.event.Mount,
			Path:      ev.event.Path,
			Inode:     ev.event.Inode,
			Op:        ev.event.Op,
			HandlerID: ev.handlerID,
			Queued:    ev.queued,
			Deadline:  ev.deadline,
			Defers:    ev.defers,
			Resolved:  ev.resolved,
			Verdict:   ev.verdict,
			Seq:       ev.seq,
		})
	}

	keys := make([]CacheKey, 0, len(b.cache))
	for key := range b.cache {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return lessCacheKey(keys[i], keys[j]) })
	for _, key := range keys {
		entry := b.cache[key]
		s.Cache = append(s.Cache, cacheSnapshot{
			Key:       key,
			Verdict:   entry.verdict,
			ExpiresAt: entry.expiresAt,
		})
	}

	payload, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return json.Marshal(snapshotEnvelope{Payload: payload, Checksum: fmt.Sprintf("%x", sum)})
}

func (b *FanotifyVerdictBroker) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != fmt.Sprintf("%x", sum) {
		return ErrBadSnapshot
	}

	var s brokerSnapshot
	if err := json.Unmarshal(envelope.Payload, &s); err != nil || s.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if s.Config.DefaultVerdict != VerdictAllow && s.Config.DefaultVerdict != VerdictDeny {
		return ErrBadSnapshot
	}
	if s.Counters.Submitted < 0 || s.Counters.Resolved < 0 || s.Counters.Expired < 0 ||
		s.Counters.Resolved > s.Counters.Submitted || s.Counters.Expired > s.Counters.Resolved {
		return ErrBadSnapshot
	}

	handlers := make(map[string]*handlerState, len(s.Handlers))
	handlerIDs := make([]string, 0, len(s.Handlers))
	queuedInHandler := make(map[string]bool)
	for _, hs := range s.Handlers {
		if hs.ID == "" || hs.MaxInFlight <= 0 || len(hs.Prefixes) == 0 {
			return ErrBadSnapshot
		}
		if _, exists := handlers[hs.ID]; exists {
			return ErrBadSnapshot
		}
		prefixes := make([]string, len(hs.Prefixes))
		for i, prefix := range hs.Prefixes {
			if prefix == "" {
				return ErrBadSnapshot
			}
			prefixes[i] = cleanPath(prefix)
		}
		queue := append([]string(nil), hs.Queue...)
		for _, id := range queue {
			if id == "" || queuedInHandler[id] {
				return ErrBadSnapshot
			}
			queuedInHandler[id] = true
		}
		if s.Config.MaxQueuePerHandler >= 0 && len(queue) > s.Config.MaxQueuePerHandler {
			return ErrBadSnapshot
		}
		spec := HandlerSpec{
			ID:          hs.ID,
			Prefixes:    append([]string(nil), hs.Prefixes...),
			MaxInFlight: hs.MaxInFlight,
		}
		handlers[hs.ID] = &handlerState{spec: spec, prefixes: prefixes, queue: queue}
		handlerIDs = append(handlerIDs, hs.ID)
	}

	events := make(map[string]*eventState, len(s.Events))
	inFlightByHandler := make(map[string]int)
	seqSeen := make(map[uint64]bool)
	var maxSeq uint64
	resolvedCount := 0
	for _, es := range s.Events {
		ev := Event{Mount: es.Mount, Path: es.Path, Inode: es.Inode, Op: es.Op}
		if es.ID == "" || !validEvent(ev) || es.Seq == 0 || seqSeen[es.Seq] {
			return ErrBadSnapshot
		}
		if _, exists := events[es.ID]; exists {
			return ErrBadSnapshot
		}
		seqSeen[es.Seq] = true
		if es.Seq > maxSeq {
			maxSeq = es.Seq
		}
		if es.Defers < 0 || es.Defers > 1 {
			return ErrBadSnapshot
		}
		if es.Resolved {
			if es.Queued || (es.Verdict != VerdictAllow && es.Verdict != VerdictDeny) {
				return ErrBadSnapshot
			}
			resolvedCount++
		} else {
			h, exists := handlers[es.HandlerID]
			if !exists {
				return ErrBadSnapshot
			}
			if es.Queued {
				if !queuedInHandler[es.ID] {
					return ErrBadSnapshot
				}
			} else {
				if queuedInHandler[es.ID] {
					return ErrBadSnapshot
				}
				inFlightByHandler[h.spec.ID]++
			}
		}
		events[es.ID] = &eventState{
			id:        es.ID,
			event:     ev,
			handlerID: es.HandlerID,
			queued:    es.Queued,
			deadline:  es.Deadline,
			defers:    es.Defers,
			resolved:  es.Resolved,
			verdict:   es.Verdict,
			seq:       es.Seq,
		}
	}

	if s.Counters.Submitted != len(events) || s.Counters.Resolved != resolvedCount {
		return ErrBadSnapshot
	}
	for id, h := range handlers {
		if inFlightByHandler[id] > h.spec.MaxInFlight {
			return ErrBadSnapshot
		}
		h.inFlight = inFlightByHandler[id]
		for _, eventID := range h.queue {
			ev, ok := events[eventID]
			if !ok || ev.resolved || !ev.queued || ev.handlerID != id {
				return ErrBadSnapshot
			}
		}
	}

	cache := make(map[CacheKey]cacheEntry, len(s.Cache))
	for _, cs := range s.Cache {
		if !validCacheKey(cs.Key) || (cs.Verdict != VerdictAllow && cs.Verdict != VerdictDeny) {
			return ErrBadSnapshot
		}
		if _, exists := cache[cs.Key]; exists {
			return ErrBadSnapshot
		}
		cache[cs.Key] = cacheEntry{verdict: cs.Verdict, expiresAt: cs.ExpiresAt}
	}

	nextSeq := s.NextSeq
	if nextSeq < maxSeq {
		nextSeq = maxSeq
	}

	b.mu.Lock()
	b.cfg = s.Config
	b.now = s.Now
	b.nextSeq = nextSeq
	b.handlers = handlers
	b.handlerIDs = handlerIDs
	b.events = events
	b.cache = cache
	b.submitted = s.Counters.Submitted
	b.resolved = s.Counters.Resolved
	b.expired = s.Counters.Expired
	b.mu.Unlock()
	return nil
}

func (b *FanotifyVerdictBroker) resolveLocked(ev *eventState, verdict string, expired bool) {
	if ev.resolved {
		return
	}
	h := b.handlers[ev.handlerID]
	if ev.queued {
		if h != nil {
			h.queue = removeEventID(h.queue, ev.id)
		}
		ev.queued = false
	} else if h != nil && ev.handlerID != "" {
		if h.inFlight > 0 {
			h.inFlight--
		}
		b.promoteLocked(h)
	}
	ev.resolved = true
	ev.verdict = verdict
	b.resolved++
	if expired {
		b.expired++
	}
}

func (b *FanotifyVerdictBroker) promoteLocked(h *handlerState) {
	for len(h.queue) > 0 && h.inFlight < h.spec.MaxInFlight {
		id := h.queue[0]
		h.queue = h.queue[1:]
		ev, ok := b.events[id]
		if !ok || ev.resolved || !ev.queued {
			continue
		}
		ev.queued = false
		h.inFlight++
	}
}

func (b *FanotifyVerdictBroker) matchHandlerLocked(eventPath string) *handlerState {
	eventPath = cleanPath(eventPath)
	var best *handlerState
	bestLen := -1
	for _, id := range b.handlerIDs {
		h := b.handlers[id]
		if h == nil {
			continue
		}
		for _, prefix := range h.prefixes {
			if pathMatches(eventPath, prefix) && len(prefix) > bestLen {
				best = h
				bestLen = len(prefix)
			}
		}
	}
	return best
}

func (b *FanotifyVerdictBroker) newEventIDLocked() string {
	for {
		b.nextSeq++
		if b.nextSeq == 0 {
			b.nextSeq = 1
		}
		id := fmt.Sprintf("evt-%d", b.nextSeq)
		if _, exists := b.events[id]; !exists {
			return id
		}
	}
}

func (b *FanotifyVerdictBroker) nowLocked() time.Time {
	if b.now.IsZero() {
		return time.Now()
	}
	return b.now
}

func (b *FanotifyVerdictBroker) invalidateInodeLocked(mount string, inode uint64) int {
	count := 0
	for key := range b.cache {
		if key.Mount == mount && key.Inode == inode {
			delete(b.cache, key)
			count++
		}
	}
	return count
}

func (b *FanotifyVerdictBroker) purgeExpiredCacheLocked(now time.Time) {
	for key, entry := range b.cache {
		if !now.Before(entry.expiresAt) {
			delete(b.cache, key)
		}
	}
}

func (b *FanotifyVerdictBroker) removeHandlerIDLocked(handlerID string) {
	for i, id := range b.handlerIDs {
		if id == handlerID {
			b.handlerIDs = append(b.handlerIDs[:i], b.handlerIDs[i+1:]...)
			return
		}
	}
}

func validEvent(ev Event) bool {
	return ev.Mount != "" && ev.Path != "" && ev.Inode != 0 && validOp(ev.Op)
}

func validOp(op string) bool {
	switch op {
	case OpOpenRead, OpOpenWrite, OpRename, OpDelete:
		return true
	default:
		return false
	}
}

func validCacheKey(key CacheKey) bool {
	return key.HandlerID != "" && key.Mount != "" && key.Inode != 0 && validOp(key.Op)
}

func cleanPath(p string) string {
	return path.Clean(p)
}

func pathMatches(p, prefix string) bool {
	if prefix == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

func removeEventID(ids []string, target string) []string {
	for i, id := range ids {
		if id == target {
			return append(ids[:i], ids[i+1:]...)
		}
	}
	return ids
}

func lessCacheKey(a, b CacheKey) bool {
	if a.HandlerID != b.HandlerID {
		return a.HandlerID < b.HandlerID
	}
	if a.Mount != b.Mount {
		return a.Mount < b.Mount
	}
	if a.Inode != b.Inode {
		return a.Inode < b.Inode
	}
	return a.Op < b.Op
}
