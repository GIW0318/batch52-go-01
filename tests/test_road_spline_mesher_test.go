package task

import (
	"errors"
	"math"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-render-05"
)

func mesherFixture(t *testing.T, maxPoints, maxVertices int, maxChunkLength float64) *impl.RoadSplineMesher {
	t.Helper()
	m, err := impl.NewRoadSplineMesher(maxPoints, maxVertices, maxChunkLength)
	if err != nil {
		t.Fatalf("NewRoadSplineMesher(%d, %d, %v) failed: %v", maxPoints, maxVertices, maxChunkLength, err)
	}
	return m
}

func straightSpline() impl.SplineDesc {
	return impl.SplineDesc{
		ID:        "road-a",
		Points:    []impl.Vec3{{X: 0}, {X: 50}, {X: 100}},
		Tolerance: 5,
		Width:     8,
	}
}

func addStraight(t *testing.T, m *impl.RoadSplineMesher) {
	t.Helper()
	if err := m.AddSpline(straightSpline()); err != nil {
		t.Fatalf("AddSpline(road-a) failed: %v", err)
	}
}

func closeVec(a, b impl.Vec3) bool {
	const eps = 1e-6
	return math.Abs(a.X-b.X) < eps && math.Abs(a.Y-b.Y) < eps && math.Abs(a.Z-b.Z) < eps
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	if _, err := impl.NewRoadSplineMesher(0, 64, 50); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero control point budget error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewRoadSplineMesher(16, 0, 50); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero vertex budget error = %v, want ErrInvalidConfig", err)
	}
	if _, err := impl.NewRoadSplineMesher(16, 64, 0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero chunk length error = %v, want ErrInvalidConfig", err)
	}
}

func TestAddSplineValidatesDescriptor(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)

	bad := []impl.SplineDesc{
		{ID: "  ", Points: []impl.Vec3{{X: 0}, {X: 10}}, Tolerance: 1, Width: 6},
		{ID: "short", Points: []impl.Vec3{{X: 0}}, Tolerance: 1, Width: 6},
		{ID: "tol", Points: []impl.Vec3{{X: 0}, {X: 10}}, Tolerance: 0, Width: 6},
		{ID: "width", Points: []impl.Vec3{{X: 0}, {X: 10}}, Tolerance: 1, Width: 0},
	}
	for _, desc := range bad {
		if err := m.AddSpline(desc); !errors.Is(err, impl.ErrInvalidSpline) {
			t.Fatalf("AddSpline(%q) error = %v, want ErrInvalidSpline", desc.ID, err)
		}
	}

	capped := mesherFixture(t, 2, 256, 50)
	desc := impl.SplineDesc{
		ID:        "capped",
		Points:    []impl.Vec3{{X: 0}, {X: 10}, {X: 20}},
		Tolerance: 1,
		Width:     6,
	}
	if err := capped.AddSpline(desc); !errors.Is(err, impl.ErrControlPointLimit) {
		t.Fatalf("over-budget control points error = %v, want ErrControlPointLimit", err)
	}
}

func TestAddSplineRejectsDuplicate(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)

	if err := m.AddSpline(straightSpline()); !errors.Is(err, impl.ErrSplineExists) {
		t.Fatalf("duplicate spline error = %v, want ErrSplineExists", err)
	}
}

func TestRemoveSplineReportsRemovedChunks(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	if _, err := m.RemoveSpline("missing"); !errors.Is(err, impl.ErrUnknownSpline) {
		t.Fatalf("RemoveSpline(missing) error = %v, want ErrUnknownSpline", err)
	}

	addStraight(t, m)
	chunks, err := m.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(chunks))
	}
	removed, err := m.RemoveSpline("road-a")
	if err != nil {
		t.Fatalf("RemoveSpline(road-a) failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed chunks = %d, want 2", removed)
	}
	if stats := m.ChunkStats("road-a"); len(stats) != 0 {
		t.Fatalf("chunk stats after removal = %v, want empty", stats)
	}
}

func TestLengthAndSampleAtRange(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)

	length, err := m.Length("road-a")
	if err != nil {
		t.Fatalf("Length failed: %v", err)
	}
	if length <= 0 {
		t.Fatalf("length = %v, want positive", length)
	}
	if _, err := m.SampleAt("road-a", -1); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("negative distance error = %v, want ErrInvalidRange", err)
	}
	if _, err := m.SampleAt("road-a", length+0.5); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("beyond length error = %v, want ErrInvalidRange", err)
	}

	sample, err := m.SampleAt("road-a", 40)
	if err != nil {
		t.Fatalf("SampleAt(40) failed: %v", err)
	}
	if sample.Distance != 40 {
		t.Fatalf("sample distance = %v, want 40", sample.Distance)
	}
}

func TestBakeRangeProducesChunks(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)

	chunks, err := m.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(chunks))
	}
	for i, chunk := range chunks {
		if chunk.Index != i {
			t.Fatalf("chunk[%d] index = %d", i, chunk.Index)
		}
		if len(chunk.Vertices) == 0 || len(chunk.Vertices) > 256 {
			t.Fatalf("chunk[%d] vertex count = %d, want 1..256", i, len(chunk.Vertices))
		}
		if len(chunk.Vertices)%2 != 0 {
			t.Fatalf("chunk[%d] vertex count = %d, want an even number", i, len(chunk.Vertices))
		}
		if len(chunk.LeftEdge) != len(chunk.Vertices)/2 || len(chunk.RightEdge) != len(chunk.Vertices)/2 {
			t.Fatalf("chunk[%d] edge counts = %d/%d, want %d", i, len(chunk.LeftEdge), len(chunk.RightEdge), len(chunk.Vertices)/2)
		}
		if len(chunk.UVs) != len(chunk.Vertices) || len(chunk.Normals) != len(chunk.Vertices) {
			t.Fatalf("chunk[%d] uv/normal counts = %d/%d, want %d", i, len(chunk.UVs), len(chunk.Normals), len(chunk.Vertices))
		}
	}
	if chunks[0].StartDist != 0 || chunks[0].EndDist != 50 {
		t.Fatalf("chunk[0] range = %v..%v, want 0..50", chunks[0].StartDist, chunks[0].EndDist)
	}
	if chunks[1].StartDist != 50 || chunks[1].EndDist != 100 {
		t.Fatalf("chunk[1] range = %v..%v, want 50..100", chunks[1].StartDist, chunks[1].EndDist)
	}
}

func TestBakeIsDeterministic(t *testing.T) {
	first := mesherFixture(t, 16, 256, 50)
	second := mesherFixture(t, 16, 256, 50)
	addStraight(t, first)
	addStraight(t, second)

	a, err := first.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("first BakeRange failed: %v", err)
	}
	b, err := second.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("second BakeRange failed: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("identical splines produced different chunks")
	}
}

func TestLongRangeSplitsByMaxChunkLength(t *testing.T) {
	m := mesherFixture(t, 16, 256, 10)
	addStraight(t, m)

	chunks, err := m.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if len(chunks) != 10 {
		t.Fatalf("chunk count = %d, want 10", len(chunks))
	}
	for i, chunk := range chunks {
		wantStart := float64(i) * 10
		if math.Abs(chunk.StartDist-wantStart) > 1e-9 || math.Abs(chunk.EndDist-wantStart-10) > 1e-9 {
			t.Fatalf("chunk[%d] range = %v..%v, want %v..%v", i, chunk.StartDist, chunk.EndDist, wantStart, wantStart+10)
		}
	}
}

func TestSampleAtEdgesAndTextureCoordinate(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)

	sample, err := m.SampleAt("road-a", 50)
	if err != nil {
		t.Fatalf("SampleAt(50) failed: %v", err)
	}
	if math.Abs(sample.TextureU-5) > 1e-9 {
		t.Fatalf("texture u = %v, want 5", sample.TextureU)
	}
	if math.Abs(sample.Left.Z-sample.Right.Z) < 1e-9 {
		t.Fatalf("left/right edges overlap at z = %v", sample.Left.Z)
	}
	if width := math.Abs(sample.Left.Z - sample.Right.Z); math.Abs(width-8) > 1e-6 {
		t.Fatalf("road width = %v, want 8", width)
	}
	if sample.Left.X != 50 || sample.Right.X != 50 {
		t.Fatalf("edge x = %v/%v, want 50/50", sample.Left.X, sample.Right.X)
	}
	if sample.Normal == (impl.Vec3{}) {
		t.Fatalf("normal = %+v, want a unit direction", sample.Normal)
	}
}

func TestSetProfileTransitionsAcrossGlobalDistance(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)
	profile := impl.RoadProfile{HalfWidth: 5, CrossSlope: 0.02, Superelevation: 0.08, TransitionLength: 50}
	if err := m.SetProfile("road-a", profile); err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}

	cases := []struct {
		dist float64
		want float64
	}{
		{0, 0.02},
		{25, 0.06},
		{50, 0.10},
		{75, 0.10},
	}
	for _, c := range cases {
		sample, err := m.SampleAt("road-a", c.dist)
		if err != nil {
			t.Fatalf("SampleAt(%v) failed: %v", c.dist, err)
		}
		if math.Abs(sample.CrossSlope-c.want) > 1e-9 {
			t.Fatalf("cross slope at %v = %v, want %v", c.dist, sample.CrossSlope, c.want)
		}
	}
	if err := m.SetProfile("road-a", impl.RoadProfile{HalfWidth: 0}); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("zero half width error = %v, want ErrInvalidProfile", err)
	}
}

func TestClosedSplineSharesStartAndEndSection(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	closed := impl.SplineDesc{
		ID:        "loop",
		Points:    []impl.Vec3{{X: 0}, {X: 50}, {X: 50, Z: 50}, {Z: 50}},
		Closed:    true,
		Tolerance: 5,
		Width:     8,
	}
	if err := m.AddSpline(closed); err != nil {
		t.Fatalf("AddSpline(loop) failed: %v", err)
	}
	length, err := m.Length("loop")
	if err != nil {
		t.Fatalf("Length(loop) failed: %v", err)
	}
	if length <= 0 {
		t.Fatalf("closed spline length = %v, want positive", length)
	}

	start, err := m.SampleAt("loop", 0)
	if err != nil {
		t.Fatalf("SampleAt(0) failed: %v", err)
	}
	end, err := m.SampleAt("loop", length)
	if err != nil {
		t.Fatalf("SampleAt(length) failed: %v", err)
	}
	if !closeVec(start.Position, end.Position) || !closeVec(start.Left, end.Left) || !closeVec(start.Right, end.Right) {
		t.Fatalf("closed section start = %+v/%+v/%+v, end = %+v/%+v/%+v", start.Position, start.Left, start.Right, end.Position, end.Left, end.Right)
	}
	if !closeVec(start.Normal, end.Normal) {
		t.Fatalf("closed normals diverge: %+v vs %+v", start.Normal, end.Normal)
	}
}

func TestAdjacentChunksShareSeam(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)
	chunks, err := m.BakeRange("road-a", 0, 100)
	if err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(chunks))
	}

	seam, err := m.SeamOf("road-a", 0)
	if err != nil {
		t.Fatalf("SeamOf(0) failed: %v", err)
	}
	if !seam.Matched {
		t.Fatal("seam between two chunks is not matched")
	}
	if math.Abs(seam.Distance-50) > 1e-9 {
		t.Fatalf("seam distance = %v, want 50", seam.Distance)
	}
	if !closeVec(seam.Left, chunks[0].LeftEdge[len(chunks[0].LeftEdge)-1]) {
		t.Fatalf("seam left = %+v, want previous chunk end %+v", seam.Left, chunks[0].LeftEdge[len(chunks[0].LeftEdge)-1])
	}
	if !closeVec(seam.Right, chunks[1].RightEdge[0]) {
		t.Fatalf("seam right = %+v, want next chunk start %+v", seam.Right, chunks[1].RightEdge[0])
	}
	if _, err := m.SeamOf("road-a", 5); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("SeamOf(5) error = %v, want ErrInvalidRange", err)
	}
}

func TestUpdateSplineMarksAffectedChunksDirty(t *testing.T) {
	m := mesherFixture(t, 16, 256, 10)
	addStraight(t, m)
	if _, err := m.BakeRange("road-a", 0, 100); err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	before := m.ChunkStats("road-a")
	if len(before) != 10 {
		t.Fatalf("chunk count = %d, want 10", len(before))
	}

	points := []impl.Vec3{{X: 0}, {X: 50, Z: 4}, {X: 100}}
	affected, err := m.UpdateSpline("road-a", points)
	if err != nil {
		t.Fatalf("UpdateSpline failed: %v", err)
	}
	if affected < 1 || affected > len(before) {
		t.Fatalf("affected chunks = %d, want 1..%d", affected, len(before))
	}

	rebaked, err := m.Rebake("road-a")
	if err != nil {
		t.Fatalf("Rebake failed: %v", err)
	}
	if rebaked != affected {
		t.Fatalf("rebaked chunks = %d, want %d", rebaked, affected)
	}

	after := m.ChunkStats("road-a")
	totalBakes := 0
	for _, stat := range after {
		if stat.Dirty {
			t.Fatalf("chunk %d still dirty after Rebake", stat.Index)
		}
		totalBakes += stat.Bakes
	}
	if totalBakes != len(after)+affected {
		t.Fatalf("total bakes = %d, want %d", totalBakes, len(after)+affected)
	}
}

func TestSetProfileMarksAllChunksDirty(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)
	if _, err := m.BakeRange("road-a", 0, 100); err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if err := m.SetProfile("road-a", impl.RoadProfile{HalfWidth: 6, CrossSlope: 0.01, Superelevation: 0.05, TransitionLength: 40}); err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}

	for _, stat := range m.ChunkStats("road-a") {
		if !stat.Dirty {
			t.Fatalf("chunk %d not marked dirty after profile change", stat.Index)
		}
	}
	rebaked, err := m.Rebake("road-a")
	if err != nil {
		t.Fatalf("Rebake failed: %v", err)
	}
	if rebaked != 2 {
		t.Fatalf("rebaked chunks = %d, want 2", rebaked)
	}
	for _, stat := range m.ChunkStats("road-a") {
		if stat.Dirty {
			t.Fatalf("chunk %d still dirty after Rebake", stat.Index)
		}
		if stat.Bakes != 2 {
			t.Fatalf("chunk %d bakes = %d, want 2", stat.Index, stat.Bakes)
		}
	}
}

func TestSnapshotRestoreAndMalformedPayload(t *testing.T) {
	m := mesherFixture(t, 16, 256, 50)
	addStraight(t, m)
	if _, err := m.BakeRange("road-a", 0, 100); err != nil {
		t.Fatalf("BakeRange failed: %v", err)
	}
	if err := m.SetProfile("road-a", impl.RoadProfile{HalfWidth: 5, CrossSlope: 0.02, Superelevation: 0.08, TransitionLength: 50}); err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}
	if _, err := m.Rebake("road-a"); err != nil {
		t.Fatalf("Rebake failed: %v", err)
	}

	snap, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := mesherFixture(t, 16, 256, 50)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.ChunkStats("road-a")
	if len(stats) != 2 {
		t.Fatalf("restored chunk count = %d, want 2", len(stats))
	}
	for _, stat := range stats {
		if stat.Dirty || stat.Vertices == 0 {
			t.Fatalf("restored chunk stat = %+v, want clean with vertices", stat)
		}
	}
	sample, err := restored.SampleAt("road-a", 25)
	if err != nil {
		t.Fatalf("SampleAt after restore failed: %v", err)
	}
	if math.Abs(sample.CrossSlope-0.06) > 1e-9 {
		t.Fatalf("restored cross slope = %v, want 0.06", sample.CrossSlope)
	}
	if seam, err := restored.SeamOf("road-a", 0); err != nil || !seam.Matched {
		t.Fatalf("SeamOf after restore = %+v/%v, want matched", seam, err)
	}

	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
}
