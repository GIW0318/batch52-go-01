package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidTarget    = errors.New("invalid target id")
	ErrTargetExists     = errors.New("target already registered")
	ErrUnknownTarget    = errors.New("target not registered")
	ErrInvalidPlayer    = errors.New("invalid player id or party id")
	ErrAlreadyMarked    = errors.New("target already has a first marker")
	ErrMarkWindowClosed = errors.New("first marker window closed")
	ErrInvalidAmount    = errors.New("damage amount must be positive")
	ErrNoCredit         = errors.New("no contributor reaches the credit threshold")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// KillConfig bounds one encounter ledger.
type KillConfig struct {
	ContributionThreshold int64
	MaxParticipants       int
	MaxEventsPerTarget    int
	PartyMergeWindow      int64
	MarkWindow            int64
}

// DamageEvent is one tick-scoped damage report against a target.
type DamageEvent struct {
	TargetID string
	SourceID string
	PartyID  string
	Amount   int64
	Tick     int64
}

// CreditEntry is one participant's slice of a kill.
type CreditEntry struct {
	PlayerID  string
	PartyID   string
	Damage    int64
	Share     float64
	FirstMark bool
}

// TeamCredit aggregates the parties that engaged inside one merge window.
type TeamCredit struct {
	Parties []string
	Members []string
	Damage  int64
}

// KillCredit is the frozen attribution of one target death.
type KillCredit struct {
	TargetID    string
	Generation  int
	FirstMarker string
	Teams       []TeamCredit
	Members     []CreditEntry
	TotalDamage int64
	ResolvedAt  int64
}

// KillCreditArbiter tracks first markers, contribution and party merging for
// the targets of a single encounter.
type KillCreditArbiter struct {
	cfg KillConfig

	mu      sync.RWMutex
	targets map[string]*killTarget
}

func NewKillCreditArbiter(cfg KillConfig) *KillCreditArbiter {
	return &KillCreditArbiter{
		cfg:     cfg,
		targets: make(map[string]*killTarget),
	}
}

func (a *KillCreditArbiter) RegisterTarget(targetID string, tick int64) error {
	if strings.TrimSpace(targetID) == "" {
		return ErrInvalidTarget
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if current, ok := a.targets[targetID]; ok {
		if current.Resolved == nil {
			return ErrTargetExists
		}
		a.targets[targetID] = newKillTarget(targetID, current.Generation+1, tick)
		return nil
	}

	a.targets[targetID] = newKillTarget(targetID, 1, tick)
	return nil
}

func (a *KillCreditArbiter) MarkFirst(targetID, playerID, partyID string, tick int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	target, ok := a.targets[targetID]
	if !ok {
		return ErrUnknownTarget
	}
	if strings.TrimSpace(playerID) == "" || strings.TrimSpace(partyID) == "" {
		return ErrInvalidPlayer
	}
	if target.FirstMarker != "" {
		return ErrAlreadyMarked
	}
	if tick < target.RegisteredTick || tick-target.RegisteredTick > a.markWindow() {
		return ErrMarkWindowClosed
	}

	target.FirstMarker = playerID
	target.FirstMarkerParty = partyID
	target.FirstMarkerTick = tick
	return nil
}

func (a *KillCreditArbiter) RecordDamage(ev DamageEvent) error {
	if ev.Amount <= 0 {
		return ErrInvalidAmount
	}
	if strings.TrimSpace(ev.SourceID) == "" || strings.TrimSpace(ev.PartyID) == "" {
		return ErrInvalidPlayer
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	target, ok := a.targets[ev.TargetID]
	if !ok {
		return ErrUnknownTarget
	}
	if target.Resolved != nil {
		target.LateDamage += ev.Amount
		target.LateEventCount++
		return nil
	}

	maxEvents := a.maxEventsPerTarget()
	if maxEvents == 0 || (len(target.Events) >= maxEvents && !target.hasEvictableEvent()) {
		target.OverflowEventCount++
		return nil
	}

	participant, ok := target.Participants[ev.SourceID]
	if !ok {
		participant = &participantState{
			PlayerID: ev.SourceID,
			PartyID:  ev.PartyID,
		}
		target.Participants[ev.SourceID] = participant
	}
	participant.Damage += ev.Amount
	target.Events = append(target.Events, damageEventState{
		SourceID: ev.SourceID,
		PartyID:  ev.PartyID,
		Amount:   ev.Amount,
		Tick:     ev.Tick,
	})

	for len(target.Events) > maxEvents {
		playerID := target.lowestEvictableParticipant()
		if playerID == "" {
			break
		}
		if !target.removeEarliestEvent(playerID) {
			break
		}
	}
	a.enforceParticipantCap(target)
	return nil
}

func (a *KillCreditArbiter) CreditOf(targetID, playerID string) (CreditEntry, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	target, ok := a.targets[targetID]
	if !ok {
		return CreditEntry{}, false
	}
	if target.Resolved != nil {
		for _, entry := range target.Resolved.Members {
			if entry.PlayerID == playerID {
				return entry, true
			}
		}
		return CreditEntry{}, false
	}

	participant, ok := target.Participants[playerID]
	if !ok || !a.qualifies(participant.Damage) {
		return CreditEntry{}, false
	}
	total := target.qualifiedDamage(a.threshold())
	if total <= 0 {
		return CreditEntry{}, false
	}
	return CreditEntry{
		PlayerID:  participant.PlayerID,
		PartyID:   participant.PartyID,
		Damage:    participant.Damage,
		Share:     float64(participant.Damage) / float64(total),
		FirstMark: target.FirstMarker == participant.PlayerID,
	}, true
}

func (a *KillCreditArbiter) Generation(targetID string) int {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if target, ok := a.targets[targetID]; ok {
		return target.Generation
	}
	return 0
}

func (a *KillCreditArbiter) ResolveKill(targetID string, tick int64) (KillCredit, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	target, ok := a.targets[targetID]
	if !ok {
		return KillCredit{}, ErrUnknownTarget
	}
	if target.Resolved != nil {
		return cloneKillCredit(*target.Resolved), nil
	}

	credit, ok := a.buildCredit(target, tick)
	if !ok {
		return KillCredit{}, ErrNoCredit
	}
	target.Resolved = &credit
	return cloneKillCredit(credit), nil
}

func (a *KillCreditArbiter) ExpireEncounter(targetID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	target, ok := a.targets[targetID]
	if !ok || target.Resolved != nil {
		return false
	}
	delete(a.targets, targetID)
	return true
}

func (a *KillCreditArbiter) ActiveTargets() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ids := make([]string, 0, len(a.targets))
	for id, target := range a.targets {
		if target.Resolved == nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (a *KillCreditArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{Version: snapshotVersion}
	payload.Targets = make([]killTarget, 0, len(a.targets))
	ids := make([]string, 0, len(a.targets))
	for id := range a.targets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		payload.Targets = append(payload.Targets, *cloneKillTarget(*a.targets[id]))
	}
	return json.Marshal(payload)
}

func (a *KillCreditArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Targets == nil {
		return ErrBadSnapshot
	}

	seen := make(map[string]struct{}, len(payload.Targets))
	for i := range payload.Targets {
		target := &payload.Targets[i]
		if !validSnapshotTarget(target) {
			return ErrBadSnapshot
		}
		if _, ok := seen[target.TargetID]; ok {
			return ErrBadSnapshot
		}
		seen[target.TargetID] = struct{}{}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.targets == nil {
		a.targets = make(map[string]*killTarget)
	}
	for i := range payload.Targets {
		target := cloneKillTarget(payload.Targets[i])
		current, ok := a.targets[target.TargetID]
		if ok && current.Generation > target.Generation {
			continue
		}
		a.targets[target.TargetID] = target
	}
	return nil
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version int          `json:"version"`
	Targets []killTarget `json:"targets"`
}

type killTarget struct {
	TargetID           string                       `json:"target_id"`
	Generation         int                          `json:"generation"`
	RegisteredTick     int64                        `json:"registered_tick"`
	FirstMarker        string                       `json:"first_marker,omitempty"`
	FirstMarkerParty   string                       `json:"first_marker_party,omitempty"`
	FirstMarkerTick    int64                        `json:"first_marker_tick,omitempty"`
	Participants       map[string]*participantState `json:"participants"`
	Events             []damageEventState           `json:"events"`
	Evicted            []evictionSummary            `json:"evicted,omitempty"`
	OverflowEventCount int64                        `json:"overflow_event_count"`
	LateDamage         int64                        `json:"late_damage"`
	LateEventCount     int64                        `json:"late_event_count"`
	Resolved           *KillCredit                  `json:"resolved,omitempty"`
}

type participantState struct {
	PlayerID string `json:"player_id"`
	PartyID  string `json:"party_id"`
	Damage   int64  `json:"damage"`
}

type damageEventState struct {
	SourceID string `json:"source_id"`
	PartyID  string `json:"party_id"`
	Amount   int64  `json:"amount"`
	Tick     int64  `json:"tick"`
}

type evictionSummary struct {
	PlayerID string `json:"player_id"`
	PartyID  string `json:"party_id"`
	Damage   int64  `json:"damage"`
	Events   int    `json:"events"`
	Reason   string `json:"reason"`
}

func newKillTarget(targetID string, generation int, tick int64) *killTarget {
	return &killTarget{
		TargetID:       targetID,
		Generation:     generation,
		RegisteredTick: tick,
		Participants:   make(map[string]*participantState),
		Events:         make([]damageEventState, 0),
	}
}

func (a *KillCreditArbiter) threshold() int64 {
	if a.cfg.ContributionThreshold < 0 {
		return 0
	}
	return a.cfg.ContributionThreshold
}

func (a *KillCreditArbiter) qualifies(damage int64) bool {
	return damage > 0 && damage >= a.threshold()
}

func (a *KillCreditArbiter) markWindow() int64 {
	if a.cfg.MarkWindow < 0 {
		return 0
	}
	return a.cfg.MarkWindow
}

func (a *KillCreditArbiter) mergeWindow() int64 {
	if a.cfg.PartyMergeWindow < 0 {
		return 0
	}
	return a.cfg.PartyMergeWindow
}

func (a *KillCreditArbiter) maxParticipants() int {
	if a.cfg.MaxParticipants < 0 {
		return 0
	}
	return a.cfg.MaxParticipants
}

func (a *KillCreditArbiter) maxEventsPerTarget() int {
	if a.cfg.MaxEventsPerTarget < 0 {
		return 0
	}
	return a.cfg.MaxEventsPerTarget
}

func (a *KillCreditArbiter) enforceParticipantCap(target *killTarget) {
	maxParticipants := a.maxParticipants()
	for {
		qualified := target.qualifiedParticipants(a.threshold())
		if len(qualified) <= maxParticipants {
			return
		}
		victim := qualified[0]
		for _, participant := range qualified[1:] {
			if participant.Damage < victim.Damage ||
				(participant.Damage == victim.Damage && participant.PlayerID > victim.PlayerID) {
				victim = participant
			}
		}
		eventCount := target.removeParticipant(victim.PlayerID)
		target.Evicted = append(target.Evicted, evictionSummary{
			PlayerID: victim.PlayerID,
			PartyID:  victim.PartyID,
			Damage:   victim.Damage,
			Events:   eventCount,
			Reason:   "participant_cap",
		})
	}
}

func (t *killTarget) qualifiedParticipants(threshold int64) []*participantState {
	qualified := make([]*participantState, 0, len(t.Participants))
	for _, participant := range t.Participants {
		if participant.Damage > 0 && participant.Damage >= threshold {
			qualified = append(qualified, participant)
		}
	}
	return qualified
}

func (t *killTarget) qualifiedDamage(threshold int64) int64 {
	var total int64
	for _, participant := range t.qualifiedParticipants(threshold) {
		total += participant.Damage
	}
	return total
}

func (t *killTarget) hasEvictableEvent() bool {
	for _, event := range t.Events {
		if event.SourceID != t.FirstMarker {
			return true
		}
	}
	return false
}

func (t *killTarget) lowestEvictableParticipant() string {
	var victim *participantState
	for _, participant := range t.Participants {
		if !t.hasEvictableEventFrom(participant.PlayerID) {
			continue
		}
		if victim == nil || participant.Damage < victim.Damage ||
			(participant.Damage == victim.Damage && participant.PlayerID > victim.PlayerID) {
			victim = participant
		}
	}
	if victim == nil {
		return ""
	}
	return victim.PlayerID
}

func (t *killTarget) hasEvictableEventFrom(playerID string) bool {
	if playerID == t.FirstMarker {
		return false
	}
	for _, event := range t.Events {
		if event.SourceID == playerID {
			return true
		}
	}
	return false
}

func (t *killTarget) removeEarliestEvent(playerID string) bool {
	earliest := -1
	for i, event := range t.Events {
		if event.SourceID != playerID || event.SourceID == t.FirstMarker {
			continue
		}
		if earliest == -1 || event.Tick < t.Events[earliest].Tick {
			earliest = i
		}
	}
	if earliest == -1 {
		return false
	}

	event := t.Events[earliest]
	t.Events = append(t.Events[:earliest], t.Events[earliest+1:]...)
	if participant, ok := t.Participants[playerID]; ok {
		participant.Damage -= event.Amount
		if participant.Damage <= 0 {
			delete(t.Participants, playerID)
		}
	}
	return true
}

func (t *killTarget) removeParticipant(playerID string) int {
	remaining := t.Events[:0]
	removed := 0
	for _, event := range t.Events {
		if event.SourceID == playerID {
			removed++
			continue
		}
		remaining = append(remaining, event)
	}
	t.Events = remaining
	delete(t.Participants, playerID)
	return removed
}

func (t *killTarget) firstDamageTick(playerID string) (int64, bool) {
	found := false
	var earliest int64
	for _, event := range t.Events {
		if event.SourceID == playerID {
			if !found || event.Tick < earliest {
				earliest = event.Tick
				found = true
			}
		}
	}
	return earliest, found
}

func (a *KillCreditArbiter) buildCredit(target *killTarget, tick int64) (KillCredit, bool) {
	qualified := target.qualifiedParticipants(a.threshold())
	total := int64(0)
	for _, participant := range qualified {
		total += participant.Damage
	}
	if total <= 0 {
		return KillCredit{}, false
	}

	members := make([]CreditEntry, 0, len(qualified))
	for _, participant := range qualified {
		members = append(members, CreditEntry{
			PlayerID:  participant.PlayerID,
			PartyID:   participant.PartyID,
			Damage:    participant.Damage,
			Share:     float64(participant.Damage) / float64(total),
			FirstMark: target.FirstMarker == participant.PlayerID,
		})
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].Damage != members[j].Damage {
			return members[i].Damage > members[j].Damage
		}
		return members[i].PlayerID < members[j].PlayerID
	})

	teams := a.buildTeams(target, qualified)
	return KillCredit{
		TargetID:    target.TargetID,
		Generation:  target.Generation,
		FirstMarker: target.FirstMarker,
		Teams:       teams,
		Members:     members,
		TotalDamage: total,
		ResolvedAt:  tick,
	}, true
}

type teamMember struct {
	playerID string
	partyID  string
	damage   int64
	tick     int64
}

func (a *KillCreditArbiter) buildTeams(target *killTarget, qualified []*participantState) []TeamCredit {
	ordered := make([]teamMember, 0, len(qualified))
	for _, participant := range qualified {
		tick, ok := target.firstDamageTick(participant.PlayerID)
		if !ok {
			tick = target.RegisteredTick
		}
		ordered = append(ordered, teamMember{
			playerID: participant.PlayerID,
			partyID:  participant.PartyID,
			damage:   participant.Damage,
			tick:     tick,
		})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].tick != ordered[j].tick {
			return ordered[i].tick < ordered[j].tick
		}
		return ordered[i].playerID < ordered[j].playerID
	})

	window := a.mergeWindow()
	teams := make([]TeamCredit, 0)
	for len(ordered) > 0 {
		start := ordered[0].tick
		cut := 0
		for cut < len(ordered) && ordered[cut].tick-start <= window {
			cut++
		}
		if cut == 0 {
			cut = 1
		}
		team := makeTeamCredit(ordered[:cut])
		teams = append(teams, team)
		ordered = ordered[cut:]
	}
	return teams
}

func makeTeamCredit(members []teamMember) TeamCredit {
	team := TeamCredit{
		Parties: make([]string, 0, len(members)),
		Members: make([]string, 0, len(members)),
	}
	parties := make(map[string]struct{}, len(members))
	for _, member := range members {
		team.Members = append(team.Members, member.playerID)
		if _, ok := parties[member.partyID]; !ok {
			parties[member.partyID] = struct{}{}
			team.Parties = append(team.Parties, member.partyID)
		}
		team.Damage += member.damage
	}
	sort.Strings(team.Members)
	sort.Strings(team.Parties)
	return team
}

func cloneKillCredit(credit KillCredit) KillCredit {
	cloned := credit
	cloned.Members = make([]CreditEntry, len(credit.Members))
	copy(cloned.Members, credit.Members)
	cloned.Teams = make([]TeamCredit, len(credit.Teams))
	for i, team := range credit.Teams {
		cloned.Teams[i] = team
		cloned.Teams[i].Parties = make([]string, len(team.Parties))
		copy(cloned.Teams[i].Parties, team.Parties)
		cloned.Teams[i].Members = make([]string, len(team.Members))
		copy(cloned.Teams[i].Members, team.Members)
	}
	return cloned
}

func cloneKillTarget(target killTarget) *killTarget {
	cloned := target
	cloned.Participants = make(map[string]*participantState, len(target.Participants))
	for id, participant := range target.Participants {
		copy := *participant
		cloned.Participants[id] = &copy
	}
	cloned.Events = make([]damageEventState, len(target.Events))
	copy(cloned.Events, target.Events)
	cloned.Evicted = append([]evictionSummary(nil), target.Evicted...)
	if target.Resolved != nil {
		credit := cloneKillCredit(*target.Resolved)
		cloned.Resolved = &credit
	}
	return &cloned
}

func validSnapshotTarget(target *killTarget) bool {
	if target == nil || strings.TrimSpace(target.TargetID) == "" || target.Generation < 1 {
		return false
	}
	if target.Participants == nil {
		target.Participants = make(map[string]*participantState)
	}
	if target.Events == nil {
		target.Events = make([]damageEventState, 0)
	}
	if target.OverflowEventCount < 0 || target.LateDamage < 0 || target.LateEventCount < 0 {
		return false
	}

	eventDamage := make(map[string]int64, len(target.Participants))
	for id, participant := range target.Participants {
		if participant == nil || id != participant.PlayerID ||
			strings.TrimSpace(participant.PlayerID) == "" ||
			strings.TrimSpace(participant.PartyID) == "" ||
			participant.Damage <= 0 {
			return false
		}
	}
	for _, event := range target.Events {
		if strings.TrimSpace(event.SourceID) == "" ||
			strings.TrimSpace(event.PartyID) == "" || event.Amount <= 0 {
			return false
		}
		participant, ok := target.Participants[event.SourceID]
		if !ok {
			return false
		}
		eventDamage[event.SourceID] += event.Amount
		if eventDamage[event.SourceID] > participant.Damage {
			return false
		}
	}
	for id, participant := range target.Participants {
		if eventDamage[id] != participant.Damage {
			return false
		}
	}
	for _, eviction := range target.Evicted {
		if strings.TrimSpace(eviction.PlayerID) == "" ||
			strings.TrimSpace(eviction.PartyID) == "" || eviction.Damage <= 0 ||
			eviction.Events < 0 {
			return false
		}
	}
	if target.Resolved != nil {
		if target.Resolved.TargetID != target.TargetID ||
			target.Resolved.Generation != target.Generation ||
			target.Resolved.TotalDamage < 0 {
			return false
		}
	}
	return true
}
