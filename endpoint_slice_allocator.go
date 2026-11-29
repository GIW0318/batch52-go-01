package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidService      = errors.New("invalid service declaration")
	ErrInvalidSelector     = errors.New("service selector must not be empty")
	ErrInvalidPort         = errors.New("invalid service port")
	ErrPortConflict        = errors.New("port name bound to different numbers")
	ErrServiceExists       = errors.New("service already declared")
	ErrInvalidPod          = errors.New("invalid pod")
	ErrPodNotFound         = errors.New("pod not found")
	ErrServiceNotFound     = errors.New("service not found")
	ErrInvalidLimit        = errors.New("max endpoints per slice must be positive")
	ErrInvalidTopologyMode = errors.New("unknown topology mode")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	TopologyNone = "none"
	TopologyZone = "zone"

	DefaultMaxPerSlice = 100
)

// Selector carries the label pairs a service matches against pod labels.
type Selector struct {
	MatchLabels map[string]string
}

// Port is one named service port.
type Port struct {
	Name   string
	Number int
}

// Service is the declaration an operator submits for one service.
type Service struct {
	Name      string
	Namespace string
	Selector  Selector
	Ports     []Port
}

// Pod is one backend instance known to the allocator ledger.
type Pod struct {
	UID                  string
	Namespace            string
	Labels               map[string]string
	Zone                 string
	Ready                bool
	Terminating          bool
	TerminationGraceSecs int
}

// Endpoint is one slice member.
type Endpoint struct {
	UID         string
	Zone        string
	Ready       bool
	Terminating bool
}

// Slice is one published endpoint slice of a service.
type Slice struct {
	Name      string
	Service   string
	Zone      string
	Version   int64
	Ports     []Port
	Endpoints []Endpoint
}

// Stats summarises the allocator ledger.
type Stats struct {
	Services  int
	Slices    int
	Endpoints int
}

// AllocatorConfig carries the slice capacity and topology mode defaults.
type AllocatorConfig struct {
	MaxPerSlice  int
	TopologyMode string
}

type EndpointSliceAllocator struct {
	cfg AllocatorConfig
}

func NewEndpointSliceAllocator(cfg AllocatorConfig) *EndpointSliceAllocator {
	return &EndpointSliceAllocator{cfg: cfg}
}

func (a *EndpointSliceAllocator) DeclareService(svc Service) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) UpsertPod(pod Pod) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) RemovePod(uid string) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) Rebuild(svc string) ([]Slice, error) {
	return nil, errNotImplemented
}

func (a *EndpointSliceAllocator) Slices(svc string) []Slice {
	return nil
}

func (a *EndpointSliceAllocator) SetMaxPerSlice(n int) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) SetTopologyMode(mode string) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) Drain(uid string) error {
	return errNotImplemented
}

func (a *EndpointSliceAllocator) Stats() Stats {
	return Stats{}
}

func (a *EndpointSliceAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *EndpointSliceAllocator) Restore(data []byte) error {
	return errNotImplemented
}
