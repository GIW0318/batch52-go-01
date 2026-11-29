package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-sys-virt2-01"
)

const (
	t1Kernel = "6.8.0-45-generic"
	t1Arch   = "amd64"
)

func newCheckpointCoordinator() *impl.CheckpointRestoreCoordinator {
	return impl.NewCheckpointRestoreCoordinator(impl.Config{
		MaxImages:              2,
		MaxOpenFilesPerProcess: 2,
		MaxNamespaces:          2,
		MaxSessions:            2,
	})
}

func addBasicTree(t *testing.T, c *impl.CheckpointRestoreCoordinator, name string) {
	t.Helper()
	tree := impl.Tree{
		Name: name,
		Processes: []impl.ProcessSpec{
			{PID: 1, PPID: 0, Name: "init", Signals: []string{"SIGTERM"}},
			{PID: 2, PPID: 1, Name: "api", OpenFiles: []string{"/etc/app.conf"}},
		},
		Mounts:     []impl.MountSpec{{GuestPath: "/data", HostPath: "/srv/data"}},
		Namespaces: []string{"pid", "mnt"},
	}
	if err := c.AddTree(tree); err != nil {
		t.Fatalf("AddTree(%q) failed: %v", name, err)
	}
}

func mustCheckpoint(t *testing.T, c *impl.CheckpointRestoreCoordinator, tree string) impl.Image {
	t.Helper()
	img, err := c.Checkpoint(tree, impl.Options{
		Label:  tree + "-label",
		Kernel: t1Kernel,
		Arch:   t1Arch,
	})
	if err != nil {
		t.Fatalf("Checkpoint(%q) failed: %v", tree, err)
	}
	if img.ID == "" {
		t.Fatalf("Checkpoint(%q) returned an empty image id", tree)
	}
	return img
}

func goodTarget() impl.Target {
	return impl.Target{Host: "host-b", Kernel: t1Kernel, Arch: t1Arch}
}

func TestCheckpointRejectsUnknownTree(t *testing.T) {
	c := newCheckpointCoordinator()

	_, err := c.Checkpoint("missing", impl.Options{Label: "probe", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrTreeNotFound) {
		t.Fatalf("Checkpoint for unknown tree error = %v, want ErrTreeNotFound", err)
	}
	if n := len(c.Images()); n != 0 {
		t.Fatalf("image count after rejected checkpoint = %d, want 0", n)
	}
}

func TestCheckpointRejectsBlankLabel(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")

	_, err := c.Checkpoint("svc", impl.Options{Label: "   ", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrInvalidLabel) {
		t.Fatalf("Checkpoint with blank label error = %v, want ErrInvalidLabel", err)
	}
	if n := len(c.Images()); n != 0 {
		t.Fatalf("image count after rejected label = %d, want 0", n)
	}
}

func TestCheckpointOrdersParentsBeforeChildren(t *testing.T) {
	c := newCheckpointCoordinator()
	tree := impl.Tree{
		Name: "ordered",
		Processes: []impl.ProcessSpec{
			{PID: 4, PPID: 3, Name: "worker"},
			{PID: 2, PPID: 1, Name: "api"},
			{PID: 3, PPID: 1, Name: "db"},
			{PID: 1, PPID: 0, Name: "init"},
		},
	}
	if err := c.AddTree(tree); err != nil {
		t.Fatalf("AddTree(ordered) failed: %v", err)
	}

	img := mustCheckpoint(t, c, "ordered")
	m, err := c.Inspect(img.ID)
	if err != nil {
		t.Fatalf("Inspect(%q) failed: %v", img.ID, err)
	}
	want := []int{1, 2, 3, 4}
	if !reflect.DeepEqual(m.PIDs, want) {
		t.Fatalf("manifest pids = %v, want %v", m.PIDs, want)
	}
}

func TestCheckpointRejectsOrphanProcess(t *testing.T) {
	c := newCheckpointCoordinator()
	tree := impl.Tree{
		Name: "orphan",
		Processes: []impl.ProcessSpec{
			{PID: 1, PPID: 0, Name: "init"},
			{PID: 5, PPID: 99, Name: "stray"},
		},
	}
	if err := c.AddTree(tree); err != nil {
		t.Fatalf("AddTree(orphan) failed: %v", err)
	}

	_, err := c.Checkpoint("orphan", impl.Options{Label: "orphan", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrOrphanProcess) {
		t.Fatalf("Checkpoint with orphan child error = %v, want ErrOrphanProcess", err)
	}
	if n := len(c.Images()); n != 0 {
		t.Fatalf("image count after rejected tree = %d, want 0", n)
	}
}

func TestCheckpointEnforcesOpenFileLimit(t *testing.T) {
	c := newCheckpointCoordinator()
	tree := impl.Tree{
		Name: "files",
		Processes: []impl.ProcessSpec{
			{PID: 1, PPID: 0, Name: "init", OpenFiles: []string{"/a", "/b", "/c"}},
		},
	}
	if err := c.AddTree(tree); err != nil {
		t.Fatalf("AddTree(files) failed: %v", err)
	}

	_, err := c.Checkpoint("files", impl.Options{Label: "files", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrTooManyOpenFiles) {
		t.Fatalf("Checkpoint with 3 open files error = %v, want ErrTooManyOpenFiles", err)
	}
	if n := len(c.Images()); n != 0 {
		t.Fatalf("image count after rejected tree = %d, want 0", n)
	}
}

func TestCheckpointEnforcesNamespaceLimit(t *testing.T) {
	c := newCheckpointCoordinator()
	tree := impl.Tree{
		Name: "ns",
		Processes: []impl.ProcessSpec{
			{PID: 1, PPID: 0, Name: "init"},
		},
		Namespaces: []string{"pid", "mnt", "net"},
	}
	if err := c.AddTree(tree); err != nil {
		t.Fatalf("AddTree(ns) failed: %v", err)
	}

	_, err := c.Checkpoint("ns", impl.Options{Label: "ns", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrTooManyNamespaces) {
		t.Fatalf("Checkpoint with 3 namespaces error = %v, want ErrTooManyNamespaces", err)
	}
}

func TestCheckpointRejectsOverImageQuota(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc-a")
	addBasicTree(t, c, "svc-b")
	first := mustCheckpoint(t, c, "svc-a")
	mustCheckpoint(t, c, "svc-b")

	_, err := c.Checkpoint("svc-a", impl.Options{Label: "third", Kernel: t1Kernel, Arch: t1Arch})
	if !errors.Is(err, impl.ErrImageQuota) {
		t.Fatalf("third checkpoint error = %v, want ErrImageQuota", err)
	}
	if n := len(c.Images()); n != 2 {
		t.Fatalf("image count after quota rejection = %d, want 2", n)
	}
	if _, err := c.Inspect(first.ID); err != nil {
		t.Fatalf("Inspect(first image) failed after quota rejection: %v", err)
	}
}

func TestPruneDropsOldestImages(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc-a")
	addBasicTree(t, c, "svc-b")
	oldest := mustCheckpoint(t, c, "svc-a")
	newest := mustCheckpoint(t, c, "svc-b")

	if err := c.Prune(1); err != nil {
		t.Fatalf("Prune(1) failed: %v", err)
	}
	if _, err := c.Inspect(oldest.ID); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("Inspect(pruned image) error = %v, want ErrImageNotFound", err)
	}
	if _, err := c.Inspect(newest.ID); err != nil {
		t.Fatalf("Inspect(newest image) failed after prune: %v", err)
	}
	if n := len(c.Images()); n != 1 {
		t.Fatalf("image count after prune = %d, want 1", n)
	}
}

func TestInspectReportsManifestFields(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")

	c.SetNow(1000)
	m, err := c.Inspect(img.ID)
	if err != nil {
		t.Fatalf("Inspect(%q) failed: %v", img.ID, err)
	}
	if m.Image != img.ID {
		t.Fatalf("manifest image = %q, want %q", m.Image, img.ID)
	}
	if m.Label != "svc-label" {
		t.Fatalf("manifest label = %q, want %q", m.Label, "svc-label")
	}
	if m.Kernel != t1Kernel || m.Arch != t1Arch {
		t.Fatalf("manifest platform = %q/%q, want %q/%q", m.Kernel, m.Arch, t1Kernel, t1Arch)
	}
	if m.OpenFiles != 1 {
		t.Fatalf("manifest open file total = %d, want 1", m.OpenFiles)
	}
	if len(m.Mounts) != 1 || m.Mounts[0].GuestPath != "/data" {
		t.Fatalf("manifest mounts = %+v, want one /data mount", m.Mounts)
	}
	if len(m.Namespaces) != 2 {
		t.Fatalf("manifest namespaces = %v, want 2 entries", m.Namespaces)
	}
	if got := m.Signals["init"]; got != "SIGTERM" {
		t.Fatalf("manifest signal for init = %q, want SIGTERM", got)
	}
}

func TestRestoreRejectsKernelMismatch(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")

	target := impl.Target{Host: "host-b", Kernel: "5.15.0-88-generic", Arch: t1Arch}
	_, err := c.RestoreProcess(img.ID, target)
	if !errors.Is(err, impl.ErrIncompatible) {
		t.Fatalf("restore with mismatched kernel error = %v, want ErrIncompatible", err)
	}
	if n := len(c.Sessions()); n != 0 {
		t.Fatalf("session count after incompatible target = %d, want 0", n)
	}
}

func TestRestoreRejectsArchMismatch(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")

	target := impl.Target{Host: "host-b", Kernel: t1Kernel, Arch: "arm64"}
	_, err := c.RestoreProcess(img.ID, target)
	if !errors.Is(err, impl.ErrIncompatible) {
		t.Fatalf("restore with mismatched architecture error = %v, want ErrIncompatible", err)
	}
}

func TestRestoreIsIdempotentPerImage(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")

	first, err := c.RestoreProcess(img.ID, goodTarget())
	if err != nil {
		t.Fatalf("RestoreProcess failed: %v", err)
	}
	if first.ID == "" {
		t.Fatal("restore returned an empty session id")
	}
	if first.State != impl.SessionOpen {
		t.Fatalf("session state = %q, want %q", first.State, impl.SessionOpen)
	}
	if len(first.Processes) != 2 {
		t.Fatalf("restored process count = %d, want 2", len(first.Processes))
	}

	second, err := c.RestoreProcess(img.ID, goodTarget())
	if err != nil {
		t.Fatalf("second RestoreProcess failed: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second restore session = %q, want %q", second.ID, first.ID)
	}
	if n := len(c.Sessions()); n != 1 {
		t.Fatalf("session count after duplicate restore = %d, want 1", n)
	}
}

func TestRestoreRejectsBlankHost(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")

	target := impl.Target{Host: "  ", Kernel: t1Kernel, Arch: t1Arch}
	_, err := c.RestoreProcess(img.ID, target)
	if !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("restore with blank host error = %v, want ErrInvalidTarget", err)
	}
	if n := len(c.Sessions()); n != 0 {
		t.Fatalf("session count after invalid target = %d, want 0", n)
	}
}

func TestRollbackKeepsCommittedSessions(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc-a")
	addBasicTree(t, c, "svc-b")
	imgA := mustCheckpoint(t, c, "svc-a")
	imgB := mustCheckpoint(t, c, "svc-b")

	sessionA, err := c.RestoreProcess(imgA.ID, goodTarget())
	if err != nil {
		t.Fatalf("restore svc-a failed: %v", err)
	}
	sessionB, err := c.RestoreProcess(imgB.ID, goodTarget())
	if err != nil {
		t.Fatalf("restore svc-b failed: %v", err)
	}

	if err := c.Commit(sessionA.ID); err != nil {
		t.Fatalf("Commit(sessionA) failed: %v", err)
	}
	if err := c.Commit(sessionA.ID); err != nil {
		t.Fatalf("second Commit(sessionA) failed: %v", err)
	}
	if err := c.Rollback(sessionB.ID); err != nil {
		t.Fatalf("Rollback(sessionB) failed: %v", err)
	}
	if err := c.Rollback(sessionB.ID); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("second Rollback(sessionB) error = %v, want ErrSessionNotFound", err)
	}

	sessions := c.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("session count after rollback = %d, want 1", len(sessions))
	}
	if sessions[0].ID != sessionA.ID || sessions[0].State != impl.SessionCommitted {
		t.Fatalf("remaining session = %+v, want committed %q", sessions[0], sessionA.ID)
	}
	if err := c.Rollback(sessionA.ID); !errors.Is(err, impl.ErrSessionCommitted) {
		t.Fatalf("Rollback(committed session) error = %v, want ErrSessionCommitted", err)
	}
}

func TestExportImportRestoresImagesAndSessions(t *testing.T) {
	c := newCheckpointCoordinator()
	addBasicTree(t, c, "svc")
	img := mustCheckpoint(t, c, "svc")
	session, err := c.RestoreProcess(img.ID, goodTarget())
	if err != nil {
		t.Fatalf("RestoreProcess failed: %v", err)
	}
	if err := c.Commit(session.ID); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	data, err := c.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportState returned an empty payload")
	}

	restored := newCheckpointCoordinator()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	if n := len(restored.Images()); n != 1 {
		t.Fatalf("image count after import = %d, want 1", n)
	}
	if _, err := restored.Inspect(img.ID); err != nil {
		t.Fatalf("Inspect after import failed: %v", err)
	}
	sessions := restored.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("session count after import = %d, want 1", len(sessions))
	}
	if sessions[0].State != impl.SessionCommitted || sessions[0].Image != img.ID {
		t.Fatalf("imported session = %+v, want committed session for %q", sessions[0], img.ID)
	}
	if err := restored.ImportState([]byte("this is not a snapshot")); !errors.Is(err, impl.ErrBadState) {
		t.Fatalf("ImportState with garbage error = %v, want ErrBadState", err)
	}
}
