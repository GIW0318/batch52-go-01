package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPolicy    = errors.New("invalid policy")
	ErrInvalidDirection = errors.New("direction must be ingress or egress")
	ErrInvalidRule      = errors.New("invalid rule")
	ErrInvalidPortRule  = errors.New("invalid port rule")
	ErrPolicyExists     = errors.New("policy already registered")
	ErrPolicyNotFound   = errors.New("policy not found")

	ErrInvalidSelector   = errors.New("selector must carry at least one label")
	ErrInvalidNamespace  = errors.New("invalid namespace")
	ErrDuplicateWorkload = errors.New("duplicate workload in namespace")
	ErrWorkloadNotFound  = errors.New("workload not found")

	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

const (
	DirectionIngress = "ingress"
	DirectionEgress  = "egress"

	ProtocolTCP = "tcp"
	ProtocolUDP = "udp"
)

// Selector matches workload labels.
type Selector struct {
	MatchLabels map[string]string
}

// Workload is one addressable pod set inside a namespace.
type Workload struct {
	Name      string
	Namespace string
	Labels    map[string]string
	Ports     map[string]int
}

// Namespace groups the workloads policies refer to.
type Namespace struct {
	Name      string
	Workloads []Workload
}

// Peer is one allowed source or destination in a rule.
type Peer struct {
	Selector Selector
	CIDR     string
	Except   []string
}

// PortRule restricts a rule to one port or named port.
type PortRule struct {
	Port     int
	Name     string
	Protocol string
}

// Rule is one ingress or egress allow rule.
type Rule struct {
	Peers []Peer
	Ports []PortRule
}

// Policy is one network policy declaration.
type Policy struct {
	ID          string
	Namespace   string
	Direction   string
	PodSelector Selector
	Ingress     []Rule
	Egress      []Rule
}

// Flow is one connection attempt to judge.
type Flow struct {
	SrcNamespace string
	SrcWorkload  string
	DstNamespace string
	DstWorkload  string
	Direction    string
	Protocol     string
	Port         int
}

// Verdict is the decision for one flow.
type Verdict struct {
	Allowed   bool
	PolicyID  string
	RuleIndex int
}

// Match records one policy rule that allowed a flow.
type Match struct {
	PolicyID  string
	Direction string
	RuleIndex int
}

// Stats summarises the evaluator state.
type Stats struct {
	Policies           int
	Workloads          int
	DefaultDenyIngress bool
	DefaultDenyEgress  bool
}

// EvaluatorConfig carries the default deny switches.
type EvaluatorConfig struct {
	DefaultDenyIngress bool
	DefaultDenyEgress  bool
}

type NetworkPolicyEvaluator struct {
	cfg EvaluatorConfig
}

func NewNetworkPolicyEvaluator(cfg EvaluatorConfig) *NetworkPolicyEvaluator {
	return &NetworkPolicyEvaluator{cfg: cfg}
}

func (e *NetworkPolicyEvaluator) AddPolicy(p Policy) error {
	return errNotImplemented
}

func (e *NetworkPolicyEvaluator) RemovePolicy(id string) error {
	return errNotImplemented
}

func (e *NetworkPolicyEvaluator) Validate(p Policy) error {
	return errNotImplemented
}

func (e *NetworkPolicyEvaluator) Evaluate(flow Flow) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (e *NetworkPolicyEvaluator) Explain(flow Flow) []Match {
	return nil
}

func (e *NetworkPolicyEvaluator) ResolveSelector(sel Selector) ([]string, error) {
	return nil, errNotImplemented
}

func (e *NetworkPolicyEvaluator) SetNamespace(ns Namespace) error {
	return errNotImplemented
}

func (e *NetworkPolicyEvaluator) SetDefaultDeny(direction string, on bool) error {
	return errNotImplemented
}

func (e *NetworkPolicyEvaluator) Stats() Stats {
	return Stats{}
}

func (e *NetworkPolicyEvaluator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *NetworkPolicyEvaluator) Restore(data []byte) error {
	return errNotImplemented
}
