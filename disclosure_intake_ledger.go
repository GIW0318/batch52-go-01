package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidAsset             = errors.New("disclosure: asset id is required")
	ErrInvalidDefect            = errors.New("disclosure: defect type is required")
	ErrInvalidFingerprint       = errors.New("disclosure: evidence fingerprint is required")
	ErrInvalidReporter          = errors.New("disclosure: reporter id is required")
	ErrCaseNotFound             = errors.New("disclosure: case not found")
	ErrInvalidSeverity          = errors.New("disclosure: unsupported severity")
	ErrNoPublicSummary          = errors.New("disclosure: no approved public summary")
	ErrCloseRequiresProof       = errors.New("disclosure: close requires verification or risk acceptance")
	ErrCaseClosed               = errors.New("disclosure: case is closed")
	ErrBadSnapshot              = errors.New("disclosure: malformed snapshot payload")
	ErrSourceLimit              = errors.New("disclosure: source limit reached")
	ErrEvidenceLimit            = errors.New("disclosure: evidence limit reached")
	ErrRiskAcceptanceIncomplete = errors.New("disclosure: risk acceptance requires a reason and approver")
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

	defaultMaxSourcesPerCase = 64
	defaultEmbargoDuration   = 7 * 24 * time.Hour
	snapshotVersion          = 1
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
	RiskAcceptActor  string
	RiskAcceptedAt   time.Time
	Notices          []Notice
	SubCases         []string
	ParentCase       string
	MergeChain       []string
	ClosedAt         time.Time
	ClosedBy         string
}

type disclosureSnapshot struct {
	Version    int    `json:"version"`
	NextCase   uint64 `json:"next_case"`
	NextNotice uint64 `json:"next_notice"`
	Cases      []Case `json:"cases"`
}

type DisclosureIntakeLedger struct {
	mu         sync.RWMutex
	cfg        LedgerConfig
	cases      map[string]*Case
	dedupe     map[string]string
	nextCase   uint64
	nextNotice uint64
}

func NewDisclosureIntakeLedger(cfg LedgerConfig) *DisclosureIntakeLedger {
	if cfg.MaxSourcesPerCase <= 0 {
		cfg.MaxSourcesPerCase = defaultMaxSourcesPerCase
	}
	if cfg.EmbargoDefault <= 0 {
		cfg.EmbargoDefault = defaultEmbargoDuration
	}
	return &DisclosureIntakeLedger{
		cfg:        cfg,
		cases:      make(map[string]*Case),
		dedupe:     make(map[string]string),
		nextCase:   1,
		nextNotice: 1,
	}
}

func (l *DisclosureIntakeLedger) Intake(report Report) (Case, error) {
	report.AssetID = strings.TrimSpace(report.AssetID)
	report.DefectType = strings.TrimSpace(report.DefectType)
	report.Fingerprint = strings.TrimSpace(report.Fingerprint)
	report.ReporterID = strings.TrimSpace(report.ReporterID)

	if report.AssetID == "" {
		return Case{}, ErrInvalidAsset
	}
	if report.DefectType == "" {
		return Case{}, ErrInvalidDefect
	}
	if report.Fingerprint == "" {
		return Case{}, ErrInvalidFingerprint
	}
	if report.ReporterID == "" {
		return Case{}, ErrInvalidReporter
	}

	key := dedupeKey(report.AssetID, report.DefectType, report.Fingerprint)

	l.mu.Lock()
	defer l.mu.Unlock()

	if id, ok := l.dedupe[key]; ok {
		c, exists := l.cases[id]
		if !exists {
			return Case{}, ErrCaseNotFound
		}
		if c.State == CaseClosed {
			sourceIndex := findSource(c.Sources, report.ReporterID)
			if sourceIndex < 0 {
				return Case{}, ErrCaseClosed
			}
			if report.Anonymous && !c.Sources[sourceIndex].Anonymous {
				c.Sources[sourceIndex].Anonymous = true
				redactAnonymousCase(c)
			}
			return cloneCase(*c), nil
		}

		sourceIndex := findSource(c.Sources, report.ReporterID)
		if sourceIndex < 0 {
			if len(c.Sources) >= l.cfg.MaxSourcesPerCase {
				return Case{}, ErrSourceLimit
			}
			if c.Evidence >= l.cfg.MaxSourcesPerCase {
				return Case{}, ErrEvidenceLimit
			}
			c.Sources = append(c.Sources, sourceFromReport(report))
			c.Evidence++
		} else {
			mergeMaterials(&c.Sources[sourceIndex], report.Materials)
			if report.Anonymous && !c.Sources[sourceIndex].Anonymous {
				c.Sources[sourceIndex].Anonymous = true
				redactAnonymousCase(c)
			}
		}

		c.AffectedVersions = mergeVersions(c.AffectedVersions, report.AffectedVersions)
		redactAnonymousCase(c)
		return cloneCase(*c), nil
	}

	id := l.allocateCaseIDLocked()
	c := &Case{
		ID:               id,
		AssetID:          report.AssetID,
		DefectType:       report.DefectType,
		Fingerprint:      report.Fingerprint,
		State:            CaseOpen,
		Sources:          []Source{sourceFromReport(report)},
		Evidence:         1,
		AffectedVersions: mergeVersions(nil, report.AffectedVersions),
	}
	l.cases[id] = c
	l.dedupe[key] = id
	return cloneCase(*c), nil
}

func (l *DisclosureIntakeLedger) Dedupe(assetID, defectType, fingerprint string) (Case, bool) {
	key := dedupeKey(strings.TrimSpace(assetID), strings.TrimSpace(defectType), strings.TrimSpace(fingerprint))

	l.mu.RLock()
	defer l.mu.RUnlock()

	id, ok := l.dedupe[key]
	if !ok {
		return Case{}, false
	}
	c, ok := l.cases[id]
	if !ok {
		return Case{}, false
	}
	return cloneCase(*c), true
}

func (l *DisclosureIntakeLedger) Triage(caseID, severity string, exploitable bool, at time.Time) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok || c.State == CaseClosed {
		return Case{}, ErrCaseNotFound
	}

	normalized := strings.ToLower(strings.TrimSpace(severity))
	var window time.Duration
	switch normalized {
	case SeverityCritical:
		window = 24 * time.Hour
	case SeverityHigh:
		window = 72 * time.Hour
	case SeverityMedium:
		window = 7 * 24 * time.Hour
	case SeverityLow:
		window = 30 * 24 * time.Hour
	default:
		return Case{}, ErrInvalidSeverity
	}

	c.Severity = normalized
	c.Exploitable = exploitable
	c.Deadline = at.Add(window)
	if c.State == CaseOpen || c.State == CaseTriaged {
		c.State = CaseTriaged
	}
	return cloneCase(*c), nil
}

func (l *DisclosureIntakeLedger) Embargo(caseID string, until time.Time, publicSummary string, at time.Time) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok || c.State == CaseClosed {
		return Case{}, ErrCaseNotFound
	}

	publicSummary = strings.TrimSpace(publicSummary)
	if publicSummary == "" {
		return Case{}, ErrNoPublicSummary
	}

	maxUntil := at.Add(l.cfg.EmbargoDefault)
	if until.IsZero() || until.After(maxUntil) {
		until = maxUntil
	}
	c.EmbargoUntil = until
	c.PublicSummary = publicSummary
	return cloneCase(*c), nil
}

func (l *DisclosureIntakeLedger) Link(caseID, fixTicket, verification string, at time.Time) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok || c.State == CaseClosed {
		return Case{}, ErrCaseNotFound
	}

	c.FixTicket = strings.TrimSpace(fixTicket)
	c.Verification = strings.ToLower(strings.TrimSpace(verification))
	c.VerifiedAt = at
	if isVerificationPassed(c.Verification) {
		c.State = CaseFixed
	} else {
		c.State = CaseTriaged
	}
	redactAnonymousCase(c)
	return cloneCase(*c), nil
}

func (l *DisclosureIntakeLedger) Notify(caseID, reporterID, channel, content string, at time.Time) (Notice, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok || c.State == CaseClosed {
		return Notice{}, ErrCaseNotFound
	}

	reporterID = strings.TrimSpace(reporterID)
	content = strings.TrimSpace(content)
	redactAnonymousCase(c)
	for _, source := range c.Sources {
		if source.Anonymous {
			content = redactText(content, source.ReporterID)
			if reporterID == source.ReporterID {
				reporterID = ""
			}
		}
	}

	notice := Notice{
		ID:         l.allocateNoticeIDLocked(),
		CaseID:     caseID,
		ReporterID: reporterID,
		Channel:    strings.TrimSpace(channel),
		Content:    content,
		At:         at,
	}
	c.Notices = append(c.Notices, notice)
	return cloneNotice(notice), nil
}

func (l *DisclosureIntakeLedger) PublicSummary(caseID string, at time.Time) (string, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c, ok := l.cases[caseID]
	if !ok {
		return "", ErrCaseNotFound
	}
	if strings.TrimSpace(c.PublicSummary) == "" {
		return "", ErrNoPublicSummary
	}
	return c.PublicSummary, nil
}

func (l *DisclosureIntakeLedger) AcceptRisk(caseID, reason, actor string, at time.Time) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok {
		return Case{}, ErrCaseNotFound
	}
	if c.State == CaseClosed {
		return Case{}, ErrCaseClosed
	}

	reason = strings.TrimSpace(reason)
	actor = strings.TrimSpace(actor)
	if reason == "" || actor == "" {
		return Case{}, ErrRiskAcceptanceIncomplete
	}

	c.RiskAccepted = true
	c.RiskAcceptReason = reason
	c.RiskAcceptActor = actor
	c.RiskAcceptedAt = at
	return cloneCase(*c), nil
}

func (l *DisclosureIntakeLedger) Close(caseID, actor string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	c, ok := l.cases[caseID]
	if !ok {
		return ErrCaseNotFound
	}
	if c.State == CaseClosed {
		return ErrCaseClosed
	}
	if !caseHasCloseProof(c) {
		return ErrCloseRequiresProof
	}

	c.State = CaseClosed
	c.ClosedAt = at
	c.ClosedBy = strings.TrimSpace(actor)
	return nil
}

func (l *DisclosureIntakeLedger) Sources(caseID string) []Source {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c, ok := l.cases[caseID]
	if !ok {
		return nil
	}
	return cloneSources(c.Sources)
}

func (l *DisclosureIntakeLedger) Get(caseID string) (Case, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c, ok := l.cases[caseID]
	if !ok {
		return Case{}, false
	}
	return cloneCase(*c), true
}

func (l *DisclosureIntakeLedger) SplitByVersion(caseID string, versions []string, at time.Time) ([]Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	parent, ok := l.cases[caseID]
	if !ok {
		return nil, ErrCaseNotFound
	}

	requested := mergeVersions(nil, versions)
	if len(requested) == 0 {
		return []Case{}, nil
	}
	parent.AffectedVersions = mergeVersions(parent.AffectedVersions, requested)

	result := make([]Case, 0, len(requested))
	for _, version := range requested {
		if childID := findChildForVersion(l.cases, parent, version); childID != "" {
			result = append(result, cloneCase(*l.cases[childID]))
			continue
		}

		child := cloneCase(*parent)
		child.ID = l.allocateCaseIDLocked()
		child.AffectedVersions = []string{version}
		child.ParentCase = parent.ID
		child.SubCases = nil
		child.MergeChain = append(cloneStrings(parent.MergeChain), parent.ID)
		child.Notices = nil
		l.cases[child.ID] = &child
		parent.SubCases = append(parent.SubCases, child.ID)
		result = append(result, cloneCase(child))
	}
	return result, nil
}

func (l *DisclosureIntakeLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	snap := disclosureSnapshot{
		Version:    snapshotVersion,
		NextCase:   l.nextCase,
		NextNotice: l.nextNotice,
		Cases:      make([]Case, 0, len(l.cases)),
	}
	ids := make([]string, 0, len(l.cases))
	for id := range l.cases {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		snap.Cases = append(snap.Cases, cloneCase(*l.cases[id]))
	}
	l.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (l *DisclosureIntakeLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snap disclosureSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Cases == nil {
		return ErrBadSnapshot
	}

	cases := make(map[string]*Case, len(snap.Cases))
	var maxCaseID uint64
	noticeIDs := make(map[string]struct{})
	for i := range snap.Cases {
		c := cloneCase(snap.Cases[i])
		if !validRestoredCase(c) {
			return ErrBadSnapshot
		}
		if _, exists := cases[c.ID]; exists {
			return ErrBadSnapshot
		}
		cases[c.ID] = &c
		if n, ok := numericSuffix(c.ID, "case-"); ok && n > maxCaseID {
			maxCaseID = n
		}
		for _, notice := range c.Notices {
			if notice.ID == "" || notice.CaseID != c.ID {
				return ErrBadSnapshot
			}
			if _, exists := noticeIDs[notice.ID]; exists {
				return ErrBadSnapshot
			}
			noticeIDs[notice.ID] = struct{}{}
			if n, ok := numericSuffix(notice.ID, "notice-"); ok && n >= snap.NextNotice {
				snap.NextNotice = n + 1
			}
		}
	}

	for id, c := range cases {
		if c.ParentCase != "" {
			parent, ok := cases[c.ParentCase]
			if !ok || !containsString(parent.SubCases, id) {
				return ErrBadSnapshot
			}
		}
		for _, childID := range c.SubCases {
			child, ok := cases[childID]
			if !ok || child.ParentCase != id {
				return ErrBadSnapshot
			}
		}
	}

	dedupe := make(map[string]string)
	for _, c := range cases {
		if c.ParentCase != "" {
			continue
		}
		key := dedupeKey(c.AssetID, c.DefectType, c.Fingerprint)
		if existing, ok := dedupe[key]; ok && existing != c.ID {
			return ErrBadSnapshot
		}
		dedupe[key] = c.ID
	}

	nextCase := snap.NextCase
	if nextCase <= maxCaseID {
		nextCase = maxCaseID + 1
	}
	if nextCase == 0 {
		nextCase = 1
	}
	nextNotice := snap.NextNotice
	if nextNotice == 0 {
		nextNotice = 1
	}

	l.mu.Lock()
	l.cases = cases
	l.dedupe = dedupe
	l.nextCase = nextCase
	l.nextNotice = nextNotice
	l.mu.Unlock()
	return nil
}

func (l *DisclosureIntakeLedger) allocateCaseIDLocked() string {
	for {
		id := "case-" + strconv.FormatUint(l.nextCase, 10)
		l.nextCase++
		if _, exists := l.cases[id]; !exists {
			return id
		}
	}
}

func (l *DisclosureIntakeLedger) allocateNoticeIDLocked() string {
	id := "notice-" + strconv.FormatUint(l.nextNotice, 10)
	l.nextNotice++
	return id
}

func sourceFromReport(report Report) Source {
	return Source{
		ReporterID:  report.ReporterID,
		Anonymous:   report.Anonymous,
		Channel:     strings.TrimSpace(report.Channel),
		ReportedAt:  report.ReportedAt,
		Materials:   cloneMaterials(report.Materials),
		EvidenceKey: report.Fingerprint,
	}
}

func findSource(sources []Source, reporterID string) int {
	for i := range sources {
		if sources[i].ReporterID == reporterID {
			return i
		}
	}
	return -1
}

func mergeMaterials(source *Source, materials []Material) {
	for _, material := range materials {
		found := false
		for _, existing := range source.Materials {
			if existing.Name == material.Name && existing.Digest == material.Digest && existing.Sensitive == material.Sensitive {
				found = true
				break
			}
		}
		if !found {
			source.Materials = append(source.Materials, material)
		}
	}
}

func mergeVersions(existing, incoming []string) []string {
	result := make([]string, 0, len(existing)+len(incoming))
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, version := range append(cloneStrings(existing), incoming...) {
		version = strings.TrimSpace(version)
		if version == "" {
			continue
		}
		if _, ok := seen[version]; ok {
			continue
		}
		seen[version] = struct{}{}
		result = append(result, version)
	}
	return result
}

func dedupeKey(assetID, defectType, fingerprint string) string {
	return assetID + "\x00" + defectType + "\x00" + fingerprint
}

func isVerificationPassed(verification string) bool {
	switch strings.ToLower(strings.TrimSpace(verification)) {
	case "passed", "pass", "success", "succeeded", "verified", "fixed", "ok":
		return true
	default:
		return false
	}
}

func caseHasCloseProof(c *Case) bool {
	if c.RiskAccepted && strings.TrimSpace(c.RiskAcceptReason) != "" && strings.TrimSpace(c.RiskAcceptActor) != "" {
		return true
	}
	return strings.TrimSpace(c.FixTicket) != "" && isVerificationPassed(c.Verification)
}

func redactAnonymousCase(c *Case) {
	for _, source := range c.Sources {
		if !source.Anonymous || source.ReporterID == "" {
			continue
		}
		for i := range c.Notices {
			if c.Notices[i].ReporterID == source.ReporterID {
				c.Notices[i].ReporterID = ""
			}
			c.Notices[i].Content = redactText(c.Notices[i].Content, source.ReporterID)
		}
		c.FixTicket = redactText(c.FixTicket, source.ReporterID)
		c.Verification = redactText(c.Verification, source.ReporterID)
	}
}

func redactText(text, identifier string) string {
	if text == "" || identifier == "" {
		return text
	}
	return strings.ReplaceAll(text, identifier, "[redacted]")
}

func findChildForVersion(cases map[string]*Case, parent *Case, version string) string {
	for _, childID := range parent.SubCases {
		child, ok := cases[childID]
		if !ok || child.ParentCase != parent.ID {
			continue
		}
		if len(child.AffectedVersions) == 1 && child.AffectedVersions[0] == version {
			return childID
		}
	}
	return ""
}

func validRestoredCase(c Case) bool {
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.AssetID) == "" || strings.TrimSpace(c.DefectType) == "" || strings.TrimSpace(c.Fingerprint) == "" {
		return false
	}
	switch c.State {
	case CaseOpen, CaseTriaged, CaseFixed, CaseClosed:
	default:
		return false
	}
	switch c.Severity {
	case "", SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow:
	default:
		return false
	}
	if c.Evidence < 0 {
		return false
	}
	for _, source := range c.Sources {
		if strings.TrimSpace(source.ReporterID) == "" {
			return false
		}
	}
	return true
}

func numericSuffix(value, prefix string) (uint64, bool) {
	if !strings.HasPrefix(value, prefix) {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(value, prefix), 10, 64)
	return n, err == nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func cloneCase(c Case) Case {
	c.Sources = cloneSources(c.Sources)
	c.AffectedVersions = cloneStrings(c.AffectedVersions)
	c.Notices = cloneNotices(c.Notices)
	c.SubCases = cloneStrings(c.SubCases)
	c.MergeChain = cloneStrings(c.MergeChain)
	return c
}

func cloneSources(sources []Source) []Source {
	if sources == nil {
		return nil
	}
	out := make([]Source, len(sources))
	for i := range sources {
		out[i] = sources[i]
		out[i].Materials = cloneMaterials(sources[i].Materials)
	}
	return out
}

func cloneMaterials(materials []Material) []Material {
	if materials == nil {
		return nil
	}
	out := make([]Material, len(materials))
	copy(out, materials)
	return out
}

func cloneNotices(notices []Notice) []Notice {
	if notices == nil {
		return nil
	}
	out := make([]Notice, len(notices))
	copy(out, notices)
	return out
}

func cloneNotice(notice Notice) Notice {
	return notice
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}
