package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidGuild        = errors.New("invalid guild id")
	ErrInvalidPlayer       = errors.New("invalid player id")
	ErrInvalidPolicy       = errors.New("invalid guild policy")
	ErrInvalidTTL          = errors.New("invite ttl must be positive")
	ErrInvalidNote         = errors.New("application note is too long")
	ErrGuildLimit          = errors.New("guild limit reached")
	ErrGuildUnknown        = errors.New("guild is not registered")
	ErrGuildExists         = errors.New("guild already has a founder")
	ErrGuildFull           = errors.New("guild member limit reached")
	ErrAlreadyMember       = errors.New("player is already a member")
	ErrNotMember           = errors.New("player is not a member")
	ErrInviterNotMember    = errors.New("inviter is not a guild member")
	ErrPendingLimit        = errors.New("pending application limit reached")
	ErrApplicationCooldown = errors.New("application cooldown still active")
	ErrTicketNotFound      = errors.New("application ticket not found")
	ErrTicketClosed        = errors.New("application ticket is no longer pending")
	ErrTicketExpired       = errors.New("application ticket expired")
	ErrTokenNotFound       = errors.New("invite token not found")
	ErrTokenExpired        = errors.New("invite token expired")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	TicketPending   = "pending"
	TicketDeclined  = "declined"
	TicketWithdrawn = "withdrawn"
	TicketExpired   = "expired"
	TicketAccepted  = "accepted"

	ticketIDPrefix = "ticket-"
	tokenIDPrefix  = "token-"
	snapshotFormat = 1
)

// Policy is the per-guild admission rule set.
type Policy struct {
	MaxMembers          int
	ApplicationCooldown time.Duration
	ApplicationTTL      time.Duration
}

// Ticket is one membership application.
type Ticket struct {
	ID        string
	GuildID   string
	PlayerID  string
	Note      string
	State     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Token is one single-use invitation.
type Token struct {
	ID        string
	GuildID   string
	PlayerID  string
	InviterID string
	ExpiresAt time.Time
}

// Member is one accepted guild member.
type Member struct {
	GuildID   string
	PlayerID  string
	Title     string
	JoinedAt  time.Time
	ViaInvite bool
}

// DeskConfig bounds the desk.
type DeskConfig struct {
	MaxPendingPerPlayer int
	MaxGuilds           int
}

type guildState struct {
	Policy  Policy
	Founded bool
	Members map[string]Member
}

type guildPlayerKey struct {
	GuildID  string
	PlayerID string
}

type snapshotGuild struct {
	Policy  Policy   `json:"policy"`
	Founded bool     `json:"founded"`
	Members []Member `json:"members"`
}

type snapshotCooldown struct {
	GuildID  string    `json:"guild_id"`
	PlayerID string    `json:"player_id"`
	Until    time.Time `json:"until"`
}

type deskSnapshot struct {
	Format     int                      `json:"format"`
	Config     DeskConfig               `json:"config"`
	Now        time.Time                `json:"now"`
	Guilds     map[string]snapshotGuild `json:"guilds"`
	Tickets    map[string]Ticket        `json:"tickets"`
	Tokens     map[string]Token         `json:"tokens"`
	Cooldowns  []snapshotCooldown       `json:"cooldowns"`
	NextTicket uint64                   `json:"next_ticket"`
	NextToken  uint64                   `json:"next_token"`
}

// GuildApplicationDesk owns guild policies, applications, invitations and the
// membership roster.
type GuildApplicationDesk struct {
	mu sync.Mutex

	cfg DeskConfig
	now time.Time

	guilds    map[string]*guildState
	tickets   map[string]Ticket
	tokens    map[string]Token
	ticketIdx map[guildPlayerKey]string
	tokenIdx  map[guildPlayerKey]string
	cooldowns map[guildPlayerKey]time.Time

	nextTicket uint64
	nextToken  uint64
}

func NewGuildApplicationDesk(cfg DeskConfig) *GuildApplicationDesk {
	return &GuildApplicationDesk{
		cfg:       cfg,
		guilds:    make(map[string]*guildState),
		tickets:   make(map[string]Ticket),
		tokens:    make(map[string]Token),
		ticketIdx: make(map[guildPlayerKey]string),
		tokenIdx:  make(map[guildPlayerKey]string),
		cooldowns: make(map[guildPlayerKey]time.Time),
	}
}

func (d *GuildApplicationDesk) SetNow(now time.Time) {
	d.mu.Lock()
	d.now = now
	d.mu.Unlock()
}

func (d *GuildApplicationDesk) SetPolicy(guildID string, p Policy) error {
	if isBlank(guildID) {
		return ErrInvalidGuild
	}
	if p.MaxMembers <= 0 || p.ApplicationTTL <= 0 || p.ApplicationCooldown < 0 {
		return ErrInvalidPolicy
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if g, ok := d.guilds[guildID]; ok {
		g.Policy = p
		return nil
	}
	if len(d.guilds) >= d.cfg.MaxGuilds {
		return ErrGuildLimit
	}
	d.guilds[guildID] = &guildState{
		Policy:  p,
		Members: make(map[string]Member),
	}
	return nil
}

func (d *GuildApplicationDesk) Found(guildID, playerID, title string) (Member, error) {
	if isBlank(guildID) {
		return Member{}, ErrInvalidGuild
	}
	if isBlank(playerID) {
		return Member{}, ErrInvalidPlayer
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return Member{}, ErrGuildUnknown
	}
	if g.Founded || len(g.Members) != 0 {
		return Member{}, ErrGuildExists
	}

	m := Member{
		GuildID:  guildID,
		PlayerID: playerID,
		Title:    title,
		JoinedAt: d.now,
	}
	g.Members[playerID] = m
	g.Founded = true
	return m, nil
}

func (d *GuildApplicationDesk) Apply(guildID, playerID string, note string) (Ticket, error) {
	if isBlank(guildID) {
		return Ticket{}, ErrInvalidGuild
	}
	if isBlank(playerID) {
		return Ticket{}, ErrInvalidPlayer
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return Ticket{}, ErrGuildUnknown
	}
	if _, ok := g.Members[playerID]; ok {
		return Ticket{}, ErrAlreadyMember
	}

	key := guildPlayerKey{GuildID: guildID, PlayerID: playerID}
	if id, ok := d.ticketIdx[key]; ok {
		if t, exists := d.tickets[id]; exists && t.State == TicketPending {
			t.Note = note
			t.CreatedAt = d.now
			t.ExpiresAt = d.now.Add(g.Policy.ApplicationTTL)
			d.tickets[id] = t
			return t, nil
		}
		delete(d.ticketIdx, key)
	}

	if until, ok := d.cooldowns[key]; ok && d.now.Before(until) {
		return Ticket{}, ErrApplicationCooldown
	}
	if d.pendingCountLocked(playerID) >= d.cfg.MaxPendingPerPlayer {
		return Ticket{}, ErrPendingLimit
	}

	id := d.newTicketIDLocked()
	t := Ticket{
		ID:        id,
		GuildID:   guildID,
		PlayerID:  playerID,
		Note:      note,
		State:     TicketPending,
		CreatedAt: d.now,
		ExpiresAt: d.now.Add(g.Policy.ApplicationTTL),
	}
	d.tickets[id] = t
	d.ticketIdx[key] = id
	return t, nil
}

func (d *GuildApplicationDesk) Invite(guildID, playerID, inviterID string, ttl time.Duration) (Token, error) {
	if isBlank(guildID) {
		return Token{}, ErrInvalidGuild
	}
	if isBlank(playerID) {
		return Token{}, ErrInvalidPlayer
	}
	if ttl <= 0 {
		return Token{}, ErrInvalidTTL
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return Token{}, ErrGuildUnknown
	}
	if _, ok := g.Members[inviterID]; !ok {
		return Token{}, ErrInviterNotMember
	}
	if _, ok := g.Members[playerID]; ok {
		return Token{}, ErrAlreadyMember
	}
	if len(g.Members) >= g.Policy.MaxMembers {
		return Token{}, ErrGuildFull
	}

	key := guildPlayerKey{GuildID: guildID, PlayerID: playerID}
	if id, ok := d.tokenIdx[key]; ok {
		if t, exists := d.tokens[id]; exists {
			t.ExpiresAt = d.now.Add(ttl)
			d.tokens[id] = t
			return t, nil
		}
		delete(d.tokenIdx, key)
	}

	id := d.newTokenIDLocked()
	t := Token{
		ID:        id,
		GuildID:   guildID,
		PlayerID:  playerID,
		InviterID: inviterID,
		ExpiresAt: d.now.Add(ttl),
	}
	d.tokens[id] = t
	d.tokenIdx[key] = id
	return t, nil
}

func (d *GuildApplicationDesk) Accept(ref string) (Member, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if t, ok := d.tokens[ref]; ok {
		if !d.now.Before(t.ExpiresAt) {
			return Member{}, ErrTokenExpired
		}
		g, ok := d.guilds[t.GuildID]
		if !ok {
			delete(d.tokens, ref)
			delete(d.tokenIdx, guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID})
			return Member{}, ErrTokenNotFound
		}
		if _, ok := g.Members[t.PlayerID]; ok {
			return Member{}, ErrAlreadyMember
		}
		if len(g.Members) >= g.Policy.MaxMembers {
			return Member{}, ErrGuildFull
		}

		m := Member{
			GuildID:   t.GuildID,
			PlayerID:  t.PlayerID,
			JoinedAt:  d.now,
			ViaInvite: true,
		}
		g.Members[t.PlayerID] = m
		delete(d.tokens, ref)
		delete(d.tokenIdx, guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID})
		d.clearPendingLocked(t.GuildID, t.PlayerID, "")
		return m, nil
	}

	if t, ok := d.tickets[ref]; ok {
		if t.State != TicketPending {
			return Member{}, ErrTicketClosed
		}
		if !d.now.Before(t.ExpiresAt) {
			return Member{}, ErrTicketExpired
		}
		g, ok := d.guilds[t.GuildID]
		if !ok {
			return Member{}, ErrTicketNotFound
		}
		if _, ok := g.Members[t.PlayerID]; ok {
			return Member{}, ErrAlreadyMember
		}
		if len(g.Members) >= g.Policy.MaxMembers {
			return Member{}, ErrGuildFull
		}

		m := Member{
			GuildID:  t.GuildID,
			PlayerID: t.PlayerID,
			JoinedAt: d.now,
		}
		g.Members[t.PlayerID] = m

		key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
		delete(d.ticketIdx, key)
		t.State = TicketAccepted
		d.tickets[t.ID] = t
		d.clearPendingLocked(t.GuildID, t.PlayerID, t.ID)
		return m, nil
	}

	if strings.HasPrefix(ref, tokenIDPrefix) {
		return Member{}, ErrTokenNotFound
	}
	return Member{}, ErrTicketNotFound
}

func (d *GuildApplicationDesk) Decline(ticket string, reason string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	t, ok := d.tickets[ticket]
	if !ok {
		return ErrTicketNotFound
	}
	if t.State != TicketPending {
		return ErrTicketClosed
	}
	if !d.now.Before(t.ExpiresAt) {
		return ErrTicketExpired
	}

	t.State = TicketDeclined
	d.tickets[ticket] = t
	key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
	delete(d.ticketIdx, key)

	if g, ok := d.guilds[t.GuildID]; ok && g.Policy.ApplicationCooldown > 0 {
		d.cooldowns[key] = d.now.Add(g.Policy.ApplicationCooldown)
	}
	return nil
}

func (d *GuildApplicationDesk) Withdraw(playerID string) error {
	if isBlank(playerID) {
		return ErrInvalidPlayer
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	for key, id := range d.ticketIdx {
		if key.PlayerID != playerID {
			continue
		}
		if t, ok := d.tickets[id]; ok && t.State == TicketPending {
			delete(d.tickets, id)
		}
		delete(d.ticketIdx, key)
	}
	return nil
}

func (d *GuildApplicationDesk) Kick(guildID, playerID string) error {
	if isBlank(guildID) {
		return ErrInvalidGuild
	}
	if isBlank(playerID) {
		return ErrInvalidPlayer
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return ErrGuildUnknown
	}
	if _, ok := g.Members[playerID]; !ok {
		return ErrNotMember
	}
	delete(g.Members, playerID)
	return nil
}

func (d *GuildApplicationDesk) SetTitle(guildID, playerID, title string) error {
	if isBlank(guildID) {
		return ErrInvalidGuild
	}
	if isBlank(playerID) {
		return ErrInvalidPlayer
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return ErrGuildUnknown
	}
	m, ok := g.Members[playerID]
	if !ok {
		return ErrNotMember
	}
	m.Title = title
	g.Members[playerID] = m
	return nil
}

func (d *GuildApplicationDesk) Disband(guildID string) error {
	if isBlank(guildID) {
		return ErrInvalidGuild
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.guilds[guildID]; !ok {
		return ErrGuildUnknown
	}
	delete(d.guilds, guildID)

	for id, t := range d.tickets {
		if t.GuildID == guildID {
			delete(d.tickets, id)
		}
	}
	for key := range d.ticketIdx {
		if key.GuildID == guildID {
			delete(d.ticketIdx, key)
		}
	}
	for id, t := range d.tokens {
		if t.GuildID == guildID {
			delete(d.tokens, id)
		}
	}
	for key := range d.tokenIdx {
		if key.GuildID == guildID {
			delete(d.tokenIdx, key)
		}
	}
	for key := range d.cooldowns {
		if key.GuildID == guildID {
			delete(d.cooldowns, key)
		}
	}
	return nil
}

func (d *GuildApplicationDesk) Members(guildID string) ([]Member, error) {
	if isBlank(guildID) {
		return nil, ErrInvalidGuild
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	g, ok := d.guilds[guildID]
	if !ok {
		return nil, ErrGuildUnknown
	}
	return sortedMembers(g), nil
}

func (d *GuildApplicationDesk) Expire(now time.Time) int {
	d.mu.Lock()
	defer d.mu.Unlock()

	removed := 0
	for id, t := range d.tickets {
		if t.State != TicketPending || now.Before(t.ExpiresAt) {
			continue
		}
		delete(d.tickets, id)
		key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
		if d.ticketIdx[key] == id {
			delete(d.ticketIdx, key)
		}
		removed++
	}
	for id, t := range d.tokens {
		if now.Before(t.ExpiresAt) {
			continue
		}
		delete(d.tokens, id)
		key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
		if d.tokenIdx[key] == id {
			delete(d.tokenIdx, key)
		}
		removed++
	}
	return removed
}

func (d *GuildApplicationDesk) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	snap := deskSnapshot{
		Format:     snapshotFormat,
		Config:     d.cfg,
		Now:        d.now,
		Guilds:     make(map[string]snapshotGuild, len(d.guilds)),
		Tickets:    make(map[string]Ticket, len(d.tickets)),
		Tokens:     make(map[string]Token, len(d.tokens)),
		NextTicket: d.nextTicket,
		NextToken:  d.nextToken,
	}
	for id, g := range d.guilds {
		snap.Guilds[id] = snapshotGuild{
			Policy:  g.Policy,
			Founded: g.Founded,
			Members: sortedMembers(g),
		}
	}
	for id, t := range d.tickets {
		snap.Tickets[id] = t
	}
	for id, t := range d.tokens {
		snap.Tokens[id] = t
	}
	snap.Cooldowns = make([]snapshotCooldown, 0, len(d.cooldowns))
	for key, until := range d.cooldowns {
		snap.Cooldowns = append(snap.Cooldowns, snapshotCooldown{
			GuildID:  key.GuildID,
			PlayerID: key.PlayerID,
			Until:    until,
		})
	}
	sort.Slice(snap.Cooldowns, func(i, j int) bool {
		if snap.Cooldowns[i].GuildID != snap.Cooldowns[j].GuildID {
			return snap.Cooldowns[i].GuildID < snap.Cooldowns[j].GuildID
		}
		return snap.Cooldowns[i].PlayerID < snap.Cooldowns[j].PlayerID
	})
	return json.Marshal(snap)
}

func (d *GuildApplicationDesk) Restore(data []byte) error {
	var snap deskSnapshot
	if err := json.Unmarshal(data, &snap); err != nil || snap.Format != snapshotFormat {
		return ErrBadSnapshot
	}
	if snap.Guilds == nil || snap.Tickets == nil || snap.Tokens == nil {
		return ErrBadSnapshot
	}

	guilds := make(map[string]*guildState, len(snap.Guilds))
	for id, sg := range snap.Guilds {
		if isBlank(id) {
			return ErrBadSnapshot
		}
		if sg.Policy.MaxMembers <= 0 || sg.Policy.ApplicationTTL <= 0 || sg.Policy.ApplicationCooldown < 0 {
			return ErrBadSnapshot
		}
		members := make(map[string]Member, len(sg.Members))
		for _, m := range sg.Members {
			if isBlank(m.PlayerID) || m.GuildID != id {
				return ErrBadSnapshot
			}
			if _, exists := members[m.PlayerID]; exists {
				return ErrBadSnapshot
			}
			members[m.PlayerID] = m
		}
		guilds[id] = &guildState{Policy: sg.Policy, Founded: sg.Founded, Members: members}
	}

	tickets := make(map[string]Ticket, len(snap.Tickets))
	ticketIdx := make(map[guildPlayerKey]string)
	for id, t := range snap.Tickets {
		if isBlank(id) || t.ID != id {
			return ErrBadSnapshot
		}
		switch t.State {
		case TicketPending, TicketDeclined, TicketWithdrawn, TicketExpired, TicketAccepted:
		default:
			return ErrBadSnapshot
		}
		if _, ok := guilds[t.GuildID]; !ok || isBlank(t.PlayerID) {
			return ErrBadSnapshot
		}
		if t.State == TicketPending {
			key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
			if _, exists := ticketIdx[key]; exists {
				return ErrBadSnapshot
			}
			ticketIdx[key] = id
		}
		tickets[id] = t
	}

	tokens := make(map[string]Token, len(snap.Tokens))
	tokenIdx := make(map[guildPlayerKey]string)
	for id, t := range snap.Tokens {
		if isBlank(id) || t.ID != id {
			return ErrBadSnapshot
		}
		if _, ok := guilds[t.GuildID]; !ok || isBlank(t.PlayerID) {
			return ErrBadSnapshot
		}
		key := guildPlayerKey{GuildID: t.GuildID, PlayerID: t.PlayerID}
		if _, exists := tokenIdx[key]; exists {
			return ErrBadSnapshot
		}
		tokenIdx[key] = id
		tokens[id] = t
	}

	cooldowns := make(map[guildPlayerKey]time.Time, len(snap.Cooldowns))
	for _, c := range snap.Cooldowns {
		if isBlank(c.GuildID) || isBlank(c.PlayerID) {
			return ErrBadSnapshot
		}
		cooldowns[guildPlayerKey{GuildID: c.GuildID, PlayerID: c.PlayerID}] = c.Until
	}

	d.mu.Lock()
	d.cfg = snap.Config
	d.now = snap.Now
	d.guilds = guilds
	d.tickets = tickets
	d.tokens = tokens
	d.ticketIdx = ticketIdx
	d.tokenIdx = tokenIdx
	d.cooldowns = cooldowns
	d.nextTicket = snap.NextTicket
	d.nextToken = snap.NextToken
	d.mu.Unlock()
	return nil
}

func (d *GuildApplicationDesk) pendingCountLocked(playerID string) int {
	count := 0
	for _, t := range d.tickets {
		if t.PlayerID == playerID && t.State == TicketPending {
			count++
		}
	}
	return count
}

func (d *GuildApplicationDesk) clearPendingLocked(guildID, playerID, except string) {
	for key, id := range d.ticketIdx {
		if key.GuildID != guildID || key.PlayerID != playerID || id == except {
			continue
		}
		if t, ok := d.tickets[id]; ok && t.State == TicketPending {
			delete(d.tickets, id)
		}
		delete(d.ticketIdx, key)
	}
}

func (d *GuildApplicationDesk) newTicketIDLocked() string {
	for {
		d.nextTicket++
		id := fmt.Sprintf("%s%d", ticketIDPrefix, d.nextTicket)
		if _, exists := d.tickets[id]; !exists {
			return id
		}
	}
}

func (d *GuildApplicationDesk) newTokenIDLocked() string {
	for {
		d.nextToken++
		id := fmt.Sprintf("%s%d", tokenIDPrefix, d.nextToken)
		if _, exists := d.tokens[id]; !exists {
			return id
		}
	}
}

func sortedMembers(g *guildState) []Member {
	members := make([]Member, 0, len(g.Members))
	for _, m := range g.Members {
		members = append(members, m)
	}
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].JoinedAt.Equal(members[j].JoinedAt) {
			return members[i].PlayerID < members[j].PlayerID
		}
		return members[i].JoinedAt.Before(members[j].JoinedAt)
	})
	return members
}

func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}
