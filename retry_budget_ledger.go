package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidRoute    = errors.New("invalid route")
	ErrDuplicateRoute  = errors.New("duplicate route")
	ErrUnknownRoute    = errors.New("unknown route")
	ErrInvalidCaller   = errors.New("invalid caller")
	ErrInvalidPolicy   = errors.New("invalid policy")
	ErrInvalidOutcome  = errors.New("invalid outcome")
	ErrInvalidRefill   = errors.New("invalid refill amount")
	ErrBudgetExhausted = errors.New("retry budget exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeRetry   = "retry"
)

// RouteSpec declares one downstream route and its route level bucket.
type RouteSpec struct {
	Name     string
	Capacity int
	Initial  int
}

// Policy is the per route retry budget policy.
type Policy struct {
	RefillPerMs      float64
	RefillPerSuccess float64
	RetryCost        int
	CallerCapacity   int
	CallerInitial    int
}

// Decision is the answer to one admission check.
type Decision struct {
	Allowed  bool
	Degraded bool
	Tokens   int
}

// Outcome is one recorded call outcome.
type Outcome struct {
	Kind string
	At   int64
}

// Budget is the current budget view of one caller on one route.
type Budget struct {
	Route        string
	Caller       string
	RouteTokens  int
	CallerTokens int
	Degraded     int
	Retries      int
	Failures     int
}

// bucket is a token bucket whose fractional balance is only exposed floored.
type bucket struct {
	Capacity float64 `json:"capacity"`
	Tokens   float64 `json:"tokens"`
	Started  bool    `json:"started"`
	LastAt   int64   `json:"last_at"`
}

// accrue adds the continuous, policy driven refill earned up to at. Timestamps
// are caller supplied and treated as a monotonic clock: non advancing time
// never yields tokens, so downtime can neither refill nor drain the bucket.
func (b *bucket) accrue(at int64, rate float64) {
	if !b.Started {
		b.Started = true
		b.LastAt = at
		return
	}
	if at <= b.LastAt {
		return
	}
	b.Tokens = math.Min(b.Capacity, b.Tokens+float64(at-b.LastAt)*rate)
	b.LastAt = at
}

// callerState keeps one caller bucket and its monotonic counters.
type callerState struct {
	Name     string `json:"name"`
	Bucket   bucket `json:"bucket"`
	Degraded int    `json:"degraded"`
	Retries  int    `json:"retries"`
	Failures int    `json:"failures"`
}

// routeState keeps the route bucket, per caller buckets and the policy.
type routeState struct {
	Name    string                  `json:"name"`
	Spec    RouteSpec               `json:"spec"`
	Policy  Policy                  `json:"policy"`
	Bucket  bucket                  `json:"bucket"`
	Callers map[string]*callerState `json:"callers"`
}

type snapshotPayload struct {
	Version int          `json:"version"`
	Routes  []routeState `json:"routes"`
}

// RetryBudgetLedger accounts retry budgets per route and per caller.
type RetryBudgetLedger struct {
	mu     sync.Mutex
	routes map[string]*routeState
}

// NewRetryBudgetLedger returns an empty ledger.
func NewRetryBudgetLedger() *RetryBudgetLedger {
	return &RetryBudgetLedger{routes: map[string]*routeState{}}
}

func defaultPolicy() Policy {
	return Policy{RetryCost: 1}
}

func validatePolicy(p Policy) error {
	switch {
	case p.RetryCost < 1,
		p.RefillPerSuccess < 0,
		p.RefillPerMs < 0,
		math.IsNaN(p.RefillPerSuccess) || math.IsInf(p.RefillPerSuccess, 0),
		math.IsNaN(p.RefillPerMs) || math.IsInf(p.RefillPerMs, 0),
		p.CallerCapacity < 1,
		p.CallerInitial < 0,
		p.CallerInitial > p.CallerCapacity:
		return ErrInvalidPolicy
	}
	return nil
}

func validCaller(caller string) bool {
	return strings.TrimSpace(caller) != ""
}

func (l *RetryBudgetLedger) routeLocked(route string) (*routeState, error) {
	r, ok := l.routes[route]
	if !ok {
		return nil, ErrUnknownRoute
	}
	return r, nil
}

// callerLocked returns the caller state, lazily seeding the caller bucket from
// the current policy.
func (l *RetryBudgetLedger) callerLocked(r *routeState, caller string) *callerState {
	c, ok := r.Callers[caller]
	if ok {
		return c
	}
	c = &callerState{
		Name: caller,
		Bucket: bucket{
			Capacity: float64(r.Policy.CallerCapacity),
			Tokens:   float64(r.Policy.CallerInitial),
		},
	}
	r.Callers[caller] = c
	return c
}

// Register declares one route.
func (l *RetryBudgetLedger) Register(route RouteSpec) error {
	name := strings.TrimSpace(route.Name)
	if name == "" || route.Capacity <= 0 || route.Initial < 0 || route.Initial > route.Capacity {
		return ErrInvalidRoute
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.routes[name]; ok {
		return ErrDuplicateRoute
	}

	policy := defaultPolicy()
	l.routes[name] = &routeState{
		Name:   name,
		Spec:   RouteSpec{Name: name, Capacity: route.Capacity, Initial: route.Initial},
		Policy: policy,
		Bucket: bucket{
			Capacity: float64(route.Capacity),
			Tokens:   float64(route.Initial),
		},
		Callers: map[string]*callerState{},
	}
	return nil
}

// Allow admits one first attempt and reports whether retries remain possible.
// First attempts are always allowed and never consume retry budget.
func (l *RetryBudgetLedger) Allow(route, caller string, at int64) (Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return Decision{}, err
	}
	if !validCaller(caller) {
		return Decision{}, ErrInvalidCaller
	}

	c := l.callerLocked(r, caller)
	r.Bucket.accrue(at, r.Policy.RefillPerMs)
	c.Bucket.accrue(at, r.Policy.RefillPerMs)

	routeTokens := int(math.Floor(r.Bucket.Tokens))
	callerTokens := int(math.Floor(c.Bucket.Tokens))
	available := routeTokens
	if callerTokens < available {
		available = callerTokens
	}
	degraded := available < r.Policy.RetryCost
	if degraded {
		c.Degraded++
	}
	return Decision{Allowed: true, Degraded: degraded, Tokens: available}, nil
}

// Record accounts one outcome against the route and caller.
func (l *RetryBudgetLedger) Record(route, caller string, outcome Outcome) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return err
	}
	if !validCaller(caller) {
		return ErrInvalidCaller
	}
	c := l.callerLocked(r, caller)

	switch outcome.Kind {
	case OutcomeRetry:
		r.Bucket.accrue(outcome.At, r.Policy.RefillPerMs)
		c.Bucket.accrue(outcome.At, r.Policy.RefillPerMs)

		cost := float64(r.Policy.RetryCost)
		if r.Bucket.Tokens < cost || c.Bucket.Tokens < cost {
			return ErrBudgetExhausted
		}
		r.Bucket.Tokens -= cost
		c.Bucket.Tokens -= cost
		c.Retries++
		return nil

	case OutcomeSuccess:
		r.Bucket.accrue(outcome.At, r.Policy.RefillPerMs)
		c.Bucket.accrue(outcome.At, r.Policy.RefillPerMs)

		grant := r.Policy.RefillPerSuccess
		if grant > 0 {
			r.Bucket.Tokens = math.Min(r.Bucket.Capacity, r.Bucket.Tokens+grant)
			c.Bucket.Tokens = math.Min(c.Bucket.Capacity, c.Bucket.Tokens+grant)
		}
		return nil

	case OutcomeFailure:
		c.Failures++
		return nil

	default:
		return ErrInvalidOutcome
	}
}

// Refill raises the route bucket to the given watermark.
func (l *RetryBudgetLedger) Refill(route string, tokens int) error {
	if tokens < 0 {
		return ErrInvalidRefill
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return err
	}
	if tokens == 0 {
		return nil
	}
	watermark := math.Min(float64(tokens), r.Bucket.Capacity)
	if r.Bucket.Tokens < watermark {
		r.Bucket.Tokens = watermark
	}
	return nil
}

// ResetCaller restores the caller bucket to its initial value.
func (l *RetryBudgetLedger) ResetCaller(route, caller string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return err
	}
	if !validCaller(caller) {
		return ErrInvalidCaller
	}
	c := l.callerLocked(r, caller)
	c.Bucket.Capacity = float64(r.Policy.CallerCapacity)
	c.Bucket.Tokens = float64(r.Policy.CallerInitial)
	c.Degraded = 0
	c.Retries = 0
	c.Failures = 0
	return nil
}

// Budget returns the current budget view of one caller on one route.
func (l *RetryBudgetLedger) Budget(route, caller string) (Budget, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return Budget{}, err
	}
	if !validCaller(caller) {
		return Budget{}, ErrInvalidCaller
	}
	c := l.callerLocked(r, caller)
	return Budget{
		Route:        r.Name,
		Caller:       caller,
		RouteTokens:  int(math.Floor(r.Bucket.Tokens)),
		CallerTokens: int(math.Floor(c.Bucket.Tokens)),
		Degraded:     c.Degraded,
		Retries:      c.Retries,
		Failures:     c.Failures,
	}, nil
}

// SetPolicy replaces the policy of one route.
func (l *RetryBudgetLedger) SetPolicy(route string, policy Policy) error {
	if err := validatePolicy(policy); err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	r, err := l.routeLocked(route)
	if err != nil {
		return err
	}
	r.Policy = policy
	for _, c := range r.Callers {
		c.Bucket.Capacity = float64(policy.CallerCapacity)
		if c.Bucket.Tokens > c.Bucket.Capacity {
			c.Bucket.Tokens = c.Bucket.Capacity
		}
	}
	return nil
}

// Routes lists registered routes in ascending order.
func (l *RetryBudgetLedger) Routes() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	names := make([]string, 0, len(l.routes))
	for name := range l.routes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Snapshot serialises the whole ledger.
func (l *RetryBudgetLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	routes := make([]routeState, 0, len(l.routes))
	for _, r := range l.routes {
		routes = append(routes, *r)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })
	return json.Marshal(snapshotPayload{Version: 1, Routes: routes})
}

// Restore replaces the whole ledger from a snapshot payload.
func (l *RetryBudgetLedger) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 || len(payload.Routes) == 0 {
		return ErrBadSnapshot
	}
	for _, r := range payload.Routes {
		if strings.TrimSpace(r.Name) == "" || r.Callers == nil {
			return ErrBadSnapshot
		}
	}

	routes := make(map[string]*routeState, len(payload.Routes))
	for i := range payload.Routes {
		r := payload.Routes[i]
		if _, dup := routes[r.Name]; dup {
			return ErrBadSnapshot
		}
		routes[r.Name] = &r
	}

	l.mu.Lock()
	l.routes = routes
	l.mu.Unlock()
	return nil
}
