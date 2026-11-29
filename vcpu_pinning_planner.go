package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var (
	ErrHostExists         = errors.New("host already registered")
	ErrHostNotFound       = errors.New("host not found")
	ErrInvalidHost        = errors.New("invalid host")
	ErrInvalidTopology    = errors.New("invalid cpu topology")
	ErrHostQuota          = errors.New("host quota exceeded")
	ErrVMExists           = errors.New("virtual machine already registered")
	ErrVMNotFound         = errors.New("virtual machine not found")
	ErrInvalidVM          = errors.New("invalid virtual machine")
	ErrVCPULimit          = errors.New("virtual cpu count exceeds limit")
	ErrNoCapacity         = errors.New("no free physical core")
	ErrOvercommitExceeded = errors.New("overcommit ratio exceeded")
	ErrPlacementNotFound  = errors.New("placement not found")
	ErrPlacementApplied   = errors.New("placement already applied")
	ErrInvalidPlacement   = errors.New("invalid placement")
	ErrInvalidPolicy      = errors.New("invalid pinning policy")
	ErrMigrationRejected  = errors.New("migration rejected by target host")
	ErrBadState           = errors.New("malformed state payload")
)

// Pinning modes understood by SetPolicy.
const (
	ModeExclusive = "exclusive"
	ModeShared    = "shared"
)

const stateVersion = 1

// Policy controls how virtual cpus are placed on physical cpus.
type Policy struct {
	Mode            string
	Overcommit      float64
	MaxHosts        int
	MaxVCPUsPerVM   int
	MaxCoresPerHost int
}

// CPU is one hardware thread as exposed by the host topology.
type CPU struct {
	ID       int
	Socket   int
	Core     int
	Sibling  int
	NUMANode int
}

// Host is one physical machine with its cpu topology.
type Host struct {
	ID   string
	CPUs []CPU
}

// VM is one virtual machine that needs virtual cpus pinned.
type VM struct {
	ID       string
	VCPUs    int
	NUMANode int
	Host     string
}

// Pin binds one virtual cpu to one hardware thread.
type Pin struct {
	VCPU int
	CPU  int
}

// Placement is a complete binding plan for one virtual machine.
type Placement struct {
	ID       string
	VM       string
	Host     string
	Mode     string
	Pins     []Pin
	Degraded bool
	Applied  bool
}

// Report explains how a placement was derived.
type Report struct {
	VM        string
	Host      string
	Requested int
	Local     int
	Remote    int
	Degraded  bool
}

type coreKey struct {
	socket int
	core   int
}

type physicalCore struct {
	cpus  []CPU
	pin   CPU
	node  int
	order int
}

type hostState struct {
	host      Host
	cores     []physicalCore
	byCPU     map[int]CPU
	coreByCPU map[int]int
	coreByKey map[coreKey]int
}

type placementRecord struct {
	placement Placement
}

type plannerSnapshot struct {
	Policy     Policy      `json:"policy"`
	PolicySet  bool        `json:"policy_set"`
	Hosts      []Host      `json:"hosts"`
	VMs        []VM        `json:"vms"`
	Placements []Placement `json:"placements"`
	NextID     uint64      `json:"next_id"`
}

type stateEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

// VcpuPinningPlanner computes and tracks virtual cpu bindings.
type VcpuPinningPlanner struct {
	mu sync.RWMutex

	policy    Policy
	policySet bool

	hosts map[string]*hostState
	vms   map[string]VM

	placements  map[string]*placementRecord
	vmPlacement map[string]string
	nextID      uint64
}

// NewVcpuPinningPlanner builds an empty planner.
func NewVcpuPinningPlanner() *VcpuPinningPlanner {
	return newEmptyPlanner()
}

func newEmptyPlanner() *VcpuPinningPlanner {
	return &VcpuPinningPlanner{
		hosts:       make(map[string]*hostState),
		vms:         make(map[string]VM),
		placements:  make(map[string]*placementRecord),
		vmPlacement: make(map[string]string),
	}
}

func (p *VcpuPinningPlanner) ensureMapsLocked() {
	if p.hosts == nil {
		p.hosts = make(map[string]*hostState)
	}
	if p.vms == nil {
		p.vms = make(map[string]VM)
	}
	if p.placements == nil {
		p.placements = make(map[string]*placementRecord)
	}
	if p.vmPlacement == nil {
		p.vmPlacement = make(map[string]string)
	}
}

// SetPolicy replaces the active pinning policy.
func (p *VcpuPinningPlanner) SetPolicy(policy Policy) error {
	if err := validatePolicy(policy); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureMapsLocked()

	if len(p.hosts) > policy.MaxHosts {
		return ErrInvalidPolicy
	}
	for _, hs := range p.hosts {
		if len(hs.cores) > policy.MaxCoresPerHost {
			return ErrInvalidPolicy
		}
	}
	for _, vm := range p.vms {
		if vm.VCPUs > policy.MaxVCPUsPerVM {
			return ErrInvalidPolicy
		}
	}

	oldPolicy := p.policy
	oldPolicySet := p.policySet
	p.policy = policy
	p.policySet = true
	if err := p.validateReservationsLocked(); err != nil {
		p.policy = oldPolicy
		p.policySet = oldPolicySet
		return ErrInvalidPolicy
	}
	return nil
}

func validatePolicy(policy Policy) error {
	if policy.Mode != ModeExclusive && policy.Mode != ModeShared {
		return ErrInvalidPolicy
	}
	if math.IsNaN(policy.Overcommit) || math.IsInf(policy.Overcommit, 0) || policy.Overcommit < 1 {
		return ErrInvalidPolicy
	}
	if policy.MaxHosts < 0 || policy.MaxVCPUsPerVM < 0 || policy.MaxCoresPerHost < 0 {
		return ErrInvalidPolicy
	}
	return nil
}

// AddHost registers a host and its cpu topology.
func (p *VcpuPinningPlanner) AddHost(h Host) error {
	if h.ID == "" {
		return ErrInvalidHost
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureMapsLocked()

	if _, ok := p.hosts[h.ID]; ok {
		return ErrHostExists
	}

	maxCores := int(^uint(0) >> 1)
	if p.policySet {
		maxCores = p.policy.MaxCoresPerHost
	}
	hs, err := buildHostState(h, maxCores)
	if err != nil {
		return err
	}
	if !p.policySet {
		return ErrInvalidPolicy
	}
	if len(p.hosts) >= p.policy.MaxHosts {
		return ErrHostQuota
	}
	p.hosts[h.ID] = hs
	return nil
}

func buildHostState(h Host, maxCores int) (*hostState, error) {
	if h.ID == "" {
		return nil, ErrInvalidHost
	}
	if len(h.CPUs) == 0 {
		return nil, ErrInvalidTopology
	}

	hs := &hostState{
		host:      cloneHost(h),
		cores:     make([]physicalCore, 0),
		byCPU:     make(map[int]CPU, len(h.CPUs)),
		coreByCPU: make(map[int]int, len(h.CPUs)),
		coreByKey: make(map[coreKey]int),
	}

	for _, cpu := range h.CPUs {
		if _, exists := hs.byCPU[cpu.ID]; exists {
			return nil, ErrInvalidTopology
		}
		hs.byCPU[cpu.ID] = cpu

		key := coreKey{socket: cpu.Socket, core: cpu.Core}
		coreIndex, exists := hs.coreByKey[key]
		if !exists {
			coreIndex = len(hs.cores)
			hs.coreByKey[key] = coreIndex
			hs.cores = append(hs.cores, physicalCore{
				pin:   cpu,
				node:  cpu.NUMANode,
				order: coreIndex,
			})
		}
		hs.cores[coreIndex].cpus = append(hs.cores[coreIndex].cpus, cpu)
		if hs.cores[coreIndex].pin.Sibling != 0 && cpu.Sibling == 0 {
			hs.cores[coreIndex].pin = cpu
		}
		hs.coreByCPU[cpu.ID] = coreIndex
	}

	if len(hs.cores) > maxCores {
		return nil, ErrHostQuota
	}
	return hs, nil
}

func cloneHost(h Host) Host {
	cloned := h
	cloned.CPUs = append([]CPU(nil), h.CPUs...)
	return cloned
}

// AddVM registers a virtual machine that will ask for a placement.
func (p *VcpuPinningPlanner) AddVM(v VM) error {
	if v.ID == "" {
		return ErrInvalidVM
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureMapsLocked()

	if _, exists := p.vms[v.ID]; exists {
		return ErrVMExists
	}
	if _, exists := p.hosts[v.Host]; !exists {
		return ErrHostNotFound
	}
	if v.VCPUs <= 0 {
		return ErrInvalidVM
	}
	if !p.policySet {
		return ErrInvalidPolicy
	}
	if v.VCPUs > p.policy.MaxVCPUsPerVM {
		return ErrVCPULimit
	}

	p.vms[v.ID] = v
	return nil
}

// Plan computes a placement for one virtual machine.
func (p *VcpuPinningPlanner) Plan(vm string) (Placement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	v, ok := p.vms[vm]
	if !ok {
		return Placement{}, ErrVMNotFound
	}
	if existingID := p.vmPlacement[vm]; existingID != "" {
		if rec := p.placements[existingID]; rec != nil {
			return clonePlacement(rec.placement), nil
		}
	}
	if !p.policySet {
		return Placement{}, ErrInvalidPolicy
	}

	hs, ok := p.hosts[v.Host]
	if !ok {
		return Placement{}, ErrHostNotFound
	}

	sequence := p.nextID + 1
	var placement Placement
	var err error
	switch p.policy.Mode {
	case ModeExclusive:
		placement, err = p.planExclusive(v, hs, "", sequence)
	case ModeShared:
		placement, err = p.planShared(v, hs, 0, 0, false, "", sequence)
	default:
		return Placement{}, ErrInvalidPolicy
	}
	if err != nil {
		return Placement{}, err
	}

	stored := p.storePlacement(placement, sequence)
	return clonePlacement(stored), nil
}

func (p *VcpuPinningPlanner) planExclusive(v VM, hs *hostState, excludePlacement string, sequence uint64) (Placement, error) {
	requested := v.VCPUs
	used := p.usedCores(hs, excludePlacement)

	local := make([]int, 0, len(hs.cores))
	remote := make([]int, 0, len(hs.cores))
	for index := range hs.cores {
		if used[index] {
			continue
		}
		if hs.cores[index].node == v.NUMANode {
			local = append(local, index)
		} else {
			remote = append(remote, index)
		}
	}
	if len(local)+len(remote) < requested {
		return Placement{}, ErrNoCapacity
	}

	chosen := make([]int, 0, requested)
	takeLocal := requested
	if takeLocal > len(local) {
		takeLocal = len(local)
	}
	chosen = append(chosen, local[:takeLocal]...)
	chosen = append(chosen, remote[:requested-takeLocal]...)

	pins := make([]Pin, 0, requested)
	for vcpu, coreIndex := range chosen {
		pins = append(pins, Pin{VCPU: vcpu, CPU: hs.cores[coreIndex].pin.ID})
	}

	return Placement{
		ID:       p.placementIDForSequence(sequence),
		VM:       v.ID,
		Host:     hs.host.ID,
		Mode:     ModeExclusive,
		Pins:     pins,
		Degraded: takeLocal < requested,
	}, nil
}

func (p *VcpuPinningPlanner) planShared(v VM, hs *hostState, localRequired, remoteRequired int, exact bool, excludePlacement string, sequence uint64) (Placement, error) {
	requested := v.VCPUs
	if exact {
		requested = localRequired + remoteRequired
	}

	blockedCores := p.exclusiveCores(hs, excludePlacement)
	usage := p.sharedUsage(hs, excludePlacement)

	capacity := p.sharedCapacity(hs, blockedCores)
	usedTotal := 0
	for _, count := range usage {
		usedTotal += count
	}
	if requested > capacity-usedTotal {
		return Placement{}, ErrOvercommitExceeded
	}

	perThread := sharedPerThreadLimit(p.policy.Overcommit)
	localSlots := 0
	remoteSlots := 0
	for _, cpu := range hs.host.CPUs {
		if blockedCores[hs.coreByCPU[cpu.ID]] {
			continue
		}
		slots := perThread - usage[cpu.ID]
		if slots <= 0 {
			continue
		}
		if cpu.NUMANode == v.NUMANode {
			localSlots += slots
		} else {
			remoteSlots += slots
		}
	}

	if exact {
		if localSlots < localRequired || remoteSlots < remoteRequired {
			return Placement{}, ErrOvercommitExceeded
		}
	} else {
		localRequired = requested
		if localRequired > localSlots {
			localRequired = localSlots
		}
		remoteRequired = requested - localRequired
		if remoteRequired > remoteSlots {
			return Placement{}, ErrOvercommitExceeded
		}
	}

	pins := make([]Pin, 0, requested)
	vcpu := 0
	for i := 0; i < localRequired; i++ {
		cpu, ok := chooseSharedCPU(hs, usage, blockedCores, perThread, v.NUMANode, true)
		if !ok {
			return Placement{}, ErrOvercommitExceeded
		}
		usage[cpu]++
		pins = append(pins, Pin{VCPU: vcpu, CPU: cpu})
		vcpu++
	}
	for i := 0; i < remoteRequired; i++ {
		cpu, ok := chooseSharedCPU(hs, usage, blockedCores, perThread, v.NUMANode, false)
		if !ok {
			return Placement{}, ErrOvercommitExceeded
		}
		usage[cpu]++
		pins = append(pins, Pin{VCPU: vcpu, CPU: cpu})
		vcpu++
	}

	return Placement{
		ID:       p.placementIDForSequence(sequence),
		VM:       v.ID,
		Host:     hs.host.ID,
		Mode:     ModeShared,
		Pins:     pins,
		Degraded: remoteRequired > 0,
	}, nil
}

func chooseSharedCPU(hs *hostState, usage map[int]int, blocked map[int]bool, perThread int, localNode int, local bool) (int, bool) {
	bestID := 0
	bestUsage := int(^uint(0) >> 1)
	found := false
	for _, cpu := range hs.host.CPUs {
		if (cpu.NUMANode == localNode) != local {
			continue
		}
		if blocked[hs.coreByCPU[cpu.ID]] {
			continue
		}
		if usage[cpu.ID] >= perThread {
			continue
		}
		if !found || usage[cpu.ID] < bestUsage {
			found = true
			bestID = cpu.ID
			bestUsage = usage[cpu.ID]
		}
	}
	return bestID, found
}

func (p *VcpuPinningPlanner) storePlacement(placement Placement, sequence uint64) Placement {
	if sequence <= p.nextID {
		sequence = p.nextID + 1
	}
	for p.placements[p.placementIDForSequence(sequence)] != nil {
		sequence++
	}
	p.nextID = sequence
	placement.ID = p.placementIDForSequence(sequence)
	placement.Pins = append([]Pin(nil), placement.Pins...)
	p.placements[placement.ID] = &placementRecord{placement: placement}
	p.vmPlacement[placement.VM] = placement.ID
	return placement
}

func (p *VcpuPinningPlanner) placementIDForSequence(sequence uint64) string {
	return "placement-" + uintToString(sequence)
}

func uintToString(value uint64) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	index := len(buf)
	for value > 0 {
		index--
		buf[index] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[index:])
}

func (p *VcpuPinningPlanner) usedCores(hs *hostState, excludePlacement string) map[int]bool {
	used := make(map[int]bool)
	for placementID, rec := range p.placements {
		if placementID == excludePlacement || rec.placement.Host != hs.host.ID {
			continue
		}
		for _, pin := range rec.placement.Pins {
			if coreIndex, ok := hs.coreByCPU[pin.CPU]; ok {
				used[coreIndex] = true
			}
		}
	}
	return used
}

func (p *VcpuPinningPlanner) exclusiveCores(hs *hostState, excludePlacement string) map[int]bool {
	blocked := make(map[int]bool)
	for placementID, rec := range p.placements {
		if placementID == excludePlacement || rec.placement.Host != hs.host.ID || rec.placement.Mode != ModeExclusive {
			continue
		}
		for _, pin := range rec.placement.Pins {
			if coreIndex, ok := hs.coreByCPU[pin.CPU]; ok {
				blocked[coreIndex] = true
			}
		}
	}
	return blocked
}

func (p *VcpuPinningPlanner) sharedUsage(hs *hostState, excludePlacement string) map[int]int {
	usage := make(map[int]int)
	for placementID, rec := range p.placements {
		if placementID == excludePlacement || rec.placement.Host != hs.host.ID || rec.placement.Mode != ModeShared {
			continue
		}
		for _, pin := range rec.placement.Pins {
			if _, ok := hs.byCPU[pin.CPU]; ok {
				usage[pin.CPU]++
			}
		}
	}
	return usage
}

func (p *VcpuPinningPlanner) sharedCapacity(hs *hostState, blocked map[int]bool) int {
	availableThreads := 0
	for _, cpu := range hs.host.CPUs {
		if !blocked[hs.coreByCPU[cpu.ID]] {
			availableThreads++
		}
	}
	return scaledCapacity(availableThreads, p.policy.Overcommit)
}

func scaledCapacity(threads int, overcommit float64) int {
	if threads <= 0 || overcommit <= 0 {
		return 0
	}
	value := float64(threads) * overcommit
	maxInt := int(^uint(0) >> 1)
	if value >= float64(maxInt) {
		return maxInt
	}
	return int(math.Floor(value + 1e-9))
}

func sharedPerThreadLimit(overcommit float64) int {
	if overcommit <= 1 {
		return 1
	}
	maxInt := int(^uint(0) >> 1)
	if overcommit >= float64(maxInt) {
		return maxInt
	}
	limit := int(math.Ceil(overcommit - 1e-9))
	if limit < 1 {
		return 1
	}
	return limit
}

func clonePlacement(placement Placement) Placement {
	cloned := placement
	cloned.Pins = append([]Pin(nil), placement.Pins...)
	return cloned
}

// Apply commits a placement so its reservations become binding.
func (p *VcpuPinningPlanner) Apply(placementID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	rec, ok := p.placements[placementID]
	if !ok {
		return ErrPlacementNotFound
	}
	if rec.placement.Applied {
		return ErrPlacementApplied
	}
	rec.placement.Applied = true
	return nil
}

// Release drops the placement of one virtual machine and frees its cpus.
func (p *VcpuPinningPlanner) Release(vm string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.vms[vm]; !ok {
		return ErrVMNotFound
	}
	placementID := p.vmPlacement[vm]
	if placementID == "" {
		return ErrPlacementNotFound
	}
	if _, ok := p.placements[placementID]; !ok {
		delete(p.vmPlacement, vm)
		return ErrPlacementNotFound
	}
	delete(p.placements, placementID)
	delete(p.vmPlacement, vm)
	return nil
}

// Migrate plans a move of one virtual machine onto another host.
func (p *VcpuPinningPlanner) Migrate(vm, targetHost string) (Placement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	v, ok := p.vms[vm]
	if !ok {
		return Placement{}, ErrVMNotFound
	}
	target, ok := p.hosts[targetHost]
	if !ok {
		return Placement{}, ErrHostNotFound
	}

	oldID := p.vmPlacement[vm]
	if oldID == "" {
		return Placement{}, ErrPlacementNotFound
	}
	oldRec, ok := p.placements[oldID]
	if !ok {
		return Placement{}, ErrPlacementNotFound
	}
	old := oldRec.placement
	if targetHost == old.Host {
		return clonePlacement(old), nil
	}
	if len(old.Pins) != v.VCPUs {
		return Placement{}, ErrMigrationRejected
	}

	source, ok := p.hosts[old.Host]
	if !ok {
		return Placement{}, ErrMigrationRejected
	}
	localRequired, remoteRequired, ok := localityProfile(v, source, old)
	if !ok {
		return Placement{}, ErrMigrationRejected
	}

	sequence := p.nextID + 1
	var migrated Placement
	var err error
	switch old.Mode {
	case ModeExclusive:
		migrated, err = p.migrateExclusive(v, target, localRequired, remoteRequired, old.Applied, sequence)
	case ModeShared:
		migrated, err = p.migrateShared(v, target, localRequired, remoteRequired, old.Applied, sequence)
	default:
		return Placement{}, ErrMigrationRejected
	}
	if err != nil {
		return Placement{}, ErrMigrationRejected
	}

	delete(p.placements, oldID)
	delete(p.vmPlacement, vm)
	migrated = p.storePlacement(migrated, sequence)
	v.Host = targetHost
	p.vms[vm] = v
	return clonePlacement(migrated), nil
}

func localityProfile(v VM, source *hostState, placement Placement) (int, int, bool) {
	local := 0
	remote := 0
	for _, pin := range placement.Pins {
		cpu, ok := source.byCPU[pin.CPU]
		if !ok {
			return 0, 0, false
		}
		if cpu.NUMANode == v.NUMANode {
			local++
		} else {
			remote++
		}
	}
	return local, remote, local+remote == v.VCPUs
}

func (p *VcpuPinningPlanner) migrateExclusive(v VM, hs *hostState, localRequired, remoteRequired int, applied bool, sequence uint64) (Placement, error) {
	used := p.usedCores(hs, "")
	local := make([]int, 0, len(hs.cores))
	remote := make([]int, 0, len(hs.cores))
	for index := range hs.cores {
		if used[index] {
			continue
		}
		if hs.cores[index].node == v.NUMANode {
			local = append(local, index)
		} else {
			remote = append(remote, index)
		}
	}
	if len(local) < localRequired || len(remote) < remoteRequired {
		return Placement{}, ErrMigrationRejected
	}

	chosen := append([]int(nil), local[:localRequired]...)
	chosen = append(chosen, remote[:remoteRequired]...)
	pins := make([]Pin, 0, len(chosen))
	for vcpu, coreIndex := range chosen {
		pins = append(pins, Pin{VCPU: vcpu, CPU: hs.cores[coreIndex].pin.ID})
	}
	return Placement{
		ID:       p.placementIDForSequence(sequence),
		VM:       v.ID,
		Host:     hs.host.ID,
		Mode:     ModeExclusive,
		Pins:     pins,
		Degraded: remoteRequired > 0,
		Applied:  applied,
	}, nil
}

func (p *VcpuPinningPlanner) migrateShared(v VM, hs *hostState, localRequired, remoteRequired int, applied bool, sequence uint64) (Placement, error) {
	blocked := p.exclusiveCores(hs, "")
	usage := p.sharedUsage(hs, "")
	capacity := p.sharedCapacity(hs, blocked)
	usedTotal := 0
	for _, count := range usage {
		usedTotal += count
	}
	requested := localRequired + remoteRequired
	if requested > capacity-usedTotal {
		return Placement{}, ErrMigrationRejected
	}

	perThread := sharedPerThreadLimit(p.policy.Overcommit)
	localSlots := 0
	remoteSlots := 0
	for _, cpu := range hs.host.CPUs {
		if blocked[hs.coreByCPU[cpu.ID]] {
			continue
		}
		slots := perThread - usage[cpu.ID]
		if slots <= 0 {
			continue
		}
		if cpu.NUMANode == v.NUMANode {
			localSlots += slots
		} else {
			remoteSlots += slots
		}
	}
	if localSlots < localRequired || remoteSlots < remoteRequired {
		return Placement{}, ErrMigrationRejected
	}

	pins := make([]Pin, 0, requested)
	vcpu := 0
	for i := 0; i < localRequired; i++ {
		cpu, ok := chooseSharedCPU(hs, usage, blocked, perThread, v.NUMANode, true)
		if !ok {
			return Placement{}, ErrMigrationRejected
		}
		usage[cpu]++
		pins = append(pins, Pin{VCPU: vcpu, CPU: cpu})
		vcpu++
	}
	for i := 0; i < remoteRequired; i++ {
		cpu, ok := chooseSharedCPU(hs, usage, blocked, perThread, v.NUMANode, false)
		if !ok {
			return Placement{}, ErrMigrationRejected
		}
		usage[cpu]++
		pins = append(pins, Pin{VCPU: vcpu, CPU: cpu})
		vcpu++
	}
	return Placement{
		ID:       p.placementIDForSequence(sequence),
		VM:       v.ID,
		Host:     hs.host.ID,
		Mode:     ModeShared,
		Pins:     pins,
		Degraded: remoteRequired > 0,
		Applied:  applied,
	}, nil
}

// Explain reports how the latest placement of one virtual machine was built.
func (p *VcpuPinningPlanner) Explain(vm string) (Report, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	v, ok := p.vms[vm]
	if !ok {
		return Report{}, ErrVMNotFound
	}
	placementID := p.vmPlacement[vm]
	rec := p.placements[placementID]
	if rec == nil {
		return Report{}, ErrPlacementNotFound
	}
	hs := p.hosts[rec.placement.Host]
	if hs == nil {
		return Report{}, ErrInvalidPlacement
	}

	local := 0
	remote := 0
	for _, pin := range rec.placement.Pins {
		cpu, ok := hs.byCPU[pin.CPU]
		if !ok {
			return Report{}, ErrInvalidPlacement
		}
		if cpu.NUMANode == v.NUMANode {
			local++
		} else {
			remote++
		}
	}
	return Report{
		VM:        v.ID,
		Host:      rec.placement.Host,
		Requested: v.VCPUs,
		Local:     local,
		Remote:    remote,
		Degraded:  rec.placement.Degraded,
	}, nil
}

// Validate re-checks a placement against the registered host topology.
func (p *VcpuPinningPlanner) Validate(placement Placement) error {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return p.validatePlacementLocked(placement)
}

func (p *VcpuPinningPlanner) validatePlacementLocked(placement Placement) error {
	vm, ok := p.vms[placement.VM]
	if !ok {
		return ErrInvalidPlacement
	}
	hs, ok := p.hosts[placement.Host]
	if !ok {
		return ErrInvalidPlacement
	}
	if placement.Mode != ModeExclusive && placement.Mode != ModeShared {
		return ErrInvalidPlacement
	}
	if len(placement.Pins) != vm.VCPUs {
		return ErrInvalidPlacement
	}

	seenVCPU := make(map[int]bool, len(placement.Pins))
	seenCPU := make(map[int]bool, len(placement.Pins))
	seenCore := make(map[int]bool, len(placement.Pins))
	for _, pin := range placement.Pins {
		if pin.VCPU < 0 || pin.VCPU >= vm.VCPUs || seenVCPU[pin.VCPU] {
			return ErrInvalidPlacement
		}
		seenVCPU[pin.VCPU] = true
		if _, ok := hs.byCPU[pin.CPU]; !ok {
			return ErrInvalidPlacement
		}
		if placement.Mode == ModeExclusive {
			if seenCPU[pin.CPU] {
				return ErrInvalidPlacement
			}
			seenCPU[pin.CPU] = true
			coreIndex := hs.coreByCPU[pin.CPU]
			if seenCore[coreIndex] {
				return ErrInvalidPlacement
			}
			seenCore[coreIndex] = true
		}
	}
	return nil
}

// ExportState serialises hosts, virtual machines, policy and placements.
func (p *VcpuPinningPlanner) ExportState() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	snapshot := plannerSnapshot{
		Policy:    p.policy,
		PolicySet: p.policySet,
		NextID:    p.nextID,
	}
	hostIDs := make([]string, 0, len(p.hosts))
	for id := range p.hosts {
		hostIDs = append(hostIDs, id)
	}
	sort.Strings(hostIDs)
	for _, id := range hostIDs {
		snapshot.Hosts = append(snapshot.Hosts, cloneHost(p.hosts[id].host))
	}

	vmIDs := make([]string, 0, len(p.vms))
	for id := range p.vms {
		vmIDs = append(vmIDs, id)
	}
	sort.Strings(vmIDs)
	for _, id := range vmIDs {
		snapshot.VMs = append(snapshot.VMs, p.vms[id])
	}

	placementIDs := make([]string, 0, len(p.placements))
	for id := range p.placements {
		placementIDs = append(placementIDs, id)
	}
	sort.Slice(placementIDs, func(i, j int) bool {
		return placementSequence(placementIDs[i]) < placementSequence(placementIDs[j])
	})
	for _, id := range placementIDs {
		snapshot.Placements = append(snapshot.Placements, clonePlacement(p.placements[id].placement))
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := stateEnvelope{
		Magic:    "vcpu-pinning-planner",
		Version:  stateVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func placementSequence(id string) uint64 {
	const prefix = "placement-"
	if len(id) <= len(prefix) || id[:len(prefix)] != prefix {
		return 0
	}
	var value uint64
	for _, char := range id[len(prefix):] {
		if char < '0' || char > '9' {
			return 0
		}
		value = value*10 + uint64(char-'0')
	}
	return value
}

// ImportState replaces the planner state with a serialised snapshot.
func (p *VcpuPinningPlanner) ImportState(data []byte) error {
	if len(data) == 0 {
		return ErrBadState
	}

	var envelope stateEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadState
	}
	if envelope.Magic != "vcpu-pinning-planner" || envelope.Version != stateVersion || len(envelope.Payload) == 0 {
		return ErrBadState
	}
	sum := sha256.Sum256(envelope.Payload)
	if !constantTimeStringEqual(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadState
	}

	var snapshot plannerSnapshot
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadState
	}
	restored, err := restorePlanner(snapshot)
	if err != nil {
		return ErrBadState
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.policy = restored.policy
	p.policySet = restored.policySet
	p.hosts = restored.hosts
	p.vms = restored.vms
	p.placements = restored.placements
	p.vmPlacement = restored.vmPlacement
	p.nextID = restored.nextID
	return nil
}

func constantTimeStringEqual(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	var different byte
	for i := 0; i < len(left); i++ {
		different |= left[i] ^ right[i]
	}
	return different == 0
}

func restorePlanner(snapshot plannerSnapshot) (*VcpuPinningPlanner, error) {
	restored := newEmptyPlanner()
	restored.policy = snapshot.Policy
	restored.policySet = snapshot.PolicySet
	restored.nextID = snapshot.NextID

	if restored.policySet {
		if err := validatePolicy(restored.policy); err != nil {
			return nil, err
		}
	} else if len(snapshot.Hosts) != 0 || len(snapshot.VMs) != 0 || len(snapshot.Placements) != 0 {
		return nil, ErrBadState
	}

	if restored.policySet && len(snapshot.Hosts) > restored.policy.MaxHosts {
		return nil, ErrBadState
	}
	for _, host := range snapshot.Hosts {
		if _, exists := restored.hosts[host.ID]; exists {
			return nil, ErrBadState
		}
		hs, err := buildHostState(host, restored.policy.MaxCoresPerHost)
		if err != nil {
			return nil, err
		}
		restored.hosts[host.ID] = hs
	}

	for _, vm := range snapshot.VMs {
		if vm.ID == "" {
			return nil, ErrBadState
		}
		if _, exists := restored.vms[vm.ID]; exists {
			return nil, ErrBadState
		}
		if _, exists := restored.hosts[vm.Host]; !exists {
			return nil, ErrBadState
		}
		if vm.VCPUs <= 0 || vm.VCPUs > restored.policy.MaxVCPUsPerVM {
			return nil, ErrBadState
		}
		restored.vms[vm.ID] = vm
	}

	maxSequence := uint64(0)
	for _, placement := range snapshot.Placements {
		if placement.ID == "" {
			return nil, ErrBadState
		}
		if _, exists := restored.placements[placement.ID]; exists {
			return nil, ErrBadState
		}
		if _, exists := restored.vmPlacement[placement.VM]; exists {
			return nil, ErrBadState
		}
		if err := restored.validatePlacementLocked(placement); err != nil {
			return nil, ErrBadState
		}
		vm := restored.vms[placement.VM]
		if placement.Host != vm.Host {
			return nil, ErrBadState
		}
		restored.placements[placement.ID] = &placementRecord{placement: clonePlacement(placement)}
		restored.vmPlacement[placement.VM] = placement.ID
		if sequence := placementSequence(placement.ID); sequence > maxSequence {
			maxSequence = sequence
		}
	}
	if restored.nextID < maxSequence {
		restored.nextID = maxSequence
	}
	if err := restored.validateReservationsLocked(); err != nil {
		return nil, err
	}
	return restored, nil
}

func (p *VcpuPinningPlanner) validateReservationsLocked() error {
	for _, hs := range p.hosts {
		sharedUsage := make(map[int]int)
		reservedCores := make(map[int]string)
		for _, rec := range p.placements {
			placement := rec.placement
			if placement.Host != hs.host.ID {
				continue
			}
			switch placement.Mode {
			case ModeExclusive:
				for _, pin := range placement.Pins {
					coreIndex := hs.coreByCPU[pin.CPU]
					if owner, exists := reservedCores[coreIndex]; exists && owner != placement.ID {
						return ErrBadState
					}
					reservedCores[coreIndex] = placement.ID
				}
			case ModeShared:
				for _, pin := range placement.Pins {
					sharedUsage[pin.CPU]++
				}
			}
		}
		for cpuID := range sharedUsage {
			coreIndex := hs.coreByCPU[cpuID]
			if reservedCores[coreIndex] != "" {
				return ErrBadState
			}
		}
		blocked := make(map[int]bool)
		for coreIndex := range reservedCores {
			blocked[coreIndex] = true
		}
		if p.policy.Mode == ModeShared && len(sharedUsage) > 0 {
			used := 0
			perThread := sharedPerThreadLimit(p.policy.Overcommit)
			for _, count := range sharedUsage {
				if count > perThread {
					return ErrBadState
				}
				used += count
			}
			if used > p.sharedCapacity(hs, blocked) {
				return ErrBadState
			}
		}
	}
	return nil
}
