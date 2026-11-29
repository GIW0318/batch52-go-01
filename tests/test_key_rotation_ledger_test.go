package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-av-04"
)

func ledgerConfig() impl.LedgerConfig {
	return impl.LedgerConfig{MaxEpochsPerContent: 4}
}

func newLedger(t *testing.T, cfg impl.LedgerConfig) *impl.KeyRotationLedger {
	t.Helper()
	l, err := impl.NewKeyRotationLedger(cfg)
	if err != nil {
		t.Fatalf("NewKeyRotationLedger(%+v) failed: %v", cfg, err)
	}
	if l == nil {
		t.Fatalf("NewKeyRotationLedger(%+v) returned nil", cfg)
	}
	return l
}

func seedEpochs(t *testing.T, l *impl.KeyRotationLedger, content string, times ...int64) {
	t.Helper()
	for i, at := range times {
		if err := l.AddEpoch(content, int64(i+1), "key-"+content, at); err != nil {
			t.Fatalf("AddEpoch(%s, %d, %d) failed: %v", content, i+1, at, err)
		}
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	for _, cfg := range []impl.LedgerConfig{{MaxEpochsPerContent: 0}, {MaxEpochsPerContent: -2}} {
		if _, err := impl.NewKeyRotationLedger(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewKeyRotationLedger(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	if _, err := impl.NewKeyRotationLedger(ledgerConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestAddEpochValidatesInputs(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	cases := []struct {
		content string
		id      int64
		key     string
		at      int64
		want    error
	}{
		{"", 1, "key", 0, impl.ErrInvalidContent},
		{"c", 1, "  ", 0, impl.ErrInvalidKey},
		{"c", 1, "key", -1, impl.ErrInvalidTime},
		{"c", 0, "key", 0, impl.ErrInvalidEpoch},
		{"c", -4, "key", 0, impl.ErrInvalidEpoch},
	}
	for _, c := range cases {
		if err := l.AddEpoch(c.content, c.id, c.key, c.at); !errors.Is(err, c.want) {
			t.Fatalf("AddEpoch(%q,%d,%q,%d) error = %v, want %v", c.content, c.id, c.key, c.at, err, c.want)
		}
	}
	if err := l.AddEpoch("c", 1, "key", 0); err != nil {
		t.Fatalf("valid AddEpoch failed: %v", err)
	}
	epochs := l.Epochs("c")
	if len(epochs) != 1 || epochs[0].ID != 1 || epochs[0].KeyID != "key" || epochs[0].NotBefore != 0 {
		t.Fatalf("Epochs(c) = %+v, want one epoch at 0", epochs)
	}
}

func TestAddEpochRejectsDuplicateID(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	if err := l.AddEpoch("c", 5, "key-one", 0); err != nil {
		t.Fatalf("first AddEpoch failed: %v", err)
	}
	if err := l.AddEpoch("c", 5, "key-two", 1000); !errors.Is(err, impl.ErrEpochExists) {
		t.Fatalf("duplicate epoch id error = %v, want ErrEpochExists", err)
	}
	if got := len(l.Epochs("c")); got != 1 {
		t.Fatalf("Epochs(c) length = %d after rejected duplicate, want 1", got)
	}
}

func TestEpochAtResolvesLatestBoundary(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000, 2000)
	cases := []struct {
		at   int64
		want int64
		ok   bool
	}{
		{0, 1, true},
		{999, 1, true},
		{1000, 2, true},
		{1999, 2, true},
		{2000, 3, true},
		{999999, 3, true},
		{-1, 0, false},
	}
	for _, c := range cases {
		epoch, ok := l.EpochAt("c", c.at)
		if ok != c.ok || (ok && epoch.ID != c.want) {
			t.Fatalf("EpochAt(c,%d) = (%+v,%v), want id %d ok=%v", c.at, epoch, ok, c.want, c.ok)
		}
	}
	if _, ok := l.EpochAt("missing", 10); ok {
		t.Fatal("EpochAt on unknown content reported an epoch")
	}
}

func TestRotateCreatesNextEpochAndRejectsBackwards(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	if _, err := l.Rotate("c", "key", 100); !errors.Is(err, impl.ErrNoEpoch) {
		t.Fatalf("Rotate without epochs error = %v, want ErrNoEpoch", err)
	}
	if err := l.AddEpoch("c", 1, "key-one", 1000); err != nil {
		t.Fatalf("AddEpoch failed: %v", err)
	}
	if _, err := l.Rotate("c", "key-two", 1000); !errors.Is(err, impl.ErrEpochConflict) {
		t.Fatalf("Rotate at the current boundary error = %v, want ErrEpochConflict", err)
	}
	if _, err := l.Rotate("c", "key-two", 999); !errors.Is(err, impl.ErrEpochConflict) {
		t.Fatalf("Rotate backwards error = %v, want ErrEpochConflict", err)
	}
	if _, err := l.Rotate("c", " ", 2000); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("Rotate with a blank key error = %v, want ErrInvalidKey", err)
	}
	id, err := l.Rotate("c", "key-two", 2000)
	if err != nil {
		t.Fatalf("Rotate forward failed: %v", err)
	}
	if id != 2 {
		t.Fatalf("Rotate returned id %d, want 2", id)
	}
	epoch, ok := l.EpochAt("c", 2000)
	if !ok || epoch.ID != 2 || epoch.KeyID != "key-two" {
		t.Fatalf("EpochAt(c,2000) = %+v ok=%v, want the rotated epoch", epoch, ok)
	}
}

func TestActiveEpochCapRetiresOldest(t *testing.T) {
	cfg := ledgerConfig()
	cfg.MaxEpochsPerContent = 2
	l := newLedger(t, cfg)
	seedEpochs(t, l, "c", 0, 1000, 2000)
	st := l.Stats("c")
	if st.Epochs != 3 || st.Active != 2 || st.Retired != 1 {
		t.Fatalf("Stats(c) = %+v, want Epochs=3 Active=2 Retired=1", st)
	}
	epoch, ok := l.EpochAt("c", 0)
	if !ok || epoch.ID != 1 {
		t.Fatalf("EpochAt(c,0) = %+v ok=%v, want the retired epoch 1 still resolvable", epoch, ok)
	}
	if got := len(l.Epochs("c")); got != 3 {
		t.Fatalf("Epochs(c) length = %d, want retired epochs kept for history", got)
	}
}

func TestAddSegmentValidatesAndRejectsOverlap(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	if err := l.AddSegment("c", 0, 0, 100); err != nil {
		t.Fatalf("AddSegment(0) failed: %v", err)
	}
	if err := l.AddSegment("c", 0, 200, 300); !errors.Is(err, impl.ErrSegmentExists) {
		t.Fatalf("duplicate index error = %v, want ErrSegmentExists", err)
	}
	if err := l.AddSegment("c", 1, 50, 150); !errors.Is(err, impl.ErrSegmentOverlap) {
		t.Fatalf("overlapping segment error = %v, want ErrSegmentOverlap", err)
	}
	if err := l.AddSegment("c", 2, 200, 200); !errors.Is(err, impl.ErrInvalidSegment) {
		t.Fatalf("empty range error = %v, want ErrInvalidSegment", err)
	}
	if err := l.AddSegment("c", 3, 300, 200); !errors.Is(err, impl.ErrInvalidSegment) {
		t.Fatalf("inverted range error = %v, want ErrInvalidSegment", err)
	}
	if err := l.AddSegment("c", -1, 0, 10); !errors.Is(err, impl.ErrInvalidSegment) {
		t.Fatalf("negative index error = %v, want ErrInvalidSegment", err)
	}
	if err := l.AddSegment(" ", 4, 0, 10); !errors.Is(err, impl.ErrInvalidContent) {
		t.Fatalf("blank content error = %v, want ErrInvalidContent", err)
	}
	if err := l.AddSegment("c", 4, 200, 300); err != nil {
		t.Fatalf("adjacent segment rejected: %v", err)
	}
	if got := l.Stats("c").Segments; got != 2 {
		t.Fatalf("Stats(c).Segments = %d, want 2", got)
	}
}

func TestCoverageSplitsSegmentAtEpochBoundary(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000)
	if err := l.AddSegment("c", 0, 0, 1500); err != nil {
		t.Fatalf("AddSegment failed: %v", err)
	}
	coverage, err := l.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("SegmentCoverage failed: %v", err)
	}
	if len(coverage) != 2 {
		t.Fatalf("SegmentCoverage returned %d pieces, want 2", len(coverage))
	}
	first, second := coverage[0], coverage[1]
	if first.EpochID != 1 || first.StartMs != 0 || first.EndMs != 1000 || !first.Decryptable {
		t.Fatalf("first piece = %+v, want [0,1000) under epoch 1", first)
	}
	if second.EpochID != 2 || second.StartMs != 1000 || second.EndMs != 1500 || !second.Decryptable {
		t.Fatalf("second piece = %+v, want [1000,1500) under epoch 2", second)
	}
}

func TestCoverageMarksUncoveredTail(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	if err := l.AddEpoch("c", 1, "key", 3000); err != nil {
		t.Fatalf("AddEpoch failed: %v", err)
	}
	if err := l.AddSegment("c", 0, 1000, 1500); err != nil {
		t.Fatalf("AddSegment failed: %v", err)
	}
	coverage, err := l.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("SegmentCoverage failed: %v", err)
	}
	if len(coverage) != 1 {
		t.Fatalf("SegmentCoverage returned %d pieces, want 1", len(coverage))
	}
	piece := coverage[0]
	if piece.EpochID != 0 || piece.Decryptable || piece.StartMs != 1000 || piece.EndMs != 1500 {
		t.Fatalf("piece = %+v, want an uncovered [1000,1500)", piece)
	}
	if got := l.Stats("c").Uncovered; got != 1 {
		t.Fatalf("Stats(c).Uncovered = %d, want 1", got)
	}
}

func TestRevokeMarksCoverageUndecryptable(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000)
	if err := l.AddSegment("c", 0, 0, 1500); err != nil {
		t.Fatalf("AddSegment failed: %v", err)
	}
	if err := l.Revoke("c", 2); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	coverage, err := l.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("SegmentCoverage failed: %v", err)
	}
	if !coverage[0].Decryptable {
		t.Fatalf("piece under epoch 1 became undecryptable: %+v", coverage[0])
	}
	if coverage[1].Decryptable {
		t.Fatalf("piece under the revoked epoch stayed decryptable: %+v", coverage[1])
	}
	epochs := l.Epochs("c")
	if len(epochs) != 2 || !epochs[1].Revoked {
		t.Fatalf("Epochs(c) = %+v, want the revoked epoch kept in the table", epochs)
	}
	if got := l.Stats("c").Revoked; got != 1 {
		t.Fatalf("Stats(c).Revoked = %d, want 1", got)
	}
	if err := l.Revoke("c", 2); !errors.Is(err, impl.ErrEpochRevoked) {
		t.Fatalf("second Revoke error = %v, want ErrEpochRevoked", err)
	}
	if err := l.Revoke("c", 99); !errors.Is(err, impl.ErrEpochNotFound) {
		t.Fatalf("Revoke(99) error = %v, want ErrEpochNotFound", err)
	}
}

func TestLicenseWindowClipsAtNextEpoch(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000, 2000)
	lic, err := l.LicenseWindow("c", 500, 3000)
	if err != nil {
		t.Fatalf("LicenseWindow(500,3000) failed: %v", err)
	}
	if lic.StartMs != 500 || lic.EndMs != 1000 || !reflect.DeepEqual(lic.EpochIDs, []int64{1}) {
		t.Fatalf("LicenseWindow(500,3000) = %+v, want [500,1000) with epoch 1 only", lic)
	}
	lic, err = l.LicenseWindow("c", 1500, 1600)
	if err != nil {
		t.Fatalf("LicenseWindow(1500,1600) failed: %v", err)
	}
	if lic.StartMs != 1500 || lic.EndMs != 1600 || !reflect.DeepEqual(lic.EpochIDs, []int64{2}) {
		t.Fatalf("LicenseWindow(1500,1600) = %+v, want the whole span under epoch 2", lic)
	}
	lic, err = l.LicenseWindow("c", 0, 2500)
	if err != nil {
		t.Fatalf("LicenseWindow(0,2500) failed: %v", err)
	}
	if lic.StartMs != 0 || lic.EndMs != 1000 {
		t.Fatalf("LicenseWindow(0,2500) = %+v, want the window capped at 1000", lic)
	}
}

func TestLicenseWindowRejectsInvalidRange(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 1000)
	cases := []struct {
		start int64
		end   int64
		want  error
	}{
		{1000, 1000, impl.ErrInvalidWindow},
		{1200, 1000, impl.ErrInvalidWindow},
		{-1, 100, impl.ErrInvalidWindow},
		{500, 900, impl.ErrNoEpoch},
	}
	for _, c := range cases {
		if _, err := l.LicenseWindow("c", c.start, c.end); !errors.Is(err, c.want) {
			t.Fatalf("LicenseWindow(%d,%d) error = %v, want %v", c.start, c.end, err, c.want)
		}
	}
	if _, err := l.LicenseWindow("missing", 0, 100); !errors.Is(err, impl.ErrNoEpoch) {
		t.Fatalf("LicenseWindow on unknown content error = %v, want ErrNoEpoch", err)
	}
}

func TestReencryptPlanListsStaleRanges(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000, 2000)
	if err := l.AddSegment("c", 0, 0, 1500); err != nil {
		t.Fatalf("AddSegment(0) failed: %v", err)
	}
	if err := l.AddSegment("c", 1, 1500, 3000); err != nil {
		t.Fatalf("AddSegment(1) failed: %v", err)
	}
	plan, err := l.ReencryptPlan("c", 3)
	if err != nil {
		t.Fatalf("ReencryptPlan failed: %v", err)
	}
	if plan.ContentID != "c" || plan.Target != 3 {
		t.Fatalf("plan header = %+v, want content c targeting epoch 3", plan)
	}
	want := []impl.PlanRange{
		{SegmentIndex: 0, StartMs: 0, EndMs: 1000, FromEpoch: 1, ToEpoch: 3},
		{SegmentIndex: 0, StartMs: 1000, EndMs: 1500, FromEpoch: 2, ToEpoch: 3},
		{SegmentIndex: 1, StartMs: 1500, EndMs: 2000, FromEpoch: 2, ToEpoch: 3},
	}
	if !reflect.DeepEqual(plan.Ranges, want) {
		t.Fatalf("plan ranges = %+v, want %+v", plan.Ranges, want)
	}
	if _, err := l.ReencryptPlan("c", 99); !errors.Is(err, impl.ErrEpochNotFound) {
		t.Fatalf("ReencryptPlan(99) error = %v, want ErrEpochNotFound", err)
	}
	if err := l.Revoke("c", 2); err != nil {
		t.Fatalf("Revoke(2) failed: %v", err)
	}
	if _, err := l.ReencryptPlan("c", 2); !errors.Is(err, impl.ErrEpochRevoked) {
		t.Fatalf("ReencryptPlan(revoked) error = %v, want ErrEpochRevoked", err)
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000, 2000)
	if err := l.AddSegment("c", 0, 0, 1500); err != nil {
		t.Fatalf("AddSegment(0) failed: %v", err)
	}
	if err := l.AddSegment("c", 1, 1500, 3000); err != nil {
		t.Fatalf("AddSegment(1) failed: %v", err)
	}
	if err := l.Revoke("c", 2); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newLedger(t, ledgerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !reflect.DeepEqual(restored.Epochs("c"), l.Epochs("c")) {
		t.Fatalf("restored Epochs = %+v, want %+v", restored.Epochs("c"), l.Epochs("c"))
	}
	before, err := l.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("SegmentCoverage failed: %v", err)
	}
	after, err := restored.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("restored SegmentCoverage failed: %v", err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("restored coverage = %+v, want %+v", after, before)
	}
	if got, want := restored.Stats("c"), l.Stats("c"); got != want {
		t.Fatalf("restored Stats = %+v, want %+v", got, want)
	}
	licBefore, err := l.LicenseWindow("c", 500, 3000)
	if err != nil {
		t.Fatalf("LicenseWindow failed: %v", err)
	}
	licAfter, err := restored.LicenseWindow("c", 500, 3000)
	if err != nil {
		t.Fatalf("restored LicenseWindow failed: %v", err)
	}
	if !reflect.DeepEqual(licAfter, licBefore) {
		t.Fatalf("restored license = %+v, want %+v", licAfter, licBefore)
	}
	fresh := newLedger(t, ledgerConfig())
	if err := fresh.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentSegmentsAndEpochQueries(t *testing.T) {
	l := newLedger(t, ledgerConfig())
	seedEpochs(t, l, "c", 0, 1000)

	stop := make(chan struct{})
	var reader sync.WaitGroup
	reader.Add(1)
	go func() {
		defer reader.Done()
		for {
			select {
			case <-stop:
				return
			default:
				epoch, ok := l.EpochAt("c", 500)
				if !ok || epoch.ID != 1 {
					t.Errorf("concurrent EpochAt(c,500) = %+v ok=%v, want epoch 1", epoch, ok)
					return
				}
			}
		}
	}()

	var writers sync.WaitGroup
	for g := 0; g < 8; g++ {
		g := g
		writers.Add(1)
		go func() {
			defer writers.Done()
			for j := 0; j < 8; j++ {
				index := g*8 + j
				if err := l.AddSegment("c", index, int64(index)*10, int64(index)*10+5); err != nil {
					t.Errorf("concurrent AddSegment(%d) failed: %v", index, err)
					return
				}
			}
		}()
	}
	writers.Wait()
	close(stop)
	reader.Wait()

	coverage, err := l.SegmentCoverage("c")
	if err != nil {
		t.Fatalf("SegmentCoverage failed: %v", err)
	}
	if len(coverage) != 64 {
		t.Fatalf("SegmentCoverage returned %d pieces, want 64", len(coverage))
	}
	st := l.Stats("c")
	if st.Segments != 64 || st.Pieces != 64 || st.Uncovered != 0 {
		t.Fatalf("Stats(c) = %+v, want Segments=64 Pieces=64 Uncovered=0", st)
	}
}
