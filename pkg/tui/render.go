// Terminal rendering: the renderer, diff output, and standalone mode.
package tui

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/yuin/goldmark"
	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	mdparser "github.com/yuin/goldmark/parser"
	mdtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"golang.org/x/term"
)

// The renderer measures text in exactly one display-width model, and it is
// declared here rather than inherited from the environment.
//
// Every column the TUI computes — where a line breaks, where a truncation
// lands, which cell the software caret repaints — has to agree with the width
// the terminal actually gives a rune. lipgloss (x/ansi) counts an East Asian
// *Ambiguous* rune as one cell and offers no way to change that, while
// go-runewidth counts it as two whenever the process locale is East Asian
// (LANG=zh_CN.UTF-8). The glyphs the pickers, rules and status rows are built
// from — ◆ │ ─ ● ○ ↑ · … — are exactly that class, so under such a locale the
// two packages disagreed about every line carrying one, by one column per
// glyph. That is what made a picker's filter paint the character before the
// caret a second time underneath it, and what drew the overlay's rule at half
// width. Terminals render those runes in one cell unless explicitly configured
// otherwise, so one cell is the model, for go-runewidth and for every
// dependency that consults its default condition.
func init() {
	runewidth.DefaultCondition.EastAsianWidth = false
}

const (
	cardHorizontalChromeWidth = 4
	contentRightMargin        = 10 // right padding for all content lines
	// viewportRightPadding keeps readable transcript content off the terminal's
	// right edge. Full-bleed elements (the "Worked for" rule) undo it so they
	// span the true terminal width.
	viewportRightPadding = 2
	// sharedBlockBackgroundColor is intentionally lighter than the usual
	// near-black terminal backgrounds. Color 236 (#303030) blended into common
	// dark themes such as Terminal.app's; 238 (#444444) keeps the composer and
	// user-message cards visibly separate without turning them into bright
	// panels.
	sharedBlockBackgroundColor = "238"
	sharedBlockInputStyle      = "\x1b[48;5;" + sharedBlockBackgroundColor + "m"
	sharedBlockTextStyle       = "\x1b[38;5;252;48;5;" + sharedBlockBackgroundColor + "m"
	sharedBlockFooterStyle     = "\x1b[2m"
	sharedBlockReset           = "\x1b[0m"
	// sharedBlockFooterTruncateExtraRoom is the right margin reserved on the
	// composer footer line. Zero so the right-aligned token stats sit flush
	// against the terminal edge (no right padding), matching the full-bleed
	// "Worked for" rule and agent roster.
	sharedBlockFooterTruncateExtraRoom = 0
	composerPromptMarker               = "› "
	composerPromptStyle                = "\x1b[38;5;74;48;5;" + sharedBlockBackgroundColor + "m"
	// thinkingColor is the dim foreground used for streamed reasoning text. Emitted
	// raw (matching the rest of the renderer) so append-only streaming can reopen
	// it after each cursor reposition without rebuilding a lipgloss style.
	thinkingColor = "\x1b[38;5;244m"
)

// sgrPattern strips SGR (color/style) ANSI escape sequences for width measurement.
var sgrPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// selfContainedRows rewrites rendered rows so each one opens the style it is
// meant to be drawn with and leaves the terminal in the default state. The
// viewport's damage painter addresses one canvas row at a time — and the
// region scroll resets attributes before it — so a row that relied on the row
// above it to open a style was repainted in the terminal's default colour
// (the wrapped tool header whose continuation lines came back white), and a
// row that left a style open would bleed into whatever is painted after it.
//
// The tracked state is the ordered list of SGR sequences seen since the last
// full reset. Replaying that list from the default state lands on exactly the
// state sequential drawing produces, so individual attributes (fg/bg/bold/
// faint) never need modelling: stacked openers and disabling codes alike fall
// out. The carry therefore goes at the very start of the row — when the
// transcript painted sequentially, continuation prefixes and indents were
// drawn inside the open style, and normalisation must keep every cell
// rendering exactly as that sequential draw did.
//
// The input slice is never modified; a table with nothing to fix is returned
// as is, and the carry sequence is zero-width so display widths are unchanged.
// Rows without visible content carry no sequences in either direction, while
// the state still walks through them. The scan is a plain byte walk on
// purpose: this runs over every row of every block on every repaint, and a
// per-line regexp there is exactly what the render caches were built to avoid.
func selfContainedRows(rows []string) []string {
	var open []string
	changed := false
	out := make([]string, len(rows))
	for i, row := range rows {
		// The carry replays what is open at the START of the row, so build it
		// before the scan below mutates open.
		var carry string
		for _, seq := range open {
			carry += seq
		}
		visible := false
		for j := 0; j < len(row); {
			if row[j] == 0x1b {
				seq, n := paintEscapeSequence(row[j:])
				if n == 0 {
					j++ // malformed escape: skip the byte, keep scanning
					continue
				}
				if seq[len(seq)-1] == 'm' {
					open = applySGR(open, seq)
				}
				j += n
				continue
			}
			if row[j] != ' ' {
				visible = true
			}
			j++
		}
		out[i] = row
		if !visible {
			continue
		}
		var fixed string
		if carry != "" || len(open) > 0 {
			tail := ""
			if len(open) > 0 {
				tail = "\x1b[0m"
			}
			fixed = carry + row + tail
			if fixed != row {
				out[i] = fixed
				changed = true
			}
		}
	}
	if !changed {
		return rows
	}
	return out
}

// applySGR applies one SGR sequence to open, the ordered list of sequences
// seen since the last full reset (selfContainedRows' state model): a reset
// empties it, anything else joins it once.
func applySGR(open []string, seq string) []string {
	params := seq[2 : len(seq)-1]
	if params == "" || params == "0" {
		return open[:0]
	}
	for _, s := range open {
		if s == seq {
			// Applying the same SGR twice is the same as applying it once, so
			// deduplication keeps the replay identical and the list short.
			return open
		}
	}
	return append(open, seq)
}

// sgrStateThrough is open after every SGR sequence in s has been applied.
func sgrStateThrough(open []string, s string) []string {
	for j := 0; j < len(s); {
		if s[j] != 0x1b {
			j++
			continue
		}
		seq, n := paintEscapeSequence(s[j:])
		if n == 0 {
			j++
			continue
		}
		if seq[len(seq)-1] == 'm' {
			open = applySGR(open, seq)
		}
		j += n
	}
	return open
}

// spinnerGlyphs are Braille spinner characters used for the running-tool
// marker. They cycle in order to give a visual rotation effect.
var spinnerGlyphs = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinnerAnimationTick is how long one Braille spinner glyph, and one step of
// the compact progress bar's sweep, stays on screen.
const spinnerAnimationTick = 100 * time.Millisecond

var assistantMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.Table),
	goldmark.WithParserOptions(mdparser.WithInlineParsers(
		util.Prioritized(&cjkEmphasisParser{base: mdparser.NewEmphasisParser()}, 499),
	)),
)

// cjkEmphasisParser keeps Goldmark's emphasis parser and relaxes only the
// CommonMark punctuation-flanking cases that Chinese prose without spaces
// cannot express: 中文**（重点）**中文 and its single-marker/underscore forms.
// At the opening delimiter the inner punctuation is "after"; at the closing
// delimiter it is "before". A CJK character outside that punctuation must not
// make the delimiter literal. Everything else retains Goldmark's behaviour.
type cjkEmphasisParser struct {
	base mdparser.InlineParser
}

func (p *cjkEmphasisParser) Trigger() []byte {
	return p.base.Trigger()
}

func (p *cjkEmphasisParser) Parse(parent mdast.Node, block mdtext.Reader, pc mdparser.Context) mdast.Node {
	before := block.PrecendingCharacter()
	line, _ := block.PeekLine()
	node := p.base.Parse(parent, block, pc)
	delimiter, ok := node.(*mdparser.Delimiter)
	if !ok {
		return node
	}
	after := rune(' ')
	if delimiter.OriginalLength < len(line) {
		after = util.ToRune(line, delimiter.OriginalLength)
	}
	if !delimiter.CanOpen && isCJKTextRune(before) && util.IsPunctRune(after) {
		delimiter.CanOpen = true
	}
	if !delimiter.CanClose && isCJKTextRune(after) && util.IsPunctRune(before) {
		delimiter.CanClose = true
	}
	return node
}

func isCJKTextRune(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// softWrapCaret names the cell of a soft-wrapped overlay's editable field being
// typed at: the line it sits on in the table the overlay installed, and its
// display column in that line. Set is false when the overlay shows no caret.
type softWrapCaret struct {
	Set  bool
	Line int
	Col  int
}

// softWrapFocus is what a soft-wrapped overlay asks the paint to keep on
// screen: the lines [Start, End) the pointer is on with whatever is read along
// with it, and the field caret when there is one. The zero value asks for
// nothing. The caret outranks the range — a field taller than the overlay
// cannot show both its first row and its last, and what is being typed is what
// must be seen.
type softWrapFocus struct {
	Start, End int
	Caret      softWrapCaret
}

type Renderer struct {
	out io.Writer
	err io.Writer
	mu  sync.Mutex
	// transientActive is whether any source holds a live status line.
	transientActive bool
	// transientSources holds one live status line per producer, keyed by source.
	//
	// One slot was not enough for more than one producer: an MCP startup and a
	// conversation turn are both true at the same time, and with a single slot
	// whichever painted last erased the other, so the line flickered between two
	// truths and each producer's own "finish" call cleared a line that was not
	// its own.
	transientSources map[string]func(view string) string
	composerState    ComposerRenderState
	footer           ComposerFooter
	// planMode is whether the conversation is in Plan mode; the footer says so
	// for as long as it lasts.
	planMode bool
	// fullAccess is whether the conversation on screen runs with full access:
	// the preset it is under, whether a person picked it or /permissions, the
	// environment or a machine with no sandbox put it there. The footer names
	// it, because a posture that asks nothing is worth saying out loud (plan
	// 215 §3.6).
	fullAccess bool
	// copyOnSelect is whether releasing a mouse-dragged selection inside an
	// edit target (the composer or an overlay field) copies it to the
	// clipboard (features.copy_on_select, owner ruling 2026-11-25, default
	// on). The conversation area always copies on release; only edit targets
	// consult this flag.
	copyOnSelect bool
	// batchReadOnly is whether the conversation on screen is a batch
	// execution, which the terminal shows read-only (plan 152): the footer
	// says so, and Plan mode never applies there.
	batchReadOnly bool
	// projectType is the type the conversation on screen was born with
	// (normalized): a coding conversation's deliverables group keeps files
	// outside the project workspace, an office or batch one drops them
	// (owner 2026-11-19, revised for coding 2026-12-15).
	projectType string
	// peerCount is how many other live agents share this conversation's
	// directory tree. The footer says so with a ⇄ segment, and says nothing at
	// all when it is zero: nobody else working here is the ordinary case, not
	// a fact worth a line (plan 199 §3.5).
	peerCount int
	// processCount is how many of this conversation's background processes are
	// still running. The footer says so with a ⚙ segment, and says nothing at
	// all when it is zero: no background work is the ordinary case (plan 654).
	processCount int
	// memoryRecall is this conversation's memory recall count for the footer's
	// read-only `memories M/N` entry (plan 585): cited entries over recalled
	// entries. Nothing recalled means no segment at all — an empty entry is
	// not a fact worth a line, and there is nothing to open.
	memoryRecall memoryRecallCounts
	// composerTokens is the footer's token budget, keyed by the view it
	// belongs to: "" is the conversation's own, a roster key is that
	// subagent's (each subagent's view answers "how much context is left for
	// this subagent", decision D4 point 4).
	composerTokens ComposerTokenStatsByView
	// sessionOutputRates is each view's output rate in tok/s as the engine
	// rounded it, keyed the same way as composerTokens: "" is the main
	// agent's own rate, a roster key is that subagent's own rate. A view with
	// no reading shows no rate at all, and never borrows another view's.
	sessionOutputRates SessionOutputRatesByView
	fullBodyMode       bool
	cwd                string
	// spinnerPhase is the animation frame for in-flight tools' Braille spinner
	// and for the indeterminate compact progress bar. It is derived from the
	// time since spinnerEpoch rather than counted per paint, so the animation
	// runs at its own steady rate instead of at whatever rate frames, keystrokes
	// and the caret blink happen to force a repaint.
	spinnerPhase int
	spinnerEpoch time.Time
	// Compact has no provider progress percentage, so its TUI progress is an
	// indeterminate moving bar driven by this dedicated repaint ticker. It runs
	// only while a non-final compact frame exists.
	compactAnimationTicker *time.Ticker
	compactAnimationStop   chan struct{}

	// composerSuppressed hides the interactive composer while a modal overlay
	// is active in non-viewport mode. In viewport mode the overlay paints as a
	// bottom-pinned composer block and this flag is not used.
	composerSuppressed bool
	// diffTheme is the terminal-background theme resolved once in run.go before
	// raw mode (the OSC 11 probe must not run inside raw mode). Render paths read
	// this cached value instead of re-probing per frame.
	diffTheme DiffTheme

	// --- virtual viewport (interactive TTY only) ---
	// viewportMode switches the renderer from the legacy append-only stream to a
	// program-owned alt-screen viewport: frames are retained in vm and the whole
	// screen (scrollable transcript + bottom-pinned composer) is repainted on
	// every change. Enabled by EnableViewportMode() from run.go when stdin is a
	// real terminal; left false for non-TTY/pipe runs, which keep the plain
	// append path so redirected output stays clean and tests are unaffected.
	viewportMode bool
	// screenCards remembers which event-backed cards this screen has already
	// painted, keyed by event id and the view the card belongs to. It is the
	// drawing half of "one fact, one card": the live path and a replay can both
	// ask for the same card on the same screen, and only the first request
	// paints. It is cleared together with the screen (ViewportResetSession,
	// EnableViewportMode) on purpose: after a reset the cards that were on it are
	// gone, so a replay must be able to draw them again.
	screenCards map[string]struct{}
	// paintSuppressed defers viewport repaints while >0 (see BeginBatch). Used
	// around bulk frame appends such as session replay, where repainting on
	// every one of thousands of appended frames is O(n^2) and freezes the TUI.
	paintSuppressed int
	// overlayComposer holds modal overlay lines (tool approval, /model picker)
	// rendered as a bottom-pinned block IN the viewport surface — replacing the
	// composer while the overlay is active — instead of taking over the whole
	// screen. The transcript stays visible (and text-selectable) above it, with
	// a separator rule prepended. Set via SetOverlayComposer; cleared by
	// ClearOverlayComposer / EndOverlay. paintViewportLocked swaps this in for
	// buildComposerBlock when non-empty, so the unified mouse selection (press /
	// drag / release / copy) and hover-highlight apply to overlay rows too —
	// identical semantics to the main conversation turn.
	overlayComposer composerBlock
	overlayActive   bool
	// overlaySoftWrap keeps logical overlay rows intact at the producer and
	// wraps them to the current viewport width at paint time. Question overlays
	// use this because their model-provided prompts, labels, and descriptions
	// can be wider than the terminal and must reflow after a resize.
	overlaySoftWrap bool
	// vpOverlayRefs maps every painted overlay row back to the logical line the
	// overlay installed, and vpOverlayFirstRow is the index of the first of
	// those rows that the last paint actually put on screen. Together they let
	// a mouse click on the overlay be handed back to the modal as a position in
	// the lines it wrote, whatever the paint did to them (soft wrapping, the
	// pinned separator, the overlay's own scroll offset).
	vpOverlayRefs     []overlayRowRef
	vpOverlayFirstRow int
	vm                viewModel
	// perAgentVM holds per-subagent transcripts keyed by AgentID (roster key).
	// A frame tagged with an AgentID is retained here and nowhere else, so each
	// subagent view shows its own tool/thinking/assistant history and none of it
	// reaches the conversation.
	perAgentVM map[string]*viewModel
	// subagentTypes is what the footer calls each subagent whose view can be
	// opened: the kind of agent it is. Entries are never removed — a view stays
	// open and readable long after the roster row that described it is gone,
	// which is precisely when the footer is the only thing still naming it.
	subagentTypes map[string]string
	// subagentModels holds the model each spawned execution runs on, as its
	// spawn announced it — resolved once by the engine, keyed by the agent.
	// A spawn that named none leaves no entry, and the footer then names no
	// model for that view rather than borrowing the conversation's.
	subagentModels map[string]ComposerFooter
	// fanoutLineOwners maps each visual line the last renderFanout wrote to the
	// index of the fanout content line it came from (-1 for header and spacing).
	// It is filled by the scratch renderer the viewport uses to turn a frame
	// into block lines, and read back to attribute those lines to agent.
	fanoutLineOwners []int
	// activeView is the AgentID of the currently-displayed view. Empty string
	// means the primary (main agent) view.
	activeView string
	// rosterCursor is the agent the roster's keyboard cursor points at, keyed
	// the same way activeView is (primary view "", subagent by roster key).
	// Every view change carries the cursor onto the new view — assignActiveView
	// is the only writer of activeView and it moves the cursor with it — so
	// while the user is not moving through the roster with Up/Down the cursor
	// names the agent whose transcript is on screen.
	rosterCursor    string
	viewBrowseState map[string]viewportBrowseState
	// vpScrollOffset is the absolute row at the top of the visible window;
	// vpFollow keeps it pinned to the bottom as new frames arrive until the user
	// scrolls up. vpHeight is the body height of the last paint (for wheel/click
	// math). vpLastRender caches the last viewportRender so a mouse click can be
	// hit-tested against the exact rows on screen.
	vpScrollOffset int
	vpFollow       bool
	vpHeight       int
	vpLastRender   viewportRender
	vpLastComposer composerBlock
	vpBodyHeight   int
	// vpPainted is the painter's shadow of the physical screen: entry i holds
	// the exact bytes the last paint put on 1-based screen row i+1, composed
	// but not yet compared. paintViewportLocked composes every row of the new
	// frame the same way and addresses ONLY the rows whose bytes differ, so a
	// row that did not change is never erased, and is rewritten in place only
	// when a changed neighbour's glyphs drew over it (glyphsCrossRowEdge) or
	// an input method's marked text may have shifted it (imeRepairStart).
	//
	// Without this the painter re-emitted "\x1b[<row>;1H\x1b[2K<content>" for
	// every row of every frame. Repaints are frequent — one per streamed delta,
	// one per keystroke, plus the 200ms status, 500ms caret-blink and 120ms
	// compact tickers — and a terminal presents whenever it likes inside that
	// byte stream, so it could sample a row after the erase and before the
	// rewrite. Static rows (the composer's rules, transcript text already on
	// screen) therefore blanked and reappeared many times a second: the
	// reported flicker. Damage tracking removes the cause rather than hiding
	// it — those rows now receive no bytes at all.
	//
	// The shadow is only valid while nothing else writes to the screen, so it
	// is dropped whenever the geometry changes or the alt screen is entered,
	// left, or resized.
	vpPainted       []string
	vpPaintedWidth  int
	vpPaintedHeight int
	// vpCursor is the software caret currently on screen, tracked separately
	// from vpPainted because the caret owns a single cell of a row rather than
	// the row: blinking it or moving it must not disturb the line being typed.
	vpCursor paintedCursor
	// vpIMEAnchor is the 0-based screen row the hardware cursor rested on
	// after the last paint (-1 unknown): an input method draws its marked text
	// there, which in Terminal.app shifts that row and the ones below behind
	// the shadow's back. vpIMERepairDue is the caret-blink tick asking the
	// next paint to rewrite them anyway. See imeRepairStart.
	vpIMEAnchor         int
	vpIMERepairDue      bool
	overlayScrollOffset int // rows scrolled within the overlay composer area
	// overlayPanel is the slash panel the overlay area shows, laid out at
	// every paint; nil while a modal's own lines own the area. Its scroll is
	// overlayScrollOffset, counted in body rows.
	overlayPanel *slashPanel
	// overlayFieldTakes is the field probe of the modal that owns the overlay
	// (SwapOverlayFieldProbe); nil while no modal with an editable field is
	// open. A drag over cells it claims is not copied on release.
	overlayFieldTakes func(startLine, startCol, endLine, endCol int) bool
	// overlayFocusRow is the overlay panel's focus line (-1 for none) and
	// overlayFocusPending that it moved since the last paint: the paint then
	// scrolls it into view once, the way a modal's cursor row is kept visible.
	// A modal's option list has no cursor row, so it names the rows
	// [overlayFocusRow, overlayFocusEnd) to keep in view the same way.
	// The range counts the lines the overlay installed — rows, or logical
	// lines while overlaySoftWrap — and the paint maps it onto rows.
	overlayFocusRow     int
	overlayFocusEnd     int
	overlayFocusPending bool
	// overlayFocusCaret is the cell of an overlay's editable field being typed
	// at. The paint keeps its row on screen on every paint, over the rest of
	// the focus range: unlike the range it is not "followed once when it moved",
	// because the text under it re-wraps whenever the width changes.
	overlayFocusCaret softWrapCaret
	// slashMenuTop is the first body row the composer's slash menu shows.
	slashMenuTop int
	// overlayNote is a line the renderer adds under any overlay: approvals
	// queued behind whatever owns the input right now.
	overlayNote string
	// composerScrollOffset is the vertical scroll position of a normal composer
	// whose rendered height exceeds the allocated composer area. It is managed
	// by paintViewportLocked and kept at zero when the composer fits on screen.
	composerScrollOffset int
	// vpHoverRow is the 0-based screen row under the mouse cursor, set by
	// ViewportHover on inputEventMouseMove. The next paint applies a subtle
	// background highlight to clickable rows under the cursor. -1 means no
	// hover (e.g. cursor left the window or first move not yet received), and
	// also what a row whose target is its text (textOnlyTarget) reports while
	// the pointer is on the blank cells to the right of that text — there the
	// highlight would advertise a click area the row does not have.
	vpHoverRow int
	// vpControlHover names the local control the pointer is over — the
	// composer's ☑N/M plan-progress token, a run-closing transcript row's own
	// token, or the plan drawer's close control — or hoverTargetNone. It is
	// kept separately from vpHoverRow because those
	// controls highlight their own cells rather than a whole transcript row.
	// ?1003h reports every pointer move, so the hover handler repaints only
	// when this target actually changes (see viewportHoverAt).
	vpControlHover int
	// planDrawer is the todo drawer's state: whether it is open, which view it
	// was opened for, and how far its list is scrolled.
	planDrawer planDrawerState
	// vpDrawerLayout and vpDrawerOpen are the drawer as the LAST paint laid it
	// out; a mouse event resolves against the screen it was read on, so the
	// hit zones come from here, never from a fresh computation at the new
	// terminal size.
	vpDrawerLayout planDrawerLayout
	vpDrawerOpen   bool
	// vpRowWidth is the history region's width in the last paint — the full
	// terminal width with the drawer closed, the left column with it open.
	// Selection and hover padding, the jump control's layout and the seam
	// between the two columns are all measured against it.
	vpRowWidth int
	// vpTermWidth is the terminal width the last paint laid the screen out
	// for; the drawer warmer lays the transcript out for a toggle on it.
	vpTermWidth int
	// layoutWidth, when set, is the screen width this renderer lays its output
	// out for in place of the terminal's (see layoutTermWidth).
	layoutWidth int
	// drawerWarmKick wakes the drawer warmer (StartDrawerWarmer) after a
	// paint; nil while none runs.
	drawerWarmKick chan struct{}
	// vpProgressSpan is the screen cell the last paint drew the composer's
	// ☑N/M plan-progress token on, or a span on no row.
	vpProgressSpan screenSpan
	// vpPeerSpan is the screen cells the last paint drew the footer's ⇄ N
	// token on — the entry that opens the same-tree agents panel — or a span
	// on no row.
	vpPeerSpan screenSpan
	// vpProcessesSpan is the screen cells the last paint drew the footer's ⚙ N
	// entry on (plan 654); a row below zero means no such entry was drawn.
	vpProcessesSpan screenSpan
	// vpMemoriesSpan is the screen cells the last paint drew the footer's
	// `memories M/N` token on — the read-only entry that opens the memory
	// recall overlay (plan 585) — or a span on no row.
	vpMemoriesSpan screenSpan
	// vpHistoryProgress are the ☑N/M tokens the last paint drew on the
	// transcript rows that closed a run ("Worked for …") of the view on
	// screen, in screen cells. They are the drawer's second entry: a run's
	// closing line keeps its checklist reachable after the live Working line
	// is gone. Only the token of such a row is an entry; the rest of the row
	// still folds, selects and opens a subagent view exactly as before.
	vpHistoryProgress []screenSpan
	// vpOverlayHits are the clickable regions the last paint drew in the
	// overlay, in the overlay's own lines and columns (owner 2026-12-12).
	vpOverlayHits []panelHit
	// vpAnchors are the active view's session anchors as the last paint laid
	// them out (plan 549); vpActiveAnchor is the reading-line anchor among
	// them (-1 when none), vpAnchorCursor the navigation cursor a click, a
	// list pick or an Alt+↑/↓ step set (-1 when none — the highlight then
	// follows the reading line), and vpAnchorHits the rail cells that paint
	// drew — click, press and hover resolve through shownScreen against
	// these. vpHoverAnchor is the anchor index under the pointer while
	// vpControlHover == hoverTargetAnchor, else -1.
	vpAnchors      []anchorEntry
	vpActiveAnchor int
	vpAnchorCursor int
	vpAnchorHits   []shownAnchor
	vpHoverAnchor  int
	// vpHoverProgress names the transcript token the pointer is on, as the
	// paint that showed it named it. A repaint resolves the highlight against
	// this name, not the screen index, so a streamed delta that scrolls the
	// line to another row cannot move the highlight onto a row the pointer
	// never touched.
	vpHoverProgress planDrawerHoverToken
	// vpNewMessages counts transcript messages that arrived in the visible view
	// while the user was scrolled away from the bottom, i.e. the ones they have
	// not seen. The floating control announces them ("1 new message (ctrl+End)
	// ↓"); reaching the bottom by any route clears the count.
	vpNewMessages int

	// Hardware cursor visibility tracking. DECTCEM show (\x1b[?25h) restarts the
	// terminal's blink timer in iTerm2/Terminal.app, so re-issuing it on every
	// repaint (which happens many times per second while the agent is streaming)
	// keeps the caret frozen in its "on" phase instead of blinking. To preserve
	// the native blink we only emit ?25h/?25l on actual visibility transitions;
	// when the caret stays visible at the same cell across frames we emit just
	// the cursor-position sequence (\x1b[<row>;<col>H), which does NOT reset the
	// blink phase. cursorScreenRow/Col are 1-based screen coords of the last
	// emitted caret position; 0 means "none / unknown".
	cursorShown     bool
	cursorScreenRow int
	cursorScreenCol int

	// Software cursor: when enabled, the hardware cursor is hidden (?25l)
	// and a reverse-video block is painted at the composer caret position
	// on each frame. macOS Terminal.app and iTerm2 restart the hardware
	// blink timer on continuous output, so during streaming the hardware
	// caret freezes solid in its "on" phase and never blinks. The software
	// cursor bypasses the terminal blink mechanism entirely;
	// cursorBlinkVisible is toggled by a 500ms ticker
	// (startCursorBlinkLocked) so the caret blinks at a steady rate
	// regardless of terminal output activity. EnableSoftwareCursor (called
	// from run.go after EnableViewportMode) activates this mode; existing
	// tests that call EnableViewportMode directly keep the hardware cursor.
	softwareCursor     bool
	cursorBlinkVisible bool
	cursorBlinkTicker  *time.Ticker
	cursorBlinkStop    chan struct{}

	// Text selection state. Anchors are stored in ABSOLUTE transcript-row
	// coordinates (not screen rows) so a selection stays pinned to its content
	// as the viewport scrolls. Composer rows are encoded in a separate sentinel
	// space (>= composerRowBase) since the composer is bottom-pinned and does
	// not scroll with the transcript.
	selectStartCol int
	selectStartRow int
	selectEndCol   int
	selectEndRow   int
	selectDidDrag  bool
	// selectDragging is true only while the left mouse button is held during a
	// selection (press -> release). It is the "active drag" indicator and drives
	// ONLY whether the hardware input cursor is hidden - decoupled from the
	// selection highlight so a released (persisted) selection keeps its
	// background while the composer cursor stays visible, matching a native
	// terminal. Reset to false on release and in selectClearLocked.
	selectDragging bool
	// selectCopied is the text the release of the current selection copied, ""
	// when it copied nothing (a selection an edit would take, or no text). Ctrl+C
	// then only drops a selection already on the clipboard. Reset with the
	// anchors: by a new press and in selectClearLocked.
	selectCopied string
	// publishedComposerSelection is the rune range of the composer buffer this
	// renderer last handed to the raw input reader (-1,-1 for none). The reader
	// owns that buffer, so a change of selection is the only news it gets; this
	// is what keeps a consumed range from being published again on the next
	// paint. See publishComposerSelectionLocked.
	publishedComposerSelection [2]int
	// vpScreens keeps the screens the last paints wrote (a ring; vpScreensNext
	// is the slot the next paint fills), so a mouse event is resolved against
	// the screen the user acted on rather than one painted while the event
	// waited (see shownScreen). lastPaintAt is the newest paint's timestamp,
	// kept strictly increasing: a streaming turn paints many times per clock
	// tick, and two paints sharing a timestamp — or a clock that reads slightly
	// backwards — would make screenAtLocked pick either of them, not the one
	// actually on the terminal.
	vpScreens     [shownScreensKept]shownScreen
	vpScreensNext int
	lastPaintAt   time.Time
	// vpPress is the gesture the left button is holding, from its press to its
	// release: a click acts on the press's screen, not the release's. A press
	// on the floating "Jump to bottom" control is held here too, apart from
	// transcript selection, so a button click never selects the row under it.
	vpPress       viewportPress
	lastClickTime time.Time
	lastClickCol  int
	lastClickRow  int
	// clickCount tracks rapid same-cell presses to distinguish single (1),
	// double (2, select word) and triple (3, select line) clicks. It cycles
	// 1->2->3->1 when consecutive presses land on the same cell within
	// doubleClickThreshold; any other press resets it to 1. vpClickSeq is the
	// screen the sequence's first press landed on: the word or line a double
	// or triple click selects is the one that press pointed at, even when
	// streamed rows moved it off the cell before the next press.
	clickCount int
	vpClickSeq shownScreen

	// Auto-scroll while drag-selecting past a viewport edge. autoScrollDir is
	// -1 (up), +1 (down), or 0 (idle); autoScrollStop signals the running
	// ticker goroutine to exit; autoScrollCol is the drag column the ticker
	// uses to extend the selection edge each step.
	autoScrollDir  int
	autoScrollStop chan struct{}
	autoScrollCol  int

	// Clipboard notification shown in the footer right side.
	clipNotification string
	clipNotifyTimer  *time.Timer

	// ctrlCExitHint is true while "Press Ctrl-C again to exit" stands in for
	// the footer's left side: from a Ctrl+C with nothing left to interrupt or
	// clear until ctrlCExitTimer takes it down (ShowCtrlCExitHint).
	ctrlCExitHint  bool
	ctrlCExitTimer *time.Timer

	// composerHint is the transient hint painted in the rows above the
	// composer's top rule (ShowComposerHint); composerHintNarrow replaces it
	// once it no longer fits one row; composerHintTimer takes the rows down
	// when their time is up, and composerHintGen makes a timer that fired
	// before Stop reached it unable to wipe a newer hint.
	composerHint       string
	composerHintNarrow string
	composerHintTimer  *time.Timer
	composerHintGen    uint64
}

type viewportBrowseState struct {
	ScrollOffset int
	Follow       bool
	NewMessages  int
}

// RendererBrowseState is browsing state, not conversation history. It can be
// saved independently and restored only after the transcript VMs have been
// rebuilt from durable events.
type RendererBrowseState struct {
	ActiveView string                             `json:"active_view,omitempty"`
	Views      map[string]RendererViewBrowseState `json:"views,omitempty"`
	Expanded   map[string][]int                   `json:"expanded,omitempty"`
}

type RendererViewBrowseState struct {
	ScrollOffset int  `json:"scroll_offset"`
	Follow       bool `json:"follow"`
	NewMessages  int  `json:"new_messages,omitempty"`
}

// Maximum rendered rows before the interactive viewport folds a retained block
// behind a clickable disclosure header.
const toolOutputMaxLines = 3

type StartupInfo struct {
	Version   string
	Directory string
}

type ComposerFooter struct {
	Model           string
	ReasoningEffort string
	Directory       string
	// ModelRowID is the configured row the Model label runs on. Two rows of
	// one provider/model pair are two models — twin rows share Model and still
	// swap the context window the footer's gauge is sized by — so the refresh
	// logic compares this beside the name. Not rendered.
	ModelRowID string
}

// ComposerTokenStats holds the live token figures shown on the right side of
// the composer footer.
type ComposerTokenStats struct {
	Active        bool
	InputTokens   int
	OutputTokens  int
	PercentLeft   int
	ContextWindow int
}

// ComposerTokenStatsByView is the footer's token budget kept per view, keyed by
// the view it belongs to ("" for the conversation's own, a roster key for a
// subagent's). A subagent's view answers the "how much context is left"
// question about that subagent, from that subagent's own window.
type ComposerTokenStatsByView map[string]ComposerTokenStats

func (m ComposerTokenStatsByView) get(view string) ComposerTokenStats {
	return m[strings.TrimSpace(view)]
}

func (m ComposerTokenStatsByView) set(view string, stats ComposerTokenStats) {
	m[strings.TrimSpace(view)] = stats
}

// SessionOutputRatesByView is the footer's output-rate readout kept per view,
// keyed by the view it belongs to ("" for the main agent's own conversation, a
// roster key for a subagent's). Each view renders the rate of the agent it
// shows.
type SessionOutputRatesByView map[string]float64

func (m SessionOutputRatesByView) get(view string) float64 {
	return m[strings.TrimSpace(view)]
}

func (m SessionOutputRatesByView) set(view string, rate float64) {
	m[strings.TrimSpace(view)] = rate
}

func NewRenderer(out io.Writer, err io.Writer) *Renderer {
	cwd, _ := os.Getwd()
	return newRendererAt(out, err, cwd)
}

// newRendererAt is NewRenderer for a caller that already knows the working
// directory. The viewport renders every block through a scratch renderer, so a
// width change builds one per block of the transcript under the lock; asking
// the OS for the directory each time would be two stat calls per block for a
// value the caller already has.
func newRendererAt(out io.Writer, err io.Writer, cwd string) *Renderer {
	if out == nil {
		out = io.Discard
	}
	if err == nil {
		err = out
	}
	return &Renderer{out: out, err: err, cwd: cwd, projectType: state.ProjectTypeCoding, vpHoverRow: -1, selectStartRow: -1, selectEndRow: -1, selectStartCol: -1, selectEndCol: -1, publishedComposerSelection: [2]int{-1, -1}, overlayFocusRow: -1, copyOnSelect: true, vpHoverAnchor: -1, vpActiveAnchor: -1, vpAnchorCursor: -1}
}

// OutputWriter returns a writer that puts status text on screen through the
// renderer. Interactive setup flows use it for text the user has to act on
// (notably the ChatGPT OAuth URL), which must survive long enough to be read.
//
// In viewport mode the renderer owns the alt screen and repaints it from its
// retained blocks, so the text is retained as a block rather than written at
// the cursor: a direct write lands wherever the last paint left the cursor and
// is erased by the next one, which for a login URL means it can disappear
// before the user has finished with it. Outside viewport mode there is no
// block model, so the bytes go straight out under the renderer's lock.
func (r *Renderer) OutputWriter() io.Writer {
	if r == nil {
		return io.Discard
	}
	return rendererOutputWriter{renderer: r}
}

type rendererOutputWriter struct {
	renderer *Renderer
}

func (w rendererOutputWriter) Write(p []byte) (int, error) {
	if w.renderer == nil {
		return len(p), nil
	}
	return w.renderer.writeStatusText(p)
}

func (r *Renderer) writeStatusText(p []byte) (int, error) {
	if r == nil {
		return len(p), nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.viewportMode {
		// Pre-styled text retained verbatim, exactly as the startup banner is.
		r.seedRawViewportLocked(string(p))
		return len(p), nil
	}
	if r.out == nil {
		return len(p), nil
	}
	return r.out.Write(p)
}

// Mu returns the renderer's mutex for external callers that need to
// serialize output with the renderer (e.g. rawSelector).
func (r *Renderer) Mu() *sync.Mutex {
	if r == nil {
		return nil
	}
	return &r.mu
}

// WithDiffTheme caches the terminal-background theme resolved before raw mode.
func (r *Renderer) WithDiffTheme(t DiffTheme) *Renderer {
	if r == nil {
		return nil
	}
	r.diffTheme = t
	return r
}

// WithWorkingDir caches the TUI launch cwd for path-relative rendering.
// layoutTermWidth is the screen width the renderer lays its output out for:
// the width it was given (a scratch renderer laying one block out for the
// viewport), or else the terminal's. Every render path reads its width here,
// never from the process-wide terminal size, so laying a block out at a width
// other than the terminal's changes nothing another goroutine can see.
func (r *Renderer) layoutTermWidth() int {
	if r != nil && r.layoutWidth > 0 {
		return r.layoutWidth
	}
	return termWidthOrDefault()
}

func (r *Renderer) WithWorkingDir(cwd string) *Renderer {
	if r == nil {
		return nil
	}
	r.cwd = strings.TrimSpace(cwd)
	return r
}

// DiffTheme returns the cached terminal-background theme.
func (r *Renderer) DiffTheme() DiffTheme {
	if r == nil {
		return DiffThemeUnknown
	}
	return r.diffTheme
}

func (r *Renderer) Banner(info StartupInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.viewportMode {
		// The card is retained as one block whose render branch lays it out
		// for the current width, so dragging the terminal edge reflows it
		// without a restart.
		r.appendFrameViewportLocked(Frame{Kind: FrameBannerInfo, Title: info.Version, Content: info.Directory, Final: true})
		return
	}
	RenderForebrainBanner(r.out, info)
}

// StartupHint is retained as a compatibility hook. The hint text is now
// rendered inside Banner; this method intentionally does nothing.
func (r *Renderer) StartupHint() {}

// StartupInfo is retained as a compatibility hook. Startup chrome (version,
// directory, shortcut hints) is now rendered as part of Banner; callers that
// still pass info here are no-ops.
func (r *Renderer) StartupInfo(StartupInfo) {}

// seedRawViewportLocked retains pre-styled text as a FrameRaw block and repaints,
// so startup chrome (banner/info/hint) lives inside the alt-screen transcript
// rather than on the hidden normal buffer. Caller holds r.mu.
func (r *Renderer) seedRawViewportLocked(text string) {
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(sgrPattern.ReplaceAllString(text, "")) == "" {
		return
	}
	r.appendFrameViewportLocked(Frame{Kind: FrameRaw, Content: text, Final: true})
}

func (r *Renderer) Newline() {
	// Viewport mode owns the screen; retained for run.go caller compatibility.
}

func (r *Renderer) RenderFrame(f Frame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendFrameViewportLocked(f)
}

// BeginBatch defers viewport repaints until the matching EndBatch. Wrap it
// around bulk frame appends (e.g. session replay of thousands of turns) so each
// append does not trigger a full O(blocks) paint - replay would otherwise be
// O(n^2) repaints and freeze the TUI. Nestable via a counter; the final
// EndBatch (count returns to 0) paints once. No-op when the renderer is nil or
// not in viewport mode (paintViewportLocked itself is a no-op then).
func (r *Renderer) BeginBatch() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.paintSuppressed++
	r.mu.Unlock()
}

// EndBatch ends a batch started by BeginBatch and, when the outermost batch
// closes, performs the single deferred repaint.
func (r *Renderer) EndBatch() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paintSuppressed > 0 {
		r.paintSuppressed--
	}
	if r.paintSuppressed == 0 {
		r.paintViewportLocked()
	}
}

func termWidthOrDefault() int {
	w, _, err := termSizeWithFallback()
	if err != nil || w <= 0 {
		return 80
	}
	return w
}

func termHeightOrDefault() int {
	_, h, err := termSizeWithFallback()
	if err != nil || h <= 0 {
		return 24
	}
	return h
}

func (r *Renderer) PrintError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendFrameViewportLocked(Frame{Kind: FrameError, Title: "error", Content: llm.ExplainError(err), Final: true})
}

// approvalGateHoldsNoCard reports whether the call an approval gates draws no
// card while it waits — the exit-plan gate (tool.ToolStepHoldsNoCard). The
// records about such a gate, its confirmation line and the plan review it
// asked for, have no parked card to sit above, so they keep the order they
// were produced in: right after the response that issued the call.
func approvalGateHoldsNoCard(actionKind string) bool {
	return tool.ToolStepHoldsNoCard(actionKind, "awaiting approval", "")
}

// PrintApprovalConfirmation writes the finished "✔ You approved …" line into
// the scrollback above the interactive composer, capped at maxLines visual
// lines (a truncated final line ends in an ellipsis and is intentionally not
// expandable). It clears the composer (and any transient status) first, so the
// line can never paint over it, then lets the composer repaint below via the
// next status tick / input render; relying on suppression timing alone would
// race the working-status redraw.
//
// agentID names the subagent whose tool call was authorised, and is empty for
// the conversation's own approvals. A subagent's confirmation is retained in
// that subagent's view, immediately above the call it authorises, because that
// is the only view the request itself was ever put in.
//
// aboveGatedCall lands the line above the parked tool block it answers, so
// "✔ You approved" reads before "● shell ran". A gate whose call holds no
// card (approvalGateHoldsNoCard) passes false: with no parked block to sit
// above, the line keeps the order it was produced in.
func (r *Renderer) PrintApprovalConfirmation(agentID, text string, maxLines int, aboveGatedCall bool) {
	if r == nil {
		return
	}
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendFrameViewportLocked(Frame{
		Kind:                 FrameStatus,
		Content:              strings.TrimSpace(sgrPattern.ReplaceAllString(text, "")),
		MaxDisplayLines:      maxLines,
		InsertBeforeLastTool: aboveGatedCall,
		AgentID:              strings.TrimSpace(agentID),
		Final:                true,
	})
}

// FinalizePendingTools marks any in-flight (running or awaiting-approval) tool
// block of the conversation's own view as canceled. It is called when a run is
// aborted (e.g. the user cancels a tool approval or interrupts the run with
// Ctrl+C) so the transcript reflects the final state instead of leaving a stale
// "Running" frame that never completes. Only affects viewport mode; in
// non-viewport mode the old frame is already printed and cannot be revised.
//
// Only the conversation's view: cancelling the conversation's turn says nothing
// about a subagent that keeps running behind it, and a card in that agent's view
// the cancel did not stop must not be marked canceled for it. A subagent's own
// stale cards are closed by its own ending — FinalizeAgentPendingTools.
func (r *Renderer) FinalizePendingTools() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.finalizePendingToolsVM(&r.vm) {
		return
	}
	// The primary transcript is what is drawn when no agent's view is on
	// screen; a removal anywhere else must leave the reader's own pointers
	// alone (see WithdrawDeadStreamBlocks).
	if r.activeView != "" {
		return
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// FinalizeAgentPendingTools is FinalizePendingTools for one subagent's view,
// called when an execution of it ends: nothing it started is still running or
// still waiting for an approval. A call the stop interrupted publishes its own
// completion first; a card that never gets one — a call stopped while it waited
// for an approval — would otherwise stay pending in the subagent's view for
// good, as a stopped run's would without FinalizePendingTools.
func (r *Renderer) FinalizeAgentPendingTools(agentID string) {
	agentID = strings.TrimSpace(agentID)
	if r == nil || agentID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vm := r.perAgentVM[agentID]
	if vm == nil || !r.finalizePendingToolsVM(vm) {
		return
	}
	// Only the view on screen has a pointer to move: a removal in a view the
	// reader is not looking at must not clear the hover row or the selection
	// they made in this one.
	if strings.TrimSpace(r.activeView) != agentID {
		return
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// finalizePendingToolsVM settles every card of one view that a stop left in
// flight, and removes the ones the stop left with nothing to say: a stopped ask
// names no subject and carries no output, so "Canceled / (no output)" would only
// repeat the run's own stop line (owner 2026-11-23). A card that names its call
// — "Canceled sleep 30" — is settled in place and stays.
func (r *Renderer) finalizePendingToolsVM(vm *viewModel) bool {
	changed := false
	kept := vm.blocks[:0]
	for _, b := range vm.blocks {
		if b.frame.Kind == FrameTool && toolStatusPending(b.frame) {
			meta := b.frame.ToolMeta
			meta.Status = "canceled"
			if strings.TrimSpace(meta.ToolName) == "" {
				meta.ToolName = strings.TrimSpace(b.frame.Title)
			}
			b.frame.ToolMeta = meta
			b.frame.Final = true
			// The head is rendered from the card's facts (plan 521E), so the
			// settlement rewrites them to the canceled call's facts: the old
			// renderer derived the canceled head from the meta at paint time,
			// and the frozen started-phase facts still say "Running".
			settled := tool.CardFactsFromMeta(meta, true)
			b.frame.Facts = &settled
			b.cache.valid = false
			changed = true
		}
		if b.frame.Kind == FrameTool && b.frame.Facts != nil && tool.StoppedCardSaysNothingFacts(*b.frame.Facts) {
			changed = true
			continue
		}
		kept = append(kept, b)
	}
	for i := len(kept); i < len(vm.blocks); i++ {
		vm.blocks[i] = nil
	}
	vm.blocks = kept
	return changed
}

// Transient status sources, highest priority first. A readiness wait is the
// most urgent thing on screen because it is what the reader is waiting on;
// an install the user confirmed from a language-server recommendation
// outranks the ordinary working line for the same reason: it is a foreground
// operation the user started.
const (
	transientSourceMCP     = "mcp"
	transientSourceLSP     = "lsp"
	transientSourceWorking = "working"
	// transientSourceAgentWorking is the subagents' own live line, shown in
	// their views. It is a source of its own rather than part of the
	// conversation's: its clock belongs to the subagents' executions, which
	// start and end on their own schedule, so a turn ending can neither stop
	// it nor restart it (plan SUBAGENT_WORKING_LINE_DECOUPLING).
	transientSourceAgentWorking = "agent-working"
	// transientSourceConnect is the line a /connect sign-in shows while the
	// login blocks.
	transientSourceConnect = "connect"
)

var transientSourcePriority = []string{
	transientSourceMCP,
	transientSourceLSP,
	transientSourceWorking,
	transientSourceAgentWorking,
}

// isTransientSourcePriority reports whether source is one this file knows, and
// so one the priority walk has already asked about.
func isTransientSourcePriority(source string) bool {
	for _, known := range transientSourcePriority {
		if source == known {
			return true
		}
	}
	return false
}

// RenderTransientStatus installs a fixed status line for one source: a producer
// that paints text of its own rather than a formatter evaluated per frame.
func (r *Renderer) RenderTransientStatus(source, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	r.installTransientStatus(source, func(string) string { return text })
}

// installTransientStatus makes render the source's live status line, and
// repaints so the new line is on screen immediately. Only that source is
// replaced: a line another producer installed stays live underneath.
func (r *Renderer) installTransientStatus(source string, render func(view string) string) {
	if r == nil || render == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transientSources == nil {
		r.transientSources = make(map[string]func(view string) string)
	}
	r.transientSources[source] = render
	r.transientActive = true
	r.syncTransientLocked()
	r.paintViewportLocked()
}

// transientStatusTextLocked renders the live status line for the view on
// screen: the line of the first source, in priority order, that has something
// to say about that view. Caller holds r.mu.
//
// A source yields to the next one by rendering nothing for the view being
// painted, which is what keeps the lines independent. The conversation's turn
// line has nothing to say inside a subagent's view, and the subagents' line has
// nothing to say in the conversation; asking only whether a source is live
// would let whichever is highest in the order hide the other's line for a view
// it never draws.
func (r *Renderer) transientStatusTextLocked() string {
	if !r.transientActive {
		return ""
	}
	view := r.activeView
	for _, source := range transientSourcePriority {
		if text := r.transientSourceTextLocked(source, view); text != "" {
			return text
		}
	}
	// A source this file does not know about still gets to show: an unknown
	// producer must not be silently invisible.
	for source := range r.transientSources {
		if isTransientSourcePriority(source) {
			continue
		}
		if text := r.transientSourceTextLocked(source, view); text != "" {
			return text
		}
	}
	return ""
}

// transientSourceTextLocked renders one source's line for view, "" when that
// source is not live or has nothing to say about it. Caller holds r.mu.
func (r *Renderer) transientSourceTextLocked(source, view string) string {
	render := r.transientSources[source]
	if render == nil {
		return ""
	}
	return render(view)
}

// syncTransientLocked refreshes whether any source holds a live line, which is
// the quick answer the paint path asks before it resolves one. Caller holds
// r.mu.
func (r *Renderer) syncTransientLocked() {
	r.transientActive = false
	for _, render := range r.transientSources {
		if render != nil {
			r.transientActive = true
			return
		}
	}
}

// FinishTransientStatus ends one source's status line. It ends only its own: a
// producer that finishes while another is still live leaves that one on screen
// instead of blanking the line for both of them.
func (r *Renderer) FinishTransientStatus(source string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishTransientLocked(source)
}

// FinishAllTransientStatus ends every source's line. For a session switch or a
// shutdown, where nothing that was on screen still applies.
func (r *Renderer) FinishAllTransientStatus() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transientSources = nil
	r.finishTransientLocked("")
}

// TransientStatusSourceLive reports whether one source currently has a line.
func (r *Renderer) TransientStatusSourceLive(source string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	render, ok := r.transientSources[source]
	return ok && render != nil
}

// StartTimedTransientStatus installs a source's live status line and drives its
// clock, returning the call that stops it. The formatter is evaluated on every
// paint — not once per tick — with the time elapsed since the line started, the
// spinner tick, and the view being painted, so the line is current and belongs
// to the transcript on screen no matter what triggered the repaint.
func (r *Renderer) StartTimedTransientStatus(source string, formatter transientStatusFormatter) func(finalText string) {
	if r == nil || formatter == nil {
		return func(string) {}
	}
	stop := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		started := time.Now()
		// The line this source has on screen for the view that was open when it
		// was last painted, and whether it has one at all yet.
		lastText := ""
		installed := false
		paint := func(tick int) {
			// A source that has nothing to say about the view on screen — the
			// subagents' clock while the conversation is open, five times a
			// second, for as long as they run — must not repaint the whole
			// viewport to draw the same nothing. A source whose line did change
			// still installs a formatter evaluated per paint, so opening another
			// view takes effect at once rather than on the next tick.
			r.mu.Lock()
			view := r.activeView
			r.mu.Unlock()
			text := formatter(time.Since(started), tick, view)
			if installed && text == lastText {
				return
			}
			lastText, installed = text, true
			r.installTransientStatus(source, func(view string) string {
				return formatter(time.Since(started), tick, view)
			})
		}
		tick := 0
		paint(tick)
		for {
			select {
			case finalText := <-stop:
				if text := strings.TrimSpace(finalText); text != "" {
					r.RenderTransientStatus(source, text)
				}
				return
			case <-ticker.C:
				tick++
				paint(tick)
			}
		}
	}()
	return func(finalText string) {
		select {
		case stop <- finalText:
		default:
		}
		<-done
	}
}

// transientStatusFormatter renders the live status line: the time elapsed since
// the line started, the spinner tick, and the view it is being painted into —
// empty for the conversation, a subagent's id inside that subagent's view.
type transientStatusFormatter func(elapsed time.Duration, tick int, view string) string

// finishTransientLocked drops one source's line (all of them when source is
// empty) and repaints when the line on screen changed. Caller holds r.mu.
func (r *Renderer) finishTransientLocked(source string) {
	if !r.transientActive && r.transientSources == nil {
		return
	}
	before := r.transientStatusTextLocked()
	if source == "" {
		r.transientSources = nil
	} else {
		delete(r.transientSources, source)
	}
	r.syncTransientLocked()
	if !r.viewportMode {
		return
	}
	// Compared as text, not as "was there a source at all": the line another
	// source paints may be the same sentence, and removing a source that was
	// silent for this view must not repaint the screen.
	if before != r.transientStatusTextLocked() {
		r.paintViewportLocked()
	}
}

func (r *Renderer) renderAssistant(f Frame) {
	contentWidth := r.layoutTermWidth() - lipgloss.Width("  ") - 1
	if contentWidth < 1 {
		contentWidth = 1
	}
	text := renderAssistantMarkdownWithWidth(normalizeAssistantText(f.Content), contentWidth, r.diffTheme)
	if text == "" {
		return
	}
	bullet := lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Bold(true).Render("●")
	_, _ = fmt.Fprintln(r.out, prefixLines(text, bullet+" ", "  "))
	_, _ = fmt.Fprintln(r.out)
}

func renderAssistantMarkdownWithWidth(raw string, maxWidth int, theme DiffTheme) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, softWrapSeparator, ""))
	if raw == "" {
		return ""
	}
	source := []byte(raw)
	doc := assistantMarkdown.Parser().Parse(mdtext.NewReader(source))
	rendered := trimMarkdownBlockBoundary(renderMarkdownBlocks(doc, source, maxWidth, theme))
	if strings.TrimSpace(rendered) == "" {
		return raw
	}
	return strings.ReplaceAll(rendered, softWrapSeparator, "\n")
}

// markedSpanColor draws a marked span. It is deliberately neither the code
// colour nor the accent the tool header uses, so a mark cannot be mistaken for
// either the quoted text's own code spans or the card's chrome.
const markedSpanColor = "114"

func insideBlockquote(node mdast.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if _, quoted := parent.(*mdast.Blockquote); quoted {
			return true
		}
	}
	return false
}

func trimMarkdownBlockBoundary(rendered string) string {
	return strings.Trim(rendered, "\r\n")
}

func renderMarkdownBlocks(parent mdast.Node, source []byte, maxWidth int, theme DiffTheme) string {
	blocks := make([]string, 0, parent.ChildCount())
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		block := trimMarkdownBlockBoundary(renderMarkdownBlock(child, source, maxWidth, theme))
		if strings.TrimSpace(block) == "" {
			continue
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n")
}

func renderMarkdownBlock(node mdast.Node, source []byte, maxWidth int, theme DiffTheme) string {
	switch n := node.(type) {
	case *mdast.Heading:
		text := strings.TrimSpace(renderMarkdownInlineChildren(n, source))
		if text == "" {
			return ""
		}
		return lipgloss.NewStyle().Bold(true).Render(wrapMarkdownText(text, maxWidth))
	case *mdast.Paragraph:
		return wrapMarkdownText(strings.TrimSpace(renderMarkdownInlineChildren(n, source)), maxWidth)
	case *mdast.TextBlock:
		return wrapMarkdownText(strings.TrimSpace(renderMarkdownInlineChildren(n, source)), maxWidth)
	case *mdast.Blockquote:
		// "> " marks a line of quoted text. The rows a long quoted line spills
		// onto are the terminal's width showing, not lines of the quote, so
		// they align under the marker instead of each claiming one: a reader
		// counts the quoted lines by counting the markers, and a wrapped line
		// that took a second marker read as a second line of the file.
		return prefixMarkdownRows(renderMarkdownBlocks(n, source, markdownChildWidth(maxWidth, "> "), theme), "> ", "> ", "  ")
	case *mdast.List:
		return renderMarkdownList(n, source, maxWidth, theme)
	case *extast.Table:
		return renderMarkdownTable(n, source, maxWidth)
	case *mdast.FencedCodeBlock:
		return renderMarkdownCodeBlock(codeBlockLanguage(n, source), blockLinesText(n.Lines(), source), maxWidth, theme)
	case *mdast.CodeBlock:
		return renderMarkdownCodeBlock("", blockLinesText(n.Lines(), source), maxWidth, theme)
	case *mdast.ThematicBreak:
		return "----------"
	default:
		if node.Type() == mdast.TypeInline {
			return strings.TrimSpace(renderMarkdownInline(node, source))
		}
		if node.HasChildren() {
			return renderMarkdownBlocks(node, source, maxWidth, theme)
		}
		if lines := node.Lines(); lines != nil {
			return strings.TrimSpace(blockLinesText(lines, source))
		}
		return strings.TrimSpace(string(node.Text(source)))
	}
}

func renderMarkdownList(list *mdast.List, source []byte, maxWidth int, theme DiffTheme) string {
	items := make([]string, 0, list.ChildCount())
	index := list.Start
	if index <= 0 {
		index = 1
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		prefix := "- "
		if list.IsOrdered() {
			prefix = fmt.Sprintf("%d. ", index)
			index++
		}
		content := renderMarkdownListItem(item, prefix, source, maxWidth, theme)
		if strings.TrimSpace(content) == "" {
			continue
		}
		items = append(items, content)
	}
	return strings.Join(items, "\n")
}

func renderMarkdownListItem(item mdast.Node, prefix string, source []byte, maxWidth int, theme DiffTheme) string {
	blocks := make([]string, 0, item.ChildCount())
	childWidth := markdownChildWidth(maxWidth, prefix)
	for child := item.FirstChild(); child != nil; child = child.NextSibling() {
		block := trimMarkdownBlockBoundary(renderMarkdownBlock(child, source, childWidth, theme))
		if strings.TrimSpace(block) == "" {
			continue
		}
		blocks = append(blocks, block)
	}
	if len(blocks) == 0 {
		return ""
	}
	first := prefixLines(blocks[0], prefix, strings.Repeat(" ", len(prefix)))
	if len(blocks) == 1 {
		return first
	}
	rest := make([]string, 0, len(blocks)-1)
	indent := strings.Repeat(" ", len(prefix))
	for _, block := range blocks[1:] {
		rest = append(rest, prefixLines(block, indent, indent))
	}
	return first + "\n" + strings.Join(rest, "\n")
}

// softWrapSeparator joins the rows one line was soft-wrapped onto, where a real
// line break joins two lines.
//
// A wrap is the terminal's doing, not the text's, and a marker that belongs to
// a line — a blockquote's "> ", a list item's bullet — must not be repeated on
// the rows a long line happened to spill onto. Nothing downstream can tell the
// two apart once both are a newline, so the distinction is carried until the
// markers are applied and resolved into newlines on the way out, by
// renderAssistantMarkdownWithWidth. The source is stripped of the separator
// before parsing, so a rune in the text can never be mistaken for one.
const softWrapSeparator = "\x00"

// wrapMarkdownText soft-wraps rendered inline text to maxWidth so it never runs
// past the content padding into the terminal's own autowrap. maxWidth <= 0 means
// "no cap" (width unknown). Each source line is wrapped independently so explicit
// hard breaks are preserved.
func wrapMarkdownText(text string, maxWidth int) string {
	if maxWidth <= 0 || text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	wrapped := make([]string, 0, len(lines))
	for _, line := range lines {
		wrapped = append(wrapped, strings.Join(wrapCardLine(line, maxWidth), softWrapSeparator))
	}
	return strings.Join(wrapped, "\n")
}

func renderMarkdownCodeBlock(lang string, body string, maxWidth int, theme DiffTheme) string {
	body = strings.TrimRight(body, "\n")
	lang = strings.TrimSpace(lang)
	if strings.TrimSpace(body) == "" {
		if lang == "" {
			return ""
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Render("[" + lang + "]")
	}

	lines := strings.Split(body, "\n")

	// Resolve syntax highlighting lexer and style.
	lexer := resolveCodeBlockLexer(lang, theme)
	st := resolveCodeStyle(theme)

	// No line-number gutter here. A fenced block in a message is code the user
	// is meant to copy and run, and a gutter travels with the selection and has
	// to be stripped by hand. Numbers stay where they identify a position the
	// reader needs: diff rows and read_file output.
	codeMaxWidth := maxWidth - lipgloss.Width("    ")
	if codeMaxWidth < 10 {
		codeMaxWidth = 10
	}

	parts := make([]string, 0, len(lines)+1)

	// Language label.
	if lang != "" {
		label := lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Render("[" + lang + "]")
		parts = append(parts, label)
	}

	fg := plainSyntaxBrightnessFor(theme)
	for _, line := range lines {
		// Wrap raw text before highlighting so width measurement is
		// ANSI-free (wrapCardLine is ANSI-aware, but wrapping first is
		// consistent with formatHighlightedToolOutput).
		wrapped := wrapCardLine(line, codeMaxWidth)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		for _, segment := range wrapped {
			highlighted := segment
			if lexer != nil && st != nil && strings.TrimSpace(segment) != "" {
				if h := highlightCodeLine(segment, lexer, st, fg); h != "" {
					highlighted = h
				}
			}
			parts = append(parts, ensureTrailingANSIReset("    "+highlighted))
		}
	}

	return strings.Join(parts, "\n")
}

func ensureTrailingANSIReset(line string) string {
	if !strings.Contains(line, "\x1b[") || strings.HasSuffix(line, sharedBlockReset) {
		return line
	}
	return line + sharedBlockReset
}

// resolveCodeBlockLexer returns a chroma lexer for a markdown fenced-code-block
// language tag, or nil when colour is disabled or the language is unrecognized.
func resolveCodeBlockLexer(lang string, theme DiffTheme) chroma.Lexer {
	if noColorActive() {
		return nil
	}
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return nil
	}
	// Normalize common aliases that differ between markdown fence tags and
	// chroma's registered lexer names.
	switch strings.ToLower(lang) {
	case "js":
		lang = "javascript"
	case "ts":
		lang = "typescript"
	case "jsx":
		lang = "javascript"
	case "tsx":
		lang = "typescript"
	case "sh", "zsh":
		lang = "bash"
	case "yml":
		lang = "yaml"
	case "dockerfile", "docker":
		lang = "docker"
	case "make", "makefile":
		lang = "makefile"
	case "rs":
		lang = "rust"
	case "cpp", "c++":
		lang = "cpp"
	case "csharp", "c#":
		lang = "csharp"
	case "fsharp", "fs":
		lang = "fsharp"
	case "rb":
		lang = "ruby"
	case "py":
		lang = "python"
	case "md", "markdown":
		lang = "markdown"
	case "txt", "text", "plain", "plaintext":
		return nil // no highlighting for plain text
	}
	lexer := lexers.Get(lang)
	if lexer == nil {
		// Fall back: treat the language tag as a file extension.
		lexer = lexers.Match("." + lang)
	}
	if lexer == nil {
		return nil
	}
	return chroma.Coalesce(lexer)
}

func renderMarkdownTable(table *extast.Table, source []byte, maxWidth int) string {
	if table == nil {
		return ""
	}
	var header []string
	rows := make([][]string, 0, table.ChildCount())
	for child := table.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *extast.TableHeader:
			header = renderMarkdownTableCells(n, source)
		case *extast.TableRow:
			row := renderMarkdownTableCells(n, source)
			if len(row) > 0 {
				rows = append(rows, row)
			}
		}
	}
	if len(header) == 0 && len(rows) == 0 {
		return ""
	}
	return formatMarkdownTable(header, rows, table.Alignments, maxWidth)
}

func renderMarkdownTableCells(row mdast.Node, source []byte) []string {
	cells := make([]string, 0, row.ChildCount())
	for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
		text := strings.TrimSpace(renderMarkdownInlineChildren(cell, source))
		cells = append(cells, text)
	}
	return cells
}

func formatMarkdownTable(header []string, rows [][]string, aligns []extast.Alignment, maxWidth int) string {
	colCount := len(header)
	for _, row := range rows {
		if len(row) > colCount {
			colCount = len(row)
		}
	}
	if colCount == 0 {
		return ""
	}
	widths := make([]int, colCount)
	for i := 0; i < colCount; i++ {
		if i < len(header) {
			widths[i] = markdownCellWidth(header[i])
		}
		for _, row := range rows {
			if i < len(row) {
				if w := markdownCellWidth(row[i]); w > widths[i] {
					widths[i] = w
				}
			}
		}
		if widths[i] == 0 {
			widths[i] = 1
		}
	}
	if maxWidth > 0 && markdownTableWidth(widths) > maxWidth {
		widths = fitMarkdownTableWidths(widths, maxWidth)
	}
	lines := make([]string, 0, len(rows)+3)
	if len(header) > 0 {
		lines = append(lines, formatMarkdownTableRows(header, widths, aligns)...)
		lines = append(lines, formatMarkdownTableDivider(widths, aligns))
	}
	for _, row := range rows {
		lines = append(lines, formatMarkdownTableRows(row, widths, aligns)...)
	}
	return strings.Join(lines, "\n")
}

func formatMarkdownTableRows(cells []string, widths []int, aligns []extast.Alignment) []string {
	wrapped := make([][]string, len(widths))
	rowCount := 1
	for i := range widths {
		value := ""
		if i < len(cells) {
			value = cells[i]
		}
		wrapped[i] = wrapMarkdownTableCell(value, widths[i])
		if len(wrapped[i]) > rowCount {
			rowCount = len(wrapped[i])
		}
	}
	rows := make([]string, 0, rowCount)
	for rowIdx := 0; rowIdx < rowCount; rowIdx++ {
		parts := make([]string, len(widths))
		for i := range widths {
			value := ""
			if rowIdx < len(wrapped[i]) {
				value = wrapped[i][rowIdx]
			}
			parts[i] = " " + alignMarkdownTableCell(value, widths[i], tableAlignmentAt(aligns, i)) + " "
		}
		rows = append(rows, "|"+strings.Join(parts, "|")+"|")
	}
	return rows
}

func formatMarkdownTableDivider(widths []int, aligns []extast.Alignment) string {
	parts := make([]string, len(widths))
	for i, width := range widths {
		fill := strings.Repeat("-", width+2)
		switch tableAlignmentAt(aligns, i) {
		case extast.AlignLeft:
			if len(fill) >= 2 {
				fill = ":" + fill[1:]
			}
		case extast.AlignRight:
			if len(fill) >= 2 {
				fill = fill[:len(fill)-1] + ":"
			}
		case extast.AlignCenter:
			if len(fill) >= 2 {
				fill = ":" + fill[1:len(fill)-1] + ":"
			}
		}
		parts[i] = fill
	}
	return "|" + strings.Join(parts, "|") + "|"
}

func alignMarkdownTableCell(value string, width int, align extast.Alignment) string {
	cellWidth := markdownCellWidth(value)
	if cellWidth >= width {
		return value
	}
	padding := width - cellWidth
	switch align {
	case extast.AlignRight:
		return strings.Repeat(" ", padding) + value
	case extast.AlignCenter:
		left := padding / 2
		right := padding - left
		return strings.Repeat(" ", left) + value + strings.Repeat(" ", right)
	default:
		return value + strings.Repeat(" ", padding)
	}
}

func wrapMarkdownTableCell(value string, width int) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return []string{""}
	}
	if width < 1 {
		width = 1
	}
	return wrapCardLine(value, width)
}

func markdownCellWidth(value string) int {
	return runewidth.StringWidth(sgrPattern.ReplaceAllString(value, ""))
}

func markdownTableWidth(widths []int) int {
	if len(widths) == 0 {
		return 0
	}
	total := 1
	for _, width := range widths {
		total += width + 3
	}
	return total
}

func fitMarkdownTableWidths(widths []int, maxWidth int) []int {
	out := append([]int(nil), widths...)
	if len(out) == 0 || maxWidth <= 0 {
		return out
	}
	budget := maxWidth - (3*len(out) + 1)
	if budget < len(out) {
		budget = len(out)
	}
	for markdownWidthsSum(out) > budget {
		maxWidth := 1
		secondMax := 1
		countMax := 0
		for _, width := range out {
			switch {
			case width > maxWidth:
				secondMax = maxWidth
				maxWidth = width
				countMax = 1
			case width == maxWidth:
				countMax++
			case width > secondMax:
				secondMax = width
			}
		}
		if maxWidth <= 1 || countMax == 0 {
			break
		}
		needed := markdownWidthsSum(out) - budget
		step := (needed + countMax - 1) / countMax
		if capStep := maxWidth - maxInt(secondMax, 1); step > capStep {
			step = capStep
		}
		if step < 1 {
			step = 1
		}
		for i, width := range out {
			if width != maxWidth {
				continue
			}
			out[i] = maxInt(1, width-step)
		}
	}
	return out
}

func markdownWidthsSum(widths []int) int {
	total := 0
	for _, width := range widths {
		total += width
	}
	return total
}

func markdownChildWidth(maxWidth int, prefix string) int {
	if maxWidth <= 0 {
		return 0
	}
	width := maxWidth - lipgloss.Width(prefix)
	if width < 1 {
		return 1
	}
	return width
}

func tableAlignmentAt(aligns []extast.Alignment, idx int) extast.Alignment {
	if idx < 0 || idx >= len(aligns) {
		return extast.AlignNone
	}
	return aligns[idx]
}

func codeBlockLanguage(block *mdast.FencedCodeBlock, source []byte) string {
	if block == nil {
		return ""
	}
	return strings.TrimSpace(string(block.Language(source)))
}

func blockLinesText(lines *mdtext.Segments, source []byte) string {
	if lines == nil || lines.Len() == 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i < lines.Len(); i++ {
		segment := lines.At(i)
		b.Write(segment.Value(source))
	}
	return strings.ReplaceAll(b.String(), "\r", "")
}

func renderMarkdownInlineChildren(node mdast.Node, source []byte) string {
	var b strings.Builder
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		b.WriteString(renderMarkdownInline(child, source))
	}
	return collapseMarkdownWhitespace(b.String())
}

func renderMarkdownInline(node mdast.Node, source []byte) string {
	switch n := node.(type) {
	case *mdast.Text:
		text := markdownTextValue(n.Segment.Value(source), n.IsRaw())
		switch {
		case n.HardLineBreak():
			return text + "\n"
		case n.SoftLineBreak():
			return text + " "
		default:
			return text
		}
	case *mdast.String:
		return markdownTextValue(n.Value, n.IsRaw())
	case *mdast.CodeSpan:
		text := collapseMarkdownWhitespace(renderMarkdownInlineChildren(n, source))
		if text == "" {
			return ""
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(inlineCodeColor)).Render(text)
	case *mdast.Emphasis:
		text := renderMarkdownInlineChildren(n, source)
		if text == "" {
			return ""
		}
		style := lipgloss.NewStyle()
		if n.Level >= 2 {
			style = style.Bold(true)
			// Strong emphasis inside a quote is how a tool marks a span of
			// quoted evidence — the term that recalled a memory, in the search
			// card. It gets a colour of its own because the rest of the quote
			// is escaped literal text drawn in the body colour, so bold alone
			// would be the only thing separating the mark from the line it sits
			// in. Emphasis outside a quote is ordinary prose and stays
			// uncoloured.
			if insideBlockquote(n) {
				style = style.Foreground(lipgloss.Color(markedSpanColor))
			}
		} else {
			style = style.Italic(true)
		}
		return style.Render(text)
	case *mdast.Link:
		label := collapseMarkdownWhitespace(renderMarkdownInlineChildren(n, source))
		dest := strings.TrimSpace(string(n.Destination))
		if label == "" {
			return dest
		}
		if dest == "" || label == dest {
			return label
		}
		return label + " (" + dest + ")"
	case *mdast.AutoLink:
		return strings.TrimSpace(string(n.Label(source)))
	case *mdast.Image:
		label := collapseMarkdownWhitespace(renderMarkdownInlineChildren(n, source))
		dest := strings.TrimSpace(string(n.Destination))
		switch {
		case label != "" && dest != "":
			return label + " <" + dest + ">"
		case label != "":
			return label
		default:
			return dest
		}
	case *mdast.RawHTML:
		return collapseMarkdownWhitespace(string(node.Text(source)))
	default:
		return renderMarkdownInlineChildren(node, source)
	}
}

// markdownTextValue is the text a run of Markdown says, as opposed to the
// source it is written as: a backslash before a punctuation character is the
// author saying "this one is not markup", and the character alone is what the
// reader is meant to see. Text a parser marked raw — the inside of a code span
// or of inline HTML — is exempt, because Markdown does not read escapes there
// either.
//
// A renderer that skips this shows a backslash that is not in the document, and
// the only way to put a literal asterisk or underscore on screen stops working:
// a tool quoting a file verbatim has to escape what it quotes, and a path like
// "chatibs_claw_client" is then either shown with backslashes or, unescaped,
// silently italicized into a path that does not exist.
func markdownTextValue(value []byte, raw bool) string {
	if raw {
		return string(value)
	}
	return string(util.UnescapePunctuations(value))
}

func collapseMarkdownWhitespace(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	for i, line := range lines {
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// prefixLines indents text: firstPrefix on the first row, restPrefix on every
// other one. Rows a line was soft-wrapped onto take restPrefix like any other
// row — a wrapped list item lines up under its bullet — and stay marked as
// wraps, so an enclosing block can still tell them from real lines.
func prefixLines(text string, firstPrefix string, restPrefix string) string {
	return prefixMarkdownRows(text, firstPrefix, restPrefix, restPrefix)
}

// prefixMarkdownRows indents text with one prefix for the first row, one for
// each further line, and one for the rows a line was soft-wrapped onto.
func prefixMarkdownRows(text string, firstPrefix, linePrefix, wrapPrefix string) string {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(text) + 8)
	for lineIndex, line := range strings.Split(text, "\n") {
		if lineIndex > 0 {
			out.WriteString("\n")
		}
		for wrapIndex, row := range strings.Split(line, softWrapSeparator) {
			switch {
			case wrapIndex > 0:
				out.WriteString(softWrapSeparator)
				out.WriteString(wrapPrefix)
			case lineIndex > 0:
				out.WriteString(linePrefix)
			default:
				out.WriteString(firstPrefix)
			}
			out.WriteString(row)
		}
	}
	return out.String()
}

// mdFence tracks whether a Markdown body is inside a fenced code block. It uses
// the renderer's character and length rules (goldmark's parser/fcode_block.go:
// a run of three or more backticks or tildes opens; a backtick fence's info
// string may not contain a backtick; only the same character with a run at
// least as long as the opener's, followed by nothing but spaces, closes).
//
// Indentation is deliberately *not* part of the rule here. The renderer also
// requires a fence to sit at less than four spaces of indent, but this pre-pass
// runs on raw assistant text, before list context is resolved: a fence nested in
// a list item is indented past four and is still a fence
// (TestNormalizeAssistantTextPreservesCodeFenceIndent pins exactly that). What
// went wrong before was the character/length half — deciding "inside a fence"
// with strings.HasPrefix(line, "```") desynchronises at the first fence the
// block quotes or at a ~~~ fence, and the normalizer then strips the indentation
// of code lines while leaving prose indented.
type mdFence struct {
	char   byte
	length int
	open   bool
}

// step feeds the next line and reports whether the line is a fence delimiter.
// Content lines are recognised with inside(); the normalizer treats delimiters
// like prose and strips their common indent too.
func (f *mdFence) step(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" || (trimmed[0] != '`' && trimmed[0] != '~') {
		return false
	}
	ch := trimmed[0]
	run := 0
	for run < len(trimmed) && trimmed[run] == ch {
		run++
	}
	if run < 3 {
		return false
	}
	rest := strings.TrimSpace(trimmed[run:])
	if !f.open {
		if ch == '`' && strings.Contains(rest, "`") {
			return false
		}
		f.char, f.length, f.open = ch, run, true
		return true
	}
	if ch != f.char || run < f.length || rest != "" {
		return false
	}
	f.open = false
	return true
}

func (f *mdFence) inside() bool { return f.open }

func normalizeAssistantText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r", "")
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	if normalizeShiftedAssistantBody(lines) {
		return strings.Join(lines, "\n")
	}
	var fence mdFence
	minIndent := -1
	for _, line := range lines {
		if fence.step(line) {
			indent := leadingIndentPrefix(line)
			if minIndent == -1 || len(indent) < minIndent {
				minIndent = len(indent)
			}
			continue
		}
		if fence.inside() || strings.TrimSpace(line) == "" {
			continue
		}
		indent := leadingIndentPrefix(line)
		if minIndent == -1 || len(indent) < minIndent {
			minIndent = len(indent)
		}
	}
	if minIndent <= 0 {
		return strings.Join(lines, "\n")
	}
	fence = mdFence{}
	for i, line := range lines {
		if fence.step(line) {
			lines[i] = trimLeadingPrefix(line, minIndent)
			continue
		}
		if fence.inside() || strings.TrimSpace(line) == "" {
			continue
		}
		lines[i] = trimLeadingPrefix(line, minIndent)
	}
	return strings.Join(lines, "\n")
}

func normalizeShiftedAssistantBody(lines []string) bool {
	firstContent := -1
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			firstContent = i
			break
		}
	}
	if firstContent == -1 || firstContent >= len(lines)-1 {
		return false
	}
	if len(leadingIndentPrefix(lines[firstContent])) != 0 {
		return false
	}
	bodyStart := -1
	for i := firstContent + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if len(leadingIndentPrefix(lines[i])) == 0 {
			return false
		}
		bodyStart = i
		break
	}
	if bodyStart == -1 {
		return false
	}
	var fence mdFence
	minIndent := -1
	for i := bodyStart; i < len(lines); i++ {
		line := lines[i]
		indent := len(leadingIndentPrefix(line))
		if fence.step(line) {
			if minIndent == -1 || indent < minIndent {
				minIndent = indent
			}
			continue
		}
		if fence.inside() || strings.TrimSpace(line) == "" {
			continue
		}
		if indent == 0 {
			return false
		}
		if minIndent == -1 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent <= 0 {
		return false
	}
	fence = mdFence{}
	for i := bodyStart; i < len(lines); i++ {
		if fence.step(lines[i]) {
			lines[i] = trimLeadingPrefix(lines[i], minIndent)
			continue
		}
		if fence.inside() || strings.TrimSpace(lines[i]) == "" {
			continue
		}
		lines[i] = trimLeadingPrefix(lines[i], minIndent)
	}
	return true
}

func leadingIndentPrefix(line string) string {
	i := 0
	for i < len(line) {
		if line[i] != ' ' && line[i] != '\t' {
			break
		}
		i++
	}
	return line[:i]
}

func trimLeadingPrefix(line string, n int) string {
	if n <= 0 || line == "" {
		return line
	}
	i := 0
	for i < len(line) && i < n {
		if line[i] != ' ' && line[i] != '\t' {
			break
		}
		i++
	}
	return line[i:]
}

// renderCompactFrame renders transcript activity as a dense CLI stream rather
// than a bordered card.
func (r *Renderer) renderCompactFrame(f Frame, fallbackTitle string, color string) {
	title := strings.TrimSpace(f.Title)
	if title == "" {
		title = strings.TrimSpace(fallbackTitle)
	}
	content := strings.TrimSpace(f.Content)
	if toolStatusFailed(f) {
		content = normalizeFailedToolContent(title, content)
	}
	if content == "" && title == "" {
		return
	}
	summary := strings.TrimSpace(f.Summary)

	lineColor := color
	markerGlyph := "●"
	if m := strings.TrimSpace(f.Marker); m != "" {
		// A card that names its own mark carries it in place of the kind's
		// dot: a peer message's direction arrow is what the card is, so the
		// dot in front of it would be a second icon saying nothing. State
		// glyphs below are a tool card's business and never coexist with it.
		markerGlyph = m
	}
	var actionColor string
	if f.Kind == FrameTool {
		lineColor = toolHeaderColor(f)
		actionColor = lineColor

		// Plan-mode tools get a distinct diamond marker.
		lowerTitle := strings.ToLower(strings.TrimSpace(title))
		switch {
		case lowerTitle == "enter_plan_mode" || lowerTitle == "exit_plan_mode":
			markerGlyph = "◆"
		case toolStatusCanceled(f):
			// Canceled tools use a hollow circle - the tool was never executed,
			// so it shouldn't look like a completed (filled) call.
			markerGlyph = "○"
		case skillCardStatus(f) == "failed":
			// A failed skill load is a definite failure, the same signal the
			// compaction notice and a failed fanout task carry.
			markerGlyph = "✗"
		case toolStatusRunning(f):
			// Animate the running-tool marker with a Braille spinner that rotates
			// on each repaint. r.spinnerPhase is the live phase in
			// viewport mode (the scratch renderer in renderFrameLines inherits it).
			markerGlyph = spinnerGlyphs[r.spinnerPhase%len(spinnerGlyphs)]
		case toolStatusAwaitingApproval(f):
			// A call parked at its gate is not running and not done: the open
			// circle the folded header already draws, so one card reads the same
			// either way.
			markerGlyph = "○"
		case lowerTitle == "peer_send" && toolStatusFailed(f):
			// A failed send is a definite failure: the ✗ a failed skill load
			// carries.
			markerGlyph = "✗"
		case lowerTitle == "peer_send" && peerSendWentOut(f):
			// A message that went out points away from this transcript. A call
			// still running, parked at its approval, refused at that approval,
			// or abandoned keeps its own marker: ↗ there would say it had been
			// sent.
			markerGlyph = "↗"
		}
	}
	bulletStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(lineColor)).Bold(true)
	actionStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(actionColor)).Bold(true)
	targetStyle := lipgloss.NewStyle()
	suffixStyle := lipgloss.NewStyle().Faint(true)
	summaryStyle := lipgloss.NewStyle().Faint(true)
	if f.Kind == FrameTool {
		// Keep every segment of a tool header on the same semantic foreground.
		// In particular, target and duration must not fall back to the terminal's
		// default white/dim styling while the action and folded header are colored.
		headerPartStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(lineColor))
		targetStyle = headerPartStyle
		suffixStyle = headerPartStyle
		summaryStyle = headerPartStyle
	}

	// Style A: "● Action  target  suffix"
	if f.Kind == FrameTool {
		action, target, suffix := toolDisplayParts(f, summary, r.cwd)
		line := bulletStyle.Render(markerGlyph)
		if action != "" {
			line += " " + actionStyle.Render(action)
		}
		if target != "" {
			line += " " + targetStyle.Render(target)
		}
		if suffix != "" {
			line += " " + suffixStyle.Render(suffix)
		}
		// A wrapped header continues under "  │ " in every state. The folded
		// header foldBlock rebuilds always wraps under that gutter, so a running
		// card that continued under bare spaces instead lost its rule, or grew
		// one mid-run, depending on which of the two paths painted it.
		_, _ = fmt.Fprintln(r.out, wrapCardHeader(line, lineColor, r.layoutTermWidth()))
	} else {
		line := bulletStyle.Render(markerGlyph)
		if title != "" {
			line += " " + actionStyle.Render(title)
		}
		if summary != "" {
			line += " " + summaryStyle.Render(summary)
		}
		_, _ = fmt.Fprintln(r.out, wrapCardHeader(line, lineColor, r.layoutTermWidth()))
	}

	// A head-only card (tool.ToolStepHeadOnly: present_files, memory citations)
	// never draws a body under its head — no recorded rows, no error, and no
	// "(no output)" placeholder an empty body would otherwise earn.
	if f.Kind == FrameTool && tool.ToolStepHeadOnly(title) {
		_, _ = fmt.Fprintln(r.out)
		return
	}

	if f.Kind == FrameTool && strings.EqualFold(strings.TrimSpace(f.ToolMeta.PreviewKind), "image") {
		// An image step has no text body: one marker line naming the file, its
		// pixel and encoded sizes, and the key that opens it. It never falls
		// through to a JSON dump — the facts are already the one line.
		_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(imagePreviewFrameLine(f.ToolMeta), r.layoutTermWidth()))
		_, _ = fmt.Fprintln(r.out)
		return
	}

	if f.Kind == FrameTool && isMCPToolTitle(title) && toolStatusPending(f) {
		// MCP start notifications carry the call arguments in Content so the
		// header can summarize them. They are not tool output; while the call is
		// still pending, keep the block header-only and wait for the completion
		// notification before rendering a body.
		_, _ = fmt.Fprintln(r.out)
		return
	}

	// A Skill card owns its whole body. Loading shows nothing but the header;
	// the terminal states carry the shared semantic body ("Loaded from …" /
	// "Failed to load from …" plus the raw error) with the absolute path
	// shortened against the project root. Anything else about a skill frame —
	// a status outside the three reachable ones — falls through to the
	// ordinary tool rendering instead of landing in the success template.
	switch skillCardStatus(f) {
	case "loading":
		_, _ = fmt.Fprintln(r.out)
		return
	case "completed", "failed":
		// The TUI's process directory is its project root (R2), so the
		// renderer's cached launch cwd IS the root skill paths shorten
		// against — no walk up to a .git ancestor.
		projectRoot := strings.TrimSpace(r.cwd)
		// No Faint here. formatToolOutputBlock already paints every tool's
		// output block in one foreground, so a Faint wrapper on top of it made
		// the skill body the only output in the transcript rendered at two
		// levels of dimming — visibly darker than the shell, read and edit
		// output right above it. This body is ordinary tool output and reads at
		// the same brightness as the rest.
		//
		// D4: the body is wrapped exactly once, by formatToolOutputBlock at
		// the output block's own (prefix-aware) width. Wrapping here first and
		// letting it re-wrap the fragments broke long paths twice —
		// "…/cont/ext-rest/ore/SKILL.md" chips on three lines.
		body := shortenSkillLoadPaths(content, projectRoot)
		_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(body, r.layoutTermWidth()))
		_, _ = fmt.Fprintln(r.out)
		return
	}

	if content == "" {
		if f.Kind == FrameTool {
			if !toolStatusPending(f) {
				if strings.EqualFold(title, "exit_plan_mode") && toolStatusDenied(f) {
					content = lipgloss.NewStyle().Faint(true).Render(toolNoOutputText)
					content = wrapCardContent(content, maxCardContentWidth(r.layoutTermWidth())-2)
					_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(content, r.layoutTermWidth()))
					_, _ = fmt.Fprintln(r.out)
					return
				}
				if strings.EqualFold(title, "enter_plan_mode") {
					_, _ = fmt.Fprintln(r.out)
					return
				}
				if strings.EqualFold(title, "exit_plan_mode") {
					_, _ = fmt.Fprintln(r.out)
					return
				}
				// A refused call never ran, so an empty body is its norm: the
				// refusal's own words riding the meta are the body when the user
				// wrote any (plan 154), and the faint placeholder stands in only
				// for a refusal without words. A declined ask never falls back to
				// it: those words are the clarify instruction the engine wrote for
				// the model, and the card lists the questions instead.
				if words := strings.TrimSpace(f.ToolMeta.DenyFeedback); toolStatusDenied(f) && words != "" &&
					!strings.EqualFold(title, "user_interaction") {
					content = words
				} else {
					content = lipgloss.NewStyle().Faint(true).Render(toolNoOutputText)
				}
				content = wrapCardContent(content, maxCardContentWidth(r.layoutTermWidth())-2)
				_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(content, r.layoutTermWidth()))
			}
			_, _ = fmt.Fprintln(r.out)
		}
		return
	}
	if f.Kind == FrameTool {
		if strings.EqualFold(title, "exit_plan_mode") && toolStatusDenied(f) {
			// A denied exit carries the user's feedback, not successful tool output.
			// Render it verbatim and never append the plan-file success affordance.
			content = strings.TrimSpace(f.Content)
			if content == "" {
				content = lipgloss.NewStyle().Faint(true).Render(toolNoOutputText)
			}
			content = wrapCardContent(content, maxCardContentWidth(r.layoutTermWidth())-2)
			_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(content, r.layoutTermWidth()))
			_, _ = fmt.Fprintln(r.out)
			return
		}
		if isDiffTool(title) {
			if block, ok := renderTurnDiffCard(f.Facts, r.diffTheme, r.layoutTermWidth()); ok {
				_, _ = fmt.Fprintln(r.out, block)
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		if strings.EqualFold(title, "shell") && !toolStatusFailed(f) {
			if block, ok := renderShellDiffCard(f.Facts, r.diffTheme, r.layoutTermWidth()); ok {
				_, _ = fmt.Fprintln(r.out, block)
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		// peer_list's answer is a roster in JSON: the card draws it as one
		// aligned row per agent, in full-body and compact mode alike, and never
		// as the JSON itself.
		if strings.EqualFold(title, "peer_list") && !toolStatusFailed(f) {
			if block, ok := renderPeerListCard(f.Content, r.layoutTermWidth()); ok {
				_, _ = fmt.Fprintln(r.out, block)
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		// list_usable_models' answer is a model roster in JSON: the card draws it as
		// grouped Markdown — a provider heading, one bullet per model label with its
		// thinking levels — in full-body and compact mode alike, never as the JSON
		// or the generic "Field: value" tree. The row id is the LLM's argument and
		// never reaches the card (owner 2026-11-20).
		if strings.EqualFold(title, "list_usable_models") && !toolStatusFailed(f) {
			if md, ok := tool.FormatUsableModelsMarkdown(f.Content); ok {
				contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
				if contentWidth < 20 {
					contentWidth = 20
				}
				rendered := renderAssistantMarkdownWithWidth(md, contentWidth, r.diffTheme)
				if rendered == "" {
					rendered = md
				}
				_, _ = fmt.Fprintln(r.out, prefixLines(rendered, "  └ ", "    "))
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		// MCP tool results carry their payload as a JSON transport envelope whose
		// text blocks are Markdown. Extract every text block from the RAW frame
		// content once and render it as Markdown here, before the generic
		// summaryToolBody/formatToolContentWithInput pipeline runs. That pipeline
		// strips standalone "**bold**" lines (treating them as metadata labels)
		// and would delete the codegraph section headers ("**Exploration:**",
		// "**calls:**", …), leaving a flattened, unreadable blob. The viewport's
		// foldBlock collapses anything over 3 rows behind a click-to-expand
		// disclosure header (toolPreviewUsesRenderedBody keeps this rich body).
		if isMCPToolTitle(title) && !toolStatusFailed(f) {
			textContent, recognizedEnvelope := mcpToolOutputBodyResult(strings.TrimSpace(f.Content))
			emptyMCPOutput := recognizedEnvelope && textContent == ""
			if emptyMCPOutput {
				textContent = "(no output)"
			} else if textContent == "" {
				textContent = strings.TrimSpace(f.Content)
			}
			contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
			if contentWidth < 20 {
				contentWidth = 20
			}
			md := ""
			if emptyMCPOutput {
				md = lipgloss.NewStyle().Faint(true).Render(textContent)
			} else {
				md = renderAssistantMarkdownWithWidth(textContent, contentWidth, r.diffTheme)
			}
			if md == "" {
				md = textContent
			}
			_, _ = fmt.Fprintln(r.out, prefixLines(md, "  └ ", "    "))
			_, _ = fmt.Fprintln(r.out)
			return
		}
		// peer_send's body is the message it sent and the delivery result, not
		// the engine's JSON answer. The viewport's full-body render has to shape
		// it too: this is the card a reader actually sees, while the compact
		// branch is the same body in the non-viewport stream.
		if !toolStatusFailed(f) && (!r.fullBodyMode || strings.EqualFold(title, "peer_send")) {
			content = summaryToolBody(f, title)
			if content == "" {
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		// Format tool output for display — parse JSON, extract sections, etc.
		content = formatToolContentWithInput(title, content, r.cwd, f.ToolMeta.Input)
		if content == "" {
			content = lipgloss.NewStyle().Faint(true).Render(toolNoOutputText)
		}
		if toolStatusFailed(f) {
			_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(content, r.layoutTermWidth()))
			_, _ = fmt.Fprintln(r.out)
			return
		}
		// Syntax-highlight read_file output.
		if isReadLikeTool(title) {
			fp := filePathFromToolMeta(f.ToolMeta)
			if fp == "" {
				fp = f.FilePath
			}
			if fp == "" {
				fp = filePathFromContent(content)
			}
			if fp != "" {
				_, _ = fmt.Fprintln(r.out, formatHighlightedToolOutput(content, fp, r.diffTheme, r.layoutTermWidth()))
				_, _ = fmt.Fprintln(r.out)
				return
			}
		}
		// Render note-tool output as Markdown. The notes are Markdown authored by
		// the model; render them directly before generic metadata/JSON formatting.
		// Defensive envelope fallbacks live inside noteToolMarkdownBody.
		if title == "intermediate_tool" || title == "memories_add_ad_hoc_note" {
			mdBody := noteToolMarkdownBody(title, f.Content, f.ToolMeta.Input)
			if mdBody == "" {
				_, _ = fmt.Fprintln(r.out)
				return
			}
			contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
			if contentWidth < 20 {
				contentWidth = 20
			}
			md := renderAssistantMarkdownWithWidth(mdBody, contentWidth, r.diffTheme)
			if md == "" {
				md = mdBody
			}
			_, _ = fmt.Fprintln(r.out, prefixLines(md, "  └ ", "    "))
			_, _ = fmt.Fprintln(r.out)
			return
		}
		// Render web_fetch output as markdown.
		if isMarkdownBodyTool(title) && content != "" {
			contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
			if contentWidth < 20 {
				contentWidth = 20
			}
			md := renderAssistantMarkdownWithWidth(content, contentWidth, r.diffTheme)
			if md == "" {
				md = content
			}
			_, _ = fmt.Fprintln(r.out, prefixLines(md, "  └ ", "    "))
			_, _ = fmt.Fprintln(r.out)
			return
		}
	}
	if f.Kind == FrameTool {
		if strings.EqualFold(title, "exit_plan_mode") {
			bodyContent := summaryToolBody(f, title)
			if bodyContent == "" {
				bodyContent = f.Content
			}
			bodyContent = formatToolContentWithInput(title, bodyContent, r.cwd, f.ToolMeta.Input)
			// The message body renders as a single block under the "└" prefix
			// so the result reads as one cohesive output area.
			var outLines []string
			if bodyContent != "" {
				bodyWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
				if bodyWidth < 20 {
					bodyWidth = 20
				}
				md := renderAssistantMarkdownWithWidth(bodyContent, bodyWidth, r.diffTheme)
				if md == "" {
					md = bodyContent
				}
				outLines = append(outLines, md)
			}
			if len(outLines) > 0 {
				_, _ = fmt.Fprintln(r.out, prefixLines(strings.Join(outLines, "\n\n"), "  └ ", "    "))
			}
			_, _ = fmt.Fprintln(r.out)
			return
		}
		_, _ = fmt.Fprintln(r.out, formatToolOutputBlock(content, r.layoutTermWidth()))
		_, _ = fmt.Fprintln(r.out)
		return
	}
	// A peer message and its delivery note are Markdown another session
	// authored, so their card is laid out by the assistant's own renderer at
	// this repaint's width — the frame keeps the Markdown and is re-laid out
	// with the terminal, so a resize reflows it (plan 246 §3.3). The body
	// follows the collapsible-card convention ("  └ " on its first row, the
	// continuation indent below), because the card folds like a tool output.
	if f.MarkdownBody {
		contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
		if contentWidth < 20 {
			contentWidth = 20
		}
		md := renderAssistantMarkdownWithWidth(content, contentWidth, r.diffTheme)
		if md == "" {
			md = content
		}
		_, _ = fmt.Fprintln(r.out, prefixLines(md, "  └ ", "    "))
		_, _ = fmt.Fprintln(r.out)
		return
	}
	content = wrapCardContent(content, maxCardContentWidth(r.layoutTermWidth())-2)
	_, _ = fmt.Fprintln(r.out, prefixLines(content, "  ", "  "))
	_, _ = fmt.Fprintln(r.out)
}

// toolStatusFailed reports whether the frame represents a failed tool call.
func toolStatusFailed(f Frame) bool {
	return f.Kind == FrameTool && f.ToolMeta.Status == "failed"
}

// toolStatusRunning reports whether the frame represents a running tool call.
func toolStatusRunning(f Frame) bool {
	return f.Kind == FrameTool && f.ToolMeta.Status == "running"
}

// toolStatusPending reports whether the frame has no completed output yet
// (running or awaiting approval).
func toolStatusPending(f Frame) bool {
	s := f.ToolMeta.Status
	return f.Kind == FrameTool && (s == "running" || s == "awaiting approval")
}

// toolStatusAwaitingApproval reports whether the frame is a tool call parked at
// the approval prompt (not yet executing). Distinct from toolStatusRunning so
// the running-tool marker can animate (spinner) while awaiting-approval tools
// keep the static open circle.
func toolStatusAwaitingApproval(f Frame) bool {
	return f.Kind == FrameTool && f.ToolMeta.Status == "awaiting approval"
}

// toolStatusDenied reports whether the user rejected a tool approval.
func toolStatusDenied(f Frame) bool {
	return f.Kind == FrameTool && f.ToolMeta.Status == "denied"
}

// toolStatusCanceled reports whether the frame represents a tool call that was
// canceled before execution (e.g. the user dismissed the approval prompt).
func toolStatusCanceled(f Frame) bool {
	return f.Kind == FrameTool && f.ToolMeta.Status == "canceled"
}

// peerSendWentOut reports whether a peer_send card's message actually left:
// the call ended, was not gated, and was neither refused nor abandoned. Its
// final frames are sealed with Status "canceled" (renderer) and "denied"
// (refused gate), so both are excluded by name — a ● beside "Canceled" is
// right, a ↗ is not. Both the expanded card and the folded header read this one
// answer, so the two never disagree about a card.
func peerSendWentOut(f Frame) bool {
	return f.Final && !toolStatusPending(f) && !toolStatusCanceled(f) && !toolStatusDenied(f)
}

// toolHeaderColor returns the semantic foreground shared by every segment of a
// tool header, including headers rebuilt by the viewport's folded path.
func toolHeaderColor(f Frame) string {
	lowerTitle := strings.ToLower(strings.TrimSpace(f.Title))
	switch lowerTitle {
	case "enter_plan_mode":
		if noColorActive() {
			return "244"
		}
		return "39" // blue
	case "exit_plan_mode":
		if toolStatusDenied(f) || toolStatusFailed(f) {
			return "203" // red on denial or failure
		}
		if noColorActive() {
			return "244"
		}
		return "70" // green on success
	case "request_permissions":
		if toolStatusDenied(f) || toolStatusFailed(f) {
			return "203" // red on denial or failure
		}
		if toolStatusRunning(f) || toolStatusCanceled(f) {
			return "244"
		}
		if noColorActive() {
			return "244"
		}
		return "70" // green on a granted request
	case "user_interaction":
		if toolStatusDenied(f) {
			// A declined ask is not an error: Claude paints its head in the
			// default ink, and all it says is that no answer came. Every other
			// state falls through to the ordinary rules below.
			if noColorActive() {
				return "244"
			}
			return ordinaryToolHeaderColor
		}
	}

	switch {
	case toolStatusFailed(f), toolStatusDenied(f):
		return "203"
	case toolStatusRunning(f), toolStatusCanceled(f):
		// An in-flight tool is gray whatever it is doing. The Skill tint is a
		// "this loaded a skill" signal and only means something once the card
		// has settled, so it must never outrank the running color here.
		return "244"
	case strings.EqualFold(strings.TrimSpace(f.ToolMeta.Category), "skill"):
		return skillCardHeaderColor
	default:
		return ordinaryToolHeaderColor
	}
}

const (
	// skillCardHeaderColor tints a settled Skill card's glyph and header.
	//
	// Aqua, and deliberately not reasoningHeaderColor: a Skill card and a
	// "Thought for …" card sit next to each other in almost every turn that
	// loads a skill, and both used to be 147 — same glyph color, same header
	// color, one under the other — so the tint that is supposed to say "this
	// loaded a skill" carried no signal. It must not drift back to a
	// pink/magenta hue either: that reads as decoration here, not as a card
	// category. Nothing else in the transcript uses this hue, it is far from
	// the ordinary tool tint, and it stays clear of the 45 the assistant
	// bullet carries so the card glyph is not mistaken for a reply marker.
	skillCardHeaderColor = "43"
	// ordinaryToolHeaderColor tints every other settled tool card.
	ordinaryToolHeaderColor = "214"
	// reasoningHeaderColor tints the "Thought for …" card. It is named here,
	// beside the colors it must stay distinct from, so a future change to
	// either one is made with the other in view.
	reasoningHeaderColor = "147"
	// inlineCodeColor paints a Markdown code span. Inline code is prose that
	// quotes something literally, not card chrome, so it must stay clear of
	// every card accent above: a body whose first line is a code span — a
	// memory search's matched path — was otherwise the same amber as the
	// header it sits under, and read as the header's last row.
	inlineCodeColor = "32"
)

// normalizeFailedToolContent turns a failed tool's body into the sentence the
// card shows: the Markdown notification envelope removed, then the model's own
// "tool <name>: " prefix — a row persisted before the executor stopped writing
// one (plan 425 D1) — removed the same way the gateway removes it when the web
// reloads that row (plan 425 D2). A reason that merely begins with another
// tool's prefix is a sentence, and stays.
func normalizeFailedToolContent(toolName, content string) string {
	reason := failedToolEnvelopeBody(content)
	if name := strings.TrimSpace(toolName); name != "" {
		reason = strings.TrimPrefix(reason, "tool "+name+": ")
	}
	return reason
}

// failedToolEnvelopeBody removes the Markdown notification envelope used for
// failed tools while preserving the actual failure detail. Plain tool errors
// are returned unchanged.
func failedToolEnvelopeBody(content string) string {
	trimmed := strings.TrimSpace(content)
	const errorHeading = "**error**"
	if !strings.HasPrefix(strings.ToLower(trimmed), errorHeading) {
		return content
	}

	heading := trimmed
	remainder := ""
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		heading = strings.TrimSpace(trimmed[:idx])
		remainder = strings.TrimSpace(trimmed[idx+1:])
	}
	if body := extractAnyFencedBody(remainder); body != "" {
		return body
	}
	if remainder != "" {
		return remainder
	}

	inline := strings.TrimSpace(heading[len(errorHeading):])
	if strings.HasPrefix(inline, "(") {
		if idx := strings.IndexByte(inline, ')'); idx >= 0 {
			inline = strings.TrimSpace(inline[idx+1:])
		}
	}
	if inline != "" {
		return inline
	}
	return content
}

// shortenSkillLoadPaths rewrites the absolute path in the shared skill body
// against the project root and leaves every other byte — including the raw
// error line below it — exactly as the shared layer wrote it.
func shortenSkillLoadPaths(body, projectRoot string) string {
	for _, prefix := range []string{"Loaded from ", "Failed to load from "} {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(body), prefix); ok {
			path := rest
			if idx := strings.IndexByte(rest, '\n'); idx >= 0 {
				path = rest[:idx]
			}
			return prefix + displayPath(strings.TrimSpace(path), projectRoot) + strings.TrimPrefix(rest, path)
		}
	}
	return body
}

// filePathFromContent extracts a file path from formatted tool output content.
// read_file output is formatted as: path: `/path/to/file`\n\n```lang\n...\n```
// Returns "" when no path marker is found.
func filePathFromContent(content string) string {
	// Look for "path: `" pattern in the first few lines.
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "path:") {
			continue
		}
		rest := strings.TrimPrefix(trimmed, "path:")
		rest = strings.TrimSpace(rest)
		// Strip backtick quoting: `path` or ``path``
		rest = strings.Trim(rest, "`")
		rest = strings.TrimSpace(rest)
		if rest != "" {
			return rest
		}
	}
	return ""
}

// highlightCodeLine applies chroma syntax highlighting to a single line of code,
// normalised to the terminal theme's syntax brightness so fenced code blocks and
// read_file output read at the same level as the prose and diffs around them.
// Returns the original line when color is disabled or highlighting fails.
func highlightCodeLine(line string, lexer chroma.Lexer, st *chroma.Style, fg syntaxBrightness) string {
	if lexer == nil || st == nil || strings.TrimSpace(line) == "" {
		return line
	}
	it, err := lexer.Tokenise(nil, line)
	if err != nil {
		return line
	}
	trueColor := terminalTrueColor()
	var buf strings.Builder
	for _, tok := range it.Tokens() {
		val := tok.Value
		if val == "" {
			continue
		}
		if entry := st.Get(tok.Type); entry.Colour.IsSet() {
			buf.WriteString(fg.sequence(trueColor, entry.Colour.Red(), entry.Colour.Green(), entry.Colour.Blue()))
		} else {
			buf.WriteString("\x1b[39m")
		}
		buf.WriteString(val)
	}
	return strings.TrimRight(buf.String(), "\n")
}

// resolveReadFileLexer returns a chroma lexer for the given file path, or nil
// when color is disabled.
func resolveReadFileLexer(filePath string, theme DiffTheme) chroma.Lexer {
	if noColorActive() {
		return nil
	}
	return chroma.Coalesce(lexerForFileName(filepath.Base(filePath)))
}

// fileLexers memoizes lexerForFileName. lexers.Match tries every lexer's
// filename globs in turn, tens of microseconds a call, and every read_file and
// diff card asks again each time it is rendered — a width change (the todo
// drawer, a resize) renders the whole transcript at once, and in a long session
// the matching alone took a fifth of it. A session touches a bounded set of
// file names, so the map stays small; past fileLexerCacheMax it starts over.
var (
	fileLexersMu sync.Mutex
	fileLexers   = map[string]chroma.Lexer{}
)

const fileLexerCacheMax = 1024

// lexerForFileName is lexers.Match for a file name, falling back to the plain
// lexer when nothing matches.
func lexerForFileName(name string) chroma.Lexer {
	fileLexersMu.Lock()
	lexer, ok := fileLexers[name]
	fileLexersMu.Unlock()
	if ok {
		return lexer
	}
	lexer = lexers.Match(name)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	fileLexersMu.Lock()
	if len(fileLexers) >= fileLexerCacheMax {
		fileLexers = map[string]chroma.Lexer{}
	}
	fileLexers[name] = lexer
	fileLexersMu.Unlock()
	return lexer
}

const (
	// codeStyleDark and codeStyleLight are the syntax theme every code surface
	// in the TUI is painted with: Monokai and its light sibling. One theme for
	// all of them — read_file output, markdown fenced code, the diff inside an
	// edit_file/write_file card and the same diff inside the approval overlay —
	// because a file does not change colour depending on which card is showing
	// it. Monokai's palette is the reason it is the one: a cyan keyword, a green
	// identifier, a pink operator and a yellow string survive the terminal's own
	// quantisation as four different colours, which the muted theme used here
	// before did not — after its syntax colours were pulled to one brightness,
	// every class converged on one pale tone and the highlighting stopped
	// reading as highlighting at all.
	codeStyleDark  = "monokai"
	codeStyleLight = "monokailight"
)

// codeStyleNameFor returns the chroma style name for a terminal theme.
func codeStyleNameFor(theme DiffTheme) string {
	if theme == DiffThemeLight {
		return codeStyleLight
	}
	return codeStyleDark
}

// resolveCodeStyle returns the chroma style for code painted straight onto the
// terminal background — read_file output and markdown fenced code blocks. Rows
// over a diff's add/del band resolve the same style through the diff palette;
// what differs between the two surfaces is only how far the colours are pulled
// towards the background's brightness (see syntaxBrightness), never which
// theme they come from.
func resolveCodeStyle(theme DiffTheme) *chroma.Style {
	if noColorActive() {
		return nil
	}
	return styles.Get(codeStyleNameFor(theme))
}

// formatHighlightedToolOutput wraps and syntax-highlights tool output (e.g. read_file)
// for a screen termWidth columns wide.
// Unlike formatToolOutputBlock, it applies per-line chroma highlighting after wrapping,
// so ANSI codes never interfere with width measurement.
func formatHighlightedToolOutput(content, filePath string, theme DiffTheme, termWidth int) string {
	content = strings.TrimRight(content, "\n")
	if content == "" {
		return ""
	}
	width := termWidth - contentRightMargin
	if width <= 0 {
		width = 80
	}
	lexer := resolveReadFileLexer(filePath, theme)
	st := resolveCodeStyle(theme)
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		line = separateReadFileLineNumber(line)
		first := i == 0
		prefix := toolOutputLinePrefix("", first, true)
		wrapWidth := width - lipgloss.Width(prefix)
		if wrapWidth < 20 {
			wrapWidth = 20
		}
		wrapped := wrapCardLine(line, wrapWidth)
		for j, part := range wrapped {
			highlighted := highlightCodeLine(part, lexer, st, plainSyntaxBrightnessFor(theme))
			// Tree prefix in dim grey, code body in chroma syntax colours
			linePrefix := toolOutputLinePrefix("", first && j == 0, true)
			out = append(out, thinkingColor+linePrefix+sharedBlockReset+highlighted+sharedBlockReset)
		}
	}
	return strings.Join(out, "\n")
}

// separateReadFileLineNumber keeps the read_file line-number gutter visually
// distinct from the source text. The tool's transport format is "<n>|<text>";
// rendering that verbatim can create font ligatures such as "|}" when a
// top-level closing brace immediately follows the separator. Keep the compact
// transport contract unchanged and add the gutter spacing only in the TUI.
func separateReadFileLineNumber(line string) string {
	bar := strings.IndexByte(line, '|')
	if bar <= 0 {
		return line
	}
	for i := 0; i < bar; i++ {
		if line[i] < '0' || line[i] > '9' {
			return line
		}
	}
	return line[:bar+1] + " " + line[bar+1:]
}

func formatToolContentWithInput(title, content, cwd string, input map[string]any) string {
	// TrimRight preserves leading indentation on the first content line.
	content = strings.TrimRight(content, "\n\t\r ")
	if content == "" {
		return ""
	}
	lower := strings.ToLower(strings.TrimSpace(title))
	// retrieve_output returns the recovered value itself. It may contain
	// headings, lists, tables, or fenced code, so preserve the Markdown source
	// instead of running the generic metadata/JSON section stripper over it.
	if lower == "retrieve_output" {
		return retrieveOutputMarkdownBody(content)
	}
	// peer_send's body is the message and the delivery result, already shaped by
	// the card pipeline. The generic metadata cleaner would drop its blank
	// lines and read the result line as a label.
	if lower == "peer_send" {
		return content
	}
	// list_usable_models: the card's body is the grouped Markdown roster, not the
	// generic "Field: value" tree the fall-through would build from the JSON.
	if lower == "list_usable_models" {
		if md, ok := tool.FormatUsableModelsMarkdown(content); ok {
			return md
		}
	}
	if lower == "web_search" || lower == "websearch" {
		if formatted, recognized := tool.FormatWebSearchResult(content); recognized {
			return formatted
		}
		// New events are formatted before reaching the renderer. This fallback
		// protects replayed legacy cards whose JSON envelope is malformed: raw
		// provider transport data must never become the user-facing body.
		if isToolOutputJSON(content) || strings.Contains(strings.ToLower(content), "```json") {
			return "Web search completed, but its results could not be displayed."
		}
		// Completed events already arrive as Markdown from tool. Preserve
		// that Markdown verbatim so the generic metadata cleaner does not remove
		// the standalone bold result-count heading.
		return content
	}

	if lower == "web_fetch" || lower == "webfetch" {
		return webFetchMarkdownBody(content)
	}

	// enter_plan_mode: extract and display the reason field from JSON output.
	if lower == "enter_plan_mode" {
		return formatEnterPlanModeOutput(content)
	}

	// user_interaction: render question headers and answers without exposing the
	// JSON transport fields. Already formatted notification bodies are preserved.
	if lower == "user_interaction" {
		if body, ok := tool.FormatUserInteractionResult(content, input); ok {
			return body
		}
		return content
	}

	// Memory query results arrive as Markdown from tool. Preserve it
	// verbatim: the generic cleaner below drops standalone "**bold**" lines and
	// would delete the result heading ("**Memory matches for `deploy`**").
	if isMemoryQueryTool(lower) {
		return memoryToolOutputBody(content)
	}

	// MCP tool results use a JSON transport envelope whose text blocks are
	// Markdown. Unwrap it before the generic JSON pretty-printer sees it.
	if isMCPToolTitle(title) {
		return mcpToolOutputBody(content)
	}

	// Bash/shell tools: extract stdout section, keep it readable.
	if strings.Contains(lower, "bash") || strings.Contains(lower, "shell") ||
		strings.Contains(lower, "sh") && !strings.Contains(lower, "bashrc") {
		return formatShellOutput(content)
	}

	// process: the card's own answer with the row its head already names taken
	// out — the command a start runs, the id a wait/log/kill drives.
	if lower == "process" {
		if answer, ok := tool.ReadableToolAnswer("process", content, input); ok {
			return answer.String()
		}
	}

	// All other tools (read, edit, write, webfetch, mcp, etc.). A body that is
	// the tool's answer — the generic formatter's "output:" block on a live
	// card, the answer verbatim on a replayed row — reads as its text or as
	// "Field: value" rows, never as the JSON it arrived in.
	if body, ok := readableToolPayload(content); ok {
		return body
	}
	// Otherwise strip metadata labels and extract fenced content.
	if clean := stripToolMetadataSections(content); clean != "" {
		if body, ok := readableToolPayload(clean); ok {
			return body
		}
		return clean
	}

	return content
}

// formatEnterPlanModeOutput extracts and displays the reason field from
// enter_plan_mode tool output. Returns empty string when no reason is present.
func formatEnterPlanModeOutput(content string) string {
	// Extract JSON payload: try fenced block bodies first, then raw content.
	payload := content
	if body := extractAnyFencedBody(content); body != "" {
		payload = body
	}

	// Live tool notifications wrap the tool's JSON response in the generic
	// formatter envelope: {"output":"{...}"}. Unwrap that textual output
	// before decoding the actual enter-plan result. Direct JSON responses remain
	// supported for replay and callers that do not use the generic formatter.
	var envelope struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(payload), &envelope); err == nil && strings.TrimSpace(envelope.Output) != "" {
		payload = envelope.Output
	}

	var v struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(payload), &v); err != nil {
		// Not valid JSON or parsing failed - return empty to suppress output.
		return ""
	}
	return strings.TrimSpace(v.Reason)
}

// isToolOutputJSON reports whether content looks like a JSON value (object or
// array at the top level).
func isToolOutputJSON(content string) bool {
	content = strings.TrimSpace(content)
	return (strings.HasPrefix(content, "{") && strings.HasSuffix(content, "}")) ||
		(strings.HasPrefix(content, "[") && strings.HasSuffix(content, "]"))
}

// readableToolPayload shows a tool's answer when the card's content is that
// answer rather than text a renderer already shaped (tool.ReadToolAnswer): an
// answer that is text reads as that text, one that is data as the
// "Field: value" lines every surface writes a value with — the approval
// overlay writes a call's arguments the same way — never as the JSON or the
// envelope it arrived in. ok is false for any other content, which the caller
// shows as it is.
func readableToolPayload(content string) (string, bool) {
	answer, ok := tool.ReadToolAnswer(content)
	if !ok {
		return "", false
	}
	return answer.String(), true
}

// formatShellOutput extracts human-readable stdout from shell tool output.
// Shell output typically has "stdout:" and "stderr:" labeled sections with
// fenced content blocks.
func formatShellOutput(content string) string {
	// Use the existing section extractor to pull out stdout/stderr.
	sections := toolOutputSections(content)
	if len(sections) > 0 {
		out := strings.Join(sections, "\n")
		out = stripToolOutputInlineNotes(out)
		// TrimRight preserves leading indentation on the first content line.
		return strings.TrimRight(out, "\n\t\r ")
	}
	// Fall back to stripping metadata and keeping the gateway.
	return strings.TrimRight(stripToolMetadataSections(content), "\n\t\r ")
}

// extractAnyFencedBody extracts the body of the first fenced code block found
// in content, regardless of what label (if any) precedes it. Returns empty
// string when no fenced block is found. Unlike toolOutputSections, this does
// not require a stdout:/stderr: label — it finds any ```-delimited block.
func extractAnyFencedBody(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "```") {
			continue
		}
		body := []string{}
		for i++; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
				return trimBlankFenceEdges(body)
			}
			body = append(body, lines[i])
		}
		return trimBlankFenceEdges(body)
	}
	return ""
}

// toolNoOutputText is the placeholder a tool card shows in place of an empty
// body. Callers pass it styled faint; formatToolOutputBlock keeps that style.
const toolNoOutputText = "(no output)"

// formatToolOutputBlock wraps tool output lines with the tree-drawing prefix
// ("  └ " for the first line, "    " for continuation) for a screen termWidth
// columns wide. Empty content renders as nothing.
func formatToolOutputBlock(content string, termWidth int) string {
	content = strings.TrimRight(content, "\n")
	if content == "" {
		return ""
	}
	width := termWidth - contentRightMargin
	if width < 20 {
		width = 80
	}
	// Tool output is painted in one foreground below. Colour codes the command
	// itself printed (a reset, a default-foreground or a bright-white code) would
	// override that paint mid-line and leave the rest of the block in the
	// terminal's own foreground, so the output is drawn without them.
	content = sgrPattern.ReplaceAllString(content, "")
	if content == toolNoOutputText {
		// The placeholder is the renderer's own text, not command output: it
		// stays faint, as its callers styled it, instead of losing that style
		// with the command's colours.
		return thinkingColor + toolOutputLinePrefix(lipgloss.NewStyle().Faint(true).Render(toolNoOutputText), true, true) + sharedBlockReset
	}
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		first := i == 0
		prefix := toolOutputLinePrefix("", first, true)
		wrapWidth := width - lipgloss.Width(prefix)
		if wrapWidth < 20 {
			wrapWidth = 20
		}
		wrapped := wrapCardLine(line, wrapWidth)
		for j, part := range wrapped {
			out = append(out, thinkingColor+toolOutputLinePrefix(part, first && j == 0, true)+sharedBlockReset)
		}
	}
	return strings.Join(out, "\n")
}

func toolOutputLinePrefix(line string, first bool, tool bool) string {
	if !tool {
		return line
	}
	if first {
		return "  └ " + line
	}
	return "    " + line
}

func wrapToolDisplayLine(line string, continuationPrefix string) string {
	return wrapToolDisplayLineWidth(line, continuationPrefix, termWidthOrDefault())
}

// wrapToolDisplayLineWidth wraps a styled tool header line so neither the first
// line nor the continuation lines exceed the content right margin. It keeps
// ordinary words intact when they fit, then falls back to ANSI-safe,
// display-cell-based character wrapping for oversized tokens and CJK text.
func wrapToolDisplayLineWidth(line string, continuationPrefix string, width int) string {
	line = strings.TrimRight(line, "\n")
	rows := wrapToolDisplayRows(line, displayLineWidth(continuationPrefix), width)
	if len(rows) == 0 {
		return line
	}
	return strings.Join(rows, "\n"+continuationPrefix)
}

// wrapCardHeader wraps a card's header under the card's rule: every
// continuation row opens on "  │ ", the "│" drawn in ruleColor — the colour of
// the header text, so the rule and the "└" its body opens on (paintCardCorner)
// read as one stroke with the header.
//
// The gutter used to be plain text spliced in at the cut, so it took whatever
// style happened to be open there: a cut inside a styled segment drew it in
// the header colour, a cut on a segment boundary — every line of a heredoc
// command is its own segment, and so is each header part — drew it in the
// terminal's own white. The rule now carries its own colour, and the style
// open at the cut is reopened after it, so the header text reads exactly as
// before.
func wrapCardHeader(line, ruleColor string, width int) string {
	line = strings.TrimRight(line, "\n")
	rows := wrapToolDisplayRows(line, displayLineWidth(cardHeaderGutter), width)
	if len(rows) == 0 {
		return line
	}
	var b strings.Builder
	var open []string
	for i, row := range rows {
		if i > 0 {
			b.WriteString("\n  ")
			b.WriteString(cardRuleGlyph("│", ruleColor, open))
			b.WriteByte(' ')
		}
		b.WriteString(row)
		open = sgrStateThrough(open, row)
	}
	return b.String()
}

// cardHeaderGutter is the indent a wrapped card header continues under, as it
// measures: wrapCardHeader draws its "│" in the card's rule colour.
const cardHeaderGutter = "  │ "

// cardRuleGlyph draws one glyph of a card's rule in color, on a row where the
// SGR sequences open hold: the glyph gets only its own colour, and open is
// replayed after it so whatever follows draws as it would have.
func cardRuleGlyph(glyph, color string, open []string) string {
	var b strings.Builder
	if len(open) > 0 {
		b.WriteString(sharedBlockReset)
	}
	b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(glyph))
	for _, seq := range open {
		b.WriteString(seq)
	}
	return b.String()
}

// paintCardCorner draws the "└" a card's body opens on in the card's rule
// colour, so the rule wrapCardHeader draws turns the corner in the same colour
// instead of taking the body's. A body is drawn by a dozen producers — output
// blocks, Markdown, diff and diagnostics cards — and every one opens on
// "  └ " (the contract toolBodyLines folds by), so the corner is painted here,
// once, over the card's freshly captured rows. Only the glyph changes: the
// style open around it is replayed after it.
func paintCardCorner(rows []string, color string) []string {
	var open []string
	for i, row := range rows {
		if !strings.HasPrefix(sgrPattern.ReplaceAllString(row, ""), "  └ ") {
			open = sgrStateThrough(open, row)
			continue
		}
		for j := 0; j < len(row); {
			if row[j] == 0x1b {
				seq, n := paintEscapeSequence(row[j:])
				if n == 0 {
					j++
					continue
				}
				if seq[len(seq)-1] == 'm' {
					open = applySGR(open, seq)
				}
				j += n
				continue
			}
			if strings.HasPrefix(row[j:], "└") {
				rows[i] = row[:j] + cardRuleGlyph("└", color, open) + row[j+len("└"):]
				return rows
			}
			j++
		}
		return rows
	}
	return rows
}

// cardRuleColor is the colour a card's rule is drawn in: its header text's.
// "" for a card that draws no rule — a subagent card's "└" rows are its tree,
// not a rule.
func cardRuleColor(f Frame) string {
	switch f.Kind {
	case FrameTool:
		return toolHeaderColor(f)
	case FrameMemoryCompact:
		return compactTitleColor(f)
	case FrameMigration:
		_, color := migrationMarker(f, 0)
		return color
	case FrameSkillInstall:
		_, color := skillInstallMarker(f, 0)
		return color
	}
	return ""
}

// wrapToolDisplayRows is the rows wrapToolDisplayLineWidth joins: the first
// fits the content width, each further one the width left after a
// continuation prefix prefixWidth columns wide. nil for a line with no words.
func wrapToolDisplayRows(line string, prefixWidth int, width int) []string {
	if line == "" {
		return nil
	}
	if width <= 0 {
		width = 80
	}
	firstWidth := width - contentRightMargin
	if firstWidth < 20 {
		firstWidth = 20
	}
	continuationWidth := width - contentRightMargin - prefixWidth
	if continuationWidth < 20 {
		continuationWidth = 20
	}

	words := strings.Fields(line)
	if len(words) == 0 {
		return nil
	}

	out := make([]string, 0, len(words))
	var currentLine strings.Builder
	currentWidth := 0
	targetWidth := firstWidth
	flushCurrent := func() {
		if currentLine.Len() == 0 {
			return
		}
		out = append(out, currentLine.String())
		currentLine.Reset()
		currentWidth = 0
		targetWidth = continuationWidth
	}

	for _, originalWord := range words {
		word := originalWord
		if currentLine.Len() > 0 {
			wordWidth := displayLineWidth(word)
			if currentWidth+1+wordWidth <= targetWidth {
				currentLine.WriteByte(' ')
				currentLine.WriteString(word)
				currentWidth += 1 + wordWidth
				continue
			}
			flushCurrent()
		}

		// A token that cannot fit on an empty line must be split by visible
		// terminal columns. This covers uninterrupted CJK text and long paths.
		// wrapCardLineIndex also doubles as the fit check, so each successive
		// segment is scanned only once rather than repeatedly measuring the
		// entire shrinking suffix.
		for {
			cut := wrapCardLineIndex(word, targetWidth)
			if cut >= len(word) {
				currentLine.WriteString(word)
				currentWidth = displayLineWidth(word)
				break
			}
			if cut <= 0 {
				currentLine.WriteString(word)
				currentWidth = displayLineWidth(word)
				break
			}
			out = append(out, word[:cut])
			targetWidth = continuationWidth
			word = word[cut:]
		}
	}
	flushCurrent()
	return out
}

func summaryToolBody(f Frame, title string) string {
	// Running / awaiting-approval frames have no result yet — keep just the
	// one-line header. MCP frames carry their input metadata as Content even
	// before the call completes, so suppress it explicitly here rather than
	// relying on empty Content.
	if f.StreamingOutput {
		return trimBlankFenceEdges(strings.Split(f.Content, "\n"))
	}
	if toolStatusPending(f) && !f.StreamingOutput {
		return ""
	}
	// Canceled tools never executed, so they have no output body.
	if toolStatusCanceled(f) {
		return ""
	}
	content := trimBlankFenceEdges(strings.Split(f.Content, "\n"))
	if content == "" {
		return ""
	}
	if strings.EqualFold(title, "web_search") || strings.EqualFold(title, "websearch") {
		if formatted, recognized := tool.FormatWebSearchResult(content); recognized {
			return formatted
		}
		if isToolOutputJSON(content) || strings.Contains(strings.ToLower(content), "```json") {
			return "Web search completed, but its results could not be displayed."
		}
		return content
	}
	if strings.EqualFold(title, "web_fetch") || strings.EqualFold(title, "webfetch") {
		return webFetchMarkdownBody(content)
	}
	// enter_plan_mode and user_interaction need formatToolContentWithInput to
	// inspect the raw result (the plan reason or structured answers
	// respectively), so do not strip their notification envelopes in the
	// generic summary path.
	if strings.EqualFold(title, "enter_plan_mode") || strings.EqualFold(title, "user_interaction") {
		return content
	}
	if isMemoryQueryTool(title) {
		return memoryToolOutputBody(content)
	}
	if strings.EqualFold(strings.TrimSpace(title), "retrieve_output") {
		return retrieveOutputMarkdownBody(content)
	}
	if isMCPToolTitle(title) {
		return mcpToolOutputBody(content)
	}
	// peer_send's answer is JSON and its message is the call's input: the card
	// shows the message and the delivery result, never the raw answer.
	if strings.EqualFold(strings.TrimSpace(title), "peer_send") {
		return peerSendCardBody(f.ToolMeta.Input, content)
	}
	if isReadLikeTool(title) {
		if n := readFileContentLineCount(content); n > 0 {
			return fmt.Sprintf("Read %d lines", n)
		}
		return ""
	}
	if output := visibleToolOutput(content); output != "" {
		return output
	}
	return compactPlainLine(content)
}

func isMCPToolTitle(title string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(title)), "mcp__")
}

func retrieveOutputMarkdownBody(content string) string {
	return normalizeRetrievedOutputMarkdown(content)
}

// peerSendCardBody is the peer_send card's body (plan 199 §3.2): the whole
// message the agent sent and the delivery result as a footnote on its own line.
// The engine reads both out of the call (tool.ReadablePeerSend), so the terminal
// and the page show the same two facts; when the answer cannot be read the
// message stands alone. The message is the model's Markdown and is rendered as
// such; anything over the card's fold budget is disclosed by the card's own
// fold, never cut here (plan 397).
func peerSendCardBody(input map[string]any, content string) string {
	answer, ok := tool.ReadableToolAnswer("peer_send", content, input)
	if !ok || answer.Send == nil {
		return strings.Join(peerSendMessageLines(input["message"]), "\n")
	}
	lines := peerSendMessageLines(answer.Send.Message)
	footnote := peerSendFootnote(answer.Send)
	switch {
	case len(lines) == 0:
		return footnote
	case footnote == "":
		return strings.Join(lines, "\n")
	default:
		return strings.Join(lines, "\n") + "\n" + footnote
	}
}

// peerSendMessageLines is the sent message's lines. The engine trims the
// message before sending it, so the card trims it the same way.
func peerSendMessageLines(message any) []string {
	text, _ := message.(string)
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// peerSendFootnote is the delivery result as one sentence, or empty when the
// answer names no delivery.
func peerSendFootnote(send *tool.ReadablePeerSend) string {
	if send == nil {
		return ""
	}
	if to := strings.TrimSpace(send.To); to != "" {
		if status := strings.TrimSpace(send.PeerStatus); status != "" {
			return "Sent to " + to + " (" + status + ")."
		}
		return "Sent to " + to + "."
	}
	if status := strings.TrimSpace(send.Status); status != "" {
		runes := []rune(status)
		runes[0] = unicode.ToUpper(runes[0])
		return string(runes) + "."
	}
	return ""
}

// The peer roster's card: a name never wider than peerListNameMaxWidth, a work
// tree path never wider than peerListPlaceMaxWidth, the facts of one agent
// each on a line of its own, and the state word in a column of its own — one
// gap after the longest name, so a roster is scanned down that column.
const (
	peerListNameMaxWidth  = 32
	peerListPlaceMaxWidth = 32
	// peerListFactIndent is how far a fact line hangs under the name.
	peerListFactIndent = 3
	// peerListLabelWidth is the width of the label a fact line opens with.
	peerListLabelWidth = 8
	// peerListStateGap is the cells between the longest name and the state.
	peerListStateGap = 2
	// peerListClosedFiles is how many of an agent's recent writes a closed
	// card names before it says how many are left.
	peerListClosedFiles = 2
	// peerListNameHeadMinWidth is the least of a parent's name a cut keeps.
	peerListNameHeadMinWidth = 8
)

// cutTail shortens text wider than width cells by cutting its end, with an
// ellipsis marking the cut.
func cutTail(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return runewidth.Truncate(text, width, "…")
}

// peerListFact is one fact of an agent's card: what it is doing, what kind
// of session it is, where it works, how long it has been idle, which files it
// wrote lately. A fact the agent has not said is not drawn at all.
type peerListFact struct {
	label string
	text  string
	// path marks a fact that is a directory: its head gives way first, so the
	// end that names the project survives.
	path bool
	// files is a fact that lists paths: the card draws the first of them
	// with how many are left, or every one of them on a line of its own when
	// the list is open.
	files []string
	// more is how many paths the list leaves out.
	more int
	// open draws the whole list, one path per line.
	open bool
}

// fit is the fact's text in width cells.
func (f peerListFact) fit(width int) string {
	if width < 1 {
		return ""
	}
	if f.path {
		return elidePathHead(f.text, width)
	}
	return runewidth.Truncate(f.text, width, "…")
}

// peerListCardRow is one agent as the card draws it.
type peerListCardRow struct {
	glyph string
	color string
	name  string
	state string
	// ago is how long an idle agent has been idle. It rides with the state
	// word, so the card says "idle 45m" in one place rather than naming the
	// state twice.
	ago   string
	facts []peerListFact
}

// renderPeerListCard draws a peer_list card's body as one card per agent: the
// identity line — a status mark, the agent's name, its state — then one line
// per fact, each labelled, and a blank line between the cards. The mark is
// coloured by what the state says (at work, waiting on someone, idle or done)
// in the slash panels' palette; the name keeps the terminal's own foreground,
// the facts are the grey of tool output. Lines never wrap: what does not fit
// is cut with an ellipsis. ok is false when the content is not peer_list's
// answer, and the card falls back to the ordinary rendering.
func renderPeerListCard(content string, termWidth int) (string, bool) {
	answer, ok := tool.ReadableToolAnswer("peer_list", content, nil)
	if !ok {
		return "", false
	}
	grey := lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	prefix := func(i int) string { return grey.Render(toolOutputLinePrefix("", i == 0, true)) }
	if len(answer.Peers) == 0 {
		note := strings.TrimSpace(answer.Note)
		if note == "" {
			note = toolNoOutputText
		}
		return prefix(0) + lipgloss.NewStyle().Faint(true).Render(note), true
	}
	width := termWidth - contentRightMargin
	if width < 40 {
		width = 40
	}
	// The prefix takes four cells of every line; the cards are what is left.
	cards, _ := peerListCards(peerListCardRows(answer.Peers), width-4)
	lines := make([]string, 0, len(cards))
	for i, card := range cards {
		if card == "" {
			// The blank line between two cards is the layout's, not a card's.
			lines = append(lines, "")
			continue
		}
		lines = append(lines, prefix(i)+card)
	}
	return strings.Join(lines, "\n"), true
}

// peerListCards lays a roster out as one card per agent: the identity line —
// the mark, the name, the state — then one line per fact, each labelled, and
// a blank line between the cards.
//
// width is the card's own width: the lead the caller draws is not counted, so
// the tool card and the footer panel draw the same cards with their own
// indentation.
func peerListCards(rows []peerListCardRow, width int) ([]string, []peerListCardHit) {
	nameW, stateW := 0, 0
	for _, row := range rows {
		nameW = maxInt(nameW, displayLineWidth(row.name))
		stateW = maxInt(stateW, peerListStateWidth(row))
	}
	// The name gives way to the state: the state column is one gap after the
	// longest name that still leaves room for the widest state.
	nameRoom := width - peerListFactIndent - peerListStateGap - stateW
	if nameRoom < 8 {
		nameRoom = 8
	}
	nameW = min(min(nameW, peerListNameMaxWidth), nameRoom)
	// The state column: one gap after the longest name.
	stateCol := peerListFactIndent + nameW + peerListStateGap
	grey := lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color("110"))
	labelW := peerListLabelWidth + 1
	factRoom := width - peerListFactIndent - labelW
	lines := make([]string, 0, len(rows)*4)
	var hits []peerListCardHit
	for i, row := range rows {
		if i > 0 {
			lines = append(lines, "")
		}
		mark := lipgloss.NewStyle().Foreground(lipgloss.Color(row.color))
		head := mark.Render(row.glyph) + "  " + truncateMiddle(row.name, nameW)
		// The state starts at the state column; the name gives way to it.
		pad := maxInt(1, stateCol-displayLineWidth(head))
		state := mark.Render(row.state)
		if row.ago != "" {
			// The idle age rides with the state word: the card says "idle 45m"
			// in one place, not the state twice.
			state += " " + grey.Render(row.ago)
		}
		lines = append(lines, head+strings.Repeat(" ", pad)+state)
		for _, fact := range row.facts {
			label := fact.label + strings.Repeat(" ", maxInt(1, peerListLabelWidth-displayLineWidth(fact.label)))
			lead := strings.Repeat(" ", peerListFactIndent)
			if len(fact.files) == 0 {
				lines = append(lines, lead+label+" "+grey.Render(fact.fit(factRoom)))
				continue
			}
			if fact.open {
				// Every path on a line of its own, hanging under the label.
				for j, file := range fact.files {
					if j == 0 {
						lines = append(lines, lead+label+" "+grey.Render(cutTail(file, factRoom)))
						continue
					}
					lines = append(lines, lead+strings.Repeat(" ", peerListLabelWidth+1)+grey.Render(cutTail(file, factRoom)))
				}
				// The label is the way back: a click on it closes the list.
				hits = append(hits, peerListCardHit{
					line:   len(lines) - len(fact.files),
					col:    peerListFactIndent,
					width:  displayLineWidth(fact.label),
					action: row.name,
				})
				continue
			}
			// Closed: the first paths of the list and how many are left. The
			// count is never cut away — it is what says there is more.
			shown := fact.files
			if len(shown) > peerListClosedFiles {
				shown = shown[:peerListClosedFiles]
			}
			hidden := len(fact.files) + fact.more - len(shown)
			count := ""
			if hidden > 0 {
				count = " (+" + strconv.Itoa(hidden) + " more)"
			}
			text := cutTail(strings.Join(shown, ", "), factRoom-displayLineWidth(count))
			// The count is the one control of the card: it opens the rest of
			// the list, so it is drawn in the accent colour, not the grey of
			// the facts around it.
			lines = append(lines, lead+label+" "+grey.Render(text)+accent.Render(count))
			if hidden > 0 {
				// The count is drawn after a space; the click covers the count
				// itself, not the space before it.
				hits = append(hits, peerListCardHit{
					line:   len(lines) - 1,
					col:    peerListFactIndent + peerListLabelWidth + 2 + displayLineWidth(text),
					width:  displayLineWidth(count) - 1,
					action: row.name,
				})
			}
		}
	}
	return lines, hits
}

// peerListStateWidth is the width of one agent's state cell: the state word
// and, for an idle agent, how long it has been idle.
func peerListStateWidth(row peerListCardRow) int {
	width := displayLineWidth(row.state)
	if row.ago != "" {
		width += 1 + displayLineWidth(row.ago)
	}
	return width
}

// peerListCardHit is a clickable region of a card: the card line it is on,
// the columns it covers, and the agent whose list a click on it opens or
// closes.
type peerListCardHit struct {
	line   int
	col    int
	width  int
	action string
}

// peerListCardRows turns the engine's roster into the card's rows. The names
// come from the engine (tool.ReadablePeer): a subagent of this conversation by
// its type, with the short key a second one of the same type is told by; every
// other agent by the name peer_send takes, with what it is and where it works.
func peerListCardRows(peers []tool.ReadablePeer) []peerListCardRow {
	sameLabel := map[string]int{}
	for _, peer := range peers {
		sameLabel[peerRowDisplay(peer)]++
	}
	rows := make([]peerListCardRow, 0, len(peers))
	for _, peer := range peers {
		row := peerListCardRow{}
		row.glyph, row.color = peerListStatusMark(peer.Status)
		row.state = strings.TrimSpace(peer.Status)
		if row.state == "" {
			row.state = "unknown"
		}
		row.name = peerRowDisplay(peer)
		if sameLabel[row.name] > 1 && peer.Short != "" {
			row.name += " " + peer.Short
		}
		// How long since the agent last did something. Every state carries
		// it, so a busy agent that has not touched a file for an hour says
		// so, exactly as an idle one does (owner 2026-12-12).
		if ago := strings.TrimSpace(peer.ActiveAgo); ago != "" {
			row.ago = ago
		}
		// Each fact is a line of its own: what the agent is doing, what kind
		// of session it is, where it works.
		if task := tool.DisplayLine(peer.Task); task != "" {
			row.facts = append(row.facts, peerListFact{label: "task", text: task})
		}
		if !peer.Own {
			if kind := strings.TrimSpace(peer.Kind); kind != "" {
				row.facts = append(row.facts, peerListFact{label: "session", text: kind})
			}
			if place, path := peerListPlace(peer); place != "" {
				row.facts = append(row.facts, peerListFact{label: "place", text: place, path: path})
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// peerRowDisplay is the name a roster row shows, before the short key a
// duplicate of the same type needs.
func peerRowDisplay(peer tool.ReadablePeer) string {
	if display := strings.TrimSpace(peer.Display); display != "" {
		return display
	}
	return strings.TrimSpace(peer.Name)
}

// peerListPlace is where an agent of another process works: "same tree" when
// that is this agent's own work tree — the one fact that decides whether the
// two can step on each other — or else its directory with the home prefix
// shortened. path reports the second case, which the row may elide further.
func peerListPlace(a tool.ReadablePeer) (place string, path bool) {
	switch cwd := strings.TrimSpace(a.Cwd); {
	case a.SameTree:
		return "same tree", false
	case cwd != "":
		return elidePathHead(tildePath(cwd), peerListPlaceMaxWidth), true
	default:
		return "", false
	}
}

// peerListStatusMark is the mark and colour a state draws its row with: a
// filled green dot for an agent at work, an amber one for an agent waiting on
// an approval, a hollow dot for an idle one and a check for a finished one.
// Without colour the glyph and the state word still say it.
func peerListStatusMark(status string) (glyph, color string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "busy", "shell":
		return "●", "70"
	case "waiting":
		return "●", "214"
	case "idle":
		return "○", "245"
	case "finished":
		return "✓", "245"
	default:
		return "·", "245"
	}
}

// truncateMiddle shortens text wider than width cells by cutting its middle,
// keeping both ends: a name's start says whose it is and its end tells it
// from its siblings, and cutting either end would lose one of the two. A
// subagent of another process is named "<parent>.<subagent>": its own part is
// kept whole when that still leaves the parent peerListNameHeadMinWidth
// cells ("forebrain-harn…Plan-263-executor").
func truncateMiddle(text string, width int) string {
	if runewidth.StringWidth(text) <= width {
		return text
	}
	if width <= 1 {
		return runewidth.Truncate(text, width, "")
	}
	if dot := strings.LastIndex(text, "."); dot > 0 {
		own := text[dot+1:]
		if headW := width - 1 - runewidth.StringWidth(own); own != "" && headW >= peerListNameHeadMinWidth {
			return runewidth.Truncate(text[:dot], headW, "") + "…" + own
		}
	}
	runes := []rune(text)
	headW := (width - 1) / 2
	tailW := width - 1 - headW
	tail := ""
	for i := len(runes) - 1; i >= 0; i-- {
		next := string(runes[i:])
		if runewidth.StringWidth(next) > tailW {
			break
		}
		tail = next
	}
	return runewidth.Truncate(text, headW, "") + "…" + tail
}

// elidePathHead shortens a path wider than width cells by dropping leading
// directories behind "…/", so what is left is the end of the path — the part
// that names the project. A last element wider than width on its own is cut
// at its end instead.
func elidePathHead(path string, width int) string {
	if runewidth.StringWidth(path) <= width {
		return path
	}
	parts := strings.Split(path, "/")
	kept := ""
	for i := len(parts) - 1; i >= 0; i-- {
		next := parts[i]
		if kept != "" {
			next += "/" + kept
		}
		if runewidth.StringWidth("…/"+next) > width {
			break
		}
		kept = next
	}
	if kept == "" {
		return runewidth.Truncate(parts[len(parts)-1], width, "…")
	}
	return "…/" + kept
}

// Query and line-range recovery responses start with a Markdown heading and
// then contain literal, line-oriented tool output. Fence that tail so Markdown
// rendering preserves every source line instead of folding adjacent lines into
// one paragraph. Full-output recovery remains untouched because it may already
// be Markdown from an MCP tool.
func normalizeRetrievedOutputMarkdown(body string) string {
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(strings.ToLower(body), "# output ") {
		return body
	}
	end := strings.IndexByte(body, '\n')
	if end < 0 {
		return body
	}
	heading := strings.TrimSpace(body[:end])
	literal := strings.TrimSpace(body[end+1:])
	if literal == "" || strings.HasPrefix(literal, "```") {
		return body
	}
	fence := "```"
	for strings.Contains(literal, fence) {
		fence += "`"
	}
	return heading + "\n\n" + fence + "\n" + literal + "\n" + fence
}

// mcpTextState distinguishes MCP content envelopes from arbitrary JSON. An
// envelope with no usable text is still recognized so callers can suppress the
// raw transport JSON and show their usual empty-output state.
type mcpTextState uint8

const (
	mcpTextUnrecognized mcpTextState = iota
	mcpTextEmpty
	mcpTextFound
)

// extractMCPToolOutputText unwraps the textual payload carried by an MCP result
// envelope. A result may arrive directly, inside a generic `output` string, or
// as a JSON-encoded string; recurse only a few levels to keep malformed output
// inexpensive and safe to display.
func extractMCPToolOutputText(content string) string {
	if text, state := extractMCPText(content, 0); state != mcpTextUnrecognized {
		return text
	}
	return strings.TrimSpace(content)
}

const maxMCPTextEnvelopeDepth = 4

func extractMCPText(content string, depth int) (string, mcpTextState) {
	content = strings.TrimSpace(content)
	if content == "" || depth >= maxMCPTextEnvelopeDepth {
		return "", mcpTextUnrecognized
	}
	var value any
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		return "", mcpTextUnrecognized
	}
	return extractMCPTextValue(value, depth)
}

func extractMCPTextValue(value any, depth int) (string, mcpTextState) {
	if depth >= maxMCPTextEnvelopeDepth {
		return "", mcpTextUnrecognized
	}
	switch v := value.(type) {
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return "", mcpTextUnrecognized
		}
		if nested, state := extractMCPText(text, depth+1); state != mcpTextUnrecognized {
			return nested, state
		}
		return text, mcpTextFound
	case []any:
		texts := make([]string, 0, len(v))
		state := mcpTextUnrecognized
		for _, item := range v {
			text, itemState := extractMCPTextValue(item, depth+1)
			if itemState == mcpTextUnrecognized {
				continue
			}
			state = mcpTextFound
			if text != "" {
				texts = append(texts, text)
			}
		}
		if state != mcpTextUnrecognized {
			return strings.Join(texts, "\n\n"), state
		}
	case map[string]any:
		if content, ok := v["content"].([]any); ok {
			texts := make([]string, 0, len(content))
			for _, item := range content {
				block, ok := item.(map[string]any)
				if !ok {
					continue
				}
				text, _ := block["text"].(string)
				text = strings.TrimSpace(text)
				if text != "" {
					texts = append(texts, text)
				}
			}
			// Join with a blank line so each block stays a distinct Markdown
			// region. A content envelope is recognized even when no item has
			// usable text, preventing wrapper metadata from reaching the UI.
			if len(texts) == 0 {
				return "", mcpTextEmpty
			}
			return strings.Join(texts, "\n\n"), mcpTextFound
		}
		for _, key := range []string{"output", "result", "text", "content"} {
			if wrapped, ok := v[key]; ok {
				if extracted, state := extractMCPTextValue(wrapped, depth+1); state != mcpTextUnrecognized {
					return extracted, state
				}
			}
		}
	}
	return "", mcpTextUnrecognized
}

// mcpToolOutputBody renders the human-facing result of a completed MCP tool
// call: stdout/result-preview sections when present, otherwise the raw payload
// captured under the "output:" section (unwrapped from its JSON envelope so it
// reads as plain text rather than an escaped blob). Long bodies are clipped with
// a click-to-expand hint by the caller.
func mcpToolOutputBody(content string) string {
	text, _ := mcpToolOutputBodyResult(content)
	return text
}

func mcpToolOutputBodyResult(content string) (string, bool) {
	if extracted, state := extractMCPText(content, 0); state != mcpTextUnrecognized {
		return extracted, true
	}

	fallback := ""
	for _, output := range []string{visibleToolOutput(content), mcpOutputSectionBody(content)} {
		output = strings.TrimSpace(output)
		if output == "" {
			continue
		}
		if extracted, state := extractMCPText(output, 0); state != mcpTextUnrecognized {
			return extracted, true
		}
		if fallback == "" {
			fallback = extractMCPToolOutputText(output)
		}
	}
	if fallback != "" {
		return fallback, false
	}
	return compactPlainLine(content), false
}

func mcpOutputSectionBody(content string) string {
	idx := strings.Index(strings.ToLower(content), "output:")
	if idx < 0 {
		return ""
	}
	rest := content[idx+len("output:"):]
	fence := strings.Index(rest, "```")
	if fence < 0 {
		return ""
	}
	rest = rest[fence+3:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		if lang := strings.TrimSpace(rest[:nl]); lang != "" && !strings.ContainsAny(lang, "{[\"") {
			rest = rest[nl+1:] // drop the ```json language tag line
		}
	}
	end := strings.LastIndex(rest, "```")
	if end < 0 {
		return ""
	}
	raw := strings.TrimSpace(rest[:end])
	if raw == "" {
		return ""
	}
	return raw
}

func visibleToolOutput(content string) string {
	sections := toolOutputSections(content)
	if len(sections) > 0 {
		return stripToolOutputInlineNotes(strings.Join(sections, "\n"))
	}
	return stripToolOutputInlineNotes(stripToolMetadataSections(content))
}

func isReadLikeTool(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "read", "read_file":
		return true
	}
	return false
}

func isDiffTool(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "edit_file", "edit", "write_file", "write":
		return true
	}
	return false
}

func isMarkdownBodyTool(title string) bool {
	if isMemoryQueryTool(title) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "web_fetch", "webfetch", "web_search", "websearch", "retrieve_output",
		// A peer message is Markdown the model wrote for another agent.
		"peer_send":
		return true
	}
	return false
}

// webFetchMarkdownBody preserves newly formatted Markdown verbatim and also
// repairs legacy completion cards that still contain the old generic
// `output:` JSON envelope.
func webFetchMarkdownBody(content string) string {
	trimmed := strings.TrimSpace(content)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "output:") && strings.Contains(lower, "```json") {
		if body, recognized := tool.FormatWebFetchResult(trimmed); recognized {
			return body
		}
		return "Web fetch completed, but its content could not be displayed."
	}
	return content
}

// memoryToolOutputBody guards the memory card against transport data: a payload
// that never went through agentnotify (a legacy or malformed row) must show a
// neutral line rather than raw JSON.
func memoryToolOutputBody(content string) string {
	if isToolOutputJSON(content) || strings.Contains(strings.ToLower(content), "```json") {
		return "Memory results could not be displayed."
	}
	return content
}

// readFileContentLineCount counts the lines of file content inside the code fence
// of read_file tool output. The output format is:
//
//	path: `/path/to/file`
//
//	```lang
//	<content lines>
//	```
func readFileContentLineCount(content string) int {
	body := extractAnyFencedBody(content)
	if body == "" {
		return 0
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return 0
	}
	return strings.Count(body, "\n") + 1
}

func toolOutputSections(content string) []string {
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	out := []string{}
	for i := 0; i < len(lines); i++ {
		label := strings.TrimSpace(strings.ToLower(lines[i]))
		if label != "stdout:" && label != "stderr:" && label != "stdout preview:" && label != "result preview:" {
			continue
		}
		if section := extractFencedSection(lines, &i); section != "" {
			out = append(out, section)
		}
	}
	return out
}

// extractFencedSection reads the fence that follows the section label on
// lines[*idx] and leaves *idx on its closing line, so the caller's loop resumes
// after the section. The fence opens with any run of three or more backticks
// (fenceFor escalates the run when the body quotes a fence of its own) and only
// a fence of that same length closes it.
func extractFencedSection(lines []string, idx *int) string {
	body, _, last, ok := fencedBodyAt(lines, *idx+1)
	if !ok {
		return ""
	}
	*idx = last
	return trimBlankFenceEdges(strings.Split(body, "\n"))
}

// fencedBodyAt reads the fence that follows line i (blank lines allowed
// between): its info string, its body without the opening and closing lines,
// and the index of its closing line (the last line of the body when a clamp
// cut the card before the fence closed).
func fencedBodyAt(lines []string, i int) (body, info string, last int, ok bool) {
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			break
		}
	}
	if i >= len(lines) {
		return "", "", i, false
	}
	trimmed := strings.TrimSpace(lines[i])
	n := 0
	for n < len(trimmed) && trimmed[n] == '`' {
		n++
	}
	if n < 3 {
		return "", "", i, false
	}
	info = strings.TrimSpace(trimmed[n:])
	close := strings.Repeat("`", n)
	var out []string
	for i++; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") == close {
			return strings.Join(out, "\n"), info, i, true
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n"), info, len(lines) - 1, true
}

func stripToolMetadataSections(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	out := []string{}
	skipNextFence := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if trimmed == "" {
			continue
		}
		if skipNextFence {
			if strings.HasPrefix(trimmed, "```") {
				for i+1 < len(lines) {
					i++
					if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
						break
					}
				}
			}
			skipNextFence = false
			continue
		}
		switch {
		case strings.HasPrefix(lower, "tool:"),
			strings.HasPrefix(lower, "status:"),
			strings.HasPrefix(lower, "purpose:"),
			strings.HasPrefix(lower, "command:"),
			strings.HasPrefix(lower, "invocation:"),
			strings.HasPrefix(lower, "input:"),
			strings.HasPrefix(lower, "output:"),
			strings.HasPrefix(lower, "path:"),
			strings.HasPrefix(lower, "result preview:"),
			strings.HasPrefix(lower, "stdout preview:"):
			if lower == "input:" || lower == "output:" {
				skipNextFence = true
			}
			continue
		case strings.HasPrefix(trimmed, "```"):
			fenced := []string{}
			for i+1 < len(lines) {
				i++
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					break
				}
				fenced = append(fenced, lines[i])
			}
			if body := trimBlankFenceEdges(fenced); body != "" {
				out = append(out, body)
			}
			continue
		case strings.HasPrefix(trimmed, "**") && strings.HasSuffix(trimmed, "**"):
			continue
		case strings.HasPrefix(trimmed, tool.DiffUnavailableNotePrefix):
			// A historical shell card's unavailable note is not command output:
			// command output always sits inside a labelled fence, which never
			// reaches this function. Drop the line like a metadata label, so an
			// old card reads the way the engine writes it now (owner 2026-11-18).
			continue
		}
		out = append(out, line)
	}
	// TrimRight preserves leading indentation on the first content line while
	// still removing trailing blank lines.
	return strings.TrimRight(strings.Join(out, "\n"), "\n\t\r ")
}

func stripToolOutputInlineNotes(content string) string {
	if strings.TrimSpace(content) == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if trimmed == "" {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(lower, "preview truncated:") {
			continue
		}
		if strings.HasPrefix(lower, "[tool output truncated for context:") {
			continue
		}
		out = append(out, line)
	}
	joined := strings.Join(out, "\n")
	return trimBlankFenceEdges(strings.Split(joined, "\n"))
}

func trimBlankFenceEdges(lines []string) string {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

func compactPlainLine(content string) string {
	inFence := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if lower == "input:" || lower == "output:" || lower == "stdout:" ||
			lower == "stderr:" || lower == "stdout preview:" || lower == "result preview:" {
			continue
		}
		if strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") {
			continue
		}
		return cleanInlineDetail(line)
	}
	return ""
}

func cleanInlineDetail(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "`")
	s = strings.TrimSpace(strings.Trim(s, "`"))
	s = strings.TrimPrefix(s, "**")
	s = strings.TrimSuffix(s, "**")
	return strings.TrimSpace(s)
}

func (r *Renderer) renderUserMessage(content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	termWidth := r.layoutTermWidth()

	content = wrapCardContent(content, termWidth-lipgloss.Width(composerPromptMarker)-1)
	lines := strings.Split(content, "\n")
	_, _ = fmt.Fprint(r.out, renderSharedBlockBorderLine(termWidth))
	for i, line := range lines {
		if i == 0 {
			r.writeSharedBlockPromptLine(line, termWidth)
		} else {
			r.writeSharedBlockContinuationLine(line, termWidth)
		}
	}
	_, _ = fmt.Fprint(r.out, renderSharedBlockBorderLine(termWidth))
	// Blank spacer below the user message so the activity area that follows is
	// not glued to the card. Default-background row = real whitespace.
	_, _ = fmt.Fprint(r.out, "\x1b[0m\x1b[2K\r\n")
}

// NoteSubagentSpawned records what kind of agent a subagent is, so its own view
// can be titled, and the model that one execution runs on, so the view's footer
// can name it. The surface calls it from the same spawn notification that adds
// the roster row, because the row is dropped the moment the subagent finishes
// while the view it opened stays readable. Entries are never removed.
func (r *Renderer) NoteSubagentSpawned(agentID, agentType string, model ComposerFooter) {
	agentID = strings.TrimSpace(agentID)
	agentType = strings.TrimSpace(agentType)
	if r == nil || agentID == "" || agentType == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subagentTypes == nil {
		r.subagentTypes = make(map[string]string)
	}
	r.subagentTypes[agentID] = agentType
	if strings.TrimSpace(model.Model) == "" && strings.TrimSpace(model.ReasoningEffort) == "" {
		return
	}
	if r.subagentModels == nil {
		r.subagentModels = make(map[string]ComposerFooter)
	}
	r.subagentModels[agentID] = model
}

func (r *Renderer) SetComposerFooter(footer ComposerFooter) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.footer = footer
}

// ComposerFooterSnapshot returns a copy of the footer the composer currently
// shows, under the renderer's lock. Refresh logic reads the model it is about
// to replace through this rather than the bare field.
func (r *Renderer) ComposerFooterSnapshot() ComposerFooter {
	if r == nil {
		return ComposerFooter{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.footer
}

// SetPlanMode says whether the conversation is in Plan mode, which the footer
// shows for as long as it lasts.
func (r *Renderer) SetPlanMode(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.planMode = on
}

// planModeFooterLabel is the footer's Plan-mode segment, which also says how
// to leave it. Shift+tab cycles the modes now rather than toggling one, so the
// segment says what the key does rather than what leaving would mean.
const planModeFooterLabel = "plan mode (shift+tab to cycle)"

// fullAccessFooterLabel is the footer's full-access segment: the one posture
// with no questions left, so it is named wherever it is in force — picked with
// /permissions, forced by the environment, or the only posture a machine with
// no sandbox can run (plan 215 §3.6).
const fullAccessFooterLabel = "full access (shift+tab to cycle)"

// SetFullAccess says whether the conversation on screen runs with full access.
// Plan mode outranks it in the footer when both hold: plan mode is the state
// the next turn is prepared in, and full access is what it will run under.
func (r *Renderer) SetFullAccess(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fullAccess = on
}

// SetCopyOnSelect says whether releasing a selection inside an edit target
// copies it (features.copy_on_select). The nil guard follows SetFullAccess:
// the config panel can be built without a renderer (sectionPanel in tests).
func (r *Renderer) SetCopyOnSelect(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copyOnSelect = on
}

// SetPeerCount says how many other agents are working in the conversation's
// directory tree, for the footer's ⇄ segment; zero removes it.
func (r *Renderer) SetPeerCount(n int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if n < 0 {
		n = 0
	}
	r.peerCount = n
}

// SetProcessCount says how many of the conversation's background processes are
// still running, for the footer's ⚙ segment; zero removes it (plan 654).
func (r *Renderer) SetProcessCount(n int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if n < 0 {
		n = 0
	}
	r.processCount = n
}

// memoryRecallCounts is the footer entry's two figures: how many of this
// session tree's recalled memories the model cited, and how many entered its
// model context at all.
type memoryRecallCounts struct {
	Cited, Recalled int
}

// SetMemoryRecallCounts says what this conversation's memory recall totals
// are, for the footer's read-only `memories M/N` entry (plan 585); nothing
// recalled removes the entry and leaves nothing to open.
func (r *Renderer) SetMemoryRecallCounts(cited, recalled int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if recalled < 1 {
		r.memoryRecall = memoryRecallCounts{}
		return
	}
	if cited < 0 {
		cited = 0
	}
	if cited > recalled {
		cited = recalled
	}
	r.memoryRecall = memoryRecallCounts{Cited: cited, Recalled: recalled}
}

// memoryRecallRecalled is how many memories the footer's entry says entered
// this conversation's context — zero while the entry is not on screen. It is
// the loop's own question ("is there an entry yet?"), answered under the lock
// the setter takes.
func (r *Renderer) memoryRecallRecalled() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memoryRecall.Recalled
}

// batchReadOnlyFooterLabel is the footer's segment in a batch project: nothing
// typed here runs, so the footer names what the terminal is instead of what
// the next turn will be.
const batchReadOnlyFooterLabel = "batch read-only"

// SetBatchReadOnly says whether the conversation on screen is a batch
// execution. The footer answers with the read-only segment for as long as it
// lasts, in place of the Plan-mode one.
func (r *Renderer) SetBatchReadOnly(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.batchReadOnly = on
}

// SetProjectType records the type the conversation on screen was born with;
// the deliverables group reads it to keep or drop rows outside the project.
func (r *Renderer) SetProjectType(projectType string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.projectType = state.NormalizeProjectType(projectType)
}

// SetComposerTokenStats updates the live token figures shown on the right side
// of the composer footer for one view ("" for the conversation's own, a roster
// key for a subagent's) and re-renders the composer if it is active.
func (r *Renderer) SetComposerTokenStats(view string, stats ComposerTokenStats) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.composerTokens == nil {
		r.composerTokens = ComposerTokenStatsByView{}
	}
	r.composerTokens.set(view, stats)
	r.mu.Unlock()
}

// ComposerTokenStats returns a snapshot of one view's composer token stats.
func (r *Renderer) ComposerTokenStats(view string) ComposerTokenStats {
	if r == nil {
		return ComposerTokenStats{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.composerTokens.get(view)
}

// SetSessionOutputRate updates one view's output-rate readout: "" for the main
// agent's conversation, a roster key for a subagent's. Zero or negative clears
// it: the footer then shows nothing for the rate.
func (r *Renderer) SetSessionOutputRate(view string, rate float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sessionOutputRates == nil {
		r.sessionOutputRates = SessionOutputRatesByView{}
	}
	r.sessionOutputRates.set(view, rate)
	r.mu.Unlock()
}

// SessionOutputRate returns one view's current output-rate reading.
func (r *Renderer) SessionOutputRate(view string) float64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionOutputRates.get(view)
}

// RefreshComposerTokenUsage updates only the in/out figures of one view's
// composer footer, preserving the Active flag and PercentLeft captured from the
// last budget update. The footer's in/out must stay in lockstep with the live
// "Working"/"Worked for" line, which refreshes on every token-usage delta; the
// budget message that carries PercentLeft fires less often, so refreshing in/out
// only when it arrives left the footer trailing the working line by many deltas.
// No-op when the footer is not active, so it never lights up a blank footer.
func (r *Renderer) RefreshComposerTokenUsage(view string, inputTokens, outputTokens int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	stats := r.composerTokens.get(view)
	if !stats.Active {
		r.mu.Unlock()
		return
	}
	stats.InputTokens = inputTokens
	stats.OutputTokens = outputTokens
	if r.composerTokens == nil {
		r.composerTokens = ComposerTokenStatsByView{}
	}
	r.composerTokens.set(view, stats)
	r.mu.Unlock()
}

func formatComposerTokenStats(stats ComposerTokenStats) string {
	if !stats.Active {
		return ""
	}
	// Token in/out figures are tracked but no longer painted; the footer
	// reports only the auto-compact budget and the context window.
	parts := make([]string, 0, 2)
	if stats.PercentLeft > 0 {
		parts = append(parts, fmt.Sprintf("%d%%", stats.PercentLeft))
	} else {
		parts = append(parts, "compact pending")
	}
	if stats.ContextWindow > 0 {
		parts = append(parts, formatTokensCompact(stats.ContextWindow))
	}
	return strings.Join(parts, "/")
}

// formatSessionOutputRate renders the engine's rounded reading. Anything that
// is not a positive finite number has no reading and renders nothing: no
// "0.0", no placeholder.
func formatSessionOutputRate(rate float64) string {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f tok/s", rate)
}

func layoutComposerFooter(left, right string, maxWidth int) string {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if maxWidth <= 0 {
		return ""
	}
	if right == "" {
		return runewidth.Truncate(left, maxWidth, "…")
	}
	if left == "" {
		return runewidth.Truncate(right, maxWidth, "…")
	}
	leftWidth := runewidth.StringWidth(left)
	rightWidth := runewidth.StringWidth(right)
	if leftWidth+3+rightWidth <= maxWidth {
		return left + strings.Repeat(" ", maxWidth-leftWidth-rightWidth) + right
	}
	if rightWidth+3 >= maxWidth {
		return runewidth.Truncate(right, maxWidth, "…")
	}
	return runewidth.Truncate(left, maxWidth-rightWidth-1, "…") + " " + right
}

// ComposerRenderState bundles all data the renderer needs to paint the
// composer area including the non-modal slash overlay rows below it.
type ComposerRenderState struct {
	Text         string
	Cursor       *int
	PendingInput ComposerPendingInputPreview
	AgentRoster  AgentRosterSnapshot
	// RosterFocused is true once the user has moved keyboard focus onto the
	// roster panel via Down. Only the focused row gets the per-kind hint text.
	RosterFocused bool
	// SlashMenu is the slash menu open under the composer, nil when none is.
	SlashMenu *slashPanel
	// OverlayRows is the @ mention menu under the composer.
	OverlayRows  []OverlayRow
	ArgumentHint string
	// SuggestionGhost is the next-step offer drawn dim over an empty draft
	// (plan 344); empty whenever the composer holds text or a menu owns the keys.
	SuggestionGhost string
	// ReadOnly draws the composer with no input box and no caret: the view it
	// belongs to takes no typing. It is a subagent's view while that subagent
	// is idle — the raw reader takes no edits there either (composerReadOnly).
	ReadOnly bool
}

// ComposerPendingInputPreview mirrors the active-run input queues shown above
// the composer while a turn is still running.
type ComposerPendingInputPreview struct {
	PendingSteers  []string
	RejectedSteers []string
	QueuedMessages []string
	// Editable reports whether the queue holds at least one message the person
	// wrote — the only entries the recall key can hand back. Another agent's
	// message stays queued for its own turn, so it makes no entry editable.
	Editable bool
}

// OverlayRow is one row of the composer's @ mention menu under the input
// line. Lead is the row's name column, already
// padded to the menu's alignment; Text is what the row says, wrapped under
// itself at the terminal width and never cut short.
type OverlayRow struct {
	Lead     string
	Text     string
	Selected bool
}

// composerMenuRows is how many screen lines the composer's inline menu takes.
const composerMenuRows = 8

// composerMenuLines lays out the composer's inline menu at the terminal width:
// every row whole, within composerMenuRows screen lines around the selected
// row, padded so the menu keeps its height while the list narrows.
func (r *Renderer) composerMenuLines(rows []OverlayRow, termWidth int) []string {
	rendered := make([][]string, len(rows))
	heights := make([]int, len(rows))
	selected := 0
	for i, row := range rows {
		rendered[i] = composerMenuRowLines(row, termWidth)
		heights[i] = len(rendered[i])
		if row.Selected {
			selected = i
		}
	}
	start, end := menuWindowAround(heights, selected, composerMenuRows)
	lines := make([]string, 0, composerMenuRows)
	for _, row := range rendered[start:end] {
		lines = append(lines, row...)
	}
	for len(lines) < composerMenuRows {
		lines = append(lines, "")
	}
	return lines
}

// composerMenuRowLines renders one inline-menu row: indented, its lead, then
// its text wrapped one column short of the terminal width with continuation
// lines hanging under the text.
func composerMenuRowLines(row OverlayRow, termWidth int) []string {
	const indent = "  "
	leadWidth := runewidth.StringWidth(row.Lead)
	parts := wrapMenuText(row.Text, termWidth-1-len(indent)-leadWidth)
	lines := make([]string, len(parts))
	for i, part := range parts {
		lead := row.Lead
		if i > 0 {
			lead = strings.Repeat(" ", leadWidth)
		}
		line := indent + lead + part
		if row.Selected {
			line = "\x1b[48;5;240;38;5;110m" + line + sharedBlockReset
		}
		lines[i] = line
	}
	return lines
}

// BeginComposerOverlay is the entry for modal overlays that render IN the
// viewport surface (tool approval, /model picker) instead of taking over the
// whole screen. The transcript stays visible above and the overlay content is
// painted as a bottom-pinned block (with a separator rule) via
// SetOverlayComposer, so the main surface's mouse text-selection applies to
// overlay rows too. In non-viewport mode the composer is hidden while the
// overlay renders directly. Pairs with EndOverlay.
func (r *Renderer) BeginComposerOverlay() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishTransientLocked("")
	r.overlayActive = true
	// The composer's anchors are about to be renumbered by the overlay's rows:
	// a selection made in the composer, or in the overlay that just closed,
	// names cells of a block that is no longer on screen.
	r.clearFieldSpaceSelectionLocked()
	// cursorRow must be -1 (not the zero value 0) so that a racing
	// paintViewportLocked (triggered by an agent frame arriving between
	// BeginComposerOverlay and the first SetOverlayComposer) hides the
	// hardware cursor instead of showing it at an off-screen row that the
	// terminal clamps onto a visible option. The real cursorRow is set
	// moments later by SetOverlayComposer.
	r.overlayComposer = composerBlock{cursorRow: -1}
	r.overlayPanel = nil
	r.overlayScrollOffset = 0
	r.overlaySoftWrap = false
	r.overlayFocusRow, r.overlayFocusPending = -1, false
	// A field's caret describes text this overlay owned: the composer's own
	// text, or the next modal's, has no cell it names.
	r.overlayFocusCaret = softWrapCaret{}
}

// IsViewportMode reports whether the renderer is in the interactive alt-screen
// viewport mode (real terminal).
func (r *Renderer) IsViewportMode() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.viewportMode
}

// SetOverlayComposer installs modal overlay lines to display as the bottom
// composer block while a composer overlay is active in viewport mode. The
// transcript above is preserved; a separator rule is prepended at paint time
// to delimit the overlay from the conversation. The block becomes the viewport
// selection source (vpLastComposer), so drag-to-select + release-to-copy works
// on overlay text with the same semantics as the main turn. cursorRow/Col
// position the hardware cursor within the block (0-based, excluding the
// separator); pass cursorRow < 0 to hide the cursor.
func (r *Renderer) SetOverlayComposer(lines []string, cursorRow, cursorCol int) {
	r.setOverlayComposer(lines, cursorRow, cursorCol, false, overlayKeepScroll, 0, 0, softWrapCaret{})
}

// overlayKeepScroll is the top row SetOverlayComposerAt takes to leave the
// overlay's scroll where it is.
const overlayKeepScroll = -1

// SetOverlayComposerAt installs overlay lines and places the overlay's scroll
// for them in the same paint. top is the content row the overlay starts at,
// clamped to the end of the content, so overlayScrollToEdge pins the end — which
// keeps an approval's decision rows, at the bottom of the block, on screen under
// a body (a full file diff, say) far taller than the overlay area — and
// overlayKeepScroll leaves the scroll alone. The rows [focusStart, focusEnd),
// empty for none, are an option list's selection with whatever must be read
// along with it, which no hardware cursor marks for the paint to follow: the
// paint then brings them on screen moving as little as it can, so a list taller
// than the overlay never scrolls its selection out of sight. A range taller
// than the overlay keeps its start. Callers use it for the renders that follow
// a decision key and SetOverlayComposer for the renders that follow a scroll
// key, so a deliberate scroll up through the body is not undone by the repaint
// that follows it.
func (r *Renderer) SetOverlayComposerAt(lines []string, cursorRow, cursorCol, top, focusStart, focusEnd int) {
	r.setOverlayComposer(lines, cursorRow, cursorCol, false, top, focusStart, focusEnd, softWrapCaret{})
}

// SetSoftWrappingOverlayComposer installs logical modal-overlay lines that are
// reflowed to the current viewport width on every paint. This is intended for
// user_interaction, whose prompts and option descriptions are arbitrary model
// text. Keeping the unwrapped source here also makes terminal resize reflow the
// overlay without waiting for another key event. top and the focus range are
// SetOverlayComposerAt's, only the focus counts the logical lines installed
// here: the paint maps them onto the rows the reflow produced and keeps those
// on screen, so a list taller than the overlay never scrolls its pointer out
// of sight.
func (r *Renderer) SetSoftWrappingOverlayComposer(lines []string, cursorRow, cursorCol, top int, focus softWrapFocus) {
	r.setOverlayComposer(lines, cursorRow, cursorCol, true, top, focus.Start, focus.End, focus.Caret)
}

func (r *Renderer) setOverlayComposer(lines []string, cursorRow, cursorCol int, softWrap bool, top, focusStart, focusEnd int, caret softWrapCaret) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.overlayActive = true
	// Strip stray BEL bytes from overlay content so modal text (which can come
	// from tool/user input) does not ring the terminal bell.
	clean := make([]string, len(lines))
	for i, line := range lines {
		clean[i] = stripTerminalBells(line)
	}
	r.overlayComposer = composerBlock{lines: clean, cursorRow: cursorRow, cursorCol: cursorCol}
	r.overlayPanel = nil
	r.overlaySoftWrap = softWrap
	r.overlayFocusRow, r.overlayFocusEnd = focusStart, focusEnd
	r.overlayFocusCaret = caret
	r.overlayFocusPending = focusStart >= 0 && focusEnd > focusStart
	if top >= 0 {
		// Clamped against the lines just installed, so the offset the paint
		// below uses is already inside the new content.
		r.overlayScrollOffset = min(top, r.overlayMaxScrollLocked())
	}
	r.paintViewportLocked()
}

// SetOverlayPanel shows a slash panel in the overlay area. The panel is laid
// out at every paint, so it reflows on resize and scrolls its body within
// slashPanelHeight rows. top shows the body from its first row — a panel just
// opened or a page just switched. The focus is brought into view when it
// moved, or on every install when follow is set: a picker re-installs only on
// a key, which always wants the selection shown, while a panel also repaints
// on ticks, which must not undo a wheel scroll over an unchanged selection.
func (r *Renderer) SetOverlayPanel(p slashPanel, top, follow bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.overlayActive = true
	r.overlayComposer = composerBlock{cursorRow: -1}
	r.overlayPanel = &p
	r.overlaySoftWrap = false
	if top {
		r.overlayScrollOffset = 0
	}
	focus := -1
	if p.focusEnd > p.focusStart {
		focus = p.focusStart
	}
	if follow || top || focus != r.overlayFocusRow {
		r.overlayFocusPending = focus >= 0
	}
	r.overlayFocusRow = focus
	r.paintViewportLocked()
}

// SetOverlayNote sets the line the renderer shows under whatever overlay is
// open (empty clears it) and repaints when an overlay is on screen.
func (r *Renderer) SetOverlayNote(note string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.overlayNote == note {
		return
	}
	r.overlayNote = note
	if r.overlayActive {
		r.paintViewportLocked()
	}
}

// ResetOverlayScroll clears any stale scroll offset left by a previous modal
// overlay so the next freshly-opened overlay starts from the top.
func (r *Renderer) ResetOverlayScroll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.overlayScrollOffset = 0
}

// EndOverlay re-enables composer rendering after a modal overlay closes. The
// composer repaints lazily on the next status tick / input render, so any text
// the overlay flow prints afterward (e.g. an approval confirmation) lands above
// the restored composer rather than under it. In viewport mode it repaints the
// whole retained transcript + composer, restoring the main turn.
func (r *Renderer) EndOverlay() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.composerSuppressed = false
	r.overlayActive = false
	// An overlay's field is gone: its anchors must not land on the composer
	// text that takes the block back.
	r.clearFieldSpaceSelectionLocked()
	r.overlayComposer = composerBlock{cursorRow: -1}
	r.overlayPanel = nil
	r.overlaySoftWrap = false
	r.overlayFocusRow, r.overlayFocusPending = -1, false
	r.overlayFocusCaret = softWrapCaret{}
	r.paintViewportLocked()
}

// ForceRepaint is the user's one-shot "repaint everything" (Ctrl+L): it drops
// the paint shadow, the painter's model of the physical screen, and repaints
// every row, re-aligning the model with reality after anything wrote to the
// terminal behind the painter's back. It is a user-triggered operation, not
// part of the per-frame path, so damage tracking's change-only repaints are
// untouched.
func (r *Renderer) ForceRepaint() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropPaintShadowLocked()
	r.paintViewportLocked()
}

// RenderComposerState renders the composer with optional overlay rows below it.
func (r *Renderer) RenderComposerState(cs ComposerRenderState) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A selection is a range of the text as it was painted, so it cannot outlive
	// an edit of that text or a caret move by keyboard: dropping it here is what
	// a native editor does (arrow keys collapse a selection), and it is also what
	// keeps a stale range from deleting characters the user never selected. A
	// drag does not move the caret, so a selection made by dragging survives.
	if cs.Text != r.composerState.Text ||
		composerCursorValue(cs.Cursor) != composerCursorValue(r.composerState.Cursor) {
		r.clearFieldSpaceSelectionLocked()
	}
	r.composerState = cs
	if !r.transientActive {
		r.finishTransientLocked("")
	}
	r.paintViewportLocked()
}

// composerCursorValue reads a render state's caret position, -1 when the state
// carries none. The field is a pointer so "no caret" is expressible; only the
// value is meaningful, because the pointer itself is fresh on every render.
func composerCursorValue(cursor *int) int {
	if cursor == nil {
		return -1
	}
	return *cursor
}

type composerLayout struct {
	lines            []string
	cursorRowFromTop int
	cursorCol        int
	// spans is the byte range of the text each visual line shows, in the same
	// order as lines. The cursor position is derived from it, and so is the
	// reverse mapping a mouse click needs to turn a screen cell back into a
	// caret position in the composer buffer.
	spans []visualLineSpan
}

const composerPendingInputPreviewLineLimit = 3

func normalComposerContentWidth(termWidth int) int {
	prefixWidth := maxInt(lipgloss.Width(composerPromptMarker), lipgloss.Width("  "))
	// Leave an extra safety column beyond the explicit prompt/indent width so
	// terminals never hit the last printable cell and trigger hardware autowrap
	// before tui's own soft-wrap layout takes over.
	contentWidth := termWidth - prefixWidth - 2
	if contentWidth < 1 {
		contentWidth = 1
	}
	return contentWidth
}

func normalComposerLinePrefixWidth(row int) int {
	if row <= 0 {
		return lipgloss.Width(composerPromptMarker)
	}
	return lipgloss.Width("  ")
}

func layoutNormalComposer(text string, cursor *int, termWidth int) composerLayout {
	contentWidth := normalComposerContentWidth(termWidth)
	// Wrap the full text once, tracking each visual line's byte-offset span.
	// The cursor position is derived from these spans (not by re-wrapping the
	// text prefix) so that a caret sitting exactly at a soft-wrap break point -
	// right after the space consumed between two visual lines - is placed on the
	// next line instead of drifting into the trailing blank of the previous one.
	spans := wrapCardContentSpans(text, contentWidth)
	lines := make([]string, len(spans))
	for i, s := range spans {
		lines[i] = s.content
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	runeCount := utf8.RuneCountInString(text)
	cursorRunes := runeCount
	if cursor != nil {
		cursorRunes = *cursor
		if cursorRunes < 0 {
			cursorRunes = 0
		}
		if cursorRunes > runeCount {
			cursorRunes = runeCount
		}
	}
	cursorRow, contentCol := composerCursorVisualPos(text, cursorRunes, spans)
	cursorCol := contentCol + normalComposerLinePrefixWidth(cursorRow)
	return composerLayout{
		lines:            lines,
		cursorRowFromTop: cursorRow,
		cursorCol:        cursorCol,
		spans:            spans,
	}
}

func composerPreviewVisible(p ComposerPendingInputPreview) bool {
	return len(p.PendingSteers) > 0 || len(p.RejectedSteers) > 0 || len(p.QueuedMessages) > 0
}

// composerPreviewHasEditableQueuedInput gates the "edit last queued message"
// hint. It is the queue's own answer: a message another agent wrote is still
// shown here — it is going to run — but the recall key cannot hand it back,
// because it is not the person's to edit. The queue drops an entry from this
// preview the moment its turn takes it.
func composerPreviewHasEditableQueuedInput(p ComposerPendingInputPreview) bool {
	return p.Editable
}

func formatComposerPendingInputPreview(p ComposerPendingInputPreview, termWidth int) []string {
	if !composerPreviewVisible(p) || termWidth < 4 {
		return nil
	}
	lines := []string{}
	appendBlankBetweenSections := func() {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
	}
	appendWrapped := func(text string, initialIndent string, subsequentIndent string, limit int, italic bool) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		width := termWidth - lipgloss.Width(initialIndent) - 1
		if width < 1 {
			width = 1
		}
		wrapped := strings.Split(wrapCardContent(text, width), "\n")
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		for i, line := range wrapped {
			if i >= limit {
				lines = append(lines, dimComposerPreviewLine(subsequentIndent+"…", false, termWidth))
				return
			}
			indent := initialIndent
			if i > 0 {
				indent = subsequentIndent
			}
			lines = append(lines, dimComposerPreviewLine(indent+line, italic, termWidth))
		}
	}
	appendHeader := func(header string) {
		lines = append(lines, formatComposerPreviewHeader(header, termWidth))
	}
	appendPendingHeader := func() {
		title := "Messages to be submitted after next tool call"
		hint := " (press esc to interrupt and send immediately)"
		firstLineMax := termWidth - lipgloss.Width("• ") - 1
		if firstLineMax < 1 {
			firstLineMax = 1
		}
		if lipgloss.Width(title+hint) <= firstLineMax {
			lines = append(lines, formatComposerPreviewPendingHeader(title, hint, termWidth))
			return
		}
		lines = append(lines, formatComposerPreviewHeader(title, termWidth))
		hintText := strings.TrimSpace(hint)
		width := termWidth - lipgloss.Width("  ") - 1
		if width < 1 {
			width = 1
		}
		for _, line := range strings.Split(wrapCardContent(hintText, width), "\n") {
			lines = append(lines, dimComposerPreviewLine("  "+line, false, termWidth))
		}
	}

	if len(p.PendingSteers) > 0 {
		appendPendingHeader()
		for _, steer := range p.PendingSteers {
			appendWrapped(peerQueuedLine(steer), "  ↳ ", "    ", composerPendingInputPreviewLineLimit, false)
		}
	}
	// Rejected steers share this section instead of getting their own. They are
	// follow-ups by then — a steer that missed its window and now runs after the
	// turn like everything else here. The only thing still separating them is
	// that they run first, which is exactly the order they are listed in. A
	// second header would name an internal failure state the user never chose
	// and cannot act on differently.
	if queued := append(append([]string{}, p.RejectedSteers...), p.QueuedMessages...); len(queued) > 0 {
		appendBlankBetweenSections()
		appendHeader("Queued follow-up inputs")
		for _, message := range queued {
			appendWrapped(peerQueuedLine(message), "  ↳ ", "    ", composerPendingInputPreviewLineLimit, true)
		}
	}
	// Indented to the section body rather than to a message row: the shortcuts
	// act on the queue as a whole, not on the last message listed above them.
	for _, line := range composerPreviewShortcutLines(composerQueueShortcutHints(p), "  ", termWidth) {
		lines = append(lines, dimComposerPreviewLine(line, false, termWidth))
	}
	return lines
}

const composerQueueShortcutSeparator = " "

// peerQueuedLine is a queued message as the preview rows show it: a peer
// message waiting its turn is the sender's words, never the envelope the model
// will read (plan 246 §3.5). The queue still hands the model the text it
// received — only this display copy is unwrapped, and text that is none of
// these is shown as it arrived.
//
// The envelope is read first, deliberately: a letter whose own words quote a
// delivery note is still a letter, and reading it as the note would rewrite
// what the sender wrote. A note and the forwarded-message notice are both
// system-reminder text rather than envelopes, so their readings come after it
// and each says its one line (plan 420).
func peerQueuedLine(text string) string {
	if _, body, ok := process.PeerEnvelopeDisplay(text); ok {
		return body
	}
	if _, line, ok := process.PeerReceiptDisplay(text); ok {
		return line
	}
	if _, line, ok := process.PeerForwardedNoteDisplay(text); ok {
		return line
	}
	return text
}

// composerQueueShortcutHints lists the queue actions reachable from the composer
// while a run is working, so the queue is operable without the user having to
// already know the keys.
//
// Recall is the whole story: it takes the message out of the queue and puts it
// in the composer, so it has already been cancelled by the time the user decides
// what to do with the draft. There is no separate cancel key to document, and
// esc belongs to pending steers alone — that section's header already says so.
func composerQueueShortcutHints(p ComposerPendingInputPreview) []string {
	hints := make([]string, 0, 2)
	if composerPreviewHasEditableQueuedInput(p) {
		hints = append(hints, "⇧+← recall last queued")
	}
	return append(hints, "tab queue follow-up")
}

// composerPreviewShortcutLines packs hints onto as few rows as fit the terminal.
// Wrapping between whole hints keeps a narrow terminal from truncating one
// mid-key ("⇧+…"), which would leave the shortcut unreadable.
func composerPreviewShortcutLines(hints []string, indent string, termWidth int) []string {
	if len(hints) == 0 {
		return nil
	}
	// displayLineWidth, not lipgloss.Width: the modifier glyphs (⌥ ⇧ ↑ ← ·) are
	// East Asian ambiguous-width, and the row is truncated downstream by
	// runewidth. Measuring with anything else overflows and loses the last key.
	width := termWidth - displayLineWidth(indent) - 1
	if width < 1 {
		width = 1
	}
	var lines []string
	flush := func(row string) {
		if row == "" {
			return
		}
		// A single hint can still outgrow a narrow terminal on its own. Wrap it
		// across rows rather than letting the row truncate, which would cut off
		// the very key the hint documents.
		for _, part := range strings.Split(wrapCardContent(row, width), "\n") {
			lines = append(lines, indent+part)
		}
	}
	row := ""
	for _, hint := range hints {
		if row == "" {
			row = hint
			continue
		}
		if candidate := row + composerQueueShortcutSeparator + hint; displayLineWidth(candidate) <= width {
			row = candidate
			continue
		}
		flush(row)
		row = hint
	}
	flush(row)
	return lines
}

func formatComposerPreviewHeader(header string, termWidth int) string {
	header = strings.TrimSpace(header)
	if header == "" {
		return ""
	}
	width := termWidth - lipgloss.Width("• ") - 1
	if width < 1 {
		width = 1
	}
	header = strings.ReplaceAll(strings.ReplaceAll(header, "\r\n", " "), "\n", " ")
	line := runewidth.Truncate(header, width, "…")
	return sharedBlockReset + "\x1b[2m• " + sharedBlockReset + line + "\x1b[K" + sharedBlockReset
}

func formatComposerPreviewPendingHeader(title string, hint string, termWidth int) string {
	// The row ends in \x1b[K, which is only a plain clear while the content
	// stays short of the terminal width; an unbounded title would fill the
	// row, park the cursor in the deferred-wrap cell, and the \x1b[K would
	// erase the last painted character instead. Bound the title by the width
	// the marker and the hint leave free.
	hint = strings.TrimSpace(hint)
	title = strings.TrimSpace(title)
	budget := termWidth - lipgloss.Width("• ") - lipgloss.Width(hint) - 1
	if budget < 1 {
		hint = ""
		budget = termWidth - lipgloss.Width("• ") - 1
	}
	if budget < 1 {
		budget = 1
	}
	title = runewidth.Truncate(title, budget, "…")
	return sharedBlockReset + "\x1b[2m• " + sharedBlockReset + title + "\x1b[2m" + hint + "\x1b[K" + sharedBlockReset
}

func dimComposerPreviewLine(text string, italic bool, termWidth int) string {
	if termWidth > 0 {
		text = runewidth.Truncate(text, termWidth-1, "…")
	}
	style := "\x1b[2m"
	if italic {
		style += "\x1b[3m"
	}
	return sharedBlockReset + style + text + "\x1b[K" + sharedBlockReset
}

func (r *Renderer) renderComposerStatusLine(text string, termWidth int) string {
	line, _, _, _ := r.composerStatusLine(text, termWidth)
	return line
}

// composerStatusLine renders the live status row and, when the row shows the
// plan-progress token ☑N/M whole, the token's display-column span in it. The
// span is measured on the FINAL row — after the whitespace fold and the
// truncation to the terminal width — so the entry the user can click is exactly
// the token they can see: a token the width cut in half has no span.
func (r *Renderer) composerStatusLine(text string, termWidth int) (line string, startCol, endCol int, hasToken bool) {
	// One column short of the full width, like every other row of this block:
	// the line must never reach the terminal's autowrap threshold and spill
	// onto the spacer row below it, where nothing would ever erase it. The
	// whitespace fold is the same single-line rule the plan labels follow: a
	// status line is one line by definition, and a tab or newline slipping
	// through would spill exactly the same way.
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	text = runewidth.Truncate(text, termWidth-1, "…")
	startCol, endCol, hasToken = planProgressToken(text)
	return sharedBlockReset + "\x1b[2m" + text + "\x1b[K" + sharedBlockReset, startCol, endCol, hasToken
}

// sharedCardPad returns the spaces that carry a shared-card row up to the full
// terminal width, emitted while the card background is the active SGR so every
// cell to the right edge is painted by the row's own bytes. An \x1b[K fill
// cannot do this job portably. It paints in the card's colour only on a
// terminal with back-color-erase. macOS Terminal.app has it, but not every
// terminal does: GNU screen, for one, erases to the default background unless
// its bce is turned on. And even there an erase takes whatever background is
// in effect when it runs, which a row cannot vouch for on its own.
func sharedCardPad(row string, termWidth int) string {
	return strings.Repeat(" ", max(termWidth-lipgloss.Width(row), 0))
}

// renderSharedBlockBorderLine returns the horizontal rule painted at the top
// and bottom of the composer / user-message card. The rule shares the card's
// own background (bg 238). The visible ─ glyphs are one column shorter than
// the card so they never reach the terminal's autowrap threshold; the final
// column is one explicit space on the card background rather than an \x1b[K
// fill, for the reason sharedCardPad gives. The rule color matches the
// forebrain banner logo (#87c3ea dark / #0d6e9c light) so the card frame
// visually ties back to the startup banner.
func renderSharedBlockBorderLine(width int) string {
	if width < 2 {
		width = 1
	} else {
		width = width - 1
	}
	return sharedBlockInputStyle + "\x1b[38;5;245m" + strings.Repeat("─", width) + " " + sharedBlockReset + "\r\n"
}

func renderSharedBlockPromptLine(content string, termWidth int) string {
	row := composerPromptStyle + composerPromptMarker + sharedBlockTextStyle + cardContent(content)
	return row + sharedBlockTextStyle + sharedCardPad(row, termWidth) + sharedBlockReset + "\r\n"
}

func renderSharedBlockContinuationLine(content string, termWidth int) string {
	row := sharedBlockTextStyle + "  " + cardContent(content)
	return row + sharedCardPad(row, termWidth) + sharedBlockReset + "\r\n"
}

// cardContent puts the card's text style back after every full reset inside
// a row's content. An inline chip or an argument hint ends in a reset, which
// would otherwise leave the rest of the row on the terminal's background.
func cardContent(content string) string {
	return strings.ReplaceAll(content, sharedBlockReset, sharedBlockReset+sharedBlockTextStyle)
}

func (r *Renderer) writeSharedBlockPromptLine(content string, termWidth int) {
	if r == nil {
		return
	}
	_, _ = fmt.Fprint(r.out, renderSharedBlockPromptLine(content, termWidth))
}

func (r *Renderer) writeSharedBlockContinuationLine(content string, termWidth int) {
	if r == nil {
		return
	}
	_, _ = fmt.Fprint(r.out, renderSharedBlockContinuationLine(content, termWidth))
}

// maxCardContentWidth is the text width a card has on a screen termWidth
// columns wide.
func maxCardContentWidth(termWidth int) int {
	width := termWidth - cardHorizontalChromeWidth
	if width < 1 {
		return 1
	}
	return width
}

func wrapCardContent(content string, maxWidth int) string {
	if maxWidth < 1 {
		return content
	}
	lines := strings.Split(content, "\n")
	wrapped := make([]string, 0, len(lines))
	for _, line := range lines {
		wrapped = append(wrapped, wrapCardLine(line, maxWidth)...)
	}
	return strings.Join(wrapped, "\n")
}

// displayLineWidth is the visible column width of s: ANSI SGR escapes stripped,
// wide runes (em-dash, middot, CJK) counted via runewidth — i.e. the width the
// terminal actually occupies. lipgloss.Width undercounts these (em-dash and
// middot as 1), which the rest of the renderer never does; using runewidth here
// keeps wrap math consistent with the terminal and with cursor/footer math.
func displayLineWidth(s string) int {
	return runewidth.StringWidth(sgrPattern.ReplaceAllString(s, ""))
}

func wrapCardLine(line string, maxWidth int) []string {
	if maxWidth < 1 || line == "" {
		return []string{line}
	}
	// Break the line using wrapCardLineIndex, which walks runes exactly once
	// per call, instead of calling displayLineWidth on the whole remaining
	// suffix inside the loop. displayLineWidth runs an ANSI-stripping regex
	// plus runewidth over the ENTIRE string, so the previous loop was O(n^2):
	// for a multi-KB line (e.g. a replayed block whose fold header carried a
	// huge summary) it re-scanned the shrinking suffix on every iteration,
	// pinning the renderer lock for seconds and freezing the TUI.
	//
	// wrapCardLineIndex returns len(line) when the whole line fits within
	// maxWidth, so it doubles as the fit check; the total work across all
	// iterations is O(n).
	remaining := line
	var wrapped []string
	for {
		cut := wrapCardLineIndex(remaining, maxWidth)
		if cut >= len(remaining) {
			// Whole remaining fits: emit and done.
			wrapped = append(wrapped, remaining)
			return wrapped
		}
		if cut <= 0 {
			// No break point (e.g. a single rune wider than maxWidth at the
			// start). Emit the rest verbatim to avoid an infinite loop.
			wrapped = append(wrapped, remaining)
			return wrapped
		}
		segment := strings.TrimRightFunc(remaining[:cut], unicode.IsSpace)
		if segment == "" {
			segment = remaining[:cut]
		}
		wrapped = append(wrapped, segment)
		remaining = strings.TrimLeftFunc(remaining[cut:], unicode.IsSpace)
		if remaining == "" {
			return wrapped
		}
	}
}

// wrapCardLineIndex returns the byte offset at which to break line so the
// visible width of line[:offset] does not exceed maxWidth. It is ANSI-aware:
// SGR escape sequences contribute zero width and are never split, and visible
// width is measured with runewidth so wide runes are counted the way the
// terminal renders them.
//
// A line is broken between words: at whitespace, after a hyphen inside a word,
// or beside a wide (CJK) character, which is a word boundary of its own. A
// word that fits on a line is never split — it moves to the next line whole.
// Only a word wider than the whole line (a long path, a URL, an id) is broken
// inside itself, and since it has to be broken anyway it starts where it
// stands and fills the columns it is given.
func wrapCardLineIndex(line string, maxWidth int) int {
	if maxWidth < 1 {
		return len(line)
	}
	width := 0
	lastFit := 0
	// breakAt is the last offset a line may end at between two words, and
	// breakWidth the width of the text before it. seenText keeps a line's
	// indentation from counting as a word boundary: breaking there would leave
	// a row of nothing but spaces.
	breakAt, breakWidth := 0, 0
	seenText := false
	var prev2, prev rune
	i := 0
	for i < len(line) {
		if line[i] == 0x1b {
			// An SGR sequence (ESC [ ... m) has no visible width and is never
			// a break point; it is absorbed into the following segment.
			i = sgrSequenceEnd(line, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if seenText && wordBoundary(prev2, prev, r) {
			breakAt, breakWidth = lastFit, width
		}
		rw := runewidth.RuneWidth(r)
		if width+rw > maxWidth {
			switch {
			case lastFit == 0:
				return i + size
			case unicode.IsSpace(r):
				return lastFit
			case breakAt > 0 && !wordOverflows(line, i, width-breakWidth, prev2, prev, maxWidth):
				return breakAt
			default:
				return lastFit
			}
		}
		width += rw
		i += size
		lastFit = i
		if !unicode.IsSpace(r) {
			seenText = true
		}
		prev2, prev = prev, r
	}
	return len(line)
}

// wordOverflows reports whether the word that the rune at i continues is wider
// than maxWidth, given the used columns it already spans before i. It stops at
// the word's end, or as soon as the word has proved too wide, so the look ahead
// costs at most a line's width.
func wordOverflows(line string, i, used int, prev2, prev rune, maxWidth int) bool {
	first := true
	for i < len(line) {
		if line[i] == 0x1b {
			i = sgrSequenceEnd(line, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if !first && wordBoundary(prev2, prev, r) {
			return false
		}
		first = false
		used += runewidth.RuneWidth(r)
		if used > maxWidth {
			return true
		}
		i += size
		prev2, prev = prev, r
	}
	return false
}

// wordBoundary reports whether a line may break between prev and r, where
// prev2 is the rune before prev.
//
// Whitespace separates words. A hyphen between two letters or digits ends a
// word part ("read-" / "only"), so a line may break after it. A wide character
// is a word of its own — Chinese and Japanese are written without spaces — so
// a line may break on either side of one, except before punctuation that
// closes a phrase or after punctuation that opens one, which must stay with
// the character they belong to.
func wordBoundary(prev2, prev, r rune) bool {
	switch {
	case unicode.IsSpace(r) || unicode.IsSpace(prev):
		return true
	case prev == '-':
		return isLetterOrDigit(prev2) && isLetterOrDigit(r)
	case prev < utf8.RuneSelf && r < utf8.RuneSelf:
		return false
	case runewidth.RuneWidth(prev) == 2 || runewidth.RuneWidth(r) == 2:
		return !strings.ContainsRune(closingPunctuation, r) && !strings.ContainsRune(openingPunctuation, prev)
	}
	return false
}

// closingPunctuation may not begin a line, and openingPunctuation may not end
// one.
const (
	closingPunctuation = ",.;:!?)]}%，。、；：！？）」』》〉】〕”’…"
	openingPunctuation = "([{（「『《〈【〔“‘"
)

func isLetterOrDigit(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// sgrSequenceEnd returns the offset just past the SGR sequence (ESC [ ... m)
// that starts at i.
func sgrSequenceEnd(line string, i int) int {
	j := i + 1
	for j < len(line) && line[j] != 'm' {
		j++
	}
	if j < len(line) {
		j++ // include the terminating 'm'
	}
	return j
}

// visualLineSpan describes one soft-wrapped visual line produced by
// wrapCardContent: the byte-offset range of its VISIBLE content within the
// source string (excluding the break spaces consumed between lines) and the
// content itself. startByte/endByte let a cursor offset be mapped to the
// correct visual line even when it lands in the consumed break spaces.
type visualLineSpan struct {
	startByte int
	endByte   int
	content   string
}

// wrapCardLineSpans wraps a single hard line [lineStartByte, lineEndByte) of
// content the same way wrapCardLine does, but also records the byte-offset span
// of each visual line's visible content. It mirrors wrapCardLine +
// wrapCardLineIndex exactly so the spans stay byte-for-byte consistent with the
// displayed text.
func wrapCardLineSpans(content string, lineStartByte, lineEndByte, maxWidth int) []visualLineSpan {
	line := content[lineStartByte:lineEndByte]
	if maxWidth < 1 || line == "" {
		return []visualLineSpan{{startByte: lineStartByte, endByte: lineEndByte, content: line}}
	}
	var spans []visualLineSpan
	absStart := lineStartByte
	remaining := line
	for {
		cut := wrapCardLineIndex(remaining, maxWidth)
		if cut >= len(remaining) {
			spans = append(spans, visualLineSpan{startByte: absStart, endByte: absStart + len(remaining), content: remaining})
			return spans
		}
		if cut <= 0 {
			spans = append(spans, visualLineSpan{startByte: absStart, endByte: absStart + len(remaining), content: remaining})
			return spans
		}
		segment := strings.TrimRightFunc(remaining[:cut], unicode.IsSpace)
		segEnd := absStart + len(segment)
		if segment == "" {
			segment = remaining[:cut]
			segEnd = absStart + cut
		}
		spans = append(spans, visualLineSpan{startByte: absStart, endByte: segEnd, content: segment})
		trimmed := strings.TrimLeftFunc(remaining[cut:], unicode.IsSpace)
		consumed := len(remaining[cut:]) - len(trimmed)
		absStart += cut + consumed
		remaining = trimmed
		if remaining == "" {
			return spans
		}
	}
}

// wrapCardContentSpans wraps content the same way wrapCardContent does, but
// returns visualLineSpan entries so a cursor offset can be mapped to the
// correct visual line. Hard newlines split the content into independent hard
// lines (matching wrapCardContent); the consumed "\n" belongs to the preceding
// line.
func wrapCardContentSpans(content string, maxWidth int) []visualLineSpan {
	var spans []visualLineSpan
	startByte := 0
	for startByte <= len(content) {
		idx := strings.IndexByte(content[startByte:], '\n')
		var lineEnd int
		if idx < 0 {
			lineEnd = len(content)
		} else {
			lineEnd = startByte + idx
		}
		spans = append(spans, wrapCardLineSpans(content, startByte, lineEnd, maxWidth)...)
		if idx < 0 {
			break
		}
		startByte = lineEnd + 1 // skip the '\n'
	}
	if len(spans) == 0 {
		spans = []visualLineSpan{{startByte: 0, endByte: 0, content: ""}}
	}
	return spans
}

// composerCursorVisualPos maps a rune cursor offset to its (row, contentCol)
// position within the word-wrapped visual lines described by spans. contentCol
// is the display column within the visual line's content, excluding the line
// prefix (added by the caller). It is consistent with the wrap performed by
// wrapCardContent: a cursor landing in the break spaces consumed between two
// visual lines is clamped to the end of the earlier line's visible content, so
// the caret never sits in the trailing blank of a word-wrapped line.
func composerCursorVisualPos(text string, cursorRunes int, spans []visualLineSpan) (row, contentCol int) {
	if len(spans) == 0 {
		return 0, 0
	}
	// Convert the rune cursor offset to a byte offset in text.
	cursorByte := 0
	for i := 0; i < cursorRunes && cursorByte < len(text); i++ {
		_, size := utf8.DecodeRuneInString(text[cursorByte:])
		cursorByte += size
	}
	// Find the visual line containing the cursor. Break spaces and hard
	// newlines consumed between line K and K+1 belong to line K, so the cursor
	// only advances to line K+1 once it reaches that line's first content byte.
	row = 0
	for row < len(spans)-1 && cursorByte >= spans[row+1].startByte {
		row++
	}
	// The visible content of this line spans [startByte, endByte). A cursor in
	// the consumed break spaces past endByte is clamped to endByte so the caret
	// sits at the end of the visible content rather than in the trailing blank.
	end := cursorByte
	if end > spans[row].endByte {
		end = spans[row].endByte
	}
	contentCol = displayLineWidth(text[spans[row].startByte:end])
	return row, contentCol
}

// renderFanout renders a FrameFanout as a non-collapsible block with header
// and full body always visible. Used for subagent_fanout and subagent_run display.
// fanoutClockNow is the clock a running task row's live elapsed time is read
// from at paint time. It exists as a variable so a test can pin "now" and
// assert the exact text a row shows.
var fanoutClockNow = time.Now

func (r *Renderer) renderFanout(f Frame) {
	summary := strings.TrimSpace(f.Summary)
	content := strings.TrimSpace(f.Content)
	// Record which content line each visual line came from, so a click inside the
	// block can be resolved to the task it landed on. Ownership is captured in
	// the same loop that writes the lines, which is the only way it stays
	// correct across wrapping and prefix changes. -1 marks a line that belongs
	// to no task (header, spacing).
	r.fanoutLineOwners = r.fanoutLineOwners[:0]
	owner := func(contentLine int, count int) {
		for i := 0; i < count; i++ {
			r.fanoutLineOwners = append(r.fanoutLineOwners, contentLine)
		}
	}
	if summary == "" && content == "" && f.FanoutCallError == "" {
		return
	}
	if summary != "" {
		if f.Final {
			if ds := formatDuration(f.Duration); ds != "" {
				summary += " " + ds
			}
		}
		if left := fanoutWaitCountdown(f, fanoutClockNow()); left != "" {
			summary += " " + left
		}
		headerLine := wrapToolDisplayLineWidth(fanoutHeaderLine(f, summary, r.spinnerPhase, r.diffTheme), "   ", r.layoutTermWidth())
		_, _ = fmt.Fprintln(r.out, headerLine)
		owner(-1, strings.Count(headerLine, "\n")+1)
	}
	// The call's own failure sits under the header, above every task row: it
	// belongs to no task, and a copy on each row would say it N times. Its
	// first row opens on "  └ " like every tool card's body; later lines
	// indent underneath it.
	callErr := strings.TrimSpace(f.FanoutCallError)
	if callErr != "" {
		for i, line := range strings.Split(callErr, "\n") {
			prefix := "    "
			if i == 0 {
				prefix = "  └ "
			}
			_, _ = fmt.Fprintln(r.out, prefix+strings.TrimRight(line, "\r"))
			owner(-1, 1)
		}
	}
	if content == "" {
		// A settled call about no tasks (an empty list) says so; a call still
		// running with nothing to show yet draws its header alone. A failed
		// call's error line already says everything — "(no output)" under it
		// would be noise.
		if f.Final && summary != "" && callErr == "" {
			_, _ = fmt.Fprintln(r.out, "  └ "+toolNoOutputText)
			owner(-1, 1)
		}
		_, _ = fmt.Fprintln(r.out)
		owner(-1, 1)
		return
	}
	// Body: tree hierarchy with └ symbols showing parent-child relationship.
	// Task lines (starting with ✓/✗/○) are first-level children prefixed
	// with "  └ "; stat and activity lines are continuations indented with
	// "    " to align under the task title text. The body is content text, so
	// it carries the assistant body's brightness — never dimmed.
	bodyWidth := r.layoutTermWidth() - contentRightMargin
	if bodyWidth < 20 {
		bodyWidth = 20
	}
	for contentLine, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			_, _ = fmt.Fprintln(r.out)
			owner(-1, 1)
			continue
		}
		if suffix := fanoutClockSuffix(f, contentLine); suffix != "" {
			line += suffix
		}
		lead, leadWidth, text := fanoutRowLead(line)
		wrapWidth := bodyWidth - leadWidth
		if wrapWidth < 20 {
			wrapWidth = 20
		}
		wrapped := wrapCardLine(text, wrapWidth)
		if isFanoutActivityLine(line) {
			// The third layer is one row by contract: it names the call, and a
			// shell command can be a whole heredoc — wrapped, it painted a
			// paragraph across the transcript where a reader wanted one line.
			// It is cut at the card's right edge with an ellipsis instead, the
			// same one row the web card draws for it. The full command stays
			// readable in the task's own view, on its tool card's header.
			wrapped = []string{runewidth.Truncate(text, wrapWidth, "…")}
		}
		continuation := strings.Repeat(" ", leadWidth)
		for i, wl := range wrapped {
			p := lead
			if i > 0 {
				p = continuation
			}
			_, _ = fmt.Fprintln(r.out, p+wl)
		}
		owner(contentLine, len(wrapped))
	}
	_, _ = fmt.Fprintln(r.out)
	owner(-1, 1)
}

// fanoutHeaderLine is a subagent card's header row: its marker and summary. A
// settled card wears the amber every finished tool card wears — except a card
// whose call failed (red) or was canceled (gray), which wear what
// toolHeaderColor gives a tool card in the same state. A card whose agents are
// still at work has its summary in a steady orchid nothing else in the
// transcript uses, and its dot breathes, so a background agent reads as alive
// at a glance rather than as one more finished call. Without colour the running
// card keeps its hollow marker: the breath is all colour, and the glyph is what
// is left to tell the two apart.
func fanoutHeaderLine(f Frame, summary string, phase int, theme DiffTheme) string {
	if f.Final || noColorActive() {
		marker := "○"
		if f.Final {
			marker = "●"
		}
		color := ordinaryToolHeaderColor
		switch f.FanoutCallStatus {
		case "failed":
			// "Failed to check 1 task" in the settled amber read as one more
			// finished call; 203 is the red toolHeaderColor gives a failed one.
			color = "203"
		case "canceled":
			// The gray of a canceled tool card (toolHeaderColor), owner 2026-11-25.
			color = "244"
		}
		style := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true)
		return style.Render(marker) + " " + style.Render(summary)
	}
	header, breath := fanoutRunningDarkHeader, fanoutRunningDarkBreath
	if theme == DiffThemeLight {
		header, breath = fanoutRunningLightHeader, fanoutRunningLightBreath
	}
	if phase < 0 {
		phase = 0
	}
	dot := lipgloss.NewStyle().Foreground(lipgloss.Color(breath[phase%len(breath)])).Bold(true).Render("●")
	return dot + " " + lipgloss.NewStyle().Foreground(lipgloss.Color(header)).Bold(true).Render(summary)
}

// The running subagent card's colours. The header is one static colour; only
// the dot moves, one breath entry per spinner tick — it rests dim, rises
// slowly, holds and falls slowly, so it breathes rather than blinks.
var (
	// On a dark background the dot rises from a dim mauve to a soft pink just
	// past the header's orchid.
	fanoutRunningDarkHeader = "170"
	fanoutRunningDarkBreath = []string{
		"96", "96", "96", "96", "133", "133", "133", "170", "170", "170", "213", "213",
		"213", "213", "170", "170", "170", "133", "133", "133", "96", "96", "96", "96",
	}
	// On a light background the header is a deeper magenta that holds its
	// contrast against white, and the dot darkens into it from a pale pink.
	fanoutRunningLightHeader = "127"
	fanoutRunningLightBreath = []string{
		"182", "182", "182", "182", "176", "176", "176", "170", "170", "170", "127", "127",
		"127", "127", "170", "170", "170", "176", "176", "176", "182", "182", "182", "182",
	}
)

// fanoutWaitCountdown is how long a running wait call's budget has left, as the
// card header shows it ("4m 51s left"). It is read at paint time from the
// deadline the card carries, rounded up so the last second still reads as one
// and the line never says "0s" while the call is still waiting. Empty for every
// card that carries no deadline.
func fanoutWaitCountdown(f Frame, now time.Time) string {
	if f.FanoutWaitDeadline.IsZero() {
		return ""
	}
	left := f.FanoutWaitDeadline.Sub(now)
	if left < 0 {
		left = 0
	}
	seconds := int(math.Ceil(left.Seconds()))
	return formatWorkingElapsed(time.Duration(seconds)*time.Second) + " left"
}

// fanoutClockSuffix is the elapsed time a task row's title carries: the final
// elapsed of an ended execution, or a running clock read at paint time. Rows
// that never started show nothing.
func fanoutClockSuffix(f Frame, contentLine int) string {
	if contentLine < 0 || contentLine >= len(f.FanoutLineClocks) {
		return ""
	}
	clock := f.FanoutLineClocks[contentLine]
	if clock.Start.IsZero() {
		return ""
	}
	if clock.End.IsZero() {
		return " " + formatWorkingElapsed(fanoutClockNow().Sub(clock.Start))
	}
	if ds := formatDuration(clock.End.Sub(clock.Start)); ds != "" {
		return " " + ds
	}
	return ""
}

// fanoutPrefixWidth is how many columns every fanout row is drawn past the
// block's left edge: both prefixes ("    " for a continuation, "  └ " for a
// task) are four columns wide as they are painted.
const fanoutPrefixWidth = 4

// fanoutRowLead splits a fanout content line into what precedes its text — the
// prefix the block draws the row with, plus the indent the content line carries
// to mark its own depth — and the text itself, reporting the columns that lead
// occupies.
//
// Both halves matter to wrapping: the text is what has to fit in the width the
// lead leaves, and a wrapped fragment repeats the lead's width so it sits under
// the row it continues. Indenting every continuation by a fixed four columns
// instead pulled the tail of an indented row — a stats line, a failure
// described in several sentences — back to the task's own depth.
func fanoutRowLead(line string) (lead string, width int, text string) {
	prefix := "    "
	if isFanoutTaskLine(line) {
		prefix = "  └ "
	}
	text = strings.TrimLeft(line, " ")
	indent := line[:len(line)-len(text)]
	return prefix + indent, fanoutPrefixWidth + len(indent), text
}

// isFanoutTaskLine reports whether a fanout content line is a subagent task
// entry (as opposed to a stat or activity continuation line).
// Task lines either start with a status icon (✓ done, ✗ failed) or are plain
// text without leading whitespace (running/pending tasks without an icon).
func isFanoutTaskLine(line string) bool {
	if strings.HasPrefix(line, "✓") || strings.HasPrefix(line, "✗") || strings.HasPrefix(line, "!") {
		return true
	}
	// Stat/activity lines start with spaces; everything else is a task title.
	return !strings.HasPrefix(line, " ")
}

// fanoutActivityPrefix opens a fanout card's third layer: the row under a task
// naming the call it is running now (or the pause that replaced it). The
// producer (renderFanoutContent) and the reader (isFanoutActivityLine) share
// this one marker, so the two halves cannot drift apart silently.
const fanoutActivityPrefix = "  └ "

// isFanoutActivityLine reports whether a fanout content line is that third
// layer rather than a task row or a reason/stat continuation.
func isFanoutActivityLine(line string) bool {
	if isFanoutTaskLine(line) {
		return false
	}
	return strings.HasPrefix(line, fanoutActivityPrefix)
}

func (r *Renderer) renderStatus(f Frame) {
	title := strings.TrimSpace(f.Title)
	content := strings.TrimSpace(f.Content)
	if title == "" && content == "" {
		return
	}
	line := title
	if content != "" {
		line = strings.TrimSpace(line + " " + content)
	}
	if strings.HasPrefix(title, "Worked for ") {
		ruleWidth := r.layoutTermWidth()
		// Viewport capture forces the width to the padded transcript width; the
		// rule is full-bleed, so add the padding back to reach the true edge.
		if r.fullBodyMode {
			ruleWidth += viewportRightPadding
		}
		line = workedStatusLine(line, ruleWidth)
		_, _ = fmt.Fprintln(r.out, lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Render(line))
		_, _ = fmt.Fprintln(r.out)
		return
	}
	rendered := wrapToolDisplayLineWidth(line, "  ", r.layoutTermWidth())
	if f.MaxDisplayLines > 0 {
		rendered = limitVisualLines(rendered, f.MaxDisplayLines)
	}
	_, _ = fmt.Fprintln(r.out, lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Render(rendered))
	_, _ = fmt.Fprintln(r.out)
}

// limitVisualLines retains at most maxLines already-wrapped terminal lines.
// If content is omitted, the last retained line is shortened and terminated by
// an ellipsis. It is used for non-expandable transient confirmations.
func limitVisualLines(text string, maxLines int) string {
	if maxLines <= 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	if len(lines) <= maxLines {
		return text
	}
	lines = lines[:maxLines]
	last := strings.TrimRight(sgrPattern.ReplaceAllString(lines[maxLines-1], ""), " ")
	width := displayLineWidth(last)
	if width <= 1 {
		lines[maxLines-1] = "…"
	} else {
		lines[maxLines-1] = runewidth.Truncate(last, width-1, "…")
	}
	return strings.Join(lines, "\n")
}

// agentRosterPrimaryHint and agentRosterSubagentHint are the right-aligned
// hints shown on the roster row that currently has keyboard focus. They
// differ by row kind: the primary row can still move focus (so it advertises
// both arrows), while a focused subagent row advertises view/stop instead.
const (
	agentRosterPrimaryHint  = "↑/↓ to select enter to view"
	agentRosterSubagentHint = "enter to view x to stop"
)

// agentRosterRowLabel is the readable name for a roster row: the subagent's
// type, or the primary agent's name. Falls back to the row id only when a row
// arrives without either, which would otherwise render as a nameless bullet.
func agentRosterRowLabel(row AgentRosterRow) string {
	if label := strings.TrimSpace(row.Label); label != "" {
		return label
	}
	if id := strings.TrimSpace(row.ID); id != "" {
		return id
	}
	return "subagent"
}

// agentRosterRowSuffix is the shortest piece of a row's id that tells two rows
// of the same kind apart. Subagent ids are "subagent-<uuid>"; the uuid's first
// group is unique enough for a list this short.
func agentRosterRowSuffix(row AgentRosterRow) string {
	return shortAgentID(row.ID)
}

// shortAgentID is the shortest piece of a roster key that still tells two
// agents apart: the first group of the uuid behind the "subagent-" prefix. The
// roster panel and the subagent view's footer both use it, so an agent is
// called the same thing wherever it is named.
func shortAgentID(id string) string { return tool.ShortAgentID(id) }

// agentRosterRowDetail is what the row's agent is working on, shown to the
// right of its name: the task this agent was dispatched to do, by the same
// name its card shows. The tool it is running right now already has its place
// on the card's third layer; a row that switched to it would lose the name of
// the job.
func agentRosterRowDetail(row AgentRosterRow) string {
	detail := strings.TrimSpace(row.Title)
	if detail == "" {
		return ""
	}
	return truncateForDisplay(detail, agentRosterDetailMaxWidth)
}

// agentRosterDetailMaxWidth keeps the detail from crowding out the name on a
// narrow terminal; the line itself is truncated to the terminal width after.
const agentRosterDetailMaxWidth = 56

// agentRosterIndexForView is the row for the transcript currently on screen:
// the subagent whose roster key the view is keyed on, or the primary row when
// the conversation itself is shown. -1 when the roster has no row for it, which
// a finished subagent's view is: its row is gone while its card still opens it.
func agentRosterIndexForView(snapshot AgentRosterSnapshot, activeView string) int {
	view := strings.TrimSpace(activeView)
	for i, row := range snapshot.Rows {
		if view == "" {
			if strings.EqualFold(strings.TrimSpace(row.Kind), "primary") {
				return i
			}
			continue
		}
		if strings.TrimSpace(row.ID) == view {
			return i
		}
	}
	return -1
}

// agentRosterMarkedIndex is the row carrying the >: the row the user is on —
// the one Enter would open — while they are moving through the roster, and none
// otherwise. The marker is the keyboard's place, exactly as in a picker: with
// the keyboard in the composer the composer shows its caret and the roster
// shows no >, never both.
//
// Every change of the view carries the roster's cursor onto it, so the first
// Down lands on the agent whose transcript is on screen. cursorIndex is where
// the renderer's cursor resolves in these rows.
func agentRosterMarkedIndex(snapshot AgentRosterSnapshot, focused bool, cursorIndex int) int {
	if len(snapshot.Rows) == 0 || !focused {
		return -1
	}
	if cursorIndex < 0 {
		return 0
	}
	if cursorIndex >= len(snapshot.Rows) {
		return len(snapshot.Rows) - 1
	}
	return cursorIndex
}

// agentRosterRowViewKey is the view a roster row keys on: the primary row owns
// the conversation view (""), a subagent row its roster key. The same
// translation the roster line input applies when Enter opens a row.
func agentRosterRowViewKey(row AgentRosterRow) string {
	if strings.EqualFold(strings.TrimSpace(row.Kind), "subagent") {
		return strings.TrimSpace(row.ID)
	}
	return ""
}

// rosterCursorIndex is where the roster cursor resolves in these rows. The
// cursor is an agent key, so another row leaving the roster cannot move it
// onto a different agent; when its own row is gone the cursor follows the view
// on screen, and when that has no row either it lands on the first row.
// Caller holds r.mu.
func (r *Renderer) rosterCursorIndex(snapshot AgentRosterSnapshot) int {
	for i, row := range snapshot.Rows {
		if agentRosterRowViewKey(row) == r.rosterCursor {
			return i
		}
	}
	if idx := agentRosterIndexForView(snapshot, r.activeView); idx >= 0 {
		return idx
	}
	return 0
}

// MoveRosterCursor moves the roster's keyboard cursor over the snapshot's rows
// by delta, following the roster's navigation rules: a forward move wraps from
// the last row back to the first, a backward move stops at the first row —
// the caller unfocuses the roster there rather than wrapping. The cursor
// lands on the target row's agent, so the move is by agent key, not by row
// position.
func (r *Renderer) MoveRosterCursor(snapshot AgentRosterSnapshot, delta int) {
	if r == nil || len(snapshot.Rows) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	idx := r.rosterCursorIndex(snapshot) + delta
	if idx >= len(snapshot.Rows) {
		idx = 0
	}
	if idx < 0 {
		idx = 0
	}
	r.rosterCursor = agentRosterRowViewKey(snapshot.Rows[idx])
}

// RosterCursorRow is the roster row the keyboard cursor points at.
func (r *Renderer) RosterCursorRow(snapshot AgentRosterSnapshot) (AgentRosterRow, bool) {
	if r == nil || len(snapshot.Rows) == 0 {
		return AgentRosterRow{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return snapshot.Rows[r.rosterCursorIndex(snapshot)], true
}

// formatAgentRosterLines paints the roster. marked is the row the cursor points
// at, as agentRosterMarkedIndex resolves it; -1 (or any index outside the rows)
// marks none, which is what the reader sees while the keyboard is in the
// composer.
func formatAgentRosterLines(snapshot AgentRosterSnapshot, focused bool, marked int, termWidth int) []string {
	if len(snapshot.Rows) == 0 {
		return nil
	}
	// A row is named by what it is — "plan-reviewer", "explore", the primary
	// agent's name — because the ids these rows key on are uuids that tell the
	// reader nothing. Two rows of the same kind (a fanout dispatches several
	// explores) get a short id suffix so they stay distinguishable.
	duplicated := map[string]int{}
	for _, row := range snapshot.Rows {
		duplicated[agentRosterRowLabel(row)]++
	}
	lines := make([]string, 0, len(snapshot.Rows)+1)
	for i, row := range snapshot.Rows {
		isMarked := i == marked
		// The same cursor the pickers use, on the row the keyboard is on.
		// Unmarked rows keep its column so the names stay aligned.
		glyph := " "
		if isMarked {
			glyph = selectorCursorGlyph
		}
		name := agentRosterRowLabel(row)
		if duplicated[name] > 1 {
			if suffix := agentRosterRowSuffix(row); suffix != "" {
				name += " " + suffix
			}
		}
		line := fmt.Sprintf("%s %s", glyph, name)
		if detail := agentRosterRowDetail(row); detail != "" {
			line += "  " + detail
		}
		// The row says when its execution is waiting for the reader rather than
		// working, so a paused subagent is not mistaken for a busy one: it is
		// the row that needs a message, and nothing else on screen says so.
		if strings.EqualFold(strings.TrimSpace(row.Status), "paused") {
			line += " paused"
		}
		if focused && isMarked {
			isPrimary := strings.EqualFold(strings.TrimSpace(row.Kind), "primary")
			hint := agentRosterSubagentHint
			if isPrimary {
				hint = agentRosterPrimaryHint
			}
			lines = append(lines, layoutComposerFooter(line, hint, termWidth))
			continue
		}
		lines = append(lines, runewidth.Truncate(line, termWidth, "…"))
	}
	return lines
}

// agentRosterHasLiveSubagent reports whether any subagent on the roster is
// still a live conversation the reader can act on: running, or paused and
// waiting for the message that resumes it. A paused one counts — it is exactly
// the row that needs the reader — so the roster must not disappear from under
// it; only an execution that ended leaves the roster with nothing to show.
func agentRosterHasLiveSubagent(snapshot AgentRosterSnapshot) bool {
	for _, row := range snapshot.Rows {
		if !strings.EqualFold(strings.TrimSpace(row.Kind), "subagent") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(row.Status)) {
		case "running", "paused":
			return true
		}
	}
	return false
}

// agentRosterOperable reports whether the agent roster is both on screen and
// usable: there is a live subagent to show, and the composer on screen takes
// input. A subagent's view whose execution has ended has a read-only composer —
// its reader drops every byte but Esc (see composerReadOnly) — so a roster
// painted there advertised "Enter to view x to stop" over rows that could
// never answer (owner report, 2026-10-30).
func agentRosterOperable(snapshot AgentRosterSnapshot, composerTakesInput bool) bool {
	return composerTakesInput && agentRosterHasLiveSubagent(snapshot)
}

func thinkingDisplayLinesWithWidth(f Frame, termWidth int) []string {
	content := strings.TrimSpace(f.Content)
	if content == "" {
		return nil
	}
	if termWidth <= 0 {
		termWidth = 80
	}
	lines := []string{}
	bodyWidth := maxInt(1, termWidth-contentRightMargin-2)
	body := wrapCardContent(strings.TrimRight(content, "\r\n"), bodyWidth)
	for idx, line := range strings.Split(body, "\n") {
		prefix := "  "
		if idx == 0 {
			prefix = "▸ "
		}
		lines = append(lines, thinkingColor+prefix+strings.TrimRight(line, "\r")+sharedBlockReset)
	}
	return append(lines, thinkingColor+sharedBlockReset)
}

// A compaction card's title names its state; the renderer and the folded
// header read the state from it.
const (
	compactTitleRunning   = "Compacting context"
	compactTitleDone      = "Context compacted"
	compactTitleFailed    = "Compaction failed"
	compactTitleCancelled = "Compaction cancelled"
)

// compactHeaderLine is a compaction card's first line: a marker that spins
// while the compaction runs, its state in bold, and the detail — the phase and
// the history size while running, the before → after banner once done.
func compactHeaderLine(f Frame, spinnerPhase int) string {
	title := compactCardTitle(f)
	marker, color := compactMarker(f, spinnerPhase)
	markerStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true)
	line := markerStyle.Render(marker) + " " + lipgloss.NewStyle().Foreground(lipgloss.Color(compactTitleColor(f))).Bold(true).Render(title)
	if detail := strings.TrimSpace(f.Summary); detail != "" {
		line += lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(" " + detail)
	}
	return line
}

// compactMarker is a compaction card's marker and its colour: a spinner while
// it runs, then the state's glyph.
func compactMarker(f Frame, spinnerPhase int) (string, string) {
	switch title := compactCardTitle(f); {
	case !f.Final:
		return spinnerGlyphs[spinnerPhase%len(spinnerGlyphs)], "75"
	case title == compactTitleFailed:
		return "✗", "203"
	case title == compactTitleCancelled:
		return "○", "250"
	}
	return "●", "70"
}

// compactTitleColor is the colour a compaction card's title is drawn in: its
// marker's, except a finished compaction's title, which stays blue beside the
// green dot.
func compactTitleColor(f Frame) string {
	if f.Final && compactCardTitle(f) == compactTitleDone {
		return "75"
	}
	_, color := compactMarker(f, 0)
	return color
}

func compactCardTitle(f Frame) string {
	if title := strings.TrimSpace(f.Title); title != "" {
		return title
	}
	return compactTitleRunning
}

func (r *Renderer) renderMemoryCompact(f Frame) {
	header := compactHeaderLine(f, r.spinnerPhase)
	if !f.Final {
		// The bar has a line of its own under the header, so it can be wide
		// enough to read at a glance and never competes with the text for room.
		_, _ = fmt.Fprintln(r.out, wrapToolDisplayLineWidth(header, "   ", r.layoutTermWidth()))
		_, _ = fmt.Fprintln(r.out, "  "+renderCompactProgressBar(f.Progress, r.spinnerPhase, compactProgressBarWidth(r.layoutTermWidth())))
		return
	}
	_, _ = fmt.Fprintln(r.out, wrapCardHeader(header, compactTitleColor(f), r.layoutTermWidth()))
	content := strings.TrimSpace(f.Content)
	if content == "" {
		_, _ = fmt.Fprintln(r.out)
		return
	}
	contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
	if contentWidth < 20 {
		contentWidth = 20
	}
	body := ""
	if strings.TrimSpace(f.Title) == compactTitleDone {
		// The body is the checkpoint summary, which the summarizer writes as
		// Markdown (headings, bullet lists, code spans). Render it the way
		// assistant prose is rendered rather than as plain wrapped text, so a
		// checkpoint reads like a document instead of a wall of literal "#".
		body = renderAssistantMarkdownWithWidth(content, contentWidth, r.diffTheme)
	}
	if body == "" {
		body = lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(wrapCardContent(content, contentWidth))
	}
	_, _ = fmt.Fprintln(r.out, prefixLines(body, "  └ ", "    "))
	_, _ = fmt.Fprintln(r.out)
}

// A migration card's title names its state, exactly as the compact card's
// titles do for compaction.
const (
	migrationTitlePreviewing = "Previewing migration"
	migrationTitleMigrating  = "Migrating"
	migrationTitleDone       = "Migration complete"
	migrationTitleFailed     = "Migration failed"
	migrationTitleCancelled  = "Migration cancelled"
)

// renderMigration draws the migration progress card: the compact card's exact
// two-line layout while the import runs (a spinning header line, then the
// same bar renderCompactProgressBar draws for compaction), and the finished
// report as its content body once the run reports back. The bar and its
// percentage are byte-identical to the compact card's by construction — the
// same function draws both.
func (r *Renderer) renderMigration(f Frame) {
	header := migrationHeaderLine(f, r.spinnerPhase)
	if !f.Final {
		_, _ = fmt.Fprintln(r.out, wrapToolDisplayLineWidth(header, "   ", r.layoutTermWidth()))
		_, _ = fmt.Fprintln(r.out, "  "+renderCompactProgressBar(f.Progress, r.spinnerPhase, compactProgressBarWidth(r.layoutTermWidth())))
		return
	}
	_, ruleColor := migrationMarker(f, r.spinnerPhase)
	_, _ = fmt.Fprintln(r.out, wrapCardHeader(header, ruleColor, r.layoutTermWidth()))
	content := strings.TrimSpace(f.Content)
	if content == "" {
		_, _ = fmt.Fprintln(r.out)
		return
	}
	contentWidth := maxCardContentWidth(r.layoutTermWidth()) - 2
	if contentWidth < 20 {
		contentWidth = 20
	}
	body := lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(wrapCardContent(content, contentWidth))
	_, _ = fmt.Fprintln(r.out, prefixLines(body, "  └ ", "    "))
	_, _ = fmt.Fprintln(r.out)
}

// migrationHeaderLine is a migration card's first line: a marker that spins
// while the import runs, the state in bold, and the stage, count and detail
// summary after it — the compact header's structure with the migration's own
// state names.
func migrationHeaderLine(f Frame, spinnerPhase int) string {
	title := strings.TrimSpace(f.Title)
	if title == "" {
		title = migrationTitleMigrating
	}
	marker, color := migrationMarker(f, spinnerPhase)
	line := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true).Render(marker) +
		" " + lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true).Render(title)
	if detail := strings.TrimSpace(f.Summary); detail != "" {
		line += lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(" " + detail)
	}
	return line
}

// migrationMarker is a migration card's marker and the colour its marker and
// title share: a spinner while the import runs, then the state's glyph.
func migrationMarker(f Frame, spinnerPhase int) (string, string) {
	switch title := strings.TrimSpace(f.Title); {
	case !f.Final:
		return spinnerGlyphs[spinnerPhase%len(spinnerGlyphs)], "75"
	case title == migrationTitleFailed:
		return "✗", "203"
	case title == migrationTitleCancelled:
		return "○", "250"
	}
	return "✓", "78"
}

// renderGoal draws one of a /goal's lines: a marker and title in the goal's
// colour, what it amounts to after it, and below, in full, what the line is
// about — the objective, the check's reason for another round, or why the
// goal ended.
// renderDeliverables draws a turn's "deliverables" group: one line per
// presented file, led by the glyph of its class. The group has no header —
// the rows are the whole statement — so every row is indented two cells to
// sit with the other card bodies, and a row a long label wraps continues one
// cell further in.
//
// A row is the file's label and nothing else (owner rulings): the glyph says
// what kind of file it is and the suffix says it again, so the class is not
// spelled out; the size is not repeated either, and no separator is drawn
// between facts a row does not need to state. The label is the path the file
// is located by — the workspace-relative path the row carries, or the
// absolute path an in-project row arrived with, drawn relative to the
// project root so the row locates its file (a coding conversation's row
// outside the project stays absolute; owner 2026-12-15; an office or batch
// row outside it is not a deliverable and never gets here; owner 2026-11-19).
// Only a legacy row with neither falls back to its name. The model's semantic
// title never labels a row.
//
// A row whose path the turn changed ends in its net counts, styled the way
// the diff body marks additions and removals; a file the turn did not count
// says nothing rather than a guessed pair of zeros.
//
// The glyph leads the row outside the wrap: a path is one long word, and
// wrapping it together with the glyph left the glyph on a row of its own
// whenever the path did not fit beside it. The first row's two-cell indent and
// the continuations' hang under the path's left edge are drawn here; the fold
// reads the same indent back (startsDeliverableRow) to count rows by
// deliverable.
func (r *Renderer) renderDeliverables(f Frame) {
	for _, d := range f.Deliverables {
		label := strings.TrimSpace(d.RelPath)
		if label == "" {
			label = strings.TrimSpace(d.Name)
		}
		if label == "" {
			continue
		}
		if r.cwd != "" && filepath.IsAbs(filepath.FromSlash(label)) {
			// An in-project absolute path is drawn the way the web draws it:
			// relative to the project root. The guard on r.cwd matters —
			// DisplayPath falls back to the process cwd when cwd is empty,
			// which would strip a prefix the project filter judged by
			// nothing. A root spelled through a symlink can keep its
			// absolute form here when the prefix does not strip lexically:
			// cosmetic only, the row is kept either way.
			label = tool.DisplayPath(filepath.FromSlash(label), r.cwd)
		}
		// The row's label is a slash-spelled path on every platform: it is the
		// same string the web draws and the key deliverableDiffCounts matches
		// diffs by (a Windows join would otherwise part "out/x" from
		// "out\x").
		label = filepath.ToSlash(label)
		lead := tool.ArtifactKindGlyph(d.Kind) + " "
		counts := ""
		if added, deleted, ok := r.deliverableDiffCounts(label, f.TurnDiffs); ok {
			p := diffPaletteFor(r.diffTheme)
			counts = p.count(p.addMarker, fmt.Sprintf("+%d", added)) +
				" " + p.count(p.delMarker, fmt.Sprintf("-%d", deleted))
		}
		leadW := displayLineWidth(lead)
		chunks := wrapDeliverableRow(label, counts, r.layoutTermWidth()-2, leadW)
		hang := strings.Repeat(" ", 2+leadW)
		for i, chunk := range chunks {
			prefix := hang
			if i == 0 {
				prefix = "  " + lead
			}
			_, _ = fmt.Fprintln(r.out, prefix+chunk)
		}
	}
}

// wrapDeliverableRow lays one deliverable's path and diff counts out at width
// — the row's cells after the group's two-cell indent — under a lead
// leadWidth cells wide. The path breaks after its slashes so a directory or
// file name never parts mid-word; a segment wider than the row fills the
// columns it is given and hangs the rest (wrapCardLineIndex). The counts ride
// the last rows as whole words, the way the row's end states them. The margins
// match wrapToolDisplayRows so a deliverable row keeps the content right
// margin.
func wrapDeliverableRow(label, counts string, width, leadWidth int) []string {
	firstWidth := maxInt(20, width-contentRightMargin)
	contWidth := maxInt(20, width-contentRightMargin-leadWidth)
	var out []string
	var cur strings.Builder
	curW, target := 0, firstWidth
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		out = append(out, cur.String())
		cur.Reset()
		curW = 0
		target = contWidth
	}
	add := func(item string, gap bool) {
		w := displayLineWidth(item)
		if gap && curW > 0 {
			if curW+1+w <= target {
				cur.WriteByte(' ')
				curW++
			} else {
				flush()
			}
		}
		if w <= target {
			if curW+w > target {
				flush()
			}
			cur.WriteString(item)
			curW += w
			return
		}
		for {
			room := target - curW
			if room <= 0 {
				flush()
				continue
			}
			cut := wrapCardLineIndex(item, room)
			if cut <= 0 || cut >= len(item) {
				cur.WriteString(item)
				curW += displayLineWidth(item)
				return
			}
			cur.WriteString(item[:cut])
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
			target = contWidth
			item = item[cut:]
		}
	}
	rest := label
	for rest != "" {
		seg := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			seg, rest = rest[:i+1], rest[i+1:]
		} else {
			rest = ""
		}
		add(seg, false)
	}
	for _, word := range strings.Fields(counts) {
		add(word, true)
	}
	flush()
	return out
}

// deliverableDiffCounts sums the turn's own counts for one delivered path:
// every entry the turn collected for it adds up, the way one turn's net
// change reads. Each diff path is drawn the way the row's path is — relative
// to the working directory when it falls under it — and both sides are then
// compared as cleaned, slashed canonical keys, so two spellings of one file
// cannot part them. A binary entry carries no line counts, and a pair of
// zeros is not a change: neither says anything on the row.
func (r *Renderer) deliverableDiffCounts(label string, diffs []event.TurnDiffFile) (int, int, bool) {
	if len(diffs) == 0 {
		return 0, 0, false
	}
	target := deliverableDiffPathKey(label, r.cwd)
	if target == "" {
		return 0, 0, false
	}
	added, deleted, matched := 0, 0, false
	for _, d := range diffs {
		if d.Binary {
			continue
		}
		if deliverableDiffPathKey(d.Path, r.cwd) != target {
			continue
		}
		matched = true
		added += d.Added
		deleted += d.Deleted
	}
	if !matched || (added == 0 && deleted == 0) {
		return 0, 0, false
	}
	return added, deleted, true
}

// deliverableDiffPathKey is the canonical key a deliverable's path and a
// diff's path are matched by: the diff's absolute path is first drawn
// relative to the working directory (a path under it becomes the relative
// path the row carries), then both are cleaned and slashed — a Windows
// backslash join or a trailing slash cannot part two spellings of one file.
// The deliverable's own path is already the slash form the row displays.
func deliverableDiffPathKey(path, cwd string) string {
	drawn := strings.TrimSpace(path)
	if drawn == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(tool.DisplayPath(drawn, cwd)))
}

// renderGoal draws one /goal line: the objective it opened with, each
// continuation round, and how it ended.
func (r *Renderer) renderGoal(f Frame) {
	marker, color := goalMarker(f.Title)
	header := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true).Render(marker + " " + strings.TrimSpace(f.Title))
	if summary := strings.TrimSpace(f.Summary); summary != "" {
		header += lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(" " + summary)
	}
	_, _ = fmt.Fprintln(r.out, wrapToolDisplayLineWidth(header, "  ", r.layoutTermWidth()))
	if content := strings.TrimSpace(f.Content); content != "" {
		body := lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Render(wrapCardContent(content, max(maxCardContentWidth(r.layoutTermWidth())-2, 20)))
		_, _ = fmt.Fprintln(r.out, prefixLines(body, "  └ ", "    "))
	}
	_, _ = fmt.Fprintln(r.out)
}

// goalMarker is the glyph and colour a goal line leads with: amber while the
// goal is in progress, green when it was met, amber again when it stopped
// short, red when something failed, and plain when the user stopped it.
func goalMarker(title string) (string, string) {
	switch strings.TrimSpace(title) {
	case goalTitleDone:
		return "✓", "78"
	case goalTitleStuck, goalTitleCapped:
		return "■", "214"
	case goalTitleInterrupted:
		return "○", "250"
	case goalTitleFailed:
		return "✗", "203"
	case goalTitleStarted:
		return "◎", "214"
	default:
		return "↻", "214"
	}
}

// compactProgressBarWidth sizes the bar to the terminal: wide enough to read
// as the card's main element, and never wider than a comfortable glance.
func compactProgressBarWidth(termWidth int) int {
	// Two columns of indent, a gap and the "100%" label.
	width := termWidth - contentRightMargin - 2 - 2 - 4
	return min(max(width, 12), 64)
}

// compactBarRamp is the fill's gradient, deep blue to bright cyan. Each cell
// takes its colour from where it sits on the whole bar, so the gradient is
// revealed as the bar fills rather than squeezed into the filled part.
var compactBarRamp = []string{"25", "26", "27", "33", "39", "45", "51"}

// compactBarShimmer is the highlight that sweeps across the filled part while
// the compaction runs, brightest at its centre.
var compactBarShimmer = []string{"117", "159", "195", "159", "117"}

// renderCompactProgressBar draws the running compaction's bar and its
// percentage: a gradient fill over a quiet track, a highlight sweeping through
// the fill so the bar reads as alive even while the percentage holds, and the
// percentage itself, bold, after it.
func renderCompactProgressBar(percent, phase, width int) string {
	percent = min(max(percent, 0), 100)
	filled := (percent*width + 50) / 100
	if percent > 0 && filled == 0 {
		filled = 1
	}
	// The sweep covers the fill and runs off both ends, two cells per tick.
	shimmerAt := -len(compactBarShimmer)
	if filled > 0 {
		shimmerAt = (phase*2)%(filled+2*len(compactBarShimmer)) - len(compactBarShimmer)
	}
	var b strings.Builder
	for i := 0; i < width; i++ {
		color := "238"
		if i < filled {
			color = compactBarRamp[i*len(compactBarRamp)/width]
			if k := i - shimmerAt; k >= 0 && k < len(compactBarShimmer) {
				color = compactBarShimmer[k]
			}
		}
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render("━"))
	}
	label := lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Bold(true).Render(fmt.Sprintf("%3d%%", percent))
	return b.String() + "  " + label
}

// skillInstallFailedSummary is the verdict a failed install's card carries.
// The card is the same block the running install owned, so the failure has to
// travel on the frame that replaces it rather than as a separate error line.
const skillInstallFailedSummary = "install failed"

// renderSkillInstall draws the card a background skill install owns. While
// the package is being fetched the card is one live line — what is being
// installed, what the install is doing now, and how long it has taken — and it
// becomes that install's result in place when it finishes, so the transcript
// keeps one durable block per install instead of a status line that vanishes
// with nothing to show for it.
//
// The running marker is the same Braille spinner a running tool carries: an
// install reports a phase but never a trustworthy fraction (the clone that
// dominates the wall clock reports nothing while it runs), so liveness is a
// spinner and progress is the phase plus the elapsed time, not a bar pretending
// to know how far along the fetch is.
// skillInstallMarker is a skill install card's marker and the colour its
// header is drawn in: a spinner while it installs, then a dot, or a cross when
// it failed.
func skillInstallMarker(f Frame, spinnerPhase int) (string, string) {
	switch {
	case !f.Final:
		return spinnerGlyphs[spinnerPhase%len(spinnerGlyphs)], "117"
	case strings.EqualFold(strings.TrimSpace(f.Summary), skillInstallFailedSummary):
		return "✗", "203"
	}
	return "●", "75"
}

func (r *Renderer) renderSkillInstall(f Frame) {
	source := strings.TrimSpace(f.Title)
	summary := strings.TrimSpace(f.Summary)
	content := strings.TrimSpace(f.Content)
	markerGlyph, color := skillInstallMarker(f, r.spinnerPhase)
	headerStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true)
	detailStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("252"))

	head := summary
	if head == "" {
		head = "installing"
	}
	if source != "" {
		head += " " + source
	}
	line := headerStyle.Render(markerGlyph) + " " + headerStyle.Render(head)
	segments := []string{}
	if !f.Final && content != "" {
		segments = append(segments, content)
	}
	if elapsed := skillInstallElapsedText(f.Duration); elapsed != "" {
		segments = append(segments, elapsed)
	}
	if len(segments) > 0 {
		line += detailStyle.Render(" " + strings.Join(segments, " "))
	}

	if !f.Final {
		_, _ = fmt.Fprintln(r.out, wrapToolDisplayLineWidth(line, "   ", r.layoutTermWidth()))
		return
	}
	_, _ = fmt.Fprintln(r.out, wrapCardHeader(line, color, r.layoutTermWidth()))
	if content == "" {
		_, _ = fmt.Fprintln(r.out)
		return
	}
	body := wrapCardContent(content, maxCardContentWidth(r.layoutTermWidth())-2)
	_, _ = fmt.Fprintln(r.out, detailStyle.Render(prefixLines(body, "  └ ", "    ")))
	_, _ = fmt.Fprintln(r.out)
}

// skillInstallElapsedText formats a card's elapsed time. An install that
// finishes inside a second reports nothing rather than a meaningless "0s".
func skillInstallElapsedText(elapsed time.Duration) string {
	if elapsed < time.Second {
		return ""
	}
	return formatWorkingElapsed(elapsed)
}

func workedStatusLine(label string, width int) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	prefix := "─ " + label + " "
	if width <= lipgloss.Width(prefix) {
		// A label wider than the row is cut like any other row; returning it
		// verbatim spilled the tail onto the row below.
		return runewidth.Truncate(prefix, width, "…")
	}
	return prefix + strings.Repeat("─", width-lipgloss.Width(prefix))
}

// termSizeWithFallback returns the terminal dimensions by querying common fds.
// forcedTermWidth/forcedTermHeight override the real terminal size when non-zero
// (used by tests to override the real terminal size; the setter lives in the
// test files). Guarded by the same mutex as the cached size below:
// termSizeWithFallback runs on paint goroutines beside the compact animation,
// the blink ticker and the resize watch, so any of them can be reading while a
// test pins or clears the size.
var forcedTermWidth, forcedTermHeight int

// lastGoodTermSize caches the most recent successful term.GetSize result so a
// transient query failure falls back to the real size instead of the hardcoded
// 80x24 default.
//
// term.GetSize (an ioctl under the hood) can transiently fail — e.g. EINTR when
// a SIGWINCH or another signal interrupts the syscall, which is more likely
// during the rapid repaint bursts a mouse-wheel scroll produces. When it did,
// termSizeWithFallback collapsed to 80x24; a single such frame re-rendered
// full-bleed elements (the FrameUser card's top/bottom rules) at width 80 while
// the true terminal was wider, drawing a half-width rule with the row's
// background bar filling to the real edge. That wrong-width render was then
// cached per block (keyed on width), so the half-width card could persist until
// the next width change. Remembering the last good size makes the fallback
// return the true dimensions and eliminates the flash. Guarded by a mutex
// because several goroutines (paint, status/blink tickers, resize watch, modal
// overlays) call termSizeWithFallback.
var (
	lastGoodTermMu     sync.Mutex
	lastGoodTermWidth  int
	lastGoodTermHeight int
)

// termGetSize is indirected so tests can simulate a transient query failure.
var termGetSize = term.GetSize

func termSizeWithFallback() (width, height int, err error) {
	lastGoodTermMu.Lock()
	w, h := forcedTermWidth, forcedTermHeight
	lastGoodTermMu.Unlock()
	if w > 0 || h > 0 {
		if w <= 0 {
			w = 80
		}
		if h <= 0 {
			h = 24
		}
		return w, h, nil
	}
	for _, fd := range []int{int(os.Stdout.Fd()), int(os.Stderr.Fd()), int(os.Stdin.Fd())} {
		w, h, e := termGetSize(fd)
		if e == nil && w > 0 && h > 0 {
			lastGoodTermMu.Lock()
			lastGoodTermWidth, lastGoodTermHeight = w, h
			lastGoodTermMu.Unlock()
			return w, h, nil
		}
	}
	// The query failed on every fd (e.g. transient EINTR). Prefer the last
	// known-good size over the hardcoded default so a momentary failure does
	// not shrink the layout to 80x24 and render full-bleed elements at the
	// wrong width.
	lastGoodTermMu.Lock()
	cachedW, cachedH := lastGoodTermWidth, lastGoodTermHeight
	lastGoodTermMu.Unlock()
	if cachedW > 0 && cachedH > 0 {
		return cachedW, cachedH, nil
	}
	return 80, 24, fmt.Errorf("no tty found")
}

func min(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

// noteToolMarkdownBody extracts the Markdown payload for tools whose note body
// must remain rich text rather than being flattened by generic JSON formatting.
func noteToolMarkdownBody(title, content string, input map[string]any) string {
	payload := strings.TrimSpace(content)
	if payload != "" && !strings.HasPrefix(payload, "{") {
		return payload
	}
	if payload != "" {
		var obj map[string]any
		if err := json.Unmarshal([]byte(payload), &obj); err == nil {
			field := "content"
			if strings.EqualFold(title, "memories_add_ad_hoc_note") {
				field = "note"
			}
			if value, ok := obj[field].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	if strings.EqualFold(title, "memories_add_ad_hoc_note") {
		return strings.TrimSpace(inputString(tool.ToolMeta{Input: input}, "note"))
	}
	return ""
}

// RenderDiff converts a parsed DiffDoc into a themed ANSI string suitable for
// use as the Content of a Frame{Kind: FrameSystem}. Lines are
// rendered with a line-number gutter, full-width add/del bands, and syntax
// highlighting via the shared renderer in diffhighlight.go. Every changed
// line is shown; a long diff scrolls.
func RenderDiff(doc event.DiffDoc, theme DiffTheme) string {
	return renderDiffCore(doc.Files, theme, maxCardContentWidth(termWidthOrDefault())-2)
}

// renderDiffCore renders parsed diff files into a themed ANSI string, every
// changed line of every file. bandW is the visible width the band (and
// padding) should fill; callers adapt this to their container (tool cards vs
// approval overlay).
func renderDiffCore(files []event.FileStat, theme DiffTheme, bandW int) string {

	if bandW < 20 {
		bandW = 20
	}
	p := diffPaletteFor(theme)

	var sb strings.Builder
	for i, f := range files {
		if i > 0 {
			sb.WriteByte('\n')
		}
		renderFileHeader(&sb, f, p.noColor)
		if f.Binary {
			continue // header already shown; no line content for binary files
		}

		lexer, style := resolveDiffHighlight(f.Path, p)
		gutterW := diffGutterWidthFor(f.Hunks)
		for hi, hunk := range f.Hunks {
			if hi > 0 {
				sb.WriteString(p.meta("⋮"))
				sb.WriteByte('\n')
			}
			for _, line := range hunk.Lines {
				for _, row := range renderDiffLine(line, p, gutterW, bandW, lexer, style) {
					sb.WriteString(row)
					sb.WriteByte('\n')
				}
			}
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// renderFileHeader writes a colored "▾ path  +N −M" header line into sb.
func renderFileHeader(sb *strings.Builder, f event.FileStat, noColor bool) {
	chevron := "▾"

	path := f.Path
	if f.OldPath != "" && f.OldPath != f.Path {
		path = f.OldPath + " → " + f.Path
	}

	stats := ""
	if f.Added > 0 || f.Deleted > 0 {
		stats = "  +" + strconv.Itoa(f.Added) + " −" + strconv.Itoa(f.Deleted)
	}
	status := ""
	switch f.Status {
	case "binary":
		status = "  [binary]"
	case "mode-only":
		status = "  [mode change]"
	case "renamed":
		// path already shows old→new
	}

	header := chevron + " " + path + stats + status
	if !noColor {
		header = lipgloss.NewStyle().Bold(true).Render(header)
	}
	sb.WriteString(header)
	sb.WriteByte('\n')
}

// softWrap splits text into chunks of at most maxWidth terminal cells, at word
// boundaries (see wrapCardLineIndex).
func softWrap(text string, maxWidth int) []string {
	return wrapCardLine(text, maxWidth)
}

// diffPalette holds the truecolor row backgrounds and chroma style used
// for full-width add/del bands plus syntax highlighting. Context lines carry no
// band.
type diffPalette struct {
	noColor  bool
	addBG    [3]uint8
	delBG    [3]uint8
	addBG256 string // ANSI-256 code for add background (fallback when truecolor unavailable)
	delBG256 string // ANSI-256 code for del background (fallback when truecolor unavailable)
	// chromaStyle is the shared code theme (codeStyleNameFor), not a palette of
	// the diff's own: a diff row shows the same file the read_file card above it
	// showed, in the same colours.
	chromaStyle string
	gutterColor string // ANSI-256 code for the line-number gutter
	addMarker   string // ANSI-256 code for the "+" marker
	delMarker   string // ANSI-256 code for the "-" marker
	// fg normalises the chroma style's foreground colours to the brightness of
	// the assistant text around the diff.
	fg syntaxBrightness
	// trueColor is resolved once per palette so a diff emits one colour
	// encoding for every line rather than asking the environment per token.
	trueColor bool
}

// syntaxBrightness clamps chroma's foreground colours to the brightness a
// surface's background can carry. Chroma styles are tuned for an editor canvas
// and deliberately mute comments, punctuation and whitespace; in a transcript
// that mute can read as unreadable grey, and over a diff's add/del band it
// nearly disappears. A clamp is the wrong tool for that wherever it flattens
// colours that are already legible: pulling every token to one brightness
// erases the differences the theme uses to say what a token is, and it lets
// plain text out-shine the highlighted tokens rather than the other way round.
// So each surface gets the clamp its own background needs, and no more:
//
//   - a diff row sits on a coloured band, which raises the background out from
//     under the text, and every token is held at the palette's target there;
//   - code on the plain terminal background is held only at the legibility
//     limit, so the theme keeps its own emphasis between token classes.
type syntaxBrightness struct {
	// target is the relative luminance colours are pulled to, and lighten says
	// which way: towards white on a dark background, towards black on a light
	// one. A zero target disables normalisation.
	target  float64
	lighten bool
}

// syntaxLuminanceDark is the brightness floor for syntax colours on a dark
// background, chosen to sit at the level of a terminal's default foreground —
// the colour assistant messages are printed in — so highlighted code never
// reads dimmer than the prose next to it.
const syntaxLuminanceDark = 0.62

// syntaxLuminanceLight is the matching ceiling for a light background.
const syntaxLuminanceLight = 0.18

// plainLuminanceDark is the legibility floor for code on the plain terminal
// background: the darkest a token may read there. It is about 4.5:1 against a
// typical dark editor canvas (#1e1e1e), the usual floor for body text, and
// deliberately far below syntaxLuminanceDark — a floor only catches the colours
// that would be unreadable and stops there, leaving a comment dimmer than the
// keywords, strings and identifiers next to it instead of pinning all of them
// together.
const plainLuminanceDark = 0.24

// syntaxBrightnessFor returns the normalisation policy for a surface carrying a
// diff's add/del bands.
func syntaxBrightnessFor(theme DiffTheme) syntaxBrightness {
	if noColorActive() {
		return syntaxBrightness{}
	}
	if theme == DiffThemeLight {
		return syntaxBrightness{target: syntaxLuminanceLight}
	}
	return syntaxBrightness{target: syntaxLuminanceDark, lighten: true}
}

// plainSyntaxBrightnessFor returns the policy for code painted straight onto
// the terminal background (read_file output, fenced code blocks), which carries
// no band to fight. On a light canvas the same 4.5:1 limit reads as a ceiling
// rather than a floor — a near-white token disappears against a light
// background exactly as a near-black one does against a dark background — so
// the light side reuses syntaxLuminanceLight, which is that contrast against
// white.
func plainSyntaxBrightnessFor(theme DiffTheme) syntaxBrightness {
	if noColorActive() {
		return syntaxBrightness{}
	}
	if theme == DiffThemeLight {
		return syntaxBrightness{target: syntaxLuminanceLight}
	}
	return syntaxBrightness{target: plainLuminanceDark, lighten: true}
}

func diffPaletteFor(theme DiffTheme) diffPalette {
	if noColorActive() {
		return diffPalette{noColor: true}
	}
	trueColor := terminalTrueColor()
	switch theme {
	case DiffThemeLight:
		return diffPalette{
			addBG:       [3]uint8{0xcc, 0xf2, 0xd4},
			delBG:       [3]uint8{0xfb, 0xd5, 0xd2},
			addBG256:    "194", // 256-color light green fallback
			delBG256:    "217", // 256-color light salmon fallback
			chromaStyle: codeStyleLight,
			gutterColor: "238",
			addMarker:   "28",
			delMarker:   "124",
			fg:          syntaxBrightnessFor(DiffThemeLight),
			trueColor:   trueColor,
		}
	default: // dark + unknown
		return diffPalette{
			addBG:       [3]uint8{0x12, 0x4d, 0x1f},
			delBG:       [3]uint8{0x5a, 0x18, 0x18},
			addBG256:    "22", // 256-color dark green fallback
			delBG256:    "52", // 256-color maroon fallback
			chromaStyle: codeStyleDark,
			gutterColor: "252",
			addMarker:   "78",
			// #ffafaf rather than the darker #ff5f5f: the marker column is part
			// of the diff body and is held to the same brightness as the code.
			delMarker: "217",
			fg:        syntaxBrightnessFor(theme),
			trueColor: trueColor,
		}
	}
}

// bandBG returns the escape that paints an add/del row's full-width band.
// The 256-colour fallbacks are hand-picked rather than quantised from the
// 24-bit colour: the cube has no dark green or dark red near them, so
// quantisation lands on the grey ramp and the row loses the one thing the band
// is for — saying at a glance whether the line was added or removed.
func (p diffPalette) bandBG(rgb [3]uint8, fallback256 string) string {
	if p.trueColor {
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
	}
	return "\x1b[48;5;" + fallback256 + "m"
}

// meta renders secondary diff chrome — hunk separators, collapse hints — in the
// gutter colour. ANSI dim (SGR 2) is deliberately never used inside a diff: it
// halves the brightness of whatever the terminal's palette resolves to, which
// is exactly the washed-out look the normalisation above exists to prevent.
func (p diffPalette) meta(text string) string {
	if p.noColor || p.gutterColor == "" {
		return text
	}
	return "\x1b[38;5;" + p.gutterColor + "m" + text + "\x1b[0m"
}

// count renders one of a deliverable row's +N / -N counts in the same colour
// the diff body marks additions and removals with, so the pair reads as the
// diff's own accounting wherever the row lands.
func (p diffPalette) count(marker, text string) string {
	if p.noColor || marker == "" {
		return text
	}
	return "\x1b[38;5;" + marker + "m" + text + "\x1b[0m"
}

// sequence turns one chroma style colour into the SGR escape the terminal will
// honour: normalised to the target brightness, then encoded as 24-bit or as the
// nearest 256-colour entry that still holds that brightness.
func (b syntaxBrightness) sequence(trueColor bool, red, green, blue uint8) string {
	red, green, blue = b.normalize(red, green, blue)
	if trueColor {
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", red, green, blue)
	}
	return fmt.Sprintf("\x1b[38;5;%dm", nearest256(red, green, blue, b.target, b.lighten))
}

// normalize pulls one syntax colour to the target brightness, keeping its hue:
// a colour dimmer than the target on a dark background is blended towards
// white, and one brighter than the target on a light background is blended
// towards black. Colours already past the target are returned untouched, so a
// style's deliberate accents keep their exact value.
func (b syntaxBrightness) normalize(red, green, blue uint8) (uint8, uint8, uint8) {
	if b.target <= 0 {
		return red, green, blue
	}
	if b.lighten == (relativeLuminance(red, green, blue) >= b.target) {
		return red, green, blue
	}
	var toward uint8
	if b.lighten {
		toward = 0xff
	}
	// Blend fraction towards `toward`: luminance is monotonic in it, so a fixed
	// number of bisection steps lands within a rounding step of the target.
	lo, hi := 0.0, 1.0
	for i := 0; i < 16; i++ {
		mid := (lo + hi) / 2
		mr, mg, mb := blendToward(red, green, blue, toward, mid)
		if b.lighten == (relativeLuminance(mr, mg, mb) < b.target) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return blendToward(red, green, blue, toward, hi)
}

// blendToward mixes an RGB triple towards a grey level by fraction t (0 = the
// original colour, 1 = the target level).
func blendToward(r, g, b, target uint8, t float64) (uint8, uint8, uint8) {
	mix := func(c uint8) uint8 {
		return uint8(math.Round(float64(c) + (float64(target)-float64(c))*t))
	}
	return mix(r), mix(g), mix(b)
}

// relativeLuminance is the WCAG relative luminance of an sRGB triple (0 = black,
// 1 = white). It is used rather than HSL lightness because it tracks how bright
// a colour actually looks: #0000ff and #ffff00 share an HSL lightness but not a
// readable brightness.
func relativeLuminance(r, g, b uint8) float64 {
	return 0.2126*linearizeChannel(r) + 0.7152*linearizeChannel(g) + 0.0722*linearizeChannel(b)
}

func linearizeChannel(c uint8) float64 {
	v := float64(c) / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// terminalTrueColor reports whether the terminal accepts 24-bit SGR colour. It
// is answered from the environment (COLORTERM, or a "-direct" terminfo name)
// rather than by probing, and callers resolve it once per render rather than
// per token.
//
// This is not a cosmetic preference. A terminal without 24-bit support does not
// ignore "\x1b[38;2;r;g;bm": it reads the parameters one at a time, 38 asks for
// an extended colour it cannot provide, and the following 2 lands as SGR 2 —
// faint. Every syntax-coloured span then renders at about half brightness, which
// is precisely the washed-out diff this palette exists to prevent. Apple
// Terminal is the common case. When in doubt the answer is false: the
// 256-colour form is honoured everywhere, while the 24-bit form is actively
// harmful on the terminals that lack it.
func terminalTrueColor() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("COLORTERM"))) {
	case "truecolor", "24bit":
		return true
	}
	term := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	return strings.Contains(term, "direct") || strings.Contains(term, "truecolor")
}

// xterm256Entry is one addressable entry of the ANSI 256-colour palette.
type xterm256Entry struct {
	r, g, b uint8
	lum     float64
}

// xterm256CubeLevels are the six channel values of the 6×6×6 colour cube. They
// are not evenly spaced, which is why quantisation searches the palette instead
// of scaling a channel into it.
var xterm256CubeLevels = [6]uint8{0, 95, 135, 175, 215, 255}

// xterm256Palette lists entries 16-255: the 6×6×6 cube followed by the 24-step
// grey ramp. The first 16 slots are left out on purpose — their colours are
// whatever the user's terminal theme sets, so nothing can be matched against
// them.
var xterm256Palette = sync.OnceValue(func() []xterm256Entry {
	entries := make([]xterm256Entry, 0, 240)
	for r := 0; r < 6; r++ {
		for g := 0; g < 6; g++ {
			for b := 0; b < 6; b++ {
				cr, cg, cb := xterm256CubeLevels[r], xterm256CubeLevels[g], xterm256CubeLevels[b]
				entries = append(entries, xterm256Entry{cr, cg, cb, relativeLuminance(cr, cg, cb)})
			}
		}
	}
	for n := 0; n < 24; n++ {
		v := uint8(8 + 10*n)
		entries = append(entries, xterm256Entry{v, v, v, relativeLuminance(v, v, v)})
	}
	return entries
})

// nearest256 returns the palette index closest to an RGB colour, considering
// only entries whose luminance is on the required side of minLum (at or above
// it when lighten is true, at or below it otherwise). When no entry qualifies
// the closest overall is returned.
//
// The brightness constraint is the point: the palette's steps are coarse, so
// plain nearest-colour matching rounds a normalised colour back down a step and
// quietly undoes the brightness floor on every terminal that renders the
// 256-colour form.
func nearest256(r, g, b uint8, minLum float64, lighten bool) uint8 {
	best, bestDist := -1, 1<<30
	fallback, fallbackDist := 0, 1<<30
	for i, e := range xterm256Palette() {
		dr, dg, db := int(r)-int(e.r), int(g)-int(e.g), int(b)-int(e.b)
		dist := dr*dr + dg*dg + db*db
		if dist < fallbackDist {
			fallback, fallbackDist = i, dist
		}
		if minLum > 0 && lighten == (e.lum < minLum) {
			continue
		}
		if dist < bestDist {
			best, bestDist = i, dist
		}
	}
	if best < 0 {
		best = fallback
	}
	return uint8(16 + best)
}

// diffTabWidth is the tab stop used when expanding tabs for display.
const diffTabWidth = 4

// expandTabs replaces tabs with spaces to the next tab stop so that display
// width matches what the terminal renders.
func expandTabs(s string, width int) string {
	if !strings.ContainsRune(s, '\t') || width <= 0 {
		return s
	}
	var sb strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := width - (col % width)
			sb.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		sb.WriteRune(r)
		col++
	}
	return sb.String()
}

// diffSeg is a run of code text sharing one foreground color.
type diffSeg struct {
	r, g, b uint8
	hasFG   bool
	text    string
}

// resolveDiffHighlight picks the chroma lexer (by filename) and style for a
// file. Returns (nil, nil) when color is disabled, so callers render plain text.
func resolveDiffHighlight(path string, p diffPalette) (chroma.Lexer, *chroma.Style) {
	if p.noColor {
		return nil, nil
	}
	return chroma.Coalesce(lexerForFileName(filepath.Base(path))), styles.Get(p.chromaStyle)
}

// highlightSegs tokenizes a single line of code with chroma and returns
// foreground-colored segments. Tokenization is per-line, which loses cross-line
// state (block comments, multi-line strings) but is adequate for diff rows.
func highlightSegs(text string, lexer chroma.Lexer, st *chroma.Style, p diffPalette) []diffSeg {
	plain := []diffSeg{{text: text}}
	if lexer == nil || st == nil || strings.TrimSpace(text) == "" {
		return plain
	}
	it, err := lexer.Tokenise(nil, text)
	if err != nil {
		return plain
	}
	segs := make([]diffSeg, 0, 8)
	for _, tok := range it.Tokens() {
		val := strings.TrimRight(tok.Value, "\n")
		if val == "" {
			continue
		}
		seg := diffSeg{text: val}
		if entry := st.Get(tok.Type); entry.Colour.IsSet() {
			seg.hasFG = true
			seg.r, seg.g, seg.b = entry.Colour.Red(), entry.Colour.Green(), entry.Colour.Blue()
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return plain
	}
	return segs
}

// renderDiffLine renders one diff line (possibly soft-wrapped into
// several visual rows) with a right-aligned line-number gutter, a +/-/space
// marker, syntax-highlighted code, and for add/del lines a full-width
// background band padded to bandW.
//
// gutterW is the width reserved for the line number. bandW is the total visible
// width the band (and padding) should fill. lexer/st drive syntax highlighting
// (both nil = plain code).
func renderDiffLine(l event.DiffLine, p diffPalette, gutterW, bandW int, lexer chroma.Lexer, st *chroma.Style) []string {
	var num int
	var marker, markerColor, bg string
	band := false
	switch l.Kind {
	case event.LineAdd:
		num, marker, markerColor = l.NewNo, "+", p.addMarker
		bg = p.bandBG(p.addBG, p.addBG256)
		band = true
	case event.LineDel:
		num, marker, markerColor = l.OldNo, "-", p.delMarker
		bg = p.bandBG(p.delBG, p.delBG256)
		band = true
	default:
		marker = " "
		if l.NewNo != 0 {
			num = l.NewNo
		} else {
			num = l.OldNo
		}
	}

	// Expand tabs so band padding (computed from display width) lines up with
	// what the terminal actually renders — Go code is tab-indented.
	text := expandTabs(l.Text, diffTabWidth)

	// code column width after gutter + marker + space.
	codeW := bandW - gutterW - 3
	if codeW < 8 {
		codeW = 8
	}
	chunks := softWrap(text, codeW)
	if len(chunks) == 0 {
		chunks = []string{""}
	}

	rows := make([]string, 0, len(chunks))
	for ci, chunk := range chunks {
		numStr := ""
		if ci == 0 && num != 0 {
			numStr = strconv.Itoa(num)
		}
		gutter := fmt.Sprintf("%*s ", gutterW, numStr)

		if p.noColor {
			rows = append(rows, gutter+marker+" "+chunk)
			continue
		}

		var sb strings.Builder
		if band {
			sb.WriteString(bg)
		}
		sb.WriteString("\x1b[38;5;" + p.gutterColor + "m")
		sb.WriteString(gutter)
		if markerColor != "" {
			sb.WriteString("\x1b[38;5;" + markerColor + "m")
		} else {
			sb.WriteString("\x1b[39m")
		}
		sb.WriteString(marker + " ")
		for _, seg := range highlightSegs(chunk, lexer, st, p) {
			if seg.hasFG {
				sb.WriteString(p.fg.sequence(p.trueColor, seg.r, seg.g, seg.b))
			} else {
				sb.WriteString("\x1b[39m")
			}
			sb.WriteString(seg.text)
		}
		if band {
			visible := gutterW + 1 + 2 + lipgloss.Width(chunk)
			if pad := bandW - visible; pad > 0 {
				sb.WriteString("\x1b[39m" + strings.Repeat(" ", pad))
			}
		}
		sb.WriteString("\x1b[0m")
		rows = append(rows, sb.String())
	}
	return rows
}

// diffGutterWidthFor returns the gutter width needed to right-align the largest
// line number across the given hunks (min 3 to match common editors).
func diffGutterWidthFor(hunks []event.Hunk) int {
	maxNo := 0
	for _, h := range hunks {
		for _, l := range h.Lines {
			if l.NewNo > maxNo {
				maxNo = l.NewNo
			}
			if l.OldNo > maxNo {
				maxNo = l.OldNo
			}
		}
	}
	w := len(strconv.Itoa(maxNo))
	if w < 3 {
		w = 3
	}
	return w
}

// renderTurnDiffCard renders a turn-diff tool card from its facts with the
// tool-card prefixes ("  └ " / "    ") baked in so the caller can print it
// directly. Returns false when the facts carry no diff, so the caller can fall
// back to the generic renderer.
func renderTurnDiffCard(facts *tool.CardFacts, theme DiffTheme, termWidth int) (string, bool) {
	if facts == nil || facts.Result == nil || facts.Result.File == nil || facts.Result.File.Diff == nil {
		return "", false
	}
	diff := facts.Result.File.Diff
	if strings.TrimSpace(diff.UnifiedDiff) == "" {
		return "", false
	}
	rows, f, ok := diffHunkRowsFor(diff.Path, diff.UnifiedDiff, theme, termWidth)
	if !ok {
		return "", false
	}
	out := make([]string, 0, 16)
	out = append(out, "  └ "+turnDiffSummaryLine(f.Added, f.Deleted))
	for _, row := range rows {
		out = append(out, "    "+row)
	}
	out = append(out, lspDiagnosticsCardRows(facts.Result.Diagnostics, termWidth)...)
	return strings.Join(out, "\n"), true
}

// diffHunkRows renders one file's unified diff as the unprefixed card rows the
// turn-diff card and the shell diff blocks share: colour-highlighted hunk
// lines joined by a faint ⋮ separator.
func diffHunkRows(path, unifiedDiff string, theme DiffTheme, termWidth int) ([]string, bool) {
	rows, _, ok := diffHunkRowsFor(path, unifiedDiff, theme, termWidth)
	return rows, ok
}

// diffHunkRowsFor is diffHunkRows with the parsed file stats, which the
// turn-diff card's summary line is built from.
func diffHunkRowsFor(path, unifiedDiff string, theme DiffTheme, termWidth int) ([]string, event.FileStat, bool) {
	// event.Parse keys off a "diff --git" header; the difflib body only has
	// "--- path:before" / "+++ path:after". Prepend a synthetic header so the
	// existing hunk/line parsing applies.
	doc := event.Parse("diff --git a/" + path + " b/" + path + "\n" + unifiedDiff)
	if len(doc.Files) == 0 {
		return nil, event.FileStat{}, false
	}
	f := doc.Files[0]

	p := diffPaletteFor(theme)
	lexer, style := resolveDiffHighlight(path, p)
	gutterW := diffGutterWidthFor(f.Hunks)
	bandW := termWidth - 4 // 4 = tool-card prefix width
	if bandW < 20 {
		bandW = 20
	}

	rows := make([]string, 0, 16)
	for hi, hunk := range f.Hunks {
		if hi > 0 {
			rows = append(rows, p.meta("⋮"))
		}
		for _, line := range hunk.Lines {
			for _, row := range renderDiffLine(line, p, gutterW, bandW, lexer, style) {
				rows = append(rows, row)
			}
		}
	}
	return rows, f, true
}

// shellDiffCardOutputText is the stdout/stderr text of a shell card's facts:
// a diff-blocks card without stdout (apply_patch) starts at its first file
// header, not with empty text.
func shellDiffCardOutputText(card *tool.ShellCard) string {
	sections := make([]string, 0, 2)
	for _, stream := range []string{card.Stdout, card.Stderr} {
		if body := trimBlankFenceEdges(strings.Split(stream, "\n")); body != "" {
			sections = append(sections, body)
		}
	}
	if len(sections) == 0 {
		return ""
	}
	out := strings.Join(sections, "\n")
	out = stripToolOutputInlineNotes(out)
	return strings.TrimRight(out, "\n\t\r ")
}

// renderShellDiffCard renders a shell card from its facts when the shell
// changed files: its stdout/stderr text first, then one header plus hunk rows
// per file, then the notes — all under the tool-card prefix. Returns false for
// ordinary shell cards so the generic shell renderer stays in charge.
func renderShellDiffCard(facts *tool.CardFacts, theme DiffTheme, termWidth int) (string, bool) {
	if facts == nil || facts.Result == nil || facts.Result.Shell == nil {
		return "", false
	}
	card := facts.Result.Shell
	if len(card.Files) == 0 && len(card.Notes) == 0 {
		return "", false
	}
	text := shellDiffCardOutputText(card)
	var rows []string
	if text != "" {
		rows = append(rows, strings.Split(formatToolOutputBlock(text, termWidth), "\n")...)
	}
	for _, f := range card.Files {
		header := f.Verb + " " + f.Path + " " + lipgloss.NewStyle().Faint(true).Render(fmt.Sprintf("(+%d -%d)", f.Added, f.Deleted))
		rows = append(rows, "    "+header)
		if f.UnifiedDiff == "" {
			continue
		}
		// A moved file's header names both ends; the diff is about the new one.
		path := f.Path
		if i := strings.LastIndex(path, " → "); i >= 0 {
			path = path[i+len(" → "):]
		}
		if hunkRows, ok := diffHunkRows(path, f.UnifiedDiff, theme, termWidth); ok {
			for _, row := range hunkRows {
				rows = append(rows, "    "+row)
			}
		}
	}
	for _, note := range card.Notes {
		rows = append(rows, "    "+lipgloss.NewStyle().Faint(true).Render(note))
	}
	if len(rows) == 0 {
		return "", false
	}
	if text == "" {
		rows[0] = "  └ " + strings.TrimPrefix(rows[0], "    ")
	}
	return strings.Join(rows, "\n"), true
}

// lspDiagnosticsCardRows renders the diagnostics facts a tool card carries
// after its turn diff: one summary line, then the problem rows, then any
// pending-file line. Every row is wrapped at the content width here: the
// painter cuts a row at the terminal edge (fitPaintRow), so a long compiler
// message emitted as one row lost its tail.
func lspDiagnosticsCardRows(d *tool.CardFactsDiagnostics, termWidth int) []string {
	if d == nil || (d.New == 0 && len(d.PendingFiles) == 0) {
		return nil
	}
	summary := "Diagnostics pending"
	if d.New > 0 {
		summary = lspDiagnosticsSummaryLine(d.New, d.Files)
	}
	width := termWidth - contentRightMargin
	rows := lspDiagnosticsWrappedRows("  └ ", summary, width)
	lastPath := ""
	for _, item := range d.Items {
		if item.Path != "" && item.Path != lastPath {
			rows = append(rows, lspDiagnosticsWrappedRows("    ", item.Path, width)...)
			lastPath = item.Path
		}
		line := lspDiagnosticItemLine(item)
		// A problem line's own indent belongs to its lead, so the rows its
		// message spills onto stay under the problem, not the file.
		text := strings.TrimLeft(line, " ")
		indent := line[:len(line)-len(text)]
		rows = append(rows, lspDiagnosticsWrappedRows("    "+indent, text, width)...)
	}
	for _, path := range d.PendingFiles {
		line := fmt.Sprintf("diagnostics for %s are still being computed and will follow", path)
		rows = append(rows, lspDiagnosticsWrappedRows("    ", line, width)...)
	}
	return rows
}

// lspDiagnosticItemLine words one diagnostics fact the way the shared card
// writes it: severity, line:column, message and the source/code bracket.
func lspDiagnosticItemLine(item tool.CardFactsDiagnostic) string {
	message := strings.ReplaceAll(strings.ReplaceAll(item.Message, "\r\n", " / "), "\n", " / ")
	text := fmt.Sprintf("  %s %d:%d %s", strings.TrimSpace(item.Severity), item.Line, item.Column, message)
	switch {
	case item.Source != "" && item.Code != "":
		text += fmt.Sprintf(" [%s %s]", item.Source, item.Code)
	case item.Source != "":
		text += fmt.Sprintf(" [%s]", item.Source)
	case item.Code != "":
		text += fmt.Sprintf(" [%s]", item.Code)
	}
	return text
}

// lspDiagnosticsWrappedRows wraps text after lead to width columns, each
// continuation row hanging under the text.
func lspDiagnosticsWrappedRows(lead, text string, width int) []string {
	leadWidth := displayLineWidth(lead)
	wrapWidth := width - leadWidth
	if wrapWidth < 20 {
		wrapWidth = 20
	}
	parts := wrapCardLine(text, wrapWidth)
	rows := make([]string, len(parts))
	for i, part := range parts {
		if i == 0 {
			rows[i] = lead + part
			continue
		}
		rows[i] = strings.Repeat(" ", leadWidth) + part
	}
	return rows
}

func lspDiagnosticsSummaryLine(new, files int) string {
	noun, fileWord := "diagnostic issues", "files"
	if new == 1 {
		noun = "diagnostic issue"
	}
	if files == 1 {
		fileWord = "file"
	}
	return fmt.Sprintf("Found %d new %s in %d %s", new, noun, files, fileWord)
}

func turnDiffSummaryLine(added, deleted int) string {
	return fmt.Sprintf("Added %s, removed %s", plural(added, "line"), plural(deleted, "line"))
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func planTitle(p event.PlanUpdatedPayload) string {
	if title := strings.TrimSpace(p.Title); title != "" {
		return title
	}
	return "Updated Plan"
}

func planText(p event.PlanUpdatedPayload) string {
	if len(p.Items) == 0 {
		return "(empty plan)"
	}
	var b strings.Builder
	for _, item := range p.Items {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(statusGlyph(item.Status))
		b.WriteByte(' ')
		b.WriteString(content)
	}
	if b.Len() == 0 {
		return "(empty plan)"
	}
	return b.String()
}

func statusGlyph(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done":
		return "✓"
	case "in_progress", "in-progress", "active":
		return "▣"
	case "cancelled", "canceled":
		return "✕"
	default:
		return "□"
	}
}

// Setup pages: the standalone rendering path for rawSelector.
//
// In the interactive chat loop the selector renders THROUGH the renderer: its
// panel becomes the viewport's bottom-pinned overlay. The onboarding runs
// before there is a viewport and owns the terminal outright, so it shows each
// prompt as a page of its own on the alternate screen: the brand and the step
// the setup has reached on top, a rule that fills as the steps go by, and the
// prompt's panel in the rows left. Every paint redraws the whole page, so one
// page replaces the last without leaving anything behind.

// standalone reports whether the selector renders straight to a terminal
// instead of through the viewport renderer.
func (s *rawSelector) standalone() bool {
	return s != nil && s.renderer == nil && s.out != nil
}

// SetupPage records which page of a setup flow the next prompts belong to,
// out of how many; zero leaves the flow. The onboarding numbers its pages
// with it, and every prompt it opens says that Esc goes back once there is a
// page to go back to.
func (s *rawSelector) SetupPage(page, total int) {
	s.setupPage, s.setupPages = page, total
}

// escHint is what Esc does in the prompt being drawn.
func (s *rawSelector) escHint() string {
	switch {
	case s.setupPage > 1:
		return "Esc to go back"
	case s.standalone():
		return "Esc to quit"
	default:
		return "Esc to cancel"
	}
}

// dismissed is the error a prompt closed by key returns: Ctrl+C on a setup
// page quits the setup, while Esc — and Ctrl+C over the conversation — only
// closes the prompt.
func (s *rawSelector) dismissed(key rawKey) error {
	if key == rawKeyCtrlC && s.standalone() {
		return ErrCancelled
	}
	return nil
}

// paintPage draws p as the whole screen.
func (s *rawSelector) paintPage(p slashPanel) {
	width, height := s.termSize()
	lines, caretRow, caretCol := s.pageLines(p, width, height)
	var b strings.Builder
	b.WriteString("\x1b[?25l")
	for i, line := range lines {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K%s%s", i+1, line, selectorResetStyle)
	}
	if len(lines) < height {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[J", len(lines)+1)
	}
	if caretRow >= 0 {
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", caretRow+1, caretCol+1)
	}
	_, _ = io.WriteString(s.out, b.String())
}

// pageLines lays a setup page out at the terminal's size: a blank row, the
// brand with the step on the right, a blank row, the progress rule, and the
// panel in the rows left, scrolled so its selection shows. It returns the
// rows and where the field's caret goes (-1 without a field).
func (s *rawSelector) pageLines(p slashPanel, width, height int) ([]string, int, int) {
	width = maxInt(1, width-viewportRightPadding)
	lines := []string{"", pageHeader(width, s.setupPage, s.setupPages), "", pageProgressRule(width, s.setupPage, s.setupPages)}
	layout := p.layout(width, height-len(lines), s.pageTop, true)
	s.pageTop = layout.top
	caretRow := -1
	if layout.caretRow >= 0 {
		caretRow = len(lines) + layout.caretRow
	}
	return append(lines, selfContainedRows(layout.lines)...), caretRow, layout.caretCol
}

// pageHeader is the page's top row: the brand on the left, how far the setup
// has come on the right.
func pageHeader(width, page, pages int) string {
	left := panelIndent + forebrainLogoStyle.Render(bannerProductName)
	if page <= 0 || pages <= 0 {
		return left
	}
	right := fmt.Sprintf("Step %d of %d", page, pages)
	pad := maxInt(2, width-displayLineWidth(left)-displayLineWidth(right))
	return left + strings.Repeat(" ", pad) + right
}

// pageProgressRule is the rule under the header, filled in the accent colour
// as far as the setup has come.
func pageProgressRule(width, page, pages int) string {
	filled := 0
	if pages > 0 {
		filled = min(width, width*min(page, pages)/pages)
	}
	return panelAccentStyle.Render(strings.Repeat("━", filled)) + "\x1b[90m" + strings.Repeat("─", width-filled) + "\x1b[0m"
}

// StatusWriter is where a setup step reports what it is doing without the
// user — waiting on a browser sign-in, fetching models — shown as a page of
// its own under title. It is nil over the conversation, where such reports go
// to the transcript.
func (s *rawSelector) StatusWriter(title string) io.Writer {
	if !s.standalone() {
		return nil
	}
	return &pageStatusWriter{sel: s, title: title}
}

// ConnectProgress shows the sign-in's live line over the conversation.
// The stage is read on every paint, so a later stage replaces the text
// without reinstalling the line. The returned call ends it.
func (s *rawSelector) ConnectProgress(stage func() string) func() {
	if s == nil || s.renderer == nil || stage == nil {
		return func() {}
	}
	stop := s.renderer.StartTimedTransientStatus(transientSourceConnect,
		func(elapsed time.Duration, tick int, view string) string {
			return transientSpinnerFrame(tick) + " " + stage() +
				" (" + formatWorkingElapsed(elapsed) + ")"
		})
	// Both calls are needed: stop("") only ends the ticker, and
	// FinishTransientStatus is what takes the line off the screen.
	// Stopping the ticker alone leaves a row behind whose timer keeps
	// counting. This is the pattern the MCP status line uses
	// (mcpStatusLine.apply in pkg/tui/run.go).
	return func() {
		stop("")
		s.renderer.FinishTransientStatus(transientSourceConnect)
	}
}

// pageStatusWriter repaints its page with everything written to it so far.
type pageStatusWriter struct {
	sel   *rawSelector
	title string
	text  strings.Builder
}

func (w *pageStatusWriter) Write(p []byte) (int, error) {
	w.text.WriteString(strings.ReplaceAll(string(p), "\r", ""))
	b := newPanelBuilder()
	pickerHead(b, w.title)
	for _, line := range strings.Split(strings.TrimRight(w.text.String(), "\n"), "\n") {
		b.body = append(b.body, panelReportLine(line))
	}
	b.hint("Ctrl+C to quit")
	w.sel.paintPage(b.panel())
	return len(p), nil
}

// NewStandaloneRawSelector wires the raw arrow-key selector into a one-off
// command (the onboarding) that runs outside the main chat loop.
//
// Unlike the chat loop, a standalone command owns the terminal for the entire
// prompt sequence, so this helper:
//   - puts the terminal fd into raw mode (so the selector can read arrow keys
//     byte-by-byte),
//   - switches to the alternate screen, where the selector draws its pages,
//     and
//   - wraps out in a CRLF-translating writer so plain "\n" written while raw
//     mode is active renders correctly.
//
// It returns the selector, the wrapped writer the caller must use for ALL
// output during the prompt sequence, and a restore closure that leaves the
// alternate screen and raw mode and re-shows the cursor. The closure is safe
// to call multiple times.
//
// ok is false when f is nil or not a terminal (e.g. piped stdin); callers
// should fall back to a line-based selector in that case. When ok is false the
// returned writer is out unchanged and restore is a no-op.
func NewStandaloneRawSelector(f *os.File, out io.Writer) (selector Selector, wrapped io.Writer, restore func(), ok bool) {
	noop := func() {}
	if out == nil {
		out = io.Discard
	}
	if f == nil || !term.IsTerminal(int(f.Fd())) {
		return nil, out, noop, false
	}
	session, err := newRawTerminalSession(f)
	if err != nil || session == nil {
		return nil, out, noop, false
	}
	if err := session.EnterRaw(); err != nil {
		return nil, out, noop, false
	}
	w := newTTYNewlineWriter(out)
	if w == nil {
		w = out
	}
	restored := false
	restore = func() {
		if restored {
			return
		}
		restored = true
		// Leave the pages behind and reset attributes, even if a selector
		// exited mid-redraw. The caret is the caller's: the onboarding hands
		// it back to the shell, a launch keeps it hidden until the TUI.
		_, _ = fmt.Fprint(out, "\x1b[?1049l\x1b[0m")
		_ = session.Restore()
	}
	_, _ = fmt.Fprint(out, "\x1b[?1049h\x1b[H\x1b[2J")
	return newStandaloneRawSelector(f, w), w, restore, true
}

var (
	mkdirAll = os.MkdirAll
	// attachStderr is a seam for the platform half: the Unix one dup2s the
	// descriptor, the Windows one swaps the console handle.
	attachStderr = attachProcessStderr
)

// tuiStdLogWriter turns the standard library's log output into event records:
// one INFO record per line, kind=log, tagged via=stdlog.
//
// It does not judge the line's severity. The keyword test this replaces read
// "failed", "err=", "panic" and three other spellings as an error, whatever the
// line was saying, so a normal message carrying one of those words was copied
// into error.log as a failure (plans/285 §3).
type tuiStdLogWriter struct{ log *telemetry.EventLog }

func (w tuiStdLogWriter) Write(p []byte) (int, error) {
	msg := strings.TrimRight(string(p), "\n")
	if msg == "" {
		return len(p), nil
	}
	// Written as a Record rather than through Emit: a standard-library line has
	// no call site to point at, and Emit would fill At with this writer's own
	// address, which is not where the message came from.
	w.log.Write(telemetry.Record{
		Level: slog.LevelInfo.String(),
		Kind:  "log",
		Msg:   msg,
		Attrs: map[string]any{"via": "stdlog"},
	})
	return len(p), nil
}

// tuiStderrLogPath is where this process's raw stderr goes: the day directory
// the event log writes into, one file per process. It is deliberately not under
// x/ — it is not a payload a record points at, it is a record's own raw text,
// kept verbatim because a crash's output cannot be structured (plan 285).
func tuiStderrLogPath(root string, log *telemetry.EventLog) (string, error) {
	dir := filepath.Join(root, homepkg.LogsDir, time.Now().Format("2006-01-02"))
	if err := mkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf("stderr-tui-%s-%d-%s.log",
		telemetry.HostLabel(), os.Getpid(), log.Proc())), nil
}

// RedirectProcessLoggingForTUI claims this process's logging for the terminal's
// home: every slog record and every standard-library log line goes to the event
// log under home, and the descriptor-level stderr — a panic's trace, a C
// library's complaint — keeps going to a file, since neither can be made into a
// record.
//
// The terminal is this process's own interface, so nothing is fanned out to it:
// a log line printed on screen would paint over the transcript. Records are
// written by the event log's single writer, with no per-record handler built and
// no fsync.
//
// A home that is not usable leaves the process with logging turned off, the way
// it always has; nothing here can fail a launch.
func RedirectProcessLoggingForTUI(home string) (restore func()) {
	home = strings.TrimSpace(home)
	if home == "" {
		return redirectLoggingToDiscard()
	}
	if err := mkdirAll(filepath.Join(home, homepkg.LogsDir), 0o755); err != nil {
		return redirectLoggingToDiscard()
	}
	eventLog := telemetry.OpenEventLog(home, "tui")
	telemetry.SetDefaultEventLog(eventLog)
	prev := slog.Default()
	slog.SetDefault(slog.New(telemetry.NewEventHandler(eventLog, slogLevelForTUILogFile())))
	oldW := log.Writer()
	log.SetOutput(tuiStdLogWriter{log: eventLog})
	restoreStderr := func() {}
	if path, err := tuiStderrLogPath(home, eventLog); err == nil {
		restoreStderr = attachStderr(path)
	}
	return func() {
		restoreStderr()
		log.SetOutput(oldW)
		slog.SetDefault(prev)
		_ = eventLog.Close()
	}
}

func redirectLoggingToDiscard() (restore func()) {
	w := log.Writer()
	log.SetOutput(io.Discard)
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	return func() {
		log.SetOutput(w)
		slog.SetDefault(prev)
	}
}

func slogLevelForTUILogFile() slog.Level {
	for _, env := range []string{"LOG_LEVEL", "FOREBRAIN_LOG_LEVEL"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(env))) {
		case "error":
			return slog.LevelError
		case "warn", "warning":
			return slog.LevelWarn
		case "info":
			return slog.LevelInfo
		case "debug":
			return slog.LevelDebug
		}
	}
	return slog.LevelDebug
}

// --- slash panels ---
//
// Every overlay a slash command opens — the command menu under the composer,
// the pickers, the forms, the reports and the /status and /mcp panels — is a
// slashPanel: a head pinned at the top, a body scrolled within the rows left
// over, and the key hint pinned at the bottom, drawn in one palette and as
// tall as slashPanelHeight whatever it holds. A panel keeps its content as
// logical lines and is laid out afresh at every paint, so it reflows when the
// terminal is resized.

// The panel palette: titles and labels in the accent colour, values at the
// terminal's own foreground — the brightness of assistant text, never dim —
// and each state glyph coloured by what it says. Only the key hint and the
// scroll note are faint. No pink anywhere.
var (
	panelAccentStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("110"))
	panelTitleStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("110")).Bold(true)
	panelTabStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("110")).Bold(true).Underline(true)
	panelHintStyle   = lipgloss.NewStyle().Faint(true)
	panelOKStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("70"))
	panelFailStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	panelWarnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	panelGlyphStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
)

// panelIndent is the left margin of every panel row; the selected row puts
// its marker there instead.
const panelIndent = "  "

// panelCursor marks a panel's selected row, in the margin panelIndent keeps.
var panelCursor = panelAccentStyle.Render(selectorCursorGlyph) + " "

// slashPanelHeight is how many screen rows every slash panel takes, the rule
// that separates it from the conversation included: half the terminal, so the
// conversation keeps the other half.
func slashPanelHeight(termH int) int {
	return termH / 2
}

// panelLine is one logical line of a panel: text wrapped at the panel's width
// under lead, each continuation row hanging under the text. lead carries its
// own styling; style, when set, colours every wrapped chunk of the text.
type panelLine struct {
	lead  string
	text  string
	style *lipgloss.Style
	// prelaid says the text is already laid out in columns and cut to the
	// width: rowsStacks returns lead + text as one row instead of folding it at
	// spaces, which would collapse the columns' runs of spaces to one. Only the
	// peers panel's roster sets it, and it cuts its own rows (buildPeersPanel).
	prelaid bool
	// chips, when set, takes the place of text: items laid out left to right
	// panelChipGap cells apart and wrapped whole, so a tab's name and its count
	// never part across rows (the tab bar).
	chips []string
	// chipsNarrow, when set, is the chip set a narrow terminal takes in place
	// of chips: the /config tab bar's short labels, without the counts a narrow
	// row cannot hold (prototype .terminal.narrow .tab, plan 350).
	chipsNarrow []string
	// col, when colWidth > 0, is a column of its own between lead and text:
	// the name of a two-column row. See columnRows.
	col      string
	colWidth int
	// elideTail, when set, is the end of text the description column must keep
	// visible: the two-column row elides the text's middle around it instead of
	// wrapping. Only the /model picker sets it — an endpoint whose path names
	// the protocol — so every other list still wraps.
	elideTail string
	// mark, when set, is an already-styled glyph drawn one space right of the
	// name, ahead of any description column: the /model effort picker's gear on
	// the level the model row is configured with. It stays against the name
	// because out in the description column it would read as a fact about the
	// endpoint rather than about the level (owner 2026-11-15).
	mark string
	// status, when set, is the row's quiet marker in a track of its own at the
	// panel's right edge — the /config definitions list's "Primary" (plan 313).
	// It is drawn on the row's first line only, and dropped rather than wrapped
	// when the row falls back to its stacked form: a status belongs to the
	// row's identity, so it never takes a line of its own.
	status string
	// value, when set, is the row's value in a track of its own between the
	// description and the status, right-aligned against it — the /config
	// panel's name, value and status each in a column of their own (plan 321).
	// Like the status it is drawn on the first line only and dropped when the
	// row falls back to its stacked form.
	value string
	// rule, when set, runs a faint rule from the line's text to the panel's
	// right edge on its first row — the /config prototype's group label
	// (plan 329 D4). Only a group heading carries it.
	rule bool
	// endpoint and proto mark a multi-endpoint sub-page row: col is the short
	// label, proto the accent protocol tag and text the faint request URL, all
	// on one line that never stacks (endpointRow, slashPanel.layout).
	endpoint bool
	proto    string
}

// rows wraps the line at width.
func (l panelLine) rows(width int) []string {
	return l.rowsStacks(width, false)
}

// rowsStacks wraps the line at width, forcing a two-column row that has a
// column into its stacked form when stack is set: a list lays out all its
// rows at one rhythm, decided once by slashPanel.layout.
func (l panelLine) rowsStacks(width int, stack bool) []string {
	if len(l.chips) > 0 {
		return l.chipRows(width)
	}
	if l.colWidth > 0 {
		if stack {
			return l.columnRowsStacked(width)
		}
		return l.columnRows(width)
	}
	if l.prelaid {
		text := l.text
		if l.style != nil && text != "" {
			text = l.style.Render(text)
		}
		return []string{l.lead + text}
	}
	leadWidth := displayLineWidth(l.lead)
	chunks := wrapPanelWords(l.text, maxInt(1, width-leadWidth))
	rows := make([]string, len(chunks))
	for i, chunk := range chunks {
		if l.style != nil && chunk != "" {
			chunk = l.style.Render(chunk)
		}
		lead := l.lead
		if i > 0 {
			lead = strings.Repeat(" ", leadWidth)
		}
		rows[i] = lead + chunk
	}
	// A plain line may still carry right-edge furniture of its own: the
	// tagged title's status track (plan 329 D4) and the group rule's run to
	// the panel's edge. No selectable row reaches this branch — those hold a
	// column — so no list changes with them.
	if l.status != "" {
		rows = l.withTrailingTracks(rows, width)
	}
	if l.rule && len(rows) > 0 {
		if n := width - displayLineWidth(rows[0]) - 1; n > 0 {
			rows[0] += " " + panelHintStyle.Render(strings.Repeat("─", n))
		}
	}
	return rows
}

// panelField is the one-line text field that can close a panel's head — a
// picker's filter, a form's answer — with the caret inside it. An empty field
// shows its placeholder.
//
// A picker's bar is three rows — a padded row, the text's row, a padded row —
// with a blank row above it between the head and the bar. Its height is a
// property of the widget, never of the rows left over: every panel at every
// terminal size shows the same shape.
//
// It is drawn as a bar on the composer card's own background, from the panel's
// margin to its right edge, with its glyph in front: a bar rather than a
// prompt marker, so the field never reads as one more row of the list under
// it. It has no side rules — the composer card has none either. The bar
// keeps one background whether or not the keyboard is in it — only its glyph
// and its text dim while the keyboard is on the list, which is the only place
// the > then stands.
type panelField struct {
	text        []rune
	cursor      int
	placeholder string
	// glyph stands in front of the text; empty means the answer glyph.
	glyph string
	// blurred is set while the keyboard is on the list under the field: the
	// caret is hidden and the bar's glyph and text dim, so a picker shows its
	// > or its caret, never both. The bar's background stays put.
	blurred bool
}

// panelFilterGlyph fronts a picker's filter: a magnifier, which cannot be
// mistaken for the ❯ on a row the way the composer's › was. It is the default
// until a run settles it (prepareConsoleFont): the Nerd Font's magnifier on a
// console window that was switched to the font carrying it, a plain slash on
// one that stays on a font that has neither.
var panelFilterGlyph = defaultFilterGlyph

const (
	defaultFilterGlyph = "⌕"
	// filterFallbackGlyph is the filter's mark where no magnifier can be
	// drawn at all: a classic console window on a font without the glyph
	// draws ⌕ as a box.
	filterFallbackGlyph = "/"
	// panelAnswerGlyph fronts the answer of a form, which has no list under it
	// to be confused with: the composer's own prompt marker.
	panelAnswerGlyph = "›"

	// The field's bar sits on the composer card's background, the same one
	// whether or not it holds the keyboard: a bar that darkened under the list
	// read as a hole in the panel rather than as a field.
	panelFieldBg = "\x1b[48;5;" + sharedBlockBackgroundColor + "m"
	// Foregrounds: the glyph in the accent colour while focused and grey while
	// not, the text at the card's brightness (a notch dimmer while blurred), the
	// placeholder dim in both.
	panelFieldGlyphFocused = "\x1b[38;5;110m"
	panelFieldGlyphBlurred = "\x1b[38;5;245m"
	panelFieldTextFocused  = "\x1b[38;5;252m"
	panelFieldTextBlurred  = "\x1b[38;5;249m"
	panelFieldPlaceholder  = "\x1b[38;5;244m"
)

func (f panelField) glyphText() string {
	if f.glyph != "" {
		return f.glyph
	}
	return panelAnswerGlyph
}

const (
	// panelFieldPad is the bar's inner margin before the glyph, and
	// panelFieldGap the space between the glyph and the text: generous on
	// purpose, so the text sits in the bar rather than against its edge.
	panelFieldPad = "  "
	panelFieldGap = "  "
)

// textCol is the display column the field's text starts at: the panel's
// margin, the bar's inner margin, the glyph and the gap after it.
func (f panelField) textCol() int {
	return displayLineWidth(panelIndent + panelFieldPad + f.glyphText() + panelFieldGap)
}

func (f panelField) colours() (bg, glyph, text string) {
	if f.blurred {
		return panelFieldBg, panelFieldGlyphBlurred, panelFieldTextBlurred
	}
	return panelFieldBg, panelFieldGlyphFocused, panelFieldTextFocused
}

// row draws the field's text row at width columns: the margin, then the bar
// running to the right edge. The cells after the text are real spaces on the
// bar's background, not an erase, so the software caret has a cell of its own at
// the end of the text.
func (f panelField) row(width int) string {
	bg, glyphStyle, textStyle := f.colours()
	body := textStyle + string(f.text)
	shown := displayLineWidth(string(f.text))
	if len(f.text) == 0 && f.placeholder != "" {
		body = panelFieldPlaceholder + f.placeholder
		shown = displayLineWidth(f.placeholder)
	}
	pad := strings.Repeat(" ", maxInt(0, width-f.textCol()-shown))
	return panelIndent + bg + panelFieldPad + glyphStyle + f.glyphText() + panelFieldGap + body + pad + sharedBlockReset
}

// caretCol is the display column the caret stands at on the field's row.
func (f panelField) caretCol() int {
	cursor := composerCursorClampRunes(f.text, f.cursor)
	return f.textCol() + runewidth.StringWidth(string(f.text[:cursor]))
}

// padRow is a row of the bar with nothing on it, the air above and below the
// text. Its cells are real spaces on the bar's background to the panel's full
// width: an erase would take whatever background the terminal has in effect,
// eating the neighbouring cell on some of them.
func (f panelField) padRow(width int) string {
	bg, _, _ := f.colours()
	return panelIndent + bg + strings.Repeat(" ", maxInt(0, width-displayLineWidth(panelIndent))) + sharedBlockReset
}

// slashPanel is one panel's content.
type slashPanel struct {
	head  []panelLine
	field *panelField
	body  []panelLine
	// tail is the panel's fixed region under the scrolling body — the action
	// rows a panel keeps on screen whatever the body scrolls (the /memories
	// panel's Actions). It is rendered whole after the scroll note and before
	// the hint, never windowed; panels without one lay out exactly as before.
	tail []panelLine
	// side, when non-nil, is a pane pinned to the right of the scrolling body:
	// body (with its focus, hits and scroll window) is the left column and side
	// never scrolls with it (memory recall's Source right of its Cited records).
	// Nil lays the panel out exactly as before.
	side *panelSide
	// focusStart and focusEnd are the body lines [start, end) kept in view
	// when the selection moves: the selected row, with the heading of the
	// group it opens. Equal when the body has no selection.
	focusStart, focusEnd int
	hint                 string
	// hits are the clickable regions of the body and tail: the body row (or,
	// past len(body), the tail row) each is on, the columns it covers and
	// what a click on it does (owner 2026-12-12).
	hits []panelHit
}

// panelSide is the fixed right pane of a two-pane panel. lines[0] is its heading
// row, kept on the pane's first row of the window whenever the window has more
// than one row; focusStart and focusEnd name the logical lines of lines whose
// cited content must stay inside the window when lines is taller than the room.
type panelSide struct {
	lines                []panelLine
	focusStart, focusEnd int
	// scroll is the pane's first row below its heading, or -1 while the pane
	// keeps the cited rows [focusStart, focusEnd) in view instead: the Source
	// block the reader has not scrolled yet.
	scroll int
}

// panelHit is a clickable region inside a panel: the body row it is on, the
// columns it covers, and what a click on it does.
type panelHit struct {
	line   int
	col    int
	width  int
	action string
}

// panelLayout is a panel laid out in a given number of rows.
type panelLayout struct {
	lines []string
	// caretRow and caretCol place the field's caret; caretRow is -1 when the
	// panel has no field.
	caretRow, caretCol int
	// top is the first body row shown, maxTop the furthest it can go.
	top, maxTop int
	// sideTop is the first side-pane row below its heading that the pane
	// shows, and sideMaxScroll the furthest that row can go: a reader's scroll
	// key moves the pane inside [0, sideMaxScroll] from wherever it stands.
	// Both are zero when the panel has no side pane or the pane fits whole.
	sideTop, sideMaxScroll int
	// hits are the panel's clickable regions in the laid-out panel's own
	// lines: a hit the scroll took out of view is not among them.
	hits []panelHit
}

// headRows is how many screen rows the panel's head takes at width.
func (p slashPanel) headRows(width int) int {
	n := 0
	for _, l := range p.head {
		n += len(l.rows(width))
	}
	return n
}

// fieldRow is the row the field's text sits on at width: one blank row and the
// bar's top padded row after the head, whatever height the panel is laid out
// at. rows is kept for the callers that know the panel's height; the bar does
// not depend on it. -1 without a field.
func (p slashPanel) fieldRow(width, rows int) int {
	if p.field == nil {
		return -1
	}
	return p.headRows(width) + 2
}

// fieldBar is the first and last row of the field's bar — the blank row above
// it belongs to neither, a click anywhere on the bar being a click on the
// field; -1, -1 without a field.
func (p slashPanel) fieldBar(width, rows int) (first, last int) {
	text := p.fieldRow(width, rows)
	if text < 0 {
		return -1, -1
	}
	return text - 1, text + 1
}

// layout lays the panel out at width in rows screen rows: the head, a blank
// row, the body from its row top — moved first, when follow is set, just far
// enough to show the focus whole — padded to fill the room, a row saying how
// much of the body is out of view, and the hint. rows <= 0 lays the whole
// body out, for a terminal the panel is not pinned in.
func (p slashPanel) layout(width, rows, top int, follow bool) panelLayout {
	if p.side != nil {
		return p.layoutSideBySide(width, rows, top, follow)
	}
	out := panelLayout{caretRow: -1}
	for _, l := range p.head {
		out.lines = append(out.lines, l.rows(width)...)
	}
	if p.field != nil {
		// Air between the head and the bar, then the bar: a padded row, the
		// text's row, a padded row.
		out.lines = append(out.lines, "")
		if !p.field.blurred {
			out.caretRow, out.caretCol = len(out.lines)+1, p.field.caretCol()
		}
		out.lines = append(out.lines, p.field.padRow(width), p.field.row(width), p.field.padRow(width))
	}
	out.lines = append(out.lines, "")

	// A list picks one rhythm: when any row's name cannot fit its column at
	// this width, every row stacks, so the left edge of each row is the same
	// edge.
	stackColumns := false
	for _, l := range p.body {
		if l.endpoint || l.colWidth <= 0 || l.col == "" {
			continue
		}
		// A row with no description has no second column to fall back to: its
		// label, value and status share the one line whatever the label's
		// length, so it never decides the list's rhythm (plan 350 — a /config
		// field row keeps its value at 68 columns).
		if strings.TrimSpace(l.text) == "" {
			continue
		}
		leadW := displayLineWidth(l.lead)
		colW := min(l.colWidth, maxInt(1, (width-leadW)*2/5))
		if displayLineWidth(l.col) > colW {
			stackColumns = true
			break
		}
	}

	var body []string
	focusStart, focusEnd := 0, 0
	// Endpoint rows share one three-column layout computed once for the page,
	// so every URL sits at the same column in its chosen display form.
	epCols := computeEndpointCols(p.body, width)
	// rowStart is where each body row's first line lands in the body: a hit
	// is on a row, and a row that folded into several lines is reached by
	// its first one.
	rowStart := make([]int, len(p.body))
	for i, l := range p.body {
		if i == p.focusStart {
			focusStart = len(body)
		}
		rowStart[i] = len(body)
		if l.endpoint {
			body = append(body, l.endpointRow(epCols)...)
		} else {
			body = append(body, l.rowsStacks(width, stackColumns)...)
		}
		if i == p.focusEnd-1 {
			focusEnd = len(body)
		}
	}
	// The tail is flattened whole — it is never windowed — and its rows'
	// offsets are kept so the tail's hits land on the lines it drew.
	var tailLines []string
	tailRowStart := make([]int, len(p.tail))
	for i, l := range p.tail {
		tailRowStart[i] = len(tailLines)
		tailLines = append(tailLines, l.rows(width)...)
	}
	var hint []string
	if p.hint != "" {
		hint = panelLine{lead: panelIndent, text: p.hint, style: &panelHintStyle}.rows(width)
	}
	headLines := len(out.lines)
	tailStart := func(room int) int {
		return headLines + room + 1
	}
	if rows <= 0 {
		// The whole body is laid out, so the window's room is the whole body:
		// tailStart already counts the blank row between the body and the
		// tail, and the tail's hits must land on the lines the tail drew.
		out.lines = append(out.lines, body...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(p.hits, rowStart, headLines, 0, tailRowStart, tailStart(len(body)))
		return out
	}

	room := maxInt(1, rows-len(out.lines)-1-len(hint)-len(tailLines))
	out.maxTop = maxInt(0, len(body)-room)
	if follow && p.focusEnd > p.focusStart {
		if focusEnd > top+room {
			top = focusEnd - room
		}
		if focusStart < top {
			top = focusStart
		}
	}
	out.top = clampInt(top, 0, out.maxTop)
	shown := body[out.top:min(out.top+room, len(body))]
	out.lines = append(out.lines, shown...)
	out.hits = panelHitsAt(p.hits, rowStart, headLines, out.top, tailRowStart, tailStart(room))
	for i := len(shown); i < room; i++ {
		out.lines = append(out.lines, "")
	}
	out.lines = append(out.lines, panelScrollNote(out.top, len(body)-out.top-len(shown)))
	out.lines = append(out.lines, tailLines...)
	out.lines = append(out.lines, hint...)
	return out
}

// layoutSideBySide lays the scrolling body on the left and the fixed side pane
// on the right (memory recall's Cited on the left, Source pinned on the right):
// the head, a blank row, then room rows joining the two at fixed columns, the
// body's scroll note, the tail and the hint. Left cells are padded to their
// exact column so the right column never shifts sideways, and body hits cover
// only the left column so a click on the pinned right pane never fires a row.
func (p slashPanel) layoutSideBySide(width, rows, top int, follow bool) panelLayout {
	width = maxInt(1, width)
	out := panelLayout{caretRow: -1}
	for _, l := range p.head {
		for _, row := range l.rows(width) {
			out.lines = append(out.lines, xansi.TruncateWc(row, width, ""))
		}
	}
	out.lines = append(out.lines, "")
	headLines := len(out.lines)

	bodyWidth := maxInt(1, (width-panelColumnGap)/2)
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := maxInt(1, width-sideOffset)

	sideRowStart := make([]int, len(p.side.lines))
	var sideBody []string
	for i, l := range p.side.lines {
		sideRowStart[i] = len(sideBody)
		for _, row := range l.rowsStacks(sideWidth, false) {
			sideBody = append(sideBody, xansi.TruncateWc(row, sideWidth, ""))
		}
	}

	var body []string
	focusStart, focusEnd := 0, 0
	rowStart := make([]int, len(p.body))
	for i, l := range p.body {
		if i == p.focusStart {
			focusStart = len(body)
		}
		rowStart[i] = len(body)
		for _, row := range l.rowsStacks(bodyWidth, false) {
			body = append(body, xansi.TruncateWc(row, bodyWidth, ""))
		}
		if i == p.focusEnd-1 {
			focusEnd = len(body)
		}
	}

	var tailLines []string
	tailRowStart := make([]int, len(p.tail))
	for i, l := range p.tail {
		tailRowStart[i] = len(tailLines)
		tailLines = append(tailLines, l.rows(width)...)
	}
	var hint []string
	if p.hint != "" {
		hint = panelLine{lead: panelIndent, text: p.hint, style: &panelHintStyle}.rows(width)
	}

	sideFocusStart, sideFocusEnd := 0, 0
	if p.side.focusEnd > p.side.focusStart &&
		p.side.focusStart >= 0 && p.side.focusEnd <= len(sideRowStart) {
		sideFocusStart = sideRowStart[p.side.focusStart]
		sideFocusEnd = len(sideBody)
		if p.side.focusEnd < len(sideRowStart) {
			sideFocusEnd = sideRowStart[p.side.focusEnd]
		}
	}

	hits := make([]panelHit, len(p.hits))
	copy(hits, p.hits)
	for i := range hits {
		if hits[i].line >= 0 && hits[i].line < len(rowStart) {
			hits[i].col, hits[i].width = 0, bodyWidth
		}
	}

	if rows <= 0 {
		room := maxInt(len(sideBody), len(body))
		leftWindow := make([]string, room)
		copy(leftWindow, body)
		rightWindow, sideTop, sideMaxScroll := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)
		out.sideTop, out.sideMaxScroll = sideTop, sideMaxScroll
		out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
		out.lines = append(out.lines, "")
		out.lines = append(out.lines, tailLines...)
		out.lines = append(out.lines, hint...)
		out.hits = panelHitsAt(hits, rowStart, headLines, 0, tailRowStart, headLines+room+1)
		return out
	}

	room := maxInt(1, rows-headLines-1-len(hint)-len(tailLines))
	out.maxTop = maxInt(0, len(body)-room)
	if follow && p.focusEnd > p.focusStart {
		if focusEnd > top+room {
			top = focusEnd - room
		}
		if focusStart < top {
			top = focusStart
		}
	}
	out.top = clampInt(top, 0, out.maxTop)
	shown := body[out.top:min(out.top+room, len(body))]
	leftWindow := make([]string, room)
	copy(leftWindow, shown)
	rightWindow, sideTop, sideMaxScroll := panelSideWindow(sideBody, sideFocusStart, sideFocusEnd, room, p.side.scroll)
	out.sideTop, out.sideMaxScroll = sideTop, sideMaxScroll
	out.lines = append(out.lines, joinPanelColumns(leftWindow, rightWindow, bodyWidth)...)
	out.hits = panelHitsAt(hits, rowStart, headLines, out.top, tailRowStart, headLines+room+1)
	out.lines = append(out.lines, panelScrollNote(out.top, len(body)-out.top-len(shown)))
	out.lines = append(out.lines, tailLines...)
	out.lines = append(out.lines, hint...)
	return out
}

// panelSideWindow picks the room side-pane rows for one window: lines[0] (the
// Source heading) stays on the pane's first row, and the rest of the window
// shows the pane's rows from top on. top < 0 is a pane nobody has scrolled: its
// window is centred on the cited rows [focusStart, focusEnd) so they stay on
// screen when the side pane itself is taller than the room. It reports the row
// the window starts at and the furthest row it can start at, so a scroll key
// knows where the pane stands and where it stops. Blank rows fill any unused
// tail of the window.
func panelSideWindow(left []string, focusStart, focusEnd, room, top int) (window []string, shownTop, maxTop int) {
	out := make([]string, maxInt(0, room))
	if len(left) == 0 || room <= 0 {
		return out, 0, 0
	}
	if room <= 1 || len(left) <= room {
		for i := 0; i < room && i < len(left); i++ {
			out[i] = left[i]
		}
		return out, 0, 0
	}
	out[0] = left[0]
	rest := left[1:]
	restRoom := room - 1
	maxTop = maxInt(0, len(rest)-restRoom)
	restTop := top
	if top < 0 {
		rfs := clampInt(focusStart-1, 0, len(rest))
		rfe := clampInt(focusEnd-1, rfs, len(rest))
		if rfe-rfs >= restRoom {
			restTop = rfs
		} else {
			restTop = rfs - (restRoom-(rfe-rfs))/2
		}
	}
	restTop = clampInt(restTop, 0, maxTop)
	for i := 0; i < restRoom && restTop+i < len(rest); i++ {
		out[1+i] = rest[restTop+i]
	}
	return out, restTop, maxTop
}

// joinPanelColumns puts each row of two windows on one line: the left cell cut
// and padded to leftWidth, panelColumnGap cells of air, then the right cell.
func joinPanelColumns(leftWindow, rightWindow []string, leftWidth int) []string {
	out := make([]string, len(leftWindow))
	gap := strings.Repeat(" ", panelColumnGap)
	for i, l := range leftWindow {
		pad := maxInt(0, leftWidth-displayLineWidth(l))
		r := ""
		if i < len(rightWindow) {
			r = rightWindow[i]
		}
		out[i] = l + strings.Repeat(" ", pad) + gap + r
	}
	return out
}

// panelHitsAt places the panel's hits in the laid-out panel's own lines: the
// body row a hit is on becomes the line that row starts at, and a hit the
// window does not show is dropped — one the scroll left above it (start <
// top) and one left below it (start >= top+room). The lines under the window
// belong to the scroll note, the fixed tail and the hint: a body row past the
// window's last line must leave no hit on them. room is the window's height so
// far as the layout told it here: the tail starts on the line right after the
// room body lines and the scroll note row, so room is tailStart - headLines -
// 1 (an unpinned layout passes the whole body as its room, where no row lies
// below the window). A hit past the last body row is on the fixed tail —
// tailRowStart holds each tail row's offset inside the tail's own lines and
// tailStart the line the tail begins at — and is always placed, the tail
// never scrolling out of view.
func panelHitsAt(hits []panelHit, rowStart []int, headLines, top int, tailRowStart []int, tailStart int) []panelHit {
	if len(hits) == 0 {
		return nil
	}
	room := tailStart - headLines - 1
	out := make([]panelHit, 0, len(hits))
	for _, hit := range hits {
		if hit.line < 0 {
			continue
		}
		if hit.line >= len(rowStart) {
			index := hit.line - len(rowStart)
			if index >= len(tailRowStart) {
				continue
			}
			placed := hit
			placed.line = tailStart + tailRowStart[index]
			out = append(out, placed)
			continue
		}
		start := rowStart[hit.line]
		if start < top || start >= top+room {
			continue
		}
		placed := hit
		placed.line = headLines + start - top
		out = append(out, placed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// panelScrollNote says how many body rows are out of view above and below,
// or nothing when the body fits.
func panelScrollNote(above, below int) string {
	parts := make([]string, 0, 2)
	if above > 0 {
		parts = append(parts, fmt.Sprintf("↑ %d more", above))
	}
	if below > 0 {
		parts = append(parts, fmt.Sprintf("↓ %d more", below))
	}
	if len(parts) == 0 {
		return ""
	}
	return panelIndent + panelHintStyle.Render(strings.Join(parts, " "))
}

// drawUIPanel paints the /status or /mcp panel into the overlay area.
func drawUIPanel(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || state.panel == nil {
		return
	}
	renderer.SetOverlayPanel(buildUIPanel(state.panel, panelSpinnerGlyph(), renderer.layoutTermWidth()), state.panel.top, false)
	state.panel.top = false
}

// panelSpinnerGlyph animates a connecting server from the wall clock; the
// panel repaints on the startup's ticks.
func panelSpinnerGlyph() string {
	return spinnerGlyphs[int(time.Now().UnixMilli()/120)%len(spinnerGlyphs)]
}

// buildUIPanel renders the /status or /mcp panel's content. It is a pure
// function of the panel, so tests can lay it out at any width. width is the
// terminal width the panel is built for; the peers panel cuts its rows once
// here rather than at layout time, and the recall detail uses it to choose
// between side-by-side and stacked Source.
func buildUIPanel(panel *uiPanel, spinner string, width int) slashPanel {
	b := newPanelBuilder()
	if panel == nil {
		return b.panel()
	}
	switch panel.kind {
	case "status":
		buildStatusPanel(b, panel)
	case "mcp":
		buildMCPPanel(b, panel, spinner)
	case "lsp":
		buildLSPPanel(b, panel, spinner)
	case "peers":
		buildPeersPanel(b, panel, width)
	case "processes":
		buildProcessesPanel(b, panel)
	case "anchors":
		buildAnchorsPanel(b, panel, width)
	case "btw":
		buildBtwPanel(b, panel, spinner, width)
	case memoryRecallPanelKind:
		buildMemoryRecallPanel(b, panel, width)
	case "shortcut":
		buildShortcutPanel(b, panel)
	}
	return b.panel()
}

// peerListHeaderWord is the peer_list card's own header word
// (pkg/tool/header_parts.go, "Listed agents"): the panel's head uses the same
// two words so the card and the panel read as one thing.
const peerListHeaderWord = "Listed agents"

// buildPeersPanel is the panel the footer's ⇄ N opens: the same-tree agents,
// one card each, drawn as the peer_list card draws its roster — minus the
// idle age, which WorkTreePeer does not carry — and nothing else: no columns
// of explanation, no second section.
func buildPeersPanel(b *panelBuilder, panel *uiPanel, width int) {
	b.title(peerListHeaderWord)
	// The overlay lays a row out in termWidth - viewportRightPadding cells and
	// the row's lead takes panelIndent of them (the paint in reducer.go,
	// rowsStacks in render.go). What is left is the card's own width.
	rowWidth := max(1, width-viewportRightPadding-displayLineWidth(panelIndent))
	lines, hits := peerListCards(peerListPanelRows(panel.peers, panel.expanded), rowWidth)
	for i, line := range lines {
		if line == "" {
			// The blank line between two cards is the layout's, not a card's.
			b.blank()
			continue
		}
		b.prelaid(panelIndent, line)
		// The card's hits move with the lead the panel draws over them.
		for _, hit := range hits {
			if hit.line != i {
				continue
			}
			b.hit(displayLineWidth(panelIndent)+hit.col, hit.width, hit.action)
		}
	}
	b.hint("Esc to close PgUp/PgDn to scroll")
}

// buildAnchorsPanel is the Ctrl+O session-anchor list: one selectable row per
// anchor with a footer counting where the cursor is. Rows are clickable
// through the overlay hit table, so a mouse click jumps the way Enter does.
func buildAnchorsPanel(b *panelBuilder, panel *uiPanel, width int) {
	b.title("Session anchors")
	if len(panel.anchors) == 0 {
		b.text(panelIndent, "No prompts in this view yet", nil)
		b.hint("Esc to close")
		return
	}
	cursor := panel.cursor
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(panel.anchors) {
		cursor = len(panel.anchors) - 1
	}
	b.subtitle(fmt.Sprintf("Prompt %d of %d", cursor+1, len(panel.anchors)))
	for i, a := range panel.anchors {
		b.selectable(i == cursor, "", a.title)
		b.hit(0, width, anchorJumpAction(i))
	}
	b.hint("Enter jump ↑/↓ select Esc close")
}

// peerListPanelRows turns the same-tree roster into the card's rows: the
// card's own row for each agent, plus the files it wrote lately — the fact
// the card closes on and opens when the count is clicked.
func peerListPanelRows(peers []tool.WorkTreePeer, expanded map[string]bool) []peerListCardRow {
	readable := make([]tool.ReadablePeer, 0, len(peers))
	for _, peer := range peers {
		readable = append(readable, tool.ReadablePeer{Name: peer.Name, Kind: peer.Kind, Status: peer.Status, Task: peer.Task, SameTree: true, ActiveAgo: peer.ActiveAgo})
	}
	rows := peerListCardRows(readable)
	for i := range rows {
		if i >= len(peers) {
			break
		}
		peer := peers[i]
		if len(peer.RecentFiles) == 0 {
			continue
		}
		rows[i].facts = append(rows[i].facts, peerListFact{
			label: "edited",
			files: peer.RecentFiles,
			more:  peer.MoreFiles,
			open:  expanded[peer.Name],
		})
	}
	return rows
}

// panelBuilder accumulates a panel's lines.
type panelBuilder struct {
	head []panelLine
	body []panelLine
	side *panelSide
	// tail accumulates the panel's fixed region under the scrolling body
	// (slashPanel.tail); it is never windowed, so it carries no focus.
	tail                 []panelLine
	focusStart, focusEnd int
	hintText             string
	// hits are the clickable regions of the body, each on the row it was
	// marked on. A tail hit is marked past the body's last row, the offset
	// the layout reads it back by.
	hits []panelHit
	// heading is the body line of the open group's heading, -1 before the
	// first group; grouped counts the selectable rows added under it.
	heading, grouped int
	// unmarked leaves the selected row without its > while the keyboard is
	// elsewhere (a picker's filter). The row still takes the focus, so the
	// body keeps its scroll.
	unmarked bool
}

func newPanelBuilder() *panelBuilder { return &panelBuilder{heading: -1} }

func (b *panelBuilder) panel() slashPanel {
	return slashPanel{head: b.head, body: b.body, side: b.side, tail: b.tail, focusStart: b.focusStart, focusEnd: b.focusEnd, hint: b.hintText, hits: b.hits}
}

// hit marks a clickable region on the body row just added: the columns
// [col, col+width) of that row fire the action. A hit with no width or no
// action is nothing, and is dropped.
func (b *panelBuilder) hit(col, width int, action string) {
	if width <= 0 || strings.TrimSpace(action) == "" || len(b.body) == 0 {
		return
	}
	b.hits = append(b.hits, panelHit{line: len(b.body) - 1, col: col, width: width, action: action})
}

// tailLine adds a row to the panel's fixed tail region.
func (b *panelBuilder) tailLine(line panelLine) { b.tail = append(b.tail, line) }

// tailSelectable adds one cursor-addressable row to the tail region, marking
// it with the panel's cursor when it is the selected one: the tail never
// scrolls, so it needs no focus.
func (b *panelBuilder) tailSelectable(selected bool, text string) {
	margin := panelIndent
	if selected {
		margin = panelCursor
	}
	b.tailLine(panelLine{lead: margin, text: text})
}

// tailHit marks a clickable region on the tail row just added: the columns
// [col, col+width) of that row fire the action.
func (b *panelBuilder) tailHit(col, width int, action string) {
	if width <= 0 || strings.TrimSpace(action) == "" || len(b.tail) == 0 {
		return
	}
	b.hits = append(b.hits, panelHit{line: len(b.body) + len(b.tail) - 1, col: col, width: width, action: action})
}

// title adds a row to the pinned head.
func (b *panelBuilder) title(text string) {
	b.head = append(b.head, panelLine{lead: panelIndent, text: text, style: &panelTitleStyle})
}

// subtitle adds a plain row to the pinned head, under the title.
func (b *panelBuilder) subtitle(text string) {
	b.head = append(b.head, panelLine{lead: panelIndent, text: text})
}

// text adds styled body text wrapped under prefix.
func (b *panelBuilder) text(prefix, text string, style *lipgloss.Style) {
	b.body = append(b.body, panelLine{lead: prefix, text: text, style: style})
}

// prelaid adds a body row whose text is already laid out in columns and cut to
// the panel's width, so the layout must neither fold it nor collapse its runs of
// spaces (panelLine.prelaid).
func (b *panelBuilder) prelaid(prefix, text string) {
	b.body = append(b.body, panelLine{lead: prefix, text: text, prelaid: true})
}

// sidePrelaid adds a prelaid row to the panel's fixed right pane, opening it on
// first use (panelSide).
func (b *panelBuilder) sidePrelaid(prefix, text string) {
	if b.side == nil {
		b.side = &panelSide{}
	}
	b.side.lines = append(b.side.lines, panelLine{lead: prefix, text: text, prelaid: true})
}

// sideText adds wrapped styled text to the panel's fixed right pane, opening it
// on first use (panelSide).
func (b *panelBuilder) sideText(prefix, text string, style *lipgloss.Style) {
	if b.side == nil {
		b.side = &panelSide{}
	}
	b.side.lines = append(b.side.lines, panelLine{lead: prefix, text: text, style: style})
}

func (b *panelBuilder) blank() { b.body = append(b.body, panelLine{}) }

// group opens a group of rows under its heading, a blank row before it
// unless it is the first thing in the body.
func (b *panelBuilder) group(heading string) {
	if len(b.body) > 0 {
		b.blank()
	}
	b.heading, b.grouped = len(b.body), 0
	b.text(panelIndent, heading, &panelAccentStyle)
}

// groupRule opens a group the way the /config prototype styles one (plan 329
// D4, .group-label): the heading upper-cased with a rule running from it to
// the panel's right edge, faint so it reads as structure, not content. The
// blank row before a group is the page's own spacing — laid by breathe, so a
// /config page never doubles it (plan 325 D5).
func (b *panelBuilder) groupRule(heading string) {
	b.heading, b.grouped = len(b.body), 0
	b.body = append(b.body, panelLine{lead: panelIndent, text: strings.ToUpper(heading), style: &panelAccentStyle, rule: true})
}

// breathe puts one blank body row before a /config page's next row or group
// (plan 325 D5), so the rows sit airier than the plain pickers' packed list.
// It never doubles a blank that is already there, never cuts a group heading
// from its first row, and adds nothing at the body's start: the layout itself
// sets the head off the body with one blank line.
func (b *panelBuilder) breathe() {
	if len(b.body) == 0 {
		return
	}
	if len(b.body)-1 == b.heading {
		return
	}
	if line := b.body[len(b.body)-1]; line.text == "" && line.col == "" && len(line.chips) == 0 && line.mark == "" {
		return
	}
	b.blank()
}

// wrapPanelWords folds text at spaces to width display cells; only a token
// wider than the whole width (a long path, an id) is broken inside itself.
// Styled spans may cross a fold: the renderer makes every row self-contained.
func wrapPanelWords(text string, width int) []string {
	var lines []string
	cur, curW := "", 0
	for _, word := range strings.Split(text, " ") {
		if word == "" {
			continue
		}
		w := displayLineWidth(word)
		if w > width {
			if cur != "" {
				lines = append(lines, cur)
			}
			chunks := wrapCardLine(word, width)
			lines = append(lines, chunks[:len(chunks)-1]...)
			cur, curW = chunks[len(chunks)-1], displayLineWidth(chunks[len(chunks)-1])
			continue
		}
		switch {
		case cur == "":
			cur, curW = word, w
		case curW+1+w <= width:
			cur, curW = cur+" "+word, curW+1+w
		default:
			lines = append(lines, cur)
			cur, curW = word, w
		}
	}
	if cur != "" || len(lines) == 0 {
		lines = append(lines, cur)
	}
	return lines
}

// hint is the panel's footer line. Footer copy is lowercase everywhere
// (owner 2026-11-22) — keys, verbs and the action labels — so the one place
// a footer is stored lowercases it, rather than every caller restating the
// convention.
func (b *panelBuilder) hint(text string) { b.hintText = strings.ToLower(text) }

// panelChrome is the /config panel's own header: the tab bar every page of the
// panel carries, however deep the page sits (plan 350; the prototype draws the
// tabs above every view). The pages below it carry no title and no subtitle of
// their own — owner 2026-11-18 and 2026-11-21, the prototype's heading() and
// breadcrumb() are empty — so the tab bar is the whole header.
type panelChrome struct {
	// Labels are the tabs' full labels, in the bar's order, and Short the label
	// a narrow terminal takes for each of them: three short words are all 88
	// columns hold (prototype .terminal.narrow .tab).
	Labels []string
	Short  []string
	// Counts are the rows each tab holds, drawn beside its label. A narrow
	// terminal drops them, as the prototype does; nil draws none at any width.
	Counts []int
	// Active is the index of the tab shown.
	Active int
}

// chips lays the tab bar out twice: the full labels with their counts, and the
// short labels alone for a narrow terminal.
func (c *panelChrome) chips() (wide, narrow []string) {
	wide = make([]string, len(c.Labels))
	narrow = make([]string, len(c.Labels))
	for i, label := range c.Labels {
		text := label
		if i < len(c.Counts) {
			text = label + " " + strconv.Itoa(c.Counts[i])
		}
		short := label
		if i < len(c.Short) && c.Short[i] != "" {
			short = c.Short[i]
		}
		if i == c.Active {
			text, short = panelTabStyle.Render(text), panelTabStyle.Render(short)
		}
		wide[i], narrow[i] = text, short
	}
	return wide, narrow
}

// chrome adds the panel's tab bar to the pinned head, one pre-styled chip per
// tab (plan 350).
func (b *panelBuilder) chrome(c *panelChrome) {
	if c == nil || len(c.Labels) == 0 {
		return
	}
	wide, narrow := c.chips()
	b.head = append(b.head, panelLine{lead: panelIndent, chips: wide, chipsNarrow: narrow})
}

// facts renders "Label: value" rows with the values aligned in one column; a
// long value wraps inside that column, never across the panel edge.
func (b *panelBuilder) facts(facts []turn.StatusFact, styled map[string]string) {
	labelWidth := 0
	for _, f := range facts {
		labelWidth = maxInt(labelWidth, displayLineWidth(f.Label)+1)
	}
	for _, f := range facts {
		label := panelAccentStyle.Render(f.Label + ":")
		prefix := panelIndent + label + strings.Repeat(" ", labelWidth-displayLineWidth(f.Label)-1+2)
		value := f.Value
		if v, ok := styled[f.Label]; ok {
			value = v
		}
		b.text(prefix, value, nil)
	}
}

// selectableBlock adds one row of the /config overview (plan 350, the
// prototype's .item.overview): the title in the panel's strong style with the
// row's value and status at the right edge of that line, and the summary on the
// line under it in the quiet style, so a section reads as a block of two lines
// rather than one crowded one. The cursor covers both lines: a block brought
// into view is never half off screen.
func (b *panelBuilder) selectableBlock(selected bool, title, description, value, status string) {
	margin := panelIndent
	if selected {
		b.focusStart, b.focusEnd = len(b.body), len(b.body)+1
		if b.heading >= 0 && b.grouped == 0 {
			b.focusStart = b.heading
		}
		if !b.unmarked {
			margin = panelCursor
		}
	}
	b.body = append(b.body, panelLine{
		lead: margin, col: panelTitleStyle.Render(title), colWidth: displayLineWidth(title),
		value: value, status: status,
	})
	if description != "" {
		b.body = append(b.body, panelLine{lead: panelIndent, text: description, style: &panelHintStyle})
		b.focusEnd = len(b.body)
	}
	b.grouped++
}

// selectable adds one cursor-addressable row, marking it and making it the
// focus when it is the selected one. lead follows the marker's margin: a check
// box, a name column. The first row of a group takes the group's heading into
// its focus, so bringing it into view never leaves the heading out.
func (b *panelBuilder) selectable(selected bool, lead, text string) {
	b.addSelectable(selected, panelLine{lead: lead, text: text})
}

// addSelectable puts the marker's margin before line's lead, making the line
// the focus when it is the selected one. The first row of a group takes the
// group's heading into its focus, so bringing it into view never leaves the
// heading out.
func (b *panelBuilder) addSelectable(selected bool, line panelLine) {
	margin := panelIndent
	if selected {
		b.focusStart, b.focusEnd = len(b.body), len(b.body)+1
		if b.heading >= 0 && b.grouped == 0 {
			b.focusStart = b.heading
		}
		if !b.unmarked {
			margin = panelCursor
		}
	}
	line.lead = margin + line.lead
	b.body = append(b.body, line)
	b.grouped++
}

func buildStatusPanel(b *panelBuilder, panel *uiPanel) {
	rep := panel.status
	tabs := []string{"Status", "Usage"}
	var tabLine strings.Builder
	tabLine.WriteString(panelIndent)
	for i, tab := range tabs {
		if i > 0 {
			tabLine.WriteString("   ")
		}
		if i == panel.tab {
			tabLine.WriteString(panelTabStyle.Render(tab))
		} else {
			tabLine.WriteString(tab)
		}
	}
	if rep.Side {
		tabLine.WriteString("   " + panelAccentStyle.Render("side conversation"))
	}
	b.head = append(b.head, panelLine{lead: tabLine.String()})
	if panel.tab == 0 {
		b.facts(turn.StatusFacts(*rep), map[string]string{"MCP servers": panelMCPCounts(rep.MCP)})
	} else if usage := turn.UsageFacts(*rep); len(usage) > 0 {
		b.facts(usage, nil)
	} else {
		b.text(panelIndent, "No usage recorded yet — it appears after the first turn", nil)
	}
	b.hint("Esc to close Tab to switch PgUp/PgDn to scroll")
}

// buildShortcutPanel is the /shortcut list: one tab per group, the chrome
// bar the /config pages use, and the group's rows in two columns — the
// padded key in lead (wrapPanelWords collapses spaces in text), the
// description in text. No title: the bar is the head, as on /config.
func buildShortcutPanel(b *panelBuilder, panel *uiPanel) {
	tab := panel.tab
	if tab < 0 || tab >= len(shortcutGroups) {
		tab = 0
	}
	labels := make([]string, len(shortcutGroups))
	short := make([]string, len(shortcutGroups))
	counts := make([]int, len(shortcutGroups))
	for i, g := range shortcutGroups {
		labels[i], short[i], counts[i] = g.title, g.short, len(g.rows)
	}
	b.chrome(&panelChrome{Labels: labels, Short: short, Counts: counts, Active: tab})
	for _, row := range shortcutGroups[tab].rows {
		lead := panelIndent + row[0] + strings.Repeat(" ", shortcutKeyColumn-displayLineWidth(row[0])+2)
		b.body = append(b.body, panelLine{lead: lead, text: row[1]})
	}
	b.hint("Esc to close Tab to switch PgUp/PgDn to scroll")
}

// panelMCPCounts is the /status MCP row with each count in its state's colour.
func panelMCPCounts(l turn.MCPCountLine) string {
	parts := make([]string, 0, 8)
	add := func(n int, label string, style *lipgloss.Style) {
		if n <= 0 {
			return
		}
		text := fmt.Sprintf("%d %s", n, label)
		if style != nil {
			text = style.Render(text)
		}
		parts = append(parts, text)
	}
	add(l.Connected, "connected", &panelOKStyle)
	add(l.Connecting, "connecting", nil)
	add(l.Failed, "failed", &panelFailStyle)
	add(l.NeedsAuth, "needs authentication", &panelWarnStyle)
	add(l.Idle, "idle", nil)
	add(l.Skipped, "skipped", nil)
	add(l.Disabled, "disabled", nil)
	add(l.Unknown, "unknown", nil)
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ") + " /mcp"
}

func buildMCPPanel(b *panelBuilder, panel *uiPanel, spinner string) {
	switch panel.page {
	case "detail":
		buildMCPDetail(b, panel, spinner)
	case "tools":
		buildMCPTools(b, panel)
	case "tool":
		buildMCPTool(b, panel)
	case "resources":
		buildMCPResources(b, panel)
	default:
		buildMCPList(b, panel, spinner)
	}
}

// mcpStatusText is one server's state with its glyph coloured by meaning.
func mcpStatusText(e turn.MCPServerEntry, spinner string) string {
	label := turn.MCPServerStatusLabel(e)
	if e.Status == turn.MCPStatusConnecting {
		return panelGlyphStyle.Render(spinner) + " " + label
	}
	glyph, rest, found := strings.Cut(label, " ")
	if !found {
		return label
	}
	switch e.Status {
	case turn.MCPStatusConnected:
		return panelOKStyle.Render(glyph) + " " + rest
	case turn.MCPStatusFailed:
		return panelFailStyle.Render(glyph) + " " + rest
	case turn.MCPStatusNeedsAuth:
		return panelWarnStyle.Render(glyph) + " " + rest
	case turn.MCPStatusIdle, turn.MCPStatusSkipped, turn.MCPStatusDisabled:
		return panelGlyphStyle.Render(glyph) + " " + rest
	default:
		return label
	}
}

func groupTitle(group turn.MCPScopeGroup) string {
	if group.Source == "" {
		return group.Label
	}
	return group.Label + " (" + group.Source + ")"
}

func buildMCPList(b *panelBuilder, panel *uiPanel, spinner string) {
	inv := panel.inv
	b.title("Manage MCP servers")
	if inv.Total == 0 {
		b.subtitle("No MCP servers configured")
		if inv.GlobalSource != "" {
			b.text(panelIndent, "Global servers live in "+inv.GlobalSource, nil)
		}
		if inv.ProjectSource != "" {
			b.text(panelIndent, "Project servers live in "+inv.ProjectSource, nil)
		}
	} else {
		b.subtitle(turnCountNoun(inv.Total, "server"))
	}
	row := 0
	for _, group := range inv.Groups {
		b.group(groupTitle(group))
		for _, e := range group.Entries {
			b.selectable(row == panel.cursor, "", e.Name+" "+mcpStatusText(e, spinner))
			row++
		}
	}
	notes := make([]string, 0, 4)
	for _, note := range inv.NotInEffect {
		notes = append(notes, "Not in effect: "+note)
	}
	if len(inv.OverriddenGlobal) > 0 {
		notes = append(notes, "Global entries this project overrides: "+strings.Join(inv.OverriddenGlobal, ", "))
	}
	if inv.PendingChanges {
		notes = append(notes, "MCP config changes on disk take effect in a new session")
	}
	if inv.DisableStoreError != "" {
		notes = append(notes, "Disable store: "+inv.DisableStoreError)
	}
	if inv.ForeignConfig != "" {
		notes = append(notes, "Another agent's MCP config is here ("+inv.ForeignConfig+"); /migrate can import it")
	}
	if inv.LogsDir != "" {
		notes = append(notes, "Logs: "+inv.LogsDir)
	}
	if len(notes) > 0 {
		if len(b.body) > 0 {
			b.blank()
		}
		for _, note := range notes {
			b.text(panelIndent, note, nil)
		}
	}
	if inv.Total == 0 {
		b.hint("Esc to close")
		return
	}
	b.hint("↑/↓ to navigate Enter to open Esc to close")
}

func buildMCPDetail(b *panelBuilder, panel *uiPanel, spinner string) {
	entry := panel.inv.Entry(panel.server)
	if entry == nil {
		b.text(panelIndent, panel.server+" is no longer in this session's MCP list", nil)
		b.hint("Esc to go back")
		return
	}
	b.title(entry.Name + " MCP server")
	var facts []turn.StatusFact
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			facts = append(facts, turn.StatusFact{Label: label, Value: value})
		}
	}
	add("Status", turn.MCPServerStatusLabel(*entry))
	add("Scope", strings.TrimSuffix(entry.Scope+" "+entry.Source, " "))
	add("Transport", entry.Transport)
	add("Command", entry.Command)
	add("URL", entry.URL)
	if len(entry.EnvKeys) > 0 {
		add("Env", strings.Join(entry.EnvKeys, ", ")+" (values hidden)")
	}
	if len(entry.HeaderKeys) > 0 {
		add("Headers", strings.Join(entry.HeaderKeys, ", ")+" (values hidden)")
	}
	add("Auth", entry.Auth)
	if entry.Status == turn.MCPStatusFailed {
		add("Error", entry.Error)
	}
	if entry.Required {
		add("Required", "yes — required by config, so it cannot be disabled")
	}
	b.facts(facts, map[string]string{"Status": mcpStatusText(*entry, spinner)})
	if flow := panel.auth[entry.Name]; flow != nil {
		b.blank()
		switch {
		case flow.result != "":
			b.text(panelIndent, flow.result, nil)
		case flow.url != "":
			b.text(panelIndent, "Open this URL to authenticate, then finish in the browser:", nil)
			b.text(panelIndent, flow.url, nil)
		default:
			b.text(panelIndent, "Starting authentication…", nil)
		}
	}
	if notice := panel.notice[entry.Name]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	rows := panelSelectableRows(panel)
	if len(rows) > 0 {
		b.blank()
		for i, row := range rows {
			b.selectable(i == panel.cursor, "", row.label)
		}
		b.hint("↑/↓ to navigate Enter to confirm Esc to go back")
		return
	}
	b.hint("Esc to go back")
}

func buildMCPTools(b *panelBuilder, panel *uiPanel) {
	entry := panel.inv.Entry(panel.server)
	b.title(panel.server + " tools")
	if entry == nil || len(entry.Tools) == 0 {
		b.text(panelIndent, "No tools from this server in this session", nil)
		b.hint("Esc to go back")
		return
	}
	b.subtitle(turnCountNoun(len(entry.Tools), "tool") + " exposed to the model this session")
	for i, t := range entry.Tools {
		b.selectable(i == panel.cursor, "", t.Name)
	}
	b.hint("↑/↓ to navigate Enter for details Esc to go back")
}

func buildMCPTool(b *panelBuilder, panel *uiPanel) {
	b.title(panel.server + " " + panel.tool)
	var tool *turn.MCPToolSummary
	if entry := panel.inv.Entry(panel.server); entry != nil {
		for i := range entry.Tools {
			if entry.Tools[i].Name == panel.tool {
				tool = &entry.Tools[i]
				break
			}
		}
	}
	if tool == nil {
		b.text(panelIndent, panel.tool+" is no longer in this session's tool table", nil)
		b.hint("Esc to go back")
		return
	}
	if tool.Description != "" {
		for _, line := range strings.Split(tool.Description, "\n") {
			b.text(panelIndent, line, nil)
		}
		b.blank()
	}
	if len(tool.Params) == 0 {
		b.text(panelIndent, "No parameters", nil)
	} else {
		b.text(panelIndent, "Parameters", &panelAccentStyle)
		renderPanelParams(b, tool.Params, 0)
	}
	b.hint("PgUp/PgDn to scroll Esc to go back")
}

// renderPanelParams draws the parameter table: one row per parameter — name,
// type, required, enum values, default — with its description beneath it and
// nested object properties indented under their parent.
func renderPanelParams(b *panelBuilder, params []turn.MCPToolParam, depth int) {
	indent := panelIndent + strings.Repeat("  ", depth)
	for _, p := range params {
		facts := make([]string, 0, 4)
		if p.Type != "" {
			facts = append(facts, p.Type)
		}
		if p.Required {
			facts = append(facts, panelWarnStyle.Render("required"))
		}
		if len(p.Enum) > 0 {
			facts = append(facts, "one of "+strings.Join(p.Enum, " | "))
		}
		if p.Default != "" {
			facts = append(facts, "default "+p.Default)
		}
		row := panelAccentStyle.Render(p.Name)
		if len(facts) > 0 {
			row += "  " + strings.Join(facts, " ")
		}
		b.text(indent, row, nil)
		if p.Description != "" {
			for _, line := range strings.Split(p.Description, "\n") {
				b.text(indent+"  ", line, nil)
			}
		}
		if len(p.Children) > 0 {
			renderPanelParams(b, p.Children, depth+1)
		}
	}
}

func buildMCPResources(b *panelBuilder, panel *uiPanel) {
	b.title(panel.server + " resources")
	res := panel.resources[panel.server]
	switch {
	case res == nil || res.loading:
		b.text(panelIndent, "Loading resources…", nil)
	case res.err != "":
		b.text(panelIndent, panelFailStyle.Render("✗")+" "+res.err, nil)
	case len(res.items) == 0:
		b.text(panelIndent, "This server advertises no resources", nil)
	default:
		for _, item := range res.items {
			name := firstNonEmpty(item.Name, item.URI)
			b.text(panelIndent, panelAccentStyle.Render(name), nil)
			if item.URI != "" && item.URI != name {
				b.text(panelIndent+"  ", item.URI, nil)
			}
		}
	}
	b.hint("PgUp/PgDn to scroll Esc to go back")
}

// turnCountNoun renders "1 server" / "3 servers".
func turnCountNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func buildLSPPanel(b *panelBuilder, panel *uiPanel, spinner string) {
	switch panel.page {
	case "detail":
		buildLSPDetail(b, panel, spinner)
	default:
		buildLSPList(b, panel, spinner)
	}
}

// lspStateText is one server's state with its glyph coloured by meaning, the
// same writing mcpStatusText uses for MCP servers.
func lspStateText(s event.LSPServerStatus, spinner string) string {
	label := turn.LSPServerStateLabel(s)
	switch {
	case s.Installing, s.State == event.LSPStateStarting, s.State == event.LSPStateIndexing:
		return panelGlyphStyle.Render(spinner) + " " + label
	}
	glyph, rest, found := strings.Cut(label, " ")
	if !found {
		return label
	}
	switch glyph {
	case "✓":
		return panelOKStyle.Render(glyph) + " " + rest
	case "✗":
		return panelFailStyle.Render(glyph) + " " + rest
	case "△":
		return panelWarnStyle.Render(glyph) + " " + rest
	default:
		return panelGlyphStyle.Render(glyph) + " " + rest
	}
}

// lspProjectSubtitle is the /lsp list's one-line answer to "where am I":
// nothing starts without a project, an untrusted project, the feature switch,
// or the project and its enabled count.
func lspProjectSubtitle(snap event.LSPSnapshot) string {
	switch {
	case snap.ProjectRoot == "":
		return "No project: language servers start only in trusted projects"
	case !snap.Trusted:
		return snap.ProjectRoot + " not trusted, servers do not start here"
	case !snap.FeatureEnabled:
		return "Turned off by features.lsp"
	default:
		enabled := 0
		for _, s := range snap.Servers {
			if s.Enabled {
				enabled++
			}
		}
		// "enabled" is an adjective here (spec: "{n} enabled"), so unlike
		// turnCountNoun's real nouns it never takes a plural s.
		return snap.ProjectRoot + " " + strconv.Itoa(enabled) + " enabled"
	}
}

func buildLSPList(b *panelBuilder, panel *uiPanel, spinner string) {
	snap := panel.lsp
	b.title("Language servers")
	b.subtitle(lspProjectSubtitle(*snap))
	row := 0
	group := func(heading string, wantEnabled bool) {
		first := true
		for _, s := range snap.Servers {
			if s.Enabled != wantEnabled {
				continue
			}
			if first {
				b.group(heading)
				first = false
			}
			b.selectable(row == panel.cursor, "", s.ID+" "+lspStateText(s, spinner))
			row++
		}
	}
	group("Enabled", true)
	group("Available", false)
	if snap.RecommendationsDisabled {
		b.group("Recommendations")
		b.selectable(row == panel.cursor, "", "Turn recommendations back on")
		row++
	}
	if len(b.body) > 0 {
		b.blank()
	}
	b.text(panelIndent, "Servers run on this machine, only in trusted projects.", nil)
	for _, note := range snap.ProjectNotes {
		b.text(panelIndent, "Project file: "+note, nil)
	}
	if snap.RecommendationsDisabled {
		b.text(panelIndent, "Recommendations are off ("+snap.RecommendationsDisabledReason+").", nil)
	}
	if notice := panel.notice[""]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	rows := panelSelectableRows(panel)
	if len(rows) == 0 {
		b.hint("Esc to close")
		return
	}
	b.hint("↑/↓ to navigate Enter to open Esc to close")
}

func buildLSPDetail(b *panelBuilder, panel *uiPanel, spinner string) {
	s := lspPanelServer(panel)
	if s == nil {
		b.text(panelIndent, panel.server+" is no longer in this project's language server list", nil)
		b.hint("Esc to go back")
		return
	}
	b.title(s.ID + " language server")
	var facts []turn.StatusFact
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			facts = append(facts, turn.StatusFact{Label: label, Value: value})
		}
	}
	add("State", turn.LSPServerStateLabel(*s))
	add("Languages", strings.Join(s.Languages, ", "))
	add("Scope", s.Scope)
	add("Command", s.Command)
	if s.BinaryPath != "" {
		add("Binary", strings.TrimSuffix(s.BinaryPath+" "+s.Version, " "))
	}
	add("Roots", strings.Join(s.Roots, ", "))
	if len(s.PIDs) > 0 {
		pids := make([]string, 0, len(s.PIDs))
		for _, pid := range s.PIDs {
			pids = append(pids, strconv.Itoa(pid))
		}
		add("Processes", strings.Join(pids, ", "))
	}
	if s.OpenDocuments > 0 {
		add("Open files", strconv.Itoa(s.OpenDocuments))
	}
	if s.Errors > 0 || s.Warnings > 0 {
		var problems []string
		if s.Errors > 0 {
			problems = append(problems, turnCountNoun(s.Errors, "error"))
		}
		if s.Warnings > 0 {
			problems = append(problems, turnCountNoun(s.Warnings, "warning"))
		}
		add("Problems", strings.Join(problems, ", "))
	}
	add("Last error", s.LastError)
	add("Log", s.LogPath)
	add("Writes into project", strings.Join(s.ProjectWrites, ", "))
	add("Note", s.Note)
	b.facts(facts, map[string]string{"State": lspStateText(*s, spinner)})
	if notice := panel.notice[s.ID]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	if s.Installing || s.InstallError != "" {
		b.blank()
		b.text(panelIndent, "Install output", &panelAccentStyle)
		if s.InstallError != "" {
			b.text(panelIndent, firstLine(s.InstallError), nil)
		}
		for _, line := range s.InstallLog {
			b.text(panelIndent, line, nil)
		}
	}
	rows := panelSelectableRows(panel)
	if len(rows) > 0 {
		b.blank()
		for i, row := range rows {
			b.selectable(i == panel.cursor, "", row.label)
		}
		b.hint("↑/↓ to navigate Enter to run Esc to go back")
		return
	}
	b.hint("Esc to go back")
}

// firstLine is a multi-line error's first line, the one a reader scans first.
func firstLine(text string) string {
	if line, _, found := strings.Cut(text, "\n"); found {
		return line
	}
	return text
}

// buildProcessesPanel is the /processes panel (plan 520): what is running in
// this harness process, one process's detail and its bounded log, and the
// confirm page a stop goes through. Its rows are the engine's snapshot — the
// panel removes nothing it was not told ended.
func buildProcessesPanel(b *panelBuilder, panel *uiPanel) {
	switch panel.page {
	case "detail":
		buildProcessDetail(b, panel)
	case "log":
		buildProcessLog(b, panel)
	case "confirm":
		buildProcessConfirm(b, panel)
	default:
		buildProcessList(b, panel)
	}
}

// processPanelStarted is when the process started, in the terminal's own
// clock: the engine hands the start as Unix milliseconds.
func processPanelStarted(info tool.ProcessInfo) string {
	if info.StartedAtMS <= 0 {
		return "—"
	}
	return time.UnixMilli(info.StartedAtMS).Format("2006-01-02 15:04:05")
}

// processPanelByID is the process the detail and log pages describe, when the
// engine's last snapshot still holds it. A process that ended is gone from the
// snapshot: the pages say so instead of drawing stale numbers.
func processPanelByID(panel *uiPanel) (tool.ProcessInfo, bool) {
	for _, info := range panel.processes {
		if info.ID == panel.processID {
			return info, true
		}
	}
	return tool.ProcessInfo{}, false
}

func buildProcessList(b *panelBuilder, panel *uiPanel) {
	b.title("Background processes")
	if len(panel.processes) == 0 {
		// The empty state is part of the pinned head, not a body row: only the
		// refresh action sits in the option area, so nothing else can read as
		// a second selectable option.
		b.subtitle("No background processes running")
	}
	row := 0
	for _, info := range panel.processes {
		label := fmt.Sprintf("#%d %s  pid %d  %s  %s", info.ID, info.Command, info.PID, processPanelSessionLabel(info), processPanelStarted(info))
		b.selectable(row == panel.cursor, "", label)
		row++
	}
	// The refresh row is always there — even an empty list has one row.
	b.selectable(row == panel.cursor, "", "Refresh the list")
	if notice := panel.notice[""]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	if len(panel.processes) == 0 {
		b.hint("Enter to refresh Esc to close")
		return
	}
	b.hint("↑/↓ to navigate Enter to open Esc to close")
}

// processPanelSessionLabel is the conversation a process was started from, or
// a dash for one with none stamped.
func processPanelSessionLabel(info tool.ProcessInfo) string {
	if session := strings.TrimSpace(info.SessionID); session != "" {
		return session
	}
	return "—"
}

func buildProcessDetail(b *panelBuilder, panel *uiPanel) {
	info, ok := processPanelByID(panel)
	if !ok {
		b.title(fmt.Sprintf("Process #%d", panel.processID))
		b.text(panelIndent, "This process is no longer running.", nil)
		if notice := panel.notice[""]; notice != "" {
			b.blank()
			b.text(panelIndent, notice, nil)
		}
		b.hint("Esc to go back")
		return
	}
	b.title(fmt.Sprintf("Process #%d", info.ID))
	var facts []turn.StatusFact
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			facts = append(facts, turn.StatusFact{Label: label, Value: value})
		}
	}
	add("Command", info.Command)
	add("PID", strconv.Itoa(info.PID))
	add("Session", info.SessionID)
	add("Work dir", info.WorkDir)
	add("Started", processPanelStarted(info))
	add("Log", info.LogPath)
	add("Log size", humanBytesLabel(int(info.LogBytes)))
	add("Stop reason", info.KillReason)
	b.facts(facts, nil)
	if notice := panel.notice[""]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	rows := processPanelRows(panel)
	if len(rows) > 0 {
		b.blank()
		for i, row := range rows {
			b.selectable(i == panel.cursor, "", row.label)
		}
		b.hint("↑/↓ to navigate Enter to run Esc to go back")
		return
	}
	b.hint("Esc to go back")
}

func buildProcessConfirm(b *panelBuilder, panel *uiPanel) {
	info, ok := processPanelByID(panel)
	command := "the process"
	if ok {
		command = fmt.Sprintf("#%d (%s)", info.ID, info.Command)
	}
	b.title(fmt.Sprintf("Stop process #%d", panel.processID))
	b.text(panelIndent, fmt.Sprintf("Stop %s and its whole process group?", command), nil)
	b.blank()
	b.text(panelIndent, "A stop ends it now and wakes no conversation; it leaves the list once the engine says it ended.", nil)
	b.blank()
	for i, row := range processPanelRows(panel) {
		b.selectable(i == panel.cursor, "", row.label)
	}
	b.hint("↑/↓ to navigate Enter to run Esc to go back")
}

func buildProcessLog(b *panelBuilder, panel *uiPanel) {
	b.title(fmt.Sprintf("Log of process #%d", panel.processID))
	view := panel.processLog
	if view == nil {
		b.text(panelIndent, "No log has been read yet.", nil)
		if notice := panel.notice[""]; notice != "" {
			b.blank()
			b.text(panelIndent, notice, nil)
		}
		b.hint("↑/↓ to navigate Enter to refresh Esc to go back")
		return
	}
	state := "exited"
	if view.Running {
		state = "running"
	}
	b.subtitle(fmt.Sprintf("%s  %s  %s  %d lines", strings.TrimSpace(view.Command), state, humanBytesLabel(int(view.Bytes)), view.Lines))
	if view.Truncated {
		b.text(panelIndent, fmt.Sprintf("Showing the last %d lines of the bounded tail; the whole log is at %s", view.Lines, view.LogPath), nil)
	}
	if view.Tail == "" {
		b.text(panelIndent, "(no output yet)", nil)
	}
	for _, line := range strings.Split(strings.TrimSuffix(view.Tail, "\n"), "\n") {
		if view.Tail == "" {
			break
		}
		b.text(panelIndent, line, nil)
	}
	if notice := panel.notice[""]; notice != "" {
		b.blank()
		b.text(panelIndent, notice, nil)
	}
	b.blank()
	for i, row := range processPanelRows(panel) {
		b.selectable(i == panel.cursor, "", row.label)
	}
	b.hint("↑/↓ to navigate Enter to refresh Esc to go back")
}
