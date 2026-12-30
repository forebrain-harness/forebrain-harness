package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// newRecallFixture is the collector's end-to-end harness: a real state store,
// an agent workspace with one project scope, and a session born in a real
// project directory whose ProjectKey names that scope.
func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	projectKey := ProjectKey(cwd)
	root := roots.Scope(ProjectScopeOrSkip(t, projectKey))
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-main", "Main", state.SessionBirth{Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	collector, err := NewRecallCollector(store, roots)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, store, collector, projectKey
}

// ProjectScopeOrSkip wraps ProjectScope for fixtures: a key that does not
// resolve is a fixture bug, not an empty case.
func ProjectScopeOrSkip(t *testing.T, key string) Scope {
	t.Helper()
	scope, ok := ProjectScope(key)
	if !ok {
		t.Fatalf("fixture project key %q does not resolve", key)
	}
	return scope
}

func appendStoredMessage(t *testing.T, store *state.SessionStore, session string, msg llm.Message) {
	t.Helper()
	parts := state.MessagePartsJSON(msg, msg.TextContent())
	if _, err := store.AppendStructuredMessageForRun(context.Background(), session, "", strings.TrimSpace(msg.Role), msg.TextContent(), "", parts, "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
}

// freezeManifest seeds a session's frozen instruction pair the way pkg/run's
// freeze does, without pulling the run layer into the fixture.
func freezeManifest(t *testing.T, store *state.SessionStore, session, variant, instruction string, manifest *InstructionManifest) {
	t.Helper()
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	key := MemoryInstructionStateKey + "|" + variant
	if _, ok, err := store.FreezeSessionPromptStateWithManifest(context.Background(), session, key, instruction, key+MemoryInstructionManifestSuffix, string(encoded)); err != nil || !ok {
		t.Fatalf("freeze manifest pair: ok=%v err=%v", ok, err)
	}
}

func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message {
	t.Helper()
	msg := llm.AssistantMessage(nil, llm.ToolCall{ID: callID, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: arguments}})
	msg.Parts = []llm.ContentPart{llm.Text("calling")}
	return msg
}

func toolResult(t *testing.T, callID, text string) llm.Message {
	t.Helper()
	return llm.ToolResultMessage(callID, llm.Text(text))
}

// recallScopeRoot resolves the fixture's project or global memory root.
func recallScopeRoot(t *testing.T, roots Roots, projectKey string, global bool) string {
	t.Helper()
	if global {
		return roots.Scope(GlobalScope()).MemoryRoot
	}
	return roots.Scope(ProjectScopeOrSkip(t, projectKey)).MemoryRoot
}

func TestMemoryRecallTypesJSONShape(t *testing.T) {
	recall := MemoryRecall{
		Recalled: []RecalledEntry{{
			ID:     "r1",
			Scope:  RecallScopeProject,
			Path:   "memory_summary.md",
			Kind:   RecallKindSummary,
			Source: RecallSourceInjected,
			FirstSeen: RecallFirstSeen{
				At:        "2026-12-27T10:00:00Z",
				SessionID: "s-main",
				Agent:     RecallAgentMain,
			},
			Tokens:   42,
			Excerpt:  "first line",
			Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{{Number: 1, Text: "first line"}}},
		}},
		Cited: []CitationRecord{{
			RecalledID: "r1",
			Path:       "memory_summary.md",
			LineStart:  1,
			LineEnd:    2,
			Note:       "used the rule",
			At:         "2026-12-27T10:01:00Z",
			SessionID:  "s-main",
			Agent:      RecallAgentMain,
			Window: &CitationWindow{StartLine: 1, EndLine: 2, Lines: []RecallSnapshotLine{
				{Number: 1, Text: "first"}, {Number: 2, Text: "second"},
			}},
			Available: true,
		}},
		Counts:   RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []SessionRef{{ID: "s-main", Role: RecallRoleMain}},
	}
	encoded, err := json.Marshal(recall)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	assertKeys(t, decoded, "recalled", "cited", "counts", "sessions")
	recalled := decoded["recalled"].([]any)
	entry := recalled[0].(map[string]any)
	for _, key := range []string{"id", "scope", "path", "kind", "source", "first_seen", "tokens", "excerpt", "snapshot"} {
		if _, ok := entry[key]; !ok {
			t.Fatalf("recalled[] missing %q in %s", key, encoded)
		}
	}
	firstSeen := entry["first_seen"].(map[string]any)
	for _, key := range []string{"at", "session_id", "agent"} {
		if _, ok := firstSeen[key]; !ok {
			t.Fatalf("first_seen missing %q in %s", key, encoded)
		}
	}
	snapshot := entry["snapshot"].(map[string]any)
	if _, ok := snapshot["start_line"]; !ok {
		t.Fatalf("snapshot missing start_line in %s", encoded)
	}
	line := snapshot["lines"].([]any)[0].(map[string]any)
	for _, key := range []string{"number", "text"} {
		if _, ok := line[key]; !ok {
			t.Fatalf("snapshot line missing %q in %s", key, encoded)
		}
	}
	cited := decoded["cited"].([]any)
	record := cited[0].(map[string]any)
	for _, key := range []string{"recalled_id", "path", "line_start", "line_end", "note", "at", "session_id", "agent", "window", "available"} {
		if _, ok := record[key]; !ok {
			t.Fatalf("cited[] missing %q in %s", key, encoded)
		}
	}
	window := record["window"].(map[string]any)
	for _, key := range []string{"start_line", "end_line"} {
		if _, ok := window[key]; !ok {
			t.Fatalf("window missing %q in %s", key, encoded)
		}
	}
	windowLine := window["lines"].([]any)[0].(map[string]any)
	for _, key := range []string{"number", "text"} {
		if _, ok := windowLine[key]; !ok {
			t.Fatalf("window line missing %q in %s", key, encoded)
		}
	}
	counts := decoded["counts"].(map[string]any)
	for _, key := range []string{"recalled", "cited", "cited_percent"} {
		if _, ok := counts[key]; !ok {
			t.Fatalf("counts missing %q in %s", key, encoded)
		}
	}

	// Unavailable carries the reason and no window; empty optional fields are
	// omitted.
	unavailable := MemoryRecall{
		Recalled: []RecalledEntry{{ID: "r1", Scope: RecallScopeGlobal, Path: "global/MEMORY.md", Kind: RecallKindFile, Source: RecallSourceRead,
			FirstSeen: RecallFirstSeen{At: "2026-12-27T10:00:00Z", SessionID: "s", Agent: RecallAgentSubagent}, Tokens: 3}},
		Cited: []CitationRecord{{RecalledID: "r1", Path: "global/MEMORY.md", LineStart: 1, LineEnd: 1, At: "2026-12-27T10:01:00Z",
			SessionID: "s", Agent: RecallAgentSubagent, Available: false, UnavailableReason: "no source snapshot was recorded for this entry"}},
		Counts: RecallCounts{Recalled: 1, Cited: 0},
	}
	encoded, err = json.Marshal(unavailable)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	record = decoded["cited"].([]any)[0].(map[string]any)
	if _, ok := record["window"]; ok {
		t.Fatalf("unavailable citation carries a window: %s", encoded)
	}
	if _, ok := record["unavailable_reason"]; !ok {
		t.Fatalf("unavailable citation misses unavailable_reason: %s", encoded)
	}
	entry = decoded["recalled"].([]any)[0].(map[string]any)
	if _, ok := entry["snapshot"]; ok {
		t.Fatalf("empty snapshot is not omitted: %s", encoded)
	}
	if _, ok := entry["excerpt"]; ok {
		t.Fatalf("empty excerpt is not omitted: %s", encoded)
	}
	if _, ok := decoded["cited"].([]any)[0].(map[string]any)["available"]; !ok {
		t.Fatalf("available key must always be present: %s", encoded)
	}
}

func assertKeys(t *testing.T, decoded map[string]any, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("response missing %q", key)
		}
	}
}

func TestMemoryRecallNormalizerAliases(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const key = "-Users-ada-work-api"
	project := roots.Scope(ProjectScopeOrSkip(t, key)).MemoryRoot
	global := roots.Scope(GlobalScope()).MemoryRoot
	base := roots.Base()

	cases := []struct {
		name   string
		raw    string
		scope  ScopeKind
		path   string
		wantOK bool
	}{
		{"project relative", "MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"project note", "extensions/ad_hoc/notes/2026-01-01T00-00-00-a.md", ScopeProject, "extensions/ad_hoc/notes/2026-01-01T00-00-00-a.md", true},
		{"dot prefix", "./extensions/ad_hoc/notes/a.md", ScopeProject, "extensions/ad_hoc/notes/a.md", true},
		{"backslash form", `extensions\ad_hoc\notes\a.md`, ScopeProject, "extensions/ad_hoc/notes/a.md", true},
		{"global prefix", "global/MEMORY.md", ScopeGlobal, "MEMORY.md", true},
		{"global note", "global/extensions/ad_hoc/notes/a.md", ScopeGlobal, "extensions/ad_hoc/notes/a.md", true},
		{"absolute project root", project + "/memory_summary.md", ScopeProject, "memory_summary.md", true},
		{"absolute global root", global + "/rollout_summaries/x.md", ScopeGlobal, "rollout_summaries/x.md", true},
		{"absolute projects alias", base + "/projects/" + key + "/MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"relative projects alias", "projects/" + key + "/MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"absolute global alias", base + "/global/MEMORY.md", ScopeGlobal, "MEMORY.md", true},
		{"project skill refused", "skills/openclaw-7351-deploy/SKILL.md", "", "", false},
		{"global skill refused", "global/skills/openclaw-7351-deploy/SKILL.md", "", "", false},
		{"absolute project skill refused", project + "/skills/openclaw-7351-deploy/SKILL.md", "", "", false},
		{"absolute global skill refused", global + "/skills/x/SKILL.md", "", "", false},
		{"absolute projects alias skill refused", base + "/projects/" + key + "/skills/x/SKILL.md", "", "", false},
		{"bare skills dir refused", "skills", "", "", false},
		{"context checkpoint refused", "context/context-dev-316342ec.md", "", "", false},
		{"global context checkpoint refused", "global/context/context-dev-1.md", "", "", false},
		{"absolute context checkpoint refused", project + "/context/context-dev-316342ec.md", "", "", false},
		{"raw memories refused", "raw_memories.md", "", "", false},
		{"global candidates refused", "global_candidates.md", "", "", false},
		{"promotion candidates refused", "global/promotion_candidates.md", "", "", false},
		{"workspace diff refused", "phase2_workspace_diff.md", "", "", false},
		{"hidden entry refused", ".git/config", "", "", false},
		{"extension instructions allowed", "extensions/ad_hoc/instructions.md", ScopeProject, "extensions/ad_hoc/instructions.md", true},
		{"extension note allowed", "extensions/ad_hoc/notes/a.md", ScopeProject, "extensions/ad_hoc/notes/a.md", true},
		{"rollout recap allowed", "rollout_summaries/a.md", ScopeProject, "rollout_summaries/a.md", true},
		{"other project refused", base + "/projects/-Users-ada-other/MEMORY.md", "", "", false},
		{"relative other project refused", "projects/-Users-ada-other/MEMORY.md", "", "", false},
		{"escape refused", "../secrets.md", "", "", false},
		{"outside roots refused", "/etc/passwd", "", "", false},
		{"bare global dir refused", "global", "", "", false},
		{"empty refused", "   ", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope, path, ok := NormalizeMemoryPath(roots, key, tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("NormalizeMemoryPath(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if string(scope) != string(tc.scope) || path != tc.path {
				t.Fatalf("NormalizeMemoryPath(%q) = (%s, %s), want (%s, %s)", tc.raw, scope, path, tc.scope, tc.path)
			}
		})
	}
}

func TestMemoryRecallKindForPath(t *testing.T) {
	if got := RecallKindForPath("memory_summary.md"); got != RecallKindSummary {
		t.Fatalf("summary kind = %s", got)
	}
	if got := RecallKindForPath("extensions/ad_hoc/notes/a.md"); got != RecallKindNote {
		t.Fatalf("note kind = %s", got)
	}
	if got := RecallKindForPath("MEMORY.md"); got != RecallKindFile {
		t.Fatalf("file kind = %s", got)
	}
}

// TestMemoryRecallCollectInstruction reads back a frozen manifest: the
// injected entries are recalled, with the post-budget visible lines and the
// freeze instant as first-seen.
func TestMemoryRecallCollectInstruction(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope:  string(ScopeProject),
		Path:   "memory_summary.md",
		Kind:   RecallKindSummary,
		Source: RecallSourceInjected,
		Tokens: 9,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{
			{Number: 1, Text: "line one"},
			{Number: 2, Text: "line two"},
		}},
	}}}
	freezeManifest(t, collector.store, "s-main", "rct0|"+projectKey, "instruction bytes", manifest)

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d entries, want the one injected summary", len(recall.Recalled))
	}
	entry := recall.Recalled[0]
	if entry.Scope != string(ScopeProject) || entry.Path != "memory_summary.md" || entry.Kind != RecallKindSummary || entry.Source != RecallSourceInjected {
		t.Fatalf("entry fields wrong: %+v", entry)
	}
	if entry.FirstSeen.SessionID != "s-main" || entry.FirstSeen.Agent != RecallAgentMain || entry.FirstSeen.At == "" {
		t.Fatalf("first_seen wrong: %+v", entry.FirstSeen)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 2 || entry.Snapshot.Lines[1].Number != 2 {
		t.Fatalf("snapshot wrong: %+v", entry.Snapshot)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || recall.Counts.CitedPercent != 0 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
	if len(recall.Sessions) != 1 || recall.Sessions[0].ID != "s-main" || recall.Sessions[0].Role != RecallRoleMain {
		t.Fatalf("sessions wrong: %+v", recall.Sessions)
	}
}

// TestMemoryRecallCollectMemoriesRead counts a memories_read result: the
// returned content is the recalled content, anchored at the response's own
// start line.
func TestMemoryRecallCollectMemoriesRead(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"extensions/ad_hoc/notes/n1.md"}`, "c1"))
	result, err := json.Marshal(ReadResponse{Path: "extensions/ad_hoc/notes/n1.md", StartLineNumber: 3, Content: "third\nfourth", Truncated: false})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want 1: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Kind != RecallKindNote || entry.Source != RecallSourceRead {
		t.Fatalf("entry kind/source wrong: %+v", entry)
	}
	if entry.Snapshot == nil || entry.Snapshot.StartLine != 3 || entry.Snapshot.Lines[0].Number != 3 || entry.Snapshot.Lines[1].Number != 4 {
		t.Fatalf("snapshot anchors wrong: %+v", entry.Snapshot)
	}
}

// TestMemoryRecallCollectMemoriesSearch folds a search result: one entry per
// file even when several matches hit it, its snapshot the union of every shown
// match window so a citation into any of them can be placed.
func TestMemoryRecallCollectMemoriesSearch(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_search", `{"queries":["rule"]}`, "c1"))
	result, err := json.Marshal(SearchResponse{Queries: []string{"rule"}, Matches: []SearchMatch{
		{Path: "extensions/ad_hoc/notes/n1.md", MatchLineNumber: 2, ContentStartLineNumber: 1, Content: "one\ntwo\nthree"},
		{Path: "extensions/ad_hoc/notes/n1.md", MatchLineNumber: 5, ContentStartLineNumber: 4, Content: "four\nfive\nsix"},
		{Path: "global/MEMORY.md", MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "global line"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("recalled = %d, want one per matched file: %+v", len(recall.Recalled), recall.Recalled)
	}
	var note, globalFile *RecalledEntry
	for i := range recall.Recalled {
		switch recall.Recalled[i].Path {
		case "extensions/ad_hoc/notes/n1.md":
			note = &recall.Recalled[i]
		case "MEMORY.md":
			globalFile = &recall.Recalled[i]
		}
	}
	if note == nil || globalFile == nil {
		t.Fatalf("entries wrong: %+v", recall.Recalled)
	}
	if note.Scope != string(ScopeProject) || note.Source != RecallSourceSearch {
		t.Fatalf("note entry wrong: %+v", note)
	}
	if globalFile.Scope != string(ScopeGlobal) {
		t.Fatalf("global entry wrong: %+v", globalFile)
	}
	if note.Snapshot.StartLine != 1 || len(note.Snapshot.Lines) != 6 {
		t.Fatalf("note snapshot should union both match windows (lines 1-6): %+v", note.Snapshot)
	}
	appendStoredMessage(t, store, "s-main", citationMessage(t, "extensions/ad_hoc/notes/n1.md", 5, 5, "second window"))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].Window == nil ||
		len(recall.Cited[0].Window.Lines) != 1 || recall.Cited[0].Window.Lines[0].Text != "five" {
		t.Fatalf("citation into the second search window must be available: %+v", recall.Cited)
	}
}

// TestMemoryRecallCollectReadFile folds a generic read_file whose path names
// a memory root and whose result carries absolute-numbered lines; a
// non-memory path is not recalled.
func TestMemoryRecallCollectReadFile(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false) + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 5})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", "1| alpha\n2| beta\n\nnote: this read was shortened to the 20000-token budget: lines 1-2 are shown."))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"/etc/hosts"}`, "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", "1| localhost"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want only the memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Path != "MEMORY.md" || entry.Source != RecallSourceRead || entry.Snapshot.Lines[1].Text != " beta" {
		t.Fatalf("memory read entry wrong: %+v", entry)
	}
}

// TestMemoryRecallCollectShellGrep covers both FilterGrep output shapes: raw
// `file:line:text` lines and the grouped form with its sampling caps. Only the
// shown hits count, and only paths that resolve into a memory root.
func TestMemoryRecallCollectShellGrep(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false)
	shellArgs := func(command string) string {
		encoded, err := json.Marshal(map[string]any{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", shellArgs("grep -rn standalone "+memoryPath), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1",
		memoryPath+"/MEMORY.md:4:standalone rule here\n"+memoryPath+"/memory_summary.md:2:also standalone\n"))
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("raw shape: recalled = %d, want 2: %+v", len(recall.Recalled), recall.Recalled)
	}
	for _, entry := range recall.Recalled {
		if entry.Source != RecallSourceSearch {
			t.Fatalf("grep entries are search-sourced: %+v", entry)
		}
	}

	// Grouped shape: the per-file header names the sampled hits; the `… more`
	// tails are counts, not hits, and a non-memory path is skipped.
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", shellArgs("grep -rn standalone "+memoryPath+" /etc"), "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2",
		"3 matches in 2 files\n"+
			fmt.Sprintf("%s (2)\n", memoryPath+"/MEMORY.md")+
			"  7: grouped hit one\n"+
			"  9: grouped hit two\n"+
			"  … +1 more matches\n"+
			"/etc/hosts (1)\n"+
			"  3: nameserver\n"))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("grouped shape: recalled = %d, want the same 2 memory files: %+v", len(recall.Recalled), recall.Recalled)
	}
	var summaryEntry *RecalledEntry
	for i := range recall.Recalled {
		if recall.Recalled[i].Path == "memory_summary.md" {
			summaryEntry = &recall.Recalled[i]
		}
	}
	if summaryEntry == nil || summaryEntry.Excerpt != "also standalone" {
		t.Fatalf("grep excerpt should name the shown hit: %+v", summaryEntry)
	}

	// A non-grep shell result is not grep evidence at all.
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", shellArgs("echo "+memoryPath+"/MEMORY.md:4:standalone rule here"), "c3"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c3", memoryPath+"/MEMORY.md:4:standalone rule here"))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("echo must not count: recalled = %d", len(recall.Recalled))
	}
}

// TestMemoryRecallSkillsExcluded pins the boundary: an authored skill lives
// inside a scope root's skills/ subtree, yet it is a skill, not a memory file.
// No way of reading or citing it — memories_search, memories_read, a generic
// read_file, a shell grep hit or a citation — makes it a recalled entry.
func TestMemoryRecallSkillsExcluded(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	skillPath := "skills/openclaw-7351-deploy/SKILL.md"

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_search", `{"queries":["deploy"]}`, "c1"))
	searchResult, err := json.Marshal(SearchResponse{Queries: []string{"deploy"}, Matches: []SearchMatch{
		{Path: skillPath, MatchLineNumber: 3, ContentStartLineNumber: 1, Content: "---\nname: openclaw-7351-deploy\ndescription: deploy"},
		{Path: "MEMORY.md", MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "registry line"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(searchResult)))

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"`+skillPath+`"}`, "c2"))
	readResult, err := json.Marshal(ReadResponse{Path: skillPath, StartLineNumber: 1, Content: "skill body"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(readResult)))

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"`+memoryRoot+"/"+skillPath+`"}`, "c3"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c3", "1| skill body"))

	shellArgs, err := json.Marshal(map[string]any{"command": "grep -rn deploy " + memoryRoot + "/skills"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(shellArgs), "c4"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c4", memoryRoot+"/"+skillPath+":3:description: deploy\n"))

	appendStoredMessage(t, store, "s-main", citationMessage(t, skillPath, 1, 3, "skill used"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Path != "MEMORY.md" {
		t.Fatalf("recalled = %+v, want only the memory registry read", recall.Recalled)
	}
	if len(recall.Cited) != 0 {
		t.Fatalf("a skill citation must be dropped: %+v", recall.Cited)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || recall.Counts.CitedPercent != 0 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
}

// TestMemoryRecallNonMemoryArtifactsExcluded pins the whitelist: a memory root
// also carries context-save checkpoints, consolidation working files and the
// repository's own bookkeeping, and none of them is a memory file — reading or
// citing one never puts it in the recall view.
func TestMemoryRecallNonMemoryArtifactsExcluded(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	checkpoint := "context/context-dev-316342ec.md"

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_search", `{"queries":["progress"]}`, "c1"))
	searchResult, err := json.Marshal(SearchResponse{Queries: []string{"progress"}, Matches: []SearchMatch{
		{Path: checkpoint, MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "# Session Context"},
		{Path: "raw_memories.md", MatchLineNumber: 2, ContentStartLineNumber: 1, Content: "raw capture"},
		{Path: "MEMORY.md", MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "registry line"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(searchResult)))

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"`+checkpoint+`"}`, "c2"))
	readResult, err := json.Marshal(ReadResponse{Path: checkpoint, StartLineNumber: 1, Content: "# Session Context"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(readResult)))

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"`+memoryRoot+"/"+checkpoint+`"}`, "c3"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c3", "1| # Session Context"))

	appendStoredMessage(t, store, "s-main", citationMessage(t, checkpoint, 1, 1, "checkpoint used"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Path != "MEMORY.md" {
		t.Fatalf("recalled = %+v, want only the memory registry read", recall.Recalled)
	}
	if len(recall.Cited) != 0 {
		t.Fatalf("a checkpoint citation must be dropped: %+v", recall.Cited)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || recall.Counts.CitedPercent != 0 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
}

// TestMemoryRecallFileToolsNeverReadWorkspacePathsAsMemory pins the rule that
// memory files exist only under FOREBRAIN_HOME: a generic file tool addresses
// the session's own filesystem, so a relative path from read_file or a shell
// grep hit names a project-workspace file and is never a recalled memory —
// even when that workspace holds a file named like a memory file.
func TestMemoryRecallFileToolsNeverReadWorkspacePathsAsMemory(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"MEMORY.md"}`, "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", "1| workspace file"))

	shellArgs, err := json.Marshal(map[string]any{"command": "grep -rn rule MEMORY.md extensions"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(shellArgs), "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2",
		"MEMORY.md:1:workspace rule\nextensions/ad_hoc/notes/ws.md:2:workspace note\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 0 || recall.Counts.Recalled != 0 {
		t.Fatalf("project-workspace paths must not be recalled: %+v", recall.Recalled)
	}
}

// TestMemoryRecallCollectListExcluded pins the boundary: memories_list returns
// paths only, so it is never a recalled entry.
func TestMemoryRecallCollectListExcluded(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_list", `{}`, "c1"))
	result, err := json.Marshal(ListResponse{Entries: []Entry{{Path: "MEMORY.md", EntryType: EntryFile}}})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 0 || recall.Counts.Recalled != 0 {
		t.Fatalf("memories_list must not recall: %+v", recall.Recalled)
	}
}

// TestMemoryRecallSubagentTree walks parent_session_id: the child's reads are
// recalled with subagent attribution, and both sessions appear in the refs.
func TestMemoryRecallSubagentTree(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	if err := store.EnsureAt(ctx, "s-sub", "explore agent", state.SessionBirth{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "s-sub", "s-main"); err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-sub", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c9"))
	result, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: "registry line"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-sub", toolResult(t, "c9", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the subagent's read", len(recall.Recalled))
	}
	if recall.Recalled[0].FirstSeen.Agent != RecallAgentSubagent || recall.Recalled[0].FirstSeen.SessionID != "s-sub" {
		t.Fatalf("attribution wrong: %+v", recall.Recalled[0].FirstSeen)
	}
	if len(recall.Sessions) != 2 || recall.Sessions[0].Role != RecallRoleMain || recall.Sessions[1].Role != RecallRoleSubagent || recall.Sessions[1].Name != "explore agent" {
		t.Fatalf("session refs wrong: %+v", recall.Sessions)
	}
}

// TestMemoryRecallDedupe merges every duplicate arrival of one file into one
// entry: two reads plus a grep hit plus an injection stay one recalled entry
// with the earliest arrival's shape.
func TestMemoryRecallDedupe(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeProject), Path: "MEMORY.md", Kind: RecallKindFile, Source: RecallSourceInjected, Tokens: 5,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{{Number: 1, Text: "registry line"}}},
	}}}
	freezeManifest(t, collector.store, "s-main", "rb0|"+projectKey, "i", manifest)
	for _, callID := range []string{"c1", "c2"} {
		appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, callID))
		result, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: "registry line"})
		if err != nil {
			t.Fatal(err)
		}
		appendStoredMessage(t, store, "s-main", toolResult(t, callID, string(result)))
	}
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", fmt.Sprintf(`{"command":"grep -rn rule %q"}`, memoryPath), "c3"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c3", memoryPath+"/MEMORY.md:1:registry line\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want one deduped entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	if recall.Recalled[0].Source != RecallSourceInjected {
		t.Fatalf("earliest arrival (the injection) should win: %+v", recall.Recalled[0])
	}
}

// TestMemoryRecallSnapshotLimits bounds what one entry stores: a huge read
// collapses to the capped window, and every line stays within the line cap.
func TestMemoryRecallSnapshotLimits(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"))
	var lines []string
	for i := 1; i <= RecallMaxSnapshotLines+200; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	result, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: strings.Join(lines, "\n")})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(result)))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"extensions/ad_hoc/notes/long.md"}`, "c2"))
	result, err = json.Marshal(ReadResponse{Path: "extensions/ad_hoc/notes/long.md", StartLineNumber: 1, Content: strings.Repeat("x", RecallMaxLineRunes+500)})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("recalled = %d", len(recall.Recalled))
	}
	for _, entry := range recall.Recalled {
		if entry.Snapshot == nil {
			t.Fatalf("entry %s lost its snapshot", entry.Path)
		}
		if len(entry.Snapshot.Lines) > RecallMaxSnapshotLines {
			t.Fatalf("snapshot unbounded: %d lines", len(entry.Snapshot.Lines))
		}
		for _, line := range entry.Snapshot.Lines {
			if len([]rune(line.Text)) > RecallMaxLineRunes+1 {
				t.Fatalf("line unbounded: %d runes", len([]rune(line.Text)))
			}
		}
	}
}

func citationMessage(t *testing.T, path string, start, end int, note string) llm.Message {
	t.Helper()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	msg.MemoryCitation = &llm.MemoryCitation{Entries: []llm.MemoryCitationEntry{{Path: path, LineStart: start, LineEnd: end, Note: note}}}
	return msg
}

func manifestWithLines(start, end int) *InstructionManifest {
	lines := make([]RecallSnapshotLine, 0, end-start+1)
	for i := start; i <= end; i++ {
		lines = append(lines, RecallSnapshotLine{Number: i, Text: fmt.Sprintf("line %d", i)})
	}
	return &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeProject), Path: "memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
		Snapshot: &RecallSnapshot{StartLine: start, Lines: lines},
	}}}
}

// TestMemoryRecallCitationMatchedAndClamped covers the citation contract: a
// matched citation carries its window; a range partly off the snapshot clamps
// to the shown lines; a wholly unseen range is honest unavailable; a
// fabricated path is dropped without any output field; and counts count
// entries, not records.
func TestMemoryRecallCitationMatchedAndClamped(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "rc0|"+projectKey, "i", manifestWithLines(1, 4))

	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 1, 2, "used intro"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 4, 6, "clamped tail"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 40, 44, "unseen"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "made_up_file.md", 1, 1, "fabricated"))
	// An identical re-citation (same path, range and note) later in the same
	// session adds nothing.
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 1, 2, "used intro"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Counts.Recalled != 1 {
		t.Fatalf("recalled = %+v", recall.Recalled)
	}
	if len(recall.Cited) != 3 {
		t.Fatalf("cited = %d records, want 3 (fabricated dropped, re-citation deduped): %+v", len(recall.Cited), recall.Cited)
	}
	var clamped, unseen *CitationRecord
	for i := range recall.Cited {
		switch recall.Cited[i].Note {
		case "used intro":
			if i > 0 {
				t.Fatalf("re-citation leaked a second record: %+v", recall.Cited[i])
			}
		case "clamped tail":
			clamped = &recall.Cited[i]
		case "unseen":
			unseen = &recall.Cited[i]
		}
	}
	if clamped == nil || !clamped.Available || clamped.Window.StartLine != 4 || clamped.Window.EndLine != 4 {
		t.Fatalf("clamped window wrong: %+v", clamped)
	}
	if unseen == nil || unseen.Available || unseen.Window != nil || unseen.UnavailableReason == "" {
		t.Fatalf("unseen range must be honest unavailable: %+v", unseen)
	}
	if recall.Cited[0].RecalledID != recall.Recalled[0].ID {
		t.Fatalf("cited records must reference the recalled id: %+v vs %+v", recall.Cited[0], recall.Recalled[0])
	}
	if recall.Counts.Cited != 1 || recall.Counts.CitedPercent != 100 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
}

// TestMemoryRecallCitationUsesLaterSearchWindow reproduces the production gap
// where a budget-cut injected summary (lines 77-120 hidden) is followed by a
// memories_search window showing lines 79-85: a citation into 80-84 names lines
// the model actually saw, while a line outside every shown window stays honest.
func TestMemoryRecallCitationUsesLaterSearchWindow(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	var injected []RecallSnapshotLine
	for _, n := range []int{1, 2, 3, 4, 75, 76, 121, 122} {
		injected = append(injected, RecallSnapshotLine{Number: n, Text: fmt.Sprintf("injected line %d", n)})
	}
	freezeManifest(t, collector.store, "s-main", "rws|"+projectKey, "i", &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeProject), Path: "memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: injected},
	}}})

	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_search", `{"queries":["openclaw"]}`, "c-search"))
	searchLines := make([]string, 0, 7)
	for n := 79; n <= 85; n++ {
		searchLines = append(searchLines, fmt.Sprintf("search line %d", n))
	}
	result, err := json.Marshal(SearchResponse{Queries: []string{"openclaw"}, Matches: []SearchMatch{{
		Path: "memory_summary.md", MatchLineNumber: 82, ContentStartLineNumber: 79, Content: strings.Join(searchLines, "\n"),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c-search", string(result)))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 80, 84, "rules used"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 78, 78, "never shown"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Source != RecallSourceInjected {
		t.Fatalf("one injected-first recalled entry expected: %+v", recall.Recalled)
	}
	byNumber := map[int]string{}
	for _, line := range recall.Recalled[0].Snapshot.Lines {
		byNumber[line.Number] = line.Text
	}
	if byNumber[75] != "injected line 75" || byNumber[80] != "search line 80" || byNumber[78] != "" {
		t.Fatalf("merged snapshot must union both sources without gap lines: %+v", recall.Recalled[0].Snapshot)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited records = %d, want 2: %+v", len(recall.Cited), recall.Cited)
	}
	var shown, unseen CitationRecord
	for _, record := range recall.Cited {
		switch record.LineStart {
		case 80:
			shown = record
		case 78:
			unseen = record
		}
	}
	if shown.LineStart != 80 || !shown.Available || shown.Window == nil || shown.Window.StartLine != 80 || shown.Window.EndLine != 84 || len(shown.Window.Lines) != 5 {
		t.Fatalf("citation into later search window unavailable: %+v", shown)
	}
	if unseen.LineStart != 78 || unseen.Available || unseen.Window != nil || unseen.UnavailableReason == "" {
		t.Fatalf("never-shown gap line must stay honest unavailable: %+v", unseen)
	}
}

// TestMemoryRecallCitationAliasMatch matches a citation written in the tools'
// global addressing against the entry the manifest injected. The manifest
// names a global entry the way its writer does — readSummaryWithManifest
// (pkg/memory/instruction.go) prefixes the global scope's summary path with
// `global/` — so the fixture uses the writer's own shape.
func TestMemoryRecallCitationAliasMatch(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	manifest := &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeGlobal), Path: "global/memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{{Number: 1, Text: "global rule"}}},
	}}}
	freezeManifest(t, collector.store, "s-main", "rg0|global", "i", manifest)
	appendStoredMessage(t, store, "s-main", citationMessage(t, "global/memory_summary.md", 1, 1, "global rule used"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Counts.CitedPercent != 100 {
		t.Fatalf("alias citation must match: %+v", recall)
	}
}

// TestMemoryRecallCitationSubagentAttributionAndRecitation keeps one record
// per (range, note) per citing session: the same citation from main and its
// subagent are two records with their own attribution, a repeat inside one
// session adds nothing.
func TestMemoryRecallCitationSubagentAttributionAndRecitation(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	if err := store.EnsureAt(ctx, "s-sub", "the worker", state.SessionBirth{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "s-sub", "s-main"); err != nil {
		t.Fatal(err)
	}
	freezeManifest(t, collector.store, "s-main", "rs0|"+projectKey, "i", manifestWithLines(1, 2))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "memory_summary.md", 1, 1, "the rule"))
	appendStoredMessage(t, store, "s-sub", citationMessage(t, "memory_summary.md", 1, 1, "the rule"))
	appendStoredMessage(t, store, "s-sub", citationMessage(t, "memory_summary.md", 1, 1, "the rule"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited = %d, want one per citing session: %+v", len(recall.Cited), recall.Cited)
	}
	agents := map[string]string{}
	for _, record := range recall.Cited {
		agents[record.Agent] = record.SessionID
	}
	if agents[RecallAgentMain] != "s-main" || agents[RecallAgentSubagent] != "s-sub" {
		t.Fatalf("attribution wrong: %+v", recall.Cited)
	}
	if recall.Counts.Cited != 1 || recall.Counts.CitedPercent != 100 {
		t.Fatalf("one cited entry of one recalled: %+v", recall.Counts)
	}
}

// TestRecallBackfillsMissingCitationPartRows reproduces the production state
// of rows a partial writer stored before the citation merge: they carry the
// report_memory_citations tool call (with both valid and refused entries) but
// no memory_citation part. Recall and the footer both count cited from that
// part, so without a backfill they report 0 cited forever. The collector's
// read must repair the stored part once, validate through the shared
// validator, and stay idempotent.
func TestRecallBackfillsMissingCitationPartRows(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "rb0|"+projectKey, "i", manifestWithLines(1, 4))

	partial := llm.AssistantMessage(nil)
	partial.ToolCalls = []llm.ToolCall{{
		ID:   "call-cite-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name: MemoryCitationToolName,
			Arguments: `{"entries":[
				{"path":"memory_summary.md","line_start":1,"line_end":2,"note":"used intro"},
				{"path":"","line_start":1,"line_end":1,"note":"refused"}
			]}`,
		},
	}}
	appendStoredMessage(t, store, "s-main", partial)

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 1 || len(recall.Cited) != 1 {
		t.Fatalf("expected 1 cited / 1 recalled after backfill, got %+v (cited=%+v)", recall.Counts, recall.Cited)
	}

	countParts := func() int {
		rows, err := store.ListAllMessages(ctx, "s-main", 0)
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, row := range rows {
			total += strings.Count(row.PartsJSON, `"`+state.PartTypeMemoryCitation+`"`)
		}
		return total
	}
	if got := countParts(); got != 1 {
		t.Fatalf("stored rows should hold exactly 1 memory_citation part, got %d", got)
	}

	// A second read neither duplicates the part nor changes the counts.
	again, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if again.Counts.Cited != 1 || countParts() != 1 {
		t.Fatalf("backfill not idempotent: counts=%+v parts=%d", again.Counts, countParts())
	}
}

// TestMemoryRecallCitationZeroCited keeps the empty case honest: recalled
// without any citation stays zero-cited at zero percent.
func TestMemoryRecallCitationZeroCited(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	freezeManifest(t, collector.store, "s-main", "rz0|"+projectKey, "i", manifestWithLines(1, 2))
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 0 || recall.Counts.CitedPercent != 0 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
	if len(recall.Cited) != 0 {
		t.Fatalf("cited should be empty: %+v", recall.Cited)
	}
}

// TestMemoryRecallForeignSessionRefused keeps the tenant boundary: another
// primary agent's session is not collectible.
func TestMemoryRecallForeignSessionRefused(t *testing.T) {
	ctx, _, collector, _ := newRecallFixture(t)
	if _, err := collector.Collect(ctx, "ghost"); err == nil {
		t.Fatalf("an unknown session must refuse")
	}
}

// TestMemoryRecallCountsPercentRounding pins the half-away-from-zero rule.
func TestMemoryRecallCountsPercentRounding(t *testing.T) {
	cases := []struct {
		recalled, cited, want int
	}{
		{0, 0, 0},
		{1, 0, 0},
		{2, 1, 50},
		{8, 1, 13}, // 12.5 rounds half away from zero
		{3, 2, 67}, // 66.67
		{6, 1, 17}, // 16.67
		{4, 3, 75}, // 75
	}
	for _, tc := range cases {
		records := make([]CitationRecord, 0, tc.cited)
		for i := 0; i < tc.cited; i++ {
			records = append(records, CitationRecord{RecalledID: "r" + strconv.Itoa(i+1)})
		}
		if got := countsOf(tc.recalled, records); got.CitedPercent != tc.want || got.Recalled != tc.recalled || got.Cited != tc.cited {
			t.Fatalf("countsOf(%d, %d cited entries) = %+v, want percent %d", tc.recalled, tc.cited, got, tc.want)
		}
	}
}

// TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead drives the
// real manifest writer: a global summary is recorded under the writer's own
// `global/memory_summary.md` path. The collector must key it as the bare path
// under the global scope, so citations written in the tools' global
// addressing (relative or absolute) match it, and a later memories_read of
// the same file unions into the one entry instead of splitting it in two.
func TestMemoryRecallGlobalSummaryManifestKeyMatchesCitationAndRead(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	globalRoot := collector.roots.Scope(GlobalScope())
	if err := os.MkdirAll(globalRoot.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SummaryPath(globalRoot), []byte("global rule one\nglobal rule two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, entry, err := readSummaryWithManifest(globalRoot, ScopeGlobal, globalSummaryBudgets())
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil || entry.Scope != string(ScopeGlobal) || entry.Path != "global/memory_summary.md" {
		t.Fatalf("the manifest writer must name the global summary under global/: %+v", entry)
	}
	freezeManifest(t, collector.store, "s-main", "gs|"+projectKey, "i", &InstructionManifest{Entries: []ManifestEntry{*entry}})

	appendStoredMessage(t, store, "s-main", citationMessage(t, "global/memory_summary.md", 1, 2, "relative global path"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, globalRoot.MemoryRoot+"/memory_summary.md", 1, 1, "absolute global path"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one injected global summary: %+v", len(recall.Recalled), recall.Recalled)
	}
	recalled := recall.Recalled[0]
	if recalled.Scope != string(ScopeGlobal) || recalled.Path != "memory_summary.md" || recalled.Kind != RecallKindSummary || recalled.Source != RecallSourceInjected {
		t.Fatalf("global manifest entry keyed wrong: %+v", recalled)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited = %d, want both citations matched: %+v", len(recall.Cited), recall.Cited)
	}
	for _, record := range recall.Cited {
		if !record.Available || record.Window == nil || record.RecalledID != recalled.ID {
			t.Fatalf("citation into the global summary must be available: %+v", record)
		}
	}
	if recall.Counts.Recalled != 1 || recall.Counts.Cited != 1 || recall.Counts.CitedPercent != 100 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}

	// A manifest row whose declared scope disagrees with the scope its path
	// normalizes to is skipped, never booked to the wrong ledger: this one
	// declares global but names a project-relative file.
	freezeManifest(t, collector.store, "s-main", "gs-mismatch|"+projectKey, "i", &InstructionManifest{Entries: []ManifestEntry{{
		Scope: string(ScopeGlobal), Path: "MEMORY.md", Kind: RecallKindFile, Source: RecallSourceInjected,
		Snapshot: &RecallSnapshot{StartLine: 1, Lines: []RecallSnapshotLine{{Number: 1, Text: "project registry"}}},
	}}})
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("cross-scope manifest entry must be skipped: %+v", recall.Recalled)
	}

	// A later memories_read of the same global file is the same recalled
	// entry, not a second one keyed `global|global/...`.
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"global/memory_summary.md"}`, "c-read"))
	readResult, err := json.Marshal(ReadResponse{Path: "global/memory_summary.md", StartLineNumber: 1, Content: "global rule one\nglobal rule two\nglobal rule three"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c-read", string(readResult)))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d after the memories_read, want the single merged global entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	if recall.Recalled[0].Source != RecallSourceInjected {
		t.Fatalf("the earlier injected arrival must keep the source: %+v", recall.Recalled[0])
	}
	byNumber := map[int]string{}
	for _, line := range recall.Recalled[0].Snapshot.Lines {
		byNumber[line.Number] = line.Text
	}
	if len(byNumber) != 3 || byNumber[1] != "global rule one" || byNumber[3] != "global rule three" {
		t.Fatalf("snapshot union wrong: %+v", recall.Recalled[0].Snapshot)
	}
}

// TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation drives the real
// pending-note writer: a global note's manifest entry carries the writer's
// `global/extensions/...` path with the global scope. The collector must key
// it as the bare `extensions/...` path under the global scope so a citation
// in the tools' global addressing still matches it.
func TestMemoryRecallGlobalPendingNoteManifestKeyMatchesCitation(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	globalRoot := collector.roots.Scope(GlobalScope())
	notesDir := filepath.Join(globalRoot.MemoryRoot, filepath.FromSlash(AdHocNotesDir))
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "n1.md"), []byte("global note rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, entries := renderPendingNotesSectionWithManifest(collector.roots, projectKey, false)
	if len(entries) != 1 || entries[0].Scope != string(ScopeGlobal) || entries[0].Path != "global/extensions/ad_hoc/notes/n1.md" {
		t.Fatalf("the pending-note writer must name the global note under global/: %+v", entries)
	}
	freezeManifest(t, collector.store, "s-main", "gn|"+projectKey, "i", &InstructionManifest{Entries: entries})

	appendStoredMessage(t, store, "s-main", citationMessage(t, "global/extensions/ad_hoc/notes/n1.md", 1, 1, "global note used"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one global note: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Scope != string(ScopeGlobal) || entry.Path != "extensions/ad_hoc/notes/n1.md" || entry.Kind != RecallKindNote {
		t.Fatalf("global pending note keyed wrong: %+v", entry)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].RecalledID != entry.ID || recall.Counts.Cited != 1 {
		t.Fatalf("citation into the global pending note must match: cited=%+v counts=%+v", recall.Cited, recall.Counts)
	}
}

// TestMemoryRecallNormalizeFoldsDotDotInsideRoots pins the alias map's `..`
// folding: a path the file tools resolve to a real memory file (filepath.Join
// collapses `sub/..`) must key the same normalized path, and one that escapes
// the root must stay refused.
func TestMemoryRecallNormalizeFoldsDotDotInsideRoots(t *testing.T) {
	roots, err := ResolveRootsForAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const key = "-Users-ada-work-api"
	project := roots.Scope(ProjectScopeOrSkip(t, key)).MemoryRoot
	base := roots.Base()

	cases := []struct {
		name   string
		raw    string
		scope  ScopeKind
		path   string
		wantOK bool
	}{
		{"relative dot-dot inside root", "sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"absolute dot-dot inside root", project + "/sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"extensions dot-dot to registry", "extensions/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"absolute projects alias dot-dot", base + "/projects/" + key + "/sub/../MEMORY.md", ScopeProject, "MEMORY.md", true},
		{"relative escape refused", "../MEMORY.md", "", "", false},
		{"nested escape refused", "a/../../b", "", "", false},
		{"escape out of extensions refused", "extensions/../../global/MEMORY.md", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope, path, ok := NormalizeMemoryPath(roots, key, tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("NormalizeMemoryPath(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if string(scope) != string(tc.scope) || path != tc.path {
				t.Fatalf("NormalizeMemoryPath(%q) = (%s, %s), want (%s, %s)", tc.raw, scope, path, tc.scope, tc.path)
			}
		})
	}
}

// TestMemoryRecallReadFileBudgetNotePrefixIsSkipped pins the read_file result
// shape the tool actually writes: a budget note line IN FRONT of the numbered
// content. The note is not file content and must not stop the numbered block
// from being collected; a `|` inside a file line stays in the line's text.
func TestMemoryRecallReadFileBudgetNotePrefixIsSkipped(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false) + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 5})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1",
		"note: this read was shortened to the 25000-token budget for one read "+
			"(the window asked for is 40000 tokens): lines 1-2 are shown, 2 of the 5 lines asked for; "+
			"the rest starts at offset 2.\n\n"+
			"1|rule alpha\n2|rule beta|with pipe\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one read memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Scope != string(ScopeProject) || entry.Path != "MEMORY.md" || entry.Source != RecallSourceRead {
		t.Fatalf("entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 2 {
		t.Fatalf("numbered lines behind the budget note were lost: %+v", entry.Snapshot)
	}
	if entry.Snapshot.StartLine != 1 ||
		entry.Snapshot.Lines[0].Number != 1 || entry.Snapshot.Lines[0].Text != "rule alpha" ||
		entry.Snapshot.Lines[1].Number != 2 || entry.Snapshot.Lines[1].Text != "rule beta|with pipe" {
		t.Fatalf("snapshot lines wrong: %+v", entry.Snapshot.Lines)
	}
}

// TestMemoryRecallReadFileKeepsPrefixedLineNumbers pins that a read's snapshot
// carries the absolute numbers its own line prefixes show: a gap between what
// read_file rendered stays a gap instead of being filled by a running counter.
func TestMemoryRecallReadFileKeepsPrefixedLineNumbers(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryPath := recallScopeRoot(t, collector.roots, projectKey, false) + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"file_path": memoryPath})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", "1|first rule\n4|fourth rule\n"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want 1: %+v", len(recall.Recalled), recall.Recalled)
	}
	snapshot := recall.Recalled[0].Snapshot
	if snapshot == nil || len(snapshot.Lines) != 2 || snapshot.StartLine != 1 {
		t.Fatalf("snapshot wrong: %+v", snapshot)
	}
	if snapshot.Lines[0].Number != 1 || snapshot.Lines[0].Text != "first rule" || snapshot.Lines[1].Number != 4 || snapshot.Lines[1].Text != "fourth rule" {
		t.Fatalf("a gap between shown line numbers must survive the snapshot: %+v", snapshot.Lines)
	}
}

// TestMemoryRecallUncitedExcerptShowsShownPassage reproduces the 2026-12-28
// failure: a memories_search window starting on a blank line put only its
// first non-blank line ("## 规则…") into Excerpt, so an uncited entry's Result
// block drew one line instead of the passage the model actually saw.
func TestMemoryRecallUncitedExcerptShowsShownPassage(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	const rel = "extensions/ad_hoc/notes/2026-11-20T03-46-22-generated-files-malformed-fix-by-model-correction.md"
	content := "\n## 规则（owner 2026-11-20 拍板）\n" +
		"模型返回的 `<generated_files>` 块被写坏（某条丢了 `<file path=\"...\"/>` 开标签/路径前缀）时，owner 要的兜底是：\n" +
		"1. 系统提示词里给出**多文件**的 `<generated_files>` 示例（原来只有一行 file 标签）；\n" +
		"2. 在 responses 通道判定 `malformed=true` 就**自动再发起一轮续聊**，提醒模型并要求它重报有效格式的块。\n\n" +
		"owner 原话：「我把上面的改动都已经回滚，按下面的新方案实施」。被回滚的是我先前那版「用块内已知目录 + 残片末级文件名重建绝对路径」的纯文本兜底。"
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_search", `{"queries":["generated_files"]}`, "c1"))
	result, err := json.Marshal(map[string]any{
		"queries": []string{"generated_files"},
		"matches": []map[string]any{{
			"path": rel, "match_line_number": 5, "content_start_line_number": 2, "content": content,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(result)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want 1", len(recall.Recalled))
	}
	entry := recall.Recalled[0]
	for _, want := range []string{
		"## 规则（owner 2026-11-20 拍板）",
		"模型返回的 `<generated_files>` 块被写坏",
		"1. 系统提示词里给出**多文件**的",
		"2. 在 responses 通道判定 `malformed=true`",
		"owner 原话：「我把上面的改动都已经回滚，按下面的新方案实施」",
	} {
		if !strings.Contains(entry.Excerpt, want) {
			t.Fatalf("excerpt missing %q; excerpt = %q", want, entry.Excerpt)
		}
	}
	// Lines outside the search window never entered context: never drawn.
	for _, absent := range []string{"# generated_files 写坏", "## 为什么", "## 适用范围"} {
		if strings.Contains(entry.Excerpt, absent) {
			t.Fatalf("excerpt drew unseen line %q: %q", absent, entry.Excerpt)
		}
	}

	// A later full read unions into Snapshot; Excerpt follows the merged snapshot.
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"`+rel+`","line_offset":1}`, "c2"))
	readJSON, err := json.Marshal(ReadResponse{
		Path: rel, StartLineNumber: 1,
		Content: "# generated_files 写坏：宁可续聊让模型重报，也别在解析层猜路径\n\n" + strings.TrimPrefix(content, "\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(readJSON)))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	entry = recall.Recalled[0]
	if !strings.HasPrefix(entry.Excerpt, "# generated_files 写坏") || !strings.Contains(entry.Excerpt, "模型返回的 `<generated_files>`") {
		t.Fatalf("merged excerpt should follow merged snapshot from line 1: %q", entry.Excerpt)
	}
}

func TestMemoryRecallExcerptOfBounds(t *testing.T) {
	if got := excerptOf([]string{"", "  ", ""}); got != "" {
		t.Fatalf("all-blank excerpt = %q, want empty", got)
	}
	var lines []string
	for i := 1; i <= 15; i++ {
		lines = append(lines, strconv.Itoa(i))
	}
	got := excerptOf(lines)
	wantLines := make([]string, 10)
	for i := range wantLines {
		wantLines[i] = strconv.Itoa(i + 1)
	}
	if got != strings.Join(wantLines, "\n") {
		t.Fatalf("excerpt lines = %q, want first 10 lines %q", got, strings.Join(wantLines, "\n"))
	}
	long := strings.Repeat("汉", 240+20)
	got = excerptOf([]string{"", long, "", "kept interior blank below"})
	parts := strings.Split(got, "\n")
	if len(parts) != 3 || parts[1] != "" {
		t.Fatalf("interior blank line must survive, got %q", got)
	}
	if r := []rune(parts[0]); len(r) != 240+1 || r[len(r)-1] != '…' {
		t.Fatalf("excerpt line not capped at 240 runes: len=%d", len(r))
	}
}

func TestMemoryRecallManifestExcerptComesFromSnapshot(t *testing.T) {
	ctx, store, collector, _ := newRecallFixture(t)
	lines := []RecallSnapshotLine{
		{Number: 4, Text: ""},
		{Number: 5, Text: "visible rule one"},
		{Number: 6, Text: "visible rule two"},
	}
	freezeManifest(t, store, "s-main", "v1", "instruction", &InstructionManifest{
		Entries: []ManifestEntry{{
			Scope: RecallScopeProject, Path: "memory_summary.md", Kind: RecallKindSummary, Source: RecallSourceInjected,
			// Legacy single-line manifest excerpt must not win over its snapshot.
			Excerpt:  "visible rule one",
			Snapshot: &RecallSnapshot{StartLine: 4, Lines: lines},
		}},
	})
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Excerpt != "visible rule one\nvisible rule two" {
		t.Fatalf("manifest entry excerpt should come from snapshot lines: %+v", recall.Recalled)
	}
}

// TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow drives the
// shape the shell tool really persists: a JSON envelope whose stdout holds the
// grep hits. Every shown hit of the file lands in the entry's snapshot under
// the absolute line it was shown at, the entry carries a token estimate, and a
// citation into a grepped line resolves to that line.
func TestMemoryRecallShellGrepEnvelopeShowsAllHitsAndCitationWindow(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/MEMORY.md:10:rule ten\n" + root + "/MEMORY.md:20:rule twenty\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one grepped memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Source != RecallSourceSearch || entry.Path != "MEMORY.md" || entry.Kind != RecallKindFile {
		t.Fatalf("grepped entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 2 || entry.Snapshot.StartLine != 10 {
		t.Fatalf("snapshot must hold every shown hit: %+v", entry.Snapshot)
	}
	if entry.Snapshot.Lines[0].Number != 10 || entry.Snapshot.Lines[0].Text != "rule ten" ||
		entry.Snapshot.Lines[1].Number != 20 || entry.Snapshot.Lines[1].Text != "rule twenty" {
		t.Fatalf("shown hit line numbers must survive the snapshot: %+v", entry.Snapshot.Lines)
	}
	if entry.Tokens <= 0 {
		t.Fatalf("a grepped entry must carry a token estimate: %+v", entry)
	}

	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 10, 10, "grepped rule"))
	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].Window == nil ||
		len(recall.Cited[0].Window.Lines) != 1 || recall.Cited[0].Window.Lines[0].Text != "rule ten" {
		t.Fatalf("citing a grepped hit must be available: %+v", recall.Cited)
	}
}

// TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF reads the grouped shape
// FilterGrep writes inside the same envelope, with Windows line endings: the
// per-file header names the file, each indented `line: text` hit keeps its own
// number, and the `… more` tail is a count, not a hit.
func TestMemoryRecallShellGrepGroupedEnvelopeWithCRLF(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "grep -rn hit " + root})
	if err != nil {
		t.Fatal(err)
	}
	stdout := "3 matches in 1 files\n" +
		root + "/MEMORY.md (2)\n" +
		"  7: hit one\r\n" +
		"  9: hit two\r\n" +
		"  … +1 more matches\r\n"
	envelope, err := json.Marshal(map[string]any{"stdout": stdout, "stderr": "", "exit_code": 0})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one grepped memory file: %+v", len(recall.Recalled), recall.Recalled)
	}
	snapshot := recall.Recalled[0].Snapshot
	if snapshot == nil || len(snapshot.Lines) != 2 {
		t.Fatalf("grouped hits behind the envelope were lost: %+v", snapshot)
	}
	if snapshot.StartLine != 7 || snapshot.Lines[0].Number != 7 || snapshot.Lines[0].Text != "hit one" ||
		snapshot.Lines[1].Number != 9 || snapshot.Lines[1].Text != "hit two" {
		t.Fatalf("grouped hit line numbers must survive the snapshot: %+v", snapshot.Lines)
	}
}

// TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive pins path parsing on
// both platforms: a memory file whose name carries a space is still a hit, a
// Windows drive prefix keeps its colon instead of being split at `C`, and a
// colon inside the shown text never moves the split.
func TestMemoryRecallShellGrepPathWithSpacesAndWindowsDrive(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	noteRel := AdHocNotesDir + "/my note.md"
	noteAbs := filepath.Join(root, filepath.FromSlash(noteRel))
	if err := os.MkdirAll(filepath.Dir(noteAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteAbs, []byte("note body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/" + noteRel + ":5:spaced rule here\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the spaced note: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Path != noteRel || entry.Kind != RecallKindNote {
		t.Fatalf("spaced-path entry wrong: %+v", entry)
	}
	if entry.Snapshot == nil || len(entry.Snapshot.Lines) != 1 ||
		entry.Snapshot.Lines[0].Number != 5 || entry.Snapshot.Lines[0].Text != "spaced rule here" {
		t.Fatalf("spaced-path hit snapshot wrong: %+v", entry.Snapshot)
	}

	cases := []struct {
		line     string
		wantFile string
	}{
		{"C:/memories/MEMORY.md:4:win rule", "C:/memories/MEMORY.md"},
		{`C:\memories\MEMORY.md:4:win rule`, `C:\memories\MEMORY.md`},
		{"/memories/MEMORY.md:12:log at 12:34:56", "/memories/MEMORY.md"},
	}
	for _, tc := range cases {
		hit, ok := parseGrepHitLine(tc.line)
		if !ok || hit.file != tc.wantFile {
			t.Fatalf("parseGrepHitLine(%q) = (%+v, %v), want file %q", tc.line, hit, ok, tc.wantFile)
		}
	}
	if hit, _ := parseGrepHitLine(cases[0].line); hit.line != 4 || hit.text != "win rule" {
		t.Fatalf("drive-prefixed hit split wrong: %+v", hit)
	}
	if hit, _ := parseGrepHitLine(cases[2].line); hit.line != 12 || hit.text != "log at 12:34:56" {
		t.Fatalf("a colon inside the shown text must not move the split: %+v", hit)
	}
}

// TestMemoryRecallShellGrepCommandForms collects the shapes a real shell grep
// is written in: an absolute binary path, an env-var prefix, a wrapper, a
// pipeline whose last stage greps, and ripgrep with a pattern. `rg --files`
// lists paths rather than hits and is not grep output. The stdout is a fixed
// hit line so only the command line under test differs.
func TestMemoryRecallShellGrepCommandForms(t *testing.T) {
	cases := []struct {
		name    string
		command func(root string) string
		want    int
	}{
		{"absolute binary path", func(root string) string { return "/usr/bin/grep -rn rule " + root }, 1},
		{"env prefix", func(root string) string { return "FOO=1 grep -rn rule " + root }, 1},
		{"sudo wrapper", func(root string) string { return "sudo grep -rn rule " + root }, 1},
		{"pipeline tail", func(root string) string { return "cat " + root + "/MEMORY.md | grep -n rule" }, 1},
		{"ripgrep with a pattern", func(root string) string { return "rg -n rule " + root }, 1},
		{"ripgrep with -l", func(root string) string { return "rg -l rule " + root }, 1},
		{"ripgrep listing files", func(root string) string { return "rg --files " + root }, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store, collector, projectKey := newRecallFixture(t)
			root := recallScopeRoot(t, collector.roots, projectKey, false)
			command := tc.command(root)
			args, err := json.Marshal(map[string]any{"command": command})
			if err != nil {
				t.Fatal(err)
			}
			envelope, err := json.Marshal(map[string]any{
				"stdout":    root + "/MEMORY.md:3:matched rule\n",
				"stderr":    "",
				"exit_code": 0,
			})
			if err != nil {
				t.Fatal(err)
			}
			appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
			appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))
			recall, err := collector.Collect(ctx, "s-main")
			if err != nil {
				t.Fatal(err)
			}
			if len(recall.Recalled) != tc.want {
				t.Fatalf("%q recalled = %d, want %d: %+v", command, len(recall.Recalled), tc.want, recall.Recalled)
			}
		})
	}
}

// TestMemoryRecallShellGrepNonGrepCommandStaysOut pins that the command text
// decides: a command whose output merely looks like grep hits is not grep
// evidence, even when that output sits in a shell result envelope.
func TestMemoryRecallShellGrepNonGrepCommandStaysOut(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	args, err := json.Marshal(map[string]any{"command": "cat " + root + "/MEMORY.md"})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    root + "/MEMORY.md:4:fake hit\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))
	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 0 {
		t.Fatalf("a non-grep command must not recall: %+v", recall.Recalled)
	}
}

// TestMemoryRecallMergeRecalledKeepsTokenEstimate pins the merge rule for the
// token estimate: a later arrival that carried none never zeroes an estimate
// another arrival of the same file already made.
func TestMemoryRecallMergeRecalledKeepsTokenEstimate(t *testing.T) {
	merged := map[string]*recalledSeed{}
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 0, Excerpt: "rule ten"},
		at:    100,
	})
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 9, Excerpt: "rule ten"},
		at:    200,
	})
	seed, ok := merged[RecallScopeProject+"|MEMORY.md"]
	if !ok || seed.entry.Tokens != 9 {
		t.Fatalf("merged entry lost the token estimate: %+v", seed)
	}
	mergeRecalled(merged, recalledSeed{
		entry: RecalledEntry{Scope: RecallScopeProject, Path: "MEMORY.md", Tokens: 0},
		at:    300,
	})
	if seed.entry.Tokens != 9 {
		t.Fatalf("a zero estimate must not overwrite a nonzero one: %+v", seed.entry)
	}
}

// TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge pins that a grepped
// entry carries the token estimate its shown lines earn and that a later full
// read of the same file keeps a nonzero estimate while both windows union into
// the one snapshot.
func TestMemoryRecallShellGrepEnvelopeTokensAndReadMerge(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	memoryPath := root + "/MEMORY.md"
	args, err := json.Marshal(map[string]any{"command": "grep -rn rule " + root})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(map[string]any{
		"stdout":    memoryPath + ":10:rule ten\n" + memoryPath + ":20:rule twenty\n",
		"stderr":    "",
		"exit_code": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "shell", string(args), "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(envelope)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Tokens <= 0 {
		t.Fatalf("a grepped entry must carry a token estimate: %+v", recall.Recalled)
	}
	grepTokens := recall.Recalled[0].Tokens

	readArgs, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 30})
	if err != nil {
		t.Fatal(err)
	}
	numbered := make([]string, 0, 30)
	for i := 1; i <= 30; i++ {
		numbered = append(numbered, strconv.Itoa(i)+"|line "+strconv.Itoa(i))
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", string(readArgs), "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", strings.Join(numbered, "\n")))

	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the one merged entry: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Tokens <= 0 {
		t.Fatalf("merged entry lost its token estimate (grep was %d): %+v", grepTokens, entry)
	}
	byNumber := map[int]string{}
	for _, line := range entry.Snapshot.Lines {
		byNumber[line.Number] = line.Text
	}
	if byNumber[10] != "rule ten" || byNumber[20] != "rule twenty" || byNumber[1] != "line 1" {
		t.Fatalf("snapshot must union the grepped hits and the read window: %+v", entry.Snapshot)
	}
}

// TestMemoryRecallLooksLikeGrepCommand pins the shared predicate: the same
// command forms pkg/tool's semantic filter matches, so the filter that shapes
// the persisted output and the collector that reads it back cannot drift.
func TestMemoryRecallLooksLikeGrepCommand(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{"grep -rn rule .", true},
		{"/usr/bin/grep -rn rule .", true},
		{"FOO=1 grep -rn rule .", true},
		{"sudo grep -rn rule .", true},
		{"command grep -rn rule .", true},
		{"time grep -rn rule .", true},
		{"cat MEMORY.md | grep -n rule", true},
		{"grep -rn rule . | head -20", true},
		{"rg -n rule .", true},
		{"rg -l rule .", true},
		{"rg --files-with-matches rule .", true},
		{"path/to/rg rule .", true},
		{"rg --files .", false},
		{"cat MEMORY.md", false},
		{"echo 'MEMORY.md:1:rule'", false},
		{"git diff | head -20", false},
		{"/usr/bin/rg --files .", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := LooksLikeGrepCommand(tc.command); got != tc.want {
			t.Fatalf("LooksLikeGrepCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// TestMemoryRecallCollectorReadsNarrowRows pins the collector's transcript
// read: it asks the store for the assistant and tool rows it uses, never the
// whole transcript, and parses each row once instead of decoding every row of
// every session on every Collect.
func TestMemoryRecallCollectorReadsNarrowRows(t *testing.T) {
	src, err := os.ReadFile("recall.go") // go test runs in pkg/memory
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if n := strings.Count(body, "c.store.ListAllMessages("); n != 0 {
		t.Fatalf("collector still reads the whole transcript: %d ListAllMessages call sites, want the narrow ListRecallMessages read", n)
	}
	if n := strings.Count(body, "c.store.ListRecallMessages("); n != 1 {
		t.Fatalf("ListRecallMessages call sites = %d, want the one narrow transcript read", n)
	}
	if n := strings.Count(body, "state.ParseMessage("); n != 1 {
		t.Fatalf("state.ParseMessage call sites = %d, want 1: a transcript row is parsed once, not once per pass", n)
	}
}

// TestMemoryRecallCollectorSharesOneWorkingDirCache pins the working-directory
// cache's lifetime: one cache per Collect, seeded with the walking session's
// own directory, so the root's directory is not read from the store twice.
func TestMemoryRecallCollectorSharesOneWorkingDirCache(t *testing.T) {
	src, err := os.ReadFile("recall.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	if strings.Contains(body, "cwds := map[string]*sessionDir{}") {
		t.Fatal("the collector still builds a per-session working-directory cache; one Collect keeps one cache for the whole walk")
	}
	if n := strings.Count(body, "cwds := map[string]*sessionDir{sessionID: {loaded: true"); n != 1 {
		t.Fatalf("Collect-level working-directory cache = %d, want one cache seeded with the root session's directory", n)
	}
	if n := strings.Count(body, "collectSession(ctx context.Context, node sessionNode, projectKey string, cwds map[string]*sessionDir)"); n != 1 {
		t.Fatalf("collectSession taking the shared cache = %d, want 1", n)
	}
}

// TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir is the behavioural
// half of the shared working-directory cache: every session in the walk
// resolves a relative file tool path against its own persisted directory. The
// subagent works inside the project's memory root, so its relative read names
// a memory file; the walking session works in the project directory, so its
// own relative read names nothing recalled.
func TestMemoryRecallTreeResolvesEachSessionsOwnWorkingDir(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	if err := os.MkdirAll(filepath.Join(memoryRoot, "extensions/ad_hoc/notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memoryRoot, "extensions/ad_hoc/notes/scout.md"), []byte("note one\nnote two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-sub", "memory scout", state.SessionBirth{Cwd: memoryRoot}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "s-sub", "s-main"); err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-sub", assistantWithCall(t, "read_file", `{"file_path":"extensions/ad_hoc/notes/scout.md"}`, "sub-1"))
	appendStoredMessage(t, store, "s-sub", toolResult(t, "sub-1", "1| note one\n2| note two"))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", `{"file_path":"MEMORY.md"}`, "main-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "main-1", "1| workspace line"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %d, want the subagent's own directory to be the only one that resolves: %+v", len(recall.Recalled), recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Path != "extensions/ad_hoc/notes/scout.md" || entry.Kind != RecallKindNote || entry.Source != RecallSourceRead {
		t.Fatalf("recalled entry wrong: %+v", entry)
	}
	if entry.FirstSeen.SessionID != "s-sub" || entry.FirstSeen.Agent != RecallAgentSubagent {
		t.Fatalf("the subagent's own working directory must resolve its read: %+v", entry.FirstSeen)
	}
	if len(recall.Sessions) != 2 || recall.Sessions[0].ID != "s-main" || recall.Sessions[1].ID != "s-sub" {
		t.Fatalf("sessions = %+v, want main then the subagent", recall.Sessions)
	}
}

// TestMemoryRecallNarrowRowsKeepEveryRecallSignal is the equivalence guard
// for the narrowed transcript read: the collector skips the rows it does not
// need — the user's words, the system prompt, a reasoning block, a compaction
// marker, a withdrawn result — without losing one signal it does need: a
// memory read, a file read, a citation, and the last non-empty result a call
// id ever returned.
func TestMemoryRecallNarrowRowsKeepEveryRecallSignal(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)
	insertRaw := func(role, visibility, content, parts string, at int64) {
		t.Helper()
		if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, parts, created_at) VALUES('s-main',?,?,?,?,?)`, role, visibility, content, parts, at); err != nil {
			t.Fatal(err)
		}
	}

	// Rows no recall evidence lives in.
	appendStoredMessage(t, store, "s-main", llm.UserMessage(llm.Text("remember MEMORY.md rule one")))
	insertRaw("system", "visible", "system prompt about MEMORY.md", "[]", 10)
	insertRaw("reasoning", "visible", "thinking about MEMORY.md", "[]", 11)
	insertRaw("user", "visible", "", `[{"type":"compaction","id":"c1","encrypted_content":"sealed"}]`, 12)

	// A memories_read pair: the result's own path and start line anchor it.
	readResult, err := json.Marshal(map[string]any{"path": "MEMORY.md", "start_line_number": 1, "content": "rule one\nrule two"})
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "read-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "read-1", string(readResult)))

	// One call id answered twice: the later non-empty result is the one the
	// model saw, and an empty result written after it never blanks it.
	noteArgs := `{"file_path":` + strconv.Quote(filepath.ToSlash(memoryRoot+"/extensions/ad_hoc/notes/kept.md")) + `}`
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", noteArgs, "file-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "file-1", "1| first note"))
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", noteArgs, "file-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "file-1", "1| later note"))
	insertRaw("tool", "visible", "", state.MessagePartsJSON(llm.ToolResultMessage("file-1"), ""), 900)

	// A withdrawn tool result never reached the model.
	ghostArgs := `{"file_path":` + strconv.Quote(filepath.ToSlash(memoryRoot+"/extensions/ad_hoc/notes/ghost.md")) + `}`
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "read_file", ghostArgs, "ghost-1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "ghost-1", "1| ghost note"))
	if _, err := store.DB().Exec(`UPDATE fb_messages SET visibility='withdrawn' WHERE role='tool' AND parts LIKE '%ghost-1%'`); err != nil {
		t.Fatal(err)
	}

	// The model's citation of the memory it read.
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 1, 1, "used the rule"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("recalled = %d, want the memory read and the note read: %+v", len(recall.Recalled), recall.Recalled)
	}
	byPath := map[string]RecalledEntry{}
	for _, entry := range recall.Recalled {
		byPath[entry.Path] = entry
	}
	summary, ok := byPath["MEMORY.md"]
	if !ok || summary.Source != RecallSourceRead || summary.Snapshot == nil || len(summary.Snapshot.Lines) != 2 {
		t.Fatalf("the memories_read entry is wrong: %+v", summary)
	}
	if summary.Snapshot.Lines[0].Number != 1 || summary.Snapshot.Lines[0].Text != "rule one" || summary.Snapshot.Lines[1].Text != "rule two" {
		t.Fatalf("the memories_read snapshot is wrong: %+v", summary.Snapshot)
	}
	note, ok := byPath["extensions/ad_hoc/notes/kept.md"]
	if !ok || note.Source != RecallSourceRead || note.Kind != RecallKindNote {
		t.Fatalf("the read_file entry is wrong: %+v", note)
	}
	if note.Snapshot == nil || len(note.Snapshot.Lines) != 1 || note.Snapshot.Lines[0].Text != " later note" {
		t.Fatalf("the last non-empty tool result must be the one recalled: %+v", note.Snapshot)
	}
	if _, leaked := byPath["extensions/ad_hoc/notes/ghost.md"]; leaked {
		t.Fatalf("a withdrawn tool result was recalled: %+v", recall.Recalled)
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available || recall.Cited[0].Path != "MEMORY.md" || recall.Cited[0].LineStart != 1 {
		t.Fatalf("cited = %+v, want the one available citation of MEMORY.md line 1", recall.Cited)
	}
	want := RecallCounts{Recalled: 2, Cited: 1, CitedPercent: 50}
	if recall.Counts != want {
		t.Fatalf("counts = %+v, want %+v", recall.Counts, want)
	}
}

// TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers holds a budget-cut
// memories_read to the file's own line numbers: the snapshot keeps the visible
// head and tail under the numbers they really carry, the marker line stands
// for no file line, a citation into the tail validates against the text the
// file holds there, and a citation into what the cut hid stays honest.
func TestMemoryRecallTruncatedReadKeepsSnapshotLineNumbers(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(encoded)))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 375, 380, "tail"))
	appendStoredMessage(t, store, "s-main", citationMessage(t, "MEMORY.md", 200, 201, "hidden"))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 {
		t.Fatalf("recalled = %+v", recall.Recalled)
	}
	entry := recall.Recalled[0]
	if entry.Snapshot == nil {
		t.Fatalf("entry lost its snapshot: %+v", entry)
	}
	numbers := make([]int, 0, len(entry.Snapshot.Lines))
	for _, line := range entry.Snapshot.Lines {
		numbers = append(numbers, line.Number)
		if line.Number < 1 || line.Number > len(fileLines) {
			t.Fatalf("snapshot line %d names no line of the file", line.Number)
		}
		if want := fileLines[line.Number-1]; line.Text != want {
			t.Fatalf("snapshot line %d = %q, the file holds %q there", line.Number, line.Text, want)
		}
		if strings.Contains(line.Text, "omitted") {
			t.Fatalf("the cut marker must not stand for a file line: %+v", line)
		}
	}
	if len(numbers) != 75+70 || numbers[0] != 1 || numbers[74] != 75 || numbers[75] != 331 || numbers[len(numbers)-1] != 400 {
		t.Fatalf("snapshot numbers = %d lines, ...%v..., want 75 head lines then the tail from 331", len(numbers), numbers[max(0, len(numbers)-6):])
	}
	if strings.Contains(entry.Excerpt, "omitted") {
		t.Fatalf("excerpt quoted the cut marker: %q", entry.Excerpt)
	}
	if len(recall.Cited) != 2 {
		t.Fatalf("cited = %+v", recall.Cited)
	}
	for _, record := range recall.Cited {
		switch record.Note {
		case "tail":
			if !record.Available || record.Window == nil || record.Window.StartLine != 375 || record.Window.EndLine != 380 {
				t.Fatalf("tail citation = %+v", record)
			}
			if record.Window.Lines[0].Text != "realfileline_375" || record.Window.Lines[5].Text != "realfileline_380" {
				t.Fatalf("tail citation window = %+v", record.Window.Lines)
			}
		case "hidden":
			if record.Available || record.Window != nil || record.UnavailableReason == "" {
				t.Fatalf("a citation into the omitted range must stay honest: %+v", record)
			}
		default:
			t.Fatalf("unexpected citation record: %+v", record)
		}
	}

	// A cut whose very first line is over budget leaves no visible head: the
	// content opens on the marker line, which must still stand for no file
	// line, so the visible tail keeps the numbers the file really holds.
	headless := "extensions/ad_hoc/notes/headless.md"
	headlessLines := []string{strings.Repeat("x", 60), "shortline", "tail2"}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, headless)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, headless), []byte(strings.Join(headlessLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headlessRead, err := New(root).Read(ReadRequest{Path: headless, LineOffset: 1, MaxTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if headlessRead.Content != "…line 1 omitted…\nshortline\ntail2\n" || headlessRead.StartLineNumber != 2 {
		t.Fatalf("head-empty read = %#v", headlessRead)
	}
	encoded, err = json.Marshal(headlessRead)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"`+headless+`"}`, "c2"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c2", string(encoded)))
	appendStoredMessage(t, store, "s-main", citationMessage(t, headless, 2, 2, "headless tail"))

	recall, err = collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	var headlessEntry *RecalledEntry
	var headlessCitation *CitationRecord
	for i := range recall.Recalled {
		if recall.Recalled[i].Path == headless {
			headlessEntry = &recall.Recalled[i]
		}
	}
	for i := range recall.Cited {
		if recall.Cited[i].Note == "headless tail" {
			headlessCitation = &recall.Cited[i]
		}
	}
	if headlessEntry == nil || headlessEntry.Snapshot == nil {
		t.Fatalf("head-empty read lost its snapshot: %+v", recall.Recalled)
	}
	snapshot := headlessEntry.Snapshot.Lines
	if len(snapshot) != 2 || snapshot[0].Number != 2 || snapshot[0].Text != "shortline" ||
		snapshot[1].Number != 3 || snapshot[1].Text != "tail2" {
		t.Fatalf("head-empty snapshot = %+v", snapshot)
	}
	if headlessCitation == nil || !headlessCitation.Available || headlessCitation.Window == nil ||
		headlessCitation.Window.Lines[0].Text != "shortline" {
		t.Fatalf("head-empty tail citation = %+v", headlessCitation)
	}
}

// TestMemoryRecallFullReadSnapshotMatchesFileLines holds an uncut read to the
// file's own lines: a trailing line break ends the last line instead of
// inventing an empty one after it.
func TestMemoryRecallFullReadSnapshotMatchesFileLines(t *testing.T) {
	ctx, store, collector, projectKey := newRecallFixture(t)
	root := recallScopeRoot(t, collector.roots, projectKey, false)
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	appendStoredMessage(t, store, "s-main", assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"))
	appendStoredMessage(t, store, "s-main", toolResult(t, "c1", string(encoded)))

	recall, err := collector.Collect(ctx, "s-main")
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 1 || recall.Recalled[0].Snapshot == nil {
		t.Fatalf("recalled = %+v", recall.Recalled)
	}
	lines := recall.Recalled[0].Snapshot.Lines
	if len(lines) != 2 || lines[0].Number != 1 || lines[0].Text != "one" || lines[1].Number != 2 || lines[1].Text != "two" {
		t.Fatalf("snapshot = %+v", lines)
	}
}

// TestRecallEvidenceParsingMatchesParseMessage pins the collector's narrow row
// projection against the full decoder it replaced: assistant tool calls and
// memory citations, tool call ids, visible text and compaction rows must all
// agree with state.ParseMessage, so the fast path cannot drift from the
// persisted wire format.
func TestRecallEvidenceParsingMatchesParseMessage(t *testing.T) {
	assistantParts := []string{
		`[]`,
		`[{"type":"text","text":"answer"},{"type":"tool_calls","tool_calls":[{"id":" c1 ","type":"","function":{"name":"memories_read","arguments":"{\"path\":\"MEMORY.md\"}"}}]}]`,
		`[{"type":"tool_calls","tool_calls":[{"id":"c1","function":{"name":"","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"read_file","arguments":"  {\"file_path\":\"/x\"}  "}}]}]`,
		`[{"type":"text","text":"x"},{"type":"memory_citation","entries":[{"path":"MEMORY.md","line_start":2,"line_end":3,"note":"n"}],"rollout_ids":["r1"]}]`,
		`[{"type":"memory_citation","entries":[],"rollout_ids":[]},{"type":"memory_citation","entries":[{"path":"late.md","line_start":1,"line_end":1}]}]`,
		`[{"type":"compaction","encrypted_content":"cipher"},{"type":"tool_calls","tool_calls":[{"id":"c1","function":{"name":"memories_read","arguments":"{}"}}]}]`,
		`[{"type":"compaction","encrypted_content":""},{"type":"tool_calls","tool_calls":[{"id":"c1","function":{"name":"memories_read","arguments":"{}"}}]}]`,
		`[{"type":"text","text":"broken"},{"type":"memory_citation","entries":"not-an-array"}]`,
	}
	for _, parts := range assistantParts {
		parsed, parsedOK := state.ParseMessage(llm.RoleAssistant, "fallback", parts)
		wantOK := parsedOK && strings.TrimSpace(parsed.Role) != ""
		calls, citation, gotOK := parseRecallAssistantParts(parts)
		if gotOK != wantOK {
			t.Fatalf("assistant %s: ok = %v, ParseMessage ok = %v", parts, gotOK, wantOK)
		}
		if !gotOK {
			continue
		}
		if len(calls) != len(parsed.ToolCalls) || (len(calls) > 0 && !reflect.DeepEqual(calls, parsed.ToolCalls)) {
			t.Fatalf("assistant %s: calls = %+v, ParseMessage calls = %+v", parts, calls, parsed.ToolCalls)
		}
		if (citation == nil) != (parsed.MemoryCitation == nil) ||
			(citation != nil && !reflect.DeepEqual(*citation, *parsed.MemoryCitation)) {
			t.Fatalf("assistant %s: citation = %+v, ParseMessage citation = %+v", parts, citation, parsed.MemoryCitation)
		}
	}

	toolCases := []struct{ content, parts string }{
		{"fallback text", ""},
		{"fallback text", "[]"},
		{"fallback text", "not json"},
		{"fallback text", `[{"type":"text","text":"  one  "},{"type":"image","source":{"type":"url","url":"u"}},{"type":"text","text":"two"}]`},
		{"", `[{"type":"text","text":"only"},{"type":"tool_result_meta","tool_call_id":"  c1  "}]`},
		{"fallback", `[{"type":"tool_result_meta","tool_call_id":""}]`},
		{"fallback", `[{"type":"compaction","encrypted_content":"x"},{"type":"tool_result_meta","tool_call_id":"c1"}]`},
		{"fallback", `[{"type":"tool_result_meta","tool_call_id":"c1"},{"type":"image","source":{"type":"url","url":"u"}}]`},
		{"fallback", `[{"type":"tool_result_meta","tool_call_id":"c1"},{"type":"file_reference","file_id":"f1","label":"notes.md","mime_type":"text/markdown"}]`},
		{"fallback", `[{"type":"tool_result_meta","tool_call_id":"c1"},{"type":"image","source":{"type":"base64","data":"","media_type":""}}]`},
		{"fallback", `[{"type":"text","text":"ok"},{"type":"image","source":"oops"},{"type":"tool_result_meta","tool_call_id":"c1"}]`},
	}
	for _, tc := range toolCases {
		parsed, parsedOK := state.ParseMessage(llm.RoleTool, tc.content, tc.parts)
		wantOK := parsedOK && strings.TrimSpace(parsed.Role) != ""
		id, gotOK := recallToolCallID(tc.parts)
		if gotOK != wantOK {
			t.Fatalf("tool %s: ok = %v, ParseMessage ok = %v", tc.parts, gotOK, wantOK)
		}
		if !wantOK {
			continue
		}
		if want := strings.TrimSpace(parsed.ToolCallID); id != want {
			t.Fatalf("tool %s: id = %q, ParseMessage id = %q", tc.parts, id, want)
		}
		if got, want := recallToolText(tc.content, tc.parts), parsed.TextContent(); got != want {
			t.Fatalf("tool %s: text = %q, ParseMessage text = %q", tc.parts, got, want)
		}
	}
}
