package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrClusterNameBlank       = errors.New("cluster name is blank")
	ErrClusterExists          = errors.New("cluster already registered")
	ErrClusterLimit           = errors.New("cluster limit reached")
	ErrUnknownCluster         = errors.New("cluster not registered")
	ErrPlacementResourceBlank = errors.New("placement resource name is blank")
	ErrInvalidRegion          = errors.New("placement region is blank")
	ErrResourceNameBlank      = errors.New("resource name is blank")
	ErrResourceKindBlank      = errors.New("resource kind is blank")
	ErrNoPlacement            = errors.New("resource has no placement policy")
	ErrNoTargets              = errors.New("placement matched no member cluster")
	ErrTooManyTargets         = errors.New("placement exceeds the target limit")
	ErrUnknownResource        = errors.New("resource is not propagated")
	ErrUnknownDelivery        = errors.New("delivery does not exist")
	ErrStaleGeneration        = errors.New("ack generation is behind the current generation")
	ErrFutureGeneration       = errors.New("ack generation is ahead of the current generation")
	ErrRetryLimit             = errors.New("delivery retry limit reached")
	ErrNotPending             = errors.New("delivery is not pending")
	ErrOverrideTooLarge       = errors.New("override patch exceeds the field limit")
	ErrHasDependents          = errors.New("resource is still required by another resource")
	ErrUnknownPolicy          = errors.New("unknown conflict policy")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

const (
	// MaxClusters caps the member clusters held by one controller.
	MaxClusters = 64
	// MaxTargets caps the member clusters targeted by one resource.
	MaxTargets = 32
	// MaxRetries caps the manual retries of one delivery.
	MaxRetries = 3
	// MaxOverrideFields caps the fields in one per-cluster override.
	MaxOverrideFields = 16

	snapshotVersion = 1
)

// Delivery phases reported by Status.
const (
	PhasePending   = "pending"
	PhaseSynced    = "synced"
	PhaseDeleting  = "deleting"
	PhaseSuspended = "suspended"
)

// Policy selects how member side drift is reconciled.
type Policy string

const (
	PolicyPrimary Policy = "primary"
	PolicyRemote  Policy = "remote"
	PolicyManual  Policy = "manual"
)

// Cluster is one member cluster.
type Cluster struct {
	Name      string
	Region    string
	Labels    map[string]string
	Reachable bool
}

// Placement selects member clusters for one resource.
type Placement struct {
	Resource    string
	MatchLabels map[string]string
	Regions     []string
	Affinity    map[string]string
}

// Resource is the primary cluster payload to propagate.
type Resource struct {
	Name     string
	Kind     string
	Spec     map[string]string
	Requires []string
}

// Patch is a per-cluster override for one resource.
type Patch struct {
	Resource string
	Fields   map[string]string
}

// Delivery is the per-cluster state of one propagated resource.
type Delivery struct {
	Cluster    string
	Resource   string
	Generation int64
	Phase      string
	Content    map[string]string
}

// ClusterStatus is the externally visible delivery state of one cluster.
type ClusterStatus struct {
	Cluster    string
	Phase      string
	Generation int64
	AckedGen   int64
	Conflict   string
}

type deliveryState struct {
	cluster    string
	resource   string
	generation int64
	ackedGen   int64
	phase      string
	content    map[string]string
	retries    int
	conflict   string
}

type resourceState struct {
	name                  string
	kind                  string
	spec                  map[string]string
	requires              []string
	generation            int64
	fingerprint           string
	remoteBaseFingerprint string
	deleting              bool
	deliveries            map[string]*deliveryState
	overrides             map[string]map[string]string
}

type generationRecord struct {
	generation  int64
	fingerprint string
}

// FederatedPropagationController propagates resources to member clusters.
type FederatedPropagationController struct {
	mu sync.Mutex

	clusters   map[string]Cluster
	placements map[string]Placement
	resources  map[string]*resourceState
	history    map[string]generationRecord
	policy     Policy
}

func NewFederatedPropagationController() *FederatedPropagationController {
	c := &FederatedPropagationController{}
	c.initLocked()
	return c
}

func (c *FederatedPropagationController) initLocked() {
	if c.clusters == nil {
		c.clusters = make(map[string]Cluster)
	}
	if c.placements == nil {
		c.placements = make(map[string]Placement)
	}
	if c.resources == nil {
		c.resources = make(map[string]*resourceState)
	}
	if c.history == nil {
		c.history = make(map[string]generationRecord)
	}
	if c.policy == "" {
		c.policy = PolicyPrimary
	}
}

func (c *FederatedPropagationController) AddCluster(cluster Cluster) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	if strings.TrimSpace(cluster.Name) == "" {
		return ErrClusterNameBlank
	}
	if _, exists := c.clusters[cluster.Name]; exists {
		return ErrClusterExists
	}
	if len(c.clusters) >= MaxClusters {
		return ErrClusterLimit
	}

	cluster.Labels = cloneStringMap(cluster.Labels)
	c.clusters[cluster.Name] = cluster
	return nil
}

func (c *FederatedPropagationController) SetPlacement(p Placement) error {
	if strings.TrimSpace(p.Resource) == "" {
		return ErrPlacementResourceBlank
	}
	for _, region := range p.Regions {
		if strings.TrimSpace(region) == "" {
			return ErrInvalidRegion
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	p.MatchLabels = cloneStringMap(p.MatchLabels)
	p.Regions = cloneStringSlice(p.Regions)
	p.Affinity = cloneStringMap(p.Affinity)
	c.placements[p.Resource] = p
	return nil
}

func (c *FederatedPropagationController) Propagate(res Resource) ([]Delivery, error) {
	if strings.TrimSpace(res.Name) == "" {
		return nil, ErrResourceNameBlank
	}
	if strings.TrimSpace(res.Kind) == "" {
		return nil, ErrResourceKindBlank
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	placement, ok := c.placements[res.Name]
	if !ok {
		return nil, ErrNoPlacement
	}

	targets := make([]Cluster, 0)
	for _, cluster := range c.clusters {
		if placementMatches(placement, cluster) {
			targets = append(targets, cluster)
		}
	}
	if len(targets) == 0 {
		return nil, ErrNoTargets
	}
	if len(targets) > MaxTargets {
		return nil, ErrTooManyTargets
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].Name < targets[j].Name
	})

	incomingFingerprint := fingerprintResource(res.Kind, res.Spec, res.Requires)
	effectiveFingerprint := incomingFingerprint
	state, exists := c.resources[res.Name]
	keepStoredContent := false
	if exists && state.remoteBaseFingerprint != "" &&
		incomingFingerprint == state.remoteBaseFingerprint && state.fingerprint != incomingFingerprint {
		effectiveFingerprint = state.fingerprint
		keepStoredContent = true
	}
	nextGeneration := int64(1)
	if exists {
		nextGeneration = state.generation
		if state.fingerprint != effectiveFingerprint {
			nextGeneration++
		}
	} else if previous, seen := c.history[res.Name]; seen {
		nextGeneration = previous.generation
		if previous.fingerprint != effectiveFingerprint {
			nextGeneration++
		}
	}

	if !exists {
		state = &resourceState{
			name:       res.Name,
			deliveries: make(map[string]*deliveryState),
			overrides:  make(map[string]map[string]string),
		}
		c.resources[res.Name] = state
	}

	if !keepStoredContent {
		state.kind = res.Kind
		state.spec = cloneStringMap(res.Spec)
		state.requires = cloneStringSlice(res.Requires)
		state.remoteBaseFingerprint = ""
	}
	state.generation = nextGeneration
	state.fingerprint = effectiveFingerprint
	state.deleting = false

	previousDeliveries := state.deliveries
	nextDeliveries := make(map[string]*deliveryState, len(targets))
	result := make([]Delivery, 0, len(targets))
	for _, cluster := range targets {
		delivery, found := previousDeliveries[cluster.Name]
		if !found {
			delivery = &deliveryState{
				cluster:    cluster.Name,
				resource:   res.Name,
				generation: nextGeneration,
				phase:      PhasePending,
			}
		}

		content := mergeContent(state.spec, state.overrides[cluster.Name])
		generationChanged := delivery.generation != nextGeneration
		contentChanged := !found || !sameStringMap(delivery.content, content)

		delivery.cluster = cluster.Name
		delivery.resource = res.Name
		delivery.generation = nextGeneration
		delivery.content = content
		if generationChanged {
			delivery.retries = 0
		}
		switch delivery.phase {
		case PhaseSuspended:
		case PhaseDeleting:
			delivery.phase = PhasePending
		default:
			if contentChanged || generationChanged || delivery.phase == PhasePending || delivery.phase == "" {
				delivery.phase = PhasePending
			}
		}

		nextDeliveries[cluster.Name] = delivery
		result = append(result, Delivery{
			Cluster:    delivery.cluster,
			Resource:   delivery.resource,
			Generation: delivery.generation,
			Phase:      delivery.phase,
			Content:    cloneStringMap(delivery.content),
		})
	}
	state.deliveries = nextDeliveries
	c.history[res.Name] = generationRecord{
		generation:  nextGeneration,
		fingerprint: effectiveFingerprint,
	}

	return result, nil
}

func (c *FederatedPropagationController) Override(cluster string, patch Patch) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	if _, ok := c.clusters[cluster]; !ok {
		return ErrUnknownCluster
	}
	state, ok := c.resources[patch.Resource]
	if !ok {
		return ErrUnknownResource
	}
	if len(patch.Fields) > MaxOverrideFields {
		return ErrOverrideTooLarge
	}

	override := cloneStringMap(patch.Fields)
	state.overrides[cluster] = override

	if delivery, ok := state.deliveries[cluster]; ok {
		content := mergeContent(state.spec, override)
		if !sameStringMap(delivery.content, content) {
			delivery.content = content
			switch delivery.phase {
			case PhaseDeleting:
			case PhaseSuspended:
			default:
				delivery.phase = PhasePending
				delivery.retries = 0
			}
		}
	}
	return nil
}

func (c *FederatedPropagationController) Status(res string) ([]ClusterStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	state, ok := c.resources[res]
	if !ok {
		return nil, ErrUnknownResource
	}

	names := make([]string, 0, len(state.deliveries))
	for name := range state.deliveries {
		names = append(names, name)
	}
	sort.Strings(names)

	statuses := make([]ClusterStatus, 0, len(names))
	for _, name := range names {
		delivery := state.deliveries[name]
		phase := delivery.phase
		if state.deleting {
			phase = PhaseDeleting
		}
		statuses = append(statuses, ClusterStatus{
			Cluster:    delivery.cluster,
			Phase:      phase,
			Generation: delivery.generation,
			AckedGen:   delivery.ackedGen,
			Conflict:   delivery.conflict,
		})
	}
	return statuses, nil
}

func (c *FederatedPropagationController) Retry(cluster, res string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	state, ok := c.resources[res]
	if !ok {
		return ErrUnknownDelivery
	}
	delivery, ok := state.deliveries[cluster]
	if !ok {
		return ErrUnknownDelivery
	}
	if state.deleting || delivery.phase != PhasePending {
		return ErrNotPending
	}
	if delivery.retries >= MaxRetries {
		return ErrRetryLimit
	}
	delivery.retries++
	return nil
}

func (c *FederatedPropagationController) Remove(res string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	state, ok := c.resources[res]
	if !ok {
		return ErrUnknownResource
	}
	if state.deleting {
		return nil
	}

	for name, dependent := range c.resources {
		if name == res {
			continue
		}
		if containsString(dependent.requires, res) {
			return ErrHasDependents
		}
	}

	state.deleting = true
	for _, delivery := range state.deliveries {
		delivery.phase = PhaseDeleting
		delivery.ackedGen = 0
		delivery.retries = 0
	}
	if len(state.deliveries) == 0 {
		delete(c.resources, res)
	}
	return nil
}

func (c *FederatedPropagationController) Ack(cluster, res string, gen int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	state, ok := c.resources[res]
	if !ok {
		return ErrUnknownDelivery
	}
	delivery, ok := state.deliveries[cluster]
	if !ok {
		return ErrUnknownDelivery
	}
	if gen < delivery.generation {
		return ErrStaleGeneration
	}
	if gen > delivery.generation {
		return ErrFutureGeneration
	}

	delivery.ackedGen = gen
	if state.deleting {
		delivery.phase = PhaseDeleting
		for _, other := range state.deliveries {
			if other.ackedGen < other.generation {
				return nil
			}
		}
		delete(c.resources, res)
		return nil
	}

	delivery.phase = PhaseSynced
	return nil
}

func (c *FederatedPropagationController) SetConflictPolicy(p Policy) error {
	if !validPolicy(p) {
		return ErrUnknownPolicy
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	c.policy = p
	return nil
}

func (c *FederatedPropagationController) Drift(cluster, res string, fields map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	if _, ok := c.clusters[cluster]; !ok {
		return ErrUnknownCluster
	}
	state, ok := c.resources[res]
	if !ok {
		return ErrUnknownResource
	}
	delivery, ok := state.deliveries[cluster]
	if !ok {
		return ErrUnknownDelivery
	}
	if len(fields) == 0 {
		return nil
	}

	conflict := formatConflict(c.policy, fields)
	delivery.conflict = conflict

	switch c.policy {
	case PolicyRemote:
		nextSpec := mergeContent(state.spec, fields)
		if !sameStringMap(state.spec, nextSpec) {
			if state.remoteBaseFingerprint == "" {
				state.remoteBaseFingerprint = state.fingerprint
			}
			state.spec = nextSpec
			state.generation++
			state.fingerprint = fingerprintResource(state.kind, state.spec, state.requires)
			for _, current := range state.deliveries {
				current.generation = state.generation
				current.content = mergeContent(state.spec, state.overrides[current.cluster])
				current.retries = 0
				if current.phase != PhaseSuspended || current.cluster == cluster {
					current.phase = PhasePending
				}
			}
			c.history[res] = generationRecord{
				generation:  state.generation,
				fingerprint: state.fingerprint,
			}
		}
	case PolicyManual:
		if !state.deleting {
			delivery.phase = PhaseSuspended
		}
	default:
		delivery.content = mergeContent(state.spec, state.overrides[cluster])
		delivery.retries = 0
		if !state.deleting {
			delivery.phase = PhasePending
		}
	}
	return nil
}

func (c *FederatedPropagationController) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	snapshot := snapshotEnvelope{
		Version: snapshotVersion,
		Policy:  c.policy,
	}

	clusterNames := make([]string, 0, len(c.clusters))
	for name := range c.clusters {
		clusterNames = append(clusterNames, name)
	}
	sort.Strings(clusterNames)
	for _, name := range clusterNames {
		cluster := c.clusters[name]
		cluster.Labels = cloneStringMap(cluster.Labels)
		snapshot.Clusters = append(snapshot.Clusters, cluster)
	}

	placementNames := make([]string, 0, len(c.placements))
	for name := range c.placements {
		placementNames = append(placementNames, name)
	}
	sort.Strings(placementNames)
	for _, name := range placementNames {
		placement := c.placements[name]
		placement.MatchLabels = cloneStringMap(placement.MatchLabels)
		placement.Regions = cloneStringSlice(placement.Regions)
		placement.Affinity = cloneStringMap(placement.Affinity)
		snapshot.Placements = append(snapshot.Placements, placement)
	}

	resourceNames := make([]string, 0, len(c.resources))
	for name := range c.resources {
		resourceNames = append(resourceNames, name)
	}
	sort.Strings(resourceNames)
	for _, name := range resourceNames {
		state := c.resources[name]
		resource := snapshotResource{
			Name:                  state.name,
			Kind:                  state.kind,
			Spec:                  cloneStringMap(state.spec),
			Requires:              cloneStringSlice(state.requires),
			Generation:            state.generation,
			RemoteBaseFingerprint: state.remoteBaseFingerprint,
			Deleting:              state.deleting,
			Overrides:             make(map[string]map[string]string, len(state.overrides)),
		}
		for cluster, override := range state.overrides {
			resource.Overrides[cluster] = cloneStringMap(override)
		}
		deliveryNames := make([]string, 0, len(state.deliveries))
		for cluster := range state.deliveries {
			deliveryNames = append(deliveryNames, cluster)
		}
		sort.Strings(deliveryNames)
		for _, cluster := range deliveryNames {
			delivery := state.deliveries[cluster]
			resource.Deliveries = append(resource.Deliveries, snapshotDelivery{
				Cluster:    delivery.cluster,
				Generation: delivery.generation,
				AckedGen:   delivery.ackedGen,
				Phase:      delivery.phase,
				Content:    cloneStringMap(delivery.content),
				Retries:    delivery.retries,
				Conflict:   delivery.conflict,
			})
		}
		snapshot.Resources = append(snapshot.Resources, resource)
	}

	historyNames := make([]string, 0, len(c.history))
	for name := range c.history {
		historyNames = append(historyNames, name)
	}
	sort.Strings(historyNames)
	for _, name := range historyNames {
		record := c.history[name]
		snapshot.History = append(snapshot.History, snapshotHistory{
			Name:        name,
			Generation:  record.generation,
			Fingerprint: record.fingerprint,
		})
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (c *FederatedPropagationController) Restore(data []byte) error {
	var snapshot snapshotEnvelope
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || !validPolicy(snapshot.Policy) {
		return ErrBadSnapshot
	}
	if len(snapshot.Clusters) > MaxClusters {
		return ErrBadSnapshot
	}

	clusters := make(map[string]Cluster, len(snapshot.Clusters))
	for _, cluster := range snapshot.Clusters {
		if strings.TrimSpace(cluster.Name) == "" {
			return ErrBadSnapshot
		}
		if _, exists := clusters[cluster.Name]; exists {
			return ErrBadSnapshot
		}
		cluster.Labels = cloneStringMap(cluster.Labels)
		clusters[cluster.Name] = cluster
	}

	placements := make(map[string]Placement, len(snapshot.Placements))
	for _, placement := range snapshot.Placements {
		if strings.TrimSpace(placement.Resource) == "" {
			return ErrBadSnapshot
		}
		for _, region := range placement.Regions {
			if strings.TrimSpace(region) == "" {
				return ErrBadSnapshot
			}
		}
		placement.MatchLabels = cloneStringMap(placement.MatchLabels)
		placement.Regions = cloneStringSlice(placement.Regions)
		placement.Affinity = cloneStringMap(placement.Affinity)
		placements[placement.Resource] = placement
	}

	resources := make(map[string]*resourceState, len(snapshot.Resources))
	for _, resource := range snapshot.Resources {
		if strings.TrimSpace(resource.Name) == "" || strings.TrimSpace(resource.Kind) == "" || resource.Generation < 1 {
			return ErrBadSnapshot
		}
		if _, exists := resources[resource.Name]; exists {
			return ErrBadSnapshot
		}
		if len(resource.Deliveries) > MaxTargets {
			return ErrBadSnapshot
		}
		state := &resourceState{
			name:                  resource.Name,
			kind:                  resource.Kind,
			spec:                  cloneStringMap(resource.Spec),
			requires:              cloneStringSlice(resource.Requires),
			generation:            resource.Generation,
			fingerprint:           fingerprintResource(resource.Kind, resource.Spec, resource.Requires),
			remoteBaseFingerprint: resource.RemoteBaseFingerprint,
			deleting:              resource.Deleting,
			deliveries:            make(map[string]*deliveryState, len(resource.Deliveries)),
			overrides:             make(map[string]map[string]string, len(resource.Overrides)),
		}
		for cluster, override := range resource.Overrides {
			if _, ok := clusters[cluster]; !ok || len(override) > MaxOverrideFields {
				return ErrBadSnapshot
			}
			state.overrides[cluster] = cloneStringMap(override)
		}
		for _, delivery := range resource.Deliveries {
			if _, ok := clusters[delivery.Cluster]; !ok {
				return ErrBadSnapshot
			}
			if _, exists := state.deliveries[delivery.Cluster]; exists {
				return ErrBadSnapshot
			}
			if delivery.Generation < 1 || delivery.Generation > resource.Generation ||
				delivery.AckedGen < 0 || delivery.AckedGen > delivery.Generation ||
				delivery.Retries < 0 || delivery.Retries > MaxRetries || !validPhase(delivery.Phase) {
				return ErrBadSnapshot
			}
			state.deliveries[delivery.Cluster] = &deliveryState{
				cluster:    delivery.Cluster,
				resource:   resource.Name,
				generation: delivery.Generation,
				ackedGen:   delivery.AckedGen,
				phase:      delivery.Phase,
				content:    cloneStringMap(delivery.Content),
				retries:    delivery.Retries,
				conflict:   delivery.Conflict,
			}
		}
		resources[resource.Name] = state
	}

	history := make(map[string]generationRecord, len(snapshot.History))
	for _, record := range snapshot.History {
		if strings.TrimSpace(record.Name) == "" || record.Generation < 1 {
			return ErrBadSnapshot
		}
		history[record.Name] = generationRecord{
			generation:  record.Generation,
			fingerprint: record.Fingerprint,
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.clusters = clusters
	c.placements = placements
	c.resources = resources
	c.history = history
	c.policy = snapshot.Policy
	return nil
}

type snapshotEnvelope struct {
	Version    int                `json:"version"`
	Policy     Policy             `json:"policy"`
	Clusters   []Cluster          `json:"clusters"`
	Placements []Placement        `json:"placements"`
	Resources  []snapshotResource `json:"resources"`
	History    []snapshotHistory  `json:"history,omitempty"`
}

type snapshotResource struct {
	Name                  string                       `json:"name"`
	Kind                  string                       `json:"kind"`
	Spec                  map[string]string            `json:"spec"`
	Requires              []string                     `json:"requires"`
	Generation            int64                        `json:"generation"`
	RemoteBaseFingerprint string                       `json:"remoteBaseFingerprint,omitempty"`
	Deleting              bool                         `json:"deleting"`
	Deliveries            []snapshotDelivery           `json:"deliveries"`
	Overrides             map[string]map[string]string `json:"overrides"`
}

type snapshotDelivery struct {
	Cluster    string            `json:"cluster"`
	Generation int64             `json:"generation"`
	AckedGen   int64             `json:"ackedGeneration"`
	Phase      string            `json:"phase"`
	Content    map[string]string `json:"content"`
	Retries    int               `json:"retries"`
	Conflict   string            `json:"conflict,omitempty"`
}

type snapshotHistory struct {
	Name        string `json:"name"`
	Generation  int64  `json:"generation"`
	Fingerprint string `json:"fingerprint"`
}

func placementMatches(placement Placement, cluster Cluster) bool {
	for key, want := range placement.MatchLabels {
		if cluster.Labels[key] != want {
			return false
		}
	}
	if len(placement.Regions) > 0 {
		found := false
		for _, region := range placement.Regions {
			if cluster.Region == region {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	for key, want := range placement.Affinity {
		if cluster.Labels[key] != want {
			return false
		}
	}
	return true
}

func validPolicy(policy Policy) bool {
	switch policy {
	case PolicyPrimary, PolicyRemote, PolicyManual:
		return true
	default:
		return false
	}
}

func validPhase(phase string) bool {
	switch phase {
	case PhasePending, PhaseSynced, PhaseDeleting, PhaseSuspended:
		return true
	default:
		return false
	}
}

func fingerprintResource(kind string, spec map[string]string, requires []string) string {
	normalizedRequires := cloneStringSlice(requires)
	if len(normalizedRequires) == 0 {
		normalizedRequires = nil
	} else {
		sort.Strings(normalizedRequires)
	}
	normalizedSpec := cloneStringMap(spec)
	if len(normalizedSpec) == 0 {
		normalizedSpec = nil
	}
	content := struct {
		Kind     string            `json:"kind"`
		Spec     map[string]string `json:"spec"`
		Requires []string          `json:"requires"`
	}{
		Kind:     kind,
		Spec:     normalizedSpec,
		Requires: normalizedRequires,
	}
	data, err := json.Marshal(content)
	if err != nil {
		return ""
	}
	return string(data)
}

func formatConflict(policy Policy, fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", key, fields[key]))
	}
	return fmt.Sprintf("policy=%s; drift: %s", policy, strings.Join(parts, ", "))
}

func cloneStringMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	output := make(map[string]string, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func cloneStringSlice(input []string) []string {
	if input == nil {
		return nil
	}
	return append([]string(nil), input...)
}

func mergeContent(base, patch map[string]string) map[string]string {
	output := make(map[string]string, len(base)+len(patch))
	for key, value := range base {
		output[key] = value
	}
	for key, value := range patch {
		output[key] = value
	}
	return output
}

func sameStringMap(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
