package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-analysis-03"
)

var pruneBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func rangePart(id string, min, max, version int64) impl.Partition {
	return impl.Partition{ID: id, Kind: impl.KindRange, Min: min, Max: max, Version: version}
}

func registerWithStats(t *testing.T, e *impl.PartitionPruneEvaluator, p impl.Partition) {
	t.Helper()
	if err := e.Register(p); err != nil {
		t.Fatalf("Register(%s) failed: %v", p.ID, err)
	}
	if err := e.UpdateStats(p.ID, impl.PartitionStats{Version: p.Version, RowCount: 100}); err != nil {
		t.Fatalf("UpdateStats(%s) failed: %v", p.ID, err)
	}
}

func pruneOf(t *testing.T, e *impl.PartitionPruneEvaluator, pred impl.Predicate) impl.Result {
	t.Helper()
	plan, err := e.Build(pred)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	res, err := e.Prune(plan)
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	return res
}

func only(t *testing.T, got []string, want string) {
	t.Helper()
	if len(got) != 1 || got[0] != want {
		t.Fatalf("partition set = %v, want [%s]", got, want)
	}
}

func TestRegisterRejectsInvalidPartition(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()

	if err := e.Register(impl.Partition{Kind: impl.KindRange}); !errors.Is(err, impl.ErrInvalidPartition) {
		t.Fatalf("blank id error = %v, want ErrInvalidPartition", err)
	}
	if err := e.Register(impl.Partition{ID: "p", Kind: 9}); !errors.Is(err, impl.ErrInvalidPartition) {
		t.Fatalf("bad kind error = %v, want ErrInvalidPartition", err)
	}
	if err := e.Register(impl.Partition{ID: "p", Kind: impl.KindRange, Min: 10, Max: 1}); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("inverted range error = %v, want ErrInvalidRange", err)
	}
	if err := e.Register(impl.Partition{ID: "p", Kind: impl.KindList}); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("empty list error = %v, want ErrInvalidList", err)
	}
	if got := e.Stats().Partitions; got != 0 {
		t.Fatalf("Partitions after rejected registrations = %d, want 0", got)
	}
}

func TestRegisterRejectsDuplicateID(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	if err := e.Register(rangePart("p1", 0, 10, 1)); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := e.Register(rangePart("p1", 20, 30, 1)); !errors.Is(err, impl.ErrDuplicatePartition) {
		t.Fatalf("duplicate error = %v, want ErrDuplicatePartition", err)
	}
	if got := e.Stats().Partitions; got != 1 {
		t.Fatalf("Partitions = %d, want 1", got)
	}
}

func TestRegisterEnforcesPartitionLimit(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	if got := e.Stats().MaxPartitions; got != impl.DefaultMaxPartitions {
		t.Fatalf("default MaxPartitions = %d, want %d", got, impl.DefaultMaxPartitions)
	}
	if err := e.SetMaxPartitions(2); err != nil {
		t.Fatalf("SetMaxPartitions failed: %v", err)
	}
	if err := e.Register(rangePart("p1", 0, 10, 1)); err != nil {
		t.Fatalf("Register(p1) failed: %v", err)
	}
	if err := e.Register(rangePart("p2", 20, 30, 1)); err != nil {
		t.Fatalf("Register(p2) failed: %v", err)
	}
	if err := e.Register(rangePart("p3", 40, 50, 1)); !errors.Is(err, impl.ErrPartitionLimit) {
		t.Fatalf("third registration error = %v, want ErrPartitionLimit", err)
	}
	if err := e.SetMaxPartitions(0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetMaxPartitions(0) error = %v, want ErrInvalidCapacity", err)
	}
}

func TestBuildRejectsEmptyPredicate(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()

	if _, err := e.Build(impl.Predicate{}); !errors.Is(err, impl.ErrEmptyPredicate) {
		t.Fatalf("Build(zero) error = %v, want ErrEmptyPredicate", err)
	}
	if got := e.Stats().PlansBuilt; got != 0 {
		t.Fatalf("PlansBuilt = %d, want 0", got)
	}
}

func TestBuildRejectsUnknownOperator(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()

	if _, err := e.Build(impl.Predicate{Op: 42}); !errors.Is(err, impl.ErrUnknownOp) {
		t.Fatalf("unknown op error = %v, want ErrUnknownOp", err)
	}
	if _, err := e.Build(impl.Predicate{Op: impl.OpNot}); !errors.Is(err, impl.ErrBadPredicate) {
		t.Fatalf("OpNot without child error = %v, want ErrBadPredicate", err)
	}
	badNot := impl.Predicate{Op: impl.OpNot, Children: []impl.Predicate{
		{Op: impl.OpIsNull},
		{Op: impl.OpIsNull},
	}}
	if _, err := e.Build(badNot); !errors.Is(err, impl.ErrBadPredicate) {
		t.Fatalf("OpNot with two children error = %v, want ErrBadPredicate", err)
	}
	if _, err := e.Build(impl.Predicate{Op: impl.OpAnd}); !errors.Is(err, impl.ErrBadPredicate) {
		t.Fatalf("empty OpAnd error = %v, want ErrBadPredicate", err)
	}
}

func TestPruneRangeEqualityAndOutsideValue(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))

	hit := pruneOf(t, e, impl.Predicate{Op: impl.OpEq, Value: 50})
	only(t, hit.Scan, "p1")
	if hit.Total != 1 || len(hit.Prune) != 0 {
		t.Fatalf("hit result = %+v, want single scan", hit)
	}

	miss := pruneOf(t, e, impl.Predicate{Op: impl.OpEq, Value: 200})
	only(t, miss.Prune, "p1")
	if miss.Total != 1 || len(miss.Scan) != 0 {
		t.Fatalf("miss result = %+v, want single prune", miss)
	}
}

func TestPruneRangeClosedBoundaries(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))
	registerWithStats(t, e, rangePart("p2", 101, 200, 1))

	eq100 := pruneOf(t, e, impl.Predicate{Op: impl.OpEq, Value: 100})
	only(t, eq100.Scan, "p1")
	only(t, eq100.Prune, "p2")

	gt100 := pruneOf(t, e, impl.Predicate{Op: impl.OpGt, Value: 100})
	only(t, gt100.Prune, "p1")
	only(t, gt100.Scan, "p2")

	le100 := pruneOf(t, e, impl.Predicate{Op: impl.OpLe, Value: 100})
	only(t, le100.Scan, "p1")
	only(t, le100.Prune, "p2")
}

func TestPruneListIntersection(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, impl.Partition{ID: "pl", Kind: impl.KindList, Values: []int64{5, 9}, Version: 1})

	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpEq, Value: 9}).Scan, "pl")
	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpEq, Value: 7}).Prune, "pl")
	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpLt, Value: 6}).Scan, "pl")
	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpGe, Value: 10}).Prune, "pl")
}

func TestAndPrunesWhenAnyChildPrunes(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))

	inside := impl.Predicate{Op: impl.OpAnd, Children: []impl.Predicate{
		{Op: impl.OpGe, Value: 10},
		{Op: impl.OpLe, Value: 50},
	}}
	only(t, pruneOf(t, e, inside).Scan, "p1")

	outside := impl.Predicate{Op: impl.OpAnd, Children: []impl.Predicate{
		{Op: impl.OpGe, Value: 200},
		{Op: impl.OpLe, Value: 300},
	}}
	only(t, pruneOf(t, e, outside).Prune, "p1")
}

func TestOrPrunesOnlyWhenAllBranchesPrune(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))

	allOutside := impl.Predicate{Op: impl.OpOr, Children: []impl.Predicate{
		{Op: impl.OpEq, Value: 200},
		{Op: impl.OpEq, Value: 300},
	}}
	only(t, pruneOf(t, e, allOutside).Prune, "p1")

	allInside := impl.Predicate{Op: impl.OpOr, Children: []impl.Predicate{
		{Op: impl.OpEq, Value: 20},
		{Op: impl.OpEq, Value: 30},
	}}
	only(t, pruneOf(t, e, allInside).Scan, "p1")
}

func TestNotInvertsDecision(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))

	alwaysTrue := impl.Predicate{Op: impl.OpNot, Children: []impl.Predicate{
		{Op: impl.OpGe, Value: -10},
	}}
	only(t, pruneOf(t, e, alwaysTrue).Prune, "p1")

	notOutside := impl.Predicate{Op: impl.OpNot, Children: []impl.Predicate{
		{Op: impl.OpEq, Value: 500},
	}}
	only(t, pruneOf(t, e, notOutside).Scan, "p1")
}

func TestNullPartitionMatchedByIsNullOnly(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, impl.Partition{ID: "pn", Kind: impl.KindNull, Version: 1})

	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpIsNull}).Scan, "pn")
	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpIsNotNull}).Prune, "pn")
}

func TestPruneReportsEveryPartitionOnce(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p-a", 0, 10, 1))
	registerWithStats(t, e, rangePart("p-b", 20, 30, 1))
	registerWithStats(t, e, rangePart("p-c", 40, 50, 1))
	registerWithStats(t, e, impl.Partition{ID: "p-d", Kind: impl.KindList, Values: []int64{99}, Version: 1})

	pred := impl.Predicate{Op: impl.OpGe, Value: 20}
	plan, err := e.Build(pred)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				res, err := e.Prune(plan)
				if err != nil {
					t.Errorf("Prune failed: %v", err)
					return
				}
				if res.Total != 4 {
					t.Errorf("Total = %d, want 4", res.Total)
					return
				}
				if len(res.Scan)+len(res.Prune)+len(res.Uncertain) != 4 {
					t.Errorf("result buckets = %+v, want 4 partitions", res)
					return
				}
				if len(res.Prune) != 1 || res.Prune[0] != "p-a" {
					t.Errorf("pruned = %v, want [p-a]", res.Prune)
					return
				}
				if len(res.Scan) != 3 || res.Scan[0] != "p-b" || res.Scan[1] != "p-c" || res.Scan[2] != "p-d" {
					t.Errorf("scanned = %v, want [p-b p-c p-d]", res.Scan)
					return
				}
			}
		}()
	}
	wg.Wait()

	if got := e.Stats().Pruned; got != 40 {
		t.Fatalf("Pruned counter = %d, want 40", got)
	}

	decisions, err := e.Explain(plan)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(decisions) != 4 || decisions[0].PartitionID != "p-a" || decisions[0].Action != impl.ActionPrune {
		t.Fatalf("decisions = %+v, want p-a pruned first", decisions)
	}
}

func TestExpireRemovesOldPartitions(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	old := rangePart("old", 0, 10, 1)
	old.CreatedAt = pruneBase
	fresh := rangePart("fresh", 20, 30, 1)
	fresh.CreatedAt = pruneBase.Add(time.Hour)
	registerWithStats(t, e, old)
	registerWithStats(t, e, fresh)

	if got := e.Expire(pruneBase.Add(time.Hour)); got != 1 {
		t.Fatalf("Expire returned %d, want 1", got)
	}
	if got := e.Stats().Partitions; got != 1 {
		t.Fatalf("Partitions after expire = %d, want 1", got)
	}
	only(t, pruneOf(t, e, impl.Predicate{Op: impl.OpGe, Value: 0}).Scan, "fresh")
	if got := e.Stats().Expired; got != 1 {
		t.Fatalf("Expired counter = %d, want 1", got)
	}
}

func TestSnapshotRestoreRoundTripAndRejectsCorruption(t *testing.T) {
	e := impl.NewPartitionPruneEvaluator()
	registerWithStats(t, e, rangePart("p1", 0, 100, 1))
	registerWithStats(t, e, impl.Partition{ID: "pn", Kind: impl.KindNull, Version: 2})

	payload, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	registerWithStats(t, e, rangePart("p2", 200, 300, 1))
	if got := e.Stats().Partitions; got != 3 {
		t.Fatalf("Partitions before restore = %d, want 3", got)
	}

	if err := e.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := e.Stats().Partitions; got != 2 {
		t.Fatalf("Partitions after restore = %d, want 2", got)
	}
	res := pruneOf(t, e, impl.Predicate{Op: impl.OpIsNull})
	only(t, res.Scan, "pn")
	only(t, res.Prune, "p1")

	if err := e.Restore([]byte("<xml/>")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := e.Stats().Partitions; got != 2 {
		t.Fatalf("Partitions after rejected restore = %d, want 2", got)
	}
}
