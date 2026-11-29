package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// PassBarrierPlanner collects pass and resource declarations and compiles
// them into a barrier-annotated submission sequence.
type PassBarrierPlanner struct {
	maxPasses    int
	maxResources int
}

// NewPassBarrierPlanner returns a planner with hard pass and resource budgets.
func NewPassBarrierPlanner(maxPasses, maxResources int) (*PassBarrierPlanner, error) {
	return nil, errNotImplemented
}

// AddPass appends one pass in submission order.
func (p *PassBarrierPlanner) AddPass(desc PassDesc) error {
	return errNotImplemented
}

// DeclareResource registers a resource that passes may reference.
func (p *PassBarrierPlanner) DeclareResource(desc ResourceDesc) error {
	return errNotImplemented
}

// EnableAliasing places the named resources into one alias group.
func (p *PassBarrierPlanner) EnableAliasing(group string, members []string) error {
	return errNotImplemented
}

// Compile validates every declaration and produces the barrier plan.
func (p *PassBarrierPlanner) Compile(frame uint64) (*BarrierPlan, error) {
	return nil, errNotImplemented
}

// Plan returns the most recent successful plan.
func (p *PassBarrierPlanner) Plan() *BarrierPlan {
	return nil
}

// BarriersFor returns the barriers attached to one pass in emission order.
func (p *PassBarrierPlanner) BarriersFor(pass string) []Barrier {
	return nil
}

// CullRedundant drops write-only passes that nothing outside the graph consumes.
func (p *PassBarrierPlanner) CullRedundant() int {
	return 0
}

// Stats returns counters for the most recent successful compile.
func (p *PassBarrierPlanner) Stats() BarrierStats {
	return BarrierStats{}
}

// Snapshot serialises registrations, per-resource state and the last plan.
func (p *PassBarrierPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *PassBarrierPlanner) Restore(data []byte) error {
	return errNotImplemented
}
