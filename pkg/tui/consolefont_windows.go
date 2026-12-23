//go:build windows

// The console font: the one a classic Windows console window is switched to
// while the TUI runs, so that its icons and its CJK text both draw.
package tui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The bundled font, as the asset ships it: a directory under the assets
// (llm.assetEntries, Windows targets only), the file, and the family name GDI
// reports for it. It is a Nerd Font — the icons sit at the Nerd Font
// codepoints — that carries the CJK glyphs too, because the console draws
// with this one font and falls back to nothing.
const (
	consoleFontDir  = "console-fonts"
	consoleFontFile = "MapleMonoNormalNL-NF-CN-Regular.ttf"

	// ConsoleFontFace is the family name the font goes by, for a message.
	ConsoleFontFace = "Maple Mono Normal NL NF CN"

	// ConsoleFontSupported is true: the classic console is this system's.
	ConsoleFontSupported = true
)

// consoleFontOffEnv turns the whole mechanism off: neither the font is
// installed nor the window's font changed, and the filter shows a plain
// glyph. A user who has reasons to keep a console window's font exactly as
// it is has that choice.
const consoleFontOffEnv = "FOREBRAIN_CONSOLE_FONT_OFF"

// consoleFontOff reports whether consoleFontOffEnv is set.
func consoleFontOff() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(consoleFontOffEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// consoleFontSourcePath is the bundled font beside the running binary, or an
// error naming what is missing: a build that shipped no font cannot install
// one.
func consoleFontSourcePath(assetsDir string) (string, error) {
	if strings.TrimSpace(assetsDir) == "" {
		return "", errors.New("console font: no assets directory")
	}
	path := filepath.Join(assetsDir, consoleFontDir, consoleFontFile)
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return "", fmt.Errorf("console font: %s is missing (the build's console-fonts asset)", path)
	}
	return path, nil
}

// InstallConsoleFont puts the bundled font where Windows keeps a user's own
// fonts and registers it: %LOCALAPPDATA%\Microsoft\Windows\Fonts, the user's
// Fonts key and a session-wide AddFontResourceEx. Nothing here needs an
// administrator.
//
// A console window builds its list of selectable fonts when it opens and
// never rebuilds it, so a font installed now is one a window that is already
// open cannot switch to (consoleFontFor reports that honestly); the next
// window has it. That is what the npm package's postinstall runs this for.
// changed reports whether anything was written.
func InstallConsoleFont(assetsDir string) (changed bool, err error) {
	src, err := consoleFontSourcePath(assetsDir)
	if err != nil {
		return false, err
	}
	local, err := os.UserCacheDir()
	if err != nil {
		return false, fmt.Errorf("console font: %w", err)
	}
	available := consoleFontHasGlyph(ConsoleFontFace, nerdFilterGlyph)
	dst, placed, err := placeConsoleFont(src, filepath.Join(local, "Microsoft", "Windows", "Fonts"))
	if err != nil {
		return false, err
	}
	registered, err := registerConsoleFont(dst)
	if err != nil {
		return placed, err
	}
	// A font Windows already has in its table is not added a second time.
	if placed || !available {
		if err := activateConsoleFont(dst); err != nil {
			return placed || registered, err
		}
	}
	return placed || registered, nil
}

// placeConsoleFont puts the font from src in fontDir under its own name and
// reports where it landed and whether anything was written: a copy that
// already holds the same bytes is left alone.
func placeConsoleFont(src, fontDir string) (dst string, changed bool, err error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", false, fmt.Errorf("console font: %w", err)
	}
	dst = filepath.Join(fontDir, consoleFontFile)
	same, err := consoleFontSameContents(dst, data)
	if err != nil {
		return "", false, fmt.Errorf("console font: %w", err)
	}
	if same {
		return dst, false, nil
	}
	if err := os.MkdirAll(fontDir, 0o755); err != nil {
		return "", false, fmt.Errorf("console font: %w", err)
	}
	err = os.WriteFile(dst, data, 0o644)
	if err == nil {
		return dst, true, nil
	}
	// A font that another process has loaded cannot be written over: an
	// upgraded copy then lands under a name carrying its digest, and the
	// registration moves to it.
	locked := filepath.Join(fontDir, consoleFontDigestName(data))
	if _, statErr := os.Stat(locked); statErr != nil {
		if err := os.WriteFile(locked, data, 0o644); err != nil {
			return "", false, fmt.Errorf("console font: %w", err)
		}
		return locked, true, nil
	}
	return locked, false, nil
}

// registerConsoleFont names dst as this user's in the Fonts key. changed
// reports whether the key said something else.
func registerConsoleFont(dst string) (changed bool, err error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, fmt.Errorf("console font: %w", err)
	}
	defer key.Close()
	valueName := ConsoleFontFace + " (TrueType)"
	fileName := filepath.Base(dst)
	if current, _, kerr := key.GetStringValue(valueName); kerr != nil || !consoleFontEqual(current, fileName) {
		if err := key.SetStringValue(valueName, fileName); err != nil {
			return false, fmt.Errorf("console font: %w", err)
		}
		changed = true
	}
	return changed, nil
}

// consoleFontSameContents reports whether path holds exactly data.
func consoleFontSameContents(path string, data []byte) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	sum := sha256.Sum256(data)
	return bytes.Equal(h.Sum(nil), sum[:]), nil
}

// consoleFontDigestName is consoleFontFile with the first eight hex digits of
// data's sha256 before the extension: the name of a copy that replaced one
// Windows would not let be overwritten.
func consoleFontDigestName(data []byte) string {
	sum := sha256.Sum256(data)
	ext := filepath.Ext(consoleFontFile)
	return strings.TrimSuffix(consoleFontFile, ext) + "-" + hex.EncodeToString(sum[:4]) + ext
}

// activateConsoleFont adds the font to this session's font table — what a new
// process in the session enumerates — and tells the windows already open that
// the fonts changed. The notice is posted, not sent: a sent broadcast waits
// on every top-level window in turn, and a terminal starting up has no time
// to spend on windows that are not its own.
func activateConsoleFont(path string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("console font: %w", err)
	}
	if n, _, err := procConsoleFontAddResource.Call(uintptr(unsafe.Pointer(ptr)), 0, 0); n == 0 {
		if err != syscall.Errno(0) {
			return fmt.Errorf("console font: AddFontResourceEx %s: %w", path, err)
		}
		return fmt.Errorf("console font: AddFontResourceEx %s added no font", path)
	}
	_, _, _ = procConsoleFontPostMessage.Call(uintptr(^uintptr(0)), wmFontChange, 0, 0)
	return nil
}

// consoleFontFor makes the console window behind out able to draw
// nerdFilterGlyph, and reports what it found.
//
// A classic window already on a font that has the glyph is left alone. One
// on a font without it — the stock NSimSun, Consolas, Lucida Console, every
// font Windows offers for a console — is switched to the bundled font (after
// installing it if that was still to do) at the cell height that keeps the
// text as tall, and the previous font comes back through Restore. A switch
// the console does not accept — a window that opened before the font was
// installed, or the mechanism switched off — is reported as classic and not
// ready rather than assumed to have worked. Any other terminal is left
// alone: nothing is installed, nothing is changed.
func consoleFontFor(out *os.File, assetsDir string) consoleFontState {
	if out == nil {
		return consoleFontState{}
	}
	fd := out.Fd()
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(fd), &mode); err != nil {
		return consoleFontState{}
	}
	if !consoleIsClassicWindow() {
		return consoleFontState{}
	}
	state := consoleFontState{classic: true}
	if consoleFontOff() {
		return state
	}
	current, ok := consoleCurrentFont(fd)
	if !ok {
		return state
	}
	if consoleFontHasGlyph(consoleFontName(current), nerdFilterGlyph) {
		state.ready = true
		return state
	}
	// A font an earlier run or the npm install put in place is Windows' already:
	// the asset is only read when there is a font to put in place.
	if !consoleFontHasGlyph(ConsoleFontFace, nerdFilterGlyph) {
		if _, err := InstallConsoleFont(assetsDir); err != nil {
			return state
		}
	}
	want := consoleFontInfoEx{
		size:   current.size,
		height: consoleFontScaledHeight(consoleFontName(current), ConsoleFontFace, current.height),
		family: current.family,
		weight: current.weight,
	}
	copy(want.faceName[:], windows.StringToUTF16(ConsoleFontFace))
	if err := consoleSetFont(fd, &want); err != nil {
		return state
	}
	now, ok := consoleCurrentFont(fd)
	if !ok || !consoleFontEqual(consoleFontName(now), ConsoleFontFace) || !consoleFontHasGlyph(ConsoleFontFace, nerdFilterGlyph) {
		// The console kept its font: put back what it reported, so a partial
		// change does not outlive this call.
		_ = consoleSetFont(fd, &current)
		return state
	}
	state.ready = true
	state.restore = func() { _ = consoleSetFont(fd, &current) }
	return state
}

// consoleIsClassicWindow reports whether this process's console is a window
// of its own. A pty host's pseudo console window is never shown.
func consoleIsClassicWindow() bool {
	hwnd, _, _ := procConsoleFontWindow.Call()
	return hwnd != 0 && windows.IsWindowVisible(windows.HWND(hwnd))
}

// consoleFontInfoEx is CONSOLE_FONT_INFOEX: the layout wincon.h describes.
type consoleFontInfoEx struct {
	size     uint32
	index    uint32
	width    int16
	height   int16
	family   uint32
	weight   uint32
	faceName [32]uint16
}

func consoleFontName(info consoleFontInfoEx) string {
	return windows.UTF16ToString(info.faceName[:])
}

// consoleFontEqual compares two names a font goes by the way the console does.
func consoleFontEqual(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// consoleCurrentFont is the font the screen buffer is drawn with.
func consoleCurrentFont(fd uintptr) (consoleFontInfoEx, bool) {
	info := consoleFontInfoEx{size: uint32(unsafe.Sizeof(consoleFontInfoEx{}))}
	ok, _, _ := procConsoleFontGet.Call(fd, 0, uintptr(unsafe.Pointer(&info)))
	return info, ok != 0
}

// consoleSetFont makes the screen buffer's font the one info describes. A
// console that cannot realize the font answers yes and keeps the one it had,
// which is why consoleFontFor reads the font back.
func consoleSetFont(fd uintptr, info *consoleFontInfoEx) error {
	info.size = uint32(unsafe.Sizeof(consoleFontInfoEx{}))
	ok, _, err := procConsoleFontSet.Call(fd, 0, uintptr(unsafe.Pointer(info)))
	if ok == 0 {
		if err != syscall.Errno(0) {
			return err
		}
		return errors.New("SetCurrentConsoleFontEx failed")
	}
	return nil
}

// consoleFontHasGlyph reports whether the font Windows selects for face has a
// glyph for text, by the font itself: no linked or fallback font counts, the
// same rule the console draws by.
func consoleFontHasGlyph(face, text string) bool {
	chars := utf16.Encode([]rune(text))
	if len(chars) != 1 {
		return false
	}
	return consoleWithFace(face, 16, func(hdc uintptr) bool {
		index := uint16(0xFFFF)
		_, _, _ = procConsoleFontGlyphIndices.Call(hdc, uintptr(unsafe.Pointer(&chars[0])), 1, uintptr(unsafe.Pointer(&index)), 1)
		return index != 0xFFFF
	})
}

// consoleFontScaledHeight is the cell height at which `to` draws text as tall
// as `from` does at height. The console sizes a font by its cell, and a font
// puts a different share of that cell into its lines' leading: the same
// height in a font with roomier lines is smaller text. Both are measured at
// one em and the height scaled by what each makes of it.
func consoleFontScaledHeight(from, to string, height int16) int16 {
	const smallest, largest = 5, 72 // the cell heights the console offers a TrueType font
	if height <= 0 {
		return height
	}
	fromLine, toLine := consoleFontLineHeightOf(from), consoleFontLineHeightOf(to)
	if fromLine <= 0 || toLine <= 0 {
		return height
	}
	scaled := (int(height)*toLine + fromLine/2) / fromLine
	if scaled < smallest || scaled > largest {
		return height
	}
	return int16(scaled)
}

// consoleFontLineHeightOf is consoleFontLineHeight, a variable so a test can
// hand consoleFontScaledHeight two fonts whose lines it decides itself.
var consoleFontLineHeightOf = consoleFontLineHeight

// consoleFontLineHeight is the line a font makes of a 1000-pixel em — the
// height of its cell, leading included — or 0 when GDI would not realize it.
func consoleFontLineHeight(face string) int {
	line := 0
	consoleWithFace(face, 1000, func(hdc uintptr) bool {
		metric := consoleTextMetric{}
		ok, _, _ := procConsoleFontTextMetrics.Call(hdc, uintptr(unsafe.Pointer(&metric)))
		if ok != 0 {
			line = int(metric.height) + int(metric.externalLeading)
		}
		return ok != 0
	})
	return line
}

// consoleTextMetric is TEXTMETRICW: the LONGs, the WCHARs and the BYTEs of
// wingdi.h in order, padded as the C layout is.
type consoleTextMetric struct {
	height, ascent, descent, internalLeading, externalLeading int32
	aveCharWidth, maxCharWidth, weight, overhang              int32
	digitizedAspectX, digitizedAspectY                        int32
	firstChar, lastChar, defaultChar, breakChar               uint16
	italic, underlined, struckOut, pitchAndFamily, charset    byte
}

// consoleWithFace selects face at the given em into a scratch DC and hands
// the DC to visit. A negative height is the em, and the charset is left to
// the font.
func consoleWithFace(face string, em int32, visit func(hdc uintptr) bool) bool {
	hdc, _, _ := procConsoleFontCreateDC.Call(0)
	if hdc == 0 {
		return false
	}
	defer procConsoleFontDeleteDC.Call(hdc)
	name, err := windows.UTF16PtrFromString(face)
	if err != nil {
		return false
	}
	hfont, _, _ := procConsoleFontCreate.Call(uintptr(-em), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(unsafe.Pointer(name)))
	if hfont == 0 {
		return false
	}
	previous, _, _ := procConsoleFontSelect.Call(hdc, hfont)
	seen := visit(hdc)
	_, _, _ = procConsoleFontSelect.Call(hdc, previous)
	_, _, _ = procConsoleFontDelete.Call(hfont)
	return seen
}

const wmFontChange = 0x001D

var (
	consoleFontKernel32         = windows.NewLazySystemDLL("kernel32.dll")
	consoleFontUser32           = windows.NewLazySystemDLL("user32.dll")
	consoleFontGdi32            = windows.NewLazySystemDLL("gdi32.dll")
	procConsoleFontWindow       = consoleFontKernel32.NewProc("GetConsoleWindow")
	procConsoleFontGet          = consoleFontKernel32.NewProc("GetCurrentConsoleFontEx")
	procConsoleFontSet          = consoleFontKernel32.NewProc("SetCurrentConsoleFontEx")
	procConsoleFontPostMessage  = consoleFontUser32.NewProc("PostMessageW")
	procConsoleFontAddResource  = consoleFontGdi32.NewProc("AddFontResourceExW")
	procConsoleFontCreateDC     = consoleFontGdi32.NewProc("CreateCompatibleDC")
	procConsoleFontCreate       = consoleFontGdi32.NewProc("CreateFontW")
	procConsoleFontSelect       = consoleFontGdi32.NewProc("SelectObject")
	procConsoleFontDelete       = consoleFontGdi32.NewProc("DeleteObject")
	procConsoleFontDeleteDC     = consoleFontGdi32.NewProc("DeleteDC")
	procConsoleFontGlyphIndices = consoleFontGdi32.NewProc("GetGlyphIndicesW")
	procConsoleFontTextMetrics  = consoleFontGdi32.NewProc("GetTextMetricsW")
)
