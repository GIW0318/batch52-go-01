package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-game-av2-01"
)

const barLen = int64(19200)

func musicFixture(t *testing.T) *impl.MusicSegmentSequencer {
	t.Helper()
	s := impl.NewMusicSegmentSequencer(48000)
	if err := s.SetBarGrid(impl.BarGrid{BeatsPerBar: 4, SamplesPerBeat: 4800}); err != nil {
		t.Fatalf("SetBarGrid failed: %v", err)
	}
	themes := []impl.Theme{
		{
			ID: "combat",
			Layers: []impl.Layer{
				{Name: "base", MinIntensity: 0},
				{Name: "lead", MinIntensity: 0.3},
			},
			TailBars: 1,
		},
		{
			ID:       "explore",
			Layers:   []impl.Layer{{Name: "base", MinIntensity: 0}},
			TailBars: 1,
		},
	}
	for _, th := range themes {
		if err := s.LoadTheme(th); err != nil {
			t.Fatalf("LoadTheme(%s) failed: %v", th.ID, err)
		}
	}
	return s
}

func commandsWithKind(cmds []impl.Command, kind string) []impl.Command {
	var out []impl.Command
	for _, c := range cmds {
		if c.Kind == kind {
			out = append(out, c)
		}
	}
	return out
}

func commandsAt(cmds []impl.Command, at int64) []impl.Command {
	var out []impl.Command
	for _, c := range cmds {
		if c.AtSample == at {
			out = append(out, c)
		}
	}
	return out
}

func TestSetBarGridRejectsNonPositiveValues(t *testing.T) {
	s := impl.NewMusicSegmentSequencer(48000)

	if err := s.SetBarGrid(impl.BarGrid{BeatsPerBar: 0, SamplesPerBeat: 4800}); !errors.Is(err, impl.ErrInvalidGrid) {
		t.Fatalf("zero beats error = %v, want ErrInvalidGrid", err)
	}
	if err := s.SetBarGrid(impl.BarGrid{BeatsPerBar: 4, SamplesPerBeat: 0}); !errors.Is(err, impl.ErrInvalidGrid) {
		t.Fatalf("zero samples error = %v, want ErrInvalidGrid", err)
	}
	if err := s.SetBarGrid(impl.BarGrid{BeatsPerBar: 4, SamplesPerBeat: 4800}); err != nil {
		t.Fatalf("valid grid rejected: %v", err)
	}
}

func TestLoadThemeRejectsDuplicateAndOverLimit(t *testing.T) {
	s := impl.NewMusicSegmentSequencer(48000)
	mk := func(id string) impl.Theme {
		return impl.Theme{ID: id, Layers: []impl.Layer{{Name: "base"}}, TailBars: 1}
	}

	if err := s.LoadTheme(mk("t1")); err != nil {
		t.Fatalf("LoadTheme(t1) failed: %v", err)
	}
	if err := s.LoadTheme(mk("t1")); !errors.Is(err, impl.ErrDuplicateTheme) {
		t.Fatalf("duplicate theme error = %v, want ErrDuplicateTheme", err)
	}
	for _, id := range []string{"t2", "t3", "t4"} {
		if err := s.LoadTheme(mk(id)); err != nil {
			t.Fatalf("LoadTheme(%s) failed: %v", id, err)
		}
	}
	if err := s.LoadTheme(mk("t5")); !errors.Is(err, impl.ErrThemeLimit) {
		t.Fatalf("theme over limit error = %v, want ErrThemeLimit", err)
	}
}

func TestLoadThemeRejectsEmptyAndTooManyLayers(t *testing.T) {
	s := impl.NewMusicSegmentSequencer(48000)

	if err := s.LoadTheme(impl.Theme{ID: "  ", Layers: []impl.Layer{{Name: "base"}}}); !errors.Is(err, impl.ErrInvalidTheme) {
		t.Fatalf("blank theme id error = %v, want ErrInvalidTheme", err)
	}
	if err := s.LoadTheme(impl.Theme{ID: "empty"}); !errors.Is(err, impl.ErrInvalidTheme) {
		t.Fatalf("theme without layers error = %v, want ErrInvalidTheme", err)
	}
	big := impl.Theme{ID: "big", Layers: []impl.Layer{
		{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"},
	}}
	if err := s.LoadTheme(big); !errors.Is(err, impl.ErrLayerLimit) {
		t.Fatalf("layer over limit error = %v, want ErrLayerLimit", err)
	}
}

func TestPlayAlignsThemeStartToNextBar(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 100); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	cmds, err := s.Advance(barLen + 1)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	atBar := commandsAt(cmds, barLen)
	if len(atBar) < 2 {
		t.Fatalf("commands at bar boundary = %+v, want theme_in and layer_on", atBar)
	}
	if atBar[0].Kind != impl.CmdThemeIn || atBar[0].ThemeID != "combat" || atBar[0].AtSample != barLen {
		t.Fatalf("first bar command = %+v, want theme_in combat at %d", atBar[0], barLen)
	}
	ons := commandsWithKind(cmds, impl.CmdLayerOn)
	if len(ons) != 1 || ons[0].Layer != "base" || ons[0].AtSample != barLen {
		t.Fatalf("layer_on commands = %+v, want only base at %d", ons, barLen)
	}
}

func TestPlayRejectsUnknownThemeAndPastPosition(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("missing", 0); !errors.Is(err, impl.ErrThemeNotFound) {
		t.Fatalf("unknown theme error = %v, want ErrThemeNotFound", err)
	}
	if err := s.Play("combat", -1); !errors.Is(err, impl.ErrInvalidPosition) {
		t.Fatalf("negative position error = %v, want ErrInvalidPosition", err)
	}
	if _, err := s.Advance(1000); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.Play("combat", 500); !errors.Is(err, impl.ErrInvalidPosition) {
		t.Fatalf("past position error = %v, want ErrInvalidPosition", err)
	}
}

func TestSetIntensityRejectsOutOfRange(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if err := s.SetIntensity("combat", 1.01); !errors.Is(err, impl.ErrIntensityRange) {
		t.Fatalf("intensity above one error = %v, want ErrIntensityRange", err)
	}
	if err := s.SetIntensity("combat", -0.01); !errors.Is(err, impl.ErrIntensityRange) {
		t.Fatalf("negative intensity error = %v, want ErrIntensityRange", err)
	}
	if err := s.SetIntensity("combat", 0.5); err != nil {
		t.Fatalf("valid intensity rejected: %v", err)
	}
}

func TestIntensitySwitchWaitsForBarBoundary(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.SetIntensity("combat", 0.6); err != nil {
		t.Fatalf("SetIntensity failed: %v", err)
	}
	before, err := s.Advance(barLen - 1)
	if err != nil {
		t.Fatalf("Advance(barLen-1) failed: %v", err)
	}
	for _, c := range before {
		if c.Kind == impl.CmdLayerOn || c.Kind == impl.CmdLayerOff {
			t.Fatalf("layer change before bar boundary: %+v", c)
		}
	}
	atBar, err := s.Advance(1)
	if err != nil {
		t.Fatalf("Advance(1) failed: %v", err)
	}
	ons := commandsWithKind(atBar, impl.CmdLayerOn)
	if len(ons) != 1 || ons[0].Layer != "lead" || ons[0].AtSample != barLen {
		t.Fatalf("layer_on at boundary = %+v, want lead at %d", ons, barLen)
	}
}

func TestThemeSwitchFadesOutOldTheme(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.Play("explore", 1); err != nil {
		t.Fatalf("Play(explore) failed: %v", err)
	}
	cmds, err := s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	atBar := commandsAt(cmds, barLen)
	if len(atBar) < 2 {
		t.Fatalf("commands at switch boundary = %+v", atBar)
	}
	if atBar[0].Kind != impl.CmdThemeFade || atBar[0].ThemeID != "combat" {
		t.Fatalf("first switch command = %+v, want theme_fade combat", atBar[0])
	}
	if atBar[1].Kind != impl.CmdThemeIn || atBar[1].ThemeID != "explore" {
		t.Fatalf("second switch command = %+v, want theme_in explore", atBar[1])
	}
	outs, err := s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	out := commandsWithKind(outs, impl.CmdThemeOut)
	if len(out) != 1 || out[0].ThemeID != "combat" || out[0].AtSample != 2*barLen {
		t.Fatalf("theme_out commands = %+v, want combat at %d", out, 2*barLen)
	}
}

func TestSetIntensityRequiresPlayingTheme(t *testing.T) {
	s := musicFixture(t)

	if err := s.SetIntensity("combat", 0.5); !errors.Is(err, impl.ErrNotPlaying) {
		t.Fatalf("intensity before play error = %v, want ErrNotPlaying", err)
	}
	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if err := s.SetIntensity("explore", 0.5); !errors.Is(err, impl.ErrNotPlaying) {
		t.Fatalf("intensity for idle theme error = %v, want ErrNotPlaying", err)
	}
}

func TestQueueStingerRejectsInvalidAndFullQueue(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.QueueStinger(impl.Stinger{ID: "", Layer: "base", LengthSamples: 100}); !errors.Is(err, impl.ErrInvalidStinger) {
		t.Fatalf("blank stinger error = %v, want ErrInvalidStinger", err)
	}
	if err := s.QueueStinger(impl.Stinger{ID: "s1", Layer: "base", LengthSamples: 0}); !errors.Is(err, impl.ErrInvalidStinger) {
		t.Fatalf("zero length stinger error = %v, want ErrInvalidStinger", err)
	}
	if err := s.QueueStinger(impl.Stinger{ID: "s1", Layer: "nope", LengthSamples: 100}); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("unknown stinger layer error = %v, want ErrUnknownLayer", err)
	}
	for i := 0; i < impl.MaxStingerQueue; i++ {
		st := impl.Stinger{ID: "ok", Layer: "base", LengthSamples: 2400}
		if err := s.QueueStinger(st); err != nil {
			t.Fatalf("QueueStinger #%d failed: %v", i, err)
		}
	}
	if err := s.QueueStinger(impl.Stinger{ID: "extra", Layer: "base", LengthSamples: 100}); !errors.Is(err, impl.ErrStingerQueueFull) {
		t.Fatalf("full queue error = %v, want ErrStingerQueueFull", err)
	}
}

func TestStingerStartsAtBarAndEndsAfterLength(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.QueueStinger(impl.Stinger{ID: "hit", Layer: "base", LengthSamples: barLen}); err != nil {
		t.Fatalf("QueueStinger failed: %v", err)
	}
	cmds, err := s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	ins := commandsWithKind(cmds, impl.CmdStingerIn)
	if len(ins) != 1 || ins[0].StingerID != "hit" || ins[0].AtSample != barLen {
		t.Fatalf("stinger_in commands = %+v, want hit at %d", ins, barLen)
	}
	cmds, err = s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	outs := commandsWithKind(cmds, impl.CmdStingerOut)
	if len(outs) != 1 || outs[0].AtSample != 2*barLen {
		t.Fatalf("stinger_out commands = %+v, want at %d", outs, 2*barLen)
	}
}

func TestMuteLayerEmitsOffThenOn(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.MuteLayer("combat", "nope", true); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("unknown layer error = %v, want ErrUnknownLayer", err)
	}
	if err := s.MuteLayer("combat", "base", true); err != nil {
		t.Fatalf("MuteLayer(true) failed: %v", err)
	}
	cmds, err := s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	offs := commandsWithKind(cmds, impl.CmdLayerOff)
	if len(offs) != 1 || offs[0].Layer != "base" || offs[0].AtSample != barLen {
		t.Fatalf("layer_off commands = %+v, want base at %d", offs, barLen)
	}
	if err := s.MuteLayer("combat", "base", false); err != nil {
		t.Fatalf("MuteLayer(false) failed: %v", err)
	}
	cmds, err = s.Advance(barLen)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	ons := commandsWithKind(cmds, impl.CmdLayerOn)
	if len(ons) != 1 || ons[0].Layer != "base" || ons[0].AtSample != 2*barLen {
		t.Fatalf("layer_on after unmute = %+v, want base at %d", ons, 2*barLen)
	}
}

func TestAdvanceRejectsNonPositiveLength(t *testing.T) {
	s := musicFixture(t)

	if _, err := s.Advance(0); !errors.Is(err, impl.ErrInvalidAdvance) {
		t.Fatalf("advance zero error = %v, want ErrInvalidAdvance", err)
	}
	if _, err := s.Advance(-5); !errors.Is(err, impl.ErrInvalidAdvance) {
		t.Fatalf("advance negative error = %v, want ErrInvalidAdvance", err)
	}
	if got := s.Clock(); got != 0 {
		t.Fatalf("clock after rejected advance = %d, want 0", got)
	}
	if _, err := s.Advance(10); err != nil {
		t.Fatalf("valid advance rejected: %v", err)
	}
	if got := s.Clock(); got != 10 {
		t.Fatalf("clock after advance = %d, want 10", got)
	}
}

func TestLongRunKeepsBarPositionExact(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	for i := 0; i < 100000; i++ {
		if _, err := s.Advance(7); err != nil {
			t.Fatalf("Advance #%d failed: %v", i, err)
		}
	}
	if _, err := s.Advance(3); err != nil {
		t.Fatalf("final Advance failed: %v", err)
	}
	st := s.Status()
	if st.Clock != 700003 {
		t.Fatalf("clock = %d, want 700003", st.Clock)
	}
	if st.Bar != 36 || st.PositionInBar != 8803 {
		t.Fatalf("bar position = (%d, %d), want (36, 8803)", st.Bar, st.PositionInBar)
	}
}

func TestSnapshotRestorePreservesPendingSwitch(t *testing.T) {
	s := musicFixture(t)

	if err := s.Play("combat", 0); err != nil {
		t.Fatalf("Play(combat) failed: %v", err)
	}
	if _, err := s.Advance(barLen + 1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := s.SetIntensity("combat", 0.6); err != nil {
		t.Fatalf("SetIntensity failed: %v", err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}
	restored := impl.NewMusicSegmentSequencer(48000)
	if err := restored.SetBarGrid(impl.BarGrid{BeatsPerBar: 4, SamplesPerBeat: 4800}); err != nil {
		t.Fatalf("SetBarGrid failed: %v", err)
	}
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Status().Clock; got != barLen+1 {
		t.Fatalf("restored clock = %d, want %d", got, barLen+1)
	}
	left, err := s.Advance(barLen - 1)
	if err != nil {
		t.Fatalf("Advance(original) failed: %v", err)
	}
	right, err := restored.Advance(barLen - 1)
	if err != nil {
		t.Fatalf("Advance(restored) failed: %v", err)
	}
	if len(left) != len(right) {
		t.Fatalf("command counts differ: original=%d restored=%d", len(left), len(right))
	}
	for i := range left {
		if left[i].Kind != right[i].Kind || left[i].AtSample != right[i].AtSample || left[i].Layer != right[i].Layer {
			t.Fatalf("command %d differs: original=%+v restored=%+v", i, left[i], right[i])
		}
	}
	nextLeft, err := s.Advance(1)
	if err != nil {
		t.Fatalf("Advance(original) failed: %v", err)
	}
	nextRight, err := restored.Advance(1)
	if err != nil {
		t.Fatalf("Advance(restored) failed: %v", err)
	}
	ons := commandsWithKind(nextLeft, impl.CmdLayerOn)
	if len(ons) != 1 || ons[0].Layer != "lead" || ons[0].AtSample != 2*barLen {
		t.Fatalf("original pending switch = %+v, want lead at %d", ons, 2*barLen)
	}
	ons = commandsWithKind(nextRight, impl.CmdLayerOn)
	if len(ons) != 1 || ons[0].Layer != "lead" || ons[0].AtSample != 2*barLen {
		t.Fatalf("restored pending switch = %+v, want lead at %d", ons, 2*barLen)
	}
}
