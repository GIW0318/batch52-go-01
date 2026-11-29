package task

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	impl "gsb/batch52-go-game-other-01"
)

func modManifest(id, version string, deps ...impl.Dependency) impl.Manifest {
	return impl.Manifest{ID: id, Version: version, Deps: deps}
}

func modDep(id, min, max string, optional bool) impl.Dependency {
	return impl.Dependency{ID: id, Min: min, Max: max, Optional: optional}
}

func newModValidator(max int) *impl.ModManifestValidator {
	return impl.NewModManifestValidator(impl.ValidatorConfig{MaxManifests: max, MaxDepsPerMod: 8})
}

func TestAddManifestRejectsSecondVersionOfSameID(t *testing.T) {
	v := newModValidator(8)

	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("first AddManifest(core@1.0.0) error = %v", err)
	}
	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("idempotent AddManifest(core@1.0.0) error = %v", err)
	}
	if err := v.AddManifest(modManifest("core", "1.1.0")); !errors.Is(err, impl.ErrDuplicateID) {
		t.Fatalf("AddManifest(core@1.1.0) error = %v, want ErrDuplicateID", err)
	}
	if got := v.ManifestCount(); got != 1 {
		t.Fatalf("ManifestCount() = %d, want 1", got)
	}
}

func TestAddManifestEnforcesManifestLimit(t *testing.T) {
	v := newModValidator(2)

	if err := v.AddManifest(modManifest("alpha", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(alpha) error = %v", err)
	}
	if err := v.AddManifest(modManifest("bravo", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(bravo) error = %v", err)
	}
	if err := v.AddManifest(modManifest("charlie", "1.0.0")); !errors.Is(err, impl.ErrTooManyManifests) {
		t.Fatalf("third AddManifest error = %v, want ErrTooManyManifests", err)
	}
	if got := v.ManifestCount(); got != 2 {
		t.Fatalf("ManifestCount() = %d, want 2 after rejected manifest", got)
	}
}

func TestAddManifestEnforcesDependencyLimit(t *testing.T) {
	v := impl.NewModManifestValidator(impl.ValidatorConfig{MaxManifests: 8, MaxDepsPerMod: 2})
	heavy := modManifest("ui", "1.0.0",
		modDep("a", "", "", false),
		modDep("b", "", "", false),
		modDep("c", "", "", false),
	)

	if err := v.AddManifest(heavy); !errors.Is(err, impl.ErrTooManyDeps) {
		t.Fatalf("AddManifest with 3 deps error = %v, want ErrTooManyDeps", err)
	}
	if got := v.ManifestCount(); got != 0 {
		t.Fatalf("ManifestCount() = %d, want 0 after rejected manifest", got)
	}
}

func TestAddManifestRejectsMalformedVersion(t *testing.T) {
	v := newModValidator(8)
	cases := []struct{ id, version string }{
		{"alpha", "1.2"},
		{"bravo", "1.2.3.4"},
		{"charlie", "v1.2.3"},
		{"delta", ""},
		{"echo", "1..3"},
	}
	for _, tc := range cases {
		if err := v.AddManifest(modManifest(tc.id, tc.version)); !errors.Is(err, impl.ErrInvalidVersion) {
			t.Fatalf("AddManifest(%s@%q) error = %v, want ErrInvalidVersion", tc.id, tc.version, err)
		}
	}
}

func TestCompareVersionsUsesNumericSegmentsAndPrerelease(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.10.0", "1.9.9", 1},
		{"0.9.9", "1.0.0", -1},
		{"2.0.0", "2.0.0-beta", 1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-beta.2", "1.0.0-beta.10", -1},
	}
	for _, tc := range cases {
		if got := impl.CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestResolveRejectsUnknownRequiredDependency(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "1.0.0", "", false))); err != nil {
		t.Fatalf("AddManifest(ui) error = %v", err)
	}

	if _, err := v.Resolve(); !errors.Is(err, impl.ErrUnsatisfiedDependency) {
		t.Fatalf("Resolve with missing core error = %v, want ErrUnsatisfiedDependency", err)
	}
}

func TestResolveTreatsRangeUpperBoundAsExclusive(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("core", "1.5.0")); err != nil {
		t.Fatalf("AddManifest(core) error = %v", err)
	}
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "1.2.0", "1.5.0", false))); err != nil {
		t.Fatalf("AddManifest(ui) error = %v", err)
	}

	if _, err := v.Resolve(); !errors.Is(err, impl.ErrUnsatisfiedDependency) {
		t.Fatalf("Resolve with exclusive upper bound error = %v, want ErrUnsatisfiedDependency", err)
	}
	if err := v.RemoveManifest("ui"); err != nil {
		t.Fatalf("RemoveManifest(ui) error = %v", err)
	}
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "1.2.0", "1.5.1", false))); err != nil {
		t.Fatalf("AddManifest(ui widened) error = %v", err)
	}
	order, err := v.Order()
	if err != nil {
		t.Fatalf("Order with widened range error = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"core", "ui"}) {
		t.Fatalf("Order = %v, want [core ui]", order)
	}
}

func TestResolveRejectsConflictDeclaredByOneSide(t *testing.T) {
	v := newModValidator(8)
	render := modManifest("render", "1.0.0")
	render.Conflicts = []string{"audio"}
	if err := v.AddManifest(render); err != nil {
		t.Fatalf("AddManifest(render) error = %v", err)
	}
	if err := v.AddManifest(modManifest("audio", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(audio) error = %v", err)
	}

	if _, err := v.Resolve(); !errors.Is(err, impl.ErrManifestConflict) {
		t.Fatalf("Resolve with conflict error = %v, want ErrManifestConflict", err)
	}
	conflicts := v.Conflicts()
	if len(conflicts) != 1 {
		t.Fatalf("Conflicts() = %v, want exactly one pair", conflicts)
	}
	if conflicts[0].A != "audio" || conflicts[0].B != "render" {
		t.Fatalf("Conflicts()[0] = %+v, want audio/render in lexical order", conflicts[0])
	}
}

func TestOrderReportsEveryCycleMember(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("alpha", "1.0.0", modDep("bravo", "", "", false))); err != nil {
		t.Fatalf("AddManifest(alpha) error = %v", err)
	}
	if err := v.AddManifest(modManifest("bravo", "1.0.0", modDep("charlie", "", "", false))); err != nil {
		t.Fatalf("AddManifest(bravo) error = %v", err)
	}
	if err := v.AddManifest(modManifest("charlie", "1.0.0", modDep("alpha", "", "", false))); err != nil {
		t.Fatalf("AddManifest(charlie) error = %v", err)
	}

	_, err := v.Order()
	var cycle *impl.CycleError
	if !errors.As(err, &cycle) {
		t.Fatalf("Order on cycle error = %v, want *CycleError", err)
	}
	if !reflect.DeepEqual(cycle.Members, []string{"alpha", "bravo", "charlie"}) {
		t.Fatalf("CycleError.Members = %v, want sorted cycle members", cycle.Members)
	}
}

func TestOrderIsLexicographicWithinOneLayer(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(core) error = %v", err)
	}
	if err := v.AddManifest(modManifest("beta", "1.0.0", modDep("core", "", "", false))); err != nil {
		t.Fatalf("AddManifest(beta) error = %v", err)
	}
	if err := v.AddManifest(modManifest("alpha", "1.0.0", modDep("core", "", "", false))); err != nil {
		t.Fatalf("AddManifest(alpha) error = %v", err)
	}

	first, err := v.Order()
	if err != nil {
		t.Fatalf("first Order error = %v", err)
	}
	if !reflect.DeepEqual(first, []string{"core", "alpha", "beta"}) {
		t.Fatalf("first Order = %v, want [core alpha beta]", first)
	}
	second, err := v.Order()
	if err != nil {
		t.Fatalf("second Order error = %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Order is not repeatable: %v then %v", first, second)
	}
}

func TestDisableCascadesOnlyToDependents(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(core) error = %v", err)
	}
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "", "", false))); err != nil {
		t.Fatalf("AddManifest(ui) error = %v", err)
	}
	if err := v.AddManifest(modManifest("audio", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(audio) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve before disable error = %v", err)
	}
	if err := v.SetEnabled("core", false); err != nil {
		t.Fatalf("SetEnabled(core, false) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve after disable error = %v", err)
	}

	if got := v.EnableSet(); !reflect.DeepEqual(got, []string{"audio"}) {
		t.Fatalf("EnableSet after disable = %v, want [audio]", got)
	}
	explain := v.Explain("ui")
	if !strings.Contains(explain, "core") {
		t.Fatalf("Explain(ui) = %q, want the disabled dependency id", explain)
	}
}

func TestSnapshotRestoreReResolvesManifestSet(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(core) error = %v", err)
	}
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "", "", false))); err != nil {
		t.Fatalf("AddManifest(ui) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve before snapshot error = %v", err)
	}
	if err := v.SetEnabled("core", false); err != nil {
		t.Fatalf("SetEnabled(core, false) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve with core disabled error = %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	if err := v.SetEnabled("core", true); err != nil {
		t.Fatalf("SetEnabled(core, true) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve with core enabled error = %v", err)
	}
	if err := v.Restore(data); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if got := v.ManifestCount(); got != 2 {
		t.Fatalf("ManifestCount after Restore = %d, want 2", got)
	}
	order, err := v.Order()
	if err != nil {
		t.Fatalf("Order after Restore error = %v", err)
	}
	if len(order) != 0 {
		t.Fatalf("Order after Restore = %v, want empty because the snapshot kept core disabled", order)
	}
	if got := v.EnableSet(); len(got) != 0 {
		t.Fatalf("EnableSet after Restore = %v, want empty", got)
	}
}

func TestRemoveManifestBreaksDependents(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("core", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(core) error = %v", err)
	}
	if err := v.AddManifest(modManifest("ui", "1.0.0", modDep("core", "", "", false))); err != nil {
		t.Fatalf("AddManifest(ui) error = %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve before removal error = %v", err)
	}
	if err := v.RemoveManifest("core"); err != nil {
		t.Fatalf("RemoveManifest(core) error = %v", err)
	}
	if got := v.ManifestCount(); got != 1 {
		t.Fatalf("ManifestCount after removal = %d, want 1", got)
	}
	if _, err := v.Resolve(); !errors.Is(err, impl.ErrUnsatisfiedDependency) {
		t.Fatalf("Resolve after removal error = %v, want ErrUnsatisfiedDependency", err)
	}
	if err := v.RemoveManifest("ghost"); !errors.Is(err, impl.ErrManifestNotFound) {
		t.Fatalf("RemoveManifest(ghost) error = %v, want ErrManifestNotFound", err)
	}
}

func TestReplacementDropsTargetFromEnabledSet(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("api", "1.0.0")); err != nil {
		t.Fatalf("AddManifest(api) error = %v", err)
	}
	compat := modManifest("api_compat", "1.0.0")
	compat.Replaces = []string{"api"}
	if err := v.AddManifest(compat); err != nil {
		t.Fatalf("AddManifest(api_compat) error = %v", err)
	}

	res, err := v.Resolve()
	if err != nil {
		t.Fatalf("Resolve with replacement error = %v", err)
	}
	if !reflect.DeepEqual(res.Enabled, []string{"api_compat"}) {
		t.Fatalf("Resolution.Enabled = %v, want [api_compat]", res.Enabled)
	}
	if !reflect.DeepEqual(res.Order, []string{"api_compat"}) {
		t.Fatalf("Resolution.Order = %v, want [api_compat]", res.Order)
	}
	if got := v.EnableSet(); !reflect.DeepEqual(got, []string{"api_compat"}) {
		t.Fatalf("EnableSet = %v, want [api_compat]", got)
	}
}

func TestSelfDependencyIsReportedAsCycle(t *testing.T) {
	v := newModValidator(8)
	if err := v.AddManifest(modManifest("loop", "1.0.0", modDep("loop", "1.0.0", "", false))); err != nil {
		t.Fatalf("AddManifest(loop) error = %v", err)
	}

	_, err := v.Order()
	var cycle *impl.CycleError
	if !errors.As(err, &cycle) {
		t.Fatalf("Order on self dependency error = %v, want *CycleError", err)
	}
	if !reflect.DeepEqual(cycle.Members, []string{"loop"}) {
		t.Fatalf("CycleError.Members = %v, want [loop]", cycle.Members)
	}
}
