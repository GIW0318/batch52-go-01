package task

import (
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

const (
	snapshotMagic   = "credential-backup-tracker"
	snapshotVersion = 1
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

type credentialRecord struct {
	credential          Credential
	approvedWhileBacked bool
}

// CredentialBackupTracker tracks backup eligibility and backup state per credential.
type CredentialBackupTracker struct {
	mu          sync.Mutex
	cfg         TrackerConfig
	now         time.Time
	credentials map[string]*credentialRecord
	policies    map[string]TenantPolicy
	ignored     map[string]uint64
}

func NewCredentialBackupTracker(cfg TrackerConfig) *CredentialBackupTracker {
	return &CredentialBackupTracker{
		cfg:         cfg,
		now:         time.Now(),
		credentials: make(map[string]*credentialRecord),
		policies:    make(map[string]TenantPolicy),
		ignored:     make(map[string]uint64),
	}
}

func (t *CredentialBackupTracker) SetNow(now time.Time) {
	t.mu.Lock()
	t.now = now
	t.mu.Unlock()
}

func (t *CredentialBackupTracker) Enroll(e Enrollment) (Credential, error) {
	switch {
	case isBlank(e.CredentialID):
		return Credential{}, ErrInvalidCredential
	case isBlank(e.User):
		return Credential{}, ErrInvalidUser
	case isBlank(e.Tenant):
		return Credential{}, ErrInvalidTenant
	case isBlank(e.AuthenticatorID):
		return Credential{}, ErrInvalidAuthenticator
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, ok := t.credentials[e.CredentialID]; ok {
		return Credential{}, ErrCredentialExists
	}
	if !e.BackupEligible && e.BackupState {
		return Credential{}, ErrInvalidTransition
	}

	active := 0
	for _, record := range t.credentials {
		if record.credential.User == e.User && !record.credential.Revoked {
			active++
		}
	}
	if active >= t.cfg.MaxCredentialsPerUser {
		return Credential{}, ErrUserQuota
	}

	credential := Credential{
		CredentialID:    e.CredentialID,
		User:            e.User,
		Tenant:          e.Tenant,
		AuthenticatorID: e.AuthenticatorID,
		Model:           e.Model,
		BackupEligible:  e.BackupEligible,
		BackupState:     e.BackupState,
		LastObserved:    t.now,
		EnrolledAt:      t.now,
	}
	t.credentials[e.CredentialID] = &credentialRecord{credential: credential}
	return credential, nil
}

func (t *CredentialBackupTracker) Observe(credentialID string, seq uint64, backupEligible, backupState bool) (Credential, error) {
	if isBlank(credentialID) {
		return Credential{}, ErrInvalidCredential
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	record, ok := t.credentials[credentialID]
	if !ok {
		return Credential{}, ErrCredentialUnknown
	}
	current := record.credential
	if current.Revoked {
		return current, ErrRevoked
	}

	if seq <= current.LastSeq {
		t.ignored[current.User]++
		return current, ErrStaleObservation
	}
	if !current.BackupEligible && backupEligible {
		return current, ErrEligibilityImmutable
	}
	if !backupEligible && backupState {
		return current, ErrInvalidTransition
	}

	wasSynced := current.BackupEligible && current.BackupState
	willBeSynced := backupEligible && backupState
	if wasSynced && !willBeSynced && record.approvedWhileBacked {
		record.credential.ReverifyRequired = true
	}
	if !willBeSynced {
		record.approvedWhileBacked = false
	}

	record.credential.BackupEligible = backupEligible
	record.credential.BackupState = backupState
	record.credential.LastSeq = seq
	record.credential.LastObserved = t.now
	return record.credential, nil
}

func (t *CredentialBackupTracker) Classify(credentialID string) (Class, error) {
	if isBlank(credentialID) {
		return ClassSingleDevice, ErrInvalidCredential
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	record, ok := t.credentials[credentialID]
	if !ok {
		return ClassSingleDevice, ErrCredentialUnknown
	}
	if record.credential.Revoked {
		return ClassSingleDevice, ErrRevoked
	}
	return classifyLocked(record.credential), nil
}

func (t *CredentialBackupTracker) Policy(tenant string, p TenantPolicy) error {
	if isBlank(tenant) {
		return ErrInvalidTenant
	}
	if !validPolicy(p) {
		return ErrInvalidPolicy
	}
	p.Operations = append([]string(nil), p.Operations...)

	t.mu.Lock()
	t.policies[tenant] = p
	t.mu.Unlock()
	return nil
}

func (t *CredentialBackupTracker) Allow(tenant, credentialID, operation string) (Decision, error) {
	if isBlank(tenant) {
		return Decision{}, ErrInvalidTenant
	}
	if isBlank(operation) {
		return Decision{}, ErrInvalidOperation
	}
	if isBlank(credentialID) {
		return Decision{}, ErrInvalidCredential
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	record, ok := t.credentials[credentialID]
	if !ok {
		return Decision{}, ErrCredentialUnknown
	}
	current := record.credential
	if current.Revoked {
		return Decision{}, ErrRevoked
	}
	policy, policyExists := t.policies[tenant]
	if current.Tenant != tenant {
		if !policyExists {
			return Decision{}, errors.Join(ErrTenantMismatch, ErrPolicyMissing)
		}
		return Decision{}, ErrTenantMismatch
	}
	if !policyExists {
		return Decision{}, ErrPolicyMissing
	}

	class := classifyLocked(current)
	decision := Decision{Class: class}
	if t.now.Sub(current.LastObserved) > policy.MaxStale {
		decision.Reason = ReasonStale
		return decision, nil
	}

	switch class {
	case ClassSingleDevice:
		decision.Allowed = true
		decision.Reason = ReasonAllowed
	case ClassUnknown:
		decision.Reason = ReasonUnknownState
	case ClassSynced:
		if !policy.AllowSynced {
			decision.Reason = ReasonSyncDisabled
			break
		}
		if !containsOperation(policy.Operations, operation) {
			decision.Reason = ReasonOperationDenied
			break
		}
		record.approvedWhileBacked = true
		decision.Allowed = true
		decision.Reason = ReasonAllowed
	default:
		decision.Reason = ReasonUnknownState
	}
	return decision, nil
}

func (t *CredentialBackupTracker) Revoke(credentialID string) error {
	if isBlank(credentialID) {
		return ErrInvalidCredential
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	record, ok := t.credentials[credentialID]
	if !ok {
		return ErrCredentialUnknown
	}
	if record.credential.Revoked {
		return ErrAlreadyRevoked
	}
	record.credential.Revoked = true
	return nil
}

func (t *CredentialBackupTracker) RevokeUser(user string) int {
	if isBlank(user) {
		return 0
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	revoked := 0
	for _, record := range t.credentials {
		if record.credential.User == user && !record.credential.Revoked {
			record.credential.Revoked = true
			revoked++
		}
	}
	return revoked
}

func (t *CredentialBackupTracker) Stats(user string) (UserStats, error) {
	if isBlank(user) {
		return UserStats{}, ErrInvalidUser
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	stats := UserStats{User: user, Ignored: int(t.ignored[user])}
	for _, record := range t.credentials {
		current := record.credential
		if current.User != user {
			continue
		}
		if current.LastSeq > stats.LastSeq {
			stats.LastSeq = current.LastSeq
		}
		if current.Revoked {
			stats.Revoked++
			continue
		}

		stats.Credentials++
		switch classifyLocked(current) {
		case ClassSynced:
			stats.Synced++
		case ClassUnknown:
			stats.Unknown++
		}
	}
	return stats, nil
}

func (t *CredentialBackupTracker) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	payload := snapshotPayload{
		Credentials: make([]credentialSnapshot, 0, len(t.credentials)),
		Policies:    make(map[string]TenantPolicy, len(t.policies)),
		Ignored:     make(map[string]uint64, len(t.ignored)),
	}
	for _, record := range t.credentials {
		payload.Credentials = append(payload.Credentials, credentialSnapshot{
			Credential:          record.credential,
			ApprovedWhileBacked: record.approvedWhileBacked,
		})
	}
	sort.Slice(payload.Credentials, func(i, j int) bool {
		return payload.Credentials[i].Credential.CredentialID < payload.Credentials[j].Credential.CredentialID
	})
	for tenant, policy := range t.policies {
		copied := policy
		copied.Operations = append([]string(nil), policy.Operations...)
		payload.Policies[tenant] = copied
	}
	for user, ignored := range t.ignored {
		payload.Ignored[user] = ignored
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payloadBytes)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  payloadBytes,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

func (t *CredentialBackupTracker) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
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

	credentials := make(map[string]*credentialRecord, len(payload.Credentials))
	for _, snapshot := range payload.Credentials {
		current := snapshot.Credential
		if isBlank(current.CredentialID) || isBlank(current.User) || isBlank(current.Tenant) || isBlank(current.AuthenticatorID) {
			return ErrBadSnapshot
		}
		if !current.BackupEligible && current.BackupState {
			return ErrBadSnapshot
		}
		if _, exists := credentials[current.CredentialID]; exists {
			return ErrBadSnapshot
		}
		credentials[current.CredentialID] = &credentialRecord{
			credential:          current,
			approvedWhileBacked: snapshot.ApprovedWhileBacked,
		}
	}

	policies := make(map[string]TenantPolicy, len(payload.Policies))
	for tenant, policy := range payload.Policies {
		if isBlank(tenant) || !validPolicy(policy) {
			return ErrBadSnapshot
		}
		policy.Operations = append([]string(nil), policy.Operations...)
		policies[tenant] = policy
	}

	ignored := make(map[string]uint64, len(payload.Ignored))
	for user, count := range payload.Ignored {
		if isBlank(user) {
			return ErrBadSnapshot
		}
		ignored[user] = count
	}

	t.mu.Lock()
	t.credentials = credentials
	t.policies = policies
	t.ignored = ignored
	t.mu.Unlock()
	return nil
}

type credentialSnapshot struct {
	Credential          Credential `json:"credential"`
	ApprovedWhileBacked bool       `json:"approved_while_backed,omitempty"`
}

type snapshotPayload struct {
	Credentials []credentialSnapshot    `json:"credentials"`
	Policies    map[string]TenantPolicy `json:"policies"`
	Ignored     map[string]uint64       `json:"ignored_observations,omitempty"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

func classifyLocked(credential Credential) Class {
	if !credential.BackupEligible {
		return ClassSingleDevice
	}
	if credential.BackupState {
		return ClassSynced
	}
	return ClassUnknown
}

func validPolicy(policy TenantPolicy) bool {
	if len(policy.Operations) == 0 || policy.MaxStale <= 0 {
		return false
	}
	for _, operation := range policy.Operations {
		if isBlank(operation) {
			return false
		}
	}
	return true
}

func containsOperation(operations []string, operation string) bool {
	for _, candidate := range operations {
		if candidate == operation {
			return true
		}
	}
	return false
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}
