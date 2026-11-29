package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidStyle     = errors.New("invalid style")
	ErrInvalidSafeArea  = errors.New("invalid safe area")
	ErrInvalidBox       = errors.New("invalid layout box")
	ErrInvalidLineLimit = errors.New("invalid line limit")
	ErrInvalidBreakMode = errors.New("invalid break mode")
	ErrInvalidFont      = errors.New("invalid font spec")
	ErrFontExists       = errors.New("font already registered")
	ErrFontLimit        = errors.New("font limit reached")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	BreakWord = "word"
	BreakCJK  = "cjk"
	BreakAuto = "auto"

	MaxFonts     = 4
	MaxLineLimit = 8

	ReplacementFontID = "#replacement"
	EllipsisRune      = '…'
	ReplacementRune   = '?'
)

// Rect is an integer pixel rectangle.
type Rect struct {
	X int
	Y int
	W int
	H int
}

// Style carries the vertical metrics and the extra outline margins.
type Style struct {
	LineHeight int
	Stroke     int
	Shadow     int
}

// Box is the requested layout box in integer pixels.
type Box struct {
	W int
	H int
}

// RuneRange is one inclusive rune coverage interval.
type RuneRange struct {
	Lo rune
	Hi rune
}

// FontSpec is one registered font with integer advances.
type FontSpec struct {
	ID         string
	Advance    int
	CJKAdvance int
	LineHeight int
	Coverage   []RuneRange
}

// Line is one laid out subtitle line.
type Line struct {
	Text   string
	Width  int
	X      int
	Y      int
	Height int
	FontID string
}

// Block is the laid out subtitle block.
type Block struct {
	Lines    []Line
	Width    int
	Height   int
	Missing  int
	Ellipsis bool
}

// Size is the unwrapped text size.
type Size struct {
	W int
	H int
}

// SubtitleLayoutEngine wraps subtitle text into safe area constrained lines.
type SubtitleLayoutEngine struct {
	style      Style
	safeArea   Rect
	lineLimit  int
	breakMode  string
	fonts      []FontSpec
	known      map[string]bool
	primary    FontSpec
	hasPrimary bool
}

func NewSubtitleLayoutEngine() *SubtitleLayoutEngine {
	return &SubtitleLayoutEngine{}
}

func (e *SubtitleLayoutEngine) SetStyle(style Style) error {
	return errNotImplemented
}

func (e *SubtitleLayoutEngine) SetSafeArea(r Rect) error {
	return errNotImplemented
}

func (e *SubtitleLayoutEngine) SetLineLimit(n int) error {
	return errNotImplemented
}

func (e *SubtitleLayoutEngine) SetBreakMode(mode string) error {
	return errNotImplemented
}

func (e *SubtitleLayoutEngine) RegisterFont(f FontSpec) error {
	return errNotImplemented
}

func (e *SubtitleLayoutEngine) Fallback(ch rune) (FontSpec, error) {
	return FontSpec{}, errNotImplemented
}

func (e *SubtitleLayoutEngine) Measure(text string) (Size, error) {
	return Size{}, errNotImplemented
}

func (e *SubtitleLayoutEngine) Layout(text string, box Box) (Block, error) {
	return Block{}, errNotImplemented
}

func (e *SubtitleLayoutEngine) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *SubtitleLayoutEngine) Restore(data []byte) error {
	return errNotImplemented
}
