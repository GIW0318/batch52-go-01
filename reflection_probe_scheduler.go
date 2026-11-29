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

const (
	snapshotSchema = 1

	minProbeResolution = 4
	maxProbeResolution = 4096
	faceCount          = int(FaceCount)
)

type probeState struct {
	desc  ProbeDesc
	order uint64

	version       uint64
	faceVersions  [faceCount]uint64
	faceMipsReady [faceCount]bool

	dirty     [faceCount]bool
	scheduled [faceCount]bool
	committed [faceCount]bool

	steps        int
	mipsComplete bool
}

type slotState struct {
	probeID      string
	released     bool
	releaseFrame uint64
}

// ReflectionProbeScheduler schedules cubemap face captures and mip
// convolution work across probes under one frame budget.
type ReflectionProbeScheduler struct {
	mu sync.Mutex

	maxProbes     int
	facesPerFrame int
	maxSteps      int
	maxUpload     int

	probes map[string]*probeState
	slots  map[int]*slotState

	frame       uint64
	hasPlan     bool
	plan        []CaptureTask
	captures    int
	lastVersion uint64
	nextOrder   uint64
}

// NewReflectionProbeScheduler builds a scheduler with hard per-frame budgets.
func NewReflectionProbeScheduler(maxProbes, facesPerFrame, maxConvolveSteps, maxUploadBytes int) (*ReflectionProbeScheduler, error) {
	if maxProbes <= 0 || facesPerFrame <= 0 || maxConvolveSteps <= 0 || maxUploadBytes <= 0 {
		return nil, ErrInvalidConfig
	}

	return &ReflectionProbeScheduler{
		maxProbes:     maxProbes,
		facesPerFrame: facesPerFrame,
		maxSteps:      maxConvolveSteps,
		maxUpload:     maxUploadBytes,
		probes:        make(map[string]*probeState),
		slots:         make(map[int]*slotState),
		nextOrder:     1,
	}, nil
}

// AddProbe registers one reflection probe.
func (s *ReflectionProbeScheduler) AddProbe(desc ProbeDesc) error {
	desc.ID = normalizeID(desc.ID)
	if !validProbeDesc(desc) {
		return ErrInvalidProbe
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.probes[desc.ID]; ok {
		return ErrProbeExists
	}
	if len(s.probes) >= s.maxProbes {
		return ErrTooManyProbes
	}

	s.probes[desc.ID] = &probeState{
		desc:  desc,
		order: s.nextOrder,
	}
	s.nextOrder++
	return nil
}

// RemoveProbe drops a probe and returns the number of dirty faces discarded.
func (s *ReflectionProbeScheduler) RemoveProbe(id string) (int, error) {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return 0, ErrUnknownProbe
	}

	discarded := 0
	for _, dirty := range p.dirty {
		if dirty {
			discarded++
		}
	}

	s.removeProbeFromPlanLocked(id)
	delete(s.probes, id)
	for _, slot := range s.slots {
		if slot.probeID == id && !slot.released {
			slot.released = true
			slot.releaseFrame = s.frame
		}
	}

	return discarded, nil
}

// MarkDirty marks faces of one probe for recapture.
func (s *ReflectionProbeScheduler) MarkDirty(id string, faces []Face) error {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return ErrUnknownProbe
	}

	for _, face := range faces {
		if !validFace(face) {
			return ErrInvalidFace
		}
	}
	for _, face := range faces {
		p.dirty[int(face)] = true
		p.faceMipsReady[int(face)] = false
	}
	return nil
}

// Schedule builds the deterministic capture plan for one frame.
func (s *ReflectionProbeScheduler) Schedule(camera Vec3, frame uint64) ([]CaptureTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if frame < s.frame {
		return nil, ErrFrameRegression
	}
	if s.hasPlan && frame == s.frame {
		return cloneTasks(s.plan), nil
	}

	s.beginFrameLocked(frame)
	s.reclaimSlotsLocked()

	type candidate struct {
		probe    *probeState
		priority float64
	}
	candidates := make([]candidate, 0, len(s.probes))
	for _, p := range s.probes {
		if !hasDirtyFace(p) {
			continue
		}
		priority := p.desc.Radius - distance(camera, p.desc.Position)
		candidates = append(candidates, candidate{probe: p, priority: priority})
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.priority == b.priority || (math.IsNaN(a.priority) && math.IsNaN(b.priority)) {
			return a.probe.order < b.probe.order
		}
		if math.IsNaN(a.priority) {
			return false
		}
		if math.IsNaN(b.priority) {
			return true
		}
		return a.priority > b.priority
	})

	tasks := make([]CaptureTask, 0, s.facesPerFrame)
	faceBudget := s.facesPerFrame
	uploadBudget := s.maxUpload
	stepBudget := s.maxSteps

	for _, candidate := range candidates {
		if faceBudget == 0 || uploadBudget == 0 {
			break
		}

		p := candidate.probe
		bytes := faceBytes(p.desc.Resolution)
		if bytes <= 0 || bytes > uploadBudget {
			continue
		}

		faces := make([]Face, 0, faceCount)
		remainingUpload := uploadBudget
		for face := 0; face < faceCount && len(faces) < faceBudget; face++ {
			if !p.dirty[face] || p.scheduled[face] {
				continue
			}
			if bytes > remainingUpload {
				break
			}
			faces = append(faces, Face(face))
			remainingUpload -= bytes
		}
		if len(faces) == 0 {
			continue
		}

		steps := stepsForResolution(p.desc.Resolution)
		if steps > stepBudget {
			continue
		}

		for _, face := range faces {
			p.scheduled[int(face)] = true
			tasks = append(tasks, CaptureTask{
				ProbeID:  p.desc.ID,
				Face:     face,
				Priority: candidate.priority,
				Bytes:    bytes,
			})
			faceBudget--
			uploadBudget -= bytes
		}
		p.steps = steps
		p.mipsComplete = steps == stepsForResolution(p.desc.Resolution)
		stepBudget -= steps
	}

	s.plan = tasks
	s.hasPlan = true
	return cloneTasks(tasks), nil
}

// FacesFor returns the faces scheduled for one probe this frame, ascending.
func (s *ReflectionProbeScheduler) FacesFor(id string) []Face {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return nil
	}
	faces := make([]Face, 0, faceCount)
	for face := 0; face < faceCount; face++ {
		if p.scheduled[face] {
			faces = append(faces, Face(face))
		}
	}
	return faces
}

// ConvolveSteps returns the mip steps granted to one probe this frame.
func (s *ReflectionProbeScheduler) ConvolveSteps(id string) int {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return 0
	}
	return p.steps
}

// CommitFace records one finished face capture and returns the probe version.
func (s *ReflectionProbeScheduler) CommitFace(id string, face Face) (uint64, error) {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return 0, ErrUnknownProbe
	}
	if !validFace(face) {
		return 0, ErrInvalidFace
	}
	fi := int(face)
	if !p.scheduled[fi] || p.committed[fi] {
		return 0, ErrNotScheduled
	}

	s.lastVersion++
	version := s.lastVersion
	p.version = version
	p.faceVersions[fi] = version
	p.faceMipsReady[fi] = p.mipsComplete && p.steps >= stepsForResolution(p.desc.Resolution)
	p.dirty[fi] = false
	p.committed[fi] = true
	s.captures++

	return version, nil
}

// Ready reports whether all six faces have a complete mip chain.
func (s *ReflectionProbeScheduler) Ready(id string) bool {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.probes[id]
	if !ok {
		return false
	}
	for face := 0; face < faceCount; face++ {
		if p.dirty[face] || p.faceVersions[face] == 0 || !p.faceMipsReady[face] {
			return false
		}
	}
	return true
}

// AssignSlot binds a probe to one atlas slot.
func (s *ReflectionProbeScheduler) AssignSlot(id string, slot int) error {
	id = normalizeID(id)

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.probes[id]; !ok {
		return ErrUnknownProbe
	}
	if slot < 0 {
		return ErrInvalidSlot
	}

	if current, ok := s.slots[slot]; ok {
		if current.probeID == id {
			current.released = false
			current.releaseFrame = 0
			return nil
		}
		return ErrSlotBusy
	}
	s.slots[slot] = &slotState{probeID: id}
	return nil
}

// ReleaseSlot retires one atlas slot behind the current frame.
func (s *ReflectionProbeScheduler) ReleaseSlot(slot int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if slot < 0 {
		return ErrInvalidSlot
	}
	current, ok := s.slots[slot]
	if !ok || current.released {
		return ErrSlotEmpty
	}
	current.released = true
	current.releaseFrame = s.frame
	return nil
}

// Stats returns probe, face and budget counters.
func (s *ReflectionProbeScheduler) Stats() ProbeStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	stats := ProbeStats{
		Frame:          s.frame,
		Probes:         len(s.probes),
		SlotsUsed:      len(s.slots),
		Captures:       s.captures,
		ScheduledFaces: len(s.plan),
	}
	for _, p := range s.probes {
		for _, dirty := range p.dirty {
			if dirty {
				stats.DirtyFaces++
			}
		}
		stats.ConvolveSteps += p.steps
	}
	for _, task := range s.plan {
		stats.UploadBytes += task.Bytes
	}
	return stats
}

type snapshotProbe struct {
	ID           string            `json:"id"`
	Position     Vec3              `json:"position"`
	Radius       float64           `json:"radius"`
	Resolution   int               `json:"resolution"`
	Order        uint64            `json:"order"`
	Version      uint64            `json:"version"`
	FaceVersions [faceCount]uint64 `json:"face_versions"`
	FaceMips     [faceCount]bool   `json:"face_mips"`
	Dirty        []int             `json:"dirty,omitempty"`
	Scheduled    []int             `json:"scheduled,omitempty"`
	Committed    []int             `json:"committed,omitempty"`
	Steps        int               `json:"steps"`
	MipsComplete bool              `json:"mips_complete"`
}

type snapshotSlot struct {
	Slot         int    `json:"slot"`
	ProbeID      string `json:"probe_id"`
	Released     bool   `json:"released"`
	ReleaseFrame uint64 `json:"release_frame"`
}

type snapshotPayload struct {
	Schema      int             `json:"schema"`
	Frame       uint64          `json:"frame"`
	HasPlan     bool            `json:"has_plan"`
	Plan        []CaptureTask   `json:"plan,omitempty"`
	Captures    int             `json:"captures"`
	LastVersion uint64          `json:"last_version"`
	NextOrder   uint64          `json:"next_order"`
	Probes      []snapshotProbe `json:"probes"`
	Slots       []snapshotSlot  `json:"slots"`
}

// Snapshot serialises probes, versions, dirty faces and slot mapping.
func (s *ReflectionProbeScheduler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload := snapshotPayload{
		Schema:      snapshotSchema,
		Frame:       s.frame,
		HasPlan:     s.hasPlan,
		Plan:        cloneTasks(s.plan),
		Captures:    s.captures,
		LastVersion: s.lastVersion,
		NextOrder:   s.nextOrder,
		Probes:      make([]snapshotProbe, 0, len(s.probes)),
		Slots:       make([]snapshotSlot, 0, len(s.slots)),
	}
	for _, p := range s.probes {
		sp := snapshotProbe{
			ID:           p.desc.ID,
			Position:     p.desc.Position,
			Radius:       p.desc.Radius,
			Resolution:   p.desc.Resolution,
			Order:        p.order,
			Version:      p.version,
			FaceVersions: p.faceVersions,
			FaceMips:     p.faceMipsReady,
			Steps:        p.steps,
			MipsComplete: p.mipsComplete,
		}
		for face := 0; face < faceCount; face++ {
			if p.dirty[face] {
				sp.Dirty = append(sp.Dirty, face)
			}
			if p.scheduled[face] {
				sp.Scheduled = append(sp.Scheduled, face)
			}
			if p.committed[face] {
				sp.Committed = append(sp.Committed, face)
			}
		}
		payload.Probes = append(payload.Probes, sp)
	}
	sort.Slice(payload.Probes, func(i, j int) bool {
		if payload.Probes[i].Order != payload.Probes[j].Order {
			return payload.Probes[i].Order < payload.Probes[j].Order
		}
		return payload.Probes[i].ID < payload.Probes[j].ID
	})
	for slot, current := range s.slots {
		payload.Slots = append(payload.Slots, snapshotSlot{
			Slot:         slot,
			ProbeID:      current.probeID,
			Released:     current.released,
			ReleaseFrame: current.releaseFrame,
		})
	}
	sort.Slice(payload.Slots, func(i, j int) bool {
		return payload.Slots[i].Slot < payload.Slots[j].Slot
	})

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the scheduler state from a snapshot payload.
func (s *ReflectionProbeScheduler) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Schema != snapshotSchema {
		return ErrBadSnapshot
	}
	if payload.Captures < 0 || len(payload.Probes) > s.maxProbes {
		return ErrBadSnapshot
	}

	probes := make(map[string]*probeState, len(payload.Probes))
	orders := make(map[uint64]bool, len(payload.Probes))
	var maxOrder uint64
	var maxVersion = payload.LastVersion
	var maxFaceVersion uint64
	for _, sp := range payload.Probes {
		if sp.ID != normalizeID(sp.ID) || sp.ID == "" {
			return ErrBadSnapshot
		}
		desc := ProbeDesc{
			ID:         sp.ID,
			Position:   sp.Position,
			Radius:     sp.Radius,
			Resolution: sp.Resolution,
		}
		if !validProbeDesc(desc) || orders[sp.Order] {
			return ErrBadSnapshot
		}
		if _, exists := probes[sp.ID]; exists {
			return ErrBadSnapshot
		}

		p := &probeState{
			desc:          desc,
			order:         sp.Order,
			version:       sp.Version,
			faceVersions:  sp.FaceVersions,
			faceMipsReady: sp.FaceMips,
			steps:         sp.Steps,
			mipsComplete:  sp.MipsComplete,
		}
		if p.steps < 0 || p.steps > stepsForResolution(desc.Resolution) {
			return ErrBadSnapshot
		}
		if p.mipsComplete && p.steps < stepsForResolution(desc.Resolution) {
			return ErrBadSnapshot
		}
		if err := setFaceIndexes(p.dirty[:], sp.Dirty); err != nil {
			return ErrBadSnapshot
		}
		if err := setFaceIndexes(p.scheduled[:], sp.Scheduled); err != nil {
			return ErrBadSnapshot
		}
		if err := setFaceIndexes(p.committed[:], sp.Committed); err != nil {
			return ErrBadSnapshot
		}
		for face := 0; face < faceCount; face++ {
			if p.committed[face] && !p.scheduled[face] {
				return ErrBadSnapshot
			}
			if p.faceVersions[face] > maxFaceVersion {
				maxFaceVersion = p.faceVersions[face]
			}
		}
		if p.version > maxVersion {
			maxVersion = p.version
		}
		if sp.Order > maxOrder {
			maxOrder = sp.Order
		}
		orders[sp.Order] = true
		probes[sp.ID] = p
	}

	slots := make(map[int]*slotState, len(payload.Slots))
	for _, ss := range payload.Slots {
		if ss.Slot < 0 || ss.ProbeID != normalizeID(ss.ProbeID) || ss.ProbeID == "" {
			return ErrBadSnapshot
		}
		if _, exists := slots[ss.Slot]; exists {
			return ErrBadSnapshot
		}
		if !ss.Released {
			if _, exists := probes[ss.ProbeID]; !exists {
				return ErrBadSnapshot
			}
		}
		slots[ss.Slot] = &slotState{
			probeID:      ss.ProbeID,
			released:     ss.Released,
			releaseFrame: ss.ReleaseFrame,
		}
	}

	if !payload.HasPlan && len(payload.Plan) != 0 {
		return ErrBadSnapshot
	}
	seenTasks := make(map[string]bool, len(payload.Plan))
	plannedByProbe := make(map[string]int, len(probes))
	totalUpload := 0
	for _, task := range payload.Plan {
		id := normalizeID(task.ProbeID)
		if id != task.ProbeID {
			return ErrBadSnapshot
		}
		p, ok := probes[id]
		if !ok || !validFace(task.Face) {
			return ErrBadSnapshot
		}
		face := int(task.Face)
		key := id + "\x00" + string(rune(face))
		if seenTasks[key] || !p.scheduled[face] {
			return ErrBadSnapshot
		}
		seenTasks[key] = true
		plannedByProbe[id]++
		if task.Bytes != faceBytes(p.desc.Resolution) || task.Bytes <= 0 {
			return ErrBadSnapshot
		}
		totalUpload += task.Bytes
		if totalUpload > s.maxUpload {
			return ErrBadSnapshot
		}
	}
	if len(payload.Plan) > s.facesPerFrame {
		return ErrBadSnapshot
	}

	totalSteps := 0
	for id, p := range probes {
		for face := 0; face < faceCount; face++ {
			if p.scheduled[face] != (plannedByProbe[id] > 0 && taskExists(payload.Plan, id, face)) {
				return ErrBadSnapshot
			}
		}
		if plannedByProbe[id] == 0 && p.steps != 0 {
			return ErrBadSnapshot
		}
		totalSteps += p.steps
		if totalSteps > s.maxSteps {
			return ErrBadSnapshot
		}
	}

	nextOrder := payload.NextOrder
	if nextOrder <= maxOrder {
		nextOrder = maxOrder + 1
	}
	if nextOrder == 0 {
		nextOrder = 1
	}
	if maxFaceVersion > maxVersion {
		maxVersion = maxFaceVersion
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.probes = probes
	s.slots = slots
	s.frame = payload.Frame
	s.hasPlan = payload.HasPlan
	s.plan = cloneTasks(payload.Plan)
	s.captures = payload.Captures
	s.lastVersion = maxVersion
	s.nextOrder = nextOrder
	return nil
}

func (s *ReflectionProbeScheduler) beginFrameLocked(frame uint64) {
	s.frame = frame
	s.hasPlan = false
	s.plan = nil
	for _, p := range s.probes {
		p.scheduled = [faceCount]bool{}
		p.committed = [faceCount]bool{}
		p.steps = 0
		p.mipsComplete = false
	}
}

func (s *ReflectionProbeScheduler) reclaimSlotsLocked() {
	for slot, current := range s.slots {
		if !current.released || s.frame < current.releaseFrame {
			continue
		}
		if s.frame-current.releaseFrame >= 2 {
			delete(s.slots, slot)
		}
	}
}

func (s *ReflectionProbeScheduler) removeProbeFromPlanLocked(id string) {
	if len(s.plan) == 0 {
		return
	}
	kept := s.plan[:0]
	for _, task := range s.plan {
		if task.ProbeID != id {
			kept = append(kept, task)
		}
	}
	s.plan = kept
}

func validProbeDesc(desc ProbeDesc) bool {
	return desc.ID != "" &&
		!math.IsNaN(desc.Radius) &&
		!math.IsInf(desc.Radius, 0) &&
		desc.Radius > 0 &&
		validResolution(desc.Resolution)
}

func validResolution(resolution int) bool {
	if resolution < minProbeResolution || resolution > maxProbeResolution {
		return false
	}
	return resolution&(resolution-1) == 0
}

func validFace(face Face) bool {
	return face >= 0 && face < FaceCount
}

func normalizeID(id string) string {
	return strings.TrimSpace(id)
}

func distance(a, b Vec3) float64 {
	return math.Hypot(math.Hypot(a.X-b.X, a.Y-b.Y), a.Z-b.Z)
}

func faceBytes(resolution int) int {
	if resolution <= 0 || resolution > maxProbeResolution {
		return 0
	}
	return resolution * resolution * 4
}

func stepsForResolution(resolution int) int {
	steps := 0
	for resolution > 1 {
		resolution >>= 1
		steps++
	}
	return steps
}

func hasDirtyFace(p *probeState) bool {
	for _, dirty := range p.dirty {
		if dirty {
			return true
		}
	}
	return false
}

func cloneTasks(tasks []CaptureTask) []CaptureTask {
	if len(tasks) == 0 {
		return []CaptureTask{}
	}
	out := make([]CaptureTask, len(tasks))
	copy(out, tasks)
	return out
}

func setFaceIndexes(dst []bool, indexes []int) error {
	seen := make(map[int]bool, len(indexes))
	for _, index := range indexes {
		if index < 0 || index >= faceCount || seen[index] {
			return ErrBadSnapshot
		}
		seen[index] = true
		dst[index] = true
	}
	return nil
}

func taskExists(tasks []CaptureTask, id string, face int) bool {
	for _, task := range tasks {
		if task.ProbeID == id && int(task.Face) == face {
			return true
		}
	}
	return false
}
