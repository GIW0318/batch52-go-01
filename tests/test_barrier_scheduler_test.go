package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-render2-04"
)

func texResource(first, last int, readState string) impl.Resource {
	return impl.Resource{ID: "tex", First: first, Last: last, ReadState: readState}
}

func findBarrier(list []impl.Barrier, passID, kind string) (impl.Barrier, bool) {
	for _, b := range list {
		if b.PassID == passID && b.Kind == kind {
			return b, true
		}
	}
	return impl.Barrier{}, false
}

func TestDeclareRejectsBlankAndBadLifetime(t *testing.T) {
	s := impl.NewBarrierScheduler()

	if err := s.Declare(impl.Resource{}, impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank resource error = %v, want ErrInvalidResource", err)
	}
	if err := s.Declare(texResource(3, 2, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrInvalidLifetime) {
		t.Fatalf("inverted lifetime error = %v, want ErrInvalidLifetime", err)
	}
	if err := s.Declare(texResource(-1, 4, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrInvalidLifetime) {
		t.Fatalf("negative lifetime error = %v, want ErrInvalidLifetime", err)
	}
	if err := s.Declare(texResource(0, 2, ""), impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank read state error = %v, want ErrInvalidResource", err)
	}
}

func TestDeclareRejectsDuplicateAndOversizedTable(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 2, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("first Declare failed: %v", err)
	}
	if err := s.Declare(texResource(0, 2, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("duplicate Declare error = %v, want ErrDuplicateResource", err)
	}

	limited := impl.NewBarrierScheduler()
	if err := limited.SetMaxResources(1); err != nil {
		t.Fatalf("SetMaxResources(1) failed: %v", err)
	}
	if err := limited.Declare(texResource(0, 2, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare within limit failed: %v", err)
	}
	extra := impl.Resource{ID: "depth", First: 0, Last: 2, ReadState: "depth-read"}
	if err := limited.Declare(extra, impl.Usage{State: "depth-read", Queue: "gfx"}); !errors.Is(err, impl.ErrResourceLimit) {
		t.Fatalf("Declare over limit error = %v, want ErrResourceLimit", err)
	}
}

func TestReadRejectsUnknownResource(t *testing.T) {
	s := impl.NewBarrierScheduler()

	if err := s.Read("p1", "missing"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Read on unknown resource error = %v, want ErrUnknownResource", err)
	}
	if err := s.Write("p1", "missing", impl.Usage{State: "color-write", Queue: "gfx"}); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Write on unknown resource error = %v, want ErrUnknownResource", err)
	}
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Write("p1", "tex", impl.Usage{Queue: "gfx"}); !errors.Is(err, impl.ErrInvalidUsage) {
		t.Fatalf("Write with blank state error = %v, want ErrInvalidUsage", err)
	}
}

func TestBuildInsertsReadAfterWriteTransition(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Write("p1", "tex", impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Write(p1) failed: %v", err)
	}
	if err := s.Read("p2", "tex"); err != nil {
		t.Fatalf("Read(p2) failed: %v", err)
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}, {ID: "p2", Queue: "gfx"}})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(barriers) != 1 {
		t.Fatalf("barriers = %+v, want exactly the read after write transition", barriers)
	}
	b := barriers[0]
	if b.PassID != "p2" || b.ResID != "tex" || b.Kind != impl.BarrierTransition {
		t.Fatalf("barrier = %+v, want a transition on p2 for tex", b)
	}
	if b.From != "color-write" || b.To != "color-read" || b.Queue != "gfx" {
		t.Fatalf("transition = %s to %s on queue %q, want color-write to color-read on gfx", b.From, b.To, b.Queue)
	}
}

func TestBuildKeepsConsecutiveReadsBarrierFree(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Read("p1", "tex"); err != nil {
		t.Fatalf("Read(p1) failed: %v", err)
	}
	if err := s.Read("p2", "tex"); err != nil {
		t.Fatalf("Read(p2) failed: %v", err)
	}
	if err := s.Read("p3", "tex"); err != nil {
		t.Fatalf("Read(p3) failed: %v", err)
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}, {ID: "p2", Queue: "gfx"}, {ID: "p3", Queue: "gfx"}})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(barriers) != 0 {
		t.Fatalf("barriers = %+v, want none between consecutive reads", barriers)
	}
}

func TestBuildMergesWriteAfterWriteWithSameState(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	for _, pass := range []string{"p1", "p2"} {
		if err := s.Write(pass, "tex", impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
			t.Fatalf("Write(%s) failed: %v", pass, err)
		}
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}, {ID: "p2", Queue: "gfx"}})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(barriers) != 0 {
		t.Fatalf("barriers = %+v, want write after write with an identical state merged away", barriers)
	}
}

func TestBuildTransitionsOnWriteStateChange(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Write("p1", "tex", impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Write(p1) failed: %v", err)
	}
	if err := s.Write("p2", "tex", impl.Usage{State: "depth-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Write(p2) failed: %v", err)
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}, {ID: "p2", Queue: "gfx"}})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	b, ok := findBarrier(barriers, "p2", impl.BarrierTransition)
	if !ok {
		t.Fatalf("no transition for p2 in %+v", barriers)
	}
	if b.From != "color-write" || b.To != "depth-write" {
		t.Fatalf("p2 transition = %s to %s, want color-write to depth-write", b.From, b.To)
	}
}

func TestBuildEmitsReleaseAcquirePairOnQueueChange(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "compute"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Write("p1", "tex", impl.Usage{State: "color-write", Queue: "compute"}); err != nil {
		t.Fatalf("Write(p1) failed: %v", err)
	}
	if err := s.Read("p2", "tex"); err != nil {
		t.Fatalf("Read(p2) failed: %v", err)
	}
	if err := s.SetQueue("p2", "gfx"); err != nil {
		t.Fatalf("SetQueue(p2) failed: %v", err)
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "compute"}, {ID: "p2"}})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	release, ok := findBarrier(barriers, "p2", impl.BarrierRelease)
	if !ok {
		t.Fatalf("no release barrier for p2 in %+v", barriers)
	}
	acquire, ok := findBarrier(barriers, "p2", impl.BarrierAcquire)
	if !ok {
		t.Fatalf("no acquire barrier for p2 in %+v", barriers)
	}
	releaseAt, acquireAt := -1, -1
	for i, b := range barriers {
		switch b.Kind {
		case impl.BarrierRelease:
			if b.PassID == "p2" {
				releaseAt = i
			}
		case impl.BarrierAcquire:
			if b.PassID == "p2" {
				acquireAt = i
			}
		}
	}
	if releaseAt < 0 || acquireAt < 0 || releaseAt > acquireAt {
		t.Fatalf("release at %d and acquire at %d, want release first", releaseAt, acquireAt)
	}
	if release.Queue != "compute" || release.From != "color-write" {
		t.Fatalf("release = %+v, want it to leave the compute queue from color-write", release)
	}
	if acquire.Queue != "gfx" || acquire.To != "color-read" {
		t.Fatalf("acquire = %+v, want it to take color-read on gfx", acquire)
	}
}

func TestBuildRejectsPassNotListed(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Read("p9", "tex"); err != nil {
		t.Fatalf("Read(p9) failed: %v", err)
	}

	if _, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}}); !errors.Is(err, impl.ErrUnknownPass) {
		t.Fatalf("Build with an unlisted pass error = %v, want ErrUnknownPass", err)
	}
}

func TestBuildIsStableAndSortedByPassThenResource(t *testing.T) {
	s := impl.NewBarrierScheduler()
	for _, id := range []string{"mesh", "albedo"} {
		res := impl.Resource{ID: id, First: 0, Last: 2, ReadState: "sampled"}
		if err := s.Declare(res, impl.Usage{State: "sampled", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) failed: %v", id, err)
		}
		if err := s.Write("p1", id, impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
			t.Fatalf("Write(%s) failed: %v", id, err)
		}
	}

	order := []impl.Pass{{ID: "p1", Queue: "gfx"}}
	first, err := s.Build(order)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("barriers = %+v, want one per resource", first)
	}
	if first[0].ResID != "albedo" || first[1].ResID != "mesh" {
		t.Fatalf("barrier order = %s then %s, want albedo then mesh", first[0].ResID, first[1].ResID)
	}
	second, err := s.Build(order)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated builds differ:\n%+v\n%+v", first, second)
	}
}

func TestAliasRejectsOverlappingLifetimes(t *testing.T) {
	s := impl.NewBarrierScheduler()
	longLived := impl.Resource{ID: "a", First: 0, Last: 3, ReadState: "color-read"}
	overlapping := impl.Resource{ID: "b", First: 2, Last: 7, ReadState: "color-read"}
	for _, res := range []impl.Resource{longLived, overlapping} {
		if err := s.Declare(res, impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) failed: %v", res.ID, err)
		}
	}

	if err := s.Alias("a", "b"); !errors.Is(err, impl.ErrAliasOverlap) {
		t.Fatalf("overlapping alias error = %v, want ErrAliasOverlap", err)
	}

	gapped := impl.NewBarrierScheduler()
	early := impl.Resource{ID: "x", First: 0, Last: 2, ReadState: "color-read"}
	late := impl.Resource{ID: "y", First: 4, Last: 6, ReadState: "color-read"}
	for _, res := range []impl.Resource{early, late} {
		if err := gapped.Declare(res, impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) failed: %v", res.ID, err)
		}
	}
	if err := gapped.Alias("x", "y"); err != nil {
		t.Fatalf("non overlapping alias failed: %v", err)
	}
}

func TestAliasRejectsSelfAndSecondGroup(t *testing.T) {
	s := impl.NewBarrierScheduler()
	resources := []impl.Resource{
		{ID: "a", First: 0, Last: 4, ReadState: "color-read"},
		{ID: "b", First: 6, Last: 9, ReadState: "color-read"},
		{ID: "d", First: 11, Last: 12, ReadState: "color-read"},
		{ID: "e", First: 14, Last: 15, ReadState: "color-read"},
	}
	for _, res := range resources {
		if err := s.Declare(res, impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) failed: %v", res.ID, err)
		}
	}

	if err := s.Alias("a", "a"); !errors.Is(err, impl.ErrInvalidAlias) {
		t.Fatalf("self alias error = %v, want ErrInvalidAlias", err)
	}
	if err := s.SetMaxAliasGroups(1); err != nil {
		t.Fatalf("SetMaxAliasGroups(1) failed: %v", err)
	}
	if err := s.Alias("d", "e"); err != nil {
		t.Fatalf("first alias group failed: %v", err)
	}
	if err := s.Alias("a", "b"); !errors.Is(err, impl.ErrAliasLimit) {
		t.Fatalf("second alias group error = %v, want ErrAliasLimit", err)
	}
}

func TestValidateReportsUsageOutsideLifetime(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 1, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	for _, pass := range []string{"p1", "p2", "p3"} {
		if err := s.Write(pass, "tex", impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Write(%s) failed: %v", pass, err)
		}
	}
	if _, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}, {ID: "p2", Queue: "gfx"}, {ID: "p3", Queue: "gfx"}}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	issues, err := s.Validate()
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want exactly one lifetime finding", issues)
	}
	if issues[0].Code != impl.IssueLifetime || issues[0].ResID != "tex" || issues[0].PassID != "p3" {
		t.Fatalf("issue = %+v, want a lifetime finding for tex on p3", issues[0])
	}
}

func TestResetClearsBuildButKeepsDeclarations(t *testing.T) {
	s := impl.NewBarrierScheduler()
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
		t.Fatalf("Declare failed: %v", err)
	}
	if err := s.Write("p1", "tex", impl.Usage{State: "color-write", Queue: "gfx"}); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}

	barriers, err := s.Build([]impl.Pass{{ID: "p1", Queue: "gfx"}})
	if err != nil {
		t.Fatalf("Build after Reset failed: %v", err)
	}
	if len(barriers) != 0 {
		t.Fatalf("barriers after Reset = %+v, want the frame records cleared", barriers)
	}
	if err := s.Declare(texResource(0, 3, "color-read"), impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("redeclare after Reset error = %v, want ErrDuplicateResource", err)
	}
}

func TestSnapshotRestorePreservesDeclarationsAndAliases(t *testing.T) {
	s := impl.NewBarrierScheduler()
	early := impl.Resource{ID: "a", First: 0, Last: 2, ReadState: "color-read"}
	late := impl.Resource{ID: "b", First: 5, Last: 8, ReadState: "color-read"}
	for _, res := range []impl.Resource{early, late} {
		if err := s.Declare(res, impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) failed: %v", res.ID, err)
		}
	}
	if err := s.Alias("a", "b"); err != nil {
		t.Fatalf("Alias failed: %v", err)
	}

	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := impl.NewBarrierScheduler()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if err := restored.Declare(early, impl.Usage{State: "color-read", Queue: "gfx"}); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("redeclare after Restore error = %v, want ErrDuplicateResource", err)
	}
	if err := restored.Alias("a", "b"); !errors.Is(err, impl.ErrInvalidAlias) {
		t.Fatalf("re-alias after Restore error = %v, want ErrInvalidAlias", err)
	}
	reasons, err := restored.Explain("a")
	if err != nil {
		t.Fatalf("Explain(a) failed: %v", err)
	}
	if len(reasons) != 0 {
		t.Fatalf("reasons for a fresh restore = %+v, want none", reasons)
	}
	if _, err := restored.Explain("missing"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Explain(missing) error = %v, want ErrUnknownResource", err)
	}

	clash := impl.Resource{ID: "c", First: 1, Last: 5, ReadState: "color-read"}
	other := impl.Resource{ID: "d", First: 3, Last: 9, ReadState: "color-read"}
	for _, res := range []impl.Resource{clash, other} {
		if err := restored.Declare(res, impl.Usage{State: "color-read", Queue: "gfx"}); err != nil {
			t.Fatalf("Declare(%s) after Restore failed: %v", res.ID, err)
		}
	}
	if err := restored.Alias("c", "d"); !errors.Is(err, impl.ErrAliasOverlap) {
		t.Fatalf("overlap after Restore error = %v, want ErrAliasOverlap", err)
	}
}
