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
	ErrInvalidProxy   = errors.New("proxy requires id, host and region")
	ErrInvalidRegion  = errors.New("region is required")
	ErrInvalidHost    = errors.New("site host is required")
	ErrInvalidQuota   = errors.New("quota must be positive")
	ErrInvalidBan     = errors.New("ban duration must be positive")
	ErrDuplicateProxy = errors.New("proxy already registered")
	ErrProxyLimit     = errors.New("proxy capacity reached")
	ErrUnknownProxy   = errors.New("proxy not registered")
	ErrUnknownLease   = errors.New("lease is not active")
	ErrNoProxy        = errors.New("no eligible proxy for site")
	ErrQuotaExceeded  = errors.New("region lease quota exceeded")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	defaultMaxProxies    = 128
	defaultMaxPerSite    = 1
	defaultLeaseTTL      = 30 * time.Second
	defaultFailThreshold = 3
	defaultBackoffBase   = time.Second
	defaultBackoffMax    = time.Minute
	defaultQuota         = 8
	defaultSiteBan       = 5 * time.Minute

	snapshotVersion = 1
)

// Region names the network region of an exit.
type Region string

const (
	RegionAny Region = ""
	RegionCN  Region = "cn"
	RegionUS  Region = "us"
	RegionEU  Region = "eu"
)

// Outcome is the result reported for one finished lease.
type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeTimeout
	OutcomeConnError
	OutcomeBlocked
)

// Proxy is one registered exit.
type Proxy struct {
	ID     string
	Host   string
	Region Region
}

// Lease is the grant handed to one crawler worker.
type Lease struct {
	ID         string
	ProxyID    string
	Host       string
	Region     Region
	Generation uint64
	ExpiresAt  time.Time
}

// Stats is a point-in-time summary of the pool.
type Stats struct {
	Proxies      int
	Leased       int
	Healthy      int
	Backoff      int
	Banned       int
	Reclaimed    int
	QuotaRejects int
}

// Config bounds the pool. Zero values fall back to the documented defaults.
type Config struct {
	MaxProxies    int
	MaxPerSite    int
	LeaseTTL      time.Duration
	FailThreshold int
	BackoffBase   time.Duration
	BackoffMax    time.Duration
	DefaultQuota  int
	SiteBan       time.Duration
}

type proxyState struct {
	ID                  string
	Host                string
	Region              Region
	Score               int
	ConsecutiveFailures int
	BackoffUntil        time.Time
	BannedUntil         time.Time
	SiteBans            map[string]time.Time
	Generation          uint64
}

// ProxyPoolBroker hands out exits, tracks their health and enforces quotas.
type ProxyPoolBroker struct {
	mu sync.Mutex

	cfg Config
	now time.Time

	proxies      map[string]*proxyState
	leases       map[string]Lease
	quotas       map[string]int
	regionLeased map[string]int
	siteLeased   map[string]map[string]int

	nextGeneration uint64
	reclaimed      int
	quotaRejects   int
}

func NewProxyPoolBroker(cfg Config) *ProxyPoolBroker {
	cfg = normalizeConfig(cfg)
	return &ProxyPoolBroker{
		cfg:            cfg,
		now:            time.Now(),
		proxies:        make(map[string]*proxyState),
		leases:         make(map[string]Lease),
		quotas:         make(map[string]int),
		regionLeased:   make(map[string]int),
		siteLeased:     make(map[string]map[string]int),
		nextGeneration: 1,
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.MaxProxies <= 0 {
		cfg.MaxProxies = defaultMaxProxies
	}
	if cfg.MaxPerSite <= 0 {
		cfg.MaxPerSite = defaultMaxPerSite
	}
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = defaultLeaseTTL
	}
	if cfg.FailThreshold <= 0 {
		cfg.FailThreshold = defaultFailThreshold
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = defaultBackoffBase
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = defaultBackoffMax
	}
	if cfg.BackoffMax < cfg.BackoffBase {
		cfg.BackoffMax = cfg.BackoffBase
	}
	if cfg.DefaultQuota <= 0 {
		cfg.DefaultQuota = defaultQuota
	}
	if cfg.SiteBan <= 0 {
		cfg.SiteBan = defaultSiteBan
	}
	return cfg
}

func (b *ProxyPoolBroker) SetNow(now time.Time) {
	b.mu.Lock()
	b.now = now
	b.mu.Unlock()
}

func (b *ProxyPoolBroker) Register(p Proxy) error {
	p.ID = strings.TrimSpace(p.ID)
	p.Host = strings.TrimSpace(p.Host)
	p.Region = Region(strings.TrimSpace(string(p.Region)))
	if p.ID == "" || p.Host == "" {
		return ErrInvalidProxy
	}
	if p.Region == RegionAny {
		return ErrInvalidRegion
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.proxies[p.ID]; ok {
		return ErrDuplicateProxy
	}
	if len(b.proxies) >= b.cfg.MaxProxies {
		return ErrProxyLimit
	}
	b.proxies[p.ID] = &proxyState{
		ID:       p.ID,
		Host:     p.Host,
		Region:   p.Region,
		Score:    100,
		SiteBans: make(map[string]time.Time),
	}
	return nil
}

func (b *ProxyPoolBroker) Lease(host string, need Region) (Lease, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return Lease{}, ErrInvalidHost
	}
	need = Region(strings.TrimSpace(string(need)))

	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now
	candidates := make([]*proxyState, 0, len(b.proxies))
	for _, p := range b.proxies {
		if need != RegionAny && p.Region != need {
			continue
		}
		if p.BannedUntil.After(now) || p.BackoffUntil.After(now) {
			continue
		}
		if until := p.SiteBans[host]; until.After(now) {
			continue
		}
		if b.siteLeased[p.ID][host] >= b.cfg.MaxPerSite {
			continue
		}
		candidates = append(candidates, p)
	}
	if len(candidates) == 0 {
		return Lease{}, ErrNoProxy
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		return candidates[i].ID < candidates[j].ID
	})

	quotaBlocked := false
	for _, p := range candidates {
		region := string(p.Region)
		if b.regionLeased[region] >= b.quotaForLocked(region) {
			quotaBlocked = true
			continue
		}

		generation := b.nextGeneration
		b.nextGeneration++
		p.Generation = generation

		lease := Lease{
			ID:         fmt.Sprintf("lease-%d", generation),
			ProxyID:    p.ID,
			Host:       host,
			Region:     p.Region,
			Generation: generation,
			ExpiresAt:  now.Add(b.cfg.LeaseTTL),
		}
		b.leases[lease.ID] = lease
		b.regionLeased[region]++
		b.siteCountsLocked(p.ID)[host]++
		return lease, nil
	}

	if quotaBlocked {
		b.quotaRejects++
		return Lease{}, ErrQuotaExceeded
	}
	return Lease{}, ErrNoProxy
}

func (b *ProxyPoolBroker) Report(id string, outcome Outcome) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	lease, ok := b.leases[id]
	if !ok || !b.now.Before(lease.ExpiresAt) {
		return ErrUnknownLease
	}
	proxy, ok := b.proxies[lease.ProxyID]
	if !ok {
		return ErrUnknownLease
	}

	b.endLeaseLocked(lease)
	b.applyOutcomeLocked(proxy, lease.Host, outcome)
	return nil
}

func (b *ProxyPoolBroker) Release(lease Lease) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	current, ok := b.leases[lease.ID]
	if !ok || !b.sameLease(lease, current) || !b.now.Before(current.ExpiresAt) {
		return ErrUnknownLease
	}
	b.endLeaseLocked(current)
	return nil
}

func (b *ProxyPoolBroker) Ban(id string, d time.Duration) error {
	if d <= 0 {
		return ErrInvalidBan
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	p, ok := b.proxies[id]
	if !ok {
		return ErrUnknownProxy
	}
	until := b.now.Add(d)
	if until.After(p.BannedUntil) {
		p.BannedUntil = until
	}
	return nil
}

func (b *ProxyPoolBroker) SetQuota(region string, n int) error {
	if n <= 0 {
		return ErrInvalidQuota
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if n < b.regionLeased[region] {
		return ErrQuotaExceeded
	}
	b.quotas[region] = n
	return nil
}

func (b *ProxyPoolBroker) Score(id string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	p, ok := b.proxies[id]
	if !ok {
		return 0, ErrUnknownProxy
	}
	return p.Score, nil
}

func (b *ProxyPoolBroker) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()

	stats := Stats{
		Proxies:      len(b.proxies),
		Leased:       len(b.leases),
		Reclaimed:    b.reclaimed,
		QuotaRejects: b.quotaRejects,
	}
	now := b.now
	for _, p := range b.proxies {
		if p.Score >= 60 {
			stats.Healthy++
		}
		if p.BackoffUntil.After(now) {
			stats.Backoff++
		}
		if p.BannedUntil.After(now) {
			stats.Banned++
		}
	}
	return stats
}

func (b *ProxyPoolBroker) Sweep(now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.now = now
	removed := 0
	for id, lease := range b.leases {
		if !now.Before(lease.ExpiresAt) {
			b.endLeaseLocked(lease)
			delete(b.leases, id)
			removed++
		}
	}
	b.reclaimed += removed
	return removed
}

type snapshotData struct {
	Version        int             `json:"version"`
	Proxies        []snapshotProxy `json:"proxies"`
	Quotas         map[string]int  `json:"quotas"`
	Leases         []Lease         `json:"leases"`
	NextGeneration uint64          `json:"next_generation"`
	Reclaimed      int             `json:"reclaimed"`
	QuotaRejects   int             `json:"quota_rejects"`
}

type snapshotProxy struct {
	ID                  string               `json:"id"`
	Host                string               `json:"host"`
	Region              Region               `json:"region"`
	Score               int                  `json:"score"`
	ConsecutiveFailures int                  `json:"consecutive_failures"`
	BackoffUntil        time.Time            `json:"backoff_until"`
	BannedUntil         time.Time            `json:"banned_until"`
	SiteBans            map[string]time.Time `json:"site_bans"`
	Generation          uint64               `json:"generation"`
}

func (b *ProxyPoolBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	data := snapshotData{
		Version:        snapshotVersion,
		Proxies:        make([]snapshotProxy, 0, len(b.proxies)),
		Quotas:         make(map[string]int, len(b.quotas)),
		Leases:         make([]Lease, 0, len(b.leases)),
		NextGeneration: b.nextGeneration,
		Reclaimed:      b.reclaimed,
		QuotaRejects:   b.quotaRejects,
	}
	for id, p := range b.proxies {
		siteBans := make(map[string]time.Time, len(p.SiteBans))
		for host, until := range p.SiteBans {
			siteBans[host] = until
		}
		data.Proxies = append(data.Proxies, snapshotProxy{
			ID:                  id,
			Host:                p.Host,
			Region:              p.Region,
			Score:               p.Score,
			ConsecutiveFailures: p.ConsecutiveFailures,
			BackoffUntil:        p.BackoffUntil,
			BannedUntil:         p.BannedUntil,
			SiteBans:            siteBans,
			Generation:          p.Generation,
		})
	}
	sort.Slice(data.Proxies, func(i, j int) bool { return data.Proxies[i].ID < data.Proxies[j].ID })
	for region, quota := range b.quotas {
		data.Quotas[region] = quota
	}
	for _, lease := range b.leases {
		data.Leases = append(data.Leases, lease)
	}
	sort.Slice(data.Leases, func(i, j int) bool { return data.Leases[i].ID < data.Leases[j].ID })

	return json.Marshal(data)
}

func (b *ProxyPoolBroker) Restore(data []byte) error {
	var snapshot snapshotData
	if len(data) == 0 || json.Unmarshal(data, &snapshot) != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.NextGeneration == 0 || snapshot.Reclaimed < 0 || snapshot.QuotaRejects < 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.Proxies) > b.cfg.MaxProxies {
		return ErrBadSnapshot
	}

	proxies := make(map[string]*proxyState, len(snapshot.Proxies))
	for _, saved := range snapshot.Proxies {
		if saved.ID == "" || saved.Host == "" || saved.Region == RegionAny {
			return ErrBadSnapshot
		}
		if _, ok := proxies[saved.ID]; ok {
			return ErrBadSnapshot
		}
		if saved.Score < 0 || saved.Score > 100 || saved.ConsecutiveFailures < 0 {
			return ErrBadSnapshot
		}
		if saved.Generation >= snapshot.NextGeneration {
			return ErrBadSnapshot
		}
		siteBans := make(map[string]time.Time, len(saved.SiteBans))
		for host, until := range saved.SiteBans {
			if strings.TrimSpace(host) == "" {
				return ErrBadSnapshot
			}
			siteBans[host] = until
		}
		proxies[saved.ID] = &proxyState{
			ID:                  saved.ID,
			Host:                saved.Host,
			Region:              saved.Region,
			Score:               saved.Score,
			ConsecutiveFailures: saved.ConsecutiveFailures,
			BackoffUntil:        saved.BackoffUntil,
			BannedUntil:         saved.BannedUntil,
			SiteBans:            siteBans,
			Generation:          saved.Generation,
		}
	}

	quotas := make(map[string]int, len(snapshot.Quotas))
	for region, quota := range snapshot.Quotas {
		if quota <= 0 {
			return ErrBadSnapshot
		}
		quotas[region] = quota
	}

	leases := make(map[string]Lease, len(snapshot.Leases))
	regionLeased := make(map[string]int)
	siteLeased := make(map[string]map[string]int)
	for _, lease := range snapshot.Leases {
		if lease.ID == "" || lease.Host == "" || lease.ProxyID == "" || lease.Generation == 0 {
			return ErrBadSnapshot
		}
		if lease.Generation >= snapshot.NextGeneration {
			return ErrBadSnapshot
		}
		if _, ok := leases[lease.ID]; ok {
			return ErrBadSnapshot
		}
		p, ok := proxies[lease.ProxyID]
		if !ok || p.Region != lease.Region || lease.ExpiresAt.IsZero() {
			return ErrBadSnapshot
		}
		count := 0
		if counts := siteLeased[lease.ProxyID]; counts != nil {
			count = counts[lease.Host]
		}
		if count >= b.cfg.MaxPerSite {
			return ErrBadSnapshot
		}
		leases[lease.ID] = lease
		regionLeased[string(lease.Region)]++
		if siteLeased[lease.ProxyID] == nil {
			siteLeased[lease.ProxyID] = make(map[string]int)
		}
		siteLeased[lease.ProxyID][lease.Host]++
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.proxies = proxies
	b.leases = leases
	b.quotas = quotas
	b.regionLeased = regionLeased
	b.siteLeased = siteLeased
	b.nextGeneration = snapshot.NextGeneration
	b.reclaimed = snapshot.Reclaimed
	b.quotaRejects = snapshot.QuotaRejects
	return nil
}

func (b *ProxyPoolBroker) quotaForLocked(region string) int {
	if quota, ok := b.quotas[region]; ok {
		return quota
	}
	return b.cfg.DefaultQuota
}

func (b *ProxyPoolBroker) siteCountsLocked(proxyID string) map[string]int {
	counts := b.siteLeased[proxyID]
	if counts == nil {
		counts = make(map[string]int)
		b.siteLeased[proxyID] = counts
	}
	return counts
}

func (b *ProxyPoolBroker) endLeaseLocked(lease Lease) {
	region := string(lease.Region)
	if b.regionLeased[region] <= 1 {
		delete(b.regionLeased, region)
	} else {
		b.regionLeased[region]--
	}
	if counts := b.siteLeased[lease.ProxyID]; counts != nil {
		if counts[lease.Host] <= 1 {
			delete(counts, lease.Host)
		} else {
			counts[lease.Host]--
		}
		if len(counts) == 0 {
			delete(b.siteLeased, lease.ProxyID)
		}
	}
	delete(b.leases, lease.ID)
}

func (b *ProxyPoolBroker) applyOutcomeLocked(p *proxyState, host string, outcome Outcome) {
	switch outcome {
	case OutcomeSuccess:
		p.Score = clampScore(p.Score + 4)
		p.ConsecutiveFailures = 0
		p.BackoffUntil = time.Time{}
	case OutcomeTimeout:
		p.Score = clampScore(p.Score - 8)
		b.recordFailureLocked(p)
	case OutcomeConnError:
		p.Score = clampScore(p.Score - 10)
		b.recordFailureLocked(p)
	case OutcomeBlocked:
		p.Score = clampScore(p.Score - 16)
		b.recordFailureLocked(p)
		p.SiteBans[host] = b.now.Add(b.cfg.SiteBan)
	}
}

func (b *ProxyPoolBroker) recordFailureLocked(p *proxyState) {
	p.ConsecutiveFailures++
	if p.ConsecutiveFailures < b.cfg.FailThreshold {
		return
	}

	d := b.cfg.BackoffBase
	for i := b.cfg.FailThreshold; i < p.ConsecutiveFailures && d < b.cfg.BackoffMax; i++ {
		if d > b.cfg.BackoffMax/2 {
			d = b.cfg.BackoffMax
		} else {
			d *= 2
		}
	}
	if d > b.cfg.BackoffMax {
		d = b.cfg.BackoffMax
	}
	p.BackoffUntil = b.now.Add(d)
}

func (b *ProxyPoolBroker) sameLease(a, c Lease) bool {
	return a.ID == c.ID &&
		a.ProxyID == c.ProxyID &&
		a.Host == c.Host &&
		a.Region == c.Region &&
		a.Generation == c.Generation &&
		a.ExpiresAt.Equal(c.ExpiresAt)
}

func clampScore(score int) int {
	if score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return score
}
