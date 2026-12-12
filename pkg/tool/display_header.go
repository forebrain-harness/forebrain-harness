package tool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// DisplayFrame is what a tool card's header is built from: the call's name, its
// engine summary, the structured facts (ToolMeta) and, once known, how long it
// took. The terminal's frame and the gateway's step both fill one, so the two
// surfaces say the same words about the same call — the terminal's wording is
// the standard (owner rule: shared semantics live in the engine, the surfaces
// only draw them).
type DisplayFrame struct {
	// Title is the tool's name ("read_file", "shell", "mcp__fs__list", ...).
	Title string
	// Summary is the engine's one-line summary of the step; only a shell call
	// with no recorded command reads its command back out of it.
	Summary string
	// Meta carries the call's status, input and observed extents.
	Meta ToolMeta
	// Final marks a card whose call has settled.
	Final bool
	// FilePath is the file the call touched, when Meta has none of its own.
	FilePath string
	// Content is the card's body; a write reads its diff statistics from it.
	Content string
	// Duration is how long the call ran (zero when unknown).
	Duration time.Duration
}

// DisplayHeader returns the header text for a card, e.g. "Read types.go lines
// 2-101" or "Ran ls plans/": the action, the thing acted on and any suffix,
// space-joined. cwd names the directory paths are shown relative to; empty
// means the process's own.
func DisplayHeader(f DisplayFrame, cwd string) string {
	action, target, suffix := DisplayParts(f, cwd)
	var parts []string
	if action != "" {
		parts = append(parts, action)
	}
	if target != "" {
		parts = append(parts, target)
	}
	if suffix != "" {
		parts = append(parts, suffix)
	}
	return strings.Join(parts, " ")
}

// hdrStatus reports whether the card's call is in the given state.
func hdrStatus(f DisplayFrame, status string) bool {
	return f.Meta.Status == status
}

// SkillCardStatus reports which Skill card a frame renders as: "loading"
// while the load is in flight, "completed" or "failed" once it has settled.
// It returns "" whenever the frame is not a Skill card at all — and for any
// status outside the three reachable ones, so a value the shared status
// vocabulary may gain later can never land in the success template.
func SkillCardStatus(f DisplayFrame) string {
	if !strings.EqualFold(strings.TrimSpace(f.Meta.Category), "skill") ||
		strings.TrimSpace(f.Meta.SkillName) == "" ||
		strings.TrimSpace(f.Meta.SkillPath) == "" {
		return ""
	}
	if hdrStatus(f, "failed") {
		return "failed"
	}
	if hdrStatus(f, "running") || hdrStatus(f, "awaiting approval") {
		return "loading"
	}
	status := strings.ToLower(strings.TrimSpace(f.Meta.Status))
	if status == "completed" || (status == "" && f.Final) {
		return "completed"
	}
	return ""
}

// toolStatesOwnCanceledLabel reports whether a tool already phrases its own
// canceled header (e.g. "Memory read canceled"), which the generic "Canceled"
// override must leave alone.
func toolStatesOwnCanceledLabel(lower string) bool {
	return lower == "request_permissions" || lower == "memories_add_ad_hoc_note" || IsMemoryQueryTool(lower)
}

// toolStatesOwnDeniedLabel is the same rule for the refused card. A tool the
// user refused never ran, so without this the switch above would report it in
// the past tense ("Ran ls", "Created main.go") and claim work that a denial
// prevented.
func toolStatesOwnDeniedLabel(lower string) bool {
	switch lower {
	case "request_permissions", "exit_plan_mode", "retrieve_output", "memories_add_ad_hoc_note", "user_interaction":
		return true
	default:
		return IsMemoryQueryTool(lower)
	}
}

// StoppedCardSaysNothing reports whether a call a stop settled as canceled
// would draw a card with nothing in it: a head that names no subject and a body
// with no output. The surface already says the run was stopped — the
// conversation's "You stopped this run" / "Run stopped" line, a subagent's
// "Cancelled" line — so such a card only repeats it (owner 2026-11-23). A card
// that names its call ("Canceled sleep 30") or carries real output stays.
func StoppedCardSaysNothing(f DisplayFrame) bool {
	if !strings.EqualFold(strings.TrimSpace(f.Meta.Status), "canceled") {
		return false
	}
	// Every stopped call carries the same generic sentence (P4). That sentence
	// is about the stop, not about this call, so it is not content: a card that
	// names no subject and holds only it still says nothing (owner rule ①).
	if body := strings.TrimSpace(f.Content); body != "" && body != StoppedCallDisplayBody {
		return false
	}
	_, target, suffix := DisplayParts(f, "")
	return strings.TrimSpace(target) == "" && strings.TrimSpace(suffix) == ""
}

// ToolStepHeadOnly reports whether a tool step's card is its head alone: the
// surface draws the verb and its subject and no output area under them, in
// every state and whatever body the step recorded — the files a present_files
// call handed over are listed once, in the turn's deliverables group under
// its last words, so the card only says that the delivery happened (owner
// 2026-12-02). The card itself is never withheld (ToolStepHoldsNoCard).
func ToolStepHeadOnly(toolName string) bool {
	return strings.EqualFold(strings.TrimSpace(toolName), "present_files")
}

func defaultToolInvocationTarget(title string, meta ToolMeta) string {
	invocation := strings.TrimSpace(meta.Invocation)
	if invocation == "" {
		return ""
	}
	toolName := strings.TrimSpace(title)
	if toolName == "" {
		toolName = strings.TrimSpace(meta.ToolName)
	}
	if toolName == "" {
		return invocation
	}
	if strings.EqualFold(invocation, toolName) {
		return ""
	}
	if len(invocation) > len(toolName) && strings.EqualFold(invocation[:len(toolName)], toolName) {
		rest := strings.TrimLeft(invocation[len(toolName):], " \t")
		if rest != invocation[len(toolName):] {
			return strings.TrimSpace(rest)
		}
	}
	return invocation
}

// extractShellCommand extracts the shell command from a summary written
// before the copy rule dropped the separator. Summary looks like "> command"
// or "ran command · detail"; a summary this build wrote joins its detail with
// a space instead, so the caller reads the command from Meta.Invocation (or
// Meta.Input) first and only falls back here for a row that kept neither.
func extractShellCommand(summary string) string {
	summary = strings.TrimSpace(summary)
	if strings.HasPrefix(summary, "> ") {
		summary = strings.TrimPrefix(summary, "> ")
	} else if strings.HasPrefix(summary, "ran ") {
		summary = strings.TrimPrefix(summary, "ran ")
	} else {
		return ""
	}
	if idx := strings.Index(summary, " · "); idx >= 0 {
		summary = strings.TrimSpace(summary[:idx])
	}
	return summary
}

// FilePathFromToolMeta extracts the file_path string from a tool's input metadata.
// Returns "" when no file_path key is present or the value is not a string.
func FilePathFromToolMeta(tm ToolMeta) string {
	if v, ok := tm.Input["file_path"]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// InputString extracts a string value from a tool's Input metadata map.
// Returns "" when the key is absent or the value is not a string.
func InputString(tm ToolMeta, key string) string {
	if v, ok := tm.Input[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// ReadFileDisplayLineRange returns the 1-based inclusive file line range a
// completed read_file card actually shows. Engine facts win over the request
// arguments: the caller's limit may exceed the page the engine returned (the
// 200-line ceiling), and the header must describe the result, not the request.
// The input-derived range remains only as the fallback for sessions replayed
// before the facts were carried in ToolMeta.
func ReadFileDisplayLineRange(tm ToolMeta) (lo, hi int, ok bool) {
	if tm.ResultLines > 0 {
		return tm.ResultOffset + 1, tm.ResultOffset + tm.ResultLines, true
	}
	return readFileInputLineRange(tm)
}

// readFileInputLineRange converts read_file's 0-based offset and line limit
// into the 1-based inclusive range shown in completed tool headers.
func readFileInputLineRange(tm ToolMeta) (lo, hi int, ok bool) {
	offset, hasOffset := InputInt(tm, "offset")
	limit, hasLimit := InputInt(tm, "limit")
	if !hasOffset || !hasLimit || offset < 0 || limit <= 0 {
		return 0, 0, false
	}
	return offset + 1, offset + limit, true
}

func InputInt(tm ToolMeta, key string) (int, bool) {
	value, ok := tm.Input[key]
	if !ok {
		return 0, false
	}
	switch n := value.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		value := int(n)
		return value, float64(value) == n
	case json.Number:
		value, err := n.Int64()
		return int(value), err == nil
	default:
		return 0, false
	}
}

// FailedActionPhrase returns a natural-language verb phrase for a failed tool,
// e.g. "edit" for edit_file. Falls back to the tool name
// verbatim when no specific mapping exists.
func FailedActionPhrase(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read_file", "read":
		return "read"
	case "edit_file", "edit":
		return "edit"
	case "write_file", "write":
		return "write"
	case "shell", "bash", "sh":
		return "run"
	case "web_fetch", "webfetch":
		return "fetch"
	case "web_search", "websearch":
		return "search"
	case "lsp":
		return "look up"
	case "enter_plan_mode":
		return "enter plan mode"
	case "exit_plan_mode":
		return "exit plan mode"
	case "request_permissions":
		return "request permissions"
	case "session_todo":
		return "update todo"
	case "user_interaction":
		return "ask user"
	case "present_files":
		return "deliver"
	case "intermediate_tool":
		return "save notes"
	case "memories_list":
		return "list memories"
	case "memories_read":
		return "read memory"
	case "memories_search":
		return "search memories"
	case "context_budget":
		return "check context budget"
	default:
		return toolName
	}
}

// FormatDurationShortest is the reading for a duration too short to spell in
// seconds: "<0.1s". FormatDuration says it for a duration under a tenth of a
// second; a surface that must always state a time says it for a duration that
// measured as nothing at all.
const FormatDurationShortest = "<0.1s"

// FormatDuration formats a time.Duration for reading: under 100ms as "<0.1s",
// >= 60s as "9m 09s" or "8h 32m 48s", >= 10s as "12s", else "1.2s". It states
// the fact — a subagent's ran_for tells its dispatcher the agent did run,
// however briefly — so a card's header, which has no use for a time that
// short, reads FormatCardDuration instead.
//
// A minute or more reads the way FormatWorkingElapsed reads it: the whole
// product spells an elapsed time one way, so a card's clock, the terminal's
// "Worked for" line and the web's own clock say the same thing about the
// same run. The compact "512m48s" this used to spell an eight-and-a-half hour
// run as said nothing about the hours in it.
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < 100*time.Millisecond {
		return FormatDurationShortest
	}
	sec := d.Seconds()
	if sec >= 60 {
		return FormatWorkingElapsed(d)
	}
	if sec >= 10 {
		return fmt.Sprintf("%ds", int(sec))
	}
	return fmt.Sprintf("%.1fs", sec)
}

// DisplayPath returns a path relative to cwd when the path is under cwd,
// otherwise the path unchanged (absolute or already-relative).  When cwd is
// empty the function falls back to os.Getwd() so displayPath is correct even
// in contexts where the caller does not hold a cwd reference (e.g. the
// viewport fold-block path which re-captures via a scratch Renderer).
func DisplayPath(absPath, cwd string) string {
	if absPath == "" {
		return absPath
	}
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return absPath
		}
	}
	// If the path is already relative (no leading /) or outside cwd,
	// return unchanged.
	if absPath == cwd {
		return "."
	}
	// The containment test compares in slash space: a root spelled with
	// forward slashes (a value an API or a caller may hand in, and the
	// spelling the surfaces display) still recognizes its own files.
	slashPath, slashCwd := filepath.ToSlash(absPath), strings.TrimSuffix(filepath.ToSlash(cwd), "/")
	if strings.HasPrefix(slashPath, slashCwd+"/") {
		rel, err := filepath.Rel(filepath.FromSlash(slashCwd), filepath.FromSlash(slashPath))
		if err == nil {
			// A display path is slash-spelled on every platform: the surfaces'
			// labels (the web's, the terminal's) are read and compared as
			// slash paths, and the callers join them with filepath.Join, which
			// takes either separator.
			return filepath.ToSlash(rel)
		}
		return strings.TrimPrefix(slashPath, slashCwd+"/")
	}
	return absPath
}

// TurnDiffStats extracts added/deleted line counts from a ```diff fenced block.
func TurnDiffStats(content string) (added, deleted int, ok bool) {
	lines := strings.Split(content, "\n")
	inFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				// Match only the exact closing fence (``` with optional trailing
				// whitespace). Diff context lines (e.g. "  ```sh" or "  ``` ")
				// have leading space and must not terminate counting.
				if strings.TrimRight(line, " \t\r") == "```" {
					break
				}
				continue
			}
			inFence = strings.HasPrefix(trimmed, "```diff")
			continue
		}
		if inFence {
			if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "@@") {
				continue
			}
			if len(line) > 0 && line[0] == '+' {
				added++
			} else if len(line) > 0 && line[0] == '-' {
				deleted++
			}
		}
	}
	if added == 0 && deleted == 0 {
		return 0, 0, false
	}
	return added, deleted, true
}

// IsMemoryQueryTool reports whether a tool reads the memory store and therefore
// renders a Markdown result card (memories_add_ad_hoc_note writes, and has its
// own note-body path).
func IsMemoryQueryTool(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "memories_list", "memories_read", "memories_search":
		return true
	}
	return false
}

// SingleDisplayLine folds text that arrives with its own line breaks onto one
// line, joining what the breaks separated with a single space.
//
// Every caller renders into a row of a card, and those rows are line-oriented:
// a row's role is encoded in its leading whitespace and per-row data is indexed
// by line number, so a value that is semantically one row must not carry a
// newline into it. A column budget is meaningless across a line break as well —
// the second line starts over at column zero — so folding first is what makes
// truncation measure the text the reader actually sees.
func SingleDisplayLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' })
	out := parts[:0]
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, " ")
}

// DisplayLine normalizes a value for a tool header: one logical line, valid
// UTF-8, and no length cap.
//
// A header segment that carries the call's own arguments must use this rather
// than TruncateForDisplay. wrapToolDisplayLine already folds a long header onto
// continuation rows, so there is nothing to gain from cutting the tail off —
// and a reader who cannot see the last of the arguments cannot tell what the
// call actually asked for.
func DisplayLine(s string) string {
	s = SingleDisplayLine(strings.TrimSpace(s))
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return s
}

// TruncateForDisplay shortens s to at most maxLen terminal columns, ending it
// with an ellipsis when it had to cut.
//
// Every caller spends maxLen as a column budget (a task title beside a fixed
// label, a query inside a card), so columns — not bytes — is the unit that
// makes those budgets come out right. Counting bytes went wrong twice: it cut
// multi-byte characters mid-rune, which the terminal draws as a replacement
// glyph, and it under-filled the budget for wide text, since CJK costs three
// bytes per two columns — a title got barely a third of the width it was given.
//
// Input that is already invalid UTF-8 is repaired rather than passed along:
// these strings come from tool output and model text that something upstream
// may have byte-sliced, and runewidth measures a stray byte as zero columns,
// which would silently skew the budget it is asked to enforce.
func TruncateForDisplay(s string, maxLen int) string {
	return runewidth.Truncate(DisplayLine(s), maxLen, "…")
}

// ParseDuration reads a duration the product wrote — "42s", "9m 09s",
// "8h 32m 48s" — back into the time it names. The spaces are taken out
// first: Go's own parser knows "8h32m48s" but not "8h 32m 48s". A string
// that is empty or that names no time reads as no duration.
//
// It is the other half of FormatDuration: the event payloads carry a reading
// a reader can see, and this is how a surface reads it back.
func ParseDuration(s string) (time.Duration, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if s == "" {
		return 0, false
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, false
	}
	return d, true
}

// FormatCardDuration is the time a settled card's header shows: none for a
// call under 100ms — "<0.1s" on every quick card was noise, live and replayed
// alike — and FormatDuration's reading otherwise.
func FormatCardDuration(d time.Duration) string {
	if d < 100*time.Millisecond {
		return ""
	}
	return FormatDuration(d)
}

// FormatWorkingElapsed reads an elapsed time the way the whole product reads
// one: "42s", "9m 09s", "8h 32m 48s". Every clock — a card's header, the
// terminal's "Worked for" line, the web's own clock — spells it this way, so
// the same run reads the same wherever it is shown.
func FormatWorkingElapsed(elapsed time.Duration) string {
	totalSeconds := int(elapsed / time.Second)
	if totalSeconds < 60 {
		return fmt.Sprintf("%ds", totalSeconds)
	}
	seconds := totalSeconds % 60
	totalMinutes := totalSeconds / 60
	if totalMinutes < 60 {
		return fmt.Sprintf("%dm %02ds", totalMinutes, seconds)
	}
	minutes := totalMinutes % 60
	hours := totalMinutes / 60
	return fmt.Sprintf("%dh %02dm %02ds", hours, minutes, seconds)
}
