package task

import "errors"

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
	maxLineLength int
	maxPayloads   int
	sink          Sink
	entries       map[string]EntryPoint
	order         []string
	payloads      map[string]Payload
	recipients    map[string]bool
	findings      map[string]Finding
	orderFound    []string
}

// NewMailHeaderInjectionAuditor validates the options and returns an empty auditor.
func NewMailHeaderInjectionAuditor(opts Options) (*MailHeaderInjectionAuditor, error) {
	return nil, errNotImplemented
}

// SetSink installs the controlled delivery sink.
func (a *MailHeaderInjectionAuditor) SetSink(s Sink) error {
	return errNotImplemented
}

// RegisterEntry registers one controllable entry point.
func (a *MailHeaderInjectionAuditor) RegisterEntry(ep EntryPoint) error {
	return errNotImplemented
}

// AllowRecipient registers one controlled inbox address.
func (a *MailHeaderInjectionAuditor) AllowRecipient(addr string) error {
	return errNotImplemented
}

// Vector builds the candidate payloads of one entry point.
func (a *MailHeaderInjectionAuditor) Vector(entryID string) ([]Payload, error) {
	return nil, errNotImplemented
}

// Craft builds one payload of the given kind.
func (a *MailHeaderInjectionAuditor) Craft(kind, injected string) (Payload, error) {
	return Payload{}, errNotImplemented
}

// Submit sends one payload through the registered entry point.
func (a *MailHeaderInjectionAuditor) Submit(p Payload) (Delivery, error) {
	return Delivery{}, errNotImplemented
}

// Parse unfolds and decodes the delivered headers.
func (a *MailHeaderInjectionAuditor) Parse(d Delivery) (Parsed, error) {
	return Parsed{}, errNotImplemented
}

// Classify compares the parsed delivery with the expected baseline.
func (a *MailHeaderInjectionAuditor) Classify(d Delivery, p Parsed) (Finding, error) {
	return Finding{}, errNotImplemented
}

// Findings returns the latest finding per payload in payload order.
func (a *MailHeaderInjectionAuditor) Findings() []Finding {
	return nil
}

// Snapshot serializes entries, payloads, recipients and findings.
func (a *MailHeaderInjectionAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *MailHeaderInjectionAuditor) Restore(data []byte) error {
	return errNotImplemented
}
