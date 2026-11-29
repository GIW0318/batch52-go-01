package task

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant       = errors.New("invalid tenant")
	ErrInvalidClient       = errors.New("invalid client")
	ErrInvalidSubject      = errors.New("invalid subject")
	ErrInvalidDetail       = errors.New("invalid authorization detail")
	ErrDuplicateDetailType = errors.New("duplicate detail type")
	ErrBadDetailJSON       = errors.New("malformed authorization detail payload")
	ErrTemplateNotFound    = errors.New("authorization template not found")
	ErrClientNotBound      = errors.New("client is not bound to a subject")
	ErrUnknownDetailType   = errors.New("detail type not registered for client")
	ErrDetailEscalation    = errors.New("detail exceeds the registered template")
	ErrGrantNotFound       = errors.New("authorization grant not found")
	ErrNotSubset           = errors.New("details are not a subset of the grant")
	ErrExceedsGranted      = errors.New("usage exceeds the granted amount")
	ErrGrantRevoked        = errors.New("authorization grant revoked")
	ErrGrantExpired        = errors.New("authorization grant expired")
	ErrReasonRequired      = errors.New("reason required")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultGrantTTL = 15 * time.Minute
)

// LedgerConfig carries the hard limits of the ledger.
type LedgerConfig struct {
	GrantTTL time.Duration
}

// Detail is one structured authorization detail.
type Detail struct {
	Type      string
	Actions   []string
	Locations []string
	Amount    int64
	Quantity  int64
	Currency  string
}

// Grant is one issued authorization grant.
type Grant struct {
	ID          string
	Tenant      string
	Client      string
	Subject     string
	Requested   []Detail
	Details     []Detail
	Consumed    []Detail
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Constrained bool
	Revoked     bool
	Reason      string
	Expired     bool
}

// BalanceLine reports the granted, consumed and remaining amounts of a type.
type BalanceLine struct {
	Type      string
	Granted   int64
	Consumed  int64
	Remaining int64
}

// Balance is the per type consumption snapshot of a grant.
type Balance struct {
	GrantID string
	Lines   []BalanceLine
}

type templateRecord struct {
	Tenant  string
	Client  string
	Details []Detail
}

type bindingRecord struct {
	Tenant  string
	Client  string
	Subject string
}

type grantState struct {
	grant    Grant
	consumed map[string]Detail
	seq      uint64
}

// RichAuthorizationLedger aligns structured details with client templates.
type RichAuthorizationLedger struct {
	mu           sync.RWMutex
	cfg          LedgerConfig
	now          time.Time
	templates    map[string]templateRecord
	bindings     map[string]bindingRecord
	grants       map[string]*grantState
	subjectIndex map[string][]string
	nextSeq      uint64
}

// NewRichAuthorizationLedger builds an empty ledger with the given limits.
func NewRichAuthorizationLedger(cfg LedgerConfig) *RichAuthorizationLedger {
	return &RichAuthorizationLedger{
		cfg:          cfg,
		now:          time.Now(),
		templates:    make(map[string]templateRecord),
		bindings:     make(map[string]bindingRecord),
		grants:       make(map[string]*grantState),
		subjectIndex: make(map[string][]string),
	}
}

// SetNow injects the clock used by the ledger.
func (l *RichAuthorizationLedger) SetNow(now time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// RegisterTemplate stores the detail whitelist of one tenant client.
func (l *RichAuthorizationLedger) RegisterTemplate(tenant, client string, tmpl []Detail) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	if strings.TrimSpace(client) == "" {
		return ErrInvalidClient
	}
	if len(tmpl) == 0 {
		return ErrInvalidDetail
	}

	seen := make(map[string]struct{}, len(tmpl))
	validated := make([]Detail, 0, len(tmpl))
	for _, detail := range tmpl {
		normalized, err := normalizeDetail(detail)
		if err != nil {
			return err
		}
		if _, exists := seen[normalized.Type]; exists {
			return ErrDuplicateDetailType
		}
		seen[normalized.Type] = struct{}{}
		validated = append(validated, normalized)
	}

	l.mu.Lock()
	l.templates[scopeKey(tenant, client)] = templateRecord{
		Tenant:  tenant,
		Client:  client,
		Details: validated,
	}
	l.mu.Unlock()
	return nil
}

// BindSubject attaches the client to the subject it acts for.
func (l *RichAuthorizationLedger) BindSubject(tenant, client, subject string) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	if strings.TrimSpace(client) == "" {
		return ErrInvalidClient
	}
	if strings.TrimSpace(subject) == "" {
		return ErrInvalidSubject
	}

	l.mu.Lock()
	l.bindings[scopeKey(tenant, client)] = bindingRecord{
		Tenant:  tenant,
		Client:  client,
		Subject: subject,
	}
	l.mu.Unlock()
	return nil
}

// Parse decodes a submitted authorization detail payload.
func (l *RichAuthorizationLedger) Parse(raw []byte) ([]Detail, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, ErrBadDetailJSON
	}

	var details []Detail
	if err := decodeStrict(raw, &details); err != nil {
		return nil, ErrBadDetailJSON
	}
	if len(details) == 0 {
		return nil, ErrInvalidDetail
	}

	result := make([]Detail, 0, len(details))
	for _, detail := range details {
		normalized, err := normalizeDetail(detail)
		if err != nil {
			return nil, ErrInvalidDetail
		}
		result = append(result, normalized)
	}
	return result, nil
}

// Request issues a grant for the wanted details.
func (l *RichAuthorizationLedger) Request(tenant, client string, want []Detail) (Grant, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	key := scopeKey(tenant, client)
	template, ok := l.templates[key]
	if !ok {
		return Grant{}, ErrTemplateNotFound
	}
	binding, ok := l.bindings[key]
	if !ok {
		return Grant{}, ErrClientNotBound
	}

	details, err := requestDetails(want, template.Details)
	if err != nil {
		return Grant{}, err
	}

	ttl := l.cfg.GrantTTL
	if ttl <= 0 {
		ttl = DefaultGrantTTL
	}
	issuedAt := l.now
	l.nextSeq++
	state := &grantState{
		grant: Grant{
			ID:        newGrantID(),
			Tenant:    tenant,
			Client:    client,
			Subject:   binding.Subject,
			Requested: cloneDetails(details),
			Details:   cloneDetails(details),
			IssuedAt:  issuedAt,
			ExpiresAt: issuedAt.Add(ttl),
		},
		consumed: make(map[string]Detail),
		seq:      l.nextSeq,
	}
	l.grants[state.grant.ID] = state
	l.subjectIndex[binding.Subject] = append(l.subjectIndex[binding.Subject], state.grant.ID)
	return l.cloneGrant(state), nil
}

// Constrain narrows an issued grant to an approved subset.
func (l *RichAuthorizationLedger) Constrain(grantID string, allowed []Detail) (Grant, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	state, ok := l.grants[grantID]
	if !ok {
		return Grant{}, ErrGrantNotFound
	}
	if state.grant.Revoked {
		return Grant{}, ErrGrantRevoked
	}
	if l.expired(state.grant, l.now) {
		return Grant{}, ErrGrantExpired
	}

	granted := detailsByType(state.grant.Details)
	seen := make(map[string]struct{}, len(allowed))
	narrowed := make([]Detail, 0, len(allowed))
	for _, detail := range allowed {
		normalized, err := normalizeDetail(detail)
		if err != nil {
			return Grant{}, ErrNotSubset
		}
		current, exists := granted[normalized.Type]
		if !exists || !isSubsetDetail(normalized, current) {
			return Grant{}, ErrNotSubset
		}
		if _, duplicate := seen[normalized.Type]; duplicate {
			continue
		}
		seen[normalized.Type] = struct{}{}
		narrowed = append(narrowed, normalized)
	}

	state.grant.Details = narrowed
	state.grant.Constrained = true
	return l.cloneGrant(state), nil
}

// Consume books usage against a grant and returns the new balance.
func (l *RichAuthorizationLedger) Consume(grantID string, usage []Detail) (Balance, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	state, ok := l.grants[grantID]
	if !ok {
		return Balance{}, ErrGrantNotFound
	}
	if state.grant.Revoked {
		return Balance{}, ErrGrantRevoked
	}
	if l.expired(state.grant, l.now) {
		return Balance{}, ErrGrantExpired
	}

	granted := detailsByType(state.grant.Details)
	delta := make(map[string]Detail)
	for _, detail := range usage {
		normalized, err := normalizeDetail(detail)
		if err != nil {
			return Balance{}, ErrInvalidDetail
		}
		current, exists := granted[normalized.Type]
		if !exists {
			return Balance{}, ErrExceedsGranted
		}
		aggregated := delta[normalized.Type]
		aggregated.Type = normalized.Type
		var overflow bool
		aggregated.Amount, overflow = checkedAdd(aggregated.Amount, normalized.Amount)
		if overflow {
			return Balance{}, ErrExceedsGranted
		}
		aggregated.Quantity, overflow = checkedAdd(aggregated.Quantity, normalized.Quantity)
		if overflow {
			return Balance{}, ErrExceedsGranted
		}
		delta[normalized.Type] = aggregated

		if exceeds(current.Amount, state.consumed[normalized.Type].Amount, aggregated.Amount) ||
			exceeds(current.Quantity, state.consumed[normalized.Type].Quantity, aggregated.Quantity) {
			return Balance{}, ErrExceedsGranted
		}
	}

	for detailType, amount := range delta {
		consumed := state.consumed[detailType]
		consumed.Type = detailType
		consumed.Amount += amount.Amount
		consumed.Quantity += amount.Quantity
		state.consumed[detailType] = consumed
	}
	return l.balance(state), nil
}

// Revoke invalidates a grant with a reason.
func (l *RichAuthorizationLedger) Revoke(grantID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.grants[grantID]
	if !ok {
		return ErrGrantNotFound
	}
	state.grant.Revoked = true
	state.grant.Reason = reason
	return nil
}

// Inspect returns one grant by identifier.
func (l *RichAuthorizationLedger) Inspect(grantID string) (Grant, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	state, ok := l.grants[grantID]
	if !ok {
		return Grant{}, ErrGrantNotFound
	}
	return l.cloneGrant(state), nil
}

// List returns the grants issued for a subject ordered by issue time.
func (l *RichAuthorizationLedger) List(subject string) ([]Grant, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	ids := l.subjectIndex[subject]
	states := make([]*grantState, 0, len(ids))
	for _, id := range ids {
		if state, ok := l.grants[id]; ok {
			states = append(states, state)
		}
	}
	sort.SliceStable(states, func(i, j int) bool {
		if states[i].grant.IssuedAt.Equal(states[j].grant.IssuedAt) {
			return states[i].seq < states[j].seq
		}
		return states[i].grant.IssuedAt.Before(states[j].grant.IssuedAt)
	})

	result := make([]Grant, 0, len(states))
	for _, state := range states {
		result = append(result, l.cloneGrant(state))
	}
	return result, nil
}

// Expire removes grants past their lifetime and reports the count.
func (l *RichAuthorizationLedger) Expire(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	removed := 0
	for id, state := range l.grants {
		if !now.Before(state.grant.ExpiresAt) {
			delete(l.grants, id)
			removed++
		}
	}
	if removed != 0 {
		l.rebuildSubjectIndexLocked()
	}
	return removed
}

// Snapshot serialises templates, bindings, grants and consumption.
func (l *RichAuthorizationLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	payload := snapshotPayload{NextSeq: l.nextSeq}

	templateKeys := make([]string, 0, len(l.templates))
	for key := range l.templates {
		templateKeys = append(templateKeys, key)
	}
	sort.Strings(templateKeys)
	for _, key := range templateKeys {
		template := l.templates[key]
		payload.Templates = append(payload.Templates, snapshotTemplate{
			Tenant:  template.Tenant,
			Client:  template.Client,
			Details: cloneDetails(template.Details),
		})
	}

	bindingKeys := make([]string, 0, len(l.bindings))
	for key := range l.bindings {
		bindingKeys = append(bindingKeys, key)
	}
	sort.Strings(bindingKeys)
	for _, key := range bindingKeys {
		binding := l.bindings[key]
		payload.Bindings = append(payload.Bindings, snapshotBinding{
			Tenant:  binding.Tenant,
			Client:  binding.Client,
			Subject: binding.Subject,
		})
	}

	states := make([]*grantState, 0, len(l.grants))
	for _, state := range l.grants {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		if states[i].seq == states[j].seq {
			return states[i].grant.ID < states[j].grant.ID
		}
		return states[i].seq < states[j].seq
	})
	for _, state := range states {
		payload.Grants = append(payload.Grants, snapshotGrant{
			ID:          state.grant.ID,
			Tenant:      state.grant.Tenant,
			Client:      state.grant.Client,
			Subject:     state.grant.Subject,
			Requested:   cloneDetails(state.grant.Requested),
			Details:     cloneDetails(state.grant.Details),
			Consumed:    consumedDetails(state.consumed),
			IssuedAt:    state.grant.IssuedAt,
			ExpiresAt:   state.grant.ExpiresAt,
			Constrained: state.grant.Constrained,
			Revoked:     state.grant.Revoked,
			Reason:      state.grant.Reason,
			Seq:         state.seq,
		})
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  json.RawMessage(rawPayload),
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the ledger from a snapshot payload.
func (l *RichAuthorizationLedger) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := decodeStrict(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}

	templates := make(map[string]templateRecord, len(payload.Templates))
	for _, template := range payload.Templates {
		if strings.TrimSpace(template.Tenant) == "" || strings.TrimSpace(template.Client) == "" || len(template.Details) == 0 {
			return ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(template.Details))
		details := make([]Detail, 0, len(template.Details))
		for _, detail := range template.Details {
			normalized, err := normalizeDetail(detail)
			if err != nil {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[normalized.Type]; duplicate {
				return ErrBadSnapshot
			}
			seen[normalized.Type] = struct{}{}
			details = append(details, normalized)
		}
		key := scopeKey(template.Tenant, template.Client)
		if _, duplicate := templates[key]; duplicate {
			return ErrBadSnapshot
		}
		templates[key] = templateRecord{
			Tenant:  template.Tenant,
			Client:  template.Client,
			Details: details,
		}
	}

	bindings := make(map[string]bindingRecord, len(payload.Bindings))
	for _, binding := range payload.Bindings {
		if strings.TrimSpace(binding.Tenant) == "" || strings.TrimSpace(binding.Client) == "" || strings.TrimSpace(binding.Subject) == "" {
			return ErrBadSnapshot
		}
		key := scopeKey(binding.Tenant, binding.Client)
		if _, duplicate := bindings[key]; duplicate {
			return ErrBadSnapshot
		}
		bindings[key] = bindingRecord{
			Tenant:  binding.Tenant,
			Client:  binding.Client,
			Subject: binding.Subject,
		}
	}

	grants := make(map[string]*grantState, len(payload.Grants))
	subjectIndex := make(map[string][]string)
	seenSeq := make(map[uint64]struct{}, len(payload.Grants))
	var maxSeq uint64
	for _, grant := range payload.Grants {
		if grant.ID == "" || strings.TrimSpace(grant.Tenant) == "" || strings.TrimSpace(grant.Client) == "" || strings.TrimSpace(grant.Subject) == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := grants[grant.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, duplicate := seenSeq[grant.Seq]; duplicate {
			return ErrBadSnapshot
		}
		if grant.ExpiresAt.Before(grant.IssuedAt) {
			return ErrBadSnapshot
		}
		if grant.Revoked && strings.TrimSpace(grant.Reason) == "" {
			return ErrBadSnapshot
		}

		details, err := restoredDetails(grant.Details)
		if err != nil {
			return ErrBadSnapshot
		}
		requested, err := restoredDetails(grant.Requested)
		if err != nil {
			return ErrBadSnapshot
		}
		consumed := make(map[string]Detail, len(grant.Consumed))
		for _, detail := range grant.Consumed {
			normalized, err := normalizeDetail(detail)
			if err != nil {
				return ErrBadSnapshot
			}
			if _, duplicate := consumed[normalized.Type]; duplicate {
				return ErrBadSnapshot
			}
			consumed[normalized.Type] = normalized
		}
		if !grant.Constrained {
			limits := detailsByType(details)
			for detailType, detail := range consumed {
				limit, ok := limits[detailType]
				if !ok || detail.Amount > limit.Amount || detail.Quantity > limit.Quantity {
					return ErrBadSnapshot
				}
			}
		}

		state := &grantState{
			grant: Grant{
				ID:          grant.ID,
				Tenant:      grant.Tenant,
				Client:      grant.Client,
				Subject:     grant.Subject,
				Requested:   requested,
				Details:     details,
				IssuedAt:    grant.IssuedAt,
				ExpiresAt:   grant.ExpiresAt,
				Constrained: grant.Constrained,
				Revoked:     grant.Revoked,
				Reason:      grant.Reason,
			},
			consumed: consumed,
			seq:      grant.Seq,
		}
		grants[grant.ID] = state
		subjectIndex[grant.Subject] = append(subjectIndex[grant.Subject], grant.ID)
		seenSeq[grant.Seq] = struct{}{}
		if grant.Seq > maxSeq {
			maxSeq = grant.Seq
		}
	}

	nextSeq := payload.NextSeq
	if nextSeq < maxSeq {
		nextSeq = maxSeq
	}

	l.mu.Lock()
	l.templates = templates
	l.bindings = bindings
	l.grants = grants
	l.subjectIndex = subjectIndex
	l.nextSeq = nextSeq
	l.mu.Unlock()
	return nil
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotPayload struct {
	NextSeq   uint64             `json:"next_seq"`
	Templates []snapshotTemplate `json:"templates"`
	Bindings  []snapshotBinding  `json:"bindings"`
	Grants    []snapshotGrant    `json:"grants"`
}

type snapshotTemplate struct {
	Tenant  string   `json:"tenant"`
	Client  string   `json:"client"`
	Details []Detail `json:"details"`
}

type snapshotBinding struct {
	Tenant  string `json:"tenant"`
	Client  string `json:"client"`
	Subject string `json:"subject"`
}

type snapshotGrant struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"tenant"`
	Client      string    `json:"client"`
	Subject     string    `json:"subject"`
	Requested   []Detail  `json:"requested"`
	Details     []Detail  `json:"details"`
	Consumed    []Detail  `json:"consumed"`
	IssuedAt    time.Time `json:"issued_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	Constrained bool      `json:"constrained"`
	Revoked     bool      `json:"revoked"`
	Reason      string    `json:"reason"`
	Seq         uint64    `json:"seq"`
}

const snapshotVersion = 1

func scopeKey(tenant, client string) string {
	return tenant + "\x00" + client
}

func normalizeDetail(detail Detail) (Detail, error) {
	detail.Type = strings.TrimSpace(detail.Type)
	if detail.Type == "" || detail.Amount < 0 || detail.Quantity < 0 {
		return Detail{}, ErrInvalidDetail
	}
	detail.Actions = cloneStrings(detail.Actions)
	detail.Locations = cloneStrings(detail.Locations)
	return detail, nil
}

func requestDetails(want, template []Detail) ([]Detail, error) {
	if len(want) == 0 {
		return nil, ErrInvalidDetail
	}

	normalized := make([]Detail, 0, len(want))
	seen := make(map[string]struct{}, len(want))
	for _, detail := range want {
		item, err := normalizeDetail(detail)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[item.Type]; duplicate {
			continue
		}
		seen[item.Type] = struct{}{}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		return nil, ErrInvalidDetail
	}

	limits := detailsByType(template)
	for _, detail := range normalized {
		limit, ok := limits[detail.Type]
		if !ok {
			return nil, ErrUnknownDetailType
		}
		if detail.Amount > limit.Amount || detail.Quantity > limit.Quantity ||
			!containsAll(detail.Actions, limit.Actions) ||
			!containsAll(detail.Locations, limit.Locations) ||
			(detail.Currency != "" && detail.Currency != limit.Currency) {
			return nil, ErrDetailEscalation
		}
	}
	return normalized, nil
}

func detailsByType(details []Detail) map[string]Detail {
	result := make(map[string]Detail, len(details))
	for _, detail := range details {
		if _, exists := result[detail.Type]; !exists {
			result[detail.Type] = detail
		}
	}
	return result
}

func isSubsetDetail(candidate, granted Detail) bool {
	if candidate.Amount > granted.Amount || candidate.Quantity > granted.Quantity {
		return false
	}
	if !containsAll(candidate.Actions, granted.Actions) || !containsAll(candidate.Locations, granted.Locations) {
		return false
	}
	return candidate.Currency == "" || candidate.Currency == granted.Currency
}

func containsAll(values, allowed []string) bool {
	if len(values) == 0 {
		return true
	}
	if len(allowed) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(allowed))
	for _, value := range allowed {
		set[value] = struct{}{}
	}
	for _, value := range values {
		if _, ok := set[value]; !ok {
			return false
		}
	}
	return true
}

func (l *RichAuthorizationLedger) expired(grant Grant, now time.Time) bool {
	return !now.Before(grant.ExpiresAt)
}

func (l *RichAuthorizationLedger) cloneGrant(state *grantState) Grant {
	grant := state.grant
	grant.Requested = cloneDetails(state.grant.Requested)
	grant.Details = cloneDetails(state.grant.Details)
	grant.Consumed = consumedDetails(state.consumed)
	grant.Expired = l.expired(grant, l.now)
	return grant
}

func (l *RichAuthorizationLedger) balance(state *grantState) Balance {
	granted := detailsByType(state.grant.Details)
	types := make(map[string]struct{}, len(granted)+len(state.consumed))
	for detailType := range granted {
		types[detailType] = struct{}{}
	}
	for detailType := range state.consumed {
		types[detailType] = struct{}{}
	}

	names := make([]string, 0, len(types))
	for detailType := range types {
		names = append(names, detailType)
	}
	sort.Strings(names)

	lines := make([]BalanceLine, 0, len(names))
	for _, detailType := range names {
		grantedDetail, hasGranted := granted[detailType]
		consumedDetail := state.consumed[detailType]
		grantedAmount, consumedAmount := balanceValues(grantedDetail, hasGranted, consumedDetail)
		remaining := grantedAmount - consumedAmount
		if remaining < 0 {
			remaining = 0
		}
		lines = append(lines, BalanceLine{
			Type:      detailType,
			Granted:   grantedAmount,
			Consumed:  consumedAmount,
			Remaining: remaining,
		})
	}
	return Balance{GrantID: state.grant.ID, Lines: lines}
}

func balanceValues(granted Detail, hasGranted bool, consumed Detail) (int64, int64) {
	if hasGranted {
		if granted.Quantity != 0 && granted.Amount == 0 {
			return granted.Quantity, consumed.Quantity
		}
		return granted.Amount, consumed.Amount
	}
	if consumed.Quantity != 0 && consumed.Amount == 0 {
		return 0, consumed.Quantity
	}
	return 0, consumed.Amount
}

func (l *RichAuthorizationLedger) rebuildSubjectIndexLocked() {
	l.subjectIndex = make(map[string][]string)
	for id, state := range l.grants {
		l.subjectIndex[state.grant.Subject] = append(l.subjectIndex[state.grant.Subject], id)
	}
}

func consumedDetails(consumed map[string]Detail) []Detail {
	types := make([]string, 0, len(consumed))
	for detailType := range consumed {
		types = append(types, detailType)
	}
	sort.Strings(types)
	result := make([]Detail, 0, len(types))
	for _, detailType := range types {
		detail := consumed[detailType]
		detail.Type = detailType
		detail.Actions = cloneStrings(detail.Actions)
		detail.Locations = cloneStrings(detail.Locations)
		result = append(result, detail)
	}
	return result
}

func restoredDetails(details []Detail) ([]Detail, error) {
	result := make([]Detail, 0, len(details))
	seen := make(map[string]struct{}, len(details))
	for _, detail := range details {
		normalized, err := normalizeDetail(detail)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[normalized.Type]; duplicate {
			return nil, ErrBadSnapshot
		}
		seen[normalized.Type] = struct{}{}
		result = append(result, normalized)
	}
	return result, nil
}

func cloneDetails(details []Detail) []Detail {
	if details == nil {
		return nil
	}
	result := make([]Detail, len(details))
	for i, detail := range details {
		result[i] = detail
		result[i].Actions = cloneStrings(detail.Actions)
		result[i].Locations = cloneStrings(detail.Locations)
	}
	return result
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func checkedAdd(a, b int64) (int64, bool) {
	if b > 0 && a > int64(^uint64(0)>>1)-b {
		return 0, true
	}
	return a + b, false
}

func exceeds(limit, used, delta int64) bool {
	if used > limit {
		return delta > 0
	}
	return delta > limit-used
}

func newGrantID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err == nil {
		return "grant-" + hex.EncodeToString(id[:])
	}
	return "grant-" + time.Now().UTC().Format("20060102150405.000000000")
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}
