package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-cloud2-02"
)

func newArbiter() *impl.DisruptionBudgetArbiter {
	return impl.NewDisruptionBudgetArbiter()
}

func mustBudget(t *testing.T, a *impl.DisruptionBudgetArbiter, minAvailable, maxUnavailable int) {
	t.Helper()
	if err := a.SetBudget("shop", "web", minAvailable, maxUnavailable); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}
}

func mustRegister(t *testing.T, a *impl.DisruptionBudgetArbiter, pod string, ready bool) {
	t.Helper()
	if err := a.Register("shop", "web", pod, ready); err != nil {
		t.Fatalf("Register(%s, ready=%v) failed: %v", pod, ready, err)
	}
}

func TestSetBudgetRejectsEmptyBudget(t *testing.T) {
	a := newArbiter()

	if err := a.SetBudget("shop", "web", 0, 0); !errors.Is(err, impl.ErrBudgetEmpty) {
		t.Fatalf("empty budget error = %v, want ErrBudgetEmpty", err)
	}
	if err := a.SetBudget("", "web", 1, 0); !errors.Is(err, impl.ErrNamespaceBlank) {
		t.Fatalf("blank namespace error = %v, want ErrNamespaceBlank", err)
	}
	if err := a.SetBudget("shop", "  ", 1, 0); !errors.Is(err, impl.ErrBudgetNameBlank) {
		t.Fatalf("blank budget name error = %v, want ErrBudgetNameBlank", err)
	}
}

func TestSetBudgetRejectsNegativeValue(t *testing.T) {
	a := newArbiter()

	if err := a.SetBudget("shop", "web", -1, 0); !errors.Is(err, impl.ErrBudgetInvalid) {
		t.Fatalf("negative minAvailable error = %v, want ErrBudgetInvalid", err)
	}
	if err := a.SetBudget("shop", "web", 0, -2); !errors.Is(err, impl.ErrBudgetInvalid) {
		t.Fatalf("negative maxUnavailable error = %v, want ErrBudgetInvalid", err)
	}
}

func TestRegisterRequiresBudget(t *testing.T) {
	a := newArbiter()

	if err := a.Register("shop", "api", "api-1", true); !errors.Is(err, impl.ErrBudgetNotFound) {
		t.Fatalf("register without budget error = %v, want ErrBudgetNotFound", err)
	}
}

func TestRegisterValidatesPodAndLimit(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)

	if err := a.Register("shop", "web", " ", true); !errors.Is(err, impl.ErrPodNameBlank) {
		t.Fatalf("blank pod name error = %v, want ErrPodNameBlank", err)
	}
	mustRegister(t, a, "web-1", true)
	if err := a.Register("shop", "web", "web-1", false); !errors.Is(err, impl.ErrPodExists) {
		t.Fatalf("duplicate pod error = %v, want ErrPodExists", err)
	}

	for i := 2; i <= impl.MaxPodsPerBudget; i++ {
		mustRegister(t, a, fmt.Sprintf("web-%03d", i), true)
	}
	if err := a.Register("shop", "web", "web-overflow", true); !errors.Is(err, impl.ErrPodLimit) {
		t.Fatalf("pod at cap+1 error = %v, want ErrPodLimit", err)
	}
}

func TestSetNodeRequiresKnownPod(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)
	mustRegister(t, a, "web-1", true)

	if err := a.SetNode("shop", "web", "web-9", "node-1"); !errors.Is(err, impl.ErrPodNotFound) {
		t.Fatalf("unknown pod error = %v, want ErrPodNotFound", err)
	}
	if err := a.SetNode("shop", "web", "web-1", " "); !errors.Is(err, impl.ErrNodeBlank) {
		t.Fatalf("blank node error = %v, want ErrNodeBlank", err)
	}
	if err := a.SetNode("shop", "web", "web-1", "node-1"); err != nil {
		t.Fatalf("valid SetNode failed: %v", err)
	}

	pods, err := a.Pods("shop", "web")
	if err != nil {
		t.Fatalf("Pods failed: %v", err)
	}
	if len(pods) != 1 {
		t.Fatalf("pod count = %d, want 1", len(pods))
	}
	if pods[0].Node != "node-1" {
		t.Fatalf("pod node = %q, want node-1", pods[0].Node)
	}
}

func TestEvictRejectsUnknownBudgetAndPod(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)
	mustRegister(t, a, "web-1", true)

	if _, err := a.Evict("shop", "api", "web-1", 10); !errors.Is(err, impl.ErrBudgetNotFound) {
		t.Fatalf("unknown budget error = %v, want ErrBudgetNotFound", err)
	}
	if _, err := a.Evict("shop", "web", "web-9", 10); !errors.Is(err, impl.ErrPodNotFound) {
		t.Fatalf("unknown pod error = %v, want ErrPodNotFound", err)
	}
}

func TestEvictKeepsMinAvailable(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 2, 0)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", true)

	first, err := a.Evict("shop", "web", "web-1", 10)
	if err != nil {
		t.Fatalf("first Evict failed: %v", err)
	}
	if !first.Allowed {
		t.Fatalf("first Evict = %+v, want allowed", first)
	}
	if first.Available != 2 {
		t.Fatalf("available after first Evict = %d, want 2", first.Available)
	}

	second, err := a.Evict("shop", "web", "web-2", 10)
	if !errors.Is(err, impl.ErrBudgetBlocked) {
		t.Fatalf("second Evict error = %v, want ErrBudgetBlocked", err)
	}
	if second.Allowed {
		t.Fatalf("second Evict = %+v, want blocked", second)
	}
	if second.Reason == "" {
		t.Fatalf("blocked decision carries no reason")
	}

	state, err := a.State("shop", "web")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.Available != 2 || state.Disrupted != 1 {
		t.Fatalf("state = %+v, want available 2 and disrupted 1", state)
	}
}

func TestEvictKeepsMaxUnavailable(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 0, 1)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", true)

	if _, err := a.Evict("shop", "web", "web-1", 10); err != nil {
		t.Fatalf("first Evict failed: %v", err)
	}
	if _, err := a.Evict("shop", "web", "web-2", 10); !errors.Is(err, impl.ErrBudgetBlocked) {
		t.Fatalf("second Evict error = %v, want ErrBudgetBlocked", err)
	}

	state, err := a.State("shop", "web")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.Disrupted != 1 {
		t.Fatalf("disrupted = %d, want 1", state.Disrupted)
	}
	if state.Available != 2 {
		t.Fatalf("available = %d, want 2", state.Available)
	}
}

func TestEvictAllowsUnreadyPodWithoutSpendingBudget(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 3, 0)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", true)
	mustRegister(t, a, "web-4", false)

	decision, err := a.Evict("shop", "web", "web-4", 10)
	if err != nil {
		t.Fatalf("Evict for unready pod failed: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("unready eviction = %+v, want allowed", decision)
	}

	state, err := a.State("shop", "web")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.Total != 4 || state.Ready != 3 || state.Available != 3 || state.Disrupted != 1 {
		t.Fatalf("state = %+v, want total 4 ready 3 available 3 disrupted 1", state)
	}
	if _, err := a.Evict("shop", "web", "web-1", 10); !errors.Is(err, impl.ErrBudgetBlocked) {
		t.Fatalf("ready eviction below minAvailable error = %v, want ErrBudgetBlocked", err)
	}
}

func TestWindowRejectsInvertedRange(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)

	if err := a.Window("shop", "web", 100, 100); !errors.Is(err, impl.ErrWindowInvalid) {
		t.Fatalf("zero length window error = %v, want ErrWindowInvalid", err)
	}
	if err := a.Window("shop", "web", 200, 100); !errors.Is(err, impl.ErrWindowInvalid) {
		t.Fatalf("inverted window error = %v, want ErrWindowInvalid", err)
	}
	if err := a.Window("shop", "api", 100, 200); !errors.Is(err, impl.ErrBudgetNotFound) {
		t.Fatalf("window for unknown budget error = %v, want ErrBudgetNotFound", err)
	}
	if err := a.Window("shop", "web", 100, 200); err != nil {
		t.Fatalf("valid Window failed: %v", err)
	}
	if err := a.ClearWindow("shop", "web"); err != nil {
		t.Fatalf("ClearWindow failed: %v", err)
	}
}

func TestWindowBlocksOutsideRange(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", true)
	if err := a.Window("shop", "web", 100, 200); err != nil {
		t.Fatalf("Window failed: %v", err)
	}

	if _, err := a.Evict("shop", "web", "web-1", 99); !errors.Is(err, impl.ErrOutsideWindow) {
		t.Fatalf("eviction before window error = %v, want ErrOutsideWindow", err)
	}
	if _, err := a.Evict("shop", "web", "web-1", 201); !errors.Is(err, impl.ErrOutsideWindow) {
		t.Fatalf("eviction after window error = %v, want ErrOutsideWindow", err)
	}
	decision, err := a.Evict("shop", "web", "web-1", 150)
	if err != nil {
		t.Fatalf("eviction inside window failed: %v", err)
	}
	if !decision.Allowed || decision.At != 150 {
		t.Fatalf("inside window decision = %+v, want allowed at 150", decision)
	}
}

func TestDrainEvictsPodsInNameOrder(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 0, 3)
	mustRegister(t, a, "web-c", true)
	mustRegister(t, a, "web-a", true)
	mustRegister(t, a, "web-b", true)
	for _, pod := range []string{"web-a", "web-b", "web-c"} {
		if err := a.SetNode("shop", "web", pod, "node-1"); err != nil {
			t.Fatalf("SetNode(%s) failed: %v", pod, err)
		}
	}

	decisions, err := a.Drain("node-1", 500)
	if err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if len(decisions) != 3 {
		t.Fatalf("drain decisions = %d, want 3", len(decisions))
	}
	want := []string{"web-a", "web-b", "web-c"}
	for i, decision := range decisions {
		if decision.Pod != want[i] {
			t.Fatalf("drain decision %d pod = %q, want %q", i, decision.Pod, want[i])
		}
		if !decision.Allowed || decision.Reason != impl.ReasonAllowed {
			t.Fatalf("drain decision %d = %+v, want allowed", i, decision)
		}
	}

	state, err := a.State("shop", "web")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.Disrupted != 3 || state.Available != 0 {
		t.Fatalf("state after drain = %+v, want disrupted 3 and available 0", state)
	}
}

func TestDrainRejectsUnknownNode(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)
	mustRegister(t, a, "web-1", true)

	if _, err := a.Drain("node-x", 10); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("unknown node error = %v, want ErrNodeUnknown", err)
	}
}

func TestStateReportsBudgetUsage(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 1, 0)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", false)

	state, err := a.State("shop", "web")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.MinAvailable != 1 || state.MaxUnavailable != 0 {
		t.Fatalf("state budget = %+v, want minAvailable 1 and maxUnavailable 0", state)
	}
	if state.Total != 3 || state.Ready != 2 || state.Available != 2 || state.Disrupted != 0 {
		t.Fatalf("state counters = %+v, want total 3 ready 2 available 2 disrupted 0", state)
	}
	if state.HasWindow {
		t.Fatalf("state reports a window before one is configured")
	}

	if err := a.MarkReady("shop", "web", "web-3", true); err != nil {
		t.Fatalf("MarkReady failed: %v", err)
	}
	if err := a.MarkReady("shop", "web", "web-9", true); !errors.Is(err, impl.ErrPodNotFound) {
		t.Fatalf("MarkReady for unknown pod error = %v, want ErrPodNotFound", err)
	}
	state, err = a.State("shop", "web")
	if err != nil {
		t.Fatalf("State after MarkReady failed: %v", err)
	}
	if state.Ready != 3 || state.Available != 3 {
		t.Fatalf("state after MarkReady = %+v, want ready 3 and available 3", state)
	}

	if err := a.Window("shop", "web", 10, 20); err != nil {
		t.Fatalf("Window failed: %v", err)
	}
	state, err = a.State("shop", "web")
	if err != nil {
		t.Fatalf("State after Window failed: %v", err)
	}
	if !state.HasWindow || state.WindowFrom != 10 || state.WindowTo != 20 {
		t.Fatalf("state window = %+v, want window 10 to 20", state)
	}
	if _, err := a.State("shop", "api"); !errors.Is(err, impl.ErrBudgetNotFound) {
		t.Fatalf("state for unknown budget error = %v, want ErrBudgetNotFound", err)
	}
}

func TestSnapshotRestoreKeepsReservations(t *testing.T) {
	a := newArbiter()
	mustBudget(t, a, 2, 0)
	mustRegister(t, a, "web-1", true)
	mustRegister(t, a, "web-2", true)
	mustRegister(t, a, "web-3", true)
	if _, err := a.Evict("shop", "web", "web-1", 10); err != nil {
		t.Fatalf("Evict failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.State("shop", "web")
	if err != nil {
		t.Fatalf("State after Restore failed: %v", err)
	}
	if state.Total != 3 || state.Available != 2 || state.Disrupted != 1 {
		t.Fatalf("restored state = %+v, want total 3 available 2 disrupted 1", state)
	}
	if _, err := restored.Evict("shop", "web", "web-2", 10); !errors.Is(err, impl.ErrBudgetBlocked) {
		t.Fatalf("eviction after Restore error = %v, want ErrBudgetBlocked", err)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}
