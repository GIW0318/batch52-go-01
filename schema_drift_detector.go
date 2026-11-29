package task

import "errors"

var errNotImplemented = errors.New("not implemented")

var (
	ErrSourceRequired    = errors.New("data source is required")
	ErrSourceNotDeclared = errors.New("data source has no declaration")
	ErrInvalidField      = errors.New("invalid field declaration")
	ErrEmptyRecord       = errors.New("record has no fields")
	ErrInvalidTolerance  = errors.New("missing tolerance out of range")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// FieldType is the value kind tracked for one dotted field path.
type FieldType int

const (
	TypeUnknown FieldType = iota
	TypeInt
	TypeFloat
	TypeString
	TypeBool
	TypeArray
)

// FieldDecl is one declared field of a data source.
type FieldDecl struct {
	Path string
	Type FieldType
}

// DriftEvent is one reported schema drift inside a closed window.
type DriftEvent struct {
	Path     string
	Kind     string
	Severity int
	Window   int
	Count    int
}

// FieldStat is the accumulated observation state of one field path.
type FieldStat struct {
	Path    string
	Seen    int
	Missing int
	Type    FieldType
	Kinds   map[string]int
}

// SourceReport summarises one data source.
type SourceReport struct {
	Source       string
	Observations int
	Window       int
	Fields       int
	Overflow     int
	Alerts       int
	MissingRate  map[string]float64
}

// DetectorConfig bounds the drift detector.
type DetectorConfig struct {
	WindowSize       int
	MaxFields        int
	AlertQuota       int
	MissingTolerance float64
}

// SchemaDriftDetector compares collected records with declared field tables.
type SchemaDriftDetector struct {
	cfg DetectorConfig
}

func NewSchemaDriftDetector(cfg DetectorConfig) *SchemaDriftDetector {
	return &SchemaDriftDetector{cfg: cfg}
}

func (d *SchemaDriftDetector) Declare(source string, fields []FieldDecl) error {
	return errNotImplemented
}

func (d *SchemaDriftDetector) Observe(source string, record map[string]any) error {
	return errNotImplemented
}

func (d *SchemaDriftDetector) Flush(source string) []DriftEvent {
	return nil
}

func (d *SchemaDriftDetector) Drift(source string) []DriftEvent {
	return nil
}

func (d *SchemaDriftDetector) Report(source string) (SourceReport, error) {
	return SourceReport{}, errNotImplemented
}

func (d *SchemaDriftDetector) Reset(source string) int {
	return 0
}

func (d *SchemaDriftDetector) SetTolerance(source string, rate float64) error {
	return errNotImplemented
}

func (d *SchemaDriftDetector) FieldStat(source, path string) (FieldStat, bool) {
	return FieldStat{}, false
}

func (d *SchemaDriftDetector) Sources() []string {
	return nil
}

func (d *SchemaDriftDetector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *SchemaDriftDetector) Restore(data []byte) error {
	return errNotImplemented
}
