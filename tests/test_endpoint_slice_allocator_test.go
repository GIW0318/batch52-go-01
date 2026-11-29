package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-cloud-01"
)

func newAllocator(t *testing.T) *impl.EndpointSliceAllocator {
	t.Helper()
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 2, TopologyMode: impl.TopologyNone})
	svc := impl.Service{
		Name:      "web",
		Namespace: "prod",
		Selector:  impl.Selector{MatchLabels: map[string]string{"app": "web"}},
		Ports: []impl.Port{
			{Name: "http", Number: 80},
			{Name: "metrics", Number: 9090},
		},
	}
	if err := a.DeclareService(svc); err != nil {
		t.Fatalf("DeclareService(web) failed: %v", err)
	}
	return a
}

func addReadyPod(t *testing.T, a *impl.EndpointSliceAllocator, uid, zone string) {
	t.Helper()
	err := a.UpsertPod(impl.Pod{
		UID:       uid,
		Namespace: "prod",
		Labels:    map[string]string{"app": "web"},
		Zone:      zone,
		Ready:     true,
	})
	if err != nil {
		t.Fatalf("UpsertPod(%s) failed: %v", uid, err)
	}
}

func totalEndpoints(slices []impl.Slice) int {
	total := 0
	for _, s := range slices {
		total += len(s.Endpoints)
	}
	return total
}

func TestDeclareServiceRejectsInvalidService(t *testing.T) {
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 2, TopologyMode: impl.TopologyNone})
	goodSelector := impl.Selector{MatchLabels: map[string]string{"app": "web"}}
	goodPorts := []impl.Port{{Name: "http", Number: 80}}

	if err := a.DeclareService(impl.Service{Name: "  ", Namespace: "prod", Selector: goodSelector, Ports: goodPorts}); !errors.Is(err, impl.ErrInvalidService) {
		t.Fatalf("blank service name error = %v, want ErrInvalidService", err)
	}
	if err := a.DeclareService(impl.Service{Name: "web", Namespace: "prod", Selector: impl.Selector{}, Ports: goodPorts}); !errors.Is(err, impl.ErrInvalidSelector) {
		t.Fatalf("empty selector error = %v, want ErrInvalidSelector", err)
	}
	if err := a.DeclareService(impl.Service{Name: "web", Namespace: "prod", Selector: goodSelector, Ports: []impl.Port{{Name: "http", Number: 0}}}); !errors.Is(err, impl.ErrInvalidPort) {
		t.Fatalf("zero port number error = %v, want ErrInvalidPort", err)
	}
	if got := len(a.Slices("web")); got != 0 {
		t.Fatalf("rejected declarations published %d slices, want 0", got)
	}
}

func TestDeclareServiceRejectsDuplicateName(t *testing.T) {
	a := newAllocator(t)
	dup := impl.Service{
		Name:      "web",
		Namespace: "prod",
		Selector:  impl.Selector{MatchLabels: map[string]string{"app": "web"}},
		Ports:     []impl.Port{{Name: "http", Number: 80}},
	}
	if err := a.DeclareService(dup); !errors.Is(err, impl.ErrServiceExists) {
		t.Fatalf("duplicate service error = %v, want ErrServiceExists", err)
	}
}

func TestUpsertPodRejectsIncompletePod(t *testing.T) {
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 4, TopologyMode: impl.TopologyNone})

	if err := a.UpsertPod(impl.Pod{UID: "", Namespace: "prod", Labels: map[string]string{"app": "web"}, Ready: true}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("blank pod uid error = %v, want ErrInvalidPod", err)
	}
	if err := a.UpsertPod(impl.Pod{UID: "pod-a", Namespace: "", Labels: map[string]string{"app": "web"}, Ready: true}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("blank pod namespace error = %v, want ErrInvalidPod", err)
	}
	if err := a.UpsertPod(impl.Pod{UID: "pod-a", Namespace: "prod", Ready: true}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("label-less pod error = %v, want ErrInvalidPod", err)
	}
	if err := a.UpsertPod(impl.Pod{UID: "pod-a", Namespace: "prod", Labels: map[string]string{"app": "web"}, Ready: true}); err != nil {
		t.Fatalf("valid pod rejected: %v", err)
	}
}

func TestRebuildUnknownServiceReturnsNotFound(t *testing.T) {
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 2, TopologyMode: impl.TopologyNone})

	_, err := a.Rebuild("missing")
	if !errors.Is(err, impl.ErrServiceNotFound) {
		t.Fatalf("Rebuild(missing) error = %v, want ErrServiceNotFound", err)
	}
}

func TestRebuildSelectsReadyMatchingPods(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	addReadyPod(t, a, "pod-b", "zone-1")
	if err := a.UpsertPod(impl.Pod{UID: "pod-other", Namespace: "prod", Labels: map[string]string{"app": "other"}, Zone: "zone-1", Ready: true}); err != nil {
		t.Fatalf("UpsertPod(pod-other) failed: %v", err)
	}
	if err := a.UpsertPod(impl.Pod{UID: "pod-cold", Namespace: "prod", Labels: map[string]string{"app": "web"}, Zone: "zone-1", Ready: false}); err != nil {
		t.Fatalf("UpsertPod(pod-cold) failed: %v", err)
	}

	slices, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}
	if len(slices) != 1 {
		t.Fatalf("slice count = %d, want 1", len(slices))
	}
	if got := totalEndpoints(slices); got != 2 {
		t.Fatalf("endpoint count = %d, want 2 (ready and label-matching only)", got)
	}
	for _, ep := range slices[0].Endpoints {
		if ep.UID != "pod-a" && ep.UID != "pod-b" {
			t.Fatalf("unexpected endpoint %q in slice", ep.UID)
		}
	}
}

func TestSetMaxPerSliceRejectsNonPositive(t *testing.T) {
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 2, TopologyMode: impl.TopologyNone})

	if err := a.SetMaxPerSlice(0); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetMaxPerSlice(0) error = %v, want ErrInvalidLimit", err)
	}
	if err := a.SetMaxPerSlice(-3); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("SetMaxPerSlice(-3) error = %v, want ErrInvalidLimit", err)
	}
}

func TestRebuildSplitsByCapacity(t *testing.T) {
	a := newAllocator(t)
	for _, uid := range []string{"pod-1", "pod-2", "pod-3", "pod-4", "pod-5"} {
		addReadyPod(t, a, uid, "zone-1")
	}

	slices, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}
	if len(slices) != 3 {
		t.Fatalf("slice count = %d, want 3 for five endpoints with capacity two", len(slices))
	}
	if got := totalEndpoints(slices); got != 5 {
		t.Fatalf("endpoint count = %d, want 5", got)
	}
	for _, s := range slices {
		if len(s.Endpoints) > 2 {
			t.Fatalf("slice %s holds %d endpoints, capacity is 2", s.Name, len(s.Endpoints))
		}
	}
}

func TestSetTopologyModeRejectsUnknown(t *testing.T) {
	a := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 2, TopologyMode: impl.TopologyNone})

	if err := a.SetTopologyMode("rack"); !errors.Is(err, impl.ErrInvalidTopologyMode) {
		t.Fatalf("SetTopologyMode(rack) error = %v, want ErrInvalidTopologyMode", err)
	}
	if err := a.SetTopologyMode(impl.TopologyZone); err != nil {
		t.Fatalf("SetTopologyMode(zone) failed: %v", err)
	}
}

func TestZoneTopologyKeepsSlicesSingleZone(t *testing.T) {
	a := newAllocator(t)
	if err := a.SetTopologyMode(impl.TopologyZone); err != nil {
		t.Fatalf("SetTopologyMode(zone) failed: %v", err)
	}
	addReadyPod(t, a, "pod-a", "zone-a")
	addReadyPod(t, a, "pod-b", "zone-a")
	addReadyPod(t, a, "pod-c", "zone-b")

	slices, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}
	if len(slices) != 2 {
		t.Fatalf("slice count = %d, want 2 (one per zone)", len(slices))
	}
	for _, s := range slices {
		if s.Zone == "" {
			t.Fatalf("slice %s has no zone label", s.Name)
		}
		for _, ep := range s.Endpoints {
			if ep.Zone != s.Zone {
				t.Fatalf("slice %s (zone %s) holds endpoint %s from zone %s", s.Name, s.Zone, ep.UID, ep.Zone)
			}
		}
	}
}

func TestDrainExcludesEndpoint(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	addReadyPod(t, a, "pod-b", "zone-1")
	addReadyPod(t, a, "pod-c", "zone-1")

	before, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild before drain failed: %v", err)
	}
	if got := totalEndpoints(before); got != 3 {
		t.Fatalf("endpoint count before drain = %d, want 3", got)
	}
	if err := a.Drain("pod-a"); err != nil {
		t.Fatalf("Drain(pod-a) failed: %v", err)
	}
	after, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild after drain failed: %v", err)
	}
	if got := totalEndpoints(after); got != 2 {
		t.Fatalf("endpoint count after drain = %d, want 2", got)
	}
	for _, s := range after {
		for _, ep := range s.Endpoints {
			if ep.UID == "pod-a" {
				t.Fatalf("drained endpoint pod-a still published")
			}
		}
	}
	if err := a.Drain("pod-missing"); !errors.Is(err, impl.ErrPodNotFound) {
		t.Fatalf("Drain(missing) error = %v, want ErrPodNotFound", err)
	}
}

func TestRemovePodIsIdempotentAndExcludesEndpoint(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	addReadyPod(t, a, "pod-b", "zone-1")

	if err := a.RemovePod("pod-a"); err != nil {
		t.Fatalf("RemovePod(pod-a) failed: %v", err)
	}
	if err := a.RemovePod("pod-a"); err != nil {
		t.Fatalf("second RemovePod(pod-a) must be idempotent, got %v", err)
	}
	slices, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}
	if got := totalEndpoints(slices); got != 1 {
		t.Fatalf("endpoint count = %d, want 1 remaing endpoint", got)
	}
	if slices[0].Endpoints[0].UID != "pod-b" {
		t.Fatalf("remaining endpoint = %q, want pod-b", slices[0].Endpoints[0].UID)
	}
}

func TestSlicesCarryServicePorts(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	if _, err := a.Rebuild("web"); err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}

	slices := a.Slices("web")
	if len(slices) != 1 {
		t.Fatalf("Slices(web) returned %d slices, want 1", len(slices))
	}
	ports := slices[0].Ports
	if len(ports) != 2 {
		t.Fatalf("slice port count = %d, want 2", len(ports))
	}
	if ports[0].Name != "http" || ports[0].Number != 80 {
		t.Fatalf("first port = %+v, want http/80", ports[0])
	}
	if ports[1].Name != "metrics" || ports[1].Number != 9090 {
		t.Fatalf("second port = %+v, want metrics/9090", ports[1])
	}
}

func TestRebuildVersionIncreases(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")

	first, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("first Rebuild failed: %v", err)
	}
	if len(first) != 1 || first[0].Version != 1 {
		t.Fatalf("first rebuild = %+v, want a single slice at version 1", first)
	}
	addReadyPod(t, a, "pod-b", "zone-1")
	second, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("second Rebuild failed: %v", err)
	}
	if len(second) != 1 || second[0].Version != 2 {
		t.Fatalf("second rebuild = %+v, want a single slice at version 2", second)
	}
}

func TestStatsCountsServicesSlicesAndEndpoints(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	addReadyPod(t, a, "pod-b", "zone-1")
	if _, err := a.Rebuild("web"); err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}

	stats := a.Stats()
	if stats.Services != 1 || stats.Slices != 1 || stats.Endpoints != 2 {
		t.Fatalf("Stats = %+v, want services=1 slices=1 endpoints=2", stats)
	}
}

func TestSnapshotRestorePreservesAllocator(t *testing.T) {
	a := newAllocator(t)
	addReadyPod(t, a, "pod-a", "zone-1")
	addReadyPod(t, a, "pod-b", "zone-1")
	published, err := a.Rebuild("web")
	if err != nil {
		t.Fatalf("Rebuild(web) failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewEndpointSliceAllocator(impl.AllocatorConfig{MaxPerSlice: 100, TopologyMode: impl.TopologyNone})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := len(restored.Slices("web")); got != len(published) {
		t.Fatalf("restored slice count = %d, want %d", got, len(published))
	}
	if got := restored.Slices("web")[0].Name; got != published[0].Name {
		t.Fatalf("restored slice name = %q, want %q", got, published[0].Name)
	}
	if got := totalEndpoints(restored.Slices("web")); got != 2 {
		t.Fatalf("restored endpoint count = %d, want 2", got)
	}
}
