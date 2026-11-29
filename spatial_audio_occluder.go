package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidListener  = errors.New("invalid listener")
	ErrInvalidSource    = errors.New("invalid source")
	ErrSourceExists     = errors.New("source already registered")
	ErrSourceLimit      = errors.New("source limit reached")
	ErrUnknownSource    = errors.New("unknown source")
	ErrInvalidOccluder  = errors.New("invalid occluder")
	ErrOccluderExists   = errors.New("occluder already registered")
	ErrOccluderLimit    = errors.New("occluder limit reached")
	ErrUnknownMaterial  = errors.New("unknown material")
	ErrInvalidMaterial  = errors.New("invalid material")
	ErrMaterialLimit    = errors.New("material limit reached")
	ErrInvalidBudget    = errors.New("invalid ray budget")
	ErrInvalidIDs       = errors.New("invalid source id list")
	ErrInvalidSmoothing = errors.New("invalid smoothing factor")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	MaxSources    = 32
	MaxOccluders  = 16
	MaxMaterials  = 8
	MaxRayBudget  = 64
	FullCutoffHz  = 20000.0
	FloorCutoffHz = 500.0

	defaultRayBudget = MaxRayBudget
	defaultSmoothing = 0.5
	teleportDistance = 10.0
	maxStaleFrames   = 2
	snapshotVersion  = 1
)

// Vec3 is a point or direction in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Box is an axis aligned occluder volume.
type Box struct {
	Min Vec3
	Max Vec3
}

// Material controls how strongly a hit occluder attenuates sound.
type Material struct {
	ID           string
	Attenuation  float64
	RefThickness float64
}

// Occlusion is the smoothed occlusion result for one source.
type Occlusion struct {
	SourceID    string
	Attenuation float64
	CutoffHz    float64
	Volume      float64
	Stale       bool
	Frame       int64
}

type sourceState struct {
	id          string
	pos         Vec3
	radius      float64
	smoothed    float64
	primed      bool
	last        Occlusion
	lastFrame   int64
	staleFrames int
	snapNext    bool
}

type occluderState struct {
	id         string
	box        Box
	materialID string
}

// SpatialAudioOccluder computes listener to source occlusion with a ray budget.
type SpatialAudioOccluder struct {
	mu sync.Mutex

	listener   Vec3
	forward    Vec3
	sources    map[string]*sourceState
	order      []string
	occluders  []occluderState
	materials  map[string]Material
	budget     int
	alpha      float64
	frame      int64
	listenerOK bool
}

func NewSpatialAudioOccluder() *SpatialAudioOccluder {
	return &SpatialAudioOccluder{
		sources:   make(map[string]*sourceState),
		materials: make(map[string]Material),
		budget:    defaultRayBudget,
		alpha:     defaultSmoothing,
	}
}

func (o *SpatialAudioOccluder) ensureMapsLocked() {
	if o.sources == nil {
		o.sources = make(map[string]*sourceState)
	}
	if o.materials == nil {
		o.materials = make(map[string]Material)
	}
	if o.budget == 0 {
		o.budget = defaultRayBudget
	}
	if o.alpha <= 0 || o.alpha > 1 || math.IsNaN(o.alpha) {
		o.alpha = defaultSmoothing
	}
}

func (o *SpatialAudioOccluder) SetListener(pos Vec3, forward Vec3) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !finiteVec(pos) || !finiteVec(forward) || vecIsZero(forward) {
		return ErrInvalidListener
	}
	o.listener = pos
	o.forward = forward
	o.listenerOK = true
	return nil
}

func (o *SpatialAudioOccluder) AddSource(id string, pos Vec3, radius float64) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	if strings.TrimSpace(id) == "" || !finiteVec(pos) || !finitePositive(radius) {
		return ErrInvalidSource
	}
	if _, exists := o.sources[id]; exists {
		return ErrSourceExists
	}
	if len(o.sources) >= MaxSources {
		return ErrSourceLimit
	}

	o.sources[id] = &sourceState{id: id, pos: pos, radius: radius}
	o.order = append(o.order, id)
	return nil
}

func (o *SpatialAudioOccluder) MoveSource(id string, pos Vec3) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	src, ok := o.sources[id]
	if !ok {
		return ErrUnknownSource
	}
	if !finiteVec(pos) {
		return ErrInvalidSource
	}
	if math.Sqrt(vecDistanceSquared(src.pos, pos)) > teleportDistance {
		src.smoothed = 0
		src.primed = false
		src.snapNext = true
	}
	src.pos = pos
	return nil
}

func (o *SpatialAudioOccluder) SetMaterial(id string, m Material) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	if strings.TrimSpace(id) == "" || !validMaterial(m) {
		return ErrInvalidMaterial
	}
	if _, exists := o.materials[id]; !exists && len(o.materials) >= MaxMaterials {
		return ErrMaterialLimit
	}
	m.ID = id
	o.materials[id] = m
	return nil
}

func (o *SpatialAudioOccluder) AddOccluder(id string, box Box, materialID string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	if strings.TrimSpace(id) == "" || !validBox(box) {
		return ErrInvalidOccluder
	}
	for _, existing := range o.occluders {
		if existing.id == id {
			return ErrOccluderExists
		}
	}
	if _, ok := o.materials[materialID]; !ok {
		return ErrUnknownMaterial
	}
	if len(o.occluders) >= MaxOccluders {
		return ErrOccluderLimit
	}

	o.occluders = append(o.occluders, occluderState{id: id, box: box, materialID: materialID})
	return nil
}

func (o *SpatialAudioOccluder) SetRayBudget(n int) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if n < 1 || n > MaxRayBudget {
		return ErrInvalidBudget
	}
	o.budget = n
	return nil
}

func (o *SpatialAudioOccluder) SetSmoothing(alpha float64) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !(alpha > 0) || alpha > 1 {
		return ErrInvalidSmoothing
	}
	o.alpha = alpha
	return nil
}

func (o *SpatialAudioOccluder) Query(sourceID string) (Occlusion, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	if !o.listenerOK {
		return Occlusion{}, ErrInvalidListener
	}
	src, ok := o.sources[sourceID]
	if !ok {
		return Occlusion{}, ErrUnknownSource
	}

	o.frame++
	budgeted := o.budgetedSourcesLocked()
	o.advanceStaleLocked(budgeted)
	return o.evaluateSourceLocked(src, budgeted[src.id]), nil
}

func (o *SpatialAudioOccluder) Batch(ids []string) (map[string]Occlusion, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	if len(ids) == 0 {
		return nil, ErrInvalidIDs
	}
	if !o.listenerOK {
		return nil, ErrInvalidListener
	}

	unique := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := o.sources[id]; !ok {
			return nil, ErrUnknownSource
		}
		unique[id] = struct{}{}
	}

	ordered := make([]string, 0, len(unique))
	for id := range unique {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)

	o.frame++
	budgeted := o.budgetedSourcesLocked()
	o.advanceStaleLocked(budgeted)
	results := make(map[string]Occlusion, len(ordered))
	for _, id := range ordered {
		src := o.sources[id]
		results[id] = o.evaluateSourceLocked(src, budgeted[id])
	}
	return results, nil
}

func (o *SpatialAudioOccluder) Frame() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.frame
}

func (o *SpatialAudioOccluder) Reset() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.sources = make(map[string]*sourceState)
	o.order = nil
	o.occluders = nil
	o.frame = 0
	if o.materials == nil {
		o.materials = make(map[string]Material)
	}
	return nil
}

func (o *SpatialAudioOccluder) Snapshot() ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensureMapsLocked()

	state := snapshotData{
		Listener:   o.listener,
		Forward:    o.forward,
		ListenerOK: o.listenerOK,
		Budget:     o.budget,
		Alpha:      o.alpha,
		Frame:      o.frame,
	}

	state.Sources = make([]snapshotSource, 0, len(o.order))
	for _, id := range o.order {
		src, ok := o.sources[id]
		if !ok {
			continue
		}
		state.Sources = append(state.Sources, snapshotSource{
			ID:          src.id,
			Pos:         src.pos,
			Radius:      src.radius,
			Smoothed:    src.smoothed,
			Primed:      src.primed,
			Last:        src.last,
			LastFrame:   src.lastFrame,
			StaleFrames: src.staleFrames,
			SnapNext:    src.snapNext,
		})
	}

	materialIDs := make([]string, 0, len(o.materials))
	for id := range o.materials {
		materialIDs = append(materialIDs, id)
	}
	sort.Strings(materialIDs)
	state.Materials = make([]Material, 0, len(materialIDs))
	for _, id := range materialIDs {
		state.Materials = append(state.Materials, o.materials[id])
	}

	state.Occluders = make([]snapshotOccluder, 0, len(o.occluders))
	for _, occluder := range o.occluders {
		state.Occluders = append(state.Occluders, snapshotOccluder{
			ID:         occluder.id,
			Box:        occluder.box,
			MaterialID: occluder.materialID,
		})
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

func (o *SpatialAudioOccluder) Restore(data []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotData
	if err := decodeStrict(envelope.Payload, &state); err != nil || !validSnapshot(state) {
		return ErrBadSnapshot
	}

	sources := make(map[string]*sourceState, len(state.Sources))
	order := make([]string, 0, len(state.Sources))
	for _, saved := range state.Sources {
		src := &sourceState{
			id:          saved.ID,
			pos:         saved.Pos,
			radius:      saved.Radius,
			smoothed:    saved.Smoothed,
			primed:      saved.Primed,
			last:        saved.Last,
			lastFrame:   saved.LastFrame,
			staleFrames: saved.StaleFrames,
			snapNext:    saved.SnapNext,
		}
		sources[src.id] = src
		order = append(order, src.id)
	}

	materials := make(map[string]Material, len(state.Materials))
	for _, material := range state.Materials {
		materials[material.ID] = material
	}
	occluders := make([]occluderState, 0, len(state.Occluders))
	for _, saved := range state.Occluders {
		occluders = append(occluders, occluderState{
			id:         saved.ID,
			box:        saved.Box,
			materialID: saved.MaterialID,
		})
	}

	o.listener = state.Listener
	o.forward = state.Forward
	o.listenerOK = state.ListenerOK
	o.sources = sources
	o.order = order
	o.materials = materials
	o.occluders = occluders
	o.budget = state.Budget
	o.alpha = state.Alpha
	o.frame = state.Frame
	return nil
}

func (o *SpatialAudioOccluder) evaluateSourceLocked(src *sourceState, budgeted bool) Occlusion {
	if !budgeted {
		return o.staleResultLocked(src)
	}

	target := o.targetAttenuationLocked(src.pos)
	if src.snapNext {
		src.smoothed = target
		src.primed = true
		src.snapNext = false
	} else if !src.primed {
		src.smoothed = target * o.alpha
		src.primed = true
	} else {
		src.smoothed += (target - src.smoothed) * o.alpha
	}
	src.smoothed = clamp01(src.smoothed)

	occ := occlusionFromAttenuation(src.id, src.smoothed, false, o.frame)
	src.last = occ
	src.lastFrame = o.frame
	src.staleFrames = 0
	return occ
}

func (o *SpatialAudioOccluder) staleResultLocked(src *sourceState) Occlusion {
	if src.staleFrames > maxStaleFrames {
		return occlusionFromAttenuation(src.id, 0, true, o.frame)
	}
	if src.last.SourceID == src.id {
		occ := src.last
		occ.Stale = true
		occ.Frame = o.frame
		return occ
	}
	return occlusionFromAttenuation(src.id, 0, true, o.frame)
}

func (o *SpatialAudioOccluder) advanceStaleLocked(budgeted map[string]bool) {
	for id, src := range o.sources {
		if budgeted[id] {
			continue
		}
		src.staleFrames++
		if src.staleFrames > maxStaleFrames {
			src.smoothed = 0
			src.primed = false
		}
	}
}

func (o *SpatialAudioOccluder) budgetedSourcesLocked() map[string]bool {
	ids := make([]string, 0, len(o.sources))
	for id := range o.sources {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left := vecDistanceSquared(o.listener, o.sources[ids[i]].pos)
		right := vecDistanceSquared(o.listener, o.sources[ids[j]].pos)
		if left == right {
			return ids[i] < ids[j]
		}
		return left < right
	})

	limit := o.budget
	if limit > len(ids) {
		limit = len(ids)
	}
	selected := make(map[string]bool, limit)
	for i := 0; i < limit; i++ {
		selected[ids[i]] = true
	}
	return selected
}

func (o *SpatialAudioOccluder) targetAttenuationLocked(sourcePos Vec3) float64 {
	for _, occluder := range o.occluders {
		if pointInBox(o.listener, occluder.box) {
			return 1
		}
	}

	if vecDistanceSquared(o.listener, sourcePos) == 0 {
		return 0
	}

	strongest := 0.0
	for _, occluder := range o.occluders {
		material, ok := o.materials[occluder.materialID]
		if !ok {
			continue
		}
		thickness, hit := segmentBoxThickness(o.listener, sourcePos, occluder.box)
		if !hit {
			continue
		}
		attenuation := material.Attenuation * thickness / material.RefThickness
		if attenuation > 1 {
			attenuation = 1
		}
		if attenuation > strongest {
			strongest = attenuation
		}
	}
	return clamp01(strongest)
}

func occlusionFromAttenuation(sourceID string, attenuation float64, stale bool, frame int64) Occlusion {
	attenuation = clamp01(attenuation)
	return Occlusion{
		SourceID:    sourceID,
		Attenuation: attenuation,
		CutoffHz:    FullCutoffHz + (FloorCutoffHz-FullCutoffHz)*attenuation,
		Volume:      1 - attenuation,
		Stale:       stale,
		Frame:       frame,
	}
}

func segmentBoxThickness(a, b Vec3, box Box) (float64, bool) {
	d := Vec3{X: b.X - a.X, Y: b.Y - a.Y, Z: b.Z - a.Z}
	near, far := 0.0, 1.0

	if !updateSlab(a.X, d.X, box.Min.X, box.Max.X, &near, &far) ||
		!updateSlab(a.Y, d.Y, box.Min.Y, box.Max.Y, &near, &far) ||
		!updateSlab(a.Z, d.Z, box.Min.Z, box.Max.Z, &near, &far) {
		return 0, false
	}
	if near > far || far <= near {
		return 0, false
	}

	length := math.Sqrt(vecLengthSquared(d))
	return (far - near) * length, true
}

func updateSlab(origin, direction, minValue, maxValue float64, near, far *float64) bool {
	if direction == 0 {
		return origin >= minValue && origin <= maxValue
	}
	t1 := (minValue - origin) / direction
	t2 := (maxValue - origin) / direction
	if t1 > t2 {
		t1, t2 = t2, t1
	}
	if t1 > *near {
		*near = t1
	}
	if t2 < *far {
		*far = t2
	}
	return *near <= *far
}

func pointInBox(point Vec3, box Box) bool {
	return point.X >= box.Min.X && point.X <= box.Max.X &&
		point.Y >= box.Min.Y && point.Y <= box.Max.Y &&
		point.Z >= box.Min.Z && point.Z <= box.Max.Z
}

func validMaterial(material Material) bool {
	return finite(material.Attenuation) && material.Attenuation >= 0 && material.Attenuation <= 1 &&
		finite(material.RefThickness) && material.RefThickness > 0
}

func validBox(box Box) bool {
	if !finiteVec(box.Min) || !finiteVec(box.Max) {
		return false
	}
	return box.Min.X <= box.Max.X && box.Min.Y <= box.Max.Y && box.Min.Z <= box.Max.Z
}

func finitePositive(value float64) bool {
	return finite(value) && value > 0
}

func finiteVec(value Vec3) bool {
	return finite(value.X) && finite(value.Y) && finite(value.Z)
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func vecLengthSquared(value Vec3) float64 {
	return value.X*value.X + value.Y*value.Y + value.Z*value.Z
}

func vecIsZero(value Vec3) bool {
	return value.X == 0 && value.Y == 0 && value.Z == 0
}

func vecDistanceSquared(a, b Vec3) float64 {
	dx := a.X - b.X
	dy := a.Y - b.Y
	dz := a.Z - b.Z
	return dx*dx + dy*dy + dz*dz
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

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotData struct {
	Listener   Vec3               `json:"listener"`
	Forward    Vec3               `json:"forward"`
	ListenerOK bool               `json:"listener_ok"`
	Sources    []snapshotSource   `json:"sources"`
	Materials  []Material         `json:"materials"`
	Occluders  []snapshotOccluder `json:"occluders"`
	Budget     int                `json:"budget"`
	Alpha      float64            `json:"alpha"`
	Frame      int64              `json:"frame"`
}

type snapshotSource struct {
	ID          string    `json:"id"`
	Pos         Vec3      `json:"pos"`
	Radius      float64   `json:"radius"`
	Smoothed    float64   `json:"smoothed"`
	Primed      bool      `json:"primed"`
	Last        Occlusion `json:"last"`
	LastFrame   int64     `json:"last_frame"`
	StaleFrames int       `json:"stale_frames"`
	SnapNext    bool      `json:"snap_next"`
}

type snapshotOccluder struct {
	ID         string `json:"id"`
	Box        Box    `json:"box"`
	MaterialID string `json:"material_id"`
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing snapshot data")
	}
	return nil
}

func validSnapshot(state snapshotData) bool {
	if !finiteVec(state.Listener) || !finiteVec(state.Forward) || state.Budget < 1 || state.Budget > MaxRayBudget ||
		!(state.Alpha > 0) || state.Alpha > 1 || state.Frame < 0 {
		return false
	}
	if state.ListenerOK && vecIsZero(state.Forward) {
		return false
	}
	if len(state.Sources) > MaxSources || len(state.Materials) > MaxMaterials || len(state.Occluders) > MaxOccluders {
		return false
	}

	materials := make(map[string]struct{}, len(state.Materials))
	for _, material := range state.Materials {
		if strings.TrimSpace(material.ID) == "" || !validMaterial(material) {
			return false
		}
		if _, duplicate := materials[material.ID]; duplicate {
			return false
		}
		materials[material.ID] = struct{}{}
	}

	occluders := make(map[string]struct{}, len(state.Occluders))
	for _, occluder := range state.Occluders {
		if strings.TrimSpace(occluder.ID) == "" || !validBox(occluder.Box) {
			return false
		}
		if _, duplicate := occluders[occluder.ID]; duplicate {
			return false
		}
		if _, ok := materials[occluder.MaterialID]; !ok {
			return false
		}
		occluders[occluder.ID] = struct{}{}
	}

	sources := make(map[string]struct{}, len(state.Sources))
	for _, source := range state.Sources {
		if strings.TrimSpace(source.ID) == "" || !finiteVec(source.Pos) || !finitePositive(source.Radius) ||
			!finite(source.Smoothed) || source.Smoothed < 0 || source.Smoothed > 1 ||
			source.LastFrame < 0 || source.StaleFrames < 0 {
			return false
		}
		if _, duplicate := sources[source.ID]; duplicate {
			return false
		}
		sources[source.ID] = struct{}{}
		if !validSavedOcclusion(source.Last, source.ID) {
			return false
		}
	}
	return true
}

func validSavedOcclusion(occ Occlusion, sourceID string) bool {
	if occ.SourceID == "" {
		return occ.Attenuation == 0 && occ.CutoffHz == 0 && occ.Volume == 0 && occ.Frame == 0
	}
	return occ.SourceID == sourceID && finite(occ.Attenuation) && occ.Attenuation >= 0 && occ.Attenuation <= 1 &&
		finite(occ.CutoffHz) && occ.CutoffHz >= FloorCutoffHz && occ.CutoffHz <= FullCutoffHz &&
		finite(occ.Volume) && occ.Volume >= 0 && occ.Volume <= 1 && occ.Frame >= 0
}
