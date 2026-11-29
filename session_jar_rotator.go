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
	ErrSiteRequired  = errors.New("site id is required")
	ErrJarRequired   = errors.New("jar id is required")
	ErrInvalidScope  = errors.New("invalid jar scope")
	ErrSiteFull      = errors.New("site jar capacity reached")
	ErrJarLeased     = errors.New("jar is currently leased")
	ErrJarNotFound   = errors.New("jar not found")
	ErrNoJar         = errors.New("no available jar for scope")
	ErrLeaseNotFound = errors.New("lease not found")
	ErrSiteObserved  = errors.New("site is under observation")
	ErrKeyRequired   = errors.New("key is required")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// RotatorConfig bounds every site ledger.
type RotatorConfig struct {
	MaxJarsPerSite  int
	MaxKeysPerJar   int
	LeaseTTL        time.Duration
	FailureLimit    int
	IsolationPeriod time.Duration
}

// Scope is the origin a jar is bound to.
type Scope struct {
	Host   string
	Port   int
	Secure bool
}

// JarSpec is the caller supplied payload for one jar.
type JarSpec struct {
	ID    string
	Scope Scope
	TTL   time.Duration
}

// JarView is a read only projection of one jar.
type JarView struct {
	ID        string
	Site      string
	Scope     Scope
	KeyCount  int
	Failures  int
	Leased    bool
	Isolated  bool
	Remaining time.Duration
}

// Lease is the right to use one jar until it is released.
type Lease struct {
	Site      string
	JarID     string
	Token     string
	ExpiresIn time.Duration
}

// SiteStats summarises one site ledger.
type SiteStats struct {
	Site                string
	Jars                int
	Leased              int
	Isolated            int
	Observation         bool
	ConsecutiveFailures int
}

type jarState struct {
	id            string
	scope         Scope
	expiresAt     time.Time
	lastUsed      time.Time
	failures      int
	isolatedUntil time.Time
	keys          map[string]string
	keyOrder      []string
	leaseToken    string
	leaseExpires  time.Time
}

type siteLedger struct {
	jars                map[string]*jarState
	consecutiveFailures int
	observation         bool
}

// SessionJarRotator hands out per site session jars under time bound leases.
type SessionJarRotator struct {
	mu        sync.Mutex
	cfg       RotatorConfig
	now       time.Time
	sites     map[string]*siteLedger
	nextToken uint64
}

func NewSessionJarRotator(cfg RotatorConfig) *SessionJarRotator {
	return &SessionJarRotator{
		cfg:   cfg,
		now:   time.Now(),
		sites: make(map[string]*siteLedger),
	}
}

func (r *SessionJarRotator) SetNow(now time.Time) {
	r.mu.Lock()
	r.now = now
	r.mu.Unlock()
}

func (r *SessionJarRotator) Upsert(site string, spec JarSpec) (JarView, error) {
	if !validSite(site) {
		return JarView{}, ErrSiteRequired
	}
	if !validID(spec.ID) {
		return JarView{}, ErrJarRequired
	}
	if !validScope(spec.Scope) {
		return JarView{}, ErrInvalidScope
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ledger := r.sites[site]
	if ledger != nil {
		if existing := ledger.jars[spec.ID]; existing != nil {
			if existing.leaseToken != "" {
				return JarView{}, ErrJarLeased
			}
			r.resetJarLocked(existing, spec)
			return r.jarViewLocked(site, existing), nil
		}
	}

	if ledger == nil {
		if r.cfg.MaxJarsPerSite <= 0 {
			return JarView{}, ErrSiteFull
		}
		ledger = &siteLedger{jars: make(map[string]*jarState)}
	} else if len(ledger.jars) >= r.cfg.MaxJarsPerSite {
		victim := r.evictionCandidateLocked(ledger)
		if victim == nil {
			return JarView{}, ErrSiteFull
		}
		delete(ledger.jars, victim.id)
	}

	jar := &jarState{
		id:        spec.ID,
		scope:     spec.Scope,
		expiresAt: r.now.Add(spec.TTL),
		lastUsed:  r.now,
		keys:      make(map[string]string),
	}
	ledger.jars[jar.id] = jar
	r.sites[site] = ledger
	return r.jarViewLocked(site, jar), nil
}

func (r *SessionJarRotator) Lease(site string, scope Scope) (Lease, error) {
	if !validSite(site) {
		return Lease{}, ErrSiteRequired
	}
	if !validScope(scope) {
		return Lease{}, ErrInvalidScope
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ledger := r.sites[site]
	if ledger == nil {
		return Lease{}, ErrNoJar
	}
	if ledger.observation {
		for _, jar := range ledger.jars {
			if jar.leaseToken != "" {
				return Lease{}, ErrSiteObserved
			}
		}
	}

	jar := r.leaseCandidateLocked(ledger, scope)
	if jar == nil {
		return Lease{}, ErrNoJar
	}

	r.nextToken++
	jar.leaseToken = fmt.Sprintf("%s|%s|%d", site, jar.id, r.nextToken)
	jar.leaseExpires = r.now.Add(r.cfg.LeaseTTL)
	jar.lastUsed = r.now

	return Lease{
		Site:      site,
		JarID:     jar.id,
		Token:     jar.leaseToken,
		ExpiresIn: r.cfg.LeaseTTL,
	}, nil
}

func (r *SessionJarRotator) Renew(lease Lease) (Lease, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	jar, err := r.activeLeaseLocked(lease)
	if err != nil {
		return Lease{}, err
	}

	jar.leaseExpires = r.now.Add(r.cfg.LeaseTTL)
	jar.lastUsed = r.now
	return Lease{
		Site:      lease.Site,
		JarID:     jar.id,
		Token:     jar.leaseToken,
		ExpiresIn: r.cfg.LeaseTTL,
	}, nil
}

func (r *SessionJarRotator) Release(lease Lease, ok bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	jar, ledger, err := r.heldLeaseLocked(lease)
	if err != nil {
		return err
	}

	jar.leaseToken = ""
	jar.leaseExpires = time.Time{}
	jar.lastUsed = r.now

	if ok {
		jar.failures = 0
		jar.isolatedUntil = time.Time{}
		ledger.consecutiveFailures = 0
		ledger.observation = false
	} else {
		jar.failures++
		ledger.consecutiveFailures++
		if jar.failures >= r.cfg.FailureLimit {
			jar.isolatedUntil = r.now.Add(r.cfg.IsolationPeriod)
		}
		if ledger.consecutiveFailures >= r.cfg.FailureLimit {
			ledger.observation = true
		}
	}

	if !r.now.Before(jar.expiresAt) {
		delete(ledger.jars, jar.id)
	}
	return nil
}

func (r *SessionJarRotator) PutKey(lease Lease, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	jar, err := r.activeLeaseLocked(lease)
	if err != nil {
		return err
	}
	if !validID(key) {
		return ErrKeyRequired
	}

	if _, exists := jar.keys[key]; exists {
		jar.keys[key] = value
		jar.keyOrder = moveToKeyEnd(jar.keyOrder, key)
		return nil
	}

	if r.cfg.MaxKeysPerJar <= 0 {
		return nil
	}
	for len(jar.keyOrder) >= r.cfg.MaxKeysPerJar {
		victim := jar.keyOrder[0]
		jar.keyOrder = jar.keyOrder[1:]
		delete(jar.keys, victim)
	}
	jar.keys[key] = value
	jar.keyOrder = append(jar.keyOrder, key)
	return nil
}

func (r *SessionJarRotator) Keys(lease Lease) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	jar, err := r.activeLeaseLocked(lease)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(jar.keys))
	for key, value := range jar.keys {
		out[key] = value
	}
	return out, nil
}

func (r *SessionJarRotator) Invalidate(site, jarID string) error {
	if !validSite(site) {
		return ErrSiteRequired
	}
	if !validID(jarID) {
		return ErrJarRequired
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ledger := r.sites[site]
	if ledger == nil {
		return ErrJarNotFound
	}
	if _, ok := ledger.jars[jarID]; !ok {
		return ErrJarNotFound
	}
	delete(ledger.jars, jarID)
	return nil
}

func (r *SessionJarRotator) Jar(site, jarID string) (JarView, bool) {
	if !validSite(site) || !validID(jarID) {
		return JarView{}, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ledger := r.sites[site]
	if ledger == nil {
		return JarView{}, false
	}
	jar := ledger.jars[jarID]
	if jar == nil {
		return JarView{}, false
	}
	return r.jarViewLocked(site, jar), true
}

func (r *SessionJarRotator) Stats(site string) (SiteStats, error) {
	if !validSite(site) {
		return SiteStats{}, ErrSiteRequired
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	stats := SiteStats{Site: site}
	ledger := r.sites[site]
	if ledger == nil {
		return stats, nil
	}
	stats.Jars = len(ledger.jars)
	stats.Observation = ledger.observation
	stats.ConsecutiveFailures = ledger.consecutiveFailures
	for _, jar := range ledger.jars {
		if jar.leaseToken != "" {
			stats.Leased++
		}
		if r.now.Before(jar.isolatedUntil) {
			stats.Isolated++
		}
	}
	return stats, nil
}

func (r *SessionJarRotator) Purge() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	removed := 0
	for _, ledger := range r.sites {
		for id, jar := range ledger.jars {
			if jar.leaseToken == "" && !r.now.Before(jar.expiresAt) {
				delete(ledger.jars, id)
				removed++
			}
		}
	}
	return removed
}

func (r *SessionJarRotator) ScopeMatches(jar, want Scope) bool {
	if !validScope(jar) || !validScope(want) {
		return false
	}
	if jar.Port != want.Port || jar.Secure != want.Secure {
		return false
	}

	jarHost := canonicalHost(jar.Host)
	wantHost := canonicalHost(want.Host)
	if jarHost == "" || wantHost == "" {
		return false
	}
	return wantHost == jarHost || strings.HasSuffix(wantHost, "."+jarHost)
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version   int            `json:"version"`
	NextToken uint64         `json:"next_token"`
	Sites     []snapshotSite `json:"sites"`
}

type snapshotSite struct {
	Site                string        `json:"site"`
	ConsecutiveFailures int           `json:"consecutive_failures"`
	Observation         bool          `json:"observation"`
	Jars                []snapshotJar `json:"jars"`
}

type snapshotJar struct {
	ID             string        `json:"id"`
	Scope          Scope         `json:"scope"`
	Remaining      int64         `json:"remaining"`
	LastUsedAgo    int64         `json:"last_used_ago"`
	Failures       int           `json:"failures"`
	IsolatedFor    int64         `json:"isolated_for"`
	Keys           []snapshotKey `json:"keys"`
	LeaseToken     string        `json:"lease_token"`
	LeaseRemaining int64         `json:"lease_remaining"`
}

type snapshotKey struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (r *SessionJarRotator) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	payload := snapshotPayload{
		Version:   snapshotVersion,
		NextToken: r.nextToken,
		Sites:     make([]snapshotSite, 0, len(r.sites)),
	}
	siteNames := make([]string, 0, len(r.sites))
	for site := range r.sites {
		siteNames = append(siteNames, site)
	}
	sort.Strings(siteNames)

	for _, site := range siteNames {
		ledger := r.sites[site]
		siteSnapshot := snapshotSite{
			Site:                site,
			ConsecutiveFailures: ledger.consecutiveFailures,
			Observation:         ledger.observation,
			Jars:                make([]snapshotJar, 0, len(ledger.jars)),
		}
		jarIDs := make([]string, 0, len(ledger.jars))
		for id := range ledger.jars {
			jarIDs = append(jarIDs, id)
		}
		sort.Strings(jarIDs)
		for _, id := range jarIDs {
			jar := ledger.jars[id]
			lastUsedAgo := r.now.Sub(jar.lastUsed)
			if lastUsedAgo < 0 {
				lastUsedAgo = 0
			}
			isolatedFor := jar.isolatedUntil.Sub(r.now)
			if isolatedFor < 0 {
				isolatedFor = 0
			}
			leaseRemaining := int64(0)
			if jar.leaseToken != "" {
				leaseRemaining = int64(jar.leaseExpires.Sub(r.now))
			}
			keys := make([]snapshotKey, 0, len(jar.keys))
			seen := make(map[string]struct{}, len(jar.keys))
			for _, key := range jar.keyOrder {
				value, ok := jar.keys[key]
				if !ok {
					continue
				}
				if _, duplicate := seen[key]; duplicate {
					continue
				}
				seen[key] = struct{}{}
				keys = append(keys, snapshotKey{Key: key, Value: value})
			}
			if len(seen) != len(jar.keys) {
				extra := make([]string, 0, len(jar.keys)-len(seen))
				for key := range jar.keys {
					if _, ok := seen[key]; !ok {
						extra = append(extra, key)
					}
				}
				sort.Strings(extra)
				for _, key := range extra {
					keys = append(keys, snapshotKey{Key: key, Value: jar.keys[key]})
				}
			}
			siteSnapshot.Jars = append(siteSnapshot.Jars, snapshotJar{
				ID:             jar.id,
				Scope:          jar.scope,
				Remaining:      int64(jar.expiresAt.Sub(r.now)),
				LastUsedAgo:    int64(lastUsedAgo),
				Failures:       jar.failures,
				IsolatedFor:    int64(isolatedFor),
				Keys:           keys,
				LeaseToken:     jar.leaseToken,
				LeaseRemaining: leaseRemaining,
			})
		}
		payload.Sites = append(payload.Sites, siteSnapshot)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (r *SessionJarRotator) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	seenSites := make(map[string]struct{}, len(payload.Sites))
	for _, site := range payload.Sites {
		if !validSite(site.Site) || site.ConsecutiveFailures < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := seenSites[site.Site]; duplicate {
			return ErrBadSnapshot
		}
		seenSites[site.Site] = struct{}{}
		if len(site.Jars) > r.cfg.MaxJarsPerSite {
			return ErrBadSnapshot
		}

		seenJars := make(map[string]struct{}, len(site.Jars))
		for _, jar := range site.Jars {
			if !validID(jar.ID) || !validScope(jar.Scope) || jar.Failures < 0 {
				return ErrBadSnapshot
			}
			if jar.LastUsedAgo < 0 || jar.IsolatedFor < 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := seenJars[jar.ID]; duplicate {
				return ErrBadSnapshot
			}
			seenJars[jar.ID] = struct{}{}
			if len(jar.Keys) > r.cfg.MaxKeysPerJar {
				return ErrBadSnapshot
			}
			if jar.LeaseToken == "" && jar.LeaseRemaining != 0 {
				return ErrBadSnapshot
			}
			if jar.LeaseToken != "" && r.cfg.LeaseTTL >= 0 && jar.LeaseRemaining > int64(r.cfg.LeaseTTL) {
				return ErrBadSnapshot
			}
			if r.cfg.IsolationPeriod >= 0 && jar.IsolatedFor > int64(r.cfg.IsolationPeriod) {
				return ErrBadSnapshot
			}

			seenKeys := make(map[string]struct{}, len(jar.Keys))
			for _, key := range jar.Keys {
				if !validID(key.Key) {
					return ErrBadSnapshot
				}
				if _, duplicate := seenKeys[key.Key]; duplicate {
					return ErrBadSnapshot
				}
				seenKeys[key.Key] = struct{}{}
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now
	restored := make(map[string]*siteLedger, len(payload.Sites))
	for _, site := range payload.Sites {
		ledger := &siteLedger{
			jars:                make(map[string]*jarState, len(site.Jars)),
			consecutiveFailures: site.ConsecutiveFailures,
			observation:         site.Observation,
		}
		for _, snapshot := range site.Jars {
			jar := &jarState{
				id:            snapshot.ID,
				scope:         snapshot.Scope,
				expiresAt:     now.Add(time.Duration(snapshot.Remaining)),
				lastUsed:      now.Add(-time.Duration(snapshot.LastUsedAgo)),
				failures:      snapshot.Failures,
				isolatedUntil: now.Add(time.Duration(snapshot.IsolatedFor)),
				keys:          make(map[string]string, len(snapshot.Keys)),
				keyOrder:      make([]string, 0, len(snapshot.Keys)),
			}
			for _, key := range snapshot.Keys {
				jar.keys[key.Key] = key.Value
				jar.keyOrder = append(jar.keyOrder, key.Key)
			}
			if snapshot.LeaseToken != "" {
				jar.leaseToken = snapshot.LeaseToken
				jar.leaseExpires = now.Add(time.Duration(snapshot.LeaseRemaining))
			}
			ledger.jars[jar.id] = jar
		}
		restored[site.Site] = ledger
	}

	r.sites = restored
	r.nextToken = payload.NextToken
	return nil
}

func validSite(site string) bool {
	return strings.TrimSpace(site) != ""
}

func validID(id string) bool {
	return strings.TrimSpace(id) != ""
}

func validScope(scope Scope) bool {
	return strings.TrimSpace(scope.Host) != ""
}

func canonicalHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	return strings.TrimSuffix(host, ".")
}

func moveToKeyEnd(order []string, key string) []string {
	for index, existing := range order {
		if existing == key {
			copy(order[index:], order[index+1:])
			order[len(order)-1] = key
			return order
		}
	}
	return append(order, key)
}

func (r *SessionJarRotator) resetJarLocked(jar *jarState, spec JarSpec) {
	jar.scope = spec.Scope
	jar.expiresAt = r.now.Add(spec.TTL)
	jar.lastUsed = r.now
	jar.failures = 0
	jar.isolatedUntil = time.Time{}
	jar.keys = make(map[string]string)
	jar.keyOrder = nil
	jar.leaseToken = ""
	jar.leaseExpires = time.Time{}
}

func (r *SessionJarRotator) evictionCandidateLocked(ledger *siteLedger) *jarState {
	var victim *jarState
	for _, jar := range ledger.jars {
		if jar.leaseToken != "" || r.now.Before(jar.isolatedUntil) {
			continue
		}
		if victim == nil || lessRecentlyUsed(jar, victim) {
			victim = jar
		}
	}
	return victim
}

func (r *SessionJarRotator) leaseCandidateLocked(ledger *siteLedger, scope Scope) *jarState {
	var candidate *jarState
	for _, jar := range ledger.jars {
		if jar.leaseToken != "" || r.now.Before(jar.isolatedUntil) || !r.now.Before(jar.expiresAt) {
			continue
		}
		if !r.ScopeMatches(jar.scope, scope) {
			continue
		}
		if candidate == nil || lessRecentlyUsed(jar, candidate) {
			candidate = jar
		}
	}
	return candidate
}

func lessRecentlyUsed(left, right *jarState) bool {
	if left.lastUsed.Before(right.lastUsed) {
		return true
	}
	if left.lastUsed.Equal(right.lastUsed) {
		return left.id < right.id
	}
	return false
}

func (r *SessionJarRotator) activeLeaseLocked(lease Lease) (*jarState, error) {
	jar, _, err := r.findLeaseLocked(lease)
	if err != nil {
		return nil, err
	}
	if !r.now.Before(jar.expiresAt) || !r.now.Before(jar.leaseExpires) {
		return nil, ErrLeaseNotFound
	}
	return jar, nil
}

func (r *SessionJarRotator) heldLeaseLocked(lease Lease) (*jarState, *siteLedger, error) {
	return r.findLeaseLocked(lease)
}

func (r *SessionJarRotator) findLeaseLocked(lease Lease) (*jarState, *siteLedger, error) {
	if !validSite(lease.Site) {
		return nil, nil, ErrSiteRequired
	}
	if !validID(lease.JarID) {
		return nil, nil, ErrJarRequired
	}
	if lease.Token == "" {
		return nil, nil, ErrLeaseNotFound
	}
	ledger := r.sites[lease.Site]
	if ledger == nil {
		return nil, nil, ErrLeaseNotFound
	}
	jar := ledger.jars[lease.JarID]
	if jar == nil || jar.leaseToken == "" || jar.leaseToken != lease.Token {
		return nil, nil, ErrLeaseNotFound
	}
	return jar, ledger, nil
}

func (r *SessionJarRotator) jarViewLocked(site string, jar *jarState) JarView {
	remaining := jar.expiresAt.Sub(r.now)
	if remaining < 0 {
		remaining = 0
	}
	return JarView{
		ID:        jar.id,
		Site:      site,
		Scope:     jar.scope,
		KeyCount:  len(jar.keys),
		Failures:  jar.failures,
		Leased:    jar.leaseToken != "",
		Isolated:  r.now.Before(jar.isolatedUntil),
		Remaining: remaining,
	}
}
