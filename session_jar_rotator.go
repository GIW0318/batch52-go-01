package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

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

// SessionJarRotator hands out per site session jars under time bound leases.
type SessionJarRotator struct {
	cfg RotatorConfig
	now time.Time
}

func NewSessionJarRotator(cfg RotatorConfig) *SessionJarRotator {
	return &SessionJarRotator{cfg: cfg}
}

func (r *SessionJarRotator) SetNow(now time.Time) {
}

func (r *SessionJarRotator) Upsert(site string, spec JarSpec) (JarView, error) {
	return JarView{}, errNotImplemented
}

func (r *SessionJarRotator) Lease(site string, scope Scope) (Lease, error) {
	return Lease{}, errNotImplemented
}

func (r *SessionJarRotator) Renew(lease Lease) (Lease, error) {
	return Lease{}, errNotImplemented
}

func (r *SessionJarRotator) Release(lease Lease, ok bool) error {
	return errNotImplemented
}

func (r *SessionJarRotator) PutKey(lease Lease, key, value string) error {
	return errNotImplemented
}

func (r *SessionJarRotator) Keys(lease Lease) (map[string]string, error) {
	return nil, errNotImplemented
}

func (r *SessionJarRotator) Invalidate(site, jarID string) error {
	return errNotImplemented
}

func (r *SessionJarRotator) Jar(site, jarID string) (JarView, bool) {
	return JarView{}, false
}

func (r *SessionJarRotator) Stats(site string) (SiteStats, error) {
	return SiteStats{}, errNotImplemented
}

func (r *SessionJarRotator) Purge() int {
	return 0
}

func (r *SessionJarRotator) ScopeMatches(jar, want Scope) bool {
	return false
}

func (r *SessionJarRotator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *SessionJarRotator) Restore(data []byte) error {
	return errNotImplemented
}
