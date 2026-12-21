package cardview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

// TestLabelsGolden pins this package's label vocabulary to the same golden
// copy the web's locale tables read.
func TestLabelsGolden(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "tool", "testdata", "card_labels.json"))
	require.NoError(t, err)
	var want []string
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Equal(t, want, Labels())
}

func completed(toolName string, input, output map[string]any) tool.StepEvent {
	return tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "step-" + toolName,
		ToolName: toolName,
		Input:    input,
		Output:   output,
		Duration: 1500 * time.Millisecond,
	}
}

func bodyOf(t *testing.T, evt tool.StepEvent) string {
	t.Helper()
	facts := tool.CardFactsJSON(evt)
	require.NotNil(t, facts)
	return StepBody(facts, evt, tool.DefaultMaxFormattedBody)
}

// Every tool family renders its body from the facts document alone: the event
// carries the same output only as the facts' source, and a stripped event
// renders the same bytes.
func TestStepBodyRendersEveryFamilyFromFacts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		evt  tool.StepEvent
		want string
	}{
		{
			name: "read_file",
			evt:  completed("read_file", map[string]any{"file_path": "/repo/main.go"}, map[string]any{"preview_text": "1|package main\n2|\n", "result_lines": 2, "offset": 0}),
			want: "path: `/repo/main.go`\n\n```go\n1|package main\n2|\n\n```",
		},
		{
			name: "write_file",
			evt: completed("write_file", map[string]any{"file_path": "/repo/a.go"}, map[string]any{"turn_diff": map[string]any{
				"path": "a.go", "added": 1, "deleted": 0, "unified_diff": "@@ -0,0 +1 @@\n+a", "status": "ok",
			}}),
			want: "turn diff: `a.go` (+1/-0)\n\n```diff\n@@ -0,0 +1 @@\n+a\n```",
		},
		{
			name: "edit_file no-op",
			evt: completed("edit_file", map[string]any{"file_path": "/tmp/demo.txt"}, map[string]any{
				"status": "ok", "turn_diff": map[string]any{"path": "/tmp/demo.txt", "added": 0, "deleted": 0, "unified_diff": ""},
			}),
			want: "",
		},
		{
			name: "shell",
			evt:  completed("shell", map[string]any{"command": "make"}, map[string]any{"stdout": "hello\n", "exit_code": 0}),
			want: "**shell**\n\ninput:\n\n```json\n{\n  \"command\": \"make\"\n}\n```\n\nstdout:\n\n```text\nhello\n```\n\noutput:\n\n```json\n{\n  \"exit_code\": 0\n}\n```",
		},
		{
			name: "web_search",
			evt:  completed("web_search", map[string]any{"query": "go"}, map[string]any{"output": `{"results":[{"title":"A","url":"https://a.example","content":"first"}]}`}),
			want: "**1 search result**\n\n1. [A](https://a.example)\n   first",
		},
		{
			name: "user_interaction",
			evt: completed("user_interaction", map[string]any{"questions": []any{
				map[string]any{"header": "Mode", "question": "Which mode?", "options": []any{map[string]any{"label": "Fast"}, map[string]any{"label": "Thorough"}}},
			}}, map[string]any{"answers": map[string]any{"Mode": map[string]any{"selections": []string{"Thorough"}}}}),
			want: "Which mode?\n  → Thorough",
		},
		{
			name: "request_permissions",
			evt: completed("request_permissions", map[string]any{"reason": "write the plan"}, map[string]any{
				"approval_status": "approved", "scope": "turn",
				"permissions": map[string]any{"file_system": map[string]any{"write": []string{"/repo/plans"}}},
			}),
			want: "**request_permissions**\n\nreason: write the plan\n\nrequested:\n\n- write `/repo/plans`\n\n✔ approved\n\nscope: turn",
		},
		{
			name: "exit_plan_mode",
			evt: completed("exit_plan_mode", nil, map[string]any{
				"output": `{"ok":true,"mode":"agent","plan_file":"/tmp/p.md","message":"Exited plan mode. You can now make edits."}`,
			}),
			want: "Exited plan mode. You can now make edits.",
		},
		{
			name: "intermediate_tool read",
			evt:  completed("intermediate_tool", map[string]any{"action": "read"}, map[string]any{"content": "# findings\n- bounded"}),
			want: "# findings\n- bounded",
		},
		{
			name: "lsp",
			evt:  completed("lsp", map[string]any{"operation": "definition"}, map[string]any{"output": "/repo/q.go:10:5", "result_count": 1}),
			want: "```text\n/repo/q.go:10:5\n```",
		},
		{
			name: "retrieve_output",
			evt:  completed("retrieve_output", map[string]any{"id": 7}, map[string]any{"output": "the recovered output"}),
			want: "the recovered output",
		},
		{
			name: "memories_search",
			evt: completed("memories_search", map[string]any{"queries": []string{"deploy"}}, map[string]any{
				"matches": []any{map[string]any{"path": "MEMORY.md", "match_line_number": 8, "content": "deploy with staging first", "matched_terms": []string{"deploy"}}},
				"queries": []string{"deploy"},
			}),
			want: "`MEMORY.md` line 8\n\n> **deploy** with staging first",
		},
		{
			name: "skill_publish",
			evt:  completed("skill_publish", map[string]any{"name": "deploy"}, map[string]any{"skill_version": 3}),
			want: "v3 published. It takes effect in the next session.",
		},
		{
			name: "present_files",
			evt: completed("present_files", nil, map[string]any{"presented": []any{
				map[string]any{"title": "Q3 report", "name": "a.docx", "kind": "document", "rel_path": "outputs/a.docx", "size": 1259520},
			}}),
			want: "- **Q3 report** document 1.2 MB `outputs/a.docx`",
		},
		{
			name: "browser",
			evt: completed("browser", map[string]any{"action": "snapshot", "tab_id": 42}, map[string]any{
				"output": "URL: https://example.com/\nTitle: Example Domain\n[e1] link \"More information...\"",
			}),
			want: "Action: snapshot\nTab: 42\nSite: https://example.com/",
		},
		{
			name: "browser_act",
			evt: completed("browser_act", map[string]any{"action": "click", "ref": "e12", "tab_id": 7}, map[string]any{
				"output": "Clicked <a#more> \"More information...\".\nURL: https://example.com/\nTitle: Example Domain",
			}),
			want: "Action: click\nTab: 7\nTarget: e12\nSite: https://example.com/",
		},
		{
			name: "browser_evaluate",
			evt: completed("browser_evaluate", map[string]any{"expression": "document.title"}, map[string]any{
				"output": "\"Example Domain\"\n\nURL: https://example.com/\nTitle: Example Domain",
			}),
			want: "Site: https://example.com/\nExpression: document.title",
		},
		{
			name: "generic",
			evt:  completed("example_tool", map[string]any{"pattern": "TODO"}, map[string]any{"stdout_preview": "a.go:10: TODO\n", "omitted_bytes": 2281, "full_path": "/tmp/out.txt", "matches": 1}),
			want: "stdout preview:\n\n```text\na.go:10: TODO\n```\n\npreview truncated: output omitted 2281 bytes (full output: `/tmp/out.txt`)\n\noutput:\n\n```json\n{\n  \"matches\": 1\n}\n```",
		},
		{
			name: "error",
			evt:  tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "shell", Error: "permission denied"},
			want: "**error** (shell)\n\n```\npermission denied\n```",
		},
		{
			name: "denied ask",
			evt: tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: "user_interaction", Denied: true,
				Input: map[string]any{"questions": []any{
					map[string]any{"header": "Mode", "question": "How thorough?", "options": []any{map[string]any{"label": "Thorough"}}},
				}},
			},
			want: "How thorough? (Thorough)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			facts := tool.CardFactsJSON(tc.evt)
			require.Equal(t, tc.want, strings.TrimSpace(StepBody(facts, tc.evt, 0)))
			// The body is facts-only: an event stripped of its payload renders
			// the same bytes.
			stripped := tool.StepEvent{Kind: tc.evt.Kind, ToolName: tc.evt.ToolName}
			require.Equal(t, tc.want, strings.TrimSpace(StepBody(facts, stripped, 0)))
		})
	}
}

func TestStepBodyDrawsNothingWithoutFacts(t *testing.T) {
	t.Parallel()
	evt := completed("read_file", map[string]any{"file_path": "/a.go"}, map[string]any{"preview_text": "1|x"})
	require.Equal(t, "", StepBody(nil, evt, 0))
	require.Equal(t, "", StepBody(json.RawMessage(`{"v":99,"tool":"shell"}`), evt, 0))
}

func TestStoppedCallBody(t *testing.T) {
	t.Parallel()
	evt := completed("shell", map[string]any{"command": "make"}, map[string]any{"stdout": "half"})
	evt.Canceled = true
	require.Equal(t, stoppedCallDisplayBody, StepBody(tool.CardFactsJSON(evt), evt, 0))
}

func TestToolStepNotificationRendersBodyFromFacts(t *testing.T) {
	t.Parallel()
	cards := StepCards{}
	read := completed("read_file", map[string]any{"file_path": "/repo/main.go"}, map[string]any{"preview_text": "1|package main", "preview_kind": "file"})
	got, ok := cards.ToolStepNotification("s1", "r1", "webchat", read)
	require.True(t, ok)
	require.Equal(t, "path: `/repo/main.go`\n\n```go\n1|package main\n```", got.DisplayBody)
	require.Equal(t, got.DisplayBody, got.Input.Message)
	require.NotEmpty(t, got.Facts)
	require.Equal(t, string(got.Facts), string(got.Input.Facts))
	// A started step draws no notification, facts or not.
	started := read
	started.Kind = tool.StepKindToolStarted
	_, ok = cards.ToolStepNotification("s1", "r1", "tui", started)
	require.False(t, ok)
}
