package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
	ErrChartNotLoaded = errors.New("chart not loaded")
	ErrChartTooLarge  = errors.New("chart exceeds note limit")
	ErrInvalidLane    = errors.New("lane outside chart")
	ErrInvalidNote    = errors.New("invalid note definition")
	ErrBadWindows     = errors.New("judgement windows not increasing")
	ErrOffsetRange    = errors.New("calibration offset out of range")
	ErrQueueFull      = errors.New("pending judgement queue full")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	KindPerfect = "perfect"
	KindGood    = "good"
	KindHit     = "hit"
	KindMiss    = "miss"

	MaxChartNotes = 4096
	MaxOffsetMS   = 200
	MaxQueueSize  = 64
)

// Note is one chart object. Hold notes carry a positive Duration in milliseconds.
type Note struct {
	ID       int
	Lane     int
	At       int64
	Hold     bool
	Duration int64
}

// Chart is the immutable note list for one song.
type Chart struct {
	Lanes int
	Notes []Note
}

// Windows holds the half-widths of the three judgement tiers in milliseconds.
type Windows struct {
	Perfect int64
	Good    int64
	Hit     int64
}

// Judgement is one settlement emitted by Tick.
type Judgement struct {
	NoteID int
	Lane   int
	Kind   string
	Delta  int64
	At     int64
	Head   bool
}

// Score is the running tally for the current attempt.
type Score struct {
	Perfect  int
	Good     int
	Hit      int
	Miss     int
	Combo    int
	MaxCombo int
	Total    int
}

type noteState struct {
	HeadDone      bool `json:"head_done"`
	Active        bool `json:"active"`
	TailDone      bool `json:"tail_done"`
	EarlyReleased bool `json:"early_released"`
	Resolved      bool `json:"resolved"`
	Missed        bool `json:"missed"`
}

type inputEvent struct {
	Press bool   `json:"press"`
	Lane  int    `json:"lane"`
	At    int64  `json:"at"`
	Seq   uint64 `json:"seq"`
}

type pendingJudgement struct {
	Judgement Judgement `json:"judgement"`
	SortAt    int64     `json:"sort_at"`
	NoteIndex int       `json:"note_index"`
}

// RhythmJudge aligns input events with chart notes and settles judgements.
type RhythmJudge struct {
	mu sync.Mutex

	loaded  bool
	chart   Chart
	states  []noteState
	offset  int64
	windows Windows

	events  []inputEvent
	pending []pendingJudgement
	nextSeq uint64

	perfect  int
	good     int
	hit      int
	miss     int
	combo    int
	maxCombo int
}

func NewRhythmJudge() *RhythmJudge {
	return &RhythmJudge{
		windows: Windows{Perfect: 30, Good: 60, Hit: 100},
	}
}

func (r *RhythmJudge) LoadChart(chart Chart) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := validateChart(chart); err != nil {
		return err
	}

	notes := append([]Note(nil), chart.Notes...)
	r.loaded = true
	r.chart = Chart{Lanes: chart.Lanes, Notes: notes}
	r.resetProgressLocked()
	return nil
}

func (r *RhythmJudge) SetOffset(ms int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if ms < -MaxOffsetMS || ms > MaxOffsetMS {
		return ErrOffsetRange
	}
	r.offset = int64(ms)
	return nil
}

func (r *RhythmJudge) Press(lane int, at int64) error {
	return r.enqueueInput(true, lane, at)
}

func (r *RhythmJudge) Release(lane int, at int64) error {
	return r.enqueueInput(false, lane, at)
}

func (r *RhythmJudge) Tick(now int64) ([]Judgement, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.loaded {
		return nil, ErrChartNotLoaded
	}

	sort.SliceStable(r.events, func(i, j int) bool {
		if r.events[i].At != r.events[j].At {
			return r.events[i].At < r.events[j].At
		}
		return r.events[i].Seq < r.events[j].Seq
	})

	cut := sort.Search(len(r.events), func(i int) bool {
		return r.events[i].At > now
	})
	ready := r.events[:cut]
	future := append([]inputEvent(nil), r.events[cut:]...)

	actions := make([]alignedAction, 0, len(ready)+len(r.chart.Notes)*2)
	for _, event := range ready {
		actions = append(actions, alignedAction{
			At:       r.adjustTime(event.At),
			Priority: 0,
			Seq:      event.Seq,
			Kind:     actionInput,
			Event:    event,
		})
	}
	for i, note := range r.chart.Notes {
		headDeadline := addClamped(note.At, r.windows.Hit)
		if headDeadline < now {
			actions = append(actions, alignedAction{
				At:       headDeadline,
				Priority: 1,
				Kind:     actionMissHead,
				Note:     i,
			})
		}
	}

	sort.SliceStable(actions, func(i, j int) bool {
		a, b := actions[i], actions[j]
		if a.At != b.At {
			return a.At < b.At
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Note < b.Note
	})

	for _, action := range actions {
		switch action.Kind {
		case actionInput:
			if action.Event.Press {
				r.pressLocked(action.Event.Lane, action.At)
			} else {
				r.releaseLocked(action.Event.Lane, action.At)
			}
		case actionMissHead:
			r.missHeadLocked(action.Note)
		}
	}

	r.events = future
	sort.SliceStable(r.pending, func(i, j int) bool {
		a, b := r.pending[i], r.pending[j]
		if a.SortAt != b.SortAt {
			return a.SortAt < b.SortAt
		}
		if a.Judgement.Head != b.Judgement.Head {
			return a.Judgement.Head
		}
		if a.NoteIndex != b.NoteIndex {
			return a.NoteIndex < b.NoteIndex
		}
		return false
	})

	out := make([]Judgement, len(r.pending))
	for i := range r.pending {
		out[i] = r.pending[i].Judgement
	}
	r.pending = nil
	return out, nil
}

func (r *RhythmJudge) SetWindows(w Windows) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validWindows(w) {
		return ErrBadWindows
	}
	r.windows = w
	return nil
}

func (r *RhythmJudge) Combo() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.combo, r.maxCombo
}

func (r *RhythmJudge) Result() (Score, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.loaded {
		return Score{}, ErrChartNotLoaded
	}
	return Score{
		Perfect:  r.perfect,
		Good:     r.good,
		Hit:      r.hit,
		Miss:     r.miss,
		Combo:    r.combo,
		MaxCombo: r.maxCombo,
		Total:    r.perfect + r.good + r.hit + r.miss,
	}, nil
}

func (r *RhythmJudge) Reset() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetProgressLocked()
	return nil
}

func (r *RhythmJudge) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	payload := snapshotPayload{
		Version:  snapshotVersion,
		Loaded:   r.loaded,
		Chart:    Chart{Lanes: r.chart.Lanes, Notes: append([]Note(nil), r.chart.Notes...)},
		Offset:   r.offset,
		Windows:  r.windows,
		States:   append([]noteState(nil), r.states...),
		Pending:  append([]pendingJudgement(nil), r.pending...),
		Events:   append([]inputEvent(nil), r.events...),
		NextSeq:  r.nextSeq,
		Perfect:  r.perfect,
		Good:     r.good,
		Hit:      r.hit,
		Miss:     r.miss,
		Combo:    r.combo,
		MaxCombo: r.maxCombo,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	const headerSize = 4 + sha256.Size
	out := make([]byte, headerSize+len(body))
	copy(out[:4], snapshotMagic)
	sum := sha256.Sum256(body)
	copy(out[4:headerSize], sum[:])
	copy(out[headerSize:], body)
	return out, nil
}

func (r *RhythmJudge) Restore(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	const headerSize = 4 + sha256.Size
	if len(data) < headerSize || string(data[:4]) != snapshotMagic {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(data[headerSize:])
	if !equalBytes(data[4:headerSize], sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data[headerSize:], &payload); err != nil {
		return ErrBadSnapshot
	}
	if !validSnapshot(payload) {
		return ErrBadSnapshot
	}

	r.loaded = payload.Loaded
	r.chart = Chart{Lanes: payload.Chart.Lanes, Notes: append([]Note(nil), payload.Chart.Notes...)}
	r.offset = payload.Offset
	r.windows = payload.Windows
	r.states = append([]noteState(nil), payload.States...)
	r.pending = append([]pendingJudgement(nil), payload.Pending...)
	r.events = append([]inputEvent(nil), payload.Events...)
	r.nextSeq = payload.NextSeq
	r.perfect = payload.Perfect
	r.good = payload.Good
	r.hit = payload.Hit
	r.miss = payload.Miss
	r.combo = payload.Combo
	r.maxCombo = payload.MaxCombo
	return nil
}

const (
	snapshotMagic   = "RJP1"
	snapshotVersion = 1
)

type snapshotPayload struct {
	Version  int                `json:"version"`
	Loaded   bool               `json:"loaded"`
	Chart    Chart              `json:"chart"`
	Offset   int64              `json:"offset"`
	Windows  Windows            `json:"windows"`
	States   []noteState        `json:"states"`
	Pending  []pendingJudgement `json:"pending"`
	Events   []inputEvent       `json:"events"`
	NextSeq  uint64             `json:"next_seq"`
	Perfect  int                `json:"perfect"`
	Good     int                `json:"good"`
	Hit      int                `json:"hit"`
	Miss     int                `json:"miss"`
	Combo    int                `json:"combo"`
	MaxCombo int                `json:"max_combo"`
}

const (
	actionInput = iota
	actionMissHead
)

type alignedAction struct {
	At       int64
	Priority int
	Seq      uint64
	Kind     int
	Event    inputEvent
	Note     int
}

func (r *RhythmJudge) enqueueInput(press bool, lane int, at int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.loaded {
		return ErrChartNotLoaded
	}
	if lane < 0 || lane >= r.chart.Lanes {
		return ErrInvalidLane
	}
	if len(r.events) >= MaxQueueSize {
		return ErrQueueFull
	}
	r.events = append(r.events, inputEvent{
		Press: press,
		Lane:  lane,
		At:    at,
		Seq:   r.nextSeq,
	})
	r.nextSeq++
	return nil
}

func (r *RhythmJudge) pressLocked(lane int, at int64) {
	best := -1
	for i, note := range r.chart.Notes {
		if note.Lane != lane {
			continue
		}
		state := r.states[i]
		if state.Resolved || state.HeadDone {
			continue
		}
		if distance(at, note.At) > uint64(r.windows.Hit) {
			continue
		}
		if best == -1 || note.At < r.chart.Notes[best].At ||
			(note.At == r.chart.Notes[best].At && i < best) {
			best = i
		}
	}
	if best == -1 {
		return
	}

	note := r.chart.Notes[best]
	kind, delta, ok := judgeTier(at, note.At, r.windows)
	if !ok {
		return
	}
	state := &r.states[best]
	state.HeadDone = true
	if note.Hold {
		state.Active = true
	} else {
		state.Resolved = true
	}
	r.addJudgement(Judgement{
		NoteID: note.ID,
		Lane:   note.Lane,
		Kind:   kind,
		Delta:  delta,
		At:     at,
		Head:   true,
	}, note.At, best)
}

func (r *RhythmJudge) releaseLocked(lane int, at int64) {
	best := -1
	for i, state := range r.states {
		note := r.chart.Notes[i]
		if note.Lane != lane || !note.Hold || !state.Active || state.Resolved {
			continue
		}
		if best == -1 || note.At < r.chart.Notes[best].At ||
			(note.At == r.chart.Notes[best].At && i < best) {
			best = i
		}
	}
	if best == -1 {
		return
	}

	note := r.chart.Notes[best]
	tail := noteTail(note)
	state := &r.states[best]
	state.Active = false

	if at < tail {
		state.EarlyReleased = true
		state.Resolved = true
		r.combo = 0
		return
	}

	kind, delta, ok := judgeTier(at, tail, r.windows)
	if !ok {
		state.TailDone = true
		state.Resolved = true
		r.addJudgement(Judgement{
			NoteID: note.ID,
			Lane:   note.Lane,
			Kind:   KindMiss,
			At:     tail,
			Head:   false,
		}, tail, best)
		return
	}

	state.TailDone = true
	state.Resolved = true
	r.addJudgement(Judgement{
		NoteID: note.ID,
		Lane:   note.Lane,
		Kind:   kind,
		Delta:  delta,
		At:     at,
		Head:   false,
	}, tail, best)
}

func (r *RhythmJudge) missHeadLocked(index int) {
	if index < 0 || index >= len(r.chart.Notes) {
		return
	}
	state := &r.states[index]
	if state.Resolved || state.HeadDone {
		return
	}

	note := r.chart.Notes[index]
	state.Missed = true
	state.Resolved = true
	r.addJudgement(Judgement{
		NoteID: note.ID,
		Lane:   note.Lane,
		Kind:   KindMiss,
		At:     note.At,
		Head:   false,
	}, note.At, index)
}

func (r *RhythmJudge) addJudgement(judgement Judgement, sortAt int64, noteIndex int) {
	switch judgement.Kind {
	case KindPerfect:
		r.perfect++
	case KindGood:
		r.good++
	case KindHit:
		r.hit++
	case KindMiss:
		r.miss++
	}

	if judgement.Kind == KindMiss {
		r.combo = 0
	} else {
		r.combo++
		if r.combo > r.maxCombo {
			r.maxCombo = r.combo
		}
	}
	r.pending = append(r.pending, pendingJudgement{
		Judgement: judgement,
		SortAt:    sortAt,
		NoteIndex: noteIndex,
	})
}

func (r *RhythmJudge) resetProgressLocked() {
	r.states = make([]noteState, len(r.chart.Notes))
	r.events = nil
	r.pending = nil
	r.nextSeq = 0
	r.perfect = 0
	r.good = 0
	r.hit = 0
	r.miss = 0
	r.combo = 0
	r.maxCombo = 0
}

func (r *RhythmJudge) adjustTime(at int64) int64 {
	adjusted, ok := subtractClamped(at, r.offset)
	if !ok {
		if r.offset > 0 {
			return minInt64
		}
		return maxInt64
	}
	return adjusted
}

func validateChart(chart Chart) error {
	if chart.Lanes < 1 || chart.Lanes > 8 {
		return ErrInvalidLane
	}
	if len(chart.Notes) > MaxChartNotes {
		return ErrChartTooLarge
	}
	for _, note := range chart.Notes {
		if note.Lane < 0 || note.Lane >= chart.Lanes {
			return ErrInvalidLane
		}
		if note.At < 0 || (note.Hold && note.Duration <= 0) {
			return ErrInvalidNote
		}
	}
	return nil
}

func validWindows(w Windows) bool {
	return w.Perfect > 0 && w.Perfect < w.Good && w.Good < w.Hit
}

func judgeTier(at, noteAt int64, windows Windows) (string, int64, bool) {
	dist := distance(at, noteAt)
	var kind string
	switch {
	case dist < uint64(windows.Perfect):
		kind = KindPerfect
	case dist < uint64(windows.Good):
		kind = KindGood
	case dist <= uint64(windows.Hit):
		kind = KindHit
	default:
		return "", 0, false
	}
	return kind, at - noteAt, true
}

func noteTail(note Note) int64 {
	tail, ok := addInt64(note.At, note.Duration)
	if !ok {
		return maxInt64
	}
	return tail
}

const (
	minInt64 = -1 << 63
	maxInt64 = 1<<63 - 1
)

func subtractClamped(a, b int64) (int64, bool) {
	result := a - b
	if (b > 0 && result > a) || (b < 0 && result < a) {
		return 0, false
	}
	return result, true
}

func addInt64(a, b int64) (int64, bool) {
	result := a + b
	if (b > 0 && result < a) || (b < 0 && result > a) {
		return 0, false
	}
	return result, true
}

func addClamped(a, b int64) int64 {
	result, ok := addInt64(a, b)
	if !ok {
		if b > 0 {
			return maxInt64
		}
		return minInt64
	}
	return result
}

func distance(a, b int64) uint64 {
	if a >= b {
		return uint64(a) - uint64(b)
	}
	return uint64(b) - uint64(a)
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func validSnapshot(p snapshotPayload) bool {
	if p.Version != snapshotVersion || !validWindows(p.Windows) ||
		p.Offset < -MaxOffsetMS || p.Offset > MaxOffsetMS {
		return false
	}
	if p.Pending == nil {
		p.Pending = []pendingJudgement{}
	}
	if p.Events == nil {
		p.Events = []inputEvent{}
	}
	if p.States == nil {
		p.States = []noteState{}
	}
	if len(p.Pending) > MaxQueueSize || len(p.Events) > MaxQueueSize {
		return false
	}
	if p.Perfect < 0 || p.Good < 0 || p.Hit < 0 || p.Miss < 0 ||
		p.Combo < 0 || p.MaxCombo < p.Combo {
		return false
	}

	if !p.Loaded {
		if p.Chart.Lanes != 0 || len(p.Chart.Notes) != 0 || len(p.States) != 0 ||
			len(p.Pending) != 0 || len(p.Events) != 0 || p.NextSeq != 0 ||
			p.Perfect != 0 || p.Good != 0 || p.Hit != 0 || p.Miss != 0 ||
			p.Combo != 0 || p.MaxCombo != 0 {
			return false
		}
		return true
	}

	if validateChart(p.Chart) != nil || len(p.States) != len(p.Chart.Notes) {
		return false
	}
	for i, state := range p.States {
		note := p.Chart.Notes[i]
		if state.Active && (!note.Hold || !state.HeadDone || state.Resolved) {
			return false
		}
		if state.EarlyReleased && (!note.Hold || state.TailDone || !state.Resolved) {
			return false
		}
		if state.TailDone && (!note.Hold || !state.HeadDone || !state.Resolved) {
			return false
		}
		if state.Missed && !state.Resolved {
			return false
		}
	}
	for _, pending := range p.Pending {
		if pending.NoteIndex < 0 || pending.NoteIndex >= len(p.Chart.Notes) ||
			!validKind(pending.Judgement.Kind) {
			return false
		}
		note := p.Chart.Notes[pending.NoteIndex]
		if pending.Judgement.NoteID != note.ID || pending.Judgement.Lane != note.Lane {
			return false
		}
	}
	for _, event := range p.Events {
		if event.Lane < 0 || event.Lane >= p.Chart.Lanes {
			return false
		}
	}
	return true
}

func validKind(kind string) bool {
	switch kind {
	case KindPerfect, KindGood, KindHit, KindMiss:
		return true
	default:
		return false
	}
}
