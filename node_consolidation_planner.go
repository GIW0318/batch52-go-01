package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	cooldown time.Duration
}

func NewNodeConsolidationPlanner() *NodeConsolidationPlanner {
	return &NodeConsolidationPlanner{}
}

func (p *NodeConsolidationPlanner) ObserveNode(n Node) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) ObservePod(pod Pod) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) Candidates(at int64) ([]Candidate, error) {
	return nil, errNotImplemented
}

func (p *NodeConsolidationPlanner) Plan(node string, at int64) (Plan, error) {
	return Plan{}, errNotImplemented
}

func (p *NodeConsolidationPlanner) Approve(planID string) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) Drain(planID string) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) Abort(planID string) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) SetPDB(pdb PDB) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) SetCooldown(d time.Duration) error {
	return errNotImplemented
}

func (p *NodeConsolidationPlanner) Explain(node string) (Report, error) {
	return Report{}, errNotImplemented
}

func (p *NodeConsolidationPlanner) PlanState(planID string) (Plan, error) {
	return Plan{}, errNotImplemented
}

func (p *NodeConsolidationPlanner) Events() []Event {
	return nil
}

func (p *NodeConsolidationPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *NodeConsolidationPlanner) Restore(data []byte) error {
	return errNotImplemented
}
