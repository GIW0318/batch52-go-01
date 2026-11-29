package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidRisk          = errors.New("risk exception: risk id is required")
	ErrInvalidScope         = errors.New("risk exception: asset or tag scope is required")
	ErrMissingCompensation  = errors.New("risk exception: at least one compensating measure is required")
	ErrInvalidExpiry        = errors.New("risk exception: expiry must be after the request time")
	ErrInvalidApprover      = errors.New("risk exception: approver is required")
	ErrDuplicateApprover    = errors.New("risk exception: approver has already signed")
	ErrExceptionNotFound    = errors.New("risk exception: record not found")
	ErrAlreadyApproved      = errors.New("risk exception: record is already approved")
	ErrRenewalLimit         = errors.New("risk exception: renewal limit reached")
	ErrRenewalAfterExpiry   = errors.New("risk exception: renewal must be requested before expiry")
	ErrRenewalNotExtending  = errors.New("risk exception: renewal must move expiry forward")
	ErrAlreadyRevoked       = errors.New("risk exception: record is already revoked")
	ErrBadSnapshot          = errors.New("risk exception: malformed snapshot payload")
	ErrInvalidState         = errors.New("risk exception: operation is not valid for the record state")
	ErrCompensationNotFound = errors.New("risk exception: compensating measure not found")
	ErrLimitExceeded        = errors.New("risk exception: configured hard limit exceeded")
)

const (
	ExceptionPendingApproval = "pending_approval"
	ExceptionPendingSecond   = "pending_second_approval"
	ExceptionApproved        = "approved"
	ExceptionPendingReview   = "pending_review"
	ExceptionExpired         = "expired"
	ExceptionRevoked         = "revoked"
)

const (
	snapshotVersion = 1

	maxExceptions                = 4096
	maxRiskIDsPerException       = 64
	maxAssetsPerException        = 256
	maxTagsPerException          = 256
	maxCompensationsPerException = 64
	maxTagsPerAsset              = 128
	maxTaggedAssets              = 100000
	maxHistoryEntries            = 512
	maxMergedFrom                = 64
	absoluteMaxRenewals          = 256
)

// RegisterConfig carries the renewal ceiling and the alert-only grace window.
type RegisterConfig struct {
	MaxRenewals int
	GracePeriod time.Duration
}

// ExceptionRequest is one team asking to accept a known risk for a scope.
type ExceptionRequest struct {
	RiskIDs      []string
	Assets       []string
	Tags         []string
	Compensating []string
	Owner        string
	RequestedAt  time.Time
	ExpiresAt    time.Time
}

// Exception is the live record plus the approval and renewal bookkeeping.
type Exception struct {
	ID            string
	RiskIDs       []string
	Assets        []string
	Tags          []string
	Compensating  []string
	Owner         string
	State         string
	Generation    int
	Renewals      int
	Approvals     []string
	RequestedAt   time.Time
	ApprovedAt    time.Time
	EffectiveFrom time.Time
	ExpiresAt     time.Time
	RevokedAt     time.Time
	RevokeReason  string
	MergedFrom    []string
}

// ExceptionRevision is one entry of the retained renewal chain.
type ExceptionRevision struct {
	Generation        int
	ExpiresAt         time.Time
	PreviousExpiresAt time.Time
	NewExpiresAt      time.Time
	Approvals         []string
	Approver          string
	Actor             string
	At                time.Time
	Reason            string
}

type exceptionRecord struct {
	Exception      Exception           `json:"exception"`
	History        []ExceptionRevision `json:"history"`
	ActiveRevision int                 `json:"active_revision"`
}

type idSet map[string]struct{}

type scopeIndex map[string]map[string]idSet

type exceptionIndex struct {
	Exact scopeIndex
	Tags  scopeIndex
}

type snapshotIndex struct {
	Exact map[string]map[string][]string `json:"exact"`
	Tags  map[string]map[string][]string `json:"tags"`
}

type snapshotPayload struct {
	Version    int                 `json:"version"`
	Config     RegisterConfig      `json:"config"`
	NextID     int                 `json:"next_id"`
	Exceptions []*exceptionRecord  `json:"exceptions"`
	AssetTags  map[string][]string `json:"asset_tags"`
	Index      snapshotIndex       `json:"index"`
}

// RiskExceptionRegister is a single-writer state machine. All state transitions
// and snapshots use one critical section so readers never observe half-updates.
type RiskExceptionRegister struct {
	mu         sync.RWMutex
	cfg        RegisterConfig
	now        time.Time
	nextID     int
	exceptions map[string]*exceptionRecord
	assetTags  map[string][]string
	matchIndex exceptionIndex
}

func NewRiskExceptionRegister(cfg RegisterConfig) *RiskExceptionRegister {
	return &RiskExceptionRegister{
		cfg:        cfg,
		nextID:     1,
		exceptions: make(map[string]*exceptionRecord),
		assetTags:  make(map[string][]string),
		matchIndex: exceptionIndex{
			Exact: make(scopeIndex),
			Tags:  make(scopeIndex),
		},
	}
}

func (r *RiskExceptionRegister) SetNow(now time.Time) {
	r.mu.Lock()
	r.now = now
	r.mu.Unlock()
}

func (r *RiskExceptionRegister) Submit(req ExceptionRequest) (Exception, error) {
	risks := cleanUnique(req.RiskIDs)
	if len(risks) == 0 {
		return Exception{}, ErrInvalidRisk
	}
	if len(risks) > maxRiskIDsPerException {
		return Exception{}, ErrLimitExceeded
	}

	assets := cleanUnique(req.Assets)
	tags := cleanUnique(req.Tags)
	if len(assets) == 0 && len(tags) == 0 {
		return Exception{}, ErrInvalidScope
	}
	if len(assets) > maxAssetsPerException || len(tags) > maxTagsPerException {
		return Exception{}, ErrLimitExceeded
	}

	compensating := cleanUnique(req.Compensating)
	if len(compensating) == 0 {
		return Exception{}, ErrMissingCompensation
	}
	if len(compensating) > maxCompensationsPerException {
		return Exception{}, ErrLimitExceeded
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	submittedAt := req.RequestedAt
	if submittedAt.IsZero() {
		submittedAt = r.now
	}
	if !req.ExpiresAt.After(submittedAt) {
		return Exception{}, ErrInvalidExpiry
	}

	if existing := r.findMergeTargetLocked(risks, assets, tags); existing != nil {
		mergedRisks := unionStrings(existing.Exception.RiskIDs, risks)
		mergedAssets := unionStrings(existing.Exception.Assets, assets)
		mergedTags := unionStrings(existing.Exception.Tags, tags)
		mergedCompensating := unionStrings(existing.Exception.Compensating, compensating)
		if len(mergedRisks) > maxRiskIDsPerException ||
			len(mergedAssets) > maxAssetsPerException ||
			len(mergedTags) > maxTagsPerException ||
			len(mergedCompensating) > maxCompensationsPerException {
			return Exception{}, ErrLimitExceeded
		}

		existing.Exception.RiskIDs = mergedRisks
		existing.Exception.Assets = mergedAssets
		existing.Exception.Tags = mergedTags
		existing.Exception.Compensating = mergedCompensating
		if owner := strings.TrimSpace(req.Owner); owner != "" &&
			owner != existing.Exception.Owner &&
			len(existing.Exception.MergedFrom) < maxMergedFrom &&
			!containsString(existing.Exception.MergedFrom, owner) {
			existing.Exception.MergedFrom = append(existing.Exception.MergedFrom, owner)
		}
		r.addToIndexLocked(existing.Exception)
		return cloneException(existing.Exception), nil
	}

	if len(r.exceptions) >= maxExceptions {
		return Exception{}, ErrLimitExceeded
	}

	id := r.nextIDLocked()
	ex := Exception{
		ID:           id,
		RiskIDs:      risks,
		Assets:       assets,
		Tags:         tags,
		Compensating: compensating,
		Owner:        strings.TrimSpace(req.Owner),
		State:        ExceptionPendingApproval,
		Generation:   0,
		RequestedAt:  submittedAt,
		ExpiresAt:    req.ExpiresAt,
	}
	rec := &exceptionRecord{
		Exception: ex,
		History: []ExceptionRevision{{
			Generation:   0,
			ExpiresAt:    req.ExpiresAt,
			NewExpiresAt: req.ExpiresAt,
			At:           submittedAt,
			Reason:       "submitted",
		}},
		ActiveRevision: 0,
	}
	r.exceptions[id] = rec
	r.addToIndexLocked(ex)
	return cloneException(ex), nil
}

func (r *RiskExceptionRegister) Approve(id, approver string, at time.Time) (Exception, error) {
	approver = strings.TrimSpace(approver)
	if approver == "" {
		return Exception{}, ErrInvalidApprover
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.exceptions[id]
	if !ok {
		return Exception{}, ErrExceptionNotFound
	}
	switch rec.Exception.State {
	case ExceptionApproved:
		return Exception{}, ErrAlreadyApproved
	case ExceptionPendingApproval, ExceptionPendingSecond, ExceptionPendingReview:
	case ExceptionExpired, ExceptionRevoked:
		return Exception{}, ErrInvalidState
	default:
		return Exception{}, ErrInvalidState
	}
	if containsString(rec.Exception.Approvals, approver) {
		return Exception{}, ErrDuplicateApprover
	}

	rec.Exception.Approvals = append(rec.Exception.Approvals, approver)
	if len(rec.Exception.Approvals) == 1 {
		rec.Exception.State = ExceptionPendingSecond
	} else {
		rec.Exception.State = ExceptionApproved
		rec.Exception.ApprovedAt = at
		rec.Exception.EffectiveFrom = at
	}
	r.updateActiveRevisionLocked(rec)
	return cloneException(rec.Exception), nil
}

func (r *RiskExceptionRegister) Match(assetID, riskID string) (Exception, bool) {
	assetID = strings.TrimSpace(assetID)
	riskID = strings.TrimSpace(riskID)
	if assetID == "" || riskID == "" {
		return Exception{}, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	candidates := make(idSet)
	if byAsset := r.matchIndex.Exact[riskID]; byAsset != nil {
		for id := range byAsset[assetID] {
			candidates[id] = struct{}{}
		}
	}
	for _, tag := range r.assetTags[assetID] {
		if byTag := r.matchIndex.Tags[riskID]; byTag != nil {
			for id := range byTag[tag] {
				candidates[id] = struct{}{}
			}
		}
	}

	var best *exceptionRecord
	var bestExact bool
	var bestScore int
	var bestEffective time.Time
	for id := range candidates {
		rec := r.exceptions[id]
		if rec == nil || rec.Exception.State != ExceptionApproved {
			continue
		}
		// Expiry starts exactly at ExpiresAt. GracePeriod is deliberately not used.
		if !r.now.Before(rec.Exception.ExpiresAt) {
			continue
		}

		exact := containsString(rec.Exception.Assets, assetID)
		if !exact && !intersectsStrings(rec.Exception.Tags, r.assetTags[assetID]) {
			continue
		}

		score := 0
		if len(rec.Exception.Assets) > 0 {
			score += 100
		}
		if len(rec.Exception.Tags) > 0 {
			score += 10
		}
		if !exact {
			score += countIntersection(rec.Exception.Tags, r.assetTags[assetID])
		}
		effective := rec.Exception.EffectiveFrom
		if effective.IsZero() {
			effective = rec.Exception.ApprovedAt
		}
		if effective.IsZero() {
			effective = rec.Exception.RequestedAt
		}

		if best == nil || betterMatch(exact, score, effective, rec.Exception.ID,
			bestExact, bestScore, bestEffective, best.Exception.ID) {
			best = rec
			bestExact = exact
			bestScore = score
			bestEffective = effective
		}
	}
	if best == nil {
		return Exception{}, false
	}
	return cloneException(best.Exception), true
}

func betterMatch(exact bool, score int, effective time.Time, id string,
	bestExact bool, bestScore int, bestEffective time.Time, bestID string) bool {
	if exact != bestExact {
		return exact
	}
	if score != bestScore {
		return score > bestScore
	}
	if !effective.Equal(bestEffective) {
		return effective.After(bestEffective)
	}
	return id < bestID
}

func (r *RiskExceptionRegister) Renew(id, approver string, at, newExpiry time.Time) (Exception, error) {
	approver = strings.TrimSpace(approver)
	if approver == "" {
		return Exception{}, ErrInvalidApprover
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.exceptions[id]
	if !ok {
		return Exception{}, ErrExceptionNotFound
	}
	if at.IsZero() {
		at = r.now
	}
	if rec.Exception.State == ExceptionRevoked {
		return Exception{}, ErrAlreadyRevoked
	}
	if rec.Exception.State == ExceptionExpired ||
		(!r.now.IsZero() && !r.now.Before(rec.Exception.ExpiresAt)) ||
		!at.Before(rec.Exception.ExpiresAt) {
		return Exception{}, ErrRenewalAfterExpiry
	}
	if rec.Exception.State != ExceptionApproved {
		return Exception{}, ErrInvalidState
	}
	if rec.Exception.Renewals >= r.renewalLimitLocked() {
		return Exception{}, ErrRenewalLimit
	}
	if !newExpiry.After(rec.Exception.ExpiresAt) {
		return Exception{}, ErrRenewalNotExtending
	}
	if len(rec.History) >= maxHistoryEntries {
		return Exception{}, ErrLimitExceeded
	}

	oldExpiry := rec.Exception.ExpiresAt
	rec.Exception.Generation++
	rec.Exception.Renewals++
	rec.Exception.EffectiveFrom = oldExpiry
	rec.Exception.ExpiresAt = newExpiry

	historyApprovals := appendUnique(cloneStrings(rec.Exception.Approvals), approver)
	rec.History = append(rec.History, ExceptionRevision{
		Generation:        rec.Exception.Generation,
		ExpiresAt:         newExpiry,
		PreviousExpiresAt: oldExpiry,
		NewExpiresAt:      newExpiry,
		Approvals:         historyApprovals,
		Approver:          approver,
		At:                at,
		Reason:            "renewed",
	})
	rec.ActiveRevision = len(rec.History) - 1
	return cloneException(rec.Exception), nil
}

func (r *RiskExceptionRegister) Revoke(id, actor, reason string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.exceptions[id]
	if !ok {
		return ErrExceptionNotFound
	}
	if rec.Exception.State == ExceptionRevoked {
		return ErrAlreadyRevoked
	}
	if len(rec.History) >= maxHistoryEntries {
		return ErrLimitExceeded
	}

	actor = strings.TrimSpace(actor)
	reason = strings.TrimSpace(reason)
	rec.Exception.State = ExceptionRevoked
	rec.Exception.RevokedAt = at
	rec.Exception.RevokeReason = reason
	rec.History = append(rec.History, ExceptionRevision{
		Generation: rec.Exception.Generation,
		ExpiresAt:  rec.Exception.ExpiresAt,
		Approvals:  appendUnique(cloneStrings(rec.Exception.Approvals), actor),
		Actor:      actor,
		At:         at,
		Reason:     reason,
	})
	return nil
}

func (r *RiskExceptionRegister) ExpireAt(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	expired := 0
	for _, rec := range r.exceptions {
		if rec.Exception.State == ExceptionExpired || rec.Exception.State == ExceptionRevoked {
			continue
		}
		if rec.Exception.ExpiresAt.After(now) {
			continue
		}
		rec.Exception.State = ExceptionExpired
		expired++
		if len(rec.History) < maxHistoryEntries {
			rec.History = append(rec.History, ExceptionRevision{
				Generation: rec.Exception.Generation,
				ExpiresAt:  rec.Exception.ExpiresAt,
				Approvals:  cloneStrings(rec.Exception.Approvals),
				At:         now,
				Reason:     "expired",
			})
		}
	}
	return expired
}

func (r *RiskExceptionRegister) Get(id string) (Exception, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.exceptions[id]
	if !ok {
		return Exception{}, false
	}
	return cloneException(rec.Exception), true
}

func (r *RiskExceptionRegister) History(id string) []ExceptionRevision {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.exceptions[id]
	if !ok {
		return nil
	}
	return cloneRevisions(rec.History)
}

func (r *RiskExceptionRegister) SetAssetTags(assetID string, tags []string) error {
	assetID = strings.TrimSpace(assetID)
	if assetID == "" {
		return ErrInvalidScope
	}
	cleanTags := cleanUnique(tags)
	if len(cleanTags) > maxTagsPerAsset {
		return ErrLimitExceeded
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(cleanTags) == 0 {
		delete(r.assetTags, assetID)
		return nil
	}
	if _, exists := r.assetTags[assetID]; !exists && len(r.assetTags) >= maxTaggedAssets {
		return ErrLimitExceeded
	}
	r.assetTags[assetID] = cleanTags
	return nil
}

func (r *RiskExceptionRegister) RevokeCompensating(id, measure string, at time.Time) error {
	measure = strings.TrimSpace(measure)
	if measure == "" {
		return ErrMissingCompensation
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.exceptions[id]
	if !ok {
		return ErrExceptionNotFound
	}
	if rec.Exception.State == ExceptionRevoked {
		return ErrAlreadyRevoked
	}
	if rec.Exception.State == ExceptionExpired {
		return ErrInvalidState
	}
	if !containsString(rec.Exception.Compensating, measure) {
		return ErrCompensationNotFound
	}
	if len(rec.History) >= maxHistoryEntries {
		return ErrLimitExceeded
	}

	rec.Exception.Compensating = removeString(rec.Exception.Compensating, measure)
	oldApprovals := cloneStrings(rec.Exception.Approvals)
	rec.Exception.State = ExceptionPendingReview
	rec.Exception.Approvals = nil
	rec.Exception.ApprovedAt = time.Time{}
	rec.Exception.EffectiveFrom = time.Time{}
	rec.History = append(rec.History, ExceptionRevision{
		Generation: rec.Exception.Generation,
		ExpiresAt:  rec.Exception.ExpiresAt,
		Approvals:  oldApprovals,
		At:         at,
		Reason:     "compensating measure revoked: " + measure,
	})
	return nil
}

func (r *RiskExceptionRegister) PendingReview() []Exception {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Exception, 0)
	for _, rec := range r.exceptions {
		if rec.Exception.State == ExceptionPendingReview {
			result = append(result, cloneException(rec.Exception))
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func (r *RiskExceptionRegister) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	payload := snapshotPayload{
		Version:    snapshotVersion,
		Config:     r.cfg,
		NextID:     r.nextID,
		Exceptions: make([]*exceptionRecord, 0, len(r.exceptions)),
		AssetTags:  make(map[string][]string, len(r.assetTags)),
		Index:      r.snapshotIndexLocked(),
	}
	for _, rec := range r.exceptions {
		payload.Exceptions = append(payload.Exceptions, cloneRecord(rec))
	}
	sort.Slice(payload.Exceptions, func(i, j int) bool {
		return payload.Exceptions[i].Exception.ID < payload.Exceptions[j].Exception.ID
	})
	for assetID, tags := range r.assetTags {
		payload.AssetTags[assetID] = cloneStrings(tags)
	}
	return json.Marshal(payload)
}

func (r *RiskExceptionRegister) Restore(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	for _, required := range []string{"version", "config", "next_id", "exceptions", "asset_tags", "index"} {
		if _, ok := fields[required]; !ok {
			return fmt.Errorf("%w: missing %s field", ErrBadSnapshot, required)
		}
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != snapshotVersion || payload.NextID < 1 || len(payload.Exceptions) > maxExceptions {
		return ErrBadSnapshot
	}

	records := make(map[string]*exceptionRecord, len(payload.Exceptions))
	for _, rec := range payload.Exceptions {
		if err := validateSnapshotRecord(rec, payload.Config); err != nil {
			return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
		if _, exists := records[rec.Exception.ID]; exists {
			return fmt.Errorf("%w: duplicate exception id %q", ErrBadSnapshot, rec.Exception.ID)
		}
		records[rec.Exception.ID] = cloneRecord(rec)
	}

	assetTags := make(map[string][]string, len(payload.AssetTags))
	if len(payload.AssetTags) > maxTaggedAssets {
		return ErrBadSnapshot
	}
	for assetID, tags := range payload.AssetTags {
		assetID = strings.TrimSpace(assetID)
		if assetID == "" || len(tags) > maxTagsPerAsset {
			return fmt.Errorf("%w: invalid asset tag entry", ErrBadSnapshot)
		}
		assetTags[assetID] = cloneStrings(tags)
	}

	expectedIndex := buildIndex(records)
	expectedSnapshotIndex := snapshotIndex{
		Exact: snapshotScopeIndex(expectedIndex.Exact),
		Tags:  snapshotScopeIndex(expectedIndex.Tags),
	}
	if !reflect.DeepEqual(normalizeSnapshotIndex(expectedSnapshotIndex), normalizeSnapshotIndex(payload.Index)) {
		return fmt.Errorf("%w: matching index does not match exception scope", ErrBadSnapshot)
	}

	r.mu.Lock()
	r.cfg = payload.Config
	r.nextID = payload.NextID
	r.exceptions = records
	r.assetTags = assetTags
	r.matchIndex = expectedIndex
	r.mu.Unlock()
	return nil
}

func (r *RiskExceptionRegister) findMergeTargetLocked(risks, assets, tags []string) *exceptionRecord {
	var target *exceptionRecord
	for _, rec := range r.exceptions {
		if !intersectsStrings(rec.Exception.RiskIDs, risks) {
			continue
		}
		overlaps := false
		switch {
		case len(assets) > 0 && len(rec.Exception.Assets) > 0:
			overlaps = intersectsStrings(rec.Exception.Assets, assets)
		case len(assets) == 0 && len(rec.Exception.Assets) == 0:
			overlaps = intersectsStrings(rec.Exception.Tags, tags)
		}
		if !overlaps {
			continue
		}
		if target == nil || earlierRecord(rec, target) {
			target = rec
		}
	}
	return target
}

func earlierRecord(a, b *exceptionRecord) bool {
	if !a.Exception.RequestedAt.Equal(b.Exception.RequestedAt) {
		return a.Exception.RequestedAt.Before(b.Exception.RequestedAt)
	}
	return a.Exception.ID < b.Exception.ID
}

func (r *RiskExceptionRegister) nextIDLocked() string {
	for {
		id := fmt.Sprintf("RE-%06d", r.nextID)
		r.nextID++
		if _, exists := r.exceptions[id]; !exists {
			return id
		}
	}
}

func (r *RiskExceptionRegister) renewalLimitLocked() int {
	limit := r.cfg.MaxRenewals
	if limit < 0 {
		limit = 0
	}
	if limit > absoluteMaxRenewals {
		limit = absoluteMaxRenewals
	}
	return limit
}

func (r *RiskExceptionRegister) updateActiveRevisionLocked(rec *exceptionRecord) {
	if rec.ActiveRevision < 0 || rec.ActiveRevision >= len(rec.History) {
		return
	}
	// A renewal revision is an immutable audit event. Re-confirmation after a
	// compensating-measure revocation must not rewrite its time or signer.
	if rec.History[rec.ActiveRevision].Reason == "renewed" {
		return
	}
	rec.History[rec.ActiveRevision].Approvals = cloneStrings(rec.Exception.Approvals)
}

func (r *RiskExceptionRegister) addToIndexLocked(ex Exception) {
	for _, riskID := range ex.RiskIDs {
		for _, assetID := range ex.Assets {
			addIndexEntry(r.matchIndex.Exact, riskID, assetID, ex.ID)
		}
		for _, tag := range ex.Tags {
			addIndexEntry(r.matchIndex.Tags, riskID, tag, ex.ID)
		}
	}
}

func addIndexEntry(index scopeIndex, primary, secondary, id string) {
	byPrimary := index[primary]
	if byPrimary == nil {
		byPrimary = make(map[string]idSet)
		index[primary] = byPrimary
	}
	ids := byPrimary[secondary]
	if ids == nil {
		ids = make(idSet)
		byPrimary[secondary] = ids
	}
	ids[id] = struct{}{}
}

func buildIndex(records map[string]*exceptionRecord) exceptionIndex {
	index := exceptionIndex{Exact: make(scopeIndex), Tags: make(scopeIndex)}
	for id, rec := range records {
		for _, riskID := range rec.Exception.RiskIDs {
			for _, assetID := range rec.Exception.Assets {
				addIndexEntry(index.Exact, riskID, assetID, id)
			}
			for _, tag := range rec.Exception.Tags {
				addIndexEntry(index.Tags, riskID, tag, id)
			}
		}
	}
	return index
}

func (r *RiskExceptionRegister) snapshotIndexLocked() snapshotIndex {
	return snapshotIndex{
		Exact: snapshotScopeIndex(r.matchIndex.Exact),
		Tags:  snapshotScopeIndex(r.matchIndex.Tags),
	}
}

func snapshotScopeIndex(index scopeIndex) map[string]map[string][]string {
	result := make(map[string]map[string][]string, len(index))
	for primary, bySecondary := range index {
		entries := make(map[string][]string, len(bySecondary))
		for secondary, ids := range bySecondary {
			if len(ids) == 0 {
				continue
			}
			values := make([]string, 0, len(ids))
			for id := range ids {
				values = append(values, id)
			}
			sort.Strings(values)
			entries[secondary] = values
		}
		if len(entries) > 0 {
			result[primary] = entries
		}
	}
	return result
}

func normalizeSnapshotIndex(index snapshotIndex) snapshotIndex {
	result := snapshotIndex{
		Exact: normalizeScopeIndex(index.Exact),
		Tags:  normalizeScopeIndex(index.Tags),
	}
	return result
}

func normalizeScopeIndex(index map[string]map[string][]string) map[string]map[string][]string {
	result := make(map[string]map[string][]string, len(index))
	for primary, bySecondary := range index {
		if strings.TrimSpace(primary) == "" {
			result[primary] = bySecondary
			continue
		}
		entries := make(map[string][]string, len(bySecondary))
		for secondary, ids := range bySecondary {
			values := cloneStrings(ids)
			sort.Strings(values)
			entries[secondary] = values
		}
		result[primary] = entries
	}
	return result
}

func validateSnapshotRecord(rec *exceptionRecord, cfg RegisterConfig) error {
	if rec == nil {
		return errors.New("nil exception record")
	}
	ex := rec.Exception
	if strings.TrimSpace(ex.ID) == "" {
		return errors.New("empty exception id")
	}
	if len(ex.RiskIDs) == 0 || len(ex.RiskIDs) > maxRiskIDsPerException {
		return errors.New("invalid risk scope")
	}
	if (len(ex.Assets) == 0 && len(ex.Tags) == 0) ||
		len(ex.Assets) > maxAssetsPerException ||
		len(ex.Tags) > maxTagsPerException {
		return errors.New("invalid asset/tag scope")
	}
	if len(ex.Compensating) > maxCompensationsPerException {
		return errors.New("invalid compensating measures")
	}
	if len(ex.Approvals) > absoluteMaxRenewals+2 || len(ex.MergedFrom) > maxMergedFrom {
		return errors.New("approval or merge history exceeds hard limit")
	}
	switch ex.State {
	case ExceptionPendingApproval, ExceptionPendingSecond, ExceptionApproved,
		ExceptionPendingReview, ExceptionExpired, ExceptionRevoked:
	default:
		return errors.New("invalid exception state")
	}
	if ex.Generation < 0 || ex.Renewals < 0 || ex.ExpiresAt.IsZero() {
		return errors.New("invalid exception generation or expiry")
	}
	limit := cfg.MaxRenewals
	if limit < 0 {
		limit = 0
	}
	if limit > absoluteMaxRenewals {
		limit = absoluteMaxRenewals
	}
	if ex.Renewals > limit {
		return errors.New("renewal count exceeds config")
	}
	if len(rec.History) == 0 || len(rec.History) > maxHistoryEntries {
		return errors.New("invalid history")
	}
	if rec.ActiveRevision < 0 || rec.ActiveRevision >= len(rec.History) {
		return errors.New("invalid active revision")
	}
	for _, rev := range rec.History {
		if rev.Generation < 0 {
			return errors.New("invalid revision generation")
		}
	}
	return nil
}

func cloneException(ex Exception) Exception {
	ex.RiskIDs = cloneStrings(ex.RiskIDs)
	ex.Assets = cloneStrings(ex.Assets)
	ex.Tags = cloneStrings(ex.Tags)
	ex.Compensating = cloneStrings(ex.Compensating)
	ex.Approvals = cloneStrings(ex.Approvals)
	ex.MergedFrom = cloneStrings(ex.MergedFrom)
	return ex
}

func cloneRecord(rec *exceptionRecord) *exceptionRecord {
	if rec == nil {
		return nil
	}
	return &exceptionRecord{
		Exception:      cloneException(rec.Exception),
		History:        cloneRevisions(rec.History),
		ActiveRevision: rec.ActiveRevision,
	}
}

func cloneRevisions(revs []ExceptionRevision) []ExceptionRevision {
	if revs == nil {
		return nil
	}
	result := make([]ExceptionRevision, len(revs))
	for i, rev := range revs {
		rev.Approvals = cloneStrings(rev.Approvals)
		result[i] = rev
	}
	return result
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func cleanUnique(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func unionStrings(left, right []string) []string {
	result := cloneStrings(left)
	return appendUnique(result, right...)
}

func appendUnique(values []string, candidates ...string) []string {
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || containsString(values, candidate) {
			continue
		}
		values = append(values, candidate)
	}
	return values
}

func removeString(values []string, target string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			result = append(result, value)
		}
	}
	return result
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func intersectsStrings(left, right []string) bool {
	for _, value := range left {
		if containsString(right, value) {
			return true
		}
	}
	return false
}

func countIntersection(left, right []string) int {
	count := 0
	for _, value := range left {
		if containsString(right, value) {
			count++
		}
	}
	return count
}
