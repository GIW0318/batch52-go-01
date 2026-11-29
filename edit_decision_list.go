package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	return "edit decision list invalid"
}

type EditDecisionList struct {
	cfg EDLConfig
}

func NewEditDecisionList(cfg EDLConfig) (*EditDecisionList, error) {
	return nil, errNotImplemented
}

func (e *EditDecisionList) Append(clip Clip) error {
	return errNotImplemented
}

func (e *EditDecisionList) Insert(index int, clip Clip) error {
	return errNotImplemented
}

func (e *EditDecisionList) Remove(index int) error {
	return errNotImplemented
}

func (e *EditDecisionList) SetTransition(index int, t Transition) error {
	return errNotImplemented
}

func (e *EditDecisionList) Splice(index int) error {
	return errNotImplemented
}

func (e *EditDecisionList) OutputFrameAt(outFrame int) (Placement, bool) {
	return Placement{}, false
}

func (e *EditDecisionList) SourceAt(outFrame int) (SourceFrame, bool) {
	return SourceFrame{}, false
}

func (e *EditDecisionList) AudioFrameAt(outFrame int) (int, bool) {
	return 0, false
}

func (e *EditDecisionList) Duration() int {
	return 0
}

func (e *EditDecisionList) Validate() error {
	return errNotImplemented
}

func (e *EditDecisionList) Placements() []Placement {
	return nil
}

func (e *EditDecisionList) ClipCount() int {
	return 0
}

func (e *EditDecisionList) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *EditDecisionList) Restore(data []byte) error {
	return errNotImplemented
}
