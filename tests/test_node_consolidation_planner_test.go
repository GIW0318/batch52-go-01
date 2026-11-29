package task

import (
	"errors"
	"fmt"
	"testing"
	"time"

	impl "gsb/batch52-go-infra-cloud2-03"
)

func newNodePlanner() *impl.NodeConsolidationPlanner {
	return impl.NewNodeConsolidationPlanner()
}

func mustNode(t *testing.T, p *impl.NodeConsolidationPlanner, node impl.Node) {
	t.Helper()
	if err := p.ObserveNode(node); err != nil {
		t.Fatalf("ObserveNode(%s) failed: %v", node.Name, err)
	}
}

func mustPod(t *testing.T, p *impl.NodeConsolidationPlanner, pod impl.Pod) {
	t.Helper()
	if err := p.ObservePod(pod); err != nil {
		t.Fatalf("ObservePod(%s/%s) failed: %v", pod.Namespace, pod.Name, err)
	}
}

func candidateNamed(cands []impl.Candidate, node string) bool {
	for _, cand := range cands {
		if cand.Node == node {
			return true
		}
	}
	return false
}

func TestObserveNodeRejectsBlankNameAndNegativeCapacity(t *testing.T) {
	p := newNodePlanner()

	if err := p.ObserveNode(impl.Node{Name: "  "}); !errors.Is(err, impl.ErrNodeNameBlank) {
		t.Fatalf("blank node name error = %v, want ErrNodeNameBlank", err)
	}
	if err := p.ObserveNode(impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": -1}}); !errors.Is(err, impl.ErrCapacityInvalid) {
		t.Fatalf("negative capacity error = %v, want ErrCapacityInvalid", err)
	}
}

func TestObserveNodeEnforcesNodeLimit(t *testing.T) {
	p := newNodePlanner()

	for i := 0; i < impl.MaxNodes; i++ {
		mustNode(t, p, impl.Node{
			Name:     fmt.Sprintf("node-%03d", i),
			Capacity: map[string]int64{"cpu": 4},
		})
	}
	err := p.ObserveNode(impl.Node{Name: "node-overflow", Capacity: map[string]int64{"cpu": 4}})
	if !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("node at cap+1 error = %v, want ErrNodeLimit", err)
	}
}

func TestObserveNodeReplacesExistingView(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 2}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-a",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 3},
	})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if candidateNamed(cands, "n1") {
		t.Fatalf("n1 is candidate while pod-a does not fit into n2")
	}

	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 4}})
	cands, err = p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates after re-observe failed: %v", err)
	}
	if !candidateNamed(cands, "n1") {
		t.Fatalf("n1 is not candidate after n2 capacity grew to 4: %+v", cands)
	}
}

func TestObservePodRequiresKnownNode(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 4}})

	err := p.ObservePod(impl.Pod{Namespace: "default", Name: "pod-a", Node: "n9"})
	if !errors.Is(err, impl.ErrPodNodeUnknown) {
		t.Fatalf("unknown node error = %v, want ErrPodNodeUnknown", err)
	}
}

func TestObservePodRejectsBlankIdentityAndLimit(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 100000}})

	if err := p.ObservePod(impl.Pod{Namespace: "", Name: "pod-a", Node: "n1"}); !errors.Is(err, impl.ErrPodIdentityBlank) {
		t.Fatalf("blank namespace error = %v, want ErrPodIdentityBlank", err)
	}
	if err := p.ObservePod(impl.Pod{Namespace: "default", Name: " ", Node: "n1"}); !errors.Is(err, impl.ErrPodIdentityBlank) {
		t.Fatalf("blank pod name error = %v, want ErrPodIdentityBlank", err)
	}
	for i := 0; i < impl.MaxPods; i++ {
		mustPod(t, p, impl.Pod{
			Namespace: "bulk",
			Name:      fmt.Sprintf("pod-%04d", i),
			Node:      "n1",
		})
	}
	err := p.ObservePod(impl.Pod{Namespace: "bulk", Name: "pod-overflow", Node: "n1"})
	if !errors.Is(err, impl.ErrPodLimit) {
		t.Fatalf("pod at cap+1 error = %v, want ErrPodLimit", err)
	}
}

func TestCandidatesIncludesEmptyNode(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 4}})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("candidate count = %d, want 1", len(cands))
	}
	if cands[0].Node != "n1" || cands[0].Pods != 0 {
		t.Fatalf("candidate = %+v, want n1 with 0 pods", cands[0])
	}
}

func TestCandidatesSkipsPodsThatDoNotFit(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 2}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-big",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 4},
	})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if candidateNamed(cands, "n1") {
		t.Fatalf("n1 is candidate although pod-big needs 4 cpu and n2 only has 2")
	}
	if !candidateNamed(cands, "n2") {
		t.Fatalf("n2 is not candidate although it carries no pods: %+v", cands)
	}
}

func TestCandidatesRespectsNodeSelector(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{
		Name:     "n2",
		Capacity: map[string]int64{"cpu": 8},
		Labels:   map[string]string{"disk": "hdd"},
	})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-ssd",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 1},
		Selector:  map[string]string{"disk": "ssd"},
	})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if candidateNamed(cands, "n1") {
		t.Fatalf("n1 is candidate although pod-ssd cannot match n2 labels")
	}

	mustNode(t, p, impl.Node{
		Name:     "n3",
		Capacity: map[string]int64{"cpu": 8},
		Labels:   map[string]string{"disk": "ssd"},
	})
	cands, err = p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates after adding n3 failed: %v", err)
	}
	if !candidateNamed(cands, "n1") {
		t.Fatalf("n1 is not candidate although n3 matches the pod selector: %+v", cands)
	}
}

func TestCandidatesRespectsTaintsAndTolerations(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{
		Name:     "n2",
		Capacity: map[string]int64{"cpu": 8},
		Taints:   []impl.Taint{{Key: "dedicated", Value: "gpu", Effect: "NoSchedule"}},
	})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-plain",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 1},
	})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if candidateNamed(cands, "n1") {
		t.Fatalf("n1 is candidate although pod-plain does not tolerate n2 taint")
	}

	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-plain",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 1},
		Tolerations: []impl.Toleration{
			{Key: "dedicated", Operator: "Exists", Effect: "NoSchedule"},
		},
	})
	cands, err = p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates after toleration failed: %v", err)
	}
	if !candidateNamed(cands, "n1") {
		t.Fatalf("n1 is not candidate although pod-plain tolerates the taint: %+v", cands)
	}
}

func TestCandidatesIgnoresDaemonSetPods(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 4}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 1}})
	mustPod(t, p, impl.Pod{
		Namespace: "kube-system",
		Name:      "agent",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 100},
		DaemonSet: true,
	})

	cands, err := p.Candidates(0)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if !candidateNamed(cands, "n1") {
		t.Fatalf("n1 is not candidate although its only pod is a daemon: %+v", cands)
	}
	for _, cand := range cands {
		if cand.Node == "n1" && cand.Pods != 0 {
			t.Fatalf("candidate n1 counts %d pods, want 0 daemon pods counted", cand.Pods)
		}
	}
}

func TestPlanRequiresCandidateNode(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 1}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-big",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 4},
	})

	if _, err := p.Plan("missing", 0); !errors.Is(err, impl.ErrNodeNotFound) {
		t.Fatalf("plan for unknown node error = %v, want ErrNodeNotFound", err)
	}
	if _, err := p.Plan("n1", 0); !errors.Is(err, impl.ErrNotCandidate) {
		t.Fatalf("plan for non candidate error = %v, want ErrNotCandidate", err)
	}
	plan, err := p.Plan("n2", 0)
	if err != nil {
		t.Fatalf("plan for empty node failed: %v", err)
	}
	if plan.Node != "n2" || plan.State != impl.PlanPending {
		t.Fatalf("plan = %+v, want pending plan for n2", plan)
	}
	if _, err := p.Plan("n2", 0); !errors.Is(err, impl.ErrPlanExists) {
		t.Fatalf("second plan for n2 error = %v, want ErrPlanExists", err)
	}
}

func TestPlanLifecycleGuards(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 8}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-a",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 1},
	})

	if err := p.Drain("plan-x"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("drain unknown plan error = %v, want ErrPlanNotFound", err)
	}
	if err := p.Approve("plan-x"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("approve unknown plan error = %v, want ErrPlanNotFound", err)
	}
	if err := p.Abort("plan-x"); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("abort unknown plan error = %v, want ErrPlanNotFound", err)
	}
	if err := p.SetPDB(impl.PDB{Namespace: "default", Name: " ", MinAvailable: 1}); !errors.Is(err, impl.ErrPDBInvalid) {
		t.Fatalf("blank pdb name error = %v, want ErrPDBInvalid", err)
	}
	if err := p.SetCooldown(-time.Second); !errors.Is(err, impl.ErrCooldownInvalid) {
		t.Fatalf("negative cooldown error = %v, want ErrCooldownInvalid", err)
	}

	plan, err := p.Plan("n1", 0)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if err := p.Drain(plan.ID); !errors.Is(err, impl.ErrPlanState) {
		t.Fatalf("drain before approve error = %v, want ErrPlanState", err)
	}
	if err := p.Approve(plan.ID); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if err := p.Approve(plan.ID); !errors.Is(err, impl.ErrPlanState) {
		t.Fatalf("second Approve error = %v, want ErrPlanState", err)
	}
}

func TestDrainEvictsPodsByPriority(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 16}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-high",
		Node:      "n1",
		Priority:  10,
		Requests:  map[string]int64{"cpu": 1},
	})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-low",
		Node:      "n1",
		Priority:  1,
		Requests:  map[string]int64{"cpu": 1},
	})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-mid",
		Node:      "n1",
		Priority:  5,
		Requests:  map[string]int64{"cpu": 1},
	})

	plan, err := p.Plan("n1", 0)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("plan steps = %d, want 3", len(plan.Steps))
	}
	wantPriorities := []int{1, 5, 10}
	for i, step := range plan.Steps {
		if step.Priority != wantPriorities[i] {
			t.Fatalf("step %d priority = %d, want %d", i, step.Priority, wantPriorities[i])
		}
	}

	if err := p.Approve(plan.ID); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if err := p.Drain(plan.ID); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	events := p.Events()
	if len(events) != 3 {
		t.Fatalf("drain events = %d, want 3", len(events))
	}
	for i, event := range events {
		if event.Priority != wantPriorities[i] {
			t.Fatalf("event %d priority = %d, want %d", i, event.Priority, wantPriorities[i])
		}
		if event.Step != i {
			t.Fatalf("event %d step index = %d, want %d", i, event.Step, i)
		}
	}

	state, err := p.PlanState(plan.ID)
	if err != nil {
		t.Fatalf("PlanState failed: %v", err)
	}
	if state.State != impl.PlanCompleted {
		t.Fatalf("plan state = %q, want %q", state.State, impl.PlanCompleted)
	}
	report, err := p.Explain("n1")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if !report.Candidate || report.Pods != 0 {
		t.Fatalf("report after drain = %+v, want candidate with 0 pods", report)
	}
}

func TestExplainReportsCandidateDecision(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 4}})

	report, err := p.Explain("n1")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if !report.Candidate || report.Reason == "" || report.Pods != 0 {
		t.Fatalf("empty node report = %+v, want candidate with a reason", report)
	}

	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 2}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-big",
		Node:      "n1",
		Requests:  map[string]int64{"cpu": 20},
	})
	report, err = p.Explain("n1")
	if err != nil {
		t.Fatalf("Explain after adding pod failed: %v", err)
	}
	if report.Candidate {
		t.Fatalf("report for blocked node = %+v, want not candidate", report)
	}
	if len(report.Blockers) == 0 || report.Reason == "" {
		t.Fatalf("blocked report = %+v, want blockers and a reason", report)
	}
	if _, err := p.Explain("missing"); !errors.Is(err, impl.ErrNodeNotFound) {
		t.Fatalf("Explain for unknown node error = %v, want ErrNodeNotFound", err)
	}
}

func TestSnapshotRestoreKeepsPendingPlanAbortable(t *testing.T) {
	p := newNodePlanner()
	mustNode(t, p, impl.Node{Name: "n1", Capacity: map[string]int64{"cpu": 8}})
	mustNode(t, p, impl.Node{Name: "n2", Capacity: map[string]int64{"cpu": 8}})
	mustPod(t, p, impl.Pod{
		Namespace: "default",
		Name:      "pod-a",
		Node:      "n1",
		Priority:  3,
		Requests:  map[string]int64{"cpu": 1},
	})
	plan, err := p.Plan("n1", 0)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := newNodePlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.PlanState(plan.ID)
	if err != nil {
		t.Fatalf("PlanState after Restore failed: %v", err)
	}
	if state.Node != "n1" || state.State != impl.PlanPending || len(state.Steps) != 1 {
		t.Fatalf("restored plan = %+v, want pending plan for n1 with 1 step", state)
	}
	if err := restored.Approve(plan.ID); err != nil {
		t.Fatalf("Approve after Restore failed: %v", err)
	}
	if err := restored.Abort(plan.ID); err != nil {
		t.Fatalf("Abort after Restore failed: %v", err)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}
