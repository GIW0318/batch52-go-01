package task

import (
	"errors"
	"sort"
	"testing"

	impl "gsb/batch52-go-game-render-03"
)

func heapFixture(t *testing.T, pages, slots int) *impl.DescriptorHeapAllocator {
	t.Helper()
	h, err := impl.NewDescriptorHeapAllocator(pages, slots)
	if err != nil {
		t.Fatalf("NewDescriptorHeapAllocator(%d, %d) failed: %v", pages, slots, err)
	}
	return h
}

func mustAlloc(t *testing.T, h *impl.DescriptorHeapAllocator, kind impl.DescriptorType) impl.Handle {
	t.Helper()
	handle, err := h.Alloc(kind)
	if err != nil {
		t.Fatalf("Alloc(%v) failed: %v", kind, err)
	}
	return handle
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	if _, err := impl.NewDescriptorHeapAllocator(0, 8); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero pages error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewDescriptorHeapAllocator(4, 0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero slots error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewDescriptorHeapAllocator(-1, 8); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("negative pages error = %v, want ErrInvalidConfig", err)
	}
}

func TestAllocResolvesToPageAndSlot(t *testing.T) {
	h := heapFixture(t, 2, 4)

	first := mustAlloc(t, h, impl.DescriptorTexture)
	got, err := h.Resolve(first)
	if err != nil {
		t.Fatalf("Resolve(first) failed: %v", err)
	}
	if got.Page != 0 || got.Slot != 0 || got.Kind != impl.DescriptorTexture {
		t.Fatalf("first descriptor = %+v, want page 0 slot 0 texture", got)
	}
	if got.ID != first.ID || got.Gen != first.Gen {
		t.Fatalf("resolved id/gen = %d/%d, want %d/%d", got.ID, got.Gen, first.ID, first.Gen)
	}

	second := mustAlloc(t, h, impl.DescriptorBuffer)
	got, err = h.Resolve(second)
	if err != nil {
		t.Fatalf("Resolve(second) failed: %v", err)
	}
	if got.Page != 0 || got.Slot != 1 || got.Kind != impl.DescriptorBuffer {
		t.Fatalf("second descriptor = %+v, want page 0 slot 1 buffer", got)
	}
}

func TestResolveRejectsNeverIssuedHandle(t *testing.T) {
	h := heapFixture(t, 2, 4)

	if _, err := h.Resolve(impl.Handle{ID: 999, Gen: 1}); !errors.Is(err, impl.ErrUnknownHandle) {
		t.Fatalf("Resolve(unknown) error = %v, want ErrUnknownHandle", err)
	}
}

func TestAllocFailsWhenHeapIsFull(t *testing.T) {
	h := heapFixture(t, 1, 2)
	mustAlloc(t, h, impl.DescriptorTexture)
	mustAlloc(t, h, impl.DescriptorSampler)

	if _, err := h.Alloc(impl.DescriptorBuffer); !errors.Is(err, impl.ErrOutOfSlots) {
		t.Fatalf("alloc on full heap error = %v, want ErrOutOfSlots", err)
	}
}

func TestFreedSlotIsReclaimedTwoFramesLater(t *testing.T) {
	h := heapFixture(t, 1, 2)
	handle := mustAlloc(t, h, impl.DescriptorTexture)

	if err := h.Free(handle); err != nil {
		t.Fatalf("Free failed: %v", err)
	}
	if stats := h.Stats(); stats.UsedSlots != 1 || stats.PendingFrees != 1 {
		t.Fatalf("after Free stats = %+v, want 1 used and 1 pending", stats)
	}
	if err := h.BeginFrame(1); err != nil {
		t.Fatalf("BeginFrame(1) failed: %v", err)
	}
	if stats := h.Stats(); stats.UsedSlots != 1 || stats.PendingFrees != 1 {
		t.Fatalf("after one frame stats = %+v, want deferred reclaim", stats)
	}
	if err := h.BeginFrame(2); err != nil {
		t.Fatalf("BeginFrame(2) failed: %v", err)
	}
	if stats := h.Stats(); stats.UsedSlots != 0 || stats.PendingFrees != 0 {
		t.Fatalf("after two frames stats = %+v, want reclaimed", stats)
	}
}

func TestDuplicateFreeIsCountedOnce(t *testing.T) {
	h := heapFixture(t, 1, 2)
	handle := mustAlloc(t, h, impl.DescriptorTexture)

	if err := h.Free(handle); err != nil {
		t.Fatalf("first Free failed: %v", err)
	}
	if err := h.Free(handle); err != nil {
		t.Fatalf("second Free failed: %v", err)
	}
	if stats := h.Stats(); stats.PendingFrees != 1 {
		t.Fatalf("pending frees = %d, want 1", stats.PendingFrees)
	}
}

func TestStaleHandleDoesNotResolveToNewOccupant(t *testing.T) {
	h := heapFixture(t, 1, 1)
	old := mustAlloc(t, h, impl.DescriptorTexture)
	if err := h.Free(old); err != nil {
		t.Fatalf("Free failed: %v", err)
	}
	if err := h.BeginFrame(1); err != nil {
		t.Fatalf("BeginFrame(1) failed: %v", err)
	}
	if err := h.BeginFrame(2); err != nil {
		t.Fatalf("BeginFrame(2) failed: %v", err)
	}

	replacement := mustAlloc(t, h, impl.DescriptorBuffer)
	if replacement.ID != old.ID {
		t.Fatalf("replacement ID = %d, want reused ID %d", replacement.ID, old.ID)
	}
	if replacement.Gen <= old.Gen {
		t.Fatalf("replacement generation = %d, want greater than %d", replacement.Gen, old.Gen)
	}
	if _, err := h.Resolve(old); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("Resolve(old) error = %v, want ErrStaleHandle", err)
	}
	if _, err := h.Resolve(replacement); err != nil {
		t.Fatalf("Resolve(replacement) failed: %v", err)
	}
}

func TestAllocTableSpansContiguousPages(t *testing.T) {
	h := heapFixture(t, 3, 4)

	table, err := h.AllocTable(impl.DescriptorTexture, 8)
	if err != nil {
		t.Fatalf("AllocTable(8) failed: %v", err)
	}
	if table.Count != 8 || table.ID == 0 {
		t.Fatalf("table = %+v, want count 8 and non-zero id", table)
	}
	stats := h.Stats()
	if stats.UsedSlots != 8 || stats.LiveTables != 1 || stats.FreeSlots != 4 {
		t.Fatalf("table stats = %+v, want 8 used, 4 free, 1 table", stats)
	}
}

func TestAllocTableRejectsOutOfRangeCount(t *testing.T) {
	h := heapFixture(t, 3, 4)

	if _, err := h.AllocTable(impl.DescriptorTexture, 0); !errors.Is(err, impl.ErrTableTooLarge) {
		t.Fatalf("zero table error = %v, want ErrTableTooLarge", err)
	}
	if _, err := h.AllocTable(impl.DescriptorTexture, 13); !errors.Is(err, impl.ErrTableTooLarge) {
		t.Fatalf("oversized table error = %v, want ErrTableTooLarge", err)
	}
}

func TestFreeTableDefersEverySlot(t *testing.T) {
	h := heapFixture(t, 2, 4)
	table, err := h.AllocTable(impl.DescriptorBuffer, 4)
	if err != nil {
		t.Fatalf("AllocTable(4) failed: %v", err)
	}

	if err := h.FreeTable(table); err != nil {
		t.Fatalf("FreeTable failed: %v", err)
	}
	stats := h.Stats()
	if stats.PendingFrees != 4 || stats.LiveTables != 1 {
		t.Fatalf("after FreeTable stats = %+v, want 4 pending and 1 live table", stats)
	}
	if err := h.BeginFrame(1); err != nil {
		t.Fatalf("BeginFrame(1) failed: %v", err)
	}
	if stats = h.Stats(); stats.UsedSlots != 4 {
		t.Fatalf("after one frame used slots = %d, want 4", stats.UsedSlots)
	}
	if err := h.BeginFrame(2); err != nil {
		t.Fatalf("BeginFrame(2) failed: %v", err)
	}
	stats = h.Stats()
	if stats.UsedSlots != 0 || stats.LiveTables != 0 || stats.PendingFrees != 0 {
		t.Fatalf("after two frames stats = %+v, want fully reclaimed", stats)
	}
}

func TestBeginFrameRejectsRegression(t *testing.T) {
	h := heapFixture(t, 2, 4)
	if err := h.BeginFrame(3); err != nil {
		t.Fatalf("BeginFrame(3) failed: %v", err)
	}
	if err := h.BeginFrame(2); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("BeginFrame(2) error = %v, want ErrFrameRegression", err)
	}
	if err := h.BeginFrame(3); err != nil {
		t.Fatalf("BeginFrame(3) replay failed: %v", err)
	}
}

func TestStatsCountSlotsAndTables(t *testing.T) {
	h := heapFixture(t, 2, 4)
	mustAlloc(t, h, impl.DescriptorTexture)
	mustAlloc(t, h, impl.DescriptorSampler)
	if _, err := h.AllocTable(impl.DescriptorBuffer, 2); err != nil {
		t.Fatalf("AllocTable(2) failed: %v", err)
	}

	stats := h.Stats()
	if stats.Pages != 2 || stats.SlotsPerPage != 4 || stats.TotalSlots != 8 {
		t.Fatalf("static stats = %+v, want 2 pages of 4 slots", stats)
	}
	if stats.UsedSlots != 4 || stats.FreeSlots != 4 || stats.LiveTables != 1 {
		t.Fatalf("occupancy stats = %+v, want 4 used, 4 free, 1 table", stats)
	}
}

func TestMigrateCompactsWithoutChangingHandles(t *testing.T) {
	h := heapFixture(t, 2, 8)
	handles := make([]impl.Handle, 0, 6)
	for i := 0; i < 6; i++ {
		handles = append(handles, mustAlloc(t, h, impl.DescriptorTexture))
	}
	for _, idx := range []int{1, 3} {
		if err := h.Free(handles[idx]); err != nil {
			t.Fatalf("Free(handles[%d]) failed: %v", idx, err)
		}
	}
	if err := h.BeginFrame(1); err != nil {
		t.Fatalf("BeginFrame(1) failed: %v", err)
	}
	if err := h.BeginFrame(2); err != nil {
		t.Fatalf("BeginFrame(2) failed: %v", err)
	}

	moved, err := h.Migrate()
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if moved < 2 {
		t.Fatalf("migrated descriptors = %d, want at least 2", moved)
	}
	if stats := h.Stats(); stats.UsedSlots != 4 || stats.Migrations != 1 {
		t.Fatalf("after Migrate stats = %+v, want 4 used and 1 migration", stats)
	}

	slots := make([]int, 0, 4)
	for _, idx := range []int{0, 2, 4, 5} {
		got, err := h.Resolve(handles[idx])
		if err != nil {
			t.Fatalf("Resolve(handles[%d]) after Migrate failed: %v", idx, err)
		}
		slots = append(slots, got.Page*8+got.Slot)
	}
	sort.Ints(slots)
	want := []int{0, 1, 2, 3}
	for i, slot := range slots {
		if slot != want[i] {
			t.Fatalf("compacted slots = %v, want %v", slots, want)
		}
	}
}

func TestSnapshotRestoresHandlesAndAdvancingGenerations(t *testing.T) {
	h := heapFixture(t, 2, 4)
	first := mustAlloc(t, h, impl.DescriptorTexture)
	second := mustAlloc(t, h, impl.DescriptorBuffer)
	if second.Gen < first.Gen {
		t.Fatalf("generation order = %d then %d, want monotonic", first.Gen, second.Gen)
	}

	snap, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := heapFixture(t, 2, 4)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := restored.Resolve(first)
	if err != nil {
		t.Fatalf("Resolve(first) after restore failed: %v", err)
	}
	if got.Kind != impl.DescriptorTexture || got.Page != 0 || got.Slot != 0 {
		t.Fatalf("restored descriptor = %+v, want texture at page 0 slot 0", got)
	}
	if _, err := restored.Resolve(second); err != nil {
		t.Fatalf("Resolve(second) after restore failed: %v", err)
	}

	third := mustAlloc(t, restored, impl.DescriptorSampler)
	if third.Gen <= second.Gen {
		t.Fatalf("post-restore generation = %d, want greater than %d", third.Gen, second.Gen)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	h := heapFixture(t, 2, 4)
	mustAlloc(t, h, impl.DescriptorTexture)

	if err := h.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := h.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
}
