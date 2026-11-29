package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidService    = errors.New("service name is blank")
	ErrInvalidRevision   = errors.New("revision name is blank")
	ErrDuplicateRevision = errors.New("duplicate revision name")
	ErrNoRevisions       = errors.New("no revisions supplied")
	ErrWeightRange       = errors.New("weight outside allowed range")
	ErrWeightSum         = errors.New("weight sum exceeds one thousand")
	ErrTooManyServices   = errors.New("service limit reached")
	ErrTooManyRevisions  = errors.New("revision limit reached")
	ErrUnknownService    = errors.New("service not defined")
	ErrUnknownRevision   = errors.New("revision not defined")
	ErrInvalidKey        = errors.New("routing key is blank")
	ErrKeyTooLong        = errors.New("routing key exceeds length limit")
	ErrNoCapacity        = errors.New("no revision carries weight")
	ErrUnknownOutcome    = errors.New("unknown outcome class")
	ErrRollbackTarget    = errors.New("rollback target is not defined")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Outcome is the traffic result reported back for one revision.
type Outcome string

const (
	OutcomeSuccess Outcome = "success"
	OutcomeFailure Outcome = "failure"

	// WeightTotal is the fixed per-mille scale used by every service.
	WeightTotal = 1000
)

// Config carries the hard caps enforced by the ledger.
type Config struct {
	MaxServices   int
	MaxRevisions  int
	MaxStickyKeys int
	MaxKeyLen     int
	SessionTTL    int64
}

// Revision is one service version together with its per-mille weight.
type Revision struct {
	Name   string
	Weight int
}

// StickySession pins one routing key to a revision until Expires.
type StickySession struct {
	Key      string
	Revision string
	Expires  int64
}

// OutcomeCounts accumulates recorded traffic results per revision.
type OutcomeCounts struct {
	Success int
	Failure int
}

// State is the externally visible ledger snapshot for one service.
type State struct {
	Service   string
	Revisions []Revision
	WeightSum int
	Sticky    int
}

// IngressCanaryLedger owns per-service weights, sticky keys and outcome counts.
type IngressCanaryLedger struct {
	cfg Config
	now int64
}

func NewIngressCanaryLedger(cfg Config) *IngressCanaryLedger {
	return &IngressCanaryLedger{cfg: cfg}
}

// SetNow injects the logical clock used for sticky session expiry.
func (l *IngressCanaryLedger) SetNow(now int64) {
	l.now = now
}

func (l *IngressCanaryLedger) Define(service string, revisions []Revision) error {
	return errNotImplemented
}

func (l *IngressCanaryLedger) SetWeight(service, revision string, weight int) error {
	return errNotImplemented
}

func (l *IngressCanaryLedger) Route(service, key string) (Revision, error) {
	return Revision{}, errNotImplemented
}

func (l *IngressCanaryLedger) Record(service, revision string, outcome Outcome) error {
	return errNotImplemented
}

func (l *IngressCanaryLedger) Rollback(service string, to string) error {
	return errNotImplemented
}

func (l *IngressCanaryLedger) State(service string) (State, error) {
	return State{}, errNotImplemented
}

func (l *IngressCanaryLedger) Counts(service, revision string) (OutcomeCounts, error) {
	return OutcomeCounts{}, errNotImplemented
}

func (l *IngressCanaryLedger) Session(service, key string) (StickySession, bool) {
	return StickySession{}, false
}

func (l *IngressCanaryLedger) ExpireSessions(now int64) int {
	return 0
}

func (l *IngressCanaryLedger) Remove(service string) error {
	return errNotImplemented
}

func (l *IngressCanaryLedger) Services() []string {
	return nil
}

func (l *IngressCanaryLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *IngressCanaryLedger) Restore(data []byte) error {
	return errNotImplemented
}
