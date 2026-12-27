package tool

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// memoryEnabledRuntime is a runtime with memory on and a state root, the gate
// the dedicated memory tools (the citation tool with them) register under.
func memoryEnabledRuntime(t *testing.T) (*AgentToolRuntime, *State) {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := &appcfg.Root{}
	cfg.Features.Memories = boolRef(true)
	rt := &AgentToolRuntime{
		Home: home, WorkspaceRoot: home, ProjectKey: testMemoryProjectKey, Cfg: cfg,
		Sess: state.NewSessionStore(db, "main"),
	}
	return rt, NewState(home)
}

// citationToolOf builds the citation tool the registration path builds.
func citationToolOf(t *testing.T) *llm.Tool {
	t.Helper()
	tool, err := newMemoryCitationTool()
	require.NoError(t, err)
	return tool
}

func TestMemoryCitationToolSchemaIsStrict(t *testing.T) {
	tool := citationToolOf(t)
	raw, err := json.Marshal(tool.InputSchema())
	require.NoError(t, err)
	var schema struct {
		Type                 string `json:"type"`
		AdditionalProperties any    `json:"additionalProperties"`
		Required             []string
		Properties           map[string]struct {
			Type                 string `json:"type"`
			AdditionalProperties any    `json:"additionalProperties"`
			Items                json.RawMessage
		}
	}
	require.NoError(t, json.Unmarshal(raw, &schema))
	require.Equal(t, "object", schema.Type)
	require.Equal(t, false, schema.AdditionalProperties, "unknown top-level fields must be rejected")
	require.Contains(t, schema.Required, "entries")
	entries, ok := schema.Properties["entries"]
	require.True(t, ok)
	var items struct {
		Type                 string `json:"type"`
		AdditionalProperties any    `json:"additionalProperties"`
		Required             []string
		Properties           map[string]json.RawMessage
	}
	require.NoError(t, json.Unmarshal(entries.Items, &items))
	require.Equal(t, "object", items.Type)
	require.Equal(t, false, items.AdditionalProperties, "unknown entry fields must be rejected")
	for _, field := range []string{"path", "line_start", "line_end", "note"} {
		require.Contains(t, items.Required, field)
		require.Contains(t, items.Properties, field)
	}
	require.Contains(t, schema.Properties, "rollout_ids")
}

func TestMemoryCitationToolDropsInvalidEntries(t *testing.T) {
	tool := citationToolOf(t)
	args := `{"entries":[
		{"path":"MEMORY.md","line_start":234,"line_end":236,"note":"kept"},
		{"path":"","line_start":1,"line_end":1,"note":"refused: blank path"},
		{"path":"MEMORY.md","line_start":9,"line_end":8,"note":"refused: end before start"}
	]}`
	result, err := tool.Handle(context.Background(), args)
	require.NoError(t, err)
	text, ok := result.(string)
	require.True(t, ok, "the model-facing answer is the fixed sentence, got %#v", result)
	require.Equal(t, "Recorded 1 memory citation(s).", text)

	// The structured facts ride the captured completion payload.
	ctx := WithToolCompletionCapture(context.Background())
	_, err = tool.Handle(ctx, args)
	require.NoError(t, err)
	payload, ok := ToolCompletionFromContext(ctx)
	require.True(t, ok)
	m := payload.Output
	require.Equal(t, 1, m["recorded"])
	citations, ok := m["citations"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, citations, 1)
	require.Equal(t, "MEMORY.md", citations[0]["path"])

	// Nothing valid: the sentence says so, and no citation list exists.
	empty, err := tool.Handle(context.Background(), `{"entries":[{"path":"","line_start":1,"line_end":1,"note":""}]}`)
	require.NoError(t, err)
	require.Equal(t, "No valid memory citation recorded.", empty)
}

func TestMemoryCitationToolResultNeverEchoesEntries(t *testing.T) {
	tool := citationToolOf(t)
	args := `{"entries":[{"path":"memory_summary.md","line_start":1,"line_end":53,"note":"recall surface rules"}]}`
	result, err := tool.Handle(context.Background(), args)
	require.NoError(t, err)
	text, _ := result.(string)
	require.Equal(t, memory.MemoryCitationToolResultText(1), text)
	for _, banned := range []string{"memory_summary.md", "recall surface rules", "line_start", "entries"} {
		require.NotContains(t, text, banned, "the model-facing answer never echoes the entries")
	}
}

func TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe(t *testing.T) {
	rt, st := memoryEnabledRuntime(t)
	adder := &toolCollector{}
	require.NoError(t, registerSessionAndMemoryTools(adder, st, rt))
	meta, ok := st.ToolMetaByName(memory.MemoryCitationToolName)
	require.True(t, ok, "the citation tool is registered with the memories_* family")
	require.True(t, meta.ReadOnly, "recording provenance is bookkeeping, not a mutation")
	require.True(t, meta.ConcurrencySafe, "it never serializes behind other reads")
	require.Equal(t, "memory", meta.Category)
	// The tool's own description calls it once per answer and never to echo
	// arguments — the contract the model reads.
	tool := citationToolOf(t)
	require.Contains(t, tool.Description(), "once")
	require.Contains(t, tool.Description(), "Never restate")
	_, listed := st.ToolMetaByName("memories_read")
	require.True(t, listed, "the citation tool registers beside the memories_* tools")
}

// TestMemoryCitationToolCardFactsOneEntry pins the facts one valid entry
// produces: the fixed action, the path as target, the line range as suffix,
// and one row.
func TestMemoryCitationToolCardFactsOneEntry(t *testing.T) {
	args := `{"entries":[{"path":"memory_summary.md","line_start":14,"line_end":14,"note":"summary rule"}]}`
	evt := memoryCitationCompletedEvent(t, args)
	facts := BuildCardFacts(evt)
	require.Equal(t, MemoryCitationCardAction, facts.Action)
	require.Equal(t, "memory_summary.md", facts.Target)
	require.Equal(t, "lines 14", facts.Suffix)
	require.NotNil(t, facts.Result)
	require.NotNil(t, facts.Result.MemoryCitations)
	require.Equal(t, 1, facts.Result.MemoryCitations.Recorded)
	require.Len(t, facts.Result.MemoryCitations.Citations, 1)
	entry := facts.Result.MemoryCitations.Citations[0]
	require.Equal(t, "memory_summary.md", entry.Path)
	require.Equal(t, 14, entry.LineStart)
	require.Equal(t, 14, entry.LineEnd)
	require.Equal(t, "summary rule", entry.Note)
}

// TestMemoryCitationToolCardFactsMultipleEntries pins the multi-entry head:
// the first entry's path followed by how many more, the ranges left to rows.
func TestMemoryCitationToolCardFactsMultipleEntries(t *testing.T) {
	args := `{"entries":[
		{"path":"memory_summary.md","line_start":1,"line_end":53,"note":"summary"},
		{"path":"MEMORY.md","line_start":234,"line_end":236,"note":"registry"}
	]}`
	evt := memoryCitationCompletedEvent(t, args)
	facts := BuildCardFacts(evt)
	require.Equal(t, MemoryCitationCardAction, facts.Action)
	require.Equal(t, "memory_summary.md +1", facts.Target)
	require.Equal(t, "", facts.Suffix, "several entries word their ranges in the rows")
	require.Len(t, facts.Result.MemoryCitations.Citations, 2)
	rows := memoryCitationCardRows(facts.Result.MemoryCitations)
	require.Len(t, rows, 2)
	require.Contains(t, rows[0], "memory_summary.md")
	require.Contains(t, rows[0], "lines 1-53")
	require.Contains(t, rows[1], "MEMORY.md")
	require.Contains(t, rows[1], "lines 234-236")
}

// TestMemoryCitationToolCardFactsNoValidEntry pins the empty case: the card is
// the head over an empty body, with no facts branch of its own.
func TestMemoryCitationToolCardFactsNoValidEntry(t *testing.T) {
	args := `{"entries":[{"path":"","line_start":1,"line_end":1,"note":"refused"}]}`
	evt := memoryCitationCompletedEvent(t, args)
	facts := BuildCardFacts(evt)
	require.Equal(t, MemoryCitationCardAction, facts.Action)
	require.Equal(t, "", facts.Target)
	require.Equal(t, "", facts.Suffix)
	require.Nil(t, facts.Result.MemoryCitations, "a refused entry never reaches the card")
	require.Nil(t, facts.Result.GenericCard, "no generic card over the raw arguments")
}

// TestMemoryCitationToolCardTextHasNoInternalNames walks the rendered head and
// rows of a completed call and asserts none of the internal vocabulary — tool
// name, schema keys — leaks into what a reader sees.
func TestMemoryCitationToolCardTextHasNoInternalNames(t *testing.T) {
	args := `{"entries":[
		{"path":"extensions/ad_hoc_notes.md","line_start":3,"line_end":9,"note":"standing rule"},
		{"path":"global/memory_summary.md","line_start":1,"line_end":20,"note":""}
	],"rollout_ids":["550e8400-e29b-41d4-a716-446655440000"]}`
	evt := memoryCitationCompletedEvent(t, args)
	facts := BuildCardFacts(evt)
	rendered := strings.Join([]string{facts.Action, facts.Target, facts.Suffix}, " ")
	rendered += "\n" + strings.Join(memoryCitationCardRows(facts.Result.MemoryCitations), "\n")
	for _, banned := range []string{
		"report_memory_citations", "entries", "line_start", "line_end", "rollout_ids",
		"citations", "recorded",
	} {
		require.NotContains(t, rendered, banned)
	}
	require.Contains(t, rendered, MemoryCitationCardAction)
	require.Contains(t, rendered, "extensions/ad_hoc_notes.md")
}

// TestMemoryCitationCardHeadMatchesInvocationLabel keeps the invocation label
// (what other transcripts read for this call) saying the same thing the card
// head says.
func TestMemoryCitationCardHeadMatchesInvocationLabel(t *testing.T) {
	args := `{"entries":[{"path":"MEMORY.md","line_start":10,"line_end":12,"note":"x"}]}`
	evt := memoryCitationCompletedEvent(t, args)
	target, _ := memoryCitationCardHeader(evt)
	label, ok := memoryCitationInvocationLabel(evt)
	require.True(t, ok)
	require.True(t, strings.Contains(label, target) && strings.HasPrefix(label, "used memory"))
}

// memoryCitationCompletedEvent builds the completed step event a citation call
// produces: the fixed sentence as the model-facing text, the structured output
// the handler captured on its completion payload.
func memoryCitationCompletedEvent(t *testing.T, args string) StepEvent {
	t.Helper()
	tool := citationToolOf(t)
	ctx := WithToolCompletionCapture(context.Background())
	result, err := tool.Handle(ctx, args)
	require.NoError(t, err)
	require.IsType(t, "", result)
	payload, ok := ToolCompletionFromContext(ctx)
	require.True(t, ok, "the handler captured its structured completion")
	return StepEvent{
		Kind:     StepKindToolCompleted,
		StepID:   "step-citation",
		ToolName: memory.MemoryCitationToolName,
		Output:   payload.Output,
	}
}

// memoryCitationCardRows is the row text a surface draws from the facts, one
// per recorded entry — the wording MemoryCitationRowText pins for every
// surface.
func memoryCitationCardRows(card *CardFactsMemoryCitations) []string {
	if card == nil {
		return nil
	}
	rows := make([]string, 0, len(card.Citations))
	for _, entry := range card.Citations {
		rows = append(rows, MemoryCitationRowText(llm.MemoryCitationEntry{
			Path: entry.Path, LineStart: entry.LineStart, LineEnd: entry.LineEnd, Note: entry.Note,
		}))
	}
	return rows
}

// toolCollector records every tool registerSessionAndMemoryTools adds.
type toolCollector struct {
	tools []*llm.Tool
}

func (c *toolCollector) AddTool(tool *llm.Tool) error {
	c.tools = append(c.tools, tool)
	return nil
}

// TestMemoryCitationToolRegisteredUnderMemoryGate walks the real registration:
// memory on → the tool is offered; memory off or a batch project → it is not,
// exactly like memories_read.
func TestMemoryCitationToolRegisteredUnderMemoryGate(t *testing.T) {
	rt, st := memoryEnabledRuntime(t)
	adder := &toolCollector{}
	require.NoError(t, registerSessionAndMemoryTools(adder, st, rt))
	require.True(t, citationToolIn(adder.tools), "memory on offers the citation tool")

	rt.Cfg.Features.Memories = boolRef(false)
	off := &toolCollector{}
	offState := NewState(t.TempDir())
	require.NoError(t, registerSessionAndMemoryTools(off, offState, rt))
	require.False(t, citationToolIn(off.tools), "memory off offers nothing to cite with")

	rt.Cfg.Features.Memories = boolRef(true)
	rt.ProjectType = state.ProjectTypeBatch
	batch := &toolCollector{}
	batchState := NewState(t.TempDir())
	require.NoError(t, registerSessionAndMemoryTools(batch, batchState, rt))
	require.False(t, citationToolIn(batch.tools), "a batch task has no memory to cite")
	_ = event.ToolMeta{}
}

func citationToolIn(tools []*llm.Tool) bool {
	for _, tool := range tools {
		if tool.Name() == memory.MemoryCitationToolName {
			return true
		}
	}
	return false
}
