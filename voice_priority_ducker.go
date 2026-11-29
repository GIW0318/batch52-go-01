package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig    = errors.New("invalid ducker config")
	ErrInvalidBusID     = errors.New("invalid bus id")
	ErrInvalidBusKind   = errors.New("invalid bus kind")
	ErrBusExists        = errors.New("bus already registered")
	ErrBusLimit         = errors.New("bus limit reached")
	ErrUnknownBus       = errors.New("unknown bus")
	ErrInvalidRoute     = errors.New("invalid route")
	ErrInvalidDepth     = errors.New("ducking depth out of range")
	ErrRouteCycle       = errors.New("route would form a cycle")
	ErrInvalidPriority  = errors.New("invalid talker priority")
	ErrTalkerExists     = errors.New("talker already open")
	ErrTalkerLimit      = errors.New("talker limit reached")
	ErrUnknownTalker    = errors.New("talker is not open")
	ErrInvalidHold      = errors.New("invalid hold duration")
	ErrInvalidLimits    = errors.New("invalid limits")
	ErrInvalidFrames    = errors.New("invalid frame count")
	ErrFutureFrame      = errors.New("frame has not been processed yet")
	ErrFrameUnavailable = errors.New("frame is outside the gain history")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	BusVoice    = "voice"
	BusMusic    = "music"
	BusSFX      = "sfx"
	BusAmbience = "ambience"
)

// Config fixes the frame rate, the ducking gate and the three smoothing phases.
type Config struct {
	FrameRate     int
	GatePriority  int
	AttackFrames  int
	ReleaseFrames int
	HoldFrames    int
}

// Limits are the hard capacity and per frame change caps.
type Limits struct {
	MaxBuses   int
	MaxTalkers int
	MaxStep    float64
}

// Route is one sidechain ducking relation.
type Route struct {
	Source string
	Target string
	Depth  float64
}

// GainStep is the gain of one bus after one processed frame.
type GainStep struct {
	Frame int64
	BusID string
	Gain  float64
	Muted bool
}

// BusStatus is the current state of one bus.
type BusStatus struct {
	ID    string
	Kind  string
	Gain  float64
	Muted bool
}

type busState struct {
	kind     string
	gain     float64
	muted    bool
	holdLeft int
	history  []float64
}

type talkerState struct {
	busID    string
	priority int
	order    int
}

// VoicePriorityDucker computes per bus ducking gains from open talkers.
type VoicePriorityDucker struct {
	cfg     Config
	limits  Limits
	buses   map[string]*busState
	order   []string
	routes  []Route
	talkers map[string]talkerState
	opened  int
	cursor  int64
	seq     int
}

func NewVoicePriorityDucker(cfg Config) *VoicePriorityDucker {
	return &VoicePriorityDucker{cfg: cfg}
}

func (d *VoicePriorityDucker) AddBus(id string, kind string) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) SetRoute(src, dst string, depth float64) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) Routes() []Route {
	return nil
}

func (d *VoicePriorityDucker) OpenTalker(id string, priority int) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) CloseTalker(id string) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) SetHold(h time.Duration) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) SetLimits(l Limits) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) MuteBus(id string, muted bool) error {
	return errNotImplemented
}

func (d *VoicePriorityDucker) Gain(busID string, at int64) (float64, error) {
	return 0, errNotImplemented
}

func (d *VoicePriorityDucker) Process(frames int) ([]GainStep, error) {
	return nil, errNotImplemented
}

func (d *VoicePriorityDucker) Status(busID string) (BusStatus, error) {
	return BusStatus{}, errNotImplemented
}

func (d *VoicePriorityDucker) Frame() int64 {
	return 0
}

func (d *VoicePriorityDucker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *VoicePriorityDucker) Restore(data []byte) error {
	return errNotImplemented
}
