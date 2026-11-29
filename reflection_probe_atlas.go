package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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
	ErrNoSampleFrame    = errors.New("no sample frame is active")
)

const (
	BlockSize      = 32
	PageBlocks     = 64
	MaxBlendProbes = 4

	pageSide        = 8
	defaultPages    = 1
	defaultProbes   = 4096
	defaultCaptures = 4
	defaultRadius   = 1.0
	snapshotVersion = 1
)

type Vec3 struct {
	X float64
	Y float64
	Z float64
}

type Box struct {
	Min Vec3
	Max Vec3
}

type Image struct {
	Width  int
	Height int
	Pixels []byte
}

type Weight struct {
	ID     string
	Weight float64
}

type CaptureJob struct {
	ProbeID    string
	Res        int
	Priority   int
	RequestSeq int
}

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

type pageState struct {
	occupied [PageBlocks]bool
}

type probeState struct {
	ID             string
	Box            Box
	RequestedRes   int
	Res            int
	Blocks         int
	Captured       bool
	Captures       int
	Priority       int
	Requested      bool
	Resident       bool
	Page           int
	X              int
	Y              int
	Side           int
	AllocSeq       uint64
	Pending        bool
	RequestSeq     int
	BoxRev         uint64
	Order          uint64
	CapturedAt     time.Time
	LastCapturedAt time.Time
}

type captureRequest struct {
	ID       string
	Seq      int
	Priority int
	Res      int
}

type inflightCapture struct {
	ID        string
	Seq       int
	Priority  int
	Res       int
	AllocSeq  uint64
	BoxRev    uint64
	StartedAt time.Time
}

type reclaimRecord struct {
	Owner    string
	AllocSeq uint64
	Page     int
	X        int
	Y        int
	Side     int
}

type ReflectionProbeAtlas struct {
	mu sync.Mutex

	pageBudget  int
	maxProbes   int
	maxCaptures int
	blendRadius float64

	pages  []pageState
	probes map[string]*probeState
	queue  []captureRequest

	inFlight map[string]*inflightCapture
	pending  []reclaimRecord

	nextSeq      int
	nextAllocSeq uint64
	nextOrder    uint64
	sampleFrames int
}

func NewReflectionProbeAtlas() *ReflectionProbeAtlas {
	a := &ReflectionProbeAtlas{
		pageBudget:   defaultPages,
		maxProbes:    defaultProbes,
		maxCaptures:  defaultCaptures,
		blendRadius:  defaultRadius,
		probes:       make(map[string]*probeState),
		inFlight:     make(map[string]*inflightCapture),
		nextSeq:      1,
		nextAllocSeq: 1,
		nextOrder:    1,
	}
	a.pages = make([]pageState, a.pageBudget)
	return a
}

func (a *ReflectionProbeAtlas) SetPageBudget(pages int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if pages <= 0 {
		return ErrInvalidBudget
	}
	if pages < len(a.pages) {
		for page := pages; page < len(a.pages); page++ {
			for _, occupied := range a.pages[page].occupied {
				if occupied {
					return ErrInvalidBudget
				}
			}
		}
		a.pages = a.pages[:pages]
	} else {
		for len(a.pages) < pages {
			a.pages = append(a.pages, pageState{})
		}
	}
	a.pageBudget = pages
	return nil
}

func (a *ReflectionProbeAtlas) SetMaxProbes(n int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if n <= 0 {
		return ErrInvalidBudget
	}
	if n < len(a.probes) {
		return ErrProbeLimit
	}
	a.maxProbes = n
	return nil
}

func (a *ReflectionProbeAtlas) SetMaxCapturesPerFrame(n int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if n <= 0 {
		return ErrInvalidBudget
	}
	if n < len(a.inFlight) {
		return ErrCaptureLimit
	}
	a.maxCaptures = n
	return nil
}

func (a *ReflectionProbeAtlas) SetBlendRadius(r float64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if math.IsNaN(r) || math.IsInf(r, 0) || r < 0 {
		return ErrInvalidBudget
	}
	a.blendRadius = r
	return nil
}

func (a *ReflectionProbeAtlas) Register(id string, box Box, res int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(id) == "" || !validBox(box) {
		return ErrInvalidProbe
	}
	if !validResolution(res) {
		return ErrInvalidRes
	}
	if _, exists := a.probes[id]; exists {
		return ErrDuplicateProbe
	}
	if len(a.probes) >= a.maxProbes {
		return ErrProbeLimit
	}

	p := &probeState{
		ID:           id,
		Box:          box,
		RequestedRes: res,
		Order:        a.nextOrder,
	}
	a.nextOrder++
	if !a.allocateForProbeLocked(p) {
		return ErrAtlasFull
	}
	a.probes[id] = p
	return nil
}

func (a *ReflectionProbeAtlas) SetBox(id string, box Box) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.probes[id]
	if !ok {
		return ErrProbeNotFound
	}
	if !validBox(box) {
		return ErrInvalidProbe
	}
	if p.Box == box {
		return nil
	}

	p.Box = box
	p.BoxRev++
	p.Captured = false
	if _, ok := a.inFlight[id]; ok {
		delete(a.inFlight, id)
		p.Requested = hasRequest(a.queue, id)
	}
	return nil
}

func (a *ReflectionProbeAtlas) RequestCapture(id string, priority int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.probes[id]
	if !ok {
		return ErrProbeNotFound
	}

	if idx := requestIndex(a.queue, id); idx >= 0 {
		if priority > a.queue[idx].Priority {
			a.queue[idx].Priority = priority
		}
		if priority > p.Priority {
			p.Priority = priority
		}
		p.Requested = true
		return nil
	}
	if job, ok := a.inFlight[id]; ok {
		if priority > job.Priority {
			job.Priority = priority
		}
		if priority > p.Priority {
			p.Priority = priority
		}
		p.Requested = true
		return nil
	}
	if !a.ensureResidencyLocked(p) {
		return ErrAtlasFull
	}

	p.Priority = priority
	p.Requested = true
	p.RequestSeq = a.nextSeq
	a.queue = append(a.queue, captureRequest{
		ID:       id,
		Seq:      a.nextSeq,
		Priority: priority,
		Res:      p.Res,
	})
	a.nextSeq++
	return nil
}

func (a *ReflectionProbeAtlas) CaptureNext(now time.Time) (CaptureJob, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.queue) == 0 {
		return CaptureJob{}, ErrNoCapturePending
	}
	if len(a.inFlight) >= a.maxCaptures {
		return CaptureJob{}, ErrCaptureLimit
	}

	best := 0
	for i := 1; i < len(a.queue); i++ {
		if a.queue[i].Priority > a.queue[best].Priority ||
			(a.queue[i].Priority == a.queue[best].Priority && a.queue[i].Seq < a.queue[best].Seq) {
			best = i
		}
	}
	req := a.queue[best]
	a.queue = append(a.queue[:best], a.queue[best+1:]...)

	p := a.probes[req.ID]
	if p == nil {
		return CaptureJob{}, ErrProbeNotFound
	}
	if !p.Resident || p.Res == 0 {
		p.Requested = false
		return CaptureJob{}, ErrProbeNotFound
	}
	job := CaptureJob{
		ProbeID:    req.ID,
		Res:        p.Res,
		Priority:   req.Priority,
		RequestSeq: req.Seq,
	}
	a.inFlight[req.ID] = &inflightCapture{
		ID:        req.ID,
		Seq:       req.Seq,
		Priority:  req.Priority,
		Res:       p.Res,
		AllocSeq:  p.AllocSeq,
		BoxRev:    p.BoxRev,
		StartedAt: now,
	}
	p.Requested = true
	p.Priority = maxInt(p.Priority, req.Priority)
	return job, nil
}

func (a *ReflectionProbeAtlas) CommitCapture(id string, faces [6]Image) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	job, ok := a.inFlight[id]
	if !ok {
		return ErrNoCapturePending
	}
	p, ok := a.probes[id]
	if !ok {
		delete(a.inFlight, id)
		return ErrProbeNotFound
	}
	if !validCaptureFaces(faces, job.Res) {
		return ErrInvalidCapture
	}
	if p.AllocSeq != job.AllocSeq || p.BoxRev != job.BoxRev || !p.Resident {
		delete(a.inFlight, id)
		p.Requested = hasRequest(a.queue, id)
		return ErrNoCapturePending
	}

	delete(a.inFlight, id)
	p.Captured = true
	p.Captures++
	p.CapturedAt = job.StartedAt
	p.LastCapturedAt = job.StartedAt
	p.Priority = maxInt(p.Priority, job.Priority)
	p.Requested = hasRequest(a.queue, id)
	return nil
}

func (a *ReflectionProbeAtlas) BlendAt(pos Vec3) ([]Weight, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !finite(pos.X) || !finite(pos.Y) || !finite(pos.Z) {
		return nil, ErrNoProbeAtPos
	}

	type candidate struct {
		id       string
		distance float64
	}
	candidates := make([]candidate, 0, MaxBlendProbes)
	for id, p := range a.probes {
		if !p.Captured || !p.Resident {
			continue
		}
		distance := boxDistance(pos, p.Box)
		if distance > a.blendRadius {
			continue
		}
		candidates = append(candidates, candidate{id: id, distance: distance})
	}
	if len(candidates) == 0 {
		return nil, ErrNoProbeAtPos
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].distance == candidates[j].distance {
			return candidates[i].id < candidates[j].id
		}
		return candidates[i].distance < candidates[j].distance
	})
	if len(candidates) > MaxBlendProbes {
		candidates = candidates[:MaxBlendProbes]
	}

	weights := make([]Weight, len(candidates))
	var sum float64
	for i, c := range candidates {
		weight := 1.0 / (1.0 + c.distance)
		weights[i] = Weight{ID: c.id, Weight: weight}
		sum += weight
	}
	for i := range weights {
		weights[i].Weight /= sum
	}
	return weights, nil
}

func (a *ReflectionProbeAtlas) Invalidate(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.probes[id]
	if !ok {
		return ErrProbeNotFound
	}
	p.Captured = false
	delete(a.inFlight, id)
	a.queue = removeRequests(a.queue, id)
	p.Requested = false
	a.queueReclaimLocked(p)
	return nil
}

func (a *ReflectionProbeAtlas) Evict(n int) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	if n <= 0 {
		return 0
	}
	if n > len(a.probes) {
		n = len(a.probes)
	}

	candidates := make([]*probeState, 0, len(a.probes))
	for _, p := range a.probes {
		candidates = append(candidates, p)
	}
	sort.Slice(candidates, func(i, j int) bool {
		ti := candidates[i].LastCapturedAt
		if ti.IsZero() {
			ti = time.Time{}
		}
		tj := candidates[j].LastCapturedAt
		if tj.IsZero() {
			tj = time.Time{}
		}
		if ti.Equal(tj) {
			return candidates[i].Order < candidates[j].Order
		}
		if ti.IsZero() != tj.IsZero() {
			return ti.IsZero()
		}
		return ti.Before(tj)
	})

	removed := 0
	for _, p := range candidates[:n] {
		delete(a.inFlight, p.ID)
		a.queue = removeRequests(a.queue, p.ID)
		a.releaseProbeForEvictionLocked(p)
		delete(a.probes, p.ID)
		removed++
	}
	return removed
}

func (a *ReflectionProbeAtlas) Probe(id string) (Probe, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.probes[id]
	if !ok {
		return Probe{}, false
	}
	return Probe{
		ID:        p.ID,
		Box:       p.Box,
		Res:       p.Res,
		Blocks:    p.Blocks,
		Captured:  p.Captured,
		Captures:  p.Captures,
		Priority:  p.Priority,
		Requested: p.Requested,
	}, true
}

func (a *ReflectionProbeAtlas) PageUse() (used, total int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	for i := range a.pages {
		for _, occupied := range a.pages[i].occupied {
			if occupied {
				used++
			}
		}
	}
	return used, len(a.pages) * PageBlocks
}

func (a *ReflectionProbeAtlas) BeginSampleFrame() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.sampleFrames++
	return nil
}

func (a *ReflectionProbeAtlas) EndSampleFrame() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.sampleFrames == 0 {
		return ErrNoSampleFrame
	}
	a.sampleFrames--
	return nil
}

func (a *ReflectionProbeAtlas) PendingReclaim() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	blocks := 0
	for _, r := range a.pending {
		blocks += r.Side * r.Side
	}
	return blocks
}

func (a *ReflectionProbeAtlas) Reclaim() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.sampleFrames > 0 {
		return 0
	}
	freed := 0
	for _, r := range a.pending {
		a.freeRecordLocked(r)
		freed += r.Side * r.Side
		if p := a.probes[r.Owner]; p != nil && p.AllocSeq == r.AllocSeq && p.Pending {
			p.Resident = false
			p.Res = 0
			p.Blocks = 0
			p.Page = 0
			p.X = 0
			p.Y = 0
			p.Side = 0
			p.Pending = false
		}
	}
	a.pending = a.pending[:0]
	return freed
}

type snapshotPayload struct {
	Version      int               `json:"version"`
	PageBudget   int               `json:"page_budget"`
	MaxProbes    int               `json:"max_probes"`
	MaxCaptures  int               `json:"max_captures"`
	BlendRadius  float64           `json:"blend_radius"`
	Pages        []snapshotPage    `json:"pages"`
	Probes       []snapshotProbe   `json:"probes"`
	Queue        []snapshotRequest `json:"queue"`
	InFlight     []snapshotFlight  `json:"in_flight"`
	Pending      []snapshotReclaim `json:"pending"`
	NextSeq      int               `json:"next_seq"`
	NextAllocSeq uint64            `json:"next_alloc_seq"`
	NextOrder    uint64            `json:"next_order"`
	SampleFrames int               `json:"sample_frames"`
}

type snapshotPage struct {
	Occupied []bool `json:"occupied"`
}

type snapshotProbe struct {
	ID             string    `json:"id"`
	Box            Box       `json:"box"`
	RequestedRes   int       `json:"requested_res"`
	Res            int       `json:"res"`
	Blocks         int       `json:"blocks"`
	Captured       bool      `json:"captured"`
	Captures       int       `json:"captures"`
	Priority       int       `json:"priority"`
	Requested      bool      `json:"requested"`
	Resident       bool      `json:"resident"`
	Page           int       `json:"page"`
	X              int       `json:"x"`
	Y              int       `json:"y"`
	Side           int       `json:"side"`
	AllocSeq       uint64    `json:"alloc_seq"`
	Pending        bool      `json:"pending"`
	RequestSeq     int       `json:"request_seq"`
	BoxRev         uint64    `json:"box_rev"`
	Order          uint64    `json:"order"`
	CapturedAt     time.Time `json:"captured_at"`
	LastCapturedAt time.Time `json:"last_captured_at"`
}

type snapshotRequest struct {
	ID       string `json:"id"`
	Seq      int    `json:"seq"`
	Priority int    `json:"priority"`
	Res      int    `json:"res"`
}

type snapshotFlight struct {
	ID        string    `json:"id"`
	Seq       int       `json:"seq"`
	Priority  int       `json:"priority"`
	Res       int       `json:"res"`
	AllocSeq  uint64    `json:"alloc_seq"`
	BoxRev    uint64    `json:"box_rev"`
	StartedAt time.Time `json:"started_at"`
}

type snapshotReclaim struct {
	Owner    string `json:"owner"`
	AllocSeq uint64 `json:"alloc_seq"`
	Page     int    `json:"page"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Side     int    `json:"side"`
}

func (a *ReflectionProbeAtlas) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{
		Version:      snapshotVersion,
		PageBudget:   a.pageBudget,
		MaxProbes:    a.maxProbes,
		MaxCaptures:  a.maxCaptures,
		BlendRadius:  a.blendRadius,
		NextSeq:      a.nextSeq,
		NextAllocSeq: a.nextAllocSeq,
		NextOrder:    a.nextOrder,
		SampleFrames: a.sampleFrames,
	}
	payload.Pages = make([]snapshotPage, len(a.pages))
	for i := range a.pages {
		payload.Pages[i].Occupied = make([]bool, PageBlocks)
		copy(payload.Pages[i].Occupied, a.pages[i].occupied[:])
	}

	ids := make([]string, 0, len(a.probes))
	for id := range a.probes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	payload.Probes = make([]snapshotProbe, 0, len(ids))
	for _, id := range ids {
		p := a.probes[id]
		payload.Probes = append(payload.Probes, snapshotProbe{
			ID:             p.ID,
			Box:            p.Box,
			RequestedRes:   p.RequestedRes,
			Res:            p.Res,
			Blocks:         p.Blocks,
			Captured:       p.Captured,
			Captures:       p.Captures,
			Priority:       p.Priority,
			Requested:      p.Requested,
			Resident:       p.Resident,
			Page:           p.Page,
			X:              p.X,
			Y:              p.Y,
			Side:           p.Side,
			AllocSeq:       p.AllocSeq,
			Pending:        p.Pending,
			RequestSeq:     p.RequestSeq,
			BoxRev:         p.BoxRev,
			Order:          p.Order,
			CapturedAt:     p.CapturedAt,
			LastCapturedAt: p.LastCapturedAt,
		})
	}

	payload.Queue = make([]snapshotRequest, len(a.queue))
	for i, req := range a.queue {
		payload.Queue[i] = snapshotRequest{ID: req.ID, Seq: req.Seq, Priority: req.Priority, Res: req.Res}
	}
	flightIDs := make([]string, 0, len(a.inFlight))
	for id := range a.inFlight {
		flightIDs = append(flightIDs, id)
	}
	sort.Strings(flightIDs)
	payload.InFlight = make([]snapshotFlight, 0, len(flightIDs))
	for _, id := range flightIDs {
		job := a.inFlight[id]
		payload.InFlight = append(payload.InFlight, snapshotFlight{
			ID: job.ID, Seq: job.Seq, Priority: job.Priority, Res: job.Res,
			AllocSeq: job.AllocSeq, BoxRev: job.BoxRev, StartedAt: job.StartedAt,
		})
	}
	payload.Pending = make([]snapshotReclaim, len(a.pending))
	for i, r := range a.pending {
		payload.Pending[i] = snapshotReclaim{
			Owner: r.Owner, AllocSeq: r.AllocSeq, Page: r.Page, X: r.X, Y: r.Y, Side: r.Side,
		}
	}
	return json.Marshal(payload)
}

func (a *ReflectionProbeAtlas) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}

	restored, err := stateFromSnapshot(payload)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pageBudget = restored.pageBudget
	a.maxProbes = restored.maxProbes
	a.maxCaptures = restored.maxCaptures
	a.blendRadius = restored.blendRadius
	a.pages = restored.pages
	a.probes = restored.probes
	a.queue = restored.queue
	a.inFlight = restored.inFlight
	a.pending = restored.pending
	a.nextSeq = restored.nextSeq
	a.nextAllocSeq = restored.nextAllocSeq
	a.nextOrder = restored.nextOrder
	a.sampleFrames = restored.sampleFrames
	return nil
}

func stateFromSnapshot(payload snapshotPayload) (*ReflectionProbeAtlas, error) {
	if payload.Version != snapshotVersion || payload.PageBudget <= 0 ||
		payload.MaxProbes <= 0 || payload.MaxCaptures <= 0 ||
		payload.BlendRadius < 0 || math.IsNaN(payload.BlendRadius) || math.IsInf(payload.BlendRadius, 0) ||
		payload.SampleFrames < 0 || payload.NextSeq <= 0 || payload.NextAllocSeq == 0 || payload.NextOrder == 0 {
		return nil, ErrBadSnapshot
	}
	if len(payload.Pages) != payload.PageBudget || len(payload.Probes) > payload.MaxProbes ||
		len(payload.InFlight) > payload.MaxCaptures {
		return nil, ErrBadSnapshot
	}

	a := &ReflectionProbeAtlas{
		pageBudget:   payload.PageBudget,
		maxProbes:    payload.MaxProbes,
		maxCaptures:  payload.MaxCaptures,
		blendRadius:  payload.BlendRadius,
		pages:        make([]pageState, payload.PageBudget),
		probes:       make(map[string]*probeState, len(payload.Probes)),
		inFlight:     make(map[string]*inflightCapture, len(payload.InFlight)),
		nextSeq:      payload.NextSeq,
		nextAllocSeq: payload.NextAllocSeq,
		nextOrder:    payload.NextOrder,
		sampleFrames: payload.SampleFrames,
	}

	for i, sp := range payload.Pages {
		if len(sp.Occupied) != PageBlocks {
			return nil, ErrBadSnapshot
		}
		for j, occupied := range sp.Occupied {
			a.pages[i].occupied[j] = occupied
		}
	}

	activeOwner := make([]string, payload.PageBudget*PageBlocks)
	activeAlloc := make([]uint64, payload.PageBudget*PageBlocks)
	covered := make([]bool, payload.PageBudget*PageBlocks)
	for _, sp := range payload.Probes {
		if strings.TrimSpace(sp.ID) == "" || !validBox(sp.Box) || !validResolution(sp.RequestedRes) {
			return nil, ErrBadSnapshot
		}
		if _, exists := a.probes[sp.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if sp.Order == 0 || sp.Order >= payload.NextOrder {
			return nil, ErrBadSnapshot
		}
		p := &probeState{
			ID:             sp.ID,
			Box:            sp.Box,
			RequestedRes:   sp.RequestedRes,
			Res:            sp.Res,
			Blocks:         sp.Blocks,
			Captured:       sp.Captured,
			Captures:       sp.Captures,
			Priority:       sp.Priority,
			Requested:      sp.Requested,
			Resident:       sp.Resident,
			Page:           sp.Page,
			X:              sp.X,
			Y:              sp.Y,
			Side:           sp.Side,
			AllocSeq:       sp.AllocSeq,
			Pending:        sp.Pending,
			RequestSeq:     sp.RequestSeq,
			BoxRev:         sp.BoxRev,
			Order:          sp.Order,
			CapturedAt:     sp.CapturedAt,
			LastCapturedAt: sp.LastCapturedAt,
		}
		if p.Captures < 0 || (p.Captured && !p.Resident) || (p.Pending && p.Captured) {
			return nil, ErrBadSnapshot
		}
		if p.Resident {
			if !validResolution(p.Res) {
				return nil, ErrBadSnapshot
			}
			side := p.Res / BlockSize
			if p.Side != side || p.Blocks != side*side || p.AllocSeq == 0 || p.AllocSeq >= payload.NextAllocSeq {
				return nil, ErrBadSnapshot
			}
			start, ok := squareStart(p.Page, p.X, p.Y, side, len(a.pages))
			if !ok {
				return nil, ErrBadSnapshot
			}
			for _, idx := range squareIndexes(start, side) {
				if activeOwner[idx] != "" {
					return nil, ErrBadSnapshot
				}
				if !a.pages[idx/PageBlocks].occupied[idx%PageBlocks] {
					return nil, ErrBadSnapshot
				}
				activeOwner[idx] = p.ID
				activeAlloc[idx] = p.AllocSeq
				covered[idx] = true
			}
		} else if p.Res != 0 || p.Blocks != 0 || p.Side != 0 || p.Page != 0 || p.X != 0 || p.Y != 0 || p.Pending {
			return nil, ErrBadSnapshot
		}
		a.probes[p.ID] = p
	}

	pendingSeen := make([]bool, len(covered))
	for _, r := range payload.Pending {
		if !validResolution(r.Side*BlockSize) || r.AllocSeq == 0 || r.AllocSeq >= payload.NextAllocSeq {
			return nil, ErrBadSnapshot
		}
		start, ok := squareStart(r.Page, r.X, r.Y, r.Side, len(a.pages))
		if !ok {
			return nil, ErrBadSnapshot
		}
		for _, idx := range squareIndexes(start, r.Side) {
			if !a.pages[idx/PageBlocks].occupied[idx%PageBlocks] || pendingSeen[idx] {
				return nil, ErrBadSnapshot
			}
			if activeOwner[idx] != "" && (activeOwner[idx] != r.Owner || activeAlloc[idx] != r.AllocSeq) {
				return nil, ErrBadSnapshot
			}
			pendingSeen[idx] = true
			covered[idx] = true
		}
		a.pending = append(a.pending, reclaimRecord{
			Owner: r.Owner, AllocSeq: r.AllocSeq, Page: r.Page, X: r.X, Y: r.Y, Side: r.Side,
		})
	}
	for bound, occupied := range a.pages {
		for idx := 0; idx < PageBlocks; idx++ {
			flat := bound*PageBlocks + idx
			if occupied.occupied[idx] != covered[flat] {
				return nil, ErrBadSnapshot
			}
		}
	}
	for _, p := range a.probes {
		if p.Pending {
			found := false
			for _, r := range a.pending {
				if r.Owner == p.ID && r.AllocSeq == p.AllocSeq && r.Page == p.Page && r.X == p.X && r.Y == p.Y {
					found = true
					break
				}
			}
			if !found {
				return nil, ErrBadSnapshot
			}
		}
	}
	for _, r := range a.pending {
		if p := a.probes[r.Owner]; p != nil && p.AllocSeq == r.AllocSeq && p.Pending != true {
			return nil, ErrBadSnapshot
		}
	}

	queueSeen := make(map[string]bool, len(payload.Queue))
	maxSeq := 0
	for _, req := range payload.Queue {
		p := a.probes[req.ID]
		if p == nil || !p.Resident || queueSeen[req.ID] || req.Seq <= 0 || req.Res != p.Res {
			return nil, ErrBadSnapshot
		}
		if _, busy := a.inFlight[req.ID]; busy {
			return nil, ErrBadSnapshot
		}
		queueSeen[req.ID] = true
		if req.Seq > maxSeq {
			maxSeq = req.Seq
		}
		a.queue = append(a.queue, captureRequest{ID: req.ID, Seq: req.Seq, Priority: req.Priority, Res: req.Res})
	}
	for _, sf := range payload.InFlight {
		p := a.probes[sf.ID]
		if p == nil || !p.Resident || sf.Seq <= 0 || sf.Res != p.Res ||
			sf.AllocSeq != p.AllocSeq || sf.BoxRev != p.BoxRev {
			return nil, ErrBadSnapshot
		}
		if _, exists := a.inFlight[sf.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if queueSeen[sf.ID] {
			return nil, ErrBadSnapshot
		}
		if sf.Seq > maxSeq {
			maxSeq = sf.Seq
		}
		a.inFlight[sf.ID] = &inflightCapture{
			ID: sf.ID, Seq: sf.Seq, Priority: sf.Priority, Res: sf.Res,
			AllocSeq: sf.AllocSeq, BoxRev: sf.BoxRev, StartedAt: sf.StartedAt,
		}
	}
	if payload.NextSeq <= maxSeq {
		return nil, ErrBadSnapshot
	}
	for _, p := range a.probes {
		requested := queueSeen[p.ID]
		if _, busy := a.inFlight[p.ID]; busy {
			requested = true
		}
		if p.Requested != requested {
			return nil, ErrBadSnapshot
		}
	}
	return a, nil
}

func (a *ReflectionProbeAtlas) allocateForProbeLocked(p *probeState) bool {
	res, page, x, y, ok := a.allocateRequestedLocked(p.RequestedRes)
	if !ok {
		return false
	}
	side := res / BlockSize
	a.nextAllocSeq++
	p.Res = res
	p.Blocks = side * side
	p.Page = page
	p.X = x
	p.Y = y
	p.Side = side
	p.AllocSeq = a.nextAllocSeq - 1
	p.Resident = true
	p.Pending = false
	return true
}

func (a *ReflectionProbeAtlas) allocateRequestedLocked(requested int) (int, int, int, int, bool) {
	var choices []int
	switch requested {
	case 32:
		choices = []int{32}
	case 64:
		choices = []int{64, 32}
	case 128:
		choices = []int{128, 64, 32}
	case 256:
		choices = []int{256, 128, 64, 32}
	default:
		return 0, 0, 0, 0, false
	}

	for _, res := range choices {
		side := res / BlockSize
		for page := range a.pages {
			for y := 0; y+side <= pageSide; y++ {
				for x := 0; x+side <= pageSide; x++ {
					if !a.areaFreeLocked(page, x, y, side) {
						continue
					}
					a.markAreaLocked(page, x, y, side, true)
					return res, page, x, y, true
				}
			}
		}
	}
	return 0, 0, 0, 0, false
}

func (a *ReflectionProbeAtlas) areaFreeLocked(page, x, y, side int) bool {
	if page < 0 || page >= len(a.pages) {
		return false
	}
	for yy := y; yy < y+side; yy++ {
		for xx := x; xx < x+side; xx++ {
			if a.pages[page].occupied[yy*pageSide+xx] {
				return false
			}
		}
	}
	return true
}

func (a *ReflectionProbeAtlas) markAreaLocked(page, x, y, side int, occupied bool) {
	for yy := y; yy < y+side; yy++ {
		for xx := x; xx < x+side; xx++ {
			a.pages[page].occupied[yy*pageSide+xx] = occupied
		}
	}
}

func (a *ReflectionProbeAtlas) ensureResidencyLocked(p *probeState) bool {
	if p.Resident && p.Pending {
		if a.sampleFrames == 0 {
			a.cancelCurrentPendingLocked(p)
			return true
		}
		return a.allocateForProbeLocked(p)
	}
	if p.Resident {
		return true
	}
	return a.allocateForProbeLocked(p)
}

func (a *ReflectionProbeAtlas) cancelCurrentPendingLocked(p *probeState) {
	if !p.Pending {
		return
	}
	kept := a.pending[:0]
	for _, r := range a.pending {
		if r.Owner == p.ID && r.AllocSeq == p.AllocSeq && r.Page == p.Page && r.X == p.X && r.Y == p.Y {
			continue
		}
		kept = append(kept, r)
	}
	a.pending = kept
	p.Pending = false
}

func (a *ReflectionProbeAtlas) queueReclaimLocked(p *probeState) {
	if !p.Resident || p.Pending {
		return
	}
	p.Pending = true
	a.pending = append(a.pending, reclaimRecord{
		Owner: p.ID, AllocSeq: p.AllocSeq, Page: p.Page, X: p.X, Y: p.Y, Side: p.Side,
	})
}

func (a *ReflectionProbeAtlas) freeRecordLocked(r reclaimRecord) {
	if r.Page < 0 || r.Page >= len(a.pages) || r.Side <= 0 {
		return
	}
	start, ok := squareStart(r.Page, r.X, r.Y, r.Side, len(a.pages))
	if !ok {
		return
	}
	for _, idx := range squareIndexes(start, r.Side) {
		a.pages[idx/PageBlocks].occupied[idx%PageBlocks] = false
	}
}

func (a *ReflectionProbeAtlas) releaseProbeForEvictionLocked(p *probeState) {
	if p.Resident && !p.Pending {
		if a.sampleFrames == 0 {
			a.freeRecordLocked(reclaimRecord{Page: p.Page, X: p.X, Y: p.Y, Side: p.Side})
			p.Resident = false
			p.Res = 0
			p.Blocks = 0
		} else {
			p.Pending = true
			a.pending = append(a.pending, reclaimRecord{
				Owner: p.ID, AllocSeq: p.AllocSeq, Page: p.Page, X: p.X, Y: p.Y, Side: p.Side,
			})
		}
	}
	if a.sampleFrames == 0 {
		kept := a.pending[:0]
		for _, r := range a.pending {
			if r.Owner == p.ID {
				a.freeRecordLocked(r)
				continue
			}
			kept = append(kept, r)
		}
		a.pending = kept
	}
}

func requestIndex(queue []captureRequest, id string) int {
	for i, req := range queue {
		if req.ID == id {
			return i
		}
	}
	return -1
}

func hasRequest(queue []captureRequest, id string) bool {
	return requestIndex(queue, id) >= 0
}

func removeRequests(queue []captureRequest, id string) []captureRequest {
	kept := queue[:0]
	for _, req := range queue {
		if req.ID != id {
			kept = append(kept, req)
		}
	}
	return kept
}

func validResolution(res int) bool {
	return res == 32 || res == 64 || res == 128 || res == 256
}

func validBox(box Box) bool {
	if !finite(box.Min.X) || !finite(box.Min.Y) || !finite(box.Min.Z) ||
		!finite(box.Max.X) || !finite(box.Max.Y) || !finite(box.Max.Z) {
		return false
	}
	return box.Min.X <= box.Max.X && box.Min.Y <= box.Max.Y && box.Min.Z <= box.Max.Z
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func validCaptureFaces(faces [6]Image, res int) bool {
	for _, face := range faces {
		if face.Width != res || face.Height != res || len(face.Pixels) == 0 {
			return false
		}
	}
	return true
}

func boxDistance(pos Vec3, box Box) float64 {
	dx := 0.0
	if pos.X < box.Min.X {
		dx = box.Min.X - pos.X
	} else if pos.X > box.Max.X {
		dx = pos.X - box.Max.X
	}
	dy := 0.0
	if pos.Y < box.Min.Y {
		dy = box.Min.Y - pos.Y
	} else if pos.Y > box.Max.Y {
		dy = pos.Y - box.Max.Y
	}
	dz := 0.0
	if pos.Z < box.Min.Z {
		dz = box.Min.Z - pos.Z
	} else if pos.Z > box.Max.Z {
		dz = pos.Z - box.Max.Z
	}
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func squareStart(page, x, y, side, pageCount int) (int, bool) {
	if page < 0 || page >= pageCount || side <= 0 || x < 0 || y < 0 ||
		x+side > pageSide || y+side > pageSide {
		return 0, false
	}
	return page*PageBlocks + y*pageSide + x, true
}

func squareIndexes(start, side int) []int {
	indexes := make([]int, 0, side*side)
	basePage := start / PageBlocks
	baseInPage := start % PageBlocks
	baseY := baseInPage / pageSide
	baseX := baseInPage % pageSide
	for yy := 0; yy < side; yy++ {
		for xx := 0; xx < side; xx++ {
			indexes = append(indexes, (basePage*PageBlocks)+(baseY+yy)*pageSide+(baseX+xx))
		}
	}
	return indexes
}
