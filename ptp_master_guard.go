package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidMaster        = errors.New("invalid master identity")
	ErrInvalidPriorityRange = errors.New("invalid priority range")
	ErrUnpinnedMaster       = errors.New("master is not pinned or leaves its allowed priority range")
	ErrNoSelection          = errors.New("no master clock is selected")
	ErrForeignSync          = errors.New("sync message does not belong to the selected master")
	ErrSequenceRegression   = errors.New("sync sequence moved backwards")
	ErrOffsetTooLarge       = errors.New("offset exceeds the tenant gate")
	ErrInvalidTenant        = errors.New("invalid tenant")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// GuardConfig carries the stability and offset limits of the slave clock.
type GuardConfig struct {
	StablePeriods   int
	MaxOffset       time.Duration
	MaxStep         time.Duration
	AnnounceTimeout time.Duration
}

// MasterIdentity names one grandmaster candidate.
type MasterIdentity struct {
	ClockID string
	PortID  int
}

// AllowEntry pins one master clock and its allowed priority range.
type AllowEntry struct {
	ClockID     string
	MinPriority int
	MaxPriority int
	Tenant      string
}

// Announce is one received announce message.
type Announce struct {
	Master        MasterIdentity
	GrandmasterID string
	Priority1     int
	ClockClass    int
	Accuracy      int
	Priority2     int
	StepsRemoved  int
	UTCValid      bool
	UTCOffset     int
	ReceivedAt    time.Time
}

// SyncMessage is one received sync or follow up message.
type SyncMessage struct {
	Master        MasterIdentity
	SequenceID    uint32
	PreciseOrigin time.Time
	ReceivedAt    time.Time
}

// Selection is the effective master clock after one announcement.
type Selection struct {
	Master MasterIdentity
	Reason string
	Stable bool
}

// OffsetVerdict is the outcome of one local clock adjustment request.
type OffsetVerdict struct {
	Accepted bool
	Step     time.Duration
	Reason   string
}

// MasterState is the readable projection of one pinned master clock.
type MasterState struct {
	Master      MasterIdentity
	Priority    int
	StableCount int
	UTCOffset   int
	Holding     bool
	Announces   int
}

type masterRuntime struct {
	allow AllowEntry

	master MasterIdentity

	priority1    int
	clockClass   int
	accuracy     int
	priority2    int
	stepsRemoved int

	hasAnnounce  bool
	announces    int
	lastReceived time.Time

	hasAllowedUTC    bool
	allowedUTCValid  bool
	allowedUTCOffset int

	effectiveUTCValid  bool
	effectiveUTCOffset int

	stableCount int

	lastSequence uint32
	hasSequence  bool
}

type offsetEvidence struct {
	Offset   time.Duration `json:"offset"`
	Step     time.Duration `json:"step"`
	Accepted bool          `json:"accepted"`
	Reason   string        `json:"reason"`
}

// PtpMasterGuard evaluates master clocks on the slave side.
type PtpMasterGuard struct {
	cfg GuardConfig
	mu  sync.Mutex

	now    time.Time
	nowSet bool

	masters  map[string]*masterRuntime
	selected string
	holds    map[string]bool
	offsets  map[string]offsetEvidence
}

// NewPtpMasterGuard builds a guard with the given stability and offset limits.
func NewPtpMasterGuard(cfg GuardConfig) *PtpMasterGuard {
	if cfg.StablePeriods < 1 {
		cfg.StablePeriods = 1
	}
	if cfg.MaxOffset < 0 {
		cfg.MaxOffset = 0
	}
	if cfg.MaxStep < 0 {
		cfg.MaxStep = 0
	}
	if cfg.AnnounceTimeout < 0 {
		cfg.AnnounceTimeout = 0
	}
	return &PtpMasterGuard{
		cfg:     cfg,
		now:     time.Now(),
		masters: make(map[string]*masterRuntime),
		holds:   make(map[string]bool),
		offsets: make(map[string]offsetEvidence),
	}
}

// SetNow injects the clock used for announce ageing.
func (g *PtpMasterGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.nowSet = true
	g.mu.Unlock()
}

// Pin registers one master clock and its allowed priority range.
func (g *PtpMasterGuard) Pin(e AllowEntry) error {
	e.ClockID = canonicalClockID(e.ClockID)
	if e.ClockID == "" {
		return ErrInvalidMaster
	}
	if e.MinPriority > e.MaxPriority {
		return ErrInvalidPriorityRange
	}
	e.Tenant = strings.TrimSpace(e.Tenant)

	g.mu.Lock()
	defer g.mu.Unlock()

	if existing, ok := g.masters[e.ClockID]; ok {
		existing.allow = e
		g.evaluateLocked()
		return nil
	}
	g.masters[e.ClockID] = &masterRuntime{allow: e}
	return nil
}

// Unpin removes one master clock from the allow list.
func (g *PtpMasterGuard) Unpin(clockID string) error {
	clockID = canonicalClockID(clockID)
	if clockID == "" {
		return ErrInvalidMaster
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.masters, clockID)
	if g.selected == clockID {
		g.selected = ""
	}
	g.evaluateLocked()
	return nil
}

// IngestAnnounce evaluates one announce message against the pinned masters.
func (g *PtpMasterGuard) IngestAnnounce(a Announce) (Selection, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.expireLocked()

	clockID := canonicalClockID(a.Master.ClockID)
	st, ok := g.masters[clockID]
	if !ok {
		return g.selectionLocked(), ErrUnpinnedMaster
	}

	a.Master.ClockID = clockID
	st.announces++
	st.master = a.Master
	st.priority1 = a.Priority1
	st.clockClass = a.ClockClass
	st.accuracy = a.Accuracy
	st.priority2 = a.Priority2
	st.stepsRemoved = a.StepsRemoved
	st.hasAnnounce = true
	st.lastReceived = g.announceTimeLocked(a.ReceivedAt)

	if !priorityAllowed(st) {
		if g.selected != clockID {
			st.stableCount = 0
		}
		return g.selectionLocked(), ErrUnpinnedMaster
	}

	configChanged := st.hasAllowedUTC &&
		(st.allowedUTCValid != a.UTCValid || st.allowedUTCOffset != a.UTCOffset)
	st.allowedUTCValid = a.UTCValid
	st.allowedUTCOffset = a.UTCOffset

	if !st.hasAllowedUTC {
		st.hasAllowedUTC = true
		st.effectiveUTCValid = a.UTCValid
		st.effectiveUTCOffset = a.UTCOffset
	} else if configChanged {
		st.stableCount = 0
		if g.selected == clockID {
			g.selected = ""
		}
	}

	if !configChanged && st.stableCount < g.cfg.StablePeriods {
		st.stableCount++
	}
	g.evaluateLocked()
	return g.selectionLocked(), nil
}

// Select returns the currently effective master clock.
func (g *PtpMasterGuard) Select() (Selection, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.expireLocked()
	if g.selected == "" {
		return Selection{}, ErrNoSelection
	}
	st, ok := g.masters[g.selected]
	if !ok || !st.hasAnnounce {
		g.selected = ""
		return Selection{}, ErrNoSelection
	}
	return g.selectionLocked(), nil
}

// CheckSync validates one sync message against the selected master.
func (g *PtpMasterGuard) CheckSync(s SyncMessage) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.expireLocked()
	if g.selected == "" {
		return false, ErrForeignSync
	}
	st, ok := g.masters[g.selected]
	if !ok || !st.hasAnnounce || !sameMaster(s.Master, st.master) {
		return false, ErrForeignSync
	}

	if st.hasSequence {
		if s.SequenceID == st.lastSequence {
			return false, nil
		}
		if s.SequenceID < st.lastSequence {
			st.stableCount = 0
			if g.selected == st.master.ClockID {
				g.selected = ""
			}
			return false, ErrSequenceRegression
		}
	}

	st.lastSequence = s.SequenceID
	st.hasSequence = true
	return true, nil
}

// GuardOffset decides whether a local clock offset may be applied.
func (g *PtpMasterGuard) GuardOffset(tenant string, offset time.Duration) (OffsetVerdict, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return OffsetVerdict{}, ErrInvalidTenant
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if absDuration(offset) > g.cfg.MaxOffset {
		verdict := OffsetVerdict{Accepted: false, Step: 0, Reason: "offset-gate"}
		g.offsets[tenant] = offsetEvidence{
			Offset:   offset,
			Step:     verdict.Step,
			Accepted: verdict.Accepted,
			Reason:   verdict.Reason,
		}
		return verdict, ErrOffsetTooLarge
	}

	step := offset
	if absDuration(step) > g.cfg.MaxStep {
		if step > 0 {
			step = g.cfg.MaxStep
		} else {
			step = -g.cfg.MaxStep
		}
	}
	verdict := OffsetVerdict{Accepted: true, Step: step, Reason: "offset-applied"}
	g.offsets[tenant] = offsetEvidence{
		Offset:   offset,
		Step:     step,
		Accepted: verdict.Accepted,
		Reason:   verdict.Reason,
	}
	return verdict, nil
}

// EnterHold puts one tenant into holdover mode.
func (g *PtpMasterGuard) EnterHold(tenant string) error {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return ErrInvalidTenant
	}

	g.mu.Lock()
	g.holds[tenant] = true
	g.mu.Unlock()
	return nil
}

// State returns the stored state of one pinned master clock.
func (g *PtpMasterGuard) State(clockID string) (MasterState, bool) {
	clockID = canonicalClockID(clockID)

	g.mu.Lock()
	defer g.mu.Unlock()

	g.expireLocked()
	st, ok := g.masters[clockID]
	if !ok {
		return MasterState{}, false
	}
	return MasterState{
		Master:      st.master,
		Priority:    st.priority1,
		StableCount: st.stableCount,
		UTCOffset:   st.effectiveUTCOffset,
		Holding:     g.holds[st.allow.Tenant],
		Announces:   st.announces,
	}, true
}

const (
	snapshotFormat  = "ptp-master-guard"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type guardSnapshot struct {
	Masters  []masterSnapshot          `json:"masters"`
	Selected string                    `json:"selected,omitempty"`
	Holds    map[string]bool           `json:"holds,omitempty"`
	Offsets  map[string]offsetEvidence `json:"offsets,omitempty"`
	Now      time.Time                 `json:"now"`
}

type masterSnapshot struct {
	Allow AllowEntry `json:"allow"`

	Master MasterIdentity `json:"master"`

	Priority1    int `json:"priority1"`
	ClockClass   int `json:"clock_class"`
	Accuracy     int `json:"accuracy"`
	Priority2    int `json:"priority2"`
	StepsRemoved int `json:"steps_removed"`

	HasAnnounce  bool      `json:"has_announce"`
	Announces    int       `json:"announces"`
	LastReceived time.Time `json:"last_received"`

	HasAllowedUTC    bool `json:"has_allowed_utc"`
	AllowedUTCValid  bool `json:"allowed_utc_valid"`
	AllowedUTCOffset int  `json:"allowed_utc_offset"`

	EffectiveUTCValid  bool `json:"effective_utc_valid"`
	EffectiveUTCOffset int  `json:"effective_utc_offset"`

	StableCount int `json:"stable_count"`

	LastSequence uint32 `json:"last_sequence"`
	HasSequence  bool   `json:"has_sequence"`
}

// Snapshot serialises masters, selection and offset evidence.
func (g *PtpMasterGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snap := guardSnapshot{
		Masters:  make([]masterSnapshot, 0, len(g.masters)),
		Selected: g.selected,
		Holds:    make(map[string]bool, len(g.holds)),
		Offsets:  make(map[string]offsetEvidence, len(g.offsets)),
		Now:      g.now,
	}
	for tenant, holding := range g.holds {
		if holding {
			snap.Holds[tenant] = true
		}
	}
	for tenant, evidence := range g.offsets {
		snap.Offsets[tenant] = evidence
	}
	clockIDs := make([]string, 0, len(g.masters))
	for clockID := range g.masters {
		clockIDs = append(clockIDs, clockID)
	}
	sort.Strings(clockIDs)
	for _, clockID := range clockIDs {
		st := g.masters[clockID]
		snap.Masters = append(snap.Masters, masterSnapshot{
			Allow:              st.allow,
			Master:             st.master,
			Priority1:          st.priority1,
			ClockClass:         st.clockClass,
			Accuracy:           st.accuracy,
			Priority2:          st.priority2,
			StepsRemoved:       st.stepsRemoved,
			HasAnnounce:        st.hasAnnounce,
			Announces:          st.announces,
			LastReceived:       st.lastReceived,
			HasAllowedUTC:      st.hasAllowedUTC,
			AllowedUTCValid:    st.allowedUTCValid,
			AllowedUTCOffset:   st.allowedUTCOffset,
			EffectiveUTCValid:  st.effectiveUTCValid,
			EffectiveUTCOffset: st.effectiveUTCOffset,
			StableCount:        st.stableCount,
			LastSequence:       st.lastSequence,
			HasSequence:        st.hasSequence,
		})
	}

	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(digest[:]),
		Payload:  payload,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces masters, selection and offset evidence.
func (g *PtpMasterGuard) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(digest[:]) {
		return ErrBadSnapshot
	}

	var snap guardSnapshot
	if err := json.Unmarshal(envelope.Payload, &snap); err != nil {
		return ErrBadSnapshot
	}

	masters := make(map[string]*masterRuntime, len(snap.Masters))
	for _, saved := range snap.Masters {
		saved.Allow.ClockID = canonicalClockID(saved.Allow.ClockID)
		if saved.Allow.ClockID == "" || saved.Allow.MinPriority > saved.Allow.MaxPriority {
			return ErrBadSnapshot
		}
		if _, exists := masters[saved.Allow.ClockID]; exists {
			return ErrBadSnapshot
		}
		if saved.Announces < 0 || saved.StableCount < 0 {
			return ErrBadSnapshot
		}

		saved.Master.ClockID = canonicalClockID(saved.Master.ClockID)
		if saved.HasAnnounce && saved.Master.ClockID != saved.Allow.ClockID {
			return ErrBadSnapshot
		}
		stableCount := saved.StableCount
		if stableCount > g.cfg.StablePeriods {
			stableCount = g.cfg.StablePeriods
		}
		masters[saved.Allow.ClockID] = &masterRuntime{
			allow:              saved.Allow,
			master:             saved.Master,
			priority1:          saved.Priority1,
			clockClass:         saved.ClockClass,
			accuracy:           saved.Accuracy,
			priority2:          saved.Priority2,
			stepsRemoved:       saved.StepsRemoved,
			hasAnnounce:        saved.HasAnnounce,
			announces:          saved.Announces,
			lastReceived:       saved.LastReceived,
			hasAllowedUTC:      saved.HasAllowedUTC,
			allowedUTCValid:    saved.AllowedUTCValid,
			allowedUTCOffset:   saved.AllowedUTCOffset,
			effectiveUTCValid:  saved.EffectiveUTCValid,
			effectiveUTCOffset: saved.EffectiveUTCOffset,
			stableCount:        stableCount,
			lastSequence:       saved.LastSequence,
			hasSequence:        saved.HasSequence,
		}
	}

	selected := canonicalClockID(snap.Selected)
	if selected != "" {
		st, ok := masters[selected]
		if !ok || !st.hasAnnounce || st.stableCount < g.cfg.StablePeriods {
			return ErrBadSnapshot
		}
	}

	holds := make(map[string]bool, len(snap.Holds))
	for tenant, holding := range snap.Holds {
		tenant = strings.TrimSpace(tenant)
		if tenant == "" {
			return ErrBadSnapshot
		}
		if holding {
			holds[tenant] = true
		}
	}
	offsets := make(map[string]offsetEvidence, len(snap.Offsets))
	for tenant, evidence := range snap.Offsets {
		tenant = strings.TrimSpace(tenant)
		if tenant == "" {
			return ErrBadSnapshot
		}
		offsets[tenant] = evidence
	}

	g.mu.Lock()
	g.masters = masters
	g.selected = selected
	g.holds = holds
	g.offsets = offsets
	if !g.nowSet && !snap.Now.IsZero() {
		g.now = snap.Now
		g.nowSet = true
	}
	g.mu.Unlock()
	return nil
}

func (g *PtpMasterGuard) evaluateLocked() {
	if g.selected != "" {
		st, ok := g.masters[g.selected]
		if !ok || !st.hasAnnounce || !g.freshLocked(st) {
			g.selected = ""
		}
	}

	best := g.bestCandidateLocked()
	if best == nil {
		return
	}
	if g.selected == best.allow.ClockID {
		return
	}
	if best.stableCount < g.cfg.StablePeriods {
		return
	}

	if g.selected != "" {
		old, ok := g.masters[g.selected]
		if ok {
			delete(g.holds, old.allow.Tenant)
		}
	}
	delete(g.holds, best.allow.Tenant)

	g.selected = best.allow.ClockID
	best.effectiveUTCValid = best.allowedUTCValid
	best.effectiveUTCOffset = best.allowedUTCOffset
}

func (g *PtpMasterGuard) bestCandidateLocked() *masterRuntime {
	var best *masterRuntime
	for _, st := range g.masters {
		if !st.hasAnnounce || !g.freshLocked(st) || !priorityAllowed(st) {
			continue
		}
		if best == nil || betterMaster(st, best) {
			best = st
		}
	}
	return best
}

func (g *PtpMasterGuard) expireLocked() {
	if g.cfg.AnnounceTimeout <= 0 {
		return
	}
	for clockID, st := range g.masters {
		if !st.hasAnnounce || g.freshLocked(st) {
			continue
		}
		st.stableCount = 0
		if g.selected == clockID {
			g.selected = ""
		}
	}
}

func (g *PtpMasterGuard) freshLocked(st *masterRuntime) bool {
	if !st.hasAnnounce {
		return false
	}
	if g.cfg.AnnounceTimeout <= 0 {
		return true
	}
	return !st.lastReceived.Add(g.cfg.AnnounceTimeout).Before(g.now)
}

func (g *PtpMasterGuard) announceTimeLocked(receivedAt time.Time) time.Time {
	if receivedAt.After(g.now) {
		return receivedAt
	}
	return g.now
}

func (g *PtpMasterGuard) selectionLocked() Selection {
	if g.selected == "" {
		return Selection{}
	}
	st, ok := g.masters[g.selected]
	if !ok || !st.hasAnnounce {
		return Selection{}
	}
	return Selection{Master: st.master, Reason: "stable", Stable: true}
}

func priorityAllowed(st *masterRuntime) bool {
	return st.priority1 >= st.allow.MinPriority && st.priority1 <= st.allow.MaxPriority
}

func betterMaster(a, b *masterRuntime) bool {
	if a.priority1 != b.priority1 {
		return a.priority1 < b.priority1
	}
	if a.clockClass != b.clockClass {
		return a.clockClass < b.clockClass
	}
	if a.accuracy != b.accuracy {
		return a.accuracy < b.accuracy
	}
	if a.priority2 != b.priority2 {
		return a.priority2 < b.priority2
	}
	if a.master.ClockID != b.master.ClockID {
		return a.master.ClockID < b.master.ClockID
	}
	return a.master.PortID < b.master.PortID
}

func sameMaster(a, b MasterIdentity) bool {
	return canonicalClockID(a.ClockID) == canonicalClockID(b.ClockID) && a.PortID == b.PortID
}

func canonicalClockID(clockID string) string {
	return strings.TrimSpace(clockID)
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		if d == time.Duration(-1<<63) {
			return time.Duration(1<<63 - 1)
		}
		return -d
	}
	return d
}
