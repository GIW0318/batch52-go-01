package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	ErrInvalidEncounter  = errors.New("invalid encounter id")
	ErrNoMembers         = errors.New("encounter has no members")
	ErrInvalidMember     = errors.New("invalid member")
	ErrDuplicateMember   = errors.New("duplicate member id")
	ErrMemberLimit       = errors.New("member limit reached")
	ErrNoEncounter       = errors.New("no active encounter")
	ErrEncounterClosed   = errors.New("encounter is already finished")
	ErrEncounterMismatch = errors.New("encounter id mismatch")
	ErrInvalidSeq        = errors.New("event sequence must be positive")
	ErrInvalidAmount     = errors.New("invalid event amount")
	ErrUnknownPlayer     = errors.New("unknown player id")
	ErrUnknownOwner      = errors.New("pet has no attributed owner")
	ErrNotPet            = errors.New("member is not a pet")
	ErrEventLimit        = errors.New("event limit reached")
	ErrInvalidSegment    = errors.New("invalid segment name")
	ErrDuplicateSegment  = errors.New("segment name already used")
	ErrSegmentLimit      = errors.New("segment limit reached")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Member is one participant declared when the encounter starts.
type Member struct {
	ID   string
	Name string
	Pet  bool
}

// Metric is the running scoreboard of one player.
type Metric struct {
	Damage          int64
	Overkill        int64
	DamageTaken     int64
	Healing         int64
	Overheal        int64
	HealingReceived int64
	Absorbed        int64
	Hits            int
	Heals           int
	Absorbs         int
}

// HitEvent is one damage event. DotID marks a damage-over-time tick and pins
// the tick to the segment where the effect started.
type HitEvent struct {
	Seq      int64
	SourceID string
	TargetID string
	Amount   int64
	Overkill int64
	DotID    string
}

// HealEvent is one healing event; Overheal is the truncated part.
type HealEvent struct {
	Seq      int64
	SourceID string
	TargetID string
	Amount   int64
	Overheal int64
}

// AbsorbEvent is one shield absorption event.
type AbsorbEvent struct {
	Seq      int64
	ShieldID string
	SourceID string
	TargetID string
	Amount   int64
}

// SegmentReport is the closed snapshot of one combat stage.
type SegmentReport struct {
	Name    string
	Metrics map[string]Metric
	Total   Metric
}

// Report is the finished encounter summary.
type Report struct {
	EncounterID string
	Segments    []SegmentReport
	Players     map[string]Metric
	Pets        map[string]string
	Finished    bool
}

// AggregatorConfig bounds one encounter.
type AggregatorConfig struct {
	MaxMembers  int
	MaxEvents   int
	MaxSegments int
}

const (
	eventKindHit    = "hit"
	eventKindHeal   = "heal"
	eventKindAbsorb = "absorb"

	snapshotVersion = 1
)

type storedEvent struct {
	Seq      int64  `json:"seq"`
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"`
	TargetID string `json:"target_id"`
	Amount   int64  `json:"amount"`
	Overkill int64  `json:"overkill,omitempty"`
	DotID    string `json:"dot_id,omitempty"`
	ShieldID string `json:"shield_id,omitempty"`
	Segment  string `json:"segment"`
}

type segmentState struct {
	name    string
	metrics map[string]Metric
}

type encounterState struct {
	encounterID    string
	members        map[string]Member
	owners         map[string]string
	segments       []segmentState
	currentSegment string
	dotSegments    map[string]string
	events         []storedEvent
	seen           map[int64]struct{}
	finished       bool
}

type snapshotPayload struct {
	Version        int               `json:"version"`
	EncounterID    string            `json:"encounter_id"`
	Members        []Member          `json:"members"`
	Owners         map[string]string `json:"owners"`
	Segments       []SegmentReport   `json:"segments"`
	CurrentSegment string            `json:"current_segment"`
	DotSegments    map[string]string `json:"dot_segments"`
	Events         []storedEvent     `json:"events"`
	Finished       bool              `json:"finished"`
}

var aggregatorOrder uint64

// CombatMetricAggregator aggregates damage, healing and absorption per player.
type CombatMetricAggregator struct {
	mu    sync.Mutex
	cfg   AggregatorConfig
	order uint64
	state *encounterState
}

func NewCombatMetricAggregator(cfg AggregatorConfig) *CombatMetricAggregator {
	return &CombatMetricAggregator{
		cfg:   cfg,
		order: atomic.AddUint64(&aggregatorOrder, 1),
	}
}

func (a *CombatMetricAggregator) Begin(encounterID string, members []Member) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(encounterID) == "" {
		return ErrInvalidEncounter
	}
	if len(members) == 0 {
		return ErrNoMembers
	}
	if len(members) > a.cfg.MaxMembers {
		return ErrMemberLimit
	}

	memberMap := make(map[string]Member, len(members))
	for _, member := range members {
		if strings.TrimSpace(member.ID) == "" {
			return ErrInvalidMember
		}
		if _, exists := memberMap[member.ID]; exists {
			return ErrDuplicateMember
		}
		memberMap[member.ID] = member
	}

	state := &encounterState{
		encounterID:    encounterID,
		members:        memberMap,
		owners:         make(map[string]string),
		currentSegment: "opening",
		dotSegments:    make(map[string]string),
		seen:           make(map[int64]struct{}),
	}
	state.segments = []segmentState{{
		name:    state.currentSegment,
		metrics: zeroMetrics(state.members),
	}}
	a.state = state
	return nil
}

func (a *CombatMetricAggregator) Hit(ev HitEvent) error {
	return a.addEvent(storedEvent{
		Seq:      ev.Seq,
		Kind:     eventKindHit,
		SourceID: ev.SourceID,
		TargetID: ev.TargetID,
		Amount:   ev.Amount,
		Overkill: ev.Overkill,
		DotID:    ev.DotID,
	})
}

func (a *CombatMetricAggregator) Heal(ev HealEvent) error {
	return a.addEvent(storedEvent{
		Seq:      ev.Seq,
		Kind:     eventKindHeal,
		SourceID: ev.SourceID,
		TargetID: ev.TargetID,
		Amount:   ev.Amount,
		Overkill: ev.Overheal,
	})
}

func (a *CombatMetricAggregator) Absorb(ev AbsorbEvent) error {
	return a.addEvent(storedEvent{
		Seq:      ev.Seq,
		Kind:     eventKindAbsorb,
		SourceID: ev.SourceID,
		TargetID: ev.TargetID,
		Amount:   ev.Amount,
		ShieldID: ev.ShieldID,
	})
}

func (a *CombatMetricAggregator) Attribute(petID, ownerID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return ErrNoEncounter
	}
	if a.state.finished {
		return ErrEncounterClosed
	}

	pet, petExists := a.state.members[petID]
	if !petExists {
		return ErrUnknownPlayer
	}
	if _, ownerExists := a.state.members[ownerID]; !ownerExists {
		return ErrUnknownPlayer
	}
	if !pet.Pet {
		return ErrNotPet
	}
	a.state.owners[petID] = ownerID
	return nil
}

func (a *CombatMetricAggregator) Segment(name string) (SegmentReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return SegmentReport{}, ErrNoEncounter
	}
	if a.state.finished {
		return SegmentReport{}, ErrEncounterClosed
	}
	if strings.TrimSpace(name) == "" {
		return SegmentReport{}, ErrInvalidSegment
	}
	if a.state.hasSegment(name) {
		return SegmentReport{}, ErrDuplicateSegment
	}
	if len(a.state.segments)+1 > a.cfg.MaxSegments {
		return SegmentReport{}, ErrSegmentLimit
	}

	closed := a.state.segmentReport(a.state.currentSegment)
	a.state.segments = append(a.state.segments, segmentState{
		name:    name,
		metrics: zeroMetrics(a.state.members),
	})
	a.state.currentSegment = name
	return closed, nil
}

func (a *CombatMetricAggregator) Total(playerID string) (Metric, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return Metric{}, ErrNoEncounter
	}
	if _, exists := a.state.members[playerID]; !exists {
		return Metric{}, ErrUnknownPlayer
	}

	var total Metric
	for i := range a.state.segments {
		metric := a.state.segments[i].metrics[playerID]
		addMetric(&total, metric)
	}
	return total, nil
}

func (a *CombatMetricAggregator) Merge(other *CombatMetricAggregator) error {
	if other == nil {
		return ErrNoEncounter
	}
	lockAggregators(a, other)
	defer unlockAggregators(a, other)

	if a == other {
		return nil
	}
	if a.state == nil || other.state == nil {
		return ErrNoEncounter
	}
	if a.state.encounterID != other.state.encounterID {
		return ErrEncounterMismatch
	}
	if a.state.finished || other.state.finished {
		return ErrEncounterClosed
	}

	merged := cloneState(a.state)

	for id, member := range other.state.members {
		if _, exists := merged.members[id]; !exists {
			merged.members[id] = member
		}
	}
	if len(merged.members) > a.cfg.MaxMembers {
		return ErrMemberLimit
	}

	for petID, ownerID := range other.state.owners {
		if _, exists := merged.owners[petID]; !exists {
			merged.owners[petID] = ownerID
		}
	}

	for _, segment := range other.state.segments {
		if !merged.hasSegment(segment.name) {
			merged.segments = append(merged.segments, segmentState{name: segment.name})
		}
	}
	if len(merged.segments) > a.cfg.MaxSegments {
		return ErrSegmentLimit
	}

	for dotID, segmentName := range other.state.dotSegments {
		if _, exists := merged.dotSegments[dotID]; !exists {
			merged.dotSegments[dotID] = segmentName
		}
	}

	for _, event := range other.state.events {
		if _, exists := merged.seen[event.Seq]; exists {
			continue
		}
		if len(merged.events) >= a.cfg.MaxEvents {
			return ErrEventLimit
		}
		eventCopy := event
		merged.events = append(merged.events, eventCopy)
		merged.seen[event.Seq] = struct{}{}
	}

	rebuildMetrics(merged)
	a.state = merged
	return nil
}

func (a *CombatMetricAggregator) Finish() (Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return Report{}, ErrNoEncounter
	}
	a.state.finished = true

	report := Report{
		EncounterID: a.state.encounterID,
		Segments:    make([]SegmentReport, 0, len(a.state.segments)),
		Players:     make(map[string]Metric, len(a.state.members)),
		Pets:        cloneOwners(a.state.owners),
		Finished:    true,
	}
	for i := range a.state.segments {
		report.Segments = append(report.Segments, a.state.segmentReport(a.state.segments[i].name))
	}
	for playerID := range a.state.members {
		var total Metric
		for i := range a.state.segments {
			addMetric(&total, a.state.segments[i].metrics[playerID])
		}
		report.Players[playerID] = total
	}
	return report, nil
}

func (a *CombatMetricAggregator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return nil, ErrNoEncounter
	}

	members := make([]Member, 0, len(a.state.members))
	for _, member := range a.state.members {
		members = append(members, member)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })

	payload := snapshotPayload{
		Version:        snapshotVersion,
		EncounterID:    a.state.encounterID,
		Members:        members,
		Owners:         cloneOwners(a.state.owners),
		Segments:       make([]SegmentReport, 0, len(a.state.segments)),
		CurrentSegment: a.state.currentSegment,
		DotSegments:    cloneOwners(a.state.dotSegments),
		Events:         append([]storedEvent(nil), a.state.events...),
		Finished:       a.state.finished,
	}
	for i := range a.state.segments {
		payload.Segments = append(payload.Segments, a.state.segmentReport(a.state.segments[i].name))
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (a *CombatMetricAggregator) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || strings.TrimSpace(payload.EncounterID) == "" {
		return ErrBadSnapshot
	}
	if len(payload.Members) == 0 {
		return ErrBadSnapshot
	}
	if len(payload.Members) > a.cfg.MaxMembers {
		return ErrMemberLimit
	}

	members := make(map[string]Member, len(payload.Members))
	for _, member := range payload.Members {
		if strings.TrimSpace(member.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := members[member.ID]; exists {
			return ErrBadSnapshot
		}
		members[member.ID] = member
	}

	if len(payload.Segments) == 0 || payload.Segments[0].Name != "opening" {
		return ErrBadSnapshot
	}
	if len(payload.Segments) > a.cfg.MaxSegments {
		return ErrSegmentLimit
	}
	segments := make([]segmentState, 0, len(payload.Segments))
	segmentNames := make(map[string]struct{}, len(payload.Segments))
	for _, report := range payload.Segments {
		if strings.TrimSpace(report.Name) == "" {
			return ErrBadSnapshot
		}
		if _, exists := segmentNames[report.Name]; exists {
			return ErrBadSnapshot
		}
		segmentNames[report.Name] = struct{}{}
		segments = append(segments, segmentState{name: report.Name})
	}
	if _, exists := segmentNames[payload.CurrentSegment]; !exists {
		return ErrBadSnapshot
	}
	if len(payload.Events) > a.cfg.MaxEvents {
		return ErrEventLimit
	}

	seen := make(map[int64]struct{}, len(payload.Events))
	for _, event := range payload.Events {
		if event.Seq <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := seen[event.Seq]; exists {
			return ErrBadSnapshot
		}
		if !validEventKind(event.Kind) {
			return ErrBadSnapshot
		}
		if !validAmount(event.Amount, event.Overkill) {
			return ErrBadSnapshot
		}
		if _, exists := members[event.SourceID]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := members[event.TargetID]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := segmentNames[event.Segment]; !exists {
			return ErrBadSnapshot
		}
		seen[event.Seq] = struct{}{}
	}

	for petID, ownerID := range payload.Owners {
		pet, petExists := members[petID]
		if !petExists || !pet.Pet {
			return ErrBadSnapshot
		}
		if _, ownerExists := members[ownerID]; !ownerExists {
			return ErrBadSnapshot
		}
	}
	for _, segmentName := range payload.DotSegments {
		if _, exists := segmentNames[segmentName]; !exists {
			return ErrBadSnapshot
		}
	}

	state := &encounterState{
		encounterID:    payload.EncounterID,
		members:        members,
		owners:         cloneOwners(payload.Owners),
		segments:       segments,
		currentSegment: payload.CurrentSegment,
		dotSegments:    cloneOwners(payload.DotSegments),
		events:         append([]storedEvent(nil), payload.Events...),
		seen:           seen,
		finished:       payload.Finished,
	}
	rebuildMetrics(state)

	for _, report := range payload.Segments {
		rebuilt := state.segmentReport(report.Name)
		if !equalMetrics(rebuilt.Metrics, report.Metrics) || rebuilt.Total != report.Total {
			return ErrBadSnapshot
		}
	}

	a.state = state
	return nil
}

func (a *CombatMetricAggregator) addEvent(event storedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state == nil {
		return ErrNoEncounter
	}
	if a.state.finished {
		return ErrEncounterClosed
	}
	if event.Seq <= 0 {
		return ErrInvalidSeq
	}
	if _, exists := a.state.seen[event.Seq]; exists {
		return nil
	}
	if !validEventKind(event.Kind) || !validAmount(event.Amount, event.Overkill) {
		return ErrInvalidAmount
	}

	sourceID, err := a.state.resolvePlayer(event.SourceID)
	if err != nil {
		return err
	}
	targetID, err := a.state.resolvePlayer(event.TargetID)
	if err != nil {
		return err
	}
	if len(a.state.events) >= a.cfg.MaxEvents {
		return ErrEventLimit
	}

	segmentName := a.state.currentSegment
	if event.Kind == eventKindHit && event.DotID != "" {
		if origin, exists := a.state.dotSegments[event.DotID]; exists {
			segmentName = origin
		} else {
			a.state.dotSegments[event.DotID] = a.state.currentSegment
		}
	}

	event.SourceID = sourceID
	event.TargetID = targetID
	event.Segment = segmentName
	a.state.events = append(a.state.events, event)
	a.state.seen[event.Seq] = struct{}{}
	applyEvent(a.state, event)
	return nil
}

func (s *encounterState) resolvePlayer(memberID string) (string, error) {
	member, exists := s.members[memberID]
	if !exists {
		return "", ErrUnknownPlayer
	}
	if !member.Pet {
		return memberID, nil
	}
	ownerID, exists := s.owners[memberID]
	if !exists {
		return "", ErrUnknownOwner
	}
	if _, exists := s.members[ownerID]; !exists {
		return "", ErrUnknownOwner
	}
	return ownerID, nil
}

func (s *encounterState) hasSegment(name string) bool {
	for i := range s.segments {
		if s.segments[i].name == name {
			return true
		}
	}
	return false
}

func (s *encounterState) segmentReport(name string) SegmentReport {
	for i := range s.segments {
		if s.segments[i].name != name {
			continue
		}
		metrics := cloneMetrics(s.segments[i].metrics)
		return SegmentReport{
			Name:    name,
			Metrics: metrics,
			Total:   sumMetrics(metrics),
		}
	}
	return SegmentReport{Name: name, Metrics: map[string]Metric{}}
}

func applyEvent(state *encounterState, event storedEvent) {
	for i := range state.segments {
		if state.segments[i].name != event.Segment {
			continue
		}
		metrics := state.segments[i].metrics
		switch event.Kind {
		case eventKindHit:
			source := metrics[event.SourceID]
			source.Damage += event.Amount - event.Overkill
			source.Overkill += event.Overkill
			source.Hits++
			metrics[event.SourceID] = source

			target := metrics[event.TargetID]
			target.DamageTaken += event.Amount - event.Overkill
			metrics[event.TargetID] = target
		case eventKindHeal:
			source := metrics[event.SourceID]
			source.Healing += event.Amount - event.Overkill
			source.Overheal += event.Overkill
			source.Heals++
			metrics[event.SourceID] = source

			target := metrics[event.TargetID]
			target.HealingReceived += event.Amount - event.Overkill
			metrics[event.TargetID] = target
		case eventKindAbsorb:
			target := metrics[event.TargetID]
			target.Absorbed += event.Amount
			target.Absorbs++
			metrics[event.TargetID] = target
		}
		return
	}
}

func rebuildMetrics(state *encounterState) {
	for i := range state.segments {
		state.segments[i].metrics = zeroMetrics(state.members)
	}
	for _, event := range state.events {
		applyEvent(state, event)
	}
}

func zeroMetrics(members map[string]Member) map[string]Metric {
	metrics := make(map[string]Metric, len(members))
	for id := range members {
		metrics[id] = Metric{}
	}
	return metrics
}

func cloneMetrics(metrics map[string]Metric) map[string]Metric {
	cloned := make(map[string]Metric, len(metrics))
	for id, metric := range metrics {
		cloned[id] = metric
	}
	return cloned
}

func cloneOwners(owners map[string]string) map[string]string {
	cloned := make(map[string]string, len(owners))
	for id, ownerID := range owners {
		cloned[id] = ownerID
	}
	return cloned
}

func cloneState(state *encounterState) *encounterState {
	cloned := &encounterState{
		encounterID:    state.encounterID,
		members:        make(map[string]Member, len(state.members)),
		owners:         cloneOwners(state.owners),
		segments:       make([]segmentState, 0, len(state.segments)),
		currentSegment: state.currentSegment,
		dotSegments:    cloneOwners(state.dotSegments),
		events:         append([]storedEvent(nil), state.events...),
		seen:           make(map[int64]struct{}, len(state.seen)),
		finished:       state.finished,
	}
	for id, member := range state.members {
		cloned.members[id] = member
	}
	for _, segment := range state.segments {
		cloned.segments = append(cloned.segments, segmentState{
			name:    segment.name,
			metrics: cloneMetrics(segment.metrics),
		})
	}
	for seq := range state.seen {
		cloned.seen[seq] = struct{}{}
	}
	return cloned
}

func addMetric(total *Metric, metric Metric) {
	total.Damage += metric.Damage
	total.Overkill += metric.Overkill
	total.DamageTaken += metric.DamageTaken
	total.Healing += metric.Healing
	total.Overheal += metric.Overheal
	total.HealingReceived += metric.HealingReceived
	total.Absorbed += metric.Absorbed
	total.Hits += metric.Hits
	total.Heals += metric.Heals
	total.Absorbs += metric.Absorbs
}

func sumMetrics(metrics map[string]Metric) Metric {
	var total Metric
	for _, metric := range metrics {
		addMetric(&total, metric)
	}
	return total
}

func equalMetrics(left, right map[string]Metric) bool {
	if len(left) != len(right) {
		return false
	}
	for id, metric := range left {
		other, exists := right[id]
		if !exists || metric != other {
			return false
		}
	}
	return true
}

func validEventKind(kind string) bool {
	return kind == eventKindHit || kind == eventKindHeal || kind == eventKindAbsorb
}

func validAmount(amount, excess int64) bool {
	return amount >= 0 && excess >= 0 && excess <= amount
}

func lockAggregators(left, right *CombatMetricAggregator) {
	if left == right || left.order < right.order {
		left.mu.Lock()
		if left != right {
			right.mu.Lock()
		}
		return
	}
	right.mu.Lock()
	left.mu.Lock()
}

func unlockAggregators(left, right *CombatMetricAggregator) {
	if left == right || left.order < right.order {
		if left != right {
			right.mu.Unlock()
		}
		left.mu.Unlock()
		return
	}
	left.mu.Unlock()
	right.mu.Unlock()
}
