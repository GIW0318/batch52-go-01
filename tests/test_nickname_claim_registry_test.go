package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev2-01"
)

var nickNow = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newNickRegistry(cfg impl.RegistryConfig) *impl.NicknameClaimRegistry {
	r := impl.NewNicknameClaimRegistry(cfg)
	r.SetNow(nickNow)
	return r
}

func mustReserve(t *testing.T, r *impl.NicknameClaimRegistry, account, raw string, ttl time.Duration) impl.Ticket {
	t.Helper()
	ticket, err := r.Reserve(account, raw, ttl)
	if err != nil {
		t.Fatalf("Reserve(%s, %q) failed: %v", account, raw, err)
	}
	return ticket
}

func mustCommit(t *testing.T, r *impl.NicknameClaimRegistry, ticket impl.Ticket) {
	t.Helper()
	if err := r.Commit(ticket); err != nil {
		t.Fatalf("Commit(%s) failed: %v", ticket.ID, err)
	}
}

func TestNormalizeFoldsWidthZeroWidthAndWhitespace(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})

	got, err := r.Normalize("　Ｈｅ\u200bｌｌｏ　　ＷＯＲＬＤ　")
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if got != "hello world" {
		t.Fatalf("Normalize wide/zero-width input = %q, want %q", got, "hello world")
	}
	got, err = r.Normalize("  Mixed\t\tCase  ")
	if err != nil {
		t.Fatalf("Normalize mixed case failed: %v", err)
	}
	if got != "mixed case" {
		t.Fatalf("Normalize mixed case = %q, want %q", got, "mixed case")
	}
}

func TestNormalizeAppliesHomoglyphTable(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	if err := r.SetHomoglyphs(map[string]string{"0": "o"}); err != nil {
		t.Fatalf("SetHomoglyphs failed: %v", err)
	}
	got, err := r.Normalize("B0B")
	if err != nil {
		t.Fatalf("Normalize homoglyph failed: %v", err)
	}
	if got != "bob" {
		t.Fatalf("Normalize(B0B) = %q, want %q", got, "bob")
	}
}

func TestReserveRejectsForbiddenNickname(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	if err := r.SetForbidden([]string{"Game Master"}); err != nil {
		t.Fatalf("SetForbidden failed: %v", err)
	}
	_, err := r.Reserve("acc-1", "ＧＡＭＥ　ＭＡＳＴＥＲ", time.Minute)
	if !errors.Is(err, impl.ErrForbiddenNickname) {
		t.Fatalf("Reserve forbidden error = %v, want ErrForbiddenNickname", err)
	}
}

func TestReserveRejectsBlankAccount(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	_, err := r.Reserve("   ", "alpha", time.Minute)
	if !errors.Is(err, impl.ErrInvalidAccount) {
		t.Fatalf("Reserve blank account error = %v, want ErrInvalidAccount", err)
	}
}

func TestReserveRejectsNonPositiveTTL(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	_, err := r.Reserve("acc-1", "alpha", 0)
	if !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("Reserve zero ttl error = %v, want ErrInvalidTTL", err)
	}
}

func TestReserveRejectsKeyHeldByAnotherAccount(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	first := mustReserve(t, r, "acc-1", "NickName", time.Minute)
	mustCommit(t, r, first)

	_, err := r.Reserve("acc-2", "ｎｉｃｋｎａｍｅ", time.Minute)
	if !errors.Is(err, impl.ErrNicknameTaken) {
		t.Fatalf("Reserve aliased key error = %v, want ErrNicknameTaken", err)
	}
}

func TestCommitPromotesTicketToClaim(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	ticket := mustReserve(t, r, "acc-1", "Alpha", 10*time.Minute)
	mustCommit(t, r, ticket)

	claim, ok := r.Lookup("ALPHA")
	if !ok {
		t.Fatal("Lookup(ALPHA) found no claim after Commit")
	}
	if claim.AccountID != "acc-1" || claim.Raw != "Alpha" || claim.Key != "alpha" {
		t.Fatalf("claim = %+v, want account/raw/key bound to the reservation", claim)
	}
	if !claim.Since.Equal(nickNow) {
		t.Fatalf("claim Since = %v, want %v", claim.Since, nickNow)
	}
	stored, ok := r.TicketByID(ticket.ID)
	if !ok || stored.State != impl.TicketCommitted {
		t.Fatalf("ticket after commit = %+v ok=%v, want state committed", stored, ok)
	}
}

func TestCommitRejectsExpiredTicket(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	ticket := mustReserve(t, r, "acc-1", "alpha", time.Minute)

	r.SetNow(nickNow.Add(2 * time.Minute))
	err := r.Commit(ticket)
	if !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("Commit expired ticket error = %v, want ErrTicketExpired", err)
	}
}

func TestReleaseFreesPendingKeyForAnotherAccount(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	ticket := mustReserve(t, r, "acc-1", "alpha", time.Minute)
	if err := r.Release(ticket); err != nil {
		t.Fatalf("Release pending ticket failed: %v", err)
	}
	if _, ok := r.Lookup("alpha"); ok {
		t.Fatal("released reservation is still visible as a claim")
	}

	other := mustReserve(t, r, "acc-2", "alpha", time.Minute)
	mustCommit(t, r, other)
	if err := r.Release(other); !errors.Is(err, impl.ErrTicketCommitted) {
		t.Fatalf("Release committed ticket error = %v, want ErrTicketCommitted", err)
	}
}

func TestSweepRemovesExpiredPendingReservations(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	mustReserve(t, r, "acc-1", "alpha", time.Minute)

	if removed := r.Sweep(nickNow.Add(30 * time.Second)); removed != 0 {
		t.Fatalf("Sweep before expiry removed %d, want 0", removed)
	}
	if removed := r.Sweep(nickNow.Add(2 * time.Minute)); removed != 1 {
		t.Fatalf("Sweep after expiry removed %d, want 1", removed)
	}
	if _, ok := r.Lookup("alpha"); ok {
		t.Fatal("expired reservation still resolves to a claim")
	}
	other := mustReserve(t, r, "acc-2", "alpha", time.Minute)
	mustCommit(t, r, other)
}

func TestConcurrentReserveSameKeySingleWinner(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	taken := 0
	for i := 0; i < workers; i++ {
		account := "acc-" + string(rune('a'+i))
		wg.Add(1)
		go func(account string) {
			defer wg.Done()
			_, err := r.Reserve(account, "alpha", time.Minute)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrNicknameTaken):
				taken++
			}
		}(account)
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("concurrent reserve winners = %d, want exactly 1", winners)
	}
	if taken != workers-1 {
		t.Fatalf("concurrent reserve rejections = %d, want %d", taken, workers-1)
	}
}

func TestRenameEnforcesCooldownAndQuota(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{RenameCooldown: time.Hour, MaxRenames: 2})
	initial := mustReserve(t, r, "acc-1", "alpha", time.Minute)
	mustCommit(t, r, initial)

	if _, err := r.Rename("acc-1", "beta"); err != nil {
		t.Fatalf("first Rename failed: %v", err)
	}
	stats, err := r.Stats("acc-1")
	if err != nil {
		t.Fatalf("Stats after first rename failed: %v", err)
	}
	if stats.Used != 1 || stats.Remaining != 1 {
		t.Fatalf("Stats after first rename = %+v, want used 1 remaining 1", stats)
	}
	if !stats.CooldownUntil.Equal(nickNow.Add(time.Hour)) {
		t.Fatalf("CooldownUntil = %v, want %v", stats.CooldownUntil, nickNow.Add(time.Hour))
	}
	if _, err := r.Rename("acc-1", "gamma"); !errors.Is(err, impl.ErrRenameCooldown) {
		t.Fatalf("second immediate Rename error = %v, want ErrRenameCooldown", err)
	}

	r.SetNow(nickNow.Add(2 * time.Hour))
	if _, err := r.Rename("acc-1", "gamma"); err != nil {
		t.Fatalf("Rename after cooldown failed: %v", err)
	}
	r.SetNow(nickNow.Add(4 * time.Hour))
	if _, err := r.Rename("acc-1", "delta"); !errors.Is(err, impl.ErrRenameQuota) {
		t.Fatalf("third Rename error = %v, want ErrRenameQuota", err)
	}
}

func TestRenameReleasesPreviousNickname(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{RenameCooldown: time.Minute, MaxRenames: 3})
	initial := mustReserve(t, r, "acc-1", "alpha", time.Minute)
	mustCommit(t, r, initial)

	if _, err := r.Rename("acc-1", "beta"); err != nil {
		t.Fatalf("Rename failed: %v", err)
	}
	if _, ok := r.Lookup("alpha"); ok {
		t.Fatal("old nickname still resolves after Rename")
	}
	claim, ok := r.Lookup("beta")
	if !ok || claim.AccountID != "acc-1" {
		t.Fatalf("new nickname claim = %+v ok=%v", claim, ok)
	}
	reclaimed := mustReserve(t, r, "acc-2", "ALPHA", time.Minute)
	mustCommit(t, r, reclaimed)
}

func TestSnapshotRestorePreservesTicketsAndCooldown(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{RenameCooldown: time.Hour, MaxRenames: 3})
	initial := mustReserve(t, r, "acc-1", "alpha", time.Minute)
	mustCommit(t, r, initial)
	pending := mustReserve(t, r, "acc-2", "beta", 10*time.Minute)
	if _, err := r.Rename("acc-1", "gamma"); err != nil {
		t.Fatalf("Rename before snapshot failed: %v", err)
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newNickRegistry(impl.RegistryConfig{RenameCooldown: time.Hour, MaxRenames: 3})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	claim, ok := restored.Lookup("gamma")
	if !ok || claim.AccountID != "acc-1" {
		t.Fatalf("restored claim = %+v ok=%v", claim, ok)
	}
	if _, ok := restored.Lookup("alpha"); ok {
		t.Fatal("released nickname came back after Restore")
	}
	stored, ok := restored.TicketByID(pending.ID)
	if !ok || stored.State != impl.TicketPending {
		t.Fatalf("restored pending ticket = %+v ok=%v", stored, ok)
	}
	restored.SetNow(nickNow.Add(5 * time.Minute))
	if err := restored.Commit(pending); err != nil {
		t.Fatalf("Commit pending ticket after Restore failed: %v", err)
	}
	stats, err := restored.Stats("acc-1")
	if err != nil {
		t.Fatalf("Stats after Restore failed: %v", err)
	}
	if stats.Used != 1 || !stats.CooldownUntil.Equal(nickNow.Add(time.Hour)) {
		t.Fatalf("restored stats = %+v, want used 1 cooldown %v", stats, nickNow.Add(time.Hour))
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newNickRegistry(impl.RegistryConfig{})
	ticket := mustReserve(t, r, "acc-1", "alpha", time.Minute)
	mustCommit(t, r, ticket)

	if err := r.Restore([]byte("{not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := r.Lookup("alpha"); !ok {
		t.Fatal("failed Restore destroyed the live claim")
	}
}
