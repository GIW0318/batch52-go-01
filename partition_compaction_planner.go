package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

const (
	MaxPartitions        = 32
	MaxFilesPerPartition = 512
	MaxPlanEntries       = 256
	MaxReaders           = 64
	MinTargetSize        = 1
	MaxTargetSize        = int64(1) << 40
	DefaultTargetSize    = int64(128) << 20
)

var (
	ErrPartitionExists   = errors.New("partition already registered")
	ErrPartitionLimit    = errors.New("partition limit exceeded")
	ErrUnknownPartition  = errors.New("unknown partition")
	ErrInvalidPartition  = errors.New("invalid partition name")
	ErrInvalidFile       = errors.New("invalid file id")
	ErrInvalidFileSize   = errors.New("invalid file size")
	ErrDuplicateFile     = errors.New("duplicate file id")
	ErrUnknownFile       = errors.New("unknown file id")
	ErrFileLimit         = errors.New("file limit exceeded")
	ErrInvalidBudget     = errors.New("invalid compaction budget")
	ErrInvalidTargetSize = errors.New("invalid target size")
	ErrPlanLimit         = errors.New("plan entry limit exceeded")
	ErrNoFiles           = errors.New("partition has no files")
	ErrPlanNotFound      = errors.New("unknown plan")
	ErrPlanStale         = errors.New("plan file set changed")
	ErrPlanCancelled     = errors.New("plan already cancelled")
	ErrPlanApplied       = errors.New("plan already applied")
	ErrReaderLimit       = errors.New("reader limit exceeded")
	ErrNoReaders         = errors.New("no readers to close")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// FileID identifies one data file.
type FileID string

// Partition is one registered table partition.
type Partition struct {
	Name string
}

// FileMeta is one file of a partition.
type FileMeta struct {
	ID         FileID
	Partition  string
	Size       int64
	Generation int
}

// Budget caps one compaction plan.
type Budget struct {
	MaxBytes int64
	MaxFiles int
}

// Group is one bin of files rewritten together.
type Group struct {
	Files []FileID
	Size  int64
	Large bool
}

// Plan is one compaction plan.
type Plan struct {
	ID         string
	Partition  string
	Groups     []Group
	Uncovered  []FileID
	Bytes      int64
	Files      int
	Generation int
	SetVersion int
}

// Result is the outcome of applying one plan.
type Result struct {
	PlanID      string
	Applied     bool
	Groups      int
	FilesBefore int
	FilesAfter  int
	Bytes       int64
	Generation  int
}

// PartitionCompactionPlanner owns partitions, files and in-flight plans.
type PartitionCompactionPlanner struct {
	mu         sync.Mutex
	target     int64
	partitions map[string]Partition
	plans      map[string]Plan
	planSeq    int
}

// NewPartitionCompactionPlanner creates an empty planner.
func NewPartitionCompactionPlanner() *PartitionCompactionPlanner {
	return &PartitionCompactionPlanner{
		target:     DefaultTargetSize,
		partitions: make(map[string]Partition),
		plans:      make(map[string]Plan),
	}
}

// RegisterPartition registers one partition.
func (p *PartitionCompactionPlanner) RegisterPartition(part Partition) error {
	return errNotImplemented
}

// AddFile registers one file of a partition.
func (p *PartitionCompactionPlanner) AddFile(f FileMeta) error {
	return errNotImplemented
}

// RemoveFile removes one file from whichever partition owns it.
func (p *PartitionCompactionPlanner) RemoveFile(f FileID) error {
	return errNotImplemented
}

// Plan builds one compaction plan for a partition under a budget.
func (p *PartitionCompactionPlanner) Plan(partition string, budget Budget) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Apply executes one plan and switches files to a new generation.
func (p *PartitionCompactionPlanner) Apply(planID string) (Result, error) {
	return Result{}, errNotImplemented
}

// Cancel marks one pending plan as cancelled.
func (p *PartitionCompactionPlanner) Cancel(planID string) error {
	return errNotImplemented
}

// Readers reports how many readers are pinned on a partition.
func (p *PartitionCompactionPlanner) Readers(partition string) (int, error) {
	return 0, errNotImplemented
}

// OpenReader pins one reader on a partition.
func (p *PartitionCompactionPlanner) OpenReader(partition string) error {
	return errNotImplemented
}

// CloseReader releases one reader of a partition.
func (p *PartitionCompactionPlanner) CloseReader(partition string) error {
	return errNotImplemented
}

// SetTargetSize sets the target output file size.
func (p *PartitionCompactionPlanner) SetTargetSize(n int64) error {
	return errNotImplemented
}

// Generation reports the current generation of a partition.
func (p *PartitionCompactionPlanner) Generation(partition string) (int, error) {
	return 0, errNotImplemented
}

// Snapshot serialises partitions, files, generations and in-flight plans.
func (p *PartitionCompactionPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces partitions, files and plans from a snapshot.
func (p *PartitionCompactionPlanner) Restore(data []byte) error {
	return errNotImplemented
}
