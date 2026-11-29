package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unicode"
)

var (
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

	// These limits keep all later pixel arithmetic comfortably inside int.
	MaxStyleLineHeight = 4096
	MaxStyleExtra      = 1024
	MaxFontMetric      = 1 << 20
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

type engineState struct {
	style     Style
	safeArea  Rect
	lineLimit int
	breakMode string
	fonts     []FontSpec
	known     map[string]bool
}

// SubtitleLayoutEngine wraps subtitle text into safe area constrained lines.
type SubtitleLayoutEngine struct {
	mu    sync.RWMutex
	state *engineState
}

type layoutGlyph struct {
	r         rune
	width     int
	font      FontSpec
	missing   bool
	generated bool
}

type layoutUnit struct {
	glyphs     []layoutGlyph
	width      int
	space      bool
	prohibited bool
}

type layoutLine struct {
	units []layoutUnit
	width int
}

type snapshotPayload struct {
	Version   int        `json:"version"`
	Style     Style      `json:"style"`
	SafeArea  Rect       `json:"safe_area"`
	LineLimit int        `json:"line_limit"`
	BreakMode string     `json:"break_mode"`
	Fonts     []FontSpec `json:"fonts"`
}

type snapshotEnvelope struct {
	Version int             `json:"version"`
	Payload json.RawMessage `json:"payload"`
	Digest  string          `json:"digest"`
}

func NewSubtitleLayoutEngine() *SubtitleLayoutEngine {
	return &SubtitleLayoutEngine{state: newDefaultState()}
}

func newDefaultState() *engineState {
	return &engineState{
		style:     Style{LineHeight: 1},
		safeArea:  Rect{W: 1, H: 1},
		lineLimit: MaxLineLimit,
		breakMode: BreakAuto,
		known:     make(map[string]bool),
	}
}

func (e *SubtitleLayoutEngine) SetStyle(style Style) error {
	if err := validateStyle(style); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	next := cloneState(e.ensureStateLocked())
	next.style = style
	e.state = next
	return nil
}

func (e *SubtitleLayoutEngine) SetSafeArea(r Rect) error {
	if err := validateSafeArea(r); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	next := cloneState(e.ensureStateLocked())
	next.safeArea = r
	e.state = next
	return nil
}

func (e *SubtitleLayoutEngine) SetLineLimit(n int) error {
	if n < 1 || n > MaxLineLimit {
		return ErrInvalidLineLimit
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	next := cloneState(e.ensureStateLocked())
	next.lineLimit = n
	e.state = next
	return nil
}

func (e *SubtitleLayoutEngine) SetBreakMode(mode string) error {
	if !validBreakMode(mode) {
		return ErrInvalidBreakMode
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	next := cloneState(e.ensureStateLocked())
	next.breakMode = mode
	e.state = next
	return nil
}

func (e *SubtitleLayoutEngine) RegisterFont(f FontSpec) error {
	if err := validateFont(f); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.ensureStateLocked()
	if len(st.fonts) >= MaxFonts {
		return ErrFontLimit
	}
	if st.known[f.ID] {
		return ErrFontExists
	}

	next := cloneState(st)
	f = cloneFont(f)
	next.fonts = append(next.fonts, f)
	next.known[f.ID] = true
	e.state = next
	return nil
}

func (e *SubtitleLayoutEngine) Fallback(ch rune) (FontSpec, error) {
	st := e.currentState()
	f, missing := lookupFont(st, ch)
	if missing {
		f = replacementFont(st)
	}
	f = cloneFont(f)
	return f, nil
}

func (e *SubtitleLayoutEngine) Measure(text string) (Size, error) {
	st := e.currentState()
	if err := validateUsableState(st); err != nil {
		return Size{}, err
	}

	glyphs, err := buildGlyphs(text, st)
	if err != nil {
		return Size{}, err
	}

	width := 0
	for _, g := range glyphs {
		width += g.width
	}
	return Size{W: width, H: blockLineHeight(glyphs, st)}, nil
}

func (e *SubtitleLayoutEngine) Layout(text string, box Box) (Block, error) {
	if box.W <= 0 || box.H <= 0 {
		return Block{}, ErrInvalidBox
	}

	st := e.currentState()
	if err := validateUsableState(st); err != nil {
		return Block{}, err
	}

	glyphs, err := buildGlyphs(text, st)
	if err != nil {
		return Block{}, err
	}

	margin := st.style.Stroke + st.style.Shadow
	availableWidth := min(st.safeArea.W, box.W) - 2*margin
	if availableWidth < 1 {
		availableWidth = 1
	}

	mode := st.breakMode
	if mode == BreakAuto {
		mode = detectBreakMode(glyphs)
	}

	var lines []layoutLine
	switch mode {
	case BreakCJK:
		lines = wrapCJK(buildCJKUnits(glyphs), availableWidth)
	default:
		lines = wrapWord(glyphs, availableWidth)
	}

	ellipsis := false
	if len(lines) > st.lineLimit {
		lines, ellipsis = truncateLines(lines, st.lineLimit, availableWidth, st)
	}

	lineHeight := blockLineHeightForLines(lines, st)
	primaryID := st.fonts[0].ID
	block := Block{Lines: make([]Line, 0, len(lines)), Ellipsis: ellipsis}
	for i, line := range lines {
		if line.width > block.Width {
			block.Width = line.width
		}
		block.Missing += lineMissing(line)
		block.Lines = append(block.Lines, Line{
			Text:   lineText(line),
			Width:  line.width,
			X:      st.safeArea.X + margin,
			Y:      st.safeArea.Y + margin + i*lineHeight,
			Height: lineHeight,
			FontID: lineFontID(line, primaryID),
		})
	}
	block.Height = len(lines)*lineHeight + 2*margin
	return block, nil
}

func (e *SubtitleLayoutEngine) Snapshot() ([]byte, error) {
	st := e.currentState()
	payload, err := json.Marshal(snapshotPayload{
		Version:   1,
		Style:     st.style,
		SafeArea:  st.safeArea,
		LineLimit: st.lineLimit,
		BreakMode: st.breakMode,
		Fonts:     cloneFonts(st.fonts),
	})
	if err != nil {
		return nil, err
	}

	digest := sha256.Sum256(payload)
	return json.Marshal(snapshotEnvelope{
		Version: 1,
		Payload: payload,
		Digest:  hex.EncodeToString(digest[:]),
	})
}

func (e *SubtitleLayoutEngine) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != 1 || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	if envelope.Digest != hex.EncodeToString(digest[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil || payload.Version != 1 {
		return ErrBadSnapshot
	}
	next, err := stateFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	e.mu.Lock()
	e.state = next
	e.mu.Unlock()
	return nil
}

func (e *SubtitleLayoutEngine) currentState() *engineState {
	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()
	if st == nil {
		return newDefaultState()
	}
	return st
}

func (e *SubtitleLayoutEngine) ensureStateLocked() *engineState {
	if e.state == nil {
		e.state = newDefaultState()
	}
	return e.state
}

func validateStyle(style Style) error {
	if style.LineHeight <= 0 || style.LineHeight > MaxStyleLineHeight ||
		style.Stroke < 0 || style.Stroke > MaxStyleExtra ||
		style.Shadow < 0 || style.Shadow > MaxStyleExtra {
		return ErrInvalidStyle
	}
	return nil
}

func validateSafeArea(r Rect) error {
	if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 {
		return ErrInvalidSafeArea
	}
	return nil
}

func validateFont(f FontSpec) error {
	if strings.TrimSpace(f.ID) == "" ||
		f.Advance <= 0 || f.Advance > MaxFontMetric ||
		f.CJKAdvance <= 0 || f.CJKAdvance > MaxFontMetric ||
		f.LineHeight <= 0 || f.LineHeight > MaxFontMetric ||
		len(f.Coverage) == 0 {
		return ErrInvalidFont
	}
	for _, rr := range f.Coverage {
		if rr.Lo < 0 || rr.Hi < rr.Lo {
			return ErrInvalidFont
		}
	}
	return nil
}

func validBreakMode(mode string) bool {
	return mode == BreakWord || mode == BreakCJK || mode == BreakAuto
}

func validateUsableState(st *engineState) error {
	if err := validateStyle(st.style); err != nil {
		return err
	}
	if err := validateSafeArea(st.safeArea); err != nil {
		return err
	}
	if st.lineLimit < 1 || st.lineLimit > MaxLineLimit {
		return ErrInvalidLineLimit
	}
	if !validBreakMode(st.breakMode) {
		return ErrInvalidBreakMode
	}
	if len(st.fonts) == 0 || len(st.fonts) > MaxFonts {
		return ErrInvalidFont
	}
	return nil
}

func cloneState(st *engineState) *engineState {
	next := &engineState{
		style:     st.style,
		safeArea:  st.safeArea,
		lineLimit: st.lineLimit,
		breakMode: st.breakMode,
		fonts:     cloneFonts(st.fonts),
		known:     make(map[string]bool, len(st.known)),
	}
	for id, ok := range st.known {
		next.known[id] = ok
	}
	return next
}

func cloneFonts(fonts []FontSpec) []FontSpec {
	if fonts == nil {
		return nil
	}
	out := make([]FontSpec, len(fonts))
	for i, f := range fonts {
		out[i] = cloneFont(f)
	}
	return out
}

func cloneFont(f FontSpec) FontSpec {
	if f.Coverage != nil {
		f.Coverage = append([]RuneRange(nil), f.Coverage...)
	}
	return f
}

func stateFromSnapshot(payload snapshotPayload) (*engineState, error) {
	if err := validateStyle(payload.Style); err != nil {
		return nil, err
	}
	if err := validateSafeArea(payload.SafeArea); err != nil {
		return nil, err
	}
	if payload.LineLimit < 1 || payload.LineLimit > MaxLineLimit {
		return nil, ErrInvalidLineLimit
	}
	if !validBreakMode(payload.BreakMode) {
		return nil, ErrInvalidBreakMode
	}
	if len(payload.Fonts) > MaxFonts {
		return nil, ErrFontLimit
	}

	known := make(map[string]bool, len(payload.Fonts))
	fonts := make([]FontSpec, len(payload.Fonts))
	for i, f := range payload.Fonts {
		if err := validateFont(f); err != nil {
			return nil, err
		}
		if known[f.ID] {
			return nil, ErrFontExists
		}
		known[f.ID] = true
		fonts[i] = cloneFont(f)
	}

	return &engineState{
		style:     payload.Style,
		safeArea:  payload.SafeArea,
		lineLimit: payload.LineLimit,
		breakMode: payload.BreakMode,
		fonts:     fonts,
		known:     known,
	}, nil
}

func lookupFont(st *engineState, ch rune) (FontSpec, bool) {
	if !isCJKLetter(ch) {
		for _, f := range st.fonts {
			if fontCovers(f, ch) {
				return f, false
			}
		}
		return replacementFont(st), true
	}

	best := -1
	bestSpan := 0
	for i, f := range st.fonts {
		if !fontCovers(f, ch) {
			continue
		}
		// CJK glyphs prefer the most specific matching coverage set. This lets
		// an explicitly registered CJK font take precedence over a broad
		// primary font; equally specific candidates keep registration order.
		span := coverageSpan(f)
		if best < 0 || span < bestSpan {
			best = i
			bestSpan = span
		}
	}
	if best >= 0 {
		return st.fonts[best], false
	}
	return replacementFont(st), true
}

func coverageSpan(f FontSpec) int {
	total := 0
	for _, rr := range f.Coverage {
		span := int(rr.Hi-rr.Lo) + 1
		if span > MaxFontMetric {
			span = MaxFontMetric
		}
		total += span
		if total > MaxFontMetric {
			return MaxFontMetric
		}
	}
	return total
}

func replacementFont(st *engineState) FontSpec {
	if len(st.fonts) > 0 {
		primary := st.fonts[0]
		return FontSpec{
			ID:         ReplacementFontID,
			Advance:    primary.Advance,
			CJKAdvance: primary.CJKAdvance,
			LineHeight: primary.LineHeight,
		}
	}
	height := st.style.LineHeight
	if height <= 0 {
		height = 1
	}
	return FontSpec{
		ID:         ReplacementFontID,
		Advance:    1,
		CJKAdvance: 1,
		LineHeight: height,
	}
}

func fontCovers(f FontSpec, ch rune) bool {
	for _, rr := range f.Coverage {
		if ch >= rr.Lo && ch <= rr.Hi {
			return true
		}
	}
	return false
}

func buildGlyphs(text string, st *engineState) ([]layoutGlyph, error) {
	if len(st.fonts) == 0 {
		return nil, ErrInvalidFont
	}

	glyphs := make([]layoutGlyph, 0, len(text))
	for _, r := range text {
		f, missing := lookupFont(st, r)
		glyphs = append(glyphs, layoutGlyph{
			r:       r,
			width:   glyphWidth(f, r),
			font:    f,
			missing: missing,
		})
	}
	return glyphs, nil
}

func glyphWidth(f FontSpec, r rune) int {
	if isWideRune(r) {
		return f.CJKAdvance
	}
	return f.Advance
}

func detectBreakMode(glyphs []layoutGlyph) string {
	cjkCount := 0
	latinCount := 0
	for _, g := range glyphs {
		if isCJKLetter(g.r) {
			cjkCount++
			continue
		}
		if unicode.IsLetter(g.r) {
			latinCount++
		}
	}
	if cjkCount > 0 && cjkCount >= latinCount {
		return BreakCJK
	}
	return BreakWord
}

func wrapWord(glyphs []layoutGlyph, width int) []layoutLine {
	var lines []layoutLine
	var current []layoutUnit
	currentWidth := 0
	var pendingSpace []layoutGlyph

	flush := func() {
		current = trimTrailingSpaces(current)
		if len(current) == 0 {
			currentWidth = 0
			return
		}
		lines = append(lines, lineFromUnits(current))
		current = nil
		currentWidth = 0
	}

	for i := 0; i < len(glyphs); {
		for i < len(glyphs) && isSpaceRune(glyphs[i].r) {
			i++
		}
		if i >= len(glyphs) {
			break
		}
		start := i
		for i < len(glyphs) && !isSpaceRune(glyphs[i].r) {
			i++
		}
		word := glyphs[start:i]
		spaceStart := i
		for i < len(glyphs) && isSpaceRune(glyphs[i].r) {
			i++
		}

		wordWidth := glyphsWidth(word)
		spaceWidth := glyphsWidth(pendingSpace)
		if len(current) > 0 {
			switch {
			case currentWidth+spaceWidth+wordWidth <= width:
				current = append(current, unitsFromGlyphs(pendingSpace)...)
				current = append(current, unitsFromGlyphs(word)...)
				currentWidth += spaceWidth + wordWidth
			case wordWidth <= width:
				flush()
				current = unitsFromGlyphs(word)
				currentWidth = wordWidth
			default:
				flush()
				placeLongWord(word, width, &lines, &current, &currentWidth)
			}
		} else if wordWidth <= width {
			current = unitsFromGlyphs(word)
			currentWidth = wordWidth
		} else {
			placeLongWord(word, width, &lines, &current, &currentWidth)
		}

		pendingSpace = glyphs[spaceStart:i]
	}
	flush()
	return lines
}

func placeLongWord(word []layoutGlyph, width int, lines *[]layoutLine, current *[]layoutUnit, currentWidth *int) {
	remaining := word
	for len(remaining) > 0 {
		total := glyphsWidth(remaining)
		if total <= width {
			*current = unitsFromGlyphs(remaining)
			*currentWidth = total
			return
		}

		cut := maxGlyphPrefix(remaining, width)
		if cut < 1 {
			cut = 1
		}
		if hyphenCut := latestHyphenCut(remaining, cut); hyphenCut > 0 {
			cut = hyphenCut
		}

		segment := remaining[:cut]
		*lines = append(*lines, lineFromGlyphs(segment))
		remaining = remaining[cut:]
	}
}

func maxGlyphPrefix(glyphs []layoutGlyph, width int) int {
	total := 0
	for i, g := range glyphs {
		if total+g.width > width {
			return i
		}
		total += g.width
	}
	return len(glyphs)
}

func latestHyphenCut(glyphs []layoutGlyph, maxCut int) int {
	if maxCut > len(glyphs) {
		maxCut = len(glyphs)
	}
	for i := maxCut - 1; i > 0; i-- {
		if i >= len(glyphs)-1 || !isBreakerHyphen(glyphs[i].r) {
			continue
		}
		return i + 1
	}
	return 0
}

func isBreakerHyphen(r rune) bool {
	switch r {
	case '-', '\u2010', '\u2011':
		return true
	default:
		return false
	}
}

func buildCJKUnits(glyphs []layoutGlyph) []layoutUnit {
	units := make([]layoutUnit, 0, len(glyphs))
	for i := 0; i < len(glyphs); {
		j := i + 1
		if unicode.IsDigit(glyphs[i].r) {
			j = scanNumberUnit(glyphs, i)
		}
		unit := unitFromGlyphs(glyphs[i:j])
		if len(glyphs[i:j]) == 1 {
			unit.space = unicode.IsSpace(glyphs[i].r)
			unit.prohibited = isProhibitedLineStart(glyphs[i].r)
		}
		units = append(units, unit)
		i = j
	}
	return units
}

func scanNumberUnit(glyphs []layoutGlyph, start int) int {
	i := start
	for i < len(glyphs) {
		r := glyphs[i].r
		if unicode.IsDigit(r) {
			i++
			continue
		}
		if isNumericSeparator(r) && i+1 < len(glyphs) && unicode.IsDigit(glyphs[i+1].r) {
			i++
			continue
		}
		break
	}
	if i == start {
		return start + 1
	}
	if i >= len(glyphs) {
		return i
	}

	if end := scanUnitSuffix(glyphs, i); end > i {
		return end
	}
	if unicode.IsSpace(glyphs[i].r) {
		j := i
		for j < len(glyphs) && unicode.IsSpace(glyphs[j].r) {
			j++
		}
		if end := scanUnitSuffix(glyphs, j); end > j {
			return end
		}
	}
	return i
}

func scanUnitSuffix(glyphs []layoutGlyph, i int) int {
	if i >= len(glyphs) {
		return i
	}
	switch glyphs[i].r {
	case '%', '‰', '°', '℃', '℉', '′', '″':
		i++
		if i < len(glyphs) && (glyphs[i].r == 'C' || glyphs[i].r == 'F') {
			i++
		}
		return i
	}

	if unicode.In(glyphs[i].r, unicode.Latin) {
		for i < len(glyphs) && unicode.In(glyphs[i].r, unicode.Latin) {
			i++
		}
		return i
	}
	if isCJKUnitRune(glyphs[i].r) {
		for i < len(glyphs) && isCJKUnitRune(glyphs[i].r) {
			i++
		}
	}
	return i
}

func isNumericSeparator(r rune) bool {
	switch r {
	case '.', ',', ':', '/', '-':
		return true
	default:
		return false
	}
}

func isCJKUnitRune(r rune) bool {
	return strings.ContainsRune("年月日号號時时点點分秒天周週星期小时小時毫厘厘米米公里里克千克斤毫克升毫升瓦伏安度寸尺码碼帧幀像素倍集季期层層章页頁元块塊角美金欧歐镑鎊円兆亿億万萬千百公吨噸英", r) ||
		unicode.Is(unicode.Katakana, r)
}

func wrapCJK(units []layoutUnit, width int) []layoutLine {
	var lines []layoutLine
	var current []layoutUnit
	currentWidth := 0
	hangingStart := false

	flush := func() {
		current = trimTrailingSpaces(current)
		if len(current) == 0 {
			currentWidth = 0
			hangingStart = false
			return
		}
		lines = append(lines, lineFromUnits(current))
		current = nil
		currentWidth = 0
		hangingStart = false
	}

	for _, unit := range units {
		if unit.space {
			if len(current) > 0 {
				current = append(current, unit)
				currentWidth += unit.width
			}
			continue
		}

		if len(current) == 0 {
			if unit.prohibited {
				unit.width = 0
				hangingStart = true
			}
			current = []layoutUnit{unit}
			currentWidth = unit.width
			continue
		}

		if hangingStart && unit.prohibited && currentWidth == 0 {
			unit.width = 0
			current = append(current, unit)
			continue
		}

		if currentWidth+unit.width <= width {
			current = append(current, unit)
			currentWidth += unit.width
			if !unit.prohibited {
				hangingStart = false
			}
			continue
		}

		if unit.prohibited {
			current = trimTrailingSpaces(current)
			currentWidth = unitsWidth(current)
			nonSpace := countNonSpaceUnits(current)
			switch {
			case nonSpace >= 2:
				removed := current[len(current)-1]
				current = current[:len(current)-1]
				flush()
				if removed.width+unit.width <= width {
					current = []layoutUnit{removed, unit}
					currentWidth = removed.width + unit.width
					hangingStart = false
				} else {
					unit.width = 0
					current = []layoutUnit{unit}
					currentWidth = 0
					hangingStart = true
				}
			case nonSpace == 1:
				flush()
				unit.width = 0
				current = []layoutUnit{unit}
				currentWidth = 0
				hangingStart = true
			default:
				unit.width = 0
				current = []layoutUnit{unit}
				currentWidth = 0
				hangingStart = true
			}
			continue
		}

		flush()
		current = []layoutUnit{unit}
		currentWidth = unit.width
		hangingStart = false
	}
	flush()
	return lines
}

func truncateLines(lines []layoutLine, limit, width int, st *engineState) ([]layoutLine, bool) {
	if limit <= 0 || len(lines) <= limit {
		return lines, false
	}

	out := make([]layoutLine, 0, limit)
	for i := 0; i < limit-1; i++ {
		out = append(out, lines[i])
	}

	base := lines[limit-1]
	base.units = trimTrailingSpaces(base.units)
	base.width = unitsWidth(base.units)

	ellipsisGlyph := glyphForRune(EllipsisRune, st)
	ellipsisWidth := glyphWidth(ellipsisGlyph.font, EllipsisRune)
	for len(base.units) > 0 && base.width+ellipsisWidth > width {
		last := len(base.units) - 1
		base.width -= base.units[last].width
		base.units = base.units[:last]
	}
	base.units = trimTrailingSpaces(base.units)
	base.width = unitsWidth(base.units)

	ellipsisUnit := layoutUnit{
		glyphs: []layoutGlyph{{
			r:         EllipsisRune,
			width:     ellipsisWidth,
			font:      ellipsisGlyph.font,
			generated: true,
		}},
		width: ellipsisWidth,
	}
	base.units = append(base.units, ellipsisUnit)
	base.width += ellipsisWidth
	out = append(out, base)
	return out, true
}

func glyphForRune(r rune, st *engineState) layoutGlyph {
	f, _ := lookupFont(st, r)
	return layoutGlyph{r: r, width: glyphWidth(f, r), font: f}
}

func blockLineHeight(glyphs []layoutGlyph, st *engineState) int {
	if len(glyphs) == 0 || len(st.fonts) == 0 {
		return st.style.LineHeight
	}
	primaryID := st.fonts[0].ID
	height := st.style.LineHeight
	found := false
	for _, g := range glyphs {
		if g.font.ID == primaryID {
			continue
		}
		if !found || g.font.LineHeight > height {
			height = g.font.LineHeight
			found = true
		}
	}
	return height
}

func blockLineHeightForLines(lines []layoutLine, st *engineState) int {
	var glyphs []layoutGlyph
	for _, line := range lines {
		for _, unit := range line.units {
			glyphs = append(glyphs, unit.glyphs...)
		}
	}
	return blockLineHeight(glyphs, st)
}

func lineMissing(line layoutLine) int {
	count := 0
	for _, unit := range line.units {
		for _, g := range unit.glyphs {
			if g.missing && !g.generated {
				count++
			}
		}
	}
	return count
}

func lineFontID(line layoutLine, primaryID string) string {
	for _, unit := range line.units {
		for _, g := range unit.glyphs {
			if g.generated {
				continue
			}
			if g.font.ID != primaryID {
				return g.font.ID
			}
		}
	}
	return primaryID
}

func lineText(line layoutLine) string {
	var b strings.Builder
	for _, unit := range line.units {
		for _, g := range unit.glyphs {
			b.WriteRune(g.r)
		}
	}
	return b.String()
}

func unitFromGlyphs(glyphs []layoutGlyph) layoutUnit {
	width := glyphsWidth(glyphs)
	space := len(glyphs) == 1 && unicode.IsSpace(glyphs[0].r)
	prohibited := len(glyphs) == 1 && isProhibitedLineStart(glyphs[0].r)
	return layoutUnit{
		glyphs:     append([]layoutGlyph(nil), glyphs...),
		width:      width,
		space:      space,
		prohibited: prohibited,
	}
}

func unitsFromGlyphs(glyphs []layoutGlyph) []layoutUnit {
	units := make([]layoutUnit, 0, len(glyphs))
	for _, g := range glyphs {
		units = append(units, unitFromGlyphs([]layoutGlyph{g}))
	}
	return units
}

func lineFromGlyphs(glyphs []layoutGlyph) layoutLine {
	return lineFromUnits(unitsFromGlyphs(glyphs))
}

func lineFromUnits(units []layoutUnit) layoutLine {
	line := layoutLine{units: append([]layoutUnit(nil), units...)}
	line.width = unitsWidth(line.units)
	return line
}

func glyphsWidth(glyphs []layoutGlyph) int {
	width := 0
	for _, g := range glyphs {
		width += g.width
	}
	return width
}

func unitsWidth(units []layoutUnit) int {
	width := 0
	for _, unit := range units {
		width += unit.width
	}
	return width
}

func trimTrailingSpaces(units []layoutUnit) []layoutUnit {
	for len(units) > 0 && units[len(units)-1].space {
		units = units[:len(units)-1]
	}
	return units
}

func countNonSpaceUnits(units []layoutUnit) int {
	count := 0
	for _, unit := range units {
		if !unit.space {
			count++
		}
	}
	return count
}

func isSpaceRune(r rune) bool {
	return unicode.IsSpace(r)
}

func isCJKLetter(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func isProhibitedLineStart(r rune) bool {
	switch r {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}',
		'，', '。', '、', '；', '：', '！', '？', '．',
		'）', '］', '｝', '〕', '〉', '》', '」', '』', '】', '〗', '〙', '〛',
		'”', '’', '…', '—':
		return true
	default:
		return false
	}
}

func isWideRune(r rune) bool {
	if isCJKLetter(r) {
		return true
	}
	switch r {
	case '…', '—', '\u2010', '\u2011', '“', '”', '‘', '’', '•', '※':
		return true
	}
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2329 && r <= 0x232A) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
