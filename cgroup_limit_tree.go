package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPath     = errors.New("invalid group path")
	ErrGroupExists     = errors.New("group already exists")
	ErrGroupNotFound   = errors.New("group not found")
	ErrNoParent        = errors.New("parent group not found")
	ErrDepthExceeded   = errors.New("group depth limit exceeded")
	ErrGroupBusy       = errors.New("group still has children or tasks")
	ErrInvalidLimit    = errors.New("invalid limit value")
	ErrUnknownResource = errors.New("unknown resource kind")
	ErrInvalidAmount   = errors.New("invalid charge amount")
	ErrLimitExceeded   = errors.New("resource limit exceeded")
	ErrInvalidTask     = errors.New("invalid task id")
	ErrTaskExists      = errors.New("task already attached to this group")
	ErrTaskNotFound    = errors.New("task not attached")
	ErrTaskLimit       = errors.New("group task limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	RootPath = "/"

	ResourceCPU    = "cpu"
	ResourceMemory = "memory"
	ResourcePids   = "pids"
)

// Config carries the nesting and fan-out limits of one tree.
type Config struct {
	MaxDepth         int
	MaxTasksPerGroup int
}

// Limits maps a resource kind to its upper bound; a zero value means no bound.
type Limits map[string]int64

// Pressure reports whether a group has been driven past its effective bound.
type Pressure struct {
	Reclaiming bool
	Resource   string
	Usage      int64
	Limit      int64
}

// Stats is a snapshot of the tree counters.
type Stats struct {
	Groups    int
	Tasks     int
	Charged   int64
	Rejected  int64
	Pressured int
}

// CgroupLimitTree keeps the control group hierarchy together with limits and usage.
type CgroupLimitTree struct {
	cfg Config
}

func NewCgroupLimitTree(cfg Config) *CgroupLimitTree {
	return &CgroupLimitTree{cfg: cfg}
}

func (t *CgroupLimitTree) Create(path string, limits Limits) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) Remove(path string) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) SetLimit(path, resource string, value int64) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) Attach(path, task string) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) Detach(task string) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) Effective(path, resource string) (int64, error) {
	return 0, errNotImplemented
}

func (t *CgroupLimitTree) Charge(path, resource string, amount int64) error {
	return errNotImplemented
}

func (t *CgroupLimitTree) Usage(path, resource string) (int64, bool) {
	return 0, false
}

func (t *CgroupLimitTree) Pressure(path string) (Pressure, error) {
	return Pressure{}, errNotImplemented
}

func (t *CgroupLimitTree) Stats() Stats {
	return Stats{}
}

func (t *CgroupLimitTree) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (t *CgroupLimitTree) Restore(data []byte) error {
	return errNotImplemented
}
