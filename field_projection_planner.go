package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidSchema   = errors.New("invalid schema")
	ErrDuplicateSchema = errors.New("duplicate schema")
	ErrDuplicateField  = errors.New("duplicate field")
	ErrUnknownSchema   = errors.New("unknown schema")
	ErrUnknownField    = errors.New("unknown field")
	ErrEmptySelection  = errors.New("empty selection")
	ErrBadSelection    = errors.New("malformed selection")
	ErrInvalidSubject  = errors.New("invalid subject")
	ErrBadMask         = errors.New("malformed mask path")
	ErrInvalidLimits   = errors.New("invalid limits")
	ErrLimitExceeded   = errors.New("projection limit exceeded")
	ErrPlanNotFound    = errors.New("projection plan not found")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	ActionInclude = "include"
	ActionHide    = "hide"
	ActionOmit    = "omit"
	ActionExclude = "exclude"
)

const (
	defaultMaxDepth           = 8
	defaultMaxFieldsPerObject = 32
	defaultMaxOutputNodes     = 1024
	defaultMaxDiagnostics     = 64
	snapshotVersion           = 1
	maskedValue               = "***"
)

// Field is one schema field, optionally with nested object or element fields.
type Field struct {
	Name   string
	Type   string
	Fields []Field
}

// Schema is one named field tree.
type Schema struct {
	Name   string
	Fields []Field
}

// Selection is the parsed field selection of one request.
type Selection struct {
	Include []string
	Exclude []string
}

// DocumentValue is one leaf value addressed by a dotted path.
type DocumentValue struct {
	Path  string
	Value string
}

// Document is the input or output of a projection.
type Document struct {
	Schema string
	Values []DocumentValue
}

// Subject is the caller identity used for masks.
type Subject struct {
	ID    string
	Roles []string
}

// PathAction is one resolved projection action.
type PathAction struct {
	Path   string
	Action string
}

// Plan is the frozen projection plan of one request.
type Plan struct {
	ID     string
	Schema string
	Paths  []PathAction
}

// Diagnostic reports one rejected path during a pre-check.
type Diagnostic struct {
	Path   string
	Reason string
}

// Report is the result of a projection pre-check.
type Report struct {
	Schema      string
	Paths       int
	Depth       int
	Diagnostics []Diagnostic
	Order       []string
}

// Limits carries the hard caps of the planner.
type Limits struct {
	MaxDepth           int
	MaxFieldsPerObject int
	MaxOutputNodes     int
	MaxDiagnostics     int
}

type pathPart struct {
	name    string
	indexes []int
}

type fieldPath struct {
	parts []pathPart
}

type schemaNode struct {
	name   string
	typ    string
	order  int
	fields []*schemaNode
	byName map[string]*schemaNode
}

func (n *schemaNode) isArray() bool {
	return n.typ == "array" || strings.HasSuffix(n.typ, "[]")
}

type leafTemplate struct {
	path  fieldPath
	order int
}

type compiledSchema struct {
	name   string
	fields []*schemaNode
	byName map[string]*schemaNode
	leaves []leafTemplate
}

type planPattern struct {
	path  fieldPath
	order int
}

type maskRule struct {
	path   fieldPath
	action string
}

type maskEntry struct {
	subject Subject
	rules   map[string]maskRule
}

type frozenPlan struct {
	plan     Plan
	schema   *compiledSchema
	patterns []planPattern
	excludes []fieldPath
	masks    []maskRule
	limits   Limits
}

type pathIssue int

const (
	pathOK pathIssue = iota
	pathUnknown
	pathMalformed
)

type selectionAnalysis struct {
	patterns          []planPattern
	effectiveIncludes []fieldPath
	excludes          []fieldPath
	diagnostics       []Diagnostic
	unknown           bool
	malformed         bool
	limitExceeded     bool
	maxPatternDepth   int
}

type snapshotState struct {
	Version int              `json:"version"`
	Schemas []snapshotSchema `json:"schemas"`
	Masks   []snapshotMask   `json:"masks"`
	Limits  snapshotLimits   `json:"limits"`
}

type snapshotSchema struct {
	Name   string          `json:"name"`
	Fields []snapshotField `json:"fields"`
}

type snapshotField struct {
	Name   string          `json:"name"`
	Type   string          `json:"type,omitempty"`
	Fields []snapshotField `json:"fields,omitempty"`
}

type snapshotMask struct {
	Schema    string               `json:"schema"`
	SubjectID string               `json:"subject_id"`
	Roles     []string             `json:"roles,omitempty"`
	Paths     []snapshotMaskAction `json:"paths"`
}

type snapshotMaskAction struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

type snapshotLimits struct {
	MaxDepth           int `json:"max_depth"`
	MaxFieldsPerObject int `json:"max_fields_per_object"`
	MaxOutputNodes     int `json:"max_output_nodes"`
	MaxDiagnostics     int `json:"max_diagnostics"`
}

// FieldProjectionPlanner parses selections and projects documents.
type FieldProjectionPlanner struct {
	mu sync.RWMutex

	schemas     map[string]*compiledSchema
	schemaOrder []string
	masks       map[string]map[string]*maskEntry
	limits      Limits
	plans       map[string]*frozenPlan
	nextPlanSeq uint64
}

// NewFieldProjectionPlanner returns an empty planner.
func NewFieldProjectionPlanner() *FieldProjectionPlanner {
	return &FieldProjectionPlanner{
		schemas: make(map[string]*compiledSchema),
		masks:   make(map[string]map[string]*maskEntry),
		limits:  defaultLimits(),
		plans:   make(map[string]*frozenPlan),
	}
}

func defaultLimits() Limits {
	return Limits{
		MaxDepth:           defaultMaxDepth,
		MaxFieldsPerObject: defaultMaxFieldsPerObject,
		MaxOutputNodes:     defaultMaxOutputNodes,
		MaxDiagnostics:     defaultMaxDiagnostics,
	}
}

func limitsValid(l Limits) bool {
	return l.MaxDepth > 0 && l.MaxFieldsPerObject > 0 && l.MaxOutputNodes > 0 && l.MaxDiagnostics > 0
}

func effectiveLimits(l Limits) Limits {
	if limitsValid(l) {
		return l
	}
	return defaultLimits()
}

func (p *FieldProjectionPlanner) ensureInitLocked() {
	if p.schemas == nil {
		p.schemas = make(map[string]*compiledSchema)
	}
	if p.masks == nil {
		p.masks = make(map[string]map[string]*maskEntry)
	}
	if p.plans == nil {
		p.plans = make(map[string]*frozenPlan)
	}
	if !limitsValid(p.limits) {
		p.limits = defaultLimits()
	}
}

func normalizeSubject(s Subject) Subject {
	id := strings.TrimSpace(s.ID)
	roles := normalizeRoles(s.Roles)
	return Subject{ID: id, Roles: roles}
}

func normalizeRoles(roles []string) []string {
	seen := make(map[string]struct{}, len(roles))
	out := make([]string, 0, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		if _, ok := seen[role]; ok {
			continue
		}
		seen[role] = struct{}{}
		out = append(out, role)
	}
	sort.Strings(out)
	return out
}

func subjectKey(s Subject) string {
	s = normalizeSubject(s)
	return s.ID + "\x00" + strings.Join(s.Roles, "\x00")
}

func cloneStringSlice(in []string) []string {
	return append([]string(nil), in...)
}

func cloneInts(in []int) []int {
	return append([]int(nil), in...)
}

func cloneFieldPath(p fieldPath) fieldPath {
	out := fieldPath{parts: make([]pathPart, len(p.parts))}
	for i, part := range p.parts {
		out.parts[i] = pathPart{name: part.name, indexes: cloneInts(part.indexes)}
	}
	return out
}

func (p fieldPath) key() string {
	var b strings.Builder
	for i, part := range p.parts {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(part.name)
		for _, index := range part.indexes {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(index))
			b.WriteByte(']')
		}
	}
	return b.String()
}

func (p fieldPath) depth() int {
	return len(p.parts)
}

func checkPathAgainstSchema(s *compiledSchema, p fieldPath) pathIssue {
	fields := s.byName
	for i, part := range p.parts {
		field := fields[part.name]
		if field == nil {
			return pathUnknown
		}
		if len(part.indexes) > 0 && !field.isArray() {
			return pathMalformed
		}
		if i == len(p.parts)-1 {
			return pathOK
		}
		if len(field.fields) == 0 {
			return pathUnknown
		}
		fields = field.byName
	}
	return pathMalformed
}

func compileSchema(s Schema, limits Limits) (*compiledSchema, error) {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return nil, ErrInvalidSchema
	}
	fields, err := compileFields(s.Fields, 1, limits)
	if err != nil {
		return nil, err
	}
	compiled := &compiledSchema{
		name:   name,
		fields: fields,
		byName: make(map[string]*schemaNode, len(fields)),
	}
	for _, field := range fields {
		compiled.byName[field.name] = field
	}
	collectLeaves(fields, fieldPath{}, &compiled.leaves)
	return compiled, nil
}

func compileFields(in []Field, depth int, limits Limits) ([]*schemaNode, error) {
	if len(in) > limits.MaxFieldsPerObject {
		return nil, ErrLimitExceeded
	}
	if len(in) > 0 && depth > limits.MaxDepth {
		return nil, ErrLimitExceeded
	}
	out := make([]*schemaNode, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for order, raw := range in {
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			return nil, ErrInvalidSchema
		}
		if _, ok := seen[name]; ok {
			return nil, ErrDuplicateField
		}
		seen[name] = struct{}{}
		children, err := compileFields(raw.Fields, depth+1, limits)
		if err != nil {
			return nil, err
		}
		field := &schemaNode{
			name:   name,
			typ:    strings.ToLower(strings.TrimSpace(raw.Type)),
			order:  order,
			fields: children,
			byName: make(map[string]*schemaNode, len(children)),
		}
		for _, child := range children {
			field.byName[child.name] = child
		}
		out = append(out, field)
	}
	return out, nil
}

func collectLeaves(fields []*schemaNode, prefix fieldPath, out *[]leafTemplate) {
	for _, field := range fields {
		current := cloneFieldPath(prefix)
		current.parts = append(current.parts, pathPart{name: field.name})
		if len(field.fields) == 0 {
			*out = append(*out, leafTemplate{path: current, order: len(*out)})
			continue
		}
		collectLeaves(field.fields, current, out)
	}
}

func parseFieldPath(raw string) (fieldPath, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fieldPath{}, ErrBadSelection
	}
	segments := strings.Split(raw, ".")
	parts := make([]pathPart, 0, len(segments))
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return fieldPath{}, ErrBadSelection
		}

		nameEnd := strings.IndexByte(segment, '[')
		name := segment
		rest := ""
		if nameEnd >= 0 {
			name = segment[:nameEnd]
			rest = segment[nameEnd:]
		}
		name = strings.TrimSpace(name)
		if name == "" || name == "-" || strings.ContainsAny(name, "[]") {
			return fieldPath{}, ErrBadSelection
		}

		part := pathPart{name: name}
		for rest != "" {
			if rest[0] != '[' {
				return fieldPath{}, ErrBadSelection
			}
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				return fieldPath{}, ErrBadSelection
			}
			number := strings.TrimSpace(rest[1:end])
			if number == "" {
				return fieldPath{}, ErrBadSelection
			}
			for _, digit := range number {
				if digit < '0' || digit > '9' {
					return fieldPath{}, ErrBadSelection
				}
			}
			index, err := strconv.Atoi(number)
			if err != nil || index < 0 {
				return fieldPath{}, ErrBadSelection
			}
			part.indexes = append(part.indexes, index)
			rest = rest[end+1:]
			if rest != "" && rest[0] != '[' {
				return fieldPath{}, ErrBadSelection
			}
		}
		parts = append(parts, part)
	}
	return fieldPath{parts: parts}, nil
}

func dedupeFieldPaths(paths []fieldPath) []fieldPath {
	seen := make(map[string]struct{}, len(paths))
	out := make([]fieldPath, 0, len(paths))
	for _, path := range paths {
		key := path.key()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cloneFieldPath(path))
	}
	return out
}

func indexesPrefix(prefix, indexes []int) bool {
	if len(prefix) == 0 {
		return true
	}
	if len(prefix) > len(indexes) {
		return false
	}
	for i := range prefix {
		if prefix[i] != indexes[i] {
			return false
		}
	}
	return true
}

func pathCovers(pattern, target fieldPath) bool {
	if len(pattern.parts) > len(target.parts) {
		return false
	}
	for i, part := range pattern.parts {
		targetPart := target.parts[i]
		if part.name != targetPart.name || !indexesPrefix(part.indexes, targetPart.indexes) {
			return false
		}
	}
	return true
}

func compareIndexes(a, b []int) int {
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func compareSchemaPaths(s *compiledSchema, a, b fieldPath) int {
	left := s.byName
	right := s.byName
	shared := len(a.parts)
	if len(b.parts) < shared {
		shared = len(b.parts)
	}
	for i := 0; i < shared; i++ {
		leftField := left[a.parts[i].name]
		rightField := right[b.parts[i].name]
		if leftField == nil || rightField == nil {
			break
		}
		if leftField.order != rightField.order {
			if leftField.order < rightField.order {
				return -1
			}
			return 1
		}
		if cmp := compareIndexes(a.parts[i].indexes, b.parts[i].indexes); cmp != 0 {
			return cmp
		}
		left = leftField.byName
		right = rightField.byName
	}
	if len(a.parts) < len(b.parts) {
		return -1
	}
	if len(a.parts) > len(b.parts) {
		return 1
	}
	return strings.Compare(a.key(), b.key())
}

func sortSchemaPaths(s *compiledSchema, paths []fieldPath) {
	sort.SliceStable(paths, func(i, j int) bool {
		return compareSchemaPaths(s, paths[i], paths[j]) < 0
	})
}

func sortPatterns(s *compiledSchema, patterns []planPattern) {
	sort.SliceStable(patterns, func(i, j int) bool {
		return compareSchemaPaths(s, patterns[i].path, patterns[j].path) < 0
	})
}

func expandInclude(s *compiledSchema, include fieldPath) []planPattern {
	out := make([]planPattern, 0)
	for _, leaf := range s.leaves {
		if len(include.parts) > len(leaf.path.parts) {
			continue
		}
		matches := true
		for i := range include.parts {
			if include.parts[i].name != leaf.path.parts[i].name {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		path := cloneFieldPath(leaf.path)
		for i := range include.parts {
			path.parts[i].indexes = cloneInts(include.parts[i].indexes)
		}
		out = append(out, planPattern{path: path, order: leaf.order})
	}
	return out
}

func allLeafPatterns(s *compiledSchema) []planPattern {
	out := make([]planPattern, 0, len(s.leaves))
	for _, leaf := range s.leaves {
		out = append(out, planPattern{path: cloneFieldPath(leaf.path), order: leaf.order})
	}
	return out
}

func dedupePatterns(patterns []planPattern) []planPattern {
	seen := make(map[string]struct{}, len(patterns))
	out := make([]planPattern, 0, len(patterns))
	for _, pattern := range patterns {
		key := pattern.path.key()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, planPattern{path: cloneFieldPath(pattern.path), order: pattern.order})
	}
	return out
}

func analyzeSelection(s *compiledSchema, sel Selection, limits Limits) selectionAnalysis {
	result := selectionAnalysis{}
	diagnosticSeen := make(map[string]struct{})
	addDiagnostic := func(path, reason string) {
		key := path + "\x00" + reason
		if _, ok := diagnosticSeen[key]; ok {
			return
		}
		diagnosticSeen[key] = struct{}{}
		result.diagnostics = append(result.diagnostics, Diagnostic{Path: path, Reason: reason})
	}

	parsePaths := func(rawPaths []string, recordUnknown, recordMalformed bool) []fieldPath {
		valid := make([]fieldPath, 0, len(rawPaths))
		for _, raw := range rawPaths {
			path, err := parseFieldPath(raw)
			if err != nil {
				if recordMalformed {
					result.malformed = true
				}
				addDiagnostic(strings.TrimSpace(raw), "malformed path")
				continue
			}
			if path.depth() > limits.MaxDepth {
				result.limitExceeded = true
				continue
			}
			switch checkPathAgainstSchema(s, path) {
			case pathUnknown:
				if recordUnknown {
					result.unknown = true
				}
				addDiagnostic(path.key(), "unknown field")
			case pathMalformed:
				if recordMalformed {
					result.malformed = true
				}
				addDiagnostic(path.key(), "malformed path")
			default:
				valid = append(valid, path)
			}
		}
		return dedupeFieldPaths(valid)
	}

	includeInput := len(sel.Include) > 0
	includes := parsePaths(sel.Include, true, true)
	excludes := parsePaths(sel.Exclude, true, true)
	result.excludes = excludes

	var patterns []planPattern
	if includeInput {
		for _, include := range includes {
			patterns = append(patterns, expandInclude(s, include)...)
		}
	} else {
		patterns = allLeafPatterns(s)
	}
	patterns = dedupePatterns(patterns)

	filtered := make([]planPattern, 0, len(patterns))
	for _, pattern := range patterns {
		covered := false
		for _, exclude := range excludes {
			if pathCovers(exclude, pattern.path) {
				covered = true
				break
			}
		}
		if !covered {
			filtered = append(filtered, pattern)
		}
	}
	result.patterns = filtered
	sortPatterns(s, result.patterns)

	if includeInput {
		for _, include := range includes {
			covered := false
			for _, exclude := range excludes {
				if pathCovers(exclude, include) {
					covered = true
					break
				}
			}
			if !covered {
				result.effectiveIncludes = append(result.effectiveIncludes, include)
			}
		}
	} else {
		for _, pattern := range result.patterns {
			result.effectiveIncludes = append(result.effectiveIncludes, cloneFieldPath(pattern.path))
		}
	}
	sortSchemaPaths(s, result.effectiveIncludes)

	for _, pattern := range result.patterns {
		if pattern.path.depth() > result.maxPatternDepth {
			result.maxPatternDepth = pattern.path.depth()
		}
		if pattern.path.depth() > limits.MaxDepth {
			result.limitExceeded = true
		}
	}
	if len(result.diagnostics) > limits.MaxDiagnostics {
		result.limitExceeded = true
	}
	return result
}

func fieldsPerObjectExceeds(paths []fieldPath, maxFields int) bool {
	if maxFields <= 0 {
		return len(paths) > 0
	}
	groups := make(map[string]map[string]struct{})
	for _, path := range paths {
		for i, part := range path.parts {
			parent := fieldPath{parts: make([]pathPart, i)}
			for j := 0; j < i; j++ {
				parent.parts[j] = path.parts[j]
			}
			parentKey := parent.key()
			children := groups[parentKey]
			if children == nil {
				children = make(map[string]struct{})
				groups[parentKey] = children
			}
			children[part.name] = struct{}{}
			if len(children) > maxFields {
				return true
			}
		}
	}
	return false
}

func patternPaths(patterns []planPattern) []fieldPath {
	out := make([]fieldPath, 0, len(patterns))
	for _, pattern := range patterns {
		out = append(out, pattern.path)
	}
	return out
}

func mostSpecificMask(masks []maskRule, target fieldPath) (maskRule, bool) {
	bestIndex := -1
	bestScore := -1
	for i, rule := range masks {
		if !pathCovers(rule.path, target) {
			continue
		}
		score := len(rule.path.parts)*1000000 + indexesCount(rule.path)
		if score >= bestScore {
			bestScore = score
			bestIndex = i
		}
	}
	if bestIndex < 0 {
		return maskRule{}, false
	}
	return masks[bestIndex], true
}

func indexesCount(path fieldPath) int {
	total := 0
	for _, part := range path.parts {
		total += len(part.indexes)
	}
	return total
}

func cloneMaskRules(rules []maskRule) []maskRule {
	out := make([]maskRule, 0, len(rules))
	for _, rule := range rules {
		out = append(out, maskRule{path: cloneFieldPath(rule.path), action: rule.action})
	}
	return out
}

func clonePlan(plan Plan) Plan {
	plan.Paths = append([]PathAction(nil), plan.Paths...)
	return plan
}

func (p *FieldProjectionPlanner) maskRulesForSubjectLocked(schema string, subject Subject) []maskRule {
	schemaMasks := p.masks[schema]
	if schemaMasks == nil {
		return nil
	}
	entry := schemaMasks[subjectKey(subject)]
	if entry == nil || len(entry.rules) == 0 {
		return nil
	}
	keys := make([]string, 0, len(entry.rules))
	for key := range entry.rules {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]maskRule, 0, len(keys))
	for _, key := range keys {
		rule := entry.rules[key]
		out = append(out, maskRule{path: cloneFieldPath(rule.path), action: rule.action})
	}
	return out
}

// DefineSchema registers one schema tree.
func (p *FieldProjectionPlanner) DefineSchema(s Schema) error {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return ErrInvalidSchema
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureInitLocked()

	if _, exists := p.schemas[name]; exists {
		return ErrDuplicateSchema
	}
	compiled, err := compileSchema(s, p.limits)
	if err != nil {
		return err
	}
	p.schemas[name] = compiled
	p.schemaOrder = append(p.schemaOrder, name)
	return nil
}

// Parse turns a field expression into a selection.
func (p *FieldProjectionPlanner) Parse(fields string) (Selection, error) {
	expression := strings.TrimSpace(fields)
	if expression == "" {
		return Selection{}, ErrEmptySelection
	}

	sel := Selection{}
	includeSeen := make(map[string]struct{})
	excludeSeen := make(map[string]struct{})
	for _, raw := range strings.Split(expression, ",") {
		token := strings.TrimSpace(raw)
		if token == "" {
			return Selection{}, ErrBadSelection
		}
		exclude := false
		if strings.HasPrefix(token, "-") {
			exclude = true
			token = strings.TrimSpace(token[1:])
			if token == "" || strings.HasPrefix(token, "-") {
				return Selection{}, ErrBadSelection
			}
		}
		path, err := parseFieldPath(token)
		if err != nil {
			return Selection{}, ErrBadSelection
		}
		key := path.key()
		if exclude {
			if _, ok := excludeSeen[key]; ok {
				continue
			}
			excludeSeen[key] = struct{}{}
			sel.Exclude = append(sel.Exclude, key)
			continue
		}
		if _, ok := includeSeen[key]; ok {
			continue
		}
		includeSeen[key] = struct{}{}
		sel.Include = append(sel.Include, key)
	}
	return sel, nil
}

// Plan validates a selection against a schema and freezes the plan.
func (p *FieldProjectionPlanner) Plan(schema string, sel Selection, subject Subject) (Plan, error) {
	subject = normalizeSubject(subject)
	if subject.ID == "" {
		return Plan{}, ErrInvalidSubject
	}
	schemaName := strings.TrimSpace(schema)

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureInitLocked()

	compiled := p.schemas[schemaName]
	if compiled == nil {
		return Plan{}, ErrUnknownSchema
	}

	analysis := analyzeSelection(compiled, sel, p.limits)
	if analysis.limitExceeded {
		return Plan{}, ErrLimitExceeded
	}
	if analysis.unknown || analysis.malformed {
		var errs []error
		if analysis.unknown {
			errs = append(errs, ErrUnknownField)
		}
		if analysis.malformed {
			errs = append(errs, ErrBadSelection)
		}
		return Plan{}, errors.Join(errs...)
	}

	masks := p.maskRulesForSubjectLocked(schemaName, subject)
	outputPatterns := make([]planPattern, 0, len(analysis.patterns))
	paths := make([]PathAction, 0, len(analysis.patterns))
	for _, pattern := range analysis.patterns {
		action := ActionInclude
		if rule, covered := mostSpecificMask(masks, pattern.path); covered {
			action = rule.action
		}
		if action == ActionOmit {
			continue
		}
		outputPatterns = append(outputPatterns, pattern)
		paths = append(paths, PathAction{Path: pattern.path.key(), Action: action})
	}

	if len(outputPatterns) > p.limits.MaxOutputNodes {
		return Plan{}, ErrLimitExceeded
	}
	if fieldsPerObjectExceeds(patternPaths(outputPatterns), p.limits.MaxFieldsPerObject) {
		return Plan{}, ErrLimitExceeded
	}
	for _, pattern := range outputPatterns {
		if pattern.path.depth() > p.limits.MaxDepth {
			return Plan{}, ErrLimitExceeded
		}
	}

	p.nextPlanSeq++
	id := fmt.Sprintf("plan-%d", p.nextPlanSeq)
	publicPlan := Plan{ID: id, Schema: compiled.name, Paths: paths}
	p.plans[id] = &frozenPlan{
		plan:     clonePlan(publicPlan),
		schema:   compiled,
		patterns: append([]planPattern(nil), outputPatterns...),
		excludes: append([]fieldPath(nil), analysis.excludes...),
		masks:    cloneMaskRules(masks),
		limits:   p.limits,
	}
	return clonePlan(publicPlan), nil
}

// Project applies a frozen plan to one document.
func (p *FieldProjectionPlanner) Project(doc Document, plan string) (Document, error) {
	p.mu.RLock()
	frozen := p.plans[plan]
	p.mu.RUnlock()
	if frozen == nil {
		return Document{}, ErrPlanNotFound
	}
	limits := frozen.limits

	documentSchema := strings.TrimSpace(doc.Schema)
	if documentSchema != "" && documentSchema != frozen.plan.Schema {
		return Document{}, fmt.Errorf("%w: document schema does not match plan", ErrUnknownSchema)
	}

	type candidate struct {
		path  fieldPath
		value string
	}
	candidates := make([]candidate, 0)
	seen := make(map[string]struct{})
	for _, pattern := range frozen.patterns {
		for _, value := range doc.Values {
			documentPath, err := parseFieldPath(value.Path)
			if err != nil || documentPath.depth() != pattern.path.depth() {
				continue
			}
			if checkPathAgainstSchema(frozen.schema, documentPath) != pathOK {
				continue
			}
			if !pathCovers(pattern.path, documentPath) {
				continue
			}
			excluded := false
			for _, exclude := range frozen.excludes {
				if pathCovers(exclude, documentPath) {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
			key := documentPath.key()
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}

			outputValue := value.Value
			if rule, covered := mostSpecificMask(frozen.masks, documentPath); covered {
				if rule.action == ActionOmit {
					continue
				}
				if rule.action == ActionHide {
					outputValue = maskedValue
				}
			}
			candidates = append(candidates, candidate{path: documentPath, value: outputValue})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareSchemaPaths(frozen.schema, candidates[i].path, candidates[j].path) < 0
	})

	outputPaths := make([]fieldPath, 0, len(candidates))
	values := make([]DocumentValue, 0, len(candidates))
	for _, candidate := range candidates {
		outputPaths = append(outputPaths, candidate.path)
		values = append(values, DocumentValue{Path: candidate.path.key(), Value: candidate.value})
	}
	if len(values) > limits.MaxOutputNodes {
		return Document{}, ErrLimitExceeded
	}
	if fieldsPerObjectExceeds(outputPaths, limits.MaxFieldsPerObject) {
		return Document{}, ErrLimitExceeded
	}
	for _, path := range outputPaths {
		if path.depth() > limits.MaxDepth {
			return Document{}, ErrLimitExceeded
		}
	}
	return Document{Schema: frozen.plan.Schema, Values: values}, nil
}

// SetMask records hide and omit paths for one subject.
func (p *FieldProjectionPlanner) SetMask(schema string, subject Subject, paths []string) error {
	subject = normalizeSubject(subject)
	if subject.ID == "" {
		return ErrInvalidSubject
	}
	schemaName := strings.TrimSpace(schema)

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureInitLocked()

	compiled := p.schemas[schemaName]
	if compiled == nil {
		return ErrUnknownSchema
	}
	schemaMasks := p.masks[schemaName]
	if schemaMasks == nil {
		schemaMasks = make(map[string]*maskEntry)
		p.masks[schemaName] = schemaMasks
	}
	key := subjectKey(subject)
	if len(paths) == 0 {
		delete(schemaMasks, key)
		if len(schemaMasks) == 0 {
			delete(p.masks, schemaName)
		}
		return nil
	}

	updates := make(map[string]maskRule, len(paths))
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ErrBadMask
		}
		action := ""
		switch raw[0] {
		case '!':
			action = ActionHide
		case '-':
			action = ActionOmit
		default:
			return ErrBadMask
		}
		pathText := strings.TrimSpace(raw[1:])
		if pathText == "" || strings.HasPrefix(pathText, "!") || strings.HasPrefix(pathText, "-") {
			return ErrBadMask
		}
		path, err := parseFieldPath(pathText)
		if err != nil {
			return ErrBadMask
		}
		if path.depth() > p.limits.MaxDepth {
			return ErrLimitExceeded
		}
		switch checkPathAgainstSchema(compiled, path) {
		case pathUnknown:
			return ErrUnknownField
		case pathMalformed:
			return ErrBadMask
		}
		updates[path.key()] = maskRule{path: path, action: action}
	}

	entry := schemaMasks[key]
	if entry == nil {
		entry = &maskEntry{subject: subject, rules: make(map[string]maskRule)}
		schemaMasks[key] = entry
	}
	entry.subject = subject
	for pathKey, rule := range updates {
		entry.rules[pathKey] = maskRule{path: cloneFieldPath(rule.path), action: rule.action}
	}
	return nil
}

// Allowed reports whether a path is visible to a subject.
func (p *FieldProjectionPlanner) Allowed(schema, path string, subject Subject) bool {
	subject = normalizeSubject(subject)
	if subject.ID == "" {
		return false
	}
	schemaName := strings.TrimSpace(schema)
	target, err := parseFieldPath(path)
	if err != nil {
		return false
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	compiled := p.schemas[schemaName]
	if compiled == nil || checkPathAgainstSchema(compiled, target) != pathOK {
		return false
	}
	schemaMasks := p.masks[schemaName]
	if schemaMasks == nil {
		return true
	}
	entry := schemaMasks[subjectKey(subject)]
	if entry == nil {
		return true
	}
	for _, rule := range entry.rules {
		if pathCovers(rule.path, target) {
			return false
		}
	}
	return true
}

// Explain aggregates diagnostics of a selection.
func (p *FieldProjectionPlanner) Explain(schema string, sel Selection) (Report, error) {
	schemaName := strings.TrimSpace(schema)

	p.mu.RLock()
	compiled := p.schemas[schemaName]
	limits := effectiveLimits(p.limits)
	p.mu.RUnlock()
	if compiled == nil {
		return Report{}, ErrUnknownSchema
	}

	analysis := analyzeSelection(compiled, sel, limits)
	if analysis.limitExceeded || len(analysis.patterns) > limits.MaxOutputNodes {
		return Report{}, ErrLimitExceeded
	}
	if fieldsPerObjectExceeds(patternPaths(analysis.patterns), limits.MaxFieldsPerObject) {
		return Report{}, ErrLimitExceeded
	}

	order := make([]string, 0, len(analysis.effectiveIncludes))
	depth := 0
	for _, path := range analysis.effectiveIncludes {
		order = append(order, path.key())
		if path.depth() > depth {
			depth = path.depth()
		}
	}
	if depth == 0 {
		depth = analysis.maxPatternDepth
	}
	return Report{
		Schema:      compiled.name,
		Paths:       len(order),
		Depth:       depth,
		Diagnostics: append([]Diagnostic(nil), analysis.diagnostics...),
		Order:       order,
	}, nil
}

// SetLimits replaces the projection caps.
func (p *FieldProjectionPlanner) SetLimits(l Limits) error {
	if !limitsValid(l) {
		return ErrInvalidLimits
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureInitLocked()
	p.limits = l
	return nil
}

func exportFields(fields []*schemaNode) []snapshotField {
	out := make([]snapshotField, 0, len(fields))
	for _, field := range fields {
		out = append(out, snapshotField{
			Name:   field.name,
			Type:   field.typ,
			Fields: exportFields(field.fields),
		})
	}
	return out
}

func importFields(fields []snapshotField) []Field {
	out := make([]Field, 0, len(fields))
	for _, field := range fields {
		out = append(out, Field{
			Name:   field.Name,
			Type:   field.Type,
			Fields: importFields(field.Fields),
		})
	}
	return out
}

// ExportState serialises schemas, masks and limits.
func (p *FieldProjectionPlanner) ExportState() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	limits := effectiveLimits(p.limits)
	state := snapshotState{
		Version: snapshotVersion,
		Limits: snapshotLimits{
			MaxDepth:           limits.MaxDepth,
			MaxFieldsPerObject: limits.MaxFieldsPerObject,
			MaxOutputNodes:     limits.MaxOutputNodes,
			MaxDiagnostics:     limits.MaxDiagnostics,
		},
	}

	seenSchemas := make(map[string]struct{}, len(p.schemas))
	appendSchema := func(name string) {
		compiled := p.schemas[name]
		if compiled == nil {
			return
		}
		seenSchemas[name] = struct{}{}
		state.Schemas = append(state.Schemas, snapshotSchema{Name: compiled.name, Fields: exportFields(compiled.fields)})
	}
	for _, name := range p.schemaOrder {
		appendSchema(name)
	}
	remaining := make([]string, 0)
	for name := range p.schemas {
		if _, ok := seenSchemas[name]; !ok {
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)
	for _, name := range remaining {
		appendSchema(name)
	}

	schemaNames := make([]string, 0, len(p.masks))
	for name := range p.masks {
		schemaNames = append(schemaNames, name)
	}
	sort.Strings(schemaNames)
	for _, schemaName := range schemaNames {
		entries := p.masks[schemaName]
		keys := make([]string, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			entry := entries[key]
			if entry == nil || len(entry.rules) == 0 {
				continue
			}
			pathKeys := make([]string, 0, len(entry.rules))
			for pathKey := range entry.rules {
				pathKeys = append(pathKeys, pathKey)
			}
			sort.Strings(pathKeys)
			mask := snapshotMask{
				Schema:    schemaName,
				SubjectID: entry.subject.ID,
				Roles:     cloneStringSlice(entry.subject.Roles),
				Paths:     make([]snapshotMaskAction, 0, len(pathKeys)),
			}
			for _, pathKey := range pathKeys {
				rule := entry.rules[pathKey]
				mask.Paths = append(mask.Paths, snapshotMaskAction{Path: rule.path.key(), Action: rule.action})
			}
			state.Masks = append(state.Masks, mask)
		}
	}

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func badSnapshot(err error) error {
	if err == nil {
		return ErrBadSnapshot
	}
	return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
}

func permissiveLimits() Limits {
	maxInt := int(^uint(0) >> 1)
	return Limits{
		MaxDepth:           maxInt,
		MaxFieldsPerObject: maxInt,
		MaxOutputNodes:     maxInt,
		MaxDiagnostics:     maxInt,
	}
}

// ImportState replaces schemas, masks and limits from a snapshot.
func (p *FieldProjectionPlanner) ImportState(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return badSnapshot(err)
	}
	if state.Version != snapshotVersion {
		return badSnapshot(errors.New("unsupported snapshot version"))
	}
	limits := Limits{
		MaxDepth:           state.Limits.MaxDepth,
		MaxFieldsPerObject: state.Limits.MaxFieldsPerObject,
		MaxOutputNodes:     state.Limits.MaxOutputNodes,
		MaxDiagnostics:     state.Limits.MaxDiagnostics,
	}
	if !limitsValid(limits) {
		return badSnapshot(ErrInvalidLimits)
	}

	schemas := make(map[string]*compiledSchema, len(state.Schemas))
	schemaOrder := make([]string, 0, len(state.Schemas))
	compileLimits := permissiveLimits()
	for _, snapshotSchema := range state.Schemas {
		schema := Schema{Name: snapshotSchema.Name, Fields: importFields(snapshotSchema.Fields)}
		compiled, err := compileSchema(schema, compileLimits)
		if err != nil {
			return badSnapshot(err)
		}
		if _, exists := schemas[compiled.name]; exists {
			return badSnapshot(ErrDuplicateSchema)
		}
		schemas[compiled.name] = compiled
		schemaOrder = append(schemaOrder, compiled.name)
	}

	masks := make(map[string]map[string]*maskEntry)
	for _, snapshotMask := range state.Masks {
		schemaName := strings.TrimSpace(snapshotMask.Schema)
		compiled := schemas[schemaName]
		if compiled == nil {
			return badSnapshot(ErrUnknownSchema)
		}
		subject := normalizeSubject(Subject{ID: snapshotMask.SubjectID, Roles: snapshotMask.Roles})
		if subject.ID == "" {
			return badSnapshot(ErrInvalidSubject)
		}
		schemaMasks := masks[schemaName]
		if schemaMasks == nil {
			schemaMasks = make(map[string]*maskEntry)
			masks[schemaName] = schemaMasks
		}
		key := subjectKey(subject)
		if _, exists := schemaMasks[key]; exists {
			return badSnapshot(errors.New("duplicate mask subject"))
		}
		entry := &maskEntry{subject: subject, rules: make(map[string]maskRule)}
		for _, maskPath := range snapshotMask.Paths {
			if maskPath.Action != ActionHide && maskPath.Action != ActionOmit {
				return badSnapshot(ErrBadMask)
			}
			path, err := parseFieldPath(maskPath.Path)
			if err != nil {
				return badSnapshot(ErrBadMask)
			}
			if checkPathAgainstSchema(compiled, path) != pathOK {
				return badSnapshot(ErrUnknownField)
			}
			pathKey := path.key()
			if _, exists := entry.rules[pathKey]; exists {
				return badSnapshot(errors.New("duplicate mask path"))
			}
			entry.rules[pathKey] = maskRule{path: path, action: maskPath.Action}
		}
		schemaMasks[key] = entry
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureInitLocked()
	p.schemas = schemas
	p.schemaOrder = schemaOrder
	p.masks = masks
	p.limits = limits
	p.plans = make(map[string]*frozenPlan)
	return nil
}
