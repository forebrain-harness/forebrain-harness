package tui

import (
	"bytes"
	"os"
	"testing"
)

// TestPrepareConsoleFontSettlesTheFilterGlyph: the mark in front of a filter
// follows what the terminal can draw, and every run settles it afresh.
func TestPrepareConsoleFontSettlesTheFilterGlyph(t *testing.T) {
	previous := consoleFontOf
	t.Cleanup(func() { consoleFontOf = previous })
	previousGlyph := panelFilterGlyph
	t.Cleanup(func() { panelFilterGlyph = previousGlyph })
	out := &bytes.Buffer{}

	for _, tc := range []struct {
		name  string
		state consoleFontState
		want  string
	}{
		{name: "a console window on the font with the glyph", state: consoleFontState{classic: true, ready: true}, want: nerdFilterGlyph},
		{name: "a console window that stayed on a font without it", state: consoleFontState{classic: true}, want: filterFallbackGlyph},
		{name: "a terminal that picks its own font", state: consoleFontState{}, want: defaultFilterGlyph},
	} {
		consoleFontOf = func(*os.File, string) consoleFontState { return tc.state }
		prepareConsoleFont(out)
		if panelFilterGlyph != tc.want {
			t.Errorf("%s: panelFilterGlyph = %q, want %q", tc.name, panelFilterGlyph, tc.want)
		}
	}
	// A console that cannot switch again after one that could does not keep
	// the Nerd Font's glyph.
	consoleFontOf = func(*os.File, string) consoleFontState { return consoleFontState{classic: true} }
	prepareConsoleFont(out)
	if panelFilterGlyph != filterFallbackGlyph {
		t.Errorf("after a switch, a console that cannot switch shows %q, want %q", panelFilterGlyph, filterFallbackGlyph)
	}

	// Every glyph the bar can show is one cell wide, as its layout assumes.
	for _, glyph := range []string{defaultFilterGlyph, nerdFilterGlyph, filterFallbackGlyph} {
		if width := displayLineWidth(glyph); width != 1 {
			t.Errorf("glyph %q is %d cells wide, want 1", glyph, width)
		}
	}
}

// noConsoleFontState reports whether consoleFontFor found nothing to do: the
// state of a terminal that is not a classic console window.
func noConsoleFontState(state consoleFontState) bool {
	return !state.classic && !state.ready && state.restore == nil
}

// TestConsoleFontStateRestoresOnce: the font goes back one time, however
// often the end of a run is announced.
func TestConsoleFontStateRestoresOnce(t *testing.T) {
	restored := 0
	state := consoleFontState{ready: true, restore: func() { restored++ }}
	state.Restore()
	state.Restore()
	if restored != 1 {
		t.Fatalf("Restore ran %d times, want once", restored)
	}
	nothing := consoleFontState{}
	nothing.Restore()
}

func TestConsoleFileOfIsOnlyARealFile(t *testing.T) {
	if consoleFileOf(&bytes.Buffer{}) != nil {
		t.Fatal("a buffer is a file a console attaches to")
	}
	if consoleFileOf(nil) != nil {
		t.Fatal("nil is a file a console attaches to")
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if consoleFileOf(devNull) != devNull {
		t.Fatal("a file is not itself")
	}
}
