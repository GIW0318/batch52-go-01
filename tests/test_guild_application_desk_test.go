package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev2-04"
)

var guildNow = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newDesk() *impl.GuildApplicationDesk {
	d := impl.NewGuildApplicationDesk(impl.DeskConfig{MaxPendingPerPlayer: 3, MaxGuilds: 8})
	d.SetNow(guildNow)
	return d
}

func mustPolicy(t *testing.T, d *impl.GuildApplicationDesk, guildID string, p impl.Policy) {
	t.Helper()
	if err := d.SetPolicy(guildID, p); err != nil {
		t.Fatalf("SetPolicy(%s) failed: %v", guildID, err)
	}
}

func mustFound(t *testing.T, d *impl.GuildApplicationDesk, guildID, playerID string) impl.Member {
	t.Helper()
	m, err := d.Found(guildID, playerID, "Guild Master")
	if err != nil {
		t.Fatalf("Found(%s, %s) failed: %v", guildID, playerID, err)
	}
	return m
}

func TestSetPolicyValidatesAndFounderCreation(t *testing.T) {
	d := newDesk()
	err := d.SetPolicy("g1", impl.Policy{MaxMembers: 0, ApplicationTTL: time.Minute})
	if !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("SetPolicy zero capacity error = %v, want ErrInvalidPolicy", err)
	}

	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	if _, err := d.Found("g1", "  ", "Officer"); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("Found blank player error = %v, want ErrInvalidPlayer", err)
	}
	founder := mustFound(t, d, "g1", "lead")
	if founder.GuildID != "g1" || founder.PlayerID != "lead" || founder.Title != "Guild Master" {
		t.Fatalf("founder = %+v, want g1/lead/Guild Master", founder)
	}
	if _, err := d.Found("g1", "other", "Officer"); !errors.Is(err, impl.ErrGuildExists) {
		t.Fatalf("second Found error = %v, want ErrGuildExists", err)
	}
}

func TestApplyRejectsUnknownGuild(t *testing.T) {
	d := newDesk()
	if _, err := d.Apply("ghost", "p1", "hello"); !errors.Is(err, impl.ErrGuildUnknown) {
		t.Fatalf("Apply unknown guild error = %v, want ErrGuildUnknown", err)
	}
	if _, err := d.Apply("  ", "p1", "hello"); !errors.Is(err, impl.ErrInvalidGuild) {
		t.Fatalf("Apply blank guild error = %v, want ErrInvalidGuild", err)
	}
}

func TestApplyRefreshesDuplicatePending(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")

	first, err := d.Apply("g1", "p1", "first note")
	if err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	d.SetNow(guildNow.Add(2 * time.Minute))
	second, err := d.Apply("g1", "p1", "second note")
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate Apply created a new ticket: first=%s second=%s", first.ID, second.ID)
	}
	if !second.CreatedAt.Equal(guildNow.Add(2 * time.Minute)) {
		t.Fatalf("refreshed CreatedAt = %v, want %v", second.CreatedAt, guildNow.Add(2*time.Minute))
	}
	if !second.ExpiresAt.Equal(guildNow.Add(12 * time.Minute)) {
		t.Fatalf("refreshed ExpiresAt = %v, want %v", second.ExpiresAt, guildNow.Add(12*time.Minute))
	}
	if second.State != impl.TicketPending {
		t.Fatalf("refreshed state = %s, want pending", second.State)
	}
}

func TestApplyEnforcesPendingLimitAcrossGuilds(t *testing.T) {
	d := impl.NewGuildApplicationDesk(impl.DeskConfig{MaxPendingPerPlayer: 2, MaxGuilds: 8})
	d.SetNow(guildNow)
	for _, guildID := range []string{"g1", "g2", "g3"} {
		mustPolicy(t, d, guildID, impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
		mustFound(t, d, guildID, "lead-"+guildID)
	}
	if _, err := d.Apply("g1", "p1", ""); err != nil {
		t.Fatalf("Apply(g1) failed: %v", err)
	}
	if _, err := d.Apply("g2", "p1", ""); err != nil {
		t.Fatalf("Apply(g2) failed: %v", err)
	}
	if _, err := d.Apply("g3", "p1", ""); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("third Apply error = %v, want ErrPendingLimit", err)
	}
}

func TestInviteRequiresMemberInviter(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")

	if _, err := d.Invite("g1", "p1", "stranger", time.Minute); !errors.Is(err, impl.ErrInviterNotMember) {
		t.Fatalf("Invite from stranger error = %v, want ErrInviterNotMember", err)
	}
	token, err := d.Invite("g1", "p1", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite from member failed: %v", err)
	}
	if token.GuildID != "g1" || token.PlayerID != "p1" || token.InviterID != "lead" {
		t.Fatalf("token = %+v, want g1/p1 invited by lead", token)
	}
	if !token.ExpiresAt.Equal(guildNow.Add(time.Minute)) {
		t.Fatalf("token ExpiresAt = %v, want %v", token.ExpiresAt, guildNow.Add(time.Minute))
	}
}

func TestAcceptCreatesMemberFromInvite(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	token, err := d.Invite("g1", "p1", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite failed: %v", err)
	}

	member, err := d.Accept(token.ID)
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if member.PlayerID != "p1" || !member.ViaInvite || !member.JoinedAt.Equal(guildNow) {
		t.Fatalf("accepted member = %+v, want p1 via invite at %v", member, guildNow)
	}
	members, err := d.Members("g1")
	if err != nil {
		t.Fatalf("Members failed: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("member count = %d, want 2", len(members))
	}
}

func TestAcceptRejectsExpiredToken(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	token, err := d.Invite("g1", "p1", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite failed: %v", err)
	}

	d.SetNow(guildNow.Add(2 * time.Minute))
	if _, err := d.Accept(token.ID); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("Accept expired token error = %v, want ErrTokenExpired", err)
	}
}

func TestAcceptRejectsReusedToken(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	token, err := d.Invite("g1", "p1", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite failed: %v", err)
	}
	if _, err := d.Accept(token.ID); err != nil {
		t.Fatalf("first Accept failed: %v", err)
	}
	if _, err := d.Accept(token.ID); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("second Accept error = %v, want ErrTokenNotFound", err)
	}
}

func TestAcceptRejectsWhenGuildFull(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 2, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	first, err := d.Invite("g1", "p1", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite(p1) failed: %v", err)
	}
	second, err := d.Invite("g1", "p2", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite(p2) failed: %v", err)
	}
	if _, err := d.Accept(first.ID); err != nil {
		t.Fatalf("Accept(p1) failed: %v", err)
	}
	if _, err := d.Accept(second.ID); !errors.Is(err, impl.ErrGuildFull) {
		t.Fatalf("Accept when full error = %v, want ErrGuildFull", err)
	}
	members, err := d.Members("g1")
	if err != nil {
		t.Fatalf("Members failed: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("member count after rejected accept = %d, want 2", len(members))
	}
}

func TestKickFreesSlotForQueuedApplication(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 2, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")

	first, err := d.Apply("g1", "p1", "please")
	if err != nil {
		t.Fatalf("Apply(p1) failed: %v", err)
	}
	if _, err := d.Accept(first.ID); err != nil {
		t.Fatalf("Accept(p1 application) failed: %v", err)
	}
	if _, err := d.Invite("g1", "p3", "lead", time.Minute); !errors.Is(err, impl.ErrGuildFull) {
		t.Fatalf("Invite when full error = %v, want ErrGuildFull", err)
	}
	second, err := d.Apply("g1", "p2", "queue me")
	if err != nil {
		t.Fatalf("Apply(p2) failed: %v", err)
	}
	if err := d.Kick("g1", "p1"); err != nil {
		t.Fatalf("Kick(p1) failed: %v", err)
	}
	member, err := d.Accept(second.ID)
	if err != nil {
		t.Fatalf("Accept queued application after Kick failed: %v", err)
	}
	if member.PlayerID != "p2" || member.ViaInvite {
		t.Fatalf("queued member = %+v, want p2 joined via application", member)
	}
}

func TestDeclineStartsCooldown(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationCooldown: 10 * time.Minute, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	ticket, err := d.Apply("g1", "p1", "hello")
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if err := d.Decline(ticket.ID, "roster full"); err != nil {
		t.Fatalf("Decline failed: %v", err)
	}
	if err := d.Decline(ticket.ID, "again"); !errors.Is(err, impl.ErrTicketClosed) {
		t.Fatalf("second Decline error = %v, want ErrTicketClosed", err)
	}
	if _, err := d.Apply("g1", "p1", "retry"); !errors.Is(err, impl.ErrApplicationCooldown) {
		t.Fatalf("Apply during cooldown error = %v, want ErrApplicationCooldown", err)
	}
	d.SetNow(guildNow.Add(11 * time.Minute))
	if _, err := d.Apply("g1", "p1", "retry"); err != nil {
		t.Fatalf("Apply after cooldown failed: %v", err)
	}
}

func TestWithdrawRemovesPendingTickets(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustPolicy(t, d, "g2", impl.Policy{MaxMembers: 3, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead-g1")
	mustFound(t, d, "g2", "lead-g2")

	first, err := d.Apply("g1", "p1", "")
	if err != nil {
		t.Fatalf("Apply(g1) failed: %v", err)
	}
	second, err := d.Apply("g2", "p1", "")
	if err != nil {
		t.Fatalf("Apply(g2) failed: %v", err)
	}
	if err := d.Withdraw("p1"); err != nil {
		t.Fatalf("Withdraw failed: %v", err)
	}
	if err := d.Decline(first.ID, "gone"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Decline withdrawn g1 ticket error = %v, want ErrTicketNotFound", err)
	}
	if err := d.Decline(second.ID, "gone"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Decline withdrawn g2 ticket error = %v, want ErrTicketNotFound", err)
	}
}

func TestExpireDropsStaleTicketsAndTokens(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationTTL: time.Minute})
	mustFound(t, d, "g1", "lead")
	ticket, err := d.Apply("g1", "p1", "")
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	token, err := d.Invite("g1", "p2", "lead", time.Minute)
	if err != nil {
		t.Fatalf("Invite failed: %v", err)
	}

	expired := guildNow.Add(2 * time.Minute)
	d.SetNow(expired)
	if removed := d.Expire(expired); removed != 2 {
		t.Fatalf("Expire removed %d entries, want 2", removed)
	}
	if _, err := d.Accept(token.ID); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("Accept expired-and-swept token error = %v, want ErrTokenNotFound", err)
	}
	if err := d.Decline(ticket.ID, "late"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("Decline swept ticket error = %v, want ErrTicketNotFound", err)
	}
}

func TestConcurrentAcceptHonorsMemberCap(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 2, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")

	const players = 8
	tokens := make([]string, 0, players)
	for i := 0; i < players; i++ {
		playerID := "p" + string(rune('a'+i))
		token, err := d.Invite("g1", playerID, "lead", 10*time.Minute)
		if err != nil {
			t.Fatalf("Invite(%s) failed: %v", playerID, err)
		}
		tokens = append(tokens, token.ID)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	full := 0
	for _, id := range tokens {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := d.Accept(id)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				accepted++
			case errors.Is(err, impl.ErrGuildFull):
				full++
			}
		}(id)
	}
	wg.Wait()

	if accepted != 1 {
		t.Fatalf("concurrent accept winners = %d, want exactly 1", accepted)
	}
	if full != players-1 {
		t.Fatalf("concurrent full rejections = %d, want %d", full, players-1)
	}
	members, err := d.Members("g1")
	if err != nil {
		t.Fatalf("Members failed: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("member count after concurrent accepts = %d, want 2", len(members))
	}
}

func TestSnapshotRestorePreservesCooldownAndTokens(t *testing.T) {
	d := newDesk()
	mustPolicy(t, d, "g1", impl.Policy{MaxMembers: 3, ApplicationCooldown: 10 * time.Minute, ApplicationTTL: 10 * time.Minute})
	mustFound(t, d, "g1", "lead")
	ticket, err := d.Apply("g1", "p1", "")
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if err := d.Decline(ticket.ID, "no"); err != nil {
		t.Fatalf("Decline failed: %v", err)
	}
	token, err := d.Invite("g1", "p2", "lead", 10*time.Minute)
	if err != nil {
		t.Fatalf("Invite failed: %v", err)
	}

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newDesk()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	members, err := restored.Members("g1")
	if err != nil {
		t.Fatalf("Members after Restore failed: %v", err)
	}
	if len(members) != 1 || members[0].PlayerID != "lead" {
		t.Fatalf("restored members = %+v, want only lead", members)
	}
	if _, err := restored.Apply("g1", "p1", "retry"); !errors.Is(err, impl.ErrApplicationCooldown) {
		t.Fatalf("Apply after Restore error = %v, want preserved cooldown", err)
	}
	if _, err := restored.Accept(token.ID); err != nil {
		t.Fatalf("Accept invited token after Restore failed: %v", err)
	}
	if _, err := restored.Accept(token.ID); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("reused token after Restore error = %v, want ErrTokenNotFound", err)
	}
}
