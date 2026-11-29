package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl2-03"
)

var detNow = time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)

func newDetector(t *testing.T) *impl.PageChangeDetector {
	t.Helper()
	d := impl.NewPageChangeDetector(impl.Config{
		MaxTargets:        3,
		MaxVersions:       5,
		MaxDiffBlocks:     4,
		MaxNoiseSelectors: 4,
		DefaultInterval:   time.Minute,
		BackoffBase:       5 * time.Second,
		BackoffMax:        20 * time.Second,
	})
	d.SetNow(detNow)
	return d
}

func addTarget(t *testing.T, d *impl.PageChangeDetector, id string) {
	t.Helper()
	target := impl.Target{ID: id, URL: "https://example.com/" + id}
	if err := d.AddTarget(id, target); err != nil {
		t.Fatalf("AddTarget(%s) failed: %v", id, err)
	}
}

func document(parts ...string) impl.Document {
	doc := impl.Document{}
	for i := 0; i+1 < len(parts); i += 2 {
		doc.Blocks = append(doc.Blocks, impl.Block{Key: parts[i], HTML: parts[i+1]})
	}
	return doc
}

func ingest(t *testing.T, d *impl.PageChangeDetector, id string, doc impl.Document, at time.Time) impl.Diff {
	t.Helper()
	diff, err := d.Ingest(id, doc, at)
	if err != nil {
		t.Fatalf("Ingest(%s) failed: %v", id, err)
	}
	return diff
}

func hashOf(t *testing.T, d *impl.PageChangeDetector, html string) impl.Hash {
	t.Helper()
	hash, err := d.Fingerprint(document("main", html))
	if err != nil {
		t.Fatalf("Fingerprint failed: %v", err)
	}
	return hash
}

func TestAddTargetRejectsBlankFields(t *testing.T) {
	d := newDetector(t)

	if err := d.AddTarget("", impl.Target{ID: "", URL: "https://example.com/a"}); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("blank target id error = %v, want ErrInvalidTarget", err)
	}
	if err := d.AddTarget("t1", impl.Target{ID: "t1", URL: "   "}); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("blank url error = %v, want ErrInvalidTarget", err)
	}
}

func TestAddTargetRejectsDuplicateAndLimit(t *testing.T) {
	d := newDetector(t)

	addTarget(t, d, "t1")
	addTarget(t, d, "t2")
	addTarget(t, d, "t3")
	if err := d.AddTarget("t1", impl.Target{ID: "t1", URL: "https://example.com/again"}); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate target error = %v, want ErrTargetExists", err)
	}
	if err := d.AddTarget("t4", impl.Target{ID: "t4", URL: "https://example.com/t4"}); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("over-limit target error = %v, want ErrTargetLimit", err)
	}
}

func TestSetNoiseRequiresKnownTarget(t *testing.T) {
	d := newDetector(t)

	if err := d.SetNoise("ghost", []string{"ad"}); !errors.Is(err, impl.ErrUnknownTarget) {
		t.Fatalf("unknown noise target error = %v, want ErrUnknownTarget", err)
	}
}

func TestIngestRejectsUnknownTarget(t *testing.T) {
	d := newDetector(t)

	_, err := d.Ingest("ghost", document("main", "<p>x</p>"), detNow)
	if !errors.Is(err, impl.ErrUnknownTarget) {
		t.Fatalf("unknown ingest target error = %v, want ErrUnknownTarget", err)
	}
}

func TestFingerprintDropsScriptStyleAndComments(t *testing.T) {
	d := newDetector(t)

	plain := hashOf(t, d, `<p>hello</p>`)
	noisy := hashOf(t, d, `<!-- build 42 --><script>var x = 1;</script><style>.a{color:red}</style><p>hello</p>`)
	if plain == "" {
		t.Fatal("fingerprint is empty")
	}
	if plain != noisy {
		t.Fatalf("script/style/comment changed the fingerprint: %q vs %q", plain, noisy)
	}
	different := hashOf(t, d, `<p>hello world</p>`)
	if different == plain {
		t.Fatalf("visible text change kept the fingerprint %q", plain)
	}
}

func TestFingerprintCollapsesWhitespace(t *testing.T) {
	d := newDetector(t)

	tight := hashOf(t, d, `<p>hello world</p>`)
	loose := hashOf(t, d, "<p>  hello\n\tworld  </p>")
	if tight != loose {
		t.Fatalf("whitespace changed the fingerprint: %q vs %q", tight, loose)
	}
}

func TestFingerprintSortsWhitelistedAttributes(t *testing.T) {
	d := newDetector(t)

	withNoise := hashOf(t, d, `<a href="/x" class="c" data-track="1">hi</a>`)
	ordered := hashOf(t, d, `<a class="c" href="/x">hi</a>`)
	if withNoise != ordered {
		t.Fatalf("attribute order or non-whitelisted attribute changed the fingerprint: %q vs %q", withNoise, ordered)
	}
	moved := hashOf(t, d, `<a class="c" href="/y">hi</a>`)
	if moved == ordered {
		t.Fatalf("whitelisted attribute value change kept the fingerprint %q", ordered)
	}
}

func TestFirstIngestEstablishesBaseline(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")

	diff := ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)
	if len(diff.Blocks) != 0 {
		t.Fatalf("baseline diff blocks = %+v, want none", diff.Blocks)
	}
	if diff.TargetID != "t1" || diff.Version == "" {
		t.Fatalf("baseline diff = %+v, want target id and version", diff)
	}
	stats := d.Stats()
	if stats.Targets != 1 || stats.Versions != 1 {
		t.Fatalf("stats = %+v, want Targets=1 Versions=1", stats)
	}
	if changes, err := d.Changes("t1", time.Time{}); err != nil || len(changes) != 0 {
		t.Fatalf("baseline changes = %d, err = %v, want none", len(changes), err)
	}
}

func TestIngestReportsAddedBlock(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)

	diff := ingest(t, d, "t1", document("main", "<p>v1</p>", "side", "<p>new</p>"), detNow.Add(time.Minute))
	if len(diff.Blocks) != 1 {
		t.Fatalf("added diff blocks = %+v, want exactly one", diff.Blocks)
	}
	change := diff.Blocks[0]
	if change.Key != "side" || change.Kind != impl.ChangeAdded {
		t.Fatalf("added change = %+v, want side/added", change)
	}
	if change.Before != "" || change.After == "" {
		t.Fatalf("added hashes = before %q after %q, want empty before and non-empty after", change.Before, change.After)
	}
}

func TestIngestReportsRemovedBlock(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	ingest(t, d, "t1", document("main", "<p>v1</p>", "side", "<p>old</p>"), detNow)

	diff := ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow.Add(time.Minute))
	if len(diff.Blocks) != 1 {
		t.Fatalf("removed diff blocks = %+v, want exactly one", diff.Blocks)
	}
	change := diff.Blocks[0]
	if change.Key != "side" || change.Kind != impl.ChangeRemoved {
		t.Fatalf("removed change = %+v, want side/removed", change)
	}
	if change.After != "" || change.Before == "" {
		t.Fatalf("removed hashes = before %q after %q, want non-empty before and empty after", change.Before, change.After)
	}
}

func TestNoiseBlocksAreExcluded(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	if err := d.SetNoise("t1", []string{"ad"}); err != nil {
		t.Fatalf("SetNoise failed: %v", err)
	}
	ingest(t, d, "t1", document("main", "<p>v1</p>", "ad", "<p>ad-v1</p>"), detNow)

	noiseOnly := ingest(t, d, "t1", document("main", "<p>v1</p>", "ad", "<p>ad-v2</p>"), detNow.Add(time.Minute))
	if len(noiseOnly.Blocks) != 0 {
		t.Fatalf("noise change produced blocks %+v, want none", noiseOnly.Blocks)
	}

	withNewBlock := ingest(t, d, "t1", document("main", "<p>v1</p>", "ad", "<p>ad-v2</p>", "footer", "<p>f1</p>"), detNow.Add(2*time.Minute))
	if len(withNewBlock.Blocks) != 1 || withNewBlock.Blocks[0].Key != "footer" {
		t.Fatalf("non-noise change = %+v, want only footer", withNewBlock.Blocks)
	}
}

func TestChangesReturnsPendingAndAckClears(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)
	diff := ingest(t, d, "t1", document("main", "<p>v1</p>", "side", "<p>new</p>"), detNow.Add(time.Minute))

	pending, err := d.Changes("t1", time.Time{})
	if err != nil {
		t.Fatalf("Changes failed: %v", err)
	}
	if len(pending) != 1 || pending[0].Acked || pending[0].Version != diff.Version {
		t.Fatalf("pending changes = %+v, want one unacked diff %q", pending, diff.Version)
	}
	if err := d.Ack("t1", diff.Version); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if remaining, err := d.Changes("t1", time.Time{}); err != nil || len(remaining) != 0 {
		t.Fatalf("changes after ack = %d, err = %v, want none", len(remaining), err)
	}
	if err := d.Ack("t1", diff.Version); !errors.Is(err, impl.ErrUnknownVersion) {
		t.Fatalf("second ack error = %v, want ErrUnknownVersion", err)
	}
	if got := d.Stats().Pending; got != 0 {
		t.Fatalf("Stats().Pending = %d, want 0", got)
	}
}

func TestSetIntervalValidatesAndUpdatesNextRun(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)

	if err := d.SetInterval("t1", 0); !errors.Is(err, impl.ErrInvalidInterval) {
		t.Fatalf("zero interval error = %v, want ErrInvalidInterval", err)
	}
	if err := d.SetInterval("t1", 90*time.Second); err != nil {
		t.Fatalf("SetInterval failed: %v", err)
	}
	ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)
	next, err := d.NextRun("t1")
	if err != nil {
		t.Fatalf("NextRun failed: %v", err)
	}
	if !next.Equal(detNow.Add(90 * time.Second)) {
		t.Fatalf("NextRun = %v, want %v", next, detNow.Add(90*time.Second))
	}
}

func TestBackoffGrowsThenRelaxes(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	d.SetNow(detNow)

	steps := []struct {
		outcome impl.Outcome
		want    time.Duration
	}{
		{impl.FetchError, 5 * time.Second},
		{impl.FetchError, 10 * time.Second},
		{impl.FetchError, 20 * time.Second},
		{impl.FetchError, 20 * time.Second},
		{impl.FetchOK, time.Minute},
	}
	for i, step := range steps {
		if err := d.Backoff("t1", step.outcome); err != nil {
			t.Fatalf("Backoff step %d failed: %v", i, err)
		}
		next, err := d.NextRun("t1")
		if err != nil {
			t.Fatalf("NextRun step %d failed: %v", i, err)
		}
		if !next.Equal(detNow.Add(step.want)) {
			t.Fatalf("step %d NextRun = %v, want %v", i, next, detNow.Add(step.want))
		}
	}
	if got := d.Stats().Backoffs; got != 0 {
		t.Fatalf("Stats().Backoffs after success = %d, want 0", got)
	}
}

func TestSnapshotRestorePreservesTargets(t *testing.T) {
	d := newDetector(t)
	addTarget(t, d, "t1")
	ingest(t, d, "t1", document("main", "<p>v1</p>"), detNow)
	ingest(t, d, "t1", document("main", "<p>v1</p>", "side", "<p>new</p>"), detNow.Add(time.Minute))

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newDetector(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats()
	if stats.Targets != 1 || stats.Versions != 2 {
		t.Fatalf("restored stats = %+v, want Targets=1 Versions=2", stats)
	}
	changes, err := restored.Changes("t1", time.Time{})
	if err != nil {
		t.Fatalf("restored Changes failed: %v", err)
	}
	if len(changes) != 1 || len(changes[0].Blocks) != 1 || changes[0].Blocks[0].Key != "side" {
		t.Fatalf("restored changes = %+v, want one pending side block", changes)
	}
	if err := restored.Restore([]byte("]}broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Targets; got != 1 {
		t.Fatalf("Stats().Targets after rejected restore = %d, want 1", got)
	}
}
