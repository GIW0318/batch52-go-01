package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln-04"
)

func discoverer(t *testing.T) *impl.ShadowApiDiscoverer {
	t.Helper()
	return impl.NewShadowApiDiscoverer(impl.Config{WindowSeconds: 100, DormantWindows: 2})
}

func TestIngestRejectsMissingTenant(t *testing.T) {
	d := discoverer(t)

	if err := d.Ingest(impl.Record{Method: "GET", Path: "/api/users/1"}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidRecord", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "", Path: "/api/users/1"}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank method error = %v, want ErrInvalidRecord", err)
	}
}

func TestIngestRejectsBlankPath(t *testing.T) {
	d := discoverer(t)

	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "  "}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank path error = %v, want ErrInvalidRecord", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/ok/1"}); err != nil {
		t.Fatalf("Ingest valid record failed: %v", err)
	}
}

func TestNormalizeReplacesNumericSegment(t *testing.T) {
	d := discoverer(t)

	tmpl, err := d.Normalize("/api/users/12345/profile")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if tmpl.Text != "/api/users/{id}/profile" {
		t.Fatalf("template = %q, want /api/users/{id}/profile", tmpl.Text)
	}
	if tmpl.Placeholders != 1 {
		t.Fatalf("placeholders = %d, want 1", tmpl.Placeholders)
	}
	want := []string{"api", "users", "{id}", "profile"}
	if len(tmpl.Segments) != len(want) {
		t.Fatalf("segments = %v, want %v", tmpl.Segments, want)
	}
	for i, seg := range want {
		if tmpl.Segments[i] != seg {
			t.Fatalf("segment[%d] = %q, want %q", i, tmpl.Segments[i], seg)
		}
	}
}

func TestNormalizeReplacesUUID(t *testing.T) {
	d := discoverer(t)

	tmpl, err := d.Normalize("/api/sessions/3f2504e0-4f89-11d3-9a0c-0305e82c3301/detail")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if tmpl.Text != "/api/sessions/{uuid}/detail" || tmpl.Placeholders != 1 {
		t.Fatalf("template = %+v, want one uuid placeholder", tmpl)
	}
}

func TestNormalizeReplacesLongHex(t *testing.T) {
	d := discoverer(t)

	tmpl, err := d.Normalize("/blobs/deadbeefdeadbeef0123")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if tmpl.Text != "/blobs/{hex}" || tmpl.Placeholders != 1 {
		t.Fatalf("template = %+v, want one hex placeholder", tmpl)
	}
}

func TestNormalizeKeepsVersionSegment(t *testing.T) {
	d := discoverer(t)

	tmpl, err := d.Normalize("/v2/orders/42")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if tmpl.Text != "/v2/orders/{id}" || tmpl.Placeholders != 1 {
		t.Fatalf("template = %+v, want /v2/orders/{id}", tmpl)
	}
	if len(tmpl.Segments) == 0 || tmpl.Segments[0] != "v2" {
		t.Fatalf("segments = %v, want the version segment preserved", tmpl.Segments)
	}
}

func TestNormalizeIsIdempotent(t *testing.T) {
	d := discoverer(t)

	first, err := d.Normalize("/api/users/12345/profile")
	if err != nil {
		t.Fatalf("first Normalize failed: %v", err)
	}
	second, err := d.Normalize(first.Text)
	if err != nil {
		t.Fatalf("second Normalize failed: %v", err)
	}
	if second.Text != first.Text || second.Placeholders != first.Placeholders {
		t.Fatalf("second normalize = %+v, want %+v", second, first)
	}
}

func TestClusterAggregatesTemplateHits(t *testing.T) {
	d := discoverer(t)
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/users/1", At: 1000}); err != nil {
		t.Fatalf("Ingest /users/1 failed: %v", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/users/2", At: 1001}); err != nil {
		t.Fatalf("Ingest /users/2 failed: %v", err)
	}

	tmpl, err := d.Normalize("/users/1")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	ep, err := d.Cluster(tmpl)
	if err != nil {
		t.Fatalf("Cluster failed: %v", err)
	}
	if ep.Template != "/users/{id}" || ep.Hits != 2 {
		t.Fatalf("endpoint = %+v, want /users/{id} with 2 hits", ep)
	}
	sum, err := d.Report("t1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if sum.Endpoints != 1 {
		t.Fatalf("Endpoints = %d, want 1 after clustering two literals", sum.Endpoints)
	}
}

func TestEndpointIdentityIncludesMethod(t *testing.T) {
	d := discoverer(t)
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/users/1", At: 1000}); err != nil {
		t.Fatalf("Ingest GET failed: %v", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "POST", Path: "/users/1", At: 1001}); err != nil {
		t.Fatalf("Ingest POST failed: %v", err)
	}

	sum, err := d.Report("t1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if sum.Endpoints != 2 {
		t.Fatalf("Endpoints = %d, want 2 for GET and POST on one template", sum.Endpoints)
	}
}

func TestRegisterRejectsDuplicateSpec(t *testing.T) {
	d := discoverer(t)
	specs := []impl.Spec{{Tenant: "t1", Method: "GET", Path: "/api/known"}}

	if err := d.Register(specs); err != nil {
		t.Fatalf("first Register failed: %v", err)
	}
	if err := d.Register(specs); !errors.Is(err, impl.ErrDuplicateSpec) {
		t.Fatalf("duplicate register error = %v, want ErrDuplicateSpec", err)
	}
}

func TestRegisterRejectsUnknownMethod(t *testing.T) {
	d := discoverer(t)

	err := d.Register([]impl.Spec{{Tenant: "t1", Method: "FETCH", Path: "/api/known"}})
	if !errors.Is(err, impl.ErrInvalidMethod) {
		t.Fatalf("unknown method error = %v, want ErrInvalidMethod", err)
	}
}

func TestCompareFindsUnregisteredEndpoint(t *testing.T) {
	d := discoverer(t)
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/shadow/9", At: 1000}); err != nil {
		t.Fatalf("Ingest shadow failed: %v", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/api/known", At: 5000}); err != nil {
		t.Fatalf("Ingest known failed: %v", err)
	}
	if err := d.Register([]impl.Spec{{Tenant: "t1", Method: "GET", Path: "/api/known"}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	deltas, err := d.Compare("t1")
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if len(deltas) != 1 {
		t.Fatalf("deltas = %+v, want exactly one unregistered endpoint", deltas)
	}
	if deltas[0].Kind != impl.DeltaUnregistered || deltas[0].Endpoint != "GET /shadow/{id}" {
		t.Fatalf("delta = %+v, want unregistered GET /shadow/{id}", deltas[0])
	}
}

func TestClassifyMarksUnregisteredAsShadow(t *testing.T) {
	d := discoverer(t)
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/shadow/9", At: 1000}); err != nil {
		t.Fatalf("Ingest shadow failed: %v", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/api/known", At: 5000}); err != nil {
		t.Fatalf("Ingest known failed: %v", err)
	}
	if err := d.Register([]impl.Spec{{Tenant: "t1", Method: "GET", Path: "/api/known"}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	state, err := d.Classify("GET /shadow/{id}")
	if err != nil {
		t.Fatalf("Classify shadow failed: %v", err)
	}
	if state != impl.StateShadow {
		t.Fatalf("shadow state = %q, want %q", state, impl.StateShadow)
	}
	state, err = d.Classify("GET /api/known")
	if err != nil {
		t.Fatalf("Classify known failed: %v", err)
	}
	if state != impl.StateRegistered {
		t.Fatalf("known state = %q, want %q", state, impl.StateRegistered)
	}
}

func TestSnapshotRestoreKeepsEndpoints(t *testing.T) {
	cfg := impl.Config{WindowSeconds: 100, DormantWindows: 2}
	d := impl.NewShadowApiDiscoverer(cfg)
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/shadow/9", At: 1000}); err != nil {
		t.Fatalf("Ingest shadow failed: %v", err)
	}
	if err := d.Ingest(impl.Record{Tenant: "t1", Method: "GET", Path: "/api/known", At: 5000}); err != nil {
		t.Fatalf("Ingest known failed: %v", err)
	}
	if err := d.Register([]impl.Spec{{Tenant: "t1", Method: "GET", Path: "/api/known"}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	before, err := d.Compare("t1")
	if err != nil {
		t.Fatalf("Compare before snapshot failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewShadowApiDiscoverer(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Compare("t1")
	if err != nil {
		t.Fatalf("Compare after Restore failed: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("restored deltas = %d, want %d", len(after), len(before))
	}
	sum, err := restored.Report("t1")
	if err != nil {
		t.Fatalf("Report after Restore failed: %v", err)
	}
	if sum.Endpoints != 2 {
		t.Fatalf("restored Endpoints = %d, want 2", sum.Endpoints)
	}
	if err := restored.Restore([]byte("bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentIngestCountsExactly(t *testing.T) {
	d := discoverer(t)

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				rec := impl.Record{Tenant: "t1", Method: "GET", Path: "/hot/7", At: int64(g*4 + i)}
				if err := d.Ingest(rec); err != nil {
					errs <- fmt.Errorf("ingest worker %d: %w", g, err)
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	if n := len(errs); n != 0 {
		t.Fatalf("concurrent Ingest returned %d errors", n)
	}

	tmpl, err := d.Normalize("/hot/7")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	ep, err := d.Cluster(tmpl)
	if err != nil {
		t.Fatalf("Cluster failed: %v", err)
	}
	if ep.Hits != 32 {
		t.Fatalf("hits = %d, want 32", ep.Hits)
	}
	sum, err := d.Report("t1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if sum.Endpoints != 1 {
		t.Fatalf("Endpoints = %d, want 1", sum.Endpoints)
	}
}
