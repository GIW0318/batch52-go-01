package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidQuota  = errors.New("invalid quota")
	ErrQuotaExists   = errors.New("quota already defined")
	ErrQuotaNotFound = errors.New("quota not found")

	ErrInvalidScope  = errors.New("invalid scope")
	ErrScopeNotFound = errors.New("scope not found")

	ErrInvalidRequest = errors.New("invalid admission request")
	ErrExceeded       = errors.New("quota hard limit exceeded")

	ErrTicketNotFound = errors.New("ticket not found")
	ErrTicketUsed     = errors.New("ticket already closed")
	ErrTicketLimit    = errors.New("per-owner open ticket limit exceeded")
	ErrOwnerNotFound  = errors.New("owner has no committed usage")

	ErrInvalidUsage = errors.New("observed usage must not be negative")
	ErrBadSnapshot  = errors.New("malformed snapshot payload")
)

const (
	ReasonExceeded = "exceeded"

	maxResourcesPerQuota = 1024
	maxScopes            = 1024
	snapshotVersion      = 1
	ticketPrefix         = "ticket-"
)

// Quota is one resource quota definition.
type Quota struct {
	Name     string
	Scope    string
	Requests map[string]int64
	Limits   map[string]int64
}

// Request is one workload admission request.
type Request struct {
	Owner         string
	Namespace     string
	PriorityClass string
	Quota         string
	Requests      map[string]int64
	Limits        map[string]int64
}

// Decision is the outcome of one admission.
type Decision struct {
	Allowed bool
	Reason  string
	Ticket  string
	Owner   string
	Quota   string
}

// Usage is the accumulated consumption of one quota.
type Usage struct {
	Quota    string
	Requests map[string]int64
	Limits   map[string]int64
	Tickets  int
}

// Scope narrows which requests a quota accounts for.
type Scope struct {
	Name          string
	Namespace     string
	PriorityClass string
}

// Stats summarises the admission ledger.
type Stats struct {
	Quotas      int
	OpenTickets int
	Committed   int
	Owners      int
}

// LedgerConfig carries the per-owner ticket limit.
type LedgerConfig struct {
	MaxTicketsPerOwner int
}

type ticketStatus string

const (
	ticketReserved  ticketStatus = "reserved"
	ticketCommitted ticketStatus = "committed"
	ticketCancelled ticketStatus = "cancelled"
	ticketReleased  ticketStatus = "released"
)

type quotaRecord struct {
	definition Quota
	requests   map[string]int64
	limits     map[string]int64
}

type ticketRecord struct {
	id        string
	owner     string
	quota     string
	requests  map[string]int64
	limits    map[string]int64
	accounted bool
	status    ticketStatus
}

type QuotaAdmissionLedger struct {
	mu         sync.Mutex
	cfg        LedgerConfig
	quotas     map[string]*quotaRecord
	scopes     map[string]Scope
	tickets    map[string]*ticketRecord
	nextTicket uint64
}

func NewQuotaAdmissionLedger(cfg LedgerConfig) *QuotaAdmissionLedger {
	return &QuotaAdmissionLedger{
		cfg:     cfg,
		quotas:  make(map[string]*quotaRecord),
		scopes:  make(map[string]Scope),
		tickets: make(map[string]*ticketRecord),
	}
}

func (l *QuotaAdmissionLedger) DefineQuota(q Quota) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if err := validateQuotaDefinition(q); err != nil {
		return err
	}
	if _, exists := l.quotas[q.Name]; exists {
		return ErrQuotaExists
	}
	if resourceEntryCount(q) > maxResourcesPerQuota {
		return ErrInvalidQuota
	}
	if q.Scope != "" {
		if _, exists := l.scopes[q.Scope]; !exists {
			return ErrScopeNotFound
		}
	}

	l.quotas[q.Name] = &quotaRecord{
		definition: cloneQuota(q),
		requests:   make(map[string]int64),
		limits:     make(map[string]int64),
	}
	return nil
}

func (l *QuotaAdmissionLedger) Admit(req Request) (Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if strings.TrimSpace(req.Owner) == "" {
		return Decision{}, ErrInvalidRequest
	}
	quota, exists := l.quotas[req.Quota]
	if !exists {
		return Decision{}, ErrQuotaNotFound
	}

	requests, ok := validAdmissionAmounts(req.Requests)
	if !ok {
		return Decision{}, ErrInvalidRequest
	}
	limits, ok := validAdmissionAmounts(req.Limits)
	if !ok {
		return Decision{}, ErrInvalidRequest
	}

	accounted := true
	if quota.definition.Scope != "" {
		scope, exists := l.scopes[quota.definition.Scope]
		if !exists {
			return Decision{}, ErrScopeNotFound
		}
		if !scopeMatches(scope, req) {
			accounted = false
			requests = make(map[string]int64)
			limits = make(map[string]int64)
		}
	}

	if accounted && (exceedsCap(quota.definition.Requests, quota.requests, requests) ||
		exceedsCap(quota.definition.Limits, quota.limits, limits)) {
		return Decision{
			Allowed: false,
			Reason:  ReasonExceeded,
		}, ErrExceeded
	}

	if l.cfg.MaxTicketsPerOwner > 0 && l.openTicketsForOwnerLocked(req.Owner) >= l.cfg.MaxTicketsPerOwner {
		return Decision{}, ErrTicketLimit
	}

	ticket := &ticketRecord{
		id:        l.nextTicketIDLocked(),
		owner:     req.Owner,
		quota:     req.Quota,
		requests:  requests,
		limits:    limits,
		accounted: accounted,
		status:    ticketReserved,
	}
	l.tickets[ticket.id] = ticket
	if accounted {
		addAmounts(quota.requests, requests)
		addAmounts(quota.limits, limits)
	}

	return Decision{
		Allowed: true,
		Ticket:  ticket.id,
		Owner:   req.Owner,
		Quota:   req.Quota,
	}, nil
}

func (l *QuotaAdmissionLedger) Commit(ticket string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	t, exists := l.tickets[ticket]
	if !exists {
		return ErrTicketNotFound
	}
	if t.status != ticketReserved {
		return ErrTicketUsed
	}
	t.status = ticketCommitted
	return nil
}

func (l *QuotaAdmissionLedger) Cancel(ticket string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	t, exists := l.tickets[ticket]
	if !exists {
		return ErrTicketNotFound
	}
	if t.status != ticketReserved {
		return ErrTicketUsed
	}
	if t.accounted && t.requests != nil && t.limits != nil {
		if quota, exists := l.quotas[t.quota]; exists {
			subtractAmounts(quota.requests, t.requests)
			subtractAmounts(quota.limits, t.limits)
		}
	}
	t.status = ticketCancelled
	return nil
}

func (l *QuotaAdmissionLedger) Release(owner string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	released := false
	for _, t := range l.tickets {
		if t.owner != owner || t.status != ticketCommitted || !t.accounted {
			continue
		}
		released = true
		if t.requests != nil && t.limits != nil {
			if quota, exists := l.quotas[t.quota]; exists {
				subtractAmounts(quota.requests, t.requests)
				subtractAmounts(quota.limits, t.limits)
			}
		}
		t.status = ticketReleased
	}
	if !released {
		return ErrOwnerNotFound
	}
	return nil
}

func (l *QuotaAdmissionLedger) Usage(quota string) (Usage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	q, exists := l.quotas[quota]
	if !exists {
		return Usage{}, ErrQuotaNotFound
	}
	usage := Usage{
		Quota:    q.definition.Name,
		Requests: cloneAmounts(q.requests),
		Limits:   cloneAmounts(q.limits),
	}
	for _, t := range l.tickets {
		if t.quota == quota && t.status == ticketReserved && t.accounted {
			usage.Tickets++
		}
	}
	return usage, nil
}

func (l *QuotaAdmissionLedger) Reconcile(observed map[string]int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for resource, amount := range observed {
		if amount < 0 {
			return ErrInvalidUsage
		}
		if strings.TrimSpace(resource) == "" {
			return ErrInvalidUsage
		}
	}
	if len(observed) == 0 {
		return nil
	}

	for name, q := range l.quotas {
		for resource, amount := range observed {
			if l.quotaTracksResourceLocked(name, q, resource) || len(l.quotas) == 1 {
				q.requests[resource] = amount
			}
		}
	}
	return nil
}

func (l *QuotaAdmissionLedger) SetScope(scope Scope) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if strings.TrimSpace(scope.Name) == "" {
		return ErrInvalidScope
	}
	if strings.TrimSpace(scope.Namespace) == "" && strings.TrimSpace(scope.PriorityClass) == "" {
		return ErrInvalidScope
	}
	if _, exists := l.scopes[scope.Name]; !exists && len(l.scopes) >= maxScopes {
		return ErrInvalidScope
	}
	l.scopes[scope.Name] = scope
	return nil
}

func (l *QuotaAdmissionLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()

	stats := Stats{Quotas: len(l.quotas)}
	owners := make(map[string]struct{})
	for _, t := range l.tickets {
		if !t.accounted {
			continue
		}
		switch t.status {
		case ticketReserved:
			stats.OpenTickets++
		case ticketCommitted:
			stats.Committed++
			owners[t.owner] = struct{}{}
		}
	}
	stats.Owners = len(owners)
	return stats
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotLedger struct {
	Cfg        LedgerConfig     `json:"cfg"`
	NextTicket uint64           `json:"next_ticket"`
	Scopes     []Scope          `json:"scopes"`
	Quotas     []snapshotQuota  `json:"quotas"`
	Tickets    []snapshotTicket `json:"tickets"`
}

type snapshotQuota struct {
	Name      string           `json:"name"`
	Scope     string           `json:"scope,omitempty"`
	Requests  map[string]int64 `json:"requests,omitempty"`
	Limits    map[string]int64 `json:"limits,omitempty"`
	UsageReqs map[string]int64 `json:"usage_requests,omitempty"`
	UsageLims map[string]int64 `json:"usage_limits,omitempty"`
}

type snapshotTicket struct {
	ID        string           `json:"id"`
	Owner     string           `json:"owner"`
	Quota     string           `json:"quota"`
	Requests  map[string]int64 `json:"requests,omitempty"`
	Limits    map[string]int64 `json:"limits,omitempty"`
	Accounted bool             `json:"accounted"`
	Status    ticketStatus     `json:"status"`
}

func (l *QuotaAdmissionLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	state := snapshotLedger{
		Cfg:        l.cfg,
		NextTicket: l.nextTicket,
		Scopes:     make([]Scope, 0, len(l.scopes)),
		Quotas:     make([]snapshotQuota, 0, len(l.quotas)),
		Tickets:    make([]snapshotTicket, 0, len(l.tickets)),
	}
	for _, scope := range l.scopes {
		state.Scopes = append(state.Scopes, scope)
	}
	for _, q := range l.quotas {
		state.Quotas = append(state.Quotas, snapshotQuota{
			Name:      q.definition.Name,
			Scope:     q.definition.Scope,
			Requests:  cloneAmounts(q.definition.Requests),
			Limits:    cloneAmounts(q.definition.Limits),
			UsageReqs: cloneAmounts(q.requests),
			UsageLims: cloneAmounts(q.limits),
		})
	}
	for _, t := range l.tickets {
		state.Tickets = append(state.Tickets, snapshotTicket{
			ID:        t.id,
			Owner:     t.owner,
			Quota:     t.quota,
			Requests:  cloneAmounts(t.requests),
			Limits:    cloneAmounts(t.limits),
			Accounted: t.accounted,
			Status:    t.status,
		})
	}
	sort.Slice(state.Scopes, func(i, j int) bool { return state.Scopes[i].Name < state.Scopes[j].Name })
	sort.Slice(state.Quotas, func(i, j int) bool { return state.Quotas[i].Name < state.Quotas[j].Name })
	sort.Slice(state.Tickets, func(i, j int) bool { return state.Tickets[i].ID < state.Tickets[j].ID })

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (l *QuotaAdmissionLedger) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotLedger
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	l.cfg = restored.cfg
	l.quotas = restored.quotas
	l.scopes = restored.scopes
	l.tickets = restored.tickets
	l.nextTicket = restored.nextTicket
	l.mu.Unlock()
	return nil
}

type restoredState struct {
	cfg        LedgerConfig
	quotas     map[string]*quotaRecord
	scopes     map[string]Scope
	tickets    map[string]*ticketRecord
	nextTicket uint64
}

func buildRestoredState(state snapshotLedger) (*restoredState, error) {
	scopes := make(map[string]Scope, len(state.Scopes))
	for _, scope := range state.Scopes {
		if strings.TrimSpace(scope.Name) == "" {
			return nil, ErrBadSnapshot
		}
		if strings.TrimSpace(scope.Namespace) == "" && strings.TrimSpace(scope.PriorityClass) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := scopes[scope.Name]; exists {
			return nil, ErrBadSnapshot
		}
		if len(scopes) >= maxScopes {
			return nil, ErrBadSnapshot
		}
		scopes[scope.Name] = scope
	}

	quotas := make(map[string]*quotaRecord, len(state.Quotas))
	for _, sq := range state.Quotas {
		q := Quota{
			Name:     sq.Name,
			Scope:    sq.Scope,
			Requests: cloneAmounts(sq.Requests),
			Limits:   cloneAmounts(sq.Limits),
		}
		if validateQuotaDefinition(q) != nil {
			return nil, ErrBadSnapshot
		}
		if _, exists := quotas[q.Name]; exists {
			return nil, ErrBadSnapshot
		}
		if resourceEntryCount(q) > maxResourcesPerQuota {
			return nil, ErrBadSnapshot
		}
		if q.Scope != "" {
			if _, exists := scopes[q.Scope]; !exists {
				return nil, ErrBadSnapshot
			}
		}
		usageRequests := cloneAmounts(sq.UsageReqs)
		usageLimits := cloneAmounts(sq.UsageLims)
		if !validUsageAmounts(usageRequests) || !validUsageAmounts(usageLimits) {
			return nil, ErrBadSnapshot
		}
		quotas[q.Name] = &quotaRecord{
			definition: q,
			requests:   usageRequests,
			limits:     usageLimits,
		}
	}

	tickets := make(map[string]*ticketRecord, len(state.Tickets))
	var maxTicket uint64
	for _, st := range state.Tickets {
		if st.ID == "" || st.Owner == "" || st.Quota == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := tickets[st.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := quotas[st.Quota]; !exists {
			return nil, ErrBadSnapshot
		}
		switch st.Status {
		case ticketReserved, ticketCommitted, ticketCancelled, ticketReleased:
		default:
			return nil, ErrBadSnapshot
		}
		requests := cloneAmounts(st.Requests)
		limits := cloneAmounts(st.Limits)
		if !validUsageAmounts(requests) || !validUsageAmounts(limits) {
			return nil, ErrBadSnapshot
		}
		if !st.Accounted && (len(requests) != 0 || len(limits) != 0) {
			return nil, ErrBadSnapshot
		}
		tickets[st.ID] = &ticketRecord{
			id:        st.ID,
			owner:     st.Owner,
			quota:     st.Quota,
			requests:  requests,
			limits:    limits,
			accounted: st.Accounted,
			status:    st.Status,
		}
		if strings.HasPrefix(st.ID, ticketPrefix) {
			if n, err := strconv.ParseUint(strings.TrimPrefix(st.ID, ticketPrefix), 10, 64); err == nil && n > maxTicket {
				maxTicket = n
			}
		}
	}

	nextTicket := state.NextTicket
	if maxTicket > nextTicket {
		nextTicket = maxTicket
	}
	return &restoredState{
		cfg:        state.Cfg,
		quotas:     quotas,
		scopes:     scopes,
		tickets:    tickets,
		nextTicket: nextTicket,
	}, nil
}

func validateQuotaDefinition(q Quota) error {
	if strings.TrimSpace(q.Name) == "" {
		return ErrInvalidQuota
	}
	if len(q.Requests) == 0 && len(q.Limits) == 0 {
		return ErrInvalidQuota
	}
	for resource, amount := range q.Requests {
		if strings.TrimSpace(resource) == "" || amount <= 0 {
			return ErrInvalidQuota
		}
	}
	for resource, amount := range q.Limits {
		if strings.TrimSpace(resource) == "" || amount <= 0 {
			return ErrInvalidQuota
		}
	}
	return nil
}

func resourceEntryCount(q Quota) int {
	resources := make(map[string]struct{}, len(q.Requests)+len(q.Limits))
	for resource := range q.Requests {
		resources[resource] = struct{}{}
	}
	for resource := range q.Limits {
		resources[resource] = struct{}{}
	}
	return len(resources)
}

func validAdmissionAmounts(amounts map[string]int64) (map[string]int64, bool) {
	out := make(map[string]int64, len(amounts))
	for resource, amount := range amounts {
		if strings.TrimSpace(resource) == "" || amount < 0 {
			return nil, false
		}
		if amount > 0 {
			out[resource] = amount
		}
	}
	return out, true
}

func validUsageAmounts(amounts map[string]int64) bool {
	for resource, amount := range amounts {
		if strings.TrimSpace(resource) == "" || amount < 0 {
			return false
		}
	}
	return true
}

func cloneQuota(q Quota) Quota {
	return Quota{
		Name:     q.Name,
		Scope:    q.Scope,
		Requests: cloneAmounts(q.Requests),
		Limits:   cloneAmounts(q.Limits),
	}
}

func cloneAmounts(amounts map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(amounts))
	for resource, amount := range amounts {
		out[resource] = amount
	}
	return out
}

func scopeMatches(scope Scope, req Request) bool {
	if strings.TrimSpace(scope.Namespace) != "" && scope.Namespace != req.Namespace {
		return false
	}
	if strings.TrimSpace(scope.PriorityClass) != "" && scope.PriorityClass != req.PriorityClass {
		return false
	}
	return true
}

func exceedsCap(caps, current, additions map[string]int64) bool {
	for resource, limit := range caps {
		used := current[resource]
		if used > limit {
			return true
		}
		amount := additions[resource]
		if amount > limit-used {
			return true
		}
	}
	return false
}

func addAmounts(dst, additions map[string]int64) {
	for resource, amount := range additions {
		if amount <= 0 {
			continue
		}
		if dst[resource] > math.MaxInt64-amount {
			dst[resource] = math.MaxInt64
			continue
		}
		dst[resource] += amount
	}
}

func subtractAmounts(dst, removals map[string]int64) {
	for resource, amount := range removals {
		if amount <= 0 {
			continue
		}
		if dst[resource] <= amount {
			delete(dst, resource)
			continue
		}
		dst[resource] -= amount
	}
}

func (l *QuotaAdmissionLedger) openTicketsForOwnerLocked(owner string) int {
	count := 0
	for _, t := range l.tickets {
		if t.owner == owner && t.status == ticketReserved {
			count++
		}
	}
	return count
}

func (l *QuotaAdmissionLedger) nextTicketIDLocked() string {
	for {
		l.nextTicket++
		id := ticketPrefix + strconv.FormatUint(l.nextTicket, 10)
		if _, exists := l.tickets[id]; !exists {
			return id
		}
	}
}

func (l *QuotaAdmissionLedger) quotaTracksResourceLocked(name string, q *quotaRecord, resource string) bool {
	if _, exists := q.definition.Requests[resource]; exists {
		return true
	}
	if _, exists := q.definition.Limits[resource]; exists {
		return true
	}
	if _, exists := q.requests[resource]; exists {
		return true
	}
	if _, exists := q.limits[resource]; exists {
		return true
	}
	for _, t := range l.tickets {
		if t.quota != name {
			continue
		}
		if _, exists := t.requests[resource]; exists {
			return true
		}
		if _, exists := t.limits[resource]; exists {
			return true
		}
	}
	return false
}
