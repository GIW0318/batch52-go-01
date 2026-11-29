package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-infra-cloud-02"
)

func newArbiter(t *testing.T) *impl.VolumeBindingArbiter {
	t.Helper()
	return impl.NewVolumeBindingArbiter(impl.ArbiterConfig{DelayedBinding: false})
}

func defaultVolume(id string, capacity int64) impl.Volume {
	return impl.Volume{
		ID:            id,
		Capacity:      capacity,
		AccessModes:   []string{impl.AccessReadWriteOnce},
		StorageClass:  "fast",
		VolumeMode:    impl.VolumeModeFilesystem,
		Zone:          "zone-1",
		ReclaimPolicy: impl.ReclaimDelete,
	}
}

func defaultClaim(id string, request int64) impl.Claim {
	return impl.Claim{
		ID:           id,
		Namespace:    "prod",
		Request:      request,
		AccessModes:  []string{impl.AccessReadWriteOnce},
		StorageClass: "fast",
		VolumeMode:   impl.VolumeModeFilesystem,
		NodeName:     "node-1",
		Zone:         "zone-1",
	}
}

func addVolume(t *testing.T, a *impl.VolumeBindingArbiter, v impl.Volume) {
	t.Helper()
	if err := a.AddVolume(v); err != nil {
		t.Fatalf("AddVolume(%s) failed: %v", v.ID, err)
	}
}

func addClaim(t *testing.T, a *impl.VolumeBindingArbiter, c impl.Claim) {
	t.Helper()
	if err := a.AddClaim(c); err != nil {
		t.Fatalf("AddClaim(%s) failed: %v", c.ID, err)
	}
}

func candidateIDs(a *impl.VolumeBindingArbiter, claimID string) []string {
	ids := []string{}
	for _, v := range a.Candidates(claimID) {
		ids = append(ids, v.ID)
	}
	return ids
}

func TestAddVolumeRejectsInvalidInput(t *testing.T) {
	a := newArbiter(t)

	bad := defaultVolume("  ", 10)
	if err := a.AddVolume(bad); !errors.Is(err, impl.ErrInvalidVolume) {
		t.Fatalf("blank volume id error = %v, want ErrInvalidVolume", err)
	}
	bad = defaultVolume("vol-a", 0)
	if err := a.AddVolume(bad); !errors.Is(err, impl.ErrInvalidVolume) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidVolume", err)
	}
	bad = defaultVolume("vol-a", 10)
	bad.AccessModes = nil
	if err := a.AddVolume(bad); !errors.Is(err, impl.ErrInvalidVolume) {
		t.Fatalf("empty access modes error = %v, want ErrInvalidVolume", err)
	}
}

func TestAddVolumeRejectsDuplicateID(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 10))

	if err := a.AddVolume(defaultVolume("vol-a", 20)); !errors.Is(err, impl.ErrVolumeExists) {
		t.Fatalf("duplicate volume error = %v, want ErrVolumeExists", err)
	}
}

func TestAddClaimRejectsInvalidInput(t *testing.T) {
	a := newArbiter(t)

	bad := defaultClaim("  ", 10)
	if err := a.AddClaim(bad); !errors.Is(err, impl.ErrInvalidClaim) {
		t.Fatalf("blank claim id error = %v, want ErrInvalidClaim", err)
	}
	bad = defaultClaim("claim-a", 0)
	if err := a.AddClaim(bad); !errors.Is(err, impl.ErrInvalidClaim) {
		t.Fatalf("zero request error = %v, want ErrInvalidClaim", err)
	}
	bad = defaultClaim("claim-a", 10)
	bad.AccessModes = nil
	if err := a.AddClaim(bad); !errors.Is(err, impl.ErrInvalidClaim) {
		t.Fatalf("empty access modes error = %v, want ErrInvalidClaim", err)
	}
}

func TestCandidatesFilterByCapacity(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-small", 5))
	addVolume(t, a, defaultVolume("vol-large", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))

	ids := candidateIDs(a, "claim-a")
	if len(ids) != 1 || ids[0] != "vol-large" {
		t.Fatalf("candidates = %v, want [vol-large]", ids)
	}
}

func TestCandidatesFilterByAccessModeSubset(t *testing.T) {
	a := newArbiter(t)
	narrow := defaultVolume("vol-rwo", 20)
	narrow.AccessModes = []string{impl.AccessReadWriteOnce}
	wide := defaultVolume("vol-wide", 20)
	wide.AccessModes = []string{impl.AccessReadWriteOnce, impl.AccessReadOnlyMany, impl.AccessReadWriteMany}
	addVolume(t, a, narrow)
	addVolume(t, a, wide)

	claim := defaultClaim("claim-a", 10)
	claim.AccessModes = []string{impl.AccessReadWriteOnce, impl.AccessReadOnlyMany}
	addClaim(t, a, claim)

	ids := candidateIDs(a, "claim-a")
	if len(ids) != 1 || ids[0] != "vol-wide" {
		t.Fatalf("candidates = %v, want [vol-wide] (claim modes must be a subset)", ids)
	}
}

func TestCandidatesFilterByClassAndMode(t *testing.T) {
	a := newArbiter(t)
	slow := defaultVolume("vol-slow", 20)
	slow.StorageClass = "slow"
	block := defaultVolume("vol-block", 20)
	block.VolumeMode = impl.VolumeModeBlock
	good := defaultVolume("vol-good", 20)
	addVolume(t, a, slow)
	addVolume(t, a, block)
	addVolume(t, a, good)
	addClaim(t, a, defaultClaim("claim-a", 10))

	ids := candidateIDs(a, "claim-a")
	if len(ids) != 1 || ids[0] != "vol-good" {
		t.Fatalf("candidates = %v, want [vol-good]", ids)
	}
}

func TestCandidatesOrderedByCapacityThenID(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-b", 10))
	addVolume(t, a, defaultVolume("vol-c", 20))
	addVolume(t, a, defaultVolume("vol-a", 10))
	addClaim(t, a, defaultClaim("claim-a", 5))

	ids := candidateIDs(a, "claim-a")
	want := []string{"vol-a", "vol-b", "vol-c"}
	if len(ids) != len(want) {
		t.Fatalf("candidates = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", ids, want)
		}
	}
}

func TestBindRejectsUnsuitableVolume(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-small", 5))
	addClaim(t, a, defaultClaim("claim-a", 10))

	if _, err := a.Bind("claim-a", "vol-small"); !errors.Is(err, impl.ErrNoMatch) {
		t.Fatalf("Bind(small volume) error = %v, want ErrNoMatch", err)
	}
}

func TestBindReturnsBindingWithCapacity(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))

	binding, err := a.Bind("claim-a", "vol-a")
	if err != nil {
		t.Fatalf("Bind(claim-a, vol-a) failed: %v", err)
	}
	if binding.ClaimID != "claim-a" || binding.VolumeID != "vol-a" {
		t.Fatalf("binding identity = %+v", binding)
	}
	if binding.Capacity != 20 {
		t.Fatalf("binding capacity = %d, want the volume capacity 20", binding.Capacity)
	}
}

func TestBindRejectsSecondClaimOnBoundVolume(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))
	addClaim(t, a, defaultClaim("claim-b", 10))
	if _, err := a.Bind("claim-a", "vol-a"); err != nil {
		t.Fatalf("first Bind failed: %v", err)
	}

	if _, err := a.Bind("claim-b", "vol-a"); !errors.Is(err, impl.ErrVolumeUnavailable) {
		t.Fatalf("second claim bind error = %v, want ErrVolumeUnavailable", err)
	}
}

func TestReserveHoldsVolume(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))
	addClaim(t, a, defaultClaim("claim-b", 10))

	if err := a.Reserve("claim-a", "vol-a"); err != nil {
		t.Fatalf("Reserve(claim-a, vol-a) failed: %v", err)
	}
	if _, err := a.Bind("claim-b", "vol-a"); !errors.Is(err, impl.ErrVolumeUnavailable) {
		t.Fatalf("Bind by another claim error = %v, want ErrVolumeUnavailable", err)
	}
	binding, err := a.Bind("claim-a", "vol-a")
	if err != nil {
		t.Fatalf("Bind by reserving claim failed: %v", err)
	}
	if binding.VolumeID != "vol-a" {
		t.Fatalf("binding = %+v, want vol-a", binding)
	}
}

func TestReleaseReturnsToAvailablePool(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))
	addClaim(t, a, defaultClaim("claim-b", 10))
	if _, err := a.Bind("claim-a", "vol-a"); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}

	if err := a.Release("vol-a"); err != nil {
		t.Fatalf("Release(vol-a) failed: %v", err)
	}
	if _, ok := a.Lookup("claim-a"); ok {
		t.Fatalf("released claim still reports a binding")
	}
	ids := candidateIDs(a, "claim-b")
	if len(ids) != 1 || ids[0] != "vol-a" {
		t.Fatalf("candidates after release = %v, want [vol-a]", ids)
	}
	if err := a.Release("vol-missing"); !errors.Is(err, impl.ErrVolumeNotFound) {
		t.Fatalf("Release(unknown volume) error = %v, want ErrVolumeNotFound", err)
	}
}

func TestDelayedBindingWithoutNodeStaysPending(t *testing.T) {
	a := newArbiter(t)
	if err := a.SetDelayedBinding(true); err != nil {
		t.Fatalf("SetDelayedBinding(true) failed: %v", err)
	}
	addVolume(t, a, defaultVolume("vol-a", 20))
	addVolume(t, a, defaultVolume("vol-b", 20))
	pending := defaultClaim("claim-a", 10)
	pending.NodeName = ""
	pending.Zone = ""
	addClaim(t, a, pending)

	if _, err := a.Bind("claim-a", "vol-a"); !errors.Is(err, impl.ErrNodeUndetermined) {
		t.Fatalf("Bind without node error = %v, want ErrNodeUndetermined", err)
	}

	assigned := defaultClaim("claim-b", 10)
	addClaim(t, a, assigned)
	if _, err := a.Bind("claim-b", "vol-b"); err != nil {
		t.Fatalf("Bind with node assigned failed: %v", err)
	}
}

func TestUnbindClearsBinding(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))
	addClaim(t, a, defaultClaim("claim-b", 10))
	if _, err := a.Bind("claim-a", "vol-a"); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}

	if err := a.Unbind("claim-a"); err != nil {
		t.Fatalf("Unbind(claim-a) failed: %v", err)
	}
	if _, ok := a.Lookup("claim-a"); ok {
		t.Fatalf("unbound claim still reports a binding")
	}
	if ids := candidateIDs(a, "claim-b"); len(ids) != 1 || ids[0] != "vol-a" {
		t.Fatalf("candidates after unbind = %v, want [vol-a]", ids)
	}
	if err := a.Unbind("claim-a"); !errors.Is(err, impl.ErrNotBound) {
		t.Fatalf("second Unbind error = %v, want ErrNotBound", err)
	}
}

func TestSnapshotRestorePreservesBindings(t *testing.T) {
	a := newArbiter(t)
	addVolume(t, a, defaultVolume("vol-a", 20))
	addClaim(t, a, defaultClaim("claim-a", 10))
	addClaim(t, a, defaultClaim("claim-b", 10))
	if _, err := a.Bind("claim-a", "vol-a"); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewVolumeBindingArbiter(impl.ArbiterConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	binding, ok := restored.Lookup("claim-a")
	if !ok || binding.VolumeID != "vol-a" || binding.Capacity != 20 {
		t.Fatalf("restored binding = %+v ok=%v", binding, ok)
	}
	if ids := candidateIDs(restored, "claim-b"); len(ids) != 0 {
		t.Fatalf("restored candidate list = %v, bound volume must stay unavailable", ids)
	}
}
