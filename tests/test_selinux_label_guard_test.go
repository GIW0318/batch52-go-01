package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys2-01"
)

var (
	ctxHTTP = impl.Context{User: "system_u", Role: "object_r", Type: "httpd_sys_content_t", Level: "s0"}
	ctxData = impl.Context{User: "system_u", Role: "object_r", Type: "var_t", Level: "s0"}
	ctxLog  = impl.Context{User: "system_u", Role: "object_r", Type: "var_log_t", Level: "s0"}
	ctxCfg  = impl.Context{User: "system_u", Role: "object_r", Type: "etc_t", Level: "s0"}
	ctxWeb  = impl.Context{User: "system_u", Role: "object_r", Type: "httpd_sys_rw_content_t", Level: "s0"}
)

func newGuard() *impl.SelinuxLabelGuard {
	return impl.NewSelinuxLabelGuard(impl.GuardOptions{MaxPlanEntries: 4, MaxRelabelWorkers: 4})
}

func loadSimplePolicy(t *testing.T, g *impl.SelinuxLabelGuard) int64 {
	t.Helper()
	gen, err := g.LoadPolicy([]impl.PathRule{
		{ID: "srv", Prefix: "/srv", Context: ctxData, Priority: 10},
		{ID: "srv-web", Prefix: "/srv/web", Context: ctxHTTP, Priority: 10},
		{ID: "var-log", Prefix: "/var/log", Context: ctxLog, Priority: 10},
		{ID: "etc", Prefix: "/etc", Context: ctxCfg, Priority: 10},
	}, nil)
	if err != nil {
		t.Fatalf("LoadPolicy failed: %v", err)
	}
	return gen
}

type recordingLabeler struct {
	mu     sync.Mutex
	failOn string
	calls  []string
}

func (r *recordingLabeler) Relabel(path string, to impl.Context) error {
	r.mu.Lock()
	r.calls = append(r.calls, "relabel:"+path)
	r.mu.Unlock()
	if path == r.failOn {
		return errors.New("label store unavailable")
	}
	return nil
}

func (r *recordingLabeler) Restore(path string, from impl.Context) error {
	r.mu.Lock()
	r.calls = append(r.calls, "restore:"+path)
	r.mu.Unlock()
	return nil
}

func (r *recordingLabeler) record() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.calls))
	copy(out, r.calls)
	return out
}

func countPrefix(calls []string, prefix string) int {
	n := 0
	for _, c := range calls {
		if len(c) >= len(prefix) && c[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

func TestLoadPolicyRejectsDuplicateRuleID(t *testing.T) {
	g := newGuard()

	_, err := g.LoadPolicy([]impl.PathRule{
		{ID: "dup", Prefix: "/srv", Context: ctxData, Priority: 1},
		{ID: "dup", Prefix: "/var", Context: ctxLog, Priority: 2},
	}, nil)
	if !errors.Is(err, impl.ErrDuplicateRule) {
		t.Fatalf("duplicate rule id error = %v, want ErrDuplicateRule", err)
	}
	if g.RuleCount() != 0 {
		t.Fatalf("RuleCount after rejected load = %d, want 0", g.RuleCount())
	}
}

func TestLoadPolicyRejectsMalformedPattern(t *testing.T) {
	g := newGuard()

	_, err := g.LoadPolicy([]impl.PathRule{
		{ID: "bad", Prefix: "/srv", Pattern: "([", Context: ctxData, Priority: 1},
	}, nil)
	if !errors.Is(err, impl.ErrBadPattern) {
		t.Fatalf("malformed pattern error = %v, want ErrBadPattern", err)
	}
	if g.Generation() != 0 {
		t.Fatalf("Generation after rejected load = %d, want 0", g.Generation())
	}
}

func TestLoadPolicyAdvancesGeneration(t *testing.T) {
	g := newGuard()

	first := loadSimplePolicy(t, g)
	second, err := g.LoadPolicy([]impl.PathRule{
		{ID: "opt", Prefix: "/opt", Context: ctxCfg, Priority: 5},
		{ID: "home", Prefix: "/home", Context: ctxData, Priority: 5},
	}, nil)
	if err != nil {
		t.Fatalf("second LoadPolicy failed: %v", err)
	}
	if first != 1 {
		t.Fatalf("first generation = %d, want 1", first)
	}
	if second != first+1 {
		t.Fatalf("second generation = %d, want %d", second, first+1)
	}
	if got := g.RuleCount(); got != 2 {
		t.Fatalf("RuleCount = %d, want 2", got)
	}
}

func TestResolvePrefersLongestPrefix(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)

	got, hit, err := g.Resolve("/srv/web/index.html")
	if err != nil {
		t.Fatalf("Resolve under /srv/web failed: %v", err)
	}
	if !hit.Matched || hit.RuleID != "srv-web" {
		t.Fatalf("hit = %+v, want rule srv-web", hit)
	}
	if got != ctxHTTP {
		t.Fatalf("context = %+v, want %+v", got, ctxHTTP)
	}

	other, hit, err := g.Resolve("/srv/db/data.bin")
	if err != nil {
		t.Fatalf("Resolve under /srv failed: %v", err)
	}
	if hit.RuleID != "srv" || other != ctxData {
		t.Fatalf("hit = %+v context = %+v, want rule srv with %+v", hit, other, ctxData)
	}
}

func TestResolveBreaksTiesDeterministically(t *testing.T) {
	g := newGuard()
	if _, err := g.LoadPolicy([]impl.PathRule{
		{ID: "low", Prefix: "/srv", Context: ctxData, Priority: 10},
		{ID: "high", Prefix: "/srv", Context: ctxLog, Priority: 20},
		{ID: "plain", Prefix: "/srv", Context: ctxCfg, Priority: 20},
		{ID: "regex", Prefix: "/srv", Pattern: `^/srv/.*\.conf$`, Context: ctxHTTP, Priority: 20},
	}, nil); err != nil {
		t.Fatalf("LoadPolicy failed: %v", err)
	}

	conf, hit, err := g.Resolve("/srv/nginx.conf")
	if err != nil {
		t.Fatalf("Resolve conf failed: %v", err)
	}
	if hit.RuleID != "regex" || conf != ctxHTTP {
		t.Fatalf("conf hit = %+v context = %+v, want regex with %+v", hit, conf, ctxHTTP)
	}

	plain, hit, err := g.Resolve("/srv/data.bin")
	if err != nil {
		t.Fatalf("Resolve data failed: %v", err)
	}
	if hit.RuleID != "high" || plain != ctxLog {
		t.Fatalf("data hit = %+v context = %+v, want high with %+v", hit, plain, ctxLog)
	}
}

func TestResolveReportsUnmatchedPath(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)

	got, hit, err := g.Resolve("/tmp/scratch")
	if err != nil {
		t.Fatalf("Resolve unmatched path returned error: %v", err)
	}
	if hit.Matched {
		t.Fatalf("hit = %+v, want Matched false", hit)
	}
	if got != (impl.Context{}) {
		t.Fatalf("context = %+v, want zero context", got)
	}
}

func TestResolveRejectsUncleanPaths(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)

	for _, path := range []string{"srv/web", "/srv/../etc/passwd", "/srv//web"} {
		if _, _, err := g.Resolve(path); !errors.Is(err, impl.ErrInvalidPath) {
			t.Fatalf("Resolve(%q) error = %v, want ErrInvalidPath", path, err)
		}
	}
}

func TestPlanSeparatesChangedFromSkipped(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/srv/web/logo.png", Inode: 11, Mount: "/srv", Context: ctxHTTP},
		{Path: "/tmp/scratch", Inode: 12, Mount: "/tmp", Context: ctxData},
		{Path: "/var/log/sys.log", Inode: 13, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}

	plan, err := g.Plan()
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Items) != 1 || plan.Items[0].Path != "/var/log/sys.log" {
		t.Fatalf("plan items = %+v, want only /var/log/sys.log", plan.Items)
	}
	if plan.Items[0].From != ctxData || plan.Items[0].To != ctxLog || plan.Items[0].RuleID != "var-log" {
		t.Fatalf("plan item = %+v, want var_t -> var_log_t via var-log", plan.Items[0])
	}
	reasons := map[string]string{}
	for _, skip := range plan.Skips {
		reasons[skip.Path] = skip.Reason
	}
	if reasons["/srv/web/logo.png"] != impl.SkipUnchanged {
		t.Fatalf("skip reason = %q, want %q", reasons["/srv/web/logo.png"], impl.SkipUnchanged)
	}
	if reasons["/tmp/scratch"] != impl.SkipNoRule {
		t.Fatalf("skip reason = %q, want %q", reasons["/tmp/scratch"], impl.SkipNoRule)
	}
}

func TestPlanRejectsOversizedBatch(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 21, Mount: "/var", Context: ctxData},
		{Path: "/var/log/b", Inode: 22, Mount: "/var", Context: ctxData},
		{Path: "/var/log/c", Inode: 23, Mount: "/var", Context: ctxData},
		{Path: "/var/log/d", Inode: 24, Mount: "/var", Context: ctxData},
		{Path: "/var/log/e", Inode: 25, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}

	_, err := g.Plan()
	if !errors.Is(err, impl.ErrPlanTooLarge) {
		t.Fatalf("oversized Plan error = %v, want ErrPlanTooLarge", err)
	}

	small := impl.NewSelinuxLabelGuard(impl.GuardOptions{MaxPlanEntries: 8, MaxRelabelWorkers: 4})
	loadSimplePolicy(t, small)
	if err := small.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 21, Mount: "/var", Context: ctxData},
		{Path: "/var/log/b", Inode: 22, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track on wider guard failed: %v", err)
	}
	plan, err := small.Plan()
	if err != nil {
		t.Fatalf("Plan under wider limit failed: %v", err)
	}
	if len(plan.Items) != 2 {
		t.Fatalf("plan items = %d, want 2", len(plan.Items))
	}
}

func TestApplyRollsBackOnFailure(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 31, Mount: "/var", Context: ctxData},
		{Path: "/var/log/b", Inode: 32, Mount: "/var", Context: ctxData},
		{Path: "/var/log/c", Inode: 33, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}
	plan, err := g.Plan()
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Items) != 3 {
		t.Fatalf("plan items = %d, want 3", len(plan.Items))
	}

	l := &recordingLabeler{failOn: "/var/log/b"}
	report, err := g.Apply(plan, l)
	if !errors.Is(err, impl.ErrApplyFailed) {
		t.Fatalf("Apply error = %v, want ErrApplyFailed", err)
	}
	if report.RolledBack != 1 {
		t.Fatalf("RolledBack = %d, want 1", report.RolledBack)
	}
	calls := l.record()
	if countPrefix(calls, "relabel:") != 2 {
		t.Fatalf("relabel calls = %v, want exactly 2", calls)
	}
	if countPrefix(calls, "restore:") != 1 || calls[len(calls)-1] != "restore:/var/log/a" {
		t.Fatalf("restore calls = %v, want restore of /var/log/a last", calls)
	}
}

func TestApplyRejectsStalePlan(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 41, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}
	plan, err := g.Plan()
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if _, err := g.LoadPolicy([]impl.PathRule{
		{ID: "only", Prefix: "/var/log", Context: ctxCfg, Priority: 1},
	}, nil); err != nil {
		t.Fatalf("reload failed: %v", err)
	}

	l := &recordingLabeler{}
	if _, err := g.Apply(plan, l); !errors.Is(err, impl.ErrStalePlan) {
		t.Fatalf("Apply stale plan error = %v, want ErrStalePlan", err)
	}
	if calls := l.record(); len(calls) != 0 {
		t.Fatalf("stale apply touched labeler: %v", calls)
	}
}

func TestApplyRefreshesTrackedContexts(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 51, Mount: "/var", Context: ctxData},
		{Path: "/srv/web/b", Inode: 52, Mount: "/srv", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}
	plan, err := g.Plan()
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Items) != 2 {
		t.Fatalf("plan items = %d, want 2", len(plan.Items))
	}
	if _, err := g.Apply(plan, &recordingLabeler{}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	again, err := g.Plan()
	if err != nil {
		t.Fatalf("second Plan failed: %v", err)
	}
	if len(again.Items) != 0 {
		t.Fatalf("second plan items = %d, want 0", len(again.Items))
	}
	if len(again.Skips) != 2 {
		t.Fatalf("second plan skips = %d, want 2", len(again.Skips))
	}
	for _, skip := range again.Skips {
		if skip.Reason != impl.SkipUnchanged {
			t.Fatalf("skip %s reason = %q, want %q", skip.Path, skip.Reason, impl.SkipUnchanged)
		}
	}
}

type concurrencyLabeler struct {
	mu      sync.Mutex
	current int
	max     int
	total   int
	delay   time.Duration
}

func (c *concurrencyLabeler) Relabel(path string, to impl.Context) error {
	c.mu.Lock()
	c.current++
	c.total++
	if c.current > c.max {
		c.max = c.current
	}
	c.mu.Unlock()
	time.Sleep(c.delay)
	c.mu.Lock()
	c.current--
	c.mu.Unlock()
	return nil
}

func (c *concurrencyLabeler) Restore(path string, from impl.Context) error {
	return nil
}

func (c *concurrencyLabeler) peak() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.max, c.total
}

func TestRelabelHonorsConcurrencyLimit(t *testing.T) {
	g := impl.NewSelinuxLabelGuard(impl.GuardOptions{MaxPlanEntries: 16, MaxRelabelWorkers: 8})
	loadSimplePolicy(t, g)
	files := []impl.FileState{
		{Path: "/var/log/a", Inode: 61, Mount: "/var", Context: ctxData},
		{Path: "/var/log/b", Inode: 62, Mount: "/var", Context: ctxData},
		{Path: "/var/log/c", Inode: 63, Mount: "/var", Context: ctxData},
		{Path: "/var/log/d", Inode: 64, Mount: "/var", Context: ctxData},
		{Path: "/var/log/e", Inode: 65, Mount: "/var", Context: ctxData},
		{Path: "/var/log/f", Inode: 66, Mount: "/var", Context: ctxData},
	}
	if err := g.Track(files); err != nil {
		t.Fatalf("Track failed: %v", err)
	}

	l := &concurrencyLabeler{delay: 2 * time.Millisecond}
	report, err := g.Relabel("/var", 3, l)
	if err != nil {
		t.Fatalf("Relabel failed: %v", err)
	}
	if report.Relabeled != 6 {
		t.Fatalf("Relabeled = %d, want 6", report.Relabeled)
	}
	peak, total := l.peak()
	if total != 6 {
		t.Fatalf("labeler calls = %d, want 6", total)
	}
	if peak > 3 {
		t.Fatalf("peak concurrency = %d, want at most 3", peak)
	}
}

func TestRelabelRejectsInvalidWorkers(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/var/log/a", Inode: 71, Mount: "/var", Context: ctxData},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}

	for _, workers := range []int{0, -2, 5} {
		if _, err := g.Relabel("/var", workers, &recordingLabeler{}); !errors.Is(err, impl.ErrInvalidWorkers) {
			t.Fatalf("Relabel workers=%d error = %v, want ErrInvalidWorkers", workers, err)
		}
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	g := newGuard()
	loadSimplePolicy(t, g)
	if err := g.Track([]impl.FileState{
		{Path: "/srv/web/a", Inode: 81, Mount: "/srv", Context: ctxData},
		{Path: "/var/log/b", Inode: 82, Mount: "/var", Context: ctxLog},
	}); err != nil {
		t.Fatalf("Track failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newGuard()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Generation() != g.Generation() {
		t.Fatalf("restored generation = %d, want %d", restored.Generation(), g.Generation())
	}
	if restored.RuleCount() != g.RuleCount() {
		t.Fatalf("restored rule count = %d, want %d", restored.RuleCount(), g.RuleCount())
	}
	got, hit, err := restored.Resolve("/srv/web/a")
	if err != nil || !hit.Matched || got != ctxHTTP {
		t.Fatalf("restored Resolve = %+v %+v %v, want %+v via srv-web", got, hit, err, ctxHTTP)
	}
	plan, err := restored.Plan()
	if err != nil {
		t.Fatalf("restored Plan failed: %v", err)
	}
	if len(plan.Items) != 1 || plan.Items[0].Path != "/srv/web/a" {
		t.Fatalf("restored plan items = %+v, want only /srv/web/a", plan.Items)
	}

	broken := newGuard()
	if err := broken.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage Restore error = %v, want ErrBadSnapshot", err)
	}
}
