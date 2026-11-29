package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant  = errors.New("invalid tenant")
	ErrInvalidMode    = errors.New("invalid intercept mode")
	ErrInvalidPolicy  = errors.New("invalid intercept policy")
	ErrNoPolicy       = errors.New("tenant intercept policy missing")
	ErrInvalidConn    = errors.New("invalid connection info")
	ErrInvalidPinMode = errors.New("invalid pin mode")
	ErrPinNotFound    = errors.New("pin not found")
	ErrInvalidTTL     = errors.New("invalid bypass ttl")
	ErrTicketNotFound = errors.New("bypass ticket not found")
	ErrTicketExpired  = errors.New("bypass ticket expired")
	ErrTicketMismatch = errors.New("bypass ticket does not match connection")
	ErrTicketRedeemed = errors.New("bypass ticket already redeemed")
	ErrTicketQuota    = errors.New("bypass ticket quota exceeded")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Verdict actions.
const (
	ActionInspect = "inspect"
	ActionBypass  = "bypass"
	ActionDeny    = "deny"
)

// Verdict reasons.
const (
	ReasonPolicyInspect   = "policy_inspect"
	ReasonPolicyBypass    = "policy_bypass"
	ReasonPolicyDeny      = "policy_deny"
	ReasonCategoryDeny    = "category_deny"
	ReasonCategoryInspect = "category_inspect"
	ReasonPinned          = "pinned_exception"
	ReasonTicket          = "bypass_ticket"
)

// ConnInfo describes one outbound TLS connection.
type ConnInfo struct {
	ConnID   string
	ClientID string
	Host     string
	SNI      string
	Port     int
	Ticket   string
	Tenant   string
}

// InterceptPolicy is the per-tenant inspection policy.
type InterceptPolicy struct {
	Mode             string
	ForceInspect     bool
	Categories       map[string]string
	MaxBypassTickets int
}

// Verdict is the decision for one connection.
type Verdict struct {
	Action   string
	Reason   string
	Version  int
	Ticket   string
	ClientID string
	Host     string
}

// Trace explains how a verdict would be reached.
type Trace struct {
	Steps   []string
	Action  string
	Reason  string
	Version int
}

// Ticket is a one time bypass grant bound to a requester and a host.
type Ticket struct {
	ID        string
	Tenant    string
	Host      string
	Requester string
	ClientID  string
	ExpiresAt time.Time
	Redeemed  bool
}

// Version is the published policy version of one tenant.
type Version struct {
	Tenant      string
	Number      int
	PublishedAt time.Time
}

// Counters accumulates the verdict counters of one tenant.
type Counters struct {
	Decided            int
	Inspected          int
	Bypassed           int
	Denied             int
	Exceptions         int
	InFlightOldVersion int
	TicketsIssued      int
}

type publishedPolicy struct {
	Policy      InterceptPolicy
	Version     int
	PublishedAt time.Time
}

type cacheKey struct {
	ConnID   string
	ClientID string
	Host     string
	SNI      string
	Port     int
}

type pinKey struct {
	ClientID string
	Host     string
}

type tenantState struct {
	Active      *publishedPolicy
	Staged      *InterceptPolicy
	Pending     bool
	Version     int
	PublishedAt time.Time
	Cache       map[cacheKey]Verdict
	Counters    Counters
}

// TlsInterceptArbiter decides inspect, bypass or deny for outbound TLS flows.
type TlsInterceptArbiter struct {
	mu        sync.Mutex
	now       time.Time
	tenants   map[string]*tenantState
	pins      map[pinKey]struct{}
	tickets   map[string]*Ticket
	ticketSeq uint64
}

// NewTlsInterceptArbiter returns an arbiter with no tenant policy loaded.
func NewTlsInterceptArbiter() *TlsInterceptArbiter {
	return &TlsInterceptArbiter{
		tenants: make(map[string]*tenantState),
		pins:    make(map[pinKey]struct{}),
		tickets: make(map[string]*Ticket),
	}
}

// SetNow fixes the clock used for ticket expiry.
func (a *TlsInterceptArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

// SetPolicy installs or replaces the intercept policy of one tenant.
func (a *TlsInterceptArbiter) SetPolicy(tenant string, p InterceptPolicy) error {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return ErrInvalidTenant
	}
	prepared, err := preparePolicy(p)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.tenantLocked(tenant)
	if st.Active != nil {
		st.Pending = true
	}
	st.Staged = &prepared
	return nil
}

// Decide returns the verdict for one connection of one tenant.
func (a *TlsInterceptArbiter) Decide(conn ConnInfo, tenant string) (Verdict, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return Verdict{}, ErrInvalidTenant
	}
	if normalizeHost(conn.Host) == "" {
		return Verdict{}, ErrInvalidConn
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	st := a.tenants[tenant]
	if st == nil || st.Active == nil {
		return Verdict{}, ErrNoPolicy
	}

	var (
		verdict Verdict
		err     error
	)
	if strings.TrimSpace(conn.Ticket) == "" {
		key := cacheKey{
			ConnID:   conn.ConnID,
			ClientID: conn.ClientID,
			Host:     normalizeHost(conn.Host),
			SNI:      normalizeHost(conn.SNI),
			Port:     conn.Port,
		}
		if cached, ok := st.Cache[key]; ok {
			verdict = cached
		} else {
			verdict, _, err = a.evaluateLocked(tenant, st, conn, true)
			if err == nil {
				st.Cache[key] = verdict
			}
		}
	} else {
		verdict, _, err = a.evaluateLocked(tenant, st, conn, true)
	}

	if verdict.Action != "" {
		a.recordLocked(st, verdict)
	}
	return verdict, err
}

// Explain replays the evaluation order without changing counters.
func (a *TlsInterceptArbiter) Explain(conn ConnInfo) (Trace, error) {
	tenant := strings.TrimSpace(conn.Tenant)
	if tenant == "" {
		return Trace{}, ErrInvalidTenant
	}
	if normalizeHost(conn.Host) == "" {
		return Trace{}, ErrInvalidConn
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	st := a.tenants[tenant]
	if st == nil || st.Active == nil {
		return Trace{}, ErrNoPolicy
	}
	_, trace, err := a.evaluateLocked(tenant, st, conn, false)
	return trace, err
}

// Pin registers a per-client bypass exception for one host.
func (a *TlsInterceptArbiter) Pin(clientID string, host string, mode string) error {
	clientID = strings.TrimSpace(clientID)
	host = normalizeHost(host)
	if clientID == "" || host == "" {
		return ErrInvalidConn
	}
	if mode != ActionBypass {
		return ErrInvalidPinMode
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pins[pinKey{ClientID: clientID, Host: host}] = struct{}{}
	a.clearAllCachesLocked()
	return nil
}

// Unpin removes a per-client bypass exception.
func (a *TlsInterceptArbiter) Unpin(clientID string, host string) error {
	key := pinKey{ClientID: strings.TrimSpace(clientID), Host: normalizeHost(host)}

	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.pins[key]; !ok {
		return ErrPinNotFound
	}
	delete(a.pins, key)
	a.clearAllCachesLocked()
	return nil
}

// GrantBypass issues a one time bypass ticket for one tenant host pair.
func (a *TlsInterceptArbiter) GrantBypass(tenant string, host string, requester string, ttl time.Duration) (Ticket, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return Ticket{}, ErrInvalidTenant
	}
	host = normalizeHost(host)
	if host == "" {
		return Ticket{}, ErrInvalidConn
	}
	requester = strings.TrimSpace(requester)
	if requester == "" {
		return Ticket{}, ErrInvalidConn
	}
	if ttl <= 0 {
		return Ticket{}, ErrInvalidTTL
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	st := a.tenants[tenant]
	if st == nil || st.Active == nil {
		return Ticket{}, ErrNoPolicy
	}

	now := a.nowLocked()
	active := 0
	for _, ticket := range a.tickets {
		if ticket.Tenant == tenant && !ticket.Redeemed && now.Before(ticket.ExpiresAt) {
			active++
		}
	}
	if active >= st.Active.Policy.MaxBypassTickets {
		return Ticket{}, ErrTicketQuota
	}

	ticket := Ticket{
		ID:        a.newTicketIDLocked(),
		Tenant:    tenant,
		Host:      host,
		Requester: requester,
		ClientID:  requester,
		ExpiresAt: now.Add(ttl),
	}
	a.tickets[ticket.ID] = &ticket
	st.Counters.TicketsIssued++
	return ticket, nil
}

// RedeemBypass consumes a bypass ticket for one connection.
func (a *TlsInterceptArbiter) RedeemBypass(ticket string, conn ConnInfo) (Verdict, error) {
	ticket = strings.TrimSpace(ticket)

	a.mu.Lock()
	defer a.mu.Unlock()

	stored, ok := a.tickets[ticket]
	if !ok {
		return Verdict{}, ErrTicketNotFound
	}
	st := a.tenants[stored.Tenant]
	if st == nil || st.Active == nil {
		return Verdict{}, ErrNoPolicy
	}

	conn.Ticket = ticket
	if strings.TrimSpace(conn.Tenant) == "" {
		conn.Tenant = stored.Tenant
	}
	verdict, _, err := a.evaluateLocked(stored.Tenant, st, conn, true)
	if verdict.Action != "" {
		a.recordLocked(st, verdict)
	}
	return verdict, err
}

// Publish advances the policy version of one tenant and drops cached verdicts.
func (a *TlsInterceptArbiter) Publish(tenant string) (Version, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return Version{}, ErrInvalidTenant
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	st := a.tenants[tenant]
	if st == nil {
		return Version{}, ErrNoPolicy
	}
	if st.Staged == nil && st.Active == nil {
		return Version{}, ErrNoPolicy
	}
	if st.Staged == nil {
		p := clonePolicy(st.Active.Policy)
		st.Staged = &p
	}

	now := a.nowLocked()
	st.Version++
	st.PublishedAt = now
	st.Active = &publishedPolicy{
		Policy:      clonePolicy(*st.Staged),
		Version:     st.Version,
		PublishedAt: now,
	}
	st.Pending = false
	st.Cache = make(map[cacheKey]Verdict)

	return Version{Tenant: tenant, Number: st.Version, PublishedAt: now}, nil
}

// Stats returns the counters of one tenant.
func (a *TlsInterceptArbiter) Stats(tenant string) (Counters, error) {
	tenant = strings.TrimSpace(tenant)

	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.tenants[tenant]
	if st == nil {
		return Counters{}, nil
	}
	return st.Counters, nil
}

type snapshotData struct {
	Format  string           `json:"format"`
	Schema  int              `json:"schema"`
	Pins    []snapshotPin    `json:"pins"`
	Tenants []snapshotTenant `json:"tenants"`
	Tickets []Ticket         `json:"tickets"`
}

type snapshotPin struct {
	ClientID string `json:"client_id"`
	Host     string `json:"host"`
}

type snapshotTenant struct {
	Tenant      string           `json:"tenant"`
	Active      *InterceptPolicy `json:"active,omitempty"`
	Staged      *InterceptPolicy `json:"staged,omitempty"`
	Pending     bool             `json:"pending,omitempty"`
	Version     int              `json:"version"`
	PublishedAt time.Time        `json:"published_at"`
	Counters    Counters         `json:"counters"`
}

const snapshotFormat = "tls-intercept-arbiter"

// Snapshot serialises policies, pins, tickets and counters.
func (a *TlsInterceptArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotData{
		Format:  snapshotFormat,
		Schema:  1,
		Pins:    make([]snapshotPin, 0, len(a.pins)),
		Tickets: make([]Ticket, 0, len(a.tickets)),
	}
	for key := range a.pins {
		payload.Pins = append(payload.Pins, snapshotPin{ClientID: key.ClientID, Host: key.Host})
	}
	sort.Slice(payload.Pins, func(i, j int) bool {
		if payload.Pins[i].ClientID == payload.Pins[j].ClientID {
			return payload.Pins[i].Host < payload.Pins[j].Host
		}
		return payload.Pins[i].ClientID < payload.Pins[j].ClientID
	})

	for tenant, st := range a.tenants {
		item := snapshotTenant{
			Tenant:      tenant,
			Pending:     st.Pending,
			Version:     st.Version,
			PublishedAt: st.PublishedAt,
			Counters:    st.Counters,
		}
		if st.Active != nil {
			p := clonePolicy(st.Active.Policy)
			item.Active = &p
		}
		if st.Staged != nil {
			p := clonePolicy(*st.Staged)
			item.Staged = &p
		}
		payload.Tenants = append(payload.Tenants, item)
	}
	sort.Slice(payload.Tenants, func(i, j int) bool {
		return payload.Tenants[i].Tenant < payload.Tenants[j].Tenant
	})

	for _, ticket := range a.tickets {
		payload.Tickets = append(payload.Tickets, *ticket)
	}
	sort.Slice(payload.Tickets, func(i, j int) bool {
		return payload.Tickets[i].ID < payload.Tickets[j].ID
	})

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore reloads policies, pins, tickets and counters.
func (a *TlsInterceptArbiter) Restore(data []byte) error {
	var payload snapshotData
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Format != snapshotFormat || payload.Schema != 1 {
		return ErrBadSnapshot
	}

	newTenants := make(map[string]*tenantState, len(payload.Tenants))
	for _, item := range payload.Tenants {
		tenant := strings.TrimSpace(item.Tenant)
		if tenant == "" || item.Tenant != tenant {
			return ErrBadSnapshot
		}
		if _, exists := newTenants[tenant]; exists {
			return ErrBadSnapshot
		}
		if item.Version < 0 || countersInvalid(item.Counters) {
			return ErrBadSnapshot
		}

		st := &tenantState{
			Pending:     item.Pending,
			Version:     item.Version,
			PublishedAt: item.PublishedAt,
			Cache:       make(map[cacheKey]Verdict),
			Counters:    item.Counters,
		}
		if item.Active != nil {
			p, err := preparePolicy(*item.Active)
			if err != nil || item.Version == 0 || item.PublishedAt.IsZero() {
				return ErrBadSnapshot
			}
			st.Active = &publishedPolicy{Policy: p, Version: item.Version, PublishedAt: item.PublishedAt}
		} else if item.Version != 0 || !item.PublishedAt.IsZero() {
			return ErrBadSnapshot
		}
		if item.Staged != nil {
			p, err := preparePolicy(*item.Staged)
			if err != nil {
				return ErrBadSnapshot
			}
			st.Staged = &p
		}
		if st.Active == nil && st.Staged == nil {
			return ErrBadSnapshot
		}
		if st.Pending && (st.Active == nil || st.Staged == nil) {
			return ErrBadSnapshot
		}
		newTenants[tenant] = st
	}

	newPins := make(map[pinKey]struct{}, len(payload.Pins))
	for _, pin := range payload.Pins {
		clientID := strings.TrimSpace(pin.ClientID)
		host := normalizeHost(pin.Host)
		if clientID == "" || host == "" {
			return ErrBadSnapshot
		}
		key := pinKey{ClientID: clientID, Host: host}
		if _, exists := newPins[key]; exists {
			return ErrBadSnapshot
		}
		newPins[key] = struct{}{}
	}

	newTickets := make(map[string]*Ticket, len(payload.Tickets))
	for _, item := range payload.Tickets {
		id := strings.TrimSpace(item.ID)
		tenant := strings.TrimSpace(item.Tenant)
		host := normalizeHost(item.Host)
		requester := strings.TrimSpace(item.Requester)
		clientID := strings.TrimSpace(item.ClientID)
		if id == "" || tenant == "" || host == "" || requester == "" || clientID == "" || item.ExpiresAt.IsZero() {
			return ErrBadSnapshot
		}
		if _, exists := newTickets[id]; exists {
			return ErrBadSnapshot
		}
		st := newTenants[tenant]
		if st == nil || st.Active == nil {
			return ErrBadSnapshot
		}
		item.ID = id
		item.Tenant = tenant
		item.Host = host
		item.Requester = requester
		item.ClientID = clientID
		newTickets[id] = &item
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.tenants = newTenants
	a.pins = newPins
	a.tickets = newTickets
	a.ticketSeq = 0
	return nil
}

func (a *TlsInterceptArbiter) tenantLocked(tenant string) *tenantState {
	st := a.tenants[tenant]
	if st == nil {
		st = &tenantState{Cache: make(map[cacheKey]Verdict)}
		a.tenants[tenant] = st
	}
	if st.Cache == nil {
		st.Cache = make(map[cacheKey]Verdict)
	}
	return st
}

func (a *TlsInterceptArbiter) nowLocked() time.Time {
	if a.now.IsZero() {
		return time.Now()
	}
	return a.now
}

func (a *TlsInterceptArbiter) evaluateLocked(tenant string, st *tenantState, conn ConnInfo, consumeTicket bool) (Verdict, Trace, error) {
	host := normalizeHost(conn.Host)
	verdict := Verdict{
		Version:  st.Active.Version,
		ClientID: conn.ClientID,
		Host:     conn.Host,
	}
	trace := Trace{Version: st.Active.Version}
	steps := make([]string, 0, 5)

	action := st.Active.Policy.Mode
	if action == ActionDeny {
		// A deny from the tenant policy is terminal.
	} else if st.Active.Policy.ForceInspect {
		action = ActionInspect
	}
	reason := policyReason(action)
	steps = append(steps, "policy:"+action)

	category, categoryAction := longestCategory(st.Active.Policy.Categories, host)
	if category != "" {
		steps = append(steps, fmt.Sprintf("category:%s:%s", category, categoryAction))
		if action != ActionDeny {
			action = categoryAction
			switch categoryAction {
			case ActionDeny:
				reason = ReasonCategoryDeny
			case ActionInspect:
				reason = ReasonCategoryInspect
			case ActionBypass:
				reason = ReasonPolicyBypass
			}
		}
	}

	if action == ActionDeny {
		steps = append(steps, "verdict:"+action)
		return finishVerdict(verdict, action, reason), traceWithSteps(trace, steps, action, reason), nil
	}

	clientID := strings.TrimSpace(conn.ClientID)
	if _, ok := a.pins[pinKey{ClientID: clientID, Host: host}]; ok {
		steps = append(steps, "pin:"+clientID+":"+host)
		action = ActionBypass
		reason = ReasonPinned
		steps = append(steps, "verdict:"+action)
		return finishVerdict(verdict, action, reason), traceWithSteps(trace, steps, action, reason), nil
	}

	if strings.TrimSpace(conn.Ticket) != "" {
		ticketID := strings.TrimSpace(conn.Ticket)
		steps = append(steps, "ticket:"+ticketID)
		ticket, ok := a.tickets[ticketID]
		if !ok {
			action = ActionDeny
			reason = ReasonTicket
			steps = append(steps, "verdict:"+action)
			verdict = finishVerdict(verdict, action, reason)
			verdict.Ticket = ticketID
			return verdict, traceWithSteps(trace, steps, action, reason), ErrTicketNotFound
		}
		if ticket.Redeemed {
			action = ActionDeny
			reason = ReasonTicket
			steps = append(steps, "ticket_redeemed", "verdict:"+action)
			verdict = finishVerdict(verdict, action, reason)
			verdict.Ticket = ticketID
			return verdict, traceWithSteps(trace, steps, action, reason), ErrTicketRedeemed
		}
		if ticket.Tenant != tenant ||
			(strings.TrimSpace(conn.Tenant) != "" && strings.TrimSpace(conn.Tenant) != ticket.Tenant) ||
			ticket.ClientID != clientID || ticket.Host != host {
			action = ActionDeny
			reason = ReasonTicket
			steps = append(steps, "ticket_mismatch", "verdict:"+action)
			verdict = finishVerdict(verdict, action, reason)
			verdict.Ticket = ticketID
			return verdict, traceWithSteps(trace, steps, action, reason), ErrTicketMismatch
		}
		now := a.nowLocked()
		if !now.Before(ticket.ExpiresAt) {
			action = ActionDeny
			reason = ReasonTicket
			steps = append(steps, "ticket_expired", "verdict:"+action)
			verdict = finishVerdict(verdict, action, reason)
			verdict.Ticket = ticketID
			return verdict, traceWithSteps(trace, steps, action, reason), ErrTicketExpired
		}
		if consumeTicket {
			ticket.Redeemed = true
		}
		action = ActionBypass
		reason = ReasonTicket
		verdict.Ticket = ticketID
		steps = append(steps, "verdict:"+action)
		return finishVerdict(verdict, action, reason), traceWithSteps(trace, steps, action, reason), nil
	}

	steps = append(steps, "verdict:"+action)
	return finishVerdict(verdict, action, reason), traceWithSteps(trace, steps, action, reason), nil
}

func (a *TlsInterceptArbiter) recordLocked(st *tenantState, verdict Verdict) {
	st.Counters.Decided++
	switch verdict.Action {
	case ActionInspect:
		st.Counters.Inspected++
	case ActionBypass:
		st.Counters.Bypassed++
	case ActionDeny:
		st.Counters.Denied++
	}
	if verdict.Action == ActionBypass && verdict.Reason == ReasonPinned {
		st.Counters.Exceptions++
	}
	if st.Pending && verdict.Version == st.Active.Version {
		st.Counters.InFlightOldVersion++
	}
}

func (a *TlsInterceptArbiter) clearAllCachesLocked() {
	for _, st := range a.tenants {
		st.Cache = make(map[cacheKey]Verdict)
	}
}

func (a *TlsInterceptArbiter) newTicketIDLocked() string {
	for {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err == nil {
			id := hex.EncodeToString(buf)
			if _, exists := a.tickets[id]; !exists {
				return id
			}
			continue
		}
		a.ticketSeq++
		id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), a.ticketSeq)
		if _, exists := a.tickets[id]; !exists {
			return id
		}
	}
}

func preparePolicy(p InterceptPolicy) (InterceptPolicy, error) {
	if !validAction(p.Mode) {
		return InterceptPolicy{}, ErrInvalidMode
	}
	if p.MaxBypassTickets < 0 {
		return InterceptPolicy{}, ErrInvalidPolicy
	}
	prepared := p
	prepared.Categories = make(map[string]string, len(p.Categories))
	for rawHost, action := range p.Categories {
		if !validAction(action) {
			return InterceptPolicy{}, ErrInvalidMode
		}
		host := normalizeHost(rawHost)
		if host == "" {
			return InterceptPolicy{}, ErrInvalidPolicy
		}
		if previous, exists := prepared.Categories[host]; exists && previous != action {
			return InterceptPolicy{}, ErrInvalidPolicy
		}
		prepared.Categories[host] = action
	}
	return prepared, nil
}

func clonePolicy(p InterceptPolicy) InterceptPolicy {
	cloned := p
	cloned.Categories = make(map[string]string, len(p.Categories))
	for host, action := range p.Categories {
		cloned.Categories[host] = action
	}
	return cloned
}

func policiesEqual(left, right InterceptPolicy) bool {
	if left.Mode != right.Mode || left.ForceInspect != right.ForceInspect || left.MaxBypassTickets != right.MaxBypassTickets || len(left.Categories) != len(right.Categories) {
		return false
	}
	for host, action := range left.Categories {
		if right.Categories[host] != action {
			return false
		}
	}
	return true
}

func validAction(action string) bool {
	return action == ActionInspect || action == ActionBypass || action == ActionDeny
}

func policyReason(action string) string {
	switch action {
	case ActionInspect:
		return ReasonPolicyInspect
	case ActionBypass:
		return ReasonPolicyBypass
	case ActionDeny:
		return ReasonPolicyDeny
	default:
		return ""
	}
}

func longestCategory(categories map[string]string, host string) (string, string) {
	best := ""
	action := ""
	for suffix, candidate := range categories {
		if host != suffix && !strings.HasSuffix(host, "."+suffix) {
			continue
		}
		if len(suffix) > len(best) {
			best = suffix
			action = candidate
		}
	}
	return best, action
}

func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimRight(host, ".")
	return host
}

func finishVerdict(v Verdict, action string, reason string) Verdict {
	v.Action = action
	v.Reason = reason
	return v
}

func traceWithSteps(trace Trace, steps []string, action string, reason string) Trace {
	trace.Steps = append([]string(nil), steps...)
	trace.Action = action
	trace.Reason = reason
	return trace
}

func countersInvalid(c Counters) bool {
	return c.Decided < 0 || c.Inspected < 0 || c.Bypassed < 0 || c.Denied < 0 ||
		c.Exceptions < 0 || c.InFlightOldVersion < 0 || c.TicketsIssued < 0 ||
		c.Inspected+c.Bypassed+c.Denied > c.Decided ||
		c.Exceptions > c.Bypassed || c.InFlightOldVersion > c.Decided
}
