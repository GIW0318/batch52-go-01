package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
)

var (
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

	ErrBadSnapshot   = errors.New("malformed snapshot payload")
	ErrLimitExceeded = errors.New("resource limit exceeded")
)

const (
	DirectionIngress = "ingress"
	DirectionEgress  = "egress"

	ProtocolTCP = "tcp"
	ProtocolUDP = "udp"

	MaxRulesPerPolicy        = 1024
	MaxPeersPerRule          = 1024
	MaxWorkloadsPerNamespace = 10000

	snapshotFormat  = "network-policy-evaluator"
	snapshotVersion = 1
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

type evaluatorState struct {
	policies           map[string]Policy
	namespaces         map[string]Namespace
	defaultDenyIngress bool
	defaultDenyEgress  bool
}

type NetworkPolicyEvaluator struct {
	mu    sync.RWMutex
	state evaluatorState
}

func NewNetworkPolicyEvaluator(cfg EvaluatorConfig) *NetworkPolicyEvaluator {
	return &NetworkPolicyEvaluator{
		state: evaluatorState{
			policies:           make(map[string]Policy),
			namespaces:         make(map[string]Namespace),
			defaultDenyIngress: cfg.DefaultDenyIngress,
			defaultDenyEgress:  cfg.DefaultDenyEgress,
		},
	}
}

func (e *NetworkPolicyEvaluator) AddPolicy(p Policy) error {
	candidate := clonePolicy(p)
	if err := validatePolicy(candidate); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.state.policies[candidate.ID]; exists {
		return ErrPolicyExists
	}
	e.state.policies[candidate.ID] = candidate
	return nil
}

func (e *NetworkPolicyEvaluator) RemovePolicy(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.state.policies[id]; !exists {
		return ErrPolicyNotFound
	}
	delete(e.state.policies, id)
	return nil
}

func (e *NetworkPolicyEvaluator) Validate(p Policy) error {
	return validatePolicy(p)
}

func (e *NetworkPolicyEvaluator) Evaluate(flow Flow) (Verdict, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	src, dst, err := e.resolveFlowLocked(flow)
	if err != nil {
		return Verdict{}, err
	}

	matches := e.matchesLocked(flow, src, dst)
	if len(matches) > 0 {
		return Verdict{
			Allowed:   true,
			PolicyID:  matches[0].PolicyID,
			RuleIndex: matches[0].RuleIndex,
		}, nil
	}

	deny := e.state.defaultDenyIngress
	if flow.Direction == DirectionEgress {
		deny = e.state.defaultDenyEgress
	}
	return Verdict{Allowed: !deny}, nil
}

func (e *NetworkPolicyEvaluator) Explain(flow Flow) []Match {
	e.mu.RLock()
	defer e.mu.RUnlock()

	src, dst, err := e.resolveFlowLocked(flow)
	if err != nil {
		return nil
	}
	return e.matchesLocked(flow, src, dst)
}

func (e *NetworkPolicyEvaluator) ResolveSelector(sel Selector) ([]string, error) {
	if !selectorHasLabels(sel) {
		return nil, ErrInvalidSelector
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	resolved := make([]string, 0)
	for _, ns := range e.state.namespaces {
		for _, workload := range ns.Workloads {
			if selectorMatches(sel, workload) {
				resolved = append(resolved, ns.Name+"/"+workload.Name)
			}
		}
	}
	sort.Strings(resolved)
	return resolved, nil
}

func (e *NetworkPolicyEvaluator) SetNamespace(ns Namespace) error {
	normalized, err := normalizeNamespace(ns)
	if err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.state.namespaces[normalized.Name] = normalized
	return nil
}

func (e *NetworkPolicyEvaluator) SetDefaultDeny(direction string, on bool) error {
	if !validDirection(direction) {
		return ErrInvalidDirection
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if direction == DirectionIngress {
		e.state.defaultDenyIngress = on
	} else {
		e.state.defaultDenyEgress = on
	}
	return nil
}

func (e *NetworkPolicyEvaluator) Stats() Stats {
	e.mu.RLock()
	defer e.mu.RUnlock()

	workloads := 0
	for _, ns := range e.state.namespaces {
		workloads += len(ns.Workloads)
	}
	return Stats{
		Policies:           len(e.state.policies),
		Workloads:          workloads,
		DefaultDenyIngress: e.state.defaultDenyIngress,
		DefaultDenyEgress:  e.state.defaultDenyEgress,
	}
}

type snapshotEnvelope struct {
	Format   string `json:"format"`
	Version  int    `json:"version"`
	Payload  []byte `json:"payload"`
	Checksum string `json:"checksum"`
}

type snapshotPayload struct {
	Version            int         `json:"version"`
	Policies           []Policy    `json:"policies"`
	Namespaces         []Namespace `json:"namespaces"`
	DefaultDenyIngress bool        `json:"default_deny_ingress"`
	DefaultDenyEgress  bool        `json:"default_deny_egress"`
}

func (e *NetworkPolicyEvaluator) Snapshot() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	payload := snapshotPayload{
		Version:            snapshotVersion,
		Policies:           make([]Policy, 0, len(e.state.policies)),
		Namespaces:         make([]Namespace, 0, len(e.state.namespaces)),
		DefaultDenyIngress: e.state.defaultDenyIngress,
		DefaultDenyEgress:  e.state.defaultDenyEgress,
	}
	for _, id := range sortedPolicyIDs(e.state.policies) {
		payload.Policies = append(payload.Policies, e.state.policies[id])
	}
	for _, name := range sortedNamespaceNames(e.state.namespaces) {
		payload.Namespaces = append(payload.Namespaces, e.state.namespaces[name])
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded)
	result, err := json.Marshal(snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Payload:  encoded,
		Checksum: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (e *NetworkPolicyEvaluator) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := decodeStrictJSON(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	next := evaluatorState{
		policies:           make(map[string]Policy, len(payload.Policies)),
		namespaces:         make(map[string]Namespace, len(payload.Namespaces)),
		defaultDenyIngress: payload.DefaultDenyIngress,
		defaultDenyEgress:  payload.DefaultDenyEgress,
	}
	for _, ns := range payload.Namespaces {
		normalized, err := normalizeNamespace(ns)
		if err != nil {
			return ErrBadSnapshot
		}
		if _, exists := next.namespaces[normalized.Name]; exists {
			return ErrBadSnapshot
		}
		next.namespaces[normalized.Name] = normalized
	}
	for _, policy := range payload.Policies {
		if err := validatePolicy(policy); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := next.policies[policy.ID]; exists {
			return ErrBadSnapshot
		}
		next.policies[policy.ID] = clonePolicy(policy)
	}

	e.mu.Lock()
	e.state = next
	e.mu.Unlock()
	return nil
}

func (e *NetworkPolicyEvaluator) resolveFlowLocked(flow Flow) (Workload, Workload, error) {
	if !validDirection(flow.Direction) {
		return Workload{}, Workload{}, ErrInvalidDirection
	}

	src, srcFound := e.findWorkloadLocked(flow.SrcNamespace, flow.SrcWorkload)
	dst, dstFound := e.findWorkloadLocked(flow.DstNamespace, flow.DstWorkload)

	if flow.Direction == DirectionIngress {
		if !dstFound {
			return Workload{}, Workload{}, ErrWorkloadNotFound
		}
		if !srcFound {
			if !isIPLiteral(flow.SrcWorkload) {
				return Workload{}, Workload{}, ErrWorkloadNotFound
			}
			src = Workload{Name: flow.SrcWorkload, Namespace: flow.SrcNamespace}
		}
	} else {
		if !srcFound {
			return Workload{}, Workload{}, ErrWorkloadNotFound
		}
		if !dstFound {
			if !isIPLiteral(flow.DstWorkload) {
				return Workload{}, Workload{}, ErrWorkloadNotFound
			}
			dst = Workload{Name: flow.DstWorkload, Namespace: flow.DstNamespace}
		}
	}
	return src, dst, nil
}

func (e *NetworkPolicyEvaluator) findWorkloadLocked(namespace, name string) (Workload, bool) {
	ns, exists := e.state.namespaces[namespace]
	if !exists {
		return Workload{}, false
	}
	for _, workload := range ns.Workloads {
		if workload.Name == name {
			return workload, true
		}
	}
	return Workload{}, false
}

func (e *NetworkPolicyEvaluator) matchesLocked(flow Flow, src, dst Workload) []Match {
	matches := make([]Match, 0)
	for _, id := range sortedPolicyIDs(e.state.policies) {
		policy := e.state.policies[id]
		if policy.Direction != flow.Direction {
			continue
		}

		var rules []Rule
		var peerWorkload Workload
		if flow.Direction == DirectionIngress {
			if dst.Namespace != policy.Namespace || !selectorMatches(policy.PodSelector, dst) {
				continue
			}
			rules = policy.Ingress
			peerWorkload = src
		} else {
			if src.Namespace != policy.Namespace || !selectorMatches(policy.PodSelector, src) {
				continue
			}
			rules = policy.Egress
			peerWorkload = dst
		}

		for index, rule := range rules {
			if ruleMatches(rule, peerWorkload, dst, flow) {
				matches = append(matches, Match{
					PolicyID:  policy.ID,
					Direction: policy.Direction,
					RuleIndex: index,
				})
			}
		}
	}
	return matches
}

func validatePolicy(policy Policy) error {
	if strings.TrimSpace(policy.ID) == "" {
		return ErrInvalidPolicy
	}
	if !validDirection(policy.Direction) {
		return ErrInvalidDirection
	}
	if strings.TrimSpace(policy.Namespace) == "" {
		return ErrInvalidPolicy
	}
	if !selectorHasLabels(policy.PodSelector) {
		return ErrInvalidSelector
	}
	if len(policy.Ingress)+len(policy.Egress) > MaxRulesPerPolicy {
		return fmt.Errorf("%w: %w", ErrInvalidPolicy, ErrLimitExceeded)
	}

	rules := policy.Ingress
	if policy.Direction == DirectionEgress {
		rules = policy.Egress
	}
	if len(rules) == 0 {
		return ErrInvalidPolicy
	}
	for _, rule := range rules {
		if len(rule.Peers) == 0 {
			return ErrInvalidRule
		}
		if len(rule.Peers) > MaxPeersPerRule {
			return fmt.Errorf("%w: %w", ErrInvalidRule, ErrLimitExceeded)
		}
		for _, peer := range rule.Peers {
			if err := validatePeer(peer); err != nil {
				return err
			}
		}
		for _, port := range rule.Ports {
			if err := validatePortRule(port); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePeer(peer Peer) error {
	if peer.CIDR == "" {
		if !selectorHasLabels(peer.Selector) {
			return fmt.Errorf("%w: %w", ErrInvalidRule, ErrInvalidSelector)
		}
		return nil
	}

	_, allowed, err := net.ParseCIDR(peer.CIDR)
	if err != nil {
		return fmt.Errorf("%w: invalid peer CIDR", ErrInvalidRule)
	}
	if len(peer.Selector.MatchLabels) > 0 && !selectorHasLabels(peer.Selector) {
		return ErrInvalidSelector
	}
	for _, excluded := range peer.Except {
		_, except, err := net.ParseCIDR(excluded)
		if err != nil {
			return fmt.Errorf("%w: invalid excluded CIDR", ErrInvalidRule)
		}
		if !cidrContains(allowed, except) {
			return fmt.Errorf("%w: excluded CIDR is outside peer CIDR", ErrInvalidRule)
		}
	}
	return nil
}

func validatePortRule(port PortRule) error {
	if port.Protocol != ProtocolTCP && port.Protocol != ProtocolUDP {
		return ErrInvalidPortRule
	}
	if strings.TrimSpace(port.Name) == "" {
		if port.Port < 1 || port.Port > 65535 {
			return ErrInvalidPortRule
		}
		return nil
	}
	if port.Port != 0 && (port.Port < 1 || port.Port > 65535) {
		return ErrInvalidPortRule
	}
	return nil
}

func normalizeNamespace(ns Namespace) (Namespace, error) {
	name := strings.TrimSpace(ns.Name)
	if name == "" {
		return Namespace{}, ErrInvalidNamespace
	}
	if len(ns.Workloads) > MaxWorkloadsPerNamespace {
		return Namespace{}, fmt.Errorf("%w: %w", ErrInvalidNamespace, ErrLimitExceeded)
	}

	result := Namespace{
		Name:      name,
		Workloads: make([]Workload, 0, len(ns.Workloads)),
	}
	seen := make(map[string]struct{}, len(ns.Workloads))
	for _, workload := range ns.Workloads {
		workloadName := strings.TrimSpace(workload.Name)
		if workloadName == "" {
			return Namespace{}, ErrInvalidNamespace
		}
		if _, exists := seen[workloadName]; exists {
			return Namespace{}, ErrDuplicateWorkload
		}
		seen[workloadName] = struct{}{}
		workload.Name = workloadName
		workload.Namespace = name
		result.Workloads = append(result.Workloads, cloneWorkload(workload))
	}
	return result, nil
}

func ruleMatches(rule Rule, peerWorkload, target Workload, flow Flow) bool {
	peerMatched := false
	for _, peer := range rule.Peers {
		if peerMatches(peer, peerWorkload) {
			peerMatched = true
			break
		}
	}
	if !peerMatched {
		return false
	}
	if len(rule.Ports) == 0 {
		return true
	}

	for _, port := range rule.Ports {
		if !strings.EqualFold(flow.Protocol, port.Protocol) {
			continue
		}
		if strings.TrimSpace(port.Name) != "" {
			resolved, exists := target.Ports[port.Name]
			if exists && resolved == flow.Port {
				return true
			}
			continue
		}
		if port.Port == flow.Port {
			return true
		}
	}
	return false
}

func peerMatches(peer Peer, workload Workload) bool {
	if len(peer.Selector.MatchLabels) > 0 && selectorMatches(peer.Selector, workload) {
		return true
	}
	if peer.CIDR == "" {
		return false
	}

	_, allowed, err := net.ParseCIDR(peer.CIDR)
	if err != nil {
		return false
	}
	except := make([]*net.IPNet, 0, len(peer.Except))
	for _, excluded := range peer.Except {
		if _, network, err := net.ParseCIDR(excluded); err == nil {
			except = append(except, network)
		}
	}

	for _, address := range workloadAddresses(workload) {
		if !allowed.Contains(address) {
			continue
		}
		excluded := false
		for _, network := range except {
			if network.Contains(address) {
				excluded = true
				break
			}
		}
		if !excluded {
			return true
		}
	}
	return false
}

func workloadAddresses(workload Workload) []net.IP {
	addresses := make([]net.IP, 0, 2)
	if address := net.ParseIP(workload.Name); address != nil {
		addresses = append(addresses, address)
	}
	for key, value := range workload.Labels {
		normalized := strings.ToLower(key)
		if !strings.Contains(normalized, "ip") && !strings.Contains(normalized, "addr") {
			continue
		}
		if address := net.ParseIP(value); address != nil {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

func selectorMatches(selector Selector, workload Workload) bool {
	if !selectorHasLabels(selector) {
		return false
	}
	for key, value := range selector.MatchLabels {
		actual, exists := workload.Labels[key]
		if !exists || actual != value {
			return false
		}
	}
	return true
}

func selectorHasLabels(selector Selector) bool {
	return len(selector.MatchLabels) > 0
}

func validDirection(direction string) bool {
	return direction == DirectionIngress || direction == DirectionEgress
}

func cidrContains(outer, inner *net.IPNet) bool {
	outerOnes, outerBits := outer.Mask.Size()
	innerOnes, innerBits := inner.Mask.Size()
	if outerOnes < 0 || innerOnes < 0 || outerBits != innerBits {
		return false
	}
	return innerOnes >= outerOnes && outer.Contains(inner.IP)
}

func isIPLiteral(value string) bool {
	return net.ParseIP(value) != nil
}

func sortedPolicyIDs(policies map[string]Policy) []string {
	ids := make([]string, 0, len(policies))
	for id := range policies {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedNamespaceNames(namespaces map[string]Namespace) []string {
	names := make([]string, 0, len(namespaces))
	for name := range namespaces {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func clonePolicy(policy Policy) Policy {
	cloned := Policy{
		ID:        policy.ID,
		Namespace: policy.Namespace,
		Direction: policy.Direction,
		PodSelector: Selector{
			MatchLabels: cloneStringMap(policy.PodSelector.MatchLabels),
		},
		Ingress: cloneRules(policy.Ingress),
		Egress:  cloneRules(policy.Egress),
	}
	return cloned
}

func cloneRules(rules []Rule) []Rule {
	if rules == nil {
		return nil
	}
	cloned := make([]Rule, len(rules))
	for index, rule := range rules {
		cloned[index] = Rule{
			Peers: make([]Peer, len(rule.Peers)),
			Ports: make([]PortRule, len(rule.Ports)),
		}
		for peerIndex, peer := range rule.Peers {
			cloned[index].Peers[peerIndex] = Peer{
				Selector: Selector{MatchLabels: cloneStringMap(peer.Selector.MatchLabels)},
				CIDR:     peer.CIDR,
				Except:   append([]string(nil), peer.Except...),
			}
		}
		copy(cloned[index].Ports, rule.Ports)
	}
	return cloned
}

func cloneWorkload(workload Workload) Workload {
	return Workload{
		Name:      workload.Name,
		Namespace: workload.Namespace,
		Labels:    cloneStringMap(workload.Labels),
		Ports:     cloneIntMap(workload.Ports),
	}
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

func cloneIntMap(source map[string]int) map[string]int {
	if source == nil {
		return nil
	}
	cloned := make(map[string]int, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}
