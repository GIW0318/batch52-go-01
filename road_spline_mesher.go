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

const (
	snapshotVersion = 1
	seamEpsilon     = 1e-7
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
	mu               sync.RWMutex
	maxControlPoints int
	maxChunkVertices int
	maxChunkLength   float64
	splines          map[string]*splineState
}

type splineState struct {
	desc       SplineDesc
	profile    RoadProfile
	hasProfile bool
	curve      *centerline
	chunks     []chunkRecord
}

type chunkRecord struct {
	chunk     Chunk
	startSeam boundarySection
	endSeam   boundarySection
	dirty     bool
	bakes     int
}

type boundarySection struct {
	Boundary int
	Distance float64
	Left     Vec3
	Right    Vec3
	Normal   Vec3
}

type distRange struct {
	start float64
	end   float64
}

type arcNode struct {
	u    float64
	dist float64
	pos  Vec3
}

type centerline struct {
	points        []Vec3
	closed        bool
	segCount      int
	tangents      []Vec3
	segmentStarts []float64
	nodes         []arcNode
	length        float64
}

// NewRoadSplineMesher builds a mesher with fixed control point, vertex and
// chunk length budgets.
func NewRoadSplineMesher(maxControlPoints, maxChunkVertices int, maxChunkLength float64) (*RoadSplineMesher, error) {
	if maxControlPoints <= 0 || maxChunkVertices <= 0 || !positiveFinite(maxChunkLength) {
		return nil, ErrInvalidConfig
	}
	return &RoadSplineMesher{
		maxControlPoints: maxControlPoints,
		maxChunkVertices: maxChunkVertices,
		maxChunkLength:   maxChunkLength,
		splines:          make(map[string]*splineState),
	}, nil
}

// AddSpline registers one road spline.
func (m *RoadSplineMesher) AddSpline(desc SplineDesc) error {
	normalized, err := validateSplineDesc(desc, m.maxControlPoints)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.splines[normalized.ID]; ok {
		return ErrSplineExists
	}

	state := &splineState{
		desc:    normalized,
		profile: defaultProfile(normalized),
		curve:   newCenterline(normalized.Points, normalized.Closed),
	}
	m.splines[normalized.ID] = state
	return nil
}

// RemoveSpline drops a spline and returns the number of chunks removed.
func (m *RoadSplineMesher) RemoveSpline(id string) (int, error) {
	id = normalizeID(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.splines[id]
	if !ok {
		return 0, ErrUnknownSpline
	}
	removed := len(state.chunks)
	delete(m.splines, id)
	return removed, nil
}

// UpdateSpline replaces the control points and returns the dirty chunk count.
func (m *RoadSplineMesher) UpdateSpline(id string, points []Vec3) (int, error) {
	id = normalizeID(id)
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.splines[id]
	if !ok {
		return 0, ErrUnknownSpline
	}
	updatedPoints, err := validateControlPoints(points, state.desc.Closed, m.maxControlPoints)
	if err != nil {
		return 0, err
	}

	oldCurve := state.curve
	oldPoints := state.desc.Points
	newCurve := newCenterline(updatedPoints, state.desc.Closed)
	state.curve = newCurve
	state.desc.Points = updatedPoints

	if len(oldPoints) != len(updatedPoints) {
		for i := range state.chunks {
			state.chunks[i].dirty = true
		}
		return len(state.chunks), nil
	}

	var ranges []distRange
	allChanged := false
	for i := range updatedPoints {
		if samePoint(oldPoints[i], updatedPoints[i]) {
			continue
		}
		allChanged = true
		ranges = append(ranges, affectedRanges(oldCurve, i)...)
		ranges = append(ranges, affectedRanges(newCurve, i)...)
	}
	if !allChanged {
		return 0, nil
	}

	dirty := 0
	for i := range state.chunks {
		rec := &state.chunks[i]
		hit := false
		for _, r := range ranges {
			if rangesOverlap(r.start, r.end, rec.chunk.StartDist, rec.chunk.EndDist) {
				hit = true
				break
			}
		}
		if rec.chunk.EndDist > newCurve.length+rangeEpsilon(newCurve.length) {
			hit = true
		}
		if hit {
			rec.dirty = true
			dirty++
		}
	}
	return dirty, nil
}

// BakeRange bakes the closed distance interval into chunks.
func (m *RoadSplineMesher) BakeRange(id string, startDist, endDist float64) ([]Chunk, error) {
	id = normalizeID(id)
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.splines[id]
	if !ok {
		return nil, ErrUnknownSpline
	}
	if !validClosedRange(startDist, endDist, state.curve.length) {
		return nil, ErrInvalidRange
	}
	maxSections := m.maxChunkVertices / 2
	if maxSections < 2 {
		return nil, ErrInvalidConfig
	}

	oldBakes := make(map[[2]float64]int, len(state.chunks))
	for i := range state.chunks {
		rec := &state.chunks[i]
		oldBakes[[2]float64{rec.chunk.StartDist, rec.chunk.EndDist}] = rec.bakes
	}

	records := make([]chunkRecord, 0, len(state.chunks))
	for _, base := range splitByMaxLength(startDist, endDist, m.maxChunkLength) {
		samples := m.sampleDistances(state, base.start, base.end)
		groups, err := groupDistances(samples, maxSections)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			rec := m.buildRecord(state, group)
			rec.bakes = 1
			if bakes, exists := oldBakes[[2]float64{rec.chunk.StartDist, rec.chunk.EndDist}]; exists {
				rec.bakes = bakes + 1
			}
			records = append(records, rec)
		}
	}
	renumber(records)
	state.chunks = records
	return copyChunks(records), nil
}

// Rebake rebuilds only the chunks currently marked dirty.
func (m *RoadSplineMesher) Rebake(id string) (int, error) {
	id = normalizeID(id)
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.splines[id]
	if !ok {
		return 0, ErrUnknownSpline
	}
	maxSections := m.maxChunkVertices / 2
	if maxSections < 2 {
		for i := range state.chunks {
			if state.chunks[i].dirty {
				return 0, ErrInvalidConfig
			}
		}
		return 0, nil
	}

	records := make([]chunkRecord, 0, len(state.chunks))
	rebaked := 0
	for i := range state.chunks {
		old := state.chunks[i]
		if !old.dirty {
			records = append(records, old)
			continue
		}

		start := old.chunk.StartDist
		end := old.chunk.EndDist
		if start >= state.curve.length {
			continue
		}
		if end > state.curve.length+rangeEpsilon(state.curve.length) {
			end = state.curve.length
		}
		if end <= start {
			continue
		}

		samples := m.sampleDistances(state, start, end)
		groups, err := groupDistances(samples, maxSections)
		if err != nil {
			return 0, err
		}
		for _, group := range groups {
			rec := m.buildRecord(state, group)
			rec.bakes = old.bakes + 1
			records = append(records, rec)
			rebaked++
		}
	}
	renumber(records)
	state.chunks = records
	return rebaked, nil
}

// SetProfile replaces the cross-section profile of one spline.
func (m *RoadSplineMesher) SetProfile(id string, profile RoadProfile) error {
	id = normalizeID(id)
	if err := validateProfile(profile); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.splines[id]
	if !ok {
		return ErrUnknownSpline
	}
	state.profile = profile
	state.hasProfile = true
	for i := range state.chunks {
		state.chunks[i].dirty = true
	}
	return nil
}

// Length returns the arc length of one spline.
func (m *RoadSplineMesher) Length(id string) (float64, error) {
	id = normalizeID(id)
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.splines[id]
	if !ok {
		return 0, ErrUnknownSpline
	}
	return state.curve.length, nil
}

// SampleAt evaluates the road cross-section at one arc length distance.
func (m *RoadSplineMesher) SampleAt(id string, dist float64) (Sample, error) {
	id = normalizeID(id)
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.splines[id]
	if !ok {
		return Sample{}, ErrUnknownSpline
	}
	if math.IsNaN(dist) || dist < 0 || dist > state.curve.length {
		return Sample{}, ErrInvalidRange
	}
	return sampleAt(state, dist), nil
}

// SeamOf returns the seam at the end boundary of one chunk.
func (m *RoadSplineMesher) SeamOf(id string, chunkIndex int) (Seam, error) {
	id = normalizeID(id)
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.splines[id]
	if !ok {
		return Seam{}, ErrUnknownSpline
	}
	if chunkIndex < 0 || chunkIndex >= len(state.chunks) {
		return Seam{}, ErrInvalidRange
	}

	rec := state.chunks[chunkIndex]
	matched := false
	if chunkIndex+1 < len(state.chunks) {
		next := state.chunks[chunkIndex+1]
		matched = distancesClose(rec.endSeam.Distance, next.startSeam.Distance) &&
			sectionsClose(rec.endSeam, next.startSeam)
	} else if state.desc.Closed && len(state.chunks) > 0 {
		first := state.chunks[0]
		matched = distancesClose(rec.endSeam.Distance, state.curve.length) &&
			nearZero(first.startSeam.Distance) &&
			sectionsClose(rec.endSeam, first.startSeam)
	}

	return Seam{
		Boundary: chunkIndex,
		Distance: rec.endSeam.Distance,
		Left:     rec.endSeam.Left,
		Right:    rec.endSeam.Right,
		Normal:   rec.endSeam.Normal,
		Matched:  matched,
	}, nil
}

// ChunkStats lists the bake state of every chunk of one spline.
func (m *RoadSplineMesher) ChunkStats(id string) []ChunkStat {
	id = normalizeID(id)
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.splines[id]
	if !ok {
		return nil
	}
	stats := make([]ChunkStat, len(state.chunks))
	for i := range state.chunks {
		rec := &state.chunks[i]
		stats[i] = ChunkStat{
			Index:     rec.chunk.Index,
			StartDist: rec.chunk.StartDist,
			EndDist:   rec.chunk.EndDist,
			Vertices:  len(rec.chunk.Vertices),
			Dirty:     rec.dirty,
			Bakes:     rec.bakes,
		}
	}
	return stats
}

// Snapshot serialises splines, profiles, chunks and chunk bake state.
func (m *RoadSplineMesher) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ids := make([]string, 0, len(m.splines))
	for id := range m.splines {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	payload := snapshotPayload{Version: snapshotVersion, Splines: make([]snapshotSpline, 0, len(ids))}
	for _, id := range ids {
		state := m.splines[id]
		ss := snapshotSpline{
			ID:         state.desc.ID,
			Points:     append([]Vec3(nil), state.desc.Points...),
			Closed:     state.desc.Closed,
			Tolerance:  state.desc.Tolerance,
			Width:      state.desc.Width,
			Profile:    state.profile,
			HasProfile: state.hasProfile,
			Chunks:     make([]snapshotChunk, len(state.chunks)),
		}
		for i := range state.chunks {
			rec := &state.chunks[i]
			ss.Chunks[i] = snapshotChunk{
				Index:     rec.chunk.Index,
				StartDist: rec.chunk.StartDist,
				EndDist:   rec.chunk.EndDist,
				Vertices:  append([]Vec3(nil), rec.chunk.Vertices...),
				Normals:   append([]Vec3(nil), rec.chunk.Normals...),
				UVs:       append([]Vec2(nil), rec.chunk.UVs...),
				LeftEdge:  append([]Vec3(nil), rec.chunk.LeftEdge...),
				RightEdge: append([]Vec3(nil), rec.chunk.RightEdge...),
				Dirty:     rec.dirty,
				Bakes:     rec.bakes,
				StartSeam: toSnapshotSection(rec.startSeam),
				EndSeam:   toSnapshotSection(rec.endSeam),
			}
		}
		payload.Splines = append(payload.Splines, ss)
	}
	return json.Marshal(payload)
}

// Restore replaces the mesher state from a snapshot payload.
func (m *RoadSplineMesher) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored := make(map[string]*splineState, len(payload.Splines))
	for i := range payload.Splines {
		ss := &payload.Splines[i]
		id := normalizeID(ss.ID)
		if id == "" {
			return ErrBadSnapshot
		}
		if _, exists := restored[id]; exists {
			return ErrBadSnapshot
		}
		desc := SplineDesc{
			ID:        id,
			Points:    append([]Vec3(nil), ss.Points...),
			Closed:    ss.Closed,
			Tolerance: ss.Tolerance,
			Width:     ss.Width,
		}
		normalized, err := validateSplineDesc(desc, m.maxControlPoints)
		if err != nil {
			return ErrBadSnapshot
		}
		profile := defaultProfile(normalized)
		if ss.HasProfile {
			if err := validateProfile(ss.Profile); err != nil {
				return ErrBadSnapshot
			}
			profile = ss.Profile
		}

		state := &splineState{
			desc:       normalized,
			profile:    profile,
			hasProfile: ss.HasProfile,
			curve:      newCenterline(normalized.Points, normalized.Closed),
		}
		chunks, err := m.restoreChunks(state, ss.Chunks)
		if err != nil {
			return err
		}
		state.chunks = chunks
		restored[id] = state
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.splines = restored
	return nil
}

func validateSplineDesc(desc SplineDesc, maxControlPoints int) (SplineDesc, error) {
	id := normalizeID(desc.ID)
	if id == "" || !positiveFinite(desc.Tolerance) || !positiveFinite(desc.Width) {
		return SplineDesc{}, ErrInvalidSpline
	}
	points, err := validateControlPoints(desc.Points, desc.Closed, maxControlPoints)
	if err != nil {
		return SplineDesc{}, err
	}
	desc.ID = id
	desc.Points = points
	return desc, nil
}

func validateControlPoints(points []Vec3, closed bool, maxControlPoints int) ([]Vec3, error) {
	minPoints := 2
	if closed {
		minPoints = 3
	}
	if len(points) < minPoints {
		return nil, ErrInvalidSpline
	}
	if len(points) > maxControlPoints {
		return nil, ErrControlPointLimit
	}
	for i := range points {
		if !finiteVec(points[i]) {
			return nil, ErrInvalidSpline
		}
	}
	return append([]Vec3(nil), points...), nil
}

func validateProfile(profile RoadProfile) error {
	if !positiveFinite(profile.HalfWidth) || profile.TransitionLength < 0 ||
		!finiteFloat(profile.TransitionLength) || !finiteFloat(profile.CrossSlope) ||
		!finiteFloat(profile.Superelevation) {
		return ErrInvalidProfile
	}
	return nil
}

func defaultProfile(desc SplineDesc) RoadProfile {
	return RoadProfile{HalfWidth: desc.Width / 2}
}

func normalizeID(id string) string {
	return strings.TrimSpace(id)
}

func positiveFinite(v float64) bool {
	return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}

func finiteFloat(v float64) bool {
	return !math.IsInf(v, 0) && !math.IsNaN(v)
}

func finiteVec(v Vec3) bool {
	return finiteFloat(v.X) && finiteFloat(v.Y) && finiteFloat(v.Z)
}

func samePoint(a, b Vec3) bool {
	return a.X == b.X && a.Y == b.Y && a.Z == b.Z
}

func newCenterline(points []Vec3, closed bool) *centerline {
	c := &centerline{
		points:   append([]Vec3(nil), points...),
		closed:   closed,
		tangents: make([]Vec3, len(points)),
	}
	if closed {
		c.segCount = len(points)
	} else {
		c.segCount = len(points) - 1
	}
	c.segmentStarts = make([]float64, c.segCount+1)
	if c.segCount <= 0 {
		c.nodes = []arcNode{{u: 0, dist: 0, pos: Vec3{}}}
		return c
	}

	n := len(points)
	for i := 0; i < n; i++ {
		if closed {
			prev := points[(i-1+n)%n]
			next := points[(i+1)%n]
			c.tangents[i] = scaleVec(subVec(next, prev), 0.5)
		} else {
			switch i {
			case 0:
				c.tangents[i] = subVec(points[1], points[0])
			case n - 1:
				c.tangents[i] = subVec(points[n-1], points[n-2])
			default:
				c.tangents[i] = scaleVec(subVec(points[i+1], points[i-1]), 0.5)
			}
		}
	}

	c.nodes = make([]arcNode, 0, 64)
	c.nodes = append(c.nodes, arcNode{u: 0, dist: 0, pos: points[0]})
	dist := 0.0
	prevPos := points[0]
	for seg := 0; seg < c.segCount; seg++ {
		segLen := c.approxSegmentLength(seg)
		subdivs := int(math.Ceil(segLen / 0.5))
		if subdivs < 16 {
			subdivs = 16
		}
		if subdivs > 1024 {
			subdivs = 1024
		}
		for j := 1; j <= subdivs; j++ {
			u := float64(j) / float64(subdivs)
			pos := c.evalSegment(seg, u)
			dist += distanceVec(prevPos, pos)
			c.nodes = append(c.nodes, arcNode{u: float64(seg) + u, dist: dist, pos: pos})
			prevPos = pos
		}
		c.segmentStarts[seg+1] = dist
	}
	c.length = dist
	return c
}

func (c *centerline) approxSegmentLength(seg int) float64 {
	mid := c.evalSegment(seg, 0.5)
	start := c.points[seg]
	end := c.points[(seg+1)%len(c.points)]
	return distanceVec(start, mid) + distanceVec(mid, end)
}

func (c *centerline) evalSegment(seg int, u float64) Vec3 {
	if u <= 0 {
		u = 0
	} else if u >= 1 {
		u = 1
	}
	n := len(c.points)
	i := seg
	j := seg + 1
	if c.closed {
		j %= n
	}
	p0 := c.points[i]
	p1 := c.points[j]
	m0 := c.tangents[i]
	m1 := c.tangents[j]

	u2 := u * u
	u3 := u2 * u
	h00 := 2*u3 - 3*u2 + 1
	h10 := u3 - 2*u2 + u
	h01 := -2*u3 + 3*u2
	h11 := u3 - u2

	return Vec3{
		X: h00*p0.X + h10*m0.X + h01*p1.X + h11*m1.X,
		Y: h00*p0.Y + h10*m0.Y + h01*p1.Y + h11*m1.Y,
		Z: h00*p0.Z + h10*m0.Z + h01*p1.Z + h11*m1.Z,
	}
}

func (c *centerline) derivativeSegment(seg int, u float64) Vec3 {
	if u < 0 {
		u = 0
	} else if u > 1 {
		u = 1
	}
	n := len(c.points)
	i := seg
	j := seg + 1
	if c.closed {
		j %= n
	}
	p0 := c.points[i]
	p1 := c.points[j]
	m0 := c.tangents[i]
	m1 := c.tangents[j]

	u2 := u * u
	d00 := 6*u2 - 6*u
	d10 := 3*u2 - 4*u + 1
	d01 := -6*u2 + 6*u
	d11 := 3*u2 - 2*u

	return Vec3{
		X: d00*p0.X + d10*m0.X + d01*p1.X + d11*m1.X,
		Y: d00*p0.Y + d10*m0.Y + d01*p1.Y + d11*m1.Y,
		Z: d00*p0.Z + d10*m0.Z + d01*p1.Z + d11*m1.Z,
	}
}

func (c *centerline) segmentAndU(param float64) (int, float64) {
	if param <= 0 {
		return 0, 0
	}
	if param >= float64(c.segCount) {
		return c.segCount - 1, 1
	}
	seg := int(math.Floor(param))
	if seg >= c.segCount {
		seg = c.segCount - 1
	}
	return seg, param - float64(seg)
}

func (c *centerline) positionAtParam(param float64) Vec3 {
	seg, u := c.segmentAndU(param)
	return c.evalSegment(seg, u)
}

func (c *centerline) tangentAtParam(param float64) Vec3 {
	seg, u := c.segmentAndU(param)
	return normalizeVec(c.derivativeSegment(seg, u))
}

func (c *centerline) endpointPos() Vec3 {
	if c.closed {
		return c.points[0]
	}
	return c.points[len(c.points)-1]
}

func (c *centerline) paramAtDistance(dist float64) float64 {
	if dist <= 0 {
		return 0
	}
	if dist >= c.length || c.length <= 0 {
		return float64(c.segCount)
	}
	idx := sort.Search(len(c.nodes), func(i int) bool {
		return c.nodes[i].dist > dist
	}) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(c.nodes)-1 {
		return c.nodes[len(c.nodes)-1].u
	}
	a := c.nodes[idx]
	b := c.nodes[idx+1]
	span := b.dist - a.dist
	if span <= 0 {
		return b.u
	}
	f := (dist - a.dist) / span
	if f < 0 {
		f = 0
	} else if f > 1 {
		f = 1
	}
	return a.u + (b.u-a.u)*f
}

func (c *centerline) posAtDistance(dist float64) Vec3 {
	if dist <= 0 {
		return c.points[0]
	}
	if dist >= c.length {
		return c.endpointPos()
	}
	return c.positionAtParam(c.paramAtDistance(dist))
}

func (c *centerline) tangentAtDistance(dist float64) Vec3 {
	if c.length <= 0 {
		return Vec3{X: 1}
	}
	param := c.paramAtDistance(dist)
	tangent := c.tangentAtParam(param)
	if vecLengthSquared(tangent) > 1e-24 {
		return tangent
	}

	const probe = 1e-6
	lo := math.Max(0, dist-probe)
	hi := math.Min(c.length, dist+probe)
	secant := subVec(c.posAtDistance(hi), c.posAtDistance(lo))
	if vecLengthSquared(secant) > 1e-24 {
		return normalizeVec(secant)
	}
	return Vec3{X: 1}
}

func sampleAt(state *splineState, dist float64) Sample {
	if dist < 0 {
		dist = 0
	}
	position := state.curve.posAtDistance(dist)
	normal := sectionNormal(state, dist)
	slope := crossSlopeAt(state, dist)
	halfWidth := state.profile.HalfWidth

	left := addVec(position, scaleVec(normal, halfWidth))
	right := subVec(position, scaleVec(normal, halfWidth))
	left.Y += halfWidth * slope
	right.Y -= halfWidth * slope

	return Sample{
		Position:   position,
		Left:       left,
		Right:      right,
		Normal:     normal,
		Distance:   dist,
		TextureU:   dist / 10,
		CrossSlope: slope,
	}
}

func sectionNormal(state *splineState, dist float64) Vec3 {
	c := state.curve
	if c.closed && (dist <= seamEpsilon || dist >= c.length-seamEpsilon) && c.length > 0 {
		startTangent := c.tangentAtDistance(0)
		endTangent := c.tangentAtDistance(c.length)
		n0 := lateralNormal(startTangent)
		n1 := lateralNormal(endTangent)
		avg := addVec(n0, n1)
		if vecLengthSquared(avg) > 1e-24 {
			return normalizeVec(avg)
		}
		return n0
	}
	return lateralNormal(c.tangentAtDistance(dist))
}

func lateralNormal(tangent Vec3) Vec3 {
	up := Vec3{Y: 1}
	normal := crossVec(tangent, up)
	if vecLengthSquared(normal) <= 1e-24 {
		normal = crossVec(tangent, Vec3{Z: 1})
	}
	if vecLengthSquared(normal) <= 1e-24 {
		return Vec3{Z: 1}
	}
	return normalizeVec(normal)
}

func crossSlopeAt(state *splineState, dist float64) float64 {
	profile := state.profile
	if profile.TransitionLength <= 0 {
		return profile.CrossSlope + profile.Superelevation
	}
	if state.curve.closed && dist >= state.curve.length {
		dist = 0
	}
	t := dist / profile.TransitionLength
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return profile.CrossSlope + profile.Superelevation*t
}

func (m *RoadSplineMesher) sampleDistances(state *splineState, start, end float64) []float64 {
	if end <= start {
		return []float64{start}
	}
	distances := []float64{start}
	m.appendAdaptive(state, start, end, state.desc.Tolerance, 0, &distances)
	if len(distances) == 0 || math.Abs(distances[len(distances)-1]-end) > 1e-12 {
		distances = append(distances, end)
	}
	return sanitizeDistances(distances)
}

func (m *RoadSplineMesher) appendAdaptive(state *splineState, start, end, tolerance float64, depth int, out *[]float64) {
	if end <= start {
		return
	}
	minSpan := math.Max(1e-9, state.curve.length*1e-12)
	if end-start <= minSpan {
		*out = append(*out, end)
		return
	}

	mid := start + (end-start)/2
	pa := state.curve.posAtDistance(start)
	pb := state.curve.posAtDistance(end)
	pm := state.curve.posAtDistance(mid)
	deviation := pointSegmentDistance(pm, pa, pb)

	ta := state.curve.tangentAtDistance(start)
	tm := state.curve.tangentAtDistance(mid)
	tb := state.curve.tangentAtDistance(end)
	turn := angleBetween(ta, tm) + angleBetween(tm, tb)

	split := deviation > tolerance || end-start > 2*tolerance
	if !split && turn > 1e-9 {
		radius := (end - start) / turn
		curvatureStep := math.Sqrt(8 * tolerance * radius)
		if curvatureStep > 0 && end-start > 2*curvatureStep {
			split = true
		}
	}
	if depth >= 22 || !split {
		*out = append(*out, end)
		return
	}
	m.appendAdaptive(state, start, mid, tolerance, depth+1, out)
	m.appendAdaptive(state, mid, end, tolerance, depth+1, out)
}

func sanitizeDistances(distances []float64) []float64 {
	if len(distances) == 0 {
		return nil
	}
	out := make([]float64, 0, len(distances))
	for _, dist := range distances {
		if len(out) == 0 || dist > out[len(out)-1]+1e-12 {
			out = append(out, dist)
		}
	}
	return out
}

func pointSegmentDistance(point, start, end Vec3) float64 {
	line := subVec(end, start)
	lineLen2 := vecLengthSquared(line)
	if lineLen2 <= 1e-24 {
		return distanceVec(point, start)
	}
	offset := subVec(point, start)
	cross := crossVec(offset, line)
	return math.Sqrt(vecLengthSquared(cross) / lineLen2)
}

func angleBetween(a, b Vec3) float64 {
	if vecLengthSquared(a) <= 1e-24 || vecLengthSquared(b) <= 1e-24 {
		return 0
	}
	dot := clamp(a.X*b.X+a.Y*b.Y+a.Z*b.Z, -1, 1)
	return math.Acos(dot)
}

func splitByMaxLength(start, end, maxLength float64) []distRange {
	if end <= start {
		return nil
	}
	ranges := make([]distRange, 0)
	cur := start
	for cur < end {
		next := cur + maxLength
		if next >= end {
			next = end
		}
		if next <= cur {
			next = end
		}
		ranges = append(ranges, distRange{start: cur, end: next})
		cur = next
	}
	return ranges
}

func groupDistances(distances []float64, maxSections int) ([][]float64, error) {
	if len(distances) < 2 {
		return nil, ErrInvalidRange
	}
	if maxSections < 2 {
		return nil, ErrInvalidConfig
	}
	groups := make([][]float64, 0)
	for i := 0; i < len(distances)-1; {
		j := i + maxSections - 1
		if j >= len(distances) {
			j = len(distances) - 1
		}
		if j <= i {
			j = i + 1
		}
		groups = append(groups, append([]float64(nil), distances[i:j+1]...))
		i = j
	}
	return groups, nil
}

func (m *RoadSplineMesher) buildRecord(state *splineState, distances []float64) chunkRecord {
	distances = sanitizeDistances(distances)
	sectionCount := len(distances)
	rec := chunkRecord{
		chunk: Chunk{
			StartDist: distances[0],
			EndDist:   distances[sectionCount-1],
			Vertices:  make([]Vec3, 0, sectionCount*2),
			Normals:   make([]Vec3, 0, sectionCount*2),
			UVs:       make([]Vec2, 0, sectionCount*2),
			LeftEdge:  make([]Vec3, 0, sectionCount),
			RightEdge: make([]Vec3, 0, sectionCount),
		},
	}
	var first, last Sample
	for i, dist := range distances {
		sample := sampleAt(state, dist)
		rec.chunk.Vertices = append(rec.chunk.Vertices, sample.Left, sample.Right)
		rec.chunk.Normals = append(rec.chunk.Normals, sample.Normal, sample.Normal)
		rec.chunk.UVs = append(rec.chunk.UVs, Vec2{U: sample.TextureU, V: 0}, Vec2{U: sample.TextureU, V: 1})
		rec.chunk.LeftEdge = append(rec.chunk.LeftEdge, sample.Left)
		rec.chunk.RightEdge = append(rec.chunk.RightEdge, sample.Right)
		if i == 0 {
			first = sample
		}
		last = sample
	}
	rec.startSeam = boundarySection{Distance: first.Distance, Left: first.Left, Right: first.Right, Normal: first.Normal}
	rec.endSeam = boundarySection{Distance: last.Distance, Left: last.Left, Right: last.Right, Normal: last.Normal}
	return rec
}

func renumber(records []chunkRecord) {
	for i := range records {
		records[i].chunk.Index = i
		records[i].startSeam.Boundary = i
		records[i].endSeam.Boundary = i
	}
}

func copyChunks(records []chunkRecord) []Chunk {
	chunks := make([]Chunk, len(records))
	for i := range records {
		src := records[i].chunk
		chunks[i] = Chunk{
			Index:     src.Index,
			StartDist: src.StartDist,
			EndDist:   src.EndDist,
			Vertices:  append([]Vec3(nil), src.Vertices...),
			Normals:   append([]Vec3(nil), src.Normals...),
			UVs:       append([]Vec2(nil), src.UVs...),
			LeftEdge:  append([]Vec3(nil), src.LeftEdge...),
			RightEdge: append([]Vec3(nil), src.RightEdge...),
		}
	}
	return chunks
}

func affectedRanges(c *centerline, pointIndex int) []distRange {
	if c == nil || c.segCount <= 0 {
		return nil
	}
	segments := make([]int, 0, 4)
	if c.closed {
		n := len(c.points)
		for offset := -2; offset <= 1; offset++ {
			seg := pointIndex + offset
			seg %= n
			if seg < 0 {
				seg += n
			}
			segments = append(segments, seg)
		}
	} else {
		lo := pointIndex - 2
		if lo < 0 {
			lo = 0
		}
		hi := pointIndex + 1
		if hi >= c.segCount {
			hi = c.segCount - 1
		}
		for seg := lo; seg <= hi; seg++ {
			segments = append(segments, seg)
		}
	}

	ranges := make([]distRange, 0, len(segments))
	for _, seg := range segments {
		if seg < 0 || seg >= c.segCount || seg+1 >= len(c.segmentStarts) {
			continue
		}
		ranges = append(ranges, distRange{start: c.segmentStarts[seg], end: c.segmentStarts[seg+1]})
	}
	return ranges
}

func rangesOverlap(aStart, aEnd, bStart, bEnd float64) bool {
	return aStart <= bEnd+seamEpsilon && aEnd >= bStart-seamEpsilon
}

func validClosedRange(start, end, length float64) bool {
	if math.IsNaN(start) || math.IsNaN(end) || math.IsInf(start, 0) || math.IsInf(end, 0) {
		return false
	}
	if start < 0 || end > length+rangeEpsilon(length) || start >= end {
		return false
	}
	return true
}

func rangeEpsilon(length float64) float64 {
	return math.Max(1e-9, math.Abs(length)*1e-12)
}

func distancesClose(a, b float64) bool {
	return math.Abs(a-b) <= seamEpsilon
}

func nearZero(v float64) bool {
	return math.Abs(v) <= seamEpsilon
}

func vectorsClose(a, b Vec3) bool {
	return math.Abs(a.X-b.X) <= seamEpsilon &&
		math.Abs(a.Y-b.Y) <= seamEpsilon &&
		math.Abs(a.Z-b.Z) <= seamEpsilon
}

func sectionsClose(a, b boundarySection) bool {
	return distancesClose(a.Distance, b.Distance) &&
		vectorsClose(a.Left, b.Left) &&
		vectorsClose(a.Right, b.Right) &&
		vectorsClose(a.Normal, b.Normal)
}

func addVec(a, b Vec3) Vec3 {
	return Vec3{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z}
}

func subVec(a, b Vec3) Vec3 {
	return Vec3{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z}
}

func scaleVec(v Vec3, s float64) Vec3 {
	return Vec3{X: v.X * s, Y: v.Y * s, Z: v.Z * s}
}

func crossVec(a, b Vec3) Vec3 {
	return Vec3{
		X: a.Y*b.Z - a.Z*b.Y,
		Y: a.Z*b.X - a.X*b.Z,
		Z: a.X*b.Y - a.Y*b.X,
	}
}

func vecLengthSquared(v Vec3) float64 {
	return v.X*v.X + v.Y*v.Y + v.Z*v.Z
}

func distanceVec(a, b Vec3) float64 {
	return math.Sqrt(vecLengthSquared(subVec(a, b)))
}

func normalizeVec(v Vec3) Vec3 {
	length := math.Sqrt(vecLengthSquared(v))
	if length <= 1e-15 || math.IsNaN(length) || math.IsInf(length, 0) {
		return Vec3{}
	}
	return scaleVec(v, 1/length)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

type snapshotPayload struct {
	Version int              `json:"Version"`
	Splines []snapshotSpline `json:"Splines"`
}

type snapshotSpline struct {
	ID         string          `json:"ID"`
	Points     []Vec3          `json:"Points"`
	Closed     bool            `json:"Closed"`
	Tolerance  float64         `json:"Tolerance"`
	Width      float64         `json:"Width"`
	Profile    RoadProfile     `json:"Profile"`
	HasProfile bool            `json:"HasProfile"`
	Chunks     []snapshotChunk `json:"Chunks"`
}

type snapshotChunk struct {
	Index     int             `json:"Index"`
	StartDist float64         `json:"StartDist"`
	EndDist   float64         `json:"EndDist"`
	Vertices  []Vec3          `json:"Vertices"`
	Normals   []Vec3          `json:"Normals"`
	UVs       []Vec2          `json:"UVs"`
	LeftEdge  []Vec3          `json:"LeftEdge"`
	RightEdge []Vec3          `json:"RightEdge"`
	Dirty     bool            `json:"Dirty"`
	Bakes     int             `json:"Bakes"`
	StartSeam snapshotSection `json:"StartSeam"`
	EndSeam   snapshotSection `json:"EndSeam"`
}

type snapshotSection struct {
	Boundary int     `json:"Boundary"`
	Distance float64 `json:"Distance"`
	Left     Vec3    `json:"Left"`
	Right    Vec3    `json:"Right"`
	Normal   Vec3    `json:"Normal"`
	Matched  bool    `json:"Matched"`
}

func toSnapshotSection(section boundarySection) snapshotSection {
	return snapshotSection{
		Boundary: section.Boundary,
		Distance: section.Distance,
		Left:     section.Left,
		Right:    section.Right,
		Normal:   section.Normal,
	}
}

func fromSnapshotSection(section snapshotSection) boundarySection {
	return boundarySection{
		Boundary: section.Boundary,
		Distance: section.Distance,
		Left:     section.Left,
		Right:    section.Right,
		Normal:   section.Normal,
	}
}

func (m *RoadSplineMesher) restoreChunks(state *splineState, chunks []snapshotChunk) ([]chunkRecord, error) {
	records := make([]chunkRecord, len(chunks))
	for i := range chunks {
		sc := &chunks[i]
		if sc.Index != i || !finiteFloat(sc.StartDist) || !finiteFloat(sc.EndDist) ||
			sc.StartDist < 0 || sc.EndDist <= sc.StartDist ||
			sc.EndDist > state.curve.length+seamEpsilon ||
			sc.EndDist-sc.StartDist > m.maxChunkLength+seamEpsilon ||
			sc.Bakes < 0 {
			return nil, ErrBadSnapshot
		}
		if len(sc.Vertices) == 0 || len(sc.Vertices)%2 != 0 || len(sc.Vertices) > m.maxChunkVertices {
			return nil, ErrBadSnapshot
		}
		sectionCount := len(sc.Vertices) / 2
		if sectionCount < 2 {
			return nil, ErrBadSnapshot
		}
		if len(sc.Normals) != len(sc.Vertices) || len(sc.UVs) != len(sc.Vertices) ||
			len(sc.LeftEdge) != sectionCount || len(sc.RightEdge) != sectionCount {
			return nil, ErrBadSnapshot
		}
		for _, v := range sc.Vertices {
			if !finiteVec(v) {
				return nil, ErrBadSnapshot
			}
		}
		for _, v := range sc.Normals {
			if !finiteVec(v) {
				return nil, ErrBadSnapshot
			}
		}
		for _, v := range sc.LeftEdge {
			if !finiteVec(v) {
				return nil, ErrBadSnapshot
			}
		}
		for _, v := range sc.RightEdge {
			if !finiteVec(v) {
				return nil, ErrBadSnapshot
			}
		}
		for _, uv := range sc.UVs {
			if !finiteFloat(uv.U) || !finiteFloat(uv.V) {
				return nil, ErrBadSnapshot
			}
		}

		records[i] = chunkRecord{
			chunk: Chunk{
				Index:     sc.Index,
				StartDist: sc.StartDist,
				EndDist:   sc.EndDist,
				Vertices:  append([]Vec3(nil), sc.Vertices...),
				Normals:   append([]Vec3(nil), sc.Normals...),
				UVs:       append([]Vec2(nil), sc.UVs...),
				LeftEdge:  append([]Vec3(nil), sc.LeftEdge...),
				RightEdge: append([]Vec3(nil), sc.RightEdge...),
			},
			startSeam: fromSnapshotSection(sc.StartSeam),
			endSeam:   fromSnapshotSection(sc.EndSeam),
			dirty:     sc.Dirty,
			bakes:     sc.Bakes,
		}
	}

	for i := 0; i+1 < len(records); i++ {
		left := records[i]
		right := records[i+1]
		if !distancesClose(left.chunk.EndDist, right.chunk.StartDist) ||
			!sectionsClose(left.endSeam, right.startSeam) {
			return nil, ErrSeamMismatch
		}
	}
	if state.desc.Closed && len(records) > 0 {
		first := records[0]
		last := records[len(records)-1]
		if nearZero(first.chunk.StartDist) && distancesClose(last.chunk.EndDist, state.curve.length) &&
			!sectionsClose(last.endSeam, first.startSeam) {
			return nil, ErrSeamMismatch
		}
	}

	for i := range records {
		rec := &records[i]
		if !sectionsClose(rec.startSeam, boundarySection{
			Distance: rec.chunk.StartDist,
			Left:     rec.chunk.LeftEdge[0],
			Right:    rec.chunk.RightEdge[0],
			Normal:   rec.chunk.Normals[0],
		}) {
			return nil, ErrBadSnapshot
		}
		lastSection := len(rec.chunk.LeftEdge) - 1
		if !sectionsClose(rec.endSeam, boundarySection{
			Distance: rec.chunk.EndDist,
			Left:     rec.chunk.LeftEdge[lastSection],
			Right:    rec.chunk.RightEdge[lastSection],
			Normal:   rec.chunk.Normals[len(rec.chunk.Normals)-2],
		}) {
			return nil, ErrBadSnapshot
		}
	}
	return records, nil
}
