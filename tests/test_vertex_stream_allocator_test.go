package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-game-render-02"
)

func streamFixture(t *testing.T) *impl.VertexStreamAllocator {
	t.Helper()
	a, err := impl.NewVertexStreamAllocator(4096, 2, 256)
	if err != nil {
		t.Fatalf("NewVertexStreamAllocator failed: %v", err)
	}
	return a
}

func mustReserve(t *testing.T, a *impl.VertexStreamAllocator, size int64) impl.Allocation {
	t.Helper()
	h, _, err := a.Reserve(size)
	if err != nil {
		t.Fatalf("Reserve(%d) failed: %v", size, err)
	}
	return h
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	if _, err := impl.NewVertexStreamAllocator(0, 4, 256); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero block size error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewVertexStreamAllocator(4096, 0, 256); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero block count error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewVertexStreamAllocator(4096, 4, 0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero alignment error = %v, want ErrInvalidConfig", err)
	}
}

func TestReserveIsDeterministicAcrossFreshAllocators(t *testing.T) {
	first, err := impl.NewVertexStreamAllocator(4096, 3, 256)
	if err != nil {
		t.Fatalf("NewVertexStreamAllocator(first) failed: %v", err)
	}
	second, err := impl.NewVertexStreamAllocator(4096, 3, 256)
	if err != nil {
		t.Fatalf("NewVertexStreamAllocator(second) failed: %v", err)
	}

	for _, size := range []int64{100, 700, 33, 900, 256} {
		a1, d1, err := first.Reserve(size)
		if err != nil {
			t.Fatalf("first.Reserve(%d) failed: %v", size, err)
		}
		a2, d2, err := second.Reserve(size)
		if err != nil {
			t.Fatalf("second.Reserve(%d) failed: %v", size, err)
		}
		if a1 != a2 || d1 != d2 {
			t.Fatalf("reservation %d diverged: %+v/%v vs %+v/%v", size, a1, d1, a2, d2)
		}
	}
}

func TestReserveRoundsOffsetsUpToAlignment(t *testing.T) {
	a := streamFixture(t)

	first := mustReserve(t, a, 100)
	if first.Block != 0 || first.Offset != 0 {
		t.Fatalf("first reservation = block %d offset %d, want block 0 offset 0", first.Block, first.Offset)
	}
	second := mustReserve(t, a, 100)
	if second.Block != 0 || second.Offset != 256 {
		t.Fatalf("second reservation = block %d offset %d, want block 0 offset 256", second.Block, second.Offset)
	}
	third := mustReserve(t, a, 300)
	if third.Block != 0 || third.Offset != 512 {
		t.Fatalf("third reservation = block %d offset %d, want block 0 offset 512", third.Block, third.Offset)
	}
}

func TestReserveRejectsRequestLargerThanQuarterBlock(t *testing.T) {
	a := streamFixture(t)

	if _, _, err := a.Reserve(1025); !errors.Is(err, impl.ErrReserveTooLarge) {
		t.Fatalf("oversized reservation error = %v, want ErrReserveTooLarge", err)
	}
	if _, _, err := a.Reserve(0); !errors.Is(err, impl.ErrReserveTooLarge) {
		t.Fatalf("zero reservation error = %v, want ErrReserveTooLarge", err)
	}
}

func TestReserveMovesToNextBlockWhenTailIsFull(t *testing.T) {
	a, err := impl.NewVertexStreamAllocator(4096, 2, 256)
	if err != nil {
		t.Fatalf("NewVertexStreamAllocator failed: %v", err)
	}

	wantOffsets := []int64{0, 1024, 2048, 3072}
	for i, want := range wantOffsets {
		h := mustReserve(t, a, 1024)
		if h.Block != 0 || h.Offset != want {
			t.Fatalf("allocation %d = block %d offset %d, want block 0 offset %d", i, h.Block, h.Offset, want)
		}
		if i%2 == 1 {
			if got := a.CommitFrame(); got != uint64(i/2+1) {
				t.Fatalf("frame after commit %d = %d, want %d", i, got, i/2+1)
			}
		}
	}
	if got := a.CommitFrame(); got != 3 {
		t.Fatalf("frame after second commit = %d, want 3", got)
	}

	wrapped := mustReserve(t, a, 1024)
	if wrapped.Block != 1 || wrapped.Offset != 0 {
		t.Fatalf("wrapped reservation = block %d offset %d, want block 1 offset 0", wrapped.Block, wrapped.Offset)
	}
}

func TestReserveReportsCapacityExhaustion(t *testing.T) {
	a, err := impl.NewVertexStreamAllocator(1024, 1, 256)
	if err != nil {
		t.Fatalf("NewVertexStreamAllocator failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		mustReserve(t, a, 256)
	}
	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	for i := 0; i < 2; i++ {
		mustReserve(t, a, 256)
	}
	if got := a.CommitFrame(); got != 2 {
		t.Fatalf("frame = %d, want 2", got)
	}
	if _, _, err := a.Reserve(256); !errors.Is(err, impl.ErrOutOfCapacity) {
		t.Fatalf("exhausted reservation error = %v, want ErrOutOfCapacity", err)
	}
}

func TestFenceRetiredWaitsForALaterFrame(t *testing.T) {
	a := streamFixture(t)
	h := mustReserve(t, a, 256)
	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	if err := a.Release(h); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if got := a.FenceRetired(1); got != 0 {
		t.Fatalf("FenceRetired(1) reclaimed %d, want 0", got)
	}
	if _, err := a.Bind(h); err != nil {
		t.Fatalf("Bind before fence failed: %v", err)
	}
	if got := a.FenceRetired(2); got != 1 {
		t.Fatalf("FenceRetired(2) reclaimed %d, want 1", got)
	}
	if _, err := a.Bind(h); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("Bind after fence error = %v, want ErrStaleHandle", err)
	}
}

func TestReleaseTwiceRejectsSecondCall(t *testing.T) {
	a := streamFixture(t)
	h := mustReserve(t, a, 256)
	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	if err := a.Release(h); err != nil {
		t.Fatalf("first Release failed: %v", err)
	}
	if err := a.Release(h); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("second Release error = %v, want ErrStaleHandle", err)
	}
}

func TestCapacityCountsReservedBytes(t *testing.T) {
	a := streamFixture(t)

	initial := a.Capacity()
	if initial.Blocks != 2 || initial.BlockSize != 4096 || initial.TotalBytes != 8192 {
		t.Fatalf("initial capacity = %+v, want 2 blocks of 4096 bytes", initial)
	}
	if initial.UsedBytes != 0 || initial.FreeBytes != 8192 {
		t.Fatalf("initial used/free = %d/%d, want 0/8192", initial.UsedBytes, initial.FreeBytes)
	}

	mustReserve(t, a, 100)
	mustReserve(t, a, 300)

	current := a.Capacity()
	if current.UsedBytes != 400 {
		t.Fatalf("used bytes = %d, want 400", current.UsedBytes)
	}
	if current.FreeBytes != 7792 {
		t.Fatalf("free bytes = %d, want 7792", current.FreeBytes)
	}
}

func TestStatsTrackAllocationRetirementAndReclaim(t *testing.T) {
	a := streamFixture(t)
	h := mustReserve(t, a, 256)
	mustReserve(t, a, 256)
	mustReserve(t, a, 256)

	stats := a.Stats()
	if stats.Allocations != 3 || stats.Retired != 0 || stats.Reclaimed != 0 {
		t.Fatalf("stats = %+v, want 3 allocations and no retirement", stats)
	}

	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	if err := a.Release(h); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if stats = a.Stats(); stats.Retired != 1 || stats.Reclaimed != 0 {
		t.Fatalf("retired stats = %+v, want 1 retired and 0 reclaimed", stats)
	}

	if got := a.FenceRetired(2); got != 1 {
		t.Fatalf("FenceRetired(2) = %d, want 1", got)
	}
	stats = a.Stats()
	if stats.Reclaimed != 1 || stats.Retired != 0 {
		t.Fatalf("reclaimed stats = %+v, want 1 reclaimed and 0 retired", stats)
	}
}

func TestBeginFrameRejectsRegression(t *testing.T) {
	a := streamFixture(t)
	if err := a.BeginFrame(3); err != nil {
		t.Fatalf("BeginFrame(3) failed: %v", err)
	}
	if err := a.BeginFrame(2); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("BeginFrame(2) error = %v, want ErrFrameRegression", err)
	}
	if err := a.BeginFrame(3); err != nil {
		t.Fatalf("BeginFrame(3) replay failed: %v", err)
	}
}

func TestSnapshotRestoresLiveAndRetiredIntervals(t *testing.T) {
	a := streamFixture(t)
	live := mustReserve(t, a, 256)
	retired := mustReserve(t, a, 512)
	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	if err := a.Release(retired); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := streamFixture(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if cap := restored.Capacity(); cap.UsedBytes != 768 {
		t.Fatalf("restored used bytes = %d, want 768", cap.UsedBytes)
	}
	if _, err := restored.Bind(live); err != nil {
		t.Fatalf("Bind(live) after restore failed: %v", err)
	}
	if _, err := restored.Bind(retired); err != nil {
		t.Fatalf("Bind(retired) before fence after restore failed: %v", err)
	}
	if got := restored.FenceRetired(2); got != 1 {
		t.Fatalf("FenceRetired(2) after restore = %d, want 1", got)
	}
	if _, err := restored.Bind(retired); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("Bind(retired) after fence error = %v, want ErrStaleHandle", err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	a := streamFixture(t)
	mustReserve(t, a, 256)

	if err := a.Restore([]byte("{not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestBindRejectsUnknownHandle(t *testing.T) {
	a := streamFixture(t)

	unknown := impl.Allocation{Block: 0, Offset: 0, Size: 256, Frame: 0, Gen: 1}
	if _, err := a.Bind(unknown); !errors.Is(err, impl.ErrUnknownHandle) {
		t.Fatalf("Bind(unknown) error = %v, want ErrUnknownHandle", err)
	}
	if _, err := a.Bind(impl.Allocation{Block: 9, Offset: 0, Size: 256, Gen: 1}); !errors.Is(err, impl.ErrBlockMismatch) {
		t.Fatalf("Bind(out of range block) error = %v, want ErrBlockMismatch", err)
	}
}

func TestFreedIntervalIsReusedAfterFence(t *testing.T) {
	a := streamFixture(t)
	first := mustReserve(t, a, 256)
	second := mustReserve(t, a, 256)
	if first.Offset != 0 || second.Offset != 256 {
		t.Fatalf("initial offsets = %d/%d, want 0/256", first.Offset, second.Offset)
	}

	if got := a.CommitFrame(); got != 1 {
		t.Fatalf("frame = %d, want 1", got)
	}
	if err := a.Release(first); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if got := a.FenceRetired(1); got != 0 {
		t.Fatalf("FenceRetired(1) = %d, want 0", got)
	}
	pending := mustReserve(t, a, 256)
	if pending.Offset == 0 {
		t.Fatalf("unfenced interval at offset 0 was reused, got offset %d", pending.Offset)
	}

	if got := a.CommitFrame(); got != 2 {
		t.Fatalf("frame = %d, want 2", got)
	}
	if got := a.FenceRetired(2); got != 1 {
		t.Fatalf("FenceRetired(2) = %d, want 1", got)
	}
	reused := mustReserve(t, a, 256)
	if reused.Offset != 0 {
		t.Fatalf("reclaimed interval offset = %d, want 0", reused.Offset)
	}
}
