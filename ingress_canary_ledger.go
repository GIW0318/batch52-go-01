package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidService    = errors.New("service name is blank")
	ErrInvalidRevision   = errors.New("revision name is blank")
	ErrDuplicateRevision = errors.New("duplicate revision name")
	ErrNoRevisions       = errors.New("no revisions supplied")
	ErrWeightRange       = errors.New("weight outside allowed range")
	ErrWeightSum         = errors.New("weight sum exceeds one thousand")
	ErrTooManyServices   = errors.New("service limit reached")
	ErrTooManyRevisions  = errors.New("revision limit reached")
	ErrUnknownService    = errors.New("service not defined")
	ErrUnknownRevision   = errors.New("revision not defined")
	ErrInvalidKey        = errors.New("routing key is blank")
	ErrKeyTooLong        = errors.New("routing key exceeds length limit")
	ErrNoCapacity        = errors.New("no revision carries weight")
	ErrUnknownOutcome    = errors.New("unknown outcome class")
	ErrRollbackTarget    = errors.New("rollback target is not defined")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")

	// ErrTooManyStickyKeys is the sticky-table capacity error.
	ErrTooManyStickyKeys = ErrNoCapacity
)

// Outcome is the traffic result reported back for one revision.
type Outcome string

const (
	OutcomeSuccess Outcome = "success"
	OutcomeFailure Outcome = "failure"

	// WeightTotal is the fixed per-mille scale used by every service.
	WeightTotal = 1000
)

// Config carries the hard caps enforced by the ledger.
type Config struct {
	MaxServices   int
	MaxRevisions  int
	MaxStickyKeys int
	MaxKeyLen     int
	SessionTTL    int64
}

// Revision is one service version together with its per-mille weight.
type Revision struct {
	Name   string
	Weight int
}

// StickySession pins one routing key to a revision until Expires.
type StickySession struct {
	Key      string
	Revision string
	Expires  int64
}

// OutcomeCounts accumulates recorded traffic results per revision.
type OutcomeCounts struct {
	Success int
	Failure int
}

// State is the externally visible ledger snapshot for one service.
type State struct {
	Service   string
	Revisions []Revision
	WeightSum int
	Sticky    int
}

type ledgerService struct {
	weights  map[string]int
	counts   map[string]OutcomeCounts
	sessions map[string]StickySession
}

// IngressCanaryLedger owns per-service weights, sticky keys and outcome counts.
type IngressCanaryLedger struct {
	mu          sync.RWMutex
	cfg         Config
	now         int64
	services    map[string]*ledgerService
	stickyTotal int
}

func NewIngressCanaryLedger(cfg Config) *IngressCanaryLedger {
	return &IngressCanaryLedger{
		cfg:      cfg,
		services: make(map[string]*ledgerService),
	}
}

// SetNow injects the logical clock used for sticky session expiry.
func (l *IngressCanaryLedger) SetNow(now int64) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

func (l *IngressCanaryLedger) Define(service string, revisions []Revision) error {
	if isBlank(service) {
		return ErrInvalidService
	}
	if len(revisions) == 0 {
		return ErrNoRevisions
	}
	if len(revisions) > l.cfg.MaxRevisions {
		return ErrTooManyRevisions
	}

	weights := make(map[string]int, len(revisions))
	sum := 0
	for _, revision := range revisions {
		if isBlank(revision.Name) {
			return ErrInvalidRevision
		}
		if _, exists := weights[revision.Name]; exists {
			return ErrDuplicateRevision
		}
		if revision.Weight < 0 || revision.Weight > WeightTotal {
			return ErrWeightRange
		}
		if revision.Weight > WeightTotal-sum {
			return ErrWeightSum
		}
		weights[revision.Name] = revision.Weight
		sum += revision.Weight
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	old, exists := l.services[service]
	if !exists && len(l.services) >= l.cfg.MaxServices {
		return ErrTooManyServices
	}
	if exists {
		l.stickyTotal -= len(old.sessions)
	}
	l.services[service] = &ledgerService{
		weights:  weights,
		counts:   make(map[string]OutcomeCounts, len(weights)),
		sessions: make(map[string]StickySession),
	}
	return nil
}

func (l *IngressCanaryLedger) SetWeight(service, revision string, weight int) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[service]
	if !ok {
		return ErrUnknownService
	}
	if _, ok := svc.weights[revision]; !ok {
		return ErrUnknownRevision
	}
	if weight < 0 || weight > WeightTotal {
		return ErrWeightRange
	}

	sum := weight
	for name, current := range svc.weights {
		if name != revision {
			sum += current
		}
	}
	if sum > WeightTotal {
		return ErrWeightSum
	}

	svc.weights[revision] = weight
	return nil
}

func (l *IngressCanaryLedger) Route(service, key string) (Revision, error) {
	if isBlank(key) {
		return Revision{}, ErrInvalidKey
	}
	if len(key) > l.cfg.MaxKeyLen {
		return Revision{}, ErrKeyTooLong
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[service]
	if !ok {
		return Revision{}, ErrUnknownService
	}

	l.expireSessionsThroughLocked(l.now)
	if session, ok := svc.sessions[key]; ok {
		weight, exists := svc.weights[session.Revision]
		if exists {
			return Revision{Name: session.Revision, Weight: weight}, nil
		}
		delete(svc.sessions, key)
		l.stickyTotal--
	}

	name, weight, err := chooseRevision(service, svc.weights, key)
	if err != nil {
		return Revision{}, err
	}
	if l.stickyTotal >= l.cfg.MaxStickyKeys {
		return Revision{}, ErrNoCapacity
	}

	svc.sessions[key] = StickySession{
		Key:      key,
		Revision: name,
		Expires:  l.expiryLocked(),
	}
	l.stickyTotal++
	return Revision{Name: name, Weight: weight}, nil
}

func (l *IngressCanaryLedger) Record(service, revision string, outcome Outcome) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[service]
	if !ok {
		return ErrUnknownService
	}
	if _, ok := svc.weights[revision]; !ok {
		return ErrUnknownRevision
	}

	counts := svc.counts[revision]
	switch outcome {
	case OutcomeSuccess:
		counts.Success++
	case OutcomeFailure:
		counts.Failure++
	default:
		return ErrUnknownOutcome
	}
	svc.counts[revision] = counts
	return nil
}

func (l *IngressCanaryLedger) Rollback(service string, to string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[service]
	if !ok {
		return ErrUnknownService
	}
	if _, ok := svc.weights[to]; !ok {
		return ErrRollbackTarget
	}

	weights := make(map[string]int, len(svc.weights))
	for name := range svc.weights {
		if name == to {
			weights[name] = WeightTotal
		} else {
			weights[name] = 0
		}
	}
	sessions := make(map[string]StickySession, len(svc.sessions))
	for key, session := range svc.sessions {
		session.Revision = to
		sessions[key] = session
	}

	svc.weights = weights
	svc.sessions = sessions
	return nil
}

func (l *IngressCanaryLedger) State(service string) (State, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	svc, ok := l.services[service]
	if !ok {
		return State{}, ErrUnknownService
	}

	names := sortedWeightNames(svc.weights)
	state := State{
		Service:   service,
		Revisions: make([]Revision, 0, len(names)),
		Sticky:    len(svc.sessions),
	}
	for _, name := range names {
		weight := svc.weights[name]
		state.Revisions = append(state.Revisions, Revision{Name: name, Weight: weight})
		state.WeightSum += weight
	}
	return state, nil
}

func (l *IngressCanaryLedger) Counts(service, revision string) (OutcomeCounts, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	svc, ok := l.services[service]
	if !ok {
		return OutcomeCounts{}, ErrUnknownService
	}
	if _, ok := svc.weights[revision]; !ok {
		return OutcomeCounts{}, ErrUnknownRevision
	}
	return svc.counts[revision], nil
}

func (l *IngressCanaryLedger) Session(service, key string) (StickySession, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	svc, ok := l.services[service]
	if !ok {
		return StickySession{}, false
	}
	session, ok := svc.sessions[key]
	return session, ok
}

func (l *IngressCanaryLedger) ExpireSessions(now int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expireSessionsThroughLocked(now)
}

func (l *IngressCanaryLedger) Remove(service string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	svc, ok := l.services[service]
	if !ok {
		return ErrUnknownService
	}
	l.stickyTotal -= len(svc.sessions)
	delete(l.services, service)
	return nil
}

func (l *IngressCanaryLedger) Services() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()

	names := make([]string, 0, len(l.services))
	for name := range l.services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

type snapshotDocument struct {
	Version  int               `json:"version"`
	Services []snapshotService `json:"services"`
}

type snapshotService struct {
	Name      string                   `json:"name"`
	Revisions []snapshotRevision       `json:"revisions"`
	Counts    map[string]OutcomeCounts `json:"counts"`
	Sessions  []StickySession          `json:"sessions"`
}

type snapshotRevision struct {
	Name   string `json:"name"`
	Weight int    `json:"weight"`
}

func (l *IngressCanaryLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	doc := snapshotDocument{
		Version:  1,
		Services: make([]snapshotService, 0, len(l.services)),
	}
	for _, service := range sortedServiceNames(l.services) {
		svc := l.services[service]
		item := snapshotService{
			Name:      service,
			Revisions: make([]snapshotRevision, 0, len(svc.weights)),
			Counts:    make(map[string]OutcomeCounts, len(svc.weights)),
			Sessions:  make([]StickySession, 0, len(svc.sessions)),
		}
		for _, name := range sortedWeightNames(svc.weights) {
			item.Revisions = append(item.Revisions, snapshotRevision{
				Name:   name,
				Weight: svc.weights[name],
			})
			item.Counts[name] = svc.counts[name]
		}
		for _, key := range sortedSessionKeys(svc.sessions) {
			item.Sessions = append(item.Sessions, svc.sessions[key])
		}
		doc.Services = append(doc.Services, item)
	}
	return json.Marshal(doc)
}

func (l *IngressCanaryLedger) Restore(data []byte) error {
	var doc snapshotDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if doc.Version != 1 {
		return ErrBadSnapshot
	}
	if len(doc.Services) > l.cfg.MaxServices {
		return ErrTooManyServices
	}

	services := make(map[string]*ledgerService, len(doc.Services))
	stickyTotal := 0
	for _, item := range doc.Services {
		if isBlank(item.Name) {
			return ErrBadSnapshot
		}
		if _, exists := services[item.Name]; exists {
			return ErrBadSnapshot
		}
		if len(item.Revisions) == 0 {
			return ErrBadSnapshot
		}
		if len(item.Revisions) > l.cfg.MaxRevisions {
			return ErrTooManyRevisions
		}

		weights := make(map[string]int, len(item.Revisions))
		sum := 0
		for _, revision := range item.Revisions {
			if isBlank(revision.Name) {
				return ErrBadSnapshot
			}
			if _, exists := weights[revision.Name]; exists {
				return ErrBadSnapshot
			}
			if revision.Weight < 0 || revision.Weight > WeightTotal {
				return ErrBadSnapshot
			}
			if revision.Weight > WeightTotal-sum {
				return ErrBadSnapshot
			}
			weights[revision.Name] = revision.Weight
			sum += revision.Weight
		}

		counts := make(map[string]OutcomeCounts, len(item.Counts))
		for revision, value := range item.Counts {
			if _, exists := weights[revision]; !exists {
				return ErrBadSnapshot
			}
			if value.Success < 0 || value.Failure < 0 {
				return ErrBadSnapshot
			}
			counts[revision] = value
		}

		sessions := make(map[string]StickySession, len(item.Sessions))
		for _, session := range item.Sessions {
			if isBlank(session.Key) {
				return ErrBadSnapshot
			}
			if len(session.Key) > l.cfg.MaxKeyLen {
				return ErrKeyTooLong
			}
			if _, exists := sessions[session.Key]; exists {
				return ErrBadSnapshot
			}
			if _, exists := weights[session.Revision]; !exists {
				return ErrBadSnapshot
			}
			sessions[session.Key] = session
			stickyTotal++
			if stickyTotal > l.cfg.MaxStickyKeys {
				return ErrNoCapacity
			}
		}

		services[item.Name] = &ledgerService{
			weights:  weights,
			counts:   counts,
			sessions: sessions,
		}
	}

	l.mu.Lock()
	l.services = services
	l.stickyTotal = stickyTotal
	l.mu.Unlock()
	return nil
}

func (l *IngressCanaryLedger) expiryLocked() int64 {
	const maxInt64 = int64(^uint64(0) >> 1)
	ttl := l.cfg.SessionTTL
	if ttl > 0 && l.now > maxInt64-ttl {
		return maxInt64
	}
	return l.now + ttl
}

func (l *IngressCanaryLedger) expireSessionsThroughLocked(now int64) int {
	removed := 0
	for _, svc := range l.services {
		for key, session := range svc.sessions {
			if session.Expires <= now {
				delete(svc.sessions, key)
				removed++
			}
		}
	}
	l.stickyTotal -= removed
	return removed
}

func chooseRevision(service string, weights map[string]int, key string) (string, int, error) {
	total := 0
	for _, weight := range weights {
		if weight > 0 {
			total += weight
		}
	}
	if total == 0 {
		return "", 0, ErrNoCapacity
	}

	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(service))
	_, _ = hasher.Write([]byte{0})
	_, _ = hasher.Write([]byte(key))
	bucket := int(hasher.Sum64() % uint64(total))

	names := sortedWeightNames(weights)
	cursor := 0
	for _, name := range names {
		weight := weights[name]
		if weight <= 0 {
			continue
		}
		cursor += weight
		if bucket < cursor {
			return name, weight, nil
		}
	}
	return "", 0, ErrNoCapacity
}

func sortedWeightNames(weights map[string]int) []string {
	names := make([]string, 0, len(weights))
	for name := range weights {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedSessionKeys(sessions map[string]StickySession) []string {
	keys := make([]string, 0, len(sessions))
	for key := range sessions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedServiceNames(services map[string]*ledgerService) []string {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}
