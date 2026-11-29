package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrUnknownLayer      = errors.New("unknown config layer")
	ErrStaleVersion      = errors.New("stale layer version")
	ErrInvalidKey        = errors.New("invalid config key")
	ErrValueTooLarge     = errors.New("config value too large")
	ErrInvalidValue      = errors.New("invalid config value")
	ErrKeyLimit          = errors.New("layer key limit exceeded")
	ErrInvalidSubscriber = errors.New("invalid subscriber")
	ErrNoRollback        = errors.New("no previous generation to roll back to")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Layer names in ascending priority order.
const (
	LayerDefault = "default"
	LayerEnv     = "env"
	LayerActive  = "active"
)

var layerOrder = []string{LayerDefault, LayerEnv, LayerActive}

// ReloaderConfig bounds one layer load.
type ReloaderConfig struct {
	MaxKeysPerLayer int
	MaxValueLen     int
}

// LayerUpdate carries one layer's next content and version.
type LayerUpdate struct {
	Name    string
	Version int
	Values  map[string]string
}

// LayerInfo describes the live state of one layer.
type LayerInfo struct {
	Name       string
	Version    int
	Keys       int
	Generation int
}

// LoadResult describes one load attempt.
type LoadResult struct {
	Generation int
	Changed    bool
	Warnings   []string
}

type configLayer struct {
	name    string
	version int
	values  map[string]string
}

type generation struct {
	number int
	layers map[string]*configLayer
	merged map[string]string
	keys   []string
}

type notification struct {
	key      string
	oldValue string
	newValue string
	fromGen  int
	toGen    int
	fn       func(string, string, int, int)
}

// GameConfigReloader merges layered config and switches whole generations.
type GameConfigReloader struct {
	mu sync.RWMutex

	cfg ReloaderConfig

	current *generation
	history map[int]*generation

	// rollbackUsed makes a successful rollback terminal until another load
	// succeeds. This implements "no consecutive rollback".
	rollbackUsed bool

	subscribers map[string][]func(string, string, int, int)
}

func NewGameConfigReloader(cfg ReloaderConfig) *GameConfigReloader {
	return &GameConfigReloader{
		cfg:         cfg,
		history:     make(map[int]*generation),
		subscribers: make(map[string][]func(string, string, int, int)),
	}
}

func (r *GameConfigReloader) Load(update LayerUpdate) (LoadResult, error) {
	return r.LoadBatch([]LayerUpdate{update})
}

func (r *GameConfigReloader) LoadBatch(updates []LayerUpdate) (LoadResult, error) {
	r.mu.Lock()

	old := r.current
	if len(updates) == 0 {
		result := LoadResult{Generation: currentGeneration(old)}
		r.mu.Unlock()
		return result, nil
	}

	nextLayers := make(map[string]*configLayer, len(layersOf(old)))
	for name, layer := range layersOf(old) {
		nextLayers[name] = layer
	}
	var warnings []string

	for _, update := range updates {
		if !validLayerName(update.Name) {
			result := LoadResult{Generation: currentGeneration(old)}
			r.mu.Unlock()
			return result, ErrUnknownLayer
		}

		if layer := nextLayers[update.Name]; layer != nil && update.Version <= layer.version {
			result := LoadResult{Generation: currentGeneration(old)}
			r.mu.Unlock()
			return result, ErrStaleVersion
		}

		if err := r.validateLayerContent(update.Values); err != nil {
			result := LoadResult{Generation: currentGeneration(old)}
			r.mu.Unlock()
			return result, err
		}
		warnings = append(warnings, warningsFor(update)...)

		nextLayers[update.Name] = &configLayer{
			name:    update.Name,
			version: update.Version,
			values:  cloneValues(update.Values),
		}
	}

	merged := mergeLayers(nextLayers)
	changed := old == nil || !sameValues(old.merged, merged)

	nextNumber := 1
	if old != nil {
		nextNumber = old.number
	}
	if changed {
		if old != nil {
			nextNumber = old.number + 1
		}
	}

	next := &generation{
		number: nextNumber,
		layers: nextLayers,
		merged: merged,
		keys:   sortedKeys(merged),
	}

	notifications := make([]notification, 0)
	if changed {
		notifications = r.collectNotifications(old, next)
	}

	r.current = next
	r.history[nextNumber] = next
	r.rollbackUsed = false

	result := LoadResult{
		Generation: nextNumber,
		Changed:    changed,
		Warnings:   append([]string(nil), warnings...),
	}
	r.mu.Unlock()

	r.notify(notifications)
	return result, nil
}

func (r *GameConfigReloader) Layer(name string) (LayerInfo, bool) {
	if !validLayerName(name) {
		return LayerInfo{}, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.current == nil {
		return LayerInfo{}, false
	}
	layer := r.current.layers[name]
	if layer == nil {
		return LayerInfo{}, false
	}
	return LayerInfo{
		Name:       layer.name,
		Version:    layer.version,
		Keys:       len(layer.values),
		Generation: r.current.number,
	}, true
}

func (r *GameConfigReloader) Get(key string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.current == nil {
		return "", false
	}
	value, ok := r.current.merged[key]
	return value, ok
}

func (r *GameConfigReloader) GetAt(key string, generation int) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	state := r.history[generation]
	if state == nil {
		return "", false
	}
	value, ok := state.merged[key]
	return value, ok
}

func (r *GameConfigReloader) Keys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.current == nil {
		return []string{}
	}
	out := make([]string, len(r.current.keys))
	copy(out, r.current.keys)
	return out
}

func (r *GameConfigReloader) Generations() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return currentGeneration(r.current)
}

func (r *GameConfigReloader) Rollback() error {
	r.mu.Lock()

	if r.current == nil || r.rollbackUsed {
		r.mu.Unlock()
		return ErrNoRollback
	}
	previous := r.history[r.current.number-1]
	if previous == nil {
		r.mu.Unlock()
		return ErrNoRollback
	}

	old := r.current
	nextNumber := old.number + 1
	nextLayers := make(map[string]*configLayer, len(previous.layers))
	for name, layer := range previous.layers {
		nextLayers[name] = layer
	}
	next := &generation{
		number: nextNumber,
		layers: nextLayers,
		merged: previous.merged,
		keys:   previous.keys,
	}

	notifications := r.collectNotifications(old, next)
	r.current = next
	r.history[nextNumber] = next
	r.rollbackUsed = true
	r.mu.Unlock()

	r.notify(notifications)
	return nil
}

func (r *GameConfigReloader) Subscribe(key string, fn func(oldValue, newValue string, fromGen, toGen int)) error {
	if strings.TrimSpace(key) == "" {
		return ErrInvalidKey
	}
	if fn == nil {
		return ErrInvalidSubscriber
	}

	r.mu.Lock()
	r.subscribers[key] = append(r.subscribers[key], fn)
	r.mu.Unlock()
	return nil
}

func (r *GameConfigReloader) Validate(update LayerUpdate) []string {
	return warningsFor(update)
}

// Snapshot format. Generations are included so a restored snapshot preserves
// GetAt history and rollback eligibility at the snapshot point in time.
const snapshotFormat = 1

type snapshotLayer struct {
	Name    string            `json:"name"`
	Version int               `json:"version"`
	Values  map[string]string `json:"values"`
}

type snapshotGeneration struct {
	Generation int             `json:"generation"`
	Layers     []snapshotLayer `json:"layers"`
}

type snapshotPayload struct {
	Format       int                  `json:"format"`
	Generation   int                  `json:"generation"`
	Generations  []snapshotGeneration `json:"generations"`
	RollbackUsed bool                 `json:"rollback_used"`
}

func (r *GameConfigReloader) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	payload := snapshotPayload{
		Format:       snapshotFormat,
		Generation:   currentGeneration(r.current),
		RollbackUsed: r.rollbackUsed,
		Generations:  make([]snapshotGeneration, 0, len(r.history)),
	}

	numbers := make([]int, 0, len(r.history))
	for number := range r.history {
		numbers = append(numbers, number)
	}
	sort.Ints(numbers)

	for _, number := range numbers {
		state := r.history[number]
		item := snapshotGeneration{
			Generation: state.number,
			Layers:     make([]snapshotLayer, 0, len(state.layers)),
		}
		for _, name := range layerOrder {
			layer := state.layers[name]
			if layer == nil {
				continue
			}
			item.Layers = append(item.Layers, snapshotLayer{
				Name:    layer.name,
				Version: layer.version,
				Values:  cloneValues(layer.values),
			})
		}
		payload.Generations = append(payload.Generations, item)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (r *GameConfigReloader) Restore(data []byte) error {
	var payload *snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload == nil {
		return ErrBadSnapshot
	}
	if payload.Format != snapshotFormat || payload.Generation < 0 {
		return ErrBadSnapshot
	}

	if payload.Generation == 0 {
		if len(payload.Generations) != 0 {
			return ErrBadSnapshot
		}
		r.mu.Lock()
		r.current = nil
		r.history = make(map[int]*generation)
		r.rollbackUsed = payload.RollbackUsed
		r.mu.Unlock()
		return nil
	}

	history := make(map[int]*generation, len(payload.Generations))
	for _, item := range payload.Generations {
		if item.Generation <= 0 || item.Generation > payload.Generation {
			return ErrBadSnapshot
		}
		if _, exists := history[item.Generation]; exists {
			return ErrBadSnapshot
		}

		layers := make(map[string]*configLayer, len(item.Layers))
		for _, snapshotLayer := range item.Layers {
			if !validLayerName(snapshotLayer.Name) {
				return ErrBadSnapshot
			}
			if _, exists := layers[snapshotLayer.Name]; exists {
				return ErrBadSnapshot
			}
			if err := r.validateLayerContent(snapshotLayer.Values); err != nil {
				return ErrBadSnapshot
			}
			layers[snapshotLayer.Name] = &configLayer{
				name:    snapshotLayer.Name,
				version: snapshotLayer.Version,
				values:  cloneValues(snapshotLayer.Values),
			}
		}
		merged := mergeLayers(layers)
		history[item.Generation] = &generation{
			number: item.Generation,
			layers: layers,
			merged: merged,
			keys:   sortedKeys(merged),
		}
	}

	restored := history[payload.Generation]
	if restored == nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	r.current = restored
	r.history = history
	r.rollbackUsed = payload.RollbackUsed
	r.mu.Unlock()
	return nil
}

func (r *GameConfigReloader) validateLayerContent(values map[string]string) error {
	if len(values) > r.cfg.MaxKeysPerLayer {
		return ErrKeyLimit
	}
	for _, key := range sortedKeys(values) {
		if strings.TrimSpace(key) == "" {
			return ErrInvalidKey
		}
		value := values[key]
		if len(value) > r.cfg.MaxValueLen {
			return ErrValueTooLarge
		}
		if strings.HasSuffix(key, ".port") && !validPort(value) {
			return ErrInvalidValue
		}
	}
	return nil
}

func (r *GameConfigReloader) collectNotifications(old, next *generation) []notification {
	if len(r.subscribers) == 0 {
		return nil
	}

	keys := make([]string, 0, len(r.subscribers))
	for key := range r.subscribers {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	notifications := make([]notification, 0)
	for _, key := range keys {
		oldValue, oldOK := "", false
		newValue, newOK := "", false
		if old != nil {
			oldValue, oldOK = old.merged[key]
		}
		if next != nil {
			newValue, newOK = next.merged[key]
		}
		if oldOK == newOK && oldValue == newValue {
			continue
		}
		fromGen := 0
		if old != nil {
			fromGen = old.number
		}
		for _, fn := range r.subscribers[key] {
			notifications = append(notifications, notification{
				key:      key,
				oldValue: oldValue,
				newValue: newValue,
				fromGen:  fromGen,
				toGen:    next.number,
				fn:       fn,
			})
		}
	}
	return notifications
}

func (r *GameConfigReloader) notify(notifications []notification) {
	for _, item := range notifications {
		item.fn(item.oldValue, item.newValue, item.fromGen, item.toGen)
	}
}

func validLayerName(name string) bool {
	switch name {
	case LayerDefault, LayerEnv, LayerActive:
		return true
	default:
		return false
	}
}

func validPort(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	port, err := strconv.Atoi(value)
	return err == nil && port >= 1 && port <= 65535
}

func warningsFor(update LayerUpdate) []string {
	var warnings []string
	for _, key := range sortedKeys(update.Values) {
		value := update.Values[key]
		if key != strings.TrimSpace(key) {
			warnings = append(warnings, fmt.Sprintf("key %q has surrounding whitespace", key))
		}
		if value != strings.TrimSpace(value) {
			warnings = append(warnings, fmt.Sprintf("value for key %q has surrounding whitespace", key))
		}
	}
	return warnings
}

func cloneValues(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func mergeLayers(layers map[string]*configLayer) map[string]string {
	merged := make(map[string]string)
	for _, name := range layerOrder {
		layer := layers[name]
		if layer == nil {
			continue
		}
		for key, value := range layer.values {
			merged[key] = value
		}
	}
	return merged
}

func sameValues(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		other, ok := right[key]
		if !ok || other != value {
			return false
		}
	}
	return true
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func layersOf(state *generation) map[string]*configLayer {
	if state == nil {
		return nil
	}
	return state.layers
}

func currentGeneration(state *generation) int {
	if state == nil {
		return 0
	}
	return state.number
}
