package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig     = errors.New("invalid timeline config")
	ErrInvalidClip       = errors.New("invalid clip")
	ErrClipLimit         = errors.New("clip limit reached")
	ErrIndexOutOfRange   = errors.New("clip index out of range")
	ErrInvalidTransition = errors.New("invalid transition")
	ErrTransitionTooLong = errors.New("transition exceeds half of the shorter neighbour")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// EDLConfig fixes the clip budget and the gap policy used by Remove.
type EDLConfig struct {
	MaxClips int
	Ripple   bool
}

// Transition is attached to the clip that receives it.
type Transition struct {
	Kind   string
	Frames int
}

// Clip is one source range placed on the output timeline.
type Clip struct {
	ID         string
	SourceIn   int
	SourceOut  int
	RateNum    int
	RateDen    int
	Transition Transition
}

// Placement is the computed output span of one clip.
type Placement struct {
	ID       string
	OutStart int
	OutEnd   int
	Overlap  int
	Frames   int
}

// SourceFrame maps one output frame back to a clip and source frame.
type SourceFrame struct {
	ClipIndex   int
	SourceFrame int
}

// ValidationError reports the first offending clip index.
type ValidationError struct {
	Index  int
	Reason string
}

func (e *ValidationError) Error() string {
	return "edit decision list invalid: clip " + strings.TrimSpace(e.Reason)
}

// segment is either a live clip or a preserved gap left by Remove.
type segment struct {
	Clip *Clip `json:"clip,omitempty"`
	Gap  int   `json:"gap,omitempty"`
	live bool
}

type snapshotPayload struct {
	Config   EDLConfig `json:"config"`
	Segments []segment `json:"segments"`
}

type EditDecisionList struct {
	mu       sync.RWMutex
	cfg      EDLConfig
	segments []segment
}

func NewEditDecisionList(cfg EDLConfig) (*EditDecisionList, error) {
	if cfg.MaxClips <= 0 {
		return nil, ErrInvalidConfig
	}
	return &EditDecisionList{cfg: cfg, segments: make([]segment, 0)}, nil
}

func clipProblem(c Clip) string {
	if strings.TrimSpace(c.ID) == "" {
		return "clip id must not be blank"
	}
	if c.SourceOut <= c.SourceIn {
		return "source out must be greater than source in"
	}
	if c.RateNum <= 0 || c.RateDen <= 0 {
		return "rate numerator and denominator must be positive"
	}
	return ""
}

func outputFrames(c Clip) int {
	srcLen := c.SourceOut - c.SourceIn
	return (srcLen*c.RateDen + c.RateNum - 1) / c.RateNum
}

func transitionProblem(t Transition) string {
	if t.Frames < 0 {
		return "transition frames must not be negative"
	}
	if t.Frames > 0 && strings.EqualFold(t.Kind, "cut") {
		return "a cut must not carry transition frames"
	}
	return ""
}

// compute derives placements for every live clip and the full timeline
// extent (including preserved trailing gaps) from the current segments.
// Callers must hold e.mu (read lock is sufficient).
func (e *EditDecisionList) compute() ([]Placement, int) {
	placements := make([]Placement, 0, e.liveCount())
	cursor := 0
	for i := range e.segments {
		seg := &e.segments[i]
		if !seg.live {
			cursor += seg.Gap
			continue
		}
		c := seg.Clip
		frames := outputFrames(*c)
		overlap := 0
		if len(placements) > 0 && c.Transition.Frames > 0 {
			overlap = c.Transition.Frames
		}
		start := cursor - overlap
		end := start + frames
		placements = append(placements, Placement{
			ID:       c.ID,
			OutStart: start,
			OutEnd:   end,
			Overlap:  overlap,
			Frames:   frames,
		})
		cursor = end
	}
	return placements, cursor
}

// layout computes placements for every live clip from the current segments.
// Callers must hold e.mu (read lock is sufficient).
func (e *EditDecisionList) layout() []Placement {
	placements, _ := e.compute()
	return placements
}

func (e *EditDecisionList) liveCount() int {
	count := 0
	for i := range e.segments {
		if e.segments[i].live {
			count++
		}
	}
	return count
}

func (e *EditDecisionList) liveSegmentIndex(liveIndex int) int {
	seen := 0
	for i := range e.segments {
		if e.segments[i].live {
			if seen == liveIndex {
				return i
			}
			seen++
		}
	}
	return -1
}

// ownerPlacement returns the placement owning outFrame. Overlap frames belong
// to the later clip, so the last covering placement wins.
func ownerPlacement(placements []Placement, outFrame int) (Placement, bool) {
	var found Placement
	ok := false
	for _, p := range placements {
		if outFrame >= p.OutStart && outFrame < p.OutEnd {
			found = p
			ok = true
		}
	}
	return found, ok
}

func (e *EditDecisionList) Append(clip Clip) error {
	if reason := clipProblem(clip); reason != "" {
		return ErrInvalidClip
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.liveCount() >= e.cfg.MaxClips {
		return ErrClipLimit
	}
	if len(e.segments) > 0 && clip.Transition.Frames > 0 {
		prev := e.segments[len(e.segments)-1]
		if !prev.live {
			return ErrInvalidTransition
		}
		if err := validateIncoming(clip, *prev.Clip); err != nil {
			return err
		}
	}
	e.segments = append(e.segments, segment{Clip: &clip, live: true})
	return nil
}

func validateIncoming(incoming Clip, predecessor Clip) error {
	if reason := transitionProblem(incoming.Transition); reason != "" {
		return ErrInvalidTransition
	}
	if incoming.Transition.Frames == 0 {
		return nil
	}
	limit := min(outputFrames(incoming), outputFrames(predecessor)) / 2
	if incoming.Transition.Frames > limit {
		return ErrTransitionTooLong
	}
	return nil
}

func (e *EditDecisionList) Insert(index int, clip Clip) error {
	if reason := clipProblem(clip); reason != "" {
		return ErrInvalidClip
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	count := e.liveCount()
	if index < 0 || index > count {
		return ErrIndexOutOfRange
	}
	if count >= e.cfg.MaxClips {
		return ErrClipLimit
	}
	if index > 0 && clip.Transition.Frames > 0 {
		prevSegIdx := e.liveSegmentIndex(index - 1)
		prev := e.segments[prevSegIdx]
		if err := validateIncoming(clip, *prev.Clip); err != nil {
			return err
		}
	}

	segAt := -1
	if index < count {
		segAt = e.liveSegmentIndex(index)
	} else {
		segAt = len(e.segments)
	}
	inserted := segment{Clip: &clip, live: true}
	e.segments = append(e.segments, segment{})
	copy(e.segments[segAt+1:], e.segments[segAt:])
	e.segments[segAt] = inserted
	return nil
}

func (e *EditDecisionList) SetTransition(index int, t Transition) error {
	if reason := transitionProblem(t); reason != "" {
		return ErrInvalidTransition
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	segIdx := e.liveSegmentIndex(index)
	if segIdx <= 0 {
		return ErrIndexOutOfRange
	}
	prev := e.segments[segIdx-1]
	if !prev.live {
		return ErrInvalidTransition
	}
	target := e.segments[segIdx].Clip
	if t.Frames > 0 {
		limit := min(outputFrames(*target), outputFrames(*prev.Clip)) / 2
		if t.Frames > limit {
			return ErrTransitionTooLong
		}
	}
	target.Transition = t
	return nil
}

func (e *EditDecisionList) Remove(index int) error {
	return e.remove(index, e.cfg.Ripple)
}

func (e *EditDecisionList) Splice(index int) error {
	return e.remove(index, true)
}

func (e *EditDecisionList) remove(index int, ripple bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	segIdx := e.liveSegmentIndex(index)
	if segIdx < 0 {
		return ErrIndexOutOfRange
	}

	target := e.segments[segIdx]

	// A transition joins two adjacent live clips; removing either side
	// invalidates the incoming transition of the surviving neighbour.
	if segIdx+1 < len(e.segments) && e.segments[segIdx+1].live {
		e.segments[segIdx+1].Clip.Transition = Transition{}
	}

	if ripple {
		e.segments = append(e.segments[:segIdx], e.segments[segIdx+1:]...)
		return nil
	}

	frames := outputFrames(*target.Clip)
	gap := frames - target.Clip.Transition.Frames
	if gap < 0 {
		gap = 0
	}
	e.segments[segIdx] = segment{Gap: gap, live: false}
	return nil
}

func (e *EditDecisionList) OutputFrameAt(outFrame int) (Placement, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if outFrame < 0 {
		return Placement{}, false
	}
	return ownerPlacement(e.layout(), outFrame)
}

func (e *EditDecisionList) SourceAt(outFrame int) (SourceFrame, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if outFrame < 0 {
		return SourceFrame{}, false
	}
	placements := e.layout()
	owner, ok := ownerPlacement(placements, outFrame)
	if !ok {
		return SourceFrame{}, false
	}
	liveIndex := -1
	for i, p := range placements {
		if p == owner {
			liveIndex = i
			break
		}
	}
	clip := e.segments[e.liveSegmentIndex(liveIndex)].Clip
	offset := outFrame - owner.OutStart
	source := clip.SourceIn + offset*clip.RateNum/clip.RateDen
	return SourceFrame{ClipIndex: liveIndex, SourceFrame: source}, true
}

func (e *EditDecisionList) AudioFrameAt(outFrame int) (int, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if outFrame < 0 {
		return 0, false
	}
	placements := e.layout()
	owner, ok := ownerPlacement(placements, outFrame)
	if !ok {
		return 0, false
	}
	liveIndex := -1
	for i, p := range placements {
		if p == owner {
			liveIndex = i
			break
		}
	}
	clip := e.segments[e.liveSegmentIndex(liveIndex)].Clip
	offset := outFrame - owner.OutStart
	// Audio points are rounded to the nearest source sample, which can
	// diverge from the truncated video mapping by at most one frame.
	num := offset*clip.RateNum*2 + clip.RateDen
	audio := clip.SourceIn + num/(2*clip.RateDen)
	return audio, true
}

func (e *EditDecisionList) Duration() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_, end := e.compute()
	return end
}

func (e *EditDecisionList) Validate() error {
	e.mu.RLock()
	defer e.mu.RUnlock()

	placements := e.layout()
	liveIdx := 0
	for i := range e.segments {
		seg := &e.segments[i]
		if !seg.live {
			continue
		}
		c := seg.Clip
		if reason := clipProblem(*c); reason != "" {
			return &ValidationError{Index: liveIdx, Reason: reason}
		}
		if reason := transitionProblem(c.Transition); reason != "" {
			return &ValidationError{Index: liveIdx, Reason: reason}
		}
		if liveIdx == 0 && c.Transition.Frames > 0 {
			return &ValidationError{Index: liveIdx, Reason: "first clip must not carry an incoming transition"}
		}
		if c.Transition.Frames > 0 {
			if i == 0 || !e.segments[i-1].live {
				return &ValidationError{Index: liveIdx, Reason: "incoming transition requires a preceding live clip"}
			}
			prev := e.segments[i-1].Clip
			ownFrames := placements[liveIdx].Frames
			prevFrames := outputFrames(*prev)
			if c.Transition.Frames > min(ownFrames, prevFrames)/2 {
				return &ValidationError{Index: liveIdx, Reason: "transition exceeds half of the shorter neighbour"}
			}
			// The overlaps entering and leaving the predecessor must not
			// consume the whole predecessor; the clip carrying the new
			// transition owns the violation.
			if prev.Transition.Frames+c.Transition.Frames > prevFrames {
				return &ValidationError{Index: liveIdx, Reason: "incoming and outgoing transitions together exceed the preceding clip length"}
			}
		}
		liveIdx++
	}
	return nil
}

func (e *EditDecisionList) Placements() []Placement {
	e.mu.RLock()
	defer e.mu.RUnlock()
	placements := e.layout()
	out := make([]Placement, len(placements))
	copy(out, placements)
	return out
}

func (e *EditDecisionList) ClipCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.liveCount()
}

func (e *EditDecisionList) Snapshot() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	segments := make([]segment, len(e.segments))
	copy(segments, e.segments)
	payload := snapshotPayload{Config: e.cfg, Segments: segments}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (e *EditDecisionList) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Config.MaxClips <= 0 {
		return ErrBadSnapshot
	}

	segments := payload.Segments
	live := 0
	for i := range segments {
		seg := &segments[i]
		switch {
		case seg.Clip != nil:
			seg.live = true
			if clipProblem(*seg.Clip) != "" {
				return ErrBadSnapshot
			}
			live++
		case seg.Gap > 0:
			seg.live = false
		default:
			return ErrBadSnapshot
		}
	}
	if live > payload.Config.MaxClips {
		return ErrBadSnapshot
	}

	candidate := &EditDecisionList{cfg: payload.Config, segments: segments}
	if err := candidate.Validate(); err != nil {
		return ErrBadSnapshot
	}

	e.mu.Lock()
	e.cfg = payload.Config
	e.segments = segments
	e.mu.Unlock()
	return nil
}
