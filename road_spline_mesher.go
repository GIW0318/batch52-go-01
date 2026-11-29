package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig     = errors.New("invalid mesher configuration")
	ErrInvalidSpline     = errors.New("invalid spline descriptor")
	ErrSplineExists      = errors.New("spline already registered")
	ErrUnknownSpline     = errors.New("unknown spline")
	ErrControlPointLimit = errors.New("control point budget exceeded")
	ErrInvalidRange      = errors.New("distance range is outside the spline")
	ErrInvalidProfile    = errors.New("invalid road profile")
	ErrSeamMismatch      = errors.New("adjacent chunk seam mismatch")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Vec3 is one point in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Vec2 is one texture coordinate pair.
type Vec2 struct {
	U float64
	V float64
}

// SplineDesc describes one road centreline spline.
type SplineDesc struct {
	ID        string
	Points    []Vec3
	Closed    bool
	Tolerance float64
	Width     float64
}

// RoadProfile is the cross-section shape applied along one spline.
type RoadProfile struct {
	HalfWidth        float64
	CrossSlope       float64
	Superelevation   float64
	TransitionLength float64
}

// Sample is one evaluated road cross-section.
type Sample struct {
	Position   Vec3
	Left       Vec3
	Right      Vec3
	Normal     Vec3
	Distance   float64
	TextureU   float64
	CrossSlope float64
}

// Chunk is one baked mesh block of a road spline.
type Chunk struct {
	Index     int
	StartDist float64
	EndDist   float64
	Vertices  []Vec3
	Normals   []Vec3
	UVs       []Vec2
	LeftEdge  []Vec3
	RightEdge []Vec3
}

// Seam is the shared cross-section at one chunk boundary.
type Seam struct {
	Boundary int
	Distance float64
	Left     Vec3
	Right    Vec3
	Normal   Vec3
	Matched  bool
}

// ChunkStat reports the bake state of one chunk.
type ChunkStat struct {
	Index     int
	StartDist float64
	EndDist   float64
	Vertices  int
	Dirty     bool
	Bakes     int
}

// RoadSplineMesher bakes control point splines into chunked road meshes with
// arc-length texture coordinates and matching chunk seams.
type RoadSplineMesher struct {
	maxControlPoints int
	maxChunkVertices int
	maxChunkLength   float64
}

// NewRoadSplineMesher builds a mesher with fixed control point, vertex and
// chunk length budgets.
func NewRoadSplineMesher(maxControlPoints, maxChunkVertices int, maxChunkLength float64) (*RoadSplineMesher, error) {
	return nil, errNotImplemented
}

// AddSpline registers one road spline.
func (m *RoadSplineMesher) AddSpline(desc SplineDesc) error {
	return errNotImplemented
}

// RemoveSpline drops a spline and returns the number of chunks removed.
func (m *RoadSplineMesher) RemoveSpline(id string) (int, error) {
	return 0, errNotImplemented
}

// UpdateSpline replaces the control points and returns the dirty chunk count.
func (m *RoadSplineMesher) UpdateSpline(id string, points []Vec3) (int, error) {
	return 0, errNotImplemented
}

// BakeRange bakes the closed distance interval into chunks.
func (m *RoadSplineMesher) BakeRange(id string, startDist, endDist float64) ([]Chunk, error) {
	return nil, errNotImplemented
}

// Rebake rebuilds only the chunks currently marked dirty.
func (m *RoadSplineMesher) Rebake(id string) (int, error) {
	return 0, errNotImplemented
}

// SetProfile replaces the cross-section profile of one spline.
func (m *RoadSplineMesher) SetProfile(id string, profile RoadProfile) error {
	return errNotImplemented
}

// Length returns the arc length of one spline.
func (m *RoadSplineMesher) Length(id string) (float64, error) {
	return 0, errNotImplemented
}

// SampleAt evaluates the road cross-section at one arc length distance.
func (m *RoadSplineMesher) SampleAt(id string, dist float64) (Sample, error) {
	return Sample{}, errNotImplemented
}

// SeamOf returns the seam at the end boundary of one chunk.
func (m *RoadSplineMesher) SeamOf(id string, chunkIndex int) (Seam, error) {
	return Seam{}, errNotImplemented
}

// ChunkStats lists the bake state of every chunk of one spline.
func (m *RoadSplineMesher) ChunkStats(id string) []ChunkStat {
	return nil
}

// Snapshot serialises splines, profiles, chunks and chunk bake state.
func (m *RoadSplineMesher) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the mesher state from a snapshot payload.
func (m *RoadSplineMesher) Restore(data []byte) error {
	return errNotImplemented
}
