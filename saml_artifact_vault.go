package task

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotVersion = 1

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

type tombstone struct {
	Digest     string    `json:"digest"`
	RedeemedAt time.Time `json:"redeemed_at"`
}

type snapshotTombstone struct {
	Issuer     string    `json:"issuer"`
	ArtifactID string    `json:"artifact_id"`
	Digest     string    `json:"digest"`
	RedeemedAt time.Time `json:"redeemed_at"`
}

type vaultSnapshot struct {
	Version    int                 `json:"version"`
	Artifacts  []Artifact          `json:"artifacts"`
	Tombstones []snapshotTombstone `json:"tombstones"`
}

// SamlArtifactVault stores short lived artifacts and redeems them exactly once.
type SamlArtifactVault struct {
	mu         sync.Mutex
	cfg        VaultConfig
	now        time.Time
	artifacts  map[string]Artifact
	tombstones map[string]map[string]tombstone
}

func NewSamlArtifactVault(cfg VaultConfig) *SamlArtifactVault {
	return &SamlArtifactVault{
		cfg:        cfg,
		now:        time.Now(),
		artifacts:  make(map[string]Artifact),
		tombstones: make(map[string]map[string]tombstone),
	}
}

func (v *SamlArtifactVault) SetNow(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = now
}

func (v *SamlArtifactVault) Issue(issuer, acs, requestID, assertionID, subject string) (Artifact, error) {
	if strings.TrimSpace(issuer) == "" {
		return Artifact{}, ErrInvalidIssuer
	}
	if !isHTTPSAbsoluteURL(acs) {
		return Artifact{}, ErrInvalidACS
	}
	if strings.TrimSpace(assertionID) == "" || strings.TrimSpace(subject) == "" {
		return Artifact{}, ErrInvalidAssertion
	}
	if strings.TrimSpace(requestID) == "" {
		requestID = ""
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	live := 0
	for _, artifact := range v.artifacts {
		if artifact.Issuer == issuer && v.now.Before(artifact.ExpiresAt) {
			live++
		}
	}
	if live >= v.cfg.MaxPerIssuer {
		return Artifact{}, ErrIssuerCapacity
	}

	artifactID, err := v.newArtifactIDLocked()
	if err != nil {
		return Artifact{}, err
	}
	artifact := Artifact{
		ID:          artifactID,
		Type:        ArtifactTypeSAML2,
		Issuer:      issuer,
		ACS:         acs,
		RequestID:   requestID,
		AssertionID: assertionID,
		Subject:     subject,
		Digest:      assertionDigest(assertionID),
		IssuedAt:    v.now,
		ExpiresAt:   v.now.Add(v.cfg.ArtifactTTL),
	}
	v.artifacts[artifact.ID] = artifact
	return artifact, nil
}

func (v *SamlArtifactVault) BindRequest(artifactID, requestID string) error {
	if strings.TrimSpace(requestID) == "" {
		return ErrRequestIDRequired
	}
	if !isSAML2ArtifactID(artifactID) {
		return ErrArtifactType
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	artifact, ok := v.artifacts[artifactID]
	if !ok {
		if _, _, found := v.findTombstoneLocked(artifactID, v.now); found {
			return ErrArtifactRedeemed
		}
		return ErrArtifactUnknown
	}
	if artifact.RequestID != "" {
		return ErrRequestAlreadyBound
	}
	artifact.RequestID = requestID
	v.artifacts[artifactID] = artifact
	return nil
}

func (v *SamlArtifactVault) Resolve(artifactID, issuer, acs string) (Assertion, error) {
	if !isSAML2ArtifactID(artifactID) {
		return Assertion{}, ErrArtifactType
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if owner, _, found := v.findTombstoneLocked(artifactID, v.now); found {
		if issuer != owner {
			return Assertion{}, ErrIssuerMismatch
		}
		return Assertion{}, ErrArtifactRedeemed
	}

	artifact, ok := v.artifacts[artifactID]
	if !ok {
		return Assertion{}, ErrArtifactUnknown
	}
	if artifact.Issuer != issuer {
		return Assertion{}, ErrIssuerMismatch
	}
	if artifact.ACS != acs {
		return Assertion{}, ErrACSMismatch
	}
	if v.now.Before(artifact.IssuedAt) {
		return Assertion{}, ErrArtifactNotYetValid
	}
	if !v.now.Before(artifact.ExpiresAt) {
		return Assertion{}, ErrArtifactExpired
	}
	if artifact.RequestID == "" {
		return Assertion{}, ErrRequestIDRequired
	}

	remaining := artifact.ExpiresAt.Sub(v.now)
	if remaining < 0 {
		remaining = 0
	}
	assertion := Assertion{
		ArtifactID:  artifact.ID,
		AssertionID: artifact.AssertionID,
		Issuer:      artifact.Issuer,
		Subject:     artifact.Subject,
		Digest:      artifact.Digest,
		ConsumedAt:  v.now,
		Remaining:   remaining,
	}
	delete(v.artifacts, artifactID)
	v.addTombstoneLocked(artifact.Issuer, artifact.ID, artifact.Digest, v.now)
	return assertion, nil
}

func (v *SamlArtifactVault) Peek(artifactID string) (ArtifactState, bool) {
	if !isSAML2ArtifactID(artifactID) {
		return ArtifactState{}, false
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if owner, _, found := v.findTombstoneLocked(artifactID, v.now); found {
		return ArtifactState{
			ID:     artifactID,
			Issuer: owner,
			State:  StateRedeemed,
		}, true
	}

	artifact, ok := v.artifacts[artifactID]
	if !ok {
		return ArtifactState{}, false
	}
	remaining := artifact.ExpiresAt.Sub(v.now)
	if remaining < 0 {
		remaining = 0
	}
	state := ArtifactState{
		ID:        artifact.ID,
		Issuer:    artifact.Issuer,
		ACS:       artifact.ACS,
		RequestID: artifact.RequestID,
		ExpiresAt: artifact.ExpiresAt,
		Remaining: remaining,
		State:     StatePending,
	}
	if !v.now.Before(artifact.ExpiresAt) {
		state.State = StateExpired
	}
	return state, true
}

func (v *SamlArtifactVault) Discard(artifactID string) error {
	if !isSAML2ArtifactID(artifactID) {
		return ErrArtifactType
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if _, ok := v.artifacts[artifactID]; !ok {
		if _, _, found := v.findTombstoneLocked(artifactID, v.now); found {
			return ErrArtifactRedeemed
		}
		return ErrArtifactUnknown
	}
	delete(v.artifacts, artifactID)
	return nil
}

func (v *SamlArtifactVault) Stats(issuer string) (IssuerStats, error) {
	if strings.TrimSpace(issuer) == "" {
		return IssuerStats{}, ErrInvalidIssuer
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	v.pruneExpiredTombstonesLocked(v.now)
	stats := IssuerStats{
		Issuer:   issuer,
		Capacity: v.cfg.MaxPerIssuer,
	}
	for _, artifact := range v.artifacts {
		if artifact.Issuer != issuer {
			continue
		}
		if v.now.Before(artifact.ExpiresAt) {
			stats.Live++
		} else {
			stats.Expired++
		}
	}
	stats.Tombstones = len(v.tombstones[issuer])
	stats.Redeemed = stats.Tombstones
	return stats, nil
}

func (v *SamlArtifactVault) Reap(now time.Time) (ReapReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	report := ReapReport{}
	for artifactID, artifact := range v.artifacts {
		if !now.Before(artifact.ExpiresAt) {
			delete(v.artifacts, artifactID)
			report.Expired++
		}
	}
	for issuer, bucket := range v.tombstones {
		for artifactID, tombstone := range bucket {
			if v.tombstoneExpired(tombstone, now) {
				delete(bucket, artifactID)
				report.TombstonesDropped++
			}
		}
		if len(bucket) == 0 {
			delete(v.tombstones, issuer)
		}
	}
	report.Remaining = len(v.artifacts) + v.tombstoneCountLocked()
	return report, nil
}

func (v *SamlArtifactVault) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	snapshot := vaultSnapshot{
		Version:   snapshotVersion,
		Artifacts: make([]Artifact, 0, len(v.artifacts)),
		Tombstones: make([]snapshotTombstone, 0,
			v.tombstoneCountLocked()),
	}
	for _, artifact := range v.artifacts {
		snapshot.Artifacts = append(snapshot.Artifacts, artifact)
	}
	for issuer, bucket := range v.tombstones {
		for artifactID, tombstone := range bucket {
			snapshot.Tombstones = append(snapshot.Tombstones, snapshotTombstone{
				Issuer:     issuer,
				ArtifactID: artifactID,
				Digest:     tombstone.Digest,
				RedeemedAt: tombstone.RedeemedAt,
			})
		}
	}
	sort.Slice(snapshot.Artifacts, func(i, j int) bool {
		return snapshot.Artifacts[i].ID < snapshot.Artifacts[j].ID
	})
	sort.Slice(snapshot.Tombstones, func(i, j int) bool {
		if snapshot.Tombstones[i].Issuer != snapshot.Tombstones[j].Issuer {
			return snapshot.Tombstones[i].Issuer < snapshot.Tombstones[j].Issuer
		}
		return snapshot.Tombstones[i].ArtifactID < snapshot.Tombstones[j].ArtifactID
	})
	return json.Marshal(snapshot)
}

func (v *SamlArtifactVault) Restore(data []byte) error {
	var snapshot vaultSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	artifacts := make(map[string]Artifact, len(snapshot.Artifacts))
	for _, artifact := range snapshot.Artifacts {
		if !validArtifactForSnapshot(artifact) {
			return ErrBadSnapshot
		}
		if _, exists := artifacts[artifact.ID]; exists {
			return ErrBadSnapshot
		}
		artifacts[artifact.ID] = artifact
	}

	tombstones := make(map[string]map[string]tombstone)
	tombstoneCounts := make(map[string]int)
	tombstoneIDs := make(map[string]struct{}, len(snapshot.Tombstones))
	for _, item := range snapshot.Tombstones {
		if strings.TrimSpace(item.Issuer) == "" ||
			!isSAML2ArtifactID(item.ArtifactID) ||
			!validDigest(item.Digest) {
			return ErrBadSnapshot
		}
		if _, exists := artifacts[item.ArtifactID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := tombstoneIDs[item.ArtifactID]; exists {
			return ErrBadSnapshot
		}
		tombstoneIDs[item.ArtifactID] = struct{}{}
		bucket := tombstones[item.Issuer]
		if bucket == nil {
			bucket = make(map[string]tombstone)
			tombstones[item.Issuer] = bucket
		}
		if _, exists := bucket[item.ArtifactID]; exists {
			return ErrBadSnapshot
		}
		bucket[item.ArtifactID] = tombstone{
			Digest:     item.Digest,
			RedeemedAt: item.RedeemedAt,
		}
		tombstoneCounts[item.Issuer]++
	}
	for issuer, count := range tombstoneCounts {
		if count > v.cfg.MaxTombstonesPerIssuer {
			return ErrBadSnapshot
		}
		if count > 0 && issuer == "" {
			return ErrBadSnapshot
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.artifacts = artifacts
	v.tombstones = tombstones
	return nil
}

func (v *SamlArtifactVault) newArtifactIDLocked() (string, error) {
retry:
	for attempts := 0; attempts < 16; attempts++ {
		random := make([]byte, 16)
		if _, err := rand.Read(random); err != nil {
			return "", err
		}
		artifactID := ArtifactTypeSAML2 + "-" + hex.EncodeToString(random)
		if _, exists := v.artifacts[artifactID]; exists {
			continue
		}
		for _, bucket := range v.tombstones {
			if _, exists := bucket[artifactID]; exists {
				continue retry
			}
		}
		return artifactID, nil
	}
	return "", errors.New("could not allocate artifact id")
}

func (v *SamlArtifactVault) addTombstoneLocked(issuer, artifactID, digest string, redeemedAt time.Time) {
	v.pruneExpiredTombstonesLocked(redeemedAt)
	if v.cfg.MaxTombstonesPerIssuer <= 0 {
		return
	}
	bucket := v.tombstones[issuer]
	if bucket == nil {
		bucket = make(map[string]tombstone)
		v.tombstones[issuer] = bucket
	}
	for len(bucket) >= v.cfg.MaxTombstonesPerIssuer {
		oldestID := ""
		var oldestAt time.Time
		for id, item := range bucket {
			if oldestID == "" || item.RedeemedAt.Before(oldestAt) ||
				(item.RedeemedAt.Equal(oldestAt) && id < oldestID) {
				oldestID = id
				oldestAt = item.RedeemedAt
			}
		}
		delete(bucket, oldestID)
	}
	bucket[artifactID] = tombstone{Digest: digest, RedeemedAt: redeemedAt}
}

func (v *SamlArtifactVault) findTombstoneLocked(artifactID string, now time.Time) (string, tombstone, bool) {
	for issuer, bucket := range v.tombstones {
		item, ok := bucket[artifactID]
		if !ok {
			continue
		}
		if v.tombstoneExpired(item, now) {
			delete(bucket, artifactID)
			if len(bucket) == 0 {
				delete(v.tombstones, issuer)
			}
			return "", tombstone{}, false
		}
		return issuer, item, true
	}
	return "", tombstone{}, false
}

func (v *SamlArtifactVault) pruneExpiredTombstonesLocked(now time.Time) {
	for issuer, bucket := range v.tombstones {
		for artifactID, item := range bucket {
			if v.tombstoneExpired(item, now) {
				delete(bucket, artifactID)
			}
		}
		if len(bucket) == 0 {
			delete(v.tombstones, issuer)
		}
	}
}

func (v *SamlArtifactVault) tombstoneExpired(item tombstone, now time.Time) bool {
	return !now.Before(item.RedeemedAt.Add(v.cfg.TombstoneTTL))
}

func (v *SamlArtifactVault) tombstoneCountLocked() int {
	count := 0
	for _, bucket := range v.tombstones {
		count += len(bucket)
	}
	return count
}

func isHTTPSAbsoluteURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || parsed.Hostname() == "" {
		return false
	}
	return strings.EqualFold(parsed.Scheme, "https")
}

func isSAML2ArtifactID(artifactID string) bool {
	return strings.HasPrefix(artifactID, ArtifactTypeSAML2+"-")
}

func assertionDigest(assertionID string) string {
	sum := sha256.Sum256([]byte(assertionID))
	return hex.EncodeToString(sum[:])
}

func validDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func validArtifactForSnapshot(artifact Artifact) bool {
	return isSAML2ArtifactID(artifact.ID) &&
		artifact.Type == ArtifactTypeSAML2 &&
		strings.TrimSpace(artifact.Issuer) != "" &&
		isHTTPSAbsoluteURL(artifact.ACS) &&
		strings.TrimSpace(artifact.AssertionID) != "" &&
		strings.TrimSpace(artifact.Subject) != "" &&
		validDigest(artifact.Digest) &&
		artifact.Digest == assertionDigest(artifact.AssertionID) &&
		!artifact.Redeemed &&
		artifact.RedeemedAt.IsZero()
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("trailing json value")
	}
	return err
}
