package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSPN               = errors.New("invalid service principal name")
	ErrNoTargets                = errors.New("service has no allowed targets")
	ErrInvalidDepth             = errors.New("invalid maximum chain depth")
	ErrServiceExists            = errors.New("service principal already registered")
	ErrUnknownService           = errors.New("service principal not registered")
	ErrInvalidUser              = errors.New("invalid user")
	ErrTargetNotAllowed         = errors.New("target service not allowed")
	ErrChainDepthExceeded       = errors.New("delegation chain too deep")
	ErrNotForwardable           = errors.New("ticket is not forwardable")
	ErrSensitiveAccount         = errors.New("account is marked sensitive and cannot be delegated")
	ErrProtocolTransitionDenied = errors.New("protocol transition not allowed")
	ErrRevoked                  = errors.New("delegation revoked for this service and user")
	ErrTicketNotFound           = errors.New("ticket not found")
	ErrTicketExpired            = errors.New("ticket expired")
	ErrUserQuota                = errors.New("user delegation quota exceeded")
	ErrBadSnapshot              = errors.New("malformed delegation ledger snapshot")
)

// LedgerConfig holds ticket lifetime and the ledger budgets.
type LedgerConfig struct {
	TicketTTL             time.Duration
	MaxTargetsPerService  int
	MaxDelegationsPerUser int
}

// ServiceSpec is the delegation policy of one service principal.
type ServiceSpec struct {
	Targets                 []string
	AllowProtocolTransition bool
	MaxChainDepth           int
}

// UserPolicy carries the account flags that gate delegation.
type UserPolicy struct {
	Delegable bool
	Sensitive bool
	MaxDepth  int
}

// Ticket is a service ticket issued to a service principal on behalf of a user.
type Ticket struct {
	ID          string
	User        string
	ServiceSPN  string
	TargetSPN   string
	Forwardable bool
	Depth       int
	IssuedAt    time.Time
	ExpiresAt   time.Time
}

// ProxyOptions selects the parent ticket and the transition mode of a proxy request.
type ProxyOptions struct {
	ProtocolTransition bool
	ParentTicketID     string
}

// Delegation is one edge of the delegation ledger.
type Delegation struct {
	User               string
	ServiceSPN         string
	TargetSPN          string
	TicketID           string
	Depth              int
	ProtocolTransition bool
	Revoked            bool
	CreatedAt          time.Time
	ExpiresAt          time.Time
}

// ServiceStats is the accounting of one service principal.
type ServiceStats struct {
	SPN         string
	Delegations int
	Revoked     int
	Failures    int
	Sequence    uint64
}

type userServiceKey struct {
	User    string
	Service string
}

type edgeKey struct {
	User    string
	Service string
	Target  string
}

type serviceRecord struct {
	spn        string
	key        string
	targets    map[string]string
	allowProto bool
	maxDepth   int
	sequence   uint64
	failures   int
	revoked    int
}

type policyRecord struct {
	user   string
	policy UserPolicy
}

type ticketMeta struct {
	originKey string
	originSPN string
}

type selfTicketRecord struct {
	user      string
	service   string
	ticketKey string
}

// S4uDelegationLedger decides and records constrained delegation chains.
type S4uDelegationLedger struct {
	mu sync.RWMutex

	cfg LedgerConfig
	now time.Time

	services        map[string]serviceRecord
	userPolicies    map[string]policyRecord
	edges           map[edgeKey]Delegation
	tickets         map[string]Ticket
	ticketMeta      map[string]ticketMeta
	selfTickets     map[userServiceKey]selfTicketRecord
	tombstones      map[userServiceKey]bool
	revokedServices map[string]bool

	nextTicketID uint64
}

func NewS4uDelegationLedger(cfg LedgerConfig) *S4uDelegationLedger {
	return &S4uDelegationLedger{
		cfg:             cfg,
		now:             time.Now(),
		services:        make(map[string]serviceRecord),
		userPolicies:    make(map[string]policyRecord),
		edges:           make(map[edgeKey]Delegation),
		tickets:         make(map[string]Ticket),
		ticketMeta:      make(map[string]ticketMeta),
		selfTickets:     make(map[userServiceKey]selfTicketRecord),
		tombstones:      make(map[userServiceKey]bool),
		revokedServices: make(map[string]bool),
	}
}

func (l *S4uDelegationLedger) SetNow(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

func (l *S4uDelegationLedger) RegisterService(spn string, spec ServiceSpec) error {
	spn = strings.TrimSpace(spn)
	if spn == "" {
		return ErrInvalidSPN
	}
	key := canonicalSPN(spn)

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.services[key]; ok {
		return ErrServiceExists
	}
	if len(spec.Targets) == 0 {
		return ErrNoTargets
	}
	if spec.MaxChainDepth < 1 {
		return ErrInvalidDepth
	}

	targets := make(map[string]string, len(spec.Targets))
	for _, target := range spec.Targets {
		target = strings.TrimSpace(target)
		if target == "" {
			return ErrInvalidSPN
		}
		targetKey := canonicalSPN(target)
		if _, exists := targets[targetKey]; !exists {
			targets[targetKey] = target
		}
	}
	if len(targets) == 0 {
		return ErrNoTargets
	}
	if l.cfg.MaxTargetsPerService > 0 && len(targets) > l.cfg.MaxTargetsPerService {
		return ErrTargetNotAllowed
	}

	l.services[key] = serviceRecord{
		spn:        spn,
		key:        key,
		targets:    targets,
		allowProto: spec.AllowProtocolTransition,
		maxDepth:   spec.MaxChainDepth,
	}
	return nil
}

func (l *S4uDelegationLedger) SetUserPolicy(user string, policy UserPolicy) error {
	user = strings.TrimSpace(user)
	if user == "" {
		return ErrInvalidUser
	}
	key := canonicalUser(user)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.userPolicies[key] = policyRecord{user: user, policy: policy}
	return nil
}

func (l *S4uDelegationLedger) AcquireSelf(user, serviceSPN string) (Ticket, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return Ticket{}, ErrInvalidUser
	}
	userKey := canonicalUser(user)
	serviceKey := canonicalSPN(serviceSPN)

	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[serviceKey]
	if !ok {
		return Ticket{}, ErrUnknownService
	}
	if l.revokedServices[serviceKey] || l.tombstones[userServiceKey{User: userKey, Service: serviceKey}] {
		return Ticket{}, ErrRevoked
	}

	policy := l.effectivePolicyLocked(userKey)
	key := userServiceKey{User: userKey, Service: serviceKey}
	if cached, ok := l.selfTickets[key]; ok {
		if ticket, ok := l.tickets[cached.ticketKey]; ok && l.now.Before(ticket.ExpiresAt) {
			ticket.Forwardable = policy.Delegable && !policy.Sensitive
			l.tickets[cached.ticketKey] = ticket
			return ticket, nil
		}
		delete(l.selfTickets, key)
	}

	ticket := Ticket{
		ID:          l.newTicketIDLocked(),
		User:        user,
		ServiceSPN:  svc.spn,
		Forwardable: policy.Delegable && !policy.Sensitive,
		Depth:       0,
		IssuedAt:    l.now,
		ExpiresAt:   l.now.Add(l.cfg.TicketTTL),
	}
	l.tickets[ticket.ID] = ticket
	l.ticketMeta[ticket.ID] = ticketMeta{originKey: svc.key, originSPN: svc.spn}
	l.selfTickets[key] = selfTicketRecord{user: user, service: svc.spn, ticketKey: ticket.ID}
	return ticket, nil
}

func (l *S4uDelegationLedger) AcquireProxy(user, serviceSPN, targetSPN string, opts ProxyOptions) (Ticket, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return Ticket{}, ErrInvalidUser
	}
	userKey := canonicalUser(user)
	serviceKey := canonicalSPN(serviceSPN)
	targetKey := canonicalSPN(targetSPN)

	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[serviceKey]
	if !ok {
		return Ticket{}, ErrUnknownService
	}
	pair := userServiceKey{User: userKey, Service: serviceKey}
	if l.revokedServices[serviceKey] || l.tombstones[pair] {
		return Ticket{}, ErrRevoked
	}

	policy := l.effectivePolicyLocked(userKey)
	if policy.Sensitive {
		return Ticket{}, ErrSensitiveAccount
	}
	if !policy.Delegable {
		return Ticket{}, ErrNotForwardable
	}

	target, allowed := svc.targets[targetKey]
	if !allowed {
		svc.failures++
		l.services[serviceKey] = svc
		return Ticket{}, ErrTargetNotAllowed
	}
	if opts.ProtocolTransition && !svc.allowProto {
		return Ticket{}, ErrProtocolTransitionDenied
	}

	depth := 1
	originKey := svc.key
	if parentID := strings.TrimSpace(opts.ParentTicketID); parentID != "" {
		parent, found := l.tickets[parentID]
		if !found || canonicalUser(parent.User) != userKey {
			return Ticket{}, ErrTicketNotFound
		}
		if !l.now.Before(parent.ExpiresAt) {
			return Ticket{}, ErrTicketExpired
		}
		if !parent.Forwardable {
			return Ticket{}, ErrNotForwardable
		}
		if !parentBelongsToService(parent, serviceKey) {
			return Ticket{}, ErrTicketNotFound
		}
		if parentEdge, exists := l.edgeByTicketLocked(parent.ID); exists && parentEdge.Revoked {
			return Ticket{}, ErrRevoked
		}
		meta, found := l.ticketMeta[parent.ID]
		if found && meta.originKey != "" {
			originKey = meta.originKey
		} else {
			originKey = canonicalSPN(parent.ServiceSPN)
		}
		depth = parent.Depth + 1
	}

	origin, ok := l.services[originKey]
	if !ok {
		return Ticket{}, ErrUnknownService
	}
	if depth > origin.maxDepth || (policy.MaxDepth > 0 && depth > policy.MaxDepth) {
		return Ticket{}, ErrChainDepthExceeded
	}

	key := edgeKey{User: userKey, Service: serviceKey, Target: targetKey}
	if existing, found := l.edges[key]; found {
		if existing.Revoked {
			return Ticket{}, ErrRevoked
		}
		if l.now.Before(existing.ExpiresAt) {
			if existing.Depth > origin.maxDepth || (policy.MaxDepth > 0 && existing.Depth > policy.MaxDepth) {
				return Ticket{}, ErrChainDepthExceeded
			}
			if opts.ProtocolTransition && !existing.ProtocolTransition {
				existing.ProtocolTransition = true
				l.edges[key] = existing
			}
			if ticket, found := l.tickets[existing.TicketID]; found {
				return ticket, nil
			}
		}
	}

	if l.cfg.MaxDelegationsPerUser > 0 && l.activeDelegationsForUserLocked(userKey) >= l.cfg.MaxDelegationsPerUser {
		return Ticket{}, ErrUserQuota
	}

	ticket := Ticket{
		ID:          l.newTicketIDLocked(),
		User:        user,
		ServiceSPN:  svc.spn,
		TargetSPN:   target,
		Forwardable: true,
		Depth:       depth,
		IssuedAt:    l.now,
		ExpiresAt:   l.now.Add(l.cfg.TicketTTL),
	}
	edge := Delegation{
		User:               user,
		ServiceSPN:         svc.spn,
		TargetSPN:          target,
		TicketID:           ticket.ID,
		Depth:              depth,
		ProtocolTransition: opts.ProtocolTransition,
		CreatedAt:          l.now,
		ExpiresAt:          ticket.ExpiresAt,
	}
	l.tickets[ticket.ID] = ticket
	l.ticketMeta[ticket.ID] = ticketMeta{originKey: origin.key, originSPN: origin.spn}
	l.edges[key] = edge
	svc.sequence++
	l.services[serviceKey] = svc
	return ticket, nil
}

func (l *S4uDelegationLedger) Revoke(user, serviceSPN string) int {
	user = strings.TrimSpace(user)
	serviceSPN = strings.TrimSpace(serviceSPN)
	if user == "" || serviceSPN == "" {
		return 0
	}
	userKey := canonicalUser(user)
	serviceKey := canonicalSPN(serviceSPN)
	pair := userServiceKey{User: userKey, Service: serviceKey}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.tombstones[pair] = true
	count := 0
	for key, edge := range l.edges {
		if key.User != userKey || key.Service != serviceKey || edge.Revoked {
			continue
		}
		edge.Revoked = true
		l.edges[key] = edge
		count++
	}
	if svc, ok := l.services[serviceKey]; ok && count > 0 {
		svc.revoked += count
		l.services[serviceKey] = svc
	}
	for key, self := range l.selfTickets {
		if key != pair {
			continue
		}
		if ticket, ok := l.tickets[self.ticketKey]; ok {
			ticket.Forwardable = false
			l.tickets[self.ticketKey] = ticket
		}
	}
	return count
}

func (l *S4uDelegationLedger) RevokeService(serviceSPN string) int {
	serviceSPN = strings.TrimSpace(serviceSPN)
	if serviceSPN == "" {
		return 0
	}
	serviceKey := canonicalSPN(serviceSPN)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.revokedServices[serviceKey] = true
	count := 0
	users := make(map[string]struct{})
	for key, edge := range l.edges {
		if key.Service != serviceKey || edge.Revoked {
			continue
		}
		edge.Revoked = true
		l.edges[key] = edge
		users[key.User] = struct{}{}
		count++
	}
	for userKey := range users {
		l.tombstones[userServiceKey{User: userKey, Service: serviceKey}] = true
	}
	for key, self := range l.selfTickets {
		if key.Service != serviceKey {
			continue
		}
		l.tombstones[key] = true
		if ticket, ok := l.tickets[self.ticketKey]; ok {
			ticket.Forwardable = false
			l.tickets[self.ticketKey] = ticket
		}
	}
	if svc, ok := l.services[serviceKey]; ok && count > 0 {
		svc.revoked += count
		l.services[serviceKey] = svc
	}
	return count
}

func (l *S4uDelegationLedger) Inspect(user string) ([]Delegation, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return nil, ErrInvalidUser
	}
	userKey := canonicalUser(user)

	l.mu.RLock()
	defer l.mu.RUnlock()

	edges := make([]Delegation, 0)
	for key, edge := range l.edges {
		if key.User != userKey || edge.Revoked || !l.now.Before(edge.ExpiresAt) {
			continue
		}
		edges = append(edges, edge)
	}
	sort.Slice(edges, func(i, j int) bool {
		if canonicalSPN(edges[i].ServiceSPN) != canonicalSPN(edges[j].ServiceSPN) {
			return canonicalSPN(edges[i].ServiceSPN) < canonicalSPN(edges[j].ServiceSPN)
		}
		if canonicalSPN(edges[i].TargetSPN) != canonicalSPN(edges[j].TargetSPN) {
			return canonicalSPN(edges[i].TargetSPN) < canonicalSPN(edges[j].TargetSPN)
		}
		return edges[i].TicketID < edges[j].TicketID
	})
	return edges, nil
}

func (l *S4uDelegationLedger) Lookup(user, serviceSPN, targetSPN string) (Delegation, bool) {
	userKey := canonicalUser(user)
	serviceKey := canonicalSPN(serviceSPN)
	targetKey := canonicalSPN(targetSPN)
	if userKey == "" || serviceKey == "" || targetKey == "" {
		return Delegation{}, false
	}

	l.mu.RLock()
	defer l.mu.RUnlock()
	edge, ok := l.edges[edgeKey{User: userKey, Service: serviceKey, Target: targetKey}]
	return edge, ok
}

func (l *S4uDelegationLedger) Stats(serviceSPN string) (ServiceStats, error) {
	serviceKey := canonicalSPN(serviceSPN)

	l.mu.RLock()
	defer l.mu.RUnlock()

	svc, ok := l.services[serviceKey]
	if !ok {
		return ServiceStats{}, ErrUnknownService
	}
	stats := ServiceStats{
		SPN:      svc.spn,
		Revoked:  svc.revoked,
		Failures: svc.failures,
		Sequence: svc.sequence,
	}
	for key, edge := range l.edges {
		if key.Service != serviceKey || edge.Revoked || !l.now.Before(edge.ExpiresAt) {
			continue
		}
		stats.Delegations++
	}
	return stats, nil
}

func (l *S4uDelegationLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	payload := snapshotPayload{Version: snapshotVersion, NextTicketID: l.nextTicketID}
	for _, svc := range l.services {
		item := serviceSnapshot{
			SPN:        svc.spn,
			AllowProto: svc.allowProto,
			MaxDepth:   svc.maxDepth,
			Sequence:   svc.sequence,
			Failures:   svc.failures,
			Revoked:    svc.revoked,
		}
		for key, target := range svc.targets {
			item.Targets = append(item.Targets, targetSnapshot{Key: key, SPN: target})
		}
		sort.Slice(item.Targets, func(i, j int) bool { return item.Targets[i].Key < item.Targets[j].Key })
		payload.Services = append(payload.Services, item)
	}
	sort.Slice(payload.Services, func(i, j int) bool {
		return canonicalSPN(payload.Services[i].SPN) < canonicalSPN(payload.Services[j].SPN)
	})

	for key, record := range l.userPolicies {
		payload.UserPolicies = append(payload.UserPolicies, userPolicySnapshot{
			Key:    key,
			User:   record.user,
			Policy: record.policy,
		})
	}
	sort.Slice(payload.UserPolicies, func(i, j int) bool { return payload.UserPolicies[i].Key < payload.UserPolicies[j].Key })

	for _, edge := range l.edges {
		payload.Edges = append(payload.Edges, edge)
	}
	sort.Slice(payload.Edges, func(i, j int) bool {
		ik := edgeKey{User: canonicalUser(payload.Edges[i].User), Service: canonicalSPN(payload.Edges[i].ServiceSPN), Target: canonicalSPN(payload.Edges[i].TargetSPN)}
		jk := edgeKey{User: canonicalUser(payload.Edges[j].User), Service: canonicalSPN(payload.Edges[j].ServiceSPN), Target: canonicalSPN(payload.Edges[j].TargetSPN)}
		if ik.User != jk.User {
			return ik.User < jk.User
		}
		if ik.Service != jk.Service {
			return ik.Service < jk.Service
		}
		return ik.Target < jk.Target
	})

	for id, ticket := range l.tickets {
		payload.Tickets = append(payload.Tickets, ticket)
		if meta, ok := l.ticketMeta[id]; ok {
			payload.TicketMeta = append(payload.TicketMeta, ticketMetaSnapshot{
				TicketID:  id,
				OriginKey: meta.originKey,
				OriginSPN: meta.originSPN,
			})
		}
	}
	sort.Slice(payload.Tickets, func(i, j int) bool { return payload.Tickets[i].ID < payload.Tickets[j].ID })
	sort.Slice(payload.TicketMeta, func(i, j int) bool { return payload.TicketMeta[i].TicketID < payload.TicketMeta[j].TicketID })

	for key, record := range l.selfTickets {
		payload.SelfTickets = append(payload.SelfTickets, selfTicketSnapshot{
			UserKey:    key.User,
			ServiceKey: key.Service,
			User:       record.user,
			ServiceSPN: record.service,
			TicketID:   record.ticketKey,
		})
	}
	sort.Slice(payload.SelfTickets, func(i, j int) bool {
		if payload.SelfTickets[i].UserKey != payload.SelfTickets[j].UserKey {
			return payload.SelfTickets[i].UserKey < payload.SelfTickets[j].UserKey
		}
		return payload.SelfTickets[i].ServiceKey < payload.SelfTickets[j].ServiceKey
	})

	for key := range l.tombstones {
		payload.Tombstones = append(payload.Tombstones, tombstoneSnapshot{UserKey: key.User, ServiceKey: key.Service})
	}
	sort.Slice(payload.Tombstones, func(i, j int) bool {
		if payload.Tombstones[i].UserKey != payload.Tombstones[j].UserKey {
			return payload.Tombstones[i].UserKey < payload.Tombstones[j].UserKey
		}
		return payload.Tombstones[i].ServiceKey < payload.Tombstones[j].ServiceKey
	})

	for key := range l.revokedServices {
		payload.RevokedServices = append(payload.RevokedServices, key)
	}
	sort.Strings(payload.RevokedServices)

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (l *S4uDelegationLedger) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	services := make(map[string]serviceRecord, len(payload.Services))
	for _, item := range payload.Services {
		spn := strings.TrimSpace(item.SPN)
		if spn == "" || item.MaxDepth < 1 || len(item.Targets) == 0 {
			return badSnapshot("invalid service registration")
		}
		key := canonicalSPN(spn)
		if _, exists := services[key]; exists {
			return badSnapshot("duplicate service registration")
		}
		targets := make(map[string]string, len(item.Targets))
		for _, target := range item.Targets {
			targetSPN := strings.TrimSpace(target.SPN)
			if targetSPN == "" {
				return badSnapshot("invalid target registration")
			}
			targetKey := canonicalSPN(targetSPN)
			if target.Key != "" && target.Key != targetKey {
				return badSnapshot("mismatched target key")
			}
			if _, exists := targets[targetKey]; exists {
				return badSnapshot("duplicate target registration")
			}
			targets[targetKey] = targetSPN
		}
		services[key] = serviceRecord{
			spn:        spn,
			key:        key,
			targets:    targets,
			allowProto: item.AllowProto,
			maxDepth:   item.MaxDepth,
			sequence:   item.Sequence,
			failures:   item.Failures,
			revoked:    item.Revoked,
		}
	}

	userPolicies := make(map[string]policyRecord, len(payload.UserPolicies))
	for _, item := range payload.UserPolicies {
		user := strings.TrimSpace(item.User)
		key := canonicalUser(user)
		if key == "" || item.Key != key {
			return badSnapshot("invalid user policy")
		}
		if _, exists := userPolicies[key]; exists {
			return badSnapshot("duplicate user policy")
		}
		userPolicies[key] = policyRecord{user: user, policy: item.Policy}
	}

	tickets := make(map[string]Ticket, len(payload.Tickets))
	for _, ticket := range payload.Tickets {
		if ticket.ID == "" || canonicalUser(ticket.User) == "" || canonicalSPN(ticket.ServiceSPN) == "" || ticket.Depth < 0 {
			return badSnapshot("invalid ticket")
		}
		if _, exists := tickets[ticket.ID]; exists {
			return badSnapshot("duplicate ticket")
		}
		if _, ok := services[canonicalSPN(ticket.ServiceSPN)]; !ok {
			return badSnapshot("ticket references unknown service")
		}
		tickets[ticket.ID] = ticket
	}

	meta := make(map[string]ticketMeta, len(payload.TicketMeta))
	for _, item := range payload.TicketMeta {
		if _, ok := tickets[item.TicketID]; !ok {
			return badSnapshot("ticket metadata references unknown ticket")
		}
		if _, exists := meta[item.TicketID]; exists {
			return badSnapshot("duplicate ticket metadata")
		}
		if canonicalSPN(item.OriginSPN) == "" {
			return badSnapshot("invalid ticket origin")
		}
		originKey := canonicalSPN(item.OriginSPN)
		if item.OriginKey != "" && item.OriginKey != originKey {
			return badSnapshot("mismatched ticket origin")
		}
		if _, ok := services[originKey]; !ok {
			return badSnapshot("ticket origin references unknown service")
		}
		meta[item.TicketID] = ticketMeta{originKey: originKey, originSPN: strings.TrimSpace(item.OriginSPN)}
	}

	selfTickets := make(map[userServiceKey]selfTicketRecord, len(payload.SelfTickets))
	for _, item := range payload.SelfTickets {
		userKey := canonicalUser(item.User)
		serviceKey := canonicalSPN(item.ServiceSPN)
		if userKey == "" || serviceKey == "" || item.UserKey != userKey || item.ServiceKey != serviceKey {
			return badSnapshot("invalid self ticket binding")
		}
		if _, ok := services[serviceKey]; !ok {
			return badSnapshot("self ticket references unknown service")
		}
		ticket, ok := tickets[item.TicketID]
		if !ok || canonicalUser(ticket.User) != userKey || canonicalSPN(ticket.ServiceSPN) != serviceKey || ticket.TargetSPN != "" || ticket.Depth != 0 {
			return badSnapshot("invalid self ticket")
		}
		key := userServiceKey{User: userKey, Service: serviceKey}
		if _, exists := selfTickets[key]; exists {
			return badSnapshot("duplicate self ticket binding")
		}
		selfTickets[key] = selfTicketRecord{user: strings.TrimSpace(item.User), service: strings.TrimSpace(item.ServiceSPN), ticketKey: item.TicketID}
	}

	edges := make(map[edgeKey]Delegation, len(payload.Edges))
	for _, edge := range payload.Edges {
		userKey := canonicalUser(edge.User)
		serviceKey := canonicalSPN(edge.ServiceSPN)
		targetKey := canonicalSPN(edge.TargetSPN)
		if userKey == "" || serviceKey == "" || targetKey == "" || edge.Depth < 1 || edge.TicketID == "" {
			return badSnapshot("invalid delegation edge")
		}
		if _, ok := services[serviceKey]; !ok {
			return badSnapshot("delegation references unknown service")
		}
		ticket, ok := tickets[edge.TicketID]
		if !ok {
			return badSnapshot("delegation references unknown ticket")
		}
		if canonicalUser(ticket.User) != userKey || canonicalSPN(ticket.ServiceSPN) != serviceKey || canonicalSPN(ticket.TargetSPN) != targetKey || ticket.Depth != edge.Depth {
			return badSnapshot("delegation ticket mismatch")
		}
		key := edgeKey{User: userKey, Service: serviceKey, Target: targetKey}
		if _, exists := edges[key]; exists {
			return badSnapshot("duplicate delegation edge")
		}
		edges[key] = edge
	}

	tombstones := make(map[userServiceKey]bool, len(payload.Tombstones))
	for _, item := range payload.Tombstones {
		userKey := canonicalUser(item.UserKey)
		serviceKey := canonicalSPN(item.ServiceKey)
		if userKey == "" || serviceKey == "" || item.UserKey != userKey || item.ServiceKey != serviceKey {
			return badSnapshot("invalid revocation tombstone")
		}
		tombstones[userServiceKey{User: userKey, Service: serviceKey}] = true
	}

	revokedServices := make(map[string]bool, len(payload.RevokedServices))
	for _, item := range payload.RevokedServices {
		key := canonicalSPN(item)
		if key == "" || item != key {
			return badSnapshot("invalid service revocation")
		}
		revokedServices[key] = true
	}

	nextTicketID := payload.NextTicketID
	for id := range tickets {
		number, ok := ticketNumber(id)
		if ok && number > nextTicketID {
			nextTicketID = number
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.services = services
	l.userPolicies = userPolicies
	l.edges = edges
	l.tickets = tickets
	l.ticketMeta = meta
	l.selfTickets = selfTickets
	l.tombstones = tombstones
	l.revokedServices = revokedServices
	l.nextTicketID = nextTicketID
	return nil
}

func (l *S4uDelegationLedger) effectivePolicyLocked(userKey string) UserPolicy {
	if record, ok := l.userPolicies[userKey]; ok {
		return record.policy
	}
	// Accounts without an explicit policy are delegable by default.
	return UserPolicy{Delegable: true}
}

func (l *S4uDelegationLedger) newTicketIDLocked() string {
	l.nextTicketID++
	return "ticket-" + strconv.FormatUint(l.nextTicketID, 10)
}

func (l *S4uDelegationLedger) activeDelegationsForUserLocked(userKey string) int {
	count := 0
	for key, edge := range l.edges {
		if key.User == userKey && !edge.Revoked && l.now.Before(edge.ExpiresAt) {
			count++
		}
	}
	return count
}

func (l *S4uDelegationLedger) edgeByTicketLocked(ticketID string) (Delegation, bool) {
	for _, edge := range l.edges {
		if edge.TicketID == ticketID {
			return edge, true
		}
	}
	return Delegation{}, false
}

func parentBelongsToService(parent Ticket, serviceKey string) bool {
	if strings.TrimSpace(parent.TargetSPN) != "" {
		return canonicalSPN(parent.TargetSPN) == serviceKey
	}
	return canonicalSPN(parent.ServiceSPN) == serviceKey
}

func canonicalSPN(spn string) string {
	return strings.ToLower(strings.TrimSpace(spn))
}

func canonicalUser(user string) string {
	return strings.ToLower(strings.TrimSpace(user))
}

func ticketNumber(id string) (uint64, bool) {
	const prefix = "ticket-"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	number, err := strconv.ParseUint(strings.TrimPrefix(id, prefix), 10, 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

const snapshotVersion = 1

type targetSnapshot struct {
	Key string `json:"key"`
	SPN string `json:"spn"`
}

type serviceSnapshot struct {
	SPN        string           `json:"spn"`
	Targets    []targetSnapshot `json:"targets"`
	AllowProto bool             `json:"allow_protocol_transition"`
	MaxDepth   int              `json:"max_depth"`
	Sequence   uint64           `json:"sequence"`
	Failures   int              `json:"failures"`
	Revoked    int              `json:"revoked"`
}

type userPolicySnapshot struct {
	Key    string     `json:"key"`
	User   string     `json:"user"`
	Policy UserPolicy `json:"policy"`
}

type ticketMetaSnapshot struct {
	TicketID  string `json:"ticket_id"`
	OriginKey string `json:"origin_key"`
	OriginSPN string `json:"origin_spn"`
}

type selfTicketSnapshot struct {
	UserKey    string `json:"user_key"`
	ServiceKey string `json:"service_key"`
	User       string `json:"user"`
	ServiceSPN string `json:"service_spn"`
	TicketID   string `json:"ticket_id"`
}

type tombstoneSnapshot struct {
	UserKey    string `json:"user_key"`
	ServiceKey string `json:"service_key"`
}

type snapshotPayload struct {
	Version         int                  `json:"version"`
	Services        []serviceSnapshot    `json:"services"`
	UserPolicies    []userPolicySnapshot `json:"user_policies"`
	Edges           []Delegation         `json:"edges"`
	Tickets         []Ticket             `json:"tickets"`
	TicketMeta      []ticketMetaSnapshot `json:"ticket_metadata"`
	SelfTickets     []selfTicketSnapshot `json:"self_tickets"`
	Tombstones      []tombstoneSnapshot  `json:"tombstones"`
	RevokedServices []string             `json:"revoked_services"`
	NextTicketID    uint64               `json:"next_ticket_id"`
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&payload); err != nil {
		return snapshotPayload{}, badSnapshot(err.Error())
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return snapshotPayload{}, badSnapshot("trailing snapshot data")
	}
	if payload.Version != snapshotVersion {
		return snapshotPayload{}, badSnapshot("unsupported snapshot version")
	}
	return payload, nil
}

func badSnapshot(reason string) error {
	return fmt.Errorf("%w: %s", ErrBadSnapshot, reason)
}
