package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/stretchr/testify/require"
)

// cardFactsCase is one corpus entry's input: the step event (or, for the
// constructors without a step, the arguments) the facts are built from.
// Everything in the golden file is derived, never hand-written.
type cardFactsCase struct {
	evt StepEvent
	// notRun builds the facts of a call that never ran, with this reason.
	notRunStatus string
	notRunReason string
	// providerSearch builds a provider web search's meta-only facts.
	searchDetail   string
	searchAgentID  string
	searchComplete bool
}

// cardFactsCases is the corpus: every built-in tool family in its settled
// states, the three lifecycle boundaries, the refusals and the never-ran rows.
// Inputs are synthetic — no real session ids, paths or secrets may ever enter
// the golden file.
func cardFactsCases() map[string]cardFactsCase {
	completed := func(stepID, toolName string, input, output map[string]any) StepEvent {
		return StepEvent{
			Kind:     event.RunEventToolCompleted,
			StepID:   stepID,
			ToolName: toolName,
			Input:    input,
			Output:   output,
			Duration: 1500 * time.Millisecond,
		}
	}
	return map[string]cardFactsCase{
		// --- File family ---
		"read_file_completed": {
			evt: completed("step-read-1", "read_file",
				map[string]any{"file_path": "/repo/main.go"},
				map[string]any{"preview_text": "1|package main\n2|\n", "result_lines": 2, "offset": 0},
			),
		},
		"read_file_image": {
			evt: completed("step-read-img", "read_file",
				map[string]any{"file_path": "/repo/pic.png"},
				map[string]any{
					"preview_kind": "image", "abs_path": "/repo/pic.png",
					"image_mime": "image/png", "image_width": 640, "image_height": 480,
					"image_bytes": 2048, "image_scaled": true,
				},
			),
		},
		"read_file_pdf": {
			evt: completed("step-read-pdf", "read_file",
				map[string]any{"file_path": "/repo/doc.pdf"},
				map[string]any{
					"preview_kind": "image", "abs_path": "/repo/doc.pdf",
					"pdf_page_count": 3, "pdf_rendered": 2, "pdf_pages": []int{1, 2},
				},
			),
		},
		"write_file_created": {
			evt: completed("step-write-1", "write_file",
				map[string]any{"file_path": "/repo/a.go"},
				map[string]any{"turn_diff": map[string]any{
					"path": "a.go", "added": 5, "deleted": 0,
					"unified_diff": "@@ -0,0 +1,5 @@\n+package a\n",
				}},
			),
		},
		"edit_file_edited": {
			evt: completed("step-edit-1", "edit_file",
				map[string]any{"file_path": "/repo/a.go"},
				map[string]any{"turn_diff": map[string]any{
					"path": "a.go", "added": 2, "deleted": 1,
					"unified_diff": "@@ -1 +1 @@\n-a\n+b",
				}},
			),
		},
		// --- Shell family ---
		"shell_ok": {
			evt: completed("step-shell-ok", "shell",
				map[string]any{"command": "make"},
				map[string]any{"stdout": "hello\n", "exit_code": 0},
			),
		},
		"shell_failed_exit": {
			evt: completed("step-shell-fail", "shell",
				map[string]any{"command": "make"},
				map[string]any{"stdout": "partial\n", "stderr": "no rule to make target 'x'\n", "exit_code": 2},
			),
		},
		"shell_truncated_spooled": {
			evt: completed("step-shell-trunc", "shell",
				map[string]any{"command": "make"},
				map[string]any{"stdout": "x", "exit_code": 0, "stdout_omitted_bytes": 412000, "retrieve_id": 7},
			),
		},
		"apply_patch_files": {
			evt: completed("step-patch-1", "apply_patch",
				map[string]any{"patch": "*** Begin Patch\n*** Update File: a.go\n"},
				map[string]any{
					"apply_patch": true, "exit_code": 0,
					"files": []any{
						map[string]any{
							"operation": "update", "display_path": "a.go",
							"turn_diff": map[string]any{
								"path": "a.go", "added": 1, "deleted": 0,
								"unified_diff": "@@ -1 +1 @@\n+a\n",
							},
						},
					},
				},
			),
		},
		// --- Process family ---
		"process_wait": {
			evt: completed("step-proc-1", "process",
				map[string]any{"action": "wait", "id": 3, "command": "sleep 30"},
				map[string]any{"output": `{"id":3,"command":"sleep 30","exit_code":0,"running":false}`},
			),
		},
		// --- Web family ---
		"web_fetch_done": {
			evt: completed("step-fetch-1", "web_fetch",
				map[string]any{"url": "https://example.com/a"},
				map[string]any{"output": `{"final_url":"https://example.com/a","status":200,"content_type":"text/markdown","bytes":5,"truncated":false,"body":"hello"}`},
			),
		},
		"web_search_done": {
			evt: completed("step-search-1", "web_search",
				map[string]any{"query": "go test flags"},
				map[string]any{"output": `{"results":[{"title":"A","url":"https://a.example","snippet":"first","published":"2026-01-02"},{"title":"B","url":"https://b.example","snippet":"second"}]}`},
			),
		},
		// --- LSP / retrieve ---
		"lsp_definition": {
			evt: completed("step-lsp-1", "lsp",
				map[string]any{"operation": "definition", "symbol": "Query"},
				map[string]any{"operation": "definition", "result_count": 1, "output": "/repo/q.go:10:5"},
			),
		},
		"retrieve_output_done": {
			evt: completed("step-retr-1", "retrieve_output",
				map[string]any{"id": 7},
				map[string]any{"output": "the recovered output"},
			),
		},
		// --- Memory family ---
		"memories_search_done": {
			evt: completed("step-mem-1", "memories_search",
				map[string]any{"queries": []string{"card facts"}},
				map[string]any{"output": `{"notes":[{"path":"extensions/ad_hoc/notes/a.md","line_start":1,"line_end":2,"note":"facts"}],"truncated":false}`},
			),
		},
		"memories_note_saved": {
			evt: completed("step-mem-2", "memories_add_ad_hoc_note",
				map[string]any{"filename": "memory.md", "note": "remember the card facts"},
				map[string]any{"output": `{"path":"extensions/ad_hoc/notes/memory.md"}`},
			),
		},
		// --- Todo / plan ---
		"session_todo_set": {
			evt: completed("step-todo-1", "session_todo",
				map[string]any{"action": "set"},
				map[string]any{"title": "Updated Plan", "items": []any{
					map[string]any{"id": "1", "content": "build the facts", "status": "completed"},
					map[string]any{"id": "2", "content": "double-write them", "status": "pending"},
				}},
			),
		},
		"enter_plan_mode_done": {
			evt: completed("step-plan-1", "enter_plan_mode",
				map[string]any{"reason": "design the facts"},
				map[string]any{"output": `{"mode":"plan"}`},
			),
		},
		"exit_plan_mode_done": {
			evt: completed("step-plan-2", "exit_plan_mode", nil,
				map[string]any{"output": `{"mode":"agent","plan_file":"/tmp/plans/p/plan.md","message":"Exited plan mode. You can now make edits."}`},
			),
		},
		"exit_plan_mode_plan_only": {
			evt: completed("step-plan-3", "exit_plan_mode", nil,
				map[string]any{"output": `{"mode":"agent","plan_file":"/tmp/plans/p/q3.md","plan_only":true,"message":"The user kept this plan as the deliverable."}`},
			),
		},
		// --- Ask / permissions ---
		"user_interaction_answered": {
			evt: completed("step-ask-1", "user_interaction",
				map[string]any{"questions": []any{
					map[string]any{"header": "Mode", "question": "Which mode?", "options": []any{
						map[string]any{"label": "Fast"},
						map[string]any{"label": "Thorough"},
					}},
				}},
				map[string]any{"answers": map[string]any{
					"Mode": map[string]any{"selections": []any{"Thorough"}, "other": ""},
				}},
			),
		},
		"user_interaction_declined": {
			evt: DeniedToolStep("step-ask-2", "user_interaction",
				map[string]any{"questions": []any{
					map[string]any{"header": "Mode", "question": "Which mode?", "options": []any{
						map[string]any{"label": "Fast"},
					}},
				}},
				"",
			),
		},
		"request_permissions_approved": {
			evt: completed("step-perm-1", "request_permissions",
				map[string]any{"reason": "write the plan"},
				map[string]any{
					"approval_status": "approved",
					"permissions":     map[string]any{"file_system": map[string]any{"write": []string{"/repo/plans"}}},
					"scope":           "turn",
				},
			),
		},
		"request_permissions_denied": {
			evt: completed("step-perm-2", "request_permissions", nil,
				map[string]any{
					"approval_status": "denied",
					"approval_reason": "denied by the permission policy",
					"permissions":     map[string]any{"network": map[string]any{"enabled": true}},
				},
			),
		},
		// --- Notes ---
		"intermediate_notes_read": {
			evt: completed("step-notes-1", "intermediate_tool",
				map[string]any{"action": "read"},
				map[string]any{"action": "read", "content": "# findings\n- the card facts are bounded"},
			),
		},
		// --- Skill / capture / budget ---
		"skill_loaded_via_read": {
			evt: completed("step-skill-1", "read_file",
				map[string]any{"file_path": "/repo/.forebrain/skills/review/SKILL.md"},
				map[string]any{"preview_kind": "skill", "skill_name": "review", "skill_path": "/repo/.forebrain/skills/review/SKILL.md"},
			),
		},
		"skill_published": {
			evt: completed("step-skill-2", "skill_publish",
				map[string]any{"name": "deploy"},
				map[string]any{"skill_version": 3},
			),
		},
		"capture_browser": {
			evt: completed("step-cap-1", "capture",
				map[string]any{"mode": "browser", "url": "https://example.com"},
				map[string]any{"output": `{"mode":"browser","url":"https://example.com"}`},
			),
		},
		"context_budget_done": {
			evt: completed("step-budget-1", "context_budget", nil,
				map[string]any{"output": `{"percent_left_before_auto_compact":42,"auto_compact_at_tokens":200000}`},
			),
		},
		// --- Peers / models ---
		"peer_list_done": {
			evt: completed("step-peer-1", "peer_list", nil,
				map[string]any{"output": `{"agents":[{"name":"main","ref":"run-1","kind":"primary","status":"running","task":"review"}],"note":""}`},
			),
		},
		"peer_send_done": {
			evt: completed("step-peer-2", "peer_send",
				map[string]any{"to": "main", "message": "please review the plan"},
				map[string]any{"output": `{"status":"sent","to":"main","peer_status":"running"}`},
			),
		},
		"list_usable_models_done": {
			evt: completed("step-models-1", "list_usable_models", nil,
				map[string]any{"output": `{"models":[{"id":"llm_a","provider":"zhipuai","model":"glm-5.3","current":true,"efforts":["low","high"],"default_effort":"high"}],"note":""}`},
			),
		},
		// --- Subagent / present_files (facts ride the shared meta) ---
		"subagent_run_done": {
			evt: completed("step-sub-1", "subagent_run",
				map[string]any{"task": "look into the flaky test", "subagent_type": "explore"},
				map[string]any{"output": `{"status":"completed","execution_id":"exec-1"}`},
			),
		},
		"present_files_done": {
			evt: completed("step-present-1", "present_files",
				map[string]any{},
				map[string]any{"presented": []any{
					map[string]any{"id": "1", "title": "report", "name": "report.md", "kind": "document", "rel_path": "report.md", "size": 1200},
				}},
			),
		},
		// --- MCP / migrated / unknown ---
		"mcp_tool_done": {
			evt: completed("step-mcp-1", "mcp__fs__list",
				map[string]any{"path": "/repo"},
				map[string]any{"output": "a.go\nb.go\n"},
			),
		},
		"migrated_unknown_tool": {
			evt: completed("step-mig-1", "SendMessage",
				map[string]any{},
				map[string]any{"output": "Message sent."},
			),
		},
		// --- States ---
		"denied_with_words": {
			evt: DeniedToolStep("step-deny-1", "shell",
				map[string]any{"command": "rm -rf vendor"},
				"use git clean instead",
			),
		},
		"web_fetch_no_body": {
			evt: completed("step-fail-1", "web_fetch",
				map[string]any{"url": "https://example.com/a"},
				map[string]any{},
			),
		},
		"failed_call.Error": {
			evt: func() StepEvent {
				e := completed("step-fail-2", "read_file",
					map[string]any{"file_path": "/repo/gone.go"}, map[string]any{})
				e.Error = "stat /repo/gone.go: no such file or directory"
				return e
			}(),
		},
		"canceled_call": {
			evt: func() StepEvent {
				e := completed("step-cancel-1", "shell",
					map[string]any{"command": "sleep 30"}, map[string]any{})
				e.Canceled = true
				return e
			}(),
		},
		"started_running": {
			evt: StepEvent{
				Kind:      event.RunEventToolStarted,
				StepID:    "step-start-1",
				ToolName:  "shell",
				Input:     map[string]any{"command": "make"},
				StartedAt: time.UnixMilli(1_000_000),
			},
		},
		"delta_running": {
			evt: StepEvent{
				Kind:     event.RunEventToolOutputDelta,
				StepID:   "step-start-1",
				ToolName: "shell",
				Input:    map[string]any{"command": "make"},
				Output:   map[string]any{"chunk": "compiling…"},
			},
		},
		// --- The rows no surface draws: facts still say what happened ---
		"not_run_steer_preempted":   {notRunStatus: "not_run", notRunReason: CardReasonSteerPreempted},
		"not_run_cancelled":         {notRunStatus: "not_run", notRunReason: CardReasonCancelledBeforeStart},
		"not_run_rejection_stopped": {notRunStatus: "not_run", notRunReason: CardReasonRejectionStopped},
		"not_run_plan_review":       {notRunStatus: "denied", notRunReason: CardReasonPlanReviewDelivered},
		"provider_search_running":   {searchDetail: "", searchComplete: false, searchAgentID: "agent-1"},
		"provider_search_done":      {searchDetail: "card facts budgets", searchComplete: true},
	}
}

// cardFactsOf renders one case the way the writers do: a step through
// CardFactsJSON, a never-ran row through NotRunCardFactsJSON, a provider
// search through CardFactsJSONFromMeta over the same meta the payload carries.
func cardFactsOf(t *testing.T, name string, c cardFactsCase) json.RawMessage {
	t.Helper()
	switch {
	case c.notRunReason != "":
		toolName := "shell"
		if strings.Contains(name, "plan_review") {
			toolName = "exit_plan_mode"
		}
		return NotRunCardFactsJSON(toolName, c.notRunStatus, c.notRunReason)
	case c.searchDetail != "" || c.searchAgentID != "" || name == "provider_search_running":
		meta := ProviderWebSearchMeta(c.searchDetail, c.searchComplete, c.searchAgentID)
		return CardFactsJSONFromMeta(meta, c.searchComplete)
	default:
		return CardFactsJSON(c.evt)
	}
}

// TestCardFactsCorpus pins the facts document every writer produces. The file
// in testdata is the contract stages B–C render from; a change that cannot be
// reproduced from the step alone fails here.
func TestCardFactsCorpus(t *testing.T) {
	golden := filepath.Join("testdata", "card_facts_corpus.json")
	cases := cardFactsCases()
	got := make(map[string]json.RawMessage, len(cases))
	for name, c := range cases {
		raw := cardFactsOf(t, name, c)
		require.NotNil(t, raw, "case %s must produce facts", name)
		var probe map[string]any
		require.NoError(t, json.Unmarshal(raw, &probe), "case %s must marshal legal JSON", name)
		require.Equal(t, float64(CardFactsVersion), probe["v"], "case %s must carry the version", name)
		require.NotEmpty(t, probe["tool"], "case %s must name its tool", name)
		got[name] = raw
	}
	if os.Getenv("UPDATE_CARD_FACTS_CORPUS") == "1" {
		b, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(golden, append(b, '\n'), 0o644))
	}
	raw, err := os.ReadFile(golden)
	require.NoError(t, err, "run with UPDATE_CARD_FACTS_CORPUS=1 to write the corpus")
	// Both sides round-trip through the JSON tree, so an indented golden and
	// the compact facts compare as the same document.
	var want map[string]any
	normalized := make(map[string]any, len(got))
	require.NoError(t, json.Unmarshal(raw, &want))
	for name, entry := range got {
		var v any
		require.NoError(t, json.Unmarshal(entry, &v), "case %s must decode", name)
		normalized[name] = v
	}
	require.Equal(t, want, normalized,
		"card facts drifted from testdata/card_facts_corpus.json — 更新语料（UPDATE_CARD_FACTS_CORPUS=1）并确认下游 golden 同步变红")
}

// TestCardFactsParityWithLegacyDisplay compares, per corpus family, the facts
// a reader can derive from the facts with the facts read back from the legacy
// display body — the invariant that makes the double write one card, not two.
func TestCardFactsParityWithLegacyDisplay(t *testing.T) {
	t.Parallel()
	cases := cardFactsCases()

	// Shell: the card facts read back from the body are the facts the step
	// carries, streams and omissions alike.
	for _, name := range []string{"shell_ok", "shell_failed_exit", "shell_truncated_spooled"} {
		evt := cases[name].evt
		facts, ok := ParseCardFacts(CardFactsJSON(evt))
		require.True(t, ok)
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		parsed, ok := ParseShellCard(body)
		require.True(t, ok, "%s: legacy body must stay a shell card", name)
		require.Equal(t, parsed.Stdout, facts.Result.Shell.Stdout, name)
		require.Equal(t, parsed.Stderr, facts.Result.Shell.Stderr, name)
		require.Equal(t, parsed.ExitCode, facts.Result.Shell.ExitCode, name)
		require.Equal(t, parsed.StdoutOmittedBytes, facts.Result.Shell.StdoutOmittedBytes, name)
		require.Equal(t, parsed.RetrieveID, facts.Result.Shell.RetrieveID, name)
	}

	// File: the turn diff read back from the body is the diff the facts carry.
	for _, name := range []string{"write_file_created", "edit_file_edited"} {
		evt := cases[name].evt
		facts, ok := ParseCardFacts(CardFactsJSON(evt))
		require.True(t, ok)
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		parsed, ok := ParseFileDiff(body)
		require.True(t, ok, "%s: legacy body must keep the turn diff", name)
		require.Equal(t, parsed.Path, facts.Result.File.Diff.Path, name)
		require.Equal(t, parsed.Added, facts.Result.File.Diff.Added, name)
		require.Equal(t, parsed.Deleted, facts.Result.File.Diff.Deleted, name)
		require.Equal(t, strings.TrimSpace(parsed.UnifiedDiff), strings.TrimSpace(facts.Result.File.Diff.UnifiedDiff), name)
	}

	// Header: the facts' three parts are the parts the shared derivation
	// produces for the same call — DisplayHeaderParts, whose suffix carries no
	// duration: that rides DurationMs, the fact, not a wording of it.
	for _, name := range []string{"read_file_completed", "write_file_created", "edit_file_edited", "shell_ok", "web_search_done", "lsp_definition", "denied_with_words", "canceled_call", "exit_plan_mode_plan_only"} {
		evt := cases[name].evt
		facts, ok := ParseCardFacts(CardFactsJSON(evt))
		require.True(t, ok)
		meta := BuildToolMeta(evt)
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		frame := DisplayFrame{
			Title:    meta.ToolName,
			Summary:  SummarizeToolStep(evt),
			Meta:     meta,
			Final:    true,
			Content:  body,
			Duration: evt.Duration,
		}
		parts := DisplayHeaderParts(frame, "")
		require.Equal(t, parts.Action, facts.Action, "%s: action parity", name)
		require.Equal(t, parts.Target, facts.Target, "%s: target parity", name)
		require.Equal(t, parts.Suffix, facts.Suffix, "%s: suffix parity", name)
		require.Equal(t, evt.Duration.Milliseconds(), facts.DurationMs, "%s: duration fact parity", name)
	}

	// Process and the rosters: the rows the facts carry are the rows the
	// surface's answer reader produces from the same card.
	for _, name := range []string{"process_wait", "peer_list_done", "peer_send_done", "list_usable_models_done"} {
		evt := cases[name].evt
		facts, ok := ParseCardFacts(CardFactsJSON(evt))
		require.True(t, ok)
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		legacy, ok := ReadableToolAnswer(strings.ToLower(evt.ToolName), body, evt.Input)
		require.True(t, ok, "%s: legacy body must stay a readable answer", name)
		var fromFacts ReadableAnswer
		switch {
		case facts.Result.Process != nil:
			fromFacts = *facts.Result.Process
		case facts.Result.Peers != nil:
			fromFacts = *facts.Result.Peers
		default:
			t.Fatalf("%s: no readable branch", name)
		}
		require.Equal(t, legacy.String(), fromFacts.String(), name)
	}

	// Memory: the facts' rows are what the shared answer reader derives from
	// the same raw payload the Markdown renderer draws its body from.
	evt := cases["memories_search_done"].evt
	facts, ok := ParseCardFacts(CardFactsJSON(evt))
	require.True(t, ok)
	rows, ok := ReadToolAnswer(rawAnswerText(evt.Output))
	require.True(t, ok)
	require.NotNil(t, facts.Result.Memory)
	require.Equal(t, rows.String(), facts.Result.Memory.String())

	// Web search: the facts' rows are the search display's rows.
	evt = cases["web_search_done"].evt
	var pfacts CardFacts
	pfacts, ok = ParseCardFacts(CardFactsJSON(evt))
	require.True(t, ok)
	facts = pfacts
	payload, _ := decodeWebSearchPayload(rawAnswerText(evt.Output))
	display, ok := webSearchDisplayFromValue(payload, 0)
	require.True(t, ok)
	require.Len(t, facts.Result.Web.Results, len(display.Results))
	for i, row := range display.Results {
		require.Equal(t, row.Title, facts.Result.Web.Results[i].Title)
		require.Equal(t, row.URL, facts.Result.Web.Results[i].URL)
	}

	// Ask: the facts' questions and answers are the card's entries.
	evt = cases["user_interaction_answered"].evt
	facts, ok = ParseCardFacts(CardFactsJSON(evt))
	require.True(t, ok)
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	require.Contains(t, body, "Thorough")
	require.Len(t, facts.Result.Ask.Questions, 1)
	require.Equal(t, "Mode", facts.Result.Ask.Questions[0].Header)
	require.Len(t, facts.Result.Ask.Answers, 1)
	require.Equal(t, []string{"Thorough"}, facts.Result.Ask.Answers[0].Selections)
}

// TestCardFactsLifecycleEventsCarryFacts proves the double write: all three
// canonical boundaries carry the same facts document, and the legacy fields
// they sit beside are untouched.
func TestCardFactsLifecycleEventsCarryFacts(t *testing.T) {
	t.Parallel()
	base := StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "step-1",
		ToolName: "shell",
		Input:    map[string]any{"command": "make"},
		Output:   map[string]any{"stdout": "hello\n", "exit_code": 0},
		Duration: 1500 * time.Millisecond,
	}

	started := base
	started.Kind = event.RunEventToolStarted
	started.Output = nil
	started.Duration = 0
	delta := base
	delta.Kind = event.RunEventToolOutputDelta
	delta.Output = map[string]any{"chunk": "compiling…"}
	delta.Duration = 0

	for _, tc := range []struct {
		name   string
		evt    StepEvent
		status string
		chunk  string
	}{
		{"started", started, "running", ""},
		{"delta", delta, "running", "compiling…"},
		{"completed", base, "completed", ""},
	} {
		ev, ok := RunEventFromStep(context.Background(), "s1", "r1", "test", tc.evt)
		require.True(t, ok, tc.name)
		raw, err := json.Marshal(ev.Payload)
		require.NoError(t, err, tc.name)
		var probe struct {
			Summary      string          `json:"summary"`
			DisplayBody  string          `json:"display_body"`
			Text         string          `json:"text"`
			DisplayFacts json.RawMessage `json:"display_facts"`
			ToolMeta     struct {
				Status string `json:"status"`
			} `json:"tool_meta"`
		}
		require.NoError(t, json.Unmarshal(raw, &probe), tc.name)
		// The legacy fields are still written.
		require.NotEmpty(t, probe.Summary, tc.name)
		require.Equal(t, tc.chunk, probe.Text, tc.name)
		if tc.name == "completed" {
			require.NotEmpty(t, probe.DisplayBody, tc.name)
		}
		// The facts ride beside them, decode to the same call, and say the
		// same status the meta says.
		facts, ok := ParseCardFacts(probe.DisplayFacts)
		require.True(t, ok, "%s: display_facts must parse", tc.name)
		require.Equal(t, CardFactsVersion, facts.V, tc.name)
		require.Equal(t, "shell", facts.Tool, tc.name)
		require.Equal(t, tc.status, facts.Status, tc.name)
		require.Equal(t, probe.ToolMeta.Status, facts.Status, tc.name)
		require.Equal(t, "make", facts.Target, tc.name)
		if tc.name == "completed" {
			require.NotNil(t, facts.Result, tc.name)
			require.NotNil(t, facts.Result.Meta, tc.name)
		} else {
			require.Nil(t, facts.Result, "%s: a boundary without a result carries no result facts", tc.name)
		}
	}
}

// TestCardFactsDroppedStepsCarryNoFacts keeps the plan-projection and
// invisibility rules intact: a step the plan card already represents and a
// step no surface draws produce no event at all, and a tool-less step produces
// no facts.
func TestCardFactsDroppedStepsCarryNoFacts(t *testing.T) {
	t.Parallel()
	require.Nil(t, CardFactsJSON(StepEvent{Kind: event.RunEventToolCompleted, ToolName: "  "}))
	plan := StepEvent{Kind: event.RunEventToolCompleted, ToolName: "session_todo", Output: map[string]any{"title": "t"}}
	if _, ok := RunEventFromStep(context.Background(), "s1", "r1", "test", plan); ok {
		t.Fatal("a plan-rendering step must not become a tool event")
	}
}

// TestParseCardFactsRejectsUnusableDocuments pins the fallback rule: missing,
// malformed and unknown-version facts all read as no facts, and the legacy
// body stays the only thing a reader can render from.
func TestParseCardFactsRejectsUnusableDocuments(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string][]byte{
		"missing":        nil,
		"blank":          []byte("   "),
		"malformed":      []byte("{\"v\":1,\"tool\":\"shell\""),
		"unknown-future": []byte(`{"v":2,"tool":"shell","status":"completed"}`),
		"zero-version":   []byte(`{"tool":"shell","status":"completed"}`),
		"no-tool":        []byte(`{"v":1,"status":"completed"}`),
	} {
		facts, ok := ParseCardFacts(raw)
		require.False(t, ok, "%s must read as no facts", name)
		require.Equal(t, CardFacts{}, facts, name)
	}
	facts, ok := ParseCardFacts([]byte(`{"v":1,"tool":"shell","status":"completed"}`))
	require.True(t, ok)
	require.Equal(t, "shell", facts.Tool)
}

// TestCardFactsBudgets bounds the facts the way the plan demands: no payload
// past the content budget, no input past the input budget, no document past
// the total, and every cut marked and accounted for instead of silent.
func TestCardFactsBudgets(t *testing.T) {
	t.Parallel()
	t.Run("huge_shell_output", func(t *testing.T) {
		huge := strings.Repeat("x", 2*MaxCardFactsContentBytes)
		evt := StepEvent{
			Kind:     event.RunEventToolCompleted,
			ToolName: "shell",
			Input:    map[string]any{"command": "cat big.log"},
			Output: map[string]any{
				"stdout": huge, "exit_code": 0,
				"stdout_omitted_bytes": len(huge), "retrieve_id": 42,
			},
		}
		raw := CardFactsJSON(evt)
		facts, ok := ParseCardFacts(raw)
		require.True(t, ok)
		require.LessOrEqual(t, len(raw), MaxCardFactsJSONBytes)
		require.LessOrEqual(t, len(facts.Result.Shell.Stdout), MaxCardFactsContentBytes)
		require.True(t, facts.Result.Shell.StdoutOmittedBytes == len(huge), "the tool's own omission note survives")
		require.Equal(t, int64(42), facts.RetrieveID, "the spool id survives")
	})

	t.Run("huge_input_is_rebuilt_not_truncated_bytes", func(t *testing.T) {
		huge := strings.Repeat("q", 64_000)
		evt := StepEvent{
			Kind:     event.RunEventToolCompleted,
			ToolName: "shell",
			Input:    map[string]any{"command": "grep", "pattern": huge, "big": huge},
			Output:   map[string]any{"exit_code": 1},
		}
		raw := CardFactsJSON(evt)
		facts, ok := ParseCardFacts(raw)
		require.True(t, ok)
		encoded, err := json.Marshal(facts.Result.Meta.Input)
		require.NoError(t, err)
		require.LessOrEqual(t, len(encoded), MaxCardFactsInputBytes)
		require.True(t, facts.Truncated, "a rebuilt input marks the facts truncated")
		// The JSON itself stays whole: decode proves it was never cut mid-way.
		var probe map[string]any
		require.NoError(t, json.Unmarshal(raw, &probe))
	})

	t.Run("total_budget_sheds_payloads_and_accounts_for_them", func(t *testing.T) {
		// One hundred changed files whose diffs alone pass the total budget.
		files := make([]any, 0, MaxCardFactsItems)
		diff := strings.Repeat("+added row\n", MaxCardFactsContentBytes/len("+added row\n"))
		for i := 0; i < MaxCardFactsItems; i++ {
			files = append(files, map[string]any{
				"operation": "update", "display_path": "f.go",
				"turn_diff": map[string]any{
					"path": "f.go", "added": 1, "deleted": 0, "unified_diff": diff,
				},
			})
		}
		evt := StepEvent{
			Kind:     event.RunEventToolCompleted,
			ToolName: "apply_patch",
			Input:    map[string]any{"patch": "*** Begin Patch\n*** Update File: f.go\n"},
			Output:   map[string]any{"apply_patch": true, "files": files, "exit_code": 0},
		}
		raw := CardFactsJSON(evt)
		require.LessOrEqual(t, len(raw), MaxCardFactsJSONBytes, "the document must fit the total budget")
		facts, ok := ParseCardFacts(raw)
		require.True(t, ok, "the shed document must still be legal facts")
		require.True(t, facts.Truncated, "a shed document marks itself truncated")
		require.Greater(t, facts.OmittedBytes, 0, "a shed document accounts for what it left out")
		withoutFacts, err := json.Marshal(event.ToolCallCompletedPayload{Summary: "ran"})
		require.NoError(t, err)
		t.Logf("event/parts double write sizes: completed payload without facts %d bytes, facts alone %d bytes",
			len(withoutFacts), len(raw))
	})

	t.Run("field_cap_is_rune_safe", func(t *testing.T) {
		// A CJK command cut mid-rune would draw a replacement glyph; the cap
		// must cut between runes.
		command := strings.Repeat("汉", MaxCardFactsFieldBytes/3+10)
		evt := StepEvent{
			Kind:     event.RunEventToolCompleted,
			ToolName: "shell",
			Input:    map[string]any{"command": command},
			Output:   map[string]any{"exit_code": 0},
		}
		facts, ok := ParseCardFacts(CardFactsJSON(evt))
		require.True(t, ok)
		require.LessOrEqual(t, len(facts.Target), MaxCardFactsFieldBytes)
		require.True(t, isValidUTF8(facts.Target), "the cut must land between runes")
	})
}

func isValidUTF8(s string) bool {
	return !strings.ContainsRune(s, '\uFFFD')
}

// TestCardFactsNotRunAndProviderSearch pins the two constructors that bypass
// the step: a never-ran row's facts say the status and the reason and no
// header, and a provider search's facts name the query like its card does.
func TestCardFactsNotRunAndProviderSearch(t *testing.T) {
	t.Parallel()
	facts, ok := ParseCardFacts(NotRunCardFactsJSON("shell", "not_run", CardReasonSteerPreempted))
	require.True(t, ok)
	require.Equal(t, "not_run", facts.Status)
	require.Equal(t, CardReasonSteerPreempted, facts.Reason)
	require.Empty(t, facts.Action, "a never-ran row carries no header facts")
	require.Nil(t, facts.Result, "a never-ran row carries no result facts")

	facts, ok = ParseCardFacts(CardFactsJSONFromMeta(ProviderWebSearchMeta("budgets", true, ""), true))
	require.True(t, ok)
	require.Equal(t, "completed", facts.Status)
	require.NotNil(t, facts.Result.Web, "the search's query rides its web branch")
	require.Equal(t, "budgets", facts.Result.Web.Query)
	require.NotNil(t, facts.Result.Meta, "the search's meta rides the shared meta")

	// An unknown-version document from a future build reads as no facts.
	facts, ok = ParseCardFacts([]byte(`{"v":99,"tool":"shell"}`))
	require.False(t, ok)
	require.Equal(t, CardFacts{}, facts)
}

// legacyDisplayOf is the legacy display payload a stored row keeps: the body
// the engine formatted, the summary, the tool meta JSON and the row's own
// execution time.
func legacyDisplayOf(t *testing.T, evt StepEvent) LegacyDisplay {
	t.Helper()
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	metaJSON, err := json.Marshal(BuildToolMeta(evt))
	require.NoError(t, err)
	return LegacyDisplay{
		Body:         strings.TrimSpace(body),
		Summary:      strings.TrimSpace(SummarizeToolStep(evt)),
		ToolMetaJSON: string(metaJSON),
		DurationMs:   evt.Duration.Milliseconds(),
	}
}

// TestLegacyCardFactsFromBodyReadsTheStoredCard pins the one rule the one-shot
// backfill (plan 521D) turns on: facts read out of a legacy display row say
// what the row's own legacy readers say — the shared header derivation and the
// family readers a surface already uses on the body (the shell card and the
// turn diff) — and nothing the row does not record.
func TestLegacyCardFactsFromBodyReadsTheStoredCard(t *testing.T) {
	cases := cardFactsCases()
	for _, name := range []string{
		"read_file_completed", "read_file_image", "write_file_created", "edit_file_edited",
		"shell_ok", "shell_failed_exit", "shell_truncated_spooled", "apply_patch_files",
		"process_wait", "web_fetch_done", "web_search_done", "lsp_definition",
		"retrieve_output_done", "memories_search_done", "session_todo_set",
		"exit_plan_mode_done", "user_interaction_answered", "denied_with_words", "canceled_call",
	} {
		t.Run(name, func(t *testing.T) {
			evt := cases[name].evt
			display := legacyDisplayOf(t, evt)
			raw, ok := LegacyCardFactsFromBody(display)
			require.True(t, ok, "legacy display must convert")
			require.NotEmpty(t, raw)
			require.LessOrEqual(t, len(raw), MaxCardFactsJSONBytes)

			facts, parsed := ParseCardFacts(raw)
			require.True(t, parsed, "facts must read back")

			meta := BuildToolMeta(evt)
			require.Equal(t, CardFactsVersion, facts.V)
			require.Equal(t, meta.ToolName, facts.Tool)
			require.Equal(t, meta.Status, facts.Status)
			require.Equal(t, meta.DenyFeedback, facts.DenyFeedback)
			require.Equal(t, evt.Duration.Milliseconds(), facts.DurationMs)

			// The head is the head the legacy replay drew from the same row:
			// DisplayHeaderParts over the persisted frame.
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			frame := DisplayFrame{
				Title:    meta.ToolName,
				Summary:  strings.TrimSpace(SummarizeToolStep(evt)),
				Meta:     meta,
				Final:    cardFactsStatusIsFinal(meta.Status),
				Content:  strings.TrimSpace(body),
				Duration: evt.Duration,
			}
			parts := DisplayHeaderParts(frame, "")
			require.Equal(t, parts.Action, facts.Action, "action must match the legacy head")
			require.Equal(t, parts.Target, facts.Target, "target must match the legacy head")
			require.Equal(t, parts.Suffix, facts.Suffix, "suffix must match the legacy head")

			require.NotNil(t, facts.Result)
			require.NotNil(t, facts.Result.Meta, "the stored meta rides the facts")
			require.Equal(t, meta.ToolName, facts.Result.Meta.ToolName)

			switch strings.ToLower(meta.ToolName) {
			case "shell":
				if strings.EqualFold(meta.Status, "completed") {
					card, cardOK := ParseShellCard(strings.TrimSpace(body))
					require.True(t, cardOK, "%s: legacy body must stay a shell card", name)
					require.NotNil(t, facts.Result.Shell)
					require.Equal(t, card, *facts.Result.Shell,
						"%s: the facts' shell card must be the card read out of the body", name)
				} else {
					// A refused or stopped call's body is the refusal's own
					// sentence or the stop note, never a shell card: the facts
					// carry no shell branch and the legacy fields stand.
					require.Nil(t, facts.Result.Shell)
				}
			case "write_file", "edit_file":
				diff, diffOK := ParseFileDiff(strings.TrimSpace(body))
				require.True(t, diffOK, "%s: legacy body must keep the turn diff", name)
				require.NotNil(t, facts.Result.File)
				require.NotNil(t, facts.Result.File.Diff)
				require.Equal(t, diff, *facts.Result.File.Diff)
				require.Equal(t, firstString(meta.Input, "file_path", "path"), facts.Result.File.Path)
			}
		})
	}
}

// TestLegacyCardFactsFromBodyCarriesTheFailureReason: a failed row's body is
// the shared failure envelope; the reason read back out of it is classified
// into the facts' ErrorReason the way the live facts classified the event's
// own error.
func TestLegacyCardFactsFromBodyCarriesTheFailureReason(t *testing.T) {
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "step-fail-1",
		ToolName: "shell",
		Input:    map[string]any{"command": "make"},
		Error:    "permission denied: sandbox refused",
		Duration: 250 * time.Millisecond,
	}
	raw, ok := LegacyCardFactsFromBody(legacyDisplayOf(t, evt))
	require.True(t, ok)
	facts, parsed := ParseCardFacts(raw)
	require.True(t, parsed)
	require.Equal(t, "failed", facts.Status)
	require.Equal(t, event.ClassifyToolError("permission denied: sandbox refused"), facts.ErrorReason)
	require.Equal(t, event.ToolErrorPermissionDenied, facts.ErrorReason)
	// A failed call's body is the failure envelope, never a family card.
	require.Nil(t, facts.Result.Shell)
}

// TestLegacyCardFactsFromBodySentinels pins the four hidden drop-key bodies:
// the rows no surface draws are the never-ran facts their live writers'
// documents already named, not a card invented from the sentence.
func TestLegacyCardFactsFromBodySentinels(t *testing.T) {
	metaJSON := `{"tool_name":"shell","status":"not_run","input":{"command":"make"}}`
	for _, tc := range []struct {
		name   string
		body   string
		status string
		reason string
	}{
		{"plan_review_delivered", PlanReviewDeliveredDisplayKey, "denied", CardReasonPlanReviewDelivered},
		{"steer_preempted", SteerPreemptedDisplayKey, "not_run", CardReasonSteerPreempted},
		{"cancelled_before_start", CancelledBeforeStartDisplayKey, "not_run", CardReasonCancelledBeforeStart},
		{"rejection_stopped", RejectionStoppedDisplayKey, "not_run", CardReasonRejectionStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, ok := LegacyCardFactsFromBody(LegacyDisplay{
				Body: tc.body, ToolMetaJSON: `{"tool_name":"shell","status":"completed"}`, DurationMs: 10,
			})
			require.True(t, ok)
			facts, parsed := ParseCardFacts(raw)
			require.True(t, parsed)
			require.Equal(t, "shell", facts.Tool)
			require.Equal(t, tc.status, facts.Status)
			require.Equal(t, tc.reason, facts.Reason)
			// A sentinel row carries no head and no result: no surface draws it.
			require.Empty(t, facts.Action)
			require.Empty(t, facts.Target)
			require.Nil(t, facts.Result)
		})
	}
	// The plain meta keeps its own status when the body says nothing special.
	raw, ok := LegacyCardFactsFromBody(LegacyDisplay{
		Body: "**shell**\n\nstdout:\n\n```text\nok\n```", ToolMetaJSON: metaJSON, DurationMs: 5,
	})
	require.True(t, ok)
	facts, parsed := ParseCardFacts(raw)
	require.True(t, parsed)
	require.Equal(t, "not_run", facts.Status)
	require.Empty(t, facts.Reason)
}

// TestLegacyCardFactsFromBodyKeepsUnreadableRows: a row whose legacy display
// cannot be read with confidence is left exactly as it is — no facts are
// invented and the legacy fallback keeps rendering it.
func TestLegacyCardFactsFromBodyKeepsUnreadableRows(t *testing.T) {
	shellMeta := `{"tool_name":"shell","status":"completed","input":{"command":"make"}}`
	writeMeta := `{"tool_name":"write_file","status":"completed","input":{"file_path":"/repo/a.go"}}`
	big := strings.Repeat("x", DefaultMaxFormattedBody+64)
	for _, tc := range []struct {
		name    string
		display LegacyDisplay
	}{
		{"no_meta", LegacyDisplay{Body: "anything"}},
		{"malformed_meta", LegacyDisplay{Body: "anything", ToolMetaJSON: "{not json"}},
		{"meta_without_tool", LegacyDisplay{Body: "anything", ToolMetaJSON: `{"status":"completed"}`}},
		{"unknown_status", LegacyDisplay{Body: "anything", ToolMetaJSON: `{"tool_name":"shell","status":"exploded"}`}},
		{"empty_status", LegacyDisplay{Body: "anything", ToolMetaJSON: `{"tool_name":"shell"}`}},
		{"truncated_body", LegacyDisplay{
			Body:         "**shell**\n\nstdout:\n\n```text\n" + big + "\n```\n\n_(formatted body truncated for display)_\n",
			ToolMetaJSON: shellMeta,
		}},
		{"shell_body_not_a_card", LegacyDisplay{Body: "plain prose the formatter never wrote", ToolMetaJSON: shellMeta}},
		{"write_body_not_a_diff", LegacyDisplay{
			Body: "lsp diagnostics:\n\n```text\nmain.go:1:1: something\n```", ToolMetaJSON: writeMeta,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, ok := LegacyCardFactsFromBody(tc.display)
			require.False(t, ok, "an unreadable legacy row must stay legacy")
			require.Nil(t, raw)
		})
	}
}

// TestLegacyCardFactsFromCallRebuildsFromTheCall pins the rebuild for a row
// that stored no display part at all: the assistant call it answers supplies
// the tool name and arguments, the row's content supplies the result, and the
// facts are the ones BuildCardFacts produces for that same step.
func TestLegacyCardFactsFromCallRebuildsFromTheCall(t *testing.T) {
	call := LegacyCall{
		ToolName:   "shell",
		Arguments:  `{"command":"make"}`,
		Content:    `{"stdout":"hello\n","stderr":"","exit_code":0}`,
		DurationMs: 1200,
	}
	rebuilt, ok := LegacyCardFactsFromCall(call)
	require.True(t, ok)
	facts, parsed := ParseCardFacts([]byte(rebuilt.FactsJSON))
	require.True(t, parsed)

	var input map[string]any
	require.NoError(t, json.Unmarshal([]byte(call.Arguments), &input))
	var output map[string]any
	require.NoError(t, json.Unmarshal([]byte(call.Content), &output))
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: call.ToolName,
		Input:    input,
		Output:   output,
		Duration: time.Duration(call.DurationMs) * time.Millisecond,
	}
	want := BuildCardFacts(evt)
	require.Equal(t, want.Tool, facts.Tool)
	require.Equal(t, want.Status, facts.Status)
	require.Equal(t, want.Action, facts.Action)
	require.Equal(t, want.Target, facts.Target)
	require.Equal(t, want.DurationMs, facts.DurationMs)
	require.NotNil(t, facts.Result)
	require.NotNil(t, facts.Result.Shell)
	require.Equal(t, "hello", facts.Result.Shell.Stdout, "the shell card trims its edge blank lines, as the live card does")
	// The rebuilt document is exactly the live writer's document for the same
	// step: the rebuild and the live path build one card, not two.
	var wantDoc, gotDoc any
	require.NoError(t, json.Unmarshal(marshalCardFacts(want), &wantDoc))
	require.NoError(t, json.Unmarshal([]byte(rebuilt.FactsJSON), &gotDoc))
	require.Equal(t, wantDoc, gotDoc)

	meta := BuildToolMeta(evt)
	metaJSON, err := json.Marshal(meta)
	require.NoError(t, err)
	require.Equal(t, string(metaJSON), rebuilt.ToolMetaJSON)
	require.Equal(t, strings.TrimSpace(SummarizeToolStep(evt)), rebuilt.Summary)

	// The rebuilt meta decodes to the same ToolMeta the live writer stored.
	var gotMeta ToolMeta
	require.NoError(t, json.Unmarshal([]byte(rebuilt.ToolMetaJSON), &gotMeta))
	require.Equal(t, meta.ToolName, gotMeta.ToolName)
	require.Equal(t, meta.Status, gotMeta.Status)

	// Text content (a failed call's sentence, a plain answer) is not JSON and
	// must never be parsed as an output map: the facts carry the call alone.
	text, ok := LegacyCardFactsFromCall(LegacyCall{
		ToolName: "read_file", Arguments: `{"file_path":"/repo/a.go"}`,
		Content: "Error executing tool 'read_file': context canceled",
	})
	require.True(t, ok)
	textFacts, parsed := ParseCardFacts([]byte(text.FactsJSON))
	require.True(t, parsed)
	require.Equal(t, "read_file", textFacts.Tool)
	require.Equal(t, "completed", textFacts.Status)
	require.NotNil(t, textFacts.Result.File)
	require.Empty(t, textFacts.Result.File.Content, "a sentence is not a read's content")
	require.Nil(t, textFacts.Result.File.Diff)

	// Arguments that are not JSON leave the call's input unknown: no facts.
	for _, bad := range []LegacyCall{
		{ToolName: "", Arguments: `{}`},
		{ToolName: "shell", Arguments: `{"command":`},
	} {
		_, ok := LegacyCardFactsFromCall(bad)
		require.False(t, ok, "%+v must not convert", bad)
	}
}
