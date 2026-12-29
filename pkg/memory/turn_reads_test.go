package memory

import (
	"encoding/json"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// turnMsgs assembles one turn's in-memory transcript: a human turn, one
// assistant message carrying the tool calls, and their results in order.
func turnMsgs(calls []llm.Message, results []llm.Message) []llm.Message {
	msgs := []llm.Message{llm.UserMessage(llm.Text("查一下"))}
	msgs = append(msgs, calls...)
	msgs = append(msgs, results...)
	return msgs
}

// TestTurnMemoryReadsFromMemoriesRead pins the read tool's own shape: the
// response's path and line anchor are what the collector recalls, so they are
// what this reports.
func TestTurnMemoryReadsFromMemoriesRead(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	result, err := json.Marshal(ReadResponse{Path: "extensions/ad_hoc/notes/n1.md", StartLineNumber: 3, Content: "third\nfourth", Truncated: false})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{assistantWithCall(t, "memories_read", `{"path":"extensions/ad_hoc/notes/n1.md"}`, "c1")},
		[]llm.Message{toolResult(t, "c1", string(result))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 1 || paths[0] != "extensions/ad_hoc/notes/n1.md" {
		t.Fatalf("paths = %v, want the one note the read showed", paths)
	}
}

// TestTurnMemoryReadsFromSearchAndFileTools covers the other three ways memory
// content reaches the model: a search's match windows, a generic read_file
// inside a memory root, and a shell grep whose shown hits land in one.
func TestTurnMemoryReadsFromSearchAndFileTools(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	memoryRoot := recallScopeRoot(t, collector.roots, projectKey, false)

	searchResult, err := json.Marshal(SearchResponse{Queries: []string{"rule"}, Matches: []SearchMatch{
		{Path: "extensions/ad_hoc/notes/n1.md", MatchLineNumber: 2, ContentStartLineNumber: 1, Content: "one\ntwo\nthree"},
		{Path: "global/MEMORY.md", MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "global line"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{assistantWithCall(t, "memories_search", `{"queries":["rule"]}`, "c1")},
		[]llm.Message{toolResult(t, "c1", string(searchResult))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 2 || paths[0] != "extensions/ad_hoc/notes/n1.md" || paths[1] != "global/MEMORY.md" {
		t.Fatalf("search paths = %v, want both matched files in hit order", paths)
	}

	memoryPath := memoryRoot + "/MEMORY.md"
	readArgs, err := json.Marshal(map[string]any{"file_path": memoryPath, "offset": 0, "limit": 5})
	if err != nil {
		t.Fatal(err)
	}
	msgs = turnMsgs(
		[]llm.Message{assistantWithCall(t, "read_file", string(readArgs), "c2")},
		[]llm.Message{toolResult(t, "c2", "1| alpha\n2| beta")},
	)
	paths = collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 1 || paths[0] != "MEMORY.md" {
		t.Fatalf("read_file paths = %v, want MEMORY.md", paths)
	}

	shellArgs, err := json.Marshal(map[string]any{"command": "grep -rn standalone " + memoryRoot})
	if err != nil {
		t.Fatal(err)
	}
	msgs = turnMsgs(
		[]llm.Message{assistantWithCall(t, "shell", string(shellArgs), "c3")},
		[]llm.Message{toolResult(t, "c3", memoryRoot+"/memory_summary.md:2:also standalone\n")},
	)
	paths = collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 1 || paths[0] != "memory_summary.md" {
		t.Fatalf("shell grep paths = %v, want memory_summary.md", paths)
	}
}

// TestTurnMemoryReadsDedupesAndSkipsNonReads pins the boundaries: one entry per
// path however often it was read, and nothing for a path listing, a turn that
// touched no tool, or a file read outside the memory roots.
func TestTurnMemoryReadsDedupesAndSkipsNonReads(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)

	result, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: "one\ntwo"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{
			assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c1"),
			assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c2"),
		},
		[]llm.Message{toolResult(t, "c1", string(result)), toolResult(t, "c2", string(result))},
	)
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs); len(paths) != 1 || paths[0] != "MEMORY.md" {
		t.Fatalf("two reads of one file = %v, want one entry", paths)
	}

	listResult, err := json.Marshal(ListResponse{Entries: []Entry{{Path: "MEMORY.md", EntryType: EntryFile}}})
	if err != nil {
		t.Fatal(err)
	}
	msgs = turnMsgs(
		[]llm.Message{assistantWithCall(t, "memories_list", `{}`, "c3")},
		[]llm.Message{toolResult(t, "c3", string(listResult))},
	)
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs); len(paths) != 0 {
		t.Fatalf("memories_list must not count as a read: %v", paths)
	}

	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, []llm.Message{llm.UserMessage(llm.Text("hi"))}); len(paths) != 0 {
		t.Fatalf("a turn with no tool call must report nothing: %v", paths)
	}

	msgs = turnMsgs(
		[]llm.Message{assistantWithCall(t, "read_file", `{"file_path":"/etc/hosts"}`, "c4")},
		[]llm.Message{toolResult(t, "c4", "1| localhost")},
	)
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs); len(paths) != 0 {
		t.Fatalf("a file outside the memory roots is not a memory read: %v", paths)
	}
}

// TestTurnMemoryReadsGlobalPathsCarryPrefix pins the model-visible spelling:
// a global entry keeps the "global/" prefix the memories_* tools and the
// instruction address it by, a project entry stays memories-root-relative, and
// the order is the order the reads appeared in.
func TestTurnMemoryReadsGlobalPathsCarryPrefix(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	globalCore, err := json.Marshal(ReadResponse{Path: "global/MEMORY.md", StartLineNumber: 1, Content: "global rule\nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	projectNote, err := json.Marshal(ReadResponse{Path: "extensions/ad_hoc/notes/n1.md", StartLineNumber: 1, Content: "project note"})
	if err != nil {
		t.Fatal(err)
	}
	globalNote, err := json.Marshal(ReadResponse{Path: "global/extensions/ad_hoc/notes/g1.md", StartLineNumber: 1, Content: "global note"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c1"),
			assistantWithCall(t, "memories_read", `{"path":"extensions/ad_hoc/notes/n1.md"}`, "c2"),
			assistantWithCall(t, "memories_read", `{"path":"global/extensions/ad_hoc/notes/g1.md"}`, "c3"),
		},
		[]llm.Message{toolResult(t, "c1", string(globalCore)), toolResult(t, "c2", string(projectNote)), toolResult(t, "c3", string(globalNote))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	want := []string{"global/MEMORY.md", "extensions/ad_hoc/notes/n1.md", "global/extensions/ad_hoc/notes/g1.md"}
	if len(paths) != len(want) || paths[0] != want[0] || paths[1] != want[1] || paths[2] != want[2] {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

// TestTurnMemoryReadsDedupesPerScopeNotPerPath pins both halves of the dedupe
// key: reading the same file twice still yields one entry, while a global
// MEMORY.md and a project MEMORY.md are two different files and both stay.
func TestTurnMemoryReadsDedupesPerScopeNotPerPath(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	globalCore, err := json.Marshal(ReadResponse{Path: "global/MEMORY.md", StartLineNumber: 1, Content: "global rule"})
	if err != nil {
		t.Fatal(err)
	}
	projectCore, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: "project rule"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c1"),
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c2"),
			assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c3"),
		},
		[]llm.Message{toolResult(t, "c1", string(globalCore)), toolResult(t, "c2", string(globalCore)), toolResult(t, "c3", string(projectCore))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 2 || paths[0] != "global/MEMORY.md" || paths[1] != "MEMORY.md" {
		t.Fatalf("paths = %v, want the global and project MEMORY.md once each", paths)
	}
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, nil); paths != nil {
		t.Fatalf("nil messages = %v, want nil", paths)
	}
}
