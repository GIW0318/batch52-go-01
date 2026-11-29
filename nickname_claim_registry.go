package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	ErrInvalidAccount    = errors.New("invalid account id")
	ErrInvalidRole       = errors.New("invalid role id")
	ErrInvalidNickname   = errors.New("invalid nickname")
	ErrForbiddenNickname = errors.New("nickname is forbidden")
	ErrNicknameTaken     = errors.New("nickname already claimed")
	ErrTicketNotFound    = errors.New("ticket not found")
	ErrTicketExpired     = errors.New("ticket expired")
	ErrTicketCommitted   = errors.New("ticket already committed")
	ErrTicketReleased    = errors.New("ticket already released")
	ErrPendingExists     = errors.New("account already holds a pending reservation")
	ErrInvalidTTL        = errors.New("ttl must be positive")
	ErrNoCurrentClaim    = errors.New("account has no committed claim")
	ErrSameNickname      = errors.New("new nickname equals current nickname")
	ErrRenameCooldown    = errors.New("rename cooldown still active")
	ErrRenameQuota       = errors.New("rename quota exhausted")
	ErrRoleNotFound      = errors.New("role is not bound to the account")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// RegistryConfig carries the rename budget shared by every role of an account.
type RegistryConfig struct {
	RenameCooldown time.Duration
	MaxRenames     int
	MaxClaims      int
}

// TicketState is the lifecycle state of a reservation ticket.
type TicketState string

const (
	TicketPending   TicketState = "pending"
	TicketCommitted TicketState = "committed"
	TicketReleased  TicketState = "released"
)

// Ticket is a pending or already settled nickname reservation.
type Ticket struct {
	ID        string
	AccountID string
	RoleID    string
	Key       string
	Raw       string
	State     TicketState
	ExpiresAt time.Time
}

// Claim is a committed nickname held by an account or one of its roles.
type Claim struct {
	Key       string
	AccountID string
	RoleID    string
	Raw       string
	Since     time.Time
}

// RenameStats reports the rename budget of one account.
type RenameStats struct {
	Used          int
	Remaining     int
	CooldownUntil time.Time
}

type accountBudget struct {
	Used          int       `json:"used"`
	CooldownUntil time.Time `json:"cooldown_until"`
}

// NicknameClaimRegistry owns reservation tickets, committed claims and the
// per-account rename budget.
type NicknameClaimRegistry struct {
	mu sync.Mutex

	cfg    RegistryConfig
	now    time.Time
	nowSet bool
	nextID uint64

	tickets      map[string]Ticket
	pending      map[string]string
	claims       map[string]Claim
	claimTickets map[string]string

	accountCurrent map[string]string
	roleCurrent    map[string]string
	roles          map[string]string

	forbiddenWords []string
	forbidden      map[string]struct{}
	homoglyphs     map[string]string
	budgets        map[string]accountBudget
}

func NewNicknameClaimRegistry(cfg RegistryConfig) *NicknameClaimRegistry {
	r := &NicknameClaimRegistry{cfg: cfg, now: time.Now(), nowSet: true}
	r.ensureInitLocked()
	return r
}

func (r *NicknameClaimRegistry) ensureInitLocked() {
	if !r.nowSet {
		r.now = time.Now()
		r.nowSet = true
	}
	if r.nextID == 0 {
		r.nextID = 1
	}
	if r.tickets == nil {
		r.tickets = make(map[string]Ticket)
	}
	if r.pending == nil {
		r.pending = make(map[string]string)
	}
	if r.claims == nil {
		r.claims = make(map[string]Claim)
	}
	if r.claimTickets == nil {
		r.claimTickets = make(map[string]string)
	}
	if r.accountCurrent == nil {
		r.accountCurrent = make(map[string]string)
	}
	if r.roleCurrent == nil {
		r.roleCurrent = make(map[string]string)
	}
	if r.roles == nil {
		r.roles = make(map[string]string)
	}
	if r.forbidden == nil {
		r.forbidden = make(map[string]struct{})
	}
	if r.homoglyphs == nil {
		r.homoglyphs = make(map[string]string)
	}
	if r.budgets == nil {
		r.budgets = make(map[string]accountBudget)
	}
}

func (r *NicknameClaimRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	r.now = now
	r.nowSet = true
	r.mu.Unlock()
}

func (r *NicknameClaimRegistry) BindRole(accountID, roleID string) error {
	if strings.TrimSpace(accountID) == "" {
		return ErrInvalidAccount
	}
	if strings.TrimSpace(roleID) == "" {
		return ErrInvalidRole
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()
	r.roles[roleID] = accountID
	return nil
}

func (r *NicknameClaimRegistry) SetForbidden(words []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	normalized := make(map[string]struct{}, len(words))
	for _, word := range words {
		key, err := normalizeNickname(word, r.homoglyphs)
		if err != nil {
			return err
		}
		normalized[key] = struct{}{}
	}

	r.forbiddenWords = append([]string(nil), words...)
	r.forbidden = normalized
	return nil
}

func (r *NicknameClaimRegistry) SetHomoglyphs(pairs map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	next := make(map[string]string, len(pairs))
	for from, to := range pairs {
		if len([]rune(from)) != 1 {
			return ErrInvalidNickname
		}
		next[from] = to
	}

	nextForbidden := make(map[string]struct{}, len(r.forbiddenWords))
	for _, word := range r.forbiddenWords {
		key, err := normalizeNickname(word, next)
		if err != nil {
			return err
		}
		nextForbidden[key] = struct{}{}
	}

	r.homoglyphs = next
	r.forbidden = nextForbidden
	return nil
}

func (r *NicknameClaimRegistry) Normalize(raw string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()
	return normalizeNickname(raw, r.homoglyphs)
}

func (r *NicknameClaimRegistry) Reserve(accountID, raw string, ttl time.Duration) (Ticket, error) {
	if strings.TrimSpace(accountID) == "" {
		return Ticket{}, ErrInvalidAccount
	}
	if ttl <= 0 {
		return Ticket{}, ErrInvalidTTL
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	key, err := normalizeNickname(raw, r.homoglyphs)
	if err != nil {
		return Ticket{}, err
	}
	if _, blocked := r.forbidden[key]; blocked {
		return Ticket{}, ErrForbiddenNickname
	}

	if id, ok := r.pending[key]; ok {
		ticket, exists := r.tickets[id]
		if exists && ticket.State == TicketPending {
			if ticket.AccountID == accountID {
				return ticket, nil
			}
			return Ticket{}, ErrNicknameTaken
		}
	}
	if claim, ok := r.claims[key]; ok {
		if claim.AccountID == accountID {
			if id, exists := r.claimTickets[key]; exists {
				if ticket, found := r.tickets[id]; found && ticket.State == TicketCommitted {
					return ticket, nil
				}
			}
		}
		return Ticket{}, ErrNicknameTaken
	}

	if r.atClaimLimitLocked() {
		return Ticket{}, ErrNicknameTaken
	}
	r.makeTicketRoomLocked()

	ticket := Ticket{
		ID:        r.allocateTicketIDLocked(),
		AccountID: accountID,
		Key:       key,
		Raw:       raw,
		State:     TicketPending,
		ExpiresAt: r.now.Add(ttl),
	}
	r.tickets[ticket.ID] = ticket
	r.pending[key] = ticket.ID
	return ticket, nil
}

func (r *NicknameClaimRegistry) Commit(ticket Ticket) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	stored, ok := r.tickets[ticket.ID]
	if !ok {
		return ErrTicketNotFound
	}
	switch stored.State {
	case TicketReleased:
		return ErrTicketReleased
	case TicketCommitted:
		// A repeated submission is idempotent; the first submission already won.
		return nil
	case TicketPending:
	default:
		return ErrTicketNotFound
	}

	if r.now.After(stored.ExpiresAt) {
		return ErrTicketExpired
	}
	if _, exists := r.claims[stored.Key]; exists {
		return ErrNicknameTaken
	}

	stored.State = TicketCommitted
	r.tickets[stored.ID] = stored
	delete(r.pending, stored.Key)
	r.recordClaimLocked(stored, r.now)
	return nil
}

func (r *NicknameClaimRegistry) Release(ticket Ticket) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	stored, ok := r.tickets[ticket.ID]
	if !ok {
		return ErrTicketNotFound
	}
	switch stored.State {
	case TicketCommitted:
		return ErrTicketCommitted
	case TicketReleased:
		return ErrTicketReleased
	case TicketPending:
	default:
		return ErrTicketNotFound
	}

	stored.State = TicketReleased
	r.tickets[stored.ID] = stored
	if r.pending[stored.Key] == stored.ID {
		delete(r.pending, stored.Key)
	}
	return nil
}

func (r *NicknameClaimRegistry) Lookup(raw string) (Claim, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	key, err := normalizeNickname(raw, r.homoglyphs)
	if err != nil {
		return Claim{}, false
	}
	claim, ok := r.claims[key]
	return claim, ok
}

func (r *NicknameClaimRegistry) TicketByID(id string) (Ticket, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	ticket, ok := r.tickets[id]
	return ticket, ok
}

func (r *NicknameClaimRegistry) ClaimRole(accountID, roleID, raw string) (Ticket, error) {
	if strings.TrimSpace(accountID) == "" {
		return Ticket{}, ErrInvalidAccount
	}
	if strings.TrimSpace(roleID) == "" {
		return Ticket{}, ErrInvalidRole
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	if r.roles[roleID] != accountID {
		return Ticket{}, ErrRoleNotFound
	}

	key, err := normalizeNickname(raw, r.homoglyphs)
	if err != nil {
		return Ticket{}, err
	}
	if _, blocked := r.forbidden[key]; blocked {
		return Ticket{}, ErrForbiddenNickname
	}

	if claim, ok := r.claims[key]; ok {
		if claim.AccountID == accountID && claim.RoleID == roleID {
			if id, exists := r.claimTickets[key]; exists {
				if ticket, found := r.tickets[id]; found && ticket.State == TicketCommitted {
					return ticket, nil
				}
			}
		}
		return Ticket{}, ErrNicknameTaken
	}
	if id, ok := r.pending[key]; ok {
		ticket, exists := r.tickets[id]
		if !exists || ticket.State != TicketPending {
			return Ticket{}, ErrNicknameTaken
		}
		if ticket.AccountID != accountID || (ticket.RoleID != "" && ticket.RoleID != roleID) {
			return Ticket{}, ErrNicknameTaken
		}
		if r.now.After(ticket.ExpiresAt) {
			return Ticket{}, ErrTicketExpired
		}
		ticket.RoleID = roleID
		ticket.State = TicketCommitted
		r.tickets[ticket.ID] = ticket
		delete(r.pending, key)
		r.recordClaimLocked(ticket, r.now)
		return ticket, nil
	}

	if r.atClaimLimitLocked() {
		return Ticket{}, ErrNicknameTaken
	}
	r.makeTicketRoomLocked()

	ticket := Ticket{
		ID:        r.allocateTicketIDLocked(),
		AccountID: accountID,
		RoleID:    roleID,
		Key:       key,
		Raw:       raw,
		State:     TicketCommitted,
		ExpiresAt: r.now,
	}
	r.tickets[ticket.ID] = ticket
	r.recordClaimLocked(ticket, r.now)
	return ticket, nil
}

func (r *NicknameClaimRegistry) Rename(accountID, raw string) (Ticket, error) {
	if strings.TrimSpace(accountID) == "" {
		return Ticket{}, ErrInvalidAccount
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()
	return r.renameLocked(accountID, "", raw, false)
}

func (r *NicknameClaimRegistry) RenameRole(accountID, roleID, raw string) (Ticket, error) {
	if strings.TrimSpace(accountID) == "" {
		return Ticket{}, ErrInvalidAccount
	}
	if strings.TrimSpace(roleID) == "" {
		return Ticket{}, ErrInvalidRole
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	if r.roles[roleID] != accountID {
		return Ticket{}, ErrRoleNotFound
	}
	return r.renameLocked(accountID, roleID, raw, true)
}

func (r *NicknameClaimRegistry) renameLocked(accountID, roleID, raw string, roleSpecific bool) (Ticket, error) {
	key, err := normalizeNickname(raw, r.homoglyphs)
	if err != nil {
		return Ticket{}, err
	}
	if _, blocked := r.forbidden[key]; blocked {
		return Ticket{}, ErrForbiddenNickname
	}

	current, ok := r.currentClaimLocked(accountID, roleID, roleSpecific)
	if !ok {
		return Ticket{}, ErrNoCurrentClaim
	}
	if current.Key == key {
		return Ticket{}, ErrSameNickname
	}
	if claim, ok := r.claims[key]; ok && (claim.AccountID != current.AccountID || claim.RoleID != current.RoleID) {
		return Ticket{}, ErrNicknameTaken
	}
	if claim, ok := r.claims[key]; ok && claim.Key != current.Key {
		return Ticket{}, ErrNicknameTaken
	}
	if _, ok := r.pending[key]; ok {
		return Ticket{}, ErrNicknameTaken
	}

	budget := r.budgets[accountID]
	if r.cfg.RenameCooldown > 0 && r.now.Before(budget.CooldownUntil) {
		return Ticket{}, ErrRenameCooldown
	}
	if r.cfg.MaxRenames > 0 && budget.Used >= r.cfg.MaxRenames {
		return Ticket{}, ErrRenameQuota
	}

	oldTicketID := r.claimTickets[current.Key]
	if oldTicket, exists := r.tickets[oldTicketID]; exists {
		oldTicket.State = TicketReleased
		r.tickets[oldTicket.ID] = oldTicket
	}
	delete(r.claims, current.Key)
	delete(r.claimTickets, current.Key)
	if current.RoleID == "" {
		if r.accountCurrent[accountID] == current.Key {
			delete(r.accountCurrent, accountID)
		}
	} else {
		slot := roleSlot(accountID, current.RoleID)
		if r.roleCurrent[slot] == current.Key {
			delete(r.roleCurrent, slot)
		}
	}

	r.makeTicketRoomLocked()
	next := Ticket{
		ID:        r.allocateTicketIDLocked(),
		AccountID: accountID,
		RoleID:    current.RoleID,
		Key:       key,
		Raw:       raw,
		State:     TicketCommitted,
		ExpiresAt: r.now,
	}
	r.tickets[next.ID] = next
	r.recordClaimLocked(next, r.now)

	budget.Used++
	if r.cfg.RenameCooldown > 0 {
		budget.CooldownUntil = r.now.Add(r.cfg.RenameCooldown)
	} else {
		budget.CooldownUntil = time.Time{}
	}
	r.budgets[accountID] = budget
	return next, nil
}

func (r *NicknameClaimRegistry) Stats(accountID string) (RenameStats, error) {
	if strings.TrimSpace(accountID) == "" {
		return RenameStats{}, ErrInvalidAccount
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	budget := r.budgets[accountID]
	remaining := int(^uint(0) >> 1)
	if r.cfg.MaxRenames > 0 {
		remaining = r.cfg.MaxRenames - budget.Used
		if remaining < 0 {
			remaining = 0
		}
	}
	return RenameStats{
		Used:          budget.Used,
		Remaining:     remaining,
		CooldownUntil: budget.CooldownUntil,
	}, nil
}

func (r *NicknameClaimRegistry) Sweep(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	if now.IsZero() {
		now = r.now
	}
	removed := 0
	for key, id := range r.pending {
		ticket, ok := r.tickets[id]
		if !ok {
			delete(r.pending, key)
			continue
		}
		if ticket.State != TicketPending || !now.After(ticket.ExpiresAt) {
			continue
		}
		delete(r.pending, key)
		delete(r.tickets, id)
		removed++
	}
	return removed
}

const (
	nicknameSnapshotMagic   = "nickname-claim-registry"
	nicknameSnapshotVersion = 1
)

type nicknameSnapshot struct {
	Magic      string                   `json:"magic"`
	Version    int                      `json:"version"`
	Checksum   string                   `json:"checksum"`
	Config     RegistryConfig           `json:"config"`
	NextID     uint64                   `json:"next_id"`
	Tickets    []Ticket                 `json:"tickets"`
	Claims     []Claim                  `json:"claims"`
	Roles      map[string]string        `json:"roles"`
	Forbidden  []string                 `json:"forbidden"`
	Homoglyphs map[string]string        `json:"homoglyphs"`
	Budgets    map[string]accountBudget `json:"budgets"`
}

func (r *NicknameClaimRegistry) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	payload := nicknameSnapshot{
		Magic:      nicknameSnapshotMagic,
		Version:    nicknameSnapshotVersion,
		Config:     r.cfg,
		NextID:     r.nextID,
		Roles:      cloneStringMap(r.roles),
		Forbidden:  append([]string(nil), r.forbiddenWords...),
		Homoglyphs: cloneStringMap(r.homoglyphs),
		Budgets:    make(map[string]accountBudget, len(r.budgets)),
	}
	for account, budget := range r.budgets {
		payload.Budgets[account] = budget
	}

	ticketIDs := make([]string, 0, len(r.tickets))
	for id := range r.tickets {
		ticketIDs = append(ticketIDs, id)
	}
	sort.Strings(ticketIDs)
	payload.Tickets = make([]Ticket, 0, len(ticketIDs))
	for _, id := range ticketIDs {
		payload.Tickets = append(payload.Tickets, r.tickets[id])
	}

	claimKeys := make([]string, 0, len(r.claims))
	for key := range r.claims {
		claimKeys = append(claimKeys, key)
	}
	sort.Strings(claimKeys)
	payload.Claims = make([]Claim, 0, len(claimKeys))
	for _, key := range claimKeys {
		payload.Claims = append(payload.Claims, r.claims[key])
	}
	sort.Strings(payload.Forbidden)

	data, err := marshalNicknameSnapshot(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	payload.Checksum = hex.EncodeToString(sum[:])
	return json.Marshal(payload)
}

func marshalNicknameSnapshot(payload nicknameSnapshot) ([]byte, error) {
	payload.Checksum = ""
	return json.Marshal(payload)
}

func (r *NicknameClaimRegistry) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload nicknameSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Magic != nicknameSnapshotMagic || payload.Version != nicknameSnapshotVersion || payload.Checksum == "" {
		return ErrBadSnapshot
	}
	canonical, err := marshalNicknameSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(canonical)
	if payload.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}
	if payload.NextID == 0 {
		return ErrBadSnapshot
	}

	homoglyphs := cloneStringMap(payload.Homoglyphs)
	if homoglyphs == nil {
		homoglyphs = make(map[string]string)
	}
	for from := range homoglyphs {
		if len([]rune(from)) != 1 {
			return ErrBadSnapshot
		}
	}

	forbiddenWords := append([]string(nil), payload.Forbidden...)
	forbidden := make(map[string]struct{}, len(forbiddenWords))
	for _, word := range forbiddenWords {
		key, err := normalizeNickname(word, homoglyphs)
		if err != nil {
			return ErrBadSnapshot
		}
		forbidden[key] = struct{}{}
	}

	roles := cloneStringMap(payload.Roles)
	if roles == nil {
		roles = make(map[string]string)
	}
	for role, account := range roles {
		if strings.TrimSpace(role) == "" || strings.TrimSpace(account) == "" {
			return ErrBadSnapshot
		}
	}

	claims := make(map[string]Claim, len(payload.Claims))
	claimTickets := make(map[string]string, len(payload.Claims))
	for _, claim := range payload.Claims {
		if strings.TrimSpace(claim.AccountID) == "" || claim.Key == "" || claim.Raw == "" {
			return ErrBadSnapshot
		}
		if _, exists := claims[claim.Key]; exists {
			return ErrBadSnapshot
		}
		claims[claim.Key] = claim
	}

	tickets := make(map[string]Ticket, len(payload.Tickets))
	pending := make(map[string]string)
	for _, ticket := range payload.Tickets {
		if ticket.ID == "" || strings.TrimSpace(ticket.AccountID) == "" || ticket.Key == "" || ticket.Raw == "" {
			return ErrBadSnapshot
		}
		if _, exists := tickets[ticket.ID]; exists {
			return ErrBadSnapshot
		}
		switch ticket.State {
		case TicketPending:
			if ticket.ExpiresAt.IsZero() {
				return ErrBadSnapshot
			}
			if _, exists := pending[ticket.Key]; exists {
				return ErrBadSnapshot
			}
			if _, exists := claims[ticket.Key]; exists {
				return ErrBadSnapshot
			}
			pending[ticket.Key] = ticket.ID
		case TicketCommitted:
			claim, exists := claims[ticket.Key]
			if !exists || claim.AccountID != ticket.AccountID || claim.RoleID != ticket.RoleID || claim.Raw != ticket.Raw {
				return ErrBadSnapshot
			}
			if _, exists := claimTickets[ticket.Key]; exists {
				return ErrBadSnapshot
			}
			claimTickets[ticket.Key] = ticket.ID
		case TicketReleased:
		default:
			return ErrBadSnapshot
		}
		tickets[ticket.ID] = ticket
	}
	if len(claimTickets) != len(claims) {
		return ErrBadSnapshot
	}
	for key := range claims {
		if _, ok := claimTickets[key]; !ok {
			return ErrBadSnapshot
		}
	}

	budgets := make(map[string]accountBudget, len(payload.Budgets))
	for account, budget := range payload.Budgets {
		if strings.TrimSpace(account) == "" || budget.Used < 0 {
			return ErrBadSnapshot
		}
		if payload.Config.MaxRenames > 0 && budget.Used > payload.Config.MaxRenames {
			return ErrBadSnapshot
		}
		budgets[account] = budget
	}
	if payload.Config.MaxClaims > 0 && len(pending)+len(claims) > payload.Config.MaxClaims {
		return ErrBadSnapshot
	}

	accountCurrent := make(map[string]string)
	roleCurrent := make(map[string]string)
	orderedTickets := append([]Ticket(nil), payload.Tickets...)
	sort.Slice(orderedTickets, func(i, j int) bool { return orderedTickets[i].ID < orderedTickets[j].ID })
	for _, ticket := range orderedTickets {
		if ticket.State != TicketCommitted {
			continue
		}
		if ticket.RoleID == "" {
			accountCurrent[ticket.AccountID] = ticket.Key
		} else {
			roleCurrent[roleSlot(ticket.AccountID, ticket.RoleID)] = ticket.Key
		}
	}

	r.mu.Lock()
	r.cfg = payload.Config
	r.nextID = payload.NextID
	r.tickets = tickets
	r.pending = pending
	r.claims = claims
	r.claimTickets = claimTickets
	r.accountCurrent = accountCurrent
	r.roleCurrent = roleCurrent
	r.roles = roles
	r.forbiddenWords = forbiddenWords
	r.forbidden = forbidden
	r.homoglyphs = homoglyphs
	r.budgets = budgets
	r.ensureInitLocked()
	r.mu.Unlock()
	return nil
}

func (r *NicknameClaimRegistry) allocateTicketIDLocked() string {
	for {
		id := fmt.Sprintf("ticket-%016d", r.nextID)
		r.nextID++
		if _, exists := r.tickets[id]; !exists {
			return id
		}
	}
}

func (r *NicknameClaimRegistry) makeTicketRoomLocked() {
	if r.cfg.MaxClaims <= 0 || len(r.tickets) < r.cfg.MaxClaims {
		return
	}

	released := make([]string, 0, len(r.tickets))
	for id, ticket := range r.tickets {
		if ticket.State == TicketReleased {
			released = append(released, id)
		}
	}
	if len(released) == 0 {
		return
	}
	sort.Strings(released)
	remove := len(r.tickets) - r.cfg.MaxClaims + 1
	if remove > len(released) {
		remove = len(released)
	}
	for _, id := range released[:remove] {
		delete(r.tickets, id)
	}
}

func (r *NicknameClaimRegistry) atClaimLimitLocked() bool {
	if r.cfg.MaxClaims <= 0 {
		return false
	}
	return len(r.pending)+len(r.claims) >= r.cfg.MaxClaims
}

func (r *NicknameClaimRegistry) recordClaimLocked(ticket Ticket, since time.Time) {
	claim := Claim{
		Key:       ticket.Key,
		AccountID: ticket.AccountID,
		RoleID:    ticket.RoleID,
		Raw:       ticket.Raw,
		Since:     since,
	}
	r.claims[claim.Key] = claim
	r.claimTickets[claim.Key] = ticket.ID
	if ticket.RoleID == "" {
		r.accountCurrent[ticket.AccountID] = ticket.Key
	} else {
		r.roleCurrent[roleSlot(ticket.AccountID, ticket.RoleID)] = ticket.Key
	}
}

func (r *NicknameClaimRegistry) currentClaimLocked(accountID, roleID string, roleSpecific bool) (Claim, bool) {
	if roleSpecific {
		slot := roleSlot(accountID, roleID)
		if key, ok := r.roleCurrent[slot]; ok {
			if claim, found := r.claims[key]; found && claim.AccountID == accountID && claim.RoleID == roleID {
				return claim, true
			}
		}
		return r.latestClaimLocked(accountID, roleID, true)
	}

	if key, ok := r.accountCurrent[accountID]; ok {
		if claim, found := r.claims[key]; found && claim.AccountID == accountID {
			return claim, true
		}
	}
	return r.latestClaimLocked(accountID, "", false)
}

func (r *NicknameClaimRegistry) latestClaimLocked(accountID, roleID string, roleSpecific bool) (Claim, bool) {
	var best Claim
	var bestID string
	found := false
	for key, claim := range r.claims {
		if claim.AccountID != accountID {
			continue
		}
		if roleSpecific && claim.RoleID != roleID {
			continue
		}
		id := r.claimTickets[key]
		if !found || id > bestID {
			best = claim
			bestID = id
			found = true
		}
	}
	return best, found
}

func roleSlot(accountID, roleID string) string {
	return accountID + "\x00" + roleID
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func normalizeNickname(raw string, homoglyphs map[string]string) (string, error) {
	replaced := make([]rune, 0, len(raw))
	for _, char := range raw {
		char = foldFullWidth(char)
		if isZeroWidth(char) {
			continue
		}
		if replacement, ok := homoglyphs[string(char)]; ok {
			replaced = append(replaced, []rune(replacement)...)
			continue
		}
		replaced = append(replaced, char)
	}

	folded := strings.Map(foldCaseRune, string(replaced))
	var builder strings.Builder
	builder.Grow(len(folded))
	pendingSpace := false
	for _, char := range folded {
		if unicode.IsSpace(char) {
			if builder.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			builder.WriteByte(' ')
			pendingSpace = false
		}
		builder.WriteRune(char)
	}

	key := builder.String()
	if !hasNicknameContent(key) {
		return "", ErrInvalidNickname
	}
	return key, nil
}

func foldFullWidth(char rune) rune {
	if char == '\u3000' {
		return ' '
	}
	if char >= '\uff01' && char <= '\uff5e' {
		return char - 0xfee0
	}
	return char
}

func isZeroWidth(char rune) bool {
	switch char {
	case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u180e':
		return true
	}
	return unicode.Is(unicode.Cf, char)
}

func foldCaseRune(char rune) rune {
	minimum := char
	next := unicode.SimpleFold(char)
	for steps := 0; steps < 8; steps++ {
		if next == char {
			break
		}
		if next < minimum {
			minimum = next
		}
		next = unicode.SimpleFold(next)
	}
	return unicode.ToLower(minimum)
}

func hasNicknameContent(key string) bool {
	if key == "" {
		return false
	}
	for _, char := range key {
		if !unicode.IsSpace(char) && !unicode.IsPunct(char) && !unicode.IsControl(char) {
			return true
		}
	}
	return false
}
