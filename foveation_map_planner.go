package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"time"
)

var (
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

	defaultTileBudget = 1 << 20
	hardMaxTiles      = 1 << 20
	defaultMaxLevels  = 64
	hardMaxLevels     = 4096
	jumpDistance      = 0.25
	snapshotVersion   = 1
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

type gazeSample struct {
	UV Vec2
	At time.Time
	OK bool
}

type eyeState struct {
	Gaze        gazeSample
	Map         Map
	HasMap      bool
	Frozen      bool
	Streak      []int
	LastGaze    Vec2
	HasLastGaze bool
}

// FoveationMapPlanner owns gaze samples, the level table and the last maps.
type FoveationMapPlanner struct {
	levels     []Level
	maxLevels  int
	tileBudget int

	hysteresis float64

	gazeTTL time.Duration
	now     time.Time
	nowSet  bool

	eyes      map[string]*eyeState
	usedTiles int
}

// NewFoveationMapPlanner returns an empty planner.
func NewFoveationMapPlanner() *FoveationMapPlanner {
	return &FoveationMapPlanner{
		maxLevels:  defaultMaxLevels,
		tileBudget: defaultTileBudget,
		eyes:       make(map[string]*eyeState, 2),
	}
}

func validEye(eye string) bool {
	return eye == EyeLeft || eye == EyeRight
}

func (p *FoveationMapPlanner) eyeState(eye string) *eyeState {
	if p.eyes == nil {
		p.eyes = make(map[string]*eyeState, 2)
	}
	st := p.eyes[eye]
	if st == nil {
		st = &eyeState{}
		p.eyes[eye] = st
	}
	return st
}

func validUV(uv Vec2) bool {
	return !math.IsNaN(uv.X) && !math.IsNaN(uv.Y) &&
		!math.IsInf(uv.X, 0) && !math.IsInf(uv.Y, 0) &&
		uv.X >= 0 && uv.X <= 1 && uv.Y >= 0 && uv.Y <= 1
}

func (p *FoveationMapPlanner) levelLimit() int {
	if p.maxLevels <= 0 {
		return 0
	}
	if p.maxLevels > hardMaxLevels {
		return hardMaxLevels
	}
	return p.maxLevels
}

func (p *FoveationMapPlanner) tileLimit() int {
	if p.tileBudget <= 0 {
		return 0
	}
	if p.tileBudget > hardMaxTiles {
		return hardMaxTiles
	}
	return p.tileBudget
}

func validateLevels(levels []Level, limit int) error {
	if len(levels) == 0 {
		return ErrInvalidLevels
	}
	if limit > 0 && len(levels) > limit {
		return ErrLevelLimit
	}
	for i, level := range levels {
		if level.Index != i {
			return ErrInvalidLevels
		}
		if math.IsNaN(level.Rate) || math.IsInf(level.Rate, 0) {
			return ErrInvalidLevels
		}
		if level.Rate <= 0 {
			return ErrInvalidLevels
		}
		if i > 0 && levels[i-1].Rate <= level.Rate {
			return ErrInvalidLevels
		}
	}
	return nil
}

// SetGaze records one gaze sample for an eye at a timestamp.
func (p *FoveationMapPlanner) SetGaze(eye string, uv Vec2, at time.Time) error {
	if !validEye(eye) {
		return ErrInvalidEye
	}
	if !validUV(uv) {
		return ErrInvalidGaze
	}
	st := p.eyeState(eye)
	st.Gaze = gazeSample{UV: uv, At: at, OK: true}
	return nil
}

// SetLevels replaces the shading rate level table.
func (p *FoveationMapPlanner) SetLevels(levels []Level) error {
	if err := validateLevels(levels, p.levelLimit()); err != nil {
		return err
	}
	p.levels = append([]Level(nil), levels...)
	return nil
}

func tileGrid(viewport Viewport) (int, int, bool) {
	if viewport.Width <= 0 || viewport.Height <= 0 || viewport.Tile <= 0 {
		return 0, 0, false
	}
	tilesX := (viewport.Width-1)/viewport.Tile + 1
	tilesY := (viewport.Height-1)/viewport.Tile + 1
	return tilesX, tilesY, true
}

func (p *FoveationMapPlanner) usableGaze(st *eyeState) (Vec2, bool) {
	if st == nil || !st.Gaze.OK {
		return Vec2{}, false
	}
	if p.gazeTTL > 0 {
		now := p.now
		if !p.nowSet {
			now = time.Now()
		}
		if now.Sub(st.Gaze.At) > p.gazeTTL {
			return Vec2{}, false
		}
	}
	return st.Gaze.UV, true
}

func gazeTileIndex(uv float64, pixels, tiles, tile int) int {
	if uv <= 0 {
		return 0
	}
	if uv >= 1 {
		return tiles - 1
	}
	index := int(math.Ceil(uv*float64(pixels)/float64(tile))) - 1
	if index < 0 {
		return 0
	}
	if index >= tiles {
		return tiles - 1
	}
	return index
}

func ringLevel(dx, dy, last int) int {
	ring := dx
	if dy > ring {
		ring = dy
	}
	if ring > last {
		return last
	}
	return ring
}

func cloneMap(m Map) Map {
	if m.Levels != nil {
		m.Levels = append([]int(nil), m.Levels...)
	}
	return m
}

// Build produces the tile table of one eye for a viewport.
func (p *FoveationMapPlanner) Build(eye string, viewport Viewport) (Map, error) {
	if !validEye(eye) {
		return Map{}, ErrInvalidEye
	}
	st := p.eyeState(eye)

	if st.Frozen {
		if !st.HasMap {
			return Map{}, ErrNoMap
		}
		p.usedTiles = len(st.Map.Levels)
		return cloneMap(st.Map), nil
	}

	if len(p.levels) == 0 {
		return Map{}, ErrNoLevels
	}

	tilesX, tilesY, ok := tileGrid(viewport)
	if !ok {
		return Map{}, ErrInvalidViewport
	}
	limit := p.tileLimit()
	if limit <= 0 {
		return Map{}, ErrInvalidBudget
	}
	if tilesX > limit || tilesY > limit || tilesX > limit/tilesY {
		return Map{}, ErrTileBudget
	}
	tileCount := tilesX * tilesY

	uv, ok := p.usableGaze(st)
	if !ok {
		return Map{}, ErrNoGaze
	}

	gazeX := gazeTileIndex(uv.X, viewport.Width, tilesX, viewport.Tile)
	gazeY := gazeTileIndex(uv.Y, viewport.Height, tilesY, viewport.Tile)

	gazeJumped := false
	if st.HasLastGaze {
		dx := uv.X - st.LastGaze.X
		dy := uv.Y - st.LastGaze.Y
		gazeJumped = dx*dx+dy*dy > jumpDistance*jumpDistance
	}

	compatible := st.HasMap &&
		st.Map.TilesX == tilesX &&
		st.Map.TilesY == tilesY &&
		st.Map.Tile == viewport.Tile &&
		len(st.Map.Levels) == tileCount
	prevLevels := st.Map.Levels
	prevStreak := st.Streak
	streakUsable := compatible && len(prevStreak) == tileCount

	lastLevel := len(p.levels) - 1
	levels := make([]int, tileCount)
	streak := make([]int, tileCount)
	for y := 0; y < tilesY; y++ {
		dy := y - gazeY
		if dy < 0 {
			dy = -dy
		}
		for x := 0; x < tilesX; x++ {
			dx := x - gazeX
			if dx < 0 {
				dx = -dx
			}
			desired := ringLevel(dx, dy, lastLevel)
			i := y*tilesX + x

			if !compatible {
				levels[i] = desired
				continue
			}

			prev := prevLevels[i]
			prevCount := 0
			if streakUsable {
				prevCount = prevStreak[i]
			}
			if gazeJumped {
				prevCount = 0
			}

			switch {
			case desired <= prev:
				levels[i] = desired
			case p.hysteresis > 0 && float64(desired-prev) <= p.hysteresis:
				levels[i] = prev
			default:
				prevCount++
				if prevCount >= MinDowngradeStreak {
					levels[i] = desired
				} else {
					levels[i] = prev
					streak[i] = prevCount
				}
			}
		}
	}

	st.Map = Map{
		Eye:    eye,
		TilesX: tilesX,
		TilesY: tilesY,
		Tile:   viewport.Tile,
		Levels: levels,
	}
	st.HasMap = true
	st.Streak = streak
	st.LastGaze = uv
	st.HasLastGaze = true
	p.usedTiles = tileCount

	return cloneMap(st.Map), nil
}

// Explain reports the level of one tile in the last built map.
func (p *FoveationMapPlanner) Explain(eye string, tile Tile) (Level, error) {
	if !validEye(eye) {
		return Level{}, ErrInvalidEye
	}
	st := p.eyes[eye]
	if st == nil || !st.HasMap {
		return Level{}, ErrNoMap
	}
	if tile.X < 0 || tile.Y < 0 || tile.X >= st.Map.TilesX || tile.Y >= st.Map.TilesY {
		return Level{}, ErrTileRange
	}
	index := st.Map.Levels[tile.Y*st.Map.TilesX+tile.X]
	if index < 0 || index >= len(p.levels) {
		if len(p.levels) == 0 {
			return Level{}, ErrNoLevels
		}
		return Level{}, ErrInvalidLevels
	}
	return p.levels[index], nil
}

// SetHysteresis sets the tile distance margin that resists downgrades.
func (p *FoveationMapPlanner) SetHysteresis(h float64) error {
	if math.IsNaN(h) || math.IsInf(h, 0) || h < 0 {
		return ErrInvalidMargin
	}
	p.hysteresis = h
	return nil
}

// Freeze keeps serving the last built map of an eye.
func (p *FoveationMapPlanner) Freeze(eye string) error {
	if !validEye(eye) {
		return ErrInvalidEye
	}
	p.eyeState(eye).Frozen = true
	return nil
}

// Resume lets an eye build new maps again.
func (p *FoveationMapPlanner) Resume(eye string) error {
	if !validEye(eye) {
		return ErrInvalidEye
	}
	p.eyeState(eye).Frozen = false
	return nil
}

// Budget reports the tile and level budgets.
func (p *FoveationMapPlanner) Budget() Budget {
	return Budget{
		MaxTiles:   p.tileBudget,
		UsedTiles:  p.usedTiles,
		MaxLevels:  p.maxLevels,
		UsedLevels: len(p.levels),
	}
}

// SetTileBudget caps how many tiles one map may contain.
func (p *FoveationMapPlanner) SetTileBudget(n int) error {
	if n <= 0 || n > hardMaxTiles {
		return ErrInvalidBudget
	}
	p.tileBudget = n
	return nil
}

// SetMaxLevels caps the size of the level table.
func (p *FoveationMapPlanner) SetMaxLevels(n int) error {
	if n <= 0 || n > hardMaxLevels || n < len(p.levels) {
		return ErrLevelLimit
	}
	p.maxLevels = n
	return nil
}

// SetGazeTTL sets how long a gaze sample stays usable.
func (p *FoveationMapPlanner) SetGazeTTL(d time.Duration) error {
	if d < 0 {
		return ErrInvalidGaze
	}
	p.gazeTTL = d
	return nil
}

// SetNow overrides the clock used for gaze expiry.
func (p *FoveationMapPlanner) SetNow(now time.Time) error {
	p.now = now
	p.nowSet = true
	return nil
}

type snapshotGaze struct {
	UV Vec2      `json:"uv"`
	At time.Time `json:"at"`
}

type snapshotEye struct {
	Gaze     *snapshotGaze `json:"gaze,omitempty"`
	Map      *Map          `json:"map,omitempty"`
	Frozen   bool          `json:"frozen"`
	Streak   []int         `json:"streak,omitempty"`
	LastGaze *Vec2         `json:"lastGaze,omitempty"`
}

type snapshotData struct {
	Version    int                    `json:"version"`
	Levels     []Level                `json:"levels"`
	MaxLevels  int                    `json:"maxLevels"`
	TileBudget int                    `json:"tileBudget"`
	Hysteresis float64                `json:"hysteresis"`
	GazeTTL    time.Duration          `json:"gazeTTL"`
	Now        time.Time              `json:"now"`
	NowSet     bool                   `json:"nowSet"`
	UsedTiles  int                    `json:"usedTiles"`
	Eyes       map[string]snapshotEye `json:"eyes"`
}

// Snapshot serialises gaze samples, levels and the last maps.
func (p *FoveationMapPlanner) Snapshot() ([]byte, error) {
	snap := snapshotData{
		Version:    snapshotVersion,
		MaxLevels:  p.maxLevels,
		TileBudget: p.tileBudget,
		Hysteresis: p.hysteresis,
		GazeTTL:    p.gazeTTL,
		Now:        p.now,
		NowSet:     p.nowSet,
		UsedTiles:  p.usedTiles,
		Eyes:       make(map[string]snapshotEye, len(p.eyes)),
	}
	if p.levels != nil {
		snap.Levels = append([]Level(nil), p.levels...)
	}
	for eye, st := range p.eyes {
		if st == nil {
			continue
		}
		entry := snapshotEye{Frozen: st.Frozen}
		if st.Gaze.OK {
			entry.Gaze = &snapshotGaze{UV: st.Gaze.UV, At: st.Gaze.At}
		}
		if st.HasMap {
			m := cloneMap(st.Map)
			entry.Map = &m
		}
		if st.Streak != nil {
			entry.Streak = append([]int(nil), st.Streak...)
		}
		if st.HasLastGaze {
			last := st.LastGaze
			entry.LastGaze = &last
		}
		snap.Eyes[eye] = entry
	}
	return json.Marshal(snap)
}

func decodeSnapshot(data []byte) (snapshotData, error) {
	var snap snapshotData
	if len(data) == 0 {
		return snap, ErrBadSnapshot
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&snap); err != nil {
		return snapshotData{}, ErrBadSnapshot
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return snapshotData{}, ErrBadSnapshot
	}
	return snap, nil
}

func validStreak(streak []int, tileCount int) bool {
	if len(streak) == 0 {
		return true
	}
	if len(streak) != tileCount {
		return false
	}
	for _, v := range streak {
		if v < 0 {
			return false
		}
	}
	return true
}

func validateSnapshotMap(eye string, m Map, levelCount, tileLimit int) bool {
	if !validEye(eye) || m.Eye != eye {
		return false
	}
	if m.TilesX <= 0 || m.TilesY <= 0 || m.Tile <= 0 {
		return false
	}
	if m.TilesX > tileLimit || m.TilesY > tileLimit || m.TilesX > tileLimit/m.TilesY {
		return false
	}
	tileCount := m.TilesX * m.TilesY
	if len(m.Levels) != tileCount {
		return false
	}
	for _, index := range m.Levels {
		if index < 0 || index >= levelCount {
			return false
		}
	}
	return true
}

// Restore replaces the planner contents from a snapshot payload.
func (p *FoveationMapPlanner) Restore(data []byte) error {
	snap, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snap.MaxLevels <= 0 || snap.MaxLevels > hardMaxLevels {
		return ErrBadSnapshot
	}
	if snap.TileBudget <= 0 || snap.TileBudget > hardMaxTiles {
		return ErrBadSnapshot
	}
	if math.IsNaN(snap.Hysteresis) || math.IsInf(snap.Hysteresis, 0) || snap.Hysteresis < 0 {
		return ErrBadSnapshot
	}
	if snap.GazeTTL < 0 || snap.UsedTiles < 0 {
		return ErrBadSnapshot
	}
	if len(snap.Levels) > 0 {
		if err := validateLevels(snap.Levels, snap.MaxLevels); err != nil {
			return ErrBadSnapshot
		}
	}

	newPlanner := NewFoveationMapPlanner()
	newPlanner.maxLevels = snap.MaxLevels
	newPlanner.tileBudget = snap.TileBudget
	newPlanner.hysteresis = snap.Hysteresis
	newPlanner.gazeTTL = snap.GazeTTL
	newPlanner.now = snap.Now
	newPlanner.nowSet = snap.NowSet
	newPlanner.usedTiles = snap.UsedTiles
	if snap.Levels != nil {
		newPlanner.levels = append([]Level(nil), snap.Levels...)
	}

	for eye, entry := range snap.Eyes {
		if !validEye(eye) {
			return ErrBadSnapshot
		}
		st := &eyeState{Frozen: entry.Frozen}
		if entry.Gaze != nil {
			if !validUV(entry.Gaze.UV) {
				return ErrBadSnapshot
			}
			st.Gaze = gazeSample{UV: entry.Gaze.UV, At: entry.Gaze.At, OK: true}
		}
		if entry.LastGaze != nil {
			if !validUV(*entry.LastGaze) {
				return ErrBadSnapshot
			}
			st.LastGaze = *entry.LastGaze
			st.HasLastGaze = true
		}
		if entry.Map != nil {
			if !validateSnapshotMap(eye, *entry.Map, len(snap.Levels), newPlanner.tileLimit()) {
				return ErrBadSnapshot
			}
			if !validStreak(entry.Streak, len(entry.Map.Levels)) {
				return ErrBadSnapshot
			}
			st.Map = cloneMap(*entry.Map)
			st.HasMap = true
			if entry.Streak != nil {
				st.Streak = append([]int(nil), entry.Streak...)
			}
			if st.Streak == nil {
				st.Streak = make([]int, len(entry.Map.Levels))
			}
		} else if len(entry.Streak) != 0 {
			return ErrBadSnapshot
		}
		newPlanner.eyes[eye] = st
	}

	*p = *newPlanner
	return nil
}
