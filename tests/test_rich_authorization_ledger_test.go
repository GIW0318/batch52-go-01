package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-safety-auth-03"
)

var ralBase = time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC)

func newLedger(cfg impl.LedgerConfig) *impl.RichAuthorizationLedger {
	l := impl.NewRichAuthorizationLedger(cfg)
	l.SetNow(ralBase)
	return l
}

func paymentTemplate() []impl.Detail {
	return []impl.Detail{
		{Type: "payment", Actions: []string{"read", "initiate"}, Locations: []string{"https://pay.example"}, Amount: 100, Currency: "CNY"},
		{Type: "account", Actions: []string{"list"}, Quantity: 3},
	}
}

func boundLedger(t *testing.T) *impl.RichAuthorizationLedger {
	t.Helper()
	l := newLedger(impl.LedgerConfig{GrantTTL: 15 * time.Minute})
	if err := l.RegisterTemplate("tenant-a", "client-a", paymentTemplate()); err != nil {
		t.Fatalf("RegisterTemplate failed: %v", err)
	}
	if err := l.BindSubject("tenant-a", "client-a", "alice"); err != nil {
		t.Fatalf("BindSubject failed: %v", err)
	}
	return l
}

func mustRequest(t *testing.T, l *impl.RichAuthorizationLedger, want []impl.Detail) impl.Grant {
	t.Helper()
	grant, err := l.Request("tenant-a", "client-a", want)
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	return grant
}

func TestRegisterTemplateRejectsInvalidInput(t *testing.T) {
	l := newLedger(impl.LedgerConfig{GrantTTL: time.Minute})
	tmpl := paymentTemplate()

	if err := l.RegisterTemplate(" ", "client-a", tmpl); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := l.RegisterTemplate("tenant-a", "", tmpl); !errors.Is(err, impl.ErrInvalidClient) {
		t.Fatalf("blank client error = %v, want ErrInvalidClient", err)
	}
	if err := l.RegisterTemplate("tenant-a", "client-a", nil); !errors.Is(err, impl.ErrInvalidDetail) {
		t.Fatalf("empty template error = %v, want ErrInvalidDetail", err)
	}
	if err := l.RegisterTemplate("tenant-a", "client-a", []impl.Detail{{Type: " ", Amount: 1}}); !errors.Is(err, impl.ErrInvalidDetail) {
		t.Fatalf("blank detail type error = %v, want ErrInvalidDetail", err)
	}
	if err := l.RegisterTemplate("tenant-a", "client-a", []impl.Detail{{Type: "payment", Amount: -1}}); !errors.Is(err, impl.ErrInvalidDetail) {
		t.Fatalf("negative amount error = %v, want ErrInvalidDetail", err)
	}
}

func TestRegisterTemplateRejectsDuplicateTypes(t *testing.T) {
	l := newLedger(impl.LedgerConfig{GrantTTL: time.Minute})

	err := l.RegisterTemplate("tenant-a", "client-a", []impl.Detail{
		{Type: "payment", Amount: 10},
		{Type: "payment", Amount: 20},
	})
	if !errors.Is(err, impl.ErrDuplicateDetailType) {
		t.Fatalf("duplicate type error = %v, want ErrDuplicateDetailType", err)
	}
}

func TestParseAcceptsValidDetails(t *testing.T) {
	l := newLedger(impl.LedgerConfig{GrantTTL: time.Minute})

	raw := []byte(`[{"Type":"payment","Actions":["initiate"],"Locations":["https://pay.example"],"Amount":50,"Currency":"CNY"},{"Type":"account","Quantity":2}]`)
	list, err := l.Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("parsed details = %d, want 2", len(list))
	}
	if list[0].Type != "payment" || list[0].Amount != 50 || list[0].Currency != "CNY" {
		t.Fatalf("first detail = %+v", list[0])
	}
	if len(list[0].Actions) != 1 || list[0].Actions[0] != "initiate" {
		t.Fatalf("first detail actions = %v", list[0].Actions)
	}
	if list[1].Type != "account" || list[1].Quantity != 2 {
		t.Fatalf("second detail = %+v", list[1])
	}
}

func TestParseRejectsMalformedPayload(t *testing.T) {
	l := newLedger(impl.LedgerConfig{GrantTTL: time.Minute})

	if _, err := l.Parse([]byte("{not json")); !errors.Is(err, impl.ErrBadDetailJSON) {
		t.Fatalf("broken payload error = %v, want ErrBadDetailJSON", err)
	}
	if _, err := l.Parse([]byte(`[{"Type":"payment","Unknown":1}]`)); !errors.Is(err, impl.ErrBadDetailJSON) {
		t.Fatalf("unknown field error = %v, want ErrBadDetailJSON", err)
	}
}

func TestRequestRejectsUnknownClientOrUnbound(t *testing.T) {
	l := newLedger(impl.LedgerConfig{GrantTTL: time.Minute})
	if err := l.RegisterTemplate("tenant-a", "client-a", paymentTemplate()); err != nil {
		t.Fatalf("RegisterTemplate failed: %v", err)
	}
	want := []impl.Detail{{Type: "payment", Amount: 10}}

	if _, err := l.Request("tenant-a", "client-missing", want); !errors.Is(err, impl.ErrTemplateNotFound) {
		t.Fatalf("unknown client error = %v, want ErrTemplateNotFound", err)
	}
	if _, err := l.Request("tenant-a", "client-a", want); !errors.Is(err, impl.ErrClientNotBound) {
		t.Fatalf("unbound client error = %v, want ErrClientNotBound", err)
	}
}

func TestRequestRejectsUnregisteredDetailType(t *testing.T) {
	l := boundLedger(t)

	_, err := l.Request("tenant-a", "client-a", []impl.Detail{{Type: "transfer", Amount: 10}})
	if !errors.Is(err, impl.ErrUnknownDetailType) {
		t.Fatalf("unregistered type error = %v, want ErrUnknownDetailType", err)
	}
	list, listErr := l.List("alice")
	if listErr != nil {
		t.Fatalf("List failed: %v", listErr)
	}
	if len(list) != 0 {
		t.Fatalf("grants after rejected request = %d, want 0", len(list))
	}
}

func TestRequestRejectsEscalatedAmount(t *testing.T) {
	l := boundLedger(t)

	_, err := l.Request("tenant-a", "client-a", []impl.Detail{{Type: "payment", Amount: 500}})
	if !errors.Is(err, impl.ErrDetailEscalation) {
		t.Fatalf("escalated amount error = %v, want ErrDetailEscalation", err)
	}
}

func TestRequestIssuesGrantAndListsBySubject(t *testing.T) {
	l := boundLedger(t)

	first := mustRequest(t, l, []impl.Detail{{Type: "payment", Actions: []string{"initiate"}, Amount: 80, Currency: "CNY"}})
	if first.ID == "" || first.Subject != "alice" || first.Tenant != "tenant-a" || first.Client != "client-a" {
		t.Fatalf("grant identity = %+v", first)
	}
	if len(first.Details) != 1 || first.Details[0].Type != "payment" || first.Details[0].Amount != 80 {
		t.Fatalf("grant details = %+v", first.Details)
	}
	if !first.ExpiresAt.Equal(ralBase.Add(15*time.Minute)) || !first.IssuedAt.Equal(ralBase) {
		t.Fatalf("grant times = %v/%v", first.IssuedAt, first.ExpiresAt)
	}

	l.SetNow(ralBase.Add(time.Minute))
	second := mustRequest(t, l, []impl.Detail{{Type: "account", Quantity: 2}})

	list, err := l.List("alice")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("grants = %d, want 2", len(list))
	}
	if list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("grant order = [%s %s], want [%s %s]", list[0].ID, list[1].ID, first.ID, second.ID)
	}
}

func TestConstrainNarrowsGrant(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Actions: []string{"read", "initiate"}, Amount: 80, Currency: "CNY"}})

	narrowed, err := l.Constrain(grant.ID, []impl.Detail{{Type: "payment", Actions: []string{"read"}, Amount: 40, Currency: "CNY"}})
	if err != nil {
		t.Fatalf("Constrain failed: %v", err)
	}
	if !narrowed.Constrained {
		t.Fatalf("grant not marked constrained: %+v", narrowed)
	}
	if len(narrowed.Details) != 1 || narrowed.Details[0].Amount != 40 || len(narrowed.Details[0].Actions) != 1 {
		t.Fatalf("narrowed details = %+v", narrowed.Details)
	}
	inspected, err := l.Inspect(grant.ID)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if inspected.Details[0].Amount != 40 {
		t.Fatalf("stored amount = %d, want 40", inspected.Details[0].Amount)
	}
}

func TestConstrainRejectsSuperset(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 80}})

	if _, err := l.Constrain(grant.ID, []impl.Detail{{Type: "payment", Amount: 90}}); !errors.Is(err, impl.ErrNotSubset) {
		t.Fatalf("larger amount error = %v, want ErrNotSubset", err)
	}
	if _, err := l.Constrain(grant.ID, []impl.Detail{{Type: "account", Quantity: 1}}); !errors.Is(err, impl.ErrNotSubset) {
		t.Fatalf("foreign type error = %v, want ErrNotSubset", err)
	}
	inspected, err := l.Inspect(grant.ID)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if len(inspected.Details) != 1 || inspected.Details[0].Type != "payment" || inspected.Details[0].Amount != 80 {
		t.Fatalf("grant changed after rejected constrain: %+v", inspected.Details)
	}
}

func TestConsumeReducesBalance(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 100}})

	balance, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 30}})
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if len(balance.Lines) != 1 {
		t.Fatalf("balance lines = %+v, want one line", balance.Lines)
	}
	line := balance.Lines[0]
	if line.Type != "payment" || line.Granted != 100 || line.Consumed != 30 || line.Remaining != 70 {
		t.Fatalf("balance line = %+v, want granted=100 consumed=30 remaining=70", line)
	}
	if _, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 71}}); !errors.Is(err, impl.ErrExceedsGranted) {
		t.Fatalf("overdraft error = %v, want ErrExceedsGranted", err)
	}
	final, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 70}})
	if err != nil {
		t.Fatalf("Consume remaining failed: %v", err)
	}
	if final.Lines[0].Remaining != 0 || final.Lines[0].Consumed != 100 {
		t.Fatalf("final balance = %+v, want consumed=100 remaining=0", final.Lines[0])
	}
}

func TestRevokeBlocksConsume(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 100}})

	if err := l.Revoke("grant-missing", "fraud"); !errors.Is(err, impl.ErrGrantNotFound) {
		t.Fatalf("unknown grant error = %v, want ErrGrantNotFound", err)
	}
	if err := l.Revoke(grant.ID, "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := l.Revoke(grant.ID, "fraud"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 1}}); !errors.Is(err, impl.ErrGrantRevoked) {
		t.Fatalf("consume after revoke error = %v, want ErrGrantRevoked", err)
	}
}

func TestExpireRemovesOnlyExpiredGrants(t *testing.T) {
	l := boundLedger(t)

	old := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 10}})
	l.SetNow(ralBase.Add(10 * time.Minute))
	fresh := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 20}})

	if removed := l.Expire(ralBase.Add(20 * time.Minute)); removed != 1 {
		t.Fatalf("Expire removed %d, want 1", removed)
	}
	if _, err := l.Inspect(old.ID); !errors.Is(err, impl.ErrGrantNotFound) {
		t.Fatalf("expired grant lookup error = %v, want ErrGrantNotFound", err)
	}
	list, err := l.List("alice")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != fresh.ID {
		t.Fatalf("remaining grants = %+v, want only %s", list, fresh.ID)
	}
}

func TestSnapshotRestorePreservesConsumption(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 100}})
	if _, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 30}}); err != nil {
		t.Fatalf("Consume failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewRichAuthorizationLedger(impl.LedgerConfig{GrantTTL: 15 * time.Minute})
	restored.SetNow(ralBase)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, err := restored.Inspect(grant.ID)
	if err != nil {
		t.Fatalf("Inspect after restore failed: %v", err)
	}
	if len(stored.Details) != 1 || stored.Details[0].Amount != 100 {
		t.Fatalf("restored details = %+v", stored.Details)
	}
	balance, err := restored.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 70}})
	if err != nil {
		t.Fatalf("Consume after restore failed: %v", err)
	}
	if balance.Lines[0].Remaining != 0 {
		t.Fatalf("restored remaining = %d, want 0", balance.Lines[0].Remaining)
	}
	if _, err := restored.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 1}}); !errors.Is(err, impl.ErrExceedsGranted) {
		t.Fatalf("overdraft after restore error = %v, want ErrExceedsGranted", err)
	}
}

func TestConcurrentConsumeStopsAtGrantedLimit(t *testing.T) {
	l := boundLedger(t)
	grant := mustRequest(t, l, []impl.Detail{{Type: "payment", Amount: 100}})

	const workers = 8
	const each = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	rejected := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: each}})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				accepted++
			} else if errors.Is(err, impl.ErrExceedsGranted) {
				rejected++
			}
		}()
	}
	wg.Wait()

	if accepted != 5 || rejected != 3 {
		t.Fatalf("accepted/rejected = %d/%d, want 5/3", accepted, rejected)
	}
	if _, err := l.Consume(grant.ID, []impl.Detail{{Type: "payment", Amount: 1}}); !errors.Is(err, impl.ErrExceedsGranted) {
		t.Fatalf("remaining after concurrent consume error = %v, want ErrExceedsGranted", err)
	}
}
