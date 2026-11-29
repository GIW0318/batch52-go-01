package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
}

// NewAsyncJobRegistry returns an empty registry.
func NewAsyncJobRegistry() *AsyncJobRegistry {
	return &AsyncJobRegistry{}
}

// SetNow fixes the logical clock used by retention and waits.
func (r *AsyncJobRegistry) SetNow(at int64) {
}

// Submit registers one job, reusing the first job of the same token.
func (r *AsyncJobRegistry) Submit(req JobRequest) (Job, error) {
	return Job{}, errNotImplemented
}

// Start moves a queued job to running.
func (r *AsyncJobRegistry) Start(id string) error {
	return errNotImplemented
}

// Progress records one forward progress report.
func (r *AsyncJobRegistry) Progress(id string, p Progress) error {
	return errNotImplemented
}

// Succeed moves a running job to succeeded with its result.
func (r *AsyncJobRegistry) Succeed(id string, result Result) error {
	return errNotImplemented
}

// Fail moves a running job to failed with a reason.
func (r *AsyncJobRegistry) Fail(id, reason string) error {
	return errNotImplemented
}

// Cancel moves a non terminal job to canceled.
func (r *AsyncJobRegistry) Cancel(id string) error {
	return errNotImplemented
}

// Get returns one job snapshot.
func (r *AsyncJobRegistry) Get(id string) (Job, error) {
	return Job{}, errNotImplemented
}

// Wait returns the current job snapshot without a timeout error.
func (r *AsyncJobRegistry) Wait(id string, at int64) (Job, error) {
	return Job{}, errNotImplemented
}

// List returns matching jobs in submission order.
func (r *AsyncJobRegistry) List(filter Filter) ([]Job, error) {
	return nil, errNotImplemented
}

// Retain sets the retention deadline of a terminal job.
func (r *AsyncJobRegistry) Retain(id string, until int64) error {
	return errNotImplemented
}

// Reap clears results whose retention deadline has passed.
func (r *AsyncJobRegistry) Reap(now int64) int {
	return 0
}

// SetLimits replaces the registry caps.
func (r *AsyncJobRegistry) SetLimits(l Limits) error {
	return errNotImplemented
}

// ExportState serialises jobs, progress and retention deadlines.
func (r *AsyncJobRegistry) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces jobs, progress and retention deadlines.
func (r *AsyncJobRegistry) ImportState(data []byte) error {
	return errNotImplemented
}
