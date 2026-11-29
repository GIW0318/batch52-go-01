package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-app-server-03"
)

func newFanoutHub(t *testing.T) *impl.SubscriptionFanoutHub {
	t.Helper()
	h := impl.NewSubscriptionFanoutHub()
	if err := h.SetBuffer(8); err != nil {
		t.Fatalf("SetBuffer failed: %v", err)
	}
	if err := h.SetRetention(16); err != nil {
		t.Fatalf("SetRetention failed: %v", err)
	}
	if err := h.CreateTopic("orders"); err != nil {
		t.Fatalf("CreateTopic(orders) failed: %v", err)
	}
	return h
}

func mustSubscribe(t *testing.T, h *impl.SubscriptionFanoutHub, filter impl.Filter) impl.SubID {
	t.Helper()
	id, err := h.Subscribe("orders", "consumer-a", filter)
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	return id
}

func publishEvent(t *testing.T, h *impl.SubscriptionFanoutHub, subject, tag string) int {
	t.Helper()
	matched, err := h.Publish("orders", impl.Event{Subject: subject, Tag: tag, Payload: subject})
	if err != nil {
		t.Fatalf("Publish(%s) failed: %v", subject, err)
	}
	return matched
}

func TestCreateTopicRejectsDuplicateAndBlank(t *testing.T) {
	h := impl.NewSubscriptionFanoutHub()

	if err := h.CreateTopic("   "); !errors.Is(err, impl.ErrInvalidTopic) {
		t.Fatalf("blank topic error = %v, want ErrInvalidTopic", err)
	}
	if err := h.CreateTopic("orders"); err != nil {
		t.Fatalf("CreateTopic failed: %v", err)
	}
	if err := h.CreateTopic("orders"); !errors.Is(err, impl.ErrTopicExists) {
		t.Fatalf("duplicate topic error = %v, want ErrTopicExists", err)
	}
}

func TestSubscribeRequiresExistingTopicAndConsumer(t *testing.T) {
	h := impl.NewSubscriptionFanoutHub()

	if _, err := h.Subscribe("missing", "consumer-a", impl.Filter{}); !errors.Is(err, impl.ErrUnknownTopic) {
		t.Fatalf("subscribe unknown topic error = %v, want ErrUnknownTopic", err)
	}
	if err := h.CreateTopic("orders"); err != nil {
		t.Fatalf("CreateTopic failed: %v", err)
	}
	if _, err := h.Subscribe("orders", "  ", impl.Filter{}); !errors.Is(err, impl.ErrInvalidConsumer) {
		t.Fatalf("blank consumer error = %v, want ErrInvalidConsumer", err)
	}
}

func TestUnsubscribeRejectsUnknownSub(t *testing.T) {
	h := newFanoutHub(t)

	if err := h.Unsubscribe("sub-missing"); !errors.Is(err, impl.ErrUnknownSub) {
		t.Fatalf("unsubscribe unknown error = %v, want ErrUnknownSub", err)
	}
}

func TestPublishAssignsMonotonicSeqPerTopic(t *testing.T) {
	h := newFanoutHub(t)
	if err := h.CreateTopic("payments"); err != nil {
		t.Fatalf("CreateTopic(payments) failed: %v", err)
	}
	orderSub := mustSubscribe(t, h, impl.Filter{})
	paySub, err := h.Subscribe("payments", "consumer-b", impl.Filter{})
	if err != nil {
		t.Fatalf("Subscribe(payments) failed: %v", err)
	}

	for i := 0; i < 2; i++ {
		if matched := publishEvent(t, h, "order.created", "normal"); matched != 1 {
			t.Fatalf("Publish to orders matched %d, want 1", matched)
		}
	}
	if _, err := h.Publish("payments", impl.Event{Subject: "payment.created"}); err != nil {
		t.Fatalf("Publish(payments) failed: %v", err)
	}

	orderEvents, err := h.Poll(string(orderSub), 10)
	if err != nil {
		t.Fatalf("Poll(orders) failed: %v", err)
	}
	if len(orderEvents) != 2 || orderEvents[0].Seq != 1 || orderEvents[1].Seq != 2 {
		t.Fatalf("orders events = %+v, want seq 1,2", orderEvents)
	}
	payEvents, err := h.Poll(string(paySub), 10)
	if err != nil {
		t.Fatalf("Poll(payments) failed: %v", err)
	}
	if len(payEvents) != 1 || payEvents[0].Seq != 1 {
		t.Fatalf("payments events = %+v, want seq 1", payEvents)
	}
}

func TestPublishDeliversOnlyMatchingFilter(t *testing.T) {
	h := newFanoutHub(t)
	byPrefix := mustSubscribe(t, h, impl.Filter{Prefix: "order."})
	byTag := mustSubscribe(t, h, impl.Filter{Tag: "urgent"})

	if matched := publishEvent(t, h, "order.created", "normal"); matched != 1 {
		t.Fatalf("first publish matched %d, want 1", matched)
	}
	if matched := publishEvent(t, h, "user.created", "urgent"); matched != 1 {
		t.Fatalf("second publish matched %d, want 1", matched)
	}

	prefixEvents, err := h.Poll(string(byPrefix), 10)
	if err != nil {
		t.Fatalf("Poll(prefix) failed: %v", err)
	}
	if len(prefixEvents) != 1 || prefixEvents[0].Subject != "order.created" {
		t.Fatalf("prefix subscriber events = %+v", prefixEvents)
	}
	tagEvents, err := h.Poll(string(byTag), 10)
	if err != nil {
		t.Fatalf("Poll(tag) failed: %v", err)
	}
	if len(tagEvents) != 1 || tagEvents[0].Subject != "user.created" {
		t.Fatalf("tag subscriber events = %+v", tagEvents)
	}
}

func TestPollReturnsBufferedEventsInOrder(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	for i := 0; i < 3; i++ {
		publishEvent(t, h, "order.created", "normal")
	}

	first, err := h.Poll(string(sub), 2)
	if err != nil {
		t.Fatalf("first Poll failed: %v", err)
	}
	if len(first) != 2 || first[0].Seq != 1 || first[1].Seq != 2 {
		t.Fatalf("first Poll = %+v, want seq 1,2", first)
	}
	second, err := h.Poll(string(sub), 2)
	if err != nil {
		t.Fatalf("second Poll failed: %v", err)
	}
	if len(second) != 1 || second[0].Seq != 3 {
		t.Fatalf("second Poll = %+v, want seq 3", second)
	}
	empty, err := h.Poll(string(sub), 5)
	if err != nil {
		t.Fatalf("empty Poll failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty Poll returned %d events", len(empty))
	}
}

func TestPollRejectsUnknownSubAndBadLimit(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	publishEvent(t, h, "order.created", "normal")

	if _, err := h.Poll("sub-missing", 1); !errors.Is(err, impl.ErrUnknownSub) {
		t.Fatalf("poll unknown error = %v, want ErrUnknownSub", err)
	}
	if _, err := h.Poll(string(sub), 0); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("poll zero limit error = %v, want ErrInvalidLimit", err)
	}
}

func TestAckAdvancesWatermarkWithoutDeleting(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	for i := 0; i < 3; i++ {
		publishEvent(t, h, "order.created", "normal")
	}
	if _, err := h.Poll(string(sub), 5); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if err := h.Ack(string(sub), 2); err != nil {
		t.Fatalf("Ack(2) failed: %v", err)
	}
	stat := h.BufferStat(string(sub))
	if stat.Acked != 2 || stat.Cursor != 3 || stat.Pending != 0 {
		t.Fatalf("buffer stat = %+v, want acked=2 cursor=3 pending=0", stat)
	}
}

func TestAckRejectsInvalidPositions(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	for i := 0; i < 3; i++ {
		publishEvent(t, h, "order.created", "normal")
	}
	if _, err := h.Poll(string(sub), 5); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}

	if err := h.Ack(string(sub), 4); !errors.Is(err, impl.ErrInvalidAck) {
		t.Fatalf("ack beyond cursor error = %v, want ErrInvalidAck", err)
	}
	if err := h.Ack(string(sub), -1); !errors.Is(err, impl.ErrInvalidAck) {
		t.Fatalf("negative ack error = %v, want ErrInvalidAck", err)
	}
}

func TestUnsubscribeStopsDelivery(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})

	if matched := publishEvent(t, h, "order.created", "normal"); matched != 1 {
		t.Fatalf("publish before unsubscribe matched %d, want 1", matched)
	}
	if err := h.Unsubscribe(string(sub)); err != nil {
		t.Fatalf("Unsubscribe failed: %v", err)
	}
	if matched := publishEvent(t, h, "order.paid", "normal"); matched != 0 {
		t.Fatalf("publish after unsubscribe matched %d, want 0", matched)
	}
	if _, err := h.Poll(string(sub), 1); !errors.Is(err, impl.ErrUnknownSub) {
		t.Fatalf("poll after unsubscribe error = %v, want ErrUnknownSub", err)
	}
}

func TestResumeReplaysFromSeq(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	for i := 0; i < 4; i++ {
		publishEvent(t, h, "order.created", "normal")
	}
	first, err := h.Poll(string(sub), 2)
	if err != nil {
		t.Fatalf("first Poll failed: %v", err)
	}
	if len(first) != 2 || first[1].Seq != 2 {
		t.Fatalf("first Poll = %+v", first)
	}
	if err := h.Resume(string(sub), 2); err != nil {
		t.Fatalf("Resume(2) failed: %v", err)
	}
	replayed, err := h.Poll(string(sub), 2)
	if err != nil {
		t.Fatalf("Poll after Resume failed: %v", err)
	}
	if len(replayed) != 2 || replayed[0].Seq != 2 || replayed[1].Seq != 3 {
		t.Fatalf("resumed Poll = %+v, want seq 2,3", replayed)
	}
	rest, err := h.Poll(string(sub), 5)
	if err != nil {
		t.Fatalf("tail Poll failed: %v", err)
	}
	if len(rest) != 1 || rest[0].Seq != 4 {
		t.Fatalf("tail Poll = %+v, want seq 4", rest)
	}
}

func TestResumeRejectsInvalidStart(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{})
	for i := 0; i < 4; i++ {
		publishEvent(t, h, "order.created", "normal")
	}

	if err := h.Resume(string(sub), 0); !errors.Is(err, impl.ErrInvalidResume) {
		t.Fatalf("resume zero error = %v, want ErrInvalidResume", err)
	}
	if err := h.Resume(string(sub), 99); !errors.Is(err, impl.ErrInvalidResume) {
		t.Fatalf("resume future error = %v, want ErrInvalidResume", err)
	}
}

func TestSetBufferAndRetentionValidate(t *testing.T) {
	h := newFanoutHub(t)

	if err := h.SetBuffer(0); !errors.Is(err, impl.ErrInvalidBuffer) {
		t.Fatalf("zero buffer error = %v, want ErrInvalidBuffer", err)
	}
	if err := h.SetBuffer(-1); !errors.Is(err, impl.ErrInvalidBuffer) {
		t.Fatalf("negative buffer error = %v, want ErrInvalidBuffer", err)
	}
	if err := h.SetRetention(0); !errors.Is(err, impl.ErrInvalidRetention) {
		t.Fatalf("zero retention error = %v, want ErrInvalidRetention", err)
	}
	if err := h.SetBuffer(4); err != nil {
		t.Fatalf("SetBuffer(4) failed: %v", err)
	}
	if err := h.SetRetention(8); err != nil {
		t.Fatalf("SetRetention(8) failed: %v", err)
	}
	sub := mustSubscribe(t, h, impl.Filter{})
	publishEvent(t, h, "order.created", "normal")
	if stat := h.BufferStat(string(sub)); stat.Pending != 1 {
		t.Fatalf("buffer stat = %+v, want pending 1", stat)
	}
}

func TestSnapshotRestorePreservesSubscriptions(t *testing.T) {
	h := newFanoutHub(t)
	sub := mustSubscribe(t, h, impl.Filter{Prefix: "order."})
	for i := 0; i < 3; i++ {
		publishEvent(t, h, "order.created", "normal")
	}
	if _, err := h.Poll(string(sub), 1); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	data, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewSubscriptionFanoutHub()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stat := restored.BufferStat(string(sub))
	if stat.Pending != 2 || stat.Cursor != 1 {
		t.Fatalf("restored stat = %+v, want pending=2 cursor=1", stat)
	}
	events, err := restored.Poll(string(sub), 5)
	if err != nil {
		t.Fatalf("Poll after Restore failed: %v", err)
	}
	if len(events) != 2 || events[0].Seq != 2 || events[1].Seq != 3 {
		t.Fatalf("restored Poll = %+v, want seq 2,3", events)
	}
}

func TestStatsCountsPublishedAndDelivered(t *testing.T) {
	h := newFanoutHub(t)
	mustSubscribe(t, h, impl.Filter{Prefix: "order."})

	publishEvent(t, h, "order.created", "normal")
	publishEvent(t, h, "order.paid", "normal")
	publishEvent(t, h, "user.created", "normal")

	stats := h.Stats()
	if stats.Published != 3 || stats.Delivered != 2 || stats.Topics != 1 || stats.Subs != 1 {
		t.Fatalf("stats = %+v, want published=3 delivered=2 topics=1 subs=1", stats)
	}
}
