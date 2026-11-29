package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidChunk   = errors.New("invalid chunk definition")
	ErrDuplicateChunk = errors.New("duplicate chunk")
	ErrChunkNotFound  = errors.New("chunk not found")
	ErrMaskSize       = errors.New("density mask size mismatch")
	ErrNoDensity      = errors.New("chunk has no painted density mask")
	ErrInvalidBudget  = errors.New("invalid instance budget")
	ErrInvalidBands   = errors.New("invalid LOD distance bands")
	ErrNotScattered   = errors.New("chunk has not been scattered")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	// ScatterStep is the world unit spacing of the candidate lattice.
	ScatterStep = 1.0
	// IndexStride is the size of the identifier range reserved per chunk.
	IndexStride = 1000000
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

// Mask is a regular grid of values covering a chunk footprint.
type Mask struct {
	W      int
	H      int
	Values []float64
}

// Instance is one scattered plant.
type Instance struct {
	Index   int
	ChunkID string
	Pos     Vec3
	Scale   float64
	Lod     int
}

// Frustum is a world space axis aligned visibility volume.
type Frustum struct {
	Min Vec3
	Max Vec3
}

// FoliageScatterPlanner owns per chunk density masks and instance lists.
type FoliageScatterPlanner struct{}

// NewFoliageScatterPlanner returns an empty planner.
func NewFoliageScatterPlanner() *FoliageScatterPlanner {
	return &FoliageScatterPlanner{}
}

// SetChunk registers a terrain chunk by identifier and bounds.
func (p *FoliageScatterPlanner) SetChunk(id string, bounds Box) error {
	return errNotImplemented
}

// PaintDensity stores the density mask of one chunk.
func (p *FoliageScatterPlanner) PaintDensity(chunkID string, mask Mask) error {
	return errNotImplemented
}

// PaintSlope stores the slope grid of one chunk, in degrees.
func (p *FoliageScatterPlanner) PaintSlope(chunkID string, slope Mask) error {
	return errNotImplemented
}

// Scatter rebuilds the instance list of one chunk for a random seed.
func (p *FoliageScatterPlanner) Scatter(chunkID string, seed uint64) ([]Instance, error) {
	return nil, errNotImplemented
}

// Rebuild re-scatters one chunk with the seed kept from the last Scatter.
func (p *FoliageScatterPlanner) Rebuild(chunkID string) error {
	return errNotImplemented
}

// SetBudget caps the number of instances a chunk may keep.
func (p *FoliageScatterPlanner) SetBudget(chunkID string, max int) error {
	return errNotImplemented
}

// LodFor reports the LOD level of a chunk at a camera distance.
func (p *FoliageScatterPlanner) LodFor(chunkID string, dist float64) int {
	return -1
}

// SetLodBands sets the ascending distance bands between LOD levels.
func (p *FoliageScatterPlanner) SetLodBands(bands []float64) error {
	return errNotImplemented
}

// SetHysteresis sets the distance margin that suppresses LOD flapping.
func (p *FoliageScatterPlanner) SetHysteresis(h float64) error {
	return errNotImplemented
}

// SetSlopeLimit sets the steepest slope that still receives instances.
func (p *FoliageScatterPlanner) SetSlopeLimit(max float64) error {
	return errNotImplemented
}

// Visible returns the instances of a chunk inside a frustum volume.
func (p *FoliageScatterPlanner) Visible(chunkID string, frustum Frustum) ([]Instance, error) {
	return nil, errNotImplemented
}

// ChunkCount reports how many chunks are registered.
func (p *FoliageScatterPlanner) ChunkCount() int {
	return 0
}

// Snapshot serialises chunks, masks and instance lists.
func (p *FoliageScatterPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner contents from a snapshot payload.
func (p *FoliageScatterPlanner) Restore(data []byte) error {
	return errNotImplemented
}
