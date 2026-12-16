package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

func TestFormatToolStepResult_readFile(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Input: map[string]any{
			"file_path": "internal/foo.go",
		},
		Output: map[string]any{
			"preview_text": "1|package foo\n2|\n",
			"preview_kind": "file",
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "```go") {
		t.Fatalf("expected go fence: %q", got)
	}
	if !strings.Contains(got, "package foo") {
		t.Fatalf("expected body: %q", got)
	}
}

func TestSkillReadHasSemanticDisplayBodyInsteadOfFileBody(t *testing.T) {
	t.Parallel()
	path := "/repo/.forebrain/skills/review/SKILL.md"
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Output: map[string]any{
			"preview_text": "1|# Review\n2|Follow the checklist.",
			"preview_kind": "skill",
			"skill_name":   "review",
			"skill_path":   path,
		},
	}
	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	// The body is the shared semantic text naming the source — never the file
	// preview it replaced — and it must not be empty: webchat renders exactly
	// this body.
	if truncated || body != "Loaded from "+path {
		t.Fatalf("skill display body = %q, truncated=%v; want the Loaded-from source line", body, truncated)
	}
	meta := BuildToolMeta(evt)
	if meta.Category != "skill" || meta.SkillName != "review" || meta.SkillPath != path {
		t.Fatalf("skill meta = %+v", meta)
	}
}

func TestFailedSkillReadKeepsErrorDisplayBody(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:      event.RunEventToolCompleted,
		ToolName:  "read_file",
		SkillName: "review",
		SkillPath: "/skills/review/SKILL.md",
		Error:     "open /skills/review/SKILL.md: no such file or directory",
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	want := "Failed to load from /skills/review/SKILL.md\nopen /skills/review/SKILL.md: no such file or directory"
	if body != want {
		t.Fatalf("failed skill read body = %q, want the source line plus the verbatim error", body)
	}
	meta := BuildToolMeta(evt)
	if meta.Status != "failed" || meta.Category != "skill" || meta.SkillName != "review" {
		t.Fatalf("failed skill meta = %+v", meta)
	}
}

func TestSkillReadBodyHidesPreviewForEveryOtherSurface(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:      event.RunEventToolCompleted,
		ToolName:  "read_file",
		SkillName: "review",
		SkillPath: "/skills/review/SKILL.md",
		Output: map[string]any{
			"preview_text": "1|# Review\n2|Follow the checklist.",
		},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if strings.Contains(body, "Follow the checklist") || strings.Contains(body, "1|") {
		t.Fatalf("skill body leaked the file preview: %q", body)
	}
}

func TestFormatToolStepResultWebSearchRendersReadableResults(t *testing.T) {
	t.Parallel()
	providerBody := `{"query":"go release","results":[{"title":"Go 1.24 Release Notes","url":"https://go.dev/doc/go1.24","content":"Changes to the language and standard library.","score":0.98},{"title":"Go Blog","url":"https://go.dev/blog/","content":"Official Go news."}]}`
	transport := map[string]any{
		"status":       200,
		"content_type": "application/json",
		"limit":        5,
		"body":         providerBody,
		"truncated":    false,
		"rule_content": "query:go release",
	}
	rawTransport, err := json.Marshal(transport)
	if err != nil {
		t.Fatal(err)
	}
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "web_search",
		Input:    map[string]any{"query": "go release", "limit": 5},
		Output:   map[string]any{"output": string(rawTransport)},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	for _, want := range []string{
		"**2 search results**",
		"1. [Go 1.24 Release Notes](https://go.dev/doc/go1.24)",
		"Changes to the language and standard library.",
		"2. [Go Blog](https://go.dev/blog/)",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("web search result missing %q:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{"output:", "```json", "{", `\"status\"`, `\"content_type\"`, `\"rule_content\"`, `\"score\"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("web search result exposed raw JSON field %q:\n%s", forbidden, body)
		}
	}
}

func TestFormatToolStepResultWebFetchRendersOnlyMarkdownBody(t *testing.T) {
	t.Parallel()
	transport := map[string]any{
		"status":       200,
		"content_type": "text/html; charset=utf-8",
		"body":         "# API reference\n\n- first item\n- second item",
		"bytes":        1234,
		"final_url":    "https://example.com/docs",
		"truncated":    false,
		"rule_content": "domain:example.com",
	}
	rawTransport, err := json.Marshal(transport)
	if err != nil {
		t.Fatal(err)
	}
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "web_fetch",
		Input:    map[string]any{"url": "https://example.com/docs"},
		Output:   map[string]any{"output": string(rawTransport)},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	want := "# API reference\n\n- first item\n- second item"
	if body != want {
		t.Fatalf("web fetch body = %q, want %q", body, want)
	}
	for _, forbidden := range []string{"output:", "```json", `\"status\"`, `\"content_type\"`, `\"rule_content\"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("web fetch result exposed transport field %q:\n%s", forbidden, body)
		}
	}
}

func TestFormatWebFetchResultSupportsNestedAndDirectPayloads(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "step envelope", raw: `{"output":"{\"body\":\"# Nested\\n\\nBody\",\"status\":200}"}`, want: "# Nested\n\nBody"},
		{name: "direct tool payload", raw: `{"body":"plain body","status":200}`, want: "plain body"},
		{name: "empty response body", raw: `{"body":"","status":204}`, want: ""},
		{name: "generic legacy fence", raw: "output:\n\n```json\n{\"output\":\"{\\\"body\\\":\\\"legacy body\\\",\\\"status\\\":200}\"}\n```", want: "legacy body"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, recognized := FormatWebFetchResult(test.raw)
			if !recognized || got != test.want {
				t.Fatalf("FormatWebFetchResult() = %q, %v; want %q, true", got, recognized, test.want)
			}
		})
	}
}

func TestFormatToolStepResultWebFetchMalformedPayloadFailsReadably(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "web_fetch",
		Output:   map[string]any{"output": `{"status":200,"final_url":"https://example.com"}`},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if body != "Web fetch completed, but its content could not be displayed." {
		t.Fatalf("unexpected fallback: %q", body)
	}
	if strings.Contains(body, "output:") || strings.Contains(body, "final_url") || strings.Contains(body, "```json") {
		t.Fatalf("malformed web fetch exposed its transport envelope: %q", body)
	}
}

// ReadToolAnswer reads a tool's answer — the generic formatter's envelope on a
// live card, the answer verbatim on a replayed row — as rows a reader can
// take in: fields in the answer's own order with keys as words, nested
// objects under their field, list items bulleted with their further rows one
// level in, multi-line values on their own lines, a text answer as text, and
// prose after a leading object kept below the rows. String is the terminal's
// form of the same rows.
func TestReadToolAnswerWritesTheAnswerForAReader(t *testing.T) {
	t.Parallel()
	live := func(output map[string]any) string {
		body, _ := FormatToolStepResult(StepEvent{Kind: StepKindToolCompleted, ToolName: "SendMessage", Output: output}, DefaultMaxFormattedBody)
		return body
	}
	answer := `{"success":true,"resumedAgentId":"aacb0c98","pin":{"id":"aacb","ref":"13d70d"},"links":[{"title":"Docs","url":"https://x/docs"}],"note":"two\nlines","tags":["a","b"],"empty":[]}`
	wantRows := []ReadableRow{
		{Label: "Success", Value: "true"},
		{Label: "Resumed agent id", Value: "aacb0c98"},
		{Label: "Pin"},
		{Depth: 1, Label: "Id", Value: "aacb"},
		{Depth: 1, Label: "Ref", Value: "13d70d"},
		{Label: "Links"},
		{Depth: 1, Bullet: true, Label: "Title", Value: "Docs"},
		{Depth: 2, Label: "Url", Value: "https://x/docs"},
		{Label: "Note", Value: "two"},
		{Depth: 1, Value: "lines"},
		{Label: "Tags", Value: "a, b"},
		{Label: "Empty", Value: "(none)"},
	}
	for name, content := range map[string]string{"live": live(map[string]any{"output": answer}), "replayed": answer} {
		got, ok := ReadToolAnswer(content)
		require.True(t, ok, name)
		require.Equal(t, wantRows, got.Rows, name)
		require.Empty(t, got.Text, name)
	}
	got, _ := ReadToolAnswer(answer)
	require.Equal(t, "Success: true\nResumed agent id: aacb0c98\nPin:\n  Id: aacb\n  Ref: 13d70d\nLinks:\n  - Title: Docs\n    Url: https://x/docs\nNote: two\n  lines\nTags: a, b\nEmpty: (none)", got.String())

	text, ok := ReadToolAnswer(live(map[string]any{"output": "hello\nworld"}))
	require.True(t, ok)
	require.Equal(t, ReadableAnswer{Text: "hello\nworld"}, text)

	prose, ok := ReadToolAnswer(`{"success":true}` + "\n[Subagent hand-back] The report.")
	require.True(t, ok)
	require.Equal(t, "Success: true\n\n[Subagent hand-back] The report.", prose.String())

	record, ok := ReadToolAnswer("<task_id>b0i1</task_id>\n\n<exit_code>0</exit_code>")
	require.True(t, ok)
	require.Equal(t, "Task id: b0i1\nExit code: 0", record.String())

	_, ok = ReadToolAnswer("plain prose a renderer already shaped")
	require.False(t, ok, "text that is not the answer itself is not read")

	// Keys read as words the same way on the page (approvalGates mcpFieldLabel).
	for key, want := range map[string]string{"task_id": "Task id", "resumedAgentId": "Resumed agent id", "HTTPStatus": "HTTP status", "repo": "Repo", " ": "Value"} {
		require.Equal(t, want, readableFieldLabel(key), key)
	}
	// A call's arguments read in key order, whatever order the model wrote.
	require.Equal(t, []string{"Path: a.go", "Query: x"}, ReadableJSONLines(`{"query":"x","path":"a.go"}`))
}

// ReadableToolAnswer reads the two peer tools' answers as the facts their
// cards draw — a roster of agents, and a message that went out — so the
// terminal and the page show the same names and the same delivery. A subagent
// of this conversation is named by its type with the short key that tells it
// from its siblings; every other agent by the name peer_send takes.
func TestReadableToolAnswerReadsThePeerTools(t *testing.T) {
	t.Parallel()
	roster := `{"self":"parent","agents":[` +
		`{"name":"subagent-da6bdfef-1497-4777-84c3-1edc74086e9e","kind":"explore","status":"finished","task":"Extract UI semantics"},` +
		`{"name":"subagent-7fe93f3a-5e61-4f3a-aa12-3d12600a0db0","kind":"explore","status":"finished","task":"Extract structure"},` +
		`{"name":"proj-99","kind":"terminal","status":"idle","cwd":"/work/proj","same_tree":true,"active_ago":"20m"},` +
		`{"name":"proj-7","ref":"3c1a","kind":"gateway conversation","status":"busy","task":"fix login"}]}`
	live := `output:

` + "```json" + `
{
  "output": ` + strconv.Quote(roster) + `
}
` + "```"
	for name, body := range map[string]string{"live": live, "replayed": roster} {
		answer, ok := ReadableToolAnswer("peer_list", body, nil)
		require.True(t, ok, name)
		require.Len(t, answer.Peers, 4, name)
		first, third, fourth := answer.Peers[0], answer.Peers[2], answer.Peers[3]
		require.Equal(t, "explore", first.Display, name)
		require.Equal(t, "da6b", first.Short, name)
		require.True(t, first.Own, name)
		require.Equal(t, "proj-99", third.Display, name)
		require.False(t, third.Own, name)
		require.True(t, third.SameTree, name)
		require.Equal(t, "proj-7 [3c1a]", fourth.Display, name)
		require.Equal(t, "", fourth.Short, name)
	}

	// The card's fallback text names each agent once, and an empty roster
	// says why it is empty.
	answer, _ := ReadableToolAnswer("peer_list", roster, nil)
	require.Equal(t, "explore finished Extract UI semantics\nexplore finished Extract structure\nproj-99 idle\nproj-7 [3c1a] busy fix login", answer.String())
	empty, ok := ReadableToolAnswer("peer_list", `{"self":"parent","agents":[],"note":"No other agents are reachable right now."}`, nil)
	require.True(t, ok)
	require.Empty(t, empty.Peers)
	require.Equal(t, "No other agents are reachable right now.", empty.Note)

	// peer_send: the message the call carried, and what became of it.
	sendInput := map[string]any{"to": "proj-ff", "message": "first line\nsecond line"}
	send, ok := ReadableToolAnswer("peer_send", `{"status":"delivered","to":"proj-ff","peer_status":"idle"}`, sendInput)
	require.True(t, ok)
	require.NotNil(t, send.Send)
	require.Equal(t, "first line\nsecond line", send.Send.Message)
	require.Equal(t, "delivered", send.Send.Status)
	require.Equal(t, "proj-ff", send.Send.To)
	require.Equal(t, "idle", send.Send.PeerStatus)
	// A message with no readable answer is still the card.
	only, ok := ReadableToolAnswer("peer_send", "not an answer", sendInput)
	require.True(t, ok)
	require.Equal(t, "first line\nsecond line", only.Send.Message)
	require.Empty(t, only.Send.Status)
	// Nothing at all is not a card.
	_, ok = ReadableToolAnswer("peer_send", "", nil)
	require.False(t, ok)
}

// list_usable_models reads the model roster as the facts the web card draws —
// provider, label, thinking levels and default, current/handed-off flags — and
// never carries the row id, which is the LLM's dispatch argument rather than a
// person's reading (owner 2026-11-20, plan 337).
func TestReadableToolAnswerReadsUsableModels(t *testing.T) {
	t.Parallel()
	body := `{"models":[` +
		`{"id":"llm_a","provider":"zhipuai","model":"glm-5.3","efforts":["low","medium","high"],"default_effort":"medium","current":true},` +
		`{"id":"llm_b","provider":"qodercn","model":"DeepSeek-Flash","handed_off":true}],"note":""}`
	answer, ok := ReadableToolAnswer("list_usable_models", body, nil)
	require.True(t, ok)
	require.Len(t, answer.Models, 2)
	require.Equal(t, "zhipuai", answer.Models[0].Provider)
	require.Equal(t, "glm-5.3", answer.Models[0].Model)
	require.Equal(t, []string{"low", "medium", "high"}, answer.Models[0].Efforts)
	require.Equal(t, "medium", answer.Models[0].DefaultEffort)
	require.True(t, answer.Models[0].Current)
	require.False(t, answer.Models[0].HandedOff)
	require.Equal(t, "qodercn", answer.Models[1].Provider)
	require.Equal(t, "DeepSeek-Flash", answer.Models[1].Model)
	require.Empty(t, answer.Models[1].Efforts)
	require.True(t, answer.Models[1].HandedOff)
	// The id is the LLM's argument, never a reader's: no field may carry it.
	b, err := json.Marshal(answer)
	require.NoError(t, err)
	require.NotContains(t, string(b), "llm_a")
	require.NotContains(t, string(b), "llm_b")
	// The flat Text line stays for replay of older sessions.
	require.Contains(t, answer.Text, "glm-5.3")

	empty, ok := ReadableToolAnswer("list_usable_models", `{"models":[],"note":"No model is allowed for subagents you pick."}`, nil)
	require.True(t, ok)
	require.Empty(t, empty.Models)
	require.Equal(t, "No model is allowed for subagents you pick.", empty.Note)
}

// ReadableToolAnswer leaves alone a body some renderer reads on its own, even
// when that body is JSON — a read .json file is the file — and reads a
// migrated search's links the way the native search card lists them.
func TestReadableToolAnswerLeavesOwnReadingsAlone(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"read_file", "shell", "web_fetch", "retrieve_output", "subagent_run", "memories_search", "mcp__fs__read", "user_interaction"} {
		_, ok := ReadableToolAnswer(name, `{"name":"pkg","version":"1.0.0"}`, nil)
		require.False(t, ok, name)
	}
	_, ok := ReadableToolAnswer("TaskStop", `{"task_id":"b2043zpt4"}`, nil)
	require.True(t, ok)

	search, ok := ReadableToolAnswer("web_search", "Web search results for query: \"x\"\n\n"+`Links: [{"title":"Docs","url":"https://x/docs"}]`, nil)
	require.True(t, ok)
	require.Contains(t, search.Text, "1. [Docs](https://x/docs)")
	_, ok = ReadableToolAnswer("web_search", "**1 search result**\n\n1. [Docs](https://x/docs)", nil)
	require.False(t, ok, "a search the engine already formatted has nothing to read")
}

// A session migrated from Claude Code keeps its WebSearch answers as text:
// the query line, then "Links: " lines each holding a JSON array, with the
// model's notes between them. The card lists those links the way a native
// search lists its results, and no array reaches the reader.
func TestFormatWebSearchResultReadsClaudeCodeLinks(t *testing.T) {
	t.Parallel()
	raw := "Web search results for query: \"kimi context caching\"\n\n" +
		`Links: [{"title":"快速开始 - Kimi API 开放平台","url":"https://platform.moonshot.cn/docs/api/caching"},{"title":"Context Caching 正式公测","url":"https://platform.kimi.com/blog/posts/context-caching"}]` +
		"\n\nKimi caches a prefix you create explicitly.\n\n" +
		`Links: [{"title":"Kimi K2 API","url":"https://www.chatbase.co/blog/kimi-k2-api"}]`
	body, recognized := FormatWebSearchResult(raw)
	require.True(t, recognized)
	for _, want := range []string{
		"**3 search results**",
		"1. [快速开始 - Kimi API 开放平台](https://platform.moonshot.cn/docs/api/caching)",
		"3. [Kimi K2 API](https://www.chatbase.co/blog/kimi-k2-api)",
	} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, `{"title"`)

	// A row cut short when it was stored keeps every link before the cut, and
	// a code block among the model's notes does not hide the links.
	cut := "Web search results for query: \"x\"\n\n" +
		`Links: [{"title":"Kept","url":"https://example.com/kept"},{"title":"Cut","url":"https://exa` +
		"\n\n```go\nfmt.Println(1)\n```"
	body, recognized = FormatWebSearchResult(cut)
	require.True(t, recognized)
	require.Contains(t, body, "1. [Kept](https://example.com/kept)")
	require.NotContains(t, body, "Cut")

	_, recognized = FormatWebSearchResult("Web search results for query: \"x\"\n\nNo links found.")
	require.False(t, recognized, "a text with no Links line holds no results")
}

func TestFormatWebSearchResultSupportsProviderShapes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "brave",
			raw:  `{"status":200,"body":"{\"web\":{\"results\":[{\"title\":\"Go Documentation\",\"url\":\"https://go.dev/doc/\",\"description\":\"The <strong>Go</strong> programming language.\",\"page_age\":\"2 days ago\"}]}}"}`,
			want: []string{"**1 search result**", "[Go Documentation](https://go.dev/doc/)", "The Go programming language.", "_Published: 2 days ago_"},
		},
		{
			name: "baidu",
			raw:  `{"status":200,"body":"{\"references\":[{\"title\":\"图尔坤项目\",\"url\":\"https://example.cn/forebrain\",\"content\":\"项目说明\",\"date\":\"2026-08-01\"}]}"}`,
			want: []string{"**1 search result**", "[图尔坤项目](https://example.cn/forebrain)", "项目说明", "_Published: 2026-08-01_"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, recognized := FormatWebSearchResult(tt.raw)
			if !recognized {
				t.Fatalf("provider payload was not recognized: %s", tt.raw)
			}
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Fatalf("formatted result missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "{") || strings.Contains(got, `\"results\"`) || strings.Contains(got, `\"references\"`) {
				t.Fatalf("formatted provider result exposed JSON:\n%s", got)
			}
		})
	}
}

func TestFormatToolStepResultWebSearchMalformedPayloadFailsReadably(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "web_search",
		Output:   map[string]any{"output": `{"status":200,"body":"not-json"}`},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	// A body we cannot read is not the same fact as a provider that returned no
	// results, so it may not claim the search found nothing.
	if body != "Web search completed, but its results could not be displayed." {
		t.Fatalf("unexpected safe fallback: %q", body)
	}
	if strings.Contains(body, "not-json") || strings.Contains(body, "{") {
		t.Fatalf("fallback exposed transport payload: %q", body)
	}
}

func TestFormatToolStepResultWebSearchEmptyProviderResultsSaySo(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "web_search",
		Output:   map[string]any{"output": `{"status":200,"body":"{\"query\":\"nothing\",\"results\":[]}"}`},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if body != "No search results found." {
		t.Fatalf("empty provider result list = %q", body)
	}
}

// Sessions recorded by builds that trimmed the provider response at a byte
// budget hold invalid JSON that still carries every result object completed
// before the cut. The card must show those results: the model read them, so
// claiming "No search results found." is a lie about the turn.
func TestFormatToolStepResultWebSearchRescuesResultsFromTruncatedPayload(t *testing.T) {
	t.Parallel()
	complete := `{"query":"go release","results":[` +
		`{"title":"Go 1.24 Release Notes","url":"https://go.dev/doc/go1.24","content":"Changes to the language."},` +
		`{"title":"Go Blog","url":"https://go.dev/blog/","content":"Official Go news."},`
	for _, test := range []struct {
		name         string
		providerBody string
		want         []string
		unreadable   bool
	}{
		{
			name:         "cut inside the next result's content",
			providerBody: complete + `{"title":"Cut Result","url":"https://go.dev/cut","content":"This snippet was cut`,
			want:         []string{"**2 search results**", "1. [Go 1.24 Release Notes](https://go.dev/doc/go1.24)", "2. [Go Blog](https://go.dev/blog/)", "Some provider response data was omitted because it was too large."},
		},
		{
			name:         "cut before the first result completed",
			providerBody: `{"query":"go release","results":[{"title":"Cut Result","url":"https://go.d`,
			unreadable:   true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := map[string]any{
				"status":       200,
				"content_type": "application/json",
				"limit":        3,
				"body":         test.providerBody,
				"truncated":    true,
				"rule_content": "query:go release",
			}
			rawTransport, err := json.Marshal(transport)
			if err != nil {
				t.Fatal(err)
			}
			evt := StepEvent{
				Kind:     StepKindToolCompleted,
				ToolName: "web_search",
				Input:    map[string]any{"query": "go release", "limit": 3},
				Output:   map[string]any{"output": string(rawTransport)},
			}
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			if strings.Contains(body, "No search results found.") {
				t.Fatalf("card claimed zero results for a non-empty provider response:\n%s", body)
			}
			if test.unreadable {
				if body != "Web search completed, but its results could not be displayed." {
					t.Fatalf("unreadable body = %q", body)
				}
				return
			}
			for _, want := range test.want {
				if !strings.Contains(body, want) {
					t.Fatalf("rescued card missing %q:\n%s", want, body)
				}
			}
			if strings.Contains(body, "Cut Result") || strings.Contains(body, `\"results\"`) {
				t.Fatalf("card leaked an incomplete result or raw JSON:\n%s", body)
			}
		})
	}
}

func TestRequestPermissionsCompletionShowsAutoApprovalReason(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "request_permissions",
		Input:    map[string]any{"reason": "inspect external files"},
		Output: map[string]any{
			"scope":           "session",
			"permissions":     map[string]any{"file_system": map[string]any{"entries": []map[string]any{{"path": map[string]any{"type": "path", "path": "/tmp/external"}, "access": "read"}}}},
			"approval_status": "auto_approved",
			"approval_reason": "permission mode is auto-approve, which approves all tools without prompting",
		},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	for _, want := range []string{
		"inspect external files",
		"read `/tmp/external`",
		"auto-approved without an approval prompt",
		"permission mode is auto-approve",
		"scope: session",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if summary := SummarizeToolStep(evt); !strings.Contains(summary, "auto-approved") || !strings.Contains(summary, "auto-approve") {
		t.Fatalf("summary=%q want auto-approval reason", summary)
	}
	if meta := BuildToolMeta(evt); meta.Invocation != "request permissions" {
		t.Fatalf("invocation=%q", meta.Invocation)
	}
}

func TestRequestPermissionsCompletionShowsDenialReason(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "request_permissions",
		Output: map[string]any{
			"approval_status": "denied",
			"approval_reason": "matched deny rule `request_permissions` (project settings)",
		},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if !strings.Contains(body, "denied — no permissions were granted") || !strings.Contains(body, "matched deny rule") {
		t.Fatalf("body=%q", body)
	}
	if summary := SummarizeToolStep(evt); !strings.Contains(summary, "denied") {
		t.Fatalf("summary=%q", summary)
	}
}

// TestRequestPermissionsPolicyDenialStatusIsDenied guards the end-to-end status
// mapping: a policy denial is delivered as a normal (non-error) completion
// carrying approval_status=denied, so stepStatusLabel must not report it as
// "completed". Otherwise the renderer paints the success header/color over a
// card body that says the request was denied.
func TestRequestPermissionsPolicyDenialStatusIsDenied(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "request_permissions",
		Output: map[string]any{
			"approval_status": "denied",
			"approval_reason": "matched deny rule `request_permissions` (project settings)",
		},
	}
	if got := BuildToolMeta(evt).Status; got != "denied" {
		t.Fatalf("status=%q want denied", got)
	}

	// Approved and auto-approved completions must keep the normal status.
	for _, status := range []string{"approved", "auto_approved"} {
		ok := StepEvent{
			Kind:     StepKindToolCompleted,
			ToolName: "request_permissions",
			Output:   map[string]any{"approval_status": status},
		}
		if got := BuildToolMeta(ok).Status; got != "completed" {
			t.Fatalf("approval_status=%q produced status=%q want completed", status, got)
		}
	}

	// approval_status must not leak into other tools' status mapping.
	other := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Output:   map[string]any{"approval_status": "denied"},
	}
	if got := BuildToolMeta(other).Status; got != "completed" {
		t.Fatalf("read_file status=%q want completed", got)
	}
}

func TestFormatToolStepResult_readFileFallsBackToOutputPath(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Output: map[string]any{
			"abs_path":     "/tmp/internal/foo.go",
			"preview_text": "1|package foo\n2|\n",
			"preview_kind": "file",
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "path: `/tmp/internal/foo.go`") {
		t.Fatalf("expected fallback path from output, got %q", got)
	}
	if !strings.Contains(got, "```go") {
		t.Fatalf("expected go fence from fallback path, got %q", got)
	}
}

func TestFormatToolStepResult_readFile_error(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Error:    "permission denied",
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "permission denied") {
		t.Fatalf("got %q", got)
	}
}

func TestFormatToolStepResult_shellGitDiffShowsDiffFence(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
		Output: map[string]any{
			"stdout":               "diff --git a/a.go b/a.go\n+added\n",
			"stdout_bytes":         125132,
			"stdout_omitted_bytes": 121000,
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "stdout omitted 121000 bytes") {
		t.Fatalf("expected omitted bytes hint, got %q", got)
	}
	if !strings.Contains(got, "```diff") || !strings.Contains(got, "+added") {
		t.Fatalf("expected diff fence, got %q", got)
	}
	meta := BuildToolMeta(evt)
	if meta.ToolName != "shell" || meta.Status != "completed" || meta.Invocation != "git diff" {
		t.Fatalf("unexpected tool meta: %+v", meta)
	}
}

func TestFormatToolStepResult_clamp(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 2000)
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output:   map[string]any{"stdout": long},
	}
	got, trunc := FormatToolStepResult(evt, 400)
	if !trunc {
		t.Fatal("expected truncation")
	}
	if len(got) > 500 {
		t.Fatalf("expected bounded output, got len %d", len(got))
	}
}

func TestChromaLangFromPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want string
	}{
		{"a.go", "go"},
		{"dir/x.rs", "rust"},
		{"", "text"},
		{"noext", "text"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			if g := chromaLangFromPath(tc.path); g != tc.want {
				t.Fatalf("chromaLangFromPath(%q)=%q want %q", tc.path, g, tc.want)
			}
		})
	}
}

func TestSummarizeToolStepPrefersExplicitResultLines(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "internal/foo.go"},
		Output: map[string]any{
			"preview_text": "1|package foo",
			"preview_kind": "file",
			"result_lines": 42,
		},
	})
	if want := "ran read internal/foo.go lines 1-42"; got != want {
		t.Fatalf("summary=%q want %q", got, want)
	}
}

func TestFormatToolStepResult_shellShowsOmittedBytesHint(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output: map[string]any{
			"stdout":               "hello from stdout",
			"stderr":               "warning from stderr",
			"exit_code":            0,
			"stdout_bytes":         42000,
			"stdout_omitted_bytes": 21000,
			"full_path":            "/tmp/tool-output.txt",
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "stdout omitted 21000 bytes") {
		t.Fatalf("expected omitted bytes hint, got %q", got)
	}
	if !strings.Contains(got, "hello from stdout") {
		t.Fatalf("expected stdout preview, got %q", got)
	}
	if !strings.Contains(got, "warning from stderr") {
		t.Fatalf("expected stderr preview, got %q", got)
	}
	if !strings.Contains(got, "/tmp/tool-output.txt") {
		t.Fatalf("expected full_path hint, got %q", got)
	}
}

func TestFormatToolStepResult_shellShowsEllipsisForTruncatedPreview(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 5000)
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Output: map[string]any{
			"stdout":               long[:3997] + "...",
			"exit_code":            0,
			"stdout_bytes":         5000,
			"stdout_omitted_bytes": 1000,
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "...") {
		t.Fatalf("expected ellipsis in stdout preview, got %q", got)
	}
}

func TestFormatToolStepResult_applyPatchShowsDiffBlocks(t *testing.T) {
	t.Parallel()
	updated, err := event.Build("/repo/a.txt", []byte("a\n"), []byte("b\n"))
	if err != nil {
		t.Fatalf("build update diff: %v", err)
	}
	created, err := event.Build("/repo/b.txt", nil, []byte("x\ny\n"))
	if err != nil {
		t.Fatalf("build create diff: %v", err)
	}
	files := []map[string]any{
		{"abs_path": "/repo/a.txt", "display_path": "a.txt", "operation": "update", "turn_diff": updated},
		{"abs_path": "/repo/b.txt", "display_path": "b.txt", "operation": "add", "turn_diff": created},
	}
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "apply_patch <<'PATCH'\n*** End Patch\nPATCH"},
		Output: map[string]any{
			"stdout": "Applied patch to 2 file(s).\n", "stderr": "", "exit_code": 0,
			"apply_patch": true, "files": files,
		},
	}
	assertBody := func(body string) {
		t.Helper()
		if !strings.Contains(body, "Updated `a.txt` (+1 -1)") {
			t.Fatalf("expected update header, got:\n%s", body)
		}
		if !strings.Contains(body, "Created `b.txt` (+2 -0)") {
			t.Fatalf("expected create header, got:\n%s", body)
		}
		if !strings.Contains(body, "```diff") {
			t.Fatalf("expected diff fence, got:\n%s", body)
		}
		if strings.Contains(body, "unified_diff") {
			t.Fatalf("body must not replay the raw diff JSON, got:\n%s", body)
		}
		if strings.Contains(body, `"files"`) {
			t.Fatalf("body must not replay the files JSON, got:\n%s", body)
		}
		if strings.Contains(body, "input:") {
			t.Fatalf("apply_patch body must not show the input JSON, got:\n%s", body)
		}
		blocks, ok := ParseDiffBlocks(body)
		if !ok || len(blocks.Files) != 2 {
			t.Fatalf("ParseDiffBlocks = %+v ok=%v, want 2 files", blocks, ok)
		}
	}
	body, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	assertBody(body)
	// A replayed step carries the files as a plain JSON slice.
	var replayed []any
	b, err := json.Marshal(files)
	if err != nil {
		t.Fatalf("marshal files: %v", err)
	}
	if err := json.Unmarshal(b, &replayed); err != nil {
		t.Fatalf("unmarshal files: %v", err)
	}
	replay := evt
	replay.Output = map[string]any{
		"stdout": "Applied patch to 2 file(s).\n", "stderr": "", "exit_code": 0,
		"apply_patch": true, "files": replayed,
	}
	body, trunc = FormatToolStepResult(replay, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation on replay")
	}
	assertBody(body)
}

func TestFormatToolStepResult_shellEditDiffNotes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		diff  ShellEditDiff
		notes []string
		// noBlocks: the card carries no diff section at all, only the command
		// output (an unavailable diff with nothing to count).
		noBlocks bool
	}{
		{"skipped", ShellEditDiff{Skipped: true}, []string{diffNoteSkipped}, false},
		{"unavailable", ShellEditDiff{Unavailable: true, MoreFiles: 2}, []string{"2 files changed (binary, mode only or too large to show)"}, false},
		{"unavailable-empty", ShellEditDiff{Unavailable: true}, nil, true},
		{"unavailable-shared", ShellEditDiff{Unavailable: true, Shared: true}, []string{diffNoteShared}, false},
		{"shared", ShellEditDiff{Shared: true}, []string{diffNoteShared}, false},
		{"shared-count", ShellEditDiff{Shared: true, MoreFiles: 2}, []string{
			"2 files changed (binary, mode only or too large to show)",
			diffNoteShared,
		}, false},
		{"full", ShellEditDiff{
			Files: []ShellEditDiffFile{{
				Path: "/repo/a.txt", DisplayPath: "a.txt", Status: "updated",
				Added: 1, Deleted: 1, UnifiedDiff: "@@ -1 +1 @@\n-a\n+b\n",
			}},
			MoreFiles: 3, Unavailable: true, TreeMoved: true, Shared: true,
		}, []string{
			diffMoreFilesNote(true, 3),
			diffNoteTreeMoved,
			diffNoteShared,
		}, false},
	}
	assertBody := func(t *testing.T, body string, notes []string, hasFiles bool) {
		t.Helper()
		lastDiff := strings.Index(body, "```diff")
		for i, note := range notes {
			idx := strings.Index(body, note)
			if idx < 0 {
				t.Fatalf("body missing note %q:\n%s", note, body)
			}
			if hasFiles && idx < lastDiff {
				t.Fatalf("note %d appears before the diff block:\n%s", i, body)
			}
		}
		blocks, ok := ParseDiffBlocks(body)
		if !ok {
			t.Fatalf("ParseDiffBlocks ok=false:\n%s", body)
		}
		if !reflect.DeepEqual(blocks.Notes, notes) {
			t.Fatalf("parsed notes = %#v, want %#v", blocks.Notes, notes)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			live := StepEvent{
				Kind:     event.RunEventToolCompleted,
				ToolName: "shell",
				Output:   map[string]any{"stdout": "done\n", "exit_code": 0, "shell_edit_diff": tc.diff},
			}
			body, trunc := FormatToolStepResult(live, DefaultMaxFormattedBody)
			if trunc {
				t.Fatal("unexpected truncation")
			}
			if tc.noBlocks {
				assertNoBlocks(t, body)
			} else {
				assertBody(t, body, tc.notes, len(tc.diff.Files) > 0)
			}
			// A replayed step carries the diff as plain JSON.
			encoded, err := json.Marshal(live.Output)
			if err != nil {
				t.Fatal(err)
			}
			var replayed map[string]any
			if err := json.Unmarshal(encoded, &replayed); err != nil {
				t.Fatal(err)
			}
			body, trunc = FormatToolStepResult(StepEvent{
				Kind: event.RunEventToolCompleted, ToolName: "shell", Output: replayed,
			}, DefaultMaxFormattedBody)
			if trunc {
				t.Fatal("unexpected truncation on replay")
			}
			if tc.noBlocks {
				assertNoBlocks(t, body)
			} else {
				assertBody(t, body, tc.notes, len(tc.diff.Files) > 0)
			}
		})
	}
}

// assertNoBlocks checks a card has no diff section: the engine speaks nothing
// about its own diff failures, and nothing changed to count here.
func assertNoBlocks(t *testing.T, body string) {
	t.Helper()
	if blocks, ok := ParseDiffBlocks(body); ok {
		t.Fatalf("body carries diff blocks %#v:\n%s", blocks, body)
	}
	if strings.Contains(body, DiffUnavailableNotePrefix) {
		t.Fatalf("body carries the unavailable note:\n%s", body)
	}
	if !strings.Contains(body, "done") {
		t.Fatalf("body lost the command output:\n%s", body)
	}
}

func TestFormatToolStepResult_editFileNoOpHasEmptyDisplayBody(t *testing.T) {
	t.Parallel()
	for _, turnDiff := range []any{
		map[string]any{
			"path":         "/tmp/demo.txt",
			"added":        0,
			"deleted":      0,
			"unified_diff": "",
		},
		event.Summary{Path: "/tmp/demo.txt"},
	} {
		evt := StepEvent{
			Kind:     event.RunEventToolCompleted,
			ToolName: "edit_file",
			Input:    map[string]any{"file_path": "/tmp/demo.txt"},
			Output: map[string]any{
				"status":    "ok",
				"abs_path":  "/tmp/demo.txt",
				"replaced":  1,
				"turn_diff": turnDiff,
			},
		}
		got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		if trunc {
			t.Fatal("unexpected truncation")
		}
		if got != "" {
			t.Fatalf("expected empty no-op edit body, got %q", got)
		}
	}
}

func TestFormatToolStepResult_editFileRealDiffRemainsVisible(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "edit_file",
		Output: map[string]any{
			"status":   "ok",
			"abs_path": "/tmp/demo.txt",
			"replaced": 1,
			"turn_diff": map[string]any{
				"path":         "/tmp/demo.txt",
				"added":        1,
				"deleted":      1,
				"unified_diff": "--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "turn diff: `/tmp/demo.txt` (+1/-1)") || !strings.Contains(got, "+new") {
		t.Fatalf("expected real edit diff body, got %q", got)
	}
}

func TestFormatToolStepResult_editFileMalformedTurnDiffIsNotSuppressed(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "edit_file",
		Output: map[string]any{
			"status":   "ok",
			"abs_path": "/tmp/demo.txt",
			"replaced": 1,
			"turn_diff": map[string]any{
				"path":         "/tmp/demo.txt",
				"added":        "unknown",
				"deleted":      0,
				"unified_diff": "",
			},
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if got == "" {
		t.Fatal("malformed turn diff must not be mistaken for a no-op edit")
	}
}

func TestFormatToolStepResult_writeFileShowsTurnDiff(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "write_file",
		Output: map[string]any{
			"status":   "ok",
			"abs_path": "/tmp/demo.txt",
			"turn_diff": map[string]any{
				"path":         "/tmp/demo.txt",
				"added":        1,
				"deleted":      1,
				"unified_diff": "--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "```diff") {
		t.Fatalf("expected diff fence, got %q", got)
	}
	if !strings.Contains(got, "+new") {
		t.Fatalf("expected diff body, got %q", got)
	}
	meta := BuildToolMeta(evt)
	if meta.ToolName != "write_file" || meta.Status != "completed" || meta.Invocation != "write" {
		t.Fatalf("unexpected tool meta: %+v", meta)
	}
}

func TestFormatToolStepResult_errorIncludesInput(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input: map[string]any{
			"command": "echo $(whoami)",
		},
		Error: `shell command requires approval: "echo $(whoami)"`,
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "**error** (shell)") {
		t.Fatalf("missing error header: %q", got)
	}
	if !strings.Contains(got, "shell command requires approval") {
		t.Fatalf("missing error body: %q", got)
	}
	meta := BuildToolMeta(evt)
	if meta.ToolName != "shell" || meta.Status != "failed" || meta.Input["command"] != "echo $(whoami)" {
		t.Fatalf("unexpected tool meta: %+v", meta)
	}
}

func TestFormatToolStepResult_errorWithoutInput(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Error:    "path not allowed: /etc/passwd",
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "**error** (read_file)") {
		t.Fatalf("missing error header: %q", got)
	}
	if !strings.Contains(got, "path not allowed: /etc/passwd") {
		t.Fatalf("missing error body: %q", got)
	}
}

func TestFormatToolStepResult_startedReturnsEmpty(t *testing.T) {
	t.Parallel()
	got, trunc := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	}, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if got != "" {
		t.Fatalf("expected empty started body, got %q", got)
	}
}

func TestFormatToolStepResult_requiresApprovalReturnsEmpty(t *testing.T) {
	t.Parallel()
	got, trunc := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
		Output:   map[string]any{"requires_action": true, "command": "git status --porcelain=v1 -b"},
	}, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if got != "" {
		t.Fatalf("expected empty awaiting-approval body, got %q", got)
	}
}

func TestFormatToolStepResult_genericDisplayBodyOmitsToolMetadata(t *testing.T) {
	t.Parallel()
	got, trunc := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "example_tool",
		StepID:   "call-123",
		Input:    map[string]any{"pattern": "TODO"},
		Output: map[string]any{
			"summary":        "found matches",
			"stdout_preview": "a.go:10: TODO\n",
			"command":        "example TODO",
			"matches":        1,
		},
	}, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "stdout preview:") {
		t.Fatalf("expected real preview content, got %q", got)
	}
	for _, needle := range []string{"tool:", "status:", "purpose:", "invocation:", "input:"} {
		if strings.Contains(got, needle) {
			t.Fatalf("display body must omit metadata %q, got %q", needle, got)
		}
	}
	if strings.Contains(got, "tool use id:") {
		t.Fatalf("display body must not expose tool use id, got %q", got)
	}
}

func TestFormatToolStepResult_genericPlacesPreviewBeforeTruncationNote(t *testing.T) {
	t.Parallel()
	got, trunc := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "example_tool",
		Output: map[string]any{
			"stdout_preview": "a.go:10: TODO\nb.go:20: TODO\n",
			"omitted_bytes":  2281,
			"full_path":      "/tmp/tool-output.txt",
		},
	}, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	previewIdx := strings.Index(got, "stdout preview:")
	noteIdx := strings.Index(got, "preview truncated:")
	if previewIdx < 0 {
		t.Fatalf("expected stdout preview, got %q", got)
	}
	if noteIdx < 0 {
		t.Fatalf("expected truncation note, got %q", got)
	}
	if noteIdx < previewIdx {
		t.Fatalf("expected preview before truncation note, got %q", got)
	}
}

func TestFormatMemoryAddNoteRequiresValidEmptyResult(t *testing.T) {
	valid, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_add_ad_hoc_note",
		Input:    map[string]any{"note": "## Remember\n\n- Keep this."},
		Output:   map[string]any{"output": `{}`},
	}, DefaultMaxFormattedBody)
	if valid != "## Remember\n\n- Keep this." {
		t.Fatalf("valid result=%q", valid)
	}
	invalid, _ := FormatToolStepResult(StepEvent{Kind: StepKindToolCompleted, ToolName: "memories_add_ad_hoc_note"}, DefaultMaxFormattedBody)
	if !strings.Contains(invalid, "unreadable") {
		t.Fatalf("invalid result=%q", invalid)
	}
	missingNote, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_add_ad_hoc_note",
		Output:   map[string]any{"output": `{}`},
	}, DefaultMaxFormattedBody)
	if strings.Contains(strings.ToLower(missingNote), "saved") {
		t.Fatalf("missing note must not claim success: %q", missingNote)
	}
}

func TestFormatMemoryToolMalformedPayloadsAreNeutral(t *testing.T) {
	for _, test := range []struct {
		name   string
		tool   string
		output map[string]any
	}{
		{name: "nil", tool: "memories_list", output: nil},
		{name: "empty", tool: "memories_list", output: map[string]any{}},
		{name: "malformed", tool: "memories_read", output: map[string]any{"output": "not-json"}},
		{name: "wrong shape", tool: "memories_search", output: map[string]any{"output": `{}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, _ := FormatToolStepResult(StepEvent{Kind: StepKindToolCompleted, ToolName: test.tool, Output: test.output}, DefaultMaxFormattedBody)
			if !strings.Contains(got, "unreadable") {
				t.Fatalf("got=%q", got)
			}
			for _, forbidden := range []string{"No files", "This file is empty", "No matching memories", "output:", "```json"} {
				if strings.Contains(got, forbidden) {
					t.Fatalf("malformed result made false/raw claim %q: %q", forbidden, got)
				}
			}
		})
	}
}

func TestFormatMemoryReadHonorsDisplayByteLimit(t *testing.T) {
	got, truncated := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_read",
		Output:   map[string]any{"output": `{"path":"MEMORY.md","start_line_number":1,"content":"abcdefghijklmnopqrstuvwxyz","truncated":false}`},
	}, 20)
	if !truncated || !strings.Contains(got, "formatted body truncated") {
		t.Fatalf("truncated=%v body=%q", truncated, got)
	}
	if strings.Contains(got, "output:") {
		t.Fatalf("transport envelope leaked: %q", got)
	}
}

func TestFormatMemoryToolAcceptsDirectStructuredPayload(t *testing.T) {
	got, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_read",
		Output: map[string]any{
			"path": "MEMORY.md", "start_line_number": 1, "content": "# Direct\n", "truncated": false,
		},
	}, DefaultMaxFormattedBody)
	if !strings.Contains(got, "# Direct") || strings.Contains(got, "output:") {
		t.Fatalf("got=%q", got)
	}
}

func TestFormatToolStepResult_memoryListIsReadable(t *testing.T) {
	got, truncated := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_list",
		Output:   map[string]any{"output": `{"path":null,"entries":[{"path":"MEMORY.md","entry_type":"file"},{"path":"rollout_summaries","entry_type":"directory"}],"next_cursor":"2","truncated":true}`},
	}, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	for _, forbidden := range []string{"output:", "```json", `"entries"`, `"next_cursor"`} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("memory list contains forbidden raw transport text %q: %q", forbidden, got)
		}
	}
	for _, want := range []string{"Memories in `your memory store`", "MEMORY.md", "rollout_summaries", "More results are available"} {
		if !strings.Contains(got, want) {
			t.Fatalf("memory list missing %q: %q", want, got)
		}
	}
}

func TestFormatToolStepResult_memoryReadIsReadable(t *testing.T) {
	got, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_read",
		Output:   map[string]any{"output": `{"path":"MEMORY.md","start_line_number":4,"content":"# Preferences\n- concise answers\n","truncated":true}`},
	}, DefaultMaxFormattedBody)
	if strings.Contains(got, "output:") || strings.Contains(got, "```json") || strings.Contains(got, `"content"`) {
		t.Fatalf("memory read leaked transport envelope: %q", got)
	}
	if strings.Contains(got, "```markdown") {
		t.Fatalf("memory read should be rendered as native markdown, got %q", got)
	}
	for _, want := range []string{"MEMORY.md", "starting at line 4", "# Preferences", "Only part of this file is shown"} {
		if !strings.Contains(got, want) {
			t.Fatalf("memory read missing %q: %q", want, got)
		}
	}
}

func TestFormatToolStepResult_memorySearchIsReadable(t *testing.T) {
	got, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_search",
		Output:   map[string]any{"output": `{"queries":["deploy"],"matches":[{"path":"MEMORY.md","match_line_number":8,"content":"- deploy with staging first"}],"truncated":false}`},
	}, DefaultMaxFormattedBody)
	if strings.Contains(got, "output:") || strings.Contains(got, "```json") || strings.Contains(got, `"matches"`) {
		t.Fatalf("memory search leaked transport envelope: %q", got)
	}
	if strings.Contains(got, "```text") {
		t.Fatalf("memory search should use markdown blockquotes, got %q", got)
	}
	// The query that recalled this memory is marked where it occurs, so the
	// reader can see what matched without re-reading the call.
	for _, want := range []string{"MEMORY.md", "line 8", "**deploy** with staging first"} {
		if !strings.Contains(got, want) {
			t.Fatalf("memory search missing %q: %q", want, got)
		}
	}
	// The header already carries the queries and the searched path, so the body
	// must not echo them back.
	if strings.Contains(got, "Memory matches") {
		t.Fatalf("memory search body repeated the header: %q", got)
	}
}

// A search that matched nothing has no body, so every surface falls back to the
// same empty-output placeholder it shows for any other tool. A sentence of its
// own here would be the one empty state in the transcript that looks different
// from all the others — and, when the search was scoped to a single file, it
// read as "memory holds nothing about this" rather than "this file does not".
func TestFormatToolStepResult_memorySearchWithoutMatchesHasNoBody(t *testing.T) {
	got, truncated := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    map[string]any{"queries": []any{"deploy"}, "path": "MEMORY.md"},
		Output:   map[string]any{"output": `{"queries":["deploy"],"path":"MEMORY.md","matches":null,"truncated":false}`},
	}, DefaultMaxFormattedBody)
	if got != "" {
		t.Fatalf("memory search without matches produced a body: %q", got)
	}
	if truncated {
		t.Fatal("an empty memory search body must not report truncation")
	}
}

// The mark follows the search's own rules. Index terms come back folded, and a
// line rarely spells them the way the index stored them, so case is folded here
// too — otherwise every memory the index recalled would be shown unmarked,
// which is the case where the reader most needs to be told what matched.
func TestMemorySearchHighlightMarksTheTermsThatRecalledTheMemory(t *testing.T) {
	for _, test := range []struct {
		name    string
		input   map[string]any
		content string
		terms   any
		want    string
	}{
		{
			name:    "case is folded so an index term is never left unmarked",
			input:   map[string]any{"queries": []any{"deploy"}},
			content: "Deploy and deploy",
			want:    "**Deploy** and **deploy**",
		},
		{
			name:    "a segmented term the index recalled is marked too",
			input:   map[string]any{"queries": []any{"审批覆盖层"}},
			content: "审批浮层必须完整展示待批准内容",
			terms:   []any{"审批"},
			want:    "**审批**浮层",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			terms := test.terms
			if terms == nil {
				terms = test.input["queries"]
			}
			output := map[string]any{"queries": []any{"x"}, "matches": []any{map[string]any{
				"path": "MEMORY.md", "match_line_number": float64(1), "content": test.content,
				"matched_queries": test.input["queries"], "matched_terms": terms,
			}}, "truncated": false}
			got, _ := FormatToolStepResult(StepEvent{
				Kind: StepKindToolCompleted, ToolName: "memories_search",
				Input: test.input, Output: map[string]any{"output": output},
			}, DefaultMaxFormattedBody)
			if !strings.Contains(got, test.want) {
				t.Fatalf("highlight=%q want it to contain %q", got, test.want)
			}
		})
	}
}

// Header segments carry the call's own arguments. They wrap; they are never cut
// short, and a scoped search says which file it was scoped to.
func TestMemorySearchHeaderKeepsEveryQueryAndTheScope(t *testing.T) {
	queries := []any{"exit_plan_mode", "multiline editor", "shared layout", "hard wrapping", "soft wrapping", "wide runes", "click mapping"}
	input := map[string]any{"queries": queries, "path": "MEMORY.md", "match_mode": map[string]any{"type": "any"}}
	meta := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "memories_search", Input: input})
	summary := SummarizeToolStep(StepEvent{Kind: StepKindToolCompleted, ToolName: "memories_search", Input: input})
	for _, label := range []string{meta.Invocation, summary} {
		for _, query := range queries {
			if !strings.Contains(label, query.(string)) {
				t.Fatalf("header %q dropped query %q", label, query)
			}
		}
		if strings.ContainsAny(label, "…") || strings.Contains(label, "...") {
			t.Fatalf("header %q truncated its arguments", label)
		}
		if !strings.Contains(label, "in MEMORY.md") {
			t.Fatalf("header %q does not say the search was scoped to MEMORY.md", label)
		}
	}
	unscoped := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "memories_search",
		Input: map[string]any{"queries": []any{"deploy"}}})
	if strings.Contains(unscoped.Invocation, " in ") {
		t.Fatalf("a search of the whole store must not claim a scope: %q", unscoped.Invocation)
	}
}

func TestMemoryToolInvocationLabelsNeverExposeRawArguments(t *testing.T) {
	for _, test := range []struct {
		name  string
		tool  string
		input map[string]any
		want  string
	}{
		{
			name:  "search",
			tool:  "memories_search",
			input: map[string]any{"queries": []any{"commit all changes", "forebrain git commit"}, "case_sensitive": false, "cursor": "0", "match_mode": map[string]any{"type": "any"}},
			want:  `search memories "commit all changes", "forebrain git commit"`,
		},
		{name: "search without queries", tool: "memories_search", input: map[string]any{}, want: "search memories"},
		{name: "read", tool: "memories_read", input: map[string]any{"path": "MEMORY.md", "line_offset": float64(80), "max_lines": float64(30)}, want: "read memory MEMORY.md"},
		{name: "list root", tool: "memories_list", input: map[string]any{"cursor": "0"}, want: "list memories"},
		{name: "list path", tool: "memories_list", input: map[string]any{"path": "rollout_summaries"}, want: "list memories rollout_summaries"},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: test.tool, Input: test.input})
			if meta.Invocation != test.want {
				t.Fatalf("invocation=%q want %q", meta.Invocation, test.want)
			}
			for _, forbidden := range []string{"{", "}", `":`} {
				if strings.Contains(meta.Invocation, forbidden) {
					t.Fatalf("invocation leaked raw JSON %q: %q", forbidden, meta.Invocation)
				}
			}
		})
	}
}

func TestSummarizeToolStepMemoryToolsDescribeOutcome(t *testing.T) {
	for _, test := range []struct {
		name   string
		tool   string
		input  map[string]any
		output map[string]any
		want   string
	}{
		{
			name:   "search counts matches",
			tool:   "memories_search",
			input:  map[string]any{"queries": []any{"deploy"}},
			output: map[string]any{"output": `{"queries":["deploy"],"matches":[{"path":"MEMORY.md","match_line_number":8,"content":"- deploy"}],"truncated":false}`},
			want:   `searched memories "deploy" 1 match`,
		},
		{
			name:   "read reports line range",
			tool:   "memories_read",
			input:  map[string]any{"path": "MEMORY.md", "line_offset": float64(80), "max_lines": float64(30)},
			output: map[string]any{"output": `{"path":"MEMORY.md","start_line_number":80,"content":"x","truncated":false}`},
			want:   "read memory MEMORY.md lines 80-109",
		},
		{
			name:   "list counts entries",
			tool:   "memories_list",
			output: map[string]any{"output": `{"path":null,"entries":[{"path":"MEMORY.md","entry_type":"file"}],"truncated":false}`},
			want:   "listed memories 1 entry",
		},
		{
			// A replayed call carries the stored arguments but no result payload.
			// The summary must describe the call without claiming a count.
			name:  "unknown payload claims no count",
			tool:  "memories_search",
			input: map[string]any{"queries": []any{"deploy"}},
			want:  `searched memories "deploy"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := SummarizeToolStep(StepEvent{Kind: StepKindToolCompleted, ToolName: test.tool, Input: test.input, Output: test.output})
			if got != test.want {
				t.Fatalf("summary=%q want %q", got, test.want)
			}
		})
	}
}

func TestBuildToolMetaCarriesStructuredMetadata(t *testing.T) {
	t.Parallel()
	meta := BuildToolMeta(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "example_tool",
		Input:    map[string]any{"pattern": "TODO"},
		Output:   map[string]any{"command": "example TODO"},
	})
	if meta.ToolName != "example_tool" || meta.Status != "completed" || meta.Invocation != "example TODO" {
		t.Fatalf("unexpected tool meta: %+v", meta)
	}
	if meta.Input["pattern"] != "TODO" {
		t.Fatalf("expected structured input in tool meta, got %+v", meta)
	}
}

func TestFormatToolStepResult_exitPlanModeRendersMessage(t *testing.T) {
	t.Parallel()
	// The tool returns a JSON envelope wrapped under the "output" key (a
	// string), exactly as fallbackToolOutput produces for a string-typed tool
	// result. The formatter must surface the human-readable message rather
	// than the escaped JSON blob.
	payload := `{"ok":true,"mode":"agent","plan_file":"/tmp/plans/add-feature.md","message":"Exited plan mode. You can now make edits, run tools, and take actions. The plan file is available for reference if needed."}`
	got, trunc := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "exit_plan_mode",
		Output:   map[string]any{"output": payload},
	}, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "Exited plan mode. You can now make edits") {
		t.Fatalf("expected the confirmation message in body, got %q", got)
	}
	// Must not leak the raw JSON envelope, the "output:" label, or escaped
	// quoting into the user-facing display.
	for _, needle := range []string{"output:", `"message"`, `"plan_file"`, `\"`, "```json"} {
		if strings.Contains(got, needle) {
			t.Fatalf("body must not contain %q, got %q", needle, got)
		}
	}
}

func TestFormatToolStepResult_exitPlanModeFallsBackOnBadPayload(t *testing.T) {
	t.Parallel()
	// When the inner payload is not the expected JSON envelope, fall back to
	// the generic renderer instead of dropping the result silently.
	got, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "exit_plan_mode",
		Output:   map[string]any{"output": "not-json"},
	}, DefaultMaxFormattedBody)
	if !strings.Contains(got, "not-json") {
		t.Fatalf("fallback should surface raw payload, got %q", got)
	}
}

func TestFormatToolStepResult_fileChangeBodiesCarryTheDiffOnly(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		evt  StepEvent
	}{
		{
			name: "edit_file",
			evt: StepEvent{Kind: StepKindToolCompleted, ToolName: "edit_file", Output: map[string]any{
				"status": "ok", "abs_path": "/w/a.go", "replaced": 1,
				"turn_diff": map[string]any{"path": "a.go", "added": 1, "deleted": 1, "unified_diff": "@@ -1 +1 @@\n-a\n+b"},
			}},
		},
		{
			name: "write_file",
			evt: StepEvent{Kind: StepKindToolCompleted, ToolName: "write_file", Output: map[string]any{
				"status": "ok", "abs_path": "/w/a.go",
				"turn_diff": map[string]any{"path": "a.go", "added": 1, "deleted": 0, "unified_diff": "@@ -0,0 +1 @@\n+a"},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, _ := FormatToolStepResult(tc.evt, DefaultMaxFormattedBody)
			if !strings.Contains(body, "```diff") {
				t.Fatalf("body = %q, want a diff block", body)
			}
			if strings.Contains(body, "output:") {
				t.Fatalf("body = %q, must not carry the metadata output: block", body)
			}
		})
	}
}

func TestFormatToolStepResult_userInteractionRendersAnswersInQuestionOrder(t *testing.T) {
	t.Parallel()
	payload := `{"answers":{"补充说明":{"other":"保留旧会话展示能力\n并维持缩进"},"修改范围":{"selections":["TUI","回放兼容"]},"交付方式":{"selections":["设计方案并开发实施"]}}}`
	got, truncated := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "user_interaction",
		Input: map[string]any{"questions": []any{
			map[string]any{"header": "交付方式"},
			map[string]any{"header": "修改范围"},
			map[string]any{"header": "补充说明"},
		}},
		Output: map[string]any{"output": payload},
	}, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	want := "交付方式\n  → 设计方案并开发实施\n" +
		"修改范围\n  → TUI\n  → 回放兼容\n" +
		"补充说明\n  → 保留旧会话展示能力\n    并维持缩进"
	if got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
	for _, needle := range []string{"output:", "```", `\"answers\"`, `\"selections\"`, `\"other\"`} {
		if strings.Contains(got, needle) {
			t.Fatalf("body must not contain transport detail %q: %q", needle, got)
		}
	}
}

func TestFormatToolStepResult_userInteractionDirectOutputAndOther(t *testing.T) {
	t.Parallel()
	got, truncated := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "user_interaction",
		Input: map[string]any{"questions": []any{
			map[string]any{"header": "选择"},
			map[string]any{"header": "说明"},
		}},
		Output: map[string]any{"answers": map[string]any{
			"选择": map[string]any{"selections": []string{"保留默认"}, "other": "并增加兼容层"},
			"说明": map[string]any{"other": "仅自定义回答"},
		}},
	}, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	want := "选择\n  → 保留默认\n  → 并增加兼容层\n说明\n  → 仅自定义回答"
	if got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestFormatUserInteractionResult_fencedEnvelopeAndStableFallbackOrder(t *testing.T) {
	t.Parallel()
	content := "output:\n\n```json\n" +
		`{"output":"{\"answers\":{\"Zulu\":{\"selections\":[\"last\"]},\"alpha\":{\"selections\":[\"first\"]}}}"}` +
		"\n```"
	got, ok := FormatUserInteractionResult(content, nil)
	if !ok {
		t.Fatal("expected historical fenced envelope to be recognized")
	}
	want := "alpha\n  → first\nZulu\n  → last"
	if got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestFormatUserInteractionResult_missingAnswerAndMalformedFallback(t *testing.T) {
	t.Parallel()
	got, ok := FormatUserInteractionResult(`{"answers":{"已回答":{"selections":["是"]}}}`, map[string]any{
		"questions": []any{
			map[string]any{"header": "已回答"},
			map[string]any{"header": "未回答"},
		},
	})
	if !ok {
		t.Fatal("expected valid answers to be recognized")
	}
	if want := "已回答\n  → 是\n未回答\n  → (no answer)"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}

	const malformed = "not-json"
	if got, ok := FormatUserInteractionResult(malformed, nil); ok || got != "" {
		t.Fatalf("malformed result = (%q, %v), want unrecognized", got, ok)
	}
	fallback, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "user_interaction",
		Output:   map[string]any{"output": malformed},
	}, DefaultMaxFormattedBody)
	if !strings.Contains(fallback, malformed) {
		t.Fatalf("generic fallback should preserve malformed payload, got %q", fallback)
	}
}

func TestEnrichToolMetaCarriesSubagentIdentityFromContext(t *testing.T) {
	t.Parallel()
	ctx := WithHookAgentID(
		WithSubagentType(context.Background(), "verification"),
		"agent-123",
	)
	meta := EnrichToolMeta(ctx, BuildToolMeta(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
	}))
	if meta.AgentID != "agent-123" || meta.AgentType != "verification" || meta.AgentKind != "typed" {
		t.Fatalf("meta=%+v", meta)
	}
}

func TestSummarizeToolStepFormatsMCPInvocationWithServerAndTool(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolStarted,
		ToolName: "mcp__codegraph__codegraph_explore",
		Input: map[string]any{
			"query":       "tui tool render",
			"projectPath": "/repo",
			"maxFiles":    5,
		},
	})
	for _, want := range []string{
		"running codegraph.codegraph_explore",
		"max files: 5",
		"project path: /repo",
		"query: tui tool render",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary=%q missing %q", got, want)
		}
	}
	if strings.Contains(got, "{") || strings.Contains(got, `"query"`) {
		t.Fatalf("MCP summary must not expose raw JSON: %q", got)
	}
}

func TestMCPToolInputSummaryIsDeterministicAndSemantic(t *testing.T) {
	t.Parallel()
	input := map[string]any{
		"projectPath": "/repo",
		"maxFiles":    5,
		"filters":     []any{"go", "test"},
		"options":     map[string]any{"verbose": true},
	}
	want := `filters: ["go","test"] max files: 5 options: {"verbose":true} project path: /repo`
	for range 10 {
		if got := MCPToolInputSummary(input); got != want {
			t.Fatalf("MCPToolInputSummary() = %q, want %q", got, want)
		}
	}
}

func TestMCPToolInputSummaryKeepsAllArgumentsUntruncated(t *testing.T) {
	t.Parallel()
	query := "EventResult WorkedStatus consumption apply reducer result append frames history transcript worked status RunStartedMsg multi-turn internal/tui run.go commands.go renderer view model"
	input := map[string]any{
		"maxFiles":    12,
		"projectPath": "/Users/doudou/workspace/unionj-cloud/forebrain-harness",
		"query":       query,
	}

	got := MCPToolInputSummary(input)
	for _, want := range []string{
		"max files: 12",
		"project path: /Users/doudou/workspace/unionj-cloud/forebrain-harness",
		"query: " + query,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("MCPToolInputSummary() missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "...") || strings.Contains(got, "…") {
		t.Fatalf("MCPToolInputSummary() truncated arguments: %q", got)
	}
}

func TestAddMemoryNoteFormattingUsesSemanticMetadataAndMarkdownBody(t *testing.T) {
	t.Parallel()
	note := "## Preferences\n\n- Prefer **concise** status updates."
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_add_ad_hoc_note",
		Input: map[string]any{
			"filename": "user-profile.md",
			"note":     note,
		},
		Output: map[string]any{"output": map[string]any{}},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	if body != note {
		t.Fatalf("body=%q want=%q", body, note)
	}
	meta := BuildToolMeta(evt)
	if meta.Invocation != "save memory note user-profile.md" {
		t.Fatalf("invocation=%q", meta.Invocation)
	}
	if meta.Purpose != "Save a user-requested durable memory note." {
		t.Fatalf("purpose=%q", meta.Purpose)
	}
	if strings.Contains(meta.Invocation, note) || strings.Contains(meta.Invocation, `"note"`) {
		t.Fatalf("invocation leaks note payload: %q", meta.Invocation)
	}
}

func TestAddMemoryNoteFormattingRejectsMalformedResult(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_add_ad_hoc_note",
		Input:    map[string]any{"filename": "user-profile.md", "note": "secret note"},
		Output:   map[string]any{"output": map[string]any{"unexpected": true}},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	if body != "Memory tool returned an unreadable note result." {
		t.Fatalf("body=%q", body)
	}
	if strings.Contains(body, "secret note") {
		t.Fatalf("diagnostic leaks note: %q", body)
	}
}

// The note-write tool returns the stored path so the model can read the note
// back. The formatter must still render the note body for that shape, not the
// "unreadable" diagnostic.
func TestFormatMemoryAddNoteAcceptsStoredPathResult(t *testing.T) {
	t.Parallel()
	note := "## Remember\n\n- Keep this."
	for _, output := range []any{
		`{"path":"extensions/ad_hoc/notes/2026-08-16T19-12-00-keep.md"}`,
		map[string]any{"path": "extensions/ad_hoc/notes/2026-08-16T19-12-00-keep.md"},
	} {
		body, _ := FormatToolStepResult(StepEvent{
			Kind:     StepKindToolCompleted,
			ToolName: "memories_add_ad_hoc_note",
			Input:    map[string]any{"note": note},
			Output:   map[string]any{"output": output},
		}, DefaultMaxFormattedBody)
		if body != note {
			t.Fatalf("body=%q want=%q", body, note)
		}
	}
	for _, output := range []any{
		map[string]any{"path": ""},
		map[string]any{"path": 7},
		map[string]any{"path": "extensions/ad_hoc/notes/keep.md", "unexpected": true},
	} {
		body, _ := FormatToolStepResult(StepEvent{
			Kind:     StepKindToolCompleted,
			ToolName: "memories_add_ad_hoc_note",
			Input:    map[string]any{"note": note},
			Output:   map[string]any{"output": output},
		}, DefaultMaxFormattedBody)
		if body != "Memory tool returned an unreadable note result." {
			t.Fatalf("body=%q for output %#v", body, output)
		}
	}
}

func TestIntermediateToolSummaryAndBodyAppend(t *testing.T) {
	t.Parallel()
	note := "## Findings\n\n- Finding A\n- Finding B"
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "intermediate_tool",
		Input: map[string]any{
			"action":  "append",
			"content": note,
		},
		Output: map[string]any{"action": "append"},
	}
	if got := SummarizeToolStep(evt); got != "saved intermediate notes" {
		t.Fatalf("summary=%q", got)
	}
	body, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	// The Markdown notes are returned verbatim (no label prefix) so the TUI can
	// render them as Markdown.
	if body != note {
		t.Fatalf("body=%q want=%q", body, note)
	}
	meta := BuildToolMeta(evt)
	if meta.Invocation != "record intermediate note" {
		t.Fatalf("meta=%+v", meta)
	}
}

func TestIntermediateToolSummaryAndBodyRead(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "intermediate_tool",
		Input:    map[string]any{"action": "read"},
		Output: map[string]any{
			"action":  "read",
			"content": "Key takeaway 1\nKey takeaway 2",
		},
	}
	if got := SummarizeToolStep(evt); got != "reviewed intermediate notes" {
		t.Fatalf("summary=%q", got)
	}
	body, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if body != "Key takeaway 1\nKey takeaway 2" {
		t.Fatalf("body=%q", body)
	}
	meta := BuildToolMeta(evt)
	if meta.Invocation != "review intermediate notes" {
		t.Fatalf("meta=%+v", meta)
	}
}

func TestIntermediateToolSummaryAndBodyClear(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "intermediate_tool",
		Input:    map[string]any{"action": "clear"},
		Output:   map[string]any{"action": "clear"},
	}
	if got := SummarizeToolStep(evt); got != "cleared intermediate notes" {
		t.Fatalf("summary=%q", got)
	}
	body, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if body != "Cleared intermediate notes." {
		t.Fatalf("body=%q", body)
	}
}

func TestShellDisplayUsesRegisteredToolName(t *testing.T) {
	evt := StepEvent{
		Kind: StepKindToolCompleted, StepID: "step-1", ToolName: "shell",
		Input: map[string]any{"command": "git status --short"}, Output: map[string]any{"stdout": "ok\n", "exit_code": 0},
	}
	_, _ = FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if got := BuildToolMeta(evt).ToolName; got != "shell" {
		t.Fatalf("tool name = %q, want shell", got)
	}
}

func TestRetrieveOutputDisplayUsesSemanticInputAndMarkdownBody(t *testing.T) {
	t.Parallel()
	input := map[string]any{
		"category": "shell",
		"id":       4,
		"query":    "internal/clifacade/chat_session_permission_state.go",
		"reason":   "Recover the relevant diff.",
		"top":      5,
	}
	bodySource := "# output 4 (`git diff`)\n\n**2 matched groups**\n\n- `130|first`\n- `142|second`"
	evt := StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "retrieve_output",
		Input: input, Output: map[string]any{"output": bodySource},
	}

	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated || body != bodySource {
		t.Fatalf("body=%q truncated=%v, want verbatim Markdown", body, truncated)
	}
	if strings.Contains(body, "output:") {
		t.Fatalf("retrieve_output body kept the transport label: %q", body)
	}
	meta := BuildToolMeta(evt)
	for _, value := range []string{meta.Invocation, SummarizeToolStep(evt)} {
		if strings.Contains(value, "{") || strings.Contains(value, `"reason"`) {
			t.Fatalf("retrieve_output display exposed raw input JSON: %q", value)
		}
		for _, want := range []string{"saved output #4", `matching "internal/clifacade/chat_session_permission_state.go"`} {
			if !strings.Contains(value, want) {
				t.Fatalf("display %q missing %q", value, want)
			}
		}
	}

	started := evt
	started.Kind = event.RunEventToolStarted
	started.Output = nil
	if summary := SummarizeToolStep(started); !strings.Contains(summary, "running retrieve saved output #4") || strings.Contains(summary, "{") {
		t.Fatalf("started summary is not semantic: %q", summary)
	}
}

// A quoted memory line is shown as the bytes the file holds.
//
// The body is Markdown, and a memory file is full of characters Markdown reads
// as markup. The path "/srv/chatibs_claw_client" is the case that gave it away:
// its two underscores were read as emphasis and removed, and the card quoted
// "/srv/chatibsclawclient" — a path that exists nowhere — as though the file
// said it. Everything but the mark is therefore escaped, so a renderer prints
// the line and not its own reading of it.
func TestMemorySearchQuotesTheLineVerbatim(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "an identifier keeps its underscores",
			content: "cwd: /srv/chatibs_claw_client",
			want:    `> cwd: /srv/chatibs\_claw\_client`,
		},
		{
			name:    "a heading line stays a line that begins with hashes",
			content: "## User preferences",
			want:    `> \## User preferences`,
		},
		{
			name:    "a list line stays a line that begins with a hyphen",
			content: "- always commit",
			want:    `> \- always commit`,
		},
		{
			name:    "a numbered line keeps its number",
			content: "1. first",
			want:    `> 1\. first`,
		},
		{
			name:    "emphasis, code and table characters are text",
			content: "a *b* `c` <d> |e| ~f~ [g]",
			want:    "> a \\*b\\* \\`c\\` \\<d> \\|e\\| \\~f\\~ \\[g\\]",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := map[string]any{"queries": []any{"nothing-matches-here"}, "matches": []any{map[string]any{
				"path": "MEMORY.md", "match_line_number": float64(1), "content": test.content,
				"matched_terms": []any{"nothing-matches-here"},
			}}}
			payload, err := json.Marshal(output)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := FormatToolStepResult(StepEvent{
				Kind: StepKindToolCompleted, ToolName: "memories_search",
				Input:  map[string]any{"queries": []any{"nothing-matches-here"}},
				Output: map[string]any{"output": string(payload)},
			}, DefaultMaxFormattedBody)
			if !strings.Contains(got, test.want) {
				t.Fatalf("quoted line = %q, want it to contain %q", got, test.want)
			}
		})
	}
}

// One line of the file is one line of the quote. Without an explicit break a
// renderer folds the quoted window into a single paragraph, and a window of
// several lines comes back run together with spaces where the file had
// newlines — which is not what the file says.
func TestMemorySearchKeepsEachQuotedLineOnItsOwnLine(t *testing.T) {
	got, _ := FormatToolStepResult(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    map[string]any{"queries": []any{"deploy"}},
		Output:   map[string]any{"output": `{"queries":["deploy"],"matches":[{"path":"MEMORY.md","match_line_number":9,"content":"before\ndeploy here\nafter"}],"truncated":false}`},
	}, DefaultMaxFormattedBody)
	want := "> before\\\n> **deploy** here\\\n> after"
	if !strings.Contains(got, want) {
		t.Fatalf("quoted window = %q, want it to contain %q", got, want)
	}
}

// The header names the file a search was scoped to and nothing else: the
// window around each hit is the search's own, so no argument is left for the
// header to report.
func TestMemorySearchHeaderNamesTheScopeItSearched(t *testing.T) {
	for name, test := range map[string]struct {
		input map[string]any
		want  string
	}{
		"whole store": {input: map[string]any{"queries": []any{"deploy"}}, want: `searched memories "deploy"`},
		"scoped":      {input: map[string]any{"queries": []any{"deploy"}, "path": "MEMORY.md"}, want: `searched memories "deploy" in MEMORY.md`},
	} {
		t.Run(name, func(t *testing.T) {
			got := SummarizeToolStep(StepEvent{Kind: StepKindToolCompleted, ToolName: "memories_search", Input: test.input})
			if got != test.want {
				t.Fatalf("summary = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildToolMetaCarriesReadFileResultLines(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Input: map[string]any{
			"file_path": "/repo/big.py",
			"offset":    float64(0),
			"limit":     float64(220),
		},
		Output: map[string]any{
			"preview_text": "1|a\n2|b",
			"result_lines": 200,
			"offset":       0,
			"total_lines":  232,
		},
	}
	meta := BuildToolMeta(evt)
	if meta.ResultLines != 200 || meta.ResultOffset != 0 {
		t.Fatalf("result facts = (%d, %d), want (200, 0)", meta.ResultLines, meta.ResultOffset)
	}

	paged := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Output: map[string]any{
			"preview_text": "201|a",
			"result_lines": 200,
			"offset":       200,
		},
	}
	meta = BuildToolMeta(paged)
	if meta.ResultLines != 200 || meta.ResultOffset != 200 {
		t.Fatalf("paged result facts = (%d, %d), want (200, 200)", meta.ResultLines, meta.ResultOffset)
	}

	// A step without a paging result carries no line facts.
	plain := BuildToolMeta(StepEvent{Kind: event.RunEventToolCompleted, ToolName: "shell"})
	if plain.ResultLines != 0 || plain.ResultOffset != 0 {
		t.Fatalf("non-paging meta carries line facts: %+v", plain)
	}
}

func TestFormatLSPStep(t *testing.T) {
	t.Parallel()
	resultText := "definition of `Run`: 2 results in 2 files\nmain.go\n  12:6  func Run()"
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "lsp",
		Input:    map[string]any{"operation": "definition", "file_path": "main.go", "line": 12, "symbol": "Run"},
		Output: map[string]any{
			"output":       resultText,
			"operation":    "definition",
			"result_count": 2,
		},
	}
	body, truncated := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if truncated {
		t.Fatalf("body truncated: %q", body)
	}
	want := "```text\n" + resultText + "\n```"
	if body != want {
		t.Fatalf("body = %q, want fenced result text %q", body, want)
	}
	if summary := SummarizeToolStep(evt); summary != "looked up definition 2 results" {
		t.Fatalf("summary = %q, want %q", summary, "looked up definition 2 results")
	}

	single := evt
	single.Output = map[string]any{"output": "symbols in main.go: 1", "operation": "document_symbols", "result_count": 1}
	if summary := SummarizeToolStep(single); summary != "looked up document_symbols 1 result" {
		t.Fatalf("singular summary = %q, want %q", summary, "looked up document_symbols 1 result")
	}

	// A step with no captured text renders no body rather than an empty fence.
	empty := evt
	empty.Output = map[string]any{"operation": "hover", "result_count": 0}
	if body, _ := FormatToolStepResult(empty, DefaultMaxFormattedBody); body != "" {
		t.Fatalf("empty-output body = %q, want empty", body)
	}
	if summary := SummarizeToolStep(empty); summary != "looked up hover 0 results" {
		t.Fatalf("empty summary = %q, want %q", summary, "looked up hover 0 results")
	}
}

func TestLSPDiagnosticsSection(t *testing.T) {
	t.Parallel()
	live := event.LSPDiagnosticsSummary{
		New:   2,
		Files: 1,
		Items: []event.LSPDiagnostic{{
			Path: "internal/foo.go", Line: 12, Column: 6, Severity: "error",
			Source: "gopls", Code: "syntax", Message: "missing return",
		}, {
			Path: "internal/foo.go", Line: 30, Column: 1, Severity: "warning",
			Message: "unused variable",
		}},
	}
	liveOut := map[string]any{"status": "ok", "lsp_diagnostics": live}
	// A replayed step carries the same summary as its JSON equivalent.
	b, err := json.Marshal(live)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	var asMap map[string]any
	if err := json.Unmarshal(b, &asMap); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	replayedOut := map[string]any{"status": "ok", "lsp_diagnostics": asMap}

	liveEvt := StepEvent{Kind: event.RunEventToolCompleted, ToolName: "edit_file", Output: liveOut}
	replayedEvt := StepEvent{Kind: event.RunEventToolCompleted, ToolName: "edit_file", Output: replayedOut}
	liveBody, trunc := FormatToolStepResult(liveEvt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	replayedBody, trunc := FormatToolStepResult(replayedEvt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if liveBody != replayedBody {
		t.Fatalf("live body %q must equal replayed body %q", liveBody, replayedBody)
	}
	for _, want := range []string{
		"lsp diagnostics: 2 new in 1 file",
		"internal/foo.go",
		"  error 12:6 missing return [gopls syntax]",
		"  warning 30:1 unused variable",
	} {
		if !strings.Contains(liveBody, want) {
			t.Fatalf("body missing %q: %q", want, liveBody)
		}
	}
	if strings.Contains(liveBody, "lsp_diagnostics") {
		t.Fatalf("body must not leak the lsp_diagnostics key into the JSON dump: %q", liveBody)
	}

	// Only pending: the header says so and every pending file gets its line.
	pending := event.LSPDiagnosticsSummary{PendingFiles: []string{"slow.go"}}
	pendingBody := lspDiagnosticsSection(map[string]any{"lsp_diagnostics": pending})
	want := "lsp diagnostics: pending\n\n```text\ndiagnostics for slow.go are still being computed and will follow\n```"
	if pendingBody != want {
		t.Fatalf("pending-only section = %q, want %q", pendingBody, want)
	}

	// Nothing to report renders no section at all.
	if got := lspDiagnosticsSection(map[string]any{"lsp_diagnostics": event.LSPDiagnosticsSummary{}}); got != "" {
		t.Fatalf("empty summary section = %q, want empty", got)
	}
	if got := lspDiagnosticsSection(map[string]any{}); got != "" {
		t.Fatalf("absent summary section = %q, want empty", got)
	}
}

// SubagentTaskTitle is the one derivation of a dispatched task's name; the
// table pins the rule every surface inherits by calling it.
func TestSubagentTaskTitle(t *testing.T) {
	long := strings.Repeat("界", 200) // 600 bytes of one rune
	truncated := SubagentTaskTitle("", long)
	for _, tc := range []struct {
		name   string
		title  string
		prompt string
		want   string
	}{
		{name: "title given", title: "Goal check", prompt: "check the goal", want: "Goal check"},
		{name: "title whitespace trimmed", title: "  Goal check \t", prompt: "check the goal", want: "Goal check"},
		{name: "no title takes prompt's first line", prompt: "first line of the job\nsecond line", want: "first line of the job"},
		{name: "no title and crlf prompt", prompt: "first line\r\nsecond line", want: "first line"},
		{name: "overlong prompt truncated on a rune boundary", prompt: long, want: truncated},
		{name: "both empty", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SubagentTaskTitle(tc.title, tc.prompt)
			if got != tc.want {
				t.Fatalf("SubagentTaskTitle(%q, %q) = %q, want %q", tc.title, tc.prompt, got, tc.want)
			}
		})
	}
	// The truncation itself: content within the byte budget plus the
	// ellipsis, never mid-rune.
	if n := len(strings.TrimSuffix(truncated, "…")); n > SubagentTaskTitleMaxBytes {
		t.Fatalf("truncated title keeps %d bytes, over the %d bound: %q", n, SubagentTaskTitleMaxBytes, truncated)
	}
	if !utf8.ValidString(truncated) {
		t.Fatalf("truncated title split a rune: %q", truncated)
	}
	if !strings.HasSuffix(truncated, "…") {
		t.Fatalf("truncated title must end in the ellipsis: %q", truncated)
	}
	// A title is used as given even when the prompt is longer.
	if got := SubagentTaskTitle("short", long); got != "short" {
		t.Fatalf("title must win over the prompt, got %q", got)
	}
}

// SubagentCallFromStep is the one derivation of a subagent_* call's card
// facts; the table walks every tool at its two states — input only, and the
// settled result the model received — including the execution clock each
// result does and does not carry.
func TestSubagentCallFromStep(t *testing.T) {
	t.Parallel()
	const started = event.RunEventToolStarted
	const completed = event.RunEventToolCompleted
	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return string(b)
	}
	// One HistoryEntry as the record-bearing tools return it.
	record := func(status string, finished int64) map[string]any {
		return map[string]any{
			"agent_id": "agent-7", "agent_kind": "typed", "task_id": "task-7",
			"run_id": "run-7", "parent_run_id": "parent-1", "session_id": "session-1",
			"worker_session_id": "worker-1", "task_index": 2, "execution_id": "exec-7",
			"title": "Extend the ledger", "task": "the whole brief",
			"status": status, "error": "", "started_at": 1700000000,
			"updated_at": finished, "finished_at": finished,
			"agent_type": "general-purpose", "runtime_kind": "typed_subagent",
		}
	}
	failedRecord := func() map[string]any {
		m := record("failed", 1700000090)
		m["error"] = "provider refused the request"
		return m
	}
	runInput := map[string]any{"title": "Fix the parser", "task": "the whole prompt", "subagent_type": "explore"}
	sendInput := map[string]any{"title": "Async fix", "task": "the whole prompt", "subagent_type": "general-purpose"}
	queryInput := func() map[string]any { return map[string]any{"task_id": "task-7"} }
	fanoutInput := map[string]any{
		"max_parallel": 2,
		"tasks": []any{
			map[string]any{"title": "First", "prompt": "brief one", "subagent_type": "explore"},
			map[string]any{"prompt": "untitled prompt first line\nsecond line", "subagent_type": "general-purpose"},
			map[string]any{"title": "Third", "prompt": "brief three"},
		},
	}
	toolCall := func(kind, tool string, input map[string]any, result string) StepEvent {
		evt := StepEvent{Kind: kind, ToolName: tool, Input: input}
		if result != "" {
			evt.Output = map[string]any{"output": result}
		}
		return evt
	}
	cases := []struct {
		name string
		evt  StepEvent
		want *event.SubagentCall
	}{
		{
			name: "run started",
			evt:  toolCall(started, "subagent_run", runInput, ""),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{{
				Index: 0, Title: "Fix the parser", AgentType: "explore", Status: "waiting",
			}}},
		},
		{
			name: "run ok",
			evt: toolCall(completed, "subagent_run", runInput, mustJSON(map[string]any{
				"agent_id": "agent-9", "task_id": "task-9", "run_id": "run-9", "parent_run_id": "parent-1",
				"session_id": "session-1", "query_source": "q", "status": "ok", "output": "answer",
				"finished_at": 1700000060, "agent_type": "explore", "agent_kind": "typed",
				"runtime_kind": "typed_subagent", "definition_source": "built-in",
				"one_shot": false, "continuable": true,
			})),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-9", Title: "Fix the parser", AgentType: "explore",
				Status: "done", ExecutionID: "run-9", FinishedAt: 1700000060,
			}}},
		},
		{
			name: "run skipped",
			evt:  toolCall(completed, "subagent_run", runInput, mustJSON(map[string]any{"status": "skipped", "error": "skipped: empty prompt"})),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{{
				Index: 0, Title: "Fix the parser", AgentType: "explore",
				Status: "skipped", Error: "skipped: empty prompt",
			}}},
		},
		{
			name: "fanout started",
			evt:  toolCall(started, "subagent_fanout", fanoutInput, ""),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "waiting"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "waiting"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "waiting"},
			}},
		},
		{
			name: "fanout settled",
			evt: toolCall(completed, "subagent_fanout", fanoutInput, mustJSON(map[string]any{
				"summary": map[string]any{"total": 3, "succeed": 1, "failed": 2, "finished": 1700000060},
				"results": []any{
					map[string]any{"index": 0, "task": "brief one", "subagent_type": "explore", "output": "done", "ok": true},
					map[string]any{"index": 1, "task": "untitled", "error": "skipped: empty prompt", "ok": false},
					map[string]any{"index": 2, "task": "brief three", "error": "provider refused", "ok": false},
				},
			})),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "done"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "skipped", Error: "skipped: empty prompt"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "failed", Error: "provider refused"},
			}},
		},
		{
			name: "fanout skipped by fail_fast",
			evt: toolCall(completed, "subagent_fanout", fanoutInput, mustJSON(map[string]any{
				"summary": map[string]any{"total": 3, "succeed": 0, "failed": 3, "finished": 1700000060},
				"results": []any{
					map[string]any{"index": 0, "task": "brief one", "error": "skipped due to fail_fast", "ok": false},
				},
			})),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "skipped", Error: "skipped due to fail_fast"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "waiting"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "waiting"},
			}},
		},
		{
			name: "fanout settled from the results sidecar beside plain text",
			evt: StepEvent{Kind: completed, ToolName: "subagent_fanout", Input: fanoutInput,
				Output: map[string]any{
					"output": "3 tasks 1 ok 2 failed 9s\n\n## [1/3] First ok task_id=subagent-a\n…\n\n## [2/3] untitled prompt first line cancelled task_id=subagent-b\nerror: stopped\n\n## [3/3] Third failed task_id=subagent-c\nerror: provider refused",
					"results": []map[string]any{
						{"index": 0, "ok": true, "status": "", "error": ""},
						{"index": 1, "ok": false, "status": "cancelled", "error": "stopped"},
						{"index": 2, "ok": false, "status": "", "error": "provider refused"},
					},
				}},
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "done"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "cancelled", Error: "stopped"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "failed", Error: "provider refused"},
			}},
		},
		{
			name: "fanout sidecar after a serialization round-trip still settles",
			evt: StepEvent{Kind: completed, ToolName: "subagent_fanout", Input: fanoutInput,
				Output: map[string]any{
					"output": "2 tasks 1 ok 1 failed 4s",
					"results": []any{
						map[string]any{"index": 0, "ok": true, "status": "", "error": ""},
						map[string]any{"index": 1, "ok": false, "status": "", "error": "skipped due to fail_fast"},
					},
				}},
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "done"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "skipped", Error: "skipped due to fail_fast"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "waiting"},
			}},
		},
		{
			name: "send started",
			evt:  toolCall(started, "subagent_send", sendInput, ""),
			want: &event.SubagentCall{Verb: "send", Tasks: []event.SubagentCallTask{{
				Index: 0, Title: "Async fix", AgentType: "general-purpose", Status: "waiting",
			}}},
		},
		{
			name: "send accepted",
			evt: toolCall(completed, "subagent_send", sendInput, mustJSON(map[string]any{
				"agent_id": "agent-8", "task_id": "task-8", "run_id": "run-8", "parent_run_id": "parent-1",
				"session_id": "session-1", "worker_session_id": "worker-8", "query_source": "q",
				"status": "running", "started_at": 1700000000, "agent_kind": "typed",
				"agent_type": "general-purpose", "runtime_kind": "typed_subagent",
			})),
			want: &event.SubagentCall{Verb: "send", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-8", Title: "Async fix", AgentType: "general-purpose",
				Status: "running", ExecutionID: "run-8", StartedAt: 1700000000,
			}}},
		},
		{
			name: "send skipped",
			evt:  toolCall(completed, "subagent_send", sendInput, mustJSON(map[string]any{"status": "skipped", "error": "skipped: empty prompt"})),
			want: &event.SubagentCall{Verb: "send", Tasks: []event.SubagentCallTask{{
				Index: 0, Title: "Async fix", AgentType: "general-purpose",
				Status: "skipped", Error: "skipped: empty prompt",
			}}},
		},
		{
			name: "continue started",
			evt:  toolCall(started, "subagent_continue", map[string]any{"task_id": "task-7", "message": "go on"}, ""),
			want: &event.SubagentCall{Verb: "continue", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
		{
			name: "continue settled",
			evt:  toolCall(completed, "subagent_continue", map[string]any{"task_id": "task-7", "message": "go on"}, mustJSON(map[string]any{"record": record("ok", 1700000060)})),
			want: &event.SubagentCall{Verb: "continue", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "done", ExecutionID: "exec-7", StartedAt: 1700000000, FinishedAt: 1700000060,
			}}},
		},
		{
			name: "status started",
			evt:  toolCall(started, "subagent_status", queryInput(), ""),
			want: &event.SubagentCall{Verb: "status", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
		{
			// A status written after the live progress joined it: the record
			// travels under its own key, and the card settles from it.
			name: "status settled carries the record beside the progress",
			evt: toolCall(completed, "subagent_status", queryInput(), mustJSON(map[string]any{
				"record":   record("running", 0),
				"progress": map[string]any{"phase": "running", "steps": 3},
			})),
			want: &event.SubagentCall{Verb: "status", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "running", ExecutionID: "exec-7", StartedAt: 1700000000,
			}}},
		},
		{
			// A status row recorded before the progress existed is the record
			// itself, and a replayed transcript of it still renders.
			name: "status settled of an older row is the record itself",
			evt:  toolCall(completed, "subagent_status", queryInput(), mustJSON(record("running", 0))),
			want: &event.SubagentCall{Verb: "status", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "running", ExecutionID: "exec-7", StartedAt: 1700000000,
			}}},
		},
		{
			name: "wait started",
			evt:  toolCall(started, "subagent_wait", queryInput(), ""),
			want: &event.SubagentCall{Verb: "wait", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
		{
			name: "wait timed out still running",
			evt:  toolCall(completed, "subagent_wait", queryInput(), mustJSON(map[string]any{"record": record("running", 0), "timed_out": true})),
			want: &event.SubagentCall{Verb: "wait", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "running", TimedOut: true, ExecutionID: "exec-7", StartedAt: 1700000000,
			}}},
		},
		{
			name: "wait ended within the timeout",
			evt:  toolCall(completed, "subagent_wait", queryInput(), mustJSON(map[string]any{"record": failedRecord()})),
			want: &event.SubagentCall{Verb: "wait", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "failed", Error: "provider refused the request",
				ExecutionID: "exec-7", StartedAt: 1700000000, FinishedAt: 1700000090,
			}}},
		},
		{
			name: "close started",
			evt:  toolCall(started, "subagent_close", queryInput(), ""),
			want: &event.SubagentCall{Verb: "close", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
		{
			name: "close with record",
			evt:  toolCall(completed, "subagent_close", queryInput(), mustJSON(map[string]any{"status": "cancel_requested", "record": record("running", 0)})),
			want: &event.SubagentCall{Verb: "close", Tasks: []event.SubagentCallTask{{
				Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
				Status: "running", StopRequested: true, ExecutionID: "exec-7", StartedAt: 1700000000,
			}}},
		},
		{
			name: "close without record keeps the input key",
			evt:  toolCall(completed, "subagent_close", queryInput(), mustJSON(map[string]any{"status": "cancel_requested"})),
			want: &event.SubagentCall{Verb: "close", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7", StopRequested: true}}},
		},
		{
			name: "list started",
			evt:  toolCall(started, "subagent_list", map[string]any{"limit": 5}, ""),
			want: &event.SubagentCall{Verb: "list"},
		},
		{
			name: "list settled",
			evt: toolCall(completed, "subagent_list", map[string]any{"limit": 5}, mustJSON(map[string]any{
				"records": []any{record("ok", 1700000060), failedRecord()},
			})),
			want: &event.SubagentCall{Verb: "list", Tasks: []event.SubagentCallTask{
				{
					Index: 0, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
					Status: "done", ExecutionID: "exec-7", StartedAt: 1700000000, FinishedAt: 1700000060,
				},
				{
					Index: 1, Key: "task-7", Title: "Extend the ledger", AgentType: "general-purpose",
					Status: "failed", Error: "provider refused the request",
					ExecutionID: "exec-7", StartedAt: 1700000000, FinishedAt: 1700000090,
				},
			}},
		},
		{
			name: "list empty",
			evt:  toolCall(completed, "subagent_list", map[string]any{"limit": 5}, mustJSON(map[string]any{"records": []any{}})),
			want: &event.SubagentCall{Verb: "list", Tasks: []event.SubagentCallTask{}},
		},
		{
			name: "fork dispatch types itself fork",
			evt:  toolCall(started, "subagent_run", map[string]any{"task": "fork line one\nmore"}, ""),
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{{
				Index: 0, Title: "fork line one", AgentType: "fork", Status: "waiting",
			}}},
		},
		{
			name: "call error fails every task without its own reason",
			evt:  StepEvent{Kind: completed, ToolName: "subagent_fanout", Input: fanoutInput, Error: "boom"},
			want: &event.SubagentCall{Verb: "run", Tasks: []event.SubagentCallTask{
				{Index: 0, Title: "First", AgentType: "explore", Status: "failed"},
				{Index: 1, Title: "untitled prompt first line", AgentType: "general-purpose", Status: "failed"},
				{Index: 2, Title: "Third", AgentType: "fork", Status: "failed"},
			}},
		},
		{
			name: "result in an unknown shape leaves the status unsaid",
			evt:  toolCall(completed, "subagent_status", queryInput(), "not json at all"),
			want: &event.SubagentCall{Verb: "status", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
		{
			name: "result object without the tool's shape leaves the status unsaid",
			evt:  toolCall(completed, "subagent_wait", queryInput(), mustJSON(map[string]any{"something": "else"})),
			want: &event.SubagentCall{Verb: "wait", Tasks: []event.SubagentCallTask{{Index: 0, Key: "task-7"}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SubagentCallFromStep(tc.evt)
			if !ok {
				t.Fatalf("SubagentCallFromStep said no for %q", tc.evt.ToolName)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("facts =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
	if _, ok := SubagentCallFromStep(StepEvent{Kind: completed, ToolName: "read_file"}); ok {
		t.Fatal("a non-subagent tool must have no SubagentCall")
	}
}

// Every subagent_* tool result carries a dispatch prompt or a full record
// (task text, output) the model needs but a card must never show: the prompt
// and the subagent's answer belong to the subagent's own view, and no surface
// may render raw JSON. This pins the body, the summary and the invocation
// label of all eight tools to facts only.
func TestSubagentLifecycleToolsNeverShowJSON(t *testing.T) {
	t.Parallel()
	const secret = "SECRET-PROMPT-TEXT"
	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		return string(b)
	}
	// One realistic HistoryEntry as the tools return it (subagent_status is
	// the bare record; wait/continue/close wrap it; list wraps several).
	record := map[string]any{
		"agent_id": "agent-1", "agent_kind": "typed", "task_id": "task-1",
		"run_id": "run-1", "parent_run_id": "parent-1", "session_id": "session-1",
		"worker_session_id": "worker-1", "task_index": 2, "execution_id": "exec-1",
		"title": "Check the exports", "task": secret + "\nsecond line of the brief",
		"status": "ok", "output": "found auth.go:12", "started_at": 1700000000,
		"updated_at": 1700000060, "finished_at": 1700000060,
		"agent_type": "general-purpose", "runtime_kind": "typed_subagent",
	}
	cases := []struct {
		tool  string
		input map[string]any
		// result is the JSON string the tool returned to the model.
		result string
	}{
		{
			tool: "subagent_send",
			input: map[string]any{
				"title": "Ship the card facts", "task": secret,
				"subagent_type": "general-purpose",
			},
			result: mustJSON(map[string]any{
				"agent_id": "agent-1", "task_id": "task-1", "run_id": "run-1",
				"parent_run_id": "parent-1", "session_id": "session-1",
				"worker_session_id": "worker-1", "query_source": "agent:builtin:typed",
				"status": "running", "started_at": 1700000000, "agent_kind": "typed",
				"agent_type": "general-purpose", "runtime_kind": "typed_subagent",
			}),
		},
		{
			tool:   "subagent_status",
			input:  map[string]any{"task_id": "task-1"},
			result: mustJSON(record),
		},
		{
			tool:   "subagent_wait",
			input:  map[string]any{"task_id": "task-1", "timeout_ms": 5000},
			result: mustJSON(map[string]any{"record": record, "timed_out": true}),
		},
		{
			tool:   "subagent_continue",
			input:  map[string]any{"task_id": "task-1", "message": "keep going"},
			result: mustJSON(map[string]any{"record": record}),
		},
		{
			tool:   "subagent_close",
			input:  map[string]any{"task_id": "task-1"},
			result: mustJSON(map[string]any{"status": "cancel_requested", "record": record}),
		},
		{
			tool:   "subagent_list",
			input:  map[string]any{"limit": 5},
			result: mustJSON(map[string]any{"records": []any{record}}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			evt := StepEvent{
				Kind:     event.RunEventToolCompleted,
				ToolName: tc.tool,
				Input:    tc.input,
				Output:   map[string]any{"output": tc.result},
			}
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			if strings.Contains(body, "{") || strings.Contains(body, `"agent_id"`) || strings.Contains(body, secret) {
				t.Fatalf("%s body leaked raw facts: %q", tc.tool, body)
			}
			summary := SummarizeToolStep(evt)
			if strings.Contains(summary, "{") || strings.Contains(summary, secret) {
				t.Fatalf("%s summary leaked raw facts: %q", tc.tool, summary)
			}
			invocation := BuildToolMeta(evt).Invocation
			if strings.Contains(invocation, "{") || strings.Contains(invocation, secret) {
				t.Fatalf("%s invocation leaked raw facts: %q", tc.tool, invocation)
			}
		})
	}

	// The dispatching tools put the whole prompt in their result and their
	// input; the card body may name the task, never quote the prompt.
	dispatched := []struct {
		tool  string
		input map[string]any
	}{
		{
			tool: "subagent_run",
			input: map[string]any{
				"title": "One blocking task", "task": secret,
				"subagent_type": "general-purpose",
			},
		},
		{
			tool: "subagent_fanout",
			input: map[string]any{
				"max_parallel": 2,
				"tasks": []any{
					map[string]any{"title": "First", "prompt": secret, "subagent_type": "explore"},
					map[string]any{"title": "Second", "prompt": secret, "subagent_type": "explore"},
				},
			},
		},
	}
	for _, tc := range dispatched {
		t.Run(tc.tool, func(t *testing.T) {
			evt := StepEvent{
				Kind:     event.RunEventToolCompleted,
				ToolName: tc.tool,
				Input:    tc.input,
				Output: map[string]any{"output": mustJSON(map[string]any{
					"summary": map[string]any{"total": 1, "succeed": 1, "failed": 0, "finished": 1700000060},
					"results": []any{map[string]any{"index": 0, "task": secret, "subagent_type": "explore", "output": "done", "ok": true}},
				})},
			}
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			if strings.Contains(body, secret) {
				t.Fatalf("%s body leaked the dispatch prompt: %q", tc.tool, body)
			}
		})
	}
}

// trimBlankEdgeLines is the boundary-trim used on every multi-line tool
// payload. It must drop only the blank lines at either edge plus the last
// content line's trailing whitespace, and leave every content line otherwise
// byte-for-byte intact — most importantly the FIRST line's own indent.
func TestTrimBlankEdgeLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"keeps first-line indent", "  GET x\n  POST y\n", "  GET x\n  POST y"},
		{"drops blank edge lines", "\n\n  GET x\n\n\n", "  GET x"},
		{"trims last-line trailing space", "  GET x   \n", "  GET x"},
		{"keeps interior blank line", "a\n\nb", "a\n\nb"},
		{"all blank becomes empty", "   \n\t\n", ""},
		{"empty stays empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := trimBlankEdgeLines(tc.in); got != tc.want {
				t.Fatalf("trimBlankEdgeLines(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// The reported bug: the shell card's output body dropped the leading spaces of
// its first line, so a grep'd route table started two columns left of every
// later row. The payload here is byte-for-byte the gateway startup banner
// ("  %-8s%s" in pkg/gateway/serve_run.go).
func TestFormatShellStepKeepsFirstLineIndent(t *testing.T) {
	t.Parallel()
	routeTable := "  GET     /api/chat/sessions\n" +
		"  POST    /api/chat/sessions\n" +
		"  GET     /api/chat/sessions/:id\n"
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "grep -E '/api/chat' gw.log"},
		Output:   map[string]any{"stdout": routeTable, "exit_code": 0},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	wantFence := "```text\n" +
		"  GET     /api/chat/sessions\n" +
		"  POST    /api/chat/sessions\n" +
		"  GET     /api/chat/sessions/:id\n```"
	if !strings.Contains(body, wantFence) {
		t.Fatalf("stdout fence lost the first line's indent:\n%q", body)
	}
	assertPayloadLinesShareColumn(t, body, "/api/chat/sessions", 3)

	// Same shape on stderr.
	stderrEvt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "routing-probe"},
		Output:   map[string]any{"stderr": routeTable, "exit_code": 1},
	}
	stderrBody, _ := FormatToolStepResult(stderrEvt, DefaultMaxFormattedBody)
	if !strings.Contains(stderrBody, wantFence) {
		t.Fatalf("stderr fence lost the first line's indent:\n%q", stderrBody)
	}
	assertPayloadLinesShareColumn(t, stderrBody, "/api/chat/sessions", 3)
}

// A stdout or stderr line of ``` would close the three-backtick fence the
// card wraps it in, and everything after it would read as Markdown. The fence
// grows instead: the wrapper is longer than any backtick run inside.
func TestFormatShellStepFencesOutputThatHasFences(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "cat doc.md"},
		Output:   map[string]any{"stdout": "a\n```\nb", "stderr": "w\n```\n````\nx", "exit_code": 0},
	}
	body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	want := "stdout:\n\n````text\n" +
		"a\n" +
		"```\n" +
		"b\n" +
		"````"
	if !strings.Contains(body, want) {
		t.Fatalf("stdout block did not wrap its own fence in a longer one:\n%q", body)
	}
	wantStderr := "stderr:\n\n`````text\n" +
		"w\n" +
		"```\n" +
		"````\n" +
		"x\n" +
		"`````"
	if !strings.Contains(body, wantStderr) {
		t.Fatalf("stderr block did not out-grow its longest fence run:\n%q", body)
	}
}

// Every multi-line payload that is drawn line by line hit the same TrimSpace
// defect: only the first line lost its indent. One case per surface.
func TestToolBodiesKeepFirstLineIndent(t *testing.T) {
	t.Parallel()
	const payload = "  MARKER_ONE\n  MARKER_TWO\n"
	const want = "  MARKER_ONE\n  MARKER_TWO"
	cases := []struct {
		name     string
		toolName string
		input    map[string]any
		output   map[string]any
	}{
		{"shell stdout", "shell", map[string]any{"command": "probe"}, map[string]any{"stdout": payload}},
		{"shell stderr", "shell", map[string]any{"command": "probe"}, map[string]any{"stderr": payload}},
		{"generic stdout_preview", "generic_tool", nil, map[string]any{"stdout_preview": payload}},
		{"generic preview_text", "generic_tool", nil, map[string]any{"preview_text": payload}},
		{"lsp output", "lsp", map[string]any{"operation": "references"}, map[string]any{"output": payload}},
		{"retrieve_output body", "retrieve_output", nil, map[string]any{"output": payload}},
		{"intermediate_tool content", "intermediate_tool", map[string]any{"content": payload}, map[string]any{"content": payload}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evt := StepEvent{
				Kind:     event.RunEventToolCompleted,
				ToolName: tc.toolName,
				Input:    tc.input,
				Output:   tc.output,
			}
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			if !strings.Contains(body, want) {
				t.Fatalf("payload first line lost its indent:\n%q", body)
			}
		})
	}
}

// assertPayloadLinesShareColumn checks that every line containing marker puts
// it at the same column — the aligned-table property the fix restores.
func assertPayloadLinesShareColumn(t *testing.T, body, marker string, wantLines int) {
	t.Helper()
	cols := []int{}
	for _, line := range strings.Split(body, "\n") {
		if i := strings.Index(line, marker); i >= 0 {
			cols = append(cols, i)
		}
	}
	if len(cols) != wantLines {
		t.Fatalf("expected %d marker lines, got %d in:\n%q", wantLines, len(cols), body)
	}
	for _, c := range cols[1:] {
		if c != cols[0] {
			t.Fatalf("marker %q not column-aligned: %v in:\n%q", marker, cols, body)
		}
	}
}

// TestDeniedToolStepReadsAsTheRefusalEverywhere checks that DeniedToolStep's
// status, body, summary and event identity all agree with the display a
// denial result persists (DeniedToolDisplayBody), and that its canonical
// event id is distinct from the "awaiting approval" completion it answers —
// otherwise the idempotent event log would drop the refusal as a duplicate.
func TestDeniedToolStepReadsAsTheRefusalEverywhere(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		toolName string
		input    map[string]any
		feedback string
		wantBody string
	}{
		{name: "exit with feedback", toolName: "exit_plan_mode", feedback: "split milestones", wantBody: "split milestones"},
		{name: "exit without feedback", toolName: "exit_plan_mode", feedback: "", wantBody: "(no output)"},
		{name: "request_permissions", toolName: "request_permissions", feedback: "", wantBody: "The user did not approve the requested permissions"},
		{
			name:     "user_interaction",
			toolName: "user_interaction",
			input: map[string]any{"questions": []any{
				map[string]any{
					"header":   "轮询方案",
					"question": "最多等待多久？",
					"options":  []any{map[string]any{"label": "60 秒"}, map[string]any{"label": "15 秒"}},
				},
			}},
			// The engine's clarify instruction: the card must not print it.
			feedback: "The user wants to clarify these questions.",
			wantBody: "最多等待多久？ (60 秒 / 15 秒)",
		},
		{name: "shell", toolName: "shell", feedback: "no", wantBody: ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			evt := DeniedToolStep("call-1", tc.toolName, tc.input, tc.feedback)
			meta := BuildToolMeta(evt)
			if got := meta.Status; got != "denied" {
				t.Fatalf("status = %q, want %q", got, "denied")
			}
			if tc.toolName == "user_interaction" && meta.DenyFeedback != "" {
				t.Fatalf("a declined ask's card must not carry its clarify text, got %q", meta.DenyFeedback)
			}
			body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
			if body != tc.wantBody {
				t.Fatalf("body = %q, want %q", body, tc.wantBody)
			}
			if summary := SummarizeToolStep(evt); summary != "" {
				t.Fatalf("summary = %q, want empty", summary)
			}
			runEvt, ok := RunEventFromStep(context.Background(), "s1", "r1", "tui", evt)
			if !ok {
				t.Fatal("RunEventFromStep returned ok=false for a denied step")
			}
			wantID := "tool:r1:call-1:tool_call_completed:denied"
			if runEvt.ID != wantID {
				t.Fatalf("event id = %q, want %q", runEvt.ID, wantID)
			}
			var payload event.ToolCallCompletedPayload
			if err := json.Unmarshal(runEvt.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if payload.ToolMeta.Status != "denied" {
				t.Fatalf("payload tool_meta.status = %q, want %q", payload.ToolMeta.Status, "denied")
			}
			if payload.DisplayBody != tc.wantBody {
				t.Fatalf("payload display_body = %q, want %q", payload.DisplayBody, tc.wantBody)
			}
			if payload.Summary != "" {
				t.Fatalf("payload summary = %q, want empty", payload.Summary)
			}
		})
	}

	// The "awaiting approval" completion frame for the same StepID gets a
	// different event id than the denied completion that answers it.
	awaiting := StepEvent{
		Kind: StepKindToolCompleted, StepID: "call-1", ToolName: "exit_plan_mode",
		ActionID: "act-1", ActionKind: "exit_plan_mode",
		Output: map[string]any{"requires_action": true},
	}
	awaitingEvt, ok := RunEventFromStep(context.Background(), "s1", "r1", "tui", awaiting)
	if !ok {
		t.Fatal("RunEventFromStep returned ok=false for the awaiting-approval frame")
	}
	wantAwaitingID := "tool:r1:call-1:tool_call_completed"
	if awaitingEvt.ID != wantAwaitingID {
		t.Fatalf("awaiting-approval event id = %q, want %q", awaitingEvt.ID, wantAwaitingID)
	}
	deniedEvt, ok := RunEventFromStep(context.Background(), "s1", "r1", "tui", DeniedToolStep("call-1", "exit_plan_mode", map[string]any{}, "split milestones"))
	if !ok {
		t.Fatal("RunEventFromStep returned ok=false for the denied frame")
	}
	if deniedEvt.ID == awaitingEvt.ID {
		t.Fatalf("denied event id %q collides with awaiting-approval event id", deniedEvt.ID)
	}
}

// A declined question's body is the questions as they were asked, and the same
// body comes out of the model's arguments and out of the stored form payload:
// a live card reads one shape, a replayed row the other.
func TestUserInteractionDeniedBodyReadsBothShapes(t *testing.T) {
	modelArgs := map[string]any{"questions": []any{
		map[string]any{
			"header":   "轮询方案",
			"question": "最多等待多久？",
			"options":  []any{map[string]any{"label": "60 秒"}, map[string]any{"label": "15 秒"}},
		},
		map[string]any{
			"header":   "等待上限",
			"question": "安装失败时如何回报？",
			"options":  []any{map[string]any{"label": "原始报错"}, map[string]any{"label": "结构化错误"}},
		},
	}}
	formPayload := map[string]any{"questions": []any{
		map[string]any{
			"id":      "轮询方案",
			"prompt":  "最多等待多久？",
			"options": []any{map[string]any{"id": "60 秒", "label": "60 秒"}, map[string]any{"id": "15 秒", "label": "15 秒"}},
		},
		map[string]any{
			"id":      "等待上限",
			"prompt":  "安装失败时如何回报？",
			"options": []any{map[string]any{"id": "原始报错", "label": "原始报错"}, map[string]any{"id": "结构化错误", "label": "结构化错误"}},
		},
	}}
	want := "最多等待多久？ (60 秒 / 15 秒)\n安装失败时如何回报？ (原始报错 / 结构化错误)"
	if got := userInteractionDeclinedBody(modelArgs); got != want {
		t.Fatalf("model-argument shape body = %q, want %q", got, want)
	}
	if got := userInteractionDeclinedBody(formPayload); got != want {
		t.Fatalf("stored-form shape body = %q, want %q", got, want)
	}
	// An option-less question still names the question itself; a call with no
	// readable question leaves the card on the ordinary empty-body path.
	if got := userInteractionDeclinedBody(map[string]any{"questions": []any{
		map[string]any{"header": "h", "question": "no options here"},
	}}); got != "no options here" {
		t.Fatalf("option-less body = %q, want %q", got, "no options here")
	}
	if got := userInteractionDeclinedBody(map[string]any{}); got != "" {
		t.Fatalf("empty input body = %q, want empty", got)
	}
	// A question's text has no length bound, so the body is clamped at the
	// shared display limit rather than handed to the viewport whole.
	long := strings.Repeat("敌", DefaultMaxFormattedBody)
	if got := userInteractionDeclinedBody(map[string]any{"questions": []any{
		map[string]any{"header": "h", "question": long},
	}}); len(got) >= len(long) {
		t.Fatalf("an oversized question must be clamped, got %d bytes", len(got))
	}
}

// The clarify text is Claude Code's AskUserQuestion feedback, verbatim for the
// instruction, with the questions as asked and whatever the person had already
// answered.
func TestAskClarifyReasonSpeaksClaudeCodeWords(t *testing.T) {
	const head = "The user wants to clarify these questions.\n" +
		"    This means they may have additional information, context or questions for you.\n" +
		"    Take their response into account and then reformulate the questions if appropriate.\n" +
		"    Start by asking them what they would like to clarify.\n" +
		"\n" +
		"    Questions asked:"
	form := state.AskForm{Questions: []state.AskQuestion{
		{ID: "single", Prompt: "Pick one", Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}},
		{ID: "chosen", Prompt: "Already chosen", Options: []state.AskOption{{ID: "a", Label: "Alpha"}}},
		{ID: "typed", Prompt: "Typed instead", Options: []state.AskOption{{ID: "a", Label: "Alpha"}}},
		{ID: "multi", Prompt: "Pick many", AllowMultiple: true, Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}},
	}}
	answers := state.AskAnswer{Answers: []state.AskAnswerItem{
		{QuestionID: "chosen", OptionIDs: []string{"a"}},
		{QuestionID: "typed", OptionIDs: []string{"a"}, OtherText: "write this instead"},
		{QuestionID: "multi", OptionIDs: []string{"a", "b"}, OtherText: "and this"},
	}}
	want := head +
		"\n- \"Pick one\"\n  (No answer provided)" +
		"\n- \"Already chosen\"\n  Answer: Alpha" +
		// A single-select's free text replaces the selection, as in Claude.
		"\n- \"Typed instead\"\n  Answer: write this instead" +
		// A multi-select keeps its Other text, which Claude drops on purpose:
		// what the person typed must reach the model.
		"\n- \"Pick many\"\n  Answer: Alpha, Beta, and this"
	if got := AskClarifyReason(form, answers); got != want {
		t.Fatalf("clarify reason = %q, want %q", got, want)
	}
	// A form with no questions still returns the instruction: the model must
	// hear why its call was refused even when nothing can be listed.
	if got := AskClarifyReason(state.AskForm{}, state.AskAnswer{}); got != head {
		t.Fatalf("empty form reason = %q, want the instruction alone", got)
	}
}

// The exit-plan gate's wait paints no card on any surface: its approval prompt
// is the whole wait, and a canceled gate was abandoned to that same wait. The
// settled states still paint. A delivery is not withheld any more (owner
// 2026-12-02): its card paints in every state, as its head alone
// (TestToolStepHeadOnly).
func TestToolStepHoldsNoCard(t *testing.T) {
	for _, status := range []string{"running", "awaiting approval", "canceled"} {
		if !ToolStepHoldsNoCard("exit_plan_mode", status, "") {
			t.Fatalf("exit_plan_mode/%q must hold no card", status)
		}
	}
	// A refused gate draws its card only when the refusal carried the user's
	// own words: without them the surface already printed the confirmation
	// line ("✗ You canceled …") and a card would only repeat it.
	if !ToolStepHoldsNoCard("exit_plan_mode", "denied", "") {
		t.Fatal("an exit gate denied without words must hold no card")
	}
	if !ToolStepHoldsNoCard("exit_plan_mode", "denied", "   ") {
		t.Fatal("whitespace is not the user's words")
	}
	if ToolStepHoldsNoCard("exit_plan_mode", "denied", "split the milestones first") {
		t.Fatal("a gate refused in the user's own words keeps its card")
	}
	for _, tc := range []struct{ tool, status string }{
		{"exit_plan_mode", "completed"},
		{"exit_plan_mode", "failed"},
		{"shell", "running"},
		{"shell", "awaiting approval"},
		{"", "running"},
	} {
		if ToolStepHoldsNoCard(tc.tool, tc.status, "") {
			t.Fatalf("%s/%q paints its card", tc.tool, tc.status)
		}
	}
	// A delivery paints in every state, whatever spelling its name came in.
	for _, status := range []string{"running", "awaiting approval", "completed", "failed", "cancelled", "canceled", ""} {
		for _, name := range []string{"present_files", "Present_Files", "  PRESENT_FILES  ", "\tpresent_files\n"} {
			if ToolStepHoldsNoCard(name, status, "") {
				t.Fatalf("%s/%q paints its card: a delivery is never withheld", name, status)
			}
		}
	}
}

// TestToolStepHeadOnly pins the delivery card's shape: a present_files call
// is drawn as its head alone on every surface — no output area, whatever its
// body — and no other call is.
func TestToolStepHeadOnly(t *testing.T) {
	for _, name := range []string{"present_files", "Present_Files", "  PRESENT_FILES  ", "\tpresent_files\n"} {
		if !ToolStepHeadOnly(name) {
			t.Fatalf("%q is a head-only card: the name is normalized", name)
		}
	}
	for _, name := range []string{"", "shell", "read_file", "exit_plan_mode", "present_file", "present_files_x"} {
		if ToolStepHeadOnly(name) {
			t.Fatalf("%q is not a head-only card", name)
		}
	}
}

// TestCanceledStepSaysItWasStopped pins the third rule: a call a stop settled
// as canceled reports "canceled" and says a sentence about the stop, never the
// executor's error text. Its Error field is untouched — the audit and the model
// still see what the tool reported.
func TestCanceledStepSaysItWasStopped(t *testing.T) {
	for _, toolName := range []string{"shell", "read_file", "skill"} {
		evt := StepEvent{
			Kind:     StepKindToolCompleted,
			ToolName: toolName,
			Input:    map[string]any{"command": "sleep 30", "file_path": "/tmp/x.go", "name": "plan"},
			Error:    "tool " + toolName + ": context canceled",
			Canceled: true,
		}
		if got := stepStatusLabel(evt); got != "canceled" {
			t.Fatalf("%s: status = %q, want canceled", toolName, got)
		}
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		if body != StoppedCallDisplayBody {
			t.Fatalf("%s: body = %q, want %q", toolName, body, StoppedCallDisplayBody)
		}
		if strings.Contains(body, "context canceled") {
			t.Fatalf("%s: the body must not hand the executor's error text to the reader: %q", toolName, body)
		}
	}

	// A timeout is not a stop: it stays a failure, with its own text.
	timedOut := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "sleep 30"},
		Error:    "tool shell: context deadline exceeded",
	}
	if got := stepStatusLabel(timedOut); got != "failed" {
		t.Fatalf("a timeout = %q, want failed", got)
	}
	body, _ := FormatToolStepResult(timedOut, DefaultMaxFormattedBody)
	if !strings.Contains(body, "context deadline exceeded") {
		t.Fatalf("a timeout keeps its own reason: %q", body)
	}
}

func TestSummarizeToolStepNamesAReadImage(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/shots/shot.png"},
		Output: map[string]any{
			"preview_kind": "image",
			"abs_path":     "/tmp/shots/shot.png",
			"image_bytes":  1536,
			"image_width":  12,
			"image_height": 8,
			"result_lines": 0,
		},
	})
	if !strings.Contains(got, "image") {
		t.Fatalf("summary=%q want it to name the image", got)
	}
	if !strings.Contains(got, "1.5 KB") {
		t.Fatalf("summary=%q want the encoded byte count", got)
	}
	if strings.Contains(got, "lines") {
		t.Fatalf("summary=%q must not claim a line range for an image", got)
	}
}

func TestSummarizeToolStepNamesAReadPDF(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/docs/report.pdf"},
		Output: map[string]any{
			"preview_kind":   "image",
			"abs_path":       "/tmp/state/tool-outputs/pdf-call-1-p1.png",
			"file_path":      "/tmp/docs/report.pdf",
			"image_bytes":    1536,
			"image_width":    1240,
			"image_height":   1754,
			"pdf_page_count": 12,
			"pdf_rendered":   5,
			"pdf_pages":      []int{1, 2, 3, 4, 5},
			"result_lines":   0,
		},
	})
	for _, want := range []string{"report.pdf", "PDF 12 pages", "rendered pages 1-5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary=%q want it to name %q", got, want)
		}
	}
	if strings.Contains(got, "image ") {
		t.Fatalf("summary=%q must name the PDF, not the fixed image wording", got)
	}
}

// TestSummarizePdfStepNamesRealRange pins that the card summary reads the real
// page numbers from pdf_pages instead of assuming the window starts at page 1.
func TestSummarizePdfStepNamesRealRange(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/docs/report.pdf"},
		Output: map[string]any{
			"preview_kind":   "image",
			"abs_path":       "/tmp/state/tool-outputs/pdf-call-1-p9.png",
			"file_path":      "/tmp/docs/report.pdf",
			"image_bytes":    1536,
			"image_width":    1240,
			"image_height":   1754,
			"pdf_page_count": 12,
			"pdf_rendered":   3,
			"pdf_pages":      []int{9, 10, 11},
			"result_lines":   0,
		},
	})
	for _, want := range []string{"report.pdf", "PDF 12 pages", "rendered pages 9-11"} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary=%q want it to name %q", got, want)
		}
	}
}

// TestSummarizePdfEmptyReadHasNoRenderSegment pins the empty-read card: a PDF
// read that rendered nothing carries no image preview keys, and its summary is
// just the document and its true page count — no render segment.
func TestSummarizePdfEmptyReadHasNoRenderSegment(t *testing.T) {
	t.Parallel()
	got := SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/docs/report.pdf"},
		Output: map[string]any{
			"file_path":      "/tmp/docs/report.pdf",
			"preview_text":   "pdf /tmp/docs/report.pdf: no pages at 20-24 (the document has 12 pages)",
			"pdf_page_count": 12,
			"pdf_rendered":   0,
			"pdf_pages":      []int{},
			"result_lines":   0,
		},
	})
	for _, want := range []string{"report.pdf", "PDF 12 pages"} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary=%q want it to name %q", got, want)
		}
	}
	if strings.Contains(got, "rendered") {
		t.Fatalf("summary=%q must not claim a render segment for an empty read", got)
	}
}

func TestFormatToolStepResultImageBodyHasNoJSONDump(t *testing.T) {
	t.Parallel()
	evt := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/shots/shot.png"},
		Output: map[string]any{
			"preview_kind": "image",
			"abs_path":     "/tmp/shots/shot.png",
			"file_path":    "/tmp/shots/shot.png",
			"image_bytes":  1536,
			"image_width":  12,
			"image_height": 8,
			"image_scaled": true,
			"result_lines": 0,
		},
	}
	got, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if !strings.Contains(got, "/tmp/shots/shot.png") {
		t.Fatalf("body=%q want the path", got)
	}
	if !strings.Contains(got, "12x8") {
		t.Fatalf("body=%q want the pixel dimensions", got)
	}
	if !strings.Contains(got, "scaled") {
		t.Fatalf("body=%q want the scaled marker", got)
	}
	if strings.Contains(got, "preview_kind") {
		t.Fatalf("body=%q must be a one-liner, not a JSON dump", got)
	}
}

// The transcript keeps the question, not the twelve-character tab label. The
// answer is still found by header — that is what the result map is keyed by —
// so a payload whose question was never recorded still reads correctly.
func TestFormatUserInteractionResultPrintsTheQuestionNotTheHeader(t *testing.T) {
	t.Parallel()
	content := `{"answers":{"修法":{"selections":["一次性登录换 Cookie"]},"测试范围":{"selections":["只跑网关"]}}}`
	got, ok := FormatUserInteractionResult(content, map[string]any{
		"questions": []any{
			map[string]any{"header": "修法", "question": "401 的修法选哪一种？"},
			map[string]any{"header": "测试范围", "question": "这次要跑哪些测试？"},
		},
	})
	if !ok {
		t.Fatal("expected the answers to be recognized")
	}
	want := "401 的修法选哪一种？\n  → 一次性登录换 Cookie\n这次要跑哪些测试？\n  → 只跑网关"
	if got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
	for _, header := range []string{"修法", "测试范围"} {
		if strings.Contains(got, "\n"+header+"\n") || strings.HasPrefix(got, header+"\n") {
			t.Fatalf("body printed the tab label %q instead of the question: %q", header, got)
		}
	}
}

// A free-text answer is part of the answer, printed under the question that
// asked for it.
func TestFormatUserInteractionResultPrintsOtherUnderTheQuestion(t *testing.T) {
	t.Parallel()
	content := `{"answers":{"修法":{"other":"先加一行日志"}}}`
	got, ok := FormatUserInteractionResult(content, map[string]any{
		"questions": []any{map[string]any{"header": "修法", "question": "401 的修法选哪一种？"}},
	})
	if !ok {
		t.Fatal("expected the answer to be recognized")
	}
	if want := "401 的修法选哪一种？\n  → 先加一行日志"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

// RejectionText is the model-facing half of every refusal result this side of
// a delivered review, and its five shapes are the contract the runtime and
// both surfaces replay: verbatim, because the words are what the user's
// decision turns into for the model.
func TestRejectionTextMatchesClaudeCodeVerbatim(t *testing.T) {
	t.Parallel()
	const rejectedWithFeedback = "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). To tell you how to proceed, the user said:\nuse npm"
	if got := RejectionText(false, "use npm"); got != rejectedWithFeedback {
		t.Fatalf("primary + words = %q, want %q", got, rejectedWithFeedback)
	}
	const primaryNoWords = "Permission for this tool use was denied. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). Try a different approach or report the limitation to complete your task."
	if got := RejectionText(false, ""); got != primaryNoWords {
		t.Fatalf("primary, no words = %q, want %q", got, primaryNoWords)
	}
	const subagentWithFeedback = "Permission for this tool use was denied. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). The user said:\nuse npm"
	if got := RejectionText(true, "use npm"); got != subagentWithFeedback {
		t.Fatalf("subagent + words = %q, want %q", got, subagentWithFeedback)
	}
	if got := RejectionText(true, ""); got != primaryNoWords {
		t.Fatalf("subagent, no words = %q, want %q", got, primaryNoWords)
	}
	// The fifth shape: the user's words are trimmed, never echoed padded.
	if got := RejectionText(false, "  use npm \n"); got != rejectedWithFeedback {
		t.Fatalf("padded words = %q, want the trimmed sentence %q", got, rejectedWithFeedback)
	}
}

// RejectedStopText is what a primary agent's call refused without words
// receives, and the hidden key is what the calls behind it carry instead of a
// card. Both are contract text — asserted verbatim so neither drifts.
func TestRejectionStopContractText(t *testing.T) {
	t.Parallel()
	const stop = "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). STOP what you are doing and wait for the user to tell you how to proceed."
	if RejectedStopText != stop {
		t.Fatalf("RejectedStopText = %q, want %q", RejectedStopText, stop)
	}
	const hidden = "Not run — the user refused a call in this response and stopped the turn."
	if RejectionStoppedDisplayKey != hidden {
		t.Fatalf("RejectionStoppedDisplayKey = %q, want %q", RejectionStoppedDisplayKey, hidden)
	}
}

// A refused call's card shows the user's own words under the refusal; the
// words must survive the step → ToolMeta persistence, and stay empty for
// every call that was not refused.
func TestBuildToolMetaKeepsTheRefusalWords(t *testing.T) {
	t.Parallel()
	input := map[string]any{"file_path": "/w/a.go"}
	denied := DeniedToolStep("s1", "write_file", input, "复用 http_server.go")
	if !denied.Denied {
		t.Fatal("DeniedToolStep must mark the step denied")
	}
	if got := BuildToolMeta(denied).DenyFeedback; got != "复用 http_server.go" {
		t.Fatalf("DenyFeedback = %q, want the user's words verbatim", got)
	}
	ran := StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: "write_file",
		Input:    input,
		Output:   map[string]any{"turn_diff": map[string]any{"path": "/w/a.go", "added": 1, "deleted": 0}},
	}
	if got := BuildToolMeta(ran).DenyFeedback; got != "" {
		t.Fatalf("a call that ran carries no refusal words, got %q", got)
	}
}

// TestCardCorpus pins the card facts both surfaces draw from. The file in
// testdata is what the web's cardCorpus.test.ts reads, so a change on either
// side that the other cannot reproduce fails here — the same contract
// header_actions.json already holds for the action vocabulary.
//
// Every entry is the payload shape the gateway sends over /ws/chat for a
// settled tool call (server.go gatewayToolCompletedStepData + wsevents.go
// withStepHeader/withStepSummary): snake_case keys, the card facts read back
// from the very body the card shows. The cases are all synthetic — no real
// session ids, paths or secrets may ever enter this file.
func TestCardCorpus(t *testing.T) {
	golden := filepath.Join("testdata", "cards.json")
	cases := cardCorpusCases()
	got := make(map[string]any, len(cases))
	for name, c := range cases {
		got[name] = c.facts()
	}
	if os.Getenv("UPDATE_CARD_CORPUS") == "1" {
		b, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(golden, append(b, '\n'), 0o644))
	}
	raw, err := os.ReadFile(golden)
	require.NoError(t, err, "run with UPDATE_CARD_CORPUS=1 to write the corpus")
	var want any
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Equal(t, want, normalizeJSON(t, got),
		"card facts drifted from testdata/cards.json — 更新语料（UPDATE_CARD_CORPUS=1）并确认 frontend/src/lib/cardCorpus.test.ts 同步变红")
}

// normalizeJSON round-trips a value through JSON so a struct-laden map and the
// map decoded from the golden file compare as the same JSON tree: numbers on
// both sides become float64 and absent-vs-empty no longer fabricates a diff.
func normalizeJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

// cardCorpusInput is one corpus case's engine-side input: the step event the
// card is drawn from, plus the three facts only the caller knows — the working
// directory paths display relative to, the runtime's one-line summary and how
// long the call took. Everything else (meta, body, header, card facts) is
// derived, never hand-written, so the corpus can only hold what the engine
// really produces.
type cardCorpusInput struct {
	evt      StepEvent
	cwd      string
	summary  string
	duration time.Duration
}

// facts renders the case the way the gateway renders a completed tool step:
// BuildToolMeta for the card's structured facts, FormatToolStepResult for the
// display body, DisplayHeader/DisplayHeaderParts for the header, and the card
// facts read back from that very body — shell_card for a shell call,
// file_diff for an edit_file/write_file call (wsevents.go shellCardFor /
// fileDiffFor).
func (c cardCorpusInput) facts() map[string]any {
	meta := BuildToolMeta(c.evt)
	body, _ := FormatToolStepResult(c.evt, DefaultMaxFormattedBody)
	frame := DisplayFrame{
		Title:    c.evt.ToolName,
		Summary:  c.summary,
		Meta:     meta,
		Final:    true,
		Content:  body,
		Duration: c.duration,
	}
	data := map[string]any{
		"kind":      event.RunEventToolCompleted,
		"step_id":   c.evt.StepID,
		"tool_name": c.evt.ToolName,
		"tool_meta": meta,
	}
	if body != "" {
		data["display_body"] = body
	}
	if s := c.summary; s != "" {
		data["summary"] = s
	}
	if header := DisplayHeader(frame, c.cwd); header != "" {
		data["header"] = header
	}
	if parts := DisplayHeaderParts(frame, c.cwd); parts.Action != "" {
		data["header_parts"] = parts
	}
	if c.duration > 0 {
		data["duration_seconds"] = c.duration.Seconds()
	}
	if strings.EqualFold(strings.TrimSpace(c.evt.ToolName), "shell") {
		if card, ok := ParseShellCard(body); ok {
			data["shell_card"] = card
		}
	}
	if name := strings.ToLower(strings.TrimSpace(c.evt.ToolName)); name == "edit_file" || name == "write_file" {
		if diff, ok := ParseFileDiff(body); ok {
			data["file_diff"] = diff
		}
	}
	return data
}

// cardCorpusCases is the corpus itself: five settled cards spanning the shell
// family (ok, failed, truncated), the file-edit family, and a refusal with the
// user's own words (plan 154's regression). Inputs are synthetic; the golden
// file holds only what these functions derive from them.
func cardCorpusCases() map[string]cardCorpusInput {
	shellDone := func(stepID string, output map[string]any) StepEvent {
		return StepEvent{
			Kind:     event.RunEventToolCompleted,
			StepID:   stepID,
			ToolName: "shell",
			Input:    map[string]any{"command": "make"},
			Output:   output,
		}
	}
	return map[string]cardCorpusInput{
		"shell_local": {
			evt:      shellDone("step-shell-ok", map[string]any{"stdout": "hello\n", "exit_code": 0}),
			cwd:      "/w",
			summary:  "ran make",
			duration: 1500 * time.Millisecond,
		},
		"shell_failed": {
			// A non-zero exit is a settled call whose failure rides the card
			// facts themselves (exit_code, stderr) — the runtime reports no
			// Error for it, so the card stays a shell card.
			evt: shellDone("step-shell-fail", map[string]any{
				"stdout": "partial\n", "stderr": "no rule to make target 'x'\n", "exit_code": 2,
			}),
			cwd:      "/w",
			summary:  "ran make",
			duration: 300 * time.Millisecond,
		},
		"shell_truncated": {
			evt: shellDone("step-shell-trunc", map[string]any{
				"stdout": "x", "exit_code": 0,
				"stdout_omitted_bytes": 412000, "retrieve_id": 7,
			}),
			cwd:      "/w",
			summary:  "ran make",
			duration: 2 * time.Second,
		},
		"file_edit": {
			evt: StepEvent{
				Kind:     event.RunEventToolCompleted,
				StepID:   "step-edit-a",
				ToolName: "edit_file",
				Input:    map[string]any{"file_path": "/w/a.go"},
				Output: map[string]any{
					"turn_diff": map[string]any{
						"path": "a.go", "added": 2, "deleted": 1,
						"unified_diff": "@@ -1 +1 @@\n-a\n+b",
					},
				},
			},
			cwd:      "/w",
			summary:  "edited a.go",
			duration: 400 * time.Millisecond,
		},
		"denied_with_words": {
			evt: DeniedToolStep(
				"step-deny-1", "shell",
				map[string]any{"command": "rm -rf vendor"},
				"use git clean instead",
			),
			cwd:     "/w",
			summary: "refused rm -rf vendor",
		},
	}
}

// TestPlanOnlyMetadataSurvivesLiveAndReplay pins the projection chain a
// kept-plan exit's facts ride (plan 148): BuildToolMeta derives PlanOnly from
// the tool result, RunEventFromStep carries it on the canonical event's
// tool_meta, and the card header derives "Kept the plan" from it. An ordinary
// exit and a malformed result must both stay PlanOnly=false.
func TestPlanOnlyMetadataSurvivesLiveAndReplay(t *testing.T) {
	t.Parallel()
	planOnlyPayload := `{"mode":"agent","plan_file":"/tmp/plans/p/q3-board-report.md","plan_only":true,"message":"The user kept this plan as the deliverable and does not want it carried out now."}`
	planOnlyEvt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "exit_plan_mode",
		Output:   map[string]any{"output": planOnlyPayload},
	}
	meta := BuildToolMeta(planOnlyEvt)
	if !meta.PlanOnly {
		t.Fatalf("BuildToolMeta must mark a plan-only exit: %+v", meta)
	}
	ev, ok := RunEventFromStep(context.Background(), "s1", "r1", "test", planOnlyEvt)
	if !ok {
		t.Fatal("RunEventFromStep dropped the plan-only step")
	}
	var completed event.ToolCallCompletedPayload
	if err := json.Unmarshal(ev.Payload, &completed); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !completed.ToolMeta.PlanOnly {
		t.Fatalf("canonical event lost plan_only: %+v", completed.ToolMeta)
	}
	if action, _, _ := DisplayParts(DisplayFrame{Title: "exit_plan_mode", Final: true, Meta: meta}, ""); action != "Kept the plan" {
		t.Fatalf("card action=%q, want Kept the plan", action)
	}
	body, trunc := FormatToolStepResult(planOnlyEvt, DefaultMaxFormattedBody)
	if trunc || !strings.HasPrefix(body, "Kept the plan as the deliverable: /tmp/plans/p/q3-board-report.md") {
		t.Fatalf("plan-only body=%q trunc=%t", body, trunc)
	}

	// Ordinary exit: no plan_only anywhere.
	plainPayload := `{"mode":"agent","plan_file":"/tmp/plans/p/plan.md","message":"Exited plan mode. You can now make edits."}`
	plainMeta := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "exit_plan_mode", Output: map[string]any{"output": plainPayload}})
	if plainMeta.PlanOnly {
		t.Fatalf("ordinary exit must not be marked plan-only: %+v", plainMeta)
	}
	if action, _, _ := DisplayParts(DisplayFrame{Title: "exit_plan_mode", Final: true, Meta: plainMeta}, ""); action != "Exited plan mode" {
		t.Fatalf("ordinary exit action=%q", action)
	}

	// Malformed result: the fallback path cannot invent PlanOnly.
	badMeta := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "exit_plan_mode", Output: map[string]any{"output": "not json"}})
	if badMeta.PlanOnly {
		t.Fatalf("malformed result must not be marked plan-only: %+v", badMeta)
	}
}

// list_usable_models' card body is a readable roster — one line per model,
// the name a person reads with its thinking levels — never the raw JSON, and
// an empty list says why it is empty.
func TestListUsableModelsCard(t *testing.T) {
	roster := `{"models":[` +
		`{"id":"llm_a","provider":"zhipuai","model":"glm-5.3","current":true,"efforts":["low","medium","high"],"default_effort":"medium"},` +
		`{"id":"llm_b","provider":"qodercn","model":"DeepSeek-Flash","handed_off":true}` +
		`]}`
	answer, ok := ReadableToolAnswer("list_usable_models", roster, nil)
	require.True(t, ok)
	require.Equal(t,
		"glm-5.3 (zhipuai) — thinking: low, medium, high (default medium) (current)\n"+
			"DeepSeek-Flash (qodercn) (handed off)",
		answer.String())

	empty, ok := ReadableToolAnswer("list_usable_models", `{"models":[],"note":"No model is allowed for subagents you pick. Omit model to run on the conversation's model."}`, nil)
	require.True(t, ok)
	require.Equal(t, "No model is allowed for subagents you pick. Omit model to run on the conversation's model.", empty.String())

	// The live card's output envelope reads the same as a replayed row.
	live := "output:\n\n```json\n{\"output\":" + strconv.Quote(roster) + "}\n```"
	envelope, ok := ReadableToolAnswer("list_usable_models", live, nil)
	require.True(t, ok)
	require.Equal(t, answer.String(), envelope.String())

	// A replayed old-session row (endpoint, no efforts) degrades to its bare
	// "model (provider)" line.
	old := `{"models":[{"id":"llm_c","provider":"zhipuai","model":"glm-5.3","endpoint":"https://one.test/v1/chat/completions","current":false,"handed_off":false}]}`
	legacy, ok := ReadableToolAnswer("list_usable_models", old, nil)
	require.True(t, ok)
	require.Equal(t, "glm-5.3 (zhipuai)", legacy.String())
}

// The same roster as the TUI card's Markdown source: provider headings in
// first-seen order, one bullet per model label, thinking levels and the
// current/handed-off marks — and the row id, the LLM's dispatch argument,
// never on the page.
func TestFormatUsableModelsMarkdown(t *testing.T) {
	roster := `{"models":[` +
		`{"id":"llm_a","provider":"zhipuai","model":"glm-5.3","current":true,"efforts":["low","medium","high"],"default_effort":"medium"},` +
		`{"id":"llm_b","provider":"qodercn","model":"DeepSeek-Flash","handed_off":true},` +
		`{"id":"llm_c","provider":"zhipuai","model":"glm-5.3-flash"}` +
		`]}`
	want := "**zhipuai**\n" +
		"- glm-5.3 — thinking: low, medium, high (default medium) *(current)*\n" +
		"- glm-5.3-flash\n\n" +
		"**qodercn**\n" +
		"- DeepSeek-Flash *(handed off)*"
	got, ok := FormatUsableModelsMarkdown(roster)
	require.True(t, ok)
	require.Equal(t, want, got)
	for _, id := range []string{"llm_a", "llm_b", "llm_c"} {
		require.NotContains(t, got, id)
	}

	// An empty roster carries the note verbatim.
	empty, ok := FormatUsableModelsMarkdown(`{"models":[],"note":"No model is allowed for subagents you pick. Omit model to run on the conversation's model."}`)
	require.True(t, ok)
	require.Equal(t, "No model is allowed for subagents you pick. Omit model to run on the conversation's model.", empty)

	// A replayed old-session row (endpoint, no efforts) reads as its bare
	// label plus flags; the endpoint the engine dropped never comes back.
	old := `{"models":[{"id":"llm_c","provider":"zhipuai","model":"glm-5.3","endpoint":"https://one.test/v1/chat/completions","current":false,"handed_off":false}]}`
	got, ok = FormatUsableModelsMarkdown(old)
	require.True(t, ok)
	require.Equal(t, "**zhipuai**\n- glm-5.3", got)
	require.NotContains(t, got, "endpoint")

	// The live card's output envelope reads the same as a replayed row.
	live := "output:\n\n```json\n{\"output\":" + strconv.Quote(roster) + "}\n```"
	envelope, ok := FormatUsableModelsMarkdown(live)
	require.True(t, ok)
	require.Equal(t, want, envelope)

	for _, body := range []string{"not json", `{"foo":1}`, ""} {
		_, ok := FormatUsableModelsMarkdown(body)
		require.False(t, ok, "body %q", body)
	}
}

// A handed-off exit states where the plan went — the card says the model,
// not the tech-lead instructions, which are the model-facing contract's
// business and stay out of the card.
func TestHandedOffExitPlanModeStepNamesTheModel(t *testing.T) {
	t.Parallel()
	payload := `{"mode":"agent","plan_file":"/tmp/plans/p/plan.md",` +
		`"hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3"},` +
		`"message":"Exited plan mode. The user handed this plan to zhipuai/glm-5.3: dispatch one executor subagent on that model to carry it out in its own git worktree, then review its work. Do not implement the plan yourself."}`
	evt := StepEvent{Kind: StepKindToolCompleted, ToolName: "exit_plan_mode", Output: map[string]any{"output": payload}}
	body, trunc := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	if trunc || body != "Handed off to zhipuai/glm-5.3" {
		t.Fatalf("hand-off body=%q trunc=%t, want the model line", body, trunc)
	}
	// The self-execution wording never appears for a handed-off exit.
	if strings.Contains(body, "Exited plan mode") {
		t.Fatalf("hand-off body leaked the ordinary message: %q", body)
	}
}

func TestReadableToolAnswerDropsTheRowTheHeadNames(t *testing.T) {
	t.Parallel()
	started := `{"command":"npm run dev","id":3,"log":"/state/process/3.log","pid":42,"running":true}`
	startInput := map[string]any{"action": "start", "command": "npm run dev"}
	answer, ok := ReadableToolAnswer("process", started, startInput)
	require.True(t, ok)
	body := answer.String()
	require.NotContains(t, body, "npm run dev")
	for _, want := range []string{"Id: 3", "Log: /state/process/3.log", "Pid: 42", "Running: true"} {
		require.Contains(t, body, want)
	}

	// The generic formatter's envelope is the same card: the filter reads the
	// rows ReadToolAnswer resolved, not the raw content.
	enveloped := "output:\n```\n" + started + "\n```"
	answer, ok = ReadableToolAnswer("process", enveloped, startInput)
	require.True(t, ok)
	require.NotContains(t, answer.String(), "npm run dev")
	require.Contains(t, answer.String(), "Id: 3")

	// A log card's head names the command too, so the body keeps neither it nor
	// the id.
	logged := `{"bytes":12,"command":"npm run dev","id":3,"lines":1,"log":"/state/process/3.log","running":true,"tail":"hi"}`
	answer, ok = ReadableToolAnswer("process", logged, map[string]any{"action": "log", "id": 3})
	require.True(t, ok)
	require.NotContains(t, answer.String(), "Command:")
	require.NotContains(t, answer.String(), "Id: 3")
	require.Contains(t, answer.String(), "Log: /state/process/3.log")

	// A kill card drops what its head now names (the command, the id) and the
	// mechanical booleans, and explains the signal-killed exit code; the reason
	// the model gave leads.
	killed := `{"command":"sleep 300","exit_code":137,"exit_signal":9,"id":3,"killed":true,"pid":42,"running":false}`
	killInput := map[string]any{"action": "kill", "id": 3, "reason": "releasing port 8080"}
	answer, ok = ReadableToolAnswer("process", killed, killInput)
	require.True(t, ok)
	body = answer.String()
	require.Equal(t, "Reason: releasing port 8080", strings.SplitN(body, "\n", 2)[0])
	require.Contains(t, body, "Exit code: 137 — terminated by signal 9 (SIGKILL)")
	require.Contains(t, body, "Pid: 42")
	require.NotContains(t, body, "Command:")
	require.NotContains(t, body, "Id: 3")
	require.NotContains(t, body, "Killed: true")
	require.NotContains(t, body, "Running: false")
	require.NotContains(t, body, "Exit signal")

	// The shape a stored step really has: the tool answers with JSON text and the
	// generic formatter wraps it once more. It reads the same.
	storedEvent := StepEvent{Kind: StepKindToolCompleted, ToolName: "process", Input: killInput,
		Output: map[string]any{"output": killed}}
	storedBody, _ := FormatToolStepResult(storedEvent, DefaultMaxFormattedBody)
	require.Contains(t, storedBody, "output:")
	answer, ok = ReadableToolAnswer("process", storedBody, killInput)
	require.True(t, ok)
	require.Contains(t, answer.String(), "Exit code: 137 — terminated by signal 9 (SIGKILL)")

	// An already-exited process: no signal, so the code says it exited itself.
	already := `{"command":"sleep 300","exit_code":0,"id":3,"killed":false,"pid":42,"running":false}`
	answer, ok = ReadableToolAnswer("process", already, map[string]any{"action": "kill", "id": 3, "reason": "tidying up"})
	require.True(t, ok)
	require.Contains(t, answer.String(), "Exit code: 0 — exited cleanly")

	// A signal the table does not name keeps the number.
	unnamed := `{"command":"sleep 300","exit_code":138,"exit_signal":10,"id":3,"killed":true,"pid":42,"running":false}`
	answer, ok = ReadableToolAnswer("process", unnamed, map[string]any{"action": "kill", "id": 3, "reason": "x"})
	require.True(t, ok)
	require.Contains(t, answer.String(), "Exit code: 138 — terminated by signal 10")
	require.NotContains(t, answer.String(), "SIGUSR1")

	// A wait card drops the command and the id too — its head names the command.
	waited := `{"address":"127.0.0.1:8080","command":"npm run dev","elapsed_ms":12,"id":3,"ready":true}`
	answer, ok = ReadableToolAnswer("process", waited, map[string]any{"action": "wait", "id": 3})
	require.True(t, ok)
	require.Contains(t, answer.String(), "Address: 127.0.0.1:8080")
	require.NotContains(t, answer.String(), "Command:")
	require.NotContains(t, answer.String(), "Id: 3")

	// A process step carries no summary line: its head says what it did.
	require.Equal(t, "", SummarizeToolStep(StepEvent{Kind: StepKindToolCompleted, ToolName: "process",
		Input: map[string]any{"action": "kill", "id": 3}, Output: map[string]any{"output": killed}}))

	// An action this build does not name falls through to the whole payload:
	// its head names the id, but nothing in the body is filtered by guess.
	answer, ok = ReadableToolAnswer("process", `{"id":3,"note":"x"}`, map[string]any{"action": "attach", "id": 3})
	require.True(t, ok)
	require.Contains(t, answer.String(), "Id: 3")
}

// TestSkillPublishCardStates pins the card a publish draws (plan 425): the head
// names the skill and never the tool, a failure's body is the bare reason the
// executor hands over, and a completed publish says what changed and when it
// lands instead of dumping its output map.
func TestSkillPublishCardStates(t *testing.T) {
	t.Parallel()
	input := map[string]any{"name": "run-forebrain", "note": "fix driver"}
	render := func(evt StepEvent) (HeaderParts, string) {
		meta := BuildToolMeta(evt)
		parts := DisplayHeaderParts(DisplayFrame{Title: evt.ToolName, Meta: meta, Final: true}, "")
		body, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
		return parts, body
	}

	// Failed: the reason alone. The prefix D1 strips is already gone here (the
	// execution layer proves that half), and the heading the shared body still
	// writes is what every surface strips on the way in — the terminal's
	// normalizeFailedToolContent, the web's row reason (plan 425 D2). What this
	// layer owes is the bare reason underneath it and no tool-name prefix.
	parts, body := render(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "skill_publish",
		Input:    input,
		Error:    "run-forebrain has no draft to publish",
	})
	require.Equal(t, "Could not publish skill", parts.Action)
	require.Equal(t, "run-forebrain", parts.Target)
	require.Equal(t, "", parts.Suffix)
	require.Contains(t, body, "run-forebrain has no draft to publish")
	require.NotContains(t, body, "tool skill_publish:")

	// Completed: the version is a fact the meta projects from the output, and
	// the body is the sentence a person reads.
	parts, body = render(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "skill_publish",
		Input:    input,
		Output: map[string]any{
			"preview_kind":  "skill_publish",
			"skill_name":    "run-forebrain",
			"skill_version": 2,
			"skill_path":    "/w/.forebrain/skills/run-forebrain",
		},
	})
	require.Equal(t, "Published skill", parts.Action)
	require.Equal(t, "run-forebrain", parts.Target)
	require.Equal(t, "v2", parts.Suffix)
	require.Equal(t, "v2 published. It takes effect in the next session.", body)
	// The stored summary names the skill too, not the tool's identifier.
	require.Equal(t, "ran publish skill run-forebrain", SummarizeToolStep(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "skill_publish",
		Input:    input,
		Output: map[string]any{
			"preview_kind":  "skill_publish",
			"skill_name":    "run-forebrain",
			"skill_version": 2,
			"skill_path":    "/w/.forebrain/skills/run-forebrain",
		},
	}))

	// Awaiting approval: the head asks about the skill, not the tool.
	parts, body = render(StepEvent{
		Kind:       StepKindToolCompleted,
		ToolName:   "skill_publish",
		Input:      input,
		ActionID:   "act-1",
		ActionKind: "skill_publish",
		Output:     map[string]any{"requires_action": true},
	})
	require.Equal(t, "Asking to publish skill", parts.Action)
	require.Equal(t, "run-forebrain", parts.Target)
	require.Equal(t, "", body)
}

// TestBuildToolMetaProjectsThePublishedSkillVersion pins the one projected fact
// a publish card's head needs: the version it wrote. It rides the meta — and so
// the canonical event — the way result_lines and the preview facts do, so the
// live card and a reloaded row derive the same head from the same numbers.
func TestBuildToolMetaProjectsThePublishedSkillVersion(t *testing.T) {
	t.Parallel()
	published := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "skill_publish",
		Input:    map[string]any{"name": "run-forebrain", "note": "fix driver"},
		Output: map[string]any{
			"preview_kind":  "skill_publish",
			"skill_name":    "run-forebrain",
			"skill_version": 3,
			"skill_path":    "/w/.forebrain/skills/run-forebrain",
		},
	}
	meta := BuildToolMeta(published)
	require.Equal(t, 3, meta.SkillVersion)

	// A failure carries no output, and a version of zero is not a fact.
	require.Equal(t, 0, BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "skill_publish",
		Input: map[string]any{"name": "run-forebrain"}, Error: "run-forebrain has no draft to publish"}).SkillVersion)
	// The fact belongs to this tool only: another tool's output is not a publish.
	require.Equal(t, 0, BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, ToolName: "shell",
		Output: map[string]any{"skill_version": 3}}).SkillVersion)

	ev, ok := RunEventFromStep(context.Background(), "s1", "r1", "test", published)
	require.True(t, ok, "RunEventFromStep dropped the publish step")
	var completed event.ToolCallCompletedPayload
	require.NoError(t, json.Unmarshal(ev.Payload, &completed))
	require.Equal(t, 3, completed.ToolMeta.SkillVersion, "the canonical event lost the published version")
}

// TestFailedToolDisplayReasonReadsTheEnvelopeBack pins D2's inverse: the three
// body shapes a failed tool's card can hold all read back to the reason alone,
// so a reloaded row shows the sentence the live card showed instead of
// re-rendering the envelope (tool name and fence) as Markdown.
func TestFailedToolDisplayReasonReadsTheEnvelopeBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body, want string
		ok               bool
	}{
		{"heading and fence", "**error** (skill_publish)\n\n```\nrun-forebrain has no draft to publish\n```", "run-forebrain has no draft to publish", true},
		{"heading and remainder", "**error** (shell)\n\ntool shell: context deadline exceeded", "tool shell: context deadline exceeded", true},
		{"inline", "**error** (shell) context deadline exceeded", "context deadline exceeded", true},
		{"not an envelope", "Loaded from /w/skills/x/SKILL.md", "", false},
		{"empty", "   ", "", false},
	} {
		got, ok := FailedToolDisplayReason(tc.body)
		require.Equal(t, tc.ok, ok, tc.name)
		require.Equal(t, tc.want, got, tc.name)
	}

	// The round trip: what the failure path writes is what this reads back.
	written, _ := FormatToolStepResult(StepEvent{
		Kind: StepKindToolCompleted, ToolName: "skill_publish",
		Input: map[string]any{"name": "run-forebrain"},
		Error: "run-forebrain has no draft to publish",
	}, DefaultMaxFormattedBody)
	reason, ok := FailedToolDisplayReason(written)
	require.True(t, ok, "the envelope the failure path writes must parse back: %q", written)
	require.Equal(t, "run-forebrain has no draft to publish", reason)
}
