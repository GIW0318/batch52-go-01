package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidCell      = errors.New("invalid cell definition")
	ErrDuplicateCell    = errors.New("duplicate cell")
	ErrUnknownCell      = errors.New("unknown cell")
	ErrCellLimit        = errors.New("cell count limit exceeded")
	ErrInvalidPortal    = errors.New("invalid portal definition")
	ErrDuplicatePortal  = errors.New("duplicate portal")
	ErrUnknownPortal    = errors.New("unknown portal")
	ErrInvalidDepth     = errors.New("invalid depth limit")
	ErrInvalidThreshold = errors.New("invalid open threshold")
	ErrInvalidBudget    = errors.New("invalid query budget")
	ErrUnreachable      = errors.New("no open portal path between cells")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Vec2 is a point in the normalised viewport plane, both axes in [0,1].
type Vec2 struct {
	U float64
	V float64
}

// Vec3 is a world space position.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Box is an axis aligned world space bound; Min is inclusive, Max is inclusive.
type Box struct {
	Min Vec3
	Max Vec3
}

// Quad is a rectangle on the normalised viewport plane.
type Quad struct {
	Min Vec2
	Max Vec2
}

// Camera carries the eye position and the viewport rectangle already
// normalised to the unit square.
type Camera struct {
	Pos  Vec3
	Clip Quad
}

// Budget bounds a single query.
type Budget struct {
	MaxDepth int
	MaxCells int
}

// Visible is the result of one query.
type Visible struct {
	Cells      []string
	Depth      map[string]int
	Clip       map[string]Quad
	Generation uint64
}

// PortalVisibilityGraph owns the cell and portal tables plus the adjacency
// index used by Query.
type PortalVisibilityGraph struct{}

// NewPortalVisibilityGraph returns an empty graph.
func NewPortalVisibilityGraph() *PortalVisibilityGraph {
	return &PortalVisibilityGraph{}
}

// AddCell registers a room by identifier and world bounds.
func (g *PortalVisibilityGraph) AddCell(id string, bounds Box) error {
	return errNotImplemented
}

// AddPortal registers an opening between two registered cells.
func (g *PortalVisibilityGraph) AddPortal(id, from, to string, quad Quad) error {
	return errNotImplemented
}

// SetPortalState opens or closes a portal.
func (g *PortalVisibilityGraph) SetPortalState(id string, open bool) error {
	return errNotImplemented
}

// SetPortalAjar sets how far a portal is open, from 0 to 1.
func (g *PortalVisibilityGraph) SetPortalAjar(id string, openness float64) error {
	return errNotImplemented
}

// SetOpenThreshold sets the openness below which a portal counts as closed.
func (g *PortalVisibilityGraph) SetOpenThreshold(t float64) error {
	return errNotImplemented
}

// SetMaxDepth sets the graph wide hard cap on portal depth.
func (g *PortalVisibilityGraph) SetMaxDepth(n int) error {
	return errNotImplemented
}

// SetMaxCells sets the graph wide hard cap on registered cells.
func (g *PortalVisibilityGraph) SetMaxCells(n int) error {
	return errNotImplemented
}

// Query resolves the visible cell set for one camera.
func (g *PortalVisibilityGraph) Query(cam Camera, budget Budget) (Visible, error) {
	return Visible{}, errNotImplemented
}

// MarkDirty marks a cell and its portal neighbours for incremental rebuild.
func (g *PortalVisibilityGraph) MarkDirty(cellID string) error {
	return errNotImplemented
}

// Rebuild refreshes the adjacency index for the dirty cells.
func (g *PortalVisibilityGraph) Rebuild() error {
	return errNotImplemented
}

// Path returns the shortest open portal chain between two cells.
func (g *PortalVisibilityGraph) Path(from, to string) ([]string, error) {
	return nil, errNotImplemented
}

// Snapshot serialises the cell, portal and revision tables.
func (g *PortalVisibilityGraph) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the graph contents from a snapshot payload.
func (g *PortalVisibilityGraph) Restore(data []byte) error {
	return errNotImplemented
}
