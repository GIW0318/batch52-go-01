package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant      = errors.New("tenant does not match the loaded deck")
	ErrInvalidZone        = errors.New("zone definition is invalid")
	ErrDuplicateZone      = errors.New("zone id is defined twice")
	ErrUnknownZone        = errors.New("zone is not configured")
	ErrInvalidMode        = errors.New("anti passback mode is not supported")
	ErrCapacityBelowUsage = errors.New("zone capacity is below current occupancy")
	ErrInvalidEvent       = errors.New("badge event is incomplete")
	ErrInvalidDirection   = errors.New("direction must be in or out")
	ErrInvalidCardStatus  = errors.New("card status is not supported")
	ErrCardUnknown        = errors.New("card has never been presented")
	ErrNotPresent         = errors.New("card is not inside any zone")
	ErrInvalidPermit      = errors.New("escort permit request is invalid")
	ErrInvalidReason      = errors.New("reset reason must not be blank")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	DirectionIn  = "in"
	DirectionOut = "out"

	ModeHard = "hard"
	ModeSoft = "soft"

	CardActive  = "active"
	CardBlocked = "blocked"
	CardLost    = "lost"
)

// Verdict reasons for rejected or flagged swipes.
const (
	ReasonCardBlocked       = "card_blocked"
	ReasonPassback          = "passback"
	ReasonNoEntry           = "no_entry"
	ReasonZoneFull          = "zone_full"
	ReasonEscortRequired    = "escort_required"
	ReasonEscortUnavailable = "escort_unavailable"
	ReasonEscortExpired     = "escort_expired"
)

// ArbiterConfig holds the default anti passback mode for zones without a rule.
type ArbiterConfig struct {
	DefaultMode string
}

// Zone is one controlled area.
type Zone struct {
	ID             string
	Capacity       int
	EscortRequired bool
}

// Rule overrides the anti passback mode of a zone at load time.
type Rule struct {
	Zone string
	Mode string
}

// BadgeEvent is one badge reader sample.
type BadgeEvent struct {
	EventID   string
	Tenant    string
	CardID    string
	Zone      string
	Direction string
	Status    string
	At        time.Time
}

// Verdict is the decision for a single badge event.
type Verdict struct {
	EventID   string
	CardID    string
	Zone      string
	Direction string
	Allowed   bool
	Reason    string
	Violation bool
	Occupancy int
}

// Usage reports the live occupancy of a zone.
type Usage struct {
	Zone     string
	Count    int
	Capacity int
	Mode     string
}

// Permit authorises one visitor to enter a zone with an escort.
type Permit struct {
	CardID    string
	Zone      string
	Escorter  string
	ExpiresAt time.Time
}

// Delta is the difference between the arbiter count and a supplied count.
type Delta struct {
	Zone     string
	Expected int
	Actual   int
	Diff     int
}

type permitKey struct {
	card string
	zone string
}

type resetRecord struct {
	CardID      string    `json:"card_id"`
	Reason      string    `json:"reason"`
	BeforeZone  string    `json:"before_zone"`
	AfterZone   string    `json:"after_zone"`
	BeforeCount int       `json:"before_count"`
	AfterCount  int       `json:"after_count"`
	RecordedAt  time.Time `json:"recorded_at"`
}

type snapshotPayload struct {
	Version     int                `json:"version"`
	Tenant      string             `json:"tenant"`
	DefaultMode string             `json:"default_mode"`
	Now         time.Time          `json:"now"`
	Zones       []Zone             `json:"zones"`
	Modes       map[string]string  `json:"modes"`
	Counts      map[string]int     `json:"counts"`
	Locations   map[string]string  `json:"locations"`
	Known       []string           `json:"known"`
	Permits     []Permit           `json:"permits"`
	Events      map[string]Verdict `json:"events"`
	Registered  []string           `json:"registered"`
	Resets      []resetRecord      `json:"resets,omitempty"`
}

const snapshotVersion = 1

type AntiPassbackArbiter struct {
	mu sync.Mutex

	cfg    ArbiterConfig
	now    time.Time
	tenant string

	zones map[string]Zone
	modes map[string]string

	counts     map[string]int
	locations  map[string]string
	known      map[string]bool
	registered map[string]bool

	permits map[permitKey]Permit
	seen    map[string]Verdict
	resets  []resetRecord
}

func NewAntiPassbackArbiter(cfg ArbiterConfig) *AntiPassbackArbiter {
	return &AntiPassbackArbiter{
		cfg:        cfg,
		now:        time.Now(),
		zones:      make(map[string]Zone),
		modes:      make(map[string]string),
		counts:     make(map[string]int),
		locations:  make(map[string]string),
		known:      make(map[string]bool),
		registered: make(map[string]bool),
		permits:    make(map[permitKey]Permit),
		seen:       make(map[string]Verdict),
	}
}

func (a *AntiPassbackArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

func (a *AntiPassbackArbiter) Load(tenant string, zones []Zone, rules []Rule) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return ErrInvalidTenant
	}
	if len(zones) == 0 {
		return ErrInvalidZone
	}

	defaultMode := strings.TrimSpace(a.cfg.DefaultMode)
	if defaultMode == "" {
		defaultMode = ModeHard
	}
	if !validMode(defaultMode) {
		return ErrInvalidMode
	}

	nextZones := make(map[string]Zone, len(zones))
	nextModes := make(map[string]string, len(zones))
	for _, zone := range zones {
		id := strings.TrimSpace(zone.ID)
		if id == "" || zone.Capacity < 0 {
			return ErrInvalidZone
		}
		if _, exists := nextZones[id]; exists {
			return ErrDuplicateZone
		}
		zone.ID = id
		nextZones[id] = zone
		nextModes[id] = defaultMode
	}

	for _, rule := range rules {
		id := strings.TrimSpace(rule.Zone)
		if _, exists := nextZones[id]; !exists {
			return ErrUnknownZone
		}
		mode := strings.TrimSpace(rule.Mode)
		if !validMode(mode) {
			return ErrInvalidMode
		}
		nextModes[id] = mode
	}

	for id, zone := range nextZones {
		if a.counts[id] > zone.Capacity {
			return ErrCapacityBelowUsage
		}
	}

	nextCounts := make(map[string]int, len(nextZones))
	for id := range nextZones {
		nextCounts[id] = a.counts[id]
	}

	nextLocations := make(map[string]string)
	for card, id := range a.locations {
		if _, exists := nextZones[id]; exists {
			nextLocations[card] = id
		}
	}

	nextPermits := make(map[permitKey]Permit)
	for key, permit := range a.permits {
		if _, exists := nextZones[key.zone]; exists {
			nextPermits[key] = permit
		}
	}

	a.tenant = tenant
	a.zones = nextZones
	a.modes = nextModes
	a.counts = nextCounts
	a.locations = nextLocations
	a.permits = nextPermits
	return nil
}

func (a *AntiPassbackArbiter) Swipe(ev BadgeEvent) (Verdict, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	eventID := strings.TrimSpace(ev.EventID)
	cardID := strings.TrimSpace(ev.CardID)
	if eventID == "" || cardID == "" {
		return Verdict{}, ErrInvalidEvent
	}
	if first, exists := a.seen[eventID]; exists {
		return first, nil
	}

	tenant := strings.TrimSpace(ev.Tenant)
	if tenant != a.tenant {
		return Verdict{}, ErrInvalidTenant
	}

	zoneID := strings.TrimSpace(ev.Zone)
	zone, exists := a.zones[zoneID]
	if !exists {
		return Verdict{}, ErrUnknownZone
	}

	direction := strings.TrimSpace(ev.Direction)
	if direction != DirectionIn && direction != DirectionOut {
		return Verdict{}, ErrInvalidDirection
	}

	status := strings.TrimSpace(ev.Status)
	if status != CardActive && status != CardBlocked && status != CardLost {
		return Verdict{}, ErrInvalidCardStatus
	}

	if !a.known[cardID] {
		a.known[cardID] = true
	}
	if !a.registered[cardID] {
		a.registered[cardID] = true
	}

	verdict := Verdict{
		EventID:   eventID,
		CardID:    cardID,
		Zone:      zoneID,
		Direction: direction,
	}

	if status == CardBlocked || status == CardLost {
		verdict.Reason = ReasonCardBlocked
		verdict.Occupancy = a.counts[zoneID]
		a.seen[eventID] = verdict
		return verdict, nil
	}

	mode := a.modes[zoneID]
	currentZone := a.locations[cardID]

	if direction == DirectionIn && currentZone == zoneID {
		verdict.Violation = true
		if mode == ModeHard {
			verdict.Reason = ReasonPassback
			verdict.Occupancy = a.counts[zoneID]
			a.seen[eventID] = verdict
			return verdict, nil
		}
		verdict.Allowed = true
		verdict.Occupancy = a.counts[zoneID]
		a.seen[eventID] = verdict
		return verdict, nil
	}

	if direction == DirectionOut && currentZone != zoneID {
		verdict.Violation = true
		if mode == ModeHard {
			verdict.Reason = ReasonNoEntry
			verdict.Occupancy = a.counts[zoneID]
			a.seen[eventID] = verdict
			return verdict, nil
		}
		verdict.Allowed = true
		verdict.Occupancy = a.counts[zoneID]
		a.seen[eventID] = verdict
		return verdict, nil
	}

	if direction == DirectionOut {
		a.release(cardID, zoneID)
		verdict.Allowed = true
		verdict.Occupancy = a.counts[zoneID]
		a.seen[eventID] = verdict
		return verdict, nil
	}

	if a.counts[zoneID] >= zone.Capacity {
		verdict.Reason = ReasonZoneFull
		verdict.Occupancy = a.counts[zoneID]
		a.seen[eventID] = verdict
		return verdict, nil
	}

	if zone.EscortRequired {
		if reason := a.escortReason(cardID, zoneID); reason != "" {
			verdict.Reason = reason
			verdict.Occupancy = a.counts[zoneID]
			a.seen[eventID] = verdict
			return verdict, nil
		}
	}

	if currentZone != "" && currentZone != zoneID {
		a.decrement(currentZone)
	}
	a.counts[zoneID]++
	a.locations[cardID] = zoneID
	verdict.Allowed = true
	verdict.Occupancy = a.counts[zoneID]
	a.seen[eventID] = verdict
	return verdict, nil
}

func (a *AntiPassbackArbiter) Where(cardID string) (Zone, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	cardID = strings.TrimSpace(cardID)
	if !a.known[cardID] {
		return Zone{}, ErrCardUnknown
	}
	zoneID := a.locations[cardID]
	if zoneID == "" {
		return Zone{}, ErrNotPresent
	}
	zone, exists := a.zones[zoneID]
	if !exists {
		return Zone{}, ErrNotPresent
	}
	return zone, nil
}

func (a *AntiPassbackArbiter) Occupancy(zoneID string) (Usage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	zoneID = strings.TrimSpace(zoneID)
	zone, exists := a.zones[zoneID]
	if !exists {
		return Usage{}, ErrUnknownZone
	}
	return Usage{
		Zone:     zoneID,
		Count:    a.counts[zoneID],
		Capacity: zone.Capacity,
		Mode:     a.modes[zoneID],
	}, nil
}

func (a *AntiPassbackArbiter) SetMode(zoneID, mode string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	zoneID = strings.TrimSpace(zoneID)
	if _, exists := a.zones[zoneID]; !exists {
		return ErrUnknownZone
	}
	mode = strings.TrimSpace(mode)
	if !validMode(mode) {
		return ErrInvalidMode
	}
	a.modes[zoneID] = mode
	return nil
}

func (a *AntiPassbackArbiter) Grant(cardID, zoneID, escorter string, ttl time.Duration) (Permit, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	cardID = strings.TrimSpace(cardID)
	zoneID = strings.TrimSpace(zoneID)
	escorter = strings.TrimSpace(escorter)
	if cardID == "" || escorter == "" || ttl <= 0 {
		return Permit{}, ErrInvalidPermit
	}
	if _, exists := a.zones[zoneID]; !exists {
		return Permit{}, ErrUnknownZone
	}

	permit := Permit{
		CardID:    cardID,
		Zone:      zoneID,
		Escorter:  escorter,
		ExpiresAt: a.now.Add(ttl),
	}
	a.permits[permitKey{card: cardID, zone: zoneID}] = permit
	return permit, nil
}

func (a *AntiPassbackArbiter) Reset(cardID, reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrInvalidReason
	}

	cardID = strings.TrimSpace(cardID)
	if !a.registered[cardID] {
		return ErrCardUnknown
	}

	beforeZone := a.locations[cardID]
	beforeCount := a.counts[beforeZone]
	if beforeZone != "" {
		a.release(cardID, beforeZone)
	}
	delete(a.registered, cardID)

	a.resets = append(a.resets, resetRecord{
		CardID:      cardID,
		Reason:      reason,
		BeforeZone:  beforeZone,
		AfterZone:   "",
		BeforeCount: beforeCount,
		AfterCount:  a.counts[beforeZone],
		RecordedAt:  a.now,
	})
	return nil
}

func (a *AntiPassbackArbiter) Reconcile(counts map[string]int) ([]Delta, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	deltas := make([]Delta, 0, len(counts))
	for zoneID, actual := range counts {
		zoneID = strings.TrimSpace(zoneID)
		if _, exists := a.zones[zoneID]; !exists {
			return nil, ErrUnknownZone
		}
		expected := a.counts[zoneID]
		deltas = append(deltas, Delta{
			Zone:     zoneID,
			Expected: expected,
			Actual:   actual,
			Diff:     expected - actual,
		})
	}
	sort.Slice(deltas, func(i, j int) bool {
		return deltas[i].Zone < deltas[j].Zone
	})
	return deltas, nil
}

func (a *AntiPassbackArbiter) Sweep(now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	removed := 0
	for key, permit := range a.permits {
		if !permit.ExpiresAt.After(now) {
			delete(a.permits, key)
			removed++
		}
	}
	return removed
}

func (a *AntiPassbackArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Tenant:      a.tenant,
		DefaultMode: strings.TrimSpace(a.cfg.DefaultMode),
		Now:         a.now,
		Modes:       cloneStringMap(a.modes),
		Counts:      cloneIntMap(a.counts),
		Locations:   cloneStringMap(a.locations),
		Events:      cloneVerdictMap(a.seen),
	}
	if payload.DefaultMode == "" {
		payload.DefaultMode = ModeHard
	}

	payload.Zones = make([]Zone, 0, len(a.zones))
	for _, zone := range a.zones {
		payload.Zones = append(payload.Zones, zone)
	}
	sort.Slice(payload.Zones, func(i, j int) bool {
		return payload.Zones[i].ID < payload.Zones[j].ID
	})

	payload.Known = make([]string, 0, len(a.known))
	for card := range a.known {
		payload.Known = append(payload.Known, card)
	}
	sort.Strings(payload.Known)

	payload.Registered = make([]string, 0, len(a.registered))
	for card := range a.registered {
		payload.Registered = append(payload.Registered, card)
	}
	sort.Strings(payload.Registered)

	payload.Permits = make([]Permit, 0, len(a.permits))
	for _, permit := range a.permits {
		payload.Permits = append(payload.Permits, permit)
	}
	sort.Slice(payload.Permits, func(i, j int) bool {
		if payload.Permits[i].Zone != payload.Permits[j].Zone {
			return payload.Permits[i].Zone < payload.Permits[j].Zone
		}
		return payload.Permits[i].CardID < payload.Permits[j].CardID
	})

	payload.Resets = append([]resetRecord(nil), a.resets...)
	return json.Marshal(payload)
}

func (a *AntiPassbackArbiter) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	tenant := strings.TrimSpace(payload.Tenant)
	if tenant == "" && len(payload.Zones) > 0 {
		return ErrBadSnapshot
	}

	defaultMode := strings.TrimSpace(payload.DefaultMode)
	if defaultMode == "" {
		defaultMode = ModeHard
	}
	if !validMode(defaultMode) {
		return ErrBadSnapshot
	}

	nextZones := make(map[string]Zone, len(payload.Zones))
	nextModes := make(map[string]string, len(payload.Zones))
	for _, zone := range payload.Zones {
		id := strings.TrimSpace(zone.ID)
		if id == "" || zone.Capacity < 0 {
			return ErrBadSnapshot
		}
		if _, exists := nextZones[id]; exists {
			return ErrBadSnapshot
		}
		zone.ID = id
		nextZones[id] = zone
		mode, exists := payload.Modes[id]
		if !exists || !validMode(strings.TrimSpace(mode)) {
			return ErrBadSnapshot
		}
		nextModes[id] = strings.TrimSpace(mode)
	}
	if len(payload.Modes) != len(nextZones) {
		return ErrBadSnapshot
	}
	for id := range payload.Modes {
		if _, exists := nextZones[id]; !exists {
			return ErrBadSnapshot
		}
	}

	nextCounts := make(map[string]int, len(nextZones))
	for id, zone := range nextZones {
		count, exists := payload.Counts[id]
		if !exists || count < 0 || count > zone.Capacity {
			return ErrBadSnapshot
		}
		nextCounts[id] = count
	}
	if len(payload.Counts) != len(nextZones) {
		return ErrBadSnapshot
	}
	for id := range payload.Counts {
		if _, exists := nextZones[id]; !exists {
			return ErrBadSnapshot
		}
	}

	nextLocations := make(map[string]string, len(payload.Locations))
	for card, zoneID := range payload.Locations {
		card = strings.TrimSpace(card)
		zoneID = strings.TrimSpace(zoneID)
		if card == "" {
			return ErrBadSnapshot
		}
		if _, exists := nextZones[zoneID]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := nextLocations[card]; exists {
			return ErrBadSnapshot
		}
		nextLocations[card] = zoneID
	}

	derivedCounts := make(map[string]int, len(nextZones))
	for _, zoneID := range nextLocations {
		derivedCounts[zoneID]++
	}
	for id, count := range nextCounts {
		if derivedCounts[id] != count {
			return ErrBadSnapshot
		}
	}

	nextKnown := make(map[string]bool, len(payload.Known))
	for _, card := range payload.Known {
		card = strings.TrimSpace(card)
		if card == "" {
			return ErrBadSnapshot
		}
		nextKnown[card] = true
	}
	nextRegistered := make(map[string]bool, len(payload.Registered))
	for _, card := range payload.Registered {
		card = strings.TrimSpace(card)
		if card == "" || !nextKnown[card] {
			return ErrBadSnapshot
		}
		nextRegistered[card] = true
	}
	for card := range nextLocations {
		if !nextKnown[card] || !nextRegistered[card] {
			return ErrBadSnapshot
		}
	}

	nextPermits := make(map[permitKey]Permit, len(payload.Permits))
	for _, permit := range payload.Permits {
		card := strings.TrimSpace(permit.CardID)
		zoneID := strings.TrimSpace(permit.Zone)
		escorter := strings.TrimSpace(permit.Escorter)
		if card == "" || escorter == "" {
			return ErrBadSnapshot
		}
		if _, exists := nextZones[zoneID]; !exists {
			return ErrBadSnapshot
		}
		key := permitKey{card: card, zone: zoneID}
		if _, exists := nextPermits[key]; exists {
			return ErrBadSnapshot
		}
		permit.CardID = card
		permit.Zone = zoneID
		permit.Escorter = escorter
		nextPermits[key] = permit
	}

	nextSeen := make(map[string]Verdict, len(payload.Events))
	for eventID, verdict := range payload.Events {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" || strings.TrimSpace(verdict.EventID) != eventID {
			return ErrBadSnapshot
		}
		if _, exists := nextZones[strings.TrimSpace(verdict.Zone)]; !exists {
			return ErrBadSnapshot
		}
		nextSeen[eventID] = verdict
	}

	a.cfg.DefaultMode = defaultMode
	a.now = payload.Now
	a.tenant = tenant
	a.zones = nextZones
	a.modes = nextModes
	a.counts = nextCounts
	a.locations = nextLocations
	a.known = nextKnown
	a.registered = nextRegistered
	a.permits = nextPermits
	a.seen = nextSeen
	a.resets = append([]resetRecord(nil), payload.Resets...)
	return nil
}

func validMode(mode string) bool {
	return mode == ModeHard || mode == ModeSoft
}

func (a *AntiPassbackArbiter) release(cardID, zoneID string) {
	if zoneID == "" {
		return
	}
	a.decrement(zoneID)
	delete(a.locations, cardID)
}

func (a *AntiPassbackArbiter) decrement(zoneID string) {
	if a.counts[zoneID] <= 1 {
		a.counts[zoneID] = 0
		return
	}
	a.counts[zoneID]--
}

func (a *AntiPassbackArbiter) escortReason(cardID, zoneID string) string {
	key := permitKey{card: cardID, zone: zoneID}
	permit, hasPermit := a.permits[key]

	validEscorter := false
	expiredEscorter := false
	for _, candidate := range a.permits {
		if candidate.Zone != zoneID || candidate.Escorter != cardID {
			continue
		}
		if candidate.ExpiresAt.After(a.now) {
			validEscorter = true
		} else {
			expiredEscorter = true
		}
	}

	if hasPermit {
		if permit.ExpiresAt.After(a.now) {
			if a.locations[permit.Escorter] == zoneID || validEscorter {
				return ""
			}
			return ReasonEscortUnavailable
		}
		if validEscorter {
			return ""
		}
		return ReasonEscortExpired
	}

	if validEscorter {
		return ""
	}
	if expiredEscorter {
		return ReasonEscortExpired
	}
	return ReasonEscortRequired
}

func cloneStringMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneIntMap(src map[string]int) map[string]int {
	dst := make(map[string]int, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneVerdictMap(src map[string]Verdict) map[string]Verdict {
	dst := make(map[string]Verdict, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}
