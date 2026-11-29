package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch52-go-app-server2-03"
)

func jobRegistryFixture(t *testing.T) *impl.AsyncJobRegistry {
	t.Helper()
	r := impl.NewAsyncJobRegistry()
	r.SetNow(100)
	if err := r.SetLimits(impl.Limits{
		MaxGlobalJobs:   100,
		MaxTenantJobs:   10,
		MaxStagesPerJob: 4,
		MaxResultBytes:  64,
		MaxWaiters:      8,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	return r
}

func submitJob(t *testing.T, r *impl.AsyncJobRegistry, tenant, kind, token string) impl.Job {
	t.Helper()
	job, err := r.Submit(impl.JobRequest{Tenant: tenant, Kind: kind, Token: token})
	if err != nil {
		t.Fatalf("Submit(%s/%s) failed: %v", tenant, kind, err)
	}
	if job.ID == "" {
		t.Fatalf("Submit returned an empty job ID")
	}
	return job
}

func TestSubmitRejectsBlankRequest(t *testing.T) {
	r := impl.NewAsyncJobRegistry()

	if _, err := r.Submit(impl.JobRequest{Tenant: " ", Kind: "build"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Submit(impl.JobRequest{Tenant: "t1", Kind: ""}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank kind error = %v, want ErrInvalidRequest", err)
	}
}

func TestSubmitIsIdempotentByToken(t *testing.T) {
	r := jobRegistryFixture(t)

	first := submitJob(t, r, "t1", "build", "tok-1")
	second := submitJob(t, r, "t1", "build", "tok-1")
	if first.ID != second.ID {
		t.Fatalf("duplicate token returned %q then %q, want the same job", first.ID, second.ID)
	}
	jobs, err := r.List(impl.Filter{Tenant: "t1"})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs after duplicate submit = %d, want 1", len(jobs))
	}
}

func TestSubmitEnforcesTenantQuota(t *testing.T) {
	r := jobRegistryFixture(t)
	if err := r.SetLimits(impl.Limits{
		MaxGlobalJobs:   100,
		MaxTenantJobs:   2,
		MaxStagesPerJob: 4,
		MaxResultBytes:  64,
		MaxWaiters:      8,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}

	submitJob(t, r, "t1", "build", "a")
	submitJob(t, r, "t1", "build", "b")
	if _, err := r.Submit(impl.JobRequest{Tenant: "t1", Kind: "build", Token: "c"}); !errors.Is(err, impl.ErrTenantQuota) {
		t.Fatalf("tenant quota error = %v, want ErrTenantQuota", err)
	}
	submitJob(t, r, "t2", "build", "d")
}

func TestSubmitEnforcesGlobalQuota(t *testing.T) {
	r := jobRegistryFixture(t)
	if err := r.SetLimits(impl.Limits{
		MaxGlobalJobs:   1,
		MaxTenantJobs:   10,
		MaxStagesPerJob: 4,
		MaxResultBytes:  64,
		MaxWaiters:      8,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}

	submitJob(t, r, "t1", "build", "a")
	if _, err := r.Submit(impl.JobRequest{Tenant: "t2", Kind: "build", Token: "b"}); !errors.Is(err, impl.ErrGlobalQuota) {
		t.Fatalf("global quota error = %v, want ErrGlobalQuota", err)
	}
}

func TestStartRequiresQueuedJob(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")

	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	current, err := r.Get(job.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if current.State != impl.StateRunning {
		t.Fatalf("state after Start = %q, want %q", current.State, impl.StateRunning)
	}
	if err := r.Start(job.ID); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("second Start error = %v, want ErrInvalidTransition", err)
	}
	if err := r.Start("job-missing"); !errors.Is(err, impl.ErrJobNotFound) {
		t.Fatalf("unknown Start error = %v, want ErrJobNotFound", err)
	}
}

func TestProgressRequiresRunningJobAndValidValues(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")

	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 10}); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("progress on queued job error = %v, want ErrInvalidTransition", err)
	}
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 101}); !errors.Is(err, impl.ErrInvalidProgress) {
		t.Fatalf("percent 101 error = %v, want ErrInvalidProgress", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: " ", Percent: 10}); !errors.Is(err, impl.ErrInvalidProgress) {
		t.Fatalf("blank stage error = %v, want ErrInvalidProgress", err)
	}
}

func TestProgressEnforcesStageLimit(t *testing.T) {
	r := jobRegistryFixture(t)
	if err := r.SetLimits(impl.Limits{
		MaxGlobalJobs:   100,
		MaxTenantJobs:   10,
		MaxStagesPerJob: 2,
		MaxResultBytes:  64,
		MaxWaiters:      8,
	}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	job := submitJob(t, r, "t1", "build", "tok")
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 10}); err != nil {
		t.Fatalf("first stage failed: %v", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "write", Percent: 20}); err != nil {
		t.Fatalf("second stage failed: %v", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "verify", Percent: 30}); !errors.Is(err, impl.ErrStageLimit) {
		t.Fatalf("third stage error = %v, want ErrStageLimit", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 40}); err != nil {
		t.Fatalf("repeated stage failed: %v", err)
	}
	current, err := r.Get(job.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if current.Progress.Stage != "fetch" || current.Progress.Percent != 40 {
		t.Fatalf("progress = %+v, want fetch at 40", current.Progress)
	}
}

func TestSucceedValidatesStateAndResultSize(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")

	if err := r.Succeed(job.ID, impl.Result{Payload: "ok"}); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("succeed queued job error = %v, want ErrInvalidTransition", err)
	}
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Succeed(job.ID, impl.Result{Payload: strings.Repeat("x", 65)}); !errors.Is(err, impl.ErrResultTooLarge) {
		t.Fatalf("oversized result error = %v, want ErrResultTooLarge", err)
	}
	current, err := r.Get(job.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if current.State != impl.StateRunning {
		t.Fatalf("state after rejected result = %q, want running", current.State)
	}
	if err := r.Succeed(job.ID, impl.Result{Payload: "ok"}); err != nil {
		t.Fatalf("Succeed failed: %v", err)
	}
	current, err = r.Get(job.ID)
	if err != nil {
		t.Fatalf("Get after success failed: %v", err)
	}
	if current.State != impl.StateSucceeded || current.Result.Payload != "ok" {
		t.Fatalf("job after success = %+v, want succeeded with payload ok", current)
	}
}

func TestFailRequiresRunningJobAndReason(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")

	if err := r.Fail(job.ID, "boom"); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("fail queued job error = %v, want ErrInvalidTransition", err)
	}
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Fail(job.ID, "  "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("blank reason error = %v, want ErrInvalidReason", err)
	}
	if err := r.Fail(job.ID, "boom"); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	current, err := r.Get(job.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if current.State != impl.StateFailed || current.Reason != "boom" {
		t.Fatalf("job after failure = %+v, want failed with reason boom", current)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "late", Percent: 50}); !errors.Is(err, impl.ErrInvalidTransition) {
		t.Fatalf("progress after failure error = %v, want ErrInvalidTransition", err)
	}
}

func TestCancelMovesQueuedAndRunningJobs(t *testing.T) {
	r := jobRegistryFixture(t)
	queued := submitJob(t, r, "t1", "build", "a")
	running := submitJob(t, r, "t1", "build", "b")
	if err := r.Start(running.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if err := r.Cancel(queued.ID); err != nil {
		t.Fatalf("Cancel queued failed: %v", err)
	}
	if err := r.Cancel(running.ID); err != nil {
		t.Fatalf("Cancel running failed: %v", err)
	}
	for _, id := range []string{queued.ID, running.ID} {
		current, err := r.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) failed: %v", id, err)
		}
		if current.State != impl.StateCanceled {
			t.Fatalf("state of %s = %q, want canceled", id, current.State)
		}
	}
}

func TestGetRejectsUnknownJob(t *testing.T) {
	r := jobRegistryFixture(t)

	if _, err := r.Get("job-missing"); !errors.Is(err, impl.ErrJobNotFound) {
		t.Fatalf("unknown job error = %v, want ErrJobNotFound", err)
	}
}

func TestWaitReturnsCurrentSnapshotWithoutTimeoutError(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 40}); err != nil {
		t.Fatalf("Progress failed: %v", err)
	}

	current, err := r.Wait(job.ID, 0)
	if err != nil {
		t.Fatalf("Wait returned an error for an in-flight job: %v", err)
	}
	if current.State != impl.StateRunning || current.Progress.Percent != 40 {
		t.Fatalf("waited job = %+v, want running at 40", current)
	}
	if _, err := r.Wait("job-missing", 0); !errors.Is(err, impl.ErrJobNotFound) {
		t.Fatalf("unknown wait error = %v, want ErrJobNotFound", err)
	}
}

func TestListFiltersAndKeepsSubmissionOrder(t *testing.T) {
	r := jobRegistryFixture(t)
	first := submitJob(t, r, "t1", "build", "a")
	second := submitJob(t, r, "t1", "deploy", "b")
	third := submitJob(t, r, "t2", "build", "c")
	if err := r.Start(second.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	jobs, err := r.List(impl.Filter{Tenant: "t1"})
	if err != nil {
		t.Fatalf("List(tenant) failed: %v", err)
	}
	if len(jobs) != 2 || jobs[0].ID != first.ID || jobs[1].ID != second.ID {
		t.Fatalf("tenant list = %+v, want [%s %s]", jobs, first.ID, second.ID)
	}
	running, err := r.List(impl.Filter{State: impl.StateRunning})
	if err != nil {
		t.Fatalf("List(state) failed: %v", err)
	}
	if len(running) != 1 || running[0].ID != second.ID {
		t.Fatalf("running list = %+v, want only %s", running, second.ID)
	}
	limited, err := r.List(impl.Filter{Limit: 1})
	if err != nil {
		t.Fatalf("List(limit) failed: %v", err)
	}
	if len(limited) != 1 || limited[0].ID != first.ID {
		t.Fatalf("limited list = %+v, want only %s", limited, first.ID)
	}
	if third.ID == "" {
		t.Fatalf("third job ID must not be empty")
	}
}

func TestStateRoundTripKeepsJobsAndRetention(t *testing.T) {
	r := jobRegistryFixture(t)
	succeeded := submitJob(t, r, "t1", "build", "a")
	running := submitJob(t, r, "t2", "build", "b")
	if err := r.Start(succeeded.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Succeed(succeeded.ID, impl.Result{Payload: "result-a"}); err != nil {
		t.Fatalf("Succeed failed: %v", err)
	}
	if err := r.Retain(succeeded.ID, 500); err != nil {
		t.Fatalf("Retain failed: %v", err)
	}
	if err := r.Start(running.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Progress(running.ID, impl.Progress{Stage: "fetch", Percent: 55}); err != nil {
		t.Fatalf("Progress failed: %v", err)
	}

	data, err := r.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	restored := impl.NewAsyncJobRegistry()
	restored.SetNow(100)
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	gotSucceeded, err := restored.Get(succeeded.ID)
	if err != nil {
		t.Fatalf("Get succeeded after restore failed: %v", err)
	}
	if gotSucceeded.State != impl.StateSucceeded || gotSucceeded.Result.Payload != "result-a" || gotSucceeded.RetainUntil != 500 {
		t.Fatalf("restored succeeded job = %+v, want succeeded result-a retained until 500", gotSucceeded)
	}
	gotRunning, err := restored.Get(running.ID)
	if err != nil {
		t.Fatalf("Get running after restore failed: %v", err)
	}
	if gotRunning.State != impl.StateRunning || gotRunning.Progress.Stage != "fetch" || gotRunning.Progress.Percent != 55 {
		t.Fatalf("restored running job = %+v, want running at fetch 55", gotRunning)
	}

	if err := restored.ImportState([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	gotSucceeded, err = restored.Get(succeeded.ID)
	if err != nil {
		t.Fatalf("Get after rejected snapshot failed: %v", err)
	}
	if gotSucceeded.State != impl.StateSucceeded {
		t.Fatalf("state after rejected snapshot = %q, want succeeded", gotSucceeded.State)
	}
}

func TestConcurrentReadersSeeRunningJob(t *testing.T) {
	r := jobRegistryFixture(t)
	job := submitJob(t, r, "t1", "build", "tok")
	if err := r.Start(job.ID); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: 10}); err != nil {
		t.Fatalf("Progress failed: %v", err)
	}

	const readers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, readers+1)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 20; n++ {
				current, err := r.Get(job.ID)
				if err != nil {
					errCh <- err
					return
				}
				if current.State != impl.StateRunning {
					errCh <- errors.New("reader saw a non-running job")
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for percent := 20; percent <= 90; percent += 10 {
			if err := r.Progress(job.ID, impl.Progress{Stage: "fetch", Percent: percent}); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent access failed: %v", err)
	}
	current, err := r.Get(job.ID)
	if err != nil {
		t.Fatalf("final Get failed: %v", err)
	}
	if current.State != impl.StateRunning || current.Progress.Percent < 20 {
		t.Fatalf("final job = %+v, want running with progress at least 20", current)
	}
}
