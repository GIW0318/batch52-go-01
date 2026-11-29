package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-sre2-04"
)

func newLedger(t *testing.T) *impl.RetryBudgetLedger {
	t.Helper()
	return impl.NewRetryBudgetLedger()
}

func registerRoute(t *testing.T, l *impl.RetryBudgetLedger, name string, capacity, initial int) {
	t.Helper()
	if err := l.Register(impl.RouteSpec{Name: name, Capacity: capacity, Initial: initial}); err != nil {
		t.Fatalf("Register(%q) failed: %v", name, err)
	}
}

func setPolicy(t *testing.T, l *impl.RetryBudgetLedger, route string, p impl.Policy) {
	t.Helper()
	if err := l.SetPolicy(route, p); err != nil {
		t.Fatalf("SetPolicy(%q) failed: %v", route, err)
	}
}

func standardPolicy() impl.Policy {
	return impl.Policy{RetryCost: 1, CallerCapacity: 5, CallerInitial: 5}
}

func registerStandard(t *testing.T, l *impl.RetryBudgetLedger) {
	t.Helper()
	registerRoute(t, l, "api", 1000, 1000)
	setPolicy(t, l, "api", standardPolicy())
}

func mustRetry(t *testing.T, l *impl.RetryBudgetLedger, route, caller string, at int64) {
	t.Helper()
	if err := l.Record(route, caller, impl.Outcome{Kind: impl.OutcomeRetry, At: at}); err != nil {
		t.Fatalf("Record(%q, retry) failed: %v", route, err)
	}
}

func budgetOf(t *testing.T, l *impl.RetryBudgetLedger, route, caller string) impl.Budget {
	t.Helper()
	b, err := l.Budget(route, caller)
	if err != nil {
		t.Fatalf("Budget(%q, %q) failed: %v", route, caller, err)
	}
	return b
}

func TestRegisterValidation(t *testing.T) {
	l := newLedger(t)

	if err := l.Register(impl.RouteSpec{Name: "  ", Capacity: 10}); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("blank route error = %v, want ErrInvalidRoute", err)
	}
	if err := l.Register(impl.RouteSpec{Name: "api", Capacity: 0}); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidRoute", err)
	}
	if err := l.Register(impl.RouteSpec{Name: "api", Capacity: 10, Initial: 11}); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("initial above capacity error = %v, want ErrInvalidRoute", err)
	}
	registerRoute(t, l, "api", 10, 10)
	if err := l.Register(impl.RouteSpec{Name: "api", Capacity: 10}); !errors.Is(err, impl.ErrDuplicateRoute) {
		t.Fatalf("duplicate route error = %v, want ErrDuplicateRoute", err)
	}
}

func TestAllowValidation(t *testing.T) {
	l := newLedger(t)
	registerStandard(t, l)

	if _, err := l.Allow("missing", "caller", 0); !errors.Is(err, impl.ErrUnknownRoute) {
		t.Fatalf("unknown route error = %v, want ErrUnknownRoute", err)
	}
	if _, err := l.Allow("api", "   ", 0); !errors.Is(err, impl.ErrInvalidCaller) {
		t.Fatalf("blank caller error = %v, want ErrInvalidCaller", err)
	}
}

func TestRecordValidation(t *testing.T) {
	l := newLedger(t)

	if err := l.Record("missing", "caller", impl.Outcome{Kind: impl.OutcomeSuccess}); !errors.Is(err, impl.ErrUnknownRoute) {
		t.Fatalf("unknown route error = %v, want ErrUnknownRoute", err)
	}
	registerStandard(t, l)
	if err := l.Record("api", "  ", impl.Outcome{Kind: impl.OutcomeSuccess}); !errors.Is(err, impl.ErrInvalidCaller) {
		t.Fatalf("blank caller error = %v, want ErrInvalidCaller", err)
	}
	if err := l.Record("api", "caller", impl.Outcome{Kind: "panic"}); !errors.Is(err, impl.ErrInvalidOutcome) {
		t.Fatalf("unknown outcome error = %v, want ErrInvalidOutcome", err)
	}
}

func TestRetryConsumesTokens(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 1000, 1000)
	setPolicy(t, l, "api", impl.Policy{RetryCost: 2, CallerCapacity: 10, CallerInitial: 10})

	mustRetry(t, l, "api", "caller", 0)
	mustRetry(t, l, "api", "caller", 1)

	b := budgetOf(t, l, "api", "caller")
	if b.CallerTokens != 6 {
		t.Fatalf("CallerTokens = %d, want 6", b.CallerTokens)
	}
	if b.Retries != 2 {
		t.Fatalf("Retries = %d, want 2", b.Retries)
	}
}

func TestRetryExhaustion(t *testing.T) {
	l := newLedger(t)
	registerStandard(t, l)

	for i := 0; i < 5; i++ {
		mustRetry(t, l, "api", "caller", int64(i))
	}
	if err := l.Record("api", "caller", impl.Outcome{Kind: impl.OutcomeRetry, At: 6}); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("over budget error = %v, want ErrBudgetExhausted", err)
	}
	b := budgetOf(t, l, "api", "caller")
	if b.CallerTokens != 0 || b.Retries != 5 {
		t.Fatalf("budget after exhaustion = %+v, want tokens 0 retries 5", b)
	}
}

func TestAllowReportsDegraded(t *testing.T) {
	l := newLedger(t)
	registerStandard(t, l)
	for i := 0; i < 5; i++ {
		mustRetry(t, l, "api", "caller", int64(i))
	}

	dec, err := l.Allow("api", "caller", 10)
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if !dec.Allowed {
		t.Fatalf("degraded first attempt was not allowed: %+v", dec)
	}
	if !dec.Degraded {
		t.Fatalf("decision = %+v, want Degraded true", dec)
	}
	if dec.Tokens != 0 {
		t.Fatalf("decision tokens = %d, want 0", dec.Tokens)
	}
	if got := budgetOf(t, l, "api", "caller").Degraded; got != 1 {
		t.Fatalf("Degraded counter = %d, want 1", got)
	}
	if _, err := l.Allow("api", "caller", 11); err != nil {
		t.Fatalf("second Allow failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").Degraded; got != 2 {
		t.Fatalf("Degraded counter after second call = %d, want 2", got)
	}
}

func TestRefillSetsWatermarkIdempotently(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 10, 0)
	setPolicy(t, l, "api", standardPolicy())

	if err := l.Refill("api", 4); err != nil {
		t.Fatalf("Refill(4) failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").RouteTokens; got != 4 {
		t.Fatalf("RouteTokens = %d, want 4", got)
	}
	if err := l.Refill("api", 4); err != nil {
		t.Fatalf("second Refill(4) failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").RouteTokens; got != 4 {
		t.Fatalf("RouteTokens after repeat = %d, want 4", got)
	}
	if err := l.Refill("api", 3); err != nil {
		t.Fatalf("Refill(3) failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").RouteTokens; got != 4 {
		t.Fatalf("lower refill reduced tokens to %d, want 4", got)
	}
	if err := l.Refill("api", 6); err != nil {
		t.Fatalf("Refill(6) failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").RouteTokens; got != 6 {
		t.Fatalf("RouteTokens = %d, want 6", got)
	}
}

func TestRefillCappedAtCapacity(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 10, 0)
	setPolicy(t, l, "api", standardPolicy())

	if err := l.Refill("api", 9999); err != nil {
		t.Fatalf("Refill failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").RouteTokens; got != 10 {
		t.Fatalf("RouteTokens = %d, want capacity 10", got)
	}
}

func TestRefillValidation(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 10, 0)
	setPolicy(t, l, "api", standardPolicy())

	if err := l.Refill("missing", 1); !errors.Is(err, impl.ErrUnknownRoute) {
		t.Fatalf("unknown route error = %v, want ErrUnknownRoute", err)
	}
	if err := l.Refill("api", -1); !errors.Is(err, impl.ErrInvalidRefill) {
		t.Fatalf("negative refill error = %v, want ErrInvalidRefill", err)
	}
	if err := l.Refill("api", 0); err != nil {
		t.Fatalf("zero refill must be a no-op, got %v", err)
	}
}

func TestFractionalRefillAccumulates(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 100, 100)
	setPolicy(t, l, "api", impl.Policy{RetryCost: 1, CallerCapacity: 10, CallerInitial: 0, RefillPerSuccess: 0.4})

	for i := 0; i < 3; i++ {
		if err := l.Record("api", "caller", impl.Outcome{Kind: impl.OutcomeSuccess, At: int64(i)}); err != nil {
			t.Fatalf("Record(success) failed: %v", err)
		}
	}
	if got := budgetOf(t, l, "api", "caller").CallerTokens; got != 1 {
		t.Fatalf("CallerTokens after 1.2 tokens = %d, want 1", got)
	}
}

func TestSuccessRefillCapped(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 100, 100)
	setPolicy(t, l, "api", impl.Policy{RetryCost: 1, CallerCapacity: 2, CallerInitial: 2, RefillPerSuccess: 1.5})

	if err := l.Record("api", "caller", impl.Outcome{Kind: impl.OutcomeSuccess, At: 1}); err != nil {
		t.Fatalf("Record(success) failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").CallerTokens; got != 2 {
		t.Fatalf("CallerTokens = %d, want capacity 2", got)
	}
}

func TestResetCallerRestoresBudget(t *testing.T) {
	l := newLedger(t)
	registerStandard(t, l)
	mustRetry(t, l, "api", "caller", 0)
	mustRetry(t, l, "api", "caller", 1)

	if err := l.ResetCaller("api", "caller"); err != nil {
		t.Fatalf("ResetCaller failed: %v", err)
	}
	b := budgetOf(t, l, "api", "caller")
	if b.CallerTokens != 5 || b.Retries != 0 {
		t.Fatalf("budget after reset = %+v, want tokens 5 retries 0", b)
	}
	if err := l.ResetCaller("api", "caller"); err != nil {
		t.Fatalf("second ResetCaller failed: %v", err)
	}
	if got := budgetOf(t, l, "api", "caller").CallerTokens; got != 5 {
		t.Fatalf("CallerTokens after repeated reset = %d, want 5", got)
	}
	if err := l.ResetCaller("missing", "caller"); !errors.Is(err, impl.ErrUnknownRoute) {
		t.Fatalf("unknown route error = %v, want ErrUnknownRoute", err)
	}
	if err := l.ResetCaller("api", " "); !errors.Is(err, impl.ErrInvalidCaller) {
		t.Fatalf("blank caller error = %v, want ErrInvalidCaller", err)
	}
}

func TestSetPolicyValidation(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 100, 100)

	if err := l.SetPolicy("missing", standardPolicy()); !errors.Is(err, impl.ErrUnknownRoute) {
		t.Fatalf("unknown route error = %v, want ErrUnknownRoute", err)
	}
	cases := []impl.Policy{
		{RetryCost: 0, CallerCapacity: 5, CallerInitial: 5},
		{RetryCost: 1, CallerCapacity: 5, CallerInitial: 5, RefillPerSuccess: -0.1},
		{RetryCost: 1, CallerCapacity: 5, CallerInitial: 5, RefillPerMs: -1},
		{RetryCost: 1, CallerCapacity: 0, CallerInitial: 0},
		{RetryCost: 1, CallerCapacity: 5, CallerInitial: 6},
	}
	for i, p := range cases {
		if err := l.SetPolicy("api", p); !errors.Is(err, impl.ErrInvalidPolicy) {
			t.Fatalf("case %d error = %v, want ErrInvalidPolicy", i, err)
		}
	}
	if err := l.SetPolicy("api", standardPolicy()); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}

func TestRoutesSorted(t *testing.T) {
	l := newLedger(t)
	for _, name := range []string{"web", "api", "db"} {
		registerRoute(t, l, name, 10, 10)
	}
	got := l.Routes()
	want := []string{"api", "db", "web"}
	if len(got) != len(want) {
		t.Fatalf("Routes() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Routes() = %v, want %v", got, want)
		}
	}
}

func TestSnapshotRestoreKeepsBudgets(t *testing.T) {
	l := newLedger(t)
	registerRoute(t, l, "api", 100, 100)
	setPolicy(t, l, "api", standardPolicy())
	mustRetry(t, l, "api", "caller", 0)
	mustRetry(t, l, "api", "caller", 1)

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newLedger(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	b := budgetOf(t, restored, "api", "caller")
	if b.CallerTokens != 3 || b.Retries != 2 {
		t.Fatalf("restored budget = %+v, want tokens 3 retries 2", b)
	}
	mustRetry(t, restored, "api", "caller", 2)
	if got := budgetOf(t, restored, "api", "caller").CallerTokens; got != 2 {
		t.Fatalf("CallerTokens after post restore retry = %d, want 2", got)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage payload error = %v, want ErrBadSnapshot", err)
	}
}
