package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev-04"
)

var escrowNow = time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)

func escrowFixture(maxOpen, maxHeld int) *impl.WorkOrderEscrow {
	return impl.NewWorkOrderEscrow(impl.EscrowConfig{
		MaxOpenPerPlayer:  maxOpen,
		MaxHeldPerCrafter: maxHeld,
		LockTTL:           10 * time.Minute,
		MinFee:            10,
		FeeRateBp:         500,
	})
}

func escrowRequest(orderID, posterID string) impl.PostRequest {
	return impl.PostRequest{
		OrderID:    orderID,
		PosterID:   posterID,
		Materials:  []impl.MaterialBatch{{ItemID: "ore", Required: 2, Provided: 5}},
		Commission: 100,
		Quality:    impl.QualityFine,
		CreatedAt:  escrowNow,
		ExpiresAt:  escrowNow.Add(2 * time.Hour),
	}
}

func mustPost(t *testing.T, e *impl.WorkOrderEscrow, req impl.PostRequest) impl.WorkOrder {
	t.Helper()
	order, err := e.Post(req)
	if err != nil {
		t.Fatalf("Post(%q) error = %v, want nil", req.OrderID, err)
	}
	return order
}

func mustClaim(t *testing.T, e *impl.WorkOrderEscrow, orderID, crafterID string, at time.Time) time.Time {
	t.Helper()
	until, err := e.Claim(orderID, crafterID, at)
	if err != nil {
		t.Fatalf("Claim(%q, %q) error = %v, want nil", orderID, crafterID, err)
	}
	return until
}

func TestPostRejectsBlankAndDuplicateIdentifiers(t *testing.T) {
	e := escrowFixture(4, 4)

	blankOrder := escrowRequest("  ", "poster")
	if _, err := e.Post(blankOrder); !errors.Is(err, impl.ErrInvalidOrder) {
		t.Fatalf("blank order error = %v, want ErrInvalidOrder", err)
	}
	blankPoster := escrowRequest("order-1", "  ")
	if _, err := e.Post(blankPoster); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank poster error = %v, want ErrInvalidPlayer", err)
	}
	mustPost(t, e, escrowRequest("order-1", "poster"))
	if _, err := e.Post(escrowRequest("order-1", "poster")); !errors.Is(err, impl.ErrOrderExists) {
		t.Fatalf("duplicate order error = %v, want ErrOrderExists", err)
	}
}

func TestPostRejectsInvalidMaterials(t *testing.T) {
	e := escrowFixture(4, 4)

	empty := escrowRequest("order-1", "poster")
	empty.Materials = nil
	if _, err := e.Post(empty); !errors.Is(err, impl.ErrInvalidMaterials) {
		t.Fatalf("empty materials error = %v, want ErrInvalidMaterials", err)
	}
	short := escrowRequest("order-2", "poster")
	short.Materials = []impl.MaterialBatch{{ItemID: "ore", Required: 5, Provided: 2}}
	if _, err := e.Post(short); !errors.Is(err, impl.ErrInvalidMaterials) {
		t.Fatalf("provided below required error = %v, want ErrInvalidMaterials", err)
	}
	blankItem := escrowRequest("order-3", "poster")
	blankItem.Materials = []impl.MaterialBatch{{ItemID: " ", Required: 1, Provided: 1}}
	if _, err := e.Post(blankItem); !errors.Is(err, impl.ErrInvalidMaterials) {
		t.Fatalf("blank item error = %v, want ErrInvalidMaterials", err)
	}
}

func TestPostRejectsInvalidQualityAndExpiry(t *testing.T) {
	e := escrowFixture(4, 4)

	quality := escrowRequest("order-1", "poster")
	quality.Quality = impl.QualityTier("legendary")
	if _, err := e.Post(quality); !errors.Is(err, impl.ErrInvalidQuality) {
		t.Fatalf("unknown quality error = %v, want ErrInvalidQuality", err)
	}
	expiry := escrowRequest("order-2", "poster")
	expiry.ExpiresAt = expiry.CreatedAt
	if _, err := e.Post(expiry); !errors.Is(err, impl.ErrInvalidExpiry) {
		t.Fatalf("bad expiry error = %v, want ErrInvalidExpiry", err)
	}
}

func TestPostEnforcesOpenQuota(t *testing.T) {
	e := escrowFixture(1, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))

	if _, err := e.Post(escrowRequest("order-2", "poster")); !errors.Is(err, impl.ErrPlayerQuota) {
		t.Fatalf("second open order error = %v, want ErrPlayerQuota", err)
	}
}

func TestClaimRejectsSecondCrafter(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))

	until := mustClaim(t, e, "order-1", "smith", escrowNow)
	if !until.Equal(escrowNow.Add(10 * time.Minute)) {
		t.Fatalf("lock expiry = %v, want %v", until, escrowNow.Add(10*time.Minute))
	}
	if _, err := e.Claim("order-1", "rival", escrowNow.Add(time.Minute)); !errors.Is(err, impl.ErrOrderLocked) {
		t.Fatalf("second crafter error = %v, want ErrOrderLocked", err)
	}
}

func TestClaimRequiresOpenOrder(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))
	mustClaim(t, e, "order-1", "smith", escrowNow)
	if _, err := e.Complete("order-1", "smith", escrowNow.Add(time.Minute)); err != nil {
		t.Fatalf("Complete error = %v, want nil", err)
	}

	if _, err := e.Claim("order-1", "rival", escrowNow.Add(2*time.Minute)); !errors.Is(err, impl.ErrStateConflict) {
		t.Fatalf("claim completed order error = %v, want ErrStateConflict", err)
	}
}

func TestRenewAllowedOnlyOnce(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))
	mustClaim(t, e, "order-1", "smith", escrowNow)

	until, err := e.Renew("order-1", "smith", escrowNow.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("Renew error = %v, want nil", err)
	}
	if !until.Equal(escrowNow.Add(15 * time.Minute)) {
		t.Fatalf("renewed lock expiry = %v, want %v", until, escrowNow.Add(15*time.Minute))
	}
	if _, err := e.Renew("order-1", "smith", escrowNow.Add(6*time.Minute)); !errors.Is(err, impl.ErrRenewLimit) {
		t.Fatalf("second renew error = %v, want ErrRenewLimit", err)
	}
}

func TestCompletePaysCommissionMinusFee(t *testing.T) {
	e := escrowFixture(4, 4)
	order := mustPost(t, e, escrowRequest("order-1", "poster"))
	if order.Fee != 5 {
		t.Fatalf("posted fee = %d, want 5", order.Fee)
	}
	mustClaim(t, e, "order-1", "smith", escrowNow)

	result, err := e.Complete("order-1", "smith", escrowNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Complete error = %v, want nil", err)
	}
	if result.CommissionPaid != 95 {
		t.Fatalf("commission paid = %d, want 95", result.CommissionPaid)
	}
	if result.Fee != 5 {
		t.Fatalf("fee = %d, want 5", result.Fee)
	}
	if got := e.FeesCollected(); got != 5 {
		t.Fatalf("fees collected = %d, want 5", got)
	}
	if got := e.EscrowOf("poster", "ore"); got != 0 {
		t.Fatalf("escrow after completion = %d, want 0", got)
	}
}

func TestCompleteReturnsSurplusMaterials(t *testing.T) {
	e := escrowFixture(4, 4)
	req := escrowRequest("order-1", "poster")
	req.Materials = []impl.MaterialBatch{
		{ItemID: "ore", Required: 2, Provided: 5},
		{ItemID: "herb", Required: 1, Provided: 1},
	}
	mustPost(t, e, req)
	mustClaim(t, e, "order-1", "smith", escrowNow)

	result, err := e.Complete("order-1", "smith", escrowNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Complete error = %v, want nil", err)
	}
	want := []impl.MaterialReturn{{ItemID: "ore", Count: 3}}
	if !reflect.DeepEqual(result.Returned, want) {
		t.Fatalf("returned = %+v, want %+v", result.Returned, want)
	}
}

func TestCompleteRejectsNonHolder(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))
	mustClaim(t, e, "order-1", "smith", escrowNow)

	if _, err := e.Complete("order-1", "rival", escrowNow.Add(time.Minute)); !errors.Is(err, impl.ErrStateConflict) {
		t.Fatalf("non holder complete error = %v, want ErrStateConflict", err)
	}
	if _, err := e.Complete("order-1", "smith", escrowNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("holder complete after failed attempt error = %v, want nil", err)
	}
}

func TestCancelOpenRefundsMaterialsAndChargesFee(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))

	if err := e.Cancel("order-1", "poster", escrowNow.Add(time.Minute)); err != nil {
		t.Fatalf("Cancel error = %v, want nil", err)
	}
	if got := e.EscrowOf("poster", "ore"); got != 0 {
		t.Fatalf("escrow after cancel = %d, want 0", got)
	}
	if got := e.FeesCollected(); got != 5 {
		t.Fatalf("fees collected = %d, want 5", got)
	}
	order, ok := e.Order("order-1")
	if !ok || order.State != impl.OrderCancelled {
		t.Fatalf("order state = %q (ok=%v), want cancelled", order.State, ok)
	}
	if err := e.Cancel("order-1", "poster", escrowNow.Add(2*time.Minute)); !errors.Is(err, impl.ErrStateConflict) {
		t.Fatalf("second cancel error = %v, want ErrStateConflict", err)
	}
}

func TestExpireRefundsUnclaimedOrder(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))

	if got := e.Expire(escrowNow.Add(time.Hour)); got != 0 {
		t.Fatalf("early expire count = %d, want 0", got)
	}
	if got := e.Expire(escrowNow.Add(3 * time.Hour)); got != 1 {
		t.Fatalf("expire count = %d, want 1", got)
	}
	order, ok := e.Order("order-1")
	if !ok || order.State != impl.OrderExpired {
		t.Fatalf("order state = %q (ok=%v), want expired", order.State, ok)
	}
	if got := e.EscrowOf("poster", "ore"); got != 0 {
		t.Fatalf("escrow after expiry = %d, want 0", got)
	}
	if got := e.FeesCollected(); got != 5 {
		t.Fatalf("fees collected = %d, want 5", got)
	}
	if got := e.Expire(escrowNow.Add(4 * time.Hour)); got != 0 {
		t.Fatalf("second expire count = %d, want 0", got)
	}
}

func TestListByCrafterIsSorted(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-2", "poster"))
	mustPost(t, e, escrowRequest("order-1", "poster"))
	mustClaim(t, e, "order-2", "smith", escrowNow)
	mustClaim(t, e, "order-1", "smith", escrowNow.Add(time.Second))

	got := e.ListByCrafter("smith")
	want := []string{"order-1", "order-2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("held orders = %v, want %v", got, want)
	}
	if got := e.ListByCrafter("nobody"); len(got) != 0 {
		t.Fatalf("held orders for unknown crafter = %v, want empty", got)
	}
}

func TestSnapshotRestorePreservesLockExpiry(t *testing.T) {
	e := escrowFixture(4, 4)
	mustPost(t, e, escrowRequest("order-1", "poster"))
	mustClaim(t, e, "order-1", "smith", escrowNow)

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v, want nil", err)
	}
	restored := escrowFixture(4, 4)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore error = %v, want nil", err)
	}
	order, ok := restored.Order("order-1")
	if !ok || order.State != impl.OrderHeld || order.CrafterID != "smith" {
		t.Fatalf("restored order = %+v (ok=%v), want held by smith", order, ok)
	}
	if _, err := restored.Complete("order-1", "smith", escrowNow.Add(8*time.Minute)); err != nil {
		t.Fatalf("Complete after Restore error = %v, want nil", err)
	}
	if err := restored.Restore([]byte("]")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentClaimHasSingleWinner(t *testing.T) {
	e := escrowFixture(4, 8)
	mustPost(t, e, escrowRequest("order-1", "poster"))

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	winners := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			crafter := "smith-" + string(rune('a'+n))
			if _, err := e.Claim("order-1", crafter, escrowNow); err != nil {
				errs <- err
				return
			}
			winners <- crafter
		}(i)
	}
	wg.Wait()
	close(errs)
	close(winners)

	won := 0
	for range winners {
		won++
	}
	if won != 1 {
		t.Fatalf("claim winners = %d, want exactly 1", won)
	}
	for err := range errs {
		if !errors.Is(err, impl.ErrOrderLocked) {
			t.Fatalf("losing claim error = %v, want ErrOrderLocked", err)
		}
	}
}
