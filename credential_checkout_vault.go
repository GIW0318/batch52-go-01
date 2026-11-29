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
	ErrInvalidTenant       = errors.New("invalid tenant")
	ErrInvalidAccount      = errors.New("invalid account")
	ErrInvalidHolder       = errors.New("invalid holder")
	ErrInvalidTTL          = errors.New("invalid lease ttl")
	ErrInvalidGeneration   = errors.New("invalid credential generation")
	ErrAccountNotFound     = errors.New("credential account not found")
	ErrAccountExists       = errors.New("credential account already registered")
	ErrWeakCredential      = errors.New("credential below minimum strength")
	ErrDuplicateGeneration = errors.New("credential generation already used")
	ErrBusy                = errors.New("account is already checked out")
	ErrQueueFull           = errors.New("waiting queue is full")
	ErrQueueEmpty          = errors.New("waiting queue is empty")
	ErrNotNext             = errors.New("holder is not next in line")
	ErrLeaseNotFound       = errors.New("lease not found")
	ErrLeaseClosed         = errors.New("lease already closed")
	ErrLeaseExpired        = errors.New("lease expired")
	ErrAccountFrozen       = errors.New("credential is frozen until rotation")
	ErrReasonRequired      = errors.New("reason required")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Defaults applied when the vault configuration leaves a field unset.
const (
	DefaultMinStrength = 2
	DefaultMaxLeaseTTL = 2 * time.Hour
	DefaultMaxQueue    = 8
)

// VaultConfig carries the hard limits of the vault.
type VaultConfig struct {
	MinStrength int
	MaxLeaseTTL time.Duration
	MaxQueue    int
}

// Credential is one generation of a shared account secret.
type Credential struct {
	Secret     string
	Generation int
	Strength   int
}

// Lease is one exclusive checkout of a shared credential.
type Lease struct {
	ID           string
	Tenant       string
	Account      string
	Holder       string
	Generation   int
	CheckedOutAt time.Time
	ExpiresAt    time.Time
	Closed       bool
}

// Waiter is one entry of the bounded waiting queue.
type Waiter struct {
	Holder     string
	Position   int
	EnqueuedAt time.Time
}

// State is the current checkout state of one account.
type State struct {
	Tenant     string
	Account    string
	Generation int
	Available  bool
	Frozen     bool
	LeasedTo   string
	QueueDepth int
}

type accountRecord struct {
	tenant       string
	account      string
	credential   Credential
	generations  map[int]struct{}
	frozen       bool
	freezeReason string
	queue        []Waiter
	leaseID      string
}

// CredentialCheckoutVault manages shared credential checkouts.
type CredentialCheckoutVault struct {
	mu          sync.RWMutex
	cfg         VaultConfig
	now         time.Time
	clockSet    bool
	accounts    map[string]*accountRecord
	leases      map[string]Lease
	nextLeaseID uint64
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version     int               `json:"version"`
	Now         time.Time         `json:"now"`
	NextLeaseID uint64            `json:"next_lease_id"`
	Accounts    []snapshotAccount `json:"accounts"`
	Leases      []Lease           `json:"leases"`
}

type snapshotAccount struct {
	Tenant       string `json:"tenant"`
	Account      string `json:"account"`
	Credential   Credential
	Generations  []int    `json:"generations"`
	Frozen       bool     `json:"frozen"`
	FreezeReason string   `json:"freeze_reason,omitempty"`
	Queue        []Waiter `json:"queue"`
	LeaseID      string   `json:"lease_id,omitempty"`
}

// NewCredentialCheckoutVault builds an empty vault with the given limits.
func NewCredentialCheckoutVault(cfg VaultConfig) *CredentialCheckoutVault {
	if cfg.MinStrength <= 0 {
		cfg.MinStrength = DefaultMinStrength
	}
	if cfg.MaxLeaseTTL <= 0 {
		cfg.MaxLeaseTTL = DefaultMaxLeaseTTL
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = DefaultMaxQueue
	}
	return &CredentialCheckoutVault{
		cfg:         cfg,
		now:         time.Now(),
		accounts:    make(map[string]*accountRecord),
		leases:      make(map[string]Lease),
		nextLeaseID: 0,
	}
}

// SetNow injects the clock used by the vault.
func (v *CredentialCheckoutVault) SetNow(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = now
	v.clockSet = true
}

// Register stores the initial credential generation of an account.
func (v *CredentialCheckoutVault) Register(tenant, account string, cred Credential) error {
	tenant = strings.TrimSpace(tenant)
	account = strings.TrimSpace(account)
	if tenant == "" {
		return ErrInvalidTenant
	}
	if account == "" {
		return ErrInvalidAccount
	}
	if cred.Strength < v.cfg.MinStrength {
		return ErrWeakCredential
	}
	if cred.Generation < 1 {
		return ErrInvalidGeneration
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	key := accountKey(tenant, account)
	if _, exists := v.accounts[key]; exists {
		return ErrAccountExists
	}
	v.accounts[key] = &accountRecord{
		tenant:      tenant,
		account:     account,
		credential:  cred,
		generations: map[int]struct{}{cred.Generation: {}},
	}
	return nil
}

// Checkout leases the credential to one holder.
func (v *CredentialCheckoutVault) Checkout(tenant, account, holder string, ttl time.Duration) (Lease, error) {
	tenant = strings.TrimSpace(tenant)
	account = strings.TrimSpace(account)
	holder = strings.TrimSpace(holder)
	if tenant == "" {
		return Lease{}, ErrInvalidTenant
	}
	if account == "" {
		return Lease{}, ErrInvalidAccount
	}
	if holder == "" {
		return Lease{}, ErrInvalidHolder
	}
	if ttl <= 0 {
		return Lease{}, ErrInvalidTTL
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	rec, ok := v.accounts[accountKey(tenant, account)]
	if !ok {
		return Lease{}, ErrAccountNotFound
	}
	v.freezeIfExpired(rec)

	if rec.frozen {
		if queueIndex(rec.queue, holder) >= 0 {
			return Lease{}, ErrAccountFrozen
		}
		if len(rec.queue) >= v.cfg.MaxQueue {
			return Lease{}, ErrQueueFull
		}
		v.enqueue(rec, holder)
		return Lease{}, ErrAccountFrozen
	}

	if lease, open := v.openLease(rec); open {
		if lease.Holder == holder {
			return lease, nil
		}
		return Lease{}, v.enqueueForBusy(rec, holder)
	}
	if len(rec.queue) > 0 {
		return Lease{}, v.enqueueForBusy(rec, holder)
	}

	return v.startLease(rec, holder, ttl), nil
}

// Renew extends an open lease within the configured maximum.
func (v *CredentialCheckoutVault) Renew(leaseID string, extend time.Duration) (Lease, error) {
	if extend <= 0 {
		return Lease{}, ErrInvalidTTL
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	lease, ok := v.leases[leaseID]
	if !ok {
		return Lease{}, ErrLeaseNotFound
	}
	if lease.Closed {
		return Lease{}, ErrLeaseClosed
	}
	if !v.now.Before(lease.ExpiresAt) {
		return Lease{}, ErrLeaseExpired
	}

	maxExpiry := lease.CheckedOutAt.Add(v.cfg.MaxLeaseTTL)
	if !lease.ExpiresAt.Before(maxExpiry) {
		return lease, nil
	}
	candidate := v.now.Add(extend)
	if candidate.After(maxExpiry) {
		lease.ExpiresAt = maxExpiry
	} else if candidate.After(lease.ExpiresAt) {
		lease.ExpiresAt = candidate
	}
	v.leases[lease.ID] = lease
	return lease, nil
}

// Checkin closes a lease and installs the rotated credential.
func (v *CredentialCheckoutVault) Checkin(leaseID string, rotated Credential) (State, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	lease, ok := v.leases[leaseID]
	if !ok {
		return State{}, ErrLeaseNotFound
	}
	if lease.Closed {
		return State{}, ErrLeaseClosed
	}

	rec, ok := v.accounts[accountKey(lease.Tenant, lease.Account)]
	if !ok {
		return State{}, ErrAccountNotFound
	}
	if err := v.validateRotation(rec, rotated); err != nil {
		return State{}, err
	}

	v.installCredential(rec, rotated)
	v.closeLease(rec, leaseID)
	return stateFor(rec, v.leaseForState(rec)), nil
}

// ForceReclaim closes an overdue lease and freezes the credential.
func (v *CredentialCheckoutVault) ForceReclaim(leaseID, reason string) (State, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return State{}, ErrReasonRequired
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	lease, ok := v.leases[leaseID]
	if !ok {
		return State{}, ErrLeaseNotFound
	}
	if lease.Closed {
		return State{}, ErrLeaseClosed
	}

	rec, ok := v.accounts[accountKey(lease.Tenant, lease.Account)]
	if !ok {
		return State{}, ErrAccountNotFound
	}
	v.closeLease(rec, leaseID)
	rec.frozen = true
	rec.freezeReason = reason
	return stateFor(rec, Lease{}), nil
}

// Rotate installs a fresh credential out of band and unfreezes the account.
func (v *CredentialCheckoutVault) Rotate(tenant, account string, cred Credential) (State, error) {
	tenant = strings.TrimSpace(tenant)
	account = strings.TrimSpace(account)
	if tenant == "" {
		return State{}, ErrInvalidTenant
	}
	if account == "" {
		return State{}, ErrInvalidAccount
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	rec, ok := v.accounts[accountKey(tenant, account)]
	if !ok {
		return State{}, ErrAccountNotFound
	}
	if err := v.validateRotation(rec, cred); err != nil {
		return State{}, err
	}
	if _, open := v.openLease(rec); open {
		return State{}, ErrBusy
	}

	v.installCredential(rec, cred)
	rec.frozen = false
	rec.freezeReason = ""
	return stateFor(rec, Lease{}), nil
}

// Queue lists the waiters of an account by position.
func (v *CredentialCheckoutVault) Queue(tenant, account string) ([]Waiter, error) {
	tenant = strings.TrimSpace(tenant)
	account = strings.TrimSpace(account)
	if tenant == "" {
		return nil, ErrInvalidTenant
	}
	if account == "" {
		return nil, ErrInvalidAccount
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	rec, ok := v.accounts[accountKey(tenant, account)]
	if !ok {
		return nil, ErrAccountNotFound
	}
	queue := make([]Waiter, len(rec.queue))
	copy(queue, rec.queue)
	return queue, nil
}

// RequestNext leases the credential to the head of the queue.
func (v *CredentialCheckoutVault) RequestNext(tenant, account, holder string) (Lease, error) {
	tenant = strings.TrimSpace(tenant)
	account = strings.TrimSpace(account)
	holder = strings.TrimSpace(holder)
	if tenant == "" {
		return Lease{}, ErrInvalidTenant
	}
	if account == "" {
		return Lease{}, ErrInvalidAccount
	}
	if holder == "" {
		return Lease{}, ErrInvalidHolder
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	rec, ok := v.accounts[accountKey(tenant, account)]
	if !ok {
		return Lease{}, ErrAccountNotFound
	}
	if len(rec.queue) == 0 {
		return Lease{}, ErrQueueEmpty
	}
	if rec.queue[0].Holder != holder {
		return Lease{}, ErrNotNext
	}
	if v.freezeIfExpired(rec) || rec.frozen {
		return Lease{}, ErrAccountFrozen
	}
	if _, open := v.openLease(rec); open {
		return Lease{}, ErrBusy
	}

	rec.queue = rec.queue[1:]
	v.refreshQueue(rec)
	return v.startLease(rec, holder, v.cfg.MaxLeaseTTL), nil
}

// Status reports the checkout state of one account.
func (v *CredentialCheckoutVault) Status(account string) (State, error) {
	account = strings.TrimSpace(account)
	if account == "" {
		return State{}, ErrInvalidAccount
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	var rec *accountRecord
	keys := make([]string, 0, len(v.accounts))
	for key := range v.accounts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		candidate := v.accounts[key]
		if candidate.account == account {
			rec = candidate
			break
		}
	}
	if rec == nil {
		return State{}, ErrAccountNotFound
	}
	lease, _ := v.openLease(rec)
	return stateFor(rec, lease), nil
}

// Sweep reclaims overdue leases and reports the count.
func (v *CredentialCheckoutVault) Sweep(now time.Time) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	reclaimed := 0
	for _, rec := range v.accounts {
		lease, open := v.openLease(rec)
		if !open || lease.ExpiresAt.After(now) {
			continue
		}
		v.closeLease(rec, lease.ID)
		rec.frozen = true
		rec.freezeReason = "lease expired"
		reclaimed++
	}
	return reclaimed
}

// Snapshot serialises accounts, leases and waiting queues.
func (v *CredentialCheckoutVault) Snapshot() ([]byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Now:         v.now,
		NextLeaseID: v.nextLeaseID,
		Accounts:    make([]snapshotAccount, 0, len(v.accounts)),
		Leases:      make([]Lease, 0, len(v.leases)),
	}
	for _, rec := range v.accounts {
		generations := make([]int, 0, len(rec.generations))
		for generation := range rec.generations {
			generations = append(generations, generation)
		}
		sort.Ints(generations)
		queue := make([]Waiter, len(rec.queue))
		copy(queue, rec.queue)
		payload.Accounts = append(payload.Accounts, snapshotAccount{
			Tenant:       rec.tenant,
			Account:      rec.account,
			Credential:   rec.credential,
			Generations:  generations,
			Frozen:       rec.frozen,
			FreezeReason: rec.freezeReason,
			Queue:        queue,
			LeaseID:      rec.leaseID,
		})
	}
	for _, lease := range v.leases {
		payload.Leases = append(payload.Leases, lease)
	}
	sort.Slice(payload.Accounts, func(i, j int) bool {
		if payload.Accounts[i].Tenant != payload.Accounts[j].Tenant {
			return payload.Accounts[i].Tenant < payload.Accounts[j].Tenant
		}
		return payload.Accounts[i].Account < payload.Accounts[j].Account
	})
	sort.Slice(payload.Leases, func(i, j int) bool {
		return payload.Leases[i].ID < payload.Leases[j].ID
	})
	return json.Marshal(payload)
}

// Restore replaces the vault from a snapshot payload.
func (v *CredentialCheckoutVault) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	accounts := make(map[string]*accountRecord, len(payload.Accounts))
	for _, stored := range payload.Accounts {
		tenant := strings.TrimSpace(stored.Tenant)
		account := strings.TrimSpace(stored.Account)
		if tenant == "" || account == "" || tenant != stored.Tenant || account != stored.Account {
			return ErrBadSnapshot
		}
		key := accountKey(tenant, account)
		if _, exists := accounts[key]; exists {
			return ErrBadSnapshot
		}
		if stored.Credential.Generation < 1 || stored.Credential.Strength < v.cfg.MinStrength {
			return ErrBadSnapshot
		}
		if len(stored.Generations) == 0 || len(stored.Queue) > v.cfg.MaxQueue {
			return ErrBadSnapshot
		}

		generations := make(map[int]struct{}, len(stored.Generations))
		maxGeneration := 0
		for _, generation := range stored.Generations {
			if generation < 1 {
				return ErrBadSnapshot
			}
			if _, duplicate := generations[generation]; duplicate {
				return ErrBadSnapshot
			}
			generations[generation] = struct{}{}
			if generation > maxGeneration {
				maxGeneration = generation
			}
		}
		if maxGeneration != stored.Credential.Generation {
			return ErrBadSnapshot
		}
		if _, used := generations[stored.Credential.Generation]; !used {
			return ErrBadSnapshot
		}

		queue := make([]Waiter, len(stored.Queue))
		seenHolders := make(map[string]struct{}, len(stored.Queue))
		for i, waiter := range stored.Queue {
			holder := strings.TrimSpace(waiter.Holder)
			if holder == "" || holder != waiter.Holder {
				return ErrBadSnapshot
			}
			if _, duplicate := seenHolders[holder]; duplicate {
				return ErrBadSnapshot
			}
			seenHolders[holder] = struct{}{}
			queue[i] = Waiter{Holder: holder, Position: i + 1, EnqueuedAt: waiter.EnqueuedAt}
		}
		if stored.Frozen && stored.LeaseID != "" {
			return ErrBadSnapshot
		}
		accounts[key] = &accountRecord{
			tenant:       tenant,
			account:      account,
			credential:   stored.Credential,
			generations:  generations,
			frozen:       stored.Frozen,
			freezeReason: stored.FreezeReason,
			queue:        queue,
			leaseID:      stored.LeaseID,
		}
	}

	leases := make(map[string]Lease, len(payload.Leases))
	openByAccount := make(map[string]string)
	for _, lease := range payload.Leases {
		if lease.ID == "" || lease.Holder == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := leases[lease.ID]; duplicate {
			return ErrBadSnapshot
		}
		key := accountKey(lease.Tenant, lease.Account)
		rec, ok := accounts[key]
		if !ok {
			return ErrBadSnapshot
		}
		if _, used := rec.generations[lease.Generation]; !used {
			return ErrBadSnapshot
		}
		if !lease.ExpiresAt.After(lease.CheckedOutAt) {
			return ErrBadSnapshot
		}
		if lease.ExpiresAt.Sub(lease.CheckedOutAt) > v.cfg.MaxLeaseTTL {
			return ErrBadSnapshot
		}
		leases[lease.ID] = lease
		if lease.Closed {
			continue
		}
		if _, exists := openByAccount[key]; exists {
			return ErrBadSnapshot
		}
		openByAccount[key] = lease.ID
	}
	for key, rec := range accounts {
		if rec.leaseID == "" {
			if openByAccount[key] != "" {
				return ErrBadSnapshot
			}
			continue
		}
		lease, ok := leases[rec.leaseID]
		if !ok || lease.Closed || openByAccount[key] != rec.leaseID {
			return ErrBadSnapshot
		}
		if lease.Tenant != rec.tenant || lease.Account != rec.account {
			return ErrBadSnapshot
		}
		if lease.Generation != rec.credential.Generation {
			return ErrBadSnapshot
		}
		if queueIndex(rec.queue, lease.Holder) >= 0 {
			return ErrBadSnapshot
		}
	}
	for key := range openByAccount {
		if accounts[key] == nil || accounts[key].leaseID == "" {
			return ErrBadSnapshot
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.accounts = accounts
	v.leases = leases
	v.nextLeaseID = payload.NextLeaseID
	if !v.clockSet && !payload.Now.IsZero() {
		v.now = payload.Now
	} else if v.now.IsZero() {
		v.now = time.Now()
	}
	return nil
}

func accountKey(tenant, account string) string {
	return tenant + "\x00" + account
}

func (v *CredentialCheckoutVault) enqueue(rec *accountRecord, holder string) {
	rec.queue = append(rec.queue, Waiter{
		Holder:     holder,
		Position:   len(rec.queue) + 1,
		EnqueuedAt: v.now,
	})
}

func (v *CredentialCheckoutVault) enqueueForBusy(rec *accountRecord, holder string) error {
	if queueIndex(rec.queue, holder) >= 0 {
		return ErrBusy
	}
	if len(rec.queue) >= v.cfg.MaxQueue {
		return ErrQueueFull
	}
	v.enqueue(rec, holder)
	return ErrBusy
}

func (v *CredentialCheckoutVault) refreshQueue(rec *accountRecord) {
	for i := range rec.queue {
		rec.queue[i].Position = i + 1
	}
}

func queueIndex(queue []Waiter, holder string) int {
	for i := range queue {
		if queue[i].Holder == holder {
			return i
		}
	}
	return -1
}

func (v *CredentialCheckoutVault) openLease(rec *accountRecord) (Lease, bool) {
	if rec.leaseID == "" {
		return Lease{}, false
	}
	lease, ok := v.leases[rec.leaseID]
	if !ok || lease.Closed {
		return Lease{}, false
	}
	return lease, true
}

func (v *CredentialCheckoutVault) leaseForState(rec *accountRecord) Lease {
	lease, _ := v.openLease(rec)
	return lease
}

func (v *CredentialCheckoutVault) freezeIfExpired(rec *accountRecord) bool {
	if rec.frozen {
		return true
	}
	lease, open := v.openLease(rec)
	if !open || v.now.Before(lease.ExpiresAt) {
		return false
	}
	v.closeLease(rec, lease.ID)
	rec.frozen = true
	rec.freezeReason = "lease expired"
	return true
}

func (v *CredentialCheckoutVault) startLease(rec *accountRecord, holder string, ttl time.Duration) Lease {
	if ttl > v.cfg.MaxLeaseTTL {
		ttl = v.cfg.MaxLeaseTTL
	}
	for {
		v.nextLeaseID++
		id := fmt.Sprintf("lease-%d", v.nextLeaseID)
		if _, exists := v.leases[id]; exists {
			continue
		}
		lease := Lease{
			ID:           id,
			Tenant:       rec.tenant,
			Account:      rec.account,
			Holder:       holder,
			Generation:   rec.credential.Generation,
			CheckedOutAt: v.now,
			ExpiresAt:    v.now.Add(ttl),
		}
		v.leases[id] = lease
		rec.leaseID = id
		return lease
	}
}

func (v *CredentialCheckoutVault) closeLease(rec *accountRecord, leaseID string) {
	lease, ok := v.leases[leaseID]
	if ok {
		lease.Closed = true
		v.leases[leaseID] = lease
	}
	if rec.leaseID == leaseID {
		rec.leaseID = ""
	}
}

func (v *CredentialCheckoutVault) validateRotation(rec *accountRecord, cred Credential) error {
	if cred.Strength < v.cfg.MinStrength {
		return ErrWeakCredential
	}
	if cred.Generation < 1 {
		return ErrInvalidGeneration
	}
	if _, used := rec.generations[cred.Generation]; used || cred.Generation <= rec.credential.Generation {
		return ErrDuplicateGeneration
	}
	return nil
}

func (v *CredentialCheckoutVault) installCredential(rec *accountRecord, cred Credential) {
	rec.credential = cred
	rec.generations[cred.Generation] = struct{}{}
}

func stateFor(rec *accountRecord, lease Lease) State {
	return State{
		Tenant:     rec.tenant,
		Account:    rec.account,
		Generation: rec.credential.Generation,
		Available:  !rec.frozen && rec.leaseID == "",
		Frozen:     rec.frozen,
		LeasedTo:   lease.Holder,
		QueueDepth: len(rec.queue),
	}
}
