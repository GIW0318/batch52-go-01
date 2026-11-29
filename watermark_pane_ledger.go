package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxPanes caps the number of in flight panes.
	MaxPanes = 32
	// MaxEventsPerPane caps the entries accumulated in one pane.
	MaxEventsPerPane = 10000
)

var (
	ErrInvalidWindowSpec = errors.New("invalid window specification")
	ErrWindowLimit       = errors.New("in flight pane limit reached")
	ErrPaneFull          = errors.New("pane entry limit reached")
	ErrPaneNotFound      = errors.New("pane not found")
	ErrPaneFinalized     = errors.New("pane is already finalized")
	ErrInvalidLateness   = errors.New("allowed lateness must not be negative")
	ErrInvalidEvent      = errors.New("event time is zero")
	ErrInvalidWatermark  = errors.New("watermark is zero")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// WindowKind selects how a window specification materialises panes.
type WindowKind int

const (
	// KindTumbling is a single non overlapping pane.
	KindTumbling WindowKind = iota + 1
	// KindSliding creates one pane per slide position.
	KindSliding
)

// WindowSpec describes the pane range to open.
type WindowSpec struct {
	Kind  WindowKind
	Start time.Time
	End   time.Time
	Size  time.Duration
	Slide time.Duration
}

// WindowID identifies one pane inside the ledger.
type WindowID int64

// Event is one record routed to every pane covering its timestamp.
type Event struct {
	ID    string
	At    time.Time
	Value int64
}

// Pane is the accumulated state of one window.
type Pane struct {
	ID       WindowID
	Start    time.Time
	End      time.Time
	Count    int64
	Sum      int64
	Final    bool
	ClosedAt time.Time
}

// EmissionKind labels one emitted result.
type EmissionKind int

const (
	// EmitEarly is the running result of an open pane.
	EmitEarly EmissionKind = iota + 1
	// EmitRetract withdraws the previously emitted result of a pane.
	EmitRetract
	// EmitFinal is the settled result of a pane.
	EmitFinal
)

// Emission is one ledger output.
type Emission struct {
	Kind EmissionKind
	Pane Pane
}

// Stats is a read only view of the ledger.
type Stats struct {
	OpenPanes            int
	Opened               uint64
	EarlyEmissions       uint64
	RetractEmissions     uint64
	FinalEmissions       uint64
	Dropped              uint64
	WatermarkRegressions uint64
	LateAccepted         uint64
	Closed               uint64
	Retracted            uint64
	AllowedLateness      time.Duration
	Watermark            time.Time
}

type ledgerPane struct {
	id       WindowID
	start    time.Time
	end      time.Time
	count    int64
	sum      int64
	final    bool
	closedAt time.Time
}

type ledgerCounters struct {
	Opened               uint64
	EarlyEmissions       uint64
	RetractEmissions     uint64
	FinalEmissions       uint64
	Dropped              uint64
	WatermarkRegressions uint64
	LateAccepted         uint64
	Closed               uint64
	Retracted            uint64
}

type paneSnapshot struct {
	ID       int64
	Start    time.Time
	End      time.Time
	Count    int64
	Sum      int64
	Final    bool
	ClosedAt time.Time
}

type ledgerSnapshot struct {
	Version      int
	Watermark    time.Time
	Lateness     int64
	NextID       int64
	Panes        []paneSnapshot
	Counters     ledgerCounters
	HasWatermark bool
}

// WatermarkPaneLedger accumulates event time panes driven by a watermark.
type WatermarkPaneLedger struct {
	mu sync.Mutex

	watermark    time.Time
	hasWatermark bool
	lateness     time.Duration
	nextID       WindowID
	panes        map[WindowID]*ledgerPane
	openPanes    int
	counters     ledgerCounters
	stats        atomic.Pointer[Stats]
}

// NewWatermarkPaneLedger returns an empty ledger with zero allowed lateness.
func NewWatermarkPaneLedger() *WatermarkPaneLedger {
	l := &WatermarkPaneLedger{
		nextID: 1,
		panes:  make(map[WindowID]*ledgerPane),
	}
	l.publishStatsLocked()
	return l
}

// Open materialises the panes described by spec and returns the first id.
func (l *WatermarkPaneLedger) Open(spec WindowSpec) (WindowID, error) {
	bounds, err := paneBoundsForSpec(spec)
	if err != nil {
		return 0, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.ensureInitialisedLocked()
	if len(bounds) > MaxPanes-l.openPanes {
		return 0, ErrWindowLimit
	}

	first := l.nextID
	for _, b := range bounds {
		id := l.nextID
		l.nextID++
		l.panes[id] = &ledgerPane{
			id:    id,
			start: b.start,
			end:   b.end,
		}
	}
	l.openPanes += len(bounds)
	l.counters.Opened += uint64(len(bounds))
	l.publishStatsLocked()
	return first, nil
}

// Ingest routes one event to every pane covering its timestamp.
func (l *WatermarkPaneLedger) Ingest(ev Event) ([]Emission, error) {
	if ev.At.IsZero() {
		return nil, ErrInvalidEvent
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	targets := make([]*ledgerPane, 0, 1)
	for _, p := range l.panes {
		if !ev.At.Before(p.start) && ev.At.Before(p.end) {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	sortPanes(targets)

	for _, p := range targets {
		if !p.final && p.count >= MaxEventsPerPane {
			return nil, ErrPaneFull
		}
	}

	var out []Emission
	for _, p := range targets {
		if p.final {
			l.counters.Dropped++
			continue
		}

		previous := publicPane(p)
		late := l.hasWatermark && !l.watermark.Before(p.end)
		p.count++
		p.sum += ev.Value
		current := publicPane(p)

		if late {
			out = append(out, Emission{Kind: EmitRetract, Pane: previous})
			l.counters.RetractEmissions++
			l.counters.LateAccepted++
		}
		out = append(out, Emission{Kind: EmitEarly, Pane: current})
		l.counters.EarlyEmissions++
	}
	l.publishStatsLocked()
	return out, nil
}

// Advance moves the watermark forward and finalises settled panes.
func (l *WatermarkPaneLedger) Advance(watermark time.Time) ([]Emission, error) {
	if watermark.IsZero() {
		return nil, ErrInvalidWatermark
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.hasWatermark {
		if watermark.Before(l.watermark) {
			l.counters.WatermarkRegressions++
			l.publishStatsLocked()
			return nil, nil
		}
		if watermark.Equal(l.watermark) {
			return nil, nil
		}
	}

	l.watermark = watermark
	l.hasWatermark = true

	targets := make([]*ledgerPane, 0, l.openPanes)
	for _, p := range l.panes {
		if p.final {
			continue
		}
		if !p.end.Add(l.lateness).After(watermark) {
			targets = append(targets, p)
		}
	}
	sortPanes(targets)

	out := make([]Emission, 0, len(targets))
	for _, p := range targets {
		p.final = true
		p.closedAt = watermark
		l.openPanes--
		l.counters.FinalEmissions++
		out = append(out, Emission{Kind: EmitFinal, Pane: publicPane(p)})
	}
	l.publishStatsLocked()
	return out, nil
}

// Pending lists the panes that are not finalised, ordered by start and id.
func (l *WatermarkPaneLedger) Pending() []WindowID {
	l.mu.Lock()
	defer l.mu.Unlock()

	panes := make([]*ledgerPane, 0, l.openPanes)
	for _, p := range l.panes {
		if !p.final {
			panes = append(panes, p)
		}
	}
	sortPanes(panes)
	ids := make([]WindowID, len(panes))
	for i, p := range panes {
		ids[i] = p.id
	}
	return ids
}

// Result returns the current state of one pane.
func (l *WatermarkPaneLedger) Result(id WindowID) (Pane, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.panes[id]
	if !ok {
		return Pane{}, false
	}
	return publicPane(p), true
}

// Retract withdraws an open pane and forgets its accumulation.
func (l *WatermarkPaneLedger) Retract(id WindowID) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.panes[id]
	if !ok {
		return ErrPaneNotFound
	}
	if p.final {
		return ErrPaneFinalized
	}
	delete(l.panes, id)
	l.openPanes--
	l.counters.Retracted++
	l.publishStatsLocked()
	return nil
}

// Close finalises one pane immediately.
func (l *WatermarkPaneLedger) Close(id WindowID) (Pane, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.panes[id]
	if !ok {
		return Pane{}, ErrPaneNotFound
	}
	if p.final {
		return Pane{}, ErrPaneFinalized
	}

	p.final = true
	p.closedAt = l.watermark
	l.openPanes--
	l.counters.Closed++
	l.publishStatsLocked()
	return publicPane(p), nil
}

// SetAllowedLateness changes how long panes stay open after their end.
func (l *WatermarkPaneLedger) SetAllowedLateness(d time.Duration) error {
	if d < 0 {
		return ErrInvalidLateness
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.lateness = d
	l.publishStatsLocked()
	return nil
}

// Stats returns a snapshot of the ledger counters.
func (l *WatermarkPaneLedger) Stats() Stats {
	if s := l.stats.Load(); s != nil {
		return *s
	}
	return Stats{}
}

// Snapshot serialises the panes, watermark and counters.
func (l *WatermarkPaneLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := ledgerSnapshot{
		Version:      snapshotVersion,
		Watermark:    l.watermark,
		Lateness:     int64(l.lateness),
		NextID:       int64(l.nextID),
		Panes:        make([]paneSnapshot, 0, len(l.panes)),
		Counters:     l.counters,
		HasWatermark: l.hasWatermark,
	}
	for _, p := range l.panes {
		snap.Panes = append(snap.Panes, paneSnapshot{
			ID:       int64(p.id),
			Start:    p.start,
			End:      p.end,
			Count:    p.count,
			Sum:      p.sum,
			Final:    p.final,
			ClosedAt: p.closedAt,
		})
	}
	sort.Slice(snap.Panes, func(i, j int) bool {
		a, b := snap.Panes[i], snap.Panes[j]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		return a.ID < b.ID
	})

	return json.Marshal(snap)
}

// Restore replaces the whole ledger from a snapshot payload.
func (l *WatermarkPaneLedger) Restore(payload []byte) error {
	snap, panes, openPanes, err := decodeSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.watermark = snap.Watermark
	l.hasWatermark = snap.HasWatermark
	l.lateness = time.Duration(snap.Lateness)
	l.nextID = WindowID(snap.NextID)
	l.panes = panes
	l.openPanes = openPanes
	l.counters = snap.Counters
	l.publishStatsLocked()
	return nil
}

const snapshotVersion = 1

type paneBounds struct {
	start time.Time
	end   time.Time
}

func paneBoundsForSpec(spec WindowSpec) ([]paneBounds, error) {
	if spec.Kind != KindTumbling && spec.Kind != KindSliding {
		return nil, ErrInvalidWindowSpec
	}
	if spec.Start.IsZero() || spec.End.IsZero() {
		return nil, ErrInvalidWindowSpec
	}
	if !spec.End.After(spec.Start) || spec.Size <= 0 {
		return nil, ErrInvalidWindowSpec
	}

	span := spec.End.Sub(spec.Start)
	switch spec.Kind {
	case KindTumbling:
		if spec.Slide != 0 || span != spec.Size {
			return nil, ErrInvalidWindowSpec
		}
		return []paneBounds{{start: spec.Start, end: spec.End}}, nil
	case KindSliding:
		if spec.Slide <= 0 || spec.Slide > spec.Size || span%spec.Slide != 0 {
			return nil, ErrInvalidWindowSpec
		}
		count := span / spec.Slide
		if count > time.Duration(MaxPanes) {
			return nil, ErrWindowLimit
		}
		bounds := make([]paneBounds, 0, int(count))
		for i := 0; i < int(count); i++ {
			start := spec.Start.Add(time.Duration(i) * spec.Slide)
			bounds = append(bounds, paneBounds{start: start, end: start.Add(spec.Size)})
		}
		return bounds, nil
	default:
		return nil, ErrInvalidWindowSpec
	}
}

func (l *WatermarkPaneLedger) ensureInitialisedLocked() {
	if l.panes == nil {
		l.panes = make(map[WindowID]*ledgerPane)
	}
	if l.nextID < 1 {
		l.nextID = 1
	}
}

func (l *WatermarkPaneLedger) publishStatsLocked() {
	s := Stats{
		OpenPanes:            l.openPanes,
		Opened:               l.counters.Opened,
		EarlyEmissions:       l.counters.EarlyEmissions,
		RetractEmissions:     l.counters.RetractEmissions,
		FinalEmissions:       l.counters.FinalEmissions,
		Dropped:              l.counters.Dropped,
		WatermarkRegressions: l.counters.WatermarkRegressions,
		LateAccepted:         l.counters.LateAccepted,
		Closed:               l.counters.Closed,
		Retracted:            l.counters.Retracted,
		AllowedLateness:      l.lateness,
		Watermark:            l.watermark,
	}
	l.stats.Store(&s)
}

func publicPane(p *ledgerPane) Pane {
	return Pane{
		ID:       p.id,
		Start:    p.start,
		End:      p.end,
		Count:    p.count,
		Sum:      p.sum,
		Final:    p.final,
		ClosedAt: p.closedAt,
	}
}

func sortPanes(panes []*ledgerPane) {
	sort.Slice(panes, func(i, j int) bool {
		if !panes[i].start.Equal(panes[j].start) {
			return panes[i].start.Before(panes[j].start)
		}
		return panes[i].id < panes[j].id
	})
}

func decodeSnapshot(payload []byte) (ledgerSnapshot, map[WindowID]*ledgerPane, int, error) {
	var snap ledgerSnapshot
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&snap); err != nil {
		return ledgerSnapshot{}, nil, 0, ErrBadSnapshot
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ledgerSnapshot{}, nil, 0, ErrBadSnapshot
	}
	if err := validateSnapshot(snap); err != nil {
		return ledgerSnapshot{}, nil, 0, ErrBadSnapshot
	}

	panes := make(map[WindowID]*ledgerPane, len(snap.Panes))
	openPanes := 0
	for _, ps := range snap.Panes {
		p := &ledgerPane{
			id:       WindowID(ps.ID),
			start:    ps.Start,
			end:      ps.End,
			count:    ps.Count,
			sum:      ps.Sum,
			final:    ps.Final,
			closedAt: ps.ClosedAt,
		}
		panes[p.id] = p
		if !p.final {
			openPanes++
		}
	}
	return snap, panes, openPanes, nil
}

func validateSnapshot(snap ledgerSnapshot) error {
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Lateness < 0 {
		return ErrBadSnapshot
	}
	if snap.HasWatermark != !snap.Watermark.IsZero() {
		return ErrBadSnapshot
	}
	if snap.NextID <= 0 {
		return ErrBadSnapshot
	}

	seen := make(map[WindowID]struct{}, len(snap.Panes))
	openPanes := 0
	for _, p := range snap.Panes {
		if p.ID <= 0 || p.ID >= snap.NextID {
			return ErrBadSnapshot
		}
		id := WindowID(p.ID)
		if _, ok := seen[id]; ok {
			return ErrBadSnapshot
		}
		seen[id] = struct{}{}

		if p.Start.IsZero() || p.End.IsZero() || !p.End.After(p.Start) {
			return ErrBadSnapshot
		}
		if p.Count < 0 || p.Count > MaxEventsPerPane {
			return ErrBadSnapshot
		}
		if !p.Final {
			if !p.ClosedAt.IsZero() {
				return ErrBadSnapshot
			}
			openPanes++
			if openPanes > MaxPanes {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}
