package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant    = errors.New("tenant must not be blank")
	ErrInvalidReport    = errors.New("report fingerprint and title must not be blank")
	ErrCaseNotFound     = errors.New("case is not known")
	ErrInvalidTriage    = errors.New("triage request is invalid")
	ErrInvalidStage     = errors.New("stage name is not supported")
	ErrCaseClosed       = errors.New("case is already closed")
	ErrInvalidReason    = errors.New("reason must not be blank")
	ErrAlreadyPaused    = errors.New("case is already paused")
	ErrNotPaused        = errors.New("case is not paused")
	ErrDuplicateRef     = errors.New("reference already linked to the case")
	ErrInvalidRef       = errors.New("reference name and kind must not be blank")
	ErrMergeSelf        = errors.New("case cannot be merged with itself")
	ErrTenantMismatch   = errors.New("cases belong to different tenants")
	ErrAlreadyMerged    = errors.New("secondary case is already merged")
	ErrInvalidSplit     = errors.New("split request is invalid")
	ErrUnknownRef       = errors.New("reference does not belong to the case")
	ErrRefNotSplittable = errors.New("reference was inherited by a merge and stays with the primary case")
	ErrCaseQuota        = errors.New("tenant case quota exceeded")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Level is the triage severity of a case.
type Level string

const (
	LevelLow      Level = "low"
	LevelMedium   Level = "medium"
	LevelHigh     Level = "high"
	LevelCritical Level = "critical"
)

// Stages of the case lifecycle, in the only allowed order.
const (
	StageAccepted = "accepted"
	StageTriaged  = "triaged"
	StageHandling = "handling"
	StageReview   = "review"
	StageClosed   = "closed"
)

// Timeline event kinds.
const (
	EventOpened   = "opened"
	EventTriaged  = "triaged"
	EventLinked   = "linked"
	EventMerged   = "merged"
	EventSplit    = "split"
	EventAdvanced = "advanced"
	EventPaused   = "paused"
	EventResumed  = "resumed"
	EventClosed   = "closed"
)

const (
	snapshotVersion = 1
	maxRefsPerSplit = 1000
)

// LedgerConfig carries the SLA budget per severity and the tenant case ceiling.
type LedgerConfig struct {
	SLAs              map[Level]time.Duration
	MaxCasesPerTenant int
}

// Report is one inbound security report.
type Report struct {
	Source      string
	Fingerprint string
	Title       string
	Detail      string
}

// Ref is an external object attached to a case.
type Ref struct {
	Name string
	Kind string
	Seq  int64
}

// Case is the durable case record.
type Case struct {
	ID          string
	Tenant      string
	Title       string
	Fingerprint string
	Level       Level
	Owner       string
	Stage       string
	OpenedAt    time.Time
	TriagedAt   time.Time
	DueAt       time.Time
	Paused      bool
	MergedInto  string
	Refs        []Ref
}

// Event is one timeline entry.
type Event struct {
	Seq    int64
	CaseID string
	Kind   string
	Actor  string
	Detail string
	At     time.Time
}

// StageError reports the current stage when a requested stage is out of order.
type StageError struct {
	Current   string
	Requested string
}

func (e *StageError) Error() string {
	return "case in stage " + e.Current + " cannot move to " + e.Requested
}

type caseState struct {
	data          Case
	refSplittable []bool
	pausedAt      time.Time
}

type IncidentCaseLedger struct {
	mu           sync.Mutex
	cfg          LedgerConfig
	now          time.Time
	nextCase     int64
	nextEvent    int64
	nextRef      int64
	cases        map[string]*caseState
	order        []string
	timelines    map[string][]Event
	fingerprints map[string]string
}

type snapshotCase struct {
	Case          Case      `json:"case"`
	RefSplittable []bool    `json:"ref_splittable"`
	PausedAt      time.Time `json:"paused_at"`
}

type ledgerSnapshot struct {
	Version   int                `json:"version"`
	NextCase  int64              `json:"next_case"`
	NextEvent int64              `json:"next_event"`
	NextRef   int64              `json:"next_ref"`
	Order     []string           `json:"order"`
	Cases     []snapshotCase     `json:"cases"`
	Timelines map[string][]Event `json:"timelines"`
}

func NewIncidentCaseLedger(cfg LedgerConfig) *IncidentCaseLedger {
	return &IncidentCaseLedger{
		cfg:          cfg,
		nextCase:     1,
		nextEvent:    1,
		nextRef:      1,
		cases:        make(map[string]*caseState),
		timelines:    make(map[string][]Event),
		fingerprints: make(map[string]string),
	}
}

func (l *IncidentCaseLedger) SetNow(now time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

func (l *IncidentCaseLedger) Open(tenant string, report Report) (Case, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return Case{}, ErrInvalidTenant
	}
	fingerprint := strings.TrimSpace(report.Fingerprint)
	title := strings.TrimSpace(report.Title)
	if fingerprint == "" || title == "" {
		return Case{}, ErrInvalidReport
	}
	source := strings.TrimSpace(report.Source)

	l.mu.Lock()
	defer l.mu.Unlock()

	key := fingerprintKey(tenant, fingerprint)
	if id, ok := l.fingerprints[key]; ok {
		st := l.cases[id]
		if st != nil {
			st = l.rootLocked(st)
			l.appendEventLocked(st, EventOpened, source, "duplicate report")
			return copyCase(st.data), nil
		}
		delete(l.fingerprints, key)
	}
	if l.cfg.MaxCasesPerTenant > 0 && l.caseCountLocked(tenant) >= l.cfg.MaxCasesPerTenant {
		return Case{}, ErrCaseQuota
	}

	id := l.newCaseIDLocked()
	st := &caseState{data: Case{
		ID:          id,
		Tenant:      tenant,
		Title:       title,
		Fingerprint: fingerprint,
		Stage:       StageAccepted,
		OpenedAt:    l.now,
	}}
	l.cases[id] = st
	l.order = append(l.order, id)
	l.fingerprints[key] = id
	l.appendEventLocked(st, EventOpened, source, "")
	return copyCase(st.data), nil
}

func (l *IncidentCaseLedger) Triage(caseID string, level Level, owner string) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return Case{}, err
	}
	if st.data.Stage == StageClosed {
		return Case{}, ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return Case{}, ErrAlreadyMerged
	}
	owner = strings.TrimSpace(owner)
	if !validLevel(level) || owner == "" {
		return Case{}, ErrInvalidTriage
	}
	if st.data.Stage != StageAccepted {
		return Case{}, &StageError{Current: st.data.Stage, Requested: StageTriaged}
	}

	st.data.Level = level
	st.data.Owner = owner
	st.data.Stage = StageTriaged
	st.data.TriagedAt = l.now
	st.data.DueAt = l.now.Add(l.cfg.SLAs[level])
	if st.data.Paused {
		st.pausedAt = l.now
	}
	l.appendEventLocked(st, EventTriaged, owner, string(level))
	return copyCase(st.data), nil
}

func (l *IncidentCaseLedger) Link(caseID, ref string, kind string) error {
	ref = strings.TrimSpace(ref)
	kind = strings.TrimSpace(kind)
	if ref == "" || kind == "" {
		return ErrInvalidRef
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return err
	}
	if st.data.Stage == StageClosed {
		return ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return ErrAlreadyMerged
	}
	for _, existing := range st.data.Refs {
		if existing.Name == ref {
			return ErrDuplicateRef
		}
	}
	st.data.Refs = append(st.data.Refs, Ref{Name: ref, Kind: kind, Seq: l.nextRef})
	l.nextRef++
	st.refSplittable = append(st.refSplittable, true)
	l.appendEventLocked(st, EventLinked, "", ref)
	return nil
}

func (l *IncidentCaseLedger) Merge(primary, secondary string) (Case, error) {
	if primary == secondary {
		return Case{}, ErrMergeSelf
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	primaryState, err := l.caseLocked(primary)
	if err != nil {
		return Case{}, err
	}
	secondaryState, err := l.caseLocked(secondary)
	if err != nil {
		return Case{}, err
	}
	if secondaryState.data.MergedInto != "" || primaryState.data.MergedInto != "" {
		return Case{}, ErrAlreadyMerged
	}
	if primaryState.data.Tenant != secondaryState.data.Tenant {
		return Case{}, ErrTenantMismatch
	}
	if primaryState.data.Stage == StageClosed || secondaryState.data.Stage == StageClosed {
		return Case{}, ErrCaseClosed
	}

	for i := range primaryState.refSplittable {
		primaryState.refSplittable[i] = false
	}
	for _, ref := range secondaryState.data.Refs {
		primaryState.data.Refs = append(primaryState.data.Refs, ref)
		primaryState.refSplittable = append(primaryState.refSplittable, false)
	}

	secondaryEvents := l.timelines[secondary]
	for i := range secondaryEvents {
		secondaryEvents[i].CaseID = primary
	}
	l.timelines[primary] = append(l.timelines[primary], secondaryEvents...)
	delete(l.timelines, secondary)

	secondaryState.data.Refs = nil
	secondaryState.refSplittable = nil
	secondaryState.data.MergedInto = primary

	l.appendEventLocked(primaryState, EventMerged, "", secondary)
	l.appendEventLocked(secondaryState, EventMerged, "", primary)
	return copyCase(primaryState.data), nil
}

func (l *IncidentCaseLedger) Split(caseID string, refs []string) ([]Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 || len(refs) > maxRefsPerSplit {
		return nil, ErrInvalidSplit
	}
	if st.data.Stage == StageClosed {
		return nil, ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return nil, ErrAlreadyMerged
	}

	requested := make(map[string]struct{}, len(refs))
	for _, name := range refs {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, ErrInvalidSplit
		}
		if _, exists := requested[name]; exists {
			return nil, ErrInvalidSplit
		}
		requested[name] = struct{}{}
		found := false
		for i, ref := range st.data.Refs {
			if ref.Name != name {
				continue
			}
			found = true
			if !st.refSplittable[i] {
				return nil, ErrRefNotSplittable
			}
			break
		}
		if !found {
			return nil, ErrUnknownRef
		}
	}
	if l.cfg.MaxCasesPerTenant > 0 && l.caseCountLocked(st.data.Tenant) >= l.cfg.MaxCasesPerTenant {
		return nil, ErrCaseQuota
	}

	keptRefs := make([]Ref, 0, len(st.data.Refs))
	keptSplittable := make([]bool, 0, len(st.data.Refs))
	movedRefs := make([]Ref, 0, len(requested))
	movedSplittable := make([]bool, 0, len(requested))
	for i, ref := range st.data.Refs {
		if _, ok := requested[ref.Name]; ok {
			movedRefs = append(movedRefs, ref)
			movedSplittable = append(movedSplittable, st.refSplittable[i])
		} else {
			keptRefs = append(keptRefs, ref)
			keptSplittable = append(keptSplittable, st.refSplittable[i])
		}
	}

	splitID := l.newCaseIDLocked()
	splitData := copyCase(st.data)
	splitData.ID = splitID
	splitData.MergedInto = ""
	splitData.Refs = movedRefs
	splitState := &caseState{
		data:          splitData,
		refSplittable: movedSplittable,
		pausedAt:      st.pausedAt,
	}
	st.data.Refs = keptRefs
	st.refSplittable = keptSplittable
	l.cases[splitID] = splitState
	l.order = append(l.order, splitID)

	l.appendEventLocked(st, EventSplit, "", strings.Join(refs, ","))
	l.appendEventLocked(splitState, EventSplit, "", caseID)
	return []Case{copyCase(st.data), copyCase(splitState.data)}, nil
}

func (l *IncidentCaseLedger) Advance(caseID, stage string) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return Case{}, err
	}
	if st.data.Stage == StageClosed {
		return Case{}, ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return Case{}, ErrAlreadyMerged
	}
	if stage != StageHandling && stage != StageReview && stage != StageClosed {
		return Case{}, ErrInvalidStage
	}
	if stageRank(stage) != stageRank(st.data.Stage)+1 {
		return Case{}, &StageError{Current: st.data.Stage, Requested: stage}
	}

	st.data.Stage = stage
	if stage == StageClosed {
		l.appendEventLocked(st, EventClosed, "", "")
	} else {
		l.appendEventLocked(st, EventAdvanced, "", stage)
	}
	return copyCase(st.data), nil
}

func (l *IncidentCaseLedger) Pause(caseID, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return err
	}
	if st.data.Stage == StageClosed {
		return ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return ErrAlreadyMerged
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrInvalidReason
	}
	if st.data.Paused {
		return ErrAlreadyPaused
	}

	st.data.Paused = true
	st.pausedAt = l.now
	l.appendEventLocked(st, EventPaused, "", reason)
	return nil
}

func (l *IncidentCaseLedger) Resume(caseID string) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return Case{}, err
	}
	if st.data.Stage == StageClosed {
		return Case{}, ErrCaseClosed
	}
	if st.data.MergedInto != "" {
		return Case{}, ErrAlreadyMerged
	}
	if !st.data.Paused {
		return Case{}, ErrNotPaused
	}

	if !st.data.DueAt.IsZero() {
		if elapsed := l.now.Sub(st.pausedAt); elapsed > 0 {
			st.data.DueAt = st.data.DueAt.Add(elapsed)
		}
	}
	st.data.Paused = false
	st.pausedAt = time.Time{}
	l.appendEventLocked(st, EventResumed, "", "")
	return copyCase(st.data), nil
}

func (l *IncidentCaseLedger) Due(now time.Time) ([]Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	due := make([]Case, 0)
	for _, id := range l.order {
		st := l.cases[id]
		if st == nil {
			continue
		}
		c := st.data
		if c.MergedInto != "" || c.Level == "" || c.Stage == StageClosed || c.Paused || c.DueAt.IsZero() {
			continue
		}
		if c.DueAt.After(now) {
			continue
		}
		due = append(due, copyCase(c))
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].DueAt.Equal(due[j].DueAt) {
			return due[i].ID < due[j].ID
		}
		return due[i].DueAt.Before(due[j].DueAt)
	})
	return due, nil
}

func (l *IncidentCaseLedger) Timeline(caseID string) ([]Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, err := l.caseLocked(caseID); err != nil {
		return nil, err
	}
	events := copyEvents(l.timelines[caseID])
	sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })
	return events, nil
}

func (l *IncidentCaseLedger) Lookup(caseID string) (Case, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, err := l.caseLocked(caseID)
	if err != nil {
		return Case{}, err
	}
	return copyCase(st.data), nil
}

func (l *IncidentCaseLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := ledgerSnapshot{
		Version:   snapshotVersion,
		NextCase:  l.nextCase,
		NextEvent: l.nextEvent,
		NextRef:   l.nextRef,
		Order:     append([]string(nil), l.order...),
		Timelines: make(map[string][]Event, len(l.timelines)),
		Cases:     make([]snapshotCase, 0, len(l.order)),
	}
	for _, id := range l.order {
		st := l.cases[id]
		snap.Cases = append(snap.Cases, snapshotCase{
			Case:          copyCase(st.data),
			RefSplittable: append([]bool(nil), st.refSplittable...),
			PausedAt:      st.pausedAt,
		})
		snap.Timelines[id] = copyEvents(l.timelines[id])
	}
	return json.Marshal(snap)
}

func (l *IncidentCaseLedger) Restore(data []byte) error {
	var snap ledgerSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion || snap.NextCase <= 0 || snap.NextEvent <= 0 || snap.NextRef <= 0 {
		return ErrBadSnapshot
	}
	if len(snap.Order) != len(snap.Cases) {
		return ErrBadSnapshot
	}

	cases := make(map[string]*caseState, len(snap.Cases))
	order := make([]string, 0, len(snap.Cases))
	seen := make(map[string]struct{}, len(snap.Cases))
	var maxCaseID int64
	var maxRefSeq int64
	for _, sc := range snap.Cases {
		c := sc.Case
		if c.ID == "" || c.Tenant == "" || c.Title == "" || c.Fingerprint == "" || !validStage(c.Stage) {
			return ErrBadSnapshot
		}
		if _, exists := seen[c.ID]; exists {
			return ErrBadSnapshot
		}
		seen[c.ID] = struct{}{}
		if c.Level != "" && !validLevel(c.Level) {
			return ErrBadSnapshot
		}
		if len(c.Refs) != len(sc.RefSplittable) {
			return ErrBadSnapshot
		}
		for _, ref := range c.Refs {
			if ref.Name == "" || ref.Kind == "" || ref.Seq <= 0 {
				return ErrBadSnapshot
			}
			if ref.Seq > maxRefSeq {
				maxRefSeq = ref.Seq
			}
		}
		if n, ok := parseCaseNumber(c.ID); ok && n > maxCaseID {
			maxCaseID = n
		}
		cases[c.ID] = &caseState{
			data:          copyCase(c),
			refSplittable: append([]bool(nil), sc.RefSplittable...),
			pausedAt:      sc.PausedAt,
		}
		order = append(order, c.ID)
	}
	if len(snap.Order) != len(cases) {
		return ErrBadSnapshot
	}
	for i, id := range snap.Order {
		if id != order[i] {
			return ErrBadSnapshot
		}
	}
	if snap.NextCase <= maxCaseID || snap.NextRef <= maxRefSeq {
		return ErrBadSnapshot
	}

	for _, st := range cases {
		if st.data.MergedInto != "" {
			if st.data.MergedInto == st.data.ID {
				return ErrBadSnapshot
			}
			if _, ok := cases[st.data.MergedInto]; !ok {
				return ErrBadSnapshot
			}
		}
	}
	if snapshotHasMergeCycle(cases) {
		return ErrBadSnapshot
	}

	timelines := make(map[string][]Event, len(cases))
	var maxEventSeq int64
	seenEvents := make(map[int64]struct{})
	for id := range cases {
		timelines[id] = nil
	}
	for id, events := range snap.Timelines {
		if _, ok := cases[id]; !ok {
			return ErrBadSnapshot
		}
		for _, event := range events {
			if event.Seq <= 0 || event.CaseID != id || !validEventKind(event.Kind) {
				return ErrBadSnapshot
			}
			if _, exists := seenEvents[event.Seq]; exists {
				return ErrBadSnapshot
			}
			seenEvents[event.Seq] = struct{}{}
			if event.Seq > maxEventSeq {
				maxEventSeq = event.Seq
			}
		}
		timelines[id] = copyEvents(events)
		sort.SliceStable(timelines[id], func(i, j int) bool {
			return timelines[id][i].Seq < timelines[id][j].Seq
		})
	}
	if snap.NextEvent <= maxEventSeq {
		return ErrBadSnapshot
	}

	fingerprints := make(map[string]string, len(cases))
	for _, id := range order {
		c := cases[id].data
		key := fingerprintKey(c.Tenant, c.Fingerprint)
		if _, exists := fingerprints[key]; !exists {
			fingerprints[key] = id
		}
	}

	l.mu.Lock()
	l.cases = cases
	l.order = order
	l.timelines = timelines
	l.fingerprints = fingerprints
	l.nextCase = snap.NextCase
	l.nextEvent = snap.NextEvent
	l.nextRef = snap.NextRef
	l.mu.Unlock()
	return nil
}

func (l *IncidentCaseLedger) caseLocked(caseID string) (*caseState, error) {
	st, ok := l.cases[caseID]
	if !ok {
		return nil, ErrCaseNotFound
	}
	return st, nil
}

func (l *IncidentCaseLedger) rootLocked(st *caseState) *caseState {
	seen := make(map[string]struct{})
	for st != nil && st.data.MergedInto != "" {
		if _, exists := seen[st.data.ID]; exists {
			break
		}
		seen[st.data.ID] = struct{}{}
		next := l.cases[st.data.MergedInto]
		if next == nil {
			break
		}
		st = next
	}
	return st
}

func (l *IncidentCaseLedger) appendEventLocked(st *caseState, kind, actor, detail string) {
	event := Event{
		Seq:    l.nextEvent,
		CaseID: st.data.ID,
		Kind:   kind,
		Actor:  actor,
		Detail: detail,
		At:     l.now,
	}
	l.nextEvent++
	l.timelines[st.data.ID] = append(l.timelines[st.data.ID], event)
}

func (l *IncidentCaseLedger) newCaseIDLocked() string {
	id := fmt.Sprintf("case-%d", l.nextCase)
	l.nextCase++
	return id
}

func (l *IncidentCaseLedger) caseCountLocked(tenant string) int {
	count := 0
	for _, id := range l.order {
		if st := l.cases[id]; st != nil && st.data.Tenant == tenant {
			count++
		}
	}
	return count
}

func copyCase(c Case) Case {
	c.Refs = append([]Ref(nil), c.Refs...)
	return c
}

func copyEvents(events []Event) []Event {
	return append([]Event(nil), events...)
}

func fingerprintKey(tenant, fingerprint string) string {
	return tenant + "\x00" + fingerprint
}

func validLevel(level Level) bool {
	switch level {
	case LevelLow, LevelMedium, LevelHigh, LevelCritical:
		return true
	default:
		return false
	}
}

func validStage(stage string) bool {
	switch stage {
	case StageAccepted, StageTriaged, StageHandling, StageReview, StageClosed:
		return true
	default:
		return false
	}
}

func validEventKind(kind string) bool {
	switch kind {
	case EventOpened, EventTriaged, EventLinked, EventMerged, EventSplit, EventAdvanced, EventPaused, EventResumed, EventClosed:
		return true
	default:
		return false
	}
}

func stageRank(stage string) int {
	switch stage {
	case StageAccepted:
		return 0
	case StageTriaged:
		return 1
	case StageHandling:
		return 2
	case StageReview:
		return 3
	case StageClosed:
		return 4
	default:
		return -1
	}
}

func parseCaseNumber(id string) (int64, bool) {
	if !strings.HasPrefix(id, "case-") {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "case-"), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func snapshotHasMergeCycle(cases map[string]*caseState) bool {
	for id := range cases {
		seen := make(map[string]struct{})
		current := id
		for current != "" {
			if _, exists := seen[current]; exists {
				return true
			}
			seen[current] = struct{}{}
			st := cases[current]
			if st == nil {
				return true
			}
			current = st.data.MergedInto
		}
	}
	return false
}
