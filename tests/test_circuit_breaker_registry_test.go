package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-app-server-02"
)

var breakerNow = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func breakerConfig() impl.Config {
	return impl.Config{
		WindowSize:        6,
		MinRequests:       4,
		FailureRatio:      0.5,
		OpenBackoff:       30 * time.Second,
		HalfOpenProbes:    2,
		HalfOpenSuccesses: 2,
		TicketTTL:         30 * time.Second,
	}
}

func newBreakerRegistry(t *testing.T) *impl.CircuitBreakerRegistry {
	t.Helper()
	r := impl.NewCircuitBreakerRegistry()
	r.SetNow(breakerNow)
	if err := r.Register("db", breakerConfig()); err != nil {
		t.Fatalf("Register(db) failed: %v", err)
	}
	return r
}

func mustAllow(t *testing.T, r *impl.CircuitBreakerRegistry, at time.Time) impl.Ticket {
	t.Helper()
	ticket, err := r.Allow("db", at)
	if err != nil {
		t.Fatalf("Allow(db) failed: %v", err)
	}
	return ticket
}

func TestRegisterValidatesConfigAndDuplicates(t *testing.T) {
	r := impl.NewCircuitBreakerRegistry()
	r.SetNow(breakerNow)

	bad := []impl.Config{
		{WindowSize: 0, MinRequests: 1, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 0, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 5, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 2, FailureRatio: 0, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 2, FailureRatio: 0.5, OpenBackoff: 0, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 2, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 0, HalfOpenSuccesses: 1, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 2, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 0, TicketTTL: time.Second},
		{WindowSize: 4, MinRequests: 2, FailureRatio: 0.5, OpenBackoff: time.Second, HalfOpenProbes: 1, HalfOpenSuccesses: 1, TicketTTL: 0},
	}
	for i, cfg := range bad {
		if err := r.Register("db", cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("bad config %d error = %v, want ErrInvalidConfig", i, err)
		}
	}

	if err := r.Register("db", breakerConfig()); err != nil {
		t.Fatalf("Register valid config failed: %v", err)
	}
	if err := r.Register("db", breakerConfig()); !errors.Is(err, impl.ErrDuplicateDep) {
		t.Fatalf("duplicate register error = %v, want ErrDuplicateDep", err)
	}
	if got := r.Stats().Deps; got != 1 {
		t.Fatalf("Stats().Deps = %d, want 1", got)
	}
}

func TestRegisterRejectsBlankDep(t *testing.T) {
	r := impl.NewCircuitBreakerRegistry()
	r.SetNow(breakerNow)

	if err := r.Register("   ", breakerConfig()); !errors.Is(err, impl.ErrInvalidDep) {
		t.Fatalf("blank dep error = %v, want ErrInvalidDep", err)
	}
}

func TestAllowIssuesTicketWhenClosed(t *testing.T) {
	r := newBreakerRegistry(t)

	ticket := mustAllow(t, r, breakerNow)
	if ticket.ID == "" || ticket.Dep != "db" || ticket.HalfOpen {
		t.Fatalf("ticket = %+v, want a closed-state ticket for db", ticket)
	}
	if !ticket.ExpiresAt.Equal(breakerNow.Add(30 * time.Second)) {
		t.Fatalf("ticket expiry = %v, want %v", ticket.ExpiresAt, breakerNow.Add(30*time.Second))
	}
	if got := r.Stats().Issued; got != 1 {
		t.Fatalf("Stats().Issued = %d, want 1", got)
	}
}

func TestAllowRejectsUnknownDep(t *testing.T) {
	r := newBreakerRegistry(t)

	if _, err := r.Allow("cache", breakerNow); !errors.Is(err, impl.ErrUnknownDep) {
		t.Fatalf("Allow(cache) error = %v, want ErrUnknownDep", err)
	}
	if _, err := r.State("cache", breakerNow); !errors.Is(err, impl.ErrUnknownDep) {
		t.Fatalf("State(cache) error = %v, want ErrUnknownDep", err)
	}
}

func TestClosedTripsOpenAtFailureRatio(t *testing.T) {
	r := newBreakerRegistry(t)

	first := mustAllow(t, r, breakerNow)
	if err := r.Failure(first.ID, "timeout"); err != nil {
		t.Fatalf("first Failure failed: %v", err)
	}
	second := mustAllow(t, r, breakerNow)
	if err := r.Failure(second.ID, "timeout"); err != nil {
		t.Fatalf("second Failure failed: %v", err)
	}
	third := mustAllow(t, r, breakerNow)
	if err := r.Success(third.ID); err != nil {
		t.Fatalf("third Success failed: %v", err)
	}
	fourth := mustAllow(t, r, breakerNow)
	if err := r.Success(fourth.ID); err != nil {
		t.Fatalf("fourth Success failed: %v", err)
	}

	state, err := r.State("db", breakerNow)
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state != impl.StateOpen {
		t.Fatalf("state = %q, want open after 2 failures in 4 requests", state)
	}
	if _, err := r.Allow("db", breakerNow); !errors.Is(err, impl.ErrCircuitOpen) {
		t.Fatalf("Allow while open error = %v, want ErrCircuitOpen", err)
	}
}

func TestBelowMinRequestsDoesNotTrip(t *testing.T) {
	r := newBreakerRegistry(t)

	ticket := mustAllow(t, r, breakerNow)
	if err := r.Failure(ticket.ID, "timeout"); err != nil {
		t.Fatalf("Failure failed: %v", err)
	}
	state, err := r.State("db", breakerNow)
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state != impl.StateClosed {
		t.Fatalf("state = %q, want closed below MinRequests", state)
	}
}

func TestHalfOpenAfterBackoff(t *testing.T) {
	r := newBreakerRegistry(t)

	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	if state, err := r.State("db", breakerNow); err != nil || state != impl.StateOpen {
		t.Fatalf("state right after trip = %q err=%v, want open", state, err)
	}
	at := breakerNow.Add(30 * time.Second)
	state, err := r.State("db", at)
	if err != nil {
		t.Fatalf("State after backoff failed: %v", err)
	}
	if state != impl.StateHalfOpen {
		t.Fatalf("state after backoff = %q, want half_open", state)
	}
	ticket, err := r.Allow("db", at)
	if err != nil {
		t.Fatalf("Allow in half-open failed: %v", err)
	}
	if !ticket.HalfOpen {
		t.Fatalf("probe ticket = %+v, want HalfOpen true", ticket)
	}
}

func TestHalfOpenSuccessesCloseCircuit(t *testing.T) {
	r := newBreakerRegistry(t)
	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	at := breakerNow.Add(30 * time.Second)
	if _, err := r.State("db", at); err != nil {
		t.Fatalf("State failed: %v", err)
	}

	first := mustAllow(t, r, at)
	if err := r.Success(first.ID); err != nil {
		t.Fatalf("first probe success failed: %v", err)
	}
	if state, _ := r.State("db", at); state != impl.StateHalfOpen {
		t.Fatalf("state after one success = %q, want half_open", state)
	}
	second := mustAllow(t, r, at)
	if err := r.Success(second.ID); err != nil {
		t.Fatalf("second probe success failed: %v", err)
	}
	if state, _ := r.State("db", at); state != impl.StateClosed {
		t.Fatalf("state after two successes = %q, want closed", state)
	}
}

func TestHalfOpenFailureReopens(t *testing.T) {
	r := newBreakerRegistry(t)
	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	at := breakerNow.Add(30 * time.Second)
	if _, err := r.State("db", at); err != nil {
		t.Fatalf("State failed: %v", err)
	}
	probe := mustAllow(t, r, at)
	if err := r.Failure(probe.ID, "timeout"); err != nil {
		t.Fatalf("probe failure failed: %v", err)
	}
	later := at.Add(time.Second)
	if state, _ := r.State("db", later); state != impl.StateOpen {
		t.Fatalf("state one second after probe failure = %q, want open", state)
	}
	if _, err := r.Allow("db", later); !errors.Is(err, impl.ErrCircuitOpen) {
		t.Fatalf("Allow after probe failure error = %v, want ErrCircuitOpen", err)
	}
}

func TestTicketOneTimeUse(t *testing.T) {
	r := newBreakerRegistry(t)
	ticket := mustAllow(t, r, breakerNow)

	if err := r.Success(ticket.ID); err != nil {
		t.Fatalf("first Success failed: %v", err)
	}
	if err := r.Success(ticket.ID); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("second Success error = %v, want ErrTicketUsed", err)
	}
}

func TestTicketExpired(t *testing.T) {
	r := newBreakerRegistry(t)
	ticket := mustAllow(t, r, breakerNow)

	r.SetNow(breakerNow.Add(31 * time.Second))
	if err := r.Success(ticket.ID); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired ticket error = %v, want ErrTicketExpired", err)
	}
}

func TestFailureRejectsBlankKind(t *testing.T) {
	r := newBreakerRegistry(t)
	ticket := mustAllow(t, r, breakerNow)

	if err := r.Failure(ticket.ID, "   "); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("blank kind error = %v, want ErrInvalidKind", err)
	}
}

func TestTripForceOpensAndResetCloses(t *testing.T) {
	r := newBreakerRegistry(t)

	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	if state, _ := r.State("db", breakerNow); state != impl.StateOpen {
		t.Fatalf("state after Trip = %q, want open", state)
	}
	if got := r.Stats().Trips; got != 1 {
		t.Fatalf("Stats().Trips after Trip = %d, want 1", got)
	}
	if _, err := r.Allow("db", breakerNow); !errors.Is(err, impl.ErrCircuitOpen) {
		t.Fatalf("Allow while open error = %v, want ErrCircuitOpen", err)
	}
	if err := r.Reset("db"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if state, _ := r.State("db", breakerNow); state != impl.StateClosed {
		t.Fatalf("state after Reset = %q, want closed", state)
	}
	if _, err := r.Allow("db", breakerNow); err != nil {
		t.Fatalf("Allow after Reset failed: %v", err)
	}
	if got := r.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestSnapshotRestorePreservesHalfOpenTicket(t *testing.T) {
	r := newBreakerRegistry(t)
	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	at := breakerNow.Add(30 * time.Second)
	r.SetNow(at)
	if state, _ := r.State("db", at); state != impl.StateHalfOpen {
		t.Fatalf("state before snapshot = %q, want half_open", state)
	}
	ticket := mustAllow(t, r, at)
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewCircuitBreakerRegistry()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if state, err := restored.State("db", at); err != nil || state != impl.StateHalfOpen {
		t.Fatalf("restored state = %q err=%v, want half_open", state, err)
	}
	if err := restored.Success(ticket.ID); err != nil {
		t.Fatalf("Success with restored ticket failed: %v", err)
	}
	if state, _ := restored.State("db", at); state != impl.StateHalfOpen {
		t.Fatalf("state after one restored probe = %q, want half_open", state)
	}
}

func TestStatsCountsOutcomes(t *testing.T) {
	r := newBreakerRegistry(t)

	ok := mustAllow(t, r, breakerNow)
	if err := r.Success(ok.ID); err != nil {
		t.Fatalf("Success failed: %v", err)
	}
	bad := mustAllow(t, r, breakerNow)
	if err := r.Failure(bad.ID, "timeout"); err != nil {
		t.Fatalf("Failure failed: %v", err)
	}
	stats := r.Stats()
	if stats.Issued != 2 || stats.Successes != 1 || stats.Failures != 1 {
		t.Fatalf("stats = %+v, want issued=2 successes=1 failures=1", stats)
	}

	if err := r.Trip("db", "manual"); err != nil {
		t.Fatalf("Trip failed: %v", err)
	}
	if _, err := r.Allow("db", breakerNow); !errors.Is(err, impl.ErrCircuitOpen) {
		t.Fatalf("Allow while open error = %v, want ErrCircuitOpen", err)
	}
	stats = r.Stats()
	if stats.Trips != 1 || stats.Rejected != 1 || stats.Deps != 1 {
		t.Fatalf("stats = %+v, want trips=1 rejected=1 deps=1", stats)
	}
}
