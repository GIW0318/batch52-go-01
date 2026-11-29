package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-sre2-05"
)

func newReconciler(t *testing.T) *impl.ConfigDriftReconciler {
	t.Helper()
	return impl.NewConfigDriftReconciler()
}

func setDesired(t *testing.T, r *impl.ConfigDriftReconciler, kind, name string, spec impl.Spec) {
	t.Helper()
	if err := r.SetDesired(kind, name, spec); err != nil {
		t.Fatalf("SetDesired(%q, %q) failed: %v", kind, name, err)
	}
}

func reportObserved(t *testing.T, r *impl.ConfigDriftReconciler, kind, name string, spec impl.Spec, at int64) {
	t.Helper()
	if err := r.Report(kind, name, spec, at); err != nil {
		t.Fatalf("Report(%q, %q, at=%d) failed: %v", kind, name, at, err)
	}
}

func diffOf(t *testing.T, r *impl.ConfigDriftReconciler, kind, name string) []impl.Change {
	t.Helper()
	changes, err := r.Diff(kind, name)
	if err != nil {
		t.Fatalf("Diff(%q, %q) failed: %v", kind, name, err)
	}
	return changes
}

func planOf(t *testing.T, r *impl.ConfigDriftReconciler, kind, name string) impl.Plan {
	t.Helper()
	p, err := r.Plan(kind, name)
	if err != nil {
		t.Fatalf("Plan(%q, %q) failed: %v", kind, name, err)
	}
	return p
}

func fields(kv ...string) map[string]string {
	out := make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func TestSetDesiredValidationAndLimits(t *testing.T) {
	r := newReconciler(t)

	if err := r.SetDesired("", "web", impl.Spec{Fields: fields("a", "1")}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank kind error = %v, want ErrInvalidResource", err)
	}
	if err := r.SetDesired("Deployment", "  ", impl.Spec{Fields: fields("a", "1")}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank name error = %v, want ErrInvalidResource", err)
	}
	if err := r.SetDesired("Deployment", "web", impl.Spec{Fields: fields("", "1")}); !errors.Is(err, impl.ErrInvalidSpec) {
		t.Fatalf("empty field key error = %v, want ErrInvalidSpec", err)
	}
	dup := map[string]string{" Timeout ": "1", "timeout": "2"}
	if err := r.SetDesired("Deployment", "web", impl.Spec{Fields: dup}); !errors.Is(err, impl.ErrInvalidSpec) {
		t.Fatalf("duplicate normalized key error = %v, want ErrInvalidSpec", err)
	}

	wide := make(map[string]string, impl.MaxFields+1)
	for i := 0; i <= impl.MaxFields; i++ {
		wide[fmt.Sprintf("f%02d", i)] = "v"
	}
	if err := r.SetDesired("Deployment", "web", impl.Spec{Fields: wide}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("field overflow error = %v, want ErrLimitExceeded", err)
	}

	for i := 0; i < impl.MaxResources; i++ {
		setDesired(t, r, "Deployment", fmt.Sprintf("r%03d", i), impl.Spec{Fields: fields("a", "1")})
	}
	if err := r.SetDesired("Deployment", "overflow", impl.Spec{Fields: fields("a", "1")}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("resource overflow error = %v, want ErrLimitExceeded", err)
	}
}

func TestReportValidation(t *testing.T) {
	r := newReconciler(t)

	if err := r.Report("Deployment", "ghost", impl.Spec{}, 1); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("unknown resource error = %v, want ErrUnknownResource", err)
	}
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "2")})
	if err := r.Report("Deployment", "web", impl.Spec{Fields: fields(" ", "1")}, 1); !errors.Is(err, impl.ErrInvalidSpec) {
		t.Fatalf("empty observed key error = %v, want ErrInvalidSpec", err)
	}
	wide := make(map[string]string, impl.MaxFields+1)
	for i := 0; i <= impl.MaxFields; i++ {
		wide[fmt.Sprintf("f%02d", i)] = "v"
	}
	if err := r.Report("Deployment", "web", impl.Spec{Fields: wide}, 1); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("observed field overflow error = %v, want ErrLimitExceeded", err)
	}
}

func TestDiffNormalizesValues(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields(
		" Timeout ", "2s",
		"Mode", "True",
		"retries", " 3 ",
		"window", "1m",
	)})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields(
		"timeout", "2000ms",
		"mode", "true",
		"retries", "3",
		"window", "60000ms",
	)}, 1)

	if changes := diffOf(t, r, "Deployment", "web"); len(changes) != 0 {
		t.Fatalf("drift after normalization = %+v, want none", changes)
	}
}

func TestDiffAppliesDefaults(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{
		Fields:   fields("replicas", "3"),
		Defaults: fields("region", "us-east"),
	})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")}, 1)
	if changes := diffOf(t, r, "Deployment", "web"); len(changes) != 0 {
		t.Fatalf("drift with defaulted field = %+v, want none", changes)
	}

	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3", "region", "us-west")}, 2)
	changes := diffOf(t, r, "Deployment", "web")
	if len(changes) != 1 {
		t.Fatalf("drift = %+v, want one change", changes)
	}
	got := changes[0]
	if got.Path != "region" || got.Desired != "us-east" || got.Observed != "us-west" {
		t.Fatalf("change = %+v, want region us-east -> us-west", got)
	}
}

func TestDiffReportsChangesSorted(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("z", "1", "a", "1", "m", "1")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("z", "2", "a", "2", "m", "2")}, 1)

	changes := diffOf(t, r, "Deployment", "web")
	if len(changes) != 3 {
		t.Fatalf("drift count = %d, want 3", len(changes))
	}
	wantPaths := []string{"a", "m", "z"}
	for i, want := range wantPaths {
		if changes[i].Path != want {
			t.Fatalf("change %d path = %q, want %q", i, changes[i].Path, want)
		}
		if changes[i].Desired != "1" || changes[i].Observed != "2" {
			t.Fatalf("change %d = %+v, want desired 1 observed 2", i, changes[i])
		}
		if changes[i].Class != impl.ClassMutable {
			t.Fatalf("change %d class = %q, want %q", i, changes[i].Class, impl.ClassMutable)
		}
	}
}

func TestDiffClassifiesFields(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{
		Fields:    fields("db.password", "old", "image.digest", "sha1", "replicas", "2"),
		Immutable: []string{"image.digest"},
	})
	reportObserved(t, r, "Deployment", "web", impl.Spec{
		Fields: fields("db.password", "new", "image.digest", "sha2", "replicas", "3"),
	}, 1)

	changes := diffOf(t, r, "Deployment", "web")
	if len(changes) != 3 {
		t.Fatalf("drift count = %d, want 3", len(changes))
	}
	classes := map[string]string{
		"db.password":  impl.ClassSensitive,
		"image.digest": impl.ClassImmutable,
		"replicas":     impl.ClassMutable,
	}
	for _, c := range changes {
		want, ok := classes[c.Path]
		if !ok {
			t.Fatalf("unexpected change path %q", c.Path)
		}
		if c.Class != want {
			t.Fatalf("class for %q = %q, want %q", c.Path, c.Class, want)
		}
	}
}

func TestPlanEmptyAndGeneration(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")}, 1)

	empty := planOf(t, r, "Deployment", "web")
	if empty.ID != "" || len(empty.Changes) != 0 {
		t.Fatalf("plan without drift = %+v, want empty", empty)
	}
	if empty.Generation != 1 {
		t.Fatalf("generation = %d, want 1", empty.Generation)
	}

	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "4")})
	p := planOf(t, r, "Deployment", "web")
	if p.Generation != 2 {
		t.Fatalf("generation after second desired = %d, want 2", p.Generation)
	}
	if p.ID == "" || len(p.Changes) != 1 {
		t.Fatalf("plan after desired change = %+v, want one change with an id", p)
	}
}

func TestApplyConverges(t *testing.T) {
	r := newReconciler(t)
	if err := r.SetMode(impl.ModeAuto); err != nil {
		t.Fatalf("SetMode(auto) failed: %v", err)
	}
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "5", "extra", "keep")}, 1)

	p := planOf(t, r, "Deployment", "web")
	if p.ID == "" || len(p.Changes) != 1 {
		t.Fatalf("plan = %+v, want one change with an id", p)
	}
	res, err := r.Apply(p.ID)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if res.PlanID != p.ID || res.Generation != 1 {
		t.Fatalf("result = %+v, want plan %q generation 1", res, p.ID)
	}
	if len(res.Applied) != 1 || res.Applied[0].Path != "replicas" {
		t.Fatalf("applied = %+v, want one replicas change", res.Applied)
	}
	if changes := diffOf(t, r, "Deployment", "web"); len(changes) != 0 {
		t.Fatalf("drift after apply = %+v, want none", changes)
	}
	if again := planOf(t, r, "Deployment", "web"); again.ID != "" {
		t.Fatalf("plan after convergence = %+v, want empty", again)
	}
}

func TestApplyRejectsReportMode(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "5")}, 1)

	p := planOf(t, r, "Deployment", "web")
	if p.ID == "" {
		t.Fatalf("plan in report mode must still be built")
	}
	if _, err := r.Apply(p.ID); !errors.Is(err, impl.ErrReportMode) {
		t.Fatalf("apply in report mode error = %v, want ErrReportMode", err)
	}
	if changes := diffOf(t, r, "Deployment", "web"); len(changes) != 1 {
		t.Fatalf("report mode changed observed state: %+v", changes)
	}
}

func TestApplyUnknownPlan(t *testing.T) {
	r := newReconciler(t)
	if _, err := r.Apply("missing"); !errors.Is(err, impl.ErrUnknownPlan) {
		t.Fatalf("unknown plan error = %v, want ErrUnknownPlan", err)
	}
	if _, err := r.Apply(""); !errors.Is(err, impl.ErrUnknownPlan) {
		t.Fatalf("empty plan error = %v, want ErrUnknownPlan", err)
	}
}

func TestIgnoreValidation(t *testing.T) {
	r := newReconciler(t)
	if err := r.Ignore("Deployment", "ghost", "spec.x"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("unknown resource error = %v, want ErrUnknownResource", err)
	}
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})
	if err := r.Ignore("Deployment", "web", "  "); !errors.Is(err, impl.ErrInvalidIgnore) {
		t.Fatalf("blank path error = %v, want ErrInvalidIgnore", err)
	}

	if err := r.Ignore("Deployment", "web", "a"); err != nil {
		t.Fatalf("first ignore failed: %v", err)
	}
	if err := r.Ignore("Deployment", "web", "a"); err != nil {
		t.Fatalf("repeated ignore must be idempotent, got %v", err)
	}
	for i := 0; i < impl.MaxIgnorePaths-1; i++ {
		if err := r.Ignore("Deployment", "web", fmt.Sprintf("p%02d", i)); err != nil {
			t.Fatalf("ignore %d failed: %v", i, err)
		}
	}
	if err := r.Ignore("Deployment", "web", "overflow"); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("ignore overflow error = %v, want ErrLimitExceeded", err)
	}
}

func TestModeValidation(t *testing.T) {
	r := newReconciler(t)
	if err := r.SetMode("bogus"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("bogus mode error = %v, want ErrInvalidMode", err)
	}
	if err := r.SetMode(""); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("blank mode error = %v, want ErrInvalidMode", err)
	}
	if err := r.SetMode(impl.ModeReport); err != nil {
		t.Fatalf("report mode rejected: %v", err)
	}
	if err := r.SetMode(impl.ModeAuto); err != nil {
		t.Fatalf("auto mode rejected: %v", err)
	}
}

func TestAckValidation(t *testing.T) {
	r := newReconciler(t)
	if err := r.Ack("Deployment", "ghost", 1); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("unknown resource error = %v, want ErrUnknownResource", err)
	}
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})

	if err := r.Ack("Deployment", "web", 0); !errors.Is(err, impl.ErrInvalidGeneration) {
		t.Fatalf("zero generation error = %v, want ErrInvalidGeneration", err)
	}
	if err := r.Ack("Deployment", "web", 99); !errors.Is(err, impl.ErrInvalidGeneration) {
		t.Fatalf("future generation error = %v, want ErrInvalidGeneration", err)
	}
	if err := r.Ack("Deployment", "web", 1); err != nil {
		t.Fatalf("Ack(current) failed: %v", err)
	}
	if err := r.Ack("Deployment", "web", 1); err != nil {
		t.Fatalf("repeated Ack(current) failed: %v", err)
	}
}

func TestHistoryRecordsDrift(t *testing.T) {
	r := newReconciler(t)
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "1")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "2")}, 10)
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")}, 20)

	hs, err := r.History("Deployment", "web")
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(hs) != 2 {
		t.Fatalf("history length = %d, want 2", len(hs))
	}
	if hs[0].At != 10 || hs[1].At != 20 {
		t.Fatalf("history times = [%d %d], want [10 20]", hs[0].At, hs[1].At)
	}
	if hs[0].Generation != 1 || len(hs[0].Changes) != 1 || hs[0].Changes[0].Path != "replicas" {
		t.Fatalf("first drift = %+v, want generation 1 with replicas change", hs[0])
	}

	capped := newReconciler(t)
	setDesired(t, capped, "Deployment", "web", impl.Spec{Fields: fields("replicas", "fixed")})
	for i := 1; i <= impl.MaxHistory+2; i++ {
		reportObserved(t, capped, "Deployment", "web", impl.Spec{Fields: fields("replicas", fmt.Sprintf("v%d", i))}, int64(i))
	}
	hs, err = capped.History("Deployment", "web")
	if err != nil {
		t.Fatalf("History after cap failed: %v", err)
	}
	if len(hs) != impl.MaxHistory {
		t.Fatalf("capped history length = %d, want %d", len(hs), impl.MaxHistory)
	}
	if hs[0].At != int64(3) || hs[len(hs)-1].At != int64(impl.MaxHistory+2) {
		t.Fatalf("capped history range = [%d %d], want [3 %d]", hs[0].At, hs[len(hs)-1].At, impl.MaxHistory+2)
	}
}

func TestSnapshotRestoreKeepsDrift(t *testing.T) {
	r := newReconciler(t)
	if err := r.SetMode(impl.ModeAuto); err != nil {
		t.Fatalf("SetMode(auto) failed: %v", err)
	}
	setDesired(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "3")})
	reportObserved(t, r, "Deployment", "web", impl.Spec{Fields: fields("replicas", "5")}, 7)

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newReconciler(t)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	hs, err := restored.History("Deployment", "web")
	if err != nil {
		t.Fatalf("History after restore failed: %v", err)
	}
	if len(hs) != 1 || hs[0].At != 7 {
		t.Fatalf("restored history = %+v, want one drift at 7", hs)
	}
	changes := diffOf(t, restored, "Deployment", "web")
	if len(changes) != 1 || changes[0].Path != "replicas" {
		t.Fatalf("drift after restore = %+v, want replicas", changes)
	}

	p := planOf(t, restored, "Deployment", "web")
	if _, err := restored.Apply(p.ID); err != nil {
		t.Fatalf("Apply after restore failed: %v", err)
	}
	if changes := diffOf(t, restored, "Deployment", "web"); len(changes) != 0 {
		t.Fatalf("drift after restored apply = %+v, want none", changes)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage payload error = %v, want ErrBadSnapshot", err)
	}
}
