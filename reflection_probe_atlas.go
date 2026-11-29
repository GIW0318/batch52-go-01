package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidProbe     = errors.New("invalid probe definition")
	ErrDuplicateProbe   = errors.New("duplicate probe")
	ErrProbeNotFound    = errors.New("probe not found")
	ErrProbeLimit       = errors.New("probe count limit exceeded")
	ErrInvalidRes       = errors.New("unsupported probe resolution")
	ErrInvalidBudget    = errors.New("invalid page or capture budget")
	ErrAtlasFull        = errors.New("atlas has no free blocks for any resolution")
	ErrNoCapturePending = errors.New("no capture request is pending")
	ErrCaptureLimit     = errors.New("capture in flight limit reached")
	ErrInvalidCapture   = errors.New("capture faces are incomplete")
	ErrNoProbeAtPos     = errors.New("no captured probe covers the position")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	// BlockSize is the atlas page grid cell in pixels.
	BlockSize = 32
	// PageBlocks is the number of blocks a single atlas page holds.
	PageBlocks = 64
	// MaxBlendProbes caps how many probes contribute to one blend.
	MaxBlendProbes = 4
)

// Vec3 is a world space position.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Box is an axis aligned world space bound.
type Box struct {
	Min Vec3
	Max Vec3
}

// Image is one cube face; Width and Height must both be positive.
type Image struct {
	Width  int
	Height int
	Pixels []byte
}

// Weight is one probe contribution to a blend, already normalised.
type Weight struct {
	ID     string
	Weight float64
}

// CaptureJob is one capture handed out by CaptureNext.
type CaptureJob struct {
	ProbeID    string
	Res        int
	Priority   int
	RequestSeq int
}

// Probe is the public view of a registered reflection probe.
type Probe struct {
	ID        string
	Box       Box
	Res       int
	Blocks    int
	Captured  bool
	Captures  int
	Priority  int
	Requested bool
}

// ReflectionProbeAtlas owns probe residency, capture ordering and blending.
type ReflectionProbeAtlas struct{}

// NewReflectionProbeAtlas returns an atlas with one page of budget.
func NewReflectionProbeAtlas() *ReflectionProbeAtlas {
	return &ReflectionProbeAtlas{}
}

// SetPageBudget sets how many atlas pages may be used.
func (a *ReflectionProbeAtlas) SetPageBudget(pages int) error {
	return errNotImplemented
}

// SetMaxProbes caps the number of registered probes.
func (a *ReflectionProbeAtlas) SetMaxProbes(n int) error {
	return errNotImplemented
}

// SetMaxCapturesPerFrame caps how many captures may be in flight.
func (a *ReflectionProbeAtlas) SetMaxCapturesPerFrame(n int) error {
	return errNotImplemented
}

// SetBlendRadius sets how far from a probe box a position may still blend it.
func (a *ReflectionProbeAtlas) SetBlendRadius(r float64) error {
	return errNotImplemented
}

// Register adds a probe with a requested resolution.
func (a *ReflectionProbeAtlas) Register(id string, box Box, res int) error {
	return errNotImplemented
}

// SetBox moves a probe; its previous capture must not be reused.
func (a *ReflectionProbeAtlas) SetBox(id string, box Box) error {
	return errNotImplemented
}

// RequestCapture queues a capture for one probe at the given priority.
func (a *ReflectionProbeAtlas) RequestCapture(id string, priority int) error {
	return errNotImplemented
}

// CaptureNext hands out the next capture job for the current frame.
func (a *ReflectionProbeAtlas) CaptureNext(now time.Time) (CaptureJob, error) {
	return CaptureJob{}, errNotImplemented
}

// CommitCapture uploads the six cube faces and marks the probe usable.
func (a *ReflectionProbeAtlas) CommitCapture(id string, faces [6]Image) error {
	return errNotImplemented
}

// BlendAt returns the normalised blend weights at a world position.
func (a *ReflectionProbeAtlas) BlendAt(pos Vec3) ([]Weight, error) {
	return nil, errNotImplemented
}

// Invalidate drops the capture of one probe and queues its blocks for reclaim.
func (a *ReflectionProbeAtlas) Invalidate(id string) error {
	return errNotImplemented
}

// Evict reclaims up to n probes and reports how many were removed.
func (a *ReflectionProbeAtlas) Evict(n int) int {
	return 0
}

// Probe reports the current state of one probe.
func (a *ReflectionProbeAtlas) Probe(id string) (Probe, bool) {
	return Probe{}, false
}

// PageUse reports used and total atlas blocks.
func (a *ReflectionProbeAtlas) PageUse() (used, total int) {
	return 0, 0
}

// BeginSampleFrame marks a frame that may still read old cube maps.
func (a *ReflectionProbeAtlas) BeginSampleFrame() error {
	return errNotImplemented
}

// EndSampleFrame releases one sampling frame.
func (a *ReflectionProbeAtlas) EndSampleFrame() error {
	return errNotImplemented
}

// PendingReclaim reports how many blocks wait for delayed reclaim.
func (a *ReflectionProbeAtlas) PendingReclaim() int {
	return 0
}

// Reclaim frees delayed blocks whose sampling frames have drained.
func (a *ReflectionProbeAtlas) Reclaim() int {
	return 0
}

// Snapshot serialises probes, residency and the capture queue.
func (a *ReflectionProbeAtlas) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the atlas contents from a snapshot payload.
func (a *ReflectionProbeAtlas) Restore(data []byte) error {
	return errNotImplemented
}
