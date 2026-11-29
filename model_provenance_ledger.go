package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDigest      = errors.New("provenance: model digest is required")
	ErrMissingDatasets    = errors.New("provenance: at least one dataset reference is required")
	ErrMissingCode        = errors.New("provenance: code commit is required")
	ErrMissingBuild       = errors.New("provenance: build record is required")
	ErrDigestConflict     = errors.New("provenance: digest already registered with different provenance")
	ErrDanglingReference  = errors.New("provenance: referenced dataset or model is missing")
	ErrCycle              = errors.New("provenance: provenance graph contains a cycle")
	ErrModelNotFound      = errors.New("provenance: model not found")
	ErrDatasetNotFound    = errors.New("provenance: dataset not found")
	ErrEvidenceExpired    = errors.New("provenance: evaluation evidence is expired")
	ErrInvalidEnv         = errors.New("provenance: unsupported environment")
	ErrDerivationConflict = errors.New("provenance: derivation parent or child is invalid")
	ErrBadSnapshot        = errors.New("provenance: malformed snapshot payload")
)

const (
	EnvRestricted = "restricted"
	EnvHighRisk   = "high-risk"

	ModelRegistered = "registered"
	ModelRevoked    = "revoked"

	DecisionAdmit = "admit"
	DecisionDeny  = "deny"

	RevokeKindModel   = "model"
	RevokeKindDataset = "dataset"
)

// ProvenanceConfig carries environment trust and evidence freshness limits.
type ProvenanceConfig struct {
	TrustedSigners  map[string][]string
	EvidenceMaxAge  time.Duration
	MaxLineageDepth int
}

// DatasetRef is one training data reference, optionally chained to another source.
type DatasetRef struct {
	ID     string
	Digest string
	Source string
}

// ModelRecord is the provenance submitted when a model artifact is registered.
type ModelRecord struct {
	Digest       string
	Name         string
	Datasets     []DatasetRef
	CodeCommit   string
	BuildRecord  string
	RegisteredAt time.Time
}

// Attestation is one evaluation report attached to a model.
type Attestation struct {
	Name      string
	Passed    bool
	SignedBy  string
	IssuedAt  time.Time
	ExpiresAt time.Time
	RedTeam   bool
}

// Model is the registered artifact plus revocation and derivation state.
type Model struct {
	ID           string
	Digest       string
	Name         string
	Datasets     []DatasetRef
	CodeCommit   string
	BuildRecord  string
	RegisteredAt time.Time
	Attestations []Attestation
	Revoked      bool
	RevokedAt    time.Time
	RevokeReason string
	ParentID     string
	Derivations  []string
}

// Admission is one environment decision returned by Admit.
type Admission struct {
	ModelID  string
	Env      string
	Decision string
	Reasons  []string
	At       time.Time
}

// Lineage is the resolved source path of a model.
type Lineage struct {
	ModelID  string
	Datasets []string
	Code     string
	Depth    int
	Path     []string
	CycleAt  string
}

// RevokeTarget selects a model or dataset to revoke.
type RevokeTarget struct {
	Kind string
	ID   string
}

type ModelProvenanceLedger struct {
	cfg ProvenanceConfig
}

func NewModelProvenanceLedger(cfg ProvenanceConfig) *ModelProvenanceLedger {
	return &ModelProvenanceLedger{cfg: cfg}
}

func (l *ModelProvenanceLedger) RegisterDataset(ds DatasetRef) error {
	return errNotImplemented
}

func (l *ModelProvenanceLedger) Register(rec ModelRecord) (Model, error) {
	return Model{}, errNotImplemented
}

func (l *ModelProvenanceLedger) Attest(modelID string, att Attestation, at time.Time) error {
	return errNotImplemented
}

func (l *ModelProvenanceLedger) Admit(modelID, env string, at time.Time) (Admission, error) {
	return Admission{}, errNotImplemented
}

func (l *ModelProvenanceLedger) Revoke(target RevokeTarget, reason string, at time.Time) (int, error) {
	return 0, errNotImplemented
}

func (l *ModelProvenanceLedger) Trace(modelID string) (Lineage, error) {
	return Lineage{}, errNotImplemented
}

func (l *ModelProvenanceLedger) Status(modelID string) (Model, bool) {
	return Model{}, false
}

func (l *ModelProvenanceLedger) Derive(parentID, childID, method string) error {
	return errNotImplemented
}

func (l *ModelProvenanceLedger) Datasets() []DatasetRef {
	return nil
}

func (l *ModelProvenanceLedger) AdmissionsFor(modelID string) []Admission {
	return nil
}

func (l *ModelProvenanceLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *ModelProvenanceLedger) Restore(data []byte) error {
	return errNotImplemented
}
