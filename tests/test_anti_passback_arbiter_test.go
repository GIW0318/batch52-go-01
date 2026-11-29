package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-other-03"
)

var arbBase = time.Date(2026, 5, 11, 7, 0, 0, 0, time.UTC)

func arbZones() []impl.Zone {
	return []impl.Zone{
		{ID: "annex", Capacity: 5},
		{ID: "cage", Capacity: 1, EscortRequired: true},
		{ID: "lab", Capacity: 3, EscortRequired: true},
		{ID: "lobby", Capacity: 2},
	}
}

func newArbiter(t *testing.T) *impl.AntiPassbackArbiter {
	t.Helper()
	a := impl.NewAntiPassbackArbiter(impl.ArbiterConfig{DefaultMode: impl.ModeHard})
	a.SetNow(arbBase)
	if err := a.Load("acme", arbZones(), nil); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	return a
}

func swipe(t *testing.T, a *impl.AntiPassbackArbiter, eventID, card, zone, direction, status string) impl.Verdict {
	t.Helper()
	v, err := a.Swipe(impl.BadgeEvent{
		EventID:   eventID,
		Tenant:    "acme",
		CardID:    card,
		Zone:      zone,
		Direction: direction,
		Status:    status,
		At:        arbBase,
	})
	if err != nil {
		t.Fatalf("Swipe(%s %s %s %s) returned error: %v", eventID, card, zone, direction, err)
	}
	return v
}

func TestLoadRejectsDuplicateZones(t *testing.T) {
	a := impl.NewAntiPassbackArbiter(impl.ArbiterConfig{DefaultMode: impl.ModeHard})
	a.SetNow(arbBase)
	if err := a.Load("", arbZones(), nil); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if err := a.Load("acme", nil, nil); !errors.Is(err, impl.ErrInvalidZone) {
		t.Fatalf("no zones: got %v, want ErrInvalidZone", err)
	}
	if err := a.Load("acme", []impl.Zone{{ID: "lobby", Capacity: 2}, {ID: "lobby", Capacity: 3}}, nil); !errors.Is(err, impl.ErrDuplicateZone) {
		t.Fatalf("duplicate zone: got %v, want ErrDuplicateZone", err)
	}
	if err := a.Load("acme", []impl.Zone{{ID: " ", Capacity: 2}}, nil); !errors.Is(err, impl.ErrInvalidZone) {
		t.Fatalf("blank zone id: got %v, want ErrInvalidZone", err)
	}
	if err := a.Load("acme", []impl.Zone{{ID: "lobby", Capacity: -1}}, nil); !errors.Is(err, impl.ErrInvalidZone) {
		t.Fatalf("negative capacity: got %v, want ErrInvalidZone", err)
	}
	if err := a.Load("acme", arbZones(), []impl.Rule{{Zone: "lab", Mode: impl.ModeSoft}}); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	usage, err := a.Occupancy("lab")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Mode != impl.ModeSoft {
		t.Fatalf("lab mode = %q, want %q", usage.Mode, impl.ModeSoft)
	}
	if err := a.Load("acme", arbZones(), []impl.Rule{{Zone: "ghost", Mode: impl.ModeSoft}}); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("rule for unknown zone: got %v, want ErrUnknownZone", err)
	}
	if err := a.Load("acme", arbZones(), []impl.Rule{{Zone: "lab", Mode: "auto"}}); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("rule with unknown mode: got %v, want ErrInvalidMode", err)
	}
	if usage, err = a.Occupancy("lab"); err != nil || usage.Mode != impl.ModeSoft {
		t.Fatalf("rejected load changed the deck: %+v err=%v", usage, err)
	}
}

func TestLoadRejectsCapacityBelowUsage(t *testing.T) {
	a := newArbiter(t)
	swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	swipe(t, a, "ev-2", "card-2", "lobby", impl.DirectionIn, impl.CardActive)
	err := a.Load("acme", []impl.Zone{{ID: "annex", Capacity: 5}, {ID: "lobby", Capacity: 1}}, nil)
	if !errors.Is(err, impl.ErrCapacityBelowUsage) {
		t.Fatalf("shrink below usage: got %v, want ErrCapacityBelowUsage", err)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Capacity != 2 || usage.Count != 2 {
		t.Fatalf("lobby after rejected load = %+v, want capacity 2 and count 2", usage)
	}
}

func TestSwipeRejectsIncompleteEvent(t *testing.T) {
	a := newArbiter(t)
	if _, err := a.Swipe(impl.BadgeEvent{Tenant: "acme", CardID: "card-1", Zone: "lobby", Direction: impl.DirectionIn, Status: impl.CardActive}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank event id: got %v, want ErrInvalidEvent", err)
	}
	if _, err := a.Swipe(impl.BadgeEvent{EventID: "ev-1", Tenant: "acme", Zone: "lobby", Direction: impl.DirectionIn, Status: impl.CardActive}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank card id: got %v, want ErrInvalidEvent", err)
	}
	if _, err := a.Swipe(impl.BadgeEvent{EventID: "ev-1", Tenant: "globex", CardID: "card-1", Zone: "lobby", Direction: impl.DirectionIn, Status: impl.CardActive}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("foreign tenant: got %v, want ErrInvalidTenant", err)
	}
	if _, err := a.Swipe(impl.BadgeEvent{EventID: "ev-1", Tenant: "acme", CardID: "card-1", Zone: "ghost", Direction: impl.DirectionIn, Status: impl.CardActive}); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("unknown zone: got %v, want ErrUnknownZone", err)
	}
	if _, err := a.Swipe(impl.BadgeEvent{EventID: "ev-1", Tenant: "acme", CardID: "card-1", Zone: "lobby", Direction: "sideways", Status: impl.CardActive}); !errors.Is(err, impl.ErrInvalidDirection) {
		t.Fatalf("bad direction: got %v, want ErrInvalidDirection", err)
	}
	if _, err := a.Swipe(impl.BadgeEvent{EventID: "ev-1", Tenant: "acme", CardID: "card-1", Zone: "lobby", Direction: impl.DirectionIn, Status: "frozen"}); !errors.Is(err, impl.ErrInvalidCardStatus) {
		t.Fatalf("bad card status: got %v, want ErrInvalidCardStatus", err)
	}
}

func TestSwipeRejectsBlockedCard(t *testing.T) {
	a := newArbiter(t)
	blocked := swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardBlocked)
	if blocked.Allowed || blocked.Reason != impl.ReasonCardBlocked {
		t.Fatalf("blocked verdict = %+v, want denied as card_blocked", blocked)
	}
	lost := swipe(t, a, "ev-2", "card-1", "lobby", impl.DirectionIn, impl.CardLost)
	if lost.Allowed || lost.Reason != impl.ReasonCardBlocked {
		t.Fatalf("lost verdict = %+v, want denied as card_blocked", lost)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 0 {
		t.Fatalf("lobby count = %d, want 0", usage.Count)
	}
}

func TestEnterAndExitUpdatesOccupancy(t *testing.T) {
	a := newArbiter(t)
	in := swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	if !in.Allowed || in.Occupancy != 1 || in.Reason != "" {
		t.Fatalf("enter verdict = %+v, want allowed with occupancy 1", in)
	}
	zone, err := a.Where("card-1")
	if err != nil {
		t.Fatalf("Where returned error: %v", err)
	}
	if zone.ID != "lobby" {
		t.Fatalf("card located in %q, want lobby", zone.ID)
	}
	out := swipe(t, a, "ev-2", "card-1", "lobby", impl.DirectionOut, impl.CardActive)
	if !out.Allowed || out.Occupancy != 0 {
		t.Fatalf("exit verdict = %+v, want allowed with occupancy 0", out)
	}
	if _, err := a.Where("card-1"); !errors.Is(err, impl.ErrNotPresent) {
		t.Fatalf("Where after exit: got %v, want ErrNotPresent", err)
	}
	if _, err := a.Where("stranger"); !errors.Is(err, impl.ErrCardUnknown) {
		t.Fatalf("Where for unknown card: got %v, want ErrCardUnknown", err)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 0 || usage.Capacity != 2 || usage.Mode != impl.ModeHard {
		t.Fatalf("lobby usage = %+v, want count 0 capacity 2 hard mode", usage)
	}
}

func TestHardModeDeniesPassback(t *testing.T) {
	a := newArbiter(t)
	if v := swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("first entry denied: %+v", v)
	}
	second := swipe(t, a, "ev-2", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	if second.Allowed {
		t.Fatalf("hard mode allowed a passback: %+v", second)
	}
	if second.Reason != impl.ReasonPassback || !second.Violation {
		t.Fatalf("passback verdict = %+v, want reason passback with violation", second)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 1 {
		t.Fatalf("lobby count = %d, want 1", usage.Count)
	}
}

func TestSoftModeAllowsPassbackWithViolation(t *testing.T) {
	a := newArbiter(t)
	if err := a.SetMode("lobby", impl.ModeSoft); err != nil {
		t.Fatalf("SetMode returned error: %v", err)
	}
	if v := swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("first entry denied: %+v", v)
	}
	second := swipe(t, a, "ev-2", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	if !second.Allowed {
		t.Fatalf("soft mode denied a passback: %+v", second)
	}
	if !second.Violation {
		t.Fatalf("soft mode allowed a passback without recording a violation: %+v", second)
	}
	if err := a.SetMode("ghost", impl.ModeSoft); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("SetMode unknown zone: got %v, want ErrUnknownZone", err)
	}
	if err := a.SetMode("lobby", "auto"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("SetMode unknown mode: got %v, want ErrInvalidMode", err)
	}
}

func TestCapacityDeniesEntryAtLimit(t *testing.T) {
	a := newArbiter(t)
	swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	swipe(t, a, "ev-2", "card-2", "lobby", impl.DirectionIn, impl.CardActive)
	third := swipe(t, a, "ev-3", "card-3", "lobby", impl.DirectionIn, impl.CardActive)
	if third.Allowed || third.Reason != impl.ReasonZoneFull {
		t.Fatalf("third entry verdict = %+v, want denied as zone_full", third)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 2 {
		t.Fatalf("lobby count = %d, want 2", usage.Count)
	}
}

func TestExitWithoutEntryDenied(t *testing.T) {
	a := newArbiter(t)
	verdict := swipe(t, a, "ev-1", "card-9", "lobby", impl.DirectionOut, impl.CardActive)
	if verdict.Allowed || verdict.Reason != impl.ReasonNoEntry {
		t.Fatalf("exit without entry = %+v, want denied as no_entry", verdict)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 0 {
		t.Fatalf("lobby count = %d, want 0", usage.Count)
	}
}

func TestEscortRules(t *testing.T) {
	a := newArbiter(t)
	if v := swipe(t, a, "ev-1", "visitor-1", "lab", impl.DirectionIn, impl.CardActive); v.Allowed || v.Reason != impl.ReasonEscortRequired {
		t.Fatalf("unescorted entry = %+v, want escort_required", v)
	}
	permit, err := a.Grant("visitor-1", "lab", "escort-1", time.Hour)
	if err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if permit.CardID != "visitor-1" || permit.Zone != "lab" || permit.Escorter != "escort-1" {
		t.Fatalf("permit = %+v", permit)
	}
	if !permit.ExpiresAt.Equal(arbBase.Add(time.Hour)) {
		t.Fatalf("permit expiry = %v, want %v", permit.ExpiresAt, arbBase.Add(time.Hour))
	}
	if v := swipe(t, a, "ev-2", "visitor-1", "lab", impl.DirectionIn, impl.CardActive); v.Allowed || v.Reason != impl.ReasonEscortUnavailable {
		t.Fatalf("entry without escort inside = %+v, want escort_unavailable", v)
	}
	if v := swipe(t, a, "ev-3", "escort-1", "lab", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("named escort denied: %+v", v)
	}
	if v := swipe(t, a, "ev-4", "visitor-1", "lab", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("escorted entry denied: %+v", v)
	}
	usage, err := a.Occupancy("lab")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 2 {
		t.Fatalf("lab count = %d, want 2", usage.Count)
	}
	a.SetNow(arbBase.Add(2 * time.Hour))
	if _, err := a.Grant("visitor-2", "lab", "escort-1", time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	a.SetNow(arbBase.Add(5 * time.Hour))
	if v := swipe(t, a, "ev-5", "visitor-2", "lab", impl.DirectionIn, impl.CardActive); v.Allowed || v.Reason != impl.ReasonEscortExpired {
		t.Fatalf("expired permit = %+v, want escort_expired", v)
	}
	if _, err := a.Grant(" ", "lab", "escort-1", time.Hour); !errors.Is(err, impl.ErrInvalidPermit) {
		t.Fatalf("blank card in grant: got %v, want ErrInvalidPermit", err)
	}
	if _, err := a.Grant("visitor-3", "ghost", "escort-1", time.Hour); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("unknown zone in grant: got %v, want ErrUnknownZone", err)
	}
	if _, err := a.Grant("visitor-3", "lab", "escort-1", 0); !errors.Is(err, impl.ErrInvalidPermit) {
		t.Fatalf("non positive ttl in grant: got %v, want ErrInvalidPermit", err)
	}
}

func TestEvaluationOrderCapacityBeforeEscort(t *testing.T) {
	a := newArbiter(t)
	if _, err := a.Grant("visitor", "cage", "guard-1", time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if v := swipe(t, a, "ev-1", "guard-1", "cage", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("escort entry denied: %+v", v)
	}
	usage, err := a.Occupancy("cage")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 1 {
		t.Fatalf("cage count = %d, want 1", usage.Count)
	}
	visitor := swipe(t, a, "ev-2", "visitor", "cage", impl.DirectionIn, impl.CardActive)
	if visitor.Allowed || visitor.Reason != impl.ReasonZoneFull {
		t.Fatalf("visitor verdict = %+v, want zone_full before any escort verdict", visitor)
	}
}

func TestResetClearsLocation(t *testing.T) {
	a := newArbiter(t)
	swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	if err := a.Reset("card-1", " "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("reset without reason: got %v, want ErrInvalidReason", err)
	}
	if err := a.Reset("card-1", "manual release"); err != nil {
		t.Fatalf("Reset returned error: %v", err)
	}
	if _, err := a.Where("card-1"); !errors.Is(err, impl.ErrNotPresent) {
		t.Fatalf("Where after reset: got %v, want ErrNotPresent", err)
	}
	usage, err := a.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if usage.Count != 0 {
		t.Fatalf("lobby count = %d, want 0", usage.Count)
	}
	if err := a.Reset("card-1", "manual release"); !errors.Is(err, impl.ErrCardUnknown) {
		t.Fatalf("second reset: got %v, want ErrCardUnknown", err)
	}
	if v := swipe(t, a, "ev-2", "card-1", "lobby", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("entry after reset denied: %+v", v)
	}
}

func TestReconcileReportsDeltas(t *testing.T) {
	a := newArbiter(t)
	swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	swipe(t, a, "ev-2", "card-2", "lobby", impl.DirectionIn, impl.CardActive)
	swipe(t, a, "ev-3", "card-3", "annex", impl.DirectionIn, impl.CardActive)
	deltas, err := a.Reconcile(map[string]int{"lobby": 5, "annex": 1})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	if len(deltas) != 2 {
		t.Fatalf("delta count = %d, want 2 (%+v)", len(deltas), deltas)
	}
	if deltas[0].Zone != "annex" || deltas[0].Expected != 1 || deltas[0].Actual != 1 || deltas[0].Diff != 0 {
		t.Fatalf("annex delta = %+v, want 1/1/0", deltas[0])
	}
	if deltas[1].Zone != "lobby" || deltas[1].Expected != 2 || deltas[1].Actual != 5 || deltas[1].Diff != -3 {
		t.Fatalf("lobby delta = %+v, want 2/5/-3", deltas[1])
	}
	if _, err := a.Reconcile(map[string]int{"ghost": 1}); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("reconcile unknown zone: got %v, want ErrUnknownZone", err)
	}
}

func TestSweepExpiresPermits(t *testing.T) {
	a := newArbiter(t)
	if _, err := a.Grant("visitor-1", "lab", "escort-1", time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if _, err := a.Grant("visitor-2", "cage", "escort-1", time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	if n := a.Sweep(arbBase.Add(30 * time.Minute)); n != 0 {
		t.Fatalf("Sweep before expiry removed %d, want 0", n)
	}
	if n := a.Sweep(arbBase.Add(2 * time.Hour)); n != 2 {
		t.Fatalf("Sweep after expiry removed %d, want 2", n)
	}
	if n := a.Sweep(arbBase.Add(2 * time.Hour)); n != 0 {
		t.Fatalf("second Sweep removed %d, want 0", n)
	}
}

func TestSnapshotRestorePreservesState(t *testing.T) {
	a := newArbiter(t)
	swipe(t, a, "ev-1", "card-1", "lobby", impl.DirectionIn, impl.CardActive)
	swipe(t, a, "ev-2", "card-2", "annex", impl.DirectionIn, impl.CardActive)
	if _, err := a.Grant("visitor-1", "lab", "escort-1", time.Hour); err != nil {
		t.Fatalf("Grant returned error: %v", err)
	}
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	restored := impl.NewAntiPassbackArbiter(impl.ArbiterConfig{DefaultMode: impl.ModeHard})
	restored.SetNow(arbBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore returned error: %v", err)
	}
	lobby, err := restored.Occupancy("lobby")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if lobby.Count != 1 || lobby.Capacity != 2 {
		t.Fatalf("restored lobby = %+v, want count 1 capacity 2", lobby)
	}
	annex, err := restored.Occupancy("annex")
	if err != nil {
		t.Fatalf("Occupancy returned error: %v", err)
	}
	if annex.Count != 1 {
		t.Fatalf("restored annex count = %d, want 1", annex.Count)
	}
	zone, err := restored.Where("card-1")
	if err != nil {
		t.Fatalf("Where after restore returned error: %v", err)
	}
	if zone.ID != "lobby" {
		t.Fatalf("restored location = %q, want lobby", zone.ID)
	}
	if v := swipe(t, restored, "ev-3", "card-3", "annex", impl.DirectionIn, impl.CardActive); !v.Allowed {
		t.Fatalf("swipe after restore denied: %+v", v)
	}
	if err := restored.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore: got %v, want ErrBadSnapshot", err)
	}
	lobby, err = restored.Occupancy("lobby")
	if err != nil || lobby.Count != 1 {
		t.Fatalf("state was damaged by a rejected restore: %+v err=%v", lobby, err)
	}
}
