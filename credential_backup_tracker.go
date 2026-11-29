package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidCredential    = errors.New("invalid credential id")
	ErrInvalidUser          = errors.New("invalid user")
	ErrInvalidTenant        = errors.New("invalid tenant")
	ErrInvalidAuthenticator = errors.New("invalid authenticator id")
	ErrCredentialExists     = errors.New("credential already enrolled")
	ErrUserQuota            = errors.New("user credential quota exceeded")
	ErrInvalidTransition    = errors.New("backup state transition not allowed")
	ErrEligibilityImmutable = errors.New("backup eligibility cannot be upgraded")
	ErrStaleObservation     = errors.New("observation sequence is not newer")
	ErrCredentialUnknown    = errors.New("credential not found")
	ErrRevoked              = errors.New("credential revoked")
	ErrInvalidPolicy        = errors.New("invalid tenant policy")
	ErrInvalidOperation     = errors.New("invalid operation name")
	ErrTenantMismatch       = errors.New("credential belongs to another tenant")
	ErrPolicyMissing        = errors.New("tenant policy not configured")
	ErrAlreadyRevoked       = errors.New("credential already revoked")
	ErrBadSnapshot          = errors.New("malformed credential tracker snapshot")
)

const (
	ReasonAllowed         = "allowed"
	ReasonStale           = "stale"
	ReasonSyncDisabled    = "sync_disabled"
	ReasonOperationDenied = "operation_denied"
	ReasonUnknownState    = "unknown"
)

// Class is the backup posture of one credential.
type Class int

const (
	ClassSingleDevice Class = iota
	ClassSynced
	ClassUnknown
)

// TrackerConfig holds the per-user budget and the fallback stale window.
type TrackerConfig struct {
	MaxCredentialsPerUser int
	StaleWindow           time.Duration
}

// Enrollment is the registration payload of one authenticator credential.
type Enrollment struct {
	CredentialID    string
	User            string
	Tenant          string
	AuthenticatorID string
	Model           string
	BackupEligible  bool
	BackupState     bool
}

// Credential is the tracked state machine of one credential.
type Credential struct {
	CredentialID     string
	User             string
	Tenant           string
	AuthenticatorID  string
	Model            string
	BackupEligible   bool
	BackupState      bool
	LastSeq          uint64
	LastObserved     time.Time
	EnrolledAt       time.Time
	Revoked          bool
	ReverifyRequired bool
}

// TenantPolicy gates which credentials may run which high risk operations.
type TenantPolicy struct {
	AllowSynced bool
	Operations  []string
	MaxStale    time.Duration
}

// Decision is the outcome of a high risk operation gate.
type Decision struct {
	Allowed bool
	Class   Class
	Reason  string
}

// UserStats summarises the credential ledger of one user.
type UserStats struct {
	User        string
	Credentials int
	Synced      int
	Unknown     int
	Revoked     int
	Ignored     int
	LastSeq     uint64
}

// CredentialBackupTracker tracks backup eligibility and backup state per credential.
type CredentialBackupTracker struct {
	cfg TrackerConfig
}

func NewCredentialBackupTracker(cfg TrackerConfig) *CredentialBackupTracker {
	return &CredentialBackupTracker{cfg: cfg}
}

func (t *CredentialBackupTracker) SetNow(now time.Time) {
}

func (t *CredentialBackupTracker) Enroll(e Enrollment) (Credential, error) {
	return Credential{}, errNotImplemented
}

func (t *CredentialBackupTracker) Observe(credentialID string, seq uint64, backupEligible, backupState bool) (Credential, error) {
	return Credential{}, errNotImplemented
}

func (t *CredentialBackupTracker) Classify(credentialID string) (Class, error) {
	return ClassSingleDevice, errNotImplemented
}

func (t *CredentialBackupTracker) Policy(tenant string, p TenantPolicy) error {
	return errNotImplemented
}

func (t *CredentialBackupTracker) Allow(tenant, credentialID, operation string) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (t *CredentialBackupTracker) Revoke(credentialID string) error {
	return errNotImplemented
}

func (t *CredentialBackupTracker) RevokeUser(user string) int {
	return 0
}

func (t *CredentialBackupTracker) Stats(user string) (UserStats, error) {
	return UserStats{}, errNotImplemented
}

func (t *CredentialBackupTracker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (t *CredentialBackupTracker) Restore(data []byte) error {
	return errNotImplemented
}
