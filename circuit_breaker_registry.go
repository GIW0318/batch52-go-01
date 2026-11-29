package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidDep     = errors.New("invalid dependency name")
	ErrInvalidConfig  = errors.New("invalid breaker configuration")
	ErrDuplicateDep   = errors.New("dependency already registered")
	ErrUnknownDep     = errors.New("dependency not registered")
	ErrCircuitOpen    = errors.New("circuit is open")
	ErrProbeExhausted = errors.New("half-open probe quota exhausted")
	ErrInvalidTicket  = errors.New("unknown ticket")
	ErrTicketUsed     = errors.New("ticket already used")
	ErrTicketExpired  = errors.New("ticket expired")
	ErrStaleTicket    = errors.New("ticket belongs to a stale state")
	ErrInvalidKind    = errors.New("failure kind is blank")
	ErrInvalidReason  = errors.New("trip reason is blank")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// State is one breaker state.
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

// Config carries the per-dependency breaker settings.
type Config struct {
	WindowSize        int
	MinRequests       int
	FailureRatio      float64
	OpenBackoff       time.Duration
	HalfOpenProbes    int
	HalfOpenSuccesses int
	TicketTTL         time.Duration
	IgnoredKinds      []string
}

// Ticket is a single admitted call.
type Ticket struct {
	ID        string
	Dep       string
	ExpiresAt time.Time
	HalfOpen  bool
}

// Stats reports registry counters.
type Stats struct {
	Deps      int
	Issued    int64
	Successes int64
	Failures  int64
	Ignored   int64
	Rejected  int64
	Trips     int64
}

type breaker struct {
	cfg Config

	state      State
	window     []bool
	openUntil  time.Time
	tripCount  int
	generation uint64

	halfOpenAdmitted  int
	halfOpenSuccesses int
	halfOpenInFlight  int
}

type ticketRecord struct {
	ticket     Ticket
	used       bool
	expired    bool
	generation uint64
}

// CircuitBreakerRegistry owns the breaker state of several dependencies.
type CircuitBreakerRegistry struct {
	mu sync.Mutex

	now        time.Time
	deps       map[string]*breaker
	tickets    map[string]*ticketRecord
	nextTicket uint64
	stats      Stats
}

func NewCircuitBreakerRegistry() *CircuitBreakerRegistry {
	return &CircuitBreakerRegistry{
		deps:       make(map[string]*breaker),
		tickets:    make(map[string]*ticketRecord),
		nextTicket: 1,
	}
}

func (r *CircuitBreakerRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
}

func (r *CircuitBreakerRegistry) Register(dep string, cfg Config) error {
	if strings.TrimSpace(dep) == "" {
		return ErrInvalidDep
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.deps[dep]; exists {
		return ErrDuplicateDep
	}
	if !validConfig(cfg) {
		return ErrInvalidConfig
	}

	cfgCopy := cfg
	cfgCopy.IgnoredKinds = append([]string(nil), cfg.IgnoredKinds...)
	r.deps[dep] = &breaker{
		cfg:   cfgCopy,
		state: StateClosed,
	}
	r.stats.Deps = len(r.deps)
	return nil
}

func (r *CircuitBreakerRegistry) Allow(dep string, at time.Time) (Ticket, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.deps[dep]
	if !ok {
		return Ticket{}, ErrUnknownDep
	}
	r.advanceLocked(b, at)

	switch b.state {
	case StateOpen:
		r.stats.Rejected++
		return Ticket{}, ErrCircuitOpen
	case StateHalfOpen:
		if b.halfOpenAdmitted >= b.cfg.HalfOpenProbes {
			r.stats.Rejected++
			return Ticket{}, ErrProbeExhausted
		}
	}

	ticket := Ticket{
		Dep:       dep,
		ExpiresAt: at.Add(b.cfg.TicketTTL),
		HalfOpen:  b.state == StateHalfOpen,
	}
	for {
		r.nextTicket++
		if r.nextTicket == 0 {
			r.nextTicket = 1
		}
		ticket.ID = dep + "-" + strconv.FormatUint(r.nextTicket, 10)
		if _, exists := r.tickets[ticket.ID]; !exists {
			break
		}
	}
	record := &ticketRecord{
		ticket:     ticket,
		generation: b.generation,
	}
	r.tickets[ticket.ID] = record
	if ticket.HalfOpen {
		b.halfOpenAdmitted++
		b.halfOpenInFlight++
	}
	r.stats.Issued++
	return ticket, nil
}

func (r *CircuitBreakerRegistry) Success(ticket string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	record, b, now, err := r.consumeLocked(ticket)
	if err != nil {
		return err
	}
	r.stats.Successes++

	switch b.state {
	case StateClosed:
		r.appendResultLocked(b, false)
		r.maybeOpenLocked(b, now)
	case StateHalfOpen:
		if b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}
		b.halfOpenSuccesses++
		if b.halfOpenSuccesses >= b.cfg.HalfOpenSuccesses {
			r.closeLocked(b)
		}
	default:
		record.used = true
		return ErrStaleTicket
	}
	return nil
}

func (r *CircuitBreakerRegistry) Failure(ticket string, kind string) error {
	if strings.TrimSpace(kind) == "" {
		return ErrInvalidKind
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	_, b, now, err := r.consumeLocked(ticket)
	if err != nil {
		return err
	}

	if b.ignored(kind) {
		r.stats.Ignored++
		if b.state == StateHalfOpen && b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}
		return nil
	}

	r.stats.Failures++
	if b.state == StateHalfOpen {
		if b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}
		r.openLocked(b, now)
		return nil
	}

	r.appendResultLocked(b, true)
	r.maybeOpenLocked(b, now)
	return nil
}

func (r *CircuitBreakerRegistry) State(dep string, at time.Time) (State, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.deps[dep]
	if !ok {
		return "", ErrUnknownDep
	}
	r.advanceLocked(b, at)
	return b.state, nil
}

func (r *CircuitBreakerRegistry) Trip(dep, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.deps[dep]
	if !ok {
		return ErrUnknownDep
	}
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	r.openLocked(b, r.currentTimeLocked())
	return nil
}

func (r *CircuitBreakerRegistry) Reset(dep string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.deps[dep]
	if !ok {
		return ErrUnknownDep
	}
	b.state = StateClosed
	b.window = nil
	b.openUntil = time.Time{}
	b.tripCount = 0
	b.halfOpenAdmitted = 0
	b.halfOpenSuccesses = 0
	b.halfOpenInFlight = 0
	b.generation++
	return nil
}

func (r *CircuitBreakerRegistry) HalfOpenQuota(dep string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.deps[dep]
	if !ok {
		return 0, ErrUnknownDep
	}
	r.advanceLocked(b, r.currentTimeLocked())
	if b.state != StateHalfOpen {
		return 0, nil
	}
	remaining := b.cfg.HalfOpenProbes - b.halfOpenAdmitted
	if remaining < 0 {
		remaining = 0
	}
	return remaining, nil
}

func (r *CircuitBreakerRegistry) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()

	stats := r.stats
	stats.Deps = len(r.deps)
	return stats
}

func validConfig(cfg Config) bool {
	return cfg.WindowSize >= 1 &&
		cfg.MinRequests >= 1 &&
		cfg.MinRequests <= cfg.WindowSize &&
		cfg.FailureRatio > 0 &&
		cfg.FailureRatio <= 1 &&
		!math.IsNaN(cfg.FailureRatio) &&
		cfg.OpenBackoff > 0 &&
		cfg.TicketTTL > 0 &&
		cfg.HalfOpenProbes >= 1 &&
		cfg.HalfOpenSuccesses >= 1 &&
		cfg.HalfOpenSuccesses <= cfg.HalfOpenProbes
}

func (r *CircuitBreakerRegistry) currentTimeLocked() time.Time {
	if r.now.IsZero() {
		return time.Now()
	}
	return r.now
}

func (r *CircuitBreakerRegistry) advanceLocked(b *breaker, at time.Time) {
	if b.state != StateOpen || at.Before(b.openUntil) {
		return
	}
	b.state = StateHalfOpen
	b.openUntil = time.Time{}
	b.generation++
	b.halfOpenAdmitted = 0
	b.halfOpenSuccesses = 0
	b.halfOpenInFlight = 0
}

func (r *CircuitBreakerRegistry) consumeLocked(ticket string) (*ticketRecord, *breaker, time.Time, error) {
	record, ok := r.tickets[ticket]
	if !ok {
		return nil, nil, time.Time{}, ErrInvalidTicket
	}
	if record.used {
		return nil, nil, time.Time{}, ErrTicketUsed
	}

	now := r.currentTimeLocked()
	if record.expired || !now.Before(record.ticket.ExpiresAt) {
		record.expired = true
		return nil, nil, time.Time{}, ErrTicketExpired
	}

	b := r.deps[record.ticket.Dep]
	if b == nil {
		record.used = true
		return nil, nil, time.Time{}, ErrStaleTicket
	}

	validState := (!record.ticket.HalfOpen && b.state == StateClosed) ||
		(record.ticket.HalfOpen && b.state == StateHalfOpen)
	if record.generation != b.generation || !validState {
		record.used = true
		return nil, nil, time.Time{}, ErrStaleTicket
	}

	record.used = true
	return record, b, now, nil
}

func (b *breaker) ignored(kind string) bool {
	for _, ignored := range b.cfg.IgnoredKinds {
		if ignored == kind {
			return true
		}
	}
	return false
}

func (r *CircuitBreakerRegistry) appendResultLocked(b *breaker, failed bool) {
	b.window = append(b.window, failed)
	if len(b.window) <= b.cfg.WindowSize {
		return
	}
	overflow := len(b.window) - b.cfg.WindowSize
	copy(b.window, b.window[overflow:])
	b.window = b.window[:b.cfg.WindowSize]
}

func (r *CircuitBreakerRegistry) maybeOpenLocked(b *breaker, now time.Time) {
	if b.state != StateClosed || len(b.window) < b.cfg.MinRequests {
		return
	}
	failures := 0
	for _, failed := range b.window {
		if failed {
			failures++
		}
	}
	ratio := float64(failures) / float64(len(b.window))
	if ratio >= b.cfg.FailureRatio {
		r.openLocked(b, now)
	}
}

func (r *CircuitBreakerRegistry) openLocked(b *breaker, now time.Time) {
	b.tripCount++
	if b.tripCount < 1 {
		b.tripCount = 1
	}
	b.state = StateOpen
	b.openUntil = now.Add(backoffFor(b.cfg.OpenBackoff, b.tripCount))
	b.generation++
	b.halfOpenAdmitted = 0
	b.halfOpenSuccesses = 0
	b.halfOpenInFlight = 0
	r.stats.Trips++
}

func (r *CircuitBreakerRegistry) closeLocked(b *breaker) {
	b.state = StateClosed
	b.window = nil
	b.openUntil = time.Time{}
	b.halfOpenAdmitted = 0
	b.halfOpenSuccesses = 0
	b.halfOpenInFlight = 0
	b.generation++
}

func backoffFor(base time.Duration, trips int) time.Duration {
	if trips <= 1 {
		return base
	}
	maxDuration := time.Duration(1<<63 - 1)
	multiplier := time.Duration(trips)
	if base > maxDuration/multiplier {
		return maxDuration
	}
	return base * multiplier
}

const snapshotVersion = 1

type snapshotData struct {
	Version    int              `json:"version"`
	Now        time.Time        `json:"now"`
	NextTicket uint64           `json:"next_ticket"`
	Stats      Stats            `json:"stats"`
	Deps       []snapshotDep    `json:"deps"`
	Tickets    []snapshotTicket `json:"tickets"`
}

type snapshotDep struct {
	Name              string    `json:"name"`
	Config            Config    `json:"config"`
	State             State     `json:"state"`
	Window            []bool    `json:"window"`
	OpenUntil         time.Time `json:"open_until"`
	TripCount         int       `json:"trip_count"`
	Generation        uint64    `json:"generation"`
	HalfOpenAdmitted  int       `json:"half_open_admitted"`
	HalfOpenSuccesses int       `json:"half_open_successes"`
	HalfOpenInFlight  int       `json:"half_open_in_flight"`
}

type snapshotTicket struct {
	ID         string    `json:"id"`
	Dep        string    `json:"dep"`
	ExpiresAt  time.Time `json:"expires_at"`
	HalfOpen   bool      `json:"half_open"`
	Used       bool      `json:"used"`
	Expired    bool      `json:"expired"`
	Generation uint64    `json:"generation"`
}

func (r *CircuitBreakerRegistry) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	names := make([]string, 0, len(r.deps))
	for dep := range r.deps {
		names = append(names, dep)
	}
	sort.Strings(names)

	data := snapshotData{
		Version:    snapshotVersion,
		Now:        r.now,
		NextTicket: r.nextTicket,
		Stats:      r.stats,
		Deps:       make([]snapshotDep, 0, len(names)),
		Tickets:    make([]snapshotTicket, 0, len(r.tickets)),
	}
	data.Stats.Deps = len(r.deps)
	for _, dep := range names {
		b := r.deps[dep]
		cfg := b.cfg
		cfg.IgnoredKinds = append([]string(nil), b.cfg.IgnoredKinds...)
		data.Deps = append(data.Deps, snapshotDep{
			Name:              dep,
			Config:            cfg,
			State:             b.state,
			Window:            append([]bool(nil), b.window...),
			OpenUntil:         b.openUntil,
			TripCount:         b.tripCount,
			Generation:        b.generation,
			HalfOpenAdmitted:  b.halfOpenAdmitted,
			HalfOpenSuccesses: b.halfOpenSuccesses,
			HalfOpenInFlight:  b.halfOpenInFlight,
		})
	}

	ids := make([]string, 0, len(r.tickets))
	for id := range r.tickets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		record := r.tickets[id]
		data.Tickets = append(data.Tickets, snapshotTicket{
			ID:         record.ticket.ID,
			Dep:        record.ticket.Dep,
			ExpiresAt:  record.ticket.ExpiresAt,
			HalfOpen:   record.ticket.HalfOpen,
			Used:       record.used,
			Expired:    record.expired,
			Generation: record.generation,
		})
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func (r *CircuitBreakerRegistry) Restore(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.NextTicket == 0 || !validStats(snapshot.Stats) {
		return ErrBadSnapshot
	}

	deps := make(map[string]*breaker, len(snapshot.Deps))
	for _, dep := range snapshot.Deps {
		if strings.TrimSpace(dep.Name) == "" || !validConfig(dep.Config) {
			return ErrBadSnapshot
		}
		if _, exists := deps[dep.Name]; exists {
			return ErrBadSnapshot
		}
		if !validSnapshotState(dep) {
			return ErrBadSnapshot
		}
		cfg := dep.Config
		cfg.IgnoredKinds = append([]string(nil), dep.Config.IgnoredKinds...)
		deps[dep.Name] = &breaker{
			cfg:               cfg,
			state:             dep.State,
			window:            append([]bool(nil), dep.Window...),
			openUntil:         dep.OpenUntil,
			tripCount:         dep.TripCount,
			generation:        dep.Generation,
			halfOpenAdmitted:  dep.HalfOpenAdmitted,
			halfOpenSuccesses: dep.HalfOpenSuccesses,
			halfOpenInFlight:  dep.HalfOpenInFlight,
		}
	}

	tickets := make(map[string]*ticketRecord, len(snapshot.Tickets))
	for _, ticket := range snapshot.Tickets {
		if ticket.ID == "" || ticket.ExpiresAt.IsZero() {
			return ErrBadSnapshot
		}
		if _, exists := tickets[ticket.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := deps[ticket.Dep]; !exists {
			return ErrBadSnapshot
		}
		tickets[ticket.ID] = &ticketRecord{
			ticket: Ticket{
				ID:        ticket.ID,
				Dep:       ticket.Dep,
				ExpiresAt: ticket.ExpiresAt,
				HalfOpen:  ticket.HalfOpen,
			},
			used:       ticket.Used,
			expired:    ticket.Expired,
			generation: ticket.Generation,
		}
	}

	stats := snapshot.Stats
	stats.Deps = len(deps)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = snapshot.Now
	r.deps = deps
	r.tickets = tickets
	r.nextTicket = snapshot.NextTicket
	r.stats = stats
	return nil
}

func validStats(stats Stats) bool {
	return stats.Deps >= 0 &&
		stats.Issued >= 0 &&
		stats.Successes >= 0 &&
		stats.Failures >= 0 &&
		stats.Ignored >= 0 &&
		stats.Rejected >= 0 &&
		stats.Trips >= 0
}

func validSnapshotState(dep snapshotDep) bool {
	if dep.TripCount < 0 || len(dep.Window) > dep.Config.WindowSize {
		return false
	}
	if dep.HalfOpenAdmitted < 0 || dep.HalfOpenAdmitted > dep.Config.HalfOpenProbes {
		return false
	}
	if dep.HalfOpenSuccesses < 0 || dep.HalfOpenSuccesses > dep.Config.HalfOpenSuccesses {
		return false
	}
	if dep.HalfOpenInFlight < 0 || dep.HalfOpenInFlight > dep.HalfOpenAdmitted {
		return false
	}

	switch dep.State {
	case StateClosed:
		return dep.OpenUntil.IsZero()
	case StateOpen:
		return !dep.OpenUntil.IsZero()
	case StateHalfOpen:
		return dep.OpenUntil.IsZero()
	default:
		return false
	}
}
