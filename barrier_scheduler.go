package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidResource   = errors.New("invalid resource declaration")
	ErrInvalidLifetime   = errors.New("invalid resource lifetime")
	ErrDuplicateResource = errors.New("duplicate resource")
	ErrUnknownResource   = errors.New("unknown resource")
	ErrResourceLimit     = errors.New("resource count limit exceeded")
	ErrInvalidUsage      = errors.New("invalid resource usage state")
	ErrPassLimit         = errors.New("pass count limit exceeded")
	ErrUnknownPass       = errors.New("pass is not listed in the build order")
	ErrInvalidAlias      = errors.New("invalid alias pair")
	ErrAliasOverlap      = errors.New("alias lifetimes overlap")
	ErrAliasLimit        = errors.New("alias group limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	// BarrierTransition is a state only transition inside one queue.
	BarrierTransition = "transition"
	// BarrierRelease hands a resource out of its current queue.
	BarrierRelease = "release"
	// BarrierAcquire takes a resource ownership on a new queue.
	BarrierAcquire = "acquire"

	// IssueLifetime flags a use outside the declared lifetime.
	IssueLifetime = "usage-outside-lifetime"
	// IssueUnknownPass flags a recorded use on a pass missing from the order.
	IssueUnknownPass = "pass-not-listed"

	defaultMaxResources   = 1 << 20
	defaultMaxPasses      = 1 << 16
	defaultMaxAliasGroups = 1 << 16
	snapshotVersion       = 1
)

// Resource is declared once per frame together with its lifetime range.
// First and Last are inclusive pass indexes; ReadState is the state every
// read expects the resource to be in.
type Resource struct {
	ID        string
	First     int
	Last      int
	ReadState string
}

// Usage is one resource state together with the queue that owns it.
type Usage struct {
	State string
	Queue string
}

// Pass is one render pass in build order; Queue may be empty when the queue
// was assigned with SetQueue.
type Pass struct {
	ID    string
	Queue string
}

// Barrier is one emitted barrier.
type Barrier struct {
	PassID string
	ResID  string
	Kind   string
	From   string
	To     string
	Queue  string
}

// Reason explains one barrier of a resource.
type Reason struct {
	PassID string
	Kind   string
	From   string
	To     string
}

// Issue is one validation finding.
type Issue struct {
	Code   string
	ResID  string
	PassID string
}

type declaredResource struct {
	Resource
	Initial Usage
}

type accessKind uint8

const (
	accessDeclared accessKind = iota
	accessRead
	accessWrite
)

type access struct {
	kind  accessKind
	usage Usage
}

type resourceState struct {
	usage Usage
	kind  accessKind
}

// BarrierScheduler owns the resource declarations, alias groups and the
// recorded per pass usage.
type BarrierScheduler struct {
	mu sync.RWMutex

	initialized bool
	resources   map[string]declaredResource

	aliasGroups  [][]string
	aliasGroupOf map[string]int

	uses    map[string]map[string][]access
	passIDs map[string]struct{}
	queues  map[string]string

	lastBarriers  []Barrier
	lastPassOrder []string
	lastPassIndex map[string]int

	maxResources   int
	maxPasses      int
	maxAliasGroups int
}

// NewBarrierScheduler returns an empty scheduler.
func NewBarrierScheduler() *BarrierScheduler {
	return &BarrierScheduler{
		initialized:    true,
		resources:      make(map[string]declaredResource),
		aliasGroupOf:   make(map[string]int),
		uses:           make(map[string]map[string][]access),
		passIDs:        make(map[string]struct{}),
		queues:         make(map[string]string),
		lastPassIndex:  make(map[string]int),
		maxResources:   defaultMaxResources,
		maxPasses:      defaultMaxPasses,
		maxAliasGroups: defaultMaxAliasGroups,
	}
}

func (s *BarrierScheduler) ensureInitializedLocked() {
	if s.initialized {
		return
	}
	s.resources = make(map[string]declaredResource)
	s.aliasGroupOf = make(map[string]int)
	s.uses = make(map[string]map[string][]access)
	s.passIDs = make(map[string]struct{})
	s.queues = make(map[string]string)
	s.lastPassIndex = make(map[string]int)
	s.maxResources = defaultMaxResources
	s.maxPasses = defaultMaxPasses
	s.maxAliasGroups = defaultMaxAliasGroups
	s.initialized = true
}

// Declare registers a resource with its initial usage.
func (s *BarrierScheduler) Declare(res Resource, usage Usage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	if err := validateResource(res); err != nil {
		return err
	}
	if strings.TrimSpace(usage.State) == "" {
		return ErrInvalidUsage
	}
	if _, exists := s.resources[res.ID]; exists {
		return ErrDuplicateResource
	}
	if len(s.resources) >= s.maxResources {
		return ErrResourceLimit
	}
	s.resources[res.ID] = declaredResource{Resource: res, Initial: usage}
	return nil
}

// Read records that a pass reads a resource.
func (s *BarrierScheduler) Read(passID, resID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	res, exists := s.resources[resID]
	if !exists {
		return ErrUnknownResource
	}
	if strings.TrimSpace(passID) == "" {
		return ErrInvalidUsage
	}
	if err := s.registerPassLocked(passID); err != nil {
		return err
	}
	s.recordAccessLocked(passID, resID, access{
		kind:  accessRead,
		usage: Usage{State: res.ReadState},
	})
	return nil
}

// Write records that a pass writes a resource in the given usage.
func (s *BarrierScheduler) Write(passID, resID string, usage Usage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	if _, exists := s.resources[resID]; !exists {
		return ErrUnknownResource
	}
	if strings.TrimSpace(passID) == "" || strings.TrimSpace(usage.State) == "" {
		return ErrInvalidUsage
	}
	if err := s.registerPassLocked(passID); err != nil {
		return err
	}
	s.recordAccessLocked(passID, resID, access{kind: accessWrite, usage: usage})
	return nil
}

func validateResource(res Resource) error {
	if strings.TrimSpace(res.ID) == "" || strings.TrimSpace(res.ReadState) == "" {
		return ErrInvalidResource
	}
	if res.First < 0 || res.Last < res.First {
		return ErrInvalidLifetime
	}
	return nil
}

func (s *BarrierScheduler) registerPassLocked(passID string) error {
	if _, exists := s.passIDs[passID]; exists {
		return nil
	}
	if len(s.passIDs) >= s.maxPasses {
		return ErrPassLimit
	}
	s.passIDs[passID] = struct{}{}
	return nil
}

func (s *BarrierScheduler) recordAccessLocked(passID, resID string, next access) {
	passUses := s.uses[passID]
	if passUses == nil {
		passUses = make(map[string][]access)
		s.uses[passID] = passUses
	}
	accesses := passUses[resID]
	for i := range accesses {
		if accesses[i].kind == next.kind {
			accesses[i].usage = next.usage
			passUses[resID] = accesses
			return
		}
	}
	passUses[resID] = append(accesses, next)
}

// Build derives the barrier list for one pass order.
func (s *BarrierScheduler) Build(passes []Pass) ([]Barrier, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	if len(passes) > s.maxPasses {
		return nil, ErrPassLimit
	}

	passByID := make(map[string]Pass, len(passes))
	order := make([]string, 0, len(passes))
	orderIndex := make(map[string]int, len(passes))
	for _, pass := range passes {
		if strings.TrimSpace(pass.ID) == "" {
			return nil, ErrUnknownPass
		}
		if _, exists := passByID[pass.ID]; exists {
			continue
		}
		orderIndex[pass.ID] = len(order)
		order = append(order, pass.ID)
		passByID[pass.ID] = pass
	}

	for passID := range s.uses {
		if _, listed := orderIndex[passID]; !listed {
			return nil, ErrUnknownPass
		}
	}

	current := make(map[string]resourceState, len(s.resources))
	for id, declared := range s.resources {
		current[id] = resourceState{usage: declared.Initial, kind: accessDeclared}
	}

	barriers := make([]Barrier, 0)
	for _, passID := range order {
		pass := passByID[passID]
		passQueue := pass.Queue
		if strings.TrimSpace(passQueue) == "" {
			passQueue = s.queues[passID]
		}

		resourceUses := s.uses[passID]
		if len(resourceUses) == 0 {
			continue
		}
		resIDs := make([]string, 0, len(resourceUses))
		for resID := range resourceUses {
			resIDs = append(resIDs, resID)
		}
		sort.Strings(resIDs)

		for _, resID := range resIDs {
			declared := s.resources[resID]
			state := current[resID]
			for _, use := range resourceUses[resID] {
				nextState := use.usage.State
				if use.kind == accessRead {
					nextState = declared.ReadState
				}
				nextQueue := effectiveQueue(use, passQueue)

				if state.usage.Queue != "" && nextQueue != "" && state.usage.Queue != nextQueue {
					barriers = append(barriers,
						Barrier{
							PassID: passID,
							ResID:  resID,
							Kind:   BarrierRelease,
							From:   state.usage.State,
							To:     state.usage.State,
							Queue:  state.usage.Queue,
						},
						Barrier{
							PassID: passID,
							ResID:  resID,
							Kind:   BarrierAcquire,
							From:   state.usage.State,
							To:     nextState,
							Queue:  nextQueue,
						},
					)
					state.usage = Usage{State: nextState, Queue: nextQueue}
					state.kind = use.kind
					current[resID] = state
					continue
				}

				if nextQueue != "" {
					state.usage.Queue = nextQueue
				}

				transition := false
				switch {
				case use.kind == accessRead && state.kind == accessRead:
					// Consecutive reads stay merged, and the first read state wins.
				case use.kind == accessRead && state.kind == accessWrite:
					transition = true
				case use.kind == accessWrite && state.kind == accessRead:
					transition = true
				default:
					transition = state.usage.State != nextState
				}
				if transition {
					barriers = append(barriers, Barrier{
						PassID: passID,
						ResID:  resID,
						Kind:   BarrierTransition,
						From:   state.usage.State,
						To:     nextState,
						Queue:  state.usage.Queue,
					})
				}

				if !(use.kind == accessRead && state.kind == accessRead) {
					state.usage.State = nextState
				}
				state.kind = use.kind
				current[resID] = state
			}
		}
	}

	sortBarriers(barriers, orderIndex)

	s.lastBarriers = append([]Barrier(nil), barriers...)
	s.lastPassOrder = append([]string(nil), order...)
	s.lastPassIndex = orderIndex
	return barriers, nil
}

func effectiveQueue(use access, passQueue string) string {
	if use.kind == accessWrite && strings.TrimSpace(use.usage.Queue) != "" {
		return use.usage.Queue
	}
	if strings.TrimSpace(passQueue) != "" {
		return passQueue
	}
	return ""
}

func barrierKindRank(kind string) int {
	switch kind {
	case BarrierRelease:
		return 0
	case BarrierAcquire:
		return 1
	case BarrierTransition:
		return 2
	default:
		return 3
	}
}

func sortBarriers(barriers []Barrier, orderIndex map[string]int) {
	sort.SliceStable(barriers, func(i, j int) bool {
		left, right := barriers[i], barriers[j]
		leftPass, rightPass := orderIndex[left.PassID], orderIndex[right.PassID]
		if leftPass != rightPass {
			return leftPass < rightPass
		}
		if left.ResID != right.ResID {
			return left.ResID < right.ResID
		}
		leftRank, rightRank := barrierKindRank(left.Kind), barrierKindRank(right.Kind)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.From != right.From {
			return left.From < right.From
		}
		if left.To != right.To {
			return left.To < right.To
		}
		return left.Queue < right.Queue
	})
}

// Alias groups two resources whose lifetimes must not overlap.
func (s *BarrierScheduler) Alias(a, b string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" || a == b {
		return ErrInvalidAlias
	}
	if _, exists := s.resources[a]; !exists {
		return ErrUnknownResource
	}
	if _, exists := s.resources[b]; !exists {
		return ErrUnknownResource
	}

	groupA, hasA := s.aliasGroupOf[a]
	groupB, hasB := s.aliasGroupOf[b]
	if hasA && hasB && groupA == groupB {
		return ErrInvalidAlias
	}

	left := []string{b}
	if hasA {
		left = s.aliasGroups[groupA]
	}
	right := []string{b}
	if hasB {
		right = s.aliasGroups[groupB]
	} else if !hasA {
		right = []string{a}
	}
	if !hasA && hasB {
		left, right = right, []string{a}
	}
	for _, leftID := range left {
		for _, rightID := range right {
			if lifetimesOverlap(s.resources[leftID].Resource, s.resources[rightID].Resource) {
				return ErrAliasOverlap
			}
		}
	}

	nextGroupCount := len(s.aliasGroups)
	switch {
	case !hasA && !hasB:
		nextGroupCount++
	case hasA && hasB:
		nextGroupCount--
	}
	if nextGroupCount > s.maxAliasGroups {
		return ErrAliasLimit
	}

	switch {
	case !hasA && !hasB:
		group := []string{a, b}
		sort.Strings(group)
		s.aliasGroups = append(s.aliasGroups, group)
		index := len(s.aliasGroups) - 1
		s.aliasGroupOf[a] = index
		s.aliasGroupOf[b] = index
	case hasA && !hasB:
		s.aliasGroups[groupA] = append(s.aliasGroups[groupA], b)
		sort.Strings(s.aliasGroups[groupA])
		s.aliasGroupOf[b] = groupA
	case !hasA && hasB:
		s.aliasGroups[groupB] = append(s.aliasGroups[groupB], a)
		sort.Strings(s.aliasGroups[groupB])
		s.aliasGroupOf[a] = groupB
	default:
		target, source := groupA, groupB
		if target > source {
			target, source = source, target
		}
		merged := append(append([]string(nil), s.aliasGroups[target]...), s.aliasGroups[source]...)
		sort.Strings(merged)
		s.aliasGroups[target] = merged
		s.aliasGroups = append(s.aliasGroups[:source], s.aliasGroups[source+1:]...)
		for _, id := range merged {
			s.aliasGroupOf[id] = target
		}
		for i := source; i < len(s.aliasGroups); i++ {
			for _, id := range s.aliasGroups[i] {
				s.aliasGroupOf[id] = i
			}
		}
	}
	return nil
}

func lifetimesOverlap(a, b Resource) bool {
	return a.First <= b.Last && b.First <= a.Last
}

// SetQueue assigns the queue of a pass when Pass.Queue is empty.
func (s *BarrierScheduler) SetQueue(passID, queue string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	if strings.TrimSpace(passID) == "" || strings.TrimSpace(queue) == "" {
		return ErrInvalidUsage
	}
	if err := s.registerPassLocked(passID); err != nil {
		return err
	}
	s.queues[passID] = queue
	return nil
}

// Explain reports the barriers emitted for one resource.
func (s *BarrierScheduler) Explain(resID string) ([]Reason, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if _, exists := s.resources[resID]; !exists {
		return nil, ErrUnknownResource
	}
	reasons := make([]Reason, 0)
	for _, barrier := range s.lastBarriers {
		if barrier.ResID != resID {
			continue
		}
		reasons = append(reasons, Reason{
			PassID: barrier.PassID,
			Kind:   barrier.Kind,
			From:   barrier.From,
			To:     barrier.To,
		})
	}
	return reasons, nil
}

// Validate reports declaration and usage problems.
func (s *BarrierScheduler) Validate() ([]Issue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.lastPassOrder) == 0 {
		return []Issue{}, nil
	}

	resIDs := make([]string, 0, len(s.resources))
	for resID := range s.resources {
		resIDs = append(resIDs, resID)
	}
	sort.Strings(resIDs)

	issues := make([]Issue, 0)
	for _, resID := range resIDs {
		declared := s.resources[resID]
		passIDs := make([]string, 0)
		for passID := range s.uses {
			if len(s.uses[passID][resID]) != 0 {
				passIDs = append(passIDs, passID)
			}
		}
		sort.Strings(passIDs)
		for _, passID := range passIDs {
			index, listed := s.lastPassIndex[passID]
			switch {
			case !listed:
				issues = append(issues, Issue{Code: IssueUnknownPass, ResID: resID, PassID: passID})
			case index < declared.First || index > declared.Last:
				issues = append(issues, Issue{Code: IssueLifetime, ResID: resID, PassID: passID})
			}
		}
	}

	sort.SliceStable(issues, func(i, j int) bool {
		left, right := issues[i], issues[j]
		leftIndex, leftListed := s.lastPassIndex[left.PassID]
		rightIndex, rightListed := s.lastPassIndex[right.PassID]
		if leftListed != rightListed {
			return leftListed
		}
		if leftListed && leftIndex != rightIndex {
			return leftIndex < rightIndex
		}
		if left.PassID != right.PassID {
			return left.PassID < right.PassID
		}
		if left.ResID != right.ResID {
			return left.ResID < right.ResID
		}
		return left.Code < right.Code
	})
	return issues, nil
}

// Reset clears the frame records and keeps declarations and aliases.
func (s *BarrierScheduler) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	s.uses = make(map[string]map[string][]access)
	s.passIDs = make(map[string]struct{})
	s.queues = make(map[string]string)
	s.lastBarriers = nil
	s.lastPassOrder = nil
	s.lastPassIndex = make(map[string]int)
	return nil
}

// SetMaxPasses caps the number of recorded passes.
func (s *BarrierScheduler) SetMaxPasses(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()
	if n < 0 {
		return ErrPassLimit
	}
	s.maxPasses = n
	return nil
}

// SetMaxResources caps the number of declared resources.
func (s *BarrierScheduler) SetMaxResources(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()
	if n < 0 {
		return ErrResourceLimit
	}
	s.maxResources = n
	return nil
}

// SetMaxAliasGroups caps the number of alias groups.
func (s *BarrierScheduler) SetMaxAliasGroups(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()
	if n < 0 {
		return ErrAliasLimit
	}
	s.maxAliasGroups = n
	return nil
}

type snapshotResource struct {
	ID        string `json:"id"`
	First     int    `json:"first"`
	Last      int    `json:"last"`
	ReadState string `json:"read_state"`
	Usage     Usage  `json:"usage"`
}

type snapshotPayload struct {
	Version        int                `json:"version"`
	Resources      []snapshotResource `json:"resources"`
	AliasGroups    [][]string         `json:"alias_groups"`
	Passes         []snapshotPass     `json:"passes,omitempty"`
	MaxResources   int                `json:"max_resources"`
	MaxPasses      int                `json:"max_passes"`
	MaxAliasGroups int                `json:"max_alias_groups"`
}

type snapshotPass struct {
	ID    string        `json:"id"`
	Queue string        `json:"queue,omitempty"`
	Uses  []snapshotUse `json:"uses,omitempty"`
}

type snapshotUse struct {
	Resource string `json:"resource"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Queue    string `json:"queue,omitempty"`
}

// Snapshot serialises declarations, alias groups, frame records and limits.
func (s *BarrierScheduler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()

	resIDs := make([]string, 0, len(s.resources))
	for resID := range s.resources {
		resIDs = append(resIDs, resID)
	}
	sort.Strings(resIDs)

	payload := snapshotPayload{
		Version:        snapshotVersion,
		Resources:      make([]snapshotResource, 0, len(resIDs)),
		AliasGroups:    make([][]string, 0, len(s.aliasGroups)),
		MaxResources:   s.maxResources,
		MaxPasses:      s.maxPasses,
		MaxAliasGroups: s.maxAliasGroups,
	}
	for _, resID := range resIDs {
		declared := s.resources[resID]
		payload.Resources = append(payload.Resources, snapshotResource{
			ID:        declared.ID,
			First:     declared.First,
			Last:      declared.Last,
			ReadState: declared.ReadState,
			Usage:     declared.Initial,
		})
	}
	for _, group := range s.aliasGroups {
		copied := append([]string(nil), group...)
		sort.Strings(copied)
		payload.AliasGroups = append(payload.AliasGroups, copied)
	}
	sort.Slice(payload.AliasGroups, func(i, j int) bool {
		return strings.Join(payload.AliasGroups[i], "\x00") < strings.Join(payload.AliasGroups[j], "\x00")
	})

	passIDs := make([]string, 0, len(s.passIDs))
	for passID := range s.passIDs {
		passIDs = append(passIDs, passID)
	}
	sort.Strings(passIDs)
	payload.Passes = make([]snapshotPass, 0, len(passIDs))
	for _, passID := range passIDs {
		item := snapshotPass{ID: passID, Queue: s.queues[passID]}
		resourceUses := s.uses[passID]
		if len(resourceUses) != 0 {
			useResIDs := make([]string, 0, len(resourceUses))
			for resID := range resourceUses {
				useResIDs = append(useResIDs, resID)
			}
			sort.Strings(useResIDs)
			for _, resID := range useResIDs {
				for _, use := range resourceUses[resID] {
					kind := ""
					switch use.kind {
					case accessRead:
						kind = "read"
					case accessWrite:
						kind = "write"
					default:
						continue
					}
					item.Uses = append(item.Uses, snapshotUse{
						Resource: resID,
						Kind:     kind,
						State:    use.usage.State,
						Queue:    use.usage.Queue,
					})
				}
			}
		}
		payload.Passes = append(payload.Passes, item)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the scheduler contents from a snapshot payload.
func (s *BarrierScheduler) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	resources := make(map[string]declaredResource, len(payload.Resources))
	for _, item := range payload.Resources {
		res := Resource{ID: item.ID, First: item.First, Last: item.Last, ReadState: item.ReadState}
		if validateResource(res) != nil || strings.TrimSpace(item.Usage.State) == "" {
			return ErrBadSnapshot
		}
		if _, exists := resources[item.ID]; exists {
			return ErrBadSnapshot
		}
		resources[item.ID] = declaredResource{Resource: res, Initial: item.Usage}
	}
	if len(resources) > payload.MaxResources {
		return ErrBadSnapshot
	}
	if len(payload.Passes) > payload.MaxPasses {
		return ErrBadSnapshot
	}

	aliasGroups := make([][]string, 0, len(payload.AliasGroups))
	aliasGroupOf := make(map[string]int)
	for _, rawGroup := range payload.AliasGroups {
		if len(rawGroup) < 2 {
			return ErrBadSnapshot
		}
		group := append([]string(nil), rawGroup...)
		sort.Strings(group)
		index := len(aliasGroups)
		for i, id := range group {
			if i > 0 && group[i-1] == id {
				return ErrBadSnapshot
			}
			if _, exists := resources[id]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := aliasGroupOf[id]; exists {
				return ErrBadSnapshot
			}
			aliasGroupOf[id] = index
		}
		for i := 0; i < len(group); i++ {
			for j := i + 1; j < len(group); j++ {
				if lifetimesOverlap(resources[group[i]].Resource, resources[group[j]].Resource) {
					return ErrBadSnapshot
				}
			}
		}
		aliasGroups = append(aliasGroups, group)
	}
	if len(aliasGroups) > payload.MaxAliasGroups {
		return ErrBadSnapshot
	}

	uses := make(map[string]map[string][]access)
	passIDs := make(map[string]struct{}, len(payload.Passes))
	queues := make(map[string]string)
	for _, item := range payload.Passes {
		if strings.TrimSpace(item.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := passIDs[item.ID]; exists {
			return ErrBadSnapshot
		}
		passIDs[item.ID] = struct{}{}
		if item.Queue != "" {
			queues[item.ID] = item.Queue
		}

		passUses := make(map[string][]access)
		seenKinds := make(map[string]map[accessKind]struct{})
		for _, itemUse := range item.Uses {
			if _, exists := resources[itemUse.Resource]; !exists {
				return ErrBadSnapshot
			}
			var kind accessKind
			switch itemUse.Kind {
			case "read":
				kind = accessRead
			case "write":
				kind = accessWrite
			default:
				return ErrBadSnapshot
			}
			if strings.TrimSpace(itemUse.State) == "" {
				return ErrBadSnapshot
			}
			if kind == accessRead && itemUse.State != resources[itemUse.Resource].ReadState {
				return ErrBadSnapshot
			}
			kinds := seenKinds[itemUse.Resource]
			if kinds == nil {
				kinds = make(map[accessKind]struct{})
				seenKinds[itemUse.Resource] = kinds
			}
			if _, exists := kinds[kind]; exists {
				return ErrBadSnapshot
			}
			kinds[kind] = struct{}{}
			passUses[itemUse.Resource] = append(passUses[itemUse.Resource], access{
				kind:  kind,
				usage: Usage{State: itemUse.State, Queue: itemUse.Queue},
			})
		}
		if len(passUses) != 0 {
			uses[item.ID] = passUses
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitializedLocked()
	s.resources = resources
	s.aliasGroups = aliasGroups
	s.aliasGroupOf = aliasGroupOf
	s.maxResources = payload.MaxResources
	s.maxPasses = payload.MaxPasses
	s.maxAliasGroups = payload.MaxAliasGroups
	s.uses = uses
	s.passIDs = passIDs
	s.queues = queues
	s.lastBarriers = nil
	s.lastPassOrder = nil
	s.lastPassIndex = make(map[string]int)
	return nil
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return snapshotPayload{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return snapshotPayload{}, ErrBadSnapshot
	}
	if payload.Version != snapshotVersion ||
		payload.MaxResources < 0 ||
		payload.MaxPasses < 0 ||
		payload.MaxAliasGroups < 0 {
		return snapshotPayload{}, ErrBadSnapshot
	}
	return payload, nil
}
