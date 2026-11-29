package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

const (
	MeasureSum      = "sum"
	MeasureCount    = "count"
	MeasureMin      = "min"
	MeasureMax      = "max"
	MeasureDistinct = "distinct"

	OtherBucket = "其他"

	MaxDimensions      = 12
	MaxRetainedRows    = 10000
	detailRetention    = 4096
	maxDistinctPerCell = 512
	defaultCellCap     = 4096
	defaultMaxMembers  = 1024
)

var (
	ErrCubeExists         = errors.New("cube already defined")
	ErrUnknownCube        = errors.New("unknown cube")
	ErrEmptySpec          = errors.New("cube spec is empty")
	ErrTooManyDimensions  = errors.New("too many dimensions")
	ErrDuplicateDimension = errors.New("duplicate dimension")
	ErrDuplicateMeasure   = errors.New("duplicate measure")
	ErrUnknownMeasure     = errors.New("unknown measure kind")
	ErrUnknownDimension   = errors.New("unknown dimension")
	ErrUnknownMember      = errors.New("unknown dimension member")
	ErrRowShape           = errors.New("row does not match cube shape")
	ErrCoordShape         = errors.New("coordinates do not match cube dimensions")
	ErrRowNotFound        = errors.New("row not found in cube")
	ErrCellCapExceeded    = errors.New("cell capacity exceeded")
	ErrMemberCapExceeded  = errors.New("dimension member capacity exceeded")
	ErrRowCapExceeded     = errors.New("retained row capacity exceeded")
	ErrInvalidCap         = errors.New("invalid capacity")
	ErrInvalidK           = errors.New("invalid k")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// HierarchyEdge declares that Child rolls up into Parent along the dimension.
type HierarchyEdge struct {
	Parent string
	Child  string
}

// DimSpec describes one dimension of a cube.
type DimSpec struct {
	Name       string
	MaxMembers int
	Keep       int
	Hierarchy  []HierarchyEdge
}

// MeasureSpec describes one measure and its aggregation kind.
type MeasureSpec struct {
	Name string
	Kind string
}

// CubeSpec is the multidimensional model of a cube.
type CubeSpec struct {
	Dims     []DimSpec
	Measures []MeasureSpec
}

// Row is one detail record fed into a cube.
type Row struct {
	Members  map[string]string
	Measures map[string]float64
	Distinct map[string]string
}

// Coord pins one dimension to one member.
type Coord struct {
	Dim    string
	Member string
}

// Cell is one aggregated cube cell.
type Cell struct {
	Coords     []Coord
	Measures   map[string]float64
	LowerBound map[string]bool
}

// View is the result of a slice over fixed dimensions.
type View struct {
	Fixed      map[string]string
	Measures   map[string]float64
	Folded     bool
	LowerBound bool
}

// Grid is a two dimensional pivot result.
type Grid struct {
	RowDim  string
	ColDim  string
	Measure string
	Rows    []string
	Cols    []string
	Values  [][]float64
	Folded  bool
}

// Member is one dimension member with its ranking total.
type Member struct {
	Name   string
	Total  float64
	Folded bool
}

// Stats reports cube bookkeeping.
type Stats struct {
	Cubes   int
	Cells   int
	Members int
	Dims    int
	Rows    int
}

// PivotCubeMaterializer owns all cubes.
type PivotCubeMaterializer struct {
	mu    sync.Mutex
	cubes map[string]struct{}
}

// NewPivotCubeMaterializer creates an empty materializer.
func NewPivotCubeMaterializer() *PivotCubeMaterializer {
	return &PivotCubeMaterializer{cubes: make(map[string]struct{})}
}

// DefineCube validates and registers one cube model.
func (m *PivotCubeMaterializer) DefineCube(name string, spec CubeSpec) error {
	return errNotImplemented
}

// Load replaces the cube content with the given detail rows.
func (m *PivotCubeMaterializer) Load(cube string, rows []Row) error {
	return errNotImplemented
}

// Upsert appends detail rows to the cube.
func (m *PivotCubeMaterializer) Upsert(cube string, rows []Row) error {
	return errNotImplemented
}

// Retract removes one occurrence of each given detail row.
func (m *PivotCubeMaterializer) Retract(cube string, rows []Row) error {
	return errNotImplemented
}

// Cell returns the aggregated cell for one exact coordinate tuple.
func (m *PivotCubeMaterializer) Cell(cube string, coords []Coord) (Cell, error) {
	return Cell{}, errNotImplemented
}

// Slice aggregates the cube under a set of fixed dimension members.
func (m *PivotCubeMaterializer) Slice(cube string, fixed map[string]string) (View, error) {
	return View{}, errNotImplemented
}

// Pivot builds a two dimensional pivot grid.
func (m *PivotCubeMaterializer) Pivot(cube string, rowDim, colDim, measure string) (Grid, error) {
	return Grid{}, errNotImplemented
}

// TopK returns the highest ranked members of one dimension.
func (m *PivotCubeMaterializer) TopK(cube string, dim string, k int) ([]Member, error) {
	return nil, errNotImplemented
}

// SetCellCap sets the global per-cube cell capacity.
func (m *PivotCubeMaterializer) SetCellCap(n int) error {
	return errNotImplemented
}

// Stats reports bookkeeping for all cubes.
func (m *PivotCubeMaterializer) Stats() Stats {
	return Stats{}
}

// Snapshot serialises cubes, members and cell aggregates.
func (m *PivotCubeMaterializer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces all cubes from a snapshot.
func (m *PivotCubeMaterializer) Restore(data []byte) error {
	return errNotImplemented
}
