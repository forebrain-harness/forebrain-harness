// The console font a run settles its filter's glyph on.
package tui

import (
	"io"
	"os"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// nerdFilterGlyph is the Nerd Font magnifying glass (Font Awesome's search
// icon): the filter's mark on a terminal whose font carries it.
const nerdFilterGlyph = "\uF002"

// consoleFontState is what consoleFontFor found about the terminal's font
// and what it has to put back.
type consoleFontState struct {
	// classic is true when the terminal is the screen buffer of a classic
	// console window (conhost): the one kind of terminal whose font a process
	// can set, and the one that draws a missing glyph as a box. Under a pty
	// host — Windows Terminal, an editor's terminal — it is false: the font is
	// the terminal's own and its fallback is its own too.
	classic bool
	// ready is true when nerdFilterGlyph will be drawn. classic and not ready
	// means the window stays on a font without the glyph, and the filter shows
	// a plain mark instead.
	ready   bool
	restore func()
}

// Restore puts back the font consoleFontFor replaced, once, when it replaced
// one. The receiver is a pointer for the once: the restore is unset on the
// state itself.
func (s *consoleFontState) Restore() {
	if s != nil && s.restore != nil {
		restore := s.restore
		s.restore = nil
		restore()
	}
}

// consoleFontOf reads the terminal behind out and makes it able to draw
// nerdFilterGlyph where that is a thing to do. A variable so a test can hand
// prepareConsoleFont a terminal of its own.
var consoleFontOf = consoleFontFor

// prepareConsoleFont puts the terminal behind out on a font that has the Nerd
// Font magnifier where that is a thing to do, and settles the filter's glyph
// on what that terminal can count on: the Nerd Font's once its font has it, a
// plain slash in a console window that would not switch, the default
// everywhere else. The returned state puts the window's font back when the
// run ends.
func prepareConsoleFont(out io.Writer) consoleFontState {
	assets := ""
	if dir, err := llm.AssetsDir(); err == nil {
		assets = dir
	}
	state := consoleFontOf(consoleFileOf(out), assets)
	panelFilterGlyph = defaultFilterGlyph
	switch {
	case state.ready:
		panelFilterGlyph = nerdFilterGlyph
	case state.classic:
		panelFilterGlyph = filterFallbackGlyph
	}
	return state
}

// consoleFileOf is out as the file a console is attached to, or nil when out
// is a pipe, a buffer or a wrapper: nothing to switch a font on.
func consoleFileOf(out io.Writer) *os.File {
	if file, ok := out.(*os.File); ok {
		return file
	}
	return nil
}
