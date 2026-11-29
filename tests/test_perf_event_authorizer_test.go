package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys2-04"
)

var authNow = time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)

func newAuthorizer(t *testing.T) *impl.PerfEventAuthorizer {
	t.Helper()
	a := impl.NewPerfEventAuthorizer(impl.AuthorizerConfig{
		SettlementWindow:     5 * time.Second,
		MaxCountersPerTenant: 8,
	})
	a.SetNow(authNow)
	return a
}

func installPolicy(t *testing.T, a *impl.PerfEventAuthorizer, tenant string, maxCounters int) {
	t.Helper()
	err := a.SetPolicy(impl.TenantPolicy{
		Tenant:            tenant,
		AllowedEvents:     []string{impl.EventCPUCycles, impl.EventCacheMiss},
		AllowedRequesters: []string{"agent-a"},
		AllowKernel:       false,
		MaxCounters:       maxCounters,
		MaxSampleHz:       4000,
		MaxAggregateHz:    6000,
	})
	if err != nil {
		t.Fatalf("SetPolicy(%s) failed: %v", tenant, err)
	}
}

func openRequest(tenant string, pid int, eventType string) impl.OpenRequest {
	return impl.OpenRequest{Tenant: tenant, Requester: "agent-a", PID: pid, EventType: eventType, SampleHz: 1000}
}

func TestSetPolicyRejectsInvalidBudgets(t *testing.T) {
	a := newAuthorizer(t)

	bad := impl.TenantPolicy{
		Tenant:            "t1",
		AllowedEvents:     []string{impl.EventCPUCycles},
		AllowedRequesters: []string{"agent-a"},
		MaxCounters:       0,
		MaxSampleHz:       1000,
		MaxAggregateHz:    1000,
	}
	if err := a.SetPolicy(bad); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero counter budget error = %v, want ErrInvalidPolicy", err)
	}

	emptyEvents := bad
	emptyEvents.MaxCounters = 2
	emptyEvents.AllowedEvents = nil
	if err := a.SetPolicy(emptyEvents); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("empty event list error = %v, want ErrInvalidPolicy", err)
	}

	good := bad
	good.MaxCounters = 2
	good.MaxSampleHz = 4000
	good.MaxAggregateHz = 6000
	if err := a.SetPolicy(good); err != nil {
		t.Fatalf("valid SetPolicy failed: %v", err)
	}
	if err := a.SetPolicy(good); !errors.Is(err, impl.ErrDuplicatePolicy) {
		t.Fatalf("duplicate policy error = %v, want ErrDuplicatePolicy", err)
	}
}

func TestOpenRequiresKnownTenant(t *testing.T) {
	a := newAuthorizer(t)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	if _, err := a.Open(openRequest("ghost", 100, impl.EventCPUCycles)); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("unknown tenant error = %v, want ErrUnknownTenant", err)
	}
}

func TestOpenRejectsDisallowedEventType(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	if _, err := a.Open(openRequest("t1", 100, impl.EventSyscall)); !errors.Is(err, impl.ErrEventDenied) {
		t.Fatalf("disallowed event error = %v, want ErrEventDenied", err)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Counters != 0 || meter.Opened != 0 {
		t.Fatalf("meter after denial = %+v, want no counters", meter)
	}
}

func TestOpenDenialHidesTargetExistence(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	_, known := a.Open(openRequest("t1", 100, impl.EventSyscall))
	_, unknown := a.Open(openRequest("t1", 9999, impl.EventSyscall))
	if !errors.Is(known, impl.ErrEventDenied) || !errors.Is(unknown, impl.ErrEventDenied) {
		t.Fatalf("errors = %v / %v, want ErrEventDenied for both", known, unknown)
	}
	if known.Error() != unknown.Error() {
		t.Fatalf("denial leaks target existence: %q vs %q", known.Error(), unknown.Error())
	}
	if _, err := a.Open(openRequest("t1", 9999, impl.EventCPUCycles)); !errors.Is(err, impl.ErrNoSuchTarget) {
		t.Fatalf("authorized event for missing target error = %v, want ErrNoSuchTarget", err)
	}
}

func TestOpenRejectsKernelSampling(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	req := openRequest("t1", 100, impl.EventCPUCycles)
	req.Kernel = true
	if _, err := a.Open(req); !errors.Is(err, impl.ErrKernelDenied) {
		t.Fatalf("kernel sampling error = %v, want ErrKernelDenied", err)
	}
}

func TestOpenRejectsSampleRateAboveCeiling(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	fast := openRequest("t1", 100, impl.EventCPUCycles)
	fast.SampleHz = 8000
	if _, err := a.Open(fast); !errors.Is(err, impl.ErrSampleHzTooHigh) {
		t.Fatalf("fast sample error = %v, want ErrSampleHzTooHigh", err)
	}

	negative := openRequest("t1", 100, impl.EventCPUCycles)
	negative.SampleHz = -1
	if _, err := a.Open(negative); !errors.Is(err, impl.ErrInvalidSampleHz) {
		t.Fatalf("negative sample error = %v, want ErrInvalidSampleHz", err)
	}

	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Counters != 0 {
		t.Fatalf("meter counters = %d, want 0 after silent-downgrade check", meter.Counters)
	}
}

func TestOpenEnforcesCounterQuota(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 2)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	first, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	if first <= 0 {
		t.Fatalf("counter id = %d, want positive", first)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCacheMiss)); err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); !errors.Is(err, impl.ErrCounterQuota) {
		t.Fatalf("third Open error = %v, want ErrCounterQuota", err)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Counters != 2 {
		t.Fatalf("meter counters = %d, want 2", meter.Counters)
	}
}

func TestOpenAllowsSharedTargetAcrossTenants(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	installPolicy(t, a, "t2", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	first, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("tenant t1 Open failed: %v", err)
	}
	second, err := a.Open(openRequest("t2", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("tenant t2 Open failed: %v", err)
	}
	if first == second {
		t.Fatalf("both tenants received counter id %d", first)
	}
	for _, tenant := range []string{"t1", "t2"} {
		meter, err := a.Meter(tenant)
		if err != nil {
			t.Fatalf("Meter(%s) failed: %v", tenant, err)
		}
		if meter.Counters != 1 {
			t.Fatalf("Meter(%s).Counters = %d, want 1", tenant, meter.Counters)
		}
	}
}

func TestCloseSettlesUsage(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	counter, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if err := a.Close(counter); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Counters != 0 || meter.Closed != 1 || meter.Opened != 1 {
		t.Fatalf("meter after close = %+v, want opened 1 closed 1 counters 0", meter)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); err != nil {
		t.Fatalf("Open after close failed: %v", err)
	}
	if err := a.Close(counter); !errors.Is(err, impl.ErrCounterNotFound) {
		t.Fatalf("double Close error = %v, want ErrCounterNotFound", err)
	}
}

func TestAdjustRejectsAbovePolicyCeiling(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	counter, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if err := a.Adjust(counter, 5000); !errors.Is(err, impl.ErrSampleHzTooHigh) {
		t.Fatalf("Adjust above ceiling error = %v, want ErrSampleHzTooHigh", err)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.ActiveHz != 1000 {
		t.Fatalf("ActiveHz after rejected adjust = %d, want 1000", meter.ActiveHz)
	}
	if err := a.Adjust(counter, 2000); err != nil {
		t.Fatalf("Adjust within ceiling failed: %v", err)
	}
}

func TestAdjustRejectsAggregateBudget(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	first := openRequest("t1", 100, impl.EventCPUCycles)
	first.SampleHz = 2000
	second := openRequest("t1", 100, impl.EventCacheMiss)
	second.SampleHz = 2000
	if _, err := a.Open(first); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	secondID, err := a.Open(second)
	if err != nil {
		t.Fatalf("second Open failed: %v", err)
	}

	if err := a.Adjust(secondID, 3500); !errors.Is(err, impl.ErrSampleBudget) {
		t.Fatalf("aggregate Adjust error = %v, want ErrSampleBudget", err)
	}
	if err := a.Adjust(secondID, 3000); err != nil {
		t.Fatalf("Adjust to exact budget failed: %v", err)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.ActiveHz != 5000 {
		t.Fatalf("ActiveHz = %d, want 5000", meter.ActiveHz)
	}
}

func TestExitTargetReclaimsWithinWindow(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCacheMiss)); err != nil {
		t.Fatalf("second Open failed: %v", err)
	}

	if got := a.ExitTarget(100); got != 2 {
		t.Fatalf("ExitTarget = %d, want 2", got)
	}
	if got := a.Sweep(); got != 2 {
		t.Fatalf("Sweep inside window = %d, want 2", got)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Counters != 0 || meter.Leaked != 0 {
		t.Fatalf("meter after reclaim = %+v, want no counters and no leaks", meter)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); err != nil {
		t.Fatalf("Open after reclaim failed: %v", err)
	}
}

func TestLeakedCountersBlockTenant(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if got := a.ExitTarget(100); got != 1 {
		t.Fatalf("ExitTarget = %d, want 1", got)
	}

	a.SetNow(authNow.Add(10 * time.Second))
	if got := a.Sweep(); got != 0 {
		t.Fatalf("Sweep past window = %d, want 0", got)
	}
	meter, err := a.Meter("t1")
	if err != nil {
		t.Fatalf("Meter failed: %v", err)
	}
	if meter.Leaked != 1 {
		t.Fatalf("meter leaked = %d, want 1", meter.Leaked)
	}
	if _, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles)); !errors.Is(err, impl.ErrTenantLeaked) {
		t.Fatalf("Open after leak error = %v, want ErrTenantLeaked", err)
	}
}

func TestOpenRejectsUnauthorizedRequester(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}

	req := openRequest("t1", 100, impl.EventCPUCycles)
	req.Requester = "agent-z"
	if _, err := a.Open(req); !errors.Is(err, impl.ErrUnauthorizedRequester) {
		t.Fatalf("foreign requester error = %v, want ErrUnauthorizedRequester", err)
	}
}

func TestSnapshotRestorePreservesCountersAndBudget(t *testing.T) {
	a := newAuthorizer(t)
	installPolicy(t, a, "t1", 4)
	if err := a.TrackTarget(impl.Target{PID: 100, UID: 0}); err != nil {
		t.Fatalf("TrackTarget failed: %v", err)
	}
	counter, err := a.Open(openRequest("t1", 100, impl.EventCPUCycles))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := a.NoteLoss(counter, 7); err != nil {
		t.Fatalf("NoteLoss failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newAuthorizer(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	meter, err := restored.Meter("t1")
	if err != nil {
		t.Fatalf("restored Meter failed: %v", err)
	}
	if meter.Counters != 1 || meter.ActiveHz != 1000 || meter.SampleLoss != 7 {
		t.Fatalf("restored meter = %+v, want counters 1 hz 1000 loss 7", meter)
	}
	if err := restored.Adjust(counter, 9000); !errors.Is(err, impl.ErrSampleHzTooHigh) {
		t.Fatalf("restored budget error = %v, want ErrSampleHzTooHigh", err)
	}
	if err := restored.Close(counter); err != nil {
		t.Fatalf("restored Close failed: %v", err)
	}
	if _, err := restored.Meter("t1"); err != nil {
		t.Fatalf("Meter after restored close failed: %v", err)
	}

	broken := newAuthorizer(t)
	if err := broken.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage Restore error = %v, want ErrBadSnapshot", err)
	}
}
