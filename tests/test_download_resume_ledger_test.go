package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch52-go-data-crawl2-04"
)

var (
	sum256 = strings.Repeat("a", 64)
	sum128 = strings.Repeat("b", 32)
)

func newLedger(t *testing.T) *impl.DownloadResumeLedger {
	t.Helper()
	return impl.NewDownloadResumeLedger(impl.Config{MaxTasks: 3, MaxRanges: 4, MaxSize: 1 << 20})
}

func openTask(t *testing.T, l *impl.DownloadResumeLedger, id, path, sum string) impl.Task {
	t.Helper()
	task, err := l.Open(id, "https://cdn.example/"+path, 10, sum)
	if err != nil {
		t.Fatalf("Open(%s) failed: %v", id, err)
	}
	return task
}

func TestOpenRejectsBlankFields(t *testing.T) {
	l := newLedger(t)

	if _, err := l.Open("", "https://cdn.example/a.bin", 10, sum256); !errors.Is(err, impl.ErrInvalidTask) {
		t.Fatalf("blank task id error = %v, want ErrInvalidTask", err)
	}
	if _, err := l.Open("t1", "   ", 10, sum256); !errors.Is(err, impl.ErrInvalidTask) {
		t.Fatalf("blank url error = %v, want ErrInvalidTask", err)
	}
	if _, err := l.Open("t1", "https://cdn.example", 10, sum256); !errors.Is(err, impl.ErrInvalidTask) {
		t.Fatalf("url without path error = %v, want ErrInvalidTask", err)
	}
}

func TestOpenRejectsInvalidSizeAndSum(t *testing.T) {
	l := newLedger(t)

	if _, err := l.Open("t1", "https://cdn.example/a.bin", 0, sum256); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("zero size error = %v, want ErrInvalidSize", err)
	}
	if _, err := l.Open("t1", "https://cdn.example/a.bin", (1<<20)+1, sum256); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("oversized error = %v, want ErrInvalidSize", err)
	}
	if _, err := l.Open("t1", "https://cdn.example/a.bin", 10, "zz"+strings.Repeat("a", 62)); !errors.Is(err, impl.ErrInvalidSum) {
		t.Fatalf("non-hex checksum error = %v, want ErrInvalidSum", err)
	}
	if _, err := l.Open("t1", "https://cdn.example/a.bin", 10, strings.Repeat("a", 48)); !errors.Is(err, impl.ErrInvalidSum) {
		t.Fatalf("unsupported checksum length error = %v, want ErrInvalidSum", err)
	}
}

func TestOpenRejectsDuplicateAndBusyPath(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)

	if _, err := l.Open("t1", "https://cdn.example/a.bin", 10, sum256); !errors.Is(err, impl.ErrTaskExists) {
		t.Fatalf("duplicate task error = %v, want ErrTaskExists", err)
	}
	if _, err := l.Open("t2", "https://cdn.example/a.bin", 10, sum256); !errors.Is(err, impl.ErrPathBusy) {
		t.Fatalf("busy path error = %v, want ErrPathBusy", err)
	}
	task := openTask(t, l, "t2", "b.bin", sum256)
	if task.Path != "/b.bin" {
		t.Fatalf("task path = %q, want /b.bin", task.Path)
	}
}

func TestOpenEnforcesTaskLimit(t *testing.T) {
	l := newLedger(t)

	openTask(t, l, "t1", "a.bin", sum256)
	openTask(t, l, "t2", "b.bin", sum256)
	openTask(t, l, "t3", "c.bin", sum256)
	if _, err := l.Open("t4", "https://cdn.example/d.bin", 10, sum256); !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("fourth task error = %v, want ErrTaskLimit", err)
	}
}

func TestPlanSplitsRangesDeterministically(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)

	plan, err := l.Plan("t1", 3)
	if err != nil {
		t.Fatalf("Plan(3) failed: %v", err)
	}
	want := []impl.Range{{Start: 0, End: 3}, {Start: 4, End: 6}, {Start: 7, End: 9}}
	if len(plan) != len(want) {
		t.Fatalf("Plan(3) = %+v, want %+v", plan, want)
	}
	for i := range want {
		if plan[i] != want[i] {
			t.Fatalf("Plan(3)[%d] = %+v, want %+v", i, plan[i], want[i])
		}
	}

	plan4, err := l.Plan("t1", 4)
	if err != nil {
		t.Fatalf("Plan(4) failed: %v", err)
	}
	want4 := []impl.Range{{Start: 0, End: 2}, {Start: 3, End: 5}, {Start: 6, End: 7}, {Start: 8, End: 9}}
	if len(plan4) != len(want4) {
		t.Fatalf("Plan(4) = %+v, want %+v", plan4, want4)
	}
	for i := range want4 {
		if plan4[i] != want4[i] {
			t.Fatalf("Plan(4)[%d] = %+v, want %+v", i, plan4[i], want4[i])
		}
	}
}

func TestPlanWholeFileClearsRanges(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum256); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	plan, err := l.Plan("t1", 0)
	if err != nil {
		t.Fatalf("Plan(0) failed: %v", err)
	}
	if len(plan) != 1 || plan[0] != (impl.Range{Start: 0, End: 9}) {
		t.Fatalf("whole-file plan = %+v, want single [0,9]", plan)
	}
	if got := l.Stats(); got.Ranges != 0 || got.Bytes != 0 {
		t.Fatalf("stats after whole-file plan = %+v, want Ranges=0 Bytes=0", got)
	}
	missing, err := l.Missing("t1")
	if err != nil {
		t.Fatalf("Missing failed: %v", err)
	}
	if len(missing) != 1 || missing[0] != (impl.Range{Start: 0, End: 9}) {
		t.Fatalf("missing after whole-file plan = %+v, want [0,9]", missing)
	}
	if _, err := l.Plan("t1", -1); !errors.Is(err, impl.ErrInvalidParts) {
		t.Fatalf("negative parts error = %v, want ErrInvalidParts", err)
	}
	if _, err := l.Plan("t1", 5); !errors.Is(err, impl.ErrRangeLimit) {
		t.Fatalf("too many parts error = %v, want ErrRangeLimit", err)
	}
}

func TestCommitAccountsBytesAndIsIdempotent(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)

	first := impl.Range{Start: 0, End: 3}
	if err := l.Commit("t1", first, sum256); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	stats := l.Stats()
	if stats.Bytes != 4 || stats.Ranges != 1 || stats.Commits != 1 {
		t.Fatalf("stats after first commit = %+v, want Bytes=4 Ranges=1 Commits=1", stats)
	}

	if err := l.Commit("t1", first, sum256); err != nil {
		t.Fatalf("idempotent commit failed: %v", err)
	}
	stats = l.Stats()
	if stats.Bytes != 4 || stats.Ranges != 1 || stats.Commits != 1 {
		t.Fatalf("stats after duplicate commit = %+v, want unchanged ledger", stats)
	}
	if stats.Duplicates != 1 {
		t.Fatalf("Stats().Duplicates = %d, want 1", stats.Duplicates)
	}
}

func TestCommitRejectsOutOfBoundsAndMalformedDigest(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)

	if err := l.Commit("t1", impl.Range{Start: 5, End: 4}, sum256); !errors.Is(err, impl.ErrBadRange) {
		t.Fatalf("inverted range error = %v, want ErrBadRange", err)
	}
	if err := l.Commit("t1", impl.Range{Start: -1, End: 2}, sum256); !errors.Is(err, impl.ErrBadRange) {
		t.Fatalf("negative start error = %v, want ErrBadRange", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 0, End: 10}, sum256); !errors.Is(err, impl.ErrBadRange) {
		t.Fatalf("past end error = %v, want ErrBadRange", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum128); !errors.Is(err, impl.ErrBadDigest) {
		t.Fatalf("wrong digest length error = %v, want ErrBadDigest", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, "zz"+strings.Repeat("a", 62)); !errors.Is(err, impl.ErrBadDigest) {
		t.Fatalf("non-hex digest error = %v, want ErrBadDigest", err)
	}
}

func TestCommitRejectsOverlappingRange(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)

	if err := l.Commit("t1", impl.Range{Start: 0, End: 4}, sum256); err != nil {
		t.Fatalf("first commit failed: %v", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 3, End: 6}, sum256); !errors.Is(err, impl.ErrRangeOverlap) {
		t.Fatalf("overlap error = %v, want ErrRangeOverlap", err)
	}
	if got := l.Stats().Ranges; got != 1 {
		t.Fatalf("Stats().Ranges = %d, want 1", got)
	}
	if err := l.Commit("t1", impl.Range{Start: 5, End: 7}, sum256); err != nil {
		t.Fatalf("adjacent commit failed: %v", err)
	}
}

func TestMissingMergesAdjacentGaps(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 1}, sum256); err != nil {
		t.Fatalf("commit [0,1] failed: %v", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 4, End: 5}, sum256); err != nil {
		t.Fatalf("commit [4,5] failed: %v", err)
	}

	missing, err := l.Missing("t1")
	if err != nil {
		t.Fatalf("Missing failed: %v", err)
	}
	want := []impl.Range{{Start: 2, End: 3}, {Start: 6, End: 9}}
	if len(missing) != len(want) {
		t.Fatalf("Missing = %+v, want %+v", missing, want)
	}
	for i := range want {
		if missing[i] != want[i] {
			t.Fatalf("Missing[%d] = %+v, want %+v", i, missing[i], want[i])
		}
	}
}

func TestMissingAfterFullCoverageIsEmpty(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 4}, sum256); err != nil {
		t.Fatalf("commit [0,4] failed: %v", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 5, End: 9}, sum256); err != nil {
		t.Fatalf("commit [5,9] failed: %v", err)
	}

	missing, err := l.Missing("t1")
	if err != nil {
		t.Fatalf("Missing failed: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("Missing = %+v, want empty", missing)
	}
	result, err := l.Verify("t1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !result.Complete || result.Bytes != 10 || result.Ranges != 2 {
		t.Fatalf("verify result = %+v, want complete with 10 bytes in 2 ranges", result)
	}
	if got := l.Stats().Complete; got != 1 {
		t.Fatalf("Stats().Complete = %d, want 1", got)
	}
}

func TestSwitchMirrorKeepsRangesAndChangesAlgo(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum256); err != nil {
		t.Fatalf("commit on first mirror failed: %v", err)
	}

	if err := l.SwitchMirror("t1", "https://mirror2.example/a.bin?algo=md5"); err != nil {
		t.Fatalf("SwitchMirror failed: %v", err)
	}
	if got := l.Stats().Mirrors; got != 2 {
		t.Fatalf("Stats().Mirrors = %d, want 2", got)
	}
	if err := l.Commit("t1", impl.Range{Start: 4, End: 7}, sum128); err != nil {
		t.Fatalf("commit under md5 mirror failed: %v", err)
	}
	if err := l.Commit("t1", impl.Range{Start: 8, End: 9}, sum256); !errors.Is(err, impl.ErrBadDigest) {
		t.Fatalf("sha256 digest under md5 mirror error = %v, want ErrBadDigest", err)
	}
	missing, err := l.Missing("t1")
	if err != nil {
		t.Fatalf("Missing failed: %v", err)
	}
	if len(missing) != 1 || missing[0] != (impl.Range{Start: 8, End: 9}) {
		t.Fatalf("Missing after mirror switch = %+v, want [8,9]", missing)
	}
	if err := l.SwitchMirror("t1", "https://mirror3.example/a.bin?algo=sha1"); !errors.Is(err, impl.ErrBadAlgo) {
		t.Fatalf("bad algorithm error = %v, want ErrBadAlgo", err)
	}
}

func TestPauseKeepsRangesAndResumeReturnsMissing(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum256); err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	if err := l.Pause("t1"); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	stats := l.Stats()
	if stats.Paused != 1 || stats.Active != 0 || stats.Ranges != 1 {
		t.Fatalf("stats after pause = %+v, want Paused=1 Active=0 Ranges=1", stats)
	}
	missing, err := l.Missing("t1")
	if err != nil {
		t.Fatalf("Missing failed: %v", err)
	}
	if len(missing) != 1 || missing[0] != (impl.Range{Start: 4, End: 9}) {
		t.Fatalf("missing while paused = %+v, want [4,9]", missing)
	}

	resume, err := l.Resume("t1")
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if len(resume) != 1 || resume[0] != (impl.Range{Start: 4, End: 9}) {
		t.Fatalf("resume ranges = %+v, want [4,9]", resume)
	}
	if got := l.Stats().Active; got != 1 {
		t.Fatalf("Stats().Active = %d, want 1", got)
	}
	if _, err := l.Resume("t1"); !errors.Is(err, impl.ErrTaskState) {
		t.Fatalf("second resume error = %v, want ErrTaskState", err)
	}
}

func TestVerifyReportsMissingAndComplete(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum256); err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	result, err := l.Verify("t1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if result.Complete {
		t.Fatalf("partial task reported complete: %+v", result)
	}
	if result.Bytes != 4 || result.Ranges != 1 {
		t.Fatalf("verify counters = %+v, want Bytes=4 Ranges=1", result)
	}
	if len(result.Missing) != 1 || result.Missing[0] != (impl.Range{Start: 4, End: 9}) {
		t.Fatalf("verify missing = %+v, want [4,9]", result.Missing)
	}

	if err := l.Commit("t1", impl.Range{Start: 4, End: 9}, sum256); err != nil {
		t.Fatalf("final commit failed: %v", err)
	}
	result, err = l.Verify("t1")
	if err != nil {
		t.Fatalf("second Verify failed: %v", err)
	}
	if !result.Complete || len(result.Missing) != 0 {
		t.Fatalf("complete verify result = %+v, want complete without missing", result)
	}
}

func TestSnapshotRestorePreservesRangesAndMirrors(t *testing.T) {
	l := newLedger(t)
	openTask(t, l, "t1", "a.bin", sum256)
	if err := l.Commit("t1", impl.Range{Start: 0, End: 3}, sum256); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if err := l.SwitchMirror("t1", "https://mirror2.example/a.bin?algo=md5"); err != nil {
		t.Fatalf("SwitchMirror failed: %v", err)
	}
	if err := l.Pause("t1"); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newLedger(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats()
	if stats.Ranges != 1 || stats.Mirrors != 2 || stats.Paused != 1 || stats.Bytes != 4 {
		t.Fatalf("restored stats = %+v, want Ranges=1 Mirrors=2 Paused=1 Bytes=4", stats)
	}
	missing, err := restored.Missing("t1")
	if err != nil {
		t.Fatalf("restored Missing failed: %v", err)
	}
	if len(missing) != 1 || missing[0] != (impl.Range{Start: 4, End: 9}) {
		t.Fatalf("restored missing = %+v, want [4,9]", missing)
	}
	if _, err := restored.Resume("t1"); err != nil {
		t.Fatalf("Resume after restore failed: %v", err)
	}
	if err := restored.Restore([]byte("<<<")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Ranges; got != 1 {
		t.Fatalf("Stats().Ranges after rejected restore = %d, want 1", got)
	}
}
