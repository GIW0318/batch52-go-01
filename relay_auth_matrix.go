package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/mail"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var (
	ErrNoRules             = errors.New("no relay rules loaded")
	ErrInvalidRule         = errors.New("invalid relay rule")
	ErrInvalidEnvelope     = errors.New("invalid envelope")
	ErrNotAuthenticated    = errors.New("client not authenticated")
	ErrSenderNotLocal      = errors.New("sender domain is not local")
	ErrRelayDenied         = errors.New("recipient domain not allowed")
	ErrSourceNotAuthorized = errors.New("source address not in an authorized network")
	ErrQuotaExceeded       = errors.New("quota exceeded")
	ErrPrincipalUnknown    = errors.New("principal unknown")
	ErrNotDeferred         = errors.New("envelope is not deferred")
	ErrInvalidSize         = errors.New("invalid size")
	ErrDeferLimit          = errors.New("deferral limit exhausted")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")

	errInvalidDomain  = errors.New("invalid domain")
	errInvalidAddress = errors.New("invalid address")
)

// Verdict actions.
const (
	ActionLocal  = "local"
	ActionRelay  = "relay"
	ActionReject = "reject"
	ActionDefer  = "defer"
)

// Verdict reasons.
const (
	ReasonLocalDomain   = "local_domain"
	ReasonRelayed       = "relayed"
	ReasonUnknownDomain = "recipient_domain_not_allowed"
	ReasonSenderDomain  = "sender_domain_not_local"
	ReasonAuthRequired  = "authentication_required"
	ReasonSourceDenied  = "source_address_not_authorized"
	ReasonQuota         = "quota_exhausted"
)

// DeferRetryAfter is the retry hint returned together with a defer verdict.
const DeferRetryAfter = 5 * time.Minute

const snapshotVersion = 1

// Rule is one relay authorization rule of a tenant.
type Rule struct {
	ID             string
	LocalDomains   []string
	RelayDomains   []string
	AuthNets       []string
	AllowAnonymous bool
	QuotaBytes     int64
	MaxDeferrals   int
	MaxDeferWindow time.Duration
}

// Envelope is one mail transaction.
type Envelope struct {
	ID     string
	Tenant string
	From   string
	Rcpt   []string
	Size   int64
}

// ClientInfo describes the SMTP client asking for relay.
type ClientInfo struct {
	Addr     string
	AuthUser string
	AuthOK   bool
}

// Verdict is the relay decision.
type Verdict struct {
	Action     string
	Reason     string
	Principal  string
	QuotaLeft  int64
	RetryAfter time.Duration
}

// Principal is the normalized accounting identity of one client.
type Principal struct {
	Key  string
	User string
	Net  string
}

// Budget is the quota ledger of one principal.
type Budget struct {
	Principal string
	Limit     int64
	Used      int64
	Remaining int64
	Deferrals int
}

// Trace explains one relay decision.
type Trace struct {
	Steps     []string
	Action    string
	Reason    string
	Principal string
}

type compiledRule struct {
	spec  Rule
	local map[string]struct{}
	relay map[string]struct{}
	nets  []netip.Prefix
}

type tenantPolicy struct {
	rules    []Rule
	compiled []compiledRule
}

type relayBudget struct {
	limit      int64
	used       int64
	deferrals  int
	deferStart time.Time
}

type deferredEntry struct {
	env      Envelope
	until    time.Time
	firstAt  time.Time
	attempts int
}

type traceRecord struct {
	env   Envelope
	trace Trace
}

// RelayAuthMatrix decides whether a message may be relayed and charges quota.
type RelayAuthMatrix struct {
	mu       sync.RWMutex
	now      time.Time
	rules    map[string]*tenantPolicy
	budgets  map[string]*relayBudget
	deferred map[string]*deferredEntry
	traces   map[string]traceRecord
}

// NewRelayAuthMatrix returns an empty matrix.
func NewRelayAuthMatrix() *RelayAuthMatrix {
	return &RelayAuthMatrix{
		rules:    make(map[string]*tenantPolicy),
		budgets:  make(map[string]*relayBudget),
		deferred: make(map[string]*deferredEntry),
		traces:   make(map[string]traceRecord),
	}
}

// SetNow fixes the clock used for deferral bookkeeping.
func (m *RelayAuthMatrix) SetNow(now time.Time) {
	m.mu.Lock()
	m.now = now
	m.mu.Unlock()
}

// Load installs or replaces the relay rules of one tenant.
func (m *RelayAuthMatrix) Load(tenant string, rules []Rule) error {
	normalizedTenant, normalizedRules, err := normalizeRuleList(tenant, rules)
	if err != nil {
		return err
	}
	policy := compileRules(normalizedRules)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rules == nil {
		m.rules = make(map[string]*tenantPolicy)
	}
	m.rules[normalizedTenant] = policy
	m.traces = make(map[string]traceRecord)
	return nil
}

// Authorize evaluates one envelope against the tenant rules.
func (m *RelayAuthMatrix) Authorize(env Envelope, client ClientInfo) (Verdict, error) {
	parsed, err := parseEnvelope(env)
	if err != nil {
		return Verdict{Action: ActionReject}, ErrInvalidEnvelope
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	steps := []string{"envelope"}
	policy := m.rules[parsed.tenant]
	if policy == nil {
		return m.rejectLocked(parsed, steps, "sender_domain", ReasonSenderDomain, "", ErrSenderNotLocal)
	}

	senderCandidates := make([]compiledRule, 0, len(policy.compiled))
	for _, rule := range policy.compiled {
		if _, ok := rule.local[parsed.fromDomain]; ok {
			senderCandidates = append(senderCandidates, rule)
		}
	}
	if len(senderCandidates) == 0 {
		return m.rejectLocked(parsed, steps, "sender_domain", ReasonSenderDomain, "", ErrSenderNotLocal)
	}
	steps = append(steps, "sender_domain")

	principal, err := attributeClient(client)
	if err != nil {
		return m.rejectLocked(parsed, steps, "authentication", ReasonAuthRequired, "", ErrNotAuthenticated)
	}
	steps = append(steps, "authentication")

	sourceIP, err := parseSourceAddr(client.Addr)
	if err != nil {
		return m.rejectLocked(parsed, steps, "source_network", ReasonSourceDenied, principal.Key, ErrSourceNotAuthorized)
	}
	matching := make([]compiledRule, 0, len(senderCandidates))
	for _, rule := range senderCandidates {
		if prefixContainsAny(rule.nets, sourceIP) {
			matching = append(matching, rule)
		}
	}
	if len(matching) == 0 {
		return m.rejectLocked(parsed, steps, "source_network", ReasonSourceDenied, principal.Key, ErrSourceNotAuthorized)
	}
	steps = append(steps, "source_network")

	localDomains := make(map[string]struct{})
	relayDomains := make(map[string]struct{})
	for _, rule := range matching {
		for domain := range rule.local {
			localDomains[domain] = struct{}{}
		}
		for domain := range rule.relay {
			relayDomains[domain] = struct{}{}
		}
	}

	hasRelay := false
	for _, recipient := range parsed.rcpts {
		if _, ok := localDomains[recipient.domain]; ok {
			continue
		}
		if _, ok := relayDomains[recipient.domain]; ok {
			hasRelay = true
			continue
		}
		return m.rejectLocked(parsed, steps, "recipient_domain", ReasonUnknownDomain, principal.Key, ErrRelayDenied)
	}
	steps = append(steps, "recipient_domain")

	quotaRule := matching[0]
	budget := m.ensureBudgetLocked(principal.Key, quotaRule.spec.QuotaBytes)
	remaining := budget.limit - budget.used
	steps = append(steps, "quota")

	if !hasRelay {
		verdict := Verdict{
			Action:     ActionLocal,
			Reason:     ReasonLocalDomain,
			Principal:  principal.Key,
			QuotaLeft:  remaining,
			RetryAfter: 0,
		}
		m.storeTraceLocked(parsed, Trace{
			Steps:     steps,
			Action:    verdict.Action,
			Reason:    verdict.Reason,
			Principal: verdict.Principal,
		})
		return verdict, nil
	}

	if parsed.size > remaining {
		verdict := m.deferQuotaLocked(parsed, principal, quotaRule, budget, remaining)
		m.storeTraceLocked(parsed, Trace{
			Steps:     steps,
			Action:    verdict.Action,
			Reason:    verdict.Reason,
			Principal: verdict.Principal,
		})
		return verdict, nil
	}

	budget.used += parsed.size
	verdict := Verdict{
		Action:    ActionRelay,
		Reason:    ReasonRelayed,
		Principal: principal.Key,
		QuotaLeft: budget.limit - budget.used,
	}
	m.storeTraceLocked(parsed, Trace{
		Steps:     steps,
		Action:    verdict.Action,
		Reason:    verdict.Reason,
		Principal: verdict.Principal,
	})
	return verdict, nil
}

// Attribute normalizes the accounting identity of one client.
func (m *RelayAuthMatrix) Attribute(client ClientInfo) (Principal, error) {
	return attributeClient(client)
}

// Quota returns the budget of one principal.
func (m *RelayAuthMatrix) Quota(principal string) (Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	budget := m.budgets[principal]
	if budget == nil {
		return Budget{}, ErrPrincipalUnknown
	}
	return Budget{
		Principal: principal,
		Limit:     budget.limit,
		Used:      budget.used,
		Remaining: budget.limit - budget.used,
		Deferrals: budget.deferrals,
	}, nil
}

// Charge consumes quota of one principal.
func (m *RelayAuthMatrix) Charge(principal string, size int64) error {
	if size <= 0 {
		return ErrInvalidSize
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	budget := m.budgets[principal]
	if budget == nil {
		return ErrPrincipalUnknown
	}
	if size > budget.limit-budget.used {
		return ErrQuotaExceeded
	}
	budget.used += size
	return nil
}

// Defer parks one envelope until the given time.
func (m *RelayAuthMatrix) Defer(env Envelope, until time.Time) error {
	parsed, err := parseEnvelope(env)
	if err != nil {
		return ErrInvalidEnvelope
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.currentTimeLocked()
	key := deferKey(parsed.tenant, parsed.id)
	if m.deferred == nil {
		m.deferred = make(map[string]*deferredEntry)
	}

	firstAt := now
	attempts := 0
	if existing := m.deferred[key]; existing != nil {
		if !existing.firstAt.IsZero() {
			firstAt = existing.firstAt
		}
		attempts = existing.attempts
	}

	if policy := m.rules[parsed.tenant]; policy != nil {
		rule := deferralRuleFor(policy, parsed.fromDomain)
		if rule != nil {
			if rule.spec.MaxDeferrals <= 0 || rule.spec.MaxDeferWindow <= 0 {
				return ErrDeferLimit
			}
			if attempts >= rule.spec.MaxDeferrals {
				return ErrDeferLimit
			}
			if until.After(firstAt.Add(rule.spec.MaxDeferWindow)) {
				return ErrDeferLimit
			}
		}
	}

	m.deferred[key] = &deferredEntry{
		env:      cloneEnvelope(env),
		until:    until,
		firstAt:  firstAt,
		attempts: attempts + 1,
	}
	return nil
}

// Release removes one deferred envelope.
func (m *RelayAuthMatrix) Release(env Envelope) error {
	key := deferKey(strings.TrimSpace(env.Tenant), strings.TrimSpace(env.ID))

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deferred == nil {
		return ErrNotDeferred
	}
	if _, ok := m.deferred[key]; !ok {
		return ErrNotDeferred
	}
	delete(m.deferred, key)
	return nil
}

// Explain replays the decision of an envelope.
func (m *RelayAuthMatrix) Explain(env Envelope) (Trace, error) {
	parsed, err := parseEnvelope(env)
	if err != nil {
		return Trace{}, ErrInvalidEnvelope
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	key := deferKey(parsed.tenant, parsed.id)
	if record, ok := m.traces[key]; ok && sameEnvelope(record.env, env) {
		return copyTrace(record.trace), nil
	}

	policy := m.rules[parsed.tenant]
	if policy == nil {
		return Trace{}, ErrSenderNotLocal
	}
	candidates := make([]compiledRule, 0, len(policy.compiled))
	for _, rule := range policy.compiled {
		if _, ok := rule.local[parsed.fromDomain]; ok {
			candidates = append(candidates, rule)
		}
	}
	if len(candidates) == 0 {
		return Trace{}, ErrSenderNotLocal
	}

	localDomains := make(map[string]struct{})
	relayDomains := make(map[string]struct{})
	for _, rule := range candidates {
		for domain := range rule.local {
			localDomains[domain] = struct{}{}
		}
		for domain := range rule.relay {
			relayDomains[domain] = struct{}{}
		}
	}

	steps := append([]string{}, "envelope", "sender_domain")
	action := ActionLocal
	reason := ReasonLocalDomain
	for _, recipient := range parsed.rcpts {
		if _, ok := localDomains[recipient.domain]; ok {
			continue
		}
		if _, ok := relayDomains[recipient.domain]; ok {
			action = ActionRelay
			reason = ReasonRelayed
			continue
		}
		return Trace{}, ErrRelayDenied
	}
	if action == ActionRelay {
		steps = append(steps, "recipient_domain", "quota")
	} else {
		steps = append(steps, "recipient_domain", "quota")
	}
	return Trace{Steps: steps, Action: action, Reason: reason}, nil
}

// Sweep drops deferred envelopes whose retry time has passed.
func (m *RelayAuthMatrix) Sweep(now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for key, entry := range m.deferred {
		if !entry.until.After(now) {
			delete(m.deferred, key)
			count++
		}
	}
	return count
}

type snapshotBudget struct {
	Limit      int64     `json:"limit"`
	Used       int64     `json:"used"`
	Deferrals  int       `json:"deferrals"`
	DeferStart time.Time `json:"defer_start,omitempty"`
}

type snapshotDeferred struct {
	Envelope Envelope  `json:"envelope"`
	Until    time.Time `json:"until"`
	FirstAt  time.Time `json:"first_at,omitempty"`
	Attempts int       `json:"attempts"`
}

type snapshotState struct {
	Version  int                         `json:"version"`
	Now      time.Time                   `json:"now,omitempty"`
	Tenants  map[string][]Rule           `json:"tenants"`
	Budgets  map[string]snapshotBudget   `json:"budgets"`
	Deferred map[string]snapshotDeferred `json:"deferred"`
}

type snapshotFile struct {
	Version int             `json:"version"`
	Digest  string          `json:"digest"`
	State   json.RawMessage `json:"state"`
}

// Snapshot serialises rules, budgets and deferred envelopes.
func (m *RelayAuthMatrix) Snapshot() ([]byte, error) {
	m.mu.RLock()
	state := snapshotState{
		Version:  snapshotVersion,
		Now:      m.now,
		Tenants:  make(map[string][]Rule, len(m.rules)),
		Budgets:  make(map[string]snapshotBudget, len(m.budgets)),
		Deferred: make(map[string]snapshotDeferred, len(m.deferred)),
	}
	for tenant, policy := range m.rules {
		state.Tenants[tenant] = cloneRules(policy.rules)
	}
	for principal, budget := range m.budgets {
		state.Budgets[principal] = snapshotBudget{
			Limit:      budget.limit,
			Used:       budget.used,
			Deferrals:  budget.deferrals,
			DeferStart: budget.deferStart,
		}
	}
	for key, entry := range m.deferred {
		state.Deferred[key] = snapshotDeferred{
			Envelope: cloneEnvelope(entry.env),
			Until:    entry.until,
			FirstAt:  entry.firstAt,
			Attempts: entry.attempts,
		}
	}
	m.mu.RUnlock()

	stateBytes, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stateBytes)
	file := snapshotFile{
		Version: snapshotVersion,
		Digest:  hex.EncodeToString(sum[:]),
		State:   json.RawMessage(stateBytes),
	}
	return json.Marshal(file)
}

// Restore reloads rules, budgets and deferred envelopes.
func (m *RelayAuthMatrix) Restore(data []byte) error {
	var file snapshotFile
	if err := json.Unmarshal(data, &file); err != nil || file.Version != snapshotVersion || len(file.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(file.State)
	if file.Digest != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(file.State, &state); err != nil || state.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	newRules := make(map[string]*tenantPolicy, len(state.Tenants))
	for tenant, rules := range state.Tenants {
		normalizedTenant, normalizedRules, err := normalizeRuleList(tenant, rules)
		if err != nil || normalizedTenant != strings.TrimSpace(tenant) {
			return ErrBadSnapshot
		}
		if _, exists := newRules[normalizedTenant]; exists {
			return ErrBadSnapshot
		}
		newRules[normalizedTenant] = compileRules(normalizedRules)
	}

	newBudgets := make(map[string]*relayBudget, len(state.Budgets))
	for principal, budget := range state.Budgets {
		if strings.TrimSpace(principal) == "" || budget.Limit <= 0 || budget.Used < 0 || budget.Used > budget.Limit || budget.Deferrals < 0 {
			return ErrBadSnapshot
		}
		newBudgets[principal] = &relayBudget{
			limit:      budget.Limit,
			used:       budget.Used,
			deferrals:  budget.Deferrals,
			deferStart: budget.DeferStart,
		}
	}

	newDeferred := make(map[string]*deferredEntry, len(state.Deferred))
	for key, entry := range state.Deferred {
		parsed, err := parseEnvelope(entry.Envelope)
		if err != nil || key != deferKey(parsed.tenant, parsed.id) || entry.Attempts < 0 {
			return ErrBadSnapshot
		}
		newDeferred[key] = &deferredEntry{
			env:      cloneEnvelope(entry.Envelope),
			until:    entry.Until,
			firstAt:  entry.FirstAt,
			attempts: entry.Attempts,
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = state.Now
	m.rules = newRules
	m.budgets = newBudgets
	m.deferred = newDeferred
	m.traces = make(map[string]traceRecord)
	return nil
}

func (m *RelayAuthMatrix) rejectLocked(parsed parsedEnvelope, steps []string, step, reason, principal string, err error) (Verdict, error) {
	verdict := Verdict{Action: ActionReject, Reason: reason, Principal: principal}
	m.storeTraceLocked(parsed, Trace{
		Steps:     append(steps, step),
		Action:    verdict.Action,
		Reason:    verdict.Reason,
		Principal: verdict.Principal,
	})
	return verdict, err
}

func (m *RelayAuthMatrix) deferQuotaLocked(parsed parsedEnvelope, principal Principal, rule compiledRule, budget *relayBudget, remaining int64) Verdict {
	now := m.currentTimeLocked()
	if rule.spec.MaxDeferrals <= 0 || rule.spec.MaxDeferWindow <= 0 || budget.deferrals >= rule.spec.MaxDeferrals {
		return Verdict{
			Action:    ActionReject,
			Reason:    ReasonQuota,
			Principal: principal.Key,
			QuotaLeft: remaining,
		}
	}

	start := budget.deferStart
	if start.IsZero() {
		start = now
	}
	if !now.Before(start.Add(rule.spec.MaxDeferWindow)) {
		return Verdict{
			Action:    ActionReject,
			Reason:    ReasonQuota,
			Principal: principal.Key,
			QuotaLeft: remaining,
		}
	}

	until := now.Add(DeferRetryAfter)
	if until.After(start.Add(rule.spec.MaxDeferWindow)) {
		return Verdict{
			Action:    ActionReject,
			Reason:    ReasonQuota,
			Principal: principal.Key,
			QuotaLeft: remaining,
		}
	}

	budget.deferrals++
	budget.deferStart = start
	if m.deferred == nil {
		m.deferred = make(map[string]*deferredEntry)
	}
	key := deferKey(parsed.tenant, parsed.id)
	firstAt := start
	attempts := budget.deferrals
	if existing := m.deferred[key]; existing != nil {
		if !existing.firstAt.IsZero() && existing.firstAt.Before(firstAt) {
			firstAt = existing.firstAt
		}
		if existing.attempts > attempts {
			attempts = existing.attempts
		}
	}
	m.deferred[key] = &deferredEntry{
		env:      cloneEnvelope(parsed.raw),
		until:    until,
		firstAt:  firstAt,
		attempts: attempts,
	}
	return Verdict{
		Action:     ActionDefer,
		Reason:     ReasonQuota,
		Principal:  principal.Key,
		QuotaLeft:  remaining,
		RetryAfter: DeferRetryAfter,
	}
}

func (m *RelayAuthMatrix) ensureBudgetLocked(principal string, limit int64) *relayBudget {
	if m.budgets == nil {
		m.budgets = make(map[string]*relayBudget)
	}
	if budget := m.budgets[principal]; budget != nil {
		return budget
	}
	budget := &relayBudget{limit: limit}
	m.budgets[principal] = budget
	return budget
}

func (m *RelayAuthMatrix) currentTimeLocked() time.Time {
	if m.now.IsZero() {
		return time.Now()
	}
	return m.now
}

func (m *RelayAuthMatrix) storeTraceLocked(parsed parsedEnvelope, trace Trace) {
	if m.traces == nil {
		m.traces = make(map[string]traceRecord)
	}
	m.traces[deferKey(parsed.tenant, parsed.id)] = traceRecord{
		env:   cloneEnvelope(parsed.raw),
		trace: copyTrace(trace),
	}
}

type parsedMailbox struct {
	domain string
}

type parsedEnvelope struct {
	raw        Envelope
	id         string
	tenant     string
	fromDomain string
	rcpts      []parsedMailbox
	size       int64
}

func parseEnvelope(env Envelope) (parsedEnvelope, error) {
	id := strings.TrimSpace(env.ID)
	tenant := strings.TrimSpace(env.Tenant)
	if id == "" || tenant == "" || env.Size <= 0 || len(env.Rcpt) == 0 {
		return parsedEnvelope{}, ErrInvalidEnvelope
	}
	from, err := parseMailbox(env.From)
	if err != nil {
		return parsedEnvelope{}, ErrInvalidEnvelope
	}
	rcpts := make([]parsedMailbox, 0, len(env.Rcpt))
	for _, raw := range env.Rcpt {
		recipient, err := parseMailbox(raw)
		if err != nil {
			return parsedEnvelope{}, ErrInvalidEnvelope
		}
		rcpts = append(rcpts, recipient)
	}
	return parsedEnvelope{
		raw:        cloneEnvelope(env),
		id:         id,
		tenant:     tenant,
		fromDomain: from.domain,
		rcpts:      rcpts,
		size:       env.Size,
	}, nil
}

func parseMailbox(raw string) (parsedMailbox, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return parsedMailbox{}, errInvalidAddress
	}
	address, err := mail.ParseAddress(value)
	if err != nil {
		return parsedMailbox{}, err
	}
	at := strings.LastIndexByte(address.Address, '@')
	if at <= 0 || at == len(address.Address)-1 {
		return parsedMailbox{}, errInvalidAddress
	}
	if strings.TrimSpace(address.Address[:at]) == "" {
		return parsedMailbox{}, errInvalidAddress
	}
	domain, err := normalizeDomain(address.Address[at+1:])
	if err != nil {
		return parsedMailbox{}, err
	}
	return parsedMailbox{domain: domain}, nil
}

func normalizeRuleList(tenant string, rules []Rule) (string, []Rule, error) {
	tenant = strings.TrimSpace(tenant)
	if len(rules) == 0 {
		return "", nil, ErrNoRules
	}
	if tenant == "" {
		return "", nil, ErrInvalidRule
	}

	normalized := make([]Rule, 0, len(rules))
	for _, rule := range rules {
		id := strings.TrimSpace(rule.ID)
		if id == "" {
			return "", nil, ErrInvalidRule
		}
		locals, err := normalizeDomainSet(rule.LocalDomains)
		if err != nil {
			return "", nil, ErrInvalidRule
		}
		relays, err := normalizeDomainSet(rule.RelayDomains)
		if err != nil {
			return "", nil, ErrInvalidRule
		}
		if len(locals) == 0 && len(relays) == 0 {
			return "", nil, ErrInvalidRule
		}
		nets := make([]string, 0, len(rule.AuthNets))
		for _, raw := range rule.AuthNets {
			value := strings.TrimSpace(raw)
			if value == "" {
				return "", nil, ErrInvalidRule
			}
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return "", nil, ErrInvalidRule
			}
			nets = append(nets, prefix.Masked().String())
		}
		if rule.QuotaBytes <= 0 || rule.MaxDeferrals < 0 || rule.MaxDeferWindow < 0 {
			return "", nil, ErrInvalidRule
		}
		normalized = append(normalized, Rule{
			ID:             id,
			LocalDomains:   locals,
			RelayDomains:   relays,
			AuthNets:       nets,
			AllowAnonymous: rule.AllowAnonymous,
			QuotaBytes:     rule.QuotaBytes,
			MaxDeferrals:   rule.MaxDeferrals,
			MaxDeferWindow: rule.MaxDeferWindow,
		})
	}
	return tenant, normalized, nil
}

func normalizeDomainSet(domains []string) ([]string, error) {
	if len(domains) == 0 {
		return nil, nil
	}
	normalized := make([]string, 0, len(domains))
	seen := make(map[string]struct{}, len(domains))
	for _, raw := range domains {
		domain, err := normalizeDomain(raw)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		normalized = append(normalized, domain)
	}
	return normalized, nil
}

func normalizeDomain(raw string) (string, error) {
	domain := strings.ToLower(strings.TrimSpace(raw))
	domain = strings.TrimSuffix(domain, ".")
	if domain == "" || strings.ContainsAny(domain, " \t\r\n@<>") {
		return "", errInvalidDomain
	}
	if _, err := mail.ParseAddress("postmaster@" + domain); err != nil {
		return "", errInvalidDomain
	}
	return domain, nil
}

func compileRules(rules []Rule) *tenantPolicy {
	policy := &tenantPolicy{rules: cloneRules(rules)}
	policy.compiled = make([]compiledRule, 0, len(rules))
	for _, rule := range rules {
		compiled := compiledRule{
			spec:  cloneRule(rule),
			local: make(map[string]struct{}, len(rule.LocalDomains)),
			relay: make(map[string]struct{}, len(rule.RelayDomains)),
			nets:  make([]netip.Prefix, 0, len(rule.AuthNets)),
		}
		for _, domain := range rule.LocalDomains {
			compiled.local[domain] = struct{}{}
		}
		for _, domain := range rule.RelayDomains {
			compiled.relay[domain] = struct{}{}
		}
		for _, raw := range rule.AuthNets {
			prefix, err := netip.ParsePrefix(raw)
			if err == nil {
				compiled.nets = append(compiled.nets, prefix.Masked())
			}
		}
		policy.compiled = append(policy.compiled, compiled)
	}
	return policy
}

func attributeClient(client ClientInfo) (Principal, error) {
	user := strings.ToLower(strings.TrimSpace(client.AuthUser))
	if !client.AuthOK || user == "" {
		return Principal{}, ErrNotAuthenticated
	}
	return Principal{
		Key:  user,
		User: user,
		Net:  sourceNet(client.Addr),
	}, nil
}

func sourceNet(raw string) string {
	addr, err := parseSourceAddr(raw)
	if err != nil {
		return ""
	}
	bits := 24
	if addr.Is6() {
		bits = 64
	}
	return netip.PrefixFrom(addr, bits).Masked().String()
}

func parseSourceAddr(raw string) (netip.Addr, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return netip.Addr{}, errInvalidAddress
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		return addr.Unmap(), nil
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap(), nil
		}
	}
	return netip.Addr{}, errInvalidAddress
}

func prefixContainsAny(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func deferralRuleFor(policy *tenantPolicy, senderDomain string) *compiledRule {
	for i := range policy.compiled {
		if _, ok := policy.compiled[i].local[senderDomain]; ok {
			return &policy.compiled[i]
		}
	}
	if len(policy.compiled) == 0 {
		return nil
	}
	return &policy.compiled[0]
}

func deferKey(tenant, id string) string {
	return tenant + "\x00" + id
}

func cloneEnvelope(env Envelope) Envelope {
	cloned := env
	cloned.Rcpt = append([]string(nil), env.Rcpt...)
	return cloned
}

func cloneRule(rule Rule) Rule {
	return Rule{
		ID:             rule.ID,
		LocalDomains:   append([]string(nil), rule.LocalDomains...),
		RelayDomains:   append([]string(nil), rule.RelayDomains...),
		AuthNets:       append([]string(nil), rule.AuthNets...),
		AllowAnonymous: rule.AllowAnonymous,
		QuotaBytes:     rule.QuotaBytes,
		MaxDeferrals:   rule.MaxDeferrals,
		MaxDeferWindow: rule.MaxDeferWindow,
	}
}

func cloneRules(rules []Rule) []Rule {
	cloned := make([]Rule, 0, len(rules))
	for _, rule := range rules {
		cloned = append(cloned, cloneRule(rule))
	}
	return cloned
}

func copyTrace(trace Trace) Trace {
	trace.Steps = append([]string(nil), trace.Steps...)
	return trace
}

func sameEnvelope(a, b Envelope) bool {
	if strings.TrimSpace(a.ID) != strings.TrimSpace(b.ID) || strings.TrimSpace(a.Tenant) != strings.TrimSpace(b.Tenant) || a.Size != b.Size {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(a.From), strings.TrimSpace(b.From)) || len(a.Rcpt) != len(b.Rcpt) {
		return false
	}
	for i := range a.Rcpt {
		if !strings.EqualFold(strings.TrimSpace(a.Rcpt[i]), strings.TrimSpace(b.Rcpt[i])) {
			return false
		}
	}
	return true
}
