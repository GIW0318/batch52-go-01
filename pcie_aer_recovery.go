package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrDeviceNotFound = errors.New("device not found")
	ErrDeviceExists   = errors.New("device already registered")
	ErrInvalidDevice  = errors.New("invalid device")
	ErrDeviceQuota    = errors.New("device quota exceeded")
	ErrInvalidRecord  = errors.New("invalid error record")
	ErrQuarantined    = errors.New("device is quarantined")
	ErrNoRecovery     = errors.New("device has no pending recovery")
	ErrCooldown       = errors.New("device is cooling down")
	ErrInvalidPolicy  = errors.New("invalid aer policy")
	ErrInvalidReason  = errors.New("invalid quarantine reason")
	ErrBadState       = errors.New("malformed state payload")
)

// Severity classifies one reported PCIe error.
type Severity int

// Error severities understood by ReportError.
const (
	SeverityCorrectable Severity = iota
	SeverityNonFatal
	SeverityFatal
)

// Actions returned by ReportError.
const (
	ActionCounted    = "counted"
	ActionRecover    = "recover"
	ActionQuarantine = "quarantine"
	ActionThrottled  = "throttled"
)

// Reset levels, escalating from the function upwards.
const (
	LevelNone     = ""
	LevelFunction = "function"
	LevelSlot     = "slot"
	LevelLink     = "link"
)

// Device states.
const (
	StatusOK          = "ok"
	StatusSuspect     = "suspect"
	StatusQuarantined = "quarantined"
)

// Recovery statuses reported by Result.
const (
	StatusRecovered = "recovered"
	StatusCooldown  = "cooldown"
	StatusRejected  = "rejected"
)

// Device is one registered PCIe function.
type Device struct {
	ID     string
	Bridge string
	Slot   string
}

// ErrorRecord is one reported error event.
type ErrorRecord struct {
	Device   string
	At       int64
	Severity Severity
	Code     string
}

// Policy carries the thresholds and hard caps of the recovery engine.
type Policy struct {
	SuspectThreshold   int
	WindowSpan         int64
	MaxEventsPerWindow int
	MaxResetAttempts   int
	CooldownSpan       int64
	MaxHistory         int
	MaxDevices         int
}

// Verdict is the decision taken for one reported error.
type Verdict struct {
	Device string
	Action string
	Level  string
	Count  int
}

// State is the current view of one device.
type State struct {
	Device        string
	Status        string
	Level         string
	Correctable   int
	Quarantined   bool
	CooldownUntil int64
	LastErrorAt   int64
}

// Result is the outcome of one recovery attempt.
type Result struct {
	Device    string
	Level     string
	Status    string
	Recovered bool
	Attempts  int
}

// Event is one entry of the per device history.
type Event struct {
	Device string
	At     int64
	Kind   string
	Level  string
}

// PcieAerRecovery classifies PCIe errors and drives reset or isolation.
type PcieAerRecovery struct {
	mu          sync.Mutex
	initialized bool
	policy      Policy
	devices     map[string]*deviceState
}

type deviceState struct {
	Info Device

	Status      string
	Level       string
	Correctable int

	WindowSet   bool
	WindowStart int64
	WindowCount int

	NonFatalStreak int
	ResetRequests  int

	Quarantined      bool
	QuarantineReason string
	CooldownUntil    int64
	LastErrorAt      int64

	History []Event
}

const (
	stateVersion = 1
	maxInt64     = int64(^uint64(0) >> 1)
)

var defaultPolicy = Policy{
	SuspectThreshold:   3,
	WindowSpan:         1000,
	MaxEventsPerWindow: 16,
	MaxResetAttempts:   3,
	CooldownSpan:       5000,
	MaxHistory:         100,
	MaxDevices:         64,
}

type snapshot struct {
	Version int              `json:"version"`
	Policy  Policy           `json:"policy"`
	Devices []deviceSnapshot `json:"devices"`
}

type deviceSnapshot struct {
	ID               string  `json:"id"`
	Bridge           string  `json:"bridge"`
	Slot             string  `json:"slot"`
	Status           string  `json:"status"`
	Level            string  `json:"level"`
	Correctable      int     `json:"correctable"`
	WindowSet        bool    `json:"window_set"`
	WindowStart      int64   `json:"window_start"`
	WindowCount      int     `json:"window_count"`
	NonFatalStreak   int     `json:"non_fatal_streak"`
	ResetRequests    int     `json:"reset_requests"`
	Quarantined      bool    `json:"quarantined"`
	QuarantineReason string  `json:"quarantine_reason"`
	CooldownUntil    int64   `json:"cooldown_until"`
	LastErrorAt      int64   `json:"last_error_at"`
	History          []Event `json:"history"`
}

// NewPcieAerRecovery builds an empty recovery engine.
func NewPcieAerRecovery() *PcieAerRecovery {
	return &PcieAerRecovery{
		initialized: true,
		policy:      defaultPolicy,
		devices:     make(map[string]*deviceState),
	}
}

// SetPolicy replaces the active recovery policy.
func (r *PcieAerRecovery) SetPolicy(p Policy) error {
	if err := validatePolicy(p); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()
	if len(r.devices) > p.MaxDevices {
		return ErrInvalidPolicy
	}

	r.policy = p
	for _, d := range r.devices {
		r.trimHistoryLocked(d)
	}
	return nil
}

// RegisterDevice registers one PCIe function.
func (r *PcieAerRecovery) RegisterDevice(d Device) error {
	d.ID = strings.TrimSpace(d.ID)
	d.Bridge = strings.TrimSpace(d.Bridge)
	d.Slot = strings.TrimSpace(d.Slot)
	if d.ID == "" {
		return ErrInvalidDevice
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()
	if _, exists := r.devices[d.ID]; exists {
		return ErrDeviceExists
	}
	if len(r.devices) >= r.policy.MaxDevices {
		return ErrDeviceQuota
	}

	r.devices[d.ID] = &deviceState{
		Info:   d,
		Status: StatusOK,
		Level:  LevelNone,
	}
	return nil
}

// ReportError classifies one error record and returns the decision taken.
func (r *PcieAerRecovery) ReportError(rec ErrorRecord) (Verdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(rec.Device)]
	if !ok {
		return Verdict{}, ErrDeviceNotFound
	}
	if rec.Severity < SeverityCorrectable || rec.Severity > SeverityFatal {
		return Verdict{}, ErrInvalidRecord
	}
	if d.Quarantined {
		return Verdict{Device: d.Info.ID, Level: d.Level}, ErrQuarantined
	}

	count := r.recordWindowLocked(d, rec.At)
	if d.LastErrorAt == 0 || rec.At > d.LastErrorAt {
		d.LastErrorAt = rec.At
	}

	if rec.Severity == SeverityFatal {
		r.addHistoryLocked(d, Event{Device: d.Info.ID, At: rec.At, Kind: "fatal", Level: d.Level})
		r.quarantineLocked(d)
		return Verdict{Device: d.Info.ID, Action: ActionQuarantine, Level: LevelNone, Count: count}, nil
	}

	throttled := count > r.policy.MaxEventsPerWindow
	switch rec.Severity {
	case SeverityCorrectable:
		r.addHistoryLocked(d, Event{Device: d.Info.ID, At: rec.At, Kind: "correctable", Level: d.Level})
		d.Correctable = saturatingAddInt(d.Correctable, 1)
		d.NonFatalStreak = 0
		if d.Correctable >= r.policy.SuspectThreshold || count >= r.policy.SuspectThreshold {
			d.Status = StatusSuspect
		}
		if throttled {
			return Verdict{Device: d.Info.ID, Action: ActionThrottled, Level: d.Level, Count: count}, nil
		}
		return Verdict{Device: d.Info.ID, Action: ActionCounted, Level: d.Level, Count: count}, nil

	case SeverityNonFatal:
		r.addHistoryLocked(d, Event{Device: d.Info.ID, At: rec.At, Kind: "nonfatal", Level: d.Level})
		if throttled {
			return Verdict{Device: d.Info.ID, Action: ActionThrottled, Level: d.Level, Count: count}, nil
		}

		d.NonFatalStreak = saturatingAddInt(d.NonFatalStreak, 1)
		d.ResetRequests = saturatingAddInt(d.ResetRequests, 1)
		d.Status = StatusSuspect
		r.advanceBridgeLevelLocked(d, desiredLevel(d.NonFatalStreak))
		return Verdict{Device: d.Info.ID, Action: ActionRecover, Level: d.Level, Count: count}, nil
	}

	return Verdict{}, ErrInvalidRecord
}

// State returns the current view of one device.
func (r *PcieAerRecovery) State(device string) (State, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(device)]
	if !ok {
		return State{}, ErrDeviceNotFound
	}
	return State{
		Device:        d.Info.ID,
		Status:        d.Status,
		Level:         d.Level,
		Correctable:   d.Correctable,
		Quarantined:   d.Quarantined,
		CooldownUntil: d.CooldownUntil,
		LastErrorAt:   d.LastErrorAt,
	}, nil
}

// Recover performs the reset that the current level requires.
func (r *PcieAerRecovery) Recover(device string) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(device)]
	if !ok {
		return Result{}, ErrDeviceNotFound
	}
	if d.Quarantined {
		result := Result{
			Device:   d.Info.ID,
			Level:    d.Level,
			Status:   StatusCooldown,
			Attempts: minInt(d.ResetRequests, r.policy.MaxResetAttempts),
		}
		if d.CooldownUntil != 0 {
			return result, ErrCooldown
		}
		return result, ErrQuarantined
	}
	if d.Level == LevelNone {
		return Result{Device: d.Info.ID}, ErrNoRecovery
	}
	if d.CooldownUntil != 0 {
		return Result{
			Device:   d.Info.ID,
			Level:    d.Level,
			Status:   StatusCooldown,
			Attempts: minInt(d.ResetRequests, r.policy.MaxResetAttempts),
		}, ErrCooldown
	}

	level := d.Level
	if d.ResetRequests > r.policy.MaxResetAttempts {
		result := Result{
			Device:   d.Info.ID,
			Level:    level,
			Status:   StatusRejected,
			Attempts: r.policy.MaxResetAttempts,
		}
		cooldown := addCapped(d.LastErrorAt, r.policy.CooldownSpan)
		if cooldown > d.CooldownUntil {
			d.CooldownUntil = cooldown
		}
		d.QuarantineReason = "reset attempts exhausted"
		r.quarantineLocked(d)
		r.addHistoryLocked(d, Event{Device: d.Info.ID, At: d.LastErrorAt, Kind: "recovery-rejected", Level: level})
		return result, nil
	}

	r.applySuccessfulResetLocked(d, level)
	r.addHistoryLocked(d, Event{Device: d.Info.ID, At: d.LastErrorAt, Kind: "recovered", Level: level})
	return Result{
		Device:    d.Info.ID,
		Level:     level,
		Status:    StatusRecovered,
		Recovered: true,
		Attempts:  1,
	}, nil
}

// Quarantine isolates a device until an operator releases it.
func (r *PcieAerRecovery) Quarantine(device, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(device)]
	if !ok {
		return ErrDeviceNotFound
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrInvalidReason
	}
	level := d.Level
	d.QuarantineReason = reason
	r.quarantineLocked(d)
	r.addHistoryLocked(d, Event{Device: d.Info.ID, At: d.LastErrorAt, Kind: "quarantine", Level: level})
	return nil
}

// Release lifts the isolation of a device and clears its recovery state.
func (r *PcieAerRecovery) Release(device string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(device)]
	if !ok {
		return ErrDeviceNotFound
	}
	d.Quarantined = false
	d.QuarantineReason = ""
	d.CooldownUntil = 0
	d.Status = StatusOK
	d.Level = LevelNone
	clearPendingErrors(d)
	r.addHistoryLocked(d, Event{Device: d.Info.ID, At: d.LastErrorAt, Kind: "released", Level: LevelNone})
	return nil
}

// History returns the retained events of one device in time order.
func (r *PcieAerRecovery) History(device string) ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	d, ok := r.devices[strings.TrimSpace(device)]
	if !ok {
		return nil, ErrDeviceNotFound
	}
	out := append([]Event(nil), d.History...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out, nil
}

// ExportState serialises device states, error windows and reset levels.
func (r *PcieAerRecovery) ExportState() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitializedLocked()

	ids := make([]string, 0, len(r.devices))
	for id := range r.devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	snap := snapshot{Version: stateVersion, Policy: r.policy, Devices: make([]deviceSnapshot, 0, len(ids))}
	for _, id := range ids {
		d := r.devices[id]
		r.trimHistoryLocked(d)
		history := append([]Event(nil), d.History...)
		sort.SliceStable(history, func(i, j int) bool { return history[i].At < history[j].At })
		snap.Devices = append(snap.Devices, deviceSnapshot{
			ID:               d.Info.ID,
			Bridge:           d.Info.Bridge,
			Slot:             d.Info.Slot,
			Status:           d.Status,
			Level:            d.Level,
			Correctable:      d.Correctable,
			WindowSet:        d.WindowSet,
			WindowStart:      d.WindowStart,
			WindowCount:      d.WindowCount,
			NonFatalStreak:   d.NonFatalStreak,
			ResetRequests:    d.ResetRequests,
			Quarantined:      d.Quarantined,
			QuarantineReason: d.QuarantineReason,
			CooldownUntil:    d.CooldownUntil,
			LastErrorAt:      d.LastErrorAt,
			History:          history,
		})
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, ErrBadState
	}
	return data, nil
}

// ImportState replaces the current state with a serialised snapshot.
func (r *PcieAerRecovery) ImportState(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadState
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var snap snapshot
	if err := dec.Decode(&snap); err != nil {
		return ErrBadState
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return ErrBadState
	}
	if snap.Version != stateVersion || validatePolicy(snap.Policy) != nil {
		return ErrBadState
	}
	if len(snap.Devices) > snap.Policy.MaxDevices {
		return ErrBadState
	}

	devices := make(map[string]*deviceState, len(snap.Devices))
	for _, src := range snap.Devices {
		src.ID = strings.TrimSpace(src.ID)
		if src.ID == "" {
			return ErrBadState
		}
		if _, duplicate := devices[src.ID]; duplicate {
			return ErrBadState
		}
		if !validStatus(src.Status) || !validLevel(src.Level) {
			return ErrBadState
		}
		if src.Correctable < 0 || src.WindowCount < 0 || src.NonFatalStreak < 0 ||
			src.ResetRequests < 0 || src.CooldownUntil < 0 {
			return ErrBadState
		}

		status := src.Status
		quarantined := src.Quarantined || src.Status == StatusQuarantined
		if quarantined {
			status = StatusQuarantined
		}

		history := append([]Event(nil), src.History...)
		for i := range history {
			if history[i].Device == "" {
				history[i].Device = src.ID
			}
			if history[i].Device != src.ID {
				return ErrBadState
			}
		}
		sort.SliceStable(history, func(i, j int) bool { return history[i].At < history[j].At })
		if len(history) > snap.Policy.MaxHistory {
			history = append([]Event(nil), history[len(history)-snap.Policy.MaxHistory:]...)
		}

		devices[src.ID] = &deviceState{
			Info:             Device{ID: src.ID, Bridge: strings.TrimSpace(src.Bridge), Slot: strings.TrimSpace(src.Slot)},
			Status:           status,
			Level:            src.Level,
			Correctable:      src.Correctable,
			WindowSet:        src.WindowSet || src.WindowCount > 0,
			WindowStart:      src.WindowStart,
			WindowCount:      src.WindowCount,
			NonFatalStreak:   src.NonFatalStreak,
			ResetRequests:    src.ResetRequests,
			Quarantined:      quarantined,
			QuarantineReason: src.QuarantineReason,
			CooldownUntil:    src.CooldownUntil,
			LastErrorAt:      src.LastErrorAt,
			History:          history,
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.initialized = true
	r.policy = snap.Policy
	r.devices = devices
	return nil
}

func (r *PcieAerRecovery) ensureInitializedLocked() {
	if r.initialized {
		return
	}
	r.initialized = true
	r.policy = defaultPolicy
	if r.devices == nil {
		r.devices = make(map[string]*deviceState)
	}
}

func validatePolicy(p Policy) error {
	if p.SuspectThreshold <= 0 ||
		p.WindowSpan <= 0 ||
		p.MaxEventsPerWindow <= 0 ||
		p.MaxResetAttempts <= 0 ||
		p.CooldownSpan <= 0 ||
		p.MaxHistory <= 0 ||
		p.MaxDevices <= 0 {
		return ErrInvalidPolicy
	}
	return nil
}

func validStatus(status string) bool {
	return status == StatusOK || status == StatusSuspect || status == StatusQuarantined
}

func validLevel(level string) bool {
	return level == LevelNone || level == LevelFunction || level == LevelSlot || level == LevelLink
}

func levelRank(level string) int {
	switch level {
	case LevelFunction:
		return 1
	case LevelSlot:
		return 2
	case LevelLink:
		return 3
	default:
		return 0
	}
}

func desiredLevel(streak int) string {
	switch {
	case streak >= 3:
		return LevelLink
	case streak == 2:
		return LevelSlot
	case streak >= 1:
		return LevelFunction
	default:
		return LevelNone
	}
}

func (r *PcieAerRecovery) recordWindowLocked(d *deviceState, at int64) int {
	if !d.WindowSet {
		d.WindowSet = true
		d.WindowStart = at
		d.WindowCount = 0
	} else if at >= d.WindowStart && at-d.WindowStart >= r.policy.WindowSpan {
		d.WindowStart = at
		d.WindowCount = 0
	}
	d.WindowCount = saturatingAddInt(d.WindowCount, 1)
	return d.WindowCount
}

func (r *PcieAerRecovery) bridgeLevelLocked(d *deviceState) string {
	level := LevelNone
	key := bridgeKey(d.Info)
	for _, other := range r.devices {
		if bridgeKey(other.Info) == key && !other.Quarantined && levelRank(other.Level) > levelRank(level) {
			level = other.Level
		}
	}
	return level
}

func (r *PcieAerRecovery) advanceBridgeLevelLocked(d *deviceState, candidate string) {
	level := r.bridgeLevelLocked(d)
	if levelRank(candidate) > levelRank(level) {
		level = candidate
		key := bridgeKey(d.Info)
		for _, other := range r.devices {
			if bridgeKey(other.Info) != key || other.Quarantined {
				continue
			}
			other.Level = level
			if other.Status == StatusOK {
				other.Status = StatusSuspect
			}
		}
	}
	if levelRank(level) > levelRank(d.Level) {
		d.Level = level
	}
}

func bridgeKey(d Device) string {
	if d.Bridge != "" {
		return "bridge:" + d.Bridge
	}
	return "device:" + d.ID
}

func (r *PcieAerRecovery) applySuccessfulResetLocked(target *deviceState, level string) {
	key := bridgeKey(target.Info)
	for _, d := range r.devices {
		if d.Quarantined {
			continue
		}
		if !resetScopeContains(target, d, level, key) {
			continue
		}
		d.Status = StatusOK
		d.Level = LevelNone
		clearPendingErrors(d)
	}
}

func resetScopeContains(target, d *deviceState, level, bridge string) bool {
	if d == target {
		return true
	}
	if bridgeKey(d.Info) != bridge {
		return false
	}
	switch level {
	case LevelLink:
		return true
	case LevelSlot:
		return target.Info.Slot != "" && d.Info.Slot == target.Info.Slot
	case LevelFunction:
		return false
	default:
		return false
	}
}

func clearPendingErrors(d *deviceState) {
	d.Correctable = 0
	d.WindowSet = false
	d.WindowStart = 0
	d.WindowCount = 0
	d.NonFatalStreak = 0
	d.ResetRequests = 0
}

func (r *PcieAerRecovery) quarantineLocked(d *deviceState) {
	d.Quarantined = true
	d.Status = StatusQuarantined
	d.Level = LevelNone
	d.NonFatalStreak = 0
	d.ResetRequests = 0
}

func (r *PcieAerRecovery) addHistoryLocked(d *deviceState, event Event) {
	d.History = append(d.History, event)
	sort.SliceStable(d.History, func(i, j int) bool { return d.History[i].At < d.History[j].At })
	r.trimHistoryLocked(d)
}

func (r *PcieAerRecovery) trimHistoryLocked(d *deviceState) {
	if r.policy.MaxHistory <= 0 || len(d.History) <= r.policy.MaxHistory {
		return
	}
	d.History = append([]Event(nil), d.History[len(d.History)-r.policy.MaxHistory:]...)
}

func saturatingAddInt(v, delta int) int {
	maxInt := int(^uint(0) >> 1)
	if delta > 0 && v > maxInt-delta {
		return maxInt
	}
	return v + delta
}

func addCapped(base, delta int64) int64 {
	if delta > 0 && base > maxInt64-delta {
		return maxInt64
	}
	return base + delta
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
