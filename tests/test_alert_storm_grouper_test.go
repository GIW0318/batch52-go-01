package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-sre2-03"
)

func newGrouper(t *testing.T, windowMs int64) *impl.AlertStormGrouper {
	t.Helper()
	g := impl.NewAlertStormGrouper()
	if err := g.SetPolicy(impl.Policy{WindowMs: windowMs}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	return g
}

func ingest(t *testing.T, g *impl.AlertStormGrouper, alert impl.Alert) impl.Group {
	t.Helper()
	grp, err := g.Ingest(alert)
	if err != nil {
		t.Fatalf("Ingest(%+v) failed: %v", alert, err)
	}
	return grp
}

func lookup(t *testing.T, g *impl.AlertStormGrouper, id string) impl.Group {
	t.Helper()
	grp, err := g.Group(id)
	if err != nil {
		t.Fatalf("Group(%q) failed: %v", id, err)
	}
	return grp
}

func flush(t *testing.T, g *impl.AlertStormGrouper, at int64) []impl.Notification {
	t.Helper()
	ns, err := g.Flush(at)
	if err != nil {
		t.Fatalf("Flush(%d) failed: %v", at, err)
	}
	return ns
}

func TestIngestValidation(t *testing.T) {
	g := newGrouper(t, 100)

	if _, err := g.Ingest(impl.Alert{Service: "  ", Type: "timeout", At: 1}); !errors.Is(err, impl.ErrInvalidAlert) {
		t.Fatalf("blank service error = %v, want ErrInvalidAlert", err)
	}
	if _, err := g.Ingest(impl.Alert{Service: "api", Type: " ", At: 1}); !errors.Is(err, impl.ErrInvalidAlert) {
		t.Fatalf("blank type error = %v, want ErrInvalidAlert", err)
	}
	if _, err := g.Ingest(impl.Alert{Service: "api", Type: "timeout", At: -1}); !errors.Is(err, impl.ErrInvalidAlert) {
		t.Fatalf("negative time error = %v, want ErrInvalidAlert", err)
	}
	if _, err := g.Ingest(impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"": "v"}, At: 1}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("empty label key error = %v, want ErrInvalidLabels", err)
	}
	if _, err := g.Ingest(impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "   "}, At: 1}); !errors.Is(err, impl.ErrInvalidLabels) {
		t.Fatalf("blank label value error = %v, want ErrInvalidLabels", err)
	}
	if got := len(g.Groups()); got != 0 {
		t.Fatalf("groups after rejected alerts = %d, want 0", got)
	}
}

func TestIngestGroupsSameFingerprint(t *testing.T) {
	g := newGrouper(t, 1000)

	first := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "prod", "tier": "web"}, At: 10})
	second := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"tier": "web", "env": "prod"}, At: 20})
	third := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "prod", "tier": "web"}, At: 30})

	if first.ID != second.ID || second.ID != third.ID {
		t.Fatalf("same fingerprint produced different groups: %q %q %q", first.ID, second.ID, third.ID)
	}
	if first.Count != 1 || second.Count != 2 || third.Count != 3 {
		t.Fatalf("counts = %d %d %d, want 1 2 3", first.Count, second.Count, third.Count)
	}
	final := lookup(t, g, first.ID)
	if final.FirstAt != 10 || final.LastAt != 30 || final.Count != 3 {
		t.Fatalf("final group = %+v, want first 10 last 30 count 3", final)
	}
	if got := len(g.Groups()); got != 1 {
		t.Fatalf("group count = %d, want 1", got)
	}
}

func TestIngestSeparatesDifferentLabelValues(t *testing.T) {
	g := newGrouper(t, 1000)

	prod := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "prod"}, At: 1})
	dev := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "dev"}, At: 2})

	if prod.ID == dev.ID {
		t.Fatalf("different label values share group %q", prod.ID)
	}
	if lookup(t, g, prod.ID).Count != 1 || lookup(t, g, dev.ID).Count != 1 {
		t.Fatalf("groups were not independent")
	}
}

func TestIngestSeparatesDifferentType(t *testing.T) {
	g := newGrouper(t, 1000)

	timeout := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 1})
	refused := ingest(t, g, impl.Alert{Service: "api", Type: "refused", At: 2})

	if timeout.ID == refused.ID {
		t.Fatalf("different error types share group %q", timeout.ID)
	}
	if got := len(g.Groups()); got != 2 {
		t.Fatalf("group count = %d, want 2", got)
	}
}

func TestGroupLookup(t *testing.T) {
	g := newGrouper(t, 1000)
	created := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", Labels: map[string]string{"env": "prod"}, At: 8})

	got := lookup(t, g, created.ID)
	if got.Service != "api" || got.Type != "timeout" || got.State != impl.GroupOpen {
		t.Fatalf("group = %+v, want api/timeout/open", got)
	}
	if got.Labels["env"] != "prod" {
		t.Fatalf("group labels = %v, want env=prod", got.Labels)
	}
	if _, err := g.Group("missing"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("unknown group error = %v, want ErrUnknownGroup", err)
	}
}

func TestIngestAfterWindowCreatesNewGroup(t *testing.T) {
	g := newGrouper(t, 100)

	first := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})
	if second := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 100}); second.ID != first.ID {
		t.Fatalf("alert at window boundary got new group %q, want %q", second.ID, first.ID)
	}
	third := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 101})
	if third.ID == first.ID {
		t.Fatalf("alert past window reused group %q", third.ID)
	}
	if third.Count != 1 || third.FirstAt != 101 {
		t.Fatalf("new group = %+v, want count 1 first 101", third)
	}
	if old := lookup(t, g, first.ID); old.Count != 2 || old.LastAt != 100 {
		t.Fatalf("old group = %+v, want count 2 last 100", old)
	}
}

func TestFlushBeforeWindowEmpty(t *testing.T) {
	g := newGrouper(t, 100)
	ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})

	if ns := flush(t, g, 99); len(ns) != 0 {
		t.Fatalf("notifications before window end = %+v, want none", ns)
	}
}

func TestFlushEmitsSummaryAtWindowEnd(t *testing.T) {
	g := newGrouper(t, 100)
	group := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})
	ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 50})

	ns := flush(t, g, 100)
	if len(ns) != 1 {
		t.Fatalf("notifications = %+v, want exactly one", ns)
	}
	if ns[0].GroupID != group.ID {
		t.Fatalf("notification group = %q, want %q", ns[0].GroupID, group.ID)
	}
	if ns[0].Kind != impl.NotifySummary {
		t.Fatalf("notification kind = %q, want %q", ns[0].Kind, impl.NotifySummary)
	}
	if ns[0].Count != 2 || ns[0].At != 100 {
		t.Fatalf("notification = %+v, want count 2 at 100", ns[0])
	}
}

func TestFlushNotificationOrder(t *testing.T) {
	g := newGrouper(t, 100)
	early := ingest(t, g, impl.Alert{Service: "alpha", Type: "timeout", At: 0})
	late := ingest(t, g, impl.Alert{Service: "beta", Type: "timeout", At: 10})

	ns := flush(t, g, 200)
	if len(ns) != 2 {
		t.Fatalf("notifications = %+v, want two", ns)
	}
	if ns[0].GroupID != early.ID || ns[1].GroupID != late.ID {
		t.Fatalf("order = [%q %q], want [%q %q]", ns[0].GroupID, ns[1].GroupID, early.ID, late.ID)
	}
}

func TestResolveEmitsRecovery(t *testing.T) {
	g := newGrouper(t, 1000)
	group := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})
	ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 5})

	if err := g.Resolve(group.ID); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if got := lookup(t, g, group.ID); got.State != impl.GroupResolved {
		t.Fatalf("state = %q, want %q", got.State, impl.GroupResolved)
	}

	ns := flush(t, g, 6)
	if len(ns) != 1 {
		t.Fatalf("notifications = %+v, want one recovery", ns)
	}
	if ns[0].Kind != impl.NotifyRecovery || ns[0].GroupID != group.ID || ns[0].Count != 2 {
		t.Fatalf("recovery = %+v, want recovery for %q with count 2", ns[0], group.ID)
	}
}

func TestResolveUnknownGroup(t *testing.T) {
	g := newGrouper(t, 100)
	if err := g.Resolve("missing"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("Resolve unknown error = %v, want ErrUnknownGroup", err)
	}
}

func TestSuppressValidation(t *testing.T) {
	g := newGrouper(t, 100)
	group := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})

	if err := g.Suppress("missing", "maintenance", 100); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("suppress unknown group error = %v, want ErrUnknownGroup", err)
	}
	if err := g.Suppress(group.ID, "   ", 100); !errors.Is(err, impl.ErrInvalidSuppress) {
		t.Fatalf("blank reason error = %v, want ErrInvalidSuppress", err)
	}
	if err := g.Suppress(group.ID, "maintenance", 0); !errors.Is(err, impl.ErrInvalidSuppress) {
		t.Fatalf("zero deadline error = %v, want ErrInvalidSuppress", err)
	}
	if got := lookup(t, g, group.ID); got.Suppressed {
		t.Fatalf("group became suppressed after rejected calls")
	}
}

func TestSuppressRecordsDeadline(t *testing.T) {
	g := newGrouper(t, 100)
	group := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})

	if err := g.Suppress(group.ID, "maintenance", 500); err != nil {
		t.Fatalf("Suppress failed: %v", err)
	}
	got := lookup(t, g, group.ID)
	if !got.Suppressed {
		t.Fatalf("group not marked suppressed")
	}
	if got.SuppressUntil != 500 {
		t.Fatalf("SuppressUntil = %d, want 500", got.SuppressUntil)
	}
}

func TestPolicyValidationAndLimits(t *testing.T) {
	g := impl.NewAlertStormGrouper()

	if err := g.SetPolicy(impl.Policy{WindowMs: 0}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero window error = %v, want ErrInvalidPolicy", err)
	}
	if err := g.SetPolicy(impl.Policy{WindowMs: 100, MaxGroups: -1}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative max groups error = %v, want ErrInvalidPolicy", err)
	}
	if err := g.SetPolicy(impl.Policy{WindowMs: 100, MaxLabels: -1}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative max labels error = %v, want ErrInvalidPolicy", err)
	}
	if err := g.SetPolicy(impl.Policy{WindowMs: 100, MaxGroups: 2, MaxAlertsPerGroup: 2, MaxLabels: 1}); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}

	tooMany := impl.Alert{Service: "svc-label", Type: "timeout", Labels: map[string]string{"a": "1", "b": "2"}, At: 1}
	if _, err := g.Ingest(tooMany); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("label overflow error = %v, want ErrLimitExceeded", err)
	}

	first := ingest(t, g, impl.Alert{Service: "svc-a", Type: "timeout", At: 1})
	ingest(t, g, impl.Alert{Service: "svc-a", Type: "timeout", At: 2})
	if _, err := g.Ingest(impl.Alert{Service: "svc-a", Type: "timeout", At: 3}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("per-group overflow error = %v, want ErrLimitExceeded", err)
	}
	ingest(t, g, impl.Alert{Service: "svc-b", Type: "timeout", At: 1})
	if _, err := g.Ingest(impl.Alert{Service: "svc-c", Type: "timeout", At: 1}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("group overflow error = %v, want ErrLimitExceeded", err)
	}
	if got := lookup(t, g, first.ID).Count; got != 2 {
		t.Fatalf("first group count = %d, want 2", got)
	}
}

func TestSnapshotRestoreKeepsState(t *testing.T) {
	g := impl.NewAlertStormGrouper()
	if err := g.SetPolicy(impl.Policy{WindowMs: 100, MaxGroups: 1, MaxAlertsPerGroup: 2, MaxLabels: 2}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	group := ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 0})
	ingest(t, g, impl.Alert{Service: "api", Type: "timeout", At: 5})
	if err := g.Resolve(group.ID); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAlertStormGrouper()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	got := lookup(t, restored, group.ID)
	if got.Count != 2 || got.State != impl.GroupResolved {
		t.Fatalf("restored group = %+v, want count 2 resolved", got)
	}
	if _, err := restored.Ingest(impl.Alert{Service: "other", Type: "timeout", At: 6}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("restored max groups not enforced: %v", err)
	}

	ns := flush(t, restored, 1000)
	if len(ns) != 1 || ns[0].Kind != impl.NotifyRecovery || ns[0].Count != 2 {
		t.Fatalf("recovery after restore = %+v, want one recovery with count 2", ns)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage payload error = %v, want ErrBadSnapshot", err)
	}
}
