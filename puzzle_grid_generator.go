package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

var (
	ErrInvalidLevel  = errors.New("unknown difficulty level")
	ErrInvalidPuzzle = errors.New("puzzle violates sudoku constraints")
	ErrNoSolution    = errors.New("puzzle has no solution")
	ErrBadLimit      = errors.New("solution limit must be positive")
	ErrBadSymmetry   = errors.New("unsupported symmetry mode")
	ErrSearchLimit   = errors.New("search node budget exhausted")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")

	errNoEmptyCell       = errors.New("puzzle has no empty cell")
	errMultipleSolutions = errors.New("puzzle does not have a unique solution")
	errTargetUnreachable = errors.New("unable to reach target given count")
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

	snapshotMagic   = "PGGSNAP1"
	snapshotVersion = uint16(1)
)

var snapshotCRC = crc32.MakeTable(crc32.Castagnoli)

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
	mu sync.Mutex

	symmetry     string
	last         Puzzle
	hasLast      bool
	terminalSeed uint64
	terminal     Grid
	hasTerminal  bool
}

func NewPuzzleGridGenerator() *PuzzleGridGenerator {
	return &PuzzleGridGenerator{symmetry: SymmetryRot180}
}

func (g *PuzzleGridGenerator) Generate(seed uint64, level Level) (Puzzle, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validLevel(level) {
		return Puzzle{}, ErrInvalidLevel
	}
	mode := g.effectiveSymmetry()
	if !validSymmetry(mode) {
		return Puzzle{}, ErrBadSymmetry
	}

	solution := g.terminalForSeed(seed)
	cells, err := digPuzzle(solution, seed, level, mode)
	if err != nil {
		return Puzzle{}, err
	}
	p := Puzzle{Cells: cells, Level: level, Seed: seed, Symmetry: mode}
	g.last = p
	g.hasLast = true
	return p, nil
}

func (g *PuzzleGridGenerator) Solve(p Puzzle) (Grid, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !puzzleIsValid(p) {
		return Grid{}, ErrInvalidPuzzle
	}
	var solution Grid
	count := 0
	nodes := 0
	err := searchPuzzle(p.Cells, 1, &solution, &count, &nodes)
	if err != nil {
		return Grid{}, err
	}
	if count == 0 {
		return Grid{}, ErrNoSolution
	}
	return solution, nil
}

func (g *PuzzleGridGenerator) CountSolutions(p Puzzle, limit int) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if limit <= 0 {
		return 0, ErrBadLimit
	}
	if !puzzleIsValid(p) {
		return 0, ErrInvalidPuzzle
	}
	count := 0
	nodes := 0
	if err := searchPuzzle(p.Cells, limit, nil, &count, &nodes); err != nil {
		return count, err
	}
	return count, nil
}

func (g *PuzzleGridGenerator) Rate(p Puzzle) (Level, error) {
	if !puzzleIsValid(p) {
		return 0, ErrInvalidPuzzle
	}
	givens := 0
	for _, value := range p.Cells {
		if value != 0 {
			givens++
		}
	}
	switch {
	case givens >= 40:
		return LevelEasy, nil
	case givens >= 32:
		return LevelMedium, nil
	case givens >= 26:
		return LevelHard, nil
	default:
		return LevelExpert, nil
	}
}

func (g *PuzzleGridGenerator) Validate(p Puzzle) ([]Issue, error) {
	issues := validateCells(p.Cells)
	if len(issues) == 0 {
		return nil, nil
	}
	return issues, nil
}

func (g *PuzzleGridGenerator) Hint(p Puzzle) (Hint, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !puzzleIsValid(p) {
		return Hint{}, ErrInvalidPuzzle
	}
	index := -1
	for i, value := range p.Cells {
		if value == 0 {
			index = i
			break
		}
	}
	if index < 0 {
		return Hint{}, errNoEmptyCell
	}

	var solution Grid
	count := 0
	nodes := 0
	if err := searchPuzzle(p.Cells, 2, &solution, &count, &nodes); err != nil {
		return Hint{}, err
	}
	if count == 0 {
		return Hint{}, ErrNoSolution
	}
	if count != 1 {
		return Hint{}, errMultipleSolutions
	}
	return Hint{Row: index / 9, Col: index % 9, Value: solution[index]}, nil
}

func (g *PuzzleGridGenerator) SetSymmetry(mode string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validSymmetry(mode) {
		return ErrBadSymmetry
	}
	g.symmetry = mode
	return nil
}

func (g *PuzzleGridGenerator) Clone(p Puzzle) (Puzzle, error) {
	return p, nil
}

func (g *PuzzleGridGenerator) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := make([]byte, 0, 128)
	payload = append(payload, snapshotMagic...)
	payload = binary.LittleEndian.AppendUint16(payload, snapshotVersion)
	payload = append(payload, symmetryCode(g.symmetry))
	if g.hasLast {
		payload = append(payload, 1)
		payload = appendPuzzle(payload, g.last)
	} else {
		payload = append(payload, 0)
	}

	out := make([]byte, 0, len(payload)+4)
	out = append(out, payload...)
	out = binary.LittleEndian.AppendUint32(out, crc32.Checksum(payload, snapshotCRC))
	return out, nil
}

func (g *PuzzleGridGenerator) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(data) < len(snapshotMagic)+2+1+1+4 {
		return ErrBadSnapshot
	}
	payload := data[:len(data)-4]
	wantCRC := binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.Checksum(payload, snapshotCRC) != wantCRC {
		return ErrBadSnapshot
	}

	pos := 0
	if string(payload[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	pos += len(snapshotMagic)
	if len(payload)-pos < 3 {
		return ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(payload[pos:pos+2]) != snapshotVersion {
		return ErrBadSnapshot
	}
	pos += 2
	mode, ok := symmetryFromCode(payload[pos])
	if !ok {
		return ErrBadSnapshot
	}
	pos++
	if pos >= len(payload) {
		return ErrBadSnapshot
	}
	hasLast := payload[pos] != 0
	pos++
	var last Puzzle
	if payload[pos-1] > 1 {
		return ErrBadSnapshot
	}
	if hasLast {
		var err error
		last, pos, err = readPuzzle(payload, pos)
		if err != nil {
			return ErrBadSnapshot
		}
	}
	if pos != len(payload) {
		return ErrBadSnapshot
	}
	if hasLast && (!validLevel(last.Level) || !validSymmetry(last.Symmetry)) {
		return ErrBadSnapshot
	}

	g.symmetry = mode
	g.last = last
	g.hasLast = hasLast
	g.hasTerminal = false
	g.terminal = Grid{}
	g.terminalSeed = 0
	return nil
}

func (g *PuzzleGridGenerator) effectiveSymmetry() string {
	if g.symmetry == "" {
		return SymmetryRot180
	}
	return g.symmetry
}

func (g *PuzzleGridGenerator) terminalForSeed(seed uint64) Grid {
	if g.hasTerminal && g.terminalSeed == seed {
		return g.terminal
	}
	solution := selectTerminal(seed)
	g.terminal = solution
	g.terminalSeed = seed
	g.hasTerminal = true
	return solution
}

func validLevel(level Level) bool {
	return level >= LevelEasy && level <= LevelExpert
}

func validSymmetry(mode string) bool {
	return mode == SymmetryNone || mode == SymmetryRot180 || mode == SymmetryMirror
}

func symmetryCode(mode string) byte {
	switch mode {
	case SymmetryNone:
		return 0
	case SymmetryMirror:
		return 2
	default:
		return 1
	}
}

func symmetryFromCode(code byte) (string, bool) {
	switch code {
	case 0:
		return SymmetryNone, true
	case 1:
		return SymmetryRot180, true
	case 2:
		return SymmetryMirror, true
	default:
		return "", false
	}
}

func appendPuzzle(dst []byte, p Puzzle) []byte {
	for _, value := range p.Cells {
		dst = binary.LittleEndian.AppendUint16(dst, uint16(value))
	}
	dst = binary.LittleEndian.AppendUint64(dst, uint64(p.Level))
	dst = binary.LittleEndian.AppendUint64(dst, p.Seed)
	dst = append(dst, symmetryCode(p.Symmetry))
	return dst
}

func readPuzzle(data []byte, pos int) (Puzzle, int, error) {
	if len(data)-pos < 81*2+8+8+1 {
		return Puzzle{}, pos, ErrBadSnapshot
	}
	var p Puzzle
	for i := 0; i < 81; i++ {
		p.Cells[i] = int(int16(binary.LittleEndian.Uint16(data[pos:])))
		pos += 2
	}
	p.Level = Level(binary.LittleEndian.Uint64(data[pos:]))
	pos += 8
	p.Seed = binary.LittleEndian.Uint64(data[pos:])
	pos += 8
	mode, ok := symmetryFromCode(data[pos])
	if !ok {
		return Puzzle{}, pos, ErrBadSnapshot
	}
	p.Symmetry = mode
	pos++
	return p, pos, nil
}

func puzzleIsValid(p Puzzle) bool {
	return len(validateCells(p.Cells)) == 0
}

func validateCells(cells [81]int) []Issue {
	var issues []Issue

	for row := 0; row < 9; row++ {
		var seen [10]bool
		for col := 0; col < 9; col++ {
			value := cells[row*9+col]
			if value == 0 {
				continue
			}
			if value < 1 || value > 9 {
				issues = append(issues, Issue{Row: row, Col: col, Kind: IssueRange, Value: value})
				continue
			}
			if seen[value] {
				issues = append(issues, Issue{Row: row, Col: col, Kind: IssueRow, Value: value})
			} else {
				seen[value] = true
			}
		}
	}

	for col := 0; col < 9; col++ {
		var seen [10]bool
		for row := 0; row < 9; row++ {
			value := cells[row*9+col]
			if value < 1 || value > 9 {
				continue
			}
			if seen[value] {
				issues = append(issues, Issue{Row: row, Col: col, Kind: IssueCol, Value: value})
			} else {
				seen[value] = true
			}
		}
	}

	for box := 0; box < 9; box++ {
		var seen [10]bool
		startRow := (box / 3) * 3
		startCol := (box % 3) * 3
		for row := startRow; row < startRow+3; row++ {
			for col := startCol; col < startCol+3; col++ {
				value := cells[row*9+col]
				if value < 1 || value > 9 {
					continue
				}
				if seen[value] {
					issues = append(issues, Issue{Row: row, Col: col, Kind: IssueBox, Value: value})
				} else {
					seen[value] = true
				}
			}
		}
	}

	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].Row != issues[j].Row {
			return issues[i].Row < issues[j].Row
		}
		if issues[i].Col != issues[j].Col {
			return issues[i].Col < issues[j].Col
		}
		return issueKindOrder(issues[i].Kind) < issueKindOrder(issues[j].Kind)
	})
	return issues
}

func issueKindOrder(kind string) int {
	switch kind {
	case IssueRange:
		return 0
	case IssueRow:
		return 1
	case IssueCol:
		return 2
	case IssueBox:
		return 3
	default:
		return 4
	}
}

type sudokuState struct {
	cells   [81]uint8
	rows    [9]uint16
	cols    [9]uint16
	boxes   [9]uint16
	empties int
}

func newSudokuState(cells [81]int) (sudokuState, bool) {
	var state sudokuState
	for i, value := range cells {
		if value < 0 || value > 9 {
			return sudokuState{}, false
		}
		if value == 0 {
			state.empties++
			continue
		}
		row, col := i/9, i%9
		box := (row/3)*3 + col/3
		bit := uint16(1) << uint(value-1)
		if state.rows[row]&bit != 0 || state.cols[col]&bit != 0 || state.boxes[box]&bit != 0 {
			return sudokuState{}, false
		}
		state.cells[i] = uint8(value)
		state.rows[row] |= bit
		state.cols[col] |= bit
		state.boxes[box] |= bit
	}
	return state, true
}

func (s *sudokuState) place(index, value int) {
	bit := uint16(1) << uint(value-1)
	row, col := index/9, index%9
	box := (row/3)*3 + col/3
	s.cells[index] = uint8(value)
	s.rows[row] |= bit
	s.cols[col] |= bit
	s.boxes[box] |= bit
	s.empties--
}

func (s *sudokuState) remove(index, value int) {
	bit := uint16(1) << uint(value-1)
	row, col := index/9, index%9
	box := (row/3)*3 + col/3
	s.cells[index] = 0
	s.rows[row] &^= bit
	s.cols[col] &^= bit
	s.boxes[box] &^= bit
	s.empties++
}

func searchPuzzle(cells [81]int, limit int, capture *Grid, count *int, nodes *int) error {
	state, ok := newSudokuState(cells)
	if !ok {
		return ErrInvalidPuzzle
	}
	return searchState(&state, limit, capture, count, nodes, nil)
}

func searchState(s *sudokuState, limit int, capture *Grid, count *int, nodes *int, order []int) error {
	*nodes++
	if *nodes > MaxSearchNodes {
		return ErrSearchLimit
	}
	if s.empties == 0 {
		*count++
		if capture != nil && *count == 1 {
			for i, value := range s.cells {
				capture[i] = int(value)
			}
		}
		if *count >= limit {
			return nil
		}
		return nil
	}

	index, candidates := bestCell(s)
	if candidates == 0 {
		return nil
	}
	for _, value := range candidateValues(candidates, order) {
		s.place(index, value)
		err := searchState(s, limit, capture, count, nodes, nil)
		s.remove(index, value)
		if err != nil {
			return err
		}
		if *count >= limit {
			return nil
		}
	}
	return nil
}

func bestCell(s *sudokuState) (int, uint16) {
	bestIndex := -1
	bestMask := uint16(0)
	bestCount := 10
	for i, value := range s.cells {
		if value != 0 {
			continue
		}
		row, col := i/9, i%9
		box := (row/3)*3 + col/3
		mask := ^(s.rows[row] | s.cols[col] | s.boxes[box]) & 0x1ff
		n := bitsCount(mask)
		if n < bestCount || (n == bestCount && i < bestIndex) {
			bestIndex = i
			bestMask = mask
			bestCount = n
			if n == 1 {
				break
			}
		}
	}
	return bestIndex, bestMask
}

func candidateValues(mask uint16, order []int) []int {
	if order == nil {
		values := make([]int, 0, 9)
		for value := 1; value <= 9; value++ {
			if mask&(uint16(1)<<uint(value-1)) != 0 {
				values = append(values, value)
			}
		}
		return values
	}
	values := make([]int, 0, 9)
	for _, value := range order {
		if mask&(uint16(1)<<uint(value-1)) != 0 {
			values = append(values, value)
		}
	}
	return values
}

func bitsCount(mask uint16) int {
	count := 0
	for mask != 0 {
		mask &= mask - 1
		count++
	}
	return count
}

type deterministicRNG struct {
	state uint64
}

func newRNG(seed uint64) *deterministicRNG {
	return &deterministicRNG{state: seed}
}

func (r *deterministicRNG) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *deterministicRNG) intn(n int) int {
	return int(r.next() % uint64(n))
}

func (r *deterministicRNG) shuffle(values []int) {
	for i := len(values) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		values[i], values[j] = values[j], values[i]
	}
}

func selectTerminal(seed uint64) Grid {
	for candidate := uint64(0); candidate < 64; candidate++ {
		solution := generateSolutionCandidate(seed, candidate)
		usable := true
		for _, mode := range []string{SymmetryNone, SymmetryRot180, SymmetryMirror} {
			if _, err := digPuzzle(solution, seed, LevelExpert, mode); err != nil {
				usable = false
				break
			}
		}
		if usable {
			return solution
		}
	}
	return generateSolutionCandidate(seed, 0)
}

func generateSolution(seed uint64) Grid {
	return generateSolutionCandidate(seed, 0)
}

func generateSolutionCandidate(seed, candidate uint64) Grid {
	rng := newRNG(seed ^ 0x243f6a8885a308d3 ^ (candidate * 0x9e3779b97f4a7c15))
	digits := []int{1, 2, 3, 4, 5, 6, 7, 8, 9}
	rng.shuffle(digits)

	state := sudokuState{empties: 81}
	var result Grid
	count := 0
	nodes := 0
	fillFullGrid(&state, rng, digits, 0, &result, &count, &nodes)
	return result
}

func fillFullGrid(s *sudokuState, rng *deterministicRNG, digits []int, _ int, result *Grid, count, nodes *int) bool {
	*nodes++
	if *nodes > MaxSearchNodes {
		return false
	}
	if s.empties == 0 {
		for i, value := range s.cells {
			result[i] = int(value)
		}
		*count++
		return true
	}

	index, candidates := bestCell(s)
	if candidates == 0 {
		return false
	}
	order := append([]int(nil), digits...)
	if bitsCount(candidates) > 1 {
		order = randomCandidateOrder(candidates, rng, digits)
	}
	for _, value := range order {
		if candidates&(uint16(1)<<uint(value-1)) == 0 {
			continue
		}
		s.place(index, value)
		if fillFullGrid(s, rng, digits, 0, result, count, nodes) {
			return true
		}
		s.remove(index, value)
	}
	return false
}

func randomCandidateOrder(mask uint16, rng *deterministicRNG, digits []int) []int {
	order := make([]int, 0, 9)
	for _, value := range digits {
		if mask&(uint16(1)<<uint(value-1)) != 0 {
			order = append(order, value)
		}
	}
	rng.shuffle(order)
	return order
}

type removalUnit struct {
	indices []int
}

func digPuzzle(solution Grid, seed uint64, level Level, symmetry string) ([81]int, error) {
	const maxOrders = 64
	for attempt := uint64(0); attempt < maxOrders; attempt++ {
		cells, ok := digPuzzleOnce(solution, seed, level, symmetry, attempt)
		if ok {
			return cells, nil
		}
	}
	return [81]int(solution), errTargetUnreachable
}

func digPuzzleOnce(solution Grid, seed uint64, level Level, symmetry string, attempt uint64) ([81]int, bool) {
	target := targetGivens(level)
	cells := [81]int(solution)
	state, ok := newSudokuState(cells)
	if !ok {
		return cells, false
	}

	rng := newRNG(seed ^ levelSeed(level) ^ symmetrySeed(symmetry) ^ (attempt * 0x9e3779b97f4a7c15))
	units := removalUnits(symmetry)
	units = prepareRemovalUnits(units, symmetry, rng)
	remaining := 81

	for _, unit := range units {
		if remaining == target {
			break
		}
		if remaining-len(unit.indices) < target {
			continue
		}
		for _, index := range unit.indices {
			state.remove(index, int(state.cells[index]))
		}

		count := 0
		nodes := 0
		err := searchState(&state, 2, nil, &count, &nodes, nil)
		if err == nil && count <= 1 {
			remaining -= len(unit.indices)
			continue
		}

		for _, index := range unit.indices {
			state.place(index, int(solution[index]))
		}
	}

	if remaining != target {
		return cells, false
	}
	for i, value := range state.cells {
		cells[i] = int(value)
	}
	return cells, true
}

func targetGivens(level Level) int {
	switch level {
	case LevelEasy:
		return 44
	case LevelMedium:
		return 34
	case LevelHard:
		return 28
	case LevelExpert:
		return 24
	default:
		return 0
	}
}

func levelSeed(level Level) uint64 {
	switch level {
	case LevelEasy:
		return 0x9e3779b185ebca87
	case LevelMedium:
		return 0xc2b2ae3d27d4eb4f
	case LevelHard:
		return 0x165667b19e3779f9
	case LevelExpert:
		return 0x85ebca77c2b2ae63
	default:
		return 0
	}
}

func symmetrySeed(mode string) uint64 {
	switch mode {
	case SymmetryNone:
		return 0x27d4eb2f165667c5
	case SymmetryMirror:
		return 0xd6e8feb86659fd93
	default:
		return 0x94d049bb133111eb
	}
}

func removalUnits(mode string) []removalUnit {
	units := make([]removalUnit, 0, 81)
	switch mode {
	case SymmetryRot180:
		units = append(units, removalUnit{indices: []int{40}})
		for i := 0; i < 40; i++ {
			units = append(units, removalUnit{indices: []int{i, 80 - i}})
		}
	case SymmetryMirror:
		for row := 0; row < 9; row++ {
			for col := 0; col < 4; col++ {
				units = append(units, removalUnit{indices: []int{row*9 + col, row*9 + 8 - col}})
			}
			units = append(units, removalUnit{indices: []int{row*9 + 4}})
		}
	case SymmetryNone:
		for i := 0; i < 81; i++ {
			units = append(units, removalUnit{indices: []int{i}})
		}
	}
	return units
}

func prepareRemovalUnits(units []removalUnit, symmetry string, rng *deterministicRNG) []removalUnit {
	switch symmetry {
	case SymmetryRot180:
		if len(units) <= 1 {
			return units
		}
		rng.shuffleUnits(units[1:])
	case SymmetryMirror:
		rng.shuffleUnits(units)
	case SymmetryNone:
		rng.shuffleUnits(units)
	}
	return units
}

func (r *deterministicRNG) shuffleUnits(units []removalUnit) {
	for i := len(units) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		units[i], units[j] = units[j], units[i]
	}
}
