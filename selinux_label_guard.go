package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPath    = errors.New("path is not absolute or not clean")
	ErrInvalidRule    = errors.New("policy rule is malformed")
	ErrDuplicateRule  = errors.New("duplicate rule id")
	ErrBadPattern     = errors.New("rule pattern does not compile")
	ErrNoPolicy       = errors.New("no policy generation loaded")
	ErrStalePlan      = errors.New("plan belongs to a retired policy generation")
	ErrPlanTooLarge   = errors.New("plan exceeds the confirmation batch limit")
	ErrInvalidWorkers = errors.New("relabel worker count out of range")
	ErrApplyFailed    = errors.New("relabel transaction failed")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
	ErrUnknownMount   = errors.New("mount point has no tracked files")
)

// Skip reasons reported by Plan for entries that must not be relabelled.
const (
	SkipUnchanged      = "unchanged"
	SkipNoRule         = "no_rule"
	SkipMountOverride  = "mount_override"
	SkipDuplicateInode = "duplicate_inode"
)

// Context is one security context in user:role:type:level form.
type Context struct {
	User  string
	Role  string
	Type  string
	Level string
}

func (c Context) String() string {
	return ""
}

// PathRule maps a path prefix (plus an optional pattern) to a context.
type PathRule struct {
	ID       string
	Prefix   string
	Pattern  string
	Context  Context
	Priority int
}

// RuleHit describes why Resolve produced a context.
type RuleHit struct {
	Matched     bool
	RuleID      string
	Priority    int
	Specificity int
}

// FileState is one tracked file with its current on-disk context.
type FileState struct {
	Path    string
	Inode   uint64
	Mount   string
	Context Context
}

// PlanItem is one file that the plan wants to relabel.
type PlanItem struct {
	Path   string
	Inode  uint64
	Mount  string
	From   Context
	To     Context
	RuleID string
}

// SkipItem records a file that the plan deliberately leaves alone.
type SkipItem struct {
	Path   string
	Inode  uint64
	Reason string
}

// RelabelPlan is a generation-bound batch of relabel work.
type RelabelPlan struct {
	Generation int64
	Items      []PlanItem
	Skips      []SkipItem
}

// Labeler applies and reverts security contexts.
type Labeler interface {
	Relabel(path string, to Context) error
	Restore(path string, from Context) error
}

// ApplyReport summarises one all-or-nothing batch.
type ApplyReport struct {
	Generation int64
	Applied    []string
	RolledBack int
}

// RelabelReport summarises one mount-wide relabel pass.
type RelabelReport struct {
	Generation int64
	Relabeled  int
	Skipped    int
}

// GuardStats exposes the guard ledger.
type GuardStats struct {
	Generation int64
	Rules      int
	Tracked    int
	Watermark  int64
	Plans      int
	Applied    int
}

// GuardOptions bounds one plan and one relabel pass.
type GuardOptions struct {
	MaxPlanEntries    int
	MaxRelabelWorkers int
}

// SelinuxLabelGuard derives contexts and drives relabel batches.
type SelinuxLabelGuard struct {
	opts GuardOptions
}

func NewSelinuxLabelGuard(opts GuardOptions) *SelinuxLabelGuard {
	return &SelinuxLabelGuard{opts: opts}
}

func (g *SelinuxLabelGuard) LoadPolicy(rules []PathRule, toggles map[string]bool) (int64, error) {
	return 0, errNotImplemented
}

func (g *SelinuxLabelGuard) Generation() int64 {
	return 0
}

func (g *SelinuxLabelGuard) RuleCount() int {
	return 0
}

func (g *SelinuxLabelGuard) Resolve(path string) (Context, RuleHit, error) {
	return Context{}, RuleHit{}, errNotImplemented
}

func (g *SelinuxLabelGuard) Track(files []FileState) error {
	return errNotImplemented
}

func (g *SelinuxLabelGuard) Plan() (RelabelPlan, error) {
	return RelabelPlan{}, errNotImplemented
}

func (g *SelinuxLabelGuard) Apply(plan RelabelPlan, l Labeler) (ApplyReport, error) {
	return ApplyReport{}, errNotImplemented
}

func (g *SelinuxLabelGuard) Relabel(mount string, workers int, l Labeler) (RelabelReport, error) {
	return RelabelReport{}, errNotImplemented
}

func (g *SelinuxLabelGuard) SetMountOverride(mount string, c Context) error {
	return errNotImplemented
}

func (g *SelinuxLabelGuard) MountOverride(mount string) (Context, bool) {
	return Context{}, false
}

func (g *SelinuxLabelGuard) Stats() GuardStats {
	return GuardStats{}
}

func (g *SelinuxLabelGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *SelinuxLabelGuard) Restore(data []byte) error {
	return errNotImplemented
}
