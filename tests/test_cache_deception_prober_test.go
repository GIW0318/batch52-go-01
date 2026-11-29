package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln2-04"
)

type fakeFetcher struct {
	mu        sync.Mutex
	primeResp impl.FetchResponse
	probeResp impl.FetchResponse
	purgeResp impl.FetchResponse
	requests  []impl.FetchRequest
}

func (f *fakeFetcher) Fetch(req impl.FetchRequest) (impl.FetchResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if req.Purge {
		return f.purgeResp, nil
	}
	if req.Authenticated {
		return f.primeResp, nil
	}
	return f.probeResp, nil
}

func (f *fakeFetcher) last() impl.FetchRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return impl.FetchRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func baseOptions() impl.Options {
	return impl.Options{
		StaticSuffixes: []string{".css", ".js"},
		Delimiters:     []string{"%00"},
		MaxCandidates:  10,
	}
}

func newProber(t *testing.T, opts impl.Options) *impl.CacheDeceptionProber {
	t.Helper()
	p, err := impl.NewCacheDeceptionProber(opts)
	if err != nil {
		t.Fatalf("NewCacheDeceptionProber(%+v) failed: %v", opts, err)
	}
	return p
}

func addReportResource(t *testing.T, p *impl.CacheDeceptionProber) {
	t.Helper()
	if err := p.AddResource(impl.Resource{ID: "report", Path: "/reports/q3", AuthOnly: true, ContentType: "text/html"}); err != nil {
		t.Fatalf("AddResource(report) failed: %v", err)
	}
}

func generate(t *testing.T, p *impl.CacheDeceptionProber, resourceID string) []impl.Candidate {
	t.Helper()
	cands, err := p.Generate(resourceID)
	if err != nil {
		t.Fatalf("Generate(%s) failed: %v", resourceID, err)
	}
	return cands
}

func TestNewProberRejectsMissingSuffixes(t *testing.T) {
	if _, err := impl.NewCacheDeceptionProber(impl.Options{MaxCandidates: 4}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("missing suffixes error = %v, want ErrInvalidOptions", err)
	}
	if _, err := impl.NewCacheDeceptionProber(impl.Options{StaticSuffixes: []string{".css"}, MaxCandidates: 0}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("MaxCandidates=0 error = %v, want ErrInvalidOptions", err)
	}
}

func TestAddResourceRejectsRelativePath(t *testing.T) {
	p := newProber(t, baseOptions())
	if err := p.AddResource(impl.Resource{ID: "report", Path: "reports/q3"}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("relative path error = %v, want ErrInvalidResource", err)
	}
	if err := p.AddResource(impl.Resource{Path: "/reports/q3"}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("empty id error = %v, want ErrInvalidResource", err)
	}
}

func TestGenerateCoversAllVariants(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	cands := generate(t, p, "report")
	if len(cands) != 5 {
		t.Fatalf("Generate returned %d candidates, want 5", len(cands))
	}
	seen := map[string]int{}
	for _, cand := range cands {
		seen[cand.Variant]++
		if cand.ResourceID != "report" {
			t.Fatalf("candidate %s resource = %q, want report", cand.Path, cand.ResourceID)
		}
		if len(cand.Path) <= len("/reports/q3") {
			t.Fatalf("candidate path %q does not extend the resource path", cand.Path)
		}
	}
	want := map[string]int{
		impl.VariantSuffix:    2,
		impl.VariantPathParam: 1,
		impl.VariantDelimiter: 1,
		impl.VariantCase:      1,
	}
	for variant, count := range want {
		if seen[variant] != count {
			t.Fatalf("variant %q count = %d, want %d (all=%v)", variant, seen[variant], count, seen)
		}
	}
}

func TestGenerateRejectsUnknownResource(t *testing.T) {
	p := newProber(t, baseOptions())
	if _, err := p.Generate("missing"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Generate(missing) error = %v, want ErrUnknownResource", err)
	}
}

func TestGenerateRespectsCandidateCap(t *testing.T) {
	opts := baseOptions()
	opts.MaxCandidates = 2
	p := newProber(t, opts)
	addReportResource(t, p)
	cands := generate(t, p, "report")
	if len(cands) != 2 {
		t.Fatalf("Generate returned %d candidates, want the 2 candidate cap", len(cands))
	}
	if cands[0].Path != "/reports/q3.css" || cands[1].Path != "/reports/q3.js" {
		t.Fatalf("capped candidates = %q,%q, want the two suffix variants in declaration order", cands[0].Path, cands[1].Path)
	}
}

func TestPrimeRequiresFetcher(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	cands := generate(t, p, "report")
	if _, err := p.Prime(cands[0]); !errors.Is(err, impl.ErrMissingFetcher) {
		t.Fatalf("Prime without fetcher error = %v, want ErrMissingFetcher", err)
	}
}

func TestPrimeMarksAuthenticatedRequest(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	fetcher := &fakeFetcher{primeResp: impl.FetchResponse{
		Status:      200,
		CacheStatus: impl.CacheMiss,
		Body:        "owner=alice",
		CacheKey:    "edge:/reports/q3.css",
		Layer:       "edge",
		Written:     true,
	}}
	if err := p.SetFetcher(fetcher); err != nil {
		t.Fatalf("SetFetcher failed: %v", err)
	}
	cands := generate(t, p, "report")
	obs, err := p.Prime(cands[0])
	if err != nil {
		t.Fatalf("Prime failed: %v", err)
	}
	if !obs.Authenticated || !obs.Stored {
		t.Fatalf("prime observation authenticated=%v stored=%v, want both true", obs.Authenticated, obs.Stored)
	}
	req := fetcher.last()
	if !req.Authenticated || req.Method != "GET" || req.Path != cands[0].Path {
		t.Fatalf("prime request = %+v, want an authenticated GET on %s", req, cands[0].Path)
	}
}

func TestProbeIsAnonymousAndUsesCacheKey(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	fetcher := &fakeFetcher{
		primeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheMiss, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge", Written: true},
		probeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheHit, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge"},
	}
	if err := p.SetFetcher(fetcher); err != nil {
		t.Fatalf("SetFetcher failed: %v", err)
	}
	cands := generate(t, p, "report")
	if _, err := p.Prime(cands[0]); err != nil {
		t.Fatalf("Prime failed: %v", err)
	}
	obs, err := p.Probe(cands[0])
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if obs.Authenticated {
		t.Fatal("probe observation is marked authenticated")
	}
	req := fetcher.last()
	if req.Authenticated {
		t.Fatal("probe request was sent with credentials")
	}
	if req.CacheKey != "edge:/reports/q3.css" {
		t.Fatalf("probe cache key = %q, want the key observed during prime", req.CacheKey)
	}
	if req.Path != cands[0].Path {
		t.Fatalf("probe path = %q, want %q", req.Path, cands[0].Path)
	}
}

func TestClassifyFlagsDeceptionWhenBothConditionsHold(t *testing.T) {
	p := newProber(t, baseOptions())
	prime := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge", Stored: true}
	probe := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", CacheStatus: impl.CacheHit, CacheKey: "edge:/reports/q3.css", Layer: "edge"}
	verdict, err := p.Classify(prime, probe)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if verdict.Kind != impl.KindDeception {
		t.Fatalf("verdict kind = %q, want %q", verdict.Kind, impl.KindDeception)
	}
	if verdict.Reason == "" || len(verdict.Evidence) == 0 {
		t.Fatalf("verdict %+v must carry a reason and evidence", verdict)
	}
}

func TestClassifySuspiciousWhenOnlyAuthenticationCached(t *testing.T) {
	p := newProber(t, baseOptions())
	prime := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", Stored: true}
	probe := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", CacheStatus: impl.CacheMiss}
	verdict, err := p.Classify(prime, probe)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if verdict.Kind != impl.KindSuspicious {
		t.Fatalf("verdict kind = %q, want %q when the anonymous request missed", verdict.Kind, impl.KindSuspicious)
	}
}

func TestClassifyPublicResourceIsNotDeception(t *testing.T) {
	p := newProber(t, baseOptions())
	prime := impl.Observation{CandidateID: "c1", AuthOnly: false, Status: 200, Body: "team=blue", Stored: true}
	probe := impl.Observation{CandidateID: "c1", AuthOnly: false, Status: 200, Body: "team=blue", CacheStatus: impl.CacheHit}
	verdict, err := p.Classify(prime, probe)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if verdict.Kind != impl.KindPublic {
		t.Fatalf("verdict kind = %q, want %q for a public resource", verdict.Kind, impl.KindPublic)
	}
}

func TestClassifyNormalizesSuppressedFields(t *testing.T) {
	p := newProber(t, baseOptions())
	if err := p.Suppress("ts"); err != nil {
		t.Fatalf("Suppress(ts) failed: %v", err)
	}
	prime := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice&ts=1", Stored: true}
	probe := impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice&ts=2", CacheStatus: impl.CacheHit}
	verdict, err := p.Classify(prime, probe)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if verdict.Kind != impl.KindDeception {
		t.Fatalf("verdict kind = %q, want %q after the dynamic field is normalized away", verdict.Kind, impl.KindDeception)
	}
	if len(verdict.Evidence) == 0 {
		t.Fatal("verdict carries no evidence")
	}
}

func TestCleanReportsPurgedLayer(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	fetcher := &fakeFetcher{
		primeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheMiss, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge", Written: true},
		purgeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheMiss, Layer: "edge", Purged: true, Remaining: 0},
	}
	if err := p.SetFetcher(fetcher); err != nil {
		t.Fatalf("SetFetcher failed: %v", err)
	}
	cands := generate(t, p, "report")
	if _, err := p.Prime(cands[0]); err != nil {
		t.Fatalf("Prime failed: %v", err)
	}
	results, err := p.Clean(cands[0])
	if err != nil {
		t.Fatalf("Clean failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("Clean returned %d results, want 1", len(results))
	}
	if results[0].Layer != "edge" || !results[0].Purged || results[0].Remaining != 0 {
		t.Fatalf("clean result = %+v, want edge purged with nothing remaining", results[0])
	}
	req := fetcher.last()
	if !req.Purge || req.CacheKey != "edge:/reports/q3.css" {
		t.Fatalf("purge request = %+v, want a purge on the observed cache key", req)
	}
}

func TestVerdictsKeepLatestPerCandidate(t *testing.T) {
	p := newProber(t, baseOptions())
	if _, err := p.Classify(impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", Stored: true}, impl.Observation{CandidateID: "c1", AuthOnly: true, Status: 200, Body: "owner=alice", CacheStatus: impl.CacheHit}); err != nil {
		t.Fatalf("first Classify failed: %v", err)
	}
	if _, err := p.Classify(impl.Observation{CandidateID: "c1", AuthOnly: false, Status: 200, Body: "team=blue", Stored: true}, impl.Observation{CandidateID: "c1", AuthOnly: false, Status: 200, Body: "team=blue", CacheStatus: impl.CacheHit}); err != nil {
		t.Fatalf("second Classify failed: %v", err)
	}
	verdicts := p.Verdicts()
	if len(verdicts) != 1 {
		t.Fatalf("Verdicts returned %d entries, want the latest one only", len(verdicts))
	}
	if verdicts[0].Kind != impl.KindPublic {
		t.Fatalf("latest verdict kind = %q, want %q", verdicts[0].Kind, impl.KindPublic)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	p := newProber(t, baseOptions())
	addReportResource(t, p)
	fetcher := &fakeFetcher{
		primeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheMiss, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge", Written: true},
		probeResp: impl.FetchResponse{Status: 200, CacheStatus: impl.CacheHit, Body: "owner=alice", CacheKey: "edge:/reports/q3.css", Layer: "edge"},
	}
	if err := p.SetFetcher(fetcher); err != nil {
		t.Fatalf("SetFetcher failed: %v", err)
	}
	cands := generate(t, p, "report")
	prime, err := p.Prime(cands[0])
	if err != nil {
		t.Fatalf("Prime failed: %v", err)
	}
	probe, err := p.Probe(cands[0])
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if _, err := p.Classify(prime, probe); err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newProber(t, baseOptions())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	verdicts := restored.Verdicts()
	if len(verdicts) != 1 {
		t.Fatalf("restored verdicts = %d, want 1", len(verdicts))
	}
	if verdicts[0].Kind != impl.KindDeception {
		t.Fatalf("restored verdict kind = %q, want %q", verdicts[0].Kind, impl.KindDeception)
	}
}
