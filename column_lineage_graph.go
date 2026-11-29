package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

const (
	KindDirect    = "direct"
	KindDerived   = "derived"
	KindAggregate = "aggregate"
)

var (
	ErrDatasetExists   = errors.New("dataset already registered")
	ErrUnknownDataset  = errors.New("unknown dataset")
	ErrEmptyDataset    = errors.New("dataset has no columns")
	ErrDuplicateColumn = errors.New("duplicate column")
	ErrUnknownColumn   = errors.New("unknown column")
	ErrInvalidEdgeKind = errors.New("invalid edge kind")
	ErrCycle           = errors.New("edge would create a cycle")
	ErrEdgeNotFound    = errors.New("edge not found")
	ErrInvalidDepth    = errors.New("invalid traversal depth")
	ErrDepthExceeded   = errors.New("traversal depth exceeds limit")
	ErrDatasetLimit    = errors.New("dataset limit exceeded")
	ErrEdgeLimit       = errors.New("edge limit exceeded")
	ErrInvalidVersion  = errors.New("invalid version")
	ErrAliasConflict   = errors.New("rename alias already declared")
	ErrInvalidLimits   = errors.New("invalid limits")
	ErrLimitTooSmall   = errors.New("limit below current state")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Version is a monotonic lineage version.
type Version int64

// Node identifies one column of one dataset.
type Node struct {
	Dataset  string
	Column   string
	ViaKind  string
	Distance int
}

// Dataset is one registered table.
type Dataset struct {
	Name        string
	Columns     []string
	SoftDeleted bool
}

// Edge is one column level lineage edge.
type Edge struct {
	From    Node
	To      Node
	Kind    string
	Version Version
}

// Limits caps graph size and report size.
type Limits struct {
	MaxDatasets      int
	MaxEdges         int
	MaxDepth         int
	MaxReportEntries int
}

// Group is one dataset bucket of an impact report.
type Group struct {
	Dataset  string
	Distance int
	Columns  []string
}

// Report is the downstream impact of one column.
type Report struct {
	Root      Node
	Groups    []Group
	Total     int
	Available int
	Truncated bool
}

type alias struct {
	Dataset string  `json:"dataset"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	At      Version `json:"at"`
}

// ColumnLineageGraph owns datasets, edges and rename aliases.
type ColumnLineageGraph struct {
	mu       sync.RWMutex
	datasets map[string]Dataset
	edges    []Edge
	aliases  []alias
	limits   Limits
}

// NewColumnLineageGraph creates an empty graph with default limits.
func NewColumnLineageGraph() *ColumnLineageGraph {
	return &ColumnLineageGraph{
		datasets: make(map[string]Dataset),
		limits: Limits{
			MaxDatasets:      32,
			MaxEdges:         512,
			MaxDepth:         8,
			MaxReportEntries: 256,
		},
	}
}

// RegisterDataset registers one dataset and its declared columns.
func (g *ColumnLineageGraph) RegisterDataset(ds Dataset) error {
	ds.Columns = append([]string(nil), ds.Columns...)
	if ds.Name == "" {
		return ErrEmptyDataset
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.datasets[ds.Name]; ok {
		return ErrDatasetExists
	}
	if len(ds.Columns) == 0 {
		return ErrEmptyDataset
	}

	seen := make(map[string]struct{}, len(ds.Columns))
	for _, column := range ds.Columns {
		if column == "" {
			return ErrEmptyDataset
		}
		if _, ok := seen[column]; ok {
			return ErrDuplicateColumn
		}
		seen[column] = struct{}{}
	}
	if len(g.datasets) >= g.limits.MaxDatasets {
		return ErrDatasetLimit
	}

	g.datasets[ds.Name] = cloneDataset(ds)
	return nil
}

// AddEdge validates and registers one lineage edge.
func (g *ColumnLineageGraph) AddEdge(e Edge) error {
	e = normalizeEdge(e)
	if !validKind(e.Kind) {
		return ErrInvalidEdgeKind
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateNodeLocked(e.From); err != nil {
		return err
	}
	if err := g.validateNodeLocked(e.To); err != nil {
		return err
	}

	key := edgeKeyOf(e)
	for _, existing := range g.edges {
		if edgeKeyOf(existing) == key {
			return nil
		}
	}

	if e.From.Dataset == e.To.Dataset && e.From.Column == e.To.Column {
		return ErrCycle
	}
	if g.pathExistsLocked(e.To, e.From) {
		return ErrCycle
	}
	if len(g.edges) >= g.limits.MaxEdges {
		return ErrEdgeLimit
	}

	g.edges = append(g.edges, e)
	return nil
}

// RemoveEdge removes one exact edge.
func (g *ColumnLineageGraph) RemoveEdge(e Edge) error {
	key := edgeKeyOf(normalizeEdge(e))

	g.mu.Lock()
	defer g.mu.Unlock()

	for i, existing := range g.edges {
		if edgeKeyOf(existing) == key {
			copy(g.edges[i:], g.edges[i+1:])
			g.edges[len(g.edges)-1] = Edge{}
			g.edges = g.edges[:len(g.edges)-1]
			return nil
		}
	}
	return ErrEdgeNotFound
}

// Upstream returns the columns feeding one column.
func (g *ColumnLineageGraph) Upstream(dataset, column string, depth int) ([]Node, error) {
	if depth <= 0 {
		return nil, ErrInvalidDepth
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	if depth > g.limits.MaxDepth {
		return nil, ErrDepthExceeded
	}
	root := Node{Dataset: dataset, Column: column}
	if err := g.validateNodeLocked(root); err != nil {
		return nil, err
	}
	return g.walkLocked(root, depth, true), nil
}

// Downstream returns the columns fed by one column.
func (g *ColumnLineageGraph) Downstream(dataset, column string, depth int) ([]Node, error) {
	if depth <= 0 {
		return nil, ErrInvalidDepth
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	if depth > g.limits.MaxDepth {
		return nil, ErrDepthExceeded
	}
	root := Node{Dataset: dataset, Column: column}
	if err := g.validateNodeLocked(root); err != nil {
		return nil, err
	}
	return g.walkLocked(root, depth, false), nil
}

// Impact reports the downstream footprint grouped by dataset.
func (g *ColumnLineageGraph) Impact(dataset, column string) (Report, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	root := Node{Dataset: dataset, Column: column}
	if err := g.validateNodeLocked(root); err != nil {
		return Report{}, err
	}

	nodes := g.walkLocked(root, g.limits.MaxDepth, false)
	columnDistance := make(map[nodeKey]int)
	for _, node := range nodes {
		key := nodeKey{dataset: node.Dataset, column: node.Column}
		if previous, ok := columnDistance[key]; !ok || node.Distance < previous {
			columnDistance[key] = node.Distance
		}
	}

	groupsByDataset := make(map[string]*Group)
	for key, distance := range columnDistance {
		ds, ok := g.datasets[key.dataset]
		if !ok || ds.SoftDeleted {
			continue
		}
		group, ok := groupsByDataset[key.dataset]
		if !ok {
			group = &Group{Dataset: key.dataset, Distance: distance}
			groupsByDataset[key.dataset] = group
		} else if distance < group.Distance {
			group.Distance = distance
		}
		group.Columns = append(group.Columns, key.column)
	}

	groups := make([]Group, 0, len(groupsByDataset))
	for _, group := range groupsByDataset {
		sort.Strings(group.Columns)
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Distance != groups[j].Distance {
			return groups[i].Distance < groups[j].Distance
		}
		return groups[i].Dataset < groups[j].Dataset
	})

	available := len(groups)
	if len(groups) > g.limits.MaxReportEntries {
		groups = groups[:g.limits.MaxReportEntries]
	}

	return Report{
		Root:      root,
		Groups:    groups,
		Total:     len(groups),
		Available: available,
		Truncated: available > len(groups),
	}, nil
}

// Resolve maps a column name to the name effective at one version.
func (g *ColumnLineageGraph) Resolve(node Node, at Version) (Node, error) {
	if at <= 0 {
		return Node{}, ErrInvalidVersion
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateNodeLocked(node); err != nil {
		return Node{}, err
	}

	current := node.Column
	visited := map[string]struct{}{current: {}}
	for {
		next := ""
		for _, a := range g.aliases {
			if a.Dataset == node.Dataset && a.From == current && at >= a.At {
				next = a.To
				break
			}
		}
		if next == "" {
			break
		}
		if _, ok := visited[next]; ok {
			break
		}
		visited[next] = struct{}{}
		current = next
	}

	node.Column = current
	return node, nil
}

// Rename declares that from is renamed to to at version v.
func (g *ColumnLineageGraph) Rename(dataset, from, to string, v Version) error {
	if v <= 0 {
		return ErrInvalidVersion
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return ErrUnknownDataset
	}
	if !datasetHasColumn(ds, from) || !datasetHasColumn(ds, to) {
		return ErrUnknownColumn
	}
	for _, a := range g.aliases {
		if a.Dataset == dataset && a.From == from {
			return ErrAliasConflict
		}
	}

	g.aliases = append(g.aliases, alias{Dataset: dataset, From: from, To: to, At: v})
	return nil
}

// SetLimits replaces graph limits.
func (g *ColumnLineageGraph) SetLimits(l Limits) error {
	if l.MaxDatasets <= 0 || l.MaxEdges <= 0 || l.MaxDepth <= 0 || l.MaxReportEntries <= 0 {
		return ErrInvalidLimits
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if l.MaxDatasets < len(g.datasets) || l.MaxEdges < len(g.edges) {
		return ErrLimitTooSmall
	}
	g.limits = l
	return nil
}

const snapshotFormat = "column-lineage-graph/v1"

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotState struct {
	Datasets []Dataset `json:"datasets"`
	Edges    []Edge    `json:"edges"`
	Aliases  []alias   `json:"aliases"`
	Limits   Limits    `json:"limits"`
}

// Snapshot serialises datasets, edges, aliases and limits.
func (g *ColumnLineageGraph) Snapshot() ([]byte, error) {
	g.mu.RLock()
	state := g.snapshotStateLocked()
	g.mu.RUnlock()

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Format:   snapshotFormat,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces the graph from a snapshot.
func (g *ColumnLineageGraph) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildStateFromSnapshot(state)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.datasets = restored.datasets
	g.edges = restored.edges
	g.aliases = restored.aliases
	g.limits = restored.limits
	g.mu.Unlock()
	return nil
}

type nodeKey struct {
	dataset string
	column  string
}

type resultKey struct {
	dataset string
	column  string
	kind    string
}

type edgeKey struct {
	fromDataset string
	fromColumn  string
	toDataset   string
	toColumn    string
	kind        string
	version     Version
}

type walkNeighbor struct {
	dataset string
	column  string
	kind    string
}

func (g *ColumnLineageGraph) validateNodeLocked(node Node) error {
	ds, ok := g.datasets[node.Dataset]
	if !ok {
		return ErrUnknownDataset
	}
	if !datasetHasColumn(ds, node.Column) {
		return ErrUnknownColumn
	}
	return nil
}

func (g *ColumnLineageGraph) pathExistsLocked(from, to Node) bool {
	start := nodeKey{dataset: from.Dataset, column: from.Column}
	target := nodeKey{dataset: to.Dataset, column: to.Column}
	if start == target {
		return true
	}

	adjacency := make(map[nodeKey][]nodeKey)
	for _, edge := range g.edges {
		source := nodeKey{dataset: edge.From.Dataset, column: edge.From.Column}
		destination := nodeKey{dataset: edge.To.Dataset, column: edge.To.Column}
		adjacency[source] = append(adjacency[source], destination)
	}

	visited := map[nodeKey]struct{}{start: {}}
	queue := []nodeKey{start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, next := range adjacency[current] {
			if next == target {
				return true
			}
			if _, ok := visited[next]; ok {
				continue
			}
			visited[next] = struct{}{}
			queue = append(queue, next)
		}
	}
	return false
}

func (g *ColumnLineageGraph) walkLocked(root Node, depth int, upstream bool) []Node {
	adjacency := make(map[nodeKey][]walkNeighbor)
	for _, edge := range g.edges {
		source := nodeKey{dataset: edge.From.Dataset, column: edge.From.Column}
		destination := nodeKey{dataset: edge.To.Dataset, column: edge.To.Column}
		if upstream {
			adjacency[destination] = append(adjacency[destination], walkNeighbor{
				dataset: edge.From.Dataset,
				column:  edge.From.Column,
				kind:    edge.Kind,
			})
		} else {
			adjacency[source] = append(adjacency[source], walkNeighbor{
				dataset: edge.To.Dataset,
				column:  edge.To.Column,
				kind:    edge.Kind,
			})
		}
	}

	type queueItem struct {
		key      nodeKey
		distance int
	}

	start := nodeKey{dataset: root.Dataset, column: root.Column}
	queue := []queueItem{{key: start}}
	visited := map[nodeKey]struct{}{start: {}}
	best := make(map[resultKey]Node)

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current.distance >= depth {
			continue
		}

		for _, neighbor := range adjacency[current.key] {
			distance := current.distance + 1
			result := resultKey{
				dataset: neighbor.dataset,
				column:  neighbor.column,
				kind:    neighbor.kind,
			}
			if previous, ok := best[result]; !ok || distance < previous.Distance {
				best[result] = Node{
					Dataset:  neighbor.dataset,
					Column:   neighbor.column,
					ViaKind:  neighbor.kind,
					Distance: distance,
				}
			}

			next := nodeKey{dataset: neighbor.dataset, column: neighbor.column}
			if _, ok := visited[next]; ok {
				continue
			}
			visited[next] = struct{}{}
			queue = append(queue, queueItem{key: next, distance: distance})
		}
	}

	nodes := make([]Node, 0, len(best))
	for _, node := range best {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Distance != nodes[j].Distance {
			return nodes[i].Distance < nodes[j].Distance
		}
		if nodes[i].Dataset != nodes[j].Dataset {
			return nodes[i].Dataset < nodes[j].Dataset
		}
		if nodes[i].Column != nodes[j].Column {
			return nodes[i].Column < nodes[j].Column
		}
		return nodes[i].ViaKind < nodes[j].ViaKind
	})
	return nodes
}

func (g *ColumnLineageGraph) snapshotStateLocked() snapshotState {
	datasets := make([]Dataset, 0, len(g.datasets))
	for _, dataset := range g.datasets {
		datasets = append(datasets, cloneDataset(dataset))
	}
	sort.Slice(datasets, func(i, j int) bool { return datasets[i].Name < datasets[j].Name })

	edges := make([]Edge, len(g.edges))
	for i, edge := range g.edges {
		edges[i] = normalizeEdge(edge)
	}
	sort.Slice(edges, func(i, j int) bool { return edgeLess(edges[i], edges[j]) })

	aliases := append([]alias(nil), g.aliases...)
	sort.Slice(aliases, func(i, j int) bool {
		if aliases[i].Dataset != aliases[j].Dataset {
			return aliases[i].Dataset < aliases[j].Dataset
		}
		if aliases[i].From != aliases[j].From {
			return aliases[i].From < aliases[j].From
		}
		if aliases[i].At != aliases[j].At {
			return aliases[i].At < aliases[j].At
		}
		return aliases[i].To < aliases[j].To
	})

	return snapshotState{
		Datasets: datasets,
		Edges:    edges,
		Aliases:  aliases,
		Limits:   g.limits,
	}
}

func buildStateFromSnapshot(state snapshotState) (*ColumnLineageGraph, error) {
	if state.Limits.MaxDatasets <= 0 || state.Limits.MaxEdges <= 0 ||
		state.Limits.MaxDepth <= 0 || state.Limits.MaxReportEntries <= 0 {
		return nil, ErrBadSnapshot
	}
	if len(state.Datasets) > state.Limits.MaxDatasets || len(state.Edges) > state.Limits.MaxEdges {
		return nil, ErrBadSnapshot
	}

	datasets := make(map[string]Dataset, len(state.Datasets))
	for _, dataset := range state.Datasets {
		if dataset.Name == "" || len(dataset.Columns) == 0 {
			return nil, ErrBadSnapshot
		}
		if _, ok := datasets[dataset.Name]; ok {
			return nil, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(dataset.Columns))
		for _, column := range dataset.Columns {
			if column == "" {
				return nil, ErrBadSnapshot
			}
			if _, ok := seen[column]; ok {
				return nil, ErrBadSnapshot
			}
			seen[column] = struct{}{}
		}
		datasets[dataset.Name] = cloneDataset(dataset)
	}

	edges := make([]Edge, 0, len(state.Edges))
	seenEdges := make(map[edgeKey]struct{}, len(state.Edges))
	for _, edge := range state.Edges {
		edge = normalizeEdge(edge)
		if !validKind(edge.Kind) {
			return nil, ErrBadSnapshot
		}
		if !nodeDeclared(datasets, edge.From) || !nodeDeclared(datasets, edge.To) {
			return nil, ErrBadSnapshot
		}
		key := edgeKeyOf(edge)
		if _, ok := seenEdges[key]; ok {
			return nil, ErrBadSnapshot
		}
		seenEdges[key] = struct{}{}
		edges = append(edges, edge)
	}
	if hasCycle(edges) {
		return nil, ErrBadSnapshot
	}

	aliases := append([]alias(nil), state.Aliases...)
	seenAliases := make(map[string]struct{}, len(aliases))
	for _, a := range aliases {
		if a.At <= 0 {
			return nil, ErrBadSnapshot
		}
		dataset, ok := datasets[a.Dataset]
		if !ok || !datasetHasColumn(dataset, a.From) || !datasetHasColumn(dataset, a.To) {
			return nil, ErrBadSnapshot
		}
		key := a.Dataset + "\x00" + a.From
		if _, ok := seenAliases[key]; ok {
			return nil, ErrBadSnapshot
		}
		seenAliases[key] = struct{}{}
	}

	return &ColumnLineageGraph{
		datasets: datasets,
		edges:    edges,
		aliases:  aliases,
		limits:   state.Limits,
	}, nil
}

func hasCycle(edges []Edge) bool {
	adjacency := make(map[nodeKey][]nodeKey)
	for _, edge := range edges {
		from := nodeKey{dataset: edge.From.Dataset, column: edge.From.Column}
		to := nodeKey{dataset: edge.To.Dataset, column: edge.To.Column}
		adjacency[from] = append(adjacency[from], to)
	}

	const (
		unvisited = iota
		visiting
		visited
	)
	colors := make(map[nodeKey]int)
	var visit func(nodeKey) bool
	visit = func(node nodeKey) bool {
		switch colors[node] {
		case visiting:
			return true
		case visited:
			return false
		}
		colors[node] = visiting
		for _, next := range adjacency[node] {
			if visit(next) {
				return true
			}
		}
		colors[node] = visited
		return false
	}

	for node := range adjacency {
		if visit(node) {
			return true
		}
	}
	return false
}

func cloneDataset(dataset Dataset) Dataset {
	dataset.Columns = append([]string(nil), dataset.Columns...)
	return dataset
}

func normalizeEdge(edge Edge) Edge {
	return Edge{
		From:    Node{Dataset: edge.From.Dataset, Column: edge.From.Column},
		To:      Node{Dataset: edge.To.Dataset, Column: edge.To.Column},
		Kind:    edge.Kind,
		Version: edge.Version,
	}
}

func edgeKeyOf(edge Edge) edgeKey {
	return edgeKey{
		fromDataset: edge.From.Dataset,
		fromColumn:  edge.From.Column,
		toDataset:   edge.To.Dataset,
		toColumn:    edge.To.Column,
		kind:        edge.Kind,
		version:     edge.Version,
	}
}

func edgeLess(left, right Edge) bool {
	lk, rk := edgeKeyOf(left), edgeKeyOf(right)
	if lk.fromDataset != rk.fromDataset {
		return lk.fromDataset < rk.fromDataset
	}
	if lk.fromColumn != rk.fromColumn {
		return lk.fromColumn < rk.fromColumn
	}
	if lk.toDataset != rk.toDataset {
		return lk.toDataset < rk.toDataset
	}
	if lk.toColumn != rk.toColumn {
		return lk.toColumn < rk.toColumn
	}
	if lk.kind != rk.kind {
		return lk.kind < rk.kind
	}
	return lk.version < rk.version
}

func validKind(kind string) bool {
	return kind == KindDirect || kind == KindDerived || kind == KindAggregate
}

func datasetHasColumn(dataset Dataset, column string) bool {
	for _, declared := range dataset.Columns {
		if declared == column {
			return true
		}
	}
	return false
}

func nodeDeclared(datasets map[string]Dataset, node Node) bool {
	dataset, ok := datasets[node.Dataset]
	return ok && datasetHasColumn(dataset, node.Column)
}
