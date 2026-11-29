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
	ErrInvalidProfile  = errors.New("profile requires id, proxy and non-negative weight")
	ErrProfileLimit    = errors.New("profile registry capacity reached")
	ErrUnknownProfile  = errors.New("profile not registered")
	ErrInvalidCapacity = errors.New("capacity must be positive")
	ErrCapacity        = errors.New("context capacity reached")
	ErrCapacityBusy    = errors.New("capacity cannot shrink below live contexts")
	ErrUnknownContext  = errors.New("context handle is not active")
	ErrQueueTimeout    = errors.New("timed out waiting for a context")
	ErrInvalidReason   = errors.New("recycle reason is required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Profile is the browser identity bound to every context of a job family.
type Profile struct {
	ID     string
	Proxy  string
	Weight int
}

// Job asks for a context of one profile.
type Job struct {
	ProfileID string
	Write     bool
	Wait      time.Duration
}

// Ctx is the handle returned to the caller.
type Ctx struct {
	ID         string
	ProfileID  string
	Write      bool
	Generation uint64
	CreatedAt  time.Time
	IdleSince  time.Time
}

// State is the lifecycle state of one context handle.
type State int

const (
	StateBusy State = iota
	StateIdle
	StateCrashed
)

// Stats summarises the pool at one point in time.
type Stats struct {
	Live          int
	Busy          int
	Idle          int
	Recycled      int
	Cleared       int
	QueueTimeouts int
	Waiters       int
}

// Config bounds the context pool. Zero values fall back to defaults.
type Config struct {
	Capacity    int
	PerProfile  int
	IdleTTL     time.Duration
	QueueWait   time.Duration
	MaxProfiles int
}

type contextState struct {
	ID         string
	ProfileID  string
	Generation uint64
	CreatedAt  time.Time
	IdleSince  time.Time
	IdleWrite  bool
	Leases     map[uint64]bool
}

func (c *contextState) writer() bool {
	for _, write := range c.Leases {
		if write {
			return true
		}
	}
	return false
}

func (c *contextState) reader() bool {
	for _, write := range c.Leases {
		if !write {
			return true
		}
	}
	return false
}

// BrowserContextPool leases isolated browser contexts per profile.
type BrowserContextPool struct {
	mu sync.Mutex

	cfg      Config
	now      time.Time
	clockSet bool
	next     uint64

	profiles map[string]Profile
	contexts map[string]*contextState
	crashed  map[string]*contextState
	rebuild  map[string]uint64
	stats    Stats
	notify   chan struct{}
}

func NewBrowserContextPool(cfg Config) *BrowserContextPool {
	cfg = normalizeConfig(cfg)
	return &BrowserContextPool{
		cfg:      cfg,
		next:     1,
		profiles: make(map[string]Profile),
		contexts: make(map[string]*contextState),
		crashed:  make(map[string]*contextState),
		rebuild:  make(map[string]uint64),
		notify:   make(chan struct{}),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Capacity <= 0 {
		cfg.Capacity = 4
	}
	if cfg.PerProfile <= 0 {
		cfg.PerProfile = 2
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.QueueWait < 0 {
		cfg.QueueWait = 0
	}
	if cfg.MaxProfiles <= 0 {
		cfg.MaxProfiles = 8
	}
	return cfg
}

func (p *BrowserContextPool) SetNow(now time.Time) {
	p.mu.Lock()
	p.now = now
	p.clockSet = true
	p.mu.Unlock()
}

func (p *BrowserContextPool) SetProfile(id string, profile Profile) error {
	if strings.TrimSpace(id) == "" ||
		strings.TrimSpace(profile.ID) == "" ||
		strings.TrimSpace(profile.Proxy) == "" ||
		profile.Weight < 0 {
		return ErrInvalidProfile
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.profiles[id]; !exists && len(p.profiles) >= p.cfg.MaxProfiles {
		return ErrProfileLimit
	}
	profile.ID = id
	p.profiles[id] = profile
	return nil
}

func (p *BrowserContextPool) Acquire(job Job) (Ctx, error) {
	var deadline time.Time
	waiting := false

	for {
		p.mu.Lock()
		if _, ok := p.profiles[job.ProfileID]; !ok {
			p.mu.Unlock()
			return Ctx{}, ErrUnknownProfile
		}

		p.sweepExpiredLocked(p.clockLocked(), "")
		if waiting && !time.Now().Before(deadline) {
			p.stats.QueueTimeouts++
			p.mu.Unlock()
			return Ctx{}, ErrQueueTimeout
		}

		ctx, conflict, err := p.tryAcquireLocked(job)
		if err == nil && !conflict {
			p.mu.Unlock()
			return ctx, nil
		}
		if err != nil {
			p.mu.Unlock()
			return Ctx{}, err
		}

		if !waiting {
			wait := job.Wait
			if wait <= 0 {
				wait = p.cfg.QueueWait
			}
			if wait <= 0 {
				p.stats.QueueTimeouts++
				p.mu.Unlock()
				return Ctx{}, ErrQueueTimeout
			}
			deadline = time.Now().Add(wait)
			waiting = true
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			p.stats.QueueTimeouts++
			p.mu.Unlock()
			return Ctx{}, ErrQueueTimeout
		}

		changed := p.notify
		p.stats.Waiters++
		p.mu.Unlock()

		timer := time.NewTimer(remaining)
		select {
		case <-changed:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}

		p.mu.Lock()
		p.stats.Waiters--
		p.mu.Unlock()
	}
}

// tryAcquireLocked returns conflict=true when the request is blocked by an
// active lease of the same profile. A conflict is eligible for queueing; an
// error is final for this attempt.
func (p *BrowserContextPool) tryAcquireLocked(job Job) (Ctx, bool, error) {
	profileLive := 0
	hasWriter := false
	hasReaders := false
	var readerCtx *contextState
	var idleCtx *contextState

	for _, c := range p.contexts {
		if c.ProfileID != job.ProfileID {
			continue
		}
		profileLive++
		if len(c.Leases) == 0 {
			if idleCtx == nil {
				idleCtx = c
			}
			continue
		}
		if c.writer() {
			hasWriter = true
		}
		if c.reader() {
			hasReaders = true
			if readerCtx == nil {
				readerCtx = c
			}
		}
	}

	if job.Write {
		if hasWriter || hasReaders {
			return Ctx{}, true, nil
		}
		if idleCtx != nil {
			return p.issueLeaseLocked(idleCtx, true, true), false, nil
		}
	} else {
		if hasWriter {
			return Ctx{}, true, nil
		}
		if readerCtx != nil {
			return p.issueLeaseLocked(readerCtx, false, true), false, nil
		}
		if idleCtx != nil {
			return p.issueLeaseLocked(idleCtx, false, true), false, nil
		}
	}

	if profileLive >= p.cfg.PerProfile || len(p.contexts) >= p.cfg.Capacity {
		return Ctx{}, false, ErrCapacity
	}

	c := p.newContextLocked(job.ProfileID)
	return p.issueLeaseLocked(c, job.Write, false), false, nil
}

func (p *BrowserContextPool) issueLeaseLocked(c *contextState, write, reuse bool) Ctx {
	if reuse {
		c.Generation++
	}
	if c.Leases == nil {
		c.Leases = make(map[uint64]bool)
	}
	c.Leases[c.Generation] = write
	c.IdleSince = time.Time{}
	c.IdleWrite = false
	return Ctx{
		ID:         c.ID,
		ProfileID:  c.ProfileID,
		Write:      write,
		Generation: c.Generation,
		CreatedAt:  c.CreatedAt,
	}
}

func (p *BrowserContextPool) newContextLocked(profileID string) *contextState {
	generation := uint64(1)
	if rebuilt := p.rebuild[profileID]; rebuilt > generation {
		generation = rebuilt
	}
	delete(p.rebuild, profileID)

	id := p.newContextIDLocked()
	c := &contextState{
		ID:         id,
		ProfileID:  profileID,
		Generation: generation,
		CreatedAt:  p.clockLocked(),
		Leases:     make(map[uint64]bool),
	}
	p.contexts[id] = c
	return c
}

func (p *BrowserContextPool) newContextIDLocked() string {
	for {
		id := fmt.Sprintf("ctx-%d", p.next)
		p.next++
		if _, exists := p.contexts[id]; exists {
			continue
		}
		if _, exists := p.crashed[id]; exists {
			continue
		}
		return id
	}
}

func (p *BrowserContextPool) Release(ctx Ctx, keep bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	c, state, err := p.locateLocked(ctx)
	if err != nil || state != StateBusy {
		return ErrUnknownContext
	}
	write, ok := c.Leases[ctx.Generation]
	if !ok || write != ctx.Write {
		return ErrUnknownContext
	}

	if !keep {
		delete(p.contexts, c.ID)
		p.stats.Cleared++
		p.signalLocked()
		return nil
	}

	delete(c.Leases, ctx.Generation)
	if len(c.Leases) == 0 {
		c.IdleSince = p.clockLocked()
		c.IdleWrite = write
	}
	p.signalLocked()
	return nil
}

func (p *BrowserContextPool) Reset(ctx Ctx) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	c, state, err := p.locateLocked(ctx)
	if err != nil || state != StateBusy {
		return ErrUnknownContext
	}
	write, ok := c.Leases[ctx.Generation]
	if !ok || write != ctx.Write {
		return ErrUnknownContext
	}

	p.stats.Cleared++
	if write {
		delete(c.Leases, ctx.Generation)
		if len(c.Leases) == 0 {
			c.IdleSince = p.clockLocked()
			c.IdleWrite = true
		}
	}
	p.signalLocked()
	return nil
}

func (p *BrowserContextPool) Health(ctx Ctx) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	_, state, err := p.locateLocked(ctx)
	if err != nil {
		return StateBusy, ErrUnknownContext
	}
	return state, nil
}

func (p *BrowserContextPool) locateLocked(ctx Ctx) (*contextState, State, error) {
	if c, ok := p.contexts[ctx.ID]; ok {
		if c.ProfileID != ctx.ProfileID {
			return nil, StateBusy, ErrUnknownContext
		}
		if write, ok := c.Leases[ctx.Generation]; ok {
			if write != ctx.Write {
				return nil, StateBusy, ErrUnknownContext
			}
			return c, StateBusy, nil
		}
		if len(c.Leases) == 0 && c.Generation == ctx.Generation && c.IdleWrite == ctx.Write {
			return c, StateIdle, nil
		}
		return nil, StateBusy, ErrUnknownContext
	}
	if c, ok := p.crashed[ctx.ID]; ok {
		if c.ProfileID == ctx.ProfileID && c.Generation == ctx.Generation {
			return c, StateCrashed, nil
		}
	}
	return nil, StateBusy, ErrUnknownContext
}

func (p *BrowserContextPool) Recycle(ctx Ctx, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	c, state, err := p.locateLocked(ctx)
	if err != nil || state == StateCrashed {
		return ErrUnknownContext
	}

	delete(p.contexts, c.ID)
	c.Leases = nil
	c.IdleSince = time.Time{}
	p.crashed[c.ID] = c
	if next := c.Generation + 1; next > p.rebuild[c.ProfileID] {
		p.rebuild[c.ProfileID] = next
	}
	p.stats.Recycled++
	p.signalLocked()
	return nil
}

func (p *BrowserContextPool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.currentStatsLocked()
}

func (p *BrowserContextPool) currentStatsLocked() Stats {
	stats := p.stats
	stats.Live = len(p.contexts)
	stats.Busy = 0
	stats.Idle = 0
	for _, c := range p.contexts {
		if len(c.Leases) == 0 {
			stats.Idle++
		} else {
			stats.Busy++
		}
	}
	return stats
}

func (p *BrowserContextPool) SetCapacity(n int) error {
	if n <= 0 {
		return ErrInvalidCapacity
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if n < len(p.contexts) {
		return ErrCapacityBusy
	}
	p.cfg.Capacity = n
	p.signalLocked()
	return nil
}

func (p *BrowserContextPool) Sweep(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now.IsZero() {
		now = p.clockLocked()
	}
	cleared := p.sweepExpiredLocked(now, "")
	if cleared > 0 {
		p.signalLocked()
	}
	return cleared
}

func (p *BrowserContextPool) sweepExpiredLocked(now time.Time, profileID string) int {
	cleared := 0
	for _, c := range p.contexts {
		if profileID != "" && c.ProfileID != profileID {
			continue
		}
		if len(c.Leases) != 0 || c.IdleSince.IsZero() {
			continue
		}
		if now.Sub(c.IdleSince) <= p.cfg.IdleTTL {
			continue
		}
		p.stats.Cleared++
		c.IdleSince = now
		cleared++
	}
	return cleared
}

func (p *BrowserContextPool) clockLocked() time.Time {
	if p.clockSet {
		return p.now
	}
	return time.Now()
}

func (p *BrowserContextPool) signalLocked() {
	close(p.notify)
	p.notify = make(chan struct{})
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version     int               `json:"version"`
	Config      Config            `json:"config"`
	Now         time.Time         `json:"now"`
	ClockSet    bool              `json:"clock_set,omitempty"`
	Profiles    []Profile         `json:"profiles"`
	Contexts    []snapshotContext `json:"contexts"`
	Crashed     []snapshotContext `json:"crashed,omitempty"`
	Stats       Stats             `json:"stats"`
	NextContext uint64            `json:"next_context_id"`
	Rebuild     map[string]uint64 `json:"rebuild_generation,omitempty"`
}

type snapshotContext struct {
	ID         string          `json:"id"`
	ProfileID  string          `json:"profile_id"`
	Generation uint64          `json:"generation"`
	CreatedAt  time.Time       `json:"created_at"`
	IdleSince  time.Time       `json:"idle_since"`
	IdleWrite  bool            `json:"idle_write,omitempty"`
	Leases     []snapshotLease `json:"leases,omitempty"`
}

type snapshotLease struct {
	Generation uint64 `json:"generation"`
	Write      bool   `json:"write"`
}

func (p *BrowserContextPool) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Config:      p.cfg,
		Now:         p.now,
		ClockSet:    p.clockSet,
		Stats:       p.currentStatsLocked(),
		NextContext: p.next,
		Rebuild:     make(map[string]uint64, len(p.rebuild)),
	}

	payload.Profiles = make([]Profile, 0, len(p.profiles))
	for _, profile := range p.profiles {
		payload.Profiles = append(payload.Profiles, profile)
	}
	sort.Slice(payload.Profiles, func(i, j int) bool {
		return payload.Profiles[i].ID < payload.Profiles[j].ID
	})

	payload.Contexts = make([]snapshotContext, 0, len(p.contexts))
	for _, c := range p.contexts {
		payload.Contexts = append(payload.Contexts, snapshotContextFrom(c))
	}
	sort.Slice(payload.Contexts, func(i, j int) bool {
		return payload.Contexts[i].ID < payload.Contexts[j].ID
	})

	payload.Crashed = make([]snapshotContext, 0, len(p.crashed))
	for _, c := range p.crashed {
		payload.Crashed = append(payload.Crashed, snapshotContextFrom(c))
	}
	sort.Slice(payload.Crashed, func(i, j int) bool {
		return payload.Crashed[i].ID < payload.Crashed[j].ID
	})

	for id, generation := range p.rebuild {
		payload.Rebuild[id] = generation
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func snapshotContextFrom(c *contextState) snapshotContext {
	out := snapshotContext{
		ID:         c.ID,
		ProfileID:  c.ProfileID,
		Generation: c.Generation,
		CreatedAt:  c.CreatedAt,
		IdleSince:  c.IdleSince,
		IdleWrite:  c.IdleWrite,
	}
	if len(c.Leases) > 0 {
		out.Leases = make([]snapshotLease, 0, len(c.Leases))
		for generation, write := range c.Leases {
			out.Leases = append(out.Leases, snapshotLease{
				Generation: generation,
				Write:      write,
			})
		}
		sort.Slice(out.Leases, func(i, j int) bool {
			return out.Leases[i].Generation < out.Leases[j].Generation
		})
	}
	return out
}

func (p *BrowserContextPool) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	cfg, profiles, contexts, crashed, rebuild, err := validateSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	waiters := p.stats.Waiters
	p.cfg = cfg
	p.now = payload.Now
	p.clockSet = payload.ClockSet
	p.next = payload.NextContext
	p.profiles = profiles
	p.contexts = contexts
	p.crashed = crashed
	p.rebuild = rebuild
	p.stats = payload.Stats
	p.stats.Waiters = waiters
	p.stats.Live = 0
	p.stats.Busy = 0
	p.stats.Idle = 0
	p.signalLocked()
	return nil
}

func validateSnapshot(payload snapshotPayload) (Config, map[string]Profile, map[string]*contextState, map[string]*contextState, map[string]uint64, error) {
	if payload.Version != snapshotVersion ||
		payload.Config.Capacity <= 0 ||
		payload.Config.PerProfile <= 0 ||
		payload.Config.IdleTTL <= 0 ||
		payload.Config.QueueWait < 0 ||
		payload.Config.MaxProfiles <= 0 ||
		payload.NextContext == 0 ||
		payload.Stats.Recycled < 0 ||
		payload.Stats.Cleared < 0 ||
		payload.Stats.QueueTimeouts < 0 ||
		payload.Stats.Waiters < 0 {
		return Config{}, nil, nil, nil, nil, ErrBadSnapshot
	}

	profiles := make(map[string]Profile, len(payload.Profiles))
	for _, profile := range payload.Profiles {
		if strings.TrimSpace(profile.ID) == "" ||
			strings.TrimSpace(profile.Proxy) == "" ||
			profile.Weight < 0 {
			return Config{}, nil, nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := profiles[profile.ID]; exists {
			return Config{}, nil, nil, nil, nil, ErrBadSnapshot
		}
		profiles[profile.ID] = profile
	}
	if len(profiles) > payload.Config.MaxProfiles {
		return Config{}, nil, nil, nil, nil, ErrBadSnapshot
	}

	contexts := make(map[string]*contextState, len(payload.Contexts))
	crashed := make(map[string]*contextState, len(payload.Crashed))
	profileLive := make(map[string]int)
	profileWriters := make(map[string]int)
	profileReaders := make(map[string]int)

	loadContext := func(src snapshotContext, live bool) (*contextState, error) {
		if strings.TrimSpace(src.ID) == "" ||
			strings.TrimSpace(src.ProfileID) == "" ||
			src.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, ok := profiles[src.ProfileID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, exists := contexts[src.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := crashed[src.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if !live && len(src.Leases) != 0 {
			return nil, ErrBadSnapshot
		}

		c := &contextState{
			ID:         src.ID,
			ProfileID:  src.ProfileID,
			Generation: src.Generation,
			CreatedAt:  src.CreatedAt,
			IdleSince:  src.IdleSince,
			IdleWrite:  src.IdleWrite,
			Leases:     make(map[uint64]bool, len(src.Leases)),
		}
		hasLatest := false
		hasWriter := false
		hasReader := false
		writerLeases := 0
		for _, lease := range src.Leases {
			if lease.Generation == 0 || lease.Generation > src.Generation {
				return nil, ErrBadSnapshot
			}
			if _, exists := c.Leases[lease.Generation]; exists {
				return nil, ErrBadSnapshot
			}
			c.Leases[lease.Generation] = lease.Write
			if lease.Generation == src.Generation {
				hasLatest = true
			}
			if lease.Write {
				hasWriter = true
				writerLeases++
			} else {
				hasReader = true
			}
		}
		if writerLeases > 1 {
			return nil, ErrBadSnapshot
		}
		if len(c.Leases) > 0 && !hasLatest {
			return nil, ErrBadSnapshot
		}
		if hasWriter && hasReader {
			return nil, ErrBadSnapshot
		}
		if hasWriter {
			profileWriters[src.ProfileID]++
			if profileWriters[src.ProfileID] > 1 {
				return nil, ErrBadSnapshot
			}
		}
		if hasReader {
			profileReaders[src.ProfileID]++
		}
		return c, nil
	}

	var err error
	for _, src := range payload.Contexts {
		var c *contextState
		c, err = loadContext(src, true)
		if err != nil {
			return Config{}, nil, nil, nil, nil, err
		}
		contexts[c.ID] = c
		profileLive[c.ProfileID]++
	}
	if len(contexts) > payload.Config.Capacity {
		return Config{}, nil, nil, nil, nil, ErrBadSnapshot
	}
	for _, count := range profileLive {
		if count > payload.Config.PerProfile {
			return Config{}, nil, nil, nil, nil, ErrBadSnapshot
		}
	}
	for profileID := range profileWriters {
		if profileReaders[profileID] > 0 {
			return Config{}, nil, nil, nil, nil, ErrBadSnapshot
		}
	}

	for _, src := range payload.Crashed {
		c, loadErr := loadContext(src, false)
		if loadErr != nil {
			return Config{}, nil, nil, nil, nil, loadErr
		}
		crashed[c.ID] = c
	}

	rebuild := make(map[string]uint64, len(payload.Rebuild))
	for profileID, generation := range payload.Rebuild {
		if _, ok := profiles[profileID]; !ok || generation == 0 {
			return Config{}, nil, nil, nil, nil, ErrBadSnapshot
		}
		rebuild[profileID] = generation
	}

	return payload.Config, profiles, contexts, crashed, rebuild, nil
}

// IsRetryable reports whether the caller may retry the failed acquisition.
func IsRetryable(err error) bool {
	return errors.Is(err, ErrCapacity) || errors.Is(err, ErrQueueTimeout)
}
