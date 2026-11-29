package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidListener  = errors.New("invalid listener")
	ErrInvalidSource    = errors.New("invalid source")
	ErrSourceExists     = errors.New("source already registered")
	ErrSourceLimit      = errors.New("source limit reached")
	ErrUnknownSource    = errors.New("unknown source")
	ErrInvalidOccluder  = errors.New("invalid occluder")
	ErrOccluderExists   = errors.New("occluder already registered")
	ErrOccluderLimit    = errors.New("occluder limit reached")
	ErrUnknownMaterial  = errors.New("unknown material")
	ErrInvalidMaterial  = errors.New("invalid material")
	ErrMaterialLimit    = errors.New("material limit reached")
	ErrInvalidBudget    = errors.New("invalid ray budget")
	ErrInvalidIDs       = errors.New("invalid source id list")
	ErrInvalidSmoothing = errors.New("invalid smoothing factor")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	MaxSources    = 32
	MaxOccluders  = 16
	MaxMaterials  = 8
	MaxRayBudget  = 64
	FullCutoffHz  = 20000.0
	FloorCutoffHz = 500.0
)

// Vec3 is a point or direction in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Box is an axis aligned occluder volume.
type Box struct {
	Min Vec3
	Max Vec3
}

// Material controls how strongly a hit occluder attenuates sound.
type Material struct {
	ID           string
	Attenuation  float64
	RefThickness float64
}

// Occlusion is the smoothed occlusion result for one source.
type Occlusion struct {
	SourceID    string
	Attenuation float64
	CutoffHz    float64
	Volume      float64
	Stale       bool
	Frame       int64
}

type sourceState struct {
	id        string
	pos       Vec3
	radius    float64
	smoothed  float64
	primed    bool
	last      Occlusion
	lastFrame int64
}

type occluderState struct {
	id         string
	box        Box
	materialID string
}

// SpatialAudioOccluder computes listener to source occlusion with a ray budget.
type SpatialAudioOccluder struct {
	listener   Vec3
	forward    Vec3
	sources    map[string]*sourceState
	order      []string
	occluders  []occluderState
	materials  map[string]Material
	budget     int
	alpha      float64
	frame      int64
	listenerOK bool
}

func NewSpatialAudioOccluder() *SpatialAudioOccluder {
	return &SpatialAudioOccluder{}
}

func (o *SpatialAudioOccluder) SetListener(pos Vec3, forward Vec3) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) AddSource(id string, pos Vec3, radius float64) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) MoveSource(id string, pos Vec3) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) SetMaterial(id string, m Material) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) AddOccluder(id string, box Box, materialID string) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) SetRayBudget(n int) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) SetSmoothing(alpha float64) error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) Query(sourceID string) (Occlusion, error) {
	return Occlusion{}, errNotImplemented
}

func (o *SpatialAudioOccluder) Batch(ids []string) (map[string]Occlusion, error) {
	return nil, errNotImplemented
}

func (o *SpatialAudioOccluder) Frame() int64 {
	return 0
}

func (o *SpatialAudioOccluder) Reset() error {
	return errNotImplemented
}

func (o *SpatialAudioOccluder) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (o *SpatialAudioOccluder) Restore(data []byte) error {
	return errNotImplemented
}
