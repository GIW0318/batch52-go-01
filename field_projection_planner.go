package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// FieldProjectionPlanner parses selections and projects documents.
type FieldProjectionPlanner struct {
}

// NewFieldProjectionPlanner returns an empty planner.
func NewFieldProjectionPlanner() *FieldProjectionPlanner {
	return &FieldProjectionPlanner{}
}

// DefineSchema registers one schema tree.
func (p *FieldProjectionPlanner) DefineSchema(s Schema) error {
	return errNotImplemented
}

// Parse turns a field expression into a selection.
func (p *FieldProjectionPlanner) Parse(fields string) (Selection, error) {
	return Selection{}, errNotImplemented
}

// Plan validates a selection against a schema and freezes the plan.
func (p *FieldProjectionPlanner) Plan(schema string, sel Selection, subject Subject) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Project applies a frozen plan to one document.
func (p *FieldProjectionPlanner) Project(doc Document, plan string) (Document, error) {
	return Document{}, errNotImplemented
}

// SetMask records hide and omit paths for one subject.
func (p *FieldProjectionPlanner) SetMask(schema string, subject Subject, paths []string) error {
	return errNotImplemented
}

// Allowed reports whether a path is visible to a subject.
func (p *FieldProjectionPlanner) Allowed(schema, path string, subject Subject) bool {
	return false
}

// Explain aggregates diagnostics of a selection.
func (p *FieldProjectionPlanner) Explain(schema string, sel Selection) (Report, error) {
	return Report{}, errNotImplemented
}

// SetLimits replaces the projection caps.
func (p *FieldProjectionPlanner) SetLimits(l Limits) error {
	return errNotImplemented
}

// ExportState serialises schemas, masks and limits.
func (p *FieldProjectionPlanner) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces schemas, masks and limits from a snapshot.
func (p *FieldProjectionPlanner) ImportState(data []byte) error {
	return errNotImplemented
}
