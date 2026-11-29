package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// TpmSealPolicyGuard manages sealed records and their policies.
type TpmSealPolicyGuard struct {
	cfg GuardConfig
}

func NewTpmSealPolicyGuard(cfg GuardConfig) *TpmSealPolicyGuard {
	return &TpmSealPolicyGuard{cfg: cfg}
}

func (g *TpmSealPolicyGuard) SetNow(now time.Time) {
}

func (g *TpmSealPolicyGuard) SetPcr(index int, digest string) error {
	return errNotImplemented
}

func (g *TpmSealPolicyGuard) Extend(index int, digest string) error {
	return errNotImplemented
}

func (g *TpmSealPolicyGuard) Pcr(index int) (string, bool) {
	return "", false
}

func (g *TpmSealPolicyGuard) Policy(p PolicySpec) error {
	return errNotImplemented
}

func (g *TpmSealPolicyGuard) Seal(req SealRequest) (SealRecord, error) {
	return SealRecord{}, errNotImplemented
}

func (g *TpmSealPolicyGuard) Unseal(recordID string, a Attempt) ([]byte, error) {
	return nil, errNotImplemented
}

func (g *TpmSealPolicyGuard) Lookup(recordID string) (SealRecord, bool) {
	return SealRecord{}, false
}

func (g *TpmSealPolicyGuard) Failures(recordID string) int {
	return 0
}

func (g *TpmSealPolicyGuard) LockState() LockState {
	return LockState{}
}

func (g *TpmSealPolicyGuard) Usage(user string) int {
	return 0
}

func (g *TpmSealPolicyGuard) SuspendToDisk() error {
	return errNotImplemented
}

func (g *TpmSealPolicyGuard) ResumeFromDisk() error {
	return errNotImplemented
}

func (g *TpmSealPolicyGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *TpmSealPolicyGuard) Restore(data []byte) error {
	return errNotImplemented
}
