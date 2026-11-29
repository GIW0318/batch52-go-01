package task

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidPath   = errors.New("invalid mount path")
	ErrMountExists   = errors.New("mount point already exists")
	ErrMountNotFound = errors.New("mount point not found")
	ErrNoParent      = errors.New("parent mount point not found")
	ErrDepthExceeded = errors.New("mount depth limit exceeded")
	ErrMountLimit    = errors.New("mount count limit exceeded")
	ErrRootProtected = errors.New("root mount cannot be removed or moved")
	ErrMountBusy     = errors.New("mount point still has children")
	ErrBadMode       = errors.New("invalid propagation mode")
	ErrNotBindable   = errors.New("mount is not bindable")
	ErrBadTarget     = errors.New("invalid move target")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

const (
	RootPath = "/"

	ModeShared  = "shared"
	ModeSlave   = "slave"
	ModePrivate = "private"

	EventMount       = "mount"
	EventUnmount     = "unmount"
	EventUnmountLazy = "unmount-lazy"
	EventBind        = "bind"
	EventMove        = "move"
	EventPropagation = "propagation"
)

// Flags marks mount attributes that survive bind and move operations.
type Flags uint32

const (
	FlagReadOnly Flags = 1 << iota
	FlagNoExec
	FlagUnbindable
)

// Config carries the hard limits of one mount namespace tree.
type Config struct {
	MaxMounts        int
	MaxDepth         int
	MaxEventsPerPath int
}

// Mount is the externally visible state of one mount point.
type Mount struct {
	Path   string
	Source string
	Flags  Flags
	Mode   string
}

// Event is one recorded mutation together with the mounts that received it.
type Event struct {
	Seq     int64
	Kind    string
	Path    string
	Targets []string
}

// Stats is a snapshot of the tree counters.
type Stats struct {
	Mounts int
	Groups int
	Events int
}

type mountNode struct {
	Path   string
	Source string
	Flags  Flags
	Mode   string
	Group  int // peer group for a shared mount
	Master int // upstream peer group for a slave mount
}

// MountPropagationTree stores the mount hierarchy and its peer groups.
type MountPropagationTree struct {
	mu sync.Mutex

	cfg       Config
	mounts    map[string]*mountNode
	events    []Event
	nextSeq   int64
	nextGroup int
}

func NewMountPropagationTree(cfg Config) *MountPropagationTree {
	cfg = normalizeConfig(cfg)
	t := &MountPropagationTree{
		cfg:     cfg,
		mounts:  make(map[string]*mountNode),
		nextSeq: 1,
	}
	t.mounts[RootPath] = &mountNode{
		Path: RootPath,
		Mode: ModePrivate,
	}
	return t
}

func normalizeConfig(cfg Config) Config {
	if cfg.MaxMounts <= 0 {
		cfg.MaxMounts = 1024
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 64
	}
	if cfg.MaxEventsPerPath <= 0 {
		cfg.MaxEventsPerPath = 64
	}
	return cfg
}

func canonicalPath(p string) (string, bool) {
	if p == "" || p[0] != '/' {
		return "", false
	}
	clean := path.Clean(p)
	if clean != p {
		return "", false
	}
	return clean, true
}

func pathDepth(p string) int {
	if p == RootPath {
		return 0
	}
	return strings.Count(p, "/")
}

func parentPath(p string) string {
	if p == RootPath {
		return ""
	}
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return RootPath
	}
	return p[:i]
}

func pathWithin(p, root string) bool {
	if root == RootPath {
		return true
	}
	return p == root || strings.HasPrefix(p, root+"/")
}

func rebasePath(src, dst, p string) string {
	if p == src {
		return dst
	}
	if src == RootPath {
		if dst == RootPath {
			return p
		}
		return dst + p
	}
	suffix := p[len(src):]
	if suffix == "" {
		return dst
	}
	return dst + suffix
}

func sortedUnique(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if p != "" {
			set[p] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func validMode(mode string) bool {
	switch mode {
	case ModeShared, ModeSlave, ModePrivate:
		return true
	default:
		return false
	}
}

func validEventKind(kind string) bool {
	switch kind {
	case EventMount, EventUnmount, EventUnmountLazy, EventBind, EventMove, EventPropagation:
		return true
	default:
		return false
	}
}

func (t *MountPropagationTree) appendEventLocked(kind, eventPath string, targets []string) {
	ev := Event{
		Seq:     t.nextSeq,
		Kind:    kind,
		Path:    eventPath,
		Targets: sortedUnique(targets),
	}
	t.nextSeq++
	t.events = append(t.events, ev)

	limit := t.cfg.MaxEventsPerPath
	count := 0
	for _, existing := range t.events {
		if existing.Path == eventPath {
			count++
		}
	}
	if count > limit {
		for i, existing := range t.events {
			if existing.Path == eventPath {
				copy(t.events[i:], t.events[i+1:])
				t.events[len(t.events)-1] = Event{}
				t.events = t.events[:len(t.events)-1]
				break
			}
		}
	}
}

func (t *MountPropagationTree) subtreeLocked(root string) []*mountNode {
	nodes := make([]*mountNode, 0)
	for p, n := range t.mounts {
		if pathWithin(p, root) {
			nodes = append(nodes, n)
		}
	}
	sort.Slice(nodes, func(i, j int) bool {
		di, dj := pathDepth(nodes[i].Path), pathDepth(nodes[j].Path)
		if di != dj {
			return di < dj
		}
		return nodes[i].Path < nodes[j].Path
	})
	return nodes
}

func (t *MountPropagationTree) propagationTargetsLocked(path string, exclude map[string]bool) []string {
	node, ok := t.mounts[path]
	if !ok || node.Mode != ModeShared {
		return nil
	}

	group := node.Group
	targets := make([]string, 0)
	for p, candidate := range t.mounts {
		if p == path || exclude[p] {
			continue
		}
		if candidate.Mode == ModeShared && candidate.Group == group {
			targets = append(targets, p)
			continue
		}
		if candidate.Mode == ModeSlave && candidate.Master == group {
			targets = append(targets, p)
		}
	}
	return sortedUnique(targets)
}

func (t *MountPropagationTree) targetsForNodesLocked(nodes []*mountNode, exclude map[string]bool) []string {
	targets := make([]string, 0)
	for _, node := range nodes {
		targets = append(targets, t.propagationTargetsLocked(node.Path, exclude)...)
	}
	return sortedUnique(targets)
}

func (t *MountPropagationTree) Mount(path, source string, flags Flags) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	canonical, ok := canonicalPath(path)
	if !ok {
		return ErrInvalidPath
	}
	path = canonical
	if _, exists := t.mounts[path]; exists {
		return ErrMountExists
	}

	parent := parentPath(path)
	if _, exists := t.mounts[parent]; !exists {
		return ErrNoParent
	}
	if pathDepth(path) > t.cfg.MaxDepth {
		return ErrDepthExceeded
	}
	if len(t.mounts) >= t.cfg.MaxMounts {
		return ErrMountLimit
	}

	t.mounts[path] = &mountNode{
		Path:   path,
		Source: source,
		Flags:  flags,
		Mode:   ModePrivate,
	}
	t.appendEventLocked(EventMount, path, nil)
	return nil
}

func (t *MountPropagationTree) Unmount(path string, lazy bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	canonical, ok := canonicalPath(path)
	if !ok {
		return ErrInvalidPath
	}
	path = canonical
	if path == RootPath {
		return ErrRootProtected
	}
	if _, exists := t.mounts[path]; !exists {
		return ErrMountNotFound
	}

	subtree := t.subtreeLocked(path)
	if !lazy {
		if len(subtree) > 1 {
			return ErrMountBusy
		}
		targets := t.propagationTargetsLocked(path, nil)
		delete(t.mounts, path)
		t.appendEventLocked(EventUnmount, path, targets)
		return nil
	}

	exclude := make(map[string]bool, len(subtree))
	for _, node := range subtree {
		exclude[node.Path] = true
	}
	targets := t.targetsForNodesLocked(subtree, exclude)
	for _, node := range subtree {
		delete(t.mounts, node.Path)
	}
	t.appendEventLocked(EventUnmountLazy, path, targets)
	return nil
}

func (t *MountPropagationTree) SetPropagation(path, mode string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !validMode(mode) {
		return ErrBadMode
	}
	canonical, ok := canonicalPath(path)
	if !ok {
		return ErrInvalidPath
	}
	path = canonical
	node, exists := t.mounts[path]
	if !exists {
		return ErrMountNotFound
	}
	if path == RootPath && mode != ModePrivate {
		return ErrRootProtected
	}

	oldMode := node.Mode
	oldGroup := node.Group
	var targets []string

	switch mode {
	case ModePrivate:
		node.Mode = ModePrivate
		node.Group = 0
		node.Master = 0
	case ModeShared:
		if oldMode != ModeShared {
			t.nextGroup++
			node.Group = t.nextGroup
			node.Master = 0
		}
		node.Mode = ModeShared
		targets = t.propagationTargetsLocked(path, nil)
	case ModeSlave:
		master := node.Master
		switch oldMode {
		case ModeShared:
			if oldGroup > 0 {
				master = oldGroup
			}
		case ModePrivate:
			master = 0
			if parent, ok := t.mounts[parentPath(path)]; ok {
				if parent.Mode == ModeShared {
					master = parent.Group
				} else if parent.Mode == ModeSlave {
					master = parent.Master
				}
			}
		}
		node.Mode = ModeSlave
		node.Group = 0
		node.Master = master
	}

	t.appendEventLocked(EventPropagation, path, targets)
	return nil
}

func cloneForBind(src *mountNode, dst string) *mountNode {
	cloned := &mountNode{
		Path:   dst,
		Source: src.Source,
		Flags:  src.Flags,
		Mode:   src.Mode,
	}
	if src.Mode == ModeShared {
		cloned.Group = src.Group
	}
	if src.Mode == ModeSlave {
		cloned.Master = src.Master
	}
	return cloned
}

func (t *MountPropagationTree) Bind(src, dst string, recursive bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	srcCanonical, ok := canonicalPath(src)
	if !ok {
		return ErrInvalidPath
	}
	dstCanonical, ok := canonicalPath(dst)
	if !ok {
		return ErrInvalidPath
	}
	src, dst = srcCanonical, dstCanonical

	srcNode, exists := t.mounts[src]
	if !exists {
		return ErrMountNotFound
	}
	if srcNode.Flags&FlagUnbindable != 0 {
		return ErrNotBindable
	}
	if _, exists := t.mounts[dst]; exists {
		return ErrMountExists
	}
	parent := parentPath(dst)
	if _, exists := t.mounts[parent]; !exists {
		return ErrNoParent
	}

	sourceNodes := []*mountNode{srcNode}
	if recursive {
		sourceNodes = t.subtreeLocked(src)
	}

	additions := make([]*mountNode, 0, len(sourceNodes))
	exclude := make(map[string]bool, len(sourceNodes))
	for _, node := range sourceNodes {
		newPath := rebasePath(src, dst, node.Path)
		if pathDepth(newPath) > t.cfg.MaxDepth {
			return ErrDepthExceeded
		}
		if _, exists := t.mounts[newPath]; exists {
			return ErrMountExists
		}
		cloned := cloneForBind(node, newPath)
		additions = append(additions, cloned)
		exclude[newPath] = true
	}
	if len(t.mounts)+len(additions) > t.cfg.MaxMounts {
		return ErrMountLimit
	}

	for _, node := range additions {
		t.mounts[node.Path] = node
	}
	targets := t.targetsForNodesLocked(additions, exclude)
	t.appendEventLocked(EventBind, dst, targets)
	return nil
}

func (t *MountPropagationTree) Move(src, dst string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	srcCanonical, ok := canonicalPath(src)
	if !ok {
		return ErrInvalidPath
	}
	dstCanonical, ok := canonicalPath(dst)
	if !ok {
		return ErrInvalidPath
	}
	src, dst = srcCanonical, dstCanonical

	if src == RootPath {
		return ErrRootProtected
	}
	if _, exists := t.mounts[src]; !exists {
		return ErrMountNotFound
	}
	if pathWithin(dst, src) {
		return ErrBadTarget
	}
	if _, exists := t.mounts[dst]; exists {
		return ErrMountExists
	}
	parent := parentPath(dst)
	if _, exists := t.mounts[parent]; !exists {
		return ErrNoParent
	}

	moved := t.subtreeLocked(src)
	type movePair struct {
		node *mountNode
		path string
	}
	pairs := make([]movePair, 0, len(moved))
	exclude := make(map[string]bool, len(moved))
	for _, node := range moved {
		newPath := rebasePath(src, dst, node.Path)
		if pathDepth(newPath) > t.cfg.MaxDepth {
			return ErrDepthExceeded
		}
		if _, exists := t.mounts[newPath]; exists && !pathWithin(newPath, src) {
			return ErrMountExists
		}
		pairs = append(pairs, movePair{node: node, path: newPath})
		exclude[newPath] = true
	}

	for _, pair := range pairs {
		delete(t.mounts, pair.node.Path)
	}
	for _, pair := range pairs {
		pair.node.Path = pair.path
		t.mounts[pair.path] = pair.node
	}

	for i := range t.events {
		changed := false
		for j, target := range t.events[i].Targets {
			if pathWithin(target, src) {
				t.events[i].Targets[j] = rebasePath(src, dst, target)
				changed = true
			}
		}
		if changed {
			t.events[i].Targets = sortedUnique(t.events[i].Targets)
		}
	}

	targets := t.targetsForNodesLocked(moved, exclude)
	t.appendEventLocked(EventMove, dst, targets)
	return nil
}

func (t *MountPropagationTree) Peers(path string) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	canonical, ok := canonicalPath(path)
	if !ok {
		return nil, ErrInvalidPath
	}
	node, exists := t.mounts[canonical]
	if !exists {
		return nil, ErrMountNotFound
	}
	if node.Mode != ModeShared {
		return nil, nil
	}

	peers := make([]string, 0)
	for p, candidate := range t.mounts {
		if p == canonical {
			continue
		}
		if candidate.Mode == ModeShared && candidate.Group == node.Group {
			peers = append(peers, p)
		}
	}
	return sortedUnique(peers), nil
}

func (t *MountPropagationTree) Propagate(path string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	canonical, ok := canonicalPath(path)
	if !ok {
		return nil
	}
	node, exists := t.mounts[canonical]
	if !exists || node.Mode != ModeShared {
		return nil
	}
	return t.propagationTargetsLocked(canonical, nil)
}

func (t *MountPropagationTree) Events(since int64) []Event {
	t.mu.Lock()
	defer t.mu.Unlock()

	events := make([]Event, 0)
	for _, event := range t.events {
		if event.Seq <= since {
			continue
		}
		copied := event
		if event.Targets != nil {
			copied.Targets = append([]string(nil), event.Targets...)
		}
		events = append(events, copied)
	}
	return events
}

func (t *MountPropagationTree) MountAt(path string) (Mount, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	canonical, ok := canonicalPath(path)
	if !ok {
		return Mount{}, false
	}
	node, exists := t.mounts[canonical]
	if !exists {
		return Mount{}, false
	}
	return Mount{
		Path:   node.Path,
		Source: node.Source,
		Flags:  node.Flags,
		Mode:   node.Mode,
	}, true
}

func (t *MountPropagationTree) Stats() Stats {
	t.mu.Lock()
	defer t.mu.Unlock()

	groups := make(map[int]struct{})
	for _, node := range t.mounts {
		if node.Mode == ModeShared {
			groups[node.Group] = struct{}{}
		}
	}
	return Stats{
		Mounts: len(t.mounts),
		Groups: len(groups),
		Events: len(t.events),
	}
}

type snapshotMount struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Flags  Flags  `json:"flags"`
	Mode   string `json:"mode"`
	Group  int    `json:"group,omitempty"`
	Master int    `json:"master,omitempty"`
}

type snapshotData struct {
	Version   int             `json:"version"`
	Mounts    []snapshotMount `json:"mounts"`
	Events    []Event         `json:"events"`
	NextSeq   int64           `json:"next_seq"`
	NextGroup int             `json:"next_group"`
}

func (t *MountPropagationTree) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	paths := make([]string, 0, len(t.mounts))
	for p := range t.mounts {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	mounts := make([]snapshotMount, 0, len(paths))
	for _, p := range paths {
		node := t.mounts[p]
		mounts = append(mounts, snapshotMount{
			Path:   node.Path,
			Source: node.Source,
			Flags:  node.Flags,
			Mode:   node.Mode,
			Group:  node.Group,
			Master: node.Master,
		})
	}

	events := make([]Event, len(t.events))
	for i, event := range t.events {
		events[i] = event
		if event.Targets != nil {
			events[i].Targets = append([]string(nil), event.Targets...)
		}
	}

	data, err := json.Marshal(snapshotData{
		Version:   1,
		Mounts:    mounts,
		Events:    events,
		NextSeq:   t.nextSeq,
		NextGroup: t.nextGroup,
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (t *MountPropagationTree) Restore(data []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != 1 || snapshot.NextSeq < 1 || snapshot.NextGroup < 0 {
		return ErrBadSnapshot
	}

	mounts := make(map[string]*mountNode, len(snapshot.Mounts))
	maxGroup := 0
	maxMaster := 0
	for _, saved := range snapshot.Mounts {
		canonical, ok := canonicalPath(saved.Path)
		if !ok || canonical != saved.Path {
			return ErrBadSnapshot
		}
		if _, exists := mounts[canonical]; exists {
			return ErrBadSnapshot
		}
		if !validMode(saved.Mode) {
			return ErrBadSnapshot
		}
		if saved.Group < 0 || saved.Master < 0 {
			return ErrBadSnapshot
		}
		switch saved.Mode {
		case ModePrivate:
			if saved.Group != 0 || saved.Master != 0 {
				return ErrBadSnapshot
			}
		case ModeShared:
			if saved.Group <= 0 || saved.Master != 0 {
				return ErrBadSnapshot
			}
		case ModeSlave:
			if saved.Group != 0 {
				return ErrBadSnapshot
			}
		}
		if saved.Group > maxGroup {
			maxGroup = saved.Group
		}
		if saved.Master > maxMaster {
			maxMaster = saved.Master
		}
		mounts[canonical] = &mountNode{
			Path:   canonical,
			Source: saved.Source,
			Flags:  saved.Flags,
			Mode:   saved.Mode,
			Group:  saved.Group,
			Master: saved.Master,
		}
	}

	root, ok := mounts[RootPath]
	if !ok || root.Mode != ModePrivate {
		return ErrBadSnapshot
	}
	if len(mounts) > t.cfg.MaxMounts {
		return ErrBadSnapshot
	}
	if snapshot.NextGroup < maxGroup || snapshot.NextGroup < maxMaster {
		return ErrBadSnapshot
	}

	for p := range mounts {
		if p == RootPath {
			continue
		}
		if _, exists := mounts[parentPath(p)]; !exists {
			return ErrBadSnapshot
		}
		if pathDepth(p) > t.cfg.MaxDepth {
			return ErrBadSnapshot
		}
	}

	events := make([]Event, len(snapshot.Events))
	perPath := make(map[string]int)
	var previousSeq int64
	for i, event := range snapshot.Events {
		if event.Seq <= previousSeq || event.Seq >= snapshot.NextSeq {
			return ErrBadSnapshot
		}
		if !validEventKind(event.Kind) {
			return ErrBadSnapshot
		}
		eventPath, ok := canonicalPath(event.Path)
		if !ok || eventPath != event.Path {
			return ErrBadSnapshot
		}
		for _, target := range event.Targets {
			canonical, ok := canonicalPath(target)
			if !ok || canonical != target {
				return ErrBadSnapshot
			}
		}
		perPath[event.Path]++
		if perPath[event.Path] > t.cfg.MaxEventsPerPath {
			return ErrBadSnapshot
		}
		previousSeq = event.Seq
		events[i] = event
		if event.Targets != nil {
			events[i].Targets = append([]string(nil), event.Targets...)
		}
	}

	t.mounts = mounts
	t.events = events
	t.nextSeq = snapshot.NextSeq
	t.nextGroup = snapshot.NextGroup
	return nil
}
