package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-other2-01"
)

func judgeFixture(t *testing.T, notes []impl.Note) *impl.RhythmJudge {
	t.Helper()
	j := impl.NewRhythmJudge()
	if err := j.SetWindows(impl.Windows{Perfect: 30, Good: 60, Hit: 100}); err != nil {
		t.Fatalf("SetWindows failed: %v", err)
	}
	if err := j.LoadChart(impl.Chart{Lanes: 4, Notes: notes}); err != nil {
		t.Fatalf("LoadChart failed: %v", err)
	}
	return j
}

func judgementIDs(js []impl.Judgement) []int {
	out := make([]int, 0, len(js))
	for _, j := range js {
		out = append(out, j.NoteID)
	}
	return out
}

func judgementKinds(js []impl.Judgement) []string {
	out := make([]string, 0, len(js))
	for _, j := range js {
		out = append(out, j.Kind)
	}
	return out
}

func TestLoadChartRejectsNoteOnUnknownLane(t *testing.T) {
	j := impl.NewRhythmJudge()
	err := j.LoadChart(impl.Chart{Lanes: 2, Notes: []impl.Note{{ID: 1, Lane: 2, At: 100}}})
	if !errors.Is(err, impl.ErrInvalidLane) {
		t.Fatalf("LoadChart with out-of-range lane error = %v, want ErrInvalidLane", err)
	}
}

func TestLoadChartRejectsTooManyNotes(t *testing.T) {
	notes := make([]impl.Note, impl.MaxChartNotes+1)
	for i := range notes {
		notes[i] = impl.Note{ID: i, Lane: 0, At: int64(i)}
	}
	j := impl.NewRhythmJudge()
	err := j.LoadChart(impl.Chart{Lanes: 1, Notes: notes})
	if !errors.Is(err, impl.ErrChartTooLarge) {
		t.Fatalf("LoadChart with %d notes error = %v, want ErrChartTooLarge", len(notes), err)
	}
}

func TestSetOffsetRejectsOutOfRange(t *testing.T) {
	j := impl.NewRhythmJudge()
	if err := j.SetOffset(impl.MaxOffsetMS + 1); !errors.Is(err, impl.ErrOffsetRange) {
		t.Fatalf("SetOffset(%d) error = %v, want ErrOffsetRange", impl.MaxOffsetMS+1, err)
	}
	if err := j.SetOffset(-(impl.MaxOffsetMS + 1)); !errors.Is(err, impl.ErrOffsetRange) {
		t.Fatalf("SetOffset(%d) error = %v, want ErrOffsetRange", -(impl.MaxOffsetMS + 1), err)
	}
}

func TestSetWindowsRequiresStrictlyIncreasingTiers(t *testing.T) {
	j := impl.NewRhythmJudge()
	if err := j.SetWindows(impl.Windows{Perfect: 50, Good: 50, Hit: 100}); !errors.Is(err, impl.ErrBadWindows) {
		t.Fatalf("equal perfect/good windows error = %v, want ErrBadWindows", err)
	}
	if err := j.SetWindows(impl.Windows{Perfect: 0, Good: 60, Hit: 100}); !errors.Is(err, impl.ErrBadWindows) {
		t.Fatalf("zero perfect window error = %v, want ErrBadWindows", err)
	}
}

func TestOffsetAlignsInputToChartNote(t *testing.T) {
	j := impl.NewRhythmJudge()
	if err := j.SetWindows(impl.Windows{Perfect: 30, Good: 60, Hit: 100}); err != nil {
		t.Fatalf("SetWindows failed: %v", err)
	}
	if err := j.SetOffset(50); err != nil {
		t.Fatalf("SetOffset(50) failed: %v", err)
	}
	if err := j.LoadChart(impl.Chart{Lanes: 2, Notes: []impl.Note{{ID: 1, Lane: 0, At: 1000}}}); err != nil {
		t.Fatalf("LoadChart failed: %v", err)
	}
	if err := j.Press(0, 1050); err != nil {
		t.Fatalf("Press failed: %v", err)
	}
	got, err := j.Tick(1050)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if len(got) != 1 || got[0].Kind != impl.KindPerfect || got[0].Delta != 0 {
		t.Fatalf("judgements = %+v, want one perfect with adjusted delta 0", got)
	}
}

func TestPressMapsDeviationToGoodAndHitTiers(t *testing.T) {
	j := judgeFixture(t, []impl.Note{
		{ID: 1, Lane: 0, At: 1000},
		{ID: 2, Lane: 0, At: 2000},
		{ID: 3, Lane: 0, At: 3000},
	})
	if err := j.Press(0, 1040); err != nil {
		t.Fatalf("Press good failed: %v", err)
	}
	if err := j.Press(0, 2080); err != nil {
		t.Fatalf("Press hit failed: %v", err)
	}
	if err := j.Press(0, 3000); err != nil {
		t.Fatalf("Press perfect failed: %v", err)
	}
	got, err := j.Tick(3000)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	wantIDs := []int{1, 2, 3}
	wantKinds := []string{impl.KindGood, impl.KindHit, impl.KindPerfect}
	if !reflect.DeepEqual(judgementIDs(got), wantIDs) {
		t.Fatalf("judgement ids = %v, want %v", judgementIDs(got), wantIDs)
	}
	if !reflect.DeepEqual(judgementKinds(got), wantKinds) {
		t.Fatalf("judgement kinds = %v, want %v", judgementKinds(got), wantKinds)
	}
	if c, m := j.Combo(); c != 3 || m != 3 {
		t.Fatalf("Combo() = (%d,%d), want (3,3)", c, m)
	}
}

func TestPressOutsideWindowLeavesNoteToMiss(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 1, Lane: 0, At: 1000}})
	if err := j.Press(0, 1200); err != nil {
		t.Fatalf("Press outside window returned error: %v", err)
	}
	got, err := j.Tick(1200)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if len(got) != 1 || got[0].Kind != impl.KindMiss {
		t.Fatalf("judgements = %+v, want a single miss", got)
	}
	if c, m := j.Combo(); c != 0 || m != 0 {
		t.Fatalf("Combo() = (%d,%d), want (0,0)", c, m)
	}
}

func TestMissIsEmittedOnceAndSortedByNoteTime(t *testing.T) {
	j := judgeFixture(t, []impl.Note{
		{ID: 1, Lane: 0, At: 1000},
		{ID: 2, Lane: 1, At: 900},
	})
	first, err := j.Tick(2000)
	if err != nil {
		t.Fatalf("first Tick failed: %v", err)
	}
	if ids := judgementIDs(first); !reflect.DeepEqual(ids, []int{2, 1}) {
		t.Fatalf("miss order = %v, want [2 1]", ids)
	}
	for _, jd := range first {
		if jd.Kind != impl.KindMiss {
			t.Fatalf("kind = %q, want miss", jd.Kind)
		}
	}
	second, err := j.Tick(2100)
	if err != nil {
		t.Fatalf("second Tick failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("second Tick emitted %d judgements, want 0", len(second))
	}
}

func TestHoldNoteSettlesHeadAndTail(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 5, Lane: 1, At: 1000, Hold: true, Duration: 500}})
	if err := j.Press(1, 1000); err != nil {
		t.Fatalf("Press failed: %v", err)
	}
	head, err := j.Tick(1000)
	if err != nil {
		t.Fatalf("Tick after press failed: %v", err)
	}
	if len(head) != 1 || !head[0].Head || head[0].Kind != impl.KindPerfect {
		t.Fatalf("head judgement = %+v, want one perfect head", head)
	}
	if err := j.Release(1, 1500); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	tail, err := j.Tick(1500)
	if err != nil {
		t.Fatalf("Tick after release failed: %v", err)
	}
	if len(tail) != 1 || tail[0].Head || tail[0].NoteID != 5 || tail[0].Kind != impl.KindPerfect {
		t.Fatalf("tail judgement = %+v, want one perfect tail for note 5", tail)
	}
	if c, m := j.Combo(); c != 2 || m != 2 {
		t.Fatalf("Combo() = (%d,%d), want (2,2)", c, m)
	}
}

func TestHoldEarlyReleaseBreaksComboButKeepsHead(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 7, Lane: 2, At: 1000, Hold: true, Duration: 500}})
	if err := j.Press(2, 1000); err != nil {
		t.Fatalf("Press failed: %v", err)
	}
	if _, err := j.Tick(1000); err != nil {
		t.Fatalf("Tick after press failed: %v", err)
	}
	if err := j.Release(2, 1200); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	got, err := j.Tick(1200)
	if err != nil {
		t.Fatalf("Tick after early release failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("early release emitted %d judgements, want 0", len(got))
	}
	if c, m := j.Combo(); c != 0 || m != 1 {
		t.Fatalf("Combo() = (%d,%d), want current 0 max 1", c, m)
	}
}

func TestDuplicatePressDoesNotRescoreSameNote(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 3, Lane: 0, At: 1000}})
	if err := j.Press(0, 1000); err != nil {
		t.Fatalf("first Press failed: %v", err)
	}
	if err := j.Press(0, 1010); err != nil {
		t.Fatalf("second Press failed: %v", err)
	}
	got, err := j.Tick(1000)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if len(got) != 1 || got[0].NoteID != 3 {
		t.Fatalf("judgements = %+v, want exactly one for note 3", got)
	}
	if c, m := j.Combo(); c != 1 || m != 1 {
		t.Fatalf("Combo() = (%d,%d), want (1,1)", c, m)
	}
}

func TestInputsAreOrderedByTimestampNotArrival(t *testing.T) {
	j := judgeFixture(t, []impl.Note{
		{ID: 1, Lane: 0, At: 1000},
		{ID: 2, Lane: 0, At: 1200},
	})
	if err := j.Press(0, 1200); err != nil {
		t.Fatalf("Press later note first failed: %v", err)
	}
	if err := j.Press(0, 1000); err != nil {
		t.Fatalf("Press earlier note second failed: %v", err)
	}
	got, err := j.Tick(1300)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if ids := judgementIDs(got); !reflect.DeepEqual(ids, []int{1, 2}) {
		t.Fatalf("judgement order = %v, want [1 2]", ids)
	}
}

func TestResultAggregatesTiersAndMisses(t *testing.T) {
	j := judgeFixture(t, []impl.Note{
		{ID: 1, Lane: 0, At: 1000},
		{ID: 2, Lane: 0, At: 2000},
		{ID: 3, Lane: 0, At: 3000},
	})
	if err := j.Press(0, 1000); err != nil {
		t.Fatalf("Press perfect failed: %v", err)
	}
	if err := j.Press(0, 2040); err != nil {
		t.Fatalf("Press good failed: %v", err)
	}
	if _, err := j.Tick(3200); err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	score, err := j.Result()
	if err != nil {
		t.Fatalf("Result failed: %v", err)
	}
	if score.Perfect != 1 || score.Good != 1 || score.Hit != 0 || score.Miss != 1 {
		t.Fatalf("tier counts = %+v, want perfect 1 good 1 hit 0 miss 1", score)
	}
	if score.Total != 3 {
		t.Fatalf("Total = %d, want 3", score.Total)
	}
	if score.Combo != 0 || score.MaxCombo != 2 {
		t.Fatalf("combo fields = current %d max %d, want 0 and 2", score.Combo, score.MaxCombo)
	}
}

func TestSnapshotRestoreKeepsPendingJudgement(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 9, Lane: 3, At: 1000}})
	if err := j.Press(3, 1000); err != nil {
		t.Fatalf("Press failed: %v", err)
	}
	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}
	restored := impl.NewRhythmJudge()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := restored.Tick(1000)
	if err != nil {
		t.Fatalf("Tick after Restore failed: %v", err)
	}
	if len(got) != 1 || got[0].NoteID != 9 || got[0].Kind != impl.KindPerfect {
		t.Fatalf("restored judgement = %+v, want perfect for note 9", got)
	}
	if c, m := restored.Combo(); c != 1 || m != 1 {
		t.Fatalf("restored Combo() = (%d,%d), want (1,1)", c, m)
	}
}

func TestConcurrentPressSettlesNoteExactlyOnce(t *testing.T) {
	j := judgeFixture(t, []impl.Note{{ID: 11, Lane: 0, At: 1000}})
	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = j.Press(0, 1000)
		}()
	}
	wg.Wait()
	got, err := j.Tick(1000)
	if err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if len(got) != 1 || got[0].NoteID != 11 {
		t.Fatalf("judgements = %+v, want exactly one for note 11", got)
	}
	if c, m := j.Combo(); c != 1 || m != 1 {
		t.Fatalf("Combo() = (%d,%d), want (1,1)", c, m)
	}
}
