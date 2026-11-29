package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-cloud-03"
)

func newEvaluator(t *testing.T) *impl.NetworkPolicyEvaluator {
	t.Helper()
	e := impl.NewNetworkPolicyEvaluator(impl.EvaluatorConfig{})
	ns := impl.Namespace{
		Name: "prod",
		Workloads: []impl.Workload{
			{Name: "web", Namespace: "prod", Labels: map[string]string{"app": "web"}, Ports: map[string]int{"http": 8080}},
			{Name: "api", Namespace: "prod", Labels: map[string]string{"app": "api"}, Ports: map[string]int{"http": 8080}},
			{Name: "alpha", Namespace: "prod", Labels: map[string]string{"app": "api"}},
		},
	}
	if err := e.SetNamespace(ns); err != nil {
		t.Fatalf("SetNamespace(prod) failed: %v", err)
	}
	return e
}

func allowWebToAPI() impl.Policy {
	return impl.Policy{
		ID:          "allow-web",
		Namespace:   "prod",
		Direction:   impl.DirectionIngress,
		PodSelector: impl.Selector{MatchLabels: map[string]string{"app": "api"}},
		Ingress: []impl.Rule{
			{
				Peers: []impl.Peer{{Selector: impl.Selector{MatchLabels: map[string]string{"app": "web"}}}},
				Ports: []impl.PortRule{{Port: 8080, Protocol: impl.ProtocolTCP}},
			},
		},
	}
}

func ingressFlow() impl.Flow {
	return impl.Flow{
		SrcNamespace: "prod",
		SrcWorkload:  "web",
		DstNamespace: "prod",
		DstWorkload:  "api",
		Direction:    impl.DirectionIngress,
		Protocol:     impl.ProtocolTCP,
		Port:         8080,
	}
}

func egressFlow() impl.Flow {
	return impl.Flow{
		SrcNamespace: "prod",
		SrcWorkload:  "web",
		DstNamespace: "prod",
		DstWorkload:  "api",
		Direction:    impl.DirectionEgress,
		Protocol:     impl.ProtocolTCP,
		Port:         8080,
	}
}

func TestAddPolicyRejectsBlankID(t *testing.T) {
	e := newEvaluator(t)
	p := allowWebToAPI()
	p.ID = "   "

	if err := e.AddPolicy(p); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank policy id error = %v, want ErrInvalidPolicy", err)
	}
}

func TestAddPolicyRejectsUnknownDirection(t *testing.T) {
	e := newEvaluator(t)
	p := allowWebToAPI()
	p.Direction = "sideways"

	if err := e.AddPolicy(p); !errors.Is(err, impl.ErrInvalidDirection) {
		t.Fatalf("unknown direction error = %v, want ErrInvalidDirection", err)
	}
}

func TestAddPolicyRejectsDuplicateID(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("first AddPolicy failed: %v", err)
	}
	if err := e.AddPolicy(allowWebToAPI()); !errors.Is(err, impl.ErrPolicyExists) {
		t.Fatalf("duplicate policy error = %v, want ErrPolicyExists", err)
	}
}

func TestRemovePolicyRejectsUnknownID(t *testing.T) {
	e := newEvaluator(t)

	if err := e.RemovePolicy("missing"); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("RemovePolicy(missing) error = %v, want ErrPolicyNotFound", err)
	}
}

func TestValidateRejectsPolicyWithoutRules(t *testing.T) {
	e := newEvaluator(t)
	p := impl.Policy{
		ID:          "empty",
		Namespace:   "prod",
		Direction:   impl.DirectionIngress,
		PodSelector: impl.Selector{MatchLabels: map[string]string{"app": "api"}},
	}

	if err := e.Validate(p); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("rule-less policy error = %v, want ErrInvalidPolicy", err)
	}
	if err := e.AddPolicy(p); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("AddPolicy(rule-less) error = %v, want ErrInvalidPolicy", err)
	}
}

func TestValidateRejectsRuleWithoutPeers(t *testing.T) {
	e := newEvaluator(t)
	p := allowWebToAPI()
	p.Ingress = []impl.Rule{{Ports: []impl.PortRule{{Port: 8080, Protocol: impl.ProtocolTCP}}}}

	if err := e.Validate(p); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("peerless rule error = %v, want ErrInvalidRule", err)
	}
}

func TestSetNamespaceRejectsDuplicateWorkloads(t *testing.T) {
	e := impl.NewNetworkPolicyEvaluator(impl.EvaluatorConfig{})
	ns := impl.Namespace{
		Name: "prod",
		Workloads: []impl.Workload{
			{Name: "web", Namespace: "prod", Labels: map[string]string{"app": "web"}},
			{Name: "web", Namespace: "prod", Labels: map[string]string{"app": "web"}},
		},
	}

	if err := e.SetNamespace(ns); !errors.Is(err, impl.ErrDuplicateWorkload) {
		t.Fatalf("duplicate workload error = %v, want ErrDuplicateWorkload", err)
	}
}

func TestResolveSelectorReturnsSortedWorkloads(t *testing.T) {
	e := newEvaluator(t)

	names, err := e.ResolveSelector(impl.Selector{MatchLabels: map[string]string{"app": "api"}})
	if err != nil {
		t.Fatalf("ResolveSelector failed: %v", err)
	}
	want := []string{"prod/alpha", "prod/api"}
	if len(names) != len(want) {
		t.Fatalf("resolved names = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("resolved names = %v, want %v", names, want)
		}
	}
}

func TestResolveSelectorRejectsEmptySelector(t *testing.T) {
	e := newEvaluator(t)

	if _, err := e.ResolveSelector(impl.Selector{}); !errors.Is(err, impl.ErrInvalidSelector) {
		t.Fatalf("empty selector error = %v, want ErrInvalidSelector", err)
	}
}

func TestEvaluateAllowsMatchingIngressFlow(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}

	verdict, err := e.Evaluate(ingressFlow())
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Allowed {
		t.Fatalf("verdict = %+v, want allowed ingress flow", verdict)
	}
	if verdict.PolicyID != "allow-web" || verdict.RuleIndex != 0 {
		t.Fatalf("verdict source = %+v, want allow-web rule 0", verdict)
	}
}

func TestDefaultDenyOnlyAffectsConfiguredDirection(t *testing.T) {
	e := newEvaluator(t)
	if err := e.SetDefaultDeny(impl.DirectionIngress, true); err != nil {
		t.Fatalf("SetDefaultDeny(ingress, true) failed: %v", err)
	}
	if err := e.SetDefaultDeny(impl.DirectionEgress, false); err != nil {
		t.Fatalf("SetDefaultDeny(egress, false) failed: %v", err)
	}

	ingress, err := e.Evaluate(ingressFlow())
	if err != nil {
		t.Fatalf("Evaluate(ingress) failed: %v", err)
	}
	if ingress.Allowed {
		t.Fatalf("ingress flow allowed without a matching policy under default deny")
	}
	egress, err := e.Evaluate(egressFlow())
	if err != nil {
		t.Fatalf("Evaluate(egress) failed: %v", err)
	}
	if !egress.Allowed {
		t.Fatalf("egress flow denied although egress default deny is off")
	}
}

func TestEvaluateDeniesOnPortMismatch(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}
	if err := e.SetDefaultDeny(impl.DirectionIngress, true); err != nil {
		t.Fatalf("SetDefaultDeny failed: %v", err)
	}

	other := ingressFlow()
	other.Port = 9090
	denied, err := e.Evaluate(other)
	if err != nil {
		t.Fatalf("Evaluate(port 9090) failed: %v", err)
	}
	if denied.Allowed {
		t.Fatalf("flow on port 9090 allowed although the rule only covers 8080")
	}
	allowed, err := e.Evaluate(ingressFlow())
	if err != nil {
		t.Fatalf("Evaluate(port 8080) failed: %v", err)
	}
	if !allowed.Allowed {
		t.Fatalf("flow on port 8080 denied although the rule covers it")
	}
}

func TestIngressPolicyDoesNotAllowEgress(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}
	if err := e.SetDefaultDeny(impl.DirectionIngress, true); err != nil {
		t.Fatalf("SetDefaultDeny(ingress, true) failed: %v", err)
	}
	if err := e.SetDefaultDeny(impl.DirectionEgress, true); err != nil {
		t.Fatalf("SetDefaultDeny(egress, true) failed: %v", err)
	}

	ingress, err := e.Evaluate(ingressFlow())
	if err != nil {
		t.Fatalf("Evaluate(ingress) failed: %v", err)
	}
	if !ingress.Allowed {
		t.Fatalf("ingress flow denied although an ingress policy allows it")
	}
	egress, err := e.Evaluate(egressFlow())
	if err != nil {
		t.Fatalf("Evaluate(egress) failed: %v", err)
	}
	if egress.Allowed {
		t.Fatalf("egress flow allowed by an ingress-only policy")
	}
}

func TestSnapshotRestorePreservesPolicySet(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}
	if err := e.SetDefaultDeny(impl.DirectionIngress, true); err != nil {
		t.Fatalf("SetDefaultDeny failed: %v", err)
	}

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewNetworkPolicyEvaluator(impl.EvaluatorConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	verdict, err := restored.Evaluate(ingressFlow())
	if err != nil {
		t.Fatalf("Evaluate after Restore failed: %v", err)
	}
	if !verdict.Allowed || verdict.PolicyID != "allow-web" {
		t.Fatalf("verdict after restore = %+v, want allow-web to allow the flow", verdict)
	}
}

func TestStatsCountsPolicies(t *testing.T) {
	e := newEvaluator(t)
	if err := e.AddPolicy(allowWebToAPI()); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}

	stats := e.Stats()
	if stats.Policies != 1 || stats.Workloads != 3 {
		t.Fatalf("Stats = %+v, want policies=1 workloads=3", stats)
	}
}
