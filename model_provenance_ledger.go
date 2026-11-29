package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

	ErrInvalidDataset      = errors.New("provenance: dataset id is required")
	ErrDatasetConflict     = errors.New("provenance: dataset already registered with different content")
	ErrDatasetRevoked      = errors.New("provenance: dataset is revoked")
	ErrModelRevoked        = errors.New("provenance: model is revoked")
	ErrInvalidEvidence     = errors.New("provenance: invalid evaluation evidence")
	ErrLineageTooDeep      = errors.New("provenance: lineage exceeds the configured depth")
	ErrLimitExceeded       = errors.New("provenance: ledger hard limit exceeded")
	ErrInvalidRevokeTarget = errors.New("provenance: unsupported revocation target")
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

	defaultMaxLineageDepth  = 64
	hardMaxLineageDepth     = 1024
	maxDatasetEntries       = 4096
	maxModelEntries         = 4096
	maxAttestationsPerModel = 64

	snapshotFormat  = "gsb/batch52-go-safety-other2-04/model-provenance-ledger"
	snapshotVersion = 1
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

type datasetEntry struct {
	Ref          DatasetRef
	Revoked      bool
	RevokedAt    time.Time
	RevokeReason string
}

type ModelProvenanceLedger struct {
	mu sync.Mutex

	cfg ProvenanceConfig

	datasets     map[string]*datasetEntry
	datasetOrder []string

	models     map[string]*Model
	modelOrder []string
	digestToID map[string]string

	admissions []Admission

	derivationMethods map[string]string
	revokeSeq         uint64
	lastRevokeAt      time.Time
	nextModelSeq      uint64
}

type snapshotDatasetState struct {
	Ref          DatasetRef `json:"ref"`
	Revoked      bool       `json:"revoked"`
	RevokedAt    time.Time  `json:"revokedAt"`
	RevokeReason string     `json:"revokeReason"`
}

type snapshotDerivation struct {
	ParentID string `json:"parentId"`
	ChildID  string `json:"childId"`
	Method   string `json:"method"`
}

type snapshotPayload struct {
	Version      int                    `json:"version"`
	NextModelSeq uint64                 `json:"nextModelSeq"`
	RevokeSeq    uint64                 `json:"revokeSeq"`
	LastRevokeAt time.Time              `json:"lastRevokeAt"`
	Datasets     []snapshotDatasetState `json:"datasets"`
	Models       []Model                `json:"models"`
	Admissions   []Admission            `json:"admissions"`
	Derivations  []snapshotDerivation   `json:"derivations"`
}

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

func NewModelProvenanceLedger(cfg ProvenanceConfig) *ModelProvenanceLedger {
	return &ModelProvenanceLedger{
		cfg:               cfg,
		datasets:          make(map[string]*datasetEntry),
		models:            make(map[string]*Model),
		digestToID:        make(map[string]string),
		derivationMethods: make(map[string]string),
	}
}

func (l *ModelProvenanceLedger) ensureInitializedLocked() {
	if l.datasets == nil {
		l.datasets = make(map[string]*datasetEntry)
	}
	if l.models == nil {
		l.models = make(map[string]*Model)
	}
	if l.digestToID == nil {
		l.digestToID = make(map[string]string)
	}
	if l.derivationMethods == nil {
		l.derivationMethods = make(map[string]string)
	}
}

func effectiveMaxLineageDepth(cfg ProvenanceConfig) int {
	depth := cfg.MaxLineageDepth
	if depth <= 0 {
		depth = defaultMaxLineageDepth
	}
	if depth > hardMaxLineageDepth {
		depth = hardMaxLineageDepth
	}
	return depth
}

func cloneDatasetRef(ref DatasetRef) DatasetRef {
	return ref
}

func cloneDatasetRefs(refs []DatasetRef) []DatasetRef {
	if refs == nil {
		return nil
	}
	out := make([]DatasetRef, len(refs))
	for i := range refs {
		out[i] = cloneDatasetRef(refs[i])
	}
	return out
}

func cloneAttestations(atts []Attestation) []Attestation {
	if atts == nil {
		return nil
	}
	out := make([]Attestation, len(atts))
	copy(out, atts)
	return out
}

func cloneModel(m Model) Model {
	m.Datasets = cloneDatasetRefs(m.Datasets)
	m.Attestations = cloneAttestations(m.Attestations)
	if m.Derivations != nil {
		m.Derivations = append([]string(nil), m.Derivations...)
	}
	return m
}

func cloneAdmission(a Admission) Admission {
	if a.Reasons != nil {
		a.Reasons = append([]string(nil), a.Reasons...)
	}
	return a
}

func datasetRefsEqual(a, b []DatasetRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Digest != b[i].Digest || a[i].Source != b[i].Source {
			return false
		}
	}
	return true
}

func attestationsEqual(a, b Attestation) bool {
	return a.Name == b.Name &&
		a.Passed == b.Passed &&
		a.SignedBy == b.SignedBy &&
		a.IssuedAt.Equal(b.IssuedAt) &&
		a.ExpiresAt.Equal(b.ExpiresAt) &&
		a.RedTeam == b.RedTeam
}

func parseSource(source string) (kind, target string) {
	source = strings.TrimSpace(source)
	switch {
	case strings.HasPrefix(source, "dataset:"):
		return RevokeKindDataset, strings.TrimSpace(strings.TrimPrefix(source, "dataset:"))
	case strings.HasPrefix(source, "model:"):
		return RevokeKindModel, strings.TrimSpace(strings.TrimPrefix(source, "model:"))
	default:
		return "", ""
	}
}

func derivationKey(parentID, childID string) string {
	return parentID + "\x00" + childID
}

func appendReasonUnique(reasons []string, reason string) []string {
	if reason == "" {
		return reasons
	}
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func (l *ModelProvenanceLedger) resolveModelLocked(ref string) (*Model, bool) {
	if model, ok := l.models[ref]; ok {
		return model, true
	}
	if id, ok := l.digestToID[ref]; ok {
		if model, found := l.models[id]; found {
			return model, true
		}
	}
	return nil, false
}

func (l *ModelProvenanceLedger) modelDepthLocked(modelID string) int {
	depth := 1
	seen := make(map[string]bool)
	current := modelID
	for current != "" {
		if seen[current] {
			return depth
		}
		seen[current] = true
		model, ok := l.models[current]
		if !ok || model.ParentID == "" {
			break
		}
		depth++
		current = model.ParentID
	}
	return depth
}

func (l *ModelProvenanceLedger) subtreeHeightLocked(modelID string) int {
	height := 0
	seen := make(map[string]bool)
	var walk func(string, int)
	walk = func(id string, level int) {
		if seen[id] {
			return
		}
		seen[id] = true
		if level > height {
			height = level
		}
		model, ok := l.models[id]
		if !ok {
			return
		}
		for _, child := range model.Derivations {
			walk(child, level+1)
		}
	}
	walk(modelID, 0)
	return height
}

func (l *ModelProvenanceLedger) descendantsLocked(modelID string) map[string]bool {
	out := make(map[string]bool)
	queue := []string{modelID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if out[id] {
			continue
		}
		out[id] = true
		model, ok := l.models[id]
		if !ok {
			continue
		}
		queue = append(queue, model.Derivations...)
	}
	return out
}

func (l *ModelProvenanceLedger) RegisterDataset(ds DatasetRef) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	if strings.TrimSpace(ds.ID) == "" {
		return fmt.Errorf("%w: dataset id", ErrInvalidDataset)
	}

	if existing, ok := l.datasets[ds.ID]; ok {
		if existing.Ref.Digest == ds.Digest && existing.Ref.Source == ds.Source {
			return nil
		}
		return fmt.Errorf("%w: dataset %q", ErrDatasetConflict, ds.ID)
	}
	if len(l.datasets) >= maxDatasetEntries {
		return fmt.Errorf("%w: dataset count", ErrLimitExceeded)
	}

	kind, target := parseSource(ds.Source)
	switch kind {
	case RevokeKindDataset:
		if target == "" {
			return fmt.Errorf("%w: dataset %q source dataset:<missing>", ErrDanglingReference, ds.ID)
		}
		if target == ds.ID {
			return fmt.Errorf("%w: dataset %q -> dataset:%s -> dataset:%s", ErrCycle, ds.ID, target, ds.ID)
		}
		if _, ok := l.datasets[target]; !ok {
			return fmt.Errorf("%w: dataset %q source dataset:%s", ErrDanglingReference, ds.ID, target)
		}
	case RevokeKindModel:
		if target == "" {
			return fmt.Errorf("%w: dataset %q source model:<missing>", ErrDanglingReference, ds.ID)
		}
	}

	entry := &datasetEntry{Ref: ds}
	l.datasets[ds.ID] = entry
	l.datasetOrder = append(l.datasetOrder, ds.ID)

	if revoked, cause := l.provenanceRevokedLocked([]DatasetRef{ds}, ""); revoked {
		entry.Revoked = true
		entry.RevokedAt = time.Now().UTC()
		entry.RevokeReason = cause
	}
	return nil
}

func (l *ModelProvenanceLedger) Register(rec ModelRecord) (Model, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	if strings.TrimSpace(rec.Digest) == "" {
		return Model{}, fmt.Errorf("%w: digest", ErrInvalidDigest)
	}
	if len(rec.Datasets) == 0 {
		return Model{}, fmt.Errorf("%w: digest %q", ErrMissingDatasets, rec.Digest)
	}
	if strings.TrimSpace(rec.CodeCommit) == "" {
		return Model{}, fmt.Errorf("%w: digest %q", ErrMissingCode, rec.Digest)
	}
	if strings.TrimSpace(rec.BuildRecord) == "" {
		return Model{}, fmt.Errorf("%w: digest %q", ErrMissingBuild, rec.Digest)
	}

	if existingID, ok := l.digestToID[rec.Digest]; ok {
		existing := l.models[existingID]
		if existing != nil &&
			datasetRefsEqual(existing.Datasets, rec.Datasets) &&
			existing.CodeCommit == rec.CodeCommit &&
			existing.BuildRecord == rec.BuildRecord {
			return cloneModel(*existing), nil
		}
		return Model{}, fmt.Errorf("%w: digest %q", ErrDigestConflict, rec.Digest)
	}

	if len(l.models) >= maxModelEntries {
		return Model{}, fmt.Errorf("%w: model count", ErrLimitExceeded)
	}

	for _, ref := range rec.Datasets {
		if strings.TrimSpace(ref.ID) == "" {
			return Model{}, fmt.Errorf("%w: digest %q contains a blank dataset reference", ErrDanglingReference, rec.Digest)
		}
		if _, ok := l.datasets[ref.ID]; !ok {
			return Model{}, fmt.Errorf("%w: model %q references unregistered dataset %q", ErrDanglingReference, rec.Digest, ref.ID)
		}
	}

	synthetic := &Model{
		Digest:      rec.Digest,
		Datasets:    cloneDatasetRefs(rec.Datasets),
		CodeCommit:  rec.CodeCommit,
		BuildRecord: rec.BuildRecord,
	}
	if _, err := l.analyzeLineageLocked(synthetic, rec.Digest, rec.Datasets); err != nil {
		return Model{}, err
	}

	seq := l.nextModelSeq + 1
	modelID := fmt.Sprintf("model-%d", seq)
	for {
		if _, exists := l.models[modelID]; !exists {
			break
		}
		seq++
		modelID = fmt.Sprintf("model-%d", seq)
	}

	model := &Model{
		ID:           modelID,
		Digest:       rec.Digest,
		Name:         rec.Name,
		Datasets:     cloneDatasetRefs(rec.Datasets),
		CodeCommit:   rec.CodeCommit,
		BuildRecord:  rec.BuildRecord,
		RegisteredAt: rec.RegisteredAt,
	}

	if revoked, cause := l.provenanceRevokedLocked(rec.Datasets, rec.Digest); revoked {
		model.Revoked = true
		model.RevokedAt = rec.RegisteredAt
		model.RevokeReason = cause
	}

	l.nextModelSeq = seq
	l.models[modelID] = model
	l.modelOrder = append(l.modelOrder, modelID)
	l.digestToID[rec.Digest] = modelID

	if model.Revoked {
		l.revokeClosureLocked(RevokeKindModel, modelID, model.RevokeReason, model.RevokedAt)
	}

	return cloneModel(*model), nil
}

func (l *ModelProvenanceLedger) Attest(modelID string, att Attestation, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	model, ok := l.resolveModelLocked(modelID)
	if !ok {
		return fmt.Errorf("%w: model %q", ErrModelNotFound, modelID)
	}
	if model.Revoked {
		return fmt.Errorf("attest model %q: %w", model.ID, errors.Join(ErrModelRevoked, ErrModelNotFound))
	}
	if strings.TrimSpace(att.Name) == "" || strings.TrimSpace(att.SignedBy) == "" {
		return fmt.Errorf("%w: name and signer are required", ErrInvalidEvidence)
	}
	if att.IssuedAt.IsZero() || att.ExpiresAt.IsZero() || !att.ExpiresAt.After(att.IssuedAt) {
		return fmt.Errorf("%w: invalid issuance window", ErrEvidenceExpired)
	}
	if at.Before(att.IssuedAt) {
		return fmt.Errorf("%w: evidence issued in the future", ErrInvalidEvidence)
	}
	if l.evidenceExpiredAt(att, at) {
		return fmt.Errorf("%w: report %q", ErrEvidenceExpired, att.Name)
	}
	for _, existing := range model.Attestations {
		if attestationsEqual(existing, att) {
			return nil
		}
	}
	if len(model.Attestations) >= maxAttestationsPerModel {
		return fmt.Errorf("%w: evidence count", ErrLimitExceeded)
	}

	model.Attestations = append(model.Attestations, att)
	return nil
}

func (l *ModelProvenanceLedger) evidenceExpiredAt(att Attestation, at time.Time) bool {
	if att.ExpiresAt.IsZero() || !at.Before(att.ExpiresAt) {
		return true
	}
	if l.cfg.EvidenceMaxAge > 0 {
		if at.Sub(att.IssuedAt) > l.cfg.EvidenceMaxAge {
			return true
		}
	}
	return false
}

func (l *ModelProvenanceLedger) signerTrusted(env, signer string) bool {
	for _, trusted := range l.cfg.TrustedSigners[env] {
		if trusted == signer {
			return true
		}
	}
	for _, trusted := range l.cfg.TrustedSigners["*"] {
		if trusted == signer {
			return true
		}
	}
	return false
}

func (l *ModelProvenanceLedger) Admit(modelID, env string, at time.Time) (Admission, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	if env != EnvHighRisk && env != EnvRestricted {
		return Admission{}, fmt.Errorf("%w: %q", ErrInvalidEnv, env)
	}
	model, ok := l.resolveModelLocked(modelID)
	if !ok {
		return Admission{}, fmt.Errorf("%w: model %q", ErrModelNotFound, modelID)
	}

	admission := Admission{
		ModelID:  model.ID,
		Env:      env,
		Decision: DecisionAdmit,
		Reasons:  make([]string, 0),
		At:       at,
	}
	deny := false

	revocationCauses := l.revocationCausesLocked(model)
	if model.Revoked || len(revocationCauses) > 0 {
		deny = true
		admission.Reasons = appendReasonUnique(admission.Reasons, "model_revoked")
		for _, cause := range revocationCauses {
			admission.Reasons = appendReasonUnique(admission.Reasons, cause)
		}
	}

	untrusted := make([]string, 0)
	for _, att := range model.Attestations {
		if !l.signerTrusted(env, att.SignedBy) {
			untrusted = appendReasonUnique(untrusted, "untrusted_signer")
			untrusted = appendReasonUnique(untrusted, "untrusted_signer:"+att.SignedBy)
		}
	}
	if len(untrusted) > 0 {
		untrusted = appendReasonUnique(untrusted, "insufficient_evidence")
	}

	if env == EnvHighRisk {
		if _, err := l.analyzeLineageLocked(model, "", nil); err != nil {
			deny = true
			admission.Reasons = appendReasonUnique(admission.Reasons, "incomplete_provenance")
			admission.Reasons = appendReasonUnique(admission.Reasons, err.Error())
		}

		passed := 0
		trustedValid := false
		expired := false
		untrustedValid := false
		notYetValid := false
		for _, att := range model.Attestations {
			if !att.Passed {
				continue
			}
			passed++
			if l.evidenceExpiredAt(att, at) {
				expired = true
				continue
			}
			if at.Before(att.IssuedAt) {
				notYetValid = true
				continue
			}
			if !l.signerTrusted(env, att.SignedBy) {
				untrustedValid = true
				continue
			}
			trustedValid = true
		}

		if !trustedValid {
			deny = true
			switch {
			case passed == 0:
				admission.Reasons = appendReasonUnique(admission.Reasons, "no_passed_evidence")
			default:
				if expired {
					admission.Reasons = appendReasonUnique(admission.Reasons, "evidence_expired")
				}
				if untrustedValid {
					admission.Reasons = appendReasonUnique(admission.Reasons, "insufficient_evidence")
				}
				if notYetValid {
					admission.Reasons = appendReasonUnique(admission.Reasons, "evidence_not_yet_valid")
					admission.Reasons = appendReasonUnique(admission.Reasons, "insufficient_evidence")
				}
				if !expired && !untrustedValid && !notYetValid {
					admission.Reasons = appendReasonUnique(admission.Reasons, "insufficient_evidence")
				}
			}
		}
	}

	for _, reason := range untrusted {
		admission.Reasons = appendReasonUnique(admission.Reasons, reason)
	}
	if deny {
		admission.Decision = DecisionDeny
	}

	l.admissions = append(l.admissions, cloneAdmission(admission))
	return copyAdmission(admission), nil
}

func copyAdmission(a Admission) Admission {
	if a.Reasons != nil {
		a.Reasons = append([]string(nil), a.Reasons...)
	}
	return a
}

func (l *ModelProvenanceLedger) Revoke(target RevokeTarget, reason string, at time.Time) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	kind := target.Kind
	id := target.ID
	switch kind {
	case RevokeKindModel:
		model, ok := l.resolveModelLocked(id)
		if !ok {
			return 0, fmt.Errorf("%w: model %q", ErrModelNotFound, id)
		}
		id = model.ID
	case RevokeKindDataset:
		if _, ok := l.datasets[id]; !ok {
			for datasetID, entry := range l.datasets {
				if entry.Ref.Digest == id {
					id = datasetID
					ok = true
					break
				}
			}
			if !ok {
				return 0, fmt.Errorf("%w: dataset %q", ErrDatasetNotFound, id)
			}
		}
	default:
		return 0, fmt.Errorf("%w: kind %q", ErrInvalidRevokeTarget, kind)
	}

	count, changed := l.revokeClosureLocked(kind, id, reason, at)
	if changed {
		l.revokeSeq++
		if l.lastRevokeAt.IsZero() || (!at.IsZero() && at.After(l.lastRevokeAt)) {
			l.lastRevokeAt = at
		}
	}
	return count, nil
}

func graphNodeKey(kind, id string) string {
	return kind + "\x00" + id
}

func (l *ModelProvenanceLedger) revokeClosureLocked(kind, id, reason string, at time.Time) (int, bool) {
	type queuedNode struct {
		kind string
		id   string
	}

	queue := []queuedNode{{kind: kind, id: id}}
	visited := make(map[string]bool)
	changed := false
	newModels := 0

	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		key := graphNodeKey(node.kind, node.id)
		if visited[key] {
			continue
		}
		visited[key] = true

		switch node.kind {
		case RevokeKindModel:
			model, ok := l.models[node.id]
			if !ok {
				continue
			}
			if !model.Revoked {
				model.Revoked = true
				model.RevokedAt = at
				model.RevokeReason = reason
				newModels++
				changed = true
			}

			for _, childID := range model.Derivations {
				queue = append(queue, queuedNode{kind: RevokeKindModel, id: childID})
			}

			for datasetID, entry := range l.datasets {
				sourceKind, sourceTarget := parseSource(entry.Ref.Source)
				if sourceKind == RevokeKindModel && (sourceTarget == model.Digest || sourceTarget == model.ID) {
					queue = append(queue, queuedNode{kind: RevokeKindDataset, id: datasetID})
				}
			}

		case RevokeKindDataset:
			entry, ok := l.datasets[node.id]
			if !ok {
				continue
			}
			if !entry.Revoked {
				entry.Revoked = true
				entry.RevokedAt = at
				entry.RevokeReason = reason
				changed = true
			}

			for datasetID, childEntry := range l.datasets {
				sourceKind, sourceTarget := parseSource(childEntry.Ref.Source)
				if sourceKind == RevokeKindDataset && sourceTarget == node.id {
					queue = append(queue, queuedNode{kind: RevokeKindDataset, id: datasetID})
				}
			}

			for modelID, model := range l.models {
				for _, ref := range model.Datasets {
					if ref.ID == node.id {
						queue = append(queue, queuedNode{kind: RevokeKindModel, id: modelID})
						break
					}
				}
			}
		}
	}
	return newModels, changed
}

func (l *ModelProvenanceLedger) modelRevokedCauseLocked(model *Model, seen map[string]bool) string {
	if model == nil {
		return ""
	}
	if model.Revoked {
		return "model_revoked:" + model.ID
	}
	if model.ParentID == "" || seen[model.ID] {
		return ""
	}
	seen[model.ID] = true
	parent, ok := l.models[model.ParentID]
	if !ok {
		return ""
	}
	if cause := l.modelRevokedCauseLocked(parent, seen); cause != "" {
		return cause
	}
	return ""
}

func (l *ModelProvenanceLedger) provenanceRevokedLocked(datasets []DatasetRef, rootDigest string) (bool, string) {
	visitedDatasets := make(map[string]bool)
	visitedModels := make(map[string]bool)
	modelSeen := make(map[string]bool)
	queue := make([]DatasetRef, 0, len(datasets))
	queue = append(queue, datasets...)

	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		if visitedDatasets[ref.ID] {
			continue
		}
		visitedDatasets[ref.ID] = true

		entry, ok := l.datasets[ref.ID]
		if !ok {
			continue
		}
		if entry.Revoked {
			return true, "dataset_revoked:" + entry.Ref.ID
		}

		sourceKind, sourceTarget := parseSource(entry.Ref.Source)
		switch sourceKind {
		case RevokeKindDataset:
			if target, ok := l.datasets[sourceTarget]; ok {
				queue = append(queue, target.Ref)
			}
		case RevokeKindModel:
			if rootDigest != "" && sourceTarget == rootDigest {
				continue
			}
			model, ok := l.resolveModelLocked(sourceTarget)
			if !ok {
				continue
			}
			if cause := l.modelRevokedCauseLocked(model, modelSeen); cause != "" {
				return true, cause
			}
			if !visitedModels[model.ID] {
				visitedModels[model.ID] = true
				queue = append(queue, model.Datasets...)
			}
		}
	}
	return false, ""
}

func (l *ModelProvenanceLedger) revocationCausesLocked(model *Model) []string {
	reasons := make([]string, 0)
	seenModels := make(map[string]bool)
	for current := model; current != nil && current.ParentID != ""; {
		if seenModels[current.ID] {
			break
		}
		seenModels[current.ID] = true
		parent, ok := l.models[current.ParentID]
		if !ok {
			reasons = appendReasonUnique(reasons, "missing_parent:"+current.ParentID)
			break
		}
		if parent.Revoked {
			reasons = appendReasonUnique(reasons, "parent_revoked:"+parent.ID)
		}
		current = parent
	}

	visitedDatasets := make(map[string]bool)
	visitedModels := make(map[string]bool)
	queue := append([]DatasetRef(nil), model.Datasets...)
	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		if visitedDatasets[ref.ID] {
			continue
		}
		visitedDatasets[ref.ID] = true

		entry, ok := l.datasets[ref.ID]
		if !ok {
			continue
		}
		if entry.Revoked {
			reasons = appendReasonUnique(reasons, "dataset_revoked:"+entry.Ref.ID)
		}
		sourceKind, sourceTarget := parseSource(entry.Ref.Source)
		switch sourceKind {
		case RevokeKindDataset:
			if child, ok := l.datasets[sourceTarget]; ok {
				queue = append(queue, child.Ref)
			}
		case RevokeKindModel:
			referenced, ok := l.resolveModelLocked(sourceTarget)
			if !ok {
				continue
			}
			if referenced.Revoked {
				reasons = appendReasonUnique(reasons, "model_source_revoked:"+referenced.ID)
			}
			if !visitedModels[referenced.ID] {
				visitedModels[referenced.ID] = true
				queue = append(queue, referenced.Datasets...)
			}
		}
	}
	return reasons
}

func (l *ModelProvenanceLedger) Trace(modelID string) (Lineage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	model, ok := l.resolveModelLocked(modelID)
	if !ok {
		return Lineage{}, fmt.Errorf("%w: model %q", ErrModelNotFound, modelID)
	}
	lineage, err := l.analyzeLineageLocked(model, "", nil)
	if err != nil {
		return lineage, err
	}
	lineage.ModelID = model.ID
	lineage.Code = model.CodeCommit
	return lineage, nil
}

func (l *ModelProvenanceLedger) analyzeLineageLocked(root *Model, syntheticDigest string, direct []DatasetRef) (Lineage, error) {
	lineage := Lineage{
		Datasets: make([]string, 0),
		Path:     make([]string, 0),
	}
	if root != nil {
		lineage.ModelID = root.ID
		lineage.Code = root.CodeCommit
	}

	synthetic := root == nil || root.ID == ""
	digest := syntheticDigest
	if root != nil {
		digest = root.Digest
		direct = root.Datasets
	}
	if digest == "" {
		return lineage, fmt.Errorf("%w: empty root model digest", ErrDanglingReference)
	}
	rootModel := &Model{Digest: digest, Datasets: direct}
	if root != nil {
		rootModel = root
	}

	colors := make(map[string]int)
	stack := make([]string, 0)
	maxDepth := 1

	nodeDisplay := func(kind, id string) string {
		return kind + ":" + id
	}

	var walkDataset func(string, int) error
	var walkModel func(*Model, bool, int) error

	cycleError := func(node string) error {
		index := 0
		for i, item := range stack {
			if item == node {
				index = i
				break
			}
		}
		cyclePath := append(append([]string(nil), stack[index:]...), node)
		lineage.CycleAt = node
		return fmt.Errorf("%w: cycle at %s", ErrCycle, strings.Join(cyclePath, " -> "))
	}

	walkModel = func(model *Model, isSynthetic bool, depth int) error {
		if depth > hardMaxLineageDepth {
			return fmt.Errorf("%w: depth %d", ErrLineageTooDeep, depth)
		}
		if depth > maxDepth {
			maxDepth = depth
		}
		node := nodeDisplay(RevokeKindModel, model.Digest)
		switch colors[node] {
		case 1:
			return cycleError(node)
		case 2:
			return nil
		}
		colors[node] = 1
		stack = append(stack, node)

		if !isSynthetic && model.ParentID != "" {
			parent, ok := l.models[model.ParentID]
			if !ok {
				stack = stack[:len(stack)-1]
				return fmt.Errorf("%w: model %q parent %q", ErrDanglingReference, model.ID, model.ParentID)
			}
			if err := walkModel(parent, false, depth+1); err != nil {
				stack = stack[:len(stack)-1]
				return err
			}
		}

		if model.ID != "" {
			lineage.Path = append(lineage.Path, model.ID)
		} else {
			lineage.Path = append(lineage.Path, node)
		}

		for _, ref := range model.Datasets {
			if err := walkDataset(ref.ID, depth+1); err != nil {
				stack = stack[:len(stack)-1]
				return err
			}
		}

		colors[node] = 2
		stack = stack[:len(stack)-1]
		return nil
	}

	seenDatasets := make(map[string]bool)
	walkDataset = func(datasetID string, depth int) error {
		if depth > hardMaxLineageDepth {
			return fmt.Errorf("%w: depth %d", ErrLineageTooDeep, depth)
		}
		if depth > maxDepth {
			maxDepth = depth
		}
		node := nodeDisplay(RevokeKindDataset, datasetID)
		switch colors[node] {
		case 1:
			return cycleError(node)
		case 2:
			return nil
		}

		entry, ok := l.datasets[datasetID]
		if !ok {
			return fmt.Errorf("%w: missing dataset %q", ErrDanglingReference, datasetID)
		}

		colors[node] = 1
		stack = append(stack, node)
		lineage.Path = append(lineage.Path, entry.Ref.ID)
		if !seenDatasets[entry.Ref.ID] {
			seenDatasets[entry.Ref.ID] = true
			lineage.Datasets = append(lineage.Datasets, entry.Ref.ID)
		}

		sourceKind, sourceTarget := parseSource(entry.Ref.Source)
		switch sourceKind {
		case RevokeKindDataset:
			if _, ok := l.datasets[sourceTarget]; !ok {
				stack = stack[:len(stack)-1]
				return fmt.Errorf("%w: dataset %q -> dataset:%s", ErrDanglingReference, entry.Ref.ID, sourceTarget)
			}
			if err := walkDataset(sourceTarget, depth+1); err != nil {
				stack = stack[:len(stack)-1]
				return err
			}
		case RevokeKindModel:
			if sourceTarget == "" {
				stack = stack[:len(stack)-1]
				return fmt.Errorf("%w: dataset %q -> model:<missing>", ErrDanglingReference, entry.Ref.ID)
			}
			if synthetic && sourceTarget == digest {
				if err := walkModel(rootModel, true, depth+1); err != nil {
					stack = stack[:len(stack)-1]
					return err
				}
				break
			}
			referenced, ok := l.resolveModelLocked(sourceTarget)
			if !ok {
				stack = stack[:len(stack)-1]
				return fmt.Errorf("%w: dataset %q -> model:%s", ErrDanglingReference, entry.Ref.ID, sourceTarget)
			}
			if err := walkModel(referenced, false, depth+1); err != nil {
				stack = stack[:len(stack)-1]
				return err
			}
		}

		colors[node] = 2
		stack = stack[:len(stack)-1]
		return nil
	}

	if err := walkModel(rootModel, synthetic, 1); err != nil {
		return lineage, err
	}
	if root != nil {
		if derivationDepth := l.modelDepthLocked(root.ID); derivationDepth > maxDepth {
			maxDepth = derivationDepth
		}
	}
	lineage.Depth = maxDepth
	return lineage, nil
}

func (l *ModelProvenanceLedger) Status(modelID string) (Model, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	model, ok := l.resolveModelLocked(modelID)
	if !ok {
		return Model{}, false
	}
	return cloneModel(*model), true
}

func (l *ModelProvenanceLedger) Derive(parentID, childID, method string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	parent, ok := l.resolveModelLocked(parentID)
	if !ok {
		return fmt.Errorf("derive parent %q: %w", parentID, errors.Join(ErrDerivationConflict, ErrModelNotFound))
	}
	child, ok := l.resolveModelLocked(childID)
	if !ok {
		return fmt.Errorf("derive child %q: %w", childID, errors.Join(ErrDerivationConflict, ErrModelNotFound))
	}
	if parent.ID == child.ID {
		return fmt.Errorf("%w: model %q cannot derive itself", ErrDerivationConflict, parent.ID)
	}

	if child.ParentID != "" {
		if child.ParentID != parent.ID {
			return fmt.Errorf("%w: child %q already has parent %q", ErrDerivationConflict, child.ID, child.ParentID)
		}
		if !containsID(parent.Derivations, child.ID) {
			parent.Derivations = append(parent.Derivations, child.ID)
		}
		l.derivationMethods[derivationKey(parent.ID, child.ID)] = method
		if parent.Revoked {
			reason := parent.RevokeReason
			if reason == "" {
				reason = "parent_revoked:" + parent.ID
			}
			l.revokeClosureLocked(RevokeKindModel, parent.ID, reason, parent.RevokedAt)
		}
		return nil
	}

	if descendants := l.descendantsLocked(child.ID); descendants[parent.ID] {
		return fmt.Errorf("%w: derivation cycle %q -> %q", ErrDerivationConflict, parent.ID, child.ID)
	}
	for current := parent; current != nil && current.ParentID != ""; {
		if current.ParentID == child.ID {
			return fmt.Errorf("%w: derivation cycle %q -> %q", ErrDerivationConflict, parent.ID, child.ID)
		}
		next, ok := l.models[current.ParentID]
		if !ok {
			break
		}
		current = next
	}

	maxDepth := effectiveMaxLineageDepth(l.cfg)
	parentDepth := l.modelDepthLocked(parent.ID)
	childDepth := parentDepth + 1
	projectedDepth := childDepth + l.subtreeHeightLocked(child.ID)
	if childDepth > maxDepth || projectedDepth > maxDepth {
		return fmt.Errorf("%w: parent %q child %q depth %d limit %d", ErrLineageTooDeep, parent.ID, child.ID, projectedDepth, maxDepth)
	}

	child.ParentID = parent.ID
	parent.Derivations = append(parent.Derivations, child.ID)
	l.derivationMethods[derivationKey(parent.ID, child.ID)] = method

	if parent.Revoked {
		reason := parent.RevokeReason
		if reason == "" {
			reason = "parent_revoked:" + parent.ID
		}
		l.revokeClosureLocked(RevokeKindModel, parent.ID, reason, parent.RevokedAt)
	}
	return nil
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func (l *ModelProvenanceLedger) Datasets() []DatasetRef {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	out := make([]DatasetRef, 0, len(l.datasetOrder))
	for _, id := range l.datasetOrder {
		if entry, ok := l.datasets[id]; ok {
			out = append(out, cloneDatasetRef(entry.Ref))
		}
	}
	return out
}

func (l *ModelProvenanceLedger) AdmissionsFor(modelID string) []Admission {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureInitializedLocked()

	model, ok := l.resolveModelLocked(modelID)
	if !ok {
		return nil
	}
	out := make([]Admission, 0)
	for _, admission := range l.admissions {
		if admission.ModelID == model.ID {
			out = append(out, cloneAdmission(admission))
		}
	}
	return out
}

func (l *ModelProvenanceLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	payload := snapshotPayload{
		Version:      snapshotVersion,
		NextModelSeq: l.nextModelSeq,
		RevokeSeq:    l.revokeSeq,
		LastRevokeAt: l.lastRevokeAt,
		Datasets:     make([]snapshotDatasetState, 0, len(l.datasetOrder)),
		Models:       make([]Model, 0, len(l.modelOrder)),
		Admissions:   make([]Admission, 0, len(l.admissions)),
		Derivations:  make([]snapshotDerivation, 0, len(l.derivationMethods)),
	}
	for _, id := range l.datasetOrder {
		entry, ok := l.datasets[id]
		if !ok {
			continue
		}
		payload.Datasets = append(payload.Datasets, snapshotDatasetState{
			Ref:          cloneDatasetRef(entry.Ref),
			Revoked:      entry.Revoked,
			RevokedAt:    entry.RevokedAt,
			RevokeReason: entry.RevokeReason,
		})
	}
	for _, id := range l.modelOrder {
		model, ok := l.models[id]
		if !ok {
			continue
		}
		payload.Models = append(payload.Models, cloneModel(*model))
	}
	for _, admission := range l.admissions {
		payload.Admissions = append(payload.Admissions, cloneAdmission(admission))
	}
	for _, model := range payload.Models {
		for _, childID := range model.Derivations {
			payload.Derivations = append(payload.Derivations, snapshotDerivation{
				ParentID: model.ID,
				ChildID:  childID,
				Method:   l.derivationMethods[derivationKey(model.ID, childID)],
			})
		}
	}
	l.mu.Unlock()

	sort.Slice(payload.Derivations, func(i, j int) bool {
		if payload.Derivations[i].ParentID != payload.Derivations[j].ParentID {
			return payload.Derivations[i].ParentID < payload.Derivations[j].ParentID
		}
		return payload.Derivations[i].ChildID < payload.Derivations[j].ChildID
	})

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  json.RawMessage(rawPayload),
	}
	return json.Marshal(envelope)
}

func (l *ModelProvenanceLedger) Restore(data []byte) error {
	badSnapshot := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
	}
	if len(data) == 0 {
		return badSnapshot("empty payload")
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return badSnapshot("cannot decode envelope: %v", err)
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVersion {
		return badSnapshot("unsupported format or version")
	}
	if len(envelope.Payload) == 0 {
		return badSnapshot("empty inner payload")
	}
	sum := sha256.Sum256(envelope.Payload)
	if !bytes.Equal([]byte(envelope.Checksum), []byte(hex.EncodeToString(sum[:]))) {
		return badSnapshot("checksum mismatch")
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return badSnapshot("cannot decode payload: %v", err)
	}
	if payload.Version != snapshotVersion {
		return badSnapshot("unsupported payload version")
	}
	if len(payload.Datasets) > maxDatasetEntries || len(payload.Models) > maxModelEntries {
		return badSnapshot("hard limit exceeded")
	}

	datasets := make(map[string]*datasetEntry, len(payload.Datasets))
	datasetOrder := make([]string, 0, len(payload.Datasets))
	for _, state := range payload.Datasets {
		if strings.TrimSpace(state.Ref.ID) == "" {
			return badSnapshot("dataset with blank id")
		}
		if _, exists := datasets[state.Ref.ID]; exists {
			return badSnapshot("duplicate dataset %q", state.Ref.ID)
		}
		entry := &datasetEntry{
			Ref:          cloneDatasetRef(state.Ref),
			Revoked:      state.Revoked,
			RevokedAt:    state.RevokedAt,
			RevokeReason: state.RevokeReason,
		}
		datasets[state.Ref.ID] = entry
		datasetOrder = append(datasetOrder, state.Ref.ID)
	}

	models := make(map[string]*Model, len(payload.Models))
	modelOrder := make([]string, 0, len(payload.Models))
	digestToID := make(map[string]string, len(payload.Models))
	maxModelSeq := uint64(0)
	for _, state := range payload.Models {
		model := cloneModel(state)
		if strings.TrimSpace(model.ID) == "" || strings.TrimSpace(model.Digest) == "" {
			return badSnapshot("model with blank id or digest")
		}
		if _, exists := models[model.ID]; exists {
			return badSnapshot("duplicate model id %q", model.ID)
		}
		if existing, exists := digestToID[model.Digest]; exists {
			return badSnapshot("duplicate model digest %q (ids %q and %q)", model.Digest, existing, model.ID)
		}
		if len(model.Datasets) == 0 || len(model.Attestations) > maxAttestationsPerModel {
			return badSnapshot("model %q has invalid provenance or evidence count", model.ID)
		}
		for _, ref := range model.Datasets {
			if _, exists := datasets[ref.ID]; !exists {
				return badSnapshot("model %q references missing dataset %q", model.ID, ref.ID)
			}
		}
		models[model.ID] = &model
		modelOrder = append(modelOrder, model.ID)
		digestToID[model.Digest] = model.ID
		if strings.HasPrefix(model.ID, "model-") {
			var seq uint64
			if _, err := fmt.Sscanf(strings.TrimPrefix(model.ID, "model-"), "%d", &seq); err == nil && seq > maxModelSeq {
				maxModelSeq = seq
			}
		}
	}

	expectedChildren := make(map[string]map[string]bool)
	for _, id := range modelOrder {
		model := models[id]
		if model.ParentID == "" {
			continue
		}
		if model.ParentID == model.ID {
			return badSnapshot("model %q is its own parent", model.ID)
		}
		parent, exists := models[model.ParentID]
		if !exists {
			return badSnapshot("model %q references missing parent %q", model.ID, model.ParentID)
		}
		_ = parent
		if expectedChildren[model.ParentID] == nil {
			expectedChildren[model.ParentID] = make(map[string]bool)
		}
		expectedChildren[model.ParentID][model.ID] = true
	}
	for _, id := range modelOrder {
		model := models[id]
		got := make(map[string]bool)
		for _, childID := range model.Derivations {
			if _, exists := models[childID]; !exists {
				return badSnapshot("model %q derives missing child %q", model.ID, childID)
			}
			if models[childID].ParentID != model.ID {
				return badSnapshot("model %q lists child %q with inconsistent parent", model.ID, childID)
			}
			got[childID] = true
		}
		want := expectedChildren[model.ID]
		if len(got) != len(want) {
			return badSnapshot("model %q derivation list mismatch", model.ID)
		}
		for childID := range want {
			if !got[childID] {
				return badSnapshot("model %q derivation list missing child %q", model.ID, childID)
			}
		}
	}
	if hasDerivationCycle(models) {
		return badSnapshot("derivation graph contains a cycle")
	}

	derivationMethods := make(map[string]string, len(payload.Derivations))
	for _, edge := range payload.Derivations {
		parent, parentOK := models[edge.ParentID]
		child, childOK := models[edge.ChildID]
		if !parentOK || !childOK || child.ParentID != parent.ID {
			return badSnapshot("invalid derivation edge %q -> %q", edge.ParentID, edge.ChildID)
		}
		derivationMethods[derivationKey(edge.ParentID, edge.ChildID)] = edge.Method
	}

	admissions := make([]Admission, 0, len(payload.Admissions))
	for _, state := range payload.Admissions {
		admission := cloneAdmission(state)
		if _, exists := models[admission.ModelID]; !exists {
			return badSnapshot("admission references missing model %q", admission.ModelID)
		}
		if admission.Env != EnvHighRisk && admission.Env != EnvRestricted {
			return badSnapshot("admission has invalid environment %q", admission.Env)
		}
		if admission.Decision != DecisionAdmit && admission.Decision != DecisionDeny {
			return badSnapshot("admission has invalid decision %q", admission.Decision)
		}
		admissions = append(admissions, admission)
	}

	nextModelSeq := payload.NextModelSeq
	if nextModelSeq < maxModelSeq {
		nextModelSeq = maxModelSeq
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.datasets = datasets
	l.datasetOrder = datasetOrder
	l.models = models
	l.modelOrder = modelOrder
	l.digestToID = digestToID
	l.admissions = admissions
	l.derivationMethods = derivationMethods
	l.revokeSeq = payload.RevokeSeq
	l.lastRevokeAt = payload.LastRevokeAt
	l.nextModelSeq = nextModelSeq
	return nil
}

func hasDerivationCycle(models map[string]*Model) bool {
	colors := make(map[string]int)
	var walk func(string) bool
	walk = func(id string) bool {
		switch colors[id] {
		case 1:
			return true
		case 2:
			return false
		}
		colors[id] = 1
		model, ok := models[id]
		if ok {
			for _, childID := range model.Derivations {
				if walk(childID) {
					return true
				}
			}
		}
		colors[id] = 2
		return false
	}
	for id := range models {
		if walk(id) {
			return true
		}
	}
	return false
}
