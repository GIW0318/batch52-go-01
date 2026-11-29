package task

import (
	"errors"
	"slices"
	"sync"
	"testing"

	impl "gsb/batch52-go-sys-virt-02"
)

func mountConfig() impl.Config {
	return impl.Config{MaxMounts: 8, MaxDepth: 4, MaxEventsPerPath: 4}
}

func mustMount(t *testing.T, tr *impl.MountPropagationTree, path string) {
	t.Helper()
	if err := tr.Mount(path, "tmpfs", 0); err != nil {
		t.Fatalf("Mount(%s) failed: %v", path, err)
	}
}

func mustShare(t *testing.T, tr *impl.MountPropagationTree, path string) {
	t.Helper()
	if err := tr.SetPropagation(path, impl.ModeShared); err != nil {
		t.Fatalf("SetPropagation(%s, shared) failed: %v", path, err)
	}
}

func mustBind(t *testing.T, tr *impl.MountPropagationTree, src, dst string) {
	t.Helper()
	if err := tr.Bind(src, dst, false); err != nil {
		t.Fatalf("Bind(%s, %s) failed: %v", src, dst, err)
	}
}

func TestNewTreeHasOnlyRoot(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())

	st := tr.Stats()
	if st.Mounts != 1 || st.Groups != 0 || st.Events != 0 {
		t.Fatalf("fresh Stats() = %+v, want only the root and no events", st)
	}
	if got := tr.Events(0); len(got) != 0 {
		t.Fatalf("fresh Events(0) = %v, want empty", got)
	}
	m, ok := tr.MountAt(impl.RootPath)
	if !ok || m.Mode != impl.ModePrivate {
		t.Fatalf("MountAt(root) = %+v, %v; want a private root mount", m, ok)
	}
}

func TestMountValidatesPathParentDepthAndCount(t *testing.T) {
	tr := impl.NewMountPropagationTree(impl.Config{MaxMounts: 3, MaxDepth: 2, MaxEventsPerPath: 4})

	if err := tr.Mount("/a", "tmpfs", 0); err != nil {
		t.Fatalf("Mount(/a) failed: %v", err)
	}
	if err := tr.Mount("/a/b", "tmpfs", 0); err != nil {
		t.Fatalf("Mount(/a/b) failed: %v", err)
	}
	if err := tr.Mount("/a/b/c", "tmpfs", 0); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("over-deep Mount error = %v, want ErrDepthExceeded", err)
	}
	if err := tr.Mount("/x", "tmpfs", 0); !errors.Is(err, impl.ErrMountLimit) {
		t.Fatalf("over-count Mount error = %v, want ErrMountLimit", err)
	}
	if err := tr.Mount("/nope/child", "tmpfs", 0); !errors.Is(err, impl.ErrNoParent) {
		t.Fatalf("Mount below missing parent error = %v, want ErrNoParent", err)
	}
	for _, bad := range []string{"a", "/a/", "/a//b", "/a/../b"} {
		if err := tr.Mount(bad, "tmpfs", 0); !errors.Is(err, impl.ErrInvalidPath) {
			t.Fatalf("Mount(%q) error = %v, want ErrInvalidPath", bad, err)
		}
	}
}

func TestUnmountHandlesRootMissingAndLeaf(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/a/b")

	if err := tr.Unmount(impl.RootPath, false); !errors.Is(err, impl.ErrRootProtected) {
		t.Fatalf("Unmount(root) error = %v, want ErrRootProtected", err)
	}
	if err := tr.Unmount("/missing", false); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("Unmount missing error = %v, want ErrMountNotFound", err)
	}
	if err := tr.Unmount("/a/b", false); err != nil {
		t.Fatalf("Unmount(/a/b) failed: %v", err)
	}
	if got := tr.Stats().Mounts; got != 2 {
		t.Fatalf("Stats().Mounts after leaf unmount = %d, want 2", got)
	}
	events := tr.Events(0)
	if len(events) == 0 {
		t.Fatal("leaf unmount recorded no event")
	}
	last := events[len(events)-1]
	if last.Kind != impl.EventUnmount || last.Path != "/a/b" {
		t.Fatalf("last event = %+v, want unmount of /a/b", last)
	}
	if err := tr.Unmount("/a", false); err != nil {
		t.Fatalf("Unmount(/a) failed: %v", err)
	}
	if _, ok := tr.MountAt("/a"); ok {
		t.Fatal("MountAt(/a) still visible after Unmount")
	}
	if got := tr.Stats().Mounts; got != 1 {
		t.Fatalf("Stats().Mounts = %d, want 1", got)
	}
}

func TestUnmountBusyRequiresLazy(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/a/b")
	mustMount(t, tr, "/a/b/c")

	if err := tr.Unmount("/a", false); !errors.Is(err, impl.ErrMountBusy) {
		t.Fatalf("busy Unmount error = %v, want ErrMountBusy", err)
	}
	if got := tr.Stats().Mounts; got != 4 {
		t.Fatalf("Stats().Mounts after rejected Unmount = %d, want 4", got)
	}
	if err := tr.Unmount("/a", true); err != nil {
		t.Fatalf("lazy Unmount(/a) failed: %v", err)
	}
	if got := tr.Stats().Mounts; got != 1 {
		t.Fatalf("Stats().Mounts after lazy Unmount = %d, want 1", got)
	}
	if _, ok := tr.MountAt("/a/b"); ok {
		t.Fatal("lazy Unmount left a descendant visible")
	}
	events := tr.Events(0)
	if len(events) == 0 || events[len(events)-1].Kind != impl.EventUnmountLazy || events[len(events)-1].Path != "/a" {
		t.Fatalf("last event = %+v, want lazy unmount of /a", events)
	}
}

func TestSetPropagationValidatesModeAndPath(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/b")

	if err := tr.SetPropagation("/a", "bogus"); !errors.Is(err, impl.ErrBadMode) {
		t.Fatalf("invalid mode error = %v, want ErrBadMode", err)
	}
	if err := tr.SetPropagation("/missing", impl.ModeShared); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("missing mount error = %v, want ErrMountNotFound", err)
	}
	mustShare(t, tr, "/a")
	if m, ok := tr.MountAt("/a"); !ok || m.Mode != impl.ModeShared {
		t.Fatalf("MountAt(/a) = %+v, %v; want shared", m, ok)
	}
	if got := tr.Stats().Groups; got != 1 {
		t.Fatalf("Stats().Groups = %d, want 1", got)
	}
	mustShare(t, tr, "/b")
	if got := tr.Stats().Groups; got != 2 {
		t.Fatalf("Stats().Groups after second shared mount = %d, want 2", got)
	}
}

func TestBindSharedMountJoinsPeerGroup(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/b")
	mustShare(t, tr, "/a")
	mustShare(t, tr, "/b")

	if err := tr.Bind("/a", "/c", false); err != nil {
		t.Fatalf("Bind(/a, /c) failed: %v", err)
	}
	if err := tr.Bind("/a", "/e", false); err != nil {
		t.Fatalf("Bind(/a, /e) failed: %v", err)
	}
	peers, err := tr.Peers("/a")
	if err != nil {
		t.Fatalf("Peers(/a) failed: %v", err)
	}
	if want := []string{"/c", "/e"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/a) = %v, want %v", peers, want)
	}
	peers, err = tr.Peers("/c")
	if err != nil {
		t.Fatalf("Peers(/c) failed: %v", err)
	}
	if want := []string{"/a", "/e"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/c) = %v, want %v", peers, want)
	}
	peers, err = tr.Peers("/b")
	if err != nil {
		t.Fatalf("Peers(/b) failed: %v", err)
	}
	if len(peers) != 0 {
		t.Fatalf("Peers(/b) = %v, want no peers", peers)
	}
	if _, err := tr.Peers("/missing"); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("Peers missing error = %v, want ErrMountNotFound", err)
	}
	if got := tr.Stats().Groups; got != 2 {
		t.Fatalf("Stats().Groups = %d, want 2", got)
	}
	m, ok := tr.MountAt("/c")
	if !ok || m.Source != "tmpfs" || m.Mode != impl.ModeShared {
		t.Fatalf("MountAt(/c) = %+v, %v; want cloned shared mount", m, ok)
	}
}

func TestPropagateReturnsEachSharedPeerOnce(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustShare(t, tr, "/a")
	mustBind(t, tr, "/a", "/c")
	mustBind(t, tr, "/a", "/e")

	if got, want := tr.Propagate("/a"), []string{"/c", "/e"}; !slices.Equal(got, want) {
		t.Fatalf("Propagate(/a) = %v, want %v", got, want)
	}
	if got, want := tr.Propagate("/c"), []string{"/a", "/e"}; !slices.Equal(got, want) {
		t.Fatalf("Propagate(/c) = %v, want %v", got, want)
	}
	for _, path := range []string{"/a", "/c", "/e"} {
		targets := tr.Propagate(path)
		if slices.Contains(targets, path) {
			t.Fatalf("Propagate(%s) delivered to itself: %v", path, targets)
		}
		for i := 1; i < len(targets); i++ {
			if targets[i-1] >= targets[i] {
				t.Fatalf("Propagate(%s) is not strictly sorted: %v", path, targets)
			}
		}
	}
}

func TestUnmountSharedMountNotifiesRemainingPeers(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustShare(t, tr, "/a")
	mustBind(t, tr, "/a", "/c")
	mustBind(t, tr, "/a", "/e")

	if err := tr.Unmount("/c", false); err != nil {
		t.Fatalf("Unmount(/c) failed: %v", err)
	}
	peers, err := tr.Peers("/a")
	if err != nil {
		t.Fatalf("Peers(/a) failed: %v", err)
	}
	if want := []string{"/e"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/a) = %v, want %v", peers, want)
	}
	events := tr.Events(0)
	if len(events) == 0 {
		t.Fatal("shared unmount recorded no event")
	}
	last := events[len(events)-1]
	if last.Kind != impl.EventUnmount || last.Path != "/c" {
		t.Fatalf("last event = %+v, want unmount of /c", last)
	}
	if want := []string{"/a", "/e"}; !slices.Equal(last.Targets, want) {
		t.Fatalf("unmount event targets = %v, want %v", last.Targets, want)
	}
	if got := tr.Stats().Groups; got != 1 {
		t.Fatalf("Stats().Groups = %d, want 1", got)
	}
}

func TestBindValidationErrors(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	if err := tr.Mount("/a", "tmpfs", impl.FlagUnbindable); err != nil {
		t.Fatalf("Mount(/a) failed: %v", err)
	}

	if err := tr.Bind("/a", "/b", false); !errors.Is(err, impl.ErrNotBindable) {
		t.Fatalf("bind unbindable source error = %v, want ErrNotBindable", err)
	}
	mustMount(t, tr, "/c")
	if err := tr.Bind("/missing", "/x", false); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("bind missing source error = %v, want ErrMountNotFound", err)
	}
	if err := tr.Bind("/c", "/a", false); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("bind onto existing path error = %v, want ErrMountExists", err)
	}
	if err := tr.Bind("/c", "/no/child", false); !errors.Is(err, impl.ErrNoParent) {
		t.Fatalf("bind below missing parent error = %v, want ErrNoParent", err)
	}
	if err := tr.Bind("/c", "/d", false); err != nil {
		t.Fatalf("valid Bind failed: %v", err)
	}
	m, ok := tr.MountAt("/d")
	if !ok || m.Source != "tmpfs" {
		t.Fatalf("MountAt(/d) = %+v, %v; want cloned tmpfs mount", m, ok)
	}
}

func TestMoveSubtreeRemapsPeerPaths(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/a/sub")
	mustShare(t, tr, "/a")
	mustBind(t, tr, "/a", "/c")
	before := tr.Stats().Mounts

	if err := tr.Move("/a", "/x"); err != nil {
		t.Fatalf("Move(/a, /x) failed: %v", err)
	}
	if _, ok := tr.MountAt("/a"); ok {
		t.Fatal("old path /a still visible after Move")
	}
	if _, ok := tr.MountAt("/x"); !ok {
		t.Fatal("new path /x not visible after Move")
	}
	if _, ok := tr.MountAt("/x/sub"); !ok {
		t.Fatal("moved subtree lost /a/sub")
	}
	peers, err := tr.Peers("/x")
	if err != nil {
		t.Fatalf("Peers(/x) failed: %v", err)
	}
	if want := []string{"/c"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/x) = %v, want %v", peers, want)
	}
	peers, err = tr.Peers("/c")
	if err != nil {
		t.Fatalf("Peers(/c) failed: %v", err)
	}
	if want := []string{"/x"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/c) = %v, want %v", peers, want)
	}
	if got, want := tr.Propagate("/c"), []string{"/x"}; !slices.Equal(got, want) {
		t.Fatalf("Propagate(/c) = %v, want %v", got, want)
	}
	if got := tr.Stats().Mounts; got != before {
		t.Fatalf("Stats().Mounts after Move = %d, want %d", got, before)
	}
}

func TestMoveRejectsRootAndDescendantTarget(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/a/sub")
	mustMount(t, tr, "/b")

	if err := tr.Move(impl.RootPath, "/z"); !errors.Is(err, impl.ErrRootProtected) {
		t.Fatalf("Move(root) error = %v, want ErrRootProtected", err)
	}
	if err := tr.Move("/missing", "/z"); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("Move missing source error = %v, want ErrMountNotFound", err)
	}
	if err := tr.Move("/a", "/a/sub/new"); !errors.Is(err, impl.ErrBadTarget) {
		t.Fatalf("Move into own subtree error = %v, want ErrBadTarget", err)
	}
	if err := tr.Move("/a", "/b"); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("Move onto existing path error = %v, want ErrMountExists", err)
	}
	if err := tr.Move("/a", "/no/x"); !errors.Is(err, impl.ErrNoParent) {
		t.Fatalf("Move below missing parent error = %v, want ErrNoParent", err)
	}
}

func TestEventsAreMonotonicAndFilteredBySince(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustShare(t, tr, "/a")
	mustBind(t, tr, "/a", "/c")
	if err := tr.Move("/c", "/d"); err != nil {
		t.Fatalf("Move(/c, /d) failed: %v", err)
	}

	events := tr.Events(0)
	if len(events) != 4 {
		t.Fatalf("Events(0) returned %d events, want 4", len(events))
	}
	wantKinds := []string{impl.EventMount, impl.EventPropagation, impl.EventBind, impl.EventMove}
	wantPaths := []string{"/a", "/a", "/c", "/d"}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d seq = %d, want %d", i, ev.Seq, i+1)
		}
		if ev.Kind != wantKinds[i] || ev.Path != wantPaths[i] {
			t.Fatalf("event %d = %+v, want kind %s path %s", i, ev, wantKinds[i], wantPaths[i])
		}
	}
	tail := tr.Events(2)
	if len(tail) != 2 || tail[0].Seq != 3 || tail[1].Seq != 4 {
		t.Fatalf("Events(2) = %+v, want seq 3 and 4", tail)
	}
}

func TestEventsPerPathCapDropsOldest(t *testing.T) {
	tr := impl.NewMountPropagationTree(impl.Config{MaxMounts: 8, MaxDepth: 4, MaxEventsPerPath: 3})
	for i := 0; i < 3; i++ {
		mustMount(t, tr, "/a")
		if err := tr.Unmount("/a", false); err != nil {
			t.Fatalf("Unmount(/a) cycle %d failed: %v", i, err)
		}
	}

	events := tr.Events(0)
	if len(events) != 3 {
		t.Fatalf("Events(0) returned %d events, want the 3 retained ones", len(events))
	}
	wantKinds := []string{impl.EventUnmount, impl.EventMount, impl.EventUnmount}
	for i, ev := range events {
		if ev.Seq != int64(i+4) {
			t.Fatalf("retained event %d seq = %d, want %d", i, ev.Seq, i+4)
		}
		if ev.Kind != wantKinds[i] || ev.Path != "/a" {
			t.Fatalf("retained event %d = %+v, want kind %s path /a", i, ev, wantKinds[i])
		}
	}
	if got := tr.Stats().Events; got != 3 {
		t.Fatalf("Stats().Events = %d, want 3", got)
	}
	if got := tr.Events(3); len(got) != 3 {
		t.Fatalf("Events(3) returned %d events, want 3", len(got))
	}
	if got := tr.Events(6); len(got) != 0 {
		t.Fatalf("Events(6) returned %d events, want 0", len(got))
	}
}

func TestSnapshotRestorePreservesTreeAndPeers(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())
	mustMount(t, tr, "/a")
	mustMount(t, tr, "/a/sub")
	mustShare(t, tr, "/a")
	mustBind(t, tr, "/a", "/c")
	before := tr.Stats()
	data, err := tr.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewMountPropagationTree(mountConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.MountAt("/a/sub"); !ok {
		t.Fatal("restored tree lost /a/sub")
	}
	peers, err := restored.Peers("/a")
	if err != nil {
		t.Fatalf("Peers(/a) after restore failed: %v", err)
	}
	if want := []string{"/c"}; !slices.Equal(peers, want) {
		t.Fatalf("Peers(/a) after restore = %v, want %v", peers, want)
	}
	if got := restored.Stats(); got != before {
		t.Fatalf("restored Stats = %+v, want %+v", got, before)
	}
	if got := restored.Events(0); len(got) != before.Events {
		t.Fatalf("restored Events count = %d, want %d", len(got), before.Events)
	}
	if err := restored.Mount("/d", "tmpfs", 0); err != nil {
		t.Fatalf("Mount after restore failed: %v", err)
	}
	if err := restored.Mount("/a", "tmpfs", 0); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("restored duplicate check error = %v, want ErrMountExists", err)
	}
	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.MountAt("/a"); !ok {
		t.Fatal("rejected Restore damaged the current tree")
	}
}

func TestConcurrentMountSamePathHasSingleWinner(t *testing.T) {
	tr := impl.NewMountPropagationTree(mountConfig())

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	duplicates := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := tr.Mount("/a", "tmpfs", 0)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrMountExists):
				duplicates++
			}
		}()
	}
	wg.Wait()

	if winners != 1 || duplicates != workers-1 {
		t.Fatalf("concurrent Mount winners=%d duplicates=%d, want 1 and %d", winners, duplicates, workers-1)
	}
	if got := tr.Stats().Mounts; got != 2 {
		t.Fatalf("Stats().Mounts after concurrent Mount = %d, want 2", got)
	}
}
