package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch52-go-infra-cloud2-05"
)

func newController() *impl.FederatedPropagationController {
	return impl.NewFederatedPropagationController()
}

func prodCluster(name, region string) impl.Cluster {
	return impl.Cluster{
		Name:      name,
		Region:    region,
		Labels:    map[string]string{"env": "prod"},
		Reachable: true,
	}
}

func devCluster(name, region string) impl.Cluster {
	return impl.Cluster{
		Name:      name,
		Region:    region,
		Labels:    map[string]string{"env": "dev"},
		Reachable: true,
	}
}

func mustCluster(t *testing.T, c *impl.FederatedPropagationController, cluster impl.Cluster) {
	t.Helper()
	if err := c.AddCluster(cluster); err != nil {
		t.Fatalf("AddCluster(%s) failed: %v", cluster.Name, err)
	}
}

func prodPlacement(t *testing.T, c *impl.FederatedPropagationController, resource string) {
	t.Helper()
	if err := c.SetPlacement(impl.Placement{
		Resource:    resource,
		MatchLabels: map[string]string{"env": "prod"},
	}); err != nil {
		t.Fatalf("SetPlacement(%s) failed: %v", resource, err)
	}
}

func TestAddClusterValidatesIdentity(t *testing.T) {
	c := newController()

	if err := c.AddCluster(impl.Cluster{Name: "  "}); !errors.Is(err, impl.ErrClusterNameBlank) {
		t.Fatalf("blank cluster name error = %v, want ErrClusterNameBlank", err)
	}
	mustCluster(t, c, prodCluster("east", "cn-east"))
	if err := c.AddCluster(prodCluster("east", "cn-east")); !errors.Is(err, impl.ErrClusterExists) {
		t.Fatalf("duplicate cluster error = %v, want ErrClusterExists", err)
	}
}

func TestAddClusterEnforcesLimit(t *testing.T) {
	c := newController()
	for i := 0; i < impl.MaxClusters; i++ {
		mustCluster(t, c, prodCluster(fmt.Sprintf("cluster-%03d", i), "cn-east"))
	}
	err := c.AddCluster(prodCluster("cluster-overflow", "cn-east"))
	if !errors.Is(err, impl.ErrClusterLimit) {
		t.Fatalf("cluster at cap+1 error = %v, want ErrClusterLimit", err)
	}
}

func TestSetPlacementValidatesInput(t *testing.T) {
	c := newController()

	if err := c.SetPlacement(impl.Placement{Resource: "   "}); !errors.Is(err, impl.ErrPlacementResourceBlank) {
		t.Fatalf("blank placement resource error = %v, want ErrPlacementResourceBlank", err)
	}
	err := c.SetPlacement(impl.Placement{Resource: "app", Regions: []string{"cn-east", "  "}})
	if !errors.Is(err, impl.ErrInvalidRegion) {
		t.Fatalf("blank region error = %v, want ErrInvalidRegion", err)
	}
	if err := c.SetPlacement(impl.Placement{
		Resource:    "app",
		MatchLabels: map[string]string{"env": "prod"},
		Regions:     []string{"cn-east"},
	}); err != nil {
		t.Fatalf("valid SetPlacement failed: %v", err)
	}
}

func TestPropagateRequiresPlacementAndTargets(t *testing.T) {
	c := newController()

	if _, err := c.Propagate(impl.Resource{Name: "  ", Kind: "Deployment"}); !errors.Is(err, impl.ErrResourceNameBlank) {
		t.Fatalf("blank resource name error = %v, want ErrResourceNameBlank", err)
	}
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: " "}); !errors.Is(err, impl.ErrResourceKindBlank) {
		t.Fatalf("blank resource kind error = %v, want ErrResourceKindBlank", err)
	}
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); !errors.Is(err, impl.ErrNoPlacement) {
		t.Fatalf("missing placement error = %v, want ErrNoPlacement", err)
	}

	mustCluster(t, c, devCluster("west", "cn-west"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); !errors.Is(err, impl.ErrNoTargets) {
		t.Fatalf("no target error = %v, want ErrNoTargets", err)
	}
}

func TestPropagateSelectsClustersByLabels(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	mustCluster(t, c, devCluster("west", "cn-west"))
	mustCluster(t, c, prodCluster("north", "cn-north"))
	prodPlacement(t, c, "app")

	deliveries, err := c.Propagate(impl.Resource{
		Name: "app",
		Kind: "Deployment",
		Spec: map[string]string{"image": "v1"},
	})
	if err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if len(deliveries) != 2 {
		t.Fatalf("deliveries = %d, want 2", len(deliveries))
	}
	if deliveries[0].Cluster != "east" || deliveries[1].Cluster != "north" {
		t.Fatalf("delivery order = %q, %q, want east then north", deliveries[0].Cluster, deliveries[1].Cluster)
	}
	for _, delivery := range deliveries {
		if delivery.Resource != "app" {
			t.Fatalf("delivery resource = %q, want app", delivery.Resource)
		}
		if delivery.Generation != 1 {
			t.Fatalf("delivery generation = %d, want 1", delivery.Generation)
		}
		if delivery.Phase != impl.PhasePending {
			t.Fatalf("delivery phase = %q, want %q", delivery.Phase, impl.PhasePending)
		}
		if delivery.Content["image"] != "v1" {
			t.Fatalf("delivery content = %v, want image v1", delivery.Content)
		}
	}
}

func TestPropagateRespectsRegionFilter(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	mustCluster(t, c, prodCluster("north", "cn-north"))
	if err := c.SetPlacement(impl.Placement{
		Resource:    "app",
		MatchLabels: map[string]string{"env": "prod"},
		Regions:     []string{"cn-north"},
	}); err != nil {
		t.Fatalf("SetPlacement failed: %v", err)
	}

	deliveries, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"})
	if err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if len(deliveries) != 1 || deliveries[0].Cluster != "north" {
		t.Fatalf("deliveries = %+v, want only north", deliveries)
	}
}

func TestPropagateStableGenerationForSameSpec(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	prodPlacement(t, c, "app")

	first, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v1"},
	})
	if err != nil {
		t.Fatalf("first Propagate failed: %v", err)
	}
	if len(first) != 1 || first[0].Generation != 1 {
		t.Fatalf("first deliveries = %+v, want generation 1", first)
	}

	second, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v1"},
	})
	if err != nil {
		t.Fatalf("second Propagate failed: %v", err)
	}
	if len(second) != 1 || second[0].Generation != 1 {
		t.Fatalf("unchanged spec delivery = %+v, want generation 1", second)
	}

	third, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v2"},
	})
	if err != nil {
		t.Fatalf("third Propagate failed: %v", err)
	}
	if len(third) != 1 || third[0].Generation != 2 {
		t.Fatalf("changed spec delivery = %+v, want generation 2", third)
	}
}

func TestOverrideRequiresKnownClusterAndResource(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	prodPlacement(t, c, "app")

	if err := c.Override("west", impl.Patch{Resource: "app"}); !errors.Is(err, impl.ErrUnknownCluster) {
		t.Fatalf("unknown cluster error = %v, want ErrUnknownCluster", err)
	}
	if err := c.Override("east", impl.Patch{Resource: "app"}); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("unknown resource error = %v, want ErrUnknownResource", err)
	}
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if err := c.Override("east", impl.Patch{
		Resource: "app",
		Fields:   map[string]string{"replicas": "3"},
	}); err != nil {
		t.Fatalf("valid Override failed: %v", err)
	}
}

func TestStatusListsPendingDeliveries(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	mustCluster(t, c, prodCluster("north", "cn-north"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}

	statuses, err := c.Status("app")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("statuses = %d, want 2", len(statuses))
	}
	if statuses[0].Cluster != "east" || statuses[1].Cluster != "north" {
		t.Fatalf("status order = %q, %q, want east then north", statuses[0].Cluster, statuses[1].Cluster)
	}
	for _, status := range statuses {
		if status.Phase != impl.PhasePending || status.Generation != 1 || status.AckedGen != 0 {
			t.Fatalf("status = %+v, want pending generation 1 with no ack", status)
		}
	}
	if _, err := c.Status("missing"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("status for unknown resource error = %v, want ErrUnknownResource", err)
	}
}

func TestAckMarksDeliverySynced(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}

	if err := c.Ack("east", "app", 1); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	statuses, err := c.Status("app")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if len(statuses) != 1 {
		t.Fatalf("statuses = %d, want 1", len(statuses))
	}
	if statuses[0].Phase != impl.PhaseSynced {
		t.Fatalf("phase = %q, want %q", statuses[0].Phase, impl.PhaseSynced)
	}
	if statuses[0].AckedGen != 1 {
		t.Fatalf("acked generation = %d, want 1", statuses[0].AckedGen)
	}
}

func TestAckRejectsStaleAndUnknown(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	mustCluster(t, c, prodCluster("north", "cn-north"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v1"},
	}); err != nil {
		t.Fatalf("first Propagate failed: %v", err)
	}
	if _, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v2"},
	}); err != nil {
		t.Fatalf("second Propagate failed: %v", err)
	}

	if err := c.Ack("east", "app", 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale ack error = %v, want ErrStaleGeneration", err)
	}
	statuses, err := c.Status("app")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	for _, status := range statuses {
		if status.Phase != impl.PhasePending || status.Generation != 2 || status.AckedGen != 0 {
			t.Fatalf("status after stale ack = %+v, want pending generation 2", status)
		}
	}
	if err := c.Ack("east", "app", 9); !errors.Is(err, impl.ErrFutureGeneration) {
		t.Fatalf("future ack error = %v, want ErrFutureGeneration", err)
	}
	if err := c.Ack("west", "app", 2); !errors.Is(err, impl.ErrUnknownDelivery) {
		t.Fatalf("unknown delivery ack error = %v, want ErrUnknownDelivery", err)
	}
}

func TestRetryEnforcesLimitAndPendingState(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment"}); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}

	for i := 0; i < impl.MaxRetries; i++ {
		if err := c.Retry("east", "app"); err != nil {
			t.Fatalf("Retry %d failed: %v", i, err)
		}
	}
	if err := c.Retry("east", "app"); !errors.Is(err, impl.ErrRetryLimit) {
		t.Fatalf("retry at cap+1 error = %v, want ErrRetryLimit", err)
	}

	if err := c.Ack("east", "app", 1); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if err := c.Retry("east", "app"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("retry on synced delivery error = %v, want ErrNotPending", err)
	}
	if err := c.Retry("north", "app"); !errors.Is(err, impl.ErrUnknownDelivery) {
		t.Fatalf("retry on unknown delivery error = %v, want ErrUnknownDelivery", err)
	}
}

func TestSetConflictPolicyValidatesValue(t *testing.T) {
	c := newController()

	if err := c.SetConflictPolicy(impl.Policy("merge")); !errors.Is(err, impl.ErrUnknownPolicy) {
		t.Fatalf("unknown policy error = %v, want ErrUnknownPolicy", err)
	}
	for _, policy := range []impl.Policy{impl.PolicyPrimary, impl.PolicyRemote, impl.PolicyManual} {
		if err := c.SetConflictPolicy(policy); err != nil {
			t.Fatalf("SetConflictPolicy(%s) failed: %v", policy, err)
		}
	}
}

func TestRemoveRequiresNoDependentsAndCompletesAfterAcks(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	mustCluster(t, c, prodCluster("north", "cn-north"))
	prodPlacement(t, c, "db")
	prodPlacement(t, c, "app")

	if _, err := c.Propagate(impl.Resource{Name: "db", Kind: "Service"}); err != nil {
		t.Fatalf("Propagate(db) failed: %v", err)
	}
	if _, err := c.Propagate(impl.Resource{Name: "app", Kind: "Deployment", Requires: []string{"db"}}); err != nil {
		t.Fatalf("Propagate(app) failed: %v", err)
	}

	if err := c.Remove("db"); !errors.Is(err, impl.ErrHasDependents) {
		t.Fatalf("remove required resource error = %v, want ErrHasDependents", err)
	}
	if err := c.Remove("app"); err != nil {
		t.Fatalf("Remove(app) failed: %v", err)
	}
	statuses, err := c.Status("app")
	if err != nil {
		t.Fatalf("Status(app) failed: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("deleting statuses = %d, want 2", len(statuses))
	}
	for _, status := range statuses {
		if status.Phase != impl.PhaseDeleting {
			t.Fatalf("phase after Remove = %q, want %q", status.Phase, impl.PhaseDeleting)
		}
	}

	if err := c.Ack("east", "app", 1); err != nil {
		t.Fatalf("Ack(east) failed: %v", err)
	}
	if _, err := c.Status("app"); err != nil {
		t.Fatalf("Status after one ack failed: %v", err)
	}
	if err := c.Ack("north", "app", 1); err != nil {
		t.Fatalf("Ack(north) failed: %v", err)
	}
	if _, err := c.Status("app"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("status after all acks error = %v, want ErrUnknownResource", err)
	}
	if err := c.Remove("db"); err != nil {
		t.Fatalf("Remove(db) after dependent finished failed: %v", err)
	}
}

func TestSnapshotRestoreKeepsPendingAck(t *testing.T) {
	c := newController()
	mustCluster(t, c, prodCluster("east", "cn-east"))
	prodPlacement(t, c, "app")
	if _, err := c.Propagate(impl.Resource{
		Name: "app", Kind: "Deployment", Spec: map[string]string{"image": "v1"},
	}); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := newController()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	statuses, err := restored.Status("app")
	if err != nil {
		t.Fatalf("Status after Restore failed: %v", err)
	}
	if len(statuses) != 1 || statuses[0].Phase != impl.PhasePending || statuses[0].Generation != 1 {
		t.Fatalf("restored statuses = %+v, want one pending delivery at generation 1", statuses)
	}
	if err := restored.Ack("east", "app", 1); err != nil {
		t.Fatalf("Ack after Restore failed: %v", err)
	}
	statuses, err = restored.Status("app")
	if err != nil {
		t.Fatalf("Status after Ack failed: %v", err)
	}
	if statuses[0].Phase != impl.PhaseSynced {
		t.Fatalf("phase after ack = %q, want %q", statuses[0].Phase, impl.PhaseSynced)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
}
