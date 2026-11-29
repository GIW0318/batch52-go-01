package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"math"
	"sort"
	"strings"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidChunk      = errors.New("invalid chunk definition")
	ErrDuplicateChunk    = errors.New("duplicate chunk")
	ErrChunkNotFound     = errors.New("chunk not found")
	ErrMaskSize          = errors.New("density mask size mismatch")
	ErrNoDensity         = errors.New("chunk has no painted density mask")
	ErrInvalidBudget     = errors.New("invalid instance budget")
	ErrInvalidBands      = errors.New("invalid LOD distance bands")
	ErrInvalidHysteresis = errors.New("invalid LOD hysteresis")
	ErrInvalidSlopeLimit = errors.New("invalid slope limit")
	ErrNotScattered      = errors.New("chunk has not been scattered")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	// ScatterStep is the world unit spacing of the candidate lattice.
	ScatterStep = 1.0
	// IndexStride is the size of the identifier range reserved per chunk.
	IndexStride = 1000000

	snapshotVersion = 1
)

var snapshotMagic = [4]byte{'F', 'S', 'P', '1'}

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

type chunkState struct {
	id        string
	bounds    Box
	segment   int
	density   *Mask
	slope     *Mask
	budget    int
	instances []Instance
	seed      uint64
	scattered bool
	lod       int
	hasLod    bool
}

// FoliageScatterPlanner owns per chunk density masks and instance lists.
type FoliageScatterPlanner struct {
	chunks        map[string]*chunkState
	order         []string
	nextSegment   int
	lodBands      []float64
	hysteresis    float64
	slopeLimit    float64
	slopeLimitSet bool
}

// NewFoliageScatterPlanner returns an empty planner.
func NewFoliageScatterPlanner() *FoliageScatterPlanner {
	return &FoliageScatterPlanner{
		chunks: make(map[string]*chunkState),
	}
}

func (p *FoliageScatterPlanner) init() {
	if p.chunks == nil {
		p.chunks = make(map[string]*chunkState)
	}
}

// SetChunk registers a terrain chunk by identifier and bounds.
func (p *FoliageScatterPlanner) SetChunk(id string, bounds Box) error {
	p.init()
	if strings.TrimSpace(id) == "" || !validBounds(bounds) {
		return ErrInvalidChunk
	}
	if _, exists := p.chunks[id]; exists {
		return ErrDuplicateChunk
	}
	if len(p.chunks) >= IndexStride || p.nextSegment >= IndexStride {
		return ErrInvalidChunk
	}

	nx, nz, ok := candidateDimensions(bounds)
	if !ok {
		return ErrInvalidChunk
	}
	if int64(nx)*int64(nz) > IndexStride {
		return ErrInvalidChunk
	}

	chunk := &chunkState{
		id:      id,
		bounds:  bounds,
		segment: p.nextSegment,
	}
	p.nextSegment++
	p.chunks[id] = chunk
	p.order = append(p.order, id)
	return nil
}

// PaintDensity stores the density mask of one chunk.
func (p *FoliageScatterPlanner) PaintDensity(chunkID string, mask Mask) error {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return ErrChunkNotFound
	}
	if !validMask(mask) {
		return ErrMaskSize
	}
	chunk.density = cloneMask(mask)
	return nil
}

// PaintSlope stores the slope grid of one chunk, in degrees.
func (p *FoliageScatterPlanner) PaintSlope(chunkID string, slope Mask) error {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return ErrChunkNotFound
	}
	if !validMask(slope) {
		return ErrMaskSize
	}
	chunk.slope = cloneMask(slope)
	return nil
}

// Scatter rebuilds the instance list of one chunk for a random seed.
func (p *FoliageScatterPlanner) Scatter(chunkID string, seed uint64) ([]Instance, error) {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return nil, ErrChunkNotFound
	}
	if chunk.density == nil {
		return nil, ErrNoDensity
	}

	instances := p.buildInstances(chunk, seed)
	chunk.seed = seed
	chunk.instances = instances
	chunk.scattered = true
	return cloneInstances(instances), nil
}

// Rebuild re-scatters one chunk with the seed kept from the last Scatter.
func (p *FoliageScatterPlanner) Rebuild(chunkID string) error {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return ErrChunkNotFound
	}
	if !chunk.scattered {
		return ErrNotScattered
	}
	if chunk.density == nil {
		return ErrNoDensity
	}
	chunk.instances = p.buildInstances(chunk, chunk.seed)
	return nil
}

// SetBudget caps the number of instances a chunk may keep.
func (p *FoliageScatterPlanner) SetBudget(chunkID string, max int) error {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return ErrChunkNotFound
	}
	if max <= 0 {
		return ErrInvalidBudget
	}
	chunk.budget = max
	if chunk.scattered && chunk.density != nil {
		chunk.instances = p.buildInstances(chunk, chunk.seed)
	}
	return nil
}

// LodFor reports the LOD level of a chunk at a camera distance.
func (p *FoliageScatterPlanner) LodFor(chunkID string, dist float64) int {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok || math.IsNaN(dist) || math.IsInf(dist, 0) {
		return -1
	}

	raw := rawLOD(p.lodBands, dist)
	if !chunk.hasLod {
		chunk.lod = raw
		chunk.hasLod = true
		return raw
	}

	switch {
	case raw > chunk.lod:
		boundary := p.lodBands[chunk.lod]
		if dist > boundary+p.hysteresis {
			chunk.lod = raw
		}
	case raw < chunk.lod:
		boundary := p.lodBands[chunk.lod-1]
		if dist < boundary-p.hysteresis {
			chunk.lod = raw
		}
	}
	return chunk.lod
}

// SetLodBands sets the ascending distance bands between LOD levels.
func (p *FoliageScatterPlanner) SetLodBands(bands []float64) error {
	previous := math.Inf(-1)
	for _, band := range bands {
		if math.IsNaN(band) || math.IsInf(band, 0) || band < 0 || band <= previous {
			return ErrInvalidBands
		}
		previous = band
	}
	p.lodBands = append([]float64(nil), bands...)
	for _, chunk := range p.chunks {
		chunk.hasLod = false
		chunk.lod = 0
	}
	return nil
}

// SetHysteresis sets the distance margin that suppresses LOD flapping.
func (p *FoliageScatterPlanner) SetHysteresis(h float64) error {
	if math.IsNaN(h) || math.IsInf(h, 0) || h < 0 {
		return ErrInvalidHysteresis
	}
	p.hysteresis = h
	for _, chunk := range p.chunks {
		chunk.hasLod = false
		chunk.lod = 0
	}
	return nil
}

// SetSlopeLimit sets the steepest slope that still receives instances.
func (p *FoliageScatterPlanner) SetSlopeLimit(max float64) error {
	if math.IsNaN(max) || max < 0 || math.IsInf(max, -1) {
		return ErrInvalidSlopeLimit
	}
	p.slopeLimit = max
	p.slopeLimitSet = true
	return nil
}

// Visible returns the instances of a chunk inside a frustum volume.
func (p *FoliageScatterPlanner) Visible(chunkID string, frustum Frustum) ([]Instance, error) {
	p.init()
	chunk, ok := p.chunks[chunkID]
	if !ok {
		return nil, ErrChunkNotFound
	}
	if !chunk.scattered {
		return nil, ErrNotScattered
	}

	visible := make([]Instance, 0)
	for _, instance := range chunk.instances {
		if instance.ChunkID == chunkID && insideFrustum(instance.Pos, frustum) {
			visible = append(visible, instance)
		}
	}
	sort.Slice(visible, func(i, j int) bool {
		return visible[i].Index < visible[j].Index
	})
	return visible, nil
}

// ChunkCount reports how many chunks are registered.
func (p *FoliageScatterPlanner) ChunkCount() int {
	p.init()
	return len(p.chunks)
}

type snapshotChunk struct {
	ID        string
	Bounds    Box
	Segment   int
	Density   *Mask
	Slope     *Mask
	Budget    int
	Instances []Instance
	Seed      uint64
	Scattered bool
	Lod       int
	HasLod    bool
}

type snapshotPayload struct {
	Version       int
	NextSegment   int
	LodBands      []float64
	Hysteresis    float64
	SlopeLimit    float64
	SlopeLimitSet bool
	Chunks        []snapshotChunk
}

// Snapshot serialises chunks, masks and instance lists.
func (p *FoliageScatterPlanner) Snapshot() ([]byte, error) {
	p.init()
	payload := snapshotPayload{
		Version:       snapshotVersion,
		NextSegment:   p.nextSegment,
		LodBands:      append([]float64(nil), p.lodBands...),
		Hysteresis:    p.hysteresis,
		SlopeLimit:    p.slopeLimit,
		SlopeLimitSet: p.slopeLimitSet,
		Chunks:        make([]snapshotChunk, 0, len(p.order)),
	}
	for _, id := range p.order {
		chunk := p.chunks[id]
		if chunk == nil {
			continue
		}
		payload.Chunks = append(payload.Chunks, snapshotChunk{
			ID:        chunk.id,
			Bounds:    chunk.bounds,
			Segment:   chunk.segment,
			Density:   cloneMaskPtr(chunk.density),
			Slope:     cloneMaskPtr(chunk.slope),
			Budget:    chunk.budget,
			Instances: cloneInstances(chunk.instances),
			Seed:      chunk.seed,
			Scattered: chunk.scattered,
			Lod:       chunk.lod,
			HasLod:    chunk.hasLod,
		})
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(payload); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body.Bytes())
	result := make([]byte, 0, len(snapshotMagic)+len(sum)+body.Len())
	result = append(result, snapshotMagic[:]...)
	result = append(result, sum[:]...)
	result = append(result, body.Bytes()...)
	return result, nil
}

// Restore replaces the planner contents from a snapshot payload.
func (p *FoliageScatterPlanner) Restore(data []byte) error {
	headerLen := len(snapshotMagic) + sha256.Size
	if len(data) < headerLen || !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) {
		return ErrBadSnapshot
	}
	body := data[headerLen:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], data[len(snapshotMagic):headerLen]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.NextSegment < 0 || payload.NextSegment > IndexStride {
		return ErrBadSnapshot
	}
	if err := validateBands(payload.LodBands); err != nil {
		return ErrBadSnapshot
	}
	if math.IsNaN(payload.Hysteresis) || math.IsInf(payload.Hysteresis, 0) || payload.Hysteresis < 0 {
		return ErrBadSnapshot
	}
	if math.IsNaN(payload.SlopeLimit) || math.IsInf(payload.SlopeLimit, -1) || payload.SlopeLimit < 0 {
		return ErrBadSnapshot
	}
	if len(payload.Chunks) > IndexStride {
		return ErrBadSnapshot
	}

	chunks := make(map[string]*chunkState, len(payload.Chunks))
	order := make([]string, 0, len(payload.Chunks))
	segments := make(map[int]bool, len(payload.Chunks))
	maxSegment := -1
	for _, saved := range payload.Chunks {
		if strings.TrimSpace(saved.ID) == "" || !validBounds(saved.Bounds) {
			return ErrBadSnapshot
		}
		if _, exists := chunks[saved.ID]; exists {
			return ErrBadSnapshot
		}
		if saved.Segment < 0 || saved.Segment >= IndexStride || segments[saved.Segment] {
			return ErrBadSnapshot
		}
		if saved.Density != nil && !validMask(*saved.Density) {
			return ErrBadSnapshot
		}
		if saved.Slope != nil && !validMask(*saved.Slope) {
			return ErrBadSnapshot
		}
		if saved.Budget < 0 {
			return ErrBadSnapshot
		}
		if saved.HasLod && (saved.Lod < 0 || saved.Lod > len(payload.LodBands)) {
			return ErrBadSnapshot
		}
		if saved.Scattered && saved.Density == nil {
			return ErrBadSnapshot
		}
		if saved.Scattered && saved.Budget > 0 && len(saved.Instances) > saved.Budget {
			return ErrBadSnapshot
		}
		if !validInstanceList(saved.ID, saved.Segment, saved.Instances) {
			return ErrBadSnapshot
		}

		chunk := &chunkState{
			id:        saved.ID,
			bounds:    saved.Bounds,
			segment:   saved.Segment,
			density:   cloneMaskPtr(saved.Density),
			slope:     cloneMaskPtr(saved.Slope),
			budget:    saved.Budget,
			instances: cloneInstances(saved.Instances),
			seed:      saved.Seed,
			scattered: saved.Scattered,
			lod:       saved.Lod,
			hasLod:    saved.HasLod,
		}
		chunks[chunk.id] = chunk
		order = append(order, chunk.id)
		segments[chunk.segment] = true
		if chunk.segment > maxSegment {
			maxSegment = chunk.segment
		}
	}
	if payload.NextSegment <= maxSegment {
		return ErrBadSnapshot
	}

	p.chunks = chunks
	p.order = order
	p.nextSegment = payload.NextSegment
	p.lodBands = append([]float64(nil), payload.LodBands...)
	p.hysteresis = payload.Hysteresis
	p.slopeLimit = payload.SlopeLimit
	p.slopeLimitSet = payload.SlopeLimitSet
	return nil
}

type scatterCandidate struct {
	instance Instance
	priority uint64
}

func (p *FoliageScatterPlanner) buildInstances(chunk *chunkState, seed uint64) []Instance {
	nx, nz, ok := candidateDimensions(chunk.bounds)
	if !ok {
		return make([]Instance, 0)
	}

	candidates := make([]scatterCandidate, 0)
	for iz := 0; iz < nz; iz++ {
		z := chunk.bounds.Min.Z + float64(iz)*ScatterStep
		for ix := 0; ix < nx; ix++ {
			x := chunk.bounds.Min.X + float64(ix)*ScatterStep
			ordinal := iz*nx + ix
			density := sampleMask(chunk.density, chunk.bounds, x, z)
			if math.IsNaN(density) || density <= 0 {
				continue
			}
			if density > 1 {
				density = 1
			}
			if chunk.slope != nil && p.slopeLimitSet {
				slope := sampleMask(chunk.slope, chunk.bounds, x, z)
				if math.IsNaN(slope) || slope > p.slopeLimit {
					continue
				}
			}

			score := hashUnit(hashCandidate(chunk.id, seed, ordinal, 0))
			if score > density {
				continue
			}
			candidates = append(candidates, scatterCandidate{
				instance: Instance{
					Index:   chunk.segment*IndexStride + ordinal,
					ChunkID: chunk.id,
					Pos: Vec3{
						X: x,
						Y: chunk.bounds.Min.Y,
						Z: z,
					},
					Scale: 0.5 + 0.5*density,
				},
				priority: hashCandidate(chunk.id, seed, ordinal, 1),
			})
		}
	}

	if chunk.budget > 0 && len(candidates) > chunk.budget {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].priority != candidates[j].priority {
				return candidates[i].priority < candidates[j].priority
			}
			return candidates[i].instance.Index < candidates[j].instance.Index
		})
		candidates = candidates[:chunk.budget]
	}

	instances := make([]Instance, len(candidates))
	for i := range candidates {
		instances[i] = candidates[i].instance
	}
	sort.Slice(instances, func(i, j int) bool {
		return instances[i].Index < instances[j].Index
	})
	return instances
}

func validBounds(bounds Box) bool {
	values := []float64{
		bounds.Min.X, bounds.Min.Y, bounds.Min.Z,
		bounds.Max.X, bounds.Max.Y, bounds.Max.Z,
	}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return bounds.Max.X > bounds.Min.X && bounds.Max.Z > bounds.Min.Z && bounds.Max.Y >= bounds.Min.Y
}

func candidateDimensions(bounds Box) (int, int, bool) {
	width := bounds.Max.X - bounds.Min.X
	depth := bounds.Max.Z - bounds.Min.Z
	if width <= 0 || depth <= 0 {
		return 0, 0, false
	}
	nx := math.Ceil(width / ScatterStep)
	nz := math.Ceil(depth / ScatterStep)
	if nx < 1 || nz < 1 || nx > float64(IndexStride) || nz > float64(IndexStride) || nx*nz > float64(IndexStride) {
		return 0, 0, false
	}
	return int(nx), int(nz), true
}

func validMask(mask Mask) bool {
	if mask.W <= 0 || mask.H <= 0 {
		return false
	}
	maxInt := int(^uint(0) >> 1)
	if mask.W > maxInt/mask.H {
		return false
	}
	return len(mask.Values) == mask.W*mask.H
}

func cloneMask(mask Mask) *Mask {
	values := append([]float64(nil), mask.Values...)
	return &Mask{W: mask.W, H: mask.H, Values: values}
}

func cloneMaskPtr(mask *Mask) *Mask {
	if mask == nil {
		return nil
	}
	return cloneMask(*mask)
}

func cloneInstances(instances []Instance) []Instance {
	if instances == nil {
		return nil
	}
	return append([]Instance(nil), instances...)
}

func sampleMask(mask *Mask, bounds Box, x, z float64) float64 {
	if mask == nil || mask.W <= 0 || mask.H <= 0 {
		return 0
	}
	u := (x - bounds.Min.X) / (bounds.Max.X - bounds.Min.X)
	v := (z - bounds.Min.Z) / (bounds.Max.Z - bounds.Min.Z)
	u = clamp01(u)
	v = clamp01(v)

	fx := u * float64(mask.W-1)
	fy := v * float64(mask.H-1)
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	if x0 >= mask.W-1 {
		x0 = mask.W - 1
	}
	if y0 >= mask.H-1 {
		y0 = mask.H - 1
	}
	x1 := x0 + 1
	if x1 >= mask.W {
		x1 = mask.W - 1
	}
	y1 := y0 + 1
	if y1 >= mask.H {
		y1 = mask.H - 1
	}

	tx := fx - float64(x0)
	ty := fy - float64(y0)
	a := mask.Values[y0*mask.W+x0]
	b := mask.Values[y0*mask.W+x1]
	c := mask.Values[y1*mask.W+x0]
	d := mask.Values[y1*mask.W+x1]
	top := a + (b-a)*tx
	bottom := c + (d-c)*tx
	return top + (bottom-top)*ty
}

func clamp01(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func insideFrustum(pos Vec3, frustum Frustum) bool {
	return pos.X >= frustum.Min.X && pos.X < frustum.Max.X &&
		pos.Y >= frustum.Min.Y && pos.Y < frustum.Max.Y &&
		pos.Z >= frustum.Min.Z && pos.Z < frustum.Max.Z
}

func rawLOD(bands []float64, dist float64) int {
	level := 0
	for _, band := range bands {
		if dist < band {
			break
		}
		level++
	}
	return level
}

func validateBands(bands []float64) error {
	previous := math.Inf(-1)
	for _, band := range bands {
		if math.IsNaN(band) || math.IsInf(band, 0) || band < 0 || band <= previous {
			return ErrInvalidBands
		}
		previous = band
	}
	return nil
}

func hashCandidate(chunkID string, seed uint64, ordinal int, stage uint64) uint64 {
	h := uint64(14695981039346656037)
	const prime = uint64(1099511628211)
	for i := 0; i < len(chunkID); i++ {
		h ^= uint64(chunkID[i])
		h *= prime
	}

	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], seed)
	for _, value := range buf {
		h ^= uint64(value)
		h *= prime
	}
	binary.LittleEndian.PutUint64(buf[:], uint64(ordinal))
	for _, value := range buf {
		h ^= uint64(value)
		h *= prime
	}
	binary.LittleEndian.PutUint64(buf[:], stage)
	for _, value := range buf {
		h ^= uint64(value)
		h *= prime
	}
	return mix64(h)
}

func mix64(value uint64) uint64 {
	value += 0x9e3779b97f4a7c15
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

func hashUnit(value uint64) float64 {
	return float64(value>>11) * (1.0 / 9007199254740992.0)
}

func validInstanceList(chunkID string, segment int, instances []Instance) bool {
	previous := -1
	for _, instance := range instances {
		if instance.ChunkID != chunkID || instance.Index <= previous {
			return false
		}
		ordinal := instance.Index - segment*IndexStride
		if ordinal < 0 || ordinal >= IndexStride {
			return false
		}
		previous = instance.Index
	}
	return true
}
