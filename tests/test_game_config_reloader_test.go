package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-other-02"
)

func cfgLayer(name string, version int, values map[string]string) impl.LayerUpdate {
	return impl.LayerUpdate{Name: name, Version: version, Values: values}
}

func newReloader(maxKeys, maxValueLen int) *impl.GameConfigReloader {
	return impl.NewGameConfigReloader(impl.ReloaderConfig{MaxKeysPerLayer: maxKeys, MaxValueLen: maxValueLen})
}

type subCall struct {
	oldValue string
	newValue string
	fromGen  int
	toGen    int
}

type subRecorder struct {
	mu    sync.Mutex
	calls []subCall
}

func (r *subRecorder) record(oldValue, newValue string, fromGen, toGen int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, subCall{oldValue: oldValue, newValue: newValue, fromGen: fromGen, toGen: toGen})
}

func (r *subRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *subRecorder) last(t *testing.T) subCall {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		t.Fatal("subscriber was never notified")
	}
	return r.calls[len(r.calls)-1]
}

func TestLoadRejectsUnknownLayer(t *testing.T) {
	r := newReloader(16, 64)

	if _, err := r.Load(cfgLayer("live", 1, map[string]string{"k": "v"})); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("Load(live) error = %v, want ErrUnknownLayer", err)
	}
	if _, ok := r.Layer("live"); ok {
		t.Fatal("unknown layer became visible after a rejected load")
	}
}

func TestLoadRejectsStaleVersionAndKeepsLiveValue(t *testing.T) {
	r := newReloader(16, 64)
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 5, map[string]string{"k": "a"})); err != nil {
		t.Fatalf("Load(version 5) error = %v", err)
	}

	if _, err := r.Load(cfgLayer(impl.LayerDefault, 3, map[string]string{"k": "b"})); !errors.Is(err, impl.ErrStaleVersion) {
		t.Fatalf("Load(version 3) error = %v, want ErrStaleVersion", err)
	}
	if got, ok := r.Get("k"); !ok || got != "a" {
		t.Fatalf("Get(k) = %q ok=%v after stale load, want \"a\"", got, ok)
	}
	if got := r.Generations(); got != 1 {
		t.Fatalf("Generations() = %d, want 1", got)
	}
}

func TestLoadRejectsBlankKeys(t *testing.T) {
	r := newReloader(16, 64)

	for i, key := range []string{"", "   "} {
		if _, err := r.Load(cfgLayer(impl.LayerDefault, i+1, map[string]string{key: "v"})); !errors.Is(err, impl.ErrInvalidKey) {
			t.Fatalf("Load with key %q error = %v, want ErrInvalidKey", key, err)
		}
	}
	if _, ok := r.Layer(impl.LayerDefault); ok {
		t.Fatal("default layer became visible after rejected blank keys")
	}
}

func TestLoadRejectsOversizedValue(t *testing.T) {
	r := newReloader(16, 8)

	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "123456789"})); !errors.Is(err, impl.ErrValueTooLarge) {
		t.Fatalf("Load with 9 byte value error = %v, want ErrValueTooLarge", err)
	}
}

func TestLoadValidatesPortKeys(t *testing.T) {
	r := newReloader(16, 64)

	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"server.port": "70000"})); !errors.Is(err, impl.ErrInvalidValue) {
		t.Fatalf("Load with port 70000 error = %v, want ErrInvalidValue", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"server.port": "abc"})); !errors.Is(err, impl.ErrInvalidValue) {
		t.Fatalf("Load with non numeric port error = %v, want ErrInvalidValue", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 3, map[string]string{"server.port": "65535"})); err != nil {
		t.Fatalf("Load with port 65535 error = %v", err)
	}
	if got, ok := r.Get("server.port"); !ok || got != "65535" {
		t.Fatalf("Get(server.port) = %q ok=%v, want 65535", got, ok)
	}
}

func TestLoadEnforcesKeyLimit(t *testing.T) {
	r := newReloader(2, 64)

	_, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"a": "1", "b": "2", "c": "3"}))
	if !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Load with 3 keys error = %v, want ErrKeyLimit", err)
	}
	if _, ok := r.Layer(impl.LayerDefault); ok {
		t.Fatal("default layer became visible after rejected key count")
	}
	if _, ok := r.Get("a"); ok {
		t.Fatal("rejected layer leaked a value")
	}
}

func TestGetAppliesLayerPriority(t *testing.T) {
	r := newReloader(16, 64)
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "d", "list": "a,b,c", "only_default": "x"})); err != nil {
		t.Fatalf("Load(default) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerEnv, 1, map[string]string{"k": "e", "list": "d"})); err != nil {
		t.Fatalf("Load(env) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerActive, 1, map[string]string{"k": "a"})); err != nil {
		t.Fatalf("Load(active) error = %v", err)
	}

	for key, want := range map[string]string{"k": "a", "list": "d", "only_default": "x"} {
		if got, ok := r.Get(key); !ok || got != want {
			t.Fatalf("Get(%s) = %q ok=%v, want %q", key, got, ok, want)
		}
	}
	if _, ok := r.Get("absent"); ok {
		t.Fatal("Get(absent) reported a value")
	}
	if _, ok := r.Get(""); ok {
		t.Fatal("Get(\"\") reported a value")
	}
}

func TestLayerReportsVersionAndKeyCount(t *testing.T) {
	r := newReloader(16, 64)
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 3, map[string]string{"a": "1", "b": "2"})); err != nil {
		t.Fatalf("Load(default) error = %v", err)
	}

	info, ok := r.Layer(impl.LayerDefault)
	if !ok {
		t.Fatal("Layer(default) not found after a successful load")
	}
	if info.Name != impl.LayerDefault || info.Version != 3 || info.Keys != 2 || info.Generation != 1 {
		t.Fatalf("Layer(default) = %+v, want name=default version=3 keys=2 generation=1", info)
	}
	if _, ok := r.Layer(impl.LayerEnv); ok {
		t.Fatal("Layer(env) exists before it was loaded")
	}
}

func TestMergeOverridesWholeKeyAndReplacesLists(t *testing.T) {
	r := newReloader(16, 64)
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"a.b": "1", "a.c": "2", "plugins": "x,y,z"})); err != nil {
		t.Fatalf("Load(default) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerEnv, 1, map[string]string{"a.b": "3", "plugins": "q"})); err != nil {
		t.Fatalf("Load(env) error = %v", err)
	}

	if got, _ := r.Get("a.b"); got != "3" {
		t.Fatalf("Get(a.b) = %q, want 3", got)
	}
	if got, _ := r.Get("a.c"); got != "2" {
		t.Fatalf("Get(a.c) = %q, want 2 from the default layer", got)
	}
	if got, _ := r.Get("plugins"); got != "q" {
		t.Fatalf("Get(plugins) = %q, want q (list replaced wholesale)", got)
	}
}

func TestGenerationAdvancesOnlyOnContentChange(t *testing.T) {
	r := newReloader(16, 64)

	first, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "1"}))
	if err != nil {
		t.Fatalf("first Load error = %v", err)
	}
	if !first.Changed || first.Generation != 1 {
		t.Fatalf("first LoadResult = %+v, want changed generation 1", first)
	}
	second, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"k": "1"}))
	if err != nil {
		t.Fatalf("identical Load error = %v", err)
	}
	if second.Changed || second.Generation != 1 {
		t.Fatalf("identical LoadResult = %+v, want unchanged generation 1", second)
	}
	third, err := r.Load(cfgLayer(impl.LayerDefault, 3, map[string]string{"k": "2"}))
	if err != nil {
		t.Fatalf("third Load error = %v", err)
	}
	if !third.Changed || third.Generation != 2 {
		t.Fatalf("third LoadResult = %+v, want changed generation 2", third)
	}
	if got := r.Generations(); got != 2 {
		t.Fatalf("Generations() = %d, want 2", got)
	}
}

func TestIdenticalLoadSkipsSubscriberNotification(t *testing.T) {
	r := newReloader(16, 64)
	rec := &subRecorder{}
	if err := r.Subscribe("k", rec.record); err != nil {
		t.Fatalf("Subscribe(k) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "v1"})); err != nil {
		t.Fatalf("first Load error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"k": "v1"})); err != nil {
		t.Fatalf("identical Load error = %v", err)
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("notifications after identical load = %d, want 1", got)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 3, map[string]string{"k": "v2"})); err != nil {
		t.Fatalf("changed Load error = %v", err)
	}
	if got := rec.count(); got != 2 {
		t.Fatalf("notifications after changed load = %d, want 2", got)
	}
}

func TestSubscriberNotifiedOnlyForChangedKey(t *testing.T) {
	r := newReloader(16, 64)
	recA := &subRecorder{}
	recB := &subRecorder{}
	if err := r.Subscribe("a", recA.record); err != nil {
		t.Fatalf("Subscribe(a) error = %v", err)
	}
	if err := r.Subscribe("b", recB.record); err != nil {
		t.Fatalf("Subscribe(b) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"a": "1", "b": "1"})); err != nil {
		t.Fatalf("first Load error = %v", err)
	}
	if recA.count() != 1 || recB.count() != 1 {
		t.Fatalf("first load notifications a=%d b=%d, want 1/1", recA.count(), recB.count())
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"a": "1", "b": "2"})); err != nil {
		t.Fatalf("second Load error = %v", err)
	}
	if got := recA.count(); got != 1 {
		t.Fatalf("subscriber(a) notifications = %d, want 1 (value unchanged)", got)
	}
	if got := recB.count(); got != 2 {
		t.Fatalf("subscriber(b) notifications = %d, want 2", got)
	}
}

func TestRollbackRestoresPreviousGeneration(t *testing.T) {
	r := newReloader(16, 64)
	rec := &subRecorder{}
	if err := r.Subscribe("k", rec.record); err != nil {
		t.Fatalf("Subscribe(k) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "v1"})); err != nil {
		t.Fatalf("first Load error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"k": "v2"})); err != nil {
		t.Fatalf("second Load error = %v", err)
	}

	if err := r.Rollback(); err != nil {
		t.Fatalf("Rollback error = %v", err)
	}
	if got, ok := r.Get("k"); !ok || got != "v1" {
		t.Fatalf("Get(k) = %q ok=%v after rollback, want v1", got, ok)
	}
	if got := r.Generations(); got != 3 {
		t.Fatalf("Generations() = %d after rollback, want 3", got)
	}
	if got := rec.count(); got != 3 {
		t.Fatalf("notifications after rollback = %d, want 3", got)
	}
	last := rec.last(t)
	if last.oldValue != "v2" || last.newValue != "v1" || last.fromGen != 2 || last.toGen != 3 {
		t.Fatalf("last notification = %+v, want v2 -> v1 from 2 to 3", last)
	}
}

func TestRollbackRequiresExactlyOneGeneration(t *testing.T) {
	r := newReloader(16, 64)

	if err := r.Rollback(); !errors.Is(err, impl.ErrNoRollback) {
		t.Fatalf("Rollback without history error = %v, want ErrNoRollback", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"k": "1"})); err != nil {
		t.Fatalf("first Load error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 2, map[string]string{"k": "2"})); err != nil {
		t.Fatalf("second Load error = %v", err)
	}
	if err := r.Rollback(); err != nil {
		t.Fatalf("first Rollback error = %v", err)
	}
	if err := r.Rollback(); !errors.Is(err, impl.ErrNoRollback) {
		t.Fatalf("second consecutive Rollback error = %v, want ErrNoRollback", err)
	}
}

func TestSnapshotRestoreKeepsLayersWithoutNotifications(t *testing.T) {
	r := newReloader(16, 64)
	rec := &subRecorder{}
	if err := r.Subscribe("server.port", rec.record); err != nil {
		t.Fatalf("Subscribe(server.port) error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerDefault, 1, map[string]string{"server.port": "8080"})); err != nil {
		t.Fatalf("Load(default) error = %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot error = %v", err)
	}
	if _, err := r.Load(cfgLayer(impl.LayerEnv, 1, map[string]string{"server.port": "9090"})); err != nil {
		t.Fatalf("Load(env) error = %v", err)
	}
	if got := rec.count(); got != 2 {
		t.Fatalf("notifications before restore = %d, want 2", got)
	}

	if err := r.Restore(data); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if got := rec.count(); got != 2 {
		t.Fatalf("Restore triggered %d notifications, want no additional notification", got-2)
	}
	if got, ok := r.Get("server.port"); !ok || got != "8080" {
		t.Fatalf("Get(server.port) = %q ok=%v after restore, want 8080", got, ok)
	}
	if got := r.Generations(); got != 1 {
		t.Fatalf("Generations() = %d after restore, want 1", got)
	}
}
