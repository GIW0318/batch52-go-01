package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrNamespaceBlank  = errors.New("namespace is blank")
	ErrBudgetNameBlank = errors.New("budget name is blank")
	ErrBudgetInvalid   = errors.New("budget value is negative")
	ErrBudgetEmpty     = errors.New("either minAvailable or maxUnavailable is required")
	ErrBudgetConflict  = errors.New("minAvailable and maxUnavailable are mutually exclusive")
	ErrBudgetNotFound  = errors.New("budget not found")
	ErrPodNameBlank    = errors.New("pod name is blank")
	ErrPodNameTooLong  = errors.New("pod name exceeds the limit")
	ErrPodExists       = errors.New("pod already registered")
	ErrPodNotFound     = errors.New("pod not found")
	ErrPodLimit        = errors.New("pod limit reached")
	ErrNodeBlank       = errors.New("node name is blank")
	ErrNodeUnknown     = errors.New("node has no registered pods")
	ErrWindowInvalid   = errors.New("maintenance window is invalid")
	ErrOutsideWindow   = errors.New("eviction outside maintenance window")
	ErrBudgetBlocked   = errors.New("disruption budget would be violated")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	// MaxPodsPerBudget is the hard cap on pods tracked by one budget.
	MaxPodsPerBudget = 256

	// MaxPodNameLength bounds the size of a pod name accepted by the ledger.
	MaxPodNameLength = 253

	// MaxWindowSpan bounds the distance between a maintenance window's ends.
	MaxWindowSpan int64 = 1 << 40

	// MaxSnapshotBytes prevents an arbitrarily large restore payload.
	MaxSnapshotBytes = 8 << 20
)

// Aliases kept for callers that use the more explicit forms.
const (
	MaxPodNameLen     = MaxPodNameLength
	MaxWindowRange    = MaxWindowSpan
	MaxWindowDuration = MaxWindowSpan
)

// Decision reasons reported by Evict and Drain.
const (
	ReasonAllowed          = "allowed"
	ReasonMinAvailable     = "ready pods would drop below minAvailable"
	ReasonMaxUnavailable   = "unavailable pods would exceed maxUnavailable"
	ReasonAlreadyDisrupted = "pod already carries an eviction reservation"
	ReasonOutsideWindow    = "eviction outside maintenance window"
)

// Budget is one disruption budget definition.
type Budget struct {
	Namespace      string
	Name           string
	MinAvailable   int
	MaxUnavailable int
}

// Pod is one pod registered against a budget.
type Pod struct {
	Namespace string
	Name      string
	Pod       string
	Node      string
	Ready     bool
	Disrupted bool
}

// Decision is the outcome of a single eviction request.
type Decision struct {
	Namespace string
	Budget    string
	Pod       string
	Allowed   bool
	Reason    string
	At        int64
	Available int
	Disrupted int
}

// State is the externally visible usage of one budget.
type State struct {
	Namespace      string
	Name           string
	MinAvailable   int
	MaxUnavailable int
	Total          int
	Ready          int
	Disrupted      int
	Available      int
	HasWindow      bool
	WindowFrom     int64
	WindowTo       int64
}

type budgetKey struct {
	namespace string
	name      string
}

type budgetLedger struct {
	budget     Budget
	pods       map[string]Pod
	hasWindow  bool
	windowFrom int64
	windowTo   int64
}

// DisruptionBudgetArbiter arbitrates voluntary evictions per budget.
type DisruptionBudgetArbiter struct {
	mu      sync.RWMutex
	budgets map[budgetKey]*budgetLedger
}

func NewDisruptionBudgetArbiter() *DisruptionBudgetArbiter {
	return &DisruptionBudgetArbiter{budgets: make(map[budgetKey]*budgetLedger)}
}

func (a *DisruptionBudgetArbiter) SetBudget(namespace, name string, minAvailable int, maxUnavailable int) error {
	if isBlank(namespace) {
		return ErrNamespaceBlank
	}
	if isBlank(name) {
		return ErrBudgetNameBlank
	}
	if minAvailable < 0 || maxUnavailable < 0 {
		return ErrBudgetInvalid
	}
	if minAvailable == 0 && maxUnavailable == 0 {
		return ErrBudgetEmpty
	}
	if minAvailable != 0 && maxUnavailable != 0 {
		return ErrBudgetConflict
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.budgets == nil {
		a.budgets = make(map[budgetKey]*budgetLedger)
	}
	key := budgetKey{namespace: namespace, name: name}
	ledger, ok := a.budgets[key]
	if !ok {
		ledger = &budgetLedger{pods: make(map[string]Pod)}
		a.budgets[key] = ledger
	}
	ledger.budget = Budget{
		Namespace:      namespace,
		Name:           name,
		MinAvailable:   minAvailable,
		MaxUnavailable: maxUnavailable,
	}
	return nil
}

func (a *DisruptionBudgetArbiter) Register(namespace, name, pod string, ready bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return ErrBudgetNotFound
	}
	if isBlank(pod) {
		return ErrPodNameBlank
	}
	if len(pod) > MaxPodNameLength {
		return ErrPodNameTooLong
	}
	if _, exists := ledger.pods[pod]; exists {
		return ErrPodExists
	}
	if len(ledger.pods) >= MaxPodsPerBudget {
		return ErrPodLimit
	}
	ledger.pods[pod] = Pod{
		Namespace: namespace,
		Name:      name,
		Pod:       pod,
		Ready:     ready,
	}
	return nil
}

func (a *DisruptionBudgetArbiter) SetNode(namespace, name, pod, node string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return ErrBudgetNotFound
	}
	item, ok := ledger.pods[pod]
	if !ok {
		return ErrPodNotFound
	}
	if isBlank(node) {
		return ErrNodeBlank
	}
	item.Node = node
	ledger.pods[pod] = item
	return nil
}

func (a *DisruptionBudgetArbiter) MarkReady(namespace, name, pod string, ready bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return ErrBudgetNotFound
	}
	item, ok := ledger.pods[pod]
	if !ok {
		return ErrPodNotFound
	}
	item.Ready = ready
	ledger.pods[pod] = item
	return nil
}

func (a *DisruptionBudgetArbiter) Evict(namespace, name, pod string, at int64) (Decision, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return Decision{}, ErrBudgetNotFound
	}
	return a.evictLocked(ledger, pod, at)
}

func (a *DisruptionBudgetArbiter) Drain(node string, at int64) ([]Decision, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if isBlank(node) {
		return nil, ErrNodeUnknown
	}

	type target struct {
		namespace string
		budget    string
		pod       string
	}
	targets := make([]target, 0)
	for key, ledger := range a.budgets {
		for podName, item := range ledger.pods {
			if item.Node != node {
				continue
			}
			targets = append(targets, target{
				namespace: key.namespace,
				budget:    key.name,
				pod:       podName,
			})
		}
	}
	if len(targets) == 0 {
		return nil, ErrNodeUnknown
	}
	sort.SliceStable(targets, func(i, j int) bool {
		if targets[i].pod != targets[j].pod {
			return targets[i].pod < targets[j].pod
		}
		if targets[i].namespace != targets[j].namespace {
			return targets[i].namespace < targets[j].namespace
		}
		return targets[i].budget < targets[j].budget
	})

	decisions := make([]Decision, 0, len(targets))
	for _, item := range targets {
		ledger, ok := a.lookupLocked(item.namespace, item.budget)
		if !ok {
			continue
		}
		decision, err := a.evictLocked(ledger, item.pod, at)
		if err == nil {
			decisions = append(decisions, decision)
			continue
		}
		if errors.Is(err, ErrBudgetBlocked) || errors.Is(err, ErrOutsideWindow) {
			decisions = append(decisions, decision)
			continue
		}
		return nil, err
	}
	return decisions, nil
}

func (a *DisruptionBudgetArbiter) Window(namespace, name string, from, to int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return ErrBudgetNotFound
	}
	if !validWindow(from, to) {
		return ErrWindowInvalid
	}
	ledger.hasWindow = true
	ledger.windowFrom = from
	ledger.windowTo = to
	return nil
}

func (a *DisruptionBudgetArbiter) ClearWindow(namespace, name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return ErrBudgetNotFound
	}
	ledger.hasWindow = false
	ledger.windowFrom = 0
	ledger.windowTo = 0
	return nil
}

func (a *DisruptionBudgetArbiter) State(namespace, name string) (State, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return State{}, ErrBudgetNotFound
	}
	total, ready, available, disrupted := ledger.counts()
	return State{
		Namespace:      ledger.budget.Namespace,
		Name:           ledger.budget.Name,
		MinAvailable:   ledger.budget.MinAvailable,
		MaxUnavailable: ledger.budget.MaxUnavailable,
		Total:          total,
		Ready:          ready,
		Available:      available,
		Disrupted:      disrupted,
		HasWindow:      ledger.hasWindow,
		WindowFrom:     ledger.windowFrom,
		WindowTo:       ledger.windowTo,
	}, nil
}

func (a *DisruptionBudgetArbiter) Pods(namespace, name string) ([]Pod, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ledger, ok := a.lookupLocked(namespace, name)
	if !ok {
		return nil, ErrBudgetNotFound
	}
	pods := make([]Pod, 0, len(ledger.pods))
	for _, item := range ledger.pods {
		pods = append(pods, item)
	}
	sort.Slice(pods, func(i, j int) bool {
		return pods[i].Pod < pods[j].Pod
	})
	return pods, nil
}

type snapshotPayload struct {
	Version int              `json:"version"`
	Budgets []snapshotBudget `json:"budgets"`
}

type snapshotBudget struct {
	Namespace      string        `json:"namespace"`
	Name           string        `json:"name"`
	MinAvailable   int           `json:"minAvailable"`
	MaxUnavailable int           `json:"maxUnavailable"`
	HasWindow      bool          `json:"hasWindow"`
	WindowFrom     int64         `json:"windowFrom,omitempty"`
	WindowTo       int64         `json:"windowTo,omitempty"`
	Pods           []snapshotPod `json:"pods"`
}

type snapshotPod struct {
	Name      string `json:"name"`
	Node      string `json:"node,omitempty"`
	Ready     bool   `json:"ready"`
	Disrupted bool   `json:"disrupted"`
}

const snapshotVersion = 1

func (a *DisruptionBudgetArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Budgets: make([]snapshotBudget, 0, len(a.budgets)),
	}
	keys := make([]budgetKey, 0, len(a.budgets))
	for key := range a.budgets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].namespace != keys[j].namespace {
			return keys[i].namespace < keys[j].namespace
		}
		return keys[i].name < keys[j].name
	})
	for _, key := range keys {
		ledger := a.budgets[key]
		entry := snapshotBudget{
			Namespace:      ledger.budget.Namespace,
			Name:           ledger.budget.Name,
			MinAvailable:   ledger.budget.MinAvailable,
			MaxUnavailable: ledger.budget.MaxUnavailable,
			HasWindow:      ledger.hasWindow,
			WindowFrom:     ledger.windowFrom,
			WindowTo:       ledger.windowTo,
			Pods:           make([]snapshotPod, 0, len(ledger.pods)),
		}
		podNames := make([]string, 0, len(ledger.pods))
		for podName := range ledger.pods {
			podNames = append(podNames, podName)
		}
		sort.Strings(podNames)
		for _, podName := range podNames {
			item := ledger.pods[podName]
			entry.Pods = append(entry.Pods, snapshotPod{
				Name:      item.Pod,
				Node:      item.Node,
				Ready:     item.Ready,
				Disrupted: item.Disrupted,
			})
		}
		payload.Budgets = append(payload.Budgets, entry)
	}
	return json.Marshal(payload)
}

func (a *DisruptionBudgetArbiter) Restore(data []byte) error {
	if len(data) == 0 || len(data) > MaxSnapshotBytes {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored := make(map[budgetKey]*budgetLedger, len(payload.Budgets))
	for _, entry := range payload.Budgets {
		if validateBudgetDefinition(entry.Namespace, entry.Name, entry.MinAvailable, entry.MaxUnavailable) != nil {
			return ErrBadSnapshot
		}
		key := budgetKey{namespace: entry.Namespace, name: entry.Name}
		if _, exists := restored[key]; exists {
			return ErrBadSnapshot
		}
		ledger := &budgetLedger{
			budget: Budget{
				Namespace:      entry.Namespace,
				Name:           entry.Name,
				MinAvailable:   entry.MinAvailable,
				MaxUnavailable: entry.MaxUnavailable,
			},
			pods: make(map[string]Pod, len(entry.Pods)),
		}
		if entry.HasWindow {
			if !validWindow(entry.WindowFrom, entry.WindowTo) {
				return ErrBadSnapshot
			}
			ledger.hasWindow = true
			ledger.windowFrom = entry.WindowFrom
			ledger.windowTo = entry.WindowTo
		} else if entry.WindowFrom != 0 || entry.WindowTo != 0 {
			return ErrBadSnapshot
		}
		if len(entry.Pods) > MaxPodsPerBudget {
			return ErrBadSnapshot
		}
		for _, pod := range entry.Pods {
			if isBlank(pod.Name) || len(pod.Name) > MaxPodNameLength {
				return ErrBadSnapshot
			}
			if pod.Node != "" && isBlank(pod.Node) {
				return ErrBadSnapshot
			}
			if _, exists := ledger.pods[pod.Name]; exists {
				return ErrBadSnapshot
			}
			ledger.pods[pod.Name] = Pod{
				Namespace: entry.Namespace,
				Name:      entry.Name,
				Pod:       pod.Name,
				Node:      pod.Node,
				Ready:     pod.Ready,
				Disrupted: pod.Disrupted,
			}
		}
		restored[key] = ledger
	}

	a.mu.Lock()
	a.budgets = restored
	a.mu.Unlock()
	return nil
}

func (a *DisruptionBudgetArbiter) lookupLocked(namespace, name string) (*budgetLedger, bool) {
	ledger, ok := a.budgets[budgetKey{namespace: namespace, name: name}]
	return ledger, ok
}

func (a *DisruptionBudgetArbiter) evictLocked(ledger *budgetLedger, podName string, at int64) (Decision, error) {
	item, ok := ledger.pods[podName]
	if !ok {
		return Decision{}, ErrPodNotFound
	}
	total, _, available, disrupted := ledger.counts()
	base := Decision{
		Namespace: ledger.budget.Namespace,
		Budget:    ledger.budget.Name,
		Pod:       podName,
		At:        at,
		Available: available,
		Disrupted: disrupted,
	}
	if ledger.hasWindow && (at < ledger.windowFrom || at > ledger.windowTo) {
		base.Reason = ReasonOutsideWindow
		return base, ErrOutsideWindow
	}
	if item.Disrupted {
		base.Allowed = true
		base.Reason = ReasonAlreadyDisrupted
		return base, nil
	}

	availableAfter := available
	if item.Ready {
		availableAfter--
	}
	disruptedAfter := disrupted + 1
	if ledger.budget.MinAvailable > 0 && item.Ready && availableAfter < ledger.budget.MinAvailable {
		base.Reason = ReasonMinAvailable
		return base, ErrBudgetBlocked
	}
	if ledger.budget.MaxUnavailable > 0 {
		unavailableAfter := total - availableAfter
		if unavailableAfter > ledger.budget.MaxUnavailable {
			base.Reason = ReasonMaxUnavailable
			return base, ErrBudgetBlocked
		}
	}

	item.Disrupted = true
	ledger.pods[podName] = item
	return Decision{
		Namespace: ledger.budget.Namespace,
		Budget:    ledger.budget.Name,
		Pod:       podName,
		Allowed:   true,
		Reason:    ReasonAllowed,
		At:        at,
		Available: availableAfter,
		Disrupted: disruptedAfter,
	}, nil
}

func (ledger *budgetLedger) counts() (total, ready, available, disrupted int) {
	for _, item := range ledger.pods {
		total++
		if item.Ready {
			ready++
		}
		if item.Disrupted {
			disrupted++
		}
		if item.Ready && !item.Disrupted {
			available++
		}
	}
	return total, ready, available, disrupted
}

func validateBudgetDefinition(namespace, name string, minAvailable, maxUnavailable int) error {
	if isBlank(namespace) {
		return ErrNamespaceBlank
	}
	if isBlank(name) {
		return ErrBudgetNameBlank
	}
	if minAvailable < 0 || maxUnavailable < 0 {
		return ErrBudgetInvalid
	}
	if minAvailable == 0 && maxUnavailable == 0 {
		return ErrBudgetEmpty
	}
	if minAvailable != 0 && maxUnavailable != 0 {
		return ErrBudgetConflict
	}
	return nil
}

func validWindow(from, to int64) bool {
	if from >= to {
		return false
	}
	var span int64
	if from < 0 {
		limit := MaxWindowSpan + from
		if to > limit {
			return false
		}
		span = to - from
	} else {
		span = to - from
	}
	return span > 0 && span <= MaxWindowSpan
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}
