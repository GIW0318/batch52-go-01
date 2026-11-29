package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidVersion        = errors.New("invalid version")
	ErrDuplicateID           = errors.New("duplicate manifest id")
	ErrTooManyManifests      = errors.New("manifest count limit exceeded")
	ErrTooManyDeps           = errors.New("dependency count limit exceeded")
	ErrManifestNotFound      = errors.New("manifest not found")
	ErrUnsatisfiedDependency = errors.New("unsatisfied dependency")
	ErrManifestConflict      = errors.New("manifest conflict")
	ErrDependencyCycle       = errors.New("dependency cycle")
	ErrInvalidConfig         = errors.New("invalid validator config")
)

// ValidatorConfig bounds one resolver run.
type ValidatorConfig struct {
	MaxManifests  int
	MaxDepsPerMod int
}

// Dependency is one version range requirement. An empty Min or Max leaves that
// side of the range open.
type Dependency struct {
	ID       string
	Min      string
	Max      string
	Optional bool
}

// Manifest is one registered mod together with its declarations.
type Manifest struct {
	ID        string
	Version   string
	Deps      []Dependency
	Conflicts []string
	Replaces  []string
}

// Conflict is one normalised conflicting pair, always stored with A < B.
type Conflict struct {
	A string
	B string
}

// CycleError reports every member that takes part in a dependency cycle.
type CycleError struct {
	Members []string
}

func (e *CycleError) Error() string {
	return "dependency cycle: " + strings.Join(e.Members, ",")
}

// Unwrap lets callers test for ErrDependencyCycle while retaining the useful
// member list on CycleError.
func (e *CycleError) Unwrap() error { return ErrDependencyCycle }

// Resolution is the outcome of one successful resolve run.
type Resolution struct {
	Generation    int
	Order         []string
	Enabled       []string
	Versions      map[string]string
	UnmetOptional []string
	Suppressed    []string
}

// ModManifestValidator adjudicates one collection of mod manifests.
type ModManifestValidator struct {
	mu         sync.Mutex
	cfg        ValidatorConfig
	manifests  map[string]Manifest
	enabled    map[string]bool
	generation int
	cached     *Resolution
}

func NewModManifestValidator(cfg ValidatorConfig) *ModManifestValidator {
	return &ModManifestValidator{
		cfg:       cfg,
		manifests: make(map[string]Manifest),
		enabled:   make(map[string]bool),
	}
}

func (v *ModManifestValidator) AddManifest(m Manifest) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.configError(); err != nil {
		return err
	}

	if existing, ok := v.manifests[m.ID]; ok {
		if existing.Version == m.Version {
			return nil
		}
		return ErrDuplicateID
	}

	if v.cfg.MaxDepsPerMod >= 0 && len(m.Deps) > v.cfg.MaxDepsPerMod {
		return ErrTooManyDeps
	}
	if _, err := parseVersion(m.Version); err != nil {
		return ErrInvalidVersion
	}
	for _, dep := range m.Deps {
		if dep.Min != "" {
			if _, err := parseVersion(dep.Min); err != nil {
				return ErrInvalidVersion
			}
		}
		if dep.Max != "" {
			if _, err := parseVersion(dep.Max); err != nil {
				return ErrInvalidVersion
			}
		}
	}
	if v.cfg.MaxManifests >= 0 && len(v.manifests) >= v.cfg.MaxManifests {
		return ErrTooManyManifests
	}

	v.manifests[m.ID] = cloneManifest(m)
	v.enabled[m.ID] = true
	v.cached = nil
	return nil
}

func (v *ModManifestValidator) RemoveManifest(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if _, ok := v.manifests[id]; !ok {
		return ErrManifestNotFound
	}
	delete(v.manifests, id)
	delete(v.enabled, id)
	v.cached = nil
	return nil
}

func (v *ModManifestValidator) ManifestCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.manifests)
}

func (v *ModManifestValidator) SetEnabled(id string, enabled bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if _, ok := v.manifests[id]; !ok {
		return ErrManifestNotFound
	}
	if v.enabled[id] == enabled {
		return nil
	}
	v.enabled[id] = enabled
	v.cached = nil
	return nil
}

func (v *ModManifestValidator) Resolve() (*Resolution, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.resolveLocked(true)
}

func (v *ModManifestValidator) Order() ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	res, err := v.resolveLocked(false)
	if err != nil {
		return []string{}, err
	}
	return cloneStrings(res.Order), nil
}

func (v *ModManifestValidator) Conflicts() []Conflict {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.cached != nil {
		return make([]Conflict, 0)
	}
	ev, _ := v.evaluateLocked()
	if ev == nil {
		return make([]Conflict, 0)
	}
	return cloneConflicts(ev.conflicts)
}

func (v *ModManifestValidator) Explain(id string) string {
	v.mu.Lock()
	defer v.mu.Unlock()

	if _, ok := v.manifests[id]; !ok {
		return id + ": manifest not found"
	}
	ev, _ := v.evaluateLocked()
	if ev == nil {
		return id + ": not resolved"
	}
	if reason, ok := ev.cascadeReason[id]; ok {
		parts := []string{fmt.Sprintf("%s: disabled because required dependency %s is disabled", id, reason)}
		seen := map[string]bool{id: true}
		next := reason
		for len(parts) < 8 {
			if seen[next] {
				break
			}
			seen[next] = true
			if nextReason, ok := ev.cascadeReason[next]; ok {
				parts = append(parts, fmt.Sprintf("%s: disabled because required dependency %s is disabled", next, nextReason))
				next = nextReason
				continue
			}
			if enabled, ok := ev.enabledFlags[next]; ok && !enabled {
				parts = append(parts, fmt.Sprintf("%s: disabled by configuration", next))
			}
			break
		}
		return strings.Join(parts, "; ")
	}
	if !ev.enabledFlags[id] {
		return id + ": disabled by configuration"
	}
	if winner, ok := ev.replacedBy[id]; ok {
		return fmt.Sprintf("%s: replaced by %s", id, winner)
	}
	if replacement, ok := ev.suppressedBy[id]; ok {
		return fmt.Sprintf("%s: suppressed because %s replaces %s", id, replacement.winner, replacement.target)
	}
	if ev.active[id] {
		if unmet := ev.unmetByID[id]; len(unmet) > 0 {
			return fmt.Sprintf("%s: enabled; optional dependency %s is unmet", id, strings.Join(unmet, ","))
		}
		return id + ": enabled"
	}
	return id + ": not enabled"
}

func (v *ModManifestValidator) EnableSet() []string {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.cached != nil {
		return cloneStrings(v.cached.Enabled)
	}
	ev, _ := v.evaluateLocked()
	if ev == nil {
		return []string{}
	}
	return activeIDs(ev.active)
}

func (v *ModManifestValidator) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.configError(); err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(v.manifests))
	for id := range v.manifests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	manifests := make([]Manifest, 0, len(ids))
	for _, id := range ids {
		manifests = append(manifests, cloneManifest(v.manifests[id]))
	}

	enabled := make(map[string]bool, len(ids))
	for _, id := range ids {
		enabled[id] = v.enabled[id]
	}
	state := snapshotState{
		Format:     snapshotFormat,
		Generation: v.generation,
		Manifests:  manifests,
		Enabled:    enabled,
	}
	return json.Marshal(state)
}

func (v *ModManifestValidator) Restore(data []byte) error {
	if err := v.configError(); err != nil {
		return err
	}
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("restore mod manifest snapshot: %w", err)
	}
	if state.Format != snapshotFormat {
		return fmt.Errorf("restore mod manifest snapshot: unsupported format %d", state.Format)
	}
	if state.Generation < 0 {
		return fmt.Errorf("restore mod manifest snapshot: invalid generation")
	}
	if v.cfg.MaxManifests >= 0 && len(state.Manifests) > v.cfg.MaxManifests {
		return ErrTooManyManifests
	}

	manifests := make(map[string]Manifest, len(state.Manifests))
	enabled := make(map[string]bool, len(state.Manifests))
	for _, m := range state.Manifests {
		if _, ok := manifests[m.ID]; ok {
			return fmt.Errorf("restore mod manifest snapshot: %w", ErrDuplicateID)
		}
		if v.cfg.MaxDepsPerMod >= 0 && len(m.Deps) > v.cfg.MaxDepsPerMod {
			return ErrTooManyDeps
		}
		if _, err := parseVersion(m.Version); err != nil {
			return ErrInvalidVersion
		}
		for _, dep := range m.Deps {
			if dep.Min != "" {
				if _, err := parseVersion(dep.Min); err != nil {
					return ErrInvalidVersion
				}
			}
			if dep.Max != "" {
				if _, err := parseVersion(dep.Max); err != nil {
					return ErrInvalidVersion
				}
			}
		}
		manifests[m.ID] = cloneManifest(m)
		flag, ok := state.Enabled[m.ID]
		if !ok {
			flag = true
		}
		enabled[m.ID] = flag
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.manifests = manifests
	v.enabled = enabled
	v.generation = state.Generation
	v.cached = nil
	return nil
}

func (v *ModManifestValidator) resolveLocked(force bool) (*Resolution, error) {
	if err := v.configError(); err != nil {
		return nil, err
	}
	if !force && v.cached != nil {
		return cloneResolution(v.cached), nil
	}

	ev, err := v.evaluateLocked()
	if err == nil {
		ev, err = ev.finish(v.manifests)
	}
	if err != nil {
		return nil, err
	}

	enabled := activeIDs(ev.active)
	res := &Resolution{
		Order:         cloneStrings(ev.order),
		Enabled:       enabled,
		Versions:      make(map[string]string, len(enabled)),
		UnmetOptional: cloneStrings(ev.unmetOptional),
		Suppressed:    cloneStrings(ev.suppressed),
	}
	for _, id := range enabled {
		res.Versions[id] = v.manifests[id].Version
	}
	v.generation++
	res.Generation = v.generation
	v.cached = cloneResolution(res)
	return cloneResolution(res), nil
}

func (v *ModManifestValidator) configError() error {
	if v.cfg.MaxManifests < 0 || v.cfg.MaxDepsPerMod < 0 {
		return ErrInvalidConfig
	}
	return nil
}

type evaluation struct {
	active        map[string]bool
	enabledFlags  map[string]bool
	cascadeReason map[string]string
	replacedBy    map[string]string
	suppressedBy  map[string]replacementReason
	suppressed    []string
	unmetOptional []string
	unmetByID     map[string][]string
	conflicts     []Conflict
	order         []string
}

type replacementReason struct {
	winner string
	target string
}

func (v *ModManifestValidator) evaluateLocked() (*evaluation, error) {
	if err := v.configError(); err != nil {
		return nil, err
	}

	ids := sortedManifestIDs(v.manifests)
	ev := &evaluation{
		active:        make(map[string]bool, len(ids)),
		enabledFlags:  make(map[string]bool, len(ids)),
		cascadeReason: make(map[string]string),
		replacedBy:    make(map[string]string),
		suppressedBy:  make(map[string]replacementReason),
		unmetByID:     make(map[string][]string),
		suppressed:    make([]string, 0),
		unmetOptional: make([]string, 0),
		conflicts:     make([]Conflict, 0),
		order:         make([]string, 0),
	}

	disabled := make(map[string]bool)
	for _, id := range ids {
		flag := v.enabled[id]
		ev.enabledFlags[id] = flag
		if flag {
			ev.active[id] = true
		} else {
			disabled[id] = true
		}
	}

	// Disabled mods and every mod that (transitively) has a required
	// dependency on them leave the candidate set.
	for {
		removed := make([]string, 0)
		for _, id := range sortedMapKeys(ev.active) {
			var reason string
			for _, dep := range sortedDependencies(v.manifests[id].Deps) {
				if dep.Optional || !disabled[dep.ID] {
					continue
				}
				if reason == "" || dep.ID < reason {
					reason = dep.ID
				}
			}
			if reason != "" {
				ev.cascadeReason[id] = reason
				removed = append(removed, id)
			}
		}
		if len(removed) == 0 {
			break
		}
		for _, id := range removed {
			delete(ev.active, id)
			disabled[id] = true
		}
	}

	// Resolve replacement declarations after the disabled cascade. The first
	// replacer by manifest id wins; the others are suppressed.
	replacersByTarget := make(map[string][]string)
	for _, id := range sortedMapKeys(ev.active) {
		seen := make(map[string]bool)
		for _, target := range sortedStrings(v.manifests[id].Replaces) {
			if target == "" || target == id || seen[target] {
				continue
			}
			if _, ok := v.manifests[target]; !ok {
				continue
			}
			seen[target] = true
			replacersByTarget[target] = append(replacersByTarget[target], id)
		}
	}
	for _, target := range sortedMapKeys(replacersByTarget) {
		replacers := replacersByTarget[target]
		sort.Strings(replacers)
		winner := replacers[0]
		ev.replacedBy[target] = winner
		for _, loser := range replacers[1:] {
			ev.suppressedBy[loser] = replacementReason{winner: winner, target: target}
		}
	}

	for id := range ev.replacedBy {
		delete(ev.active, id)
	}
	for id := range ev.suppressedBy {
		delete(ev.active, id)
		ev.suppressed = append(ev.suppressed, id)
	}
	sort.Strings(ev.suppressed)

	constraintIDs := make(map[string]bool, len(ev.active))
	for id := range ev.active {
		constraintIDs[id] = true
	}
	for target := range ev.replacedBy {
		// A replaced target is no longer loaded, but its own dependency
		// contract still participates in the final resolution.
		if ev.enabledFlags[target] {
			constraintIDs[target] = true
		}
	}

	var dependencyErr error
	for _, id := range sortedMapKeys(constraintIDs) {
		m := v.manifests[id]
		for _, dep := range sortedDependencies(m.Deps) {
			depID := dep.ID
			if !ev.active[depID] {
				if dep.Optional {
					ev.addUnmet(id, depID)
				} else if dependencyErr == nil {
					dependencyErr = fmt.Errorf("%w: %s requires %s", ErrUnsatisfiedDependency, id, depID)
				}
				continue
			}
			depManifest := v.manifests[depID]
			if !versionInRange(depManifest.Version, dep.Min, dep.Max) {
				if dep.Optional {
					ev.addUnmet(id, depID)
				} else if dependencyErr == nil {
					dependencyErr = fmt.Errorf("%w: %s requires %s %s..%s, found %s", ErrUnsatisfiedDependency, id, depID, dep.Min, dep.Max, depManifest.Version)
				}
			}
		}
	}
	sort.Strings(ev.unmetOptional)
	ev.unmetOptional = uniqueStrings(ev.unmetOptional)
	for id := range ev.unmetByID {
		sort.Strings(ev.unmetByID[id])
	}

	ev.conflicts = conflictPairs(v.manifests, ev.active)
	cycleMembers := cycleMembers(v.manifests, ev.active)
	if dependencyErr != nil {
		return ev, dependencyErr
	}
	if len(ev.conflicts) > 0 {
		return ev, fmt.Errorf("%w: %s <-> %s", ErrManifestConflict, ev.conflicts[0].A, ev.conflicts[0].B)
	}
	if len(cycleMembers) > 0 {
		return ev, &CycleError{Members: cycleMembers}
	}

	return ev, nil
}

func (ev *evaluation) addUnmet(from, dependency string) {
	if ev.unmetByID[from] == nil {
		ev.unmetByID[from] = make([]string, 0)
	}
	for _, id := range ev.unmetByID[from] {
		if id == dependency {
			return
		}
	}
	ev.unmetByID[from] = append(ev.unmetByID[from], dependency)
	ev.unmetOptional = append(ev.unmetOptional, dependency)
}

func (ev *evaluation) finish(manifests map[string]Manifest) (*evaluation, error) {
	order, err := buildOrder(manifests, ev.active)
	if err != nil {
		return ev, err
	}
	ev.order = order
	return ev, nil
}

func buildOrder(manifests map[string]Manifest, active map[string]bool) ([]string, error) {
	ids := sortedMapKeys(active)
	dependencies := make(map[string]map[string]bool, len(ids))
	dependents := make(map[string]map[string]bool, len(ids))
	indegree := make(map[string]int, len(ids))
	for _, id := range ids {
		dependencies[id] = make(map[string]bool)
	}
	for _, id := range ids {
		for _, dep := range manifests[id].Deps {
			if !active[dep.ID] {
				continue
			}
			if dependencies[id][dep.ID] {
				continue
			}
			dependencies[id][dep.ID] = true
			if dependents[dep.ID] == nil {
				dependents[dep.ID] = make(map[string]bool)
			}
			dependents[dep.ID][id] = true
			indegree[id]++
		}
	}

	ready := make([]string, 0)
	for _, id := range ids {
		if indegree[id] == 0 {
			ready = append(ready, id)
		}
	}

	order := make([]string, 0, len(ids))
	for len(ready) > 0 {
		sort.Strings(ready)
		next := make([]string, 0)
		nextSet := make(map[string]bool)
		for _, id := range ready {
			order = append(order, id)
		}
		for _, id := range ready {
			for dependent := range dependents[id] {
				indegree[dependent]--
				if indegree[dependent] == 0 {
					nextSet[dependent] = true
				}
			}
		}
		for id := range nextSet {
			next = append(next, id)
		}
		ready = next
	}
	if len(order) != len(ids) {
		return nil, &CycleError{Members: cycleMembers(manifests, active)}
	}
	return order, nil
}

func conflictPairs(manifests map[string]Manifest, active map[string]bool) []Conflict {
	pairs := make([]Conflict, 0)
	ids := sortedMapKeys(active)
	for _, id := range ids {
		for _, other := range manifests[id].Conflicts {
			if other == id || !active[other] {
				continue
			}
			a, b := id, other
			if b < a {
				a, b = b, a
			}
			pairs = append(pairs, Conflict{A: a, B: b})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].A != pairs[j].A {
			return pairs[i].A < pairs[j].A
		}
		return pairs[i].B < pairs[j].B
	})
	out := pairs[:0]
	for _, pair := range pairs {
		if len(out) > 0 && out[len(out)-1] == pair {
			continue
		}
		out = append(out, pair)
	}
	return out
}

func cycleMembers(manifests map[string]Manifest, active map[string]bool) []string {
	ids := sortedMapKeys(active)
	graph := make(map[string][]string, len(ids))
	selfLoop := make(map[string]bool)
	for _, id := range ids {
		seen := make(map[string]bool)
		for _, dep := range manifests[id].Deps {
			if !active[dep.ID] || seen[dep.ID] {
				continue
			}
			seen[dep.ID] = true
			graph[id] = append(graph[id], dep.ID)
			if dep.ID == id {
				selfLoop[id] = true
			}
		}
		sort.Strings(graph[id])
	}

	index := 0
	indices := make(map[string]int, len(ids))
	lowlink := make(map[string]int, len(ids))
	onStack := make(map[string]bool, len(ids))
	stack := make([]string, 0, len(ids))
	cycle := make(map[string]bool)

	var visit func(string)
	visit = func(id string) {
		indices[id] = index
		lowlink[id] = index
		index++
		stack = append(stack, id)
		onStack[id] = true

		for _, dep := range graph[id] {
			if _, ok := indices[dep]; !ok {
				visit(dep)
				if lowlink[dep] < lowlink[id] {
					lowlink[id] = lowlink[dep]
				}
			} else if onStack[dep] && indices[dep] < lowlink[id] {
				lowlink[id] = indices[dep]
			}
		}

		if lowlink[id] != indices[id] {
			return
		}
		component := make([]string, 0)
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component = append(component, last)
			if last == id {
				break
			}
		}
		if len(component) > 1 {
			for _, member := range component {
				cycle[member] = true
			}
		} else if len(component) == 1 && selfLoop[component[0]] {
			cycle[component[0]] = true
		}
	}

	for _, id := range ids {
		if _, ok := indices[id]; !ok {
			visit(id)
		}
	}
	return sortedMapKeys(cycle)
}

type snapshotState struct {
	Format     int             `json:"format"`
	Generation int             `json:"generation"`
	Manifests  []Manifest      `json:"manifests"`
	Enabled    map[string]bool `json:"enabled"`
}

const snapshotFormat = 1

func cloneManifest(m Manifest) Manifest {
	return Manifest{
		ID:        m.ID,
		Version:   m.Version,
		Deps:      append([]Dependency(nil), m.Deps...),
		Conflicts: append([]string(nil), m.Conflicts...),
		Replaces:  append([]string(nil), m.Replaces...),
	}
}

func cloneResolution(r *Resolution) *Resolution {
	if r == nil {
		return nil
	}
	out := &Resolution{
		Generation:    r.Generation,
		Order:         cloneStrings(r.Order),
		Enabled:       cloneStrings(r.Enabled),
		Versions:      make(map[string]string, len(r.Versions)),
		UnmetOptional: cloneStrings(r.UnmetOptional),
		Suppressed:    cloneStrings(r.Suppressed),
	}
	for id, version := range r.Versions {
		out.Versions[id] = version
	}
	return out
}

func cloneStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneConflicts(in []Conflict) []Conflict {
	out := make([]Conflict, len(in))
	copy(out, in)
	return out
}

func sortedManifestIDs(manifests map[string]Manifest) []string {
	return sortedMapKeys(manifests)
}

func sortedMapKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func sortedDependencies(deps []Dependency) []Dependency {
	out := append([]Dependency(nil), deps...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		if out[i].Min != out[j].Min {
			return out[i].Min < out[j].Min
		}
		if out[i].Max != out[j].Max {
			return out[i].Max < out[j].Max
		}
		return !out[i].Optional && out[j].Optional
	})
	return out
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := in[:0]
	for _, s := range in {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

func activeIDs(active map[string]bool) []string {
	out := make([]string, 0, len(active))
	for id, ok := range active {
		if ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

type parsedVersion struct {
	core [3]string
	pre  []string
}

func parseVersion(s string) (parsedVersion, error) {
	var out parsedVersion
	core := s
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		core = s[:dash]
		pre := s[dash+1:]
		if pre == "" {
			return out, ErrInvalidVersion
		}
		out.pre = strings.Split(pre, ".")
		for _, part := range out.pre {
			if part == "" || !validPrereleasePart(part) {
				return out, ErrInvalidVersion
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, ErrInvalidVersion
	}
	for i, part := range parts {
		if part == "" || !allDigits(part) {
			return out, ErrInvalidVersion
		}
		out.core[i] = trimLeadingZeros(part)
	}
	return out, nil
}

func validPrereleasePart(s string) bool {
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' {
			continue
		}
		return false
	}
	return true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func trimLeadingZeros(s string) string {
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	return s
}

func compareParsed(a, b parsedVersion) int {
	for i := 0; i < 3; i++ {
		if cmp := compareNumericString(a.core[i], b.core[i]); cmp != 0 {
			return cmp
		}
	}
	if len(a.pre) == 0 && len(b.pre) == 0 {
		return 0
	}
	if len(a.pre) == 0 {
		return 1
	}
	if len(b.pre) == 0 {
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		aNumeric := allDigits(a.pre[i])
		bNumeric := allDigits(b.pre[i])
		switch {
		case aNumeric && bNumeric:
			if cmp := compareNumericString(trimLeadingZeros(a.pre[i]), trimLeadingZeros(b.pre[i])); cmp != 0 {
				return cmp
			}
		case aNumeric:
			return -1
		case bNumeric:
			return 1
		default:
			if a.pre[i] < b.pre[i] {
				return -1
			}
			if a.pre[i] > b.pre[i] {
				return 1
			}
		}
	}
	switch {
	case len(a.pre) < len(b.pre):
		return -1
	case len(a.pre) > len(b.pre):
		return 1
	default:
		return 0
	}
}

func compareNumericString(a, b string) int {
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func versionInRange(version, min, max string) bool {
	if min != "" {
		if CompareVersions(version, min) < 0 {
			return false
		}
	}
	if max != "" {
		if CompareVersions(version, max) >= 0 {
			return false
		}
	}
	return true
}

func CompareVersions(a, b string) int {
	pa, errA := parseVersion(a)
	pb, errB := parseVersion(b)
	if errA != nil || errB != nil {
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		default:
			return 0
		}
	}
	return compareParsed(pa, pb)
}
