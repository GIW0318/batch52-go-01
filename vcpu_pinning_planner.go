package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// VcpuPinningPlanner computes and tracks virtual cpu bindings.
type VcpuPinningPlanner struct {
}

// NewVcpuPinningPlanner builds an empty planner.
func NewVcpuPinningPlanner() *VcpuPinningPlanner {
	return &VcpuPinningPlanner{}
}

// SetPolicy replaces the active pinning policy.
func (p *VcpuPinningPlanner) SetPolicy(policy Policy) error {
	return errNotImplemented
}

// AddHost registers a host and its cpu topology.
func (p *VcpuPinningPlanner) AddHost(h Host) error {
	return errNotImplemented
}

// AddVM registers a virtual machine that will ask for a placement.
func (p *VcpuPinningPlanner) AddVM(v VM) error {
	return errNotImplemented
}

// Plan computes a placement for one virtual machine.
func (p *VcpuPinningPlanner) Plan(vm string) (Placement, error) {
	return Placement{}, errNotImplemented
}

// Apply commits a placement so its reservations become binding.
func (p *VcpuPinningPlanner) Apply(placementID string) error {
	return errNotImplemented
}

// Release drops the placement of one virtual machine and frees its cpus.
func (p *VcpuPinningPlanner) Release(vm string) error {
	return errNotImplemented
}

// Migrate plans a move of one virtual machine onto another host.
func (p *VcpuPinningPlanner) Migrate(vm, targetHost string) (Placement, error) {
	return Placement{}, errNotImplemented
}

// Explain reports how the latest placement of one virtual machine was built.
func (p *VcpuPinningPlanner) Explain(vm string) (Report, error) {
	return Report{}, errNotImplemented
}

// Validate re-checks a placement against the registered host topology.
func (p *VcpuPinningPlanner) Validate(placement Placement) error {
	return errNotImplemented
}

// ExportState serialises hosts, virtual machines, policy and placements.
func (p *VcpuPinningPlanner) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the planner state with a serialised snapshot.
func (p *VcpuPinningPlanner) ImportState(data []byte) error {
	return errNotImplemented
}
