package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidPath     = errors.New("invalid group path")
	ErrGroupExists     = errors.New("group already exists")
	ErrGroupNotFound   = errors.New("group not found")
	ErrNoParent        = errors.New("parent group not found")
	ErrDepthExceeded   = errors.New("group depth limit exceeded")
	ErrGroupBusy       = errors.New("group still has children or tasks")
	ErrInvalidLimit    = errors.New("invalid limit value")
	ErrUnknownResource = errors.New("unknown resource kind")
	ErrInvalidAmount   = errors.New("invalid charge amount")
	ErrLimitExceeded   = errors.New("resource limit exceeded")
	ErrInvalidTask     = errors.New("invalid task id")
	ErrTaskExists      = errors.New("task already attached to this group")
	ErrTaskNotFound    = errors.New("task not attached")
	ErrTaskLimit       = errors.New("group task limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	RootPath = "/"

	ResourceCPU    = "cpu"
	ResourceMemory = "memory"
	ResourcePids   = "pids"

	snapshotVersion = 1
	maxInt64        = int64(1<<63 - 1)
)

// Config carries the nesting and fan-out limits of one tree.
type Config struct {
	MaxDepth         int
	MaxTasksPerGroup int
}

// Limits maps a resource kind to its upper bound; a zero value means no bound.
type Limits map[string]int64

// Pressure reports whether a group has been driven past its effective bound.
type Pressure struct {
	Reclaiming bool
	Resource   string
	Usage      int64
	Limit      int64
}

// Stats is a snapshot of the tree counters.
type Stats struct {
	Groups    int
	Tasks     int
	Charged   int64
	Rejected  int64
	Pressured int
}

type group struct {
	path             string
	parent           string
	children         map[string]struct{}
	tasks            map[string]struct{}
	limits           map[string]int64
	usage            map[string]int64
	pressure         bool
	pressureResource string
}

// CgroupLimitTree keeps the control group hierarchy together with limits and usage.
type CgroupLimitTree struct {
	mu       sync.RWMutex
	cfg      Config
	groups   map[string]*group
	tasks    map[string]string
	charged  int64
	rejected int64
}

type snapshotPayload struct {
	Version  int             `json:"version"`
	Charged  int64           `json:"charged"`
	Rejected int64           `json:"rejected"`
	Groups   []snapshotGroup `json:"groups"`
}

type snapshotGroup struct {
	Path             string           `json:"path"`
	Parent           string           `json:"parent,omitempty"`
	Limits           map[string]int64 `json:"limits,omitempty"`
	Usage            map[string]int64 `json:"usage,omitempty"`
	Tasks            []string         `json:"tasks,omitempty"`
	Pressure         bool             `json:"pressure,omitempty"`
	PressureResource string           `json:"pressure_resource,omitempty"`
}

func NewCgroupLimitTree(cfg Config) *CgroupLimitTree {
	t := &CgroupLimitTree{
		cfg:    cfg,
		groups: make(map[string]*group),
		tasks:  make(map[string]string),
	}
	t.groups[RootPath] = newGroup(RootPath, "")
	return t
}

func newGroup(path, parent string) *group {
	return &group{
		path:     path,
		parent:   parent,
		children: make(map[string]struct{}),
		tasks:    make(map[string]struct{}),
		limits:   make(map[string]int64),
		usage:    make(map[string]int64),
	}
}

func (t *CgroupLimitTree) Create(path string, limits Limits) error {
	segments, err := splitPath(path)
	if err != nil {
		return err
	}
	if len(segments) > t.cfg.MaxDepth {
		return ErrDepthExceeded
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, ok := t.groups[path]; ok {
		return ErrGroupExists
	}
	parent := parentOf(path)
	if parent != "" {
		if _, ok := t.groups[parent]; !ok {
			return ErrNoParent
		}
	}
	normalized, err := normalizeLimits(limits)
	if err != nil {
		return err
	}

	g := newGroup(path, parent)
	g.limits = normalized
	t.groups[path] = g
	if parent != "" {
		t.groups[parent].children[path] = struct{}{}
	}
	return nil
}

func (t *CgroupLimitTree) Remove(path string) error {
	if _, err := splitPath(path); err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	g, ok := t.groups[path]
	if !ok || path == RootPath {
		return ErrGroupNotFound
	}
	if len(g.children) != 0 || len(g.tasks) != 0 {
		return ErrGroupBusy
	}

	delete(t.groups, path)
	if parent, ok := t.groups[g.parent]; ok {
		delete(parent.children, path)
	}
	return nil
}

func (t *CgroupLimitTree) SetLimit(path, resource string, value int64) error {
	if !validResource(resource) {
		return ErrUnknownResource
	}
	if value < 0 {
		return ErrInvalidLimit
	}
	if _, err := splitPath(path); err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	g, ok := t.groups[path]
	if !ok {
		return ErrGroupNotFound
	}
	if path == RootPath && value > 0 {
		return ErrInvalidLimit
	}
	if value == 0 {
		delete(g.limits, resource)
	} else {
		g.limits[resource] = value
	}
	return nil
}

func (t *CgroupLimitTree) Attach(path, task string) error {
	if _, err := splitPath(path); err != nil {
		return err
	}
	if strings.TrimSpace(task) == "" {
		return ErrInvalidTask
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	g, ok := t.groups[path]
	if !ok {
		return ErrGroupNotFound
	}
	if oldPath, attached := t.tasks[task]; attached {
		if oldPath == path {
			return ErrTaskExists
		}
	}
	if len(g.tasks) >= t.cfg.MaxTasksPerGroup {
		return ErrTaskLimit
	}

	if oldPath, attached := t.tasks[task]; attached {
		if oldGroup, ok := t.groups[oldPath]; ok {
			delete(oldGroup.tasks, task)
		}
	}
	g.tasks[task] = struct{}{}
	t.tasks[task] = path
	return nil
}

func (t *CgroupLimitTree) Detach(task string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	path, ok := t.tasks[task]
	if !ok {
		return ErrTaskNotFound
	}
	if g, ok := t.groups[path]; ok {
		delete(g.tasks, task)
	}
	delete(t.tasks, task)
	return nil
}

func (t *CgroupLimitTree) Effective(path, resource string) (int64, error) {
	if !validResource(resource) {
		return 0, ErrUnknownResource
	}
	if _, err := splitPath(path); err != nil {
		return 0, err
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	g, ok := t.groups[path]
	if !ok {
		return 0, ErrGroupNotFound
	}
	return t.effectiveLocked(g, resource), nil
}

func (t *CgroupLimitTree) Charge(path, resource string, amount int64) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	if !validResource(resource) {
		return ErrUnknownResource
	}
	if _, err := splitPath(path); err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	target, ok := t.groups[path]
	if !ok {
		return ErrGroupNotFound
	}
	chain := make([]*group, 0)
	for g := target; ; g = t.groups[g.parent] {
		chain = append(chain, g)
		if g.path == RootPath {
			break
		}
		if g.parent == "" || t.groups[g.parent] == nil {
			return ErrGroupNotFound
		}
	}
	for left, right := 0, len(chain)-1; left < right; left, right = left+1, right-1 {
		chain[left], chain[right] = chain[right], chain[left]
	}

	type pendingCharge struct {
		g       *group
		next    int64
		crossed bool
	}
	pending := make([]pendingCharge, 0, len(chain))
	haveLimit := false
	effectiveLimit := int64(0)
	for _, g := range chain {
		if limit, ok := g.limits[resource]; ok && limit > 0 {
			if !haveLimit || limit < effectiveLimit {
				haveLimit = true
				effectiveLimit = limit
			}
		}
		current := g.usage[resource]
		next, ok := addPositive(current, amount)
		if !ok {
			return ErrInvalidAmount
		}
		crossed := haveLimit && next > effectiveLimit
		pending = append(pending, pendingCharge{g: g, next: next, crossed: crossed})
	}

	for _, p := range pending {
		if p.crossed && resource != ResourceCPU {
			if t.rejected >= maxInt64 {
				t.rejected = maxInt64
			} else {
				t.rejected++
			}
			return ErrLimitExceeded
		}
	}

	nextCharged, ok := addPositive(t.charged, amount)
	if !ok {
		return ErrInvalidAmount
	}
	for _, p := range pending {
		p.g.usage[resource] = p.next
	}
	t.charged = nextCharged
	for _, p := range pending {
		if p.crossed {
			p.g.pressure = true
			p.g.pressureResource = ResourceCPU
		}
	}
	return nil
}

func (t *CgroupLimitTree) Usage(path, resource string) (int64, bool) {
	if !validResource(resource) {
		return 0, false
	}
	if _, err := splitPath(path); err != nil {
		return 0, false
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	g, ok := t.groups[path]
	if !ok {
		return 0, false
	}
	return g.usage[resource], true
}

func (t *CgroupLimitTree) Pressure(path string) (Pressure, error) {
	if _, err := splitPath(path); err != nil {
		return Pressure{}, err
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	g, ok := t.groups[path]
	if !ok {
		return Pressure{}, ErrGroupNotFound
	}
	if !g.pressure {
		return Pressure{}, nil
	}
	return Pressure{
		Reclaiming: true,
		Resource:   g.pressureResource,
		Usage:      g.usage[g.pressureResource],
		Limit:      t.effectiveLocked(g, g.pressureResource),
	}, nil
}

func (t *CgroupLimitTree) Stats() Stats {
	t.mu.RLock()
	defer t.mu.RUnlock()

	pressured := 0
	for _, g := range t.groups {
		if g.pressure {
			pressured++
		}
	}
	return Stats{
		Groups:    len(t.groups),
		Tasks:     len(t.tasks),
		Charged:   t.charged,
		Rejected:  t.rejected,
		Pressured: pressured,
	}
}

func (t *CgroupLimitTree) Snapshot() ([]byte, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	paths := make([]string, 0, len(t.groups))
	for path := range t.groups {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	payload := snapshotPayload{
		Version:  snapshotVersion,
		Charged:  t.charged,
		Rejected: t.rejected,
		Groups:   make([]snapshotGroup, 0, len(paths)),
	}
	for _, path := range paths {
		g := t.groups[path]
		limitsCopy := make(map[string]int64, len(g.limits))
		for resource, value := range g.limits {
			limitsCopy[resource] = value
		}
		usageCopy := make(map[string]int64, len(g.usage))
		for resource, value := range g.usage {
			usageCopy[resource] = value
		}
		tasks := make([]string, 0, len(g.tasks))
		for task := range g.tasks {
			tasks = append(tasks, task)
		}
		sort.Strings(tasks)
		payload.Groups = append(payload.Groups, snapshotGroup{
			Path:             path,
			Parent:           g.parent,
			Limits:           limitsCopy,
			Usage:            usageCopy,
			Tasks:            tasks,
			Pressure:         g.pressure,
			PressureResource: g.pressureResource,
		})
	}
	return json.Marshal(payload)
}

func (t *CgroupLimitTree) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Charged < 0 || payload.Rejected < 0 {
		return ErrBadSnapshot
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	groups := make(map[string]*group, len(payload.Groups))
	rootSeen := false
	for _, sg := range payload.Groups {
		segments, err := splitPath(sg.Path)
		if err != nil || len(segments) > t.cfg.MaxDepth {
			return ErrBadSnapshot
		}
		if _, exists := groups[sg.Path]; exists {
			return ErrBadSnapshot
		}
		if sg.Path == RootPath {
			if rootSeen || sg.Parent != "" {
				return ErrBadSnapshot
			}
			rootSeen = true
		}

		limits := make(map[string]int64)
		for resource, value := range sg.Limits {
			if !validResource(resource) || value < 0 {
				return ErrBadSnapshot
			}
			if sg.Path == RootPath && value > 0 {
				return ErrBadSnapshot
			}
			if value > 0 {
				limits[resource] = value
			}
		}
		usage := make(map[string]int64)
		for resource, value := range sg.Usage {
			if !validResource(resource) || value < 0 {
				return ErrBadSnapshot
			}
			usage[resource] = value
		}
		if sg.Pressure {
			if sg.PressureResource != ResourceCPU {
				return ErrBadSnapshot
			}
		} else if sg.PressureResource != "" {
			return ErrBadSnapshot
		}

		g := newGroup(sg.Path, sg.Parent)
		g.limits = limits
		g.usage = usage
		g.pressure = sg.Pressure
		g.pressureResource = sg.PressureResource
		groups[sg.Path] = g
	}
	if !rootSeen {
		return ErrBadSnapshot
	}

	for _, sg := range payload.Groups {
		if sg.Path == RootPath {
			continue
		}
		wantParent := parentOf(sg.Path)
		if sg.Parent != wantParent {
			return ErrBadSnapshot
		}
		parent, ok := groups[wantParent]
		if !ok {
			return ErrBadSnapshot
		}
		groups[sg.Path].parent = wantParent
		parent.children[sg.Path] = struct{}{}
	}

	tasks := make(map[string]string)
	for _, sg := range payload.Groups {
		g := groups[sg.Path]
		for _, task := range sg.Tasks {
			if strings.TrimSpace(task) == "" {
				return ErrBadSnapshot
			}
			if _, exists := tasks[task]; exists {
				return ErrBadSnapshot
			}
			if len(g.tasks) >= t.cfg.MaxTasksPerGroup {
				return ErrBadSnapshot
			}
			g.tasks[task] = struct{}{}
			tasks[task] = sg.Path
		}
	}

	t.groups = groups
	t.tasks = tasks
	t.charged = payload.Charged
	t.rejected = payload.Rejected
	return nil
}

func (t *CgroupLimitTree) effectiveLocked(g *group, resource string) int64 {
	haveLimit := false
	limit := int64(0)
	for current := g; current != nil; current = t.groups[current.parent] {
		if value, ok := current.limits[resource]; ok && value > 0 {
			if !haveLimit || value < limit {
				haveLimit = true
				limit = value
			}
		}
		if current.path == RootPath {
			break
		}
	}
	if !haveLimit {
		return 0
	}
	return limit
}

func validResource(resource string) bool {
	switch resource {
	case ResourceCPU, ResourceMemory, ResourcePids:
		return true
	default:
		return false
	}
}

func normalizeLimits(limits Limits) (map[string]int64, error) {
	normalized := make(map[string]int64)
	for resource, value := range limits {
		if !validResource(resource) {
			return nil, ErrUnknownResource
		}
		if value < 0 {
			return nil, ErrInvalidLimit
		}
		if value > 0 {
			normalized[resource] = value
		}
	}
	return normalized, nil
}

func splitPath(path string) ([]string, error) {
	if path == RootPath {
		return nil, nil
	}
	if !strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return nil, ErrInvalidPath
	}
	segments := strings.Split(path[1:], "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return nil, ErrInvalidPath
		}
	}
	return segments, nil
}

func parentOf(path string) string {
	if path == RootPath {
		return ""
	}
	index := strings.LastIndexByte(path, '/')
	if index <= 0 {
		return RootPath
	}
	return path[:index]
}

func addPositive(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > maxInt64-b {
		return 0, false
	}
	return a + b, true
}
