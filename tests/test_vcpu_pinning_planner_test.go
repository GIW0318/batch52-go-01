package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-sys-virt2-02"
)

func mustPolicy(t *testing.T, p *impl.VcpuPinningPlanner, mode string, overcommit float64) {
	t.Helper()
	err := p.SetPolicy(impl.Policy{
		Mode:            mode,
		Overcommit:      overcommit,
		MaxHosts:        4,
		MaxVCPUsPerVM:   16,
		MaxCoresPerHost: 16,
	})
	if err != nil {
		t.Fatalf("SetPolicy(%s, %.1f) failed: %v", mode, overcommit, err)
	}
}

func flatHost(id string, cores int) impl.Host {
	cpus := make([]impl.CPU, 0, cores*2)
	for core := 0; core < cores; core++ {
		cpus = append(cpus,
			impl.CPU{ID: core * 2, Socket: 0, Core: core, Sibling: 0, NUMANode: 0},
			impl.CPU{ID: core*2 + 1, Socket: 0, Core: core, Sibling: 1, NUMANode: 0},
		)
	}
	return impl.Host{ID: id, CPUs: cpus}
}

func mustHost(t *testing.T, p *impl.VcpuPinningPlanner, h impl.Host) {
	t.Helper()
	if err := p.AddHost(h); err != nil {
		t.Fatalf("AddHost(%q) failed: %v", h.ID, err)
	}
}

func mustVM(t *testing.T, p *impl.VcpuPinningPlanner, v impl.VM) {
	t.Helper()
	if err := p.AddVM(v); err != nil {
		t.Fatalf("AddVM(%q) failed: %v", v.ID, err)
	}
}

func mustPlan(t *testing.T, p *impl.VcpuPinningPlanner, vm string) impl.Placement {
	t.Helper()
	placement, err := p.Plan(vm)
	if err != nil {
		t.Fatalf("Plan(%q) failed: %v", vm, err)
	}
	if placement.ID == "" {
		t.Fatalf("Plan(%q) returned an empty placement id", vm)
	}
	return placement
}

func TestAddHostRejectsDuplicateHost(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))

	err := p.AddHost(flatHost("h1", 2))
	if !errors.Is(err, impl.ErrHostExists) {
		t.Fatalf("duplicate AddHost error = %v, want ErrHostExists", err)
	}
}

func TestAddHostRejectsBrokenTopology(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)

	duplicated := impl.Host{ID: "h1", CPUs: []impl.CPU{
		{ID: 0, Socket: 0, Core: 0, Sibling: 0, NUMANode: 0},
		{ID: 0, Socket: 0, Core: 0, Sibling: 1, NUMANode: 0},
	}}
	if err := p.AddHost(duplicated); !errors.Is(err, impl.ErrInvalidTopology) {
		t.Fatalf("AddHost with duplicate cpu id error = %v, want ErrInvalidTopology", err)
	}

	empty := impl.Host{ID: "h2"}
	if err := p.AddHost(empty); !errors.Is(err, impl.ErrInvalidTopology) {
		t.Fatalf("AddHost with no cpus error = %v, want ErrInvalidTopology", err)
	}
}

func TestAddVMRejectsUnknownHost(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))

	err := p.AddVM(impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h9"})
	if !errors.Is(err, impl.ErrHostNotFound) {
		t.Fatalf("AddVM with unknown host error = %v, want ErrHostNotFound", err)
	}
}

func TestAddVMRejectsOverVCPUQuota(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 8))

	err := p.AddVM(impl.VM{ID: "vm-a", VCPUs: 17, NUMANode: 0, Host: "h1"})
	if !errors.Is(err, impl.ErrVCPULimit) {
		t.Fatalf("AddVM with 17 vcpus error = %v, want ErrVCPULimit", err)
	}
}

func TestSetPolicyRejectsUnknownMode(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()

	err := p.SetPolicy(impl.Policy{
		Mode:            "packed",
		Overcommit:      1,
		MaxHosts:        4,
		MaxVCPUsPerVM:   16,
		MaxCoresPerHost: 16,
	})
	if !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("SetPolicy with unknown mode error = %v, want ErrInvalidPolicy", err)
	}
}

func TestPlanRejectsUnknownVM(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))

	_, err := p.Plan("vm-missing")
	if !errors.Is(err, impl.ErrVMNotFound) {
		t.Fatalf("Plan for unknown vm error = %v, want ErrVMNotFound", err)
	}
}

func TestPlanExclusivePinsDistinctCPUs(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	host := flatHost("h1", 4)
	mustHost(t, p, host)
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})

	placement := mustPlan(t, p, "vm-a")
	if placement.VM != "vm-a" || placement.Host != "h1" {
		t.Fatalf("placement = %+v, want vm-a on h1", placement)
	}
	if len(placement.Pins) != 2 {
		t.Fatalf("pin count = %d, want 2", len(placement.Pins))
	}
	known := map[int]bool{}
	for _, cpu := range host.CPUs {
		known[cpu.ID] = true
	}
	seen := map[int]bool{}
	for i, pin := range placement.Pins {
		if pin.VCPU != i {
			t.Fatalf("pin[%d] virtual cpu = %d, want %d", i, pin.VCPU, i)
		}
		if !known[pin.CPU] {
			t.Fatalf("pin[%d] references unknown cpu %d", i, pin.CPU)
		}
		if seen[pin.CPU] {
			t.Fatalf("cpu %d pinned twice in exclusive mode", pin.CPU)
		}
		seen[pin.CPU] = true
	}
}

func TestPlanRejectsWhenExclusiveCapacityExhausted(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})
	mustVM(t, p, impl.VM{ID: "vm-b", VCPUs: 1, NUMANode: 0, Host: "h1"})

	mustPlan(t, p, "vm-a")
	_, err := p.Plan("vm-b")
	if !errors.Is(err, impl.ErrNoCapacity) {
		t.Fatalf("Plan after all cores reserved error = %v, want ErrNoCapacity", err)
	}
}

func TestPlanSharedAllowsOvercommit(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeShared, 4)
	host := flatHost("h1", 2)
	mustHost(t, p, host)
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 8, NUMANode: 0, Host: "h1"})

	placement := mustPlan(t, p, "vm-a")
	if len(placement.Pins) != 8 {
		t.Fatalf("shared pin count = %d, want 8", len(placement.Pins))
	}
	known := map[int]bool{}
	for _, cpu := range host.CPUs {
		known[cpu.ID] = true
	}
	for _, pin := range placement.Pins {
		if !known[pin.CPU] {
			t.Fatalf("shared pin references unknown cpu %d", pin.CPU)
		}
	}
}

func TestPlanSharedRejectsOverLimit(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeShared, 1)
	mustHost(t, p, flatHost("h1", 2))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 5, NUMANode: 0, Host: "h1"})

	_, err := p.Plan("vm-a")
	if !errors.Is(err, impl.ErrOvercommitExceeded) {
		t.Fatalf("Plan with 5 vcpus on 4 threads error = %v, want ErrOvercommitExceeded", err)
	}
}

func TestValidateRejectsForeignCPU(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 4))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})
	placement := mustPlan(t, p, "vm-a")

	if err := p.Validate(placement); err != nil {
		t.Fatalf("Validate(planned placement) failed: %v", err)
	}

	broken := placement
	broken.Pins = append([]impl.Pin(nil), placement.Pins...)
	broken.Pins[0].CPU = 999
	if err := p.Validate(broken); !errors.Is(err, impl.ErrInvalidPlacement) {
		t.Fatalf("Validate(foreign cpu) error = %v, want ErrInvalidPlacement", err)
	}
}

func TestApplyMarksPlacementApplied(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 4))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})
	placement := mustPlan(t, p, "vm-a")

	if err := p.Apply(placement.ID); err != nil {
		t.Fatalf("Apply(%q) failed: %v", placement.ID, err)
	}
	if err := p.Apply(placement.ID); !errors.Is(err, impl.ErrPlacementApplied) {
		t.Fatalf("second Apply error = %v, want ErrPlacementApplied", err)
	}

	report, err := p.Explain("vm-a")
	if err != nil {
		t.Fatalf("Explain(vm-a) failed: %v", err)
	}
	if report.Requested != 2 || report.Host != "h1" {
		t.Fatalf("report = %+v, want 2 requested vcpus on h1", report)
	}
}

func TestReleaseReturnsCapacity(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})
	mustVM(t, p, impl.VM{ID: "vm-b", VCPUs: 1, NUMANode: 0, Host: "h1"})

	placement := mustPlan(t, p, "vm-a")
	if err := p.Apply(placement.ID); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if _, err := p.Plan("vm-b"); !errors.Is(err, impl.ErrNoCapacity) {
		t.Fatalf("Plan(vm-b) before release error = %v, want ErrNoCapacity", err)
	}
	if err := p.Release("vm-a"); err != nil {
		t.Fatalf("Release(vm-a) failed: %v", err)
	}
	if _, err := p.Plan("vm-b"); err != nil {
		t.Fatalf("Plan(vm-b) after release failed: %v", err)
	}
	if err := p.Release("vm-ghost"); !errors.Is(err, impl.ErrVMNotFound) {
		t.Fatalf("Release(unknown vm) error = %v, want ErrVMNotFound", err)
	}
}

func TestMigrateMovesVMToTargetHost(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 4))
	mustHost(t, p, flatHost("h2", 4))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})

	placement := mustPlan(t, p, "vm-a")
	if err := p.Apply(placement.ID); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	migrated, err := p.Migrate("vm-a", "h2")
	if err != nil {
		t.Fatalf("Migrate(vm-a, h2) failed: %v", err)
	}
	if migrated.Host != "h2" {
		t.Fatalf("migrated host = %q, want h2", migrated.Host)
	}
	if len(migrated.Pins) != 2 {
		t.Fatalf("migrated pin count = %d, want 2", len(migrated.Pins))
	}
	report, err := p.Explain("vm-a")
	if err != nil {
		t.Fatalf("Explain after migrate failed: %v", err)
	}
	if report.Host != "h2" {
		t.Fatalf("explain host after migrate = %q, want h2", report.Host)
	}
}

func TestExportImportKeepsAppliedPlacements(t *testing.T) {
	p := impl.NewVcpuPinningPlanner()
	mustPolicy(t, p, impl.ModeExclusive, 1)
	mustHost(t, p, flatHost("h1", 2))
	mustVM(t, p, impl.VM{ID: "vm-a", VCPUs: 2, NUMANode: 0, Host: "h1"})
	mustVM(t, p, impl.VM{ID: "vm-b", VCPUs: 1, NUMANode: 0, Host: "h1"})
	placement := mustPlan(t, p, "vm-a")
	if err := p.Apply(placement.ID); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	data, err := p.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportState returned an empty payload")
	}

	restored := impl.NewVcpuPinningPlanner()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	if _, err := restored.Plan("vm-b"); !errors.Is(err, impl.ErrNoCapacity) {
		t.Fatalf("Plan after import error = %v, want ErrNoCapacity", err)
	}
	if err := restored.Apply(placement.ID); !errors.Is(err, impl.ErrPlacementApplied) {
		t.Fatalf("Apply after import error = %v, want ErrPlacementApplied", err)
	}
}
