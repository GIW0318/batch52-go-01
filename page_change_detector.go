package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	stdhtml "html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTarget   = errors.New("target requires id and url")
	ErrTargetExists    = errors.New("target already registered")
	ErrTargetLimit     = errors.New("target capacity reached")
	ErrUnknownTarget   = errors.New("target not registered")
	ErrInvalidInterval = errors.New("interval must be positive")
	ErrUnknownVersion  = errors.New("change version is not pending")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	defaultMaxTargets        = 128
	defaultMaxVersions       = 50
	defaultMaxDiffBlocks     = 100
	defaultMaxNoiseSelectors = 20
	defaultInterval          = time.Minute
	defaultBackoffBase       = 5 * time.Second
	defaultBackoffMax        = 5 * time.Minute

	snapshotFormat = "page-change-detector-v1"
)

// Hash is the normalized fingerprint of a block or a whole document.
type Hash string

// Target is one monitored page.
type Target struct {
	ID       string
	URL      string
	Interval time.Duration
}

// Block is one addressable fragment of a page.
type Block struct {
	Key  string
	HTML string
}

// Document is the block view of one fetched page.
type Document struct {
	Blocks []Block
}

// ChangeKind classifies one block-level change.
type ChangeKind int

const (
	ChangeNone ChangeKind = iota
	ChangeAdded
	ChangeRemoved
	ChangeModified
)

// BlockDiff is the change of one block between two fetches.
type BlockDiff struct {
	Key    string
	Kind   ChangeKind
	Before Hash
	After  Hash
}

// Diff is the pending change set of one target.
type Diff struct {
	TargetID string
	Version  Hash
	Blocks   []BlockDiff
	FirstAt  time.Time
	LastAt   time.Time
	Acked    bool
}

// Outcome is the result handed to the polling scheduler.
type Outcome int

const (
	FetchOK Outcome = iota
	FetchError
)

// Stats is a point-in-time summary of the detector.
type Stats struct {
	Targets  int
	Pending  int
	Diffs    int
	Versions int
	Backoffs int
	Skipped  int
}

// Config bounds the detector. Zero values fall back to defaults.
type Config struct {
	MaxTargets        int
	MaxVersions       int
	MaxDiffBlocks     int
	MaxNoiseSelectors int
	DefaultInterval   time.Duration
	BackoffBase       time.Duration
	BackoffMax        time.Duration
}

type versionRecord struct {
	Version Hash
	At      time.Time
	Blocks  map[string]Hash
}

type targetState struct {
	target Target

	noise []string

	blocks     map[string]Hash
	blockHTML  map[string]string
	history    []versionRecord
	pending    []Diff
	version    Hash
	nextRun    time.Time
	scheduleAt time.Time

	backoffSteps int
}

// PageChangeDetector tracks per-block versions and polling schedules.
type PageChangeDetector struct {
	mu      sync.Mutex
	cfg     Config
	now     time.Time
	targets map[string]*targetState
	skipped int
}

func NewPageChangeDetector(cfg Config) *PageChangeDetector {
	return &PageChangeDetector{
		cfg:     normalizeConfig(cfg),
		targets: make(map[string]*targetState),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.MaxTargets <= 0 {
		cfg.MaxTargets = defaultMaxTargets
	}
	if cfg.MaxVersions <= 0 {
		cfg.MaxVersions = defaultMaxVersions
	}
	if cfg.MaxDiffBlocks <= 0 {
		cfg.MaxDiffBlocks = defaultMaxDiffBlocks
	}
	if cfg.MaxNoiseSelectors <= 0 {
		cfg.MaxNoiseSelectors = defaultMaxNoiseSelectors
	}
	if cfg.DefaultInterval <= 0 {
		cfg.DefaultInterval = defaultInterval
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = defaultBackoffBase
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = defaultBackoffMax
	}
	if cfg.BackoffMax < cfg.BackoffBase {
		cfg.BackoffMax = cfg.BackoffBase
	}
	return cfg
}

func (det *PageChangeDetector) SetNow(now time.Time) {
	det.mu.Lock()
	defer det.mu.Unlock()

	det.now = now
	for _, st := range det.targets {
		if st.scheduleAt.IsZero() && st.nextRun.IsZero() {
			st.scheduleAt = now
			st.nextRun = now.Add(st.target.Interval)
		}
	}
}

func (det *PageChangeDetector) AddTarget(id string, target Target) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	if strings.TrimSpace(id) == "" || strings.TrimSpace(target.URL) == "" {
		return ErrInvalidTarget
	}
	if _, ok := det.targets[id]; ok {
		return ErrTargetExists
	}
	if len(det.targets) >= det.cfg.MaxTargets {
		return ErrTargetLimit
	}

	interval := target.Interval
	if interval <= 0 {
		interval = det.cfg.DefaultInterval
	}
	target.ID = id
	target.Interval = interval

	st := &targetState{
		target:    target,
		blocks:    make(map[string]Hash),
		blockHTML: make(map[string]string),
	}
	if !det.now.IsZero() {
		st.scheduleAt = det.now
		st.nextRun = det.now.Add(interval)
	}
	det.targets[id] = st
	return nil
}

func (det *PageChangeDetector) SetNoise(id string, selectors []string) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return ErrUnknownTarget
	}

	noise := make([]string, 0, len(selectors))
	seen := make(map[string]struct{}, len(selectors))
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			continue
		}
		if _, duplicate := seen[selector]; duplicate {
			continue
		}
		seen[selector] = struct{}{}
		noise = append(noise, selector)
		if len(noise) == det.cfg.MaxNoiseSelectors {
			break
		}
	}
	st.noise = noise

	blocks := make(map[string]Hash, len(st.blocks))
	blockHTML := make(map[string]string, len(st.blockHTML))
	for key, hash := range st.blocks {
		html := st.blockHTML[key]
		if matchesAnySelector(noise, key, html) {
			continue
		}
		blocks[key] = hash
		blockHTML[key] = html
	}
	st.blocks = blocks
	st.blockHTML = blockHTML

	pending := st.pending[:0]
	for _, diff := range st.pending {
		filtered := make([]BlockDiff, 0, len(diff.Blocks))
		for _, block := range diff.Blocks {
			if matchesAnySelector(noise, block.Key, st.blockHTML[block.Key]) {
				continue
			}
			filtered = append(filtered, block)
		}
		if len(filtered) == 0 {
			continue
		}
		diff.Blocks = filtered
		pending = append(pending, diff)
	}
	st.pending = pending
	return nil
}

func (det *PageChangeDetector) Ingest(id string, doc Document, at time.Time) (Diff, error) {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return Diff{}, ErrUnknownTarget
	}
	if at.IsZero() {
		at = det.now
		if at.IsZero() {
			at = time.Now()
		}
	}
	st.scheduleAt = at
	st.nextRun = at.Add(st.target.Interval)

	current, currentHTML := normalizeDocument(doc)
	filteredAny := false
	if len(st.noise) != 0 {
		blocks := make(map[string]Hash, len(current))
		blockHTML := make(map[string]string, len(currentHTML))
		for key, hash := range current {
			html := currentHTML[key]
			if matchesAnySelector(st.noise, key, html) {
				filteredAny = true
				continue
			}
			blocks[key] = hash
			blockHTML[key] = html
		}
		current, currentHTML = blocks, blockHTML
	}

	// A poll containing only noise must not look like every real block was
	// removed. The first poll is still allowed to establish an empty baseline.
	if filteredAny && len(current) == 0 && len(st.history) != 0 {
		version := st.version
		if version == "" {
			version = documentVersion(st.blocks)
		}
		return Diff{TargetID: id, Version: version, FirstAt: at, LastAt: at}, nil
	}

	version := documentVersion(current)
	if len(st.history) == 0 {
		st.blocks = current
		st.blockHTML = currentHTML
		st.version = version
		st.history = append(st.history, versionRecord{
			Version: version,
			At:      at,
			Blocks:  cloneHashes(current),
		})
		return Diff{TargetID: id, Version: version, FirstAt: at, LastAt: at}, nil
	}

	allChanges := blockChanges(st.blocks, current)
	incoming := allChanges
	if len(incoming) > det.cfg.MaxDiffBlocks {
		det.skipped += len(incoming) - det.cfg.MaxDiffBlocks
		incoming = incoming[:det.cfg.MaxDiffBlocks]
	}

	pendingBlocks := pendingBlockCount(st.pending)
	accepted := make(map[string]BlockDiff, len(incoming))
	unmatched := make([]BlockDiff, 0, len(incoming))
	touched := make(map[int]struct{})

	for _, change := range incoming {
		index := pendingIndexForKey(st.pending, change.Key)
		if index >= 0 {
			accepted[change.Key] = change
			touched[index] = struct{}{}
			continue
		}
		if pendingBlocks >= det.cfg.MaxDiffBlocks {
			det.skipped++
			continue
		}
		pendingBlocks++
		accepted[change.Key] = change
		unmatched = append(unmatched, change)
	}

	for index := range touched {
		diff := &st.pending[index]
		for key, change := range accepted {
			if pendingHasKey(diff.Blocks, key) {
				updatePendingBlock(diff.Blocks, change)
			}
		}
		diff.Version = version
		diff.LastAt = at
		diff.Acked = false
	}

	if len(unmatched) != 0 {
		st.pending = append(st.pending, Diff{
			TargetID: id,
			Version:  version,
			Blocks:   append([]BlockDiff(nil), unmatched...),
			FirstAt:  at,
			LastAt:   at,
		})
	}

	st.blocks = current
	st.blockHTML = currentHTML
	st.version = version
	st.history = append(st.history, versionRecord{
		Version: version,
		At:      at,
		Blocks:  cloneHashes(current),
	})
	if len(st.history) > det.cfg.MaxVersions {
		keepFrom := len(st.history) - det.cfg.MaxVersions
		st.history = append([]versionRecord(nil), st.history[keepFrom:]...)
	}

	out := Diff{
		TargetID: id,
		Version:  version,
		FirstAt:  at,
		LastAt:   at,
	}
	for _, change := range incoming {
		if _, ok := accepted[change.Key]; ok {
			out.Blocks = append(out.Blocks, change)
		}
	}
	for index := range touched {
		if st.pending[index].FirstAt.Before(out.FirstAt) {
			out.FirstAt = st.pending[index].FirstAt
		}
	}
	return out, nil
}

func (det *PageChangeDetector) Fingerprint(doc Document) (Hash, error) {
	blocks, _ := normalizeDocument(doc)
	return documentVersion(blocks), nil
}

func (det *PageChangeDetector) Changes(id string, since time.Time) ([]Diff, error) {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return nil, ErrUnknownTarget
	}

	changes := make([]Diff, 0, len(st.pending))
	for _, diff := range st.pending {
		if diff.Acked || diff.LastAt.Before(since) {
			continue
		}
		changes = append(changes, cloneDiff(diff))
	}
	return changes, nil
}

func (det *PageChangeDetector) SetInterval(id string, d time.Duration) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return ErrUnknownTarget
	}
	if d <= 0 {
		return ErrInvalidInterval
	}

	st.target.Interval = d
	if st.backoffSteps == 0 {
		base := st.scheduleAt
		if base.IsZero() {
			base = det.now
		}
		if !base.IsZero() {
			st.nextRun = base.Add(d)
		}
	}
	return nil
}

func (det *PageChangeDetector) Backoff(id string, outcome Outcome) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return ErrUnknownTarget
	}

	now := det.now
	if now.IsZero() {
		now = time.Now()
	}

	var delay time.Duration
	if outcome == FetchOK {
		st.backoffSteps = 0
		delay = st.target.Interval
	} else {
		st.backoffSteps++
		delay = backoffDelay(det.cfg.BackoffBase, det.cfg.BackoffMax, st.backoffSteps)
	}
	st.scheduleAt = now
	st.nextRun = now.Add(delay)
	return nil
}

func (det *PageChangeDetector) Ack(id string, version Hash) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return ErrUnknownTarget
	}

	found := false
	pending := st.pending[:0]
	for _, diff := range st.pending {
		if diff.Version == version {
			found = true
			continue
		}
		pending = append(pending, diff)
	}
	if !found {
		return ErrUnknownVersion
	}
	st.pending = pending
	return nil
}

func (det *PageChangeDetector) NextRun(id string) (time.Time, error) {
	det.mu.Lock()
	defer det.mu.Unlock()

	st, ok := det.targets[id]
	if !ok {
		return time.Time{}, ErrUnknownTarget
	}
	if st.nextRun.IsZero() && !det.now.IsZero() {
		return det.now.Add(st.target.Interval), nil
	}
	return st.nextRun, nil
}

func (det *PageChangeDetector) Stats() Stats {
	det.mu.Lock()
	defer det.mu.Unlock()

	stats := Stats{Targets: len(det.targets), Skipped: det.skipped}
	for _, st := range det.targets {
		stats.Versions += len(st.history)
		stats.Pending += len(st.pending)
		for _, diff := range st.pending {
			stats.Diffs += len(diff.Blocks)
		}
		if st.backoffSteps > 0 {
			stats.Backoffs++
		}
	}
	return stats
}

type snapshotData struct {
	Format  string           `json:"format"`
	Now     time.Time        `json:"now"`
	Skipped int              `json:"skipped"`
	Targets []snapshotTarget `json:"targets"`
}

type snapshotTarget struct {
	ID          string            `json:"id"`
	URL         string            `json:"url"`
	Interval    time.Duration     `json:"interval"`
	Noise       []string          `json:"noise"`
	Blocks      map[string]Hash   `json:"blocks"`
	BlockHTML   map[string]string `json:"block_html"`
	History     []snapshotVersion `json:"history"`
	Pending     []Diff            `json:"pending"`
	Version     Hash              `json:"version"`
	NextRun     time.Time         `json:"next_run"`
	ScheduleAt  time.Time         `json:"schedule_at"`
	BackoffStep int               `json:"backoff_step"`
}

type snapshotVersion struct {
	Version Hash            `json:"version"`
	At      time.Time       `json:"at"`
	Blocks  map[string]Hash `json:"blocks"`
}

func (det *PageChangeDetector) Snapshot() ([]byte, error) {
	det.mu.Lock()
	defer det.mu.Unlock()

	snap := snapshotData{
		Format:  snapshotFormat,
		Now:     det.now,
		Skipped: det.skipped,
		Targets: make([]snapshotTarget, 0, len(det.targets)),
	}
	ids := make([]string, 0, len(det.targets))
	for id := range det.targets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		st := det.targets[id]
		entry := snapshotTarget{
			ID:          id,
			URL:         st.target.URL,
			Interval:    st.target.Interval,
			Noise:       append([]string(nil), st.noise...),
			Blocks:      cloneHashes(st.blocks),
			BlockHTML:   cloneStrings(st.blockHTML),
			History:     make([]snapshotVersion, 0, len(st.history)),
			Pending:     make([]Diff, 0, len(st.pending)),
			Version:     st.version,
			NextRun:     st.nextRun,
			ScheduleAt:  st.scheduleAt,
			BackoffStep: st.backoffSteps,
		}
		for _, record := range st.history {
			entry.History = append(entry.History, snapshotVersion{
				Version: record.Version,
				At:      record.At,
				Blocks:  cloneHashes(record.Blocks),
			})
		}
		for _, diff := range st.pending {
			entry.Pending = append(entry.Pending, cloneDiff(diff))
		}
		snap.Targets = append(snap.Targets, entry)
	}
	return json.Marshal(snap)
}

func (det *PageChangeDetector) Restore(data []byte) error {
	det.mu.Lock()
	defer det.mu.Unlock()

	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil || snap.Format != snapshotFormat || snap.Skipped < 0 {
		return ErrBadSnapshot
	}
	if len(snap.Targets) > det.cfg.MaxTargets {
		return ErrBadSnapshot
	}

	restored := make(map[string]*targetState, len(snap.Targets))
	for _, entry := range snap.Targets {
		if strings.TrimSpace(entry.ID) == "" || strings.TrimSpace(entry.URL) == "" || entry.Interval <= 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := restored[entry.ID]; duplicate {
			return ErrBadSnapshot
		}
		if len(entry.Noise) > det.cfg.MaxNoiseSelectors || len(entry.History) > det.cfg.MaxVersions || entry.BackoffStep < 0 {
			return ErrBadSnapshot
		}
		for _, hash := range entry.Blocks {
			if hash == "" {
				return ErrBadSnapshot
			}
		}
		for _, record := range entry.History {
			if record.Version == "" {
				return ErrBadSnapshot
			}
			for _, hash := range record.Blocks {
				if hash == "" {
					return ErrBadSnapshot
				}
			}
		}

		pendingBlocks := 0
		pendingKeys := make(map[string]struct{})
		pending := make([]Diff, 0, len(entry.Pending))
		for _, diff := range entry.Pending {
			if diff.Acked || diff.Version == "" || len(diff.Blocks) == 0 {
				return ErrBadSnapshot
			}
			if diff.TargetID != "" && diff.TargetID != entry.ID {
				return ErrBadSnapshot
			}
			diff.TargetID = entry.ID
			for _, block := range diff.Blocks {
				if _, duplicate := pendingKeys[block.Key]; duplicate {
					return ErrBadSnapshot
				}
				pendingKeys[block.Key] = struct{}{}
				if !validBlockDiff(block) {
					return ErrBadSnapshot
				}
			}
			pendingBlocks += len(diff.Blocks)
			if pendingBlocks > det.cfg.MaxDiffBlocks {
				return ErrBadSnapshot
			}
			pending = append(pending, cloneDiff(diff))
		}

		version := entry.Version
		if version == "" {
			version = documentVersion(entry.Blocks)
		}
		restored[entry.ID] = &targetState{
			target: Target{
				ID:       entry.ID,
				URL:      entry.URL,
				Interval: entry.Interval,
			},
			noise:        append([]string(nil), entry.Noise...),
			blocks:       cloneHashes(entry.Blocks),
			blockHTML:    cloneStrings(entry.BlockHTML),
			history:      make([]versionRecord, 0, len(entry.History)),
			pending:      pending,
			version:      version,
			nextRun:      entry.NextRun,
			scheduleAt:   entry.ScheduleAt,
			backoffSteps: entry.BackoffStep,
		}
		for _, record := range entry.History {
			restored[entry.ID].history = append(restored[entry.ID].history, versionRecord{
				Version: record.Version,
				At:      record.At,
				Blocks:  cloneHashes(record.Blocks),
			})
		}
	}

	det.targets = restored
	det.now = snap.Now
	det.skipped = snap.Skipped
	return nil
}

func validBlockDiff(block BlockDiff) bool {
	switch block.Kind {
	case ChangeAdded:
		return block.Before == "" && block.After != ""
	case ChangeRemoved:
		return block.Before != "" && block.After == ""
	case ChangeModified:
		return block.Before != "" && block.After != "" && block.Before != block.After
	default:
		return false
	}
}

func backoffDelay(base, max time.Duration, step int) time.Duration {
	if step <= 1 {
		if base > max {
			return max
		}
		return base
	}
	delay := base
	for i := 1; i < step; i++ {
		if delay >= max/2 {
			return max
		}
		delay *= 2
	}
	if delay > max {
		return max
	}
	return delay
}

func pendingBlockCount(pending []Diff) int {
	total := 0
	for _, diff := range pending {
		total += len(diff.Blocks)
	}
	return total
}

func pendingIndexForKey(pending []Diff, key string) int {
	for i := range pending {
		if pendingHasKey(pending[i].Blocks, key) {
			return i
		}
	}
	return -1
}

func pendingHasKey(blocks []BlockDiff, key string) bool {
	for _, block := range blocks {
		if block.Key == key {
			return true
		}
	}
	return false
}

func updatePendingBlock(blocks []BlockDiff, change BlockDiff) {
	for i := range blocks {
		if blocks[i].Key == change.Key {
			blocks[i] = change
			return
		}
	}
}

func cloneDiff(diff Diff) Diff {
	diff.Blocks = append([]BlockDiff(nil), diff.Blocks...)
	return diff
}

func cloneHashes(source map[string]Hash) map[string]Hash {
	cloned := make(map[string]Hash, len(source))
	for key, hash := range source {
		cloned[key] = hash
	}
	return cloned
}

func cloneStrings(source map[string]string) map[string]string {
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func normalizeDocument(doc Document) (map[string]Hash, map[string]string) {
	blocks := make(map[string]Hash, len(doc.Blocks))
	html := make(map[string]string, len(doc.Blocks))
	for _, block := range doc.Blocks {
		canonical := canonicalizeHTML(block.HTML)
		blocks[block.Key] = hashText(canonical)
		html[block.Key] = canonical
	}
	return blocks, html
}

func documentVersion(blocks map[string]Hash) Hash {
	keys := make([]string, 0, len(blocks))
	for key := range blocks {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var canonical strings.Builder
	for _, key := range keys {
		canonical.WriteString(strconv.Itoa(len(key)))
		canonical.WriteByte(':')
		canonical.WriteString(key)
		canonical.WriteByte('=')
		canonical.WriteString(string(blocks[key]))
		canonical.WriteByte('\n')
	}
	return hashText(canonical.String())
}

func hashText(text string) Hash {
	sum := sha256.Sum256([]byte(text))
	return Hash(hex.EncodeToString(sum[:]))
}

func blockChanges(before, after map[string]Hash) []BlockDiff {
	keys := make([]string, 0, len(before)+len(after))
	seen := make(map[string]struct{}, len(before)+len(after))
	for key := range before {
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	for key := range after {
		if _, ok := seen[key]; !ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	changes := make([]BlockDiff, 0, len(keys))
	for _, key := range keys {
		oldHash, existed := before[key]
		newHash, exists := after[key]
		switch {
		case !existed && exists:
			changes = append(changes, BlockDiff{Key: key, Kind: ChangeAdded, After: newHash})
		case existed && !exists:
			changes = append(changes, BlockDiff{Key: key, Kind: ChangeRemoved, Before: oldHash})
		case existed && exists && oldHash != newHash:
			changes = append(changes, BlockDiff{Key: key, Kind: ChangeModified, Before: oldHash, After: newHash})
		}
	}
	return changes
}

var (
	commentPattern    = regexp.MustCompile(`(?s)<!--.*?-->`)
	scriptPattern     = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	stylePattern      = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	scriptTagPattern  = regexp.MustCompile(`(?is)</?script\b[^>]*>`)
	styleTagPattern   = regexp.MustCompile(`(?is)</?style\b[^>]*>`)
	openScriptPattern = regexp.MustCompile(`(?is)<script\b[^>]*>.*$`)
	openStylePattern  = regexp.MustCompile(`(?is)<style\b[^>]*>.*$`)

	isoTimePattern   = regexp.MustCompile(`(?i)\b[0-9]{4}[-/.][0-9]{1,2}[-/.][0-9]{1,2}(?:[T ]+[0-9]{1,2}:[0-9]{2}(?::[0-9]{2})?(?:\.[0-9]+)?(?:Z|[+-][0-9]{2}:?[0-9]{2})?)?\b`)
	cnTimePattern    = regexp.MustCompile(`[0-9]{4}\s*年\s*[0-9]{1,2}\s*月\s*[0-9]{1,2}\s*日(?:\s*[0-9]{1,2}\s*:\s*[0-9]{2}(?::\s*[0-9]{2})?)?`)
	rfcTimePattern   = regexp.MustCompile(`(?i)\b(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun),?\s+[0-9]{1,2}\s+(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+[0-9]{4}\s+[0-9]{1,2}:[0-9]{2}(?::[0-9]{2})?(?:\s+[A-Z]{2,5})?\b`)
	monthTimePattern = regexp.MustCompile(`(?i)\b(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+[0-9]{1,2},?\s+[0-9]{4}(?:\s+[0-9]{1,2}:[0-9]{2}(?::[0-9]{2})?)?\b`)
	clockPattern     = regexp.MustCompile(`(?i)\b[0-9]{1,2}:[0-9]{2}(?::[0-9]{2}(?:\.[0-9]+)?)?(?:\s*(?:[AP]M|UTC|GMT|[A-Z]{2,5}|[+-][0-9]{2}:?[0-9]{2}))?\b`)
	zonePattern      = regexp.MustCompile(`\[timestamp\][ \t]*(?:Z|UTC|GMT|[A-Z]{2,5}|[+-][0-9]{2}:?[0-9]{2})\b`)

	counterLabelPattern = regexp.MustCompile(`(?i)(?:访问次数|访问人数|访问用户|访问量|访客数|访客|浏览量|浏览人数|浏览数|阅读量|阅读数|点击次数|点击量|查看次数|view(?:s|ers?)?|visit(?:s|ors?)?|pageviews?|hits?|访问|浏览|阅读|点击|查看)[ \t]*[:：]?[ \t]*[0-9][0-9,._]*(?:[ \t]*(?:次|人|万|亿))?`)
	counterChineseRear  = regexp.MustCompile(`(?i)\b[0-9][0-9,._]*[ \t]*(?:次|人)?[ \t]*(?:访问|浏览|阅读|点击|查看)(?:次数|量|人数)?`)
	counterEnglishRear  = regexp.MustCompile(`(?i)\b[0-9][0-9,._]*[ \t]+(?:views?|visits?|visitors?|pageviews?|hits?)\b`)

	classAttributePattern = regexp.MustCompile(`(?i)\bclass\s*=\s*"([^"]*)"`)
	idAttributePattern    = regexp.MustCompile(`(?i)\bid\s*=\s*"([^"]*)"`)
)

var allowedAttributes = map[string]struct{}{
	"class": {},
	"href":  {},
	"id":    {},
	"src":   {},
	"title": {},
	"alt":   {},
}

func canonicalizeHTML(input string) string {
	input = stripIgnoredMarkup(input)

	var out strings.Builder
	for i := 0; i < len(input); {
		if input[i] != '<' {
			end := strings.IndexByte(input[i:], '<')
			if end < 0 {
				appendNormalizedText(&out, input[i:])
				break
			}
			appendNormalizedText(&out, input[i:i+end])
			i += end
			continue
		}

		end := findTagEnd(input, i+1)
		if end < 0 {
			appendNormalizedText(&out, input[i:])
			break
		}
		inner := strings.TrimSpace(input[i+1 : end])
		if inner == "" {
			i = end + 1
			continue
		}
		if strings.HasPrefix(inner, "!") || strings.HasPrefix(inner, "?") || strings.HasPrefix(inner, "!--") {
			i = end + 1
			continue
		}
		if strings.HasPrefix(inner, "/") {
			name := readTagName(strings.TrimSpace(inner[1:]))
			if name != "" {
				out.WriteString("</")
				out.WriteString(name)
				out.WriteByte('>')
			}
		} else {
			out.WriteString(canonicalStartTag(inner))
		}
		i = end + 1
	}
	return strings.TrimSpace(out.String())
}

func stripIgnoredMarkup(input string) string {
	for {
		previous := input
		input = commentPattern.ReplaceAllString(input, "")
		input = scriptPattern.ReplaceAllString(input, "")
		input = stylePattern.ReplaceAllString(input, "")
		input = scriptTagPattern.ReplaceAllString(input, "")
		input = styleTagPattern.ReplaceAllString(input, "")
		if input == previous {
			break
		}
	}
	input = openScriptPattern.ReplaceAllString(input, "")
	input = openStylePattern.ReplaceAllString(input, "")
	return input
}

func findTagEnd(input string, from int) int {
	var quote byte
	for i := from; i < len(input); i++ {
		switch input[i] {
		case '\'', '"':
			if quote == 0 {
				quote = input[i]
			} else if quote == input[i] {
				quote = 0
			}
		case '>':
			if quote == 0 {
				return i
			}
		}
	}
	return -1
}

func readTagName(input string) string {
	end := 0
	for end < len(input) && !isSpace(input[end]) && input[end] != '/' && input[end] != '>' {
		end++
	}
	if end == 0 {
		return ""
	}
	return strings.ToLower(input[:end])
}

func canonicalStartTag(inner string) string {
	inner = strings.TrimSpace(inner)
	selfClosing := strings.HasSuffix(inner, "/")
	if selfClosing {
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "/"))
	}

	nameEnd := 0
	for nameEnd < len(inner) && !isSpace(inner[nameEnd]) && inner[nameEnd] != '/' {
		nameEnd++
	}
	if nameEnd == 0 {
		return ""
	}
	name := strings.ToLower(inner[:nameEnd])

	attrs := make(map[string]string)
	for i := nameEnd; i < len(inner); {
		for i < len(inner) && isSpace(inner[i]) {
			i++
		}
		if i >= len(inner) || inner[i] == '/' {
			i++
			continue
		}

		start := i
		for i < len(inner) && !isSpace(inner[i]) && inner[i] != '=' && inner[i] != '/' {
			i++
		}
		attrName := strings.ToLower(inner[start:i])
		if attrName == "" {
			i++
			continue
		}
		for i < len(inner) && isSpace(inner[i]) {
			i++
		}

		value := ""
		if i < len(inner) && inner[i] == '=' {
			i++
			for i < len(inner) && isSpace(inner[i]) {
				i++
			}
			if i < len(inner) && (inner[i] == '"' || inner[i] == '\'') {
				quote := inner[i]
				i++
				start = i
				for i < len(inner) && inner[i] != quote {
					i++
				}
				value = inner[start:i]
				if i < len(inner) {
					i++
				}
			} else {
				start = i
				for i < len(inner) && !isSpace(inner[i]) && inner[i] != '/' {
					i++
				}
				value = inner[start:i]
			}
		}

		if _, allowed := allowedAttributes[attrName]; allowed {
			attrs[attrName] = normalizeAttributeValue(value)
		}
	}

	names := make([]string, 0, len(attrs))
	for attrName := range attrs {
		names = append(names, attrName)
	}
	sort.Strings(names)

	var out strings.Builder
	out.WriteByte('<')
	out.WriteString(name)
	for _, attrName := range names {
		out.WriteByte(' ')
		out.WriteString(attrName)
		out.WriteString(`="`)
		out.WriteString(stdhtml.EscapeString(attrs[attrName]))
		out.WriteByte('"')
	}
	if selfClosing {
		out.WriteString("/>")
	} else {
		out.WriteByte('>')
	}
	return out.String()
}

func appendNormalizedText(out *strings.Builder, text string) {
	text = normalizeText(text)
	if text != "" {
		out.WriteString(text)
	}
}

func normalizeText(text string) string {
	text = stdhtml.UnescapeString(text)
	text = strings.Join(strings.Fields(text), " ")
	text = neutralizeDynamicText(text)
	return strings.TrimSpace(text)
}

func normalizeAttributeValue(value string) string {
	value = stdhtml.UnescapeString(value)
	value = strings.Join(strings.Fields(value), " ")
	value = neutralizeDynamicText(value)
	return strings.TrimSpace(value)
}

func neutralizeDynamicText(text string) string {
	text = rfcTimePattern.ReplaceAllString(text, "[timestamp]")
	text = monthTimePattern.ReplaceAllString(text, "[timestamp]")
	text = cnTimePattern.ReplaceAllString(text, "[timestamp]")
	text = isoTimePattern.ReplaceAllString(text, "[timestamp]")
	text = clockPattern.ReplaceAllString(text, "[timestamp]")
	text = zonePattern.ReplaceAllString(text, "[timestamp]")
	text = counterLabelPattern.ReplaceAllString(text, "[count]")
	text = counterChineseRear.ReplaceAllString(text, "[count]")
	text = counterEnglishRear.ReplaceAllString(text, "[count]")
	return text
}

func isSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\r', '\f':
		return true
	default:
		return false
	}
}

func matchesAnySelector(selectors []string, key, html string) bool {
	for _, selector := range selectors {
		if matchesSelector(selector, key, html) {
			return true
		}
	}
	return false
}

func matchesSelector(selector, key, html string) bool {
	for _, part := range strings.Split(selector, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if selectorMatchesOne(part, key, html) {
			return true
		}
	}
	return false
}

func selectorMatchesOne(selector, key, html string) bool {
	if selector == "*" || selector == key {
		return true
	}
	if strings.HasPrefix(selector, ".") && key == strings.TrimPrefix(selector, ".") {
		return true
	}
	if strings.HasPrefix(selector, "#") && key == strings.TrimPrefix(selector, "#") {
		return true
	}

	base := selector
	qualifiers := ""
	for i := 0; i < len(selector); i++ {
		if selector[i] == '.' || selector[i] == '#' || selector[i] == '[' {
			base, qualifiers = selector[:i], selector[i:]
			break
		}
	}
	if base != "" && base != "*" && !tagPresent(html, base) {
		return false
	}

	for len(qualifiers) != 0 {
		switch qualifiers[0] {
		case '.':
			qualifiers = qualifiers[1:]
			end := strings.IndexAny(qualifiers, ".#[")
			if end < 0 {
				end = len(qualifiers)
			}
			if !classPresent(html, qualifiers[:end]) {
				return false
			}
			qualifiers = qualifiers[end:]
		case '#':
			qualifiers = qualifiers[1:]
			end := strings.IndexAny(qualifiers, ".#[")
			if end < 0 {
				end = len(qualifiers)
			}
			if idValue(html) != qualifiers[:end] {
				return false
			}
			qualifiers = qualifiers[end:]
		default:
			return false
		}
	}
	if qualifiers == "" && base == selector {
		return tagPresent(html, selector)
	}
	return true
}

func tagPresent(html, tag string) bool {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return false
	}
	html = strings.ToLower(html)
	needle := "<" + tag
	for {
		index := strings.Index(html, needle)
		if index < 0 {
			return false
		}
		after := index + len(needle)
		if after >= len(html) || isTagBoundary(html[after]) {
			return true
		}
		html = html[after:]
	}
}

func isTagBoundary(ch byte) bool {
	return isSpace(ch) || ch == '>' || ch == '/'
}

func classPresent(html, class string) bool {
	if class == "" {
		return false
	}
	for _, match := range classAttributePattern.FindAllStringSubmatch(html, -1) {
		for _, token := range strings.Fields(match[1]) {
			if token == class {
				return true
			}
		}
	}
	return false
}

func idValue(html string) string {
	match := idAttributePattern.FindStringSubmatch(html)
	if len(match) < 2 {
		return ""
	}
	return match[1]
}
