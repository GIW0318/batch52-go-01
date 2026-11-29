package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidQuota  = errors.New("invalid quota")
	ErrQuotaExists   = errors.New("quota already defined")
	ErrQuotaNotFound = errors.New("quota not found")

	ErrInvalidScope  = errors.New("invalid scope")
	ErrScopeNotFound = errors.New("scope not found")

	ErrInvalidRequest = errors.New("invalid admission request")
	ErrExceeded       = errors.New("quota hard limit exceeded")

	ErrTicketNotFound = errors.New("ticket not found")
	ErrTicketUsed     = errors.New("ticket already closed")
	ErrOwnerNotFound  = errors.New("owner has no committed usage")

	ErrInvalidUsage = errors.New("observed usage must not be negative")
	ErrBadSnapshot  = errors.New("malformed snapshot payload")
)

const (
	ReasonExceeded = "exceeded"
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

type QuotaAdmissionLedger struct {
	cfg LedgerConfig
}

func NewQuotaAdmissionLedger(cfg LedgerConfig) *QuotaAdmissionLedger {
	return &QuotaAdmissionLedger{cfg: cfg}
}

func (l *QuotaAdmissionLedger) DefineQuota(q Quota) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) Admit(req Request) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (l *QuotaAdmissionLedger) Commit(ticket string) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) Cancel(ticket string) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) Release(owner string) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) Usage(quota string) (Usage, error) {
	return Usage{}, errNotImplemented
}

func (l *QuotaAdmissionLedger) Reconcile(observed map[string]int64) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) SetScope(scope Scope) error {
	return errNotImplemented
}

func (l *QuotaAdmissionLedger) Stats() Stats {
	return Stats{}
}

func (l *QuotaAdmissionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (l *QuotaAdmissionLedger) Restore(data []byte) error {
	return errNotImplemented
}
