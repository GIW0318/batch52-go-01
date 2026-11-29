package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrBadPID            = errors.New("invalid process id")
	ErrProcessNotFound   = errors.New("process not registered")
	ErrDuplicateResource = errors.New("duplicate resource id")
	ErrBadResource       = errors.New("invalid resource")
	ErrResourceLimit     = errors.New("resource count limit exceeded")
	ErrImageLimit        = errors.New("image count limit exceeded")
	ErrImageNotFound     = errors.New("image not found")
	ErrMissingDependency = errors.New("resource dependency is missing")
	ErrDependencyCycle   = errors.New("resource dependency cycle")
	ErrBadTarget         = errors.New("invalid restore target")
	ErrTargetConflict    = errors.New("restore target has conflicts")
	ErrBadLimits         = errors.New("invalid planner limits")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	ResourceNamespace = "namespace"
	ResourceMount     = "mount"
	ResourceFile      = "file"
	ResourceSocket    = "socket"
	ResourceMap       = "map"

	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"

	IssueEmptyImage        = "empty-image"
	IssueMissingDependency = "missing-dependency"
	IssueDependencyCycle   = "dependency-cycle"
)

// Resource is one process-held resource recorded in a checkpoint image.
type Resource struct {
	ID        string
	Kind      string
	Path      string
	Port      int
	FD        int
	Digest    string
	DependsOn []string
}

// Limits carries the per-image resource cap and the retained image cap.
type Limits struct {
	MaxResourcesPerImage int
	MaxImages            int
}

// Image is one immutable checkpoint of a process resource list.
type Image struct {
	ID        string
	PID       string
	CreatedAt time.Time
	Pinned    bool
	Resources []Resource
}

// Target describes the environment a checkpoint is restored into.
type Target struct {
	ID            string
	OccupiedPorts []int
	OccupiedPaths []string
	ExistingIDs   []string
}

// Conflict marks one target-side collision found while planning.
type Conflict struct {
	Kind   string
	Ref    string
	Detail string
}

// RestorePlan is the ordered restore sequence together with detected conflicts.
type RestorePlan struct {
	ImageID   string
	TargetID  string
	Order     []string
	Conflicts []Conflict
}

// Session is one live restore attempt.
type Session struct {
	ID        string
	ImageID   string
	TargetID  string
	StartedAt time.Time
}

// Issue is one consistency problem reported by Verify.
type Issue struct {
	Code       string
	ResourceID string
	Detail     string
}

// Change is one resource difference reported by Diff.
type Change struct {
	Kind       string
	ResourceID string
	Detail     string
}

// Stats is a snapshot of the planner counters.
type Stats struct {
	Images        int
	Resources     int
	ConflictPlans int
	Restores      int
	Pruned        int
}

// ProcessCheckpointPlanner captures process resources and plans their restore order.
type ProcessCheckpointPlanner struct {
	cfg Limits
}

func NewProcessCheckpointPlanner(l Limits) *ProcessCheckpointPlanner {
	return &ProcessCheckpointPlanner{cfg: l}
}

func (p *ProcessCheckpointPlanner) SetLimits(l Limits) error {
	return errNotImplemented
}

func (p *ProcessCheckpointPlanner) RegisterProcess(pid string, resources []Resource) error {
	return errNotImplemented
}

func (p *ProcessCheckpointPlanner) Capture(pid string, at time.Time) (Image, error) {
	return Image{}, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Resources(imageID string) ([]Resource, error) {
	return nil, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Plan(imageID string, target Target) (RestorePlan, error) {
	return RestorePlan{}, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Restore(imageID string, target Target) (Session, error) {
	return Session{}, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Verify(imageID string) ([]Issue, error) {
	return nil, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Diff(a, b string) ([]Change, error) {
	return nil, errNotImplemented
}

func (p *ProcessCheckpointPlanner) Prune(keep int) int {
	return 0
}

func (p *ProcessCheckpointPlanner) Stats() Stats {
	return Stats{}
}

func (p *ProcessCheckpointPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (p *ProcessCheckpointPlanner) LoadSnapshot(data []byte) error {
	return errNotImplemented
}
