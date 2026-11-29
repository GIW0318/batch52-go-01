package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-sys-05"
)

var p5Now = time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC)

func p5Policy() impl.Policy {
	return impl.Policy{
		Direction:            impl.DirectionIn,
		Kinds:                []string{"text/plain", "image/png"},
		MaxBytes:             1024,
		MaxItems:             2,
		MaxTenantBytes:       4096,
		MaxChannelsPerTenant: 4,
		MaxItemsPerTenant:    16,
	}
}

func p5Broker(t *testing.T) *impl.ClipboardBroker {
	t.Helper()
	b := impl.NewClipboardBroker()
	b.SetNow(p5Now)
	if err := b.RegisterSession("sess-1", "tenant-a"); err != nil {
		t.Fatalf("RegisterSession(sess-1) failed: %v", err)
	}
	if err := b.RegisterSession("sess-2", "tenant-b"); err != nil {
		t.Fatalf("RegisterSession(sess-2) failed: %v", err)
	}
	return b
}

func p5Open(t *testing.T, b *impl.ClipboardBroker, sessionID string, policy impl.Policy) impl.Channel {
	t.Helper()
	channel, err := b.Open(sessionID, policy)
	if err != nil {
		t.Fatalf("Open(%s) failed: %v", sessionID, err)
	}
	return channel
}

func p5Item(kind, body string) impl.Item {
	return impl.Item{Kind: kind, Data: []byte(body), Source: "app", Tenant: "tenant-a", At: p5Now}
}

type p5Sink struct {
	mu    sync.Mutex
	items []impl.Item
}

func (s *p5Sink) Deliver(item impl.Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, item)
	return nil
}

func TestRegisterSessionRejectsBlankAndDuplicate(t *testing.T) {
	b := impl.NewClipboardBroker()

	if err := b.RegisterSession(" ", "tenant-a"); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
	if err := b.RegisterSession("sess-1", "tenant-a"); err != nil {
		t.Fatalf("RegisterSession failed: %v", err)
	}
	if err := b.RegisterSession("sess-1", "tenant-a"); !errors.Is(err, impl.ErrDuplicateSession) {
		t.Fatalf("duplicate session error = %v, want ErrDuplicateSession", err)
	}
}

func TestOpenRejectsUnknownSession(t *testing.T) {
	b := p5Broker(t)

	if _, err := b.Open("sess-missing", p5Policy()); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("Open(unknown session) error = %v, want ErrUnknownSession", err)
	}
}

func TestOpenRejectsInvalidPolicy(t *testing.T) {
	b := p5Broker(t)

	badDirection := p5Policy()
	badDirection.Direction = "sideways"
	if _, err := b.Open("sess-1", badDirection); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("Open(bad direction) error = %v, want ErrInvalidPolicy", err)
	}
	emptyKinds := p5Policy()
	emptyKinds.Kinds = nil
	if _, err := b.Open("sess-1", emptyKinds); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("Open(empty kinds) error = %v, want ErrInvalidPolicy", err)
	}
}

func TestPublishAssignsIncreasingSequence(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())

	first, err := b.Publish(channel.ID, p5Item("text/plain", "one"))
	if err != nil {
		t.Fatalf("first Publish failed: %v", err)
	}
	second, err := b.Publish(channel.ID, p5Item("text/plain", "two"))
	if err != nil {
		t.Fatalf("second Publish failed: %v", err)
	}
	if !first.Accepted || first.Seq != 1 || !second.Accepted || second.Seq != 2 {
		t.Fatalf("receipts = %+v / %+v, want accepted sequence 1 and 2", first, second)
	}
	item, err := b.Fetch(channel.ID, []string{"text/plain"})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if item.Seq != 2 || string(item.Data) != "two" {
		t.Fatalf("fetched item = %+v, want newest text item", item)
	}
}

func TestConcurrentPublishAssignsUniqueSequence(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())

	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	seqs := map[int64]bool{}
	errs := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			receipt, err := b.Publish(channel.ID, p5Item("text/plain", "payload"))
			mu.Lock()
			defer mu.Unlock()
			if err != nil || !receipt.Accepted {
				errs++
				return
			}
			seqs[receipt.Seq] = true
		}(i)
	}
	wg.Wait()

	if errs != 0 {
		t.Fatalf("%d concurrent publishes failed", errs)
	}
	if len(seqs) != workers {
		t.Fatalf("distinct sequence numbers = %d, want %d", len(seqs), workers)
	}
}

func TestPublishRejectsCrossTenantItem(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())

	item := p5Item("text/plain", "leak")
	item.Tenant = "tenant-b"
	if _, err := b.Publish(channel.ID, item); !errors.Is(err, impl.ErrCrossTenant) {
		t.Fatalf("Publish(cross tenant) error = %v, want ErrCrossTenant", err)
	}
	usage, err := b.Usage("tenant-a")
	if err != nil {
		t.Fatalf("Usage failed: %v", err)
	}
	if usage.Items != 0 || usage.Bytes != 0 {
		t.Fatalf("tenant usage after rejected publish = %+v, want empty", usage)
	}
}

func TestPublishEnforcesTenantByteQuota(t *testing.T) {
	b := p5Broker(t)
	policy := p5Policy()
	policy.MaxTenantBytes = 9
	channel := p5Open(t, b, "sess-1", policy)

	if _, err := b.Publish(channel.ID, p5Item("text/plain", "12345")); err != nil {
		t.Fatalf("first Publish failed: %v", err)
	}
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "67890")); !errors.Is(err, impl.ErrTenantQuota) {
		t.Fatalf("Publish over tenant quota error = %v, want ErrTenantQuota", err)
	}
}

func TestPublishEvictsOldestBeyondRetention(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())

	for _, body := range []string{"one", "two", "three"} {
		if _, err := b.Publish(channel.ID, p5Item("text/plain", body)); err != nil {
			t.Fatalf("Publish(%s) failed: %v", body, err)
		}
	}
	stats, err := b.ChannelStats(channel.ID)
	if err != nil {
		t.Fatalf("ChannelStats failed: %v", err)
	}
	if stats.Evicted != 1 {
		t.Fatalf("evicted = %d, want 1", stats.Evicted)
	}
	item, err := b.Fetch(channel.ID, []string{"text/plain"})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if string(item.Data) != "three" {
		t.Fatalf("newest item = %q, want three", string(item.Data))
	}
}

func TestFetchFiltersByKind(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "text")); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	if _, err := b.Fetch(channel.ID, []string{"image/png"}); !errors.Is(err, impl.ErrNoItem) {
		t.Fatalf("Fetch(no match) error = %v, want ErrNoItem", err)
	}
	if _, err := b.Publish(channel.ID, p5Item("image/png", "PNG")); err != nil {
		t.Fatalf("Publish(image) failed: %v", err)
	}
	image, err := b.Fetch(channel.ID, []string{"image/png"})
	if err != nil {
		t.Fatalf("Fetch(image) failed: %v", err)
	}
	if image.Kind != "image/png" || image.Seq != 2 {
		t.Fatalf("fetched image = %+v", image)
	}
}

func TestSubscribeDeliversPublishedItem(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	sink := &p5Sink{}
	if err := b.Subscribe(channel.ID, sink); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	if _, err := b.Publish(channel.ID, p5Item("text/plain", "hello")); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.items) != 1 || string(sink.items[0].Data) != "hello" {
		t.Fatalf("sink items = %+v, want one delivered hello", sink.items)
	}
}

func TestClearEmptiesChannel(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "stale")); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	if err := b.Clear(channel.ID, "lock"); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if _, err := b.Fetch(channel.ID, []string{"text/plain"}); !errors.Is(err, impl.ErrNoItem) {
		t.Fatalf("Fetch after Clear error = %v, want ErrNoItem", err)
	}
	stats, err := b.ChannelStats(channel.ID)
	if err != nil {
		t.Fatalf("ChannelStats failed: %v", err)
	}
	if stats.Cleared != 1 {
		t.Fatalf("cleared counter = %d, want 1", stats.Cleared)
	}
}

func TestCloseRejectsFurtherUse(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "last")); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	stats, err := b.Close(channel.ID)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if stats.Published != 1 {
		t.Fatalf("closed stats = %+v, want one published item", stats)
	}
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "late")); !errors.Is(err, impl.ErrChannelClosed) {
		t.Fatalf("Publish after Close error = %v, want ErrChannelClosed", err)
	}
	if _, err := b.Fetch(channel.ID, nil); !errors.Is(err, impl.ErrChannelClosed) {
		t.Fatalf("Fetch after Close error = %v, want ErrChannelClosed", err)
	}
	usage, err := b.Usage("tenant-a")
	if err != nil {
		t.Fatalf("Usage failed: %v", err)
	}
	if usage.Channels != 0 || usage.Items != 0 {
		t.Fatalf("usage after Close = %+v, want empty", usage)
	}
}

func TestSetPolicyShrinksRetentionAndRejectsInvalid(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	for _, body := range []string{"one", "two"} {
		if _, err := b.Publish(channel.ID, p5Item("text/plain", body)); err != nil {
			t.Fatalf("Publish(%s) failed: %v", body, err)
		}
	}

	smaller := p5Policy()
	smaller.MaxItems = 1
	if err := b.SetPolicy(channel.ID, smaller); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	stats, err := b.ChannelStats(channel.ID)
	if err != nil {
		t.Fatalf("ChannelStats failed: %v", err)
	}
	if stats.Evicted != 1 {
		t.Fatalf("evicted after shrink = %d, want 1", stats.Evicted)
	}
	broken := p5Policy()
	broken.MaxItems = 0
	if err := b.SetPolicy(channel.ID, broken); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("SetPolicy(zero max items) error = %v, want ErrInvalidPolicy", err)
	}
}

func TestQuarantineRecordsOnce(t *testing.T) {
	b := p5Broker(t)
	item := p5Item("text/plain", "secret-pattern")

	if err := b.Quarantine(item, "dlp-match"); err != nil {
		t.Fatalf("Quarantine failed: %v", err)
	}
	if err := b.Quarantine(item, "dlp-match"); !errors.Is(err, impl.ErrAlreadyQuarantined) {
		t.Fatalf("second Quarantine error = %v, want ErrAlreadyQuarantined", err)
	}
	quarantined := b.Quarantined()
	if len(quarantined) != 1 || string(quarantined[0].Data) != "secret-pattern" {
		t.Fatalf("quarantined = %+v, want the one blocked item", quarantined)
	}
}

func TestSnapshotRestoreKeepsChannelContent(t *testing.T) {
	b := p5Broker(t)
	channel := p5Open(t, b, "sess-1", p5Policy())
	if _, err := b.Publish(channel.ID, p5Item("text/plain", "carry")); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewClipboardBroker()
	restored.SetNow(p5Now)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	item, err := restored.Fetch(channel.ID, []string{"text/plain"})
	if err != nil {
		t.Fatalf("Fetch after restore failed: %v", err)
	}
	if string(item.Data) != "carry" || item.Seq != 1 {
		t.Fatalf("restored item = %+v, want the carried payload", item)
	}
	usage, err := restored.Usage("tenant-a")
	if err != nil {
		t.Fatalf("Usage after restore failed: %v", err)
	}
	if usage.Items != 1 || usage.Bytes != 5 {
		t.Fatalf("restored usage = %+v, want one item of five bytes", usage)
	}
}
