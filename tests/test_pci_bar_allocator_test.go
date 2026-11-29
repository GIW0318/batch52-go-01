package task

import (
	"errors"
	"slices"
	"sync"
	"testing"

	impl "gsb/batch52-go-sys-virt-04"
)

func allocatorConfig() impl.Config {
	return impl.Config{MaxWindows: 8, MaxBarsPerDevice: 4, MaxAddress: 1 << 40}
}

func device(id, bus, bridge string, bars ...impl.Bar) impl.Device {
	return impl.Device{ID: id, Bus: bus, Bridge: bridge, Bars: bars}
}

func setWindow(t *testing.T, a *impl.PciBarAllocator, bus, kind string, start, size uint64) {
	t.Helper()
	if err := a.SetWindow(bus, kind, start, size); err != nil {
		t.Fatalf("SetWindow(%s, %s, %#x, %#x) failed: %v", bus, kind, start, size, err)
	}
}

func attach(t *testing.T, a *impl.PciBarAllocator, bus string, dev impl.Device) impl.Assignment {
	t.Helper()
	got, err := a.Attach(bus, dev)
	if err != nil {
		t.Fatalf("Attach(%s, %s) failed: %v", bus, dev.ID, err)
	}
	return got
}

func TestSetWindowStoresWindowsInOrder(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "b1", impl.Window64, 0x100000000, 0x10000)
	setWindow(t, a, "b1", impl.Window32, 0x2000, 0x10000)

	windows := a.Windows("b1")
	if len(windows) != 2 {
		t.Fatalf("Windows(b1) returned %d windows, want 2", len(windows))
	}
	if windows[0].Kind != impl.Window32 || windows[0].Start != 0x2000 || windows[0].Size != 0x10000 {
		t.Fatalf("first window = %+v, want mem32 at 0x2000 size 0x10000", windows[0])
	}
	if windows[1].Kind != impl.Window64 || windows[1].Start != 0x100000000 {
		t.Fatalf("second window = %+v, want mem64 at 0x100000000", windows[1])
	}
	if got := a.Windows("missing"); len(got) != 0 {
		t.Fatalf("Windows(missing) = %+v, want empty", got)
	}
	st := a.Stats()
	if st.Buses != 1 || st.Windows != 2 {
		t.Fatalf("Stats() = %+v, want 1 bus and 2 windows", st)
	}
}

func TestSetWindowValidatesGeometry(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())

	if err := a.SetWindow("b", "io", 0x1000, 0x1000); !errors.Is(err, impl.ErrBadWindowKind) {
		t.Fatalf("bad kind error = %v, want ErrBadWindowKind", err)
	}
	for _, tc := range []struct {
		start uint64
		size  uint64
	}{
		{0x1000, 0x1800},
		{0x1800, 0x1000},
		{0x1000, 0},
	} {
		if err := a.SetWindow("b", impl.Window32, tc.start, tc.size); !errors.Is(err, impl.ErrBadWindow) {
			t.Fatalf("SetWindow(start %#x, size %#x) error = %v, want ErrBadWindow", tc.start, tc.size, err)
		}
	}
	small := impl.NewPciBarAllocator(impl.Config{MaxWindows: 4, MaxBarsPerDevice: 4, MaxAddress: 0x8000})
	if err := small.SetWindow("b", impl.Window32, 0x8000, 0x1000); !errors.Is(err, impl.ErrBadWindow) {
		t.Fatalf("address cap error = %v, want ErrBadWindow", err)
	}
}

func TestSetWindowRejectsDuplicateAndOverlap(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "b", impl.Window32, 0x1000, 0x4000)

	if err := a.SetWindow("b", impl.Window32, 0x1000, 0x4000); !errors.Is(err, impl.ErrWindowExists) {
		t.Fatalf("duplicate window error = %v, want ErrWindowExists", err)
	}
	if err := a.SetWindow("b", impl.Window32Pref, 0x3000, 0x4000); !errors.Is(err, impl.ErrWindowOverlap) {
		t.Fatalf("overlapping window error = %v, want ErrWindowOverlap", err)
	}
	setWindow(t, a, "b", impl.Window64, 0x100000000, 0x10000)
	setWindow(t, a, "b", impl.Window32Pref, 0x10000, 0x4000)
	if got := a.Stats().Windows; got != 3 {
		t.Fatalf("Stats().Windows = %d, want 3", got)
	}
}

func TestAddDeviceValidatesDefinition(t *testing.T) {
	a := impl.NewPciBarAllocator(impl.Config{MaxWindows: 8, MaxBarsPerDevice: 3, MaxAddress: 1 << 40})

	invalid := []impl.Device{
		{ID: "", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 0x1000, Width: 32}}},
		{ID: "d", Bus: "", Bars: []impl.Bar{{Index: 0, Size: 0x1000, Width: 32}}},
		{ID: "d", Bus: "b", Bars: nil},
		{ID: "d", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 0x1800, Width: 32}}},
		{ID: "d", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 0x1000, Width: 128}}},
		{ID: "d", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 0x1000, Width: 32}, {Index: 0, Size: 0x1000, Width: 32}}},
		{ID: "d", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 0x1000, Width: 32}, {Index: 1, Size: 0x1000, Width: 32}, {Index: 2, Size: 0x1000, Width: 32}, {Index: 3, Size: 0x1000, Width: 32}}},
		{ID: "d", Bus: "b", Bars: []impl.Bar{{Index: 0, Size: 1 << 33, Width: 32}}},
	}
	wantErrs := []error{
		impl.ErrBadDevice,
		impl.ErrBadDevice,
		impl.ErrNoBars,
		impl.ErrBadBar,
		impl.ErrBadBar,
		impl.ErrBadBar,
		impl.ErrTooManyBars,
		impl.ErrBadBar,
	}
	for i, dev := range invalid {
		if err := a.AddDevice(dev); !errors.Is(err, wantErrs[i]) {
			t.Fatalf("AddDevice(invalid %d) error = %v, want %v", i, err, wantErrs[i])
		}
	}
	if err := a.AddDevice(device("ok", "b", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})); err != nil {
		t.Fatalf("AddDevice(ok) failed: %v", err)
	}
	if got := a.Stats().Devices; got != 1 {
		t.Fatalf("Stats().Devices = %d, want 1", got)
	}
}

func TestAddDeviceRejectsDuplicateAndRemove(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	dev := device("d1", "b", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})

	if err := a.AddDevice(dev); err != nil {
		t.Fatalf("AddDevice(d1) failed: %v", err)
	}
	if err := a.AddDevice(dev); !errors.Is(err, impl.ErrDeviceExists) {
		t.Fatalf("duplicate AddDevice error = %v, want ErrDeviceExists", err)
	}
	if err := a.RemoveDevice("missing"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("RemoveDevice(missing) error = %v, want ErrDeviceNotFound", err)
	}
	if err := a.RemoveDevice("d1"); err != nil {
		t.Fatalf("RemoveDevice(d1) failed: %v", err)
	}
	if got := a.Stats().Devices; got != 0 {
		t.Fatalf("Stats().Devices after removal = %d, want 0", got)
	}
}

func TestAttachWithoutWindowLeavesNoDevice(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	dev := device("d1", "nowhere", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})

	if _, err := a.Attach("nowhere", dev); !errors.Is(err, impl.ErrNoWindow) {
		t.Fatalf("Attach without window error = %v, want ErrNoWindow", err)
	}
	if got := a.Stats().Devices; got != 0 {
		t.Fatalf("Stats().Devices after failed Attach = %d, want 0", got)
	}
	if err := a.RemoveDevice("d1"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("failed Attach left d1 registered: %v", err)
	}
}

func TestAttachUsesDeterministicFirstFit(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x2000, 0x10000)
	dev := device("d1", "bus32", "br0",
		impl.Bar{Index: 0, Size: 0x1000, Width: 32},
		impl.Bar{Index: 1, Size: 0x2000, Width: 32},
		impl.Bar{Index: 2, Size: 0x400, Width: 32},
	)

	got := attach(t, a, "bus32", dev)
	if got.DeviceID != "d1" || got.Bus != "bus32" {
		t.Fatalf("assignment identity = %+v, want d1 on bus32", got)
	}
	want := []impl.BarPlacement{
		{Index: 0, Address: 0x2000, Size: 0x1000, Kind: impl.Window32},
		{Index: 1, Address: 0x3000, Size: 0x2000, Kind: impl.Window32},
		{Index: 2, Address: 0x5000, Size: 0x400, Kind: impl.Window32},
	}
	if !slices.Equal(got.Bars, want) {
		t.Fatalf("assignment bars = %+v, want %+v", got.Bars, want)
	}
	st := a.Stats()
	if st.Devices != 1 || st.Allocated != 1 {
		t.Fatalf("Stats() = %+v, want 1 device and 1 allocation", st)
	}
}

func TestAllocateReleaseAndReallocate(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x10000)
	attach(t, a, "bus32", device("d1", "bus32", "br0", impl.Bar{Index: 0, Size: 0x4000, Width: 32}))

	if _, err := a.Allocate("d1"); !errors.Is(err, impl.ErrAlreadyAllocated) {
		t.Fatalf("Allocate while allocated error = %v, want ErrAlreadyAllocated", err)
	}
	if err := a.Release("d1"); err != nil {
		t.Fatalf("Release(d1) failed: %v", err)
	}
	if err := a.Release("d1"); !errors.Is(err, impl.ErrNotAllocated) {
		t.Fatalf("second Release error = %v, want ErrNotAllocated", err)
	}
	got, err := a.Allocate("d1")
	if err != nil {
		t.Fatalf("Allocate(d1) after Release failed: %v", err)
	}
	if len(got.Bars) != 1 || got.Bars[0].Address != 0x1000 {
		t.Fatalf("reallocated bars = %+v, want one bar at 0x1000", got.Bars)
	}
	if got := a.Stats().Allocated; got != 1 {
		t.Fatalf("Stats().Allocated = %d, want 1", got)
	}
}

func TestSixtyFourBitBarsUseSixtyFourBitWindow(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus64", impl.Window64, 0x100000000, 0x10000)
	dev := device("d64", "bus64", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 64})

	got := attach(t, a, "bus64", dev)
	want := []impl.BarPlacement{{Index: 0, Address: 0x100000000, Size: 0x1000, Kind: impl.Window64}}
	if !slices.Equal(got.Bars, want) {
		t.Fatalf("64-bit assignment = %+v, want %+v", got.Bars, want)
	}
}

func TestPrefetchableBarsUsePrefetchableWindow(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32Pref, 0x1000, 0x10000)
	setWindow(t, a, "bus32", impl.Window32, 0x20000, 0x10000)

	pref := attach(t, a, "bus32", device("dpref", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32, Prefetch: true}))
	if len(pref.Bars) != 1 || pref.Bars[0].Kind != impl.Window32Pref || pref.Bars[0].Address != 0x1000 {
		t.Fatalf("prefetchable assignment = %+v, want pref32 at 0x1000", pref.Bars)
	}
	plain := attach(t, a, "bus32", device("dplain", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))
	if len(plain.Bars) != 1 || plain.Bars[0].Kind != impl.Window32 || plain.Bars[0].Address != 0x20000 {
		t.Fatalf("plain assignment = %+v, want mem32 at 0x20000", plain.Bars)
	}
}

func TestDetachReturnsAssignmentAndRemovesDevice(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x10000)
	attach(t, a, "bus32", device("d1", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))

	got, err := a.Detach("d1")
	if err != nil {
		t.Fatalf("Detach(d1) failed: %v", err)
	}
	if got.DeviceID != "d1" || len(got.Bars) != 1 || got.Bars[0].Address != 0x1000 {
		t.Fatalf("Detach assignment = %+v, want d1 at 0x1000", got)
	}
	st := a.Stats()
	if st.Devices != 0 || st.Allocated != 0 {
		t.Fatalf("Stats after Detach = %+v, want no device and no allocation", st)
	}
	if _, err := a.Detach("d1"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("second Detach error = %v, want ErrDeviceNotFound", err)
	}
	if err := a.AddDevice(device("d2", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})); err != nil {
		t.Fatalf("AddDevice(d2) failed: %v", err)
	}
	if _, err := a.Detach("d2"); !errors.Is(err, impl.ErrNotAllocated) {
		t.Fatalf("Detach unallocated device error = %v, want ErrNotAllocated", err)
	}
}

func TestRemoveDeviceRejectsAllocatedDevice(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x10000)
	attach(t, a, "bus32", device("d1", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))

	if err := a.RemoveDevice("d1"); !errors.Is(err, impl.ErrDeviceBusy) {
		t.Fatalf("RemoveDevice allocated error = %v, want ErrDeviceBusy", err)
	}
	if _, err := a.Detach("d1"); err != nil {
		t.Fatalf("Detach(d1) failed: %v", err)
	}
	if err := a.RemoveDevice("d1"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("RemoveDevice after Detach error = %v, want ErrDeviceNotFound", err)
	}
	if err := a.AddDevice(device("d2", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})); err != nil {
		t.Fatalf("AddDevice(d2) failed: %v", err)
	}
	if err := a.RemoveDevice("d2"); err != nil {
		t.Fatalf("RemoveDevice unallocated failed: %v", err)
	}
}

func TestRebalanceCompactsWithinBridge(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x10000)
	attach(t, a, "bus32", device("a", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))
	attach(t, a, "bus32", device("b", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))
	if err := a.Release("a"); err != nil {
		t.Fatalf("Release(a) failed: %v", err)
	}
	got := attach(t, a, "bus32", device("c", "bus32", "br0", impl.Bar{Index: 0, Size: 0x2000, Width: 32}))
	if len(got.Bars) != 1 || got.Bars[0].Address != 0x4000 {
		t.Fatalf("first-fit placement for c = %+v, want 0x4000 before rebalance", got.Bars)
	}

	assignments, err := a.Rebalance("bus32")
	if err != nil {
		t.Fatalf("Rebalance(bus32) failed: %v", err)
	}
	if len(assignments) != 2 || assignments[0].DeviceID != "b" || assignments[1].DeviceID != "c" {
		t.Fatalf("Rebalance assignments = %+v, want b then c", assignments)
	}
	if assignments[0].Bars[0].Address != 0x1000 {
		t.Fatalf("b address after rebalance = %#x, want 0x1000", assignments[0].Bars[0].Address)
	}
	if assignments[1].Bars[0].Address != 0x2000 {
		t.Fatalf("c address after rebalance = %#x, want 0x2000", assignments[1].Bars[0].Address)
	}
	if _, err := a.Rebalance("missing"); !errors.Is(err, impl.ErrNoWindow) {
		t.Fatalf("Rebalance missing bus error = %v, want ErrNoWindow", err)
	}
}

func TestConcurrentAttachKeepsRangesDisjoint(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x40000)

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	addresses := make(map[uint64]string)
	failures := 0
	for i := 0; i < workers; i++ {
		dev := device("d"+string(rune('0'+i)), "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32})
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := a.Attach("bus32", dev)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(got.Bars) != 1 {
				failures++
				return
			}
			if prev, ok := addresses[got.Bars[0].Address]; ok {
				t.Errorf("address %#x assigned to both %s and %s", got.Bars[0].Address, prev, dev.ID)
			}
			addresses[got.Bars[0].Address] = dev.ID
		}()
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("%d concurrent Attach calls failed", failures)
	}
	if len(addresses) != workers {
		t.Fatalf("distinct addresses = %d, want %d", len(addresses), workers)
	}
	for addr := range addresses {
		if addr < 0x1000 || addr >= 0x41000 || addr%0x1000 != 0 {
			t.Fatalf("address %#x is outside the window or misaligned", addr)
		}
	}
	if got := a.Stats().Allocated; got != workers {
		t.Fatalf("Stats().Allocated = %d, want %d", got, workers)
	}
}

func TestSnapshotRestorePreservesAllocations(t *testing.T) {
	a := impl.NewPciBarAllocator(allocatorConfig())
	setWindow(t, a, "bus32", impl.Window32, 0x1000, 0x10000)
	attach(t, a, "bus32", device("d1", "bus32", "br0", impl.Bar{Index: 0, Size: 0x1000, Width: 32}))
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewPciBarAllocator(allocatorConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Windows("bus32"); len(got) != 1 || got[0].Start != 0x1000 {
		t.Fatalf("restored windows = %+v, want mem32 at 0x1000", got)
	}
	if _, err := restored.Allocate("d1"); !errors.Is(err, impl.ErrAlreadyAllocated) {
		t.Fatalf("restored Allocate error = %v, want ErrAlreadyAllocated", err)
	}
	got, err := restored.Detach("d1")
	if err != nil {
		t.Fatalf("restored Detach failed: %v", err)
	}
	if len(got.Bars) != 1 || got.Bars[0].Address != 0x1000 {
		t.Fatalf("restored assignment = %+v, want d1 at 0x1000", got)
	}
	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Windows("bus32"); len(got) != 1 {
		t.Fatalf("rejected Restore damaged windows: %+v", got)
	}
}
