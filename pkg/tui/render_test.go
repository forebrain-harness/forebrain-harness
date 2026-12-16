package tui

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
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
	for _, glyph := range []rune{'◆', '│', '❯', '●', '○', '─', '↑', '↓', '·', '…', '☆', '♥', '°', '→', '“', '±'} {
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
