package task

import (
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net-05"
)

const (
	radiusNAS         = "nas-edge-01"
	radiusSecret      = "shared-secret-01"
	radiusSource      = "10.20.30.40"
	radiusOtherNAS    = "nas-edge-02"
	radiusOtherSecret = "shared-secret-02"
)

func radiusAttrs(attrs []impl.Attribute) []byte {
	out := make([]byte, 0, 64)
	for _, a := range attrs {
		out = append(out, byte(a.Type), byte(len(a.Value)+2))
		out = append(out, a.Value...)
	}
	return out
}

func radiusAuthenticator(id uint8, attrs []impl.Attribute, secret string) [16]byte {
	body := radiusAttrs(attrs)
	packet := make([]byte, 20+len(body))
	packet[0] = impl.CodeAccessRequest
	packet[1] = id
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[20:], body)
	return md5.Sum(append(packet, []byte(secret)...))
}

func radiusSigned(nas string, source string, secret string, id uint8, attrs []impl.Attribute) impl.Request {
	return impl.Request{
		NAS:           nas,
		Source:        source,
		Identifier:    id,
		Authenticator: radiusAuthenticator(id, attrs, secret),
		Attributes:    attrs,
	}
}

func radiusUser(name string) impl.Attribute {
	return impl.Attribute{Type: impl.AttributeUserName, Value: []byte(name)}
}

func radiusProxy(state string) impl.Attribute {
	return impl.Attribute{Type: impl.AttributeProxyState, Value: []byte(state)}
}

func radiusMessageAuthenticator(value []byte) impl.Attribute {
	return impl.Attribute{Type: impl.AttributeMessageAuthenticator, Value: value}
}

func radiusGuard(t *testing.T) *impl.RadiusRequestGuard {
	t.Helper()
	g := impl.NewRadiusRequestGuard()
	if err := g.RegisterClient(radiusNAS, radiusSecret, impl.ClientOptions{Label: "edge", UnitsPerRequest: 1}); err != nil {
		t.Fatalf("RegisterClient(%s) failed: %v", radiusNAS, err)
	}
	return g
}

func TestRegisterClientValidatesAndRejectsDuplicate(t *testing.T) {
	g := impl.NewRadiusRequestGuard()

	if err := g.RegisterClient("   ", radiusSecret, impl.ClientOptions{}); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("blank NAS error = %v, want ErrInvalidClient", err)
	}
	if err := g.RegisterClient("nas-blank", "   ", impl.ClientOptions{}); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("blank secret error = %v, want ErrInvalidClient", err)
	}
	if err := g.RegisterClient("nas-negative", radiusSecret, impl.ClientOptions{UnitsPerRequest: -3}); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("negative units error = %v, want ErrInvalidClient", err)
	}
	if _, ok := g.Client("nas-negative"); ok {
		t.Fatal("rejected registration left a client behind")
	}

	if err := g.RegisterClient("nas-ok", radiusSecret, impl.ClientOptions{Label: "edge", UnitsPerRequest: 2}); err != nil {
		t.Fatalf("RegisterClient(nas-ok) failed: %v", err)
	}
	if err := g.RegisterClient("nas-ok", radiusOtherSecret, impl.ClientOptions{}); !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate NAS error = %v, want ErrClientExists", err)
	}

	opts, ok := g.Client("nas-ok")
	if !ok {
		t.Fatal("Client(nas-ok) not found after registration")
	}
	if opts.Label != "edge" || opts.UnitsPerRequest != 2 {
		t.Fatalf("Client(nas-ok) = %+v, want label=edge units=2", opts)
	}
	if _, ok := g.Client("nas-missing"); ok {
		t.Fatal("Client(nas-missing) reported a record")
	}
}

func TestVerifyRejectsUnknownClientAndBlankSource(t *testing.T) {
	g := radiusGuard(t)
	attrs := []impl.Attribute{radiusUser("alice")}

	ghost := radiusSigned("nas-ghost", radiusSource, radiusSecret, 9, attrs)
	if _, err := g.Verify(ghost); !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("unknown NAS error = %v, want ErrUnknownClient", err)
	}

	noSource := radiusSigned(radiusNAS, "   ", radiusSecret, 9, attrs)
	if _, err := g.Verify(noSource); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank source error = %v, want ErrInvalidRequest", err)
	}
}

func TestVerifyAcceptsValidAuthenticatorAndRejectsTamperedAttributes(t *testing.T) {
	g := radiusGuard(t)
	attrs := []impl.Attribute{radiusUser("alice")}
	req := radiusSigned(radiusNAS, radiusSource, radiusSecret, 7, attrs)

	decision, err := g.Verify(req)
	if err != nil {
		t.Fatalf("Verify(valid) failed: %v", err)
	}
	if !decision.Allowed || decision.Reason != impl.ReasonAccepted {
		t.Fatalf("decision = %+v, want allowed with %q", decision, impl.ReasonAccepted)
	}
	if decision.NAS != radiusNAS || decision.Source != radiusSource || decision.Identifier != 7 {
		t.Fatalf("decision echo = %+v, want nas=%q source=%q id=7", decision, radiusNAS, radiusSource)
	}

	tampered := req
	tampered.Attributes = []impl.Attribute{radiusUser("mallory")}
	if _, err := g.Verify(tampered); !errors.Is(err, impl.ErrBadAuthenticator) {
		t.Fatalf("tampered attribute error = %v, want ErrBadAuthenticator", err)
	}
}

func TestVerifyKeepsSharedSecretsPerClient(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	if err := g.RegisterClient(radiusNAS, radiusSecret, impl.ClientOptions{UnitsPerRequest: 1}); err != nil {
		t.Fatalf("RegisterClient(%s) failed: %v", radiusNAS, err)
	}
	if err := g.RegisterClient(radiusOtherNAS, radiusOtherSecret, impl.ClientOptions{UnitsPerRequest: 1}); err != nil {
		t.Fatalf("RegisterClient(%s) failed: %v", radiusOtherNAS, err)
	}

	attrs := []impl.Attribute{radiusUser("alice")}
	first := radiusSigned(radiusNAS, radiusSource, radiusSecret, 3, attrs)
	if _, err := g.Verify(first); err != nil {
		t.Fatalf("Verify(first NAS) failed: %v", err)
	}
	second := radiusSigned(radiusOtherNAS, radiusSource, radiusOtherSecret, 3, attrs)
	if _, err := g.Verify(second); err != nil {
		t.Fatalf("Verify(second NAS) failed: %v", err)
	}

	crossed := radiusSigned(radiusNAS, radiusSource, radiusOtherSecret, 3, attrs)
	if _, err := g.Verify(crossed); !errors.Is(err, impl.ErrBadAuthenticator) {
		t.Fatalf("cross-secret error = %v, want ErrBadAuthenticator", err)
	}
}

func TestVerifyEnforcesMessageAuthenticatorPresence(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	if err := g.RegisterClient(radiusNAS, radiusSecret, impl.ClientOptions{
		RequireMessageAuthenticator: true,
		UnitsPerRequest:             1,
	}); err != nil {
		t.Fatalf("RegisterClient failed: %v", err)
	}

	plain := radiusSigned(radiusNAS, radiusSource, radiusSecret, 4, []impl.Attribute{radiusUser("alice")})
	if _, err := g.Verify(plain); !errors.Is(err, impl.ErrMissingMessageAuthenticator) {
		t.Fatalf("missing message-authenticator error = %v, want ErrMissingMessageAuthenticator", err)
	}

	withPlaceholder := radiusSigned(radiusNAS, radiusSource, radiusSecret, 4, []impl.Attribute{
		radiusUser("alice"),
		radiusMessageAuthenticator(make([]byte, 16)),
	})
	if _, err := g.Verify(withPlaceholder); !errors.Is(err, impl.ErrBadMessageAuthenticator) {
		t.Fatalf("zero message-authenticator error = %v, want ErrBadMessageAuthenticator", err)
	}

	shortValue := radiusSigned(radiusNAS, radiusSource, radiusSecret, 4, []impl.Attribute{
		radiusUser("alice"),
		radiusMessageAuthenticator([]byte{1, 2, 3}),
	})
	if _, err := g.Verify(shortValue); !errors.Is(err, impl.ErrBadMessageAuthenticator) {
		t.Fatalf("short message-authenticator error = %v, want ErrBadMessageAuthenticator", err)
	}
}

func TestVerifyChecksOptionalMessageAuthenticatorWhenPresent(t *testing.T) {
	g := radiusGuard(t)

	plain := radiusSigned(radiusNAS, radiusSource, radiusSecret, 5, []impl.Attribute{radiusUser("alice")})
	if _, err := g.Verify(plain); err != nil {
		t.Fatalf("Verify without optional attribute failed: %v", err)
	}

	withPlaceholder := radiusSigned(radiusNAS, radiusSource, radiusSecret, 5, []impl.Attribute{
		radiusUser("alice"),
		radiusMessageAuthenticator(make([]byte, 16)),
	})
	if _, err := g.Verify(withPlaceholder); !errors.Is(err, impl.ErrBadMessageAuthenticator) {
		t.Fatalf("present-but-wrong message-authenticator error = %v, want ErrBadMessageAuthenticator", err)
	}
}

func TestHandleAcceptsAndChargesConfiguredUnits(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	if err := g.RegisterClient(radiusNAS, radiusSecret, impl.ClientOptions{UnitsPerRequest: 3}); err != nil {
		t.Fatalf("RegisterClient failed: %v", err)
	}

	req := radiusSigned(radiusNAS, radiusSource, radiusSecret, 11, []impl.Attribute{radiusUser("alice")})
	resp, err := g.Handle(req)
	if err != nil {
		t.Fatalf("Handle(valid) failed: %v", err)
	}
	if resp.Code != impl.CodeAccessAccept || resp.Identifier != 11 || resp.Source != radiusSource {
		t.Fatalf("response = %+v, want accept id=11 source=%q", resp, radiusSource)
	}
	if resp.ChargedUnits != 3 || resp.Reason != impl.ReasonAccepted {
		t.Fatalf("response charge/reason = %+v, want units=3 reason=%q", resp, impl.ReasonAccepted)
	}

	stats, err := g.Stats(radiusNAS)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Accepted != 1 || stats.Rejected != 0 || stats.ChargedUnits != 3 {
		t.Fatalf("stats = %+v, want accepted=1 rejected=0 units=3", stats)
	}
}

func TestHandleRejectsBadAuthenticatorAndCountsIt(t *testing.T) {
	g := radiusGuard(t)

	attrs := []impl.Attribute{radiusUser("bob")}
	bad := radiusSigned(radiusNAS, radiusSource, radiusOtherSecret, 12, attrs)
	if _, err := g.Handle(bad); !errors.Is(err, impl.ErrBadAuthenticator) {
		t.Fatalf("Handle(bad authenticator) error = %v, want ErrBadAuthenticator", err)
	}

	stats, err := g.Stats(radiusNAS)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Accepted != 0 || stats.Rejected != 1 || stats.ChargedUnits != 0 {
		t.Fatalf("stats after rejection = %+v, want accepted=0 rejected=1 units=0", stats)
	}

	ghost := radiusSigned("nas-ghost", radiusSource, radiusSecret, 12, attrs)
	if _, err := g.Handle(ghost); !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("Handle(unknown NAS) error = %v, want ErrUnknownClient", err)
	}
	if _, err := g.Stats("nas-ghost"); !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("Stats(unknown NAS) error = %v, want ErrUnknownClient", err)
	}

	good := radiusSigned(radiusNAS, radiusSource, radiusSecret, 13, attrs)
	if _, err := g.Handle(good); err != nil {
		t.Fatalf("Handle(valid) failed: %v", err)
	}
	stats, err = g.Stats(radiusNAS)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Accepted != 1 || stats.Rejected != 1 || stats.ChargedUnits != 1 {
		t.Fatalf("final stats = %+v, want accepted=1 rejected=1 units=1", stats)
	}
}

func TestReserveIsExclusiveAndCompleteRejectsUnknown(t *testing.T) {
	g := impl.NewRadiusRequestGuard()

	if err := g.Reserve("   ", 30); !errors.Is(err, impl.ErrInvalidReservation) {
		t.Fatalf("blank id error = %v, want ErrInvalidReservation", err)
	}
	if err := g.Reserve("id-1", 0); !errors.Is(err, impl.ErrInvalidReservation) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidReservation", err)
	}
	if err := g.Reserve("id-1", -7); !errors.Is(err, impl.ErrInvalidReservation) {
		t.Fatalf("negative ttl error = %v, want ErrInvalidReservation", err)
	}

	if err := g.Reserve("id-1", 30); err != nil {
		t.Fatalf("Reserve(id-1) failed: %v", err)
	}
	if err := g.Reserve("id-1", 30); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("second Reserve(id-1) error = %v, want ErrDuplicateRequest", err)
	}
	if err := g.Reserve("id-2", 30); err != nil {
		t.Fatalf("Reserve(id-2) failed: %v", err)
	}

	if err := g.Complete("id-missing", impl.Response{}); !errors.Is(err, impl.ErrUnknownRequest) {
		t.Fatalf("Complete(unknown) error = %v, want ErrUnknownRequest", err)
	}
	if err := g.Complete("   ", impl.Response{}); !errors.Is(err, impl.ErrInvalidReservation) {
		t.Fatalf("Complete(blank) error = %v, want ErrInvalidReservation", err)
	}
	first := impl.Response{Code: impl.CodeAccessAccept, Identifier: 3, ChargedUnits: 1}
	if err := g.Complete("id-1", first); err != nil {
		t.Fatalf("Complete(id-1) failed: %v", err)
	}
	if err := g.Complete("id-1", first); !errors.Is(err, impl.ErrUnknownRequest) {
		t.Fatalf("second Complete(id-1) error = %v, want ErrUnknownRequest", err)
	}
	if err := g.Reserve("id-1", 30); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve(completed id) error = %v, want ErrDuplicateRequest", err)
	}
}

func TestReserveExpiresAtTTLBoundary(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	base := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	g.SetNow(base)

	if err := g.Reserve("ttl-key", 5); err != nil {
		t.Fatalf("Reserve(ttl-key) failed: %v", err)
	}

	g.SetNow(base.Add(4 * time.Second))
	if err := g.Reserve("ttl-key", 5); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve at +4s error = %v, want ErrDuplicateRequest", err)
	}

	g.SetNow(base.Add(5 * time.Second))
	if err := g.Reserve("ttl-key", 5); err != nil {
		t.Fatalf("Reserve at +5s failed: %v", err)
	}

	g.SetNow(base.Add(9 * time.Second))
	if err := g.Reserve("ttl-key", 5); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve at +9s error = %v, want ErrDuplicateRequest", err)
	}

	g.SetNow(base.Add(10 * time.Second))
	if err := g.Reserve("ttl-key", 5); err != nil {
		t.Fatalf("Reserve at +10s failed: %v", err)
	}
}

func TestLoopStateReportsProxyDepthInOrder(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	req := impl.Request{
		NAS:        radiusNAS,
		Source:     radiusSource,
		Identifier: 21,
		Attributes: []impl.Attribute{
			radiusProxy("edge-a"),
			radiusUser("alice"),
			radiusProxy("edge-b"),
		},
	}

	info, err := g.LoopState(req)
	if err != nil {
		t.Fatalf("LoopState failed: %v", err)
	}
	if info.Depth != 2 || info.MaxHops != impl.DefaultMaxProxyHops {
		t.Fatalf("LoopState info = %+v, want depth=2 max=%d", info, impl.DefaultMaxProxyHops)
	}
	if len(info.States) != 2 || info.States[0] != "edge-a" || info.States[1] != "edge-b" {
		t.Fatalf("LoopState states = %v, want [edge-a edge-b]", info.States)
	}

	empty, err := g.LoopState(impl.Request{NAS: radiusNAS, Source: radiusSource})
	if err != nil {
		t.Fatalf("LoopState(empty) failed: %v", err)
	}
	if empty.Depth != 0 || len(empty.States) != 0 {
		t.Fatalf("empty LoopState = %+v, want depth=0", empty)
	}
}

func TestSetProxyPolicyValidatesAndAppliesMaxHops(t *testing.T) {
	g := impl.NewRadiusRequestGuard()

	for _, hops := range []int{0, -1, -9} {
		if err := g.SetProxyPolicy(impl.ProxyPolicy{MaxHops: hops}); !errors.Is(err, impl.ErrInvalidProxyPolicy) {
			t.Fatalf("SetProxyPolicy(%d) error = %v, want ErrInvalidProxyPolicy", hops, err)
		}
	}

	if err := g.SetProxyPolicy(impl.ProxyPolicy{MaxHops: 3}); err != nil {
		t.Fatalf("SetProxyPolicy(3) failed: %v", err)
	}
	if got := g.ProxyPolicy(); got.MaxHops != 3 {
		t.Fatalf("ProxyPolicy() = %+v, want max hops 3", got)
	}

	req := impl.Request{
		NAS:        radiusNAS,
		Source:     radiusSource,
		Identifier: 22,
		Attributes: []impl.Attribute{radiusProxy("edge-a"), radiusProxy("edge-b")},
	}
	info, err := g.LoopState(req)
	if err != nil {
		t.Fatalf("LoopState after policy change failed: %v", err)
	}
	if info.Depth != 2 || info.MaxHops != 3 {
		t.Fatalf("LoopState info = %+v, want depth=2 max=3", info)
	}
}

func TestConcurrentReserveHasSingleWinner(t *testing.T) {
	g := impl.NewRadiusRequestGuard()

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	duplicates := 0
	others := 0

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := g.Reserve("shared-key", 30)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrDuplicateRequest):
				duplicates++
			default:
				others++
			}
		}()
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent Reserve winners = %d, want exactly 1", winners)
	}
	if duplicates != workers-1 {
		t.Fatalf("duplicate rejections = %d, want %d", duplicates, workers-1)
	}
	if others != 0 {
		t.Fatalf("unexpected Reserve errors = %d, want 0", others)
	}

	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("distinct-%d", i)
		if err := g.Reserve(id, 30); err != nil {
			t.Fatalf("Reserve(%s) failed: %v", id, err)
		}
	}
}

func TestSnapshotRestoreKeepsClientsPolicyReservationsAndStats(t *testing.T) {
	g := impl.NewRadiusRequestGuard()
	base := time.Date(2026, 4, 2, 9, 30, 0, 0, time.UTC)
	g.SetNow(base)
	if err := g.RegisterClient(radiusNAS, radiusSecret, impl.ClientOptions{Label: "edge", UnitsPerRequest: 1}); err != nil {
		t.Fatalf("RegisterClient failed: %v", err)
	}
	if err := g.SetProxyPolicy(impl.ProxyPolicy{MaxHops: 4}); err != nil {
		t.Fatalf("SetProxyPolicy failed: %v", err)
	}

	req := radiusSigned(radiusNAS, radiusSource, radiusSecret, 31, []impl.Attribute{radiusUser("alice")})
	if _, err := g.Handle(req); err != nil {
		t.Fatalf("Handle before snapshot failed: %v", err)
	}
	if err := g.Reserve("res-1", 60); err != nil {
		t.Fatalf("Reserve before snapshot failed: %v", err)
	}
	if err := g.Complete("res-1", impl.Response{Code: impl.CodeAccessAccept, Identifier: 31, ChargedUnits: 1}); err != nil {
		t.Fatalf("Complete before snapshot failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewRadiusRequestGuard()
	restored.SetNow(base.Add(10 * time.Second))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	opts, ok := restored.Client(radiusNAS)
	if !ok || opts.Label != "edge" || opts.UnitsPerRequest != 1 {
		t.Fatalf("restored client = %+v ok=%v, want label=edge units=1", opts, ok)
	}
	if got := restored.ProxyPolicy(); got.MaxHops != 4 {
		t.Fatalf("restored policy = %+v, want max hops 4", got)
	}
	stats, err := restored.Stats(radiusNAS)
	if err != nil {
		t.Fatalf("Stats after restore failed: %v", err)
	}
	if stats.Accepted != 1 || stats.ChargedUnits != 1 {
		t.Fatalf("restored stats = %+v, want accepted=1 units=1", stats)
	}

	if err := restored.Reserve("res-1", 60); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve(restored completed id) error = %v, want ErrDuplicateRequest", err)
	}
	restored.SetNow(base.Add(59 * time.Second))
	if err := restored.Reserve("res-1", 60); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve at original expiry-1 error = %v, want ErrDuplicateRequest", err)
	}
	restored.SetNow(base.Add(60 * time.Second))
	if err := restored.Reserve("res-1", 60); err != nil {
		t.Fatalf("Reserve at original expiry failed: %v", err)
	}

	next := radiusSigned(radiusNAS, radiusSource, radiusSecret, 32, []impl.Attribute{radiusUser("carol")})
	if _, err := restored.Handle(next); err != nil {
		t.Fatalf("Handle after restore failed: %v", err)
	}
	stats, err = restored.Stats(radiusNAS)
	if err != nil {
		t.Fatalf("Stats after second Handle failed: %v", err)
	}
	if stats.Accepted != 2 || stats.ChargedUnits != 2 {
		t.Fatalf("stats after second accept = %+v, want accepted=2 units=2", stats)
	}
}

func TestRestoreRejectsCorruptPayloadAndKeepsState(t *testing.T) {
	g := radiusGuard(t)
	base := time.Date(2026, 5, 6, 7, 0, 0, 0, time.UTC)
	g.SetNow(base)
	if err := g.Reserve("res-keep", 60); err != nil {
		t.Fatalf("Reserve(res-keep) failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	if err := g.Restore([]byte("definitely-not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := g.Client(radiusNAS); !ok {
		t.Fatal("corrupt Restore dropped the registered client")
	}
	if err := g.Reserve("res-keep", 60); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve after corrupt Restore error = %v, want ErrDuplicateRequest", err)
	}

	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := g.Client(radiusNAS); !ok {
		t.Fatal("nil Restore dropped the registered client")
	}

	if err := g.Restore(data); err != nil {
		t.Fatalf("Restore(valid snapshot) failed: %v", err)
	}
	if err := g.Reserve("res-keep", 60); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("Reserve after valid Restore error = %v, want ErrDuplicateRequest", err)
	}
}
