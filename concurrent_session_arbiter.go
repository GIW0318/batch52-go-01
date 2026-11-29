package task

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSubject  = errors.New("invalid subject")
	ErrInvalidTenant   = errors.New("invalid tenant")
	ErrSessionNotFound = errors.New("session not found")
	ErrForeignSubject  = errors.New("session belongs to another subject")
	ErrNoEvictable     = errors.New("no evictable session for subject")
	ErrTenantQuota     = errors.New("tenant session quota exhausted")
	ErrInvalidPolicy   = errors.New("invalid session policy")
	ErrReasonRequired  = errors.New("reason required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// SessionRegistered is reported on a decision that created a fresh session.
const SessionRegistered = "registered"

// SessionEvictedOldest is reported when a fresh session replaced the least
// recently active session of the same subject.
const SessionEvictedOldest = "evicted_oldest"

// Defaults applied when the arbiter configuration leaves a field unset.
const (
	DefaultUserLimit     = 5
	DefaultTenantLimit   = 20
	DefaultTouchInterval = 30 * time.Second
	DefaultIdleTTL       = 30 * time.Minute
)

// ArbiterConfig carries the tenant-wide defaults of the ledger.
type ArbiterConfig struct {
	UserLimit     int
	TenantLimit   int
	TouchInterval time.Duration
	IdleTTL       time.Duration
}

// Policy overrides the default limits for a single tenant.
type Policy struct {
	UserLimit   int
	TenantLimit int
	IdleTTL     time.Duration
}

// SessionSpec is the client supplied description of a requested session.
type SessionSpec struct {
	Client          string
	Key             string
	Protected       bool
	ProtectedReason string
}

// Session is one occupied seat in the ledger.
type Session struct {
	ID              string
	Subject         string
	Tenant          string
	Client          string
	Key             string
	Protected       bool
	ProtectedReason string
	CreatedAt       time.Time
	LastActive      time.Time
}

// Decision is the outcome of a registration attempt.
type Decision struct {
	Allowed   bool
	SessionID string
	Evicted   []string
	Reason    string
}

// Usage reports the tenant wide occupancy of the ledger.
type Usage struct {
	Tenant      string
	Total       int
	Protected   int
	UserLimit   int
	TenantLimit int
	Remaining   int
}

type registrationKey struct {
	subject string
	tenant  string
	key     string
}

type sessionRecord struct {
	Session
	seq     uint64
	idleTTL time.Duration
}

// ConcurrentSessionArbiter keeps the per-subject and per-tenant session seats.
type ConcurrentSessionArbiter struct {
	mu            sync.Mutex
	cfg           ArbiterConfig
	now           time.Time
	nowSet        bool
	sessions      map[string]*sessionRecord
	policies      map[string]Policy
	registrations map[registrationKey]Decision
	nextSeq       uint64
}

// NewConcurrentSessionArbiter builds an empty ledger with the given defaults.
func NewConcurrentSessionArbiter(cfg ArbiterConfig) *ConcurrentSessionArbiter {
	if cfg.UserLimit <= 0 {
		cfg.UserLimit = DefaultUserLimit
	}
	if cfg.TenantLimit <= 0 {
		cfg.TenantLimit = DefaultTenantLimit
	}
	if cfg.TouchInterval <= 0 {
		cfg.TouchInterval = DefaultTouchInterval
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = DefaultIdleTTL
	}
	return &ConcurrentSessionArbiter{
		cfg:           cfg,
		sessions:      make(map[string]*sessionRecord),
		policies:      make(map[string]Policy),
		registrations: make(map[registrationKey]Decision),
	}
}

// SetNow injects the clock used by registration, touch and eviction.
func (a *ConcurrentSessionArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.nowSet = true
	a.mu.Unlock()
}

// Register occupies a seat for the subject inside the tenant.
func (a *ConcurrentSessionArbiter) Register(subject, tenant string, spec SessionSpec) (Decision, error) {
	if isBlank(subject) {
		return Decision{}, ErrInvalidSubject
	}
	if isBlank(tenant) {
		return Decision{}, ErrInvalidTenant
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	regKey := registrationKey{subject: subject, tenant: tenant, key: spec.Key}
	if prior, ok := a.registrations[regKey]; ok {
		return cloneDecision(prior), nil
	}

	policy := a.effectivePolicyLocked(tenant)
	if a.tenantTotalLocked(tenant) >= policy.TenantLimit {
		return Decision{}, ErrTenantQuota
	}

	active := a.subjectTenantSessionsLocked(subject, tenant)
	toEvict := 0
	if len(active) >= policy.UserLimit {
		toEvict = len(active) - policy.UserLimit + 1
	}

	var victims []string
	if toEvict > 0 {
		sortSessionRecordsOldestFirst(active)
		for _, rec := range active {
			if rec.Protected {
				continue
			}
			victims = append(victims, rec.ID)
			if len(victims) == toEvict {
				break
			}
		}
		if len(victims) < toEvict {
			return Decision{}, ErrNoEvictable
		}
	}

	id, err := a.newSessionIDLocked()
	if err != nil {
		return Decision{}, err
	}

	for _, victimID := range victims {
		delete(a.sessions, victimID)
	}

	now := a.currentTimeLocked()
	a.nextSeq++
	a.sessions[id] = &sessionRecord{
		Session: Session{
			ID:              id,
			Subject:         subject,
			Tenant:          tenant,
			Client:          spec.Client,
			Key:             spec.Key,
			Protected:       spec.Protected,
			ProtectedReason: spec.ProtectedReason,
			CreatedAt:       now,
			LastActive:      now,
		},
		seq:     a.nextSeq,
		idleTTL: policy.IdleTTL,
	}

	decision := Decision{
		Allowed:   true,
		SessionID: id,
		Evicted:   append([]string(nil), victims...),
		Reason:    SessionRegistered,
	}
	if len(victims) > 0 {
		decision.Reason = SessionEvictedOldest
	}
	a.registrations[regKey] = cloneDecision(decision)
	return cloneDecision(decision), nil
}

// Touch refreshes the activity time of a session owned by the subject.
func (a *ConcurrentSessionArbiter) Touch(subject, sessionID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	if rec.Subject != subject {
		return ErrForeignSubject
	}

	now := a.currentTimeLocked()
	if now.Sub(rec.LastActive) >= a.cfg.TouchInterval {
		rec.LastActive = now
	}
	return nil
}

// Release frees a single session by identifier.
func (a *ConcurrentSessionArbiter) Release(sessionID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.sessions[sessionID]; !ok {
		return ErrSessionNotFound
	}
	delete(a.sessions, sessionID)
	return nil
}

// SetPolicy replaces the limits applied to fresh registrations of a tenant.
func (a *ConcurrentSessionArbiter) SetPolicy(tenant string, p Policy) error {
	if isBlank(tenant) {
		return ErrInvalidTenant
	}
	if !validPolicy(p) {
		return ErrInvalidPolicy
	}

	a.mu.Lock()
	a.policies[tenant] = p
	a.mu.Unlock()
	return nil
}

// Terminate drops one session of the subject after checking ownership.
func (a *ConcurrentSessionArbiter) Terminate(subject, sessionID, reason string) error {
	if isBlank(reason) {
		return ErrReasonRequired
	}
	if isBlank(subject) {
		return ErrInvalidSubject
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	if rec.Subject != subject {
		return ErrForeignSubject
	}
	delete(a.sessions, sessionID)
	return nil
}

// TerminateAll drops every session of the subject and reports the count.
func (a *ConcurrentSessionArbiter) TerminateAll(subject, reason string) (int, error) {
	if isBlank(reason) {
		return 0, ErrReasonRequired
	}
	if isBlank(subject) {
		return 0, ErrInvalidSubject
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	removed := 0
	for id, rec := range a.sessions {
		if rec.Subject == subject {
			delete(a.sessions, id)
			removed++
		}
	}
	return removed, nil
}

// Occupancy reports the tenant wide seat usage.
func (a *ConcurrentSessionArbiter) Occupancy(tenant string) (Usage, error) {
	if isBlank(tenant) {
		return Usage{}, ErrInvalidTenant
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	policy := a.effectivePolicyLocked(tenant)
	usage := Usage{
		Tenant:      tenant,
		UserLimit:   policy.UserLimit,
		TenantLimit: policy.TenantLimit,
	}
	for _, rec := range a.sessions {
		if rec.Tenant != tenant {
			continue
		}
		usage.Total++
		if rec.Protected {
			usage.Protected++
		}
	}
	usage.Remaining = policy.TenantLimit - usage.Total
	if usage.Remaining < 0 {
		usage.Remaining = 0
	}
	return usage, nil
}

// Candidates lists the sessions of the subject ordered by activity.
func (a *ConcurrentSessionArbiter) Candidates(subject string) ([]Session, error) {
	if isBlank(subject) {
		return nil, ErrInvalidSubject
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	records := make([]*sessionRecord, 0)
	for _, rec := range a.sessions {
		if rec.Subject == subject {
			records = append(records, rec)
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		return sessionRecordLess(records[i], records[j])
	})

	result := make([]Session, 0, len(records))
	for _, rec := range records {
		result = append(result, rec.Session)
	}
	return result, nil
}

// Session returns one session snapshot by identifier.
func (a *ConcurrentSessionArbiter) Session(id string) (Session, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.sessions[id]
	if !ok {
		return Session{}, false
	}
	return rec.Session, true
}

// Sweep drops idle unprotected sessions and reports the count.
func (a *ConcurrentSessionArbiter) Sweep(now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	removed := 0
	for id, rec := range a.sessions {
		if rec.Protected {
			continue
		}
		if now.Before(rec.LastActive.Add(rec.idleTTL)) {
			continue
		}
		delete(a.sessions, id)
		removed++
	}
	return removed
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotPayload struct {
	Sessions      []snapshotSession      `json:"sessions"`
	Policies      []snapshotPolicy       `json:"policies"`
	Registrations []snapshotRegistration `json:"registrations"`
}

type snapshotSession struct {
	ID              string        `json:"id"`
	Subject         string        `json:"subject"`
	Tenant          string        `json:"tenant"`
	Client          string        `json:"client"`
	Key             string        `json:"key"`
	Protected       bool          `json:"protected"`
	ProtectedReason string        `json:"protected_reason"`
	CreatedAt       time.Time     `json:"created_at"`
	LastActive      time.Time     `json:"last_active"`
	Seq             uint64        `json:"seq"`
	IdleTTL         time.Duration `json:"idle_ttl"`
}

type snapshotPolicy struct {
	Tenant string `json:"tenant"`
	Policy Policy `json:"policy"`
}

type snapshotRegistration struct {
	Subject  string   `json:"subject"`
	Tenant   string   `json:"tenant"`
	Key      string   `json:"key"`
	Decision Decision `json:"decision"`
}

// Snapshot serialises the ledger together with the tenant policies.
func (a *ConcurrentSessionArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{
		Sessions:      make([]snapshotSession, 0, len(a.sessions)),
		Policies:      make([]snapshotPolicy, 0, len(a.policies)),
		Registrations: make([]snapshotRegistration, 0, len(a.registrations)),
	}
	for _, rec := range a.sessions {
		payload.Sessions = append(payload.Sessions, snapshotSession{
			ID:              rec.ID,
			Subject:         rec.Subject,
			Tenant:          rec.Tenant,
			Client:          rec.Client,
			Key:             rec.Key,
			Protected:       rec.Protected,
			ProtectedReason: rec.ProtectedReason,
			CreatedAt:       rec.CreatedAt,
			LastActive:      rec.LastActive,
			Seq:             rec.seq,
			IdleTTL:         rec.idleTTL,
		})
	}
	sort.Slice(payload.Sessions, func(i, j int) bool {
		return payload.Sessions[i].ID < payload.Sessions[j].ID
	})

	effectivePolicies := make(map[string]Policy, len(a.policies))
	for tenant, policy := range a.policies {
		effectivePolicies[tenant] = policy
	}
	for _, rec := range a.sessions {
		if _, ok := effectivePolicies[rec.Tenant]; !ok {
			effectivePolicies[rec.Tenant] = a.effectivePolicyLocked(rec.Tenant)
		}
	}
	for key := range a.registrations {
		if _, ok := effectivePolicies[key.tenant]; !ok {
			effectivePolicies[key.tenant] = a.effectivePolicyLocked(key.tenant)
		}
	}
	for tenant, policy := range effectivePolicies {
		payload.Policies = append(payload.Policies, snapshotPolicy{Tenant: tenant, Policy: policy})
	}
	sort.Slice(payload.Policies, func(i, j int) bool {
		return payload.Policies[i].Tenant < payload.Policies[j].Tenant
	})

	for key, decision := range a.registrations {
		payload.Registrations = append(payload.Registrations, snapshotRegistration{
			Subject:  key.subject,
			Tenant:   key.tenant,
			Key:      key.key,
			Decision: cloneDecision(decision),
		})
	}
	sort.Slice(payload.Registrations, func(i, j int) bool {
		left := payload.Registrations[i]
		right := payload.Registrations[j]
		if left.Subject != right.Subject {
			return left.Subject < right.Subject
		}
		if left.Tenant != right.Tenant {
			return left.Tenant < right.Tenant
		}
		return left.Key < right.Key
	})

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Payload:  json.RawMessage(rawPayload),
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the ledger from a snapshot payload.
func (a *ConcurrentSessionArbiter) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}

	sessions := make(map[string]*sessionRecord, len(payload.Sessions))
	seenSequences := make(map[uint64]struct{}, len(payload.Sessions))
	var maxSeq uint64
	for _, item := range payload.Sessions {
		if item.ID == "" || isBlank(item.Subject) || isBlank(item.Tenant) || item.IdleTTL < 0 {
			return ErrBadSnapshot
		}
		if _, exists := sessions[item.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := seenSequences[item.Seq]; exists {
			return ErrBadSnapshot
		}
		seenSequences[item.Seq] = struct{}{}
		rec := &sessionRecord{
			Session: Session{
				ID:              item.ID,
				Subject:         item.Subject,
				Tenant:          item.Tenant,
				Client:          item.Client,
				Key:             item.Key,
				Protected:       item.Protected,
				ProtectedReason: item.ProtectedReason,
				CreatedAt:       item.CreatedAt,
				LastActive:      item.LastActive,
			},
			seq:     item.Seq,
			idleTTL: item.IdleTTL,
		}
		sessions[item.ID] = rec
		if item.Seq > maxSeq {
			maxSeq = item.Seq
		}
	}

	policies := make(map[string]Policy, len(payload.Policies))
	for _, item := range payload.Policies {
		if isBlank(item.Tenant) || !validPolicy(item.Policy) {
			return ErrBadSnapshot
		}
		if _, exists := policies[item.Tenant]; exists {
			return ErrBadSnapshot
		}
		policies[item.Tenant] = item.Policy
	}

	registrations := make(map[registrationKey]Decision, len(payload.Registrations))
	for _, item := range payload.Registrations {
		if isBlank(item.Subject) || isBlank(item.Tenant) {
			return ErrBadSnapshot
		}
		if !item.Decision.Allowed || item.Decision.SessionID == "" {
			return ErrBadSnapshot
		}
		key := registrationKey{subject: item.Subject, tenant: item.Tenant, key: item.Key}
		if _, exists := registrations[key]; exists {
			return ErrBadSnapshot
		}
		registrations[key] = cloneDecision(item.Decision)
	}

	a.mu.Lock()
	a.sessions = sessions
	a.policies = policies
	a.registrations = registrations
	a.nextSeq = maxSeq
	a.mu.Unlock()
	return nil
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func validPolicy(p Policy) bool {
	return p.UserLimit >= 1 && p.TenantLimit >= 1 && p.IdleTTL >= 0
}

func cloneDecision(decision Decision) Decision {
	cloned := decision
	cloned.Evicted = append([]string(nil), decision.Evicted...)
	return cloned
}

func (a *ConcurrentSessionArbiter) effectivePolicyLocked(tenant string) Policy {
	if policy, ok := a.policies[tenant]; ok {
		return policy
	}
	return Policy{
		UserLimit:   a.cfg.UserLimit,
		TenantLimit: a.cfg.TenantLimit,
		IdleTTL:     a.cfg.IdleTTL,
	}
}

func (a *ConcurrentSessionArbiter) currentTimeLocked() time.Time {
	if !a.nowSet {
		return time.Now()
	}
	return a.now
}

func (a *ConcurrentSessionArbiter) tenantTotalLocked(tenant string) int {
	total := 0
	for _, rec := range a.sessions {
		if rec.Tenant == tenant {
			total++
		}
	}
	return total
}

func (a *ConcurrentSessionArbiter) subjectTenantSessionsLocked(subject, tenant string) []*sessionRecord {
	records := make([]*sessionRecord, 0)
	for _, rec := range a.sessions {
		if rec.Subject == subject && rec.Tenant == tenant {
			records = append(records, rec)
		}
	}
	return records
}

func sortSessionRecordsOldestFirst(records []*sessionRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		return sessionRecordLess(records[i], records[j])
	})
}

func sessionRecordLess(left, right *sessionRecord) bool {
	if !left.LastActive.Equal(right.LastActive) {
		return left.LastActive.Before(right.LastActive)
	}
	if !left.CreatedAt.Equal(right.CreatedAt) {
		return left.CreatedAt.Before(right.CreatedAt)
	}
	if left.seq != right.seq {
		return left.seq < right.seq
	}
	return left.ID < right.ID
}

func (a *ConcurrentSessionArbiter) newSessionIDLocked() (string, error) {
nextCandidate:
	for {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", err
		}
		id := "sess-" + hex.EncodeToString(random[:])
		if _, exists := a.sessions[id]; exists {
			continue
		}
		for _, decision := range a.registrations {
			if decision.SessionID == id {
				continue nextCandidate
			}
		}
		return id, nil
	}
}
