package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant      = errors.New("invalid tenant")
	ErrInvalidSubject     = errors.New("invalid subject")
	ErrAccountNotFound    = errors.New("account not found")
	ErrAccountExists      = errors.New("account already registered")
	ErrSameSubject        = errors.New("primary and secondary subjects must differ")
	ErrEvidenceRequired   = errors.New("merge evidence required")
	ErrApproverRequired   = errors.New("approver required")
	ErrMergeNotFound      = errors.New("merge not found")
	ErrMergeState         = errors.New("merge is not in the required state")
	ErrMergeInProgress    = errors.New("account is part of another open merge")
	ErrMergeConflict      = errors.New("merge rejected by credential conflict")
	ErrRevertWindowClosed = errors.New("revert window closed")
	ErrReasonRequired     = errors.New("reason required")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Merge lifecycle states.
const (
	StateProposed = "proposed"
	StateApproved = "approved"
	StateExecuted = "executed"
	StateReverted = "reverted"
)

// Event kinds recorded in the journal.
const (
	EventRegistered = "registered"
	EventProposed   = "proposed"
	EventApproved   = "approved"
	EventExecuted   = "executed"
	EventReverted   = "reverted"
)

// Defaults applied when the journal configuration leaves a field unset.
const (
	DefaultProposalTTL  = time.Hour
	DefaultRevertWindow = 24 * time.Hour
)

// MaxHistoryPerSubject bounds the journal retained for one subject. Once the
// bound is reached, the oldest event for that subject is discarded.
const MaxHistoryPerSubject = 256

const snapshotFormatVersion = 1

// MergeConfig carries the proposal lifetime and the split window.
type MergeConfig struct {
	ProposalTTL  time.Duration `json:"proposal_ttl"`
	RevertWindow time.Duration `json:"revert_window"`
}

// Proof is one piece of evidence attached to a merge proposal.
type Proof struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Credential is one credential of a local account.
type Credential struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Assets are the movable parts of a local account.
type Assets struct {
	Credentials []Credential `json:"credentials"`
	Groups      []string     `json:"groups"`
	Devices     []string     `json:"devices"`
}

// MergeID identifies one merge journal entry.
type MergeID struct {
	ID        string `json:"id"`
	Tenant    string `json:"tenant"`
	Primary   string `json:"primary"`
	Secondary string `json:"secondary"`
	State     string `json:"state"`
}

// Result reports the effect of an execute or a revert.
type Result struct {
	MergeID      string    `json:"merge_id"`
	Tenant       string    `json:"tenant"`
	Canonical    string    `json:"canonical"`
	Credentials  int       `json:"credentials"`
	Groups       int       `json:"groups"`
	Devices      int       `json:"devices"`
	Reverted     bool      `json:"reverted"`
	WindowEndsAt time.Time `json:"window_ends_at"`
}

// Canonical is the subject an alias currently resolves to.
type Canonical struct {
	Tenant  string `json:"tenant"`
	Subject string `json:"subject"`
	Merged  bool   `json:"merged"`
	MergeID string `json:"merge_id"`
}

// Conflict is one same type credential clash between both accounts.
type Conflict struct {
	Kind      string `json:"kind"`
	Type      string `json:"type"`
	Primary   string `json:"primary"`
	Secondary string `json:"secondary"`
}

// Event is one journal entry of an account or a merge.
type Event struct {
	Seq     int       `json:"seq"`
	Kind    string    `json:"kind"`
	Subject string    `json:"subject"`
	MergeID string    `json:"merge_id"`
	Actor   string    `json:"actor"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

type accountState struct {
	Tenant  string `json:"tenant"`
	Subject string `json:"subject"`
	Assets  Assets `json:"assets"`
}

type aliasState struct {
	Tenant        string `json:"tenant"`
	Subject       string `json:"subject"`
	TargetTenant  string `json:"target_tenant"`
	TargetSubject string `json:"target_subject"`
	MergeID       string `json:"merge_id"`
}

type mergeRecord struct {
	ID              string
	Tenant          string
	Primary         string
	Secondary       string
	PrimaryKey      string
	SecondaryKey    string
	State           string
	Evidence        []Proof
	Conflicts       []Conflict
	PrimaryBefore   Assets
	SecondaryBefore Assets
	ExecuteResult   Result
	RevertResult    Result
	CreatedAt       time.Time
	ApprovedAt      time.Time
	ApprovedBy      string
	ExecutedAt      time.Time
	RevertedAt      time.Time
	RevertReason    string
	WindowEndsAt    time.Time
}

type mergeSnapshot struct {
	ID              string     `json:"id"`
	Tenant          string     `json:"tenant"`
	Primary         string     `json:"primary"`
	Secondary       string     `json:"secondary"`
	State           string     `json:"state"`
	Evidence        []Proof    `json:"evidence"`
	Conflicts       []Conflict `json:"conflicts"`
	PrimaryBefore   Assets     `json:"primary_before"`
	SecondaryBefore Assets     `json:"secondary_before"`
	ExecuteResult   Result     `json:"execute_result"`
	RevertResult    Result     `json:"revert_result"`
	CreatedAt       time.Time  `json:"created_at"`
	ApprovedAt      time.Time  `json:"approved_at"`
	ApprovedBy      string     `json:"approved_by"`
	ExecutedAt      time.Time  `json:"executed_at"`
	RevertedAt      time.Time  `json:"reverted_at"`
	RevertReason    string     `json:"revert_reason"`
	WindowEndsAt    time.Time  `json:"window_ends_at"`
}

type journalSnapshot struct {
	Version   int             `json:"version"`
	Config    MergeConfig     `json:"config"`
	Now       time.Time       `json:"now"`
	NextSeq   int             `json:"next_seq"`
	NextMerge int             `json:"next_merge"`
	Accounts  []accountState  `json:"accounts"`
	Aliases   []aliasState    `json:"aliases"`
	Merges    []mergeSnapshot `json:"merges"`
	Events    []Event         `json:"events"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

// IdentityMergeJournal merges local accounts and keeps a replayable journal.
type IdentityMergeJournal struct {
	mu sync.RWMutex

	cfg       MergeConfig
	now       time.Time
	nextSeq   int
	nextMerge int

	accounts map[string]*accountState
	aliases  map[string]aliasState
	merges   map[string]*mergeRecord
	open     map[string]string
	history  map[string][]Event
}

// NewIdentityMergeJournal builds an empty journal with the given limits.
func NewIdentityMergeJournal(cfg MergeConfig) *IdentityMergeJournal {
	j := &IdentityMergeJournal{
		cfg:       normalizeConfig(cfg),
		now:       time.Now(),
		nextSeq:   1,
		nextMerge: 1,
		accounts:  make(map[string]*accountState),
		aliases:   make(map[string]aliasState),
		merges:    make(map[string]*mergeRecord),
		open:      make(map[string]string),
		history:   make(map[string][]Event),
	}
	return j
}

// SetNow injects the clock used by the journal.
func (j *IdentityMergeJournal) SetNow(now time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()
	j.now = now
}

// RegisterAccount stores the movable assets of a local account.
func (j *IdentityMergeJournal) RegisterAccount(tenant, subject string, assets Assets) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	if strings.TrimSpace(subject) == "" {
		return ErrInvalidSubject
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()

	key := accountKey(tenant, subject)
	if _, exists := j.accounts[key]; exists {
		return ErrAccountExists
	}
	j.accounts[key] = &accountState{
		Tenant:  tenant,
		Subject: subject,
		Assets:  cloneAssets(assets),
	}
	j.appendEventLocked(EventRegistered, subject, "", "", "")
	return nil
}

// AssetsOf returns the assets an account currently owns.
func (j *IdentityMergeJournal) AssetsOf(tenant, subject string) (Assets, error) {
	if strings.TrimSpace(tenant) == "" {
		return Assets{}, ErrInvalidTenant
	}
	if strings.TrimSpace(subject) == "" {
		return Assets{}, ErrInvalidSubject
	}

	j.mu.RLock()
	defer j.mu.RUnlock()
	account, ok := j.accounts[accountKey(tenant, subject)]
	if !ok {
		return Assets{}, ErrAccountNotFound
	}
	return cloneAssets(account.Assets), nil
}

// Propose opens a merge proposal between two local accounts.
func (j *IdentityMergeJournal) Propose(tenant string, primary, secondary string, evidence []Proof) (MergeID, error) {
	if strings.TrimSpace(tenant) == "" {
		return MergeID{}, ErrInvalidTenant
	}
	if strings.TrimSpace(primary) == "" || strings.TrimSpace(secondary) == "" {
		return MergeID{}, ErrInvalidSubject
	}
	if primary == secondary {
		return MergeID{}, ErrSameSubject
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()
	j.sweepLocked(j.now)

	primaryKey := accountKey(tenant, primary)
	secondaryKey := accountKey(tenant, secondary)
	primaryAccount, ok := j.accounts[primaryKey]
	if !ok {
		return MergeID{}, ErrAccountNotFound
	}
	secondaryAccount, ok := j.accounts[secondaryKey]
	if !ok {
		return MergeID{}, ErrAccountNotFound
	}
	if len(evidence) == 0 {
		return MergeID{}, ErrEvidenceRequired
	}
	if _, aliased := j.aliases[primaryKey]; aliased {
		return MergeID{}, ErrMergeInProgress
	}
	if _, aliased := j.aliases[secondaryKey]; aliased {
		return MergeID{}, ErrMergeInProgress
	}
	if openID := j.open[primaryKey]; openID != "" || j.open[secondaryKey] != "" {
		if openID == "" {
			openID = j.open[secondaryKey]
		}
		if openID == j.open[primaryKey] && openID == j.open[secondaryKey] {
			if existing, exists := j.merges[openID]; exists && existing.State == StateProposed &&
				existing.PrimaryKey == primaryKey && existing.SecondaryKey == secondaryKey {
				return toMergeID(existing), nil
			}
		}
		return MergeID{}, ErrMergeInProgress
	}

	id := "merge-" + strconv.Itoa(j.nextMerge)
	j.nextMerge++
	conflicts := detectConflicts(primaryAccount.Assets, secondaryAccount.Assets)
	record := &mergeRecord{
		ID:           id,
		Tenant:       tenant,
		Primary:      primary,
		Secondary:    secondary,
		PrimaryKey:   primaryKey,
		SecondaryKey: secondaryKey,
		State:        StateProposed,
		Evidence:     cloneProofs(evidence),
		Conflicts:    conflicts,
		CreatedAt:    j.now,
	}
	j.merges[id] = record
	j.open[primaryKey] = id
	j.open[secondaryKey] = id
	j.appendEventLocked(EventProposed, primary, id, "", "")
	j.appendEventLocked(EventProposed, secondary, id, "", "")

	return toMergeID(record), nil
}

// Approve marks a proposal as approved by the given approver.
func (j *IdentityMergeJournal) Approve(mergeID, approver string) (MergeID, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()

	record, ok := j.merges[mergeID]
	if !ok {
		return MergeID{}, ErrMergeNotFound
	}
	if record.State == StateProposed && j.proposalExpired(record, j.now) {
		delete(j.merges, mergeID)
		j.releaseOpenLocked(record)
		return MergeID{}, ErrMergeNotFound
	}
	if strings.TrimSpace(approver) == "" {
		return MergeID{}, ErrApproverRequired
	}
	if record.State != StateProposed {
		return MergeID{}, ErrMergeState
	}

	record.State = StateApproved
	record.ApprovedAt = j.now
	record.ApprovedBy = approver
	j.appendEventLocked(EventApproved, record.Primary, record.ID, approver, "")
	j.appendEventLocked(EventApproved, record.Secondary, record.ID, approver, "")
	return toMergeID(record), nil
}

// Execute merges the secondary account into the primary one.
func (j *IdentityMergeJournal) Execute(mergeID string) (Result, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()

	record, ok := j.merges[mergeID]
	if !ok {
		return Result{}, ErrMergeNotFound
	}
	if record.State == StateProposed && j.proposalExpired(record, j.now) {
		delete(j.merges, mergeID)
		j.releaseOpenLocked(record)
		return Result{}, ErrMergeNotFound
	}
	if record.State == StateExecuted {
		return record.ExecuteResult, nil
	}
	if record.State != StateApproved {
		return Result{}, ErrMergeState
	}

	primaryAccount, ok := j.accounts[record.PrimaryKey]
	if !ok {
		return Result{}, ErrAccountNotFound
	}
	secondaryAccount, ok := j.accounts[record.SecondaryKey]
	if !ok {
		return Result{}, ErrAccountNotFound
	}

	conflicts := detectConflicts(primaryAccount.Assets, secondaryAccount.Assets)
	if len(conflicts) > 0 {
		record.Conflicts = conflicts
		return Result{}, ErrMergeConflict
	}

	primaryBefore := cloneAssets(primaryAccount.Assets)
	secondaryBefore := cloneAssets(secondaryAccount.Assets)
	merged := mergeAssets(primaryBefore, secondaryBefore)

	primaryAccount.Assets = cloneAssets(merged)
	secondaryAccount.Assets = Assets{}
	record.PrimaryBefore = primaryBefore
	record.SecondaryBefore = secondaryBefore
	record.State = StateExecuted
	record.ExecutedAt = j.now
	record.WindowEndsAt = j.now.Add(j.cfg.RevertWindow)
	record.ExecuteResult = Result{
		MergeID:      record.ID,
		Tenant:       record.Tenant,
		Canonical:    record.Primary,
		Credentials:  len(merged.Credentials),
		Groups:       len(merged.Groups),
		Devices:      len(merged.Devices),
		WindowEndsAt: record.WindowEndsAt,
	}
	record.Conflicts = nil
	j.aliases[record.SecondaryKey] = aliasState{
		Tenant:        record.Tenant,
		Subject:       record.Secondary,
		TargetTenant:  record.Tenant,
		TargetSubject: record.Primary,
		MergeID:       record.ID,
	}
	j.releaseOpenLocked(record)
	j.appendEventLocked(EventExecuted, record.Primary, record.ID, "", "")
	j.appendEventLocked(EventExecuted, record.Secondary, record.ID, "", "")
	return record.ExecuteResult, nil
}

// Revert splits an executed merge back into the two original accounts.
func (j *IdentityMergeJournal) Revert(mergeID, reason string) (Result, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()

	record, ok := j.merges[mergeID]
	if !ok {
		return Result{}, ErrMergeNotFound
	}
	if record.State != StateExecuted {
		return Result{}, ErrMergeState
	}
	if strings.TrimSpace(reason) == "" {
		return Result{}, ErrReasonRequired
	}
	if !j.now.Before(record.WindowEndsAt) {
		return Result{}, ErrRevertWindowClosed
	}

	primaryAccount, ok := j.accounts[record.PrimaryKey]
	if !ok {
		return Result{}, ErrAccountNotFound
	}
	secondaryAccount, ok := j.accounts[record.SecondaryKey]
	if !ok {
		return Result{}, ErrAccountNotFound
	}

	primaryAccount.Assets = cloneAssets(record.PrimaryBefore)
	secondaryAccount.Assets = cloneAssets(record.SecondaryBefore)
	if alias, ok := j.aliases[record.SecondaryKey]; ok && alias.MergeID == record.ID {
		delete(j.aliases, record.SecondaryKey)
	}

	record.State = StateReverted
	record.RevertedAt = j.now
	record.RevertReason = reason
	record.RevertResult = Result{
		MergeID:      record.ID,
		Tenant:       record.Tenant,
		Canonical:    record.Primary,
		Credentials:  len(primaryAccount.Assets.Credentials),
		Groups:       len(primaryAccount.Assets.Groups),
		Devices:      len(primaryAccount.Assets.Devices),
		Reverted:     true,
		WindowEndsAt: record.WindowEndsAt,
	}
	j.appendEventLocked(EventReverted, record.Primary, record.ID, "", reason)
	j.appendEventLocked(EventReverted, record.Secondary, record.ID, "", reason)
	return record.RevertResult, nil
}

// Resolve returns the account a subject currently belongs to.
func (j *IdentityMergeJournal) Resolve(tenant, subject string) (Canonical, error) {
	if strings.TrimSpace(tenant) == "" {
		return Canonical{}, ErrInvalidTenant
	}
	if strings.TrimSpace(subject) == "" {
		return Canonical{}, ErrInvalidSubject
	}

	j.mu.RLock()
	defer j.mu.RUnlock()
	start := accountKey(tenant, subject)
	if _, ok := j.accounts[start]; !ok {
		return Canonical{}, ErrAccountNotFound
	}

	current := accountState{Tenant: tenant, Subject: subject}
	currentKey := start
	merged := false
	mergeID := ""
	seen := make(map[string]bool)
	for {
		if seen[currentKey] {
			return Canonical{}, ErrBadSnapshot
		}
		seen[currentKey] = true
		alias, ok := j.aliases[currentKey]
		if !ok {
			break
		}
		if !merged {
			mergeID = alias.MergeID
		}
		merged = true
		currentKey = accountKey(alias.TargetTenant, alias.TargetSubject)
		account, ok := j.accounts[currentKey]
		if !ok {
			return Canonical{}, ErrAccountNotFound
		}
		current = *account
	}
	return Canonical{
		Tenant:  current.Tenant,
		Subject: current.Subject,
		Merged:  merged,
		MergeID: mergeID,
	}, nil
}

// Conflicts lists the credential clashes detected for a merge.
func (j *IdentityMergeJournal) Conflicts(mergeID string) ([]Conflict, error) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	record, ok := j.merges[mergeID]
	if !ok {
		return nil, ErrMergeNotFound
	}
	return cloneConflicts(record.Conflicts), nil
}

// History returns the journal entries of a subject ordered by sequence.
func (j *IdentityMergeJournal) History(subject string) ([]Event, error) {
	if strings.TrimSpace(subject) == "" {
		return nil, ErrInvalidSubject
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	events := j.history[subject]
	out := make([]Event, len(events))
	copy(out, events)
	return out, nil
}

// Purge removes a finished merge from the journal.
func (j *IdentityMergeJournal) Purge(mergeID string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()

	record, ok := j.merges[mergeID]
	if !ok {
		return ErrMergeNotFound
	}
	if record.State != StateExecuted && record.State != StateReverted {
		return ErrMergeState
	}
	delete(j.merges, mergeID)
	j.releaseOpenLocked(record)
	return nil
}

// Sweep drops proposals past their lifetime and reports the count.
func (j *IdentityMergeJournal) Sweep(now time.Time) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ensureLocked()
	if now.IsZero() {
		now = j.now
	}

	return j.sweepLocked(now)
}

// Snapshot serialises accounts, aliases, merges and journal entries.
func (j *IdentityMergeJournal) Snapshot() ([]byte, error) {
	j.mu.RLock()
	defer j.mu.RUnlock()

	payload := journalSnapshot{
		Version:   snapshotFormatVersion,
		Config:    j.cfg,
		Now:       j.now,
		NextSeq:   j.nextSeq,
		NextMerge: j.nextMerge,
	}
	for _, account := range j.accounts {
		payload.Accounts = append(payload.Accounts, accountState{
			Tenant:  account.Tenant,
			Subject: account.Subject,
			Assets:  cloneAssets(account.Assets),
		})
	}
	for _, alias := range j.aliases {
		payload.Aliases = append(payload.Aliases, alias)
	}
	for _, record := range j.merges {
		payload.Merges = append(payload.Merges, snapshotMerge(record))
	}
	for _, events := range j.history {
		payload.Events = append(payload.Events, events...)
	}

	sort.Slice(payload.Accounts, func(i, k int) bool {
		if payload.Accounts[i].Tenant != payload.Accounts[k].Tenant {
			return payload.Accounts[i].Tenant < payload.Accounts[k].Tenant
		}
		return payload.Accounts[i].Subject < payload.Accounts[k].Subject
	})
	sort.Slice(payload.Aliases, func(i, k int) bool {
		if payload.Aliases[i].Tenant != payload.Aliases[k].Tenant {
			return payload.Aliases[i].Tenant < payload.Aliases[k].Tenant
		}
		return payload.Aliases[i].Subject < payload.Aliases[k].Subject
	})
	sort.Slice(payload.Merges, func(i, k int) bool {
		return payload.Merges[i].ID < payload.Merges[k].ID
	})
	sort.Slice(payload.Events, func(i, k int) bool {
		return payload.Events[i].Seq < payload.Events[k].Seq
	})

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	envelope, err := json.Marshal(snapshotEnvelope{
		Version:  snapshotFormatVersion,
		Checksum: hex.EncodeToString(digest[:]),
		Payload:  encoded,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces the journal from a snapshot payload.
func (j *IdentityMergeJournal) Restore(data []byte) error {
	if len(data) == 0 || !json.Valid(data) {
		return ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotFormatVersion || envelope.Checksum == "" || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(digest[:])) {
		return ErrBadSnapshot
	}

	var payload journalSnapshot
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil || payload.Version != snapshotFormatVersion {
		return ErrBadSnapshot
	}
	restored, err := restoreState(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	j.mu.Lock()
	if j.cfg == (MergeConfig{}) {
		j.cfg = restored.cfg
	} else {
		j.cfg = normalizeConfig(j.cfg)
	}
	if j.now.IsZero() {
		j.now = restored.now
	}
	j.nextSeq = restored.nextSeq
	j.nextMerge = restored.nextMerge
	j.accounts = restored.accounts
	j.aliases = restored.aliases
	j.merges = restored.merges
	j.open = restored.open
	j.history = restored.history
	j.mu.Unlock()
	return nil
}

func restoreState(payload journalSnapshot) (*IdentityMergeJournal, error) {
	restored := &IdentityMergeJournal{
		cfg:       normalizeConfig(payload.Config),
		now:       payload.Now,
		nextSeq:   payload.NextSeq,
		nextMerge: payload.NextMerge,
		accounts:  make(map[string]*accountState),
		aliases:   make(map[string]aliasState),
		merges:    make(map[string]*mergeRecord),
		open:      make(map[string]string),
		history:   make(map[string][]Event),
	}
	if restored.now.IsZero() {
		restored.now = time.Now()
	}
	if restored.nextMerge < 1 {
		restored.nextMerge = 1
	}

	for _, account := range payload.Accounts {
		if strings.TrimSpace(account.Tenant) == "" || strings.TrimSpace(account.Subject) == "" {
			return nil, ErrBadSnapshot
		}
		key := accountKey(account.Tenant, account.Subject)
		if _, exists := restored.accounts[key]; exists {
			return nil, ErrBadSnapshot
		}
		restored.accounts[key] = &accountState{
			Tenant:  account.Tenant,
			Subject: account.Subject,
			Assets:  cloneAssets(account.Assets),
		}
	}

	for _, alias := range payload.Aliases {
		sourceKey := accountKey(alias.Tenant, alias.Subject)
		targetKey := accountKey(alias.TargetTenant, alias.TargetSubject)
		if _, exists := restored.accounts[sourceKey]; !exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.accounts[targetKey]; !exists {
			return nil, ErrBadSnapshot
		}
		if alias.MergeID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.aliases[sourceKey]; exists {
			return nil, ErrBadSnapshot
		}
		restored.aliases[sourceKey] = alias
	}

	for _, snapshot := range payload.Merges {
		if snapshot.ID == "" || strings.TrimSpace(snapshot.Tenant) == "" ||
			strings.TrimSpace(snapshot.Primary) == "" || strings.TrimSpace(snapshot.Secondary) == "" ||
			snapshot.Primary == snapshot.Secondary {
			return nil, ErrBadSnapshot
		}
		if !validState(snapshot.State) {
			return nil, ErrBadSnapshot
		}
		primaryKey := accountKey(snapshot.Tenant, snapshot.Primary)
		secondaryKey := accountKey(snapshot.Tenant, snapshot.Secondary)
		if _, exists := restored.accounts[primaryKey]; !exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.accounts[secondaryKey]; !exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.merges[snapshot.ID]; exists {
			return nil, ErrBadSnapshot
		}
		record := &mergeRecord{
			ID:              snapshot.ID,
			Tenant:          snapshot.Tenant,
			Primary:         snapshot.Primary,
			Secondary:       snapshot.Secondary,
			PrimaryKey:      primaryKey,
			SecondaryKey:    secondaryKey,
			State:           snapshot.State,
			Evidence:        cloneProofs(snapshot.Evidence),
			Conflicts:       cloneConflicts(snapshot.Conflicts),
			PrimaryBefore:   cloneAssets(snapshot.PrimaryBefore),
			SecondaryBefore: cloneAssets(snapshot.SecondaryBefore),
			ExecuteResult:   snapshot.ExecuteResult,
			RevertResult:    snapshot.RevertResult,
			CreatedAt:       snapshot.CreatedAt,
			ApprovedAt:      snapshot.ApprovedAt,
			ApprovedBy:      snapshot.ApprovedBy,
			ExecutedAt:      snapshot.ExecutedAt,
			RevertedAt:      snapshot.RevertedAt,
			RevertReason:    snapshot.RevertReason,
			WindowEndsAt:    snapshot.WindowEndsAt,
		}
		restored.merges[record.ID] = record
		if record.State == StateProposed || record.State == StateApproved {
			if restored.open[primaryKey] != "" || restored.open[secondaryKey] != "" {
				return nil, ErrBadSnapshot
			}
			restored.open[primaryKey] = record.ID
			restored.open[secondaryKey] = record.ID
		}
	}

	seenSeq := make(map[int]bool)
	maxSeq := 0
	for _, event := range payload.Events {
		if event.Seq <= 0 || strings.TrimSpace(event.Subject) == "" || seenSeq[event.Seq] {
			return nil, ErrBadSnapshot
		}
		seenSeq[event.Seq] = true
		if event.Seq > maxSeq {
			maxSeq = event.Seq
		}
		restored.history[event.Subject] = append(restored.history[event.Subject], event)
	}
	for subject, events := range restored.history {
		sort.Slice(events, func(i, k int) bool { return events[i].Seq < events[k].Seq })
		if len(events) > MaxHistoryPerSubject {
			events = append([]Event(nil), events[len(events)-MaxHistoryPerSubject:]...)
		}
		restored.history[subject] = events
	}
	if restored.nextSeq <= maxSeq {
		restored.nextSeq = maxSeq + 1
	}
	if restored.nextSeq < 1 {
		restored.nextSeq = 1
	}
	return restored, nil
}

func (j *IdentityMergeJournal) ensureLocked() {
	if j.accounts == nil {
		j.accounts = make(map[string]*accountState)
	}
	if j.aliases == nil {
		j.aliases = make(map[string]aliasState)
	}
	if j.merges == nil {
		j.merges = make(map[string]*mergeRecord)
	}
	if j.open == nil {
		j.open = make(map[string]string)
	}
	if j.history == nil {
		j.history = make(map[string][]Event)
	}
	j.cfg = normalizeConfig(j.cfg)
	if j.now.IsZero() {
		j.now = time.Now()
	}
	if j.nextSeq < 1 {
		j.nextSeq = 1
	}
	if j.nextMerge < 1 {
		j.nextMerge = 1
	}
}

func (j *IdentityMergeJournal) appendEventLocked(kind, subject, mergeID, actor, reason string) {
	event := Event{
		Seq:     j.nextSeq,
		Kind:    kind,
		Subject: subject,
		MergeID: mergeID,
		Actor:   actor,
		Reason:  reason,
		At:      j.now,
	}
	j.nextSeq++
	events := append(j.history[subject], event)
	if len(events) > MaxHistoryPerSubject {
		events = append([]Event(nil), events[len(events)-MaxHistoryPerSubject:]...)
	}
	j.history[subject] = events
}

func (j *IdentityMergeJournal) releaseOpenLocked(record *mergeRecord) {
	if j.open[record.PrimaryKey] == record.ID {
		delete(j.open, record.PrimaryKey)
	}
	if j.open[record.SecondaryKey] == record.ID {
		delete(j.open, record.SecondaryKey)
	}
}

func (j *IdentityMergeJournal) proposalExpired(record *mergeRecord, now time.Time) bool {
	return !now.Before(record.CreatedAt.Add(j.cfg.ProposalTTL))
}

func (j *IdentityMergeJournal) sweepLocked(now time.Time) int {
	removed := 0
	for id, record := range j.merges {
		if record.State != StateProposed || !j.proposalExpired(record, now) {
			continue
		}
		delete(j.merges, id)
		j.releaseOpenLocked(record)
		removed++
	}
	return removed
}

func accountKey(tenant, subject string) string {
	return tenant + "\x00" + subject
}

func normalizeConfig(cfg MergeConfig) MergeConfig {
	if cfg.ProposalTTL <= 0 {
		cfg.ProposalTTL = DefaultProposalTTL
	}
	if cfg.RevertWindow <= 0 {
		cfg.RevertWindow = DefaultRevertWindow
	}
	return cfg
}

func toMergeID(record *mergeRecord) MergeID {
	return MergeID{
		ID:        record.ID,
		Tenant:    record.Tenant,
		Primary:   record.Primary,
		Secondary: record.Secondary,
		State:     record.State,
	}
}

func snapshotMerge(record *mergeRecord) mergeSnapshot {
	return mergeSnapshot{
		ID:              record.ID,
		Tenant:          record.Tenant,
		Primary:         record.Primary,
		Secondary:       record.Secondary,
		State:           record.State,
		Evidence:        cloneProofs(record.Evidence),
		Conflicts:       cloneConflicts(record.Conflicts),
		PrimaryBefore:   cloneAssets(record.PrimaryBefore),
		SecondaryBefore: cloneAssets(record.SecondaryBefore),
		ExecuteResult:   record.ExecuteResult,
		RevertResult:    record.RevertResult,
		CreatedAt:       record.CreatedAt,
		ApprovedAt:      record.ApprovedAt,
		ApprovedBy:      record.ApprovedBy,
		ExecutedAt:      record.ExecutedAt,
		RevertedAt:      record.RevertedAt,
		RevertReason:    record.RevertReason,
		WindowEndsAt:    record.WindowEndsAt,
	}
}

func validState(state string) bool {
	switch state {
	case StateProposed, StateApproved, StateExecuted, StateReverted:
		return true
	default:
		return false
	}
}

func detectConflicts(primary, secondary Assets) []Conflict {
	byType := make(map[string][]Credential)
	for _, credential := range primary.Credentials {
		byType[credential.Type] = append(byType[credential.Type], credential)
	}
	var conflicts []Conflict
	for _, credential := range secondary.Credentials {
		for _, existing := range byType[credential.Type] {
			conflicts = append(conflicts, Conflict{
				Kind:      "credential",
				Type:      credential.Type,
				Primary:   existing.Value,
				Secondary: credential.Value,
			})
		}
	}
	sort.Slice(conflicts, func(i, k int) bool {
		if conflicts[i].Type != conflicts[k].Type {
			return conflicts[i].Type < conflicts[k].Type
		}
		if conflicts[i].Primary != conflicts[k].Primary {
			return conflicts[i].Primary < conflicts[k].Primary
		}
		return conflicts[i].Secondary < conflicts[k].Secondary
	})
	return conflicts
}

func mergeAssets(primary, secondary Assets) Assets {
	merged := Assets{}
	credentialSeen := make(map[string]bool)
	for _, credential := range append(cloneCredentials(primary.Credentials), secondary.Credentials...) {
		key := credential.Type + "\x00" + credential.Value
		if credentialSeen[key] {
			continue
		}
		credentialSeen[key] = true
		merged.Credentials = append(merged.Credentials, credential)
	}

	groupSeen := make(map[string]bool)
	for _, group := range append(cloneStrings(primary.Groups), secondary.Groups...) {
		if groupSeen[group] {
			continue
		}
		groupSeen[group] = true
		merged.Groups = append(merged.Groups, group)
	}

	deviceSeen := make(map[string]bool)
	for _, device := range append(cloneStrings(primary.Devices), secondary.Devices...) {
		if deviceSeen[device] {
			continue
		}
		deviceSeen[device] = true
		merged.Devices = append(merged.Devices, device)
	}
	return merged
}

func cloneAssets(assets Assets) Assets {
	return Assets{
		Credentials: cloneCredentials(assets.Credentials),
		Groups:      cloneStrings(assets.Groups),
		Devices:     cloneStrings(assets.Devices),
	}
}

func cloneCredentials(credentials []Credential) []Credential {
	if credentials == nil {
		return nil
	}
	out := make([]Credential, len(credentials))
	copy(out, credentials)
	return out
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func cloneProofs(proofs []Proof) []Proof {
	if proofs == nil {
		return nil
	}
	out := make([]Proof, len(proofs))
	copy(out, proofs)
	return out
}

func cloneConflicts(conflicts []Conflict) []Conflict {
	if conflicts == nil {
		return nil
	}
	out := make([]Conflict, len(conflicts))
	copy(out, conflicts)
	return out
}
