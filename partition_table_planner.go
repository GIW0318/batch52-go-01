package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidImage       = errors.New("invalid image name")
	ErrImageExists        = errors.New("image already loaded")
	ErrImageNotFound      = errors.New("image not loaded")
	ErrInvalidTableType   = errors.New("invalid partition table type")
	ErrInvalidSectorSize  = errors.New("invalid sector size")
	ErrInvalidGeometry    = errors.New("invalid disk geometry")
	ErrInvalidPartition   = errors.New("invalid partition entry")
	ErrInvalidAlignment   = errors.New("invalid alignment")
	ErrDuplicatePartition = errors.New("duplicate partition id")
	ErrOverlap            = errors.New("partition overlaps another partition")
	ErrOutOfRange         = errors.New("partition outside usable range")
	ErrPartitionLimit     = errors.New("partition count exceeds table limit")
	ErrReservedRange      = errors.New("partition overlaps a reserved range")
	ErrPartitionNotFound  = errors.New("partition not found")
	ErrTableCorrupt       = errors.New("both partition tables are corrupt")
	ErrPlanNotFound       = errors.New("partition plan not found")
	ErrInvalidIssue       = errors.New("unknown repair issue")
	ErrBadState           = errors.New("malformed state payload")
)

// Partition table kinds understood by Load.
const (
	TableGPT = "gpt"
	TableMBR = "mbr"
)

// Authoritative table names reported by Validate and Apply.
const (
	SourcePrimary = "primary"
	SourceBackup  = "backup"
)

// Partition is one entry of a partition table, addressed in sectors with an
// inclusive end.
type Partition struct {
	ID    string
	Type  string
	Start int64
	End   int64
	Name  string
}

// Span is an inclusive sector range.
type Span struct {
	Start int64
	End   int64
}

// Table is the on disk partition table of one image.
type Table struct {
	Kind         string
	SectorSize   int64
	Sectors      int64
	LastUsable   int64
	Primary      []Partition
	Backup       []Partition
	PrimaryCRC   uint32
	BackupCRC    uint32
	AlignSectors int64
	Reserved     []Span
}

// Layout is a proposed set of partitions for one image.
type Layout struct {
	PlanID       string
	Image        string
	AlignSectors int64
	Partitions   []Partition
	Reserved     []Span
}

// Issue is one problem discovered while validating a table.
type Issue struct {
	Code      string
	Partition string
	Detail    string
}

// Report is the outcome of Validate.
type Report struct {
	Image     string
	Source    string
	Issues    []Issue
	PrimaryOK bool
	BackupOK  bool
}

// Result is the outcome of Apply.
type Result struct {
	PlanID   string
	Wrote    int
	Source   string
	Replayed bool
}

// PartitionTablePlanner validates and applies partition layouts.
type PartitionTablePlanner struct {
}

// NewPartitionTablePlanner builds an empty planner.
func NewPartitionTablePlanner() *PartitionTablePlanner {
	return &PartitionTablePlanner{}
}

// Load attaches one image and its partition table to the planner.
func (p *PartitionTablePlanner) Load(image string, table Table) error {
	return errNotImplemented
}

// AddPartition appends one partition to the loaded table.
func (p *PartitionTablePlanner) AddPartition(part Partition) error {
	return errNotImplemented
}

// RemovePartition drops one partition from the loaded table.
func (p *PartitionTablePlanner) RemovePartition(id string) error {
	return errNotImplemented
}

// Validate compares the primary and backup tables of the loaded image.
func (p *PartitionTablePlanner) Validate() (Report, error) {
	return Report{}, errNotImplemented
}

// Plan normalises a proposed layout and registers it for Apply.
func (p *PartitionTablePlanner) Plan(l Layout) (Layout, error) {
	return Layout{}, errNotImplemented
}

// Apply writes a registered plan, backup table first and primary second.
func (p *PartitionTablePlanner) Apply(planID string) (Result, error) {
	return Result{}, errNotImplemented
}

// Align rounds a sector up to the configured alignment.
func (p *PartitionTablePlanner) Align(n int64) (int64, error) {
	return 0, errNotImplemented
}

// Fix repairs one issue reported for a plan.
func (p *PartitionTablePlanner) Fix(planID string, issue string) error {
	return errNotImplemented
}

// Partitions returns the partitions of the loaded image in table order.
func (p *PartitionTablePlanner) Partitions() []Partition {
	return nil
}

// ExportState serialises the tables, alignment and repair marks.
func (p *PartitionTablePlanner) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the current state with a serialised snapshot.
func (p *PartitionTablePlanner) ImportState(data []byte) error {
	return errNotImplemented
}
