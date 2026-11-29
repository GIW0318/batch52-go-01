package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidToken        = errors.New("invalid access token")
	ErrInvalidAudience     = errors.New("invalid audience")
	ErrNoUpstream          = errors.New("introspection upstream not configured")
	ErrInvalidTokenType    = errors.New("invalid token type")
	ErrInvalidTTL          = errors.New("invalid cache ttl")
	ErrInvalidScope        = errors.New("invalid revocation epoch scope")
	ErrUpstreamUnavailable = errors.New("introspection upstream unavailable")
	ErrBadSnapshot         = errors.New("malformed introspection cache snapshot")
)

const (
	ScopeIssuer = "issuer"
	ScopeClient = "client"

	SourceCache    = "cache"
	SourceUpstream = "upstream"

	snapshotMagic   = "introspection-cache-guard"
	snapshotVersion = 1
)

// GuardConfig holds the cache budget and the negative caching window.
type GuardConfig struct {
	MaxEntries             int
	DefaultTTL             time.Duration
	NegativeTTL            time.Duration
	MaxConsecutiveFailures int
}

// Verdict is the cached decision of the upstream introspection service.
type Verdict struct {
	TokenDigest string
	Audience    string
	Issuer      string
	ClientID    string
	Subject     string
	Active      bool
	Negative    bool
	Undecidable bool
	Epoch       uint64
	ExpiresAt   time.Time
	CachedUntil time.Time
	Source      string
}

// Stats is the cumulative accounting of the guard.
type Stats struct {
	Entries         int
	NegativeEntries int
	Hits            int
	Misses          int
	UpstreamCalls   int
	Shared          int
	Evictions       int
	Failures        int
}

type cacheKey struct {
	digest   string
	audience string
}

type cacheEntry struct {
	verdict     Verdict
	issuerEpoch uint64
	clientEpoch uint64
	sequence    uint64
}

func (e *cacheEntry) epochRank() uint64 {
	return verdictEpoch(e.issuerEpoch, e.clientEpoch)
}

type epochKey struct {
	scope string
	id    string
}

type flightCall struct {
	done      chan struct{}
	verdict   Verdict
	err       error
	fromCache bool
}

// IntrospectionCacheGuard caches upstream verdicts and gates revalidation.
type IntrospectionCacheGuard struct {
	mu sync.Mutex

	cfg            GuardConfig
	now            time.Time
	ttls           map[string]time.Duration
	shards         map[string]map[cacheKey]*cacheEntry
	entries        int
	negative       int
	epochs         map[epochKey]uint64
	sequence       uint64
	hits           int
	misses         int
	upstreamCalls  int
	evictions      int
	failures       int
	circuitOpen    bool
	circuitRetryAt time.Time

	upstreamMu sync.RWMutex
	upstream   func(token, audience string) (Verdict, error)

	flightsMu sync.Mutex
	flights   map[cacheKey]*flightCall
	shared    atomic.Int64
}

func NewIntrospectionCacheGuard(cfg GuardConfig) *IntrospectionCacheGuard {
	cfg = normalizeConfig(cfg)
	return &IntrospectionCacheGuard{
		cfg:     cfg,
		now:     time.Now(),
		ttls:    make(map[string]time.Duration),
		shards:  make(map[string]map[cacheKey]*cacheEntry),
		epochs:  make(map[epochKey]uint64),
		flights: make(map[cacheKey]*flightCall),
	}
}

func normalizeConfig(cfg GuardConfig) GuardConfig {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 1024
	}
	if cfg.DefaultTTL <= 0 {
		cfg.DefaultTTL = time.Minute
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = 15 * time.Second
	}
	if cfg.MaxConsecutiveFailures <= 0 {
		cfg.MaxConsecutiveFailures = 3
	}
	return cfg
}

func (g *IntrospectionCacheGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

func (g *IntrospectionCacheGuard) SetUpstream(fn func(token, audience string) (Verdict, error)) {
	g.upstreamMu.Lock()
	g.upstream = fn
	g.upstreamMu.Unlock()

	g.mu.Lock()
	g.failures = 0
	g.circuitOpen = false
	g.circuitRetryAt = time.Time{}
	g.mu.Unlock()
}

func (g *IntrospectionCacheGuard) SetTTL(tokenType string, d time.Duration) error {
	if strings.TrimSpace(tokenType) == "" {
		return ErrInvalidTokenType
	}
	if d <= 0 {
		return ErrInvalidTTL
	}
	g.mu.Lock()
	g.ttls[tokenType] = d
	g.mu.Unlock()
	return nil
}

func (g *IntrospectionCacheGuard) Introspect(token, audience string) (Verdict, error) {
	if strings.TrimSpace(token) == "" {
		return Verdict{}, ErrInvalidToken
	}
	if strings.TrimSpace(audience) == "" {
		return Verdict{}, ErrInvalidAudience
	}
	fn := g.getUpstream()
	if fn == nil {
		return Verdict{}, ErrNoUpstream
	}

	digest := tokenDigest(token)
	key := cacheKey{digest: digest, audience: audience}

	g.flightsMu.Lock()
	if call := g.flights[key]; call != nil {
		g.flightsMu.Unlock()
		<-call.done
		if call.fromCache {
			g.mu.Lock()
			g.hits++
			g.mu.Unlock()
		} else {
			g.shared.Add(1)
		}
		return call.verdict, call.err
	}
	call := &flightCall{done: make(chan struct{})}
	g.flights[key] = call
	g.flightsMu.Unlock()

	g.mu.Lock()
	verdict, err, fromCache := g.introspectLocked(fn, token, audience, digest)
	call.verdict = verdict
	call.err = err
	call.fromCache = fromCache
	g.finishFlightLocked(key, call)
	g.mu.Unlock()
	return verdict, err
}

func (g *IntrospectionCacheGuard) getUpstream() func(token, audience string) (Verdict, error) {
	g.upstreamMu.RLock()
	defer g.upstreamMu.RUnlock()
	return g.upstream
}

func (g *IntrospectionCacheGuard) finishFlightLocked(key cacheKey, call *flightCall) {
	g.flightsMu.Lock()
	if g.flights[key] == call {
		delete(g.flights, key)
	}
	close(call.done)
	g.flightsMu.Unlock()
}

func (g *IntrospectionCacheGuard) introspectLocked(
	fn func(token, audience string) (Verdict, error),
	token, audience, digest string,
) (Verdict, error, bool) {
	key := cacheKey{digest: digest, audience: audience}
	if entry, ok := g.findEntryLocked(key); ok {
		if g.entryUsableLocked(entry) {
			g.hits++
			verdict := entry.verdict
			verdict.Source = SourceCache
			verdict.Epoch = verdictEpoch(entry.issuerEpoch, entry.clientEpoch)
			return verdict, nil, true
		}
		g.removeKeyLocked(key)
	}

	now := g.now
	if g.circuitOpen && now.Before(g.circuitRetryAt) {
		g.misses++
		return undecidableVerdict(digest, audience), ErrUpstreamUnavailable, false
	}

	g.misses++
	g.upstreamCalls++
	verdict, err := fn(token, audience)
	if err != nil {
		g.recordFailureLocked(now)
		if g.circuitOpen {
			return undecidableVerdict(digest, audience), ErrUpstreamUnavailable, false
		}
		return Verdict{}, err, false
	}
	if verdict.Undecidable {
		g.recordFailureLocked(now)
		return undecidableVerdict(digest, audience), ErrUpstreamUnavailable, false
	}

	g.failures = 0
	g.circuitOpen = false
	g.circuitRetryAt = time.Time{}

	issuerEpoch := g.epochs[epochKey{scope: ScopeIssuer, id: verdict.Issuer}]
	clientEpoch := g.epochs[epochKey{scope: ScopeClient, id: verdict.ClientID}]

	verdict.TokenDigest = digest
	verdict.Audience = audience
	verdict.Negative = !verdict.Active
	verdict.Source = SourceUpstream
	verdict.Epoch = verdictEpoch(issuerEpoch, clientEpoch)
	verdict.CachedUntil = g.cachedUntilLocked(token, verdict, now)

	if now.Before(verdict.CachedUntil) {
		g.putEntryLocked(key, &cacheEntry{
			verdict:     verdict,
			issuerEpoch: issuerEpoch,
			clientEpoch: clientEpoch,
		})
	}
	return verdict, nil, false
}

func (g *IntrospectionCacheGuard) recordFailureLocked(now time.Time) {
	g.failures++
	if g.failures >= g.cfg.MaxConsecutiveFailures {
		g.circuitOpen = true
		g.circuitRetryAt = now.Add(g.cfg.DefaultTTL)
	}
}

func undecidableVerdict(digest, audience string) Verdict {
	return Verdict{
		TokenDigest: digest,
		Audience:    audience,
		Undecidable: true,
		Source:      SourceUpstream,
	}
}

func (g *IntrospectionCacheGuard) cachedUntilLocked(token string, verdict Verdict, now time.Time) time.Time {
	var ttl time.Duration
	if verdict.Active {
		tokenType := tokenType(token)
		if configured, ok := g.ttls[tokenType]; ok {
			ttl = configured
		} else {
			ttl = g.cfg.DefaultTTL
		}
	} else {
		ttl = g.cfg.NegativeTTL
	}
	until := now.Add(ttl)
	if !verdict.ExpiresAt.IsZero() && verdict.ExpiresAt.Before(until) {
		until = verdict.ExpiresAt
	}
	return until
}

func tokenType(token string) string {
	if dot := strings.IndexByte(token, '.'); dot >= 0 {
		return token[:dot]
	}
	return token
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func verdictEpoch(issuerEpoch, clientEpoch uint64) uint64 {
	if issuerEpoch > clientEpoch {
		return issuerEpoch
	}
	return clientEpoch
}

func (g *IntrospectionCacheGuard) entryUsableLocked(entry *cacheEntry) bool {
	if !g.now.Before(entry.verdict.CachedUntil) {
		return false
	}
	issuerEpoch := g.epochs[epochKey{scope: ScopeIssuer, id: entry.verdict.Issuer}]
	clientEpoch := g.epochs[epochKey{scope: ScopeClient, id: entry.verdict.ClientID}]
	return entry.issuerEpoch == issuerEpoch && entry.clientEpoch == clientEpoch
}

func (g *IntrospectionCacheGuard) findEntryLocked(key cacheKey) (*cacheEntry, bool) {
	for _, shard := range g.shards {
		if entry, ok := shard[key]; ok {
			return entry, true
		}
	}
	return nil, false
}

func (g *IntrospectionCacheGuard) putEntryLocked(key cacheKey, entry *cacheEntry) {
	g.removeKeyLocked(key)

	if g.entries >= g.cfg.MaxEntries {
		g.removeExpiredLocked(g.now)
	}
	for g.entries >= g.cfg.MaxEntries {
		if !g.evictOldestLocked() {
			break
		}
	}

	entry.sequence = g.sequence + 1
	g.sequence = entry.sequence

	issuer := entry.verdict.Issuer
	shard := g.shards[issuer]
	if shard == nil {
		shard = make(map[cacheKey]*cacheEntry)
		g.shards[issuer] = shard
	}
	shard[key] = entry
	g.entries++
	if entry.verdict.Negative {
		g.negative++
	}
}

func (g *IntrospectionCacheGuard) removeKeyLocked(key cacheKey) {
	for issuer, shard := range g.shards {
		if entry, ok := shard[key]; ok {
			delete(shard, key)
			g.entries--
			if entry.verdict.Negative {
				g.negative--
			}
			if len(shard) == 0 {
				delete(g.shards, issuer)
			}
			return
		}
	}
}

func (g *IntrospectionCacheGuard) removeExpiredLocked(now time.Time) {
	for issuer, shard := range g.shards {
		for key, entry := range shard {
			if !now.Before(entry.verdict.CachedUntil) {
				delete(shard, key)
				g.entries--
				if entry.verdict.Negative {
					g.negative--
				}
			}
		}
		if len(shard) == 0 {
			delete(g.shards, issuer)
		}
	}
}

func (g *IntrospectionCacheGuard) evictOldestLocked() bool {
	var (
		chosenIssuer string
		chosenKey    cacheKey
		chosen       *cacheEntry
	)
	for issuer, shard := range g.shards {
		for key, entry := range shard {
			if chosen == nil ||
				entry.epochRank() < chosen.epochRank() ||
				(entry.epochRank() == chosen.epochRank() && entry.sequence < chosen.sequence) {
				chosenIssuer = issuer
				chosenKey = key
				chosen = entry
			}
		}
	}
	if chosen == nil {
		return false
	}
	shard := g.shards[chosenIssuer]
	delete(shard, chosenKey)
	g.entries--
	if chosen.verdict.Negative {
		g.negative--
	}
	if len(shard) == 0 {
		delete(g.shards, chosenIssuer)
	}
	g.evictions++
	return true
}

func (g *IntrospectionCacheGuard) Lookup(token, audience string) (Verdict, bool) {
	if strings.TrimSpace(token) == "" || strings.TrimSpace(audience) == "" {
		return Verdict{}, false
	}
	key := cacheKey{digest: tokenDigest(token), audience: audience}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.findEntryLocked(key)
	if !ok {
		return Verdict{}, false
	}
	if !g.entryUsableLocked(entry) {
		g.removeKeyLocked(key)
		return Verdict{}, false
	}
	verdict := entry.verdict
	verdict.Source = SourceCache
	verdict.Epoch = verdictEpoch(entry.issuerEpoch, entry.clientEpoch)
	return verdict, true
}

func (g *IntrospectionCacheGuard) InvalidateByToken(token string) int {
	if strings.TrimSpace(token) == "" {
		return 0
	}
	digest := tokenDigest(token)
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for issuer, shard := range g.shards {
		for key, entry := range shard {
			if key.digest != digest {
				continue
			}
			delete(shard, key)
			g.entries--
			if entry.verdict.Negative {
				g.negative--
			}
			removed++
		}
		if len(shard) == 0 {
			delete(g.shards, issuer)
		}
	}
	return removed
}

func (g *IntrospectionCacheGuard) BumpEpoch(scope, id string) (uint64, error) {
	if scope != ScopeIssuer && scope != ScopeClient {
		return 0, ErrInvalidScope
	}
	if strings.TrimSpace(id) == "" {
		return 0, ErrInvalidScope
	}

	key := epochKey{scope: scope, id: id}
	g.mu.Lock()
	epoch := g.epochs[key] + 1
	g.epochs[key] = epoch
	g.mu.Unlock()
	return epoch, nil
}

func (g *IntrospectionCacheGuard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return Stats{
		Entries:         g.entries,
		NegativeEntries: g.negative,
		Hits:            g.hits,
		Misses:          g.misses,
		UpstreamCalls:   g.upstreamCalls,
		Shared:          int(g.shared.Load()),
		Evictions:       g.evictions,
		Failures:        g.failures,
	}
}

func (g *IntrospectionCacheGuard) Sweep(now time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	removed := 0
	for issuer, shard := range g.shards {
		for key, entry := range shard {
			if !now.Before(entry.verdict.CachedUntil) {
				delete(shard, key)
				g.entries--
				if entry.verdict.Negative {
					g.negative--
				}
				removed++
			}
		}
		if len(shard) == 0 {
			delete(g.shards, issuer)
		}
	}
	return removed
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Epochs  []snapshotEpoch `json:"epochs"`
	Entries []snapshotEntry `json:"entries"`
}

type snapshotEpoch struct {
	Scope string `json:"scope"`
	ID    string `json:"id"`
	Epoch uint64 `json:"epoch"`
}

type snapshotEntry struct {
	Verdict     Verdict `json:"verdict"`
	IssuerEpoch uint64  `json:"issuer_epoch"`
	ClientEpoch uint64  `json:"client_epoch"`
	Sequence    uint64  `json:"sequence"`
}

func (g *IntrospectionCacheGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	state := snapshotState{
		Epochs:  make([]snapshotEpoch, 0, len(g.epochs)),
		Entries: make([]snapshotEntry, 0, g.entries),
	}
	for key, epoch := range g.epochs {
		state.Epochs = append(state.Epochs, snapshotEpoch{Scope: key.scope, ID: key.id, Epoch: epoch})
	}
	for _, shard := range g.shards {
		for _, entry := range shard {
			state.Entries = append(state.Entries, snapshotEntry{
				Verdict:     entry.verdict,
				IssuerEpoch: entry.issuerEpoch,
				ClientEpoch: entry.clientEpoch,
				Sequence:    entry.sequence,
			})
		}
	}
	g.mu.Unlock()

	sort.Slice(state.Epochs, func(i, j int) bool {
		if state.Epochs[i].Scope != state.Epochs[j].Scope {
			return state.Epochs[i].Scope < state.Epochs[j].Scope
		}
		return state.Epochs[i].ID < state.Epochs[j].ID
	})
	sort.Slice(state.Entries, func(i, j int) bool {
		left, right := state.Entries[i], state.Entries[j]
		if left.Verdict.Audience != right.Verdict.Audience {
			return left.Verdict.Audience < right.Verdict.Audience
		}
		if left.Verdict.TokenDigest != right.Verdict.TokenDigest {
			return left.Verdict.TokenDigest < right.Verdict.TokenDigest
		}
		return left.Sequence < right.Sequence
	})

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

func (g *IntrospectionCacheGuard) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	epochs := make(map[epochKey]uint64, len(state.Epochs))
	for _, item := range state.Epochs {
		if item.Scope != ScopeIssuer && item.Scope != ScopeClient {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(item.ID) == "" {
			return ErrBadSnapshot
		}
		key := epochKey{scope: item.Scope, id: item.ID}
		if _, exists := epochs[key]; exists {
			return ErrBadSnapshot
		}
		epochs[key] = item.Epoch
	}

	type restoredEntry struct {
		key   cacheKey
		entry cacheEntry
	}
	restored := make([]restoredEntry, 0, len(state.Entries))
	seen := make(map[cacheKey]struct{}, len(state.Entries))
	var maxSequence uint64
	for _, item := range state.Entries {
		if !validDigest(item.Verdict.TokenDigest) || strings.TrimSpace(item.Verdict.Audience) == "" {
			return ErrBadSnapshot
		}
		key := cacheKey{digest: item.Verdict.TokenDigest, audience: item.Verdict.Audience}
		if _, exists := seen[key]; exists {
			return ErrBadSnapshot
		}
		seen[key] = struct{}{}
		verdict := item.Verdict
		if verdict.Negative != !verdict.Active || verdict.Undecidable {
			return ErrBadSnapshot
		}
		verdict.Negative = !verdict.Active
		restored = append(restored, restoredEntry{
			key: key,
			entry: cacheEntry{
				verdict:     verdict,
				issuerEpoch: item.IssuerEpoch,
				clientEpoch: item.ClientEpoch,
				sequence:    item.Sequence,
			},
		})
	}

	dropped := 0
	if len(restored) > g.cfg.MaxEntries {
		sort.Slice(restored, func(i, j int) bool {
			left, right := restored[i].entry, restored[j].entry
			if left.epochRank() != right.epochRank() {
				return left.epochRank() < right.epochRank()
			}
			return left.sequence < right.sequence
		})
		dropped = len(restored) - g.cfg.MaxEntries
		restored = restored[dropped:]
	}
	for _, item := range restored {
		if item.entry.sequence > maxSequence {
			maxSequence = item.entry.sequence
		}
	}

	shards := make(map[string]map[cacheKey]*cacheEntry)
	negative := 0
	for _, item := range restored {
		entry := item.entry
		shard := shards[entry.verdict.Issuer]
		if shard == nil {
			shard = make(map[cacheKey]*cacheEntry)
			shards[entry.verdict.Issuer] = shard
		}
		shard[item.key] = &entry
		if entry.verdict.Negative {
			negative++
		}
	}

	g.mu.Lock()
	g.shards = shards
	g.entries = len(restored)
	g.negative = negative
	g.epochs = epochs
	g.sequence = maxSequence
	g.evictions += dropped
	g.mu.Unlock()
	return nil
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return snapshotState{}, err
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return snapshotState{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	expected := []byte(hex.EncodeToString(sum[:]))
	actual := []byte(envelope.Checksum)
	if len(expected) != len(actual) || subtle.ConstantTimeCompare(expected, actual) != 1 {
		return snapshotState{}, ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	decoder.DisallowUnknownFields()
	var state snapshotState
	if err := decoder.Decode(&state); err != nil {
		return snapshotState{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func validDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size
}
