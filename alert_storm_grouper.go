package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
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

// groupState is the internal, fully tracked state of one aggregated group.
type groupState struct {
	ID             string
	Fingerprint    string
	Generation     int
	Service        string
	Type           string
	Labels         map[string]string
	Parent         string
	Count          int
	FirstAt        int64
	LastAt         int64
	State          string
	Suppressed     bool
	SuppressReason string
	SuppressUntil  int64
	SummarySent    bool
	RecoverySent   bool
}

type snapshotPayload struct {
	Version     int            `json:"version"`
	Policy      Policy         `json:"policy"`
	Generations map[string]int `json:"generations"`
	Groups      []*groupState  `json:"groups"`
}

// AlertStormGrouper aggregates alerts before they reach notification channels.
type AlertStormGrouper struct {
	mu          sync.Mutex
	policy      Policy
	groups      map[string]*groupState
	active      map[string]*groupState
	generations map[string]int
}

// NewAlertStormGrouper returns an empty grouper.
func NewAlertStormGrouper() *AlertStormGrouper {
	g := &AlertStormGrouper{
		groups:      make(map[string]*groupState),
		active:      make(map[string]*groupState),
		generations: make(map[string]int),
	}
	g.policy = Policy{
		WindowMs:          1000,
		MaxGroups:         DefaultMaxGroups,
		MaxAlertsPerGroup: DefaultMaxAlertsPerGroup,
		MaxLabels:         DefaultMaxLabels,
	}
	return g
}

// SetPolicy replaces the aggregation policy.
func (g *AlertStormGrouper) SetPolicy(policy Policy) error {
	if policy.WindowMs <= 0 || policy.MaxGroups < 0 ||
		policy.MaxAlertsPerGroup < 0 || policy.MaxLabels < 0 {
		return ErrInvalidPolicy
	}
	if policy.MaxGroups == 0 {
		policy.MaxGroups = DefaultMaxGroups
	}
	if policy.MaxAlertsPerGroup == 0 {
		policy.MaxAlertsPerGroup = DefaultMaxAlertsPerGroup
	}
	if policy.MaxLabels == 0 {
		policy.MaxLabels = DefaultMaxLabels
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.policy = policy
	return nil
}

func fingerprintOf(service, alertType string, labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var builder strings.Builder
	builder.Grow(len(service) + len(alertType) + len(keys)*8)
	builder.WriteString("service=")
	builder.WriteString(service)
	builder.WriteString("|type=")
	builder.WriteString(alertType)
	for _, key := range keys {
		builder.WriteString("|")
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(labels[key])
	}
	return builder.String()
}

func groupIDFor(fingerprint string, generation int) string {
	sum := sha256.Sum256([]byte(fingerprint))
	return hex.EncodeToString(sum[:16]) + "-g" + strconvItoa(generation)
}

func strconvItoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	pos := len(digits)
	for value > 0 {
		pos--
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		pos--
		digits[pos] = '-'
	}
	return string(digits[pos:])
}

func cloneLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return map[string]string{}
	}
	cloned := make(map[string]string, len(labels))
	for key, value := range labels {
		cloned[key] = value
	}
	return cloned
}

// Ingest adds one alert to its group and returns the resulting group.
func (g *AlertStormGrouper) Ingest(alert Alert) (Group, error) {
	service := strings.TrimSpace(alert.Service)
	alertType := strings.TrimSpace(alert.Type)
	if service == "" || alertType == "" || alert.At < 0 {
		return Group{}, ErrInvalidAlert
	}

	labels := cloneLabels(alert.Labels)
	for key, value := range labels {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return Group{}, ErrInvalidLabels
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if len(labels) > g.policy.MaxLabels {
		return Group{}, ErrLimitExceeded
	}

	fingerprint := fingerprintOf(service, alertType, labels)
	activeGroup := g.active[fingerprint]

	if activeGroup != nil {
		if activeGroup.State == GroupOpen && alert.At-activeGroup.FirstAt <= g.policy.WindowMs {
			if activeGroup.Count >= g.policy.MaxAlertsPerGroup {
				return Group{}, ErrLimitExceeded
			}
			activeGroup.Count++
			if alert.At > activeGroup.LastAt {
				activeGroup.LastAt = alert.At
			}
			return activeGroup.toPublic(), nil
		}
		// Window elapsed or group resolved: retire the old generation.
		delete(g.active, fingerprint)
		activeGroup = nil
	}

	if len(g.groups) >= g.policy.MaxGroups {
		return Group{}, ErrLimitExceeded
	}

	generation := g.generations[fingerprint] + 1
	g.generations[fingerprint] = generation
	id := groupIDFor(fingerprint, generation)
	newGroup := &groupState{
		ID:          id,
		Fingerprint: fingerprint,
		Generation:  generation,
		Service:     service,
		Type:        alertType,
		Labels:      labels,
		Parent:      strings.TrimSpace(alert.Parent),
		Count:       1,
		FirstAt:     alert.At,
		LastAt:      alert.At,
		State:       GroupOpen,
	}
	g.groups[id] = newGroup
	g.active[fingerprint] = newGroup
	return newGroup.toPublic(), nil
}

func (state *groupState) toPublic() Group {
	suppressed := state.Suppressed
	return Group{
		ID:            state.ID,
		Service:       state.Service,
		Type:          state.Type,
		Labels:        cloneLabels(state.Labels),
		Count:         state.Count,
		FirstAt:       state.FirstAt,
		LastAt:        state.LastAt,
		State:         state.State,
		Suppressed:    suppressed,
		SuppressUntil: state.SuppressUntil,
		Notified:      state.SummarySent || state.RecoverySent,
	}
}

// Group returns one group by identifier.
func (g *AlertStormGrouper) Group(id string) (Group, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.groups[id]
	if !ok {
		return Group{}, ErrUnknownGroup
	}
	return state.toPublic(), nil
}

// Suppress suppresses notifications of one group until the given time.
func (g *AlertStormGrouper) Suppress(id, reason string, until int64) error {
	if strings.TrimSpace(reason) == "" || until <= 0 {
		return ErrInvalidSuppress
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.groups[id]
	if !ok {
		return ErrUnknownGroup
	}
	state.Suppressed = true
	state.SuppressReason = strings.TrimSpace(reason)
	state.SuppressUntil = until
	return nil
}

// Resolve marks one group as resolved.
func (g *AlertStormGrouper) Resolve(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.groups[id]
	if !ok {
		return ErrUnknownGroup
	}
	state.State = GroupResolved
	return nil
}

func (g *AlertStormGrouper) manuallySuppressed(state *groupState, at int64) bool {
	if !state.Suppressed {
		return false
	}
	if at >= state.SuppressUntil {
		state.Suppressed = false
		state.SuppressUntil = 0
		state.SuppressReason = ""
		return false
	}
	return true
}

func (g *AlertStormGrouper) blockedByParent(state *groupState) bool {
	if state.Parent == "" {
		return false
	}
	parent, ok := g.groups[state.Parent]
	if !ok {
		return false
	}
	return parent.State != GroupResolved
}

// Flush releases notifications for groups that are due at the given time.
func (g *AlertStormGrouper) Flush(at int64) ([]Notification, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	due := make([]*groupState, 0, len(g.groups))
	for _, state := range g.groups {
		if g.manuallySuppressed(state, at) {
			continue
		}
		if g.blockedByParent(state) {
			continue
		}
		if state.State == GroupResolved {
			if !state.RecoverySent {
				due = append(due, state)
			}
			continue
		}
		if at-state.FirstAt >= g.policy.WindowMs && !state.SummarySent {
			due = append(due, state)
		}
	}

	sort.Slice(due, func(i, j int) bool {
		if due[i].FirstAt != due[j].FirstAt {
			return due[i].FirstAt < due[j].FirstAt
		}
		return due[i].ID < due[j].ID
	})

	notifications := make([]Notification, 0, len(due))
	for _, state := range due {
		if state.State == GroupResolved {
			state.RecoverySent = true
			notifications = append(notifications, Notification{
				GroupID: state.ID,
				Kind:    NotifyRecovery,
				Count:   state.Count,
				At:      at,
			})
		} else {
			state.SummarySent = true
			notifications = append(notifications, Notification{
				GroupID: state.ID,
				Kind:    NotifySummary,
				Count:   state.Count,
				At:      at,
			})
		}
	}
	return notifications, nil
}

// Groups lists all group identifiers in ascending order.
func (g *AlertStormGrouper) Groups() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]string, 0, len(g.groups))
	for id := range g.groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Snapshot serialises the whole grouper state.
func (g *AlertStormGrouper) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{
		Version:     1,
		Policy:      g.policy,
		Generations: make(map[string]int, len(g.generations)),
		Groups:      make([]*groupState, 0, len(g.groups)),
	}
	for fingerprint, generation := range g.generations {
		payload.Generations[fingerprint] = generation
	}
	for _, state := range g.groups {
		copied := *state
		copied.Labels = cloneLabels(state.Labels)
		payload.Groups = append(payload.Groups, &copied)
	}
	return json.Marshal(&payload)
}

// Restore replaces the whole grouper state from a snapshot payload.
func (g *AlertStormGrouper) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 || payload.Policy.WindowMs <= 0 ||
		payload.Policy.MaxGroups <= 0 || payload.Policy.MaxAlertsPerGroup <= 0 ||
		payload.Policy.MaxLabels <= 0 {
		return ErrBadSnapshot
	}

	groups := make(map[string]*groupState, len(payload.Groups))
	active := make(map[string]*groupState, len(payload.Groups))
	for _, state := range payload.Groups {
		if state == nil || strings.TrimSpace(state.ID) == "" ||
			strings.TrimSpace(state.Fingerprint) == "" {
			return ErrBadSnapshot
		}
		if _, exists := groups[state.ID]; exists {
			return ErrBadSnapshot
		}
		if state.Labels == nil {
			state.Labels = map[string]string{}
		}
		groups[state.ID] = state
		if state.State == GroupOpen {
			active[state.Fingerprint] = state
		}
	}

	generations := make(map[string]int, len(payload.Generations))
	for fingerprint, generation := range payload.Generations {
		generations[fingerprint] = generation
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.policy = payload.Policy
	g.groups = groups
	g.active = active
	g.generations = generations
	return nil
}
