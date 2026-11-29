package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-analysis-05"
)

var paneBase = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

func hour(n int) time.Time { return paneBase.Add(time.Duration(n) * time.Hour) }

func tumbling(start, end int) impl.WindowSpec {
	return impl.WindowSpec{
		Kind:  impl.KindTumbling,
		Start: hour(start),
		End:   hour(end),
		Size:  time.Duration(end-start) * time.Hour,
	}
}

func openPane(t *testing.T, l *impl.WatermarkPaneLedger, spec impl.WindowSpec) impl.WindowID {
	t.Helper()
	id, err := l.Open(spec)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	return id
}

func ingest(t *testing.T, l *impl.WatermarkPaneLedger, at time.Time, value int64) []impl.Emission {
	t.Helper()
	out, err := l.Ingest(impl.Event{ID: "ev", At: at, Value: value})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	return out
}

func TestOpenRejectsInvalidSpec(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()

	if _, err := l.Open(impl.WindowSpec{}); !errors.Is(err, impl.ErrInvalidWindowSpec) {
		t.Fatalf("zero spec error = %v, want ErrInvalidWindowSpec", err)
	}
	mismatch := tumbling(0, 2)
	mismatch.Size = time.Hour
	if _, err := l.Open(mismatch); !errors.Is(err, impl.ErrInvalidWindowSpec) {
		t.Fatalf("size mismatch error = %v, want ErrInvalidWindowSpec", err)
	}
	wide := impl.WindowSpec{Kind: impl.KindSliding, Start: hour(0), End: hour(2), Size: time.Hour, Slide: 2 * time.Hour}
	if _, err := l.Open(wide); !errors.Is(err, impl.ErrInvalidWindowSpec) {
		t.Fatalf("slide wider than size error = %v, want ErrInvalidWindowSpec", err)
	}
	uneven := impl.WindowSpec{Kind: impl.KindSliding, Start: hour(0), End: hour(1).Add(30 * time.Minute), Size: time.Hour, Slide: time.Hour}
	if _, err := l.Open(uneven); !errors.Is(err, impl.ErrInvalidWindowSpec) {
		t.Fatalf("uneven slide error = %v, want ErrInvalidWindowSpec", err)
	}
	if got := l.Stats().Opened; got != 0 {
		t.Fatalf("Opened after rejected specs = %d, want 0", got)
	}
}

func TestOpenEnforcesPaneLimit(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	spec := impl.WindowSpec{
		Kind:  impl.KindSliding,
		Start: hour(0),
		End:   hour(impl.MaxPanes),
		Size:  time.Hour,
		Slide: time.Hour,
	}
	openPane(t, l, spec)
	if got := l.Stats().OpenPanes; got != impl.MaxPanes {
		t.Fatalf("OpenPanes = %d, want %d", got, impl.MaxPanes)
	}
	if _, err := l.Open(tumbling(0, 1)); !errors.Is(err, impl.ErrWindowLimit) {
		t.Fatalf("extra open error = %v, want ErrWindowLimit", err)
	}
	if got := l.Stats().OpenPanes; got != impl.MaxPanes {
		t.Fatalf("OpenPanes after rejected open = %d, want %d", got, impl.MaxPanes)
	}
}

func TestOpenAssignsDistinctPaneIDs(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	first := openPane(t, l, tumbling(0, 1))
	second := openPane(t, l, tumbling(1, 2))
	if first == second {
		t.Fatalf("pane ids collide: %d", first)
	}

	p1, ok := l.Result(first)
	if !ok || !p1.Start.Equal(hour(0)) || !p1.End.Equal(hour(1)) {
		t.Fatalf("pane 1 = %+v ok=%v, want [0h,1h)", p1, ok)
	}
	p2, ok := l.Result(second)
	if !ok || !p2.Start.Equal(hour(1)) || !p2.End.Equal(hour(2)) {
		t.Fatalf("pane 2 = %+v ok=%v, want [1h,2h)", p2, ok)
	}
	if got := l.Stats().Opened; got != 2 {
		t.Fatalf("Opened = %d, want 2", got)
	}
}

func TestIngestUpdatesMatchingPanes(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))

	out := ingest(t, l, paneBase.Add(30*time.Minute), 5)
	if len(out) != 1 || out[0].Kind != impl.EmitEarly {
		t.Fatalf("emissions = %+v, want one early emission", out)
	}
	if out[0].Pane.ID != id || out[0].Pane.Count != 1 || out[0].Pane.Sum != 5 {
		t.Fatalf("first emission pane = %+v, want id %d count 1 sum 5", out[0].Pane, id)
	}

	out = ingest(t, l, paneBase.Add(45*time.Minute), 7)
	if len(out) != 1 || out[0].Pane.Count != 2 || out[0].Pane.Sum != 12 {
		t.Fatalf("second emission = %+v, want count 2 sum 12", out)
	}

	pane, ok := l.Result(id)
	if !ok || pane.Count != 2 || pane.Sum != 12 || pane.Final {
		t.Fatalf("pane = %+v ok=%v, want open pane with count 2 sum 12", pane, ok)
	}
	if got := l.Stats().EarlyEmissions; got != 2 {
		t.Fatalf("EarlyEmissions = %d, want 2", got)
	}
}

func TestIngestUnmatchedEventIsIgnored(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))

	out, err := l.Ingest(impl.Event{ID: "late", At: hour(3), Value: 9})
	if err != nil {
		t.Fatalf("Ingest outside every pane failed: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("emissions = %+v, want none", out)
	}
	pane, _ := l.Result(id)
	if pane.Count != 0 || pane.Sum != 0 {
		t.Fatalf("pane = %+v, want untouched", pane)
	}
	if got := l.Stats().Dropped; got != 0 {
		t.Fatalf("Dropped = %d, want 0", got)
	}
}

func TestIngestRoutesEventToMultipleSlidingPanes(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	spec := impl.WindowSpec{
		Kind:  impl.KindSliding,
		Start: hour(0),
		End:   hour(2),
		Size:  time.Hour,
		Slide: 30 * time.Minute,
	}
	openPane(t, l, spec)

	out := ingest(t, l, hour(1).Add(5*time.Minute), 3)
	if len(out) != 2 {
		t.Fatalf("emissions = %+v, want two panes", out)
	}
	if out[0].Pane.ID == out[1].Pane.ID {
		t.Fatalf("both emissions point at pane %d, want distinct panes", out[0].Pane.ID)
	}
	for _, e := range out {
		if e.Pane.Count != 1 || e.Pane.Sum != 3 {
			t.Fatalf("pane %d = %+v, want count 1 sum 3", e.Pane.ID, e.Pane)
		}
	}
	if got := l.Stats().OpenPanes; got != 4 {
		t.Fatalf("OpenPanes = %d, want 4", got)
	}
}

func TestIngestDroppedAfterFinalize(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))
	ingest(t, l, paneBase.Add(10*time.Minute), 1)

	out, err := l.Advance(hour(1))
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if len(out) != 1 || out[0].Kind != impl.EmitFinal || !out[0].Pane.Final {
		t.Fatalf("advance emissions = %+v, want one final emission", out)
	}

	late := ingest(t, l, paneBase.Add(30*time.Minute), 4)
	if len(late) != 0 {
		t.Fatalf("late emissions = %+v, want none", late)
	}
	pane, _ := l.Result(id)
	if pane.Count != 1 || pane.Sum != 1 {
		t.Fatalf("finalized pane = %+v, want count 1 sum 1", pane)
	}
	if got := l.Stats().Dropped; got != 1 {
		t.Fatalf("Dropped = %d, want 1", got)
	}
}

func TestAdvanceFinalizesPanesPastLateness(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	if err := l.SetAllowedLateness(10 * time.Minute); err != nil {
		t.Fatalf("SetAllowedLateness failed: %v", err)
	}
	id := openPane(t, l, tumbling(0, 1))
	ingest(t, l, paneBase.Add(30*time.Minute), 2)

	out, err := l.Advance(hour(1))
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("emissions at end = %+v, want none inside lateness", out)
	}
	if pane, _ := l.Result(id); pane.Final {
		t.Fatalf("pane finalised inside lateness")
	}

	out, err = l.Advance(hour(1).Add(10 * time.Minute))
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if len(out) != 1 || out[0].Kind != impl.EmitFinal {
		t.Fatalf("emissions after lateness = %+v, want one final", out)
	}
	if !out[0].Pane.Final || out[0].Pane.Count != 1 || out[0].Pane.Sum != 2 {
		t.Fatalf("final pane = %+v, want count 1 sum 2", out[0].Pane)
	}
	if got := l.Stats().FinalEmissions; got != 1 {
		t.Fatalf("FinalEmissions = %d, want 1", got)
	}
}

func TestAdvanceDoesNotFinalizeBeforeLateness(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	if err := l.SetAllowedLateness(10 * time.Minute); err != nil {
		t.Fatalf("SetAllowedLateness failed: %v", err)
	}
	id := openPane(t, l, tumbling(0, 1))

	if _, err := l.Advance(hour(1).Add(5 * time.Minute)); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	pending := l.Pending()
	if len(pending) != 1 || pending[0] != id {
		t.Fatalf("Pending = %v, want [%d]", pending, id)
	}
	if pane, _ := l.Result(id); pane.Final {
		t.Fatalf("pane finalised before end plus lateness")
	}
}

func TestPendingListsActivePanesSorted(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	first := openPane(t, l, tumbling(0, 1))
	second := openPane(t, l, tumbling(1, 2))
	third := openPane(t, l, tumbling(2, 3))

	if _, err := l.Close(second); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	pending := l.Pending()
	if len(pending) != 2 || pending[0] != first || pending[1] != third {
		t.Fatalf("Pending = %v, want [%d %d]", pending, first, third)
	}

	if _, err := l.Advance(hour(3)); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if got := l.Pending(); len(got) != 0 {
		t.Fatalf("Pending after advance = %v, want empty", got)
	}
}

func TestCloseFinalizesImmediately(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))
	ingest(t, l, paneBase.Add(20*time.Minute), 6)

	pane, err := l.Close(id)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !pane.Final || pane.Count != 1 || pane.Sum != 6 {
		t.Fatalf("closed pane = %+v, want final count 1 sum 6", pane)
	}
	if _, err := l.Close(id); !errors.Is(err, impl.ErrPaneFinalized) {
		t.Fatalf("second Close error = %v, want ErrPaneFinalized", err)
	}
	if _, err := l.Close(9999); !errors.Is(err, impl.ErrPaneNotFound) {
		t.Fatalf("Close(unknown) error = %v, want ErrPaneNotFound", err)
	}
	if got := l.Stats().Closed; got != 1 {
		t.Fatalf("Closed = %d, want 1", got)
	}
}

func TestRetractRemovesPane(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))
	ingest(t, l, paneBase.Add(20*time.Minute), 1)

	if err := l.Retract(id); err != nil {
		t.Fatalf("Retract failed: %v", err)
	}
	if _, ok := l.Result(id); ok {
		t.Fatalf("pane still present after Retract")
	}
	if err := l.Retract(id); !errors.Is(err, impl.ErrPaneNotFound) {
		t.Fatalf("second Retract error = %v, want ErrPaneNotFound", err)
	}

	final := openPane(t, l, tumbling(1, 2))
	if _, err := l.Close(final); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := l.Retract(final); !errors.Is(err, impl.ErrPaneFinalized) {
		t.Fatalf("Retract(final) error = %v, want ErrPaneFinalized", err)
	}
	if got := l.Stats().Retracted; got != 1 {
		t.Fatalf("Retracted = %d, want 1", got)
	}
}

func TestSetAllowedLatenessRejectsNegative(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()

	if err := l.SetAllowedLateness(-time.Second); !errors.Is(err, impl.ErrInvalidLateness) {
		t.Fatalf("negative lateness error = %v, want ErrInvalidLateness", err)
	}
	if err := l.SetAllowedLateness(5 * time.Minute); err != nil {
		t.Fatalf("SetAllowedLateness(valid) failed: %v", err)
	}
	if got := l.Stats().AllowedLateness; got != 5*time.Minute {
		t.Fatalf("AllowedLateness = %v, want 5m", got)
	}
	if err := l.SetAllowedLateness(0); err != nil {
		t.Fatalf("SetAllowedLateness(0) failed: %v", err)
	}
}

func TestConcurrentIngestAndAdvance(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	id := openPane(t, l, tumbling(0, 1))

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := l.Ingest(impl.Event{ID: "e", At: paneBase.Add(10 * time.Minute), Value: 1}); err != nil {
					t.Errorf("Ingest failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	pane, ok := l.Result(id)
	if !ok || pane.Count != 400 || pane.Sum != 400 {
		t.Fatalf("pane = %+v ok=%v, want count 400 sum 400", pane, ok)
	}
	out, err := l.Advance(hour(1))
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if len(out) != 1 || !out[0].Pane.Final {
		t.Fatalf("final emissions = %+v, want one", out)
	}
}

func TestSnapshotRestoreRoundTripAndRejectsCorruption(t *testing.T) {
	l := impl.NewWatermarkPaneLedger()
	first := openPane(t, l, tumbling(0, 1))
	second := openPane(t, l, tumbling(1, 2))
	ingest(t, l, paneBase.Add(10*time.Minute), 2)
	ingest(t, l, paneBase.Add(20*time.Minute), 3)
	ingest(t, l, hour(1).Add(20*time.Minute), 4)

	payload, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if _, err := l.Advance(hour(3)); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if p, _ := l.Result(first); !p.Final {
		t.Fatalf("pane not finalised before restore")
	}

	if err := l.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	p1, ok := l.Result(first)
	if !ok || p1.Final || p1.Count != 2 || p1.Sum != 5 {
		t.Fatalf("restored first pane = %+v ok=%v, want open count 2 sum 5", p1, ok)
	}
	p2, ok := l.Result(second)
	if !ok || p2.Count != 1 || p2.Sum != 4 {
		t.Fatalf("restored second pane = %+v ok=%v, want count 1 sum 4", p2, ok)
	}
	if got := l.Stats().OpenPanes; got != 2 {
		t.Fatalf("OpenPanes after restore = %d, want 2", got)
	}
	if !l.Stats().Watermark.IsZero() {
		t.Fatalf("Watermark after restore = %v, want zero", l.Stats().Watermark)
	}

	if err := l.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Stats().OpenPanes; got != 2 {
		t.Fatalf("OpenPanes after rejected restore = %d, want 2", got)
	}
}
