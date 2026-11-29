package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDevice    = errors.New("invalid input device")
	ErrDuplicateDevice  = errors.New("duplicate input device identity")
	ErrDeviceAbsent     = errors.New("input device not present")
	ErrUnknownSession   = errors.New("unknown session")
	ErrInvalidSession   = errors.New("invalid session")
	ErrDuplicateSession = errors.New("duplicate session")
	ErrInvalidMode      = errors.New("invalid bind mode")
	ErrSharedDisabled   = errors.New("shared binding disabled for tenant")
	ErrDeviceBusy       = errors.New("device already bound to another session")
	ErrSessionLimit     = errors.New("session device limit reached")
	ErrTenantLimit      = errors.New("tenant binding limit reached")
	ErrGrantNotFound    = errors.New("grant not found")
	ErrNotAssigned      = errors.New("device is not assigned")
	ErrInvalidPolicy    = errors.New("invalid device policy")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	ModeExclusive = "exclusive"
	ModeShared    = "shared"
)

// Device is one physical input device after identity normalization.
type Device struct {
	ID         string
	Vendor     string
	Serial     string
	Port       string
	Node       string
	Class      string
	Present    bool
	AssignedTo string
}

// DevicePolicy is the per-tenant binding budget.
type DevicePolicy struct {
	Tenant               string
	MaxBindings          int
	MaxDevicesPerSession int
	AllowShared          bool
}

// Grant is one session's claim on one device.
type Grant struct {
	ID            string
	SessionID     string
	DeviceID      string
	Mode          string
	AcquiredAt    time.Time
	Revoked       bool
	RevokedReason string
	Preempted     bool
	Notified      bool
}

// State is the current assignment of one device.
type State struct {
	DeviceID  string
	SessionID string
	Assigned  bool
	Mode      string
	Preempted bool
	Queue     []string
}

// InputDeviceArbiter gives one session exclusive control of an input device.
type InputDeviceArbiter struct {
	policy map[string]DevicePolicy
}

func NewInputDeviceArbiter() *InputDeviceArbiter {
	return &InputDeviceArbiter{policy: map[string]DevicePolicy{}}
}

func (a *InputDeviceArbiter) SetNow(now time.Time) {
}

func (a *InputDeviceArbiter) AddDevice(d Device) (Device, error) {
	return Device{}, errNotImplemented
}

func (a *InputDeviceArbiter) RemoveDevice(deviceID string) (State, error) {
	return State{}, errNotImplemented
}

func (a *InputDeviceArbiter) Enumerate() ([]Device, error) {
	return nil, errNotImplemented
}

func (a *InputDeviceArbiter) CreateSession(sessionID, tenant string) error {
	return errNotImplemented
}

func (a *InputDeviceArbiter) EndSession(sessionID string) (int, error) {
	return 0, errNotImplemented
}

func (a *InputDeviceArbiter) Bind(sessionID, deviceID, mode string) (Grant, error) {
	return Grant{}, errNotImplemented
}

func (a *InputDeviceArbiter) Unbind(grantID, reason string) (State, error) {
	return State{}, errNotImplemented
}

func (a *InputDeviceArbiter) Rebind(sessionID string) ([]Grant, error) {
	return nil, errNotImplemented
}

func (a *InputDeviceArbiter) Grant(grantID string) (Grant, error) {
	return Grant{}, errNotImplemented
}

func (a *InputDeviceArbiter) Release(sessionID string) (int, error) {
	return 0, errNotImplemented
}

func (a *InputDeviceArbiter) Preempt(deviceID, sessionID, reason string) (State, error) {
	return State{}, errNotImplemented
}

func (a *InputDeviceArbiter) Policy(tenant string) (DevicePolicy, error) {
	return DevicePolicy{}, errNotImplemented
}

func (a *InputDeviceArbiter) SetPolicy(tenant string, p DevicePolicy) error {
	return errNotImplemented
}

func (a *InputDeviceArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *InputDeviceArbiter) Restore(data []byte) error {
	return errNotImplemented
}
