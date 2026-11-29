package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth-01"
)

var arbiterBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newArbiter(cfg impl.ArbiterConfig) *impl.ConcurrentSessionArbiter {
	a := impl.NewConcurrentSessionArbiter(cfg)
	a.SetNow(arbiterBase)
	return a
}

func mustRegister(t *testing.T, a *impl.ConcurrentSessionArbiter, subject, tenant, key string, protected bool) impl.Decision {
	t.Helper()
	d, err := a.Register(subject, tenant, impl.SessionSpec{Client: "web", Key: key, Protected: protected})
	if err != nil {
		t.Fatalf("Register(%s,%s,%s) failed: %v", subject, tenant, key, err)
	}
	return d
}

func mustSession(t *testing.T, a *impl.ConcurrentSessionArbiter, id string) impl.Session {
	t.Helper()
	s, ok := a.Session(id)
	if !ok {
		t.Fatalf("Session(%s) missing", id)
	}
	return s
}

func TestArbiterDefaultsApplyForZeroConfig(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})

	d := mustRegister(t, a, "alice", "tenant-a", "k1", false)
	if !d.Allowed || d.SessionID == "" || d.Reason != impl.SessionRegistered {
		t.Fatalf("first decision = %+v", d)
	}
	usage, err := a.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy failed: %v", err)
	}
	if usage.UserLimit != impl.DefaultUserLimit || usage.TenantLimit != impl.DefaultTenantLimit {
		t.Fatalf("usage limits = %d/%d, want %d/%d", usage.UserLimit, usage.TenantLimit, impl.DefaultUserLimit, impl.DefaultTenantLimit)
	}
}

func TestRegisterRejectsBlankSubjectOrTenant(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})
	spec := impl.SessionSpec{Client: "web", Key: "k1"}

	if _, err := a.Register(" ", "tenant-a", spec); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank subject error = %v, want ErrInvalidSubject", err)
	}
	if _, err := a.Register("alice", "  ", spec); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
}

func TestRegisterFirstSessionBindsFields(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})

	d := mustRegister(t, a, "alice", "tenant-a", "k1", false)
	if len(d.Evicted) != 0 {
		t.Fatalf("fresh registration evicted %v, want none", d.Evicted)
	}
	s := mustSession(t, a, d.SessionID)
	if s.Subject != "alice" || s.Tenant != "tenant-a" || s.Client != "web" || s.Key != "k1" {
		t.Fatalf("session binding = %+v", s)
	}
	if !s.CreatedAt.Equal(arbiterBase) || !s.LastActive.Equal(arbiterBase) {
		t.Fatalf("session times = %v/%v, want %v", s.CreatedAt, s.LastActive, arbiterBase)
	}
	if s.Protected {
		t.Fatalf("session marked protected unexpectedly: %+v", s)
	}
}

func TestRegisterAtUserLimitEvictsOldestUnprotected(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 2, TenantLimit: 10, TouchInterval: time.Minute, IdleTTL: time.Hour})

	keep := mustRegister(t, a, "alice", "tenant-a", "protected", true)
	a.SetNow(arbiterBase.Add(time.Minute))
	victim := mustRegister(t, a, "alice", "tenant-a", "normal-1", false)
	a.SetNow(arbiterBase.Add(2 * time.Minute))
	fresh := mustRegister(t, a, "alice", "tenant-a", "normal-2", false)

	if fresh.Reason != impl.SessionEvictedOldest {
		t.Fatalf("decision reason = %q, want %q", fresh.Reason, impl.SessionEvictedOldest)
	}
	if len(fresh.Evicted) != 1 || fresh.Evicted[0] != victim.SessionID {
		t.Fatalf("evicted = %v, want [%s]", fresh.Evicted, victim.SessionID)
	}
	if _, ok := a.Session(keep.SessionID); !ok {
		t.Fatalf("protected session %s was evicted", keep.SessionID)
	}
	if _, ok := a.Session(victim.SessionID); ok {
		t.Fatalf("victim session %s still present", victim.SessionID)
	}
	if _, ok := a.Session(fresh.SessionID); !ok {
		t.Fatalf("fresh session %s missing", fresh.SessionID)
	}
}

func TestRegisterRejectsWhenTenantQuotaFull(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 3, TenantLimit: 2, TouchInterval: time.Minute, IdleTTL: time.Hour})

	mustRegister(t, a, "alice", "tenant-a", "k1", false)
	mustRegister(t, a, "bob", "tenant-a", "k1", false)
	_, err := a.Register("carol", "tenant-a", impl.SessionSpec{Client: "web", Key: "k1"})
	if !errors.Is(err, impl.ErrTenantQuota) {
		t.Fatalf("third subject error = %v, want ErrTenantQuota", err)
	}
	usage, occErr := a.Occupancy("tenant-a")
	if occErr != nil {
		t.Fatalf("Occupancy failed: %v", occErr)
	}
	if usage.Total != 2 {
		t.Fatalf("tenant total = %d, want 2", usage.Total)
	}
}

func TestTouchRequiresMatchingSubject(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})
	d := mustRegister(t, a, "alice", "tenant-a", "k1", false)

	if err := a.Touch("bob", d.SessionID); !errors.Is(err, impl.ErrForeignSubject) {
		t.Fatalf("foreign touch error = %v, want ErrForeignSubject", err)
	}
	if err := a.Touch("alice", "session-missing"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("missing touch error = %v, want ErrSessionNotFound", err)
	}
}

func TestTouchCoalescesRapidActivity(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{TouchInterval: 30 * time.Second})
	d := mustRegister(t, a, "alice", "tenant-a", "k1", false)

	a.SetNow(arbiterBase.Add(10 * time.Second))
	if err := a.Touch("alice", d.SessionID); err != nil {
		t.Fatalf("Touch within window failed: %v", err)
	}
	if s := mustSession(t, a, d.SessionID); !s.LastActive.Equal(arbiterBase) {
		t.Fatalf("LastActive = %v, want unchanged %v", s.LastActive, arbiterBase)
	}

	a.SetNow(arbiterBase.Add(31 * time.Second))
	if err := a.Touch("alice", d.SessionID); err != nil {
		t.Fatalf("Touch after window failed: %v", err)
	}
	if s := mustSession(t, a, d.SessionID); !s.LastActive.Equal(arbiterBase.Add(31 * time.Second)) {
		t.Fatalf("LastActive = %v, want %v", s.LastActive, arbiterBase.Add(31*time.Second))
	}
}

func TestReleaseDropsSessionOnce(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})
	d := mustRegister(t, a, "alice", "tenant-a", "k1", false)

	if err := a.Release(d.SessionID); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, ok := a.Session(d.SessionID); ok {
		t.Fatalf("released session %s still visible", d.SessionID)
	}
	if err := a.Release(d.SessionID); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("second Release error = %v, want ErrSessionNotFound", err)
	}
	usage, err := a.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy failed: %v", err)
	}
	if usage.Total != 0 {
		t.Fatalf("tenant total after release = %d, want 0", usage.Total)
	}
}

func TestSetPolicyValidatesAndApplies(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{})

	if err := a.SetPolicy("tenant-a", impl.Policy{UserLimit: 0, TenantLimit: 4, IdleTTL: time.Hour}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero user limit error = %v, want ErrInvalidPolicy", err)
	}
	if err := a.SetPolicy("  ", impl.Policy{UserLimit: 2, TenantLimit: 4, IdleTTL: time.Hour}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := a.SetPolicy("tenant-a", impl.Policy{UserLimit: 2, TenantLimit: 4, IdleTTL: time.Hour}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	usage, err := a.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy failed: %v", err)
	}
	if usage.UserLimit != 2 || usage.TenantLimit != 4 {
		t.Fatalf("tenant limits = %d/%d, want 2/4", usage.UserLimit, usage.TenantLimit)
	}
}

func TestTerminateAllCountsOnlySubjectSessions(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 4, TenantLimit: 10, TouchInterval: time.Minute, IdleTTL: time.Hour})

	mustRegister(t, a, "alice", "tenant-a", "k1", false)
	mustRegister(t, a, "alice", "tenant-b", "k2", false)
	bob := mustRegister(t, a, "bob", "tenant-a", "k1", false)

	n, err := a.TerminateAll("alice", "credential leak")
	if err != nil {
		t.Fatalf("TerminateAll failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("TerminateAll(alice) = %d, want 2", n)
	}
	if _, ok := a.Session(bob.SessionID); !ok {
		t.Fatalf("bob session removed by alice termination")
	}
	if _, err := a.TerminateAll("alice", " "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
}

func TestSweepRemovesIdleUnprotectedSessions(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 4, TenantLimit: 10, TouchInterval: time.Minute, IdleTTL: 10 * time.Minute})

	normal := mustRegister(t, a, "alice", "tenant-a", "k1", false)
	keep := mustRegister(t, a, "alice", "tenant-a", "k2", true)

	if removed := a.Sweep(arbiterBase.Add(11 * time.Minute)); removed != 1 {
		t.Fatalf("Sweep removed %d, want 1", removed)
	}
	if _, ok := a.Session(normal.SessionID); ok {
		t.Fatalf("idle unprotected session still present")
	}
	if _, ok := a.Session(keep.SessionID); !ok {
		t.Fatalf("protected session removed by sweep")
	}
}

func TestCandidatesOrderedByLastActive(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 5, TenantLimit: 10, TouchInterval: time.Second, IdleTTL: time.Hour})

	first := mustRegister(t, a, "alice", "tenant-a", "k1", false)
	a.SetNow(arbiterBase.Add(time.Minute))
	second := mustRegister(t, a, "alice", "tenant-a", "k2", false)
	a.SetNow(arbiterBase.Add(2 * time.Minute))
	third := mustRegister(t, a, "alice", "tenant-a", "k3", false)
	a.SetNow(arbiterBase.Add(3 * time.Minute))
	if err := a.Touch("alice", first.SessionID); err != nil {
		t.Fatalf("Touch(first) failed: %v", err)
	}

	list, err := a.Candidates("alice")
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("Candidates length = %d, want 3", len(list))
	}
	want := []string{second.SessionID, third.SessionID, first.SessionID}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("Candidates[%d] = %s, want %s (order %v)", i, list[i].ID, id, want)
		}
	}
}

func TestOccupancyCountsProtectedAndRemaining(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 4, TenantLimit: 4, TouchInterval: time.Minute, IdleTTL: time.Hour})

	mustRegister(t, a, "alice", "tenant-a", "k1", true)
	mustRegister(t, a, "bob", "tenant-a", "k1", false)

	usage, err := a.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy failed: %v", err)
	}
	if usage.Total != 2 || usage.Protected != 1 || usage.Remaining != 2 {
		t.Fatalf("usage = %+v, want total=2 protected=1 remaining=2", usage)
	}
}

func TestSnapshotRestoreKeepsQuotasAndProtection(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 5, TenantLimit: 9, TouchInterval: time.Minute, IdleTTL: time.Hour})
	if err := a.SetPolicy("tenant-a", impl.Policy{UserLimit: 2, TenantLimit: 3, IdleTTL: time.Hour}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	session := mustRegister(t, a, "alice", "tenant-a", "k1", true)

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewConcurrentSessionArbiter(impl.ArbiterConfig{UserLimit: 9, TenantLimit: 9, TouchInterval: time.Second, IdleTTL: time.Minute})
	restored.SetNow(arbiterBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	s, ok := restored.Session(session.SessionID)
	if !ok || !s.Protected {
		t.Fatalf("restored session = %+v ok=%v, want protected", s, ok)
	}
	usage, err := restored.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy after restore failed: %v", err)
	}
	if usage.UserLimit != 2 || usage.TenantLimit != 3 {
		t.Fatalf("restored limits = %d/%d, want 2/3", usage.UserLimit, usage.TenantLimit)
	}
	if _, err := restored.Register("bob", "tenant-a", impl.SessionSpec{Client: "web", Key: "k2"}); err != nil {
		t.Fatalf("restore then register failed: %v", err)
	}
	if _, err := restored.Register("carol", "tenant-a", impl.SessionSpec{Client: "web", Key: "k3"}); err != nil {
		t.Fatalf("restore then register third seat failed: %v", err)
	}
	if _, err := restored.Register("dave", "tenant-a", impl.SessionSpec{Client: "web", Key: "k4"}); !errors.Is(err, impl.ErrTenantQuota) {
		t.Fatalf("restored quota error = %v, want ErrTenantQuota", err)
	}
}

func TestConcurrentRegisterRespectsTenantQuota(t *testing.T) {
	a := newArbiter(impl.ArbiterConfig{UserLimit: 1, TenantLimit: 3, TouchInterval: time.Minute, IdleTTL: time.Hour})

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := a.Register(fmt.Sprintf("user-%d", i), "tenant-a", impl.SessionSpec{Client: "web", Key: "k"})
			if err == nil && d.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if allowed != 3 {
		t.Fatalf("concurrent allowed = %d, want 3", allowed)
	}
	usage, err := a.Occupancy("tenant-a")
	if err != nil {
		t.Fatalf("Occupancy failed: %v", err)
	}
	if usage.Total != 3 {
		t.Fatalf("tenant total = %d, want 3", usage.Total)
	}
}
