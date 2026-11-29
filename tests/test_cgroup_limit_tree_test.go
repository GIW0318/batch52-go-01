package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-sys-virt-01"
)

func testConfig() impl.Config {
	return impl.Config{MaxDepth: 4, MaxTasksPerGroup: 2}
}

func testTree(t *testing.T) *impl.CgroupLimitTree {
	t.Helper()
	tr := impl.NewCgroupLimitTree(testConfig())
	if err := tr.Create("/a", nil); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}
	return tr
}

func TestNewTreeHasRootWithoutLimits(t *testing.T) {
	tr := impl.NewCgroupLimitTree(testConfig())

	if got, err := tr.Effective(impl.RootPath, impl.ResourceCPU); err != nil || got != 0 {
		t.Fatalf("Effective(root, cpu) = %d, %v; want 0, nil", got, err)
	}
	if got, ok := tr.Usage(impl.RootPath, impl.ResourceCPU); !ok || got != 0 {
		t.Fatalf("Usage(root, cpu) = %d, %v; want 0, true", got, ok)
	}
	st := tr.Stats()
	if st.Groups != 1 || st.Tasks != 0 || st.Charged != 0 || st.Pressured != 0 {
		t.Fatalf("fresh Stats() = %+v, want one group and zero counters", st)
	}
}

func TestCreateRejectsDuplicateAndMissingParent(t *testing.T) {
	tr := impl.NewCgroupLimitTree(testConfig())

	if err := tr.Create("/a", nil); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}
	if err := tr.Create("/a", nil); !errors.Is(err, impl.ErrGroupExists) {
		t.Fatalf("duplicate Create(/a) error = %v, want ErrGroupExists", err)
	}
	if err := tr.Create("/b/c", nil); !errors.Is(err, impl.ErrNoParent) {
		t.Fatalf("Create with missing parent error = %v, want ErrNoParent", err)
	}
	if err := tr.Create("/a/b", nil); err != nil {
		t.Fatalf("Create(/a/b) failed: %v", err)
	}
	if got := tr.Stats().Groups; got != 3 {
		t.Fatalf("Stats().Groups = %d, want 3", got)
	}
}

func TestCreateRejectsBadPathAndDepth(t *testing.T) {
	tr := impl.NewCgroupLimitTree(impl.Config{MaxDepth: 2, MaxTasksPerGroup: 2})

	if err := tr.Create("/a", nil); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}
	if err := tr.Create("/a/b", nil); err != nil {
		t.Fatalf("Create(/a/b) failed: %v", err)
	}
	if err := tr.Create("/a/b/c", nil); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("over-deep Create error = %v, want ErrDepthExceeded", err)
	}
	for _, bad := range []string{"a", "/a/", "/a//b", "/a/../b"} {
		if err := tr.Create(bad, nil); !errors.Is(err, impl.ErrInvalidPath) {
			t.Fatalf("Create(%q) error = %v, want ErrInvalidPath", bad, err)
		}
	}
}

func TestSetLimitValidatesResourceAndValue(t *testing.T) {
	tr := testTree(t)

	if err := tr.SetLimit("/a", impl.ResourceMemory, 100); err != nil {
		t.Fatalf("SetLimit(memory, 100) failed: %v", err)
	}
	if got, err := tr.Effective("/a", impl.ResourceMemory); err != nil || got != 100 {
		t.Fatalf("Effective(/a, memory) = %d, %v; want 100, nil", got, err)
	}
	if err := tr.SetLimit("/a", "gpu", 10); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("unknown resource error = %v, want ErrUnknownResource", err)
	}
	if err := tr.SetLimit("/a", impl.ResourceMemory, -1); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("negative limit error = %v, want ErrInvalidLimit", err)
	}
	if got, err := tr.Effective("/a", impl.ResourceMemory); err != nil || got != 100 {
		t.Fatalf("Effective after rejected limits = %d, %v; want 100, nil", got, err)
	}
}

func TestSetLimitZeroClearsBound(t *testing.T) {
	tr := testTree(t)

	if err := tr.SetLimit("/a", impl.ResourceCPU, 200); err != nil {
		t.Fatalf("SetLimit(cpu, 200) failed: %v", err)
	}
	if got, err := tr.Effective("/a", impl.ResourceCPU); err != nil || got != 200 {
		t.Fatalf("Effective(/a, cpu) = %d, %v; want 200, nil", got, err)
	}
	if err := tr.SetLimit("/a", impl.ResourceCPU, 0); err != nil {
		t.Fatalf("SetLimit(cpu, 0) failed: %v", err)
	}
	if got, err := tr.Effective("/a", impl.ResourceCPU); err != nil || got != 0 {
		t.Fatalf("Effective after clearing bound = %d, %v; want 0, nil", got, err)
	}
}

func TestUnknownGroupIsReported(t *testing.T) {
	tr := testTree(t)

	if _, err := tr.Effective("/missing", impl.ResourceCPU); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("Effective unknown group error = %v, want ErrGroupNotFound", err)
	}
	if err := tr.SetLimit("/missing", impl.ResourceCPU, 1); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("SetLimit unknown group error = %v, want ErrGroupNotFound", err)
	}
	if _, err := tr.Pressure("/missing"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("Pressure unknown group error = %v, want ErrGroupNotFound", err)
	}
	if got, ok := tr.Usage("/missing", impl.ResourceCPU); ok || got != 0 {
		t.Fatalf("Usage unknown group = %d, %v; want 0, false", got, ok)
	}
}

func TestChargeAddsUsageToSelfAndAncestors(t *testing.T) {
	tr := testTree(t)
	if err := tr.Create("/a/b", nil); err != nil {
		t.Fatalf("Create(/a/b) failed: %v", err)
	}

	if err := tr.Charge("/a/b", impl.ResourceCPU, 30); err != nil {
		t.Fatalf("Charge(/a/b, cpu, 30) failed: %v", err)
	}
	for _, path := range []string{"/a/b", "/a", impl.RootPath} {
		if got, ok := tr.Usage(path, impl.ResourceCPU); !ok || got != 30 {
			t.Fatalf("Usage(%s, cpu) = %d, %v; want 30, true", path, got, ok)
		}
	}
	if got := tr.Stats().Charged; got != 30 {
		t.Fatalf("Stats().Charged = %d, want 30", got)
	}
}

func TestChargeRejectsNonPositiveAmount(t *testing.T) {
	tr := testTree(t)

	for _, amount := range []int64{0, -5} {
		if err := tr.Charge("/a", impl.ResourceCPU, amount); !errors.Is(err, impl.ErrInvalidAmount) {
			t.Fatalf("Charge amount %d error = %v, want ErrInvalidAmount", amount, err)
		}
	}
	if got, ok := tr.Usage("/a", impl.ResourceCPU); !ok || got != 0 {
		t.Fatalf("Usage after rejected charges = %d, %v; want 0, true", got, ok)
	}
	st := tr.Stats()
	if st.Charged != 0 || st.Rejected != 0 {
		t.Fatalf("Stats after rejected charges = %+v, want zero charged and rejected", st)
	}
}

func TestMemoryOverLimitIsRejectedWithoutAccounting(t *testing.T) {
	tr := impl.NewCgroupLimitTree(testConfig())
	if err := tr.Create("/a", impl.Limits{impl.ResourceMemory: 100}); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}

	if err := tr.Charge("/a", impl.ResourceMemory, 60); err != nil {
		t.Fatalf("first Charge failed: %v", err)
	}
	if err := tr.Charge("/a", impl.ResourceMemory, 60); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("over-limit Charge error = %v, want ErrLimitExceeded", err)
	}
	if got, ok := tr.Usage("/a", impl.ResourceMemory); !ok || got != 60 {
		t.Fatalf("Usage after rejected charge = %d, %v; want 60, true", got, ok)
	}
	st := tr.Stats()
	if st.Charged != 60 || st.Rejected != 1 {
		t.Fatalf("Stats = %+v, want Charged 60 and Rejected 1", st)
	}
}

func TestCPUOverLimitIsChargedAndEntersPressure(t *testing.T) {
	tr := impl.NewCgroupLimitTree(testConfig())
	if err := tr.Create("/a", impl.Limits{impl.ResourceCPU: 100}); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}

	if err := tr.Charge("/a", impl.ResourceCPU, 80); err != nil {
		t.Fatalf("first Charge failed: %v", err)
	}
	if err := tr.Charge("/a", impl.ResourceCPU, 30); err != nil {
		t.Fatalf("over-limit cpu Charge must be accepted, got %v", err)
	}
	if got, ok := tr.Usage("/a", impl.ResourceCPU); !ok || got != 110 {
		t.Fatalf("Usage(/a, cpu) = %d, %v; want 110, true", got, ok)
	}
	p, err := tr.Pressure("/a")
	if err != nil {
		t.Fatalf("Pressure(/a) failed: %v", err)
	}
	if !p.Reclaiming || p.Resource != impl.ResourceCPU || p.Usage != 110 || p.Limit != 100 {
		t.Fatalf("Pressure(/a) = %+v, want reclaiming cpu 110/100", p)
	}
	if got := tr.Stats().Pressured; got != 1 {
		t.Fatalf("Stats().Pressured = %d, want 1", got)
	}
}

func TestAttachAndDetachTrackTasks(t *testing.T) {
	tr := testTree(t)
	if err := tr.Create("/b", nil); err != nil {
		t.Fatalf("Create(/b) failed: %v", err)
	}

	if err := tr.Attach("/a", "t1"); err != nil {
		t.Fatalf("Attach(t1) failed: %v", err)
	}
	if err := tr.Attach("/a", "t2"); err != nil {
		t.Fatalf("Attach(t2) failed: %v", err)
	}
	if got := tr.Stats().Tasks; got != 2 {
		t.Fatalf("Stats().Tasks = %d, want 2", got)
	}
	if err := tr.Detach("t1"); err != nil {
		t.Fatalf("Detach(t1) failed: %v", err)
	}
	if got := tr.Stats().Tasks; got != 1 {
		t.Fatalf("Stats().Tasks after Detach = %d, want 1", got)
	}
	if err := tr.Detach("t1"); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("second Detach(t1) error = %v, want ErrTaskNotFound", err)
	}
}

func TestAttachRejectsUnknownGroupBlankAndDuplicate(t *testing.T) {
	tr := testTree(t)

	if err := tr.Attach("/missing", "t1"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("Attach to missing group error = %v, want ErrGroupNotFound", err)
	}
	if err := tr.Attach("/a", "   "); !errors.Is(err, impl.ErrInvalidTask) {
		t.Fatalf("Attach blank task error = %v, want ErrInvalidTask", err)
	}
	if err := tr.Attach("/a", "t1"); err != nil {
		t.Fatalf("Attach(t1) failed: %v", err)
	}
	if err := tr.Attach("/a", "t1"); !errors.Is(err, impl.ErrTaskExists) {
		t.Fatalf("duplicate Attach error = %v, want ErrTaskExists", err)
	}
}

func TestAttachEnforcesPerGroupTaskLimit(t *testing.T) {
	tr := impl.NewCgroupLimitTree(impl.Config{MaxDepth: 4, MaxTasksPerGroup: 2})
	if err := tr.Create("/a", nil); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}

	if err := tr.Attach("/a", "t1"); err != nil {
		t.Fatalf("Attach(t1) failed: %v", err)
	}
	if err := tr.Attach("/a", "t2"); err != nil {
		t.Fatalf("Attach(t2) failed: %v", err)
	}
	if err := tr.Attach("/a", "t3"); !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("third Attach error = %v, want ErrTaskLimit", err)
	}
	if got := tr.Stats().Tasks; got != 2 {
		t.Fatalf("Stats().Tasks = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	tr := impl.NewCgroupLimitTree(impl.Config{MaxDepth: 4, MaxTasksPerGroup: 2})
	if err := tr.Create("/a", impl.Limits{impl.ResourceMemory: 100}); err != nil {
		t.Fatalf("Create(/a) failed: %v", err)
	}
	if err := tr.Attach("/a", "t1"); err != nil {
		t.Fatalf("Attach(t1) failed: %v", err)
	}
	if err := tr.Charge("/a", impl.ResourceMemory, 40); err != nil {
		t.Fatalf("Charge failed: %v", err)
	}
	data, err := tr.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewCgroupLimitTree(impl.Config{MaxDepth: 4, MaxTasksPerGroup: 2})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got, err := restored.Effective("/a", impl.ResourceMemory); err != nil || got != 100 {
		t.Fatalf("restored Effective = %d, %v; want 100, nil", got, err)
	}
	if got, ok := restored.Usage("/a", impl.ResourceMemory); !ok || got != 40 {
		t.Fatalf("restored Usage = %d, %v; want 40, true", got, ok)
	}
	st := restored.Stats()
	if st.Groups != 2 || st.Tasks != 1 || st.Charged != 40 {
		t.Fatalf("restored Stats = %+v, want 2 groups, 1 task, 40 charged", st)
	}
	if err := restored.Charge("/a", impl.ResourceMemory, 70); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("Charge after restore error = %v, want ErrLimitExceeded", err)
	}
	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if got, err := restored.Effective("/a", impl.ResourceMemory); err != nil || got != 100 {
		t.Fatalf("Effective after rejected Restore = %d, %v; want 100, nil", got, err)
	}
}

func TestConcurrentChargeIsExact(t *testing.T) {
	tr := testTree(t)

	const workers = 32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = tr.Charge("/a", impl.ResourceCPU, 10)
		}()
	}
	wg.Wait()

	for _, path := range []string{"/a", impl.RootPath} {
		if got, ok := tr.Usage(path, impl.ResourceCPU); !ok || got != workers*10 {
			t.Fatalf("Usage(%s, cpu) after concurrent charges = %d, %v; want %d, true", path, got, ok, workers*10)
		}
	}
	st := tr.Stats()
	if st.Charged != workers*10 || st.Rejected != 0 {
		t.Fatalf("Stats after concurrent charges = %+v, want Charged %d and Rejected 0", st, workers*10)
	}
}
