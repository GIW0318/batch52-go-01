package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-sys-virt2-04"
)

const (
	aerDev    = "0000:3b:00.0"
	aerBridge = "0000:00:1c.0"
	aerSlot   = "slot-3b"
)

func aerDevice() impl.Device {
	return impl.Device{ID: aerDev, Bridge: aerBridge, Slot: aerSlot}
}

func newAerEngine(t *testing.T, maxEvents int) *impl.PcieAerRecovery {
	t.Helper()
	r := impl.NewPcieAerRecovery()
	err := r.SetPolicy(impl.Policy{
		SuspectThreshold:   3,
		WindowSpan:         1000,
		MaxEventsPerWindow: maxEvents,
		MaxResetAttempts:   3,
		CooldownSpan:       5000,
		MaxHistory:         3,
		MaxDevices:         8,
	})
	if err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	return r
}

func mustRegister(t *testing.T, r *impl.PcieAerRecovery, d impl.Device) {
	t.Helper()
	if err := r.RegisterDevice(d); err != nil {
		t.Fatalf("RegisterDevice(%q) failed: %v", d.ID, err)
	}
}

func mustReport(t *testing.T, r *impl.PcieAerRecovery, device string, at int64, sev impl.Severity) impl.Verdict {
	t.Helper()
	verdict, err := r.ReportError(impl.ErrorRecord{Device: device, At: at, Severity: sev, Code: "aer"})
	if err != nil {
		t.Fatalf("ReportError(%q, %d) failed: %v", device, at, err)
	}
	return verdict
}

func TestRegisterDeviceRejectsDuplicate(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	err := r.RegisterDevice(aerDevice())
	if !errors.Is(err, impl.ErrDeviceExists) {
		t.Fatalf("duplicate RegisterDevice error = %v, want ErrDeviceExists", err)
	}
}

func TestRegisterDeviceRejectsEmptyID(t *testing.T) {
	r := newAerEngine(t, 10)

	err := r.RegisterDevice(impl.Device{ID: "  ", Bridge: aerBridge})
	if !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("RegisterDevice with blank id error = %v, want ErrInvalidDevice", err)
	}
}

func TestReportErrorRejectsUnknownDevice(t *testing.T) {
	r := newAerEngine(t, 10)

	_, err := r.ReportError(impl.ErrorRecord{Device: "0000:ff:00.0", At: 10, Severity: impl.SeverityNonFatal})
	if !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("ReportError for unknown device error = %v, want ErrDeviceNotFound", err)
	}
}

func TestReportErrorRejectsUnsupportedSeverity(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	_, err := r.ReportError(impl.ErrorRecord{Device: aerDev, At: 10, Severity: impl.Severity(9)})
	if !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("ReportError with severity 9 error = %v, want ErrInvalidRecord", err)
	}
}

func TestCorrectableErrorCounted(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	verdict := mustReport(t, r, aerDev, 100, impl.SeverityCorrectable)
	if verdict.Action != impl.ActionCounted {
		t.Fatalf("correctable verdict action = %q, want %q", verdict.Action, impl.ActionCounted)
	}
	if verdict.Count != 1 {
		t.Fatalf("correctable verdict count = %d, want 1", verdict.Count)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State(%q) failed: %v", aerDev, err)
	}
	if status.Correctable != 1 {
		t.Fatalf("device correctable counter = %d, want 1", status.Correctable)
	}
}

func TestNonFatalErrorStartsFunctionLevel(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	verdict := mustReport(t, r, aerDev, 100, impl.SeverityNonFatal)
	if verdict.Action != impl.ActionRecover {
		t.Fatalf("non fatal verdict action = %q, want %q", verdict.Action, impl.ActionRecover)
	}
	if verdict.Level != impl.LevelFunction {
		t.Fatalf("non fatal verdict level = %q, want %q", verdict.Level, impl.LevelFunction)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if status.Level != impl.LevelFunction {
		t.Fatalf("device level = %q, want %q", status.Level, impl.LevelFunction)
	}
}

func TestRepeatedNonFatalEscalatesToLink(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	want := []string{impl.LevelFunction, impl.LevelSlot, impl.LevelLink, impl.LevelLink}
	for i, level := range want {
		verdict := mustReport(t, r, aerDev, int64(100+i), impl.SeverityNonFatal)
		if verdict.Level != level {
			t.Fatalf("report %d level = %q, want %q", i, verdict.Level, level)
		}
	}
}

func TestFatalErrorQuarantinesDevice(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	verdict := mustReport(t, r, aerDev, 100, impl.SeverityFatal)
	if verdict.Action != impl.ActionQuarantine {
		t.Fatalf("fatal verdict action = %q, want %q", verdict.Action, impl.ActionQuarantine)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if status.Status != impl.StatusQuarantined || !status.Quarantined {
		t.Fatalf("device after fatal error = %+v, want quarantined", status)
	}
}

func TestRecoverClearsWindowAfterSuccess(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	mustReport(t, r, aerDev, 100, impl.SeverityNonFatal)
	mustReport(t, r, aerDev, 101, impl.SeverityNonFatal)
	mustReport(t, r, aerDev, 102, impl.SeverityCorrectable)

	result, err := r.Recover(aerDev)
	if err != nil {
		t.Fatalf("Recover failed: %v", err)
	}
	if !result.Recovered || result.Status != impl.StatusRecovered {
		t.Fatalf("recovery result = %+v, want recovered", result)
	}
	if result.Level != impl.LevelSlot {
		t.Fatalf("recovery level = %q, want %q", result.Level, impl.LevelSlot)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State after recovery failed: %v", err)
	}
	if status.Correctable != 0 || status.Level != impl.LevelNone {
		t.Fatalf("device after recovery = %+v, want cleared window", status)
	}
}

func TestRecoverRejectsUnknownDevice(t *testing.T) {
	r := newAerEngine(t, 10)

	_, err := r.Recover("0000:ff:00.0")
	if !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("Recover for unknown device error = %v, want ErrDeviceNotFound", err)
	}
}

func TestQuarantineAndRelease(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())

	if err := r.Quarantine(aerDev, "dma fault"); err != nil {
		t.Fatalf("Quarantine failed: %v", err)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State after quarantine failed: %v", err)
	}
	if status.Status != impl.StatusQuarantined || !status.Quarantined {
		t.Fatalf("device after quarantine = %+v, want quarantined", status)
	}
	if err := r.Release(aerDev); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	status, err = r.State(aerDev)
	if err != nil {
		t.Fatalf("State after release failed: %v", err)
	}
	if status.Status != impl.StatusOK || status.Quarantined {
		t.Fatalf("device after release = %+v, want ok", status)
	}
	if err := r.Release("0000:ff:00.0"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("Release for unknown device error = %v, want ErrDeviceNotFound", err)
	}
}

func TestHistoryCappedAndOrdered(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())
	for at := int64(1); at <= 5; at++ {
		mustReport(t, r, aerDev, at, impl.SeverityCorrectable)
	}

	events, err := r.History(aerDev)
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("history length = %d, want 3", len(events))
	}
	for i, at := range []int64{3, 4, 5} {
		if events[i].At != at {
			t.Fatalf("history[%d] at = %d, want %d", i, events[i].At, at)
		}
	}
}

func TestReportThrottledWithinWindow(t *testing.T) {
	r := newAerEngine(t, 2)
	mustRegister(t, r, aerDevice())

	first := mustReport(t, r, aerDev, 100, impl.SeverityNonFatal)
	if first.Action != impl.ActionRecover {
		t.Fatalf("first report action = %q, want %q", first.Action, impl.ActionRecover)
	}
	second := mustReport(t, r, aerDev, 101, impl.SeverityNonFatal)
	if second.Action != impl.ActionRecover {
		t.Fatalf("second report action = %q, want %q", second.Action, impl.ActionRecover)
	}
	third := mustReport(t, r, aerDev, 102, impl.SeverityNonFatal)
	if third.Action != impl.ActionThrottled {
		t.Fatalf("third report action = %q, want %q", third.Action, impl.ActionThrottled)
	}
	status, err := r.State(aerDev)
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if status.Level != impl.LevelSlot {
		t.Fatalf("throttled device level = %q, want %q", status.Level, impl.LevelSlot)
	}
}

func TestExportImportKeepsQuarantine(t *testing.T) {
	r := newAerEngine(t, 10)
	mustRegister(t, r, aerDevice())
	mustReport(t, r, aerDev, 100, impl.SeverityFatal)

	data, err := r.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportState returned an empty payload")
	}

	restored := newAerEngine(t, 10)
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	status, err := restored.State(aerDev)
	if err != nil {
		t.Fatalf("State after import failed: %v", err)
	}
	if status.Status != impl.StatusQuarantined || !status.Quarantined {
		t.Fatalf("imported device = %+v, want quarantined", status)
	}
	if err := restored.ImportState([]byte("broken")); !errors.Is(err, impl.ErrBadState) {
		t.Fatalf("ImportState with garbage error = %v, want ErrBadState", err)
	}
}

func TestSetPolicyRejectsInvalidWindow(t *testing.T) {
	r := impl.NewPcieAerRecovery()

	err := r.SetPolicy(impl.Policy{
		SuspectThreshold:   3,
		WindowSpan:         1000,
		MaxEventsPerWindow: 0,
		MaxResetAttempts:   3,
		CooldownSpan:       5000,
		MaxHistory:         8,
		MaxDevices:         8,
	})
	if !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("SetPolicy with zero window error = %v, want ErrInvalidPolicy", err)
	}
}
