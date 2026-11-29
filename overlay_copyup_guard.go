package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig   = errors.New("invalid guard config")
	ErrInvalidLayer    = errors.New("invalid layer")
	ErrTooManyLayers   = errors.New("too many layers")
	ErrPathTooLong     = errors.New("path too long")
	ErrPathNotFound    = errors.New("path not found")
	ErrInvalidOp       = errors.New("invalid operation")
	ErrWhiteoutBlocks  = errors.New("whiteout blocks access")
	ErrNotInUpper      = errors.New("path not present in upper layer")
	ErrNothingToHide   = errors.New("no lower entry to hide")
	ErrInvalidWhiteout = errors.New("invalid whiteout kind")
	ErrUpperFull       = errors.New("upper layer size limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	OpRead   Op = "read"
	OpWrite  Op = "write"
	OpCreate Op = "create"
	OpRemove Op = "remove"

	ViewMerged View = "merged"
	ViewUpper  View = "upper"

	WhiteoutChar  = "char"
	WhiteoutXattr = "xattr"

	setIDMask       = uint32(0o7000)
	snapshotVersion = 1
)

// GuardConfig carries the hard limits and the lower to upper owner mapping.
type GuardConfig struct {
	MaxLayers         int
	MaxPathLen        int
	UpperLimitBytes   int64
	MaxHardlinkCopies int
	OwnerMap          map[int]int
}

// Layer is one stacked filesystem layer. Index zero is the writable layer.
type Layer struct {
	ID       string
	Index    int
	Writable bool
}

// Entry is one file or directory stored in a layer.
type Entry struct {
	Path         string
	Mode         uint32
	UID          int
	GID          int
	Size         int64
	NLink        int
	Inode        uint64
	Capabilities []string
	Content      []byte
	IsDir        bool
}

// Op is a requested filesystem operation.
type Op string

// View selects which layer stack is inspected.
type View string

// CopyPlan describes what a write to path would need to copy up.
type CopyPlan struct {
	Path              string
	Op                Op
	Needed            bool
	Source            string
	Target            string
	StripSetID        bool
	StripCapabilities bool
	RewriteOwner      bool
	BreakHardlinks    bool
}

// Result is the outcome of one CopyUp call.
type Result struct {
	Path           string
	Copied         bool
	Source         string
	Target         string
	Bytes          int
	Stripped       []string
	NLink          int
	HardlinkCopies int
	UID            int
	GID            int
	Mode           uint32
}

// Report summarises the consistency of one path or of the whole upper layer.
type Report struct {
	Path       string
	Consistent bool
	Layers     int
	UpperBytes int64
	Issues     []string
}

// OverlayCopyUpGuard decides what a copy-up must carry and what it must drop.
type OverlayCopyUpGuard struct {
	mu        sync.RWMutex
	cfg       GuardConfig
	layers    []Layer
	entries   map[string]map[string]Entry
	whiteouts map[string]string
	opaque    map[string]struct{}
	nextInode uint64
}

type snapshotWhiteout struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type snapshotData struct {
	Version    int                `json:"version"`
	Upper      []Entry            `json:"upper"`
	Whiteouts  []snapshotWhiteout `json:"whiteouts"`
	OpaqueDirs []string           `json:"opaque_dirs"`
}

func NewOverlayCopyUpGuard(cfg GuardConfig) *OverlayCopyUpGuard {
	cfg.OwnerMap = cloneOwnerMap(cfg.OwnerMap)
	return &OverlayCopyUpGuard{
		cfg:       cfg,
		entries:   make(map[string]map[string]Entry),
		whiteouts: make(map[string]string),
		opaque:    make(map[string]struct{}),
	}
}

func (g *OverlayCopyUpGuard) AddLayer(l Layer) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	if len(g.layers) >= g.cfg.MaxLayers {
		return ErrTooManyLayers
	}
	if strings.TrimSpace(l.ID) == "" || l.Index < 0 {
		return ErrInvalidLayer
	}
	if _, ok := g.layerByIDLocked(l.ID); ok {
		return ErrInvalidLayer
	}
	if l.Index != len(g.layers) {
		return ErrInvalidLayer
	}
	if l.Index == 0 {
		if !l.Writable {
			return ErrInvalidLayer
		}
	} else if l.Writable {
		return ErrInvalidLayer
	}

	g.layers = append(g.layers, l)
	g.entries[l.ID] = make(map[string]Entry)
	return nil
}

func (g *OverlayCopyUpGuard) AddEntry(layerID string, e Entry) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	layer, ok := g.layerByIDLocked(layerID)
	if !ok {
		return ErrInvalidLayer
	}
	key, err := g.normalizePath(e.Path)
	if err != nil {
		return err
	}
	if e.Size < 0 {
		return ErrInvalidConfig
	}

	e = cloneEntry(e)
	e.Path = key
	if e.Content != nil {
		e.Size = int64(len(e.Content))
	}

	if layer.Writable {
		old, exists := g.entries[layerID][key]
		base := g.upperBytesLocked()
		if exists {
			base -= entryBytes(old)
		}
		if exceedsLimit(base, entryBytes(e), g.cfg.UpperLimitBytes) {
			return ErrUpperFull
		}
	}
	g.entries[layerID][key] = e
	return nil
}

func (g *OverlayCopyUpGuard) DetachLayer(layerID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	pos := -1
	for i, l := range g.layers {
		if l.ID == layerID {
			pos = i
			break
		}
	}
	if pos < 0 || g.layers[pos].Writable {
		return ErrInvalidLayer
	}

	g.layers = append(g.layers[:pos], g.layers[pos+1:]...)
	delete(g.entries, layerID)
	for i := range g.layers {
		g.layers[i].Index = i
	}
	return nil
}

func (g *OverlayCopyUpGuard) Resolve(raw string) (Layer, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return Layer{}, err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return Layer{}, err
	}
	return g.resolveLocked(key)
}

func (g *OverlayCopyUpGuard) Plan(raw string, op Op) (CopyPlan, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return CopyPlan{}, err
	}
	if !validOp(op) {
		return CopyPlan{}, ErrInvalidOp
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return CopyPlan{}, err
	}

	plan := CopyPlan{Path: key, Op: op}
	upper, hasUpper := g.upperLayerLocked()
	if hasUpper {
		if _, ok := g.entries[upper.ID][key]; ok {
			plan.Source = upper.ID
			plan.Target = upper.ID
			return plan, nil
		}
	}

	if _, blocked := g.whiteouts[key]; blocked {
		return CopyPlan{}, ErrWhiteoutBlocks
	}

	layer, e, found := g.resolveLowerLocked(key)
	if found {
		plan.Source = layer.ID
		if hasUpper {
			plan.Target = upper.ID
		}
		if op == OpWrite {
			if !hasUpper {
				return CopyPlan{}, ErrNotInUpper
			}
			plan.Needed = true
			g.fillPlanLocked(&plan, layer.ID, e)
		}
		return plan, nil
	}

	if op == OpCreate {
		if !hasUpper {
			return CopyPlan{}, ErrNotInUpper
		}
		plan.Target = upper.ID
		return plan, nil
	}
	return CopyPlan{}, ErrPathNotFound
}

func (g *OverlayCopyUpGuard) Allow(raw string, op Op) error {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	if !validOp(op) {
		return ErrInvalidOp
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return err
	}

	upper, hasUpper := g.upperLayerLocked()
	if hasUpper {
		if _, ok := g.entries[upper.ID][key]; ok {
			return nil
		}
	}
	if _, blocked := g.whiteouts[key]; blocked {
		return ErrWhiteoutBlocks
	}

	layer, e, found := g.resolveLowerLocked(key)
	switch op {
	case OpRead, OpRemove:
		if !found {
			return ErrPathNotFound
		}
		return nil
	case OpCreate:
		if !hasUpper {
			return ErrNotInUpper
		}
		return nil
	case OpWrite:
		if !found {
			return ErrPathNotFound
		}
		if !hasUpper {
			return ErrNotInUpper
		}
		prep := g.prepareCopyLocked(key, layer, e, upper)
		if exceedsLimit(g.upperBytesLocked(), prep.bytes, g.cfg.UpperLimitBytes) {
			return ErrUpperFull
		}
		return nil
	default:
		return ErrInvalidOp
	}
}

func (g *OverlayCopyUpGuard) CopyUp(raw string) (Result, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return Result{}, err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return Result{}, err
	}
	upper, hasUpper := g.upperLayerLocked()
	if !hasUpper {
		return Result{}, ErrNotInUpper
	}

	if e, ok := g.entries[upper.ID][key]; ok {
		return Result{
			Path:   key,
			Copied: false,
			Source: upper.ID,
			Target: upper.ID,
			NLink:  e.NLink,
			UID:    e.UID,
			GID:    e.GID,
			Mode:   e.Mode,
		}, nil
	}
	if _, blocked := g.whiteouts[key]; blocked {
		return Result{}, ErrWhiteoutBlocks
	}

	layer, source, found := g.resolveLowerLocked(key)
	if !found {
		return Result{}, ErrPathNotFound
	}
	prep := g.prepareCopyLocked(key, layer, source, upper)
	if exceedsLimit(g.upperBytesLocked(), prep.bytes, g.cfg.UpperLimitBytes) {
		return Result{}, ErrUpperFull
	}

	requested := prep.requested
	if prep.breakHardlinks {
		for i := range prep.items {
			prep.items[i].Inode = g.allocateInodeLocked()
			prep.items[i].NLink = 1
			if prep.items[i].Path == key {
				requested = prep.items[i]
			}
		}
	}
	for _, e := range prep.items {
		g.entries[upper.ID][e.Path] = e
	}

	return Result{
		Path:           key,
		Copied:         true,
		Source:         layer.ID,
		Target:         upper.ID,
		Bytes:          resultBytes(source),
		Stripped:       prep.stripped,
		NLink:          requested.NLink,
		HardlinkCopies: prep.hardlinkCopies,
		UID:            requested.UID,
		GID:            requested.GID,
		Mode:           requested.Mode,
	}, nil
}

func (g *OverlayCopyUpGuard) Whiteout(raw string, kind string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return err
	}
	if kind != WhiteoutChar && kind != WhiteoutXattr {
		return ErrInvalidWhiteout
	}
	if _, exists := g.whiteouts[key]; exists {
		return nil
	}
	if !g.lowerExistsLocked(key) {
		return ErrNothingToHide
	}
	g.whiteouts[key] = kind
	return nil
}

func (g *OverlayCopyUpGuard) Opaque(raw string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return err
	}
	upper, ok := g.upperLayerLocked()
	if !ok {
		return ErrNotInUpper
	}
	e, ok := g.entries[upper.ID][key]
	if !ok || !e.IsDir {
		return ErrNotInUpper
	}
	g.opaque[key] = struct{}{}
	return nil
}

func (g *OverlayCopyUpGuard) Visible(raw string, view View) (bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return false, err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return false, err
	}
	_, ok, err := g.entryAtLocked(key, view)
	return ok, err
}

func (g *OverlayCopyUpGuard) EntryAt(raw string, view View) (Entry, bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return Entry{}, false, err
	}
	key, err := g.normalizePath(raw)
	if err != nil {
		return Entry{}, false, err
	}
	return g.entryAtLocked(key, view)
}

func (g *OverlayCopyUpGuard) Verify(raw string) (Report, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return Report{}, err
	}
	report := Report{
		Layers:     len(g.layers),
		UpperBytes: g.upperBytesLocked(),
	}
	if raw != "" {
		key, err := g.normalizePath(raw)
		if err != nil {
			return Report{}, err
		}
		report.Path = key
	}

	var issues []string
	if report.UpperBytes > g.cfg.UpperLimitBytes {
		issues = append(issues, fmt.Sprintf("upper layer uses %d bytes, limit %d", report.UpperBytes, g.cfg.UpperLimitBytes))
	}
	for p, kind := range g.whiteouts {
		if kind != WhiteoutChar && kind != WhiteoutXattr {
			issues = append(issues, fmt.Sprintf("whiteout %q has invalid kind %q", p, kind))
		}
		if !g.lowerExistsLocked(p) {
			issues = append(issues, fmt.Sprintf("whiteout %q has no lower entry", p))
		}
	}
	for dir := range g.opaque {
		upper, ok := g.upperLayerLocked()
		if !ok {
			issues = append(issues, fmt.Sprintf("opaque directory %q has no upper layer", dir))
			continue
		}
		e, ok := g.entries[upper.ID][dir]
		if !ok || !e.IsDir {
			issues = append(issues, fmt.Sprintf("opaque marker %q does not name an upper directory", dir))
		}
	}
	sort.Strings(issues)
	report.Issues = issues
	report.Consistent = len(issues) == 0
	return report, nil
}

func (g *OverlayCopyUpGuard) Sweep() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for p := range g.whiteouts {
		if !g.lowerExistsLocked(p) {
			delete(g.whiteouts, p)
			removed++
		}
	}
	return removed
}

func (g *OverlayCopyUpGuard) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if err := g.validateConfig(); err != nil {
		return nil, err
	}
	upper, ok := g.upperLayerLocked()
	if !ok {
		return nil, ErrNotInUpper
	}

	keys := make([]string, 0, len(g.entries[upper.ID]))
	for p := range g.entries[upper.ID] {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	data := snapshotData{Version: snapshotVersion}
	data.Upper = make([]Entry, 0, len(keys))
	for _, p := range keys {
		e := cloneEntry(g.entries[upper.ID][p])
		e.Path = p
		data.Upper = append(data.Upper, e)
	}

	whiteoutPaths := make([]string, 0, len(g.whiteouts))
	for p := range g.whiteouts {
		whiteoutPaths = append(whiteoutPaths, p)
	}
	sort.Strings(whiteoutPaths)
	data.Whiteouts = make([]snapshotWhiteout, 0, len(whiteoutPaths))
	for _, p := range whiteoutPaths {
		data.Whiteouts = append(data.Whiteouts, snapshotWhiteout{Path: p, Kind: g.whiteouts[p]})
	}

	for p := range g.opaque {
		data.OpaqueDirs = append(data.OpaqueDirs, p)
	}
	sort.Strings(data.OpaqueDirs)

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return payload, nil
}

func (g *OverlayCopyUpGuard) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfig(); err != nil {
		return err
	}
	upper, ok := g.upperLayerLocked()
	if !ok {
		return ErrBadSnapshot
	}

	upperEntries := make(map[string]Entry, len(snapshot.Upper))
	var upperBytes int64
	for _, rawEntry := range snapshot.Upper {
		key, err := g.normalizePath(rawEntry.Path)
		if err != nil || rawEntry.Size < 0 {
			return ErrBadSnapshot
		}
		if _, exists := upperEntries[key]; exists {
			return ErrBadSnapshot
		}
		e := cloneEntry(rawEntry)
		e.Path = key
		upperEntries[key] = e
		if exceedsLimit(upperBytes, entryBytes(e), g.cfg.UpperLimitBytes) {
			return ErrUpperFull
		}
		upperBytes += entryBytes(e)
	}

	whiteouts := make(map[string]string, len(snapshot.Whiteouts))
	for _, w := range snapshot.Whiteouts {
		key, err := g.normalizePath(w.Path)
		if err != nil || (w.Kind != WhiteoutChar && w.Kind != WhiteoutXattr) {
			return ErrBadSnapshot
		}
		if _, exists := whiteouts[key]; exists {
			return ErrBadSnapshot
		}
		whiteouts[key] = w.Kind
	}

	opaque := make(map[string]struct{}, len(snapshot.OpaqueDirs))
	for _, rawDir := range snapshot.OpaqueDirs {
		key, err := g.normalizePath(rawDir)
		if err != nil {
			return ErrBadSnapshot
		}
		if _, exists := opaque[key]; exists {
			return ErrBadSnapshot
		}
		e, ok := upperEntries[key]
		if !ok || !e.IsDir {
			return ErrBadSnapshot
		}
		opaque[key] = struct{}{}
	}

	g.entries[upper.ID] = upperEntries
	g.whiteouts = whiteouts
	g.opaque = opaque
	g.nextInode = 0
	return nil
}

func (g *OverlayCopyUpGuard) validateConfig() error {
	if g.cfg.MaxLayers <= 0 || g.cfg.MaxPathLen <= 0 || g.cfg.UpperLimitBytes < 0 || g.cfg.MaxHardlinkCopies < 0 {
		return ErrInvalidConfig
	}
	return nil
}

func (g *OverlayCopyUpGuard) normalizePath(raw string) (string, error) {
	if len(raw) > g.cfg.MaxPathLen {
		return "", ErrPathTooLong
	}
	if raw == "" || strings.IndexByte(raw, 0) >= 0 {
		return "", ErrPathNotFound
	}
	p := raw
	for strings.HasPrefix(p, "/") {
		p = p[1:]
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", ErrPathNotFound
	}
	if len(p) > g.cfg.MaxPathLen {
		return "", ErrPathTooLong
	}
	return p, nil
}

func (g *OverlayCopyUpGuard) layerByIDLocked(id string) (Layer, bool) {
	for _, l := range g.layers {
		if l.ID == id {
			return l, true
		}
	}
	return Layer{}, false
}

func (g *OverlayCopyUpGuard) upperLayerLocked() (Layer, bool) {
	for _, l := range g.layers {
		if l.Writable {
			return l, true
		}
	}
	return Layer{}, false
}

func (g *OverlayCopyUpGuard) resolveLocked(key string) (Layer, error) {
	for _, l := range g.layers {
		if l.Writable {
			if _, ok := g.entries[l.ID][key]; ok {
				return l, nil
			}
			if _, blocked := g.whiteouts[key]; blocked {
				return Layer{}, ErrWhiteoutBlocks
			}
			continue
		}
		if g.hiddenByOpaqueLocked(key) {
			return Layer{}, ErrPathNotFound
		}
		if _, ok := g.entries[l.ID][key]; ok {
			return l, nil
		}
	}
	if _, blocked := g.whiteouts[key]; blocked {
		return Layer{}, ErrWhiteoutBlocks
	}
	return Layer{}, ErrPathNotFound
}

func (g *OverlayCopyUpGuard) resolveLowerLocked(key string) (Layer, Entry, bool) {
	if g.hiddenByOpaqueLocked(key) {
		return Layer{}, Entry{}, false
	}
	for _, l := range g.layers {
		if l.Writable {
			continue
		}
		if e, ok := g.entries[l.ID][key]; ok {
			return l, e, true
		}
	}
	return Layer{}, Entry{}, false
}

func (g *OverlayCopyUpGuard) entryAtLocked(key string, view View) (Entry, bool, error) {
	upper, hasUpper := g.upperLayerLocked()
	if view == ViewUpper {
		if hasUpper {
			if e, ok := g.entries[upper.ID][key]; ok {
				return cloneEntry(e), true, nil
			}
		}
		return Entry{}, false, nil
	}
	if view != ViewMerged {
		return Entry{}, false, ErrInvalidOp
	}
	if hasUpper {
		if e, ok := g.entries[upper.ID][key]; ok {
			return cloneEntry(e), true, nil
		}
	}
	if _, blocked := g.whiteouts[key]; blocked {
		return Entry{}, false, nil
	}
	_, e, found := g.resolveLowerLocked(key)
	if !found {
		return Entry{}, false, nil
	}
	return cloneEntry(e), true, nil
}

func (g *OverlayCopyUpGuard) hiddenByOpaqueLocked(key string) bool {
	for dir := range g.opaque {
		if isDescendant(key, dir) {
			return true
		}
	}
	return false
}

func (g *OverlayCopyUpGuard) lowerExistsLocked(key string) bool {
	for _, l := range g.layers {
		if l.Writable {
			continue
		}
		if _, ok := g.entries[l.ID][key]; ok {
			return true
		}
	}
	return false
}

func (g *OverlayCopyUpGuard) fillPlanLocked(plan *CopyPlan, layerID string, e Entry) {
	plan.StripSetID = e.Mode&setIDMask != 0
	plan.StripCapabilities = len(e.Capabilities) > 0
	plan.RewriteOwner = g.ownerMappedLocked(e)
	plan.BreakHardlinks = g.breakHardlinksNeededLocked(layerID, e)
}

type copyPreparation struct {
	items          []Entry
	requested      Entry
	stripped       []string
	bytes          int64
	breakHardlinks bool
	hardlinkCopies int
}

func (g *OverlayCopyUpGuard) prepareCopyLocked(key string, layer Layer, source Entry, upper Layer) copyPreparation {
	breakLinks := g.breakHardlinksNeededLocked(layer.ID, source)
	candidates := []string{key}
	if breakLinks && source.Inode != 0 {
		family := make([]string, 0)
		for p, e := range g.entries[layer.ID] {
			if p != key && e.Inode == source.Inode {
				family = append(family, p)
			}
		}
		sort.Strings(family)
		for _, p := range family {
			if _, exists := g.entries[upper.ID][p]; exists {
				continue
			}
			if !g.pathStaysInLayerLocked(p, layer.ID) {
				continue
			}
			candidates = append(candidates, p)
		}
	}
	sort.Strings(candidates)

	prep := copyPreparation{breakHardlinks: breakLinks}
	for _, p := range candidates {
		if _, exists := g.entries[upper.ID][p]; exists {
			continue
		}
		src, ok := g.entries[layer.ID][p]
		if !ok {
			continue
		}
		dst := g.transformEntryLocked(src, source)
		dst.Path = p
		prep.items = append(prep.items, dst)
		prep.bytes = saturatingAdd(prep.bytes, entryBytes(dst))
		if p == key {
			prep.requested = dst
			prep.stripped = strippedFor(src)
		}
	}
	if breakLinks {
		prep.hardlinkCopies = len(prep.items)
	}
	return prep
}

func (g *OverlayCopyUpGuard) transformEntryLocked(src Entry, requested Entry) Entry {
	dst := cloneEntry(src)
	dst.Mode &^= setIDMask
	dst.Capabilities = nil
	if mapped, ok := g.cfg.OwnerMap[dst.UID]; ok {
		dst.UID = mapped
	}
	if mapped, ok := g.cfg.OwnerMap[dst.GID]; ok {
		dst.GID = mapped
	}
	if dst.Inode == requested.Inode && dst.Content == nil && requested.Content != nil {
		dst.Content = append([]byte(nil), requested.Content...)
	}
	if dst.Content != nil {
		dst.Size = int64(len(dst.Content))
	}
	return dst
}

func (g *OverlayCopyUpGuard) ownerMappedLocked(e Entry) bool {
	if _, ok := g.cfg.OwnerMap[e.UID]; ok {
		return true
	}
	_, ok := g.cfg.OwnerMap[e.GID]
	return ok
}

func (g *OverlayCopyUpGuard) breakHardlinksNeededLocked(layerID string, e Entry) bool {
	if e.NLink > g.cfg.MaxHardlinkCopies && e.NLink > 0 {
		return true
	}
	if e.Inode == 0 {
		return false
	}
	count := 0
	for _, candidate := range g.entries[layerID] {
		if candidate.Inode == e.Inode {
			count++
		}
	}
	return count > g.cfg.MaxHardlinkCopies
}

func (g *OverlayCopyUpGuard) pathStaysInLayerLocked(key, layerID string) bool {
	if _, blocked := g.whiteouts[key]; blocked {
		return false
	}
	for _, l := range g.layers {
		if l.Writable {
			if _, ok := g.entries[l.ID][key]; ok {
				return false
			}
			continue
		}
		if g.hiddenByOpaqueLocked(key) {
			return false
		}
		if _, ok := g.entries[l.ID][key]; ok {
			return l.ID == layerID
		}
	}
	return false
}

func (g *OverlayCopyUpGuard) upperBytesLocked() int64 {
	upper, ok := g.upperLayerLocked()
	if !ok {
		return 0
	}
	var total int64
	for _, e := range g.entries[upper.ID] {
		total += entryBytes(e)
	}
	return total
}

func (g *OverlayCopyUpGuard) allocateInodeLocked() uint64 {
	if g.nextInode == 0 {
		var max uint64
		for _, layerEntries := range g.entries {
			for _, e := range layerEntries {
				if e.Inode > max {
					max = e.Inode
				}
			}
		}
		g.nextInode = max
	}
	for {
		g.nextInode++
		if g.nextInode == 0 {
			continue
		}
		if !g.inodeInUseLocked(g.nextInode) {
			return g.nextInode
		}
	}
}

func (g *OverlayCopyUpGuard) inodeInUseLocked(inode uint64) bool {
	for _, layerEntries := range g.entries {
		for _, e := range layerEntries {
			if e.Inode == inode {
				return true
			}
		}
	}
	return false
}

func cloneEntry(e Entry) Entry {
	e.Content = append([]byte(nil), e.Content...)
	e.Capabilities = append([]string(nil), e.Capabilities...)
	return e
}

func cloneOwnerMap(src map[int]int) map[int]int {
	if src == nil {
		return nil
	}
	dst := make(map[int]int, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func entryBytes(e Entry) int64 {
	if e.IsDir {
		return 0
	}
	n := int64(len(e.Content))
	if e.Size > n {
		n = e.Size
	}
	if n < 0 {
		return 0
	}
	return n
}

func exceedsLimit(base, addition, limit int64) bool {
	if base < 0 || addition < 0 || base > limit {
		return true
	}
	return addition > limit-base
}

func saturatingAdd(a, b int64) int64 {
	const maxInt64 = int64(^uint64(0) >> 1)
	if b > 0 && a > maxInt64-b {
		return maxInt64
	}
	return a + b
}

func resultBytes(e Entry) int {
	if e.IsDir {
		return 0
	}
	if e.Content != nil {
		return len(e.Content)
	}
	if e.Size > 0 && e.Size <= int64(^uint(0)>>1) {
		return int(e.Size)
	}
	return 0
}

func strippedFor(e Entry) []string {
	var stripped []string
	if e.Mode&0o4000 != 0 {
		stripped = append(stripped, "setuid")
	}
	if e.Mode&0o2000 != 0 {
		stripped = append(stripped, "setgid")
	}
	if e.Mode&0o1000 != 0 {
		stripped = append(stripped, "sticky")
	}
	if len(e.Capabilities) > 0 {
		stripped = append(stripped, "capabilities")
	}
	return stripped
}

func validOp(op Op) bool {
	switch op {
	case OpRead, OpWrite, OpCreate, OpRemove:
		return true
	default:
		return false
	}
}

func isDescendant(child, dir string) bool {
	return child != dir && strings.HasPrefix(child, dir+"/")
}
