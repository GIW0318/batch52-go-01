package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-net-01"
)

const (
	eapPort    = "eth0/1"
	eapTenant  = "corp"
	eapAnonID  = "anon@corp.example"
	eapPeerOne = "peer-1"
)

func eapPolicy() impl.MethodPolicy {
	return impl.MethodPolicy{
		Tenant:  eapTenant,
		Methods: []string{impl.MethodPEAP, impl.MethodTTLS, impl.MethodMD5},
		Tunnel:  []string{impl.MethodTTLS},
	}
}

func eapPortConfig() impl.PortConfig {
	return impl.PortConfig{
		Port:             eapPort,
		Tenant:           eapTenant,
		Allowed:          []string{impl.MethodMD5, impl.MethodPEAP, impl.MethodTTLS},
		AnonymousID:      eapAnonID,
		MaxFragmentBytes: 100,
		MaxFragments:     4,
	}
}

func eapFixture(t *testing.T) *impl.EapMethodArbiter {
	t.Helper()
	a := impl.NewEapMethodArbiter()
	if err := a.SetPolicy(eapTenant, eapPolicy()); err != nil {
		t.Fatalf("SetPolicy(%s) failed: %v", eapTenant, err)
	}
	return a
}

func eapOpen(t *testing.T, a *impl.EapMethodArbiter) impl.Session {
	t.Helper()
	s, err := a.Begin(eapPeerOne, eapPortConfig())
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	return s
}

func eapNegotiated(t *testing.T, a *impl.EapMethodArbiter, methods []string) impl.Session {
	t.Helper()
	s := eapOpen(t, a)
	if _, err := a.Offer(s.ID, methods); err != nil {
		t.Fatalf("Offer(%v) failed: %v", methods, err)
	}
	return s
}

func TestBeginRejectsBlankPeerOrEmptyAllowList(t *testing.T) {
	a := eapFixture(t)

	if _, err := a.Begin("   ", eapPortConfig()); !errors.Is(err, impl.ErrInvalidPort) {
		t.Fatalf("blank peer error = %v, want ErrInvalidPort", err)
	}

	noAllowed := eapPortConfig()
	noAllowed.Allowed = nil
	if _, err := a.Begin(eapPeerOne, noAllowed); !errors.Is(err, impl.ErrInvalidPort) {
		t.Fatalf("empty allow list error = %v, want ErrInvalidPort", err)
	}

	noAnon := eapPortConfig()
	noAnon.AnonymousID = ""
	if _, err := a.Begin(eapPeerOne, noAnon); !errors.Is(err, impl.ErrInvalidPort) {
		t.Fatalf("blank anonymous identity error = %v, want ErrInvalidPort", err)
	}
}

func TestBeginRequiresTenantPolicy(t *testing.T) {
	a := impl.NewEapMethodArbiter()
	cfg := eapPortConfig()
	cfg.Tenant = "unknown-tenant"

	if _, err := a.Begin(eapPeerOne, cfg); !errors.Is(err, impl.ErrPolicyMissing) {
		t.Fatalf("Begin without policy error = %v, want ErrPolicyMissing", err)
	}
}

func TestBeginAssignsDistinctSessionsPerPort(t *testing.T) {
	a := eapFixture(t)

	first, err := a.Begin(eapPeerOne, eapPortConfig())
	if err != nil {
		t.Fatalf("first Begin failed: %v", err)
	}
	secondCfg := eapPortConfig()
	secondCfg.Port = "eth0/2"
	second, err := a.Begin("peer-2", secondCfg)
	if err != nil {
		t.Fatalf("second Begin failed: %v", err)
	}

	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("session ids first=%q second=%q, want distinct non-empty ids", first.ID, second.ID)
	}
	if first.Stage != impl.StageNegotiate || second.Stage != impl.StageNegotiate {
		t.Fatalf("stages first=%q second=%q, want %q", first.Stage, second.Stage, impl.StageNegotiate)
	}
	if first.AnonymousID != eapAnonID || first.Tenant != eapTenant || first.Peer != eapPeerOne {
		t.Fatalf("first session = %+v, want registered identity and tenant", first)
	}
	if first.Port != eapPort || second.Port != "eth0/2" {
		t.Fatalf("ports first=%q second=%q", first.Port, second.Port)
	}
}

func TestOfferFiltersAndKeepsPolicyOrder(t *testing.T) {
	a := eapFixture(t)
	s := eapOpen(t, a)

	got, err := a.Offer(s.ID, []string{impl.MethodMD5, impl.MethodPEAP, impl.MethodTTLS})
	if err != nil {
		t.Fatalf("Offer failed: %v", err)
	}
	want := []string{impl.MethodPEAP, impl.MethodTTLS, impl.MethodMD5}
	if len(got) != len(want) {
		t.Fatalf("Offer returned %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Offer[%d] = %q, want %q (full %v)", i, got[i], want[i], got)
		}
	}

	if _, err := a.Offer(s.ID, []string{"eap-mschapv2"}); !errors.Is(err, impl.ErrMethodRejected) {
		t.Fatalf("Offer of unsupported method error = %v, want ErrMethodRejected", err)
	}
}

func TestSelectRejectsMethodOutsideOffered(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP, impl.MethodMD5})

	if _, err := a.Select(s.ID, impl.MethodTTLS); !errors.Is(err, impl.ErrMethodRejected) {
		t.Fatalf("Select of unoffered method error = %v, want ErrMethodRejected", err)
	}
	if _, err := a.Select(s.ID, "eap-gtc"); !errors.Is(err, impl.ErrMethodRejected) {
		t.Fatalf("Select of unknown method error = %v, want ErrMethodRejected", err)
	}
}

func TestSelectRejectsStrengthUpgrade(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP, impl.MethodTTLS, impl.MethodMD5})

	step, err := a.Select(s.ID, impl.MethodMD5)
	if err != nil {
		t.Fatalf("Select(md5) failed: %v", err)
	}
	if step.Method != impl.MethodMD5 || step.Stage != impl.StageFragment {
		t.Fatalf("step = %+v, want md5 at fragment stage", step)
	}

	if _, err := a.Select(s.ID, impl.MethodTTLS); !errors.Is(err, impl.ErrUpgradeRejected) {
		t.Fatalf("Select(ttls) after md5 error = %v, want ErrUpgradeRejected", err)
	}
	if _, err := a.Select(s.ID, impl.MethodPEAP); !errors.Is(err, impl.ErrUpgradeRejected) {
		t.Fatalf("Select(peap) after md5 error = %v, want ErrUpgradeRejected", err)
	}
}

func TestConcurrentSelectAdvancesOnce(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP})

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	duplicates := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.Select(s.ID, impl.MethodPEAP)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrDuplicateMethod):
				duplicates++
			}
		}()
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent Select winners = %d, want exactly 1", winners)
	}
	if duplicates != workers-1 {
		t.Fatalf("duplicate rejections = %d, want %d", duplicates, workers-1)
	}
}

func TestAbortClosesSessionAndBlocksProgress(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP})

	if err := a.Abort(s.ID, "operator-reset"); err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if err := a.Abort(s.ID, "operator-reset"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("second Abort error = %v, want ErrSessionClosed", err)
	}
	if _, err := a.Select(s.ID, impl.MethodPEAP); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("Select after Abort error = %v, want ErrSessionClosed", err)
	}
	if _, err := a.Fragment(s.ID, []byte("x")); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("Fragment after Abort error = %v, want ErrSessionClosed", err)
	}
	if _, ok := a.Active(s.ID); ok {
		t.Fatalf("aborted session still reports Active")
	}
}

func TestBindIdentityRequiresRegisteredOuter(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodTTLS})

	if err := a.BindIdentity(s.ID, "anon@other.example", "alice@corp.example"); !errors.Is(err, impl.ErrIdentityUnbound) {
		t.Fatalf("foreign outer identity error = %v, want ErrIdentityUnbound", err)
	}
	if err := a.BindIdentity(s.ID, eapAnonID, "   "); !errors.Is(err, impl.ErrIdentityUnbound) {
		t.Fatalf("blank inner identity error = %v, want ErrIdentityUnbound", err)
	}
	if err := a.BindIdentity(s.ID, eapAnonID, eapAnonID); !errors.Is(err, impl.ErrIdentityUnbound) {
		t.Fatalf("inner equal to outer error = %v, want ErrIdentityUnbound", err)
	}
}

func TestFragmentAccumulatesBudget(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodTTLS})
	if _, err := a.Select(s.ID, impl.MethodTTLS); err != nil {
		t.Fatalf("Select(ttls) failed: %v", err)
	}

	cases := []struct {
		size      int
		wantBytes int
		wantParts int
		wantLeft  int
	}{
		{4, 4, 1, 96},
		{6, 10, 2, 90},
		{10, 20, 3, 80},
	}
	for _, tc := range cases {
		step, err := a.Fragment(s.ID, make([]byte, tc.size))
		if err != nil {
			t.Fatalf("Fragment(%d) failed: %v", tc.size, err)
		}
		if step.Bytes != tc.wantBytes || step.Parts != tc.wantParts || step.Remaining != tc.wantLeft {
			t.Fatalf("Fragment(%d) step = %+v, want bytes=%d parts=%d remaining=%d",
				tc.size, step, tc.wantBytes, tc.wantParts, tc.wantLeft)
		}
		if step.Stage != impl.StageFragment || step.Method != impl.MethodTTLS {
			t.Fatalf("Fragment(%d) stage/method = %q/%q", tc.size, step.Stage, step.Method)
		}
	}
}

func TestFragmentRejectsEmptyPart(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP})
	if _, err := a.Select(s.ID, impl.MethodPEAP); err != nil {
		t.Fatalf("Select(peap) failed: %v", err)
	}

	if _, err := a.Fragment(s.ID, nil); !errors.Is(err, impl.ErrFragmentEmpty) {
		t.Fatalf("nil fragment error = %v, want ErrFragmentEmpty", err)
	}
	if _, err := a.Fragment(s.ID, []byte{}); !errors.Is(err, impl.ErrFragmentEmpty) {
		t.Fatalf("zero length fragment error = %v, want ErrFragmentEmpty", err)
	}
}

func TestFragmentRejectsBudgetOverflow(t *testing.T) {
	a := eapFixture(t)

	byteLimited := eapPortConfig()
	byteLimited.Port = "eth0/3"
	byteLimited.MaxFragmentBytes = 10
	s1, err := a.Begin("peer-bytes", byteLimited)
	if err != nil {
		t.Fatalf("Begin(byte limited) failed: %v", err)
	}
	if _, err := a.Offer(s1.ID, []string{impl.MethodPEAP}); err != nil {
		t.Fatalf("Offer failed: %v", err)
	}
	if _, err := a.Select(s1.ID, impl.MethodPEAP); err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if _, err := a.Fragment(s1.ID, make([]byte, 11)); !errors.Is(err, impl.ErrFragmentBudget) {
		t.Fatalf("oversized fragment error = %v, want ErrFragmentBudget", err)
	}

	countLimited := eapPortConfig()
	countLimited.Port = "eth0/4"
	countLimited.MaxFragments = 2
	s2, err := a.Begin("peer-count", countLimited)
	if err != nil {
		t.Fatalf("Begin(count limited) failed: %v", err)
	}
	if _, err := a.Offer(s2.ID, []string{impl.MethodPEAP}); err != nil {
		t.Fatalf("Offer failed: %v", err)
	}
	if _, err := a.Select(s2.ID, impl.MethodPEAP); err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if _, err := a.Fragment(s2.ID, make([]byte, 1)); err != nil {
		t.Fatalf("first fragment failed: %v", err)
	}
	if _, err := a.Fragment(s2.ID, make([]byte, 1)); err != nil {
		t.Fatalf("second fragment failed: %v", err)
	}
	if _, err := a.Fragment(s2.ID, make([]byte, 1)); !errors.Is(err, impl.ErrFragmentBudget) {
		t.Fatalf("third fragment error = %v, want ErrFragmentBudget", err)
	}
}

func TestFinishRequiresSelectedMethod(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodPEAP})

	if _, err := a.Finish(s.ID, impl.Result{Method: impl.MethodPEAP, Success: true}); !errors.Is(err, impl.ErrMethodNotSelected) {
		t.Fatalf("Finish before Select error = %v, want ErrMethodNotSelected", err)
	}
	if _, err := a.Finish("session-missing", impl.Result{Method: impl.MethodPEAP, Success: true}); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("Finish on unknown session error = %v, want ErrUnknownSession", err)
	}
}

func TestFinishTunnelRequiresIdentityBinding(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodTTLS, impl.MethodMD5})
	if _, err := a.Select(s.ID, impl.MethodTTLS); err != nil {
		t.Fatalf("Select(ttls) failed: %v", err)
	}

	if _, err := a.Finish(s.ID, impl.Result{Method: impl.MethodTTLS, Success: true}); !errors.Is(err, impl.ErrIdentityUnbound) {
		t.Fatalf("tunnel Finish without binding error = %v, want ErrIdentityUnbound", err)
	}
	if err := a.BindIdentity(s.ID, eapAnonID, "alice@corp.example"); err != nil {
		t.Fatalf("BindIdentity failed: %v", err)
	}
	active, ok := a.Active(s.ID)
	if !ok || !active.Bound || active.AnonymousID != eapAnonID {
		t.Fatalf("active session = %+v ok=%v, want bound with registered outer identity", active, ok)
	}
	verdict, err := a.Finish(s.ID, impl.Result{Method: impl.MethodTTLS, Success: true})
	if err != nil {
		t.Fatalf("tunnel Finish failed: %v", err)
	}
	if !verdict.Allowed || verdict.Method != impl.MethodTTLS || verdict.Reason != impl.ReasonAuthenticated {
		t.Fatalf("verdict = %+v, want allowed ttls", verdict)
	}

	plain := eapNegotiated(t, a, []string{impl.MethodMD5})
	if _, err := a.Select(plain.ID, impl.MethodMD5); err != nil {
		t.Fatalf("Select(md5) failed: %v", err)
	}
	failed, err := a.Finish(plain.ID, impl.Result{Method: impl.MethodMD5, Success: false})
	if err != nil {
		t.Fatalf("failed Finish returned error: %v", err)
	}
	if failed.Allowed || failed.Reason != impl.ReasonAuthFailed {
		t.Fatalf("failed verdict = %+v, want denied with %q", failed, impl.ReasonAuthFailed)
	}
}

func TestSnapshotRestorePreservesSelectionAndBudget(t *testing.T) {
	a := eapFixture(t)
	s := eapNegotiated(t, a, []string{impl.MethodTTLS, impl.MethodMD5})
	if _, err := a.Select(s.ID, impl.MethodTTLS); err != nil {
		t.Fatalf("Select(ttls) failed: %v", err)
	}
	step, err := a.Fragment(s.ID, make([]byte, 8))
	if err != nil {
		t.Fatalf("Fragment(8) failed: %v", err)
	}
	if step.Bytes != 8 || step.Remaining != 92 {
		t.Fatalf("pre-snapshot step = %+v, want bytes=8 remaining=92", step)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewEapMethodArbiter()
	if err := restored.SetPolicy(eapTenant, eapPolicy()); err != nil {
		t.Fatalf("SetPolicy on restored arbiter failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	step, err = restored.Fragment(s.ID, make([]byte, 8))
	if err != nil {
		t.Fatalf("Fragment after Restore failed: %v", err)
	}
	if step.Bytes != 16 || step.Parts != 2 || step.Remaining != 84 || step.Method != impl.MethodTTLS {
		t.Fatalf("restored step = %+v, want bytes=16 parts=2 remaining=84 method=ttls", step)
	}

	if _, err := restored.Select(s.ID, impl.MethodMD5); err != nil {
		t.Fatalf("downgrade Select after Restore failed: %v", err)
	}
	if _, err := restored.Select(s.ID, impl.MethodTTLS); !errors.Is(err, impl.ErrUpgradeRejected) {
		t.Fatalf("upgrade Select after Restore error = %v, want ErrUpgradeRejected", err)
	}
}
