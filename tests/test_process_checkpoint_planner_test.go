package task

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-sys-virt-05"
)

var checkpointAt = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func plannerLimits() impl.Limits {
	return impl.Limits{MaxResourcesPerImage: 16, MaxImages: 8}
}

func fileRes(id, path, digest string, deps ...string) impl.Resource {
	return impl.Resource{ID: id, Kind: impl.ResourceFile, Path: path, Digest: digest, DependsOn: deps}
}

func TestCaptureRejectsUnknownAndBlankPID(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())

	if _, err := p.Capture("", checkpointAt); !errors.Is(err, impl.ErrBadPID) {
		t.Fatalf("Capture(blank pid) error = %v, want ErrBadPID", err)
	}
	if _, err := p.Capture("p-missing", checkpointAt); !errors.Is(err, impl.ErrProcessNotFound) {
		t.Fatalf("Capture(unknown pid) error = %v, want ErrProcessNotFound", err)
	}
	if got := p.Stats().Images; got != 0 {
		t.Fatalf("Stats().Images = %d, want 0", got)
	}
}

func TestRegisterProcessValidatesResources(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())

	if err := p.RegisterProcess("", nil); !errors.Is(err, impl.ErrBadPID) {
		t.Fatalf("RegisterProcess(blank) error = %v, want ErrBadPID", err)
	}
	dup := []impl.Resource{fileRes("r1", "/a", "d1"), fileRes("r1", "/b", "d2")}
	if err := p.RegisterProcess("p1", dup); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("duplicate resource error = %v, want ErrDuplicateResource", err)
	}
	badKind := []impl.Resource{{ID: "r1", Kind: "thread", Path: "/a", Digest: "d1"}}
	if err := p.RegisterProcess("p2", badKind); !errors.Is(err, impl.ErrBadResource) {
		t.Fatalf("bad kind error = %v, want ErrBadResource", err)
	}
	badSocket := []impl.Resource{{ID: "s1", Kind: impl.ResourceSocket, Port: 0, Digest: "d1"}}
	if err := p.RegisterProcess("p3", badSocket); !errors.Is(err, impl.ErrBadResource) {
		t.Fatalf("bad socket error = %v, want ErrBadResource", err)
	}
	badPath := []impl.Resource{{ID: "f1", Kind: impl.ResourceFile, Path: "", Digest: "d1"}}
	if err := p.RegisterProcess("p4", badPath); !errors.Is(err, impl.ErrBadResource) {
		t.Fatalf("blank path error = %v, want ErrBadResource", err)
	}
	badDigest := []impl.Resource{{ID: "f1", Kind: impl.ResourceFile, Path: "/a", Digest: ""}}
	if err := p.RegisterProcess("p5", badDigest); !errors.Is(err, impl.ErrBadResource) {
		t.Fatalf("blank digest error = %v, want ErrBadResource", err)
	}
}

func TestCaptureBuildsImageBinding(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{
		fileRes("r2", "/two", "d2"),
		fileRes("r1", "/one", "d1"),
	}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess(p1) failed: %v", err)
	}

	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(p1) failed: %v", err)
	}
	if img.ID != "img-1" || img.PID != "p1" || !img.CreatedAt.Equal(checkpointAt) {
		t.Fatalf("captured image = %+v, want img-1 from p1 at %v", img, checkpointAt)
	}
	if len(img.Resources) != 2 || img.Resources[0].ID != "r1" || img.Resources[1].ID != "r2" {
		t.Fatalf("captured resources = %+v, want r1 then r2", img.Resources)
	}
	stored, err := p.Resources(img.ID)
	if err != nil {
		t.Fatalf("Resources(%s) failed: %v", img.ID, err)
	}
	if len(stored) != 2 || stored[0].Path != "/one" {
		t.Fatalf("stored resources = %+v, want r1 first", stored)
	}
}

func TestCaptureCopiesResourceLists(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{fileRes("r1", "/one", "d1")}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess(p1) failed: %v", err)
	}
	resources[0].Path = "/mutated-after-register"
	resources = append(resources, fileRes("r2", "/two", "d2"))

	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(p1) failed: %v", err)
	}
	if len(img.Resources) != 1 || img.Resources[0].Path != "/one" {
		t.Fatalf("capture observed mutated input: %+v", img.Resources)
	}
	stored, err := p.Resources(img.ID)
	if err != nil {
		t.Fatalf("Resources failed: %v", err)
	}
	stored[0].Path = "/mutated-reader"
	stored = append(stored, fileRes("r3", "/three", "d3"))
	again, err := p.Resources(img.ID)
	if err != nil {
		t.Fatalf("second Resources failed: %v", err)
	}
	if len(again) != 1 || again[0].Path != "/one" {
		t.Fatalf("stored image changed through returned slice: %+v", again)
	}
}

func TestCaptureRejectsMissingDependency(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{
		fileRes("a", "/a", "d1", "z"),
		fileRes("b", "/b", "d2"),
	}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}
	if _, err := p.Capture("p1", checkpointAt); !errors.Is(err, impl.ErrMissingDependency) {
		t.Fatalf("Capture with missing dependency error = %v, want ErrMissingDependency", err)
	}
	if got := p.Stats().Images; got != 0 {
		t.Fatalf("Stats().Images after rejected capture = %d, want 0", got)
	}
}

func TestCaptureRejectsDependencyCycle(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	cycle := []impl.Resource{
		fileRes("a", "/a", "d1", "b"),
		fileRes("b", "/b", "d2", "a"),
	}
	if err := p.RegisterProcess("p1", cycle); err != nil {
		t.Fatalf("RegisterProcess(cycle) failed: %v", err)
	}
	if _, err := p.Capture("p1", checkpointAt); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("cycle capture error = %v, want ErrDependencyCycle", err)
	}
	self := []impl.Resource{fileRes("c", "/c", "d3", "c")}
	if err := p.RegisterProcess("p2", self); err != nil {
		t.Fatalf("RegisterProcess(self) failed: %v", err)
	}
	if _, err := p.Capture("p2", checkpointAt); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("self dependency error = %v, want ErrDependencyCycle", err)
	}
}

func TestCaptureEnforcesResourceLimitAndLimitsValidation(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(impl.Limits{MaxResourcesPerImage: 2, MaxImages: 8})
	if err := p.RegisterProcess("p1", []impl.Resource{fileRes("r1", "/one", "d1")}); err != nil {
		t.Fatalf("RegisterProcess(p1) failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(p1) failed: %v", err)
	}

	three := []impl.Resource{fileRes("a", "/a", "d1"), fileRes("b", "/b", "d2"), fileRes("c", "/c", "d3")}
	if err := p.RegisterProcess("p3", three); err != nil {
		t.Fatalf("RegisterProcess(p3) failed: %v", err)
	}
	if _, err := p.Capture("p3", checkpointAt); !errors.Is(err, impl.ErrResourceLimit) {
		t.Fatalf("over-limit capture error = %v, want ErrResourceLimit", err)
	}
	if err := p.SetLimits(impl.Limits{MaxResourcesPerImage: -1, MaxImages: 8}); !errors.Is(err, impl.ErrBadLimits) {
		t.Fatalf("negative limits error = %v, want ErrBadLimits", err)
	}
	if err := p.SetLimits(impl.Limits{MaxResourcesPerImage: 1, MaxImages: 8}); err != nil {
		t.Fatalf("SetLimits tightened failed: %v", err)
	}
	if got := p.Stats().Images; got != 1 {
		t.Fatalf("Stats().Images after tightening = %d, want the existing image kept", got)
	}
	if stored, err := p.Resources(img.ID); err != nil || len(stored) != 1 {
		t.Fatalf("existing image after tightening = %+v, %v; want one resource", stored, err)
	}
	if err := p.RegisterProcess("p2", []impl.Resource{fileRes("x", "/x", "dx"), fileRes("y", "/y", "dy")}); err != nil {
		t.Fatalf("RegisterProcess(p2) failed: %v", err)
	}
	if _, err := p.Capture("p2", checkpointAt); !errors.Is(err, impl.ErrResourceLimit) {
		t.Fatalf("capture under new limit error = %v, want ErrResourceLimit", err)
	}
}

func TestPlanOrdersByDependencyThenKind(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{
		{ID: "sock-1", Kind: impl.ResourceSocket, Port: 9000, Digest: "d5", DependsOn: []string{"file-1"}},
		{ID: "map-1", Kind: impl.ResourceMap, Path: "/mm", Digest: "d4", DependsOn: []string{"file-1"}},
		{ID: "file-1", Kind: impl.ResourceFile, Path: "/f", Digest: "d3", DependsOn: []string{"mnt-1"}},
		{ID: "mnt-1", Kind: impl.ResourceMount, Path: "/mnt", Digest: "d2", DependsOn: []string{"ns-1"}},
		{ID: "ns-1", Kind: impl.ResourceNamespace, Path: "/ns", Digest: "d1"},
	}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	plan, err := p.Plan(img.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if plan.ImageID != img.ID || plan.TargetID != "t1" || len(plan.Conflicts) != 0 {
		t.Fatalf("plan header = %+v, want image %s target t1 without conflicts", plan, img.ID)
	}
	want := []string{"ns-1", "mnt-1", "file-1", "map-1", "sock-1"}
	if !slices.Equal(plan.Order, want) {
		t.Fatalf("plan order = %v, want %v", plan.Order, want)
	}
}

func TestPlanIsDeterministicAcrossRegistrationOrder(t *testing.T) {
	resources := []impl.Resource{
		{ID: "b-file", Kind: impl.ResourceFile, Path: "/b", Digest: "db"},
		{ID: "a-ns", Kind: impl.ResourceNamespace, Path: "/a", Digest: "da"},
		{ID: "c-mount", Kind: impl.ResourceMount, Path: "/c", Digest: "dc", DependsOn: []string{"a-ns"}},
	}
	reversed := []impl.Resource{resources[2], resources[1], resources[0]}

	first := impl.NewProcessCheckpointPlanner(plannerLimits())
	second := impl.NewProcessCheckpointPlanner(plannerLimits())
	if err := first.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess(first) failed: %v", err)
	}
	if err := second.RegisterProcess("p2", reversed); err != nil {
		t.Fatalf("RegisterProcess(second) failed: %v", err)
	}
	imgOne, err := first.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(first) failed: %v", err)
	}
	imgTwo, err := second.Capture("p2", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(second) failed: %v", err)
	}
	planOne, err := first.Plan(imgOne.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("Plan(first) failed: %v", err)
	}
	planTwo, err := second.Plan(imgTwo.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("Plan(second) failed: %v", err)
	}
	if !slices.Equal(planOne.Order, planTwo.Order) {
		t.Fatalf("plan order depends on registration order: %v vs %v", planOne.Order, planTwo.Order)
	}
	again, err := first.Plan(imgOne.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("second Plan failed: %v", err)
	}
	if !slices.Equal(again.Order, planOne.Order) {
		t.Fatalf("repeated Plan changed order: %v vs %v", again.Order, planOne.Order)
	}
}

func TestPlanRejectsUnknownImageAndBadTarget(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	if _, err := p.Plan("img-missing", impl.Target{ID: "t1"}); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("Plan unknown image error = %v, want ErrImageNotFound", err)
	}
	if err := p.RegisterProcess("p1", []impl.Resource{fileRes("r1", "/one", "d1")}); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	for _, target := range []impl.Target{{}, {ID: "   "}} {
		if _, err := p.Plan(img.ID, target); !errors.Is(err, impl.ErrBadTarget) {
			t.Fatalf("Plan(target %+v) error = %v, want ErrBadTarget", target, err)
		}
	}
	if _, err := p.Plan(img.ID, impl.Target{ID: "t1"}); err != nil {
		t.Fatalf("valid Plan failed: %v", err)
	}
}

func TestRestoreCreatesSessionsAndRejectsBadTarget(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{fileRes("r1", "/one", "d1"), fileRes("r2", "/two", "d2")}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}

	first, err := p.Restore(img.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if first.ID != "sess-1" || first.ImageID != img.ID || first.TargetID != "t1" {
		t.Fatalf("first session = %+v, want sess-1 bound to image and target", first)
	}
	second, err := p.Restore(img.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("second Restore failed: %v", err)
	}
	if second.ID != "sess-2" {
		t.Fatalf("second session id = %q, want sess-2", second.ID)
	}
	if got := p.Stats().Restores; got != 2 {
		t.Fatalf("Stats().Restores = %d, want 2", got)
	}
	if _, err := p.Restore("img-missing", impl.Target{ID: "t1"}); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("Restore unknown image error = %v, want ErrImageNotFound", err)
	}
	if _, err := p.Restore(img.ID, impl.Target{}); !errors.Is(err, impl.ErrBadTarget) {
		t.Fatalf("Restore blank target error = %v, want ErrBadTarget", err)
	}
	if got := p.Stats().Restores; got != 2 {
		t.Fatalf("Stats().Restores after rejected calls = %d, want 2", got)
	}
}

func TestVerifyReportsEmptyImage(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	if err := p.RegisterProcess("p-empty", nil); err != nil {
		t.Fatalf("RegisterProcess(empty) failed: %v", err)
	}
	empty, err := p.Capture("p-empty", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(empty) failed: %v", err)
	}
	issues, err := p.Verify(empty.ID)
	if err != nil {
		t.Fatalf("Verify(empty) failed: %v", err)
	}
	if len(issues) != 1 || issues[0].Code != impl.IssueEmptyImage {
		t.Fatalf("Verify(empty) = %+v, want one empty-image issue", issues)
	}

	if err := p.RegisterProcess("p1", []impl.Resource{fileRes("r1", "/one", "d1")}); err != nil {
		t.Fatalf("RegisterProcess(p1) failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(p1) failed: %v", err)
	}
	issues, err = p.Verify(img.ID)
	if err != nil {
		t.Fatalf("Verify(p1) failed: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("Verify(p1) = %+v, want no issues", issues)
	}
}

func TestDiffReportsAddRemoveAndChange(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	before := []impl.Resource{
		fileRes("f1", "/one", "digest-a"),
		fileRes("f2", "/two", "digest-r"),
		{ID: "m1", Kind: impl.ResourceMount, Path: "/m", Digest: "digest-m"},
	}
	after := []impl.Resource{
		fileRes("f1", "/one", "digest-b"),
		{ID: "m1", Kind: impl.ResourceMount, Path: "/m", Digest: "digest-m"},
		fileRes("f3", "/three", "digest-n"),
	}
	if err := p.RegisterProcess("p-before", before); err != nil {
		t.Fatalf("RegisterProcess(before) failed: %v", err)
	}
	if err := p.RegisterProcess("p-after", after); err != nil {
		t.Fatalf("RegisterProcess(after) failed: %v", err)
	}
	first, err := p.Capture("p-before", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(before) failed: %v", err)
	}
	second, err := p.Capture("p-after", checkpointAt)
	if err != nil {
		t.Fatalf("Capture(after) failed: %v", err)
	}

	changes, err := p.Diff(first.ID, second.ID)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	want := []impl.Change{
		{Kind: impl.ChangeChanged, ResourceID: "f1"},
		{Kind: impl.ChangeRemoved, ResourceID: "f2"},
		{Kind: impl.ChangeAdded, ResourceID: "f3"},
	}
	if len(changes) != len(want) {
		t.Fatalf("Diff returned %d changes, want %d: %+v", len(changes), len(want), changes)
	}
	for i := range want {
		if changes[i].Kind != want[i].Kind || changes[i].ResourceID != want[i].ResourceID {
			t.Fatalf("change %d = %+v, want kind %s id %s", i, changes[i], want[i].Kind, want[i].ResourceID)
		}
	}
	if same, err := p.Diff(first.ID, first.ID); err != nil || len(same) != 0 {
		t.Fatalf("Diff(image, image) = %+v, %v; want empty", same, err)
	}
	if _, err := p.Diff(first.ID, "img-missing"); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("Diff unknown image error = %v, want ErrImageNotFound", err)
	}
}

func TestConcurrentCaptureAssignsUniqueImages(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(impl.Limits{MaxResourcesPerImage: 4, MaxImages: 32})
	resources := []impl.Resource{fileRes("r1", "/one", "d1"), fileRes("r2", "/two", "d2")}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}

	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids := make(map[string]int)
	failures := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			img, err := p.Capture("p1", checkpointAt)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				return
			}
			ids[img.ID]++
		}()
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("%d concurrent captures failed", failures)
	}
	if len(ids) != workers {
		t.Fatalf("unique image ids = %d, want %d", len(ids), workers)
	}
	for id, count := range ids {
		if count != 1 {
			t.Fatalf("image id %s issued %d times, want once", id, count)
		}
	}
	if got := p.Stats().Images; got != workers {
		t.Fatalf("Stats().Images = %d, want %d", got, workers)
	}
}

func TestSnapshotLoadPreservesImagesAndCounters(t *testing.T) {
	p := impl.NewProcessCheckpointPlanner(plannerLimits())
	resources := []impl.Resource{fileRes("r1", "/one", "d1"), fileRes("r2", "/two", "d2")}
	if err := p.RegisterProcess("p1", resources); err != nil {
		t.Fatalf("RegisterProcess failed: %v", err)
	}
	img, err := p.Capture("p1", checkpointAt)
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if _, err := p.Restore(img.ID, impl.Target{ID: "t1"}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewProcessCheckpointPlanner(plannerLimits())
	if err := restored.LoadSnapshot(data); err != nil {
		t.Fatalf("LoadSnapshot failed: %v", err)
	}
	stored, err := restored.Resources(img.ID)
	if err != nil {
		t.Fatalf("Resources after load failed: %v", err)
	}
	if len(stored) != 2 || stored[0].Digest != "d1" || stored[1].Digest != "d2" {
		t.Fatalf("restored resources = %+v, want d1 then d2", stored)
	}
	st := restored.Stats()
	if st.Images != 1 || st.Restores != 1 {
		t.Fatalf("restored Stats = %+v, want 1 image and 1 restore", st)
	}
	next, err := restored.Restore(img.ID, impl.Target{ID: "t1"})
	if err != nil {
		t.Fatalf("Restore after load failed: %v", err)
	}
	if next.ID != "sess-2" {
		t.Fatalf("session id after load = %q, want sess-2", next.ID)
	}
	if err := restored.LoadSnapshot([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed LoadSnapshot error = %v, want ErrBadSnapshot", err)
	}
	if stored, err := restored.Resources(img.ID); err != nil || len(stored) != 2 {
		t.Fatalf("rejected LoadSnapshot damaged images: %+v, %v", stored, err)
	}
}
