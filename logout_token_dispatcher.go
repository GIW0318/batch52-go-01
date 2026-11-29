package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type clientRecord struct {
	ID                  string
	Endpoint            string
	KeyGeneration       string
	RequireSessionIndex bool
}

type eventRecord struct {
	Delivery
	Seq int64
}

type sessionRecord struct {
	Index      SessionIndex
	Terminated bool
	Reason     string
	Generation []string
}

type clientStats struct {
	Acknowledged int
	Compensated  int
	Backpressure int
}

// LogoutTokenDispatcher fans a session termination out to every dependent client.
type LogoutTokenDispatcher struct {
	mu           sync.Mutex
	cfg          DispatcherConfig
	now          time.Time
	clients      map[string]*clientRecord
	clientOrder  []string
	sessions     map[string]*sessionRecord
	sessionOrder []string
	events       map[string]*eventRecord
	eventSeq     int64
	indexSeq     int64
	stats        map[string]*clientStats
}

func normalizeConfig(cfg DispatcherConfig) DispatcherConfig {
	if cfg.MaxPendingPerClient <= 0 {
		cfg.MaxPendingPerClient = 1
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 1
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = time.Second
	}
	if cfg.BackoffMax < cfg.BackoffBase {
		cfg.BackoffMax = cfg.BackoffBase
	}
	return cfg
}

func NewLogoutTokenDispatcher(cfg DispatcherConfig) *LogoutTokenDispatcher {
	return &LogoutTokenDispatcher{
		cfg:      normalizeConfig(cfg),
		now:      time.Now(),
		clients:  map[string]*clientRecord{},
		sessions: map[string]*sessionRecord{},
		events:   map[string]*eventRecord{},
		stats:    map[string]*clientStats{},
	}
}

func (d *LogoutTokenDispatcher) SetNow(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = now
}

func (d *LogoutTokenDispatcher) RegisterClient(clientID, endpoint, keyGeneration string, requireSessionIndex bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := strings.TrimSpace(clientID)
	if id == "" {
		return ErrInvalidClient
	}
	if strings.TrimSpace(endpoint) == "" {
		return ErrInvalidEndpoint
	}
	if strings.TrimSpace(keyGeneration) == "" {
		return ErrInvalidKeyGeneration
	}
	if _, exists := d.clients[id]; exists {
		return ErrClientExists
	}
	d.clients[id] = &clientRecord{
		ID:                  id,
		Endpoint:            endpoint,
		KeyGeneration:       keyGeneration,
		RequireSessionIndex: requireSessionIndex,
	}
	d.clientOrder = append(d.clientOrder, id)
	d.stats[id] = &clientStats{}
	return nil
}

func (d *LogoutTokenDispatcher) BeginSession(sessionID, subject string, clients []string) (SessionIndex, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionIndex{}, ErrInvalidSession
	}
	if existing, ok := d.sessions[sid]; ok {
		return cloneSessionIndex(existing.Index), nil
	}
	if strings.TrimSpace(subject) == "" {
		return SessionIndex{}, ErrInvalidSubject
	}
	if len(clients) == 0 {
		return SessionIndex{}, ErrNoClients
	}
	seen := map[string]bool{}
	deduped := make([]string, 0, len(clients))
	for _, c := range clients {
		id := strings.TrimSpace(c)
		if seen[id] {
			continue
		}
		if _, ok := d.clients[id]; !ok {
			return SessionIndex{}, ErrUnknownClient
		}
		seen[id] = true
		deduped = append(deduped, id)
	}
	if len(deduped) == 0 {
		return SessionIndex{}, ErrNoClients
	}
	d.indexSeq++
	idx := SessionIndex{
		Index:     fmt.Sprintf("idx-%012d", d.indexSeq),
		SessionID: sid,
		Subject:   subject,
		Clients:   deduped,
		CreatedAt: d.now,
		ExpiresAt: d.now.Add(d.cfg.SessionIndexTTL),
	}
	d.sessions[sid] = &sessionRecord{Index: idx}
	d.sessionOrder = append(d.sessionOrder, sid)
	return cloneSessionIndex(idx), nil
}

func cloneSessionIndex(idx SessionIndex) SessionIndex {
	out := idx
	out.Clients = append([]string(nil), idx.Clients...)
	return out
}

func (d *LogoutTokenDispatcher) SessionIndexFor(sessionID string) (SessionIndex, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.sessions[sessionID]
	if !ok {
		return SessionIndex{}, false
	}
	if !rec.Index.ExpiresAt.IsZero() && d.now.After(rec.Index.ExpiresAt) {
		return SessionIndex{}, false
	}
	return cloneSessionIndex(rec.Index), true
}

func (d *LogoutTokenDispatcher) Terminate(sessionID, reason string) ([]Delivery, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(reason) == "" {
		return nil, ErrReasonRequired
	}
	rec, ok := d.sessions[sessionID]
	if !ok {
		return nil, ErrSessionUnknown
	}
	if rec.Terminated {
		out := make([]Delivery, 0, len(rec.Generation))
		for _, id := range rec.Generation {
			if ev, ok := d.events[id]; ok {
				out = append(out, ev.Delivery)
			}
		}
		return out, nil
	}
	indexValue := rec.Index.Index
	if !rec.Index.ExpiresAt.IsZero() && d.now.After(rec.Index.ExpiresAt) {
		indexValue = ""
	}
	generation := make([]string, 0, len(rec.Index.Clients))
	out := make([]Delivery, 0, len(rec.Index.Clients))
	for _, clientID := range rec.Index.Clients {
		client := d.clients[clientID]
		if client == nil {
			continue
		}
		d.eventSeq++
		ev := &eventRecord{
			Delivery: Delivery{
				EventID:       fmt.Sprintf("evt-%012d", d.eventSeq),
				ClientID:      clientID,
				SessionID:     sessionID,
				SessionIndex:  indexValue,
				KeyGeneration: client.KeyGeneration,
				Reason:        reason,
				NextRetry:     d.now,
			},
			Seq: d.eventSeq,
		}
		d.enqueue(clientID, ev)
		d.events[ev.EventID] = ev
		generation = append(generation, ev.EventID)
		out = append(out, ev.Delivery)
	}
	rec.Terminated = true
	rec.Reason = reason
	rec.Generation = generation
	rec.Index.Terminated = true
	return out, nil
}

// enqueue appends ev to the client queue, compensating the oldest live event
// when the per-client pending budget is already exhausted.
func (d *LogoutTokenDispatcher) enqueue(clientID string, ev *eventRecord) {
	live := d.liveEvents(clientID)
	if len(live) >= d.cfg.MaxPendingPerClient {
		oldest := live[0]
		oldest.Compensated = true
		st := d.stats[clientID]
		st.Compensated++
		st.Backpressure++
	}
}

func (d *LogoutTokenDispatcher) liveEvents(clientID string) []*eventRecord {
	var live []*eventRecord
	for _, ev := range d.events {
		if ev.ClientID == clientID && !ev.Acknowledged && !ev.Compensated {
			live = append(live, ev)
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].Seq < live[j].Seq })
	return live
}

func (d *LogoutTokenDispatcher) Ack(clientID, eventID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ev, ok := d.events[eventID]
	if !ok {
		return ErrEventNotFound
	}
	if ev.ClientID != clientID {
		return ErrClientMismatch
	}
	if ev.Acknowledged {
		return ErrAlreadyAcknowledged
	}
	ev.Acknowledged = true
	d.stats[clientID].Acknowledged++
	return nil
}

func (d *LogoutTokenDispatcher) Retry(clientID, eventID string) (Delivery, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ev, ok := d.events[eventID]
	if !ok {
		return Delivery{}, ErrEventNotFound
	}
	if ev.ClientID != clientID {
		return Delivery{}, ErrClientMismatch
	}
	if ev.Acknowledged || ev.Compensated {
		return Delivery{}, ErrEventSettled
	}
	ev.Attempts++
	if ev.Tier < d.cfg.MaxRetries {
		ev.Tier++
	}
	delay := d.cfg.BackoffBase
	for i := 1; i < ev.Tier; i++ {
		delay *= 2
		if delay >= d.cfg.BackoffMax {
			delay = d.cfg.BackoffMax
			break
		}
	}
	if delay > d.cfg.BackoffMax {
		delay = d.cfg.BackoffMax
	}
	ev.NextRetry = d.now.Add(delay)
	return ev.Delivery, nil
}

func (d *LogoutTokenDispatcher) Reject(clientID, eventID, code string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ev, ok := d.events[eventID]
	if !ok {
		return ErrEventNotFound
	}
	if ev.ClientID != clientID {
		return ErrClientMismatch
	}
	st := d.stats[clientID]
	for _, other := range d.events {
		if other.ClientID == clientID && !other.Acknowledged && !other.Compensated {
			other.Compensated = true
			st.Compensated++
		}
	}
	return nil
}

func (d *LogoutTokenDispatcher) Pending(clientID string) ([]Delivery, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.clients[clientID]; !ok {
		return nil, ErrUnknownClient
	}
	live := d.liveEvents(clientID)
	sort.Slice(live, func(i, j int) bool {
		if !live[i].NextRetry.Equal(live[j].NextRetry) {
			return live[i].NextRetry.Before(live[j].NextRetry)
		}
		return live[i].EventID < live[j].EventID
	})
	out := make([]Delivery, 0, len(live))
	for _, ev := range live {
		out = append(out, ev.Delivery)
	}
	return out, nil
}

func (d *LogoutTokenDispatcher) ClientStat(clientID string) (ClientStat, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.clients[clientID]; !ok {
		return ClientStat{}, ErrUnknownClient
	}
	st := d.stats[clientID]
	return ClientStat{
		ClientID:     clientID,
		Pending:      len(d.liveEvents(clientID)),
		Acknowledged: st.Acknowledged,
		Compensated:  st.Compensated,
		Backpressure: st.Backpressure,
	}, nil
}

type snapshot struct {
	Version      int
	Now          time.Time
	Clients      []*clientRecord
	Sessions     []*sessionRecord
	SessionOrder []string
	Events       []*eventRecord
	Stats        map[string]*clientStats
	EventSeq     int64
	IndexSeq     int64
}

const snapshotVersion = 1

func (d *LogoutTokenDispatcher) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := snapshot{
		Version:      snapshotVersion,
		Now:          d.now,
		SessionOrder: append([]string(nil), d.sessionOrder...),
		Stats:        map[string]*clientStats{},
		EventSeq:     d.eventSeq,
		IndexSeq:     d.indexSeq,
	}
	for _, id := range d.clientOrder {
		snap.Clients = append(snap.Clients, d.clients[id])
	}
	for _, sid := range d.sessionOrder {
		snap.Sessions = append(snap.Sessions, d.sessions[sid])
	}
	for _, ev := range d.events {
		snap.Events = append(snap.Events, ev)
	}
	sort.Slice(snap.Events, func(i, j int) bool { return snap.Events[i].Seq < snap.Events[j].Seq })
	for id, st := range d.stats {
		cp := *st
		snap.Stats[id] = &cp
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (d *LogoutTokenDispatcher) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	clients := map[string]*clientRecord{}
	clientOrder := make([]string, 0, len(snap.Clients))
	stats := map[string]*clientStats{}
	for _, c := range snap.Clients {
		if c == nil || c.ID == "" {
			return ErrBadSnapshot
		}
		if _, dup := clients[c.ID]; dup {
			return ErrBadSnapshot
		}
		cp := *c
		clients[c.ID] = &cp
		clientOrder = append(clientOrder, c.ID)
	}
	for id, st := range snap.Stats {
		if _, ok := clients[id]; !ok {
			return ErrBadSnapshot
		}
		cp := *st
		stats[id] = &cp
	}
	for id := range clients {
		if _, ok := stats[id]; !ok {
			stats[id] = &clientStats{}
		}
	}
	sessions := map[string]*sessionRecord{}
	sessionOrder := make([]string, 0, len(snap.Sessions))
	for _, s := range snap.Sessions {
		if s == nil || s.Index.SessionID == "" {
			return ErrBadSnapshot
		}
		if _, dup := sessions[s.Index.SessionID]; dup {
			return ErrBadSnapshot
		}
		cp := *s
		cp.Index.Clients = append([]string(nil), s.Index.Clients...)
		cp.Generation = append([]string(nil), s.Generation...)
		sessions[s.Index.SessionID] = &cp
		sessionOrder = append(sessionOrder, s.Index.SessionID)
	}
	events := map[string]*eventRecord{}
	for _, ev := range snap.Events {
		if ev == nil || ev.EventID == "" {
			return ErrBadSnapshot
		}
		if _, ok := clients[ev.ClientID]; !ok {
			return ErrBadSnapshot
		}
		if _, dup := events[ev.EventID]; dup {
			return ErrBadSnapshot
		}
		cp := *ev
		events[ev.EventID] = &cp
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = snap.Now
	d.clients = clients
	d.clientOrder = clientOrder
	d.sessions = sessions
	d.sessionOrder = sessionOrder
	d.events = events
	d.stats = stats
	d.eventSeq = snap.EventSeq
	d.indexSeq = snap.IndexSeq
	return nil
}
