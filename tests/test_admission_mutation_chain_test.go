package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-cloud2-04"
)

type mutatorFunc struct {
	name string
	fn   func(obj impl.Object) (impl.Patch, error)
}

func (m mutatorFunc) Name() string {
	return m.name
}

func (m mutatorFunc) Mutate(obj impl.Object) (impl.Patch, error) {
	return m.fn(obj)
}

func newChain() *impl.AdmissionMutationChain {
	return impl.NewAdmissionMutationChain(impl.Config{
		MaxObjects:        10,
		MaxMutators:       8,
		MaxPatchFields:    16,
		MaxReinvokeRounds: 3,
	})
}

func mustAdd(t *testing.T, c *impl.AdmissionMutationChain, m impl.Mutator) {
	t.Helper()
	if err := c.AddMutator(m); err != nil {
		t.Fatalf("AddMutator(%s) failed: %v", m.Name(), err)
	}
}

func object(kind, name string) impl.Object {
	return impl.Object{APIVersion: "apps/v1", Kind: kind, Name: name}
}

func emptyPatch(impl.Object) (impl.Patch, error) {
	return impl.Patch{}, nil
}

func labelMutator(name, field, value string) mutatorFunc {
	return mutatorFunc{
		name: name,
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{field: value}}, nil
		},
	}
}

func TestAddMutatorValidatesRegistration(t *testing.T) {
	c := newChain()

	if err := c.AddMutator(nil); !errors.Is(err, impl.ErrNilMutator) {
		t.Fatalf("nil mutator error = %v, want ErrNilMutator", err)
	}
	if err := c.AddMutator(mutatorFunc{name: "  "}); !errors.Is(err, impl.ErrMutatorNameBlank) {
		t.Fatalf("blank mutator name error = %v, want ErrMutatorNameBlank", err)
	}
	first := labelMutator("labels", "tier", "web")
	if err := c.AddMutator(first); err != nil {
		t.Fatalf("first AddMutator failed: %v", err)
	}
	if err := c.AddMutator(first); !errors.Is(err, impl.ErrMutatorExists) {
		t.Fatalf("duplicate mutator error = %v, want ErrMutatorExists", err)
	}
}

func TestChainEnforcesMutatorObjectAndPatchLimits(t *testing.T) {
	mutatorLimit := impl.NewAdmissionMutationChain(impl.Config{
		MaxObjects: 4, MaxMutators: 2, MaxPatchFields: 8, MaxReinvokeRounds: 2,
	})
	for i := 0; i < 2; i++ {
		mustAdd(t, mutatorLimit, mutatorFunc{name: fmt.Sprintf("m%d", i), fn: emptyPatch})
	}
	if err := mutatorLimit.AddMutator(mutatorFunc{name: "m2", fn: emptyPatch}); !errors.Is(err, impl.ErrMutatorLimit) {
		t.Fatalf("mutator at cap+1 error = %v, want ErrMutatorLimit", err)
	}

	objectLimit := impl.NewAdmissionMutationChain(impl.Config{
		MaxObjects: 2, MaxMutators: 2, MaxPatchFields: 8, MaxReinvokeRounds: 2,
	})
	mustAdd(t, objectLimit, mutatorFunc{name: "noop", fn: emptyPatch})
	for i := 1; i <= 2; i++ {
		if _, err := objectLimit.Admit(object("Deployment", fmt.Sprintf("web-%d", i)), impl.OpCreate); err != nil {
			t.Fatalf("Admit(web-%d) failed: %v", i, err)
		}
	}
	if _, err := objectLimit.Admit(object("Deployment", "web-3"), impl.OpCreate); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("object at cap+1 error = %v, want ErrObjectLimit", err)
	}

	patchLimit := impl.NewAdmissionMutationChain(impl.Config{
		MaxObjects: 4, MaxMutators: 2, MaxPatchFields: 2, MaxReinvokeRounds: 2,
	})
	mustAdd(t, patchLimit, mutatorFunc{
		name: "wide",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"a": "1", "b": "2", "c": "3"}}, nil
		},
	})
	if _, err := patchLimit.Admit(object("Deployment", "wide"), impl.OpCreate); !errors.Is(err, impl.ErrPatchTooLarge) {
		t.Fatalf("oversized patch error = %v, want ErrPatchTooLarge", err)
	}
}

func TestOrderValidatesNames(t *testing.T) {
	c := newChain()
	mustAdd(t, c, labelMutator("a", "a", "1"))
	mustAdd(t, c, labelMutator("b", "b", "2"))

	if err := c.Order([]string{"missing"}); !errors.Is(err, impl.ErrUnknownMutator) {
		t.Fatalf("unknown order name error = %v, want ErrUnknownMutator", err)
	}
	if err := c.Order([]string{"a"}); !errors.Is(err, impl.ErrOrderMismatch) {
		t.Fatalf("short order error = %v, want ErrOrderMismatch", err)
	}
	if err := c.Order([]string{"a", "a"}); !errors.Is(err, impl.ErrOrderMismatch) {
		t.Fatalf("duplicated order error = %v, want ErrOrderMismatch", err)
	}
	if err := c.Order([]string{"b", "a"}); err != nil {
		t.Fatalf("valid Order failed: %v", err)
	}
}

func TestAdmitRejectsBlankObjectAndInvalidOp(t *testing.T) {
	c := newChain()
	mustAdd(t, c, mutatorFunc{name: "noop", fn: emptyPatch})

	if _, err := c.Admit(impl.Object{Kind: "", Name: "web"}, impl.OpCreate); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("blank kind error = %v, want ErrInvalidObject", err)
	}
	if _, err := c.Admit(impl.Object{Kind: "Deployment", Name: "  "}, impl.OpCreate); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("blank name error = %v, want ErrInvalidObject", err)
	}
	if _, err := c.Admit(object("Deployment", "web"), impl.Op("PATCH")); !errors.Is(err, impl.ErrInvalidOp) {
		t.Fatalf("unsupported op error = %v, want ErrInvalidOp", err)
	}
}

func TestAdmitAppliesPatchesInDeclarationOrder(t *testing.T) {
	first := mutatorFunc{
		name: "first",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{
				Fields: map[string]string{"a": "1"},
				Labels: map[string]string{"team": "shop"},
			}, nil
		},
	}
	second := mutatorFunc{
		name: "second",
		fn: func(obj impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"b": obj.Fields["a"] + "-seen"}}, nil
		},
	}
	c := newChain()
	mustAdd(t, c, first)
	mustAdd(t, c, second)

	result, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if result.Rejected {
		t.Fatalf("Admit rejected the object: %s", result.Reason)
	}
	if result.Object.Fields["a"] != "1" {
		t.Fatalf("field a = %q, want 1", result.Object.Fields["a"])
	}
	if result.Object.Fields["b"] != "1-seen" {
		t.Fatalf("field b = %q, want 1-seen", result.Object.Fields["b"])
	}
	if result.Object.Labels["team"] != "shop" {
		t.Fatalf("label team = %q, want shop", result.Object.Labels["team"])
	}
	if len(result.Applied) != 2 || result.Applied[0] != "first" || result.Applied[1] != "second" {
		t.Fatalf("applied = %v, want [first second]", result.Applied)
	}
}

func TestOrderChangesExecutionSequence(t *testing.T) {
	first := mutatorFunc{
		name: "first",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"a": "1"}}, nil
		},
	}
	second := mutatorFunc{
		name: "second",
		fn: func(obj impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"b": obj.Fields["a"] + "-seen"}}, nil
		},
	}
	c := newChain()
	mustAdd(t, c, first)
	mustAdd(t, c, second)
	if err := c.Order([]string{"second", "first"}); err != nil {
		t.Fatalf("Order failed: %v", err)
	}

	result, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if result.Object.Fields["b"] != "-seen" {
		t.Fatalf("field b = %q, want -seen when second runs before first", result.Object.Fields["b"])
	}
	if result.Object.Fields["a"] != "1" {
		t.Fatalf("field a = %q, want 1", result.Object.Fields["a"])
	}
	if len(result.Applied) != 2 || result.Applied[0] != "second" || result.Applied[1] != "first" {
		t.Fatalf("applied = %v, want [second first]", result.Applied)
	}
}

func TestAdmitInjectsDefaultNamespace(t *testing.T) {
	c := newChain()
	mustAdd(t, c, mutatorFunc{name: "noop", fn: emptyPatch})
	if err := c.SetDefaultNamespace("team-x"); err != nil {
		t.Fatalf("SetDefaultNamespace failed: %v", err)
	}

	injected, err := c.Admit(impl.Object{Kind: "Deployment", Name: "web"}, impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit without namespace failed: %v", err)
	}
	if injected.Object.Namespace != "team-x" {
		t.Fatalf("namespace = %q, want team-x", injected.Object.Namespace)
	}

	kept, err := c.Admit(impl.Object{Kind: "Deployment", Name: "api", Namespace: "own"}, impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit with namespace failed: %v", err)
	}
	if kept.Object.Namespace != "own" {
		t.Fatalf("namespace = %q, want own", kept.Object.Namespace)
	}
}

func TestConfigurationSettersValidateInput(t *testing.T) {
	c := newChain()

	if err := c.SetDefaultNamespace("   "); !errors.Is(err, impl.ErrInvalidNamespace) {
		t.Fatalf("blank default namespace error = %v, want ErrInvalidNamespace", err)
	}
	if err := c.SetFailurePolicy(impl.Policy("sometimes")); !errors.Is(err, impl.ErrUnknownPolicy) {
		t.Fatalf("unknown policy error = %v, want ErrUnknownPolicy", err)
	}
	if err := c.SetFailurePolicy(impl.PolicyLenient); err != nil {
		t.Fatalf("SetFailurePolicy(lenient) failed: %v", err)
	}
	if err := c.SetFailurePolicy(impl.PolicyStrict); err != nil {
		t.Fatalf("SetFailurePolicy(strict) failed: %v", err)
	}
}

func TestDryRunReturnsMutatedResult(t *testing.T) {
	c := newChain()
	mustAdd(t, c, labelMutator("tier", "tier", "web"))

	result, err := c.DryRun(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}
	if result.Rejected {
		t.Fatalf("DryRun rejected the object: %s", result.Reason)
	}
	if result.Object.Fields["tier"] != "web" {
		t.Fatalf("dry run field tier = %q, want web", result.Object.Fields["tier"])
	}
	if len(result.Applied) != 1 || result.Applied[0] != "tier" {
		t.Fatalf("dry run applied = %v, want [tier]", result.Applied)
	}
}

func TestFailurePolicyStrictRejectsMutatorError(t *testing.T) {
	c := newChain()
	if err := c.SetFailurePolicy(impl.PolicyStrict); err != nil {
		t.Fatalf("SetFailurePolicy failed: %v", err)
	}
	mustAdd(t, c, mutatorFunc{
		name: "broken",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{}, errors.New("sidecar template missing")
		},
	})

	result, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if !errors.Is(err, impl.ErrMutatorFailed) {
		t.Fatalf("strict mutator error = %v, want ErrMutatorFailed", err)
	}
	if !result.Rejected {
		t.Fatalf("strict result = %+v, want rejected", result)
	}
	if result.Reason == "" {
		t.Fatalf("rejected result carries no reason")
	}
}

func TestFailurePolicyLenientSkipsMutatorError(t *testing.T) {
	c := newChain()
	if err := c.SetFailurePolicy(impl.PolicyLenient); err != nil {
		t.Fatalf("SetFailurePolicy failed: %v", err)
	}
	mustAdd(t, c, mutatorFunc{
		name: "broken",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{}, errors.New("sidecar template missing")
		},
	})
	mustAdd(t, c, labelMutator("good", "tier", "web"))

	result, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("lenient Admit failed: %v", err)
	}
	if result.Rejected {
		t.Fatalf("lenient result = %+v, want accepted", result)
	}
	if result.Object.Fields["tier"] != "web" {
		t.Fatalf("field tier = %q, want web", result.Object.Fields["tier"])
	}
	if len(result.Applied) != 1 || result.Applied[0] != "good" {
		t.Fatalf("applied = %v, want [good]", result.Applied)
	}
}

func TestReinvokeRunsAnotherPass(t *testing.T) {
	rounder := mutatorFunc{
		name: "rounder",
		fn: func(obj impl.Object) (impl.Patch, error) {
			if obj.Fields["round"] == "" {
				return impl.Patch{Fields: map[string]string{"round": "1"}, Reinvoke: true}, nil
			}
			return impl.Patch{Fields: map[string]string{"round": "2"}}, nil
		},
	}
	c := newChain()
	mustAdd(t, c, rounder)

	result, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if !result.Pending || result.Reinvocations != 0 {
		t.Fatalf("first pass = %+v, want pending with 0 reinvocations", result)
	}
	if result.Object.Fields["round"] != "1" {
		t.Fatalf("first pass field round = %q, want 1", result.Object.Fields["round"])
	}

	next, err := c.Reinvoke(result)
	if err != nil {
		t.Fatalf("Reinvoke failed: %v", err)
	}
	if next.Pending {
		t.Fatalf("second pass still pending: %+v", next)
	}
	if next.Reinvocations != 1 {
		t.Fatalf("reinvoations = %d, want 1", next.Reinvocations)
	}
	if next.Object.Fields["round"] != "2" {
		t.Fatalf("second pass field round = %q, want 2", next.Object.Fields["round"])
	}
}

func TestStatsCountAdmissionsAndRejections(t *testing.T) {
	c := newChain()
	mustAdd(t, c, mutatorFunc{
		name: "guard",
		fn: func(obj impl.Object) (impl.Patch, error) {
			if obj.Name == "bad" {
				return impl.Patch{}, errors.New("rejected by guard")
			}
			return impl.Patch{Fields: map[string]string{"ok": "1"}}, nil
		},
	})

	if _, err := c.Admit(object("Deployment", "web-1"), impl.OpCreate); err != nil {
		t.Fatalf("Admit(web-1) failed: %v", err)
	}
	if _, err := c.Admit(object("Deployment", "web-2"), impl.OpUpdate); err != nil {
		t.Fatalf("Admit(web-2) failed: %v", err)
	}
	if _, err := c.Admit(object("Deployment", "bad"), impl.OpCreate); !errors.Is(err, impl.ErrMutatorFailed) {
		t.Fatalf("Admit(bad) error = %v, want ErrMutatorFailed", err)
	}

	stats := c.Stats()
	if stats.Admissions != 2 {
		t.Fatalf("admissions = %d, want 2", stats.Admissions)
	}
	if stats.Rejections != 1 {
		t.Fatalf("rejections = %d, want 1", stats.Rejections)
	}
}

func TestExplainReportsAppliedSteps(t *testing.T) {
	first := mutatorFunc{
		name: "first",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"a": "1"}}, nil
		},
	}
	second := mutatorFunc{
		name: "second",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"b": "2"}}, nil
		},
	}
	c := newChain()
	mustAdd(t, c, first)
	mustAdd(t, c, second)

	steps, err := c.Explain(object("Deployment", "web"))
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(steps) != 2 {
		t.Fatalf("explain steps = %d, want 2", len(steps))
	}
	if steps[0].Mutator != "first" || !steps[0].Applied || len(steps[0].Fields) != 1 || steps[0].Fields[0] != "a" {
		t.Fatalf("first step = %+v, want applied first with field a", steps[0])
	}
	if steps[1].Mutator != "second" || !steps[1].Applied || len(steps[1].Fields) != 1 || steps[1].Fields[0] != "b" {
		t.Fatalf("second step = %+v, want applied second with field b", steps[1])
	}
}

func TestSnapshotRestoreKeepsConfigurationAndResult(t *testing.T) {
	first := mutatorFunc{
		name: "first",
		fn: func(impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"a": "1"}}, nil
		},
	}
	second := mutatorFunc{
		name: "second",
		fn: func(obj impl.Object) (impl.Patch, error) {
			return impl.Patch{Fields: map[string]string{"b": obj.Fields["a"] + "-seen"}}, nil
		},
	}
	c := newChain()
	mustAdd(t, c, first)
	mustAdd(t, c, second)
	if err := c.Order([]string{"second", "first"}); err != nil {
		t.Fatalf("Order failed: %v", err)
	}
	if err := c.SetDefaultNamespace("team-x"); err != nil {
		t.Fatalf("SetDefaultNamespace failed: %v", err)
	}
	if err := c.SetFailurePolicy(impl.PolicyLenient); err != nil {
		t.Fatalf("SetFailurePolicy failed: %v", err)
	}
	before, err := c.Admit(object("Deployment", "web"), impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit before Snapshot failed: %v", err)
	}

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := newChain()
	mustAdd(t, restored, first)
	mustAdd(t, restored, second)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Admit(object("Deployment", "web-2"), impl.OpCreate)
	if err != nil {
		t.Fatalf("Admit after Restore failed: %v", err)
	}
	if after.Object.Namespace != "team-x" {
		t.Fatalf("namespace after Restore = %q, want team-x", after.Object.Namespace)
	}
	if after.Object.Fields["b"] != before.Object.Fields["b"] {
		t.Fatalf("field b after Restore = %q, want %q", after.Object.Fields["b"], before.Object.Fields["b"])
	}
	if len(after.Applied) != 2 || after.Applied[0] != "second" || after.Applied[1] != "first" {
		t.Fatalf("applied after Restore = %v, want [second first]", after.Applied)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}
