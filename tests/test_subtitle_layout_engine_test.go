package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-game-av2-04"
)

func subtitleFont() impl.FontSpec {
	return impl.FontSpec{
		ID:         "latin",
		Advance:    8,
		CJKAdvance: 16,
		LineHeight: 20,
		Coverage: []impl.RuneRange{
			{Lo: 0x20, Hi: 0x7E},
			{Lo: 0x4E00, Hi: 0x9FFF},
			{Lo: 0xFF00, Hi: 0xFF60},
		},
	}
}

func layoutFixture(t *testing.T, width int) *impl.SubtitleLayoutEngine {
	t.Helper()
	e := impl.NewSubtitleLayoutEngine()
	if err := e.RegisterFont(subtitleFont()); err != nil {
		t.Fatalf("RegisterFont failed: %v", err)
	}
	if err := e.SetStyle(impl.Style{LineHeight: 20}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	if err := e.SetSafeArea(impl.Rect{X: 0, Y: 0, W: width, H: 400}); err != nil {
		t.Fatalf("SetSafeArea failed: %v", err)
	}
	if err := e.SetLineLimit(8); err != nil {
		t.Fatalf("SetLineLimit failed: %v", err)
	}
	if err := e.SetBreakMode(impl.BreakWord); err != nil {
		t.Fatalf("SetBreakMode failed: %v", err)
	}
	return e
}

func lineTexts(block impl.Block) []string {
	out := make([]string, 0, len(block.Lines))
	for _, ln := range block.Lines {
		out = append(out, ln.Text)
	}
	return out
}

func TestSetStyleRejectsNegativeMargins(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()

	if err := e.SetStyle(impl.Style{LineHeight: 0}); !errors.Is(err, impl.ErrInvalidStyle) {
		t.Fatalf("zero line height error = %v, want ErrInvalidStyle", err)
	}
	if err := e.SetStyle(impl.Style{LineHeight: 20, Stroke: -1}); !errors.Is(err, impl.ErrInvalidStyle) {
		t.Fatalf("negative stroke error = %v, want ErrInvalidStyle", err)
	}
	if err := e.SetStyle(impl.Style{LineHeight: 20, Shadow: -2}); !errors.Is(err, impl.ErrInvalidStyle) {
		t.Fatalf("negative shadow error = %v, want ErrInvalidStyle", err)
	}
	if err := e.SetStyle(impl.Style{LineHeight: 20, Stroke: 2, Shadow: 1}); err != nil {
		t.Fatalf("valid style rejected: %v", err)
	}
}

func TestSetSafeAreaRejectsEmptyRect(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()

	if err := e.SetSafeArea(impl.Rect{X: 0, Y: 0, W: 0, H: 100}); !errors.Is(err, impl.ErrInvalidSafeArea) {
		t.Fatalf("zero width error = %v, want ErrInvalidSafeArea", err)
	}
	if err := e.SetSafeArea(impl.Rect{X: 0, Y: 0, W: 100, H: 0}); !errors.Is(err, impl.ErrInvalidSafeArea) {
		t.Fatalf("zero height error = %v, want ErrInvalidSafeArea", err)
	}
	if err := e.SetSafeArea(impl.Rect{X: -1, Y: 0, W: 100, H: 100}); !errors.Is(err, impl.ErrInvalidSafeArea) {
		t.Fatalf("negative origin error = %v, want ErrInvalidSafeArea", err)
	}
	if err := e.SetSafeArea(impl.Rect{X: 4, Y: 8, W: 100, H: 50}); err != nil {
		t.Fatalf("valid safe area rejected: %v", err)
	}
}

func TestRegisterFontRejectsInvalidAndOverLimit(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()

	bad := subtitleFont()
	bad.Advance = 0
	if err := e.RegisterFont(bad); !errors.Is(err, impl.ErrInvalidFont) {
		t.Fatalf("zero advance error = %v, want ErrInvalidFont", err)
	}
	bad = subtitleFont()
	bad.LineHeight = 0
	if err := e.RegisterFont(bad); !errors.Is(err, impl.ErrInvalidFont) {
		t.Fatalf("zero line height error = %v, want ErrInvalidFont", err)
	}
	bad = subtitleFont()
	bad.Coverage = nil
	if err := e.RegisterFont(bad); !errors.Is(err, impl.ErrInvalidFont) {
		t.Fatalf("empty coverage error = %v, want ErrInvalidFont", err)
	}
	bad = subtitleFont()
	bad.ID = " "
	if err := e.RegisterFont(bad); !errors.Is(err, impl.ErrInvalidFont) {
		t.Fatalf("blank font id error = %v, want ErrInvalidFont", err)
	}
	if err := e.RegisterFont(subtitleFont()); err != nil {
		t.Fatalf("RegisterFont(latin) failed: %v", err)
	}
	if err := e.RegisterFont(subtitleFont()); !errors.Is(err, impl.ErrFontExists) {
		t.Fatalf("duplicate font error = %v, want ErrFontExists", err)
	}
	for i := 1; i < impl.MaxFonts; i++ {
		f := subtitleFont()
		f.ID = "f" + string(rune('0'+i))
		if err := e.RegisterFont(f); err != nil {
			t.Fatalf("RegisterFont(f%d) failed: %v", i, err)
		}
	}
	if err := e.RegisterFont(subtitleFont()); !errors.Is(err, impl.ErrFontLimit) {
		t.Fatalf("font over limit error = %v, want ErrFontLimit", err)
	}
}

func TestSetLineLimitRejectsOutOfRange(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()

	if err := e.SetLineLimit(0); !errors.Is(err, impl.ErrInvalidLineLimit) {
		t.Fatalf("zero limit error = %v, want ErrInvalidLineLimit", err)
	}
	if err := e.SetLineLimit(impl.MaxLineLimit + 1); !errors.Is(err, impl.ErrInvalidLineLimit) {
		t.Fatalf("limit over max error = %v, want ErrInvalidLineLimit", err)
	}
	if err := e.SetLineLimit(2); err != nil {
		t.Fatalf("valid limit rejected: %v", err)
	}
}

func TestSetBreakModeRejectsUnknownMode(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()

	if err := e.SetBreakMode("syllable"); !errors.Is(err, impl.ErrInvalidBreakMode) {
		t.Fatalf("unknown mode error = %v, want ErrInvalidBreakMode", err)
	}
	for _, mode := range []string{impl.BreakWord, impl.BreakCJK, impl.BreakAuto} {
		if err := e.SetBreakMode(mode); err != nil {
			t.Fatalf("SetBreakMode(%s) failed: %v", mode, err)
		}
	}
}

func TestFallbackWalksRegistrationOrder(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()
	latin := subtitleFont()
	cjk := impl.FontSpec{
		ID:         "cjk",
		Advance:    10,
		CJKAdvance: 18,
		LineHeight: 24,
		Coverage:   []impl.RuneRange{{Lo: 0x4E00, Hi: 0x9FFF}},
	}
	if err := e.RegisterFont(latin); err != nil {
		t.Fatalf("RegisterFont(latin) failed: %v", err)
	}
	if err := e.RegisterFont(cjk); err != nil {
		t.Fatalf("RegisterFont(cjk) failed: %v", err)
	}
	got, err := e.Fallback('a')
	if err != nil {
		t.Fatalf("Fallback(a) failed: %v", err)
	}
	if got.ID != "latin" {
		t.Fatalf("Fallback(a) font = %s, want latin", got.ID)
	}
	got, err = e.Fallback('中')
	if err != nil {
		t.Fatalf("Fallback(中) failed: %v", err)
	}
	if got.ID != "cjk" {
		t.Fatalf("Fallback(中) font = %s, want cjk", got.ID)
	}
}

func TestFallbackUsesReplacementWhenMissing(t *testing.T) {
	e := impl.NewSubtitleLayoutEngine()
	if err := e.RegisterFont(subtitleFont()); err != nil {
		t.Fatalf("RegisterFont failed: %v", err)
	}

	got, err := e.Fallback('あ')
	if err != nil {
		t.Fatalf("Fallback(あ) failed: %v", err)
	}
	if got.ID != impl.ReplacementFontID {
		t.Fatalf("Fallback(あ) font = %s, want %s", got.ID, impl.ReplacementFontID)
	}
}

func TestMeasureReturnsUnwrappedSize(t *testing.T) {
	e := layoutFixture(t, 1000)

	size, err := e.Measure("abc")
	if err != nil {
		t.Fatalf("Measure failed: %v", err)
	}
	if size.W != 24 || size.H != 20 {
		t.Fatalf("Measure(abc) = %+v, want 24x20", size)
	}
}

func TestLayoutWordModeWrapsOnSpaces(t *testing.T) {
	e := layoutFixture(t, 60)

	block, err := e.Layout("alpha beta gamma", impl.Box{W: 60, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	want := []string{"alpha", "beta", "gamma"}
	got := lineTexts(block)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("word wrap lines = %v, want %v", got, want)
	}
	if block.Lines[0].Width != 40 || block.Lines[1].Width != 32 || block.Lines[2].Width != 40 {
		t.Fatalf("word wrap widths = %d,%d,%d, want 40,32,40", block.Lines[0].Width, block.Lines[1].Width, block.Lines[2].Width)
	}
	if block.Height != 60 {
		t.Fatalf("block height = %d, want 60", block.Height)
	}
}

func TestLayoutCJKModeWrapsPerRune(t *testing.T) {
	e := layoutFixture(t, 48)
	if err := e.SetBreakMode(impl.BreakCJK); err != nil {
		t.Fatalf("SetBreakMode failed: %v", err)
	}

	block, err := e.Layout("天地玄黄宇宙", impl.Box{W: 48, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	want := []string{"天地玄", "黄宇宙"}
	got := lineTexts(block)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cjk wrap lines = %v, want %v", got, want)
	}
}

func TestLayoutCJKProhibitedLineStartPullsPreviousChar(t *testing.T) {
	e := layoutFixture(t, 48)
	if err := e.SetBreakMode(impl.BreakCJK); err != nil {
		t.Fatalf("SetBreakMode failed: %v", err)
	}

	block, err := e.Layout("天地玄，黄宇", impl.Box{W: 48, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	want := []string{"天地", "玄，黄", "宇"}
	got := lineTexts(block)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("prohibited line start lines = %v, want %v", got, want)
	}
	if block.Lines[1].Width != 48 {
		t.Fatalf("second line width = %d, want 48", block.Lines[1].Width)
	}
}

func TestLayoutHonorsSafeAreaAndMargins(t *testing.T) {
	e := layoutFixture(t, 1000)
	if err := e.SetStyle(impl.Style{LineHeight: 20, Stroke: 2, Shadow: 1}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	if err := e.SetSafeArea(impl.Rect{X: 10, Y: 20, W: 100, H: 200}); err != nil {
		t.Fatalf("SetSafeArea failed: %v", err)
	}

	block, err := e.Layout("alpha beta", impl.Box{W: 500, H: 100})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	if len(block.Lines) != 1 || block.Lines[0].Text != "alpha beta" {
		t.Fatalf("lines = %v, want single alpha beta", lineTexts(block))
	}
	if block.Lines[0].Width != 80 || block.Width != 80 {
		t.Fatalf("line width = %d block width = %d, want 80 and 80", block.Lines[0].Width, block.Width)
	}
	if block.Lines[0].X != 13 || block.Lines[0].Y != 23 {
		t.Fatalf("line origin = (%d,%d), want (13,23)", block.Lines[0].X, block.Lines[0].Y)
	}
	if block.Height != 26 {
		t.Fatalf("block height = %d, want 26", block.Height)
	}
}

func TestLayoutEllipsisWhenLineLimitExceeded(t *testing.T) {
	e := layoutFixture(t, 48)
	if err := e.SetBreakMode(impl.BreakCJK); err != nil {
		t.Fatalf("SetBreakMode failed: %v", err)
	}
	if err := e.SetLineLimit(2); err != nil {
		t.Fatalf("SetLineLimit failed: %v", err)
	}

	block, err := e.Layout("天地玄黄宇宙洪荒", impl.Box{W: 48, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	if len(block.Lines) != 2 {
		t.Fatalf("line count = %d, want 2", len(block.Lines))
	}
	if !block.Ellipsis {
		t.Fatalf("ellipsis flag not set")
	}
	if block.Lines[1].Text != "黄宇…" {
		t.Fatalf("last line = %q, want %q", block.Lines[1].Text, "黄宇…")
	}
	if block.Lines[1].Width != 48 {
		t.Fatalf("last line width = %d, want 48", block.Lines[1].Width)
	}
}

func TestLayoutCountsMissingRunes(t *testing.T) {
	e := layoutFixture(t, 1000)

	block, err := e.Layout("aあ", impl.Box{W: 1000, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	if block.Missing != 1 {
		t.Fatalf("missing count = %d, want 1", block.Missing)
	}
	if len(block.Lines) != 1 {
		t.Fatalf("lines = %v, want one line", lineTexts(block))
	}
	if block.Lines[0].Width != 24 {
		t.Fatalf("line width = %d, want 24", block.Lines[0].Width)
	}
}

func TestSnapshotRestorePreservesStyleAndFonts(t *testing.T) {
	e := layoutFixture(t, 48)
	if err := e.SetBreakMode(impl.BreakCJK); err != nil {
		t.Fatalf("SetBreakMode failed: %v", err)
	}
	if err := e.SetLineLimit(2); err != nil {
		t.Fatalf("SetLineLimit failed: %v", err)
	}
	before, err := e.Layout("天地玄黄宇宙洪荒", impl.Box{W: 48, H: 200})
	if err != nil {
		t.Fatalf("Layout failed: %v", err)
	}
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}
	restored := impl.NewSubtitleLayoutEngine()
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Layout("天地玄黄宇宙洪荒", impl.Box{W: 48, H: 200})
	if err != nil {
		t.Fatalf("Layout(restored) failed: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("restored layout = %+v, want %+v", after, before)
	}
	font, err := restored.Fallback('天')
	if err != nil {
		t.Fatalf("Fallback after restore failed: %v", err)
	}
	if font.ID != "latin" {
		t.Fatalf("restored fallback font = %s, want latin", font.ID)
	}
}
