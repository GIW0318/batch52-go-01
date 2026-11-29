package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidLimit      = errors.New("invalid planner limits")
	ErrInvalidPass       = errors.New("invalid pass descriptor")
	ErrDuplicatePass     = errors.New("duplicate pass name")
	ErrTooManyPasses     = errors.New("pass budget exceeded")
	ErrInvalidResource   = errors.New("invalid resource descriptor")
	ErrDuplicateResource = errors.New("duplicate resource name")
	ErrTooManyResources  = errors.New("resource budget exceeded")
	ErrUnknownResource   = errors.New("unknown resource")
	ErrUnknownPass       = errors.New("unknown pass")
	ErrConflictingAccess = errors.New("conflicting access states in one pass")
	ErrAliasConflict     = errors.New("resource already belongs to an alias group")
	ErrAliasMismatch     = errors.New("alias members have mismatched aligned size")
	ErrAliasTooMany      = errors.New("alias group has too many members")
	ErrAliasTooLarge     = errors.New("alias group exceeds the memory page budget")
	ErrFrameRegression   = errors.New("frame number went backwards")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// ResourceState is the layout a resource must be in while a pass touches it.
type ResourceState int

const (
	StateUndefined ResourceState = iota
	StateColorAttachment
	StateDepthAttachment
	StateShaderRead
	StateCopySource
	StateCopyDest
	StatePresent
)

func (s ResourceState) String() string {
	switch s {
	case StateUndefined:
		return "undefined"
	case StateColorAttachment:
		return "color-attachment"
	case StateDepthAttachment:
		return "depth-attachment"
	case StateShaderRead:
		return "shader-read"
	case StateCopySource:
		return "copy-source"
	case StateCopyDest:
		return "copy-dest"
	case StatePresent:
		return "present"
	default:
		return "unknown"
	}
}

// QueueFamily names the command queue that owns a pass or resource.
type QueueFamily int

const (
	QueueGraphics QueueFamily = iota
	QueueCompute
	QueueTransfer
)

func (q QueueFamily) String() string {
	switch q {
	case QueueGraphics:
		return "graphics"
	case QueueCompute:
		return "compute"
	case QueueTransfer:
		return "transfer"
	default:
		return "unknown"
	}
}

// BarrierKind is the ordered category of one emitted barrier.
type BarrierKind int

const (
	BarrierLayout BarrierKind = iota
	BarrierVisibility
	BarrierOwnership
	BarrierAlias
)

func (k BarrierKind) String() string {
	switch k {
	case BarrierLayout:
		return "layout"
	case BarrierVisibility:
		return "visibility"
	case BarrierOwnership:
		return "ownership"
	case BarrierAlias:
		return "alias"
	default:
		return "unknown"
	}
}

const (
	// AliasAlignment is the byte granularity every alias member is rounded up to.
	AliasAlignment = 256
	// AliasPageBytes is the per-group memory page a fully aliased group must fit in.
	AliasPageBytes = 4 << 20
	// MaxAliasMembers caps how many resources may share one alias group.
	MaxAliasMembers = 4
)

// Access is one resource use declared by a pass.
type Access struct {
	Resource string
	State    ResourceState
	Write    bool
}

// PassDesc describes a single render pass and the resources it touches.
type PassDesc struct {
	Name     string
	Queue    QueueFamily
	Accesses []Access
	External bool
}

// ResourceDesc describes one render graph resource.
type ResourceDesc struct {
	Name       string
	Size       int64
	Persistent bool
}

// Barrier is one memory or execution dependency emitted into the plan.
type Barrier struct {
	Pass      string
	Resource  string
	Kind      BarrierKind
	From      ResourceState
	To        ResourceState
	FromQueue QueueFamily
	ToQueue   QueueFamily
	Frame     uint64
}

// BarrierPlan is the compiled submission sequence for one frame.
type BarrierPlan struct {
	Frame     uint64
	Passes    []string
	Resources []string
	Barriers  []Barrier
}

// BarrierStats summarises the most recent successful compile.
type BarrierStats struct {
	Frame             uint64
	Passes            int
	CulledPasses      int
	Resources         int
	Barriers          int
	AliasGroups       int
	MergedTransitions int
}

type accessRecord struct {
	resource string
	state    ResourceState
	write    bool
	read     bool
}

type passRecord struct {
	name     string
	queue    QueueFamily
	accesses []accessRecord
	external bool
	merged   int
}

type aliasGroup struct {
	name    string
	members []string
}

type resourceRuntime struct {
	state   ResourceState
	queue   QueueFamily
	written bool
	hasUse  bool
}

// PassBarrierPlanner collects pass and resource declarations and compiles
// them into a barrier-annotated submission sequence.
type PassBarrierPlanner struct {
	mu           sync.RWMutex
	maxPasses    int
	maxResources int

	passes      []passRecord
	passIndex   map[string]int
	resources   []ResourceDesc
	resourceIdx map[string]int

	resourceStates map[string]resourceRuntime
	frameStart     map[string]resourceRuntime
	aliasGroups    []aliasGroup
	aliasOwner     map[string]int
	culledPasses   int

	lastFrame   uint64
	hasCompiled bool
	plan        *BarrierPlan
	stats       BarrierStats
}

// NewPassBarrierPlanner returns a planner with hard pass and resource budgets.
func NewPassBarrierPlanner(maxPasses, maxResources int) (*PassBarrierPlanner, error) {
	if maxPasses <= 0 || maxResources <= 0 {
		return nil, ErrInvalidLimit
	}
	return &PassBarrierPlanner{
		maxPasses:      maxPasses,
		maxResources:   maxResources,
		passIndex:      make(map[string]int),
		resourceIdx:    make(map[string]int),
		resourceStates: make(map[string]resourceRuntime),
		aliasOwner:     make(map[string]int),
	}, nil
}

// AddPass appends one pass in submission order.
func (p *PassBarrierPlanner) AddPass(desc PassDesc) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if isBlank(desc.Name) {
		return ErrInvalidPass
	}
	if _, ok := p.passIndex[desc.Name]; ok {
		return ErrDuplicatePass
	}
	record, err := makePassRecord(desc)
	if err != nil {
		return err
	}
	if len(p.passes) >= p.maxPasses {
		return ErrTooManyPasses
	}

	p.passIndex[record.name] = len(p.passes)
	p.passes = append(p.passes, record)
	return nil
}

// DeclareResource registers a resource that passes may reference.
func (p *PassBarrierPlanner) DeclareResource(desc ResourceDesc) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if isBlank(desc.Name) {
		return ErrInvalidResource
	}
	if _, ok := p.resourceIdx[desc.Name]; ok {
		return ErrDuplicateResource
	}
	if desc.Size < 0 {
		return ErrInvalidResource
	}
	if len(p.resources) >= p.maxResources {
		return ErrTooManyResources
	}

	descCopy := desc
	p.resourceIdx[descCopy.Name] = len(p.resources)
	p.resources = append(p.resources, descCopy)
	return nil
}

// EnableAliasing places the named resources into one alias group.
func (p *PassBarrierPlanner) EnableAliasing(group string, members []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(members) > MaxAliasMembers {
		return ErrAliasTooMany
	}
	for _, existing := range p.aliasGroups {
		if existing.name == group {
			return ErrAliasConflict
		}
	}

	seen := make(map[string]struct{}, len(members))
	var aligned int64
	haveAligned := false
	for _, name := range members {
		if isBlank(name) {
			return ErrInvalidResource
		}
		if _, ok := seen[name]; ok {
			return ErrAliasConflict
		}
		seen[name] = struct{}{}

		idx, ok := p.resourceIdx[name]
		if !ok {
			return ErrUnknownResource
		}
		if _, ok := p.aliasOwner[name]; ok {
			return ErrAliasConflict
		}

		size, ok := alignAliasSize(p.resources[idx].Size)
		if !ok {
			return ErrAliasTooLarge
		}
		if !haveAligned {
			aligned = size
			haveAligned = true
		} else if size != aligned {
			return ErrAliasMismatch
		}
	}

	if haveAligned && len(members) > 0 && aligned > int64(AliasPageBytes)/int64(len(members)) {
		return ErrAliasTooLarge
	}

	groupIdx := len(p.aliasGroups)
	groupCopy := aliasGroup{name: group, members: append([]string(nil), members...)}
	p.aliasGroups = append(p.aliasGroups, groupCopy)
	for _, name := range members {
		p.aliasOwner[name] = groupIdx
	}
	return nil
}

// Compile validates every declaration and produces the barrier plan.
func (p *PassBarrierPlanner) Compile(frame uint64) (*BarrierPlan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if frame < p.lastFrame {
		return nil, ErrFrameRegression
	}
	initial := p.initialRuntimeLocked()
	if p.hasCompiled && frame == p.lastFrame && p.frameStart != nil {
		initial = copyRuntimeMap(p.frameStart)
	}
	plan, states, stats, err := p.buildPlanLocked(frame, initial)
	if err != nil {
		return nil, err
	}

	p.plan = plan
	p.resourceStates = states
	p.frameStart = copyRuntimeMap(initial)
	p.lastFrame = frame
	p.hasCompiled = true
	p.stats = stats
	return clonePlan(plan), nil
}

// Plan returns the most recent successful plan.
func (p *PassBarrierPlanner) Plan() *BarrierPlan {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return clonePlan(p.plan)
}

// BarriersFor returns the barriers attached to one pass in emission order.
func (p *PassBarrierPlanner) BarriersFor(pass string) []Barrier {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.plan == nil {
		return nil
	}
	if _, ok := p.passIndex[pass]; !ok {
		return nil
	}

	out := make([]Barrier, 0)
	for _, barrier := range p.plan.Barriers {
		if barrier.Pass == pass {
			out = append(out, barrier)
		}
	}
	return out
}

// CullRedundant drops write-only passes that nothing outside the graph consumes.
func (p *PassBarrierPlanner) CullRedundant() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	kept := make([]passRecord, 0, len(p.passes))
	removed := 0
	for _, pass := range p.passes {
		if isRedundantPass(pass) {
			removed++
			continue
		}
		kept = append(kept, pass)
	}
	if removed == 0 {
		return 0
	}

	p.passes = kept
	p.passIndex = make(map[string]int, len(kept))
	for i, pass := range kept {
		p.passIndex[pass.name] = i
	}
	p.culledPasses += removed

	if p.hasCompiled {
		initial := copyRuntimeMap(p.frameStart)
		if initial == nil {
			initial = p.initialRuntimeLocked()
		}
		if plan, states, stats, err := p.buildPlanLocked(p.lastFrame, initial); err == nil {
			p.plan = plan
			p.resourceStates = states
			p.stats = stats
		}
	}
	return removed
}

// Stats returns counters for the most recent successful compile.
func (p *PassBarrierPlanner) Stats() BarrierStats {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.stats
}

// Snapshot serialises registrations, per-resource state and the last plan.
func (p *PassBarrierPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	payload := snapshotPayload{
		Passes:       make([]snapshotPass, 0, len(p.passes)),
		Resources:    make([]snapshotResource, 0, len(p.resources)),
		AliasGroups:  make([]snapshotAliasGroup, 0, len(p.aliasGroups)),
		CulledPasses: p.culledPasses,
		Frame:        p.lastFrame,
		HasCompiled:  p.hasCompiled,
		Plan:         clonePlan(p.plan),
		Stats:        p.stats,
	}

	for _, pass := range p.passes {
		sp := snapshotPass{
			Name:     pass.name,
			Queue:    pass.queue,
			External: pass.external,
			Merged:   pass.merged,
			Accesses: make([]snapshotAccess, 0, len(pass.accesses)),
		}
		for _, access := range pass.accesses {
			sp.Accesses = append(sp.Accesses, snapshotAccess{
				Resource: access.resource,
				State:    access.state,
				Write:    access.write,
				Read:     access.read,
			})
		}
		payload.Passes = append(payload.Passes, sp)
	}

	for _, resource := range p.resources {
		runtime := p.resourceStates[resource.Name]
		state := snapshotResource{
			Name:       resource.Name,
			Size:       resource.Size,
			Persistent: resource.Persistent,
			State:      runtime.state,
			Queue:      runtime.queue,
			Written:    runtime.written,
			HasUse:     runtime.hasUse,
		}
		if start, ok := p.frameStart[resource.Name]; ok {
			state.HasStart = true
			state.StartState = start.state
			state.StartQueue = start.queue
			state.StartWritten = start.written
			state.StartHasUse = start.hasUse
		}
		payload.Resources = append(payload.Resources, state)
	}

	for _, group := range p.aliasGroups {
		payload.AliasGroups = append(payload.AliasGroups, snapshotAliasGroup{
			Name:    group.name,
			Members: append([]string(nil), group.members...),
		})
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  rawPayload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the planner state from a snapshot payload.
func (p *PassBarrierPlanner) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Frame < p.lastFrame {
		return ErrFrameRegression
	}
	if len(payload.Passes) > p.maxPasses || len(payload.Resources) > p.maxResources {
		return ErrBadSnapshot
	}

	restored, err := p.restoreState(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	p.passes = restored.passes
	p.passIndex = restored.passIndex
	p.resources = restored.resources
	p.resourceIdx = restored.resourceIdx
	p.resourceStates = restored.resourceStates
	p.frameStart = restored.frameStart
	p.aliasGroups = restored.aliasGroups
	p.aliasOwner = restored.aliasOwner
	p.culledPasses = restored.culledPasses
	p.lastFrame = restored.lastFrame
	p.hasCompiled = restored.hasCompiled
	p.plan = restored.plan
	p.stats = restored.stats
	return nil
}

const (
	snapshotMagic   = "gsb-batch52-pass-barrier-planner"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotPayload struct {
	Passes       []snapshotPass       `json:"passes"`
	Resources    []snapshotResource   `json:"resources"`
	AliasGroups  []snapshotAliasGroup `json:"alias_groups"`
	CulledPasses int                  `json:"culled_passes"`
	Frame        uint64               `json:"frame"`
	HasCompiled  bool                 `json:"has_compiled"`
	Plan         *BarrierPlan         `json:"plan,omitempty"`
	Stats        BarrierStats         `json:"stats"`
}

type snapshotPass struct {
	Name     string           `json:"name"`
	Queue    QueueFamily      `json:"queue"`
	Accesses []snapshotAccess `json:"accesses"`
	External bool             `json:"external"`
	Merged   int              `json:"merged"`
}

type snapshotAccess struct {
	Resource string        `json:"resource"`
	State    ResourceState `json:"state"`
	Write    bool          `json:"write"`
	Read     bool          `json:"read"`
}

type snapshotResource struct {
	Name       string        `json:"name"`
	Size       int64         `json:"size"`
	Persistent bool          `json:"persistent"`
	State      ResourceState `json:"state"`
	Queue      QueueFamily   `json:"queue"`
	Written    bool          `json:"written"`
	HasUse     bool          `json:"has_use"`

	HasStart     bool          `json:"has_start"`
	StartState   ResourceState `json:"start_state"`
	StartQueue   QueueFamily   `json:"start_queue"`
	StartWritten bool          `json:"start_written"`
	StartHasUse  bool          `json:"start_has_use"`
}

type snapshotAliasGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type restoredState struct {
	passes         []passRecord
	passIndex      map[string]int
	resources      []ResourceDesc
	resourceIdx    map[string]int
	resourceStates map[string]resourceRuntime
	frameStart     map[string]resourceRuntime
	aliasGroups    []aliasGroup
	aliasOwner     map[string]int
	culledPasses   int
	lastFrame      uint64
	hasCompiled    bool
	plan           *BarrierPlan
	stats          BarrierStats
}

func (p *PassBarrierPlanner) restoreState(payload snapshotPayload) (restoredState, error) {
	restored := restoredState{
		passIndex:      make(map[string]int, len(payload.Passes)),
		resourceIdx:    make(map[string]int, len(payload.Resources)),
		resourceStates: make(map[string]resourceRuntime, len(payload.Resources)),
		frameStart:     make(map[string]resourceRuntime, len(payload.Resources)),
		aliasOwner:     make(map[string]int),
		culledPasses:   payload.CulledPasses,
		lastFrame:      payload.Frame,
		hasCompiled:    payload.HasCompiled,
		plan:           clonePlan(payload.Plan),
		stats:          payload.Stats,
	}
	if restored.culledPasses < 0 {
		return restoredState{}, ErrBadSnapshot
	}

	for i, sp := range payload.Passes {
		record := passRecord{
			name:     sp.Name,
			queue:    sp.Queue,
			external: sp.External,
			merged:   sp.Merged,
			accesses: make([]accessRecord, 0, len(sp.Accesses)),
		}
		if isBlank(record.name) || !validQueue(record.queue) || record.merged < 0 {
			return restoredState{}, ErrBadSnapshot
		}
		if _, ok := restored.passIndex[record.name]; ok {
			return restoredState{}, ErrBadSnapshot
		}
		seen := make(map[string]int, len(sp.Accesses))
		for _, access := range sp.Accesses {
			if isBlank(access.Resource) || !validState(access.State) ||
				(!access.Write && !access.Read) {
				return restoredState{}, ErrBadSnapshot
			}
			if idx, ok := seen[access.Resource]; ok {
				if record.accesses[idx].state != access.State {
					return restoredState{}, ErrBadSnapshot
				}
				record.accesses[idx].write = record.accesses[idx].write || access.Write
				record.accesses[idx].read = record.accesses[idx].read || access.Read
				continue
			}
			seen[access.Resource] = len(record.accesses)
			record.accesses = append(record.accesses, accessRecord{
				resource: access.Resource,
				state:    access.State,
				write:    access.Write,
				read:     access.Read,
			})
		}
		restored.passIndex[record.name] = i
		restored.passes = append(restored.passes, record)
	}

	for i, resource := range payload.Resources {
		if isBlank(resource.Name) || resource.Size < 0 || !validState(resource.State) || !validQueue(resource.Queue) {
			return restoredState{}, ErrBadSnapshot
		}
		if _, ok := restored.resourceIdx[resource.Name]; ok {
			return restoredState{}, ErrBadSnapshot
		}
		restored.resourceIdx[resource.Name] = i
		restored.resources = append(restored.resources, ResourceDesc{
			Name:       resource.Name,
			Size:       resource.Size,
			Persistent: resource.Persistent,
		})
		restored.resourceStates[resource.Name] = resourceRuntime{
			state:   resource.State,
			queue:   resource.Queue,
			written: resource.Written,
			hasUse:  resource.HasUse,
		}
		if resource.HasStart {
			if !validState(resource.StartState) || !validQueue(resource.StartQueue) {
				return restoredState{}, ErrBadSnapshot
			}
			restored.frameStart[resource.Name] = resourceRuntime{
				state:   resource.StartState,
				queue:   resource.StartQueue,
				written: resource.StartWritten,
				hasUse:  resource.StartHasUse,
			}
		}
	}

	groupNames := make(map[string]struct{}, len(payload.AliasGroups))
	for i, group := range payload.AliasGroups {
		if _, ok := groupNames[group.Name]; ok {
			return restoredState{}, ErrBadSnapshot
		}
		groupNames[group.Name] = struct{}{}
		if len(group.Members) > MaxAliasMembers {
			return restoredState{}, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(group.Members))
		var aligned int64
		haveAligned := false
		for _, name := range group.Members {
			if isBlank(name) {
				return restoredState{}, ErrBadSnapshot
			}
			if _, ok := seen[name]; ok {
				return restoredState{}, ErrBadSnapshot
			}
			seen[name] = struct{}{}
			idx, ok := restored.resourceIdx[name]
			if !ok {
				return restoredState{}, ErrBadSnapshot
			}
			if _, ok := restored.aliasOwner[name]; ok {
				return restoredState{}, ErrBadSnapshot
			}
			size, ok := alignAliasSize(restored.resources[idx].Size)
			if !ok {
				return restoredState{}, ErrBadSnapshot
			}
			if !haveAligned {
				aligned = size
				haveAligned = true
			} else if size != aligned {
				return restoredState{}, ErrBadSnapshot
			}
		}
		if haveAligned && len(group.Members) > 0 &&
			aligned > int64(AliasPageBytes)/int64(len(group.Members)) {
			return restoredState{}, ErrBadSnapshot
		}
		copyGroup := aliasGroup{name: group.Name, members: append([]string(nil), group.Members...)}
		restored.aliasGroups = append(restored.aliasGroups, copyGroup)
		for _, name := range group.Members {
			restored.aliasOwner[name] = i
		}
	}

	if restored.hasCompiled != (restored.plan != nil) {
		return restoredState{}, ErrBadSnapshot
	}
	if restored.plan != nil {
		if err := validatePlan(restored.plan, restored.lastFrame); err != nil {
			return restoredState{}, ErrBadSnapshot
		}
	}
	return restored, nil
}

func makePassRecord(desc PassDesc) (passRecord, error) {
	if isBlank(desc.Name) || !validQueue(desc.Queue) {
		return passRecord{}, ErrInvalidPass
	}
	record := passRecord{
		name:     desc.Name,
		queue:    desc.Queue,
		external: desc.External,
		accesses: make([]accessRecord, 0, len(desc.Accesses)),
	}
	seen := make(map[string]int, len(desc.Accesses))
	for _, access := range desc.Accesses {
		if isBlank(access.Resource) {
			return passRecord{}, ErrInvalidResource
		}
		if !validState(access.State) {
			return passRecord{}, ErrInvalidPass
		}
		if idx, ok := seen[access.Resource]; ok {
			if record.accesses[idx].state != access.State {
				return passRecord{}, ErrConflictingAccess
			}
			record.accesses[idx].write = record.accesses[idx].write || access.Write
			record.accesses[idx].read = record.accesses[idx].read || !access.Write
			record.merged++
			continue
		}
		seen[access.Resource] = len(record.accesses)
		record.accesses = append(record.accesses, accessRecord{
			resource: access.Resource,
			state:    access.State,
			write:    access.Write,
			read:     !access.Write,
		})
	}
	return record, nil
}

func (p *PassBarrierPlanner) buildPlanLocked(frame uint64, initial map[string]resourceRuntime) (*BarrierPlan, map[string]resourceRuntime, BarrierStats, error) {
	for _, pass := range p.passes {
		for _, access := range pass.accesses {
			if _, ok := p.resourceIdx[access.resource]; !ok {
				return nil, nil, BarrierStats{}, ErrUnknownResource
			}
		}
	}

	runtime := copyRuntimeMap(initial)
	if runtime == nil {
		runtime = make(map[string]resourceRuntime, len(p.resources))
	}
	for _, resource := range p.resources {
		if _, ok := runtime[resource.Name]; !ok {
			runtime[resource.Name] = resourceRuntime{}
		}
	}

	firstUse := make(map[string]int)
	used := make(map[string]bool)
	merged := 0
	for passIdx, pass := range p.passes {
		merged += pass.merged
		for _, access := range pass.accesses {
			used[access.resource] = true
			if _, ok := firstUse[access.resource]; !ok {
				firstUse[access.resource] = passIdx
			}
		}
	}

	aliasEdges := p.aliasEdges(firstUse)
	activeAliasGroups := len(aliasEdges.groups)
	barriers := make([]Barrier, 0)
	passNames := make([]string, 0, len(p.passes))

	for passIdx, pass := range p.passes {
		passNames = append(passNames, pass.name)

		for _, edge := range aliasEdges.at[passIdx] {
			from := runtime[edge.from]
			toState := StateUndefined
			for _, access := range pass.accesses {
				if access.resource == edge.to {
					toState = access.state
					break
				}
			}
			barriers = append(barriers, Barrier{
				Pass:      pass.name,
				Resource:  edge.to,
				Kind:      BarrierAlias,
				From:      from.state,
				To:        toState,
				FromQueue: from.queue,
				ToQueue:   pass.queue,
				Frame:     frame,
			})
		}

		for _, access := range pass.accesses {
			previous := runtime[access.resource]
			if previous.state != access.state && !(isReadOnlyState(previous.state) && isReadOnlyState(access.state)) {
				barriers = append(barriers, Barrier{
					Pass:      pass.name,
					Resource:  access.resource,
					Kind:      BarrierLayout,
					From:      previous.state,
					To:        access.state,
					FromQueue: previous.queue,
					ToQueue:   pass.queue,
					Frame:     frame,
				})
			}
			if previous.hasUse && previous.written && access.read {
				barriers = append(barriers, Barrier{
					Pass:      pass.name,
					Resource:  access.resource,
					Kind:      BarrierVisibility,
					From:      previous.state,
					To:        access.state,
					FromQueue: previous.queue,
					ToQueue:   pass.queue,
					Frame:     frame,
				})
			}
			if previous.hasUse && previous.queue != pass.queue {
				barriers = append(barriers, Barrier{
					Pass:      pass.name,
					Resource:  access.resource,
					Kind:      BarrierOwnership,
					From:      previous.state,
					To:        access.state,
					FromQueue: previous.queue,
					ToQueue:   pass.queue,
					Frame:     frame,
				})
			}
			previous.state = access.state
			previous.queue = pass.queue
			previous.written = access.write
			previous.hasUse = true
			runtime[access.resource] = previous
		}
	}

	planResources := make([]string, 0)
	for _, resource := range p.resources {
		if used[resource.Name] {
			planResources = append(planResources, resource.Name)
		}
	}
	plan := &BarrierPlan{
		Frame:     frame,
		Passes:    passNames,
		Resources: planResources,
		Barriers:  barriers,
	}
	stats := BarrierStats{
		Frame:             frame,
		Passes:            len(plan.Passes),
		CulledPasses:      p.culledPasses,
		Resources:         len(plan.Resources),
		Barriers:          len(plan.Barriers),
		AliasGroups:       activeAliasGroups,
		MergedTransitions: merged,
	}
	return plan, runtime, stats, nil
}

type aliasEdge struct {
	from string
	to   string
}

type aliasEdgeSet struct {
	at     map[int][]aliasEdge
	groups map[int]struct{}
}

func (p *PassBarrierPlanner) aliasEdges(firstUse map[string]int) aliasEdgeSet {
	result := aliasEdgeSet{
		at:     make(map[int][]aliasEdge),
		groups: make(map[int]struct{}),
	}

	for groupIdx, group := range p.aliasGroups {
		abandoned := false
		for _, pass := range p.passes {
			if !pass.external {
				continue
			}
			for _, access := range pass.accesses {
				if !access.read {
					continue
				}
				for _, member := range group.members {
					if access.resource == member {
						abandoned = true
						break
					}
				}
				if abandoned {
					break
				}
			}
			if abandoned {
				break
			}
		}
		if abandoned {
			continue
		}

		usedMembers := make([]string, 0, len(group.members))
		for _, member := range group.members {
			if _, ok := firstUse[member]; ok {
				usedMembers = append(usedMembers, member)
			}
		}
		if len(usedMembers) < 2 {
			continue
		}
		result.groups[groupIdx] = struct{}{}
		sort.SliceStable(usedMembers, func(i, j int) bool {
			return firstUse[usedMembers[i]] < firstUse[usedMembers[j]]
		})
		for i := 1; i < len(usedMembers); i++ {
			passIdx := firstUse[usedMembers[i]]
			result.at[passIdx] = append(result.at[passIdx], aliasEdge{
				from: usedMembers[i-1],
				to:   usedMembers[i],
			})
		}
	}
	return result
}

func isRedundantPass(pass passRecord) bool {
	if pass.external || len(pass.accesses) == 0 {
		return false
	}
	for _, access := range pass.accesses {
		if access.read || !access.write {
			return false
		}
	}
	return true
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (p *PassBarrierPlanner) initialRuntimeLocked() map[string]resourceRuntime {
	runtime := make(map[string]resourceRuntime, len(p.resources))
	for _, resource := range p.resources {
		if resource.Persistent {
			if previous, ok := p.resourceStates[resource.Name]; ok {
				runtime[resource.Name] = previous
			}
		}
	}
	return runtime
}

func copyRuntimeMap(source map[string]resourceRuntime) map[string]resourceRuntime {
	if source == nil {
		return nil
	}
	copyMap := make(map[string]resourceRuntime, len(source))
	for name, runtime := range source {
		copyMap[name] = runtime
	}
	return copyMap
}

func validState(state ResourceState) bool {
	return state >= StateUndefined && state <= StatePresent
}

func validQueue(queue QueueFamily) bool {
	return queue >= QueueGraphics && queue <= QueueTransfer
}

func isReadOnlyState(state ResourceState) bool {
	switch state {
	case StateShaderRead, StateCopySource, StatePresent:
		return true
	default:
		return false
	}
}

func alignAliasSize(size int64) (int64, bool) {
	if size < 0 {
		return 0, false
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	alignment := int64(AliasAlignment)
	if size > maxInt64-(alignment-1) {
		return 0, false
	}
	return ((size + alignment - 1) / alignment) * alignment, true
}

func clonePlan(plan *BarrierPlan) *BarrierPlan {
	if plan == nil {
		return nil
	}
	copyPlan := *plan
	if plan.Passes != nil {
		copyPlan.Passes = append([]string{}, plan.Passes...)
	}
	if plan.Resources != nil {
		copyPlan.Resources = append([]string{}, plan.Resources...)
	}
	if plan.Barriers != nil {
		copyPlan.Barriers = append([]Barrier{}, plan.Barriers...)
	}
	return &copyPlan
}

func validatePlan(plan *BarrierPlan, frame uint64) error {
	if plan.Frame != frame {
		return ErrBadSnapshot
	}
	for _, pass := range plan.Passes {
		if isBlank(pass) {
			return ErrBadSnapshot
		}
	}
	for _, resource := range plan.Resources {
		if isBlank(resource) {
			return ErrBadSnapshot
		}
	}
	for _, barrier := range plan.Barriers {
		if isBlank(barrier.Pass) || isBlank(barrier.Resource) ||
			!validState(barrier.From) || !validState(barrier.To) ||
			!validQueue(barrier.FromQueue) || !validQueue(barrier.ToQueue) ||
			barrier.Kind < BarrierLayout || barrier.Kind > BarrierAlias ||
			barrier.Frame != frame {
			return ErrBadSnapshot
		}
	}
	return nil
}
