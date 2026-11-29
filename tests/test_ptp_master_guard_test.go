package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net2-04"
)

var ptpNow = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func ptpConfig(stable int) impl.GuardConfig {
	return impl.GuardConfig{
		StablePeriods:   stable,
		MaxOffset:       150 * time.Millisecond,
		MaxStep:         40 * time.Millisecond,
		AnnounceTimeout: 3 * time.Second,
	}
}

func newPtpGuard(t *testing.T, stable int) *impl.PtpMasterGuard {
	t.Helper()
	g := impl.NewPtpMasterGuard(ptpConfig(stable))
	g.SetNow(ptpNow)
	return g
}

func master(clock string) impl.MasterIdentity {
	return impl.MasterIdentity{ClockID: clock, PortID: 1}
}

func announceFor(clock string, priority1, class, accuracy, priority2 int) impl.Announce {
	return impl.Announce{
		Master:        master(clock),
		GrandmasterID: "gm-" + clock,
		Priority1:     priority1,
		ClockClass:    class,
		Accuracy:      accuracy,
		Priority2:     priority2,
		StepsRemoved:  1,
		UTCValid:      true,
		UTCOffset:     37,
		ReceivedAt:    ptpNow,
	}
}

func pinMaster(t *testing.T, g *impl.PtpMasterGuard, clock string) {
	t.Helper()
	entry := impl.AllowEntry{ClockID: clock, MinPriority: 0, MaxPriority: 255, Tenant: "tenant-a"}
	if err := g.Pin(entry); err != nil {
		t.Fatalf("Pin(%s) failed: %v", clock, err)
	}
}

func syncFrom(clock string, sequence uint32) impl.SyncMessage {
	return impl.SyncMessage{
		Master:        master(clock),
		SequenceID:    sequence,
		PreciseOrigin: ptpNow.Add(-time.Millisecond),
		ReceivedAt:    ptpNow,
	}
}

func TestPinRejectsBlankClockAndBadRange(t *testing.T) {
	g := newPtpGuard(t, 1)

	if err := g.Pin(impl.AllowEntry{ClockID: "   "}); !errors.Is(err, impl.ErrInvalidMaster) {
		t.Fatalf("blank clock error = %v, want ErrInvalidMaster", err)
	}
	if err := g.Pin(impl.AllowEntry{ClockID: "m1", MinPriority: 200, MaxPriority: 100}); !errors.Is(err, impl.ErrInvalidPriorityRange) {
		t.Fatalf("inverted range error = %v, want ErrInvalidPriorityRange", err)
	}
}

func TestIngestAnnounceIgnoresUnpinnedMaster(t *testing.T) {
	g := newPtpGuard(t, 1)

	selection, err := g.IngestAnnounce(announceFor("rogue", 0, 6, 0x20, 0))
	if !errors.Is(err, impl.ErrUnpinnedMaster) {
		t.Fatalf("unpinned announce error = %v, want ErrUnpinnedMaster", err)
	}
	if selection.Master.ClockID != "" {
		t.Fatalf("unpinned announce selected %q, want no master", selection.Master.ClockID)
	}
	if _, err := g.Select(); !errors.Is(err, impl.ErrNoSelection) {
		t.Fatalf("Select error = %v, want ErrNoSelection", err)
	}
}

func TestIngestAnnounceSelectsBestByPriorityChain(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	pinMaster(t, g, "m2")
	pinMaster(t, g, "m3")
	pinMaster(t, g, "m4")

	if _, err := g.IngestAnnounce(announceFor("m1", 50, 6, 0x20, 100)); err != nil {
		t.Fatalf("first announce failed: %v", err)
	}
	if _, err := g.IngestAnnounce(announceFor("m2", 50, 6, 0x20, 90)); err != nil {
		t.Fatalf("second announce failed: %v", err)
	}
	if _, err := g.IngestAnnounce(announceFor("m3", 50, 6, 0x21, 80)); err != nil {
		t.Fatalf("third announce failed: %v", err)
	}
	if _, err := g.IngestAnnounce(announceFor("m4", 50, 6, 0x20, 90)); err != nil {
		t.Fatalf("fourth announce failed: %v", err)
	}

	selection, err := g.Select()
	if err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if selection.Master.ClockID != "m2" {
		t.Fatalf("selected master = %q, want m2 after the full tie break chain", selection.Master.ClockID)
	}
}

func TestMasterSwitchWaitsForStablePeriods(t *testing.T) {
	g := newPtpGuard(t, 3)
	pinMaster(t, g, "m1")
	pinMaster(t, g, "m2")

	for i := 0; i < 3; i++ {
		if _, err := g.IngestAnnounce(announceFor("m2", 50, 6, 0x20, 100)); err != nil {
			t.Fatalf("m2 announce %d failed: %v", i, err)
		}
	}
	selection, err := g.Select()
	if err != nil {
		t.Fatalf("Select after m2 stabilised failed: %v", err)
	}
	if selection.Master.ClockID != "m2" {
		t.Fatalf("selected master = %q, want m2", selection.Master.ClockID)
	}

	for i := 0; i < 2; i++ {
		if _, err := g.IngestAnnounce(announceFor("m1", 10, 6, 0x20, 100)); err != nil {
			t.Fatalf("m1 announce %d failed: %v", i, err)
		}
	}
	selection, err = g.Select()
	if err != nil {
		t.Fatalf("Select during candidate stability failed: %v", err)
	}
	if selection.Master.ClockID != "m2" {
		t.Fatalf("switched to %q before the stability period finished", selection.Master.ClockID)
	}

	if _, err := g.IngestAnnounce(announceFor("m1", 10, 6, 0x20, 100)); err != nil {
		t.Fatalf("m1 final announce failed: %v", err)
	}
	selection, err = g.Select()
	if err != nil {
		t.Fatalf("Select after m1 stabilised failed: %v", err)
	}
	if selection.Master.ClockID != "m1" {
		t.Fatalf("selected master = %q, want m1 once stable", selection.Master.ClockID)
	}
}

func TestSelectReturnsCurrentMaster(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")

	selection, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100))
	if err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}
	if selection.Master.ClockID != "m1" || !selection.Stable {
		t.Fatalf("ingest selection = %+v, want stable m1", selection)
	}

	current, err := g.Select()
	if err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if current.Master.ClockID != "m1" || !current.Stable {
		t.Fatalf("Select = %+v, want stable m1", current)
	}
}

func TestCheckSyncRejectsForeignMaster(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	pinMaster(t, g, "m2")
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}

	processed, err := g.CheckSync(syncFrom("m2", 1))
	if !errors.Is(err, impl.ErrForeignSync) {
		t.Fatalf("foreign sync error = %v, want ErrForeignSync", err)
	}
	if processed {
		t.Fatal("foreign sync reported as processed")
	}
}

func TestCheckSyncDuplicateSequenceProcessedOnce(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}

	first, err := g.CheckSync(syncFrom("m1", 5))
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if !first {
		t.Fatal("first sync not processed")
	}
	second, err := g.CheckSync(syncFrom("m1", 5))
	if err != nil {
		t.Fatalf("duplicate sync error = %v, want nil", err)
	}
	if second {
		t.Fatal("duplicate sync processed twice")
	}
}

func TestCheckSyncSequenceRegressionTriggersReselect(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}
	if _, err := g.CheckSync(syncFrom("m1", 5)); err != nil {
		t.Fatalf("forward sync failed: %v", err)
	}

	processed, err := g.CheckSync(syncFrom("m1", 3))
	if !errors.Is(err, impl.ErrSequenceRegression) {
		t.Fatalf("regressed sync error = %v, want ErrSequenceRegression", err)
	}
	if processed {
		t.Fatal("regressed sync reported as processed")
	}

	state, ok := g.State("m1")
	if !ok {
		t.Fatal("State(m1) missing after regression")
	}
	if state.StableCount != 0 {
		t.Fatalf("StableCount = %d after regression, want 0 to force reselection", state.StableCount)
	}
}

func TestGuardOffsetRejectsLargeOffset(t *testing.T) {
	g := newPtpGuard(t, 1)

	verdict, err := g.GuardOffset("tenant-a", 500*time.Millisecond)
	if !errors.Is(err, impl.ErrOffsetTooLarge) {
		t.Fatalf("large offset error = %v, want ErrOffsetTooLarge", err)
	}
	if verdict.Accepted || verdict.Step != 0 || verdict.Reason != "offset-gate" {
		t.Fatalf("large offset verdict = %+v, want rejected with a zero step", verdict)
	}
}

func TestGuardOffsetClampsWithinStep(t *testing.T) {
	g := newPtpGuard(t, 1)

	verdict, err := g.GuardOffset("tenant-a", 90*time.Millisecond)
	if err != nil {
		t.Fatalf("clamped offset error = %v, want nil", err)
	}
	if !verdict.Accepted || verdict.Step != 40*time.Millisecond {
		t.Fatalf("clamped verdict = %+v, want accepted with a 40ms step", verdict)
	}
}

func TestGuardOffsetKeepsSignAndEvidence(t *testing.T) {
	g := newPtpGuard(t, 1)

	verdict, err := g.GuardOffset("tenant-a", -30*time.Millisecond)
	if err != nil {
		t.Fatalf("negative offset error = %v, want nil", err)
	}
	if !verdict.Accepted || verdict.Step != -30*time.Millisecond {
		t.Fatalf("negative verdict = %+v, want accepted with a -30ms step", verdict)
	}
	if _, err := g.GuardOffset(" ", time.Millisecond); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
}

func TestStateReportsStableCount(t *testing.T) {
	g := newPtpGuard(t, 3)
	pinMaster(t, g, "m1")

	for i := 0; i < 2; i++ {
		if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
			t.Fatalf("announce %d failed: %v", i, err)
		}
	}

	state, ok := g.State("m1")
	if !ok {
		t.Fatal("State(m1) missing")
	}
	if state.StableCount != 2 || state.Priority != 100 || state.Announces != 2 || state.UTCOffset != 37 {
		t.Fatalf("state = %+v, want stable count 2 and priority 100", state)
	}
	if _, err := g.Select(); !errors.Is(err, impl.ErrNoSelection) {
		t.Fatalf("Select before stability error = %v, want ErrNoSelection", err)
	}
}

func TestUnpinRemovesMasterAndClearsSelection(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}

	if err := g.Unpin("m1"); err != nil {
		t.Fatalf("Unpin failed: %v", err)
	}
	if _, err := g.Select(); !errors.Is(err, impl.ErrNoSelection) {
		t.Fatalf("Select after Unpin error = %v, want ErrNoSelection", err)
	}
	if _, ok := g.State("m1"); ok {
		t.Fatal("State(m1) still present after Unpin")
	}
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); !errors.Is(err, impl.ErrUnpinnedMaster) {
		t.Fatalf("announce after Unpin error = %v, want ErrUnpinnedMaster", err)
	}
}

func TestSnapshotRestorePreservesSelectionAndStability(t *testing.T) {
	g := newPtpGuard(t, 2)
	pinMaster(t, g, "m1")
	for i := 0; i < 2; i++ {
		if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
			t.Fatalf("announce %d failed: %v", i, err)
		}
	}
	if processed, err := g.CheckSync(syncFrom("m1", 9)); err != nil || !processed {
		t.Fatalf("forward sync = %v %v, want processed", processed, err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewPtpMasterGuard(ptpConfig(2))
	restored.SetNow(ptpNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	selection, err := restored.Select()
	if err != nil {
		t.Fatalf("Select after Restore failed: %v", err)
	}
	if selection.Master.ClockID != "m1" || !selection.Stable {
		t.Fatalf("restored selection = %+v, want stable m1", selection)
	}
	state, ok := restored.State("m1")
	if !ok || state.StableCount != 2 {
		t.Fatalf("restored state = %+v ok=%v, want stable count 2", state, ok)
	}
	processed, err := restored.CheckSync(syncFrom("m1", 9))
	if err != nil {
		t.Fatalf("duplicate sync after Restore error = %v, want nil", err)
	}
	if processed {
		t.Fatal("last sequence lost across Restore: duplicate was processed again")
	}
}

func TestConcurrentDuplicateSyncProcessedOnce(t *testing.T) {
	g := newPtpGuard(t, 1)
	pinMaster(t, g, "m1")
	if _, err := g.IngestAnnounce(announceFor("m1", 100, 6, 0x20, 100)); err != nil {
		t.Fatalf("IngestAnnounce failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	processed := 0
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := g.CheckSync(syncFrom("m1", 42))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				mu.Lock()
				processed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent CheckSync error = %v", err)
	}
	if processed != 1 {
		t.Fatalf("concurrent processed count = %d, want exactly 1", processed)
	}
}
