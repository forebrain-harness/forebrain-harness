package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/muesli/termenv"
)

// TestCompactProgressBarShowsItsPercentage pins the running card's bar: a
// bar of the width asked for, filled to the percentage, followed by the
// percentage itself; the sweep only recolours cells, it never moves text.
func TestCompactProgressBarShowsItsPercentage(t *testing.T) {
	for _, tc := range []struct {
		percent int
		label   string
	}{{0, "  0%"}, {42, " 42%"}, {99, " 99%"}} {
		got := stripAllANSI(renderCompactProgressBar(tc.percent, 0, 40))
		if strings.Count(got, "━") != 40 || !strings.HasSuffix(got, "  "+tc.label) {
			t.Fatalf("bar at %d%% = %q", tc.percent, got)
		}
		if other := stripAllANSI(renderCompactProgressBar(tc.percent, 7, 40)); other != got {
			t.Fatalf("the sweep moved text: %q vs %q", other, got)
		}
	}
	useANSI256ColorProfile(t)
	if renderCompactProgressBar(50, 0, 40) == renderCompactProgressBar(50, 3, 40) {
		t.Fatal("the fill has no sweep: consecutive ticks render identically")
	}
	if renderCompactProgressBar(0, 0, 40) != renderCompactProgressBar(0, 3, 40) {
		t.Fatal("an empty bar has nothing to sweep")
	}
	if got := compactProgressBarWidth(200); got != 64 {
		t.Fatalf("wide terminal bar = %d, want capped at 64", got)
	}
	if got := compactProgressBarWidth(20); got != 12 {
		t.Fatalf("narrow terminal bar = %d, want the 12-cell floor", got)
	}
}

func TestCompactFrameStartsAndStopsAnimationTicker(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameMemoryCompact, Title: compactTitleRunning, Summary: "summarizing 182.4k tokens", StepID: "compact-1", Progress: 37})

	r.mu.Lock()
	runningTicker := r.compactAnimationTicker
	painted := stripAllANSI(out.String())
	r.mu.Unlock()
	if runningTicker == nil {
		t.Fatal("compact animation ticker was not started")
	}
	if !strings.Contains(painted, "Compacting context") {
		t.Fatalf("running compact card was not painted:\n%s", painted)
	}
	// The header and the bar are two lines: the bar never shares a line with
	// the text.
	lines, _ := renderFrameLinesWithAgents(Frame{Kind: FrameMemoryCompact, Title: compactTitleRunning, Summary: "summarizing 182.4k tokens", StepID: "compact-1", Progress: 37}, 80, DiffThemeDark, 0)
	var header, bar string
	for _, line := range lines {
		line = stripAllANSI(line)
		if strings.Contains(line, compactTitleRunning) {
			header = line
		}
		if strings.Contains(line, "━━━━") {
			bar = line
		}
	}
	if header == "" || bar == "" || strings.Contains(header, "━") || strings.Contains(bar, compactTitleRunning) {
		t.Fatalf("running compact card must put the bar on its own line:\n%s", painted)
	}
	if !strings.Contains(header, "summarizing 182.4k tokens") || !strings.Contains(bar, " 37%") {
		t.Fatalf("header %q / bar %q", header, bar)
	}

	r.RenderFrame(Frame{Kind: FrameMemoryCompact, Title: compactTitleDone, StepID: "compact-1", Summary: "182.4k → 12.3k tokens (−93%) 14s", Final: true})
	r.mu.Lock()
	stoppedTicker := r.compactAnimationTicker
	r.mu.Unlock()
	if stoppedTicker != nil {
		t.Fatal("compact animation ticker was not stopped by the final frame")
	}
}

func assertHeaderTextANSIStyle(t *testing.T, line, text, color string, wantFaint bool) {
	t.Helper()
	textIndex := strings.Index(line, text)
	if textIndex < 0 {
		t.Fatalf("header missing text %q: %q", text, line)
	}
	styleStart := strings.LastIndex(line[:textIndex], "\x1b[")
	if styleStart < 0 {
		t.Fatalf("header text %q has no active ANSI style: %q", text, line)
	}
	styleEnd := strings.Index(line[styleStart:textIndex], "m")
	if styleEnd < 0 {
		t.Fatalf("header text %q has malformed ANSI style: %q", text, line)
	}
	sequence := line[styleStart : styleStart+styleEnd+1]
	codes := strings.TrimSuffix(strings.TrimPrefix(sequence, "\x1b["), "m")
	paddedCodes := ";" + codes + ";"
	if !strings.Contains(paddedCodes, ";38;5;"+color+";") {
		t.Fatalf("header text %q style = %q, want foreground color %s in header %q", text, sequence, color, line)
	}
	hasFaint := false
	for _, code := range strings.Split(codes, ";") {
		if code == "2" {
			hasFaint = true
			break
		}
	}
	if hasFaint != wantFaint {
		t.Fatalf("header text %q faint = %v, want %v (style %q, header %q)", text, hasFaint, wantFaint, sequence, line)
	}
}

// TestTermSizeFallbackPrefersLastGoodSize guards the intermittent half-width
// full-bleed rule bug: when term.GetSize transiently fails (e.g. EINTR during
// a rapid wheel-scroll repaint burst), termSizeWithFallback must fall back to
// the last successful size instead of the hardcoded 80x24. A collapse to 80 on
// a wider terminal renders the FrameUser card's border rule at width 80 while
// \x1b[K fills the row background to the true edge, drawing a half-width rule.
func TestTermSizeFallbackPrefersLastGoodSize(t *testing.T) {
	// Reset the package caches so this test is order-independent.
	lastGoodTermMu.Lock()
	lastGoodTermWidth, lastGoodTermHeight = 0, 0
	lastGoodTermMu.Unlock()
	defer func() {
		lastGoodTermMu.Lock()
		lastGoodTermWidth, lastGoodTermHeight = 0, 0
		lastGoodTermMu.Unlock()
	}()

	// Inject a successful size query result to seed the last-known-good cache.
	origGetSize := termGetSize
	termGetSize = func(fd int) (int, int, error) { return 160, 48, nil }
	defer func() { termGetSize = origGetSize }()

	if w, h, err := termSizeWithFallback(); err != nil || w != 160 || h != 48 {
		t.Fatalf("first termSizeWithFallback = (%d,%d,%v), want (160,48,nil)", w, h, err)
	}

	// Now simulate a transient failure: all fds return an error. The fallback
	// must return the last-known-good 160x48, NOT the hardcoded 80x24.
	termGetSize = func(fd int) (int, int, error) { return 0, 0, fmt.Errorf("simulated EINTR") }

	w, h, err := termSizeWithFallback()
	if err != nil {
		t.Fatalf("fallback after good read returned error: %v", err)
	}
	if w != 160 || h != 48 {
		t.Fatalf("fallback size = (%d,%d), want last-known-good (160,48); a collapse to 80x24 causes the half-width full-bleed rule bug", w, h)
	}
}

func TestRendererBannerDefaultsToForebrain(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.Banner(StartupInfo{Version: "v0.1.0", Directory: "~/workspace/forebrain"})
	got := stripANSI(out.String())
	// Without colour the mascot is drawn as its silhouette; its crown row —
	// one solid dome with its corners rounded off — is the same in every
	// profile.
	if !strings.Contains(got, "  ████████████████  ") {
		t.Fatalf("banner did not contain the mascot: %q", out.String())
	}
	for _, want := range []string{"Forebrain Harness", "v0.1.0", "~/workspace/forebrain", "/ commands", "@ mention", "esc interrupt", "ctrl+j newline"} {
		if !strings.Contains(got, want) {
			t.Fatalf("banner missing %q: %q", want, got)
		}
	}
	// The card keeps only the keys a first prompt needs; the rest live under
	// /help.
	for _, unwanted := range []string{"ctrl+c cancel", "ctrl+v paste image", "ctrl+l redraw", "cli-native ai coding platform"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("banner should not contain %q: %q", unwanted, got)
		}
	}
}

func TestRendererBannerKeepsFullWorkingDirectory(t *testing.T) {
	dir := "/workspace/very/long/path/that/exceeds/the/old/banner/directory/length/limit/project"
	for _, width := range []int{120, 80, 50, 24} {
		lines := forebrainBannerLines("v0.1.0", dir, width)
		// A path wider than the text column wraps at its separators; with the
		// frame, mascot and padding dropped, the pieces rejoin to the path.
		var text strings.Builder
		for _, line := range lines {
			for _, r := range stripANSI(line) {
				if r > ' ' && r < 0x7f {
					text.WriteRune(r)
				}
			}
			if w := displayLineWidth(line); w > width {
				t.Fatalf("width %d: banner line is %d columns wide: %q", width, w, stripANSI(line))
			}
		}
		if !strings.Contains(text.String(), dir) {
			t.Fatalf("width %d: banner truncated working directory: %q", width, stripANSI(strings.Join(lines, "\n")))
		}
	}
}

// TestForebrainBannerWrapsLongVersion keeps a development build's
// pseudo-version inside the card: on a text column too narrow for it, even on
// a line of its own, it wraps at its separators instead of running through the
// frame.
func TestForebrainBannerWrapsLongVersion(t *testing.T) {
	version := "v0.1.2-0.20261005142755-936df40fba17+dirty"
	for _, width := range []int{200, 120, 80 - viewportRightPadding, 50, 24} {
		lines := forebrainBannerLines(version, "~/proj", width)
		var text strings.Builder
		for _, line := range lines {
			if w := displayLineWidth(line); w > width {
				t.Fatalf("width %d: banner line is %d columns wide: %q", width, w, stripANSI(line))
			}
			for _, r := range stripANSI(line) {
				if r > ' ' && r < 0x7f {
					text.WriteRune(r)
				}
			}
		}
		if !strings.Contains(text.String(), version) {
			t.Fatalf("width %d: banner lost part of the version: %q", width, stripANSI(strings.Join(lines, "\n")))
		}
	}
}

// TestForebrainMascotIsTheApprovedDesign pins the mascot to the design the
// owner approved for the startup card (docs/design/STARTUP_CARD.html): 10×6
// pixels — 20 columns by 6 rows — with a rounded crown, a one-pixel harness
// node, 2x2 eyes with their shine, a small smile and two feet. It supersedes
// the 14×8 grid of docs/plan/MASCOT_COMPACT_GRID_PLAN.md. It guards the bug
// where the grid was coarsened to dodge a rendering seam and the face lost
// that detail: a rendering problem is fixed in forebrainMascotRows, never by
// redrawing the mascot, and changing the grid needs the owner's sign-off.
func TestForebrainMascotIsTheApprovedDesign(t *testing.T) {
	approved := []string{
		".FFFFFFFF.",
		"FFFFAAFFFF",
		"FFWPFFWPFF",
		"FFPPFFPPFF",
		".FFFPPFFF.",
		"..FF..FF..",
	}
	if len(forebrainMascot) != len(approved) {
		t.Fatalf("mascot grid has %d rows, the approved design has %d", len(forebrainMascot), len(approved))
	}
	if len(forebrainMascot[0]) != 10 {
		t.Fatalf("mascot grid is %d pixels wide, the approved design is 10", len(forebrainMascot[0]))
	}
	if forebrainMascotWidth != 20 {
		t.Fatalf("mascot is %d columns wide, the approved design is 20 (10 pixels x %d)", forebrainMascotWidth, forebrainMascotPixelCols)
	}
	for y, row := range forebrainMascot {
		if row != approved[y] {
			t.Fatalf("mascot grid row %d is %q, the approved design has %q", y, row, approved[y])
		}
		for x := 0; x < len(row); x++ {
			if row[x] == '.' {
				continue
			}
			if _, ok := forebrainMascotPalette[row[x]]; !ok {
				t.Fatalf("grid row %d column %d uses %q, which has no palette entry", y, x, string(row[x]))
			}
		}
	}
}

// TestForebrainMascotPaletteIsExactXterm256 keeps the palette on exact
// xterm-256 entries so a 256-colour terminal shows the same colour a
// true-colour one does instead of a nearest-match quantisation.
func TestForebrainMascotPaletteIsExactXterm256(t *testing.T) {
	for letter, c := range forebrainMascotPalette {
		hex := string(c)
		if got := termenv.ConvertToRGB(termenv.ANSI256.Color(hex)).Hex(); got != hex {
			t.Fatalf("palette colour %q (%s) quantises to %s under xterm-256", string(letter), hex, got)
		}
	}
}

// bannerSGRBefore returns the SGR sequence that opens the first occurrence of
// text in a rendered card line, or "" when the text carries no style.
func bannerSGRBefore(line, text string) string {
	i := strings.Index(line, text)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(line[:i], "\x1b[")
	if start < 0 || !strings.HasSuffix(line[start:i], "m") {
		return ""
	}
	return line[start:i]
}

// bannerRoleSGR renders the startup card once and reports the SGR sequence
// each named role is painted with: the frame ("border"), the rule under the
// product name ("rule"), the product name ("title"), the version ("version"),
// the workspace path ("path"), the shortcut key ("key") and its label
// ("label").
func bannerRoleSGR(t *testing.T) map[string]string {
	t.Helper()
	lines := forebrainBannerLines("v0.1.0", "~/workspace/forebrain", 120)
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = stripANSI(line)
	}
	nameRow := -1
	for i, line := range plain {
		if strings.Contains(line, bannerProductName) {
			nameRow = i
		}
	}
	if nameRow < 0 || nameRow+4 >= len(lines) {
		t.Fatalf("could not find the card's rows in %q", plain)
	}
	return map[string]string{
		"border":  bannerSGRBefore(lines[1], "╭"),
		"rule":    bannerSGRBefore(lines[nameRow+1], bannerFrameH),
		"title":   bannerSGRBefore(lines[nameRow], bannerProductName),
		"version": bannerSGRBefore(lines[nameRow], "v0.1.0"),
		"path":    bannerSGRBefore(lines[nameRow+2], "~/workspace/forebrain"),
		"key":     bannerSGRBefore(lines[nameRow+4], "/"),
		"label":   bannerSGRBefore(lines[nameRow+4], "commands"),
	}
}

// TestForebrainBannerPaletteIsTheDesignSheet pins the startup card's colours
// to docs/design/STARTUP_CARD.html in every colour profile. The true-colour
// values are the sheet's own hexes. The 256-colour values are xterm-256
// entries, given as the palette index itself: a 256-colour terminal quantises
// a plain hex, which is how the frame turned grey and the shortcut keys
// stopped matching the title. The title and the keys share one colour by
// design, so they must render byte-identically.
func TestForebrainBannerPaletteIsTheDesignSheet(t *testing.T) {
	previous := lipgloss.ColorProfile()
	previousDark := lipgloss.HasDarkBackground()
	t.Cleanup(func() {
		lipgloss.SetColorProfile(previous)
		lipgloss.SetHasDarkBackground(previousDark)
	})

	scenarios := []struct {
		name    string
		profile termenv.Profile
		dark    bool
		want    map[string]string
	}{
		{
			name:    "truecolour dark",
			profile: termenv.TrueColor,
			dark:    true,
			want: map[string]string{
				"border":  "\x1b[38;2;52;80;105m",     // #35506a
				"title":   "\x1b[1;38;2;135;195;234m", // #87c3ea
				"version": "\x1b[38;2;125;147;166m",   // #7d93a6
				"path":    "\x1b[38;2;207;217;226m",   // #cfd9e2
			},
		},
		{
			name:    "256-colour dark",
			profile: termenv.ANSI256,
			dark:    true,
			want: map[string]string{
				"border":  "\x1b[38;5;60m",    // xterm 60, the sheet's quantisation note
				"title":   "\x1b[1;38;5;117m", // xterm 117, nearest #87c3ea
				"version": "\x1b[38;5;67m",    // xterm 67, nearest #7d93a6
				"path":    "\x1b[38;5;188m",   // xterm 188, nearest #cfd9e2
			},
		},
		{
			name:    "truecolour light",
			profile: termenv.TrueColor,
			dark:    false,
			want: map[string]string{
				"border":  "\x1b[38;2;183;198;211m",  // #b7c6d4
				"title":   "\x1b[1;38;2;13;110;156m", // #0d6e9c
				"version": "\x1b[38;2;111;131;147m",  // #6f8494
				"path":    "\x1b[38;2;60;71;80m",     // #3d4750, the sheet's --ink-2
			},
		},
		{
			name:    "256-colour light",
			profile: termenv.ANSI256,
			dark:    false,
			want: map[string]string{
				"border":  "\x1b[38;5;251m",  // xterm 251, nearest #b7c6d4
				"title":   "\x1b[1;38;5;24m", // xterm 24, nearest #0d6e9c
				"version": "\x1b[38;5;67m",   // xterm 67, nearest #6f8494
				"path":    "\x1b[38;5;238m",  // xterm 238, nearest #3d4750
			},
		},
	}

	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			lipgloss.SetColorProfile(tc.profile)
			lipgloss.SetHasDarkBackground(tc.dark)
			got := bannerRoleSGR(t)
			for role, want := range tc.want {
				if got[role] != want {
					t.Errorf("%s: the %s is %q, want %q", tc.name, role, got[role], want)
				}
			}
			if got["rule"] != got["border"] {
				t.Errorf("%s: the rule under the name is %q, the frame is %q; the sheet draws both in one colour", tc.name, got["rule"], got["border"])
			}
			if got["key"] != got["title"] {
				t.Errorf("%s: the shortcut keys are %q, the title is %q; the sheet gives both the same blue", tc.name, got["key"], got["title"])
			}
			if got["label"] != got["version"] {
				t.Errorf("%s: the shortcut labels are %q, the version is %q; the sheet draws both in one colour", tc.name, got["label"], got["version"])
			}
			roles := []string{"border", "title", "version", "path"}
			for i := range roles {
				for j := i + 1; j < len(roles); j++ {
					if got[roles[i]] == got[roles[j]] {
						t.Errorf("%s: the %s and the %s share one colour (%q); the four roles must stay apart", tc.name, roles[i], roles[j], got[roles[i]])
					}
				}
			}
		})
	}
}

// TestForebrainMascotPaintsBodyAsBackground pins the drawing rule that keeps
// the mascot free of seams: one pixel row per terminal row, each pixel a run
// of forebrainMascotPixelCols spaces painted with a single background colour,
// and no glyph anywhere. A block glyph is a font shape; macOS Terminal rounds
// its cell up past it at common sizes, and the uncovered remainder shows
// through as a line.
func TestForebrainMascotPaintsBodyAsBackground(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	rows := forebrainMascotRows()
	if len(rows) != len(forebrainMascot) {
		t.Fatalf("mascot renders as %d terminal rows, want one per pixel row (%d)", len(rows), len(forebrainMascot))
	}
	for i, row := range rows {
		if w := displayLineWidth(row); w != forebrainMascotWidth {
			t.Fatalf("mascot row %d is %d columns wide, want %d", i, w, forebrainMascotWidth)
		}
		for _, r := range stripANSI(row) {
			if r != ' ' {
				t.Fatalf("mascot row %d contains %q after stripping colour; every cell must be a plain space, never a glyph", i, string(r))
			}
		}
	}
	pixel := strings.Repeat(" ", forebrainMascotPixelCols)
	if !strings.Contains(rows[0], "\x1b[48;5;74m"+pixel+"\x1b[0m") {
		t.Fatalf("mascot crown row does not paint the body as a background colour: %q", rows[0])
	}
	eyeRow := -1
	for y, line := range forebrainMascot {
		if strings.IndexByte(line, 'W') >= 0 {
			eyeRow = y
			break
		}
	}
	if eyeRow < 0 || !strings.Contains(rows[eyeRow], "\x1b[48;5;231m"+pixel+"\x1b[0m") {
		t.Fatalf("mascot eye row does not paint the eye shine: %d", eyeRow)
	}
	run := regexp.MustCompile("\x1b\\[([0-9;]*)m([^\x1b]*)\x1b\\[0m")
	for i, row := range rows {
		for _, m := range run.FindAllStringSubmatch(row, -1) {
			params, cells := m[1], m[2]
			if cells != pixel {
				t.Fatalf("mascot row %d paints %q; a pixel must be %d plain spaces", i, cells, forebrainMascotPixelCols)
			}
			if !strings.HasPrefix(params, "48;5;") {
				t.Fatalf("mascot row %d paints a pixel with %q; a pixel must carry only a background colour", i, params)
			}
		}
	}
}

// TestForebrainBannerWidthFollowsPath pins the card's width rule: at least
// bannerMinWidth columns, growing with the path, capped only by the terminal.
func TestForebrainBannerWidthFollowsPath(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	longDir := "/workspace/very/long/path/that/exceeds/the/old/banner/directory/length/limit/project"
	chrome := 2*(1+bannerPadding) + forebrainMascotWidth + bannerGutter
	cardWidth := func(width int, dir string) int {
		t.Helper()
		lines := forebrainBannerLines("v0.1.0", dir, width)
		if len(lines) < 2 {
			t.Fatalf("width %d, dir %q: banner has %d lines", width, dir, len(lines))
		}
		return displayLineWidth(lines[1])
	}
	// With the mascot, the shortest text — the two shortcut columns — leaves
	// the card under the floor, so the floor holds it at bannerMinWidth.
	if natural := chrome + 2*bannerShortcutItemWidth() + bannerGutter + 1; natural >= bannerMinWidth {
		t.Fatalf("chrome %d + shortcut columns = %d; the shortest card should sit under the %d-column floor", chrome, natural, bannerMinWidth)
	}
	if w := cardWidth(200, "~/proj"); w != bannerMinWidth {
		t.Fatalf("width 200, ~/proj: card is %d columns wide, want the %d-column floor", w, bannerMinWidth)
	}
	// An 80-column terminal paints the transcript at 78 columns; the card
	// fills that width and still carries the mascot.
	if w := cardWidth(80-viewportRightPadding, "~/proj"); w != 80-viewportRightPadding {
		t.Fatalf("width %d, ~/proj: card is %d columns wide, want the full width", 80-viewportRightPadding, w)
	}
	if w := cardWidth(200, longDir); w != chrome+displayLineWidth(longDir) {
		t.Fatalf("width 200, long path: card is %d columns wide, want chrome %d + path %d", w, chrome, displayLineWidth(longDir))
	}
	onOneLine := false
	for _, line := range forebrainBannerLines("v0.1.0", longDir, 200) {
		if strings.Contains(stripANSI(line), longDir) {
			onOneLine = true
		}
	}
	if !onOneLine {
		t.Fatalf("width 200: the long path should fit on one line")
	}
	if w := cardWidth(90, longDir); w != 90 {
		t.Fatalf("width 90, long path: card is %d columns wide, want the terminal width", w)
	}
	for _, line := range forebrainBannerLines("v0.1.0", longDir, 90) {
		if strings.Contains(stripANSI(line), longDir) {
			t.Fatalf("width 90: the long path should wrap at its separators, not be squeezed or truncated")
		}
	}
	if w := cardWidth(70, "~/proj"); w != 70 {
		t.Fatalf("width 70, ~/proj: card is %d columns wide; a terminal narrower than the floor still caps the card", w)
	}
}

// TestForebrainBannerCentresMascotOnText pins the vertical centring rule:
// mascot and text column are each centred on the card, and whenever the
// height difference is odd the mascot sinks half a row so the text never
// sits low — whichever of the two is taller.
func TestForebrainBannerCentresMascotOnText(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	longDir := "/workspace/very/long/path/that/exceeds/the/old/banner/directory/length/limit/project"
	// Below its minimum width the card drops the mascot.
	for _, line := range forebrainBannerLines("v0.1.0", "~/workspace/forebrain", bannerMascotMinWidth-1) {
		if strings.ContainsRune(stripANSI(line), '█') {
			t.Fatalf("width %d: the card should drop the mascot below %d columns: %q", bannerMascotMinWidth-1, bannerMascotMinWidth, stripANSI(line))
		}
	}
	// A path that wraps into many pieces makes the text column taller than
	// the mascot on a narrow card; at 120 columns the long path leaves the
	// text an odd number of rows shorter than it.
	tallDir := strings.Repeat("/abcdefghijklmnopqrstuvwxyz0123", 10)
	for _, width := range []int{200, 120, 90, bannerMascotMinWidth} {
		for _, dir := range []string{"~/workspace/forebrain", longDir, tallDir} {
			lines := forebrainBannerLines("v0.1.0", dir, width)
			textTop, textBottom, artTop, artBottom := -1, -1, -1, -1
			for i, line := range lines {
				plain := stripANSI(line)
				if textTop < 0 && strings.Contains(plain, "Forebrain Harness") {
					textTop = i
				}
				if strings.Contains(plain, "ctrl+j") {
					textBottom = i
				}
				if strings.ContainsAny(plain, "█▀▄") {
					if artTop < 0 {
						artTop = i
					}
					artBottom = i
				}
			}
			if textTop < 0 || textBottom < 0 || artTop < 0 || artBottom < 0 {
				t.Fatalf("width %d, dir %q: could not locate the blocks (text %d..%d, mascot %d..%d)", width, dir, textTop, textBottom, artTop, artBottom)
			}
			if artBottom-artTop+1 != len(forebrainMascot) {
				t.Fatalf("width %d, dir %q: mascot spans %d rows, want %d", width, dir, artBottom-artTop+1, len(forebrainMascot))
			}
			// Twice the distance between the two centre lines, in rows;
			// positive when the mascot sits lower.
			d := (artTop + artBottom) - (textTop + textBottom)
			if d != 0 && d != 1 {
				t.Fatalf("width %d, dir %q: mascot rows %d..%d, text rows %d..%d; the centres must coincide or the mascot sink half a row", width, dir, artTop, artBottom, textTop, textBottom)
			}
			if width == 200 && dir != tallDir && d != 0 {
				t.Fatalf("width 200, dir %q: with the path on one line the centre lines must coincide (mascot rows %d..%d, text rows %d..%d)", dir, artTop, artBottom, textTop, textBottom)
			}
			if width == bannerMascotMinWidth && dir == tallDir && textBottom-textTop+1 <= len(forebrainMascot) {
				t.Fatalf("width %d: the wrapped path should make the text taller than the mascot (text rows %d..%d)", width, textTop, textBottom)
			}
		}
	}
}

// TestForebrainBannerFrameIsDashed pins the startup card's frame to the
// dashed design the owner approved (docs/design/STARTUP_CARD.html): the top
// and bottom edges use U+2504, the sides use U+2506, and the rule under the
// product name is the same dash as the frame. Solid ─/│ anywhere in the card
// is the bug this guards.
func TestForebrainBannerFrameIsDashed(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	if bannerFrameH != "┄" || bannerFrameV != "┆" {
		t.Fatalf("the frame glyphs are %q/%q, the approved design is U+2504/U+2506 (┄/┆)", bannerFrameH, bannerFrameV)
	}
	lines := forebrainBannerLines("v0.1.0", "~/workspace/forebrain", 120)
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = stripANSI(line)
	}
	if len(plain) < 5 {
		t.Fatalf("banner has %d lines, want the framed card: %q", len(plain), plain)
	}
	top, bottom := plain[1], plain[len(plain)-1]
	if !strings.HasPrefix(top, "╭┄") || !strings.HasSuffix(top, "┄╮") {
		t.Fatalf("the top edge is not dashed: %q", top)
	}
	if !strings.HasPrefix(bottom, "╰┄") || !strings.HasSuffix(bottom, "┄╯") {
		t.Fatalf("the bottom edge is not dashed: %q", bottom)
	}
	cardW := displayLineWidth(top)
	textW := cardW - (2*(1+bannerPadding) + forebrainMascotWidth + bannerGutter)
	nameRow := -1
	for i, line := range plain[2 : len(plain)-1] {
		if !strings.HasPrefix(line, "┆") || !strings.HasSuffix(line, "┆") {
			t.Fatalf("row %d is not closed by the dashed sides: %q", i+2, line)
		}
		if strings.Contains(line, bannerProductName) {
			nameRow = i + 2
		}
	}
	if nameRow < 0 || nameRow+1 >= len(plain)-1 {
		t.Fatalf("could not find the rule under the product name (%d lines): %q", len(plain), plain)
	}
	rule := []rune(plain[nameRow+1])
	rule = rule[1+bannerPadding : len(rule)-1-bannerPadding]
	if got := string(rule[len(rule)-textW:]); got != strings.Repeat("┄", textW) {
		t.Fatalf("the rule under the name is not dashed across the %d-column text width: %q", textW, got)
	}
	for i, line := range plain {
		if strings.ContainsAny(line, "│─") {
			t.Fatalf("card line %d still uses a solid frame glyph: %q", i, line)
		}
	}
}

// TestForebrainBannerKeepsMascotAtFiftyEight pins the mascot's width floor:
// 58 columns is the narrowest card with room for the 20-column mascot and a
// 29-column text column, so a 60-column window still shows the mascot, and
// one column less drops it.
func TestForebrainBannerKeepsMascotAtFiftyEight(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	hasMascot := func(lines []string) bool {
		for _, line := range lines {
			if strings.ContainsRune(stripANSI(line), '█') {
				return true
			}
		}
		return false
	}
	for _, width := range []int{bannerMascotMinWidth, 59, 66, 78} {
		lines := forebrainBannerLines("v0.1.0", "~/workspace/forebrain", width)
		if !hasMascot(lines) {
			t.Fatalf("width %d: the card keeps the mascot at or above %d columns: %q", width, bannerMascotMinWidth, stripANSI(strings.Join(lines, "\n")))
		}
		for _, line := range lines {
			if w := displayLineWidth(line); w > width {
				t.Fatalf("width %d: banner line is %d columns wide: %q", width, w, stripANSI(line))
			}
		}
	}
	for _, width := range []int{24, 50, bannerMascotMinWidth - 1} {
		if hasMascot(forebrainBannerLines("v0.1.0", "~/workspace/forebrain", width)) {
			t.Fatalf("width %d: the card drops the mascot below %d columns", width, bannerMascotMinWidth)
		}
	}
}

func TestThinkingDisplayLinesFinalShowsAllLinesWithoutCap(t *testing.T) {
	body := strings.Join([]string{
		"line 01 has enough words to wrap",
		"line 02 has enough words to wrap",
		"line 03 has enough words to wrap",
		"line 04 has enough words to wrap",
		"line 05 has enough words to wrap",
		"line 06 has enough words to wrap",
		"line 07 has enough words to wrap",
		"line 08 has enough words to wrap",
		"line 09 has enough words to wrap",
		"line 10 has enough words to wrap",
		"line 11 has enough words to wrap",
		"line 12 has enough words to wrap",
	}, "\n")
	lines := thinkingDisplayLinesWithWidth(Frame{
		Kind:    FrameThinking,
		Content: body,
		Final:   true,
	}, 36)
	plain := strings.Join(lines, "\n")
	if len(lines) != 25 {
		t.Fatalf("expected 24 content lines + blank (wraps with contentRightMargin), got %d: %#v", len(lines), lines)
	}
	if !strings.HasPrefix(stripANSI(lines[0]), "▸ ") {
		t.Fatalf("first thinking line should use triangle prefix, got %#v", lines)
	}
	if strings.Contains(plain, "Thinking") {
		t.Fatalf("thinking header should not be rendered, got %#v", lines)
	}
	stripped := stripANSI(plain)
	if !strings.Contains(stripped, "line 11 has enough") || !strings.Contains(stripped, "words") || !strings.Contains(stripped, "to wrap") || !strings.Contains(stripped, "line 12 has enough") {
		t.Fatalf("final thinking should show all lines, got %#v", lines)
	}
	if strings.Contains(plain, "lines (click to expand)") {
		t.Fatalf("final thinking should not truncate, got %#v", lines)
	}
}

func TestThinkingDisplayLinesFinalShowsAllLines(t *testing.T) {
	body := strings.Join([]string{
		"line 01",
		"line 02",
		"line 03",
		"line 04",
		"line 05",
		"line 06",
		"line 07",
		"line 08",
		"line 09",
		"line 10",
	}, "\n")
	lines := thinkingDisplayLinesWithWidth(Frame{
		Kind:    FrameThinking,
		Content: body,
		Final:   true,
	}, 80)
	plain := strings.Join(lines, "\n")
	if len(lines) != 11 {
		t.Fatalf("expected 10 preview lines + blank line, got %d: %#v", len(lines), lines)
	}
	if !strings.HasPrefix(stripANSI(lines[0]), "▸ ") {
		t.Fatalf("first thinking line should use triangle prefix, got %#v", lines)
	}
	if strings.Contains(plain, "Thinking") {
		t.Fatalf("thinking header should not be rendered, got %#v", lines)
	}
	if !strings.Contains(plain, "line 01") || !strings.Contains(plain, "line 10") {
		t.Fatalf("expected full ten-line reasoning preview, got %#v", lines)
	}
	if strings.Contains(plain, "lines (click to expand)") {
		t.Fatalf("ten-line reasoning preview should not be truncated, got %#v", lines)
	}
}

// TestRendererThinkingTokenDeltasDoNotFragmentLines reproduces the bug where
// token-level reasoning deltas ("The", "user", "is", ...) each landed on their
// own line. The reducer accumulates deltas; append-only streaming advances the
// cursor forward on the same line so all words share one line on screen.
func TestRendererFinalAssistantWrapsLongLinesWithinPadding(t *testing.T) {
	setForcedTermSize(60, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	longWord := strings.Repeat("word ", 40)
	longCode := strings.Repeat("x", 120)
	r.RenderFrame(Frame{
		Kind:    FrameAssistant,
		Content: "A long paragraph: " + longWord + "\n\n```\n" + longCode + "\n```\n\n### " + longWord,
		Final:   true,
	})
	// Markdown wraps to termWidth-2-1=57, then renderAssistant prepends a
	// 2-col bullet/continuation prefix, so the widest rendered line is 59 —
	// one column short of the 60-col terminal, i.e. the right padding holds.
	const cap = 60 - 1
	for _, line := range strings.Split(stripANSI(out.String()), "\n") {
		if w := lipgloss.Width(line); w > cap {
			t.Fatalf("rendered line exceeds content width and runs into terminal autowrap: width=%d cap=%d line=%q", w, cap, line)
		}
	}
}

func TestRendererFinalAssistantAlignsCJKMarkdownTable(t *testing.T) {
	rendered := renderAssistantMarkdown(`📋 实施计划摘要（4 阶段，约 10 周）

| 阶段                           | 目标                    | 覆盖提升      |
|--------------------------------|-------------------------|---------------|
| P1 快速赢利 (Week 1-2)   | 补齐 7 个 0% 包 → 60%+ | 62.3% → ~67% |
| P2 补齐低洼区 (Week 3-4) | 6 个 <30% 包 → 80%+    | ~67% → ~78%  |
| P3 攻坚中间带 (Week 5-7) | 20 个 30-60% 包 → 90%+ | ~78% → ~93%  |
| P4 冲刺 100% (Week 8-10) | 38 个 60-89% 包 → 100% | ~93% → 100%  |`)
	assertMarkdownTableColumnsAligned(t, rendered)
}

func TestRendererFinalAssistantCJKMarkdownTableAvoidsTerminalAutowrap(t *testing.T) {
	setForcedTermSize(70, 0)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.RenderFrame(Frame{
		Kind: FrameAssistant,
		Content: `📋 实施计划摘要（4 阶段，约 10 周）

| 阶段                           | 目标                    | 覆盖提升      |
|--------------------------------|-------------------------|---------------|
| P1 快速赢利 (Week 1-2)   | 补齐 7 个 0% 包 → 60%+ | 62.3% → ~67% |
| P2 补齐低洼区 (Week 3-4) | 6 个 <30% 包 → 80%+    | ~67% → ~78%  |
| P3 攻坚中间带 (Week 5-7) | 20 个 30-60% 包 → 90%+ | ~78% → ~93%  |
| P4 冲刺 100% (Week 8-10) | 38 个 60-89% 包 → 100% | ~93% → 100%  |`,
		Final: true,
	})
	for _, line := range strings.Split(stripANSI(out.String()), "\n") {
		if !strings.Contains(line, "|") {
			continue
		}
		if width := lipgloss.Width(line); width >= forcedTermWidth {
			t.Fatalf("rendered table line can trigger terminal autowrap: width=%d term=%d line=%q output=%q", width, forcedTermWidth, line, stripANSI(out.String()))
		}
	}
}

// TestRendererFinalAssistantAlignsAmbiguousWidthMarkdownTable renders a table
// whose cells hold East Asian Ambiguous runes (☆, ♥) next to genuinely wide
// ones. The renderer pads such a table in the one width model it declares, so
// the pipes line up in the cells the terminal actually draws — including under
// a Chinese locale, where padding them as two cells each used to shear every
// column to the right of them.
func TestRendererFinalAssistantAlignsAmbiguousWidthMarkdownTable(t *testing.T) {
	rendered := renderAssistantMarkdown(`| 符号 | 说明 |
|------|------|
| ☆ | 星级 |
| ♥ | 红心 |`)
	assertMarkdownTableColumnsAligned(t, rendered)
}

func TestRendererFinalAssistantAlignsStyledMarkdownTableCells(t *testing.T) {
	rendered := renderAssistantMarkdown(`| 包 | 状态 |
|----|------|
| internal/filert | **红色** |
| internal/slashfmt | ` + "`9.0%`" + ` |`)
	assertMarkdownTableColumnsAligned(t, rendered)
}

// markdownCodeFixture is a fenced block whose lines carry no digits of their
// own, so any digit in front of a code row can only be a line-number gutter.
// Twelve lines is past the point where a gutter would widen to two columns.
var markdownCodeWords = []string{
	"alpha", "bravo", "charlie", "delta", "echo", "foxtrot",
	"golf", "hotel", "india", "juliett", "kilo", "lima",
}

func markdownCodeFixture() string {
	var sb strings.Builder
	sb.WriteString("Intro paragraph.\n\n```go\n")
	for _, word := range markdownCodeWords {
		fmt.Fprintf(&sb, "%s := compute()\n", word)
	}
	sb.WriteString("```\n")
	return sb.String()
}

func TestRendererSkillReadCardUsesDedicatedHeaderAndProjectRelativeSource(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(project, "cmd", "forebrain")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	// The launch directory is the project root (R2): the enclosing .git at
	// project is not walked up to, so the root the skill path shortens
	// against is nested, the renderer's cached cwd.
	projectRoot := nested
	skillPath := filepath.Join(projectRoot, ".forebrain", "skills", "review", "SKILL.md")
	// The completed card carries exactly the shared semantic body the runtime
	// persisted for this read — never the file preview it replaced.
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "read-skill-1", ToolName: "read_file",
		Category: "skill", SkillName: "review", SkillPath: skillPath, Origin: "llm-read",
		Duration: 50 * time.Millisecond,
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	var out bytes.Buffer
	r := NewRenderer(&out, &out).WithWorkingDir(nested)
	r.renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "read_file",
		Content:  body,
		Final:    true,
		Duration: 1200 * time.Millisecond,
		ToolMeta: tool.BuildToolMeta(evt),
	}, "tool", "214")
	plain := stripANSI(out.String())
	compact := strings.Join(strings.Fields(plain), "")
	for _, want := range []string{"●Skillreview1.2s", "└Loadedfrom" + filepath.Join(".forebrain", "skills", "review", "SKILL.md")} {
		if !strings.Contains(compact, want) {
			t.Fatalf("skill card missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{"Read ", "body that must stay hidden", "1|"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("skill card contains %q:\n%s", unwanted, plain)
		}
	}
}

func TestRendererSkillReadCardKeepsExternalSourceAbsolute(t *testing.T) {
	project := t.TempDir()
	externalRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(externalRoot, "skills", "review", "SKILL.md")
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "read-skill-2", ToolName: "read_file",
		Category: "skill", SkillName: "review", SkillPath: external, Origin: "llm-read",
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	var out bytes.Buffer
	r := NewRenderer(&out, &out).WithWorkingDir(project)
	r.renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "read_file",
		Content:  body,
		Final:    true,
		ToolMeta: tool.BuildToolMeta(evt),
	}, "tool", "214")
	plain := stripANSI(out.String())
	if !strings.Contains(strings.Join(strings.Fields(plain), ""), "Loadedfrom"+external) {
		t.Fatalf("external skill path was shortened:\n%s", plain)
	}
}

func TestRendererFailedSkillReadUsesErrorMarkerColorAndBody(t *testing.T) {
	rawErr := "open /skills/review/SKILL.md: no such file or directory"
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "read-skill-3", ToolName: "read_file",
		Category: "skill", SkillName: "review", SkillPath: "/skills/review/SKILL.md",
		Origin: "llm-read", Error: rawErr,
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	var out bytes.Buffer
	r := NewRenderer(&out, &out).WithWorkingDir(t.TempDir())
	r.renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "read_file",
		Content:  body,
		Final:    true,
		ToolMeta: tool.BuildToolMeta(evt),
	}, "tool", "214")
	plain := stripANSI(out.String())
	compact := strings.Join(strings.Fields(plain), "")
	if !strings.Contains(compact, "✗Skillreview") {
		t.Fatalf("failed skill card lost its ✗ header:\n%s", plain)
	}
	if !strings.Contains(compact, "└Failedtoloadfrom/skills/review/SKILL.md") {
		t.Fatalf("failed skill card must name the source:\n%s", plain)
	}
	if !strings.Contains(compact, strings.Join(strings.Fields(rawErr), "")) {
		t.Fatalf("failed skill card must carry the raw error verbatim:\n%s", plain)
	}
	for _, unwanted := range []string{"● Skill review", "Read "} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("failed skill card contains %q:\n%s", unwanted, plain)
		}
	}
	if got := toolHeaderColor(Frame{Kind: FrameTool, ToolMeta: tool.ToolMeta{Status: "failed", Category: "skill"}}); got != "203" {
		t.Fatalf("failed skill color = %q, want error color 203", got)
	}
}

// renderExplicitSkillStepCard drives the exact projection seam the live TUI and
// the resume replay share: a tool StepEvent goes through tool.BuildToolMeta and
// its card facts before a Frame is ever drawn. Building the frame here keeps
// the explicit-path assertions honest about what the producer sent.
func renderExplicitSkillStepCard(t *testing.T, evt tool.StepEvent) (string, string) {
	t.Helper()
	meta := tool.BuildToolMeta(evt)
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	var out bytes.Buffer
	NewRenderer(&out, &out).renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    meta.ToolName,
		Content:  body,
		Final:    evt.Kind != tool.StepKindToolStarted,
		Duration: evt.Duration,
		ToolMeta: meta,
	}, "tool", "214")
	return out.String(), meta.Category
}

// explicitSkillStep builds the StepEvent the runner preload emits for one
// explicit skill lifecycle boundary.
func explicitSkillStep(kind string, errorText string, duration time.Duration) tool.StepEvent {
	return tool.StepEvent{
		Kind:      kind,
		StepID:    "skill-explicit-1",
		ToolName:  "skill",
		Category:  "skill",
		SkillName: "review-agent",
		SkillPath: "/Users/doudou/.codex/skills/.system/review-agent/SKILL.md",
		Origin:    "explicit",
		Error:     errorText,
		Duration:  duration,
	}
}

// TestExplicitSkillInvocationRendersDedicatedCard pins the final card for the
// explicit /review-agent path. The invocation used to reach the TUI as a
// fabricated completed step ({"explicit":true} plus the whole activation body),
// which painted the raw JSON envelope instead of a Skill card.
func TestExplicitSkillInvocationRendersDedicatedCard(t *testing.T) {
	rendered, category := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, "", 1200*time.Millisecond))
	plain := stripANSI(rendered)
	compact := strings.Join(strings.Fields(plain), "")
	if category != "skill" {
		t.Fatalf("explicit invocation lost its Skill category (got %q):\n%s", category, plain)
	}
	if !strings.Contains(compact, "●Skillreview-agent1.2s") {
		t.Fatalf("explicit skill card header = %q, want a completed Skill header", plain)
	}
	if !strings.Contains(compact, "└Loadedfrom/Users/doudou/.codex/skills/.system/review-agent/SKILL.md") {
		t.Fatalf("explicit skill card must name the loaded source:\n%s", plain)
	}
	for _, unwanted := range []string{`{"explicit":true}`, "output:", "<skill>", "<context>", "\\u003c"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("explicit skill card leaks %q:\n%s", unwanted, plain)
		}
	}
}

// TestExplicitSkillLoadingCardIsHeaderOnlyAndGray pins the in-flight card: a
// spinner, the same gray as every other running tool, and no body at all.
func TestExplicitSkillLoadingCardIsHeaderOnlyAndGray(t *testing.T) {
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolStarted, "", 0))
	plain := stripANSI(rendered)
	compact := strings.Join(strings.Fields(plain), "")
	if !strings.Contains(compact, "⠋Loadingskillreview-agent") {
		t.Fatalf("loading card header = %q, want the spinner Loading-skill header", plain)
	}
	if got := toolHeaderColor(Frame{Kind: FrameTool, ToolMeta: tool.ToolMeta{
		ToolName: "skill", Status: "running", Category: "skill",
		SkillName: "review-agent", SkillPath: "/skills/review-agent/SKILL.md",
	}}); got != "244" {
		t.Fatalf("loading skill color = %q, want the running gray 244", got)
	}
	for _, unwanted := range []string{"└", "Loaded from", "(no output)", "output:"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("loading card shows %q before it settles:\n%s", unwanted, plain)
		}
	}
}

// TestExplicitSkillFailureCardPinsRawError pins the failed card: the ✗ marker,
// the past-tense failure body naming the source, and the error text verbatim.
func TestExplicitSkillFailureCardPinsRawError(t *testing.T) {
	rawErr := "open /Users/doudou/.codex/skills/.system/review-agent/SKILL.md: permission denied"
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, rawErr, 1200*time.Millisecond))
	plain := stripANSI(rendered)
	compact := strings.Join(strings.Fields(plain), "")
	if !strings.Contains(compact, "✗Skillreview-agent1.2s") {
		t.Fatalf("failed card header = %q, want ✗ Skill review-agent with duration", plain)
	}
	if !strings.Contains(compact, "└Failedtoloadfrom/Users/doudou/.codex/skills/.system/review-agent/SKILL.md") {
		t.Fatalf("failed card must name the source it could not load:\n%s", plain)
	}
	// The error rides verbatim (safe wrapping aside): same words, same case,
	// no rewritten "friendly" phrasing.
	if !strings.Contains(compact, strings.Join(strings.Fields(rawErr), "")) {
		t.Fatalf("failed card must carry the raw error verbatim:\n%s", plain)
	}
	if strings.Contains(compact, "Permissiondenied") && !strings.Contains(compact, "permissiondenied") {
		t.Fatalf("failed card rewrote the error text:\n%s", plain)
	}
}

// TestSkillCardWhitelistFallsThroughToGenericRendering pins the whitelist tail:
// a status outside the three reachable ones is not a Skill card and must not
// land in the success template.
func TestSkillCardWhitelistFallsThroughToGenericRendering(t *testing.T) {
	meta := tool.ToolMeta{
		ToolName: "skill", Status: "canceled", Category: "skill",
		SkillName: "review-agent", SkillPath: "/skills/review-agent/SKILL.md",
	}
	if status := skillCardStatus(Frame{Kind: FrameTool, ToolMeta: meta}); status != "" {
		t.Fatalf("canceled skill frame classified as %q, want generic fallthrough", status)
	}
	// The shared status vocabulary echoes an unknown step kind verbatim, which
	// is exactly the value that must fall through to generic rendering.
	rendered, _ := renderExplicitSkillStepCard(t, tool.StepEvent{
		Kind: "skill_side_effect", StepID: "skill-explicit-2", ToolName: "skill",
		Category: "skill", SkillName: "review-agent",
		SkillPath: "/skills/review-agent/SKILL.md", Origin: "explicit",
	})
	plain := stripANSI(rendered)
	if strings.Contains(plain, "Loaded from") {
		t.Fatalf("non-completed skill frame rendered the success body:\n%s", plain)
	}
}

func approvalOverlayText(t *testing.T, req turn.ToolApprovalRequest) string {
	t.Helper()
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	lines, _ := overlay.buildApprovalContent(80)
	return strings.Join(lines, "\n")
}

// assertCodeRowsNumbered checks every rendered row that carries code: with
// numbered=false no digit may precede the code (no line-number gutter), and
// with numbered=true one must (the row is identified by its position).
func assertCodeRowsNumbered(t *testing.T, surface, rendered string, numbered bool) {
	t.Helper()
	plain := stripAllANSI(rendered)
	rows := 0
	for _, line := range strings.Split(plain, "\n") {
		idx := strings.Index(line, "compute()")
		if idx < 0 {
			continue
		}
		rows++
		gutter := strings.ContainsAny(line[:idx], "0123456789")
		if gutter != numbered {
			t.Fatalf("%s: code row %q line-number gutter = %v, want %v\nrendered:\n%s", surface, line, gutter, numbered, plain)
		}
	}
	if rows == 0 {
		t.Fatalf("%s: no code rows rendered:\n%s", surface, plain)
	}
}

// TestCodeRowsCarryLineNumbersOnlyWhereTheyLocate walks every surface that can
// put code on screen. A fenced block in a message is code the user copies and
// runs, so none of those surfaces may prepend a line-number gutter — the number
// travels with the selection and has to be stripped by hand. Diff rows and
// read_file output keep theirs, because there the number is the point: it says
// where in the file the line lives.
func TestCodeRowsCarryLineNumbersOnlyWhereTheyLocate(t *testing.T) {
	md := markdownCodeFixture()

	planFile := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(planFile, []byte(md), 0o600); err != nil {
		t.Fatalf("write plan file: %v", err)
	}
	noteInput, err := json.Marshal(map[string]string{"filename": "user-profile.md", "note": md})
	if err != nil {
		t.Fatalf("marshal note input: %v", err)
	}

	var diffFixture strings.Builder
	diffFixture.WriteString("diff --git a/calc.go b/calc.go\nindex 1111111..2222222 100644\n--- a/calc.go\n+++ b/calc.go\n")
	fmt.Fprintf(&diffFixture, "@@ -1,%d +1,%d @@\n", len(markdownCodeWords), len(markdownCodeWords))
	for _, word := range markdownCodeWords {
		fmt.Fprintf(&diffFixture, "+%s := compute()\n", word)
	}

	var readFileBody strings.Builder
	for i, word := range markdownCodeWords {
		fmt.Fprintf(&readFileBody, "%d|%s := compute()\n", i+1, word)
	}

	// Every surface that renders Markdown: each one funnels through
	// renderMarkdownCodeBlock, plus the thinking stream, which prints the
	// model's reasoning verbatim.
	unnumbered := []struct {
		name     string
		rendered string
	}{
		{"assistant message", renderAssistantMarkdownWithWidth(md, 80, DiffThemeDark)},
		{"thinking stream", strings.Join(thinkingDisplayLinesWithWidth(Frame{Kind: FrameThinking, Content: md, Final: true}, 80), "\n")},
		{"web_fetch card", renderToolCardFrame(Frame{
			Kind: FrameTool, Title: "web_fetch", Final: true, Content: md,
			ToolMeta: tool.ToolMeta{ToolName: "web_fetch", Status: "completed", Input: map[string]any{"url": "https://example.com"}},
		})},
		{"skill card", renderToolCardFrame(Frame{
			Kind: FrameTool, Title: "skill", Final: true, Content: md,
			ToolMeta: tool.ToolMeta{ToolName: "skill", Status: "completed", Category: "skill"},
		})},
		{"mcp card", renderToolCardFrame(Frame{
			Kind: FrameTool, Title: "mcp__srv__search", Final: true, Content: md,
			ToolMeta: tool.ToolMeta{ToolName: "mcp__srv__search", Status: "completed"},
		})},
		{"memory note card", renderToolCardFrame(Frame{
			Kind: FrameTool, Title: "memories_add_ad_hoc_note", Final: true, Content: md,
			ToolMeta: tool.ToolMeta{ToolName: "memories_add_ad_hoc_note", Status: "completed"},
		})},
		{"exit_plan_mode card", renderToolCardFrame(Frame{
			Kind: FrameTool, Title: "exit_plan_mode", Final: true, Content: md,
			ToolMeta: tool.ToolMeta{ToolName: "exit_plan_mode", Status: "completed"},
		})},
		{"checkpoint summary", func() string {
			var out bytes.Buffer
			NewRenderer(&out, &out).renderMemoryCompact(Frame{Kind: FrameMemoryCompact, Title: "checkpoint", Final: true, Content: md})
			return out.String()
		}()},
		{"plan approval overlay", approvalOverlayText(t, turn.ToolApprovalRequest{ToolName: "exit_plan_mode", PlanFilePath: planFile})},
		{"plan review in overlay", approvalOverlayText(t, turn.ToolApprovalRequest{
			ToolName: "exit_plan_mode", PlanFilePath: planFile,
			PlanReviews: []turn.PlanReviewNote{{Provider: "openai", Model: "gpt", Text: md}},
		})},
		{"memory note overlay", approvalOverlayText(t, turn.ToolApprovalRequest{
			ToolName: "memories_add_ad_hoc_note", ToolInputJSON: string(noteInput),
		})},
	}
	for _, tc := range unnumbered {
		t.Run(tc.name, func(t *testing.T) {
			assertCodeRowsNumbered(t, tc.name, tc.rendered, false)
		})
	}

	numbered := []struct {
		name     string
		rendered string
	}{
		{"diff block", RenderDiff(event.Parse(diffFixture.String()), DiffThemeDark)},
		{"read_file output", formatHighlightedToolOutput(readFileBody.String(), "calc.go", DiffThemeDark, termWidthOrDefault())},
	}
	for _, tc := range numbered {
		t.Run(tc.name, func(t *testing.T) {
			assertCodeRowsNumbered(t, tc.name, tc.rendered, true)
		})
	}
}

func TestRenderAssistantMarkdownCodeBlockResetsStyleBeforeTrailingParagraph(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	rendered := renderAssistantMarkdownWithWidth("Before code block.\n\n```go\nfmt.Println(\"hi\")\n```\n\nAfter code block.", 80, DiffThemeDark)
	plain := stripANSI(rendered)
	if !strings.Contains(plain, "Before code block.") || !strings.Contains(plain, "After code block.") {
		t.Fatalf("expected plain text before and after code block, got %q", plain)
	}
	if !strings.Contains(rendered, sharedBlockReset+"\n\nAfter code block.") {
		t.Fatalf("expected code block to reset ANSI styles before trailing paragraph, got %q", rendered)
	}
}

func assertMarkdownTableColumnsAligned(t *testing.T, rendered string) {
	t.Helper()
	var want []int
	for _, line := range strings.Split(stripANSI(rendered), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		got := pipeDisplayColumns(line)
		if len(got) == 0 {
			continue
		}
		if want == nil {
			want = got
			continue
		}
		if strings.Trim(line, "|-: ") == "" {
			continue
		}
		if !intSlicesEqual(got, want) {
			t.Fatalf("table columns are misaligned:\n%s\ncolumns=%v want=%v", stripANSI(rendered), got, want)
		}
	}
	if len(want) == 0 {
		t.Fatalf("no markdown table lines found in %q", rendered)
	}
}

// pipeDisplayColumns reports the display column each "|" of a rendered table
// row lands on, measured the way the terminal draws it.
func pipeDisplayColumns(line string) []int {
	cols := []int{}
	width := 0
	for _, r := range line {
		if r == '|' {
			cols = append(cols, width)
		}
		width += lipgloss.Width(string(r))
	}
	return cols
}

func intSlicesEqual(a []int, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNormalizeAssistantTextDedentsCommonIndent(t *testing.T) {
	raw := "    line1\n      line2\n    line3"
	got := normalizeAssistantText(raw)
	if got != "line1\n  line2\nline3" {
		t.Fatalf("unexpected normalized text: %q", got)
	}
}

func TestNormalizeAssistantTextPreservesCodeFenceIndent(t *testing.T) {
	raw := "    before\n\n    ```go\n        fmt.Println(\"x\")\n    ```\n\n    after"
	got := normalizeAssistantText(raw)
	want := "before\n\n```go\n        fmt.Println(\"x\")\n```\n\nafter"
	if got != want {
		t.Fatalf("unexpected normalized fenced text:\nwant=%q\ngot=%q", want, got)
	}
}

func TestNormalizeAssistantTextDedentsShiftedBodyAfterUnindentedLead(t *testing.T) {
	raw := "Hello! 👋\n\n            I can see that you already installed some skills:\n            - **pptx** - Presentation processing (split, merge)\n            - **repo-audit** - Repository audit\n            - **design-review** - Interface review\n\n            Tell me what you want to do."
	got := normalizeAssistantText(raw)
	if strings.Contains(got, "\n            I can see that you already installed some skills:") {
		t.Fatalf("shifted body indentation should be removed: %q", got)
	}
	if !strings.Contains(got, "\nI can see that you already installed some skills:") || !strings.Contains(got, "\n- **pptx** - Presentation processing (split, merge)") {
		t.Fatalf("expected dedented body content, got %q", got)
	}
}

func TestRendererStartupHint(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.StartupHint()
	if out.Len() != 0 {
		t.Fatalf("startup hint should be a no-op (info is now in Banner), got: %q", out.String())
	}
}

func TestRendererStartupInfoRendersVersionModelAndDirectory(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.StartupInfo(StartupInfo{
		Version:   "v0.0.1",
		Directory: "~/workspace/forebrain",
	})
	if out.Len() != 0 {
		t.Fatalf("startup info should be a no-op (info is now in Banner), got: %q", out.String())
	}
}

func TestRendererAgentRosterRendersRowsAndSelectedMarker(t *testing.T) {
	snapshot := AgentRosterSnapshot{
		Rows: []AgentRosterRow{
			{
				ID:             "subagent-9f3a1b2c",
				Kind:           "subagent",
				Label:          "plan-reviewer",
				Status:         "running",
				Title:          "Review the plan",
				Task:           "Review the plan below before the user approves it.",
				ElapsedSeconds: 12,
				ToolCount:      2,
				FileCount:      1,
			},
			{
				ID:     "subagent-7d4e5f60",
				Kind:   "subagent",
				Label:  "explore",
				Status: "running",
				Title:  "map the approval flow",
				Task:   "map the approval flow from the composer to the run events",
			},
		},
	}
	// marked=0: the cursor points at row 0, every other row keeps its column
	// blank. No hint text on any row while the roster is unfocused.
	lines := formatAgentRosterLines(snapshot, false, 0, 120)
	got := strings.Join(lines, "\n")
	// A row is named by what it is, not by the uuid it is keyed on.
	for _, want := range []string{"❯ plan-reviewer", "  explore"} {
		if !strings.Contains(got, want) {
			t.Fatalf("unfocused roster missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "subagent-9f3a1b2c") || strings.Contains(got, "subagent-7d4e5f60") {
		t.Fatalf("roster must not show raw ids in %q", got)
	}
	// Right of the name: the task it was dispatched to do, by the same name
	// its card shows.
	for _, want := range []string{"Review the plan", "map the approval flow"} {
		if !strings.Contains(got, want) {
			t.Fatalf("roster missing the row's task %q in %q", want, got)
		}
	}
	// The dispatch prompt is the first message of the agent's own view, not a
	// line of the roster.
	for _, banned := range []string{"before the user approves it", "from the composer to the run events"} {
		if strings.Contains(got, banned) {
			t.Fatalf("roster must not show the dispatch prompt in %q", got)
		}
	}
	// Hint must NOT appear when not focused.
	for _, hint := range []string{agentRosterPrimaryHint, agentRosterSubagentHint} {
		if strings.Contains(got, hint) {
			t.Fatalf("unfocused roster should not have hint %q in %q", hint, got)
		}
	}
	// The cursor moves with the selection, and only one row ever carries it.
	lines = formatAgentRosterLines(snapshot, true, 1, 120)
	got = strings.Join(lines, "\n")
	for _, want := range []string{"  plan-reviewer", "❯ explore"} {
		if !strings.Contains(got, want) {
			t.Fatalf("focused roster missing %q in %q", want, got)
		}
	}
	// Status, counters and elapsed time stay out of the row: the name and what
	// the agent is doing are what the reader needs at a glance.
	for _, banned := range []string{"running", "2 tools", "1 files", "12s"} {
		if strings.Contains(got, banned) {
			t.Fatalf("agent roster should not contain %q in %q", banned, got)
		}
	}
}

// A roster row says what its subagent was sent to do, in the words its
// dispatcher chose for it. The dispatch prompt is a whole instruction — the
// first message of the subagent's own view — and the first 56 columns of one
// name nothing, which is why the row shows the title the dispatcher gave the
// task. A dispatch that arrives without a title still names the row: the
// engine derives the spawn's title from the prompt's opening line.
func TestAgentRosterRowShowsTheTaskTitleNotThePrompt(t *testing.T) {
	const prompt = "Read-only investigation in /Users/doudou/workspace/unionj-cloud/forebrain-harness.\nDetermine where RenderFrame is called."
	// A spawn that was dispatched without a title still carries one: the engine
	// derives it from the prompt's opening line, so both rows below arrive
	// named and the roster needs no fallback of its own.
	derived := strings.SplitN(prompt, "\n", 2)[0]
	var reducer Reducer
	reducer.Reduce(SubagentSpawnedMsg{
		AgentID:   "subagent-5aae6b91",
		AgentType: "explore",
		Title:     "Trace RenderFrame callers",
		Task:      prompt,
	})
	reducer.Reduce(SubagentSpawnedMsg{
		AgentID:   "subagent-7d4e5f60",
		AgentType: "explore",
		Title:     derived,
		Task:      prompt,
	})

	rows := reducer.AgentRosterSnapshot().Rows
	if len(rows) != 2 {
		t.Fatalf("expected two roster rows, got %#v", rows)
	}
	if got := agentRosterRowDetail(rows[0]); got != "Trace RenderFrame callers" {
		t.Fatalf("roster detail = %q, want the title its dispatcher gave the task", got)
	}
	untitled := agentRosterRowDetail(rows[1])
	if !strings.HasPrefix(untitled, "Read-only investigation in ") || strings.Contains(untitled, "RenderFrame") {
		t.Fatalf("untitled roster detail = %q, want the prompt's opening line alone", untitled)
	}
	// The row still carries the prompt: the subagent's own view opens with it.
	if rows[0].Task != prompt {
		t.Fatalf("roster row lost the dispatch prompt: %q", rows[0].Task)
	}
	painted := strings.Join(formatAgentRosterLines(AgentRosterSnapshot{Rows: rows[:1]}, false, 0, 120), "\n")
	if strings.Contains(painted, "Read-only investigation") {
		t.Fatalf("a titled task must not show its prompt on the row: %q", painted)
	}
}

// A subagent running tools must not lose the name of its job on the roster:
// the row keeps showing the task its card shows, verbatim, while the tool in
// flight is reported on the card's third layer — where it already lives —
// instead of overwriting the roster row.
func TestRosterRowShowsTheCardTaskWhileItsAgentRunsTools(t *testing.T) {
	titles := []string{"任务16 migrate 导入", "任务17 扩展目录"}
	agentIDs := []string{"subagent-8c5c1a2b", "subagent-37aa9f60"}
	toolLabels := []string{"read /a/b.go", "edit /c/d.go"}

	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("step-fanout", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "subagent_fanout",
		Input: map[string]any{
			"tasks": []any{
				map[string]any{"title": titles[0], "prompt": "run the command", "subagent_type": "general-purpose"},
				map[string]any{"title": titles[1], "prompt": "run the command", "subagent_type": "general-purpose"},
			},
		},
	})})
	for i := range titles {
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID:          agentIDs[i],
			AgentType:        "general-purpose",
			Title:            titles[i],
			Task:             "run the command",
			ParentToolCallID: "step-fanout",
			TaskIndex:        i,
		})
		_ = r.Reduce(NewMessageMsg{Msg: Message{
			Kind:     MsgKindTool,
			AgentID:  agentIDs[i],
			StepID:   fmt.Sprintf("step-tool-%d", i),
			ToolName: "shell",
			ToolMeta: tool.ToolMeta{ToolName: "shell", Invocation: toolLabels[i]},
		}})
	}

	rows := r.AgentRosterSnapshot().Rows
	if len(rows) != 2 {
		t.Fatalf("expected two roster rows, got %#v", rows)
	}
	lines := formatAgentRosterLines(r.AgentRosterSnapshot(), false, -1, 120)
	if len(lines) != 2 {
		t.Fatalf("expected two painted roster lines, got %q", lines)
	}
	for i := range titles {
		if got := agentRosterRowDetail(rows[i]); got != titles[i] {
			t.Fatalf("roster row %d detail = %q, want the card task %q while its agent runs tools", i, got, titles[i])
		}
		if !strings.Contains(lines[i], titles[i]) {
			t.Fatalf("roster line %d = %q, must carry the task title", i, lines[i])
		}
		if strings.Contains(lines[i], "read /") || strings.Contains(lines[i], "edit /") {
			t.Fatalf("roster line %d = %q, must not show the tool its agent is running", i, lines[i])
		}
	}

	// The same characters, on the card: each task's title is one whole line of
	// the fanout body, identical to the roster row's title.
	fs := r.findFanoutByStepID("step-fanout")
	if fs == nil {
		t.Fatal("fanout state missing")
	}
	content, _, _ := renderFanoutContent(fs)
	cardLines := strings.Split(content, "\n")
	for i := range titles {
		if !slices.Contains(cardLines, titles[i]) {
			t.Fatalf("card content must name task %d %q on its own line, got %q", i, titles[i], content)
		}
	}
	// The card keeps the live tool progress on its third layer.
	for _, label := range toolLabels {
		if !strings.Contains(content, label) {
			t.Fatalf("card content must keep its third-layer tool progress %q, got %q", label, content)
		}
	}
}

// A task dispatched without a title has exactly one name: the first line of
// its prompt, derived once. The card must not fold the whole prompt onto one
// line while the roster shows only its opening line.
func TestUntitledTaskHasOneNameOnCardAndRoster(t *testing.T) {
	prompt := "first line of the job\nsecond line"
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("step-fanout", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "subagent_fanout",
		Input: map[string]any{
			"tasks": []any{
				map[string]any{"prompt": prompt, "subagent_type": "general-purpose"},
			},
		},
	})})
	// The spawn carries the title the engine derived — the prompt's opening
	// line — which is what a roster row and the card both show.
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:          "subagent-8c5c1a2b",
		AgentType:        "general-purpose",
		Title:            "first line of the job",
		Task:             prompt,
		ParentToolCallID: "step-fanout",
		TaskIndex:        0,
	})

	rows := r.AgentRosterSnapshot().Rows
	if len(rows) != 1 {
		t.Fatalf("expected one roster row, got %#v", rows)
	}
	if got := agentRosterRowDetail(rows[0]); got != "first line of the job" {
		t.Fatalf("roster detail = %q, want the prompt's first line", got)
	}
	fs := r.findFanoutByStepID("step-fanout")
	if fs == nil {
		t.Fatal("fanout state missing")
	}
	content, _, _ := renderFanoutContent(fs)
	cardLines := strings.Split(content, "\n")
	if !slices.Contains(cardLines, "first line of the job") {
		t.Fatalf("card must name the task by its first line alone, got %q", content)
	}
	if strings.Contains(content, "second line") {
		t.Fatalf("card must not fold the whole prompt onto its task line, got %q", content)
	}
}

// Several subagents of one type (a fanout dispatches many explores) must stay
// distinguishable, so the shared name takes a short id suffix.
func TestRendererAgentRosterDisambiguatesRepeatedNames(t *testing.T) {
	snapshot := AgentRosterSnapshot{
		Rows: []AgentRosterRow{
			{ID: "subagent-9f3a1b2c", Kind: "subagent", Label: "explore", Task: "map the flow"},
			{ID: "subagent-7d4e5f60", Kind: "subagent", Label: "explore", Task: "check the tests"},
			{ID: "subagent-11112222", Kind: "subagent", Label: "plan-reviewer", Task: "review"},
		},
	}
	got := strings.Join(formatAgentRosterLines(snapshot, false, 0, 120), "\n")
	for _, want := range []string{"explore 9f3a", "explore 7d4e"} {
		if !strings.Contains(got, want) {
			t.Fatalf("repeated names must be disambiguated, missing %q in %q", want, got)
		}
	}
	// The unique name stays clean.
	if strings.Contains(got, "plan-reviewer ") {
		t.Fatalf("a unique name needs no suffix: %q", got)
	}
}

func TestWorkedForRuleSpansTrueTerminalWidthInViewport(t *testing.T) {
	setForcedTermSize(80, 100000)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	// Viewport paints transcript frames at termWidth - viewportRightPadding.
	captureWidth := 80 - viewportRightPadding
	lines := renderFrameLines(Frame{Kind: FrameStatus, Title: "Worked for 5m 04s", Final: true}, captureWidth, DiffThemeDark, 0)
	var rule string
	for _, line := range lines {
		if strings.Contains(stripANSI(line), "Worked for 5m 04s") {
			rule = stripANSI(line)
			break
		}
	}
	if rule == "" {
		t.Fatalf("worked-for rule not found in %v", lines)
	}
	if w := lipgloss.Width(rule); w != 80 {
		t.Fatalf("full-bleed rule must span true terminal width 80, got %d: %q", w, rule)
	}
}
func TestRendererViewportBeginComposerOverlaySetsOverlayActive(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "retained note", Final: true})
	out.Reset()

	r.BeginComposerOverlay()
	// BeginComposerOverlay in viewport mode does NOT clear the screen or
	// leave the alt-screen — it just sets overlayActive.
	if out.Len() != 0 {
		t.Fatalf("BeginComposerOverlay should not emit output in viewport mode, got %q", out.String())
	}
	if !r.overlayActive {
		t.Fatal("BeginComposerOverlay should set overlayActive")
	}

	// While the overlay is active, painting continues (overlay content is
	// rendered as the composer block). New frames are still retained.
	cursor := len([]rune("hello"))
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "racing frame", Final: true})
	if len(r.vm.blocks) != 2 {
		t.Fatalf("racing frame should still be retained, got %d blocks", len(r.vm.blocks))
	}

	// EndOverlay clears overlayActive and leaves the retained transcript on
	// screen. The painter only writes rows that changed, so what matters is the
	// resulting screen, not how many bytes it took to get there.
	r.EndOverlay()
	screen := paintedScreen(r)
	if !strings.Contains(screen, "retained note") {
		t.Fatalf("EndOverlay should leave the retained transcript on screen, got %q", screen)
	}
	if !strings.Contains(screen, "racing frame") {
		t.Fatalf("EndOverlay should leave the retained racing frame on screen too, got %q", screen)
	}
}
