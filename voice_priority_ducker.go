package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

var (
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

	defaultMaxBuses   = 8
	defaultMaxTalkers = 8

	// History is deliberately bounded. Once full, the oldest frames are
	// discarded in batches so Process remains linear even for long runs.
	maxGainHistoryFrames = 1 << 16
	maxSnapshotBytes     = 128 << 20
	snapshotVersion      = 1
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
	kind        string
	gain        float64
	muted       bool
	holdLeft    int
	releasing   bool
	releaseStep float64
	history     []float64
	historyFrom int64
}

type talkerState struct {
	busID    string
	priority int
	order    int
}

// VoicePriorityDucker computes per bus ducking gains from open talkers.
//
// All mutations and frame advancement go through mu. In particular, route
// readers never observe a partially updated graph.
type VoicePriorityDucker struct {
	mu      sync.RWMutex
	cfg     Config
	limits  Limits
	buses   map[string]*busState
	order   []string
	routes  []Route
	talkers map[string]talkerState
	cursor  int64
	seq     int
}

func NewVoicePriorityDucker(cfg Config) *VoicePriorityDucker {
	return &VoicePriorityDucker{
		cfg:     normalizeConfig(cfg),
		limits:  defaultLimits(),
		buses:   make(map[string]*busState),
		talkers: make(map[string]talkerState),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.FrameRate <= 0 {
		cfg.FrameRate = 1000
	}
	if cfg.AttackFrames <= 0 {
		cfg.AttackFrames = 1
	}
	if cfg.ReleaseFrames <= 0 {
		cfg.ReleaseFrames = 1
	}
	if cfg.HoldFrames < 0 {
		cfg.HoldFrames = 0
	}
	return cfg
}

func defaultLimits() Limits {
	return Limits{
		MaxBuses:   defaultMaxBuses,
		MaxTalkers: defaultMaxTalkers,
		MaxStep:    1,
	}
}

func validBusKind(kind string) bool {
	switch kind {
	case BusVoice, BusMusic, BusSFX, BusAmbience:
		return true
	default:
		return false
	}
}

func validDepth(depth float64) bool {
	return !math.IsNaN(depth) && depth > 0 && depth <= 1
}

func validStep(step float64) bool {
	return !math.IsNaN(step) && step > 0 && step <= 1
}

func (d *VoicePriorityDucker) AddBus(id string, kind string) error {
	if strings.TrimSpace(id) == "" {
		return ErrInvalidBusID
	}
	if !validBusKind(kind) {
		return ErrInvalidBusKind
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.buses[id]; ok {
		return ErrBusExists
	}
	if len(d.buses) >= d.limits.MaxBuses {
		return ErrBusLimit
	}
	d.buses[id] = &busState{
		kind:        kind,
		gain:        1,
		historyFrom: d.cursor,
	}
	d.order = append(d.order, id)
	return nil
}

func (d *VoicePriorityDucker) SetRoute(src, dst string, depth float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.buses[src]; !ok {
		return ErrUnknownBus
	}
	if _, ok := d.buses[dst]; !ok {
		return ErrUnknownBus
	}
	if !validDepth(depth) {
		return ErrInvalidDepth
	}
	if src == dst || d.reachableLocked(dst, src) {
		return ErrRouteCycle
	}

	for i := range d.routes {
		if d.routes[i].Source == src && d.routes[i].Target == dst {
			d.routes[i].Depth = depth
			return nil
		}
	}
	d.routes = append(d.routes, Route{Source: src, Target: dst, Depth: depth})
	return nil
}

func (d *VoicePriorityDucker) reachableLocked(from, to string) bool {
	if from == to {
		return true
	}
	seen := make(map[string]bool, len(d.buses))
	stack := []string{from}
	for len(stack) > 0 {
		n := len(stack) - 1
		cur := stack[n]
		stack = stack[:n]
		if cur == to {
			return true
		}
		if seen[cur] {
			continue
		}
		seen[cur] = true
		for _, r := range d.routes {
			if r.Source == cur {
				stack = append(stack, r.Target)
			}
		}
	}
	return false
}

func (d *VoicePriorityDucker) Routes() []Route {
	d.mu.RLock()
	defer d.mu.RUnlock()

	out := make([]Route, len(d.routes))
	copy(out, d.routes)
	return out
}

func (d *VoicePriorityDucker) OpenTalker(id string, priority int) error {
	if priority < 0 {
		return ErrInvalidPriority
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.buses[id]; !ok {
		return ErrUnknownBus
	}
	if _, ok := d.talkers[id]; ok {
		return ErrTalkerExists
	}
	if len(d.talkers) >= d.limits.MaxTalkers {
		return ErrTalkerLimit
	}

	d.seq++
	d.talkers[id] = talkerState{busID: id, priority: priority, order: d.seq}
	return nil
}

func (d *VoicePriorityDucker) CloseTalker(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.talkers[id]; !ok {
		return ErrUnknownTalker
	}
	delete(d.talkers, id)
	return nil
}

func (d *VoicePriorityDucker) SetHold(h time.Duration) error {
	if h < 0 {
		return ErrInvalidHold
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	frames := holdFrames(h, d.cfg.FrameRate)
	d.cfg.HoldFrames = frames
	for _, b := range d.buses {
		if b.holdLeft > frames {
			b.holdLeft = frames
		}
	}
	return nil
}

func holdFrames(h time.Duration, frameRate int) int {
	if h <= 0 {
		return 0
	}
	frames := math.Ceil(float64(h) * float64(frameRate) / float64(time.Second))
	if frames > float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(frames)
}

func (d *VoicePriorityDucker) SetLimits(l Limits) error {
	if l.MaxBuses <= 0 || l.MaxTalkers <= 0 || !validStep(l.MaxStep) {
		return ErrInvalidLimits
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.buses) > l.MaxBuses || len(d.talkers) > l.MaxTalkers {
		return ErrInvalidLimits
	}
	d.limits = l
	return nil
}

func (d *VoicePriorityDucker) MuteBus(id string, muted bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	b, ok := d.buses[id]
	if !ok {
		return ErrUnknownBus
	}
	b.muted = muted
	return nil
}

func (d *VoicePriorityDucker) Gain(busID string, at int64) (float64, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	b, ok := d.buses[busID]
	if !ok {
		return 0, ErrUnknownBus
	}
	if at < 0 {
		return 0, ErrFrameUnavailable
	}
	if at >= d.cursor {
		return 0, ErrFutureFrame
	}
	return b.gainAt(at)
}

func (b *busState) gainAt(frame int64) (float64, error) {
	if frame < b.historyFrom {
		return 0, ErrFrameUnavailable
	}
	idx := frame - b.historyFrom
	if idx < 0 || idx >= int64(len(b.history)) {
		return 0, ErrFrameUnavailable
	}
	return b.history[idx], nil
}

func (d *VoicePriorityDucker) Process(frames int) ([]GainStep, error) {
	if frames <= 0 {
		return nil, ErrInvalidFrames
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if int64(frames) > math.MaxInt64-d.cursor {
		return nil, ErrInvalidFrames
	}

	targets := d.targetGainsLocked()
	steps := make([]GainStep, 0)
	for i := 0; i < frames; i++ {
		frame := d.cursor
		for _, id := range d.order {
			b := d.buses[id]
			d.advanceLocked(b, targets[id])
			b.appendHistory(b.gain)
			if !b.muted {
				steps = append(steps, GainStep{
					Frame: frame,
					BusID: id,
					Gain:  b.gain,
					Muted: false,
				})
			}
		}
		d.cursor++
	}
	return steps, nil
}

// targetGainsLocked selects at most one relation per target and priority
// level. Equal priority talkers are represented by the one opened first;
// otherwise the deepest applicable relation wins. Relations are never
// multiplied.
func (d *VoicePriorityDucker) targetGainsLocked() map[string]float64 {
	targets := make(map[string]float64, len(d.buses))
	for id := range d.buses {
		targets[id] = 1
	}

	type perPriority struct {
		depth float64
		order int
	}
	byTarget := make(map[string]map[int]perPriority)
	for _, r := range d.routes {
		t, ok := d.talkers[r.Source]
		if !ok || t.priority < d.cfg.GatePriority {
			continue
		}
		groups := byTarget[r.Target]
		if groups == nil {
			groups = make(map[int]perPriority)
			byTarget[r.Target] = groups
		}
		prev, exists := groups[t.priority]
		if !exists || t.order < prev.order {
			groups[t.priority] = perPriority{depth: r.Depth, order: t.order}
		}
	}
	for id, groups := range byTarget {
		depth := 0.0
		for _, candidate := range groups {
			if candidate.depth > depth {
				depth = candidate.depth
			}
		}
		if depth > 0 {
			targets[id] = 1 - depth
		}
	}
	return targets
}

func (d *VoicePriorityDucker) advanceLocked(b *busState, target float64) {
	switch {
	case target < b.gain:
		b.releasing = false
		b.releaseStep = 0

		step := (1 - target) / float64(d.cfg.AttackFrames)
		step = capStep(step, b.gain-target, d.limits.MaxStep)
		next := b.gain - step
		if next <= target {
			next = target
		}
		b.gain = next
		if b.gain == target {
			b.holdLeft = d.cfg.HoldFrames
		}

	case target > b.gain:
		if !b.releasing {
			if b.holdLeft == 0 && b.gain < 1 {
				b.holdLeft = d.cfg.HoldFrames
			}
			if b.holdLeft > 0 {
				b.holdLeft--
				if b.holdLeft == 0 {
					b.releasing = true
					b.releaseStep = (1 - b.gain) / float64(d.cfg.ReleaseFrames)
				}
				return
			}
			b.releasing = true
			b.releaseStep = (1 - b.gain) / float64(d.cfg.ReleaseFrames)
		}

		step := capStep(b.releaseStep, target-b.gain, d.limits.MaxStep)
		next := b.gain + step
		if next >= target {
			next = target
		}
		b.gain = next
		if b.gain == target {
			b.releasing = false
			b.releaseStep = 0
			if target >= 1 {
				b.gain = 1
				b.holdLeft = 0
			} else {
				b.holdLeft = d.cfg.HoldFrames
			}
		}

	default:
		b.releasing = false
		b.releaseStep = 0
		if target >= 1 {
			b.gain = 1
			b.holdLeft = 0
		} else {
			b.holdLeft = d.cfg.HoldFrames
		}
	}
}

func capStep(step, remaining, maxStep float64) float64 {
	if step < 0 {
		step = 0
	}
	if remaining < step {
		step = remaining
	}
	if maxStep < step {
		step = maxStep
	}
	if step < 0 {
		return 0
	}
	return step
}

func (b *busState) appendHistory(gain float64) {
	b.history = append(b.history, gain)
	if len(b.history) <= 2*maxGainHistoryFrames {
		return
	}
	drop := len(b.history) - maxGainHistoryFrames
	copy(b.history, b.history[drop:])
	b.history = b.history[:maxGainHistoryFrames]
	b.historyFrom += int64(drop)
}

func (d *VoicePriorityDucker) Status(busID string) (BusStatus, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	b, ok := d.buses[busID]
	if !ok {
		return BusStatus{}, ErrUnknownBus
	}
	return BusStatus{ID: busID, Kind: b.kind, Gain: b.gain, Muted: b.muted}, nil
}

func (d *VoicePriorityDucker) Frame() int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.cursor
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type duckerSnapshot struct {
	Config   Config           `json:"config"`
	Limits   Limits           `json:"limits"`
	Cursor   int64            `json:"cursor"`
	Seq      int              `json:"seq"`
	BusOrder []string         `json:"bus_order"`
	Buses    []snapshotBus    `json:"buses"`
	Routes   []Route          `json:"routes"`
	Talkers  []snapshotTalker `json:"talkers"`
}

type snapshotBus struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Gain        float64   `json:"gain"`
	Muted       bool      `json:"muted"`
	HoldLeft    int       `json:"hold_left"`
	Releasing   bool      `json:"releasing"`
	ReleaseStep float64   `json:"release_step"`
	HistoryFrom int64     `json:"history_from"`
	History     []float64 `json:"history"`
}

type snapshotTalker struct {
	ID       string `json:"id"`
	BusID    string `json:"bus_id"`
	Priority int    `json:"priority"`
	Order    int    `json:"order"`
}

func (d *VoicePriorityDucker) Snapshot() ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	s := duckerSnapshot{
		Config:   d.cfg,
		Limits:   d.limits,
		Cursor:   d.cursor,
		Seq:      d.seq,
		BusOrder: append([]string(nil), d.order...),
		Routes:   append([]Route(nil), d.routes...),
	}
	s.Buses = make([]snapshotBus, 0, len(d.order))
	for _, id := range d.order {
		b := d.buses[id]
		s.Buses = append(s.Buses, snapshotBus{
			ID:          id,
			Kind:        b.kind,
			Gain:        b.gain,
			Muted:       b.muted,
			HoldLeft:    b.holdLeft,
			Releasing:   b.releasing,
			ReleaseStep: b.releaseStep,
			HistoryFrom: b.historyFrom,
			History:     append([]float64(nil), b.history...),
		})
	}
	s.Talkers = make([]snapshotTalker, 0, len(d.talkers))
	for _, t := range d.talkers {
		s.Talkers = append(s.Talkers, snapshotTalker{
			ID:       t.busID,
			BusID:    t.busID,
			Priority: t.priority,
			Order:    t.order,
		})
	}
	sortTalkers(s.Talkers)

	state, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(state)
	env := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    state,
	}
	return json.Marshal(env)
}

func sortTalkers(talkers []snapshotTalker) {
	for i := 1; i < len(talkers); i++ {
		for j := i; j > 0 && talkers[j].Order < talkers[j-1].Order; j-- {
			talkers[j], talkers[j-1] = talkers[j-1], talkers[j]
		}
	}
}

func (d *VoicePriorityDucker) Restore(data []byte) error {
	if len(data) == 0 || len(data) > maxSnapshotBytes {
		return ErrBadSnapshot
	}

	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil || env.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	want, err := hex.DecodeString(env.Checksum)
	if err != nil || len(want) != sha256.Size || len(env.State) == 0 {
		return ErrBadSnapshot
	}
	got := sha256.Sum256(env.State)
	if subtle.ConstantTimeCompare(want, got[:]) != 1 {
		return ErrBadSnapshot
	}

	var s duckerSnapshot
	dec := json.NewDecoder(bytes.NewReader(env.State))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return ErrBadSnapshot
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return ErrBadSnapshot
	}

	restored, err := buildRestored(s)
	if err != nil {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	d.cfg = restored.cfg
	d.limits = restored.limits
	d.buses = restored.buses
	d.order = restored.order
	d.routes = restored.routes
	d.talkers = restored.talkers
	d.cursor = restored.cursor
	d.seq = restored.seq
	d.mu.Unlock()
	return nil
}

func buildRestored(s duckerSnapshot) (*VoicePriorityDucker, error) {
	if s.Config.FrameRate <= 0 || s.Config.AttackFrames <= 0 ||
		s.Config.ReleaseFrames <= 0 || s.Config.HoldFrames < 0 ||
		s.Limits.MaxBuses <= 0 || s.Limits.MaxTalkers <= 0 ||
		!validStep(s.Limits.MaxStep) || s.Cursor < 0 || s.Seq < 0 {
		return nil, ErrBadSnapshot
	}

	n := len(s.BusOrder)
	if n > s.Limits.MaxBuses || len(s.Buses) != n {
		return nil, ErrBadSnapshot
	}
	d := &VoicePriorityDucker{
		cfg:     s.Config,
		limits:  s.Limits,
		buses:   make(map[string]*busState, n),
		order:   append([]string(nil), s.BusOrder...),
		routes:  append([]Route(nil), s.Routes...),
		talkers: make(map[string]talkerState, len(s.Talkers)),
		cursor:  s.Cursor,
		seq:     s.Seq,
	}

	seenBus := make(map[string]bool, n)
	for i, sb := range s.Buses {
		if strings.TrimSpace(sb.ID) == "" || sb.ID != d.order[i] || seenBus[sb.ID] ||
			!validBusKind(sb.Kind) || math.IsNaN(sb.Gain) || sb.Gain < 0 || sb.Gain > 1 ||
			sb.HoldLeft < 0 || sb.HoldLeft > s.Config.HoldFrames ||
			math.IsNaN(sb.ReleaseStep) || sb.ReleaseStep < 0 || sb.ReleaseStep > 1 ||
			sb.HistoryFrom < 0 || sb.HistoryFrom > s.Cursor ||
			len(sb.History) > 2*maxGainHistoryFrames {
			return nil, ErrBadSnapshot
		}
		if int64(len(sb.History)) > s.Cursor-sb.HistoryFrom {
			return nil, ErrBadSnapshot
		}
		for _, gain := range sb.History {
			if math.IsNaN(gain) || gain < 0 || gain > 1 {
				return nil, ErrBadSnapshot
			}
		}
		seenBus[sb.ID] = true
		d.buses[sb.ID] = &busState{
			kind:        sb.Kind,
			gain:        sb.Gain,
			muted:       sb.Muted,
			holdLeft:    sb.HoldLeft,
			releasing:   sb.Releasing,
			releaseStep: sb.ReleaseStep,
			history:     append([]float64(nil), sb.History...),
			historyFrom: sb.HistoryFrom,
		}
	}

	routePairs := make(map[string]bool, len(d.routes))
	for _, r := range d.routes {
		if !seenBus[r.Source] || !seenBus[r.Target] || !validDepth(r.Depth) || r.Source == r.Target {
			return nil, ErrBadSnapshot
		}
		key := r.Source + "\x00" + r.Target
		if routePairs[key] {
			return nil, ErrBadSnapshot
		}
		routePairs[key] = true
	}
	if graphHasCycle(d.order, d.routes) {
		return nil, ErrBadSnapshot
	}

	if len(s.Talkers) > s.Limits.MaxTalkers {
		return nil, ErrBadSnapshot
	}
	seenTalker := make(map[string]bool, len(s.Talkers))
	seenOrder := make(map[int]bool, len(s.Talkers))
	maxOrder := 0
	for _, st := range s.Talkers {
		if st.ID == "" || st.ID != st.BusID || !seenBus[st.BusID] || st.Priority < 0 ||
			st.Order <= 0 || seenTalker[st.ID] || seenOrder[st.Order] {
			return nil, ErrBadSnapshot
		}
		if st.Order > maxOrder {
			maxOrder = st.Order
		}
		seenTalker[st.ID] = true
		seenOrder[st.Order] = true
		d.talkers[st.ID] = talkerState{busID: st.BusID, priority: st.Priority, order: st.Order}
	}
	if s.Seq < maxOrder {
		return nil, ErrBadSnapshot
	}
	return d, nil
}

func graphHasCycle(nodes []string, routes []Route) bool {
	adj := make(map[string][]string, len(nodes))
	for _, r := range routes {
		adj[r.Source] = append(adj[r.Source], r.Target)
	}
	const (
		unseen = iota
		visiting
		done
	)
	state := make(map[string]int, len(nodes))
	var visit func(string) bool
	visit = func(node string) bool {
		switch state[node] {
		case visiting:
			return true
		case done:
			return false
		}
		state[node] = visiting
		for _, next := range adj[node] {
			if visit(next) {
				return true
			}
		}
		state[node] = done
		return false
	}
	for _, node := range nodes {
		if visit(node) {
			return true
		}
	}
	return false
}
