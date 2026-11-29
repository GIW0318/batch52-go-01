package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidClient = errors.New("invalid client id")
	ErrEmptyRegistry = errors.New("redirect registry is empty")
	ErrInvalidURI    = errors.New("invalid redirect uri")
	ErrWildcardURI   = errors.New("wildcard redirect uri is not allowed")
	ErrInvalidRule   = errors.New("invalid policy rule")
	ErrUnknownPolicy = errors.New("policy not found for tenant")
	ErrHopLimit      = errors.New("redirect chain exceeds hop limit")
	ErrChainBroken   = errors.New("redirect chain is not continuous")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Decision codes reported by Compare, Assess and Chain.
const (
	CodeExact           = "exact"
	CodeDefaultPort     = "default_port"
	CodeLoopbackPort    = "loopback_port"
	CodePathMismatch    = "path_mismatch"
	CodeHostMismatch    = "host_mismatch"
	CodeSchemeMismatch  = "scheme_mismatch"
	CodeUnregistered    = "unregistered"
	CodeRegistered      = "registered"
	CodeInsecureScheme  = "insecure_scheme"
	CodeUnknownLanding  = "unknown_landing"
	CodeSchemeDowngrade = "scheme_downgrade"
	CodeChainBroken     = "chain_broken"
	CodeChainOK         = "chain_ok"
	CodeHopLimit        = "hop_limit"
)

// Risk ranks a finding from low to high.
type Risk int

const (
	RiskLow Risk = iota
	RiskMedium
	RiskHigh
)

// URI is the normalized view of a registered or requested redirect address.
type URI struct {
	Scheme string
	Host   string
	Port   int
	Path   string
	Query  string
	Raw    string
}

// Match is the outcome of comparing a registered address with a requested one.
type Match struct {
	Equal  bool
	Code   string
	Detail string
}

// Hop is one edge of a redirect chain; From is the address that emitted To.
type Hop struct {
	From string
	To   string
}

// Verdict is the outcome of evaluating a redirect chain.
type Verdict struct {
	Risk    Risk
	Code    string
	Landing string
	Hops    int
}

// Rule carries the per tenant assessment policy.
type Rule struct {
	Tenant        string
	AllowLoopback bool
	AllowHTTP     bool
	MaxChainHops  int
}

// Finding is one explainable admission conclusion for a client address.
type Finding struct {
	Client string
	URI    string
	Risk   Risk
	Code   string
	Detail string
}

// Trace is the step by step justification of one conclusion.
type Trace struct {
	Code  string
	Steps []string
}

type RedirectUriAuditor struct {
}

func NewRedirectUriAuditor() *RedirectUriAuditor {
	return &RedirectUriAuditor{}
}

func (a *RedirectUriAuditor) Register(client string, uris []string) error {
	return errNotImplemented
}

func (a *RedirectUriAuditor) Parse(raw string) (URI, error) {
	return URI{}, errNotImplemented
}

func (a *RedirectUriAuditor) Assess(client string, uri string) (Finding, error) {
	return Finding{}, errNotImplemented
}

func (a *RedirectUriAuditor) Compare(registered, requested string) (Match, error) {
	return Match{}, errNotImplemented
}

func (a *RedirectUriAuditor) Chain(start string, hops []Hop) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (a *RedirectUriAuditor) Policy(tenant string) (Rule, error) {
	return Rule{}, errNotImplemented
}

func (a *RedirectUriAuditor) SetPolicy(tenant string, r Rule) error {
	return errNotImplemented
}

func (a *RedirectUriAuditor) Report(client string) ([]Finding, error) {
	return nil, errNotImplemented
}

func (a *RedirectUriAuditor) Explain(client, uri string) (Trace, error) {
	return Trace{}, errNotImplemented
}

func (a *RedirectUriAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *RedirectUriAuditor) Restore(data []byte) error {
	return errNotImplemented
}
