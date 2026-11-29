package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSampleRate = errors.New("invalid sample rate")
	ErrInvalidGrid       = errors.New("invalid bar grid")
	ErrInvalidTheme      = errors.New("invalid theme")
	ErrDuplicateTheme    = errors.New("duplicate theme")
	ErrThemeLimit        = errors.New("theme limit reached")
	ErrLayerLimit        = errors.New("layer limit reached")
	ErrThemeNotFound     = errors.New("theme not found")
	ErrUnknownLayer      = errors.New("unknown layer")
	ErrNotPlaying        = errors.New("theme is not playing")
	ErrInvalidPosition   = errors.New("invalid playback position")
	ErrIntensityRange    = errors.New("intensity out of range")
	ErrInvalidStinger    = errors.New("invalid stinger")
	ErrStingerQueueFull  = errors.New("stinger queue full")
	ErrInvalidAdvance    = errors.New("invalid advance length")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	CmdThemeIn    = "theme_in"
	CmdThemeFade  = "theme_fade"
	CmdThemeOut   = "theme_out"
	CmdLayerOn    = "layer_on"
	CmdLayerOff   = "layer_off"
	CmdStingerIn  = "stinger_in"
	CmdStingerOut = "stinger_out"

	MaxThemes         = 4
	MaxLayersPerTheme = 4
	MaxStingerQueue   = 3
)

// BarGrid defines the musical grid in whole samples.
type BarGrid struct {
	BeatsPerBar    int
	SamplesPerBeat int64
}

// Layer is one intensity gated music layer.
type Layer struct {
	Name         string
	MinIntensity float64
}

// Theme is one adaptive music theme.
type Theme struct {
	ID       string
	Layers   []Layer
	TailBars int
}

// Stinger is one preemptive one shot cue.
type Stinger struct {
	ID            string
	Layer         string
	LengthSamples int64
}

// Command is one scheduled state transition at an absolute sample position.
type Command struct {
	Kind      string
	ThemeID   string
	Layer     string
	StingerID string
	AtSample  int64
	Gain      float64
	Phase     int64
}

// Status is the externally visible sequencer state.
type Status struct {
	ThemeID        string
	Playing        bool
	Clock          int64
	Bar            int64
	PositionInBar  int64
	Intensity      float64
	TargetLayers   []string
	ActiveLayers   []string
	StingerActive  bool
	QueuedStingers int
}

type layerState struct {
	minIntensity float64
	phase        int64
	active       bool
	muted        bool
}

type themeState struct {
	id       string
	layers   map[string]*layerState
	order    []string
	tailBars int
}

// MusicSegmentSequencer schedules layered bar aligned music transitions.
type MusicSegmentSequencer struct {
	sampleRate int
	grid       BarGrid
	themes     map[string]*themeState
	playing    string
	clock      int64
	intensity  float64
	targets    map[string]bool
	stingers   []Stinger
	pendingAt  int64
	pendingSet bool
}

func NewMusicSegmentSequencer(sampleRate int) *MusicSegmentSequencer {
	return &MusicSegmentSequencer{sampleRate: sampleRate}
}

func (s *MusicSegmentSequencer) SetBarGrid(g BarGrid) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) LoadTheme(t Theme) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) Play(themeID string, at int64) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) SetIntensity(themeID string, v float64) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) QueueStinger(st Stinger) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) Advance(samples int64) ([]Command, error) {
	return nil, errNotImplemented
}

func (s *MusicSegmentSequencer) MuteLayer(themeID, layer string, muted bool) error {
	return errNotImplemented
}

func (s *MusicSegmentSequencer) Status() Status {
	return Status{}
}

func (s *MusicSegmentSequencer) LayerPhase(themeID, layer string) int64 {
	return 0
}

func (s *MusicSegmentSequencer) Clock() int64 {
	return 0
}

func (s *MusicSegmentSequencer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (s *MusicSegmentSequencer) Restore(data []byte) error {
	return errNotImplemented
}
