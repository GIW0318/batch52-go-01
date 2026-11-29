package task

import "errors"

var errNotImplemented = errors.New("not implemented")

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
	cfg GridConfig
}

func NewTableGridExtractor(cfg GridConfig) *TableGridExtractor {
	return &TableGridExtractor{cfg: cfg}
}

func (e *TableGridExtractor) AddPage(page string) error {
	return errNotImplemented
}

func (e *TableGridExtractor) AddBox(page string, box Box) error {
	return errNotImplemented
}

func (e *TableGridExtractor) Build(page string) (*TableGrid, error) {
	return nil, errNotImplemented
}

func (e *TableGridExtractor) Grid(page string) (TableGrid, bool) {
	return TableGrid{}, false
}

func (e *TableGridExtractor) Rows(page string) int {
	return 0
}

func (e *TableGridExtractor) Cols(page string) int {
	return 0
}

func (e *TableGridExtractor) CellAt(page string, row, col int) (Cell, bool) {
	return Cell{}, false
}

func (e *TableGridExtractor) Spans(page string) []Span {
	return nil
}

func (e *TableGridExtractor) Confidence(page string) float64 {
	return 0
}

func (e *TableGridExtractor) Columns(page string) [][2]float64 {
	return nil
}

func (e *TableGridExtractor) Validate(page string) error {
	return errNotImplemented
}

func (e *TableGridExtractor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *TableGridExtractor) Restore(data []byte) error {
	return errNotImplemented
}
