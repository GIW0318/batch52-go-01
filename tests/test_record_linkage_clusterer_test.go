package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-data-analysis2-04"
)

func linkageClusterer(t *testing.T) *impl.RecordLinkageClusterer {
	t.Helper()
	c := impl.NewRecordLinkageClusterer()
	if err := c.DefineBlocking([]string{"email"}); err != nil {
		t.Fatalf("DefineBlocking(email) failed: %v", err)
	}
	return c
}

func addRecord(t *testing.T, c *impl.RecordLinkageClusterer, source string, priority int, fields map[string]string) impl.ID {
	t.Helper()
	id, err := c.AddRecord(impl.Record{Source: source, Priority: priority, Fields: fields})
	if err != nil {
		t.Fatalf("AddRecord(%s) failed: %v", source, err)
	}
	return id
}

func TestDefineBlockingRejectsEmptyKeys(t *testing.T) {
	c := impl.NewRecordLinkageClusterer()
	if err := c.DefineBlocking(nil); !errors.Is(err, impl.ErrNoBlockingKeys) {
		t.Fatalf("nil blocking keys error = %v, want ErrNoBlockingKeys", err)
	}
	if err := c.DefineBlocking([]string{"email", "  "}); !errors.Is(err, impl.ErrNoBlockingKeys) {
		t.Fatalf("blank blocking key error = %v, want ErrNoBlockingKeys", err)
	}
}

func TestAddRecordAssignsSequentialIDs(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})
	if string(first) != "r001" {
		t.Fatalf("first id = %q, want r001", first)
	}
	if string(second) != "r002" {
		t.Fatalf("second id = %q, want r002", second)
	}
}

func TestAddRecordEnforcesRecordLimit(t *testing.T) {
	c := linkageClusterer(t)
	for i := 0; i < impl.MaxRecords; i++ {
		if _, err := c.AddRecord(impl.Record{
			Source: "crm",
			Fields: map[string]string{"email": fmt.Sprintf("u%d@x", i), "name": fmt.Sprintf("n%d", i)},
		}); err != nil {
			t.Fatalf("AddRecord(%d) failed: %v", i, err)
		}
	}
	_, err := c.AddRecord(impl.Record{Source: "crm", Fields: map[string]string{"email": "overflow@x"}})
	if !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("AddRecord beyond limit error = %v, want ErrRecordLimit", err)
	}
}

func TestCandidatesUseBlockingKeyOnly(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Alice"})
	third := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Carol"})

	got, err := c.Candidates(impl.Record{Fields: map[string]string{"email": "a@x", "name": "Zed"}})
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Candidates returned %v, want 2 ids", got)
	}
	if got[0] != first || got[1] != third {
		t.Fatalf("Candidates = %v, want [%s %s]", got, first, third)
	}
}

func TestCandidatesPutMissingBlockingFieldInSharedBucket(t *testing.T) {
	c := linkageClusterer(t)
	only := addRecord(t, c, "legacy", 1, map[string]string{"name": "alpha"})

	got, err := c.Candidates(impl.Record{Fields: map[string]string{"name": "beta"}})
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(got) != 1 || got[0] != only {
		t.Fatalf("Candidates for missing blocking field = %v, want [%s]", got, only)
	}
	other, err := c.Candidates(impl.Record{Fields: map[string]string{"email": "a@x"}})
	if err != nil {
		t.Fatalf("Candidates(email) failed: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("Candidates(email) = %v, want empty", other)
	}
}

func TestScoreAndExplainReturnAutoForIdenticalRecords(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Bob", "phone": "123"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "a@x", "name": "Bob", "phone": "123"})

	match, err := c.Score(first, second)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if match.Score != 1.0 || match.Decision != impl.DecisionAuto {
		t.Fatalf("Score = %+v, want 1.0 and auto", match)
	}
	trace, err := c.Explain(first, second)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if trace.Score != 1.0 || trace.Decision != impl.DecisionAuto || !trace.Linked {
		t.Fatalf("Trace = %+v, want score 1.0 auto linked", trace)
	}
}

func TestScoreReturnsReviewForPartialMatch(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "a@x", "name": "Bob"})

	match, err := c.Score(first, second)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if match.Score != impl.ReviewThreshold || match.Decision != impl.DecisionReview {
		t.Fatalf("Score = %+v, want 0.5 and review", match)
	}
}

func TestScorePenalizesMissingFields(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Bob", "phone": "123"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "a@x", "name": "Bob"})

	match, err := c.Score(first, second)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if match.Score >= impl.AutoMergeThreshold {
		t.Fatalf("score with missing field = %v, want below auto threshold %v", match.Score, impl.AutoMergeThreshold)
	}
	if match.Decision != impl.DecisionReview {
		t.Fatalf("decision with missing field = %q, want %q", match.Decision, impl.DecisionReview)
	}
}

func TestLinkMergesTransitively(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})
	third := addRecord(t, c, "mdm", 1, map[string]string{"email": "c@x", "name": "Carol"})

	if err := c.Link(first, second); err != nil {
		t.Fatalf("Link(first, second) failed: %v", err)
	}
	if err := c.Link(second, third); err != nil {
		t.Fatalf("Link(second, third) failed: %v", err)
	}
	cluster, err := c.Resolve(third)
	if err != nil {
		t.Fatalf("Resolve(third) failed: %v", err)
	}
	if len(cluster.Members) != 3 {
		t.Fatalf("cluster members = %v, want 3", cluster.Members)
	}
	if cluster.ID != first || cluster.Members[0] != first || cluster.Members[2] != third {
		t.Fatalf("cluster = %+v, want id %s and ordered members", cluster, first)
	}
}

func TestLinkRejectsUnknownRecord(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	if err := c.Link("ghost", first); !errors.Is(err, impl.ErrUnknownRecord) {
		t.Fatalf("Link(ghost, first) error = %v, want ErrUnknownRecord", err)
	}
	if err := c.Link(first, "ghost"); !errors.Is(err, impl.ErrUnknownRecord) {
		t.Fatalf("Link(first, ghost) error = %v, want ErrUnknownRecord", err)
	}
}

func TestUnlinkBreaksConnectivity(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})
	third := addRecord(t, c, "mdm", 1, map[string]string{"email": "c@x", "name": "Carol"})
	if err := c.Link(first, second); err != nil {
		t.Fatalf("Link(first, second) failed: %v", err)
	}
	if err := c.Link(second, third); err != nil {
		t.Fatalf("Link(second, third) failed: %v", err)
	}
	if err := c.Unlink(second, third); err != nil {
		t.Fatalf("Unlink(second, third) failed: %v", err)
	}
	left, err := c.Resolve(first)
	if err != nil {
		t.Fatalf("Resolve(first) failed: %v", err)
	}
	if len(left.Members) != 2 {
		t.Fatalf("cluster after unlink = %v, want 2 members", left.Members)
	}
	right, err := c.Resolve(third)
	if err != nil {
		t.Fatalf("Resolve(third) failed: %v", err)
	}
	if len(right.Members) != 1 || right.ID != third {
		t.Fatalf("detached cluster = %+v, want single member %s", right, third)
	}
	if err := c.Unlink(second, third); !errors.Is(err, impl.ErrLinkNotFound) {
		t.Fatalf("second Unlink error = %v, want ErrLinkNotFound", err)
	}
}

func TestMergeClustersRejectsSameAndUnknown(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})

	if err := c.MergeClusters(string(first), string(second)); err != nil {
		t.Fatalf("MergeClusters failed: %v", err)
	}
	if err := c.MergeClusters(string(first), string(second)); !errors.Is(err, impl.ErrSameCluster) {
		t.Fatalf("merging same cluster error = %v, want ErrSameCluster", err)
	}
	if err := c.MergeClusters("ghost", string(first)); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("merging unknown cluster error = %v, want ErrUnknownCluster", err)
	}
}

func TestSplitRejectsUnknownAndUnlinkedCluster(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})

	if err := c.Split("ghost"); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("Split(ghost) error = %v, want ErrUnknownCluster", err)
	}
	if err := c.Split(string(first)); !errors.Is(err, impl.ErrNothingToSplit) {
		t.Fatalf("Split(unlinked) error = %v, want ErrNothingToSplit", err)
	}
}

func TestResolveReturnsSortedMembersAndMinID(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 5, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})
	third := addRecord(t, c, "mdm", 9, map[string]string{"email": "c@x", "name": "Carol"})
	if err := c.Link(third, second); err != nil {
		t.Fatalf("Link(third, second) failed: %v", err)
	}
	if err := c.Link(first, third); err != nil {
		t.Fatalf("Link(first, third) failed: %v", err)
	}
	cluster, err := c.Resolve(second)
	if err != nil {
		t.Fatalf("Resolve(second) failed: %v", err)
	}
	if cluster.ID != first {
		t.Fatalf("cluster id = %s, want %s", cluster.ID, first)
	}
	want := []impl.ID{first, second, third}
	if len(cluster.Members) != len(want) {
		t.Fatalf("members = %v, want %v", cluster.Members, want)
	}
	for i := range want {
		if cluster.Members[i] != want[i] {
			t.Fatalf("members = %v, want %v", cluster.Members, want)
		}
	}
	if _, err := c.Resolve("ghost"); !errors.Is(err, impl.ErrUnknownRecord) {
		t.Fatalf("Resolve(ghost) error = %v, want ErrUnknownRecord", err)
	}
}

func TestSnapshotRestoreKeepsLinksAndRejectsGarbage(t *testing.T) {
	c := linkageClusterer(t)
	first := addRecord(t, c, "crm", 1, map[string]string{"email": "a@x", "name": "Alice"})
	second := addRecord(t, c, "erp", 1, map[string]string{"email": "b@x", "name": "Bob"})
	third := addRecord(t, c, "mdm", 1, map[string]string{"email": "c@x", "name": "Carol"})
	if err := c.Link(first, second); err != nil {
		t.Fatalf("Link(first, second) failed: %v", err)
	}
	if err := c.Link(second, third); err != nil {
		t.Fatalf("Link(second, third) failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewRecordLinkageClusterer()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	cluster, err := restored.Resolve(third)
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	if len(cluster.Members) != 3 || cluster.ID != first {
		t.Fatalf("restored cluster = %+v, want 3 members and id %s", cluster, first)
	}
	if err := restored.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty payload error = %v, want ErrBadSnapshot", err)
	}
}
