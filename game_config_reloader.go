package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// GameConfigReloader merges layered config and switches whole generations.
type GameConfigReloader struct {
	cfg ReloaderConfig
}

func NewGameConfigReloader(cfg ReloaderConfig) *GameConfigReloader {
	return &GameConfigReloader{cfg: cfg}
}

func (r *GameConfigReloader) Load(update LayerUpdate) (LoadResult, error) {
	return LoadResult{}, errNotImplemented
}

func (r *GameConfigReloader) LoadBatch(updates []LayerUpdate) (LoadResult, error) {
	return LoadResult{}, errNotImplemented
}

func (r *GameConfigReloader) Layer(name string) (LayerInfo, bool) {
	return LayerInfo{}, false
}

func (r *GameConfigReloader) Get(key string) (string, bool) { return "", false }

func (r *GameConfigReloader) GetAt(key string, generation int) (string, bool) {
	return "", false
}

func (r *GameConfigReloader) Keys() []string { return nil }

func (r *GameConfigReloader) Generations() int { return 0 }

func (r *GameConfigReloader) Rollback() error { return errNotImplemented }

func (r *GameConfigReloader) Subscribe(key string, fn func(oldValue, newValue string, fromGen, toGen int)) error {
	return errNotImplemented
}

func (r *GameConfigReloader) Validate(update LayerUpdate) []string { return nil }

func (r *GameConfigReloader) Snapshot() ([]byte, error) { return nil, errNotImplemented }

func (r *GameConfigReloader) Restore(data []byte) error { return errNotImplemented }
