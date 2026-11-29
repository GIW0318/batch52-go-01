package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-net2-02"
)

var llmnrNow = time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)

func newLlmnrGuard(t *testing.T) *impl.LlmnrPoisonGuard {
	t.Helper()
	g := impl.NewLlmnrPoisonGuard(impl.GuardConfig{
		WindowCapacity: 8,
		LeaseTTL:       10 * time.Minute,
		TransitionTTL:  30 * time.Second,
	})
	g.SetNow(llmnrNow)
	return g
}

func learnName(t *testing.T, g *impl.LlmnrPoisonGuard, name, address, holder, subnet string) {
	t.Helper()
	record := impl.Ownership{Name: name, Address: address, Holder: holder, Subnet: subnet}
	if err := g.Learn(record); err != nil {
		t.Fatalf("Learn(%s %s) failed: %v", name, address, err)
	}
}

func askName(t *testing.T, g *impl.LlmnrPoisonGuard, txn uint16, name, source, subnet, protocol string, at time.Time) {
	t.Helper()
	query := impl.Query{
		TransactionID: txn,
		Name:          name,
		SourceAddr:    source,
		SourceSubnet:  subnet,
		Protocol:      protocol,
		At:            at,
	}
	if err := g.ObserveQuery(query); err != nil {
		t.Fatalf("ObserveQuery(%s txn %d) failed: %v", name, txn, err)
	}
}

func answerName(txn uint16, name, address, source, subnet, protocol string, at time.Time) impl.Answer {
	return impl.Answer{
		TransactionID: txn,
		Name:          name,
		Address:       address,
		SourceAddr:    source,
		SourceSubnet:  subnet,
		Protocol:      protocol,
		At:            at,
	}
}

func TestLearnRejectsBlankOwnershipAndBadTrustLevel(t *testing.T) {
	g := newLlmnrGuard(t)

	if err := g.Learn(impl.Ownership{Name: "  ", Address: "10.0.0.5", Holder: "ws-1"}); !errors.Is(err, impl.ErrInvalidOwnership) {
		t.Fatalf("blank name error = %v, want ErrInvalidOwnership", err)
	}
	if err := g.Learn(impl.Ownership{Name: "printer", Address: "", Holder: "ws-1"}); !errors.Is(err, impl.ErrInvalidOwnership) {
		t.Fatalf("blank address error = %v, want ErrInvalidOwnership", err)
	}
	if err := g.Learn(impl.Ownership{Name: "printer", Address: "10.0.0.5", Holder: " "}); !errors.Is(err, impl.ErrInvalidOwnership) {
		t.Fatalf("blank holder error = %v, want ErrInvalidOwnership", err)
	}
	if err := g.Trust("10.9.9.9", impl.TrustLevel("admin"), time.Minute); !errors.Is(err, impl.ErrInvalidTrustLevel) {
		t.Fatalf("unknown trust level error = %v, want ErrInvalidTrustLevel", err)
	}
}

func TestLearnKeepsMultipleAddresses(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	learnName(t, g, "printer", "10.0.0.6", "ws-1", "10.0.0.0/24")

	addresses := g.Addresses("printer")
	if len(addresses) != 2 || addresses[0] != "10.0.0.5" || addresses[1] != "10.0.0.6" {
		t.Fatalf("Addresses(printer) = %v, want [10.0.0.5 10.0.0.6]", addresses)
	}
	owner, ok := g.Owner("printer")
	if !ok || owner.Holder != "ws-1" || owner.Subnet != "10.0.0.0/24" {
		t.Fatalf("Owner(printer) = %+v ok=%v, want holder ws-1", owner, ok)
	}
}

func TestObserveQueryRejectsInvalidTransaction(t *testing.T) {
	g := newLlmnrGuard(t)

	query := impl.Query{
		TransactionID: 0,
		Name:          "printer",
		SourceAddr:    "10.0.0.9",
		SourceSubnet:  "10.0.0.0/24",
		Protocol:      impl.ProtocolLLMNR,
		At:            llmnrNow,
	}
	if err := g.ObserveQuery(query); !errors.Is(err, impl.ErrInvalidTransaction) {
		t.Fatalf("zero transaction error = %v, want ErrInvalidTransaction", err)
	}
}

func TestObserveQueryRejectsUnsupportedProtocol(t *testing.T) {
	g := newLlmnrGuard(t)

	query := impl.Query{
		TransactionID: 7,
		Name:          "printer",
		SourceAddr:    "10.0.0.9",
		SourceSubnet:  "10.0.0.0/24",
		Protocol:      "mdns",
		At:            llmnrNow,
	}
	if err := g.ObserveQuery(query); !errors.Is(err, impl.ErrUnsupportedProtocol) {
		t.Fatalf("mdns query error = %v, want ErrUnsupportedProtocol", err)
	}
}

func TestObserveAnswerWithoutQueryIsSuspicious(t *testing.T) {
	g := newLlmnrGuard(t)

	verdict, err := g.ObserveAnswer(answerName(7, "printer", "10.0.0.5", "10.0.0.66", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if !verdict.Suspicious || verdict.Reason != "unmatched-transaction" {
		t.Fatalf("unpaired answer verdict = %+v, want suspicious unmatched-transaction", verdict)
	}
}

func TestObserveAnswerAcceptsRegisteredHolder(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 7, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	verdict, err := g.ObserveAnswer(answerName(7, "printer", "10.0.0.5", "10.0.0.5", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if verdict.Suspicious {
		t.Fatalf("registered answer flagged suspicious: %+v", verdict)
	}
	if verdict.Name != "printer" || verdict.Source != "10.0.0.5" {
		t.Fatalf("verdict identity = %+v, want printer from 10.0.0.5", verdict)
	}

	report, err := g.Report("printer")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.Suspicious != 0 || report.Legit != 1 || report.Action != "allow" {
		t.Fatalf("report = %+v, want 0 suspicious, 1 legit, allow", report)
	}
}

func TestTrustedResolverAnswerMarkedLegit(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	if err := g.Trust("10.9.9.9", impl.TrustResolver, time.Minute); err != nil {
		t.Fatalf("Trust failed: %v", err)
	}
	askName(t, g, 8, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	verdict, err := g.ObserveAnswer(answerName(8, "printer", "10.0.0.5", "10.9.9.9", "10.9.9.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if verdict.Suspicious {
		t.Fatalf("trusted resolver answer flagged suspicious: %+v", verdict)
	}
}

func TestObserveAnswerFlagsSubnetMismatch(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 9, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	verdict, err := g.ObserveAnswer(answerName(9, "printer", "10.0.0.5", "10.0.0.5", "10.5.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if !verdict.Suspicious || verdict.Reason != "subnet-mismatch" {
		t.Fatalf("foreign subnet verdict = %+v, want suspicious subnet-mismatch", verdict)
	}
}

func TestObserveAnswerFlagsUnownedAddress(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 10, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	verdict, err := g.ObserveAnswer(answerName(10, "printer", "10.0.0.77", "10.0.0.77", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if !verdict.Suspicious || verdict.Reason != "unowned-address" {
		t.Fatalf("unowned address verdict = %+v, want suspicious unowned-address", verdict)
	}
}

func TestObserveAnswerFlagsTransactionMismatch(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 11, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	verdict, err := g.ObserveAnswer(answerName(12, "printer", "10.0.0.5", "10.0.0.5", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if !verdict.Suspicious || verdict.Reason != "unmatched-transaction" {
		t.Fatalf("foreign transaction verdict = %+v, want suspicious unmatched-transaction", verdict)
	}
}

func TestExpiredOwnershipDowngradesToSuspicious(t *testing.T) {
	g := impl.NewLlmnrPoisonGuard(impl.GuardConfig{
		WindowCapacity: 8,
		LeaseTTL:       time.Minute,
		TransitionTTL:  30 * time.Second,
	})
	g.SetNow(llmnrNow)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 13, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	later := llmnrNow.Add(2 * time.Minute)
	g.SetNow(later)
	if removed := g.Expire(later); removed != 1 {
		t.Fatalf("Expire removed %d records, want 1", removed)
	}

	verdict, err := g.ObserveAnswer(answerName(13, "printer", "10.0.0.5", "10.0.0.5", "10.0.0.0/24", impl.ProtocolLLMNR, later))
	if err != nil {
		t.Fatalf("ObserveAnswer failed: %v", err)
	}
	if !verdict.Suspicious || verdict.Reason != "unowned-address" {
		t.Fatalf("expired ownership verdict = %+v, want suspicious unowned-address", verdict)
	}
}

func TestReportAggregatesSuspiciousSources(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")

	askName(t, g, 14, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)
	first, err := g.ObserveAnswer(answerName(14, "printer", "10.0.0.77", "10.0.0.77", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("first ObserveAnswer failed: %v", err)
	}
	askName(t, g, 15, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)
	second, err := g.ObserveAnswer(answerName(15, "printer", "10.0.0.88", "10.0.0.88", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("second ObserveAnswer failed: %v", err)
	}
	if !first.Suspicious || !second.Suspicious {
		t.Fatalf("expected both answers to be suspicious: %+v %+v", first, second)
	}

	report, err := g.Report("printer")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.Suspicious != 2 || report.Legit != 0 || report.Action != "block" {
		t.Fatalf("report counts = %+v, want 2 suspicious, 0 legit, block", report)
	}
	if len(report.Sources) != 2 || report.Sources[0] != "10.0.0.77" || report.Sources[1] != "10.0.0.88" {
		t.Fatalf("report sources = %v, want [10.0.0.77 10.0.0.88]", report.Sources)
	}
}

func TestObservationWindowIsBounded(t *testing.T) {
	g := impl.NewLlmnrPoisonGuard(impl.GuardConfig{
		WindowCapacity: 3,
		LeaseTTL:       10 * time.Minute,
		TransitionTTL:  30 * time.Second,
	})
	g.SetNow(llmnrNow)

	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("host-%d", i)
		askName(t, g, uint16(i+1), name, "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)
	}
	if got := g.WindowSize(); got != 3 {
		t.Fatalf("WindowSize = %d, want 3", got)
	}
	if _, err := g.Report("host-0"); !errors.Is(err, impl.ErrUnknownName) {
		t.Fatalf("evicted name report error = %v, want ErrUnknownName", err)
	}
	if _, err := g.Report("host-5"); err != nil {
		t.Fatalf("newest name report failed: %v", err)
	}
}

func TestSnapshotRestorePreservesOwnershipAndWindow(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 21, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewLlmnrPoisonGuard(impl.GuardConfig{
		WindowCapacity: 8,
		LeaseTTL:       10 * time.Minute,
		TransitionTTL:  30 * time.Second,
	})
	restored.SetNow(llmnrNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	addresses := restored.Addresses("printer")
	if len(addresses) != 1 || addresses[0] != "10.0.0.5" {
		t.Fatalf("restored addresses = %v, want [10.0.0.5]", addresses)
	}
	verdict, err := restored.ObserveAnswer(answerName(21, "printer", "10.0.0.5", "10.0.0.5", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow))
	if err != nil {
		t.Fatalf("ObserveAnswer after Restore failed: %v", err)
	}
	if verdict.Suspicious {
		t.Fatalf("pending query lost across Restore: %+v", verdict)
	}
}

func TestConcurrentObserveAnswersCountedExactly(t *testing.T) {
	g := newLlmnrGuard(t)
	learnName(t, g, "printer", "10.0.0.5", "ws-1", "10.0.0.0/24")
	askName(t, g, 1, "printer", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	suspicious := make(chan bool, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			answer := answerName(uint16(100+index), "printer", "10.0.0.9", "10.0.0.9", "10.0.0.0/24", impl.ProtocolLLMNR, llmnrNow)
			verdict, err := g.ObserveAnswer(answer)
			if err != nil {
				errs <- err
				return
			}
			suspicious <- verdict.Suspicious
		}(i)
	}
	wg.Wait()
	close(errs)
	close(suspicious)

	for err := range errs {
		t.Fatalf("concurrent ObserveAnswer error = %v", err)
	}
	for flagged := range suspicious {
		if !flagged {
			t.Fatal("answer without a matching query was treated as credible")
		}
	}

	report, err := g.Report("printer")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.Suspicious != workers {
		t.Fatalf("report suspicious = %d, want %d", report.Suspicious, workers)
	}
}
