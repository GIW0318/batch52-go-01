package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidType         = errors.New("incident: event type is required")
	ErrInvalidRootCause    = errors.New("incident: root cause is required")
	ErrMissingAssets       = errors.New("incident: at least one affected asset is required")
	ErrInvalidDataClass    = errors.New("incident: unsupported data classification")
	ErrIncidentNotFound    = errors.New("incident: record not found")
	ErrMergeInvalid        = errors.New("incident: merge requires two distinct open incidents with the same root cause")
	ErrAlreadyMerged       = errors.New("incident: duplicate incident is already merged")
	ErrAlreadyAcknowledged = errors.New("incident: incident is already acknowledged")
	ErrNotDue              = errors.New("incident: response deadline has not passed")
	ErrEscalationLimit     = errors.New("incident: automatic escalation limit reached")
	ErrDowngradeReview     = errors.New("incident: downgrade requires a reviewer and note")
	ErrDowngradeDirection  = errors.New("incident: downgrade must not raise the severity level")
	ErrCloseRequiresProof  = errors.New("incident: close requires disposition and retrospective")
	ErrIncidentClosed      = errors.New("incident: incident is closed")
	ErrBadSnapshot         = errors.New("incident: malformed snapshot payload")
)

const (
	DataPublic       = "public"
	DataInternal     = "internal"
	DataConfidential = "confidential"
	DataRestricted   = "restricted"

	Sev1 = 1
	Sev2 = 2
	Sev3 = 3
	Sev4 = 4

	IncidentOpen         = "open"
	IncidentAcknowledged = "acknowledged"
	IncidentEscalated    = "escalated"
	IncidentClosed       = "closed"
	IncidentMerged       = "merged"
)

// ArbiterConfig carries the per-level response deadlines and escalation ceiling.
type ArbiterConfig struct {
	Sev1Deadline       time.Duration
	Sev2Deadline       time.Duration
	Sev3Deadline       time.Duration
	Sev4Deadline       time.Duration
	MaxAutoEscalations int
}

// AssetImpact is one affected asset, optionally flagged as business critical.
type AssetImpact struct {
	AssetID  string
	TenantID string
	Critical bool
}

// IncidentRequest is the initial security report.
type IncidentRequest struct {
	Type        string
	RootCause   string
	Assets      []AssetImpact
	DataClass   string
	Exploitable bool
	ReportedAt  time.Time
}

// TimelineEntry is one append-only step in the incident timeline.
type TimelineEntry struct {
	Kind   string
	At     time.Time
	Actor  string
	Detail string
}

// Incident is the live record with severity, merge and response-clock state.
type Incident struct {
	ID               string
	Type             string
	RootCause        string
	Assets           []AssetImpact
	DataClass        string
	DataClassPending bool
	Exploitable      bool
	Level            int
	State            string
	Sources          []string
	MergedInto       string
	AcknowledgedAt   time.Time
	Deadline         time.Time
	Escalations      int
	ReviewPending    bool
	Timeline         []TimelineEntry
	Disposition      string
	Retrospective    string
	ClosedAt         time.Time
}

// ScoreResult breaks the severity score into its weighted parts.
type ScoreResult struct {
	Level        int
	DataScore    int
	AssetScore   int
	ExploitScore int
	Total        int
}

// Escalation describes one automatic level change.
type Escalation struct {
	IncidentID string
	From       int
	To         int
	At         time.Time
	Reason     string
}

type IncidentSeverityArbiter struct {
	cfg ArbiterConfig
}

func NewIncidentSeverityArbiter(cfg ArbiterConfig) *IncidentSeverityArbiter {
	return &IncidentSeverityArbiter{cfg: cfg}
}

func (a *IncidentSeverityArbiter) Declare(req IncidentRequest) (Incident, error) {
	return Incident{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Score(incidentID string) (ScoreResult, error) {
	return ScoreResult{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) SetImpact(incidentID string, assets []AssetImpact, at time.Time) (Incident, error) {
	return Incident{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Merge(primaryID, duplicateID string, at time.Time) (Incident, error) {
	return Incident{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Escalate(incidentID string, at time.Time) (Escalation, error) {
	return Escalation{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Acknowledge(incidentID, responder string, at time.Time) (Incident, error) {
	return Incident{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Downgrade(incidentID string, level int, reviewer, note string, at time.Time) (Incident, error) {
	return Incident{}, errNotImplemented
}

func (a *IncidentSeverityArbiter) Close(incidentID, actor, disposition, retrospective string, at time.Time) error {
	return errNotImplemented
}

func (a *IncidentSeverityArbiter) Get(incidentID string) (Incident, bool) {
	return Incident{}, false
}

func (a *IncidentSeverityArbiter) TimelineFor(incidentID string) []TimelineEntry {
	return nil
}

func (a *IncidentSeverityArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *IncidentSeverityArbiter) Restore(data []byte) error {
	return errNotImplemented
}
