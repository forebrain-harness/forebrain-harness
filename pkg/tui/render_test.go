package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"
)

// TestRendererMeasuresTextInOneWidthModel pins the display-width model the
// whole terminal surface is laid out and addressed in. go-runewidth reads the
// process locale when it initialises and counts every East Asian *Ambiguous*
// rune as two cells under an East Asian LANG; lipgloss (x/ansi), which measures
// the lines the renderer builds, always counts them as one and cannot be told
// otherwise. Letting the locale decide put the two one column apart on every
// row built from ◆ │ ─ ● ○ ↑ · …, which is how the picker filter came to repaint
// the character before the caret and the overlay rules came out half width.
func TestRendererMeasuresTextInOneWidthModel(t *testing.T) {
	if runewidth.DefaultCondition.EastAsianWidth {
		t.Fatal("the renderer's width model must not follow the process locale: East Asian Ambiguous runes are one cell")
	}
	// The glyphs the pickers, rules, status rows and markdown tables are drawn
	// from, plus a few ambiguous runes that arrive in model and user text.
	for _, glyph := range []rune{'◆', '│', '>', '●', '○', '─', '↑', '↓', '·', '…', '☆', '♥', '°', '“', '±'} {
		if got, want := runewidth.RuneWidth(glyph), lipgloss.Width(string(glyph)); got != want {
			t.Errorf("%q: go-runewidth says %d cells, lipgloss says %d", glyph, got, want)
		}
	}
	// Genuinely wide runes stay two cells in both models; the declaration must
	// not have flattened CJK text.
	for _, glyph := range []rune{'我', '爱', '北', '京'} {
		if got, want := runewidth.RuneWidth(glyph), lipgloss.Width(string(glyph)); got != 2 || want != 2 {
			t.Errorf("%q: go-runewidth says %d cells, lipgloss says %d, want 2 from both", glyph, got, want)
		}
	}
}

// codexUsageLimitError reproduces what reaches the terminal when a ChatGPT
// subscription's allowance is spent: an SDK error whose text is the raw HTTP
// body, carrying the normalized quota detail alongside it.
func codexUsageLimitError() error {
	body := `{"eligible_promo":null,"message":"{\"error\":{\"type\":\"usage_limit_reached\",\"message\":\"The usage limit has been reached\",\"plan_type\":\"plus\",\"resets_at\":1788543035,\"eligible_promo\":null,\"resets_in_seconds\":8899}}","plan_type":"plus","resets_at":1788543035,"resets_in_seconds":8899,"type":"usage_limit_reached"}`
	return &llm.APIError{
		StatusCode: http.StatusTooManyRequests,
		Type:       "usage_limit_reached",
		Message:    body,
		Err:        errors.New(`POST "https://chatgpt.com/backend-api/codex/responses": 429 Too Many Requests ` + body),
		RateLimit:  llm.ParseRateLimit(http.StatusTooManyRequests, body, "", time.Unix(1788543035-8899, 0)),
	}
}

// TestPrintErrorExplainsProviderRefusal guards the terminal's last error
// surface: a failed turn must read as the provider's own sentence and the HTTP
// status, never as the provider's HTTP body.
func TestPrintErrorExplainsProviderRefusal(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.PrintError(codexUsageLimitError())

	var content string
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameError {
			content = block.frame.Content
		}
	}
	if content == "" {
		t.Fatalf("no error frame was rendered: %#v", renderer.vm.blocks)
	}
	want := "The usage limit has been reached (HTTP 429 Too Many Requests)"
	if !strings.Contains(content, want) {
		t.Errorf("error frame is missing %q:\n%s", want, content)
	}
	for _, unwanted := range []string{"usage_limit_reached", "resets_in_seconds", "chatgpt.com"} {
		if strings.Contains(content, unwanted) {
			t.Errorf("error frame still shows raw transport data %q:\n%s", unwanted, content)
		}
	}
}

// A failure that is not a provider refusal keeps its own wording.
func TestPrintErrorKeepsOrdinaryErrorText(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.PrintError(errors.New("user prompt hook failed"))

	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameError && block.frame.Content == "user prompt hook failed" {
			return
		}
	}
	t.Fatalf("ordinary error text was rewritten: %#v", renderer.vm.blocks)
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

func renderAssistantMarkdown(raw string) string {
	return renderAssistantMarkdownWithWidth(raw, 0, DiffThemeUnknown)
}

// A refusal with words draws them as the card's body: a refused call never
// ran, so its Content is empty (the shell-refusal reality) and the words
// riding the meta are the only sentence the card has. A refusal without
// words keeps the card it always had — the placeholder, and nothing new
// (plan 154).
func TestDeniedToolCardBodyCarriesTheUsersWords(t *testing.T) {
	withWords := stripANSI(strings.Join(renderFrameLines(Frame{
		Kind: FrameTool, Title: "shell", Final: true,
		ToolMeta: tool.ToolMeta{Status: "denied", DenyFeedback: "改成移到 trash/"},
	}, 100, DiffThemeDark, 0), "\n"))
	if !strings.Contains(withWords, "改成移到 trash/") {
		t.Fatalf("denied card body lost the user's words:\n%s", withWords)
	}
	if strings.Contains(withWords, "(no output)") {
		t.Fatalf("denied card with words still shows the placeholder:\n%s", withWords)
	}

	withoutWords := stripANSI(strings.Join(renderFrameLines(Frame{
		Kind: FrameTool, Title: "shell", Final: true,
		ToolMeta: tool.ToolMeta{Status: "denied"},
	}, 100, DiffThemeDark, 0), "\n"))
	if !strings.Contains(withoutWords, "(no output)") {
		t.Fatalf("denied card without words lost its placeholder:\n%s", withoutWords)
	}
}

// A delivery card is its head alone (tool.ToolStepHeadOnly, owner 2026-12-02):
// the verb and the file names, and no output area under them in any state —
// not the rows a present_files step recorded, not its error, not the "(no
// output)" placeholder an empty body would otherwise earn, and not the body a
// row stored before this rule.
func TestPresentFilesCardIsItsHeadAlone(t *testing.T) {
	files := []any{map[string]any{"path": "out/report.md"}, map[string]any{"path": "out/charts.xlsx"}}
	for _, tc := range []struct {
		name, status, content, head string
	}{
		{"done", "completed", "- **report.md** markdown 2.0 KB `out/report.md`", "Delivered report.md +1"},
		{"running", "running", "", "Delivering report.md +1"},
		{"failed", "failed", "**error** (present_files)\n\n```\nout/charts.xlsx is a directory\n```", "Failed to deliver report.md +1"},
		{"empty body", "completed", "", "Delivered report.md +1"},
	} {
		painted := stripANSI(strings.Join(renderFrameLines(Frame{
			Kind: FrameTool, Title: "present_files", Final: tc.status != "running", Content: tc.content,
			ToolMeta: tool.ToolMeta{ToolName: "present_files", Status: tc.status, Input: map[string]any{"files": files}},
		}, 100, DiffThemeDark, 0), "\n"))
		if !strings.Contains(painted, tc.head) {
			t.Fatalf("%s: the head %q is missing:\n%s", tc.name, tc.head, painted)
		}
		for _, leaked := range []string{"(no output)", "`out/report.md`", "is a directory", "**error**"} {
			if strings.Contains(painted, leaked) {
				t.Fatalf("%s: the body %q leaked under a head-only card:\n%s", tc.name, leaked, painted)
			}
		}
	}
}

// mcpOutputSectionText extracts the fenced block following an "output:" heading
// and unwraps a recognized MCP envelope. Unrecognized bodies remain verbatim so
// callers can show tool output that does not use MCP content blocks.
func mcpOutputSectionText(content string) string {
	raw := mcpOutputSectionBody(content)
	if raw == "" {
		return ""
	}
	return extractMCPToolOutputText(raw)
}

// renderSkillInstallLines renders one install card the way the viewport does.
func renderSkillInstallLines(f Frame) string {
	return stripANSI(strings.Join(renderFrameLines(f, 100, DiffThemeDark, 0), "\n"))
}

// A running install says what it is doing and how long it has been doing it;
// the elapsed time is what tells the user the fetch is still alive, since the
// phase itself can stand still for the whole clone.
func TestSkillInstallCardReportsPhaseAndElapsedWhileRunning(t *testing.T) {
	text := renderSkillInstallLines(Frame{
		Kind:     FrameSkillInstall,
		StepID:   "skill-install:1",
		Title:    "samber/cc-skills-golang",
		Summary:  "installing",
		Content:  "downloading the package",
		Duration: 17 * time.Second,
	})
	for _, want := range []string{"installing", "samber/cc-skills-golang", "downloading the package", "17s"} {
		if !strings.Contains(text, want) {
			t.Fatalf("running install card %q missing %q", text, want)
		}
	}
}

// The finished card replaces the running one in place, so it has to carry the
// whole result: what landed and how to reach it.
func TestSkillInstallCardReportsResultWhenFinished(t *testing.T) {
	text := renderSkillInstallLines(Frame{
		Kind:    FrameSkillInstall,
		StepID:  "skill-install:1",
		Title:   "samber/cc-skills-golang",
		Summary: "installed 2 skills",
		Content: "names: golang-cli, golang-testing\nnote: applies to a new session",
		Final:   true,
	})
	for _, want := range []string{"installed 2 skills", "names: golang-cli, golang-testing", "applies to a new session"} {
		if !strings.Contains(text, want) {
			t.Fatalf("finished install card %q missing %q", text, want)
		}
	}
}

// A failed install still closes its card: the running block is the same block,
// and an unfinished one would animate forever.
func TestSkillInstallCardReportsFailure(t *testing.T) {
	text := renderSkillInstallLines(Frame{
		Kind:    FrameSkillInstall,
		StepID:  "skill-install:1",
		Title:   "samber/cc-skills-golang",
		Summary: skillInstallFailedSummary,
		Content: skill.ErrGitMissing.Error(),
		Final:   true,
	})
	if !strings.Contains(text, skillInstallFailedSummary) || !strings.Contains(text, skill.ErrGitMissing.Error()) {
		t.Fatalf("failed install card %q does not report the failure", text)
	}
}

// Every checkpoint of one install owns the same block: the transcript must end
// up with a single card per install, not one line per checkpoint.
func TestSkillInstallCheckpointsReplaceOneBlock(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	for _, phase := range []string{"preparing", "downloading the package", "loading into the catalog"} {
		renderer.RenderFrame(Frame{
			Kind:    FrameSkillInstall,
			StepID:  "skill-install:1",
			Title:   "openai/skills",
			Summary: "installing",
			Content: phase,
		})
	}
	renderer.RenderFrame(Frame{
		Kind:    FrameSkillInstall,
		StepID:  "skill-install:1",
		Title:   "openai/skills",
		Summary: "installed pptx",
		Final:   true,
	})
	blocks := 0
	var last Frame
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSkillInstall {
			blocks++
			last = block.frame
		}
	}
	if blocks != 1 {
		t.Fatalf("expected one install card, got %d", blocks)
	}
	if !last.Final || last.Summary != "installed pptx" {
		t.Fatalf("card did not settle on the install result: %+v", last)
	}
}

// An install fails for reasons only the underlying tool can name, so the card
// shows git's message exactly as it arrived — no headline, no advice, nothing
// dropped.
func TestSkillInstallCardShowsTheOriginalError(t *testing.T) {
	raw := "git [clone --depth 1 https://example.invalid/x.git repo]: fatal: unable to access: LibreSSL SSL_connect: SSL_ERROR_SYSCALL"
	text := renderSkillInstallLines(Frame{
		Kind:    FrameSkillInstall,
		StepID:  "skill-install:1",
		Title:   "example/x",
		Summary: skillInstallFailedSummary,
		Content: raw,
		Final:   true,
	})
	for _, want := range []string{"SSL_ERROR_SYSCALL", "clone --depth 1", "unable to access"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the card dropped part of the original error %q: %q", want, text)
		}
	}
}

// TestComposerStatusLineIsOneControlFreeRow pins the property the composer's
// live status row lost once a model-written plan label reached it: a tab or a
// newline in the text must not survive into the painted row, and the row must
// stay one column short of the terminal width so it can never spill onto the
// spacer row below it.
func TestComposerStatusLineIsOneControlFreeRow(t *testing.T) {
	r := &Renderer{}
	const width = 60
	out := r.renderComposerStatusLine("Tasks 0/5 implement\tregistry\nfreeze 177 tools", width)
	if hasCursorMovingByte(out) {
		t.Fatalf("status row carries a cursor-moving byte: %q", out)
	}
	if w := paintedRowDisplayWidth(out); w > width-1 {
		t.Fatalf("status row paints %d columns, budget is %d: %q", w, width-1, out)
	}
	if !strings.Contains(out, "implement registry freeze") {
		t.Fatalf("the fold must keep the label's words: %q", out)
	}
}

// TestWorkedStatusLineTruncatesAnOverWideLabel guards the other producer that
// used to return over-wide text verbatim: a label longer than the row is cut
// at the row budget instead of spilling onto the row below.
func TestWorkedStatusLineTruncatesAnOverWideLabel(t *testing.T) {
	const width = 20
	got := workedStatusLine("a very long working label that overflows", width)
	if hasCursorMovingByte(got) {
		t.Fatalf("worked row carries a cursor-moving byte: %q", got)
	}
	if w := paintedRowDisplayWidth(got); w > width {
		t.Fatalf("worked row paints %d columns on a %d-column row: %q", w, width, got)
	}
	if !strings.HasPrefix(got, "─ ") {
		t.Fatalf("a truncated worked row must keep its rule prefix: %q", got)
	}
	// The normal branch still draws the rule out to the full row width.
	full := workedStatusLine("short", 30)
	if w := paintedRowDisplayWidth(full); w != 30 {
		t.Fatalf("a short label's worked row must fill the row, got %d columns: %q", w, full)
	}
}

// selfContainedRows must hand back a table whose every row opens the style it
// is drawn in and ends in the default state, without touching the caller's
// slice, the row count, or the visible text.
func TestSelfContainedRowsOpensCarriedStylesOnEachRow(t *testing.T) {
	rows := []string{
		"\x1b[1;38;5;214mlong coloured header that wraps onto",
		"a second row\x1b[0m and plain text again",
	}
	got := selfContainedRows(rows)
	if len(got) != len(rows) {
		t.Fatalf("row count changed: %d -> %d", len(rows), len(got))
	}
	if want := "\x1b[1;38;5;214mlong coloured header that wraps onto\x1b[0m"; got[0] != want {
		t.Fatalf("row 0 = %q, want %q", got[0], want)
	}
	// The carry sits at the very start of the row: continuation prefixes were
	// drawn inside the open style when the transcript painted sequentially.
	if want := "\x1b[1;38;5;214ma second row\x1b[0m and plain text again"; got[1] != want {
		t.Fatalf("row 1 = %q, want %q", got[1], want)
	}
	// The caller's slice is untouched.
	if rows[0] != "\x1b[1;38;5;214mlong coloured header that wraps onto" {
		t.Fatalf("input row 0 was modified: %q", rows[0])
	}
	// Stacked openers replay in order; the visible text is byte-identical.
	for i := range rows {
		if stripANSI(got[i]) != stripANSI(rows[i]) {
			t.Fatalf("row %d visible text changed: %q -> %q", i, stripANSI(rows[i]), stripANSI(got[i]))
		}
		if sgrStateAfter(got[i]) != "" {
			t.Fatalf("row %d leaves SGR %q in effect", i, sgrStateAfter(got[i]))
		}
	}
}

func TestSelfContainedRowsLeavesCleanTablesAlone(t *testing.T) {
	rows := []string{
		"\x1b[38;5;214mred\x1b[0m plain tail",
		"second row, no ANSI",
		"",
		"\x1b[2m dimmed \x1b[0m",
	}
	if got := selfContainedRows(rows); &got[0] != &rows[0] {
		t.Fatalf("an already self-contained table must be returned unchanged, got %q", got)
	}
}

func TestSelfContainedRowsStopsCarryingAfterAnInRowReset(t *testing.T) {
	rows := []string{
		"\x1b[38;5;214mred\x1b[0m plain",
		"next row opens fresh",
	}
	got := selfContainedRows(rows)
	if got[1] != rows[1] {
		t.Fatalf("a row after an in-row reset must not reopen the old style: %q", got[1])
	}
}

func TestSelfContainedRowsDecoratesNoBlankRows(t *testing.T) {
	rows := []string{
		"\x1b[38;5;214ma wrapped colour",
		"",
		"   ",
		"tail\x1b[0m",
	}
	got := selfContainedRows(rows)
	if got[1] != "" || got[2] != "   " {
		t.Fatalf("blank rows must not carry sequences: %q / %q", got[1], got[2])
	}
	if want := "\x1b[38;5;214mtail\x1b[0m"; got[3] != want {
		t.Fatalf("row 3 = %q, want %q", got[3], want)
	}
}

func TestSelfContainedRowsIsIdempotentAndDedupsRepeats(t *testing.T) {
	rows := []string{
		"\x1b[38;5;214mA\x1b[38;5;214m B",
		"C\x1b[0m",
	}
	got := selfContainedRows(rows)
	// The repeated opener is applied once on replay, like the terminal would.
	if want := "\x1b[38;5;214mC\x1b[0m"; got[1] != want {
		t.Fatalf("row 1 = %q, want %q", got[1], want)
	}
	again := selfContainedRows(got)
	if !slices.Equal(again, got) {
		t.Fatalf("normalising self-contained rows must be idempotent: %q -> %q", got, again)
	}
}

// A page answered before the TUI starts hands the terminal over the moment it
// has an answer, so it must not read past it: a user who answers and starts
// typing in one burst would otherwise lose what they typed to the page.
func TestStandaloneReviewLeavesTypeAheadForTheTUI(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.Write([]byte("\x1b[B\rhello")); err != nil {
		t.Fatal(err)
	}
	w.Close()

	sel := newStandaloneRawSelector(r, io.Discard)
	idx, ok, err := sel.Review("Apply this choice?", nil, []string{"Quit", "Apply"}, 0)
	if err != nil || !ok || idx != 1 {
		t.Fatalf("Review = (%d, %v, %v), want the second action", idx, ok, err)
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read the rest: %v", err)
	}
	if string(rest) != "hello" {
		t.Fatalf("the page consumed the type-ahead: %q left, want %q", rest, "hello")
	}
}

func TestToolOutputBlockKeepsOneForegroundDespiteCommandColours(t *testing.T) {
	out := formatToolOutputBlock("plain \x1b[0mafter reset\n\x1b[97mbright white\x1b[39m tail", termWidthOrDefault())
	for _, seq := range []string{"\x1b[0mafter", "\x1b[97m", "\x1b[39m"} {
		if strings.Contains(out, seq) {
			t.Fatalf("command colour %q survived into the output block: %q", seq, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, thinkingColor) {
			t.Fatalf("row not painted in the output colour: %q", line)
		}
	}
}

// TestToolOutputBlockKeepsTheNoOutputPlaceholderFaint pins that stripping the
// command's colours does not also strip the renderer's own styling: the
// "(no output)" placeholder its callers render faint stays faint.
func TestToolOutputBlockKeepsTheNoOutputPlaceholderFaint(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	placeholder := lipgloss.NewStyle().Faint(true).Render(toolNoOutputText)
	if !strings.Contains(placeholder, "\x1b[2m") {
		t.Fatalf("test setup: faint placeholder carries no faint code: %q", placeholder)
	}
	out := formatToolOutputBlock(placeholder, termWidthOrDefault())
	if !strings.Contains(out, placeholder) {
		t.Fatalf("placeholder lost its faint style: %q", out)
	}
	if !strings.HasPrefix(out, thinkingColor) || !strings.Contains(stripANSI(out), "└ "+toolNoOutputText) {
		t.Fatalf("placeholder not drawn as an output row: %q", out)
	}
	// Command output that merely contains the words keeps the one-colour rule.
	cmd := formatToolOutputBlock("\x1b[31mfailed\x1b[0m (no output)", termWidthOrDefault())
	if strings.Contains(cmd, "\x1b[31m") || strings.Contains(cmd, "\x1b[2m") {
		t.Fatalf("command output kept or gained styling: %q", cmd)
	}
}

// A user_interaction card's header says only that the user was asked: what it
// asked is the body's business, so the target stays empty however long the
// questions are.
func TestUserInteractionCardHeaderCarriesOnlyTheVerb(t *testing.T) {
	meta := tool.ToolMeta{Status: "completed", Input: map[string]any{"questions": []any{
		map[string]any{"header": "Triggers"},
		map[string]any{"question": "What should the greeting look like when the user says hi first thing in the morning?"},
	}}}
	action, target, _ := toolDisplayParts(Frame{Kind: FrameTool, Title: "user_interaction", ToolMeta: meta, Final: true}, "", "")
	if action != "Asked user" {
		t.Fatalf("action = %q", action)
	}
	if target != "" {
		t.Fatalf("target = %q, want the questions kept out of the header", target)
	}
}

// The lsp card's title names the operation and what it was pointed at: the
// symbol when one was given, the query for workspace searches, otherwise the
// file (shortened like a read_file path) with its line.
func TestToolDisplayPartsLSP(t *testing.T) {
	input := func(extra map[string]any) tool.ToolMeta {
		in := map[string]any{"operation": "definition"}
		for k, v := range extra {
			in[k] = v
		}
		return tool.ToolMeta{Input: in}
	}

	running, target, _ := toolDisplayParts(Frame{Kind: FrameTool, Title: "lsp", ToolMeta: tool.ToolMeta{Status: "running", Input: map[string]any{"operation": "definition", "symbol": "Query"}}}, "", "")
	if running != "Looking up" || target != "definition Query" {
		t.Fatalf("running = (%q, %q), want Looking up / definition Query", running, target)
	}

	completed, target, _ := toolDisplayParts(Frame{Kind: FrameTool, Title: "lsp", Final: true, ToolMeta: input(map[string]any{"query": "auth.Loop"})}, "", "")
	if completed != "Looked up" || target != "definition auth.Loop" {
		t.Fatalf("query target = (%q, %q), want Looked up / definition auth.Loop", completed, target)
	}

	failed, _, _ := toolDisplayParts(Frame{Kind: FrameTool, Title: "lsp", ToolMeta: tool.ToolMeta{Status: "failed", Input: map[string]any{"operation": "hover", "file_path": "/repo/main.go", "line": 12}}}, "", "")
	if failed != "Failed to look up" {
		t.Fatalf("failed action = %q, want Failed to look up", failed)
	}

	cwd := t.TempDir()
	p := filepath.Join(cwd, "main.go")
	_, target, _ = toolDisplayParts(Frame{Kind: FrameTool, Title: "lsp", Final: true, ToolMeta: tool.ToolMeta{Input: map[string]any{"operation": "hover", "file_path": p, "line": 12}}}, "", cwd)
	if target != "hover main.go:12" {
		t.Fatalf("file target = %q, want hover main.go:12 (shortened like read_file)", target)
	}

	if phrase := failedActionPhrase("lsp"); phrase != "look up" {
		t.Fatalf("failedActionPhrase(lsp) = %q, want look up", phrase)
	}
}

// An edit card carries its diagnostics section after the turn diff: the card
// then shows one summary line under the diff and the section's problem lines
// indented like diff rows. Long cards fold through the existing foldBlock, so
// nothing here is cut to a row budget on purpose.
func TestTurnDiffCardShowsDiagnostics(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	withDiag := sampleTurnDiffFacts(t, event.LSPDiagnosticsSummary{
		New: 2, Files: 1,
		Items: []event.LSPDiagnostic{
			{Path: "internal/foo/bar.go", Severity: "error", Line: 12, Column: 6, Message: "missing return", Source: "gopls", Code: "syntax"},
			{Path: "internal/foo/bar.go", Severity: "warning", Line: 30, Column: 1, Message: "unused variable"},
		},
	})
	block, ok := renderTurnDiffCard(withDiag, DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected render to succeed")
	}
	plain := stripANSI(block)
	if !strings.Contains(plain, "  └ Found 2 new diagnostic issues in 1 file") {
		t.Fatalf("diagnostics summary line missing:\n%s", plain)
	}
	for _, want := range []string{
		"    internal/foo/bar.go",
		"      error 12:6 missing return [gopls syntax]",
		"      warning 30:1 unused variable",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("problem row %q missing:\n%s", want, plain)
		}
	}
	// The diff's own summary stays first.
	if !strings.HasPrefix(block, "  └ Added 2 lines, removed 1 line") {
		t.Fatalf("turn-diff summary must stay the card's first line:\n%s", plain)
	}

	// Singular counts keep their singular nouns.
	singular := sampleTurnDiffFacts(t, event.LSPDiagnosticsSummary{
		New: 1, Files: 1,
		Items: []event.LSPDiagnostic{
			{Path: "internal/foo/bar.go", Severity: "error", Line: 12, Column: 6, Message: "missing return", Source: "gopls", Code: "syntax"},
		},
	})
	block, ok = renderTurnDiffCard(singular, DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected singular render to succeed")
	}
	if plain := stripANSI(block); !strings.Contains(plain, "  └ Found 1 new diagnostic issue in 1 file") {
		t.Fatalf("singular summary line missing:\n%s", plain)
	}

	// A pending-only summary names itself instead of a count.
	pending := sampleTurnDiffFacts(t, event.LSPDiagnosticsSummary{
		PendingFiles: []string{"internal/foo/bar.go"},
	})
	block, ok = renderTurnDiffCard(pending, DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected pending render to succeed")
	}
	if plain := stripANSI(block); !strings.Contains(plain, "  └ Diagnostics pending") {
		t.Fatalf("pending summary line missing:\n%s", plain)
	}

	// Without diagnostics facts the card keeps its diff-only shape.
	block, ok = renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected diff-only render to succeed")
	}
	if plain := stripANSI(block); strings.Contains(plain, "diagnostic") {
		t.Fatalf("no diagnostics facts, no diagnostics rows:\n%s", plain)
	}
}

// An edit whose diff quotes a code fence within the three context lines around
// the change escalates the turn-diff fence past three backticks; the card
// renders from the facts and keeps the quoted block readable.
func TestRenderTurnDiffCard_RendersAnEscalatedFence(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "edit_file",
		Input:    map[string]any{"file_path": "/w/docs/plan.md"},
		Output: map[string]any{"turn_diff": event.Summary{
			Path: "/w/docs/plan.md", Added: 1, Deleted: 1,
			UnifiedDiff: "@@ -2,7 +2,7 @@\n # Plan\n \n ```bash\n-make build\n+make build test\n ```\n tail",
		}},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	if !strings.Contains(body, "````diff") {
		t.Fatalf("the formatter did not escalate the fence:\n%s", body)
	}
	block, ok := renderTurnDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatalf("an escalated-fence turn diff must render as a diff card:\n%s", body)
	}
	plain := stripANSI(block)
	for _, want := range []string{"```bash", "+ make build test", "  tail"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("diff row %q missing from the card:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "turn diff:") {
		t.Fatalf("the card fell back to the raw body:\n%s", plain)
	}
}

// An edit whose diff quotes this card's own diagnostics format must not be read
// as diagnostics. A unified diff's context lines are " " + the file's text, and
// the old reader trimmed them before matching the header — so a file that
// documents the section (a note, a bug report, the card format itself) invented
// a count the tool never reported, and a ```text block further down supplied
// the "problem lines". The section is read from tool.FileDiff.Rest, the body
// after the turn diff, which is what the writer fills.
func TestRenderTurnDiffCardIgnoresDiagnosticsTextInsideTheDiff(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	// The hunk's context holds both shapes the reader looks for.
	turnDiff := event.Summary{
		Path:    "/w/notes.md",
		Added:   1,
		Deleted: 1,
		UnifiedDiff: "@@ -1,6 +1,6 @@\n" +
			" # Card format\n" +
			" lsp diagnostics: 2 new in 1 file\n" +
			" \n" +
			" ```text\n" +
			"-old note\n" +
			"+new note\n" +
			" ```\n",
	}
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "edit_file",
		Input:    map[string]any{"file_path": "/w/notes.md"},
		Output:   map[string]any{"turn_diff": turnDiff},
	}
	block, ok := renderTurnDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatalf("an escalated-fence turn diff must render as a diff card:\n%+v", evt)
	}
	plain := stripANSI(block)
	if strings.Contains(plain, "Found 2 new diagnostic issues") {
		t.Fatalf("the diff's own context lines were read as a diagnostics section:\n%s", plain)
	}
	// The diff's summary is the card's only └ row without a section.
	if got := strings.Count(plain, "  └ "); got != 1 {
		t.Fatalf("card has %d └ rows, want just the turn-diff summary:\n%s", got, plain)
	}

	// A real diagnostics summary still renders, and the quoted text cannot
	// outrank the tool's own report.
	evt.Output = map[string]any{
		"turn_diff": turnDiff,
		"lsp_diagnostics": event.LSPDiagnosticsSummary{
			New:   1,
			Files: 1,
			Items: []event.LSPDiagnostic{{
				Path: "/w/notes.md", Line: 3, Column: 1,
				Severity: "error", Message: "missing return",
			}},
		},
	}
	block, ok = renderTurnDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatalf("an escalated-fence turn diff must render as a diff card:\n%+v", evt)
	}
	plain = stripANSI(block)
	for _, want := range []string{
		"  └ Found 1 new diagnostic issue in 1 file",
		"      error 3:1 missing return",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("real diagnostics row %q missing:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "Found 2 new diagnostic issues") {
		t.Fatalf("the quoted header outranked the tool's own report:\n%s", plain)
	}
}

// The normalizer's "inside a fence" test follows the renderer's character and
// length rules, so a fence the body quotes and a ~~~ fence both keep their
// state. The prefix test it replaced flipped on any "```" line: the quoted
// fragment started a new "fence", and the code after the block kept an indent
// the prose no longer had.
//
// The third case is the anchor for the rule this tracker deliberately does not
// take from the renderer: indentation is not part of it, because a fence nested
// in a list item sits past four spaces and is still a fence.
func TestNormalizeAssistantTextIgnoresFencesInsideABlock(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "backticks quoted inside a longer fence",
			raw: "Here is the doc:\n\n" +
				"    ````markdown\n" +
				"    # Title\n" +
				"    ```bash\n" +
				"    make build\n" +
				"    ```\n" +
				"    done\n" +
				"    ````",
			want: "Here is the doc:\n\n" +
				"````markdown\n" +
				"    # Title\n" +
				"    ```bash\n" +
				"    make build\n" +
				"    ```\n" +
				"    done\n" +
				"````",
		},
		{
			name: "tilde fence",
			raw: "Here is the doc:\n\n" +
				"    ~~~\n" +
				"    code\n" +
				"    ~~~\n" +
				"    done",
			want: "Here is the doc:\n\n" +
				"~~~\n" +
				"    code\n" +
				"~~~\n" +
				"done",
		},
		{
			name: "fence indented past four spaces",
			raw:  "    before\n\n    ```go\n        fmt.Println(\"x\")\n    ```\n\n    after",
			want: "before\n\n```go\n        fmt.Println(\"x\")\n```\n\nafter",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAssistantText(tc.raw); got != tc.want {
				t.Fatalf("unexpected normalized text:\nwant=%q\ngot =%q", tc.want, got)
			}
		})
	}
}

// A card whose facts carry no turn diff stays out of the diff renderer: a
// shell card, a file card with no hunk body, and no facts at all hold no turn
// diff for the card to read.
func TestRenderTurnDiffCard_RejectsNonTurnDiffBody(t *testing.T) {
	cases := map[string]*tool.CardFacts{
		"shell facts": factsOfEvent(t, tool.StepEvent{
			Kind: event.RunEventToolCompleted, ToolName: "shell",
			Output: map[string]any{"stdout": "hello", "exit_code": 0},
		}),
		"file without a hunk body": factsOfEvent(t, tool.StepEvent{
			Kind: event.RunEventToolCompleted, ToolName: "edit_file",
			Input:  map[string]any{"file_path": "/x"},
			Output: map[string]any{"turn_diff": event.Summary{Path: "/x", Added: 1, Deleted: 0}},
		}),
		"no facts": nil,
	}
	for name, facts := range cases {
		if block, ok := renderTurnDiffCard(facts, DiffThemeDark, termWidthOrDefault()); ok {
			t.Fatalf("%s rendered as a turn-diff card:\n%s", name, block)
		}
	}
}

// A shell card's stdout that quotes a code fence escalates the fence around it,
// so the section reader must close on a fence of the same length. Matching any
// "```" prefix ended the stream at the quoted fence and dropped everything
// after it; the stderr section that follows must still be found.
func TestExtractFencedSectionKeepsStdoutWhenFenceEscalates(t *testing.T) {
	stdout := "```bash\nmake build\n```\ntail after the fence"
	stderr := "warning: one"
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output:   map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": 1},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	if !strings.Contains(body, "````text") {
		t.Fatalf("the formatter did not escalate the stdout fence:\n%s", body)
	}
	sections := toolOutputSections(body)
	if len(sections) != 2 {
		t.Fatalf("sections = %d, want stdout and stderr:\n%s", len(sections), body)
	}
	if sections[0] != stdout {
		t.Fatalf("stdout section = %q, want the whole stream:\n%s", sections[0], body)
	}
	if sections[1] != stderr {
		t.Fatalf("stderr section = %q, want %q:\n%s", sections[1], stderr, body)
	}
}

// A problem message wider than the terminal wraps inside the card instead of
// running past the edge, where the painter cut it: every row fits the painted
// width, the continuation rows hang under the problem, and the whole message
// survives.
func TestTurnDiffCardWrapsLongDiagnostics(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	const width = 80
	message := "Type '{ 'nav.chat': string; 'nav.tasks': string; 'nav.agents': string; " +
		"'nav.memories': string; 'nav.settings': string; 'nav.aria': string; 'nav.toggle': string; } " +
		"is missing the following properties from type 'Messages': 'chat.compaction.running', 'chat.compaction.done'"
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "edit_file",
		Input:    map[string]any{"file_path": "/repo/internal/foo/bar.go"},
		Output: map[string]any{
			"turn_diff": sampleTurnDiffSummary(),
			"lsp_diagnostics": event.LSPDiagnosticsSummary{
				New: 1, Files: 1,
				Items: []event.LSPDiagnostic{{
					Path: "frontend/src/locales/index.ts", Line: 980, Column: 7,
					Severity: "error", Message: message, Source: "ts", Code: "2739",
				}},
			},
		},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	lines, _ := renderFrameLinesWithAgents(Frame{
		Kind: FrameTool, Title: "edit_file", Final: true,
		Content: body, Facts: factsOfEvent(t, evt), ToolMeta: tool.BuildToolMeta(evt),
	}, width, DiffThemeDark, 0)

	problem := -1
	for i, line := range lines {
		if fitted := fitPaintRow(line, width); fitted != line {
			t.Fatalf("row %d is wider than %d columns and gets cut:\n%q\n%q", i, width, line, fitted)
		}
		if strings.HasPrefix(stripANSI(line), "      error 980:7 Type") {
			problem = i
		}
	}
	if problem < 0 {
		t.Fatalf("problem row missing:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
	var joined []string
	for _, line := range lines[problem:] {
		plain := stripANSI(line)
		if line != lines[problem] && !strings.HasPrefix(plain, "      ") {
			break
		}
		joined = append(joined, strings.TrimSpace(plain))
	}
	if len(joined) < 2 {
		t.Fatalf("long message should wrap onto continuation rows:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
	if got, want := strings.Join(joined, " "), "error 980:7 "+message+" [ts 2739]"; got != want {
		t.Fatalf("wrapped message lost text:\ngot  %q\nwant %q", got, want)
	}
}

// A subagent card's body is content text, and content text is never dimmed:
// the card used to paint every row Faint, which the surface's own rules forbid.
func TestSubagentCardBodyIsFullBrightness(t *testing.T) {
	// Styles only render under a color profile; the test writer is not a TTY,
	// so pin one for the duration of the assertion.
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	var buf bytes.Buffer
	r := NewRenderer(&buf, &buf)
	r.renderFanout(Frame{
		Kind:    FrameFanout,
		StepID:  "fanout-bright",
		Final:   true,
		Summary: "Ran 2 general-purpose tasks 1 done, 1 failed",
		Content: "\x1b[32m✓\x1b[0m 任务16 migrate 导入\n  └ shell gofmt -l pkg cmd\n    … +30 tool uses\n" +
			"\x1b[31m✗\x1b[0m 任务17 扩展目录\n  上游连接中断（EOF）\n",
		FanoutLineAgents: []string{"subagent-8c5c", "subagent-8c5c", "subagent-8c5c", "subagent-37aa", "subagent-37aa"},
	})
	out := buf.String()
	if strings.Contains(out, "\x1b[2m") {
		t.Fatalf("card body is dimmed:\n%q", out)
	}
	plain := stripANSI(out)
	for _, want := range []string{"任务16 migrate 导入", "✗ 任务17 扩展目录", "… +30 tool uses"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("card lost the row %q:\n%s", want, plain)
		}
	}
}

// A subagent card still at work must not look like a finished tool card: its
// header is a steady orchid rather than the settled amber, and only its dot
// moves, breathing with the spinner phase. Once settled it is amber again.
func TestRunningSubagentCardBreathesWithASteadyHeader(t *testing.T) {
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	header := func(final bool, phase int, theme DiffTheme) string {
		var buf bytes.Buffer
		r := NewRenderer(&buf, &buf)
		r.spinnerPhase = phase
		r.diffTheme = theme
		r.renderFanout(Frame{
			Kind:    FrameFanout,
			StepID:  "fanout-breath",
			Final:   final,
			Summary: "Running 1 plan task in background…",
			Content: "复核待办分栏抽屉方案",
		})
		return strings.SplitN(buf.String(), "\n", 2)[0]
	}
	dotColor := func(line string) string {
		return strings.SplitN(strings.TrimPrefix(line, "\x1b["), "m", 2)[0]
	}
	const summary = "Running 1 plan task in background…"

	dim, peak := header(false, 0, DiffThemeDark), header(false, 12, DiffThemeDark)
	for _, line := range []string{dim, peak} {
		if !strings.HasSuffix(line, " \x1b[1;38;5;170m"+summary+"\x1b[0m") {
			t.Fatalf("running header is not one steady orchid run:\n%q", line)
		}
	}
	if got := dotColor(dim); got != "1;38;5;96" {
		t.Fatalf("resting dot = %q, want the dim mauve", got)
	}
	if got := dotColor(peak); got != "1;38;5;213" {
		t.Fatalf("peak dot = %q, want the soft pink", got)
	}
	if got := header(false, 24, DiffThemeDark); got != dim {
		t.Fatalf("breath does not loop after one cycle:\n%q\n%q", got, dim)
	}
	if light := header(false, 0, DiffThemeLight); !strings.HasSuffix(light, " \x1b[1;38;5;127m"+summary+"\x1b[0m") {
		t.Fatalf("light running header is not the deep magenta:\n%q", light)
	}

	settled := header(true, 12, DiffThemeDark)
	if want := "\x1b[1;38;5;214m●\x1b[0m \x1b[1;38;5;214m" + summary + "\x1b[0m"; settled != want {
		t.Fatalf("settled header = %q, want %q", settled, want)
	}
}

// The breath only shows if the running card is repainted as the phase moves:
// the block cache must not serve a running card's old dot, and the view must
// count the card as live so the animation ticker keeps painting it — even
// before any task has a clock to walk.
func TestRunningSubagentCardRepaintsWithThePhase(t *testing.T) {
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	running := Frame{Kind: FrameFanout, StepID: "fanout-live", Summary: "Starting 1 task in background…", Content: "复核方案"}
	b := &viewBlock{frame: running}
	first := strings.Join(renderBlockFull(b, 80, DiffThemeDark, 0), "\n")
	second := strings.Join(renderBlockFull(b, 80, DiffThemeDark, 12), "\n")
	if first == second {
		t.Fatalf("running card was served from cache across phases:\n%q", first)
	}

	r := NewRenderer(io.Discard, io.Discard)
	r.vm.blocks = []*viewBlock{{frame: running}}
	if !r.hasLiveBlockLocked() {
		t.Fatal("a running subagent card with no task clock is not counted as live")
	}
	settled := running
	settled.Final = true
	r.vm.blocks = []*viewBlock{{frame: settled}}
	if r.hasLiveBlockLocked() {
		t.Fatal("a settled subagent card is still counted as live")
	}

	settledBlock := &viewBlock{frame: settled}
	a := strings.Join(renderBlockFull(settledBlock, 80, DiffThemeDark, 0), "\n")
	settledBlock.cache.lines = []string{"cached"}
	if got := strings.Join(renderBlockFull(settledBlock, 80, DiffThemeDark, 12), "\n"); got != "cached" {
		t.Fatalf("settled card was re-rendered on a phase change: %q (first %q)", got, a)
	}
}

// The reported bug, end to end: the engine formatter dropped the first line's
// leading spaces, so the shell card's first output row sat two columns left of
// every later row. This walks the real engine formatter and the real card
// renderer and requires every body row to align on the same column.
func TestToolOutputCardAlignsFirstRowWithRest(t *testing.T) {
	output := "  GET     /api/chat/sessions\n" +
		"  POST    /api/chat/sessions\n" +
		"  GET     /api/chat/sessions/:id\n"
	evt := tool.StepEvent{
		ToolName: "shell",
		Kind:     tool.StepKindToolCompleted,
		Input:    map[string]any{"command": `grep -E '/api/chat' "$TMPDIR/forebrain-run/gw.log"`},
		Output:   map[string]any{"stdout": output, "exit_code": 0},
	}
	body, _ := cardBodyForTest(evt, 0)
	f := Frame{
		Kind:     FrameTool,
		Title:    "shell",
		Final:    true,
		Content:  body,
		Summary:  "shell",
		Facts:    factsPtr(tool.CardFactsJSON(evt)),
		ToolMeta: tool.BuildToolMeta(evt),
	}
	lines := renderFrameLines(f, 120, DiffThemeDark, 0)
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = stripANSI(l)
	}

	// The card header is row 0; the first output row carries the four-column
	// gutter plus the payload's own two-space indent.
	if len(plain) < 2 || plain[1] != "  └   GET     /api/chat/sessions" {
		t.Fatalf("first output row not aligned:\n%s", strings.Join(plain, "\n"))
	}

	const marker = "/api/chat/sessions"
	cols := []int{}
	for _, l := range plain {
		// Count columns in runes: the "└" gutter glyph is three bytes.
		if i := strings.Index(l, marker); i >= 0 {
			cols = append(cols, len([]rune(l[:i])))
		}
	}
	if len(cols) != 3 {
		t.Fatalf("expected 3 route rows, got %d:\n%s", len(cols), strings.Join(plain, "\n"))
	}
	for _, c := range cols[1:] {
		if c != cols[0] {
			t.Fatalf("route rows not column-aligned: %v\n%s", cols, strings.Join(plain, "\n"))
		}
	}
	t.Logf("route columns: %v", cols)
}

// summaryToolBody is the live card-body pipeline (renderCompactFrame calls it
// when not in full-body test mode), and it used to strings.TrimSpace the whole
// body — dropping the indent of a first line that is itself payload, as the
// intermediate_tool notes and retrieve_output bodies are. renderFrameLines
// forces full-body mode and so never exercises this; assert it directly.
func TestSummaryToolBodyKeepsFirstLineIndent(t *testing.T) {
	f := Frame{Kind: FrameTool, Title: "intermediate_tool", Content: "  alpha\n  beta", Final: true}
	got := summaryToolBody(f, f.Title)
	if !strings.Contains(got, "  alpha") {
		t.Fatalf("summaryToolBody dropped the first line's indent: %q", got)
	}
}

// TestSummaryToolBodyPeerSend pins the peer_send card's body (plan 199 §3.2):
// the whole sent message — plan 397 removed the silent cut at three lines, the
// card's own fold now discloses the rest — and the engine's delivery answer as
// a one-line footnote, never the raw JSON. The content is built the way the
// live step hook builds it, so the test covers the envelope the card carries.
func TestSummaryToolBodyPeerSend(t *testing.T) {
	frameWithAnswer := func(answer, message string) Frame {
		evt := tool.StepEvent{
			Kind:     tool.StepKindToolCompleted,
			ToolName: "peer_send",
			Input:    map[string]any{"to": "proj-ff", "message": message},
			Output:   map[string]any{"output": answer},
		}
		body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
		return Frame{Kind: FrameTool, Title: "peer_send", Final: true, Content: body, ToolMeta: tool.BuildToolMeta(evt)}
	}
	const message = "first line\nsecond line\nthird line\nfourth line"

	t.Run("message and cross-process result", func(t *testing.T) {
		got := summaryToolBody(frameWithAnswer(`{"status":"delivered","to":"proj-ff","peer_status":"idle"}`, message), "peer_send")
		for _, want := range []string{"first line", "second line", "third line", "fourth line", "Sent to proj-ff (idle)."} {
			if !strings.Contains(got, want) {
				t.Fatalf("body missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, `"status"`) || strings.Contains(got, `"output"`) {
			t.Fatalf("body exposed the raw answer JSON:\n%s", got)
		}
	})

	t.Run("status-only answer", func(t *testing.T) {
		got := summaryToolBody(frameWithAnswer(`{"status":"delivered"}`, "hello"), "peer_send")
		if !strings.Contains(got, "hello") || !strings.Contains(got, "Delivered.") {
			t.Fatalf("status-only body wrong:\n%s", got)
		}
	})

	t.Run("unparseable answer", func(t *testing.T) {
		got := summaryToolBody(frameWithAnswer("not json", "hello"), "peer_send")
		if !strings.Contains(got, "hello") {
			t.Fatalf("unparseable body dropped the message:\n%s", got)
		}
		if strings.Contains(got, "not json") {
			t.Fatalf("unparseable body exposed the raw answer:\n%s", got)
		}
	})

	t.Run("raw answer row", func(t *testing.T) {
		f := Frame{Kind: FrameTool, Title: "peer_send", Final: true, Content: `{"status":"queued"}`,
			ToolMeta: tool.ToolMeta{ToolName: "peer_send", Status: "completed", Input: map[string]any{"message": "hello"}}}
		got := summaryToolBody(f, "peer_send")
		if !strings.Contains(got, "hello") || !strings.Contains(got, "Queued.") {
			t.Fatalf("raw-answer body wrong:\n%s", got)
		}
	})
}

// TestPeerSendCardBodyRendersMessageAndResult pins the card a reader sees: the
// viewport renders in full-body mode, where the compact summary pipeline is
// skipped, so the peer_send body has to be shaped there too.
func TestPeerSendCardBodyRendersMessageAndResult(t *testing.T) {
	evt := tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "peer_send",
		Input:    map[string]any{"to": "proj-ff", "message": "first line\nsecond line\nthird line\nfourth line"},
		Output:   map[string]any{"output": `{"status":"delivered","to":"proj-ff","peer_status":"idle"}`},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	f := Frame{Kind: FrameTool, Title: "peer_send", Final: true, Content: body, ToolMeta: tool.BuildToolMeta(evt)}
	painted := make([]string, 0)
	for _, line := range renderFrameLines(f, 120, DiffThemeDark, 0) {
		painted = append(painted, stripANSI(line))
	}
	joined := strings.Join(painted, "\n")
	// The whole message travels (plan 397): no line is cut, and the card's
	// fold is what discloses a long one. Markdown joins consecutive lines into
	// one paragraph, so the fourth line is asserted by content, not by row.
	for _, want := range []string{"first line", "second line", "third line", "fourth line", "Sent to proj-ff (idle)."} {
		if !strings.Contains(joined, want) {
			t.Fatalf("rendered card missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, `"status"`) || strings.Contains(joined, `"output"`) {
		t.Fatalf("rendered card exposed the raw answer JSON:\n%s", joined)
	}
}

// peerListRosterAnswer is a peer_list answer as the engine writes it: two
// finished subagents of this conversation, one terminal in this work tree and
// one elsewhere.
const peerListRosterAnswer = `{"self":"parent","agents":[` +
	`{"name":"subagent-da6bdfef-1497-4777-84c3-1edc74086e9e","kind":"explore","status":"finished","task":"Extract plans 259-269 UI semantics"},` +
	`{"name":"subagent-7fe93f3a-5e61-4f3a-aa12-3d12600a0db0","kind":"explore","status":"finished","task":"Extract confirmed web prototype structure"},` +
	`{"name":"forebrain-harness-c9","kind":"terminal","status":"idle","cwd":"/Users/doudou/workspace/unionj-cloud/forebrain-harness","same_tree":true,"active_ago":"45m"},` +
	`{"name":"proj-99","kind":"terminal","status":"busy","task":"Fix the login form","cwd":"/private/var/folders/kw/mf8l2_c564b0m8qzhj073s940000gn/T/fb-proto-run/proj","active_ago":"just now"}]}`

// peerListCardLines renders a completed peer_list card whose answer is
// output, as the live card carries it (the generic formatter's envelope) and
// as a replayed row keeps it (the answer verbatim), and returns both paints
// with their styling stripped.
func peerListCardLines(t *testing.T, output string, width int) (live, replayed []string) {
	t.Helper()
	evt := tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "peer_list", Output: map[string]any{"output": output}}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	meta := tool.BuildToolMeta(evt)
	for _, content := range []string{body, output} {
		f := Frame{Kind: FrameTool, Title: "peer_list", Final: true, Content: content, ToolMeta: meta}
		painted := make([]string, 0)
		for _, line := range renderFrameLines(f, width, DiffThemeDark, 0) {
			painted = append(painted, stripANSI(line))
		}
		if live == nil {
			live = painted
		} else {
			replayed = painted
		}
	}
	return live, replayed
}

// TestPeerListCardDrawsOneCardPerAgent pins the peer_list card a reader sees:
// one card per agent — the identity line (mark, name, state), then one
// labelled line per fact, and a blank line between the cards — with the
// state in one column, an idle agent's age riding with its state word rather
// than naming the state twice, this conversation's subagents named the way
// the agent roster names them, and never the answer's JSON.
func TestPeerListCardDrawsOneCardPerAgent(t *testing.T) {
	live, replayed := peerListCardLines(t, peerListRosterAnswer, 140)
	if strings.Join(live, "\n") != strings.Join(replayed, "\n") {
		t.Fatalf("live and replayed cards differ:\nlive:\n%s\nreplayed:\n%s", strings.Join(live, "\n"), strings.Join(replayed, "\n"))
	}
	want := []string{
		"● Listed agents",
		"  └ ✓  explore da6b          finished",
		"       task     Extract plans 259-269 UI semantics",
		"",
		"    ✓  explore 7fe9          finished",
		"       task     Extract confirmed web prototype structure",
		"",
		"    ○  forebrain-harness-c9  idle 45m",
		"       session  terminal",
		"       place    same tree",
		"",
		"    ●  proj-99               busy just now",
		"       task     Fix the login form",
		"       session  terminal",
		"       place    …/T/fb-proto-run/proj",
	}
	if strings.Join(live, "\n") != strings.Join(want, "\n") {
		t.Fatalf("card:\n%s\nwant:\n%s", strings.Join(live, "\n"), strings.Join(want, "\n"))
	}
	joined := strings.Join(live, "\n")
	for _, leak := range []string{`"agents"`, `"output"`, "{", "subagent-da6bdfef", "```"} {
		if strings.Contains(joined, leak) {
			t.Fatalf("card exposed %q from the raw answer:\n%s", leak, joined)
		}
	}
}

// TestPeerListCardFitsANarrowTerminal pins what a narrow card gives up: the
// task is cut first, a path loses its head and never its end, and no row is
// wider than the terminal's content width.
func TestPeerListCardFitsANarrowTerminal(t *testing.T) {
	const width = 52
	live, _ := peerListCardLines(t, peerListRosterAnswer, width)
	joined := strings.Join(live, "\n")
	for _, want := range []string{"Extract plans 259-269 UI …", "same tree", "…/T/fb-proto-run/proj"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("narrow card missing %q:\n%s", want, joined)
		}
	}
	for _, line := range live {
		if w := runewidth.StringWidth(line); w > width-contentRightMargin {
			t.Fatalf("row is %d cells wide, past the %d-cell content width: %q", w, width-contentRightMargin, line)
		}
	}
}

// TestPeerListCardKeepsWhatTellsAgentsApart pins the roster as a real machine
// answers it: a subagent of another process is named after its parent, so a
// name too wide for its column is cut in the middle, keeping the parent
// and the part that tells the subagent from its siblings; and a place that
// is a path loses its head, never the end that names the project.
func TestPeerListCardKeepsWhatTellsAgentsApart(t *testing.T) {
	answer := `{"self":"parent","agents":[` +
		`{"name":"forebrain-harness-b4","kind":"terminal","status":"idle","cwd":"/Users/doudou/workspace/unionj-cloud/forebrain-harness","active_ago":"31m"},` +
		`{"name":"forebrain-harness-43.Plan-263-executor","kind":"subagent in another process","status":"busy","task":"Plan 263 executor","cwd":"/Users/doudou/workspace/unionj-cloud/forebrain-harness","active_ago":"2h"}]}`
	live, _ := peerListCardLines(t, answer, 120)
	joined := strings.Join(live, "\n")
	for _, want := range []string{
		"○  forebrain-harness-b4",
		"●  forebrain-harn…Plan-263-executor  busy",
		"place    …/unionj-cloud/forebrain-harness",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("roster missing %q:\n%s", want, joined)
		}
	}
}

// TestPeerListCardSaysWhenNobodyIsReachable pins the empty roster: the
// answer's own note, not an empty card or its JSON.
func TestPeerListCardSaysWhenNobodyIsReachable(t *testing.T) {
	live, replayed := peerListCardLines(t, `{"self":"parent","agents":[],"note":"No other agents are reachable right now."}`, 120)
	for _, painted := range [][]string{live, replayed} {
		joined := strings.Join(painted, "\n")
		if !strings.Contains(joined, "  └ No other agents are reachable right now.") {
			t.Fatalf("empty roster lost its note:\n%s", joined)
		}
		if strings.Contains(joined, "{") {
			t.Fatalf("empty roster exposed its JSON:\n%s", joined)
		}
	}
}

// TestPeerListCardShowsTheRosterUnfolded pins the card the viewport paints: a
// roster of a few agents is shown whole, not cut to the three rows an ordinary
// tool body previews behind a click.
func TestPeerListCardShowsTheRosterUnfolded(t *testing.T) {
	evt := tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "peer_list", Output: map[string]any{"output": peerListRosterAnswer}}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	vm := viewModel{}
	b := vm.append(Frame{Kind: FrameTool, Title: "peer_list", Final: true, Content: body, ToolMeta: tool.BuildToolMeta(evt)})
	full := renderBlockFull(b, 120, DiffThemeDark, 0)
	lines, _ := foldBlock(b, full, 120, 0)
	painted := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"explore da6b", "explore 7fe9", "forebrain-harness-c9", "proj-99"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("viewport card is missing %q:\n%s", want, painted)
		}
	}
	if strings.Contains(painted, "more line") || strings.Contains(painted, "click to") {
		t.Fatalf("a four-agent roster was folded:\n%s", painted)
	}
}

// toolCardBody renders a completed card of a tool that has no renderer of its
// own and returns its body rows with their styling stripped.
func toolCardBody(t *testing.T, title, content string, width int) []string {
	t.Helper()
	f := Frame{Kind: FrameTool, Title: title, Final: true, Content: content,
		ToolMeta: tool.ToolMeta{ToolName: title, Status: "completed"}}
	var rows []string
	for _, line := range renderFrameLines(f, width, DiffThemeDark, 0) {
		if plain := stripANSI(line); strings.HasPrefix(plain, "  └ ") || strings.HasPrefix(plain, "    ") {
			rows = append(rows, strings.TrimRight(plain, " "))
		}
	}
	return rows
}

// TestGenericToolCardReadsItsAnswer pins the card of a tool with no renderer
// of its own — a new tool, or one a migrated session recorded: whatever shape
// its answer arrived in, live under the generic formatter's "output:" block or
// replayed verbatim, the card reads the answer — its text, or its fields as
// the "Field: value" rows the approval overlay writes a call's arguments with
// — and never shows the JSON or the envelope around it.
func TestGenericToolCardReadsItsAnswer(t *testing.T) {
	live := func(output map[string]any) string {
		body, _ := cardBodyForTest(tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "SendMessage", Output: output}, tool.DefaultMaxFormattedBody)
		return body
	}
	sendAnswer := `{"success":true,"message":"Resuming agent aacb0c9","resumedAgentId":"aacb0c98b12b26520","pin":{"id":"aacb0c98b12b26520","ref":"13d70d"}}`
	// The answer says one sentence to a person ("Resuming agent aacb0c9"); the
	// ids and flags beside it are the tool's plumbing, and the card is the
	// sentence.
	sendRows := []string{"  └ Resuming agent aacb0c9"}
	cases := []struct {
		name    string
		content string
		want    []string
	}{
		{"live text", live(map[string]any{"output": "hello\nworld"}), []string{"  └ hello", "    world"}},
		{"live JSON text", live(map[string]any{"output": sendAnswer}), sendRows},
		{"replayed JSON", sendAnswer, sendRows},
		{"live data", live(map[string]any{"status": "ok", "items": []any{"a", "b"}}), []string{
			"  └ Items: a, b",
			"    Status: ok",
		}},
		{"list of objects", `{"links":[{"title":"Docs","url":"https://example.com/docs"},{"title":"API","url":"https://example.com/api"}]}`, []string{
			"  └ Links:",
			"      - Title: Docs",
			"        Url: https://example.com/docs",
			"      - Title: API",
			"        Url: https://example.com/api",
		}},
		{"object then prose", `{"success":true,"message":"Resumed agent."}` + "\n[Subagent hand-back] The report follows.", []string{
			"  └ Resumed agent.",
			"",
			"    [Subagent hand-back] The report follows.",
		}},
		// An answer that carries a failure keeps its fields: the reason is what
		// a reader needs, and hiding it behind a cheerful sentence would lie.
		{"error keeps fields", `{"error":"no such agent","message":"failed"}`, []string{
			"  └ Error: no such agent",
			"    Message: failed",
		}},
		{"tag record", "<retrieval_status>success</retrieval_status>\n\n<task_id>b0i122q3l</task_id>\n\n<exit_code>0</exit_code>", []string{
			"  └ Retrieval status: success",
			"    Task id: b0i122q3l",
			"    Exit code: 0",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolCardBody(t, "SendMessage", tc.content, 120)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("body:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestFastToolCardHeadersCarryNoTime pins the header of a call that took
// under 100ms: it says nothing about the time — no "<0.1s", and no dangling
// " " where the time was — on the live card, folded or not, on a subagent
// task row, and on the card a resume replays; a slower call still says its
// time.
func TestFastToolCardHeadersCarryNoTime(t *testing.T) {
	read := func(d time.Duration) Frame {
		return Frame{Kind: FrameTool, Title: "read_file", Final: true, Content: "1|package main", Duration: d,
			ToolMeta: tool.ToolMeta{ToolName: "read_file", Status: "completed", Input: map[string]any{"file_path": "/work/a.go"}}}
	}
	header := func(f Frame) string {
		vm := viewModel{}
		b := vm.append(f)
		full := renderBlockFull(b, 100, DiffThemeDark, 0)
		lines, _ := foldBlock(b, full, 100, 0, "/work")
		return stripANSI(full[0]) + "\n" + stripANSI(lines[0])
	}
	if got := header(read(40 * time.Millisecond)); strings.Contains(got, "0.1s") || strings.Contains(got, " · ") || !strings.Contains(got, "● Read /work/a.go") {
		t.Fatalf("a 40ms call's header shows a time:\n%s", got)
	}
	if got := header(read(1200 * time.Millisecond)); !strings.Contains(got, "1.2s") {
		t.Fatalf("a 1.2s call's header lost its time:\n%s", got)
	}

	start := time.Unix(1_800_000_000, 0)
	fanout := Frame{FanoutLineClocks: []fanoutLineClock{{Start: start, End: start.Add(40 * time.Millisecond)}}}
	if got := fanoutClockSuffix(fanout, 0); got != "" {
		t.Fatalf("a 40ms task row suffix = %q, want none", got)
	}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	readEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "read-1", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/work/a.go"},
		Output: map[string]any{"preview_text": "1|package main"},
	}
	readMeta, err := json.Marshal(tool.BuildToolMeta(readEvt))
	if err != nil {
		t.Fatal(err)
	}
	replayTurnsToRenderer(renderer, []state.Message{
		assistantToolCallRow("", "read-1", "read_file", `{"file_path":"/work/a.go"}`),
		{Role: "tool", ToolStepID: "read-1", Content: "1|package main", ExecDurationMs: 40,
			PartsJSON: factsToolParts("read-1", "1|package main", string(readMeta), readEvt)},
	})
	var replayed string
	for _, b := range renderer.vm.blocks {
		if b.frame.Kind == FrameTool {
			replayed = stripANSI(renderBlockFull(b, 100, DiffThemeDark, 0)[0])
		}
	}
	if replayed == "" || strings.Contains(replayed, "0.1s") || strings.Contains(replayed, " · ") {
		t.Fatalf("the replayed 40ms call's header = %q, want no time", replayed)
	}
}

// ---- migrated from migration_card_test.go (tests for this file's production code) ----

// migration_card_test.go pins the /migrate progress card: the compact card's
// exact bar bytes, the one-block lifecycle (preview opens it, later
// checkpoints refresh it, the report replaces it in place), the animation
// ticker that keeps the bar alive, and the replay side's StepID-less frame.

func useMigrationCardTerminal(t *testing.T) (*Renderer, *strings.Builder) {
	t.Helper()
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	out := &strings.Builder{}
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	return r, out
}

// barLine picks the line that carries the progress bar out of a frame's
// rendered lines, ANSI bytes included.
func barLine(t *testing.T, lines []string) string {
	t.Helper()
	for _, line := range lines {
		if strings.Contains(stripAllANSI(line), "━") {
			return line
		}
	}
	t.Fatalf("no bar line in %q", lines)
	return ""
}

// TestMigrationCardDrawsTheCompactBarExactly pins the owner requirement that
// the migration bar is the compact bar: at the same percent, phase and width
// the two cards' bar lines are byte-identical, colors included.
func TestMigrationCardDrawsTheCompactBarExactly(t *testing.T) {
	useMigrationCardTerminal(t)
	migrationLines, _ := renderFrameLinesWithAgents(Frame{
		Kind: FrameMigration, StepID: migrationStepID,
		Title: migrationTitleMigrating, Summary: "sessions 3/12", Progress: 42,
	}, 80, DiffThemeDark, 4)
	compactLines, _ := renderFrameLinesWithAgents(Frame{
		Kind: FrameMemoryCompact, StepID: "c", Title: compactTitleRunning, Progress: 42,
	}, 80, DiffThemeDark, 4)
	if got, want := barLine(t, migrationLines), barLine(t, compactLines); got != want {
		t.Fatalf("migration bar ≠ compact bar:\nmigration: %q\ncompact:   %q", got, want)
	}
	if painted := stripAllANSI(strings.Join(migrationLines, "\n")); !strings.Contains(painted, " 42%") {
		t.Fatalf("bar lost its percentage:\n%s", painted)
	}
}

// TestMigrationCardIsOneBlockFromPreviewToReport pins the card's lifecycle:
// the running frame opens one block, further checkpoints refresh it without
// stacking, the animation ticker runs while it is live, and the final report
// replaces the same block and stops the ticker.
func TestMigrationCardIsOneBlockFromPreviewToReport(t *testing.T) {
	r, out := useMigrationCardTerminal(t)
	r.RenderFrame(Frame{
		Kind: FrameMigration, StepID: migrationStepID,
		Title: migrationTitlePreviewing, Summary: "discovering", Progress: 0,
	})
	r.RenderFrame(Frame{
		Kind: FrameMigration, StepID: migrationStepID,
		Title: migrationTitleMigrating, Summary: "sessions 5/12 s-fix.jsonl", Progress: 41,
	})
	r.mu.Lock()
	blocks := len(r.vm.blocks)
	ticker := r.compactAnimationTicker
	r.mu.Unlock()
	painted := stripAllANSI(out.String())
	if blocks != 1 {
		t.Fatalf("migration card stacked %d blocks, want one", blocks)
	}
	if ticker == nil {
		t.Fatal("migration animation ticker was not started")
	}
	if !strings.Contains(painted, migrationTitleMigrating) || !strings.Contains(painted, " 41%") {
		t.Fatalf("running migration card not painted:\n%s", painted)
	}

	r.RenderFrame(migrationLiveReportFrame(migrationTitleDone, "Migrated from Claude Code\n  Conversations: 1 imported"))
	r.mu.Lock()
	blocks = len(r.vm.blocks)
	ticker = r.compactAnimationTicker
	r.mu.Unlock()
	painted = stripAllANSI(out.String())
	if blocks != 1 {
		t.Fatalf("final report did not replace the progress card: %d blocks", blocks)
	}
	if ticker != nil {
		t.Fatal("migration animation ticker was not stopped by the final frame")
	}
	if !strings.Contains(painted, migrationTitleDone) || !strings.Contains(painted, "1 imported") {
		t.Fatalf("final report not painted:\n%s", painted)
	}
}

// TestMigrationFailureReplacesTheProgressBarInPlace pins that a failed run's
// error text lands on the progress card's own block — the bar never dangles
// at its last percent while an error card stacks under it.
func TestMigrationFailureReplacesTheProgressBarInPlace(t *testing.T) {
	r, out := useMigrationCardTerminal(t)
	r.RenderFrame(Frame{
		Kind: FrameMigration, StepID: migrationStepID,
		Title: migrationTitleMigrating, Summary: "sessions 5/12", Progress: 41,
	})
	r.RenderFrame(Frame{
		Kind: FrameMigration, StepID: migrationStepID, Final: true,
		Title: migrationTitleFailed, Content: "state database unavailable",
	})
	r.mu.Lock()
	blocks := len(r.vm.blocks)
	r.mu.Unlock()
	painted := stripAllANSI(out.String())
	if blocks != 1 {
		t.Fatalf("failure stacked a second block: %d", blocks)
	}
	if !strings.Contains(painted, migrationTitleFailed) || !strings.Contains(painted, "state database unavailable") {
		t.Fatalf("failure card not painted:\n%s", painted)
	}
}

// TestMigrationReplayFrameCarriesNoStepID pins the replay side: the report a
// resume rebuilds is a plain system card with no StepID, so two migrations in
// one session each keep their own block — and it never collides with the
// live card's id.
func TestMigrationReplayFrameCarriesNoStepID(t *testing.T) {
	frame := migrationReportFrame("Migration complete", "the report")
	if frame.Kind != FrameSystem || frame.StepID != "" || !frame.Final {
		t.Fatalf("replay frame = %+v, want a StepID-less final system card", frame)
	}
	if frame.Title != "Migration complete" || frame.Content != "the report" {
		t.Fatalf("replay frame lost its report: %+v", frame)
	}
	if migrationReportFrame("  ", "x").Title != "Migration complete" {
		t.Fatal("replay frame must default its title")
	}
}

func TestShellDiffCardShowsOutputThenFiles(t *testing.T) {
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output: map[string]any{
			"stdout":    "done\n",
			"exit_code": 0,
			"shell_edit_diff": tool.ShellEditDiff{
				Files: []tool.ShellEditDiffFile{
					{
						Path: "/repo/a.txt", DisplayPath: "a.txt", Status: "updated",
						Added: 1, Deleted: 1, UnifiedDiff: "--- a:before\n+++ a:after\n@@ -1,3 +1,3 @@\n ctx\n-old\n+new\n",
					},
					{
						Path: "/repo/new.py", DisplayPath: "new.py", Status: "created",
						Added: 1, Deleted: 0, UnifiedDiff: "--- n:before\n+++ n:after\n@@ -1 +1,2 @@\n+print()\n",
					},
				},
				MoreFiles: 1,
				Shared:    true,
			},
		},
	}
	body, trunc := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	block, ok := renderShellDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatalf("renderShellDiffCard rejected a body with diff blocks:\n%s", body)
	}
	lines := strings.Split(stripANSI(block), "\n")
	if !strings.HasPrefix(lines[0], "  └ ") || !strings.Contains(lines[0], "done") {
		t.Fatalf("first line = %q, want the stdout under the tree prefix", lines[0])
	}
	wantInOrder := []string{
		"Updated a.txt (+1 -1)",
		"- old",
		"+ new",
		"Created new.py (+1 -0)",
		"+ print()",
		"… 1 more file changed",
		"(another command ran in this repository at the same time; a change made by either may show under either result)",
	}
	cursor := 1
	for _, want := range wantInOrder {
		found := -1
		for i := cursor; i < len(lines); i++ {
			if strings.Contains(lines[i], want) {
				found = i
				break
			}
		}
		if found < 0 {
			t.Fatalf("line %q missing after line %d:\n%s", want, cursor, block)
		}
		cursor = found + 1
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, "    ") {
			t.Fatalf("row outside the tree prefix: %q", line)
		}
	}
}

func TestShellDiffCardWithoutStdoutStartsWithTheFirstFile(t *testing.T) {
	updated, err := event.Build("/repo/a.txt", []byte("a\n"), []byte("b\n"))
	if err != nil {
		t.Fatal(err)
	}
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output: map[string]any{
			"apply_patch": true,
			"files": []map[string]any{
				{"abs_path": "/repo/a.txt", "display_path": "a.txt", "operation": "update", "turn_diff": updated},
			},
		},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	block, ok := renderShellDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatalf("renderShellDiffCard rejected an apply_patch body:\n%s", body)
	}
	first := strings.Split(stripANSI(block), "\n")[0]
	if !strings.HasPrefix(first, "  └ Updated a.txt") {
		t.Fatalf("first line = %q, want the first file header under the tree prefix", first)
	}
}

func TestShellCardWithoutDiffBlocksIsUnchanged(t *testing.T) {
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output:   map[string]any{"stdout": "plain output\n", "exit_code": 0},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	if _, ok := renderShellDiffCard(factsOfEvent(t, evt), DiffThemeDark, termWidthOrDefault()); ok {
		t.Fatalf("renderShellDiffCard accepted an ordinary shell body:\n%s", body)
	}
}

func TestShellDiffFrameFoldsLikeAnEditCard(t *testing.T) {
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output: map[string]any{
			"stdout":    "done\n",
			"exit_code": 0,
			"shell_edit_diff": tool.ShellEditDiff{
				Files: []tool.ShellEditDiffFile{{
					Path: "/repo/a.txt", DisplayPath: "a.txt", Status: "created",
					Added: 1, Deleted: 0, UnifiedDiff: "@@ -1 +1,2 @@\n+line\n",
				}},
			},
		},
	}
	withBlocks, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	plainEvt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output:   map[string]any{"stdout": "plain\n", "exit_code": 0},
	}
	withoutBlocks, _ := cardBodyForTest(plainEvt, tool.DefaultMaxFormattedBody)

	diffFrame := Frame{Kind: FrameTool, Title: "shell", Content: withBlocks, Facts: factsOfEvent(t, evt)}
	if got := toolFrameMaxLines(diffFrame); got != 30 {
		t.Fatalf("toolFrameMaxLines(shell with diff blocks) = %d, want 30", got)
	}
	if !toolPreviewUsesRenderedBody(diffFrame) {
		t.Fatal("toolPreviewUsesRenderedBody(shell with diff blocks) = false, want true")
	}
	plainFrame := Frame{Kind: FrameTool, Title: "shell", Content: withoutBlocks, Facts: factsOfEvent(t, plainEvt)}
	if got := toolFrameMaxLines(plainFrame); got != toolOutputMaxLines {
		t.Fatalf("toolFrameMaxLines(shell without diff blocks) = %d, want %d", got, toolOutputMaxLines)
	}
	if toolPreviewUsesRenderedBody(plainFrame) {
		t.Fatal("toolPreviewUsesRenderedBody(shell without diff blocks) = true, want false")
	}
}

// TestPeerCardBodyRendersMarkdown pins a peer message's card as Markdown
// (plan 246 §3.3): another session's words are laid out by the assistant's own
// renderer, and the flag is theirs alone — a status card's "*" is part of what
// it says.
func TestPeerCardBodyRendersMarkdown(t *testing.T) {
	lines, _ := renderFrameLinesWithAgents(Frame{
		Kind:         FrameSystem,
		Title:        "↘ builder",
		Content:      "please **review** line 12",
		MarkdownBody: true,
	}, 80, DiffThemeDark, 4)
	painted := stripAllANSI(strings.Join(lines, "\n"))
	if strings.Contains(painted, "**") {
		t.Fatalf("peer card printed the Markdown markers:\n%s", painted)
	}
	if !strings.Contains(painted, "please review line 12") {
		t.Fatalf("peer card lost the letter's words:\n%s", painted)
	}

	plain, _ := renderFrameLinesWithAgents(Frame{
		Kind: FrameSystem, Title: "status", Content: "please **review** line 12",
	}, 80, DiffThemeDark, 4)
	if got := stripAllANSI(strings.Join(plain, "\n")); !strings.Contains(got, "**review**") {
		t.Fatalf("a status card's text was rendered as Markdown:\n%s", got)
	}
}

// TestPeerDeliveryCardRendersMarkdown pins the delivery note's card as Markdown
// too (owner decision, plan 246 §3.3): its rows become list items, so a wrapped
// row continues under its bullet instead of running back to the margin. What it
// renders is the reader's own words (plan 420), derived by the engine from the
// note, never the English prose and the system-reminder wrapper the model read.
func TestPeerDeliveryCardRendersMarkdown(t *testing.T) {
	note := "<system-reminder>\nPeer message delivery update:\n" +
		"- to builder: released after approval and delivered.\n" +
		"- to docs-site: refused (the receiving session declined this message because its operator is away from that terminal)\n" +
		"</system-reminder>"
	card, ok := peerOriginCard(state.MessageOriginPeerStatus, note)
	if !ok {
		t.Fatal("a delivery note drew no card")
	}
	if !card.MarkdownBody {
		t.Fatalf("delivery card = %+v, want a Markdown body", card)
	}

	lines, _ := renderFrameLinesWithAgents(Frame{
		Kind: FrameSystem, Title: card.Title, Content: card.Content, MarkdownBody: card.MarkdownBody,
	}, 60, DiffThemeDark, 4)
	painted := stripAllANSI(strings.Join(lines, "\n"))
	// The card's rows now open on the collapsible-card prefix ("  └ " with the
	// continuation indent below it), so a wrapped row hangs under its bullet
	// two cells in from there (plan 397).
	if !strings.Contains(painted, "\n      this message because its operator is away from that\n") {
		t.Fatalf("a wrapped delivery row did not continue under its bullet:\n%s", painted)
	}
	if !strings.Contains(painted, "Delivered (Released by the other side's") {
		t.Fatalf("delivery card lost its rows:\n%s", painted)
	}
	if strings.Contains(painted, "system-reminder") || strings.Contains(painted, "released after approval") {
		t.Fatalf("delivery card kept the model-facing note:\n%s", painted)
	}
}

// TestPeerSendCardHeaderPointsOut pins the sent-message card's head: an arrow
// says the words left this transcript, a cross says they did not, and a card
// that never went out keeps the mark its state gives it — ↗ on a call still
// running, parked at its gate, refused or abandoned would claim a send that
// never happened (owner 2026-11-05).
func TestPeerSendCardHeaderPointsOut(t *testing.T) {
	send := func(status string, input map[string]any) Frame {
		return Frame{
			Kind: FrameTool, Title: "peer_send", Final: true,
			ToolMeta: tool.ToolMeta{ToolName: "peer_send", Status: status, Input: input},
		}
	}
	to := map[string]any{"to": "builder", "message": "hello"}
	cases := []struct {
		name  string
		frame Frame
		want  string
	}{
		{"sent", send("completed", to), "↗ Sent a message to builder"},
		{"sending", send("running", to), spinnerGlyphs[0] + " Sending a message to builder"},
		{"at its gate", send("awaiting approval", to), "○ Sending a message to builder"},
		{"failed", send("failed", to), "✗ Could not send a message to builder"},
		{"canceled", send("canceled", to), "○ Canceled builder"},
		{"denied", send("denied", to), "● Denied builder"},
		{"no recipient", send("failed", map[string]any{"message": "hello"}), "✗ Could not send a message"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := renderFrameLines(tc.frame, 80, DiffThemeDark, 0)
			if len(lines) == 0 {
				t.Fatal("the card drew no lines")
			}
			if got := stripAllANSI(lines[0]); got != tc.want {
				t.Fatalf("card head = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestGatedCardsDrawTheOpenCircleBothWays pins the one glyph a parked and a
// canceled card carry (owner 2026-11-05): the expanded head and the folded
// header must agree, whatever the tool — a call not yet run is neither running
// nor complete. The two controls beside them keep their own marks, so the new
// branches are the only thing that changed.
func TestGatedCardsDrawTheOpenCircleBothWays(t *testing.T) {
	shell := func(status string) Frame {
		return Frame{
			Kind: FrameTool, Title: "shell", Final: true,
			ToolMeta: tool.ToolMeta{ToolName: "shell", Status: status,
				Input: map[string]any{"command": "ls"}},
		}
	}
	peer := func(status string) Frame {
		return Frame{
			Kind: FrameTool, Title: "peer_send", Final: true,
			ToolMeta: tool.ToolMeta{ToolName: "peer_send", Status: status,
				Input: map[string]any{"to": "builder", "message": "hello"}},
		}
	}
	for _, tc := range []struct {
		name  string
		frame Frame
	}{{"shell at its gate", shell("awaiting approval")}, {"peer send at its gate", peer("awaiting approval")},
		{"shell canceled", shell("canceled")}, {"peer send canceled", peer("canceled")}} {
		t.Run(tc.name, func(t *testing.T) {
			lines := renderFrameLines(tc.frame, 80, DiffThemeDark, 0)
			if len(lines) == 0 {
				t.Fatal("the card drew no lines")
			}
			if got := stripAllANSI(lines[0]); !strings.HasPrefix(got, "○ ") {
				t.Fatalf("expanded head = %q, want the open circle", got)
			}
			if got := statusMarker(tc.frame, 0); got != "○" {
				t.Fatalf("folded marker = %q, want the open circle", got)
			}
		})
	}

	// The controls: a completed call is still filled, a refused one still its
	// dot. Only the parked and abandoned states moved.
	for _, tc := range []struct {
		name  string
		frame Frame
		want  string
	}{{"completed shell", shell("completed"), "●"}, {"denied shell", shell("denied"), "●"},
		{"denied peer send", peer("denied"), "●"}} {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusMarker(tc.frame, 0); got != tc.want {
				t.Fatalf("folded marker = %q, want %q", got, tc.want)
			}
			lines := renderFrameLines(tc.frame, 80, DiffThemeDark, 0)
			if len(lines) == 0 {
				t.Fatal("the card drew no lines")
			}
			if got := stripAllANSI(lines[0]); !strings.HasPrefix(got, tc.want+" ") {
				t.Fatalf("expanded head = %q, want %q", got, tc.want)
			}
		})
	}
}

// The viewport lays every block out at the width it asks for, and that width
// travels with the scratch renderer — never through the process-wide terminal
// size. It used to be passed by overwriting the forced terminal size for the
// length of the render, so any goroutine asking for the terminal size meanwhile
// (an overlay laying itself out, the resize watcher) was told the block's
// width, or a height of 100000. Every kind of card here must fit the width it
// was given on a terminal far wider than it, while a reader of the terminal
// size sees only the terminal.
func TestBlockLayoutWidthIsTheRenderersOwn(t *testing.T) {
	const terminalWidth, width = 200, 60
	setForcedTermSize(terminalWidth, 50)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	long := strings.Repeat("宽度来自参数而不是终端 the width comes from the argument ", 6)
	shellEvt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "shell",
		Input:  map[string]any{"command": "echo long"},
		Output: map[string]any{"stdout": long + "\n" + long, "exit_code": 0},
	}
	shellBody, _ := cardBodyForTest(shellEvt, tool.DefaultMaxFormattedBody)
	shellDiffEvt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "shell",
		Output: map[string]any{
			"stdout": long, "exit_code": 0,
			"shell_edit_diff": tool.ShellEditDiff{Files: []tool.ShellEditDiffFile{{
				Path: "/repo/a.go", DisplayPath: "a.go", Status: "updated", Added: 1, Deleted: 1,
				UnifiedDiff: "--- a:before\n+++ a:after\n@@ -1,2 +1,2 @@\n ctx\n-old " + long + "\n+new " + long + "\n",
			}}},
		},
	}
	shellDiffBody, _ := cardBodyForTest(shellDiffEvt, tool.DefaultMaxFormattedBody)
	editEvt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "edit_file",
		Input:  map[string]any{"file_path": "/repo/internal/foo/bar.go"},
		Output: map[string]any{"turn_diff": sampleTurnDiffSummary()},
	}
	editBody, _ := cardBodyForTest(editEvt, tool.DefaultMaxFormattedBody)
	completed := func(name string) tool.ToolMeta {
		return tool.ToolMeta{ToolName: name, Status: "completed", Input: map[string]any{"command": "echo " + long, "path": "/repo/main.go"}}
	}
	frames := []Frame{
		{Kind: FrameAssistant, Final: true, Content: "## 标题\n\n" + long + "\n\n- " + long + "\n\n```go\nfunc main() { _ = \"" + long + "\" }\n```"},
		{Kind: FrameUser, Final: true, Content: long},
		{Kind: FrameTool, Title: "shell", Final: true, Content: shellBody, Facts: factsOfEvent(t, shellEvt), ToolMeta: completed("shell")},
		{Kind: FrameTool, Title: "shell", Final: true, Content: shellDiffBody, Facts: factsOfEvent(t, shellDiffEvt), ToolMeta: completed("shell")},
		{Kind: FrameTool, Title: "read_file", Final: true, Content: "1|" + long + "\n2|" + long, FilePath: "/repo/main.go", ToolMeta: completed("read_file")},
		{Kind: FrameTool, Title: "edit_file", Final: true, Content: editBody, Facts: factsOfEvent(t, editEvt), ToolMeta: completed("edit_file")},
		{Kind: FrameTool, Title: "web_fetch", Final: true, Content: "# page\n\n" + long, ToolMeta: completed("web_fetch")},
		{Kind: FrameStatus, Final: true, Content: long},
		{Kind: FrameError, Final: true, Content: long},
		{Kind: FrameSystem, Final: true, Title: "report", Content: long},
		{Kind: FramePlan, Final: true, Title: "Updated Plan", Content: "▣ " + long + "\n□ " + long},
	}

	stop, odd := make(chan struct{}), make(chan int, 1)
	go func() {
		seen := 0
		for {
			select {
			case <-stop:
				odd <- seen
				return
			default:
			}
			if w := termWidthOrDefault(); w != terminalWidth {
				seen = w
			}
		}
	}()
	for _, f := range frames {
		lines, _ := renderFrameLinesWithAgents(f, width, DiffThemeDark, 0, "/repo")
		if len(lines) == 0 {
			t.Fatalf("%s %q rendered nothing", f.Kind, f.Title)
		}
		for _, line := range lines {
			if got := displayLineWidth(line); got > width {
				t.Fatalf("%s %q laid a %d-column line out for a %d-column block on a %d-column terminal: %q",
					f.Kind, f.Title, got, width, terminalWidth, sgrPattern.ReplaceAllString(line, ""))
			}
		}
	}
	close(stop)
	if w := <-odd; w != 0 {
		t.Fatalf("while blocks were laid out, the terminal width read %d instead of %d", w, terminalWidth)
	}
}

// Nothing in the package outside its tests may override the process-wide
// terminal size: it is read from every goroutine, so a temporary override is
// a lie told to all of them. A width that differs from the terminal's goes to
// the renderer that needs it (Renderer.layoutWidth).
func TestProductionCodeNeverOverridesTheTerminalSize(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			var targets []ast.Expr
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				targets = stmt.Lhs
			case *ast.IncDecStmt:
				targets = []ast.Expr{stmt.X}
			case *ast.UnaryExpr:
				if stmt.Op == token.AND {
					targets = []ast.Expr{stmt.X}
				}
			}
			for _, target := range targets {
				if id, ok := target.(*ast.Ident); ok && (id.Name == "forcedTermWidth" || id.Name == "forcedTermHeight") {
					t.Errorf("%s writes %s; pass the width to the renderer instead", fset.Position(id.Pos()), id.Name)
				}
			}
			return true
		})
	}
}

// TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens pins the panel's
// folding rule: whole words move to the next row, a run of blank-separated
// empty words folds to one space, and only a token wider than the whole width
// is broken inside itself.
func TestWrapPanelWordsFoldsAtSpacesAndBreaksOnlyLongTokens(t *testing.T) {
	cases := []struct {
		text  string
		width int
		want  []string
	}{
		// "alpha beta" is exactly 10 cells; adding " gamma" would overflow 11.
		{"alpha beta gamma", 11, []string{"alpha beta", "gamma"}},
		// Only a token wider than the row breaks, and it breaks to the width.
		{"aaaaaaaaaa", 4, []string{"aaaa", "aaaa", "aa"}},
		// Empty words are dropped, not doubled.
		{"a  b", 10, []string{"a b"}},
	}
	for _, tc := range cases {
		got := wrapPanelWords(tc.text, tc.width)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("wrapPanelWords(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
}

// TestPanelHitsAtDropsRowsOutsideTheWindow pins the window's two edges: a row
// scrolled out above the window keeps no hit, a row left below it keeps none
// either (its line would land on the scroll note or the tail), and a row
// inside the window keeps the action it was marked with.
func TestPanelHitsAtDropsRowsOutsideTheWindow(t *testing.T) {
	// Five body rows, one line each; the fixed tail holds one row.
	rowStart := []int{0, 1, 2, 3, 4}
	hits := []panelHit{
		{line: 0, col: 0, width: 10, action: "row-0"},
		{line: 1, col: 0, width: 10, action: "row-1"},
		{line: 2, col: 0, width: 10, action: "row-2"},
		{line: 3, col: 0, width: 10, action: "row-3"},
		{line: 4, col: 0, width: 10, action: "row-4"},
		{line: 5, col: 0, width: 10, action: "tail-0"},
	}
	// Two head lines and a window showing body rows 1 and 2 (top=1, room=2,
	// so the tail starts at line 2+2+1=5): the scroll note sits on line 4 and
	// the tail on line 5.
	require.Equal(t, []panelHit{
		{line: 2, col: 0, width: 10, action: "row-1"},
		{line: 3, col: 0, width: 10, action: "row-2"},
		{line: 5, col: 0, width: 10, action: "tail-0"},
	}, panelHitsAt(hits, rowStart, 2, 1, []int{0}, 5),
		"only the rows the window shows keep their hit, and the tail hit stays on the tail")
}

// TestPanelHitsAtDropsAFoldedRowByItsFirstLine pins the lower edge on the
// first line of a row: a folded row is reached by its first line, so a row
// whose first line is the first line past the window keeps no hit even while
// some of its folded lines still sit inside the window.
func TestPanelHitsAtDropsAFoldedRowByItsFirstLine(t *testing.T) {
	// Row 0 folds over lines 0..2, row 1 starts on line 3 and folds over two
	// lines (3..4), row 2 starts on line 5, and row 3 starts on line 9, past
	// the window.
	rowStart := []int{0, 3, 5, 9}
	hits := []panelHit{
		{line: 0, col: 0, width: 4, action: "row-0"},
		{line: 1, col: 0, width: 4, action: "row-1"},
		{line: 2, col: 0, width: 4, action: "row-2"},
		{line: 3, col: 0, width: 4, action: "row-3"},
	}
	// One head line, top=3, three body lines on screen (tail starts at
	// 1+3+1=5): row 0 is above the window, rows 1 and 2 are inside it, and
	// row 3 is left below it.
	require.Equal(t, []panelHit{
		{line: 1, col: 0, width: 4, action: "row-1"},
		{line: 3, col: 0, width: 4, action: "row-2"},
	}, panelHitsAt(hits, rowStart, 1, 3, nil, 5))
	// The same body one line further down (top=4): row 1's first line is now
	// above the window, so the row keeps no hit even though its second line is
	// on screen; row 2 starts inside the window and stays.
	require.Equal(t, []panelHit{
		{line: 2, col: 0, width: 4, action: "row-2"},
	}, panelHitsAt(hits, rowStart, 1, 4, nil, 5))
}

// TestPanelLayoutHidesBodyHitsLeftBelowTheWindow lays a scrolling panel with a
// fixed tail out at a middle scroll: every hit lands on the line its own row
// is drawn on — no body hit reaches the scroll note, the tail or the hint —
// and every row the window shows carries one.
func TestPanelLayoutHidesBodyHitsLeftBelowTheWindow(t *testing.T) {
	b := newPanelBuilder()
	for i := 0; i < 20; i++ {
		action := "row-" + string(rune('a'+i))
		b.selectable(i == 0, "", action)
		b.hit(0, 4096, action)
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	const width, rows, top = 60, 12, 5
	layout := p.layout(width, rows, top, false)
	require.Len(t, layout.lines, rows)
	plain := stripANSIAll(layout.lines)
	require.Contains(t, plain[len(plain)-1], "esc to close")

	bodyLines := 0
	for _, line := range plain {
		if strings.Contains(line, "row-") {
			bodyLines++
		}
	}
	require.Positive(t, bodyLines)

	bodyHits := 0
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(layout.lines),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(layout.lines))
		if hit.action == "new" {
			require.Contains(t, plain[hit.line], "New note", "the tail hit stays on the tail row it was marked on")
			continue
		}
		bodyHits++
		require.Contains(t, plain[hit.line], hit.action,
			"the hit %q sits on line %d, which draws %q", hit.action, hit.line, plain[hit.line])
	}
	require.Equal(t, bodyLines, bodyHits,
		"every body row the window shows is clickable, and no row the scroll hid is")
}

// TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail pins the unpinned layout's
// (rows <= 0) hit map: the whole body is laid out, then the blank row, the
// fixed tail and the hint, so the tail's hit lands on the row the tail drew
// and never on the hint under it.
func TestPanelLayoutRowsZeroPlacesTailHitsOnTheTail(t *testing.T) {
	b := newPanelBuilder()
	for _, name := range []string{"row-a", "row-b", "row-c"} {
		b.selectable(name == "row-a", "", name)
		b.hit(0, 4096, name)
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(60, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	// The blank row, the three body rows, the blank row before the tail, the
	// tail's two rows and the hint.
	require.Len(t, plain, 8)
	require.Equal(t, "  Actions", plain[5], "the tail starts under the blank row that follows the body")
	require.Equal(t, "  New note", plain[6])
	require.Equal(t, "  esc to close", plain[7])

	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 4, "every body row and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 1, lines["row-a"])
	require.Equal(t, 2, lines["row-b"])
	require.Equal(t, 3, lines["row-c"])
	require.Equal(t, 6, lines["new"], "the tail hit stays on the tail row it was marked on")
}

// TestPanelLayoutRowsZeroKeepsEveryBodyHit pins the other edge of the same
// branch: with no window every body row is drawn whole, so every body hit
// survives — a row that folded over several lines keeps the line its first
// text line is drawn on, and the tail's hit stays below all of them.
func TestPanelLayoutRowsZeroKeepsEveryBodyHit(t *testing.T) {
	b := newPanelBuilder()
	b.selectable(true, "", "row-a")
	b.hit(0, 4096, "row-a")
	b.selectable(false, "", strings.Repeat("fold ", 30))
	b.hit(0, 4096, "folded")
	b.selectable(false, "", "row-c")
	b.hit(0, 4096, "row-c")
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(40, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 4, "every body row and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 1, lines["row-a"])
	require.Contains(t, plain[lines["folded"]], "fold", "the folded row's hit sits on its first line")
	require.NotContains(t, plain[lines["folded"]-1], "fold", "and on the first of its lines, not a later one")
	require.Greater(t, lines["row-c"], lines["folded"]+1, "the row after the folded one keeps its own line")
	require.Equal(t, len(plain)-2, lines["new"], "the tail hit lands on the tail row, one above the hint")
	require.Contains(t, plain[lines["new"]], "New note")
}

// TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail pins the same branch of
// the two-pane layout (memory recall's Cited and Source): it already puts the
// tail's hit on the tail row, and the unpinned layout's fix must not move it.
func TestPanelSideBySideRowsZeroKeepsTailHitsOnTheTail(t *testing.T) {
	b := newPanelBuilder()
	pickerHead(b, "Cited")
	b.selectable(true, "", "row-a")
	b.hit(0, 4096, "row-a")
	b.selectable(false, "", "row-b")
	b.hit(0, 4096, "row-b")
	b.sideText(panelIndent, "Source", &panelAccentStyle)
	b.sideText(panelIndent, "line one", nil)
	b.tailSelectable(false, "New note")
	b.tailHit(0, 4096, "new")
	b.hint("esc to close")
	p := b.panel()

	layout := p.layout(80, 0, 0, false)
	plain := stripANSIAll(layout.lines)
	lines := map[string]int{}
	for _, hit := range layout.hits {
		require.GreaterOrEqual(t, hit.line, 0)
		require.Less(t, hit.line, len(plain),
			"the hit %q lands on line %d, past the panel's %d lines", hit.action, hit.line, len(plain))
		lines[hit.action] = hit.line
	}
	require.Len(t, lines, 3, "both body rows and the tail row keep their hit: %+v", layout.hits)
	require.Equal(t, 2, lines["row-a"])
	require.Equal(t, 3, lines["row-b"])
	require.Equal(t, len(plain)-2, lines["new"], "the tail hit lands on the tail row, one above the hint")
	require.Contains(t, plain[lines["new"]], "New note")
}

// recallScrollOverflow is a recall view with n recalled memories whose list
// rows each stay one line wide at the test's width.
func recallScrollOverflow(n int) *memory.MemoryRecall {
	recalled := make([]memory.RecalledEntry, 0, n)
	for i := 0; i < n; i++ {
		recalled = append(recalled, memory.RecalledEntry{
			ID: fmt.Sprintf("r%d", i), Scope: memory.RecallScopeProject,
			Path:      fmt.Sprintf("notes/2026-12-27T09-00-%02d-note-%02d.md", i, i),
			Kind:      memory.RecallKindNote,
			Source:    memory.RecallSourceRead,
			Tokens:    100 + i,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-27T09:52:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
		})
	}
	return &memory.MemoryRecall{Recalled: recalled, Counts: memory.RecallCounts{Recalled: n}}
}

// TestMemoryRecallScrollNoteAndHintCarryNoClick opens the real recall overlay
// on a list long enough to scroll and lets it settle in the middle: clicking
// the row the scroll note is drawn on or the hint row reports no action —
// neither is a recalled entry — while a row the window shows still opens the
// entry drawn there.
func TestMemoryRecallScrollNoteAndHintCarryNoClick(t *testing.T) {
	const width, height = 120, 40
	r := newPlanDrawerScreen(t, width, height)
	panel := recallPanelFor(recallScrollOverflow(30), -1)
	r.SetOverlayPanel(buildUIPanel(panel, "", r.layoutTermWidth()), false, true)
	r.overlayScrollOffset = 5
	repaintPeerPanelScreen(r)

	rows := slashPanelHeight(height) - 1
	layout := buildUIPanel(panel, "", width).layout(width-viewportRightPadding, rows, 5, false)
	plain := stripANSIAll(layout.lines)
	noteLine := -1
	for i, line := range plain {
		if strings.Contains(line, " more") {
			noteLine = i
		}
	}
	require.NotEqual(t, -1, noteLine, "a scrolled recall list draws its scroll note")
	hintLine := len(plain) - 1
	require.Contains(t, plain[hintLine], "esc to close")
	require.NotEqual(t, noteLine, hintLine)

	screen := r.liveScreenLocked()
	require.Empty(t, screen.overlayHitAt(noteLine, 0), "the scroll note is not a recalled entry")
	require.Empty(t, screen.overlayHitAt(hintLine, 0), "the hint is not a recalled entry")

	// A click on either row reaches no entry either.
	for _, line := range []int{noteLine, hintLine} {
		row := r.vpBodyHeight + 1 + line
		r.ViewportSelectStart(2, row)
		click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: 2, mouseRow: row})
		require.Equal(t, "", click.panelAction, "line %d (%q) must fire no recall entry", line, plain[line])
	}

	// The rows the window does show stay clickable: a list row's hit opens
	// the entry the paint drew there.
	shown := -1
	for _, hit := range screen.overlayHits {
		if !strings.HasPrefix(hit.action, memoryRecallEntryAction) {
			continue
		}
		if hit.line < 2 || hit.line >= noteLine {
			continue
		}
		require.Equal(t, hit.action, screen.overlayHitAt(hit.line, hit.col),
			"the row on line %d still fires the entry it draws", hit.line)
		shown = hit.line
		break
	}
	require.NotEqual(t, -1, shown, "a row inside the window is still clickable")
}

// setForcedTermSize pins the terminal size tests render at; (0, 0) clears it.
// Test-file-only on purpose: production code must never override the
// process-wide terminal size (TestProductionCodeNeverOverridesTheTerminalSize
// guards that), and the write is locked because paint goroutines read the size
// beside the test goroutine that pins it.
func setForcedTermSize(width, height int) {
	lastGoodTermMu.Lock()
	forcedTermWidth, forcedTermHeight = width, height
	lastGoodTermMu.Unlock()
}

// TestInlineCodeSpanKeepsItsOwnColour pins inline code as prose rather than
// card chrome. It used to be painted in the settled tool header's amber, so a
// code span inside a card body could be read as part of the header above it.
func TestInlineCodeSpanKeepsItsOwnColour(t *testing.T) {
	useANSI256ColorProfile(t)
	rendered := renderAssistantMarkdownWithWidth("see `pkg/tui/render.go` now", 80, DiffThemeDark)
	if want := "\x1b[38;5;32mpkg/tui/render.go\x1b[0m"; !strings.Contains(rendered, want) {
		t.Fatalf("a code span must carry the inline code colour: want %q in %q", want, rendered)
	}
	if strings.Contains(rendered, "38;5;214") {
		t.Fatalf("a code span must not wear the settled tool header's amber: %q", rendered)
	}
	if !strings.HasPrefix(rendered, "see ") || !strings.HasSuffix(rendered, " now") {
		t.Fatalf("only the quoted text itself may be coloured: %q", rendered)
	}
}

// CommonMark's punctuation flanking rule rejects **（重点）** when Chinese text
// sits directly outside the delimiters. Chinese does not use spaces as word
// boundaries, so assistant prose must still render that emphasis without
// inventing a space between the emphasis and the following character.
func TestAssistantMarkdownEmphasisAtCJKPunctuationBoundaries(t *testing.T) {
	useANSI256ColorProfile(t)
	for _, tc := range []struct {
		name, raw, styled, plain string
	}{
		{
			name:   "reported reply",
			raw:    "你好！我是 **Kimi**，由 **Moonshot AI（月之暗面）**开发。",
			styled: "\x1b[1mMoonshot AI（月之暗面）\x1b[0m开发",
			plain:  "你好！我是 Kimi，由 Moonshot AI（月之暗面）开发。",
		},
		{name: "opening fullwidth parenthesis", raw: "中文**（重点）**中文", styled: "\x1b[1m（重点）\x1b[0m中", plain: "中文（重点）中文"},
		{name: "ASCII parentheses beside CJK", raw: "中文**(重点)**中文", styled: "\x1b[1m(重点)\x1b[0m中", plain: "中文(重点)中文"},
		{name: "curly quotes", raw: "中文**“重点”**中文", styled: "\x1b[1m“重点”\x1b[0m中", plain: "中文“重点”中文"},
		{name: "strong underscores", raw: "中文__（重点）__中文", styled: "\x1b[1m（重点）\x1b[0m中", plain: "中文（重点）中文"},
		{name: "single emphasis", raw: "中文*（重点）*中文", styled: "\x1b[3m（重点）\x1b[0m中", plain: "中文（重点）中文"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered := renderAssistantMarkdownWithWidth(tc.raw, 200, DiffThemeDark)
			if !strings.Contains(rendered, tc.styled) {
				t.Errorf("emphasis was not styled: want %q in %q", tc.styled, rendered)
			}
			if plain := stripANSI(rendered); plain != tc.plain {
				t.Errorf("plain text changed: got %q, want %q", plain, tc.plain)
			}
		})
	}
}

func TestAssistantMarkdownCJKEmphasisDoesNotRelaxLiteralContexts(t *testing.T) {
	useANSI256ColorProfile(t)
	for _, raw := range []string{
		`foo**"bar"**baz`,
		"`中文**（重点）**中文`",
		`中文\*\*（重点）\*\*中文`,
	} {
		rendered := renderAssistantMarkdownWithWidth(raw, 200, DiffThemeDark)
		if strings.Contains(rendered, "\x1b[1m") {
			t.Errorf("literal Markdown %q unexpectedly became bold: %q", raw, rendered)
		}
	}
}

// TestMemorySearchCardBodyPathDoesNotWearTheHeaderAccent pins the card this
// collision was reported on: a memory search whose first body row is the
// matched path as a code span. Body row and header used to be the same amber,
// so the path read as the header's last row and the elapsed time as a
// mid-header one.
func TestMemorySearchCardBodyPathDoesNotWearTheHeaderAccent(t *testing.T) {
	useANSI256ColorProfile(t)
	const matchedPath = "extensions/ad_hoc/notes/2026-11-07T01-14-32-llm-models-in-db-no-dotenv.md"
	queries := []any{
		"connect 登录 火山 coding plan",
		"api_key required non-interactive",
		"volcengine ark 火山方舟",
		"connect command TUI OAuth",
	}
	input := map[string]any{
		"queries": queries,
		"path":    "/Users/doudou/.forebrain/workspace/memories/projects/-Users-doudou-workspace-unionj-cloud-forebrain-harness",
	}
	body, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    input,
		Output: map[string]any{"output": map[string]any{
			"queries":   queries,
			"truncated": false,
			"matches": []any{map[string]any{
				"path":                      matchedPath,
				"match_line_number":         float64(14),
				"content_start_line_number": float64(13),
				"content":                   "line thirteen\n另：同 provider+model 可配多条\nline fifteen",
				"matched_queries":           []any{"api_key required non-interactive"},
				"matched_terms":             []any{"provider"},
			}},
		}},
	}, tool.DefaultMaxFormattedBody)
	if body == "" {
		t.Fatalf("memories_search drew no body for this result")
	}
	lines := renderFrameLines(Frame{
		Kind:     FrameTool,
		Title:    "memories_search",
		StepID:   "call-1",
		Content:  body,
		Final:    true,
		Duration: 700 * time.Millisecond,
		ToolMeta: tool.ToolMeta{ToolName: "memories_search", Status: "completed", Input: input},
	}, 132, DiffThemeDark, 0)

	bodyRow := -1
	for i, line := range lines {
		if strings.HasPrefix(stripANSI(line), "  └ ") {
			bodyRow = i
			break
		}
	}
	if bodyRow <= 0 {
		t.Fatalf("the card drew no body row under its header:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
	header := strings.TrimRight(stripANSI(lines[bodyRow-1]), " ")
	if !strings.HasSuffix(header, "0.7s") {
		t.Fatalf("the header's last row must carry the elapsed time, not the body's: %q", header)
	}
	row := lines[bodyRow]
	if want := "\x1b[38;5;32m" + matchedPath + "\x1b[0m"; !strings.Contains(row, want) {
		t.Fatalf("the matched path must carry the inline code colour: want %q in %q", want, row)
	}
	// The corner is this card's own rule colour — the one amber the row keeps.
	if n := strings.Count(row, "38;5;214m"); n != 1 {
		t.Fatalf("the body row must carry the corner's amber exactly once, got %d: %q", n, row)
	}
	if tail := row[strings.LastIndex(row, "└")+len("└"):]; strings.Contains(tail, "38;5;214") {
		t.Fatalf("nothing after the corner may wear the header accent: %q", tail)
	}
}

// TestPaletteKeepsContentColoursOffCardChrome turns the rule the palette
// comments state — a content colour must stay clear of every card accent —
// into a gate over the constants themselves, so a future change to either
// side is caught with the other in view.
func TestPaletteKeepsContentColoursOffCardChrome(t *testing.T) {
	const palette = "a content colour must stay clear of card chrome"
	colors := []struct{ what, color string }{
		{"inline code", inlineCodeColor},
		{"ordinary tool header", ordinaryToolHeaderColor},
		{"skill card header", skillCardHeaderColor},
		{"reasoning header", reasoningHeaderColor},
		{"marked span", markedSpanColor},
	}
	for i := range colors {
		for j := i + 1; j < len(colors); j++ {
			if colors[i].color == colors[j].color {
				t.Fatalf("%s and %s are both %q: %s", colors[i].what, colors[j].what, colors[i].color, palette)
			}
		}
	}
}

// Deliverable glyphs (moved from the orphan test file glyph_test.go, which had no
// glyph.go to sit beside).

// tuiMarkerGlyphs are the marks the transcript already uses to say what a row
// is or what state it is in. A deliverable glyph that repeated one of them
// would read as that meaning instead of "this file is a spreadsheet".
var tuiMarkerGlyphs = []string{
	toolRunning,            // ○  running tool / waiting
	toolComplete,           // ●  completed tool / system card / worked line
	selectorCheckedGlyph,   // ●  a chosen option
	selectorUncheckedGlyph, // ○  an unchosen one
	"✗",                    // failed
	"•",                    // bullet
	"▤",                    // image marker row
	"◆",                    // plan
	"□",                    // plan item open
	"■",                    // stopped
	"▣",                    // plan item active
	"✓",                    // plan item / goal done
	"✕",                    // plan item dropped
	"▸",                    // collapsed thinking
	"◎",                    // goal started
	"⚠",                    // warning
}

// TestDeliverableGlyphsStayClearOfTUIMarkers keeps the engine's glyph table
// and the terminal's own marks disjoint. The engine cannot import the
// rendering layer, so the check lives here, where both are visible.
func TestDeliverableGlyphsStayClearOfTUIMarkers(t *testing.T) {
	reserved := make(map[string]bool, len(tuiMarkerGlyphs))
	for _, glyph := range tuiMarkerGlyphs {
		reserved[glyph] = true
	}
	for _, kind := range []string{
		"document", "spreadsheet", "presentation", "pdf", "image", "video", "audio",
		"html", "markdown", "text", "archive", "design", "cad", "other",
	} {
		glyph := tool.ArtifactKindGlyph(kind)
		if reserved[glyph] {
			t.Errorf("kind %q draws %q, which is one of the transcript's own marks", kind, glyph)
		}
	}
}

// TestDeliverableGlyphWidthIsMeasured pins that the row is laid out from the
// glyph's measured width, never from an assumed one: ▶, ¶ and friends are
// ambiguous-width, so a terminal may draw them one cell or two, and every row
// must still fit the width it was wrapped to. A glyph measured as zero columns
// (a combining mark) would silently shift the whole row.
func TestDeliverableGlyphWidthIsMeasured(t *testing.T) {
	for kind, glyph := range artifactKindsForTest() {
		if w := lipgloss.Width(glyph); w < 1 {
			t.Fatalf("%s glyph %q measures %d columns", kind, glyph, w)
		}
	}
	f := Frame{Kind: FrameDeliverables, Deliverables: []tool.Deliverable{
		{Title: strings.Repeat("很长的中文标题", 6), Kind: "presentation", RelPath: "输出/" + strings.Repeat("很长的中文路径", 6) + "/季度回顾.pptx", Size: 1259520},
		{Title: "ddl.sql", Kind: "text", RelPath: "db/ddl.sql", Size: 288},
	}}
	for _, width := range []int{40, 80} {
		lines, _ := renderFrameLinesWithAgents(f, width, DiffThemeDark, 0)
		if len(lines) < 2 {
			t.Fatalf("width %d rendered %d lines", width, len(lines))
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w > width {
				t.Fatalf("width %d: row %d is %d columns: %q", width, i, w, line)
			}
		}
		// The wrapped rows of the long title continue one cell further in than
		// its first row, which is what the fold counts files by.
		plain := make([]string, len(lines))
		for i, line := range lines {
			plain[i] = sgrPattern.ReplaceAllString(line, "")
		}
		if !startsDeliverableRow(plain[0]) {
			t.Fatalf("width %d: first row %q is not a deliverable row", width, plain[0])
		}
		if startsDeliverableRow(plain[1]) {
			t.Fatalf("width %d: wrapped row %q looks like a new deliverable", width, plain[1])
		}
	}
}

// TestDeliverableRowShowsThePathNotTheTitle pins the row's label rule: a row
// is located by its path — the workspace-relative path for files inside the
// project, the absolute path for a run artifact outside it — and the model's
// semantic title never reaches the row. A row with no path and no name has
// nothing to locate and draws no line.
func TestDeliverableRowShowsThePathNotTheTitle(t *testing.T) {
	f := Frame{Kind: FrameDeliverables, Deliverables: []tool.Deliverable{
		{Title: "完成结果文档的语义说明", Name: "result.md", Kind: "markdown", RelPath: filepath.ToSlash(filepath.Join("docs", "nested", "result.md"))},
		{Title: "外部计划文件", Name: "plan.md", Kind: "markdown", RelPath: "/var/elsewhere/plan.md"},
		{Title: "title only", Kind: "text"},
	}}
	lines, _ := renderFrameLinesWithAgents(f, 100, DiffThemeDark, 0)
	plain := stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, "完成结果文档的语义说明") || strings.Contains(plain, "外部计划文件") {
		t.Fatalf("a semantic title became the row's label:\n%s", plain)
	}
	if !strings.Contains(plain, filepath.ToSlash(filepath.Join("docs", "nested", "result.md"))) {
		t.Fatalf("the workspace-relative nested path is missing:\n%s", plain)
	}
	if !strings.Contains(plain, "/var/elsewhere/plan.md") {
		t.Fatalf("the out-of-scope absolute path is missing:\n%s", plain)
	}
	if strings.Contains(plain, "title only") {
		t.Fatalf("a row with no path and no name drew a line:\n%s", plain)
	}
	if len(lines) != 2 {
		t.Fatalf("rows = %d, want the two located files only: %q", len(lines), lines)
	}
}

// TestDeliverableRowShowsTurnDiffCounts pins the counts rule: a row whose path
// the turn changed carries its net +N -N at the end of the line — multiple
// changes to the same path add up, an absolute diff path under the working
// directory matches the row's relative one, and a binary change or a path the
// turn never touched shows nothing rather than a guessed zero pair.
func TestDeliverableRowShowsTurnDiffCounts(t *testing.T) {
	// An absolute root in the host's spelling: "/w" carries no volume on
	// Windows, so the absolute diff path below would not be under it there.
	cwd := filepath.FromSlash("/w")
	if runtime.GOOS == "windows" {
		cwd = `C:\w`
	}
	rel := filepath.ToSlash(filepath.Join("docs", "result.md"))
	absDiff := filepath.Join(cwd, "docs", "result.md")
	f := Frame{Kind: FrameDeliverables, Deliverables: []tool.Deliverable{
		{Title: "result", Name: "result.md", Kind: "markdown", RelPath: rel},
		{Title: "bin", Name: "app.bin", Kind: "other", RelPath: "out/app.bin"},
		{Title: "untouched", Name: "notes.md", Kind: "markdown", RelPath: "docs/notes.md"},
	}}
	f.TurnDiffs = []event.TurnDiffFile{
		{Path: absDiff, Added: 2, Deleted: 0},
		{Path: rel, Added: 3, Deleted: 1},
		{Path: "out/app.bin", Binary: true, Status: "modified"},
		{Path: "docs/notes.md", Added: 0, Deleted: 0},
	}
	lines, _ := renderFrameLinesWithAgents(f, 100, DiffThemeDark, 0, cwd)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"+5", "-1"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("the accumulated counts %q are missing:\n%s", want, plain)
		}
	}
	row := ""
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, rel) {
			row = line
		}
	}
	if row == "" {
		t.Fatalf("the delivered row is missing:\n%s", plain)
	}
	if !strings.Contains(row, "+5") || !strings.Contains(row, "-1") {
		t.Fatalf("row %q carries the wrong counts", row)
	}
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "app.bin") && (strings.Contains(line, "+") || strings.Contains(line, "-")) {
			t.Fatalf("a binary change shows counts: %q", line)
		}
		if strings.Contains(line, "notes.md") && (strings.Contains(line, "+0") || strings.Contains(line, "-0")) {
			t.Fatalf("an unchanged file shows a zero pair: %q", line)
		}
	}
	// A width that forces the path to wrap still fits the terminal: the counts
	// ride the row, not the terminal's edge.
	narrow, _ := renderFrameLinesWithAgents(f, 34, DiffThemeDark, 0, cwd)
	for i, line := range narrow {
		if w := lipgloss.Width(line); w > 34 {
			t.Fatalf("width 34: row %d is %d columns: %q", i, w, line)
		}
	}
}

// artifactKindsForTest lists the classes the glyph table covers, so the width
// check walks the same set the coverage test does.
func artifactKindsForTest() map[string]string {
	out := map[string]string{}
	for _, kind := range []string{
		"document", "spreadsheet", "presentation", "pdf", "image", "video", "audio",
		"html", "markdown", "text", "archive", "design", "cad", "other",
	} {
		out[kind] = tool.ArtifactKindGlyph(kind)
	}
	return out
}

// Footer labels that prefer a model display name (moved from the orphan test file
// subagent_footer_display_test.go, which had no subagent_footer_display.go beside it).

// The subagent run footer names the model the way the composer footer does:
// the vendor listing's display name, not the opaque subscription wire id
// (qodercn/gfmodel -> qodercn/GLM-5.3-Flash). A spawn that named no model
// names nothing rather than borrowing the conversation's.
func TestSubagentModelFooterLabelUsesDisplayName(t *testing.T) {
	llm.SetBuiltinModels("qodercn", []llm.Model{
		{ID: "gfmodel", Name: "GLM-5.3-Flash"},
		{ID: "noname"},
	})
	t.Cleanup(func() { llm.SetBuiltinModels("qodercn", nil) })
	for _, tc := range []struct {
		provider, model, want string
	}{
		{"qodercn", "gfmodel", "qodercn/GLM-5.3-Flash"},
		{"qodercn", "noname", "qodercn/noname"}, // wire id when the listing names none
		{"", "gfmodel", "gfmodel"},
		{"qodercn", "", ""},
		{"", "", ""},
	} {
		if got := subagentModelFooterLabel(tc.provider, tc.model, ""); got != tc.want {
			t.Fatalf("subagentModelFooterLabel(%q, %q) = %q, want %q", tc.provider, tc.model, got, tc.want)
		}
	}
}

// A subagent spawned on a custom row is named by the provider whose data
// describes that row, the way the composer footer names it (owner 2026-12-14):
// two custom rows of one model are two spawns, and the footer that read
// 「custom/minimax-m4」 for both could not tell them apart.
func TestSubagentModelFooterLabelNamesACustomRowByItsDataProvider(t *testing.T) {
	for _, tc := range []struct {
		provider, model, catalogProvider, want string
	}{
		{"custom", "minimax-m4", "minimax", "minimax/minimax-m4"},
		{"custom", "minimax-m4", "autocode", "autocode/minimax-m4"},
		{"custom", "minimax-m4", "", "custom/minimax-m4"},    // no data provider named: as before
		{"qodercn", "gfmodel", "minimax", "qodercn/gfmodel"}, // only a custom row is renamed
		{"custom", "", "minimax", ""},                        // a spawn that named no model names nothing
	} {
		if got := subagentModelFooterLabel(tc.provider, tc.model, tc.catalogProvider); got != tc.want {
			t.Fatalf("subagentModelFooterLabel(%q, %q, %q) = %q, want %q", tc.provider, tc.model, tc.catalogProvider, got, tc.want)
		}
	}
}

// The image-rejection notice names the refusing model with the vendor's
// display name — the same label the footer uses — not the opaque wire id.
func TestImageRejectedLineUsesDisplayName(t *testing.T) {
	llm.SetBuiltinModels("qodercn", []llm.Model{{ID: "gfmodel", Name: "GLM-5.3-Flash"}})
	t.Cleanup(func() { llm.SetBuiltinModels("qodercn", nil) })
	line := imageRejectedLine(event.ImageRejectedPayload{Provider: "qodercn", Model: "gfmodel", Reason: "unsupported image"})
	if !strings.Contains(line, "qodercn/GLM-5.3-Flash") || strings.Contains(line, "qodercn/gfmodel") {
		t.Fatalf("line = %q, want the display name not the wire id", line)
	}
	// A model the listing names none keeps the wire id.
	plain := imageRejectedLine(event.ImageRejectedPayload{Provider: "acme", Model: "vision-model"})
	if !strings.Contains(plain, "acme/vision-model") {
		t.Fatalf("line = %q, want the wire id when no display name", plain)
	}
}

// A subagent card's third layer — the latest tool call — is one row: cut at the
// card's right edge with an ellipsis, never wrapped into a paragraph.
func TestSubagentCardLatestToolIsOneElidedRow(t *testing.T) {
	const longCommand = "python3 - <<'EOF' s = open('pkg/run/runner.go').read() old = '''// WithConfig is SetConfig in construction form''' " +
		"new = old + '''// NewDeps is SetConfig in value-construction form''' assert old in s; s = s.replace(old, new, 1) " +
		"open('pkg/run/runner.go','w').write(s) print('NewDeps added') EOF"
	const wideCommand = "python3 - <<'EOF' 重构 " + "读取 subagent 卡片第三层的最近一次工具调用并输出为一行 " +
		"然后比较终端宽度决定是否截断 " + "EOF"

	cases := []struct {
		name  string
		width int
		label string
	}{
		{name: "long shell command at 120 columns", width: 120, label: longCommand},
		{name: "long shell command at 60 columns", width: 60, label: longCommand},
		{name: "wide characters are counted in columns", width: 80, label: wideCommand},
		{name: "unbroken token stays one row", width: 120, label: strings.Repeat("x", 400)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fanoutState{
				StepID: "fanout-elide", Verb: "continue", Running: true,
				Tasks: []FanoutTaskState{{
					Title: "Execute plan 302", AgentID: "agent-1", Status: "running",
					ToolTotal: 1, RecentTools: []fanoutToolEntry{{StepID: "tool-1", Label: tc.label}},
				}},
			}
			f := (&Reducer{}).emitFanoutFrame(fs)
			var rows []string
			for _, line := range renderFrameLines(f, tc.width, DiffThemeDark, 0) {
				if plain := stripANSI(line); strings.TrimSpace(plain) != "" {
					rows = append(rows, plain)
				}
			}
			// header + task row + the one tool row.
			if len(rows) != 3 {
				t.Fatalf("card draws %d rows, want 3:\n%s", len(rows), strings.Join(rows, "\n"))
			}
			toolRow := rows[2]
			if !strings.Contains(toolRow, "└ ") || !strings.HasSuffix(toolRow, "…") {
				t.Fatalf("tool row = %q, want one row ending in an ellipsis", toolRow)
			}
			if got, max := displayLineWidth(toolRow), tc.width-contentRightMargin; got > max {
				t.Fatalf("tool row is %d columns wide, want at most %d: %q", got, max, toolRow)
			}
		})
	}
}

// A command that fits keeps every character: the elision adds nothing to pay
// for on the rows that were already fine.
func TestSubagentCardLatestToolShortCommandIsUntouched(t *testing.T) {
	fs := &fanoutState{
		StepID: "fanout-short", Verb: "continue", Running: true,
		Tasks: []FanoutTaskState{{
			Title: "Execute plan 302", AgentID: "agent-1", Status: "running",
			ToolTotal: 1, RecentTools: []fanoutToolEntry{{StepID: "tool-1", Label: "sleep 8"}},
		}},
	}
	f := (&Reducer{}).emitFanoutFrame(fs)
	var rows []string
	for _, line := range renderFrameLines(f, 120, DiffThemeDark, 0) {
		if plain := stripANSI(line); strings.TrimSpace(plain) != "" {
			rows = append(rows, plain)
		}
	}
	if len(rows) != 3 || !strings.HasSuffix(rows[2], "└ sleep 8") || strings.Contains(rows[2], "…") {
		t.Fatalf("short command row changed:\n%s", strings.Join(rows, "\n"))
	}
}

// The elision is the third layer's alone: a failed task's reason still wraps,
// because a reader has to be able to read all of it.
func TestSubagentCardReasonStillWraps(t *testing.T) {
	const reason = "The provider is rate-limiting this account — available again in 1h 3m, at 2026-09-07 15:40 CST."
	fs := &fanoutState{
		StepID: "fanout-reason", Verb: "run", Running: false,
		Tasks: []FanoutTaskState{{
			Title: "read-only investigation", AgentID: "agent-1", Status: "failed",
			Error: reason,
		}},
	}
	f := (&Reducer{}).emitFanoutFrame(fs)
	var rows []string
	for _, line := range renderFrameLines(f, 60, DiffThemeDark, 0) {
		if plain := stripANSI(line); strings.TrimSpace(plain) != "" {
			rows = append(rows, plain)
		}
	}
	// header + task row + the reason on at least two rows.
	if len(rows) < 4 {
		t.Fatalf("card draws %d rows, want the failure reason wrapped onto more:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	for _, row := range rows {
		if strings.HasSuffix(row, "…") {
			t.Fatalf("a row was elided, want the reason wrapped whole: %q", row)
		}
	}
}

// The pause that replaces the last call is the third layer too, so it obeys the
// same one-row rule.
func TestSubagentCardPausedRowIsOneRow(t *testing.T) {
	fs := &fanoutState{
		StepID: "fanout-paused", Verb: "continue", Running: true,
		Tasks: []FanoutTaskState{{
			Title: "Execute plan 302", AgentID: "agent-1", Status: "running", Paused: true,
			ToolTotal: 1, RecentTools: []fanoutToolEntry{{StepID: "tool-1", Label: strings.Repeat("very long command ", 40)}},
		}},
	}
	f := (&Reducer{}).emitFanoutFrame(fs)
	var rows []string
	for _, line := range renderFrameLines(f, 120, DiffThemeDark, 0) {
		if plain := stripANSI(line); strings.TrimSpace(plain) != "" {
			rows = append(rows, plain)
		}
	}
	if len(rows) != 3 || !strings.HasSuffix(rows[2], "waiting for your message") {
		t.Fatalf("paused row = %q", strings.Join(rows, "\n"))
	}
}

// A paused subagent is still a conversation the reader can act on — it is the
// one waiting for their message — so the roster keeps listing it and keeps
// taking the keyboard, and its row says "paused" so it cannot be mistaken for
// one that is still working.
func TestRosterListsPausedSubagentAsPaused(t *testing.T) {
	paused := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "primary", Kind: "primary", Label: "main", Status: "running"},
		{ID: "sub-paused", Kind: "subagent", Label: "general-purpose", Status: "paused", Title: "network probe"},
	}}
	if !agentRosterHasLiveSubagent(paused) {
		t.Fatal("a paused subagent is a live conversation the roster must keep listing")
	}
	if !agentRosterOperable(paused, true) {
		t.Fatal("the roster must stay operable while the only subagent is paused")
	}
	lines := formatAgentRosterLines(paused, false, -1, 120)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "paused") {
		t.Fatalf("the paused row does not say paused:\n%s", joined)
	}
	if !strings.Contains(joined, "general-purpose  network probe paused") {
		t.Fatalf("paused row = %q, want the detail followed by \"paused\"", joined)
	}

	running := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "sub-running", Kind: "subagent", Label: "general-purpose", Status: "running", Title: "network probe"},
	}}
	if lines := formatAgentRosterLines(running, false, -1, 120); strings.Contains(strings.Join(lines, "\n"), "paused") {
		t.Fatalf("a running row said paused: %q", lines)
	}

	// Only an ended execution leaves the roster with nothing to show.
	if agentRosterHasLiveSubagent(AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "sub-done", Kind: "subagent", Label: "general-purpose", Status: "done"},
	}}) {
		t.Fatal("a finished subagent is not a live conversation")
	}
}

// TestShellRawBodyDropsHistoricalUnavailableNote pins the TUI half of the
// owner's 2026-11-18 ruling: a card body written before the engine stopped
// speaking about its own diff failures must not fall back to showing that line
// as command output. The engine writes no such body any more, so the shapes
// here are hand-built, exactly as an old session stored them.
func TestShellRawBodyDropsHistoricalUnavailableNote(t *testing.T) {
	// A silent command's old card: no stdout section, so the body reaches the
	// raw-body fallback, whose only content was the note.
	silent := "**shell**\n\ninput:\n\n```json\n{\n  \"command\": \"touch marker.txt\"\n}\n```\n\n" +
		"(file diff unavailable for this command)\n\n"
	silentFacts := factsOfEvent(t, tool.StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "shell",
		Input:  map[string]any{"command": "touch marker.txt"},
		Output: map[string]any{"exit_code": 0},
	})
	if _, ok := renderShellDiffCard(silentFacts, DiffThemeDark, termWidthOrDefault()); ok {
		t.Fatalf("renderShellDiffCard accepted facts with no diff blocks:\n%s", silent)
	}
	if got := formatShellOutput(silent); got != "" {
		t.Fatalf("formatShellOutput = %q, want the empty state (the note is not output)", got)
	}
	if got := visibleToolOutput(silent); got != "" {
		t.Fatalf("visibleToolOutput = %q, want the empty state (the note is not output)", got)
	}

	// The same note next to a stdout section: the sections path never sees the
	// note, and the output reads as it always did.
	withStdout := "**shell**\n\ninput:\n\n```json\n{\n  \"command\": \"go test ./...\"\n}\n```\n\n" +
		"stdout:\n\n```text\nok  example.com/pkg\n```\n\n" +
		"(file diff unavailable for this command)\n\n"
	if got, want := formatShellOutput(withStdout), "ok  example.com/pkg"; got != want {
		t.Fatalf("formatShellOutput = %q, want %q", got, want)
	}

	// Command output that merely prints the sentence is output: the fallback
	// must not eat it.
	printed := "**shell**\n\ninput:\n\n```json\n{\n  \"command\": \"echo note\"\n}\n```\n\n" +
		"stdout:\n\n```text\n(file diff unavailable for this command)\n```\n\n"
	if got, want := formatShellOutput(printed), "(file diff unavailable for this command)"; got != want {
		t.Fatalf("formatShellOutput = %q, want %q", got, want)
	}
}

func TestProcessStartCardBodyDoesNotRepeatTheCommand(t *testing.T) {
	content := `{"command":"npm run dev","id":3,"log":"/state/process/3.log","pid":42,"running":true}`
	input := map[string]any{"action": "start", "command": "npm run dev"}
	body := formatToolContentWithInput("process", content, "", input)
	if strings.Contains(body, "npm run dev") {
		t.Fatalf("the start body repeats the command the head already names:\n%s", body)
	}
	if !strings.Contains(body, "Id: 3") {
		t.Fatalf("the start body lost the fields it owns:\n%s", body)
	}
	// The log card's head names the command too (plan 380, owner 2026-11-24), so
	// its body drops both the command and the id.
	logged := `{"bytes":12,"command":"npm run dev","id":3,"lines":1,"log":"/state/process/3.log","running":true,"tail":"hi"}`
	got := formatToolContentWithInput("process", logged, "", map[string]any{"action": "log", "id": 3})
	if strings.Contains(got, "Command: npm run dev") {
		t.Fatalf("the log body repeats the command its head already names:\n%s", got)
	}
	if strings.Contains(got, "Id: 3") {
		t.Fatalf("the log body repeats the id:\n%s", got)
	}
	if !strings.Contains(got, "Log: /state/process/3.log") {
		t.Fatalf("the log body lost the fields it owns:\n%s", got)
	}
}

// peerLetterFrame is a `↘ Received a message from <sender>` card carrying the
// multi-line Markdown another session wrote (plan 397).
func peerLetterFrame() Frame {
	return Frame{
		Kind: FrameSystem, Title: "Received a message from b",
		Content:      "# 397 结果\n\n## 判定表\n\n| 锚点 | 判定 |\n|---|---|\n| a | MATCH |\n\n- one\n- two",
		MarkdownBody: true, Marker: "↘", Final: true,
	}
}

// TestPeerLetterCardFoldsBeyondThreeLines pins the fold a peer letter joins with
// the other collapsible cards (plan 397): a report over three rendered rows
// folds behind the same three-row preview and hint a tool output gets, and its
// folded header is the very header the full card draws — never a tool verb like
// "Called" the tool header would otherwise word for it.
func TestPeerLetterCardFoldsBeyondThreeLines(t *testing.T) {
	vm := viewModel{}
	block := vm.append(peerLetterFrame())
	if !block.collapsible {
		t.Fatal("a peer letter must fold like a tool output")
	}
	full, _ := renderFrameLinesWithAgents(block.displayFrame(), 80, DiffThemeDark, 0)
	if len(full) <= toolOutputMaxLines+1 {
		t.Fatalf("the letter rendered %d rows, too few to fold:\n%s", len(full), strings.Join(full, "\n"))
	}
	folded, headerLocal := foldBlockLines(block, full, 80, 0, "")
	if headerLocal != 0 {
		t.Fatalf("collapsed header row = %d, want 0 so the hint row is clickable", headerLocal)
	}
	if got, want := len(folded), toolOutputMaxLines+2; got != want {
		t.Fatalf("collapsed rows = %d, want %d (header + %d preview + hint):\n%s", got, want, toolOutputMaxLines, stripANSI(strings.Join(folded, "\n")))
	}
	if plain := stripANSI(folded[len(folded)-1]); !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("hint = %q", plain)
	}
	if got, want := stripANSI(folded[0]), stripANSI(full[0]); got != want {
		t.Fatalf("folded header = %q, want the full card's own %q", got, want)
	}
	if strings.Contains(stripANSI(folded[0]), "Called") {
		t.Fatalf("folded header worded itself as a tool call: %q", stripANSI(folded[0]))
	}

	block.expanded = true
	expanded, _ := foldBlockLines(block, full, 80, 0, "")
	if len(expanded) != len(full) {
		t.Fatalf("expanded rows = %d, want the full %d", len(expanded), len(full))
	}
	if plain := stripANSI(strings.Join(expanded, "\n")); strings.Contains(plain, "more lines") {
		t.Fatalf("expanded letter still shows the fold hint:\n%s", plain)
	}
}

// TestPeerLetterFoldClickExpands pins the click on a folded peer letter (plan
// 397): the hint row toggles the block open and a body row folds it back.
func TestPeerLetterFoldClickExpands(t *testing.T) {
	vm := viewModel{}
	block := vm.append(peerLetterFrame())

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	hintRow := -1
	for i, line := range vr.lines {
		if strings.Contains(stripANSI(line), "more lines (click to expand)") {
			hintRow = i
			break
		}
	}
	if hintRow < 0 {
		t.Fatalf("no fold hint on screen:\n%s", stripANSI(strings.Join(vr.lines, "\n")))
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatal("clicking the hint did not expand the letter")
	}
	if !block.expanded {
		t.Fatal("the letter did not expand")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	if plain := stripANSI(strings.Join(expanded.lines, "\n")); strings.Contains(plain, "more lines") {
		t.Fatalf("expanded screen still shows the hint:\n%s", plain)
	}
	if len(expanded.lines) <= len(vr.lines) {
		t.Fatalf("expanded screen drew %d rows, want more than the folded %d", len(expanded.lines), len(vr.lines))
	}
	if !vm.toggleAtScreenRow(expanded, 1) {
		t.Fatal("clicking a body row did not fold the letter back")
	}
	if block.expanded {
		t.Fatal("the letter did not fold back")
	}
}

// TestPeerSendCardRendersMessageMarkdownAndFolds pins the sent-message card
// (plan 397): the message is the model's Markdown and is rendered as such, the
// whole message travels — the fourth line no longer vanishes — and an overlong
// body folds with the same hint every other card uses.
func TestPeerSendCardRendersMessageMarkdownAndFolds(t *testing.T) {
	evt := tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "peer_send",
		Input:    map[string]any{"to": "proj-ff", "message": "# head\n\n- one\n- two\n- three\n- four"},
		Output:   map[string]any{"output": `{"status":"delivered","to":"proj-ff","peer_status":"idle"}`},
	}
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	f := Frame{Kind: FrameTool, Title: "peer_send", Final: true, Content: body, ToolMeta: tool.BuildToolMeta(evt)}

	full, _ := renderFrameLinesWithAgents(f, 80, DiffThemeDark, 0)
	plain := stripANSI(strings.Join(full, "\n"))
	if strings.Contains(plain, "# head") {
		t.Fatalf("the message was not rendered as Markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "four") {
		t.Fatalf("the message's fourth line vanished:\n%s", plain)
	}
	if !strings.Contains(plain, "Sent to proj-ff (idle).") {
		t.Fatalf("the card lost its delivery footnote:\n%s", plain)
	}

	vm := viewModel{}
	block := vm.append(f)
	if !block.collapsible {
		t.Fatal("a peer_send card must fold")
	}
	folded, headerLocal := foldBlockLines(block, full, 80, 0, "")
	if headerLocal != 0 {
		t.Fatalf("collapsed header row = %d, want 0", headerLocal)
	}
	if plain := stripANSI(folded[len(folded)-1]); !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("hint = %q", plain)
	}
	if plain := stripANSI(folded[1]); !strings.HasPrefix(plain, "  └ ") {
		t.Fatalf("preview row = %q, want the rendered Markdown row under the collapsible-card prefix", plain)
	}
}

// A queued delivery note and a queued forwarded-message notice are transport
// text: the queue shows what they say in one line each, never the
// system-reminder wrapper and never the English prose the model reads (plan
// 420). An envelope still wins its own reading — a letter that quotes a note
// inside itself is still a letter — and text that is none of these is shown as
// it arrived.
func TestPeerQueuedLineShowsDeliveryNotePlain(t *testing.T) {
	note := "<system-reminder>\nPeer message delivery update:\n" +
		"- to builder: held by the receiving session; it has not seen your message yet.\n" +
		"</system-reminder>"
	if got, want := peerQueuedLine(note), "Delivery update: builder (Waiting for release)"; got != want {
		t.Fatalf("delivery note line = %q, want %q", got, want)
	}

	forwarded := "<system-reminder>\nA peer message addressed to your subagent builder arrived after that subagent finished, " +
		"so it is delivered to you. Decide whether to continue the subagent with subagent_continue or to answer the sender yourself.\n" +
		"</system-reminder>"
	if got, want := peerQueuedLine(forwarded), "Message for builder forwarded to you"; got != want {
		t.Fatalf("forwarded notice line = %q, want %q", got, want)
	}

	// The note whose wrapper and list a build squashed onto one line has no
	// rows to read: the wrapper still comes off, in the queue as on the card,
	// so the reader never sees the tags (owner's screenshot, plan 420).
	squashed := "<system-reminder> Peer message delivery update: - to builder: held by the receiving session; it has not seen your message yet. </system-reminder>"
	if got := peerQueuedLine(squashed); strings.Contains(got, "system-reminder") || strings.Contains(got, "Peer message delivery update:") {
		t.Fatalf("a squashed note kept the wrapper in the queue: %q", got)
	}

	// A letter quoting a delivery note is the sender's words, all of them: the
	// envelope's own reading comes first, so nothing inside it is rewritten.
	letter := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: note})
	if got := peerQueuedLine(letter); strings.Contains(got, "Delivery update:") {
		t.Fatalf("a letter quoting a note was rewritten as the note: %q", got)
	} else if !strings.Contains(got, "held by the receiving session") {
		t.Fatalf("a letter quoting a note lost its body: %q", got)
	}

	// What the person typed is theirs.
	typed := "please reword:\n- to builder: nothing delivered"
	if got := peerQueuedLine(typed); got != typed {
		t.Fatalf("typed text was rewritten: %q", got)
	}
}

// The queue preview draws that one line, so the wrapper cannot reach the
// reader through the row either.
func TestComposerPreviewDrawsDeliveryNoteAsOnePlainLine(t *testing.T) {
	note := "<system-reminder>\nPeer message delivery update:\n" +
		"- to builder: held by the receiving session; it has not seen your message yet.\n" +
		"</system-reminder>"
	rendered := strings.Join(queuePreviewPlainLines(ComposerPendingInputPreview{QueuedMessages: []string{note}}, 100), "\n")
	if strings.Contains(rendered, "system-reminder") || strings.Contains(rendered, "delivery update") {
		t.Fatalf("the queue preview kept the transport's words:\n%s", rendered)
	}
	if !strings.Contains(rendered, "Delivery update: builder (Waiting for release)") {
		t.Fatalf("the queue preview lost the receipt:\n%s", rendered)
	}
}

func TestCJKComposerBlockNoExtraBlankLines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	text := "到底是发生了什么事情"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	plain := stripANSI(strings.Join(r.vpLastComposer.lines, "\n"))
	fmt.Println("Composer lines:")
	for i, line := range r.vpLastComposer.lines {
		fmt.Printf("  %d: %q\n", i, stripANSI(line))
	}
	fmt.Printf("Total lines: %d\n", len(r.vpLastComposer.lines))
	fmt.Printf("Cursor: row=%d col=%d\n", r.vpLastComposer.cursorRow, r.vpLastComposer.cursorCol)

	// A normal composer with short CJK text should have exactly:
	// blank spacer + border + prompt line + border + footer = 5 lines
	if len(r.vpLastComposer.lines) != 5 {
		t.Fatalf("expected 5 composer lines for short CJK text, got %d\nplain:\n%s", len(r.vpLastComposer.lines), plain)
	}
}

func TestCJKComposerPaintOutputNoExtraBlankLines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	text := "到底是发生了什么事情"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	output := out.String()
	// Count how many lines the output contains (transcript + composer)
	lines := strings.Split(output, "\r\n")
	fmt.Printf("Paint output has %d CRLF-separated chunks\n", len(lines))

	// The composer block should be bottom-pinned; the last few lines should be
	// the composer content with no trailing blank lines.
	for i := len(lines) - 5; i < len(lines); i++ {
		if i >= 0 {
			fmt.Printf("  line %d: %q\n", i, stripANSI(lines[i]))
		}
	}
}

func TestCJKComposerWithTrailingNewlines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Simulate draft text with trailing newlines (possible IME artifact).
	text := "到底是发生了什么事情\n\n\n"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	fmt.Println("Composer lines with trailing newlines:")
	for i, line := range r.vpLastComposer.lines {
		fmt.Printf("  %d: %q\n", i, stripANSI(line))
	}
	fmt.Printf("Total lines: %d\n", len(r.vpLastComposer.lines))
}

func TestResumeAfterDenialNotifiesExitPlanCardWithFeedback(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, "Please add rollback criteria."); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "make a plan")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:   act.ID,
		RunID:      run.ID,
		SessionID:  "session-1",
		ToolName:   "exit_plan_mode",
		ToolStepID: "exit-call-1",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "exit-call-1",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`},
		})},
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "exit-call-1" || event.Msg.ToolName != "exit_plan_mode" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "denied" || event.Msg.Content != "Please add rollback criteria." {
			t.Fatalf("notification terminal state = %#v", event.Msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied exit-plan notification")
	}
}

func TestPendingApprovalToolStepIDUsesMatchingLastToolCall(t *testing.T) {
	snapshot := []llm.Message{llm.AssistantMessage(nil,
		llm.ToolCall{ID: "other-call", Function: llm.FunctionCall{Name: "shell"}},
		llm.ToolCall{ID: "exit-call", Function: llm.FunctionCall{Name: "exit_plan_mode"}},
	)}
	if got := turn.PendingApprovalToolStepID(snapshot, "exit_plan_mode"); got != "exit-call" {
		t.Fatalf("step ID = %q, want exit-call", got)
	}
	if got := turn.PendingApprovalToolStepID(snapshot, "missing"); got != "" {
		t.Fatalf("missing tool step ID = %q, want empty", got)
	}
}

func TestResumeAfterDenialCancelsOriginatingReadFileCard(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", map[string]any{"path": "/outside"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "read outside file")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "completed-call", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"pwd"}`}},
			llm.ToolCall{ID: "read-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/outside/note.txt","offset":0,"limit":20}`}},
		),
		llm.ToolResultMessage("completed-call", llm.Text("/workspace")),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "request_permissions",
		ToolStepID:      "read-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "read-call-1" || event.Msg.ToolName != "read_file" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "canceled" || event.Msg.ToolPhase != "tool_call_completed" || event.Msg.Duration != 0 {
			t.Fatalf("notification terminal state = %#v", event.Msg)
		}
		if event.Msg.FilePath != "/outside/note.txt" || event.Msg.ToolMeta.Input["file_path"] != "/outside/note.txt" {
			t.Fatalf("notification input = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Input["limit"] != float64(20) {
			t.Fatalf("notification structured input = %#v", event.Msg.ToolMeta.Input)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for canceled read-file notification")
	}
}

func TestResumeAfterDenialMarksDirectRequestPermissionsCardDenied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", map[string]any{"request_permissions": true})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "request extra permissions")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// The model called request_permissions directly, so the pending tool call
	// is the request_permissions call itself.
	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "rp-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "request_permissions", Arguments: `{"reason":"inspect","permissions":{"file_system":{"read":["/outside"]}}}`}},
		),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "request_permissions",
		ToolStepID:      "rp-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "rp-call-1" || event.Msg.ToolName != "request_permissions" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "denied" {
			t.Fatalf("notification status = %q want denied", event.Msg.ToolMeta.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied request_permissions notification")
	}
}

func TestPendingApprovalToolCallAllowedRootUsesUnresolvedOriginalCall(t *testing.T) {
	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "completed-call", Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"pwd"}`}},
			llm.ToolCall{ID: "read-call", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/outside/note.txt"}`}},
		),
		llm.ToolResultMessage("completed-call", llm.Text("/workspace")),
	}
	call, ok := turn.PendingApprovalToolCall(snapshot, "request_permissions", "")
	if !ok || call.ID != "read-call" || call.Function.Name != "read_file" {
		t.Fatalf("pending call = %#v, ok=%t", call, ok)
	}
}

// compactCheckpointFrame builds a finalized compact block whose body is a
// Markdown checkpoint long enough to fold.
func compactCheckpointFrame() Frame {
	return Frame{
		Kind: FrameMemoryCompact, Title: compactTitleDone, StepID: "compact-1", Final: true,
		Summary: "120k → 28k tokens (−76%) 3s",
		Content: "# Context Checkpoint: Filter pip artifacts\n\n## Goal\n\n- item one\n- item two\n- item three\n\nTrailing **prose** about the checkpoint.\n",
	}
}

// A folded compact block promises "click to expand" on its truncation hint, so
// every row of the block — not just the header — must toggle it.
func TestCompactBlockTogglesOnAnyRow(t *testing.T) {
	vm := &viewModel{}
	vm.append(compactCheckpointFrame())
	vr := renderViewport(vm, 90, 40, 0, DiffThemeDark)
	if len(vr.lines) < 2 {
		t.Fatalf("compact block did not fold: %d lines", len(vr.lines))
	}
	hintRow := len(vr.lines) - 1
	if !strings.Contains(vr.lines[hintRow], "click to expand") {
		t.Fatalf("last folded row is not the truncation hint: %q", vr.lines[hintRow])
	}
	for row := range vr.lines {
		if !vr.isClickableRow(row, vm) {
			t.Errorf("row %d is not clickable", row)
		}
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatalf("clicking the truncation hint did not expand the block")
	}
	expanded := renderViewport(vm, 90, 60, 0, DiffThemeDark)
	if len(expanded.lines) <= len(vr.lines) {
		t.Fatalf("expanded block is not longer: %d <= %d", len(expanded.lines), len(vr.lines))
	}
	if !vm.toggleAtScreenRow(expanded, 0) {
		t.Fatalf("clicking the header did not collapse the block")
	}
}

// The compact body carries only the checkpoint, rendered as Markdown: no
// strategy/reason debug lines, and no literal "#"/list markup.
func TestCompactBlockRendersCheckpointAsMarkdown(t *testing.T) {
	vm := &viewModel{}
	f := compactCheckpointFrame()
	vm.append(f)
	if b := vm.blocks[0]; b != nil {
		b.expanded = true
	}
	lines := renderViewport(vm, 90, 60, 0, DiffThemeDark).lines
	body := strings.Join(lines, "\n")
	for _, banned := range []string{"strategy:", "model_context_window_pressure", "# Context Checkpoint"} {
		if strings.Contains(body, banned) {
			t.Errorf("compact body still contains %q:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "Context Checkpoint: Filter pip artifacts") {
		t.Errorf("checkpoint heading missing:\n%s", body)
	}
	if !strings.Contains(body, "item three") {
		t.Errorf("checkpoint body missing:\n%s", body)
	}
	// The banner belongs on the header line, next to the title.
	if !strings.Contains(lines[0], compactTitleDone+" 120k → 28k tokens (−76%) 3s") {
		t.Errorf("header lost the compact banner: %q", lines[0])
	}
}

// TestPaintCJKCaretColumn enables viewport mode + software cursor and verifies
// the painted caret CUP column matches the expected display column for each
// cursor position in CJK text. The composer prompt is "› " (2 cols), so for
// "我爱北京" (each CJK = 2 cols), the caret at logical cursor N must be painted
// at 1-based screen column 3 + 2*N.
func TestPaintCJKCaretColumn(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	// rune -> cumulative display width: 我=2 爱=4 北=6 京=8
	for cursor := 0; cursor <= 4; cursor++ {
		t.Run(fmt.Sprintf("cursor=%d", cursor), func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)
			cur := cursor
			r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cur})
			r.EnableSoftwareCursor()
			out.Reset()
			r.mu.Lock()
			r.cursorBlinkVisible = true // force the on-phase so the block + CUP are emitted
			r.paintViewportLocked()
			paint := out.String()
			r.mu.Unlock()

			wantCol := 3 + 2*cursor // 1-based: prompt(2) + contentWidth
			wantRow := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1
			wantCUP := fmt.Sprintf("\x1b[%d;%dH", wantRow, wantCol)
			if !strings.Contains(paint, wantCUP) {
				t.Fatalf("cursor=%d: painted caret CUP not found at expected %q.\nLayout cursorCol=%d (want %d). paint:\n%q",
					cursor, wantCUP, r.vpLastComposer.cursorCol, wantCol-1, paint)
			}
			t.Logf("cursor=%d: OK caret at col %d (1-based)", cursor, wantCol)
		})
	}
}

// TestSoftwareCursorBlockPreservesWideRune verifies the fix for the CJK caret
// corruption bug. When the caret sits in front of a wide (CJK) rune, the
// software cursor must re-emit that rune in reverse video (covering BOTH cells)
// rather than painting a single 1-cell reverse space that overwrites only the
// wide rune's first cell and leaves a dangling second cell — which made the
// caret visually drift by one CJK column.
func TestSoftwareCursorBlockPreservesWideRune(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	// At cursor=2 the caret is between 爱 and 北; the cell at the caret is 北
	// (wide, 2 cells). The reverse block must contain 北, not a bare space.
	cursor := 2
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	// The wide rune 北 must appear inside the reverse-video block.
	wantBlock := "\x1b[7m北\x1b[0m"
	if !strings.Contains(paint, wantBlock) {
		t.Fatalf("caret before wide rune 北 must re-emit 北 in reverse (%q), "+
			"not a 1-cell space that corrupts the wide char. paint:\n%q", wantBlock, paint)
	}
	// And it must NOT be the old bare-space block over 北's first cell.
	if strings.Contains(paint, "\x1b[7m \x1b[0m") {
		// A bare reverse space is only acceptable at end-of-line (cursor=4);
		// here (cursor=2) it indicates the wide-rune bug.
		t.Fatalf("caret before wide rune must not paint a 1-cell reverse space. paint:\n%q", paint)
	}
}

// TestSoftwareCursorBlockAfterAmbiguousWidthRune covers the composer half of
// the same caret arithmetic the pickers use. "·" is East Asian Ambiguous: the
// terminal draws it in one cell, so the caret behind "a·b" belongs in the cell
// right after "b". A width model that charged the rune two cells pushed the
// caret one column past the text and made it repaint the character it skipped.
func TestSoftwareCursorBlockAfterAmbiguousWidthRune(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "ab"
	cursor := 3 // end of line
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	col, glyph := softwareCaretCellFromPaint(t, paint)
	// "› " + "a·b", all one cell each, and the CUP column is 1-based.
	wantCol := lipgloss.Width(composerPromptMarker) + lipgloss.Width(text) + 1
	if col != wantCol {
		t.Errorf("caret painted at column %d, want %d (paint: %q)", col, wantCol, paint)
	}
	if glyph != " " {
		t.Errorf("caret at end of line painted %q, want a blank cell (paint: %q)", glyph, paint)
	}
}

// softwareCaretCellFromPaint pulls the one cell the software caret painted out
// of a frame: the column it addressed and the glyph it put there.
func softwareCaretCellFromPaint(t *testing.T, paint string) (col int, glyph string) {
	t.Helper()
	re := regexp.MustCompile("\x1b\\[[0-9]+;([0-9]+)H((?:\x1b\\[[0-9;]*m)*)\x1b\\[7m(.)")
	m := re.FindStringSubmatch(paint)
	if m == nil {
		t.Fatalf("no software caret cell in paint %q", paint)
	}
	col, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("caret column %q: %v", m[1], err)
	}
	return col, m[3]
}

// blinkCaretOn drives one full off->on cycle of the software caret and returns
// the bytes the on-phase paint emitted. The caret is a one-cell object, so a
// blink must produce only that cell: the assertion below is what keeps the
// blink from erasing and rewriting the line the user is typing on.
func blinkCaretOn(t *testing.T, r *Renderer, out *bytes.Buffer) string {
	t.Helper()
	r.mu.Lock()
	r.cursorBlinkVisible = false
	r.paintViewportLocked()
	out.Reset()
	r.cursorBlinkVisible = true
	r.paintViewportLocked()
	paint := out.String()
	r.mu.Unlock()
	if strings.Contains(paint, "\x1b[2K") {
		t.Fatalf("caret blink must repaint only the caret cell, never erase a screen row; got %q", paint)
	}
	return paint
}

// TestSoftwareCursorBlockEmptyCellAtEndOfLine verifies that at the end of the
// text (no rune to the right of the caret) the caret is still a 1-cell reverse
// space.
func TestSoftwareCursorBlockEmptyCellAtEndOfLine(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	cursor := 4 // end of line
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	if !strings.Contains(paint, "\x1b[7m \x1b[0m") {
		t.Fatalf("caret at end of line must paint a 1-cell reverse space. paint:\n%q", paint)
	}
}

// TestCellAtDisplayCol exercises the cell-extraction helper directly: it must
// return the glyph occupying a display column together with the styling in
// effect there, so the software caret can repaint that one cell exactly.
func TestCellAtDisplayCol(t *testing.T) {
	// "› 我爱北京" with ANSI styling around the prompt + content.
	line := composerPromptStyle + composerPromptMarker + sharedBlockTextStyle + "我爱北京" + sharedBlockTextStyle + "\x1b[K\x1b[0m"
	// display cols (0-based): ›=0, space=1, 我=2-3, 爱=4-5, 北=6-7, 京=8-9
	cases := []struct {
		col       int
		wantGlyph string
		wantStyle string
	}{
		{0, "›", composerPromptStyle},
		{1, " ", composerPromptStyle},
		{2, "我", composerPromptStyle + sharedBlockTextStyle},
		{4, "爱", composerPromptStyle + sharedBlockTextStyle},
		{6, "北", composerPromptStyle + sharedBlockTextStyle},
		{8, "京", composerPromptStyle + sharedBlockTextStyle},
		// Past the text: the cell was painted by the line's erase-to-end-of-line,
		// so it carries the styling that was active at that EL — the composer
		// card's background — rather than the reset the line ends with.
		{10, " ", composerPromptStyle + sharedBlockTextStyle + sharedBlockTextStyle},
		// The second cell of a wide rune starts no rune of its own.
		{3, " ", composerPromptStyle + sharedBlockTextStyle},
		{-1, " ", ""},
	}
	for _, c := range cases {
		gotStyle, gotGlyph := cellAtDisplayCol([]string{line}, 0, c.col)
		if gotGlyph != c.wantGlyph || gotStyle != c.wantStyle {
			t.Errorf("col=%d: got (%q,%q) want (%q,%q)", c.col, gotStyle, gotGlyph, c.wantStyle, c.wantGlyph)
		}
	}
	// Out-of-range row.
	if _, glyph := cellAtDisplayCol([]string{line}, 5, 0); glyph != " " {
		t.Errorf("out-of-range row should return a blank cell, got %q", glyph)
	}
}

type pasteCursorVariant struct {
	name      string
	setup     func(w *os.File)
	setupWait time.Duration
}

// TestReproPasteCJKCursorOffsetVariants tries several paste/type variants and
// reports exactly where the raw reader inserts 大 when the user believes the
// caret is "after 爱" (logical cursor 2). A correct implementation always
// produces "我爱大北京".
func TestReproPasteCJKCursorOffsetVariants(t *testing.T) {
	drainInteractiveInputSeedQueue()
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	variants := []pasteCursorVariant{
		{
			name:      "bracketed_paste",
			setup:     bracketedPaste("我爱北京"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "bracketed_paste_trailing_newline",
			setup:     bracketedPaste("我爱北京\n"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "fast_typed_burst",
			setup:     fastType("我爱北京"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "slow_typed_ime",
			setup:     slowType("我爱北京", 25*time.Millisecond),
			setupWait: 120 * time.Millisecond,
		},
	}

	left := []byte{0x1b, '[', 'D'}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			drainInteractiveInputSeedQueue()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe: %v", err)
			}
			defer r.Close()

			session := newRTSession()
			state := &streamState{sessionID: "s1"}
			renderer := NewRenderer(io.Discard, io.Discard)

			var mu sync.Mutex
			events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
			go func() {
				for ev := range events {
					mu.Lock()
					handleActiveRunInput(ctx, session, renderer, nil, state, nil, ev, nil)
					mu.Unlock()
				}
			}()
			defer func() {
				cancel()
				_ = w.Close()
				for range events {
				}
			}()

			writeAll := func(b []byte) {
				if _, err := w.Write(b); err != nil {
					t.Fatalf("write: %v", err)
				}
			}

			v.setup(w)
			time.Sleep(v.setupWait)

			mu.Lock()
			draftAfter := state.composer.DraftText
			cursorAfter := state.composer.Cursor
			mu.Unlock()
			t.Logf("after setup: draft=%q cursor=%d", draftAfter, cursorAfter)

			// Move caret left until state.composer.Cursor == 2 (after 爱), but
			// also record the reader's cursor from each draft event to detect
			// divergence between paint cursor and insertion cursor.
			leftPresses := 0
			for {
				mu.Lock()
				c := state.composer.Cursor
				mu.Unlock()
				if c <= 2 {
					break
				}
				writeAll(left)
				leftPresses++
				time.Sleep(40 * time.Millisecond)
				if leftPresses > 10 {
					t.Fatalf("could not reach cursor 2 after %d left presses (cursor=%d)", leftPresses, c)
				}
			}
			t.Logf("reached cursor 2 after %d left presses", leftPresses)

			// Drain pending drafts so the insertion 大 is processed cleanly.
			time.Sleep(60 * time.Millisecond)

			writeAll([]byte("大"))
			// Single non-ASCII char is held as pasteBurst pendingFirstChar and
			// flushed after ~8ms idle, so wait long enough for the flush + the
			// draft round-trip through the handler.
			time.Sleep(150 * time.Millisecond)
			mu.Lock()
			stateDraft := state.composer.DraftText
			stateCursor := state.composer.Cursor
			mu.Unlock()
			t.Logf("after typing 大: stateDraft=%q stateCursor=%d", stateDraft, stateCursor)

			// 大 must be inserted at logical cursor 2 (right after 爱),
			// regardless of any trailing newline. A correct caret produces
			// "我爱大北京...".
			runes := []rune(stateDraft)
			wantPrefix := []rune("我爱大北京")
			if len(runes) < len(wantPrefix) || string(runes[:len(wantPrefix)]) != string(wantPrefix) {
				t.Errorf("INSERTION OFFSET: stateDraft=%q want prefix %q (leftPresses=%d)", stateDraft, string(wantPrefix), leftPresses)
			}
		})
	}
}

func bracketedPaste(content string) func(*os.File) {
	return func(w *os.File) {
		w.Write([]byte{0x1b, '[', '2', '0', '0', '~'})
		w.Write([]byte(content))
		w.Write([]byte{0x1b, '[', '2', '0', '1', '~'})
	}
}

func fastType(content string) func(*os.File) {
	return func(w *os.File) {
		w.Write([]byte(content))
	}
}

func slowType(content string, per time.Duration) func(*os.File) {
	return func(w *os.File) {
		for _, b := range []byte(content) {
			w.Write([]byte{b})
			time.Sleep(per)
		}
	}
}

// Every queue action must be visible while a run is working, otherwise the
// queue is only operable by users who already memorised the keys.
func TestQueuePreviewShowsEveryQueueShortcut(t *testing.T) {
	cases := []struct {
		name    string
		preview ComposerPendingInputPreview
		want    []string
	}{
		{
			name:    "pending steer",
			preview: ComposerPendingInputPreview{PendingSteers: []string{"adjust the plan"}, Editable: true},
			want:    []string{"press esc to interrupt", "⇧+← recall last queued", "tab queue follow-up"},
		},
		{
			name:    "rejected steer",
			preview: ComposerPendingInputPreview{RejectedSteers: []string{"retry"}, Editable: true},
			want:    []string{"⇧+← recall last queued", "tab queue follow-up"},
		},
		{
			name:    "queued follow-up",
			preview: ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true},
			want:    []string{"⇧+← recall last queued", "tab queue follow-up"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rendered := strings.Join(queuePreviewPlainLines(tc.preview, 100), "\n")
			for _, want := range tc.want {
				if !strings.Contains(rendered, want) {
					t.Fatalf("missing shortcut hint %q in:\n%s", want, rendered)
				}
			}
		})
	}
}

// A rejected steer is a follow-up that missed the steer window. The user never
// chose that state and cannot act on it differently, so it shares the follow-up
// section rather than getting a header that names an internal failure mode.
func TestQueuePreviewMergesRejectedSteersIntoFollowUps(t *testing.T) {
	lines := queuePreviewPlainLines(ComposerPendingInputPreview{
		RejectedSteers: []string{"missed the window"},
		QueuedMessages: []string{"ordinary follow-up"},
	}, 100)
	rendered := strings.Join(lines, "\n")

	headers := 0
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "•") {
			headers++
		}
	}
	if headers != 1 {
		t.Fatalf("expected a single follow-up header, got %d:\n%s", headers, rendered)
	}
	if strings.Contains(rendered, "end of turn") {
		t.Fatalf("the rejected-steer header must be gone:\n%s", rendered)
	}
	for _, want := range []string{"missed the window", "ordinary follow-up"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("merged section dropped %q:\n%s", want, rendered)
		}
	}
	// Listed in the order they will run: rejected steers are submitted first.
	if strings.Index(rendered, "missed the window") > strings.Index(rendered, "ordinary follow-up") {
		t.Fatalf("merged section must list messages in execution order:\n%s", rendered)
	}
}

// An empty queue shows no preview at all, so it must not show shortcuts either.
func TestQueuePreviewShowsNoShortcutsWhenEmpty(t *testing.T) {
	if got := formatComposerPendingInputPreview(ComposerPendingInputPreview{}, 100); len(got) != 0 {
		t.Fatalf("expected no preview rows for an empty queue, got %#v", got)
	}
}

// The hints wrap instead of being cut mid-key, which would leave a shortcut
// unreadable ("⇧+…") and hide the very key it documents. 40 columns is the
// floor: below that the wrap itself lands inside a key name, but the composer is
// unusable at that size anyway.
func TestQueuePreviewShortcutsWrapInsteadOfTruncating(t *testing.T) {
	preview := ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true}
	for _, width := range []int{120, 100, 80, 60, 40} {
		rows := composerPreviewShortcutLines(composerQueueShortcutHints(preview), "  ", width)
		if len(rows) == 0 {
			t.Fatalf("width %d: no shortcut rows rendered", width)
		}
		joined := strings.Join(rows, " ")
		for _, key := range []string{"⇧+←", "tab"} {
			if !strings.Contains(joined, key) {
				t.Fatalf("width %d: key %q was dropped:\n%s", width, key, strings.Join(rows, "\n"))
			}
		}
		for _, row := range rows {
			if strings.HasSuffix(row, "…") {
				t.Fatalf("width %d: row was truncated mid-hint: %q", width, row)
			}
			if got := displayLineWidth(row); got > width-1 {
				t.Fatalf("width %d: row overflows at %d columns: %q", width, got, row)
			}
		}
	}
}

// At a usable terminal width the whole block stays compact: the queue must not
// push the transcript off screen to document itself.
func TestQueuePreviewShortcutsStayCompactAtNormalWidths(t *testing.T) {
	preview := ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true}
	for _, width := range []int{100, 120} {
		if rows := composerPreviewShortcutLines(composerQueueShortcutHints(preview), "  ", width); len(rows) != 1 {
			t.Fatalf("width %d: expected a single shortcut row, got %#v", width, rows)
		}
	}
}

// Packing is what keeps the block short: hints share a row until one no longer
// fits, so a wide terminal spends a single row on the whole set.
func TestComposerPreviewShortcutLinesPacksHintsPerRow(t *testing.T) {
	hints := []string{"aaaa", "bbbb", "cccc"}
	if got := composerPreviewShortcutLines(hints, "  ", 100); len(got) != 1 {
		t.Fatalf("expected one packed row at width 100, got %#v", got)
	}
	// Room for "aaaa · bbbb" (12 columns — the middle dot is ambiguous-width and
	// counts as 2) plus the 2-column indent and the reserved trailing column,
	// but not for a third hint.
	got := composerPreviewShortcutLines(hints, "  ", 15)
	if len(got) != 2 || got[0] != "  aaaa bbbb" || got[1] != "  cccc" {
		t.Fatalf("expected the row to break between whole hints, got %#v", got)
	}
	if composerPreviewShortcutLines(nil, "  ", 100) != nil {
		t.Fatal("expected no rows for an empty hint list")
	}
}

const connectTestConfig = "approval_preset: %MODE%\n" +
	"agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-connect\n"

// seedConnectModelRow stores the one model /connect works on, under the row id
// the fixture's definition names: the second call replaces that row's model,
// which is what a write path does (plan 315).
func seedConnectModelRow(t *testing.T, home, model string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.OpenStateFromHome(context.Background(), home, "")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	store := &state.LLMModelStore{DB: db}
	row := state.LLMModel{
		ID: "llm-connect", Provider: "openai", Model: model,
		BaseURL: "http://localhost:0/v1", APIPath: "/chat/completions",
		APIKey: "${OPENAI_API_KEY}",
	}
	if _, getErr := store.Get(context.Background(), row.ID); getErr == nil {
		_, err = store.Update(context.Background(), row)
	} else {
		_, err = store.Create(context.Background(), row)
	}
	require.NoError(t, err)
}

// storeStoredSectionForTest writes one stored section the way a surface does:
// the runtime settings live in the database, and the file keeps only its
// startup sections (plans 187, 315).
func storeStoredSectionForTest(t *testing.T, home, section, doc string) {
	t.Helper()
	// The section validator is process-wide: a fixture leaves it bound to its
	// own home, and this write composes against that home's file. Clearing it
	// here keeps the write judged by the store's own rules.
	state.SetSectionValidator(nil)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.OpenStateFromHome(context.Background(), home, "")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	if err := (&state.ConfigStore{DB: db}).UpdateSection(context.Background(), section, func(json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(doc), nil
	}); err != nil {
		t.Fatalf("store the %s section: %v", section, err)
	}
}

func writeConnectConfig(t *testing.T, path, mode, model string) {
	t.Helper()
	body := strings.ReplaceAll(connectTestConfig, "%MODE%", mode)
	body = strings.ReplaceAll(body, "%MODEL%", model)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// /connect saves the whole config document. Resolve() caches the file as it was
// when the process started, so writing that copy back would revert everything
// changed since — the preset picked with /permissions, the model picked with
// /model — as a side effect of configuring one provider.
func TestConnectRuntimeContextReadsCurrentFileNotStartupCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfgPath := filepath.Join(home, "forebrain.yaml")
	writeConnectConfig(t, cfgPath, "workspace_write", "gpt-startup")
	storeStoredSectionForTest(t, home, "approval_preset", `"workspace_write"`)
	storeStoredSectionForTest(t, home, "agents", `{"definitions":{"main":{"primary":true,"default_model":"llm-connect"}}}`)
	seedConnectModelRow(t, home, "gpt-startup")

	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
	if _, err := process.Resolve(); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	// Something else in the session changes both stores, as /permissions and
	// /model do.
	writeConnectConfig(t, cfgPath, "full_access", "gpt-chosen-in-session")
	storeStoredSectionForTest(t, home, "approval_preset", `"full_access"`)
	seedConnectModelRow(t, home, "gpt-chosen-in-session")

	rt, err := connectRuntimeContext()
	if err != nil {
		t.Fatalf("connectRuntimeContext: %v", err)
	}
	if got := rt.Config.ApprovalPreset; got != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("approval_preset = %q, want the value on disk; saving this back would revert it", got)
	}
	p := connectCurrentLLM(&rt.Config, "main")
	if p == nil || p.Model != "gpt-chosen-in-session" {
		t.Fatalf("model = %+v, want the value the store holds now", p)
	}
	// The persisted form keeps the reference, so saving cannot bake a resolved
	// secret into the file.
	if p.APIKey != "${OPENAI_API_KEY}" {
		t.Fatalf("api_key = %q, want the unexpanded reference", p.APIKey)
	}
}

// The prompt offers the active primary agent's current values as defaults, not
// main's, so a session running another agent is not shown someone else's setup.
func TestConnectCurrentValuesFollowTheNamedAgent(t *testing.T) {
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main", BaseURL: "https://main.example/v1", APIPath: "/chat",
	}, appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-review", BaseURL: "https://review.example/v1", APIPath: "/responses",
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main":   {Primary: true, DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-2"},
	}}}

	if got := connectCurrentBaseURL(&cfg, "review"); got != "https://review.example/v1" {
		t.Fatalf("base url = %q, want review's", got)
	}
	if got := connectCurrentAPIPath(&cfg, "review"); got != "/responses" {
		t.Fatalf("api path = %q, want review's", got)
	}
	// An empty name still means main, which is what onboarding configures.
	if got := connectCurrentBaseURL(&cfg, ""); got != "https://main.example/v1" {
		t.Fatalf("base url = %q, want main's", got)
	}
}

// The turn boundary reports features.copy_on_select even when the adoption
// itself finds nothing new: a /config write moves the renderer flag without an
// adoption, so the boundary must re-emit the adopted value on every pass —
// including the pass whose SyncConfigFromDB short-circuits on the unchanged
// composed snapshot's fingerprint. The session here is composed from the
// database (OpenChatSessionForProject with the /connect fixture), because a
// session opened from a handed-in config never enters the fingerprint path at
// all: both passes below short-circuit and must both still report.
func TestSyncConfigAtBoundaryReportsCopyOnSelectEveryPass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfgPath := filepath.Join(home, "forebrain.yaml")
	writeConnectConfig(t, cfgPath, "workspace_write", "gpt-startup")
	storeStoredSectionForTest(t, home, "agents", `{"definitions":{"main":{"primary":true,"default_model":"llm-connect"}}}`)
	seedConnectModelRow(t, home, "gpt-startup")
	storeStoredSectionForTest(t, home, "features", `{"copy_on_select":false}`)

	process.ResetResolve()
	t.Cleanup(process.ResetResolve)

	ctx := context.Background()
	s, err := OpenChatSessionForProject(ctx, home)
	require.NoError(t, err)
	defer s.Close()

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	if err := s.syncConfigAtBoundary(ctx); err != nil {
		t.Fatalf("first boundary sync: %v", err)
	}
	if err := s.syncConfigAtBoundary(ctx); err != nil {
		t.Fatalf("second boundary sync: %v", err)
	}

	count := 0
	for _, msg := range rec.awaitStable(t) {
		if m, ok := msg.(CopyOnSelectMsg); ok {
			count++
			if m.Enabled {
				t.Fatal("the boundary must report the stored copy_on_select=false")
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected two CopyOnSelectMsg reports, got %d", count)
	}
}

func TestTrackerConcurrentAccess(t *testing.T) {
	tracker := NewTracker()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			tracker.ObserveTool("Read")
		}()
		go func() {
			defer wg.Done()
			_ = tracker.SnapshotSession()
		}()
	}
	wg.Wait()

	snap := tracker.SnapshotSession()
	if snap.Tools != 50 {
		t.Errorf("expected Tools=50, got %d", snap.Tools)
	}
}

func TestTrackerObserveToolStepDedupesByStepID(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveToolStep("", "call-1", "shell", "")
	tracker.ObserveToolStep("", "call-1", "shell", "")
	tracker.ObserveToolStep("", "call-2", "shell", "")
	tracker.ObserveToolStep("", "", "shell", "")
	tracker.ObserveToolStep("", "", "shell", "")

	snap := tracker.SnapshotSession()
	if snap.Tools != 4 {
		t.Fatalf("expected 4 logical tools, got %d", snap.Tools)
	}
}

func TestTrackerCountsToolStepsDedup(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveToolStep("", "edit-1", "edit_file", "")
	tracker.ObserveToolStep("", "shell-1", "shell", "")

	snap := tracker.SnapshotSession()
	if snap.Tools != 3 {
		t.Fatalf("expected 3 logical tools, got %d", snap.Tools)
	}
}

func TestTrackerObserveRunEndExactTokens(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveRunEnd(1500, 300)
	tracker.ObserveRunEnd(2000, 500)

	snap := tracker.SnapshotSession()
	if snap.InputTokens != 3500 {
		t.Errorf("expected InputTokens=3500, got %d", snap.InputTokens)
	}
	if snap.OutputTokens != 800 {
		t.Errorf("expected OutputTokens=800, got %d", snap.OutputTokens)
	}
}

func TestTrackerObserveUsageDeltaDedupesAgainstRunEnd(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveUsageDelta("run-1", 1000, 200)
	tracker.ObserveUsageDelta("run-1", 500, 50)
	tracker.ObserveRunEndForRun("run-1", 1500, 250)

	snap := tracker.SnapshotSession()
	if snap.InputTokens != 1500 {
		t.Fatalf("expected InputTokens=1500, got %d", snap.InputTokens)
	}
	if snap.OutputTokens != 250 {
		t.Fatalf("expected OutputTokens=250, got %d", snap.OutputTokens)
	}
}

func TestTrackerObserveAgentDedupes(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("", "", time.Time{})
	tracker.ObserveAgent("   ", "", time.Time{})
	if got := tracker.SnapshotSession().Agents; got != 0 {
		t.Fatalf("empty id should be no-op, got Agents=%d", got)
	}
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveAgent("task-2", "", time.Time{})
	if got := tracker.SnapshotSession().Agents; got != 2 {
		t.Fatalf("expected 2 unique agents, got %d", got)
	}
}

func TestTrackerResetClearsSessionScopedCounters(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveUsageDelta("run-1", 1500, 200)
	tracker.ObservePlanProgress(2, 5)

	tracker.Reset()

	snap := tracker.SnapshotSession()
	if snap != (Counters{}) {
		t.Fatalf("expected zeroed counters after reset, got %+v", snap)
	}
}

// TestTrackerPerRunCountersIsolateTurns verifies tools/agents/tokens are
// scoped to the active run, not accumulated session-wide, so the "Worked for"
// and "Working for" lines reflect only the current turn.
func TestTrackerPerRunCountersIsolateTurns(t *testing.T) {
	tracker := NewTracker()

	// Turn 1. Streaming deltas (emitted by OnUsage, or back-filled by
	// reportFinalIfNeeded for non-streaming providers) feed the per-run
	// counter; ObserveRunEndForRun no longer overwrites them.
	tracker.StartRun("run-1")
	tracker.ObserveToolStep("", "t1", "read_file", "")
	tracker.ObserveToolStep("", "t2", "read_file", "")
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveUsageDelta("run-1", 1000, 100)
	tracker.ObserveRunEndForRun("run-1", 1000, 100)

	r1 := tracker.SnapshotRun("run-1")
	if r1.Tools != 2 || r1.Agents != 1 || r1.InputTokens != 1000 || r1.OutputTokens != 100 {
		t.Fatalf("run-1 snapshot = %+v, want tools=2 agents=1 in=1000 out=100", r1)
	}

	// Turn 2 — different run.
	tracker.StartRun("run-2")
	tracker.ObserveToolStep("", "t3", "read_file", "")
	tracker.ObserveUsageDelta("run-2", 500, 50)
	tracker.ObserveRunEndForRun("run-2", 500, 50)

	r2 := tracker.SnapshotRun("run-2")
	if r2.Tools != 1 || r2.Agents != 0 || r2.InputTokens != 500 || r2.OutputTokens != 50 {
		t.Fatalf("run-2 snapshot = %+v, want tools=1 agents=0 in=500 out=50", r2)
	}

	// Session totals still aggregate across both turns.
	sess := tracker.SnapshotSession()
	if sess.Tools != 3 || sess.Agents != 1 || sess.InputTokens != 1500 || sess.OutputTokens != 150 {
		t.Fatalf("session snapshot = %+v, want tools=3 agents=1 in=1500 out=150", sess)
	}
}

// TestTrackerRunEndKeepsSessionCumulativeOnOvershoot verifies that when
// streaming usage deltas overshoot the run's authoritative final, the per-run
// counter KEEPS the streamed total (the "Worked for" line reuses the "Working"
// total verbatim) while the session total (composer footer) is NOT pulled down
// to the single-run final: the negative delta is clamped so the cross-turn
// cumulative stays monotonic. Pulling the footer or the per-run counter down to
// match each run's final collapsed it onto the latest turn - the bug where
// "after a turn finishes, Worked for becomes equal to the (lower) final".
func TestTrackerRunEndKeepsSessionCumulativeOnOvershoot(t *testing.T) {
	tracker := NewTracker()

	tracker.StartRun("run-1")
	// Streaming deltas accumulate the inflated live total (29k in / 510 out).
	tracker.ObserveUsageDelta("run-1", 29000, 510)
	// Authoritative final from the run Summary is lower (12k in / 224 out).
	tracker.ObserveRunEndForRun("run-1", 12000, 224)

	run := tracker.SnapshotRun("run-1")
	if run.InputTokens != 29000 || run.OutputTokens != 510 {
		t.Fatalf("run snapshot = %+v, want in=29000 out=510 (streamed total preserved, not overwritten by lower final)", run)
	}
	// The footer keeps the streamed accumulation; it must not collapse to the
	// single-run final.
	sess := tracker.SnapshotSession()
	if sess.InputTokens != 29000 || sess.OutputTokens != 510 {
		t.Fatalf("session = %+v, want in=29000 out=510 (cumulative, not pulled down to final)", sess)
	}
}

// TestTrackerSessionAccumulatesAcrossTurns verifies the composer footer
// (session total) is the sum of each turn's authoritative final across turns
// when streaming deltas match the final - the norm once external LLM calls no
// longer leak into the live stream. The footer must grow turn over turn, not
// reset to the latest run's final.
func TestTrackerSessionAccumulatesAcrossTurns(t *testing.T) {
	tracker := NewTracker()

	tracker.StartRun("run-1")
	tracker.ObserveUsageDelta("run-1", 12000, 224)
	tracker.ObserveRunEndForRun("run-1", 12000, 224)
	if sess := tracker.SnapshotSession(); sess.InputTokens != 12000 || sess.OutputTokens != 224 {
		t.Fatalf("after turn 1 session = %+v, want in=12000 out=224", sess)
	}

	tracker.StartRun("run-2")
	tracker.ObserveUsageDelta("run-2", 8000, 176)
	tracker.ObserveRunEndForRun("run-2", 8000, 176)
	if sess := tracker.SnapshotSession(); sess.InputTokens != 20000 || sess.OutputTokens != 400 {
		t.Fatalf("after turn 2 session = %+v, want in=20000 out=400 (cumulative)", sess)
	}
	if r2 := tracker.SnapshotRun("run-2"); r2.InputTokens != 8000 || r2.OutputTokens != 176 {
		t.Fatalf("run-2 = %+v, want in=8000 out=176", r2)
	}
}

// TestTrackerLiveSessionEqualsActiveRunSingleTurn verifies that mid-turn (before
// the run ends) the session totals equal the active-run totals: every streaming
// usage delta folds into both counters by the same amount. The composer footer
// (session) and the "Working" line (active run) read these two snapshots, so any
// inequality here would surface as a mismatch on the very first turn.
func TestTrackerLiveSessionEqualsActiveRunSingleTurn(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveUsageDelta("run-1", 50000, 1000)
	tracker.ObserveUsageDelta("run-1", 47000, 1400)
	tracker.ObserveUsageDelta("run-1", 34000, 0)

	run := tracker.SnapshotActiveRun()
	sess := tracker.SnapshotSession()
	if run.InputTokens != sess.InputTokens || run.OutputTokens != sess.OutputTokens {
		t.Fatalf("live active-run %+v must equal session %+v", run, sess)
	}
	if sess.InputTokens != 131000 || sess.OutputTokens != 2400 {
		t.Fatalf("session = %+v, want in=131000 out=2400", sess)
	}
}

// TestTrackerEndRunFreesScratchMapsKeepsCounts verifies EndRun drops the per-run
// dedup scratch maps (bounding memory) while preserving the run's counts for the
// "Worked for" snapshot read after the run ends.
func TestTrackerEndRunFreesScratchMapsKeepsCounts(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveToolStep("", "t1", "read_file", "")
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveUsageDelta("run-1", 1000, 100)
	tracker.ObserveRunEndForRun("run-1", 1000, 100)

	tracker.EndRun("run-1")

	tracker.mu.RLock()
	_, hasAgents := tracker.runAgentIDs["run-1"]
	tracker.mu.RUnlock()
	if hasAgents {
		t.Fatalf("EndRun should free scratch maps, got runAgentIDs=%v", hasAgents)
	}

	// Counts survive for the post-run "Worked for" snapshot.
	r := tracker.SnapshotRun("run-1")
	if r.Tools != 1 || r.Agents != 1 || r.InputTokens != 1000 {
		t.Fatalf("post-EndRun snapshot = %+v, want tools=1 agents=1 in=1000", r)
	}
}

// TestTrackerSubagentUsageCombinesIntoRunAndSession verifies subagent token
// usage is added on top of the parent run's own tokens in the per-run
// (Working/Worked line) and session (footer) snapshots, and — crucially —
// survives ObserveRunEndForRun, which reconciles the parent's runUsage entry
// down to its authoritative Summary.Usage that does NOT account for subagent
// LLM calls.
func TestTrackerSubagentUsageCombinesIntoRunAndSession(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")

	// Parent streams its own usage; a subagent reports usage attributed to the
	// same parent run.
	tracker.ObserveUsageDelta("run-1", 1000, 200)
	tracker.ObserveSubagentUsage("run-1", "", 600, 150)

	live := tracker.SnapshotActiveRun()
	if live.InputTokens != 1600 || live.OutputTokens != 350 {
		t.Fatalf("live active-run = %+v, want in=1600 out=350 (parent+subagent)", live)
	}
	sess := tracker.SnapshotSession()
	if sess.InputTokens != 1600 || sess.OutputTokens != 350 {
		t.Fatalf("session = %+v, want in=1600 out=350 (parent+subagent)", sess)
	}

	// Parent run ends: authoritative final reconciles the PARENT's tokens only.
	// Subagent tokens must remain on top, not be wiped by reconciliation.
	tracker.ObserveRunEndForRun("run-1", 1000, 200)

	run := tracker.SnapshotRun("run-1")
	if run.InputTokens != 1600 || run.OutputTokens != 350 {
		t.Fatalf("post-RunEnd run = %+v, want in=1600 out=350 (subagent survives reconcile)", run)
	}
	sess = tracker.SnapshotSession()
	if sess.InputTokens != 1600 || sess.OutputTokens != 350 {
		t.Fatalf("post-RunEnd session = %+v, want in=1600 out=350", sess)
	}
}

// TestTrackerSubagentUsageResetCleared verifies Reset zeroes the subagent
// accumulators along with the primary counters.
func TestTrackerSubagentUsageResetCleared(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveSubagentUsage("run-1", "", 500, 100)
	tracker.Reset()
	if snap := tracker.SnapshotSession(); snap != (Counters{}) {
		t.Fatalf("expected zeroed counters after reset, got %+v", snap)
	}
}

// A steer delivered to the model at a tool boundary must be rendered as a user
// transcript message ("you") so it does not silently vanish from the pending
// preview.
func TestRenderDeliveredSteerMessagesSkipsBlank(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{}, {Text: "   "}})
	if got := deliveredSteerTranscript(t, renderer); len(got) != 0 {
		t.Fatalf("expected no frame for blank delivered steers, got %#v", got)
	}
}

// An image-only steer has no text at all: it must still land in the transcript
// as its composer placeholder, otherwise the user sees the message leave the
// queue with nothing taking its place and assumes it was dropped.
func TestRenderDeliveredSteerMessagesRendersImageOnlySubmission(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{
		Parts:       []llm.ContentPart{{Type: llm.ContentTypeImageURL}},
		DisplayText: "[Image #1]",
		Attachments: []InputAttachment{{Path: "/tmp/shot.png"}},
	}})
	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 || !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image placeholder in transcript, got %#v", got)
	}
}

// Text and attachments together: the transcript shows the composer's display
// form (placeholders intact), not the model-facing text that has the image
// placeholder stripped and the large paste expanded.
func TestRenderDeliveredSteerMessagesRendersDisplayTextNotModelText(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{
		Text:        "look at this " + strings.Repeat("x", 40),
		DisplayText: "[Image #1] look at this [Pasted Content 40 chars]",
		Attachments: []InputAttachment{{Path: "/tmp/shot.png"}},
	}})
	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 {
		t.Fatalf("expected one transcript card, got %#v", got)
	}
	if !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image placeholder in transcript, got %q", got[0])
	}
	if !strings.Contains(got[0], "[Pasted Content 40 chars]") {
		t.Fatalf("expected paste placeholder in transcript, got %q", got[0])
	}
	if strings.Contains(got[0], strings.Repeat("x", 40)) {
		t.Fatalf("expected expanded paste to stay out of the transcript, got %q", got[0])
	}
}

// A peer message delivered into a running turn carries no composer submission —
// nobody typed it — so draining the delivered list must skip it rather than
// assert a Payload that is not there, and the reader must still see the letter:
// the same `↘ Received a message from <sender>` card a resume draws, never a
// "you" row. Plan 201 hit the assert on a real machine and the TUI died.
func TestDeliveredPeerInputDrawsItsCardWithoutPanicking(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	// Built by the protocol, not hand-typed: the receiver parses an envelope
	// and re-renders it, so a hand-written one that does not round-trip reads
	// as plain text and the card has no sender to name.
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go"})
	// The queue keeps a peer letter's text as written (plan 397), so what
	// process.peerInput delivers arrives whole.
	queue.Steer(run.Input{
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
	})
	queue.Steer(run.Input{
		Parts:  []llm.ContentPart{llm.Text("<system-reminder>\nPeer message delivery update:\n- to builder: delivered.\n</system-reminder>")},
		Origin: state.MessageOriginPeerStatus,
	})
	// The run hands both to the model at a tool boundary.
	if drained := queue.Runtime().DrainSteers(); len(drained) != 2 {
		t.Fatalf("expected the two steers delivered, got %#v", drained)
	}

	// One drain hands back both halves: neither entry is a composer
	// submission, and the drain must not panic on either.
	deliveries, peer := st.takeDeliveredSteersForDisplay()
	if len(peer) != 2 {
		t.Fatalf("expected both peer deliveries back, got %#v", peer)
	}
	if len(deliveries) != 0 {
		t.Fatalf("peer deliveries are not composer submissions, got %#v", deliveries)
	}
	// The text the queue kept is the letter as written: newlines and all.
	if peer[0].Text != strings.TrimSpace(envelope) {
		t.Fatalf("the peer letter's text = %q, want the envelope as written", peer[0].Text)
	}
	if !strings.Contains(peer[1].Text, "\n") {
		t.Fatalf("the delivery note lost its newlines: %q", peer[1].Text)
	}
	if peer[0].Origin != state.MessageOriginPeer || peer[1].Origin != state.MessageOriginPeerStatus {
		t.Fatalf("peer deliveries lost their origin: %#v", peer)
	}

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredInputCards(renderer, peer)
	if got := deliveredSteerTranscript(t, renderer); len(got) != 0 {
		t.Fatalf("a peer delivery must not render as a user message, got %#v", got)
	}
	var titles []string
	for _, block := range renderer.vm.blocks {
		titles = append(titles, block.frame.Title)
	}
	if !slices.Contains(titles, "Received a message from builder") {
		t.Fatalf("peer message must render as its sender's letter card, got %#v", titles)
	}
	if !slices.Contains(titles, "Delivery") {
		t.Fatalf("delivery note must render as its Delivery card, got %#v", titles)
	}
}

// A delivery note is not a letter from anyone: it is this process saying what
// became of the messages the conversation sent. Both reach the same dispatch, so
// the row the turn leaves behind carries the prompt's own origin — a note
// stored as a letter replays as one, and a resume then drew the
// system-reminder wrapper at the reader (plan 420, owner's report).
func TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin(t *testing.T) {
	ctx := context.Background()
	s := newCharacterizationSession(t, scriptedLLM{text: "noted"})
	const sessionID = "peer-origin"
	require.NoError(t, s.Env.Deps.SessionStore.Ensure(ctx, sessionID, sessionID))

	lastOrigin := func(t *testing.T) string {
		t.Helper()
		var partsJSON string
		if err := s.sessStore().DB().QueryRow(
			dbx.Rebind(dbx.DialectOf(s.sessStore().DB()),
				`SELECT parts FROM fb_messages WHERE session_id=? AND role='user' ORDER BY id DESC LIMIT 1`),
			sessionID).Scan(&partsJSON); err != nil {
			t.Fatalf("last user row: %v", err)
		}
		return state.MessageOrigin(partsJSON)
	}

	note := "<system-reminder>\nPeer message delivery update:\n- to builder: held by the receiving session; it has not seen your message yet.\n</system-reminder>"
	require.NoError(t, s.DispatchPeerTurn(ctx, sessionID, note, state.MessageOriginPeerStatus))
	if got := lastOrigin(t); got != state.MessageOriginPeerStatus {
		t.Fatalf("a delivery note was stored with origin %q, want %q: a resume would draw it as a letter", got, state.MessageOriginPeerStatus)
	}

	letter := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go"})
	require.NoError(t, s.DispatchPeerTurn(ctx, sessionID, letter, state.MessageOriginPeer))
	if got := lastOrigin(t); got != state.MessageOriginPeer {
		t.Fatalf("a peer letter was stored with origin %q, want %q", got, state.MessageOriginPeer)
	}
}

// The queue's delivered list is what carries the display form, so taking it
// must hand the delivered submissions back rather than dropping them on the
// floor.
func TestReconcilePendingSteersCountReturnsDeliveredPrefix(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A"})
	session.enqueueSteer("s1", ComposerSubmission{Text: "B", Parts: []llm.ContentPart{llm.Text("B")}, DisplayText: "B"})
	// The run hands the queued steers to the model at a tool boundary; the one
	// typed after that boundary is still queued behind them.
	if drained := session.SurfaceInputQueue("s1").Runtime().DrainSteers(); len(drained) != 2 {
		t.Fatalf("expected the queued steers delivered, got %#v", drained)
	}
	session.enqueueSteer("s1", ComposerSubmission{Text: "C", Parts: []llm.ContentPart{llm.Text("C")}, DisplayText: "C"})

	delivered := state.takeDeliveredSteers()

	if len(delivered) != 2 || delivered[0].DisplayText != "A" || delivered[1].DisplayText != "B" {
		t.Fatalf("expected delivered prefix [A B], got %#v", delivered)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 || preview.Steers[0] != "C" {
		t.Fatalf("expected undelivered suffix [C], got %#v", preview.Steers)
	}
	// Popping is destructive so the other observer path cannot render a
	// second copy of the same steers.
	if again := state.takeDeliveredSteers(); len(again) != 0 {
		t.Fatalf("expected no re-delivery on a second drain, got %#v", again)
	}
}

func TestDiffGutterWidthFor(t *testing.T) {
	hunks := []event.Hunk{{Lines: []event.DiffLine{
		{Kind: event.LineContext, OldNo: 9, NewNo: 9},
		{Kind: event.LineAdd, NewNo: 1234},
	}}}
	if got := diffGutterWidthFor(hunks); got != 4 {
		t.Fatalf("gutter width for max=1234 = %d, want 4", got)
	}
	if got := diffGutterWidthFor(nil); got != 3 {
		t.Fatalf("min gutter width = %d, want 3", got)
	}
}

func TestRenderDiffLine_AddBandPadding(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")
	p := diffPaletteFor(DiffThemeDark)
	lexer, style := resolveDiffHighlight("x.go", p)
	rows := renderDiffLine(
		event.DiffLine{Kind: event.LineAdd, NewNo: 5, Text: "ok := true"},
		p, 3, 40, lexer, style,
	)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	row := rows[0]
	// One band encoding, never both: on a 24-bit terminal the row opens with
	// the 24-bit band alone.
	wantPrefix := "\x1b[48;2;18;77;31m"
	if !strings.HasPrefix(row, wantPrefix) {
		t.Fatalf("row should open with the add band SGR: %q", row)
	}
	if strings.Contains(row, "\x1b[48;5;") {
		t.Fatalf("24-bit terminal row also carried a 256-colour band: %q", row)
	}
	if !strings.HasSuffix(row, "\x1b[0m") {
		t.Fatalf("row should end with a reset: %q", row)
	}
	// Visible width is padded to bandW (40).
	if w := visualWidth(row); w != 40 {
		t.Fatalf("padded visible width = %d, want 40", w)
	}
}

func TestRenderDiffLine_NoColorPlain(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	p := diffPaletteFor(DiffThemeDark)
	lexer, style := resolveDiffHighlight("x.go", p)
	rows := renderDiffLine(
		event.DiffLine{Kind: event.LineDel, OldNo: 7, Text: "drop()"},
		p, 3, 40, lexer, style,
	)
	if len(rows) != 1 || strings.Contains(rows[0], "\x1b[") {
		t.Fatalf("NO_COLOR row must be plain: %q", rows[0])
	}
	if rows[0] != "  7 - drop()" {
		t.Fatalf("unexpected plain row: %q", rows[0])
	}
}

func visualWidth(s string) int {
	return len([]rune(stripANSI(s)))
}

func minimalDoc() event.DiffDoc {
	return event.Parse(`diff --git a/foo.go b/foo.go
index abc..def 100644
--- a/foo.go
+++ b/foo.go
@@ -1,3 +1,4 @@
 package main
-// old
+// new
+// added
 func main() {}`)
}

func TestRenderDiff_FileHeaderPresent(t *testing.T) {
	doc := minimalDoc()
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight, DiffThemeUnknown} {
		out := RenderDiff(doc, theme)
		if !strings.Contains(out, "foo.go") {
			t.Errorf("theme %v: file name not in output:\n%s", theme, out)
		}
		if !strings.Contains(out, "+2") && !strings.Contains(out, "−1") {
			t.Errorf("theme %v: stats not in output:\n%s", theme, out)
		}
	}
}

func TestRenderDiff_AddDelPresent(t *testing.T) {
	doc := minimalDoc()
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight, DiffThemeUnknown} {
		out := RenderDiff(doc, theme)
		if !strings.Contains(out, "// new") || !strings.Contains(out, "// old") {
			t.Errorf("theme %v: add/del text not in output:\n%s", theme, out)
		}
		if !strings.Contains(out, "+") || !strings.Contains(out, "-") {
			t.Errorf("theme %v: markers not in output:\n%s", theme, out)
		}
	}
}

// /diff is what the user asked to see: a long file is shown line by line,
// never summarised in place of its lines.
func TestRenderDiff_ShowsEveryLineOfALongFile(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("diff --git a/big.go b/big.go\nindex a..b 100644\n--- a/big.go\n+++ b/big.go\n@@ -1,1 +1,60 @@\n")
	for i := 0; i < 55; i++ {
		fmt.Fprintf(&sb, "+added line %d\n", i)
	}
	out := stripAllANSI(RenderDiff(event.Parse(sb.String()), DiffThemeDark))
	for _, want := range []string{"added line 0", "added line 54"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "collapsed") {
		t.Fatalf("a long file was collapsed:\n%s", out)
	}
}

// yamlDiffFixture mirrors the shape that showed the problem: a config file
// whose changed hunk is mostly comments, the token type every chroma style
// mutes hardest.
const yamlDiffFixture = `diff --git a/forebrain.yaml b/forebrain.yaml
index 1111111..2222222 100644
--- a/forebrain.yaml
+++ b/forebrain.yaml
@@ -1209,7 +1209,7 @@ memories:
 # Run the background pipeline that extracts and consolidates memories
 # from completed turns.
 generate_memories: true
-# Register the namespaced memory tools (memories/list, memories/read).
+# Register the dedicated memory tools (memories_list, memories_read).
 dedicated_tools: true
`

var diffTrueColorFG = regexp.MustCompile(`\x1b\[38;2;(\d+);(\d+);(\d+)m`)

func diffForegroundLuminances(t *testing.T, rendered string) []float64 {
	t.Helper()
	matches := diffTrueColorFG.FindAllStringSubmatch(rendered, -1)
	if len(matches) == 0 {
		t.Fatalf("no syntax colours emitted:\n%q", rendered)
	}
	lums := make([]float64, 0, len(matches))
	for _, m := range matches {
		var rgb [3]uint8
		for i := 0; i < 3; i++ {
			v, err := strconv.Atoi(m[i+1])
			if err != nil || v < 0 || v > 255 {
				t.Fatalf("bad colour component %q in %q", m[i+1], m[0])
			}
			rgb[i] = uint8(v)
		}
		lums = append(lums, relativeLuminance(rgb[0], rgb[1], rgb[2]))
	}
	return lums
}

// TestRenderDiffSyntaxColorsMatchProseBrightness pins the rule that the diff
// body reads at the brightness of the assistant text around it: chroma's muted
// comment/punctuation greys are lifted to the palette's target, and no part of
// the block uses ANSI dim.
func TestRenderDiffSyntaxColorsMatchProseBrightness(t *testing.T) {
	const tolerance = 0.02
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")

	dark := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark)
	if strings.Contains(dark, "\x1b[2m") {
		t.Fatalf("diff used ANSI dim:\n%q", dark)
	}
	for _, lum := range diffForegroundLuminances(t, dark) {
		if lum < syntaxLuminanceDark-tolerance {
			t.Fatalf("dark diff colour at luminance %.3f is dimmer than the %.2f target", lum, syntaxLuminanceDark)
		}
	}

	light := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeLight)
	for _, lum := range diffForegroundLuminances(t, light) {
		if lum > syntaxLuminanceLight+tolerance {
			t.Fatalf("light diff colour at luminance %.3f is lighter than the %.2f target", lum, syntaxLuminanceLight)
		}
	}
}

// TestNormalizeFGKeepsHueAndLeavesAccentsAlone checks the two halves of the
// normalisation: a muted colour is lifted to the target while keeping the hue
// the style chose, and a colour already at or past the target is returned
// byte-for-byte.
func TestNormalizeFGKeepsHueAndLeavesAccentsAlone(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := diffPaletteFor(DiffThemeDark)

	// github-dark's comment grey, the colour that made the report's diff dim.
	r, g, b := p.fg.normalize(0x8b, 0x94, 0x9e)
	if got := relativeLuminance(r, g, b); got < syntaxLuminanceDark-0.02 {
		t.Fatalf("comment grey stayed at luminance %.3f, want >= %.2f", got, syntaxLuminanceDark)
	}
	if !(r < g && g < b) {
		t.Fatalf("normalisation lost the colour's hue order: #%02x%02x%02x", r, g, b)
	}

	// A colour already brighter than the target must be untouched.
	const wr, wg, wb = 0xe6, 0xed, 0xf3
	if r, g, b := p.fg.normalize(wr, wg, wb); r != wr || g != wg || b != wb {
		t.Fatalf("bright colour was altered: #%02x%02x%02x", r, g, b)
	}

	// The same rule inverts on a light background: bright colours are deepened.
	light := diffPaletteFor(DiffThemeLight)
	if r, g, b := light.fg.normalize(0xff, 0xd0, 0xd0); relativeLuminance(r, g, b) > syntaxLuminanceLight+0.02 {
		t.Fatalf("light theme kept a washed-out colour: #%02x%02x%02x", r, g, b)
	}
}

var ansi256FG = regexp.MustCompile(`\x1b\[38;5;(\d+)m`)

// syntaxRGBs returns the distinct 24-bit foreground colours a rendered string
// emits, in emission order.
func syntaxRGBs(t *testing.T, rendered string) [][3]uint8 {
	t.Helper()
	var out [][3]uint8
	for _, m := range diffTrueColorFG.FindAllStringSubmatch(rendered, -1) {
		var rgb [3]uint8
		for i := 0; i < 3; i++ {
			v, err := strconv.Atoi(m[i+1])
			if err != nil || v < 0 || v > 255 {
				t.Fatalf("bad colour component %q in %q", m[i+1], m[0])
			}
			rgb[i] = uint8(v)
		}
		dup := false
		for _, seen := range out {
			if seen == rgb {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, rgb)
		}
	}
	return out
}

// closestSyntaxColours returns the two colours of a palette that look most
// alike, as a plain RGB distance (0 = identical, 441 = opposite corners).
func closestSyntaxColours(colours [][3]uint8) (int, [3]uint8, [3]uint8) {
	best := -1
	var a, b [3]uint8
	for i := range colours {
		for j := i + 1; j < len(colours); j++ {
			d := 0
			for k := 0; k < 3; k++ {
				delta := int(colours[i][k]) - int(colours[j][k])
				d += delta * delta
			}
			if best < 0 || d < best {
				best, a, b = d, colours[i], colours[j]
			}
		}
	}
	return int(math.Sqrt(float64(best))), a, b
}

// TestPlainCodeHighlightKeepsTokenClassesApart is the regression guard for the
// read_file card whose code read as one pale tone: the diff's brightness lift was
// applied to code painted straight onto the terminal background, which pulled
// every token to a single luminance — the comment and the whitespace around it
// came out one RGB step apart — and left plain text brighter than every
// highlighted token. Code on a plain background keeps its theme's own
// emphasis; it is only held above the legibility floor.
func TestPlainCodeHighlightKeepsTokenClassesApart(t *testing.T) {
	const minDistance = 60
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")

	const goBody = "1|// parked reports whether the call is awaiting approval\n" +
		"2|func parked(f Frame) bool {\n" +
		"3|\treturn f.Status == \"awaiting approval\" && f.Lines > 0\n" +
		"4|}"

	// The surfaces the user reads: a read_file card and a fenced block in a
	// message. Both are painted on the terminal's own background.
	surfaces := map[string]string{
		"read_file":  formatHighlightedToolOutput(goBody, "render.go", DiffThemeDark, termWidthOrDefault()),
		"code block": renderMarkdownCodeBlock("go", "// comment\nfunc main() {\n\treturn \"awaiting approval\"\n}", 60, DiffThemeDark),
	}
	for name, rendered := range surfaces {
		colours := syntaxRGBs(t, rendered)
		if len(colours) < 4 {
			t.Fatalf("%s emitted %d distinct syntax colours, want the theme's classes:\n%q", name, len(colours), rendered)
		}
		dist, a, b := closestSyntaxColours(colours)
		if dist < minDistance {
			t.Fatalf("%s: #%02x%02x%02x and #%02x%02x%02x are only %d apart, want >= %d",
				name, a[0], a[1], a[2], b[0], b[1], b[2], dist, minDistance)
		}
		for _, c := range colours {
			if lum := relativeLuminance(c[0], c[1], c[2]); lum < plainLuminanceDark-0.02 {
				t.Fatalf("%s emitted #%02x%02x%02x at luminance %.3f, below the %.2f legibility floor",
					name, c[0], c[1], c[2], lum, plainLuminanceDark)
			}
		}
	}

	// Every code surface carries the same mainstream theme.
	if got := resolveCodeStyle(DiffThemeDark); got == nil || got.Name != codeStyleDark {
		t.Fatalf("dark plain code style = %v, want %q", got, codeStyleDark)
	}
	if got := resolveCodeStyle(DiffThemeLight); got == nil || got.Name != codeStyleLight {
		t.Fatalf("light plain code style = %v, want %q", got, codeStyleLight)
	}

	// Code over a diff's add/del band keeps the band policy: the band raises the
	// background under the text, so every token is still held at the target.
	dark := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark)
	for _, lum := range diffForegroundLuminances(t, dark) {
		if lum < syntaxLuminanceDark-0.02 {
			t.Fatalf("dark diff colour at luminance %.3f is dimmer than the %.2f target", lum, syntaxLuminanceDark)
		}
	}
}

// TestSyntaxColorsNeverEmitTrueColorToA256Terminal is the regression guard for
// the bug this pattern caused: a terminal without 24-bit support (Apple
// Terminal, say) does not ignore "\x1b[38;2;r;g;bm" — it reads the parameters
// one at a time and the "2" lands as SGR 2, faint. Emitting the 24-bit form as
// a "fallback" therefore rendered every syntax-coloured span at half
// brightness, on exactly the terminals that could least afford it.
func TestSyntaxColorsNeverEmitTrueColorToA256Terminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "")
	t.Setenv("TERM", "xterm-256color")

	surfaces := map[string]string{
		"diff":       RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark),
		"code block": renderMarkdownCodeBlock("go", "// comment\nfunc main() {}", 60, DiffThemeDark),
		"read_file":  formatHighlightedToolOutput("1|// comment\n2|func main() {}", "main.go", DiffThemeDark, termWidthOrDefault()),
	}
	for name, rendered := range surfaces {
		if strings.Contains(rendered, "\x1b[38;2;") || strings.Contains(rendered, "\x1b[48;2;") {
			t.Fatalf("%s sent 24-bit colour to a 256-colour terminal, which renders it faint:\n%q", name, rendered)
		}
		if strings.Contains(rendered, "\x1b[2m") {
			t.Fatalf("%s used ANSI dim:\n%q", name, rendered)
		}
	}

	// The brightness floor has to survive quantisation: the palette's steps are
	// coarse, and plain nearest-colour matching rounds back down a step.
	matches := ansi256FG.FindAllStringSubmatch(surfaces["diff"], -1)
	if len(matches) == 0 {
		t.Fatalf("no 256-colour syntax codes emitted:\n%q", surfaces["diff"])
	}
	checked := 0
	for _, m := range matches {
		idx, err := strconv.Atoi(m[1])
		if err != nil || idx < 16 || idx > 255 {
			t.Fatalf("bad palette index %q", m[1])
		}
		entry := xterm256Palette()[idx-16]
		if entry.lum < syntaxLuminanceDark-0.02 {
			// The gutter and +/- markers are chrome with their own colours;
			// only syntax colours carry the floor.
			if idx == 78 || idx == 217 || idx == 252 {
				continue
			}
			t.Fatalf("256-colour index %d sits at luminance %.3f, below the %.2f floor", idx, entry.lum, syntaxLuminanceDark)
		}
		checked++
	}
	if checked == 0 {
		t.Fatalf("no syntax colours were checked:\n%q", surfaces["diff"])
	}
}

// TestTerminalTrueColorReadsTheEnvironment covers the detection itself: only an
// explicit 24-bit claim counts, because guessing wrong in that direction is the
// failure that dims the whole diff.
func TestTerminalTrueColorReadsTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		colorterm, term string
		want            bool
	}{
		{"truecolor", "xterm-256color", true},
		{"24bit", "xterm-256color", true},
		{"", "xterm-direct", true},
		{"", "xterm-256color", false},
		{"", "", false},
		{"256", "screen-256color", false},
	} {
		t.Setenv("COLORTERM", tc.colorterm)
		t.Setenv("TERM", tc.term)
		if got := terminalTrueColor(); got != tc.want {
			t.Fatalf("COLORTERM=%q TERM=%q: terminalTrueColor() = %v, want %v", tc.colorterm, tc.term, got, tc.want)
		}
	}
}

func TestRenderDiff_BinaryFile(t *testing.T) {
	doc := event.Parse(`diff --git a/img.png b/img.png
index abc..def 100644
Binary files a/img.png and b/img.png differ`)
	out := RenderDiff(doc, DiffThemeDark)
	if !strings.Contains(out, "img.png") {
		t.Fatalf("binary: file name missing:\n%s", out)
	}
	if !strings.Contains(out, "[binary]") {
		t.Fatalf("binary: status tag missing:\n%s", out)
	}
}

func TestSoftWrap(t *testing.T) {
	short := "hello world"
	if got := softWrap(short, 80); len(got) != 1 || got[0] != short {
		t.Fatalf("short string should not wrap: %v", got)
	}

	long := strings.Repeat("a", 100)
	chunks := softWrap(long, 20)
	for _, c := range chunks {
		if len([]rune(c)) > 20 {
			t.Fatalf("chunk too long: %q", c)
		}
	}
	if strings.Join(chunks, "") != long {
		t.Fatalf("chunks don't reassemble: got %v", chunks)
	}

	withSpaces := "one two three four five six"
	chunks2 := softWrap(withSpaces, 10)
	for _, c := range chunks2 {
		if len([]rune(c)) > 10 {
			t.Fatalf("chunk too long after space wrap: %q", c)
		}
	}
}

func TestSoftWrapUsesDisplayWidth(t *testing.T) {
	input := strings.Repeat("界", 8)
	chunks := softWrap(input, 10)

	if len(chunks) != 2 {
		t.Fatalf("softWrap wide runes produced %d chunks, want 2: %#v", len(chunks), chunks)
	}
	for _, c := range chunks {
		if width := lipgloss.Width(c); width > 10 {
			t.Fatalf("chunk display width = %d, want <= 10 for %q", width, c)
		}
	}
	if strings.Join(chunks, "") != input {
		t.Fatalf("chunks don't reassemble: got %#v", chunks)
	}
}

func TestSoftWrapLongWordBreaksAtCharacterLevel(t *testing.T) {
	longWord := strings.Repeat("a", 100)
	text := "short " + longWord
	maxWidth := 20

	chunks := softWrap(text, maxWidth)
	if len(chunks) <= 1 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	firstChunk := chunks[0]
	firstWidth := displayLineWidth(firstChunk)
	if firstWidth != maxWidth {
		t.Fatalf("first chunk width %d, want %d: %q", firstWidth, maxWidth, firstChunk)
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > maxWidth {
			t.Fatalf("chunk %d width %d exceeds maxWidth %d: %q", i, width, maxWidth, chunk)
		}
	}
	if got := strings.Join(chunks, ""); got != text {
		t.Fatalf("chunks don't reconstruct the original text:\n  got:  %q\n  want: %q", got, text)
	}
}

// A path wider than the whole line has to be broken somewhere, so it starts
// where it stands and fills the columns it is given.
func TestSoftWrapPathWiderThanTheLineFillsTheColumns(t *testing.T) {
	longPath := "/Users/doudou/.forebrain/workspace/plans/forebrain/simplify-openclaw-event-forwarding.md"
	text := "○ Created " + longPath + " (+96 −0)"
	maxWidth := 40

	chunks := softWrap(text, maxWidth)
	if len(chunks) <= 1 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		w := displayLineWidth(chunk)
		if w > maxWidth {
			t.Fatalf("chunk %d width %d exceeds maxWidth %d: %q", i, w, maxWidth, chunk)
		}
	}
	if width := displayLineWidth(chunks[0]); width != maxWidth {
		t.Fatalf("first chunk width %d, want %d: %q", width, maxWidth, chunks[0])
	}
}

// A Latin word beside Chinese text is still a word: it moves to the next line
// whole rather than leaving its first letters behind, while each Chinese
// character is a word of its own that a line may end after.
func TestSoftWrapMixedEnglishAndChineseAtWordBoundaries(t *testing.T) {
	input := "abc中文def中文ghi"
	chunks := softWrap(input, 8)

	want := []string{"abc中文", "def中文", "ghi"}
	if strings.Join(chunks, "|") != strings.Join(want, "|") {
		t.Fatalf("unexpected mixed CJK chunks:\n  got:  %#v\n  want: %#v", chunks, want)
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > 8 {
			t.Fatalf("chunk %d width %d exceeds maxWidth 8: %q", i, width, chunk)
		}
	}
	if got := strings.Join(chunks, ""); got != input {
		t.Fatalf("chunks don't reconstruct input: got %q want %q", got, input)
	}
}

func TestSoftWrapApprovalCommandUsesAvailableColumns(t *testing.T) {
	line := "✔ You approved forebrain to run go test ./internal/agent -run 'TestOpenAICompatLLMPreservesRawProviderErrorBody|TestOpenAIResponsesLLMPreservesRawProviderErrorBody|TestOpenAIResponsesLLMIncludesConfiguredParamsInRequestBody|TestOpenAICompatLLMParsesReasoningAliasToolCallUnary' every time this session"
	chunks := softWrap(line, 74)

	if len(chunks) < 2 {
		t.Fatalf("expected approval command to wrap, got %#v", chunks)
	}
	if !strings.Contains(chunks[0], "TestOpenAI") {
		t.Fatalf("first chunk should use columns after -run for command regex, got %q", chunks[0])
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > 74 {
			t.Fatalf("chunk %d width %d exceeds maxWidth 74: %q", i, width, chunk)
		}
	}
}

func TestDiffPaletteFor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	// A diff paints code with the same theme as every other code surface, so
	// the same file reads the same in a read_file card, an edit_file card and
	// the approval overlay.
	dark := diffPaletteFor(DiffThemeDark)
	if dark.noColor || dark.chromaStyle != codeStyleDark {
		t.Fatalf("dark palette wrong: %+v", dark)
	}
	light := diffPaletteFor(DiffThemeLight)
	if light.noColor || light.chromaStyle != codeStyleLight {
		t.Fatalf("light palette wrong: %+v", light)
	}
	// unknown falls back to the dark band/style
	unknown := diffPaletteFor(DiffThemeUnknown)
	if unknown.noColor || unknown.chromaStyle != codeStyleDark {
		t.Fatalf("unknown palette should match dark: %+v", unknown)
	}

	// End to end: the style a diff row is tokenised with is the very style the
	// read_file card next to it uses.
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight} {
		_, diffStyle := resolveDiffHighlight("x.go", diffPaletteFor(theme))
		plainStyle := resolveCodeStyle(theme)
		if diffStyle == nil || plainStyle == nil || diffStyle.Name != plainStyle.Name {
			t.Fatalf("theme %v: diff style %v != plain code style %v", theme, diffStyle, plainStyle)
		}
	}

	t.Setenv("NO_COLOR", "1")
	if got := diffPaletteFor(DiffThemeDark); !got.noColor {
		t.Fatalf("NO_COLOR should force noColor palette: %+v", got)
	}
}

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
	// The card names the source with the slash form skill paths are written in.
	for _, want := range []string{"●Skillreview1.2s", "└Loadedfrom" + filepath.ToSlash(filepath.Join(".forebrain", "skills", "review", "SKILL.md"))} {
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
	for _, want := range []string{"> plan-reviewer", "  explore"} {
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
	for _, want := range []string{"  plan-reviewer", "> explore"} {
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

func TestViewportPaintShowsJumpToBottomControlOnlyWhenScrolledUp(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)

	if !strings.Contains(stripAnsi(out.String()), strings.TrimSpace(jumpToBottomButtonLabel)) {
		t.Fatalf("scrolled viewport should paint jump control; output=%q", stripAnsi(out.String()))
	}

	out.Reset()
	r.ViewportJumpToBottom()
	if !r.vpFollow {
		t.Fatal("jump should restore follow mode")
	}
	if r.vpScrollOffset != r.vpLastRender.maxScrollOffset() {
		t.Fatalf("jump offset=%d, want bottom=%d", r.vpScrollOffset, r.vpLastRender.maxScrollOffset())
	}
	if strings.Contains(stripAnsi(out.String()), strings.TrimSpace(jumpToBottomButtonLabel)) {
		t.Fatalf("control should disappear at bottom; output=%q", stripAnsi(out.String()))
	}
}

func TestViewportMouseClickOnJumpToBottomControl(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	_, startCol, endCol, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)
	col := (startCol + endCol) / 2

	r.ViewportSelectStart(col, row)
	if !r.vpPress.onJumpButton {
		t.Fatal("press inside control should arm jump action")
	}
	if r.selectStartRow != -1 {
		t.Fatalf("button press should not select transcript underneath, start row=%d", r.selectStartRow)
	}
	r.ViewportSelectEnd(col, row)

	if !r.vpFollow {
		t.Fatal("release inside control should jump to bottom")
	}
	if r.vpScrollOffset != r.vpLastRender.maxScrollOffset() {
		t.Fatalf("click offset=%d, want bottom=%d", r.vpScrollOffset, r.vpLastRender.maxScrollOffset())
	}
}

func TestViewportDirectClickOnJumpToBottomControl(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	_, startCol, _, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)

	if !r.ViewportClickToggle(startCol, row) {
		t.Fatal("direct click path should consume jump-control click")
	}
	if !r.vpFollow {
		t.Fatal("direct click should restore follow mode")
	}
}

func TestCtrlEndSequenceVariants(t *testing.T) {
	tests := []struct {
		name string
		seq  string
		want bool
	}{
		{name: "xterm cursor form", seq: "\x1b[1;5F", want: true},
		{name: "modified tilde form", seq: "\x1b[1;5~", want: true},
		{name: "legacy end tilde form", seq: "\x1b[4;5~", want: true},
		{name: "plain end", seq: "\x1b[F", want: false},
		{name: "ctrl home", seq: "\x1b[1;5H", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCtrlEndSequence([]byte(tt.seq)); got != tt.want {
				t.Fatalf("isCtrlEndSequence(%q)=%v, want %v", tt.seq, got, tt.want)
			}
		})
	}
}

// TestSelectionExtractWideRunesAlignedToDisplayColumns guards bug 1: dragging
// to select on a line containing wide (CJK) runes used to extract the wrong
// text because extractColumnRange counted one column per rune while the
// terminal (and the wrap math in renderer.go) counts via runewidth. The mouse
// column therefore landed on the wrong rune. After the fix the visual columns
// map to display cells, so selecting the first two wide runes yields exactly
// them.
func TestSelectionExtractWideRunesAlignedToDisplayColumns(t *testing.T) {
	// "你好世界" = four CJK runes, each 2 display cells wide => 8 cells total.
	plain := "你好世界"
	startCol, endCol := 0, 4 // first two runes (4 display cells)
	got := extractColumnRange(plain, startCol, endCol)
	if got != "你好" {
		t.Fatalf("expected first two wide runes '你好', got %q", got)
	}

	// Select starting mid-rune (cell 1 of '你') to cell 5 (second cell of '世'):
	// a selection overlapping a wide rune captures that whole rune, matching
	// native terminal selection. So '你' (cells 0-1), '好' (2-3) and '世' (4-5)
	// are all included.
	got = extractColumnRange(plain, 1, 5)
	if got != "你好世" {
		t.Fatalf("expected '你好世' for range [1,5), got %q", got)
	}

	// Select the last two runes (cells 4..8).
	got = extractColumnRange(plain, 4, 8)
	if got != "世界" {
		t.Fatalf("expected '世界' for range [4,8), got %q", got)
	}
}

// TestSelectionHighlightWideRunesAligned guards bug 1 for the highlight
// painter: applySelectionHighlight must start the selection background at the
// wide rune whose cell overlaps the start column, not at the rune whose index
// equals the column.
func TestSelectionHighlightWideRunesAligned(t *testing.T) {
	line := "你好世界"
	highlighted := applySelectionHighlight(line, "\x1b[48;5;24m", 0, 4)
	if !strings.Contains(highlighted, "\x1b[48;5;24m") {
		t.Fatalf("expected selection background applied, got %q", highlighted)
	}
	// The highlight must end before the first unselected rune '世'. The leave
	// marker is now \x1b[0m plus a replay of the row's own ops (here: none)
	// instead of a bare \x1b[49m — leaving the selection must restore the row's
	// state, not reset the background to the terminal default.
	idxLeave := strings.Index(highlighted, "\x1b[0m")
	idxUnsel := strings.Index(highlighted, "世界")
	if idxLeave < 0 {
		t.Fatalf("expected a \\x1b[0m leave marker in highlighted output, got %q", highlighted)
	}
	if strings.Contains(highlighted, "\x1b[49m") {
		t.Fatalf("leaving the selection must not emit a bare \\x1b[49m, got %q", highlighted)
	}
	if idxUnsel < 0 || idxLeave >= idxUnsel {
		t.Fatalf("selection background should be restored before '世界', got leave@%d unsel@%d: %q", idxLeave, idxUnsel, highlighted)
	}
}

// TestSelectionRowOnFullWidthFooterKeepsLastCell pins the Terminal.app drag
// selection fix: the painted selection row is composerLine plus the
// \x1b[49m\x1b[0m close. A trailing \x1b[K there erased the footer's last
// painted character (100%/1M -> 100%/1) on terminals that keep the cursor in
// the deferred-wrap cell through an EL. The selection row of a full-width
// footer must carry no \x1b[K and end in the close sequence.
func TestSelectionRowOnFullWidthFooterKeepsLastCell(t *testing.T) {
	const termWidth = 40
	footer := "\x1b[2m" + layoutComposerFooter("glm high", "100%/1M", termWidth) + "\x1b[0m"
	if w := lipgloss.Width(footer); w != termWidth {
		t.Fatalf("fixture must be a full-width footer row, got %d columns", w)
	}
	row := applySelectionHighlight(footer, "\x1b[48;5;24m", 0, 5) + "\x1b[49m\x1b[0m"
	if strings.Contains(row, "\x1b[K") {
		t.Fatalf("selection row of a full-width footer must not end in \\x1b[K: %q", row)
	}
	plain := stripANSI(row)
	if !strings.HasSuffix(plain, "M") {
		t.Fatalf("the footer's last painted character must survive the selection layer: %q (plain %q)", row, plain)
	}
}

// TestSelectionLeaveRestoresUnderlyingStyle pins the exit half of the selection
// decoration: leaving the selection must replay the row's own SGR ops rather
// than resetting the background to the terminal default. The player was a bare
// \x1b[49m, which unpainted every cell after the release point until the row's
// next background op — for a composer row released inside the pad, the whole
// rest of the line.
func TestSelectionLeaveRestoresUnderlyingStyle(t *testing.T) {
	const (
		cardBg = "\x1b[38;5;252;48;5;238m"
		selBg  = "\x1b[48;5;24m"
		codeFg = "\x1b[38;5;203m"
	)
	// A composer text row: the card's combined fg+bg opener, a code-coloured
	// segment, then the pad boundary re-opening the card background — the shape
	// renderSharedBlockPromptLine produces.
	line := cardBg + "ab" + codeFg + "cd" + cardBg + "    "
	painted := applySelectionHighlight(line, selBg, 1, 3)
	if strings.Contains(painted, "\x1b[49m") {
		t.Fatalf("leaving the selection must not emit a bare \\x1b[49m: %q", painted)
	}
	// The leave point replays the row's state as it was there: the card
	// background and the foreground of the segment the release landed in.
	if !strings.Contains(painted, "\x1b[0m"+cardBg+codeFg) {
		t.Fatalf("leaving the selection must reset and replay the row's own ops: %q", painted)
	}
	cells := rowCellBackgrounds(painted)
	if len(cells) != 8 {
		t.Fatalf("expected 8 cells, got %d: %q", len(cells), painted)
	}
	if cells[0] != cardBg {
		t.Fatalf("cell 0 before the selection must keep the card background, got %q", cells[0])
	}
	for _, c := range []int{1, 2} {
		if cells[c] != selBg {
			t.Fatalf("cell %d must carry the selection background, got %q: %q", c, cells[c], painted)
		}
	}
	for _, c := range []int{3, 4, 5, 6, 7} {
		if cells[c] != cardBg {
			t.Fatalf("cell %d after the selection must keep the card background, got %q: %q", c, cells[c], painted)
		}
	}
}

// TestSelectionCoversStyledPadRunes pins the entry half: a background-setting SGR
// inside the selection (the card's pad-boundary re-opener) must not knock the
// highlight out, so a drag that overshoots the text keeps highlighting the pad.
func TestSelectionCoversStyledPadRunes(t *testing.T) {
	const (
		cardBg = "\x1b[38;5;252;48;5;238m"
		selBg  = "\x1b[48;5;24m"
	)
	line := cardBg + "ab" + cardBg + strings.Repeat(" ", 10)
	painted := applySelectionHighlight(line, selBg, 1, 8)
	cells := rowCellBackgrounds(painted)
	if len(cells) != 12 {
		t.Fatalf("expected 12 cells, got %d: %q", len(cells), painted)
	}
	for c := 1; c < 8; c++ {
		if cells[c] != selBg {
			t.Fatalf("cell %d inside the selection must be highlighted across the pad boundary, got %q: %q", c, cells[c], painted)
		}
	}
	for c := 0; c < 1; c++ {
		if cells[c] != cardBg {
			t.Fatalf("cell %d before the selection must keep the card background, got %q", c, cells[c])
		}
	}
	for c := 8; c < 12; c++ {
		if cells[c] != cardBg {
			t.Fatalf("cell %d after the selection must return to the card background, got %q: %q", c, cells[c], painted)
		}
	}
}

// TestSelectionHighlightsImageChipBackground is the chip regression: the
// composer's "[Image #1]" placeholder carries its own fg15/bg27, so a selection
// covering it must re-assert the selection background after that chip's own
// background op — and restore the chip's background where the chip continues
// past the release point.
func TestSelectionHighlightsImageChipBackground(t *testing.T) {
	forceColorProfile(t)
	const selBg = "\x1b[48;5;24m"
	chip := renderComposerImagePlaceholder(0)
	chipBg := rowCellBackgrounds(chip)[0]
	if chipBg == "" {
		t.Fatalf("fixture: the image chip must carry its own background, got %q", chip)
	}
	line := chip + "look"
	cells := rowCellBackgrounds(applySelectionHighlight(line, selBg, 2, 6))
	if len(cells) != len(rowCellBackgrounds(line)) {
		t.Fatalf("the decoration must not change the row's width: %q", line)
	}
	if cells[0] != chipBg || cells[1] != chipBg {
		t.Fatalf("cells before the selection must keep the chip background, got %q/%q", cells[0], cells[1])
	}
	for c := 2; c < 6; c++ {
		if cells[c] != selBg {
			t.Fatalf("cell %d inside the chip must carry the selection background, got %q", c, cells[c])
		}
	}
	for c := 6; c < 10; c++ {
		if cells[c] != chipBg {
			t.Fatalf("cell %d after the selection must be restored to the chip background, got %q", c, cells[c])
		}
	}
}

// TestSelectionAbsentLeavesRowBytesUnchanged is the no-selection red line: when
// no cell is selected the decorator is a pass-through, byte for byte. Everything
// else about the painter may change shape; this may not.
func TestSelectionAbsentLeavesRowBytesUnchanged(t *testing.T) {
	forceColorProfile(t)
	rows := []string{
		"plain text",
		"\x1b[38;5;252;48;5;238m› text\x1b[38;5;252;48;5;238m   \x1b[0m",
		renderComposerImagePlaceholder(0) + "look at this",
		"\x1b[2m" + layoutComposerFooter("glm high", "100%/1M", 40) + "\x1b[0m",
		"\x1b[1;93m•\x1b[0m \x1b[1;93mRan\x1b[0m echo\x1b[0m",
	}
	for _, row := range rows {
		for _, span := range [][2]int{{0, 0}, {4, 4}, {len(row), len(row)}} {
			got := applySelectionHighlight(row, "\x1b[48;5;24m", span[0], span[1])
			if got != row {
				t.Fatalf("an empty selection [%d,%d) must leave the row unchanged:\n got %q\nwant %q", span[0], span[1], got, row)
			}
		}
	}
}

// TestSelectWordAtLockedWideRuneClickMapsToVisualCol guards bug 1 for double-
// click word selection: a double-click on a CJK word must store visual-column
// anchors (not rune indices) so the clicked word is extracted. Before the fix
// the mouse column was used directly as a rune index, drifting the selection
// on CJK text.
func TestSelectWordAtLockedWideRuneClickMapsToVisualCol(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true // paint early-returns; seed render manually

	r.vm.append(Frame{Kind: FrameStatus, Content: "你好 世界"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Double-click at visual column 0 on the first body line: "你好" is a word.
	r.selectWordAtLocked(r.liveScreenLocked(), 0, 0)
	if r.selectStartCol != 0 {
		t.Fatalf("expected selectStartCol=0 (visual), got %d", r.selectStartCol)
	}
	// "你好" occupies display cells [0,4), so endCol should be 4, not the rune
	// count 2.
	if r.selectEndCol != 4 {
		t.Fatalf("expected selectEndCol=4 (visual width of '你好'), got %d", r.selectEndCol)
	}
	got := r.extractSelectedTextLocked()
	if got != "你好" {
		t.Fatalf("expected double-click to select '你好', got %q", got)
	}
}

// TestSelectWordAtLockedWideRuneSecondWord guards that double-clicking the
// second CJK word (after a space) selects it via the correct visual offset.
func TestSelectWordAtLockedWideRuneSecondWord(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "你好 世界"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// "你好 世界": '世' starts at visual column 5 (after 你好 + space = 4+1).
	// Double-click on column 5 selects "世界".
	r.selectWordAtLocked(r.liveScreenLocked(), 5, 0)
	got := r.extractSelectedTextLocked()
	if got != "世界" {
		t.Fatalf("expected double-click on second word to select '世界', got %q", got)
	}
}

// TestSelectWordAtLockedAsciiStillCorrect is a regression guard that the
// visual-column mapping did not break ASCII word selection.
func TestSelectWordAtLockedAsciiStillCorrect(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "hello world"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	r.selectWordAtLocked(r.liveScreenLocked(), 0, 0)
	got := r.extractSelectedTextLocked()
	if got != "hello" {
		t.Fatalf("expected 'hello', got %q", got)
	}
	// 'w' is at column 6 (after "hello " = 6 chars).
	r.selectWordAtLocked(r.liveScreenLocked(), 6, 0)
	got = r.extractSelectedTextLocked()
	if got != "world" {
		t.Fatalf("expected 'world', got %q", got)
	}
}

// TestRuneIndexAtVisualColCoversWideAndNarrow verifies the column->rune-index
// helper used to map mouse clicks to runes.
func TestRuneIndexAtVisualColCoversWideAndNarrow(t *testing.T) {
	runes := []rune("a你b")
	// 'a' at cells [0,1), '你' at [1,3), 'b' at [3,4)
	cases := []struct {
		col, want int
	}{
		{0, 0}, // 'a'
		{1, 1}, // '你' (first cell)
		{2, 1}, // '你' (second cell)
		{3, 2}, // 'b'
		{4, 3}, // past end
		{-1, 0},
	}
	for _, c := range cases {
		if got := runeIndexAtVisualCol(runes, c.col); got != c.want {
			t.Fatalf("runeIndexAtVisualCol(%d) = %d, want %d", c.col, got, c.want)
		}
	}
}

// TestVisualColAtRuneIndexSumsDisplayWidth verifies rune-index->column
// conversion so word boundaries are stored as visual columns.
func TestVisualColAtRuneIndexSumsDisplayWidth(t *testing.T) {
	runes := []rune("a你b")
	cases := []struct {
		idx, want int
	}{
		{0, 0},
		{1, 1}, // after 'a'
		{2, 3}, // after '你' (2 cells)
		{3, 4}, // after 'b'
		{4, 4}, // clamped past end
	}
	for _, c := range cases {
		if got := visualColAtRuneIndex(runes, c.idx); got != c.want {
			t.Fatalf("visualColAtRuneIndex(%d) = %d, want %d", c.idx, got, c.want)
		}
	}
}

// TestViewportSelectEndPersistsSelectionAfterCopy guards the native-terminal
// selection model: after a drag-select copy the selection anchors MUST persist
// (highlight stays until the user clicks elsewhere) while the mouse-button flag
// selectDragging is released so the composer cursor is restored. The cursor is
// no longer coupled to the highlight (paintViewportLocked hides the caret only
// while selectDragging, not while a selection merely exists). A subsequent
// single-click press dismisses the persisted selection.
func TestViewportSelectEndPersistsSelectionAfterCopy(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "line one"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Simulate a completed drag: start then end.
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(8, 0)
	r.ViewportSelectEnd(8, 0)

	// The selection must persist (native-terminal model): anchors remain set so
	// the highlight stays, while the button is released so the cursor shows.
	if r.selectStartRow < 0 {
		t.Fatalf("selection should persist after copy, got selectStartRow=%d", r.selectStartRow)
	}
	if r.selectDragging {
		t.Fatal("selectDragging should be false after release even while the selection persists")
	}
}

// TestViewportSelectEndRepositionsCursorToComposer guards bug 2 end-to-end via
// the actual paint output: after a copy, the rendered viewport must reposition
// the hardware cursor to the composer prompt (\x1b[?25h at the prompt cell),
// not leave it hidden (\x1b[?25l) which stranded it at the footer's right edge.
func TestViewportSelectEndRepositionsCursorToComposer(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})

	// Seed a visible transcript line to select.
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "selectable line", Final: true})

	// Perform a drag selection + copy.
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(8, 0)
	out.Reset()
	r.ViewportSelectEnd(8, 0)

	repaint := out.String()
	// The cursor must be shown (\x1b[?25h) and repositioned to the composer
	// prompt via a CPR-style \x1b[<row>;<col>H. It must NOT be left hidden.
	if !strings.Contains(repaint, "\x1b[?25h") {
		t.Fatalf("after copy, cursor should be shown (\\x1b[?25h) at the composer prompt; output:\n%q", repaint)
	}
	if !strings.Contains(repaint, "\x1b[") || !strings.Contains(repaint, "H") {
		t.Fatalf("after copy, cursor should be repositioned via \\x1b[<row>;<col>H; output:\n%q", repaint)
	}
	if strings.HasSuffix(strings.TrimSpace(repaint), "\x1b[?25l") {
		t.Fatalf("after copy, paint must not end with cursor-hidden (\\x1b[?25l); output:\n%q", repaint)
	}
	// The selection must persist (native-terminal model): anchors remain set so
	// the highlight stays, while the button is released so the cursor shows.
	if r.selectStartRow < 0 {
		t.Fatalf("selection should persist after copy, got selectStartRow=%d", r.selectStartRow)
	}
	if r.selectDragging {
		t.Fatal("selectDragging should be false after release even while the selection persists")
	}
}

// TestViewportCursorBlinkPreservedWhileStreaming locks in the native-blink fix.
// While the agent streams, paintViewportLocked runs many times per second but
// the composer caret does not move. Re-issuing DECTCEM show (\x1b[?25h) on
// every paint restarts the terminal's blink timer (iTerm2 / Terminal.app) and
// freezes the caret solid - the reported "cursor doesn't blink during a
// conversation" bug. After the fix a steady-state paint emits only the
// cursor-position sequence (CUP) and never ?25h/?25l; ?25h is reserved for an
// actual visibility transition (e.g. releasing a mouse-drag selection).
func TestViewportCursorBlinkPreservedWhileStreaming(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	out.Reset()

	// Paint twice at the same caret cell; the second paint must be steady.
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	first := out.String()
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	second := out.String()

	for _, s := range []string{first, second} {
		if strings.Contains(s, "\x1b[?25l") {
			t.Fatalf("steady composer paint should not hide cursor (\\x1b[?25l), got:\n%q", s)
		}
		if strings.Contains(s, "\x1b[?25h") {
			t.Fatalf("steady composer paint should not re-show cursor (\\x1b[?25h), got:\n%q", s)
		}
		if !strings.Contains(s, "H") {
			t.Fatalf("steady composer paint should still position cursor via CUP, got:\n%q", s)
		}
	}
}

// TestSoftwareCursorHidesHardwareAndPaintsBlock verifies that enabling the
// software cursor hides the hardware caret and paints a reverse-video block at
// the composer prompt.
func TestSoftwareCursorHidesHardwareAndPaintsBlock(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	out.Reset()

	r.EnableSoftwareCursor()
	if !strings.Contains(out.String(), "\x1b[?25l") {
		t.Fatalf("EnableSoftwareCursor should hide hardware cursor (\\x1b[?25l), got:\n%q", out.String())
	}
	out.Reset()

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	paint := out.String()
	if !strings.Contains(paint, "\x1b[7m") {
		t.Fatalf("software cursor should paint reverse-video block (\\x1b[7m), got:\n%q", paint)
	}
	if strings.Contains(paint, "\x1b[?25h") {
		t.Fatalf("software cursor should never re-show hardware cursor, got:\n%q", paint)
	}
}

// TestSoftwareCursorBlinkToggle verifies the 500ms ticker toggles the
// reverse-video block on and off, producing a blinking caret.
func TestSoftwareCursorBlinkToggle(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	r.EnableSoftwareCursor()
	out.Reset()

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})

	// cursorBlinkVisible starts true -> block is painted.
	r.mu.Lock()
	if !r.cursorBlinkVisible {
		t.Fatal("cursorBlinkVisible should start true after EnableSoftwareCursor")
	}
	// Manually toggle to simulate the ticker's off phase.
	r.cursorBlinkVisible = false
	out.Reset()
	r.paintViewportLocked()
	offPaint := out.String()
	r.mu.Unlock()

	// In the off phase the reverse-video block must NOT be painted.
	if strings.Contains(offPaint, "\x1b[7m") {
		t.Fatalf("off-phase paint must not paint the reverse-video block, got:\n%q", offPaint)
	}
	// But the hardware cursor must still be hidden (no ?25h).
	if strings.Contains(offPaint, "\x1b[?25h") {
		t.Fatalf("off-phase paint must not emit \\x1b[?25h, got:\n%q", offPaint)
	}
}

// TestSoftwareCursorBlinkOffRepositionsCaret guards the pinyin-IME jump bug.
// In the blink-off phase the software cursor must STILL emit a CUP to the caret
// cell. Previously the off phase emitted nothing, so the (hidden) hardware
// cursor stayed at the footer's right edge - the last cell written by the
// repaint. An inline IME (pinyin) anchors its preedit at the hardware cursor,
// so it drew the pinyin there, overflowed the bottom screen row and scrolled
// the viewport up every 500ms: the TUI jumped while typing pinyin, and a stray
// third caret appeared after "xxxxx tokens". After the fix every frame
// repositions the cursor at the caret, matching the hardware-cursor path.
func TestSoftwareCursorBlinkOffRepositionsCaret(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 2
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	r.EnableSoftwareCursor()
	out.Reset()

	r.mu.Lock()
	r.cursorBlinkVisible = false // simulate the ticker's off phase
	r.paintViewportLocked()
	offPaint := out.String()
	r.mu.Unlock()

	// The caret cell the on-phase would paint at, in 1-based screen coords.
	wantRow := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1
	wantCol := r.vpLastComposer.cursorCol + 1
	wantCUP := fmt.Sprintf("\x1b[%d;%dH", wantRow, wantCol)
	if !strings.Contains(offPaint, wantCUP) {
		t.Fatalf("off-phase paint must reposition the cursor at the caret (%q), "+
			"otherwise an inline IME drifts its preedit to the footer and the "+
			"viewport jumps. got:\n%q", wantCUP, offPaint)
	}
	// The reverse-video block is still only painted on the visible phase.
	if strings.Contains(offPaint, "\x1b[7m") {
		t.Fatalf("off-phase paint must not paint the reverse-video block, got:\n%q", offPaint)
	}
	if strings.Contains(offPaint, "\x1b[?25h") {
		t.Fatalf("off-phase paint must not emit \\x1b[?25h, got:\n%q", offPaint)
	}
}

// TestTallComposerClampsHeightAndKeepsCursorOnScreen guards the bug where a
// very tall composer (large pasted content) grew beyond the terminal height and
// pushed the hardware cursor into the footer row.
func TestTallComposerClampsHeightAndKeepsCursorOnScreen(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Build a 20-line composer; with a 10-row terminal the composer area is
	// capped to height - minBodyHeight = 7 rows.
	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := len([]rune(text))

	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	maxComposerHeight := forcedTermHeight / 3 // minBodyHeight = max(height/3,3) = 3
	if forcedTermHeight/3 < 3 {
		maxComposerHeight = 3
	}
	maxComposerHeight = forcedTermHeight - maxComposerHeight // 7

	if got := len(r.vpLastComposer.lines); got > maxComposerHeight {
		t.Fatalf("tall composer should be clamped to at most %d visible rows, got %d", maxComposerHeight, got)
	}
	if r.vpLastComposer.fullLines == nil {
		t.Fatal("tall composer should preserve fullLines for selection lookup")
	}
	if r.composerScrollOffset <= 0 {
		t.Fatalf("tall composer should have a positive scroll offset to keep the cursor visible, got %d", r.composerScrollOffset)
	}
	if r.cursorScreenRow <= 0 || r.cursorScreenRow > forcedTermHeight {
		t.Fatalf("hardware cursor must stay inside the terminal (%d rows), got row %d", forcedTermHeight, r.cursorScreenRow)
	}
	// The cursor must be on a visible composer row.
	if got := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1; got != r.cursorScreenRow {
		t.Fatalf("cursor screen row mismatch: bodyHeight=%d visibleCursorRow=%d -> %d, got %d",
			r.vpBodyHeight, r.vpLastComposer.cursorRow, got, r.cursorScreenRow)
	}
}

// TestTallComposerSelectionMapsToScrolledLine verifies that mouse selection in
// a scrolled composer resolves to the correct logical line rather than the
// top of the full composer block.
func TestTallComposerSelectionMapsToScrolledLine(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	// Pick a visible composer row (the second row of the visible slice).
	visibleRow := r.vpBodyHeight + 1
	if visibleRow >= r.vpBodyHeight+len(r.vpLastComposer.lines) {
		t.Fatalf("test assumes at least two visible composer rows")
	}

	r.ViewportSelectStart(0, visibleRow)
	r.ViewportSelectDrag(4, visibleRow)

	got := r.extractSelectedTextLocked()
	want := stripAnsi(r.vpLastComposer.lines[visibleRow-r.vpBodyHeight])
	if got != want[:4] {
		t.Fatalf("selection on scrolled composer extracted wrong text: got %q, want first 4 chars of visible line %q", got, want)
	}
}

// TestTallComposerMouseWheelScrollsComposer verifies that wheel events over
// the composer area scroll the composer itself when it is taller than its
// allocated area. The cursor is placed at the top of the content so the
// auto-scroll logic does not immediately pull the offset back down.
func TestTallComposerMouseWheelScrollsComposer(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := 0 // at the top of the composer content
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	if r.composerScrollOffset != 0 {
		t.Fatalf("expected composer to start unscrolled, got offset %d", r.composerScrollOffset)
	}
	// Wheel down over the composer area should scroll toward the bottom.
	r.ViewportScrollAt(1, 0, r.vpBodyHeight)
	if r.composerScrollOffset != 1 {
		t.Fatalf("wheel down should increase composer scroll offset by 1, got %d", r.composerScrollOffset)
	}
}

// TestStripAnsiSGRMouse guards that stripAnsi removes SGR mouse sequences
// (ESC [ < ... M or ESC [ < ... m) which could otherwise leak into the
// clipboard text as trailing garbage like "[<35;42;28M".
func TestStripAnsiSGRMouse(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		// SGR mouse press: ESC [ < Cb ; Cx ; Cy M
		{"hello\x1b[<35;42;28M", "hello"},
		// SGR mouse release: ESC [ < Cb ; Cx ; Cy m
		{"hello\x1b[<0;5;10m", "hello"},
		// SGR mouse in the middle
		{"before\x1b[<1;2;3Mafter", "beforeafter"},
		// Normal CSI sequences should still be stripped
		{"\x1b[31mred\x1b[0m", "red"},
		// OSC sequences should still be stripped
		{"\x1b]0;title\x07text", "text"},
		// Mixed: SGR + normal CSI
		{"\x1b[1m\x1b[<0;0;0Mbold\x1b[0m", "bold"},
		// Clipboard/multiplexer corruption can lose the ESC prefix.
		{"hello[<35;42;28Mworld", "helloworld"},
		// Generic CSI must not leave cursor-affecting bytes in copied text.
		{"hello\x1b[2Kworld", "helloworld"},
	}
	for _, c := range cases {
		got := stripAnsi(c.input)
		if got != c.want {
			t.Fatalf("stripAnsi(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

// TestViewportPaintUsesAbsoluteRowPositioningAfterFullWidthToolOutput guards
// the delayed-wrap regression: a full-width tool row must not make the next
// viewport repaint clear or draw at the wrong physical terminal row.
func TestViewportPaintUsesAbsoluteRowPositioningAfterFullWidthToolOutput(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	// A long tool result exercises the tool-output path over repeated full
	// viewport paints. Terminals may leave a full-width rendered row in
	// delayed-wrap state; each subsequent physical row must therefore be
	// addressed independently instead of relying on CRLF from its predecessor.
	//
	// The painter skips rows whose bytes did not change, so the shadow of the
	// screen is dropped before each paint here to make both frames full ones —
	// the case where every row is written and every row must therefore carry
	// its own absolute address.
	forceFullPaint(r)
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Summary: "ran command",
		Content: strings.Repeat("x", 240),
		Final:   true,
	})
	firstPaint := out.String()
	out.Reset()
	forceFullPaint(r)
	r.RenderComposerState(ComposerRenderState{Text: "next paint"})
	secondPaint := out.String()

	for name, paint := range map[string]string{"first": firstPaint, "second": secondPaint} {
		for row := 1; row <= forcedTermHeight; row++ {
			prefix := fmt.Sprintf("\x1b[%d;1H\x1b[2K", row)
			if !strings.Contains(paint, prefix) {
				t.Fatalf("%s paint does not absolutely clear and draw terminal row %d; missing %q in:\n%q", name, row, prefix, paint)
			}
		}
		if strings.Contains(paint, "\r\n") {
			t.Fatalf("%s paint must not use relative CRLF row advancement; got:\n%q", name, paint)
		}
	}
}

// forceFullPaint makes the next paint write every row, by forgetting what the
// painter believes is already on screen.
func forceFullPaint(r *Renderer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropPaintShadowLocked()
}

// TestExtractColumnRangeEndColSemantics verifies that extractColumnRange
// uses endCol as an exclusive upper bound (half-open interval [startCol, endCol))
// and that a drag selection from column 0 to column N selects the correct text.
// This guards the bug where the selection was one character off.
func TestExtractColumnRangeEndColSemantics(t *testing.T) {
	plain := "hello world"
	// endCol is exclusive: [0, 5) => columns 0-4 => "hello"
	got := extractColumnRange(plain, 0, 5)
	if got != "hello" {
		t.Fatalf("extractColumnRange(%q, 0, 5) = %q, want %q", plain, got, "hello")
	}
	// [0, 11) => all 11 characters
	got = extractColumnRange(plain, 0, 11)
	if got != plain {
		t.Fatalf("extractColumnRange(%q, 0, 11) = %q, want %q", plain, got, plain)
	}
	// [6, 11) => "world"
	got = extractColumnRange(plain, 6, 11)
	if got != "world" {
		t.Fatalf("extractColumnRange(%q, 6, 11) = %q, want %q", plain, got, "world")
	}
	// endCol -1 means "to end of line"
	got = extractColumnRange(plain, 6, -1)
	if got != "world" {
		t.Fatalf("extractColumnRange(%q, 6, -1) = %q, want %q", plain, got, "world")
	}
}

// TestViewportDragSelectExtractedText guards that a drag selection from
// column 0 to column N on a viewport line extracts the correct text.
func TestViewportDragSelectExtractedText(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "hello world"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Drag from column 0 to column 5 (exclusive in extractColumnRange).
	// With the half-open interval [0, 5), the extracted text should be "hello".
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(5, 0)
	r.ViewportSelectEnd(5, 0)

	got := r.extractSelectedTextLocked()
	if got != "hello" {
		t.Fatalf("drag [0,5) extracted %q, want %q", got, "hello")
	}

	// Drag from column 6 to column 11 (exclusive) => "world"
	r.ViewportSelectClear()
	r.ViewportSelectStart(6, 0)
	r.ViewportSelectDrag(11, 0)
	r.ViewportSelectEnd(11, 0)

	got = r.extractSelectedTextLocked()
	if got != "world" {
		t.Fatalf("drag [6,11) extracted %q, want %q", got, "world")
	}
}

// TestExtractColumnRangeCJKPrecedingChar guards the bug where selecting from
// the middle of a CJK text line includes the preceding wide character. The
// user reported dragging to select "我已经仔细审查了" but getting "。我已经仔细审查了"
// (the preceding period was included). This test verifies the visual-column
// mapping correctly excludes the character at [0,2) when startCol=4.
func TestExtractColumnRangeCJKPrecedingChar(t *testing.T) {
	plain := "。我已经仔细审查了"
	// "。" at visual columns [0,2), "我" at [2,4), "已" at [4,6), etc.
	// Select from column 4 (start of "已"): should get "已经仔细审查了"
	got := extractColumnRange(plain, 4, -1)
	want := "已经仔细审查了"
	if got != want {
		t.Fatalf("extractColumnRange(%q, 4, -1) = %q, want %q", plain, got, want)
	}
	// Select from column 2 (start of "我"): should get "我已经仔细审查了"
	got = extractColumnRange(plain, 2, -1)
	want = "我已经仔细审查了"
	if got != want {
		t.Fatalf("extractColumnRange(%q, 2, -1) = %q, want %q", plain, got, want)
	}
	// Select from column 0 (start of "。"): should get the whole line
	got = extractColumnRange(plain, 0, -1)
	if got != plain {
		t.Fatalf("extractColumnRange(%q, 0, -1) = %q, want %q", plain, got, plain)
	}
}

// TestViewportDragSelectCJK guards the end-to-end behavior of CJK text
// selection in the viewport body. The assistant message renders with a
// bullet prefix, so the first rendered line is "● <content>". The user
// clicks on the content text, and the selection must respect the visual
// column of the bullet + any leading content characters.
func TestViewportDragSelectCJK(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	// Render an assistant-style message with CJK content that has a
	// leading period character, similar to the user's reported scenario.
	// The viewport renders FrameAssistant with a bullet prefix.
	content := "。我已经仔细审查了"
	r.vm.append(Frame{Kind: FrameAssistant, Content: content, Final: true})
	r.vpBodyHeight = 10
	r.vpHeight = 10
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)

	// Print the first rendered line to see what it actually looks like
	if len(r.vpLastRender.lines) > 0 {
		t.Logf("First rendered line: %q", r.vpLastRender.lines[0])
		plain := stripAnsi(r.vpLastRender.lines[0])
		t.Logf("Stripped: %q", plain)
	}

	// The first rendered line should be: "● 。我已经仔细审查了"
	// The bullet ● is at visual column 0, space at 1, 。 at [2,4), 我 at [4,6), etc.
	// If the user clicks on "我" (column 4), the selection should start from "我"
	// But if the selection includes "。", the startCol was 2 instead of 4.

	// Simulate clicking on "我" (visual column 4) and dragging to the end of line
	r.ViewportSelectStart(4, 0)
	r.ViewportSelectDrag(30, 0)
	r.ViewportSelectEnd(30, 0)

	got := r.extractSelectedTextLocked()
	// Expected: "我已经仔细审查了" (without "。")
	expected := "我已经仔细审查了"
	if got != expected {
		t.Fatalf("drag [4,30) on CJK assistant line extracted %q, want %q\nRendered line: %q\nStripped: %q",
			got, expected, r.vpLastRender.lines[0], stripAnsi(r.vpLastRender.lines[0]))
	}
}

func TestViewportCollapsedIntermediateToolPreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	content := strings.Join([]string{
		"## Investigation Notes",
		"",
		"- **Finding**: collapsed previews must preserve rich rendering.",
		"- `edit_file` uses a diff card.",
		"- `write_file` uses the same path.",
		"- extra line 1",
		"- extra line 2",
	}, "\n")
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "intermediate_tool",
		Content: content,
		Summary: "saved intermediate notes",
		Final:   true,
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Investigation Notes") {
		t.Fatalf("collapsed markdown preview missing heading text:\n%s", plain)
	}
	if strings.Contains(plain, "## Investigation Notes") {
		t.Fatalf("collapsed preview should render markdown heading, not raw markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "Finding: collapsed previews must preserve rich rendering") {
		t.Fatalf("collapsed preview should include rendered markdown list text:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long markdown preview should remain folded with hint:\n%s", plain)
	}
}

func TestViewportCollapsedMemoryNotePreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	content := strings.Join([]string{
		"## Durable preference",
		"",
		"- **Finding**: preserve rich rendering.",
		"- extra line 1",
		"- extra line 2",
		"- extra line 3",
		"- extra line 4",
	}, "\n")
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "memories_add_ad_hoc_note",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input: map[string]any{
				"filename": "user-profile.md",
				"note":     content,
			},
		},
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Saved memory note extensions/ad_hoc/notes/user-profile.md") {
		t.Fatalf("collapsed memory note missing semantic header:\n%s", plain)
	}
	if !strings.Contains(plain, "Durable preference") || strings.Contains(plain, "## Durable preference") {
		t.Fatalf("collapsed memory note should preserve rendered heading:\n%s", plain)
	}
	if !strings.Contains(plain, "Finding: preserve rich rendering.") {
		t.Fatalf("collapsed memory note should preserve rendered list text:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long memory note should remain folded with hint:\n%s", plain)
	}
}

func TestViewportCollapsedMemorySearchPreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	input := map[string]any{"queries": []any{"deploy"}, "context_lines": float64(3), "cursor": "0"}
	content, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    input,
		Output: map[string]any{"output": `{"queries":["deploy"],"matches":[` +
			`{"path":"MEMORY.md","match_line_number":8,"content":"## Deploys\n\n- staging first\n- then production\n- never on Friday"},` +
			`{"path":"rollout_summaries/2026-08-13.md","match_line_number":42,"content":"- deploy runbook\n- rollback steps"}` +
			`],"truncated":false}`},
	}, tool.DefaultMaxFormattedBody)
	vm.append(Frame{
		Kind:     FrameTool,
		Title:    "memories_search",
		Content:  content,
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "memories_search", Status: "completed", Input: input},
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, `Searched memories "deploy"`) {
		t.Fatalf("collapsed memory search missing semantic header:\n%s", plain)
	}
	if strings.Contains(plain, "**") || strings.Contains(plain, "`MEMORY.md`") {
		t.Fatalf("collapsed memory search should render markdown, not its source:\n%s", plain)
	}
	if strings.Contains(plain, "Memory matches") {
		t.Fatalf("collapsed memory search repeated its header in the body:\n%s", plain)
	}
	if !strings.Contains(plain, "line 8") || !strings.Contains(plain, "staging first") {
		t.Fatalf("collapsed memory search lost its rendered matches:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long memory search result should remain folded with hint:\n%s", plain)
	}
}

func TestViewportMCPHeaderSoftWrapsAllArgumentsAndPreservesMarkdown(t *testing.T) {
	query := "EventResult WorkedStatus consumption apply reducer result append frames history transcript worked status RunStartedMsg multi-turn internal/tui run.go commands.go renderer view model"
	markdown := strings.Join([]string{
		"## Exploration: MCP viewport rendering",
		"",
		"- first result",
		"- second result",
		"- third result",
		"- fourth result",
	}, "\n")
	payload, err := json.Marshal(map[string]any{
		"content": []map[string]any{{"type": "text", "text": markdown}},
	})
	if err != nil {
		t.Fatalf("marshal MCP result: %v", err)
	}

	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: string(payload),
		ToolMeta: tool.ToolMeta{Input: map[string]any{
			"maxFiles":    12,
			"projectPath": "/Users/doudou/workspace/unionj-cloud/forebrain-harness",
			"query":       query,
		}},
		Final: true,
	})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	flattened := strings.ReplaceAll(plain, "\n  │ ", " ")
	flattened = strings.Join(strings.Fields(flattened), " ")
	for _, want := range []string{
		"max files: 12",
		"project path: /Users/doudou/workspace/unionj-cloud/forebrain-harness",
		"query: " + query,
	} {
		if !strings.Contains(flattened, want) {
			t.Fatalf("MCP header missing complete argument %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "...") || strings.Contains(plain, "…") {
		t.Fatalf("MCP header should soft-wrap without ellipsis:\n%s", plain)
	}
	if !strings.Contains(plain, "Exploration: MCP viewport rendering") {
		t.Fatalf("MCP Markdown heading missing:\n%s", plain)
	}
	if strings.Contains(plain, "## Exploration: MCP viewport rendering") {
		t.Fatalf("MCP heading rendered as raw Markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "- first result") {
		t.Fatalf("MCP Markdown list missing:\n%s", plain)
	}
	for _, leaked := range []string{`"content"`, `"type"`, `"text"`} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("MCP transport envelope leaked %q:\n%s", leaked, plain)
		}
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long MCP Markdown should retain the folded preview affordance:\n%s", plain)
	}
	for i, line := range vr.lines {
		if width := displayLineWidth(line); width > 80 {
			t.Fatalf("MCP line %d exceeds viewport width: width=%d line=%q", i, width, stripANSI(line))
		}
	}
}

func TestViewportCollapsedEditFilePreservesDiffCardRendering(t *testing.T) {
	assertCollapsedDiffToolPreservesDiffCard(t, "edit_file")
}

func TestViewportCollapsedWriteFilePreservesDiffCardRendering(t *testing.T) {
	assertCollapsedDiffToolPreservesDiffCard(t, "write_file")
}

func assertCollapsedDiffToolPreservesDiffCard(t *testing.T, title string) {
	t.Helper()
	evt := longViewportTurnDiffEvent(title)
	body, _ := cardBodyForTest(evt)
	vm := viewModel{}
	vm.append(Frame{
		Kind:     FrameTool,
		Title:    title,
		Content:  body,
		Facts:    factsOfEvent(t, evt),
		ToolMeta: tool.BuildToolMeta(evt),
		Summary:  "ran " + title,
		Final:    true,
	})

	vr := renderViewport(&vm, 100, 50, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Added 35 lines, removed 1 line") {
		t.Fatalf("collapsed diff preview should use rendered diff-card summary, got:\n%s", plain)
	}
	if !strings.Contains(plain, "+ var line 00 = 0") {
		t.Fatalf("collapsed diff preview should include rendered diff rows, got:\n%s", plain)
	}
	if strings.Contains(plain, "turn diff:") || strings.Contains(plain, "```diff") {
		t.Fatalf("collapsed diff preview should not show raw turn-diff markdown fence, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long diff preview should remain folded with hint, got:\n%s", plain)
	}
}

func longViewportTurnDiffEvent(title string) tool.StepEvent {
	var b strings.Builder
	path := "/repo/" + title + ".go"
	b.WriteString("--- " + path + ":before\n")
	b.WriteString("+++ " + path + ":after\n")
	b.WriteString("@@ -1,2 +1,36 @@\n")
	b.WriteString(" package demo\n")
	b.WriteString("-var oldValue = 1\n")
	for i := 0; i < 35; i++ {
		b.WriteString(fmt.Sprintf("+var line %02d = %d\n", i, i))
	}
	return tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: title,
		Input: map[string]any{"file_path": path},
		Output: map[string]any{"turn_diff": event.Summary{
			Path: path, Added: 35, Deleted: 1, UnifiedDiff: b.String(),
		}},
	}
}

func TestViewportToolHeaderColorMatchesShortAndFoldedPaths(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	useANSI256ColorProfile(t)
	tests := []struct {
		name   string
		title  string
		input  map[string]any
		target string
	}{
		{
			name:   "shell",
			title:  "shell",
			input:  map[string]any{"command": "echo header-color"},
			target: "echo header-color",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			renderHeader := func(bodyLines int) string {
				t.Helper()
				body := make([]string, bodyLines)
				for i := range body {
					body[i] = fmt.Sprintf("row %02d", i+1)
				}
				vm := viewModel{}
				vm.append(Frame{
					Kind:     FrameTool,
					Title:    tt.title,
					Content:  strings.Join(body, "\n"),
					Summary:  "completed",
					Final:    true,
					Duration: 1500 * time.Millisecond,
					ToolMeta: tool.ToolMeta{
						ToolName: tt.title,
						Status:   "completed",
						Input:    tt.input,
					},
				})
				vr := renderViewport(&vm, 100, 30, 0, DiffThemeDark)
				if len(vr.allLines) == 0 {
					t.Fatal("viewport rendered no lines")
				}
				return vr.allLines[0]
			}

			shortHeader := renderHeader(2)
			foldedHeader := renderHeader(toolOutputMaxLines + 2)
			for path, header := range map[string]string{
				"short":  shortHeader,
				"folded": foldedHeader,
			} {
				t.Run(path, func(t *testing.T) {
					for _, text := range []string{"●", tt.target, "1.5s"} {
						assertHeaderTextANSIStyle(t, header, text, "214", false)
					}
				})
			}
			if stripANSI(shortHeader) != stripANSI(foldedHeader) {
				t.Fatalf("short and folded headers differ:\nshort:  %q\nfolded: %q", stripANSI(shortHeader), stripANSI(foldedHeader))
			}
		})
	}
}

func TestViewportCollapsedToolUsesDisclosureHeader(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Ran echo") {
		t.Fatalf("expected preview disclosure header, got %q", plain)
	}
	// With toolOutputMaxLines=3, only the first 3 body rows show in preview.
	for _, r := range []string{"row 01", "row 02", "row 03"} {
		if !strings.Contains(plain, r) {
			t.Fatalf("preview should show first %d body rows, missing %q in:\n%s", toolOutputMaxLines, r, plain)
		}
	}
	if strings.Contains(plain, "row 04") {
		t.Fatalf("preview should not show row 04, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got:\n%s", plain)
	}
}

func TestViewportFailedToolNormalizesMultilineErrorEnvelope(t *testing.T) {
	failureLines := []string{
		"apply_patch heredoc must not contain trailing shell commands",
		"run gofmt in a separate shell call",
		"run tests in a separate shell call",
		"do not append commands after PATCH",
	}
	content := "**error** (shell)\n\n```\n" + strings.Join(failureLines, "\n") + "\n```"

	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "failed",
			Input:    map[string]any{"command": "apply_patch <<'PATCH'"},
		},
	})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if count := strings.Count(plain, failureLines[0]); count != 1 {
		t.Fatalf("failure text count = %d, want 1:\n%s", count, plain)
	}
	for _, leaked := range []string{"**error**", "```", "error: " + failureLines[0]} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("failed viewport tool leaked %q:\n%s", leaked, plain)
		}
	}
	for _, want := range failureLines[:toolOutputMaxLines] {
		if !strings.Contains(plain, want) {
			t.Fatalf("failed viewport preview missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, failureLines[toolOutputMaxLines]) {
		t.Fatalf("collapsed failed tool should hide the fourth error line:\n%s", plain)
	}
	if !strings.Contains(plain, "1 more lines (click to expand)") {
		t.Fatalf("collapsed failed tool missing expansion hint:\n%s", plain)
	}
}

// TestViewportShortToolShowsHeaderAndFullBody verifies that a short tool block
// (≤ toolOutputMaxLines body rows) renders the renderCompactFrame header +
// full body inline, with NO click-to-expand (full content already visible).
func TestViewportShortToolShowsHeaderAndFullBody(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: "row 01\nrow 02", Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Ran echo") {
		t.Fatalf("expected short tool header, got %q", plain)
	}
	if !strings.Contains(plain, "row 01") || !strings.Contains(plain, "row 02") {
		t.Fatalf("short tool should show full body, got %q", plain)
	}
	if strings.Contains(plain, "… +") {
		t.Fatalf("short tool should not show truncation hint, got %q", plain)
	}
	// Short blocks are NOT clickable.
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("short tool block should not be toggleable")
	}
	if vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("short tool block body should not be toggleable")
	}
}

func TestViewportToggleExpandsAndCollapsesToolBlock(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	previewPlain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(previewPlain, "row 03") {
		t.Fatalf("preview should show first 3 lines, got %q", previewPlain)
	}
	if strings.Contains(previewPlain, "row 04") {
		t.Fatalf("preview should hide row 04, got %q", previewPlain)
	}
	if !strings.Contains(previewPlain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got %q", previewPlain)
	}

	// Click body row (row 1) — header is a static status indicator, not toggleable.
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected first click on body row to expand block")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, "row 13") {
		t.Fatalf("expanded tool block should show full body, got %q", expandedPlain)
	}
	if strings.Contains(expandedPlain, "more lines") {
		t.Fatalf("expanded tool block should not show truncation hint, got %q", expandedPlain)
	}

	if !vm.toggleAtScreenRow(expanded, 1) {
		t.Fatal("expected second click on body row to return to preview")
	}
	collapsed := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	collapsedPlain := stripANSI(strings.Join(collapsed.lines, "\n"))
	if !strings.Contains(collapsedPlain, "row 01") {
		t.Fatalf("preview after second click should show body rows, got %q", collapsedPlain)
	}
	if !strings.Contains(collapsedPlain, "more lines (click to expand)") {
		t.Fatalf("preview after second click should show truncation hint, got %q", collapsedPlain)
	}
}

func TestViewportClickInComposerAreaDoesNotToggle(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.vpHeight = 3
	r.vm.append(Frame{Kind: FrameTool, Title: "shell", Content: strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n"), Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	r.vpLastRender = renderViewport(&r.vm, 80, 3, 0, DiffThemeDark)

	if r.ViewportClickToggle(0, 3) {
		t.Fatal("expected click in composer area to be ignored")
	}
}

func TestViewportComposerRendersRosterBelowFooterOnlyForRunningSubagent(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})

	r.composerState = ComposerRenderState{
		Text:   "hello",
		Cursor: ptrInt(5),
		AgentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "primary", Kind: "primary", Label: "primary", Status: "running"},
		}},
	}
	block := r.buildComposerBlock(r.composerState, 80)
	plain := stripANSI(strings.Join(block.lines, "\n"))
	if strings.Contains(plain, "Live agents") {
		t.Fatalf("primary-only roster should stay hidden, got %q", plain)
	}

	r.composerState = ComposerRenderState{
		Text:   "hello",
		Cursor: ptrInt(5),
		AgentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "primary", Kind: "primary", Label: "primary", Status: "running"},
			{ID: "sub-1", Kind: "subagent", Label: "review", Status: "running", Title: "working"},
		}},
		RosterFocused: true,
	}
	block = r.buildComposerBlock(r.composerState, 80)
	plain = stripANSI(strings.Join(block.lines, "\n"))
	footerIdx := strings.Index(plain, "m")
	blankIdx := strings.Index(plain, "\n\n")
	// The cursor row (index 0, focused) is primary → "> primary" with hint.
	rosterIdx := strings.Index(plain, "> primary")
	if footerIdx < 0 || blankIdx < 0 || rosterIdx < 0 || !(footerIdx < blankIdx && blankIdx < rosterIdx) {
		t.Fatalf("expected footer before roster, got %q", plain)
	}
	if !strings.Contains(plain, "\n\n> primary") {
		t.Fatalf("expected blank separator directly before selected roster row, got %q", plain)
	}
	// The subagent row is named by what it is, with what it is working on
	// beside it; its uuid key stays out of the line.
	if !strings.Contains(plain, "  review  working") {
		t.Fatalf("expected named roster row for running subagent, got %q", plain)
	}
	if strings.Contains(plain, "sub-1") {
		t.Fatalf("roster line must not show the raw id, got %q", plain)
	}
}

func TestViewportComposerKeepsSingleSpacingAroundWorkingAndPendingQueue(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.RenderTransientStatus(transientSourceWorking, "Working (51s • esc to interrupt)")
	cursor := 0
	state := ComposerRenderState{
		Text:   "",
		Cursor: &cursor,
		PendingInput: ComposerPendingInputPreview{
			PendingSteers: []string{"需要先给出方案"},
		},
	}

	assertSpacing := func(t *testing.T, block composerBlock, composerLine func(string) bool) {
		t.Helper()
		plainLines := make([]string, len(block.lines))
		for i, line := range block.lines {
			plainLines[i] = stripANSI(line)
		}
		isBlank := func(line string) bool {
			return strings.TrimSpace(strings.ReplaceAll(line, "\x1b[K", "")) == ""
		}

		workingRow := -1
		queuedMessageRow := -1
		composerRow := -1
		for i, line := range plainLines {
			switch {
			case strings.Contains(line, "Working ("):
				workingRow = i
			case strings.Contains(line, "需要先给出方案"):
				queuedMessageRow = i
			case composerRow < 0 && composerLine(line):
				composerRow = i
			}
		}
		if workingRow < 1 || !isBlank(plainLines[workingRow-1]) {
			t.Fatalf("expected one blank boundary row before Working, got %#v", plainLines)
		}
		if workingRow != 1 {
			t.Fatalf("expected Working immediately after its single leading spacer, row=%d lines=%#v", workingRow, plainLines)
		}
		if queuedMessageRow < 0 || composerRow < 0 {
			t.Fatalf("missing pending message or composer row: %#v", plainLines)
		}
		// The queue block (message plus its recall hint) runs straight into the
		// composer: no blank row is allowed to open up between them.
		if queuedMessageRow > composerRow {
			t.Fatalf("expected pending message above composer, got %#v", plainLines)
		}
		for i := queuedMessageRow; i < composerRow; i++ {
			if isBlank(plainLines[i]) {
				t.Fatalf("expected no blank row between pending queue and composer, got %#v", plainLines)
			}
		}
	}

	t.Run("normal composer", func(t *testing.T) {
		block := r.buildComposerBlock(state, 80)
		assertSpacing(t, block, func(line string) bool {
			return strings.Contains(line, "──")
		})
	})

	t.Run("slash composer", func(t *testing.T) {
		slashCursor := len([]rune("/help"))
		slashState := state
		slashState.Text = "/help"
		slashState.Cursor = &slashCursor
		block := r.buildComposerBlock(slashState, 80)
		assertSpacing(t, block, func(line string) bool {
			return strings.HasPrefix(line, composerPromptMarker+"/help")
		})
	})
}

func TestViewportAppendPreservesManualScrollPosition(t *testing.T) {
	setForcedTermSize(80, 5)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	for i := 0; i < 12; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}
	r.vpScrollOffset = 2
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, 5, r.vpScrollOffset, DiffThemeDark)

	r.appendFrameViewportLocked(Frame{Kind: FrameStatus, Content: "new line"})

	if r.vpFollow {
		t.Fatal("manual scroll should remain unfollowed after append")
	}
	if r.vpScrollOffset != 2 {
		t.Fatalf("expected scroll offset to stay at 2, got %d", r.vpScrollOffset)
	}
}

func TestRenderBlockFullCacheInvalidatesOnFrameMutation(t *testing.T) {
	b := &viewBlock{
		id:          1,
		frame:       Frame{Kind: FrameStatus, Content: "alpha"},
		collapsible: true,
	}
	first := renderBlockFull(b, 80, DiffThemeDark, 0)
	// renderBlockFull detects content changes via the cache validity flag, not
	// by re-deriving a per-frame string signature (that O(content) signature
	// was the dominant cost when thousands of blocks are checked every repaint).
	// The contract is: every frame mutation must set cache.valid=false, exactly
	// as viewmodel.append/replaceOrAppendBlock and FinalizePendingTools do.
	b.frame.Content = "omega"
	b.cache.valid = false
	second := renderBlockFull(b, 80, DiffThemeDark, 0)

	if strings.Join(first, "\n") == strings.Join(second, "\n") {
		t.Fatalf("expected invalidated content change to refresh cache: %q", strings.Join(second, "\n"))
	}
	if !strings.Contains(strings.Join(second, "\n"), "omega") {
		t.Fatalf("expected refreshed content in second render, got %q", strings.Join(second, "\n"))
	}
	// A subsequent render with no mutation reuses the cache (no re-render).
	b.cache.valid = true // simulate "no change since last render"
	cached := renderBlockFull(b, 80, DiffThemeDark, 0)
	if strings.Join(cached, "\n") != strings.Join(second, "\n") {
		t.Fatalf("expected cached reuse when no mutation occurred")
	}
}

// TestFoldBlockMemoizes guards the fold cache: foldBlock runs for every block
// on every repaint, so for a session with thousands of blocks it must not
// re-derive the fold each frame. The cache must hit on identical inputs,
// invalidate on expand/width changes, and refresh when the underlying full
// lines change (gen bump).
func TestFoldBlockMemoizes(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"r01", "r02", "r03", "r04", "r05", "r06", "r07", "r08", "r09", "r10",
		"r11", "r12", "r13",
	}, "\n")
	b := vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	full := renderBlockFull(b, 80, DiffThemeDark, 0)

	lines1, hdr1 := foldBlock(b, full, 80, 0)
	if len(lines1) == 0 {
		t.Fatalf("expected folded output")
	}
	// Identical inputs: cache hit returns the SAME slice (no recompute).
	lines2, hdr2 := foldBlock(b, full, 80, 0)
	if hdr1 != hdr2 || strings.Join(lines1, "\n") != strings.Join(lines2, "\n") {
		t.Fatalf("fold cache should return cached result on identical inputs")
	}
	if len(lines1) > 0 && len(lines2) > 0 && &lines1[0] != &lines2[0] {
		t.Fatalf("fold cache hit should return the stored slice, not a recompute")
	}

	// Toggling expanded invalidates and changes the output.
	b.expanded = true
	lines3, _ := foldBlock(b, full, 80, 0)
	if strings.Join(lines2, "\n") == strings.Join(lines3, "\n") {
		t.Fatalf("expanding should change the folded output")
	}
	// Re-collapsing recomputes the collapsed view (matches the original).
	b.expanded = false
	lines4, _ := foldBlock(b, full, 80, 0)
	if strings.Join(lines1, "\n") != strings.Join(lines4, "\n") {
		t.Fatalf("re-collapsing should match the original collapsed output")
	}

	// A content change (valid=false -> renderBlockFull recompute -> gen bump)
	// invalidates the fold cache.
	b.frame.Content = body + "\nr14"
	b.cache.valid = false
	full2 := renderBlockFull(b, 80, DiffThemeDark, 0)
	lines5, _ := foldBlock(b, full2, 80, 0)
	if strings.Join(lines4, "\n") == strings.Join(lines5, "\n") {
		t.Fatalf("content change should refresh the fold")
	}
}

// TestWrapCardLineHugeLineCompletesFast is a regression guard for the TUI
// freeze: wrapCardLine used to call displayLineWidth (ANSI-strip regex +
// runewidth over the whole remaining suffix) inside its loop, making it O(n^2).
// A replayed block whose fold header carried a multi-KB summary pinned the
// renderer lock for seconds. The fixed wrapCardLine is O(n), so wrapping a
// 100KB line must finish near-instantly.
func TestWrapCardLineHugeLineCompletesFast(t *testing.T) {
	// 100KB single "word" (no spaces) wider than any terminal -> exercises the
	// no-break-point path, which previously re-scanned the whole suffix.
	huge := strings.Repeat("x", 100*1024)
	done := make(chan []string, 1)
	go func() { done <- wrapCardLine(huge, 80) }()
	select {
	case got := <-done:
		// Each wrapped line is at most ~80 visible columns.
		for _, l := range got {
			if displayLineWidth(l) > 80 {
				t.Fatalf("wrapped line exceeds maxWidth: %d", displayLineWidth(l))
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("wrapCardLine on 100KB line did not complete within 2s (O(n^2) regression?)")
	}
}

func BenchmarkWrapCardLineHuge(b *testing.B) {
	// 50KB line with occasional spaces -> exercises the break-point path.
	parts := make([]string, 500)
	for i := range parts {
		parts[i] = strings.Repeat("w", 100)
	}
	huge := strings.Join(parts, " ")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wrapCardLine(huge, 80)
	}
}

// TestViewportClickToolBodyRowToggles verifies that clicking ANY row in a tool
// block's preview area (not just the header) toggles expand/collapse, matching
// the "click preview area to expand" requirement.
func TestViewportClickToolBodyRowToggles(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	// Click on row 1 (first body row, NOT the header at row 0).
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected clicking body row 1 to toggle tool block")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, "row 13") {
		t.Fatalf("clicking body row should expand to full content, got:\n%s", expandedPlain)
	}

	// Click on a body row in expanded mode should collapse back to preview.
	if !vm.toggleAtScreenRow(expanded, 5) {
		t.Fatal("expected clicking body row 5 to toggle back to preview")
	}
	preview := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	previewPlain := stripANSI(strings.Join(preview.lines, "\n"))
	if !strings.Contains(previewPlain, "more lines (click to expand)") {
		t.Fatalf("clicking body row in expanded mode should return to preview, got:\n%s", previewPlain)
	}
}

// TestViewportClickTruncationHintToggles verifies that clicking the "… +N lines"
// hint row (which is a body row, not the header) toggles the block.
func TestViewportClickTruncationHintToggles(t *testing.T) {
	vm := viewModel{}
	lines := make([]string, toolOutputMaxLines+5)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i)
	}
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: strings.Join(lines, "\n"), Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	// The truncation hint is the row right after the 12 preview body lines.
	// Header at row 0, body rows 1..12, hint at row 13.
	hintRow := 1 + toolOutputMaxLines
	if hintRow >= len(vr.lines) {
		t.Fatalf("hint row %d out of range (only %d lines)", hintRow, len(vr.lines))
	}
	hintLine := stripANSI(vr.lines[hintRow])
	if !strings.Contains(hintLine, "more lines") {
		t.Fatalf("expected truncation hint at row %d, got %q", hintRow, hintLine)
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatal("expected clicking truncation hint to toggle tool block")
	}
}

// TestViewportThinkingPreviewShowsTwelveLines verifies that a finalized thinking
// block shows the "Thought" header + up to 12 body lines + truncation hint.
func TestViewportThinkingPreviewShowsTwelveLines(t *testing.T) {
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+5)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("thinking step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	if !strings.Contains(plain, "Thought") {
		t.Fatalf("expected Thought header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "thinking step 0") {
		t.Fatalf("preview should show first thinking line, got:\n%s", plain)
	}
	if !strings.Contains(plain, fmt.Sprintf("thinking step %d", toolOutputMaxLines-1)) {
		t.Fatalf("preview should show line %d, got:\n%s", toolOutputMaxLines-1, plain)
	}
	if strings.Contains(plain, fmt.Sprintf("thinking step %d", toolOutputMaxLines)) {
		t.Fatalf("preview should not show line %d, got:\n%s", toolOutputMaxLines, plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got:\n%s", plain)
	}
}

// TestViewportThinkingPreviewNoDoubleMarker verifies that the thinking preview
// does NOT show a double "▸" marker — the "▸ Thought" header replaces the
// "▸ " prefix baked into the first body line by thinkingDisplayLinesWithWidth.
func TestViewportThinkingPreviewNoDoubleMarker(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)

	// The header line is "▸ Thought". The first body line must NOT start
	// with "▸ " — it should be "  first thought".
	for _, line := range vr.lines {
		clean := stripANSI(line)
		if strings.HasPrefix(clean, "▸ ▸") {
			t.Fatalf("double ▸ marker detected in line: %q", clean)
		}
	}
	// Verify first body line starts with "  " not "▸ ".
	if len(vr.lines) < 2 {
		t.Fatalf("expected at least header + 1 body line, got %d lines", len(vr.lines))
	}
	firstBody := stripANSI(vr.lines[1])
	if !strings.HasPrefix(firstBody, "  first thought") {
		t.Fatalf("first body line should be '  first thought', got %q", firstBody)
	}
}

// TestViewportShortThinkingShowsHeaderAndFullBody verifies that a short
// finalized thinking block (≤ toolOutputMaxLines rows) renders a "Thought"
// header + full body inline, with NO click-to-expand.
func TestViewportShortThinkingShowsHeaderAndFullBody(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Thought") {
		t.Fatalf("expected short thinking 'Thought' header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "first thought") || !strings.Contains(plain, "second thought") {
		t.Fatalf("short thinking should show full body, got:\n%s", plain)
	}
	// First body line must not have double marker.
	if len(vr.lines) < 2 {
		t.Fatalf("expected at least header + 1 body line, got %d lines", len(vr.lines))
	}
	firstBody := stripANSI(vr.lines[1])
	if !strings.HasPrefix(firstBody, "  first thought") {
		t.Fatalf("first body line should be '  first thought', got %q", firstBody)
	}
	// Short blocks are NOT clickable.
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("short thinking block should not be toggleable")
	}
	if vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("short thinking block body should not be toggleable")
	}
}

// TestViewportClickThinkingBodyRowToggles verifies that clicking a body row of
// a finalized thinking block toggles expand/collapse.
func TestViewportClickThinkingBodyRowToggles(t *testing.T) {
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	// Click on row 1 (first body row, not header at row 0).
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected clicking body row to toggle thinking block")
	}
	expanded := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, fmt.Sprintf("step %d", toolOutputMaxLines+2)) {
		t.Fatalf("clicking body row should expand to show full thinking, got:\n%s", expandedPlain)
	}
}

// TestViewportStreamingThinkingShowsAllContent verifies that a non-final
// (still streaming) thinking block renders all content without a header, so
// live reasoning is fully visible during streaming.
func TestViewportStreamingThinkingShowsAllContent(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "partial reasoning line 1\npartial reasoning line 2", Final: false})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	if strings.Contains(plain, "Thought") {
		t.Fatalf("streaming thinking should not show 'Thought' header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "partial reasoning line 1") || !strings.Contains(plain, "partial reasoning line 2") {
		t.Fatalf("streaming thinking should show all content, got:\n%s", plain)
	}
	// Should not be clickable (no header).
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("streaming thinking should not be toggleable")
	}
}

// TestViewportThinkingCacheNotMutatedByFold verifies that foldBlock's
// normalization of the first thinking line does not corrupt the render cache.
func TestViewportThinkingCacheNotMutatedByFold(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	// First render — populates cache and normalizes the "▸ " prefix.
	first := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	firstPlain := stripANSI(strings.Join(first.lines, "\n"))

	// Second render — should produce the same output (cache was not mutated).
	second := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	secondPlain := stripANSI(strings.Join(second.lines, "\n"))

	if firstPlain != secondPlain {
		t.Fatalf("cache corrupted by foldBlock normalization:\nfirst:\n%s\nsecond:\n%s", firstPlain, secondPlain)
	}
}

// TestViewportThinkingHeaderShowsDuration verifies that a finalized thinking
// block with a non-zero Duration renders "Thought for 1m 10s" in the header,
// and that zero duration falls back to plain "Thought".
func TestViewportThinkingHeaderShowsDuration(t *testing.T) {
	// Long block (> 12 lines) → clickable header with duration.
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true, Duration: time.Minute + 10*time.Second})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Thought for 1m 10s") {
		t.Fatalf("expected 'Thought for 1m 10s' header, got:\n%s", plain)
	}

	// Short block (≤ 12 lines) → non-clickable header with duration.
	vm2 := viewModel{}
	vm2.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true, Duration: 42 * time.Second})
	vr2 := renderViewport(&vm2, 80, 20, 0, DiffThemeDark)
	plain2 := stripANSI(strings.Join(vr2.lines, "\n"))
	if !strings.Contains(plain2, "Thought for 42s") {
		t.Fatalf("expected 'Thought for 42s' header, got:\n%s", plain2)
	}

	// Zero duration → plain "Thought".
	vm3 := viewModel{}
	vm3.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})
	vr3 := renderViewport(&vm3, 80, 20, 0, DiffThemeDark)
	plain3 := stripANSI(strings.Join(vr3.lines, "\n"))
	if !strings.Contains(plain3, "Thought") || strings.Contains(plain3, "Thought for") {
		t.Fatalf("expected plain 'Thought' header for zero duration, got:\n%s", plain3)
	}
}

// TestViewportIsClickableRow verifies the hover-target predicate used by the
// paint loop to decide which rows to highlight.
func TestViewportIsClickableRow(t *testing.T) {
	// Long tool block: body rows are clickable, header is a static status indicator.
	vm := viewModel{}
	longBody := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: longBody, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	if vr.isClickableRow(0, &vm) {
		t.Fatal("long tool header row should not be clickable")
	}
	if !vr.isClickableRow(2, &vm) {
		t.Fatal("long tool body row should be clickable")
	}
	if !vr.isClickableRow(1+toolOutputMaxLines, &vm) {
		t.Fatal("long tool truncation hint row should be clickable")
	}
	// Row outside the block span → not clickable.
	if vr.isClickableRow(100, &vm) {
		t.Fatal("row outside any block should not be clickable")
	}

	// Short tool block: not clickable (full content shown inline, no header).
	vm2 := viewModel{}
	vm2.append(Frame{Kind: FrameTool, Title: "shell", Content: "row 01\nrow 02", Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	vr2 := renderViewport(&vm2, 80, 20, 0, DiffThemeDark)
	if vr2.isClickableRow(0, &vm2) {
		t.Fatal("short tool header row should not be clickable")
	}

	// Long thinking block: body rows are clickable, header is a static status indicator.
	vm3 := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm3.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})
	vr3 := renderViewport(&vm3, 80, 30, 0, DiffThemeDark)
	if vr3.isClickableRow(0, &vm3) {
		t.Fatal("long thinking header row should not be clickable")
	}
	if !vr3.isClickableRow(3, &vm3) {
		t.Fatal("long thinking body row should be clickable")
	}

	// Short thinking block: not clickable.
	vm4 := viewModel{}
	vm4.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})
	vr4 := renderViewport(&vm4, 80, 20, 0, DiffThemeDark)
	if vr4.isClickableRow(0, &vm4) {
		t.Fatal("short thinking header row should not be clickable")
	}

	// Streaming thinking: not clickable (no header).
	vm5 := viewModel{}
	vm5.append(Frame{Kind: FrameThinking, Content: "partial reasoning", Final: false})
	vr5 := renderViewport(&vm5, 80, 20, 0, DiffThemeDark)
	if vr5.isClickableRow(0, &vm5) {
		t.Fatal("streaming thinking row should not be clickable")
	}
}

// TestViewportHoverBackgroundReappliedAfterReset verifies that the hover
// background highlight survives \x1b[0m resets inside a lipgloss-rendered line.
// lipgloss emits \x1b[0m after each styled segment; without re-applying the
// background, only the first segment would be highlighted. It also pins the
// fill-to-the-edge contract: the highlight must reach the full width with
// explicitly painted spaces, because terminals without back-color-erase
// would stop an \x1b[K fill right after the text.
func TestViewportHoverBackgroundReappliedAfterReset(t *testing.T) {
	// Simulate a lipgloss-rendered tool header line: multiple styled segments
	// each terminated by \x1b[0m, exactly as lipgloss produces.
	line := "\x1b[1;93m•\x1b[0m \x1b[1;93mRan\x1b[0m echo\x1b[0m"

	hoverBgSeq := "\x1b[48;5;236m"
	const width = 80
	painted := applyHoverHighlight(line, width, hoverBgSeq)

	// The hover background must appear at the start.
	if !strings.HasPrefix(painted, hoverBgSeq) {
		t.Fatalf("hover background should prefix the line, got %q", painted)
	}
	// The hover background must be re-applied after each \x1b[0m reset.
	// The line has 3 \x1b[0m occurrences, so 3 re-applications.
	reapplyCount := strings.Count(painted, "\x1b[0m"+hoverBgSeq)
	if reapplyCount != 3 {
		t.Fatalf("expected 3 background re-applications after resets, got %d in:\n%q", reapplyCount, painted)
	}
	// The fill to the edge must be explicit pad spaces, not \x1b[K, so the
	// background survives terminals without back-color-erase.
	if strings.Contains(painted, "\x1b[K") {
		t.Fatalf("hover row must not rely on \\x1b[K for the edge fill:\n%q", painted)
	}
	plain := stripANSI(painted)
	if w := lipgloss.Width(painted); w != width {
		t.Fatalf("hover row spans %d columns, want the full %d (plain %q)", w, width, plain)
	}
	if padCount := strings.Count(plain, " "); padCount < width-lipgloss.Width(line) {
		t.Fatalf("expected %d pad spaces after the text, plain row %q", width-lipgloss.Width(line), plain)
	}
	// The final reset must be present.
	if !strings.HasSuffix(painted, "\x1b[0m") {
		t.Fatalf("expected final \\x1b[0m reset, got tail %q", painted[len(painted)-20:])
	}

	// Verify there is NO gap where the background is missing between segments.
	// Every space between segments should be preceded by a re-application.
	// "•\x1b[0m\x1b[48;5;236m " — the space after bullet has the background.
	if !strings.Contains(painted, "\x1b[0m"+hoverBgSeq+" \x1b[1;93mRan") {
		t.Fatalf("background not re-applied before 'Ran' segment:\n%q", painted)
	}
}

// TestHoverBackgroundSurvivesRowBackgroundOps is the hover half of the same
// defect: the hover background must be re-asserted after every sequence that
// takes the background away — not only after a full reset. A clickable row that
// carries a card background (bg238) or an inline chip (bg27) otherwise loses the
// hover fill at that boundary, exactly where the selection used to lose its own
// highlight.
func TestHoverBackgroundSurvivesRowBackgroundOps(t *testing.T) {
	forceColorProfile(t)
	const (
		hoverBgSeq = "\x1b[48;5;236m"
		cardBg     = "\x1b[38;5;252;48;5;238m"
		width      = 40
	)
	line := cardBg + "ab" + "\x1b[38;5;203m" + "cd" + renderComposerImagePlaceholder(0) + " tail\x1b[0m"
	painted := applyHoverHighlight(line, width, hoverBgSeq)
	if strings.Contains(painted, "\x1b[K") {
		t.Fatalf("hover row must not rely on \\x1b[K for the edge fill:\n%q", painted)
	}
	cells := rowCellBackgrounds(painted)
	if len(cells) != width {
		t.Fatalf("hover row spans %d cells, want the full %d: %q", len(cells), width, painted)
	}
	for i, bg := range cells {
		if bg != hoverBgSeq {
			t.Fatalf("cell %d lost the hover background to %q: %q", i, bg, painted)
		}
	}
}

// TestViewportScrollClearsHover verifies that scrolling clears the hover row
// so a stale highlight doesn't land on the wrong content after the viewport
// shifts.
func TestViewportScrollClearsHover(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	// Manually set vpLastRender (paintViewportLocked returns early when
	// composerSuppressed is true, so we seed the render cache directly).
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)
	r.vpScrollOffset = 0
	r.vpFollow = false

	// Simulate a hover on row 2.
	r.vpHoverRow = 2

	// Scroll up by 3 rows.
	r.ViewportScroll(-3)

	if r.vpHoverRow != -1 {
		t.Fatalf("expected hover row cleared to -1 after scroll, got %d", r.vpHoverRow)
	}
}

// TestViewportDragPastTopEdgeAutoScrolls verifies that when a drag-selection is
// pinned at the top body row, autoScrollStepLocked scrolls the transcript up one
// row and extends the selection end into the newly-revealed row — the core of
// the "drag to the top edge to keep selecting off-screen content" fix.
func TestViewportDragPastTopEdgeAutoScrolls(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true // paintViewportLocked early-returns; seed render manually

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	const bodyHeight = 10
	r.vpBodyHeight = bodyHeight
	r.vpHeight = bodyHeight
	// Start scrolled part-way down so there is content above the window to scroll into.
	r.vpScrollOffset = 5
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, 5, DiffThemeDark)

	// Simulate an in-progress drag whose end is pinned at the top body row.
	r.selectStartRow = r.vpLastRender.firstRow + 4 // an absolute row inside the window
	r.selectStartCol = 0
	r.selectEndRow = r.vpLastRender.firstRow // top of the window
	r.selectEndCol = 3
	r.selectDidDrag = true
	r.autoScrollCol = 3

	beforeOffset := r.vpScrollOffset
	r.autoScrollStepLocked(-1)

	if r.vpScrollOffset != beforeOffset-1 {
		t.Fatalf("expected scroll offset to decrease by 1 (from %d), got %d", beforeOffset, r.vpScrollOffset)
	}
	// Refresh the render at the new offset (paint was suppressed) and confirm the
	// selection end now pins to the newly-exposed top row.
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, r.vpScrollOffset, DiffThemeDark)
	if r.selectEndRow != r.vpScrollOffset {
		t.Fatalf("expected selection end pinned to new top row %d, got %d", r.vpScrollOffset, r.selectEndRow)
	}
}

// TestViewportSelectionExtractsOffScreenRows verifies that after auto-scrolling,
// the extracted selection text includes rows that are no longer in the visible
// window — extraction reads the full transcript (allLines), not just vr.lines.
func TestViewportSelectionExtractsOffScreenRows(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	const bodyHeight = 5
	r.vpBodyHeight = bodyHeight
	r.vpHeight = bodyHeight
	r.vpScrollOffset = 20
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, 20, DiffThemeDark)

	// Select an absolute row range that spans well above the current window,
	// which starts at row 20. The first block starts at row 0 and each later
	// block carries a leading blank separator, so "line NN" lands at absolute
	// row 2*NN. Rows 2..22 therefore cover line 01..line 11, all off-screen.
	r.selectStartRow = 2
	r.selectStartCol = 0
	r.selectEndRow = 22
	r.selectEndCol = -1
	r.selectDidDrag = true

	text := r.extractSelectedTextLocked()
	// Off-screen early rows must be present (proves allLines, not the visible slice).
	for _, want := range []string{"line 01", "line 05", "line 11"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected extracted text to contain off-screen %q, got:\n%s", want, text)
		}
	}
}

// An ownerless error belongs to the conversation's transcript.
//
// It used to be mirrored into whichever subagent view happened to be open, so a
// conversation whose turn failed painted its error under a subagent's own
// "subagent failed" and "Worked for" lines, in a view about a different run.
// The owner's 2026-11-17 ruling that the views are independent revises that
// contract: a view holds only the frames that name it, so a subagent's own error
// still lands in its view by AgentID while the conversation's stays in the
// conversation.
func TestViewportTerminalErrorStaysOutOfSubagentView(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "task-explore-1"
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "example_tool",
		Content: "subagent tool output",
		Summary: "ran example tool",
		AgentID: agentID,
		Final:   true,
	})
	r.SetActiveView(agentID)
	out.Reset()

	r.PrintError(fmt.Errorf("context_length_exceeded: input too large"))

	if len(r.vm.blocks) != 1 || r.vm.blocks[0].frame.Kind != FrameError {
		t.Fatalf("primary transcript error = %#v", r.vm.blocks)
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 {
		t.Fatalf("the conversation's error was mirrored into the subagent's view: %#v", vm)
	}
	if painted := stripAllANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n")); strings.Contains(painted, "context_length_exceeded") {
		t.Fatalf("the subagent's viewport painted the conversation's error:\n%s", painted)
	}
}

// The mirrored error used to land after a subagent's closing "Worked for" line,
// which is what the owner's screenshot showed. With ownerless errors confined to
// the conversation, that view keeps only its own frames — and the conversation
// still puts its error ahead of its own turn-final status, the position a reader
// of a failed turn expects.
func TestOwnerlessErrorAfterSubagentWorkedLineStaysInPrimary(t *testing.T) {
	const agentID = "task-explore-2"
	r := NewRenderer(nil, nil)
	r.viewportMode = true

	r.RenderFrame(Frame{Kind: FrameTool, StepID: "sub-call", AgentID: agentID, Title: "shell", Final: true,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", AgentID: agentID}})
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 42m 49s", AgentID: agentID, Final: true})
	// The conversation's own turn closes behind the subagent that outlived it.
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1s", Final: true})

	r.SetActiveView(agentID)
	subBefore := len(r.perAgentVM[agentID].blocks)
	r.RenderFrame(Frame{Kind: FrameError, Title: "error", Content: "token-plan.maas: no such host", Final: true})

	if after := len(r.perAgentVM[agentID].blocks); after != subBefore {
		t.Fatalf("the conversation's error was appended to the subagent's view (%d -> %d blocks)", subBefore, after)
	}
	tail := r.perAgentVM[agentID].blocks[subBefore-1].frame
	if tail.Title != "Worked for 42m 49s" {
		t.Fatalf("the subagent's view no longer ends on its own worked line: %#v", tail)
	}

	blocks := r.vm.blocks
	if len(blocks) != 2 {
		t.Fatalf("primary transcript = %#v, want the turn's status and the error", blocks)
	}
	if blocks[0].frame.Kind != FrameError || blocks[1].frame.Title != "Worked for 1s" {
		t.Fatalf("the conversation's error must stay ahead of its turn-final status: %#v", blocks)
	}
}

// TestSetActiveViewShowsSubagentToolFramesByRosterKey guards the roster-Enter
// behaviour end to end. Subagent tool frames carry AgentID = the roster key
// (task_id); appendFrameViewportLocked routes them to perAgentVM[key], and
// pressing Enter on the roster row calls SetActiveView(key), which must paint
// that per-agent transcript. If the routing key and the roster key ever drift
// apart (the nested-subagent bug), the switched view is empty and Enter appears
// to "do nothing".
func TestSetActiveViewShowsSubagentToolFramesByRosterKey(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-explore-1"

	// Primary-view frame and a subagent-tagged tool frame arrive interleaved.
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "primary answer"})
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "example_tool",
		Content: "subagent tool output",
		Summary: "ran example tool",
		ToolMeta: tool.ToolMeta{
			ToolName: "example_tool",
			Status:   "completed",
			Input:    map[string]any{"query": "subagent example"},
		},
		AgentID: rosterKey,
	})

	// The subagent tool frame must NOT be on the primary transcript.
	if got := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n")); strings.Contains(got, "subagent tool output") {
		t.Fatalf("subagent tool frame leaked onto primary view:\n%s", got)
	}
	// It must live on the per-agent VM keyed by the roster key.
	vm, ok := r.perAgentVM[rosterKey]
	if !ok || vm == nil {
		t.Fatalf("expected per-agent VM for roster key %q, got %v", rosterKey, r.perAgentVM)
	}

	// Enter on the roster row switches the active view to the roster key.
	r.SetActiveView(rosterKey)
	if r.ActiveView() != rosterKey {
		t.Fatalf("active view=%q want %q", r.ActiveView(), rosterKey)
	}
	painted := stripANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "example_tool") || !strings.Contains(painted, "subagent tool output") {
		t.Fatalf("switched subagent view should show its tool frame, got:\n%s", painted)
	}
}

func TestRendererBrowseStateRoundTripsPrimaryAndSubagentViews(t *testing.T) {
	build := func() *Renderer {
		r := NewRenderer(io.Discard, io.Discard)
		r.viewportMode = true
		r.composerSuppressed = true
		for i := 0; i < 50; i++ {
			r.vm.append(Frame{Kind: FrameMemoryCompact, Title: fmt.Sprintf("primary-%d", i), Content: "line\nline\nline\nline", Final: true})
		}
		agentVM := r.ensurePerAgentVM("agent-1")
		for i := 0; i < 50; i++ {
			agentVM.append(Frame{Kind: FrameTool, AgentID: "agent-1", StepID: fmt.Sprintf("tool-%d", i), Content: "line\nline\nline\nline", Final: true})
		}
		return r
	}

	live := build()
	live.vm.blocks[10].expanded = true
	live.perAgentVM["agent-1"].blocks[11].expanded = true
	live.viewBrowseState = map[string]viewportBrowseState{
		"": {ScrollOffset: 7, Follow: false, NewMessages: 2},
	}
	live.activeView = "agent-1"
	live.vpScrollOffset = 9
	live.vpFollow = false
	live.vpNewMessages = 3
	snapshot := live.SnapshotBrowseState()

	replayed := build()
	replayed.RestoreBrowseState(snapshot)
	if replayed.ActiveView() != "agent-1" {
		t.Fatalf("active view = %q, want agent-1", replayed.ActiveView())
	}
	if replayed.vpFollow || replayed.vpNewMessages != 3 {
		t.Fatalf("agent browse state = follow %v unseen %d", replayed.vpFollow, replayed.vpNewMessages)
	}
	if !replayed.perAgentVM["agent-1"].blocks[11].expanded {
		t.Fatal("subagent fold state was not restored")
	}
	replayed.SetActiveView("")
	if replayed.vpFollow || replayed.vpNewMessages != 2 {
		t.Fatalf("primary browse state = follow %v unseen %d", replayed.vpFollow, replayed.vpNewMessages)
	}
	if !replayed.vm.blocks[10].expanded {
		t.Fatal("primary fold state was not restored")
	}
}

func TestViewportToolFallbackOmitsSummaryForUnknownTool(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "unknown_tool",
		Content: strings.Join([]string{"row 01", "row 02", "row 03", "row 04", "row 05"}, "\n"),
		Summary: "running unknown_tool",
		Final:   true,
	})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "unknown_tool") {
		t.Fatalf("expected tool title fallback, got:\n%s", plain)
	}
	if strings.Contains(plain, "running unknown_tool") {
		t.Fatalf("tool fallback must not leak full summary into header:\n%s", plain)
	}
	if !strings.Contains(plain, "row 01") {
		t.Fatalf("expected tool body to remain visible, got:\n%s", plain)
	}
}

// TestViewportFoldHeaderWrapsAndDoesNotDuplicate guards against three
// regressions in the viewport fold path for long mixed-language tool summaries:
//  1. The fold header must be wrapped to the viewport width (no overflow that
//     triggers terminal autowrap).
//  2. Continuation lines must respect contentRightMargin (no flush-right text).
//  3. The body must not contain header continuation lines (no duplicate text).
func TestViewportFoldHeaderWrapsAndDoesNotDuplicate(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	longBody := ""
	for i := 0; i < 300; i++ {
		longBody += fmt.Sprintf("line %03d\n", i)
	}
	const headerText = "完成工具调用后继续检查这个没有空格的中文摘要以确保软换行正确工作 duplicate-marker 后续内容"

	var vm viewModel
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Summary: "ran " + headerText + " exit 0",
		Content: longBody,
		Final:   true,
	})

	contentWidth := 80 - viewportRightPadding
	vr := renderViewport(&vm, contentWidth, 40, 1<<30, DiffThemeDark)

	// Use contentWidth directly for the max allowed width, as the body
	// rendering (formatToolOutputBlock) wraps to termWidth - contentRightMargin,
	// and contentWidth = forcedTermWidth - viewportRightPadding. The extra
	// viewportRightPadding (2) is free space; body lines may use it.
	maxAllowed := contentWidth
	markerCount := 0
	for i, line := range vr.lines {
		plain := stripANSI(line)
		// 1+2: no line may exceed the right margin. This must use terminal
		// display cells because UTF-8 byte length overcounts Chinese text.
		if lineWidth := displayLineWidth(line); lineWidth > maxAllowed {
			t.Fatalf("line %d exceeds right margin: width=%d max=%d: %q",
				i, lineWidth, maxAllowed, plain)
		}
		// 3: duplicate-marker belongs to a continuation header line and must
		// appear only once; a second copy means it leaked into the body.
		if strings.Contains(plain, "duplicate-marker") {
			markerCount++
		}
	}
	if markerCount != 1 {
		t.Fatalf("header marker appeared %d times, expected 1:\n%s",
			markerCount, stripANSI(strings.Join(vr.lines, "\n")))
	}

	plain := stripANSI(strings.Join(vr.lines, "\n"))
	flattened := strings.ReplaceAll(plain, "\n  │ ", "")
	flattened = strings.ReplaceAll(flattened, "\n", "")
	headerWithoutSpaces := strings.ReplaceAll(headerText, " ", "")
	if !strings.Contains(strings.ReplaceAll(flattened, " ", ""), headerWithoutSpaces) {
		t.Fatalf("folded header lost or changed mixed-language content:\n%s", plain)
	}
	// Sanity: the actual tool output must be present.
	if !strings.Contains(plain, "line 000") {
		t.Fatalf("folded body should show first output row, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines") {
		t.Fatalf("folded body should show truncation hint, got:\n%s", plain)
	}
}

// TestViewportStripsTerminalBells ensures that raw BEL (0x07) bytes in model or
// tool output are not emitted to the terminal. Terminal.app shows a bell icon on
// the tab and plays the alert sound when it receives a BEL, which must not
// happen while a turn is still streaming.
func TestViewportStripsTerminalBells(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameAssistant, Content: "hello\x07world", Final: true})
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: "beep\x07boop", Summary: "ran echo", Final: true})

	vr := renderViewport(&vm, 80, 24, 1<<30, DiffThemeDark)
	for i, line := range vr.lines {
		if strings.Contains(line, "\x07") {
			t.Fatalf("rendered line %d still contains BEL: %q", i, line)
		}
	}
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "helloworld") {
		t.Fatalf("expected BEL-stripped assistant text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "beepboop") {
		t.Fatalf("expected BEL-stripped tool output, got:\n%s", plain)
	}
}

func TestViewportRunningShellShowsNewestLiveOutput(t *testing.T) {
	var output strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&output, "live line %02d\n", i)
	}
	vm := viewModel{}
	vm.append(Frame{
		Kind:            FrameTool,
		Title:           "shell",
		Content:         output.String(),
		StepID:          "shell-live",
		Summary:         "running tests",
		ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: "running"},
		StreamingOutput: true,
	})

	vr := renderViewport(&vm, 80, 40, 1<<30, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "live line 20") {
		t.Fatalf("live shell preview did not follow newest output:\n%s", plain)
	}
	if strings.Contains(plain, "live line 01") {
		t.Fatalf("collapsed live shell preview should show the output tail:\n%s", plain)
	}
	if !strings.Contains(plain, "earlier lines") {
		t.Fatalf("live shell preview should explain omitted earlier lines:\n%s", plain)
	}
}

// TestViewportPendingToolWrappedHeaderIsNotItsOwnOutput pins a running (or
// approval-parked) command whose header wraps onto many rows and that has no
// output yet. The fold used to take every row past the first as the body, so
// the header's own continuations were folded under a rebuilt header and
// repeated below it as an unstyled "output" preview in the terminal's
// foreground, under bare spaces where the header above had its "│" rule.
func TestViewportPendingToolWrappedHeaderIsNotItsOwnOutput(t *testing.T) {
	forceColorProfile(t)
	command := longShellCommand + " && echo fold-dup-marker && " + longShellCommand + " && " + longShellCommand
	cases := []struct {
		name      string
		status    string
		streaming bool
	}{
		{"running", "running", false},
		{"running streaming", "running", true},
		{"awaiting approval", "awaiting approval", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := viewModel{}
			vm.append(Frame{
				Kind:            FrameTool,
				Title:           "shell",
				StepID:          "shell-pending",
				ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: tc.status, Input: map[string]any{"command": command}},
				StreamingOutput: tc.streaming,
			})

			vr := renderViewport(&vm, 100, 40, 1<<30, DiffThemeDark)
			plain := stripANSI(strings.Join(vr.lines, "\n"))
			if n := strings.Count(plain, "fold-dup-marker"); n != 1 {
				t.Fatalf("header text appeared %d times, expected once:\n%s", n, plain)
			}
			if strings.Contains(plain, "more lines") || strings.Contains(plain, "earlier lines") {
				t.Fatalf("a card with no output must not fold:\n%s", plain)
			}
			if len(vr.lines) < 5 {
				t.Fatalf("expected the header to wrap onto at least 5 rows, got %d:\n%s", len(vr.lines), plain)
			}
			for i, row := range vr.lines {
				if i > 0 && !strings.HasPrefix(stripANSI(row), "  │ ") {
					t.Fatalf("header continuation row %d lost its rule: %q", i, row)
				}
				if !opensSGRBeforeVisibleText(row) {
					t.Fatalf("row %d is drawn in the terminal's own foreground: %q", i, row)
				}
			}
		})
	}
}

// TestViewportRunningToolHeaderRuleDoesNotChangeWithOutputLength pins that a
// running command's wrapped header keeps its "│" rule whether its live output
// fits inline or is folded behind the newest rows: the full and folded paths
// used to wrap under different gutters, so the rule appeared mid-run.
func TestViewportRunningToolHeaderRuleDoesNotChangeWithOutputLength(t *testing.T) {
	for _, outputLines := range []int{2, liveToolOutputMaxLines + 5} {
		var output strings.Builder
		for i := 1; i <= outputLines; i++ {
			fmt.Fprintf(&output, "live line %02d\n", i)
		}
		vm := viewModel{}
		vm.append(Frame{
			Kind:            FrameTool,
			Title:           "shell",
			Content:         output.String(),
			StepID:          "shell-live",
			ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: "running", Input: map[string]any{"command": longShellCommand}},
			StreamingOutput: true,
		})

		vr := renderViewport(&vm, 100, 40, 1<<30, DiffThemeDark)
		var continuations int
		for _, row := range vr.lines[1:] {
			plain := stripANSI(row)
			if strings.Contains(plain, "live line") || strings.Contains(plain, "earlier lines") {
				break
			}
			if !strings.HasPrefix(plain, "  │ ") {
				t.Fatalf("%d output lines: header continuation lost its rule: %q\n%s",
					outputLines, plain, stripANSI(strings.Join(vr.lines, "\n")))
			}
			continuations++
		}
		if continuations == 0 {
			t.Fatalf("%d output lines: expected the header to wrap:\n%s",
				outputLines, stripANSI(strings.Join(vr.lines, "\n")))
		}
	}
}

// memoryCitationCardFrame builds a settled citation card from the same step
// event shape the runtime completes the call with: the fixed sentence as the
// body content, the structured output the card facts read.
func memoryCitationCardFrame(entries ...tool.CardFactsCitationEntry) Frame {
	output := map[string]any{"recorded": len(entries)}
	if len(entries) > 0 {
		citations := make([]map[string]any, 0, len(entries))
		for _, entry := range entries {
			citations = append(citations, map[string]any{
				"path": entry.Path, "line_start": entry.LineStart, "line_end": entry.LineEnd, "note": entry.Note,
			})
		}
		output["citations"] = citations
	}
	evt := tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "step-citation",
		ToolName: tool.MemoryCitationToolName,
		Output:   output,
	}
	facts, ok := tool.ParseCardFacts(tool.CardFactsJSON(evt))
	if !ok {
		panic("citation card facts do not parse")
	}
	summary := strings.TrimSpace(tool.SummarizeToolStep(evt))
	return Frame{
		Kind: FrameTool, Title: tool.MemoryCitationToolName, Summary: summary,
		ToolMeta: tool.BuildToolMeta(evt), Facts: &facts, Final: true,
		Content: fmt.Sprintf("Recorded %d memory citation(s).", len(entries)),
	}
}

// renderCitationCard renders one card the way the viewport does.
func renderCitationCard(f Frame) string {
	return stripANSI(strings.Join(renderFrameLines(f, 100, DiffThemeDark, 0), "\n"))
}

// TestMemoryCitationCardIsHeadOnly pins the citation card as header-only
// (tool.ToolStepHeadOnly): the head names what memory was used, and no body —
// neither citation rows, nor "(no output)", nor an error — is drawn under it.
func TestMemoryCitationCardIsHeadOnly(t *testing.T) {
	frame := memoryCitationCardFrame(
		tool.CardFactsCitationEntry{Path: "MEMORY.md", LineStart: 10, LineEnd: 12, Note: "root cause"},
		tool.CardFactsCitationEntry{Path: "memory_summary.md", LineStart: 14, LineEnd: 14, Note: ""},
	)
	emptyContent := frame
	emptyContent.Content = ""
	failed := frame
	failedFacts := *frame.Facts
	failedFacts.Status = "failed"
	failed.Facts = &failedFacts
	failed.ToolMeta.Status = "failed"
	failed.Content = "**error** (report_memory_citations)\n\nfailed to write"

	for name, f := range map[string]Frame{"rows body": frame, "empty content": emptyContent, "failed": failed} {
		text := renderCitationCard(f)
		if !strings.Contains(text, tool.MemoryCitationCardAction) {
			t.Fatalf("%s: head missing the fixed action: %q", name, text)
		}
		for _, leaked := range []string{
			"(no output)", "└", "lines 10-12 — root cause", "memory_summary.md", "Recorded 2 memory citation(s).", "failed to write", "**error**",
		} {
			if strings.Contains(text, leaked) {
				t.Fatalf("%s: body %q leaked under a head-only citation card:\n%s", name, leaked, text)
			}
		}
	}
	text := renderCitationCard(frame)
	for _, banned := range []string{
		tool.MemoryCitationToolName, "entries", "line_start", "line_end", "rollout_ids", "recorded",
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("rendered card leaks %q:\n%s", banned, text)
		}
	}
}

// TestMemoryCitationCardReplayDrawsSameCard pins replay: a card rebuilt from
// the persisted facts document draws byte for byte what the live card drew,
// and the visible step keeps its own block between thinking and the answer —
// the tool is never coalesced into a hidden step.
func TestMemoryCitationCardReplayDrawsSameCard(t *testing.T) {
	live := memoryCitationCardFrame(
		tool.CardFactsCitationEntry{Path: "MEMORY.md", LineStart: 10, LineEnd: 12, Note: "root cause"},
	)
	replayed := live
	// A replayed row carries the same facts document the live card carried —
	// CardFactsJSON round-trips through ParseCardFacts — so the same document
	// must draw the same words.
	parsed, ok := tool.ParseCardFacts(tool.CardFactsJSON(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "step-citation",
		ToolName: tool.MemoryCitationToolName,
		Output: map[string]any{"recorded": 1, "citations": []map[string]any{{
			"path": "MEMORY.md", "line_start": 10, "line_end": 12, "note": "root cause",
		}}},
	}))
	if !ok {
		t.Fatal("replay facts do not parse")
	}
	replayed.Facts = &parsed
	if got, want := renderCitationCard(replayed), renderCitationCard(live); got != want {
		t.Fatalf("replay card differs from the live card:\nlive:    %q\nreplay:  %q", want, got)
	}

	// The visible step separates thinking blocks: a thinking frame and the
	// citation card stay their own blocks — no hidden-step coalescing for
	// this tool.
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.RenderFrame(Frame{Kind: FrameThinking, StepID: "t1", Content: "thinking out loud", Final: true})
	renderer.RenderFrame(live)
	blocks := 0
	sawThinking, sawCitation := false, false
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameThinking {
			sawThinking = true
			blocks++
		}
		if block.frame.Kind == FrameTool && tool.IsMemoryCitationTool(block.frame.Title) {
			sawCitation = true
			blocks++
		}
	}
	if blocks != 2 || !sawThinking || !sawCitation {
		t.Fatalf("thinking and the citation card must stay two blocks: %d blocks (thinking=%v citation=%v)", blocks, sawThinking, sawCitation)
	}
}
