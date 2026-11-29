package task

import (
	"encoding/json"
	"errors"
	"strings"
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
	mu sync.RWMutex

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
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.defined && f.counters.Ingested > 0 {
		return ErrFunnelLocked
	}
	if len(steps) < 2 {
		return ErrNoSteps
	}
	if len(steps) > MaxFunnelSteps {
		return ErrTooManySteps
	}

	seen := make(map[string]struct{}, len(steps))
	copied := make([]Step, len(steps))
	for i, step := range steps {
		if strings.TrimSpace(step.ID) == "" {
			return ErrBlankStep
		}
		if _, ok := seen[step.ID]; ok {
			return ErrDuplicateStep
		}
		seen[step.ID] = struct{}{}
		copied[i] = step
	}

	f.steps = copied
	f.cohort = make([]int64, len(copied)+1)
	f.defined = true
	return nil
}

// Ingest advances one user with one event.
func (f *FunnelStepTracker) Ingest(userID string, ev Event) (Progress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.defined {
		return Progress{}, ErrNotDefined
	}
	if strings.TrimSpace(userID) == "" {
		return Progress{}, ErrInvalidUser
	}
	if ev.Step < 1 || ev.Step > len(f.steps) {
		return Progress{}, ErrInvalidStep
	}
	if ev.At.IsZero() {
		return Progress{}, ErrInvalidEventTime
	}

	f.counters.Ingested++

	user, ok := f.users[userID]
	if ok && ev.At.Sub(user.startedAt) > f.window {
		delete(f.users, userID)
		f.counters.WindowExpired++
		ok = false
		user = nil
	}

	if !ok {
		if ev.Step != 1 {
			f.counters.Skipped++
			return Progress{}, ErrStepSkipped
		}
		user = &funnelUser{
			step:      1,
			startedAt: ev.At,
			lastSeen:  ev.At,
		}
		f.users[userID] = user
		f.cohort[1]++
		f.counters.Applied++
		f.enforceCapacity()
		return f.progressOf(userID, user), nil
	}

	switch {
	case ev.Step == user.step:
		user.lastSeen = ev.At
		f.counters.Duplicates++
		f.counters.Applied++
	case ev.Step == user.step+1:
		user.step = ev.Step
		user.lastSeen = ev.At
		f.cohort[ev.Step]++
		f.counters.Applied++
		if user.step == len(f.steps) {
			f.counters.Completed++
		}
	default:
		f.counters.Skipped++
		return Progress{}, ErrStepSkipped
	}
	return f.progressOf(userID, user), nil
}

// Progress reports one user's current position.
func (f *FunnelStepTracker) Progress(userID string) (Progress, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	user, ok := f.users[userID]
	if !ok {
		return Progress{}, false
	}
	return f.progressOf(userID, user), true
}

// Complete reports whether the user reached the last step.
func (f *FunnelStepTracker) Complete(userID string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	user, ok := f.users[userID]
	return ok && f.defined && user.step == len(f.steps)
}

// Reset drops one user's progress.
func (f *FunnelStepTracker) Reset(userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.users[userID]; !ok {
		return ErrUserNotFound
	}
	delete(f.users, userID)
	f.counters.Resets++
	return nil
}

// CohortCounts returns cumulative reach counts indexed by step ordinal.
func (f *FunnelStepTracker) CohortCounts() []int64 {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.cohort == nil {
		return nil
	}
	counts := make([]int64, len(f.cohort))
	copy(counts, f.cohort)
	return counts
}

// SetMaxUsers changes the resident user capacity.
func (f *FunnelStepTracker) SetMaxUsers(n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if n <= 0 {
		return ErrInvalidCapacity
	}
	f.maxUsers = n
	f.enforceCapacity()
	return nil
}

// SetWindow changes the funnel window.
func (f *FunnelStepTracker) SetWindow(d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if d <= 0 {
		return ErrInvalidWindow
	}
	f.window = d
	return nil
}

// Stats returns a snapshot of the tracker counters.
func (f *FunnelStepTracker) Stats() Stats {
	f.mu.RLock()
	defer f.mu.RUnlock()

	return Stats{
		Defined:       f.defined,
		Steps:         len(f.steps),
		MaxUsers:      f.maxUsers,
		Window:        f.window,
		ActiveUsers:   len(f.users),
		Ingested:      f.counters.Ingested,
		Applied:       f.counters.Applied,
		Duplicates:    f.counters.Duplicates,
		Skipped:       f.counters.Skipped,
		WindowExpired: f.counters.WindowExpired,
		Evicted:       f.counters.Evicted,
		Resets:        f.counters.Resets,
		Completed:     f.counters.Completed,
	}
}

// Snapshot serialises the whole tracker for restart recovery.
func (f *FunnelStepTracker) Snapshot() ([]byte, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	snap := funnelSnapshot{
		Version:  1,
		Window:   int64(f.window),
		MaxUsers: f.maxUsers,
		Cohort:   append([]int64(nil), f.cohort...),
		Users:    make([]funnelUserSnapshot, 0, len(f.users)),
		Counters: f.counters,
	}
	if f.steps != nil {
		snap.Steps = append([]Step(nil), f.steps...)
	}
	for userID, user := range f.users {
		snap.Users = append(snap.Users, funnelUserSnapshot{
			UserID:    userID,
			Step:      user.step,
			StartedAt: user.startedAt,
			LastSeen:  user.lastSeen,
		})
	}
	return json.Marshal(snap)
}

// Restore replaces the whole tracker from a snapshot payload.
func (f *FunnelStepTracker) Restore(payload []byte) error {
	var snap funnelSnapshot
	if err := json.Unmarshal(payload, &snap); err != nil {
		return ErrBadSnapshot
	}
	if len(snap.Steps) < 2 || len(snap.Steps) > MaxFunnelSteps {
		return ErrBadSnapshot
	}
	seen := make(map[string]struct{}, len(snap.Steps))
	for _, step := range snap.Steps {
		if strings.TrimSpace(step.ID) == "" {
			return ErrBadSnapshot
		}
		if _, ok := seen[step.ID]; ok {
			return ErrBadSnapshot
		}
		seen[step.ID] = struct{}{}
	}
	if snap.MaxUsers <= 0 {
		return ErrBadSnapshot
	}
	if snap.Window <= 0 {
		return ErrBadSnapshot
	}
	if len(snap.Cohort) != len(snap.Steps)+1 {
		return ErrBadSnapshot
	}
	for _, count := range snap.Cohort {
		if count < 0 {
			return ErrBadSnapshot
		}
	}

	users := make(map[string]*funnelUser, len(snap.Users))
	for _, record := range snap.Users {
		if strings.TrimSpace(record.UserID) == "" {
			return ErrBadSnapshot
		}
		if record.Step < 1 || record.Step > len(snap.Steps) {
			return ErrBadSnapshot
		}
		if record.StartedAt.IsZero() || record.LastSeen.IsZero() {
			return ErrBadSnapshot
		}
		if _, ok := users[record.UserID]; ok {
			return ErrBadSnapshot
		}
		users[record.UserID] = &funnelUser{
			step:      record.Step,
			startedAt: record.StartedAt,
			lastSeen:  record.LastSeen,
		}
	}

	steps := append([]Step(nil), snap.Steps...)
	cohort := append([]int64(nil), snap.Cohort...)

	f.mu.Lock()
	defer f.mu.Unlock()

	f.defined = true
	f.steps = steps
	f.window = time.Duration(snap.Window)
	f.maxUsers = snap.MaxUsers
	f.cohort = cohort
	f.users = users
	f.counters = snap.Counters
	return nil
}

func (f *FunnelStepTracker) enforceCapacity() {
	for len(f.users) > f.maxUsers {
		var oldestID string
		var oldestSeen time.Time
		first := true
		for userID, user := range f.users {
			if first || user.lastSeen.Before(oldestSeen) {
				oldestID = userID
				oldestSeen = user.lastSeen
				first = false
			}
		}
		delete(f.users, oldestID)
		f.counters.Evicted++
	}
}

func (f *FunnelStepTracker) progressOf(userID string, user *funnelUser) Progress {
	return Progress{
		UserID:    userID,
		Step:      user.step,
		Started:   true,
		Completed: user.step == len(f.steps),
		StartedAt: user.startedAt,
		LastSeen:  user.lastSeen,
	}
}
