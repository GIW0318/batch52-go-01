package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net2-01"
)

var stpNow = time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)

func newStpGuard(t *testing.T) *impl.StpTopologyGuard {
	t.Helper()
	g := impl.NewStpTopologyGuard(impl.GuardConfig{
		SuppressionWindow: 10 * time.Second,
		MaxPathCost:       200000,
		VLANs:             []int{10, 20},
	})
	g.SetNow(stpNow)
	return g
}

func configurePort(t *testing.T, g *impl.StpTopologyGuard, cfg impl.PortConfig) {
	t.Helper()
	if err := g.ConfigurePort(cfg); err != nil {
		t.Fatalf("ConfigurePort(%s vlan %d) failed: %v", cfg.PortID, cfg.VLAN, err)
	}
}

func goodBPDU(portID string, vlan, priority int, root string) impl.BPDU {
	return impl.BPDU{
		PortID:       portID,
		VLAN:         vlan,
		Version:      3,
		BridgeID:     "aabb.ccdd.eeff",
		Priority:     priority,
		PathCost:     100,
		RootBridgeID: root,
		MessageAge:   1,
		ReceivedAt:   stpNow,
	}
}

func TestConfigurePortValidatesIdentifierAndRole(t *testing.T) {
	g := newStpGuard(t)

	if err := g.ConfigurePort(impl.PortConfig{PortID: "  ", VLAN: 10, Role: impl.RoleDesignated}); !errors.Is(err, impl.ErrInvalidPort) {
		t.Fatalf("blank port error = %v, want ErrInvalidPort", err)
	}
	err := g.ConfigurePort(impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.PortRole("backup")})
	if !errors.Is(err, impl.ErrInvalidRole) {
		t.Fatalf("unknown role error = %v, want ErrInvalidRole", err)
	}
}

func TestConfigurePortValidatesVLANAndPriorityRange(t *testing.T) {
	g := newStpGuard(t)

	if err := g.ConfigurePort(impl.PortConfig{PortID: "p1", VLAN: 99, Role: impl.RoleDesignated}); !errors.Is(err, impl.ErrInvalidVLAN) {
		t.Fatalf("foreign vlan error = %v, want ErrInvalidVLAN", err)
	}
	if err := g.ConfigurePort(impl.PortConfig{PortID: "p1", VLAN: 0, Role: impl.RoleDesignated}); !errors.Is(err, impl.ErrInvalidVLAN) {
		t.Fatalf("zero vlan error = %v, want ErrInvalidVLAN", err)
	}
	err := g.ConfigurePort(impl.PortConfig{
		PortID:      "p1",
		VLAN:        10,
		Role:        impl.RoleDesignated,
		MinPriority: 8192,
		MaxPriority: 4096,
	})
	if !errors.Is(err, impl.ErrInvalidPriorityRange) {
		t.Fatalf("inverted priority range error = %v, want ErrInvalidPriorityRange", err)
	}
}

func TestIngestRejectsUnsupportedVersion(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})

	b := goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa")
	b.Version = 1
	if _, err := g.Ingest(b, stpNow); !errors.Is(err, impl.ErrUnsupportedVersion) {
		t.Fatalf("version 1 error = %v, want ErrUnsupportedVersion", err)
	}
}

func TestIngestRejectsMalformedPriority(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})

	if _, err := g.Ingest(goodBPDU("p1", 10, 5000, "8000.aaaa.aaaa"), stpNow); !errors.Is(err, impl.ErrMalformedPriority) {
		t.Fatalf("priority 5000 error = %v, want ErrMalformedPriority", err)
	}
	if _, err := g.Ingest(goodBPDU("p1", 10, 65536, "8000.aaaa.aaaa"), stpNow); !errors.Is(err, impl.ErrMalformedPriority) {
		t.Fatalf("priority 65536 error = %v, want ErrMalformedPriority", err)
	}
}

func TestIngestRejectsUnknownPort(t *testing.T) {
	g := newStpGuard(t)

	if _, err := g.Ingest(goodBPDU("p9", 10, 4096, "8000.aaaa.aaaa"), stpNow); !errors.Is(err, impl.ErrUnknownPort) {
		t.Fatalf("unconfigured port error = %v, want ErrUnknownPort", err)
	}
}

func TestIngestOnFilteredPortDropsWithoutError(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleAlternate, FilterBPDU: true})

	v, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow)
	if err != nil {
		t.Fatalf("filtered port ingest error = %v, want nil", err)
	}
	if v.State != impl.StateBlocking || v.Reason != "filtered" {
		t.Fatalf("filtered verdict = %+v, want blocking with reason filtered", v)
	}
}

func TestIngestRejectsExcessivePathCost(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})

	b := goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa")
	b.PathCost = 200001
	if _, err := g.Ingest(b, stpNow); !errors.Is(err, impl.ErrPathCostTooLarge) {
		t.Fatalf("oversized path cost error = %v, want ErrPathCostTooLarge", err)
	}
}

func TestIngestAdoptsBetterRootAndReportsRole(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})

	v, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow)
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if v.State != impl.StateForwarding || v.Root != "8000.aaaa.aaaa" || v.PortID != "p1" {
		t.Fatalf("verdict = %+v, want forwarding on the advertised root", v)
	}

	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Role != impl.RoleDesignated || st.State != impl.StateForwarding {
		t.Fatalf("status role/state = %s/%s, want designated/forwarding", st.Role, st.State)
	}
	if st.RootBridge != "8000.aaaa.aaaa" || st.RootGen != 1 {
		t.Fatalf("status root = %s gen %d, want 8000.aaaa.aaaa gen 1", st.RootBridge, st.RootGen)
	}
}

func TestRootGuardPortEntersInconsistentState(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated, RootGuard: true})

	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("baseline Ingest failed: %v", err)
	}

	v, err := g.Ingest(goodBPDU("p1", 10, 0, "0000.bbbb.bbbb"), stpNow.Add(time.Second))
	if !errors.Is(err, impl.ErrRootGuardViolation) {
		t.Fatalf("superior announce error = %v, want ErrRootGuardViolation", err)
	}
	if v.State != impl.StateInconsistent {
		t.Fatalf("verdict state = %s, want inconsistent", v.State)
	}

	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.RootBridge != "8000.aaaa.aaaa" || st.RootGen != 1 {
		t.Fatalf("root moved to %s gen %d, root guard must keep the old root", st.RootBridge, st.RootGen)
	}
}

func TestTopologyChangeSuppressedWithinWindow(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}

	first, err := g.TopologyChange("p1", 10, stpNow)
	if err != nil {
		t.Fatalf("first TopologyChange failed: %v", err)
	}
	if first.Count != 1 || first.Gen != 1 {
		t.Fatalf("first change = %+v, want count 1 gen 1", first)
	}

	second, err := g.TopologyChange("p1", 10, stpNow.Add(2*time.Second))
	if err != nil {
		t.Fatalf("suppressed TopologyChange failed: %v", err)
	}
	if second.Count != 2 || second.Gen != 1 {
		t.Fatalf("suppressed change = %+v, want count 2 gen 1", second)
	}
	if got := g.ChangeCount("p1", 10); got != 2 {
		t.Fatalf("ChangeCount = %d, want 2", got)
	}

	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateBlocking || st.ChangeGen != 1 {
		t.Fatalf("status state/gen = %s/%d, want blocking/1", st.State, st.ChangeGen)
	}
}

func TestTopologyChangeAfterWindowFlipsStateAndGeneration(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if _, err := g.TopologyChange("p1", 10, stpNow); err != nil {
		t.Fatalf("first TopologyChange failed: %v", err)
	}

	record, err := g.TopologyChange("p1", 10, stpNow.Add(11*time.Second))
	if err != nil {
		t.Fatalf("second TopologyChange failed: %v", err)
	}
	if record.Count != 2 || record.Gen != 2 {
		t.Fatalf("change after window = %+v, want count 2 gen 2", record)
	}

	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateForwarding || st.ChangeGen != 2 {
		t.Fatalf("status state/gen = %s/%d, want forwarding/2", st.State, st.ChangeGen)
	}
}

func TestStatusReportsRootAndRemainingSuppression(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if _, err := g.TopologyChange("p1", 10, stpNow); err != nil {
		t.Fatalf("TopologyChange failed: %v", err)
	}

	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.RootBridge != "8000.aaaa.aaaa" || st.RemainingMs != 10000 {
		t.Fatalf("status root/remaining = %s/%d, want 8000.aaaa.aaaa/10000", st.RootBridge, st.RemainingMs)
	}

	g.SetNow(stpNow.Add(4 * time.Second))
	st, err = g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status after clock move failed: %v", err)
	}
	if st.RemainingMs != 6000 {
		t.Fatalf("remaining after 4s = %d, want 6000", st.RemainingMs)
	}

	remaining, err := g.SuppressionRemaining("p1", 10, stpNow.Add(4*time.Second))
	if err != nil {
		t.Fatalf("SuppressionRemaining failed: %v", err)
	}
	if remaining != 6000 {
		t.Fatalf("SuppressionRemaining = %d, want 6000", remaining)
	}
}

func TestAllStatusIsDeterministicallyOrdered(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p3", VLAN: 20, Role: impl.RoleAlternate})
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	configurePort(t, g, impl.PortConfig{PortID: "p2", VLAN: 10, Role: impl.RoleDesignated})

	all := g.AllStatus()
	if len(all) != 3 {
		t.Fatalf("AllStatus length = %d, want 3", len(all))
	}
	wantPorts := []string{"p1", "p2", "p3"}
	wantVLANs := []int{10, 10, 20}
	for i := range all {
		if all[i].PortID != wantPorts[i] || all[i].VLAN != wantVLANs[i] {
			t.Fatalf("AllStatus[%d] = %s/%d, want %s/%d", i, all[i].PortID, all[i].VLAN, wantPorts[i], wantVLANs[i])
		}
		if all[i].State != impl.StateBlocking {
			t.Fatalf("fresh port %s state = %s, want blocking", all[i].PortID, all[i].State)
		}
	}
}

func TestSnapshotRestorePreservesRootGeneration(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("first Ingest failed: %v", err)
	}
	if _, err := g.Ingest(goodBPDU("p1", 10, 0, "0000.cccc.cccc"), stpNow.Add(time.Second)); err != nil {
		t.Fatalf("second Ingest failed: %v", err)
	}
	if _, err := g.TopologyChange("p1", 10, stpNow.Add(2*time.Second)); err != nil {
		t.Fatalf("TopologyChange failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewStpTopologyGuard(impl.GuardConfig{
		SuppressionWindow: 10 * time.Second,
		MaxPathCost:       200000,
		VLANs:             []int{10, 20},
	})
	restored.SetNow(stpNow.Add(4 * time.Second))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	st, err := restored.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status after Restore failed: %v", err)
	}
	if st.RootBridge != "0000.cccc.cccc" || st.RootGen != 2 || st.ChangeGen != 1 {
		t.Fatalf("restored status = root %s rootGen %d changeGen %d, want 0000.cccc.cccc/2/1", st.RootBridge, st.RootGen, st.ChangeGen)
	}
	if got := restored.ChangeCount("p1", 10); got != 1 {
		t.Fatalf("restored ChangeCount = %d, want 1", got)
	}
	remaining, err := restored.SuppressionRemaining("p1", 10, stpNow.Add(4*time.Second))
	if err != nil {
		t.Fatalf("SuppressionRemaining after Restore failed: %v", err)
	}
	if remaining != 8000 {
		t.Fatalf("restored remaining = %d, want 8000", remaining)
	}
}

func TestConcurrentTopologyChangeKeepsSingleState(t *testing.T) {
	g := newStpGuard(t)
	configurePort(t, g, impl.PortConfig{PortID: "p1", VLAN: 10, Role: impl.RoleDesignated})
	if _, err := g.Ingest(goodBPDU("p1", 10, 4096, "8000.aaaa.aaaa"), stpNow); err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	gens := make(chan int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			record, err := g.TopologyChange("p1", 10, stpNow)
			if err != nil {
				errs <- err
				return
			}
			gens <- record.Gen
		}()
	}
	wg.Wait()
	close(errs)
	close(gens)

	for err := range errs {
		t.Fatalf("concurrent TopologyChange error = %v", err)
	}
	for gen := range gens {
		if gen != 1 {
			t.Fatalf("concurrent change gen = %d, want 1 inside the window", gen)
		}
	}
	if got := g.ChangeCount("p1", 10); got != workers {
		t.Fatalf("ChangeCount = %d, want %d", got, workers)
	}
	st, err := g.Status("p1", 10)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.State != impl.StateBlocking || st.ChangeGen != 1 {
		t.Fatalf("concurrent state/gen = %s/%d, want blocking/1", st.State, st.ChangeGen)
	}
}
