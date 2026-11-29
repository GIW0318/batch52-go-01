package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// IntrospectionCacheGuard caches upstream verdicts and gates revalidation.
type IntrospectionCacheGuard struct {
	cfg GuardConfig
}

func NewIntrospectionCacheGuard(cfg GuardConfig) *IntrospectionCacheGuard {
	return &IntrospectionCacheGuard{cfg: cfg}
}

func (g *IntrospectionCacheGuard) SetNow(now time.Time) {
}

func (g *IntrospectionCacheGuard) SetUpstream(fn func(token, audience string) (Verdict, error)) {
}

func (g *IntrospectionCacheGuard) SetTTL(tokenType string, d time.Duration) error {
	return errNotImplemented
}

func (g *IntrospectionCacheGuard) Introspect(token, audience string) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (g *IntrospectionCacheGuard) Lookup(token, audience string) (Verdict, bool) {
	return Verdict{}, false
}

func (g *IntrospectionCacheGuard) InvalidateByToken(token string) int {
	return 0
}

func (g *IntrospectionCacheGuard) BumpEpoch(scope, id string) (uint64, error) {
	return 0, errNotImplemented
}

func (g *IntrospectionCacheGuard) Stats() Stats {
	return Stats{}
}

func (g *IntrospectionCacheGuard) Sweep(now time.Time) int {
	return 0
}

func (g *IntrospectionCacheGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *IntrospectionCacheGuard) Restore(data []byte) error {
	return errNotImplemented
}
