package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth-05"
)

var vaultBase = time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC)

func newVault(cfg impl.VaultConfig) *impl.CredentialCheckoutVault {
	v := impl.NewCredentialCheckoutVault(cfg)
	v.SetNow(vaultBase)
	return v
}

func defaultVault() *impl.CredentialCheckoutVault {
	return newVault(impl.VaultConfig{MinStrength: 2, MaxLeaseTTL: time.Hour, MaxQueue: 4})
}

func registeredVault(t *testing.T) *impl.CredentialCheckoutVault {
	t.Helper()
	v := defaultVault()
	if err := v.Register("tenant-a", "shared-svc", impl.Credential{Secret: "s1", Generation: 1, Strength: 3}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	return v
}

func mustCheckout(t *testing.T, v *impl.CredentialCheckoutVault, holder string, ttl time.Duration) impl.Lease {
	t.Helper()
	lease, err := v.Checkout("tenant-a", "shared-svc", holder, ttl)
	if err != nil {
		t.Fatalf("Checkout(%s) failed: %v", holder, err)
	}
	return lease
}

func TestRegisterRejectsInvalidInput(t *testing.T) {
	v := defaultVault()
	good := impl.Credential{Secret: "s1", Generation: 1, Strength: 3}

	if err := v.Register(" ", "shared-svc", good); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := v.Register("tenant-a", "  ", good); !errors.Is(err, impl.ErrInvalidAccount) {
		t.Fatalf("blank account error = %v, want ErrInvalidAccount", err)
	}
	if err := v.Register("tenant-a", "shared-svc", impl.Credential{Secret: "s1", Generation: 1, Strength: 1}); !errors.Is(err, impl.ErrWeakCredential) {
		t.Fatalf("weak credential error = %v, want ErrWeakCredential", err)
	}
	if err := v.Register("tenant-a", "shared-svc", impl.Credential{Secret: "s1", Generation: 0, Strength: 3}); !errors.Is(err, impl.ErrInvalidGeneration) {
		t.Fatalf("zero generation error = %v, want ErrInvalidGeneration", err)
	}
	if err := v.Register("tenant-a", "shared-svc", good); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := v.Register("tenant-a", "shared-svc", good); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("duplicate account error = %v, want ErrAccountExists", err)
	}
}

func TestCheckoutGrantsExclusiveLease(t *testing.T) {
	v := registeredVault(t)

	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)
	if lease.ID == "" || lease.Holder != "holder-a" || lease.Account != "shared-svc" || lease.Tenant != "tenant-a" {
		t.Fatalf("lease = %+v", lease)
	}
	if lease.Generation != 1 || lease.Closed {
		t.Fatalf("lease generation/closed = %d/%v, want 1/false", lease.Generation, lease.Closed)
	}
	if !lease.CheckedOutAt.Equal(vaultBase) || !lease.ExpiresAt.Equal(vaultBase.Add(10*time.Minute)) {
		t.Fatalf("lease times = %v/%v", lease.CheckedOutAt, lease.ExpiresAt)
	}

	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.Available || status.LeasedTo != "holder-a" || status.QueueDepth != 0 || status.Generation != 1 {
		t.Fatalf("status = %+v, want leased to holder-a at generation 1", status)
	}
}

func TestCheckoutCapsTTLAtMax(t *testing.T) {
	v := registeredVault(t)

	lease := mustCheckout(t, v, "holder-a", 5*time.Hour)
	if !lease.ExpiresAt.Equal(vaultBase.Add(time.Hour)) {
		t.Fatalf("expiry = %v, want %v", lease.ExpiresAt, vaultBase.Add(time.Hour))
	}
}

func TestCheckoutWhenBusyQueuesHolder(t *testing.T) {
	v := registeredVault(t)
	mustCheckout(t, v, "holder-a", 10*time.Minute)

	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-b", 10*time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("second holder error = %v, want ErrBusy", err)
	}
	queue, err := v.Queue("tenant-a", "shared-svc")
	if err != nil {
		t.Fatalf("Queue failed: %v", err)
	}
	if len(queue) != 1 || queue[0].Holder != "holder-b" || queue[0].Position != 1 {
		t.Fatalf("queue = %+v, want holder-b at position 1", queue)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.QueueDepth != 1 {
		t.Fatalf("queue depth = %d, want 1", status.QueueDepth)
	}
}

func TestCheckoutIsIdempotentForSameHolder(t *testing.T) {
	v := registeredVault(t)
	first := mustCheckout(t, v, "holder-a", 10*time.Minute)

	second, err := v.Checkout("tenant-a", "shared-svc", "holder-a", time.Minute)
	if err != nil {
		t.Fatalf("repeat checkout failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("repeat checkout lease = %s, want %s", second.ID, first.ID)
	}
	queue, err := v.Queue("tenant-a", "shared-svc")
	if err != nil {
		t.Fatalf("Queue failed: %v", err)
	}
	if len(queue) != 0 {
		t.Fatalf("queue after repeat checkout = %+v, want empty", queue)
	}
}

func TestQueueIsBounded(t *testing.T) {
	v := newVault(impl.VaultConfig{MinStrength: 2, MaxLeaseTTL: time.Hour, MaxQueue: 2})
	if err := v.Register("tenant-a", "shared-svc", impl.Credential{Secret: "s1", Generation: 1, Strength: 3}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	mustCheckout(t, v, "holder-a", 10*time.Minute)

	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-b", time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("holder-b error = %v, want ErrBusy", err)
	}
	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-c", time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("holder-c error = %v, want ErrBusy", err)
	}
	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-d", time.Minute); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("holder-d error = %v, want ErrQueueFull", err)
	}
	queue, err := v.Queue("tenant-a", "shared-svc")
	if err != nil {
		t.Fatalf("Queue failed: %v", err)
	}
	if len(queue) != 2 {
		t.Fatalf("queue length = %d, want 2", len(queue))
	}
}

func TestRequestNextServesHeadOnly(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)
	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-b", time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("holder-b error = %v, want ErrBusy", err)
	}
	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-c", time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("holder-c error = %v, want ErrBusy", err)
	}
	if _, err := v.Checkin(lease.ID, impl.Credential{Secret: "s2", Generation: 2, Strength: 3}); err != nil {
		t.Fatalf("Checkin failed: %v", err)
	}

	if _, err := v.RequestNext("tenant-a", "shared-svc", "holder-c"); !errors.Is(err, impl.ErrNotNext) {
		t.Fatalf("out of order request error = %v, want ErrNotNext", err)
	}
	next, err := v.RequestNext("tenant-a", "shared-svc", "holder-b")
	if err != nil {
		t.Fatalf("RequestNext(head) failed: %v", err)
	}
	if next.ID == "" || next.Holder != "holder-b" || next.Generation != 2 {
		t.Fatalf("next lease = %+v, want holder-b at generation 2", next)
	}
	if !next.ExpiresAt.Equal(vaultBase.Add(time.Hour)) {
		t.Fatalf("next expiry = %v, want %v", next.ExpiresAt, vaultBase.Add(time.Hour))
	}
	queue, err := v.Queue("tenant-a", "shared-svc")
	if err != nil {
		t.Fatalf("Queue failed: %v", err)
	}
	if len(queue) != 1 || queue[0].Holder != "holder-c" || queue[0].Position != 1 {
		t.Fatalf("queue after serve = %+v, want holder-c first", queue)
	}
}

func TestRenewExtendsWithinMax(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)

	v.SetNow(vaultBase.Add(5 * time.Minute))
	extended, err := v.Renew(lease.ID, 20*time.Minute)
	if err != nil {
		t.Fatalf("Renew failed: %v", err)
	}
	if !extended.ExpiresAt.Equal(vaultBase.Add(25 * time.Minute)) {
		t.Fatalf("renewed expiry = %v, want %v", extended.ExpiresAt, vaultBase.Add(25*time.Minute))
	}
	capped, err := v.Renew(lease.ID, 5*time.Hour)
	if err != nil {
		t.Fatalf("second Renew failed: %v", err)
	}
	if !capped.ExpiresAt.Equal(vaultBase.Add(time.Hour)) {
		t.Fatalf("capped expiry = %v, want %v", capped.ExpiresAt, vaultBase.Add(time.Hour))
	}
}

func TestRenewRejectsClosedLease(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)

	if _, err := v.Renew("lease-missing", time.Minute); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("unknown lease error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := v.Checkin(lease.ID, impl.Credential{Secret: "s2", Generation: 2, Strength: 3}); err != nil {
		t.Fatalf("Checkin failed: %v", err)
	}
	if _, err := v.Renew(lease.ID, time.Minute); !errors.Is(err, impl.ErrLeaseClosed) {
		t.Fatalf("renew after checkin error = %v, want ErrLeaseClosed", err)
	}
}

func TestCheckinRotatesGeneration(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)

	state, err := v.Checkin(lease.ID, impl.Credential{Secret: "s2", Generation: 2, Strength: 3})
	if err != nil {
		t.Fatalf("Checkin failed: %v", err)
	}
	if !state.Available || state.Frozen || state.Generation != 2 || state.LeasedTo != "" {
		t.Fatalf("state after checkin = %+v, want available at generation 2", state)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.Generation != 2 || !status.Available {
		t.Fatalf("status after checkin = %+v", status)
	}
	next := mustCheckout(t, v, "holder-b", 5*time.Minute)
	if next.Generation != 2 {
		t.Fatalf("lease generation after rotation = %d, want 2", next.Generation)
	}
}

func TestCheckinRejectsWeakRotation(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)

	if _, err := v.Checkin(lease.ID, impl.Credential{Secret: "s2", Generation: 2, Strength: 1}); !errors.Is(err, impl.ErrWeakCredential) {
		t.Fatalf("weak rotation error = %v, want ErrWeakCredential", err)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.Available || status.LeasedTo != "holder-a" || status.Generation != 1 {
		t.Fatalf("status after rejected rotation = %+v, want lease still open at generation 1", status)
	}
	if _, err := v.Checkin(lease.ID, impl.Credential{Secret: "s3", Generation: 2, Strength: 3}); err != nil {
		t.Fatalf("valid rotation after rejection failed: %v", err)
	}
}

func TestForceReclaimFreezesAccount(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)

	if _, err := v.ForceReclaim(lease.ID, " "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	state, err := v.ForceReclaim(lease.ID, "overdue")
	if err != nil {
		t.Fatalf("ForceReclaim failed: %v", err)
	}
	if !state.Frozen || state.Available || state.Generation != 1 {
		t.Fatalf("state after reclaim = %+v, want frozen at generation 1", state)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if !status.Frozen || status.Available {
		t.Fatalf("status after reclaim = %+v, want frozen", status)
	}
	if _, err := v.Renew(lease.ID, time.Minute); !errors.Is(err, impl.ErrLeaseClosed) {
		t.Fatalf("renew after reclaim error = %v, want ErrLeaseClosed", err)
	}
}

func TestSweepRecoversExpiredLeases(t *testing.T) {
	v := registeredVault(t)
	mustCheckout(t, v, "holder-a", 10*time.Minute)

	if removed := v.Sweep(vaultBase.Add(5 * time.Minute)); removed != 0 {
		t.Fatalf("sweep before expiry removed %d, want 0", removed)
	}
	if removed := v.Sweep(vaultBase.Add(11 * time.Minute)); removed != 1 {
		t.Fatalf("sweep after expiry removed %d, want 1", removed)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if !status.Frozen || status.Available || status.LeasedTo != "" {
		t.Fatalf("status after sweep = %+v, want frozen and unleased", status)
	}
	if removed := v.Sweep(vaultBase.Add(12 * time.Minute)); removed != 0 {
		t.Fatalf("second sweep removed %d, want 0", removed)
	}
}

func TestSnapshotRestorePreservesLeaseAndQueue(t *testing.T) {
	v := registeredVault(t)
	lease := mustCheckout(t, v, "holder-a", 10*time.Minute)
	if _, err := v.Checkout("tenant-a", "shared-svc", "holder-b", time.Minute); !errors.Is(err, impl.ErrBusy) {
		t.Fatalf("holder-b error = %v, want ErrBusy", err)
	}

	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewCredentialCheckoutVault(impl.VaultConfig{MinStrength: 2, MaxLeaseTTL: time.Hour, MaxQueue: 4})
	restored.SetNow(vaultBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	status, err := restored.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status after restore failed: %v", err)
	}
	if status.LeasedTo != "holder-a" || status.QueueDepth != 1 || status.Generation != 1 {
		t.Fatalf("restored status = %+v, want holder-a leased with one waiter", status)
	}
	state, err := restored.Checkin(lease.ID, impl.Credential{Secret: "s2", Generation: 2, Strength: 3})
	if err != nil {
		t.Fatalf("Checkin after restore failed: %v", err)
	}
	if !state.Available || state.Generation != 2 || state.QueueDepth != 1 {
		t.Fatalf("state after restored checkin = %+v", state)
	}
}

func TestConcurrentCheckoutSingleWinner(t *testing.T) {
	v := newVault(impl.VaultConfig{MinStrength: 2, MaxLeaseTTL: time.Hour, MaxQueue: 10})
	if err := v.Register("tenant-a", "shared-svc", impl.Credential{Secret: "s1", Generation: 1, Strength: 3}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	queued := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := v.Checkout("tenant-a", "shared-svc", string(rune('a'+i)), time.Minute)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				winners++
			} else if errors.Is(err, impl.ErrBusy) {
				queued++
			}
		}(i)
	}
	wg.Wait()

	if winners != 1 || queued != workers-1 {
		t.Fatalf("winners/queued = %d/%d, want 1/%d", winners, queued, workers-1)
	}
	status, err := v.Status("shared-svc")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.QueueDepth != workers-1 {
		t.Fatalf("queue depth = %d, want %d", status.QueueDepth, workers-1)
	}
}
