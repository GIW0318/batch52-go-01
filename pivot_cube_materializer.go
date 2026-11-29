package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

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
	mu      sync.RWMutex
	cubes   map[string]*cubeState
	cellCap int
}

type cubeState struct {
	name       string
	spec       CubeSpec
	dims       []DimSpec
	measures   []MeasureSpec
	dimIndex   map[string]int
	measureIdx map[string]int

	rows     []Row
	members  []map[string]struct{}
	cells    map[string]*cellAgg
	cellKeys []string

	children []map[string][]string
}

type cellAgg struct {
	coords   []string
	rowCount int

	sums map[string]float64
	mins map[string]float64
	maxs map[string]float64

	minSeen    map[string]bool
	maxSeen    map[string]bool
	minSamples map[string]int
	maxSamples map[string]int

	distinct map[string]map[string]struct{}
	lower    map[string]bool
}

type foldState struct {
	labels        []string
	labelOf       map[string]string
	foldedMembers map[string]struct{}
	folded        bool
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotPayload struct {
	CellCap int            `json:"cell_cap"`
	Cubes   []snapshotCube `json:"cubes"`
}

type snapshotCube struct {
	Name string   `json:"name"`
	Spec CubeSpec `json:"spec"`
	Rows []Row    `json:"rows"`
}

const (
	snapshotMagic   = "gsb-pivot-cube-materializer"
	snapshotVersion = 1
)

// NewPivotCubeMaterializer creates an empty materializer.
func NewPivotCubeMaterializer() *PivotCubeMaterializer {
	return &PivotCubeMaterializer{
		cubes:   make(map[string]*cubeState),
		cellCap: defaultCellCap,
	}
}

// DefineCube validates and registers one cube model.
func (m *PivotCubeMaterializer) DefineCube(name string, spec CubeSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(name) == "" {
		return ErrEmptySpec
	}
	if _, ok := m.cubes[name]; ok {
		return ErrCubeExists
	}
	normalized, err := normalizeSpec(spec)
	if err != nil {
		return err
	}
	m.cubes[name] = buildBaseState(name, normalized)
	return nil
}

// Load replaces the cube content with the given detail rows.
func (m *PivotCubeMaterializer) Load(cube string, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.cubes[cube]
	if !ok {
		return ErrUnknownCube
	}
	next, err := prepareState(buildBaseState(state.name, state.spec), rows, m.cellCap)
	if err != nil {
		return err
	}
	m.cubes[cube] = next
	return nil
}

// Upsert appends detail rows to the cube.
func (m *PivotCubeMaterializer) Upsert(cube string, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.cubes[cube]
	if !ok {
		return ErrUnknownCube
	}
	if len(rows) == 0 {
		return nil
	}
	combined := make([]Row, 0, len(state.rows)+len(rows))
	combined = append(combined, state.rows...)
	combined = append(combined, rows...)
	next, err := prepareState(buildBaseState(state.name, state.spec), combined, m.cellCap)
	if err != nil {
		return err
	}
	m.cubes[cube] = next
	return nil
}

// Retract removes one occurrence of each given detail row.
func (m *PivotCubeMaterializer) Retract(cube string, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.cubes[cube]
	if !ok {
		return ErrUnknownCube
	}
	if len(rows) == 0 {
		return nil
	}

	targets := make([]Row, 0, len(rows))
	for _, row := range rows {
		normalized, err := normalizeRow(state, row)
		if err != nil {
			return err
		}
		targets = append(targets, normalized)
	}

	removed := make([]bool, len(state.rows))
	for _, target := range targets {
		found := -1
		for i := range state.rows {
			if !removed[i] && rowsEqual(state, state.rows[i], target) {
				found = i
				break
			}
		}
		if found < 0 {
			return ErrRowNotFound
		}
		removed[found] = true
	}

	remaining := make([]Row, 0, len(state.rows)-len(targets))
	for i, row := range state.rows {
		if !removed[i] {
			remaining = append(remaining, row)
		}
	}
	next, err := prepareState(buildBaseState(state.name, state.spec), remaining, m.cellCap)
	if err != nil {
		return err
	}
	m.cubes[cube] = next
	return nil
}

// Cell returns the aggregated cell for one exact coordinate tuple.
func (m *PivotCubeMaterializer) Cell(cube string, coords []Coord) (Cell, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	state, ok := m.cubes[cube]
	if !ok {
		return Cell{}, ErrUnknownCube
	}
	normalized, err := normalizeCoords(state, coords)
	if err != nil {
		return Cell{}, err
	}

	values := make([]string, len(state.dims))
	outCoords := make([]Coord, len(state.dims))
	for i, dim := range state.dims {
		values[i] = normalized[i].Member
		outCoords[i] = Coord{Dim: dim.Name, Member: normalized[i].Member}
	}
	agg := state.cells[coordinateKey(values)]
	result := Cell{
		Coords:     outCoords,
		Measures:   make(map[string]float64, len(state.measures)),
		LowerBound: make(map[string]bool, len(state.measures)),
	}
	for _, measure := range state.measures {
		result.Measures[measure.Name] = aggregateValue(agg, measure)
		result.LowerBound[measure.Name] = aggregateLower(agg, measure.Name)
	}
	return result, nil
}

// Slice aggregates the cube under a set of fixed dimension members.
func (m *PivotCubeMaterializer) Slice(cube string, fixed map[string]string) (View, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	state, ok := m.cubes[cube]
	if !ok {
		return View{}, ErrUnknownCube
	}

	type filter struct {
		index   int
		allowed map[string]struct{}
	}
	fixedNames := make([]string, 0, len(fixed))
	for dimName := range fixed {
		if _, ok := state.dimIndex[dimName]; !ok {
			return View{}, ErrUnknownDimension
		}
		fixedNames = append(fixedNames, dimName)
	}
	sort.Strings(fixedNames)
	filters := make([]filter, 0, len(fixed))
	for _, dimName := range fixedNames {
		idx := state.dimIndex[dimName]
		member := fixed[dimName]
		allowed, ok := state.hierarchyClosure(idx, member)
		if !ok {
			return View{}, ErrUnknownMember
		}
		filters = append(filters, filter{index: idx, allowed: allowed})
	}

	combined := newEmptyAgg(state)
	matches := make([]*cellAgg, 0, len(state.cells))
	for _, key := range state.cellKeys {
		agg := state.cells[key]
		matched := true
		for _, filter := range filters {
			if _, ok := filter.allowed[agg.coords[filter.index]]; !ok {
				matched = false
				break
			}
		}
		if matched {
			mergeAggregate(state, combined, agg)
			matches = append(matches, agg)
		}
	}

	folded := false
	for idx, dim := range state.dims {
		if _, isFixed := fixed[dim.Name]; isFixed {
			continue
		}
		info := state.foldForDimension(idx)
		if !info.folded {
			continue
		}
		for _, agg := range matches {
			if _, ok := info.foldedMembers[agg.coords[idx]]; ok {
				folded = true
				break
			}
		}
		if folded {
			break
		}
	}

	view := View{
		Fixed:    cloneStringMap(fixed),
		Measures: make(map[string]float64, len(state.measures)),
		Folded:   folded,
	}
	for _, measure := range state.measures {
		view.Measures[measure.Name] = aggregateValue(combined, measure)
		if aggregateLower(combined, measure.Name) {
			view.LowerBound = true
		}
	}
	return view, nil
}

// Pivot builds a two dimensional pivot grid.
func (m *PivotCubeMaterializer) Pivot(cube string, rowDim, colDim, measure string) (Grid, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	state, ok := m.cubes[cube]
	if !ok {
		return Grid{}, ErrUnknownCube
	}
	rowIdx, ok := state.dimIndex[rowDim]
	if !ok {
		return Grid{}, ErrUnknownDimension
	}
	colIdx, ok := state.dimIndex[colDim]
	if !ok {
		return Grid{}, ErrUnknownDimension
	}
	if _, ok := state.measureIdx[measure]; !ok {
		return Grid{}, ErrUnknownMeasure
	}

	rowFold := state.foldForDimension(rowIdx)
	colFold := state.foldForDimension(colIdx)
	rowPos := indexLabels(rowFold.labels)
	colPos := indexLabels(colFold.labels)

	aggregates := make([][]*cellAgg, len(rowFold.labels))
	for r := range aggregates {
		aggregates[r] = make([]*cellAgg, len(colFold.labels))
	}
	for _, key := range state.cellKeys {
		agg := state.cells[key]
		rowLabel, ok := rowFold.labelOf[agg.coords[rowIdx]]
		if !ok {
			continue
		}
		colLabel, ok := colFold.labelOf[agg.coords[colIdx]]
		if !ok {
			continue
		}
		r := rowPos[rowLabel]
		c := colPos[colLabel]
		if aggregates[r][c] == nil {
			aggregates[r][c] = newEmptyAgg(state)
		}
		mergeAggregate(state, aggregates[r][c], agg)
	}

	grid := Grid{
		RowDim:  rowDim,
		ColDim:  colDim,
		Measure: measure,
		Rows:    append([]string(nil), rowFold.labels...),
		Cols:    append([]string(nil), colFold.labels...),
		Values:  make([][]float64, len(rowFold.labels)),
		Folded:  rowFold.folded || colFold.folded,
	}
	for r := range grid.Values {
		grid.Values[r] = make([]float64, len(colFold.labels))
		for c := range grid.Values[r] {
			agg := aggregates[r][c]
			if agg != nil {
				grid.Values[r][c] = measureValue(state, agg, measure)
			}
		}
	}
	return grid, nil
}

// TopK returns the highest ranked members of one dimension.
func (m *PivotCubeMaterializer) TopK(cube string, dim string, k int) ([]Member, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	state, ok := m.cubes[cube]
	if !ok {
		return nil, ErrUnknownCube
	}
	if k <= 0 {
		return nil, ErrInvalidK
	}
	idx, ok := state.dimIndex[dim]
	if !ok {
		return nil, ErrUnknownDimension
	}
	if len(state.measures) == 0 {
		return []Member{}, nil
	}

	perMember := state.memberAggregates(idx)
	primary := state.measures[0]
	members := make([]Member, 0, len(perMember))
	for name, agg := range perMember {
		members = append(members, Member{Name: name, Total: measureValue(state, agg, primary.Name)})
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].Total == members[j].Total {
			return members[i].Name < members[j].Name
		}
		return members[i].Total > members[j].Total
	})

	info := state.foldForDimension(idx)
	if len(members) > k {
		members = members[:k]
	}
	for i := range members {
		if _, folded := info.foldedMembers[members[i].Name]; info.folded && folded {
			members[i].Folded = true
		}
	}
	return members, nil
}

// SetCellCap sets the global per-cube cell capacity.
func (m *PivotCubeMaterializer) SetCellCap(n int) error {
	if n <= 0 {
		return ErrInvalidCap
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cellCap = n
	return nil
}

// Stats reports bookkeeping for all cubes.
func (m *PivotCubeMaterializer) Stats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	stats := Stats{Cubes: len(m.cubes)}
	for _, state := range m.cubes {
		stats.Cells += len(state.cells)
		stats.Dims += len(state.dims)
		stats.Rows += len(state.rows)
		for _, members := range state.members {
			stats.Members += len(members)
		}
	}
	return stats
}

// Snapshot serialises cubes, members and cell aggregates.
func (m *PivotCubeMaterializer) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.cubes))
	for name := range m.cubes {
		names = append(names, name)
	}
	sort.Strings(names)

	payload := snapshotPayload{CellCap: m.cellCap, Cubes: make([]snapshotCube, 0, len(names))}
	for _, name := range names {
		state := m.cubes[name]
		payload.Cubes = append(payload.Cubes, snapshotCube{
			Name: name,
			Spec: cloneSpec(state.spec),
			Rows: cloneRows(state.rows),
		})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  raw,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces all cubes from a snapshot.
func (m *PivotCubeMaterializer) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.CellCap <= 0 {
		return ErrBadSnapshot
	}

	cubes := make(map[string]*cubeState, len(payload.Cubes))
	for _, snapshot := range payload.Cubes {
		if strings.TrimSpace(snapshot.Name) == "" {
			return ErrBadSnapshot
		}
		if _, ok := cubes[snapshot.Name]; ok {
			return ErrBadSnapshot
		}
		state, err := buildCubeState(snapshot.Name, snapshot.Spec, snapshot.Rows, payload.CellCap)
		if err != nil {
			return ErrBadSnapshot
		}
		cubes[snapshot.Name] = state
	}

	m.mu.Lock()
	m.cubes = cubes
	m.cellCap = payload.CellCap
	m.mu.Unlock()
	return nil
}

func normalizeSpec(spec CubeSpec) (CubeSpec, error) {
	if len(spec.Dims) == 0 || len(spec.Measures) == 0 {
		return CubeSpec{}, ErrEmptySpec
	}
	if len(spec.Dims) > MaxDimensions {
		return CubeSpec{}, ErrTooManyDimensions
	}

	dims := make([]DimSpec, len(spec.Dims))
	dimNames := make(map[string]struct{}, len(spec.Dims))
	for i, dim := range spec.Dims {
		if strings.TrimSpace(dim.Name) == "" {
			return CubeSpec{}, ErrEmptySpec
		}
		if _, ok := dimNames[dim.Name]; ok {
			return CubeSpec{}, ErrDuplicateDimension
		}
		dimNames[dim.Name] = struct{}{}
		cloned := dim
		cloned.Hierarchy = append([]HierarchyEdge(nil), dim.Hierarchy...)
		if cloned.MaxMembers <= 0 {
			cloned.MaxMembers = defaultMaxMembers
		}
		if cloned.Keep < 0 {
			cloned.Keep = 0
		}
		dims[i] = cloned
	}

	measures := make([]MeasureSpec, len(spec.Measures))
	measureNames := make(map[string]struct{}, len(spec.Measures))
	for i, measure := range spec.Measures {
		if strings.TrimSpace(measure.Name) == "" {
			return CubeSpec{}, ErrEmptySpec
		}
		if _, ok := measureNames[measure.Name]; ok {
			return CubeSpec{}, ErrDuplicateMeasure
		}
		measureNames[measure.Name] = struct{}{}
		switch measure.Kind {
		case MeasureSum, MeasureCount, MeasureMin, MeasureMax, MeasureDistinct:
		default:
			return CubeSpec{}, ErrUnknownMeasure
		}
		measures[i] = measure
	}
	return CubeSpec{Dims: dims, Measures: measures}, nil
}

func buildBaseState(name string, spec CubeSpec) *cubeState {
	state := &cubeState{
		name:       name,
		spec:       cloneSpec(spec),
		dims:       append([]DimSpec(nil), spec.Dims...),
		measures:   append([]MeasureSpec(nil), spec.Measures...),
		dimIndex:   make(map[string]int, len(spec.Dims)),
		measureIdx: make(map[string]int, len(spec.Measures)),
		members:    make([]map[string]struct{}, len(spec.Dims)),
		cells:      make(map[string]*cellAgg),
		children:   make([]map[string][]string, len(spec.Dims)),
	}
	for i, dim := range state.dims {
		state.dims[i].Hierarchy = append([]HierarchyEdge(nil), dim.Hierarchy...)
		state.dimIndex[dim.Name] = i
		state.members[i] = make(map[string]struct{})
		state.children[i] = make(map[string][]string)
		for _, edge := range dim.Hierarchy {
			if strings.TrimSpace(edge.Parent) == "" || strings.TrimSpace(edge.Child) == "" {
				continue
			}
			state.children[i][edge.Parent] = appendUniqueString(state.children[i][edge.Parent], edge.Child)
		}
	}
	for i, measure := range state.measures {
		state.measureIdx[measure.Name] = i
	}
	return state
}

func buildCubeState(name string, spec CubeSpec, rows []Row, cellCap int) (*cubeState, error) {
	normalized, err := normalizeSpec(spec)
	if err != nil {
		return nil, err
	}
	return prepareState(buildBaseState(name, normalized), rows, cellCap)
}

func prepareState(base *cubeState, input []Row, cellCap int) (*cubeState, error) {
	rows := make([]Row, 0, len(input))
	for _, row := range input {
		normalized, err := normalizeRow(base, row)
		if err != nil {
			return nil, err
		}
		rows = append(rows, normalized)
	}
	if len(rows) > MaxRetainedRows {
		return nil, ErrRowCapExceeded
	}

	members := make([]map[string]struct{}, len(base.dims))
	for i := range members {
		members[i] = make(map[string]struct{})
	}
	for _, row := range rows {
		for i, dim := range base.dims {
			members[i][row.Members[dim.Name]] = struct{}{}
		}
	}
	for i, dim := range base.dims {
		if len(members[i]) > dim.MaxMembers {
			return nil, ErrMemberCapExceeded
		}
	}

	cells := buildCells(base, rows)
	if len(cells) > cellCap {
		return nil, ErrCellCapExceeded
	}
	cellKeys := make([]string, 0, len(cells))
	for key := range cells {
		cellKeys = append(cellKeys, key)
	}
	sort.Strings(cellKeys)
	base.rows = rows
	base.members = members
	base.cells = cells
	base.cellKeys = cellKeys
	return base, nil
}

func normalizeRow(state *cubeState, row Row) (Row, error) {
	normalized := Row{
		Members:  make(map[string]string, len(state.dims)),
		Measures: make(map[string]float64, len(row.Measures)),
		Distinct: make(map[string]string, len(row.Distinct)),
	}
	for _, dim := range state.dims {
		member, ok := row.Members[dim.Name]
		if !ok || strings.TrimSpace(member) == "" {
			return Row{}, ErrRowShape
		}
		normalized.Members[dim.Name] = member
	}
	for name := range row.Members {
		if _, ok := state.dimIndex[name]; !ok {
			return Row{}, ErrRowShape
		}
	}
	for name, value := range row.Measures {
		normalized.Measures[name] = value
	}
	for name, value := range row.Distinct {
		normalized.Distinct[name] = value
	}
	return normalized, nil
}

func rowsEqual(state *cubeState, a, b Row) bool {
	for _, dim := range state.dims {
		if a.Members[dim.Name] != b.Members[dim.Name] {
			return false
		}
	}
	if len(a.Measures) != len(b.Measures) {
		return false
	}
	for name, av := range a.Measures {
		bv, ok := b.Measures[name]
		if !ok || !floatEqual(av, bv) {
			return false
		}
	}
	if len(a.Distinct) != len(b.Distinct) {
		return false
	}
	for name, av := range a.Distinct {
		if bv, ok := b.Distinct[name]; !ok || av != bv {
			return false
		}
	}
	return true
}

func floatEqual(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func buildCells(state *cubeState, rows []Row) map[string]*cellAgg {
	cells := make(map[string]*cellAgg)
	values := make([]string, len(state.dims))
	for _, row := range rows {
		for i, dim := range state.dims {
			values[i] = row.Members[dim.Name]
		}
		key := coordinateKey(values)
		agg := cells[key]
		if agg == nil {
			agg = newCellAgg(state, values)
			cells[key] = agg
		}
		agg.rowCount++
		for _, measure := range state.measures {
			switch measure.Kind {
			case MeasureSum:
				agg.sums[measure.Name] += row.Measures[measure.Name]
			case MeasureCount:
				// rowCount is the count measure.
			case MeasureMin:
				value, ok := row.Measures[measure.Name]
				if !ok {
					continue
				}
				if agg.minSamples[measure.Name] < detailRetention {
					if !agg.minSeen[measure.Name] || value < agg.mins[measure.Name] {
						agg.mins[measure.Name] = value
						agg.minSeen[measure.Name] = true
					}
				} else {
					agg.lower[measure.Name] = true
				}
				agg.minSamples[measure.Name]++
			case MeasureMax:
				value, ok := row.Measures[measure.Name]
				if !ok {
					continue
				}
				if agg.maxSamples[measure.Name] < detailRetention {
					if !agg.maxSeen[measure.Name] || value > agg.maxs[measure.Name] {
						agg.maxs[measure.Name] = value
						agg.maxSeen[measure.Name] = true
					}
				} else {
					agg.lower[measure.Name] = true
				}
				agg.maxSamples[measure.Name]++
			case MeasureDistinct:
				value, ok := row.Distinct[measure.Name]
				if !ok {
					continue
				}
				set := agg.distinct[measure.Name]
				if set == nil {
					set = make(map[string]struct{})
					agg.distinct[measure.Name] = set
				}
				if _, ok := set[value]; ok {
					continue
				}
				if len(set) < maxDistinctPerCell {
					set[value] = struct{}{}
				} else {
					agg.lower[measure.Name] = true
				}
			}
		}
	}
	return cells
}

func newCellAgg(state *cubeState, coords []string) *cellAgg {
	agg := newEmptyAgg(state)
	agg.coords = append([]string(nil), coords...)
	return agg
}

func newEmptyAgg(state *cubeState) *cellAgg {
	agg := &cellAgg{
		sums:       make(map[string]float64, len(state.measures)),
		mins:       make(map[string]float64, len(state.measures)),
		maxs:       make(map[string]float64, len(state.measures)),
		minSeen:    make(map[string]bool, len(state.measures)),
		maxSeen:    make(map[string]bool, len(state.measures)),
		minSamples: make(map[string]int, len(state.measures)),
		maxSamples: make(map[string]int, len(state.measures)),
		distinct:   make(map[string]map[string]struct{}, len(state.measures)),
		lower:      make(map[string]bool, len(state.measures)),
	}
	return agg
}

func mergeAggregate(state *cubeState, dst, src *cellAgg) {
	if dst == nil || src == nil {
		return
	}
	dst.rowCount += src.rowCount
	for _, measure := range state.measures {
		switch measure.Kind {
		case MeasureSum:
			dst.sums[measure.Name] += src.sums[measure.Name]
		case MeasureCount:
			// rowCount already combined.
		case MeasureMin:
			if src.minSeen[measure.Name] {
				if !dst.minSeen[measure.Name] || src.mins[measure.Name] < dst.mins[measure.Name] {
					dst.mins[measure.Name] = src.mins[measure.Name]
					dst.minSeen[measure.Name] = true
				}
			}
			if src.lower[measure.Name] {
				dst.lower[measure.Name] = true
			}
		case MeasureMax:
			if src.maxSeen[measure.Name] {
				if !dst.maxSeen[measure.Name] || src.maxs[measure.Name] > dst.maxs[measure.Name] {
					dst.maxs[measure.Name] = src.maxs[measure.Name]
					dst.maxSeen[measure.Name] = true
				}
			}
			if src.lower[measure.Name] {
				dst.lower[measure.Name] = true
			}
		case MeasureDistinct:
			dstSet := dst.distinct[measure.Name]
			if dstSet == nil {
				dstSet = make(map[string]struct{})
				dst.distinct[measure.Name] = dstSet
			}
			for value := range src.distinct[measure.Name] {
				if _, ok := dstSet[value]; ok {
					continue
				}
				if len(dstSet) < maxDistinctPerCell {
					dstSet[value] = struct{}{}
				} else {
					dst.lower[measure.Name] = true
				}
			}
			if src.lower[measure.Name] {
				dst.lower[measure.Name] = true
			}
		}
	}
}

func aggregateValue(agg *cellAgg, measure MeasureSpec) float64 {
	if agg == nil {
		return 0
	}
	switch measure.Kind {
	case MeasureSum:
		return agg.sums[measure.Name]
	case MeasureCount:
		return float64(agg.rowCount)
	case MeasureMin:
		return agg.mins[measure.Name]
	case MeasureMax:
		return agg.maxs[measure.Name]
	case MeasureDistinct:
		count := len(agg.distinct[measure.Name])
		if agg.lower[measure.Name] {
			count++
		}
		return float64(count)
	default:
		return 0
	}
}

func aggregateLower(agg *cellAgg, measureName string) bool {
	return agg != nil && agg.lower[measureName]
}

func measureValue(state *cubeState, agg *cellAgg, measureName string) float64 {
	idx, ok := state.measureIdx[measureName]
	if !ok {
		return 0
	}
	return aggregateValue(agg, state.measures[idx])
}

func normalizeCoords(state *cubeState, coords []Coord) ([]Coord, error) {
	if len(coords) != len(state.dims) {
		return nil, ErrCoordShape
	}
	normalized := make([]Coord, len(state.dims))
	seen := make([]bool, len(state.dims))
	for _, coord := range coords {
		idx, ok := state.dimIndex[coord.Dim]
		if !ok {
			return nil, ErrUnknownDimension
		}
		if seen[idx] {
			return nil, ErrCoordShape
		}
		seen[idx] = true
		normalized[idx] = Coord{Dim: state.dims[idx].Name, Member: coord.Member}
	}
	return normalized, nil
}

func (state *cubeState) hierarchyClosure(idx int, root string) (map[string]struct{}, bool) {
	allowed := make(map[string]struct{})
	stack := []string{root}
	for len(stack) > 0 {
		last := len(stack) - 1
		node := stack[last]
		stack = stack[:last]
		if _, ok := allowed[node]; ok {
			continue
		}
		allowed[node] = struct{}{}
		stack = append(stack, state.children[idx][node]...)
	}

	valid := false
	if _, ok := state.members[idx][root]; ok {
		valid = true
	}
	if len(state.children[idx][root]) > 0 {
		valid = true
	}
	if !valid {
		for member := range state.members[idx] {
			if _, ok := allowed[member]; ok {
				valid = true
				break
			}
		}
	}
	return allowed, valid
}

func (state *cubeState) foldForDimension(idx int) foldState {
	raw := make([]string, 0, len(state.members[idx]))
	for member := range state.members[idx] {
		raw = append(raw, member)
	}
	sort.Strings(raw)

	info := foldState{
		labels:        append([]string(nil), raw...),
		labelOf:       make(map[string]string, len(raw)),
		foldedMembers: make(map[string]struct{}),
	}
	sortWithOtherLast(info.labels)
	for _, member := range raw {
		info.labelOf[member] = member
	}

	keep := state.dims[idx].Keep
	if keep <= 0 {
		return info
	}

	candidates := make([]string, 0, len(raw))
	for _, member := range raw {
		if member != OtherBucket {
			candidates = append(candidates, member)
		}
	}
	perMember := state.memberAggregates(idx)
	primary := state.measures[0]
	sort.Slice(candidates, func(i, j int) bool {
		left := measureValue(state, perMember[candidates[i]], primary.Name)
		right := measureValue(state, perMember[candidates[j]], primary.Name)
		if left == right {
			return candidates[i] < candidates[j]
		}
		return left > right
	})
	if len(candidates) < keep {
		keep = len(candidates)
	}
	retained := make(map[string]struct{}, keep)
	for _, member := range candidates[:keep] {
		retained[member] = struct{}{}
	}
	for _, member := range raw {
		if _, ok := retained[member]; !ok {
			info.foldedMembers[member] = struct{}{}
		}
	}
	if len(info.foldedMembers) == 0 {
		return info
	}

	info.folded = true
	info.labels = make([]string, 0, len(retained)+1)
	for _, member := range raw {
		if _, ok := retained[member]; ok {
			info.labels = append(info.labels, member)
		}
	}
	info.labels = append(info.labels, OtherBucket)
	for member := range info.foldedMembers {
		info.labelOf[member] = OtherBucket
	}
	return info
}

func (state *cubeState) memberAggregates(idx int) map[string]*cellAgg {
	result := make(map[string]*cellAgg, len(state.members[idx]))
	for member := range state.members[idx] {
		result[member] = newEmptyAgg(state)
	}
	for _, key := range state.cellKeys {
		agg := state.cells[key]
		member := agg.coords[idx]
		target := result[member]
		if target == nil {
			target = newEmptyAgg(state)
			result[member] = target
		}
		mergeAggregate(state, target, agg)
	}
	return result
}

func coordinateKey(values []string) string {
	var builder strings.Builder
	for _, value := range values {
		builder.WriteString(strconv.Itoa(len(value)))
		builder.WriteByte(':')
		builder.WriteString(value)
	}
	return builder.String()
}

func indexLabels(labels []string) map[string]int {
	result := make(map[string]int, len(labels))
	for i, label := range labels {
		result[label] = i
	}
	return result
}

func sortWithOtherLast(labels []string) {
	sort.Strings(labels)
	for i, label := range labels {
		if label != OtherBucket {
			continue
		}
		copy(labels[i:], labels[i+1:])
		labels[len(labels)-1] = OtherBucket
		return
	}
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneSpec(spec CubeSpec) CubeSpec {
	cloned := CubeSpec{
		Dims:     make([]DimSpec, len(spec.Dims)),
		Measures: append([]MeasureSpec(nil), spec.Measures...),
	}
	for i, dim := range spec.Dims {
		cloned.Dims[i] = dim
		cloned.Dims[i].Hierarchy = append([]HierarchyEdge(nil), dim.Hierarchy...)
	}
	return cloned
}

func cloneRows(rows []Row) []Row {
	cloned := make([]Row, len(rows))
	for i, row := range rows {
		cloned[i] = Row{
			Members:  cloneStringMap(row.Members),
			Measures: make(map[string]float64, len(row.Measures)),
			Distinct: cloneStringMap(row.Distinct),
		}
		for name, value := range row.Measures {
			cloned[i].Measures[name] = value
		}
	}
	return cloned
}
