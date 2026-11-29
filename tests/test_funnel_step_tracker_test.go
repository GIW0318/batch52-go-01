package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-analysis-02"
)

var funnelBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func funnelFixture(t *testing.T) *impl.FunnelStepTracker {
	t.Helper()
	f := impl.NewFunnelStepTracker()
	err := f.Define([]impl.Step{
		{ID: "visit", Name: "访问"},
		{ID: "cart", Name: "加购"},
		{ID: "pay", Name: "支付"},
	})
	if err != nil {
		t.Fatalf("Define failed: %v", err)
	}
	return f
}

func at(minutes int) time.Time { return funnelBase.Add(time.Duration(minutes) * time.Minute) }

func mustIngest(t *testing.T, f *impl.FunnelStepTracker, user string, step, minute int) impl.Progress {
	t.Helper()
	p, err := f.Ingest(user, impl.Event{ID: fmt.Sprintf("%s-%d", user, step), Step: step, At: at(minute)})
	if err != nil {
		t.Fatalf("Ingest(%s, step %d) failed: %v", user, step, err)
	}
	return p
}

func TestDefineRequiresAtLeastTwoSteps(t *testing.T) {
	f := impl.NewFunnelStepTracker()

	if err := f.Define(nil); !errors.Is(err, impl.ErrNoSteps) {
		t.Fatalf("Define(nil) error = %v, want ErrNoSteps", err)
	}
	if err := f.Define([]impl.Step{{ID: "only"}}); !errors.Is(err, impl.ErrNoSteps) {
		t.Fatalf("Define(single step) error = %v, want ErrNoSteps", err)
	}
	if got := f.Stats().Defined; got {
		t.Fatalf("Defined after rejected defines = true, want false")
	}
}

func TestDefineRejectsDuplicateAndBlankStepIDs(t *testing.T) {
	f := impl.NewFunnelStepTracker()

	err := f.Define([]impl.Step{{ID: "a"}, {ID: "a"}})
	if !errors.Is(err, impl.ErrDuplicateStep) {
		t.Fatalf("Define(duplicate) error = %v, want ErrDuplicateStep", err)
	}
	err = f.Define([]impl.Step{{ID: "a"}, {ID: "  "}})
	if !errors.Is(err, impl.ErrBlankStep) {
		t.Fatalf("Define(blank) error = %v, want ErrBlankStep", err)
	}
	wide := make([]impl.Step, impl.MaxFunnelSteps+1)
	for i := range wide {
		wide[i] = impl.Step{ID: fmt.Sprintf("s%d", i)}
	}
	if err := f.Define(wide); !errors.Is(err, impl.ErrTooManySteps) {
		t.Fatalf("Define(too many) error = %v, want ErrTooManySteps", err)
	}
}

func TestDefineLocksAfterFirstIngest(t *testing.T) {
	f := funnelFixture(t)
	mustIngest(t, f, "u1", 1, 0)

	err := f.Define([]impl.Step{{ID: "a"}, {ID: "b"}})
	if !errors.Is(err, impl.ErrFunnelLocked) {
		t.Fatalf("Define after ingest error = %v, want ErrFunnelLocked", err)
	}
	if got := f.Stats().Steps; got != 3 {
		t.Fatalf("Steps after locked define = %d, want 3", got)
	}
}

func TestIngestRequiresDefinedFunnel(t *testing.T) {
	f := impl.NewFunnelStepTracker()

	_, err := f.Ingest("u1", impl.Event{Step: 1, At: at(0)})
	if !errors.Is(err, impl.ErrNotDefined) {
		t.Fatalf("Ingest before Define error = %v, want ErrNotDefined", err)
	}
	if got := f.Stats().Ingested; got != 0 {
		t.Fatalf("Ingested = %d, want 0", got)
	}
}

func TestIngestRejectsInvalidUserStepAndTime(t *testing.T) {
	f := funnelFixture(t)

	if _, err := f.Ingest(" ", impl.Event{Step: 1, At: at(0)}); !errors.Is(err, impl.ErrInvalidUser) {
		t.Fatalf("blank user error = %v, want ErrInvalidUser", err)
	}
	if _, err := f.Ingest("u1", impl.Event{Step: 0, At: at(0)}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("step 0 error = %v, want ErrInvalidStep", err)
	}
	if _, err := f.Ingest("u1", impl.Event{Step: 4, At: at(0)}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("step 4 error = %v, want ErrInvalidStep", err)
	}
	if _, err := f.Ingest("u1", impl.Event{Step: 1}); !errors.Is(err, impl.ErrInvalidEventTime) {
		t.Fatalf("zero time error = %v, want ErrInvalidEventTime", err)
	}
	if _, ok := f.Progress("u1"); ok {
		t.Fatalf("rejected events created user state")
	}
}

func TestIngestFirstStepStartsUser(t *testing.T) {
	f := funnelFixture(t)
	p := mustIngest(t, f, "u1", 1, 0)

	if p.UserID != "u1" || p.Step != 1 || !p.Started || p.Completed {
		t.Fatalf("first progress = %+v, want user u1 at step 1 started", p)
	}
	if !p.StartedAt.Equal(funnelBase) || !p.LastSeen.Equal(funnelBase) {
		t.Fatalf("window anchors = %v / %v, want %v", p.StartedAt, p.LastSeen, funnelBase)
	}
	if _, ok := f.Progress("u1"); !ok {
		t.Fatalf("Progress(u1) not found after first event")
	}
	counts := f.CohortCounts()
	if len(counts) != 4 || counts[0] != 0 || counts[1] != 1 || counts[2] != 0 || counts[3] != 0 {
		t.Fatalf("CohortCounts = %v, want [0 1 0 0]", counts)
	}
	if got := f.Stats().ActiveUsers; got != 1 {
		t.Fatalf("ActiveUsers = %d, want 1", got)
	}
}

func TestIngestAdvancesOnlyByOneStep(t *testing.T) {
	f := funnelFixture(t)

	if p := mustIngest(t, f, "u1", 1, 0); p.Step != 1 {
		t.Fatalf("after step 1 progress = %+v, want step 1", p)
	}
	if p := mustIngest(t, f, "u1", 2, 1); p.Step != 2 || p.Completed {
		t.Fatalf("after step 2 progress = %+v, want step 2 not completed", p)
	}
	p := mustIngest(t, f, "u1", 3, 2)
	if p.Step != 3 || !p.Completed {
		t.Fatalf("after step 3 progress = %+v, want completed", p)
	}
	if !f.Complete("u1") {
		t.Fatalf("Complete(u1) = false, want true")
	}
}

func TestDuplicateCurrentStepDoesNotAdvance(t *testing.T) {
	f := funnelFixture(t)
	mustIngest(t, f, "u1", 1, 0)

	p, err := f.Ingest("u1", impl.Event{ID: "dup", Step: 1, At: at(2)})
	if err != nil {
		t.Fatalf("duplicate event error = %v, want nil", err)
	}
	if p.Step != 1 {
		t.Fatalf("duplicate event advanced to step %d, want 1", p.Step)
	}
	if got := f.Stats().Duplicates; got != 1 {
		t.Fatalf("Duplicates = %d, want 1", got)
	}
	if p := mustIngest(t, f, "u1", 2, 3); p.Step != 2 {
		t.Fatalf("after duplicate then step 2 progress = %+v, want step 2", p)
	}
}

func TestIngestDropsBackwardAndSkippedSteps(t *testing.T) {
	f := funnelFixture(t)

	if _, err := f.Ingest("fresh", impl.Event{Step: 3, At: at(0)}); !errors.Is(err, impl.ErrStepSkipped) {
		t.Fatalf("first event on step 3 error = %v, want ErrStepSkipped", err)
	}
	if _, ok := f.Progress("fresh"); ok {
		t.Fatalf("skipped first event created user state")
	}
	mustIngest(t, f, "fresh", 1, 1)
	mustIngest(t, f, "fresh", 2, 2)

	if _, err := f.Ingest("fresh", impl.Event{Step: 1, At: at(3)}); !errors.Is(err, impl.ErrStepSkipped) {
		t.Fatalf("backward event error = %v, want ErrStepSkipped", err)
	}
	if p, _ := f.Progress("fresh"); p.Step != 2 {
		t.Fatalf("backward event moved user to step %d, want 2", p.Step)
	}
	if got := f.Stats().Skipped; got != 2 {
		t.Fatalf("Skipped = %d, want 2", got)
	}
}

func TestCompleteAndCohortCounts(t *testing.T) {
	f := funnelFixture(t)

	mustIngest(t, f, "u1", 1, 0)
	mustIngest(t, f, "u1", 2, 1)
	mustIngest(t, f, "u1", 3, 2)
	mustIngest(t, f, "u2", 1, 0)
	mustIngest(t, f, "u2", 2, 1)
	mustIngest(t, f, "u3", 1, 0)

	counts := f.CohortCounts()
	want := []int64{0, 3, 2, 1}
	if len(counts) != len(want) {
		t.Fatalf("CohortCounts length = %d, want %d", len(counts), len(want))
	}
	for i := range want {
		if counts[i] != want[i] {
			t.Fatalf("CohortCounts = %v, want %v", counts, want)
		}
	}
	if !f.Complete("u1") {
		t.Fatalf("Complete(u1) = false, want true")
	}
	if f.Complete("u2") {
		t.Fatalf("Complete(u2) = true, want false")
	}
	if f.Complete("missing") {
		t.Fatalf("Complete(missing) = true, want false")
	}
	if got := f.Stats().Completed; got != 1 {
		t.Fatalf("Completed = %d, want 1", got)
	}
}

func TestWindowExpiryDropsUserState(t *testing.T) {
	f := funnelFixture(t)
	if err := f.SetWindow(5 * time.Minute); err != nil {
		t.Fatalf("SetWindow failed: %v", err)
	}
	mustIngest(t, f, "u1", 1, 0)

	if _, err := f.Ingest("u1", impl.Event{Step: 2, At: at(6)}); !errors.Is(err, impl.ErrStepSkipped) {
		t.Fatalf("late event error = %v, want ErrStepSkipped", err)
	}
	if _, ok := f.Progress("u1"); ok {
		t.Fatalf("expired user still tracked")
	}
	if got := f.Stats().WindowExpired; got != 1 {
		t.Fatalf("WindowExpired = %d, want 1", got)
	}

	mustIngest(t, f, "u2", 1, 0)
	if p := mustIngest(t, f, "u2", 2, 5); p.Step != 2 {
		t.Fatalf("event at window boundary progress = %+v, want step 2", p)
	}
}

func TestCapacityBoundsActiveUsers(t *testing.T) {
	f := funnelFixture(t)
	if err := f.SetMaxUsers(3); err != nil {
		t.Fatalf("SetMaxUsers failed: %v", err)
	}
	for i := 0; i < 5; i++ {
		mustIngest(t, f, fmt.Sprintf("user-%d", i), 1, i)
	}
	if got := f.Stats().ActiveUsers; got != 3 {
		t.Fatalf("ActiveUsers = %d, want 3", got)
	}
	if got := f.Stats().Evicted; got != 2 {
		t.Fatalf("Evicted = %d, want 2", got)
	}
	if err := f.SetMaxUsers(0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetMaxUsers(0) error = %v, want ErrInvalidCapacity", err)
	}
	if err := f.SetMaxUsers(1); err != nil {
		t.Fatalf("SetMaxUsers(1) failed: %v", err)
	}
	if got := f.Stats().ActiveUsers; got != 1 {
		t.Fatalf("ActiveUsers after shrink = %d, want 1", got)
	}
}

func TestResetRemovesUser(t *testing.T) {
	f := funnelFixture(t)
	mustIngest(t, f, "u1", 1, 0)
	mustIngest(t, f, "u1", 2, 1)

	if err := f.Reset("u1"); err != nil {
		t.Fatalf("Reset(u1) failed: %v", err)
	}
	if _, ok := f.Progress("u1"); ok {
		t.Fatalf("user still tracked after Reset")
	}
	if err := f.Reset("u1"); !errors.Is(err, impl.ErrUserNotFound) {
		t.Fatalf("second Reset error = %v, want ErrUserNotFound", err)
	}
	if got := f.Stats().Resets; got != 1 {
		t.Fatalf("Resets = %d, want 1", got)
	}
}

func TestConcurrentUsersAreTracked(t *testing.T) {
	f := funnelFixture(t)

	var wg sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				user := fmt.Sprintf("w%d-%d", id, i)
				if _, err := f.Ingest(user, impl.Event{Step: 1, At: at(0)}); err != nil {
					t.Errorf("Ingest(%s) failed: %v", user, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()

	counts := f.CohortCounts()
	if counts[1] != 300 {
		t.Fatalf("cohort step 1 = %d, want 300", counts[1])
	}
	if got := f.Stats().ActiveUsers; got != 300 {
		t.Fatalf("ActiveUsers = %d, want 300", got)
	}
}

func TestSnapshotRestoreRoundTripAndRejectsCorruption(t *testing.T) {
	f := funnelFixture(t)
	mustIngest(t, f, "u1", 1, 0)
	mustIngest(t, f, "u1", 2, 1)
	mustIngest(t, f, "u1", 3, 2)
	mustIngest(t, f, "u2", 1, 0)
	mustIngest(t, f, "u2", 2, 1)

	payload, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	wantCohort := f.CohortCounts()

	mustIngest(t, f, "u3", 1, 3)
	if err := f.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !f.Complete("u1") {
		t.Fatalf("restored u1 not complete")
	}
	if p, ok := f.Progress("u2"); !ok || p.Step != 2 {
		t.Fatalf("restored u2 progress = %+v ok=%v, want step 2", p, ok)
	}
	if _, ok := f.Progress("u3"); ok {
		t.Fatalf("user created after snapshot survived restore")
	}
	got := f.CohortCounts()
	for i := range wantCohort {
		if got[i] != wantCohort[i] {
			t.Fatalf("restored CohortCounts = %v, want %v", got, wantCohort)
		}
	}

	if err := f.Restore([]byte("not json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := f.Stats().ActiveUsers; got != 2 {
		t.Fatalf("ActiveUsers after rejected restore = %d, want 2", got)
	}
}
