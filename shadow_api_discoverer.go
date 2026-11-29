package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRecord   = errors.New("invalid access record")
	ErrInvalidMethod   = errors.New("invalid http method")
	ErrInvalidPath     = errors.New("invalid path")
	ErrDuplicateSpec   = errors.New("duplicate endpoint spec")
	ErrUnknownEndpoint = errors.New("unknown endpoint")
	ErrInvalidReason   = errors.New("invalid retirement reason")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Endpoint states reported by Classify.
const (
	StateShadow         State = "shadow"
	StateRegistered     State = "registered"
	StateDormant        State = "dormant"
	StateMethodMismatch State = "method_mismatch"
	StateRetired        State = "retired"
)

// State is the lifecycle classification of one endpoint.
type State string

// Delta kinds reported by Compare.
const (
	DeltaNew            = "new"
	DeltaUnregistered   = "unregistered"
	DeltaDormant        = "dormant"
	DeltaMethodMismatch = "method_mismatch"
)

// Placeholders used by path normalization.
const (
	PlaceholderID   = "{id}"
	PlaceholderUUID = "{uuid}"
	PlaceholderHex  = "{hex}"
)

// Record is one observed access log line.
type Record struct {
	Tenant string
	Method string
	Path   string
	Query  string
	Status int
	At     int64
}

// Template is the normalized form of one request path.
type Template struct {
	Text         string
	Segments     []string
	Placeholders int
}

// Endpoint is one method plus template identity. Endpoint is also used as the
// aggregate row returned by Cluster.
type Endpoint struct {
	Key      string
	Tenant   string
	Method   string
	Template string
	Hits     int
	FirstAt  int64
	LastAt   int64
}

// Spec is one entry of the registered API inventory.
type Spec struct {
	Tenant string
	Method string
	Path   string
}

// Delta is one difference between the observed endpoints and the inventory.
type Delta struct {
	Endpoint string
	Kind     string
	Method   string
	Detail   string
}

// Summary is the per tenant rollup.
type Summary struct {
	Tenant     string
	Endpoints  int
	Shadow     int
	Dormant    int
	MethodMiss int
}

// Config carries the observation window and the dormant window count.
type Config struct {
	WindowSeconds  int64
	DormantWindows int
}

type ShadowApiDiscoverer struct {
}

func NewShadowApiDiscoverer(cfg Config) *ShadowApiDiscoverer {
	return &ShadowApiDiscoverer{}
}

func (d *ShadowApiDiscoverer) Ingest(rec Record) error {
	return errNotImplemented
}

func (d *ShadowApiDiscoverer) Normalize(path string) (Template, error) {
	return Template{}, errNotImplemented
}

func (d *ShadowApiDiscoverer) Cluster(tmpl Template) (Endpoint, error) {
	return Endpoint{}, errNotImplemented
}

func (d *ShadowApiDiscoverer) Register(spec []Spec) error {
	return errNotImplemented
}

func (d *ShadowApiDiscoverer) Compare(tenant string) ([]Delta, error) {
	return nil, errNotImplemented
}

func (d *ShadowApiDiscoverer) Classify(endpoint string) (State, error) {
	return "", errNotImplemented
}

func (d *ShadowApiDiscoverer) Promote(endpoint string, spec Spec) error {
	return errNotImplemented
}

func (d *ShadowApiDiscoverer) Retire(endpoint string, reason string) error {
	return errNotImplemented
}

func (d *ShadowApiDiscoverer) Report(tenant string) (Summary, error) {
	return Summary{}, errNotImplemented
}

func (d *ShadowApiDiscoverer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *ShadowApiDiscoverer) Restore(data []byte) error {
	return errNotImplemented
}
