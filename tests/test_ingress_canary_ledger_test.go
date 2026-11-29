package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch52-go-infra-cloud2-01"
)

const ledgerTTL = int64(100)

func newLedger() *impl.IngressCanaryLedger {
	return impl.NewIngressCanaryLedger(impl.Config{
		MaxServices:   3,
		MaxRevisions:  4,
		MaxStickyKeys: 1000,
		MaxKeyLen:     32,
		SessionTTL:    ledgerTTL,
	})
}

func definedLedger(t *testing.T) *impl.IngressCanaryLedger {
	t.Helper()
	l := newLedger()
	l.SetNow(1000)
	if err := l.Define("checkout", []impl.Revision{
		{Name: "v1", Weight: 600},
		{Name: "v2", Weight: 400},
	}); err != nil {
		t.Fatalf("Define(checkout) failed: %v", err)
	}
	return l
}

func TestDefineRejectsBlankServiceAndRevision(t *testing.T) {
	l := newLedger()

	if err := l.Define("   ", []impl.Revision{{Name: "v1", Weight: 100}}); !errors.Is(err, impl.ErrInvalidService) {
		t.Fatalf("blank service error = %v, want ErrInvalidService", err)
	}
	if err := l.Define("checkout", []impl.Revision{{Name: "", Weight: 100}}); !errors.Is(err, impl.ErrInvalidRevision) {
		t.Fatalf("blank revision error = %v, want ErrInvalidRevision", err)
	}
}

func TestDefineRejectsEmptyAndDuplicateRevisions(t *testing.T) {
	l := newLedger()

	if err := l.Define("checkout", nil); !errors.Is(err, impl.ErrNoRevisions) {
		t.Fatalf("empty revision list error = %v, want ErrNoRevisions", err)
	}
	err := l.Define("checkout", []impl.Revision{
		{Name: "v1", Weight: 100},
		{Name: "v1", Weight: 200},
	})
	if !errors.Is(err, impl.ErrDuplicateRevision) {
		t.Fatalf("duplicate revision error = %v, want ErrDuplicateRevision", err)
	}
}

func TestDefineRejectsOutOfRangeWeight(t *testing.T) {
	l := newLedger()

	if err := l.Define("checkout", []impl.Revision{{Name: "v1", Weight: -1}}); !errors.Is(err, impl.ErrWeightRange) {
		t.Fatalf("negative weight error = %v, want ErrWeightRange", err)
	}
	if err := l.Define("checkout", []impl.Revision{{Name: "v1", Weight: 1001}}); !errors.Is(err, impl.ErrWeightRange) {
		t.Fatalf("oversized weight error = %v, want ErrWeightRange", err)
	}
}

func TestDefineRejectsWeightSumOverTotal(t *testing.T) {
	l := newLedger()

	err := l.Define("checkout", []impl.Revision{
		{Name: "v1", Weight: 600},
		{Name: "v2", Weight: 500},
	})
	if !errors.Is(err, impl.ErrWeightSum) {
		t.Fatalf("weight sum error = %v, want ErrWeightSum", err)
	}
}

func TestDefineEnforcesServiceAndRevisionCaps(t *testing.T) {
	l := newLedger()
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("svc-%d", i)
		if err := l.Define(name, []impl.Revision{{Name: "v1", Weight: 100}}); err != nil {
			t.Fatalf("Define(%s) failed: %v", name, err)
		}
	}
	if err := l.Define("svc-3", []impl.Revision{{Name: "v1", Weight: 100}}); !errors.Is(err, impl.ErrTooManyServices) {
		t.Fatalf("fourth service error = %v, want ErrTooManyServices", err)
	}

	wide := newLedger()
	revisions := make([]impl.Revision, 0, 5)
	for i := 0; i < 5; i++ {
		revisions = append(revisions, impl.Revision{Name: fmt.Sprintf("r%d", i), Weight: 10})
	}
	if err := wide.Define("checkout", revisions); !errors.Is(err, impl.ErrTooManyRevisions) {
		t.Fatalf("five revisions error = %v, want ErrTooManyRevisions", err)
	}
}

func TestSetWeightValidatesTargets(t *testing.T) {
	l := definedLedger(t)

	if err := l.SetWeight("missing", "v1", 10); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown service error = %v, want ErrUnknownService", err)
	}
	if err := l.SetWeight("checkout", "v9", 10); !errors.Is(err, impl.ErrUnknownRevision) {
		t.Fatalf("unknown revision error = %v, want ErrUnknownRevision", err)
	}
	if err := l.SetWeight("checkout", "v1", -5); !errors.Is(err, impl.ErrWeightRange) {
		t.Fatalf("negative weight error = %v, want ErrWeightRange", err)
	}
	if err := l.SetWeight("checkout", "v1", 700); !errors.Is(err, impl.ErrWeightSum) {
		t.Fatalf("sum overflow error = %v, want ErrWeightSum", err)
	}
	if err := l.SetWeight("checkout", "v1", 300); err != nil {
		t.Fatalf("valid SetWeight failed: %v", err)
	}
	state, err := l.State("checkout")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state.WeightSum != 700 {
		t.Fatalf("weight sum after SetWeight = %d, want 700", state.WeightSum)
	}
}

func TestRouteRejectsInvalidKeyAndUnknownService(t *testing.T) {
	l := definedLedger(t)

	if _, err := l.Route("checkout", "   "); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank key error = %v, want ErrInvalidKey", err)
	}
	long := "012345678901234567890123456789012345"
	if len(long) <= 32 {
		t.Fatalf("test key length = %d, want more than 32", len(long))
	}
	if _, err := l.Route("checkout", long); !errors.Is(err, impl.ErrKeyTooLong) {
		t.Fatalf("long key error = %v, want ErrKeyTooLong", err)
	}
	if _, err := l.Route("missing", "user-1"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("unknown service error = %v, want ErrUnknownService", err)
	}
}

func TestRoutePinsSameKeyToSameRevision(t *testing.T) {
	l := definedLedger(t)

	first, err := l.Route("checkout", "user-42")
	if err != nil {
		t.Fatalf("Route failed: %v", err)
	}
	if first.Name == "" {
		t.Fatalf("Route returned a blank revision")
	}
	for i := 0; i < 4; i++ {
		again, err := l.Route("checkout", "user-42")
		if err != nil {
			t.Fatalf("Route %d failed: %v", i, err)
		}
		if again.Name != first.Name {
			t.Fatalf("Route %d revision = %q, want %q", i, again.Name, first.Name)
		}
	}
	session, ok := l.Session("checkout", "user-42")
	if !ok {
		t.Fatalf("Session(checkout, user-42) was not recorded")
	}
	if session.Revision != first.Name {
		t.Fatalf("session revision = %q, want %q", session.Revision, first.Name)
	}
	if session.Expires != 1100 {
		t.Fatalf("session expiry = %d, want 1100", session.Expires)
	}
}

func TestRouteSplitsKeysByWeight(t *testing.T) {
	l := definedLedger(t)

	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		rev, err := l.Route("checkout", fmt.Sprintf("bucket-key-%03d", i))
		if err != nil {
			t.Fatalf("Route key %d failed: %v", i, err)
		}
		counts[rev.Name]++
	}
	if counts["v1"] <= 25 || counts["v2"] <= 25 {
		t.Fatalf("key split = %v, want both revisions above 25 keys", counts)
	}
	if counts["v1"] <= counts["v2"] {
		t.Fatalf("key split = %v, want v1 (weight 600) above v2 (weight 400)", counts)
	}
}

func TestRecordAggregatesOutcomes(t *testing.T) {
	l := definedLedger(t)

	if err := l.Record("checkout", "v1", impl.OutcomeSuccess); err != nil {
		t.Fatalf("Record success failed: %v", err)
	}
	if err := l.Record("checkout", "v1", impl.OutcomeSuccess); err != nil {
		t.Fatalf("second Record success failed: %v", err)
	}
	if err := l.Record("checkout", "v2", impl.OutcomeFailure); err != nil {
		t.Fatalf("Record failure failed: %v", err)
	}

	first, err := l.Counts("checkout", "v1")
	if err != nil {
		t.Fatalf("Counts(v1) failed: %v", err)
	}
	if first.Success != 2 || first.Failure != 0 {
		t.Fatalf("Counts(v1) = %+v, want 2 success and 0 failure", first)
	}
	second, err := l.Counts("checkout", "v2")
	if err != nil {
		t.Fatalf("Counts(v2) failed: %v", err)
	}
	if second.Success != 0 || second.Failure != 1 {
		t.Fatalf("Counts(v2) = %+v, want 0 success and 1 failure", second)
	}
	if err := l.Record("checkout", "v1", impl.Outcome("timeout")); !errors.Is(err, impl.ErrUnknownOutcome) {
		t.Fatalf("unknown outcome error = %v, want ErrUnknownOutcome", err)
	}
	if _, err := l.Counts("checkout", "v9"); !errors.Is(err, impl.ErrUnknownRevision) {
		t.Fatalf("Counts for unknown revision error = %v, want ErrUnknownRevision", err)
	}
}

func TestStateReportsSortedRevisions(t *testing.T) {
	l := newLedger()
	if err := l.Define("checkout", []impl.Revision{
		{Name: "v2", Weight: 400},
		{Name: "v1", Weight: 600},
	}); err != nil {
		t.Fatalf("Define(checkout) failed: %v", err)
	}

	state, err := l.State("checkout")
	if err != nil {
		t.Fatalf("State(checkout) failed: %v", err)
	}
	if len(state.Revisions) != 2 {
		t.Fatalf("revision count = %d, want 2", len(state.Revisions))
	}
	if state.Revisions[0].Name != "v1" || state.Revisions[0].Weight != 600 {
		t.Fatalf("first revision = %+v, want v1 with weight 600", state.Revisions[0])
	}
	if state.Revisions[1].Name != "v2" || state.Revisions[1].Weight != 400 {
		t.Fatalf("second revision = %+v, want v2 with weight 400", state.Revisions[1])
	}
	if state.WeightSum != 1000 {
		t.Fatalf("weight sum = %d, want 1000", state.WeightSum)
	}
	if state.Sticky != 0 {
		t.Fatalf("sticky count = %d, want 0", state.Sticky)
	}
	if _, err := l.State("missing"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("State for unknown service error = %v, want ErrUnknownService", err)
	}
}

func TestExpireSessionsDropsExpiredOnes(t *testing.T) {
	l := definedLedger(t)

	if _, err := l.Route("checkout", "user-a"); err != nil {
		t.Fatalf("Route(user-a) failed: %v", err)
	}
	if _, err := l.Route("checkout", "user-b"); err != nil {
		t.Fatalf("Route(user-b) failed: %v", err)
	}
	if got := l.ExpireSessions(1050); got != 0 {
		t.Fatalf("ExpireSessions(1050) = %d, want 0", got)
	}
	if got := l.ExpireSessions(1100); got != 2 {
		t.Fatalf("ExpireSessions(1100) = %d, want 2", got)
	}
	state, err := l.State("checkout")
	if err != nil {
		t.Fatalf("State after expiry failed: %v", err)
	}
	if state.Sticky != 0 {
		t.Fatalf("sticky count after expiry = %d, want 0", state.Sticky)
	}
	if _, ok := l.Session("checkout", "user-a"); ok {
		t.Fatalf("expired session for user-a is still visible")
	}
}

func TestRollbackMovesAllWeightAndIsIdempotent(t *testing.T) {
	l := definedLedger(t)

	if _, err := l.Route("checkout", "user-1"); err != nil {
		t.Fatalf("Route failed: %v", err)
	}
	if err := l.Rollback("checkout", "v2"); err != nil {
		t.Fatalf("Rollback(checkout, v2) failed: %v", err)
	}
	state, err := l.State("checkout")
	if err != nil {
		t.Fatalf("State after rollback failed: %v", err)
	}
	if len(state.Revisions) != 2 {
		t.Fatalf("revision count after rollback = %d, want 2", len(state.Revisions))
	}
	if state.Revisions[0].Name != "v1" || state.Revisions[0].Weight != 0 {
		t.Fatalf("v1 after rollback = %+v, want weight 0", state.Revisions[0])
	}
	if state.Revisions[1].Name != "v2" || state.Revisions[1].Weight != 1000 {
		t.Fatalf("v2 after rollback = %+v, want weight 1000", state.Revisions[1])
	}
	if state.WeightSum != 1000 {
		t.Fatalf("weight sum after rollback = %d, want 1000", state.WeightSum)
	}

	if err := l.Rollback("checkout", "v2"); err != nil {
		t.Fatalf("second Rollback(checkout, v2) failed: %v", err)
	}
	again, err := l.State("checkout")
	if err != nil {
		t.Fatalf("State after second rollback failed: %v", err)
	}
	if again.WeightSum != 1000 || again.Revisions[1].Weight != 1000 {
		t.Fatalf("state after second rollback = %+v, want unchanged weights", again)
	}

	if err := l.Rollback("checkout", "v9"); !errors.Is(err, impl.ErrRollbackTarget) {
		t.Fatalf("unknown rollback target error = %v, want ErrRollbackTarget", err)
	}
	if err := l.Rollback("missing", "v2"); !errors.Is(err, impl.ErrUnknownService) {
		t.Fatalf("rollback for unknown service error = %v, want ErrUnknownService", err)
	}
}

func TestSnapshotRestoreKeepsWeightsAndSessions(t *testing.T) {
	l := definedLedger(t)

	pinned, err := l.Route("checkout", "user-77")
	if err != nil {
		t.Fatalf("Route failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := newLedger()
	restored.SetNow(1000)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.State("checkout")
	if err != nil {
		t.Fatalf("State after Restore failed: %v", err)
	}
	if state.WeightSum != 1000 {
		t.Fatalf("restored weight sum = %d, want 1000", state.WeightSum)
	}
	if state.Revisions[0].Name != "v1" || state.Revisions[0].Weight != 600 {
		t.Fatalf("restored v1 = %+v, want weight 600", state.Revisions[0])
	}
	session, ok := restored.Session("checkout", "user-77")
	if !ok {
		t.Fatalf("restored session for user-77 is missing")
	}
	if session.Revision != pinned.Name {
		t.Fatalf("restored session revision = %q, want %q", session.Revision, pinned.Name)
	}
	again, err := restored.Route("checkout", "user-77")
	if err != nil {
		t.Fatalf("Route after Restore failed: %v", err)
	}
	if again.Name != pinned.Name {
		t.Fatalf("Route after Restore = %q, want %q", again.Name, pinned.Name)
	}

	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentRouteIsSafe(t *testing.T) {
	l := definedLedger(t)

	const workers = 16
	const perWorker = 25

	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	names := make(chan string, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				rev, err := l.Route("checkout", fmt.Sprintf("w%d-k%d", worker, i))
				if err != nil {
					errs <- err
					continue
				}
				names <- rev.Name
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	close(names)

	if len(errs) != 0 {
		first := <-errs
		t.Fatalf("concurrent Route errors = %d, first = %v", len(errs), first)
	}
	count := 0
	for name := range names {
		if name != "v1" && name != "v2" {
			t.Fatalf("concurrent Route returned unexpected revision %q", name)
		}
		count++
	}
	if count != workers*perWorker {
		t.Fatalf("successful routes = %d, want %d", count, workers*perWorker)
	}
}
