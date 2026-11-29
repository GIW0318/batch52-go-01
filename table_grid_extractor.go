package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

var (
	ErrPageRequired = errors.New("page id is required")
	ErrPageExists   = errors.New("page already registered")
	ErrPageNotFound = errors.New("page not found")
	ErrBoxRequired  = errors.New("box id is required")
	ErrBoxDuplicate = errors.New("box id already used on page")
	ErrPageFull     = errors.New("page box capacity reached")
	ErrEmptyPage    = errors.New("page has no boxes")
	ErrNotBuilt     = errors.New("page grid has not been built")
	ErrBadSnapshot  = errors.New("malformed snapshot payload")
)

const (
	snapshotMagic           = "table-grid-extractor"
	snapshotVersion         = 1
	skewConfidencePenalty   = 0.1
	snapshotChecksumVersion = "sha256:"
)

// Box is one recognised text box on a page.
type Box struct {
	ID         string
	Text       string
	X          float64
	Y          float64
	W          float64
	H          float64
	Confidence float64
}

// Cell is one grid cell after reconstruction.
type Cell struct {
	Row        int
	Col        int
	Text       string
	Confidence float64
	Notes      []string
}

// Span records one merged cell produced by a wide or tall box.
type Span struct {
	BoxID   string
	Row     int
	Col     int
	RowSpan int
	ColSpan int
}

// GridConfig bounds the reconstruction.
type GridConfig struct {
	MaxBoxes        int
	MaxColumns      int
	ColumnGap       float64
	RowTolerance    float64
	SkewTolerance   float64
	OverflowPenalty float64
}

// TableGrid is the reconstructed table of one page.
type TableGrid struct {
	Page       string
	Rows       int
	Cols       int
	Cells      [][]Cell
	Spans      []Span
	Skewed     bool
	Overflow   bool
	Confidence float64
}

// TableGridExtractor rebuilds table grids from recognised text boxes.
type TableGridExtractor struct {
	cfg   GridConfig
	pages map[string]*pageState
}

type pageState struct {
	boxes      []Box
	boxIDs     map[string]struct{}
	grid       *TableGrid
	columns    [][2]float64
	rowCenters []float64
}

type columnCluster struct {
	start   float64
	end     float64
	members []int
}

func NewTableGridExtractor(cfg GridConfig) *TableGridExtractor {
	return &TableGridExtractor{
		cfg:   cfg,
		pages: make(map[string]*pageState),
	}
}

func (e *TableGridExtractor) AddPage(page string) error {
	if strings.TrimSpace(page) == "" {
		return ErrPageRequired
	}
	if e.pages == nil {
		e.pages = make(map[string]*pageState)
	}
	if _, ok := e.pages[page]; ok {
		return ErrPageExists
	}
	e.pages[page] = &pageState{boxIDs: make(map[string]struct{})}
	return nil
}

func (e *TableGridExtractor) AddBox(page string, box Box) error {
	if strings.TrimSpace(page) == "" {
		return ErrPageRequired
	}
	state, ok := e.pages[page]
	if !ok {
		return ErrPageNotFound
	}
	if strings.TrimSpace(box.ID) == "" {
		return ErrBoxRequired
	}
	if _, exists := state.boxIDs[box.ID]; exists {
		return ErrBoxDuplicate
	}
	if len(state.boxes) >= boxCapacity(e.cfg.MaxBoxes) {
		return ErrPageFull
	}

	state.boxes = append(state.boxes, box)
	state.boxIDs[box.ID] = struct{}{}
	state.grid = nil
	state.columns = nil
	state.rowCenters = nil
	return nil
}

func (e *TableGridExtractor) Build(page string) (*TableGrid, error) {
	if strings.TrimSpace(page) == "" {
		return nil, ErrPageRequired
	}
	state, ok := e.pages[page]
	if !ok {
		return nil, ErrPageNotFound
	}
	if len(state.boxes) == 0 {
		return nil, ErrEmptyPage
	}

	columns, overflow := buildColumns(state.boxes, e.cfg)
	rowCenters, rowOfBox := buildRows(state.boxes, e.cfg.RowTolerance)
	skewed := pageIsSkewed(state.boxes, rowOfBox, len(rowCenters), e.cfg.SkewTolerance)

	grid := &TableGrid{
		Page:     page,
		Rows:     len(rowCenters),
		Cols:     len(columns),
		Skewed:   skewed,
		Overflow: overflow,
	}
	grid.Cells = make([][]Cell, grid.Rows)
	for r := range grid.Cells {
		grid.Cells[r] = make([]Cell, grid.Cols)
		for c := range grid.Cells[r] {
			grid.Cells[r][c].Row = r
			grid.Cells[r][c].Col = c
		}
	}

	type placement struct {
		boxIndex int
		row      int
		col      int
		rowSpan  int
		colSpan  int
	}
	placements := make([]placement, 0, len(state.boxes))
	for i, box := range state.boxes {
		colStart, colEnd := columnRange(box, columns)
		rowStart, rowEnd := rowRange(box, rowCenters, rowOfBox[i])
		placements = append(placements, placement{
			boxIndex: i,
			row:      rowStart,
			col:      colStart,
			rowSpan:  rowEnd - rowStart + 1,
			colSpan:  colEnd - colStart + 1,
		})
		if rowEnd > rowStart || colEnd > colStart {
			grid.Spans = append(grid.Spans, Span{
				BoxID:   box.ID,
				Row:     rowStart,
				Col:     colStart,
				RowSpan: rowEnd - rowStart + 1,
				ColSpan: colEnd - colStart + 1,
			})
		}
	}

	sort.Slice(grid.Spans, func(i, j int) bool {
		a, b := grid.Spans[i], grid.Spans[j]
		if a.Row != b.Row {
			return a.Row < b.Row
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		if a.RowSpan != b.RowSpan {
			return a.RowSpan < b.RowSpan
		}
		if a.ColSpan != b.ColSpan {
			return a.ColSpan < b.ColSpan
		}
		return a.BoxID < b.BoxID
	})

	byCell := make(map[[2]int][]placement)
	for _, item := range placements {
		key := [2]int{item.row, item.col}
		byCell[key] = append(byCell[key], item)
	}

	for key, items := range byCell {
		sort.Slice(items, func(i, j int) bool {
			a := state.boxes[items[i].boxIndex]
			b := state.boxes[items[j].boxIndex]
			areaA := boxArea(a)
			areaB := boxArea(b)
			if areaA != areaB {
				return areaA > areaB
			}
			if cmp := compareReadingOrder(a, b); cmp != 0 {
				return cmp < 0
			}
			return a.ID < b.ID
		})

		body := state.boxes[items[0].boxIndex]
		cell := &grid.Cells[key[0]][key[1]]
		cell.Text = body.Text
		cell.Confidence = body.Confidence

		notes := make([]Box, 0, len(items)-1)
		for _, item := range items[1:] {
			notes = append(notes, state.boxes[item.boxIndex])
		}
		sort.Slice(notes, func(i, j int) bool {
			if cmp := compareReadingOrder(notes[i], notes[j]); cmp != 0 {
				return cmp < 0
			}
			return notes[i].ID < notes[j].ID
		})
		for _, note := range notes {
			cell.Notes = append(cell.Notes, note.Text)
		}
	}

	grid.Confidence = averageConfidence(grid)
	if overflow {
		grid.Confidence -= e.cfg.OverflowPenalty
	}
	if skewed {
		grid.Confidence -= skewConfidencePenalty
	}
	if grid.Confidence < 0 {
		grid.Confidence = 0
	}
	if grid.Confidence > 1 {
		grid.Confidence = 1
	}

	state.grid = grid
	state.columns = append([][2]float64(nil), columns...)
	state.rowCenters = append([]float64(nil), rowCenters...)
	return cloneGrid(grid), nil
}

func (e *TableGridExtractor) Grid(page string) (TableGrid, bool) {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return TableGrid{}, false
	}
	return *cloneGrid(state.grid), true
}

func (e *TableGridExtractor) Rows(page string) int {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return 0
	}
	return state.grid.Rows
}

func (e *TableGridExtractor) Cols(page string) int {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return 0
	}
	return state.grid.Cols
}

func (e *TableGridExtractor) CellAt(page string, row, col int) (Cell, bool) {
	state, ok := e.pages[page]
	if !ok || state.grid == nil || row < 0 || col < 0 || row >= state.grid.Rows || col >= state.grid.Cols {
		return Cell{}, false
	}
	return cloneCell(state.grid.Cells[row][col]), true
}

func (e *TableGridExtractor) Spans(page string) []Span {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return nil
	}
	return append([]Span(nil), state.grid.Spans...)
}

func (e *TableGridExtractor) Confidence(page string) float64 {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return 0
	}
	return state.grid.Confidence
}

func (e *TableGridExtractor) Columns(page string) [][2]float64 {
	state, ok := e.pages[page]
	if !ok || state.grid == nil {
		return nil
	}
	return append([][2]float64(nil), state.columns...)
}

func (e *TableGridExtractor) Validate(page string) error {
	if strings.TrimSpace(page) == "" {
		return ErrPageRequired
	}
	state, ok := e.pages[page]
	if !ok {
		return ErrPageNotFound
	}
	if state.grid == nil {
		return ErrNotBuilt
	}
	if err := validateGrid(state.grid); err != nil {
		return err
	}
	if len(state.columns) != state.grid.Cols || len(state.rowCenters) != state.grid.Rows {
		return fmt.Errorf("grid metadata does not match shape")
	}
	return nil
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Config GridConfig     `json:"config"`
	Pages  []snapshotPage `json:"pages"`
}

type snapshotPage struct {
	Page       string       `json:"page"`
	Boxes      []Box        `json:"boxes"`
	Columns    [][2]float64 `json:"columns,omitempty"`
	RowCenters []float64    `json:"row_centers,omitempty"`
	Grid       *TableGrid   `json:"grid,omitempty"`
}

func (e *TableGridExtractor) Snapshot() ([]byte, error) {
	payload := snapshotState{Config: e.cfg}
	pageIDs := make([]string, 0, len(e.pages))
	for page := range e.pages {
		pageIDs = append(pageIDs, page)
	}
	sort.Strings(pageIDs)
	for _, page := range pageIDs {
		state := e.pages[page]
		item := snapshotPage{
			Page:       page,
			Boxes:      append([]Box(nil), state.boxes...),
			Columns:    append([][2]float64(nil), state.columns...),
			RowCenters: append([]float64(nil), state.rowCenters...),
		}
		if state.grid != nil {
			item.Grid = cloneGrid(state.grid)
		}
		payload.Pages = append(payload.Pages, item)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: snapshotChecksumVersion + hex.EncodeToString(sum[:]),
		Payload:  raw,
	}
	return json.Marshal(envelope)
}

func (e *TableGridExtractor) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	e.cfg = restored.cfg
	e.pages = restored.pages
	return nil
}

func decodeSnapshot(data []byte) (*TableGridExtractor, error) {
	var envelope snapshotEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, err
	}
	if err := ensureDecoderEOF(decoder); err != nil {
		return nil, err
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	expected := snapshotChecksumVersion + hex.EncodeToString(sum[:])
	if envelope.Checksum != expected {
		return nil, ErrBadSnapshot
	}

	var payload snapshotState
	payloadDecoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	payloadDecoder.DisallowUnknownFields()
	if err := payloadDecoder.Decode(&payload); err != nil {
		return nil, err
	}
	if err := ensureDecoderEOF(payloadDecoder); err != nil {
		return nil, err
	}

	restored := NewTableGridExtractor(payload.Config)
	seenPages := make(map[string]struct{}, len(payload.Pages))
	for _, item := range payload.Pages {
		if strings.TrimSpace(item.Page) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenPages[item.Page]; exists {
			return nil, ErrBadSnapshot
		}
		seenPages[item.Page] = struct{}{}
		if len(item.Boxes) > boxCapacity(payload.Config.MaxBoxes) {
			return nil, ErrBadSnapshot
		}

		state := &pageState{
			boxes:      append([]Box(nil), item.Boxes...),
			boxIDs:     make(map[string]struct{}, len(item.Boxes)),
			columns:    append([][2]float64(nil), item.Columns...),
			rowCenters: append([]float64(nil), item.RowCenters...),
		}
		for _, box := range state.boxes {
			if strings.TrimSpace(box.ID) == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := state.boxIDs[box.ID]; exists {
				return nil, ErrBadSnapshot
			}
			state.boxIDs[box.ID] = struct{}{}
		}

		if item.Grid != nil {
			if item.Grid.Page != item.Page {
				return nil, ErrBadSnapshot
			}
			state.grid = cloneGrid(item.Grid)
			if err := validateGrid(state.grid); err != nil {
				return nil, ErrBadSnapshot
			}
			if len(state.columns) != state.grid.Cols || len(state.rowCenters) != state.grid.Rows {
				return nil, ErrBadSnapshot
			}
		} else if len(state.columns) != 0 || len(state.rowCenters) != 0 {
			return nil, ErrBadSnapshot
		}
		restored.pages[item.Page] = state
	}
	return restored, nil
}

func ensureDecoderEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if err == nil {
		return ErrBadSnapshot
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func buildColumns(boxes []Box, cfg GridConfig) ([][2]float64, bool) {
	lefts := make([]float64, len(boxes))
	for i, box := range boxes {
		lefts[i] = box.X
	}
	sort.Float64s(lefts)

	clusters := make([]columnCluster, 0, len(lefts))
	var previousLeft float64
	for _, left := range lefts {
		if len(clusters) == 0 {
			clusters = append(clusters, columnCluster{start: left})
			previousLeft = left
			continue
		}
		if left == previousLeft || left-previousLeft < cfg.ColumnGap {
			previousLeft = left
			continue
		}
		clusters = append(clusters, columnCluster{start: left})
		previousLeft = left
	}

	for i, box := range boxes {
		clusterIndex := columnClusterIndex(clusters, box.X)
		clusters[clusterIndex].members = append(clusters[clusterIndex].members, i)
	}

	for i := range clusters {
		end := clusters[i].start
		for _, member := range clusters[i].members {
			box := boxes[member]
			right := box.X + math.Max(box.W, 0)
			if right > end {
				end = right
			}
		}
		clusters[i].end = end
	}

	maxColumns := cfg.MaxColumns
	if maxColumns < 1 {
		maxColumns = 1
	}
	overflow := len(clusters) > maxColumns
	if overflow {
		for i := maxColumns; i < len(clusters); i++ {
			if clusters[i].end > clusters[maxColumns-1].end {
				clusters[maxColumns-1].end = clusters[i].end
			}
		}
		clusters = clusters[:maxColumns]
	}

	columns := make([][2]float64, len(clusters))
	for i, cluster := range clusters {
		end := cluster.end
		if end < cluster.start {
			end = cluster.start
		}
		columns[i] = [2]float64{cluster.start, end}
	}
	return columns, overflow
}

func columnClusterIndex(clusters []columnCluster, left float64) int {
	index := sort.Search(len(clusters), func(i int) bool {
		return clusters[i].start > left
	})
	if index == 0 {
		return 0
	}
	return index - 1
}

func columnRange(box Box, columns [][2]float64) (int, int) {
	if len(columns) == 0 {
		return 0, 0
	}
	start := columnIndexForLeft(columns, box.X)
	end := start
	right := box.X + math.Max(box.W, 0)
	for end+1 < len(columns) && right > columns[end+1][0] {
		end++
	}
	return start, end
}

func columnIndexForLeft(columns [][2]float64, left float64) int {
	index := sort.Search(len(columns), func(i int) bool {
		return columns[i][0] > left
	})
	if index == 0 {
		return 0
	}
	return index - 1
}

func buildRows(boxes []Box, tolerance float64) ([]float64, []int) {
	type centeredBox struct {
		index  int
		center float64
	}
	ordered := make([]centeredBox, len(boxes))
	for i, box := range boxes {
		ordered[i] = centeredBox{index: i, center: box.Y + box.H/2}
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].center != ordered[j].center {
			return ordered[i].center < ordered[j].center
		}
		return boxes[ordered[i].index].ID < boxes[ordered[j].index].ID
	})

	groups := make([][]centeredBox, 0, len(boxes))
	for _, item := range ordered {
		if len(groups) == 0 {
			groups = append(groups, []centeredBox{item})
			continue
		}
		lastGroup := groups[len(groups)-1]
		lastCenter := lastGroup[len(lastGroup)-1].center
		if item.center == lastCenter || item.center-lastCenter < tolerance {
			groups[len(groups)-1] = append(lastGroup, item)
			continue
		}
		groups = append(groups, []centeredBox{item})
	}

	centers := make([]float64, len(groups))
	rowOfBox := make([]int, len(boxes))
	for row, group := range groups {
		var sum float64
		for _, item := range group {
			sum += item.center
			rowOfBox[item.index] = row
		}
		centers[row] = sum / float64(len(group))
	}

	return centers, rowOfBox
}

func rowRange(box Box, centers []float64, centerRow int) (int, int) {
	if len(centers) == 0 {
		return 0, 0
	}
	top := math.Min(box.Y, box.Y+box.H)
	bottom := math.Max(box.Y, box.Y+box.H)
	start, end := centerRow, centerRow
	for start > 0 && top < centers[start-1] {
		start--
	}
	for end+1 < len(centers) && bottom > centers[end+1] {
		end++
	}
	return start, end
}

func pageIsSkewed(boxes []Box, rowOfBox []int, rowCount int, tolerance float64) bool {
	if rowCount == 0 || len(boxes) < 2 {
		return false
	}
	rows := make([][]Box, rowCount)
	for i, box := range boxes {
		rows[rowOfBox[i]] = append(rows[rowOfBox[i]], box)
	}
	for _, row := range rows {
		if len(row) < 2 {
			continue
		}
		firstCenter := row[0].Y + row[0].H/2
		minCenter, maxCenter := firstCenter, firstCenter
		for _, box := range row[1:] {
			center := box.Y + box.H/2
			if center < minCenter {
				minCenter = center
			}
			if center > maxCenter {
				maxCenter = center
			}
		}
		if maxCenter-minCenter > tolerance {
			return true
		}
	}
	return false
}

func averageConfidence(grid *TableGrid) float64 {
	var sum float64
	var count int
	for row := range grid.Cells {
		for col := range grid.Cells[row] {
			if grid.Cells[row][col].Text == "" {
				continue
			}
			sum += grid.Cells[row][col].Confidence
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func boxArea(box Box) float64 {
	return math.Abs(box.W * box.H)
}

func compareReadingOrder(a, b Box) int {
	if a.X < b.X {
		return -1
	}
	if a.X > b.X {
		return 1
	}
	aTop := math.Min(a.Y, a.Y+a.H)
	bTop := math.Min(b.Y, b.Y+b.H)
	if aTop < bTop {
		return -1
	}
	if aTop > bTop {
		return 1
	}
	return 0
}

func boxCapacity(configured int) int {
	if configured < 0 {
		return 0
	}
	return configured
}

func cloneGrid(grid *TableGrid) *TableGrid {
	if grid == nil {
		return nil
	}
	cloned := *grid
	cloned.Cells = make([][]Cell, len(grid.Cells))
	for row := range grid.Cells {
		cloned.Cells[row] = make([]Cell, len(grid.Cells[row]))
		for col := range grid.Cells[row] {
			cloned.Cells[row][col] = cloneCell(grid.Cells[row][col])
		}
	}
	cloned.Spans = append([]Span(nil), grid.Spans...)
	return &cloned
}

func cloneCell(cell Cell) Cell {
	cloned := cell
	cloned.Notes = append([]string(nil), cell.Notes...)
	return cloned
}

func validateGrid(grid *TableGrid) error {
	if grid == nil || grid.Rows < 0 || grid.Cols < 0 || len(grid.Cells) != grid.Rows {
		return fmt.Errorf("invalid grid shape")
	}
	for row := range grid.Cells {
		if len(grid.Cells[row]) != grid.Cols {
			return fmt.Errorf("invalid grid row width")
		}
		for col := range grid.Cells[row] {
			if grid.Cells[row][col].Row != row || grid.Cells[row][col].Col != col {
				return fmt.Errorf("invalid cell coordinates")
			}
		}
	}
	for _, span := range grid.Spans {
		if span.Row < 0 || span.Col < 0 || span.RowSpan < 1 || span.ColSpan < 1 {
			return fmt.Errorf("invalid span")
		}
		if span.Row+span.RowSpan > grid.Rows || span.Col+span.ColSpan > grid.Cols {
			return fmt.Errorf("span exceeds grid")
		}
	}
	return nil
}
