package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPath   = errors.New("invalid mount path")
	ErrMountExists   = errors.New("mount point already exists")
	ErrMountNotFound = errors.New("mount point not found")
	ErrNoParent      = errors.New("parent mount point not found")
	ErrDepthExceeded = errors.New("mount depth limit exceeded")
	ErrMountLimit    = errors.New("mount count limit exceeded")
	ErrRootProtected = errors.New("root mount cannot be removed or moved")
	ErrMountBusy     = errors.New("mount point still has children")
	ErrBadMode       = errors.New("invalid propagation mode")
	ErrNotBindable   = errors.New("mount is not bindable")
	ErrBadTarget     = errors.New("invalid move target")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

const (
	RootPath = "/"

	ModeShared  = "shared"
	ModeSlave   = "slave"
	ModePrivate = "private"

	EventMount       = "mount"
	EventUnmount     = "unmount"
	EventUnmountLazy = "unmount-lazy"
	EventBind        = "bind"
	EventMove        = "move"
	EventPropagation = "propagation"
)

// Flags marks mount attributes that survive bind and move operations.
type Flags uint32

const (
	FlagReadOnly Flags = 1 << iota
	FlagNoExec
	FlagUnbindable
)

// Config carries the hard limits of one mount namespace tree.
type Config struct {
	MaxMounts        int
	MaxDepth         int
	MaxEventsPerPath int
}

// Mount is the externally visible state of one mount point.
type Mount struct {
	Path   string
	Source string
	Flags  Flags
	Mode   string
}

// Event is one recorded mutation together with the mounts that received it.
type Event struct {
	Seq     int64
	Kind    string
	Path    string
	Targets []string
}

// Stats is a snapshot of the tree counters.
type Stats struct {
	Mounts int
	Groups int
	Events int
}

// MountPropagationTree stores the mount hierarchy and its peer groups.
type MountPropagationTree struct {
	cfg Config
}

func NewMountPropagationTree(cfg Config) *MountPropagationTree {
	return &MountPropagationTree{cfg: cfg}
}

func (t *MountPropagationTree) Mount(path, source string, flags Flags) error {
	return errNotImplemented
}

func (t *MountPropagationTree) Unmount(path string, lazy bool) error {
	return errNotImplemented
}

func (t *MountPropagationTree) SetPropagation(path, mode string) error {
	return errNotImplemented
}

func (t *MountPropagationTree) Bind(src, dst string, recursive bool) error {
	return errNotImplemented
}

func (t *MountPropagationTree) Move(src, dst string) error {
	return errNotImplemented
}

func (t *MountPropagationTree) Peers(path string) ([]string, error) {
	return nil, errNotImplemented
}

func (t *MountPropagationTree) Propagate(path string) []string {
	return nil
}

func (t *MountPropagationTree) Events(since int64) []Event {
	return nil
}

func (t *MountPropagationTree) MountAt(path string) (Mount, bool) {
	return Mount{}, false
}

func (t *MountPropagationTree) Stats() Stats {
	return Stats{}
}

func (t *MountPropagationTree) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (t *MountPropagationTree) Restore(data []byte) error {
	return errNotImplemented
}
