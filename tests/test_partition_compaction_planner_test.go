package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-data-analysis2-05"
)

func compactionPlanner(t *testing.T) *impl.PartitionCompactionPlanner {
	t.Helper()
	p := impl.NewPartitionCompactionPlanner()
	if err := p.RegisterPartition(impl.Partition{Name: "orders"}); err != nil {
		t.Fatalf("RegisterPartition(orders) failed: %v", err)
	}
	if err := p.SetTargetSize(100); err != nil {
		t.Fatalf("SetTargetSize(100) failed: %v", err)
	}
	return p
}

func addCompactionFile(t *testing.T, p *impl.PartitionCompactionPlanner, id string, size int64) {
	t.Helper()
	if err := p.AddFile(impl.FileMeta{ID: impl.FileID(id), Partition: "orders", Size: size}); err != nil {
		t.Fatalf("AddFile(%s) failed: %v", id, err)
	}
}

func mustCompactionPlan(t *testing.T, p *impl.PartitionCompactionPlanner, budget impl.Budget) impl.Plan {
	t.Helper()
	plan, err := p.Plan("orders", budget)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	return plan
}

func TestRegisterPartitionRejectsDuplicateAndBlank(t *testing.T) {
	p := compactionPlanner(t)
	if err := p.RegisterPartition(impl.Partition{Name: "orders"}); !errors.Is(err, impl.ErrPartitionExists) {
		t.Fatalf("duplicate partition error = %v, want ErrPartitionExists", err)
	}
	if err := p.RegisterPartition(impl.Partition{Name: "  "}); !errors.Is(err, impl.ErrInvalidPartition) {
		t.Fatalf("blank partition error = %v, want ErrInvalidPartition", err)
	}
}

func TestAddFileValidatesPartitionSizeAndDuplicates(t *testing.T) {
	p := compactionPlanner(t)
	if err := p.AddFile(impl.FileMeta{ID: "f0", Partition: "ghost", Size: 10}); !errors.Is(err, impl.ErrUnknownPartition) {
		t.Fatalf("unknown partition error = %v, want ErrUnknownPartition", err)
	}
	if err := p.AddFile(impl.FileMeta{ID: "f0", Partition: "orders", Size: 0}); !errors.Is(err, impl.ErrInvalidFileSize) {
		t.Fatalf("zero size error = %v, want ErrInvalidFileSize", err)
	}
	addCompactionFile(t, p, "f1", 40)
	if err := p.AddFile(impl.FileMeta{ID: "f1", Partition: "orders", Size: 50}); !errors.Is(err, impl.ErrDuplicateFile) {
		t.Fatalf("duplicate file error = %v, want ErrDuplicateFile", err)
	}
}

func TestRemoveFileDropsFromPlanCandidates(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	before := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})
	if len(before.Groups) != 2 {
		t.Fatalf("groups before remove = %d, want 2", len(before.Groups))
	}
	if err := p.RemoveFile("f2"); err != nil {
		t.Fatalf("RemoveFile(f2) failed: %v", err)
	}
	after := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})
	if len(after.Groups) != 1 || after.Files != 2 {
		t.Fatalf("plan after remove = %d groups %d files, want 1 and 2", len(after.Groups), after.Files)
	}
	if err := p.RemoveFile("f9"); !errors.Is(err, impl.ErrUnknownFile) {
		t.Fatalf("removing unknown file error = %v, want ErrUnknownFile", err)
	}
}

func TestPlanPacksSmallFilesUpToTarget(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})

	if len(plan.Groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(plan.Groups))
	}
	if len(plan.Groups[0].Files) != 2 || plan.Groups[0].Size != 80 {
		t.Fatalf("groups[0] = %+v, want two files of total 80", plan.Groups[0])
	}
	if plan.Groups[0].Files[0] != "f1" || plan.Groups[0].Files[1] != "f2" {
		t.Fatalf("groups[0].Files = %v, want [f1 f2]", plan.Groups[0].Files)
	}
	if len(plan.Groups[1].Files) != 1 || plan.Groups[1].Files[0] != "f3" || plan.Groups[1].Size != 40 {
		t.Fatalf("groups[1] = %+v, want [f3] size 40", plan.Groups[1])
	}
	if plan.Files != 3 || plan.Bytes != 120 {
		t.Fatalf("plan totals = files %d bytes %d, want 3 and 120", plan.Files, plan.Bytes)
	}
}

func TestPlanRespectsByteBudgetAndMarksUncovered(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 80, MaxFiles: 10})

	if len(plan.Groups) != 1 || plan.Bytes != 80 {
		t.Fatalf("byte budget plan = %d groups %d bytes, want 1 and 80", len(plan.Groups), plan.Bytes)
	}
	if len(plan.Uncovered) != 1 || plan.Uncovered[0] != "f3" {
		t.Fatalf("uncovered = %v, want [f3]", plan.Uncovered)
	}
}

func TestPlanRespectsFileCountBudget(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 2})

	if plan.Files != 2 || len(plan.Groups) != 1 {
		t.Fatalf("file budget plan = %d files %d groups, want 2 and 1", plan.Files, len(plan.Groups))
	}
	if len(plan.Uncovered) != 1 || plan.Uncovered[0] != "f3" {
		t.Fatalf("uncovered = %v, want [f3]", plan.Uncovered)
	}
}

func TestPlanRejectsInvalidBudget(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	if _, err := p.Plan("orders", impl.Budget{MaxBytes: 0, MaxFiles: 10}); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("zero byte budget error = %v, want ErrInvalidBudget", err)
	}
	if _, err := p.Plan("orders", impl.Budget{MaxBytes: 1000, MaxFiles: 0}); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("zero file budget error = %v, want ErrInvalidBudget", err)
	}
}

func TestPlanRejectsEmptyPartition(t *testing.T) {
	p := compactionPlanner(t)
	if _, err := p.Plan("orders", impl.Budget{MaxBytes: 1000, MaxFiles: 10}); !errors.Is(err, impl.ErrNoFiles) {
		t.Fatalf("empty partition plan error = %v, want ErrNoFiles", err)
	}
}

func TestApplyMergesGroupsAndBumpsGeneration(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})

	result, err := p.Apply(plan.ID)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !result.Applied {
		t.Fatalf("Apply result not marked applied: %+v", result)
	}
	if result.Groups != 2 || result.FilesBefore != 3 || result.FilesAfter != 2 {
		t.Fatalf("result = %+v, want groups 2 before 3 after 2", result)
	}
	if result.Generation != 1 {
		t.Fatalf("result generation = %d, want 1", result.Generation)
	}
	gen, err := p.Generation("orders")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("partition generation = %d, want 1", gen)
	}
}

func TestApplyIsIdempotentForSamePlanID(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})
	first, err := p.Apply(plan.ID)
	if err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	second, err := p.Apply(plan.ID)
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if second != first {
		t.Fatalf("second Apply = %+v, want identical to first %+v", second, first)
	}
	gen, err := p.Generation("orders")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("generation after repeated apply = %d, want 1", gen)
	}
}

func TestApplyRejectsUnknownPlan(t *testing.T) {
	p := compactionPlanner(t)
	if _, err := p.Apply("plan-404"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("unknown plan error = %v, want ErrPlanNotFound", err)
	}
}

func TestCancelPreventsApply(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})
	if err := p.Cancel(plan.ID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if err := p.Cancel(plan.ID); err != nil {
		t.Fatalf("second Cancel failed: %v", err)
	}
	if _, err := p.Apply(plan.ID); !errors.Is(err, impl.ErrPlanCancelled) {
		t.Fatalf("Apply cancelled plan error = %v, want ErrPlanCancelled", err)
	}
	gen, err := p.Generation("orders")
	if err != nil {
		t.Fatalf("Generation failed: %v", err)
	}
	if gen != 0 {
		t.Fatalf("generation after cancelled plan = %d, want 0", gen)
	}
}

func TestReadersCountAndCap(t *testing.T) {
	p := compactionPlanner(t)
	if err := p.RegisterPartition(impl.Partition{Name: "idle"}); err != nil {
		t.Fatalf("RegisterPartition(idle) failed: %v", err)
	}
	for i := 0; i < impl.MaxReaders; i++ {
		if err := p.OpenReader("orders"); err != nil {
			t.Fatalf("OpenReader(%d) failed: %v", i, err)
		}
	}
	if err := p.OpenReader("orders"); !errors.Is(err, impl.ErrReaderLimit) {
		t.Fatalf("OpenReader beyond cap error = %v, want ErrReaderLimit", err)
	}
	count, err := p.Readers("orders")
	if err != nil {
		t.Fatalf("Readers failed: %v", err)
	}
	if count != impl.MaxReaders {
		t.Fatalf("readers = %d, want %d", count, impl.MaxReaders)
	}
	if err := p.CloseReader("orders"); err != nil {
		t.Fatalf("CloseReader failed: %v", err)
	}
	count, err = p.Readers("orders")
	if err != nil {
		t.Fatalf("Readers after close failed: %v", err)
	}
	if count != impl.MaxReaders-1 {
		t.Fatalf("readers after close = %d, want %d", count, impl.MaxReaders-1)
	}
	if err := p.CloseReader("idle"); !errors.Is(err, impl.ErrNoReaders) {
		t.Fatalf("CloseReader on idle partition error = %v, want ErrNoReaders", err)
	}
}

func TestSetTargetSizeRejectsNonPositive(t *testing.T) {
	p := compactionPlanner(t)
	if err := p.SetTargetSize(0); !errors.Is(err, impl.ErrInvalidTargetSize) {
		t.Fatalf("target size 0 error = %v, want ErrInvalidTargetSize", err)
	}
	if err := p.SetTargetSize(-5); !errors.Is(err, impl.ErrInvalidTargetSize) {
		t.Fatalf("negative target size error = %v, want ErrInvalidTargetSize", err)
	}
}

func TestSnapshotRestoreKeepsGenerationAndPendingPlan(t *testing.T) {
	p := compactionPlanner(t)
	addCompactionFile(t, p, "f1", 40)
	addCompactionFile(t, p, "f2", 40)
	addCompactionFile(t, p, "f3", 40)
	plan := mustCompactionPlan(t, p, impl.Budget{MaxBytes: 1000, MaxFiles: 10})
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewPartitionCompactionPlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	gen, err := restored.Generation("orders")
	if err != nil {
		t.Fatalf("Generation after restore failed: %v", err)
	}
	if gen != 0 {
		t.Fatalf("restored generation = %d, want 0", gen)
	}
	result, err := restored.Apply(plan.ID)
	if err != nil {
		t.Fatalf("Apply restored pending plan failed: %v", err)
	}
	if !result.Applied || result.Generation != 1 {
		t.Fatalf("restored apply result = %+v, want applied at generation 1", result)
	}
	if err := restored.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty payload error = %v, want ErrBadSnapshot", err)
	}
}
