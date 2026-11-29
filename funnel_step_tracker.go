package task

import (
	"errors"
	"sync"
	"time"
)

const (
	// MaxFunnelSteps caps the declared step list.
	MaxFunnelSteps = 32

	// DefaultMaxUsers is the default resident user capacity.
	DefaultMaxUsers = 10000

	// DefaultWindow is the default per-user funnel window.
	DefaultWindow = 24 * time.Hour
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrNoSteps          = errors.New("funnel needs at least two steps")
	ErrTooManySteps     = errors.New("funnel exceeds maximum step count")
	ErrBlankStep        = errors.New("step id is blank")
	ErrDuplicateStep    = errors.New("duplicate step id")
	ErrFunnelLocked     = errors.New("funnel is already receiving events")
	ErrInvalidUser      = errors.New("user id is blank")
	ErrInvalidStep      = errors.New("step ordinal out of range")
	ErrInvalidEventTime = errors.New("event time is zero")
	ErrNotDefined       = errors.New("funnel is not defined")
	ErrUserNotFound     = errors.New("user not tracked")
	ErrInvalidCapacity  = errors.New("user capacity must be positive")
	ErrInvalidWindow    = errors.New("window must be positive")
	ErrStepSkipped      = errors.New("event step does not continue the funnel")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Step is one ordered funnel stage.
type Step struct {
	ID   string
	Name string
}

// Event is one reported funnel interaction.
type Event struct {
	ID   string
	Step int
	At   time.Time
}

// Progress is the current position of one user.
type Progress struct {
	UserID    string
	Step      int
	Started   bool
	Completed bool
	StartedAt time.Time
	LastSeen  time.Time
}

// Stats is a read only view of the tracker.
type Stats struct {
	Defined       bool
	Steps         int
	MaxUsers      int
	Window        time.Duration
	ActiveUsers   int
	Ingested      uint64
	Applied       uint64
	Duplicates    uint64
	Skipped       uint64
	WindowExpired uint64
	Evicted       uint64
	Resets        uint64
	Completed     uint64
}

type funnelUser struct {
	step      int
	startedAt time.Time
	lastSeen  time.Time
}

type funnelCounters struct {
	Ingested      uint64
	Applied       uint64
	Duplicates    uint64
	Skipped       uint64
	WindowExpired uint64
	Evicted       uint64
	Resets        uint64
	Completed     uint64
}

type funnelUserSnapshot struct {
	UserID    string
	Step      int
	StartedAt time.Time
	LastSeen  time.Time
}

type funnelSnapshot struct {
	Version  int
	Steps    []Step
	Window   int64
	MaxUsers int
	Cohort   []int64
	Users    []funnelUserSnapshot
	Counters funnelCounters
}

// FunnelStepTracker tracks ordered funnel progress per user.
type FunnelStepTracker struct {
	mu sync.Mutex

	defined  bool
	steps    []Step
	window   time.Duration
	maxUsers int
	users    map[string]*funnelUser
	cohort   []int64
	counters funnelCounters
}

// NewFunnelStepTracker returns a tracker with default capacity and window.
func NewFunnelStepTracker() *FunnelStepTracker {
	return &FunnelStepTracker{
		window:   DefaultWindow,
		maxUsers: DefaultMaxUsers,
		users:    make(map[string]*funnelUser),
	}
}

// Define installs the ordered step list.
func (f *FunnelStepTracker) Define(steps []Step) error {
	return errNotImplemented
}

// Ingest advances one user with one event.
func (f *FunnelStepTracker) Ingest(userID string, ev Event) (Progress, error) {
	return Progress{}, errNotImplemented
}

// Progress reports one user's current position.
func (f *FunnelStepTracker) Progress(userID string) (Progress, bool) {
	return Progress{}, false
}

// Complete reports whether the user reached the last step.
func (f *FunnelStepTracker) Complete(userID string) bool {
	return false
}

// Reset drops one user's progress.
func (f *FunnelStepTracker) Reset(userID string) error {
	return errNotImplemented
}

// CohortCounts returns cumulative reach counts indexed by step ordinal.
func (f *FunnelStepTracker) CohortCounts() []int64 {
	return nil
}

// SetMaxUsers changes the resident user capacity.
func (f *FunnelStepTracker) SetMaxUsers(n int) error {
	return errNotImplemented
}

// SetWindow changes the funnel window.
func (f *FunnelStepTracker) SetWindow(d time.Duration) error {
	return errNotImplemented
}

// Stats returns a snapshot of the tracker counters.
func (f *FunnelStepTracker) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole tracker for restart recovery.
func (f *FunnelStepTracker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole tracker from a snapshot payload.
func (f *FunnelStepTracker) Restore(payload []byte) error {
	return errNotImplemented
}
