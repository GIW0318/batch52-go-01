package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln2-02"
)

type fakeTransport struct {
	mu         sync.Mutex
	byIdentity map[string]func(impl.Request) (impl.Response, error)
	seen       []impl.Request
}

func (f *fakeTransport) Do(req impl.Request) (impl.Response, error) {
	f.mu.Lock()
	f.seen = append(f.seen, req)
	f.mu.Unlock()
	if handler, ok := f.byIdentity[req.Identity]; ok {
		return handler(req)
	}
	return impl.Response{Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}, nil
}

func newDiffer(t *testing.T, opts impl.Options) *impl.ObjectAuthzDiffer {
	t.Helper()
	d, err := impl.NewObjectAuthzDiffer(opts)
	if err != nil {
		t.Fatalf("NewObjectAuthzDiffer(%+v) failed: %v", opts, err)
	}
	return d
}

func registerTwoIdentities(t *testing.T, d *impl.ObjectAuthzDiffer) {
	t.Helper()
	if err := d.AddIdentity("owner", impl.Session{SessionID: "sess-owner", Credential: "cred-owner"}); err != nil {
		t.Fatalf("AddIdentity(owner) failed: %v", err)
	}
	if err := d.AddIdentity("reader", impl.Session{SessionID: "sess-reader", Credential: "cred-reader"}); err != nil {
		t.Fatalf("AddIdentity(reader) failed: %v", err)
	}
}

func TestNewDifferRejectsNonPositiveProbeLimit(t *testing.T) {
	if _, err := impl.NewObjectAuthzDiffer(impl.Options{MaxProbes: 0}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("MaxProbes=0 error = %v, want ErrInvalidOptions", err)
	}
	if _, err := impl.NewObjectAuthzDiffer(impl.Options{MaxProbes: -3}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("MaxProbes=-3 error = %v, want ErrInvalidOptions", err)
	}
}

func TestAddIdentityRejectsEmptySession(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	if err := d.AddIdentity("", impl.Session{SessionID: "s1"}); !errors.Is(err, impl.ErrInvalidIdentity) {
		t.Fatalf("empty identity error = %v, want ErrInvalidIdentity", err)
	}
	if err := d.AddIdentity("owner", impl.Session{}); !errors.Is(err, impl.ErrInvalidIdentity) {
		t.Fatalf("empty session error = %v, want ErrInvalidIdentity", err)
	}
}

func TestAddObjectRejectsEmptyPath(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	if err := d.AddObject(impl.Object{ID: "obj-1"}); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("empty path error = %v, want ErrInvalidObject", err)
	}
	if err := d.AddObject(impl.Object{Path: "/doc/1"}); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("empty object id error = %v, want ErrInvalidObject", err)
	}
}

func TestPlanRejectsUnknownIdentity(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 8, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	if err := d.AddObject(impl.Object{ID: "obj-1", Path: "/doc/1", Method: "GET", Owner: "owner"}); err != nil {
		t.Fatalf("AddObject failed: %v", err)
	}
	if _, err := d.Plan([]string{"owner", "ghost"}, []string{impl.ActionRead}); !errors.Is(err, impl.ErrUnknownIdentity) {
		t.Fatalf("Plan with ghost identity error = %v, want ErrUnknownIdentity", err)
	}
}

func TestPlanBuildsProbesInPriorityOrder(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 8, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	if err := d.AddObject(impl.Object{ID: "obj-low", Path: "/doc/low", Method: "GET", Owner: "owner", Priority: 5}); err != nil {
		t.Fatalf("AddObject(obj-low) failed: %v", err)
	}
	if err := d.AddObject(impl.Object{ID: "obj-high", Path: "/doc/high", Method: "GET", Owner: "owner", Priority: 10}); err != nil {
		t.Fatalf("AddObject(obj-high) failed: %v", err)
	}
	probes, err := d.Plan([]string{"owner", "reader"}, []string{impl.ActionRead})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(probes) != 4 {
		t.Fatalf("Plan returned %d probes, want 4", len(probes))
	}
	wantObjects := []string{"obj-high", "obj-high", "obj-low", "obj-low"}
	wantIdentities := []string{"owner", "reader", "owner", "reader"}
	for i := range probes {
		if probes[i].ObjectID != wantObjects[i] || probes[i].Identity != wantIdentities[i] {
			t.Fatalf("probe[%d] = %s/%s, want %s/%s", i, probes[i].ObjectID, probes[i].Identity, wantObjects[i], wantIdentities[i])
		}
		if probes[i].Region != "r1" {
			t.Fatalf("probe[%d] region = %q, want r1", i, probes[i].Region)
		}
	}
	if probes[0].Expected != impl.ExpectAllowed {
		t.Fatalf("owner probe expected = %q, want %q", probes[0].Expected, impl.ExpectAllowed)
	}
	if probes[1].Expected != impl.ExpectUnknown {
		t.Fatalf("reader probe expected = %q, want %q", probes[1].Expected, impl.ExpectUnknown)
	}
}

func TestPlanTruncatesAtProbeLimit(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 3, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	if err := d.AddObject(impl.Object{ID: "obj-a", Path: "/doc/a", Method: "GET", Owner: "owner", Priority: 9}); err != nil {
		t.Fatalf("AddObject(obj-a) failed: %v", err)
	}
	if err := d.AddObject(impl.Object{ID: "obj-b", Path: "/doc/b", Method: "GET", Owner: "owner", Priority: 5}); err != nil {
		t.Fatalf("AddObject(obj-b) failed: %v", err)
	}
	probes, err := d.Plan([]string{"owner", "reader"}, []string{impl.ActionRead})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(probes) != 3 {
		t.Fatalf("Plan returned %d probes, want the 3 probe cap", len(probes))
	}
	cov := d.Coverage()
	if cov.Planned != 4 || cov.Truncated != 1 {
		t.Fatalf("Coverage planned=%d truncated=%d, want 4 and 1", cov.Planned, cov.Truncated)
	}
	if len(cov.Uncovered) != 1 || cov.Uncovered[0] != "obj-b" {
		t.Fatalf("Coverage uncovered = %v, want [obj-b]", cov.Uncovered)
	}
}

func TestExecuteRequiresTransport(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	probes := []impl.Probe{{ObjectID: "obj-1", Identity: "owner", Action: impl.ActionRead, Region: "r1"}}
	if _, err := d.Execute(probes); !errors.Is(err, impl.ErrMissingTransport) {
		t.Fatalf("Execute without transport error = %v, want ErrMissingTransport", err)
	}
}

func TestExecuteIsolatesIdentityFailures(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	transport := &fakeTransport{byIdentity: map[string]func(impl.Request) (impl.Response, error){
		"owner": func(impl.Request) (impl.Response, error) {
			return impl.Response{Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}, nil
		},
		"reader": func(impl.Request) (impl.Response, error) {
			return impl.Response{}, errors.New("expired credential")
		},
	}}
	if err := d.SetTransport(transport); err != nil {
		t.Fatalf("SetTransport failed: %v", err)
	}
	probes := []impl.Probe{
		{ObjectID: "obj-1", Identity: "owner", Action: impl.ActionRead, Region: "r1"},
		{ObjectID: "obj-1", Identity: "reader", Action: impl.ActionRead, Region: "r1"},
	}
	records, err := d.Execute(probes)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("Execute returned %d records, want 2", len(records))
	}
	if records[0].Failed || records[0].Status != 200 {
		t.Fatalf("owner record = %+v, want a successful 200 record", records[0])
	}
	if !records[1].Failed || records[1].Detail == "" {
		t.Fatalf("reader record = %+v, want a failed record with detail", records[1])
	}
}

func TestSuppressRejectsUnknownKind(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	if err := d.Suppress(impl.NoiseRule{Field: "ServerAt", Kind: "wildcard"}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("unknown rule kind error = %v, want ErrInvalidRule", err)
	}
	if err := d.Suppress(impl.NoiseRule{Field: "", Kind: "dynamic"}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("empty rule field error = %v, want ErrInvalidRule", err)
	}
}

func TestExecuteDropsSuppressedDynamicFields(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	transport := &fakeTransport{byIdentity: map[string]func(impl.Request) (impl.Response, error){
		"owner": func(impl.Request) (impl.Response, error) {
			return impl.Response{
				Status:    200,
				Shape:     "doc",
				Fields:    map[string]string{"owner": "alice", "RequestID": "req-1", "ServerAt": "10:00:00"},
				Exists:    true,
				RequestID: "req-1",
				ServerAt:  "10:00:00",
			}, nil
		},
	}}
	if err := d.SetTransport(transport); err != nil {
		t.Fatalf("SetTransport failed: %v", err)
	}
	if err := d.Suppress(impl.NoiseRule{Field: "RequestID", Kind: "dynamic"}); err != nil {
		t.Fatalf("Suppress(RequestID) failed: %v", err)
	}
	if err := d.Suppress(impl.NoiseRule{Field: "ServerAt", Kind: "dynamic"}); err != nil {
		t.Fatalf("Suppress(ServerAt) failed: %v", err)
	}
	records, err := d.Execute([]impl.Probe{{ObjectID: "obj-1", Identity: "owner", Action: impl.ActionRead, Region: "r1"}})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("Execute returned %d records, want 1", len(records))
	}
	if len(records[0].Fields) != 1 || records[0].Fields["owner"] != "alice" {
		t.Fatalf("normalized fields = %v, want only owner=alice", records[0].Fields)
	}
}

func TestCompareIdenticalResponses(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	baseline := impl.Record{ObjectID: "obj-1", Identity: "owner", Action: impl.ActionRead, Region: "r1", Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}
	probe := impl.Record{ObjectID: "obj-1", Identity: "reader", Action: impl.ActionRead, Region: "r1", Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}
	cmp, err := d.Compare(baseline, probe)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if cmp.Kind != impl.CompareIdentical {
		t.Fatalf("Compare kind = %q, want %q", cmp.Kind, impl.CompareIdentical)
	}
	if len(cmp.FieldOnly) != 0 {
		t.Fatalf("FieldOnly = %v, want empty", cmp.FieldOnly)
	}
}

func TestCompareDetectsFieldLeak(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	baseline := impl.Record{ObjectID: "obj-1", Identity: "owner", Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}
	probe := impl.Record{ObjectID: "obj-1", Identity: "reader", Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice", "salary": "9000"}, Exists: true}
	cmp, err := d.Compare(baseline, probe)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if cmp.Kind != impl.CompareFieldLeak {
		t.Fatalf("Compare kind = %q, want %q", cmp.Kind, impl.CompareFieldLeak)
	}
	if len(cmp.FieldOnly) != 1 || cmp.FieldOnly[0] != "salary" {
		t.Fatalf("FieldOnly = %v, want [salary]", cmp.FieldOnly)
	}
}

func TestCompareDetectsStatusDifference(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	baseline := impl.Record{ObjectID: "obj-1", Identity: "owner", Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}
	probe := impl.Record{ObjectID: "obj-1", Identity: "reader", Status: 403, Shape: "denied", Fields: map[string]string{}, Exists: true}
	cmp, err := d.Compare(baseline, probe)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if cmp.Kind != impl.CompareStatusDiff {
		t.Fatalf("Compare kind = %q, want %q", cmp.Kind, impl.CompareStatusDiff)
	}
}

func TestClassifyFlagsFieldLeakAsExposed(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	cmp := impl.Comparison{
		Kind:      impl.CompareFieldLeak,
		ObjectID:  "obj-1",
		Identity:  "reader",
		Region:    "r1",
		FieldOnly: []string{"salary"},
	}
	concl, err := d.Classify(cmp)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if concl.Verdict != impl.VerdictExposed {
		t.Fatalf("verdict = %q, want %q", concl.Verdict, impl.VerdictExposed)
	}
	if concl.Reason == "" || len(concl.Evidence) == 0 {
		t.Fatalf("conclusion %+v must carry a reason and evidence", concl)
	}
	if concl.ObjectID != "obj-1" || concl.Identity != "reader" {
		t.Fatalf("conclusion target = %s/%s, want obj-1/reader", concl.ObjectID, concl.Identity)
	}
}

func TestSnapshotRestoreKeepsConclusions(t *testing.T) {
	d := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	registerTwoIdentities(t, d)
	transport := &fakeTransport{byIdentity: map[string]func(impl.Request) (impl.Response, error){
		"owner": func(impl.Request) (impl.Response, error) {
			return impl.Response{Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice"}, Exists: true}, nil
		},
		"reader": func(impl.Request) (impl.Response, error) {
			return impl.Response{Status: 200, Shape: "doc", Fields: map[string]string{"owner": "alice", "salary": "9000"}, Exists: true}, nil
		},
	}}
	if err := d.SetTransport(transport); err != nil {
		t.Fatalf("SetTransport failed: %v", err)
	}
	probes := []impl.Probe{
		{ObjectID: "obj-1", Identity: "owner", Action: impl.ActionRead, Region: "r1"},
		{ObjectID: "obj-1", Identity: "reader", Action: impl.ActionRead, Region: "r1"},
	}
	records, err := d.Execute(probes)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	cmp, err := d.Compare(records[0], records[1])
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if _, err := d.Classify(cmp); err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDiffer(t, impl.Options{MaxProbes: 4, DefaultRegion: "r1"})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	conclusions := restored.Conclusions()
	if len(conclusions) != 1 {
		t.Fatalf("Conclusions after restore = %d entries, want 1", len(conclusions))
	}
	if conclusions[0].Verdict != impl.VerdictExposed {
		t.Fatalf("restored verdict = %q, want %q", conclusions[0].Verdict, impl.VerdictExposed)
	}
}
