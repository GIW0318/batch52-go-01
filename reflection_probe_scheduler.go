package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid scheduler configuration")
	ErrInvalidProbe    = errors.New("invalid probe descriptor")
	ErrProbeExists     = errors.New("probe already registered")
	ErrTooManyProbes   = errors.New("probe budget exceeded")
	ErrUnknownProbe    = errors.New("unknown probe")
	ErrInvalidFace     = errors.New("face index out of range")
	ErrFrameRegression = errors.New("frame number went backwards")
	ErrNotScheduled    = errors.New("face was not scheduled in the current frame")
	ErrInvalidSlot     = errors.New("invalid atlas slot")
	ErrSlotBusy        = errors.New("atlas slot already belongs to another probe")
	ErrSlotEmpty       = errors.New("atlas slot is not assigned")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Face selects one side of a reflection probe cubemap.
type Face int

const (
	FacePosX Face = iota
	FaceNegX
	FacePosY
	FaceNegY
	FacePosZ
	FaceNegZ
	FaceCount Face = 6
)

// Vec3 is a position in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// ProbeDesc describes one reflection probe.
type ProbeDesc struct {
	ID         string
	Position   Vec3
	Radius     float64
	Resolution int
}

// CaptureTask is one face queued for this frame.
type CaptureTask struct {
	ProbeID  string
	Face     Face
	Priority float64
	Bytes    int
}

// ProbeStats reports probe, face and budget counters.
type ProbeStats struct {
	Frame          uint64
	Probes         int
	DirtyFaces     int
	ScheduledFaces int
	ConvolveSteps  int
	UploadBytes    int
	SlotsUsed      int
	Captures       int
}

// ReflectionProbeScheduler schedules cubemap face captures and mip
// convolution work across probes under one frame budget.
type ReflectionProbeScheduler struct {
	maxProbes     int
	facesPerFrame int
	maxSteps      int
	maxUpload     int
}

// NewReflectionProbeScheduler builds a scheduler with hard per-frame budgets.
func NewReflectionProbeScheduler(maxProbes, facesPerFrame, maxConvolveSteps, maxUploadBytes int) (*ReflectionProbeScheduler, error) {
	return nil, errNotImplemented
}

// AddProbe registers one reflection probe.
func (s *ReflectionProbeScheduler) AddProbe(desc ProbeDesc) error {
	return errNotImplemented
}

// RemoveProbe drops a probe and returns the number of dirty faces discarded.
func (s *ReflectionProbeScheduler) RemoveProbe(id string) (int, error) {
	return 0, errNotImplemented
}

// MarkDirty marks faces of one probe for recapture.
func (s *ReflectionProbeScheduler) MarkDirty(id string, faces []Face) error {
	return errNotImplemented
}

// Schedule builds the deterministic capture plan for one frame.
func (s *ReflectionProbeScheduler) Schedule(camera Vec3, frame uint64) ([]CaptureTask, error) {
	return nil, errNotImplemented
}

// FacesFor returns the faces scheduled for one probe this frame, ascending.
func (s *ReflectionProbeScheduler) FacesFor(id string) []Face {
	return nil
}

// ConvolveSteps returns the mip steps granted to one probe this frame.
func (s *ReflectionProbeScheduler) ConvolveSteps(id string) int {
	return 0
}

// CommitFace records one finished face capture and returns the probe version.
func (s *ReflectionProbeScheduler) CommitFace(id string, face Face) (uint64, error) {
	return 0, errNotImplemented
}

// Ready reports whether all six faces have a complete mip chain.
func (s *ReflectionProbeScheduler) Ready(id string) bool {
	return false
}

// AssignSlot binds a probe to one atlas slot.
func (s *ReflectionProbeScheduler) AssignSlot(id string, slot int) error {
	return errNotImplemented
}

// ReleaseSlot retires one atlas slot behind the current frame.
func (s *ReflectionProbeScheduler) ReleaseSlot(slot int) error {
	return errNotImplemented
}

// Stats returns probe, face and budget counters.
func (s *ReflectionProbeScheduler) Stats() ProbeStats {
	return ProbeStats{}
}

// Snapshot serialises probes, versions, dirty faces and slot mapping.
func (s *ReflectionProbeScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the scheduler state from a snapshot payload.
func (s *ReflectionProbeScheduler) Restore(data []byte) error {
	return errNotImplemented
}
