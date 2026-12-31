package tui

// recall_panel_test.go pins the read-only memory recall overlay and its
// footer entry (plan 585): the entry's geometry and click, the overlay's list,
// detail and fallback layouts, the hints, the keyboard and mouse routing, and
// the fact that nothing in the overlay manages memory.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"
)

// recallTestFixture is one session tree's recall view: four recalled memories
// (two brought in, two looked up), two of them cited — one with two citation
// records, one whose cited range could not be vouched for.
func recallTestFixture() *memory.MemoryRecall {
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{
			{
				ID: "r1", Scope: memory.RecallScopeProject, Path: "memory_summary.md",
				Kind: memory.RecallKindSummary, Source: memory.RecallSourceInjected, Tokens: 742,
				FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:41:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
				Excerpt:   "## atlas-billing",
				Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
					{Number: 1, Text: "## atlas-billing"},
					{Number: 2, Text: "- Every inbound webhook handler checks the tenant-scoped dedupe table."},
					{Number: 3, Text: "- Retry policy: 3 attempts with exponential backoff."},
					{Number: 4, Text: "- Prefer small, root-cause patches."},
				}},
			},
			{
				ID: "r2", Scope: memory.RecallScopeProject,
				Path: "extensions/ad_hoc/notes/2026-11-04T08-12-09-replay-safe-webhooks.md",
				Kind: memory.RecallKindNote, Source: memory.RecallSourceInjected, Tokens: 184,
				FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:41:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
				Excerpt:   "Write the dedupe row in the same transaction as the ledger entry.",
			},
			{
				ID: "r3", Scope: memory.RecallScopeGlobal, Path: "MEMORY.md",
				Kind: memory.RecallKindFile, Source: memory.RecallSourceSearch, Tokens: 316,
				FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:49:00Z", SessionID: "s-sub", Agent: memory.RecallAgentSubagent},
				Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
					{Number: 1, Text: "# Billing memory"},
					{Number: 2, Text: "## Retry policy"},
					{Number: 3, Text: "- Signature failures are terminal."},
				}},
			},
			{
				ID: "r4", Scope: memory.RecallScopeProject,
				Path: "rollout_summaries/2026-11-03T16-40-22-CHK9-retry-backoff-test.md",
				Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 428,
				FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:52:00Z", SessionID: "s-sub", Agent: memory.RecallAgentSubagent},
				Excerpt:   "Outcome: partial\n- Retry matrix covered 408 and 429.",
			},
		},
		Cited: []memory.CitationRecord{
			{
				RecalledID: "r1", Path: "memory_summary.md", LineStart: 2, LineEnd: 2,
				Note: "Used the tenant-scoped dedupe rule.", At: "2026-12-27T09:58:00Z",
				SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
				Window: &memory.CitationWindow{StartLine: 2, EndLine: 2, Lines: []memory.RecallSnapshotLine{
					{Number: 2, Text: "- Every inbound webhook handler checks the tenant-scoped dedupe table."},
				}},
			},
			{
				RecalledID: "r1", Path: "memory_summary.md", LineStart: 3, LineEnd: 3,
				Note: "Kept the retry policy as written.", At: "2026-12-27T10:02:00Z",
				SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
				Window: &memory.CitationWindow{StartLine: 3, EndLine: 3, Lines: []memory.RecallSnapshotLine{
					{Number: 3, Text: "- Retry policy: 3 attempts with exponential backoff."},
				}},
			},
			{
				RecalledID: "r3", Path: "MEMORY.md", LineStart: 12, LineEnd: 18,
				Note: "Confirmed the retry budget.", At: "2026-12-27T10:04:00Z",
				SessionID: "s-sub", Agent: memory.RecallAgentSubagent, Available: false,
				UnavailableReason: "cited range falls outside the lines this session was shown",
			},
		},
		Counts: memory.RecallCounts{Recalled: 4, Cited: 2, CitedPercent: 50},
		Sessions: []memory.SessionRef{
			{ID: "s-main", Role: memory.RecallRoleMain},
			{ID: "s-sub", Role: memory.RecallRoleSubagent, Name: "verification"},
		},
	}
}

// recallPanelFor builds the overlay over a recall view, at the list or on one
// entry's detail.
func recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel {
	state := newMemoryRecallPanelState(recall)
	state.detail = detail
	return &uiPanel{kind: memoryRecallPanelKind, top: true, memoryRecall: state}
}

// recallPanelLayout lays the overlay out whole at width, keeping the styling so
// a test can see what is drawn in the accent colour.
func recallPanelLayout(t *testing.T, panel *uiPanel, width int) panelLayout {
	t.Helper()
	p := buildUIPanel(panel, "", width)
	return p.layout(width, 0, 0, false)
}

// recallPlainLines is the layout with its styling removed: what the reader
// reads.
func recallPlainLines(layout panelLayout) []string {
	out := make([]string, len(layout.lines))
	for i, line := range layout.lines {
		out[i] = stripANSI(line)
	}
	return out
}

// lastField is the last whitespace-separated word of a plain line: a row's
// trailing kind or mark.
func lastField(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// lineWith returns the first plain line containing want, or "".
func lineWith(lines []string, want string) string {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return line
		}
	}
	return ""
}

// memoryRecallFooterScreen is a viewport renderer whose footer carries the
// read-only memories entry: two cited of four recalled, one other agent in the
// tree.
func memoryRecallFooterScreen(t *testing.T, width, height int) *Renderer {
	t.Helper()
	r := newPlanDrawerScreen(t, width, height)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash", ReasoningEffort: "max"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 75, ContextWindow: 1_000_000})
	r.SetMemoryRecallCounts(2, 4)
	r.SetPeerCount(1)
	repaintPeerPanelScreen(r)
	return r
}

// TestMemoryRecallFooterEntryIsDrawnWithItsCounts pins the footer entry: the
// counts as `memories M/N`, on the footer row, after the effort and before the
// ⇄ peer count, and the hit zone is exactly the token that was drawn.
func TestMemoryRecallFooterEntryIsDrawnWithItsCounts(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	span := r.vpMemoriesSpan
	if span.row < r.vpBodyHeight {
		t.Fatalf("the memories entry is on row %d, inside the %d-row transcript", span.row, r.vpBodyHeight)
	}
	if got, want := memoryRecallSpanCells(r.vpPainted[span.row], span), "memories 2/4"; got != want {
		t.Fatalf("the entry covers %q, want %q: %q", got, want, r.vpPainted[span.row])
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.startCol); got != "m" {
		t.Fatalf("the entry starts on %q, not the m of memories: %q", got, r.vpPainted[span.row])
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.endCol); got != " " {
		t.Fatalf("the entry runs into %q past the token: %q", got, r.vpPainted[span.row])
	}
	footer := stripANSI(r.composerFooterText(120))
	model, memories, peers := strings.Index(footer, "deepseek-v4.1-flash"), strings.Index(footer, "memories 2/4"), strings.Index(footer, "⇄ 1")
	if !(model < memories && memories < peers) {
		t.Fatalf("footer = %q, want the memories count after the model and before the ⇄ count", footer)
	}
}

// memoryRecallSpanCells reads the cells a footer span covers off the painted
// row, the way the reader sees them.
func memoryRecallSpanCells(row string, span screenSpan) string {
	var b strings.Builder
	for col := span.startCol; col < span.endCol; col++ {
		b.WriteString(drawnCellAt(row, col))
	}
	return b.String()
}

// TestMemoryRecallFooterHiddenWhenNothingRecalled pins the empty case: nothing
// recalled draws no entry at all, a claimed count with zero recalled anyone is
// dropped, nothing cited with memories recalled is still an entry, and a
// subagent's view has no entry of its own.
func TestMemoryRecallFooterHiddenWhenNothingRecalled(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetMemoryRecallCounts(0, 0)
	repaintPeerPanelScreen(r)
	if r.vpMemoriesSpan.row >= 0 {
		t.Fatalf("nothing recalled registered an entry at %+v", r.vpMemoriesSpan)
	}
	if footer := stripANSI(r.composerFooterText(120)); strings.Contains(footer, "memories") {
		t.Fatalf("footer = %q, want no memories segment", footer)
	}

	// A contradiction is dropped: a cited count without a recalled one is no
	// count at all.
	r.SetMemoryRecallCounts(3, 0)
	repaintPeerPanelScreen(r)
	if r.vpMemoriesSpan.row >= 0 {
		t.Fatalf("a count with nothing recalled registered an entry at %+v", r.vpMemoriesSpan)
	}

	// Nothing cited but memories recalled is the ordinary new session: the
	// entry is there and says 0.
	r.SetMemoryRecallCounts(0, 6)
	repaintPeerPanelScreen(r)
	if r.vpMemoriesSpan.row < 0 {
		t.Fatal("memories recalled with nothing cited registered no entry")
	}
	if got := memoryRecallSpanCells(r.vpPainted[r.vpMemoriesSpan.row], r.vpMemoriesSpan); got != "memories 0/6" {
		t.Fatalf("the entry covers %q, want %q", got, "memories 0/6")
	}

	// A subagent's view is about that subagent, and has no entry.
	r.SetActiveView("agent-1")
	if r.vpMemoriesSpan.row >= 0 {
		t.Fatalf("the subagent view registered an entry at %+v", r.vpMemoriesSpan)
	}
}

// TestMemoryRecallFooterTokenGeometry pins the token reader: the span covers
// `memories M/N` and nothing around it, and a token the width cut is not an
// entry.
func TestMemoryRecallFooterTokenGeometry(t *testing.T) {
	if _, end, ok := footerMemoriesToken("… memories 1/…"); ok {
		t.Fatalf("a token the line cut in half registered an entry ending at %d", end)
	}
	if _, _, ok := footerMemoriesToken("memories 1/"); ok {
		t.Fatal("a token with no recalled count registered an entry")
	}
	start, end, ok := footerMemoriesToken("m memories 2/12 ")
	if !ok || start != 2 || end != 2+len("memories 2/12") {
		t.Fatalf("footerMemoriesToken(m memories 2/12 ) = (%d,%d,%v), want (2,%d,true)", start, end, ok, 2+len("memories 2/12"))
	}
	// A path that happens to read `memories `/digits is not a count: the token
	// needs both figures.
	if _, _, ok := footerMemoriesToken("agent memories 3/x"); ok {
		t.Fatal("a non-count across the memories words registered an entry")
	}

	r := newPlanDrawerScreen(t, 40, 24)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash-extended-preview"})
	r.SetMemoryRecallCounts(2, 4)
	repaintPeerPanelScreen(r)
	if r.vpMemoriesSpan.row >= 0 {
		t.Fatalf("an entry the 40-column footer cut off registered at %+v", r.vpMemoriesSpan)
	}
}

// TestMemoryRecallFooterClickIsTheEntrys pins the gesture: a press on the entry
// arms it rather than starting a text selection, only a release that lands
// there reports the click, a single-event click reports it too, and the cells
// beside it still select text.
func TestMemoryRecallFooterClickIsTheEntrys(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	span := r.vpMemoriesSpan
	col, row := span.startCol+1, span.row

	r.ViewportSelectStart(col, row)
	if r.selectStartRow >= 0 {
		t.Fatalf("pressing the memories entry started a text selection at row %d", r.selectStartRow)
	}
	if !r.vpPress.onMemoryRecall {
		t.Fatal("pressing the memories entry did not arm the entry")
	}
	click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: col, mouseRow: row})
	if !click.memoryRecall {
		t.Fatalf("releasing on the entry reported %+v, want the entry's click", click)
	}
	if click.peerCount {
		t.Fatalf("releasing on the memories entry reported the ⇄ click too: %+v", click)
	}

	// A release past the token is not the entry's click.
	r.ViewportSelectStart(col, row)
	click = r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: span.endCol, mouseRow: row})
	if click.memoryRecall {
		t.Fatalf("a release past the token reported %+v, want no entry click", click)
	}

	// A click reported as one event reaches the entry too.
	click = r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: span.startCol + 1, mouseRow: row})
	if !click.memoryRecall {
		t.Fatalf("a click on the memories entry reported %+v, want the entry's click", click)
	}
	click = r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: 2, mouseRow: row})
	if click.memoryRecall {
		t.Fatalf("a click beside the memories entry reported %+v, want no entry click", click)
	}

	// The footer's other cells still select text.
	r.ViewportSelectStart(4, row)
	if r.selectStartRow < 0 {
		t.Fatal("pressing the footer beside the memories entry started no selection")
	}
	r.mu.Lock()
	r.selectClearLocked()
	r.mu.Unlock()
}

// TestMemoryRecallFooterHoverHighlightsTheEntry pins the hover feedback: like
// ⇄ N, only the token's own cells take the shared hover background, and moving
// away removes it cleanly.
func TestMemoryRecallFooterHoverHighlightsTheEntry(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	span := r.vpMemoriesSpan
	before := r.vpPainted[span.row]
	drainCaretRequest()

	r.ViewportHover(span.startCol+1, span.row)
	hoverSeq := "\x1b[48;5;" + hoverBackgroundColor + "m"
	token := "memories 2/4"
	confined := "\x1b[22m" + hoverSeq + token + "\x1b[49m\x1b[2m"
	hovered := r.vpPainted[span.row]
	if !strings.Contains(hovered, confined) {
		t.Fatalf("hovering the memories entry painted no background confined to it: %q", hovered)
	}
	if got := strings.Replace(hovered, confined, token, 1); got != before {
		t.Fatalf("the hover changed cells outside the memories entry:\n hovered %q\n before  %q", got, before)
	}

	// Moving into the gap between the two entries clears the highlight and
	// restores the row byte for byte.
	if span.endCol >= r.vpPeerSpan.startCol {
		t.Fatalf("expected a gap between memories and ⇄: %+v %+v", span, r.vpPeerSpan)
	}
	r.ViewportHover(span.endCol, span.row)
	if r.vpControlHover != hoverTargetNone {
		t.Fatalf("hovering the gap = target %d, want none", r.vpControlHover)
	}
	if got := r.vpPainted[span.row]; got != before {
		t.Fatalf("leaving the memories entry left it painted as %q, want %q", got, before)
	}

	// Moving to the neighbouring ⇄ entry highlights ⇄ instead.
	peer := r.vpPeerSpan
	r.ViewportHover(peer.startCol+1, peer.row)
	if r.vpControlHover != hoverTargetPeerCount {
		t.Fatalf("hovering ⇄ after memories = target %d, want %d", r.vpControlHover, hoverTargetPeerCount)
	}
}

// TestMemoryRecallOverlayOpensFromFooterClick pins the click's outcome: the run
// loop opens the read-only overlay when the session answers for the recall, and
// opens nothing when nothing was recalled.
func TestMemoryRecallOverlayOpensFromFooterClick(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })

	r := memoryRecallFooterScreen(t, 120, 40)
	session := &fakeSession{memoryRecall: recallTestFixture()}
	state := &streamState{session: session, sessionID: "s-main"}
	span := r.vpMemoriesSpan
	state.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: span.startCol, mouseRow: span.row})
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol, mouseRow: span.row})
	if state.panel == nil || state.panel.kind != memoryRecallPanelKind {
		t.Fatalf("clicking the memories entry opened %+v, want the recall overlay", state.panel)
	}
	if state.panel.memoryRecall == nil || state.panel.memoryRecall.recall == nil {
		t.Fatal("the overlay opened without the collector's recall view")
	}
	if got := state.panel.memoryRecall.recall.Counts.Recalled; got != 4 {
		t.Fatalf("the overlay opened over %d recalled entries, want the session's 4", got)
	}

	// A session with nothing recalled opens nothing: the footer shows no entry
	// to click, and there would be nothing to show.
	empty := recallTestFixture()
	empty.Recalled, empty.Cited, empty.Counts = nil, nil, memory.RecallCounts{}
	state.panel = nil
	state.session = &fakeSession{memoryRecall: empty}
	openMemoryRecallPanel(r, state)
	if state.panel != nil {
		t.Fatalf("nothing recalled still opened %+v", state.panel)
	}
}

// TestMemoryRecallPanelListShowsCountsGroupsAndCited pins the list layout: the
// title alone, the summary figures, the two groups, each row's scope, full
// path, auto-entry kind and cited mark, and nothing the prototype does not say.
func TestMemoryRecallPanelListShowsCountsGroupsAndCited(t *testing.T) {
	layout := recallPanelLayout(t, recallPanelFor(recallTestFixture(), -1), 100)
	lines := recallPlainLines(layout)

	require.Equal(t, "  Memory recall", lines[0])
	require.NotContains(t, strings.Join(lines, "\n"), "This session")
	stats := lineWith(lines, "2 cited")
	require.Contains(t, stats, "2 cited / 4 recalled")
	require.Contains(t, stats, "50% cited")
	require.Contains(t, lineWith(lines, "Brought in automatically"), "Brought in automatically")
	require.Contains(t, lineWith(lines, "Looked up by the model"), "Looked up by the model")

	// A brought-in entry names its kind and its cited mark; its row shows the
	// whole file path, timestamp included, with no ellipsis.
	summary := lineWith(lines, "memory_summary.md")
	require.Contains(t, summary, "project")
	require.Contains(t, summary, "summary")
	require.Contains(t, summary, "cited")
	note := lineWith(lines, "webhooks.md")
	require.Contains(t, note, "extensions/ad_hoc/notes/2026-11-04T08-12-09-replay-safe-webhooks.md")
	require.NotContains(t, note, "…")
	require.Equal(t, "note", lastField(note))
	require.NotContains(t, note, "cited")

	// A looked-up entry names no kind — its group heading says how it arrived —
	// and still marks that the model cited it.
	looked := lineWith(lines, "MEMORY.md")
	require.Contains(t, looked, "global")
	require.Contains(t, looked, "cited")
	require.NotContains(t, looked, "file")
	summaryRow := lineWith(lines, "rollout_summaries")
	require.Contains(t, summaryRow, "rollout_summaries/2026-11-03T16-40-22-CHK9-retry-backoff-test.md")
	require.Len(t, strings.Fields(summaryRow), 2, "a looked-up, uncited row carries its scope and path and nothing else")

	// A trimmed entry counts and reads like any other: nothing says partial or
	// truncated anywhere on the panel.
	body := strings.Join(lines, "\n")
	for _, absent := range []string{"partial", "Partial", "truncated", "Truncated", "looked up"} {
		require.NotContains(t, body, absent)
	}
	// The only "automatically" on the panel is its group heading: no row
	// carries its own arrival label.
	require.Equal(t, 1, strings.Count(body, "automatically"))
	require.Equal(t, "  ↑/↓ to navigate enter to open esc to close", lines[len(lines)-1])
}

// TestMemoryRecallPanelPathsWrapWholeWithoutEllipsis pins the full-path rule
// on narrow terminals: a long memory path in a list row or the detail header
// folds across lines whole — no ellipsis, no timestamp stripped, no line drawn
// wider than the panel.
func TestMemoryRecallPanelPathsWrapWholeWithoutEllipsis(t *testing.T) {
	const longPath = "extensions/ad_hoc/notes/2026-12-26T17-59-49-cross-platform-behavior-parity-windows-macos-linux-and-memory-recall.md"
	recall := &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r-long", Scope: memory.RecallScopeProject, Path: longPath,
			Kind: memory.RecallKindNote, Source: memory.RecallSourceRead, Tokens: 80,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T11:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
		}},
		Counts: memory.RecallCounts{Recalled: 1},
	}
	const width = 52

	t.Run("list row soft wraps", func(t *testing.T) {
		layout := recallPanelLayout(t, recallPanelFor(recall, -1), width)
		plain := recallPlainLines(layout)
		start := -1
		var chunks []string
		for _, line := range plain {
			if start < 0 {
				if strings.Contains(line, "Looked up by the model") {
					start = 0
				}
				continue
			}
			if strings.Contains(line, "esc to close") {
				break
			}
			text := strings.TrimSpace(line)
			text = strings.TrimSpace(strings.TrimPrefix(text, ">"))
			if text != "" {
				chunks = append(chunks, text)
			}
		}
		require.GreaterOrEqual(t, len(chunks), 3, "long path must fold across lines")
		chunks[0] = strings.TrimSpace(strings.TrimPrefix(chunks[0], "project"))
		require.Equal(t, longPath, strings.Join(chunks, ""))
		var entryHits []panelHit
		for _, hit := range layout.hits {
			if strings.HasPrefix(hit.action, memoryRecallEntryAction) {
				entryHits = append(entryHits, hit)
			}
		}
		require.Len(t, entryHits, 1)
		require.Contains(t, plain[entryHits[0].line], longPath[:20])
		for _, line := range layout.lines {
			require.LessOrEqual(t, displayLineWidth(line), width)
			require.NotContains(t, stripANSI(line), "…")
		}
	})

	t.Run("detail header soft wraps", func(t *testing.T) {
		layout := recallPanelLayout(t, recallPanelFor(recall, 0), width)
		plain := recallPlainLines(layout)
		var chunks []string
		for _, line := range plain[2:] {
			if strings.Contains(line, "looked up") {
				break
			}
			if text := strings.TrimSpace(line); text != "" {
				chunks = append(chunks, text)
			}
		}
		require.GreaterOrEqual(t, len(chunks), 3, "detail path must fold across lines")
		require.Equal(t, longPath, strings.Join(chunks, ""))
		for _, line := range layout.lines {
			require.LessOrEqual(t, displayLineWidth(line), width)
			require.NotContains(t, stripANSI(line), "…")
		}
	})
}

// TestMemoryRecallPanelDetailHighlightsCitedRange pins the cited detail: the
// path, the entry's own meta, one blank row after meta, then Cited on the left
// and Source on the right — the citation records beside the source window as
// the file numbers it with the cited lines highlighted and nothing else, and
// the hint for an entry with more than one citation.
func TestMemoryRecallPanelDetailHighlightsCitedRange(t *testing.T) {
	// The highlight is a colour: the panel's styles only emit one when the
	// terminal profile can show it.
	useANSI256ColorProfile(t)
	const width = 180
	layout := recallPanelLayout(t, recallPanelFor(recallTestFixture(), 0), width)
	lines := recallPlainLines(layout)

	require.Equal(t, "  memory_summary.md", lines[2])
	meta := lines[3]
	require.Contains(t, meta, "project")
	require.Contains(t, meta, "brought in")
	require.Contains(t, meta, "742 tokens")
	require.Contains(t, meta, "main")
	require.Equal(t, "", lines[4], "one blank row between the meta row and Cited/Source")

	bodyWidth := (width - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sourceRow := lines[5]
	require.Contains(t, sourceRow, "Source")
	require.Contains(t, sourceRow, "line 2")
	require.Contains(t, sourceRow, "Cited 2×")
	require.Equal(t, len(panelIndent), displayLineWidth(strings.SplitN(sourceRow, "Cited 2×", 2)[0]), "Cited heading sits at the left panel margin")
	require.Equal(t, sideOffset+len(panelIndent), displayLineWidth(strings.SplitN(sourceRow, "Source", 2)[0]), "Source heading sits at the right column's indent, on Cited's row")

	// The cited line is drawn in the accent treatment; the lines around it are
	// not, and each carries its absolute file number. Source on the right
	// shares its rows with the left-hand citation rows.
	var cited, plain string
	for i, line := range layout.lines {
		switch {
		case strings.Contains(line, "Every inbound webhook handler"):
			cited = layout.lines[i]
			plainRow := stripANSI(line)
			require.Contains(t, plainRow, "“Used the tenant-scoped dedupe rule.”", "the citation note and the right-hand source line share a row")
			require.Less(t, strings.Index(plainRow, "Used the tenant-scoped dedupe rule."), strings.Index(plainRow, "Every inbound webhook handler"), "note is left of the source line")
		case strings.Contains(line, "Retry policy: 3 attempts"):
			plain = line
		}
	}
	require.Contains(t, cited, panelTitleStyle.Render("2  - Every inbound webhook handler checks the tenant-scoped dedupe table."))
	require.NotContains(t, plain, panelTitleStyle.Render("3"))
	require.Contains(t, plain, panelGlyphStyle.Render("3")+"  - Retry policy: 3 attempts with exponential backoff.")
	require.Contains(t, lineWith(lines, "Kept the retry policy as written."), "“Kept the retry policy as written.”")
	require.Equal(t, "  ←/→ citation ↑/↓ scroll esc to go back", lines[len(lines)-1])
}

// TestMemoryRecallPanelDetailUnavailableRangeIsHonest pins the fallback: a
// citation the collector could not vouch for says so and draws no numbered
// line, and the record itself is still listed.
func TestMemoryRecallPanelDetailUnavailableRangeIsHonest(t *testing.T) {
	layout := recallPanelLayout(t, recallPanelFor(recallTestFixture(), 2), 100)
	lines := recallPlainLines(layout)

	require.Contains(t, lineWith(lines, "Location not recorded"), "Location not recorded. No highlight available.")
	require.NotContains(t, strings.Join(lines, "\n"), "Signature failures are terminal")
	require.Contains(t, lineWith(lines, "Confirmed the retry budget."), "“Confirmed the retry budget.”")
	// Its one citation needs no switch hint.
	require.Equal(t, "  esc to go back", lines[len(lines)-1])
}

// TestMemoryRecallPanelUncitedEntryShowsSnapshotAndHonestLine pins the uncited
// detail: what the model was shown, named Snapshot for a brought-in entry and
// Result for a looked-up one, plus the one honest sentence about a memory
// nobody cited — never a list-level verdict.
func TestMemoryRecallPanelUncitedEntryShowsSnapshotAndHonestLine(t *testing.T) {
	layout := recallPanelLayout(t, recallPanelFor(recallTestFixture(), 1), 100)
	lines := recallPlainLines(layout)
	require.Contains(t, lineWith(lines, "Snapshot"), "Snapshot")
	require.Contains(t, lineWith(lines, "Write the dedupe row in the same transaction"), "Write the dedupe row in the same transaction")
	require.Contains(t, lineWith(lines, "Not cited."), "Not cited. It may be unused — or simply not reported.")
	require.Equal(t, "  esc to go back", lines[len(lines)-1])

	looked := recallPlainLines(recallPanelLayout(t, recallPanelFor(recallTestFixture(), 3), 100))
	require.Contains(t, lineWith(looked, "Result"), "Result")
	require.Contains(t, lineWith(looked, "Outcome: partial"), "Outcome: partial")
	require.Contains(t, lineWith(looked, "Retry matrix covered 408 and 429."), "- Retry matrix covered 408 and 429.")
	require.Contains(t, lineWith(looked, "Not cited."), "Not cited. It may be unused — or simply not reported.")
}

// TestMemoryRecallPanelUncitedExcerptCapsAtTenLines pins the excerpt window:
// every line up to recallMaxExcerptLines draws, lines past it do not.
func TestMemoryRecallPanelUncitedExcerptCapsAtTenLines(t *testing.T) {
	fixture := recallTestFixture()
	var b strings.Builder
	for i := 1; i <= 12; i++ {
		if i > 1 {
			b.WriteByte('\n')
		}
		b.WriteString(fmt.Sprintf("excerpt line %d", i))
	}
	fixture.Recalled[3].Excerpt = b.String()
	looked := recallPlainLines(recallPanelLayout(t, recallPanelFor(fixture, 3), 100))
	require.Contains(t, lineWith(looked, "Result"), "Result")
	require.Contains(t, lineWith(looked, "excerpt line 1"), "excerpt line 1")
	require.Contains(t, lineWith(looked, "excerpt line 10"), "excerpt line 10")
	require.NotContains(t, strings.Join(looked, "\n"), "excerpt line 11")
}

// TestMemoryRecallPanelKeyboardAndClickRouting pins the interactions: arrows
// move the list cursor, Enter opens the entry, ←/→ switch the citation the
// detail highlights, Esc backs out one level and closes from the list, and a
// click on a row does what Enter does.
func TestMemoryRecallPanelKeyboardAndClickRouting(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := newPlanDrawerScreen(t, 120, 40)
	panel := recallPanelFor(recallTestFixture(), -1)
	state := &streamState{panel: panel}
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}

	require.Equal(t, 0, panel.cursor)
	if !key(hotkeyOverlayDown) || panel.cursor != 1 {
		t.Fatalf("↓ left the list cursor on %d, want 1", panel.cursor)
	}
	require.True(t, key(hotkeyOverlayDown))
	require.True(t, key(hotkeyOverlayUp))
	require.Equal(t, 1, panel.cursor, "↑ moved the cursor back to 1")
	require.True(t, key(hotkeyOverlayUp))
	require.Equal(t, 0, panel.cursor)
	require.Equal(t, -1, panel.memoryRecall.detail, "moving the cursor must not open an entry")

	// Enter opens the entry the cursor is on, its cursor on the first citation.
	require.True(t, key(hotkeyPanelAccept))
	require.Equal(t, 0, panel.memoryRecall.detail)
	require.Equal(t, 0, panel.cursor)

	// → and ← switch between the two citations of that entry, wrapping.
	require.True(t, key(hotkeyPanelRight))
	require.Equal(t, 1, panel.cursor)
	lines := recallPlainLines(recallPanelLayout(t, panel, 100))
	require.Contains(t, lineWith(lines, "Source"), "line 3")
	require.True(t, key(hotkeyPanelRight))
	require.Equal(t, 0, panel.cursor, "→ wraps onto the first citation")
	require.True(t, key(hotkeyPanelLeft))
	require.Equal(t, 1, panel.cursor)

	// Esc leaves the detail for the list, the cursor on the entry it showed.
	require.True(t, key(hotkeyEscapeInterrupt))
	require.Equal(t, -1, panel.memoryRecall.detail)
	require.Equal(t, 0, panel.cursor)
	// Esc on the list closes the overlay.
	require.False(t, key(hotkeyEscapeInterrupt))

	// A click on a list row opens that entry; a click on a citation row
	// highlights it.
	state.applyPanelAction(r, memoryRecallClickAction(memoryRecallEntryAction, 2))
	require.Equal(t, 2, panel.memoryRecall.detail)
	require.Equal(t, 0, panel.cursor)
	state.applyPanelAction(r, memoryRecallClickAction(memoryRecallCitationAction, 0))
	require.Equal(t, 0, panel.cursor)

	// The rows the panel marks clickable are the rows the cursor rides.
	hits := 0
	for _, hit := range recallPanelLayout(t, recallPanelFor(recallTestFixture(), -1), 100).hits {
		if strings.HasPrefix(hit.action, memoryRecallEntryAction) {
			hits++
		}
	}
	require.Equal(t, 4, hits, "one clickable region per recalled memory")
}

// TestMemoryRecallPanelTrimmedEntryCountsWithoutMarker pins what a budget-cut
// entry looks like: the collector keeps the lines the model was shown with
// their absolute file numbers, so the row counts like any other, the list says
// nothing about a cut, and the source block shows the jump in line numbers as
// the jump it is rather than as a truncation marker.
func TestMemoryRecallPanelTrimmedEntryCountsWithoutMarker(t *testing.T) {
	recall := &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceInjected, Tokens: 120,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:41:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
				{Number: 1, Text: "head of the core file"},
				{Number: 2, Text: "second head line"},
				{Number: 40, Text: "tail line the model also saw"},
				{Number: 41, Text: "last tail line"},
			}},
		}},
		Cited: []memory.CitationRecord{{
			RecalledID: "r1", Path: "MEMORY.md", LineStart: 40, LineEnd: 41,
			Note: "Used the tail rule.", At: "2026-12-27T09:58:00Z",
			SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
			Window: &memory.CitationWindow{StartLine: 40, EndLine: 41, Lines: []memory.RecallSnapshotLine{
				{Number: 40, Text: "tail line the model also saw"},
				{Number: 41, Text: "last tail line"},
			}},
		}},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}

	useANSI256ColorProfile(t)
	list := recallPlainLines(recallPanelLayout(t, recallPanelFor(recall, -1), 100))
	require.Contains(t, lineWith(list, "1 cited / 1 recalled"), "100% cited")
	for _, line := range list {
		require.NotContains(t, line, "truncated")
		require.NotContains(t, line, "partial")
		require.NotContains(t, line, "…", "a cut entry carries no marker of its own")
	}

	// The source block numbers the lines as the file does — the jump from 2 to
	// 40 is the budget cut, shown as the numbers the model was given, never as
	// a truncation marker.
	detail := recallPlainLines(recallPanelLayout(t, recallPanelFor(recall, 0), 100))
	require.Contains(t, detail[2], "MEMORY.md")
	require.Contains(t, lineWith(detail, "Source"), "lines 40-41")
	require.Contains(t, lineWith(detail, "tail line the model also saw"), "40  tail line the model also saw")
	require.Contains(t, lineWith(detail, "last tail line"), "41  last tail line")
	require.NotContains(t, lineWith(detail, "head of the core file"), "head of the core file")
	for _, line := range detail {
		require.NotContains(t, line, "truncated")
	}
}

// TestMemoryRecallPanelOffersNoManagementActions pins the surface's boundary:
// the overlay is read-only, so no row, hint or line offers to edit, delete,
// reset or otherwise manage memory, and /memories is not linked from it.
func TestMemoryRecallPanelOffersNoManagementActions(t *testing.T) {
	panels := []*uiPanel{
		recallPanelFor(recallTestFixture(), -1),
		recallPanelFor(recallTestFixture(), 0),
		recallPanelFor(recallTestFixture(), 1),
		recallPanelFor(recallTestFixture(), 2),
	}
	for _, label := range []string{"Manage", "/memories", "Delete", "Reset", "Edit", "Toggle", "Clear", "Back", "Go back"} {
		for _, panel := range panels {
			for _, line := range recallPlainLines(recallPanelLayout(t, panel, 100)) {
				require.NotContains(t, line, label, "the read-only recall overlay must not offer %q", label)
			}
		}
	}
}

// TestMemoryRecallChatSessionReadsTheCollector drives the real ChatSession
// implementation over a real store and a real agent workspace: the frozen
// manifest's entries are the recalled memories, the persisted citation is the
// cited one, and the footer the refresh paints states those figures.
func TestMemoryRecallChatSessionReadsTheCollector(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	cwd := t.TempDir()
	projectKey, ok := memory.ProjectKey(cwd), true
	_ = ok
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: projectKey}}
	session := sessionEnv{Home: home, SQL: db, SessStore: store, Runner: runner}.session()

	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(runner.StateRoot()))
	require.NoError(t, err)
	scope, ok := memory.ProjectScope(projectKey)
	require.True(t, ok, "the fixture project key must resolve")
	require.NoError(t, os.MkdirAll(roots.Scope(scope).MemoryRoot, 0o755))
	require.NoError(t, store.EnsureAt(ctx, "s-main", "Main", state.SessionBirth{Cwd: cwd}))

	manifest := memory.InstructionManifest{Entries: []memory.ManifestEntry{
		{
			Scope: memory.RecallScopeProject, Path: "memory_summary.md",
			Kind: memory.RecallKindSummary, Source: memory.RecallSourceInjected,
			Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
				{Number: 1, Text: "line one"}, {Number: 2, Text: "line two"},
			}},
		},
		{
			Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceInjected,
			Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
				{Number: 1, Text: "core line"},
			}},
		},
	}}
	encoded, err := json.Marshal(manifest)
	require.NoError(t, err)
	key := memory.MemoryInstructionStateKey + "|rc0|" + projectKey
	_, frozen, err := store.FreezeSessionPromptStateWithManifest(ctx, "s-main", key, "instruction", key+memory.MemoryInstructionManifestSuffix, string(encoded))
	require.NoError(t, err)
	require.True(t, frozen)

	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	msg.MemoryCitation = &llm.MemoryCitation{Entries: []llm.MemoryCitationEntry{
		{Path: "memory_summary.md", LineStart: 1, LineEnd: 1, Note: "used line one"},
	}}
	parts := state.MessagePartsJSON(msg, msg.TextContent())
	_, err = store.AppendStructuredMessageForRun(ctx, "s-main", "", strings.TrimSpace(msg.Role), msg.TextContent(), "", parts, "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	recall, err := session.MemoryRecall(ctx, "s-main")
	require.NoError(t, err)
	require.Equal(t, 2, recall.Counts.Recalled)
	require.Equal(t, 1, recall.Counts.Cited)
	require.Equal(t, 50, recall.Counts.CitedPercent)

	renderer := newPlanDrawerScreen(t, 140, 40)
	renderer.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	refreshMemoryRecallFooter(renderer, session, "s-main")
	repaintPeerPanelScreen(renderer)
	require.Contains(t, stripANSI(renderer.composerFooterText(140)), "memories 1/2")
	require.GreaterOrEqual(t, renderer.vpMemoriesSpan.row, 0)
}

// recallManyCitationsFixture is one cited entry with count citations spaced
// far enough apart that their ±2 source contexts never overlap.
func recallManyCitationsFixture(count int) *memory.MemoryRecall {
	snapshot := make([]memory.RecallSnapshotLine, 0, 200)
	for n := 1; n <= 200; n++ {
		snapshot = append(snapshot, memory.RecallSnapshotLine{Number: n, Text: fmt.Sprintf("content-%d", n)})
	}
	recall := &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 410,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:01:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: snapshot},
		}},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
	for i := 0; i < count; i++ {
		n := 10 + i*5
		recall.Cited = append(recall.Cited, memory.CitationRecord{
			RecalledID: "r1", Path: "MEMORY.md", LineStart: n, LineEnd: n,
			Note: fmt.Sprintf("citation note %d", i), At: "2026-12-27T12:21:00Z",
			SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
			Window: &memory.CitationWindow{StartLine: n, EndLine: n, Lines: []memory.RecallSnapshotLine{
				{Number: n, Text: fmt.Sprintf("content-%d", n)},
			}},
		})
	}
	recall.Counts.Cited = count
	return recall
}

// recallColumnCells reads display columns [from, to) off a joined row with its
// styling removed (columns sit on whole-cell boundaries).
func recallColumnCells(row string, from, to int) string {
	var out strings.Builder
	width := 0
	for _, r := range stripANSI(row) {
		w := runewidth.RuneWidth(r)
		if width >= to {
			break
		}
		if width >= from && width+w <= to {
			out.WriteRune(r)
		}
		width += w
	}
	return out.String()
}

// TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls pins the reason for
// the two-column detail: however far the left Cited column scrolls, Source on
// the right stays on the same rows with its highlight; moving the cursor
// scrolls Cited to it and swaps Source to that citation's window; body hits
// cover only the left Cited column.
func TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls(t *testing.T) {
	const width, rows = 120, 16
	bodyWidth := (width - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - sideOffset
	// Head is title, blank, path, meta and the blank after meta; the panel ends
	// with its scroll-note row and its hint.
	const headLines = 5
	room := rows - headLines - 2

	panel := recallPanelFor(recallManyCitationsFixture(30), 0)
	p := buildUIPanel(panel, "", width)
	require.NotNil(t, p.side)

	unscrolled := p.layout(width, rows, 0, false)
	require.Positive(t, unscrolled.maxTop, "30 citations must overflow the left Cited pane")
	require.Len(t, unscrolled.lines, rows)
	scrolled := p.layout(width, rows, unscrolled.maxTop, false)
	require.Equal(t, unscrolled.maxTop, scrolled.top)
	require.Len(t, scrolled.lines, rows)

	rightSourceJoined := ""
	for i := 0; i < room; i++ {
		beforeCell := recallColumnCells(unscrolled.lines[headLines+i], sideOffset, sideOffset+sideWidth)
		afterCell := recallColumnCells(scrolled.lines[headLines+i], sideOffset, sideOffset+sideWidth)
		require.Equal(t, beforeCell, afterCell, "right Source row %d must not move when left Cited scrolls to its last page", i)
		rightSourceJoined += afterCell + "\n"
	}
	require.Contains(t, recallColumnCells(scrolled.lines[headLines], sideOffset, sideOffset+sideWidth), "Source")
	require.Contains(t, rightSourceJoined, "10  content-10", "selected citation's Source stays visible on the right")

	leftCitedJoined := ""
	for i := 0; i < room; i++ {
		leftCitedJoined += recallColumnCells(scrolled.lines[headLines+i], 0, bodyWidth) + "\n"
	}
	require.Contains(t, leftCitedJoined, "line 155", "the last citation is on screen in the left Cited column after scrolling")
	unscrolledLeft := ""
	for i := 0; i < room; i++ {
		unscrolledLeft += recallColumnCells(unscrolled.lines[headLines+i], 0, bodyWidth) + "\n"
	}
	require.NotContains(t, unscrolledLeft, "line 155", "the last citation starts off screen on the left")

	// Every visible body hit belongs to the left Cited column and to a row
	// actually on screen; the right Source pane has no hit to steal clicks.
	require.NotEmpty(t, scrolled.hits)
	for _, hit := range scrolled.hits {
		require.True(t, strings.HasPrefix(hit.action, memoryRecallCitationAction), "unexpected hit %q", hit.action)
		require.Equal(t, 0, hit.col, "hit must start at the left column, never over right Source")
		require.Equal(t, bodyWidth, hit.width)
		require.GreaterOrEqual(t, hit.line, headLines)
		require.Less(t, hit.line, headLines+room)
	}

	// Moving the cursor to a later citation scrolls Cited on the left to follow
	// it and swaps the pinned Source on the right to that citation's window.
	panel.cursor = 27
	p = buildUIPanel(panel, "", width)
	followed := p.layout(width, rows, unscrolled.top, true)
	require.Greater(t, followed.top, 0, "focus follow scrolls the left Cited pane down to citation 27")
	leftFollowed := ""
	rightFollowed := ""
	for i := 0; i < room; i++ {
		leftFollowed += recallColumnCells(followed.lines[headLines+i], 0, bodyWidth) + "\n"
		rightFollowed += recallColumnCells(followed.lines[headLines+i], sideOffset, sideOffset+sideWidth) + "\n"
	}
	require.Contains(t, leftFollowed, "line 145", "citation 27's row is kept in view on the left")
	require.Contains(t, rightFollowed, "145  content-145", "right Source now highlights citation 27's line while left Cited is scrolled down")
}

// TestMemoryRecallPanelNarrowWidthStacksWithBlankBeforeSource pins the narrow
// fallback: below recallSplitMinContentWidth the panel keeps the single
// scrolling body (Source above Cited) and still puts a blank row after meta.
func TestMemoryRecallPanelNarrowWidthStacksWithBlankBeforeSource(t *testing.T) {
	const width = recallSplitMinContentWidth + viewportRightPadding - 1
	p := buildUIPanel(recallPanelFor(recallTestFixture(), 0), "", width)
	require.Nil(t, p.side, "a narrow panel must not build a side pane")

	lines := recallPlainLines(p.layout(width, 0, 0, false))
	require.Equal(t, "  memory_summary.md", lines[2])
	require.Contains(t, lines[3], "742 tokens")
	require.Equal(t, "", lines[4], "narrow layout also leaves one blank row after meta")
	require.Contains(t, lines[5], "Source")
	require.NotContains(t, lines[5], "Cited", "narrow Source and Cited stay stacked on separate rows")
	citedLine := lineWith(lines, "Cited 2×")
	require.NotEmpty(t, citedLine)
}

// TestMemoryRecallPanelWideCitedRangeKeepsHighlightVisible pins the tall
// Source case: when one citation spans more source lines than the window has
// rows, the Source heading stays on row 0 and the window slides to keep the
// cited lines themselves on screen instead of cutting them off the bottom.
func TestMemoryRecallPanelWideCitedRangeKeepsHighlightVisible(t *testing.T) {
	recall := recallManyCitationsFixture(1)
	recall.Cited[0].LineStart, recall.Cited[0].LineEnd = 20, 32
	recall.Cited[0].Window.StartLine, recall.Cited[0].Window.EndLine = 20, 32

	const width, rows = 120, 12
	bodyWidth := (width - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - sideOffset
	p := buildUIPanel(recallPanelFor(recall, 0), "", width)
	layout := p.layout(width, rows, 0, false)
	require.Len(t, layout.lines, rows)

	const headLines = 5
	room := rows - headLines - 2
	require.Contains(t, recallColumnCells(layout.lines[headLines], sideOffset, sideOffset+sideWidth), "Source", "Source heading stays on row 0")
	rightJoined := ""
	for i := 0; i < room; i++ {
		rightJoined += recallColumnCells(layout.lines[headLines+i], sideOffset, sideOffset+sideWidth) + "\n"
	}
	require.Contains(t, rightJoined, "20  content-20", "start of the cited range is never cut off below the window")
}

// TestMemoryRecallPanelListSortsCitedFirstWithinEachGroup pins the list order:
// Brought in automatically stays before Looked up by the model, and inside
// each group cited entries come first with uncited ones after — each half in
// stable collector order — while every clickable row still opens the entry it
// draws.
func TestMemoryRecallPanelListSortsCitedFirstWithinEachGroup(t *testing.T) {
	mkEntry := func(id, path, source string) memory.RecalledEntry {
		return memory.RecalledEntry{
			ID: id, Scope: memory.RecallScopeProject, Path: path, Source: source,
			Tokens: 10, Excerpt: "excerpt of " + id,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T12:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
		}
	}
	// Collector order deliberately puts uncited before cited inside each group,
	// and puts later-sorted paths first among peers so alphabetical sorting or
	// reversing the input cannot pass for a stable cited-first ordering.
	recall := &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{
			mkEntry("u-b2", "b-uncited-two.md", memory.RecallSourceInjected),
			mkEntry("c-b2", "z-cited-two.md", memory.RecallSourceInjected),
			mkEntry("u-b1", "a-uncited-one.md", memory.RecallSourceInjected),
			mkEntry("c-b1", "m-cited-one.md", memory.RecallSourceInjected),
			mkEntry("u-l1", "q-uncited-looked.md", memory.RecallSourceSearch),
			mkEntry("c-l1", "y-cited-looked.md", memory.RecallSourceRead),
			mkEntry("c-l2", "b-cited-looked.md", memory.RecallSourceSearch),
		},
	}
	for _, id := range []string{"c-b2", "c-b1", "c-l1", "c-l2"} {
		recall.Cited = append(recall.Cited, memory.CitationRecord{
			RecalledID: id, Path: "unused", LineStart: 1, LineEnd: 1, Note: "used " + id,
		})
	}

	st := newMemoryRecallPanelState(recall)
	var gotIDs, wantIDs, wantPaths []string
	for _, e := range st.entries {
		gotIDs = append(gotIDs, e.ID)
	}
	wantIDs = []string{"c-b2", "c-b1", "u-b2", "u-b1", "c-l1", "c-l2", "u-l1"}
	for _, id := range wantIDs {
		for _, e := range recall.Recalled {
			if e.ID == id {
				wantPaths = append(wantPaths, e.Path)
			}
		}
	}
	require.Equal(t, wantIDs, gotIDs, "cited first inside each group, stable collector order inside each half")

	panel := recallPanelFor(recall, -1)
	layout := recallPanelLayout(t, panel, 120)
	lines := recallPlainLines(layout)

	broughtHead := -1
	lookedHead := -1
	for i, l := range lines {
		if strings.Contains(l, "Brought in automatically") {
			broughtHead = i
		}
		if strings.Contains(l, "Looked up by the model") {
			lookedHead = i
		}
	}
	require.GreaterOrEqual(t, broughtHead, 0)
	require.Greater(t, lookedHead, broughtHead)

	prevLine := -1
	for i, path := range wantPaths {
		idx := -1
		for j, l := range lines {
			if strings.Contains(l, path) {
				idx = j
				break
			}
		}
		require.Greater(t, idx, prevLine, "list row order must follow cited-first group order at %s", path)
		prevLine = idx
		if i < 4 {
			require.True(t, idx > broughtHead && idx < lookedHead, "brought entry %s must sit inside Brought group", path)
		} else {
			require.Greater(t, idx, lookedHead, "looked-up entry %s must sit inside Looked up group", path)
		}

		// The clickable region drawn on that row opens that same entry.
		wantAction := memoryRecallClickAction(memoryRecallEntryAction, i)
		var rowHits []panelHit
		for _, h := range layout.hits {
			if h.action == wantAction {
				rowHits = append(rowHits, h)
			}
		}
		require.NotEmpty(t, rowHits, "row %d (%s) has a click region", i, path)
		require.Contains(t, lines[rowHits[0].line], path, "hit for row %d must sit on the row drawing %s", i, path)
		panel.memoryRecall.detail = -1
		applyMemoryRecallClick(panel, wantAction)
		require.Equal(t, i, panel.memoryRecall.detail)
		detailLines := recallPlainLines(recallPanelLayout(t, panel, 120))
		require.Contains(t, detailLines[2], path, "opening row %d shows that entry's detail", i)
	}
}

// recallLongSourceFixture is one cited entry whose snapshot lines are all a
// four-space indented sentence wider than any Source pane: each line folds
// into two rows. lines is how many snapshot lines the entry carries and
// citedFrom/citedTo name the cited range.
func recallLongSourceFixture(lines, citedFrom, citedTo int) *memory.MemoryRecall {
	snapshot := make([]memory.RecallSnapshotLine, 0, lines)
	for n := 1; n <= lines; n++ {
		snapshot = append(snapshot, memory.RecallSnapshotLine{
			Number: n,
			Text:   fmt.Sprintf("    indented body of line %02d with a run of words that goes well past any pane width we ship", n),
		})
	}
	record := memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: citedFrom, LineEnd: citedTo,
		Note: "citation note", At: "2026-12-27T12:21:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: citedFrom, EndLine: citedTo, Lines: snapshot[citedFrom-1 : citedTo]},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 410,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:01:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: snapshot},
		}},
		Cited:    []memory.CitationRecord{record},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// recallSourceRightCells reads the Source pane's own column off the rows of a
// side-by-side recall detail.
func recallSourceRightCells(lines []string, sideOffset, sideWidth int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, strings.TrimRight(recallColumnCells(line, sideOffset, sideOffset+sideWidth), " "))
	}
	return out
}

// TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText pins the fold of a
// source line wider than the pane: the line keeps its tail instead of being cut
// at the pane's edge, its continuation row hangs under the line's first column
// of text so it never reads as a new numbered line, and the file's own leading
// whitespace stays in the line it was written on.
func TestMemoryRecallSourceLongLinesSoftWrapHangingUnderText(t *testing.T) {
	const width, rows = 120, 40
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset

	panel := recallPanelFor(recallLongSourceFixture(5, 3, 3), 0)
	p := buildUIPanel(panel, "", width)
	require.NotNil(t, p.side)
	lines := recallPlainLines(p.layout(width-viewportRightPadding, rows, 0, false))

	for i, line := range lines {
		require.LessOrEqual(t, displayLineWidth(line), width-viewportRightPadding,
			"row %d overflows the panel: %q", i, line)
	}
	right := strings.Join(recallSourceRightCells(lines, sideOffset, sideWidth), "\n")
	// The numbered line keeps the file's own four-space indent after its
	// number column, and the tail the pane could not fit on that row follows
	// on the next one instead of being dropped.
	require.Contains(t, right, "3      indented body of line 03 with a run of words")
	require.Contains(t, right, "\n     that goes well past any pane width we ship")
	// Every source line of the ±2 context folds the same way, onto rows that
	// fit the pane: nothing the snapshot held is cut at the pane's edge.
	for _, line := range recallSourceRightCells(lines, sideOffset, sideWidth) {
		require.LessOrEqual(t, displayLineWidth(line), sideWidth, "source row %q overflows the pane", line)
		require.NotContains(t, line, "…", "a folded line keeps its text instead of eliding it")
	}
	// A continuation row hangs under the text's first column: the panel's
	// indent plus the number column and its two spaces.
	hang := strings.Repeat(" ", len(panelIndent)+1+2)
	require.Contains(t, right, hang+"that goes well past any pane width we ship",
		"a folded line's continuation hangs under the text's first column, not the panel's margin")
	// A line the citation does not highlight folds the same way: its
	// continuation hangs under the text's first column too, never at the
	// panel's margin.
	require.Contains(t, right, "1      indented body of line 01 with a run of words\n"+hang+"that goes well past any pane width we ship",
		"a non-cited line's continuation hangs under the text's first column as well")
}

// TestMemoryRecallSourcePaneScrollsWithArrowKeys pins scrolling of the pinned
// Source pane: ↑/↓ move the pane's window a row at a time, they stop at either
// end of the block, they never move the Cited cursor, and ←/→ still pick the
// citation — which puts the pane back to sliding on the cited lines.
func TestMemoryRecallSourcePaneScrollsWithArrowKeys(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	const width, height = 120, 24
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset
	rows := slashPanelHeight(height) - 1

	r := newPlanDrawerScreen(t, width, height)
	recall := recallLongSourceFixture(20, 10, 11)
	recall.Cited = append(recall.Cited, memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: 16, LineEnd: 16,
		Note: "second citation", At: "2026-12-27T12:31:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 16, EndLine: 16, Lines: recall.Recalled[0].Snapshot.Lines[15:16]},
	})
	recall.Counts.Cited = 2
	panel := recallPanelFor(recall, 0)
	state := &streamState{panel: panel}
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	pane := func() string {
		p := buildUIPanel(panel, "", width)
		return strings.Join(recallSourceRightCells(recallPlainLines(p.layout(width-viewportRightPadding, rows, 0, false)), sideOffset, sideWidth), "\n")
	}

	// Before anyone scrolls it the pane slides to the cited lines: its first
	// row is the context above them, not the head of the block.
	opened := pane()
	require.Contains(t, opened, "10      indented body of line 10")
	require.NotContains(t, opened, "line 08", "the pane starts on the cited lines, not the head of the block")

	// ↓ moves the pane, never the Cited cursor.
	require.True(t, key(hotkeyOverlayDown))
	require.Equal(t, 0, panel.cursor, "↓ scrolls the Source pane instead of moving the Cited cursor")
	scrolled := pane()
	require.NotEqual(t, opened, scrolled, "↓ moved the Source pane's window")
	require.NotContains(t, scrolled, "10      indented body of line 10", "the pane's first rows moved past the cited line")

	// PgDn and further ↓s reach the tail of the block and stop there.
	for i := 0; i < 12; i++ {
		require.True(t, key(hotkeyPanelPageDown))
	}
	atEnd := pane()
	require.Contains(t, atEnd, "13      indented body of line 13")
	require.True(t, key(hotkeyOverlayDown))
	require.Equal(t, atEnd, pane(), "a held ↓ stops at the last row of the block")
	// One ↑ from there moves the window back at once: the scroll was clamped
	// as it went, not left standing past the last row.
	require.True(t, key(hotkeyOverlayUp))
	require.NotEqual(t, atEnd, pane(), "↑ right after the last row moves the window")

	// ↑ walks back up and stops at the head of the block.
	for i := 0; i < 30; i++ {
		require.True(t, key(hotkeyOverlayUp))
	}
	atHead := pane()
	require.Contains(t, atHead, "8      indented body of line 08")
	require.True(t, key(hotkeyOverlayUp))
	require.Equal(t, atHead, pane(), "a held ↑ stops at the first row of the block")
	require.Equal(t, 0, panel.cursor, "scrolling never moves the Cited cursor")

	// → still picks the other citation, and the pane goes back to sliding on
	// the lines the newly picked citation highlights.
	require.True(t, key(hotkeyPanelRight))
	require.Equal(t, 1, panel.cursor)
	picked := pane()
	require.Contains(t, picked, "16      indented body of line 16")
	require.NotContains(t, picked, "line 08", "picking a citation puts the pane back on its cited lines")

	// A click on a citation row picks it the way ←/→ does, and puts the pane
	// back on the lines that citation highlights as well.
	for i := 0; i < 2; i++ {
		require.True(t, key(hotkeyOverlayDown))
	}
	require.NotEqual(t, picked, pane(), "↓ moved the pane away from the cited lines")
	state.applyPanelAction(r, memoryRecallClickAction(memoryRecallCitationAction, 0))
	require.Equal(t, 0, panel.cursor, "the clicked citation is the one the detail highlights")
	clicked := pane()
	require.Contains(t, clicked, "10      indented body of line 10")
	require.NotContains(t, clicked, "line 08", "a clicked citation puts the pane back on its cited lines")
}

// TestMemoryRecallSourceStackedDetailScrollsBody pins the narrow fallback: with
// no side pane the Source lines are the panel's own body, and ↑/↓ / PgUp/PgDn
// scroll that body so the head of a long Source block is reachable even when a
// single citation holds the Cited cursor.
func TestMemoryRecallSourceStackedDetailScrollsBody(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	const width, height = 60, 24
	require.Less(t, width-viewportRightPadding, recallSplitMinContentWidth, "this case needs the stacked layout")

	r := newPlanDrawerScreen(t, width, height)
	panel := recallPanelFor(recallLongSourceFixture(20, 10, 11), 0)
	state := &streamState{panel: panel}
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	// What the screen shows right after the detail opened: the panel is
	// installed the way the loop installs it, then painted again after the key.
	screen := func() string {
		drawUIPanel(r, state)
		shown := r.liveScreenLocked()
		var b strings.Builder
		for i := 0; i < slashPanelHeight(height); i++ {
			b.WriteString(stripANSI(shown.lineAt(r.vpBodyHeight+1+i)) + "\n")
		}
		return b.String()
	}

	opened := screen()
	require.NotContains(t, opened, "Source", "the citation row holds the body's scroll at first")
	require.Contains(t, opened, "Cited")
	require.Contains(t, opened, "lines 10-11")

	// ↑ and PgUp scroll the body up: the Source heading and the head of the
	// block come into view although the Cited cursor did not move.
	for i := 0; i < 20; i++ {
		require.True(t, key(hotkeyPanelPageUp))
	}
	require.Equal(t, 0, panel.cursor, "↑ scrolls the body instead of moving the Cited cursor")
	up := screen()
	require.Contains(t, up, "Source  lines 10-11")
	require.Contains(t, up, "8      indented body of line 08 with a run of words")
	require.NotContains(t, up, "↑ ", "the body is at its first row: nothing is left above it")
}

// recallDirtySourceFixture is one cited entry whose snapshot lines carry the
// control bytes a file of any kind can hold — an ANSI colour sequence and an
// erase-to-end-of-row, a carriage return, tabs, a NUL and a BEL, and one
// tab-heavy line wider than the pane only after its tabs are drawn — plus one
// uncited entry whose Excerpt carries the same kind of bytes.
func recallDirtySourceFixture() *memory.MemoryRecall {
	lines := []memory.RecallSnapshotLine{
		{Number: 1, Text: "\x1b[31mred alert\x1b[0m tail\x1b[Kcut"},
		{Number: 2, Text: "carriage\rreturn"},
		{Number: 3, Text: "tab\there\tand\tmore"},
		{Number: 4, Text: "nul\x00byte and \x07 bell"},
		{Number: 5, Text: "col1\tcol2\tcol3\tcol4\tcol5\tcol6\tcol7\tcol8\tcol9"},
		{Number: 6, Text: "    four space indent"},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 410,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:01:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: lines},
		}, {
			ID: "r2", Scope: memory.RecallScopeProject, Path: "notes/dirty-note.md",
			Kind: memory.RecallKindNote, Source: memory.RecallSourceRead, Tokens: 64,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T12:02:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Excerpt:   "\x1b[31mexcerpt red alert\x1b[0m tail\x1b[Kcut",
		}},
		Cited: []memory.CitationRecord{{
			RecalledID: "r1", Path: "MEMORY.md", LineStart: 2, LineEnd: 5,
			Note: "citation note", At: "2026-12-27T12:21:00Z",
			SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
			Window: &memory.CitationWindow{StartLine: 2, EndLine: 5, Lines: lines[1:5]},
		}},
		Counts:   memory.RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring pins the cleaning
// order: a source line's control bytes are gone before the pane measures and
// folds it, so no sequence of the file's reaches the terminal, no tab is
// counted as free width, and the text the reader sees is the text that was
// folded.
func TestMemoryRecallSourceTextStripsControlBytesBeforeMeasuring(t *testing.T) {
	const width, rows = 120, 40
	bodyWidth := (width - viewportRightPadding - panelColumnGap) / 2
	sideOffset := bodyWidth + panelColumnGap
	sideWidth := width - viewportRightPadding - sideOffset

	panel := recallPanelFor(recallDirtySourceFixture(), 0)
	p := buildUIPanel(panel, "", width)
	require.NotNil(t, p.side)
	layout := p.layout(width-viewportRightPadding, rows, 0, false)
	right := recallSourceRightCells(recallPlainLines(layout), sideOffset, sideWidth)
	joined := strings.Join(right, "\n")

	// No sequence of the file's survives into the rows the panel lays out —
	// neither the colour it asked for nor an erase-to-end-of-row. The raw rows
	// carry the panel's own SGR, so look for the file's own two sequences.
	raw := strings.Join(layout.lines, "\n")
	require.NotContains(t, raw, "\x1b[31m", "the file's own colour must not reach the terminal")
	require.NotContains(t, raw, "\x1b[K", "the file's own erase-to-end-of-row must not reach the terminal")
	require.Contains(t, joined, "1  red alert tailcut", "the line's text is kept, its escape sequences are not")
	// The other control bytes are gone too, and the text around them is whole.
	require.NotContains(t, joined, "\r")
	require.NotContains(t, joined, "\x00")
	require.NotContains(t, joined, "\x07")
	require.Contains(t, joined, "2  carriagereturn")
	require.Contains(t, joined, "4  nulbyte and  bell")

	// A tab is width the reader sees: the tab-heavy line folds onto rows that
	// fit the pane and keeps its last column instead of being cut off at the
	// terminal's edge.
	require.Contains(t, joined, "tab     here    and     more", "tabs expand at the tab stop of the text's own column")
	require.Contains(t, joined, "col9", "the tab-heavy line folds instead of losing its tail")
	for _, line := range right {
		require.LessOrEqual(t, displayLineWidth(line), sideWidth, "source row %q overflows the pane", line)
	}

	// Ordinary indentation is not a control: the file's four spaces stay.
	require.Contains(t, joined, "6      four space indent")

	// An uncited entry's excerpt is the same kind of file text on the same
	// panel, and it is cleaned the same way before it is measured.
	uncited := -1
	for i, entry := range newMemoryRecallPanelState(recallDirtySourceFixture()).entries {
		if entry.Excerpt != "" {
			uncited = i
		}
	}
	require.NotEqual(t, -1, uncited, "the fixture keeps one uncited entry to show an excerpt")
	excerpt := buildUIPanel(recallPanelFor(recallDirtySourceFixture(), uncited), "", width).layout(width-viewportRightPadding, rows, 0, false)
	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[31m", "the excerpt's own colour must not reach the terminal")
	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[K", "the excerpt's own erase-to-end-of-row must not reach the terminal")
	require.Contains(t, strings.Join(recallPlainLines(excerpt), "\n"), "excerpt red alert tailcut")
}

// recallReadSession is a session whose recall read the test drives by hand: it
// answers with the view it holds, can hold a read on a gate so the test owns the
// order of "the read began", "the loop kept running" and "the answer landed",
// and posts every answer back the way the real session does (plan 629). Reads
// are counted, so a test can pin that one bounded read at a time runs.
type recallReadSession struct {
	*fakeSession
	mu        sync.Mutex
	recall    *memory.MemoryRecall
	err       error
	gate      chan struct{}
	reads     int
	active    int
	maxActive int
	ctxs      []context.Context
	started   chan struct{}
	sent      chan any
}

func newRecallReadSession(recall *memory.MemoryRecall) *recallReadSession {
	return &recallReadSession{
		fakeSession: &fakeSession{},
		recall:      recall,
		started:     make(chan struct{}, 64),
		sent:        make(chan any, 8),
	}
}

// MemoryRecall answers with the view the test set, waiting on the gate while one
// is set or for the read's own context to end, whichever comes first — what the
// collector does.
func (s *recallReadSession) MemoryRecall(ctx context.Context, sessionID string) (*memory.MemoryRecall, error) {
	_ = sessionID
	s.mu.Lock()
	s.reads++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.ctxs = append(s.ctxs, ctx)
	gate, recall, err := s.gate, s.recall, s.err
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if s.started != nil {
		s.started <- struct{}{}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return recall, err
}

// maxConcurrentReads is the most reads the session ever had running at once: one
// bounded read at a time means this never leaves 1 (plan 629).
func (s *recallReadSession) maxConcurrentReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

// NotifyUIMessage is the way back into the event loop a real session gives a
// read running off it: the answer waits on sent for the test to hand to the loop.
func (s *recallReadSession) NotifyUIMessage(msg any) {
	s.sent <- msg
}

func (s *recallReadSession) setRecall(recall *memory.MemoryRecall) {
	s.mu.Lock()
	s.recall = recall
	s.mu.Unlock()
}

func (s *recallReadSession) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *recallReadSession) setGate(gate chan struct{}) {
	s.mu.Lock()
	s.gate = gate
	s.mu.Unlock()
}

func (s *recallReadSession) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *recallReadSession) contexts() []context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]context.Context(nil), s.ctxs...)
}

// recallAwaitStart waits for the session to begin one read.
func recallAwaitStart(t *testing.T, s *recallReadSession) {
	t.Helper()
	select {
	case <-s.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no recall read began")
	}
}

// recallOpenWithoutWaiting opens the recall overlay over the footer screen and
// reports whether the opening returned without waiting for the read: the overlay
// must be on screen while its read runs (plan 629).
func recallOpenWithoutWaiting(t *testing.T, r *Renderer, state *streamState) {
	t.Helper()
	opened := make(chan struct{})
	go func() {
		openMemoryRecallPanel(r, state)
		close(opened)
	}()
	select {
	case <-opened:
	case <-time.After(3 * time.Second):
		t.Fatal("opening the recall overlay waited for the collector read")
	}
}

// recallGrownFixture is the same conversation one turn later: one more recalled
// entry and one more citation of r1.
func recallGrownFixture() *memory.MemoryRecall {
	recall := recallTestFixture()
	recall.Recalled = append(recall.Recalled, memory.RecalledEntry{
		ID: "r5", Scope: memory.RecallScopeProject, Path: "extra.md",
		Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 99,
		FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T10:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
	})
	recall.Cited = append(recall.Cited, memory.CitationRecord{
		RecalledID: "r1", Path: "memory_summary.md", LineStart: 4, LineEnd: 4,
		Note: "Prefer small, root-cause patches.", At: "2026-12-28T10:00:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 4, EndLine: 4, Lines: []memory.RecallSnapshotLine{
			{Number: 4, Text: "- Prefer small, root-cause patches."},
		}},
	})
	recall.Counts = memory.RecallCounts{Recalled: 5, Cited: 3, CitedPercent: 60}
	return recall
}

// recallPaneMaxScroll is the furthest the recall detail's Source pane can scroll
// at a terminal size, read from the same layout the renderer paints.
func recallPaneMaxScroll(panel *uiPanel, width, height int) int {
	p := buildUIPanel(panel, "", width)
	return p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(height)-1, 0, false).sideMaxScroll
}

// recallOverlayOffset reads the renderer's overlay scroll offset.
func recallOverlayOffset(r *Renderer) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.overlayScrollOffset
}

// recallPaintedOverlay reads the rows the overlay currently paints into the
// viewport's composer area.
func recallPaintedOverlay(r *Renderer) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, r.vpBodyHeight)
	for i := 0; i < r.vpBodyHeight; i++ {
		out = append(out, stripANSI(r.liveScreenLocked().lineAt(r.vpBodyHeight+1+i)))
	}
	return out
}

// TestMemoryRecallOverlayOpensWithoutWaitingForTheRead pins the read moving off
// the event loop (plan 629 F10): opening the overlay returns at once, the panel
// is on screen naming what it is waiting for while the collector is still
// reading, and the read it starts carries a deadline and a cancel.
func TestMemoryRecallOverlayOpensWithoutWaitingForTheRead(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}

	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)
	require.NotNil(t, state.panel, "the overlay is on screen while its read runs")
	require.Equal(t, memoryRecallPanelKind, state.panel.kind)
	require.Nil(t, state.panel.memoryRecall.recall, "the overlay waits for the read rather than holding a view it never read")
	reading := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, reading, "Reading memory recall…", "the overlay says what it is waiting for")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "nothing reaches the footer before a read answers")

	ctxs := session.contexts()
	require.Len(t, ctxs, 1)
	_, hasDeadline := ctxs[0].Deadline()
	require.True(t, hasDeadline, "the recall read carries a deadline")
	require.NotNil(t, ctxs[0].Done(), "the recall read carries a cancel")
	release()
}

// TestMemoryRecallOverlayCloseCancelsTheReadInFlight pins the overlay's read
// dying with it (plan 629 F10): closing the panel cancels the read it started
// instead of leaving the collector running for a panel nobody is looking at.
func TestMemoryRecallOverlayCloseCancelsTheReadInFlight(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	opened := make(chan struct{})
	t.Cleanup(func() {
		release()
		<-opened
	})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}

	go func() {
		openMemoryRecallPanel(r, state)
		close(opened)
	}()
	recallAwaitStart(t, session)
	ctx := session.contexts()[0]
	require.NoError(t, ctx.Err())
	closeUIPanel(r, state)
	require.Nil(t, state.panel)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("closing the recall overlay left its read running")
	}
}

// TestMemoryRecallFooterFailureKeepsTheEntry pins the footer's own failed read:
// the entry the reader saw stays, with the figures it had, rather than vanishing
// as though the conversation had stopped recalling anything (plan 629 F28).
func TestMemoryRecallFooterFailureKeepsTheEntry(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := &fakeSession{memoryRecall: recallTestFixture()}
	refreshMemoryRecallFooter(r, session, "s-main")
	repaintPeerPanelScreen(r)
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")

	// The read comes back with nothing: the figures stay.
	session.memoryRecall = nil
	refreshMemoryRecallFooter(r, session, "s-main")
	repaintPeerPanelScreen(r)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "a read that brought nothing back keeps the figures on screen")
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
	require.GreaterOrEqual(t, r.vpMemoriesSpan.row, 0, "the entry the reader clicks is still there")

	// The read errors: the figures stay.
	broken := newRecallReadSession(nil)
	broken.setErr(errors.New("collector exploded"))
	refreshMemoryRecallFooter(r, broken, "s-main")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "a read that failed keeps the figures on screen")

	// The read works and the tree grew: the figures follow it.
	refreshMemoryRecallFooter(r, newRecallReadSession(recallGrownFixture()), "s-main")
	require.Equal(t, memoryRecallCounts{Cited: 3, Recalled: 5}, r.memoryRecall)
}

// TestMemoryRecallResizeClampsTheSourcePane pins a resize moving the pane the
// reader was scrolled into (plan 629 F30): the first key after the size changed
// moves the window one row from where it is drawn instead of being spent on a
// row the pane can no longer start at, and the body's scroll stays inside the
// layout it is painted in.
func TestMemoryRecallResizeClampsTheSourcePane(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := newPlanDrawerScreen(t, 120, 24)
	panel := recallPanelFor(recallLongSourceFixture(20, 8, 9), 0)
	state := &streamState{panel: panel}
	panel.memoryRecall.open(panel, 0)
	for i := 0; i < 40; i++ {
		recallScrollSource(r, panel, 1)
	}
	wide := recallPaneMaxScroll(panel, 120, 24)
	require.Equal(t, wide, panel.memoryRecall.sourceTop, "the pane stops at the last row it can start at")

	// A taller terminal gives the pane more room, so the row it was scrolled to
	// is past the end of what the pane can start at.
	setForcedTermSize(120, 40)
	tall := recallPaneMaxScroll(panel, 120, 40)
	require.Less(t, tall, wide)
	recallScrollSource(r, panel, -1)
	require.Equal(t, maxInt(0, tall-1), panel.memoryRecall.sourceTop, "↑ moves the pane one row from the row it is drawn at")

	// Below the split threshold the Source is the panel's own body: the body
	// scrolls, and widening back puts the window inside the new layout.
	setForcedTermSize(60, 24)
	drawUIPanel(r, state)
	for i := 0; i < 12; i++ {
		r.ViewportScrollOverlay(3)
	}
	require.Greater(t, recallOverlayOffset(r), 0, "the stacked detail's body scrolls")
	setForcedTermSize(120, 24)
	drawUIPanel(r, state)
	require.Equal(t, 0, recallOverlayOffset(r), "the body's scroll is clamped to the split layout")
	painted := strings.Join(recallPaintedOverlay(r), "\n")
	require.Contains(t, painted, "Cited")
	require.Contains(t, painted, "Source  lines 8-9", "the split detail lays Cited and Source out again")
}

// TestMemoryRecallSessionSwitchDropsTheFootersFigures pins the footer's figures
// belonging to the conversation they were read for (plan 629): a switch leaves
// them behind, so the conversation now on screen never wears the counts of the
// one the reader left — not while its own read runs, and not if that read fails.
func TestMemoryRecallSessionSwitchDropsTheFootersFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the fixture opens on s-main's figures")
	// The conversation switching in has figures of its own, read for its own
	// session tree: what the footer must not wear meanwhile is anything of the
	// conversation the reader left.
	session := newRecallReadSession(recallGrownFixture())
	state := &streamState{session: session, sessionID: "s-main"}

	switched, _, err := switchStreamSession(context.Background(), state, r, NewTracker(), "s-2")
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "s-2", state.sessionID)
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "the footer shows no figures until this conversation's own read answers")
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry for a conversation whose read has not answered")
}

// recallAwaitAnswer takes the next answer the session posted, failing the test
// when none arrives: a read that never answers is a defect, not a slow test.
func recallAwaitAnswer(t *testing.T, s *recallReadSession) memoryRecallReadMsg {
	t.Helper()
	select {
	case msg := <-s.sent:
		read, ok := msg.(memoryRecallReadMsg)
		require.True(t, ok, "the read posted %T, want a recall read", msg)
		return read
	case <-time.After(3 * time.Second):
		t.Fatal("the recall read never answered")
		return memoryRecallReadMsg{}
	}
}

// TestMemoryRecallOverlayAnswerFillsThePanel pins the answer reaching the loop:
// the figures a read answers with are the ones the open overlay and the footer
// both state, and the line that said the read was running goes with it.
func TestMemoryRecallOverlayAnswerFillsThePanel(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)

	close(gate)
	msg := recallAwaitAnswer(t, session)
	require.Equal(t, state.memoryRecallRead.seq, msg.seq, "the answer names the generation the loop is waiting for")
	require.Equal(t, "s-main", msg.sessionID)
	require.True(t, handleMemoryRecallRead(r, state, msg), "the loop applies the read it asked for")
	require.NotNil(t, state.panel.memoryRecall.recall)
	applied := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, applied, "2 cited / 4 recalled")
	require.NotContains(t, applied, "Reading memory recall…")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
}

// TestMemoryRecallReadTimeoutAndFailureKeepTheFigures pins the two failure
// shapes: a read that outruns its deadline says so where the panel opened, and a
// read that fails after one that worked keeps the figures on screen — the panel
// kept its rows and said so, the footer kept its entry.
func TestMemoryRecallReadTimeoutAndFailureKeepTheFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	previous := memoryRecallReadTimeout
	memoryRecallReadTimeout = 20 * time.Millisecond
	t.Cleanup(func() { memoryRecallReadTimeout = previous })

	// The read never answers before its deadline.
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	stuck := newRecallReadSession(recallTestFixture())
	stuck.setGate(make(chan struct{}))
	state := &streamState{session: stuck, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	msg := recallAwaitAnswer(t, stuck)
	require.ErrorIs(t, msg.err, context.DeadlineExceeded, "the read's own deadline ends it")
	require.True(t, handleMemoryRecallRead(r, state, msg))
	require.NotNil(t, state.panel, "a read that ran out of time leaves the overlay on screen")
	timedOut := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, timedOut, "Could not read memory recall.")
	require.NotContains(t, timedOut, "Reading memory recall…", "the overlay stops saying it is reading")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall)

	// A read that works, then one that fails: the figures stay and the overlay
	// says the newest read did not land.
	memoryRecallReadTimeout = previous
	r = memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	state = &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
	session.setErr(errors.New("collector exploded"))
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, 4, state.panel.memoryRecall.recall.Counts.Recalled, "the last read that worked stays on screen")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the footer keeps the figures a failed read did not replace")
	failed := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, failed, "Could not read memory recall.")
	require.Contains(t, failed, "2 cited / 4 recalled")

	// The next read that works clears the notice.
	session.setErr(nil)
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	cleared := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.NotContains(t, cleared, "Could not read memory recall.")
}

// TestMemoryRecallOverlayRefreshWhileOpen pins the open overlay following the
// conversation it is showing (plan 629 F30): a read that answers while the panel
// is open replaces its rows and the footer's figures together, the entry open on
// the detail stays open on its own row, and an entry the new read no longer
// lists returns the reader to the list inside the rows this read has.
func TestMemoryRecallOverlayRefreshWhileOpen(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	panel := state.panel
	require.NotNil(t, panel)
	openIndex := -1
	for i, entry := range panel.memoryRecall.entries {
		if entry.ID == "r1" {
			openIndex = i
		}
	}
	require.GreaterOrEqual(t, openIndex, 0)
	panel.memoryRecall.open(panel, openIndex)
	panel.cursor = 1
	panel.memoryRecall.sourceTop = 4

	// The tree grew. One read at a time: a second request while the first runs
	// starts no second read, and is served as soon as the first answers.
	session.setRecall(recallGrownFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	reads := session.readCount()
	requestMemoryRecallRead(r, state)
	recallAwaitStart(t, session)
	requestMemoryRecallRead(r, state)
	close(gate)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 3, Recalled: 5}, r.memoryRecall)
	require.Equal(t, 5, panel.memoryRecall.recall.Counts.Recalled)
	rowsGrown := strings.Join(recallPlainLines(recallPanelLayout(t, panel, 120)), "\n")
	require.Contains(t, rowsGrown, "Cited 3×", "the detail shows the citations this read knows about")
	require.Equal(t, 1, panel.cursor, "the citation the reader was on stays selected")
	require.GreaterOrEqual(t, panel.memoryRecall.detail, 0, "the entry open on the detail stays open")
	require.Equal(t, "r1", panel.memoryRecall.entries[panel.memoryRecall.detail].ID)
	require.Equal(t, -1, panel.memoryRecall.sourceTop, "the Source block follows the new read's citations")
	// The request that arrived while the read ran is served now.
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, reads+2, session.readCount())
	require.Equal(t, 1, session.maxConcurrentReads(), "one bounded read runs at a time")

	// The entry the detail showed is gone: back to the list, inside this read's
	// rows.
	shrunk := recallTestFixture()
	shrunk.Recalled = shrunk.Recalled[1:2]
	shrunk.Cited = nil
	shrunk.Counts = memory.RecallCounts{Recalled: 1, Cited: 0}
	session.setRecall(shrunk)
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, -1, panel.memoryRecall.detail, "an entry the new read no longer lists returns the reader to the list")
	require.Len(t, panel.memoryRecall.entries, 1)
	require.Equal(t, 0, panel.cursor, "the cursor lands inside the rows this read has")
	require.Equal(t, memoryRecallCounts{Cited: 0, Recalled: 1}, r.memoryRecall, "the footer follows the read that replaced the rows")
}

// TestMemoryRecallCloseAndStaleAnswersAreDropped pins the generation and the
// cancel (plan 629 F10): an answer for a generation the loop has moved past or
// for another conversation never paints, a read that brought nothing recalled
// opens nothing, and an abandoned read never reopens a closed overlay.
func TestMemoryRecallCloseAndStaleAnswersAreDropped(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)

	closeUIPanel(r, state)
	require.Nil(t, state.panel)
	close(gate)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)), "the abandoned answer is consumed")
	require.Nil(t, state.panel, "an abandoned read never reopens the overlay")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall)

	// A generation the loop has moved past, and another conversation's answer,
	// are both dropped rather than painted.
	clean := memoryRecallFooterScreen(t, 120, 40)
	clean.SetMemoryRecallCounts(0, 0)
	live := newRecallReadSession(recallTestFixture())
	other := &streamState{session: live, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, clean, other)
	recallAwaitStart(t, live)
	require.True(t, handleMemoryRecallRead(clean, other, recallAwaitAnswer(t, live)))
	seq := other.memoryRecallRead.seq
	require.True(t, handleMemoryRecallRead(clean, other, memoryRecallReadMsg{seq: seq - 1, sessionID: "s-main", recall: recallGrownFixture()}))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, clean.memoryRecall, "an answer for a generation the loop moved past is dropped")
	require.Equal(t, 2, other.panel.memoryRecall.recall.Counts.Cited)
	require.True(t, handleMemoryRecallRead(clean, other, memoryRecallReadMsg{seq: seq, sessionID: "s-other", recall: recallGrownFixture()}))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, clean.memoryRecall, "an answer for another conversation is dropped")
	require.Equal(t, 2, other.panel.memoryRecall.recall.Counts.Cited)

	// A conversation with nothing recalled opens nothing: the overlay the click
	// opened is taken back down, and the footer carries no entry.
	empty := memoryRecallFooterScreen(t, 120, 40)
	empty.SetMemoryRecallCounts(2, 4)
	nothing := newRecallReadSession(&memory.MemoryRecall{})
	quiet := &streamState{session: nothing, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, empty, quiet)
	recallAwaitStart(t, nothing)
	require.True(t, handleMemoryRecallRead(empty, quiet, recallAwaitAnswer(t, nothing)))
	require.Nil(t, quiet.panel, "a conversation with nothing recalled opens nothing")
	require.Equal(t, memoryRecallCounts{}, empty.memoryRecall)
}

// TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures pins the two halves
// together (plan 629): the figures leave with the conversation, and a read that
// fails for the one now on screen keeps nothing rather than resurrecting the
// previous conversation's numbers.
func TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the fixture opens on s-main's figures")
	session := newRecallReadSession(recallTestFixture())
	// The conversation switching in fails its read: a collector error is what the
	// footer's entry must survive as nothing at all.
	session.setErr(errors.New("collector exploded"))
	state := &streamState{session: session, sessionID: "s-main"}

	switched, _, err := switchStreamSession(context.Background(), state, r, NewTracker(), "s-2")
	require.NoError(t, err)
	require.True(t, switched)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)), "the failed read is consumed")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "a failed read leaves no figures, and none from the conversation that left")
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry while this conversation has no figures")
}

// recallPartialWindowFixture is one cited entry whose citation declared lines
// 10 to 14 while the snapshot the session was shown holds only lines 12 to 14
// of them: the collector intersects a citation's range with the entry's
// snapshot, so the declared range and the window can differ.
func recallPartialWindowFixture() *memory.MemoryRecall {
	snapshot := make([]memory.RecallSnapshotLine, 0, 20)
	for n := 1; n <= 20; n++ {
		snapshot = append(snapshot, memory.RecallSnapshotLine{
			Number: n,
			Text:   fmt.Sprintf("line %02d body", n),
		})
	}
	record := memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: 10, LineEnd: 14,
		Note: "cited from the wider range", At: "2026-12-28T09:10:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 12, EndLine: 14, Lines: snapshot[11:14]},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 100,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T09:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: snapshot},
		}},
		Cited:    []memory.CitationRecord{record},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// TestMemoryRecallSourceHeadNamesTheCitedRange pins what the Source head names:
// the range the citation itself declared — the same range the Cited row beside
// it names — never the intersection with the lines the session was shown. That
// intersection still decides what highlights and which rows draw.
func TestMemoryRecallSourceHeadNamesTheCitedRange(t *testing.T) {
	useANSI256ColorProfile(t)
	layout := recallPanelLayout(t, recallPanelFor(recallPartialWindowFixture(), 0), 120)
	lines := recallPlainLines(layout)

	head := lineWith(lines, "Source")
	require.Contains(t, head, "lines 10-14", "the Source head names the range the citation declared")
	require.NotContains(t, head, "lines 12-14", "the head never names the narrowed window as the cited range")
	// The Cited row beside it names the same range, so one screen names one
	// range: the head row and the citation row, and nothing narrowed.
	named := 0
	for _, line := range lines {
		if strings.Contains(line, "lines 10-14") {
			named++
		}
	}
	require.Equal(t, 2, named, "the Source head and the Cited row both name the declared range")
	require.NotContains(t, strings.Join(lines, "\n"), "lines 12-14", "the narrowed window is never named as the cited range")

	// The window the snapshot narrowed the range to still decides the
	// highlight: lines 12 to 14 are drawn in the accent treatment, and the
	// snapshot rows either side of them are drawn plain.
	for _, number := range []int{12, 13, 14} {
		require.Contains(t, lineWith(layout.lines, fmt.Sprintf("line %02d body", number)),
			panelTitleStyle.Render(fmt.Sprintf("%d  line %02d body", number, number)),
			"line %d is inside the window the session was shown", number)
	}
	for _, number := range []int{10, 11, 15, 16} {
		require.Contains(t, lineWith(layout.lines, fmt.Sprintf("line %02d body", number)),
			panelGlyphStyle.Render(fmt.Sprintf("%d", number))+fmt.Sprintf("  line %02d body", number),
			"line %d is context, not a cited line", number)
	}
}

// TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange pins the honest
// fallback the head's range switch used to carry: a citation the collector
// could not place in the snapshot still names the range it declared, and still
// draws no numbered line and no highlight.
func TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange(t *testing.T) {
	lines := recallPlainLines(recallPanelLayout(t, recallPanelFor(recallTestFixture(), 2), 120))
	require.Contains(t, lineWith(lines, "Source"), "lines 12-18",
		"an unplaced citation still names the range it declared")
	require.Contains(t, strings.Join(lines, "\n"), "Location not recorded. No highlight available.")
}

// TestMemoryRecallReplayDropsTheSwitchReadAndReadsAfterReplay pins the resume
// path (plan 629): a read started by a session switch is abandoned when the
// replay begins so it cannot race the replay's own store reads with its
// deadline running, and a fresh read issued once the replay has drawn fills
// the footer for the conversation on screen.
func TestMemoryRecallReplayDropsTheSwitchReadAndReadsAfterReplay(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallGrownFixture())
	session.transcript = "stored conversation"
	gate := make(chan struct{})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}

	// The switch starts its read; it is still waiting on the gate.
	requestMemoryRecallRead(r, state)
	recallAwaitStart(t, session)
	require.True(t, state.memoryRecallRead.inflight)

	cmds := newCommandController(session, r, &stubSelector{}, nil, "")
	cmds.beforeReplay = func() { state.abandonMemoryRecallRead() }
	cmds.afterReplay = func() { requestMemoryRecallRead(r, state) }
	cmds.replaySession("s-main", nil)

	// The switch's read was cancelled by the replay start, and the read the
	// replay issued after drawing is the one now waiting.
	recallAwaitStart(t, session)
	ctxs := session.contexts()
	require.Len(t, ctxs, 2)
	require.ErrorIs(t, ctxs[0].Err(), context.Canceled, "the switch's read is abandoned when the replay begins")
	require.NoError(t, ctxs[1].Err(), "the post-replay read runs with its own live deadline")

	// Let both reads answer: the abandoned generation's answer is dropped and
	// the post-replay answer fills the footer entry.
	close(gate)
	for i := 0; i < 2; i++ {
		require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	}
	require.Equal(t, memoryRecallCounts{Cited: 3, Recalled: 5}, r.memoryRecall)
	repaintPeerPanelScreen(r)
	require.GreaterOrEqual(t, r.vpMemoriesSpan.row, 0, "the post-replay read fills the footer entry")
}

// TestReplayEmptyConversationStillRunsAfterReplay pins the emptied-conversation
// shape (/rewind back past every message): a replay with nothing to draw still
// runs afterReplay, so the recall figures read then cannot outlive their rows.
func TestReplayEmptyConversationStillRunsAfterReplay(t *testing.T) {
	session := newRecallReadSession(nil)
	r := memoryRecallFooterScreen(t, 120, 40)
	cmds := newCommandController(session, r, &stubSelector{}, nil, "")
	after := 0
	cmds.afterReplay = func() { after++ }
	cmds.replaySession("s-empty", nil)
	require.Equal(t, 1, after, "an empty replay still runs the after-replay hook")
}

func recallToolCompleted(toolName string) NewMessageMsg {
	return NewMessageMsg{Msg: Message{Kind: MsgKindTool, ToolName: toolName, ToolPhase: tool.StepKindToolCompleted}}
}

func TestMemoryRecallMidTurnToolCallRefreshesFooterBeforeRunEnd(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories")
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}

	// A memory lookup completing only marks the figures dirty: the batch
	// transcript flush comes after every card, so no read is taken here.
	require.False(t, refreshMemoryRecallDuringRun(r, state, recallToolCompleted("memories_search")))
	require.True(t, state.memoryRecallRead.dirty)
	require.Equal(t, 0, state.memoryRecallRead.seq, "the completion card itself reads nothing")
	require.False(t, state.memoryRecallRead.inflight)
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories")

	// The flush lands and the model's next response starts streaming: still
	// mid-turn, with no RunEndedMsg, the footer gains the memories entry.
	require.False(t, refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "checking"}}))
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.False(t, state.memoryRecallRead.dirty)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
	repaintPeerPanelScreen(r)
	require.GreaterOrEqual(t, r.vpMemoriesSpan.row, 0)
}

func TestMemoryRecallMidTurnParallelBatchSummaryTriggers(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, ToolName: "memories_search", ToolPhase: tool.StepKindToolParallelCompleted,
	}})
	require.True(t, state.memoryRecallRead.dirty)
	require.Equal(t, 0, state.memoryRecallRead.seq)
	// A reasoning delta from the next main response is a post-flush signal too.
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: "thinking"}})
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, 1, session.readCount())
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
}

func TestMemoryRecallMidTurnCitationCardTriggers(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	refreshMemoryRecallDuringRun(r, state, recallToolCompleted(memory.MemoryCitationToolName))
	require.True(t, state.memoryRecallRead.dirty)
	require.Equal(t, 0, state.memoryRecallRead.seq)
	refreshMemoryRecallDuringRun(r, state, TokenUsageDeltaMsg{InputTokens: 10, OutputTokens: 2})
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
}

func TestMemoryRecallMidTurnSubagentSignalsDoNotClearDirty(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}

	// A subagent's parallel memory batch arrives as the private evidence
	// signal: it marks dirty, draws nothing, and is consumed here.
	require.True(t, refreshMemoryRecallDuringRun(r, state, subagentMemoryEvidenceMsg{ToolName: "memories_search"}))
	require.True(t, state.memoryRecallRead.dirty)
	require.Equal(t, 0, state.memoryRecallRead.seq)

	// The subagent's own streamed text and usage (stamped with the
	// conversation's session id, AgentID set) must not discharge dirty or
	// start a pre-flush read.
	require.False(t, refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "sub text", AgentID: "sub-1"}}))
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: "sub think", AgentID: "sub-1"}})
	refreshMemoryRecallDuringRun(r, state, TokenUsageDeltaMsg{AgentID: "sub-1", InputTokens: 100, OutputTokens: 5})
	require.True(t, state.memoryRecallRead.dirty, "a subagent signal never discharges the main agent's dirty")
	require.Equal(t, 0, state.memoryRecallRead.seq)

	// The main agent's own next response does discharge it and reads the tree.
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "main answer"}})
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.False(t, state.memoryRecallRead.dirty)
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
}

func TestMemoryRecallMidTurnNonMemorySignalsDoNotRead(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	for _, m := range []any{
		recallToolCompleted("shell"),
		recallToolCompleted("memories_list"),
		NewMessageMsg{Msg: Message{Kind: MsgKindTool, ToolName: "memories_search", ToolPhase: tool.StepKindToolStarted}},
		NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "unrelated"}},
		NewMessageMsg{Msg: Message{Kind: MsgKindUser, Content: "user row"}},
		TokenUsageDeltaMsg{InputTokens: 10, OutputTokens: 2},
		SubagentEndedMsg{AgentID: "sub-1"},
		subagentMemoryEvidenceMsg{ToolName: "shell"},
	} {
		refreshMemoryRecallDuringRun(r, state, m)
	}
	// seq and inflight change synchronously on the loop before any read goroutine runs.
	require.Equal(t, 0, state.memoryRecallRead.seq, "no memory evidence arrived, so no read is requested")
	require.False(t, state.memoryRecallRead.inflight)
	require.False(t, state.memoryRecallRead.dirty)
	require.Equal(t, 0, session.readCount())
}

func TestMemoryRecallMidTurnDirtyCoalescesInFlightAndWaitsForPostFlush(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	session := newRecallReadSession(recallTestFixture())
	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	session.setGate(gate1)
	state := &streamState{session: session, sessionID: "s-main"}

	// A read already in flight (from a panel open, a switch, or the last turn end).
	requestMemoryRecallRead(r, state)
	recallAwaitStart(t, session)
	require.Equal(t, 1, state.memoryRecallRead.seq)
	require.True(t, state.memoryRecallRead.inflight)

	// A memory card marks dirty without starting a read of its own; a user row
	// neither discharges dirty nor asks for one.
	refreshMemoryRecallDuringRun(r, state, recallToolCompleted("memories_read"))
	require.True(t, state.memoryRecallRead.dirty)
	require.False(t, state.memoryRecallRead.again)
	require.Equal(t, 1, state.memoryRecallRead.seq)
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindUser, Content: "steer"}})
	require.True(t, state.memoryRecallRead.dirty)
	require.False(t, state.memoryRecallRead.again)

	// A post-flush signal while the read is in flight remembers one follow-up
	// without starting a second goroutine; dirty is discharged by that request.
	refreshMemoryRecallDuringRun(r, state, TokenUsageDeltaMsg{InputTokens: 100, OutputTokens: 5})
	require.False(t, state.memoryRecallRead.dirty)
	require.True(t, state.memoryRecallRead.again)
	require.Equal(t, 1, state.memoryRecallRead.seq)
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: "thinking"}})
	require.True(t, state.memoryRecallRead.again)
	require.Equal(t, 1, state.memoryRecallRead.seq)

	// Let the first read finish on its gate: its answer triggers exactly one
	// follow-up read (now blocked on gate2), with no overlap.
	session.setGate(gate2)
	close(gate1)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	recallAwaitStart(t, session)
	require.False(t, state.memoryRecallRead.again)
	require.True(t, state.memoryRecallRead.inflight)
	require.Len(t, session.contexts(), 2)
	require.Equal(t, 1, session.maxConcurrentReads())
	close(gate2)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.False(t, state.memoryRecallRead.inflight)
	require.False(t, state.memoryRecallRead.dirty)
	require.Equal(t, 2, session.readCount())
	require.Equal(t, 1, session.maxConcurrentReads())
}

func TestMemoryRecallMidTurnDirtyClearedOnRunEnd(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	refreshMemoryRecallDuringRun(r, state, recallToolCompleted("memories_search"))
	require.True(t, state.memoryRecallRead.dirty)
	// RunEndedMsg owns its own read in the loop; clearing dirty here means a
	// later delta requests no extra read.
	refreshMemoryRecallDuringRun(r, state, RunEndedMsg{})
	require.False(t, state.memoryRecallRead.dirty)
	refreshMemoryRecallDuringRun(r, state, NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "after end"}})
	require.Equal(t, 0, state.memoryRecallRead.seq)
	require.Equal(t, 0, session.readCount())
}

// A new conversation's memory is brought in automatically by the engine: the
// session's memory instruction — and the manifest the collector reads — is
// frozen before the first model call, so the run's first main-agent token is
// the first moment that memory is on disk. The footer's entry must show from
// then, while the turn is still running, not from the turn's end.
func TestMemoryRecallFirstTokenReadsTheInjectedMemoryMidTurn(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories")
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}

	// A subagent's first token proves nothing about the conversation's own
	// freeze, so it reads nothing.
	refreshMemoryRecallDuringRun(r, state, FirstTokenMsg{RunID: "run-1", AgentID: "sub-1", Wait: time.Second})
	require.Equal(t, 0, state.memoryRecallRead.seq)
	require.Equal(t, 0, session.readCount())
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories")

	// The conversation's own first token: one read, requested mid-turn, and
	// the footer gains the entry while the run is still going.
	require.False(t, refreshMemoryRecallDuringRun(r, state, FirstTokenMsg{RunID: "run-1", Wait: 900 * time.Millisecond}))
	require.Equal(t, 1, state.memoryRecallRead.seq)
	recallAwaitStart(t, session)
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories", "the figures wait for the answer")
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
	repaintPeerPanelScreen(r)
	require.GreaterOrEqual(t, r.vpMemoriesSpan.row, 0)

	// Once the entry shows, a later run's first token asks for nothing more:
	// the injected set is frozen for the session, and what the model looks up
	// goes through dirty.
	refreshMemoryRecallDuringRun(r, state, FirstTokenMsg{RunID: "run-2", Wait: time.Second})
	require.Equal(t, 1, state.memoryRecallRead.seq)
	require.Equal(t, 1, session.readCount())
}

// A conversation whose first turn brought nothing in keeps asking at each
// run's first token — once per run, not per signal — so a read that failed,
// or a session whose memory arrived late, is not stuck with no entry.
func TestMemoryRecallFirstTokenRereadsWhileNothingRecalled(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(&memory.MemoryRecall{})
	state := &streamState{session: session, sessionID: "s-main"}

	refreshMemoryRecallDuringRun(r, state, FirstTokenMsg{RunID: "run-1", Wait: time.Second})
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall)
	require.NotContains(t, stripANSI(r.composerFooterText(120)), "memories")

	// The next run's first token reads again, now that memory exists.
	session.setRecall(recallTestFixture())
	refreshMemoryRecallDuringRun(r, state, FirstTokenMsg{RunID: "run-2", Wait: time.Second})
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, 2, session.readCount())
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
}
