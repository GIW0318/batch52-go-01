package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-game-render-01"
)

func plannerFixture(t *testing.T, maxPasses, maxResources int) *impl.PassBarrierPlanner {
	t.Helper()
	p, err := impl.NewPassBarrierPlanner(maxPasses, maxResources)
	if err != nil {
		t.Fatalf("NewPassBarrierPlanner(%d, %d) failed: %v", maxPasses, maxResources, err)
	}
	return p
}

func mustResource(t *testing.T, p *impl.PassBarrierPlanner, desc impl.ResourceDesc) {
	t.Helper()
	if err := p.DeclareResource(desc); err != nil {
		t.Fatalf("DeclareResource(%q) failed: %v", desc.Name, err)
	}
}

func mustPass(t *testing.T, p *impl.PassBarrierPlanner, desc impl.PassDesc) {
	t.Helper()
	if err := p.AddPass(desc); err != nil {
		t.Fatalf("AddPass(%q) failed: %v", desc.Name, err)
	}
}

func TestNewRejectsNonPositiveLimits(t *testing.T) {
	if _, err := impl.NewPassBarrierPlanner(0, 4); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("maxPasses 0 error = %v, want ErrInvalidLimit", err)
	}
	if _, err := impl.NewPassBarrierPlanner(4, -1); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("maxResources -1 error = %v, want ErrInvalidLimit", err)
	}
}

func TestAddPassRejectsDuplicateAndOverBudget(t *testing.T) {
	p := plannerFixture(t, 2, 4)
	mustPass(t, p, impl.PassDesc{Name: "gbuffer", Queue: impl.QueueGraphics})

	err := p.AddPass(impl.PassDesc{Name: "gbuffer", Queue: impl.QueueCompute})
	if !errors.Is(err, impl.ErrDuplicatePass) {
		t.Fatalf("duplicate pass error = %v, want ErrDuplicatePass", err)
	}

	mustPass(t, p, impl.PassDesc{Name: "resolve", Queue: impl.QueueCompute})

	err = p.AddPass(impl.PassDesc{Name: "post", Queue: impl.QueueGraphics})
	if !errors.Is(err, impl.ErrTooManyPasses) {
		t.Fatalf("third pass error = %v, want ErrTooManyPasses", err)
	}
}

func TestDeclareResourceRejectsBlankDuplicateAndOverBudget(t *testing.T) {
	p := plannerFixture(t, 4, 2)

	if err := p.DeclareResource(impl.ResourceDesc{Name: "  "}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank resource error = %v, want ErrInvalidResource", err)
	}

	mustResource(t, p, impl.ResourceDesc{Name: "albedo", Size: 1024})

	if err := p.DeclareResource(impl.ResourceDesc{Name: "albedo", Size: 2048}); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("duplicate resource error = %v, want ErrDuplicateResource", err)
	}

	mustResource(t, p, impl.ResourceDesc{Name: "normal", Size: 1024})

	if err := p.DeclareResource(impl.ResourceDesc{Name: "depth", Size: 1024}); !errors.Is(err, impl.ErrTooManyResources) {
		t.Fatalf("third resource error = %v, want ErrTooManyResources", err)
	}
}

func TestCompileRejectsUndeclaredResource(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustPass(t, p, impl.PassDesc{
		Name:  "lighting",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "missing", State: impl.StateShaderRead},
		},
	})

	if _, err := p.Compile(1); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Compile with undeclared resource error = %v, want ErrUnknownResource", err)
	}
}

func TestFirstUseEmitsLayoutBarrierFromUndefined(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "albedo", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "gbuffer",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "albedo", State: impl.StateColorAttachment, Write: true},
		},
	})

	plan, err := p.Compile(1)
	if err != nil {
		t.Fatalf("Compile(1) failed: %v", err)
	}
	if len(plan.Barriers) != 1 {
		t.Fatalf("barrier count = %d, want 1", len(plan.Barriers))
	}
	got := plan.Barriers[0]
	if got.Kind != impl.BarrierLayout {
		t.Fatalf("barrier kind = %v, want layout", got.Kind)
	}
	if got.From != impl.StateUndefined || got.To != impl.StateColorAttachment {
		t.Fatalf("layout transition = %v -> %v, want undefined -> color-attachment", got.From, got.To)
	}
	if got.Pass != "gbuffer" || got.Frame != 1 {
		t.Fatalf("barrier pass/frame = %q/%d, want gbuffer/1", got.Pass, got.Frame)
	}
}

func TestBarrierOrderIsLayoutThenVisibilityThenOwnership(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "albedo", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "gbuffer",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "albedo", State: impl.StateColorAttachment, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "resolve",
		Queue: impl.QueueCompute,
		Accesses: []impl.Access{
			{Resource: "albedo", State: impl.StateShaderRead},
		},
	})

	plan, err := p.Compile(2)
	if err != nil {
		t.Fatalf("Compile(2) failed: %v", err)
	}
	if len(plan.Barriers) != 4 {
		t.Fatalf("total barrier count = %d, want 4", len(plan.Barriers))
	}
	got := p.BarriersFor("resolve")
	if len(got) != 3 {
		t.Fatalf("resolve barrier count = %d, want 3", len(got))
	}
	want := []impl.BarrierKind{impl.BarrierLayout, impl.BarrierVisibility, impl.BarrierOwnership}
	for i, kind := range want {
		if got[i].Kind != kind {
			t.Fatalf("resolve barrier[%d] kind = %v, want %v", i, got[i].Kind, kind)
		}
	}
	if got[0].From != impl.StateColorAttachment || got[0].To != impl.StateShaderRead {
		t.Fatalf("layout barrier = %v -> %v, want color-attachment -> shader-read", got[0].From, got[0].To)
	}
	if got[1].From != impl.StateColorAttachment || got[1].To != impl.StateShaderRead {
		t.Fatalf("visibility barrier = %v -> %v, want color-attachment -> shader-read", got[1].From, got[1].To)
	}
	if got[2].FromQueue != impl.QueueGraphics || got[2].ToQueue != impl.QueueCompute {
		t.Fatalf("ownership barrier = %v -> %v, want graphics -> compute", got[2].FromQueue, got[2].ToQueue)
	}
}

func TestWriteThenReadSameStateEmitsOnlyVisibility(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "shadow", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "cast",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "shadow", State: impl.StateShaderRead, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "sample",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "shadow", State: impl.StateShaderRead},
		},
	})

	if _, err := p.Compile(3); err != nil {
		t.Fatalf("Compile(3) failed: %v", err)
	}
	got := p.BarriersFor("sample")
	if len(got) != 1 {
		t.Fatalf("sample barrier count = %d, want 1", len(got))
	}
	if got[0].Kind != impl.BarrierVisibility {
		t.Fatalf("sample barrier kind = %v, want visibility", got[0].Kind)
	}
	if got[0].From != impl.StateShaderRead || got[0].To != impl.StateShaderRead {
		t.Fatalf("visibility transition = %v -> %v, want shader-read -> shader-read", got[0].From, got[0].To)
	}
}

func TestQueueHandoffEmitsOwnershipBarrier(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "probe", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "trace",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "probe", State: impl.StateShaderRead, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "filter",
		Queue: impl.QueueCompute,
		Accesses: []impl.Access{
			{Resource: "probe", State: impl.StateShaderRead, Write: true},
		},
	})

	if _, err := p.Compile(4); err != nil {
		t.Fatalf("Compile(4) failed: %v", err)
	}
	got := p.BarriersFor("filter")
	if len(got) != 1 {
		t.Fatalf("filter barrier count = %d, want 1", len(got))
	}
	if got[0].Kind != impl.BarrierOwnership {
		t.Fatalf("filter barrier kind = %v, want ownership", got[0].Kind)
	}
	if got[0].FromQueue != impl.QueueGraphics || got[0].ToQueue != impl.QueueCompute {
		t.Fatalf("ownership queue = %v -> %v, want graphics -> compute", got[0].FromQueue, got[0].ToQueue)
	}
}

func TestDuplicateAccessesInOnePassCollapse(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "depth", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "probe",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "depth", State: impl.StateShaderRead},
			{Resource: "depth", State: impl.StateShaderRead},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "lighting",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "depth", State: impl.StateShaderRead},
		},
	})

	plan, err := p.Compile(5)
	if err != nil {
		t.Fatalf("Compile(5) failed: %v", err)
	}
	if len(plan.Barriers) != 1 {
		t.Fatalf("barrier count = %d, want 1", len(plan.Barriers))
	}
	if stats := p.Stats(); stats.MergedTransitions != 1 {
		t.Fatalf("merged transitions = %d, want 1", stats.MergedTransitions)
	}
	if extra := p.BarriersFor("lighting"); len(extra) != 0 {
		t.Fatalf("lighting barrier count = %d, want 0", len(extra))
	}
}

func TestConflictingAccessStatesInOnePassRejected(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "albedo", Size: 1024})

	err := p.AddPass(impl.PassDesc{
		Name:  "bad",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "albedo", State: impl.StateShaderRead},
			{Resource: "albedo", State: impl.StateCopySource},
		},
	})
	if !errors.Is(err, impl.ErrConflictingAccess) {
		t.Fatalf("conflicting access error = %v, want ErrConflictingAccess", err)
	}
}

func TestCullWriteOnlyPassDropsItsResources(t *testing.T) {
	p := plannerFixture(t, 4, 6)
	mustResource(t, p, impl.ResourceDesc{Name: "scratch", Size: 1024})
	mustResource(t, p, impl.ResourceDesc{Name: "target", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "clear",
		Queue: impl.QueueTransfer,
		Accesses: []impl.Access{
			{Resource: "scratch", State: impl.StateCopyDest, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "resolve",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "target", State: impl.StateShaderRead},
		},
	})

	if culled := p.CullRedundant(); culled != 1 {
		t.Fatalf("culled passes = %d, want 1", culled)
	}
	plan, err := p.Compile(6)
	if err != nil {
		t.Fatalf("Compile(6) failed: %v", err)
	}
	if len(plan.Passes) != 1 || plan.Passes[0] != "resolve" {
		t.Fatalf("plan passes = %v, want [resolve]", plan.Passes)
	}
	if len(plan.Resources) != 1 || plan.Resources[0] != "target" {
		t.Fatalf("plan resources = %v, want [target]", plan.Resources)
	}
	stats := p.Stats()
	if stats.CulledPasses != 1 || stats.Resources != 1 || stats.Passes != 1 {
		t.Fatalf("stats culled/resources/passes = %d/%d/%d, want 1/1/1", stats.CulledPasses, stats.Resources, stats.Passes)
	}
}

func TestBarriersForCulledPassIsEmpty(t *testing.T) {
	p := plannerFixture(t, 4, 6)
	mustResource(t, p, impl.ResourceDesc{Name: "scratch", Size: 1024})
	mustResource(t, p, impl.ResourceDesc{Name: "target", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "clear",
		Queue: impl.QueueTransfer,
		Accesses: []impl.Access{
			{Resource: "scratch", State: impl.StateCopyDest, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "resolve",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "target", State: impl.StateShaderRead},
		},
	})

	if culled := p.CullRedundant(); culled != 1 {
		t.Fatalf("culled passes = %d, want 1", culled)
	}
	if _, err := p.Compile(7); err != nil {
		t.Fatalf("Compile(7) failed: %v", err)
	}
	if got := p.BarriersFor("clear"); len(got) != 0 {
		t.Fatalf("culled pass barrier count = %d, want 0", len(got))
	}
}

func TestAliasGroupEmitsAliasBarrierBeforeLayout(t *testing.T) {
	p := plannerFixture(t, 4, 6)
	mustResource(t, p, impl.ResourceDesc{Name: "shadowMap", Size: 1024})
	mustResource(t, p, impl.ResourceDesc{Name: "lightBuffer", Size: 1024})
	if err := p.EnableAliasing("post", []string{"shadowMap", "lightBuffer"}); err != nil {
		t.Fatalf("EnableAliasing failed: %v", err)
	}
	mustPass(t, p, impl.PassDesc{
		Name:  "shadow",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "shadowMap", State: impl.StateColorAttachment, Write: true},
		},
	})
	mustPass(t, p, impl.PassDesc{
		Name:  "lighting",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "lightBuffer", State: impl.StateShaderRead},
		},
	})

	plan, err := p.Compile(8)
	if err != nil {
		t.Fatalf("Compile(8) failed: %v", err)
	}
	if stats := p.Stats(); stats.AliasGroups != 1 {
		t.Fatalf("alias groups = %d, want 1", stats.AliasGroups)
	}
	got := p.BarriersFor("lighting")
	if len(got) != 2 {
		t.Fatalf("lighting barrier count = %d, want 2", len(got))
	}
	if got[0].Kind != impl.BarrierAlias {
		t.Fatalf("first lighting barrier kind = %v, want alias", got[0].Kind)
	}
	if got[0].From != impl.StateColorAttachment || got[0].To != impl.StateShaderRead {
		t.Fatalf("alias transition = %v -> %v, want color-attachment -> shader-read", got[0].From, got[0].To)
	}
	if got[1].Kind != impl.BarrierLayout {
		t.Fatalf("second lighting barrier kind = %v, want layout", got[1].Kind)
	}
	if len(plan.Barriers) != 3 {
		t.Fatalf("total barrier count = %d, want 3", len(plan.Barriers))
	}
}

func TestAliasGroupRejectsMismatchedSizeAndDoubleMembership(t *testing.T) {
	p := plannerFixture(t, 4, 8)
	mustResource(t, p, impl.ResourceDesc{Name: "small", Size: 256})
	mustResource(t, p, impl.ResourceDesc{Name: "large", Size: 512})
	mustResource(t, p, impl.ResourceDesc{Name: "other", Size: 256})

	if err := p.EnableAliasing("bad", []string{"small", "large"}); !errors.Is(err, impl.ErrAliasMismatch) {
		t.Fatalf("mismatched alias size error = %v, want ErrAliasMismatch", err)
	}
	if err := p.EnableAliasing("first", []string{"small", "other"}); err != nil {
		t.Fatalf("EnableAliasing(first) failed: %v", err)
	}
	mustResource(t, p, impl.ResourceDesc{Name: "third", Size: 256})
	if err := p.EnableAliasing("second", []string{"other", "third"}); !errors.Is(err, impl.ErrAliasConflict) {
		t.Fatalf("double membership error = %v, want ErrAliasConflict", err)
	}
}

func TestCompileRejectsFrameRegressionAndSnapshotRoundTrips(t *testing.T) {
	p := plannerFixture(t, 4, 4)
	mustResource(t, p, impl.ResourceDesc{Name: "albedo", Size: 1024})
	mustPass(t, p, impl.PassDesc{
		Name:  "gbuffer",
		Queue: impl.QueueGraphics,
		Accesses: []impl.Access{
			{Resource: "albedo", State: impl.StateColorAttachment, Write: true},
		},
	})

	plan, err := p.Compile(5)
	if err != nil {
		t.Fatalf("Compile(5) failed: %v", err)
	}
	if plan.Frame != 5 {
		t.Fatalf("plan frame = %d, want 5", plan.Frame)
	}

	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	q := plannerFixture(t, 4, 4)
	if err := q.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored := q.Plan()
	if restored == nil || restored.Frame != 5 {
		t.Fatalf("restored plan = %+v, want frame 5", restored)
	}
	if len(restored.Barriers) != 1 {
		t.Fatalf("restored barrier count = %d, want 1", len(restored.Barriers))
	}

	if _, err := q.Compile(4); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("Compile(4) after frame 5 error = %v, want ErrFrameRegression", err)
	}
	if err := q.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
}
