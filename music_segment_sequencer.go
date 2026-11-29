package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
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

	snapshotVersion = 1
)

const maxInt64 = int64(^uint64(0) >> 1)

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

type pendingPlay struct {
	themeID string
	at      int64
}

type pendingIntensity struct {
	themeID string
	at      int64
}

type pendingFade struct {
	themeID string
	at      int64
}

type queuedStinger struct {
	stinger Stinger
	themeID string
}

type activeStinger struct {
	stinger   Stinger
	themeID   string
	startedAt int64
	endsAt    int64
}

// MusicSegmentSequencer schedules layered bar aligned music transitions.
// The public mutating API is serialized internally; callers must not issue
// overlapping logical writes from multiple goroutines.
type MusicSegmentSequencer struct {
	mu sync.Mutex

	sampleRate int
	grid       BarGrid
	barLen     int64
	themes     map[string]*themeState
	order      []string

	selected string
	playing  string
	clock    int64

	intensity float64
	targets   map[string]bool

	pendingPlay      *pendingPlay
	pendingIntensity *pendingIntensity
	pendingMutes     map[string]map[string]bool
	muteAt           int64
	fades            []pendingFade
	deferred         []Command

	stingers      []queuedStinger
	activeStinger *activeStinger
}

func NewMusicSegmentSequencer(sampleRate int) *MusicSegmentSequencer {
	return &MusicSegmentSequencer{
		sampleRate: sampleRate,
		themes:     make(map[string]*themeState),
		targets:    make(map[string]bool),
	}
}

func (s *MusicSegmentSequencer) SetBarGrid(g BarGrid) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	barLen, ok := gridLength(g)
	if !ok {
		return ErrInvalidGrid
	}
	if s.sampleRate <= 0 {
		return ErrInvalidSampleRate
	}

	s.grid = g
	s.barLen = barLen
	for _, th := range s.themes {
		for _, name := range th.order {
			th.layers[name].phase %= barLen
		}
	}
	return nil
}

func (s *MusicSegmentSequencer) LoadTheme(t Theme) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(t.ID) == "" || len(t.Layers) == 0 {
		return ErrInvalidTheme
	}
	if len(t.Layers) > MaxLayersPerTheme {
		return ErrLayerLimit
	}

	seenLayers := make(map[string]bool, len(t.Layers))
	for _, l := range t.Layers {
		name := strings.TrimSpace(l.Name)
		if name == "" || seenLayers[name] {
			return ErrInvalidTheme
		}
		seenLayers[name] = true
	}
	if _, exists := s.themes[t.ID]; exists {
		return ErrDuplicateTheme
	}
	if len(s.themes) >= MaxThemes {
		return ErrThemeLimit
	}

	th := &themeState{
		id:       t.ID,
		layers:   make(map[string]*layerState, len(t.Layers)),
		order:    make([]string, 0, len(t.Layers)),
		tailBars: t.TailBars,
	}
	if th.tailBars < 0 {
		th.tailBars = 0
	}
	for _, l := range t.Layers {
		th.layers[l.Name] = &layerState{minIntensity: l.MinIntensity}
		th.order = append(th.order, l.Name)
	}
	s.themes[t.ID] = th
	s.order = append(s.order, t.ID)
	return nil
}

func (s *MusicSegmentSequencer) Play(themeID string, at int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if at < 0 || at < s.clock {
		return ErrInvalidPosition
	}
	if _, ok := s.themes[themeID]; !ok {
		return ErrThemeNotFound
	}
	if s.barLen <= 0 {
		return ErrInvalidGrid
	}
	start, ok := alignToBar(at, s.barLen)
	if !ok {
		return ErrInvalidPosition
	}

	s.flushDue()
	s.selected = themeID
	s.pendingPlay = &pendingPlay{themeID: themeID, at: start}
	return nil
}

func (s *MusicSegmentSequencer) SetIntensity(themeID string, v float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.themes[themeID]; !ok {
		return ErrThemeNotFound
	}
	if math.IsNaN(v) || v < 0 || v > 1 {
		return ErrIntensityRange
	}
	if themeID == "" || s.selected != themeID {
		return ErrNotPlaying
	}
	if s.barLen <= 0 {
		return ErrInvalidGrid
	}

	s.flushDue()
	s.intensity = v
	s.pendingIntensity = &pendingIntensity{
		themeID: themeID,
		at:      s.nextBarAfter(s.clock),
	}
	return nil
}

func (s *MusicSegmentSequencer) QueueStinger(st Stinger) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(st.ID) == "" || st.LengthSamples <= 0 {
		return ErrInvalidStinger
	}

	themeID := s.selected
	if themeID == "" {
		themeID = s.playing
	}
	if themeID == "" {
		return ErrNotPlaying
	}
	th := s.themes[themeID]
	if th == nil {
		return ErrThemeNotFound
	}
	if _, ok := th.layers[st.Layer]; !ok {
		return ErrUnknownLayer
	}
	if len(s.stingers) >= MaxStingerQueue {
		return ErrStingerQueueFull
	}

	s.stingers = append(s.stingers, queuedStinger{stinger: st, themeID: themeID})
	return nil
}

func (s *MusicSegmentSequencer) Advance(samples int64) ([]Command, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if samples <= 0 {
		return nil, ErrInvalidAdvance
	}
	if s.barLen <= 0 {
		return nil, ErrInvalidGrid
	}
	if s.clock > maxInt64-samples {
		return nil, ErrInvalidAdvance
	}

	end := s.clock + samples
	cmds := append([]Command(nil), s.deferred...)
	s.deferred = nil

	for {
		s.processAt(s.clock, &cmds)

		next := s.nextEventAfter(s.clock, end)
		if next >= end {
			s.advancePhases(end - s.clock)
			s.clock = end
			break
		}

		s.advancePhases(next - s.clock)
		s.clock = next
	}

	sort.SliceStable(cmds, func(i, j int) bool {
		return cmds[i].AtSample < cmds[j].AtSample
	})
	return cmds, nil
}

func (s *MusicSegmentSequencer) MuteLayer(themeID, layer string, muted bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	th := s.themes[themeID]
	if th == nil {
		return ErrThemeNotFound
	}
	if _, ok := th.layers[layer]; !ok {
		return ErrUnknownLayer
	}
	if s.barLen <= 0 {
		return ErrInvalidGrid
	}

	s.flushDue()
	if s.pendingMutes == nil {
		s.pendingMutes = make(map[string]map[string]bool)
		s.muteAt = s.nextBarAfter(s.clock)
	}
	if s.pendingMutes[themeID] == nil {
		s.pendingMutes[themeID] = make(map[string]bool)
	}
	s.pendingMutes[themeID][layer] = muted
	return nil
}

func (s *MusicSegmentSequencer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := Status{
		ThemeID:        s.playing,
		Playing:        s.playing != "",
		Clock:          s.clock,
		Intensity:      s.intensity,
		StingerActive:  s.activeStinger != nil,
		QueuedStingers: len(s.stingers),
	}
	if s.barLen > 0 {
		st.Bar = s.clock / s.barLen
		st.PositionInBar = s.clock % s.barLen
	}
	if th := s.themes[s.playing]; th != nil {
		for _, name := range th.order {
			l := th.layers[name]
			if s.targets[name] {
				st.TargetLayers = append(st.TargetLayers, name)
			}
			if l.active && !l.muted {
				st.ActiveLayers = append(st.ActiveLayers, name)
			}
		}
	}
	return st
}

func (s *MusicSegmentSequencer) LayerPhase(themeID, layer string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	if th := s.themes[themeID]; th != nil {
		if l := th.layers[layer]; l != nil {
			return l.phase
		}
	}
	return 0
}

func (s *MusicSegmentSequencer) Clock() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *MusicSegmentSequencer) processAt(at int64, cmds *[]Command) {
	playDue := s.pendingPlay != nil && s.pendingPlay.at <= at
	intensityDue := s.pendingIntensity != nil && s.pendingIntensity.at <= at
	mutesDue := len(s.pendingMutes) > 0 && s.muteAt <= at

	var play pendingPlay
	switching := false
	if playDue {
		play = *s.pendingPlay
		switching = play.themeID != s.playing
	}

	// The old theme is faded before the incoming theme is announced. This is
	// the same-boundary order required by the adaptive music contract.
	if switching && s.playing != "" {
		s.emit(cmds, CmdThemeFade, s.playing, "", "", 0)
	}

	if len(s.fades) > 0 {
		kept := s.fades[:0]
		for _, f := range s.fades {
			if f.at <= at {
				if f.themeID == s.playing {
					continue
				}
				s.markThemeInactive(f.themeID)
				s.emit(cmds, CmdThemeOut, f.themeID, "", "", 0)
			} else {
				kept = append(kept, f)
			}
		}
		s.fades = kept
	}

	if mutesDue {
		s.applyPendingMutes()
	}

	immediateOut := ""
	if playDue {
		if switching {
			// Re-entering a theme supersedes any tail still pending from its
			// previous run. Its old tail has already had its fade command.
			if len(s.fades) > 0 {
				kept := s.fades[:0]
				for _, f := range s.fades {
					if f.themeID != play.themeID {
						kept = append(kept, f)
					}
				}
				s.fades = kept
			}

			oldID := s.playing
			if oldID != "" {
				tail := int64(0)
				if old := s.themes[oldID]; old != nil {
					tail = int64(old.tailBars)
				}
				outAt, ok := addBars(at, tail, s.barLen)
				if !ok {
					outAt = maxInt64
				}
				if outAt <= at {
					immediateOut = oldID
				} else {
					s.fades = append(s.fades, pendingFade{themeID: oldID, at: outAt})
				}
			}

			s.enterTheme(play.themeID, cmds)
			s.playing = play.themeID
			s.selected = play.themeID
		} else if intensityDue || mutesDue {
			s.reconcileLayers(cmds)
		}
		s.pendingPlay = nil
	} else {
		reconcile := mutesDue
		if intensityDue && s.pendingIntensity.themeID == s.playing {
			reconcile = true
		}
		if reconcile && s.playing != "" {
			s.reconcileLayers(cmds)
		}
	}

	if intensityDue {
		s.pendingIntensity = nil
	}

	if immediateOut != "" {
		s.markThemeInactive(immediateOut)
		s.emit(cmds, CmdThemeOut, immediateOut, "", "", 0)
	}

	if s.activeStinger != nil && s.activeStinger.endsAt <= at {
		s.emit(cmds, CmdStingerOut, s.activeStinger.themeID, s.activeStinger.stinger.Layer, s.activeStinger.stinger.ID, 0)
		s.activeStinger = nil
	}

	if s.barLen > 0 && at%s.barLen == 0 && s.activeStinger == nil && len(s.stingers) > 0 {
		s.startNextStinger(at, cmds)
	}
}

func (s *MusicSegmentSequencer) flushDue() {
	// A play request due at the current boundary is intentionally left for
	// Advance. This lets a subsequent SetIntensity call at the same sample be
	// reflected by the initial layer selection.
	play := s.pendingPlay
	if play != nil && play.at <= s.clock {
		s.pendingPlay = nil
	}
	s.processAt(s.clock, &s.deferred)
	if play != nil && play.at <= s.clock {
		s.pendingPlay = play
	}
}

func (s *MusicSegmentSequencer) enterTheme(themeID string, cmds *[]Command) {
	th := s.themes[themeID]
	if th == nil {
		return
	}

	for _, name := range th.order {
		l := th.layers[name]
		l.phase = 0
		l.active = false
	}

	s.targets = s.targetSet(th)
	s.emit(cmds, CmdThemeIn, themeID, "", "", 1)
	for _, name := range th.order {
		l := th.layers[name]
		if s.targets[name] && !l.muted {
			l.active = true
			s.emit(cmds, CmdLayerOn, themeID, name, "", 1)
		}
	}
}

func (s *MusicSegmentSequencer) reconcileLayers(cmds *[]Command) {
	th := s.themes[s.playing]
	if th == nil {
		return
	}

	s.targets = s.targetSet(th)
	for _, name := range th.order {
		l := th.layers[name]
		desired := s.targets[name] && !l.muted
		if desired && !l.active {
			l.active = true
			s.emit(cmds, CmdLayerOn, s.playing, name, "", 1)
		} else if !desired && l.active {
			l.active = false
			s.emit(cmds, CmdLayerOff, s.playing, name, "", 0)
		}
	}
}

func (s *MusicSegmentSequencer) targetSet(th *themeState) map[string]bool {
	targets := make(map[string]bool, len(th.order))
	for _, name := range th.order {
		if th.layers[name].minIntensity <= s.intensity {
			targets[name] = true
		}
	}
	return targets
}

func (s *MusicSegmentSequencer) markThemeInactive(themeID string) {
	th := s.themes[themeID]
	if th == nil {
		return
	}
	for _, name := range th.order {
		th.layers[name].active = false
	}
}

func (s *MusicSegmentSequencer) applyPendingMutes() {
	for _, themeID := range s.order {
		layers := s.pendingMutes[themeID]
		if len(layers) == 0 {
			continue
		}
		th := s.themes[themeID]
		if th == nil {
			continue
		}
		for _, name := range th.order {
			if muted, ok := layers[name]; ok {
				th.layers[name].muted = muted
			}
		}
	}
	s.pendingMutes = nil
	s.muteAt = 0
}

func (s *MusicSegmentSequencer) startNextStinger(at int64, cmds *[]Command) {
	q := s.stingers[0]
	s.stingers = s.stingers[1:]
	if len(s.stingers) == 0 {
		s.stingers = nil
	}

	endsAt := maxInt64
	if q.stinger.LengthSamples <= maxInt64-at {
		endsAt = at + q.stinger.LengthSamples
	}
	s.activeStinger = &activeStinger{
		stinger:   q.stinger,
		themeID:   q.themeID,
		startedAt: at,
		endsAt:    endsAt,
	}
	s.emit(cmds, CmdStingerIn, q.themeID, q.stinger.Layer, q.stinger.ID, 1)
}

func (s *MusicSegmentSequencer) emit(cmds *[]Command, kind, themeID, layer, stingerID string, gain float64) {
	phase := int64(0)
	if s.barLen > 0 {
		phase = s.clock % s.barLen
	}
	if layer != "" {
		if th := s.themes[themeID]; th != nil {
			if l := th.layers[layer]; l != nil {
				phase = l.phase
			}
		}
	}
	*cmds = append(*cmds, Command{
		Kind:      kind,
		ThemeID:   themeID,
		Layer:     layer,
		StingerID: stingerID,
		AtSample:  s.clock,
		Gain:      gain,
		Phase:     phase,
	})
}

func (s *MusicSegmentSequencer) nextEventAfter(now, end int64) int64 {
	next := end
	consider := func(at int64) {
		if at > now && at < next {
			next = at
		}
	}

	if s.pendingPlay != nil {
		consider(s.pendingPlay.at)
	}
	if s.pendingIntensity != nil {
		consider(s.pendingIntensity.at)
	}
	if len(s.pendingMutes) > 0 {
		consider(s.muteAt)
	}
	for _, f := range s.fades {
		consider(f.at)
	}
	if s.activeStinger != nil {
		consider(s.activeStinger.endsAt)
	} else if len(s.stingers) > 0 {
		consider(s.nextBarAfter(now))
	}
	return next
}

func (s *MusicSegmentSequencer) nextBarAfter(at int64) int64 {
	if s.barLen <= 0 {
		return at
	}
	q := at / s.barLen
	if at > maxInt64-s.barLen {
		return maxInt64
	}
	return (q + 1) * s.barLen
}

func (s *MusicSegmentSequencer) advancePhases(samples int64) {
	if samples <= 0 || s.barLen <= 0 {
		return
	}
	delta := samples % s.barLen
	if delta == 0 {
		return
	}
	for _, th := range s.themes {
		for _, name := range th.order {
			l := th.layers[name]
			limit := s.barLen - delta
			if l.phase >= limit {
				l.phase -= limit
			} else {
				l.phase += delta
			}
		}
	}
}

func gridLength(g BarGrid) (int64, bool) {
	if g.BeatsPerBar <= 0 || g.SamplesPerBeat <= 0 {
		return 0, false
	}
	beats := int64(g.BeatsPerBar)
	if beats > maxInt64/g.SamplesPerBeat {
		return 0, false
	}
	return beats * g.SamplesPerBeat, true
}

func alignToBar(at, barLen int64) (int64, bool) {
	if at < 0 || barLen <= 0 {
		return 0, false
	}
	bar := at / barLen
	if at%barLen != 0 {
		if bar >= maxInt64/barLen {
			return 0, false
		}
		bar++
	}
	if bar > maxInt64/barLen {
		return 0, false
	}
	return bar * barLen, true
}

func addBars(at, bars, barLen int64) (int64, bool) {
	if bars <= 0 {
		return at, true
	}
	if bars > maxInt64/barLen {
		return 0, false
	}
	delta := bars * barLen
	if delta > maxInt64-at {
		return 0, false
	}
	return at + delta, true
}

type snapshotData struct {
	Version          int                   `json:"version"`
	SampleRate       int                   `json:"sample_rate"`
	Grid             BarGrid               `json:"grid"`
	Themes           []snapshotTheme       `json:"themes"`
	Selected         string                `json:"selected"`
	Playing          string                `json:"playing"`
	Clock            int64                 `json:"clock"`
	Intensity        float64               `json:"intensity"`
	Targets          []string              `json:"targets"`
	PendingPlay      *snapshotPendingPlay  `json:"pending_play,omitempty"`
	PendingIntensity *snapshotIntensity    `json:"pending_intensity,omitempty"`
	PendingMutes     []snapshotPendingMute `json:"pending_mutes,omitempty"`
	MuteAt           int64                 `json:"mute_at,omitempty"`
	Fades            []snapshotFade        `json:"fades,omitempty"`
	Deferred         []Command             `json:"deferred,omitempty"`
	Stingers         []snapshotStinger     `json:"stingers,omitempty"`
	ActiveStinger    *snapshotActive       `json:"active_stinger,omitempty"`
}

type snapshotTheme struct {
	ID       string          `json:"id"`
	TailBars int             `json:"tail_bars"`
	Layers   []snapshotLayer `json:"layers"`
}

type snapshotLayer struct {
	Name         string  `json:"name"`
	MinIntensity float64 `json:"min_intensity"`
	Phase        int64   `json:"phase"`
	Active       bool    `json:"active"`
	Muted        bool    `json:"muted"`
}

type snapshotPendingPlay struct {
	ThemeID string `json:"theme_id"`
	At      int64  `json:"at"`
}

type snapshotIntensity struct {
	ThemeID string `json:"theme_id"`
	At      int64  `json:"at"`
}

type snapshotPendingMute struct {
	ThemeID string `json:"theme_id"`
	Layer   string `json:"layer"`
	Muted   bool   `json:"muted"`
}

type snapshotFade struct {
	ThemeID string `json:"theme_id"`
	At      int64  `json:"at"`
}

type snapshotStinger struct {
	ID            string `json:"id"`
	Layer         string `json:"layer"`
	LengthSamples int64  `json:"length_samples"`
	ThemeID       string `json:"theme_id"`
}

type snapshotActive struct {
	Stinger   snapshotStinger `json:"stinger"`
	StartedAt int64           `json:"started_at"`
	EndsAt    int64           `json:"ends_at"`
}

func (s *MusicSegmentSequencer) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := snapshotData{
		Version:    snapshotVersion,
		SampleRate: s.sampleRate,
		Grid:       s.grid,
		Selected:   s.selected,
		Playing:    s.playing,
		Clock:      s.clock,
		Intensity:  s.intensity,
		Targets:    s.orderedTargets(),
		MuteAt:     s.muteAt,
	}

	for _, themeID := range s.order {
		th := s.themes[themeID]
		if th == nil {
			continue
		}
		st := snapshotTheme{ID: th.id, TailBars: th.tailBars}
		for _, name := range th.order {
			l := th.layers[name]
			st.Layers = append(st.Layers, snapshotLayer{
				Name:         name,
				MinIntensity: l.minIntensity,
				Phase:        l.phase,
				Active:       l.active,
				Muted:        l.muted,
			})
		}
		snap.Themes = append(snap.Themes, st)
	}

	if s.pendingPlay != nil {
		snap.PendingPlay = &snapshotPendingPlay{ThemeID: s.pendingPlay.themeID, At: s.pendingPlay.at}
	}
	if s.pendingIntensity != nil {
		snap.PendingIntensity = &snapshotIntensity{ThemeID: s.pendingIntensity.themeID, At: s.pendingIntensity.at}
	}
	for _, themeID := range s.order {
		layers := s.pendingMutes[themeID]
		th := s.themes[themeID]
		if th == nil || len(layers) == 0 {
			continue
		}
		for _, name := range th.order {
			if muted, ok := layers[name]; ok {
				snap.PendingMutes = append(snap.PendingMutes, snapshotPendingMute{
					ThemeID: themeID,
					Layer:   name,
					Muted:   muted,
				})
			}
		}
	}
	for _, f := range s.fades {
		snap.Fades = append(snap.Fades, snapshotFade{ThemeID: f.themeID, At: f.at})
	}
	snap.Deferred = append(snap.Deferred, s.deferred...)
	for _, q := range s.stingers {
		snap.Stingers = append(snap.Stingers, snapshotFromQueued(q))
	}
	if s.activeStinger != nil {
		snap.ActiveStinger = &snapshotActive{
			Stinger:   snapshotFromQueued(queuedStinger{stinger: s.activeStinger.stinger, themeID: s.activeStinger.themeID}),
			StartedAt: s.activeStinger.startedAt,
			EndsAt:    s.activeStinger.endsAt,
		}
	}

	data, err := json.Marshal(&snap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (s *MusicSegmentSequencer) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&snap); err != nil {
		return err
	}

	restored := NewMusicSegmentSequencer(snap.SampleRate)
	restored.grid = snap.Grid
	restored.barLen, _ = gridLength(snap.Grid)
	restored.selected = snap.Selected
	restored.playing = snap.Playing
	restored.clock = snap.Clock
	restored.intensity = snap.Intensity
	restored.targets = make(map[string]bool, len(snap.Targets))
	for _, name := range snap.Targets {
		restored.targets[name] = true
	}

	for _, st := range snap.Themes {
		th := &themeState{
			id:       st.ID,
			layers:   make(map[string]*layerState, len(st.Layers)),
			order:    make([]string, 0, len(st.Layers)),
			tailBars: st.TailBars,
		}
		for _, l := range st.Layers {
			th.layers[l.Name] = &layerState{
				minIntensity: l.MinIntensity,
				phase:        l.Phase,
				active:       l.Active,
				muted:        l.Muted,
			}
			th.order = append(th.order, l.Name)
		}
		restored.themes[st.ID] = th
		restored.order = append(restored.order, st.ID)
	}

	if snap.PendingPlay != nil {
		restored.pendingPlay = &pendingPlay{themeID: snap.PendingPlay.ThemeID, at: snap.PendingPlay.At}
	}
	if snap.PendingIntensity != nil {
		restored.pendingIntensity = &pendingIntensity{themeID: snap.PendingIntensity.ThemeID, at: snap.PendingIntensity.At}
	}
	if len(snap.PendingMutes) > 0 {
		restored.pendingMutes = make(map[string]map[string]bool)
		restored.muteAt = snap.MuteAt
		for _, m := range snap.PendingMutes {
			if restored.pendingMutes[m.ThemeID] == nil {
				restored.pendingMutes[m.ThemeID] = make(map[string]bool)
			}
			restored.pendingMutes[m.ThemeID][m.Layer] = m.Muted
		}
	}
	for _, f := range snap.Fades {
		restored.fades = append(restored.fades, pendingFade{themeID: f.ThemeID, at: f.At})
	}
	restored.deferred = append(restored.deferred, snap.Deferred...)
	for _, st := range snap.Stingers {
		restored.stingers = append(restored.stingers, queuedFromSnapshot(st))
	}
	if snap.ActiveStinger != nil {
		restored.activeStinger = &activeStinger{
			stinger:   queuedFromSnapshot(snap.ActiveStinger.Stinger).stinger,
			themeID:   snap.ActiveStinger.Stinger.ThemeID,
			startedAt: snap.ActiveStinger.StartedAt,
			endsAt:    snap.ActiveStinger.EndsAt,
		}
	}

	s.sampleRate = restored.sampleRate
	s.grid = restored.grid
	s.barLen = restored.barLen
	s.themes = restored.themes
	s.order = restored.order
	s.selected = restored.selected
	s.playing = restored.playing
	s.clock = restored.clock
	s.intensity = restored.intensity
	s.targets = restored.targets
	s.pendingPlay = restored.pendingPlay
	s.pendingIntensity = restored.pendingIntensity
	s.pendingMutes = restored.pendingMutes
	s.muteAt = restored.muteAt
	s.fades = restored.fades
	s.deferred = restored.deferred
	s.stingers = restored.stingers
	s.activeStinger = restored.activeStinger
	return nil
}

func (s *MusicSegmentSequencer) orderedTargets() []string {
	th := s.themes[s.playing]
	if th == nil {
		return nil
	}
	var targets []string
	for _, name := range th.order {
		if s.targets[name] {
			targets = append(targets, name)
		}
	}
	return targets
}

func snapshotFromQueued(q queuedStinger) snapshotStinger {
	return snapshotStinger{
		ID:            q.stinger.ID,
		Layer:         q.stinger.Layer,
		LengthSamples: q.stinger.LengthSamples,
		ThemeID:       q.themeID,
	}
}

func queuedFromSnapshot(st snapshotStinger) queuedStinger {
	return queuedStinger{
		stinger: Stinger{ID: st.ID, Layer: st.Layer, LengthSamples: st.LengthSamples},
		themeID: st.ThemeID,
	}
}

func validateSnapshot(snap *snapshotData) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
	}
	if snap.Version != snapshotVersion {
		return bad("unsupported version %d", snap.Version)
	}
	if snap.SampleRate <= 0 {
		return bad("invalid sample rate")
	}
	barLen, gridOK := gridLength(snap.Grid)
	unconfigured := snap.Grid.BeatsPerBar == 0 && snap.Grid.SamplesPerBeat == 0
	if !gridOK && !unconfigured {
		return bad("invalid grid")
	}
	if snap.Clock < 0 {
		return bad("negative clock")
	}
	if len(snap.Themes) > MaxThemes {
		return bad("too many themes")
	}

	themes := make(map[string]*snapshotTheme, len(snap.Themes))
	for i := range snap.Themes {
		st := &snap.Themes[i]
		if strings.TrimSpace(st.ID) == "" || len(st.Layers) == 0 || len(st.Layers) > MaxLayersPerTheme {
			return bad("invalid theme %q", st.ID)
		}
		if _, exists := themes[st.ID]; exists {
			return bad("duplicate theme %q", st.ID)
		}
		seen := make(map[string]bool, len(st.Layers))
		for _, l := range st.Layers {
			if strings.TrimSpace(l.Name) == "" || seen[l.Name] {
				return bad("invalid layer in theme %q", st.ID)
			}
			seen[l.Name] = true
			if (barLen > 0 && (l.Phase < 0 || l.Phase >= barLen)) || (barLen == 0 && l.Phase != 0) {
				return bad("invalid phase for %s/%s", st.ID, l.Name)
			}
		}
		themes[st.ID] = st
	}
	if snap.Playing != "" && themes[snap.Playing] == nil {
		return bad("playing theme not found")
	}
	if snap.Selected != "" && themes[snap.Selected] == nil {
		return bad("selected theme not found")
	}
	if snap.Intensity < 0 || snap.Intensity > 1 || math.IsNaN(snap.Intensity) {
		return bad("invalid intensity")
	}

	if snap.Playing != "" {
		th := themes[snap.Playing]
		layerNames := make(map[string]bool, len(th.Layers))
		for _, l := range th.Layers {
			layerNames[l.Name] = true
		}
		seen := make(map[string]bool, len(snap.Targets))
		for _, name := range snap.Targets {
			if !layerNames[name] || seen[name] {
				return bad("invalid target layer %q", name)
			}
			seen[name] = true
		}
	} else if len(snap.Targets) > 0 {
		return bad("targets without a playing theme")
	}

	if snap.PendingPlay != nil {
		if themes[snap.PendingPlay.ThemeID] == nil || snap.PendingPlay.At < snap.Clock {
			return bad("invalid pending play")
		}
	}
	if snap.PendingIntensity != nil {
		if themes[snap.PendingIntensity.ThemeID] == nil || snap.PendingIntensity.At < snap.Clock {
			return bad("invalid pending intensity")
		}
	}
	muteSeen := make(map[string]map[string]bool)
	for _, m := range snap.PendingMutes {
		th := themes[m.ThemeID]
		if th == nil || !hasSnapshotLayer(th, m.Layer) || snap.MuteAt < snap.Clock {
			return bad("invalid pending mute")
		}
		if muteSeen[m.ThemeID] == nil {
			muteSeen[m.ThemeID] = make(map[string]bool)
		}
		if muteSeen[m.ThemeID][m.Layer] {
			return bad("duplicate pending mute")
		}
		muteSeen[m.ThemeID][m.Layer] = true
	}
	if len(snap.PendingMutes) == 0 && snap.MuteAt != 0 {
		return bad("mute boundary without pending mutes")
	}
	for _, f := range snap.Fades {
		if themes[f.ThemeID] == nil || f.At < snap.Clock {
			return bad("invalid fade")
		}
	}
	for _, c := range snap.Deferred {
		if c.AtSample != snap.Clock || !validCommandKind(c.Kind) {
			return bad("invalid deferred command")
		}
	}
	if len(snap.Stingers) > MaxStingerQueue {
		return bad("stinger queue over limit")
	}
	for _, st := range snap.Stingers {
		if err := validateSnapshotStinger(st, themes); err != nil {
			return err
		}
	}
	if snap.ActiveStinger != nil {
		if snap.ActiveStinger.StartedAt > snap.Clock || snap.ActiveStinger.EndsAt < snap.Clock {
			return bad("invalid active stinger timing")
		}
		if err := validateSnapshotStinger(snap.ActiveStinger.Stinger, themes); err != nil {
			return err
		}
	}
	if barLen == 0 {
		if snap.Clock != 0 || snap.Selected != "" || snap.Playing != "" ||
			snap.PendingPlay != nil || snap.PendingIntensity != nil || len(snap.PendingMutes) > 0 ||
			len(snap.Fades) > 0 || len(snap.Deferred) > 0 || len(snap.Stingers) > 0 ||
			snap.ActiveStinger != nil {
			return bad("timed state without a grid")
		}
	}
	return nil
}

func validCommandKind(kind string) bool {
	switch kind {
	case CmdThemeIn, CmdThemeFade, CmdThemeOut, CmdLayerOn, CmdLayerOff, CmdStingerIn, CmdStingerOut:
		return true
	default:
		return false
	}
}

func hasSnapshotLayer(th *snapshotTheme, layer string) bool {
	for _, l := range th.Layers {
		if l.Name == layer {
			return true
		}
	}
	return false
}

func validateSnapshotStinger(st snapshotStinger, themes map[string]*snapshotTheme) error {
	if strings.TrimSpace(st.ID) == "" || st.LengthSamples <= 0 {
		return fmt.Errorf("%w: invalid stinger", ErrBadSnapshot)
	}
	th := themes[st.ThemeID]
	if th == nil || !hasSnapshotLayer(th, st.Layer) {
		return fmt.Errorf("%w: stinger layer not found", ErrBadSnapshot)
	}
	return nil
}
