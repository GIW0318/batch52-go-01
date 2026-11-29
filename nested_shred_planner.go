package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// DefaultMaxDepth caps nesting levels in a declared schema.
	DefaultMaxDepth = 8
	// DefaultMaxRepLevel caps nested repeated levels in one path.
	DefaultMaxRepLevel = 3
	// DefaultMaxPaths caps the paths of one projection.
	DefaultMaxPaths = 64
)

var (
	ErrNoFields          = errors.New("schema needs at least one field")
	ErrBlankField        = errors.New("field name is blank")
	ErrDuplicateField    = errors.New("duplicate field name")
	ErrInvalidFieldKind  = errors.New("invalid field kind")
	ErrMissingElement    = errors.New("list field needs an element declaration")
	ErrUnsupportedShape  = errors.New("list of list is not supported")
	ErrSchemaTooDeep     = errors.New("schema exceeds maximum nesting depth")
	ErrTooManyRepLevels  = errors.New("path exceeds maximum repetition level")
	ErrNotDeclared       = errors.New("schema is not declared")
	ErrUnknownPath       = errors.New("path does not exist in the schema")
	ErrMalformedPath     = errors.New("malformed projection path")
	ErrNoPaths           = errors.New("projection needs at least one path")
	ErrTooManyPaths      = errors.New("projection exceeds maximum path count")
	ErrDuplicatePath     = errors.New("duplicate projection path")
	ErrNotScalar         = errors.New("path does not resolve to a scalar leaf")
	ErrInvalidProjection = errors.New("projection was not produced by this planner")
	ErrInvalidLimits     = errors.New("limits must be positive")
	ErrBadRow            = errors.New("row value does not match the declared schema")
	ErrBadChunk          = errors.New("column chunk does not match the projection")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// FieldKind selects the shape of one declared field.
type FieldKind int

const (
	// KindScalar is a leaf string value.
	KindScalar FieldKind = iota + 1
	// KindStruct is a nested record.
	KindStruct
	// KindList is a repeated field.
	KindList
)

// Field is one node of the declared schema.
type Field struct {
	Name    string
	Kind    FieldKind
	Fields  []Field
	Element *Field
}

// Schema is an ordered record declaration.
type Schema struct {
	Fields []Field
}

// ValueKind selects the runtime shape of one value.
type ValueKind int

const (
	// ValNull is an absent or null value.
	ValNull ValueKind = iota + 1
	// ValScalar is a leaf string value.
	ValScalar
	// ValStruct is a nested record value.
	ValStruct
	// ValList is a repeated value.
	ValList
)

// Value is one runtime field value.
type Value struct {
	Kind   ValueKind
	Scalar string
	Fields map[string]Value
	List   []Value
}

// Row is one record to shred.
type Row struct {
	Fields map[string]Value
}

// Column is one shredded output column.
type Column struct {
	Path   string
	Rep    []int
	Def    []int
	Values []string
	Valid  []bool
}

// ColumnMeta describes one projected column.
type ColumnMeta struct {
	Path   string
	MaxRep int
	MaxDef int
}

// Chunk groups the columns produced from one row.
type Chunk struct {
	Columns []Column
}

// Projection is an immutable plan produced by Plan.
type Projection struct {
	valid      bool
	owner      *NestedShredPlanner
	generation uint64
	paths      []string
	kinds      [][]FieldKind
	metas      []ColumnMeta
	compiled   []compiledPath
}

type compiledStep struct {
	name        string
	kind        FieldKind
	elementKind FieldKind
}

type compiledPath struct {
	path      string
	steps     []compiledStep
	maxRep    int
	maxDef    int
	listCount int
}

// Limits bounds schema depth, repetition and projection width.
type Limits struct {
	MaxDepth    int
	MaxRepLevel int
	MaxPaths    int
}

// Stats is a read only view of the planner.
type Stats struct {
	Declared      bool
	FieldCount    int
	PathsPlanned  uint64
	RowsShredded  uint64
	RowsAssembled uint64
	MaxDepth      int
	MaxRepLevel   int
	MaxPaths      int
}

type plannerCounters struct {
	PathsPlanned  uint64
	RowsShredded  uint64
	RowsAssembled uint64
}

type atomicCounters struct {
	pathsPlanned  atomic.Uint64
	rowsShredded  atomic.Uint64
	rowsAssembled atomic.Uint64
}

func (c *atomicCounters) snapshot() plannerCounters {
	return plannerCounters{
		PathsPlanned:  c.pathsPlanned.Load(),
		RowsShredded:  c.rowsShredded.Load(),
		RowsAssembled: c.rowsAssembled.Load(),
	}
}

func (c *atomicCounters) replace(src plannerCounters) {
	c.pathsPlanned.Store(src.PathsPlanned)
	c.rowsShredded.Store(src.RowsShredded)
	c.rowsAssembled.Store(src.RowsAssembled)
}

type plannerSnapshot struct {
	Version  int             `json:"version"`
	Declared bool            `json:"declared"`
	Schema   Schema          `json:"schema"`
	Limits   Limits          `json:"limits"`
	Counters plannerCounters `json:"counters"`
}

const plannerSnapshotVersion = 1

// NestedShredPlanner shreds nested rows into column chunks and back.
type NestedShredPlanner struct {
	mu sync.RWMutex

	declared   bool
	schema     Schema
	limits     Limits
	fieldCount int
	generation uint64
	counters   atomicCounters
}

// NewNestedShredPlanner returns a planner with default limits.
func NewNestedShredPlanner() *NestedShredPlanner {
	return &NestedShredPlanner{limits: Limits{
		MaxDepth:    DefaultMaxDepth,
		MaxRepLevel: DefaultMaxRepLevel,
		MaxPaths:    DefaultMaxPaths,
	}}
}

// Declare installs the record schema.
func (p *NestedShredPlanner) Declare(schema Schema) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(schema.Fields) == 0 {
		return ErrNoFields
	}
	info, err := validateSchema(schema, p.limits)
	if err != nil {
		return err
	}

	p.schema = cloneSchema(schema)
	p.declared = true
	p.fieldCount = info.fieldCount
	p.generation++
	return nil
}

// Plan validates the projection paths and freezes the plan.
func (p *NestedShredPlanner) Plan(paths []string) (Projection, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.declared {
		return Projection{}, ErrNotDeclared
	}
	if len(paths) == 0 {
		return Projection{}, ErrNoPaths
	}
	if len(paths) > p.limits.MaxPaths {
		return Projection{}, ErrTooManyPaths
	}

	parsed := make([][]string, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for i, path := range paths {
		parts, err := parsePath(path)
		if err != nil {
			return Projection{}, err
		}
		key := pathKey(parts)
		if _, ok := seen[key]; ok {
			return Projection{}, ErrDuplicatePath
		}
		seen[key] = struct{}{}
		parsed[i] = parts
	}

	proj := Projection{
		valid:      true,
		owner:      p,
		generation: p.generation,
		paths:      append([]string(nil), paths...),
		kinds:      make([][]FieldKind, len(paths)),
		metas:      make([]ColumnMeta, len(paths)),
		compiled:   make([]compiledPath, len(paths)),
	}
	for i, parts := range parsed {
		steps, err := resolvePath(p.schema.Fields, parts)
		if err != nil {
			return Projection{}, err
		}
		last := steps[len(steps)-1]
		if last.kind == KindStruct || (last.kind == KindList && last.elementKind != KindScalar) {
			return Projection{}, ErrNotScalar
		}

		listCount := 0
		kinds := make([]FieldKind, len(steps))
		for j, step := range steps {
			kinds[j] = step.kind
			if step.kind == KindList {
				listCount++
			}
		}
		cp := compiledPath{
			path:      paths[i],
			steps:     steps,
			maxRep:    listCount,
			maxDef:    len(steps) + listCount,
			listCount: listCount,
		}
		proj.kinds[i] = kinds
		proj.compiled[i] = cp
		proj.metas[i] = ColumnMeta{Path: paths[i], MaxRep: cp.maxRep, MaxDef: cp.maxDef}
	}

	p.counters.pathsPlanned.Add(uint64(len(paths)))
	return proj, nil
}

// Shred splits one row into column chunks following the projection.
func (p *NestedShredPlanner) Shred(row Row, proj Projection) (Chunk, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.projectionValidLocked(proj) {
		return Chunk{}, ErrInvalidProjection
	}

	chunk := Chunk{Columns: make([]Column, len(proj.compiled))}
	for i, cp := range proj.compiled {
		col := Column{Path: cp.path}
		if err := shredCompiledPath(row.Fields, cp, &col); err != nil {
			return Chunk{}, err
		}
		chunk.Columns[i] = col
	}
	p.counters.rowsShredded.Add(1)
	return chunk, nil
}

// Assemble rebuilds one projected row from column chunks.
func (p *NestedShredPlanner) Assemble(chunks []Chunk, proj Projection) (Row, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.projectionValidLocked(proj) {
		return Row{}, ErrInvalidProjection
	}
	byPath, err := collectColumns(chunks, proj)
	if err != nil {
		return Row{}, err
	}

	fields := make(map[string]Value)
	for _, cp := range proj.compiled {
		col := byPath[cp.path]
		value, err := decodeColumn(cp, col)
		if err != nil {
			return Row{}, err
		}
		if err := mergeRecord(fields, map[string]Value{cp.steps[0].name: value}); err != nil {
			return Row{}, err
		}
	}
	p.counters.rowsAssembled.Add(1)
	return Row{Fields: fields}, nil
}

// Depth reports the nesting depth of one declared path.
func (p *NestedShredPlanner) Depth(path string) (int, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.declared {
		return 0, ErrNotDeclared
	}
	parts, err := parsePath(path)
	if err != nil {
		return 0, err
	}
	steps, err := resolvePath(p.schema.Fields, parts)
	if err != nil {
		return 0, err
	}
	return len(steps), nil
}

// Columns returns the projected column metadata in request order.
func (p *NestedShredPlanner) Columns(proj Projection) []ColumnMeta {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.projectionValidLocked(proj) {
		return nil
	}
	return append([]ColumnMeta(nil), proj.metas...)
}

// SetLimits changes the schema, repetition and path limits.
func (p *NestedShredPlanner) SetLimits(l Limits) error {
	if l.MaxDepth <= 0 || l.MaxRepLevel <= 0 || l.MaxPaths <= 0 {
		return ErrInvalidLimits
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.declared {
		if _, err := validateSchema(p.schema, l); err != nil {
			return err
		}
	}
	p.limits = l
	return nil
}

// Stats returns a snapshot of the planner counters.
func (p *NestedShredPlanner) Stats() Stats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return Stats{
		Declared:      p.declared,
		FieldCount:    p.fieldCount,
		PathsPlanned:  p.counters.pathsPlanned.Load(),
		RowsShredded:  p.counters.rowsShredded.Load(),
		RowsAssembled: p.counters.rowsAssembled.Load(),
		MaxDepth:      p.limits.MaxDepth,
		MaxRepLevel:   p.limits.MaxRepLevel,
		MaxPaths:      p.limits.MaxPaths,
	}
}

// Snapshot serialises the schema, limits and counters.
func (p *NestedShredPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := plannerSnapshot{
		Version:  plannerSnapshotVersion,
		Declared: p.declared,
		Schema:   cloneSchema(p.schema),
		Limits:   p.limits,
		Counters: p.counters.snapshot(),
	}
	return json.Marshal(payload)
}

// Restore replaces the whole planner from a snapshot payload.
func (p *NestedShredPlanner) Restore(payload []byte) error {
	snap, err := decodeSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != plannerSnapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Limits.MaxDepth <= 0 || snap.Limits.MaxRepLevel <= 0 || snap.Limits.MaxPaths <= 0 {
		return ErrBadSnapshot
	}

	fieldCount := 0
	if snap.Declared {
		if len(snap.Schema.Fields) == 0 {
			return ErrBadSnapshot
		}
		info, err := validateSchema(snap.Schema, snap.Limits)
		if err != nil {
			return ErrBadSnapshot
		}
		fieldCount = info.fieldCount
	} else if len(snap.Schema.Fields) != 0 {
		return ErrBadSnapshot
	}

	schema := cloneSchema(snap.Schema)
	p.mu.Lock()
	p.declared = snap.Declared
	p.schema = schema
	p.limits = snap.Limits
	p.fieldCount = fieldCount
	p.counters.replace(snap.Counters)
	p.generation++
	p.mu.Unlock()
	return nil
}

type schemaInfo struct {
	fieldCount int
	maxDepth   int
	maxRep     int
}

func validateSchema(schema Schema, limits Limits) (schemaInfo, error) {
	info := schemaInfo{}
	if err := validateRecordFields(schema.Fields, 0, 0, &info); err != nil {
		return schemaInfo{}, err
	}
	if info.maxDepth > limits.MaxDepth {
		return schemaInfo{}, ErrSchemaTooDeep
	}
	if info.maxRep > limits.MaxRepLevel {
		return schemaInfo{}, ErrTooManyRepLevels
	}
	return info, nil
}

func validateRecordFields(fields []Field, depth, rep int, info *schemaInfo) error {
	seen := make(map[string]struct{}, len(fields))
	for i := range fields {
		field := &fields[i]
		info.fieldCount++
		if strings.TrimSpace(field.Name) == "" {
			return ErrBlankField
		}
		if _, ok := seen[field.Name]; ok {
			return ErrDuplicateField
		}
		seen[field.Name] = struct{}{}

		fieldDepth := depth + 1
		if fieldDepth > info.maxDepth {
			info.maxDepth = fieldDepth
		}
		switch field.Kind {
		case KindScalar:
			if len(field.Fields) != 0 || field.Element != nil {
				return ErrInvalidFieldKind
			}
			if rep > info.maxRep {
				info.maxRep = rep
			}
		case KindStruct:
			if len(field.Fields) == 0 || field.Element != nil {
				return ErrInvalidFieldKind
			}
			if err := validateRecordFields(field.Fields, fieldDepth, rep, info); err != nil {
				return err
			}
		case KindList:
			if field.Element == nil {
				return ErrMissingElement
			}
			if len(field.Fields) != 0 {
				return ErrInvalidFieldKind
			}
			elem := field.Element
			info.fieldCount++
			if strings.TrimSpace(elem.Name) == "" {
				return ErrBlankField
			}
			switch elem.Kind {
			case KindList:
				return ErrUnsupportedShape
			case KindScalar:
				if len(elem.Fields) != 0 || elem.Element != nil {
					return ErrInvalidFieldKind
				}
				if rep+1 > info.maxRep {
					info.maxRep = rep + 1
				}
			case KindStruct:
				if len(elem.Fields) == 0 || elem.Element != nil {
					return ErrInvalidFieldKind
				}
				if err := validateRecordFields(elem.Fields, fieldDepth, rep+1, info); err != nil {
					return err
				}
			default:
				return ErrInvalidFieldKind
			}
		default:
			return ErrInvalidFieldKind
		}
	}
	return nil
}

func cloneSchema(schema Schema) Schema {
	return Schema{Fields: cloneFields(schema.Fields)}
}

func cloneFields(fields []Field) []Field {
	if fields == nil {
		return nil
	}
	out := make([]Field, len(fields))
	for i := range fields {
		out[i] = fields[i]
		out[i].Fields = cloneFields(fields[i].Fields)
		if fields[i].Element != nil {
			elem := cloneField(*fields[i].Element)
			out[i].Element = &elem
		}
	}
	return out
}

func cloneField(field Field) Field {
	out := field
	out.Fields = cloneFields(field.Fields)
	if field.Element != nil {
		elem := cloneField(*field.Element)
		out.Element = &elem
	}
	return out
}

func parsePath(path string) ([]string, error) {
	if path == "" {
		return nil, ErrMalformedPath
	}

	parts := make([]string, 0, strings.Count(path, ".")+1)
	var segment strings.Builder
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '\\':
			if i+1 >= len(path) {
				return nil, ErrMalformedPath
			}
			i++
			switch path[i] {
			case '.':
				segment.WriteByte('.')
			case '\\':
				segment.WriteByte('\\')
			default:
				return nil, ErrMalformedPath
			}
		case '.':
			if segment.Len() == 0 {
				return nil, ErrMalformedPath
			}
			parts = append(parts, segment.String())
			segment.Reset()
		default:
			segment.WriteByte(path[i])
		}
	}
	if segment.Len() == 0 {
		return nil, ErrMalformedPath
	}
	parts = append(parts, segment.String())
	return parts, nil
}

func pathKey(parts []string) string {
	var key strings.Builder
	for _, part := range parts {
		key.WriteString(strconv.Itoa(len(part)))
		key.WriteByte(':')
		key.WriteString(part)
	}
	return key.String()
}

func resolvePath(fields []Field, parts []string) ([]compiledStep, error) {
	steps := make([]compiledStep, 0, len(parts))
	current := fields
	for i, part := range parts {
		var found *Field
		for j := range current {
			if current[j].Name == part {
				found = &current[j]
				break
			}
		}
		if found == nil {
			return nil, ErrUnknownPath
		}

		step := compiledStep{name: part, kind: found.Kind}
		if found.Kind == KindList && found.Element != nil {
			step.elementKind = found.Element.Kind
		}
		steps = append(steps, step)
		if i == len(parts)-1 {
			break
		}

		switch found.Kind {
		case KindStruct:
			current = found.Fields
		case KindList:
			if found.Element == nil || found.Element.Kind != KindStruct {
				return nil, ErrUnknownPath
			}
			current = found.Element.Fields
		default:
			return nil, ErrUnknownPath
		}
	}
	return steps, nil
}

func (p *NestedShredPlanner) projectionValidLocked(proj Projection) bool {
	return p.declared && proj.valid && proj.owner == p && proj.generation == p.generation &&
		len(proj.paths) == len(proj.compiled) && len(proj.paths) == len(proj.metas) && len(proj.paths) > 0
}

func shredCompiledPath(fields map[string]Value, cp compiledPath, col *Column) error {
	return shredStep(fields, cp.steps, 0, 0, 0, 0, col)
}

func shredStep(fields map[string]Value, steps []compiledStep, stepIndex, def, rep, listDepth int, col *Column) error {
	step := steps[stepIndex]
	value, ok := fields[step.name]
	absent := !ok || value.Kind == 0 || value.Kind == ValNull
	if absent {
		appendColumnEntry(col, rep, def, "", false)
		return nil
	}

	switch step.kind {
	case KindScalar:
		if value.Kind != ValScalar {
			return ErrBadRow
		}
		appendColumnEntry(col, rep, def+1, value.Scalar, true)
	case KindStruct:
		if value.Kind != ValStruct {
			return ErrBadRow
		}
		return shredStep(value.Fields, steps, stepIndex+1, def+1, rep, listDepth, col)
	case KindList:
		if value.Kind != ValList {
			return ErrBadRow
		}
		if len(value.List) == 0 {
			appendColumnEntry(col, rep, def+1, "", false)
			return nil
		}

		currentDepth := listDepth + 1
		for i, element := range value.List {
			elementRep := rep
			if i > 0 {
				elementRep = currentDepth
			}
			if element.Kind == 0 || element.Kind == ValNull {
				appendColumnEntry(col, elementRep, def+2, "", false)
				continue
			}
			if stepIndex == len(steps)-1 {
				if element.Kind != ValScalar {
					return ErrBadRow
				}
				appendColumnEntry(col, elementRep, def+2, element.Scalar, true)
				continue
			}
			if element.Kind != ValStruct {
				return ErrBadRow
			}
			if err := shredStep(element.Fields, steps, stepIndex+1, def+2, elementRep, currentDepth, col); err != nil {
				return err
			}
		}
	default:
		return ErrBadRow
	}
	return nil
}

func appendColumnEntry(col *Column, rep, def int, value string, valid bool) {
	col.Rep = append(col.Rep, rep)
	col.Def = append(col.Def, def)
	col.Values = append(col.Values, value)
	col.Valid = append(col.Valid, valid)
}

func collectColumns(chunks []Chunk, proj Projection) (map[string]Column, error) {
	total := 0
	for _, chunk := range chunks {
		total += len(chunk.Columns)
	}
	if total != len(proj.compiled) {
		return nil, ErrBadChunk
	}

	compiled := make(map[string]compiledPath, len(proj.compiled))
	for _, cp := range proj.compiled {
		compiled[cp.path] = cp
	}
	byPath := make(map[string]Column, len(proj.compiled))
	for _, chunk := range chunks {
		for _, col := range chunk.Columns {
			cp, ok := compiled[col.Path]
			if !ok {
				return nil, ErrBadChunk
			}
			if _, duplicate := byPath[col.Path]; duplicate {
				return nil, ErrBadChunk
			}
			if err := validateColumn(col, cp); err != nil {
				return nil, err
			}
			byPath[col.Path] = col
		}
	}
	for _, cp := range proj.compiled {
		if _, ok := byPath[cp.path]; !ok {
			return nil, ErrBadChunk
		}
	}
	return byPath, nil
}

func validateColumn(col Column, cp compiledPath) error {
	n := len(col.Rep)
	if n == 0 || len(col.Def) != n || len(col.Values) != n || len(col.Valid) != n {
		return ErrBadChunk
	}
	if col.Rep[0] != 0 {
		return ErrBadChunk
	}
	thresholds := listDefinitionThresholds(cp.steps)
	leafIsList := cp.steps[len(cp.steps)-1].kind == KindList
	for i := 0; i < n; i++ {
		if col.Rep[i] < 0 || col.Rep[i] > cp.maxRep {
			return ErrBadChunk
		}
		if col.Def[i] < 0 || col.Def[i] > cp.maxDef {
			return ErrBadChunk
		}
		if i > 0 && col.Rep[i] == 0 {
			return ErrBadChunk
		}
		maxDefinedRep := 0
		for _, threshold := range thresholds {
			if col.Def[i] >= threshold {
				maxDefinedRep++
				continue
			}
			break
		}
		if col.Rep[i] > maxDefinedRep {
			return ErrBadChunk
		}
		if col.Valid[i] && col.Def[i] != cp.maxDef {
			return ErrBadChunk
		}
		if !leafIsList && col.Def[i] == cp.maxDef && !col.Valid[i] {
			return ErrBadChunk
		}
	}
	return nil
}

func listDefinitionThresholds(steps []compiledStep) []int {
	thresholds := make([]int, 0, len(steps))
	defined := 0
	for _, step := range steps {
		if step.kind == KindList {
			defined += 2
			thresholds = append(thresholds, defined)
		} else {
			defined++
		}
	}
	return thresholds
}

type columnEvent struct {
	rep   int
	def   int
	value string
	valid bool
}

func decodeColumn(cp compiledPath, col Column) (Value, error) {
	events := make([]columnEvent, len(col.Rep))
	for i := range events {
		events[i] = columnEvent{
			rep:   col.Rep[i],
			def:   col.Def[i],
			value: col.Values[i],
			valid: col.Valid[i],
		}
	}
	return decodeStep(cp.steps, 0, 0, 0, events, 0, len(events))
}

func decodeStep(steps []compiledStep, stepIndex, defBefore, listDepth int, events []columnEvent, lo, hi int) (Value, error) {
	if lo >= hi {
		return Value{}, ErrBadChunk
	}
	step := steps[stepIndex]

	switch step.kind {
	case KindScalar:
		if hi-lo != 1 || stepIndex != len(steps)-1 {
			return Value{}, ErrBadChunk
		}
		event := events[lo]
		if event.def < defBefore+1 {
			if event.valid {
				return Value{}, ErrBadChunk
			}
			return Value{Kind: ValNull}, nil
		}
		if !event.valid {
			return Value{}, ErrBadChunk
		}
		return Value{Kind: ValScalar, Scalar: event.value}, nil
	case KindStruct:
		if stepIndex >= len(steps)-1 {
			return Value{}, ErrBadChunk
		}
		event := events[lo]
		if event.def < defBefore+1 {
			if hi-lo != 1 || event.valid {
				return Value{}, ErrBadChunk
			}
			return Value{Kind: ValNull}, nil
		}
		child, err := decodeStep(steps, stepIndex+1, defBefore+1, listDepth, events, lo, hi)
		if err != nil {
			return Value{}, err
		}
		return Value{Kind: ValStruct, Fields: map[string]Value{steps[stepIndex+1].name: child}}, nil
	case KindList:
		event := events[lo]
		if event.def < defBefore+1 {
			if hi-lo != 1 || event.valid {
				return Value{}, ErrBadChunk
			}
			return Value{Kind: ValNull}, nil
		}
		if event.def == defBefore+1 {
			if hi-lo != 1 || event.valid {
				return Value{}, ErrBadChunk
			}
			return Value{Kind: ValList, List: []Value{}}, nil
		}

		currentDepth := listDepth + 1
		starts := make([]int, 0, hi-lo)
		starts = append(starts, lo)
		for i := lo + 1; i < hi; i++ {
			if events[i].rep == currentDepth {
				starts = append(starts, i)
			}
		}
		starts = append(starts, hi)

		out := make([]Value, 0, len(starts)-1)
		for i := 0; i < len(starts)-1; i++ {
			groupLo := starts[i]
			groupHi := starts[i+1]
			first := events[groupLo]
			if first.def < defBefore+2 {
				return Value{}, ErrBadChunk
			}
			if stepIndex == len(steps)-1 {
				if groupHi-groupLo != 1 {
					return Value{}, ErrBadChunk
				}
				if first.valid {
					out = append(out, Value{Kind: ValScalar, Scalar: first.value})
				} else {
					out = append(out, Value{Kind: ValNull})
				}
				continue
			}
			child, err := decodeStep(steps, stepIndex+1, defBefore+2, currentDepth, events, groupLo, groupHi)
			if err != nil {
				return Value{}, err
			}
			out = append(out, Value{Kind: ValStruct, Fields: map[string]Value{steps[stepIndex+1].name: child}})
		}
		return Value{Kind: ValList, List: out}, nil
	default:
		return Value{}, ErrBadChunk
	}
}

func mergeRecord(dst, src map[string]Value) error {
	for name, value := range src {
		existing, ok := dst[name]
		if !ok {
			dst[name] = value
			continue
		}
		merged, err := mergeValue(existing, value)
		if err != nil {
			return err
		}
		dst[name] = merged
	}
	return nil
}

func mergeValue(left, right Value) (Value, error) {
	if left.Kind == ValNull && right.Kind == ValNull {
		return Value{Kind: ValNull}, nil
	}
	if left.Kind != right.Kind {
		return Value{}, ErrBadChunk
	}

	switch left.Kind {
	case ValScalar:
		if left.Scalar != right.Scalar {
			return Value{}, ErrBadChunk
		}
		return left, nil
	case ValStruct:
		fields := make(map[string]Value, len(left.Fields)+len(right.Fields))
		for name, value := range left.Fields {
			fields[name] = value
		}
		if err := mergeRecord(fields, right.Fields); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValStruct, Fields: fields}, nil
	case ValList:
		if len(left.List) != len(right.List) {
			return Value{}, ErrBadChunk
		}
		list := make([]Value, len(left.List))
		for i := range list {
			merged, err := mergeValue(left.List[i], right.List[i])
			if err != nil {
				return Value{}, err
			}
			list[i] = merged
		}
		return Value{Kind: ValList, List: list}, nil
	case ValNull:
		return Value{Kind: ValNull}, nil
	default:
		return Value{}, ErrBadChunk
	}
}

func decodeSnapshot(payload []byte) (plannerSnapshot, error) {
	var snapshot plannerSnapshot
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return plannerSnapshot{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return plannerSnapshot{}, ErrBadSnapshot
	}
	return snapshot, nil
}
