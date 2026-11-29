package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidTask    = errors.New("task requires id and url with a path")
	ErrTaskExists     = errors.New("task already opened")
	ErrTaskNotFound   = errors.New("task not found")
	ErrPathBusy       = errors.New("output path is already owned by another task")
	ErrTaskLimit      = errors.New("task capacity reached")
	ErrInvalidSize    = errors.New("file size is outside the allowed range")
	ErrInvalidSum     = errors.New("checksum must be hex of a supported algorithm")
	ErrInvalidParts   = errors.New("part count is invalid")
	ErrBadRange       = errors.New("range is malformed or outside the file")
	ErrRangeOverlap   = errors.New("range overlaps a committed range")
	ErrBadDigest      = errors.New("range digest is malformed for the active algorithm")
	ErrDigestConflict = errors.New("range already committed with another digest")
	ErrRangeLimit     = errors.New("range ledger capacity reached")
	ErrTaskState      = errors.New("task is not in the required state")
	ErrBadAlgo        = errors.New("unsupported checksum algorithm")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Range is an inclusive byte interval [Start, End] of one file.
type Range struct {
	Start int64
	End   int64
}

// Mirror is one download source and the digest algorithm it advertises.
type Mirror struct {
	URL  string
	Algo string
}

// TaskState is the lifecycle state of one download task.
type TaskState int

const (
	StateActive TaskState = iota
	StatePaused
	StateComplete
)

// Task is the public view of one download ledger.
type Task struct {
	ID      string
	Path    string
	URL     string
	Size    int64
	Sum     string
	Algo    string
	State   TaskState
	Bytes   int64
	Ranges  int
	Mirrors []Mirror
}

// Result is the outcome of verifying a task.
type Result struct {
	Complete bool
	Bytes    int64
	Missing  []Range
	Ranges   int
}

// Stats summarises the whole ledger.
type Stats struct {
	Tasks      int
	Active     int
	Paused     int
	Complete   int
	Ranges     int
	Bytes      int64
	Commits    int
	Duplicates int
	Conflicts  int
	Mirrors    int
}

// Config bounds the ledger. Zero values fall back to defaults.
type Config struct {
	MaxTasks  int
	MaxRanges int
	MaxSize   int64
}

// DownloadResumeLedger records committed byte ranges of resumable downloads.
type DownloadResumeLedger struct {
	cfg Config
}

func NewDownloadResumeLedger(cfg Config) *DownloadResumeLedger {
	return &DownloadResumeLedger{cfg: cfg}
}

func (l *DownloadResumeLedger) Open(taskID, url string, size int64, sum string) (Task, error) {
	return Task{}, errNotImplemented
}

func (l *DownloadResumeLedger) Plan(taskID string, parts int) ([]Range, error) {
	return nil, errNotImplemented
}

func (l *DownloadResumeLedger) Commit(taskID string, r Range, digest string) error {
	return errNotImplemented
}

func (l *DownloadResumeLedger) Missing(taskID string) ([]Range, error) {
	return nil, errNotImplemented
}

func (l *DownloadResumeLedger) SwitchMirror(taskID, url string) error {
	return errNotImplemented
}

func (l *DownloadResumeLedger) Verify(taskID string) (Result, error) {
	return Result{}, errNotImplemented
}

func (l *DownloadResumeLedger) Pause(taskID string) error {
	return errNotImplemented
}

func (l *DownloadResumeLedger) Resume(taskID string) ([]Range, error) {
	return nil, errNotImplemented
}

func (l *DownloadResumeLedger) Stats() Stats {
	return Stats{}
}

func (l *DownloadResumeLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *DownloadResumeLedger) Restore(data []byte) error {
	return errNotImplemented
}
