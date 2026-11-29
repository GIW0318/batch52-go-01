package task

import (
	"errors"
	"math"
	"sync"
	"testing"

	impl "gsb/batch52-go-data-crawl-03"
)

func detectorFixture(t *testing.T) *impl.SchemaDriftDetector {
	t.Helper()
	return impl.NewSchemaDriftDetector(impl.DetectorConfig{
		WindowSize:       4,
		MaxFields:        12,
		AlertQuota:       5,
		MissingTolerance: 0.9,
	})
}

func declare(t *testing.T, d *impl.SchemaDriftDetector, source string, fields ...impl.FieldDecl) {
	t.Helper()
	if err := d.Declare(source, fields); err != nil {
		t.Fatalf("Declare(%s) failed: %v", source, err)
	}
}

func observe(t *testing.T, d *impl.SchemaDriftDetector, source string, record map[string]any) {
	t.Helper()
	if err := d.Observe(source, record); err != nil {
		t.Fatalf("Observe(%s) failed: %v", source, err)
	}
}

func kindsOf(events []impl.DriftEvent) map[string]int {
	out := make(map[string]int, len(events))
	for _, ev := range events {
		out[ev.Kind]++
	}
	return out
}

func TestDeclareRejectsInvalidFields(t *testing.T) {
	d := detectorFixture(t)

	if err := d.Declare("", []impl.FieldDecl{{Path: "a", Type: impl.TypeInt}}); !errors.Is(err, impl.ErrSourceRequired) {
		t.Fatalf("blank source error = %v, want ErrSourceRequired", err)
	}
	if err := d.Declare("src-a", []impl.FieldDecl{{Path: "  ", Type: impl.TypeInt}}); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("blank path error = %v, want ErrInvalidField", err)
	}
	if err := d.Declare("src-a", []impl.FieldDecl{{Path: "a", Type: impl.TypeUnknown}}); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("unknown type error = %v, want ErrInvalidField", err)
	}
	dup := []impl.FieldDecl{{Path: "a", Type: impl.TypeInt}, {Path: "a", Type: impl.TypeString}}
	if err := d.Declare("src-a", dup); !errors.Is(err, impl.ErrInvalidField) {
		t.Fatalf("duplicate path error = %v, want ErrInvalidField", err)
	}
}

func TestObserveRequiresDeclaration(t *testing.T) {
	d := detectorFixture(t)

	if err := d.Observe("src-a", map[string]any{"a": 1}); !errors.Is(err, impl.ErrSourceNotDeclared) {
		t.Fatalf("Observe on an undeclared source error = %v, want ErrSourceNotDeclared", err)
	}
	if events := d.Drift("src-a"); len(events) != 0 {
		t.Fatalf("drift events = %v, want none for an undeclared source", events)
	}
}

func TestObserveRejectsEmptyRecord(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})

	if err := d.Observe("src-a", nil); !errors.Is(err, impl.ErrEmptyRecord) {
		t.Fatalf("nil record error = %v, want ErrEmptyRecord", err)
	}
	if err := d.Observe("src-a", map[string]any{}); !errors.Is(err, impl.ErrEmptyRecord) {
		t.Fatalf("empty record error = %v, want ErrEmptyRecord", err)
	}
}

func TestNewFieldReportedAtWindowClose(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})

	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{"a": i, "c": i})
	}
	events := d.Flush("src-a")
	if len(events) != 1 {
		t.Fatalf("events = %+v, want exactly one new field event", events)
	}
	ev := events[0]
	if ev.Path != "c" || ev.Kind != "new_field" || ev.Severity != 1 {
		t.Fatalf("event = %+v, want path c kind new_field severity 1", ev)
	}
	if ev.Window != 0 || ev.Count != 1 {
		t.Fatalf("event = %+v, want window 0 and a single count", ev)
	}
}

func TestTypeWideningThenConflict(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "score", Type: impl.TypeInt})

	observe(t, d, "src-a", map[string]any{"score": 1})
	observe(t, d, "src-a", map[string]any{"score": 1.5})
	observe(t, d, "src-a", map[string]any{"score": 2})
	observe(t, d, "src-a", map[string]any{"score": 3})

	events := d.Flush("src-a")
	if len(events) != 2 {
		t.Fatalf("events = %+v, want one widening and one conflict event", events)
	}
	kinds := kindsOf(events)
	if kinds["type_widened"] != 1 || kinds["type_conflict"] != 1 {
		t.Fatalf("kinds = %v, want one type_widened and one type_conflict", kinds)
	}
	for _, ev := range events {
		if ev.Path != "score" {
			t.Fatalf("event path = %q, want score", ev.Path)
		}
		if ev.Kind == "type_widened" && ev.Severity != 2 {
			t.Fatalf("widening severity = %d, want 2", ev.Severity)
		}
		if ev.Kind == "type_conflict" && ev.Severity != 3 {
			t.Fatalf("conflict severity = %d, want 3", ev.Severity)
		}
	}
}

func TestMissingToleranceGatesMissingAlert(t *testing.T) {
	d := impl.NewSchemaDriftDetector(impl.DetectorConfig{
		WindowSize:       3,
		MaxFields:        12,
		AlertQuota:       5,
		MissingTolerance: 0.9,
	})
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt}, impl.FieldDecl{Path: "b", Type: impl.TypeInt})
	observe(t, d, "src-a", map[string]any{"a": 1})
	observe(t, d, "src-a", map[string]any{"a": 2})
	observe(t, d, "src-a", map[string]any{"a": 3, "b": 4})

	report, err := d.Report("src-a")
	if err != nil {
		t.Fatalf("Report(src-a) failed: %v", err)
	}
	rate := report.MissingRate["b"]
	if math.Abs(rate-2.0/3.0) > 1e-9 {
		t.Fatalf("MissingRate[b] = %v, want %.6f", rate, 2.0/3.0)
	}
	if events := d.Flush("src-a"); len(events) != 0 {
		t.Fatalf("events = %+v, want none while the missing rate stays under tolerance", events)
	}

	declare(t, d, "src-b", impl.FieldDecl{Path: "a", Type: impl.TypeInt}, impl.FieldDecl{Path: "b", Type: impl.TypeInt})
	if err := d.SetTolerance("src-b", 0.5); err != nil {
		t.Fatalf("SetTolerance failed: %v", err)
	}
	observe(t, d, "src-b", map[string]any{"a": 1})
	observe(t, d, "src-b", map[string]any{"a": 2})
	observe(t, d, "src-b", map[string]any{"a": 3, "b": 4})
	events := d.Flush("src-b")
	if len(events) != 1 || events[0].Path != "b" || events[0].Kind != "missing_field" {
		t.Fatalf("events = %+v, want one missing_field event for b", events)
	}
}

func TestWindowAdvancesByObservationCount(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})

	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{"a": i, "c1": i})
	}
	events := d.Flush("src-a")
	if len(events) != 1 || events[0].Window != 0 {
		t.Fatalf("first window events = %+v, want one event in window 0", events)
	}

	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{"a": i, "c2": i})
	}
	events = d.Flush("src-a")
	if len(events) != 1 || events[0].Window != 1 || events[0].Path != "c2" {
		t.Fatalf("second window events = %+v, want c2 in window 1", events)
	}
}

func TestAlertQuotaCollapsesWindowEvents(t *testing.T) {
	d := impl.NewSchemaDriftDetector(impl.DetectorConfig{
		WindowSize:       4,
		MaxFields:        12,
		AlertQuota:       2,
		MissingTolerance: 0.9,
	})
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})

	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{
			"a": i, "f1": 1, "f2": 2, "f3": 3, "f4": 4, "f5": 5,
		})
	}
	events := d.Flush("src-a")
	if len(events) != 1 {
		t.Fatalf("events = %+v, want a single collapsed alert over the quota", events)
	}
	if events[0].Kind != "quota_exceeded" {
		t.Fatalf("event kind = %q, want quota_exceeded", events[0].Kind)
	}
}

func TestArrayOfObjectsMergesIntoSamePath(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "items.name", Type: impl.TypeString})

	observe(t, d, "src-a", map[string]any{
		"items": []any{
			map[string]any{"name": "alpha"},
			map[string]any{"name": "beta"},
		},
	})
	if events := d.Flush("src-a"); len(events) != 0 {
		t.Fatalf("events = %+v, want none for a declared array element path", events)
	}
	stat, ok := d.FieldStat("src-a", "items.name")
	if !ok {
		t.Fatal("FieldStat(items.name) missing after observing an array of objects")
	}
	if stat.Seen != 1 || stat.Type != impl.TypeString {
		t.Fatalf("stat = %+v, want one string observation", stat)
	}
}

func TestNestedObjectFlattensToDottedPath(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "meta.author", Type: impl.TypeString})

	observe(t, d, "src-a", map[string]any{
		"meta": map[string]any{"author": "kim"},
	})
	if events := d.Flush("src-a"); len(events) != 0 {
		t.Fatalf("events = %+v, want none for a declared nested path", events)
	}
	if _, ok := d.FieldStat("src-a", "meta.author"); !ok {
		t.Fatal("FieldStat(meta.author) missing after observing a nested object")
	}
	if _, ok := d.FieldStat("src-a", "meta"); ok {
		t.Fatal("the object container must not be tracked as a field of its own")
	}
}

func TestFieldStatTracksSeenAndMissing(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt}, impl.FieldDecl{Path: "b", Type: impl.TypeInt})

	observe(t, d, "src-a", map[string]any{"a": 1, "b": 2})
	observe(t, d, "src-a", map[string]any{"a": 3})

	statB, ok := d.FieldStat("src-a", "b")
	if !ok {
		t.Fatal("FieldStat(b) missing")
	}
	if statB.Seen != 1 || statB.Missing != 1 {
		t.Fatalf("stat b = %+v, want seen 1 missing 1", statB)
	}
	statA, ok := d.FieldStat("src-a", "a")
	if !ok {
		t.Fatal("FieldStat(a) missing")
	}
	if statA.Seen != 2 || statA.Missing != 0 {
		t.Fatalf("stat a = %+v, want seen 2 missing 0", statA)
	}
}

func TestResetDropsSource(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})
	observe(t, d, "src-a", map[string]any{"a": 1})

	if removed := d.Reset("src-a"); removed != 1 {
		t.Fatalf("Reset returned %d, want 1 tracked field", removed)
	}
	if _, err := d.Report("src-a"); !errors.Is(err, impl.ErrSourceNotDeclared) {
		t.Fatalf("Report after Reset error = %v, want ErrSourceNotDeclared", err)
	}
	if err := d.Observe("src-a", map[string]any{"a": 1}); !errors.Is(err, impl.ErrSourceNotDeclared) {
		t.Fatalf("Observe after Reset error = %v, want ErrSourceNotDeclared", err)
	}
	if removed := d.Reset("src-missing"); removed != 0 {
		t.Fatalf("Reset of an unknown source returned %d, want 0", removed)
	}
}

func TestSnapshotRestoreKeepsDedupe(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})
	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{"a": i, "c": i})
	}

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := detectorFixture(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	events := restored.Flush("src-a")
	if len(events) != 1 || events[0].Path != "c" {
		t.Fatalf("restored events = %+v, want the pending c event exactly once", events)
	}
	if again := restored.Flush("src-a"); len(again) != 0 {
		t.Fatalf("second flush = %+v, want nothing after the alert key was persisted", again)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore of a damaged payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentObserveCountsAll(t *testing.T) {
	d := impl.NewSchemaDriftDetector(impl.DetectorConfig{
		WindowSize:       8,
		MaxFields:        12,
		AlertQuota:       5,
		MissingTolerance: 0.9,
	})
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})

	const workers = 8
	const perWorker = 10
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				if err := d.Observe("src-a", map[string]any{"a": worker*perWorker + j}); err != nil {
					t.Errorf("Observe failed: %v", err)
				}
			}
		}(i)
	}
	wg.Wait()

	report, err := d.Report("src-a")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.Observations != workers*perWorker {
		t.Fatalf("Observations = %d, want %d", report.Observations, workers*perWorker)
	}
}

func TestFlushClearsAndDriftKeepsPending(t *testing.T) {
	d := detectorFixture(t)
	declare(t, d, "src-a", impl.FieldDecl{Path: "a", Type: impl.TypeInt})
	for i := 0; i < 4; i++ {
		observe(t, d, "src-a", map[string]any{"a": i, "c": i})
	}

	if pending := d.Drift("src-a"); len(pending) != 1 {
		t.Fatalf("Drift = %+v, want one pending event", pending)
	}
	if pending := d.Drift("src-a"); len(pending) != 1 {
		t.Fatalf("second Drift = %+v, want the pending event to survive a read", pending)
	}
	if flushed := d.Flush("src-a"); len(flushed) != 1 {
		t.Fatalf("Flush = %+v, want one event", flushed)
	}
	if flushed := d.Flush("src-a"); len(flushed) != 0 {
		t.Fatalf("second Flush = %+v, want an empty queue", flushed)
	}
}
