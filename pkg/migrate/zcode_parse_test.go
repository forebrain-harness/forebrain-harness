package migrate

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// parseFixtureZCodeSession parses one conversation of the fixture and reports
// how many rows the parser could not read.
func parseFixtureZCodeSession(t *testing.T, f *fixtureZCodeHome, sessionID string) (*parsedSession, int) {
	t.Helper()
	data, err := discoverZCode(f.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(data.close)
	bad := 0
	parsed, err := parseZCodeSession(context.Background(), data, sessionID, func() { bad++ })
	if err != nil {
		t.Fatal(err)
	}
	return parsed, bad
}

// zcodeRoleCounts counts the rows of a parsed session by role.
func zcodeRoleCounts(parsed *parsedSession) map[string]int {
	counts := map[string]int{}
	for _, row := range parsed.Rows {
		counts[row.Role]++
	}
	return counts
}

// zcodeRowTexts collects the text of the rows with a role.
func zcodeRowTexts(parsed *parsedSession, role string) []string {
	var out []string
	for _, row := range parsed.Rows {
		if row.Role == role {
			out = append(out, row.Content)
		}
	}
	return out
}

// TestParseZCodeSessionMapsRowsAndVisibility pins the mapping: a real user
// turn, an assistant reply with its reasoning and its two tool calls, a
// context message the model saw but the product did not show, a reply the
// product cancelled, two timeline events that are not turns, a compaction
// boundary, and the turn that follows it.
func TestParseZCodeSessionMapsRowsAndVisibility(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, bad := parseFixtureZCodeSession(t, fixture, "sess-a")
	if bad != 0 {
		t.Fatalf("bad lines = %d", bad)
	}
	counts := zcodeRoleCounts(parsed)
	if counts[llm.RoleUser] != 3 {
		t.Fatalf("user rows = %d, want the two real turns and the meta one: %+v", counts[llm.RoleUser], parsed.Rows)
	}
	if counts[llm.RoleAssistant] != 6 {
		t.Fatalf("assistant rows = %d, want three texts and three calls: %+v", counts[llm.RoleAssistant], parsed.Rows)
	}
	if counts["reasoning"] != 1 {
		t.Fatalf("reasoning rows = %d", counts["reasoning"])
	}
	if counts[llm.RoleTool] != 3 {
		t.Fatalf("tool rows = %d, want two results and one cancelled answer: %+v", counts[llm.RoleTool], parsed.Rows)
	}
	if counts[llm.RoleSystem] != 1 {
		t.Fatalf("boundary rows = %d", counts[llm.RoleSystem])
	}
	if parsed.cancelledResults != 1 {
		t.Fatalf("cancelled results = %d", parsed.cancelledResults)
	}

	texts := zcodeRowTexts(parsed, llm.RoleAssistant)
	var assistantTexts []string
	for _, text := range texts {
		if text != "" {
			assistantTexts = append(assistantTexts, text)
		}
	}
	if strings.Join(assistantTexts, "|") != "好的|半截|继续完成" {
		t.Fatalf("assistant texts = %v", assistantTexts)
	}
	// The model-only system reminder is a meta user row: the model saw it,
	// the product did not show it.
	var meta int
	for _, row := range parsed.Rows {
		if row.Role != llm.RoleUser {
			continue
		}
		if strings.Contains(row.PartsJSON, state.PartTypeIsMeta) {
			meta++
			if !strings.HasPrefix(row.Content, "<system-reminder>") {
				t.Fatalf("meta row = %q", row.Content)
			}
		}
	}
	if meta != 1 {
		t.Fatalf("meta user rows = %d", meta)
	}

	// The boundary: one row, the trigger the product recorded, and the reason
	// it compacted.
	var boundary *parsedRow
	for i := range parsed.Rows {
		if parsed.Rows[i].IsBoundary {
			boundary = &parsed.Rows[i]
		}
	}
	if boundary == nil {
		t.Fatalf("no boundary row: %+v", parsed.Rows)
	}
	if boundary.boundary.Trigger != "auto" {
		t.Fatalf("boundary trigger = %q", boundary.boundary.Trigger)
	}
	if !strings.Contains(boundary.Content, "context_limit") {
		t.Fatalf("boundary content = %q", boundary.Content)
	}
	if boundary.MessageID != "msg-a7" {
		t.Fatalf("boundary message id = %q", boundary.MessageID)
	}
}

// TestParseZCodeSessionPreservesMultiRowTailInBoundary pins the compaction's
// preserved segment: the head and the tail are message ids, and one message
// becomes several rows — so the whole assistant turn, its reasoning, its text
// and both of its tool calls with their results, stays in the replacement
// history.
func TestParseZCodeSessionPreservesMultiRowTailInBoundary(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-a")
	var history []llm.Message
	for _, row := range parsed.Rows {
		if row.IsBoundary {
			history = row.boundary.ReplacementHistory
		}
	}
	if len(history) != 8 {
		t.Fatalf("replacement history = %d messages, want the summary and the seven preserved rows", len(history))
	}
	if history[0].Role != llm.RoleUser || !strings.Contains(history[0].TextContent(), state.CompactSummaryPrefix) {
		t.Fatalf("first history message = %+v", history[0])
	}
	if history[1].Role != llm.RoleAssistant {
		t.Fatalf("second history message role = %q, want the reasoning replayed as an assistant", history[1].Role)
	}
	if !strings.Contains(history[1].TextContent(), "想想") {
		t.Fatalf("second history message = %q", history[1].TextContent())
	}
	// The tool call and its result sit next to each other, twice.
	var calls, results int
	for _, msg := range history {
		switch msg.Role {
		case llm.RoleAssistant:
			calls += len(msg.ToolCalls)
		case llm.RoleTool:
			results++
		}
	}
	if calls != 2 || results != 2 {
		t.Fatalf("history calls = %d results = %d", calls, results)
	}
	if history[7].Role != llm.RoleUser || !history[7].IsMeta {
		t.Fatalf("last history message = %+v", history[7])
	}
	// The invariant pass did not drop a row of the segment.
	if parsed.cancelledResults != 1 {
		t.Fatalf("cancelled results = %d, want only the running call", parsed.cancelledResults)
	}
}

// TestParseZCodeSessionEmbedsImagesFromArtifacts pins the two ways a picture
// reaches a turn: the artifact the product wrote beside the conversation, and
// the file the part names. A picture that is nowhere is left out, and the
// text of the turn stays.
func TestParseZCodeSessionEmbedsImagesFromArtifacts(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-a")
	var images []string
	for _, row := range parsed.Rows {
		if row.Role != llm.RoleUser {
			continue
		}
		for _, part := range zcodePartsOf(t, row.PartsJSON) {
			if part["type"] != "image" {
				continue
			}
			source, _ := part["source"].(map[string]any)
			data, _ := source["data"].(string)
			images = append(images, data)
		}
	}
	if len(images) != 2 {
		t.Fatalf("image parts = %d, want the artifact and the named file", len(images))
	}
	for _, encoded := range images {
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("decode image: %v", err)
		}
		if string(decoded) != string(zcodePNG) {
			t.Fatalf("image bytes = %d, want the fixture's picture", len(decoded))
		}
	}

	side, _ := parseFixtureZCodeSession(t, fixture, "sess-e")
	for _, row := range side.Rows {
		if row.Role != llm.RoleUser {
			continue
		}
		for _, part := range zcodePartsOf(t, row.PartsJSON) {
			if part["type"] == "image" {
				t.Fatalf("the side chat embedded a picture that is nowhere: %+v", row.PartsJSON)
			}
		}
		if !strings.Contains(row.Content, "选区里的提问") {
			t.Fatalf("side chat row = %q", row.Content)
		}
	}
}

// zcodePartsOf decodes the parts of a row.
func zcodePartsOf(t *testing.T, partsJSON string) []map[string]any {
	t.Helper()
	var parts []map[string]any
	if err := json.Unmarshal([]byte(partsJSON), &parts); err != nil {
		t.Fatalf("decode parts %q: %v", partsJSON, err)
	}
	return parts
}

// TestParseZCodeSessionInlinesSpilledOutputOnlyUnderRoot pins the rule that
// keeps a transcript from pointing outside its own tree: a large output the
// product spilled into the data root is inlined whole, and one it spilled
// elsewhere keeps its preview.
func TestParseZCodeSessionInlinesSpilledOutputOnlyUnderRoot(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-a")
	var result *parsedRow
	for i := range parsed.Rows {
		if parsed.Rows[i].Role == llm.RoleTool && parsed.Rows[i].ToolStepID == "call_1" {
			result = &parsed.Rows[i]
		}
	}
	if result == nil {
		t.Fatalf("no tool result for call_1: %+v", parsed.Rows)
	}
	spilled, err := os.ReadFile(fixture.spill)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != string(spilled) {
		t.Fatalf("result body = %d bytes, want the spilled file's %d", len(result.Content), len(spilled))
	}
	msg, ok := state.ParseMessage(result.Role, result.Content, result.PartsJSON)
	if !ok || msg.ToolDisplay == nil {
		t.Fatalf("tool display = %+v", msg.ToolDisplay)
	}
	if strings.TrimSpace(msg.ToolDisplay.FactsJSON) == "" {
		t.Fatal("migrated tool row must carry facts")
	}
	if _, ok := tool.ParseCardFacts([]byte(msg.ToolDisplay.FactsJSON)); !ok {
		t.Fatalf("migrated facts do not parse: %s", msg.ToolDisplay.FactsJSON)
	}

	// The same output spilled outside the data root keeps its preview.
	outside := filepath.Join(filepath.Dir(fixture.root), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside the root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	zcodeUpdatePart(t, fixture, "msg-a2-pc", func(data map[string]any) {
		state, _ := data["state"].(map[string]any)
		state["output"] = "<persisted-output>\nOutput too large (…). Full output saved to: " + outside + "\n\nPreview…"
	})
	parsed, _ = parseFixtureZCodeSession(t, fixture, "sess-a")
	for _, row := range parsed.Rows {
		if row.Role != llm.RoleTool || row.ToolStepID != "call_1" {
			continue
		}
		if !strings.Contains(row.Content, "Full output saved to:") {
			t.Fatalf("result body = %q, want the preview", row.Content)
		}
	}
}

// zcodeUpdatePart rewrites one part's data in the fixture's database.
func zcodeUpdatePart(t *testing.T, f *fixtureZCodeHome, partID string, edit func(map[string]any)) {
	t.Helper()
	db, err := sql.Open("sqlite3", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var body string
	if err := db.QueryRow(`SELECT data FROM part WHERE id = ?`, partID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(body), &data); err != nil {
		t.Fatal(err)
	}
	edit(data)
	updated, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE part SET data = ? WHERE id = ?`, string(updated), partID); err != nil {
		t.Fatal(err)
	}
}

// TestParseZCodeSessionRecordsModelUsageAndBranch pins the aggregates: the
// model that answered, the token counters, the branch the conversation ran
// on, and the seconds the rows carry.
func TestParseZCodeSessionRecordsModelUsageAndBranch(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-a")
	if parsed.GitBranch != "dev" {
		t.Fatalf("git branch = %q", parsed.GitBranch)
	}
	if parsed.Cwd != "" {
		t.Fatalf("cwd = %q, want the unit's directory to provide it", parsed.Cwd)
	}
	var model, usage string
	for _, row := range parsed.Rows {
		if row.Role != llm.RoleAssistant || row.Model == "" {
			continue
		}
		model = row.Model
		usage = row.UsageJSON
		break
	}
	if model != "GLM-5.3-Flash" {
		t.Fatalf("model = %q", model)
	}
	if !strings.Contains(usage, "cache_read_input_tokens") {
		t.Fatalf("usage = %q", usage)
	}
	for _, row := range parsed.Rows {
		if row.Role != llm.RoleTool {
			continue
		}
		if row.CreatedAt < 1000000000 || row.CreatedAt > 9999999999 {
			t.Fatalf("tool row time = %d, want seconds", row.CreatedAt)
		}
	}
	if parsed.FirstSeen != 1700000001 || parsed.LastSeen != 1700000010 {
		t.Fatalf("clock = %d/%d", parsed.FirstSeen, parsed.LastSeen)
	}
}

// TestParseZCodeSessionIgnoresBadRows pins the reader's tolerance: a part
// the product wrote badly is counted and skipped, and the rest of the
// conversation still arrives.
func TestParseZCodeSessionIgnoresBadRows(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	db, err := sql.Open("sqlite3", fixture.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE part SET data = 'not json at all' WHERE id = ?`, "msg-a2-pc"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	parsed, bad := parseFixtureZCodeSession(t, fixture, "sess-a")
	if bad != 1 {
		t.Fatalf("bad lines = %d, want one", bad)
	}
	counts := zcodeRoleCounts(parsed)
	if counts[llm.RoleUser] != 3 || counts["reasoning"] != 1 {
		t.Fatalf("rows = %+v", counts)
	}
}

// TestParseZCodeSessionKeepsASummaryWithoutPreservedSegment pins the
// compaction whose boundary names no preserved segment: the summary is still
// a boundary, so the rows before it are not handed to the model as live
// context.
func TestParseZCodeSessionKeepsASummaryWithoutPreservedSegment(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-b")
	var boundaries []parsedRow
	for _, row := range parsed.Rows {
		if row.IsBoundary {
			boundaries = append(boundaries, row)
		}
	}
	if len(boundaries) != 1 {
		t.Fatalf("boundary rows = %d, want the one the summary names", len(boundaries))
	}
	history := boundaries[0].boundary.ReplacementHistory
	if len(history) != 1 {
		t.Fatalf("replacement history = %d messages, want the summary alone", len(history))
	}
	if history[0].Role != llm.RoleUser || !strings.Contains(history[0].TextContent(), state.CompactSummaryPrefix) {
		t.Fatalf("replacement history = %+v", history[0])
	}
	if !strings.Contains(history[0].TextContent(), "只有摘要的压缩") {
		t.Fatalf("the summary body is missing: %q", history[0].TextContent())
	}
}

// TestParseZCodeToolResultCarriesFactsJSON pins the ZCode twin of the
// migrated-row facts: the identity facts ride the display part beside the
// legacy preview body, decodable, about the call the transcript recorded.
func TestParseZCodeToolResultCarriesFactsJSON(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	parsed, _ := parseFixtureZCodeSession(t, fixture, "sess-a")
	var result *parsedRow
	for i := range parsed.Rows {
		if parsed.Rows[i].Role == llm.RoleTool && parsed.Rows[i].ToolStepID == "call_1" {
			result = &parsed.Rows[i]
		}
	}
	if result == nil {
		t.Fatalf("no tool result for call_1: %+v", parsed.Rows)
	}
	msg, ok := state.ParseMessage(result.Role, result.Content, result.PartsJSON)
	if !ok || msg.ToolDisplay == nil || msg.ToolDisplay.FactsJSON == "" {
		t.Fatalf("tool display = %+v, want facts on a migrated ZCode row", msg.ToolDisplay)
	}
	facts, ok := tool.ParseCardFacts([]byte(msg.ToolDisplay.FactsJSON))
	if !ok {
		t.Fatalf("facts do not parse: %s", msg.ToolDisplay.FactsJSON)
	}
	if strings.TrimSpace(facts.Tool) == "" {
		t.Fatalf("facts = %+v, want the tool the transcript named", facts)
	}
}
