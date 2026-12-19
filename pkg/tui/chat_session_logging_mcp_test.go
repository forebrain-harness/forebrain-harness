package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// readEvents decodes every record the TUI wrote for one home, oldest file
// first: the event log is the only place a TUI's logs live now (plan 285).
func readEvents(t *testing.T, home string) []map[string]any {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, "logs", "*", "tui-*.jsonl"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	var records []map[string]any
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("line is not JSON: %v\n%s", err, line)
			}
			records = append(records, rec)
		}
	}
	return records
}

// eventsWithMsg is every record of one home whose msg is exactly msg.
func eventsWithMsg(t *testing.T, home, msg string) []map[string]any {
	t.Helper()
	var matched []map[string]any
	for _, rec := range readEvents(t, home) {
		if rec["msg"] == msg {
			matched = append(matched, rec)
		}
	}
	return matched
}

// A WARN record keeps its level: the old sink routed everything from Warn up
// into error.log, so a warning read as an error there and its level was
// whatever the file name implied (plans/285 §3).
func TestRedirectProcessLoggingKeepsTheRecordLevel(t *testing.T) {
	home := t.TempDir()
	restore := RedirectProcessLoggingForTUI(home)
	slog.Debug("debug message")
	slog.Info("info message")
	slog.Warn("warn message")
	slog.Error("error message")
	restore()

	for level, msg := range map[string]string{
		"DEBUG": "debug message",
		"INFO":  "info message",
		"WARN":  "warn message",
		"ERROR": "error message",
	} {
		got := eventsWithMsg(t, home, msg)
		if len(got) != 1 {
			t.Fatalf("%s: records = %v, want exactly one", msg, got)
		}
		if got[0]["lvl"] != level {
			t.Fatalf("%s: lvl = %v, want %s", msg, got[0]["lvl"], level)
		}
		if got[0]["kind"] != "log" {
			t.Fatalf("%s: kind = %v, want log", msg, got[0]["kind"])
		}
	}
}

// A standard library line is one INFO record tagged via=stdlog — never a second
// copy, and never an ERROR because of a word it happens to contain.
func TestStdLogLinesBecomeOneInfoRecord(t *testing.T) {
	home := t.TempDir()
	restore := RedirectProcessLoggingForTUI(home)
	log.Printf("x failed")
	restore()

	got := eventsWithMsg(t, home, "x failed")
	if len(got) != 1 {
		t.Fatalf("records = %v, want exactly one", got)
	}
	rec := got[0]
	if rec["lvl"] != "INFO" || rec["kind"] != "log" {
		t.Fatalf("record = %v, want INFO/log", rec)
	}
	attrs, _ := rec["attrs"].(map[string]any)
	if attrs["via"] != "stdlog" {
		t.Fatalf("attrs = %v, want via=stdlog", rec["attrs"])
	}
	for _, other := range readEvents(t, home) {
		if other["lvl"] == "ERROR" {
			t.Fatalf("a standard library line must not also be an ERROR record: %v", other)
		}
	}
}

// The descriptor-level stderr keeps going to a file of this process's own: a
// crash's output cannot be made into a record, so it stays raw text in the day
// directory beside the records (plans/285 non-functional: robustness).
func TestRedirectProcessLoggingKeepsRawStderr(t *testing.T) {
	home := t.TempDir()
	origAttach := attachStderr
	t.Cleanup(func() { attachStderr = origAttach })
	var attached string
	attachStderr = func(path string) func() {
		attached = path
		return func() {}
	}
	restore := RedirectProcessLoggingForTUI(home)
	restore()

	if attached == "" {
		t.Fatal("the process stderr must be attached to a file")
	}
	if dir := filepath.Dir(attached); dir != filepath.Join(home, "logs", time.Now().Format("2006-01-02")) {
		t.Fatalf("stderr file = %q, want it in the day directory the records use", attached)
	}
	base := filepath.Base(attached)
	if !strings.HasPrefix(base, "stderr-tui-") || !strings.HasSuffix(base, ".log") {
		t.Fatalf("stderr file = %q, want stderr-tui-<host>-<pid>-<proc>.log", base)
	}
}

// An unusable home turns logging off instead of failing the launch, and a
// directory that cannot be created is the same case.
func TestRedirectProcessLoggingFallsBackToDiscard(t *testing.T) {
	discardRestore := RedirectProcessLoggingForTUI("")
	log.Print("discarded")
	discardRestore()

	t.Run("mkdir failed", func(t *testing.T) {
		origMkdirAll := mkdirAll
		t.Cleanup(func() { mkdirAll = origMkdirAll })
		mkdirAll = func(string, os.FileMode) error { return errors.New("mkdir failed") }
		restore := RedirectProcessLoggingForTUI(" " + t.TempDir() + " ")
		restore()
	})
}

// installTUIEventLog points the process's event log at one test's home, the
// way the TUI's launch does, so a turn's records land somewhere readable.
func installTUIEventLog(t *testing.T, home string) {
	t.Helper()
	prev := telemetry.DefaultEventLog()
	eventLog := telemetry.OpenEventLog(home, "tui")
	telemetry.SetDefaultEventLog(eventLog)
	t.Cleanup(func() {
		telemetry.SetDefaultEventLog(prev)
		_ = eventLog.Close()
	})
}

// A turn that succeeds writes one "turn completed" record and no "turn
// failed": the pair this replaces wrote the same sentence twice, once at Info
// and once at Debug (plans/285 §2).
func TestSuccessfulTurnRecordsOneCompleted(t *testing.T) {
	s := newCharacterizationSession(t, scriptedLLM{text: "hello there"})
	installTUIEventLog(t, s.Env.Root)
	const sessionID = "one-completed"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sessionID, sessionID); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID, UserText: "hi",
	}); err != nil {
		t.Fatalf("DispatchSurfaceTurn: %v", err)
	}

	if got := eventsWithMsg(t, s.Env.Root, "turn started"); len(got) != 1 {
		t.Fatalf("turn started = %v, want exactly one", got)
	}
	completed := eventsWithMsg(t, s.Env.Root, "turn completed")
	if len(completed) != 1 {
		t.Fatalf("turn completed = %v, want exactly one", completed)
	}
	if completed[0]["kind"] != "turn" || completed[0]["lvl"] != "INFO" {
		t.Fatalf("record = %v, want an INFO turn record", completed[0])
	}
	if completed[0]["session"] != sessionID {
		t.Fatalf("session = %v, want %q", completed[0]["session"], sessionID)
	}
	if got := eventsWithMsg(t, s.Env.Root, "turn failed"); len(got) != 0 {
		t.Fatalf("a successful turn wrote a failure record: %v", got)
	}
}

// A turn the provider fails writes one "turn failed" record, at ERROR, with
// the error's own text — again one, where the pair this replaces wrote two.
func TestFailedTurnRecordsOneFailure(t *testing.T) {
	s := newCharacterizationSession(t, erroringStreamingLLM{err: errors.New("connection reset by peer")})
	installTUIEventLog(t, s.Env.Root)
	const sessionID = "one-failed"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sessionID, sessionID); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID, UserText: "look something up",
	}); err == nil {
		t.Fatal("a provider failure must reach the caller")
	}

	failed := eventsWithMsg(t, s.Env.Root, "turn failed")
	if len(failed) != 1 {
		t.Fatalf("turn failed = %v, want exactly one", failed)
	}
	if failed[0]["kind"] != "turn" || failed[0]["lvl"] != "ERROR" {
		t.Fatalf("record = %v, want an ERROR turn record", failed[0])
	}
	if got, _ := failed[0]["err"].(string); !strings.Contains(got, "connection reset by peer") {
		t.Fatalf("err = %q, want the provider's error", got)
	}
	if got := eventsWithMsg(t, s.Env.Root, "turn completed"); len(got) != 0 {
		t.Fatalf("a failed turn wrote a completion record: %v", got)
	}
}

func TestSlogLevelForTUILogFile(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want slog.Level
	}{
		{name: "error", env: "error", want: slog.LevelError},
		{name: "warn", env: "warn", want: slog.LevelWarn},
		{name: "warning", env: "warning", want: slog.LevelWarn},
		{name: "info", env: "info", want: slog.LevelInfo},
		{name: "debug", env: "debug", want: slog.LevelDebug},
		{name: "default", env: "trace", want: slog.LevelDebug},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tt.env)
			t.Setenv("FOREBRAIN_LOG_LEVEL", "")
			if got := slogLevelForTUILogFile(); got != tt.want {
				t.Fatalf("level=%v", got)
			}
		})
	}
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("FOREBRAIN_LOG_LEVEL", "info")
	if got := slogLevelForTUILogFile(); got != slog.LevelInfo {
		t.Fatalf("fallback level=%v", got)
	}
}

func TestMainPinsThrowawayHome(t *testing.T) {
	home := os.Getenv("FOREBRAIN_HOME")
	if !strings.HasPrefix(filepath.Base(home), "forebrain-tui-tests-home-") {
		t.Fatalf("package is using inherited FOREBRAIN_HOME %q", home)
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		t.Fatalf("package home %q is not a directory: info=%v err=%v", home, info, err)
	}
}

// TestMCPRealisticCodegraphOutput mirrors the real codegraph_explore payload
// (a JSON envelope whose text block is Markdown with bold section headers,
// bullet lists, and a fenced code block). It verifies:
//   - the raw JSON is unwrapped (no "content":[ or "type":"text" leaks),
//   - the bold section headers survive rendering (not stripped as metadata),
//   - the long body collapses to a click-to-expand preview by default,
//   - expanding reveals the full body.
func TestMCPRealisticCodegraphOutput(t *testing.T) {
	setForcedTermSize(160, 60)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := strings.Join([]string{
		"**Exploration: sample query**",
		"",
		"Found 23 symbols across 3 files.",
		"",
		"**Blast radius — what depends on these**",
		"",
		"- `Select` (internal/tui/raw_selector.go:564) — 2 callers",
		"- `Options` (internal/tui/types.go:195) — 1 caller",
		"",
		"**Relationships**",
		"",
		"**calls:**",
		"- Select → acquireComposerInput",
		"- Select → pickerMaxVisible",
	}, "\n")

	// Build the JSON envelope exactly like the MCP transport does.
	envelope := `{"content":[{"type":"text","text":` + jsonQuote(text) + `}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: envelope,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input:  map[string]any{"query": "sample query"},
		},
	})

	// --- Collapsed (default) view: preview + click-to-expand hint ---
	collapsed := renderViewport(&r.vm, 160, 40, 0, DiffThemeDark)
	collapsedPlain := stripANSI(strings.Join(collapsed.lines, "\n"))

	if strings.Contains(collapsedPlain, `"content":[`) || strings.Contains(collapsedPlain, `"type":"text"`) {
		t.Fatalf("collapsed view must not leak raw JSON:\n%s", collapsedPlain)
	}
	if !strings.Contains(collapsedPlain, "more lines (click to expand)") {
		t.Fatalf("long MCP output should collapse with a click-to-expand hint:\n%s", collapsedPlain)
	}
	// First rendered body line is the first section header.
	if !strings.Contains(collapsedPlain, "Exploration: sample query") {
		t.Fatalf("collapsed preview should show the first bold header:\n%s", collapsedPlain)
	}

	// --- Expanded view: full body, all headers preserved ---
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	expanded := renderViewport(&r.vm, 160, 80, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))

	for _, header := range []string{
		"Exploration: sample query",
		"Blast radius",
		"Relationships",
		"calls:",
	} {
		if !strings.Contains(expandedPlain, header) {
			t.Errorf("expanded view should preserve bold header %q, got:\n%s", header, expandedPlain)
		}
	}
	if !strings.Contains(expandedPlain, "Found 23 symbols across 3 files.") {
		t.Errorf("expanded view should render body text:\n%s", expandedPlain)
	}
	if strings.Contains(expandedPlain, `"content":[`) || strings.Contains(expandedPlain, `\"type\"`) {
		t.Errorf("expanded view must not leak raw JSON:\n%s", expandedPlain)
	}
}

// jsonQuote returns the JSON string literal (with surrounding quotes) for s.
func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func TestMCPToolExtractsAllContentArrayItems(t *testing.T) {
	// Simulate the actual codegraph MCP tool output structure
	mcpOutput := `{"content":[{"type":"text","text":"**First Section**\n\nFirst paragraph."},{"type":"text","text":"**Second Section**\n\nSecond paragraph."}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input:  map[string]any{"query": "test"},
		},
	})

	// Expand the block so all content items are visible (long output is
	// collapsed to a 3-row preview by default via click-to-expand).
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	// Should extract and render both text blocks as markdown.
	if !strings.Contains(plain, "First Section") {
		t.Errorf("Should extract first content item text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Second Section") {
		t.Errorf("Should extract second content item text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "First paragraph") {
		t.Errorf("Should render markdown from first item, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Second paragraph") {
		t.Errorf("Should render markdown from second item, got:\n%s", plain)
	}

	// Should NOT show raw JSON
	if strings.Contains(plain, `"content":[`) {
		t.Errorf("Should not show raw JSON structure, got:\n%s", plain)
	}
	if strings.Contains(plain, `"type":"text"`) {
		t.Errorf("Should not show JSON type field, got:\n%s", plain)
	}
}

func TestMCPToolRendersMarkdownNotRawJSON(t *testing.T) {
	// Test with markdown formatting
	mcpOutput := `{"content":[{"type":"text","text":"**Bold Text**\n\n- Item 1\n- Item 2"}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__test__example",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	result := out.String()
	plain := stripANSI(result)

	// Should render markdown (though we can't test actual bold rendering without checking ANSI codes)
	if !strings.Contains(plain, "Bold Text") {
		t.Errorf("Should extract and render bold text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Item 1") && !strings.Contains(plain, "• Item 1") {
		t.Errorf("Should render list items, got:\n%s", plain)
	}

	// Should NOT show raw JSON
	if strings.Contains(plain, `"content"`) {
		t.Errorf("Should not show raw JSON, got:\n%s", plain)
	}
}

func TestMCPToolLongOutputCollapsesTo3Lines(t *testing.T) {
	// Create output with many lines
	longText := "**Header**\n\nLine 1\n\nLine 2\n\nLine 3\n\nLine 4\n\nLine 5\n\nLine 6"
	mcpOutput := `{"content":[{"type":"text","text":"` + longText + `"}]}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__test__long_output",
		Content: mcpOutput,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	// Render the viewport to get the collapsed view
	vr := renderViewport(&r.vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	// Should show truncation hint for long output
	if !strings.Contains(plain, "more lines (click to expand)") && !strings.Contains(plain, "… +") {
		// The specific truncation message may vary, but there should be some indication
		// Let's check if not all lines are visible
		lineCount := strings.Count(plain, "Line ")
		if lineCount >= 6 {
			t.Errorf("Long output should be collapsed, showing all %d lines:\n%s", lineCount, plain)
		}
	}
}

func TestMCPOutputSectionTextExtractsMultipleContentItems(t *testing.T) {
	// Test the mcpOutputSectionText function directly
	content := `output:\n\n` + "```" + `json\n{\n  \"output\": \"{\\"content\\":[{\\"type\\":\\"text\\",\\"text\\":\\"**Exploration\\"}]}\"\n}\n` + "```" + ``
	result := mcpOutputSectionText(content)

	if !strings.Contains(result, "**Exploration") {
		t.Errorf("Should extract first text, got: %s", result)
	}
}

func TestMCPOutputSectionTextExtractsMultipleContentItems2(t *testing.T) {
	// Test the mcpOutputSectionText function directly
	content := "output:\n```json\n{\"content\":[{\"type\":\"text\",\"text\":\"First\"},{\"type\":\"text\",\"text\":\"Second\"}]}\n```"

	result := mcpOutputSectionText(content)

	if !strings.Contains(result, "First") {
		t.Errorf("Should extract first text, got: %s", result)
	}
	if !strings.Contains(result, "Second") {
		t.Errorf("Should extract second text, got: %s", result)
	}

	// Should join text blocks with a blank line so each stays a distinct
	// Markdown region (a single "\n" would fold a following bold header into
	// the previous paragraph as a soft break).
	if result != "First\n\nSecond" {
		t.Errorf("Should join texts with a blank line, got: %q", result)
	}
}

func TestMCPOutputSectionTextUnwrapsStructuredOutputContent(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":"{\"content\":[{\"type\":\"text\",\"text\":\"**First**\"},{\"type\":\"resource\",\"text\":\"Second\"},{\"type\":\"image\",\"mimeType\":\"image/png\"}],\"trace\":\"do not display\"}"}` +
		"\n```"

	result := mcpOutputSectionText(content)
	if result != "**First**\n\nSecond" {
		t.Fatalf("structured output text = %q, want ordered content text", result)
	}
}

func TestMCPToolStructuredOutputRendersOnlyContentText(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":{"content":[{"type":"text","text":"**First Section**\n\nFirst paragraph."},{"type":"resource","text":"**Second Section**\n\nSecond paragraph."},{"type":"image","mimeType":"image/png"}],"trace":"do not display"},"request_id":"hidden"}` +
		"\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	for _, want := range []string{"First Section", "First paragraph", "Second Section", "Second paragraph"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered MCP output missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{`"output"`, `"content"`, `"type"`, "trace", "request_id", "do not display", "image/png"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("rendered MCP output leaked %q:\n%s", unwanted, plain)
		}
	}
}

func TestMCPToolStructuredOutputWithoutTextSuppressesRawJSON(t *testing.T) {
	content := "output:\n```json\n" +
		`{"output":{"content":[{"type":"image","mimeType":"image/png"}],"trace":"do not display"}}` +
		"\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
		},
	})

	vr := renderViewport(&r.vm, 120, 60, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "(no output)") {
		t.Fatalf("empty MCP content envelope should render the empty-output state:\n%s", plain)
	}
	for _, unwanted := range []string{`"output"`, `"content"`, `"type"`, "trace", "do not display", "image/png"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("empty MCP content envelope leaked %q:\n%s", unwanted, plain)
		}
	}
}
