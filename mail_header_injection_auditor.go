package task

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidOptions    = errors.New("invalid auditor options")
	ErrInvalidEntry      = errors.New("invalid entry point")
	ErrUnknownEntry      = errors.New("entry point is not registered")
	ErrExternalRecipient = errors.New("recipient is outside the controlled inbox")
	ErrMissingSink       = errors.New("delivery sink is not configured")
	ErrInvalidPayload    = errors.New("invalid payload kind")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Entry point encodings.
const (
	EncodingRaw             = "raw"
	EncodingQuotedPrintable = "quoted_printable"
	EncodingBase64          = "base64"
	EncodingEncodedWord     = "encoded_word"
)

// Payload kinds produced by Vector and Craft.
const (
	PayloadCRLF        = "crlf"
	PayloadFolded      = "folded"
	PayloadEncodedWord = "encoded_word"
	PayloadLongLine    = "long_line"
)

// Finding kinds reported by Classify.
const (
	FindingInjected     = "injected"
	FindingFiltered     = "filtered"
	FindingRejected     = "rejected"
	FindingDisplaySpoof = "display_spoof"
	FindingUndetermined = "undetermined"
)

const snapshotVersion = 1

// Options configures payload generation.
type Options struct {
	MaxLineLength int
	MaxPayloads   int
}

// EntryPoint is one form entry that lands in a mail header.
type EntryPoint struct {
	ID        string
	Field     string
	Header    string
	Encoding  string
	MaxLength int
}

// Payload is one candidate injection value.
type Payload struct {
	ID      string
	EntryID string
	Kind    string
	Value   string
}

// Message is the submission handed to the delivery sink.
type Message struct {
	EntryID  string
	From     string
	To       []string
	Header   string
	Value    string
	Encoding string
}

// Delivery is what the sink actually delivered.
type Delivery struct {
	PayloadID   string
	EntryID     string
	Accepted    bool
	Rejected    bool
	EnvelopeTo  []string
	Headers     map[string][]string
	RawHeaders  string
	DisplayName string
	Error       string
	Baseline    Parsed
}

// Parsed is the unfolded and decoded view of one delivery.
type Parsed struct {
	EnvelopeTo  []string
	Subject     string
	ContentType string
	DisplayName string
	HeaderCount int
}

// Finding is the classification of one payload.
type Finding struct {
	PayloadID       string
	EntryID         string
	Kind            string
	ExtraRecipients []string
	Detail          string
}

// Sink delivers one controlled message and reports what really left the gateway.
type Sink interface {
	Deliver(msg Message) (Delivery, error)
}

// MailHeaderInjectionAuditor probes mail entry points for header injection.
type MailHeaderInjectionAuditor struct {
	mu sync.RWMutex

	maxLineLength int
	maxPayloads   int
	sink          Sink
	entries       map[string]EntryPoint
	order         []string
	payloads      map[string]Payload
	recipients    map[string]bool
	findings      map[string]Finding
	orderFound    []string
	submitted     map[string]bool
}

// NewMailHeaderInjectionAuditor validates the options and returns an empty auditor.
func NewMailHeaderInjectionAuditor(opts Options) (*MailHeaderInjectionAuditor, error) {
	if opts.MaxLineLength <= 0 || opts.MaxPayloads <= 0 {
		return nil, ErrInvalidOptions
	}
	return &MailHeaderInjectionAuditor{
		maxLineLength: opts.MaxLineLength,
		maxPayloads:   opts.MaxPayloads,
		entries:       make(map[string]EntryPoint),
		payloads:      make(map[string]Payload),
		recipients:    make(map[string]bool),
		findings:      make(map[string]Finding),
		submitted:     make(map[string]bool),
	}, nil
}

// SetSink installs the controlled delivery sink.
func (a *MailHeaderInjectionAuditor) SetSink(s Sink) error {
	if s == nil {
		return ErrMissingSink
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sink = s
	return nil
}

// RegisterEntry registers one controllable entry point.
func (a *MailHeaderInjectionAuditor) RegisterEntry(ep EntryPoint) error {
	ep.ID = strings.TrimSpace(ep.ID)
	ep.Field = strings.TrimSpace(ep.Field)
	ep.Header = strings.TrimSpace(ep.Header)
	ep.Encoding = strings.TrimSpace(ep.Encoding)
	if ep.ID == "" || ep.Field == "" || ep.Header == "" || !validEncoding(ep.Encoding) {
		return ErrInvalidEntry
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.entries[ep.ID]; !exists {
		a.order = append(a.order, ep.ID)
	}
	a.entries[ep.ID] = ep
	return nil
}

// AllowRecipient registers one controlled inbox address.
func (a *MailHeaderInjectionAuditor) AllowRecipient(addr string) error {
	addr = strings.TrimSpace(addr)
	if !isControlledRecipient(addr) {
		return ErrExternalRecipient
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.recipients[normalizeAddress(addr)] = true
	return nil
}

// Vector builds the candidate payloads of one entry point.
func (a *MailHeaderInjectionAuditor) Vector(entryID string) ([]Payload, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	ep, ok := a.entries[entryID]
	if !ok {
		return nil, ErrUnknownEntry
	}

	kinds := []string{PayloadCRLF, PayloadFolded, PayloadEncodedWord, PayloadLongLine}
	if len(kinds) > a.maxPayloads {
		kinds = kinds[:a.maxPayloads]
	}
	out := make([]Payload, 0, len(kinds))
	for _, kind := range kinds {
		p, err := a.craftLocked(kind, defaultInjection(kind))
		if err != nil {
			return nil, err
		}
		p.ID = ep.ID + "-" + kind
		p.EntryID = ep.ID
		a.payloads[payloadKey(p.EntryID, p.ID)] = p
		out = append(out, p)
	}
	return out, nil
}

// Craft builds one payload of the given kind.
func (a *MailHeaderInjectionAuditor) Craft(kind, injected string) (Payload, error) {
	if !validPayloadKind(kind) {
		return Payload{}, ErrInvalidPayload
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.craftLocked(kind, injected)
	if err != nil {
		return Payload{}, err
	}
	a.payloads[payloadKey(p.EntryID, p.ID)] = p
	return p, nil
}

// Submit sends one payload through the registered entry point.
func (a *MailHeaderInjectionAuditor) Submit(p Payload) (Delivery, error) {
	if !validPayloadKind(p.Kind) {
		return Delivery{}, ErrInvalidPayload
	}

	a.mu.Lock()
	if a.sink == nil {
		a.mu.Unlock()
		return Delivery{}, ErrMissingSink
	}
	ep, ok := a.entries[p.EntryID]
	if !ok {
		a.mu.Unlock()
		return Delivery{}, ErrUnknownEntry
	}
	if p.ID == "" {
		p.ID = generatedPayloadID(ep.ID, p.Kind, p.Value)
	}
	submitKey := submissionKey(ep.ID, p.ID)
	if !a.submitted[submitKey] {
		if len(a.submitted) >= a.maxPayloads {
			a.mu.Unlock()
			return Delivery{}, fmt.Errorf("%w: maximum payload budget exceeded", ErrInvalidPayload)
		}
		a.submitted[submitKey] = true
	}
	a.payloads[payloadKey(ep.ID, p.ID)] = p
	msg := Message{
		EntryID:  ep.ID,
		From:     "auditor@probe.internal",
		To:       a.allowedRecipientsLocked(),
		Header:   ep.Header,
		Value:    p.Value,
		Encoding: ep.Encoding,
	}
	sink := a.sink
	a.mu.Unlock()

	d, err := sink.Deliver(msg)
	if d.PayloadID == "" {
		d.PayloadID = p.ID
	}
	if d.EntryID == "" {
		d.EntryID = ep.ID
	}
	if err != nil {
		if d.Error == "" {
			d.Error = err.Error()
		}
		return d, err
	}
	return d, nil
}

// Parse unfolds and decodes the delivered headers.
func (a *MailHeaderInjectionAuditor) Parse(d Delivery) (Parsed, error) {
	headers := parseDeliveryHeaders(d)

	subject := decodeHeaderValue(firstHeader(headers.values, "subject"))
	contentType := decodeHeaderValue(firstHeader(headers.values, "content-type"))
	displayName := ""
	for _, name := range []string{"from", "sender", "reply-to"} {
		if value := firstHeader(headers.values, name); value != "" {
			displayName = displayNameFromHeader(value)
			if displayName != "" {
				break
			}
		}
	}
	if displayName == "" {
		displayName = strings.TrimSpace(d.DisplayName)
	}

	return Parsed{
		EnvelopeTo:  cleanAddresses(d.EnvelopeTo),
		Subject:     subject,
		ContentType: contentType,
		DisplayName: displayName,
		HeaderCount: headers.count,
	}, nil
}

// Classify compares the parsed delivery with the expected baseline.
func (a *MailHeaderInjectionAuditor) Classify(d Delivery, p Parsed) (Finding, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	registered, found := a.findPayloadLocked(d.EntryID, d.PayloadID)
	entryID := strings.TrimSpace(d.EntryID)
	kind := ""
	if found {
		if entryID == "" {
			entryID = registered.EntryID
		}
		kind = registered.Kind
	} else {
		inferredEntry, inferredKind := inferPayloadIdentity(d.PayloadID)
		if entryID == "" {
			entryID = inferredEntry
		}
		kind = inferredKind
	}

	finding := Finding{
		PayloadID: d.PayloadID,
		EntryID:   entryID,
		Kind:      kind,
	}

	// A gateway failure can echo the original headers. That echo is diagnostic
	// text, not evidence that the gateway accepted or changed a message.
	if d.Error != "" && (!d.Accepted || len(cleanAddresses(d.EnvelopeTo)) == 0) {
		finding.Kind = FindingUndetermined
		finding.Detail = "gateway delivery failed; echoed headers were not treated as delivery evidence"
		a.rememberFindingLocked(finding)
		return finding, nil
	}
	if d.Rejected || !d.Accepted {
		finding.Kind = FindingRejected
		finding.Detail = "the delivery path rejected the payload"
		a.rememberFindingLocked(finding)
		return finding, nil
	}

	baseline := d.Baseline
	if isZeroParsed(baseline) {
		baseline = a.fallbackBaselineLocked(p)
	}

	actualEnvelope := cleanAddresses(p.EnvelopeTo)
	if len(actualEnvelope) == 0 {
		actualEnvelope = cleanAddresses(d.EnvelopeTo)
	}
	extra := extraRecipients(baseline.EnvelopeTo, actualEnvelope)
	if len(extra) != 0 {
		finding.Kind = FindingInjected
		finding.ExtraRecipients = extra
		finding.Detail = "the actual envelope contains recipients beyond the baseline"
		a.rememberFindingLocked(finding)
		return finding, nil
	}

	actualContentType := p.ContentType
	if actualContentType == "" {
		actualContentType = baseline.ContentType
	}
	subjectChanged := p.Subject != baseline.Subject
	contentTypeChanged := actualContentType != baseline.ContentType
	headerCountChanged := p.HeaderCount != baseline.HeaderCount
	if subjectChanged || contentTypeChanged || headerCountChanged {
		finding.Kind = FindingInjected
		finding.Detail = changedHeaderDetail(subjectChanged, contentTypeChanged, headerCountChanged)
		a.rememberFindingLocked(finding)
		return finding, nil
	}

	displayChanged := p.DisplayName != baseline.DisplayName
	if displayChanged {
		if a.encodedDisplayChangeLocked(entryID, found, registered, d.RawHeaders) {
			finding.Kind = FindingDisplaySpoof
			finding.Detail = "the encoded payload changed only the display name"
		} else {
			finding.Kind = FindingInjected
			finding.Detail = "the delivered display name differs from the baseline"
		}
		a.rememberFindingLocked(finding)
		return finding, nil
	}

	finding.Kind = FindingFiltered
	finding.Detail = "the delivery was accepted without a header or envelope change"
	a.rememberFindingLocked(finding)
	return finding, nil
}

// Findings returns the latest finding per payload in payload order.
func (a *MailHeaderInjectionAuditor) Findings() []Finding {
	a.mu.RLock()
	defer a.mu.RUnlock()

	out := make([]Finding, 0, len(a.findings))
	for _, finding := range a.findings {
		finding.ExtraRecipients = append([]string(nil), finding.ExtraRecipients...)
		out = append(out, finding)
	}
	sortFindings(out)
	return out
}

// Snapshot serializes entries, payloads, recipients and findings.
func (a *MailHeaderInjectionAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	snapshot := auditorSnapshot{
		Version:       snapshotVersion,
		MaxLineLength: a.maxLineLength,
		MaxPayloads:   a.maxPayloads,
		Entries:       make([]EntryPoint, 0, len(a.order)),
		Payloads:      make([]Payload, 0, len(a.payloads)),
		Recipients:    make([]string, 0, len(a.recipients)),
		Findings:      make([]Finding, 0, len(a.findings)),
		Submitted:     make([]string, 0, len(a.submitted)),
	}
	for _, id := range a.order {
		if ep, ok := a.entries[id]; ok {
			snapshot.Entries = append(snapshot.Entries, ep)
		}
	}

	payloadKeys := make([]string, 0, len(a.payloads))
	for key := range a.payloads {
		payloadKeys = append(payloadKeys, key)
	}
	sort.Strings(payloadKeys)
	for _, key := range payloadKeys {
		snapshot.Payloads = append(snapshot.Payloads, a.payloads[key])
	}

	for recipient := range a.recipients {
		snapshot.Recipients = append(snapshot.Recipients, recipient)
	}
	sort.Strings(snapshot.Recipients)

	for _, finding := range a.findings {
		finding.ExtraRecipients = append([]string(nil), finding.ExtraRecipients...)
		snapshot.Findings = append(snapshot.Findings, finding)
	}
	sortFindings(snapshot.Findings)

	for key := range a.submitted {
		snapshot.Submitted = append(snapshot.Submitted, key)
	}
	sort.Strings(snapshot.Submitted)

	return json.Marshal(snapshot)
}

// Restore replaces the auditor state from a snapshot payload.
func (a *MailHeaderInjectionAuditor) Restore(data []byte) error {
	var snapshot auditorSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != snapshotVersion ||
		snapshot.MaxLineLength <= 0 || snapshot.MaxPayloads <= 0 {
		return ErrBadSnapshot
	}

	entries := make(map[string]EntryPoint, len(snapshot.Entries))
	order := make([]string, 0, len(snapshot.Entries))
	for _, ep := range snapshot.Entries {
		ep.ID = strings.TrimSpace(ep.ID)
		ep.Field = strings.TrimSpace(ep.Field)
		ep.Header = strings.TrimSpace(ep.Header)
		ep.Encoding = strings.TrimSpace(ep.Encoding)
		if ep.ID == "" || ep.Field == "" || ep.Header == "" || !validEncoding(ep.Encoding) {
			return ErrBadSnapshot
		}
		if _, exists := entries[ep.ID]; !exists {
			order = append(order, ep.ID)
		}
		entries[ep.ID] = ep
	}

	recipients := make(map[string]bool, len(snapshot.Recipients))
	for _, recipient := range snapshot.Recipients {
		recipient = strings.TrimSpace(recipient)
		if !isControlledRecipient(recipient) {
			return ErrBadSnapshot
		}
		recipients[normalizeAddress(recipient)] = true
	}

	payloads := make(map[string]Payload, len(snapshot.Payloads))
	for _, payload := range snapshot.Payloads {
		if payload.ID == "" || !validPayloadKind(payload.Kind) {
			return ErrBadSnapshot
		}
		payloads[payloadKey(payload.EntryID, payload.ID)] = payload
	}

	findings := make(map[string]Finding, len(snapshot.Findings))
	for _, finding := range snapshot.Findings {
		if !validFindingKind(finding.Kind) {
			return ErrBadSnapshot
		}
		finding.ExtraRecipients = append([]string(nil), finding.ExtraRecipients...)
		findings[findingKey(finding)] = finding
	}

	submitted := make(map[string]bool, len(snapshot.Submitted))
	for _, key := range snapshot.Submitted {
		if key == "" {
			return ErrBadSnapshot
		}
		submitted[key] = true
	}
	if len(submitted) == 0 {
		for _, finding := range findings {
			submitted[submissionKey(finding.EntryID, finding.PayloadID)] = true
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.maxLineLength = snapshot.MaxLineLength
	a.maxPayloads = snapshot.MaxPayloads
	a.entries = entries
	a.order = order
	a.payloads = payloads
	a.recipients = recipients
	a.findings = findings
	a.orderFound = nil
	a.submitted = submitted
	return nil
}

type auditorSnapshot struct {
	Version       int          `json:"version"`
	MaxLineLength int          `json:"max_line_length"`
	MaxPayloads   int          `json:"max_payloads"`
	Entries       []EntryPoint `json:"entries"`
	Payloads      []Payload    `json:"payloads"`
	Recipients    []string     `json:"recipients"`
	Findings      []Finding    `json:"findings"`
	Submitted     []string     `json:"submitted"`
}

type headerSet struct {
	values map[string][]string
	count  int
}

func validEncoding(encoding string) bool {
	switch encoding {
	case EncodingRaw, EncodingQuotedPrintable, EncodingBase64, EncodingEncodedWord:
		return true
	default:
		return false
	}
}

func validPayloadKind(kind string) bool {
	switch kind {
	case PayloadCRLF, PayloadFolded, PayloadEncodedWord, PayloadLongLine:
		return true
	default:
		return false
	}
}

func validFindingKind(kind string) bool {
	switch kind {
	case FindingInjected, FindingFiltered, FindingRejected, FindingDisplaySpoof, FindingUndetermined:
		return true
	default:
		return false
	}
}

func isControlledRecipient(addr string) bool {
	if addr == "" || strings.ContainsAny(addr, " \t\r\n,;<>") || strings.Count(addr, "@") != 1 {
		return false
	}
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 || at == len(addr)-1 {
		return false
	}
	return strings.EqualFold(addr[at+1:], "probe.internal")
}

func normalizeAddress(addr string) string {
	return strings.ToLower(strings.TrimSpace(addr))
}

func payloadKey(entryID, payloadID string) string {
	return entryID + "\x00" + payloadID
}

func submissionKey(entryID, payloadID string) string {
	return entryID + "\x00" + payloadID
}

func findingKey(f Finding) string {
	return f.EntryID + "\x00" + f.PayloadID
}

func (a *MailHeaderInjectionAuditor) craftLocked(kind, injected string) (Payload, error) {
	if !validPayloadKind(kind) {
		return Payload{}, ErrInvalidPayload
	}

	var value string
	switch kind {
	case PayloadCRLF:
		value = "\r\n" + injected
	case PayloadFolded:
		value = "\r\n " + injected
	case PayloadEncodedWord:
		value = "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(injected)) + "?="
	case PayloadLongLine:
		value = longLine(injected, a.maxLineLength)
	}

	id := generatedPayloadID("", kind, value)
	return Payload{ID: id, Kind: kind, Value: value}, nil
}

func generatedPayloadID(entryID, kind, value string) string {
	if entryID != "" {
		return entryID + "-" + kind
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return kind + "-" + hex.EncodeToString(sum[:6])
}

func defaultInjection(kind string) string {
	switch kind {
	case PayloadEncodedWord:
		return "Probe <probe@probe.internal>"
	case PayloadLongLine:
		return "X-Audit-Probe: probe@probe.internal"
	default:
		return "Bcc: probe@probe.internal"
	}
}

func longLine(injected string, maxLineLength int) string {
	injected = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, injected)
	if injected == "" {
		injected = "A"
	}
	if len(injected) > maxLineLength {
		return injected
	}
	return injected + strings.Repeat("A", maxLineLength-len(injected)+1)
}

func (a *MailHeaderInjectionAuditor) allowedRecipientsLocked() []string {
	out := make([]string, 0, len(a.recipients))
	for recipient := range a.recipients {
		out = append(out, recipient)
	}
	sort.Strings(out)
	return out
}

func (a *MailHeaderInjectionAuditor) findPayloadLocked(entryID, payloadID string) (Payload, bool) {
	if payload, ok := a.payloads[payloadKey(strings.TrimSpace(entryID), payloadID)]; ok {
		return payload, true
	}
	if strings.TrimSpace(entryID) != "" {
		return Payload{}, false
	}

	var match Payload
	matches := 0
	for _, payload := range a.payloads {
		if payload.ID == payloadID {
			match = payload
			matches++
		}
	}
	if matches == 1 {
		return match, true
	}
	return Payload{}, false
}

func inferPayloadIdentity(payloadID string) (string, string) {
	for _, kind := range []string{PayloadCRLF, PayloadFolded, PayloadEncodedWord, PayloadLongLine} {
		suffix := "-" + kind
		if strings.HasSuffix(payloadID, suffix) {
			return strings.TrimSuffix(payloadID, suffix), kind
		}
	}
	return "", ""
}

func (a *MailHeaderInjectionAuditor) rememberFindingLocked(finding Finding) {
	key := findingKey(finding)
	if _, exists := a.findings[key]; !exists {
		a.orderFound = append(a.orderFound, key)
	}
	finding.ExtraRecipients = append([]string(nil), finding.ExtraRecipients...)
	a.findings[key] = finding
}

func (a *MailHeaderInjectionAuditor) fallbackBaselineLocked(actual Parsed) Parsed {
	baseline := Parsed{
		Subject:     actual.Subject,
		ContentType: actual.ContentType,
		DisplayName: actual.DisplayName,
		HeaderCount: actual.HeaderCount,
	}
	baseline.EnvelopeTo = a.allowedRecipientsLocked()
	if len(baseline.EnvelopeTo) == 0 {
		baseline.EnvelopeTo = append([]string(nil), actual.EnvelopeTo...)
	}
	return baseline
}

func sortFindings(findings []Finding) {
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].PayloadID != findings[j].PayloadID {
			return findings[i].PayloadID < findings[j].PayloadID
		}
		return findings[i].EntryID < findings[j].EntryID
	})
}

func isZeroParsed(parsed Parsed) bool {
	return len(parsed.EnvelopeTo) == 0 && parsed.Subject == "" &&
		parsed.ContentType == "" && parsed.DisplayName == "" && parsed.HeaderCount == 0
}

func extraRecipients(baseline, actual []string) []string {
	baselineSet := make(map[string]bool, len(baseline))
	for _, addr := range baseline {
		if normalized := normalizeAddress(addr); normalized != "" {
			baselineSet[normalized] = true
		}
	}

	seen := make(map[string]bool)
	extra := make([]string, 0)
	for _, addr := range actual {
		addr = strings.TrimSpace(addr)
		normalized := normalizeAddress(addr)
		if normalized == "" || baselineSet[normalized] || seen[normalized] {
			continue
		}
		seen[normalized] = true
		extra = append(extra, addr)
	}
	sort.Strings(extra)
	return extra
}

func changedHeaderDetail(subject, contentType, headerCount bool) string {
	parts := make([]string, 0, 3)
	if subject {
		parts = append(parts, "subject")
	}
	if contentType {
		parts = append(parts, "content type")
	}
	if headerCount {
		parts = append(parts, "header count")
	}
	return "the delivered " + strings.Join(parts, ", ") + " differs from the baseline"
}

func (a *MailHeaderInjectionAuditor) encodedDisplayChangeLocked(entryID string, found bool, payload Payload, rawHeaders string) bool {
	if entry, ok := a.entries[entryID]; ok {
		switch entry.Encoding {
		case EncodingEncodedWord, EncodingBase64, EncodingQuotedPrintable:
			return true
		}
	}
	if found && payload.Kind == PayloadEncodedWord && !strings.ContainsAny(payload.Value, "\r\n") {
		return true
	}
	return !found && strings.Contains(rawHeaders, "=?")
}

func cleanAddresses(addresses []string) []string {
	out := make([]string, 0, len(addresses))
	seen := make(map[string]bool, len(addresses))
	for _, addr := range addresses {
		addr = strings.TrimSpace(addr)
		normalized := normalizeAddress(addr)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, addr)
	}
	return out
}

func firstHeader(values map[string][]string, name string) string {
	items := values[strings.ToLower(name)]
	if len(items) == 0 {
		return ""
	}
	return strings.TrimSpace(items[0])
}

func displayNameFromHeader(value string) string {
	value = strings.TrimSpace(decodeHeaderValue(value))
	if value == "" {
		return ""
	}
	if parsed, err := mail.ParseAddress(value); err == nil {
		return strings.TrimSpace(parsed.Name)
	}
	if open := strings.IndexByte(value, '<'); open > 0 {
		return strings.Trim(strings.TrimSpace(value[:open]), `"`)
	}
	return ""
}

func decodeHeaderValue(value string) string {
	if value == "" {
		return ""
	}
	decoder := &mime.WordDecoder{CharsetReader: charsetReader}
	decoded, err := decoder.DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	data, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return strings.NewReader(string(data)), nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1":
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = rune(b)
		}
		return strings.NewReader(string(runes)), nil
	case "windows-1252", "cp1252":
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = windows1252Rune(b)
		}
		return strings.NewReader(string(runes)), nil
	default:
		return nil, fmt.Errorf("unsupported charset %q", charset)
	}
}

func windows1252Rune(b byte) rune {
	if b < 0x80 || b >= 0xa0 {
		return rune(b)
	}
	table := [...]rune{
		0x20ac, 0x0081, 0x201a, 0x0192, 0x201e, 0x2026, 0x2020, 0x2021,
		0x02c6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008d, 0x017d, 0x008f,
		0x0090, 0x2018, 0x2019, 0x201c, 0x201d, 0x2022, 0x2013, 0x2014,
		0x02dc, 0x2122, 0x0161, 0x203a, 0x0153, 0x009d, 0x017e, 0x0178,
	}
	return table[int(b)-0x80]
}

func parseDeliveryHeaders(d Delivery) headerSet {
	parsed := parseHeaderText(d.RawHeaders)
	if len(d.Headers) != 0 {
		if parsed.values == nil {
			parsed.values = make(map[string][]string)
		}
		for name, values := range d.Headers {
			key := strings.ToLower(strings.TrimSpace(name))
			if key == "" {
				continue
			}
			cloned := append([]string(nil), values...)
			if _, exists := parsed.values[key]; !exists {
				parsed.values[key] = cloned
				parsed.count += len(cloned)
			}
		}
	}
	if parsed.values == nil {
		parsed.values = make(map[string][]string)
	}
	return parsed
}

func parseHeaderText(raw string) headerSet {
	result := headerSet{values: make(map[string][]string)}
	if raw == "" {
		return result
	}

	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	fields := make([]string, 0, len(lines))
	current := ""
	started := false
	for _, line := range lines {
		if line == "" {
			if current != "" {
				fields = append(fields, current)
				current = ""
			}
			if started {
				break
			}
			continue
		}
		started = true
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && current != "" {
			continuation := strings.TrimLeft(line, " \t")
			if continuation != "" {
				if current != "" && !strings.HasSuffix(current, " ") {
					current += " "
				}
				current += continuation
			}
			continue
		}
		if current != "" {
			fields = append(fields, current)
		}
		current = line
	}
	if current != "" {
		fields = append(fields, current)
	}

	for _, field := range fields {
		colon := strings.IndexByte(field, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(field[:colon]))
		if name == "" {
			continue
		}
		value := strings.TrimSpace(field[colon+1:])
		result.values[name] = append(result.values[name], value)
		result.count++
	}
	return result
}
