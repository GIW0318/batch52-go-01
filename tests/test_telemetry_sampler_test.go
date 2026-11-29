package task

import (
	"errors"
	"fmt"
	"testing"
	"time"

	impl "gsb/batch52-go-game-other-04"
)

var teleT0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newSampler() *impl.TelemetrySampler {
	return impl.NewTelemetrySampler(impl.SamplerConfig{
		MaxBufferPerSession: 256,
		DedupWindow:         time.Minute,
		DeviceWindow:        5 * time.Minute,
	})
}

func teleEvent(key, category, session, device string, at time.Time) impl.Event {
	return impl.Event{Key: key, Category: category, SessionID: session, DeviceID: device, At: at}
}

func TestRegisterValidatesCategoryAndRate(t *testing.T) {
	s := newSampler()

	if err := s.Register("", 0.5); !errors.Is(err, impl.ErrInvalidCategory) {
		t.Fatalf("Register with blank category error = %v, want ErrInvalidCategory", err)
	}
	if err := s.Register("ui", -0.1); !errors.Is(err, impl.ErrInvalidRate) {
		t.Fatalf("Register with rate -0.1 error = %v, want ErrInvalidRate", err)
	}
	if err := s.Register("ui", 1.5); !errors.Is(err, impl.ErrInvalidRate) {
		t.Fatalf("Register with rate 1.5 error = %v, want ErrInvalidRate", err)
	}
	if err := s.Register("ui", 0.5); err != nil {
		t.Fatalf("Register(ui, 0.5) error = %v", err)
	}
}

func TestOfferRejectsUnknownCategory(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 7, 10); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("k1", "audio", "s1", "", teleT0)); !errors.Is(err, impl.ErrUnknownCategory) {
		t.Fatalf("Offer with unregistered category error = %v, want ErrUnknownCategory", err)
	}
}

func TestOfferRejectsUnknownSession(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("k1", "ui", "missing", "", teleT0)); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("Offer for unknown session error = %v, want ErrSessionNotFound", err)
	}
}

func TestRateOneAdmitsEveryNormalEvent(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 5); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	for i := 0; i < 3; i++ {
		key := fmt.Sprintf("key-%d", i)
		d, err := s.Offer(teleEvent(key, "ui", "s1", "", teleT0))
		if err != nil {
			t.Fatalf("Offer(%s) error = %v", key, err)
		}
		if !d.Admitted || d.Deduped || d.QuotaBlocked || d.OverQuota {
			t.Fatalf("Offer(%s) decision = %+v, want a plain admission", key, d)
		}
	}
	if got := s.Quota("s1"); got != 2 {
		t.Fatalf("Quota(s1) = %d, want 2", got)
	}
}

func TestRateZeroDropsEveryNormalEvent(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 0); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 5); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	d, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0))
	if err != nil {
		t.Fatalf("Offer error = %v", err)
	}
	if d.Admitted {
		t.Fatalf("Offer decision = %+v, want a sampling drop at rate 0", d)
	}
	if d.QuotaBlocked || d.Deduped {
		t.Fatalf("Offer decision = %+v, want neither quota block nor dedup", d)
	}
	if got := s.Quota("s1"); got != 5 {
		t.Fatalf("Quota(s1) = %d, want 5 untouched", got)
	}
}

func TestCriticalEventBypassesSampling(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 0); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 4); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	ev := teleEvent("critical-1", "ui", "s1", "", teleT0)
	ev.Critical = true
	d, err := s.Offer(ev)
	if err != nil {
		t.Fatalf("Offer critical error = %v", err)
	}
	if !d.Admitted || d.OverQuota {
		t.Fatalf("critical decision = %+v, want an admission inside quota", d)
	}
	if got := s.Quota("s1"); got != 3 {
		t.Fatalf("Quota(s1) = %d, want 3 after one critical event", got)
	}
}

func TestCriticalEventAdmittedOverQuota(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 0); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 1); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	first := teleEvent("critical-1", "ui", "s1", "", teleT0)
	first.Critical = true
	d1, err := s.Offer(first)
	if err != nil {
		t.Fatalf("first critical Offer error = %v", err)
	}
	if !d1.Admitted || d1.OverQuota {
		t.Fatalf("first critical decision = %+v, want admission without over quota", d1)
	}
	second := teleEvent("critical-2", "ui", "s1", "", teleT0)
	second.Critical = true
	d2, err := s.Offer(second)
	if err != nil {
		t.Fatalf("second critical Offer error = %v", err)
	}
	if !d2.Admitted || !d2.OverQuota {
		t.Fatalf("second critical decision = %+v, want admission flagged over quota", d2)
	}
	if got := s.Quota("s1"); got != 0 {
		t.Fatalf("Quota(s1) = %d, want 0", got)
	}
	if got := s.Stats().OverQuota; got != 1 {
		t.Fatalf("Stats().OverQuota = %d, want 1", got)
	}
}

func TestSessionQuotaBlocksNormalEvent(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 1); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0)); err != nil {
		t.Fatalf("first Offer error = %v", err)
	}
	d, err := s.Offer(teleEvent("key-2", "ui", "s1", "", teleT0))
	if err != nil {
		t.Fatalf("second Offer error = %v", err)
	}
	if d.Admitted || !d.QuotaBlocked {
		t.Fatalf("second decision = %+v, want quota blocked", d)
	}
	if got := s.Quota("s1"); got != 0 {
		t.Fatalf("Quota(s1) = %d, want 0", got)
	}
}

func TestDedupWindowAdmitsKeyOnce(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 10); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	first, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0))
	if err != nil {
		t.Fatalf("first Offer error = %v", err)
	}
	if !first.Admitted || first.Deduped {
		t.Fatalf("first decision = %+v, want admission", first)
	}
	second, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0.Add(30*time.Second)))
	if err != nil {
		t.Fatalf("duplicate Offer error = %v", err)
	}
	if second.Admitted || !second.Deduped {
		t.Fatalf("duplicate decision = %+v, want dedup rejection", second)
	}
	if _, err := s.Offer(teleEvent("key-2", "ui", "s1", "", teleT0.Add(30*time.Second))); err != nil {
		t.Fatalf("distinct key Offer error = %v", err)
	}
	if got := s.Quota("s1"); got != 8 {
		t.Fatalf("Quota(s1) = %d, want 8 after two admissions", got)
	}
}

func TestDedupWindowExpires(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 10); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0)); err != nil {
		t.Fatalf("first Offer error = %v", err)
	}
	again, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0.Add(time.Minute+time.Second)))
	if err != nil {
		t.Fatalf("Offer after window error = %v", err)
	}
	if !again.Admitted || again.Deduped {
		t.Fatalf("decision after window = %+v, want a fresh admission", again)
	}
	if got := s.Quota("s1"); got != 8 {
		t.Fatalf("Quota(s1) = %d, want 8", got)
	}
}

func TestSamplingIsReproducibleForSameSeed(t *testing.T) {
	left := newSampler()
	right := newSampler()
	if err := left.Register("ui", 0.5); err != nil {
		t.Fatalf("left Register error = %v", err)
	}
	if err := right.Register("ui", 0.5); err != nil {
		t.Fatalf("right Register error = %v", err)
	}
	if err := left.OpenSession("s1", 99, 1000); err != nil {
		t.Fatalf("left OpenSession error = %v", err)
	}
	if err := right.OpenSession("s1", 99, 1000); err != nil {
		t.Fatalf("right OpenSession error = %v", err)
	}

	admitted := 0
	for i := 0; i < 40; i++ {
		key := fmt.Sprintf("key-%02d", i)
		dl, err := left.Offer(teleEvent(key, "ui", "s1", "", teleT0))
		if err != nil {
			t.Fatalf("left Offer(%s) error = %v", key, err)
		}
		dr, err := right.Offer(teleEvent(key, "ui", "s1", "", teleT0))
		if err != nil {
			t.Fatalf("right Offer(%s) error = %v", key, err)
		}
		if dl.Admitted != dr.Admitted {
			t.Fatalf("key %s admitted left=%v right=%v for the same seed", key, dl.Admitted, dr.Admitted)
		}
		if dl.Admitted {
			admitted++
		}
	}
	if admitted == 0 {
		t.Fatal("same seed admitted no events at rate 0.5, want a non-empty reproducible subset")
	}
}

func TestFlushReturnsAdmittedEventsInOrder(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 10); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	keys := []string{"key-1", "key-2", "key-3"}
	for _, key := range keys {
		if _, err := s.Offer(teleEvent(key, "ui", "s1", "", teleT0)); err != nil {
			t.Fatalf("Offer(%s) error = %v", key, err)
		}
	}
	events := s.Flush("s1")
	if len(events) != 3 {
		t.Fatalf("Flush(s1) returned %d events, want 3", len(events))
	}
	for i, key := range keys {
		if events[i].Key != key {
			t.Fatalf("Flush(s1)[%d].Key = %q, want %q", i, events[i].Key, key)
		}
	}
	if got := s.Flush("s1"); len(got) != 0 {
		t.Fatalf("second Flush(s1) returned %d events, want 0", len(got))
	}
}

func TestSessionResetRestoresQuotaAndBuffer(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 11, 2); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0)); err != nil {
		t.Fatalf("first Offer error = %v", err)
	}
	if _, err := s.Offer(teleEvent("key-2", "ui", "s1", "", teleT0)); err != nil {
		t.Fatalf("second Offer error = %v", err)
	}
	if got := s.Quota("s1"); got != 0 {
		t.Fatalf("Quota(s1) = %d before reset, want 0", got)
	}

	if err := s.SessionReset("s1"); err != nil {
		t.Fatalf("SessionReset error = %v", err)
	}
	if got := s.Quota("s1"); got != 2 {
		t.Fatalf("Quota(s1) = %d after reset, want 2", got)
	}
	if got := len(s.Flush("s1")); got != 0 {
		t.Fatalf("Flush(s1) after reset returned %d events, want 0", got)
	}
}

func TestSnapshotRestoreKeepsSeedQuotaAndDedup(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenSession("s1", 5, 3); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}
	if _, err := s.Offer(teleEvent("key-1", "ui", "s1", "", teleT0)); err != nil {
		t.Fatalf("Offer error = %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v", err)
	}

	restored := newSampler()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if got := restored.Quota("s1"); got != 2 {
		t.Fatalf("Quota(s1) after Restore = %d, want 2", got)
	}
	d, err := restored.Offer(teleEvent("key-1", "ui", "s1", "", teleT0.Add(time.Second)))
	if err != nil {
		t.Fatalf("Offer after Restore error = %v", err)
	}
	if d.Admitted || !d.Deduped {
		t.Fatalf("decision after Restore = %+v, want the dedup window preserved", d)
	}
}

func TestDeviceQuotaBlocksAcrossSessions(t *testing.T) {
	s := newSampler()
	if err := s.Register("ui", 1); err != nil {
		t.Fatalf("Register(ui) error = %v", err)
	}
	if err := s.OpenDevice("device-1", 2); err != nil {
		t.Fatalf("OpenDevice error = %v", err)
	}
	if err := s.OpenSession("s1", 1, 10); err != nil {
		t.Fatalf("OpenSession(s1) error = %v", err)
	}
	if err := s.OpenSession("s2", 2, 10); err != nil {
		t.Fatalf("OpenSession(s2) error = %v", err)
	}

	if _, err := s.Offer(teleEvent("key-1", "ui", "s1", "device-1", teleT0)); err != nil {
		t.Fatalf("first Offer error = %v", err)
	}
	if _, err := s.Offer(teleEvent("key-2", "ui", "s2", "device-1", teleT0)); err != nil {
		t.Fatalf("second Offer error = %v", err)
	}
	third, err := s.Offer(teleEvent("key-3", "ui", "s1", "device-1", teleT0))
	if err != nil {
		t.Fatalf("third Offer error = %v", err)
	}
	if third.Admitted || !third.QuotaBlocked {
		t.Fatalf("third decision = %+v, want a device quota block", third)
	}
}
