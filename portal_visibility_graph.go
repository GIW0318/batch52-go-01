package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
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

const (
	snapshotVersion      = 1
	hardMaxCells         = 1 << 20
	hardMaxPortals       = 1 << 20
	hardMaxDepth         = 1 << 20
	defaultOpenThreshold = 0.5
	initialCellRevision  = uint64(1)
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

type cellRecord struct {
	bounds Box
}

type portalRecord struct {
	id       string
	from     string
	to       string
	quad     Quad
	open     bool
	openness float64
}

type portalEdge struct {
	portalID string
	to       string
	quad     Quad
}

type graphSnapshot struct {
	cells     map[string]cellRecord
	revisions map[string]uint64
	adjacency map[string][]portalEdge
	maxDepth  int
	maxCells  int
}

// PortalVisibilityGraph owns the cell and portal tables plus the adjacency
// index used by Query.
type PortalVisibilityGraph struct {
	mu sync.RWMutex

	cells     map[string]cellRecord
	portals   map[string]portalRecord
	revisions map[string]uint64
	dirty     map[string]struct{}

	maxDepth      int
	maxCells      int
	openThreshold float64

	snapshot *graphSnapshot
}

// NewPortalVisibilityGraph returns an empty graph.
func NewPortalVisibilityGraph() *PortalVisibilityGraph {
	g := &PortalVisibilityGraph{
		cells:         make(map[string]cellRecord),
		portals:       make(map[string]portalRecord),
		revisions:     make(map[string]uint64),
		dirty:         make(map[string]struct{}),
		maxDepth:      hardMaxDepth,
		maxCells:      hardMaxCells,
		openThreshold: defaultOpenThreshold,
	}
	g.snapshot = g.buildSnapshotLocked()
	return g
}

// AddCell registers a room by identifier and world bounds.
func (g *PortalVisibilityGraph) AddCell(id string, bounds Box) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if strings.TrimSpace(id) == "" || !validBox(bounds) {
		return ErrInvalidCell
	}
	if _, ok := g.cells[id]; ok {
		return ErrDuplicateCell
	}
	if len(g.cells) >= g.maxCells || len(g.cells) >= hardMaxCells {
		return ErrCellLimit
	}

	g.cells[id] = cellRecord{bounds: bounds}
	g.revisions[id] = initialCellRevision
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// AddPortal registers an opening between two registered cells.
func (g *PortalVisibilityGraph) AddPortal(id, from, to string, quad Quad) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if strings.TrimSpace(id) == "" {
		return ErrInvalidPortal
	}
	if _, ok := g.portals[id]; ok {
		return ErrDuplicatePortal
	}
	if _, ok := g.cells[from]; !ok {
		return ErrUnknownCell
	}
	if _, ok := g.cells[to]; !ok {
		return ErrUnknownCell
	}
	if !validPortalQuad(quad) {
		return ErrInvalidPortal
	}
	if len(g.portals) >= hardMaxPortals {
		return ErrInvalidPortal
	}

	g.portals[id] = portalRecord{
		id:       id,
		from:     from,
		to:       to,
		quad:     quad,
		open:     true,
		openness: 1,
	}
	g.bumpRevisionLocked(from)
	g.bumpRevisionLocked(to)
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// SetPortalState opens or closes a portal.
func (g *PortalVisibilityGraph) SetPortalState(id string, open bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	portal, ok := g.portals[id]
	if !ok {
		return ErrUnknownPortal
	}
	if portal.open == open {
		return nil
	}

	oldOpen := g.portalPassableLocked(portal)
	portal.open = open
	g.portals[id] = portal
	if oldOpen != g.portalPassableLocked(portal) {
		g.bumpPortalEndpointsLocked(portal.from, portal.to)
		g.snapshot = g.buildSnapshotLocked()
	}
	return nil
}

// SetPortalAjar sets how far a portal is open, from 0 to 1.
func (g *PortalVisibilityGraph) SetPortalAjar(id string, openness float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	portal, ok := g.portals[id]
	if !ok {
		return ErrUnknownPortal
	}
	if math.IsNaN(openness) || math.IsInf(openness, 0) || openness < 0 || openness > 1 {
		return ErrInvalidThreshold
	}

	oldPassable := g.portalPassableLocked(portal)
	portal.openness = openness
	g.portals[id] = portal
	if oldPassable != g.portalPassableLocked(portal) {
		g.bumpPortalEndpointsLocked(portal.from, portal.to)
		g.snapshot = g.buildSnapshotLocked()
	}
	return nil
}

// SetOpenThreshold sets the openness below which a portal counts as closed.
func (g *PortalVisibilityGraph) SetOpenThreshold(t float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || t > 1 {
		return ErrInvalidThreshold
	}
	if g.openThreshold == t {
		return nil
	}

	g.openThreshold = t
	for id := range g.cells {
		g.bumpRevisionLocked(id)
	}
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// SetMaxDepth sets the graph wide hard cap on portal depth.
func (g *PortalVisibilityGraph) SetMaxDepth(n int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if n < 0 || n > hardMaxDepth {
		return ErrInvalidDepth
	}
	g.maxDepth = n
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// SetMaxCells sets the graph wide hard cap on registered cells.
func (g *PortalVisibilityGraph) SetMaxCells(n int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if n < 0 || n > hardMaxCells || n < len(g.cells) {
		return ErrCellLimit
	}
	g.maxCells = n
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// Query resolves the visible cell set for one camera.
func (g *PortalVisibilityGraph) Query(cam Camera, budget Budget) (Visible, error) {
	if budget.MaxDepth < 0 || budget.MaxCells < 0 {
		return Visible{}, ErrInvalidBudget
	}
	if !validQuad(cam.Clip) || !validVec3(cam.Pos) {
		return Visible{}, ErrInvalidCell
	}

	g.mu.RLock()
	snapshot := g.snapshot
	g.mu.RUnlock()
	if snapshot == nil {
		return Visible{}, ErrUnknownCell
	}

	rootID, ok := snapshot.cameraCellLocked(cam.Pos)
	if !ok {
		return Visible{}, ErrUnknownCell
	}

	depthLimit := budget.MaxDepth
	if snapshot.maxDepth < depthLimit {
		depthLimit = snapshot.maxDepth
	}
	cellLimit := budget.MaxCells
	if snapshot.maxCells > 0 && (cellLimit == 0 || cellLimit > snapshot.maxCells) {
		cellLimit = snapshot.maxCells
	}

	type queryNode struct {
		id    string
		depth int
		clip  Quad
	}

	seen := map[string]struct{}{rootID: {}}
	records := map[string]queryNode{
		rootID: {id: rootID, depth: 0, clip: cam.Clip},
	}
	queue := []queryNode{{id: rootID, depth: 0, clip: cam.Clip}}

	for head := 0; head < len(queue); head++ {
		parent := queue[head]
		for _, edge := range snapshot.adjacency[parent.id] {
			child := edge.to
			if _, visited := seen[child]; visited {
				continue
			}

			nextDepth := parent.depth + 1
			if nextDepth > depthLimit {
				seen[child] = struct{}{}
				continue
			}

			clip, intersects := intersectQuad(parent.clip, edge.quad)
			if !intersects {
				continue
			}

			seen[child] = struct{}{}
			node := queryNode{id: child, depth: nextDepth, clip: clip}
			records[child] = node
			queue = append(queue, node)
		}
	}

	cells := make([]string, 0, len(records))
	for id := range records {
		cells = append(cells, id)
	}
	sort.Slice(cells, func(i, j int) bool {
		left := records[cells[i]]
		right := records[cells[j]]
		if left.depth != right.depth {
			return left.depth < right.depth
		}
		return left.id < right.id
	})
	if cellLimit > 0 && len(cells) > cellLimit {
		cells = cells[:cellLimit]
	}

	visible := Visible{
		Cells:      cells,
		Depth:      make(map[string]int, len(cells)),
		Clip:       make(map[string]Quad, len(cells)),
		Generation: snapshot.revisions[rootID],
	}
	if visible.Generation == 0 {
		visible.Generation = initialCellRevision
	}
	for _, id := range cells {
		node := records[id]
		visible.Depth[id] = node.depth
		visible.Clip[id] = node.clip
	}
	return visible, nil
}

// MarkDirty marks a cell and its portal neighbours for incremental rebuild.
func (g *PortalVisibilityGraph) MarkDirty(cellID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.cells[cellID]; !ok {
		return ErrUnknownCell
	}
	g.dirty[cellID] = struct{}{}
	for _, portal := range g.portals {
		if portal.from == cellID {
			g.dirty[portal.to] = struct{}{}
		}
		if portal.to == cellID {
			g.dirty[portal.from] = struct{}{}
		}
	}
	return nil
}

// Rebuild refreshes the adjacency index for the dirty cells.
func (g *PortalVisibilityGraph) Rebuild() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(g.dirty) == 0 {
		g.snapshot = g.buildSnapshotLocked()
		return nil
	}
	for id := range g.dirty {
		if _, ok := g.cells[id]; ok {
			g.bumpRevisionLocked(id)
		}
	}
	clear(g.dirty)
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

// Path returns the shortest open portal chain between two cells.
func (g *PortalVisibilityGraph) Path(from, to string) ([]string, error) {
	g.mu.RLock()
	snapshot := g.snapshot
	g.mu.RUnlock()
	if snapshot == nil {
		return nil, ErrUnknownCell
	}
	if _, ok := snapshot.cells[from]; !ok {
		return nil, ErrUnknownCell
	}
	if _, ok := snapshot.cells[to]; !ok {
		return nil, ErrUnknownCell
	}
	if from == to {
		return []string{from}, nil
	}

	type pathNode struct {
		id    string
		depth int
		path  []string
	}

	seen := map[string]struct{}{from: {}}
	queue := []pathNode{{id: from, depth: 0, path: []string{from}}}
	for head := 0; head < len(queue); head++ {
		parent := queue[head]
		for _, edge := range snapshot.adjacency[parent.id] {
			child := edge.to
			if _, visited := seen[child]; visited {
				continue
			}
			nextDepth := parent.depth + 1
			if nextDepth > snapshot.maxDepth {
				continue
			}

			seen[child] = struct{}{}
			nextPath := append(append([]string(nil), parent.path...), child)
			if child == to {
				return nextPath, nil
			}
			queue = append(queue, pathNode{id: child, depth: nextDepth, path: nextPath})
		}
	}
	return nil, ErrUnreachable
}

type snapshotCell struct {
	ID     string `json:"id"`
	Bounds Box    `json:"bounds"`
}

type snapshotPortal struct {
	ID       string  `json:"id"`
	From     string  `json:"from"`
	To       string  `json:"to"`
	Quad     Quad    `json:"quad"`
	Open     bool    `json:"open"`
	Openness float64 `json:"openness"`
}

type snapshotPayload struct {
	Version       int               `json:"version"`
	MaxDepth      int               `json:"max_depth"`
	MaxCells      int               `json:"max_cells"`
	OpenThreshold float64           `json:"open_threshold"`
	Cells         []snapshotCell    `json:"cells"`
	Portals       []snapshotPortal  `json:"portals"`
	Revisions     map[string]uint64 `json:"revisions"`
	Dirty         []string          `json:"dirty,omitempty"`
}

// Snapshot serialises the cell, portal and revision tables.
func (g *PortalVisibilityGraph) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	payload := snapshotPayload{
		Version:       snapshotVersion,
		MaxDepth:      g.maxDepth,
		MaxCells:      g.maxCells,
		OpenThreshold: g.openThreshold,
		Cells:         make([]snapshotCell, 0, len(g.cells)),
		Portals:       make([]snapshotPortal, 0, len(g.portals)),
		Revisions:     make(map[string]uint64, len(g.cells)),
	}
	for id, cell := range g.cells {
		payload.Cells = append(payload.Cells, snapshotCell{ID: id, Bounds: cell.bounds})
		payload.Revisions[id] = g.revisions[id]
	}
	for id, portal := range g.portals {
		payload.Portals = append(payload.Portals, snapshotPortal{
			ID:       id,
			From:     portal.from,
			To:       portal.to,
			Quad:     portal.quad,
			Open:     portal.open,
			Openness: portal.openness,
		})
	}
	sort.Slice(payload.Cells, func(i, j int) bool { return payload.Cells[i].ID < payload.Cells[j].ID })
	sort.Slice(payload.Portals, func(i, j int) bool { return payload.Portals[i].ID < payload.Portals[j].ID })
	for id := range g.dirty {
		payload.Dirty = append(payload.Dirty, id)
	}
	sort.Strings(payload.Dirty)

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the graph contents from a snapshot payload.
func (g *PortalVisibilityGraph) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshotPayload(payload); err != nil {
		return err
	}

	cells := make(map[string]cellRecord, len(payload.Cells))
	revisions := make(map[string]uint64, len(payload.Cells))
	for _, cell := range payload.Cells {
		cells[cell.ID] = cellRecord{bounds: cell.Bounds}
		revision := payload.Revisions[cell.ID]
		if revision == 0 {
			revision = initialCellRevision
		}
		revisions[cell.ID] = revision
	}
	portals := make(map[string]portalRecord, len(payload.Portals))
	for _, portal := range payload.Portals {
		portals[portal.ID] = portalRecord{
			id:       portal.ID,
			from:     portal.From,
			to:       portal.To,
			quad:     portal.Quad,
			open:     portal.Open,
			openness: portal.Openness,
		}
	}
	dirty := make(map[string]struct{}, len(payload.Dirty))
	for _, id := range payload.Dirty {
		dirty[id] = struct{}{}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cells = cells
	g.portals = portals
	g.revisions = revisions
	g.dirty = dirty
	g.maxDepth = payload.MaxDepth
	g.maxCells = payload.MaxCells
	g.openThreshold = payload.OpenThreshold
	g.snapshot = g.buildSnapshotLocked()
	return nil
}

func (g *PortalVisibilityGraph) buildSnapshotLocked() *graphSnapshot {
	snapshot := &graphSnapshot{
		cells:     make(map[string]cellRecord, len(g.cells)),
		revisions: make(map[string]uint64, len(g.cells)),
		adjacency: make(map[string][]portalEdge),
		maxDepth:  g.maxDepth,
		maxCells:  g.maxCells,
	}
	for id, cell := range g.cells {
		snapshot.cells[id] = cell
		snapshot.revisions[id] = g.revisions[id]
	}
	for _, portal := range g.portals {
		if !g.portalPassableLocked(portal) {
			continue
		}
		snapshot.adjacency[portal.from] = append(snapshot.adjacency[portal.from], portalEdge{
			portalID: portal.id,
			to:       portal.to,
			quad:     portal.quad,
		})
	}
	for id := range snapshot.adjacency {
		edges := snapshot.adjacency[id]
		sort.Slice(edges, func(i, j int) bool {
			if edges[i].to != edges[j].to {
				return edges[i].to < edges[j].to
			}
			return edges[i].portalID < edges[j].portalID
		})
		snapshot.adjacency[id] = edges
	}
	return snapshot
}

func (g *PortalVisibilityGraph) portalPassableLocked(portal portalRecord) bool {
	return portal.open && portal.openness >= g.openThreshold
}

func (g *PortalVisibilityGraph) bumpPortalEndpointsLocked(from, to string) {
	g.bumpRevisionLocked(from)
	g.bumpRevisionLocked(to)
}

func (g *PortalVisibilityGraph) bumpRevisionLocked(id string) {
	revision := g.revisions[id]
	if revision == 0 {
		revision = initialCellRevision
	}
	if revision == ^uint64(0) {
		revision = initialCellRevision
	} else {
		revision++
	}
	g.revisions[id] = revision
}

func (s *graphSnapshot) cameraCellLocked(pos Vec3) (string, bool) {
	var selected string
	selectedVolume := math.Inf(1)

	for id, cell := range s.cells {
		if !containsPoint(cell.bounds, pos) {
			continue
		}
		volume := boxVolume(cell.bounds)
		if selected == "" || volume < selectedVolume || (volume == selectedVolume && id < selected) {
			selected = id
			selectedVolume = volume
		}
	}
	return selected, selected != ""
}

func validateSnapshotPayload(payload snapshotPayload) error {
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.MaxDepth < 0 || payload.MaxDepth > hardMaxDepth {
		return ErrBadSnapshot
	}
	if payload.MaxCells < 0 || payload.MaxCells > hardMaxCells {
		return ErrBadSnapshot
	}
	if math.IsNaN(payload.OpenThreshold) || math.IsInf(payload.OpenThreshold, 0) ||
		payload.OpenThreshold < 0 || payload.OpenThreshold > 1 {
		return ErrBadSnapshot
	}
	if len(payload.Cells) > payload.MaxCells {
		return ErrBadSnapshot
	}
	if len(payload.Portals) > hardMaxPortals {
		return ErrBadSnapshot
	}

	seenCells := make(map[string]struct{}, len(payload.Cells))
	for _, cell := range payload.Cells {
		if strings.TrimSpace(cell.ID) == "" || !validBox(cell.Bounds) {
			return ErrBadSnapshot
		}
		if _, ok := seenCells[cell.ID]; ok {
			return ErrBadSnapshot
		}
		seenCells[cell.ID] = struct{}{}
	}

	seenPortals := make(map[string]struct{}, len(payload.Portals))
	for _, portal := range payload.Portals {
		if strings.TrimSpace(portal.ID) == "" {
			return ErrBadSnapshot
		}
		if _, ok := seenPortals[portal.ID]; ok {
			return ErrBadSnapshot
		}
		if _, ok := seenCells[portal.From]; !ok {
			return ErrBadSnapshot
		}
		if _, ok := seenCells[portal.To]; !ok {
			return ErrBadSnapshot
		}
		if !validPortalQuad(portal.Quad) {
			return ErrBadSnapshot
		}
		if math.IsNaN(portal.Openness) || math.IsInf(portal.Openness, 0) ||
			portal.Openness < 0 || portal.Openness > 1 {
			return ErrBadSnapshot
		}
		seenPortals[portal.ID] = struct{}{}
	}
	seenDirty := make(map[string]struct{}, len(payload.Dirty))
	for _, id := range payload.Dirty {
		if _, ok := seenCells[id]; !ok {
			return ErrBadSnapshot
		}
		if _, ok := seenDirty[id]; ok {
			return ErrBadSnapshot
		}
		seenDirty[id] = struct{}{}
	}
	return nil
}

func validBox(box Box) bool {
	if !validVec3(box.Min) || !validVec3(box.Max) {
		return false
	}
	return box.Min.X <= box.Max.X && box.Min.Y <= box.Max.Y && box.Min.Z <= box.Max.Z
}

func validVec3(value Vec3) bool {
	return !math.IsNaN(value.X) && !math.IsInf(value.X, 0) &&
		!math.IsNaN(value.Y) && !math.IsInf(value.Y, 0) &&
		!math.IsNaN(value.Z) && !math.IsInf(value.Z, 0)
}

func validQuad(quad Quad) bool {
	if !validVec2(quad.Min) || !validVec2(quad.Max) {
		return false
	}
	return quad.Min.U <= quad.Max.U && quad.Min.V <= quad.Max.V
}

func validPortalQuad(quad Quad) bool {
	if !validQuad(quad) {
		return false
	}
	return quad.Min.U < quad.Max.U && quad.Min.V < quad.Max.V
}

func validVec2(value Vec2) bool {
	return !math.IsNaN(value.U) && !math.IsInf(value.U, 0) &&
		!math.IsNaN(value.V) && !math.IsInf(value.V, 0)
}

func containsPoint(box Box, point Vec3) bool {
	return point.X >= box.Min.X && point.X <= box.Max.X &&
		point.Y >= box.Min.Y && point.Y <= box.Max.Y &&
		point.Z >= box.Min.Z && point.Z <= box.Max.Z
}

func boxVolume(box Box) float64 {
	return (box.Max.X - box.Min.X) * (box.Max.Y - box.Min.Y) * (box.Max.Z - box.Min.Z)
}

func intersectQuad(left, right Quad) (Quad, bool) {
	quad := Quad{
		Min: Vec2{
			U: math.Max(left.Min.U, right.Min.U),
			V: math.Max(left.Min.V, right.Min.V),
		},
		Max: Vec2{
			U: math.Min(left.Max.U, right.Max.U),
			V: math.Min(left.Max.V, right.Max.V),
		},
	}
	if quad.Min.U >= quad.Max.U || quad.Min.V >= quad.Max.V {
		return Quad{}, false
	}
	return quad, true
}
