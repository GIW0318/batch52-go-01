package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln2-05"
)

type fakeSink struct {
	mu   sync.Mutex
	resp impl.Delivery
	msgs []impl.Message
	err  error
}

func (f *fakeSink) Deliver(msg impl.Message) (impl.Delivery, error) {
	f.mu.Lock()
	f.msgs = append(f.msgs, msg)
	f.mu.Unlock()
	if f.err != nil {
		return impl.Delivery{}, f.err
	}
	return f.resp, nil
}

func (f *fakeSink) last() impl.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.msgs) == 0 {
		return impl.Message{}
	}
	return f.msgs[len(f.msgs)-1]
}

func baseOptions() impl.Options {
	return impl.Options{MaxLineLength: 78, MaxPayloads: 4}
}

func newAuditor(t *testing.T, opts impl.Options) *impl.MailHeaderInjectionAuditor {
	t.Helper()
	a, err := impl.NewMailHeaderInjectionAuditor(opts)
	if err != nil {
		t.Fatalf("NewMailHeaderInjectionAuditor(%+v) failed: %v", opts, err)
	}
	return a
}

func registerContact(t *testing.T, a *impl.MailHeaderInjectionAuditor) {
	t.Helper()
	ep := impl.EntryPoint{ID: "contact", Field: "subject", Header: "Subject", Encoding: impl.EncodingRaw, MaxLength: 200}
	if err := a.RegisterEntry(ep); err != nil {
		t.Fatalf("RegisterEntry(contact) failed: %v", err)
	}
}

func baseline() impl.Parsed {
	return impl.Parsed{
		EnvelopeTo:  []string{"inbox@probe.internal"},
		Subject:     "hi",
		ContentType: "text/plain",
		HeaderCount: 1,
	}
}

func TestNewAuditorRejectsBadLineLimit(t *testing.T) {
	if _, err := impl.NewMailHeaderInjectionAuditor(impl.Options{MaxLineLength: 0, MaxPayloads: 4}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("MaxLineLength=0 error = %v, want ErrInvalidOptions", err)
	}
	if _, err := impl.NewMailHeaderInjectionAuditor(impl.Options{MaxLineLength: 78, MaxPayloads: 0}); !errors.Is(err, impl.ErrInvalidOptions) {
		t.Fatalf("MaxPayloads=0 error = %v, want ErrInvalidOptions", err)
	}
}

func TestRegisterEntryRejectsUnknownEncoding(t *testing.T) {
	a := newAuditor(t, baseOptions())
	ep := impl.EntryPoint{ID: "contact", Field: "subject", Header: "Subject", Encoding: "rot13", MaxLength: 200}
	if err := a.RegisterEntry(ep); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("unknown encoding error = %v, want ErrInvalidEntry", err)
	}
	empty := impl.EntryPoint{ID: "contact", Header: "Subject", Encoding: impl.EncodingRaw, MaxLength: 200}
	if err := a.RegisterEntry(empty); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("empty field error = %v, want ErrInvalidEntry", err)
	}
}

func TestAllowRecipientRejectsExternalDomain(t *testing.T) {
	a := newAuditor(t, baseOptions())
	if err := a.AllowRecipient("inbox@probe.internal"); err != nil {
		t.Fatalf("AllowRecipient(controlled) failed: %v", err)
	}
	if err := a.AllowRecipient("victim@example.com"); !errors.Is(err, impl.ErrExternalRecipient) {
		t.Fatalf("external recipient error = %v, want ErrExternalRecipient", err)
	}
}

func TestCraftRejectsUnknownKind(t *testing.T) {
	a := newAuditor(t, baseOptions())
	if _, err := a.Craft("bcc_append", "attacker@evil.example"); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidPayload", err)
	}
	p, err := a.Craft(impl.PayloadCRLF, "Bcc: attacker@evil.example")
	if err != nil {
		t.Fatalf("Craft(crlf) failed: %v", err)
	}
	if p.Kind != impl.PayloadCRLF || p.Value == "" {
		t.Fatalf("crafted payload = %+v, want kind crlf with a value", p)
	}
}

func TestVectorCoversAllPayloadKinds(t *testing.T) {
	a := newAuditor(t, baseOptions())
	registerContact(t, a)
	payloads, err := a.Vector("contact")
	if err != nil {
		t.Fatalf("Vector(contact) failed: %v", err)
	}
	if len(payloads) != 4 {
		t.Fatalf("Vector returned %d payloads, want 4", len(payloads))
	}
	want := []string{impl.PayloadCRLF, impl.PayloadFolded, impl.PayloadEncodedWord, impl.PayloadLongLine}
	for i, kind := range want {
		if payloads[i].Kind != kind {
			t.Fatalf("payload[%d] kind = %q, want %q", i, payloads[i].Kind, kind)
		}
		if payloads[i].EntryID != "contact" {
			t.Fatalf("payload[%d] entry = %q, want contact", i, payloads[i].EntryID)
		}
		if payloads[i].Value == "" {
			t.Fatalf("payload[%d] has an empty value", i)
		}
	}
}

func TestVectorRespectsPayloadCap(t *testing.T) {
	opts := baseOptions()
	opts.MaxPayloads = 2
	a := newAuditor(t, opts)
	registerContact(t, a)
	payloads, err := a.Vector("contact")
	if err != nil {
		t.Fatalf("Vector(contact) failed: %v", err)
	}
	if len(payloads) != 2 {
		t.Fatalf("Vector returned %d payloads, want the 2 payload cap", len(payloads))
	}
	if payloads[0].Kind != impl.PayloadCRLF || payloads[1].Kind != impl.PayloadFolded {
		t.Fatalf("capped payload kinds = %q,%q, want crlf,folded", payloads[0].Kind, payloads[1].Kind)
	}
}

func TestSubmitRequiresSink(t *testing.T) {
	a := newAuditor(t, baseOptions())
	registerContact(t, a)
	p := impl.Payload{ID: "contact-crlf", EntryID: "contact", Kind: impl.PayloadCRLF, Value: "\r\nBcc: attacker@evil.example"}
	if _, err := a.Submit(p); !errors.Is(err, impl.ErrMissingSink) {
		t.Fatalf("Submit without sink error = %v, want ErrMissingSink", err)
	}
}

func TestSubmitRejectsUnregisteredEntry(t *testing.T) {
	a := newAuditor(t, baseOptions())
	registerContact(t, a)
	if err := a.SetSink(&fakeSink{}); err != nil {
		t.Fatalf("SetSink failed: %v", err)
	}
	p := impl.Payload{ID: "ghost-crlf", EntryID: "ghost", Kind: impl.PayloadCRLF, Value: "\r\nBcc: x@probe.internal"}
	if _, err := a.Submit(p); !errors.Is(err, impl.ErrUnknownEntry) {
		t.Fatalf("Submit(ghost) error = %v, want ErrUnknownEntry", err)
	}
}

func TestParseUnfoldsContinuationLines(t *testing.T) {
	a := newAuditor(t, baseOptions())
	d := impl.Delivery{RawHeaders: "Subject: Hello\r\n World\r\nContent-Type: text/plain\r\n"}
	parsed, err := a.Parse(d)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if parsed.Subject != "Hello World" {
		t.Fatalf("Subject = %q, want the folded continuation unfolded", parsed.Subject)
	}
	if parsed.ContentType != "text/plain" {
		t.Fatalf("ContentType = %q, want text/plain", parsed.ContentType)
	}
	if parsed.HeaderCount != 2 {
		t.Fatalf("HeaderCount = %d, want 2", parsed.HeaderCount)
	}
}

func TestParseDecodesEncodedWords(t *testing.T) {
	a := newAuditor(t, baseOptions())
	d := impl.Delivery{RawHeaders: "Subject: =?UTF-8?B?5L2g5aW9?=\r\n"}
	parsed, err := a.Parse(d)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if parsed.Subject != "你好" {
		t.Fatalf("Subject = %q, want the decoded text 你好", parsed.Subject)
	}
}

func TestClassifyDetectsExtraRecipient(t *testing.T) {
	a := newAuditor(t, baseOptions())
	d := impl.Delivery{
		PayloadID:  "contact-crlf",
		Accepted:   true,
		EnvelopeTo: []string{"inbox@probe.internal", "attacker@evil.example"},
		RawHeaders: "Subject: hi\r\n",
		Baseline:   baseline(),
	}
	parsed, err := a.Parse(d)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	finding, err := a.Classify(d, parsed)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if finding.Kind != impl.FindingInjected {
		t.Fatalf("finding kind = %q, want %q", finding.Kind, impl.FindingInjected)
	}
	if len(finding.ExtraRecipients) != 1 || finding.ExtraRecipients[0] != "attacker@evil.example" {
		t.Fatalf("ExtraRecipients = %v, want [attacker@evil.example]", finding.ExtraRecipients)
	}
}

func TestClassifyDetectsSubjectRewrite(t *testing.T) {
	a := newAuditor(t, baseOptions())
	d := impl.Delivery{
		PayloadID:  "contact-folded",
		Accepted:   true,
		EnvelopeTo: []string{"inbox@probe.internal"},
		RawHeaders: "Subject: invoice-urgent\r\nX-Injected: 1\r\n",
		Baseline:   baseline(),
	}
	parsed, err := a.Parse(d)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	finding, err := a.Classify(d, parsed)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if finding.Kind != impl.FindingInjected {
		t.Fatalf("finding kind = %q, want %q for a rewritten subject", finding.Kind, impl.FindingInjected)
	}
	if len(finding.ExtraRecipients) != 0 {
		t.Fatalf("ExtraRecipients = %v, want none when only headers changed", finding.ExtraRecipients)
	}
}

func TestClassifyFilteredWhenPayloadStripped(t *testing.T) {
	a := newAuditor(t, baseOptions())
	d := impl.Delivery{
		PayloadID:  "contact-encoded",
		Accepted:   true,
		EnvelopeTo: []string{"inbox@probe.internal"},
		RawHeaders: "Subject: hi\r\n",
		Baseline:   baseline(),
	}
	parsed, err := a.Parse(d)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	finding, err := a.Classify(d, parsed)
	if err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	if finding.Kind != impl.FindingFiltered {
		t.Fatalf("finding kind = %q, want %q when the payload had no effect", finding.Kind, impl.FindingFiltered)
	}
}

func TestFindingsKeepLatestPerPayload(t *testing.T) {
	a := newAuditor(t, baseOptions())
	if _, err := a.Classify(impl.Delivery{PayloadID: "p1", Rejected: true, Baseline: baseline()}, impl.Parsed{}); err != nil {
		t.Fatalf("first Classify failed: %v", err)
	}
	filtered := impl.Delivery{
		PayloadID:  "p1",
		Accepted:   true,
		EnvelopeTo: []string{"inbox@probe.internal"},
		RawHeaders: "Subject: hi\r\n",
		Baseline:   baseline(),
	}
	parsed, err := a.Parse(filtered)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if _, err := a.Classify(filtered, parsed); err != nil {
		t.Fatalf("second Classify failed: %v", err)
	}
	findings := a.Findings()
	if len(findings) != 1 {
		t.Fatalf("Findings returned %d entries, want the latest one only", len(findings))
	}
	if findings[0].Kind != impl.FindingFiltered {
		t.Fatalf("latest finding kind = %q, want %q", findings[0].Kind, impl.FindingFiltered)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newAuditor(t, baseOptions())
	registerContact(t, a)
	sink := &fakeSink{resp: impl.Delivery{
		Accepted:   true,
		EnvelopeTo: []string{"inbox@probe.internal", "attacker@evil.example"},
		RawHeaders: "Subject: hi\r\n",
		Baseline:   baseline(),
	}}
	if err := a.SetSink(sink); err != nil {
		t.Fatalf("SetSink failed: %v", err)
	}
	payloads, err := a.Vector("contact")
	if err != nil {
		t.Fatalf("Vector failed: %v", err)
	}
	delivery, err := a.Submit(payloads[0])
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	parsed, err := a.Parse(delivery)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if _, err := a.Classify(delivery, parsed); err != nil {
		t.Fatalf("Classify failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAuditor(t, baseOptions())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	findings := restored.Findings()
	if len(findings) != 1 {
		t.Fatalf("restored findings = %d, want 1", len(findings))
	}
	if findings[0].Kind != impl.FindingInjected {
		t.Fatalf("restored finding kind = %q, want %q", findings[0].Kind, impl.FindingInjected)
	}
	if len(findings[0].ExtraRecipients) != 1 || findings[0].ExtraRecipients[0] != "attacker@evil.example" {
		t.Fatalf("restored extra recipients = %v, want the attacker address", findings[0].ExtraRecipients)
	}
}
