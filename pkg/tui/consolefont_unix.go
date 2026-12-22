//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || aix

// The console font where no console needs one: a terminal on these systems
// picks its own font and falls back on its own, so there is nothing here to
// install or to switch.
package tui

import "os"

const (
	// ConsoleFontFace names no font on these systems.
	ConsoleFontFace = ""

	// ConsoleFontSupported is false: no terminal here has a font a process sets.
	ConsoleFontSupported = false
)

// InstallConsoleFont would install the bundled font for the user; this
// system's build ships none.
func InstallConsoleFont(string) (bool, error) {
	return false, errConsoleFontUnsupported
}

// consoleFontFor has nothing to find or to change.
func consoleFontFor(*os.File, string) consoleFontState {
	return consoleFontState{}
}

type consoleFontUnsupportedError struct{}

func (consoleFontUnsupportedError) Error() string {
	return "console font: only a classic Windows console needs one"
}

var errConsoleFontUnsupported error = consoleFontUnsupportedError{}
