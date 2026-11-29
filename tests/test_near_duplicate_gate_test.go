package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-data-crawl2-05"
)

var gateNow = time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

const (
	textBase  = "alpha beta gamma delta epsilon zeta eta theta iota kappa"
	textNear  = "alpha beta gamma delta epsilon zeta eta theta iota lambda"
	textOther = "red green blue yellow purple orange silver gold bronze copper"
	textThird = "kernel module driver socket packet router bridge switch gateway subnet"
)

func newGate(t *testing.T) *impl.NearDuplicateGate {
	t.Helper()
	g := impl.NewNearDuplicateGate(impl.Config{
		Capacity:   32,
		Bands:      4,
		MaxMembers: 16,
		Threshold:  16,
		MaxSources: 8,
	})
	g.SetNow(gateNow)
	return g
}

func fingerprint(t *testing.T, g *impl.NearDuplicateGate, text string) impl.Sig {
	t.Helper()
	sig, err := g.Fingerprint(text)
	if err != nil {
		t.Fatalf("Fingerprint failed: %v", err)
	}
	return sig
}

func ingestText(t *testing.T, g *impl.NearDuplicateGate, id, text string) impl.Verdict {
	t.Helper()
	verdict, err := g.Ingest(id, text)
	if err != nil {
		t.Fatalf("Ingest(%s) failed: %v", id, err)
	}
	return verdict
}

func TestFingerprintIsDeterministicForSameText(t *testing.T) {
	g := newGate(t)

	first := fingerprint(t, g, textBase)
	second := fingerprint(t, g, textBase)
	if first != second {
		t.Fatalf("same text produced %+v then %+v", first, second)
	}
	if first.Width != 64 {
		t.Fatalf("signature width = %d, want 64", first.Width)
	}
	other := fingerprint(t, g, textOther)
	if other.V == first.V {
		t.Fatalf("unrelated text produced the same signature %+v", other)
	}
}

func TestCompareCountsDifferingBits(t *testing.T) {
	g := newGate(t)
	base := fingerprint(t, g, textBase)
	near := fingerprint(t, g, textNear)

	self, err := g.Compare(base, base)
	if err != nil {
		t.Fatalf("Compare(base, base) failed: %v", err)
	}
	if self != 0 {
		t.Fatalf("distance to self = %d, want 0", self)
	}

	forward, err := g.Compare(base, near)
	if err != nil {
		t.Fatalf("Compare(base, near) failed: %v", err)
	}
	backward, err := g.Compare(near, base)
	if err != nil {
		t.Fatalf("Compare(near, base) failed: %v", err)
	}
	if forward != backward {
		t.Fatalf("distance not symmetric: %d vs %d", forward, backward)
	}
	if forward <= 0 || forward > 64 {
		t.Fatalf("distance = %d, want between 1 and 64", forward)
	}
}

func TestCompareRejectsMismatchedWidth(t *testing.T) {
	g := newGate(t)
	wide := fingerprint(t, g, textBase)

	if _, err := g.Compare(impl.Sig{V: 0, Width: 32}, wide); !errors.Is(err, impl.ErrSigMismatch) {
		t.Fatalf("width mismatch error = %v, want ErrSigMismatch", err)
	}
	if _, err := g.Compare(impl.Sig{}, impl.Sig{}); !errors.Is(err, impl.ErrSigMismatch) {
		t.Fatalf("zero width error = %v, want ErrSigMismatch", err)
	}
}

func TestIngestRejectsBlankPageID(t *testing.T) {
	g := newGate(t)

	if _, err := g.Ingest("", textBase); !errors.Is(err, impl.ErrInvalidPageID) {
		t.Fatalf("blank page id error = %v, want ErrInvalidPageID", err)
	}
}

func TestFirstPageOpensNewCluster(t *testing.T) {
	g := newGate(t)

	verdict := ingestText(t, g, "doc-1", textBase)
	if verdict.ClusterID == "" {
		t.Fatal("new page has an empty cluster id")
	}
	if verdict.Duplicate || !verdict.Admitted {
		t.Fatalf("first verdict = %+v, want admitted and not duplicate", verdict)
	}
	if verdict.Distance != -1 {
		t.Fatalf("first verdict distance = %d, want -1", verdict.Distance)
	}
	stats := g.Stats()
	if stats.Pages != 1 || stats.Clusters != 1 || stats.Admitted != 1 {
		t.Fatalf("stats = %+v, want Pages=1 Clusters=1 Admitted=1", stats)
	}
}

func TestNearDuplicateJoinsExistingCluster(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(24); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	first := ingestText(t, g, "doc-1", textBase)
	second := ingestText(t, g, "doc-2", textNear)
	if !second.Duplicate || second.Admitted {
		t.Fatalf("near verdict = %+v, want duplicate", second)
	}
	if second.ClusterID != first.ClusterID {
		t.Fatalf("near cluster = %q, want %q", second.ClusterID, first.ClusterID)
	}
	if second.Distance < 1 || second.Distance >= 24 {
		t.Fatalf("near distance = %d, want between 1 and 23", second.Distance)
	}
	stats := g.Stats()
	if stats.Pages != 2 || stats.Clusters != 1 || stats.Duplicates != 1 {
		t.Fatalf("stats = %+v, want Pages=2 Clusters=1 Duplicates=1", stats)
	}
}

func TestUnrelatedTextGetsOwnCluster(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(8); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	first := ingestText(t, g, "doc-1", textBase)
	other := ingestText(t, g, "doc-2", textOther)
	if other.Duplicate {
		t.Fatalf("unrelated verdict = %+v, want a new cluster", other)
	}
	if other.ClusterID == first.ClusterID {
		t.Fatalf("unrelated page joined cluster %q", other.ClusterID)
	}
	if got := g.Stats().Clusters; got != 2 {
		t.Fatalf("Stats().Clusters = %d, want 2", got)
	}
}

func TestAdmitHandlesPrecomputedSignature(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(8); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	sig := fingerprint(t, g, textBase)

	first, err := g.Admit("doc-1", sig)
	if err != nil {
		t.Fatalf("Admit(doc-1) failed: %v", err)
	}
	if !first {
		t.Fatal("fresh signature was not admitted")
	}
	again, err := g.Admit("doc-2", sig)
	if err != nil {
		t.Fatalf("Admit(doc-2) failed: %v", err)
	}
	if again {
		t.Fatal("duplicate signature was admitted as a new cluster")
	}
	fresh, err := g.Admit("doc-3", fingerprint(t, g, textOther))
	if err != nil {
		t.Fatalf("Admit(doc-3) failed: %v", err)
	}
	if !fresh {
		t.Fatal("unrelated signature was rejected")
	}
	stats := g.Stats()
	if stats.Pages != 3 || stats.Duplicates != 1 || stats.Clusters != 2 {
		t.Fatalf("stats = %+v, want Pages=3 Duplicates=1 Clusters=2", stats)
	}
}

func TestSetThresholdRejectsOutOfRange(t *testing.T) {
	g := newGate(t)

	if err := g.SetThreshold(-1); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("negative threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := g.SetThreshold(65); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("oversized threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := g.SetThreshold(64); err != nil {
		t.Fatalf("SetThreshold(64) failed: %v", err)
	}
}

func TestRepresentativeIgnoresHeavierNewMember(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(24); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	if err := g.SetSource("free", 1); err != nil {
		t.Fatalf("SetSource(free) failed: %v", err)
	}
	if err := g.SetSource("premium", 10); err != nil {
		t.Fatalf("SetSource(premium) failed: %v", err)
	}

	g.SetNow(gateNow)
	first := ingestText(t, g, "free:a", textBase)
	g.SetNow(gateNow.Add(time.Minute))
	second := ingestText(t, g, "premium:b", textNear)
	if second.ClusterID != first.ClusterID || !second.Duplicate {
		t.Fatalf("premium page did not join the cluster: %+v", second)
	}
	rep, err := g.Representative(first.ClusterID)
	if err != nil {
		t.Fatalf("Representative failed: %v", err)
	}
	if rep != "free:a" {
		t.Fatalf("representative = %q, want the founding page free:a", rep)
	}
}

func TestRepresentativeTieBreakPrefersEarlierCrawl(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(24); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	if err := g.SetSource("s", 5); err != nil {
		t.Fatalf("SetSource(s) failed: %v", err)
	}

	g.SetNow(gateNow)
	first := ingestText(t, g, "zzz:1", textBase)
	g.SetNow(gateNow.Add(time.Minute))
	ingestText(t, g, "aaa:2", textNear)

	rep, err := g.Representative(first.ClusterID)
	if err != nil {
		t.Fatalf("Representative failed: %v", err)
	}
	if rep != "zzz:1" {
		t.Fatalf("representative = %q, want the earlier page zzz:1", rep)
	}
	if _, err := g.Representative("cluster-missing"); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("unknown representative error = %v, want ErrUnknownCluster", err)
	}
}

func TestMergeRejectsUnknownOrSelf(t *testing.T) {
	g := newGate(t)
	first := ingestText(t, g, "doc-1", textBase)
	ingestText(t, g, "doc-2", textOther)

	if err := g.Merge("cluster-missing", first.ClusterID); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("unknown merge error = %v, want ErrUnknownCluster", err)
	}
	if err := g.Merge(first.ClusterID, "cluster-missing"); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("unknown target merge error = %v, want ErrUnknownCluster", err)
	}
	if err := g.Merge(first.ClusterID, first.ClusterID); !errors.Is(err, impl.ErrMergeSelf) {
		t.Fatalf("self merge error = %v, want ErrMergeSelf", err)
	}
}

func TestEvictDropsWholeClusters(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(8); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	g.SetNow(gateNow)
	ingestText(t, g, "p1", textBase)
	g.SetNow(gateNow.Add(time.Minute))
	ingestText(t, g, "p2", textOther)
	g.SetNow(gateNow.Add(2 * time.Minute))
	ingestText(t, g, "p3", textThird)

	if removed := g.Evict(0); removed != 0 {
		t.Fatalf("Evict(0) = %d, want 0", removed)
	}
	if removed := g.Evict(1); removed != 1 {
		t.Fatalf("Evict(1) = %d, want the single page of the oldest cluster", removed)
	}
	stats := g.Stats()
	if stats.Clusters != 2 || stats.Evicted != 1 {
		t.Fatalf("stats after eviction = %+v, want Clusters=2 Evicted=1", stats)
	}

	reopened := ingestText(t, g, "p4", textBase)
	if reopened.Duplicate {
		t.Fatalf("evicted page still matched a cluster: %+v", reopened)
	}
}

func TestConcurrentIngestLandsInOneCluster(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(24); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	clusters := make([]string, 0, workers)
	failures := make([]error, 0, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			verdict, err := g.Ingest(fmt.Sprintf("doc-%d", i), textBase)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, err)
				return
			}
			clusters = append(clusters, verdict.ClusterID)
		}(i)
	}
	wg.Wait()

	if len(failures) != 0 {
		t.Fatalf("concurrent ingest errors: %v", failures)
	}
	if len(clusters) != workers {
		t.Fatalf("verdicts = %d, want %d", len(clusters), workers)
	}
	for _, cluster := range clusters {
		if cluster != clusters[0] {
			t.Fatalf("concurrent pages split into clusters %v", clusters)
		}
	}
	stats := g.Stats()
	if stats.Pages != workers || stats.Clusters != 1 {
		t.Fatalf("stats = %+v, want Pages=%d Clusters=1", stats, workers)
	}
}

func TestSnapshotRestorePreservesClusters(t *testing.T) {
	g := newGate(t)
	if err := g.SetThreshold(24); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	first := ingestText(t, g, "doc-1", textBase)
	ingestText(t, g, "doc-2", textNear)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newGate(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats()
	if stats.Pages != 2 || stats.Clusters != 1 || stats.Duplicates != 1 {
		t.Fatalf("restored stats = %+v, want Pages=2 Clusters=1 Duplicates=1", stats)
	}
	again := ingestText(t, restored, "doc-3", textNear)
	if !again.Duplicate || again.ClusterID != first.ClusterID {
		t.Fatalf("restored verdict = %+v, want duplicate in %q", again, first.ClusterID)
	}
	if err := restored.Restore([]byte("}{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Pages; got != 3 {
		t.Fatalf("Stats().Pages after rejected restore = %d, want 3", got)
	}
}
