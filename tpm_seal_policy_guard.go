package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

var (
	ErrInvalidPolicy     = errors.New("invalid policy")
	ErrDuplicatePolicy   = errors.New("duplicate policy id")
	ErrUnknownPolicy     = errors.New("policy not registered")
	ErrDuplicateRecord   = errors.New("duplicate sealed record id")
	ErrInvalidPcr        = errors.New("pcr index out of range")
	ErrQuotaExceeded     = errors.New("sealed record quota exceeded")
	ErrRecordNotFound    = errors.New("sealed record not found")
	ErrPcrMismatch       = errors.New("pcr baseline mismatch")
	ErrPcrUnknown        = errors.New("pcr value is not measured")
	ErrAuthMissing       = errors.New("required authorization missing")
	ErrSignatureRequired = errors.New("signature required by policy")
	ErrSignatureMismatch = errors.New("signature does not verify")
	ErrRecordLocked      = errors.New("record is locked")
	ErrLocked            = errors.New("dictionary attack lockout active")
	ErrSealedExpired     = errors.New("sealed record expired")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const maxPcrIndex = 23

// GuardConfig carries the lockout thresholds and the per-user quota.
type GuardConfig struct {
	MaxAttempts       int
	GlobalMaxAttempts int
	LockoutWindow     time.Duration
	MaxRecordsPerUser int
}

// PolicySpec is one registered unseal policy.
type PolicySpec struct {
	ID               string
	AllowedAuth      []string
	MinAuth          int
	RequireSignature bool
	SignatureKey     string
}

// SealRequest is one request to seal a payload against pcr baselines.
type SealRequest struct {
	RecordID  string
	User      string
	PCRs      map[int]string
	PolicyID  string
	AuthCount int
	Payload   []byte
	ExpiresAt time.Time
}

// SealRecord is one stored sealed blob.
type SealRecord struct {
	ID        string
	User      string
	PCRs      map[int]string
	PolicyID  string
	AuthCount int
	SealedAt  time.Time
	ExpiresAt time.Time
	Failures  int
	Locked    bool
}

// Attempt carries the authorizations supplied for one unseal try.
type Attempt struct {
	Auth      []string
	Signature string
}

// LockState reports the dictionary attack lockout.
type LockState struct {
	Locked         bool
	Until          time.Time
	GlobalFailures int
}

type storedRecord struct {
	record  SealRecord
	payload []byte
}

// TpmSealPolicyGuard manages sealed records and their policies.
type TpmSealPolicyGuard struct {
	mu  sync.Mutex
	cfg GuardConfig

	now    time.Time
	hasNow bool

	policies map[string]PolicySpec
	pcrs     map[int]string
	records  map[string]*storedRecord

	globalFailures int
	lockUntil      time.Time

	hibernation []byte
}

func NewTpmSealPolicyGuard(cfg GuardConfig) *TpmSealPolicyGuard {
	return &TpmSealPolicyGuard{
		cfg:      cfg,
		policies: make(map[string]PolicySpec),
		pcrs:     make(map[int]string),
		records:  make(map[string]*storedRecord),
	}
}

func (g *TpmSealPolicyGuard) SetNow(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = now
	g.hasNow = true
}

func (g *TpmSealPolicyGuard) currentNow() time.Time {
	if g.hasNow {
		return g.now
	}
	return time.Now()
}

func validPcrIndex(index int) bool {
	return index >= 0 && index <= maxPcrIndex
}

func (g *TpmSealPolicyGuard) SetPcr(index int, digest string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validPcrIndex(index) {
		return ErrInvalidPcr
	}
	g.pcrs[index] = digest
	return nil
}

func (g *TpmSealPolicyGuard) Extend(index int, digest string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validPcrIndex(index) {
		return ErrInvalidPcr
	}
	sum := sha256.Sum256([]byte(g.pcrs[index] + "\x00" + digest))
	g.pcrs[index] = hex.EncodeToString(sum[:])
	return nil
}

func (g *TpmSealPolicyGuard) Pcr(index int) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validPcrIndex(index) {
		return "", false
	}
	digest, ok := g.pcrs[index]
	return digest, ok
}

func (g *TpmSealPolicyGuard) Policy(p PolicySpec) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p.MinAuth <= 0 || p.MinAuth > len(p.AllowedAuth) {
		return ErrInvalidPolicy
	}
	if _, ok := g.policies[p.ID]; ok {
		return ErrDuplicatePolicy
	}
	stored := p
	stored.AllowedAuth = append([]string(nil), p.AllowedAuth...)
	g.policies[p.ID] = stored
	return nil
}

func copyPcrMap(src map[int]string) map[int]string {
	dst := make(map[int]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func copyRecord(rec SealRecord) SealRecord {
	out := rec
	out.PCRs = copyPcrMap(rec.PCRs)
	return out
}

func (g *TpmSealPolicyGuard) usageLocked(user string) int {
	count := 0
	for _, rec := range g.records {
		if rec.record.User == user {
			count++
		}
	}
	return count
}

func (g *TpmSealPolicyGuard) Seal(req SealRequest) (SealRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.records[req.RecordID]; ok {
		return SealRecord{}, ErrDuplicateRecord
	}
	if req.PolicyID != "" {
		if _, ok := g.policies[req.PolicyID]; !ok {
			return SealRecord{}, ErrUnknownPolicy
		}
	}
	for index := range req.PCRs {
		if !validPcrIndex(index) {
			return SealRecord{}, ErrInvalidPcr
		}
	}
	if g.cfg.MaxRecordsPerUser > 0 && g.usageLocked(req.User) >= g.cfg.MaxRecordsPerUser {
		return SealRecord{}, ErrQuotaExceeded
	}
	rec := SealRecord{
		ID:        req.RecordID,
		User:      req.User,
		PCRs:      copyPcrMap(req.PCRs),
		PolicyID:  req.PolicyID,
		AuthCount: req.AuthCount,
		SealedAt:  g.currentNow(),
		ExpiresAt: req.ExpiresAt,
	}
	g.records[rec.ID] = &storedRecord{
		record:  rec,
		payload: append([]byte(nil), req.Payload...),
	}
	return copyRecord(rec), nil
}

// refreshLockLocked clears an expired global lockout and resets its counter.
func (g *TpmSealPolicyGuard) refreshLockLocked() {
	if g.lockUntil.IsZero() {
		return
	}
	if !g.currentNow().Before(g.lockUntil) {
		g.lockUntil = time.Time{}
		g.globalFailures = 0
	}
}

func (g *TpmSealPolicyGuard) lockActiveLocked() bool {
	return !g.lockUntil.IsZero() && g.currentNow().Before(g.lockUntil)
}

func (g *TpmSealPolicyGuard) registerFailureLocked(rec *storedRecord) {
	rec.record.Failures++
	if g.cfg.MaxAttempts > 0 && rec.record.Failures >= g.cfg.MaxAttempts {
		rec.record.Locked = true
	}
	g.globalFailures++
	if g.cfg.GlobalMaxAttempts > 0 && g.globalFailures >= g.cfg.GlobalMaxAttempts && g.lockUntil.IsZero() {
		g.lockUntil = g.currentNow().Add(g.cfg.LockoutWindow)
	}
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func (g *TpmSealPolicyGuard) Unseal(recordID string, a Attempt) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refreshLockLocked()

	rec, ok := g.records[recordID]
	if !ok {
		return nil, ErrRecordNotFound
	}
	if g.lockActiveLocked() {
		return nil, ErrLocked
	}
	if rec.record.Locked || (g.cfg.MaxAttempts > 0 && rec.record.Failures >= g.cfg.MaxAttempts) {
		return nil, ErrRecordLocked
	}
	if !rec.record.ExpiresAt.IsZero() && !g.currentNow().Before(rec.record.ExpiresAt) {
		return nil, ErrSealedExpired
	}
	for index, want := range rec.record.PCRs {
		got, measured := g.pcrs[index]
		if !measured {
			return nil, ErrPcrUnknown
		}
		if got != want {
			g.registerFailureLocked(rec)
			return nil, ErrPcrMismatch
		}
	}
	pol, hasPolicy := g.policies[rec.record.PolicyID]
	required := rec.record.AuthCount
	if hasPolicy && pol.MinAuth > required {
		required = pol.MinAuth
	}
	if required > 0 {
		provided := 0
		seen := make(map[string]bool, len(a.Auth))
		for _, auth := range a.Auth {
			if seen[auth] {
				continue
			}
			seen[auth] = true
			if !hasPolicy || contains(pol.AllowedAuth, auth) {
				provided++
			}
		}
		if provided < required {
			return nil, ErrAuthMissing
		}
	}
	if hasPolicy && pol.RequireSignature {
		if a.Signature == "" {
			return nil, ErrSignatureRequired
		}
		if a.Signature != pol.SignatureKey {
			g.registerFailureLocked(rec)
			return nil, ErrSignatureMismatch
		}
	}
	return append([]byte(nil), rec.payload...), nil
}

func (g *TpmSealPolicyGuard) Lookup(recordID string) (SealRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.records[recordID]
	if !ok {
		return SealRecord{}, false
	}
	return copyRecord(rec.record), true
}

func (g *TpmSealPolicyGuard) Failures(recordID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.records[recordID]
	if !ok {
		return 0
	}
	return rec.record.Failures
}

func (g *TpmSealPolicyGuard) LockState() LockState {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refreshLockLocked()
	return LockState{
		Locked:         g.lockActiveLocked(),
		Until:          g.lockUntil,
		GlobalFailures: g.globalFailures,
	}
}

func (g *TpmSealPolicyGuard) Usage(user string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.usageLocked(user)
}

// SuspendToDisk snapshots the guard before the machine hibernates.
func (g *TpmSealPolicyGuard) SuspendToDisk() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, err := g.snapshotLocked()
	if err != nil {
		return err
	}
	g.hibernation = data
	return nil
}

// ResumeFromDisk restores counters and records after hibernation, but PCR
// values are not re-measured by the resume path and are marked unknown.
func (g *TpmSealPolicyGuard) ResumeFromDisk() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.hibernation) == 0 {
		return ErrBadSnapshot
	}
	if err := g.restoreLocked(g.hibernation); err != nil {
		return err
	}
	g.pcrs = make(map[int]string)
	return nil
}

type snapshotRecord struct {
	Record  SealRecord `json:"record"`
	Payload []byte     `json:"payload"`
}

type snapshot struct {
	Policies       []PolicySpec     `json:"policies"`
	PCRs           map[int]string   `json:"pcrs"`
	Records        []snapshotRecord `json:"records"`
	GlobalFailures int              `json:"global_failures"`
	LockUntil      time.Time        `json:"lock_until"`
}

func (g *TpmSealPolicyGuard) snapshotLocked() ([]byte, error) {
	snap := snapshot{
		Policies:       make([]PolicySpec, 0, len(g.policies)),
		PCRs:           copyPcrMap(g.pcrs),
		Records:        make([]snapshotRecord, 0, len(g.records)),
		GlobalFailures: g.globalFailures,
		LockUntil:      g.lockUntil,
	}
	for _, p := range g.policies {
		stored := p
		stored.AllowedAuth = append([]string(nil), p.AllowedAuth...)
		snap.Policies = append(snap.Policies, stored)
	}
	for _, rec := range g.records {
		snap.Records = append(snap.Records, snapshotRecord{
			Record:  copyRecord(rec.record),
			Payload: append([]byte(nil), rec.payload...),
		})
	}
	return json.Marshal(snap)
}

func (g *TpmSealPolicyGuard) restoreLocked(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	policies := make(map[string]PolicySpec, len(snap.Policies))
	for _, p := range snap.Policies {
		stored := p
		stored.AllowedAuth = append([]string(nil), p.AllowedAuth...)
		policies[p.ID] = stored
	}
	pcrs := make(map[int]string, len(snap.PCRs))
	for k, v := range snap.PCRs {
		pcrs[k] = v
	}
	records := make(map[string]*storedRecord, len(snap.Records))
	for _, entry := range snap.Records {
		records[entry.Record.ID] = &storedRecord{
			record:  copyRecord(entry.Record),
			payload: append([]byte(nil), entry.Payload...),
		}
	}
	g.policies = policies
	g.pcrs = pcrs
	g.records = records
	g.globalFailures = snap.GlobalFailures
	g.lockUntil = snap.LockUntil
	return nil
}

func (g *TpmSealPolicyGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked()
}

func (g *TpmSealPolicyGuard) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.restoreLocked(data)
}
