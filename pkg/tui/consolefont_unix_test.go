//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || aix

package tui

import (
	"errors"
	"os"
	"testing"
)

// TestConsoleFontIsNothingHere: no terminal on these systems has a font a
// process sets, so there is nothing to install and nothing to switch.
func TestConsoleFontIsNothingHere(t *testing.T) {
	if ConsoleFontSupported || ConsoleFontFace != "" {
		t.Fatalf("this system reports a console font: supported %v face %q", ConsoleFontSupported, ConsoleFontFace)
	}
	if changed, err := InstallConsoleFont(t.TempDir()); changed || !errors.Is(err, errConsoleFontUnsupported) {
		t.Fatalf("InstallConsoleFont = (%v, %v), want the unsupported error", changed, err)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	for _, out := range []*os.File{nil, devNull} {
		if state := consoleFontFor(out, t.TempDir()); !noConsoleFontState(state) {
			t.Fatalf("consoleFontFor(%v) = %+v, want nothing done", out, state)
		}
	}
}
