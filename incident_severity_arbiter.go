package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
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
	ErrCapacity            = errors.New("incident: record capacity limit reached")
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

	maxIncidentRecords     = 4096
	maxTimelineEntries     = 1024
	maxSourceEntries       = 512
	maxAutoEscalationSteps = 2
	snapshotVersion        = 1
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

	RelatedIncidentIDs []string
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
	mu           sync.RWMutex
	cfg          ArbiterConfig
	incidents    map[string]*Incident
	order        []string
	nextID       int
	groups       map[string]string
	groupMembers map[string][]string
}

type snapshotPayload struct {
	Version      int                 `json:"version"`
	Checksum     string              `json:"checksum"`
	Config       ArbiterConfig       `json:"config"`
	NextID       int                 `json:"next_id"`
	Order        []string            `json:"order"`
	Incidents    []Incident          `json:"incidents"`
	Groups       map[string]string   `json:"groups"`
	GroupMembers map[string][]string `json:"group_members"`
}

func NewIncidentSeverityArbiter(cfg ArbiterConfig) *IncidentSeverityArbiter {
	a := &IncidentSeverityArbiter{}
	a.cfg = normalizeConfig(cfg)
	a.incidents = make(map[string]*Incident)
	a.groups = make(map[string]string)
	a.groupMembers = make(map[string][]string)
	return a
}

func normalizeConfig(cfg ArbiterConfig) ArbiterConfig {
	if cfg.Sev1Deadline <= 0 {
		cfg.Sev1Deadline = 15 * time.Minute
	}
	if cfg.Sev2Deadline <= 0 {
		cfg.Sev2Deadline = time.Hour
	}
	if cfg.Sev3Deadline <= 0 {
		cfg.Sev3Deadline = 4 * time.Hour
	}
	if cfg.Sev4Deadline <= 0 {
		cfg.Sev4Deadline = 24 * time.Hour
	}
	if cfg.MaxAutoEscalations <= 0 {
		cfg.MaxAutoEscalations = maxAutoEscalationSteps
	}
	if cfg.MaxAutoEscalations > maxAutoEscalationSteps {
		cfg.MaxAutoEscalations = maxAutoEscalationSteps
	}
	return cfg
}

func (a *IncidentSeverityArbiter) ensureInitLocked() {
	if a.incidents == nil {
		a.incidents = make(map[string]*Incident)
	}
	if a.groups == nil {
		a.groups = make(map[string]string)
	}
	if a.groupMembers == nil {
		a.groupMembers = make(map[string][]string)
	}
	a.cfg = normalizeConfig(a.cfg)
}

func (a *IncidentSeverityArbiter) deadlineForLevel(level int) time.Duration {
	switch level {
	case Sev1:
		return a.cfg.Sev1Deadline
	case Sev2:
		return a.cfg.Sev2Deadline
	case Sev3:
		return a.cfg.Sev3Deadline
	default:
		return a.cfg.Sev4Deadline
	}
}

func dataScoreFor(class string) (int, bool) {
	switch class {
	case DataPublic:
		return 0, true
	case DataInternal:
		return 10, true
	case DataConfidential:
		return 25, true
	case DataRestricted:
		return 40, true
	default:
		return 0, false
	}
}

func dataClassRank(class string) int {
	switch class {
	case DataPublic:
		return 0
	case DataInternal:
		return 1
	case DataConfidential:
		return 2
	case DataRestricted:
		return 3
	default:
		return -1
	}
}

func levelForTotal(total int) int {
	switch {
	case total >= 70:
		return Sev1
	case total >= 50:
		return Sev2
	case total >= 25:
		return Sev3
	default:
		return Sev4
	}
}

func scoreIncident(inc *Incident) (ScoreResult, error) {
	dataScore, ok := dataScoreFor(inc.DataClass)
	if !ok {
		return ScoreResult{}, ErrInvalidDataClass
	}

	critical := 0
	for _, asset := range inc.Assets {
		if asset.Critical {
			critical++
		}
	}
	assetScore := len(inc.Assets)*4 + critical*5
	if assetScore > 30 {
		assetScore = 30
	}
	exploitScore := 0
	if inc.Exploitable {
		exploitScore = 20
	}
	total := dataScore + assetScore + exploitScore

	return ScoreResult{
		Level:        levelForTotal(total),
		DataScore:    dataScore,
		AssetScore:   assetScore,
		ExploitScore: exploitScore,
		Total:        total,
	}, nil
}

func normalizeAssets(assets []AssetImpact) ([]AssetImpact, error) {
	if len(assets) == 0 {
		return nil, ErrMissingAssets
	}
	out := make([]AssetImpact, 0, len(assets))
	for _, asset := range assets {
		asset.AssetID = strings.TrimSpace(asset.AssetID)
		asset.TenantID = strings.TrimSpace(asset.TenantID)
		if asset.AssetID == "" {
			return nil, ErrMissingAssets
		}
		out = append(out, asset)
	}
	return out, nil
}

func splitAssetsByTenant(assets []AssetImpact) ([]string, map[string][]AssetImpact) {
	order := make([]string, 0, len(assets))
	byTenant := make(map[string][]AssetImpact)
	for _, asset := range assets {
		if _, seen := byTenant[asset.TenantID]; !seen {
			order = append(order, asset.TenantID)
		}
		byTenant[asset.TenantID] = append(byTenant[asset.TenantID], asset)
	}
	return order, byTenant
}

func primaryTenant(assets []AssetImpact) string {
	if len(assets) == 0 {
		return ""
	}
	return assets[0].TenantID
}

func assetsForTenant(assets []AssetImpact, tenant string) []AssetImpact {
	out := make([]AssetImpact, 0)
	for _, asset := range assets {
		if asset.TenantID == tenant {
			out = append(out, asset)
		}
	}
	return out
}

func sameTenant(assets []AssetImpact) (string, bool) {
	tenant := primaryTenant(assets)
	for _, asset := range assets {
		if asset.TenantID != tenant {
			return "", false
		}
	}
	return tenant, true
}

func cloneIncident(inc Incident) Incident {
	out := inc
	out.Assets = append([]AssetImpact(nil), inc.Assets...)
	out.Sources = append([]string(nil), inc.Sources...)
	out.Timeline = append([]TimelineEntry(nil), inc.Timeline...)
	out.RelatedIncidentIDs = append([]string(nil), inc.RelatedIncidentIDs...)
	return out
}

func cloneTimeline(entries []TimelineEntry) []TimelineEntry {
	if len(entries) > maxTimelineEntries {
		entries = entries[:maxTimelineEntries]
	}
	return append([]TimelineEntry(nil), entries...)
}

func (a *IncidentSeverityArbiter) allocateIDLocked() string {
	for {
		a.nextID++
		id := fmt.Sprintf("inc-%06d", a.nextID)
		if _, exists := a.incidents[id]; !exists {
			return id
		}
	}
}

func (a *IncidentSeverityArbiter) addIncidentLocked(inc *Incident) {
	a.incidents[inc.ID] = inc
	a.order = append(a.order, inc.ID)
	a.groups[inc.ID] = inc.ID
	a.groupMembers[inc.ID] = []string{inc.ID}
}

func (a *IncidentSeverityArbiter) appendGroupTimelineLocked(incidentID string, entry TimelineEntry) {
	group := a.groups[incidentID]
	if group == "" {
		group = incidentID
	}
	members := a.groupMembers[group]
	if len(members) == 0 {
		members = []string{incidentID}
	}
	for _, id := range members {
		inc := a.incidents[id]
		if inc != nil && len(inc.Timeline) >= maxTimelineEntries {
			return
		}
	}
	for _, id := range members {
		inc := a.incidents[id]
		if inc == nil {
			continue
		}
		inc.Timeline = append(inc.Timeline, entry)
	}
}

func (a *IncidentSeverityArbiter) syncRelatedLocked(group string) {
	members := a.groupMembers[group]
	for _, id := range members {
		inc := a.incidents[id]
		if inc == nil {
			continue
		}
		related := make([]string, 0, len(members)-1)
		for _, other := range members {
			if other != id {
				related = append(related, other)
			}
		}
		if len(related) == 0 {
			related = nil
		}
		inc.RelatedIncidentIDs = related
	}
}

func (a *IncidentSeverityArbiter) findTenantIncidentLocked(group, tenant, rootCause, excludeID string) *Incident {
	for _, id := range a.groupMembers[group] {
		if id == excludeID {
			continue
		}
		inc := a.incidents[id]
		if inc == nil || inc.State == IncidentMerged || inc.State == IncidentClosed {
			continue
		}
		if inc.RootCause != rootCause {
			continue
		}
		assetTenant, single := sameTenant(inc.Assets)
		if single && assetTenant == tenant {
			return inc
		}
	}
	return nil
}

func (a *IncidentSeverityArbiter) Declare(req IncidentRequest) (Incident, error) {
	eventType := strings.TrimSpace(req.Type)
	if eventType == "" {
		return Incident{}, ErrInvalidType
	}
	rootCause := strings.TrimSpace(req.RootCause)
	if rootCause == "" {
		return Incident{}, ErrInvalidRootCause
	}
	assets, err := normalizeAssets(req.Assets)
	if err != nil {
		return Incident{}, err
	}

	dataClass := strings.TrimSpace(req.DataClass)
	pending := false
	if dataClass == "" {
		dataClass = DataRestricted
		pending = true
	}
	if _, ok := dataScoreFor(dataClass); !ok {
		return Incident{}, ErrInvalidDataClass
	}

	at := req.ReportedAt
	if at.IsZero() {
		at = time.Now()
	}
	tenantOrder, byTenant := splitAssetsByTenant(assets)
	if len(tenantOrder) == 0 {
		return Incident{}, ErrMissingAssets
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitLocked()
	if len(a.incidents)+len(tenantOrder) > maxIncidentRecords {
		return Incident{}, ErrCapacity
	}

	primaryAssets := byTenant[tenantOrder[0]]
	primary := &Incident{
		ID:               a.allocateIDLocked(),
		Type:             eventType,
		RootCause:        rootCause,
		Assets:           append([]AssetImpact(nil), primaryAssets...),
		DataClass:        dataClass,
		DataClassPending: pending,
		Exploitable:      req.Exploitable,
		State:            IncidentOpen,
		Sources:          nil,
		Timeline: []TimelineEntry{{
			Kind:   "declared",
			At:     at,
			Detail: fmt.Sprintf("type=%s root-cause=%s data-class=%s", eventType, rootCause, dataClass),
		}},
	}
	primary.Sources = []string{primary.ID}
	score, err := scoreIncident(primary)
	if err != nil {
		return Incident{}, err
	}
	primary.Level = score.Level
	primary.Deadline = at.Add(a.deadlineForLevel(score.Level))
	a.addIncidentLocked(primary)
	group := primary.ID

	relatedByTenant := make(map[string]string, len(tenantOrder)-1)
	for _, tenant := range tenantOrder[1:] {
		related := &Incident{
			ID:               a.allocateIDLocked(),
			Type:             eventType,
			RootCause:        rootCause,
			Assets:           append([]AssetImpact(nil), byTenant[tenant]...),
			DataClass:        dataClass,
			DataClassPending: pending,
			Exploitable:      req.Exploitable,
			State:            IncidentOpen,
			Sources:          nil,
			Timeline:         cloneTimeline(primary.Timeline),
		}
		related.Sources = []string{related.ID}
		relatedScore, err := scoreIncident(related)
		if err != nil {
			return Incident{}, err
		}
		related.Level = relatedScore.Level
		related.Deadline = at.Add(a.deadlineForLevel(relatedScore.Level))
		a.incidents[related.ID] = related
		a.order = append(a.order, related.ID)
		a.groups[related.ID] = group
		a.groupMembers[group] = append(a.groupMembers[group], related.ID)
		relatedByTenant[tenant] = related.ID
	}

	a.syncRelatedLocked(group)
	for _, tenant := range tenantOrder[1:] {
		a.appendGroupTimelineLocked(primary.ID, TimelineEntry{
			Kind:   "tenant-split",
			At:     at,
			Actor:  "arbiter",
			Detail: fmt.Sprintf("tenant=%s incident=%s", tenant, relatedByTenant[tenant]),
		})
	}

	return cloneIncident(*primary), nil
}

func (a *IncidentSeverityArbiter) Score(incidentID string) (ScoreResult, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return ScoreResult{}, ErrIncidentNotFound
	}
	return scoreIncident(inc)
}

func (a *IncidentSeverityArbiter) setImpactLocked(inc *Incident, assets []AssetImpact, at time.Time) error {
	inc.Assets = append([]AssetImpact(nil), assets...)
	score, err := scoreIncident(inc)
	if err != nil {
		return err
	}

	oldLevel := inc.Level
	switch {
	case score.Level < oldLevel:
		inc.Level = score.Level
		inc.ReviewPending = false
		inc.Deadline = at.Add(a.deadlineForLevel(score.Level))
		a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
			Kind:   "impact-increase",
			At:     at,
			Actor:  "arbiter",
			Detail: fmt.Sprintf("level=%d score=%d", score.Level, score.Total),
		})
	case score.Level > oldLevel:
		inc.ReviewPending = true
		a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
			Kind:   "impact-decrease",
			At:     at,
			Actor:  "arbiter",
			Detail: fmt.Sprintf("level=%d remains pending review, score=%d", oldLevel, score.Total),
		})
	default:
		inc.ReviewPending = false
		a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
			Kind:   "impact-updated",
			At:     at,
			Actor:  "arbiter",
			Detail: fmt.Sprintf("level=%d score=%d", oldLevel, score.Total),
		})
	}
	return nil
}

func (a *IncidentSeverityArbiter) SetImpact(incidentID string, assets []AssetImpact, at time.Time) (Incident, error) {
	normalized, err := normalizeAssets(assets)
	if err != nil {
		return Incident{}, err
	}
	if at.IsZero() {
		at = time.Now()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	switch inc.State {
	case IncidentClosed:
		return Incident{}, ErrIncidentClosed
	case IncidentMerged:
		return Incident{}, ErrAlreadyMerged
	}

	group := a.groups[incidentID]
	if group == "" {
		group = incidentID
	}
	tenant := primaryTenant(inc.Assets)
	if tenant == "" && len(normalized) > 0 {
		tenant = normalized[0].TenantID
	}

	inputOrder, inputByTenant := splitAssetsByTenant(normalized)
	effective := make(map[string][]AssetImpact)
	order := make([]string, 0, len(inputOrder)+1)
	if tenant != "" {
		if assets, ok := inputByTenant[tenant]; ok {
			effective[tenant] = assets
		} else {
			effective[tenant] = assetsForTenant(inc.Assets, tenant)
		}
		order = append(order, tenant)
	}
	for _, inputTenant := range inputOrder {
		if inputTenant == tenant {
			continue
		}
		effective[inputTenant] = inputByTenant[inputTenant]
		order = append(order, inputTenant)
	}
	for _, existingAsset := range inc.Assets {
		existingTenant := existingAsset.TenantID
		if _, ok := effective[existingTenant]; ok {
			continue
		}
		effective[existingTenant] = assetsForTenant(inc.Assets, existingTenant)
		order = append(order, existingTenant)
	}
	if len(order) == 0 {
		return Incident{}, ErrMissingAssets
	}

	if len(order) == 1 && order[0] == tenant {
		if err := a.setImpactLocked(inc, effective[tenant], at); err != nil {
			return Incident{}, err
		}
		return cloneIncident(*inc), nil
	}

	newRelated := 0
	for _, affectedTenant := range order {
		if affectedTenant == tenant {
			continue
		}
		if a.findTenantIncidentLocked(group, affectedTenant, inc.RootCause, inc.ID) == nil {
			newRelated++
		}
	}
	if len(a.incidents)+newRelated > maxIncidentRecords {
		return Incident{}, ErrCapacity
	}

	if primaryAssets, ok := effective[tenant]; ok {
		if err := a.setImpactLocked(inc, primaryAssets, at); err != nil {
			return Incident{}, err
		}
	}

	for _, affectedTenant := range order {
		if affectedTenant == tenant {
			continue
		}
		related := a.findTenantIncidentLocked(group, affectedTenant, inc.RootCause, inc.ID)
		if related != nil {
			if err := a.setImpactLocked(related, effective[affectedTenant], at); err != nil {
				return Incident{}, err
			}
			continue
		}

		related = &Incident{
			ID:               a.allocateIDLocked(),
			Type:             inc.Type,
			RootCause:        inc.RootCause,
			Assets:           append([]AssetImpact(nil), effective[affectedTenant]...),
			DataClass:        inc.DataClass,
			DataClassPending: inc.DataClassPending,
			Exploitable:      inc.Exploitable,
			State:            IncidentOpen,
			Sources:          nil,
			Timeline:         cloneTimeline(inc.Timeline),
		}
		related.Sources = []string{related.ID}
		score, err := scoreIncident(related)
		if err != nil {
			return Incident{}, err
		}
		related.Level = score.Level
		related.Deadline = at.Add(a.deadlineForLevel(score.Level))
		a.incidents[related.ID] = related
		a.order = append(a.order, related.ID)
		a.groups[related.ID] = group
		a.groupMembers[group] = append(a.groupMembers[group], related.ID)
		a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
			Kind:   "tenant-split",
			At:     at,
			Actor:  "arbiter",
			Detail: fmt.Sprintf("tenant=%s incident=%s", affectedTenant, related.ID),
		})
	}

	a.syncRelatedLocked(group)
	return cloneIncident(*inc), nil
}

func (a *IncidentSeverityArbiter) Merge(primaryID, duplicateID string, at time.Time) (Incident, error) {
	if primaryID == "" || duplicateID == "" || primaryID == duplicateID {
		return Incident{}, ErrMergeInvalid
	}
	if at.IsZero() {
		at = time.Now()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	primary, ok := a.incidents[primaryID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	duplicate, ok := a.incidents[duplicateID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	if duplicate.State == IncidentMerged || primary.State == IncidentMerged {
		return Incident{}, ErrAlreadyMerged
	}
	if primary.State == IncidentClosed || duplicate.State == IncidentClosed {
		return Incident{}, ErrMergeInvalid
	}
	if primary.RootCause != duplicate.RootCause {
		return Incident{}, ErrMergeInvalid
	}
	primaryTenantID, primarySingle := sameTenant(primary.Assets)
	duplicateTenantID, duplicateSingle := sameTenant(duplicate.Assets)
	if !primarySingle || !duplicateSingle || primaryTenantID != duplicateTenantID {
		return Incident{}, ErrMergeInvalid
	}

	sources := make([]string, 0, len(primary.Sources)+len(duplicate.Sources)+2)
	seen := make(map[string]bool)
	addSource := func(id string) bool {
		if id == "" || seen[id] {
			return true
		}
		if len(sources) >= maxSourceEntries {
			return false
		}
		seen[id] = true
		sources = append(sources, id)
		return true
	}
	addSource(primary.ID)
	for _, source := range primary.Sources {
		if !addSource(source) {
			return Incident{}, ErrMergeInvalid
		}
	}
	addSource(duplicate.ID)
	for _, source := range duplicate.Sources {
		if !addSource(source) {
			return Incident{}, ErrMergeInvalid
		}
	}

	oldLevel := primary.Level
	if duplicate.Level < primary.Level {
		primary.Level = duplicate.Level
	}

	primaryRank := dataClassRank(primary.DataClass)
	duplicateRank := dataClassRank(duplicate.DataClass)
	if duplicateRank > primaryRank {
		primary.DataClass = duplicate.DataClass
		primary.DataClassPending = duplicate.DataClassPending
	} else if duplicateRank == primaryRank {
		primary.DataClassPending = primary.DataClassPending && duplicate.DataClassPending
	}
	primary.Exploitable = primary.Exploitable || duplicate.Exploitable
	mergedScore, err := scoreIncident(primary)
	if err != nil {
		return Incident{}, err
	}
	if mergedScore.Level < primary.Level {
		primary.Level = mergedScore.Level
	}
	if primary.Level < oldLevel {
		primary.Deadline = at.Add(a.deadlineForLevel(primary.Level))
	}
	primary.Sources = sources
	for _, candidate := range a.incidents {
		if candidate.ID != primary.ID && candidate.MergedInto == duplicate.ID {
			candidate.MergedInto = primary.ID
		}
	}
	duplicate.State = IncidentMerged
	duplicate.MergedInto = primary.ID

	a.appendGroupTimelineLocked(primary.ID, TimelineEntry{
		Kind:   "merged",
		At:     at,
		Actor:  "arbiter",
		Detail: fmt.Sprintf("duplicate=%s level=%d", duplicate.ID, primary.Level),
	})
	a.appendGroupTimelineLocked(duplicate.ID, TimelineEntry{
		Kind:   "merged-into",
		At:     at,
		Actor:  "arbiter",
		Detail: fmt.Sprintf("primary=%s", primary.ID),
	})

	return cloneIncident(*primary), nil
}

func (a *IncidentSeverityArbiter) Escalate(incidentID string, at time.Time) (Escalation, error) {
	if at.IsZero() {
		at = time.Now()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return Escalation{}, ErrIncidentNotFound
	}
	switch inc.State {
	case IncidentClosed:
		return Escalation{}, ErrIncidentClosed
	case IncidentMerged:
		return Escalation{}, ErrAlreadyMerged
	case IncidentAcknowledged:
		return Escalation{}, ErrAlreadyAcknowledged
	}
	if at.Before(inc.Deadline) {
		return Escalation{}, ErrNotDue
	}
	if inc.Escalations >= a.cfg.MaxAutoEscalations || inc.Level <= Sev1 {
		return Escalation{}, ErrEscalationLimit
	}

	from := inc.Level
	to := from - 1
	inc.Level = to
	inc.Escalations++
	inc.State = IncidentEscalated
	inc.Deadline = at.Add(a.deadlineForLevel(to))
	escalation := Escalation{
		IncidentID: inc.ID,
		From:       from,
		To:         to,
		At:         at,
		Reason:     "response deadline exceeded",
	}
	a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
		Kind:   "escalated",
		At:     at,
		Actor:  "arbiter",
		Detail: fmt.Sprintf("level=%d->%d", from, to),
	})
	return escalation, nil
}

func (a *IncidentSeverityArbiter) Acknowledge(incidentID, responder string, at time.Time) (Incident, error) {
	if at.IsZero() {
		at = time.Now()
	}
	responder = strings.TrimSpace(responder)

	a.mu.Lock()
	defer a.mu.Unlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	switch inc.State {
	case IncidentClosed:
		return Incident{}, ErrIncidentClosed
	case IncidentMerged:
		return Incident{}, ErrAlreadyMerged
	case IncidentAcknowledged:
		return Incident{}, ErrAlreadyAcknowledged
	}
	inc.State = IncidentAcknowledged
	inc.AcknowledgedAt = at
	a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
		Kind:   "acknowledged",
		At:     at,
		Actor:  responder,
		Detail: "response clock stopped",
	})
	return cloneIncident(*inc), nil
}

func (a *IncidentSeverityArbiter) Downgrade(incidentID string, level int, reviewer, note string, at time.Time) (Incident, error) {
	reviewer = strings.TrimSpace(reviewer)
	note = strings.TrimSpace(note)
	if reviewer == "" || note == "" {
		return Incident{}, ErrDowngradeReview
	}
	if level < Sev1 || level > Sev4 {
		return Incident{}, ErrDowngradeDirection
	}
	if at.IsZero() {
		at = time.Now()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	switch inc.State {
	case IncidentClosed:
		return Incident{}, ErrIncidentClosed
	case IncidentMerged:
		return Incident{}, ErrAlreadyMerged
	}
	if level <= inc.Level {
		return Incident{}, ErrDowngradeDirection
	}

	oldLevel := inc.Level
	inc.Level = level
	inc.ReviewPending = false
	inc.Deadline = at.Add(a.deadlineForLevel(level))
	a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
		Kind:   "downgraded",
		At:     at,
		Actor:  reviewer,
		Detail: fmt.Sprintf("level=%d->%d note=%s", oldLevel, level, note),
	})
	return cloneIncident(*inc), nil
}

func (a *IncidentSeverityArbiter) Close(incidentID, actor, disposition, retrospective string, at time.Time) error {
	if at.IsZero() {
		at = time.Now()
	}
	disposition = strings.TrimSpace(disposition)
	retrospective = strings.TrimSpace(retrospective)

	a.mu.Lock()
	defer a.mu.Unlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return ErrIncidentNotFound
	}
	switch inc.State {
	case IncidentClosed:
		return ErrIncidentClosed
	case IncidentMerged:
		return ErrAlreadyMerged
	}
	if disposition == "" || retrospective == "" {
		return ErrCloseRequiresProof
	}

	inc.State = IncidentClosed
	inc.Disposition = disposition
	inc.Retrospective = retrospective
	inc.ClosedAt = at
	inc.ReviewPending = false
	a.appendGroupTimelineLocked(inc.ID, TimelineEntry{
		Kind:   "closed",
		At:     at,
		Actor:  strings.TrimSpace(actor),
		Detail: fmt.Sprintf("disposition=%s retrospective=%s", disposition, retrospective),
	})
	return nil
}

func (a *IncidentSeverityArbiter) Get(incidentID string) (Incident, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return Incident{}, false
	}
	return cloneIncident(*inc), true
}

func (a *IncidentSeverityArbiter) TimelineFor(incidentID string) []TimelineEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	inc, ok := a.incidents[incidentID]
	if !ok {
		return nil
	}
	return append([]TimelineEntry(nil), inc.Timeline...)
}

func (a *IncidentSeverityArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitLocked()

	payload := snapshotPayload{
		Version:      snapshotVersion,
		Config:       a.cfg,
		NextID:       a.nextID,
		Order:        append([]string(nil), a.order...),
		Incidents:    make([]Incident, 0, len(a.incidents)),
		Groups:       make(map[string]string, len(a.groups)),
		GroupMembers: make(map[string][]string, len(a.groupMembers)),
	}
	for _, id := range a.order {
		inc, ok := a.incidents[id]
		if !ok {
			continue
		}
		payload.Incidents = append(payload.Incidents, cloneIncident(*inc))
	}
	for id, group := range a.groups {
		payload.Groups[id] = group
	}
	for group, members := range a.groupMembers {
		payload.GroupMembers[group] = append([]string(nil), members...)
	}

	data, err := marshalSnapshot(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	payload.Checksum = hex.EncodeToString(sum[:])
	data, err = json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func marshalSnapshot(payload snapshotPayload) ([]byte, error) {
	payload.Checksum = ""
	return json.Marshal(payload)
}

func (a *IncidentSeverityArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Checksum == "" {
		return ErrBadSnapshot
	}
	expected, err := marshalSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(expected)
	if payload.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.Config.Sev1Deadline <= 0 || payload.Config.Sev2Deadline <= 0 ||
		payload.Config.Sev3Deadline <= 0 || payload.Config.Sev4Deadline <= 0 ||
		payload.Config.MaxAutoEscalations <= 0 || payload.Config.MaxAutoEscalations > maxAutoEscalationSteps {
		return ErrBadSnapshot
	}
	if len(payload.Incidents) > maxIncidentRecords {
		return ErrBadSnapshot
	}
	if len(payload.Order) != len(payload.Incidents) {
		return ErrBadSnapshot
	}

	incidents := make(map[string]*Incident, len(payload.Incidents))
	for i := range payload.Incidents {
		inc := cloneIncident(payload.Incidents[i])
		if inc.ID == "" || strings.TrimSpace(inc.Type) == "" || strings.TrimSpace(inc.RootCause) == "" {
			return ErrBadSnapshot
		}
		if len(inc.Assets) == 0 {
			return ErrBadSnapshot
		}
		if _, ok := dataScoreFor(inc.DataClass); !ok {
			return ErrBadSnapshot
		}
		if inc.Level < Sev1 || inc.Level > Sev4 {
			return ErrBadSnapshot
		}
		if inc.Deadline.IsZero() || len(inc.Sources) == 0 {
			return ErrBadSnapshot
		}
		switch inc.State {
		case IncidentOpen, IncidentAcknowledged, IncidentEscalated, IncidentClosed, IncidentMerged:
		default:
			return ErrBadSnapshot
		}
		if len(inc.Timeline) > maxTimelineEntries || len(inc.Sources) > maxSourceEntries || len(inc.RelatedIncidentIDs) > maxIncidentRecords {
			return ErrBadSnapshot
		}
		if _, exists := incidents[inc.ID]; exists {
			return ErrBadSnapshot
		}
		incidents[inc.ID] = &inc
	}

	seenOrder := make(map[string]bool, len(payload.Order))
	for _, id := range payload.Order {
		if seenOrder[id] {
			return ErrBadSnapshot
		}
		if _, ok := incidents[id]; !ok {
			return ErrBadSnapshot
		}
		seenOrder[id] = true
	}
	if len(seenOrder) != len(incidents) {
		return ErrBadSnapshot
	}

	for _, inc := range incidents {
		for _, source := range inc.Sources {
			if _, ok := incidents[source]; !ok {
				return ErrBadSnapshot
			}
		}
		for _, relatedID := range inc.RelatedIncidentIDs {
			if _, ok := incidents[relatedID]; !ok {
				return ErrBadSnapshot
			}
		}
		if inc.State == IncidentMerged {
			target, ok := incidents[inc.MergedInto]
			if !ok || target.State == IncidentMerged {
				return ErrBadSnapshot
			}
		} else if inc.MergedInto != "" {
			return ErrBadSnapshot
		}
	}

	groups := make(map[string]string, len(incidents))
	members := make(map[string][]string)
	if len(incidents) == 0 {
		if len(payload.Groups) != 0 || len(payload.GroupMembers) != 0 {
			return ErrBadSnapshot
		}
	} else {
		if payload.Groups == nil || payload.GroupMembers == nil {
			return ErrBadSnapshot
		}
		for id, group := range payload.Groups {
			if _, ok := incidents[id]; !ok {
				return ErrBadSnapshot
			}
			if group == "" {
				return ErrBadSnapshot
			}
			groups[id] = group
		}
		for id := range incidents {
			group, ok := groups[id]
			if !ok || group == "" {
				return ErrBadSnapshot
			}
			groupIncidents, ok := payload.GroupMembers[group]
			if !ok || len(groupIncidents) == 0 {
				return ErrBadSnapshot
			}
			found := false
			for _, memberID := range groupIncidents {
				if memberID == id {
					found = true
					break
				}
			}
			if !found {
				return ErrBadSnapshot
			}
		}
		for group, groupIncidents := range payload.GroupMembers {
			if len(groupIncidents) == 0 {
				return ErrBadSnapshot
			}
			seenMembers := make(map[string]bool, len(groupIncidents))
			for _, id := range groupIncidents {
				inc, ok := incidents[id]
				if !ok || seenMembers[id] {
					return ErrBadSnapshot
				}
				if groups[id] != group {
					return ErrBadSnapshot
				}
				seenMembers[id] = true
				_ = inc
			}
			members[group] = append([]string(nil), groupIncidents...)
		}
	}

	nextID := payload.NextID
	if nextID < 0 {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	a.cfg = payload.Config
	a.incidents = incidents
	a.order = append([]string(nil), payload.Order...)
	a.nextID = nextID
	a.groups = groups
	a.groupMembers = members
	a.mu.Unlock()
	return nil
}
