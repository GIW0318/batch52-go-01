package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidOptions   = errors.New("invalid differ options")
	ErrMissingTransport = errors.New("response transport is not configured")
	ErrInvalidIdentity  = errors.New("invalid identity registration")
	ErrInvalidObject    = errors.New("invalid object template")
	ErrUnknownIdentity  = errors.New("identity is not registered")
	ErrInvalidRule      = errors.New("invalid noise rule")
	ErrEmptyPlan        = errors.New("probe plan is empty")
	ErrFailedRecord     = errors.New("record carries a failed probe")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Comparison kinds reported by Compare.
const (
	CompareIdentical  = "identical"
	CompareFieldLeak  = "field_leak"
	CompareStatusDiff = "status_diff"
	CompareShapeDiff  = "shape_diff"
)

// Verdict values reported by Classify.
const (
	VerdictExposed = "exposed"
	VerdictNormal  = "normal_share"
	VerdictUnknown = "unknown"
)

// Action names used by plans and probes.
const (
	ActionRead  = "read"
	ActionWrite = "write"
)

// Expected reachability labels attached to probes.
const (
	ExpectAllowed = "allowed"
	ExpectDenied  = "denied"
	ExpectUnknown = "unknown"
)

// Session is one independent identity session used for replay.
type Session struct {
	SessionID  string
	Credential string
	Region     string
}

// Object is one object template the matrix is generated from.
type Object struct {
	ID       string
	Path     string
	Method   string
	Owner    string
	Priority int
	Regions  []string
}

// Probe is one cell of the detection matrix.
type Probe struct {
	ObjectID string
	Identity string
	Action   string
	Region   string
	Expected string
	Priority int
}

// Request is the controlled replay request handed to the transport.
type Request struct {
	ObjectID  string
	Identity  string
	SessionID string
	Action    string
	Method    string
	Path      string
	Region    string
}

// Response is one captured reply.
type Response struct {
	Status    int
	Length    int
	Shape     string
	Fields    map[string]string
	Exists    bool
	RequestID string
	ServerAt  string
	Region    string
}

// Transport sends one request and returns the captured response.
type Transport interface {
	Do(req Request) (Response, error)
}

// Record is the normalized observation of one probe.
type Record struct {
	ObjectID string
	Identity string
	Action   string
	Region   string
	Status   int
	Length   int
	Shape    string
	Fields   map[string]string
	Exists   bool
	Failed   bool
	Detail   string
}

// Comparison is the difference between a baseline and a probe record.
type Comparison struct {
	Kind              string
	ObjectID          string
	Identity          string
	Region            string
	FieldOnly         []string
	Structural        bool
	ExistenceEvidence bool
	Detail            string
}

// Conclusion is the three state judgement of one probe cell.
type Conclusion struct {
	ObjectID string
	Identity string
	Region   string
	Verdict  string
	Reason   string
	Evidence []string
}

// NoiseRule marks one response field as a dynamic value to normalize away.
type NoiseRule struct {
	Field       string
	Kind        string
	Replacement string
}

// Options configures one differ instance.
type Options struct {
	MaxProbes     int
	DefaultRegion string
}

// Coverage reports how much of the planned matrix was actually executed.
type Coverage struct {
	Planned   int
	Executed  int
	Truncated int
	Uncovered []string
}

// ObjectAuthzDiffer replays object requests under several identities and
// compares the captured responses.
type ObjectAuthzDiffer struct {
	maxProbes     int
	defaultRegion string
	transport     Transport
	identities    map[string]Session
	identityOrder []string
	objects       map[string]Object
	objectOrder   []string
	rules         []NoiseRule
	conclusions   map[string]Conclusion
	planned       int
	executed      int
	truncated     int
	uncovered     []string
}

// NewObjectAuthzDiffer validates the options and returns an empty differ.
func NewObjectAuthzDiffer(opts Options) (*ObjectAuthzDiffer, error) {
	return nil, errNotImplemented
}

// SetTransport installs the transport used by Execute.
func (d *ObjectAuthzDiffer) SetTransport(t Transport) error {
	return errNotImplemented
}

// AddIdentity registers one identity with its own session.
func (d *ObjectAuthzDiffer) AddIdentity(id string, s Session) error {
	return errNotImplemented
}

// AddObject registers one object template.
func (d *ObjectAuthzDiffer) AddObject(o Object) error {
	return errNotImplemented
}

// Plan generates the probe matrix for the registered objects.
func (d *ObjectAuthzDiffer) Plan(identities, actions []string) ([]Probe, error) {
	return nil, errNotImplemented
}

// Execute replays the probes in the order they are given.
func (d *ObjectAuthzDiffer) Execute(probes []Probe) ([]Record, error) {
	return nil, errNotImplemented
}

// Compare normalizes two records and reports their difference.
func (d *ObjectAuthzDiffer) Compare(baseline, probe Record) (Comparison, error) {
	return Comparison{}, errNotImplemented
}

// Classify turns one comparison into a three state conclusion and keeps it.
func (d *ObjectAuthzDiffer) Classify(c Comparison) (Conclusion, error) {
	return Conclusion{}, errNotImplemented
}

// Suppress registers one dynamic field rule.
func (d *ObjectAuthzDiffer) Suppress(rule NoiseRule) error {
	return errNotImplemented
}

// Conclusions returns the latest conclusion per object, identity and region.
func (d *ObjectAuthzDiffer) Conclusions() []Conclusion {
	return nil
}

// Coverage reports the planned and executed matrix sizes.
func (d *ObjectAuthzDiffer) Coverage() Coverage {
	return Coverage{}
}

// Snapshot serializes registrations, rules and conclusions.
func (d *ObjectAuthzDiffer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the differ state from a snapshot payload.
func (d *ObjectAuthzDiffer) Restore(data []byte) error {
	return errNotImplemented
}
