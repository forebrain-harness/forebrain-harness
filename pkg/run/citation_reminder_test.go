package run

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// citationReminderFixture builds one session, its memory roots and the
// citation tool a real request would carry, and returns a wrapper around a
// recording inner client.
func citationReminderFixture(t *testing.T) (context.Context, *lspRecordingLLM, llm.LLM, []*llm.Tool) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	const sid = "s-cite"
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	projectKey := memory.ProjectKey(t.TempDir())
	inner := &lspRecordingLLM{}
	cfg := &appcfg.Root{Features: appcfg.FeaturesSection{Memories: boolPtr(true)}}
	w := wrapMemoryCitationReminderLLM(inner, t.TempDir(), projectKey, cfg, store)
	citation, err := llm.NewRawTool(memory.MemoryCitationToolName, "test citation tool", map[string]any{"type": "object"},
		func(context.Context, string) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	return llm.WithAgentSessionID(ctx, sid), inner, w, []*llm.Tool{citation}
}

// memoryReadTurn is one turn that read MEMORY.md through memories_read and has
// not reported a citation.
func memoryReadTurn(t *testing.T) []llm.Message {
	t.Helper()
	result, err := json.Marshal(memory.ReadResponse{Path: "MEMORY.md", StartLineNumber: 3, Content: "third\nfourth"})
	if err != nil {
		t.Fatal(err)
	}
	assistant := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "memories_read", Arguments: `{"path":"MEMORY.md"}`}})
	assistant.Parts = []llm.ContentPart{llm.Text("calling")}
	return []llm.Message{
		llm.UserMessage(llm.Text("查一下")),
		assistant,
		llm.ToolResultMessage("c1", llm.Text(string(result))),
	}
}

// TestMemoryCitationReminderAppendedAtTheAnswerRequest is the reminder itself:
// the request that produces the answer carries one <system-reminder> naming the
// memory file this turn read.
func TestMemoryCitationReminderAppendedAtTheAnswerRequest(t *testing.T) {
	ctx, inner, w, tools := citationReminderFixture(t)
	sink := &reminderAdoptionSink{}
	ctx = withReminderAdoptionSink(ctx, sink)
	base := memoryReadTurn(t)
	if _, err := w.Execute(ctx, base, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if inner.calls != 1 || len(inner.gotMsgs) != len(base)+1 {
		t.Fatalf("inner calls=%d messages=%d, want one call with the request plus one reminder", inner.calls, len(inner.gotMsgs))
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	if last.Role != llm.RoleUser || !last.IsMeta {
		t.Fatalf("reminder must be an IsMeta user message, got %+v", last)
	}
	want := "<system-reminder>\n" + memoryCitationReminderText([]string{"MEMORY.md"}) + "\n</system-reminder>"
	if got := llm.TextContent(last.Parts...); got != want {
		t.Fatalf("reminder body=%q, want %q", got, want)
	}
	if len(base) != 3 {
		t.Fatalf("caller's slice mutated: %d", len(base))
	}
	adopted := sink.take()
	if len(adopted) != 1 || adopted[0].insertAt != len(base) {
		t.Fatalf("reminder adoptions=%+v, want one at the end of the request", adopted)
	}

	// The path cap: nine paths list the first eight and count the rest.
	paths := []string{"a.md", "b.md", "c.md", "d.md", "e.md", "f.md", "g.md", "h.md", "i.md"}
	text := memoryCitationReminderText(paths)
	if !strings.Contains(text, "a.md") || !strings.Contains(text, "h.md") || !strings.Contains(text, " and 1 more") || strings.Contains(text, "i.md") {
		t.Fatalf("capped reminder text wrong: %q", text)
	}
}

// TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited: a turn that has
// already reported its citations changes nothing.
func TestMemoryCitationReminderStaysSilentWhenTheTurnAlreadyCited(t *testing.T) {
	ctx, inner, w, tools := citationReminderFixture(t)
	msgs := memoryReadTurn(t)
	cited := llm.AssistantMessage(nil, llm.ToolCall{ID: "c2", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: memory.MemoryCitationToolName, Arguments: `{"entries":[]}`}})
	msgs = append(msgs, cited)
	if _, err := w.Execute(ctx, msgs, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want the request unchanged at %d", len(inner.gotMsgs), len(msgs))
	}
}

// TestMemoryCitationReminderStaysSilentOnANonMemoryTurn: a turn that touched no
// memory file gets no reminder.
func TestMemoryCitationReminderStaysSilentOnANonMemoryTurn(t *testing.T) {
	ctx, inner, w, tools := citationReminderFixture(t)
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("列一下目录")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`}}),
		llm.ToolResultMessage("c1", llm.Text("README.md")),
	}
	if _, err := w.Execute(ctx, msgs, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want %d", len(inner.gotMsgs), len(msgs))
	}
}

// TestMemoryCitationReminderFiresOncePerTurn: the reminder already in this
// turn's history is not repeated.
func TestMemoryCitationReminderFiresOncePerTurn(t *testing.T) {
	ctx, inner, w, tools := citationReminderFixture(t)
	msgs := memoryReadTurn(t)
	msgs = append(msgs, planReminderMessage(memoryCitationReminderText([]string{"MEMORY.md"})))
	if _, err := w.Execute(ctx, msgs, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want %d (no second reminder)", len(inner.gotMsgs), len(msgs))
	}
}

// TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered: a request without the
// citation tool (batch, filtered subagent) is left alone.
func TestMemoryCitationReminderSkipsWhenTheToolIsNotOffered(t *testing.T) {
	ctx, inner, w, _ := citationReminderFixture(t)
	msgs := memoryReadTurn(t)
	if _, err := w.Execute(ctx, msgs, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want %d", len(inner.gotMsgs), len(msgs))
	}
}

// TestMemoryCitationReminderIgnoresPreviousTurns: a memory read from an earlier
// turn does not remind this one.
func TestMemoryCitationReminderIgnoresPreviousTurns(t *testing.T) {
	ctx, inner, w, tools := citationReminderFixture(t)
	msgs := memoryReadTurn(t)
	msgs = append(msgs,
		llm.UserMessage(llm.Text("继续")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "c2", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`}}),
		llm.ToolResultMessage("c2", llm.Text("README.md")),
	)
	if _, err := w.Execute(ctx, msgs, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want %d", len(inner.gotMsgs), len(msgs))
	}
}

// TestMemoryCitationReminderIdentityWhenMemoryIsOff: with memories switched off
// the wrapper is the identity. Memory is ON by default, so the disabled state
// has to be stated.
func TestMemoryCitationReminderIdentityWhenMemoryIsOff(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	inner := &lspRecordingLLM{}
	cfg := &appcfg.Root{Features: appcfg.FeaturesSection{Memories: boolPtr(false)}}
	if got := wrapMemoryCitationReminderLLM(inner, t.TempDir(), "", cfg, store); got != inner {
		t.Fatalf("wrapper = %T, want the inner client unchanged when memories are off", got)
	}
}

// TestMemoryCitationReminderNoSessionNoReminder: with no session id there is no
// memory footprint to read from, so nothing is appended.
func TestMemoryCitationReminderNoSessionNoReminder(t *testing.T) {
	_, inner, w, tools := citationReminderFixture(t)
	msgs := memoryReadTurn(t)
	if _, err := w.Execute(context.Background(), msgs, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != len(msgs) {
		t.Fatalf("messages=%d, want %d", len(inner.gotMsgs), len(msgs))
	}
}
