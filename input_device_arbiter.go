package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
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

	snapshotVersion = 1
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

type deviceRecord struct {
	Device
	grantID     string
	queue       []string
	preempted   bool
	reservedFor string
}

type sessionRecord struct {
	ID      string
	Tenant  string
	Active  bool
	Grants  map[string]struct{}
	Pending map[string]string
}

// InputDeviceArbiter gives one session exclusive control of an input device.
type InputDeviceArbiter struct {
	mu        sync.Mutex
	now       time.Time
	nextGrant uint64
	devices   map[string]*deviceRecord
	sessions  map[string]*sessionRecord
	grants    map[string]*Grant
	policy    map[string]DevicePolicy
}

func NewInputDeviceArbiter() *InputDeviceArbiter {
	return &InputDeviceArbiter{
		devices:  make(map[string]*deviceRecord),
		sessions: make(map[string]*sessionRecord),
		grants:   make(map[string]*Grant),
		policy:   make(map[string]DevicePolicy),
	}
}

func (a *InputDeviceArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

func (a *InputDeviceArbiter) AddDevice(d Device) (Device, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normalized, ok := normalizeDevice(d)
	if !ok {
		return Device{}, ErrInvalidDevice
	}
	if _, exists := a.devices[normalized.ID]; exists {
		return Device{}, ErrDuplicateDevice
	}

	dr := &deviceRecord{Device: normalized}
	dr.reservedFor = a.pendingOwnerForDeviceLocked(normalized.ID)
	a.devices[normalized.ID] = dr
	return dr.Device, nil
}

func (a *InputDeviceArbiter) RemoveDevice(deviceID string) (State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	dr := a.devices[deviceID]
	if dr == nil || !dr.Present {
		return State{}, ErrDeviceAbsent
	}

	state := a.stateLocked(deviceID)
	if dr.grantID != "" {
		if grant := a.grants[dr.grantID]; grant != nil && !grant.Revoked {
			sessionID := grant.SessionID
			a.revokeGrantLocked(grant, "device-removed", false, false)
			if session := a.sessions[sessionID]; session != nil && session.Active {
				session.Pending[deviceID] = normalizeMode(grant.Mode)
				dr.reservedFor = sessionID
			}
		}
	}

	dr.grantID = ""
	dr.AssignedTo = ""
	dr.Present = false
	delete(a.devices, deviceID)

	state.Assigned = false
	state.SessionID = ""
	state.Mode = ""
	return state, nil
}

func (a *InputDeviceArbiter) Enumerate() ([]Device, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	ids := make([]string, 0, len(a.devices))
	for id := range a.devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	devices := make([]Device, 0, len(ids))
	for _, id := range ids {
		dr := a.devices[id]
		device := dr.Device
		device.Present = true
		device.AssignedTo = dr.AssignedTo
		if dr.grantID == "" {
			device.AssignedTo = ""
		}
		devices = append(devices, device)
	}
	return devices, nil
}

func (a *InputDeviceArbiter) CreateSession(sessionID, tenant string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	tenant = strings.TrimSpace(tenant)
	if sessionID == "" || tenant == "" {
		return ErrInvalidSession
	}
	if _, exists := a.sessions[sessionID]; exists {
		return ErrDuplicateSession
	}
	a.sessions[sessionID] = &sessionRecord{
		ID:      sessionID,
		Tenant:  tenant,
		Active:  true,
		Grants:  make(map[string]struct{}),
		Pending: make(map[string]string),
	}
	return nil
}

func (a *InputDeviceArbiter) EndSession(sessionID string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	session := a.sessions[sessionID]
	if session == nil || !session.Active {
		return 0, ErrUnknownSession
	}

	released := a.releaseSessionLocked(session, "session-ended", true)
	session.Active = false
	return released, nil
}

func (a *InputDeviceArbiter) Bind(sessionID, deviceID, mode string) (Grant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	deviceID = strings.TrimSpace(deviceID)
	session := a.sessions[sessionID]
	if session == nil || !session.Active {
		return Grant{}, ErrUnknownSession
	}
	dr := a.devices[deviceID]
	if dr == nil || !dr.Present {
		return Grant{}, ErrDeviceAbsent
	}

	mode = normalizeMode(mode)
	if mode == "" {
		return Grant{}, ErrInvalidMode
	}
	policy, ok := a.policy[session.Tenant]
	if !ok {
		return Grant{}, ErrInvalidPolicy
	}
	if mode == ModeShared && !policy.AllowShared {
		return Grant{}, ErrSharedDisabled
	}

	if dr.grantID != "" {
		if grant := a.grants[dr.grantID]; grant != nil && !grant.Revoked {
			if grant.SessionID == sessionID {
				return Grant{}, ErrDeviceBusy
			}
		}
		a.enqueueSessionLocked(dr, sessionID)
		return Grant{}, ErrDeviceBusy
	}
	if dr.reservedFor != "" && dr.reservedFor != sessionID {
		a.enqueueSessionLocked(dr, sessionID)
		return Grant{}, ErrDeviceBusy
	}

	a.pruneQueueLocked(dr)
	if len(dr.queue) > 0 && dr.queue[0] != sessionID && dr.reservedFor != sessionID {
		if !containsString(dr.queue, sessionID) {
			dr.queue = append(dr.queue, sessionID)
		}
		return Grant{}, ErrDeviceBusy
	}

	if err := a.checkBindQuotaLocked(session, policy); err != nil {
		return Grant{}, err
	}

	grant := a.createGrantLocked(sessionID, deviceID, mode)
	dr.grantID = grant.ID
	dr.AssignedTo = sessionID
	dr.preempted = false
	dr.reservedFor = ""
	delete(session.Pending, deviceID)
	a.removeFromQueueLocked(dr, sessionID)
	return *grant, nil
}

func (a *InputDeviceArbiter) Unbind(grantID, reason string) (State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	grant := a.grants[grantID]
	if grant == nil {
		return State{}, ErrGrantNotFound
	}
	if !grant.Revoked {
		a.revokeGrantLocked(grant, reason, false, false)
	}
	return a.stateLocked(grant.DeviceID), nil
}

func (a *InputDeviceArbiter) Rebind(sessionID string) ([]Grant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	session := a.sessions[sessionID]
	if session == nil || !session.Active {
		return nil, ErrUnknownSession
	}

	ids := make([]string, 0, len(session.Pending))
	for deviceID := range session.Pending {
		ids = append(ids, deviceID)
	}
	sort.Strings(ids)

	results := make([]Grant, 0)
	candidates := make([]string, 0)
	candidateModes := make(map[string]string)
	for _, deviceID := range ids {
		dr := a.devices[deviceID]
		if dr == nil || !dr.Present {
			continue
		}
		if dr.grantID != "" {
			grant := a.grants[dr.grantID]
			if grant != nil && !grant.Revoked && grant.SessionID == sessionID {
				results = append(results, *grant)
				delete(session.Pending, deviceID)
				continue
			}
			return nil, ErrDeviceBusy
		}
		if dr.reservedFor != "" && dr.reservedFor != sessionID {
			return nil, ErrDeviceBusy
		}
		candidates = append(candidates, deviceID)
		candidateModes[deviceID] = normalizeMode(session.Pending[deviceID])
		if candidateModes[deviceID] == "" {
			candidateModes[deviceID] = ModeExclusive
		}
	}

	if len(candidates) == 0 {
		return results, nil
	}
	policy, ok := a.policy[session.Tenant]
	if !ok {
		return nil, ErrInvalidPolicy
	}
	for _, deviceID := range candidates {
		if candidateModes[deviceID] == ModeShared && !policy.AllowShared {
			return nil, ErrSharedDisabled
		}
	}
	if policy.MaxDevicesPerSession >= 0 && a.sessionActiveGrantCountLocked(sessionID)+len(candidates) > policy.MaxDevicesPerSession {
		return nil, ErrSessionLimit
	}
	if policy.MaxBindings >= 0 && a.tenantActiveGrantCountLocked(session.Tenant)+len(candidates) > policy.MaxBindings {
		return nil, ErrTenantLimit
	}

	for _, deviceID := range candidates {
		dr := a.devices[deviceID]
		mode := candidateModes[deviceID]
		grant := a.createGrantLocked(sessionID, deviceID, mode)
		dr.grantID = grant.ID
		dr.AssignedTo = sessionID
		dr.preempted = false
		dr.reservedFor = ""
		delete(session.Pending, deviceID)
		a.removeFromQueueLocked(dr, sessionID)
		results = append(results, *grant)
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].DeviceID < results[j].DeviceID
	})
	return results, nil
}

func (a *InputDeviceArbiter) Grant(grantID string) (Grant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	grant := a.grants[grantID]
	if grant == nil {
		return Grant{}, ErrGrantNotFound
	}
	return *grant, nil
}

func (a *InputDeviceArbiter) Release(sessionID string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	session := a.sessions[sessionID]
	if session == nil || !session.Active {
		return 0, ErrUnknownSession
	}
	return a.releaseSessionLocked(session, "released", true), nil
}

func (a *InputDeviceArbiter) Preempt(deviceID, sessionID, reason string) (State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	deviceID = strings.TrimSpace(deviceID)
	sessionID = strings.TrimSpace(sessionID)
	session := a.sessions[sessionID]
	if session == nil || !session.Active {
		return State{}, ErrUnknownSession
	}
	dr := a.devices[deviceID]
	if dr == nil || !dr.Present {
		return State{}, ErrDeviceAbsent
	}
	if dr.grantID == "" {
		return State{}, ErrNotAssigned
	}

	old := a.grants[dr.grantID]
	if old == nil || old.Revoked {
		return State{}, ErrNotAssigned
	}
	if old.SessionID == sessionID {
		return a.stateLocked(deviceID), nil
	}

	policy, ok := a.policy[session.Tenant]
	if !ok {
		return State{}, ErrInvalidPolicy
	}
	mode := normalizeMode(old.Mode)
	if mode == "" {
		mode = ModeExclusive
	}
	if mode == ModeShared && !policy.AllowShared {
		return State{}, ErrSharedDisabled
	}
	if err := a.checkPreemptQuotaLocked(session, policy, old); err != nil {
		return State{}, err
	}

	a.revokeGrantLocked(old, reason, true, true)
	grant := a.createGrantLocked(sessionID, deviceID, mode)
	dr.grantID = grant.ID
	dr.AssignedTo = sessionID
	dr.preempted = true
	dr.reservedFor = ""
	delete(session.Pending, deviceID)
	a.removeFromQueueLocked(dr, sessionID)
	return a.stateLocked(deviceID), nil
}

func (a *InputDeviceArbiter) Policy(tenant string) (DevicePolicy, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	tenant = strings.TrimSpace(tenant)
	policy, ok := a.policy[tenant]
	if !ok {
		return DevicePolicy{}, ErrInvalidPolicy
	}
	return policy, nil
}

func (a *InputDeviceArbiter) SetPolicy(tenant string, p DevicePolicy) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	tenant = strings.TrimSpace(tenant)
	if tenant == "" || p.MaxBindings < 0 || p.MaxDevicesPerSession < 0 {
		return ErrInvalidPolicy
	}
	if strings.TrimSpace(p.Tenant) != "" && strings.TrimSpace(p.Tenant) != tenant {
		return ErrInvalidPolicy
	}
	p.Tenant = tenant
	a.policy[tenant] = p
	return nil
}

func (a *InputDeviceArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	state := persistedState{
		Version:   snapshotVersion,
		Devices:   make(map[string]persistedDevice, len(a.devices)),
		Sessions:  make(map[string]persistedSession, len(a.sessions)),
		Grants:    make(map[string]Grant, len(a.grants)),
		Policies:  make(map[string]DevicePolicy, len(a.policy)),
		Now:       a.now,
		NextGrant: a.nextGrant,
	}

	for id, dr := range a.devices {
		device := dr.Device
		device.Present = true
		device.AssignedTo = dr.AssignedTo
		state.Devices[id] = persistedDevice{
			Device:      device,
			GrantID:     dr.grantID,
			Queue:       append([]string(nil), dr.queue...),
			Preempted:   dr.preempted,
			ReservedFor: dr.reservedFor,
		}
	}
	for id, session := range a.sessions {
		pending := make(map[string]string, len(session.Pending))
		for deviceID, mode := range session.Pending {
			pending[deviceID] = mode
		}
		state.Sessions[id] = persistedSession{
			Tenant:  session.Tenant,
			Active:  session.Active,
			Pending: pending,
		}
	}
	for id, grant := range a.grants {
		state.Grants[id] = *grant
	}
	for tenant, policy := range a.policy {
		state.Policies[tenant] = policy
	}

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (a *InputDeviceArbiter) Restore(data []byte) error {
	var persisted persistedState
	if err := json.Unmarshal(data, &persisted); err != nil {
		return ErrBadSnapshot
	}
	restored, err := restoreState(persisted)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = restored.now
	a.nextGrant = restored.nextGrant
	a.devices = restored.devices
	a.sessions = restored.sessions
	a.grants = restored.grants
	a.policy = restored.policy
	return nil
}

type persistedState struct {
	Version   int                         `json:"version"`
	Devices   map[string]persistedDevice  `json:"devices"`
	Sessions  map[string]persistedSession `json:"sessions"`
	Grants    map[string]Grant            `json:"grants"`
	Policies  map[string]DevicePolicy     `json:"policies"`
	Now       time.Time                   `json:"now"`
	NextGrant uint64                      `json:"next_grant"`
}

type persistedDevice struct {
	Device      Device   `json:"device"`
	GrantID     string   `json:"grant_id,omitempty"`
	Queue       []string `json:"queue,omitempty"`
	Preempted   bool     `json:"preempted,omitempty"`
	ReservedFor string   `json:"reserved_for,omitempty"`
}

type persistedSession struct {
	Tenant  string            `json:"tenant"`
	Active  bool              `json:"active"`
	Pending map[string]string `json:"pending,omitempty"`
}

func restoreState(persisted persistedState) (*InputDeviceArbiter, error) {
	if persisted.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	restored := NewInputDeviceArbiter()
	restored.now = persisted.Now
	restored.nextGrant = persisted.NextGrant

	for tenant, policy := range persisted.Policies {
		if strings.TrimSpace(tenant) == "" || tenant != strings.TrimSpace(tenant) {
			return nil, ErrBadSnapshot
		}
		if policy.Tenant != tenant || policy.MaxBindings < 0 || policy.MaxDevicesPerSession < 0 {
			return nil, ErrBadSnapshot
		}
		restored.policy[tenant] = policy
	}

	for id, persistedSession := range persisted.Sessions {
		if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || strings.TrimSpace(persistedSession.Tenant) == "" {
			return nil, ErrBadSnapshot
		}
		session := &sessionRecord{
			ID:      id,
			Tenant:  persistedSession.Tenant,
			Active:  persistedSession.Active,
			Grants:  make(map[string]struct{}),
			Pending: make(map[string]string),
		}
		if !persistedSession.Active && len(persistedSession.Pending) > 0 {
			return nil, ErrBadSnapshot
		}
		for deviceID, mode := range persistedSession.Pending {
			if deviceID == "" || normalizeMode(mode) == "" {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := session.Pending[deviceID]; duplicate {
				return nil, ErrBadSnapshot
			}
			session.Pending[deviceID] = normalizeMode(mode)
		}
		restored.sessions[id] = session
	}

	for id, persistedDevice := range persisted.Devices {
		normalized, ok := normalizeDevice(persistedDevice.Device)
		if !ok || normalized.ID != id || !persistedDevice.Device.Present {
			return nil, ErrBadSnapshot
		}
		normalized.AssignedTo = persistedDevice.Device.AssignedTo
		dr := &deviceRecord{
			Device:      normalized,
			grantID:     persistedDevice.GrantID,
			queue:       append([]string(nil), persistedDevice.Queue...),
			preempted:   persistedDevice.Preempted,
			reservedFor: persistedDevice.ReservedFor,
		}
		seenQueue := make(map[string]struct{}, len(dr.queue))
		for _, sessionID := range dr.queue {
			if sessionID == "" {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := seenQueue[sessionID]; duplicate {
				return nil, ErrBadSnapshot
			}
			session := restored.sessions[sessionID]
			if session == nil || !session.Active {
				return nil, ErrBadSnapshot
			}
			seenQueue[sessionID] = struct{}{}
		}
		restored.devices[id] = dr
	}

	for id, grant := range persisted.Grants {
		if id == "" || grant.ID != id || grant.SessionID == "" || grant.DeviceID == "" {
			return nil, ErrBadSnapshot
		}
		if normalizeMode(grant.Mode) == "" {
			return nil, ErrBadSnapshot
		}
		session := restored.sessions[grant.SessionID]
		if session == nil {
			return nil, ErrBadSnapshot
		}
		copyOfGrant := grant
		restored.grants[id] = &copyOfGrant
		session.Grants[id] = struct{}{}
	}

	for deviceID, dr := range restored.devices {
		if dr.reservedFor != "" && dr.grantID != "" {
			return nil, ErrBadSnapshot
		}
		if dr.grantID == "" {
			if dr.AssignedTo != "" {
				return nil, ErrBadSnapshot
			}
			continue
		}
		grant := restored.grants[dr.grantID]
		if grant == nil || grant.Revoked || grant.DeviceID != deviceID {
			return nil, ErrBadSnapshot
		}
		session := restored.sessions[grant.SessionID]
		if session == nil || !session.Active {
			return nil, ErrBadSnapshot
		}
		if dr.AssignedTo != grant.SessionID {
			return nil, ErrBadSnapshot
		}
	}

	for _, grant := range restored.grants {
		if grant.Revoked {
			continue
		}
		dr := restored.devices[grant.DeviceID]
		if dr == nil || dr.grantID != grant.ID {
			return nil, ErrBadSnapshot
		}
	}

	pendingOwners := make(map[string]string)
	for sessionID, session := range restored.sessions {
		for deviceID := range session.Pending {
			if owner, duplicate := pendingOwners[deviceID]; duplicate && owner != sessionID {
				return nil, ErrBadSnapshot
			}
			pendingOwners[deviceID] = sessionID
			if dr := restored.devices[deviceID]; dr != nil && dr.reservedFor != sessionID {
				return nil, ErrBadSnapshot
			}
		}
	}
	for deviceID, dr := range restored.devices {
		if dr.reservedFor == "" {
			continue
		}
		owner, ok := pendingOwners[deviceID]
		if !ok || owner != dr.reservedFor {
			return nil, ErrBadSnapshot
		}
	}

	return restored, nil
}

func normalizeDevice(d Device) (Device, bool) {
	vendor := strings.TrimSpace(d.Vendor)
	serial := strings.TrimSpace(d.Serial)
	port := strings.TrimSpace(d.Port)
	if vendor == "" || (serial == "" && port == "") {
		return Device{}, false
	}

	vendorKey := strings.ToLower(vendor)
	var identity string
	if serial != "" {
		identity = "vendor:" + url.QueryEscape(vendorKey) + ":serial:" + url.QueryEscape(strings.ToLower(serial))
	} else {
		identity = "vendor:" + url.QueryEscape(vendorKey) + ":port:" + url.QueryEscape(strings.ToLower(port))
	}

	d.ID = identity
	d.Vendor = vendor
	d.Serial = serial
	d.Port = port
	d.Present = true
	d.AssignedTo = ""
	return d, true
}

func normalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeExclusive:
		return ModeExclusive
	case ModeShared:
		return ModeShared
	default:
		return ""
	}
}

func (a *InputDeviceArbiter) pendingOwnerForDeviceLocked(deviceID string) string {
	sessionIDs := make([]string, 0, len(a.sessions))
	for sessionID, session := range a.sessions {
		if !session.Active {
			continue
		}
		if _, pending := session.Pending[deviceID]; pending {
			sessionIDs = append(sessionIDs, sessionID)
		}
	}
	sort.Strings(sessionIDs)
	if len(sessionIDs) == 0 {
		return ""
	}
	return sessionIDs[0]
}

func (a *InputDeviceArbiter) clockLocked() time.Time {
	if a.now.IsZero() {
		return time.Now().UTC()
	}
	return a.now
}

func (a *InputDeviceArbiter) createGrantLocked(sessionID, deviceID, mode string) *Grant {
	for {
		a.nextGrant++
		id := fmt.Sprintf("grant-%d", a.nextGrant)
		if _, exists := a.grants[id]; exists {
			continue
		}
		grant := &Grant{
			ID:         id,
			SessionID:  sessionID,
			DeviceID:   deviceID,
			Mode:       mode,
			AcquiredAt: a.clockLocked(),
		}
		a.grants[id] = grant
		if session := a.sessions[sessionID]; session != nil {
			session.Grants[id] = struct{}{}
		}
		return grant
	}
}

func (a *InputDeviceArbiter) revokeGrantLocked(grant *Grant, reason string, preempted, notified bool) bool {
	if grant.Revoked {
		return false
	}
	grant.Revoked = true
	grant.RevokedReason = reason
	if preempted {
		grant.Preempted = true
	}
	if notified {
		grant.Notified = true
	}

	dr := a.devices[grant.DeviceID]
	if dr != nil && dr.grantID == grant.ID {
		dr.grantID = ""
		dr.AssignedTo = ""
		dr.preempted = false
	}
	return true
}

func (a *InputDeviceArbiter) releaseSessionLocked(session *sessionRecord, reason string, dropPending bool) int {
	released := 0
	for grantID := range session.Grants {
		grant := a.grants[grantID]
		if grant == nil || grant.Revoked {
			continue
		}
		a.revokeGrantLocked(grant, reason, false, false)
		released++
	}

	if dropPending {
		for deviceID := range session.Pending {
			if dr := a.devices[deviceID]; dr != nil && dr.reservedFor == session.ID {
				dr.reservedFor = ""
			}
			delete(session.Pending, deviceID)
		}
		for _, dr := range a.devices {
			a.removeFromQueueLocked(dr, session.ID)
		}
	}
	return released
}

func (a *InputDeviceArbiter) checkBindQuotaLocked(session *sessionRecord, policy DevicePolicy) error {
	if policy.MaxDevicesPerSession >= 0 && a.sessionActiveGrantCountLocked(session.ID) >= policy.MaxDevicesPerSession {
		return ErrSessionLimit
	}
	if policy.MaxBindings >= 0 && a.tenantActiveGrantCountLocked(session.Tenant) >= policy.MaxBindings {
		return ErrTenantLimit
	}
	return nil
}

func (a *InputDeviceArbiter) checkPreemptQuotaLocked(session *sessionRecord, policy DevicePolicy, old *Grant) error {
	if policy.MaxDevicesPerSession >= 0 && a.sessionActiveGrantCountLocked(session.ID) >= policy.MaxDevicesPerSession {
		return ErrSessionLimit
	}
	if policy.MaxBindings < 0 {
		return nil
	}
	oldSession := a.sessions[old.SessionID]
	if oldSession != nil && oldSession.Tenant == session.Tenant {
		return nil
	}
	if a.tenantActiveGrantCountLocked(session.Tenant) >= policy.MaxBindings {
		return ErrTenantLimit
	}
	return nil
}

func (a *InputDeviceArbiter) sessionActiveGrantCountLocked(sessionID string) int {
	count := 0
	for _, grant := range a.grants {
		if !grant.Revoked && grant.SessionID == sessionID {
			count++
		}
	}
	return count
}

func (a *InputDeviceArbiter) tenantActiveGrantCountLocked(tenant string) int {
	count := 0
	for _, grant := range a.grants {
		if grant.Revoked {
			continue
		}
		session := a.sessions[grant.SessionID]
		if session != nil && session.Tenant == tenant {
			count++
		}
	}
	return count
}

func (a *InputDeviceArbiter) stateLocked(deviceID string) State {
	state := State{DeviceID: deviceID}
	dr := a.devices[deviceID]
	if dr == nil {
		return state
	}
	state.Queue = append([]string(nil), dr.queue...)
	state.Preempted = dr.preempted
	if grant := a.grants[dr.grantID]; grant != nil && !grant.Revoked {
		state.Assigned = true
		state.SessionID = grant.SessionID
		state.Mode = grant.Mode
	}
	return state
}

func (a *InputDeviceArbiter) enqueueSessionLocked(dr *deviceRecord, sessionID string) {
	a.removeFromQueueLocked(dr, sessionID)
	dr.queue = append(dr.queue, sessionID)
}

func (a *InputDeviceArbiter) removeFromQueueLocked(dr *deviceRecord, sessionID string) {
	for index, queued := range dr.queue {
		if queued == sessionID {
			dr.queue = append(dr.queue[:index], dr.queue[index+1:]...)
			return
		}
	}
}

func (a *InputDeviceArbiter) pruneQueueLocked(dr *deviceRecord) {
	filtered := dr.queue[:0]
	for _, sessionID := range dr.queue {
		session := a.sessions[sessionID]
		if session != nil && session.Active {
			filtered = append(filtered, sessionID)
		}
	}
	dr.queue = filtered
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
