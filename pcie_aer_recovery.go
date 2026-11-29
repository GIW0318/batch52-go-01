package task

import "errors"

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
}

// NewPcieAerRecovery builds an empty recovery engine.
func NewPcieAerRecovery() *PcieAerRecovery {
	return &PcieAerRecovery{}
}

// SetPolicy replaces the active recovery policy.
func (r *PcieAerRecovery) SetPolicy(p Policy) error {
	return errNotImplemented
}

// RegisterDevice registers one PCIe function.
func (r *PcieAerRecovery) RegisterDevice(d Device) error {
	return errNotImplemented
}

// ReportError classifies one error record and returns the decision taken.
func (r *PcieAerRecovery) ReportError(rec ErrorRecord) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// State returns the current view of one device.
func (r *PcieAerRecovery) State(device string) (State, error) {
	return State{}, errNotImplemented
}

// Recover performs the reset that the current level requires.
func (r *PcieAerRecovery) Recover(device string) (Result, error) {
	return Result{}, errNotImplemented
}

// Quarantine isolates a device until an operator releases it.
func (r *PcieAerRecovery) Quarantine(device, reason string) error {
	return errNotImplemented
}

// Release lifts the isolation of a device and clears its recovery state.
func (r *PcieAerRecovery) Release(device string) error {
	return errNotImplemented
}

// History returns the retained events of one device in time order.
func (r *PcieAerRecovery) History(device string) ([]Event, error) {
	return nil, errNotImplemented
}

// ExportState serialises device states, error windows and reset levels.
func (r *PcieAerRecovery) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the current state with a serialised snapshot.
func (r *PcieAerRecovery) ImportState(data []byte) error {
	return errNotImplemented
}
