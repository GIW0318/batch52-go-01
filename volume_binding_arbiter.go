package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

type VolumeBindingArbiter struct {
	cfg ArbiterConfig
}

func NewVolumeBindingArbiter(cfg ArbiterConfig) *VolumeBindingArbiter {
	return &VolumeBindingArbiter{cfg: cfg}
}

func (a *VolumeBindingArbiter) AddVolume(v Volume) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) AddClaim(c Claim) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) Candidates(claimID string) []Volume {
	return nil
}

func (a *VolumeBindingArbiter) Bind(claimID, volumeID string) (Binding, error) {
	return Binding{}, errNotImplemented
}

func (a *VolumeBindingArbiter) Reserve(claimID, volumeID string) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) Release(volumeID string) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) Unbind(claimID string) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) Reclaim(volumeID string) (string, error) {
	return "", errNotImplemented
}

func (a *VolumeBindingArbiter) SetDelayedBinding(on bool) error {
	return errNotImplemented
}

func (a *VolumeBindingArbiter) Stats() Stats {
	return Stats{}
}

func (a *VolumeBindingArbiter) Lookup(claimID string) (Binding, bool) {
	return Binding{}, false
}

func (a *VolumeBindingArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *VolumeBindingArbiter) Restore(data []byte) error {
	return errNotImplemented
}
