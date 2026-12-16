package migrate

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// workbuddyFixturePNG is the 1×1 PNG the fixture's image_blob_ref points at.
// The checked-in tree stores no binary: the builder writes these bytes into
// the copied home's blob directory.
var workbuddyFixturePNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82")

// copyWorkBuddyFixture copies testdata/workbuddy into a fresh home and rewrites
// the placeholders the transcripts carry: __ROOT__ is the home itself (blob
// paths, plan paths), __PROJECT__ and __OTHER__ are real project directories.
// The image blob the fixture references is written from
// workbuddyFixturePNG.
func copyWorkBuddyFixture(t *testing.T) (root, project, other string) {
	t.Helper()
	dir := t.TempDir()
	root = filepath.Join(dir, ".workbuddy")
	project = filepath.Join(dir, "source-proj")
	other = filepath.Join(dir, "other-proj")
	for _, path := range []string{project, other} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyTree(t, filepath.Join("testdata", "workbuddy"), root)
	replacements := []string{
		"__ROOT__", escapeJSONPath(t, root),
		"__PROJECT__", escapeJSONPath(t, project),
		"__OTHER__", escapeJSONPath(t, other),
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return err
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		fixed := strings.NewReplacer(replacements...).Replace(string(body))
		return os.WriteFile(path, []byte(fixed), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(root, "blobs", "aa", "pixel.png")
	if err := os.MkdirAll(filepath.Dir(blob), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, workbuddyFixturePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, project, other
}

// TestParseWorkBuddyMapsRecordTypes pins the row mapping over a transcript that
// carries every record kind the product writes: the wrapped first user message
// (kept verbatim, owner decision 2026-12-01), reasoning, tool calls and their
// results, a spilled output, an approved plan call, a compaction, an image
// message, an error-recovery meta row, the record types that must be dropped,
// a broken line and a line without a timestamp.
func TestParseWorkBuddyMapsRecordTypes(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	path := filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl")
	badLines := 0
	parsed, err := parseWorkBuddyTranscript(context.Background(), path, "sid-0001", func() { badLines++ })
	if err != nil {
		t.Fatal(err)
	}
	if badLines != 1 {
		t.Fatalf("bad lines counted = %d, want 1", badLines)
	}

	counts := map[string]int{}
	for _, row := range parsed.Rows {
		counts[row.Role]++
	}
	want := map[string]int{"user": 4, "reasoning": 1, "assistant": 9, "tool": 5, "system": 1}
	for role, n := range want {
		if counts[role] != n {
			t.Fatalf("role %q rows = %d, want %d (all: %v)", role, counts[role], n, counts)
		}
	}

	// The user text is kept byte for byte, wrapper and tags included.
	var firstUser string
	for _, row := range parsed.Rows {
		if row.Role == llm.RoleUser {
			firstUser = row.Content
			break
		}
	}
	wantText := "<system-reminder data-role=\"user-context\">\n<user_info>\nOS Version: darwin\nShell: /bin/zsh\nWorkspace Folder: "
	if !strings.HasPrefix(firstUser, wantText) || !strings.HasSuffix(firstUser, "<user_query>你好</user_query>") {
		t.Fatalf("first user content = %q", firstUser)
	}
	// The title falls back to the user's own words inside the wrapper.
	if parsed.Title != "你好" {
		t.Fatalf("title = %q, want the <user_query> text", parsed.Title)
	}

	// Tool calls and results pair by callId, and the spilled output is inlined.
	results := map[string]string{}
	for _, row := range parsed.Rows {
		if row.Role == llm.RoleTool {
			results[row.ToolStepID] = row.Content
		}
	}
	if len(results) != 5 {
		t.Fatalf("tool results = %v", results)
	}
	spilled, err := os.ReadFile(filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001", "tool-results", "call_b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if results["call_b"] != string(spilled) {
		t.Fatalf("persisted output not inlined: %q want %q", results["call_b"], string(spilled))
	}
	for _, stepID := range []string{"call_r1", "call_p1", "call_agent"} {
		if _, ok := results[stepID]; !ok {
			t.Fatalf("no result for %s (results: %v)", stepID, results)
		}
	}

	// Model and usage land on the rows that carry them.
	var models, usages []string
	for _, row := range parsed.Rows {
		if row.Model != "" {
			models = append(models, row.Model)
		}
		if row.UsageJSON != "" {
			usages = append(usages, row.UsageJSON)
		}
	}
	for _, model := range models {
		if model != "step-5" {
			t.Fatalf("model = %q", model)
		}
	}
	joined := strings.Join(usages, " ")
	if !strings.Contains(joined, "input_tokens") {
		t.Fatalf("usage json = %q", joined)
	}

	// The turn's reasoning is one row, not one per call: the call repeated the
	// same providerData.messageId.
	var reasoning []string
	for _, row := range parsed.Rows {
		if row.Role == "reasoning" {
			reasoning = append(reasoning, row.Content)
		}
	}
	if len(reasoning) != 1 || reasoning[0] != "先说一句" {
		t.Fatalf("reasoning rows = %v", reasoning)
	}

	// Two output_text blocks in one message become two rows with ids of their
	// own, because an incremental import deduplicates by message id.
	ids := map[string]bool{}
	texts := map[string]string{}
	for _, row := range parsed.Rows {
		if row.Role == llm.RoleAssistant && (row.Content == "第一段" || row.Content == "第二段") {
			if ids[row.MessageID] {
				t.Fatalf("duplicate message id %q", row.MessageID)
			}
			ids[row.MessageID] = true
			texts[row.Content] = row.MessageID
		}
	}
	if len(ids) != 2 {
		t.Fatalf("multi-block message ids = %v", texts)
	}

	// The runtime records produce no rows at all.
	for _, row := range parsed.Rows {
		if row.MessageID == "sm-1" || row.MessageID == "sm-2" || row.MessageID == "cu1" {
			t.Fatalf("runtime record became a row: %+v", row)
		}
	}

	// Aggregates: the clock spans the transcript (the earliest line is the
	// session's own metadata stamp), the cwd comes from the lines, and the
	// token sums add up across the lines that carried usage.
	if parsed.Cwd == "" || parsed.FirstSeen != 1700000000 || parsed.LastSeen != 1700000010 {
		t.Fatalf("aggregates = %+v", parsed.Aggregates)
	}
	if parsed.PromptTok != 170 || parsed.CompletionTok != 17 {
		t.Fatalf("tokens = %d/%d", parsed.PromptTok, parsed.CompletionTok)
	}
}

// TestParseWorkBuddyImagePartEmbeddedFromBlob checks the image reference is
// read out of the product's blob store and embedded as base64, since the
// transcript carries no bytes of its own.
func TestParseWorkBuddyImagePartEmbeddedFromBlob(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl"), "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	var partsJSON string
	for _, row := range parsed.Rows {
		if strings.Contains(row.Content, "<image_local_path>") {
			partsJSON = row.PartsJSON
		}
	}
	if partsJSON == "" {
		t.Fatal("no image message row")
	}
	msg, ok := state.ParseMessage(llm.RoleUser, "", partsJSON)
	if !ok {
		t.Fatalf("parts json unreadable: %s", partsJSON)
	}
	var found bool
	for _, part := range msg.Parts {
		if part.Type != llm.ContentTypeImageBase64 {
			continue
		}
		body, err := base64.StdEncoding.DecodeString(part.ImageBase64)
		if err != nil {
			t.Fatalf("image data is not base64: %v", err)
		}
		if string(body) != string(workbuddyFixturePNG) {
			t.Fatalf("image bytes = %d, want the blob's %d", len(body), len(workbuddyFixturePNG))
		}
		found = true
	}
	if !found {
		t.Fatalf("no image part in %s", partsJSON)
	}
}

// TestParseWorkBuddyCompactBoundarySelfContained pins the compaction row: the
// product writes the boundary and its summary in one line, so the boundary is
// finished on the spot and carries its replacement history, and applyWindows
// stamps the window chain.
func TestParseWorkBuddyCompactBoundarySelfContained(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl"), "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	var boundary parsedRow
	n := 0
	for _, row := range parsed.Rows {
		if row.IsBoundary {
			boundary = row
			n++
		}
	}
	if n != 1 {
		t.Fatalf("boundary rows = %d", n)
	}
	part := boundary.boundary
	if part.Trigger != "pre_message_threshold" {
		t.Fatalf("trigger = %q", part.Trigger)
	}
	if len(part.ReplacementHistory) != 1 {
		t.Fatalf("replacement history = %+v", part.ReplacementHistory)
	}
	summary := part.ReplacementHistory[0]
	if summary.Role != llm.RoleUser {
		t.Fatalf("summary role = %q", summary.Role)
	}
	text := summary.TextContent()
	if !strings.HasPrefix(text, state.CompactSummaryPrefix) || !strings.Contains(text, "摘要正文") {
		t.Fatalf("summary text = %q", text)
	}
	if part.WindowNumber != 1 || part.WindowID == "" || parsed.initialWindowID == "" {
		t.Fatalf("window chain = %+v initial=%q", part, parsed.initialWindowID)
	}
}

// TestParseWorkBuddyOrphanCallAnsweredWithCancelledResult checks a call the
// source never answered is given the same cancelled result a live session
// writes, so the conversation stays continuable.
func TestParseWorkBuddyOrphanCallAnsweredWithCancelledResult(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl"), "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.cancelledResults != 1 {
		t.Fatalf("cancelled results = %d, want 1", parsed.cancelledResults)
	}
	var answered bool
	for _, row := range parsed.Rows {
		if row.Role == llm.RoleTool && row.ToolStepID == "call_orphan" {
			if row.Content != migratedCancelledNote {
				t.Fatalf("cancelled result body = %q", row.Content)
			}
			answered = true
		}
	}
	if !answered {
		t.Fatal("the unanswered call got no cancelled result")
	}
}

// TestParseWorkBuddyTimestampsMillisecondsMonotonic checks the millisecond
// clock becomes seconds, and a line without one carries the previous stamp
// forward by a second.
func TestParseWorkBuddyTimestampsMillisecondsMonotonic(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl"), "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	var first parsedRow
	for _, row := range parsed.Rows {
		if row.Role == llm.RoleUser && strings.Contains(row.Content, "<user_query>你好</user_query>") {
			first = row
		}
	}
	if first.CreatedAt != 1700000001 {
		t.Fatalf("first user created_at = %d, want 1700000001", first.CreatedAt)
	}
	var stamped parsedRow
	for _, row := range parsed.Rows {
		if row.Content == "没有时间戳" {
			stamped = row
		}
	}
	if stamped.Content == "" {
		t.Fatal("the untimestamped line produced no row")
	}
	if stamped.CreatedAt != 1700000010 {
		t.Fatalf("line without a stamp = %d, want the previous stamp + 1 (1700000010)", stamped.CreatedAt)
	}
	var previous int64
	for _, row := range parsed.Rows {
		if row.CreatedAt < previous {
			t.Fatalf("clock went backwards: %d after %d (%+v)", row.CreatedAt, previous, row)
		}
		previous = row.CreatedAt
	}
}

// TestParseWorkBuddySubagentRowsCarryNoParentSidechain checks a subagent
// transcript imports on its own: the session identity is the one the import
// unit passed in, never the line's own sessionId, and its first row is the
// task the parent handed it.
func TestParseWorkBuddySubagentRowsCarryNoParentSidechain(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001", "subagents", "agent-aaaa.jsonl"),
		"sid-0001-agent-aaaa", nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.SessionID != "sid-0001-agent-aaaa" {
		t.Fatalf("session id = %q", parsed.SessionID)
	}
	if len(parsed.Rows) == 0 || parsed.Rows[0].Role != llm.RoleUser {
		t.Fatalf("first row = %+v", parsed.Rows)
	}
	if !strings.Contains(parsed.Rows[0].Content, "只读调研") {
		t.Fatalf("first row content = %q", parsed.Rows[0].Content)
	}
	if strings.Contains(parsed.Rows[0].Content, "11111111-2222-3333-4444-555555555555") {
		t.Fatal("the line's own sessionId leaked into the transcript")
	}
}

// TestParseWorkBuddyTitleFromAiTitle checks the ai-title line wins over the
// first-user-message fallback.
func TestParseWorkBuddyTitleFromAiTitle(t *testing.T) {
	parsed, err := parseWorkBuddyTranscript(context.Background(),
		filepath.Join("testdata", "workbuddy", "ai-title.jsonl"), "sid-title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Title != "AI 起的标题" {
		t.Fatalf("title = %q", parsed.Title)
	}
}

// TestParseWorkBuddyToolResultCarriesFactsJSON pins the WorkBuddy twin of the
// migrated-row facts: the identity facts ride the display part beside the
// legacy body, decodable, about the call the transcript recorded.
func TestParseWorkBuddyToolResultCarriesFactsJSON(t *testing.T) {
	root, _, _ := copyWorkBuddyFixture(t)
	path := filepath.Join(root, "projects", "Users-tmp-proj", "sid-0001.jsonl")
	parsed, err := parseWorkBuddyTranscript(context.Background(), path, "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	var result *parsedRow
	for i := range parsed.Rows {
		if parsed.Rows[i].Role == llm.RoleTool && parsed.Rows[i].ToolStepID == "call_b" {
			result = &parsed.Rows[i]
		}
	}
	if result == nil {
		t.Fatalf("no tool result for call_b: %+v", parsed.Rows)
	}
	msg, ok := state.ParseMessage(result.Role, result.Content, result.PartsJSON)
	if !ok || msg.ToolDisplay == nil || msg.ToolDisplay.FactsJSON == "" {
		t.Fatalf("tool display = %+v, want facts on a migrated WorkBuddy row", msg.ToolDisplay)
	}
	facts, ok := tool.ParseCardFacts([]byte(msg.ToolDisplay.FactsJSON))
	if !ok {
		t.Fatalf("facts do not parse: %s", msg.ToolDisplay.FactsJSON)
	}
	if strings.TrimSpace(facts.Tool) == "" {
		t.Fatalf("facts = %+v, want the tool the transcript named", facts)
	}
}
