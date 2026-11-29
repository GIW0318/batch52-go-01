package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrTreeNotFound      = errors.New("process tree not found")
	ErrInvalidLabel      = errors.New("invalid checkpoint label")
	ErrOrphanProcess     = errors.New("process tree contains orphan child")
	ErrInvalidPID        = errors.New("invalid process id")
	ErrTooManyOpenFiles  = errors.New("too many open files in one process")
	ErrTooManyNamespaces = errors.New("too many namespaces in tree")
	ErrImageQuota        = errors.New("checkpoint image quota exceeded")
	ErrImageNotFound     = errors.New("checkpoint image not found")
	ErrInvalidTarget     = errors.New("invalid restore target")
	ErrIncompatible      = errors.New("image incompatible with target")
	ErrSessionNotFound   = errors.New("restore session not found")
	ErrSessionCommitted  = errors.New("restore session already committed")
	ErrSessionQuota      = errors.New("restore session quota exceeded")
	ErrInvalidBind       = errors.New("invalid mount binding")
	ErrBadState          = errors.New("malformed state payload")
)

// Session states reported by Sessions and by Session.State.
const (
	SessionOpen       = "open"
	SessionCommitted  = "committed"
	SessionRolledBack = "rolled_back"
)

// Config carries the hard caps applied to the coordinator.
type Config struct {
	MaxImages              int
	MaxOpenFilesPerProcess int
	MaxNamespaces          int
	MaxSessions            int
}

// ProcessSpec describes one member of a frozen process tree.
type ProcessSpec struct {
	PID       int
	PPID      int
	Name      string
	OpenFiles []string
	Signals   []string
}

// MountSpec is one external mount declared by a frozen tree.
type MountSpec struct {
	GuestPath string
	HostPath  string
}

// PortSpec declares how a listening endpoint is rebuilt on the target.
type PortSpec struct {
	Port    int
	Proto   string
	Rebuild bool
}

// Tree is a registered process tree that can be checkpointed.
type Tree struct {
	Name       string
	Processes  []ProcessSpec
	Mounts     []MountSpec
	Ports      []PortSpec
	Namespaces []string
}

// Options carries the caller supplied metadata of one checkpoint.
type Options struct {
	Label  string
	Kernel string
	Arch   string
}

// Image is the catalogue record of a stored checkpoint.
type Image struct {
	ID           string
	Tree         string
	Label        string
	Kernel       string
	Arch         string
	ProcessCount int
	CreatedAt    int64
}

// Manifest is the read only view of a stored checkpoint.
type Manifest struct {
	Image      string
	Label      string
	Kernel     string
	Arch       string
	PIDs       []int
	OpenFiles  int
	Mounts     []MountSpec
	Namespaces []string
	Signals    map[string]string
}

// Target describes the environment that will host a restore.
type Target struct {
	Host       string
	Kernel     string
	Arch       string
	BusyPIDs   []int
	AbortAfter int
}

// RestoredProcess maps one source process onto a target process id.
type RestoredProcess struct {
	PID       int
	SourcePID int
	Name      string
}

// Session is one in flight or committed restore.
type Session struct {
	ID        string
	Image     string
	Host      string
	State     string
	Processes []RestoredProcess
}

// CheckpointRestoreCoordinator freezes process trees, stores checkpoint
// images and restores them on a target environment.
type CheckpointRestoreCoordinator struct {
	cfg Config
}

// NewCheckpointRestoreCoordinator builds a coordinator with the given caps.
func NewCheckpointRestoreCoordinator(cfg Config) *CheckpointRestoreCoordinator {
	return &CheckpointRestoreCoordinator{cfg: cfg}
}

// SetNow overrides the logical clock used for image creation stamps.
func (c *CheckpointRestoreCoordinator) SetNow(t int64) {
}

// AddTree registers a process tree under its name.
func (c *CheckpointRestoreCoordinator) AddTree(t Tree) error {
	return errNotImplemented
}

// Checkpoint freezes a registered tree and stores its catalogue record.
func (c *CheckpointRestoreCoordinator) Checkpoint(tree string, opts Options) (Image, error) {
	return Image{}, errNotImplemented
}

// Inspect returns the stored manifest of one image.
func (c *CheckpointRestoreCoordinator) Inspect(image string) (Manifest, error) {
	return Manifest{}, errNotImplemented
}

// BindMount overrides one guest mount with a host path on the target.
func (c *CheckpointRestoreCoordinator) BindMount(image, guestPath, hostPath string) error {
	return errNotImplemented
}

// Verify checks that an image is internally consistent and fully bound.
func (c *CheckpointRestoreCoordinator) Verify(image string) error {
	return errNotImplemented
}

// Prune keeps the newest keep images and drops the rest.
func (c *CheckpointRestoreCoordinator) Prune(keep int) error {
	return errNotImplemented
}

// RestoreProcess restores an image on the target and returns its session.
func (c *CheckpointRestoreCoordinator) RestoreProcess(image string, target Target) (Session, error) {
	return Session{}, errNotImplemented
}

// Rollback undoes one open session.
func (c *CheckpointRestoreCoordinator) Rollback(session string) error {
	return errNotImplemented
}

// Commit freezes one session so it can no longer be rolled back.
func (c *CheckpointRestoreCoordinator) Commit(session string) error {
	return errNotImplemented
}

// Sessions returns a copy of every session that is not rolled back.
func (c *CheckpointRestoreCoordinator) Sessions() []Session {
	return nil
}

// Images returns the catalogue records in creation order.
func (c *CheckpointRestoreCoordinator) Images() []Image {
	return nil
}

// ExportState serialises the image index, binding table and session progress.
func (c *CheckpointRestoreCoordinator) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the current state with the serialised snapshot.
func (c *CheckpointRestoreCoordinator) ImportState(data []byte) error {
	return errNotImplemented
}
