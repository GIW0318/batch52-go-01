package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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

// ColumnLineageGraph owns datasets, edges and rename aliases.
type ColumnLineageGraph struct {
	mu       sync.Mutex
	datasets map[string]Dataset
	edges    []Edge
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
	return errNotImplemented
}

// AddEdge validates and registers one lineage edge.
func (g *ColumnLineageGraph) AddEdge(e Edge) error {
	return errNotImplemented
}

// RemoveEdge removes one exact edge.
func (g *ColumnLineageGraph) RemoveEdge(e Edge) error {
	return errNotImplemented
}

// Upstream returns the columns feeding one column.
func (g *ColumnLineageGraph) Upstream(dataset, column string, depth int) ([]Node, error) {
	return nil, errNotImplemented
}

// Downstream returns the columns fed by one column.
func (g *ColumnLineageGraph) Downstream(dataset, column string, depth int) ([]Node, error) {
	return nil, errNotImplemented
}

// Impact reports the downstream footprint grouped by dataset.
func (g *ColumnLineageGraph) Impact(dataset, column string) (Report, error) {
	return Report{}, errNotImplemented
}

// Resolve maps a column name to the name effective at one version.
func (g *ColumnLineageGraph) Resolve(node Node, at Version) (Node, error) {
	return Node{}, errNotImplemented
}

// Rename declares that from is renamed to to at version v.
func (g *ColumnLineageGraph) Rename(dataset, from, to string, v Version) error {
	return errNotImplemented
}

// SetLimits replaces graph limits.
func (g *ColumnLineageGraph) SetLimits(l Limits) error {
	return errNotImplemented
}

// Snapshot serialises datasets, edges, aliases and limits.
func (g *ColumnLineageGraph) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the graph from a snapshot.
func (g *ColumnLineageGraph) Restore(data []byte) error {
	return errNotImplemented
}
