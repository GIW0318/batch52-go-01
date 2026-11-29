package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidLevel  = errors.New("unknown difficulty level")
	ErrInvalidPuzzle = errors.New("puzzle violates sudoku constraints")
	ErrNoSolution    = errors.New("puzzle has no solution")
	ErrBadLimit      = errors.New("solution limit must be positive")
	ErrBadSymmetry   = errors.New("unsupported symmetry mode")
	ErrSearchLimit   = errors.New("search node budget exhausted")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

const (
	LevelEasy   Level = 1
	LevelMedium Level = 2
	LevelHard   Level = 3
	LevelExpert Level = 4

	SymmetryNone   = "none"
	SymmetryRot180 = "rot180"
	SymmetryMirror = "mirror"

	IssueRow   = "row"
	IssueCol   = "col"
	IssueBox   = "box"
	IssueRange = "range"

	MaxSearchNodes = 200000
)

// Level is the requested puzzle difficulty.
type Level int

// Puzzle is an eighty-one cell grid with zero marking an empty cell.
type Puzzle struct {
	Cells    [81]int
	Level    Level
	Seed     uint64
	Symmetry string
}

// Grid is a completely filled sudoku board.
type Grid [81]int

// Issue is one validation finding.
type Issue struct {
	Row   int
	Col   int
	Kind  string
	Value int
}

// Hint is one next-step cell suggestion.
type Hint struct {
	Row   int
	Col   int
	Value int
}

// PuzzleGridGenerator builds and inspects sudoku puzzles.
type PuzzleGridGenerator struct {
}

func NewPuzzleGridGenerator() *PuzzleGridGenerator {
	return &PuzzleGridGenerator{}
}

func (g *PuzzleGridGenerator) Generate(seed uint64, level Level) (Puzzle, error) {
	return Puzzle{}, errNotImplemented
}

func (g *PuzzleGridGenerator) Solve(p Puzzle) (Grid, error) {
	return Grid{}, errNotImplemented
}

func (g *PuzzleGridGenerator) CountSolutions(p Puzzle, limit int) (int, error) {
	return 0, errNotImplemented
}

func (g *PuzzleGridGenerator) Rate(p Puzzle) (Level, error) {
	return 0, errNotImplemented
}

func (g *PuzzleGridGenerator) Validate(p Puzzle) ([]Issue, error) {
	return nil, errNotImplemented
}

func (g *PuzzleGridGenerator) Hint(p Puzzle) (Hint, error) {
	return Hint{}, errNotImplemented
}

func (g *PuzzleGridGenerator) SetSymmetry(mode string) error {
	return errNotImplemented
}

func (g *PuzzleGridGenerator) Clone(p Puzzle) (Puzzle, error) {
	return Puzzle{}, errNotImplemented
}

func (g *PuzzleGridGenerator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *PuzzleGridGenerator) Restore(data []byte) error {
	return errNotImplemented
}
