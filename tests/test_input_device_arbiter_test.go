package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys-04"
)

var p4Now = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func p4Arbiter(t *testing.T) *impl.InputDeviceArbiter {
	t.Helper()
	a := impl.NewInputDeviceArbiter()
	a.SetNow(p4Now)
	if err := a.SetPolicy("tenant-a", impl.DevicePolicy{Tenant: "tenant-a", MaxBindings: 8, MaxDevicesPerSession: 4}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	return a
}

func p4Add(t *testing.T, a *impl.InputDeviceArbiter, vendor, serial, port, node string) impl.Device {
	t.Helper()
	d, err := a.AddDevice(impl.Device{Vendor: vendor, Serial: serial, Port: port, Node: node, Class: "keyboard"})
	if err != nil {
		t.Fatalf("AddDevice(%s/%s) failed: %v", vendor, serial, err)
	}
	return d
}

func p4Session(t *testing.T, a *impl.InputDeviceArbiter, sessionID, tenant string) {
	t.Helper()
	if err := a.CreateSession(sessionID, tenant); err != nil {
		t.Fatalf("CreateSession(%s) failed: %v", sessionID, err)
	}
}

func TestAddDeviceRejectsUnidentifiableHardware(t *testing.T) {
	a := impl.NewInputDeviceArbiter()

	_, err := a.AddDevice(impl.Device{Vendor: " ", Serial: "S1", Port: "usb1", Node: "/dev/input/event0"})
	if !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank vendor error = %v, want ErrInvalidDevice", err)
	}
	_, err = a.AddDevice(impl.Device{Vendor: "ACME", Node: "/dev/input/event1"})
	if !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("no serial and no port error = %v, want ErrInvalidDevice", err)
	}
}

func TestAddDeviceNormalizesIdentity(t *testing.T) {
	a := p4Arbiter(t)

	first := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event3")
	if first.ID == "" {
		t.Fatalf("normalized device has no identity: %+v", first)
	}
	_, err := a.AddDevice(impl.Device{Vendor: "ACME", Serial: "SER-1", Port: "usb9", Node: "/dev/input/event8"})
	if !errors.Is(err, impl.ErrDuplicateDevice) {
		t.Fatalf("same vendor and serial on another port error = %v, want ErrDuplicateDevice", err)
	}
}

func TestCreateSessionRejectsBlankAndDuplicate(t *testing.T) {
	a := p4Arbiter(t)

	if err := a.CreateSession(" ", "tenant-a"); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
	p4Session(t, a, "sess-1", "tenant-a")
	if err := a.CreateSession("sess-1", "tenant-a"); !errors.Is(err, impl.ErrDuplicateSession) {
		t.Fatalf("duplicate session error = %v, want ErrDuplicateSession", err)
	}
}

func TestBindRejectsUnknownSession(t *testing.T) {
	a := p4Arbiter(t)
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")

	if _, err := a.Bind("sess-missing", device.ID, impl.ModeExclusive); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("Bind(unknown session) error = %v, want ErrUnknownSession", err)
	}
}

func TestBindRejectsAbsentDevice(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")

	if _, err := a.Bind("sess-1", "device-missing", impl.ModeExclusive); !errors.Is(err, impl.ErrDeviceAbsent) {
		t.Fatalf("Bind(absent device) error = %v, want ErrDeviceAbsent", err)
	}
}

func TestBindExclusiveAssignsDevice(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")

	grant, err := a.Bind("sess-1", device.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if grant.ID == "" || grant.SessionID != "sess-1" || grant.DeviceID != device.ID || grant.Revoked {
		t.Fatalf("grant = %+v", grant)
	}
	devices, err := a.Enumerate()
	if err != nil {
		t.Fatalf("Enumerate failed: %v", err)
	}
	if len(devices) != 1 || devices[0].AssignedTo != "sess-1" || !devices[0].Present {
		t.Fatalf("enumerated devices = %+v, want one device assigned to sess-1", devices)
	}
}

func TestBindRejectsDeviceHeldByAnotherSession(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	p4Session(t, a, "sess-2", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	if _, err := a.Bind("sess-1", device.ID, impl.ModeExclusive); err != nil {
		t.Fatalf("first Bind failed: %v", err)
	}

	if _, err := a.Bind("sess-2", device.ID, impl.ModeExclusive); !errors.Is(err, impl.ErrDeviceBusy) {
		t.Fatalf("second Bind error = %v, want ErrDeviceBusy", err)
	}
}

func TestBindEnforcesPerSessionDeviceLimit(t *testing.T) {
	a := impl.NewInputDeviceArbiter()
	if err := a.SetPolicy("tenant-a", impl.DevicePolicy{Tenant: "tenant-a", MaxBindings: 8, MaxDevicesPerSession: 1}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	p4Session(t, a, "sess-1", "tenant-a")
	first := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	second := p4Add(t, a, "ACME", "SER-2", "usb2", "/dev/input/event2")
	if _, err := a.Bind("sess-1", first.ID, impl.ModeExclusive); err != nil {
		t.Fatalf("first Bind failed: %v", err)
	}

	if _, err := a.Bind("sess-1", second.ID, impl.ModeExclusive); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("second Bind error = %v, want ErrSessionLimit", err)
	}
}

func TestBindEnforcesTenantLimit(t *testing.T) {
	a := impl.NewInputDeviceArbiter()
	a.SetNow(p4Now)
	if err := a.SetPolicy("tenant-a", impl.DevicePolicy{Tenant: "tenant-a", MaxBindings: 1, MaxDevicesPerSession: 2}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	p4Session(t, a, "sess-1", "tenant-a")
	p4Session(t, a, "sess-2", "tenant-a")
	first := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	second := p4Add(t, a, "ACME", "SER-2", "usb2", "/dev/input/event2")
	if _, err := a.Bind("sess-1", first.ID, impl.ModeExclusive); err != nil {
		t.Fatalf("first Bind failed: %v", err)
	}

	if _, err := a.Bind("sess-2", second.ID, impl.ModeExclusive); !errors.Is(err, impl.ErrTenantLimit) {
		t.Fatalf("tenant over budget error = %v, want ErrTenantLimit", err)
	}
}

func TestConcurrentBindHasSingleWinner(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	p4Session(t, a, "sess-2", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	for i := 0; i < workers; i++ {
		sessionID := "sess-1"
		if i%2 == 1 {
			sessionID = "sess-2"
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := a.Bind(id, device.ID, impl.ModeExclusive); err == nil {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		}(sessionID)
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent bind winners = %d, want exactly 1", winners)
	}
}

func TestUnbindReleasesDeviceAndIsIdempotent(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	grant, err := a.Bind("sess-1", device.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}

	state, err := a.Unbind(grant.ID, "user-request")
	if err != nil {
		t.Fatalf("Unbind failed: %v", err)
	}
	if state.Assigned || state.SessionID != "" {
		t.Fatalf("state after unbind = %+v, want unassigned", state)
	}
	revoked, err := a.Grant(grant.ID)
	if err != nil {
		t.Fatalf("Grant lookup failed: %v", err)
	}
	if !revoked.Revoked {
		t.Fatalf("grant not marked revoked: %+v", revoked)
	}
	again, err := a.Unbind(grant.ID, "again")
	if err != nil {
		t.Fatalf("second Unbind failed: %v", err)
	}
	if again.Assigned {
		t.Fatalf("second Unbind re-assigned the device: %+v", again)
	}
}

func TestReleaseRevokesAllSessionGrants(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	first := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	second := p4Add(t, a, "ACME", "SER-2", "usb2", "/dev/input/event2")
	g1, err := a.Bind("sess-1", first.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("first Bind failed: %v", err)
	}
	g2, err := a.Bind("sess-1", second.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("second Bind failed: %v", err)
	}

	released, err := a.Release("sess-1")
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if released != 2 {
		t.Fatalf("Release returned %d, want 2", released)
	}
	for _, grant := range []impl.Grant{g1, g2} {
		stored, err := a.Grant(grant.ID)
		if err != nil {
			t.Fatalf("Grant(%s) failed: %v", grant.ID, err)
		}
		if !stored.Revoked {
			t.Fatalf("grant %s still active: %+v", grant.ID, stored)
		}
	}
	devices, err := a.Enumerate()
	if err != nil {
		t.Fatalf("Enumerate failed: %v", err)
	}
	for _, device := range devices {
		if device.AssignedTo != "" {
			t.Fatalf("device %s still assigned to %q", device.ID, device.AssignedTo)
		}
	}
}

func TestPreemptRevokesOldGrantAndNotifies(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	p4Session(t, a, "sess-2", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	old, err := a.Bind("sess-1", device.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}

	state, err := a.Preempt(device.ID, "sess-2", "hotkey")
	if err != nil {
		t.Fatalf("Preempt failed: %v", err)
	}
	if !state.Assigned || state.SessionID != "sess-2" || !state.Preempted {
		t.Fatalf("state after preempt = %+v, want sess-2 with preempted flag", state)
	}
	revoked, err := a.Grant(old.ID)
	if err != nil {
		t.Fatalf("Grant(old) failed: %v", err)
	}
	if !revoked.Revoked || !revoked.Preempted || !revoked.Notified {
		t.Fatalf("old grant = %+v, want revoked, preempted and notified", revoked)
	}
	if revoked.RevokedReason != "hotkey" {
		t.Fatalf("revoked reason = %q, want hotkey", revoked.RevokedReason)
	}
}

func TestRebindRestoresActiveSessionAfterReplug(t *testing.T) {
	a := p4Arbiter(t)
	p4Session(t, a, "sess-1", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	if _, err := a.Bind("sess-1", device.ID, impl.ModeExclusive); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	state, err := a.RemoveDevice(device.ID)
	if err != nil {
		t.Fatalf("RemoveDevice failed: %v", err)
	}
	if state.Assigned {
		t.Fatalf("removed device still assigned: %+v", state)
	}
	if _, err := a.AddDevice(impl.Device{Vendor: "ACME", Serial: "SER-1", Port: "usb1", Node: "/dev/input/event1", Class: "keyboard"}); err != nil {
		t.Fatalf("replug AddDevice failed: %v", err)
	}

	grants, err := a.Rebind("sess-1")
	if err != nil {
		t.Fatalf("Rebind failed: %v", err)
	}
	if len(grants) != 1 || grants[0].DeviceID != device.ID || grants[0].Revoked {
		t.Fatalf("rebound grants = %+v, want one live grant for %s", grants, device.ID)
	}
	devices, err := a.Enumerate()
	if err != nil {
		t.Fatalf("Enumerate failed: %v", err)
	}
	if len(devices) != 1 || devices[0].AssignedTo != "sess-1" {
		t.Fatalf("device after rebind = %+v, want assigned to sess-1", devices)
	}
}

func TestSnapshotRestoreKeepsBindingsAndPolicy(t *testing.T) {
	a := p4Arbiter(t)
	if err := a.SetPolicy("tenant-a", impl.DevicePolicy{Tenant: "tenant-a", MaxBindings: -1}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("SetPolicy(negative) error = %v, want ErrInvalidPolicy", err)
	}
	if err := a.SetPolicy("tenant-a", impl.DevicePolicy{Tenant: "tenant-a", MaxBindings: 5, MaxDevicesPerSession: 2}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	p4Session(t, a, "sess-1", "tenant-a")
	device := p4Add(t, a, "ACME", "SER-1", "usb1", "/dev/input/event1")
	grant, err := a.Bind("sess-1", device.ID, impl.ModeExclusive)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewInputDeviceArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	policy, err := restored.Policy("tenant-a")
	if err != nil {
		t.Fatalf("Policy failed: %v", err)
	}
	if policy.MaxDevicesPerSession != 2 || policy.MaxBindings != 5 {
		t.Fatalf("restored policy = %+v, want the saved budgets", policy)
	}
	kept, err := restored.Grant(grant.ID)
	if err != nil {
		t.Fatalf("Grant after restore failed: %v", err)
	}
	if kept.DeviceID != device.ID || kept.SessionID != "sess-1" || kept.Revoked {
		t.Fatalf("restored grant = %+v", kept)
	}
	devices, err := restored.Enumerate()
	if err != nil {
		t.Fatalf("Enumerate after restore failed: %v", err)
	}
	if len(devices) != 1 || devices[0].AssignedTo != "sess-1" {
		t.Fatalf("restored device = %+v, want assigned to sess-1", devices)
	}
}
