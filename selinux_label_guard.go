package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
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
	return strings.Join([]string{c.User, c.Role, c.Type, c.Level}, ":")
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

type compiledRule struct {
	rule    PathRule
	pattern *regexp.Regexp
}

type policyState struct {
	generation int64
	rules      []compiledRule
	toggles    map[string]bool
}

type inodeKey struct {
	mount string
	inode uint64
}

// SelinuxLabelGuard derives contexts and drives relabel batches.
type SelinuxLabelGuard struct {
	mu sync.Mutex

	opts       GuardOptions
	generation int64
	policy     *policyState
	overrides  map[string]Context
	files      []FileState
	fileIndex  map[string]int
	watermark  int64
	plans      int
	applied    int
}

const snapshotFormat = "selinux-label-guard"
const snapshotVersion = 1

type guardSnapshot struct {
	Format       string             `json:"format"`
	Version      int                `json:"version"`
	Generation   int64              `json:"generation"`
	PolicyLoaded bool               `json:"policy_loaded"`
	Rules        []PathRule         `json:"rules,omitempty"`
	Toggles      map[string]bool    `json:"toggles,omitempty"`
	Overrides    map[string]Context `json:"overrides,omitempty"`
	Files        []FileState        `json:"files,omitempty"`
	Watermark    int64              `json:"watermark"`
	Plans        int                `json:"plans"`
	Applied      int                `json:"applied"`
}

func NewSelinuxLabelGuard(opts GuardOptions) *SelinuxLabelGuard {
	return &SelinuxLabelGuard{
		opts:      opts,
		overrides: make(map[string]Context),
		files:     make([]FileState, 0),
		fileIndex: make(map[string]int),
	}
}

func (g *SelinuxLabelGuard) LoadPolicy(rules []PathRule, toggles map[string]bool) (int64, error) {
	compiled, err := compileRules(rules)
	if err != nil {
		g.mu.Lock()
		generation := g.generation
		g.mu.Unlock()
		return generation, err
	}
	toggleCopy := copyBools(toggles)

	g.mu.Lock()
	defer g.mu.Unlock()

	g.generation++
	g.policy = &policyState{
		generation: g.generation,
		rules:      compiled,
		toggles:    toggleCopy,
	}
	return g.generation, nil
}

func (g *SelinuxLabelGuard) Generation() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

func (g *SelinuxLabelGuard) RuleCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.policy == nil {
		return 0
	}
	return len(g.policy.rules)
}

func (g *SelinuxLabelGuard) Resolve(pathname string) (Context, RuleHit, error) {
	if err := validatePath(pathname); err != nil {
		return Context{}, RuleHit{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	return g.resolveLocked(pathname)
}

func (g *SelinuxLabelGuard) Track(files []FileState) error {
	for _, file := range files {
		if err := validatePath(file.Path); err != nil {
			return err
		}
		if file.Mount != "" {
			if err := validatePath(file.Mount); err != nil {
				return err
			}
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.fileIndex == nil {
		g.fileIndex = make(map[string]int)
	}
	for _, file := range files {
		if index, ok := g.fileIndex[file.Path]; ok {
			g.files[index] = file
			continue
		}
		g.fileIndex[file.Path] = len(g.files)
		g.files = append(g.files, file)
	}
	return nil
}

func (g *SelinuxLabelGuard) Plan() (RelabelPlan, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan, err := g.buildPlanLocked("", false)
	if err != nil {
		return RelabelPlan{}, err
	}
	if len(plan.Items) > g.opts.MaxPlanEntries {
		return RelabelPlan{}, ErrPlanTooLarge
	}

	g.plans++
	return plan, nil
}

func (g *SelinuxLabelGuard) Apply(plan RelabelPlan, l Labeler) (ApplyReport, error) {
	report := ApplyReport{Generation: plan.Generation}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.policy == nil {
		return report, ErrNoPolicy
	}
	if plan.Generation != g.generation {
		return report, ErrStalePlan
	}
	for _, item := range plan.Items {
		if _, overridden := g.overrides[item.Mount]; overridden {
			return report, ErrStalePlan
		}
	}
	if l == nil {
		return report, ErrApplyFailed
	}

	applied := make([]PlanItem, 0, len(plan.Items))
	report.Applied = make([]string, 0, len(plan.Items))
	for _, item := range plan.Items {
		if err := l.Relabel(item.Path, item.To); err != nil {
			rollbackFailures := 0
			for i := len(applied) - 1; i >= 0; i-- {
				if restoreErr := l.Restore(applied[i].Path, applied[i].From); restoreErr == nil {
					report.RolledBack++
				} else {
					rollbackFailures++
				}
			}
			if rollbackFailures > 0 {
				return report, fmt.Errorf("%w: %v (%d rollback failures)", ErrApplyFailed, err, rollbackFailures)
			}
			return report, fmt.Errorf("%w: %v", ErrApplyFailed, err)
		}
		applied = append(applied, item)
		report.Applied = append(report.Applied, item.Path)
	}

	g.refreshTrackedContextsLocked(plan.Items)
	g.applied += len(plan.Items)
	g.watermark = g.generation
	return report, nil
}

func (g *SelinuxLabelGuard) Relabel(mount string, workers int, l Labeler) (RelabelReport, error) {
	report := RelabelReport{}
	if workers < 1 || workers > g.opts.MaxRelabelWorkers {
		return report, ErrInvalidWorkers
	}
	if err := validatePath(mount); err != nil {
		return report, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.policy == nil {
		return report, ErrNoPolicy
	}
	mountTracked := false
	for _, file := range g.files {
		if file.Mount == mount {
			mountTracked = true
			break
		}
	}
	if !mountTracked {
		return report, ErrUnknownMount
	}

	plan, err := g.buildPlanLocked(mount, true)
	if err != nil {
		return report, err
	}
	report.Generation = g.generation
	report.Skipped = len(plan.Skips)
	if len(plan.Items) == 0 {
		g.watermark = g.generation
		return report, nil
	}
	if l == nil {
		return report, ErrApplyFailed
	}

	type job struct {
		index int
		item  PlanItem
	}

	workerCount := workers
	if workerCount > len(plan.Items) {
		workerCount = len(plan.Items)
	}

	jobs := make(chan job, len(plan.Items))
	for index, item := range plan.Items {
		jobs <- job{index: index, item: item}
	}
	close(jobs)

	var (
		successes []job
		firstErr  error
		resultMu  sync.Mutex
		cancelled atomic.Bool
		wg        sync.WaitGroup
	)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for work := range jobs {
				if cancelled.Load() {
					continue
				}
				if err := l.Relabel(work.item.Path, work.item.To); err != nil {
					resultMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					resultMu.Unlock()
					cancelled.Store(true)
					continue
				}
				resultMu.Lock()
				successes = append(successes, work)
				resultMu.Unlock()
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		sort.Slice(successes, func(i, j int) bool {
			return successes[i].index > successes[j].index
		})
		for _, success := range successes {
			_ = l.Restore(success.item.Path, success.item.From)
		}
		report.Relabeled = len(successes)
		return report, fmt.Errorf("%w: %v", ErrApplyFailed, firstErr)
	}

	g.refreshTrackedContextsLocked(plan.Items)
	g.applied += len(plan.Items)
	g.watermark = g.generation
	report.Relabeled = len(plan.Items)
	return report, nil
}

func (g *SelinuxLabelGuard) SetMountOverride(mount string, c Context) error {
	if err := validatePath(mount); err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if c == (Context{}) {
		delete(g.overrides, mount)
		return nil
	}
	if g.overrides == nil {
		g.overrides = make(map[string]Context)
	}
	g.overrides[mount] = c
	return nil
}

func (g *SelinuxLabelGuard) MountOverride(mount string) (Context, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.overrides[mount]
	return c, ok
}

func (g *SelinuxLabelGuard) Stats() GuardStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	rules := 0
	if g.policy != nil {
		rules = len(g.policy.rules)
	}
	return GuardStats{
		Generation: g.generation,
		Rules:      rules,
		Tracked:    len(g.files),
		Watermark:  g.watermark,
		Plans:      g.plans,
		Applied:    g.applied,
	}
}

func (g *SelinuxLabelGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snapshot := guardSnapshot{
		Format:       snapshotFormat,
		Version:      snapshotVersion,
		Generation:   g.generation,
		PolicyLoaded: g.policy != nil,
		Overrides:    copyContexts(g.overrides),
		Files:        append([]FileState(nil), g.files...),
		Watermark:    g.watermark,
		Plans:        g.plans,
		Applied:      g.applied,
	}
	if g.policy != nil {
		snapshot.Rules = make([]PathRule, 0, len(g.policy.rules))
		for _, rule := range g.policy.rules {
			snapshot.Rules = append(snapshot.Rules, rule.rule)
		}
		snapshot.Toggles = copyBools(g.policy.toggles)
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (g *SelinuxLabelGuard) Restore(data []byte) error {
	var snapshot guardSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Format != snapshotFormat || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.Generation < 0 || snapshot.Watermark < 0 || snapshot.Plans < 0 || snapshot.Applied < 0 {
		return ErrBadSnapshot
	}

	var policy *policyState
	if snapshot.PolicyLoaded || snapshot.Generation > 0 || len(snapshot.Rules) > 0 {
		rules, err := compileRules(snapshot.Rules)
		if err != nil {
			return ErrBadSnapshot
		}
		policy = &policyState{
			generation: snapshot.Generation,
			rules:      rules,
			toggles:    copyBools(snapshot.Toggles),
		}
	}

	files := append([]FileState(nil), snapshot.Files...)
	fileIndex := make(map[string]int, len(files))
	for index, file := range files {
		if err := validatePath(file.Path); err != nil {
			return ErrBadSnapshot
		}
		if file.Mount != "" {
			if err := validatePath(file.Mount); err != nil {
				return ErrBadSnapshot
			}
		}
		if _, exists := fileIndex[file.Path]; exists {
			return ErrBadSnapshot
		}
		fileIndex[file.Path] = index
	}

	overrides := make(map[string]Context, len(snapshot.Overrides))
	for mount, context := range snapshot.Overrides {
		if err := validatePath(mount); err != nil {
			return ErrBadSnapshot
		}
		overrides[mount] = context
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.generation = snapshot.Generation
	g.policy = policy
	g.overrides = overrides
	g.files = files
	g.fileIndex = fileIndex
	g.watermark = snapshot.Watermark
	g.plans = snapshot.Plans
	g.applied = snapshot.Applied
	return nil
}

func compileRules(rules []PathRule) ([]compiledRule, error) {
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if _, exists := seen[rule.ID]; exists {
			return nil, ErrDuplicateRule
		}
		seen[rule.ID] = struct{}{}
	}

	compiled := make([]compiledRule, 0, len(rules))
	for _, rule := range rules {
		if err := validatePath(rule.Prefix); err != nil {
			return nil, fmt.Errorf("%w: prefix %q", ErrInvalidRule, rule.Prefix)
		}
		var pattern *regexp.Regexp
		if rule.Pattern != "" {
			var err error
			pattern, err = regexp.Compile(rule.Pattern)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrBadPattern, err)
			}
		}
		compiled = append(compiled, compiledRule{rule: rule, pattern: pattern})
	}
	return compiled, nil
}

func validatePath(pathname string) error {
	if pathname == "" || !strings.HasPrefix(pathname, "/") || strings.ContainsRune(pathname, '\x00') {
		return ErrInvalidPath
	}
	if path.Clean(pathname) != pathname {
		return ErrInvalidPath
	}
	return nil
}

func (g *SelinuxLabelGuard) resolveLocked(pathname string) (Context, RuleHit, error) {
	if g.policy == nil {
		return Context{}, RuleHit{}, ErrNoPolicy
	}

	var (
		best      *compiledRule
		bestMatch bool
	)
	for i := range g.policy.rules {
		rule := &g.policy.rules[i]
		if !pathWithin(pathname, rule.rule.Prefix) {
			continue
		}
		if rule.pattern != nil && !rule.pattern.MatchString(pathname) {
			continue
		}
		if best == nil || betterRule(rule, best) {
			best = rule
			bestMatch = true
		}
	}
	if !bestMatch {
		return Context{}, RuleHit{}, nil
	}
	return best.rule.Context, RuleHit{
		Matched:     true,
		RuleID:      best.rule.ID,
		Priority:    best.rule.Priority,
		Specificity: len(best.rule.Prefix),
	}, nil
}

func betterRule(candidate, current *compiledRule) bool {
	if len(candidate.rule.Prefix) != len(current.rule.Prefix) {
		return len(candidate.rule.Prefix) > len(current.rule.Prefix)
	}
	if candidate.rule.Priority != current.rule.Priority {
		return candidate.rule.Priority > current.rule.Priority
	}
	candidateRegex := candidate.pattern != nil
	currentRegex := current.pattern != nil
	if candidateRegex != currentRegex {
		return candidateRegex
	}
	return candidate.rule.ID < current.rule.ID
}

func pathWithin(pathname, prefix string) bool {
	if prefix == "/" {
		return true
	}
	return pathname == prefix || strings.HasPrefix(pathname, prefix+"/")
}

func (g *SelinuxLabelGuard) buildPlanLocked(mount string, filterMount bool) (RelabelPlan, error) {
	if g.policy == nil {
		return RelabelPlan{}, ErrNoPolicy
	}

	plan := RelabelPlan{
		Generation: g.generation,
		Items:      make([]PlanItem, 0),
		Skips:      make([]SkipItem, 0),
	}
	seenInodes := make(map[inodeKey]struct{})
	for _, file := range g.files {
		if filterMount && file.Mount != mount {
			continue
		}
		if _, overridden := g.overrides[file.Mount]; overridden {
			plan.Skips = append(plan.Skips, SkipItem{
				Path:   file.Path,
				Inode:  file.Inode,
				Reason: SkipMountOverride,
			})
			continue
		}

		context, hit, err := g.resolveLocked(file.Path)
		if err != nil {
			return RelabelPlan{}, err
		}
		if !hit.Matched {
			plan.Skips = append(plan.Skips, SkipItem{
				Path:   file.Path,
				Inode:  file.Inode,
				Reason: SkipNoRule,
			})
			continue
		}
		if context == file.Context {
			plan.Skips = append(plan.Skips, SkipItem{
				Path:   file.Path,
				Inode:  file.Inode,
				Reason: SkipUnchanged,
			})
			continue
		}

		key, hasInode := keyForInode(file)
		if hasInode {
			if _, duplicate := seenInodes[key]; duplicate {
				plan.Skips = append(plan.Skips, SkipItem{
					Path:   file.Path,
					Inode:  file.Inode,
					Reason: SkipDuplicateInode,
				})
				continue
			}
			seenInodes[key] = struct{}{}
		}

		plan.Items = append(plan.Items, PlanItem{
			Path:   file.Path,
			Inode:  file.Inode,
			Mount:  file.Mount,
			From:   file.Context,
			To:     context,
			RuleID: hit.RuleID,
		})
	}
	return plan, nil
}

func keyForInode(file FileState) (inodeKey, bool) {
	if file.Inode == 0 {
		return inodeKey{}, false
	}
	return inodeKey{mount: file.Mount, inode: file.Inode}, true
}

func (g *SelinuxLabelGuard) refreshTrackedContextsLocked(items []PlanItem) {
	if len(items) == 0 {
		return
	}
	pathContexts := make(map[string]Context, len(items))
	inodeContexts := make(map[inodeKey]Context, len(items))
	for _, item := range items {
		pathContexts[item.Path] = item.To
		if item.Inode != 0 {
			inodeContexts[inodeKey{mount: item.Mount, inode: item.Inode}] = item.To
		}
	}
	for i := range g.files {
		if context, ok := pathContexts[g.files[i].Path]; ok {
			g.files[i].Context = context
			continue
		}
		if g.files[i].Inode == 0 {
			continue
		}
		key := inodeKey{mount: g.files[i].Mount, inode: g.files[i].Inode}
		if context, ok := inodeContexts[key]; ok {
			g.files[i].Context = context
		}
	}
}

func copyBools(values map[string]bool) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	copied := make(map[string]bool, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}

func copyContexts(values map[string]Context) map[string]Context {
	if len(values) == 0 {
		return nil
	}
	copied := make(map[string]Context, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}
