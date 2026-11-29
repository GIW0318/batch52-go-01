package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-safety-net-02"
)

const (
	gateQueryName = "www.example.com"
	gateZone      = "example.com"
)

func gateQuestion() impl.Question {
	return impl.Question{Name: gateQueryName, QType: "A"}
}

func gateAnswerWith(records ...impl.RR) impl.Response {
	return impl.Response{
		Question: gateQuestion(),
		Rcode:    impl.RcodeNoError,
		Answer:   records,
	}
}

func gateFixture(t *testing.T) *impl.BailiwickGate {
	t.Helper()
	g := impl.NewBailiwickGate()
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 4, MaxRecords: 8, MaxTTL: 300}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	return g
}

func TestBeginRejectsInvalidQuestion(t *testing.T) {
	g := impl.NewBailiwickGate()

	if _, err := g.Begin(impl.Question{Name: "com", QType: "A"}); !errors.Is(err, impl.ErrInvalidQuestion) {
		t.Fatalf("single label question error = %v, want ErrInvalidQuestion", err)
	}
	if _, err := g.Begin(impl.Question{Name: gateQueryName, QType: " "}); !errors.Is(err, impl.ErrInvalidQuestion) {
		t.Fatalf("blank qtype error = %v, want ErrInvalidQuestion", err)
	}
	if _, err := g.Begin(impl.Question{Name: "   ", QType: "A"}); !errors.Is(err, impl.ErrInvalidQuestion) {
		t.Fatalf("blank name error = %v, want ErrInvalidQuestion", err)
	}
}

func TestBeginNormalizesAndDerivesZone(t *testing.T) {
	g := impl.NewBailiwickGate()

	ex, err := g.Begin(impl.Question{Name: "WWW.Example.COM.", QType: "a"})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if ex.ID == "" {
		t.Fatal("exchange id is empty")
	}
	if ex.Query.Name != gateQueryName || ex.Query.QType != "A" {
		t.Fatalf("normalized query = %+v, want %s/A", ex.Query, gateQueryName)
	}
	if ex.Zone != gateZone {
		t.Fatalf("derived zone = %q, want %q", ex.Zone, gateZone)
	}
	if ex.Depth != 0 {
		t.Fatalf("initial depth = %d, want 0", ex.Depth)
	}
	if g.Depth() != 0 {
		t.Fatalf("Depth() = %d, want 0", g.Depth())
	}
}

func TestAnswerRejectsOutOfZoneOwner(t *testing.T) {
	g := gateFixture(t)

	msg := gateAnswerWith(impl.RR{Name: "www.example.net", Type: "A", TTL: 60, Data: "203.0.113.9"})
	if _, err := g.Answer(msg); !errors.Is(err, impl.ErrOutOfBailiwick) {
		t.Fatalf("out of zone owner error = %v, want ErrOutOfBailiwick", err)
	}
	if got := g.CachedCount(); got != 0 {
		t.Fatalf("CachedCount after rejection = %d, want 0", got)
	}
}

func TestAnswerAcceptsInZoneRecordsAndCachesOnCommit(t *testing.T) {
	g := gateFixture(t)

	msg := gateAnswerWith(impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.10"})
	decision, err := g.Answer(msg)
	if err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if !decision.Accepted || decision.Cached || decision.Reason != impl.ReasonAccepted {
		t.Fatalf("decision = %+v, want accepted and not cached", decision)
	}
	if len(decision.Records) != 1 || decision.Records[0].Data != "203.0.113.10" {
		t.Fatalf("accepted records = %+v", decision.Records)
	}
	if got := g.CachedCount(); got != 0 {
		t.Fatalf("CachedCount before Commit = %d, want 0", got)
	}

	records, err := g.Commit()
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if len(records.Answer) != 1 || records.Answer[0].Data != "203.0.113.10" {
		t.Fatalf("committed answer = %+v", records.Answer)
	}
	if got := g.CachedCount(); got != 1 {
		t.Fatalf("CachedCount after Commit = %d, want 1", got)
	}
	stored, ok := g.Cached(gateQueryName, "A")
	if !ok || len(stored.Records) != 1 || stored.Records[0].Data != "203.0.113.10" {
		t.Fatalf("cached conclusion = %+v ok=%v", stored, ok)
	}
}

func TestAnswerRejectsQuestionMismatch(t *testing.T) {
	g := gateFixture(t)

	otherName := gateAnswerWith(impl.RR{Name: "www.example.com", Type: "A", TTL: 60, Data: "203.0.113.11"})
	otherName.Question = impl.Question{Name: "api.example.com", QType: "A"}
	if _, err := g.Answer(otherName); !errors.Is(err, impl.ErrQuestionMismatch) {
		t.Fatalf("name mismatch error = %v, want ErrQuestionMismatch", err)
	}

	otherType := gateAnswerWith(impl.RR{Name: "www.example.com", Type: "A", TTL: 60, Data: "203.0.113.11"})
	otherType.Question = impl.Question{Name: gateQueryName, QType: "AAAA"}
	if _, err := g.Answer(otherType); !errors.Is(err, impl.ErrQuestionMismatch) {
		t.Fatalf("type mismatch error = %v, want ErrQuestionMismatch", err)
	}
}

func TestReferralDropsOutOfZoneAuthority(t *testing.T) {
	g := gateFixture(t)

	msg := impl.Response{
		Question: gateQuestion(),
		Rcode:    impl.RcodeNoError,
		Authority: []impl.RR{
			{Name: gateZone, Type: "NS", TTL: 3600, Data: "ns1.example.com"},
			{Name: "example.net", Type: "NS", TTL: 3600, Data: "ns1.example.net"},
		},
	}
	decision, err := g.Referral("198.51.100.7", msg)
	if err != nil {
		t.Fatalf("Referral failed: %v", err)
	}
	if !decision.Accepted || len(decision.Records) != 1 {
		t.Fatalf("referral decision = %+v, want one accepted NS", decision)
	}
	if decision.Records[0].Data != "ns1.example.com" {
		t.Fatalf("accepted NS = %+v, want ns1.example.com", decision.Records[0])
	}
	if decision.Dropped != 1 {
		t.Fatalf("dropped = %d, want 1", decision.Dropped)
	}
}

func TestFollowRejectsOutOfBailiwickTarget(t *testing.T) {
	g := gateFixture(t)

	if err := g.Follow("cdn.example.net"); !errors.Is(err, impl.ErrOutOfBailiwick) {
		t.Fatalf("out of bailiwick follow error = %v, want ErrOutOfBailiwick", err)
	}
	if err := g.Follow("example.net"); !errors.Is(err, impl.ErrOutOfBailiwick) {
		t.Fatalf("parent zone follow error = %v, want ErrOutOfBailiwick", err)
	}
	if g.Depth() != 0 {
		t.Fatalf("Depth after rejected follow = %d, want 0", g.Depth())
	}
}

func TestFollowAdvancesDepthWithinZone(t *testing.T) {
	g := gateFixture(t)

	if err := g.Follow("api.example.com"); err != nil {
		t.Fatalf("Follow(api.example.com) failed: %v", err)
	}
	if g.Depth() != 1 {
		t.Fatalf("Depth = %d, want 1", g.Depth())
	}
	if err := g.Follow("cdn.example.com"); err != nil {
		t.Fatalf("Follow(cdn.example.com) failed: %v", err)
	}
	if g.Depth() != 2 {
		t.Fatalf("Depth = %d, want 2", g.Depth())
	}
	trace, err := g.Explain()
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if trace.Zone != gateZone || trace.Depth != 2 || len(trace.Steps) < 2 {
		t.Fatalf("trace = %+v, want zone %q depth 2 with steps", trace, gateZone)
	}
}

func TestFollowEnforcesChainLimit(t *testing.T) {
	g := impl.NewBailiwickGate()
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 2, MaxRecords: 8, MaxTTL: 300}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := g.Follow("a.example.com"); err != nil {
		t.Fatalf("first follow failed: %v", err)
	}
	if err := g.Follow("b.example.com"); err != nil {
		t.Fatalf("second follow failed: %v", err)
	}
	if err := g.Follow("c.example.com"); !errors.Is(err, impl.ErrChainTooLong) {
		t.Fatalf("third follow error = %v, want ErrChainTooLong", err)
	}
	if g.Depth() != 2 {
		t.Fatalf("Depth after rejected hop = %d, want 2", g.Depth())
	}
}

func TestDuplicateAnswerConsistency(t *testing.T) {
	g := gateFixture(t)
	msg := gateAnswerWith(impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.10"})
	if _, err := g.Answer(msg); err != nil {
		t.Fatalf("first Answer failed: %v", err)
	}
	if _, err := g.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("second Begin failed: %v", err)
	}
	repeat, err := g.Answer(msg)
	if err != nil {
		t.Fatalf("repeated Answer failed: %v", err)
	}
	if repeat.Accepted || !repeat.Cached || repeat.Reason != impl.ReasonDuplicate {
		t.Fatalf("repeat decision = %+v, want cached duplicate", repeat)
	}

	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("third Begin failed: %v", err)
	}
	conflict := gateAnswerWith(impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.99"})
	if _, err := g.Answer(conflict); !errors.Is(err, impl.ErrInconsistentAnswer) {
		t.Fatalf("conflicting answer error = %v, want ErrInconsistentAnswer", err)
	}
	if got := g.CachedCount(); got != 1 {
		t.Fatalf("CachedCount = %d, want 1", got)
	}
}

func TestRejectBlocksFurtherResponses(t *testing.T) {
	g := gateFixture(t)

	if err := g.Reject("operator_hold"); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}
	msg := gateAnswerWith(impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.12"})
	if _, err := g.Answer(msg); !errors.Is(err, impl.ErrExchangeRejected) {
		t.Fatalf("Answer after Reject error = %v, want ErrExchangeRejected", err)
	}
	if _, err := g.Referral("198.51.100.7", impl.Response{Question: gateQuestion()}); !errors.Is(err, impl.ErrExchangeRejected) {
		t.Fatalf("Referral after Reject error = %v, want ErrExchangeRejected", err)
	}
	trace, err := g.Explain()
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if !trace.Rejected || trace.Reason != "operator_hold" {
		t.Fatalf("trace = %+v, want rejected with operator_hold", trace)
	}
}

func TestCommitRequiresAcceptedRecords(t *testing.T) {
	g := impl.NewBailiwickGate()

	if _, err := g.Commit(); !errors.Is(err, impl.ErrNoExchange) {
		t.Fatalf("Commit without exchange error = %v, want ErrNoExchange", err)
	}
	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if _, err := g.Commit(); !errors.Is(err, impl.ErrNotCommitted) {
		t.Fatalf("Commit without records error = %v, want ErrNotCommitted", err)
	}
}

func TestSetLimitsRejectsNonPositive(t *testing.T) {
	g := impl.NewBailiwickGate()

	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 0, MaxRecords: 8, MaxTTL: 300}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero chain limit error = %v, want ErrInvalidLimits", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 4, MaxRecords: -1, MaxTTL: 300}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("negative record limit error = %v, want ErrInvalidLimits", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 4, MaxRecords: 8, MaxTTL: 0}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("zero ttl limit error = %v, want ErrInvalidLimits", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 4, MaxRecords: 8, MaxTTL: 300}); err != nil {
		t.Fatalf("valid SetLimits failed: %v", err)
	}
}

func TestAnswerEnforcesRecordLimitAndClampsTTL(t *testing.T) {
	g := impl.NewBailiwickGate()
	if err := g.SetLimits(impl.Limits{MaxCNAMEChain: 4, MaxRecords: 2, MaxTTL: 30}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Begin(gateQuestion()); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	tooMany := gateAnswerWith(
		impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.1"},
		impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.2"},
		impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.3"},
	)
	if _, err := g.Answer(tooMany); !errors.Is(err, impl.ErrTooManyRecords) {
		t.Fatalf("oversized answer error = %v, want ErrTooManyRecords", err)
	}

	clamped := gateAnswerWith(impl.RR{Name: gateQueryName, Type: "A", TTL: 600, Data: "203.0.113.4"})
	decision, err := g.Answer(clamped)
	if err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if len(decision.Records) != 1 || decision.Records[0].TTL != 30 {
		t.Fatalf("records = %+v, want a single record clamped to TTL 30", decision.Records)
	}
}

func TestSnapshotRestorePreservesCacheAndChain(t *testing.T) {
	g := gateFixture(t)

	msg := gateAnswerWith(
		impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.20"},
		impl.RR{Name: gateQueryName, Type: "A", TTL: 60, Data: "203.0.113.21"},
	)
	if _, err := g.Answer(msg); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if _, err := g.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if err := g.Follow("api.example.com"); err != nil {
		t.Fatalf("Follow failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewBailiwickGate()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.CachedCount(); got != 1 {
		t.Fatalf("restored CachedCount = %d, want 1", got)
	}
	stored, ok := restored.Cached(gateQueryName, "A")
	if !ok || len(stored.Records) != 2 || stored.Records[1].Data != "203.0.113.21" {
		t.Fatalf("restored conclusion = %+v ok=%v", stored, ok)
	}
	if restored.Depth() != 1 {
		t.Fatalf("restored Depth = %d, want 1", restored.Depth())
	}
	trace, err := restored.Explain()
	if err != nil {
		t.Fatalf("Explain after Restore failed: %v", err)
	}
	if trace.Zone != gateZone {
		t.Fatalf("restored zone = %q, want %q", trace.Zone, gateZone)
	}
	records, err := restored.Commit()
	if err != nil {
		t.Fatalf("Commit after Restore failed: %v", err)
	}
	if len(records.Answer) != 2 {
		t.Fatalf("re-committed answer = %+v, want 2 records", records.Answer)
	}
}
