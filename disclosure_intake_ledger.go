package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidAsset       = errors.New("disclosure: asset id is required")
	ErrInvalidDefect      = errors.New("disclosure: defect type is required")
	ErrInvalidFingerprint = errors.New("disclosure: evidence fingerprint is required")
	ErrInvalidReporter    = errors.New("disclosure: reporter id is required")
	ErrCaseNotFound       = errors.New("disclosure: case not found")
	ErrInvalidSeverity    = errors.New("disclosure: unsupported severity")
	ErrNoPublicSummary    = errors.New("disclosure: no approved public summary")
	ErrCloseRequiresProof = errors.New("disclosure: close requires verification or risk acceptance")
	ErrCaseClosed         = errors.New("disclosure: case is closed")
	ErrBadSnapshot        = errors.New("disclosure: malformed snapshot payload")
)

const (
	CaseOpen    = "open"
	CaseTriaged = "triaged"
	CaseFixed   = "fixed"
	CaseClosed  = "closed"

	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
	SeverityLow      = "low"
)

// LedgerConfig bounds how much evidence one case may accumulate.
type LedgerConfig struct {
	MaxSourcesPerCase int
	EmbargoDefault    time.Duration
}

// Material is one piece of reproduction evidence attached to a report.
type Material struct {
	Name      string
	Digest    string
	Sensitive bool
}

// Source records who reported a case and through which channel.
type Source struct {
	ReporterID  string
	Anonymous   bool
	Channel     string
	ReportedAt  time.Time
	Materials   []Material
	EvidenceKey string
}

// Report is one inbound external disclosure.
type Report struct {
	AssetID          string
	DefectType       string
	Fingerprint      string
	ReporterID       string
	Anonymous        bool
	Channel          string
	Materials        []Material
	ReportedAt       time.Time
	AffectedVersions []string
}

// Notice is one recorded contact with a reporter.
type Notice struct {
	ID         string
	CaseID     string
	ReporterID string
	Channel    string
	Content    string
	At         time.Time
	Confirmed  bool
}

// Case is the live disclosure record with merge, embargo and closure state.
type Case struct {
	ID               string
	AssetID          string
	DefectType       string
	Fingerprint      string
	Severity         string
	Exploitable      bool
	State            string
	Sources          []Source
	Evidence         int
	AffectedVersions []string
	Deadline         time.Time
	EmbargoUntil     time.Time
	PublicSummary    string
	FixTicket        string
	Verification     string
	VerifiedAt       time.Time
	RiskAccepted     bool
	RiskAcceptReason string
	Notices          []Notice
	SubCases         []string
	ParentCase       string
	MergeChain       []string
	ClosedAt         time.Time
}

type DisclosureIntakeLedger struct {
	cfg LedgerConfig
}

func NewDisclosureIntakeLedger(cfg LedgerConfig) *DisclosureIntakeLedger {
	return &DisclosureIntakeLedger{cfg: cfg}
}

func (l *DisclosureIntakeLedger) Intake(report Report) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) Dedupe(assetID, defectType, fingerprint string) (Case, bool) {
	return Case{}, false
}

func (l *DisclosureIntakeLedger) Triage(caseID, severity string, exploitable bool, at time.Time) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) Embargo(caseID string, until time.Time, publicSummary string, at time.Time) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) Link(caseID, fixTicket, verification string, at time.Time) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) Notify(caseID, reporterID, channel, content string, at time.Time) (Notice, error) {
	return Notice{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) PublicSummary(caseID string, at time.Time) (string, error) {
	return "", errNotImplemented
}

func (l *DisclosureIntakeLedger) AcceptRisk(caseID, reason, actor string, at time.Time) (Case, error) {
	return Case{}, errNotImplemented
}

func (l *DisclosureIntakeLedger) Close(caseID, actor string, at time.Time) error {
	return errNotImplemented
}

func (l *DisclosureIntakeLedger) Sources(caseID string) []Source {
	return nil
}

func (l *DisclosureIntakeLedger) Get(caseID string) (Case, bool) {
	return Case{}, false
}

func (l *DisclosureIntakeLedger) SplitByVersion(caseID string, versions []string, at time.Time) ([]Case, error) {
	return nil, errNotImplemented
}

func (l *DisclosureIntakeLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *DisclosureIntakeLedger) Restore(data []byte) error {
	return errNotImplemented
}
