package task

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidCategory = errors.New("invalid event category")
	ErrInvalidRate     = errors.New("invalid sampling rate")
	ErrUnknownCategory = errors.New("unregistered event category")
	ErrSessionNotFound = errors.New("session not opened")
	ErrDeviceNotFound  = errors.New("device not opened")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// SamplerConfig bounds one sampler instance.
type SamplerConfig struct {
	MaxBufferPerSession int
	DedupWindow         time.Duration
	DeviceWindow        time.Duration
}

// Event is one telemetry event offered for a decision.
type Event struct {
	Key       string
	Category  string
	SessionID string
	DeviceID  string
	Critical  bool
	At        time.Time
}

// Decision is the outcome of one offer.
type Decision struct {
	Admitted     bool
	Deduped      bool
	QuotaBlocked bool
	OverQuota    bool
	Reason       string
}

// Stats aggregates sampler counters.
type Stats struct {
	Offered      int
	Admitted     int
	Deduped      int
	QuotaBlocked int
	Dropped      int
	OverQuota    int
}

type categoryState struct {
	rate        float64
	override    float64
	hasOverride bool
}

func (c *categoryState) effectiveRate() float64 {
	if c.hasOverride {
		return c.override
	}
	return c.rate
}

type sessionState struct {
	mu           sync.Mutex
	seed         uint64
	quota        int
	initialQuota int
	dedup        map[string]time.Time
	buffer       []Event
}

type deviceState struct {
	mu          sync.Mutex
	quota       int
	windowStart time.Time
	used        int
	started     bool
}

// TelemetrySampler decides which events leave the client.
type TelemetrySampler struct {
	cfg SamplerConfig

	mu         sync.RWMutex
	categories map[string]*categoryState
	sessions   map[string]*sessionState
	devices    map[string]*deviceState

	offered      atomic.Int64
	admitted     atomic.Int64
	deduped      atomic.Int64
	quotaBlocked atomic.Int64
	dropped      atomic.Int64
	overQuota    atomic.Int64
}

func NewTelemetrySampler(cfg SamplerConfig) *TelemetrySampler {
	return &TelemetrySampler{
		cfg:        cfg,
		categories: make(map[string]*categoryState),
		sessions:   make(map[string]*sessionState),
		devices:    make(map[string]*deviceState),
	}
}

func validRate(rate float64) bool {
	return rate >= 0 && rate <= 1
}

func (s *TelemetrySampler) Register(category string, rate float64) error {
	if category == "" {
		return ErrInvalidCategory
	}
	if !validRate(rate) {
		return ErrInvalidRate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.categories[category] = &categoryState{rate: rate}
	return nil
}

func (s *TelemetrySampler) OpenSession(sessionID string, seed uint64, quota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sessionID] = &sessionState{
		seed:         seed,
		quota:        quota,
		initialQuota: quota,
		dedup:        make(map[string]time.Time),
	}
	return nil
}

func (s *TelemetrySampler) OpenDevice(deviceID string, quota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[deviceID] = &deviceState{quota: quota}
	return nil
}

// sampleAdmit deterministically decides admission from the session seed and
// the event key, so the same input reproduces on any machine.
func sampleAdmit(seed uint64, key string, rate float64) bool {
	if rate >= 1 {
		return true
	}
	if rate <= 0 {
		return false
	}
	h := fnv.New64a()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], seed)
	h.Write(buf[:])
	h.Write([]byte(key))
	const full = float64(^uint64(0)) + 1
	return float64(h.Sum64())/full < rate
}

func (s *TelemetrySampler) lookupCategory(name string) *categoryState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.categories[name]
}

func (s *TelemetrySampler) lookupSession(id string) *sessionState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessions[id]
}

func (s *TelemetrySampler) lookupDevice(id string) *deviceState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.devices[id]
}

// consumeDeviceQuota reports whether a normal event may spend one unit of the
// device window quota, spending it if so. Unregistered devices never block.
func (s *TelemetrySampler) consumeDeviceQuota(deviceID string, at time.Time) bool {
	if deviceID == "" {
		return true
	}
	dev := s.lookupDevice(deviceID)
	if dev == nil {
		return true
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if s.cfg.DeviceWindow > 0 && (!dev.started || at.Sub(dev.windowStart) >= s.cfg.DeviceWindow) {
		dev.started = true
		dev.windowStart = at
		dev.used = 0
	}
	if dev.used >= dev.quota {
		return false
	}
	dev.used++
	return true
}

func (s *TelemetrySampler) Offer(ev Event) (Decision, error) {
	cat := s.lookupCategory(ev.Category)
	if cat == nil {
		return Decision{}, ErrUnknownCategory
	}
	sess := s.lookupSession(ev.SessionID)
	if sess == nil {
		return Decision{}, ErrSessionNotFound
	}
	s.offered.Add(1)

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if seen, ok := sess.dedup[ev.Key]; ok && ev.At.Sub(seen) < s.cfg.DedupWindow {
		s.deduped.Add(1)
		return Decision{Deduped: true, Reason: "duplicate within dedup window"}, nil
	}

	rate := cat.effectiveRate()
	if !ev.Critical && !sampleAdmit(sess.seed, ev.Key, rate) {
		s.dropped.Add(1)
		return Decision{Reason: "rejected by sampling rate"}, nil
	}

	overQuota := false
	if sess.quota > 0 {
		sess.quota--
	} else if ev.Critical {
		overQuota = true
	} else {
		s.quotaBlocked.Add(1)
		return Decision{QuotaBlocked: true, Reason: "session quota exhausted"}, nil
	}

	if !ev.Critical && !s.consumeDeviceQuota(ev.DeviceID, ev.At) {
		sess.quota++
		s.quotaBlocked.Add(1)
		return Decision{QuotaBlocked: true, Reason: "device window quota exhausted"}, nil
	}

	if !s.enqueue(sess, ev) {
		sess.quota++
		s.dropped.Add(1)
		return Decision{Reason: "session buffer full"}, nil
	}
	sess.dedup[ev.Key] = ev.At

	s.admitted.Add(1)
	if overQuota {
		s.overQuota.Add(1)
	}
	return Decision{Admitted: true, OverQuota: overQuota, Reason: "admitted"}, nil
}

// enqueue appends ev to the session buffer, evicting a buffered normal event
// when the buffer is full so critical events are kept. It reports whether ev
// was buffered. The caller must hold sess.mu.
func (s *TelemetrySampler) enqueue(sess *sessionState, ev Event) bool {
	limit := s.cfg.MaxBufferPerSession
	if limit <= 0 || len(sess.buffer) < limit {
		sess.buffer = append(sess.buffer, ev)
		return true
	}
	evict := -1
	for i, buffered := range sess.buffer {
		if !buffered.Critical {
			evict = i
			break
		}
	}
	if evict < 0 {
		if !ev.Critical {
			return false
		}
		evict = 0
	}
	sess.buffer = append(sess.buffer[:evict], sess.buffer[evict+1:]...)
	sess.buffer = append(sess.buffer, ev)
	s.dropped.Add(1)
	return true
}

// Decide computes the decision for ev without consuming quota, registering
// dedup entries, or buffering the event.
func (s *TelemetrySampler) Decide(ev Event) (Decision, error) {
	cat := s.lookupCategory(ev.Category)
	if cat == nil {
		return Decision{}, ErrUnknownCategory
	}
	sess := s.lookupSession(ev.SessionID)
	if sess == nil {
		return Decision{}, ErrSessionNotFound
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if seen, ok := sess.dedup[ev.Key]; ok && ev.At.Sub(seen) < s.cfg.DedupWindow {
		return Decision{Deduped: true, Reason: "duplicate within dedup window"}, nil
	}
	if !ev.Critical && !sampleAdmit(sess.seed, ev.Key, cat.effectiveRate()) {
		return Decision{Reason: "rejected by sampling rate"}, nil
	}
	if sess.quota <= 0 && !ev.Critical {
		return Decision{QuotaBlocked: true, Reason: "session quota exhausted"}, nil
	}
	return Decision{Admitted: true, OverQuota: sess.quota <= 0, Reason: "admitted"}, nil
}

func (s *TelemetrySampler) Flush(sessionID string) []Event {
	sess := s.lookupSession(sessionID)
	if sess == nil {
		return nil
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if len(sess.buffer) == 0 {
		return nil
	}
	out := make([]Event, len(sess.buffer))
	copy(out, sess.buffer)
	sess.buffer = nil
	return out
}

func (s *TelemetrySampler) Quota(sessionID string) int {
	sess := s.lookupSession(sessionID)
	if sess == nil {
		return 0
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.quota
}

func (s *TelemetrySampler) SessionReset(sessionID string) error {
	sess := s.lookupSession(sessionID)
	if sess == nil {
		return ErrSessionNotFound
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.quota = sess.initialQuota
	sess.buffer = nil
	return nil
}

func (s *TelemetrySampler) Override(category string, rate float64) error {
	if category == "" {
		return ErrInvalidCategory
	}
	if !validRate(rate) {
		return ErrInvalidRate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cat, ok := s.categories[category]
	if !ok {
		return ErrUnknownCategory
	}
	cat.override = rate
	cat.hasOverride = true
	return nil
}

func (s *TelemetrySampler) Stats() Stats {
	return Stats{
		Offered:      int(s.offered.Load()),
		Admitted:     int(s.admitted.Load()),
		Deduped:      int(s.deduped.Load()),
		QuotaBlocked: int(s.quotaBlocked.Load()),
		Dropped:      int(s.dropped.Load()),
		OverQuota:    int(s.overQuota.Load()),
	}
}

type categorySnapshot struct {
	Rate        float64 `json:"rate"`
	Override    float64 `json:"override"`
	HasOverride bool    `json:"has_override"`
}

type sessionSnapshot struct {
	Seed         uint64               `json:"seed"`
	Quota        int                  `json:"quota"`
	InitialQuota int                  `json:"initial_quota"`
	Dedup        map[string]time.Time `json:"dedup"`
	Buffer       []Event              `json:"buffer,omitempty"`
}

type deviceSnapshot struct {
	Quota       int       `json:"quota"`
	WindowStart time.Time `json:"window_start"`
	Used        int       `json:"used"`
	Started     bool      `json:"started"`
}

type snapshotFile struct {
	Version    int                         `json:"version"`
	Categories map[string]categorySnapshot `json:"categories"`
	Sessions   map[string]sessionSnapshot  `json:"sessions"`
	Devices    map[string]deviceSnapshot   `json:"devices"`
}

const snapshotVersion = 1

func (s *TelemetrySampler) Snapshot() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	file := snapshotFile{
		Version:    snapshotVersion,
		Categories: make(map[string]categorySnapshot, len(s.categories)),
		Sessions:   make(map[string]sessionSnapshot, len(s.sessions)),
		Devices:    make(map[string]deviceSnapshot, len(s.devices)),
	}
	for name, cat := range s.categories {
		file.Categories[name] = categorySnapshot{
			Rate:        cat.rate,
			Override:    cat.override,
			HasOverride: cat.hasOverride,
		}
	}
	for id, sess := range s.sessions {
		sess.mu.Lock()
		dedup := make(map[string]time.Time, len(sess.dedup))
		for key, at := range sess.dedup {
			dedup[key] = at
		}
		buffer := make([]Event, len(sess.buffer))
		copy(buffer, sess.buffer)
		file.Sessions[id] = sessionSnapshot{
			Seed:         sess.seed,
			Quota:        sess.quota,
			InitialQuota: sess.initialQuota,
			Dedup:        dedup,
			Buffer:       buffer,
		}
		sess.mu.Unlock()
	}
	for id, dev := range s.devices {
		dev.mu.Lock()
		file.Devices[id] = deviceSnapshot{
			Quota:       dev.quota,
			WindowStart: dev.windowStart,
			Used:        dev.used,
			Started:     dev.started,
		}
		dev.mu.Unlock()
	}
	return json.Marshal(&file)
}

func (s *TelemetrySampler) Restore(data []byte) error {
	var file snapshotFile
	if err := json.Unmarshal(data, &file); err != nil {
		return ErrBadSnapshot
	}
	if file.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	categories := make(map[string]*categoryState, len(file.Categories))
	for name, snap := range file.Categories {
		categories[name] = &categoryState{
			rate:        snap.Rate,
			override:    snap.Override,
			hasOverride: snap.HasOverride,
		}
	}
	sessions := make(map[string]*sessionState, len(file.Sessions))
	for id, snap := range file.Sessions {
		dedup := make(map[string]time.Time, len(snap.Dedup))
		for key, at := range snap.Dedup {
			dedup[key] = at
		}
		buffer := make([]Event, len(snap.Buffer))
		copy(buffer, snap.Buffer)
		sessions[id] = &sessionState{
			seed:         snap.Seed,
			quota:        snap.Quota,
			initialQuota: snap.InitialQuota,
			dedup:        dedup,
			buffer:       buffer,
		}
	}
	devices := make(map[string]*deviceState, len(file.Devices))
	for id, snap := range file.Devices {
		devices[id] = &deviceState{
			quota:       snap.Quota,
			windowStart: snap.WindowStart,
			used:        snap.Used,
			started:     snap.Started,
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.categories = categories
	s.sessions = sessions
	s.devices = devices
	return nil
}
