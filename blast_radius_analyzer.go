package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidService    = errors.New("invalid service")
	ErrDuplicateService  = errors.New("duplicate service")
	ErrUnknownService    = errors.New("unknown service")
	ErrInvalidDependency = errors.New("invalid dependency")
	ErrSelfDependency    = errors.New("service depends on itself")
	ErrUnknownDependency = errors.New("unknown dependency")
	ErrInvalidDepth      = errors.New("invalid traversal depth")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrNoPath            = errors.New("no critical path")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	KindHard = "hard"
	KindSoft = "soft"

	MaxServices   = 48
	MaxEdges      = 128
	MaxDepthLimit = 16
	DefaultDepth  = 3
)

// Service is one node of the dependency graph.
type Service struct {
	Name     string
	Replicas int
	Zones    []string
	Declared bool
}

// Dependency is one directed edge: From depends on To.
type Dependency struct {
	From        string
	To          string
	Kind        string
	LatencyMs   int
	Criticality int
}

// Edge is a stored dependency edge with its attributes.
type Edge struct {
	From        string
	To          string
	Kind        string
	LatencyMs   int
	Criticality int
}

// Options tunes one impact query.
type Options struct {
	MaxDepth int
}

// Report carries impact or redundancy findings.
type Report struct {
	Service  string
	Hard     []string
	Soft     []string
	Depth    int
	Findings []string
}

// BlastRadiusAnalyzer walks the service dependency graph.
type BlastRadiusAnalyzer struct {
}

// NewBlastRadiusAnalyzer returns an empty analyzer.
func NewBlastRadiusAnalyzer() *BlastRadiusAnalyzer {
	return &BlastRadiusAnalyzer{}
}

// AddService registers one service.
func (a *BlastRadiusAnalyzer) AddService(s Service) error {
	return errNotImplemented
}

// AddDependency adds or replaces one dependency edge.
func (a *BlastRadiusAnalyzer) AddDependency(d Dependency) error {
	return errNotImplemented
}

// RemoveDependency removes one dependency edge.
func (a *BlastRadiusAnalyzer) RemoveDependency(d Dependency) error {
	return errNotImplemented
}

// Impact reports the dependents affected by a failure of the given service.
func (a *BlastRadiusAnalyzer) Impact(service string, opts Options) (Report, error) {
	return Report{}, errNotImplemented
}

// CriticalPath returns the highest weight dependency path between two services.
func (a *BlastRadiusAnalyzer) CriticalPath(from, to string) ([]string, error) {
	return nil, errNotImplemented
}

// Redundancy reports single replica, single zone and undeclared dependencies.
func (a *BlastRadiusAnalyzer) Redundancy(service string) (Report, error) {
	return Report{}, errNotImplemented
}

// FanIn lists edges whose target is the given service.
func (a *BlastRadiusAnalyzer) FanIn(service string) ([]Edge, error) {
	return nil, errNotImplemented
}

// Cycle returns the dependency cycles found in the graph.
func (a *BlastRadiusAnalyzer) Cycle() ([][]string, error) {
	return nil, errNotImplemented
}

// SetDepth sets the default traversal depth.
func (a *BlastRadiusAnalyzer) SetDepth(n int) error {
	return errNotImplemented
}

// Snapshot serialises the whole graph.
func (a *BlastRadiusAnalyzer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole graph from a snapshot payload.
func (a *BlastRadiusAnalyzer) Restore(data []byte) error {
	return errNotImplemented
}
