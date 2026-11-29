package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidKey       = errors.New("invalid config key")
	ErrEmptyPayload     = errors.New("empty config payload")
	ErrPayloadTooLarge  = errors.New("config payload exceeds the limit")
	ErrKeyNotFound      = errors.New("config key not found")
	ErrRevisionNotFound = errors.New("revision not found")
	ErrInvalidConsumer  = errors.New("invalid consumer")
	ErrPinNotFound      = errors.New("pin not found")
	ErrInvalidKeep      = errors.New("keep count must be positive")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrRevisionLimit    = errors.New("revision limit exceeded")
	ErrPinLimit         = errors.New("pin limit exceeded")
)

const (
	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"

	snapshotVersion = 1
)

// Revision is one immutable config revision.
type Revision struct {
	Key       string
	Rev       int
	Data      []byte
	Digest    string
	CreatedAt time.Time
}

// Pin records one consumer holding a revision.
type Pin struct {
	Consumer string
	Key      string
	Rev      int
}

// Change is one line-level difference between two revisions.
type Change struct {
	Line int
	Kind string
	Old  string
	New  string
}

// Stats summarises the roller ledger.
type Stats struct {
	Keys      int
	Revisions int
	Pins      int
}

// RollerConfig carries the payload, revision and pin limits.
type RollerConfig struct {
	MaxPayloadBytes int
	MaxRevisions    int
	MaxPins         int
}

type keyState struct {
	revisions    map[int]Revision
	order        []int
	head         int
	nextRev      int
	digestLatest map[string]int
	pins         map[string]int
}

type ConfigRevisionRoller struct {
	mu   sync.RWMutex
	cfg  RollerConfig
	keys map[string]*keyState
}

func NewConfigRevisionRoller(cfg RollerConfig) *ConfigRevisionRoller {
	return &ConfigRevisionRoller{
		cfg:  cfg,
		keys: make(map[string]*keyState),
	}
}

func (r *ConfigRevisionRoller) Publish(key string, data []byte) (Revision, error) {
	if strings.TrimSpace(key) == "" {
		return Revision{}, ErrInvalidKey
	}
	if len(data) == 0 {
		return Revision{}, ErrEmptyPayload
	}
	if r.cfg.MaxPayloadBytes > 0 && len(data) > r.cfg.MaxPayloadBytes {
		return Revision{}, ErrPayloadTooLarge
	}

	digest := digestBytes(data)

	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.keys[key]
	if st != nil {
		if rev, ok := st.digestLatest[digest]; ok {
			return cloneRevision(st.revisions[rev]), nil
		}
		if r.cfg.MaxRevisions > 0 && len(st.revisions) >= r.cfg.MaxRevisions {
			return Revision{}, ErrRevisionLimit
		}
	} else {
		st = newKeyState()
	}

	rev := Revision{
		Key:       key,
		Rev:       st.nextRev,
		Data:      cloneBytes(data),
		Digest:    digest,
		CreatedAt: time.Now(),
	}
	if st.head == 0 {
		r.keys[key] = st
	}
	appendRevision(st, rev)
	return cloneRevision(rev), nil
}

func (r *ConfigRevisionRoller) Head(key string) (Revision, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	st := r.keys[key]
	if st == nil || st.head == 0 {
		return Revision{}, false
	}
	rev, ok := st.revisions[st.head]
	if !ok {
		return Revision{}, false
	}
	return cloneRevision(rev), true
}

func (r *ConfigRevisionRoller) Get(key string, rev int) (Revision, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	st := r.keys[key]
	if st == nil {
		return Revision{}, ErrRevisionNotFound
	}
	got, ok := st.revisions[rev]
	if !ok {
		return Revision{}, ErrRevisionNotFound
	}
	return cloneRevision(got), nil
}

func (r *ConfigRevisionRoller) Pin(consumer, key string, rev int) error {
	if strings.TrimSpace(consumer) == "" {
		return ErrInvalidConsumer
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.keys[key]
	if st == nil {
		return ErrRevisionNotFound
	}
	if _, ok := st.revisions[rev]; !ok {
		return ErrRevisionNotFound
	}
	if _, exists := st.pins[consumer]; !exists && r.cfg.MaxPins > 0 && len(st.pins) >= r.cfg.MaxPins {
		return ErrPinLimit
	}
	st.pins[consumer] = rev
	return nil
}

func (r *ConfigRevisionRoller) Unpin(consumer, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.keys[key]
	if st == nil {
		return ErrPinNotFound
	}
	if _, ok := st.pins[consumer]; !ok {
		return ErrPinNotFound
	}
	delete(st.pins, consumer)
	return nil
}

func (r *ConfigRevisionRoller) Rollback(key string, rev int) (Revision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.keys[key]
	if st == nil {
		return Revision{}, ErrRevisionNotFound
	}
	old, ok := st.revisions[rev]
	if !ok {
		return Revision{}, ErrRevisionNotFound
	}
	if r.cfg.MaxRevisions > 0 && len(st.revisions) >= r.cfg.MaxRevisions {
		return Revision{}, ErrRevisionLimit
	}

	rolledBack := Revision{
		Key:       key,
		Rev:       st.nextRev,
		Data:      cloneBytes(old.Data),
		Digest:    old.Digest,
		CreatedAt: time.Now(),
	}
	appendRevision(st, rolledBack)
	return cloneRevision(rolledBack), nil
}

func (r *ConfigRevisionRoller) Prune(key string, keep int) (int, error) {
	if keep <= 0 {
		return 0, ErrInvalidKeep
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.keys[key]
	if st == nil {
		return 0, nil
	}

	cutoff := len(st.order) - keep
	if cutoff <= 0 {
		return 0, nil
	}
	pinned := make(map[int]struct{}, len(st.pins))
	for _, rev := range st.pins {
		pinned[rev] = struct{}{}
	}

	removed := 0
	remaining := make([]int, 0, len(st.order))
	for i, revNo := range st.order {
		if _, protected := pinned[revNo]; i < cutoff && !protected {
			delete(st.revisions, revNo)
			removed++
			continue
		}
		remaining = append(remaining, revNo)
	}
	if removed == 0 {
		return 0, nil
	}
	st.order = remaining
	rebuildDigestLatest(st)
	return removed, nil
}

func (r *ConfigRevisionRoller) Consumers(key string) []Pin {
	r.mu.RLock()
	defer r.mu.RUnlock()

	st := r.keys[key]
	if st == nil || len(st.pins) == 0 {
		return nil
	}
	pins := make([]Pin, 0, len(st.pins))
	for consumer, rev := range st.pins {
		pins = append(pins, Pin{Consumer: consumer, Key: key, Rev: rev})
	}
	sort.Slice(pins, func(i, j int) bool {
		return pins[i].Consumer < pins[j].Consumer
	})
	return pins
}

func (r *ConfigRevisionRoller) Diff(key string, a, b int) ([]Change, error) {
	r.mu.RLock()
	st := r.keys[key]
	if st == nil {
		r.mu.RUnlock()
		return nil, ErrRevisionNotFound
	}
	oldRev, ok := st.revisions[a]
	if !ok {
		r.mu.RUnlock()
		return nil, ErrRevisionNotFound
	}
	newRev, ok := st.revisions[b]
	if !ok {
		r.mu.RUnlock()
		return nil, ErrRevisionNotFound
	}
	oldData := cloneBytes(oldRev.Data)
	newData := cloneBytes(newRev.Data)
	r.mu.RUnlock()

	oldLines := strings.Split(string(oldData), "\n")
	newLines := strings.Split(string(newData), "\n")
	return diffLines(oldLines, newLines), nil
}

func (r *ConfigRevisionRoller) Stats() Stats {
	r.mu.RLock()
	defer r.mu.RUnlock()

	stats := Stats{Keys: len(r.keys)}
	for _, st := range r.keys {
		stats.Revisions += len(st.revisions)
		stats.Pins += len(st.pins)
	}
	return stats
}

func (r *ConfigRevisionRoller) Snapshot() ([]byte, error) {
	r.mu.RLock()
	snap := snapshot{Version: snapshotVersion}
	keyNames := make([]string, 0, len(r.keys))
	for key := range r.keys {
		keyNames = append(keyNames, key)
	}
	sort.Strings(keyNames)

	for _, key := range keyNames {
		st := r.keys[key]
		sk := snapshotKey{Key: key, NextRev: st.nextRev}
		sk.Revisions = make([]snapshotRevision, 0, len(st.order))
		for _, revNo := range st.order {
			rev := st.revisions[revNo]
			sk.Revisions = append(sk.Revisions, snapshotRevision{
				Key:       rev.Key,
				Rev:       rev.Rev,
				Data:      cloneBytes(rev.Data),
				Digest:    rev.Digest,
				CreatedAt: rev.CreatedAt,
			})
		}
		sk.Pins = make([]snapshotPin, 0, len(st.pins))
		for consumer, rev := range st.pins {
			sk.Pins = append(sk.Pins, snapshotPin{Consumer: consumer, Rev: rev})
		}
		sort.Slice(sk.Pins, func(i, j int) bool {
			return sk.Pins[i].Consumer < sk.Pins[j].Consumer
		})
		snap.Keys = append(snap.Keys, sk)
	}
	r.mu.RUnlock()

	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Payload: payload,
		Digest:  digestBytes(payload),
	}
	return json.Marshal(envelope)
}

func (r *ConfigRevisionRoller) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	wantDigest := digestBytes(envelope.Payload)
	if subtle.ConstantTimeCompare([]byte(envelope.Digest), []byte(wantDigest)) != 1 {
		return ErrBadSnapshot
	}

	var snap snapshot
	if err := json.Unmarshal(envelope.Payload, &snap); err != nil || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored, err := r.buildRestoredState(snap)
	if err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	r.keys = restored
	r.mu.Unlock()
	return nil
}

type snapshotEnvelope struct {
	Payload []byte `json:"payload"`
	Digest  string `json:"digest"`
}

type snapshot struct {
	Version int           `json:"version"`
	Keys    []snapshotKey `json:"keys"`
}

type snapshotKey struct {
	Key       string             `json:"key"`
	NextRev   int                `json:"next_rev"`
	Revisions []snapshotRevision `json:"revisions"`
	Pins      []snapshotPin      `json:"pins"`
}

type snapshotRevision struct {
	Key       string    `json:"key"`
	Rev       int       `json:"rev"`
	Data      []byte    `json:"data"`
	Digest    string    `json:"digest"`
	CreatedAt time.Time `json:"created_at"`
}

type snapshotPin struct {
	Consumer string `json:"consumer"`
	Rev      int    `json:"rev"`
}

func (r *ConfigRevisionRoller) buildRestoredState(snap snapshot) (map[string]*keyState, error) {
	keys := make(map[string]*keyState, len(snap.Keys))
	for _, sk := range snap.Keys {
		if strings.TrimSpace(sk.Key) == "" || len(sk.Revisions) == 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := keys[sk.Key]; duplicate {
			return nil, ErrBadSnapshot
		}
		if r.cfg.MaxRevisions > 0 && len(sk.Revisions) > r.cfg.MaxRevisions {
			return nil, ErrBadSnapshot
		}

		st := newKeyState()
		for _, saved := range sk.Revisions {
			if saved.Key != sk.Key || saved.Rev <= 0 || len(saved.Data) == 0 {
				return nil, ErrBadSnapshot
			}
			if r.cfg.MaxPayloadBytes > 0 && len(saved.Data) > r.cfg.MaxPayloadBytes {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := st.revisions[saved.Rev]; duplicate {
				return nil, ErrBadSnapshot
			}
			if saved.Digest == "" || saved.Digest != digestBytes(saved.Data) {
				return nil, ErrBadSnapshot
			}
			st.revisions[saved.Rev] = Revision{
				Key:       saved.Key,
				Rev:       saved.Rev,
				Data:      cloneBytes(saved.Data),
				Digest:    saved.Digest,
				CreatedAt: saved.CreatedAt,
			}
		}

		st.order = make([]int, 0, len(st.revisions))
		for rev := range st.revisions {
			st.order = append(st.order, rev)
		}
		sort.Ints(st.order)
		st.head = st.order[len(st.order)-1]
		st.nextRev = sk.NextRev
		if st.nextRev <= st.head {
			return nil, ErrBadSnapshot
		}
		rebuildDigestLatest(st)

		if r.cfg.MaxPins > 0 && len(sk.Pins) > r.cfg.MaxPins {
			return nil, ErrBadSnapshot
		}
		for _, pin := range sk.Pins {
			if strings.TrimSpace(pin.Consumer) == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := st.pins[pin.Consumer]; exists {
				return nil, ErrBadSnapshot
			}
			if _, exists := st.revisions[pin.Rev]; !exists {
				return nil, ErrBadSnapshot
			}
			st.pins[pin.Consumer] = pin.Rev
		}
		keys[sk.Key] = st
	}
	return keys, nil
}

func newKeyState() *keyState {
	return &keyState{
		revisions:    make(map[int]Revision),
		nextRev:      1,
		digestLatest: make(map[string]int),
		pins:         make(map[string]int),
	}
}

func appendRevision(st *keyState, rev Revision) {
	st.revisions[rev.Rev] = rev
	st.order = append(st.order, rev.Rev)
	st.head = rev.Rev
	st.nextRev = rev.Rev + 1
	st.digestLatest[rev.Digest] = rev.Rev
}

func rebuildDigestLatest(st *keyState) {
	clear(st.digestLatest)
	for _, revNo := range st.order {
		rev := st.revisions[revNo]
		st.digestLatest[rev.Digest] = revNo
	}
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func cloneBytes(data []byte) []byte {
	if data == nil {
		return nil
	}
	cloned := make([]byte, len(data))
	copy(cloned, data)
	return cloned
}

func cloneRevision(rev Revision) Revision {
	rev.Data = cloneBytes(rev.Data)
	return rev
}

type lineRef struct {
	line int
	text string
}

func diffLines(oldLines, newLines []string) []Change {
	oldLen, newLen := len(oldLines), len(newLines)
	dp := make([][]int, oldLen+1)
	for i := range dp {
		dp[i] = make([]int, newLen+1)
	}
	for i := oldLen - 1; i >= 0; i-- {
		for j := newLen - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	changes := make([]Change, 0)
	deleted := make([]lineRef, 0)
	added := make([]lineRef, 0)
	flush := func() {
		paired := len(deleted)
		if len(added) < paired {
			paired = len(added)
		}
		for i := 0; i < paired; i++ {
			changes = append(changes, Change{
				Line: added[i].line,
				Kind: ChangeChanged,
				Old:  deleted[i].text,
				New:  added[i].text,
			})
		}
		for _, line := range deleted[paired:] {
			changes = append(changes, Change{Line: line.line, Kind: ChangeRemoved, Old: line.text})
		}
		for _, line := range added[paired:] {
			changes = append(changes, Change{Line: line.line, Kind: ChangeAdded, New: line.text})
		}
		deleted = deleted[:0]
		added = added[:0]
	}

	i, j := 0, 0
	for i < oldLen || j < newLen {
		if i < oldLen && j < newLen && oldLines[i] == newLines[j] {
			flush()
			i++
			j++
			continue
		}
		if j < newLen && (i == oldLen || dp[i][j+1] >= dp[i+1][j]) {
			added = append(added, lineRef{line: j + 1, text: newLines[j]})
			j++
			continue
		}
		deleted = append(deleted, lineRef{line: i + 1, text: oldLines[i]})
		i++
	}
	flush()
	return changes
}
