package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// RhythmJudge aligns input events with chart notes and settles judgements.
type RhythmJudge struct {
}

func NewRhythmJudge() *RhythmJudge {
	return &RhythmJudge{}
}

func (r *RhythmJudge) LoadChart(chart Chart) error {
	return errNotImplemented
}

func (r *RhythmJudge) SetOffset(ms int) error {
	return errNotImplemented
}

func (r *RhythmJudge) Press(lane int, at int64) error {
	return errNotImplemented
}

func (r *RhythmJudge) Release(lane int, at int64) error {
	return errNotImplemented
}

func (r *RhythmJudge) Tick(now int64) ([]Judgement, error) {
	return nil, errNotImplemented
}

func (r *RhythmJudge) SetWindows(w Windows) error {
	return errNotImplemented
}

func (r *RhythmJudge) Combo() (int, int) {
	return 0, 0
}

func (r *RhythmJudge) Result() (Score, error) {
	return Score{}, errNotImplemented
}

func (r *RhythmJudge) Reset() error {
	return errNotImplemented
}

func (r *RhythmJudge) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *RhythmJudge) Restore(data []byte) error {
	return errNotImplemented
}
