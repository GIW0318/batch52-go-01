package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"sort"
	"sync"
)

var (
	ErrInvalidConfig       = errors.New("invalid scheduler config")
	ErrRateOutOfRange      = errors.New("rate out of supported range")
	ErrInvalidAnchor       = errors.New("invalid anchor position")
	ErrAnchorExists        = errors.New("anchor already registered")
	ErrSeekOutOfRange      = errors.New("seek position out of range")
	ErrInputBacklog        = errors.New("input backlog exceeds window budget")
	ErrInvalidSearchRadius = errors.New("invalid search radius")
	ErrEmptyWindow         = errors.New("empty overlap window")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	MinRate = 0.25
	MaxRate = 4.0

	snapshotVersion uint32 = 1
	snapshotHeader         = 12
)

var snapshotMagic = [4]byte{'T', 'S', 'S', '1'}

// SchedulerConfig fixed at construction time: analysis window, overlap,
// splice search radius and the two hard buffers.
type SchedulerConfig struct {
	WindowSize   int
	Overlap      int
	SearchRadius int
	MaxOutput    int
	MaxWindows   int
}

// SchedulerStats is a cumulative snapshot of the splicing pipeline.
type SchedulerStats struct {
	Windows       int
	Produced      int
	Consumed      int
	Dropped       int
	Compensations int
	MaxDrift      float64
}

// Anchor marks one beat position on the output timeline.
type Anchor struct {
	ID        int
	OutputPos int
	Loop      bool
}

type anchorState struct {
	Anchor
	compensated bool
}

// cursorState is the ideal (possibly fractional) input position of the next
// analysis window. Compensation is the Kahan correction term, which keeps the
// accumulated phase bounded even after very long playback periods.
type cursorState struct {
	Position     float64
	Compensation float64
	Fractional   bool
}

func (c *cursorState) advance(delta float64) {
	y := delta - c.Compensation
	t := c.Position + y
	c.Compensation = (t - c.Position) - y
	c.Position = t
}

func (c *cursorState) align(position float64) {
	c.Position = position
	c.Compensation = 0
	c.Fractional = false
}

type TimeStretchScheduler struct {
	mu sync.Mutex

	cfg SchedulerConfig
	hop int

	rate         float64
	activeRate   float64
	activeLocked bool
	cursor       cursorState

	input    []float64
	prevTail []float64

	out     []float64
	outHead int

	anchors map[int]*anchorState
	stats   SchedulerStats
}

func NewTimeStretchScheduler(cfg SchedulerConfig) (*TimeStretchScheduler, error) {
	if !configValid(cfg) {
		return nil, ErrInvalidConfig
	}
	hop := cfg.WindowSize - cfg.Overlap
	return &TimeStretchScheduler{
		cfg:          cfg,
		hop:          hop,
		rate:         1,
		activeRate:   1,
		activeLocked: false,
		cursor:       cursorState{},
		anchors:      make(map[int]*anchorState),
	}, nil
}

func configValid(cfg SchedulerConfig) bool {
	if cfg.WindowSize <= 0 || cfg.Overlap < 0 || cfg.SearchRadius < 0 ||
		cfg.MaxOutput <= 0 || cfg.MaxWindows <= 0 {
		return false
	}
	// Overlap must be strictly less than half a window.
	if cfg.Overlap >= cfg.WindowSize/2+cfg.WindowSize%2 {
		return false
	}
	return true
}

func rateValid(rate float64) bool {
	return !math.IsNaN(rate) && rate >= MinRate && rate <= MaxRate
}

func (s *TimeStretchScheduler) SetRate(rate float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !rateValid(rate) {
		return ErrRateOutOfRange
	}
	s.rate = rate
	if !s.activeLocked {
		s.activeRate = rate
	}
	return nil
}

func (s *TimeStretchScheduler) Rate() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rate
}

func (s *TimeStretchScheduler) Push(samples []float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	written := len(s.input) + len(samples)
	if s.wouldExceedWindowsLocked(written) {
		return ErrInputBacklog
	}

	s.input = append(s.input, samples...)

	// A partially filled window keeps the rate it had when its input started.
	// Rate changes made from now on apply to the following window.
	if !cursorHasInput(s.cursor, written) {
		s.activeRate = s.rate
		s.activeLocked = false
	} else if !s.activeLocked {
		s.activeRate = s.rate
		s.activeLocked = true
	}

	for {
		due := s.dueLoopAnchorsLocked(s.stats.Produced, nil)
		if len(due) > 0 {
			for _, a := range due {
				s.cursor.align(math.Round(float64(a.OutputPos) * s.rate))
				a.compensated = true
				s.stats.Compensations++
			}
		}

		start, fractional, ok := windowPlan(s.cursor, s.cfg, written)
		if !ok {
			break
		}

		if !s.activeLocked {
			s.activeRate = s.rate
			s.activeLocked = true
		}
		rateUsed := s.activeRate

		window := s.readWindowLocked(start, fractional)
		output := make([]float64, s.hop)
		for j := 0; j < s.hop; j++ {
			value := window[j]
			if s.cfg.Overlap > 0 && j < s.cfg.Overlap && len(s.prevTail) >= s.cfg.Overlap {
				weight := float64(j+1) / float64(s.cfg.Overlap+1)
				prev := s.prevTail[len(s.prevTail)-s.cfg.Overlap+j]
				value = value*weight + prev*(1-weight)
			}
			output[j] = value
		}

		if !fractional {
			drift := math.Abs(start - s.cursor.Position)
			if drift > s.stats.MaxDrift {
				s.stats.MaxDrift = drift
			}
		}

		s.stats.Windows++
		s.stats.Produced += s.hop
		s.stats.Consumed = consumedFor(start, fractional, s.cfg.WindowSize)

		if s.cfg.Overlap > 0 {
			s.prevTail = append([]float64(nil), output[s.hop-s.cfg.Overlap:]...)
		} else {
			s.prevTail = nil
		}
		for _, value := range output {
			s.appendOutputLocked(value)
		}

		s.cursor.advance(float64(s.hop) * rateUsed)
		s.relockNextWindowLocked(written)
	}

	return nil
}

// wouldExceedWindowsLocked performs the same cursor walk without mutating any
// observable state. It makes Push reject a whole batch before appending input
// or emitting samples when the window budget would be exceeded.
func (s *TimeStretchScheduler) wouldExceedWindowsLocked(written int) bool {
	cursor := s.cursor
	activeRate := s.activeRate
	activeLocked := s.activeLocked
	produced := s.stats.Produced
	windows := s.stats.Windows

	if !cursorHasInput(cursor, written) {
		activeLocked = false
		activeRate = s.rate
	} else if !activeLocked {
		activeRate = s.rate
		activeLocked = true
	}

	done := make(map[int]bool, len(s.anchors))
	for id, a := range s.anchors {
		if a.compensated {
			done[id] = true
		}
	}

	for {
		due := s.dueLoopAnchorsLocked(produced, done)
		nextCursor := cursor
		for _, a := range due {
			nextCursor.align(math.Round(float64(a.OutputPos) * s.rate))
		}
		if _, _, ok := windowPlan(nextCursor, s.cfg, written); !ok {
			break
		}
		cursor = nextCursor
		for _, a := range due {
			done[a.ID] = true
		}

		if !activeLocked {
			activeRate = s.rate
			activeLocked = true
		}
		windows++
		if windows > s.cfg.MaxWindows {
			return true
		}
		produced += s.hop
		cursor.advance(float64(s.hop) * activeRate)
		if cursorHasInput(cursor, written) {
			activeRate = s.rate
			activeLocked = true
		} else {
			activeRate = s.rate
			activeLocked = false
		}
	}
	return false
}

func (s *TimeStretchScheduler) relockNextWindowLocked(written int) {
	if cursorHasInput(s.cursor, written) {
		s.activeRate = s.rate
		s.activeLocked = true
		return
	}
	s.activeRate = s.rate
	s.activeLocked = false
}

func cursorHasInput(cursor cursorState, written int) bool {
	position := cursor.Position
	if written <= 0 || math.IsNaN(position) || math.IsInf(position, 0) || position < 0 {
		return false
	}
	if cursor.Fractional {
		return position < float64(written)
	}
	return math.Round(position) < float64(written)
}

// windowPlan returns the actual source position of the next window. Normal
// windows start at an integer rounded position. A fractional Seek keeps a
// fractional source cursor and is rendered by linear interpolation.
func windowPlan(cursor cursorState, cfg SchedulerConfig, written int) (float64, bool, bool) {
	position := cursor.Position
	if written < cfg.WindowSize || math.IsNaN(position) || math.IsInf(position, 0) || position < 0 {
		return 0, false, false
	}

	if cursor.Fractional {
		last := position + float64(cfg.WindowSize-1)
		if math.IsInf(last, 0) || last < 0 || last > float64(written-1) {
			return 0, false, false
		}
		return position, true, true
	}

	rounded := math.Round(position)
	if rounded < 0 || rounded > float64(written-cfg.WindowSize) {
		return 0, false, false
	}
	return rounded, false, true
}

func consumedFor(start float64, fractional bool, windowSize int) int {
	if fractional {
		return int(math.Ceil(start)) + windowSize
	}
	return int(math.Round(start)) + windowSize
}

func (s *TimeStretchScheduler) readWindowLocked(start float64, fractional bool) []float64 {
	window := make([]float64, s.cfg.WindowSize)
	if !fractional {
		index := int(math.Round(start))
		copy(window, s.input[index:index+s.cfg.WindowSize])
		return window
	}

	for i := range window {
		position := start + float64(i)
		index := int(math.Floor(position))
		frac := position - float64(index)
		if frac < 1e-12 || index+1 >= len(s.input) {
			window[i] = s.input[index]
			continue
		}
		window[i] = s.input[index]*(1-frac) + s.input[index+1]*frac
	}
	return window
}

func (s *TimeStretchScheduler) dueLoopAnchorsLocked(produced int, done map[int]bool) []*anchorState {
	due := make([]*anchorState, 0)
	for id, a := range s.anchors {
		if !a.Loop || a.compensated || (done != nil && done[id]) {
			continue
		}
		if produced >= a.OutputPos {
			due = append(due, a)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].OutputPos == due[j].OutputPos {
			return due[i].ID < due[j].ID
		}
		return due[i].OutputPos < due[j].OutputPos
	})
	return due
}

func (s *TimeStretchScheduler) appendOutputLocked(value float64) {
	if s.outputLenLocked() >= s.cfg.MaxOutput {
		s.outHead++
		s.stats.Dropped++
	}
	s.out = append(s.out, value)
	s.compactOutputLocked()
}

func (s *TimeStretchScheduler) outputLenLocked() int {
	return len(s.out) - s.outHead
}

func (s *TimeStretchScheduler) compactOutputLocked() {
	if s.outHead == 0 {
		return
	}
	remaining := len(s.out) - s.outHead
	if s.outHead >= s.cfg.MaxOutput || s.outHead >= remaining {
		copy(s.out, s.out[s.outHead:])
		s.out = s.out[:remaining]
		s.outHead = 0
	}
}

func (s *TimeStretchScheduler) Pull(n int) []float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	if n <= 0 {
		return []float64{}
	}

	result := make([]float64, n)
	available := s.outputLenLocked()
	take := n
	if take > available {
		take = available
	}
	if take > 0 {
		copy(result, s.out[s.outHead:s.outHead+take])
		s.outHead += take
	}

	if s.outHead == len(s.out) {
		s.out = nil
		s.outHead = 0
	} else {
		s.compactOutputLocked()
	}
	return result
}

func (s *TimeStretchScheduler) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outputLenLocked()
}

func (s *TimeStretchScheduler) SetAnchor(id, outputPos int, loop bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if outputPos < 0 {
		return ErrInvalidAnchor
	}
	if _, exists := s.anchors[id]; exists {
		return ErrAnchorExists
	}
	s.anchors[id] = &anchorState{
		Anchor: Anchor{ID: id, OutputPos: outputPos, Loop: loop},
	}
	return nil
}

func (s *TimeStretchScheduler) AnchorOutput(id int) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.anchors[id]
	if !ok {
		return 0, false
	}
	return a.OutputPos, true
}

func (s *TimeStretchScheduler) Seek(sample float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if math.IsNaN(sample) || math.IsInf(sample, 0) || sample < 0 || sample > float64(len(s.input)) {
		return ErrSeekOutOfRange
	}

	s.out = nil
	s.outHead = 0
	s.prevTail = nil
	s.cursor = cursorState{
		Position:   sample,
		Fractional: sample != math.Trunc(sample),
	}
	s.activeRate = s.rate
	s.activeLocked = false

	s.stats.Windows = 0
	s.stats.Produced = 0
	s.stats.Consumed = 0
	s.stats.MaxDrift = 0
	return nil
}

func (s *TimeStretchScheduler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rate = 1
	s.activeRate = 1
	s.activeLocked = false
	s.cursor = cursorState{}
	s.input = nil
	s.prevTail = nil
	s.out = nil
	s.outHead = 0
	s.anchors = make(map[int]*anchorState)
	s.stats = SchedulerStats{}
}

func (s *TimeStretchScheduler) Stats() SchedulerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

type cursorSnapshot struct {
	Position     float64
	Compensation float64
	Fractional   bool
}

type anchorSnapshot struct {
	ID          int
	OutputPos   int
	Loop        bool
	Compensated bool
}

type snapshotPayload struct {
	Version      uint32
	Config       SchedulerConfig
	Rate         float64
	ActiveRate   float64
	ActiveLocked bool
	Cursor       cursorSnapshot
	Input        []float64
	PrevTail     []float64
	Output       []float64
	Anchors      []anchorSnapshot
	Stats        SchedulerStats
}

func (s *TimeStretchScheduler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	payload := snapshotPayload{
		Version:      snapshotVersion,
		Config:       s.cfg,
		Rate:         s.rate,
		ActiveRate:   s.activeRate,
		ActiveLocked: s.activeLocked,
		Cursor: cursorSnapshot{
			Position:     s.cursor.Position,
			Compensation: s.cursor.Compensation,
			Fractional:   s.cursor.Fractional,
		},
		Input:    append([]float64(nil), s.input...),
		PrevTail: append([]float64(nil), s.prevTail...),
		Output:   append([]float64(nil), s.out[s.outHead:]...),
		Stats:    s.stats,
	}
	payload.Anchors = make([]anchorSnapshot, 0, len(s.anchors))
	for _, a := range s.anchors {
		payload.Anchors = append(payload.Anchors, anchorSnapshot{
			ID:          a.ID,
			OutputPos:   a.OutputPos,
			Loop:        a.Loop,
			Compensated: a.compensated,
		})
	}
	s.mu.Unlock()

	sort.Slice(payload.Anchors, func(i, j int) bool {
		return payload.Anchors[i].ID < payload.Anchors[j].ID
	})

	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(payload); err != nil {
		return nil, err
	}
	body := encoded.Bytes()
	data := make([]byte, snapshotHeader+len(body))
	copy(data[:4], snapshotMagic[:])
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(body)))
	binary.LittleEndian.PutUint32(data[8:12], crc32.ChecksumIEEE(body))
	copy(data[snapshotHeader:], body)
	return data, nil
}

func (s *TimeStretchScheduler) Restore(data []byte) error {
	if len(data) < snapshotHeader || !bytes.Equal(data[:4], snapshotMagic[:]) {
		return ErrBadSnapshot
	}
	size := binary.LittleEndian.Uint32(data[4:8])
	if uint64(size) != uint64(len(data)-snapshotHeader) {
		return ErrBadSnapshot
	}
	body := data[snapshotHeader:]
	if crc32.ChecksumIEEE(body) != binary.LittleEndian.Uint32(data[8:12]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	decoder := gob.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Config != s.cfg || !configValid(payload.Config) {
		return ErrBadSnapshot
	}
	if !rateValid(payload.Rate) || !rateValid(payload.ActiveRate) {
		return ErrBadSnapshot
	}
	if math.IsNaN(payload.Cursor.Position) || math.IsInf(payload.Cursor.Position, 0) ||
		payload.Cursor.Position < 0 || math.IsNaN(payload.Cursor.Compensation) ||
		math.IsInf(payload.Cursor.Compensation, 0) {
		return ErrBadSnapshot
	}
	if payload.Stats.Windows < 0 || payload.Stats.Windows > payload.Config.MaxWindows ||
		payload.Stats.Produced < 0 || payload.Stats.Consumed < 0 ||
		payload.Stats.Dropped < 0 || payload.Stats.Compensations < 0 ||
		math.IsNaN(payload.Stats.MaxDrift) || math.IsInf(payload.Stats.MaxDrift, 0) ||
		payload.Stats.MaxDrift < 0 {
		return ErrBadSnapshot
	}
	hop := payload.Config.WindowSize - payload.Config.Overlap
	expectedProduced := payload.Stats.Windows * hop
	if hop != 0 && expectedProduced/hop != payload.Stats.Windows {
		return ErrBadSnapshot
	}
	if payload.Stats.Produced != expectedProduced {
		return ErrBadSnapshot
	}
	if payload.Stats.Consumed > len(payload.Input) {
		return ErrBadSnapshot
	}
	if len(payload.Output) > payload.Config.MaxOutput {
		return ErrBadSnapshot
	}
	if payload.Stats.Windows == 0 {
		if len(payload.PrevTail) != 0 {
			return ErrBadSnapshot
		}
	} else if len(payload.PrevTail) != payload.Config.Overlap {
		return ErrBadSnapshot
	}

	seen := make(map[int]bool, len(payload.Anchors))
	for _, a := range payload.Anchors {
		if a.OutputPos < 0 || seen[a.ID] || (!a.Loop && a.Compensated) {
			return ErrBadSnapshot
		}
		seen[a.ID] = true
	}

	anchors := make(map[int]*anchorState, len(payload.Anchors))
	for _, a := range payload.Anchors {
		anchors[a.ID] = &anchorState{
			Anchor:      Anchor{ID: a.ID, OutputPos: a.OutputPos, Loop: a.Loop},
			compensated: a.Compensated,
		}
	}

	s.mu.Lock()
	s.rate = payload.Rate
	s.activeRate = payload.ActiveRate
	s.activeLocked = payload.ActiveLocked
	s.cursor = cursorState{
		Position:     payload.Cursor.Position,
		Compensation: payload.Cursor.Compensation,
		Fractional:   payload.Cursor.Fractional,
	}
	s.input = payload.Input
	s.prevTail = payload.PrevTail
	s.out = payload.Output
	s.outHead = 0
	s.anchors = anchors
	s.stats = payload.Stats
	s.mu.Unlock()
	return nil
}

func AlignOffset(prev, next []float64, radius int) (int, error) {
	if radius < 0 {
		return 0, ErrInvalidSearchRadius
	}
	if len(prev) == 0 || len(next) == 0 {
		return 0, ErrEmptyWindow
	}

	// offset is the shift applied to next: next[i-offset] is compared with
	// prev[i]. Try shifts by distance from zero, negative before positive, so
	// exact ties naturally prefer the centre and then the smaller offset.
	maxDistance := radius
	if maxDistance > len(prev)-1 {
		maxDistance = len(prev) - 1
	}
	if maxDistance > len(next)-1 {
		maxDistance = len(next) - 1
	}

	bestOffset := 0
	bestScore := math.Inf(-1)
	evaluate := func(offset int) {
		start := 0
		if offset > start {
			start = offset
		}
		end := len(prev)
		nextEnd := len(next) + offset
		if nextEnd < end {
			end = nextEnd
		}
		if start >= end {
			return
		}
		score := 0.0
		for i := start; i < end; i++ {
			score += prev[i] * next[i-offset]
		}
		if score > bestScore {
			bestScore = score
			bestOffset = offset
		}
	}

	evaluate(0)
	for distance := 1; distance <= maxDistance; distance++ {
		evaluate(-distance)
		evaluate(distance)
	}
	return bestOffset, nil
}
