package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// RetryBudgetLedger accounts retry budgets per route and per caller.
type RetryBudgetLedger struct {
}

// NewRetryBudgetLedger returns an empty ledger.
func NewRetryBudgetLedger() *RetryBudgetLedger {
	return &RetryBudgetLedger{}
}

// Register declares one route.
func (l *RetryBudgetLedger) Register(route RouteSpec) error {
	return errNotImplemented
}

// Allow admits one first attempt and reports whether retries remain possible.
func (l *RetryBudgetLedger) Allow(route, caller string, at int64) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Record accounts one outcome against the route and caller.
func (l *RetryBudgetLedger) Record(route, caller string, outcome Outcome) error {
	return errNotImplemented
}

// Refill raises the route bucket to the given watermark.
func (l *RetryBudgetLedger) Refill(route string, tokens int) error {
	return errNotImplemented
}

// ResetCaller restores the caller bucket to its initial value.
func (l *RetryBudgetLedger) ResetCaller(route, caller string) error {
	return errNotImplemented
}

// Budget returns the current budget view of one caller on one route.
func (l *RetryBudgetLedger) Budget(route, caller string) (Budget, error) {
	return Budget{}, errNotImplemented
}

// SetPolicy replaces the policy of one route.
func (l *RetryBudgetLedger) SetPolicy(route string, policy Policy) error {
	return errNotImplemented
}

// Routes lists registered routes in ascending order.
func (l *RetryBudgetLedger) Routes() []string {
	return nil
}

// Snapshot serialises the whole ledger.
func (l *RetryBudgetLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger from a snapshot payload.
func (l *RetryBudgetLedger) Restore(data []byte) error {
	return errNotImplemented
}
