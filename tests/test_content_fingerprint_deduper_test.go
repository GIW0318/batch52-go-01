package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl-02"
)

var deduperNow = time.Date(2026, 11, 19, 7, 15, 0, 0, time.UTC)

const (
	baseArticle      = "the quick brown fox jumps over the lazy dog while the midday sun warms the quiet river bank and a small boat drifts past the old wooden bridge near the village green"
	variantArticle   = "the quick brown fox leaps over the lazy dog while the midday sun warms the quiet river bank and a large boat drifts past the old stone bridge near the village green"
	unrelatedArticle = "quarterly revenue guidance raised after strong demand for industrial pumps across northern distributors and the board approved a new share buyback program"
)

func deduperFixture(t *testing.T) *impl.ContentFingerprintDeduper {
	t.Helper()
	d := impl.NewContentFingerprintDeduper(impl.DeduperConfig{
		Bands:      16,
		MaxRecords: 4,
		Threshold:  12,
		MinLength:  8,
	})
	d.SetNow(deduperNow)
	return d
}

func benchText(n int) string {
	parts := make([]string, 0, 8)
	for k := 0; k < 8; k++ {
		parts = append(parts, fmt.Sprintf("w%dx%d", n, k))
	}
	return strings.Join(parts, " ")
}

func TestTokensStripScriptStyleAndMarkup(t *testing.T) {
	d := deduperFixture(t)

	got := d.Tokens("<style>body{color:red}</style><script>alert(1)</script>Hello, <b>World</b>!")
	want := []string{"hello", "world"}
	if len(got) != len(want) {
		t.Fatalf("Tokens() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Tokens() = %v, want %v", got, want)
		}
	}
}

func TestAddRejectsEmptyText(t *testing.T) {
	d := deduperFixture(t)

	if err := d.Add("doc-1", ""); !errors.Is(err, impl.ErrEmptyText) {
		t.Fatalf("Add of an empty string error = %v, want ErrEmptyText", err)
	}
	if err := d.Add("doc-2", "<style>p{}</style>   "); !errors.Is(err, impl.ErrEmptyText) {
		t.Fatalf("Add of markup only error = %v, want ErrEmptyText", err)
	}
}

func TestAddRejectsShortText(t *testing.T) {
	d := deduperFixture(t)

	if err := d.Add("doc-1", "tiny"); !errors.Is(err, impl.ErrShortText) {
		t.Fatalf("Add of a short text error = %v, want ErrShortText", err)
	}
	if _, ok := d.Record("doc-1"); ok {
		t.Fatal("a rejected short text must not be recorded")
	}
}

func TestRecordReportsFingerprintShape(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	rec, ok := d.Record("doc-1")
	if !ok {
		t.Fatal("Record(doc-1) not found after Add")
	}
	if len(rec.Bands) != 16 {
		t.Fatalf("band count = %d, want 16", len(rec.Bands))
	}
	if rec.Length != len([]rune(baseArticle)) {
		t.Fatalf("Length = %d, want %d", rec.Length, len([]rune(baseArticle)))
	}
	if !rec.FirstSeen.Equal(deduperNow) {
		t.Fatalf("FirstSeen = %v, want %v", rec.FirstSeen, deduperNow)
	}
	if !rec.UpdatedAt.Equal(deduperNow) {
		t.Fatalf("UpdatedAt = %v, want %v", rec.UpdatedAt, deduperNow)
	}
}

func TestQueryMatchesIdenticalText(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	res := d.Query(baseArticle)
	if !res.Duplicate {
		t.Fatalf("identical text reported as unique, reason = %q", res.Reason)
	}
	if res.MatchedID != "doc-1" {
		t.Fatalf("MatchedID = %q, want doc-1", res.MatchedID)
	}
	if res.Distance != 0 {
		t.Fatalf("Distance = %d, want 0", res.Distance)
	}
	if res.Similarity != 1 {
		t.Fatalf("Similarity = %v, want 1", res.Similarity)
	}
	if res.Coverage != 1 {
		t.Fatalf("Coverage = %v, want 1", res.Coverage)
	}
}

func TestQueryMatchesTextWithDifferentFooter(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	res := d.Query(baseArticle + " footer")
	if !res.Duplicate {
		t.Fatalf("text with an extra footer reported as unique, distance = %d", res.Distance)
	}
	if res.MatchedID != "doc-1" {
		t.Fatalf("MatchedID = %q, want doc-1", res.MatchedID)
	}
}

func TestQueryRejectsUnrelatedText(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	res := d.Query(unrelatedArticle)
	if res.Duplicate {
		t.Fatalf("unrelated text reported as duplicate of %q at distance %d", res.MatchedID, res.Distance)
	}
	if res.MatchedID != "" {
		t.Fatalf("MatchedID = %q, want empty for a unique text", res.MatchedID)
	}
}

func TestQueryDedupesBucketCandidates(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	d.Query(baseArticle)
	stats := d.Stats()
	if stats.Compared != 1 {
		t.Fatalf("Compared = %d, want 1 after comparing one record once", stats.Compared)
	}
}

func TestRemoveDropsRecord(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	if err := d.Remove("doc-1"); err != nil {
		t.Fatalf("Remove(doc-1) failed: %v", err)
	}
	if res := d.Query(baseArticle); res.Duplicate {
		t.Fatalf("removed record still matched as %q", res.MatchedID)
	}
	if err := d.Remove("doc-1"); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("second Remove error = %v, want ErrRecordNotFound", err)
	}
}

func TestCapacityEvictsOldestRecord(t *testing.T) {
	d := impl.NewContentFingerprintDeduper(impl.DeduperConfig{
		Bands:      16,
		MaxRecords: 3,
		Threshold:  12,
		MinLength:  8,
	})
	d.SetNow(deduperNow)

	for i := 0; i < 4; i++ {
		if err := d.Add(fmt.Sprintf("doc-%d", i), benchText(i)); err != nil {
			t.Fatalf("Add(doc-%d) failed: %v", i, err)
		}
	}

	stats := d.Stats()
	if stats.Records != 3 {
		t.Fatalf("Records = %d, want 3", stats.Records)
	}
	if stats.Evicted != 1 {
		t.Fatalf("Evicted = %d, want 1", stats.Evicted)
	}
	if _, ok := d.Record("doc-0"); ok {
		t.Fatal("doc-0 should have been evicted as the oldest record")
	}
	if _, ok := d.Record("doc-3"); !ok {
		t.Fatal("doc-3 should be present after eviction")
	}
}

func TestSetThresholdMovesDecisionBoundary(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	dist, err := d.Distance(baseArticle, variantArticle)
	if err != nil {
		t.Fatalf("Distance failed: %v", err)
	}
	if dist == 0 {
		t.Fatal("variant text hashes identical to the base text, cannot exercise the threshold")
	}

	if err := d.SetThreshold(dist - 1); err != nil {
		t.Fatalf("SetThreshold(%d) failed: %v", dist-1, err)
	}
	if res := d.Query(variantArticle); res.Duplicate {
		t.Fatalf("matched at distance %d with threshold %d, want a miss", res.Distance, dist-1)
	}

	if err := d.SetThreshold(dist); err != nil {
		t.Fatalf("SetThreshold(%d) failed: %v", dist, err)
	}
	res := d.Query(variantArticle)
	if !res.Duplicate {
		t.Fatalf("no match at distance %d with threshold %d, want a hit", res.Distance, dist)
	}
	if res.Distance != dist || res.MatchedID != "doc-1" {
		t.Fatalf("match = %+v, want doc-1 at distance %d", res, dist)
	}
}

func TestSetThresholdRejectsOutOfRange(t *testing.T) {
	d := deduperFixture(t)

	if err := d.SetThreshold(-1); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("negative threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := d.SetThreshold(impl.FingerprintBits + 1); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("oversized threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := d.SetThreshold(0); err != nil {
		t.Fatalf("SetThreshold(0) failed: %v", err)
	}
	if err := d.SetThreshold(impl.FingerprintBits); err != nil {
		t.Fatalf("SetThreshold(%d) failed: %v", impl.FingerprintBits, err)
	}
}

func TestQueryExplainsSkippedText(t *testing.T) {
	d := deduperFixture(t)

	res := d.Query("")
	if res.Duplicate || res.Reason != "empty_text" {
		t.Fatalf("empty query = %+v, want reason empty_text", res)
	}
	res = d.Query("tiny")
	if res.Duplicate || res.Reason != "short_text" {
		t.Fatalf("short query = %+v, want reason short_text", res)
	}
}

func TestSnapshotRestoreKeepsIndex(t *testing.T) {
	d := deduperFixture(t)
	if err := d.Add("doc-1", baseArticle); err != nil {
		t.Fatalf("Add(doc-1) failed: %v", err)
	}
	if err := d.Add("doc-2", unrelatedArticle); err != nil {
		t.Fatalf("Add(doc-2) failed: %v", err)
	}

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := deduperFixture(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Records != 2 {
		t.Fatalf("restored Records = %d, want 2", stats.Records)
	}
	res := restored.Query(baseArticle)
	if !res.Duplicate || res.MatchedID != "doc-1" || res.Distance != 0 {
		t.Fatalf("restored query = %+v, want doc-1 at distance 0", res)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore of a damaged payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentAddsKeepAllRecords(t *testing.T) {
	d := impl.NewContentFingerprintDeduper(impl.DeduperConfig{
		Bands:      16,
		MaxRecords: 64,
		Threshold:  12,
		MinLength:  8,
	})
	d.SetNow(deduperNow)

	const workers = 8
	const perWorker = 4
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("doc-%d-%d", worker, i)
				if err := d.Add(id, benchText(worker*perWorker+i)); err != nil {
					t.Errorf("Add(%s) failed: %v", id, err)
				}
			}
		}(w)
	}
	wg.Wait()

	if stats := d.Stats(); stats.Records != workers*perWorker {
		t.Fatalf("Records = %d, want %d", stats.Records, workers*perWorker)
	}
}
