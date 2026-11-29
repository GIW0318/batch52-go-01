package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-other2-04"
)

func solvedCells() [81]int {
	return [81]int{
		5, 3, 4, 6, 7, 8, 9, 1, 2,
		6, 7, 2, 1, 9, 5, 3, 4, 8,
		1, 9, 8, 3, 4, 2, 5, 6, 7,
		8, 5, 9, 7, 6, 1, 4, 2, 3,
		4, 2, 6, 8, 5, 3, 7, 9, 1,
		7, 1, 3, 9, 2, 4, 8, 5, 6,
		9, 6, 1, 5, 3, 7, 2, 8, 4,
		2, 8, 7, 4, 1, 9, 6, 3, 5,
		3, 4, 5, 2, 8, 6, 1, 7, 9,
	}
}

func generatorFixture(t *testing.T) *impl.PuzzleGridGenerator {
	t.Helper()
	g := impl.NewPuzzleGridGenerator()
	if err := g.SetSymmetry(impl.SymmetryRot180); err != nil {
		t.Fatalf("SetSymmetry failed: %v", err)
	}
	return g
}

func firstEmpty(p impl.Puzzle) int {
	for i, v := range p.Cells {
		if v == 0 {
			return i
		}
	}
	return -1
}

func TestSetSymmetryValidatesMode(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	if err := g.SetSymmetry(impl.SymmetryMirror); err != nil {
		t.Fatalf("SetSymmetry(mirror) failed: %v", err)
	}
	if err := g.SetSymmetry("diagonal"); !errors.Is(err, impl.ErrBadSymmetry) {
		t.Fatalf("SetSymmetry(diagonal) error = %v, want ErrBadSymmetry", err)
	}
}

func TestGenerateIsDeterministicForSeedAndLevel(t *testing.T) {
	g := generatorFixture(t)
	first, err := g.Generate(42, impl.LevelEasy)
	if err != nil {
		t.Fatalf("first Generate failed: %v", err)
	}
	second, err := g.Generate(42, impl.LevelEasy)
	if err != nil {
		t.Fatalf("second Generate failed: %v", err)
	}
	if first.Seed != 42 || first.Level != impl.LevelEasy {
		t.Fatalf("puzzle metadata = seed %d level %d, want 42 and easy", first.Seed, first.Level)
	}
	if !reflect.DeepEqual(first.Cells, second.Cells) {
		t.Fatal("same seed and level produced different cells")
	}
}

func TestGenerateEasyPuzzleIsUniqueAndRatedEasy(t *testing.T) {
	g := generatorFixture(t)
	p, err := g.Generate(7, impl.LevelEasy)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	issues, err := g.Validate(p)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("generated easy puzzle issues = %+v, want none", issues)
	}
	n, err := g.CountSolutions(p, 2)
	if err != nil {
		t.Fatalf("CountSolutions failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("solutions = %d, want exactly 1", n)
	}
	level, err := g.Rate(p)
	if err != nil {
		t.Fatalf("Rate failed: %v", err)
	}
	if level != impl.LevelEasy {
		t.Fatalf("Rate = %d, want easy", level)
	}
}

func TestGenerateHardPuzzleIsUniqueAndRatedHard(t *testing.T) {
	g := generatorFixture(t)
	p, err := g.Generate(9, impl.LevelHard)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	n, err := g.CountSolutions(p, 2)
	if err != nil {
		t.Fatalf("CountSolutions failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("solutions = %d, want exactly 1", n)
	}
	level, err := g.Rate(p)
	if err != nil {
		t.Fatalf("Rate failed: %v", err)
	}
	if level != impl.LevelHard {
		t.Fatalf("Rate = %d, want hard", level)
	}
}

func TestSolveReturnsFilledGridForSolvedPuzzle(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	p := impl.Puzzle{Cells: solvedCells()}
	got, err := g.Solve(p)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	want := impl.Grid(solvedCells())
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Solve returned a different grid")
	}
}

func TestSolveRejectsConflictingPuzzle(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	var cells [81]int
	cells[0] = 5
	cells[1] = 5
	_, err := g.Solve(impl.Puzzle{Cells: cells})
	if !errors.Is(err, impl.ErrInvalidPuzzle) {
		t.Fatalf("Solve conflicting puzzle error = %v, want ErrInvalidPuzzle", err)
	}
}

func TestSolveAndCountRejectUnsolvablePuzzle(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	var cells [81]int
	for c := 0; c < 8; c++ {
		cells[c] = c + 1
	}
	cells[17] = 9
	p := impl.Puzzle{Cells: cells}
	issues, err := g.Validate(p)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("conflict-free but unsolvable puzzle reported issues: %+v", issues)
	}
	n, err := g.CountSolutions(p, 2)
	if err != nil {
		t.Fatalf("CountSolutions failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("solutions = %d, want 0", n)
	}
	if _, err := g.Solve(p); !errors.Is(err, impl.ErrNoSolution) {
		t.Fatalf("Solve unsolvable puzzle error = %v, want ErrNoSolution", err)
	}
}

func TestCountSolutionsHonorsLimit(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	n, err := g.CountSolutions(impl.Puzzle{}, 3)
	if err != nil {
		t.Fatalf("CountSolutions empty puzzle failed: %v", err)
	}
	if n != 3 {
		t.Fatalf("CountSolutions(empty, 3) = %d, want 3", n)
	}
	if _, err := g.CountSolutions(impl.Puzzle{}, 0); !errors.Is(err, impl.ErrBadLimit) {
		t.Fatalf("zero limit error = %v, want ErrBadLimit", err)
	}
}

func TestValidateReportsRowColumnAndBoxConflicts(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	var cells [81]int
	cells[0] = 5
	cells[4] = 5
	cells[1*9+3] = 6
	cells[6*9+3] = 6
	cells[6] = 7
	cells[1*9+7] = 7
	issues, err := g.Validate(impl.Puzzle{Cells: cells})
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	want := []impl.Issue{
		{Row: 0, Col: 4, Kind: impl.IssueRow, Value: 5},
		{Row: 1, Col: 7, Kind: impl.IssueBox, Value: 7},
		{Row: 6, Col: 3, Kind: impl.IssueCol, Value: 6},
	}
	if !reflect.DeepEqual(issues, want) {
		t.Fatalf("issues = %+v, want %+v", issues, want)
	}
}

func TestValidateReportsOutOfRangeValues(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	var cells [81]int
	cells[0] = 10
	cells[1] = -1
	issues, err := g.Validate(impl.Puzzle{Cells: cells})
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	want := []impl.Issue{
		{Row: 0, Col: 0, Kind: impl.IssueRange, Value: 10},
		{Row: 0, Col: 1, Kind: impl.IssueRange, Value: -1},
	}
	if !reflect.DeepEqual(issues, want) {
		t.Fatalf("issues = %+v, want %+v", issues, want)
	}
}

func TestHintTargetsFirstEmptyCell(t *testing.T) {
	g := generatorFixture(t)
	p, err := g.Generate(11, impl.LevelEasy)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	solution, err := g.Solve(p)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	index := firstEmpty(p)
	if index < 0 {
		t.Fatal("generated puzzle has no empty cell")
	}
	hint, err := g.Hint(p)
	if err != nil {
		t.Fatalf("Hint failed: %v", err)
	}
	if hint.Row != index/9 || hint.Col != index%9 || hint.Value != solution[index] {
		t.Fatalf("hint = %+v, want row %d col %d value %d", hint, index/9, index%9, solution[index])
	}
}

func TestCloneIsIndependent(t *testing.T) {
	g := generatorFixture(t)
	p, err := g.Generate(21, impl.LevelMedium)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	clone, err := g.Clone(p)
	if err != nil {
		t.Fatalf("Clone failed: %v", err)
	}
	if !reflect.DeepEqual(clone, p) {
		t.Fatalf("clone = %+v, want %+v", clone, p)
	}
	original := p.Cells[0]
	mutated := 1
	if original == 1 {
		mutated = 2
	}
	clone.Cells[0] = mutated
	if p.Cells[0] != original {
		t.Fatal("mutating the clone changed the original puzzle")
	}
}

func TestSnapshotRestoreKeepsSymmetryMode(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	if err := g.SetSymmetry(impl.SymmetryMirror); err != nil {
		t.Fatalf("SetSymmetry failed: %v", err)
	}
	first, err := g.Generate(33, impl.LevelHard)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPuzzleGridGenerator()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	second, err := restored.Generate(33, impl.LevelHard)
	if err != nil {
		t.Fatalf("Generate after Restore failed: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("restored generator produced different puzzle")
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	g := impl.NewPuzzleGridGenerator()
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore corrupt payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestSolveRespectsEveryGiven(t *testing.T) {
	g := generatorFixture(t)
	p, err := g.Generate(55, impl.LevelMedium)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	solution, err := g.Solve(p)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	for i, v := range p.Cells {
		if v != 0 && solution[i] != v {
			t.Fatalf("given at index %d = %d, solution has %d", i, v, solution[i])
		}
	}
	issues, err := g.Validate(impl.Puzzle{Cells: [81]int(solution)})
	if err != nil {
		t.Fatalf("Validate solved grid failed: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("solved grid issues = %+v, want none", issues)
	}
}
