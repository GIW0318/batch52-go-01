package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var (
	ErrInvalidConfig  = errors.New("invalid planner config")
	ErrInvalidField   = errors.New("invalid field")
	ErrInvalidMotion  = errors.New("invalid motion sample")
	ErrDuplicateField = errors.New("field already present in the window")
	ErrNoBlocks       = errors.New("empty block statistics")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	OrderTFF = "tff"
	OrderBFF = "bff"

	ModeWeave     = "weave"
	ModeBob       = "bob"
	ModeReusePrev = "reuse_prev"

	CadenceNone = "none"
	Cadence32   = "3:2"
	Cadence22   = "2:2"
)

const (
	snapshotVersion = 1
	snapshotMagic   = "gsb/batch52-go-game-av-05/deinterlace-field-planner"
)

// PlannerConfig holds the decision thresholds.
type PlannerConfig struct {
	MinFramesForOrder int
	OrderFlipRun      int
	MotionThreshold   float64
	MaxStats          int
	CadenceRun        int
}

// Field is one interlaced field with its block motion samples.
type Field struct {
	FrameID     int
	Top         bool
	TimestampMs int64
	SceneCut    bool
	Repeat      bool
	Blocks      []float64
}

// Cadence describes the detected film cadence.
type Cadence struct {
	Kind       string
	Phase      int
	Repeats    int
	Confidence float64
}

// FieldStats aggregates the planner.
type FieldStats struct {
	Fields     int
	Frames     int
	Repeats    int
	Evicted    int
	Bob        int
	Weave      int
	Reuse      int
	Order      string
	Confidence float64
}

type fieldRecord struct {
	FrameID     int
	Top         bool
	TimestampMs int64
	SceneCut    bool
	Repeat      bool
	Blocks      []float64
	Segment     uint64
}

type frameState struct {
	ID          int
	Top         *fieldRecord
	Bottom      *fieldRecord
	Complete    bool
	Vote        string
	Mode        string
	Uncertain   bool
	CompletedAt uint64
}

type DeinterlaceFieldPlanner struct {
	mu sync.RWMutex

	cfg PlannerConfig

	fields  int
	frames  int
	repeats int
	evicted int
	bob     int
	weave   int
	reuse   int

	window     []*fieldRecord
	framesByID map[int]*frameState
	cadence    []*fieldRecord

	order      string
	orderKnown bool
	tffVotes   int
	bffVotes   int
	flipRun    int

	nextCompletedAt uint64
	segment         uint64
	cutPending      int
}

func NewDeinterlaceFieldPlanner(cfg PlannerConfig) (*DeinterlaceFieldPlanner, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &DeinterlaceFieldPlanner{
		cfg:        cfg,
		framesByID: make(map[int]*frameState),
	}, nil
}

func (p *DeinterlaceFieldPlanner) PushField(f Field) error {
	if err := validateField(f); err != nil {
		return err
	}

	fd := &fieldRecord{
		FrameID:     f.FrameID,
		Top:         f.Top,
		TimestampMs: f.TimestampMs,
		SceneCut:    f.SceneCut,
		Repeat:      f.Repeat,
		Blocks:      append([]float64(nil), f.Blocks...),
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	fr := p.framesByID[f.FrameID]
	if fr == nil {
		fr = &frameState{ID: f.FrameID}
		p.framesByID[f.FrameID] = fr
	}
	if (f.Top && fr.Top != nil) || (!f.Top && fr.Bottom != nil) {
		return ErrDuplicateField
	}

	if f.SceneCut {
		p.segment++
		p.cutPending = 2
		fr.Uncertain = true
		p.cadence = nil
	} else if p.cutPending > 0 {
		fr.Uncertain = true
		p.cutPending--
	}
	fd.Segment = p.segment

	if f.Top {
		fr.Top = fd
	} else {
		fr.Bottom = fd
	}
	p.fields++
	if f.Repeat {
		p.repeats++
	}

	p.window = append(p.window, fd)
	p.cadence = append(p.cadence, fd)
	for len(p.window) > p.cfg.MaxStats {
		p.window[0] = nil
		p.window = p.window[1:]
		p.evicted++
	}

	if !fr.Complete && fr.Top != nil && fr.Bottom != nil {
		fr.Complete = true
		p.frames++
		p.nextCompletedAt++
		fr.CompletedAt = p.nextCompletedAt
		fr.Vote = frameVote(fr)
		p.recordOrderVoteLocked(fr.Vote, p.frames)
		fr.Mode = p.modeForFrameLocked(fr)
		p.countModeLocked(fr.Mode)
	}

	return nil
}

func (p *DeinterlaceFieldPlanner) FieldOrder() (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.orderKnown {
		return "", false
	}
	return p.order, true
}

func (p *DeinterlaceFieldPlanner) ModeForFrame(frameID int) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	fr := p.framesByID[frameID]
	if fr == nil || !fr.Complete || fr.Mode == "" {
		return "", false
	}
	return fr.Mode, true
}

func (p *DeinterlaceFieldPlanner) CadenceState() Cadence {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, cadence := p.cadenceLocked()
	return cadence
}

func (p *DeinterlaceFieldPlanner) SetThresholds(cfg PlannerConfig) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.cfg = cfg
	for len(p.window) > p.cfg.MaxStats {
		p.window[0] = nil
		p.window = p.window[1:]
		p.evicted++
	}
	p.recomputeDecisionStateLocked()
	return nil
}

func (p *DeinterlaceFieldPlanner) MotionMedian(blocks []float64) (float64, error) {
	if len(blocks) == 0 {
		return 0, ErrNoBlocks
	}
	values := append([]float64(nil), blocks...)
	if err := validateMotion(values); err != nil {
		return 0, err
	}
	sort.Float64s(values)
	middle := len(values) / 2
	if len(values)%2 == 1 {
		return values[middle], nil
	}
	return values[middle-1]/2 + values[middle]/2, nil
}

func (p *DeinterlaceFieldPlanner) Stats() FieldStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	st := FieldStats{
		Fields:  p.fields,
		Frames:  p.frames,
		Repeats: p.repeats,
		Evicted: p.evicted,
		Bob:     p.bob,
		Weave:   p.weave,
		Reuse:   p.reuse,
	}
	if p.orderKnown {
		st.Order = p.order
	}

	tff, bff := p.windowVotesLocked()
	total := tff + bff
	if total > 0 {
		majority := tff
		if bff > majority {
			majority = bff
		}
		st.Confidence = float64(majority) / float64(total)
	}
	return st
}

func (p *DeinterlaceFieldPlanner) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.fields = 0
	p.frames = 0
	p.repeats = 0
	p.evicted = 0
	p.bob = 0
	p.weave = 0
	p.reuse = 0
	p.window = nil
	p.framesByID = make(map[int]*frameState)
	p.cadence = nil
	p.order = ""
	p.orderKnown = false
	p.tffVotes = 0
	p.bffVotes = 0
	p.flipRun = 0
	p.nextCompletedAt = 0
	p.segment = 0
	p.cutPending = 0
}

type snapshotField struct {
	FrameID     int       `json:"frame_id"`
	Top         bool      `json:"top"`
	TimestampMs int64     `json:"timestamp_ms"`
	SceneCut    bool      `json:"scene_cut,omitempty"`
	Repeat      bool      `json:"repeat,omitempty"`
	Blocks      []float64 `json:"blocks"`
	Segment     uint64    `json:"segment"`
}

type snapshotFrame struct {
	ID          int            `json:"id"`
	Top         *snapshotField `json:"top,omitempty"`
	Bottom      *snapshotField `json:"bottom,omitempty"`
	Complete    bool           `json:"complete"`
	Vote        string         `json:"vote,omitempty"`
	Mode        string         `json:"mode,omitempty"`
	Uncertain   bool           `json:"uncertain,omitempty"`
	CompletedAt uint64         `json:"completed_at,omitempty"`
}

type snapshotPayload struct {
	Magic           string          `json:"magic"`
	Version         int             `json:"version"`
	Config          PlannerConfig   `json:"config"`
	Fields          int             `json:"fields"`
	Frames          int             `json:"frames"`
	Repeats         int             `json:"repeats"`
	Evicted         int             `json:"evicted"`
	Bob             int             `json:"bob"`
	Weave           int             `json:"weave"`
	Reuse           int             `json:"reuse"`
	Order           string          `json:"order"`
	OrderKnown      bool            `json:"order_known"`
	TFFVotes        int             `json:"tff_votes"`
	BFFVotes        int             `json:"bff_votes"`
	FlipRun         int             `json:"flip_run"`
	NextCompletedAt uint64          `json:"next_completed_at"`
	Segment         uint64          `json:"segment"`
	CutPending      int             `json:"cut_pending"`
	FramesList      []snapshotFrame `json:"frames_list"`
	Window          []snapshotField `json:"window"`
	CadenceWindow   []snapshotField `json:"cadence_window"`
	CadenceBits     []bool          `json:"cadence_bits"`
	Cadence         Cadence         `json:"cadence"`
}

func (p *DeinterlaceFieldPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	payload := snapshotPayload{
		Magic:           snapshotMagic,
		Version:         snapshotVersion,
		Config:          p.cfg,
		Fields:          p.fields,
		Frames:          p.frames,
		Repeats:         p.repeats,
		Evicted:         p.evicted,
		Bob:             p.bob,
		Weave:           p.weave,
		Reuse:           p.reuse,
		Order:           p.order,
		OrderKnown:      p.orderKnown,
		TFFVotes:        p.tffVotes,
		BFFVotes:        p.bffVotes,
		FlipRun:         p.flipRun,
		NextCompletedAt: p.nextCompletedAt,
		Segment:         p.segment,
		CutPending:      p.cutPending,
		FramesList:      p.snapshotFramesLocked(),
		Window:          snapshotFields(p.window),
		CadenceWindow:   snapshotFields(p.cadence),
	}
	payload.CadenceBits, payload.Cadence = p.cadenceLocked()
	p.mu.RUnlock()

	return json.Marshal(payload)
}

func (p *DeinterlaceFieldPlanner) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Magic != snapshotMagic {
		return ErrBadSnapshot
	}

	restored, err := plannerFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = restored.cfg
	p.fields = restored.fields
	p.frames = restored.frames
	p.repeats = restored.repeats
	p.evicted = restored.evicted
	p.bob = restored.bob
	p.weave = restored.weave
	p.reuse = restored.reuse
	p.window = restored.window
	p.framesByID = restored.framesByID
	p.cadence = restored.cadence
	p.order = restored.order
	p.orderKnown = restored.orderKnown
	p.tffVotes = restored.tffVotes
	p.bffVotes = restored.bffVotes
	p.flipRun = restored.flipRun
	p.nextCompletedAt = restored.nextCompletedAt
	p.segment = restored.segment
	p.cutPending = restored.cutPending
	return nil
}

func validateConfig(cfg PlannerConfig) error {
	if cfg.MinFramesForOrder < 2 ||
		cfg.OrderFlipRun < 1 ||
		cfg.MaxStats < 1 ||
		cfg.CadenceRun < 5 ||
		math.IsNaN(cfg.MotionThreshold) ||
		math.IsInf(cfg.MotionThreshold, 0) ||
		cfg.MotionThreshold < 0 {
		return ErrInvalidConfig
	}
	return nil
}

func validateField(f Field) error {
	if f.FrameID < 0 || f.TimestampMs < 0 || len(f.Blocks) == 0 {
		return ErrInvalidField
	}
	if err := validateMotion(f.Blocks); err != nil {
		return err
	}
	return nil
}

func validateMotion(values []float64) error {
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return ErrInvalidMotion
		}
	}
	return nil
}

func frameVote(fr *frameState) string {
	if fr == nil || fr.Top == nil || fr.Bottom == nil {
		return ""
	}
	switch {
	case fr.Top.TimestampMs < fr.Bottom.TimestampMs:
		return OrderTFF
	case fr.Bottom.TimestampMs < fr.Top.TimestampMs:
		return OrderBFF
	default:
		return ""
	}
}

func fieldsByTimestamp(fr *frameState) (*fieldRecord, *fieldRecord) {
	if fr.Top.TimestampMs <= fr.Bottom.TimestampMs {
		return fr.Top, fr.Bottom
	}
	return fr.Bottom, fr.Top
}

func (p *DeinterlaceFieldPlanner) modeForFrameLocked(fr *frameState) string {
	_, second := fieldsByTimestamp(fr)
	if second.Repeat {
		return ModeReusePrev
	}
	if fr.Uncertain {
		return ModeBob
	}

	blocks := make([]float64, 0, len(fr.Top.Blocks)+len(fr.Bottom.Blocks))
	blocks = append(blocks, fr.Top.Blocks...)
	blocks = append(blocks, fr.Bottom.Blocks...)
	median := medianSorted(blocks)
	if median <= p.cfg.MotionThreshold {
		return ModeWeave
	}
	return ModeBob
}

func medianSorted(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return sorted[middle-1]/2 + sorted[middle]/2
}

func (p *DeinterlaceFieldPlanner) countModeLocked(mode string) {
	switch mode {
	case ModeBob:
		p.bob++
	case ModeWeave:
		p.weave++
	case ModeReusePrev:
		p.reuse++
	}
}

func (p *DeinterlaceFieldPlanner) recordOrderVoteLocked(vote string, completedFrames int) {
	switch vote {
	case OrderTFF:
		p.tffVotes++
	case OrderBFF:
		p.bffVotes++
	}

	if p.orderKnown {
		if vote == "" || vote == p.order {
			p.flipRun = 0
			return
		}
		p.flipRun++
		if p.flipRun >= p.cfg.OrderFlipRun {
			p.order = vote
			p.flipRun = 0
		}
		return
	}

	total := p.tffVotes + p.bffVotes
	if completedFrames < p.cfg.MinFramesForOrder || total == 0 {
		return
	}
	if p.tffVotes*3 >= total*2 {
		p.order = OrderTFF
		p.orderKnown = true
		return
	}
	if p.bffVotes*3 >= total*2 {
		p.order = OrderBFF
		p.orderKnown = true
	}
}

func (p *DeinterlaceFieldPlanner) recomputeDecisionStateLocked() {
	ordered := p.completedFramesLocked()

	p.order = ""
	p.orderKnown = false
	p.tffVotes = 0
	p.bffVotes = 0
	p.flipRun = 0
	for i, fr := range ordered {
		p.recordOrderVoteLocked(fr.Vote, i+1)
	}

	p.bob = 0
	p.weave = 0
	p.reuse = 0
	for _, fr := range ordered {
		fr.Mode = p.modeForFrameLocked(fr)
		p.countModeLocked(fr.Mode)
	}
}

func (p *DeinterlaceFieldPlanner) completedFramesLocked() []*frameState {
	frames := make([]*frameState, 0, p.frames)
	for _, fr := range p.framesByID {
		if fr.Complete {
			frames = append(frames, fr)
		}
	}
	sort.Slice(frames, func(i, j int) bool {
		if frames[i].CompletedAt != frames[j].CompletedAt {
			return frames[i].CompletedAt < frames[j].CompletedAt
		}
		return frames[i].ID < frames[j].ID
	})
	return frames
}

func (p *DeinterlaceFieldPlanner) windowVotesLocked() (tff, bff int) {
	type pair struct {
		top    *fieldRecord
		bottom *fieldRecord
	}
	pairs := make(map[int]pair)
	for _, f := range p.window {
		current := pairs[f.FrameID]
		if f.Top {
			current.top = f
		} else {
			current.bottom = f
		}
		pairs[f.FrameID] = current
	}
	for _, current := range pairs {
		if current.top == nil || current.bottom == nil {
			continue
		}
		switch {
		case current.top.TimestampMs < current.bottom.TimestampMs:
			tff++
		case current.bottom.TimestampMs < current.top.TimestampMs:
			bff++
		}
	}
	return tff, bff
}

func (p *DeinterlaceFieldPlanner) cadenceLocked() ([]bool, Cadence) {
	samples := append([]*fieldRecord(nil), p.cadence...)
	sort.SliceStable(samples, func(i, j int) bool {
		if samples[i].TimestampMs != samples[j].TimestampMs {
			return samples[i].TimestampMs < samples[j].TimestampMs
		}
		if samples[i].FrameID != samples[j].FrameID {
			return samples[i].FrameID < samples[j].FrameID
		}
		if samples[i].Top != samples[j].Top {
			return samples[i].Top
		}
		return false
	})
	if len(samples) > p.cfg.CadenceRun {
		samples = samples[len(samples)-p.cfg.CadenceRun:]
	}

	bits := make([]bool, len(samples))
	for i, sample := range samples {
		bits[i] = sample.Repeat
	}
	return bits, detectCadence(bits)
}

func detectCadence(bits []bool) Cadence {
	if len(bits) < 5 {
		return Cadence{Kind: CadenceNone}
	}

	for _, period := range []int{5, 2} {
		for phase := 0; phase < period; phase++ {
			matched := true
			for i, repeat := range bits {
				if repeat != (i%period == phase) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			repeats := 0
			for _, repeat := range bits {
				if repeat {
					repeats++
				}
			}
			kind := Cadence32
			if period == 2 {
				kind = Cadence22
			}
			return Cadence{
				Kind:       kind,
				Phase:      phase,
				Repeats:    repeats,
				Confidence: 1,
			}
		}
	}
	return Cadence{Kind: CadenceNone}
}

func (p *DeinterlaceFieldPlanner) snapshotFramesLocked() []snapshotFrame {
	frames := make([]*frameState, 0, len(p.framesByID))
	for _, fr := range p.framesByID {
		frames = append(frames, fr)
	}
	sort.Slice(frames, func(i, j int) bool { return frames[i].ID < frames[j].ID })

	result := make([]snapshotFrame, 0, len(frames))
	for _, fr := range frames {
		result = append(result, snapshotFrame{
			ID:          fr.ID,
			Top:         snapshotFieldFromRecord(fr.Top),
			Bottom:      snapshotFieldFromRecord(fr.Bottom),
			Complete:    fr.Complete,
			Vote:        fr.Vote,
			Mode:        fr.Mode,
			Uncertain:   fr.Uncertain,
			CompletedAt: fr.CompletedAt,
		})
	}
	return result
}

func snapshotFields(fields []*fieldRecord) []snapshotField {
	result := make([]snapshotField, 0, len(fields))
	for _, f := range fields {
		result = append(result, *snapshotFieldFromRecord(f))
	}
	return result
}

func snapshotFieldFromRecord(f *fieldRecord) *snapshotField {
	if f == nil {
		return nil
	}
	return &snapshotField{
		FrameID:     f.FrameID,
		Top:         f.Top,
		TimestampMs: f.TimestampMs,
		SceneCut:    f.SceneCut,
		Repeat:      f.Repeat,
		Blocks:      append([]float64(nil), f.Blocks...),
		Segment:     f.Segment,
	}
}

type fieldKey struct {
	frameID int
	top     bool
}

func plannerFromSnapshot(payload snapshotPayload) (*DeinterlaceFieldPlanner, error) {
	if payload.Version != snapshotVersion || validateConfig(payload.Config) != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Fields < 0 || payload.Frames < 0 || payload.Repeats < 0 ||
		payload.Evicted < 0 || payload.Bob < 0 || payload.Weave < 0 ||
		payload.Reuse < 0 || payload.TFFVotes < 0 || payload.BFFVotes < 0 ||
		payload.FlipRun < 0 || payload.CutPending < 0 || payload.CutPending > 2 {
		return nil, ErrBadSnapshot
	}
	if len(payload.Window) > payload.Config.MaxStats {
		return nil, ErrBadSnapshot
	}

	framesByID := make(map[int]*frameState, len(payload.FramesList))
	keys := make(map[fieldKey]*fieldRecord)
	fieldsSeen := 0
	repeats := 0
	completeFrames := 0
	var maxCompletedAt uint64
	for _, sf := range payload.FramesList {
		if sf.ID < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := framesByID[sf.ID]; exists {
			return nil, ErrBadSnapshot
		}
		fr := &frameState{
			ID:          sf.ID,
			Complete:    sf.Complete,
			Vote:        sf.Vote,
			Mode:        sf.Mode,
			Uncertain:   sf.Uncertain,
			CompletedAt: sf.CompletedAt,
		}
		if sf.Top != nil {
			field, err := fieldRecordFromSnapshot(*sf.Top)
			if err != nil || !field.Top || field.FrameID != sf.ID {
				return nil, ErrBadSnapshot
			}
			fr.Top = field
			key := fieldKey{frameID: field.FrameID, top: true}
			if _, exists := keys[key]; exists {
				return nil, ErrBadSnapshot
			}
			keys[key] = field
			fieldsSeen++
			if field.Repeat {
				repeats++
			}
		}
		if sf.Bottom != nil {
			field, err := fieldRecordFromSnapshot(*sf.Bottom)
			if err != nil || field.Top || field.FrameID != sf.ID {
				return nil, ErrBadSnapshot
			}
			fr.Bottom = field
			key := fieldKey{frameID: field.FrameID, top: false}
			if _, exists := keys[key]; exists {
				return nil, ErrBadSnapshot
			}
			keys[key] = field
			fieldsSeen++
			if field.Repeat {
				repeats++
			}
		}
		if fr.Top == nil && fr.Bottom == nil {
			return nil, ErrBadSnapshot
		}
		if sf.Complete != (fr.Top != nil && fr.Bottom != nil) {
			return nil, ErrBadSnapshot
		}
		if fr.Complete {
			if fr.CompletedAt == 0 || sf.Vote != frameVote(fr) || !validMode(sf.Mode) {
				return nil, ErrBadSnapshot
			}
			completeFrames++
			if fr.CompletedAt > maxCompletedAt {
				maxCompletedAt = fr.CompletedAt
			}
		} else if fr.CompletedAt != 0 || sf.Vote != "" || sf.Mode != "" {
			return nil, ErrBadSnapshot
		}
		framesByID[sf.ID] = fr
	}

	window := make([]*fieldRecord, 0, len(payload.Window))
	for _, sf := range payload.Window {
		field, err := fieldRecordFromSnapshot(sf)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		known := keys[fieldKey{frameID: field.FrameID, top: field.Top}]
		if known == nil || !sameFieldRecord(known, field) {
			return nil, ErrBadSnapshot
		}
		window = append(window, known)
	}

	cadenceWindow := make([]*fieldRecord, 0, len(payload.CadenceWindow))
	seenCadence := make(map[fieldKey]struct{}, len(payload.CadenceWindow))
	for _, sf := range payload.CadenceWindow {
		field, err := fieldRecordFromSnapshot(sf)
		if err != nil || field.Segment != payload.Segment {
			return nil, ErrBadSnapshot
		}
		key := fieldKey{frameID: field.FrameID, top: field.Top}
		if _, exists := seenCadence[key]; exists {
			return nil, ErrBadSnapshot
		}
		seenCadence[key] = struct{}{}
		known := keys[key]
		if known == nil || !sameFieldRecord(known, field) {
			return nil, ErrBadSnapshot
		}
		cadenceWindow = append(cadenceWindow, known)
	}

	if fieldsSeen != payload.Fields || completeFrames != payload.Frames || repeats != payload.Repeats {
		return nil, ErrBadSnapshot
	}
	if payload.Evicted+len(window) != payload.Fields {
		return nil, ErrBadSnapshot
	}
	if payload.Bob+payload.Weave+payload.Reuse != payload.Frames {
		return nil, ErrBadSnapshot
	}
	if payload.NextCompletedAt < maxCompletedAt {
		return nil, ErrBadSnapshot
	}
	if !payload.OrderKnown && payload.Order != "" {
		return nil, ErrBadSnapshot
	}
	if payload.OrderKnown && payload.Order != OrderTFF && payload.Order != OrderBFF {
		return nil, ErrBadSnapshot
	}
	if payload.FlipRun >= payload.Config.OrderFlipRun {
		return nil, ErrBadSnapshot
	}

	for _, field := range keys {
		if field.Segment > payload.Segment {
			return nil, ErrBadSnapshot
		}
	}

	p := &DeinterlaceFieldPlanner{
		cfg:             payload.Config,
		fields:          payload.Fields,
		frames:          payload.Frames,
		repeats:         payload.Repeats,
		evicted:         payload.Evicted,
		bob:             payload.Bob,
		weave:           payload.Weave,
		reuse:           payload.Reuse,
		window:          window,
		framesByID:      framesByID,
		cadence:         cadenceWindow,
		nextCompletedAt: payload.NextCompletedAt,
		segment:         payload.Segment,
		cutPending:      payload.CutPending,
	}
	for _, fr := range framesByID {
		if fr.Complete && p.modeForFrameLocked(fr) != fr.Mode {
			return nil, ErrBadSnapshot
		}
	}

	p.recomputeDecisionStateLocked()
	if p.order != payload.Order || p.orderKnown != payload.OrderKnown ||
		p.tffVotes != payload.TFFVotes || p.bffVotes != payload.BFFVotes ||
		p.flipRun != payload.FlipRun || p.bob != payload.Bob ||
		p.weave != payload.Weave || p.reuse != payload.Reuse {
		return nil, ErrBadSnapshot
	}

	bits, cadence := p.cadenceLocked()
	if !sameBoolSlice(bits, payload.CadenceBits) || cadence != payload.Cadence {
		return nil, ErrBadSnapshot
	}
	return p, nil
}

func fieldRecordFromSnapshot(sf snapshotField) (*fieldRecord, error) {
	f := Field{
		FrameID:     sf.FrameID,
		Top:         sf.Top,
		TimestampMs: sf.TimestampMs,
		SceneCut:    sf.SceneCut,
		Repeat:      sf.Repeat,
		Blocks:      sf.Blocks,
	}
	if err := validateField(f); err != nil {
		return nil, ErrBadSnapshot
	}
	return &fieldRecord{
		FrameID:     sf.FrameID,
		Top:         sf.Top,
		TimestampMs: sf.TimestampMs,
		SceneCut:    sf.SceneCut,
		Repeat:      sf.Repeat,
		Blocks:      append([]float64(nil), sf.Blocks...),
		Segment:     sf.Segment,
	}, nil
}

func sameFieldRecord(a, b *fieldRecord) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.FrameID != b.FrameID || a.Top != b.Top || a.TimestampMs != b.TimestampMs ||
		a.SceneCut != b.SceneCut || a.Repeat != b.Repeat || a.Segment != b.Segment ||
		len(a.Blocks) != len(b.Blocks) {
		return false
	}
	for i := range a.Blocks {
		if a.Blocks[i] != b.Blocks[i] {
			return false
		}
	}
	return true
}

func sameBoolSlice(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func validMode(mode string) bool {
	return mode == ModeWeave || mode == ModeBob || mode == ModeReusePrev
}
