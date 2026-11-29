package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidVolume     = errors.New("invalid volume")
	ErrVolumeExists      = errors.New("volume already registered")
	ErrVolumeNotFound    = errors.New("volume not found")
	ErrVolumeUnavailable = errors.New("volume is held by another claim")
	ErrVolumeNotBound    = errors.New("volume is not bound")

	ErrInvalidClaim  = errors.New("invalid claim")
	ErrClaimExists   = errors.New("claim already registered")
	ErrClaimNotFound = errors.New("claim not found")
	ErrNotBound      = errors.New("claim is not bound")
	ErrAlreadyBound  = errors.New("claim is already bound")

	ErrNoMatch          = errors.New("no volume matches the claim")
	ErrNodeUndetermined = errors.New("claim node is not determined yet")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	AccessReadWriteOnce = "RWO"
	AccessReadOnlyMany  = "ROX"
	AccessReadWriteMany = "RWX"

	VolumeModeFilesystem = "Filesystem"
	VolumeModeBlock      = "Block"

	ReclaimDelete = "Delete"
	ReclaimRetain = "Retain"

	BindingAvailable = "available"
	BindingReserved  = "reserved"
	BindingBound     = "bound"
	BindingReleased  = "released"

	maxAccessModesPerVolume = 32
	maxCandidatesPerClaim   = 512
	maxSnapshotBytes        = 1 << 20
	snapshotVersion         = 1
	snapshotMagic           = "gsb-volume-binding-arbiter"
)

// Volume is one persistent volume offered to claims.
type Volume struct {
	ID            string
	Capacity      int64
	AccessModes   []string
	StorageClass  string
	VolumeMode    string
	Zone          string
	ReclaimPolicy string
}

// Claim is one persistent volume claim.
type Claim struct {
	ID           string
	Namespace    string
	Request      int64
	AccessModes  []string
	StorageClass string
	VolumeMode   string
	VolumeName   string
	NodeName     string
	Zone         string
}

// Binding records one claim to volume assignment.
type Binding struct {
	ClaimID  string
	VolumeID string
	Capacity int64
	Zone     string
	State    string
}

// Stats summarises the arbiter ledger.
type Stats struct {
	Volumes   int
	Available int
	Reserved  int
	Bound     int
	Pending   int
}

// ArbiterConfig carries the delayed binding switch.
type ArbiterConfig struct {
	DelayedBinding bool
}

type volumeEntry struct {
	volume  Volume
	state   string
	claimID string
}

type VolumeBindingArbiter struct {
	mu           sync.RWMutex
	cfg          ArbiterConfig
	volumes      map[string]*volumeEntry
	claims       map[string]Claim
	bindings     map[string]Binding
	reservations map[string]string
}

type snapshotVolume struct {
	ID            string   `json:"id"`
	Capacity      int64    `json:"capacity"`
	AccessModes   []string `json:"access_modes"`
	StorageClass  string   `json:"storage_class"`
	VolumeMode    string   `json:"volume_mode"`
	Zone          string   `json:"zone"`
	ReclaimPolicy string   `json:"reclaim_policy"`
	State         string   `json:"state"`
	ClaimID       string   `json:"claim_id,omitempty"`
}

type snapshotReservation struct {
	ClaimID  string `json:"claim_id"`
	VolumeID string `json:"volume_id"`
}

type snapshotPayload struct {
	DelayedBinding bool                  `json:"delayed_binding"`
	Volumes        []snapshotVolume      `json:"volumes"`
	Claims         []Claim               `json:"claims"`
	Bindings       []Binding             `json:"bindings"`
	Reservations   []snapshotReservation `json:"reservations"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

func NewVolumeBindingArbiter(cfg ArbiterConfig) *VolumeBindingArbiter {
	return &VolumeBindingArbiter{
		cfg:          cfg,
		volumes:      make(map[string]*volumeEntry),
		claims:       make(map[string]Claim),
		bindings:     make(map[string]Binding),
		reservations: make(map[string]string),
	}
}

func (a *VolumeBindingArbiter) AddVolume(v Volume) error {
	if !validVolume(v) {
		return ErrInvalidVolume
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.volumes[v.ID]; exists {
		return ErrVolumeExists
	}
	a.volumes[v.ID] = &volumeEntry{
		volume: cloneVolume(v),
		state:  BindingAvailable,
	}
	return nil
}

func (a *VolumeBindingArbiter) AddClaim(c Claim) error {
	if !validClaim(c) {
		return ErrInvalidClaim
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.claims[c.ID]; exists {
		return ErrClaimExists
	}
	a.claims[c.ID] = cloneClaim(c)
	return nil
}

func (a *VolumeBindingArbiter) Candidates(claimID string) []Volume {
	a.mu.RLock()
	defer a.mu.RUnlock()

	claim, ok := a.claims[claimID]
	if !ok {
		return nil
	}
	if _, bound := a.bindings[claimID]; bound {
		return nil
	}

	candidates := make([]Volume, 0)
	for _, entry := range a.volumes {
		if entry.state != BindingAvailable || !matches(claim, entry.volume) {
			continue
		}
		if len(candidates) == maxCandidatesPerClaim {
			return nil
		}
		candidates = append(candidates, cloneVolume(entry.volume))
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Capacity == candidates[j].Capacity {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].Capacity < candidates[j].Capacity
	})
	return candidates
}

func (a *VolumeBindingArbiter) Bind(claimID, volumeID string) (Binding, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	claim, ok := a.claims[claimID]
	if !ok {
		return Binding{}, ErrClaimNotFound
	}
	if _, exists := a.bindings[claimID]; exists {
		return Binding{}, ErrAlreadyBound
	}
	if a.nodeUndetermined(claim) {
		return Binding{}, ErrNodeUndetermined
	}

	entry, ok := a.volumes[volumeID]
	if !ok || !matches(claim, entry.volume) {
		return Binding{}, ErrNoMatch
	}
	if !a.canBindLocked(claimID, entry) {
		return Binding{}, ErrVolumeUnavailable
	}

	if reservedID, reserved := a.reservations[claimID]; reserved && reservedID != volumeID {
		a.cancelReservationLocked(claimID, reservedID)
	}
	delete(a.reservations, claimID)

	entry.state = BindingBound
	entry.claimID = claimID
	binding := Binding{
		ClaimID:  claimID,
		VolumeID: volumeID,
		Capacity: entry.volume.Capacity,
		Zone:     entry.volume.Zone,
		State:    BindingBound,
	}
	a.bindings[claimID] = binding
	return binding, nil
}

func (a *VolumeBindingArbiter) Reserve(claimID, volumeID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	claim, ok := a.claims[claimID]
	if !ok {
		return ErrClaimNotFound
	}
	if _, exists := a.bindings[claimID]; exists {
		return ErrAlreadyBound
	}
	if a.nodeUndetermined(claim) {
		return ErrNodeUndetermined
	}

	entry, ok := a.volumes[volumeID]
	if !ok || !matches(claim, entry.volume) {
		return ErrNoMatch
	}

	if reservedID, reserved := a.reservations[claimID]; reserved {
		if reservedID == volumeID &&
			entry.state == BindingReserved &&
			entry.claimID == claimID {
			return nil
		}
		return ErrVolumeUnavailable
	}

	if entry.state != BindingAvailable {
		return ErrVolumeUnavailable
	}
	entry.state = BindingReserved
	entry.claimID = claimID
	a.reservations[claimID] = volumeID
	return nil
}

func (a *VolumeBindingArbiter) Release(volumeID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.releaseLocked(volumeID)
}

func (a *VolumeBindingArbiter) Unbind(claimID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	binding, ok := a.bindings[claimID]
	if !ok {
		return ErrNotBound
	}
	entry, ok := a.volumes[binding.VolumeID]
	if !ok {
		delete(a.bindings, claimID)
		return ErrVolumeNotFound
	}
	if entry.state != BindingBound || entry.claimID != claimID {
		delete(a.bindings, claimID)
		return ErrNotBound
	}
	return a.releaseLocked(binding.VolumeID)
}

func (a *VolumeBindingArbiter) Reclaim(volumeID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry, ok := a.volumes[volumeID]
	if !ok {
		return "", ErrVolumeNotFound
	}

	policy := effectiveReclaimPolicy(entry.volume.ReclaimPolicy)
	switch entry.state {
	case BindingBound, BindingReserved:
		if err := a.releaseLocked(volumeID); err != nil {
			return "", err
		}
		return policy, nil
	case BindingReleased:
		if policy != ReclaimRetain {
			entry.state = BindingAvailable
		}
		return policy, nil
	case BindingAvailable:
		return policy, nil
	default:
		return "", ErrVolumeNotBound
	}
}

func (a *VolumeBindingArbiter) SetDelayedBinding(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.DelayedBinding = on
	return nil
}

func (a *VolumeBindingArbiter) Stats() Stats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := Stats{
		Volumes:   len(a.volumes),
		Bound:     len(a.bindings),
		Reserved:  len(a.reservations),
		Pending:   len(a.claims) - len(a.bindings),
		Available: 0,
	}
	for _, entry := range a.volumes {
		if entry.state == BindingAvailable {
			stats.Available++
		}
	}
	return stats
}

func (a *VolumeBindingArbiter) Lookup(claimID string) (Binding, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	binding, ok := a.bindings[claimID]
	return binding, ok
}

func (a *VolumeBindingArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{
		DelayedBinding: a.cfg.DelayedBinding,
		Volumes:        make([]snapshotVolume, 0, len(a.volumes)),
		Claims:         make([]Claim, 0, len(a.claims)),
		Bindings:       make([]Binding, 0, len(a.bindings)),
		Reservations:   make([]snapshotReservation, 0, len(a.reservations)),
	}

	for _, entry := range a.volumes {
		payload.Volumes = append(payload.Volumes, snapshotVolume{
			ID:            entry.volume.ID,
			Capacity:      entry.volume.Capacity,
			AccessModes:   cloneStrings(entry.volume.AccessModes),
			StorageClass:  entry.volume.StorageClass,
			VolumeMode:    entry.volume.VolumeMode,
			Zone:          entry.volume.Zone,
			ReclaimPolicy: entry.volume.ReclaimPolicy,
			State:         entry.state,
			ClaimID:       entry.claimID,
		})
	}
	for _, claim := range a.claims {
		payload.Claims = append(payload.Claims, cloneClaim(claim))
	}
	for _, binding := range a.bindings {
		payload.Bindings = append(payload.Bindings, binding)
	}
	for claimID, volumeID := range a.reservations {
		payload.Reservations = append(payload.Reservations, snapshotReservation{
			ClaimID:  claimID,
			VolumeID: volumeID,
		})
	}

	sort.Slice(payload.Volumes, func(i, j int) bool {
		return payload.Volumes[i].ID < payload.Volumes[j].ID
	})
	sort.Slice(payload.Claims, func(i, j int) bool {
		return payload.Claims[i].ID < payload.Claims[j].ID
	})
	sort.Slice(payload.Bindings, func(i, j int) bool {
		return payload.Bindings[i].ClaimID < payload.Bindings[j].ClaimID
	})
	sort.Slice(payload.Reservations, func(i, j int) bool {
		return payload.Reservations[i].ClaimID < payload.Reservations[j].ClaimID
	})

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  rawPayload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > maxSnapshotBytes {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (a *VolumeBindingArbiter) Restore(data []byte) error {
	if len(data) == 0 || len(data) > maxSnapshotBytes {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic ||
		envelope.Version != snapshotVersion ||
		len(envelope.Payload) == 0 ||
		envelope.Checksum == "" {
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
	if payload.Volumes == nil ||
		payload.Claims == nil ||
		payload.Bindings == nil ||
		payload.Reservations == nil {
		return ErrBadSnapshot
	}

	restored, err := a.buildRestoredLedger(payload)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = restored.cfg
	a.volumes = restored.volumes
	a.claims = restored.claims
	a.bindings = restored.bindings
	a.reservations = restored.reservations
	return nil
}

func (a *VolumeBindingArbiter) buildRestoredLedger(payload snapshotPayload) (*VolumeBindingArbiter, error) {
	restored := NewVolumeBindingArbiter(ArbiterConfig{DelayedBinding: payload.DelayedBinding})

	for _, sv := range payload.Volumes {
		v := Volume{
			ID:            sv.ID,
			Capacity:      sv.Capacity,
			AccessModes:   cloneStrings(sv.AccessModes),
			StorageClass:  sv.StorageClass,
			VolumeMode:    sv.VolumeMode,
			Zone:          sv.Zone,
			ReclaimPolicy: sv.ReclaimPolicy,
		}
		if !validVolume(v) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.volumes[v.ID]; exists {
			return nil, ErrBadSnapshot
		}
		switch sv.State {
		case BindingAvailable, BindingReleased:
			if sv.ClaimID != "" {
				return nil, ErrBadSnapshot
			}
		case BindingBound, BindingReserved:
			if sv.ClaimID == "" {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		restored.volumes[v.ID] = &volumeEntry{
			volume:  v,
			state:   sv.State,
			claimID: sv.ClaimID,
		}
	}

	for _, claim := range payload.Claims {
		claim = cloneClaim(claim)
		if !validClaim(claim) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.claims[claim.ID]; exists {
			return nil, ErrBadSnapshot
		}
		restored.claims[claim.ID] = claim
	}

	for _, binding := range payload.Bindings {
		if binding.ClaimID == "" ||
			binding.VolumeID == "" ||
			binding.State != BindingBound {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.bindings[binding.ClaimID]; exists {
			return nil, ErrBadSnapshot
		}
		claim, claimOK := restored.claims[binding.ClaimID]
		volume, volumeOK := restored.volumes[binding.VolumeID]
		if !claimOK || !volumeOK ||
			volume.state != BindingBound ||
			volume.claimID != claim.ID ||
			binding.Capacity != volume.volume.Capacity ||
			binding.Zone != volume.volume.Zone {
			return nil, ErrBadSnapshot
		}
		restored.bindings[binding.ClaimID] = binding
	}

	for _, reservation := range payload.Reservations {
		if reservation.ClaimID == "" || reservation.VolumeID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.reservations[reservation.ClaimID]; exists {
			return nil, ErrBadSnapshot
		}
		claim, claimOK := restored.claims[reservation.ClaimID]
		volume, volumeOK := restored.volumes[reservation.VolumeID]
		if !claimOK || !volumeOK ||
			volume.state != BindingReserved ||
			volume.claimID != claim.ID {
			return nil, ErrBadSnapshot
		}
		restored.reservations[reservation.ClaimID] = reservation.VolumeID
	}

	for claimID, binding := range restored.bindings {
		volume := restored.volumes[binding.VolumeID]
		if volume == nil ||
			volume.state != BindingBound ||
			volume.claimID != claimID {
			return nil, ErrBadSnapshot
		}
	}
	for claimID, volumeID := range restored.reservations {
		volume := restored.volumes[volumeID]
		if volume == nil ||
			volume.state != BindingReserved ||
			volume.claimID != claimID {
			return nil, ErrBadSnapshot
		}
	}
	for volumeID, volume := range restored.volumes {
		switch volume.state {
		case BindingBound:
			binding, exists := restored.bindings[volume.claimID]
			if !exists || binding.VolumeID != volumeID {
				return nil, ErrBadSnapshot
			}
		case BindingReserved:
			reservedID, exists := restored.reservations[volume.claimID]
			if !exists || reservedID != volumeID {
				return nil, ErrBadSnapshot
			}
		}
	}

	return restored, nil
}

func (a *VolumeBindingArbiter) nodeUndetermined(claim Claim) bool {
	return a.cfg.DelayedBinding && strings.TrimSpace(claim.NodeName) == ""
}

func (a *VolumeBindingArbiter) canBindLocked(claimID string, entry *volumeEntry) bool {
	switch entry.state {
	case BindingAvailable:
		return true
	case BindingReserved:
		return entry.claimID == claimID
	default:
		return false
	}
}

func (a *VolumeBindingArbiter) cancelReservationLocked(claimID, volumeID string) {
	delete(a.reservations, claimID)
	entry, ok := a.volumes[volumeID]
	if ok && entry.state == BindingReserved && entry.claimID == claimID {
		entry.state = BindingAvailable
		entry.claimID = ""
	}
}

func (a *VolumeBindingArbiter) releaseLocked(volumeID string) error {
	entry, ok := a.volumes[volumeID]
	if !ok {
		return ErrVolumeNotFound
	}

	switch entry.state {
	case BindingBound:
		claimID := entry.claimID
		if binding, exists := a.bindings[claimID]; exists && binding.VolumeID == volumeID {
			delete(a.bindings, claimID)
		}
		entry.claimID = ""
		if effectiveReclaimPolicy(entry.volume.ReclaimPolicy) == ReclaimRetain {
			entry.state = BindingReleased
		} else {
			entry.state = BindingAvailable
		}
		return nil
	case BindingReserved:
		claimID := entry.claimID
		if reservedID, exists := a.reservations[claimID]; exists && reservedID == volumeID {
			delete(a.reservations, claimID)
		}
		entry.state = BindingAvailable
		entry.claimID = ""
		return nil
	default:
		return ErrVolumeNotBound
	}
}

func validVolume(v Volume) bool {
	if strings.TrimSpace(v.ID) == "" ||
		v.Capacity <= 0 ||
		len(v.AccessModes) == 0 ||
		len(v.AccessModes) > maxAccessModesPerVolume {
		return false
	}
	for _, mode := range v.AccessModes {
		if strings.TrimSpace(mode) == "" {
			return false
		}
	}
	return true
}

func validClaim(c Claim) bool {
	if strings.TrimSpace(c.ID) == "" ||
		c.Request <= 0 ||
		len(c.AccessModes) == 0 {
		return false
	}
	for _, mode := range c.AccessModes {
		if strings.TrimSpace(mode) == "" {
			return false
		}
	}
	return true
}

func matches(claim Claim, volume Volume) bool {
	if claim.VolumeName != "" && claim.VolumeName != volume.ID {
		return false
	}
	if volume.Capacity < claim.Request ||
		volume.StorageClass != claim.StorageClass ||
		volume.VolumeMode != claim.VolumeMode {
		return false
	}

	modes := make(map[string]struct{}, len(volume.AccessModes))
	for _, mode := range volume.AccessModes {
		modes[mode] = struct{}{}
	}
	for _, mode := range claim.AccessModes {
		if _, ok := modes[mode]; !ok {
			return false
		}
	}
	return true
}

func effectiveReclaimPolicy(policy string) string {
	if policy == ReclaimRetain {
		return ReclaimRetain
	}
	return ReclaimDelete
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	cloned := make([]string, len(values))
	copy(cloned, values)
	return cloned
}

func cloneVolume(v Volume) Volume {
	v.AccessModes = cloneStrings(v.AccessModes)
	return v
}

func cloneClaim(c Claim) Claim {
	c.AccessModes = cloneStrings(c.AccessModes)
	return c
}
