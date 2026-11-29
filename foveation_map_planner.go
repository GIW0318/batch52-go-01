package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidEye      = errors.New("invalid eye identifier")
	ErrInvalidGaze     = errors.New("invalid gaze sample")
	ErrInvalidLevels   = errors.New("invalid shading rate level table")
	ErrLevelLimit      = errors.New("shading rate level limit exceeded")
	ErrNoGaze          = errors.New("no usable gaze sample for the eye")
	ErrNoLevels        = errors.New("no shading rate levels configured")
	ErrInvalidViewport = errors.New("invalid viewport")
	ErrInvalidBudget   = errors.New("invalid tile budget")
	ErrTileBudget      = errors.New("viewport needs more tiles than the budget")
	ErrTileRange       = errors.New("tile is outside the last built map")
	ErrNoMap           = errors.New("no map has been built for the eye")
	ErrInvalidMargin   = errors.New("invalid hysteresis margin")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	// EyeLeft and EyeRight are the only supported eyes.
	EyeLeft  = "left"
	EyeRight = "right"
	// MinDowngradeStreak is how many consecutive builds a coarser level needs.
	MinDowngradeStreak = 2
)

// Vec2 is a normalised viewport coordinate, both axes in [0,1].
type Vec2 struct {
	X float64
	Y float64
}

// Level is one shading rate level; Index 0 is the sharpest.
type Level struct {
	Index int
	Rate  float64
}

// Viewport is the pixel size of one eye together with the tile edge.
type Viewport struct {
	Width  int
	Height int
	Tile   int
}

// Tile is one tile coordinate inside a built map.
type Tile struct {
	X int
	Y int
}

// Map is the per eye tile table; Levels is indexed by Y*TilesX+X.
type Map struct {
	Eye    string
	TilesX int
	TilesY int
	Tile   int
	Levels []int
}

// Budget reports the configured and last used tile and level counts.
type Budget struct {
	MaxTiles   int
	UsedTiles  int
	MaxLevels  int
	UsedLevels int
}

// FoveationMapPlanner owns gaze samples, the level table and the last maps.
type FoveationMapPlanner struct{}

// NewFoveationMapPlanner returns an empty planner.
func NewFoveationMapPlanner() *FoveationMapPlanner {
	return &FoveationMapPlanner{}
}

// SetGaze records one gaze sample for an eye at a timestamp.
func (p *FoveationMapPlanner) SetGaze(eye string, uv Vec2, at time.Time) error {
	return errNotImplemented
}

// SetLevels replaces the shading rate level table.
func (p *FoveationMapPlanner) SetLevels(levels []Level) error {
	return errNotImplemented
}

// Build produces the tile table of one eye for a viewport.
func (p *FoveationMapPlanner) Build(eye string, viewport Viewport) (Map, error) {
	return Map{}, errNotImplemented
}

// Explain reports the level of one tile in the last built map.
func (p *FoveationMapPlanner) Explain(eye string, tile Tile) (Level, error) {
	return Level{}, errNotImplemented
}

// SetHysteresis sets the tile distance margin that resists downgrades.
func (p *FoveationMapPlanner) SetHysteresis(h float64) error {
	return errNotImplemented
}

// Freeze keeps serving the last built map of an eye.
func (p *FoveationMapPlanner) Freeze(eye string) error {
	return errNotImplemented
}

// Resume lets an eye build new maps again.
func (p *FoveationMapPlanner) Resume(eye string) error {
	return errNotImplemented
}

// Budget reports the tile and level budgets.
func (p *FoveationMapPlanner) Budget() Budget {
	return Budget{}
}

// SetTileBudget caps how many tiles one map may contain.
func (p *FoveationMapPlanner) SetTileBudget(n int) error {
	return errNotImplemented
}

// SetMaxLevels caps the size of the level table.
func (p *FoveationMapPlanner) SetMaxLevels(n int) error {
	return errNotImplemented
}

// SetGazeTTL sets how long a gaze sample stays usable.
func (p *FoveationMapPlanner) SetGazeTTL(d time.Duration) error {
	return errNotImplemented
}

// SetNow overrides the clock used for gaze expiry.
func (p *FoveationMapPlanner) SetNow(now time.Time) error {
	return errNotImplemented
}

// Snapshot serialises gaze samples, levels and the last maps.
func (p *FoveationMapPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner contents from a snapshot payload.
func (p *FoveationMapPlanner) Restore(data []byte) error {
	return errNotImplemented
}
