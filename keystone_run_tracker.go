package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTeam     = errors.New("invalid team id")
	ErrInvalidRunID    = errors.New("invalid run id")
	ErrInvalidMember   = errors.New("invalid member id")
	ErrInvalidLevel    = errors.New("keystone level outside configured bounds")
	ErrInvalidAffix    = errors.New("invalid affix")
	ErrInvalidDuration = errors.New("time limit must be positive")
	ErrInvalidTime     = errors.New("finish time precedes start time")
	ErrNoKeystone      = errors.New("team has no keystone")
	ErrTeamBusy        = errors.New("team already holds an active run")
	ErrRunNotFound     = errors.New("run not found")
	ErrRunExists       = errors.New("run id already used")
	ErrRunSettled      = errors.New("run already settled")
	ErrDuplicateAffix  = errors.New("affix already attached")
	ErrAffixLimit      = errors.New("affix limit reached")
	ErrNotMember       = errors.New("player is not a member of the run")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// RunState is the lifecycle state of one keystone attempt.
type RunState string

const (
	RunActive    RunState = "active"
	RunCompleted RunState = "completed"
	RunAbandoned RunState = "abandoned"
	RunVoided    RunState = "voided"
)

// KeystoneConfig bounds levels, affixes and weekly vault slots.
type KeystoneConfig struct {
	MinLevel   int
	MaxLevel   int
	MaxAffixes int
	VaultSlots int
}

// Run is one keystone attempt.
type Run struct {
	RunID     string
	TeamID    string
	Level     int
	Affixes   []string
	Members   []string
	Departed  []string
	StartedAt time.Time
	TimeLimit time.Duration
	Week      int
	State     RunState
}

// RunResult is the frozen settlement of one run.
type RunResult struct {
	RunID          string
	TeamID         string
	LevelBefore    int
	LevelAfter     int
	Timed          bool
	Depleted       bool
	VaultWeek      int
	VaultCredits   map[string]int
	AlreadySettled bool
}

// KeystoneRunTracker owns keystone keys, runs and weekly vault credit.
type KeystoneRunTracker struct {
	cfg KeystoneConfig
}

func NewKeystoneRunTracker(cfg KeystoneConfig) *KeystoneRunTracker {
	return &KeystoneRunTracker{cfg: cfg}
}

func (k *KeystoneRunTracker) SetKey(teamID string, level int) error {
	return errNotImplemented
}

func (k *KeystoneRunTracker) KeyLevel(teamID string) int {
	return 0
}

func (k *KeystoneRunTracker) Depleted(teamID string) bool {
	return false
}

func (k *KeystoneRunTracker) StartRun(runID, teamID string, members []string, startedAt time.Time, timeLimit time.Duration) (Run, error) {
	return Run{}, errNotImplemented
}

func (k *KeystoneRunTracker) AddAffix(runID, affix string) error {
	return errNotImplemented
}

func (k *KeystoneRunTracker) RemoveAffix(runID, affix string) error {
	return errNotImplemented
}

func (k *KeystoneRunTracker) LeaveRun(runID, memberID string) error {
	return errNotImplemented
}

func (k *KeystoneRunTracker) CompleteRun(runID string, finishedAt time.Time) (RunResult, error) {
	return RunResult{}, errNotImplemented
}

func (k *KeystoneRunTracker) AbandonRun(runID string) error {
	return errNotImplemented
}

func (k *KeystoneRunTracker) TimeRemaining(runID string, at time.Time) time.Duration {
	return 0
}

func (k *KeystoneRunTracker) MemberBest(teamID, memberID string) int {
	return 0
}

func (k *KeystoneRunTracker) VaultCredit(teamID, memberID string, week int) int {
	return 0
}

func (k *KeystoneRunTracker) VoidReason(runID string) string {
	return ""
}

func (k *KeystoneRunTracker) ResetWeek(week int) int {
	return 0
}

func (k *KeystoneRunTracker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (k *KeystoneRunTracker) Restore(data []byte) error {
	return errNotImplemented
}
