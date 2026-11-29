package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

var (
	ErrInvalidType       = errors.New("invalid type definition")
	ErrDuplicateType     = errors.New("duplicate type definition")
	ErrUnknownType       = errors.New("unknown resource type")
	ErrInvalidRelation   = errors.New("invalid relation definition")
	ErrDuplicateRelation = errors.New("duplicate relation definition")
	ErrUnknownRelation   = errors.New("unknown relation")
	ErrEmptySelection    = errors.New("empty selection")
	ErrBadSelection      = errors.New("malformed selection")
	ErrInvalidLimits     = errors.New("invalid limits")
	ErrLimitExceeded     = errors.New("expansion limit exceeded")
	ErrPlanNotFound      = errors.New("plan not found")
	ErrInvalidSubject    = errors.New("invalid subject")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	defaultMaxDepth     = 8
	defaultMaxBreadth   = 16
	defaultMaxResources = 512
	defaultMaxRelations = 64
	snapshotVersion     = 1
)

// Type is one resource type declared by the document service.
type Type struct {
	Name   string
	Fields []string
}

// Relation describes one traversable edge between two resource types.
type Relation struct {
	Name       string
	From       string
	To         string
	Many       bool
	Permission string
}

// Limits carries the hard caps of a single expansion request.
type Limits struct {
	MaxDepth     int
	MaxBreadth   int
	MaxResources int
	MaxRelations int
}

// Resource is one concrete document node with its outgoing relations.
type Resource struct {
	Type  string
	ID    string
	Attrs map[string]string
	Links []Link
}

// Link is one relation edge from a resource to a concrete child resource.
type Link struct {
	Rel string
	Ref Resource
}

// SelectionPath is one dotted include path such as comments.author.
type SelectionPath struct {
	Levels []string
}

// Selection is the parsed include expression of one request.
type Selection struct {
	Paths []SelectionPath
}

// ResourceKey identifies one concrete resource instance.
type ResourceKey struct {
	Type string
	ID   string
}

// PlanStep is one resource fetch step of a plan.
type PlanStep struct {
	Key  ResourceKey
	Path string
	Rel  string
}

// Plan is the frozen expansion plan of one request.
type Plan struct {
	ID    string
	Root  ResourceKey
	Steps []PlanStep
}

// DocumentNode is one materialised resource of an expanded document.
type DocumentNode struct {
	Key   ResourceKey
	Path  string
	Attrs map[string]string
}

// Alias records a resource reached again through another path.
type Alias struct {
	Key  ResourceKey
	Path string
}

// Omitted records a relation left out of the expansion.
type Omitted struct {
	Path   string
	Rel    string
	Reason string
}

// Document is the result of expanding a plan.
type Document struct {
	Root    ResourceKey
	Nodes   []DocumentNode
	Aliases []Alias
	Omitted []Omitted
}

// Subject is the caller identity used to prune a plan.
type Subject struct {
	ID           string
	AllowedTypes []string
	Grants       []string
}

// Report summarises one plan without materialising it.
type Report struct {
	Root    ResourceKey
	Nodes   int
	Aliases int
	Omitted int
	Depth   int
}

type plannedNode struct {
	step  PlanStep
	attrs map[string]string
	depth int
}

type expansionView struct {
	steps   []PlanStep
	nodes   []plannedNode
	aliases []Alias
	omitted []Omitted
	depth   int
}

type planRecord struct {
	root       Resource
	rootKey    ResourceKey
	selection  Selection
	types      map[string]Type
	relations  map[string]Relation
	limits     Limits
	subject    *Subject
	activeView expansionView
}

type snapshot struct {
	Version   int        `json:"version"`
	Types     []Type     `json:"types"`
	Relations []Relation `json:"relations"`
	Limits    Limits     `json:"limits"`
}

// ResourceExpansionPlanner plans and executes relation expansion requests.
type ResourceExpansionPlanner struct {
	mu sync.RWMutex

	types       map[string]Type
	typeOrder   []string
	relations   map[string]Relation
	relOrder    []string
	limits      Limits
	plans       map[string]*planRecord
	nextPlanSeq uint64
}

// NewResourceExpansionPlanner returns an empty planner.
func NewResourceExpansionPlanner() *ResourceExpansionPlanner {
	return &ResourceExpansionPlanner{
		types:     make(map[string]Type),
		relations: make(map[string]Relation),
		limits:    defaultLimits(),
		plans:     make(map[string]*planRecord),
	}
}

// DefineType registers one resource type.
func (p *ResourceExpansionPlanner) DefineType(t Type) error {
	name := strings.TrimSpace(t.Name)
	if name == "" {
		return ErrInvalidType
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.types == nil {
		p.types = make(map[string]Type)
	}
	if _, exists := p.types[name]; exists {
		return ErrDuplicateType
	}

	t.Name = name
	t.Fields = append([]string(nil), t.Fields...)
	p.types[name] = t
	p.typeOrder = append(p.typeOrder, name)
	return nil
}

// Relate declares one relation between two registered types.
func (p *ResourceExpansionPlanner) Relate(from, to string, rel Relation) error {
	name := strings.TrimSpace(rel.Name)
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if name == "" {
		return ErrInvalidRelation
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.relations == nil {
		p.relations = make(map[string]Relation)
	}
	if _, exists := p.types[from]; !exists {
		return ErrUnknownType
	}
	if _, exists := p.types[to]; !exists {
		return ErrUnknownType
	}
	if _, exists := p.relations[name]; exists {
		return ErrDuplicateRelation
	}

	rel.Name = name
	rel.From = from
	rel.To = to
	rel.Permission = strings.TrimSpace(rel.Permission)
	p.relations[name] = rel
	p.relOrder = append(p.relOrder, name)
	return nil
}

// Parse turns an include expression into a selection.
func (p *ResourceExpansionPlanner) Parse(include string) (Selection, error) {
	if strings.TrimSpace(include) == "" {
		return Selection{}, ErrEmptySelection
	}

	seen := make(map[string]struct{})
	paths := make([]SelectionPath, 0)
	for _, rawPath := range strings.Split(include, ",") {
		rawLevels := strings.Split(strings.TrimSpace(rawPath), ".")
		levels := make([]string, len(rawLevels))
		for i, rawLevel := range rawLevels {
			level := strings.TrimSpace(rawLevel)
			if level == "" {
				return Selection{}, ErrBadSelection
			}
			levels[i] = level
		}

		key := pathKey(levels)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		paths = append(paths, SelectionPath{Levels: levels})
	}
	if len(paths) == 0 {
		return Selection{}, ErrEmptySelection
	}
	return Selection{Paths: paths}, nil
}

// Plan validates a selection against the registered graph and freezes a plan.
func (p *ResourceExpansionPlanner) Plan(root Resource, sel Selection) (Plan, error) {
	normalizedSelection, err := normalizeSelection(sel)
	if err != nil {
		return Plan{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	rootType := strings.TrimSpace(root.Type)
	if _, exists := p.types[rootType]; !exists {
		return Plan{}, ErrUnknownType
	}

	limits := effectiveLimits(p.limits)
	if err := validateSelection(rootType, normalizedSelection, p.relations, limits); err != nil {
		return Plan{}, err
	}

	rootCopy := cloneResource(root)
	rootCopy.Type = rootType
	rootKey := ResourceKey{Type: rootType, ID: root.ID}
	view, err := traversePlan(rootCopy, rootKey, normalizedSelection, p.relations, limits, nil, true)
	if err != nil {
		return Plan{}, err
	}

	p.nextPlanSeq++
	id := fmt.Sprintf("plan-%d", p.nextPlanSeq)
	publicPlan := Plan{
		ID:    id,
		Root:  rootKey,
		Steps: append([]PlanStep(nil), view.steps...),
	}
	if p.plans == nil {
		p.plans = make(map[string]*planRecord)
	}
	p.plans[id] = &planRecord{
		root:       rootCopy,
		rootKey:    rootKey,
		selection:  cloneSelection(normalizedSelection),
		types:      cloneTypes(p.types),
		relations:  cloneRelations(p.relations),
		limits:     limits,
		activeView: view,
	}
	return publicPlan, nil
}

// Expand materialises one previously planned expansion.
func (p *ResourceExpansionPlanner) Expand(plan string) (Document, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	record, exists := p.plans[plan]
	if !exists {
		return Document{}, ErrPlanNotFound
	}

	doc := Document{
		Root:    record.rootKey,
		Aliases: append([]Alias(nil), record.activeView.aliases...),
		Omitted: append([]Omitted(nil), record.activeView.omitted...),
	}
	for _, node := range record.activeView.nodes {
		doc.Nodes = append(doc.Nodes, DocumentNode{
			Key:   node.step.Key,
			Path:  node.step.Path,
			Attrs: cloneAttrs(node.attrs),
		})
	}
	return doc, nil
}

// Prune applies a subject allow list to a frozen plan.
func (p *ResourceExpansionPlanner) Prune(plan string, subject Subject) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, exists := p.plans[plan]
	if !exists {
		return ErrPlanNotFound
	}

	subjectCopy := cloneSubject(subject)
	view, err := traversePlan(record.root, record.rootKey, record.selection, record.relations, record.limits, &subjectCopy, false)
	if err != nil {
		return err
	}
	record.subject = &subjectCopy
	record.activeView = view
	return nil
}

// Explain returns the counts of one plan.
func (p *ResourceExpansionPlanner) Explain(plan string) (Report, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	record, exists := p.plans[plan]
	if !exists {
		return Report{}, ErrPlanNotFound
	}
	return Report{
		Root:    record.rootKey,
		Nodes:   len(record.activeView.nodes),
		Aliases: len(record.activeView.aliases),
		Omitted: len(record.activeView.omitted),
		Depth:   record.activeView.depth,
	}, nil
}

// SetLimits replaces the expansion caps.
func (p *ResourceExpansionPlanner) SetLimits(l Limits) error {
	if !validLimits(l) {
		return ErrInvalidLimits
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.limits = l
	return nil
}

// ExportState serialises types, relations and limits.
func (p *ResourceExpansionPlanner) ExportState() ([]byte, error) {
	p.mu.RLock()
	snap := p.snapshotLocked()
	p.mu.RUnlock()
	return json.Marshal(snap)
}

// ImportState replaces types, relations and limits from a snapshot.
func (p *ResourceExpansionPlanner) ImportState(data []byte) error {
	var snap snapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion || !validLimits(snap.Limits) {
		return ErrBadSnapshot
	}

	types, typeOrder, err := buildTypeSnapshot(snap.Types)
	if err != nil {
		return ErrBadSnapshot
	}
	relations, relationOrder, err := buildRelationSnapshot(snap.Relations, types)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	p.types = types
	p.typeOrder = typeOrder
	p.relations = relations
	p.relOrder = relationOrder
	p.limits = snap.Limits
	p.mu.Unlock()
	return nil
}

func defaultLimits() Limits {
	return Limits{
		MaxDepth:     defaultMaxDepth,
		MaxBreadth:   defaultMaxBreadth,
		MaxResources: defaultMaxResources,
		MaxRelations: defaultMaxRelations,
	}
}

func effectiveLimits(limits Limits) Limits {
	if limits == (Limits{}) {
		return defaultLimits()
	}
	return limits
}

func validLimits(limits Limits) bool {
	return limits.MaxDepth > 0 &&
		limits.MaxBreadth > 0 &&
		limits.MaxResources > 0 &&
		limits.MaxRelations > 0
}

func normalizeSelection(selection Selection) (Selection, error) {
	if len(selection.Paths) == 0 {
		return Selection{}, ErrEmptySelection
	}

	seen := make(map[string]struct{})
	paths := make([]SelectionPath, 0, len(selection.Paths))
	for _, path := range selection.Paths {
		if len(path.Levels) == 0 {
			return Selection{}, ErrBadSelection
		}
		levels := make([]string, len(path.Levels))
		for i, rawLevel := range path.Levels {
			level := strings.TrimSpace(rawLevel)
			if level == "" {
				return Selection{}, ErrBadSelection
			}
			levels[i] = level
		}
		key := pathKey(levels)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		paths = append(paths, SelectionPath{Levels: levels})
	}
	if len(paths) == 0 {
		return Selection{}, ErrEmptySelection
	}
	return Selection{Paths: paths}, nil
}

func pathKey(levels []string) string {
	return strings.Join(levels, "\x00")
}

func cloneSelection(selection Selection) Selection {
	clone := Selection{Paths: make([]SelectionPath, len(selection.Paths))}
	for i, path := range selection.Paths {
		clone.Paths[i].Levels = append([]string(nil), path.Levels...)
	}
	return clone
}

func validateSelection(rootType string, selection Selection, relations map[string]Relation, limits Limits) error {
	maxDepth := 0
	relationNames := make(map[string]struct{})
	for _, path := range selection.Paths {
		if len(path.Levels) > maxDepth {
			maxDepth = len(path.Levels)
		}
		currentType := rootType
		for _, relationName := range path.Levels {
			relation, exists := relations[relationName]
			if !exists || relation.From != currentType {
				return ErrUnknownRelation
			}
			relationNames[relationName] = struct{}{}
			currentType = relation.To
		}
	}
	if maxDepth > limits.MaxDepth || len(relationNames) > limits.MaxRelations {
		return ErrLimitExceeded
	}
	return nil
}

type traversalContext struct {
	resource  Resource
	path      string
	ancestors map[ResourceKey]struct{}
}

func traversePlan(root Resource, rootKey ResourceKey, selection Selection, relations map[string]Relation, limits Limits, subject *Subject, enforceLimits bool) (expansionView, error) {
	view := expansionView{depth: selectionDepth(selection)}
	canonicalPaths := make(map[ResourceKey]string)
	seenResources := make(map[ResourceKey]struct{})
	breadthByDepth := make(map[int]int)
	seenAliases := make(map[string]struct{})
	seenOmitted := make(map[string]struct{})
	visibility := newVisibility(subject)

	for _, selectionPath := range selection.Paths {
		contexts := []traversalContext{{
			resource:  root,
			path:      "",
			ancestors: map[ResourceKey]struct{}{rootKey: {}},
		}}

		for depth, relationName := range selectionPath.Levels {
			relation, exists := relations[relationName]
			if !exists {
				return expansionView{}, ErrUnknownRelation
			}

			nextContexts := make([]traversalContext, 0)
			for _, context := range contexts {
				if relation.From != strings.TrimSpace(context.resource.Type) {
					return expansionView{}, ErrUnknownRelation
				}

				for _, link := range context.resource.Links {
					if strings.TrimSpace(link.Rel) != relationName {
						continue
					}

					childType := strings.TrimSpace(link.Ref.Type)
					if childType == "" {
						childType = relation.To
					}
					childKey := ResourceKey{Type: childType, ID: link.Ref.ID}
					childPath := joinPath(context.path, relationName)

					if omittedReason := visibility.omitReason(relation, childType); omittedReason != "" {
						addOmitted(&view, seenOmitted, Omitted{
							Path:   childPath,
							Rel:    relationName,
							Reason: omittedReason,
						})
						continue
					}
					if _, cycle := context.ancestors[childKey]; cycle {
						addOmitted(&view, seenOmitted, Omitted{
							Path:   childPath,
							Rel:    relationName,
							Reason: "cycle",
						})
						continue
					}

					if _, seen := seenResources[childKey]; !seen {
						if enforceLimits {
							if len(seenResources)+1 > limits.MaxResources {
								return expansionView{}, ErrLimitExceeded
							}
							resourceDepth := depth + 1
							breadthByDepth[resourceDepth]++
							if breadthByDepth[resourceDepth] > limits.MaxBreadth {
								return expansionView{}, ErrLimitExceeded
							}
						}
						seenResources[childKey] = struct{}{}
						canonicalPaths[childKey] = childPath
						step := PlanStep{Key: childKey, Path: childPath, Rel: relationName}
						view.steps = append(view.steps, step)
						view.nodes = append(view.nodes, plannedNode{
							step:  step,
							attrs: cloneAttrs(link.Ref.Attrs),
							depth: depth + 1,
						})
					} else if canonicalPaths[childKey] != childPath {
						aliasKey := childKey.Type + "\x00" + childKey.ID + "\x00" + childPath
						if _, seen := seenAliases[aliasKey]; !seen {
							seenAliases[aliasKey] = struct{}{}
							view.aliases = append(view.aliases, Alias{Key: childKey, Path: childPath})
						}
					}

					ancestors := cloneAncestors(context.ancestors)
					ancestors[childKey] = struct{}{}
					child := link.Ref
					child.Type = relation.To
					nextContexts = append(nextContexts, traversalContext{
						resource:  child,
						path:      childPath,
						ancestors: ancestors,
					})
				}
			}
			contexts = nextContexts
		}
	}
	return view, nil
}

func selectionDepth(selection Selection) int {
	depth := 0
	for _, path := range selection.Paths {
		if len(path.Levels) > depth {
			depth = len(path.Levels)
		}
	}
	return depth
}

func joinPath(prefix, relation string) string {
	if prefix == "" {
		return relation
	}
	return prefix + "." + relation
}

func addOmitted(view *expansionView, seen map[string]struct{}, omitted Omitted) {
	key := omitted.Path + "\x00" + omitted.Rel + "\x00" + omitted.Reason
	if _, exists := seen[key]; exists {
		return
	}
	seen[key] = struct{}{}
	view.omitted = append(view.omitted, omitted)
}

func cloneAncestors(ancestors map[ResourceKey]struct{}) map[ResourceKey]struct{} {
	clone := make(map[ResourceKey]struct{}, len(ancestors)+1)
	for key := range ancestors {
		clone[key] = struct{}{}
	}
	return clone
}

type visibility struct {
	allowedTypes map[string]struct{}
	grants       map[string]struct{}
}

func newVisibility(subject *Subject) *visibility {
	if subject == nil {
		return nil
	}
	view := &visibility{}
	if len(subject.AllowedTypes) > 0 {
		view.allowedTypes = make(map[string]struct{})
		for _, resourceType := range subject.AllowedTypes {
			resourceType = strings.TrimSpace(resourceType)
			if resourceType != "" {
				view.allowedTypes[resourceType] = struct{}{}
			}
		}
	}
	if len(subject.Grants) > 0 {
		view.grants = make(map[string]struct{})
		for _, grant := range subject.Grants {
			grant = strings.TrimSpace(grant)
			if grant != "" {
				view.grants[grant] = struct{}{}
			}
		}
	}
	return view
}

func (v *visibility) omitReason(relation Relation, childType string) string {
	if v == nil {
		return ""
	}
	if relation.Permission != "" {
		if _, granted := v.grants[relation.Permission]; !granted {
			if _, wildcard := v.grants["*"]; !wildcard {
				return "permission"
			}
		}
	}
	if len(v.allowedTypes) > 0 {
		if _, allowed := v.allowedTypes[childType]; !allowed {
			return "type"
		}
	}
	return ""
}

func cloneResource(resource Resource) Resource {
	clone := Resource{
		Type:  resource.Type,
		ID:    resource.ID,
		Attrs: cloneAttrs(resource.Attrs),
		Links: make([]Link, len(resource.Links)),
	}
	for i, link := range resource.Links {
		clone.Links[i] = Link{
			Rel: link.Rel,
			Ref: cloneResource(link.Ref),
		}
	}
	return clone
}

func cloneAttrs(attrs map[string]string) map[string]string {
	if attrs == nil {
		return nil
	}
	clone := make(map[string]string, len(attrs))
	for key, value := range attrs {
		clone[key] = value
	}
	return clone
}

func cloneSubject(subject Subject) Subject {
	return Subject{
		ID:           subject.ID,
		AllowedTypes: append([]string(nil), subject.AllowedTypes...),
		Grants:       append([]string(nil), subject.Grants...),
	}
}

func cloneTypes(types map[string]Type) map[string]Type {
	clone := make(map[string]Type, len(types))
	for name, resourceType := range types {
		resourceType.Fields = append([]string(nil), resourceType.Fields...)
		clone[name] = resourceType
	}
	return clone
}

func cloneRelations(relations map[string]Relation) map[string]Relation {
	clone := make(map[string]Relation, len(relations))
	for name, relation := range relations {
		clone[name] = relation
	}
	return clone
}

func (p *ResourceExpansionPlanner) snapshotLocked() snapshot {
	snap := snapshot{
		Version: snapshotVersion,
		Types:   make([]Type, 0, len(p.typeOrder)),
		Limits:  effectiveLimits(p.limits),
	}
	for _, name := range p.typeOrder {
		resourceType, exists := p.types[name]
		if !exists {
			continue
		}
		resourceType.Fields = append([]string(nil), resourceType.Fields...)
		snap.Types = append(snap.Types, resourceType)
	}
	snap.Relations = make([]Relation, 0, len(p.relOrder))
	for _, name := range p.relOrder {
		relation, exists := p.relations[name]
		if !exists {
			continue
		}
		snap.Relations = append(snap.Relations, relation)
	}
	return snap
}

func buildTypeSnapshot(input []Type) (map[string]Type, []string, error) {
	types := make(map[string]Type, len(input))
	order := make([]string, 0, len(input))
	for _, resourceType := range input {
		name := strings.TrimSpace(resourceType.Name)
		if name == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := types[name]; exists {
			return nil, nil, ErrBadSnapshot
		}
		resourceType.Name = name
		resourceType.Fields = append([]string(nil), resourceType.Fields...)
		types[name] = resourceType
		order = append(order, name)
	}
	return types, order, nil
}

func buildRelationSnapshot(input []Relation, types map[string]Type) (map[string]Relation, []string, error) {
	relations := make(map[string]Relation, len(input))
	order := make([]string, 0, len(input))
	for _, relation := range input {
		name := strings.TrimSpace(relation.Name)
		from := strings.TrimSpace(relation.From)
		to := strings.TrimSpace(relation.To)
		if name == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := types[from]; !exists {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := types[to]; !exists {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := relations[name]; exists {
			return nil, nil, ErrBadSnapshot
		}
		relation.Name = name
		relation.From = from
		relation.To = to
		relation.Permission = strings.TrimSpace(relation.Permission)
		relations[name] = relation
		order = append(order, name)
	}
	return relations, order, nil
}
