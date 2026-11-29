package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidIssuer       = errors.New("invalid artifact issuer")
	ErrInvalidACS          = errors.New("invalid assertion consumer service url")
	ErrRequestIDRequired   = errors.New("authentication request id required")
	ErrInvalidAssertion    = errors.New("invalid assertion binding")
	ErrIssuerCapacity      = errors.New("issuer artifact bucket is full")
	ErrArtifactUnknown     = errors.New("artifact not found")
	ErrArtifactType        = errors.New("unsupported artifact type")
	ErrIssuerMismatch      = errors.New("artifact belongs to another issuer")
	ErrACSMismatch         = errors.New("artifact bound to another acs url")
	ErrArtifactExpired     = errors.New("artifact expired")
	ErrArtifactNotYetValid = errors.New("artifact not valid yet")
	ErrArtifactRedeemed    = errors.New("artifact already redeemed")
	ErrRequestAlreadyBound = errors.New("artifact request id already bound")
	ErrBadSnapshot         = errors.New("malformed artifact vault snapshot")
)

const (
	ArtifactTypeSAML2 = "SAML2"

	StatePending  = "pending"
	StateRedeemed = "redeemed"
	StateExpired  = "expired"
)

// VaultConfig holds the artifact lifetime and the per-issuer budget.
type VaultConfig struct {
	ArtifactTTL            time.Duration
	MaxPerIssuer           int
	TombstoneTTL           time.Duration
	MaxTombstonesPerIssuer int
}

// Artifact is one issued artifact together with its binding data.
type Artifact struct {
	ID          string
	Type        string
	Issuer      string
	ACS         string
	RequestID   string
	AssertionID string
	Subject     string
	Digest      string
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Redeemed    bool
	RedeemedAt  time.Time
}

// ArtifactState is the non-consuming view returned to retrying consumers.
type ArtifactState struct {
	ID        string
	Issuer    string
	ACS       string
	RequestID string
	State     string
	ExpiresAt time.Time
	Remaining time.Duration
}

// Assertion is the single payload released by a successful resolution.
type Assertion struct {
	ArtifactID  string
	AssertionID string
	Issuer      string
	Subject     string
	Digest      string
	ConsumedAt  time.Time
	Remaining   time.Duration
}

// ReapReport summarises one sweeping pass over the vault.
type ReapReport struct {
	Expired           int
	TombstonesDropped int
	Remaining         int
}

// IssuerStats is the per-issuer bucket accounting.
type IssuerStats struct {
	Issuer     string
	Live       int
	Redeemed   int
	Expired    int
	Tombstones int
	Capacity   int
}

// SamlArtifactVault stores short lived artifacts and redeems them exactly once.
type SamlArtifactVault struct {
	cfg VaultConfig
}

func NewSamlArtifactVault(cfg VaultConfig) *SamlArtifactVault {
	return &SamlArtifactVault{cfg: cfg}
}

func (v *SamlArtifactVault) SetNow(now time.Time) {
}

func (v *SamlArtifactVault) Issue(issuer, acs, requestID, assertionID, subject string) (Artifact, error) {
	return Artifact{}, errNotImplemented
}

func (v *SamlArtifactVault) BindRequest(artifactID, requestID string) error {
	return errNotImplemented
}

func (v *SamlArtifactVault) Resolve(artifactID, issuer, acs string) (Assertion, error) {
	return Assertion{}, errNotImplemented
}

func (v *SamlArtifactVault) Peek(artifactID string) (ArtifactState, bool) {
	return ArtifactState{}, false
}

func (v *SamlArtifactVault) Discard(artifactID string) error {
	return errNotImplemented
}

func (v *SamlArtifactVault) Stats(issuer string) (IssuerStats, error) {
	return IssuerStats{}, errNotImplemented
}

func (v *SamlArtifactVault) Reap(now time.Time) (ReapReport, error) {
	return ReapReport{}, errNotImplemented
}

func (v *SamlArtifactVault) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (v *SamlArtifactVault) Restore(data []byte) error {
	return errNotImplemented
}
