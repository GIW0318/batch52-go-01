package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPolicy         = errors.New("invalid tenant policy")
	ErrDuplicatePolicy       = errors.New("tenant policy already set")
	ErrUnknownTenant         = errors.New("tenant has no policy")
	ErrUnauthorizedRequester = errors.New("requester is not allowed for this tenant")
	ErrEventDenied           = errors.New("event type is not permitted")
	ErrKernelDenied          = errors.New("kernel sampling is not permitted")
	ErrSampleHzTooHigh       = errors.New("sample rate above policy ceiling")
	ErrSampleBudget          = errors.New("aggregate sample budget exceeded")
	ErrInvalidSampleHz       = errors.New("sample rate is negative")
	ErrCounterQuota          = errors.New("tenant counter quota exceeded")
	ErrCounterNotFound       = errors.New("counter not found")
	ErrNoSuchTarget          = errors.New("target process is not tracked")
	ErrTenantLeaked          = errors.New("tenant has leaked counters")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// Event types the authorizer knows about.
const (
	EventCPUCycles = "cpu-cycles"
	EventCacheMiss = "cache-misses"
	EventSyscall   = "syscall-trace"
)

// TenantPolicy is the per-tenant budget and allow list.
type TenantPolicy struct {
	Tenant            string
	AllowedEvents     []string
	AllowedRequesters []string
	AllowKernel       bool
	MaxCounters       int
	MaxSampleHz       int
	MaxAggregateHz    int
}

// Target is one observable process identity.
type Target struct {
	PID int
	UID int
}

// OpenRequest is one counter allocation request.
type OpenRequest struct {
	Tenant    string
	Requester string
	PID       int
	EventType string
	Kernel    bool
	SampleHz  int
}

// TenantMeter reports the current tenant ledger.
type TenantMeter struct {
	Tenant     string
	Counters   int
	ActiveHz   int
	Opened     int
	Closed     int
	SampleLoss int
	Leaked     int
	Rejections map[string]int
}

// AuthorizerConfig carries the settlement window and the global ceiling.
type AuthorizerConfig struct {
	SettlementWindow     time.Duration
	MaxCountersPerTenant int
}

// AuthorizerStats exposes the authorizer ledger.
type AuthorizerStats struct {
	Tenants  int
	Targets  int
	Counters int
	Leaked   int
}

type tenantState struct {
	ID          uint64
	Policy      TenantPolicy
	Deleted     bool
	DeletedAt   time.Time
	Counters    map[int]struct{}
	ActiveHz    int
	Opened      int
	Closed      int
	SampleLoss  int
	Leaked      int
	LeakBlocked bool
	Rejections  map[string]int
}

type counterState struct {
	ID             int
	TenantID       uint64
	TargetID       uint64
	Requester      string
	PID            int
	TargetUID      int
	TargetIdentity uint64
	EventType      string
	Kernel         bool
	Hz             int
}

type targetState struct {
	ID       uint64
	PID      int
	UID      int
	Identity uint64
	Exited   bool
	ExitedAt time.Time
	Counters map[int]struct{}
}

// PerfEventAuthorizer authorizes counter opens and tracks tenant budgets.
type PerfEventAuthorizer struct {
	mu sync.Mutex

	cfg AuthorizerConfig
	now time.Time

	nextCounterID int
	nextTenantID  uint64
	nextTargetID  uint64

	tenants      map[string]uint64
	archived     map[string][]uint64
	tenantStates map[uint64]*tenantState

	counters map[int]*counterState

	targets      map[int]*targetState
	targetStates map[uint64]*targetState
	exited       []*targetState
}

func NewPerfEventAuthorizer(cfg AuthorizerConfig) *PerfEventAuthorizer {
	if cfg.SettlementWindow < 0 {
		cfg.SettlementWindow = 0
	}
	if cfg.MaxCountersPerTenant < 0 {
		cfg.MaxCountersPerTenant = 0
	}
	return &PerfEventAuthorizer{
		cfg:          cfg,
		now:          time.Now(),
		tenants:      make(map[string]uint64),
		archived:     make(map[string][]uint64),
		tenantStates: make(map[uint64]*tenantState),
		counters:     make(map[int]*counterState),
		targets:      make(map[int]*targetState),
		targetStates: make(map[uint64]*targetState),
	}
}

func (a *PerfEventAuthorizer) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

func (a *PerfEventAuthorizer) SetPolicy(p TenantPolicy) error {
	if !validPolicy(p) {
		return ErrInvalidPolicy
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.tenants[p.Tenant]; exists {
		return ErrDuplicatePolicy
	}

	id := a.newTenantIDLocked()
	a.tenantStates[id] = &tenantState{
		ID:         id,
		Policy:     clonePolicy(p),
		Counters:   make(map[int]struct{}),
		Rejections: make(map[string]int),
	}
	a.tenants[p.Tenant] = id
	return nil
}

func (a *PerfEventAuthorizer) TrackTarget(t Target) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if current, ok := a.targets[t.PID]; ok && !current.Exited {
		if current.UID != t.UID {
			current.UID = t.UID
			current.Identity++
		}
		return nil
	}

	tr := &targetState{
		ID:       a.newTargetIDLocked(),
		PID:      t.PID,
		UID:      t.UID,
		Identity: 1,
		Counters: make(map[int]struct{}),
	}
	a.targets[t.PID] = tr
	a.targetStates[tr.ID] = tr
	return nil
}

func (a *PerfEventAuthorizer) SwitchIdentity(pid, uid int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	tr, ok := a.targets[pid]
	if !ok || tr.Exited {
		return ErrNoSuchTarget
	}
	if tr.UID == uid {
		return nil
	}
	tr.UID = uid
	tr.Identity++
	return nil
}

func (a *PerfEventAuthorizer) Open(req OpenRequest) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.currentTenantLocked(req.Tenant)
	if !ok {
		return 0, ErrUnknownTenant
	}
	if st.LeakBlocked {
		a.recordRejectionLocked(st, ErrTenantLeaked)
		return 0, ErrTenantLeaked
	}
	if !containsString(st.Policy.AllowedRequesters, req.Requester) {
		a.recordRejectionLocked(st, ErrUnauthorizedRequester)
		return 0, ErrUnauthorizedRequester
	}
	if !containsString(st.Policy.AllowedEvents, req.EventType) {
		// Target existence is deliberately checked after all policy checks.
		a.recordRejectionLocked(st, ErrEventDenied)
		return 0, ErrEventDenied
	}
	if req.Kernel && !st.Policy.AllowKernel {
		a.recordRejectionLocked(st, ErrKernelDenied)
		return 0, ErrKernelDenied
	}
	if req.SampleHz < 0 {
		a.recordRejectionLocked(st, ErrInvalidSampleHz)
		return 0, ErrInvalidSampleHz
	}
	if req.SampleHz > st.Policy.MaxSampleHz {
		a.recordRejectionLocked(st, ErrSampleHzTooHigh)
		return 0, ErrSampleHzTooHigh
	}
	if req.SampleHz > st.Policy.MaxAggregateHz-st.ActiveHz {
		a.recordRejectionLocked(st, ErrSampleBudget)
		return 0, ErrSampleBudget
	}
	if len(st.Counters) >= a.counterLimitLocked(st) {
		a.recordRejectionLocked(st, ErrCounterQuota)
		return 0, ErrCounterQuota
	}

	tr, ok := a.targets[req.PID]
	if !ok || tr.Exited {
		a.recordRejectionLocked(st, ErrNoSuchTarget)
		return 0, ErrNoSuchTarget
	}

	id := a.nextCounterID
	if id <= 0 {
		id = 1
	}
	a.nextCounterID = id + 1

	counter := &counterState{
		ID:             id,
		TenantID:       st.ID,
		TargetID:       tr.ID,
		Requester:      req.Requester,
		PID:            req.PID,
		TargetUID:      tr.UID,
		TargetIdentity: tr.Identity,
		EventType:      req.EventType,
		Kernel:         req.Kernel,
		Hz:             req.SampleHz,
	}
	a.counters[id] = counter
	st.Counters[id] = struct{}{}
	st.ActiveHz += req.SampleHz
	st.Opened++
	tr.Counters[id] = struct{}{}

	return id, nil
}

func (a *PerfEventAuthorizer) Close(counterID int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	counter, ok := a.counters[counterID]
	if !ok {
		return ErrCounterNotFound
	}
	a.releaseCounterLocked(counter, true)
	return nil
}

func (a *PerfEventAuthorizer) Adjust(counterID int, hz int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	counter, ok := a.counters[counterID]
	if !ok {
		return ErrCounterNotFound
	}
	st := a.tenantStates[counter.TenantID]
	if st == nil {
		return ErrCounterNotFound
	}

	if hz < 0 {
		a.recordRejectionLocked(st, ErrInvalidSampleHz)
		return ErrInvalidSampleHz
	}
	if hz > st.Policy.MaxSampleHz {
		a.recordRejectionLocked(st, ErrSampleHzTooHigh)
		return ErrSampleHzTooHigh
	}
	// A counter may not claim more than its equal share of the aggregate
	// budget. This prevents one counter from crowding all of its siblings out
	// while still applying the exact aggregate check below.
	if len(st.Counters) > 0 && hz > st.Policy.MaxAggregateHz/len(st.Counters) {
		a.recordRejectionLocked(st, ErrSampleBudget)
		return ErrSampleBudget
	}
	if hz > st.Policy.MaxAggregateHz-(st.ActiveHz-counter.Hz) {
		a.recordRejectionLocked(st, ErrSampleBudget)
		return ErrSampleBudget
	}

	st.ActiveHz = st.ActiveHz - counter.Hz + hz
	counter.Hz = hz
	return nil
}

func (a *PerfEventAuthorizer) ExitTarget(pid int) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	tr, ok := a.targets[pid]
	if !ok || tr.Exited {
		return 0
	}

	tr.Exited = true
	tr.ExitedAt = a.now
	delete(a.targets, pid)
	a.exited = append(a.exited, tr)
	return len(tr.Counters)
}

func (a *PerfEventAuthorizer) Sweep() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.exited) == 0 {
		return 0
	}

	reclaimed := 0
	remaining := make([]*targetState, 0, len(a.exited))
	for _, tr := range a.exited {
		if !tr.Exited {
			remaining = append(remaining, tr)
			continue
		}
		if a.now.Before(tr.ExitedAt) {
			remaining = append(remaining, tr)
			continue
		}

		ids := targetCounterIDs(tr)
		if a.now.Sub(tr.ExitedAt) <= a.cfg.SettlementWindow {
			for _, id := range ids {
				counter := a.counters[id]
				if counter == nil {
					continue
				}
				a.releaseCounterLocked(counter, true)
				reclaimed++
			}
			// Reclaiming inside the settlement window keeps the target
			// registration available for subsequent requests. A newer target
			// for the same PID, if any, remains authoritative.
			if _, exists := a.targets[tr.PID]; !exists {
				tr.Exited = false
				tr.ExitedAt = time.Time{}
				a.targets[tr.PID] = tr
				continue
			}
		} else {
			for _, id := range ids {
				counter := a.counters[id]
				if counter == nil {
					continue
				}
				if st := a.tenantStates[counter.TenantID]; st != nil {
					st.Leaked++
					st.LeakBlocked = true
				}
				// Leaked counters are accounted for and removed from the
				// active ledger; the tenant remains blocked permanently.
				a.releaseCounterLocked(counter, false)
			}
		}
		delete(a.targetStates, tr.ID)
	}
	a.exited = remaining
	return reclaimed
}

func (a *PerfEventAuthorizer) NoteLoss(counterID int, lost int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	counter, ok := a.counters[counterID]
	if !ok {
		return ErrCounterNotFound
	}
	st := a.tenantStates[counter.TenantID]
	if st == nil {
		return ErrCounterNotFound
	}
	if lost > 0 {
		st.SampleLoss += lost
	}
	return nil
}

func (a *PerfEventAuthorizer) Meter(tenant string) (TenantMeter, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.currentTenantLocked(tenant)
	if !ok {
		st = a.latestArchivedLocked(tenant)
	}
	if st == nil {
		return TenantMeter{}, ErrUnknownTenant
	}
	return meterFromState(st), nil
}

func (a *PerfEventAuthorizer) DeleteTenant(tenant string) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	id, ok := a.tenants[tenant]
	if !ok {
		return 0
	}
	st := a.tenantStates[id]
	if st == nil {
		delete(a.tenants, tenant)
		return 0
	}

	active := len(st.Counters)
	delete(a.tenants, tenant)
	st.Deleted = true
	st.DeletedAt = a.now
	a.archived[tenant] = append(a.archived[tenant], st.ID)
	return active
}

func (a *PerfEventAuthorizer) Settle() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	settled := 0
	for tenant, ids := range a.archived {
		kept := ids[:0]
		for _, id := range ids {
			st := a.tenantStates[id]
			if st == nil {
				continue
			}
			if a.now.Before(st.DeletedAt.Add(a.cfg.SettlementWindow)) {
				kept = append(kept, id)
				continue
			}

			for _, counterID := range tenantCounterIDs(st) {
				if counter := a.counters[counterID]; counter != nil {
					a.releaseCounterLocked(counter, true)
				}
			}
			delete(a.tenantStates, id)
			settled++
		}
		if len(kept) == 0 {
			delete(a.archived, tenant)
		} else {
			a.archived[tenant] = kept
		}
	}
	return settled
}

func (a *PerfEventAuthorizer) Stats() AuthorizerStats {
	a.mu.Lock()
	defer a.mu.Unlock()

	leaked := 0
	for _, st := range a.tenantStates {
		leaked += st.Leaked
	}
	return AuthorizerStats{
		Tenants:  len(a.tenants),
		Targets:  len(a.targets) + len(a.exited),
		Counters: len(a.counters),
		Leaked:   leaked,
	}
}

const (
	snapshotMagic   = "gsb.batch52-go-safety-sys2-04.perf-event-authorizer"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotData struct {
	Config        AuthorizerConfig    `json:"config"`
	Now           time.Time           `json:"now"`
	NextCounterID int                 `json:"next_counter_id"`
	NextTenantID  uint64              `json:"next_tenant_id"`
	NextTargetID  uint64              `json:"next_target_id"`
	Current       map[string]uint64   `json:"current_tenants"`
	Archived      map[string][]uint64 `json:"archived_tenants"`
	Tenants       []snapshotTenant    `json:"tenants"`
	Counters      []snapshotCounter   `json:"counters"`
	Targets       []snapshotTarget    `json:"targets"`
}

type snapshotTenant struct {
	ID          uint64         `json:"id"`
	Policy      TenantPolicy   `json:"policy"`
	Deleted     bool           `json:"deleted"`
	DeletedAt   time.Time      `json:"deleted_at"`
	ActiveHz    int            `json:"active_hz"`
	Opened      int            `json:"opened"`
	Closed      int            `json:"closed"`
	SampleLoss  int            `json:"sample_loss"`
	Leaked      int            `json:"leaked"`
	LeakBlocked bool           `json:"leak_blocked"`
	Rejections  map[string]int `json:"rejections"`
}

type snapshotCounter struct {
	ID             int    `json:"id"`
	TenantID       uint64 `json:"tenant_id"`
	TargetID       uint64 `json:"target_id"`
	Requester      string `json:"requester"`
	PID            int    `json:"pid"`
	TargetUID      int    `json:"target_uid"`
	TargetIdentity uint64 `json:"target_identity"`
	EventType      string `json:"event_type"`
	Kernel         bool   `json:"kernel"`
	Hz             int    `json:"hz"`
}

type snapshotTarget struct {
	ID       uint64    `json:"id"`
	PID      int       `json:"pid"`
	UID      int       `json:"uid"`
	Identity uint64    `json:"identity"`
	Exited   bool      `json:"exited"`
	ExitedAt time.Time `json:"exited_at"`
	Current  bool      `json:"current"`
}

func (a *PerfEventAuthorizer) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	tenantIDs := make([]uint64, 0, len(a.tenantStates))
	for id := range a.tenantStates {
		tenantIDs = append(tenantIDs, id)
	}
	sort.Slice(tenantIDs, func(i, j int) bool { return tenantIDs[i] < tenantIDs[j] })

	tenants := make([]snapshotTenant, 0, len(tenantIDs))
	for _, id := range tenantIDs {
		st := a.tenantStates[id]
		tenants = append(tenants, snapshotTenant{
			ID:          st.ID,
			Policy:      clonePolicy(st.Policy),
			Deleted:     st.Deleted,
			DeletedAt:   st.DeletedAt,
			ActiveHz:    st.ActiveHz,
			Opened:      st.Opened,
			Closed:      st.Closed,
			SampleLoss:  st.SampleLoss,
			Leaked:      st.Leaked,
			LeakBlocked: st.LeakBlocked,
			Rejections:  cloneRejections(st.Rejections),
		})
	}

	counterIDs := make([]int, 0, len(a.counters))
	for id := range a.counters {
		counterIDs = append(counterIDs, id)
	}
	sort.Ints(counterIDs)
	counters := make([]snapshotCounter, 0, len(counterIDs))
	for _, id := range counterIDs {
		c := a.counters[id]
		counters = append(counters, snapshotCounter{
			ID:             c.ID,
			TenantID:       c.TenantID,
			TargetID:       c.TargetID,
			Requester:      c.Requester,
			PID:            c.PID,
			TargetUID:      c.TargetUID,
			TargetIdentity: c.TargetIdentity,
			EventType:      c.EventType,
			Kernel:         c.Kernel,
			Hz:             c.Hz,
		})
	}

	targetIDs := make([]uint64, 0, len(a.targetStates))
	for id := range a.targetStates {
		targetIDs = append(targetIDs, id)
	}
	sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })
	targets := make([]snapshotTarget, 0, len(targetIDs))
	for _, id := range targetIDs {
		tr := a.targetStates[id]
		_, current := a.targets[tr.PID]
		targets = append(targets, snapshotTarget{
			ID:       tr.ID,
			PID:      tr.PID,
			UID:      tr.UID,
			Identity: tr.Identity,
			Exited:   tr.Exited,
			ExitedAt: tr.ExitedAt,
			Current:  current && a.targets[tr.PID] == tr,
		})
	}

	data := snapshotData{
		Config:        a.cfg,
		Now:           a.now,
		NextCounterID: a.nextCounterID,
		NextTenantID:  a.nextTenantID,
		NextTargetID:  a.nextTargetID,
		Current:       cloneTenantIndex(a.tenants),
		Archived:      cloneArchived(a.archived),
		Tenants:       tenants,
		Counters:      counters,
		Targets:       targets,
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (a *PerfEventAuthorizer) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	restored, err := authorizerFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = restored.cfg
	a.now = restored.now
	a.nextCounterID = restored.nextCounterID
	a.nextTenantID = restored.nextTenantID
	a.nextTargetID = restored.nextTargetID
	a.tenants = restored.tenants
	a.archived = restored.archived
	a.tenantStates = restored.tenantStates
	a.counters = restored.counters
	a.targets = restored.targets
	a.targetStates = restored.targetStates
	a.exited = restored.exited
	return nil
}

func authorizerFromSnapshot(snapshot snapshotData) (*PerfEventAuthorizer, error) {
	if snapshot.Config.SettlementWindow < 0 || snapshot.Config.MaxCountersPerTenant < 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.NextCounterID < 0 {
		return nil, ErrBadSnapshot
	}

	restored := NewPerfEventAuthorizer(snapshot.Config)
	restored.now = snapshot.Now
	restored.nextCounterID = snapshot.NextCounterID
	restored.nextTenantID = snapshot.NextTenantID
	restored.nextTargetID = snapshot.NextTargetID

	var maxTenantID uint64
	for _, tenant := range snapshot.Tenants {
		if tenant.ID == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.tenantStates[tenant.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if !validPolicy(tenant.Policy) || tenant.ActiveHz < 0 || tenant.Opened < 0 ||
			tenant.Closed < 0 || tenant.SampleLoss < 0 || tenant.Leaked < 0 {
			return nil, ErrBadSnapshot
		}
		rejections := tenant.Rejections
		if rejections == nil {
			rejections = make(map[string]int)
		}
		restored.tenantStates[tenant.ID] = &tenantState{
			ID:          tenant.ID,
			Policy:      clonePolicy(tenant.Policy),
			Deleted:     tenant.Deleted,
			DeletedAt:   tenant.DeletedAt,
			Counters:    make(map[int]struct{}),
			ActiveHz:    tenant.ActiveHz,
			Opened:      tenant.Opened,
			Closed:      tenant.Closed,
			SampleLoss:  tenant.SampleLoss,
			Leaked:      tenant.Leaked,
			LeakBlocked: tenant.LeakBlocked,
			Rejections:  cloneRejections(rejections),
		}
		if tenant.ID > maxTenantID {
			maxTenantID = tenant.ID
		}
	}
	if maxTenantID > 0 && restored.nextTenantID <= maxTenantID {
		return nil, ErrBadSnapshot
	}

	for tenant, id := range snapshot.Current {
		st := restored.tenantStates[id]
		if st == nil || st.Deleted {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.tenants[tenant]; exists {
			return nil, ErrBadSnapshot
		}
		restored.tenants[tenant] = id
	}
	for tenant, ids := range snapshot.Archived {
		for _, id := range ids {
			st := restored.tenantStates[id]
			if st == nil || !st.Deleted {
				return nil, ErrBadSnapshot
			}
			restored.archived[tenant] = append(restored.archived[tenant], id)
		}
	}

	var maxTargetID uint64
	for _, target := range snapshot.Targets {
		if target.ID == 0 || target.Identity == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.targetStates[target.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if target.Current {
			if target.Exited {
				return nil, ErrBadSnapshot
			}
			if _, exists := restored.targets[target.PID]; exists {
				return nil, ErrBadSnapshot
			}
		} else if !target.Exited {
			return nil, ErrBadSnapshot
		}
		tr := &targetState{
			ID:       target.ID,
			PID:      target.PID,
			UID:      target.UID,
			Identity: target.Identity,
			Exited:   target.Exited,
			ExitedAt: target.ExitedAt,
			Counters: make(map[int]struct{}),
		}
		restored.targetStates[tr.ID] = tr
		if target.Current {
			restored.targets[tr.PID] = tr
		} else {
			restored.exited = append(restored.exited, tr)
		}
		if target.ID > maxTargetID {
			maxTargetID = target.ID
		}
	}
	if maxTargetID > 0 && restored.nextTargetID <= maxTargetID {
		return nil, ErrBadSnapshot
	}

	activeHz := make(map[uint64]int)
	maxCounterID := 0
	for _, counter := range snapshot.Counters {
		if counter.ID <= 0 || counter.Hz < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.counters[counter.ID]; exists {
			return nil, ErrBadSnapshot
		}
		st := restored.tenantStates[counter.TenantID]
		tr := restored.targetStates[counter.TargetID]
		if st == nil || tr == nil || tr.PID != counter.PID {
			return nil, ErrBadSnapshot
		}
		if counter.Hz > st.Policy.MaxSampleHz {
			return nil, ErrBadSnapshot
		}
		c := &counterState{
			ID:             counter.ID,
			TenantID:       counter.TenantID,
			TargetID:       counter.TargetID,
			Requester:      counter.Requester,
			PID:            counter.PID,
			TargetUID:      counter.TargetUID,
			TargetIdentity: counter.TargetIdentity,
			EventType:      counter.EventType,
			Kernel:         counter.Kernel,
			Hz:             counter.Hz,
		}
		restored.counters[c.ID] = c
		st.Counters[c.ID] = struct{}{}
		tr.Counters[c.ID] = struct{}{}
		activeHz[c.TenantID] += c.Hz
		if c.ID > maxCounterID {
			maxCounterID = c.ID
		}
	}
	if maxCounterID > 0 && restored.nextCounterID <= maxCounterID {
		return nil, ErrBadSnapshot
	}
	for id, st := range restored.tenantStates {
		if st.ActiveHz != activeHz[id] {
			return nil, ErrBadSnapshot
		}
		if st.ActiveHz > st.Policy.MaxAggregateHz {
			return nil, ErrBadSnapshot
		}
		if len(st.Counters) > counterLimit(restored.cfg, st.Policy) {
			return nil, ErrBadSnapshot
		}
		if st.Opened < len(st.Counters) {
			return nil, ErrBadSnapshot
		}
	}
	return restored, nil
}

func validPolicy(p TenantPolicy) bool {
	return p.Tenant != "" &&
		len(p.AllowedEvents) > 0 &&
		p.MaxCounters > 0 &&
		p.MaxSampleHz > 0 &&
		p.MaxAggregateHz > 0
}

func clonePolicy(p TenantPolicy) TenantPolicy {
	p.AllowedEvents = append([]string(nil), p.AllowedEvents...)
	p.AllowedRequesters = append([]string(nil), p.AllowedRequesters...)
	return p
}

func cloneRejections(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for reason, count := range in {
		out[reason] = count
	}
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (a *PerfEventAuthorizer) newTenantIDLocked() uint64 {
	if a.nextTenantID == 0 {
		a.nextTenantID = 1
	}
	id := a.nextTenantID
	a.nextTenantID++
	return id
}

func (a *PerfEventAuthorizer) newTargetIDLocked() uint64 {
	if a.nextTargetID == 0 {
		a.nextTargetID = 1
	}
	id := a.nextTargetID
	a.nextTargetID++
	return id
}

func (a *PerfEventAuthorizer) currentTenantLocked(tenant string) (*tenantState, bool) {
	id, ok := a.tenants[tenant]
	if !ok {
		return nil, false
	}
	st := a.tenantStates[id]
	if st == nil || st.Deleted {
		return nil, false
	}
	return st, true
}

func (a *PerfEventAuthorizer) latestArchivedLocked(tenant string) *tenantState {
	ids := a.archived[tenant]
	if len(ids) == 0 {
		return nil
	}
	return a.tenantStates[ids[len(ids)-1]]
}

func (a *PerfEventAuthorizer) counterLimitLocked(st *tenantState) int {
	return counterLimit(a.cfg, st.Policy)
}

func counterLimit(cfg AuthorizerConfig, policy TenantPolicy) int {
	limit := policy.MaxCounters
	if cfg.MaxCountersPerTenant > 0 && cfg.MaxCountersPerTenant < limit {
		limit = cfg.MaxCountersPerTenant
	}
	return limit
}

func (a *PerfEventAuthorizer) recordRejectionLocked(st *tenantState, err error) {
	if st == nil {
		return
	}
	if st.Rejections == nil {
		st.Rejections = make(map[string]int)
	}
	st.Rejections[err.Error()]++
}

func (a *PerfEventAuthorizer) releaseCounterLocked(counter *counterState, closed bool) {
	delete(a.counters, counter.ID)
	if st := a.tenantStates[counter.TenantID]; st != nil {
		delete(st.Counters, counter.ID)
		st.ActiveHz -= counter.Hz
		if closed {
			st.Closed++
		}
	}
	if tr := a.targetStates[counter.TargetID]; tr != nil {
		delete(tr.Counters, counter.ID)
	}
}

func meterFromState(st *tenantState) TenantMeter {
	return TenantMeter{
		Tenant:     st.Policy.Tenant,
		Counters:   len(st.Counters),
		ActiveHz:   st.ActiveHz,
		Opened:     st.Opened,
		Closed:     st.Closed,
		SampleLoss: st.SampleLoss,
		Leaked:     st.Leaked,
		Rejections: cloneRejections(st.Rejections),
	}
}

func targetCounterIDs(tr *targetState) []int {
	ids := make([]int, 0, len(tr.Counters))
	for id := range tr.Counters {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func tenantCounterIDs(st *tenantState) []int {
	ids := make([]int, 0, len(st.Counters))
	for id := range st.Counters {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func cloneTenantIndex(in map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(in))
	for tenant, id := range in {
		out[tenant] = id
	}
	return out
}

func cloneArchived(in map[string][]uint64) map[string][]uint64 {
	out := make(map[string][]uint64, len(in))
	for tenant, ids := range in {
		out[tenant] = append([]uint64(nil), ids...)
	}
	return out
}
