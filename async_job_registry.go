package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidRequest    = errors.New("invalid job request")
	ErrInvalidTransition = errors.New("invalid job state transition")
	ErrJobNotFound       = errors.New("job not found")
	ErrInvalidProgress   = errors.New("invalid progress update")
	ErrStageLimit        = errors.New("job stage limit exceeded")
	ErrResultTooLarge    = errors.New("job result too large")
	ErrInvalidReason     = errors.New("invalid failure reason")
	ErrInvalidLimits     = errors.New("invalid limits")
	ErrTenantQuota       = errors.New("tenant job quota exceeded")
	ErrGlobalQuota       = errors.New("global job quota exceeded")
	ErrTooManyWaiters    = errors.New("too many waiters")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	StateQueued    = "queued"
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCanceled  = "canceled"
)

// Progress is one progress report of a running job.
type Progress struct {
	Stage   string
	Percent int
}

// Result is the retained payload of a succeeded job.
type Result struct {
	Payload string
}

// JobRequest is one submission.
type JobRequest struct {
	Tenant  string
	Kind    string
	Token   string
	Payload string
}

// Job is one registry entry.
type Job struct {
	ID            string
	Tenant        string
	Kind          string
	State         string
	Progress      Progress
	Result        Result
	Reason        string
	Anomalies     int
	CreatedAt     int64
	RetainUntil   int64
	ResultCleared bool
}

// Filter selects jobs for List.
type Filter struct {
	Tenant string
	State  string
	Limit  int
}

// Limits carries the hard caps of the registry.
type Limits struct {
	MaxGlobalJobs   int
	MaxTenantJobs   int
	MaxStagesPerJob int
	MaxResultBytes  int
	MaxWaiters      int
}

// AsyncJobRegistry tracks long running jobs and their results.
type AsyncJobRegistry struct {
	mu sync.Mutex
	// cond wakes waiters whenever the logical clock, a job state, or the
	// imported registry state changes.
	cond *sync.Cond

	now       int64
	nowSet    bool
	nextSeq   uint64
	limits    Limits
	limitsSet bool
	jobs      map[string]*jobRecord
	order     []string
	tenants   map[string]int
	tokens    map[string]string
	waiters   int
}

type jobRecord struct {
	job    Job
	token  string
	stages map[string]struct{}
}

const (
	snapshotVersion       = 1
	defaultMaxGlobalJobs  = 10000
	defaultMaxTenantJobs  = 1000
	defaultMaxStages      = 32
	defaultMaxResultBytes = 1 << 20
	defaultMaxWaiters     = 64
)

func defaultLimits() Limits {
	return Limits{
		MaxGlobalJobs:   defaultMaxGlobalJobs,
		MaxTenantJobs:   defaultMaxTenantJobs,
		MaxStagesPerJob: defaultMaxStages,
		MaxResultBytes:  defaultMaxResultBytes,
		MaxWaiters:      defaultMaxWaiters,
	}
}

func validLimits(l Limits) bool {
	return l.MaxGlobalJobs > 0 &&
		l.MaxTenantJobs > 0 &&
		l.MaxStagesPerJob > 0 &&
		l.MaxResultBytes > 0 &&
		l.MaxWaiters > 0
}

func terminalState(state string) bool {
	return state == StateSucceeded || state == StateFailed || state == StateCanceled
}

func validState(state string) bool {
	switch state {
	case StateQueued, StateRunning, StateSucceeded, StateFailed, StateCanceled:
		return true
	default:
		return false
	}
}

// NewAsyncJobRegistry returns an empty registry.
func NewAsyncJobRegistry() *AsyncJobRegistry {
	r := &AsyncJobRegistry{
		limits:  defaultLimits(),
		jobs:    make(map[string]*jobRecord),
		tenants: make(map[string]int),
		tokens:  make(map[string]string),
	}
	r.cond = sync.NewCond(&r.mu)
	return r
}

// SetNow fixes the logical clock used by retention and waits.
func (r *AsyncJobRegistry) SetNow(at int64) {
	r.mu.Lock()
	r.now = at
	r.nowSet = true
	r.cond.Broadcast()
	r.mu.Unlock()
}

// Submit registers one job, reusing the first job of the same token.
func (r *AsyncJobRegistry) Submit(req JobRequest) (Job, error) {
	tenant := strings.TrimSpace(req.Tenant)
	kind := strings.TrimSpace(req.Kind)
	if tenant == "" || kind == "" {
		return Job{}, ErrInvalidRequest
	}
	token := strings.TrimSpace(req.Token)

	r.mu.Lock()
	defer r.mu.Unlock()

	if token != "" {
		if id, ok := r.tokens[token]; ok {
			if rec, exists := r.jobs[id]; exists {
				return rec.job, nil
			}
		}
	}

	if r.tenants[tenant] >= r.limits.MaxTenantJobs {
		return Job{}, ErrTenantQuota
	}
	if len(r.jobs) >= r.limits.MaxGlobalJobs {
		return Job{}, ErrGlobalQuota
	}

	var id string
	for {
		r.nextSeq++
		id = fmt.Sprintf("job-%d", r.nextSeq)
		if _, exists := r.jobs[id]; !exists {
			break
		}
	}

	job := Job{
		ID:        id,
		Tenant:    tenant,
		Kind:      kind,
		State:     StateQueued,
		CreatedAt: r.now,
	}
	rec := &jobRecord{
		job:    job,
		token:  token,
		stages: make(map[string]struct{}),
	}
	r.jobs[id] = rec
	r.order = append(r.order, id)
	r.tenants[tenant]++
	if token != "" {
		r.tokens[token] = id
	}
	return job, nil
}

// Start moves a queued job to running.
func (r *AsyncJobRegistry) Start(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if rec.job.State != StateQueued {
		return ErrInvalidTransition
	}
	rec.job.State = StateRunning
	r.cond.Broadcast()
	return nil
}

// Progress records one forward progress report.
func (r *AsyncJobRegistry) Progress(id string, p Progress) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if rec.job.State != StateRunning {
		return ErrInvalidTransition
	}

	stage := strings.TrimSpace(p.Stage)
	if stage == "" || p.Percent < 0 || p.Percent > 100 {
		return ErrInvalidProgress
	}

	if p.Percent < rec.job.Progress.Percent {
		rec.job.Anomalies++
		return nil
	}

	if _, exists := rec.stages[stage]; !exists {
		if len(rec.stages) >= r.limits.MaxStagesPerJob {
			return ErrStageLimit
		}
		rec.stages[stage] = struct{}{}
	}
	rec.job.Progress = Progress{Stage: stage, Percent: p.Percent}
	r.cond.Broadcast()
	return nil
}

// Succeed moves a running job to succeeded with its result.
func (r *AsyncJobRegistry) Succeed(id string, result Result) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if rec.job.State != StateRunning {
		return ErrInvalidTransition
	}
	if len(result.Payload) > r.limits.MaxResultBytes {
		return ErrResultTooLarge
	}

	rec.job.Result = result
	rec.job.ResultCleared = false
	rec.job.State = StateSucceeded
	r.cond.Broadcast()
	return nil
}

// Fail moves a running job to failed with a reason.
func (r *AsyncJobRegistry) Fail(id, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if rec.job.State != StateRunning {
		return ErrInvalidTransition
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrInvalidReason
	}
	rec.job.Reason = reason
	rec.job.State = StateFailed
	r.cond.Broadcast()
	return nil
}

// Cancel moves a non terminal job to canceled.
func (r *AsyncJobRegistry) Cancel(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if terminalState(rec.job.State) {
		return ErrInvalidTransition
	}
	rec.job.State = StateCanceled
	r.cond.Broadcast()
	return nil
}

// Get returns one job snapshot.
func (r *AsyncJobRegistry) Get(id string) (Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return Job{}, ErrJobNotFound
	}
	return rec.job, nil
}

// Wait returns the current job snapshot without a timeout error.
func (r *AsyncJobRegistry) Wait(id string, at int64) (Job, error) {
	r.mu.Lock()

	rec, ok := r.jobs[id]
	if !ok {
		r.mu.Unlock()
		return Job{}, ErrJobNotFound
	}
	if terminalState(rec.job.State) || r.now >= at {
		r.mu.Unlock()
		return rec.job, nil
	}
	if r.waiters >= r.limits.MaxWaiters {
		r.mu.Unlock()
		return Job{}, ErrTooManyWaiters
	}

	r.waiters++
	defer func() {
		r.waiters--
		r.cond.Broadcast()
		r.mu.Unlock()
	}()

	for {
		rec, ok = r.jobs[id]
		if !ok {
			return Job{}, ErrJobNotFound
		}
		if terminalState(rec.job.State) || r.now >= at {
			return rec.job, nil
		}
		r.cond.Wait()
	}
}

// List returns matching jobs in submission order.
func (r *AsyncJobRegistry) List(filter Filter) ([]Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tenant := strings.TrimSpace(filter.Tenant)
	state := strings.TrimSpace(filter.State)
	limit := filter.Limit
	out := make([]Job, 0)
	for _, id := range r.order {
		rec, ok := r.jobs[id]
		if !ok {
			continue
		}
		if tenant != "" && rec.job.Tenant != tenant {
			continue
		}
		if state != "" && rec.job.State != state {
			continue
		}
		out = append(out, rec.job)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Retain sets the retention deadline of a terminal job.
func (r *AsyncJobRegistry) Retain(id string, until int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.jobs[id]
	if !ok {
		return ErrJobNotFound
	}
	if !terminalState(rec.job.State) {
		return ErrInvalidTransition
	}
	rec.job.RetainUntil = until
	return nil
}

// Reap clears results whose retention deadline has passed.
func (r *AsyncJobRegistry) Reap(now int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	reaped := 0
	for _, id := range r.order {
		rec, ok := r.jobs[id]
		if !ok {
			continue
		}
		if rec.job.ResultCleared || rec.job.State != StateSucceeded || rec.job.RetainUntil <= 0 {
			continue
		}
		if now >= rec.job.RetainUntil {
			rec.job.Result = Result{}
			rec.job.ResultCleared = true
			reaped++
		}
	}
	return reaped
}

// SetLimits replaces the registry caps.
func (r *AsyncJobRegistry) SetLimits(l Limits) error {
	if !validLimits(l) {
		return ErrInvalidLimits
	}
	r.mu.Lock()
	r.limits = l
	r.limitsSet = true
	r.cond.Broadcast()
	r.mu.Unlock()
	return nil
}

// ExportState serialises jobs, progress and retention deadlines.
func (r *AsyncJobRegistry) ExportState() ([]byte, error) {
	r.mu.Lock()
	snapshot := stateSnapshot{
		Version: snapshotVersion,
		Now:     r.now,
		NextSeq: r.nextSeq,
		Limits:  r.limits,
		Jobs:    make([]stateJob, 0, len(r.order)),
	}
	for _, id := range r.order {
		rec, ok := r.jobs[id]
		if !ok {
			continue
		}
		stages := make([]string, 0, len(rec.stages))
		for stage := range rec.stages {
			stages = append(stages, stage)
		}
		sort.Strings(stages)
		snapshot.Jobs = append(snapshot.Jobs, stateJob{
			Job:    rec.job,
			Stages: stages,
			Token:  rec.token,
		})
	}
	r.mu.Unlock()

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ImportState replaces jobs, progress and retention deadlines.
func (r *AsyncJobRegistry) ImportState(data []byte) error {
	var snapshot stateSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || !validLimits(snapshot.Limits) {
		return ErrBadSnapshot
	}

	jobs := make(map[string]*jobRecord, len(snapshot.Jobs))
	order := make([]string, 0, len(snapshot.Jobs))
	tenants := make(map[string]int)
	tokens := make(map[string]string)
	var maxIDSeq uint64

	for _, stored := range snapshot.Jobs {
		job := stored.Job
		if job.ID == "" || !validState(job.State) || job.Anomalies < 0 {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(job.Tenant) == "" || job.Tenant != strings.TrimSpace(job.Tenant) ||
			strings.TrimSpace(job.Kind) == "" || job.Kind != strings.TrimSpace(job.Kind) {
			return ErrBadSnapshot
		}
		if job.Progress.Percent < 0 || job.Progress.Percent > 100 {
			return ErrBadSnapshot
		}
		if job.Progress.Stage != strings.TrimSpace(job.Progress.Stage) {
			return ErrBadSnapshot
		}
		if job.Progress.Stage == "" && job.Progress.Percent != 0 {
			return ErrBadSnapshot
		}
		if _, exists := jobs[job.ID]; exists {
			return ErrBadSnapshot
		}

		stages := make(map[string]struct{}, len(stored.Stages))
		for _, stage := range stored.Stages {
			if stage == "" || stage != strings.TrimSpace(stage) {
				return ErrBadSnapshot
			}
			if _, exists := stages[stage]; exists {
				return ErrBadSnapshot
			}
			stages[stage] = struct{}{}
		}
		if job.Progress.Stage != "" {
			if _, exists := stages[job.Progress.Stage]; !exists {
				return ErrBadSnapshot
			}
		}

		token := strings.TrimSpace(stored.Token)
		if token != stored.Token {
			return ErrBadSnapshot
		}
		if token != "" {
			if _, exists := tokens[token]; exists {
				return ErrBadSnapshot
			}
			tokens[token] = job.ID
		}

		jobs[job.ID] = &jobRecord{
			job:    job,
			token:  token,
			stages: stages,
		}
		order = append(order, job.ID)
		tenants[job.Tenant]++

		var idSeq uint64
		if _, err := fmt.Sscanf(job.ID, "job-%d", &idSeq); err == nil && idSeq > maxIDSeq {
			maxIDSeq = idSeq
		}
	}

	nextSeq := snapshot.NextSeq
	if nextSeq < maxIDSeq {
		nextSeq = maxIDSeq
	}

	r.mu.Lock()
	if !r.nowSet {
		r.now = snapshot.Now
	}
	r.nextSeq = nextSeq
	if !r.limitsSet {
		r.limits = snapshot.Limits
	}
	r.jobs = jobs
	r.order = order
	r.tenants = tenants
	r.tokens = tokens
	r.cond.Broadcast()
	r.mu.Unlock()
	return nil
}

type stateSnapshot struct {
	Version int        `json:"version"`
	Now     int64      `json:"now"`
	NextSeq uint64     `json:"next_seq"`
	Limits  Limits     `json:"limits"`
	Jobs    []stateJob `json:"jobs"`
}

type stateJob struct {
	Job    Job      `json:"job"`
	Stages []string `json:"stages"`
	Token  string   `json:"token,omitempty"`
}
