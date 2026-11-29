package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ResourceExpansionPlanner plans and executes relation expansion requests.
type ResourceExpansionPlanner struct {
}

// NewResourceExpansionPlanner returns an empty planner.
func NewResourceExpansionPlanner() *ResourceExpansionPlanner {
	return &ResourceExpansionPlanner{}
}

// DefineType registers one resource type.
func (p *ResourceExpansionPlanner) DefineType(t Type) error {
	return errNotImplemented
}

// Relate declares one relation between two registered types.
func (p *ResourceExpansionPlanner) Relate(from, to string, rel Relation) error {
	return errNotImplemented
}

// Parse turns an include expression into a selection.
func (p *ResourceExpansionPlanner) Parse(include string) (Selection, error) {
	return Selection{}, errNotImplemented
}

// Plan validates a selection against the registered graph and freezes a plan.
func (p *ResourceExpansionPlanner) Plan(root Resource, sel Selection) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Expand materialises one previously planned expansion.
func (p *ResourceExpansionPlanner) Expand(plan string) (Document, error) {
	return Document{}, errNotImplemented
}

// Prune applies a subject allow list to a frozen plan.
func (p *ResourceExpansionPlanner) Prune(plan string, subject Subject) error {
	return errNotImplemented
}

// Explain returns the counts of one plan.
func (p *ResourceExpansionPlanner) Explain(plan string) (Report, error) {
	return Report{}, errNotImplemented
}

// SetLimits replaces the expansion caps.
func (p *ResourceExpansionPlanner) SetLimits(l Limits) error {
	return errNotImplemented
}

// ExportState serialises types, relations and limits.
func (p *ResourceExpansionPlanner) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces types, relations and limits from a snapshot.
func (p *ResourceExpansionPlanner) ImportState(data []byte) error {
	return errNotImplemented
}
