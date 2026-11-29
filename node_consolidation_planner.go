package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNodeNameBlank    = errors.New("node name is blank")
	ErrCapacityInvalid  = errors.New("node capacity is negative")
	ErrNodeLimit        = errors.New("node limit reached")
	ErrNodeNotFound     = errors.New("node not observed")
	ErrPodIdentityBlank = errors.New("pod namespace or name is blank")
	ErrPodNodeUnknown   = errors.New("pod references an unknown node")
	ErrPodLimit         = errors.New("pod limit reached")
	ErrNotCandidate     = errors.New("node is not a consolidation candidate")
	ErrPlanNotFound     = errors.New("plan not found")
	ErrPlanExists       = errors.New("node already has an open plan")
	ErrPlanState        = errors.New("plan is not in the required state")
	ErrPlanTooLarge     = errors.New("plan exceeds the drain step limit")
	ErrPDBInvalid       = errors.New("pdb name or minAvailable is invalid")
	ErrCooldownInvalid  = errors.New("cooldown duration is negative")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	// MaxNodes caps the number of nodes held by one planner.
	MaxNodes = 128
	// MaxPods caps the number of pods held by one planner.
	MaxPods = 1024
	// MaxPlanSteps caps the drain steps in one plan.
	MaxPlanSteps = 64
)

// Plan lifecycle states.
const (
	PlanPending   = "pending"
	PlanApproved  = "approved"
	PlanCompleted = "completed"
	PlanPaused    = "paused"
	PlanAborted   = "aborted"
)

const (
	snapshotMagic   = "node-consolidation-planner"
	snapshotVersion = 1
)

// Taint is a NoSchedule style node taint.
type Taint struct {
	Key    string
	Value  string
	Effect string
}

// Toleration lets a pod land on a tainted node.
type Toleration struct {
	Key      string
	Value    string
	Operator string
	Effect   string
}

// Node is the observed capacity and placement metadata of one node.
type Node struct {
	Name     string
	Capacity map[string]int64
	Labels   map[string]string
	Taints   []Taint
}

// Pod is one observed pod together with its rescheduling constraints.
type Pod struct {
	Namespace    string
	Name         string
	Node         string
	Requests     map[string]int64
	Priority     int
	Labels       map[string]string
	Selector     map[string]string
	Tolerations  []Toleration
	LocalStorage bool
	DaemonSet    bool
	Healthy      bool
}

// PDB is a pod disruption budget consulted before every drain step.
type PDB struct {
	Namespace    string
	Name         string
	MinAvailable int
	Selector     map[string]string
}

// Candidate is one node that can be consolidated away.
type Candidate struct {
	Node string
	Pods int
}

// Step is one pod eviction planned for a node.
type Step struct {
	Namespace string
	Name      string
	Priority  int
}

// Plan is the approved drain script for one node.
type Plan struct {
	ID        string
	Node      string
	Steps     []Step
	State     string
	CreatedAt int64
}

// Event records one executed drain step.
type Event struct {
	PlanID    string
	Namespace string
	Name      string
	Priority  int
	Step      int
	At        int64
}

// Report explains why a node is or is not a consolidation candidate.
type Report struct {
	Node      string
	Candidate bool
	Reason    string
	Pods      int
	Blockers  []string
}

// NodeConsolidationPlanner decides which nodes can be removed and drains them.
type NodeConsolidationPlanner struct {
	mu sync.RWMutex

	cooldown time.Duration
	nodes    map[string]Node
	pods     map[string]Pod
	plans    map[string]Plan
	pdbs     map[string]PDB
	events   []Event

	cooldowns map[string]int64
	planSeq   int64
	lastAt    int64
}

func NewNodeConsolidationPlanner() *NodeConsolidationPlanner {
	return &NodeConsolidationPlanner{
		nodes:     make(map[string]Node),
		pods:      make(map[string]Pod),
		plans:     make(map[string]Plan),
		pdbs:      make(map[string]PDB),
		cooldowns: make(map[string]int64),
	}
}

func (p *NodeConsolidationPlanner) ObserveNode(n Node) error {
	if strings.TrimSpace(n.Name) == "" {
		return ErrNodeNameBlank
	}
	for _, capacity := range n.Capacity {
		if capacity < 0 {
			return ErrCapacityInvalid
		}
	}

	replacement := cloneNode(n)

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.nodes[replacement.Name]; !exists && len(p.nodes) >= MaxNodes {
		return ErrNodeLimit
	}
	p.nodes[replacement.Name] = replacement
	return nil
}

func (p *NodeConsolidationPlanner) ObservePod(pod Pod) error {
	if strings.TrimSpace(pod.Namespace) == "" || strings.TrimSpace(pod.Name) == "" {
		return ErrPodIdentityBlank
	}

	replacement := clonePod(pod)
	key := podIdentity(replacement.Namespace, replacement.Name)

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.nodes[replacement.Node]; !exists {
		return ErrPodNodeUnknown
	}
	if _, exists := p.pods[key]; !exists && len(p.pods) >= MaxPods {
		return ErrPodLimit
	}
	p.pods[key] = replacement
	return nil
}

func (p *NodeConsolidationPlanner) Candidates(at int64) ([]Candidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if at > p.lastAt {
		p.lastAt = at
	}
	return p.candidatesLocked(at), nil
}

func (p *NodeConsolidationPlanner) Plan(node string, at int64) (Plan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if at > p.lastAt {
		p.lastAt = at
	}
	if _, exists := p.nodes[node]; !exists {
		return Plan{}, ErrNodeNotFound
	}
	if _, exists := p.openPlanForNodeLocked(node); exists {
		return Plan{}, ErrPlanExists
	}

	evaluation := p.evaluateNodeLocked(node, at)
	if !evaluation.candidate {
		return Plan{}, ErrNotCandidate
	}
	if len(evaluation.migratable) > MaxPlanSteps {
		return Plan{}, ErrPlanTooLarge
	}

	steps := make([]Step, 0, len(evaluation.migratable))
	for _, pod := range evaluation.migratable {
		steps = append(steps, Step{
			Namespace: pod.Namespace,
			Name:      pod.Name,
			Priority:  pod.Priority,
		})
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Priority != steps[j].Priority {
			return steps[i].Priority < steps[j].Priority
		}
		if steps[i].Namespace != steps[j].Namespace {
			return steps[i].Namespace < steps[j].Namespace
		}
		return steps[i].Name < steps[j].Name
	})

	plan := Plan{
		ID:        p.nextPlanIDLocked(),
		Node:      node,
		Steps:     steps,
		State:     PlanPending,
		CreatedAt: at,
	}
	p.plans[plan.ID] = plan
	return clonePlan(plan), nil
}

func (p *NodeConsolidationPlanner) Approve(planID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, exists := p.plans[planID]
	if !exists {
		return ErrPlanNotFound
	}
	if plan.State != PlanPending {
		return ErrPlanState
	}
	plan.State = PlanApproved
	p.plans[planID] = plan
	return nil
}

func (p *NodeConsolidationPlanner) Drain(planID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, exists := p.plans[planID]
	if !exists {
		return ErrPlanNotFound
	}
	if plan.State != PlanApproved {
		return ErrPlanState
	}

	for index, step := range plan.Steps {
		key := podIdentity(step.Namespace, step.Name)
		pod, found := p.pods[key]
		if found {
			allowed, _ := p.pdbAllowsLocked(pod)
			if !allowed {
				plan.State = PlanPaused
				p.plans[planID] = plan
				p.markCooldownLocked(plan.Node, plan.CreatedAt)
				return nil
			}
		}

		if found {
			delete(p.pods, key)
		}
		p.events = append(p.events, Event{
			PlanID:    plan.ID,
			Namespace: step.Namespace,
			Name:      step.Name,
			Priority:  step.Priority,
			Step:      index,
			At:        time.Now().Unix(),
		})
	}

	plan.State = PlanCompleted
	p.plans[planID] = plan
	return nil
}

func (p *NodeConsolidationPlanner) Abort(planID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, exists := p.plans[planID]
	if !exists {
		return ErrPlanNotFound
	}
	switch plan.State {
	case PlanPending, PlanApproved, PlanPaused:
		plan.State = PlanAborted
		p.plans[planID] = plan
		p.markCooldownLocked(plan.Node, plan.CreatedAt)
		return nil
	default:
		return ErrPlanState
	}
}

func (p *NodeConsolidationPlanner) SetPDB(pdb PDB) error {
	if strings.TrimSpace(pdb.Name) == "" || pdb.MinAvailable < 0 {
		return ErrPDBInvalid
	}
	replacement := clonePDB(pdb)

	p.mu.Lock()
	defer p.mu.Unlock()
	p.pdbs[pdbIdentity(replacement.Namespace, replacement.Name)] = replacement
	return nil
}

func (p *NodeConsolidationPlanner) SetCooldown(d time.Duration) error {
	if d < 0 {
		return ErrCooldownInvalid
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cooldown = d
	return nil
}

func (p *NodeConsolidationPlanner) Explain(node string) (Report, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if _, exists := p.nodes[node]; !exists {
		return Report{}, ErrNodeNotFound
	}
	evaluation := p.evaluateNodeLocked(node, p.lastAt)
	blockers := append([]string(nil), evaluation.blockers...)
	return Report{
		Node:      node,
		Candidate: evaluation.candidate,
		Reason:    evaluation.reason,
		Pods:      evaluation.workloadPods,
		Blockers:  blockers,
	}, nil
}

func (p *NodeConsolidationPlanner) PlanState(planID string) (Plan, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	plan, exists := p.plans[planID]
	if !exists {
		return Plan{}, ErrPlanNotFound
	}
	return clonePlan(plan), nil
}

func (p *NodeConsolidationPlanner) Events() []Event {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return append([]Event(nil), p.events...)
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type plannerSnapshot struct {
	Nodes                []Node           `json:"nodes"`
	Pods                 []Pod            `json:"pods"`
	Plans                []Plan           `json:"plans"`
	PDBs                 []PDB            `json:"pdbs"`
	Events               []Event          `json:"events"`
	CooldownNanos        int64            `json:"cooldown_nanos"`
	Cooldowns            map[string]int64 `json:"cooldowns"`
	NextPlanID           int64            `json:"next_plan_id"`
	LastAt               int64            `json:"last_at"`
	CandidateConclusions []Candidate      `json:"candidate_conclusions"`
}

func (p *NodeConsolidationPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	nodeNames := sortedKeys(p.nodes)
	nodes := make([]Node, 0, len(nodeNames))
	for _, name := range nodeNames {
		nodes = append(nodes, p.nodes[name])
	}

	podKeys := sortedKeys(p.pods)
	pods := make([]Pod, 0, len(podKeys))
	for _, key := range podKeys {
		pods = append(pods, p.pods[key])
	}

	plans := make([]Plan, 0, len(p.plans))
	for _, plan := range p.plans {
		plans = append(plans, plan)
	}
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].CreatedAt != plans[j].CreatedAt {
			return plans[i].CreatedAt < plans[j].CreatedAt
		}
		return plans[i].ID < plans[j].ID
	})

	pdbKeys := sortedKeys(p.pdbs)
	pdbs := make([]PDB, 0, len(pdbKeys))
	for _, key := range pdbKeys {
		pdbs = append(pdbs, p.pdbs[key])
	}

	cooldowns := make(map[string]int64, len(p.cooldowns))
	for node, deadline := range p.cooldowns {
		cooldowns[node] = deadline
	}

	state, err := json.Marshal(plannerSnapshot{
		Nodes:                nodes,
		Pods:                 pods,
		Plans:                plans,
		PDBs:                 pdbs,
		Events:               append([]Event(nil), p.events...),
		CooldownNanos:        int64(p.cooldown),
		Cooldowns:            cooldowns,
		NextPlanID:           p.planSeq,
		LastAt:               p.lastAt,
		CandidateConclusions: p.candidatesLocked(p.lastAt),
	})
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(state)
	envelope, err := json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    state,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

func (p *NodeConsolidationPlanner) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || envelope.Checksum == "" || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var snapshot plannerSnapshot
	if err := json.Unmarshal(envelope.State, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if len(snapshot.Nodes) > MaxNodes || len(snapshot.Pods) > MaxPods || snapshot.CooldownNanos < 0 || snapshot.NextPlanID < 0 {
		return ErrBadSnapshot
	}

	nodes := make(map[string]Node, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		if strings.TrimSpace(node.Name) == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := nodes[node.Name]; duplicate {
			return ErrBadSnapshot
		}
		for _, capacity := range node.Capacity {
			if capacity < 0 {
				return ErrBadSnapshot
			}
		}
		nodes[node.Name] = cloneNode(node)
	}

	pods := make(map[string]Pod, len(snapshot.Pods))
	for _, pod := range snapshot.Pods {
		if strings.TrimSpace(pod.Namespace) == "" || strings.TrimSpace(pod.Name) == "" {
			return ErrBadSnapshot
		}
		if _, exists := nodes[pod.Node]; !exists {
			return ErrBadSnapshot
		}
		key := podIdentity(pod.Namespace, pod.Name)
		if _, duplicate := pods[key]; duplicate {
			return ErrBadSnapshot
		}
		pods[key] = clonePod(pod)
	}

	plans := make(map[string]Plan, len(snapshot.Plans))
	openByNode := make(map[string]string)
	nextPlanID := snapshot.NextPlanID
	for _, plan := range snapshot.Plans {
		if plan.ID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := plans[plan.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, exists := nodes[plan.Node]; !exists {
			return ErrBadSnapshot
		}
		if !validPlanState(plan.State) || len(plan.Steps) > MaxPlanSteps {
			return ErrBadSnapshot
		}
		for _, step := range plan.Steps {
			if strings.TrimSpace(step.Namespace) == "" || strings.TrimSpace(step.Name) == "" {
				return ErrBadSnapshot
			}
		}
		if isOpenPlanState(plan.State) {
			if _, duplicate := openByNode[plan.Node]; duplicate {
				return ErrBadSnapshot
			}
			openByNode[plan.Node] = plan.ID
		}
		if sequence, ok := planSequence(plan.ID); ok && sequence > nextPlanID {
			nextPlanID = sequence
		}
		plans[plan.ID] = clonePlan(plan)
	}

	pdbs := make(map[string]PDB, len(snapshot.PDBs))
	for _, pdb := range snapshot.PDBs {
		if strings.TrimSpace(pdb.Name) == "" || pdb.MinAvailable < 0 {
			return ErrBadSnapshot
		}
		key := pdbIdentity(pdb.Namespace, pdb.Name)
		if _, duplicate := pdbs[key]; duplicate {
			return ErrBadSnapshot
		}
		pdbs[key] = clonePDB(pdb)
	}

	cooldowns := make(map[string]int64, len(snapshot.Cooldowns))
	for node, deadline := range snapshot.Cooldowns {
		if _, exists := nodes[node]; !exists {
			return ErrBadSnapshot
		}
		cooldowns[node] = deadline
	}

	events := append([]Event(nil), snapshot.Events...)
	for _, event := range events {
		if event.PlanID == "" || strings.TrimSpace(event.Namespace) == "" || strings.TrimSpace(event.Name) == "" || event.Step < 0 {
			return ErrBadSnapshot
		}
		if _, exists := plans[event.PlanID]; !exists {
			return ErrBadSnapshot
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.nodes = nodes
	p.pods = pods
	p.plans = plans
	p.pdbs = pdbs
	p.events = events
	p.cooldown = time.Duration(snapshot.CooldownNanos)
	p.cooldowns = cooldowns
	p.planSeq = nextPlanID
	p.lastAt = snapshot.LastAt
	return nil
}

type nodeEvaluation struct {
	candidate    bool
	reason       string
	blockers     []string
	workloadPods int
	migratable   []Pod
}

type placementTarget struct {
	name      string
	labels    map[string]string
	taints    []Taint
	capacity  map[string]int64
	remaining map[string]int64
}

func (p *NodeConsolidationPlanner) candidatesLocked(at int64) []Candidate {
	names := sortedKeys(p.nodes)
	candidates := make([]Candidate, 0)
	for _, name := range names {
		evaluation := p.evaluateNodeLocked(name, at)
		if !evaluation.candidate {
			continue
		}
		candidates = append(candidates, Candidate{Node: name, Pods: len(evaluation.migratable)})
	}
	return candidates
}

func (p *NodeConsolidationPlanner) evaluateNodeLocked(nodeName string, at int64) nodeEvaluation {
	_, exists := p.nodes[nodeName]
	if !exists {
		return nodeEvaluation{reason: "node is not observed", blockers: []string{"node is not observed"}}
	}

	podsOnNode := make([]Pod, 0)
	for _, pod := range p.pods {
		if pod.Node == nodeName {
			podsOnNode = append(podsOnNode, pod)
		}
	}
	sort.Slice(podsOnNode, func(i, j int) bool {
		if podsOnNode[i].Namespace != podsOnNode[j].Namespace {
			return podsOnNode[i].Namespace < podsOnNode[j].Namespace
		}
		return podsOnNode[i].Name < podsOnNode[j].Name
	})

	workloadPods := 0
	var localStorageBlockers []string
	migratable := make([]Pod, 0, len(podsOnNode))
	for _, pod := range podsOnNode {
		if pod.LocalStorage {
			localStorageBlockers = append(localStorageBlockers,
				fmt.Sprintf("pod %s/%s uses local storage", pod.Namespace, pod.Name))
		}
		if pod.DaemonSet {
			continue
		}
		workloadPods++
		if !pod.LocalStorage {
			migratable = append(migratable, pod)
		}
	}

	if deadline, cooling := p.cooldowns[nodeName]; cooling && at < deadline {
		blocker := fmt.Sprintf("node is cooling down until %d", deadline)
		return nodeEvaluation{
			reason:       "node is in the post-failure cooldown period",
			blockers:     []string{blocker},
			workloadPods: workloadPods,
			migratable:   migratable,
		}
	}

	if plan, open := p.openPlanForNodeLocked(nodeName); open {
		blocker := fmt.Sprintf("plan %s is %s", plan.ID, plan.State)
		return nodeEvaluation{
			reason:       "node already has an unfinished consolidation plan",
			blockers:     []string{blocker},
			workloadPods: workloadPods,
			migratable:   migratable,
		}
	}

	if len(localStorageBlockers) > 0 {
		return nodeEvaluation{
			reason:       "node hosts pods backed by local storage and cannot be consolidated",
			blockers:     localStorageBlockers,
			workloadPods: workloadPods,
			migratable:   migratable,
		}
	}

	if len(migratable) == 0 {
		return nodeEvaluation{
			candidate:    true,
			reason:       "node has no migratable workloads",
			workloadPods: workloadPods,
			migratable:   migratable,
		}
	}

	targets := p.placementTargetsLocked(nodeName)
	ok, blocker := packPods(migratable, targets)
	if !ok {
		return nodeEvaluation{
			reason:       "not all migratable pods fit on the remaining nodes",
			blockers:     []string{blocker},
			workloadPods: workloadPods,
			migratable:   migratable,
		}
	}

	return nodeEvaluation{
		candidate:    true,
		reason:       fmt.Sprintf("all %d migratable pods fit on the remaining nodes", len(migratable)),
		workloadPods: workloadPods,
		migratable:   migratable,
	}
}

func (p *NodeConsolidationPlanner) placementTargetsLocked(source string) []*placementTarget {
	targets := make([]*placementTarget, 0, len(p.nodes)-1)
	byName := make(map[string]*placementTarget, len(p.nodes)-1)
	for name, node := range p.nodes {
		if name == source {
			continue
		}
		target := &placementTarget{
			name:      name,
			labels:    node.Labels,
			taints:    node.Taints,
			capacity:  node.Capacity,
			remaining: cloneInt64Map(node.Capacity),
		}
		targets = append(targets, target)
		byName[name] = target
	}
	for _, pod := range p.pods {
		if pod.DaemonSet {
			continue
		}
		if target, exists := byName[pod.Node]; exists {
			subtractRequests(target.remaining, pod.Requests)
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].name < targets[j].name })
	return targets
}

func packPods(pods []Pod, targets []*placementTarget) (bool, string) {
	ordered := append([]Pod(nil), pods...)
	sort.SliceStable(ordered, func(i, j int) bool {
		leftTargets := feasibleTargetCount(ordered[i], targets)
		rightTargets := feasibleTargetCount(ordered[j], targets)
		if leftTargets != rightTargets {
			return leftTargets < rightTargets
		}
		leftDemand := requestWeight(ordered[i].Requests)
		rightDemand := requestWeight(ordered[j].Requests)
		if leftDemand != rightDemand {
			return leftDemand > rightDemand
		}
		if ordered[i].Namespace != ordered[j].Namespace {
			return ordered[i].Namespace < ordered[j].Namespace
		}
		return ordered[i].Name < ordered[j].Name
	})

	remaining := make([]map[string]int64, len(targets))
	for index, target := range targets {
		remaining[index] = cloneInt64Map(target.remaining)
	}

	blocker := ""
	for _, pod := range ordered {
		best := -1
		bestScore := 0.0
		for index, target := range targets {
			if !targetMatchesPod(target, pod) || !hasCapacity(remaining[index], pod.Requests) {
				continue
			}
			score := fitScore(target, remaining[index], pod.Requests)
			if best == -1 || score < bestScore || (score == bestScore && target.name < targets[best].name) {
				best = index
				bestScore = score
			}
		}
		if best == -1 {
			blocker = podPlacementBlocker(pod, targets)
			break
		}
		subtractRequests(remaining[best], pod.Requests)
	}
	if blocker == "" {
		return true, ""
	}

	// A small amount of backtracking avoids false negatives when a greedy
	// best-fit choice consumes a node needed by a later pod.
	if len(ordered) <= 20 {
		for index := range remaining {
			remaining[index] = cloneInt64Map(targets[index].remaining)
		}
		budget := 250000
		if packPodsBacktracking(ordered, targets, remaining, 0, &budget) {
			return true, ""
		}
	}
	return false, blocker
}

func packPodsBacktracking(pods []Pod, targets []*placementTarget, remaining []map[string]int64, index int, budget *int) bool {
	if index == len(pods) {
		return true
	}
	if *budget <= 0 {
		return false
	}
	*budget--

	pod := pods[index]
	type option struct {
		index int
		score float64
		name  string
	}
	options := make([]option, 0, len(targets))
	for targetIndex, target := range targets {
		if !targetMatchesPod(target, pod) || !hasCapacity(remaining[targetIndex], pod.Requests) {
			continue
		}
		options = append(options, option{
			index: targetIndex,
			score: fitScore(target, remaining[targetIndex], pod.Requests),
			name:  target.name,
		})
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].score != options[j].score {
			return options[i].score < options[j].score
		}
		return options[i].name < options[j].name
	})

	for _, option := range options {
		subtractRequests(remaining[option.index], pod.Requests)
		if packPodsBacktracking(pods, targets, remaining, index+1, budget) {
			return true
		}
		addRequests(remaining[option.index], pod.Requests)
	}
	return false
}

func feasibleTargetCount(pod Pod, targets []*placementTarget) int {
	count := 0
	for _, target := range targets {
		if targetMatchesPod(target, pod) {
			count++
		}
	}
	return count
}

func targetMatchesPod(target *placementTarget, pod Pod) bool {
	if !selectorMatches(pod.Selector, target.labels) {
		return false
	}
	return toleratesAll(pod.Tolerations, target.taints)
}

func selectorMatches(selector, labels map[string]string) bool {
	for key, value := range selector {
		labelValue, exists := labels[key]
		if !exists || labelValue != value {
			return false
		}
	}
	return true
}

func toleratesAll(tolerations []Toleration, taints []Taint) bool {
	for _, taint := range taints {
		if !strings.EqualFold(taint.Effect, "NoSchedule") {
			continue
		}
		covered := false
		for _, toleration := range tolerations {
			if tolerationCovers(toleration, taint) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func tolerationCovers(toleration Toleration, taint Taint) bool {
	if toleration.Effect != "" && !strings.EqualFold(toleration.Effect, taint.Effect) {
		return false
	}
	operator := toleration.Operator
	if strings.EqualFold(operator, "Exists") {
		return toleration.Key == "" || toleration.Key == taint.Key
	}
	return toleration.Key == taint.Key && toleration.Value == taint.Value
}

func hasCapacity(remaining map[string]int64, requests map[string]int64) bool {
	for resource, requested := range requests {
		if requested <= 0 {
			continue
		}
		if remaining[resource] < requested {
			return false
		}
	}
	return true
}

func subtractRequests(remaining map[string]int64, requests map[string]int64) {
	for resource, requested := range requests {
		if requested <= 0 {
			continue
		}
		current, exists := remaining[resource]
		if !exists || current <= requested {
			remaining[resource] = 0
			continue
		}
		remaining[resource] = current - requested
	}
}

func addRequests(remaining map[string]int64, requests map[string]int64) {
	for resource, requested := range requests {
		if requested <= 0 {
			continue
		}
		remaining[resource] += requested
	}
}

func fitScore(target *placementTarget, remaining map[string]int64, requests map[string]int64) float64 {
	score := 0.0
	for _, resource := range sortedKeys(requests) {
		requested := requests[resource]
		if requested <= 0 {
			continue
		}
		capacity := target.capacity[resource]
		if capacity <= 0 {
			capacity = 1
		}
		score += float64(remaining[resource]-requested) / float64(capacity)
	}
	return score
}

func requestWeight(requests map[string]int64) float64 {
	weight := 0.0
	for _, resource := range sortedKeys(requests) {
		requested := requests[resource]
		if requested > 0 {
			weight += float64(requested)
		}
	}
	return weight
}

func podPlacementBlocker(pod Pod, targets []*placementTarget) string {
	if len(targets) == 0 {
		return fmt.Sprintf("pod %s/%s cannot be placed: there are no remaining nodes", pod.Namespace, pod.Name)
	}

	selectorMatchesAny := false
	taintMatchesAny := false
	for _, target := range targets {
		if !selectorMatches(pod.Selector, target.labels) {
			continue
		}
		selectorMatchesAny = true
		if toleratesAll(pod.Tolerations, target.taints) {
			taintMatchesAny = true
			break
		}
	}
	switch {
	case !selectorMatchesAny:
		return fmt.Sprintf("pod %s/%s cannot be placed: its selector matches no remaining node", pod.Namespace, pod.Name)
	case !taintMatchesAny:
		return fmt.Sprintf("pod %s/%s cannot be placed: no matching node tolerates its taints", pod.Namespace, pod.Name)
	default:
		return fmt.Sprintf("pod %s/%s cannot be placed: remaining node capacity is insufficient", pod.Namespace, pod.Name)
	}
}

func (p *NodeConsolidationPlanner) pdbAllowsLocked(pod Pod) (bool, string) {
	keys := sortedKeys(p.pdbs)
	for _, key := range keys {
		pdb := p.pdbs[key]
		if pdb.Namespace != "" && pdb.Namespace != pod.Namespace {
			continue
		}
		if !selectorMatches(pdb.Selector, pod.Labels) {
			continue
		}

		healthy := 0
		for _, candidate := range p.pods {
			if !candidate.Healthy {
				continue
			}
			if pdb.Namespace != "" && pdb.Namespace != candidate.Namespace {
				continue
			}
			if selectorMatches(pdb.Selector, candidate.Labels) {
				healthy++
			}
		}

		healthyAfter := healthy
		if pod.Healthy {
			healthyAfter--
		}
		if healthyAfter < pdb.MinAvailable {
			return false, fmt.Sprintf("pdb %s/%s has %d healthy replicas; eviction would leave %d, below minAvailable %d", pdb.Namespace, pdb.Name, healthy, healthyAfter, pdb.MinAvailable)
		}
	}
	return true, ""
}

func (p *NodeConsolidationPlanner) openPlanForNodeLocked(node string) (Plan, bool) {
	for _, plan := range p.plans {
		if plan.Node == node && isOpenPlanState(plan.State) {
			return plan, true
		}
	}
	return Plan{}, false
}

func (p *NodeConsolidationPlanner) nextPlanIDLocked() string {
	for {
		p.planSeq++
		if p.planSeq <= 0 {
			p.planSeq = 1
		}
		id := fmt.Sprintf("plan-%d", p.planSeq)
		if _, exists := p.plans[id]; !exists {
			return id
		}
	}
}

func (p *NodeConsolidationPlanner) markCooldownLocked(node string, base int64) {
	if p.cooldown <= 0 {
		delete(p.cooldowns, node)
		return
	}
	p.cooldowns[node] = addDurationAt(base, p.cooldown)
}

func addDurationAt(base int64, duration time.Duration) int64 {
	if duration <= 0 {
		return base
	}
	if base >= 1_000_000_000_000_000 || base <= -1_000_000_000_000_000 {
		return saturatingAdd(base, int64(duration))
	}
	if base >= 100_000_000_000 || base <= -100_000_000_000 {
		milliseconds := int64(duration / time.Millisecond)
		if duration%time.Millisecond != 0 {
			milliseconds++
		}
		return saturatingAdd(base, milliseconds)
	}
	seconds := int64(duration / time.Second)
	if duration%time.Second != 0 {
		seconds++
	}
	return saturatingAdd(base, seconds)
}

func saturatingAdd(left, right int64) int64 {
	const maxInt64 = int64(^uint64(0) >> 1)
	const minInt64 = -maxInt64 - 1
	if right > 0 && left > maxInt64-right {
		return maxInt64
	}
	if right < 0 && left < minInt64-right {
		return minInt64
	}
	return left + right
}

func validPlanState(state string) bool {
	switch state {
	case PlanPending, PlanApproved, PlanCompleted, PlanPaused, PlanAborted:
		return true
	default:
		return false
	}
}

func isOpenPlanState(state string) bool {
	switch state {
	case PlanPending, PlanApproved, PlanPaused:
		return true
	default:
		return false
	}
}

func planSequence(id string) (int64, bool) {
	if !strings.HasPrefix(id, "plan-") {
		return 0, false
	}
	sequence, err := strconv.ParseInt(strings.TrimPrefix(id, "plan-"), 10, 64)
	return sequence, err == nil && sequence > 0
}

func podIdentity(namespace, name string) string {
	return namespace + "\x00" + name
}

func pdbIdentity(namespace, name string) string {
	return namespace + "\x00" + name
}

func cloneInt64Map(source map[string]int64) map[string]int64 {
	if source == nil {
		return nil
	}
	cloned := make(map[string]int64, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func cloneStringMap(source map[string]string) map[string]string {
	if source == nil {
		return nil
	}
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func cloneTaints(source []Taint) []Taint {
	if source == nil {
		return nil
	}
	return append(make([]Taint, 0, len(source)), source...)
}

func cloneTolerations(source []Toleration) []Toleration {
	if source == nil {
		return nil
	}
	return append(make([]Toleration, 0, len(source)), source...)
}

func cloneNode(node Node) Node {
	return Node{
		Name:     node.Name,
		Capacity: cloneInt64Map(node.Capacity),
		Labels:   cloneStringMap(node.Labels),
		Taints:   cloneTaints(node.Taints),
	}
}

func clonePod(pod Pod) Pod {
	return Pod{
		Namespace:    pod.Namespace,
		Name:         pod.Name,
		Node:         pod.Node,
		Requests:     cloneInt64Map(pod.Requests),
		Priority:     pod.Priority,
		Labels:       cloneStringMap(pod.Labels),
		Selector:     cloneStringMap(pod.Selector),
		Tolerations:  cloneTolerations(pod.Tolerations),
		LocalStorage: pod.LocalStorage,
		DaemonSet:    pod.DaemonSet,
		Healthy:      pod.Healthy,
	}
}

func clonePDB(pdb PDB) PDB {
	return PDB{
		Namespace:    pdb.Namespace,
		Name:         pdb.Name,
		MinAvailable: pdb.MinAvailable,
		Selector:     cloneStringMap(pdb.Selector),
	}
}

func clonePlan(plan Plan) Plan {
	var steps []Step
	if plan.Steps != nil {
		steps = append(make([]Step, 0, len(plan.Steps)), plan.Steps...)
	}
	return Plan{
		ID:        plan.ID,
		Node:      plan.Node,
		Steps:     steps,
		State:     plan.State,
		CreatedAt: plan.CreatedAt,
	}
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
