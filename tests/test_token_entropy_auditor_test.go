package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln-02"
)

func partByKind(parts []impl.Part, kind string) (impl.Part, bool) {
	for _, p := range parts {
		if p.Kind == kind {
			return p, true
		}
	}
	return impl.Part{}, false
}

func TestFeedRejectsEmptyToken(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	if err := a.Feed(impl.Sample{Family: "billing", Token: ""}); !errors.Is(err, impl.ErrEmptyToken) {
		t.Fatalf("empty token error = %v, want ErrEmptyToken", err)
	}
	if err := a.Feed(impl.Sample{Family: "billing", Token: "   "}); !errors.Is(err, impl.ErrEmptyToken) {
		t.Fatalf("blank token error = %v, want ErrEmptyToken", err)
	}
}

func TestFeedRejectsBlankFamily(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	if err := a.Feed(impl.Sample{Family: " ", Token: "app_1_abcd"}); !errors.Is(err, impl.ErrInvalidFamily) {
		t.Fatalf("blank family error = %v, want ErrInvalidFamily", err)
	}
}

func TestFeedCountsPerFamilyUnderConcurrency(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, MaxSamplesPerFamily: 4096, Threshold: impl.GradeWeak})

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				token := fmt.Sprintf("pfx_%d_a1b2", g*4+i)
				if err := a.Feed(impl.Sample{Family: "bulk", Token: token, Scope: "s1", At: int64(g*4 + i)}); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	if n := len(errs); n != 0 {
		t.Fatalf("concurrent Feed returned %d errors", n)
	}

	sum, err := a.Report()
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if sum.Total != 32 {
		t.Fatalf("Total = %d, want 32", sum.Total)
	}
	if len(sum.Families) != 1 || sum.Families[0].Family != "bulk" || sum.Families[0].Samples != 32 {
		t.Fatalf("families = %+v, want one bulk family with 32 samples", sum.Families)
	}
}

func TestSegmentSplitsPrefixNumericRandom(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	parts, err := a.Segment(impl.Sample{Family: "billing", Token: "app_123456_9fAq"})
	if err != nil {
		t.Fatalf("Segment failed: %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(parts))
	}
	if parts[0].Kind != impl.KindPrefix || parts[0].Text != "app" || parts[0].Start != 0 || parts[0].Length != 3 {
		t.Fatalf("prefix part = %+v, want app at 0 length 3", parts[0])
	}
	if parts[1].Kind != impl.KindNumeric || parts[1].Text != "123456" || parts[1].Start != 4 || parts[1].Length != 6 {
		t.Fatalf("numeric part = %+v, want 123456 at 4 length 6", parts[1])
	}
	if parts[2].Kind != impl.KindRandom || parts[2].Text != "9fAq" || parts[2].Start != 11 || parts[2].Length != 4 {
		t.Fatalf("random part = %+v, want 9fAq at 11 length 4", parts[2])
	}
}

func TestSegmentRejectsMalformedToken(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	if _, err := a.Segment(impl.Sample{Family: "billing", Token: "abcdef"}); !errors.Is(err, impl.ErrMalformedToken) {
		t.Fatalf("token without separators error = %v, want ErrMalformedToken", err)
	}
	if _, err := a.Segment(impl.Sample{Family: "billing", Token: "app__abc"}); !errors.Is(err, impl.ErrMalformedToken) {
		t.Fatalf("token with empty segment error = %v, want ErrMalformedToken", err)
	}
}

func TestDetectMarksCounterSegment(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})
	tokens := []string{"inv_100_a1b2", "inv_101_c3d4", "inv_102_e5f6", "inv_103_g7h8", "inv_104_i9j0"}
	for i, tok := range tokens {
		if err := a.Feed(impl.Sample{Family: "billing", Token: tok, Scope: "prod", At: int64(i)}); err != nil {
			t.Fatalf("Feed(%q) failed: %v", tok, err)
		}
	}

	st, err := a.Detect(impl.Sample{Family: "billing", Token: "inv_104_i9j0", Scope: "prod", At: 4})
	if err != nil {
		t.Fatalf("Detect failed: %v", err)
	}
	if st.CounterHits != 1 {
		t.Fatalf("CounterHits = %d, want 1", st.CounterHits)
	}
	counter, ok := partByKind(st.Parts, impl.KindCounter)
	if !ok || counter.Text != "104" {
		t.Fatalf("counter part = %+v ok=%v, want text 104", counter, ok)
	}
	if st.Random != "i9j0" {
		t.Fatalf("random remainder = %q, want i9j0", st.Random)
	}
	if st.Samples != 5 {
		t.Fatalf("Samples = %d, want 5", st.Samples)
	}
}

func TestDetectMarksTimestampSegment(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})
	tokens := []string{
		"log_1732000000_ab12cd",
		"log_1732003600_ef34gh",
		"log_1732007200_ij56kl",
		"log_1732010800_mn78op",
		"log_1732014400_qr90st",
	}
	for i, tok := range tokens {
		if err := a.Feed(impl.Sample{Family: "audit", Token: tok, Scope: "prod", At: int64(i)}); err != nil {
			t.Fatalf("Feed(%q) failed: %v", tok, err)
		}
	}

	st, err := a.Detect(impl.Sample{Family: "audit", Token: "log_1732014400_qr90st", Scope: "prod", At: 4})
	if err != nil {
		t.Fatalf("Detect failed: %v", err)
	}
	if st.TimestampHits != 1 {
		t.Fatalf("TimestampHits = %d, want 1", st.TimestampHits)
	}
	ts, ok := partByKind(st.Parts, impl.KindTimestamp)
	if !ok || ts.Text != "1732014400" {
		t.Fatalf("timestamp part = %+v ok=%v, want text 1732014400", ts, ok)
	}
	if st.CounterHits != 0 {
		t.Fatalf("CounterHits = %d, want 0 for a timestamp family", st.CounterHits)
	}
}

func TestScoreGradesShortRandomAsWeak(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	grade, err := a.Score(impl.Structure{Family: "billing", Samples: 32, Random: "abcdef"})
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if grade != impl.GradeWeak {
		t.Fatalf("grade = %d, want GradeWeak for 6 random characters over 6 symbols", grade)
	}
}

func TestScoreGradesLongRandomAsStrong(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	grade, err := a.Score(impl.Structure{Family: "billing", Samples: 32, Random: "0123456789abcdef"})
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if grade != impl.GradeStrong {
		t.Fatalf("grade = %d, want GradeStrong for 16 random characters over 16 symbols", grade)
	}
}

func TestSetThresholdRejectsInvalidGrade(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	if err := a.SetThreshold(impl.GradeInsufficient); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("insufficient threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := a.SetThreshold(impl.GradeStrong); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("strong threshold error = %v, want ErrInvalidThreshold", err)
	}
	if err := a.SetThreshold(impl.GradeWeak); err != nil {
		t.Fatalf("weak threshold failed: %v", err)
	}
	if err := a.SetThreshold(impl.GradeCritical); err != nil {
		t.Fatalf("critical threshold failed: %v", err)
	}
}

func TestSetThresholdKeepsStructureStable(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})
	tokens := []string{"svc_900_abcdefgh", "svc_901_abcdefgh", "svc_902_abcdefgh", "svc_903_abcdefgh", "svc_904_abcdefgh"}
	for i, tok := range tokens {
		if err := a.Feed(impl.Sample{Family: "svc", Token: tok, Scope: "prod", At: int64(i)}); err != nil {
			t.Fatalf("Feed(%q) failed: %v", tok, err)
		}
	}
	sample := impl.Sample{Family: "svc", Token: "svc_904_abcdefgh", Scope: "prod", At: 4}

	before, err := a.Detect(sample)
	if err != nil {
		t.Fatalf("Detect before threshold change failed: %v", err)
	}
	if before.Grade != impl.GradeStrong {
		t.Fatalf("grade before threshold change = %d, want GradeStrong", before.Grade)
	}
	if err := a.SetThreshold(impl.GradeCritical); err != nil {
		t.Fatalf("SetThreshold(Critical) failed: %v", err)
	}
	after, err := a.Detect(sample)
	if err != nil {
		t.Fatalf("Detect after threshold change failed: %v", err)
	}
	if after.Grade != impl.GradeWeak {
		t.Fatalf("grade after threshold change = %d, want GradeWeak", after.Grade)
	}
	if after.EntropyBits != before.EntropyBits || after.Random != before.Random || len(after.Parts) != len(before.Parts) {
		t.Fatalf("structure changed with the threshold: before=%+v after=%+v", before, after)
	}
	if after.CounterHits != before.CounterHits || after.TimestampHits != before.TimestampHits {
		t.Fatalf("hit counts changed with the threshold: before=%+v after=%+v", before, after)
	}
}

func TestCompareReportsCounterStep(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})

	d, err := a.Compare(
		impl.Sample{Family: "billing", Token: "app_100_abcd", At: 1},
		impl.Sample{Family: "billing", Token: "app_101_abce", At: 2},
	)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if !d.SharedPrefix || d.CounterStep != 1 || d.LengthDelta != 0 {
		t.Fatalf("delta = %+v, want shared prefix with counter step 1 and no length delta", d)
	}

	if _, err := a.Compare(
		impl.Sample{Family: "billing", Token: "app_100_abcd"},
		impl.Sample{Family: "audit", Token: "app_101_abce"},
	); !errors.Is(err, impl.ErrFamilyMismatch) {
		t.Fatalf("cross family compare error = %v, want ErrFamilyMismatch", err)
	}
}

func TestResetDropsOnlyNamedScope(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})
	if err := a.Feed(impl.Sample{Family: "billing", Token: "app_1_abcd", Scope: "prod"}); err != nil {
		t.Fatalf("Feed billing failed: %v", err)
	}
	if err := a.Feed(impl.Sample{Family: "audit", Token: "log_1_efgh", Scope: "stage"}); err != nil {
		t.Fatalf("Feed audit failed: %v", err)
	}

	if err := a.Reset("stage"); err != nil {
		t.Fatalf("Reset(stage) failed: %v", err)
	}
	sum, err := a.Report()
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if sum.Total != 1 {
		t.Fatalf("Total after Reset = %d, want 1", sum.Total)
	}
	if len(sum.Families) != 1 || sum.Families[0].Family != "billing" {
		t.Fatalf("families after Reset = %+v, want only billing", sum.Families)
	}
}

func TestSnapshotRestoreKeepsSamplesAndThreshold(t *testing.T) {
	cfg := impl.Config{MinSamples: 4, MaxSamplesPerFamily: 128, Threshold: impl.GradeWeak}
	a := impl.NewTokenEntropyAuditor(cfg)
	tokens := []string{"inv_100_a1b2", "inv_101_c3d4", "inv_102_e5f6", "inv_103_g7h8", "inv_104_i9j0"}
	for i, tok := range tokens {
		if err := a.Feed(impl.Sample{Family: "billing", Token: tok, Scope: "prod", At: int64(i)}); err != nil {
			t.Fatalf("Feed(%q) failed: %v", tok, err)
		}
	}
	if err := a.SetThreshold(impl.GradeCritical); err != nil {
		t.Fatalf("SetThreshold failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	b := impl.NewTokenEntropyAuditor(cfg)
	if err := b.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	sample := impl.Sample{Family: "billing", Token: "inv_104_i9j0", Scope: "prod", At: 4}
	before, err := a.Detect(sample)
	if err != nil {
		t.Fatalf("Detect on source failed: %v", err)
	}
	after, err := b.Detect(sample)
	if err != nil {
		t.Fatalf("Detect after Restore failed: %v", err)
	}
	if after.CounterHits != before.CounterHits || after.Random != before.Random || after.EntropyBits != before.EntropyBits || after.Grade != before.Grade {
		t.Fatalf("restored structure = %+v, want %+v", after, before)
	}
	sum, err := b.Report()
	if err != nil {
		t.Fatalf("Report after Restore failed: %v", err)
	}
	if sum.Total != 5 {
		t.Fatalf("restored Total = %d, want 5", sum.Total)
	}
	if err := b.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("short snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestReportSortsFamilies(t *testing.T) {
	a := impl.NewTokenEntropyAuditor(impl.Config{MinSamples: 4, Threshold: impl.GradeWeak})
	feed := func(family, prefix string) {
		for i := 0; i < 2; i++ {
			tok := fmt.Sprintf("%s_%d_abcd", prefix, i)
			if err := a.Feed(impl.Sample{Family: family, Token: tok, Scope: "prod", At: int64(i)}); err != nil {
				t.Fatalf("Feed(%s) failed: %v", family, err)
			}
		}
	}
	feed("zeta", "z")
	feed("alpha", "a")
	feed("mid", "m")

	sum, err := a.Report()
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if len(sum.Families) != 3 {
		t.Fatalf("families = %d, want 3", len(sum.Families))
	}
	want := []string{"alpha", "mid", "zeta"}
	for i, name := range want {
		if sum.Families[i].Family != name {
			t.Fatalf("family[%d] = %q, want %q", i, sum.Families[i].Family, name)
		}
	}
	if sum.Total != 6 {
		t.Fatalf("Total = %d, want 6", sum.Total)
	}
}
