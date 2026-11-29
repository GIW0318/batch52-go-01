package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant    = errors.New("tenant must not be blank")
	ErrInvalidReport    = errors.New("report fingerprint and title must not be blank")
	ErrCaseNotFound     = errors.New("case is not known")
	ErrInvalidTriage    = errors.New("triage request is invalid")
	ErrInvalidStage     = errors.New("stage name is not supported")
	ErrCaseClosed       = errors.New("case is already closed")
	ErrInvalidReason    = errors.New("reason must not be blank")
	ErrAlreadyPaused    = errors.New("case is already paused")
	ErrNotPaused        = errors.New("case is not paused")
	ErrDuplicateRef     = errors.New("reference already linked to the case")
	ErrInvalidRef       = errors.New("reference name and kind must not be blank")
	ErrMergeSelf        = errors.New("case cannot be merged with itself")
	ErrTenantMismatch   = errors.New("cases belong to different tenants")
	ErrAlreadyMerged    = errors.New("secondary case is already merged")
	ErrInvalidSplit     = errors.New("split request is invalid")
	ErrUnknownRef       = errors.New("reference does not belong to the case")
	ErrRefNotSplittable = errors.New("reference was inherited by a merge and stays with the primary case")
	ErrCaseQuota        = errors.New("tenant case quota exceeded")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Level is the triage severity of a case.
type Level string

const (
	LevelLow      Level = "low"
	LevelMedium   Level = "medium"
	LevelHigh     Level = "high"
	LevelCritical Level = "critical"
)

// Stages of the case lifecycle, in the only allowed order.
const (
	StageAccepted = "accepted"
	StageTriaged  = "triaged"
	StageHandling = "handling"
	StageReview   = "review"
	StageClosed   = "closed"
)

// Timeline event kinds.
const (
	EventOpened   = "opened"
	EventTriaged  = "triaged"
	EventLinked   = "linked"
	EventMerged   = "merged"
	EventSplit    = "split"
	EventAdvanced = "advanced"
	EventPaused   = "paused"
	EventResumed  = "resumed"
	EventClosed   = "closed"
)

// LedgerConfig carries the SLA budget per severity and the tenant case ceiling.
type LedgerConfig struct {
	SLAs              map[Level]time.Duration
	MaxCasesPerTenant int
}

// Report is one inbound security report.
type Report struct {
	Source      string
	Fingerprint string
	Title       string
	Detail      string
}

// Ref is an external object attached to a case.
type Ref struct {
	Name string
	Kind string
	Seq  int64
}

// Case is the durable case record.
type Case struct {
	ID          string
	Tenant      string
	Title       string
	Fingerprint string
	Level       Level
	Owner       string
	Stage       string
	OpenedAt    time.Time
	TriagedAt   time.Time
	DueAt       time.Time
	Paused      bool
	MergedInto  string
	Refs        []Ref
}

// Event is one timeline entry.
type Event struct {
	Seq    int64
	CaseID string
	Kind   string
	Actor  string
	Detail string
	At     time.Time
}

// StageError reports the current stage when a requested stage is out of order.
type StageError struct {
	Current   string
	Requested string
}

func (e *StageError) Error() string {
	return "case in stage " + e.Current + " cannot move to " + e.Requested
}

type IncidentCaseLedger struct {
	cfg LedgerConfig
}

func NewIncidentCaseLedger(cfg LedgerConfig) *IncidentCaseLedger {
	return &IncidentCaseLedger{cfg: cfg}
}

func (l *IncidentCaseLedger) SetNow(now time.Time) {
}

func (l *IncidentCaseLedger) Open(tenant string, report Report) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Triage(caseID string, level Level, owner string) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Link(caseID, ref string, kind string) error {
	return errNotImplemented
}

func (l *IncidentCaseLedger) Merge(primary, secondary string) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Split(caseID string, refs []string) ([]Case, error) {
	return nil, errNotImplemented
}

func (l *IncidentCaseLedger) Advance(caseID, stage string) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Pause(caseID, reason string) error {
	return errNotImplemented
}

func (l *IncidentCaseLedger) Resume(caseID string) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Due(now time.Time) ([]Case, error) {
	return nil, errNotImplemented
}

func (l *IncidentCaseLedger) Timeline(caseID string) ([]Event, error) {
	return nil, errNotImplemented
}

func (l *IncidentCaseLedger) Lookup(caseID string) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *IncidentCaseLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *IncidentCaseLedger) Restore(data []byte) error {
	return errNotImplemented
}
