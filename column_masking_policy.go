package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant    = errors.New("tenant must not be blank")
	ErrInvalidRule      = errors.New("masking rule is invalid")
	ErrInvalidMode      = errors.New("masking mode is not supported")
	ErrInvalidSchema    = errors.New("schema definition is invalid")
	ErrDuplicateColumn  = errors.New("column is declared twice")
	ErrUnknownColumn    = errors.New("column has no schema entry")
	ErrUnknownSubject   = errors.New("subject is not mapped to a role")
	ErrInvalidPurpose   = errors.New("purpose must not be blank")
	ErrPurposeDenied    = errors.New("subject has no registered purpose")
	ErrInvalidException = errors.New("exception request is invalid")
	ErrColumnRejected   = errors.New("column is rejected for this result set")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Masking modes, plus the allow marker used when a column stays untouched.
const (
	MaskAllow   = "allow"
	MaskFull    = "full"
	MaskPartial = "partial"
	MaskBucket  = "bucket"
	MaskNull    = "null"
	MaskReject  = "reject"
)

const (
	KindText   = "text"
	KindNumber = "number"
)

// PolicyConfig maps subjects to roles, fixes the grouping cardinality ceiling
// and the fallback mode for columns without any rule.
type PolicyConfig struct {
	Roles       map[string]string
	MaxGroups   int
	DefaultMode string
}

// Rule describes who may see a column raw and how it is masked otherwise.
type Rule struct {
	Column   string
	Roles    []string
	Purposes []string
	Mode     string
	Bucket   int
}

// Column is one projected column; GroupBy and Cardinality drive the
// aggregation leakage check.
type Column struct {
	Name        string
	Kind        string
	GroupBy     bool
	Cardinality int
}

// Schema is the table shape a plan is compiled against.
type Schema struct {
	Table   string
	Columns []Column
}

// Plan is the compiled rule set for one schema.
type Plan struct {
	Table string
	Order []string
	Rules map[string]Rule
}

// MaskSpec is the decision for one column.
type MaskSpec struct {
	Column string
	Mode   string
	Bucket int
	Reason string
}

// Masking is the full decision for one projection.
type Masking struct {
	Table string
	Specs []MaskSpec
}

// Row is one result row keyed by column name.
type Row struct {
	Values map[string]string
}

// Trace explains one column decision.
type Trace struct {
	Column  string
	Role    string
	Purpose string
	Masked  bool
	Mode    string
	Reason  string
}

// Report is the outcome of checking a view definition.
type Report struct {
	View    string
	Checked int
	Leaks   []string
}

// Counters summarises policy activity.
type Counters struct {
	Loads      int
	Decisions  int
	Masked     int
	Allowed    int
	Exceptions int
}

type ColumnMaskingPolicy struct {
	cfg PolicyConfig
}

func NewColumnMaskingPolicy(cfg PolicyConfig) *ColumnMaskingPolicy {
	return &ColumnMaskingPolicy{cfg: cfg}
}

func (p *ColumnMaskingPolicy) SetNow(now time.Time) {
}

func (p *ColumnMaskingPolicy) Load(tenant string, rules []Rule) error {
	return errNotImplemented
}

func (p *ColumnMaskingPolicy) Compile(schema Schema) (Plan, error) {
	return Plan{}, errNotImplemented
}

func (p *ColumnMaskingPolicy) Decide(subject, purpose string, cols []Column) (Masking, error) {
	return Masking{}, errNotImplemented
}

func (p *ColumnMaskingPolicy) Apply(rows []Row, m Masking) ([]Row, error) {
	return nil, errNotImplemented
}

func (p *ColumnMaskingPolicy) Explain(subject, purpose, col string) (Trace, error) {
	return Trace{}, errNotImplemented
}

func (p *ColumnMaskingPolicy) SetPurpose(subject, purpose string) error {
	return errNotImplemented
}

func (p *ColumnMaskingPolicy) AddException(subject, col, reason string, ttl time.Duration) error {
	return errNotImplemented
}

func (p *ColumnMaskingPolicy) Verify(view string) (Report, error) {
	return Report{}, errNotImplemented
}

func (p *ColumnMaskingPolicy) Stats() (Counters, error) {
	return Counters{}, errNotImplemented
}

func (p *ColumnMaskingPolicy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *ColumnMaskingPolicy) Restore(data []byte) error {
	return errNotImplemented
}
