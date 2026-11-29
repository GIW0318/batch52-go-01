package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidAlert    = errors.New("invalid alert")
	ErrInvalidLabels   = errors.New("invalid labels")
	ErrUnknownGroup    = errors.New("unknown group")
	ErrInvalidPolicy   = errors.New("invalid policy")
	ErrInvalidSuppress = errors.New("invalid suppression")
	ErrLimitExceeded   = errors.New("limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	GroupOpen     = "open"
	GroupResolved = "resolved"

	NotifySummary  = "summary"
	NotifyRecovery = "recovery"

	DefaultMaxGroups         = 64
	DefaultMaxAlertsPerGroup = 32
	DefaultMaxLabels         = 8
)

// Alert is one incoming alert before grouping.
type Alert struct {
	Service string
	Type    string
	Labels  map[string]string
	Parent  string
	At      int64
}

// Group is one aggregated alert group.
type Group struct {
	ID            string
	Service       string
	Type          string
	Labels        map[string]string
	Count         int
	FirstAt       int64
	LastAt        int64
	State         string
	Suppressed    bool
	SuppressUntil int64
	Notified      bool
}

// Policy controls window length and hard limits.
type Policy struct {
	WindowMs          int64
	MaxGroups         int
	MaxAlertsPerGroup int
	MaxLabels         int
}

// Notification is one message released by Flush.
type Notification struct {
	GroupID string
	Kind    string
	Count   int
	At      int64
	Reason  string
}

// AlertStormGrouper aggregates alerts before they reach notification channels.
type AlertStormGrouper struct {
}

// NewAlertStormGrouper returns an empty grouper.
func NewAlertStormGrouper() *AlertStormGrouper {
	return &AlertStormGrouper{}
}

// Ingest adds one alert to its group and returns the resulting group.
func (g *AlertStormGrouper) Ingest(alert Alert) (Group, error) {
	return Group{}, errNotImplemented
}

// Group returns one group by identifier.
func (g *AlertStormGrouper) Group(id string) (Group, error) {
	return Group{}, errNotImplemented
}

// Suppress suppresses notifications of one group until the given time.
func (g *AlertStormGrouper) Suppress(id, reason string, until int64) error {
	return errNotImplemented
}

// Resolve marks one group as resolved.
func (g *AlertStormGrouper) Resolve(id string) error {
	return errNotImplemented
}

// Flush releases notifications for groups that are due at the given time.
func (g *AlertStormGrouper) Flush(at int64) ([]Notification, error) {
	return nil, errNotImplemented
}

// SetPolicy replaces the aggregation policy.
func (g *AlertStormGrouper) SetPolicy(policy Policy) error {
	return errNotImplemented
}

// Groups lists all group identifiers in ascending order.
func (g *AlertStormGrouper) Groups() []string {
	return nil
}

// Snapshot serialises the whole grouper state.
func (g *AlertStormGrouper) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole grouper state from a snapshot payload.
func (g *AlertStormGrouper) Restore(data []byte) error {
	return errNotImplemented
}
