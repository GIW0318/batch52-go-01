package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidQuestion    = errors.New("invalid question")
	ErrNoExchange         = errors.New("no exchange in progress")
	ErrQuestionMismatch   = errors.New("response question does not match the exchange")
	ErrOutOfBailiwick     = errors.New("record outside the trusted zone")
	ErrChainTooLong       = errors.New("cname chain limit exceeded")
	ErrTooManyRecords     = errors.New("record count limit exceeded")
	ErrInconsistentAnswer = errors.New("duplicate answer disagrees with the cached conclusion")
	ErrExchangeRejected   = errors.New("exchange already rejected")
	ErrInvalidLimits      = errors.New("invalid limits")
	ErrNotCommitted       = errors.New("no accepted records to commit")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Response codes understood by the gate.
const (
	RcodeNoError  = "NOERROR"
	RcodeNXDomain = "NXDOMAIN"
)

// Decision reasons.
const (
	ReasonAccepted         = "accepted"
	ReasonDuplicate        = "duplicate_answer"
	ReasonNXDomain         = "nxdomain_cached"
	ReasonAuthorityDropped = "authority_out_of_bailiwick"
	ReasonReferral         = "referral_accepted"
)

// Question is the query the resolver is chasing.
type Question struct {
	Name  string
	QType string
}

// RR is one resource record of an upstream response.
type RR struct {
	Name string
	Type string
	TTL  int
	Data string
}

// Response is one upstream reply as received on the wire.
type Response struct {
	Question   Question
	Rcode      string
	Answer     []RR
	Authority  []RR
	Additional []RR
}

// Exchange is the resolver side state of one in-flight query.
type Exchange struct {
	ID    string
	Query Question
	Zone  string
	Depth int
}

// Decision reports what the gate did with one upstream response.
type Decision struct {
	Accepted bool
	Cached   bool
	Reason   string
	Records  []RR
	Dropped  int
}

// Limits caps the chain length, the record count and the record TTL.
type Limits struct {
	MaxCNAMEChain int
	MaxRecords    int
	MaxTTL        int
}

// Records is the set of accepted records of one exchange.
type Records struct {
	Answer     []RR
	Authority  []RR
	Additional []RR
}

// Trace explains the current exchange state.
type Trace struct {
	Steps    []string
	Zone     string
	Depth    int
	Reason   string
	Rejected bool
}

// Conclusion is the cached outcome of one question.
type Conclusion struct {
	Name    string
	QType   string
	Rcode   string
	Records []RR
}

// BailiwickGate decides which upstream records may enter the cache.
type BailiwickGate struct {
}

// NewBailiwickGate returns a gate with default limits.
func NewBailiwickGate() *BailiwickGate {
	return &BailiwickGate{}
}

// Begin starts a new exchange for q and derives its trust zone.
func (g *BailiwickGate) Begin(q Question) (Exchange, error) {
	return Exchange{}, errNotImplemented
}

// Referral evaluates the authority and additional sections of a referral.
func (g *BailiwickGate) Referral(upstream string, msg Response) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Answer evaluates the answer section of one upstream response.
func (g *BailiwickGate) Answer(msg Response) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Follow advances the exchange to a CNAME target after re-checking bailiwick.
func (g *BailiwickGate) Follow(target string) error {
	return errNotImplemented
}

// Depth reports how many CNAME hops the current exchange has taken.
func (g *BailiwickGate) Depth() int {
	return 0
}

// Reject marks the current exchange as untrusted.
func (g *BailiwickGate) Reject(reason string) error {
	return errNotImplemented
}

// Explain returns the current exchange trace.
func (g *BailiwickGate) Explain() (Trace, error) {
	return Trace{}, errNotImplemented
}

// Commit stores the accepted records as the conclusion of the exchange.
func (g *BailiwickGate) Commit() (Records, error) {
	return Records{}, errNotImplemented
}

// SetLimits replaces the chain, record and TTL limits.
func (g *BailiwickGate) SetLimits(l Limits) error {
	return errNotImplemented
}

// Cached returns the stored conclusion of one question.
func (g *BailiwickGate) Cached(name string, qtype string) (Conclusion, bool) {
	return Conclusion{}, false
}

// CachedCount reports how many conclusions are stored.
func (g *BailiwickGate) CachedCount() int {
	return 0
}

// Snapshot serialises limits, conclusions and the current exchange.
func (g *BailiwickGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads limits, conclusions and the current exchange.
func (g *BailiwickGate) Restore(data []byte) error {
	return errNotImplemented
}
