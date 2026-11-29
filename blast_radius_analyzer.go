package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidService    = errors.New("invalid service")
	ErrDuplicateService  = errors.New("duplicate service")
	ErrUnknownService    = errors.New("unknown service")
	ErrInvalidDependency = errors.New("invalid dependency")
	ErrSelfDependency    = errors.New("service depends on itself")
	ErrUnknownDependency = errors.New("unknown dependency")
	ErrInvalidDepth      = errors.New("invalid traversal depth")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrNoPath            = errors.New("no critical path")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	KindHard = "hard"
	KindSoft = "soft"

	MaxServices    = 48
	MaxEdges       = 128
	MaxDepthLimit  = 16
	DefaultDepth   = 3
	MaxReportItems = MaxServices

	snapshotVersion = 1
)

// Service is one node of the dependency graph.
type Service struct {
	Name     string
	Replicas int
	Zones    []string
	Declared bool
}

// Dependency is one directed edge: From depends on To.
type Dependency struct {
	From        string
	To          string
	Kind        string
	LatencyMs   int
	Criticality int
}

// Edge is a stored dependency edge with its attributes.
type Edge struct {
	From        string
	To          string
	Kind        string
	LatencyMs   int
	Criticality int
}

// Options tunes one impact query.
type Options struct {
	MaxDepth int
}

// Report carries impact or redundancy findings.
type Report struct {
	Service  string
	Hard     []string
	Soft     []string
	Depth    int
	Findings []string
}

type edgeKey struct {
	from string
	to   string
}

// BlastRadiusAnalyzer walks the service dependency graph.
type BlastRadiusAnalyzer struct {
	mu           sync.RWMutex
	services     map[string]Service
	edges        map[edgeKey]Edge
	defaultDepth int
}

// NewBlastRadiusAnalyzer returns an empty analyzer.
func NewBlastRadiusAnalyzer() *BlastRadiusAnalyzer {
	return &BlastRadiusAnalyzer{
		services:     make(map[string]Service),
		edges:        make(map[edgeKey]Edge),
		defaultDepth: DefaultDepth,
	}
}

// AddService registers one service.
func (a *BlastRadiusAnalyzer) AddService(s Service) error {
	name := strings.TrimSpace(s.Name)
	if name == "" || s.Replicas < 1 {
		return ErrInvalidService
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitializedLocked()

	if _, exists := a.services[name]; exists {
		return ErrDuplicateService
	}
	if len(a.services) >= MaxServices {
		return ErrLimitExceeded
	}

	s.Name = name
	s.Zones = append([]string(nil), s.Zones...)
	a.services[name] = s
	return nil
}

// AddDependency adds or replaces one dependency edge.
func (a *BlastRadiusAnalyzer) AddDependency(d Dependency) error {
	from := strings.TrimSpace(d.From)
	to := strings.TrimSpace(d.To)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitializedLocked()

	if _, ok := a.services[from]; !ok {
		return ErrUnknownService
	}
	if _, ok := a.services[to]; !ok {
		return ErrUnknownService
	}
	if from == to {
		return ErrSelfDependency
	}
	if !validDependencyAttributes(d.Kind, d.LatencyMs, d.Criticality) {
		return ErrInvalidDependency
	}

	key := edgeKey{from: from, to: to}
	if _, exists := a.edges[key]; !exists && len(a.edges) >= MaxEdges {
		return ErrLimitExceeded
	}

	a.edges[key] = Edge{
		From:        from,
		To:          to,
		Kind:        d.Kind,
		LatencyMs:   d.LatencyMs,
		Criticality: d.Criticality,
	}
	return nil
}

// RemoveDependency removes one dependency edge.
func (a *BlastRadiusAnalyzer) RemoveDependency(d Dependency) error {
	key := edgeKey{from: strings.TrimSpace(d.From), to: strings.TrimSpace(d.To)}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.edges[key]; !exists {
		return ErrUnknownDependency
	}
	delete(a.edges, key)
	return nil
}

// Impact reports the dependents affected by a failure of the given service.
func (a *BlastRadiusAnalyzer) Impact(service string, opts Options) (Report, error) {
	service = strings.TrimSpace(service)

	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.services[service]; !ok {
		return Report{}, ErrUnknownService
	}

	depth := a.defaultDepth
	if opts.MaxDepth != 0 {
		if opts.MaxDepth < 1 || opts.MaxDepth > MaxDepthLimit {
			return Report{}, ErrInvalidDepth
		}
		depth = opts.MaxDepth
	}

	reverse := make(map[string][]Edge)
	for _, edge := range a.edges {
		reverse[edge.To] = append(reverse[edge.To], edge)
	}
	for name := range reverse {
		sort.Slice(reverse[name], func(i, j int) bool {
			return reverse[name][i].From < reverse[name][j].From
		})
	}

	type state struct {
		name string
		hops int
		hard bool
	}

	queue := []state{{name: service, hard: true}}
	visited := map[state]bool{{name: service, hard: true}: true}
	hard := make(map[string]bool)
	soft := make(map[string]bool)
	shortest := make(map[string]int)

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current.hops >= depth {
			continue
		}

		for _, edge := range reverse[current.name] {
			dependent := edge.From
			hops := current.hops + 1
			hardPath := current.hard && edge.Kind == KindHard

			if dependent != service {
				if hardPath {
					hard[dependent] = true
				} else if !hard[dependent] {
					soft[dependent] = true
				}
				if old, ok := shortest[dependent]; !ok || hops < old {
					shortest[dependent] = hops
				}
			}

			next := state{name: dependent, hops: hops, hard: hardPath}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}

	report := Report{Service: service}
	report.Hard = sortedNames(hard)
	report.Soft = sortedNames(soft)
	for name := range report.Hard {
		delete(soft, report.Hard[name])
	}
	report.Soft = sortedNames(soft)
	for _, hops := range shortest {
		if hops > report.Depth {
			report.Depth = hops
		}
	}
	return report, nil
}

// CriticalPath returns the highest weight dependency path between two services.
func (a *BlastRadiusAnalyzer) CriticalPath(from, to string) ([]string, error) {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)

	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.services[from]; !ok {
		return nil, ErrUnknownService
	}
	if _, ok := a.services[to]; !ok {
		return nil, ErrUnknownService
	}
	if from == to {
		return []string{from}, nil
	}

	adjacency := make(map[string][]Edge)
	for _, edge := range a.edges {
		if edge.Kind == KindHard {
			adjacency[edge.From] = append(adjacency[edge.From], edge)
		}
	}
	for name := range adjacency {
		sort.Slice(adjacency[name], func(i, j int) bool {
			return adjacency[name][i].To < adjacency[name][j].To
		})
	}

	bestWeight := -1
	var best []string
	path := []string{from}
	visited := map[string]bool{from: true}

	var search func(string, int)
	search = func(current string, weight int) {
		if current == to {
			if weight > bestWeight || (weight == bestWeight && (best == nil || comparePaths(path, best) < 0)) {
				bestWeight = weight
				best = append([]string(nil), path...)
			}
			return
		}

		for _, edge := range adjacency[current] {
			next := edge.To
			if visited[next] {
				continue
			}
			visited[next] = true
			path = append(path, next)
			search(next, weight+edge.Criticality)
			path = path[:len(path)-1]
			delete(visited, next)
		}
	}

	search(from, 0)
	if best == nil {
		return nil, ErrNoPath
	}
	return best, nil
}

// Redundancy reports single replica, single zone and undeclared dependencies.
func (a *BlastRadiusAnalyzer) Redundancy(service string) (Report, error) {
	service = strings.TrimSpace(service)

	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.services[service]; !ok {
		return Report{}, ErrUnknownService
	}

	covered := map[string]bool{service: true}
	for _, edge := range a.edges {
		if edge.From == service && edge.Kind == KindHard {
			covered[edge.To] = true
		}
	}

	names := make([]string, 0, len(covered))
	for name := range covered {
		names = append(names, name)
	}
	sort.Strings(names)

	findings := make([]string, 0)
	for _, name := range names {
		node := a.services[name]
		if node.Replicas == 1 {
			findings = append(findings, "single-replica:"+name)
		}
		if distinctZones(node.Zones) < 2 {
			findings = append(findings, "single-zone:"+name)
		}
		if !node.Declared {
			findings = append(findings, "unknown-redundancy:"+name)
		}
	}
	if len(findings) > MaxReportItems {
		return Report{}, ErrLimitExceeded
	}

	return Report{Service: service, Findings: findings}, nil
}

// FanIn lists edges whose target is the given service.
func (a *BlastRadiusAnalyzer) FanIn(service string) ([]Edge, error) {
	service = strings.TrimSpace(service)

	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.services[service]; !ok {
		return nil, ErrUnknownService
	}

	edges := make([]Edge, 0)
	for _, edge := range a.edges {
		if edge.To == service {
			edges = append(edges, edge)
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges, nil
}

// Cycle returns the dependency cycles found in the graph.
func (a *BlastRadiusAnalyzer) Cycle() ([][]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	adjacency := make(map[string][]string)
	names := make([]string, 0, len(a.services))
	for name := range a.services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, edge := range a.edges {
		adjacency[edge.From] = append(adjacency[edge.From], edge.To)
	}
	for name := range adjacency {
		sort.Strings(adjacency[name])
	}

	cycles := make([][]string, 0)
	limitExceeded := false
	for _, component := range stronglyConnectedComponents(names, adjacency) {
		if len(component) < 2 {
			continue
		}
		for _, start := range names {
			if !component[start] {
				continue
			}
			path := []string{start}
			onPath := map[string]bool{start: true}

			var search func(string)
			search = func(current string) {
				if limitExceeded {
					return
				}
				for _, next := range adjacency[current] {
					if !component[next] {
						continue
					}
					if next == start {
						cycles = append(cycles, append([]string(nil), path...))
						if len(cycles) > MaxReportItems {
							limitExceeded = true
							return
						}
						continue
					}
					if next < start || onPath[next] {
						continue
					}
					onPath[next] = true
					path = append(path, next)
					search(next)
					path = path[:len(path)-1]
					delete(onPath, next)
				}
			}

			search(start)
			if limitExceeded {
				break
			}
		}
		if limitExceeded {
			break
		}
	}
	if limitExceeded {
		return nil, ErrLimitExceeded
	}

	sort.Slice(cycles, func(i, j int) bool {
		return comparePaths(cycles[i], cycles[j]) < 0
	})
	return cycles, nil
}

func stronglyConnectedComponents(names []string, adjacency map[string][]string) []map[string]bool {
	index := make(map[string]int, len(names))
	lowLink := make(map[string]int, len(names))
	onStack := make(map[string]bool, len(names))
	stack := make([]string, 0, len(names))
	components := make([]map[string]bool, 0)
	nextIndex := 0

	var visit func(string)
	visit = func(name string) {
		index[name] = nextIndex
		lowLink[name] = nextIndex
		nextIndex++
		stack = append(stack, name)
		onStack[name] = true

		for _, next := range adjacency[name] {
			if _, seen := index[next]; !seen {
				visit(next)
				if lowLink[next] < lowLink[name] {
					lowLink[name] = lowLink[next]
				}
			} else if onStack[next] && index[next] < lowLink[name] {
				lowLink[name] = index[next]
			}
		}

		if lowLink[name] != index[name] {
			return
		}

		component := make(map[string]bool)
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component[last] = true
			if last == name {
				break
			}
		}
		components = append(components, component)
	}

	for _, name := range names {
		if _, seen := index[name]; !seen {
			visit(name)
		}
	}
	return components
}

// SetDepth sets the default traversal depth.
func (a *BlastRadiusAnalyzer) SetDepth(n int) error {
	if n < 1 || n > MaxDepthLimit {
		return ErrInvalidDepth
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitializedLocked()
	a.defaultDepth = n
	return nil
}

type snapshotPayload struct {
	Version      int       `json:"version"`
	Services     []Service `json:"services"`
	Edges        []Edge    `json:"edges"`
	DefaultDepth int       `json:"default_depth"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

// Snapshot serialises the whole graph.
func (a *BlastRadiusAnalyzer) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	defaultDepth := a.defaultDepth
	if defaultDepth == 0 {
		defaultDepth = DefaultDepth
	}

	services := make([]Service, 0, len(a.services))
	for _, service := range a.services {
		service.Zones = append([]string(nil), service.Zones...)
		services = append(services, service)
	}
	sort.Slice(services, func(i, j int) bool {
		return services[i].Name < services[j].Name
	})

	edges := make([]Edge, 0, len(a.edges))
	for _, edge := range a.edges {
		edges = append(edges, edge)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	payload := snapshotPayload{
		Version:      snapshotVersion,
		Services:     services,
		Edges:        edges,
		DefaultDepth: defaultDepth,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Payload:  raw,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole graph from a snapshot payload.
func (a *BlastRadiusAnalyzer) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.DefaultDepth < 1 || payload.DefaultDepth > MaxDepthLimit {
		return ErrBadSnapshot
	}
	if len(payload.Services) > MaxServices || len(payload.Edges) > MaxEdges {
		return ErrLimitExceeded
	}

	services := make(map[string]Service, len(payload.Services))
	for _, service := range payload.Services {
		name := strings.TrimSpace(service.Name)
		if name == "" || service.Replicas < 1 {
			return ErrBadSnapshot
		}
		if _, exists := services[name]; exists {
			return ErrBadSnapshot
		}
		service.Name = name
		service.Zones = append([]string(nil), service.Zones...)
		services[name] = service
	}

	edges := make(map[edgeKey]Edge, len(payload.Edges))
	for _, edge := range payload.Edges {
		from := strings.TrimSpace(edge.From)
		to := strings.TrimSpace(edge.To)
		if _, ok := services[from]; !ok {
			return ErrBadSnapshot
		}
		if _, ok := services[to]; !ok {
			return ErrBadSnapshot
		}
		if from == to || !validDependencyAttributes(edge.Kind, edge.LatencyMs, edge.Criticality) {
			return ErrBadSnapshot
		}
		key := edgeKey{from: from, to: to}
		if _, exists := edges[key]; exists {
			return ErrBadSnapshot
		}
		edge.From = from
		edge.To = to
		edges[key] = edge
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.services = services
	a.edges = edges
	a.defaultDepth = payload.DefaultDepth
	return nil
}

func validDependencyAttributes(kind string, latency, criticality int) bool {
	return (kind == KindHard || kind == KindSoft) && latency >= 0 && criticality >= 1 && criticality <= 10
}

func sortedNames(names map[string]bool) []string {
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func comparePaths(left, right []string) int {
	limit := len(left)
	if len(right) < limit {
		limit = len(right)
	}
	for i := 0; i < limit; i++ {
		if left[i] < right[i] {
			return -1
		}
		if left[i] > right[i] {
			return 1
		}
	}
	if len(left) < len(right) {
		return -1
	}
	if len(left) > len(right) {
		return 1
	}
	return 0
}

func distinctZones(zones []string) int {
	seen := make(map[string]bool)
	for _, zone := range zones {
		zone = strings.TrimSpace(zone)
		if zone != "" {
			seen[zone] = true
		}
	}
	return len(seen)
}

func (a *BlastRadiusAnalyzer) ensureInitializedLocked() {
	if a.services == nil {
		a.services = make(map[string]Service)
	}
	if a.edges == nil {
		a.edges = make(map[edgeKey]Edge)
	}
	if a.defaultDepth == 0 {
		a.defaultDepth = DefaultDepth
	}
}
