package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-cloud-05"
)

func newRoller(t *testing.T) *impl.ConfigRevisionRoller {
	t.Helper()
	return impl.NewConfigRevisionRoller(impl.RollerConfig{MaxPayloadBytes: 64, MaxRevisions: 16, MaxPins: 8})
}

func publish(t *testing.T, r *impl.ConfigRevisionRoller, key, body string) impl.Revision {
	t.Helper()
	rev, err := r.Publish(key, []byte(body))
	if err != nil {
		t.Fatalf("Publish(%s) failed: %v", key, err)
	}
	return rev
}

func TestPublishRejectsBlankKey(t *testing.T) {
	r := newRoller(t)

	if _, err := r.Publish("   ", []byte("body")); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank key error = %v, want ErrInvalidKey", err)
	}
}

func TestPublishRejectsOversizedPayload(t *testing.T) {
	r := impl.NewConfigRevisionRoller(impl.RollerConfig{MaxPayloadBytes: 16, MaxRevisions: 16, MaxPins: 8})

	body := make([]byte, 32)
	for i := range body {
		body[i] = 'x'
	}
	if _, err := r.Publish("cfg", body); !errors.Is(err, impl.ErrPayloadTooLarge) {
		t.Fatalf("oversized payload error = %v, want ErrPayloadTooLarge", err)
	}
}

func TestPublishAssignsIncreasingRevisions(t *testing.T) {
	r := newRoller(t)

	first := publish(t, r, "cfg", "alpha")
	second := publish(t, r, "cfg", "beta")
	third := publish(t, r, "cfg", "gamma")
	if first.Rev != 1 || second.Rev != 2 || third.Rev != 3 {
		t.Fatalf("revision numbers = %d,%d,%d, want 1,2,3", first.Rev, second.Rev, third.Rev)
	}
	if first.Key != "cfg" || third.Key != "cfg" {
		t.Fatalf("revision key = %q/%q, want cfg", first.Key, third.Key)
	}
}

func TestHeadReturnsLatestRevision(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")
	latest := publish(t, r, "cfg", "beta")

	head, ok := r.Head("cfg")
	if !ok {
		t.Fatal("Head(cfg) reported no revision after two publishes")
	}
	if head.Rev != latest.Rev || string(head.Data) != "beta" {
		t.Fatalf("head = %+v, want revision %d with data beta", head, latest.Rev)
	}
	if head.Digest == "" {
		t.Fatal("head revision carries no digest")
	}
}

func TestGetReturnsHistoricalRevision(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")
	publish(t, r, "cfg", "beta")

	rev, err := r.Get("cfg", 1)
	if err != nil {
		t.Fatalf("Get(cfg, 1) failed: %v", err)
	}
	if string(rev.Data) != "alpha" || rev.Rev != 1 {
		t.Fatalf("historic revision = %+v, want rev 1 with data alpha", rev)
	}
}

func TestGetUnknownRevisionReturnsNotFound(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")

	if _, err := r.Get("cfg", 99); !errors.Is(err, impl.ErrRevisionNotFound) {
		t.Fatalf("Get(cfg, 99) error = %v, want ErrRevisionNotFound", err)
	}
}

func TestPinRejectsBlankConsumer(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")

	if err := r.Pin("  ", "cfg", 1); !errors.Is(err, impl.ErrInvalidConsumer) {
		t.Fatalf("blank consumer error = %v, want ErrInvalidConsumer", err)
	}
}

func TestPinUnknownRevisionReturnsNotFound(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")

	if err := r.Pin("svc-a", "cfg", 7); !errors.Is(err, impl.ErrRevisionNotFound) {
		t.Fatalf("Pin(cfg, 7) error = %v, want ErrRevisionNotFound", err)
	}
}

func TestConsumersListsPinsSorted(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")
	if err := r.Pin("svc-b", "cfg", 1); err != nil {
		t.Fatalf("Pin(svc-b) failed: %v", err)
	}
	if err := r.Pin("svc-a", "cfg", 1); err != nil {
		t.Fatalf("Pin(svc-a) failed: %v", err)
	}

	pins := r.Consumers("cfg")
	if len(pins) != 2 {
		t.Fatalf("consumer count = %d, want 2", len(pins))
	}
	if pins[0].Consumer != "svc-a" || pins[1].Consumer != "svc-b" {
		t.Fatalf("consumers = %+v, want sorted svc-a then svc-b", pins)
	}
	if pins[0].Rev != 1 || pins[0].Key != "cfg" {
		t.Fatalf("first pin = %+v, want cfg revision 1", pins[0])
	}
}

func TestUnpinRemovesPin(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")
	if err := r.Pin("svc-a", "cfg", 1); err != nil {
		t.Fatalf("Pin(svc-a) failed: %v", err)
	}

	if err := r.Unpin("svc-a", "cfg"); err != nil {
		t.Fatalf("Unpin(svc-a) failed: %v", err)
	}
	if pins := r.Consumers("cfg"); len(pins) != 0 {
		t.Fatalf("consumers after unpin = %+v, want none", pins)
	}
	if err := r.Unpin("svc-a", "cfg"); !errors.Is(err, impl.ErrPinNotFound) {
		t.Fatalf("second Unpin error = %v, want ErrPinNotFound", err)
	}
}

func TestPruneKeepsNewestRevisions(t *testing.T) {
	r := newRoller(t)
	for _, body := range []string{"v1", "v2", "v3", "v4", "v5"} {
		publish(t, r, "cfg", body)
	}

	removed, err := r.Prune("cfg", 2)
	if err != nil {
		t.Fatalf("Prune(cfg, 2) failed: %v", err)
	}
	if removed != 3 {
		t.Fatalf("Prune removed %d revisions, want 3", removed)
	}
	head, ok := r.Head("cfg")
	if !ok || head.Rev != 5 {
		t.Fatalf("head after prune = %+v ok=%v, want revision 5", head, ok)
	}
	if _, err := r.Get("cfg", 4); err != nil {
		t.Fatalf("Get(cfg, 4) failed after prune: %v", err)
	}
	if _, err := r.Get("cfg", 3); !errors.Is(err, impl.ErrRevisionNotFound) {
		t.Fatalf("Get(cfg, 3) error = %v, want ErrRevisionNotFound", err)
	}
}

func TestPruneRejectsNonPositiveKeep(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")

	if _, err := r.Prune("cfg", 0); !errors.Is(err, impl.ErrInvalidKeep) {
		t.Fatalf("Prune(cfg, 0) error = %v, want ErrInvalidKeep", err)
	}
}

func TestDiffReportsLineChanges(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha\nbeta")
	publish(t, r, "cfg", "alpha\ngamma\ndelta")

	changes, err := r.Diff("cfg", 1, 2)
	if err != nil {
		t.Fatalf("Diff(cfg, 1, 2) failed: %v", err)
	}
	if len(changes) != 2 {
		t.Fatalf("change count = %d, want 2: %+v", len(changes), changes)
	}
	if changes[0].Line != 2 || changes[0].Kind != impl.ChangeChanged || changes[0].Old != "beta" || changes[0].New != "gamma" {
		t.Fatalf("first change = %+v, want changed line 2 beta->gamma", changes[0])
	}
	if changes[1].Line != 3 || changes[1].Kind != impl.ChangeAdded || changes[1].New != "delta" {
		t.Fatalf("second change = %+v, want added line 3 delta", changes[1])
	}
}

func TestStatsCountsKeysAndRevisions(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg-a", "one")
	publish(t, r, "cfg-a", "two")
	publish(t, r, "cfg-b", "three")

	stats := r.Stats()
	if stats.Keys != 2 || stats.Revisions != 3 {
		t.Fatalf("Stats = %+v, want keys=2 revisions=3", stats)
	}
	if stats.Pins != 0 {
		t.Fatalf("Stats pins = %d, want 0", stats.Pins)
	}
}

func TestSnapshotRestorePreservesRevisions(t *testing.T) {
	r := newRoller(t)
	publish(t, r, "cfg", "alpha")
	publish(t, r, "cfg", "beta")

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewConfigRevisionRoller(impl.RollerConfig{MaxPayloadBytes: 64, MaxRevisions: 16, MaxPins: 8})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	head, ok := restored.Head("cfg")
	if !ok || head.Rev != 2 || string(head.Data) != "beta" {
		t.Fatalf("restored head = %+v ok=%v, want revision 2 with beta", head, ok)
	}
	old, err := restored.Get("cfg", 1)
	if err != nil {
		t.Fatalf("Get(cfg, 1) after Restore failed: %v", err)
	}
	if string(old.Data) != "alpha" {
		t.Fatalf("restored revision 1 = %q, want alpha", string(old.Data))
	}
}
