package run

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func TestCompactModelLimitDoesNotRequireSnapshot(t *testing.T) {
	const provider, model = "openai", "gpt-5.6-sol"
	hit, ok := llm.Lookup(provider, model)
	if !ok {
		t.Fatal("test model missing from catalog")
	}
	for _, tc := range []struct {
		name, provider, model string
		snapshot              json.RawMessage
		configContextTokens   int
		want                  int
	}{
		{name: "catalog without snapshot", provider: provider, model: model, want: hit.Limits().EffectiveInputLimit()},
		{name: "current model overrides stale snapshot", provider: provider, model: model, snapshot: json.RawMessage(`{"effective_input_tokens":9999999}`), want: hit.Limits().EffectiveInputLimit()},
		{name: "snapshot fallback", model: "uncatalogued-compact-test", snapshot: json.RawMessage(`{"effective_input_tokens":12345}`), want: 12345},
		{name: "same fallback as pre-turn", model: "uncatalogued-compact-test", want: 200000},
		{name: "configured window stands in for an uncatalogued model", model: "uncatalogued-compact-test", configContextTokens: 128000, want: 128000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compactModelLimit(tc.snapshot, "", tc.provider, tc.model, tc.configContextTokens); got != tc.want {
				t.Fatalf("window=%d want %d", got, tc.want)
			}
		})
	}
}

// Exercise the real recovery and tool-loop wrappers together: a turn must
// compact as tool results grow, even when no pre-turn snapshot was published.
func TestOrchestrationAutoCompactsDuringTurnWithoutSnapshot(t *testing.T) {
	for _, snapshot := range []struct {
		name string
		read func(context.Context) (json.RawMessage, bool)
	}{
		{name: "no reader"},
		{name: "missing", read: func(context.Context) (json.RawMessage, bool) { return nil, false }},
		{name: "no model limits", read: func(context.Context) (json.RawMessage, bool) {
			return json.RawMessage(`{"budget":{"used_tokens":10}}`), true
		}},
		{name: "valid snapshot", read: func(context.Context) (json.RawMessage, bool) {
			return json.RawMessage(`{"effective_input_tokens":1000}`), true
		}},
	} {
		t.Run(snapshot.name, func(t *testing.T) {
			st := tool.NewState(t.TempDir())
			st.RegisterToolMeta(event.ToolMeta{Name: "read_chunk", ReadOnly: true, ConcurrencySafe: true})
			readTool, err := llm.NewTool("read_chunk", "read a chunk", func(context.Context, *struct{}) (string, error) {
				return strings.Repeat("large tool result\n", 300), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			compactions := 0
			inner := &growingCompactTestLLM{t: t, compactions: &compactions}
			recoverable := WrapRecoverableLLM(inner, snapshot.read, &CompactChainDeps{
				ConfigContextTokens: 500,
				TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
					compactions++
					if messages[len(messages)-1].Role != llm.RoleTool {
						t.Fatal("compact must see the completed tool result")
					}
					return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
				},
			}, 0, 0)
			ctx := tool.WithRunID(context.Background(), "one-continuous-turn")
			res, err := wrapToolOrchestrationLLM(recoverable, st).Execute(ctx,
				[]llm.Message{llm.UserMessage(llm.Text("start"))}, []*llm.Tool{readTool})
			if err != nil {
				t.Fatal(err)
			}
			if compactions != 2 || inner.calls != 3 {
				t.Fatalf("compactions=%d calls=%d, want 2 compactions within 3 calls of one turn", compactions, inner.calls)
			}
			if len(res.Session) != 2 || res.Session[0].TextContent() != "checkpoint" || res.Session[1].TextContent() != "done" {
				t.Fatalf("live session did not adopt the last checkpoint: %v", roles(res.Session))
			}
		})
	}
}

type growingCompactTestLLM struct {
	t           *testing.T
	calls       int
	compactions *int
}

func (m *growingCompactTestLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if *m.compactions != m.calls-1 {
		m.t.Fatalf("call %d: compactions=%d, want %d before sending the next request", m.calls, *m.compactions, m.calls-1)
	}
	if m.calls > 1 && (len(messages) != 1 || messages[0].TextContent() != "checkpoint") {
		m.t.Fatalf("call %d still contains uncompacted history", m.calls)
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	if m.calls < 3 {
		msg = llm.AssistantMessage(nil, llm.ToolCall{ID: "chunk", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_chunk", Arguments: `{}`}})
	}
	return &llm.Result{Message: &msg}, nil
}

// compactingInnerLLM simulates recoverableLLM: on its first call it "compacts"
// the model context (records a small replacement history via the adoption sink)
// and emits a tool call; on later calls it finishes. It returns the message
// slice it was handed so the test can confirm which history the orchestration
// forwarded.
type compactingInnerLLM struct {
	compacted []llm.Message
	calls     int
	sawOnCall [][]llm.Message
}

func (m *compactingInnerLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.sawOnCall = append(m.sawOnCall, append([]llm.Message(nil), messages...))
	switch m.calls {
	case 1:
		// Mid-turn compaction replaces the (large) input with a tiny handoff base.
		recordCompactionAdoption(ctx, m.compacted)
		msg := llm.AssistantMessage(nil,
			llm.ToolCall{ID: "call-note", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "note", Arguments: `{}`}},
		)
		return &llm.Result{Message: &msg}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg}, nil
	}
}

// TestOrchestrationAdoptsCompactedSession is the regression guard for the
// auto-compact "new round re-inflates" bug: after a mid-turn compaction the
// orchestration's Result.Session (which is what the transcript persister writes)
// must be the compacted history plus only the messages produced afterwards —
// never the pre-compaction history, and never a stray handoff summary.
func TestOrchestrationAdoptsCompactedSession(t *testing.T) {
	st := tool.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "note", ReadOnly: true, ConcurrencySafe: true})

	noteTool, err := llm.NewTool("note", "note", func(context.Context, *struct{}) (string, error) {
		return "noted", nil
	})
	if err != nil {
		t.Fatalf("note tool: %v", err)
	}

	summary := llm.UserMessage(llm.Text(codetoolsSummaryText()))
	inner := &compactingInnerLLM{compacted: []llm.Message{summary}}
	wrapped := wrapToolOrchestrationLLM(inner, st)

	// A large pre-compaction input the orchestration would otherwise keep growing.
	input := []llm.Message{
		llm.SystemMessage("sys"),
		llm.UserMessage(llm.Text("old-1")),
		llm.UserMessage(llm.Text("old-2")),
		llm.UserMessage(llm.Text("old-3")),
	}
	res, err := wrapped.Execute(context.Background(), input, []*llm.Tool{noteTool})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil {
		t.Fatalf("nil result")
	}
	if inner.calls != 2 {
		t.Fatalf("expected 2 inner calls, got %d", inner.calls)
	}

	// The second inner call must have been handed the adopted (compacted)
	// history, not the original large input.
	second := inner.sawOnCall[1]
	if len(second) == 0 || second[0].TextContent() != summary.TextContent() {
		t.Fatalf("second inner call did not start from the compacted base: %+v", roles(second))
	}
	for _, m := range second {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.TextContent(), "old-") {
			t.Fatalf("pre-compaction message leaked into adopted session: %q", m.TextContent())
		}
	}

	// Result.Session (persisted verbatim) must be bounded: compacted base +
	// assistant tool call + tool result + final answer.
	if res.Session == nil {
		t.Fatalf("expected Result.Session to be set")
	}
	if got := res.Session[0].TextContent(); got != summary.TextContent() {
		t.Fatalf("Result.Session[0] should be the compacted base, got role=%s text=%q", res.Session[0].Role, got)
	}
	for _, m := range res.Session {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.TextContent(), "old-") {
			t.Fatalf("pre-compaction message leaked into persisted session: %q", m.TextContent())
		}
	}
	// Exactly one summary — never stacked.
	summaries := 0
	for _, m := range res.Session {
		if strings.HasPrefix(m.TextContent(), codetoolsSummaryText()[:20]) {
			summaries++
		}
	}
	if summaries != 1 {
		t.Fatalf("expected exactly 1 handoff summary in persisted session, got %d (roles=%v)", summaries, roles(res.Session))
	}
}

func roles(msgs []llm.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Role+":"+truncateForTest(m.TextContent()))
	}
	return out
}

func truncateForTest(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 24 {
		return s[:24]
	}
	return s
}

func codetoolsSummaryText() string {
	return "Another language model started to solve this problem and produced a summary of its thinking process. Use this to build on the work.\nSummary body here."
}

// recordingTextLLM answers every request with text and keeps each request it
// was sent, as the provider would see it after every wrapper.
type recordingTextLLM struct {
	mu       sync.Mutex
	requests [][]llm.Message
	tools    [][]*llm.Tool
}

func (m *recordingTextLLM) Execute(_ context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.requests = append(m.requests, append([]llm.Message(nil), msgs...))
	m.tools = append(m.tools, append([]*llm.Tool(nil), tools...))
	m.mu.Unlock()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary of the conversation")})
	return &llm.Result{Message: &msg}, nil
}

// TestConversationSummaryRequestStartsLikeTheConversation pins why a
// compaction's summary request reuses the provider's cache: it reaches the
// model exactly as the conversation's own next request would — the same system
// prompt, injected context, history and tools, byte for byte — with the
// summary instruction where the turn's input would be.
func TestConversationSummaryRequestStartsLikeTheConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	const sid = "cli-summary-prefix"
	_, _ = sessions.Append(ctx, sid, "user", "what does the service do?")
	_, _ = sessions.Append(ctx, sid, "assistant", "it compacts conversations")

	model := &recordingTextLLM{}
	restore := SetLLMOverrideForTest(model)
	defer restore()
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}

	// A turn of the conversation, through the whole chain.
	turnCtx := llm.WithAgentSessionID(ctx, sid)
	if _, err := RunText(r, turnCtx, "and how fast is it?"); err != nil {
		t.Fatal(err)
	}
	if len(model.requests) == 0 {
		t.Fatal("the turn never reached the model")
	}
	turn, turnTools := model.requests[0], model.tools[0]

	// The compaction's summary request for the same conversation.
	summarize := CompactionService(r, sessions).ConversationSummary(sid)
	if summarize == nil {
		t.Fatal("a loaded runner has no conversation summarizer")
	}
	instruction := llm.UserMessage(llm.Text("summarize"))
	if _, err := summarize(ctx, instruction); err != nil {
		t.Fatal(err)
	}
	summary, summaryTools := model.requests[len(model.requests)-1], model.tools[len(model.tools)-1]

	// Everything the turn's request carried, the summary request carries too:
	// the same system prompt, injected context and history, byte for byte.
	// The engine writes the turn's rows as each block ends, so by the time the
	// summary runs the conversation already holds the answer the turn produced;
	// the summary request therefore carries that answer after the turn's
	// request, with the instruction where the conversation's next input would
	// go.
	if len(summary) != len(turn)+2 {
		t.Fatalf("summary request has %d messages, want the turn's %d plus the turn's stored answer and the instruction", len(summary), len(turn))
	}
	for i := 0; i < len(turn); i++ {
		want, _ := json.Marshal(turn[i])
		got, _ := json.Marshal(summary[i])
		if string(want) != string(got) {
			t.Fatalf("message %d differs:\nturn:    %s\nsummary: %s", i, want, got)
		}
	}
	if answer := summary[len(turn)]; answer.Role != llm.RoleAssistant || answer.TextContent() != "summary of the conversation" {
		t.Fatalf("summary request message %d = (%s, %q), want the turn's stored answer", len(turn), answer.Role, answer.TextContent())
	}
	if last := summary[len(summary)-1]; last.TextContent() != "summarize" {
		t.Fatalf("the instruction must end the summary request, got %q", last.TextContent())
	}
	if strings.Join(toolNames(turnTools), ",") != strings.Join(toolNames(summaryTools), ",") || len(summaryTools) == 0 {
		t.Fatalf("summary tools %v differ from the turn's %v", toolNames(summaryTools), toolNames(turnTools))
	}
}

// TestConversationSummaryRunsOnTheSessionsOwnModel pins the model a request
// sent outside a turn runs on. The idle composer's next-step suggestion — and
// an explicit /compact — reach the model through this summarizer with the
// turn's outer context, which carries no model selection: RunContent injects
// the session's stored row into the run's own context only. Without resolving
// that row here the request falls through to the agent's configured default,
// another provider entirely, whose refusal is silent.
func TestConversationSummaryRunsOnTheSessionsOwnModel(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	const sid = "cli-summary-model"
	_, _ = sessions.Append(ctx, sid, "user", "what does the service do?")
	_, _ = sessions.Append(ctx, sid, "assistant", "it compacts conversations")
	if stored, err := sessions.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
		ModelID: "llm-2", Provider: "openai", Model: "gpt-session",
	}); err != nil || !stored {
		t.Fatalf("store the session's own model row: stored=%v err=%v", stored, err)
	}

	var mu sync.Mutex
	calls := map[string]int{}
	answer := func(name string) http.HandlerFunc {
		return func(rw http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			calls[name]++
			mu.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"id":      "chatcmpl-test",
				"object":  "chat.completion",
				"created": 1,
				"model":   name,
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": "run the tests"},
					"finish_reason": "stop",
				}},
			}
			if err := json.NewEncoder(rw).Encode(resp); err != nil {
				t.Errorf("encode response: %v", err)
			}
		}
	}
	defaultSrv := httptest.NewServer(answer("gpt-default"))
	t.Cleanup(defaultSrv.Close)
	sessionSrv := httptest.NewServer(answer("gpt-session"))
	t.Cleanup(sessionSrv.Close)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-default", APIKey: "k", BaseURL: defaultSrv.URL + "/v1"},
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-session", APIKey: "k", BaseURL: sessionSrv.URL + "/v1"},
	), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}

	summarize := CompactionService(r, sessions).ConversationSummary(sid)
	if summarize == nil {
		t.Fatal("a loaded runner has no conversation summarizer")
	}
	if _, err := summarize(ctx, llm.UserMessage(llm.Text("suggest the next step"))); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["gpt-default"] != 0 || calls["gpt-session"] == 0 {
		t.Fatalf("the request reached %v, want every request on the session's own model and none on the configured default", calls)
	}
}

// refusingImageSummaryLLM is a provider that will not take an image: every
// request carrying one is refused with the field error a real provider sent
// (pkg/llm/image_heal_test.go records it verbatim), and every image-free
// request answers with text. It keeps what each call carried so a test can say
// which attempt saw the picture.
type refusingImageSummaryLLM struct {
	mu       sync.Mutex
	requests [][]llm.Message
	images   []int
	omitted  []bool
}

// summaryImageRejection is the provider's answer to an image it will not take.
// The wording matters: pkg/llm.IsImageRejection recognizes it by these phrases.
const summaryImageRejection = ".messages[3].image[0]: You have uploaded an unsupported image. " +
	"Please make sure your image is valid and has one of the following formats: webp, png, jpeg, and gif."

func (m *refusingImageSummaryLLM) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	images := 0
	omitted := false
	for _, msg := range msgs {
		for _, part := range msg.Parts {
			switch part.Type {
			case llm.ContentTypeImageURL, llm.ContentTypeImageBase64:
				images++
			}
			if strings.Contains(part.Text, "[image omitted") {
				omitted = true
			}
		}
	}
	m.mu.Lock()
	m.requests = append(m.requests, append([]llm.Message(nil), msgs...))
	m.images = append(m.images, images)
	m.omitted = append(m.omitted, omitted)
	m.mu.Unlock()
	if images > 0 {
		return nil, &llm.APIError{StatusCode: 400, Message: summaryImageRejection}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("the conversation's summary")})
	return &llm.Result{Message: &msg}, nil
}

func (m *refusingImageSummaryLLM) calls() (images []int, omitted []bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]int(nil), m.images...), append([]bool(nil), m.omitted...)
}

// TestSummaryChainHealsRefusedImage pins the dead end the compaction chain used
// to walk into: a conversation carrying one image its provider refuses could
// never be summarized, so its history kept growing until nothing fit. The
// summary request goes through the same heal as a conversation's own request —
// refused once with the image, retried once with it degraded — while the stored
// row keeps its image.
//
// Its twin is TestConversationSummaryRequestStartsLikeTheConversation, which
// pins the other half of the same contract: a summary request that succeeds is
// byte for byte the request the chain would have built without the heal.
func TestSummaryChainHealsRefusedImage(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	const sid = "cli-summary-refused-image"
	if err := sessions.Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("ensure session: %v", err)
	}

	// A user row that carries a real image, stored the way a surface stores an
	// attachment: the pixels live in the file the row references, and every
	// later request rehydrates them from there.
	img := filepath.Join(t.TempDir(), "shot.png")
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png fixture: %v", err)
	}
	if err := os.WriteFile(img, data, 0o600); err != nil {
		t.Fatalf("write png fixture: %v", err)
	}
	text := "what is this\n[Image #1]"
	parts := state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text)
	parts = state.AppendRawPartJSON(parts, state.FileReferencePartJSON(img, "shot.png", "image/png"))
	if _, err := sessions.AppendStructuredMessage(ctx, sid, "user", text, "", parts, "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatalf("append user row: %v", err)
	}

	provider := &refusingImageSummaryLLM{}
	restore := SetLLMOverrideForTest(provider)
	defer restore()
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatalf("load runner: %v", err)
	}

	summarize := CompactionService(r, sessions).ConversationSummary(sid)
	if summarize == nil {
		t.Fatal("a loaded runner has no conversation summarizer")
	}
	result, err := summarize(ctx, llm.UserMessage(llm.Text("summarize this conversation")))
	if err != nil {
		t.Fatalf("the compaction's summary request failed on an image the provider refuses: %v", err)
	}
	if result == nil || result.Message == nil || result.Message.TextContent() == "" {
		t.Fatalf("result = %+v, want the summary text", result)
	}

	images, omitted := provider.calls()
	if len(images) != 2 {
		t.Fatalf("provider was called %d times, want 2 (one refused, one degraded): images per call %v", len(images), images)
	}
	if images[0] == 0 {
		t.Fatal("the first summary request carried no image, so nothing was healed; the transcript did not rehydrate it")
	}
	if images[1] != 0 {
		t.Fatalf("the retried summary request still carried %d images, want 0", images[1])
	}
	if !omitted[1] {
		t.Fatal("the retried request must say which image was dropped, not silently lose it")
	}
	// The transcript keeps its image: the degraded copy belongs to that call.
	rows, err := sessions.ListTranscriptMessages(ctx, sid, 50)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if len(rows) == 0 || !strings.Contains(rows[0].Parts[0].Text, "[Image #1]") {
		t.Fatalf("the stored row lost the image reference: %+v", rows)
	}
}

// TestCompactionSizesATypedSubagentByItsOwnModel pins the fix for the
// mis-sized threshold: a compaction must size itself by the model the call in
// context is actually routed to. An explore subagent whose definition carries
// its own 32k chain would otherwise have its threshold computed from the main
// agent's 200k window and hit the provider's "context too long" before any
// compaction ran.
func TestCompactionSizesATypedSubagentByItsOwnModel(t *testing.T) {
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(
			appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"},
			appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v4-flash", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"},
		),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {Primary: true, DefaultModel: "llm-1"},
			},
			SubagentModels: map[string]appcfg.SubagentConfig{
				"explore": {Model: "llm-2"},
			},
		},
	}
	r := &Runner{Deps: (&Deps{}).WithConfig(cfg)}

	// The context an explore subagent's own calls run under: its subtype, a
	// query source that is not the main thread's.
	typedCtx := tool.WithSubagentType(WithQuerySource(context.Background(), "agent:builtin:explore"), "explore")
	provider, model := r.agentModelFor(typedCtx)
	if provider != "deepseek" || model != "deepseek-v4-flash" {
		t.Fatalf("agentModelFor = %s/%s, want the explore subagent's own 32k model deepseek/deepseek-v4-flash", provider, model)
	}

	// The main thread stays on the conversation's model.
	mainProvider, mainModel := r.agentModelFor(WithQuerySource(context.Background(), "repl_main_thread"))
	if mainProvider != "zhipuai" || mainModel != "glm-5.3" {
		t.Fatalf("agentModelFor on the main thread = %s/%s, want the conversation's model zhipuai/glm-5.3", mainProvider, mainModel)
	}
}

// steerCompactLLM answers the first sampling with a call for a large chunk and
// finishes on every later one, recording what each sampling it served was sent.
// A sampling whose context is already cancelled is refused unrecorded, the way
// a provider refuses an aborted request.
type steerCompactLLM struct {
	calls [][]llm.Message
}

func (m *steerCompactLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	if len(m.calls) == 1 {
		msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "chunk", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "read_chunk", Arguments: `{}`}})
		return &llm.Result{Message: &msg}, nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg}, nil
}

func steerCompactFixture(t *testing.T, steer string) (*tool.State, *llm.Tool, *InputQueue, *TurnInputRuntime) {
	t.Helper()
	st := tool.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "read_chunk", ReadOnly: true, ConcurrencySafe: true})
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	// The steer is queued while the tool call runs: a message that is already
	// waiting when the batch starts takes the turn instead of it (plan 121),
	// so the fixture puts it where a user's message actually arrives.
	readTool, err := llm.NewTool("read_chunk", "read a chunk", func(context.Context, *struct{}) (string, error) {
		q.Steer(Input{Text: steer, Parts: []llm.ContentPart{llm.Text(steer)}})
		return strings.Repeat("large tool result\n", 300), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, readTool, q, rt
}

// A checkpoint is durable and a queued steer riding on the call is not settled
// yet, so a mid-turn compaction summarizes only the history before the steer
// and the request carries the steer verbatim after the checkpoint.
func TestCompactionKeepsInFlightSteersOutOfTheCheckpoint(t *testing.T) {
	st, readTool, q, rt := steerCompactFixture(t, "also check the tests")
	var compacted [][]llm.Message
	inner := &steerCompactLLM{}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compacted = append(compacted, append([]llm.Message(nil), messages...))
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	ctx := WithTurnInputRuntime(tool.WithRunID(context.Background(), "steer-compaction"), rt)
	res, err := wrapToolOrchestrationLLM(recoverable, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("start"))}, []*llm.Tool{readTool})
	if err != nil {
		t.Fatal(err)
	}
	if len(compacted) != 1 {
		t.Fatalf("compactions=%d want 1", len(compacted))
	}
	if last := compacted[0][len(compacted[0])-1]; last.Role != llm.RoleTool {
		t.Fatalf("the checkpoint covered the in-flight steer: compaction input %v", roles(compacted[0]))
	}
	if second := inner.calls[1]; len(second) != 2 || second[0].TextContent() != "checkpoint" || second[1].TextContent() != "also check the tests" {
		t.Fatalf("second request = %v, want the checkpoint followed by the steer", roles(second))
	}
	if len(res.Session) != 3 || res.Session[1].TextContent() != "also check the tests" || res.Session[2].TextContent() != "done" {
		t.Fatalf("session = %v, want checkpoint, steer, answer", roles(res.Session))
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 {
		t.Fatalf("delivered = %#v, want the answered steer", delivered)
	}
}

// Recalling the steer while the checkpoint is being written must neither cancel
// the compaction — it never included the steer — nor let the steer reach the
// model: the checkpoint is kept and the call is re-sent without it.
func TestRetractionDuringCompactionKeepsTheCheckpoint(t *testing.T) {
	st, readTool, q, rt := steerCompactFixture(t, "never mind")
	compactions := 0
	var compactCtxErr error
	inner := &steerCompactLLM{}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(ctx context.Context, _ []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compactions++
			if _, ok := q.Recall(); !ok {
				t.Error("recall refused a steer that is still in the queue")
			}
			compactCtxErr = ctx.Err()
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	ctx := WithTurnInputRuntime(tool.WithRunID(context.Background(), "steer-compaction-retract"), rt)
	res, err := wrapToolOrchestrationLLM(recoverable, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("start"))}, []*llm.Tool{readTool})
	if err != nil {
		t.Fatal(err)
	}
	if compactCtxErr != nil {
		t.Fatalf("the retraction cancelled the compaction: %v", compactCtxErr)
	}
	if compactions != 1 {
		t.Fatalf("compactions=%d want 1: the kept checkpoint must not be redone", compactions)
	}
	if len(inner.calls) != 2 || len(inner.calls[1]) != 1 || inner.calls[1][0].TextContent() != "checkpoint" {
		t.Fatalf("requests = %d, last %v; want the re-sent call to carry only the checkpoint", len(inner.calls), roles(inner.calls[len(inner.calls)-1]))
	}
	if len(res.Session) != 2 || res.Session[0].TextContent() != "checkpoint" || res.Session[1].TextContent() != "done" {
		t.Fatalf("session = %v, want checkpoint and answer", roles(res.Session))
	}
	if delivered := q.TakeDelivered(); len(delivered) != 0 {
		t.Fatalf("a retracted steer was rendered as sent: %#v", delivered)
	}
}

// scaledEstimator counts 100 tokens per byte, so a test can move one fixed
// history across a threshold by switching the estimator alone.
type scaledEstimator struct{}

func (scaledEstimator) Count(text string) int { return len(text) * 100 }
func (scaledEstimator) Name() string          { return "scaled-100" }

// The mid-turn checkpoint must count with the active call's own model's
// estimator. The same rows must cross the threshold under that model and stay
// under it with the default — which is the regression guard against this
// checkpoint silently falling back to the global encoder.
func TestShouldCompactMessagesUsesActiveModelEstimator(t *testing.T) {
	llm.ResetObservedForTest()
	const modelLimit = 180000
	const provider, model = "test-provider", "model-x"
	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 3000)))}

	if shouldCompactMessages(msgs, modelLimit, nil, nil, provider, model) {
		t.Fatal("default estimator compacted below the threshold")
	}

	restore := llm.SetEstimatorForTest(provider, model, scaledEstimator{})
	should := shouldCompactMessages(msgs, modelLimit, nil, nil, provider, model)
	restore()
	if !should {
		t.Fatal("shouldCompactMessages did not use the active model's estimator")
	}
	if shouldCompactMessages(msgs, modelLimit, nil, nil, provider, model) {
		t.Fatal("restored estimator still compacted")
	}
}

// observedUsageLLM accepts every request and reports input tokens as the
// provider's own prompt count, the ground truth the overhead is learned from.
type observedUsageLLM struct{ input int }

func (m *observedUsageLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{InputTokens: m.input}}, nil
}

// The overhead the model observes (server-real minus local estimate) must be
// measured against the SAME estimate the compaction decision counts with. If
// the sent estimate were sized by the global encoder while the decision used
// the session model's tokenizer, the learned overhead would be added to a base
// it was never measured against.
func TestObservedEstimateMatchesDecisionEstimator(t *testing.T) {
	llm.ResetObservedForTest()
	// This test records an observation; remove it so it cannot leak into others.
	t.Cleanup(llm.ResetObservedForTest)

	const provider, model = "test-provider", "observed"
	const real = 500000
	restore := llm.SetEstimatorForTest(provider, model, scaledEstimator{})
	t.Cleanup(restore)

	noteTool, err := llm.NewTool("note", "note tool", func(context.Context, *struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	tools := []*llm.Tool{noteTool}
	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("y", 3000)))}

	recoverable := WrapRecoverableLLM(&observedUsageLLM{input: real}, nil, &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return provider, model },
	}, 0, 0)
	if _, err := recoverable.Execute(context.Background(), msgs, tools); err != nil {
		t.Fatal(err)
	}

	if _, ok := llm.Get(provider, model); !ok {
		t.Fatal("no observation recorded for the active model")
	}
	est := scaledEstimator{}
	sent := llm.EstimateRequestTokens(est, msgs, tools)
	want := real - sent
	// The overhead is learned under the decision estimator's name; read it
	// back the way the decision projects with it.
	const probe = 1000
	overhead := llm.ProjectFor(provider, model, est.Name(), probe) - probe
	if overhead != want {
		t.Fatalf("Overhead=%d want %d (real %d - decision-estimator estimate %d)", overhead, want, real, sent)
	}
	// Guard the test itself: the global estimator must size the same request
	// differently, or the assertion above proves nothing.
	if global := llm.EstimateRequestTokens(llm.DefaultEstimator(), msgs, tools); global == sent {
		t.Fatal("fixture: the model estimator must differ from the global one")
	} else if overhead == real-global {
		t.Fatal("Overhead was measured against the global estimator, not the decision estimator")
	}
}

// fakeNamedEstimator counts 3 tokens per byte under the name "fake".
type fakeNamedEstimator struct{}

func (fakeNamedEstimator) Count(text string) int { return len(text) * 3 }
func (fakeNamedEstimator) Name() string          { return "fake" }

// An accepted call's overhead is filed under the estimator that sized the
// request — the active model's — and not under the unnamed estimator, whose
// projection stays the bare estimate.
func TestObservationRecordedUnderActiveEstimator(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)

	const provider, model = "test-provider", "observed-fake"
	const real = 90000
	t.Cleanup(llm.SetEstimatorForTest(provider, model, fakeNamedEstimator{}))

	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("z", 2000)))}
	recoverable := WrapRecoverableLLM(&observedUsageLLM{input: real}, nil, &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return provider, model },
	}, 0, 0)
	if _, err := recoverable.Execute(context.Background(), msgs, nil); err != nil {
		t.Fatal(err)
	}

	sent := llm.EstimateMessagesWith(fakeNamedEstimator{}, msgs)
	if sent <= 0 || sent >= real {
		t.Fatalf("fixture: fake estimate %d must be positive and below the real %d", sent, real)
	}
	const x = 1000
	if got := llm.ProjectFor(provider, model, "fake", x) - x; got != real-sent {
		t.Fatalf("overhead under \"fake\" = %d, want %d (real %d - fake estimate %d)", got, real-sent, real, sent)
	}
	if got := llm.ProjectFor(provider, model, "", x) - x; got != 0 {
		t.Fatalf("overhead under the unnamed estimator = %d, want 0", got)
	}
	if got := llm.ProjectFor(provider, model, llm.DefaultEstimator().Name(), x) - x; got != 0 {
		t.Fatalf("overhead under the default estimator (%s) = %d, want 0", llm.DefaultEstimator().Name(), got)
	}
}

// lengthContinueUsageLLM stands in for a compat client whose length-continue
// settled on its last round's prompt while the whole call was billed for every
// round: Usage is the settled figure occupancy reads, BilledUsage the sum.
type lengthContinueUsageLLM struct{ settled, billed int }

func (m *lengthContinueUsageLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{
		Message:     &msg,
		Usage:       &llm.Usage{InputTokens: m.settled},
		BilledUsage: &llm.Usage{InputTokens: m.billed},
	}, nil
}

// A length-continue's settled prompt carries the answer the earlier rounds
// produced, which the local estimate of the caller's messages never sized.
// Learning that gap as overhead would ratchet tens of thousands of tokens onto
// every later request of this model; only the window lower bound is recorded.
func TestLengthContinueTeachesTheWindowButNoOverhead(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)

	const provider, model = "lc-provider", "lc-model"
	const real = 90000
	t.Cleanup(llm.SetEstimatorForTest(provider, model, fakeNamedEstimator{}))

	msgs := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("z", 2000)))}
	recoverable := WrapRecoverableLLM(&lengthContinueUsageLLM{settled: real, billed: 2 * real}, nil, &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return provider, model },
	}, 0, 0)
	if _, err := recoverable.Execute(context.Background(), msgs, nil); err != nil {
		t.Fatal(err)
	}

	const x = 1000
	if got := llm.ProjectFor(provider, model, "fake", x) - x; got != 0 {
		t.Fatalf("overhead under \"fake\" = %d, want 0 (a length-continue teaches no overhead)", got)
	}
	obs, ok := llm.Get(provider, model)
	if !ok {
		t.Fatal("no observation recorded for the active model")
	}
	if obs.ProvenInput != real {
		t.Fatalf("ProvenInput = %d, want %d (the settled request was accepted, so it still proves the window)", obs.ProvenInput, real)
	}
}

// One run identity does not name one history: a fork dispatched while its
// dispatcher has no run row of its own runs under the dispatching run's id
// (pkg/run/subagent.go:1326-1341), and its history is its own worker session's.
// Each history keeps its own checkpoint, so neither request is spliced with the
// other's.
func TestCompactionGuardKeepsAHistorysCheckpointToItself(t *testing.T) {
	inner := &steerCompactLLM{}
	compactions := 0
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, _ []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compactions++
			return []llm.Message{llm.UserMessage(llm.Text(fmt.Sprintf("checkpoint-%d", compactions)))}, true, nil
		},
	}, 0, 0)
	child := []llm.Message{
		llm.UserMessage(llm.Text("child task")),
		llm.UserMessage(llm.Text(strings.Repeat("large child history\n", 300))),
	}
	// A run-scoped call compacts only when something will adopt the
	// replacement, so these two histories carry an adoption sink the way the
	// orchestration loop installs one.
	childCtx := llm.WithAgentSessionID(tool.WithRunID(context.Background(), "shared-run"), "worker-child")
	childCtx = withCompactionAdoptionSink(childCtx, &compactionAdoptionSink{})
	if _, err := recoverable.Execute(childCtx, child, nil); err != nil {
		t.Fatal(err)
	}
	parent := []llm.Message{
		llm.UserMessage(llm.Text("parent start")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("parent answer")}),
	}
	parentCtx := llm.WithAgentSessionID(tool.WithRunID(context.Background(), "shared-run"), "conversation-parent")
	parentCtx = withCompactionAdoptionSink(parentCtx, &compactionAdoptionSink{})
	if _, err := recoverable.Execute(parentCtx, parent, nil); err != nil {
		t.Fatal(err)
	}
	last := inner.calls[len(inner.calls)-1]
	if len(last) != 2 || last[0].TextContent() != "parent start" {
		t.Fatalf("parent request = %v: another history's checkpoint replaced the parent's", roles(last))
	}
}

// A call that names no run caches nothing, exactly as before: the guard is
// keyed by the history a run identifies, and a call without one has nothing to
// cache under. Its slice is compacted whole, never spliced with a stale base.
func TestCompactionGuardCachesNothingWithoutARunID(t *testing.T) {
	inner := &steerCompactLLM{}
	var compacted [][]llm.Message
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compacted = append(compacted, append([]llm.Message(nil), messages...))
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	history := []llm.Message{
		llm.UserMessage(llm.Text("first")),
		llm.UserMessage(llm.Text("second")),
		llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300))),
	}
	for i := 0; i < 2; i++ {
		if _, err := recoverable.Execute(context.Background(), history, nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if len(compacted) != 2 {
		t.Fatalf("compactions=%d want 2", len(compacted))
	}
	for i, input := range compacted {
		if len(input) != len(history) || input[0].TextContent() != "first" {
			t.Fatalf("compaction %d saw %v, want the sent slice unchanged", i, roles(input))
		}
	}
}

// reshapingLLM stands in for a wrapper between the orchestration loop and
// recoverableLLM that changes the message slice, so the provisional tail the
// loop described no longer matches what recoverableLLM is handed.
type reshapingLLM struct{ inner llm.LLM }

func (w reshapingLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	extra := llm.UserMessage(llm.Text("reshaped"))
	return w.inner.Execute(ctx, append(append([]llm.Message(nil), messages...), extra), tools)
}

// A call whose provisional steers can no longer be told apart from settled
// history is not compacted at all: a checkpoint never folds in a steer the user
// can still take back, and the steer reaches the model verbatim.
func TestCompactionSkipsACallWhoseProvisionalTailCannotBeHonored(t *testing.T) {
	st, readTool, _, rt := steerCompactFixture(t, "also check the tests")
	var compacted [][]llm.Message
	inner := &steerCompactLLM{}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compacted = append(compacted, append([]llm.Message(nil), messages...))
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	ctx := WithTurnInputRuntime(tool.WithRunID(context.Background(), "steer-tail-reshaped"), rt)
	if _, err := wrapToolOrchestrationLLM(reshapingLLM{inner: recoverable}, st).Execute(ctx,
		[]llm.Message{llm.UserMessage(llm.Text("start"))}, []*llm.Tool{readTool}); err != nil {
		t.Fatal(err)
	}
	for i, input := range compacted {
		for _, msg := range input {
			if strings.Contains(msg.TextContent(), "also check the tests") {
				t.Fatalf("compaction %d folded the provisional steer into its checkpoint: %v", i, roles(input))
			}
		}
	}
	if len(inner.calls) != 2 {
		t.Fatalf("requests = %d want 2", len(inner.calls))
	}
	carried := false
	for _, msg := range inner.calls[1] {
		if msg.TextContent() == "also check the tests" {
			carried = true
		}
	}
	if !carried {
		t.Fatalf("the steer did not reach the model verbatim: %v", roles(inner.calls[1]))
	}
}

// A call that inherits a tail recorded for another history — a subagent
// dispatched during a steered call runs under the dispatching call's context —
// carries no provisional messages of its own, so it compacts as usual. Reading
// that as "cannot be told apart" would stop every child of a steered turn from
// compacting for the whole execution.
func TestCompactionOfAHistoryThatCarriesAnotherHistorysTail(t *testing.T) {
	inner := &steerCompactLLM{}
	var compacted [][]llm.Message
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, occupancy int) ([]llm.Message, bool, error) {
			compacted = append(compacted, append([]llm.Message(nil), messages...))
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	history := []llm.Message{
		llm.UserMessage(llm.Text("start")),
		llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300))),
	}
	parentCtx := llm.WithAgentSessionID(tool.WithRunID(context.Background(), "steered-run"), "conversation-parent")
	// A run-scoped call compacts only when something will adopt the
	// replacement, so this one carries an adoption sink the way the
	// orchestration loop installs one.
	parentCtx = withCompactionAdoptionSink(parentCtx, &compactionAdoptionSink{})
	// The dispatching call's context: a provisional tail of one message, marked
	// for the parent's history.
	parentCall := withProvisionalTail(parentCtx, parentCtx, len(history)+1, 1)
	// The child's own history: the same run (that is what its calls inherit),
	// its own worker session, its own messages.
	childCtx := llm.WithAgentSessionID(parentCall, "worker-child")
	if _, err := recoverable.Execute(childCtx, history, nil); err != nil {
		t.Fatal(err)
	}
	if len(compacted) != 1 || len(compacted[0]) != len(history) {
		t.Fatalf("compactions=%d, first input=%v; want the child's own history compacted whole", len(compacted), roles(compacted[0]))
	}
}

// A caller that knows the configured row reads that row's capabilities, and a
// dispatch-time override carries the row it read live: the window a model page
// set on a row applies to the requests that row makes, even when another row
// names the same provider/model (owner 2026-11-10, plan 283 Part E).
func TestModelHitForFollowsTheConfiguredRow(t *testing.T) {
	wide, narrow := int64(64000), int64(32000)
	llm.SetModelOverrides(
		map[string]llm.ModelOverride{
			"row-wide":   {ContextWindow: &wide},
			"row-narrow": {ContextWindow: &narrow},
		},
		map[string]string{
			"row-wide":   "deepseek/deepseek-v4",
			"row-narrow": "deepseek/deepseek-v4",
		},
	)
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })
	r := &Runner{}

	// The conversation's own selection names the row.
	ctx := WithSessionModelSelection(context.Background(), PrimaryModelState{
		ModelID: "row-narrow", Provider: "deepseek", Model: "deepseek-v4", Set: true,
	})
	if hit, ok := r.modelHitFor(ctx); !ok || hit.ContextWindow != 32000 {
		t.Fatalf("session row hit = %+v ok=%v, want the narrow row's window", hit, ok)
	}
	if got := r.agentModelRowFor(ctx); got != "row-narrow" {
		t.Fatalf("agentModelRowFor = %q, want the selection's row", got)
	}

	// A subagent's dispatch-time override carries the capabilities it read from
	// the table, so a row added after this turn's adoption still counts.
	override := SubagentModelOverride{
		ModelID: "row-wide", Provider: "deepseek", Model: "deepseek-v4",
		Caps: &llm.ModelOverride{ContextWindow: &wide},
	}
	dispatch := WithSubagentModelOverride(context.Background(), override)
	if hit, ok := r.modelHitFor(dispatch); !ok || hit.ContextWindow != 64000 {
		t.Fatalf("override hit = %+v ok=%v, want the override's own window", hit, ok)
	}
	if got := r.agentModelRowFor(dispatch); got != "row-wide" {
		t.Fatalf("agentModelRowFor = %q, want the override's row", got)
	}

	// Without a row the pair decides: two rows naming it leave the catalog's
	// values, which is what a caller that knows nothing gets.
	plain := WithSessionModelSelection(context.Background(), PrimaryModelState{
		Provider: "deepseek", Model: "deepseek-v4", Set: true,
	})
	if hit, _ := r.modelHitFor(plain); hit.ContextWindow != 0 {
		t.Fatalf("rowless hit = %+v, want no row's window", hit)
	}
}

// One row's refusal does not shrink another row's compaction budget, even when
// both name the same provider/model: the observed window is the row's own
// (owner 2026-11-10, plan 283 Part F).
func TestCompactModelLimitStaysWithItsRow(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	llm.RecordOverflowForRow("row-a", "deepseek", "deepseek-v4", 30000, 0)

	if got := compactModelLimit(nil, "row-b", "deepseek", "deepseek-v4", 32000); got != 32000 {
		t.Fatalf("row-b limit = %d, want its own 32000", got)
	}
	if got := compactModelLimit(nil, "row-a", "deepseek", "deepseek-v4", 32000); got != 29999 {
		t.Fatalf("row-a limit = %d, want its own refusal cap 29999", got)
	}
}

// The composer footer's budget (run.ContextBudget) sizes itself by the
// configured row the conversation selected — the twin-row rule every other
// gauge follows (owner 2026-11-10, plan 283 Part E): two rows naming one
// provider/model carry different windows, and the session picked the second.
func TestContextBudgetSizesByTheSessionOwnRow(t *testing.T) {
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })
	runner, store := newSessionRoutingRunner(t, nil)
	wide, narrow := int64(64000), int64(32000)
	runner.Deps.Config().LLMModels = []appcfg.LLMModelConfig{
		{ID: "row-a", Provider: "openai", Model: "gpt-b", BaseURL: "http://a.test/v1", Caps: appcfg.LLMModelCaps{ContextWindow: &wide}},
		{ID: "row-b", Provider: "openai", Model: "gpt-b", BaseURL: "http://b.test/v1", Caps: appcfg.LLMModelCaps{ContextWindow: &narrow}},
	}
	// The rows' capabilities reach the lookup the way the composition's
	// adoption installs them (pkg/process owns the installer; the tables it
	// fills are what the budget reads).
	byRow, pairOf := processModelOverridesFor(runner.Deps.Config())
	llm.SetModelOverrides(byRow, pairOf)
	if byRow["row-b"].ContextWindow == nil || *byRow["row-b"].ContextWindow != 32000 {
		t.Fatalf("byRow[row-b] = %+v, want the row's window installed", byRow["row-b"])
	}
	ctx := context.Background()
	if err := store.Ensure(ctx, "session-1", "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "session-1", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-b", ModelID: "row-b",
	}); err != nil {
		t.Fatal(err)
	}

	payload, ok := ContextBudget(runner, "session-1", nil, 1000)
	if !ok {
		t.Fatal("ContextBudget did not answer")
	}
	if payload.ContextWindow != 32000 {
		t.Fatalf("ContextWindow = %d, want the selected row's 32000", payload.ContextWindow)
	}
}

// processModelOverridesFor mirrors what pkg/process's adoption installs, from
// the same projection it uses, so the test exercises the lookup tables exactly
// as the runtime fills them without importing across the layer line.
func processModelOverridesFor(root *appcfg.Root) (map[string]llm.ModelOverride, map[string]string) {
	byRow := make(map[string]llm.ModelOverride, len(root.LLMModels))
	pairOf := make(map[string]string, len(root.LLMModels))
	for _, row := range root.LLMModels {
		override, ok := state.ModelOverrideFromCaps(row.Caps, row.CatalogProvider, row.Model)
		if !ok {
			continue
		}
		byRow[strings.TrimSpace(row.ID)] = override
		pairOf[strings.TrimSpace(row.ID)] = llm.JoinProviderModel(row.Provider, row.Model)
	}
	return byRow, pairOf
}

// CompactionService is the assembly point for the explicit /compact command,
// the worker CLI and subagent auto-compaction. It must read capabilities and
// the observed window from the conversation's configured row, not the pair's
// catalog values, so two rows naming one provider/model stay independent
// (plan 291). The interactive run's auto-compaction already does this in
// loadLocked; this test pins the manual path to the same behaviour.
func TestCompactionServiceReadsTheSessionsOwnRow(t *testing.T) {
	wide, narrow := int64(64000), int64(32000)
	llm.SetModelOverrides(
		map[string]llm.ModelOverride{
			"row-wide":   {ContextWindow: &wide},
			"row-narrow": {ContextWindow: &narrow},
		},
		map[string]string{
			"row-wide":   "deepseek/deepseek-v4",
			"row-narrow": "deepseek/deepseek-v4",
		},
	)
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })
	// CompactionService reads r.Config(), a field promoted through the embedded
	// *Deps, so this runner needs a non-nil Deps even though modelHitFor and
	// agentModelRowFor alone would work with a bare &Runner{}.
	r := &Runner{Deps: &Deps{}}

	svc := CompactionService(r, nil)
	if svc.ModelHit == nil {
		t.Fatal("CompactionService left ModelHit nil; want it wired to the runner's modelHitFor")
	}
	if svc.ModelRow == nil {
		t.Fatal("CompactionService left ModelRow nil; want it wired to the runner's agentModelRowFor")
	}

	ctx := WithSessionModelSelection(context.Background(), PrimaryModelState{
		ModelID: "row-narrow", Provider: "deepseek", Model: "deepseek-v4", Set: true,
	})
	if got := svc.ModelRow(ctx); got != "row-narrow" {
		t.Fatalf("ModelRow = %q, want the selected narrow row", got)
	}
	if hit, ok := svc.ModelHit(ctx); !ok || hit.ContextWindow != 32000 {
		t.Fatalf("ModelHit = %+v ok=%v, want the narrow row's 32000 window", hit, ok)
	}

	// A service built without a runner keeps the contract's nil fields.
	bare := CompactionService(nil, nil)
	if bare.ModelHit != nil || bare.ModelRow != nil {
		t.Fatalf("runnerless service has ModelHit=%v ModelRow=%v; want both nil", bare.ModelHit != nil, bare.ModelRow != nil)
	}

	// Switching the selection to the twin row moves the reading, proving the
	// service reads the chosen row rather than pinning the first one it saw.
	wideCtx := WithSessionModelSelection(context.Background(), PrimaryModelState{
		ModelID: "row-wide", Provider: "deepseek", Model: "deepseek-v4", Set: true,
	})
	if hit, ok := svc.ModelHit(wideCtx); !ok || hit.ContextWindow != 64000 {
		t.Fatalf("twin-row ModelHit = %+v ok=%v, want the wide row's 64000 window", hit, ok)
	}
}

// peek is the read-only twin of take: a writer that runs while the model call
// is still in flight builds its rows on the checkpoint without consuming the
// one replacement the loop is going to adopt.
func TestCompactionAdoptionSinkPeekDoesNotConsume(t *testing.T) {
	sink := &compactionAdoptionSink{}
	if _, ok := sink.peek(); ok {
		t.Fatal("peek reported a replacement before one was recorded")
	}
	replaced := []llm.Message{
		llm.UserMessage(llm.Text("checkpoint")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("provisional")}),
	}
	sink.record(replaced)

	first, ok := sink.peek()
	if !ok || len(first) != 2 || first[0].TextContent() != "checkpoint" {
		t.Fatalf("first peek = %v ok=%v, want the recorded replacement", first, ok)
	}
	second, ok := sink.peek()
	if !ok || len(second) != len(first) {
		t.Fatalf("second peek = %v ok=%v, want the same replacement again", second, ok)
	}
	if _, ok := sink.peek(); !ok {
		t.Fatal("peek consumed the replacement; it must stay pending for the loop's take")
	}

	taken, ok := sink.take()
	if !ok || len(taken) != 2 || taken[1].TextContent() != "provisional" {
		t.Fatalf("take = %v ok=%v, want the recorded replacement once", taken, ok)
	}
	if _, ok := sink.take(); ok {
		t.Fatal("take handed out the replacement twice")
	}
	if _, ok := sink.peek(); ok {
		t.Fatal("peek reported a replacement after take consumed it")
	}
}
