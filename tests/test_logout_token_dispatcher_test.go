package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth2-01"
)

var dispatchNow = time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)

func dispatcherConfig() impl.DispatcherConfig {
	return impl.DispatcherConfig{
		MaxPendingPerClient: 3,
		MaxRetries:          3,
		BackoffBase:         100 * time.Millisecond,
		BackoffMax:          400 * time.Millisecond,
		SessionIndexTTL:     time.Hour,
	}
}

func newDispatcher(t *testing.T) *impl.LogoutTokenDispatcher {
	t.Helper()
	d := impl.NewLogoutTokenDispatcher(dispatcherConfig())
	d.SetNow(dispatchNow)
	if err := d.RegisterClient("client-a", "https://a.example/logout", "k1", true); err != nil {
		t.Fatalf("RegisterClient(client-a) failed: %v", err)
	}
	if err := d.RegisterClient("client-b", "https://b.example/logout", "k2", false); err != nil {
		t.Fatalf("RegisterClient(client-b) failed: %v", err)
	}
	return d
}

func beginSession(t *testing.T, d *impl.LogoutTokenDispatcher, sessionID, subject string, clients ...string) impl.SessionIndex {
	t.Helper()
	idx, err := d.BeginSession(sessionID, subject, clients)
	if err != nil {
		t.Fatalf("BeginSession(%s) failed: %v", sessionID, err)
	}
	return idx
}

func TestRegisterClientRejectsBlankFields(t *testing.T) {
	d := impl.NewLogoutTokenDispatcher(dispatcherConfig())
	d.SetNow(dispatchNow)

	if err := d.RegisterClient("", "https://a.example/logout", "k1", true); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("blank client error = %v, want ErrInvalidClient", err)
	}
	if err := d.RegisterClient("client-a", "   ", "k1", true); !errors.Is(err, impl.ErrInvalidEndpoint) {
		t.Fatalf("blank endpoint error = %v, want ErrInvalidEndpoint", err)
	}
	if err := d.RegisterClient("client-a", "https://a.example/logout", "", true); !errors.Is(err, impl.ErrInvalidKeyGeneration) {
		t.Fatalf("blank key generation error = %v, want ErrInvalidKeyGeneration", err)
	}
}

func TestRegisterClientRejectsDuplicate(t *testing.T) {
	d := newDispatcher(t)

	err := d.RegisterClient("client-a", "https://other.example/logout", "k9", false)
	if !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate registration error = %v, want ErrClientExists", err)
	}
	if _, err := d.BeginSession("sess-1", "user-a", []string{"client-a"}); err != nil {
		t.Fatalf("BeginSession after duplicate registration failed: %v", err)
	}
}

func TestBeginSessionBuildsDedupedIndex(t *testing.T) {
	d := newDispatcher(t)

	idx := beginSession(t, d, "sess-1", "user-a", "client-a", "client-b", "client-a")
	if idx.Index == "" {
		t.Fatal("BeginSession returned an empty session index")
	}
	if idx.SessionID != "sess-1" || idx.Subject != "user-a" {
		t.Fatalf("index binding = %+v", idx)
	}
	if len(idx.Clients) != 2 {
		t.Fatalf("deduped clients = %v, want 2 entries", idx.Clients)
	}
	stored, ok := d.SessionIndexFor("sess-1")
	if !ok || stored.Index != idx.Index || len(stored.Clients) != 2 {
		t.Fatalf("SessionIndexFor = %+v ok=%v, want the generated index", stored, ok)
	}
}

func TestBeginSessionRejectsUnknownClient(t *testing.T) {
	d := newDispatcher(t)

	_, err := d.BeginSession("sess-2", "user-a", []string{"client-a", "client-z"})
	if !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("unknown client error = %v, want ErrUnknownClient", err)
	}
	if _, ok := d.SessionIndexFor("sess-2"); ok {
		t.Fatal("rejected BeginSession still published a session index")
	}
}

func TestBeginSessionIsIdempotent(t *testing.T) {
	d := newDispatcher(t)

	first := beginSession(t, d, "sess-1", "user-a", "client-a")
	second := beginSession(t, d, "sess-1", "user-a", "client-a", "client-b")
	if second.Index != first.Index {
		t.Fatalf("second index = %q, want %q", second.Index, first.Index)
	}
	if len(second.Clients) != 1 || second.Clients[0] != "client-a" {
		t.Fatalf("second clients = %v, want the original single client", second.Clients)
	}
}

func TestTerminateFansOutPerClient(t *testing.T) {
	d := newDispatcher(t)
	idx := beginSession(t, d, "sess-1", "user-a", "client-a", "client-b")

	events, err := d.Terminate("sess-1", "admin_logout")
	if err != nil {
		t.Fatalf("Terminate failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("deliveries = %d, want one per client", len(events))
	}
	byClient := map[string]impl.Delivery{}
	for _, ev := range events {
		if ev.EventID == "" {
			t.Fatalf("empty event id in %+v", ev)
		}
		if ev.SessionIndex != idx.Index {
			t.Fatalf("event index = %q, want %q", ev.SessionIndex, idx.Index)
		}
		if ev.SessionID != "sess-1" || ev.Reason != "admin_logout" {
			t.Fatalf("event binding = %+v", ev)
		}
		if _, dup := byClient[ev.ClientID]; dup {
			t.Fatalf("client %s received two deliveries", ev.ClientID)
		}
		byClient[ev.ClientID] = ev
	}
	if byClient["client-a"].KeyGeneration != "k1" {
		t.Fatalf("client-a key generation = %q, want k1", byClient["client-a"].KeyGeneration)
	}
	if byClient["client-b"].KeyGeneration != "k2" {
		t.Fatalf("client-b key generation = %q, want k2", byClient["client-b"].KeyGeneration)
	}
	if byClient["client-a"].EventID == byClient["client-b"].EventID {
		t.Fatal("both clients share one event id")
	}
}

func TestTerminateRepeatKeepsOneGeneration(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a")

	first, err := d.Terminate("sess-1", "admin_logout")
	if err != nil || len(first) != 1 {
		t.Fatalf("first Terminate = %v, %v", first, err)
	}
	second, err := d.Terminate("sess-1", "policy_change")
	if err != nil {
		t.Fatalf("second Terminate failed: %v", err)
	}
	if len(second) != 1 {
		t.Fatalf("second generation deliveries = %d, want 1", len(second))
	}
	if second[0].EventID != first[0].EventID {
		t.Fatalf("second event id = %q, want %q", second[0].EventID, first[0].EventID)
	}
	if second[0].Reason != "admin_logout" {
		t.Fatalf("second reason = %q, want the original admin_logout", second[0].Reason)
	}
	pending, err := d.Pending("client-a")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending after repeated Terminate = %d, want 1", len(pending))
	}
}

func TestTerminateRejectsUnknownSession(t *testing.T) {
	d := newDispatcher(t)

	_, err := d.Terminate("sess-missing", "admin_logout")
	if !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("unknown session error = %v, want ErrSessionUnknown", err)
	}
}

func TestTerminateRequiresReason(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a")

	_, err := d.Terminate("sess-1", "  ")
	if !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
}

func TestAckRecordsConfirmationOnce(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a")
	events, err := d.Terminate("sess-1", "admin_logout")
	if err != nil || len(events) != 1 {
		t.Fatalf("Terminate = %v, %v", events, err)
	}

	if err := d.Ack("client-a", events[0].EventID); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	pending, err := d.Pending("client-a")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending after Ack = %d, want 0", len(pending))
	}
	if err := d.Ack("client-a", events[0].EventID); !errors.Is(err, impl.ErrAlreadyAcknowledged) {
		t.Fatalf("second Ack error = %v, want ErrAlreadyAcknowledged", err)
	}
	stat, err := d.ClientStat("client-a")
	if err != nil {
		t.Fatalf("ClientStat failed: %v", err)
	}
	if stat.Acknowledged != 1 || stat.Pending != 0 {
		t.Fatalf("client stat = %+v, want one acknowledgement and no pending", stat)
	}
}

func TestAckRejectsForeignClientAndUnknownEvent(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a")
	events, err := d.Terminate("sess-1", "admin_logout")
	if err != nil || len(events) != 1 {
		t.Fatalf("Terminate = %v, %v", events, err)
	}

	if err := d.Ack("client-b", events[0].EventID); !errors.Is(err, impl.ErrClientMismatch) {
		t.Fatalf("foreign client ack error = %v, want ErrClientMismatch", err)
	}
	if err := d.Ack("client-a", "evt-missing"); !errors.Is(err, impl.ErrEventNotFound) {
		t.Fatalf("unknown event ack error = %v, want ErrEventNotFound", err)
	}
}

func TestRetryEscalatesBackoffLadder(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a")
	events, err := d.Terminate("sess-1", "admin_logout")
	if err != nil || len(events) != 1 {
		t.Fatalf("Terminate = %v, %v", events, err)
	}

	steps := []struct {
		attempts int
		tier     int
		delay    time.Duration
	}{
		{1, 1, 100 * time.Millisecond},
		{2, 2, 200 * time.Millisecond},
		{3, 3, 400 * time.Millisecond},
		{4, 3, 400 * time.Millisecond},
	}
	for _, step := range steps {
		got, err := d.Retry("client-a", events[0].EventID)
		if err != nil {
			t.Fatalf("Retry failed: %v", err)
		}
		if got.Attempts != step.attempts || got.Tier != step.tier {
			t.Fatalf("retry %d = attempts %d tier %d, want %d/%d", step.attempts, got.Attempts, got.Tier, step.attempts, step.tier)
		}
		want := dispatchNow.Add(step.delay)
		if !got.NextRetry.Equal(want) {
			t.Fatalf("retry %d next retry = %v, want %v", step.attempts, got.NextRetry, want)
		}
	}
}

func TestQueueCapCompensatesOldestEvent(t *testing.T) {
	cfg := dispatcherConfig()
	cfg.MaxPendingPerClient = 2
	d := impl.NewLogoutTokenDispatcher(cfg)
	d.SetNow(dispatchNow)
	if err := d.RegisterClient("client-a", "https://a.example/logout", "k1", true); err != nil {
		t.Fatalf("RegisterClient failed: %v", err)
	}

	for _, sessionID := range []string{"sess-1", "sess-2", "sess-3"} {
		beginSession(t, d, sessionID, "user-a", "client-a")
		if _, err := d.Terminate(sessionID, "admin_logout"); err != nil {
			t.Fatalf("Terminate(%s) failed: %v", sessionID, err)
		}
	}

	pending, err := d.Pending("client-a")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want the queue cap of 2", len(pending))
	}
	seen := map[string]bool{}
	for _, ev := range pending {
		if ev.Compensated {
			t.Fatalf("pending event %+v is already compensated", ev)
		}
		seen[ev.SessionID] = true
	}
	if seen["sess-1"] || !seen["sess-2"] || !seen["sess-3"] {
		t.Fatalf("pending sessions = %v, want sess-2 and sess-3 only", seen)
	}
	stat, err := d.ClientStat("client-a")
	if err != nil {
		t.Fatalf("ClientStat failed: %v", err)
	}
	if stat.Pending != 2 || stat.Compensated != 1 || stat.Backpressure != 1 {
		t.Fatalf("client stat = %+v, want 2 pending, 1 compensated, 1 backpressure", stat)
	}
}

func TestConcurrentTerminateKeepsSingleGeneration(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a", "client-b")

	const workers = 8
	results := make([][]impl.Delivery, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			results[slot], errs[slot] = d.Terminate("sess-1", "admin_logout")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Terminate %d failed: %v", i, err)
		}
		if len(results[i]) != 2 {
			t.Fatalf("concurrent Terminate %d returned %d deliveries, want 2", i, len(results[i]))
		}
	}
	want := map[string]string{}
	for _, ev := range results[0] {
		want[ev.ClientID] = ev.EventID
	}
	for i := 1; i < workers; i++ {
		for _, ev := range results[i] {
			if want[ev.ClientID] != ev.EventID {
				t.Fatalf("generation %d client %s id = %q, want %q", i, ev.ClientID, ev.EventID, want[ev.ClientID])
			}
		}
	}
	pending, err := d.Pending("client-a")
	if err != nil {
		t.Fatalf("Pending failed: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending for client-a = %d, want 1", len(pending))
	}
}

func TestSnapshotRestoreKeepsQueueAndWatermarks(t *testing.T) {
	d := newDispatcher(t)
	beginSession(t, d, "sess-1", "user-a", "client-a", "client-b")
	events, err := d.Terminate("sess-1", "admin_logout")
	if err != nil || len(events) != 2 {
		t.Fatalf("Terminate = %v, %v", events, err)
	}
	byClient := map[string]impl.Delivery{}
	for _, ev := range events {
		byClient[ev.ClientID] = ev
	}
	if _, err := d.Retry("client-a", byClient["client-a"].EventID); err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	if err := d.Ack("client-b", byClient["client-b"].EventID); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewLogoutTokenDispatcher(dispatcherConfig())
	restored.SetNow(dispatchNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	pending, err := restored.Pending("client-a")
	if err != nil {
		t.Fatalf("Pending after Restore failed: %v", err)
	}
	if len(pending) != 1 || pending[0].Attempts != 1 || pending[0].Tier != 1 {
		t.Fatalf("restored pending = %+v, want one event at tier 1", pending)
	}
	if !pending[0].NextRetry.Equal(dispatchNow.Add(100 * time.Millisecond)) {
		t.Fatalf("restored next retry = %v, want %v", pending[0].NextRetry, dispatchNow.Add(100*time.Millisecond))
	}
	if err := restored.Ack("client-b", byClient["client-b"].EventID); !errors.Is(err, impl.ErrAlreadyAcknowledged) {
		t.Fatalf("acknowledgement watermark lost, error = %v", err)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken payload error = %v, want ErrBadSnapshot", err)
	}
	pending, err = restored.Pending("client-a")
	if err != nil || len(pending) != 1 {
		t.Fatalf("state damaged by rejected Restore: %v %v", pending, err)
	}
}
