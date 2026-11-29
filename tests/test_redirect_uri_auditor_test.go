package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln-01"
)

func TestRegisterRejectsBlankClient(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	if err := a.Register("  ", []string{"https://app.example/cb"}); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("blank client error = %v, want ErrInvalidClient", err)
	}
	if err := a.Register("client-a", nil); !errors.Is(err, impl.ErrEmptyRegistry) {
		t.Fatalf("empty registry error = %v, want ErrEmptyRegistry", err)
	}
}

func TestRegisterDedupesIdenticalURIs(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	err := a.Register("client-a", []string{
		"https://app.example/cb",
		"https://app.example/cb",
		"HTTPS://APP.EXAMPLE:443/cb",
	})
	if err != nil {
		t.Fatalf("Register with duplicate addresses failed: %v", err)
	}
	findings, err := a.Report("client-a")
	if err != nil {
		t.Fatalf("Report(client-a) failed: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("Report entries = %d, want 1 after dedupe", len(findings))
	}
}

func TestParseNormalizesSchemeHostAndDefaultPort(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	u, err := a.Parse("HTTPS://App.Example/CB?state=1")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if u.Scheme != "https" || u.Host != "app.example" || u.Port != 443 {
		t.Fatalf("normalized authority = %s://%s:%d, want https://app.example:443", u.Scheme, u.Host, u.Port)
	}
	if u.Path != "/CB" {
		t.Fatalf("path = %q, want /CB with case preserved", u.Path)
	}
	if u.Query != "state=1" {
		t.Fatalf("query = %q, want state=1", u.Query)
	}
}

func TestParseRejectsUnsupportedSchemeAndRelativeURI(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	if _, err := a.Parse("ftp://app.example/cb"); !errors.Is(err, impl.ErrInvalidURI) {
		t.Fatalf("ftp scheme error = %v, want ErrInvalidURI", err)
	}
	if _, err := a.Parse("/cb"); !errors.Is(err, impl.ErrInvalidURI) {
		t.Fatalf("relative uri error = %v, want ErrInvalidURI", err)
	}
}

func TestCompareAcceptsExactAndDefaultPort(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	exact, err := a.Compare("https://app.example/cb", "https://app.example/cb")
	if err != nil {
		t.Fatalf("Compare exact failed: %v", err)
	}
	if !exact.Equal || exact.Code != impl.CodeExact {
		t.Fatalf("exact match = %+v, want equal with CodeExact", exact)
	}

	port, err := a.Compare("https://app.example/cb", "https://app.example:443/cb")
	if err != nil {
		t.Fatalf("Compare default port failed: %v", err)
	}
	if !port.Equal || port.Code != impl.CodeDefaultPort {
		t.Fatalf("default port match = %+v, want equal with CodeDefaultPort", port)
	}
}

func TestComparePathIsSegmentWise(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	prefix, err := a.Compare("https://app.example/cb", "https://app.example/cbx")
	if err != nil {
		t.Fatalf("Compare prefix failed: %v", err)
	}
	if prefix.Equal || prefix.Code != impl.CodePathMismatch {
		t.Fatalf("prefix containment = %+v, want mismatch with CodePathMismatch", prefix)
	}

	extra, err := a.Compare("https://app.example/cb", "https://app.example/cb/extra")
	if err != nil {
		t.Fatalf("Compare extra segment failed: %v", err)
	}
	if extra.Equal || extra.Code != impl.CodePathMismatch {
		t.Fatalf("extra segment = %+v, want mismatch with CodePathMismatch", extra)
	}
}

func TestCompareRejectsWildcardPattern(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	if _, err := a.Compare("https://app.example/*", "https://app.example/cb"); !errors.Is(err, impl.ErrWildcardURI) {
		t.Fatalf("wildcard compare error = %v, want ErrWildcardURI", err)
	}
	if err := a.Register("client-a", []string{"https://app.example/cb/*"}); !errors.Is(err, impl.ErrWildcardURI) {
		t.Fatalf("wildcard register error = %v, want ErrWildcardURI", err)
	}
}

func TestAssessRejectsUnknownClient(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	_, err := a.Assess("client-missing", "https://app.example/cb")
	if !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("unknown client error = %v, want ErrInvalidClient", err)
	}
}

func TestAssessUnregisteredURIIsHighRisk(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	if err := a.Register("client-a", []string{"https://app.example/cb"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	unknown, err := a.Assess("client-a", "https://other.example/cb")
	if err != nil {
		t.Fatalf("Assess unregistered failed: %v", err)
	}
	if unknown.Risk != impl.RiskHigh || unknown.Code != impl.CodeUnregistered {
		t.Fatalf("unregistered finding = %+v, want high risk with CodeUnregistered", unknown)
	}

	known, err := a.Assess("client-a", "https://app.example/cb")
	if err != nil {
		t.Fatalf("Assess registered failed: %v", err)
	}
	if known.Risk != impl.RiskLow || known.Code != impl.CodeRegistered {
		t.Fatalf("registered finding = %+v, want low risk with CodeRegistered", known)
	}
}

func TestChainUnknownLandingIsHighRisk(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	if err := a.Register("client-a", []string{"https://app.example/cb"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	v, err := a.Chain("https://app.example/cb", []impl.Hop{
		{From: "https://app.example/cb", To: "https://app.example/step2"},
		{From: "https://app.example/step2", To: "https://evil.example/done"},
	})
	if err != nil {
		t.Fatalf("Chain failed: %v", err)
	}
	if v.Risk != impl.RiskHigh || v.Code != impl.CodeUnknownLanding {
		t.Fatalf("chain verdict = %+v, want high risk with CodeUnknownLanding", v)
	}
	if v.Landing != "https://evil.example/done" {
		t.Fatalf("landing = %q, want https://evil.example/done", v.Landing)
	}
	if v.Hops != 2 {
		t.Fatalf("hops = %d, want 2", v.Hops)
	}
}

func TestChainRespectsHopLimit(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	if err := a.Register("client-a", []string{"https://app.example/cb"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := a.SetPolicy("", impl.Rule{MaxChainHops: 2}); err != nil {
		t.Fatalf("SetPolicy default failed: %v", err)
	}

	ok := []impl.Hop{
		{From: "https://app.example/cb", To: "https://app.example/a"},
		{From: "https://app.example/a", To: "https://app.example/b"},
	}
	v, err := a.Chain("https://app.example/cb", ok)
	if err != nil {
		t.Fatalf("Chain within limit failed: %v", err)
	}
	if v.Hops != 2 || v.Risk != impl.RiskLow || v.Code != impl.CodeChainOK {
		t.Fatalf("chain within limit = %+v, want low risk with CodeChainOK", v)
	}

	tooMany := append(ok, impl.Hop{From: "https://app.example/b", To: "https://app.example/c"})
	if _, err := a.Chain("https://app.example/cb", tooMany); !errors.Is(err, impl.ErrHopLimit) {
		t.Fatalf("chain over hop limit error = %v, want ErrHopLimit", err)
	}
}

func TestSetPolicyRejectsInvalidRule(t *testing.T) {
	a := impl.NewRedirectUriAuditor()

	if err := a.SetPolicy("t1", impl.Rule{Tenant: "t1", MaxChainHops: 0}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("zero hop rule error = %v, want ErrInvalidRule", err)
	}
	if err := a.SetPolicy("t1", impl.Rule{Tenant: "t1", MaxChainHops: 99}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("oversized hop rule error = %v, want ErrInvalidRule", err)
	}
	if err := a.SetPolicy("t1", impl.Rule{Tenant: "t2", MaxChainHops: 4}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("foreign tenant rule error = %v, want ErrInvalidRule", err)
	}
	if err := a.SetPolicy("t1", impl.Rule{Tenant: "t1", MaxChainHops: 4, AllowHTTP: true}); err != nil {
		t.Fatalf("SetPolicy valid failed: %v", err)
	}
	r, err := a.Policy("t1")
	if err != nil {
		t.Fatalf("Policy(t1) failed: %v", err)
	}
	if r.MaxChainHops != 4 || !r.AllowHTTP {
		t.Fatalf("Policy(t1) = %+v, want MaxChainHops 4 with AllowHTTP", r)
	}
	if _, err := a.Policy("t9"); !errors.Is(err, impl.ErrUnknownPolicy) {
		t.Fatalf("Policy(t9) error = %v, want ErrUnknownPolicy", err)
	}
}

func TestReportSortsByRiskThenURI(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	err := a.Register("client-a", []string{
		"https://app.example/z",
		"http://app.example/cb",
		"https://app.example/cb",
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	findings, err := a.Report("client-a")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("Report entries = %d, want 3", len(findings))
	}
	if findings[0].URI != "http://app.example/cb" || findings[0].Risk != impl.RiskMedium {
		t.Fatalf("first finding = %+v, want insecure http address first", findings[0])
	}
	if findings[1].URI != "https://app.example/cb" || findings[2].URI != "https://app.example/z" {
		t.Fatalf("low risk order = %q then %q, want lexicographic order", findings[1].URI, findings[2].URI)
	}
}

func TestSnapshotRestoreKeepsRegistryAndPolicy(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	if err := a.Register("client-a", []string{"https://app.example/cb"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := a.SetPolicy("t1", impl.Rule{Tenant: "t1", MaxChainHops: 4, AllowHTTP: true}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	b := impl.NewRedirectUriAuditor()
	if err := b.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	f, err := b.Assess("client-a", "https://app.example/cb")
	if err != nil {
		t.Fatalf("Assess after Restore failed: %v", err)
	}
	if f.Code != impl.CodeRegistered {
		t.Fatalf("restored finding code = %q, want %q", f.Code, impl.CodeRegistered)
	}
	r, err := b.Policy("t1")
	if err != nil {
		t.Fatalf("Policy after Restore failed: %v", err)
	}
	if r.MaxChainHops != 4 || !r.AllowHTTP {
		t.Fatalf("restored policy = %+v, want MaxChainHops 4 with AllowHTTP", r)
	}
	if err := b.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentAssessAndRegisterStayConsistent(t *testing.T) {
	a := impl.NewRedirectUriAuditor()
	if err := a.Register("client-a", []string{"https://app.example/cb"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.Assess("client-a", "https://app.example/cb"); err != nil {
				errs <- err
			}
			if _, err := a.Report("client-a"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.Register("client-b", []string{"https://b.example/cb"}); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)

	if n := len(errs); n != 0 {
		t.Fatalf("concurrent calls returned %d errors", n)
	}
	rep, err := a.Report("client-b")
	if err != nil {
		t.Fatalf("Report(client-b) failed: %v", err)
	}
	if len(rep) != 1 {
		t.Fatalf("Report(client-b) entries = %d, want 1", len(rep))
	}
}
