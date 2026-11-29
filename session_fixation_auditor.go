package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidFlow   = errors.New("invalid flow specification")
	ErrRunNotFound   = errors.New("run not found")
	ErrRunClosed     = errors.New("run already closed")
	ErrUnknownStep   = errors.New("step not declared by the flow")
	ErrUnknownLabel  = errors.New("unknown flow label")
	ErrInvalidPolicy = errors.New("invalid session policy")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Run states.
const (
	StateOpen   = "open"
	StateClosed = "closed"
)

// ChannelDefault is used when a flow does not name its channel.
const ChannelDefault = "main"

// Labels accepted by Mark.
const (
	LabelLoginOK        = "login_ok"
	LabelLogout         = "logout"
	LabelPasswordChange = "password_change"
)

// Finding codes reported by Verdict and Close.
const (
	FindingNoRotation       = "no_rotation"
	FindingLogoutStillValid = "logout_still_valid"
	FindingCookieReissued   = "cookie_reissued"
	FindingExplicitExpiry   = "explicit_expiry"
)

// Finding severities.
const (
	SeverityLow    = "low"
	SeverityMedium = "medium"
	SeverityHigh   = "high"
)

// FlowSpec declares one business flow and the steps it may observe.
type FlowSpec struct {
	FlowID  string
	Channel string
	Tenant  string
	Steps   []string
}

// Run is one opened flow with its own cookie ledger.
type Run struct {
	ID      string
	FlowID  string
	Channel string
	Tenant  string
	State   string
}

// Request is the client side of one observed exchange.
type Request struct {
	URL     string
	Cookies []string
	Headers map[string]string
}

// Response is the server side of one observed exchange.
type Response struct {
	Status     int
	SetCookies []string
	Body       string
}

// Note records the outcome of one observation.
type Note struct {
	RunID    string
	Step     string
	Accepted bool
	Reason   string
}

// CookieState is the per name, domain and path ledger entry.
type CookieState struct {
	Name   string
	Domain string
	Path   string
	Values []string
	Last   string
	Seen   int
}

// Finding is one explainable session conclusion.
type Finding struct {
	Code     string
	Severity string
	Channel  string
	Detail   string
}

// Report is the frozen result of a closed run.
type Report struct {
	RunID    string
	Channel  string
	Closed   bool
	Notes    int
	Findings []Finding
}

// Delta compares the rotation outcome of two runs.
type Delta struct {
	SameChannel   bool
	RotatedA      bool
	RotatedB      bool
	RotationDelta int
	FindingDelta  int
}

// Policy carries the per tenant rotation expectations.
type Policy struct {
	Tenant         string
	RotateOnLogin  bool
	RevokeOnLogout bool
	MaxChannels    int
}

// Trace is the step by step justification of one finding.
type Trace struct {
	Code  string
	Steps []string
}

type SessionFixationAuditor struct {
}

func NewSessionFixationAuditor() *SessionFixationAuditor {
	return &SessionFixationAuditor{}
}

func (a *SessionFixationAuditor) Begin(flow FlowSpec) (Run, error) {
	return Run{}, errNotImplemented
}

func (a *SessionFixationAuditor) Observe(runID, step string, req Request, resp Response) (Note, error) {
	return Note{}, errNotImplemented
}

func (a *SessionFixationAuditor) Mark(runID, label string) error {
	return errNotImplemented
}

func (a *SessionFixationAuditor) Verdict(runID string) ([]Finding, error) {
	return nil, errNotImplemented
}

func (a *SessionFixationAuditor) Explain(runID, finding string) (Trace, error) {
	return Trace{}, errNotImplemented
}

func (a *SessionFixationAuditor) SetPolicy(p Policy) error {
	return errNotImplemented
}

func (a *SessionFixationAuditor) Cookies(runID string) ([]CookieState, error) {
	return nil, errNotImplemented
}

func (a *SessionFixationAuditor) Close(runID string) (Report, error) {
	return Report{}, errNotImplemented
}

func (a *SessionFixationAuditor) Compare(runA, runB string) (Delta, error) {
	return Delta{}, errNotImplemented
}

func (a *SessionFixationAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *SessionFixationAuditor) Restore(data []byte) error {
	return errNotImplemented
}
