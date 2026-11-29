package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrClusterNameBlank       = errors.New("cluster name is blank")
	ErrClusterExists          = errors.New("cluster already registered")
	ErrClusterLimit           = errors.New("cluster limit reached")
	ErrUnknownCluster         = errors.New("cluster not registered")
	ErrPlacementResourceBlank = errors.New("placement resource name is blank")
	ErrInvalidRegion          = errors.New("placement region is blank")
	ErrResourceNameBlank      = errors.New("resource name is blank")
	ErrResourceKindBlank      = errors.New("resource kind is blank")
	ErrNoPlacement            = errors.New("resource has no placement policy")
	ErrNoTargets              = errors.New("placement matched no member cluster")
	ErrTooManyTargets         = errors.New("placement exceeds the target limit")
	ErrUnknownResource        = errors.New("resource is not propagated")
	ErrUnknownDelivery        = errors.New("delivery does not exist")
	ErrStaleGeneration        = errors.New("ack generation is behind the current generation")
	ErrFutureGeneration       = errors.New("ack generation is ahead of the current generation")
	ErrRetryLimit             = errors.New("delivery retry limit reached")
	ErrNotPending             = errors.New("delivery is not pending")
	ErrOverrideTooLarge       = errors.New("override patch exceeds the field limit")
	ErrHasDependents          = errors.New("resource is still required by another resource")
	ErrUnknownPolicy          = errors.New("unknown conflict policy")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

const (
	// MaxClusters caps the member clusters held by one controller.
	MaxClusters = 64
	// MaxTargets caps the member clusters targeted by one resource.
	MaxTargets = 32
	// MaxRetries caps the manual retries of one delivery.
	MaxRetries = 3
	// MaxOverrideFields caps the fields in one per-cluster override.
	MaxOverrideFields = 16
)

// Delivery phases reported by Status.
const (
	PhasePending   = "pending"
	PhaseSynced    = "synced"
	PhaseDeleting  = "deleting"
	PhaseSuspended = "suspended"
)

// Policy selects how member side drift is reconciled.
type Policy string

const (
	PolicyPrimary Policy = "primary"
	PolicyRemote  Policy = "remote"
	PolicyManual  Policy = "manual"
)

// Cluster is one member cluster.
type Cluster struct {
	Name      string
	Region    string
	Labels    map[string]string
	Reachable bool
}

// Placement selects member clusters for one resource.
type Placement struct {
	Resource    string
	MatchLabels map[string]string
	Regions     []string
	Affinity    map[string]string
}

// Resource is the primary cluster payload to propagate.
type Resource struct {
	Name     string
	Kind     string
	Spec     map[string]string
	Requires []string
}

// Patch is a per-cluster override for one resource.
type Patch struct {
	Resource string
	Fields   map[string]string
}

// Delivery is the per-cluster state of one propagated resource.
type Delivery struct {
	Cluster    string
	Resource   string
	Generation int64
	Phase      string
	Content    map[string]string
}

// ClusterStatus is the externally visible delivery state of one cluster.
type ClusterStatus struct {
	Cluster    string
	Phase      string
	Generation int64
	AckedGen   int64
	Conflict   string
}

// FederatedPropagationController propagates resources to member clusters.
type FederatedPropagationController struct {
}

func NewFederatedPropagationController() *FederatedPropagationController {
	return &FederatedPropagationController{}
}

func (c *FederatedPropagationController) AddCluster(cluster Cluster) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) SetPlacement(p Placement) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Propagate(res Resource) ([]Delivery, error) {
	return nil, errNotImplemented
}

func (c *FederatedPropagationController) Override(cluster string, patch Patch) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Status(res string) ([]ClusterStatus, error) {
	return nil, errNotImplemented
}

func (c *FederatedPropagationController) Retry(cluster, res string) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Remove(res string) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Ack(cluster, res string, gen int64) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) SetConflictPolicy(p Policy) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Drift(cluster, res string, fields map[string]string) error {
	return errNotImplemented
}

func (c *FederatedPropagationController) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (c *FederatedPropagationController) Restore(data []byte) error {
	return errNotImplemented
}
