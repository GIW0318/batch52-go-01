package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidEncounter  = errors.New("invalid encounter id")
	ErrNoMembers         = errors.New("encounter has no members")
	ErrInvalidMember     = errors.New("invalid member")
	ErrDuplicateMember   = errors.New("duplicate member id")
	ErrMemberLimit       = errors.New("member limit reached")
	ErrNoEncounter       = errors.New("no active encounter")
	ErrEncounterClosed   = errors.New("encounter is already finished")
	ErrEncounterMismatch = errors.New("encounter id mismatch")
	ErrInvalidSeq        = errors.New("event sequence must be positive")
	ErrInvalidAmount     = errors.New("invalid event amount")
	ErrUnknownPlayer     = errors.New("unknown player id")
	ErrUnknownOwner      = errors.New("pet has no attributed owner")
	ErrNotPet            = errors.New("member is not a pet")
	ErrEventLimit        = errors.New("event limit reached")
	ErrInvalidSegment    = errors.New("invalid segment name")
	ErrDuplicateSegment  = errors.New("segment name already used")
	ErrSegmentLimit      = errors.New("segment limit reached")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Member is one participant declared when the encounter starts.
type Member struct {
	ID   string
	Name string
	Pet  bool
}

// Metric is the running scoreboard of one player.
type Metric struct {
	Damage          int64
	Overkill        int64
	DamageTaken     int64
	Healing         int64
	Overheal        int64
	HealingReceived int64
	Absorbed        int64
	Hits            int
	Heals           int
	Absorbs         int
}

// HitEvent is one damage event. DotID marks a damage-over-time tick and pins
// the tick to the segment where the effect started.
type HitEvent struct {
	Seq      int64
	SourceID string
	TargetID string
	Amount   int64
	Overkill int64
	DotID    string
}

// HealEvent is one healing event; Overheal is the truncated part.
type HealEvent struct {
	Seq      int64
	SourceID string
	TargetID string
	Amount   int64
	Overheal int64
}

// AbsorbEvent is one shield absorption event.
type AbsorbEvent struct {
	Seq      int64
	ShieldID string
	SourceID string
	TargetID string
	Amount   int64
}

// SegmentReport is the closed snapshot of one combat stage.
type SegmentReport struct {
	Name    string
	Metrics map[string]Metric
	Total   Metric
}

// Report is the finished encounter summary.
type Report struct {
	EncounterID string
	Segments    []SegmentReport
	Players     map[string]Metric
	Pets        map[string]string
	Finished    bool
}

// AggregatorConfig bounds one encounter.
type AggregatorConfig struct {
	MaxMembers  int
	MaxEvents   int
	MaxSegments int
}

// CombatMetricAggregator aggregates damage, healing and absorption per player.
type CombatMetricAggregator struct {
	cfg AggregatorConfig
}

func NewCombatMetricAggregator(cfg AggregatorConfig) *CombatMetricAggregator {
	return &CombatMetricAggregator{cfg: cfg}
}

func (a *CombatMetricAggregator) Begin(encounterID string, members []Member) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Hit(ev HitEvent) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Heal(ev HealEvent) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Absorb(ev AbsorbEvent) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Attribute(petID, ownerID string) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Segment(name string) (SegmentReport, error) {
	return SegmentReport{}, errNotImplemented
}

func (a *CombatMetricAggregator) Total(playerID string) (Metric, error) {
	return Metric{}, errNotImplemented
}

func (a *CombatMetricAggregator) Merge(other *CombatMetricAggregator) error {
	return errNotImplemented
}

func (a *CombatMetricAggregator) Finish() (Report, error) {
	return Report{}, errNotImplemented
}

func (a *CombatMetricAggregator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *CombatMetricAggregator) Restore(data []byte) error {
	return errNotImplemented
}
