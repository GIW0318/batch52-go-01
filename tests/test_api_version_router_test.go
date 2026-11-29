package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch52-go-app-server2-02"
)

func routerFixture(t *testing.T) *impl.ApiVersionRouter {
	t.Helper()
	r := impl.NewApiVersionRouter()
	r.SetNow(1000)
	versions := []impl.Version{
		{Major: 1, Minor: 0, Routes: []string{"orders.get", "orders.list"}},
		{Major: 1, Minor: 1, Routes: []string{"orders.get", "orders.list", "orders.cancel"}},
		{Major: 2, Minor: 0, Routes: []string{"orders.get"}},
	}
	for _, v := range versions {
		if err := r.Register(v); err != nil {
			t.Fatalf("Register(%s) failed: %v", v.String(), err)
		}
	}
	if err := r.SetDefault("1.0"); err != nil {
		t.Fatalf("SetDefault(1.0) failed: %v", err)
	}
	return r
}

func TestRegisterRejectsInvalidVersion(t *testing.T) {
	r := impl.NewApiVersionRouter()
	r.SetNow(1000)

	if err := r.Register(impl.Version{Major: 0, Minor: 1, Routes: []string{"orders.get"}}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("zero major error = %v, want ErrInvalidVersion", err)
	}
	if err := r.Register(impl.Version{Major: 1, Minor: 0}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("route-less version error = %v, want ErrInvalidVersion", err)
	}
}

func TestRegisterRejectsDuplicateVersion(t *testing.T) {
	r := routerFixture(t)

	err := r.Register(impl.Version{Major: 1, Minor: 0, Routes: []string{"orders.get"}})
	if !errors.Is(err, impl.ErrDuplicateVersion) {
		t.Fatalf("duplicate version error = %v, want ErrDuplicateVersion", err)
	}
}

func TestRegisterEnforcesVersionLimit(t *testing.T) {
	r := impl.NewApiVersionRouter()
	r.SetNow(1000)
	if err := r.SetLimits(impl.Limits{MaxVersions: 1, MaxRoutesPerVersion: 4, MaxDeprecationWindow: 1000, MaxHintLength: 16}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if err := r.Register(impl.Version{Major: 1, Minor: 0, Routes: []string{"orders.get"}}); err != nil {
		t.Fatalf("first Register failed: %v", err)
	}

	err := r.Register(impl.Version{Major: 1, Minor: 1, Routes: []string{"orders.get"}})
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("second version error = %v, want ErrLimitExceeded", err)
	}
	if got := len(r.Supported()); got != 1 {
		t.Fatalf("supported versions = %d, want 1", got)
	}
}

func TestRegisterEnforcesRouteLimit(t *testing.T) {
	r := impl.NewApiVersionRouter()
	r.SetNow(1000)
	if err := r.SetLimits(impl.Limits{MaxVersions: 4, MaxRoutesPerVersion: 2, MaxDeprecationWindow: 1000, MaxHintLength: 16}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}

	err := r.Register(impl.Version{Major: 1, Minor: 0, Routes: []string{"orders.get", "orders.list", "orders.cancel"}})
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("oversized route table error = %v, want ErrLimitExceeded", err)
	}
	if got := len(r.Supported()); got != 0 {
		t.Fatalf("supported versions after rejection = %d, want 0", got)
	}
}

func TestResolveFromPathAndExplain(t *testing.T) {
	r := routerFixture(t)

	got, err := r.Resolve(impl.Request{Path: "/v1.1/orders"})
	if err != nil {
		t.Fatalf("Resolve(path) failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("resolved version = %d.%d, want 1.1", got.Major, got.Minor)
	}
	trace, err := r.Explain(impl.Request{Path: "/v1.1/orders"})
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if trace.Version != "1.1" || trace.Source != "path" {
		t.Fatalf("trace = %+v, want version 1.1 from path", trace)
	}
}

func TestResolveFromHeaderAndQuery(t *testing.T) {
	r := routerFixture(t)

	got, err := r.Resolve(impl.Request{Header: "1.1"})
	if err != nil {
		t.Fatalf("Resolve(header) failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("header version = %d.%d, want 1.1", got.Major, got.Minor)
	}
	trace, err := r.Explain(impl.Request{Header: "1.1"})
	if err != nil {
		t.Fatalf("Explain(header) failed: %v", err)
	}
	if trace.Source != "header" {
		t.Fatalf("header trace source = %q, want header", trace.Source)
	}

	got, err = r.Resolve(impl.Request{Query: "1.0"})
	if err != nil {
		t.Fatalf("Resolve(query) failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 0 {
		t.Fatalf("query version = %d.%d, want 1.0", got.Major, got.Minor)
	}
	trace, err = r.Explain(impl.Request{Query: "1.0"})
	if err != nil {
		t.Fatalf("Explain(query) failed: %v", err)
	}
	if trace.Source != "query" {
		t.Fatalf("query trace source = %q, want query", trace.Source)
	}
}

func TestResolveFromAcceptOnly(t *testing.T) {
	r := routerFixture(t)

	got, err := r.Resolve(impl.Request{Accept: "application/vnd.shop.v1.1+json"})
	if err != nil {
		t.Fatalf("Resolve(accept) failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("accept version = %d.%d, want 1.1", got.Major, got.Minor)
	}
	trace, err := r.Explain(impl.Request{Accept: "application/vnd.shop.v1.1+json"})
	if err != nil {
		t.Fatalf("Explain(accept) failed: %v", err)
	}
	if trace.Source != "accept" {
		t.Fatalf("accept trace source = %q, want accept", trace.Source)
	}
}

func TestExplicitPathOverridesAccept(t *testing.T) {
	r := routerFixture(t)

	got, err := r.Resolve(impl.Request{Path: "/v1.0/orders", Accept: "application/vnd.shop.v1.1+json"})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 0 {
		t.Fatalf("version = %d.%d, want 1.0 from path", got.Major, got.Minor)
	}
}

func TestResolveRejectsUnknownVersion(t *testing.T) {
	r := routerFixture(t)

	_, err := r.Resolve(impl.Request{Header: "9.9"})
	if !errors.Is(err, impl.ErrUnknownVersion) {
		t.Fatalf("unknown version error = %v, want ErrUnknownVersion", err)
	}
}

func TestDefaultVersionIsUsedAndValidated(t *testing.T) {
	r := routerFixture(t)

	got, err := r.Resolve(impl.Request{})
	if err != nil {
		t.Fatalf("Resolve without hints failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 0 {
		t.Fatalf("default version = %d.%d, want 1.0", got.Major, got.Minor)
	}
	trace, err := r.Explain(impl.Request{})
	if err != nil {
		t.Fatalf("Explain without hints failed: %v", err)
	}
	if trace.Source != "default" {
		t.Fatalf("default trace source = %q, want default", trace.Source)
	}

	if err := r.SetDefault("1.1"); err != nil {
		t.Fatalf("SetDefault(1.1) failed: %v", err)
	}
	if err := r.SetDefault("4.0"); !errors.Is(err, impl.ErrUnknownVersion) {
		t.Fatalf("unknown default error = %v, want ErrUnknownVersion", err)
	}
	got, err = r.Resolve(impl.Request{})
	if err != nil {
		t.Fatalf("Resolve after rejected default failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("kept default = %d.%d, want 1.1", got.Major, got.Minor)
	}
}

func TestSupportedReturnsAscendingVersions(t *testing.T) {
	r := impl.NewApiVersionRouter()
	r.SetNow(1000)
	for _, v := range []impl.Version{
		{Major: 2, Minor: 0, Routes: []string{"orders.get"}},
		{Major: 1, Minor: 1, Routes: []string{"orders.get"}},
		{Major: 1, Minor: 0, Routes: []string{"orders.get"}},
	} {
		if err := r.Register(v); err != nil {
			t.Fatalf("Register failed: %v", err)
		}
	}

	got := r.Supported()
	want := []string{"1.0", "1.1", "2.0"}
	if len(got) != len(want) {
		t.Fatalf("supported = %d versions, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("supported[%d] = %q, want %q", i, got[i].String(), want[i])
		}
	}
}

func TestRouteResolvesHandlerAndReportsMissingRoute(t *testing.T) {
	r := routerFixture(t)

	h, err := r.Route(impl.Request{Path: "/v1.1/orders", Route: "orders.cancel"})
	if err != nil {
		t.Fatalf("Route failed: %v", err)
	}
	if h.Version != "1.1" || h.Route != "orders.cancel" {
		t.Fatalf("handler = %+v, want version 1.1 route orders.cancel", h)
	}
	if _, err := r.Route(impl.Request{Path: "/v1.0/orders", Route: "refunds.issue"}); !errors.Is(err, impl.ErrRouteNotFound) {
		t.Fatalf("missing route error = %v, want ErrRouteNotFound", err)
	}
}

func TestDeprecateValidatesVersionAndHint(t *testing.T) {
	r := routerFixture(t)

	err := r.Deprecate("9.9", impl.Deprecation{Hint: "old client", Since: 900})
	if !errors.Is(err, impl.ErrUnknownVersion) {
		t.Fatalf("unknown deprecation target error = %v, want ErrUnknownVersion", err)
	}
	err = r.Deprecate("1.0", impl.Deprecation{Hint: strings.Repeat("x", 200), Since: 900})
	if !errors.Is(err, impl.ErrHintTooLong) {
		t.Fatalf("oversized hint error = %v, want ErrHintTooLong", err)
	}
}

func TestStateRoundTripKeepsVersionsAndDefault(t *testing.T) {
	r := routerFixture(t)
	if err := r.SetDefault("1.1"); err != nil {
		t.Fatalf("SetDefault(1.1) failed: %v", err)
	}
	data, err := r.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}

	restored := impl.NewApiVersionRouter()
	restored.SetNow(1000)
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	got, err := restored.Resolve(impl.Request{})
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("restored default = %d.%d, want 1.1", got.Major, got.Minor)
	}
	supported := restored.Supported()
	want := []string{"1.0", "1.1", "2.0"}
	if len(supported) != len(want) {
		t.Fatalf("restored versions = %d, want %d", len(supported), len(want))
	}
	for i := range want {
		if supported[i].String() != want[i] {
			t.Fatalf("restored supported[%d] = %q, want %q", i, supported[i].String(), want[i])
		}
	}

	if err := restored.ImportState([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	got, err = restored.Resolve(impl.Request{})
	if err != nil {
		t.Fatalf("Resolve after rejected snapshot failed: %v", err)
	}
	if got.Major != 1 || got.Minor != 1 {
		t.Fatalf("default after rejected snapshot = %d.%d, want 1.1", got.Major, got.Minor)
	}
}

func TestConcurrentResolveIsStable(t *testing.T) {
	r := routerFixture(t)

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	versionCh := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.Resolve(impl.Request{Path: "/v1.1/orders"})
			if err != nil {
				errCh <- err
				return
			}
			versionCh <- got.String()
		}()
	}
	wg.Wait()
	close(errCh)
	close(versionCh)
	for err := range errCh {
		t.Fatalf("concurrent Resolve failed: %v", err)
	}
	count := 0
	for v := range versionCh {
		count++
		if v != "1.1" {
			t.Fatalf("concurrent version = %q, want 1.1", v)
		}
	}
	if count != workers {
		t.Fatalf("concurrent results = %d, want %d", count, workers)
	}
}
