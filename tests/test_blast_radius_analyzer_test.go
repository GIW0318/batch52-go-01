package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-sre2-02"
)

func newAnalyzer(t *testing.T) *impl.BlastRadiusAnalyzer {
	t.Helper()
	return impl.NewBlastRadiusAnalyzer()
}

func mustService(t *testing.T, a *impl.BlastRadiusAnalyzer, s impl.Service) {
	t.Helper()
	if err := a.AddService(s); err != nil {
		t.Fatalf("AddService(%q) failed: %v", s.Name, err)
	}
}

func simpleService(t *testing.T, a *impl.BlastRadiusAnalyzer, name string) {
	t.Helper()
	mustService(t, a, impl.Service{Name: name, Replicas: 2, Zones: []string{"z1", "z2"}, Declared: true})
}

func mustDependency(t *testing.T, a *impl.BlastRadiusAnalyzer, d impl.Dependency) {
	t.Helper()
	if err := a.AddDependency(d); err != nil {
		t.Fatalf("AddDependency(%s->%s) failed: %v", d.From, d.To, err)
	}
}

func hardEdge(from, to string, crit int) impl.Dependency {
	return impl.Dependency{From: from, To: to, Kind: impl.KindHard, LatencyMs: 10, Criticality: crit}
}

func impact(t *testing.T, a *impl.BlastRadiusAnalyzer, service string, opts impl.Options) impl.Report {
	t.Helper()
	r, err := a.Impact(service, opts)
	if err != nil {
		t.Fatalf("Impact(%q) failed: %v", service, err)
	}
	return r
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestAddServiceValidation(t *testing.T) {
	a := newAnalyzer(t)

	if err := a.AddService(impl.Service{Name: "  ", Replicas: 1}); !errors.Is(err, impl.ErrInvalidService) {
		t.Fatalf("blank name error = %v, want ErrInvalidService", err)
	}
	if err := a.AddService(impl.Service{Name: "api", Replicas: 0}); !errors.Is(err, impl.ErrInvalidService) {
		t.Fatalf("zero replicas error = %v, want ErrInvalidService", err)
	}
	simpleService(t, a, "api")
	if err := a.AddService(impl.Service{Name: "api", Replicas: 3}); !errors.Is(err, impl.ErrDuplicateService) {
		t.Fatalf("duplicate service error = %v, want ErrDuplicateService", err)
	}
}

func TestAddDependencyValidation(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "api")
	simpleService(t, a, "db")

	if err := a.AddDependency(hardEdge("ghost", "db", 5)); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown source error = %v, want ErrUnknownService", err)
	}
	if err := a.AddDependency(hardEdge("api", "ghost", 5)); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown target error = %v, want ErrUnknownService", err)
	}
	if err := a.AddDependency(hardEdge("api", "api", 5)); !errors.Is(err, impl.ErrSelfDependency) {
		t.Fatalf("self dependency error = %v, want ErrSelfDependency", err)
	}
	bad := impl.Dependency{From: "api", To: "db", Kind: "mixed", LatencyMs: 1, Criticality: 1}
	if err := a.AddDependency(bad); !errors.Is(err, impl.ErrInvalidDependency) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidDependency", err)
	}
	bad = impl.Dependency{From: "api", To: "db", Kind: impl.KindHard, LatencyMs: 1, Criticality: 0}
	if err := a.AddDependency(bad); !errors.Is(err, impl.ErrInvalidDependency) {
		t.Fatalf("zero criticality error = %v, want ErrInvalidDependency", err)
	}
	bad = impl.Dependency{From: "api", To: "db", Kind: impl.KindHard, LatencyMs: -1, Criticality: 3}
	if err := a.AddDependency(bad); !errors.Is(err, impl.ErrInvalidDependency) {
		t.Fatalf("negative latency error = %v, want ErrInvalidDependency", err)
	}

	mustDependency(t, a, hardEdge("api", "db", 5))
	edges, err := a.FanIn("db")
	if err != nil {
		t.Fatalf("FanIn(db) failed: %v", err)
	}
	if len(edges) != 1 || edges[0].From != "api" {
		t.Fatalf("FanIn(db) = %+v, want single api edge", edges)
	}
}

func TestAddDependencySamePairReplaces(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "api")
	simpleService(t, a, "db")

	mustDependency(t, a, impl.Dependency{From: "api", To: "db", Kind: impl.KindHard, LatencyMs: 10, Criticality: 5})
	mustDependency(t, a, impl.Dependency{From: "api", To: "db", Kind: impl.KindHard, LatencyMs: 30, Criticality: 7})

	edges, err := a.FanIn("db")
	if err != nil {
		t.Fatalf("FanIn(db) failed: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("FanIn(db) length = %d, want 1 after replacement", len(edges))
	}
	if edges[0].LatencyMs != 30 || edges[0].Criticality != 7 {
		t.Fatalf("stored edge = %+v, want latency 30 criticality 7", edges[0])
	}
}

func TestRemoveDependency(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "api")
	simpleService(t, a, "db")
	mustDependency(t, a, hardEdge("api", "db", 5))

	if err := a.RemoveDependency(impl.Dependency{From: "api", To: "db"}); err != nil {
		t.Fatalf("RemoveDependency failed: %v", err)
	}
	edges, err := a.FanIn("db")
	if err != nil {
		t.Fatalf("FanIn(db) failed: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("FanIn(db) after removal = %+v, want none", edges)
	}
	if err := a.RemoveDependency(impl.Dependency{From: "api", To: "db"}); !errors.Is(err, impl.ErrUnknownDependency) {
		t.Fatalf("second removal error = %v, want ErrUnknownDependency", err)
	}
}

func TestImpactDirectDependents(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "db")
	simpleService(t, a, "web")
	simpleService(t, a, "api")
	mustDependency(t, a, hardEdge("web", "db", 4))
	mustDependency(t, a, hardEdge("api", "db", 6))

	rep := impact(t, a, "db", impl.Options{})
	if !sameStrings(rep.Hard, []string{"api", "web"}) {
		t.Fatalf("Hard = %v, want [api web]", rep.Hard)
	}
	if rep.Depth != 1 {
		t.Fatalf("Depth = %d, want 1", rep.Depth)
	}
	if rep.Service != "db" {
		t.Fatalf("Service = %q, want db", rep.Service)
	}
}

func TestImpactTransitive(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "a")
	simpleService(t, a, "b")
	simpleService(t, a, "c")
	mustDependency(t, a, hardEdge("a", "b", 3))
	mustDependency(t, a, hardEdge("b", "c", 3))

	rep := impact(t, a, "c", impl.Options{})
	if !sameStrings(rep.Hard, []string{"a", "b"}) {
		t.Fatalf("Hard = %v, want [a b]", rep.Hard)
	}
	if rep.Depth != 2 {
		t.Fatalf("Depth = %d, want 2", rep.Depth)
	}
}

func TestImpactDepthLimit(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "a")
	simpleService(t, a, "b")
	simpleService(t, a, "c")
	mustDependency(t, a, hardEdge("a", "b", 3))
	mustDependency(t, a, hardEdge("b", "c", 3))

	if err := a.SetDepth(1); err != nil {
		t.Fatalf("SetDepth(1) failed: %v", err)
	}
	rep := impact(t, a, "c", impl.Options{})
	if !sameStrings(rep.Hard, []string{"b"}) {
		t.Fatalf("Hard with depth 1 = %v, want [b]", rep.Hard)
	}
	if rep.Depth != 1 {
		t.Fatalf("Depth = %d, want 1", rep.Depth)
	}
}

func TestImpactUnknownService(t *testing.T) {
	a := newAnalyzer(t)
	if _, err := a.Impact("ghost", impl.Options{}); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("Impact on unknown service error = %v, want ErrUnknownService", err)
	}
}

func TestImpactDepthValidation(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "api")

	if err := a.SetDepth(0); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("SetDepth(0) error = %v, want ErrInvalidDepth", err)
	}
	if err := a.SetDepth(impl.MaxDepthLimit + 1); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("SetDepth(over limit) error = %v, want ErrInvalidDepth", err)
	}
	if err := a.SetDepth(2); err != nil {
		t.Fatalf("SetDepth(2) failed: %v", err)
	}
	if _, err := a.Impact("api", impl.Options{MaxDepth: impl.MaxDepthLimit + 1}); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("Impact over limit error = %v, want ErrInvalidDepth", err)
	}
	if _, err := a.Impact("api", impl.Options{MaxDepth: -1}); !errors.Is(err, impl.ErrInvalidDepth) {
		t.Fatalf("Impact negative depth error = %v, want ErrInvalidDepth", err)
	}
}

func TestCriticalPathPicksHighestWeight(t *testing.T) {
	a := newAnalyzer(t)
	for _, name := range []string{"start", "a", "b", "end"} {
		simpleService(t, a, name)
	}
	mustDependency(t, a, hardEdge("start", "a", 5))
	mustDependency(t, a, hardEdge("start", "b", 1))
	mustDependency(t, a, hardEdge("a", "end", 5))
	mustDependency(t, a, hardEdge("b", "end", 1))

	path, err := a.CriticalPath("start", "end")
	if err != nil {
		t.Fatalf("CriticalPath failed: %v", err)
	}
	if !sameStrings(path, []string{"start", "a", "end"}) {
		t.Fatalf("CriticalPath = %v, want [start a end]", path)
	}
}

func TestCriticalPathErrors(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "start")
	simpleService(t, a, "end")

	if _, err := a.CriticalPath("start", "end"); !errors.Is(err, impl.ErrNoPath) {
		t.Fatalf("disconnected path error = %v, want ErrNoPath", err)
	}
	if _, err := a.CriticalPath("start", "ghost"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown endpoint error = %v, want ErrUnknownService", err)
	}
}

func TestRedundancyFindings(t *testing.T) {
	a := newAnalyzer(t)
	mustService(t, a, impl.Service{Name: "api", Replicas: 1, Zones: []string{"z1"}, Declared: false})
	mustService(t, a, impl.Service{Name: "db", Replicas: 3, Zones: []string{"z1", "z2"}, Declared: true})
	mustDependency(t, a, hardEdge("api", "db", 5))

	rep, err := a.Redundancy("api")
	if err != nil {
		t.Fatalf("Redundancy(api) failed: %v", err)
	}
	want := []string{"single-replica:api", "single-zone:api", "unknown-redundancy:api"}
	if !sameStrings(rep.Findings, want) {
		t.Fatalf("Findings = %v, want %v", rep.Findings, want)
	}

	rep, err = a.Redundancy("db")
	if err != nil {
		t.Fatalf("Redundancy(db) failed: %v", err)
	}
	if len(rep.Findings) != 0 {
		t.Fatalf("Findings for db = %v, want none", rep.Findings)
	}
}

func TestFanInSorted(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "db")
	simpleService(t, a, "web")
	simpleService(t, a, "api")
	mustDependency(t, a, hardEdge("web", "db", 2))
	mustDependency(t, a, hardEdge("api", "db", 3))

	edges, err := a.FanIn("db")
	if err != nil {
		t.Fatalf("FanIn(db) failed: %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("FanIn(db) length = %d, want 2", len(edges))
	}
	if edges[0].From != "api" || edges[1].From != "web" {
		t.Fatalf("FanIn order = [%s %s], want [api web]", edges[0].From, edges[1].From)
	}
	if _, err := a.FanIn("ghost"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("FanIn on unknown service error = %v, want ErrUnknownService", err)
	}
}

func TestServiceAndEdgeLimits(t *testing.T) {
	a := newAnalyzer(t)
	for i := 0; i < impl.MaxServices; i++ {
		simpleService(t, a, fmt.Sprintf("s%03d", i))
	}
	if err := a.AddService(impl.Service{Name: "overflow", Replicas: 1}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("service overflow error = %v, want ErrLimitExceeded", err)
	}

	var pairs [][2]string
	for i := 0; i < impl.MaxServices; i++ {
		for j := 0; j < impl.MaxServices; j++ {
			if i == j {
				continue
			}
			pairs = append(pairs, [2]string{fmt.Sprintf("s%03d", i), fmt.Sprintf("s%03d", j)})
		}
	}
	for k := 0; k < impl.MaxEdges; k++ {
		mustDependency(t, a, hardEdge(pairs[k][0], pairs[k][1], 1))
	}
	next := pairs[impl.MaxEdges]
	if err := a.AddDependency(hardEdge(next[0], next[1], 1)); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("edge overflow error = %v, want ErrLimitExceeded", err)
	}
}

func TestSnapshotRestorePreservesGraph(t *testing.T) {
	a := newAnalyzer(t)
	simpleService(t, a, "x")
	simpleService(t, a, "y")
	simpleService(t, a, "z")
	mustDependency(t, a, hardEdge("x", "y", 2))
	mustDependency(t, a, hardEdge("y", "z", 2))
	if err := a.SetDepth(1); err != nil {
		t.Fatalf("SetDepth(1) failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAnalyzer(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	rep := impact(t, restored, "z", impl.Options{})
	if !sameStrings(rep.Hard, []string{"y"}) {
		t.Fatalf("Hard after restore = %v, want [y]", rep.Hard)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage payload error = %v, want ErrBadSnapshot", err)
	}
}
