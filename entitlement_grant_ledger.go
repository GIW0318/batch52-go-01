package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidGrant      = errors.New("invalid grant")
	ErrInvalidSourceKind = errors.New("invalid source kind")
	ErrSourceLimit       = errors.New("account source limit exceeded")
	ErrSourceNotFound    = errors.New("source record not found")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// SourceKind enumerates where an entitlement came from.
type SourceKind string

const (
	SourcePurchase     SourceKind = "purchase"
	SourceCampaign     SourceKind = "campaign"
	SourceSubscription SourceKind = "subscription"
	SourceFamily       SourceKind = "family"
)

// LedgerConfig bounds one entitlement ledger.
type LedgerConfig struct {
	MaxSourcesPerAccount int
}

// GrantInput is one grant or renewal request.
type GrantInput struct {
	AccountID     string
	EntitlementID string
	SourceID      string
	Kind          SourceKind
	GrantedAt     time.Time
	ExpiresAt     time.Time
	Period        time.Duration
}

// SourceRef is one contributing source record.
type SourceRef struct {
	SourceID  string
	Kind      SourceKind
	ExpiresAt time.Time
	ReadOnly  bool
	Active    bool
}

// Entitlement is one merged effective entitlement.
type Entitlement struct {
	EntitlementID string
	ExpiresAt     time.Time
	Permanent     bool
	ReadOnly      bool
}

// RevokeResult reports one revocation attempt.
type RevokeResult struct {
	Removed        bool
	StillEffective bool
	ReadOnly       bool
}

// ReconcileReport lists the two directions of a platform reconciliation.
type ReconcileReport struct {
	MissingOnPlatform []string
	MissingInLedger   []string
	PendingReview     []string
}

type sourceRecord struct {
	SourceID   string
	Kind       SourceKind
	GrantedAt  time.Time
	ExpiresAt  time.Time
	Period     time.Duration
	ReadOnly   bool
	LeftFamily bool
}

type sourceLocator struct {
	EntitlementID string
	SourceID      string
}

type accountState struct {
	entitlements map[string]map[string]*sourceRecord
	expiries     map[int64]map[sourceLocator]struct{}
	sourceCount  int
}

type revokeKey struct {
	AccountID     string
	EntitlementID string
	SourceID      string
}

// EntitlementGrantLedger merges entitlements coming from many sources.
type EntitlementGrantLedger struct {
	mu          sync.Mutex
	cfg         LedgerConfig
	now         time.Time
	accounts    map[string]*accountState
	revocations map[revokeKey]RevokeResult
}

func NewEntitlementGrantLedger(cfg LedgerConfig) *EntitlementGrantLedger {
	return &EntitlementGrantLedger{
		cfg:         cfg,
		accounts:    make(map[string]*accountState),
		revocations: make(map[revokeKey]RevokeResult),
	}
}

func (l *EntitlementGrantLedger) SetNow(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

func (l *EntitlementGrantLedger) Grant(in GrantInput) error {
	if blank(in.AccountID) || blank(in.EntitlementID) || blank(in.SourceID) {
		return ErrInvalidGrant
	}
	if !validKind(in.Kind) {
		return ErrInvalidSourceKind
	}
	if in.Period < 0 {
		return ErrInvalidGrant
	}
	if !in.ExpiresAt.IsZero() && !in.GrantedAt.IsZero() && in.ExpiresAt.Before(in.GrantedAt) {
		return ErrInvalidGrant
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.ensureMaps()
	acct := l.accounts[in.AccountID]
	var existing *sourceRecord
	if acct != nil {
		if sources := acct.entitlements[in.EntitlementID]; sources != nil {
			existing = sources[in.SourceID]
		}
	}

	expiry, err := resolveGrantExpiry(in, existing)
	if err != nil {
		return err
	}

	if existing != nil {
		if !existing.ExpiresAt.IsZero() && !existing.ExpiresAt.After(l.now) {
			return nil
		}
		existing.LeftFamily = false
		nextExpiry := laterExpiry(existing.ExpiresAt, expiry)
		l.setExpiry(acct, in.EntitlementID, existing, nextExpiry)
		return nil
	}

	sourceCount := 0
	if acct != nil {
		sourceCount = acct.sourceCount
	}
	if sourceCount >= l.cfg.MaxSourcesPerAccount {
		return ErrSourceLimit
	}
	if acct == nil {
		acct = &accountState{
			entitlements: make(map[string]map[string]*sourceRecord),
			expiries:     make(map[int64]map[sourceLocator]struct{}),
		}
		l.accounts[in.AccountID] = acct
	}

	sources := acct.entitlements[in.EntitlementID]
	if sources == nil {
		sources = make(map[string]*sourceRecord)
		acct.entitlements[in.EntitlementID] = sources
	}
	rec := &sourceRecord{
		SourceID:  in.SourceID,
		Kind:      in.Kind,
		GrantedAt: in.GrantedAt,
		ExpiresAt: expiry,
		Period:    in.Period,
	}
	sources[in.SourceID] = rec
	acct.sourceCount++
	acct.addExpiry(in.EntitlementID, rec)
	delete(l.revocations, revokeKey{
		AccountID:     in.AccountID,
		EntitlementID: in.EntitlementID,
		SourceID:      in.SourceID,
	})
	return nil
}

func (l *EntitlementGrantLedger) Revoke(accountID, entitlementID, sourceID string) (RevokeResult, error) {
	if blank(accountID) || blank(entitlementID) || blank(sourceID) {
		return RevokeResult{}, ErrInvalidGrant
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	acct := l.accounts[accountID]
	if acct != nil {
		if sources := acct.entitlements[entitlementID]; sources != nil {
			if rec := sources[sourceID]; rec != nil {
				acct.removeExpiry(entitlementID, rec)
				delete(sources, sourceID)
				acct.sourceCount--
				if len(sources) == 0 {
					delete(acct.entitlements, entitlementID)
				}
				if acct.sourceCount == 0 && len(acct.expiries) == 0 {
					delete(l.accounts, accountID)
				}

				result := RevokeResult{Removed: true}
				if effective, ok := l.effectiveForEntitlementLocked(accountID, entitlementID); ok {
					result.StillEffective = true
					result.ReadOnly = effective.ReadOnly
				}
				l.revocations[revokeKey{
					AccountID:     accountID,
					EntitlementID: entitlementID,
					SourceID:      sourceID,
				}] = result
				return result, nil
			}
		}
	}

	if result, ok := l.revocations[revokeKey{
		AccountID:     accountID,
		EntitlementID: entitlementID,
		SourceID:      sourceID,
	}]; ok {
		return result, nil
	}
	return RevokeResult{}, ErrSourceNotFound
}

func (l *EntitlementGrantLedger) Effective(accountID string) []Entitlement {
	if blank(accountID) {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	return l.effectiveForAccountLocked(accountID)
}

func (l *EntitlementGrantLedger) Has(accountID, entitlementID string) bool {
	if blank(accountID) || blank(entitlementID) {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.effectiveForEntitlementLocked(accountID, entitlementID)
	return ok
}

func (l *EntitlementGrantLedger) Sources(accountID, entitlementID string) []SourceRef {
	if blank(accountID) || blank(entitlementID) {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	acct := l.accounts[accountID]
	if acct == nil {
		return nil
	}
	sources := acct.entitlements[entitlementID]
	if len(sources) == 0 {
		return nil
	}

	refs := make([]SourceRef, 0, len(sources))
	for _, rec := range sources {
		refs = append(refs, SourceRef{
			SourceID:  rec.SourceID,
			Kind:      rec.Kind,
			ExpiresAt: rec.ExpiresAt,
			ReadOnly:  rec.ReadOnly,
			Active:    l.recordActive(rec),
		})
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].SourceID < refs[j].SourceID
	})
	return refs
}

func (l *EntitlementGrantLedger) Expire(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.UnixNano()
	removed := 0
	for accountID, acct := range l.accounts {
		for expiry, locators := range acct.expiries {
			if expiry > cutoff {
				continue
			}
			for locator := range locators {
				sources := acct.entitlements[locator.EntitlementID]
				rec := sources[locator.SourceID]
				if rec == nil || rec.ExpiresAt.IsZero() || rec.ExpiresAt.UnixNano() != expiry || rec.ExpiresAt.After(now) {
					delete(locators, locator)
					continue
				}
				delete(sources, locator.SourceID)
				acct.sourceCount--
				removed++
				delete(locators, locator)
				if len(sources) == 0 {
					delete(acct.entitlements, locator.EntitlementID)
				}
			}
			if len(locators) == 0 {
				delete(acct.expiries, expiry)
			}
		}
		if acct.sourceCount == 0 && len(acct.expiries) == 0 {
			delete(l.accounts, accountID)
		}
	}
	return removed
}

func (l *EntitlementGrantLedger) Reconcile(accountID string, platform []string) (ReconcileReport, error) {
	if blank(accountID) {
		return ReconcileReport{}, ErrInvalidGrant
	}

	l.mu.Lock()
	effective := l.effectiveForAccountLocked(accountID)
	l.mu.Unlock()

	ledgerSet := make(map[string]struct{}, len(effective))
	for _, ent := range effective {
		ledgerSet[ent.EntitlementID] = struct{}{}
	}
	platformSet := make(map[string]struct{}, len(platform))
	for _, id := range platform {
		if id != "" {
			platformSet[id] = struct{}{}
		}
	}

	report := ReconcileReport{
		MissingOnPlatform: make([]string, 0),
		MissingInLedger:   make([]string, 0),
		PendingReview:     make([]string, 0),
	}
	for id := range ledgerSet {
		if _, ok := platformSet[id]; !ok {
			report.MissingOnPlatform = append(report.MissingOnPlatform, id)
		}
	}
	for id := range platformSet {
		if _, ok := ledgerSet[id]; !ok {
			report.MissingInLedger = append(report.MissingInLedger, id)
			report.PendingReview = append(report.PendingReview, id)
		}
	}
	sort.Strings(report.MissingOnPlatform)
	sort.Strings(report.MissingInLedger)
	sort.Strings(report.PendingReview)
	return report, nil
}

func (l *EntitlementGrantLedger) Transferable(accountID, entitlementID string) (bool, error) {
	if blank(accountID) || blank(entitlementID) {
		return false, ErrInvalidGrant
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	acct := l.accounts[accountID]
	if acct == nil {
		return false, ErrSourceNotFound
	}
	sources := acct.entitlements[entitlementID]
	if len(sources) == 0 {
		return false, ErrSourceNotFound
	}

	active := false
	for _, rec := range sources {
		if !l.recordActive(rec) {
			continue
		}
		active = true
		if rec.Kind == SourceFamily {
			return false, nil
		}
	}
	if !active {
		return false, nil
	}
	return true, nil
}

func (l *EntitlementGrantLedger) LeaveFamily(accountID, sourceID, entitlementID string) error {
	if blank(accountID) || blank(sourceID) || blank(entitlementID) {
		return ErrInvalidGrant
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	acct := l.accounts[accountID]
	if acct == nil {
		return ErrSourceNotFound
	}
	sources := acct.entitlements[entitlementID]
	if sources == nil {
		return ErrSourceNotFound
	}
	rec := sources[sourceID]
	if rec == nil {
		return ErrSourceNotFound
	}
	if rec.Kind != SourceFamily {
		return ErrInvalidGrant
	}
	rec.LeftFamily = true
	rec.ReadOnly = true
	return nil
}

func (l *EntitlementGrantLedger) SourceCount(accountID string) int {
	if blank(accountID) {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	acct := l.accounts[accountID]
	if acct == nil {
		return 0
	}
	return acct.sourceCount
}

func (l *EntitlementGrantLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	type snapshotSource struct {
		EntitlementID string        `json:"entitlement_id"`
		SourceID      string        `json:"source_id"`
		Kind          SourceKind    `json:"kind"`
		GrantedAt     time.Time     `json:"granted_at"`
		ExpiresAt     time.Time     `json:"expires_at"`
		Period        time.Duration `json:"period"`
		ReadOnly      bool          `json:"read_only"`
		LeftFamily    bool          `json:"left_family"`
	}
	type snapshotAccount struct {
		AccountID string           `json:"account_id"`
		Sources   []snapshotSource `json:"sources"`
	}
	type snapshotExpiry struct {
		AccountID     string    `json:"account_id"`
		EntitlementID string    `json:"entitlement_id"`
		SourceID      string    `json:"source_id"`
		ExpiresAt     time.Time `json:"expires_at"`
	}
	type snapshotRevocation struct {
		AccountID     string       `json:"account_id"`
		EntitlementID string       `json:"entitlement_id"`
		SourceID      string       `json:"source_id"`
		Result        RevokeResult `json:"result"`
	}
	type snapshotPayload struct {
		Version     int                  `json:"version"`
		Now         time.Time            `json:"now"`
		Accounts    []snapshotAccount    `json:"accounts"`
		ExpiryIndex []snapshotExpiry     `json:"expiry_index"`
		Revocations []snapshotRevocation `json:"revocations"`
	}

	payload := snapshotPayload{
		Version:     1,
		Now:         l.now,
		Accounts:    make([]snapshotAccount, 0, len(l.accounts)),
		ExpiryIndex: make([]snapshotExpiry, 0),
		Revocations: make([]snapshotRevocation, 0, len(l.revocations)),
	}

	accountIDs := make([]string, 0, len(l.accounts))
	for accountID := range l.accounts {
		accountIDs = append(accountIDs, accountID)
	}
	sort.Strings(accountIDs)
	for _, accountID := range accountIDs {
		acct := l.accounts[accountID]
		entitlementIDs := make([]string, 0, len(acct.entitlements))
		for entitlementID := range acct.entitlements {
			entitlementIDs = append(entitlementIDs, entitlementID)
		}
		sort.Strings(entitlementIDs)

		accountSnapshot := snapshotAccount{AccountID: accountID}
		for _, entitlementID := range entitlementIDs {
			sources := acct.entitlements[entitlementID]
			sourceIDs := make([]string, 0, len(sources))
			for sourceID := range sources {
				sourceIDs = append(sourceIDs, sourceID)
			}
			sort.Strings(sourceIDs)
			for _, sourceID := range sourceIDs {
				rec := sources[sourceID]
				accountSnapshot.Sources = append(accountSnapshot.Sources, snapshotSource{
					EntitlementID: entitlementID,
					SourceID:      sourceID,
					Kind:          rec.Kind,
					GrantedAt:     rec.GrantedAt,
					ExpiresAt:     rec.ExpiresAt,
					Period:        rec.Period,
					ReadOnly:      rec.ReadOnly,
					LeftFamily:    rec.LeftFamily,
				})
				if !rec.ExpiresAt.IsZero() {
					payload.ExpiryIndex = append(payload.ExpiryIndex, snapshotExpiry{
						AccountID:     accountID,
						EntitlementID: entitlementID,
						SourceID:      sourceID,
						ExpiresAt:     rec.ExpiresAt,
					})
				}
			}
		}
		payload.Accounts = append(payload.Accounts, accountSnapshot)
	}
	sort.Slice(payload.ExpiryIndex, func(i, j int) bool {
		if payload.ExpiryIndex[i].AccountID != payload.ExpiryIndex[j].AccountID {
			return payload.ExpiryIndex[i].AccountID < payload.ExpiryIndex[j].AccountID
		}
		if !payload.ExpiryIndex[i].ExpiresAt.Equal(payload.ExpiryIndex[j].ExpiresAt) {
			return payload.ExpiryIndex[i].ExpiresAt.Before(payload.ExpiryIndex[j].ExpiresAt)
		}
		if payload.ExpiryIndex[i].EntitlementID != payload.ExpiryIndex[j].EntitlementID {
			return payload.ExpiryIndex[i].EntitlementID < payload.ExpiryIndex[j].EntitlementID
		}
		return payload.ExpiryIndex[i].SourceID < payload.ExpiryIndex[j].SourceID
	})

	revokeKeys := make([]revokeKey, 0, len(l.revocations))
	for key := range l.revocations {
		revokeKeys = append(revokeKeys, key)
	}
	sort.Slice(revokeKeys, func(i, j int) bool {
		if revokeKeys[i].AccountID != revokeKeys[j].AccountID {
			return revokeKeys[i].AccountID < revokeKeys[j].AccountID
		}
		if revokeKeys[i].EntitlementID != revokeKeys[j].EntitlementID {
			return revokeKeys[i].EntitlementID < revokeKeys[j].EntitlementID
		}
		return revokeKeys[i].SourceID < revokeKeys[j].SourceID
	})
	for _, key := range revokeKeys {
		payload.Revocations = append(payload.Revocations, snapshotRevocation{
			AccountID:     key.AccountID,
			EntitlementID: key.EntitlementID,
			SourceID:      key.SourceID,
			Result:        l.revocations[key],
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (l *EntitlementGrantLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	type snapshotSource struct {
		EntitlementID string        `json:"entitlement_id"`
		SourceID      string        `json:"source_id"`
		Kind          SourceKind    `json:"kind"`
		GrantedAt     time.Time     `json:"granted_at"`
		ExpiresAt     time.Time     `json:"expires_at"`
		Period        time.Duration `json:"period"`
		ReadOnly      bool          `json:"read_only"`
		LeftFamily    bool          `json:"left_family"`
	}
	type snapshotAccount struct {
		AccountID string           `json:"account_id"`
		Sources   []snapshotSource `json:"sources"`
	}
	type snapshotExpiry struct {
		AccountID     string    `json:"account_id"`
		EntitlementID string    `json:"entitlement_id"`
		SourceID      string    `json:"source_id"`
		ExpiresAt     time.Time `json:"expires_at"`
	}
	type snapshotRevocation struct {
		AccountID     string       `json:"account_id"`
		EntitlementID string       `json:"entitlement_id"`
		SourceID      string       `json:"source_id"`
		Result        RevokeResult `json:"result"`
	}
	type snapshotPayload struct {
		Version     int                  `json:"version"`
		Now         time.Time            `json:"now"`
		Accounts    []snapshotAccount    `json:"accounts"`
		ExpiryIndex []snapshotExpiry     `json:"expiry_index"`
		Revocations []snapshotRevocation `json:"revocations"`
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != 1 {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, payload.Version)
	}

	accounts := make(map[string]*accountState, len(payload.Accounts))
	for _, accountSnapshot := range payload.Accounts {
		if blank(accountSnapshot.AccountID) {
			return fmt.Errorf("%w: blank account id", ErrBadSnapshot)
		}
		if _, exists := accounts[accountSnapshot.AccountID]; exists {
			return fmt.Errorf("%w: duplicate account %q", ErrBadSnapshot, accountSnapshot.AccountID)
		}
		acct := &accountState{
			entitlements: make(map[string]map[string]*sourceRecord),
			expiries:     make(map[int64]map[sourceLocator]struct{}),
		}
		for _, sourceSnapshot := range accountSnapshot.Sources {
			if blank(sourceSnapshot.EntitlementID) || blank(sourceSnapshot.SourceID) {
				return fmt.Errorf("%w: blank source identity", ErrBadSnapshot)
			}
			if !validKind(sourceSnapshot.Kind) {
				return fmt.Errorf("%w: invalid source kind %q", ErrBadSnapshot, sourceSnapshot.Kind)
			}
			if sourceSnapshot.Period < 0 {
				return fmt.Errorf("%w: negative period", ErrBadSnapshot)
			}
			if !sourceSnapshot.ExpiresAt.IsZero() && !sourceSnapshot.GrantedAt.IsZero() && sourceSnapshot.ExpiresAt.Before(sourceSnapshot.GrantedAt) {
				return fmt.Errorf("%w: expiry precedes grant", ErrBadSnapshot)
			}
			sources := acct.entitlements[sourceSnapshot.EntitlementID]
			if sources == nil {
				sources = make(map[string]*sourceRecord)
				acct.entitlements[sourceSnapshot.EntitlementID] = sources
			}
			if _, exists := sources[sourceSnapshot.SourceID]; exists {
				return fmt.Errorf("%w: duplicate source %q", ErrBadSnapshot, sourceSnapshot.SourceID)
			}
			rec := &sourceRecord{
				SourceID:   sourceSnapshot.SourceID,
				Kind:       sourceSnapshot.Kind,
				GrantedAt:  sourceSnapshot.GrantedAt,
				ExpiresAt:  sourceSnapshot.ExpiresAt,
				Period:     sourceSnapshot.Period,
				ReadOnly:   sourceSnapshot.ReadOnly,
				LeftFamily: sourceSnapshot.LeftFamily,
			}
			sources[rec.SourceID] = rec
			acct.sourceCount++
			if acct.sourceCount > l.cfg.MaxSourcesPerAccount {
				return ErrSourceLimit
			}
			acct.addExpiry(sourceSnapshot.EntitlementID, rec)
		}
		accounts[accountSnapshot.AccountID] = acct
	}

	revocations := make(map[revokeKey]RevokeResult, len(payload.Revocations))
	for _, rev := range payload.Revocations {
		if blank(rev.AccountID) || blank(rev.EntitlementID) || blank(rev.SourceID) {
			return fmt.Errorf("%w: blank revocation identity", ErrBadSnapshot)
		}
		key := revokeKey{
			AccountID:     rev.AccountID,
			EntitlementID: rev.EntitlementID,
			SourceID:      rev.SourceID,
		}
		if _, exists := revocations[key]; exists {
			return fmt.Errorf("%w: duplicate revocation %q", ErrBadSnapshot, rev.SourceID)
		}
		revocations[key] = rev.Result
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = payload.Now
	l.accounts = accounts
	l.revocations = revocations
	return nil
}

func (l *EntitlementGrantLedger) ensureMaps() {
	if l.accounts == nil {
		l.accounts = make(map[string]*accountState)
	}
	if l.revocations == nil {
		l.revocations = make(map[revokeKey]RevokeResult)
	}
}

func (l *EntitlementGrantLedger) recordActive(rec *sourceRecord) bool {
	if rec == nil || rec.LeftFamily {
		return false
	}
	if rec.ExpiresAt.IsZero() {
		return true
	}
	return rec.ExpiresAt.After(l.now)
}

func (l *EntitlementGrantLedger) effectiveForAccountLocked(accountID string) []Entitlement {
	acct := l.accounts[accountID]
	if acct == nil {
		return nil
	}

	effective := make([]Entitlement, 0)
	for entitlementID := range acct.entitlements {
		if ent, ok := l.effectiveForEntitlementLocked(accountID, entitlementID); ok {
			effective = append(effective, ent)
		}
	}
	sort.Slice(effective, func(i, j int) bool {
		return effective[i].EntitlementID < effective[j].EntitlementID
	})
	return effective
}

func (l *EntitlementGrantLedger) effectiveForEntitlementLocked(accountID, entitlementID string) (Entitlement, bool) {
	acct := l.accounts[accountID]
	if acct == nil {
		return Entitlement{}, false
	}
	sources := acct.entitlements[entitlementID]
	if len(sources) == 0 {
		return Entitlement{}, false
	}

	ent := Entitlement{EntitlementID: entitlementID, ReadOnly: true}
	found := false
	for _, rec := range sources {
		if !l.recordActive(rec) {
			continue
		}
		found = true
		if !rec.ReadOnly {
			ent.ReadOnly = false
		}
		if rec.ExpiresAt.IsZero() {
			ent.Permanent = true
			continue
		}
		if !ent.Permanent && (ent.ExpiresAt.IsZero() || rec.ExpiresAt.After(ent.ExpiresAt)) {
			ent.ExpiresAt = rec.ExpiresAt
		}
	}
	if !found {
		return Entitlement{}, false
	}
	if ent.Permanent {
		ent.ExpiresAt = time.Time{}
	}
	return ent, true
}

func (l *EntitlementGrantLedger) setExpiry(acct *accountState, entitlementID string, rec *sourceRecord, expiry time.Time) {
	if rec.ExpiresAt.Equal(expiry) {
		return
	}
	acct.removeExpiry(entitlementID, rec)
	rec.ExpiresAt = expiry
	acct.addExpiry(entitlementID, rec)
}

func (a *accountState) addExpiry(entitlementID string, rec *sourceRecord) {
	if rec.ExpiresAt.IsZero() {
		return
	}
	expiry := rec.ExpiresAt.UnixNano()
	locators := a.expiries[expiry]
	if locators == nil {
		locators = make(map[sourceLocator]struct{})
		a.expiries[expiry] = locators
	}
	locators[sourceLocator{EntitlementID: entitlementID, SourceID: rec.SourceID}] = struct{}{}
}

func (a *accountState) removeExpiry(entitlementID string, rec *sourceRecord) {
	if rec.ExpiresAt.IsZero() {
		return
	}
	expiry := rec.ExpiresAt.UnixNano()
	locators := a.expiries[expiry]
	locator := sourceLocator{EntitlementID: entitlementID, SourceID: rec.SourceID}
	delete(locators, locator)
	if len(locators) == 0 {
		delete(a.expiries, expiry)
	}
}

func resolveGrantExpiry(in GrantInput, existing *sourceRecord) (time.Time, error) {
	if in.Period < 0 {
		return time.Time{}, ErrInvalidGrant
	}
	if !in.ExpiresAt.IsZero() && !in.GrantedAt.IsZero() && in.ExpiresAt.Before(in.GrantedAt) {
		return time.Time{}, ErrInvalidGrant
	}
	if in.Kind != SourceSubscription || in.Period == 0 {
		return in.ExpiresAt, nil
	}

	expected := in.GrantedAt.Add(in.Period)
	if existing != nil && !existing.ExpiresAt.IsZero() && renewalWindow(in.GrantedAt, existing.ExpiresAt) {
		stacked := existing.ExpiresAt.Add(in.Period)
		if !in.ExpiresAt.IsZero() && !in.ExpiresAt.Equal(expected) && !in.ExpiresAt.Equal(stacked) {
			return time.Time{}, ErrInvalidGrant
		}
		return stacked, nil
	}
	if !in.ExpiresAt.IsZero() && !in.ExpiresAt.Equal(expected) {
		return time.Time{}, ErrInvalidGrant
	}
	return expected, nil
}

func renewalWindow(grantedAt, oldExpiry time.Time) bool {
	if oldExpiry.IsZero() {
		return false
	}
	return !grantedAt.Before(oldExpiry.Add(-24*time.Hour)) && !grantedAt.After(oldExpiry)
}

func laterExpiry(current, candidate time.Time) time.Time {
	if current.IsZero() {
		return current
	}
	if candidate.IsZero() {
		return candidate
	}
	if candidate.After(current) {
		return candidate
	}
	return current
}

func validKind(kind SourceKind) bool {
	switch kind {
	case SourcePurchase, SourceCampaign, SourceSubscription, SourceFamily:
		return true
	default:
		return false
	}
}

func blank(value string) bool {
	return strings.TrimSpace(value) == ""
}
