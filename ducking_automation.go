package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig     = errors.New("invalid ducking config")
	ErrInvalidRule       = errors.New("invalid duck rule")
	ErrRuleExists        = errors.New("duck rule already exists")
	ErrRuleNotFound      = errors.New("duck rule not found")
	ErrRuleLimit         = errors.New("duck rule limit reached for target bus")
	ErrInvalidLevel      = errors.New("invalid sidechain level")
	ErrInvalidTick       = errors.New("invalid tick duration")
	ErrInvalidAutomation = errors.New("invalid automation curve")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// DuckingConfig is fixed at construction time.
type DuckingConfig struct {
	Threshold         float64
	MaxRulesPerTarget int
}

// DuckRule links one sidechain source to one target bus.
type DuckRule struct {
	ID        string
	Target    string
	Source    string
	Depth     float64
	AttackMs  int
	ReleaseMs int
	Priority  int
}

// RuleState is the live envelope of a single rule.
type RuleState struct {
	ID        string
	Envelope  float64
	Gain      float64
	Triggered bool
	Preempted bool
}

// AutomationPoint is one breakpoint of a manual gain curve.
type AutomationPoint struct {
	AtMs int64
	Gain float64
}

// DuckingStats aggregates one target bus.
type DuckingStats struct {
	Ticks     int
	ElapsedMs int64
	Rules     int
	Active    int
	Preempted int
	Ducks     int
	Gain      float64
}

type DuckingAutomation struct {
	cfg DuckingConfig
}

func NewDuckingAutomation(cfg DuckingConfig) (*DuckingAutomation, error) {
	return nil, errNotImplemented
}

func (d *DuckingAutomation) AddRule(rule DuckRule) error {
	return errNotImplemented
}

func (d *DuckingAutomation) RemoveRule(id string) error {
	return errNotImplemented
}

func (d *DuckingAutomation) PushLevel(source string, level float64) error {
	return errNotImplemented
}

func (d *DuckingAutomation) Tick(dtMs int) error {
	return errNotImplemented
}

func (d *DuckingAutomation) SetAutomation(target string, points []AutomationPoint) error {
	return errNotImplemented
}

func (d *DuckingAutomation) GainAt(target string) float64 {
	return 0
}

func (d *DuckingAutomation) ActiveDucks(target string) int {
	return 0
}

func (d *DuckingAutomation) RuleState(id string) (RuleState, bool) {
	return RuleState{}, false
}

func (d *DuckingAutomation) Stats(target string) DuckingStats {
	return DuckingStats{}
}

func (d *DuckingAutomation) NowMs() int64 {
	return 0
}

func (d *DuckingAutomation) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (d *DuckingAutomation) Restore(data []byte) error {
	return errNotImplemented
}
