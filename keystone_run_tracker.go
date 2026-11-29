package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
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
	mu sync.RWMutex

	cfg          KeystoneConfig
	keys         map[string]*keystoneState
	runs         map[string]*runRecord
	activeByTeam map[string]string
	vault        map[vaultKey]int
	best         map[bestKey]int
}

func NewKeystoneRunTracker(cfg KeystoneConfig) *KeystoneRunTracker {
	return &KeystoneRunTracker{
		cfg:          cfg,
		keys:         make(map[string]*keystoneState),
		runs:         make(map[string]*runRecord),
		activeByTeam: make(map[string]string),
		vault:        make(map[vaultKey]int),
		best:         make(map[bestKey]int),
	}
}

func (k *KeystoneRunTracker) SetKey(teamID string, level int) error {
	teamID = strings.TrimSpace(teamID)
	if teamID == "" {
		return ErrInvalidTeam
	}
	if level < k.cfg.MinLevel || level > k.cfg.MaxLevel {
		return ErrInvalidLevel
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	if _, busy := k.activeByTeam[teamID]; busy {
		return ErrTeamBusy
	}
	k.keys[teamID] = &keystoneState{Level: level}
	return nil
}

func (k *KeystoneRunTracker) KeyLevel(teamID string) int {
	k.mu.RLock()
	defer k.mu.RUnlock()

	if key := k.keys[strings.TrimSpace(teamID)]; key != nil {
		return key.Level
	}
	return 0
}

func (k *KeystoneRunTracker) Depleted(teamID string) bool {
	k.mu.RLock()
	defer k.mu.RUnlock()

	if key := k.keys[strings.TrimSpace(teamID)]; key != nil {
		return key.Depleted
	}
	return false
}

func (k *KeystoneRunTracker) StartRun(runID, teamID string, members []string, startedAt time.Time, timeLimit time.Duration) (Run, error) {
	runID = strings.TrimSpace(runID)
	teamID = strings.TrimSpace(teamID)
	if runID == "" {
		return Run{}, ErrInvalidRunID
	}
	if teamID == "" {
		return Run{}, ErrInvalidTeam
	}
	if timeLimit <= 0 {
		return Run{}, ErrInvalidDuration
	}

	roster := make([]string, 0, len(members))
	seen := make(map[string]struct{}, len(members))
	for _, memberID := range members {
		memberID = strings.TrimSpace(memberID)
		if memberID == "" {
			return Run{}, ErrInvalidMember
		}
		if _, exists := seen[memberID]; exists {
			continue
		}
		seen[memberID] = struct{}{}
		roster = append(roster, memberID)
	}
	if len(roster) == 0 {
		return Run{}, ErrInvalidMember
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	if _, exists := k.runs[runID]; exists {
		return Run{}, ErrRunExists
	}
	key := k.keys[teamID]
	if key == nil {
		return Run{}, ErrNoKeystone
	}
	if _, busy := k.activeByTeam[teamID]; busy {
		return Run{}, ErrTeamBusy
	}

	_, week := startedAt.ISOWeek()
	run := Run{
		RunID:     runID,
		TeamID:    teamID,
		Level:     key.Level,
		Members:   append([]string(nil), roster...),
		StartedAt: startedAt,
		TimeLimit: timeLimit,
		Week:      week,
		State:     RunActive,
	}
	k.runs[runID] = &runRecord{Run: run}
	k.activeByTeam[teamID] = runID
	return cloneRun(run), nil
}

func (k *KeystoneRunTracker) AddAffix(runID, affix string) error {
	runID = strings.TrimSpace(runID)
	affix = strings.TrimSpace(affix)
	if affix == "" {
		return ErrInvalidAffix
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	rec := k.runs[runID]
	if rec == nil {
		return ErrRunNotFound
	}
	if rec.State != RunActive {
		return ErrRunSettled
	}
	for _, existing := range rec.Affixes {
		if existing == affix {
			return ErrDuplicateAffix
		}
	}
	if len(rec.Affixes) >= k.cfg.MaxAffixes {
		return ErrAffixLimit
	}
	rec.Affixes = append(rec.Affixes, affix)
	return nil
}

func (k *KeystoneRunTracker) RemoveAffix(runID, affix string) error {
	runID = strings.TrimSpace(runID)
	affix = strings.TrimSpace(affix)
	if affix == "" {
		return ErrInvalidAffix
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	rec := k.runs[runID]
	if rec == nil {
		return ErrRunNotFound
	}
	if rec.State != RunActive {
		return ErrRunSettled
	}
	for i, existing := range rec.Affixes {
		if existing == affix {
			rec.Affixes = append(rec.Affixes[:i], rec.Affixes[i+1:]...)
			break
		}
	}
	return nil
}

func (k *KeystoneRunTracker) LeaveRun(runID, memberID string) error {
	runID = strings.TrimSpace(runID)
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return ErrInvalidMember
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	rec := k.runs[runID]
	if rec == nil {
		return ErrRunNotFound
	}
	if rec.State != RunActive {
		return ErrRunSettled
	}
	if !contains(rec.Members, memberID) {
		return ErrNotMember
	}
	if contains(rec.Departed, memberID) {
		return nil
	}
	rec.Departed = append(rec.Departed, memberID)
	return nil
}

func (k *KeystoneRunTracker) CompleteRun(runID string, finishedAt time.Time) (RunResult, error) {
	runID = strings.TrimSpace(runID)

	k.mu.Lock()
	defer k.mu.Unlock()

	rec := k.runs[runID]
	if rec == nil {
		return RunResult{}, ErrRunNotFound
	}
	if rec.State == RunCompleted {
		result := cloneResult(*rec.Result)
		result.AlreadySettled = true
		return result, nil
	}
	if rec.State != RunActive {
		return RunResult{}, ErrRunSettled
	}
	if finishedAt.Before(rec.StartedAt) {
		return RunResult{}, ErrInvalidTime
	}

	levelBefore := rec.Level
	levelAfter := levelBefore
	depleted := false
	timed := finishedAt.Sub(rec.StartedAt) <= rec.TimeLimit
	if timed {
		if levelAfter < k.cfg.MaxLevel {
			levelAfter++
		}
	} else if levelAfter > k.cfg.MinLevel {
		levelAfter--
	} else {
		depleted = true
	}

	key := k.keys[rec.TeamID]
	if key == nil {
		key = &keystoneState{Level: levelBefore}
		k.keys[rec.TeamID] = key
	}
	key.Level = levelAfter
	key.Depleted = depleted

	vaultCredits := make(map[string]int, len(rec.Members))
	limit := k.cfg.VaultSlots
	if limit < 0 {
		limit = 0
	}
	for _, memberID := range rec.Members {
		credit := k.vault[vaultKey{TeamID: rec.TeamID, MemberID: memberID, Week: rec.Week}]
		if credit < limit {
			credit++
			k.vault[vaultKey{TeamID: rec.TeamID, MemberID: memberID, Week: rec.Week}] = credit
			vaultCredits[memberID] = 1
		} else {
			vaultCredits[memberID] = 0
		}
	}

	for _, memberID := range rec.Members {
		if contains(rec.Departed, memberID) {
			continue
		}
		key := bestKey{TeamID: rec.TeamID, MemberID: memberID}
		if rec.Level > k.best[key] {
			k.best[key] = rec.Level
		}
	}

	result := RunResult{
		RunID:        rec.RunID,
		TeamID:       rec.TeamID,
		LevelBefore:  levelBefore,
		LevelAfter:   levelAfter,
		Timed:        timed,
		Depleted:     depleted,
		VaultWeek:    rec.Week,
		VaultCredits: vaultCredits,
	}
	frozen := cloneResult(result)
	rec.Result = &frozen
	rec.State = RunCompleted
	delete(k.activeByTeam, rec.TeamID)
	return result, nil
}

func (k *KeystoneRunTracker) AbandonRun(runID string) error {
	runID = strings.TrimSpace(runID)

	k.mu.Lock()
	defer k.mu.Unlock()

	rec := k.runs[runID]
	if rec == nil {
		return ErrRunNotFound
	}
	if rec.State != RunActive {
		return ErrRunSettled
	}
	rec.State = RunAbandoned
	delete(k.activeByTeam, rec.TeamID)
	return nil
}

func (k *KeystoneRunTracker) TimeRemaining(runID string, at time.Time) time.Duration {
	k.mu.RLock()
	defer k.mu.RUnlock()

	rec := k.runs[strings.TrimSpace(runID)]
	if rec == nil {
		return 0
	}
	remaining := rec.TimeLimit - at.Sub(rec.StartedAt)
	if remaining < 0 {
		return 0
	}
	return remaining
}

func (k *KeystoneRunTracker) MemberBest(teamID, memberID string) int {
	k.mu.RLock()
	defer k.mu.RUnlock()

	return k.best[bestKey{TeamID: strings.TrimSpace(teamID), MemberID: strings.TrimSpace(memberID)}]
}

func (k *KeystoneRunTracker) VaultCredit(teamID, memberID string, week int) int {
	k.mu.RLock()
	defer k.mu.RUnlock()

	return k.vault[vaultKey{TeamID: strings.TrimSpace(teamID), MemberID: strings.TrimSpace(memberID), Week: week}]
}

func (k *KeystoneRunTracker) VoidReason(runID string) string {
	k.mu.RLock()
	defer k.mu.RUnlock()

	if rec := k.runs[strings.TrimSpace(runID)]; rec != nil {
		return rec.VoidReason
	}
	return ""
}

func (k *KeystoneRunTracker) ResetWeek(week int) int {
	k.mu.Lock()
	defer k.mu.Unlock()

	voided := 0
	for _, rec := range k.runs {
		if rec.State != RunActive || rec.Week == week {
			continue
		}
		rec.State = RunVoided
		rec.VoidReason = "voided by weekly reset"
		delete(k.activeByTeam, rec.TeamID)
		voided++
	}
	return voided
}

func (k *KeystoneRunTracker) Snapshot() ([]byte, error) {
	k.mu.RLock()
	defer k.mu.RUnlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Keys:    make(map[string]snapshotKey, len(k.keys)),
		Runs:    make(map[string]snapshotRun, len(k.runs)),
	}
	for teamID, key := range k.keys {
		payload.Keys[teamID] = snapshotKey{Level: key.Level, Depleted: key.Depleted}
	}
	for runID, rec := range k.runs {
		saved := snapshotRun{Run: cloneRun(rec.Run), VoidReason: rec.VoidReason}
		if rec.Result != nil {
			result := cloneResult(*rec.Result)
			saved.Result = &result
		}
		payload.Runs[runID] = saved
	}
	for key, credits := range k.vault {
		payload.Vault = append(payload.Vault, snapshotVault{
			TeamID: key.TeamID, MemberID: key.MemberID, Week: key.Week, Credits: credits,
		})
	}
	for key, level := range k.best {
		payload.Best = append(payload.Best, snapshotBest{
			TeamID: key.TeamID, MemberID: key.MemberID, Level: level,
		})
	}
	sort.Slice(payload.Vault, func(i, j int) bool {
		a, b := payload.Vault[i], payload.Vault[j]
		if a.TeamID != b.TeamID {
			return a.TeamID < b.TeamID
		}
		if a.MemberID != b.MemberID {
			return a.MemberID < b.MemberID
		}
		return a.Week < b.Week
	})
	sort.Slice(payload.Best, func(i, j int) bool {
		a, b := payload.Best[i], payload.Best[j]
		if a.TeamID != b.TeamID {
			return a.TeamID < b.TeamID
		}
		return a.MemberID < b.MemberID
	})

	return json.Marshal(payload)
}

func (k *KeystoneRunTracker) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	keys := make(map[string]*keystoneState, len(payload.Keys))
	for teamID, saved := range payload.Keys {
		if strings.TrimSpace(teamID) == "" || saved.Level < k.cfg.MinLevel || saved.Level > k.cfg.MaxLevel {
			return ErrBadSnapshot
		}
		keys[teamID] = &keystoneState{Level: saved.Level, Depleted: saved.Depleted}
	}

	runs := make(map[string]*runRecord, len(payload.Runs))
	activeByTeam := make(map[string]string)
	for runID, saved := range payload.Runs {
		if strings.TrimSpace(runID) == "" || saved.Run.RunID != runID || !k.validRestoredRun(saved.Run) {
			return ErrBadSnapshot
		}
		if keys[saved.Run.TeamID] == nil {
			return ErrBadSnapshot
		}
		rec := &runRecord{Run: cloneRun(saved.Run), VoidReason: saved.VoidReason}
		switch saved.Run.State {
		case RunActive:
			if saved.Result != nil {
				return ErrBadSnapshot
			}
			if previous, busy := activeByTeam[saved.Run.TeamID]; busy && previous != runID {
				return ErrBadSnapshot
			}
			activeByTeam[saved.Run.TeamID] = runID
		case RunCompleted:
			if saved.Result == nil || saved.Result.RunID != runID || saved.Result.TeamID != saved.Run.TeamID {
				return ErrBadSnapshot
			}
			result := cloneResult(*saved.Result)
			rec.Result = &result
		case RunAbandoned, RunVoided:
			if saved.Result != nil {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}
		runs[runID] = rec
	}

	vault := make(map[vaultKey]int)
	limit := k.cfg.VaultSlots
	if limit < 0 {
		limit = 0
	}
	for _, saved := range payload.Vault {
		if strings.TrimSpace(saved.TeamID) == "" || strings.TrimSpace(saved.MemberID) == "" || saved.Credits < 0 {
			return ErrBadSnapshot
		}
		credits := saved.Credits
		if credits > limit {
			credits = limit
		}
		if credits == 0 {
			continue
		}
		vault[vaultKey{TeamID: saved.TeamID, MemberID: saved.MemberID, Week: saved.Week}] = credits
	}

	best := make(map[bestKey]int)
	for _, saved := range payload.Best {
		if strings.TrimSpace(saved.TeamID) == "" || strings.TrimSpace(saved.MemberID) == "" || saved.Level < 0 {
			return ErrBadSnapshot
		}
		best[bestKey{TeamID: saved.TeamID, MemberID: saved.MemberID}] = saved.Level
	}

	k.mu.Lock()
	k.keys = keys
	k.runs = runs
	k.activeByTeam = activeByTeam
	k.vault = vault
	k.best = best
	k.mu.Unlock()
	return nil
}

type keystoneState struct {
	Level    int
	Depleted bool
}

type runRecord struct {
	Run
	Result     *RunResult
	VoidReason string
}

type vaultKey struct {
	TeamID   string
	MemberID string
	Week     int
}

type bestKey struct {
	TeamID   string
	MemberID string
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version int                    `json:"version"`
	Keys    map[string]snapshotKey `json:"keys"`
	Runs    map[string]snapshotRun `json:"runs"`
	Vault   []snapshotVault        `json:"vault,omitempty"`
	Best    []snapshotBest         `json:"best,omitempty"`
}

type snapshotKey struct {
	Level    int  `json:"level"`
	Depleted bool `json:"depleted"`
}

type snapshotRun struct {
	Run        Run        `json:"run"`
	Result     *RunResult `json:"result,omitempty"`
	VoidReason string     `json:"void_reason,omitempty"`
}

type snapshotVault struct {
	TeamID   string `json:"team_id"`
	MemberID string `json:"member_id"`
	Week     int    `json:"week"`
	Credits  int    `json:"credits"`
}

type snapshotBest struct {
	TeamID   string `json:"team_id"`
	MemberID string `json:"member_id"`
	Level    int    `json:"level"`
}

func (k *KeystoneRunTracker) validRestoredRun(run Run) bool {
	if run.TeamID == "" || run.Level < k.cfg.MinLevel || run.Level > k.cfg.MaxLevel || run.TimeLimit <= 0 {
		return false
	}
	if len(run.Members) == 0 {
		return false
	}
	for _, memberID := range run.Members {
		if strings.TrimSpace(memberID) == "" {
			return false
		}
	}
	return true
}

func cloneRun(run Run) Run {
	run.Affixes = append([]string(nil), run.Affixes...)
	run.Members = append([]string(nil), run.Members...)
	run.Departed = append([]string(nil), run.Departed...)
	return run
}

func cloneResult(result RunResult) RunResult {
	result.VaultCredits = cloneCredits(result.VaultCredits)
	return result
}

func cloneCredits(credits map[string]int) map[string]int {
	if credits == nil {
		return nil
	}
	cloned := make(map[string]int, len(credits))
	for memberID, amount := range credits {
		cloned[memberID] = amount
	}
	return cloned
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
