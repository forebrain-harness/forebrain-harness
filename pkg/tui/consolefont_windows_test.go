//go:build windows

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
	"golang.org/x/sys/windows"
)

// TestConsoleFontStructLayouts pins the two layouts passed to Windows by
// pointer here: a field out of place is a font the console refuses for no
// visible reason.
func TestConsoleFontStructLayouts(t *testing.T) {
	if got := unsafe.Sizeof(consoleFontInfoEx{}); got != 84 {
		t.Errorf("CONSOLE_FONT_INFOEX is %d bytes, want 84", got)
	}
	if got := unsafe.Sizeof(consoleTextMetric{}); got != 60 {
		t.Errorf("TEXTMETRICW is %d bytes, want 60", got)
	}
}

func TestConsoleFontDigestNameKeepsTheExtensionAndFollowsTheBytes(t *testing.T) {
	first := consoleFontDigestName([]byte("one font"))
	if filepath.Ext(first) != filepath.Ext(consoleFontFile) {
		t.Fatalf("the digest name %q does not keep the extension of %q", first, consoleFontFile)
	}
	if first == consoleFontFile {
		t.Fatal("the digest name is the font's own name, so a copy could not land beside the original")
	}
	if consoleFontDigestName([]byte("one font")) != first {
		t.Fatal("the digest name is not stable for the same bytes")
	}
	if consoleFontDigestName([]byte("another font")) == first {
		t.Fatal("two fonts got the same digest name")
	}
}

func TestConsoleFontSameContents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "font.ttf")
	if same, err := consoleFontSameContents(path, []byte("font")); err != nil || same {
		t.Fatalf("a missing file is the same as some bytes: same=%v err=%v", same, err)
	}
	if err := os.WriteFile(path, []byte("font"), 0o644); err != nil {
		t.Fatal(err)
	}
	if same, err := consoleFontSameContents(path, []byte("font")); err != nil || !same {
		t.Fatalf("the file's own bytes do not match: same=%v err=%v", same, err)
	}
	if same, err := consoleFontSameContents(path, []byte("a newer font")); err != nil || same {
		t.Fatalf("other bytes match: same=%v err=%v", same, err)
	}
}

func TestConsoleFontSourcePathNamesWhatIsMissing(t *testing.T) {
	if _, err := consoleFontSourcePath(""); err == nil {
		t.Fatal("no assets directory is not an error")
	}
	assets := t.TempDir()
	if _, err := consoleFontSourcePath(assets); err == nil || !strings.Contains(err.Error(), consoleFontDir) {
		t.Fatalf("an assets directory without the font: err = %v, want one naming %s", err, consoleFontDir)
	}
	path := filepath.Join(assets, consoleFontDir, consoleFontFile)
	// A directory where the file should be is not a font either.
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := consoleFontSourcePath(assets); err == nil {
		t.Fatal("a directory where the font should be is not an error")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("font"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := consoleFontSourcePath(assets)
	if err != nil {
		t.Fatalf("consoleFontSourcePath: %v", err)
	}
	if got != path {
		t.Fatalf("consoleFontSourcePath = %q, want %q", got, path)
	}
}

func TestConsoleFontForLeavesOtherTerminalsAlone(t *testing.T) {
	t.Setenv(consoleFontOffEnv, "")
	if state := consoleFontFor(nil, t.TempDir()); !noConsoleFontState(state) {
		t.Fatalf("consoleFontFor(nil) = %+v, want nothing done", state)
	}
	// A redirected or piped output is no console to switch.
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if state := consoleFontFor(devNull, t.TempDir()); !noConsoleFontState(state) {
		t.Fatalf("consoleFontFor(%s) = %+v, want nothing done", os.DevNull, state)
	}
}

func TestConsoleFontOffEnvTurnsEverythingOff(t *testing.T) {
	for _, value := range []string{"1", "true", "yes", "on", " TRUE "} {
		t.Setenv(consoleFontOffEnv, value)
		if !consoleFontOff() {
			t.Errorf("%s=%q leaves the mechanism on", consoleFontOffEnv, value)
		}
	}
	for _, value := range []string{"", "0", "false", "no"} {
		t.Setenv(consoleFontOffEnv, value)
		if consoleFontOff() {
			t.Errorf("%s=%q turns the mechanism off", consoleFontOffEnv, value)
		}
	}
}

func TestPlaceConsoleFontWritesTheFontOnce(t *testing.T) {
	src := filepath.Join(t.TempDir(), "assets", consoleFontDir, consoleFontFile)
	writeConsoleFontFixture(t, src, "the font")
	fontDir := filepath.Join(t.TempDir(), "Fonts")

	dst, changed, err := placeConsoleFont(src, fontDir)
	if err != nil {
		t.Fatalf("placeConsoleFont: %v", err)
	}
	if want := filepath.Join(fontDir, consoleFontFile); !changed || dst != want {
		t.Fatalf("placeConsoleFont = (%q, %v), want (%q, true)", dst, changed, want)
	}
	assertConsoleFileHolds(t, dst, "the font")

	if _, changed, err := placeConsoleFont(src, fontDir); err != nil || changed {
		t.Fatalf("placeConsoleFont again = (changed %v, err %v), want nothing written", changed, err)
	}

	writeConsoleFontFixture(t, src, "a newer font")
	dst, changed, err = placeConsoleFont(src, fontDir)
	if err != nil || !changed || dst != filepath.Join(fontDir, consoleFontFile) {
		t.Fatalf("placeConsoleFont of a newer font = (%q, %v, %v), want it under the font's own name", dst, changed, err)
	}
	assertConsoleFileHolds(t, dst, "a newer font")
}

// TestPlaceConsoleFontWorksAroundAFontAnotherProcessHasLoaded: GDI holds a
// font it has loaded open without sharing writes, so the file cannot be
// written over. The newer font then lands under a name of its own, and the
// old one stays.
func TestPlaceConsoleFontWorksAroundAFontAnotherProcessHasLoaded(t *testing.T) {
	src := filepath.Join(t.TempDir(), "assets", consoleFontDir, consoleFontFile)
	writeConsoleFontFixture(t, src, "the font")
	fontDir := filepath.Join(t.TempDir(), "Fonts")
	if _, _, err := placeConsoleFont(src, fontDir); err != nil {
		t.Fatal(err)
	}
	loaded := filepath.Join(fontDir, consoleFontFile)
	name, _ := windows.UTF16PtrFromString(loaded)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	writeConsoleFontFixture(t, src, "a newer font")
	dst, changed, err := placeConsoleFont(src, fontDir)
	if err != nil {
		t.Fatalf("placeConsoleFont: %v", err)
	}
	if want := filepath.Join(fontDir, consoleFontDigestName([]byte("a newer font"))); !changed || dst != want {
		t.Fatalf("placeConsoleFont = (%q, %v), want (%q, true)", dst, changed, want)
	}
	assertConsoleFileHolds(t, dst, "a newer font")
	assertConsoleFileHolds(t, loaded, "the font")

	if again, changed, err := placeConsoleFont(src, fontDir); err != nil || changed || again != dst {
		t.Fatalf("placeConsoleFont again = (%q, changed %v, err %v), want the same copy and nothing written", again, changed, err)
	}
}

// TestConsoleFontHasGlyphGoesByTheFontAlone: Consolas ships with Windows and
// has neither the Nerd Font icons nor an ideograph, and what is not one
// UTF-16 unit is not a glyph this lookup knows how to ask for.
func TestConsoleFontHasGlyphGoesByTheFontAlone(t *testing.T) {
	if !consoleFontHasGlyph("Consolas", "A") {
		t.Fatal("Consolas has no glyph for A, so the lookup is broken")
	}
	for _, text := range []string{nerdFilterGlyph, "\u4E2D", "AB", "\U0001F600"} {
		if consoleFontHasGlyph("Consolas", text) {
			t.Errorf("Consolas is reported to draw %q", text)
		}
	}
}

func TestConsoleFontScaledHeightKeepsTheTextAsTall(t *testing.T) {
	// A plain font makes a 1000-pixel line of an em; a roomy one 1320.
	previous := consoleFontLineHeightOf
	consoleFontLineHeightOf = func(face string) int {
		if face == "roomy" {
			return 1320
		}
		return 1000
	}
	t.Cleanup(func() { consoleFontLineHeightOf = previous })

	if got := consoleFontScaledHeight("plain", "roomy", 16); got != 21 {
		t.Errorf("16 cells of a plain font in a roomy one = %d, want 21", got)
	}
	if got := consoleFontScaledHeight("roomy", "plain", 21); got != 16 {
		t.Errorf("21 cells of a roomy font in a plain one = %d, want 16", got)
	}
	if got := consoleFontScaledHeight("plain", "plain", 16); got != 16 {
		t.Errorf("the same font at 16 = %d, want 16", got)
	}
	// What the console would not offer is not asked for.
	if got := consoleFontScaledHeight("plain", "roomy", 70); got != 70 {
		t.Errorf("70 cells in a roomy font = %d, want the height left alone", got)
	}
	for _, height := range []int16{0, -3} {
		if got := consoleFontScaledHeight("plain", "roomy", height); got != height {
			t.Errorf("height %d became %d", height, got)
		}
	}
}

// TestLiveConsoleFontSwitchesAClassicConsole runs consoleFontFor against the
// console window the test runs in, with the font the checkout fetched. It is
// the whole mechanism on a real window — install, switch, the glyph by the
// font's own cmap, the switch back — and it needs both: a classic console
// window (not a pty host, not a redirected output) and the fetched font.
// FOREBRAIN_CONSOLEFONT_LIVE_TEST=1 opts in.
func TestLiveConsoleFontSwitchesAClassicConsole(t *testing.T) {
	if os.Getenv("FOREBRAIN_CONSOLEFONT_LIVE_TEST") != "1" {
		t.Skip("set FOREBRAIN_CONSOLEFONT_LIVE_TEST=1 in a classic console window with the fetched font")
	}
	testutil.UnsetEnv(t, consoleFontOffEnv)
	assets, err := llm.RepoAssetsDirForTest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := consoleFontSourcePath(assets); err != nil {
		t.Skipf("the checkout has no fetched console font: %v", err)
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no console to switch: %v", err)
	}
	defer out.Close()
	fd := out.Fd()
	if !consoleIsClassicWindow() {
		t.Skip("the test's console is not a classic window")
	}

	before, ok := consoleCurrentFont(fd)
	if !ok {
		t.Fatal("the console reports no font")
	}
	if consoleFontEqual(consoleFontName(before), ConsoleFontFace) {
		t.Skipf("the console already draws with %s; start the test on another font", ConsoleFontFace)
	}

	state := consoleFontFor(out, assets)
	t.Cleanup(state.Restore)
	if !state.classic || !state.ready {
		t.Fatalf("consoleFontFor = classic %v ready %v, want the console switched to %s", state.classic, state.ready, ConsoleFontFace)
	}
	if current, ok := consoleCurrentFont(fd); !ok || !consoleFontEqual(consoleFontName(current), ConsoleFontFace) {
		t.Fatalf("the console draws with %q, want %q", consoleFontName(current), ConsoleFontFace)
	}
	if !consoleFontHasGlyph(ConsoleFontFace, nerdFilterGlyph) {
		t.Fatal("the bundled font has no magnifier")
	}

	state.Restore()
	if current, ok := consoleCurrentFont(fd); !ok || !consoleFontEqual(consoleFontName(current), consoleFontName(before)) {
		t.Fatalf("Restore left the console on %q, want %q", consoleFontName(current), consoleFontName(before))
	}

	// Switched off, the window is still one that cannot draw the glyph: the
	// caller has to know that, to show a plain mark instead of a box.
	t.Setenv(consoleFontOffEnv, "1")
	if state := consoleFontFor(out, assets); !state.classic || state.ready {
		t.Fatalf("consoleFontFor switched off = classic %v ready %v, want classic and not ready", state.classic, state.ready)
	}
	if current, ok := consoleCurrentFont(fd); !ok || !consoleFontEqual(consoleFontName(current), consoleFontName(before)) {
		t.Fatalf("consoleFontFor switched off moved the console to %q", consoleFontName(current))
	}
}

func writeConsoleFontFixture(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertConsoleFileHolds(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s holds %q, want %q", path, got, want)
	}
}
