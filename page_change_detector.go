package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidTarget   = errors.New("target requires id and url")
	ErrTargetExists    = errors.New("target already registered")
	ErrTargetLimit     = errors.New("target capacity reached")
	ErrUnknownTarget   = errors.New("target not registered")
	ErrInvalidInterval = errors.New("interval must be positive")
	ErrUnknownVersion  = errors.New("change version is not pending")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Hash is the normalized fingerprint of a block or a whole document.
type Hash string

// Target is one monitored page.
type Target struct {
	ID       string
	URL      string
	Interval time.Duration
}

// Block is one addressable fragment of a page.
type Block struct {
	Key  string
	HTML string
}

// Document is the block view of one fetched page.
type Document struct {
	Blocks []Block
}

// ChangeKind classifies one block-level change.
type ChangeKind int

const (
	ChangeNone ChangeKind = iota
	ChangeAdded
	ChangeRemoved
	ChangeModified
)

// BlockDiff is the change of one block between two fetches.
type BlockDiff struct {
	Key    string
	Kind   ChangeKind
	Before Hash
	After  Hash
}

// Diff is the pending change set of one target.
type Diff struct {
	TargetID string
	Version  Hash
	Blocks   []BlockDiff
	FirstAt  time.Time
	LastAt   time.Time
	Acked    bool
}

// Outcome is the result handed to the polling scheduler.
type Outcome int

const (
	FetchOK Outcome = iota
	FetchError
)

// Stats is a point-in-time summary of the detector.
type Stats struct {
	Targets  int
	Pending  int
	Diffs    int
	Versions int
	Backoffs int
	Skipped  int
}

// Config bounds the detector. Zero values fall back to defaults.
type Config struct {
	MaxTargets        int
	MaxVersions       int
	MaxDiffBlocks     int
	MaxNoiseSelectors int
	DefaultInterval   time.Duration
	BackoffBase       time.Duration
	BackoffMax        time.Duration
}

// PageChangeDetector tracks per-block versions and polling schedules.
type PageChangeDetector struct {
	cfg Config
}

func NewPageChangeDetector(cfg Config) *PageChangeDetector {
	return &PageChangeDetector{cfg: cfg}
}

func (det *PageChangeDetector) SetNow(now time.Time) {
}

func (det *PageChangeDetector) AddTarget(id string, target Target) error {
	return errNotImplemented
}

func (det *PageChangeDetector) SetNoise(id string, selectors []string) error {
	return errNotImplemented
}

func (det *PageChangeDetector) Ingest(id string, doc Document, at time.Time) (Diff, error) {
	return Diff{}, errNotImplemented
}

func (det *PageChangeDetector) Fingerprint(doc Document) (Hash, error) {
	return "", errNotImplemented
}

func (det *PageChangeDetector) Changes(id string, since time.Time) ([]Diff, error) {
	return nil, errNotImplemented
}

func (det *PageChangeDetector) SetInterval(id string, d time.Duration) error {
	return errNotImplemented
}

func (det *PageChangeDetector) Backoff(id string, outcome Outcome) error {
	return errNotImplemented
}

func (det *PageChangeDetector) Ack(id string, version Hash) error {
	return errNotImplemented
}

func (det *PageChangeDetector) NextRun(id string) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

func (det *PageChangeDetector) Stats() Stats {
	return Stats{}
}

func (det *PageChangeDetector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (det *PageChangeDetector) Restore(data []byte) error {
	return errNotImplemented
}
