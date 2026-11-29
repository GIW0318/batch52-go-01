package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrProxyRequired  = errors.New("proxy id is required")
	ErrRegionRequired = errors.New("proxy region is required")
	ErrProxyExists    = errors.New("proxy already registered")
	ErrProxyNotFound  = errors.New("proxy not found")
	ErrProxyLeased    = errors.New("proxy still holds leases")
	ErrSiteRequired   = errors.New("site id is required")
	ErrTaskRequired   = errors.New("task id is required")
	ErrNoProxy        = errors.New("no available proxy")
	ErrLeaseNotFound  = errors.New("lease not found")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Outcome is the result reported when a lease is returned.
type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeHardFailure
	OutcomeSoftFailure
)

// AllocConfig bounds the proxy pool.
type AllocConfig struct {
	MaxLeasesPerProxy int
	StickyTTL         time.Duration
	CooldownBase      time.Duration
	CooldownCap       time.Duration
	WindowSize        int
	AllowCrossRegion  bool
}

// ProxySpec is one registered egress proxy.
type ProxySpec struct {
	ID        string
	Region    string
	Group     string
	LatencyMs int
}

// Requirement is one allocation request.
type Requirement struct {
	Site   string
	Task   string
	Region string
}

// Lease is one proxy reservation.
type Lease struct {
	ProxyID  string
	Site     string
	Task     string
	Token    string
	Degraded bool
	Sticky   bool
}

// ProxyHealth is the read only projection of one proxy.
type ProxyHealth struct {
	ID                  string
	Region              string
	Group               string
	Score               float64
	Leases              int
	Cooling             bool
	Draining            bool
	ConsecutiveFailures int
	HardFailures        int
	SoftFailures        int
	Successes           int
}

// PoolStats summarises the whole pool.
type PoolStats struct {
	Proxies  int
	Leased   int
	Cooling  int
	Draining int
	Degraded int
}

type proxyState struct {
	id                  string
	region              string
	group               string
	latencyMs           int
	leases              int
	cooldownUntil       time.Time
	consecutiveFailures int
	hardFailures        int
	softFailures        int
	window              []bool
	draining            bool
}

type stickyKey struct {
	site string
	task string
}

type stickyState struct {
	proxyID   string
	expiresAt time.Time
}

// ProxyPoolAllocator hands out egress proxies with health based cooldown.
//
// A single mutex protects allocation, release, health/cooldown changes and
// removal. Keeping those operations in one critical section is what makes the
// per-proxy lease cap a hard limit under concurrent Acquire calls.
type ProxyPoolAllocator struct {
	mu sync.RWMutex

	cfg  AllocConfig
	now  time.Time
	next uint64

	proxies  map[string]*proxyState
	order    []string
	affinity map[string]string
	sticky   map[stickyKey]stickyState
	leases   map[string]Lease

	degraded int
}

func NewProxyPoolAllocator(cfg AllocConfig) *ProxyPoolAllocator {
	return &ProxyPoolAllocator{
		cfg:      normalizeConfig(cfg),
		now:      time.Now(),
		proxies:  make(map[string]*proxyState),
		affinity: make(map[string]string),
		sticky:   make(map[stickyKey]stickyState),
		leases:   make(map[string]Lease),
	}
}

func normalizeConfig(cfg AllocConfig) AllocConfig {
	if cfg.MaxLeasesPerProxy < 1 {
		cfg.MaxLeasesPerProxy = 1
	}
	if cfg.WindowSize < 1 {
		cfg.WindowSize = 1
	}
	if cfg.StickyTTL < 0 {
		cfg.StickyTTL = 0
	}
	if cfg.CooldownBase < 0 {
		cfg.CooldownBase = 0
	}
	if cfg.CooldownCap < 0 {
		cfg.CooldownCap = 0
	}
	return cfg
}

func (a *ProxyPoolAllocator) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

func (a *ProxyPoolAllocator) Add(spec ProxySpec) error {
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return ErrProxyRequired
	}
	region := strings.TrimSpace(spec.Region)
	if region == "" {
		return ErrRegionRequired
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.proxies[id]; exists {
		return ErrProxyExists
	}
	latency := spec.LatencyMs
	if latency < 0 {
		latency = 0
	}
	a.proxies[id] = &proxyState{
		id:        id,
		region:    region,
		group:     strings.TrimSpace(spec.Group),
		latencyMs: latency,
	}
	a.order = append(a.order, id)
	return nil
}

func (a *ProxyPoolAllocator) Remove(id string) error {
	id = strings.TrimSpace(id)
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.proxies[id]
	if !ok {
		return ErrProxyNotFound
	}
	if p.leases != 0 {
		return ErrProxyLeased
	}
	delete(a.proxies, id)
	for i, proxyID := range a.order {
		if proxyID == id {
			a.order = append(a.order[:i], a.order[i+1:]...)
			break
		}
	}
	for key, sticky := range a.sticky {
		if sticky.proxyID == id {
			delete(a.sticky, key)
		}
	}
	return nil
}

func (a *ProxyPoolAllocator) SetAffinity(site, group string) error {
	site = strings.TrimSpace(site)
	if site == "" {
		return ErrSiteRequired
	}
	group = strings.TrimSpace(group)

	a.mu.Lock()
	defer a.mu.Unlock()
	if group == "" {
		delete(a.affinity, site)
		return nil
	}
	a.affinity[site] = group
	return nil
}

func (a *ProxyPoolAllocator) Acquire(req Requirement) (Lease, error) {
	site := strings.TrimSpace(req.Site)
	if site == "" {
		return Lease{}, ErrSiteRequired
	}
	task := strings.TrimSpace(req.Task)
	if task == "" {
		return Lease{}, ErrTaskRequired
	}
	region := strings.TrimSpace(req.Region)

	a.mu.Lock()
	defer a.mu.Unlock()

	key := stickyKey{site: site, task: task}
	if sticky, ok := a.sticky[key]; ok {
		if !a.now.Before(sticky.expiresAt) {
			delete(a.sticky, key)
		} else if p, exists := a.proxies[sticky.proxyID]; !exists || !a.eligibleRegion(p, region) || p.draining || a.cooling(p) {
			delete(a.sticky, key)
		} else if p.leases >= a.cfg.MaxLeasesPerProxy {
			// Stickiness is a hard preference: do not silently move a task to
			// another egress while its bound proxy is merely at capacity.
			return Lease{}, ErrNoProxy
		} else {
			return a.reserveLocked(p, site, task, true), nil
		}
	}

	group, bound := a.affinity[site]
	if bound {
		if p := a.pickLocked(region, func(p *proxyState) bool { return p.group == group }); p != nil {
			return a.reserveLocked(p, site, task, false), nil
		}
		if p := a.pickLocked(region, func(p *proxyState) bool { return p.group == "" }); p != nil {
			return a.reserveLocked(p, site, task, false), nil
		}
		return Lease{}, ErrNoProxy
	}

	if p := a.pickLocked(region, nil); p != nil {
		return a.reserveLocked(p, site, task, false), nil
	}
	return Lease{}, ErrNoProxy
}

func (a *ProxyPoolAllocator) Release(lease Lease, outcome Outcome) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	stored, ok := a.leases[lease.Token]
	if !ok || stored.ProxyID != lease.ProxyID {
		return ErrLeaseNotFound
	}
	delete(a.leases, lease.Token)

	p := a.proxies[stored.ProxyID]
	if p == nil {
		return ErrLeaseNotFound
	}
	if p.leases > 0 {
		p.leases--
	}

	switch outcome {
	case OutcomeSuccess:
		p.consecutiveFailures = 0
		a.appendWindowLocked(p, true)
	case OutcomeHardFailure:
		p.hardFailures++
		a.recordFailureLocked(p)
	case OutcomeSoftFailure:
		p.softFailures++
		a.recordFailureLocked(p)
	default:
		p.softFailures++
		a.recordFailureLocked(p)
	}
	return nil
}

func (a *ProxyPoolAllocator) Report(id string) (ProxyHealth, bool) {
	id = strings.TrimSpace(id)
	a.mu.RLock()
	defer a.mu.RUnlock()

	p, ok := a.proxies[id]
	if !ok {
		return ProxyHealth{}, false
	}
	return ProxyHealth{
		ID:                  p.id,
		Region:              p.region,
		Group:               p.group,
		Score:               a.healthLocked(p),
		Leases:              p.leases,
		Cooling:             a.cooling(p),
		Draining:            p.draining,
		ConsecutiveFailures: p.consecutiveFailures,
		HardFailures:        p.hardFailures,
		SoftFailures:        p.softFailures,
		Successes:           countSuccesses(p.window),
	}, true
}

func (a *ProxyPoolAllocator) Health(id string) (float64, bool) {
	id = strings.TrimSpace(id)
	a.mu.RLock()
	defer a.mu.RUnlock()
	p, ok := a.proxies[id]
	if !ok {
		return 0, false
	}
	return a.healthLocked(p), true
}

func (a *ProxyPoolAllocator) Drain(id string) error {
	id = strings.TrimSpace(id)
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.proxies[id]
	if !ok {
		return ErrProxyNotFound
	}
	p.draining = true
	for key, sticky := range a.sticky {
		if sticky.proxyID == id {
			delete(a.sticky, key)
		}
	}
	return nil
}

func (a *ProxyPoolAllocator) Activate(id string) error {
	id = strings.TrimSpace(id)
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.proxies[id]
	if !ok {
		return ErrProxyNotFound
	}
	p.draining = false
	return nil
}

func (a *ProxyPoolAllocator) Stats() PoolStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := PoolStats{Proxies: len(a.proxies), Degraded: a.degraded}
	for _, p := range a.proxies {
		stats.Leased += p.leases
		if a.cooling(p) {
			stats.Cooling++
		}
		if p.draining {
			stats.Draining++
		}
	}
	return stats
}

func (a *ProxyPoolAllocator) reserveLocked(p *proxyState, site, task string, sticky bool) Lease {
	p.leases++
	a.next++
	lease := Lease{
		ProxyID:  p.id,
		Site:     site,
		Task:     task,
		Token:    strconv.FormatUint(a.next, 10),
		Degraded: a.degradedFor(site, p),
		Sticky:   sticky,
	}
	if lease.Degraded {
		a.degraded++
	}
	a.leases[lease.Token] = lease

	if !sticky && a.cfg.StickyTTL > 0 {
		a.sticky[stickyKey{site: site, task: task}] = stickyState{
			proxyID:   p.id,
			expiresAt: a.now.Add(a.cfg.StickyTTL),
		}
	}
	return lease
}

func (a *ProxyPoolAllocator) pickLocked(region string, groupMatch func(*proxyState) bool) *proxyState {
	var best *proxyState
	bestScore := 0.0
	for _, id := range a.order {
		p := a.proxies[id]
		if p == nil || p.draining || p.leases >= a.cfg.MaxLeasesPerProxy || a.cooling(p) || !a.eligibleRegion(p, region) {
			continue
		}
		if groupMatch != nil && !groupMatch(p) {
			continue
		}
		score := a.healthLocked(p)
		if best == nil || score > bestScore {
			best = p
			bestScore = score
		}
	}
	return best
}

func (a *ProxyPoolAllocator) eligibleRegion(p *proxyState, region string) bool {
	return region == "" || a.cfg.AllowCrossRegion || p.region == region
}

func (a *ProxyPoolAllocator) degradedFor(site string, p *proxyState) bool {
	group, bound := a.affinity[site]
	return bound && p.group != group
}

func (a *ProxyPoolAllocator) cooling(p *proxyState) bool {
	return a.now.Before(p.cooldownUntil)
}

func (a *ProxyPoolAllocator) recordFailureLocked(p *proxyState) {
	p.consecutiveFailures++
	a.appendWindowLocked(p, false)
	p.cooldownUntil = a.now.Add(a.cooldownFor(p.consecutiveFailures))
	for key, sticky := range a.sticky {
		if sticky.proxyID == p.id {
			delete(a.sticky, key)
		}
	}
}

func (a *ProxyPoolAllocator) appendWindowLocked(p *proxyState, success bool) {
	p.window = append(p.window, success)
	if len(p.window) > a.cfg.WindowSize {
		trimmed := make([]bool, a.cfg.WindowSize)
		copy(trimmed, p.window[len(p.window)-a.cfg.WindowSize:])
		p.window = trimmed
	}
}

func (a *ProxyPoolAllocator) cooldownFor(failures int) time.Duration {
	base := a.cfg.CooldownBase
	cap := a.cfg.CooldownCap
	if failures <= 0 || base <= 0 {
		return 0
	}
	if cap > 0 && base >= cap {
		return cap
	}

	duration := base
	for step := 1; step < failures; step++ {
		if cap > 0 {
			if duration >= cap || duration > cap-duration {
				return cap
			}
			duration *= 2
			continue
		}
		if duration >= time.Duration(1<<62) {
			return time.Duration(1<<63 - 1)
		}
		duration *= 2
	}
	if cap > 0 && duration > cap {
		return cap
	}
	return duration
}

func (a *ProxyPoolAllocator) healthLocked(p *proxyState) float64 {
	rate := 1.0
	if len(p.window) > 0 {
		rate = float64(countSuccesses(p.window)) / float64(len(p.window))
	}
	latency := p.latencyMs
	if latency < 0 {
		latency = 0
	}
	return rate * (1000.0 / (1000.0 + float64(latency)))
}

func countSuccesses(window []bool) int {
	successes := 0
	for _, success := range window {
		if success {
			successes++
		}
	}
	return successes
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotState struct {
	Config   allocConfigSnapshot `json:"config"`
	Proxies  []proxySnapshot     `json:"proxies"`
	Affinity []affinitySnapshot  `json:"affinity,omitempty"`
	Sticky   []stickySnapshot    `json:"sticky,omitempty"`
	Leases   []leaseSnapshot     `json:"leases,omitempty"`
	Next     uint64              `json:"next_token"`
	Degraded int                 `json:"degraded"`
}

type allocConfigSnapshot struct {
	MaxLeasesPerProxy int           `json:"max_leases_per_proxy"`
	StickyTTL         time.Duration `json:"sticky_ttl"`
	CooldownBase      time.Duration `json:"cooldown_base"`
	CooldownCap       time.Duration `json:"cooldown_cap"`
	WindowSize        int           `json:"window_size"`
	AllowCrossRegion  bool          `json:"allow_cross_region"`
}

type proxySnapshot struct {
	ID                  string    `json:"id"`
	Region              string    `json:"region"`
	Group               string    `json:"group,omitempty"`
	LatencyMs           int       `json:"latency_ms"`
	Leases              int       `json:"leases"`
	CooldownUntil       time.Time `json:"cooldown_until,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	HardFailures        int       `json:"hard_failures"`
	SoftFailures        int       `json:"soft_failures"`
	Window              []bool    `json:"window,omitempty"`
	Draining            bool      `json:"draining"`
}

type affinitySnapshot struct {
	Site  string `json:"site"`
	Group string `json:"group"`
}

type stickySnapshot struct {
	Site      string    `json:"site"`
	Task      string    `json:"task"`
	ProxyID   string    `json:"proxy_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type leaseSnapshot struct {
	ProxyID  string `json:"proxy_id"`
	Site     string `json:"site"`
	Task     string `json:"task"`
	Token    string `json:"token"`
	Degraded bool   `json:"degraded"`
	Sticky   bool   `json:"sticky"`
}

func (a *ProxyPoolAllocator) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	state := snapshotState{
		Config: allocConfigSnapshot{
			MaxLeasesPerProxy: a.cfg.MaxLeasesPerProxy,
			StickyTTL:         a.cfg.StickyTTL,
			CooldownBase:      a.cfg.CooldownBase,
			CooldownCap:       a.cfg.CooldownCap,
			WindowSize:        a.cfg.WindowSize,
			AllowCrossRegion:  a.cfg.AllowCrossRegion,
		},
		Next:     a.next,
		Degraded: a.degraded,
	}

	for _, id := range a.order {
		p := a.proxies[id]
		if p == nil {
			continue
		}
		window := append([]bool(nil), p.window...)
		state.Proxies = append(state.Proxies, proxySnapshot{
			ID:                  p.id,
			Region:              p.region,
			Group:               p.group,
			LatencyMs:           p.latencyMs,
			Leases:              p.leases,
			CooldownUntil:       p.cooldownUntil,
			ConsecutiveFailures: p.consecutiveFailures,
			HardFailures:        p.hardFailures,
			SoftFailures:        p.softFailures,
			Window:              window,
			Draining:            p.draining,
		})
	}
	for site, group := range a.affinity {
		state.Affinity = append(state.Affinity, affinitySnapshot{Site: site, Group: group})
	}
	sort.Slice(state.Affinity, func(i, j int) bool {
		return state.Affinity[i].Site < state.Affinity[j].Site
	})
	for key, sticky := range a.sticky {
		state.Sticky = append(state.Sticky, stickySnapshot{
			Site:      key.site,
			Task:      key.task,
			ProxyID:   sticky.proxyID,
			ExpiresAt: sticky.expiresAt,
		})
	}
	sort.Slice(state.Sticky, func(i, j int) bool {
		if state.Sticky[i].Site == state.Sticky[j].Site {
			return state.Sticky[i].Task < state.Sticky[j].Task
		}
		return state.Sticky[i].Site < state.Sticky[j].Site
	})
	for _, lease := range a.leases {
		state.Leases = append(state.Leases, leaseSnapshot{
			ProxyID:  lease.ProxyID,
			Site:     lease.Site,
			Task:     lease.Task,
			Token:    lease.Token,
			Degraded: lease.Degraded,
			Sticky:   lease.Sticky,
		})
	}
	sort.Slice(state.Leases, func(i, j int) bool {
		return state.Leases[i].Token < state.Leases[j].Token
	})

	raw, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("marshal proxy pool snapshot: %w", err)
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    raw,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("marshal proxy pool snapshot envelope: %w", err)
	}
	return data, nil
}

func (a *ProxyPoolAllocator) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}
	cfg := normalizeConfig(AllocConfig{
		MaxLeasesPerProxy: state.Config.MaxLeasesPerProxy,
		StickyTTL:         state.Config.StickyTTL,
		CooldownBase:      state.Config.CooldownBase,
		CooldownCap:       state.Config.CooldownCap,
		WindowSize:        state.Config.WindowSize,
		AllowCrossRegion:  state.Config.AllowCrossRegion,
	})
	if cfg.MaxLeasesPerProxy != state.Config.MaxLeasesPerProxy || cfg.WindowSize != state.Config.WindowSize {
		return ErrBadSnapshot
	}

	proxies := make(map[string]*proxyState, len(state.Proxies))
	order := make([]string, 0, len(state.Proxies))
	for _, snapshot := range state.Proxies {
		id := strings.TrimSpace(snapshot.ID)
		region := strings.TrimSpace(snapshot.Region)
		if id == "" || region == "" {
			return ErrBadSnapshot
		}
		if _, exists := proxies[id]; exists {
			return ErrBadSnapshot
		}
		if snapshot.Leases < 0 || snapshot.Leases > cfg.MaxLeasesPerProxy ||
			snapshot.LatencyMs < 0 || snapshot.ConsecutiveFailures < 0 ||
			snapshot.HardFailures < 0 || snapshot.SoftFailures < 0 ||
			len(snapshot.Window) > cfg.WindowSize {
			return ErrBadSnapshot
		}
		proxies[id] = &proxyState{
			id:                  id,
			region:              region,
			group:               strings.TrimSpace(snapshot.Group),
			latencyMs:           snapshot.LatencyMs,
			leases:              snapshot.Leases,
			cooldownUntil:       snapshot.CooldownUntil,
			consecutiveFailures: snapshot.ConsecutiveFailures,
			hardFailures:        snapshot.HardFailures,
			softFailures:        snapshot.SoftFailures,
			window:              append([]bool(nil), snapshot.Window...),
			draining:            snapshot.Draining,
		}
		order = append(order, id)
	}

	affinity := make(map[string]string, len(state.Affinity))
	for _, snapshot := range state.Affinity {
		site := strings.TrimSpace(snapshot.Site)
		group := strings.TrimSpace(snapshot.Group)
		if site == "" || group == "" {
			return ErrBadSnapshot
		}
		if _, exists := affinity[site]; exists {
			return ErrBadSnapshot
		}
		affinity[site] = group
	}

	sticky := make(map[stickyKey]stickyState, len(state.Sticky))
	for _, snapshot := range state.Sticky {
		site := strings.TrimSpace(snapshot.Site)
		task := strings.TrimSpace(snapshot.Task)
		proxyID := strings.TrimSpace(snapshot.ProxyID)
		if site == "" || task == "" {
			return ErrBadSnapshot
		}
		if _, exists := proxies[proxyID]; !exists {
			return ErrBadSnapshot
		}
		key := stickyKey{site: site, task: task}
		if _, exists := sticky[key]; exists {
			return ErrBadSnapshot
		}
		sticky[key] = stickyState{proxyID: proxyID, expiresAt: snapshot.ExpiresAt}
	}

	leases := make(map[string]Lease, len(state.Leases))
	leaseCounts := make(map[string]int, len(proxies))
	for _, snapshot := range state.Leases {
		token := strings.TrimSpace(snapshot.Token)
		proxyID := strings.TrimSpace(snapshot.ProxyID)
		if token == "" || proxyID == "" {
			return ErrBadSnapshot
		}
		if _, exists := leases[token]; exists {
			return ErrBadSnapshot
		}
		if _, exists := proxies[proxyID]; !exists {
			return ErrBadSnapshot
		}
		leases[token] = Lease{
			ProxyID:  proxyID,
			Site:     snapshot.Site,
			Task:     snapshot.Task,
			Token:    token,
			Degraded: snapshot.Degraded,
			Sticky:   snapshot.Sticky,
		}
		leaseCounts[proxyID]++
	}
	for id, p := range proxies {
		if leaseCounts[id] != p.leases {
			return ErrBadSnapshot
		}
	}
	if state.Degraded < 0 {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = cfg
	a.proxies = proxies
	a.order = order
	a.affinity = affinity
	a.sticky = sticky
	a.leases = leases
	a.next = state.Next
	a.degraded = state.Degraded
	return nil
}
