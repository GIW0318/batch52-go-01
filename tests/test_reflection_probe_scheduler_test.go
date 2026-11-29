package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-game-render-04"
)

const probeRes = 16

func probeScheduler(t *testing.T, maxProbes, facesPerFrame, maxSteps, maxUpload int) *impl.ReflectionProbeScheduler {
	t.Helper()
	s, err := impl.NewReflectionProbeScheduler(maxProbes, facesPerFrame, maxSteps, maxUpload)
	if err != nil {
		t.Fatalf("NewReflectionProbeScheduler(%d, %d, %d, %d) failed: %v", maxProbes, facesPerFrame, maxSteps, maxUpload, err)
	}
	return s
}

func addProbe(t *testing.T, s *impl.ReflectionProbeScheduler, id string, pos impl.Vec3, radius float64) {
	t.Helper()
	err := s.AddProbe(impl.ProbeDesc{ID: id, Position: pos, Radius: radius, Resolution: probeRes})
	if err != nil {
		t.Fatalf("AddProbe(%q) failed: %v", id, err)
	}
}

func TestNewRejectsInvalidBudget(t *testing.T) {
	cases := [][4]int{
		{0, 6, 8, 1 << 20},
		{8, 0, 8, 1 << 20},
		{8, 6, 0, 1 << 20},
		{8, 6, 8, 0},
	}
	for _, c := range cases {
		if _, err := impl.NewReflectionProbeScheduler(c[0], c[1], c[2], c[3]); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config %v error = %v, want ErrInvalidConfig", c, err)
		}
	}
}

func TestAddProbeValidatesIdentifierAndBudget(t *testing.T) {
	s := probeScheduler(t, 1, 6, 8, 1<<20)

	err := s.AddProbe(impl.ProbeDesc{ID: "  ", Radius: 10, Resolution: probeRes})
	if !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("blank probe error = %v, want ErrInvalidProbe", err)
	}
	err = s.AddProbe(impl.ProbeDesc{ID: "zero-radius", Radius: 0, Resolution: probeRes})
	if !errors.Is(err, impl.ErrInvalidProbe) {
		t.Fatalf("zero radius error = %v, want ErrInvalidProbe", err)
	}

	addProbe(t, s, "main", impl.Vec3{}, 10)
	if err := s.AddProbe(impl.ProbeDesc{ID: "main", Radius: 10, Resolution: probeRes}); !errors.Is(err, impl.ErrProbeExists) {
		t.Fatalf("duplicate probe error = %v, want ErrProbeExists", err)
	}
	if err := s.AddProbe(impl.ProbeDesc{ID: "extra", Radius: 10, Resolution: probeRes}); !errors.Is(err, impl.ErrTooManyProbes) {
		t.Fatalf("over-budget probe error = %v, want ErrTooManyProbes", err)
	}
}

func TestRemoveProbeReportsUnknownAndDiscardCount(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	if _, err := s.RemoveProbe("missing"); !errors.Is(err, impl.ErrUnknownProbe) {
		t.Fatalf("RemoveProbe(missing) error = %v, want ErrUnknownProbe", err)
	}

	addProbe(t, s, "main", impl.Vec3{}, 10)
	discarded, err := s.RemoveProbe("main")
	if err != nil {
		t.Fatalf("RemoveProbe(main) failed: %v", err)
	}
	if discarded != 0 {
		t.Fatalf("discarded faces = %d, want 0", discarded)
	}
	if stats := s.Stats(); stats.Probes != 0 {
		t.Fatalf("probe count = %d, want 0", stats.Probes)
	}
}

func TestMarkDirtyRejectsUnknownProbeAndBadFace(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	if err := s.MarkDirty("missing", []impl.Face{impl.FacePosX}); !errors.Is(err, impl.ErrUnknownProbe) {
		t.Fatalf("MarkDirty(missing) error = %v, want ErrUnknownProbe", err)
	}

	addProbe(t, s, "main", impl.Vec3{}, 10)
	if err := s.MarkDirty("main", []impl.Face{impl.FaceCount}); !errors.Is(err, impl.ErrInvalidFace) {
		t.Fatalf("face 6 error = %v, want ErrInvalidFace", err)
	}
	if err := s.MarkDirty("main", []impl.Face{impl.Face(-1)}); !errors.Is(err, impl.ErrInvalidFace) {
		t.Fatalf("face -1 error = %v, want ErrInvalidFace", err)
	}
}

func TestMarkDirtyMergesDuplicateFaces(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)

	if err := s.MarkDirty("main", []impl.Face{impl.FacePosX, impl.FacePosX, impl.FaceNegX}); err != nil {
		t.Fatalf("first MarkDirty failed: %v", err)
	}
	if stats := s.Stats(); stats.DirtyFaces != 2 {
		t.Fatalf("dirty faces = %d, want 2", stats.DirtyFaces)
	}
	if err := s.MarkDirty("main", []impl.Face{impl.FaceNegX, impl.FacePosY}); err != nil {
		t.Fatalf("second MarkDirty failed: %v", err)
	}
	if stats := s.Stats(); stats.DirtyFaces != 3 {
		t.Fatalf("dirty faces after merge = %d, want 3", stats.DirtyFaces)
	}
}

func TestSchedulePrefersHigherPriorityProbe(t *testing.T) {
	s := probeScheduler(t, 4, 1, 8, 1<<20)
	addProbe(t, s, "near", impl.Vec3{X: 5}, 8)
	addProbe(t, s, "far", impl.Vec3{X: 10}, 20)
	if err := s.MarkDirty("near", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty(near) failed: %v", err)
	}
	if err := s.MarkDirty("far", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty(far) failed: %v", err)
	}

	tasks, err := s.Schedule(impl.Vec3{}, 1)
	if err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("task count = %d, want 1", len(tasks))
	}
	if tasks[0].ProbeID != "far" {
		t.Fatalf("scheduled probe = %q, want far", tasks[0].ProbeID)
	}
	if tasks[0].Priority <= 0 {
		t.Fatalf("priority = %v, want positive", tasks[0].Priority)
	}
	if got := s.FacesFor("near"); len(got) != 0 {
		t.Fatalf("near scheduled faces = %v, want none", got)
	}
}

func TestScheduleIsStableForEqualPriority(t *testing.T) {
	s := probeScheduler(t, 4, 1, 8, 1<<20)
	addProbe(t, s, "alpha", impl.Vec3{X: 3}, 10)
	addProbe(t, s, "beta", impl.Vec3{X: 3}, 10)
	if err := s.MarkDirty("beta", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty(beta) failed: %v", err)
	}
	if err := s.MarkDirty("alpha", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty(alpha) failed: %v", err)
	}

	tasks, err := s.Schedule(impl.Vec3{}, 1)
	if err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("task count = %d, want 1", len(tasks))
	}
	if tasks[0].ProbeID != "alpha" {
		t.Fatalf("scheduled probe = %q, want registration order alpha", tasks[0].ProbeID)
	}
}

func TestScheduleRespectsFaceBudgetAndDedupesPerFrame(t *testing.T) {
	s := probeScheduler(t, 4, 2, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)
	faces := []impl.Face{impl.FacePosX, impl.FaceNegX, impl.FacePosY, impl.FaceNegY, impl.FacePosZ, impl.FaceNegZ}
	if err := s.MarkDirty("main", faces); err != nil {
		t.Fatalf("MarkDirty failed: %v", err)
	}

	tasks, err := s.Schedule(impl.Vec3{}, 1)
	if err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("task count = %d, want 2", len(tasks))
	}
	if tasks[0].Face != impl.FacePosX || tasks[1].Face != impl.FaceNegX {
		t.Fatalf("scheduled faces = %v/%v, want pos-x/neg-x", tasks[0].Face, tasks[1].Face)
	}

	again, err := s.Schedule(impl.Vec3{}, 1)
	if err != nil {
		t.Fatalf("second Schedule failed: %v", err)
	}
	if len(again) != 2 {
		t.Fatalf("second task count = %d, want 2", len(again))
	}
	if got := s.FacesFor("main"); len(got) != 2 || got[0] != impl.FacePosX || got[1] != impl.FaceNegX {
		t.Fatalf("scheduled faces after replay = %v, want pos-x/neg-x", got)
	}
}

func TestFacesForIsSortedAndEmptyForUnknownProbe(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)
	if err := s.MarkDirty("main", []impl.Face{impl.FaceNegZ, impl.FacePosY, impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty failed: %v", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 1); err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}

	got := s.FacesFor("main")
	want := []impl.Face{impl.FacePosX, impl.FacePosY, impl.FaceNegZ}
	if len(got) != len(want) {
		t.Fatalf("scheduled faces = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("scheduled faces = %v, want %v", got, want)
		}
	}
	if extra := s.FacesFor("missing"); len(extra) != 0 {
		t.Fatalf("unknown probe faces = %v, want none", extra)
	}
}

func TestConvolveStepsAndUploadBytesFollowResolution(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)
	if err := s.MarkDirty("main", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty failed: %v", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 1); err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}

	if steps := s.ConvolveSteps("main"); steps != 4 {
		t.Fatalf("convolve steps = %d, want 4 for 16px", steps)
	}
	stats := s.Stats()
	if stats.ConvolveSteps != 4 {
		t.Fatalf("stats convolve steps = %d, want 4", stats.ConvolveSteps)
	}
	if stats.UploadBytes != 16*16*4 {
		t.Fatalf("upload bytes = %d, want %d", stats.UploadBytes, 16*16*4)
	}
	if stats.ScheduledFaces != 1 {
		t.Fatalf("scheduled faces = %d, want 1", stats.ScheduledFaces)
	}
}

func TestAssignSlotAndDeferredRelease(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)

	if err := s.AssignSlot("main", 3); err != nil {
		t.Fatalf("AssignSlot failed: %v", err)
	}
	if stats := s.Stats(); stats.SlotsUsed != 1 {
		t.Fatalf("slots used = %d, want 1", stats.SlotsUsed)
	}
	if err := s.AssignSlot("main", 3); err != nil {
		t.Fatalf("idempotent AssignSlot failed: %v", err)
	}

	if err := s.ReleaseSlot(3); err != nil {
		t.Fatalf("ReleaseSlot failed: %v", err)
	}
	if err := s.ReleaseSlot(3); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("second ReleaseSlot error = %v, want ErrSlotEmpty", err)
	}
	if stats := s.Stats(); stats.SlotsUsed != 1 {
		t.Fatalf("slots used after release = %d, want deferred 1", stats.SlotsUsed)
	}
	if _, err := s.Schedule(impl.Vec3{}, 1); err != nil {
		t.Fatalf("Schedule(1) failed: %v", err)
	}
	if stats := s.Stats(); stats.SlotsUsed != 1 {
		t.Fatalf("slots used after one frame = %d, want 1", stats.SlotsUsed)
	}
	if _, err := s.Schedule(impl.Vec3{}, 2); err != nil {
		t.Fatalf("Schedule(2) failed: %v", err)
	}
	if stats := s.Stats(); stats.SlotsUsed != 0 {
		t.Fatalf("slots used after two frames = %d, want 0", stats.SlotsUsed)
	}
}

func TestScheduleRejectsFrameRegression(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)

	if _, err := s.Schedule(impl.Vec3{}, 3); err != nil {
		t.Fatalf("Schedule(3) failed: %v", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 2); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("Schedule(2) error = %v, want ErrFrameRegression", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 3); err != nil {
		t.Fatalf("Schedule(3) replay failed: %v", err)
	}
}

func TestCommitFaceAdvancesVersionAcrossSnapshot(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)
	if err := s.AssignSlot("main", 2); err != nil {
		t.Fatalf("AssignSlot failed: %v", err)
	}
	if err := s.MarkDirty("main", []impl.Face{impl.FacePosX}); err != nil {
		t.Fatalf("MarkDirty failed: %v", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 1); err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}
	firstVersion, err := s.CommitFace("main", impl.FacePosX)
	if err != nil {
		t.Fatalf("CommitFace failed: %v", err)
	}
	if firstVersion == 0 {
		t.Fatalf("first version = 0, want positive")
	}
	if s.Ready("main") {
		t.Fatal("probe with one committed face must not be ready")
	}

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := probeScheduler(t, 4, 6, 8, 1<<20)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Probes != 1 || stats.SlotsUsed != 1 {
		t.Fatalf("restored stats = %+v, want 1 probe and 1 slot", stats)
	}

	if err := restored.MarkDirty("main", []impl.Face{impl.FaceNegX}); err != nil {
		t.Fatalf("MarkDirty after restore failed: %v", err)
	}
	if _, err := restored.Schedule(impl.Vec3{}, 2); err != nil {
		t.Fatalf("Schedule after restore failed: %v", err)
	}
	secondVersion, err := restored.CommitFace("main", impl.FaceNegX)
	if err != nil {
		t.Fatalf("CommitFace after restore failed: %v", err)
	}
	if secondVersion <= firstVersion {
		t.Fatalf("version after restore = %d, want greater than %d", secondVersion, firstVersion)
	}
}

func TestReadyRequiresAllSixCommittedFaces(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)
	faces := []impl.Face{impl.FacePosX, impl.FaceNegX, impl.FacePosY, impl.FaceNegY, impl.FacePosZ, impl.FaceNegZ}
	if err := s.MarkDirty("main", faces); err != nil {
		t.Fatalf("MarkDirty failed: %v", err)
	}
	if _, err := s.Schedule(impl.Vec3{}, 1); err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}

	for i, face := range faces {
		if _, err := s.CommitFace("main", face); err != nil {
			t.Fatalf("CommitFace(%v) failed: %v", face, err)
		}
		if i < len(faces)-1 && s.Ready("main") {
			t.Fatalf("probe became ready after %d faces", i+1)
		}
	}
	if !s.Ready("main") {
		t.Fatal("probe with six committed faces must be ready")
	}
	if stats := s.Stats(); stats.Captures != 6 {
		t.Fatalf("captures = %d, want 6", stats.Captures)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	s := probeScheduler(t, 4, 6, 8, 1<<20)
	addProbe(t, s, "main", impl.Vec3{}, 10)

	if err := s.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
}
