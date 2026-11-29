package task

import (
	"errors"
	"reflect"
	"testing"
	"time"

	impl "gsb/batch52-go-game-render2-05"
)

var gazeAt = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func fourLevels() []impl.Level {
	return []impl.Level{
		{Index: 0, Rate: 1.0},
		{Index: 1, Rate: 0.75},
		{Index: 2, Rate: 0.5},
		{Index: 3, Rate: 0.25},
	}
}

func plannerReady(t *testing.T) *impl.FoveationMapPlanner {
	t.Helper()
	p := impl.NewFoveationMapPlanner()
	if err := p.SetLevels(fourLevels()); err != nil {
		t.Fatalf("SetLevels failed: %v", err)
	}
	return p
}

func squareViewport() impl.Viewport {
	return impl.Viewport{Width: 128, Height: 128, Tile: 32}
}

func gazePlanner(t *testing.T, uv impl.Vec2) *impl.FoveationMapPlanner {
	t.Helper()
	p := plannerReady(t)
	if err := p.SetGaze(impl.EyeLeft, uv, gazeAt); err != nil {
		t.Fatalf("SetGaze(left) failed: %v", err)
	}
	return p
}

func levelAt(m impl.Map, x, y int) int {
	return m.Levels[y*m.TilesX+x]
}

func TestSetGazeRejectsUnknownEye(t *testing.T) {
	p := plannerReady(t)

	for _, eye := range []string{"", "mono", "LEFT"} {
		if err := p.SetGaze(eye, impl.Vec2{X: 0.5, Y: 0.5}, gazeAt); !errors.Is(err, impl.ErrInvalidEye) {
			t.Fatalf("SetGaze(%q) error = %v, want ErrInvalidEye", eye, err)
		}
	}
}

func TestSetGazeRejectsOutOfRangeUV(t *testing.T) {
	p := plannerReady(t)

	cases := []impl.Vec2{
		{X: -0.01, Y: 0.5},
		{X: 0.5, Y: 1.01},
		{X: 1.2, Y: -0.3},
	}
	for _, uv := range cases {
		if err := p.SetGaze(impl.EyeLeft, uv, gazeAt); !errors.Is(err, impl.ErrInvalidGaze) {
			t.Fatalf("SetGaze(%+v) error = %v, want ErrInvalidGaze", uv, err)
		}
	}
}

func TestSetLevelsRejectsEmptyTable(t *testing.T) {
	p := impl.NewFoveationMapPlanner()

	if err := p.SetLevels(nil); !errors.Is(err, impl.ErrInvalidLevels) {
		t.Fatalf("SetLevels(nil) error = %v, want ErrInvalidLevels", err)
	}
	if err := p.SetLevels([]impl.Level{}); !errors.Is(err, impl.ErrInvalidLevels) {
		t.Fatalf("SetLevels(empty) error = %v, want ErrInvalidLevels", err)
	}
}

func TestSetLevelsRejectsNonMonotonicRates(t *testing.T) {
	p := impl.NewFoveationMapPlanner()

	equalRates := []impl.Level{{Index: 0, Rate: 1.0}, {Index: 1, Rate: 1.0}}
	if err := p.SetLevels(equalRates); !errors.Is(err, impl.ErrInvalidLevels) {
		t.Fatalf("equal rate error = %v, want ErrInvalidLevels", err)
	}
	badIndex := []impl.Level{{Index: 1, Rate: 1.0}, {Index: 0, Rate: 0.5}}
	if err := p.SetLevels(badIndex); !errors.Is(err, impl.ErrInvalidLevels) {
		t.Fatalf("out of order index error = %v, want ErrInvalidLevels", err)
	}
	negative := []impl.Level{{Index: 0, Rate: 1.0}, {Index: 1, Rate: -0.5}}
	if err := p.SetLevels(negative); !errors.Is(err, impl.ErrInvalidLevels) {
		t.Fatalf("negative rate error = %v, want ErrInvalidLevels", err)
	}
	if err := p.SetLevels(fourLevels()); err != nil {
		t.Fatalf("valid SetLevels failed: %v", err)
	}
}

func TestBuildRequiresGaze(t *testing.T) {
	p := plannerReady(t)

	if _, err := p.Build(impl.EyeLeft, squareViewport()); !errors.Is(err, impl.ErrNoGaze) {
		t.Fatalf("Build without gaze error = %v, want ErrNoGaze", err)
	}
}

func TestBuildRequiresLevels(t *testing.T) {
	p := impl.NewFoveationMapPlanner()
	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.5, Y: 0.5}, gazeAt); err != nil {
		t.Fatalf("SetGaze failed: %v", err)
	}

	if _, err := p.Build(impl.EyeLeft, squareViewport()); !errors.Is(err, impl.ErrNoLevels) {
		t.Fatalf("Build without levels error = %v, want ErrNoLevels", err)
	}
}

func TestBuildTileGridAndLevelBounds(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})

	m, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if m.Eye != impl.EyeLeft || m.TilesX != 4 || m.TilesY != 4 || m.Tile != 32 {
		t.Fatalf("map header = %+v, want left 4x4 tiles of 32px", m)
	}
	if len(m.Levels) != 16 {
		t.Fatalf("level table length = %d, want 16", len(m.Levels))
	}
	for i, lvl := range m.Levels {
		if lvl < 0 || lvl >= len(fourLevels()) {
			t.Fatalf("tile %d level = %d, outside the configured range", i, lvl)
		}
	}
}

func TestBuildSharpestLevelAtGazeTile(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})

	m, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if got := levelAt(m, 1, 1); got != 0 {
		t.Fatalf("gaze tile level = %d, want 0", got)
	}
	if got := levelAt(m, 2, 2); got != 1 {
		t.Fatalf("diagonal neighbour level = %d, want 1", got)
	}
}

func TestBuildLevelsGrowWithRingDistance(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})

	m, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	last := len(fourLevels()) - 1
	for y := 0; y < m.TilesY; y++ {
		for x := 0; x < m.TilesX; x++ {
			dx := x - 1
			if dx < 0 {
				dx = -dx
			}
			dy := y - 1
			if dy < 0 {
				dy = -dy
			}
			ring := dx
			if dy > ring {
				ring = dy
			}
			want := ring
			if want > last {
				want = last
			}
			if got := levelAt(m, x, y); got != want {
				t.Fatalf("tile (%d,%d) level = %d, want %d for ring %d", x, y, got, want, ring)
			}
		}
	}
}

func TestExplainMatchesBuiltMap(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})

	if _, err := p.Explain(impl.EyeLeft, impl.Tile{X: 1, Y: 1}); !errors.Is(err, impl.ErrNoMap) {
		t.Fatalf("Explain before Build error = %v, want ErrNoMap", err)
	}
	m, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	lvl, err := p.Explain(impl.EyeLeft, impl.Tile{X: 1, Y: 1})
	if err != nil {
		t.Fatalf("Explain(1,1) failed: %v", err)
	}
	if lvl.Index != levelAt(m, 1, 1) || lvl.Rate != 1.0 {
		t.Fatalf("Explain(1,1) = %+v, want index %d at rate 1", lvl, levelAt(m, 1, 1))
	}
	if _, err := p.Explain(impl.EyeLeft, impl.Tile{X: 4, Y: 0}); !errors.Is(err, impl.ErrTileRange) {
		t.Fatalf("Explain out of range error = %v, want ErrTileRange", err)
	}
	if _, err := p.Explain("mono", impl.Tile{X: 0, Y: 0}); !errors.Is(err, impl.ErrInvalidEye) {
		t.Fatalf("Explain unknown eye error = %v, want ErrInvalidEye", err)
	}
}

func TestBuildRejectsInvalidViewportAndTileBudget(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})

	badTile := impl.Viewport{Width: 128, Height: 128, Tile: 0}
	if _, err := p.Build(impl.EyeLeft, badTile); !errors.Is(err, impl.ErrInvalidViewport) {
		t.Fatalf("zero tile size error = %v, want ErrInvalidViewport", err)
	}
	badWidth := impl.Viewport{Width: 0, Height: 128, Tile: 32}
	if _, err := p.Build(impl.EyeLeft, badWidth); !errors.Is(err, impl.ErrInvalidViewport) {
		t.Fatalf("zero width error = %v, want ErrInvalidViewport", err)
	}

	if err := p.SetTileBudget(0); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("SetTileBudget(0) error = %v, want ErrInvalidBudget", err)
	}
	if err := p.SetTileBudget(4); err != nil {
		t.Fatalf("SetTileBudget(4) failed: %v", err)
	}
	if _, err := p.Build(impl.EyeLeft, squareViewport()); !errors.Is(err, impl.ErrTileBudget) {
		t.Fatalf("Build over the tile budget error = %v, want ErrTileBudget", err)
	}
	if err := p.SetTileBudget(16); err != nil {
		t.Fatalf("SetTileBudget(16) failed: %v", err)
	}
	if _, err := p.Build(impl.EyeLeft, squareViewport()); err != nil {
		t.Fatalf("Build at the tile budget failed: %v", err)
	}
}

func TestFreezeKeepsLastMap(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})
	frozen, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}

	if err := p.Freeze(impl.EyeLeft); err != nil {
		t.Fatalf("Freeze failed: %v", err)
	}
	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.875, Y: 0.875}, gazeAt.Add(time.Second)); err != nil {
		t.Fatalf("SetGaze while frozen failed: %v", err)
	}
	served, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build while frozen failed: %v", err)
	}
	if !reflect.DeepEqual(frozen, served) {
		t.Fatalf("frozen map changed:\n%v\n%v", frozen, served)
	}
	if err := p.Freeze("mono"); !errors.Is(err, impl.ErrInvalidEye) {
		t.Fatalf("Freeze on unknown eye error = %v, want ErrInvalidEye", err)
	}
}

func TestResumeRebuildsAfterFreeze(t *testing.T) {
	p := gazePlanner(t, impl.Vec2{X: 0.375, Y: 0.375})
	frozen, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}
	if err := p.Freeze(impl.EyeLeft); err != nil {
		t.Fatalf("Freeze failed: %v", err)
	}
	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.875, Y: 0.875}, gazeAt.Add(time.Second)); err != nil {
		t.Fatalf("SetGaze while frozen failed: %v", err)
	}
	if _, err := p.Build(impl.EyeLeft, squareViewport()); err != nil {
		t.Fatalf("Build while frozen failed: %v", err)
	}

	if err := p.Resume(impl.EyeLeft); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	fresh, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build after Resume failed: %v", err)
	}
	if reflect.DeepEqual(frozen, fresh) {
		t.Fatalf("map did not change after Resume")
	}
	if got := levelAt(fresh, 3, 3); got != 0 {
		t.Fatalf("tile (3,3) level after Resume = %d, want 0 under the new gaze", got)
	}
}

func TestDowngradeRequiresTwoBuilds(t *testing.T) {
	p := plannerReady(t)
	wide := impl.Viewport{Width: 256, Height: 256, Tile: 32}
	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.4375, Y: 0.3125}, gazeAt); err != nil {
		t.Fatalf("SetGaze failed: %v", err)
	}

	first, err := p.Build(impl.EyeLeft, wide)
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}
	if got := levelAt(first, 5, 2); got != 2 {
		t.Fatalf("tile (5,2) level = %d, want 2", got)
	}

	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.3125, Y: 0.3125}, gazeAt.Add(time.Second)); err != nil {
		t.Fatalf("SetGaze step left failed: %v", err)
	}
	second, err := p.Build(impl.EyeLeft, wide)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if got := levelAt(second, 5, 2); got != 2 {
		t.Fatalf("tile (5,2) level = %d after one build, want the previous level 2", got)
	}
	third, err := p.Build(impl.EyeLeft, wide)
	if err != nil {
		t.Fatalf("third Build failed: %v", err)
	}
	if got := levelAt(third, 5, 2); got != 3 {
		t.Fatalf("tile (5,2) level = %d after two builds, want the downgrade to 3", got)
	}

	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.4375, Y: 0.3125}, gazeAt.Add(2*time.Second)); err != nil {
		t.Fatalf("SetGaze step back failed: %v", err)
	}
	fourth, err := p.Build(impl.EyeLeft, wide)
	if err != nil {
		t.Fatalf("fourth Build failed: %v", err)
	}
	if got := levelAt(fourth, 5, 2); got != 2 {
		t.Fatalf("tile (5,2) level = %d, want the upgrade to 2 in a single build", got)
	}
}

func TestSnapshotRestorePreservesGazeAndLevels(t *testing.T) {
	p := plannerReady(t)
	if err := p.SetGaze(impl.EyeLeft, impl.Vec2{X: 0.375, Y: 0.375}, gazeAt); err != nil {
		t.Fatalf("SetGaze(left) failed: %v", err)
	}
	if err := p.SetGaze(impl.EyeRight, impl.Vec2{X: 0.625, Y: 0.625}, gazeAt); err != nil {
		t.Fatalf("SetGaze(right) failed: %v", err)
	}
	left, err := p.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build(left) failed: %v", err)
	}
	right, err := p.Build(impl.EyeRight, squareViewport())
	if err != nil {
		t.Fatalf("Build(right) failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	restored := impl.NewFoveationMapPlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restoredLeft, err := restored.Build(impl.EyeLeft, squareViewport())
	if err != nil {
		t.Fatalf("Build(left) after Restore failed: %v", err)
	}
	if !reflect.DeepEqual(left, restoredLeft) {
		t.Fatalf("restored left map differs:\n%v\n%v", left, restoredLeft)
	}
	restoredRight, err := restored.Build(impl.EyeRight, squareViewport())
	if err != nil {
		t.Fatalf("Build(right) after Restore failed: %v", err)
	}
	if !reflect.DeepEqual(right, restoredRight) {
		t.Fatalf("restored right map differs:\n%v\n%v", right, restoredRight)
	}
	if got := restored.Budget().UsedLevels; got != len(fourLevels()) {
		t.Fatalf("restored UsedLevels = %d, want %d", got, len(fourLevels()))
	}
	lvl, err := restored.Explain(impl.EyeLeft, impl.Tile{X: 1, Y: 1})
	if err != nil {
		t.Fatalf("Explain after Restore failed: %v", err)
	}
	if lvl.Index != 0 || lvl.Rate != 1.0 {
		t.Fatalf("Explain after Restore = %+v, want level 0 at rate 1", lvl)
	}
}
