package run

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// sideQuestionScriptLLM answers each request from script and records what it
// was asked: the context, the messages and the tools.
type sideQuestionScriptLLM struct {
	mu       sync.Mutex
	requests []sideQuestionRecorded
	// reply answers request number n (0-based). Nil answers plain text.
	reply func(n int) *llm.Result
	// err fails every request when set.
	err error
}

type sideQuestionRecorded struct {
	ctx      context.Context
	messages []llm.Message
	tools    []*llm.Tool
}

func (m *sideQuestionScriptLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	n := len(m.requests)
	m.requests = append(m.requests, sideQuestionRecorded{ctx: ctx, messages: append([]llm.Message(nil), msgs...), tools: tools})
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	if m.reply != nil {
		return m.reply(n), nil
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
	return &llm.Result{Message: &msg}, nil
}

func (m *sideQuestionScriptLLM) recorded(t *testing.T, n int) sideQuestionRecorded {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if n >= len(m.requests) {
		t.Fatalf("request %d never reached the model: %d recorded", n, len(m.requests))
	}
	return m.requests[n]
}

func (m *sideQuestionScriptLLM) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

// newSideQuestionRunner loads a runner on model with two stored turns in sid,
// the shape TestConversationSummaryRequestStartsLikeTheConversation uses.
func newSideQuestionRunner(t *testing.T, model llm.LLM, sid string) (*Runner, *state.SessionStore) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	_, _ = sessions.Append(ctx, sid, "user", "what does the service do?")
	_, _ = sessions.Append(ctx, sid, "assistant", "it compacts conversations")
	restore := SetLLMOverrideForTest(model)
	t.Cleanup(restore)
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r, sessions
}

// TestSideQuestionRequestStartsLikeTheConversation pins why a side question
// reuses the provider's cache: it reaches the model as the conversation's own
// next request would — the same system prompt, injected context, history and
// tools, byte for byte — with the question behind the instruction where the
// next input would go. It also pins the two things that keep the exchange out
// of the conversation: nothing is written to the transcript, and the request
// runs muted under its own query source.
func TestSideQuestionRequestStartsLikeTheConversation(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-prefix"
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)

	// A turn of the conversation, through the whole chain.
	if _, err := RunText(r, llm.WithAgentSessionID(ctx, sid), "and how fast is it?"); err != nil {
		t.Fatal(err)
	}
	turn := model.recorded(t, 0)
	before, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}

	// A foreground sink the side request must not reach, the way a surface's
	// turn installs one.
	deltas := 0
	askCtx := llm.WithStreamSink(ctx, &llm.StreamSink{OnDelta: func(string) { deltas++ }})
	res, err := AskSideQuestion(askCtx, r, sid, "why that approach?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "plain answer" || res.ToolCalled || res.CutOff {
		t.Fatalf("result = %+v, want the plain text answer", res)
	}
	side := model.recorded(t, model.count()-1)

	// Everything the turn's request carried, the side request carries too. The
	// engine writes the turn's rows as each block ends, so the side request
	// carries the answer that turn produced after the turn's own request.
	if len(side.messages) != len(turn.messages)+2 {
		t.Fatalf("side request has %d messages, want the turn's %d plus the stored answer and the question", len(side.messages), len(turn.messages))
	}
	for i := 0; i < len(turn.messages); i++ {
		want, _ := json.Marshal(turn.messages[i])
		got, _ := json.Marshal(side.messages[i])
		if string(want) != string(got) {
			t.Fatalf("message %d differs:\nturn: %s\nside: %s", i, want, got)
		}
	}
	if answer := side.messages[len(turn.messages)]; answer.Role != llm.RoleAssistant || answer.TextContent() != "plain answer" {
		t.Fatalf("side request message %d = (%s, %q), want the turn's stored answer", len(turn.messages), answer.Role, answer.TextContent())
	}
	question := side.messages[len(side.messages)-1]
	if question.Role != llm.RoleUser || !strings.HasSuffix(question.TextContent(), "\n\nwhy that approach?") {
		t.Fatalf("the question must end the side request behind the instruction, got (%s) %q", question.Role, question.TextContent())
	}
	if !strings.HasPrefix(question.TextContent(), SideQuestionPrompt) {
		t.Fatal("the side request's last message does not start with the side-question instruction")
	}
	if strings.Join(toolNames(side.tools), ",") != strings.Join(toolNames(turn.tools), ",") || len(side.tools) == 0 {
		t.Fatalf("side tools %v differ from the turn's %v", toolNames(side.tools), toolNames(turn.tools))
	}
	// Out of the conversation: the transcript is what it was, the foreground
	// sink heard nothing, and the request ran as its own source.
	after, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("the side question wrote to the transcript: %d rows before, %d after", len(before), len(after))
	}
	if deltas != 0 {
		t.Fatalf("the side request reached the foreground sink %d times", deltas)
	}
	if got := QuerySourceFromContext(side.ctx); got != SideQuestionSource {
		t.Fatalf("query source = %q, want %q", got, SideQuestionSource)
	}
	if sink := llm.StreamSinkFrom(side.ctx); sink == nil || sink.OnDelta != nil {
		t.Fatalf("the side request's stream is not muted: %+v", sink)
	}
}

// TestSideQuestionReplaysEarlierExchangesBeforeTheQuestion pins a follow-up's
// context: each kept exchange is a user turn and an assistant turn right before
// the question.
func TestSideQuestionReplaysEarlierExchangesBeforeTheQuestion(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-history"
	model := &sideQuestionScriptLLM{}
	r, _ := newSideQuestionRunner(t, model, sid)
	prior := []SideExchange{{Question: "what is a btw?", Answer: "a side question"}, {Question: "  ", Answer: "dropped"}, {Question: "kept?", Answer: "  "}}
	if _, err := AskSideQuestion(ctx, r, sid, "and the second one?", prior); err != nil {
		t.Fatal(err)
	}
	side := model.recorded(t, 0)
	// The chain's own context sits ahead of the conversation; what this test
	// pins is the tail: the one complete exchange, then the question. An
	// exchange with a blank side is not replayed at all.
	tail := side.messages[len(side.messages)-3:]
	if ex := tail[0]; ex.Role != llm.RoleUser || ex.TextContent() != "what is a btw?" {
		t.Fatalf("exchange question = (%s) %q", ex.Role, ex.TextContent())
	}
	if ex := tail[1]; ex.Role != llm.RoleAssistant || ex.TextContent() != "a side question" {
		t.Fatalf("exchange answer = (%s) %q", ex.Role, ex.TextContent())
	}
	if last := tail[2]; last.Role != llm.RoleUser || !strings.HasSuffix(last.TextContent(), "\n\nand the second one?") {
		t.Fatalf("the question must be last, got (%s) %q", last.Role, last.TextContent())
	}
	for _, msg := range side.messages {
		if strings.Contains(msg.TextContent(), "dropped") || strings.Contains(msg.TextContent(), "kept?") {
			t.Fatalf("an exchange with a blank side was replayed: %q", msg.TextContent())
		}
	}
}

// TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder pins a question
// asked while the conversation waits: a call stored without its result — one
// still executing, or one an approval gate is holding — gets a placeholder
// result in the side request alone, and the stored row is left alone for the
// replay that resumes it (no repair runs on this read).
func TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-pending"
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	pending := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-done", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}},
		llm.ToolCall{ID: "call-gated", Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}})
	// A gate's snapshot is written without a run of its own.
	if err := sessions.AppendNewMessages(ctx, sid, "", []llm.Message{pending, llm.ToolResultMessage("call-done", llm.Text("file contents"))}, "", ""); err != nil {
		t.Fatal(err)
	}
	before, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AskSideQuestion(ctx, r, sid, "why open a shell?", nil); err != nil {
		t.Fatal(err)
	}
	side := model.recorded(t, 0)
	// The chain's own context sits ahead of the conversation; what this test
	// pins is the tail: one placeholder for the gated call, then the question.
	tail := side.messages[len(side.messages)-2:]
	if ph := tail[0]; ph.Role != llm.RoleTool || ph.ToolCallID != "call-gated" || ph.TextContent() != sideQuestionPendingResult {
		t.Fatalf("placeholder = (%s, %s, %q)", ph.Role, ph.ToolCallID, ph.TextContent())
	}
	if last := tail[1]; !strings.HasSuffix(last.TextContent(), "why open a shell?") {
		t.Fatalf("the question must be last, got %q", last.TextContent())
	}
	after, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("the side question changed the stored conversation: %d rows before, %d after", len(before), len(after))
	}
	for i := range before {
		if after[i].RowID != before[i].RowID || after[i].Content != before[i].Content || after[i].PartsJSON != before[i].PartsJSON {
			t.Fatalf("stored message %d changed:\nbefore: %+v\nafter:  %+v", i, before[i], after[i])
		}
	}
}

// TestSideQuestionSummaryIsTheSuggestionsReading pins the wiring the prompt
// suggestion relies on: CompactionService hands out a beside-the-conversation
// summarizer, and it reads like a side question. Nothing is written — a turn's
// end launches the suggestion while the surface is still persisting that turn —
// and a call stored without its result gets a placeholder, so the request is one
// every endpoint accepts. The next-request reading repaired the store first and,
// when that write failed, sent the dangling row as it was (MiniMax: "tool call
// result does not follow tool call (2013)"), which cost the suggestion alone.
func TestSideQuestionSummaryIsTheSuggestionsReading(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-suggest"
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	pending := llm.AssistantMessage(nil,
		llm.ToolCall{ID: "call-gated", Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}})
	if err := sessions.AppendNewMessages(ctx, sid, "", []llm.Message{pending}, "", ""); err != nil {
		t.Fatal(err)
	}
	before, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}

	summarize := CompactionService(r, sessions).SideQuestionSummary(sid)
	if summarize == nil {
		t.Fatal("a loaded runner has no beside-the-conversation summarizer")
	}
	if _, err := summarize(ctx, llm.UserMessage(llm.Text("suggest"))); err != nil {
		t.Fatal(err)
	}
	req := model.recorded(t, 0)
	tail := req.messages[len(req.messages)-3:]
	if tail[0].Role != llm.RoleAssistant || len(tail[0].ToolCalls) != 1 || tail[0].ToolCalls[0].ID != "call-gated" {
		t.Fatalf("the gated call must reach the model: (%s, %+v)", tail[0].Role, tail[0].ToolCalls)
	}
	if ph := tail[1]; ph.Role != llm.RoleTool || ph.ToolCallID != "call-gated" || ph.TextContent() != sideQuestionPendingResult {
		t.Fatalf("placeholder = (%s, %s, %q)", ph.Role, ph.ToolCallID, ph.TextContent())
	}
	if last := tail[2]; last.TextContent() != "suggest" {
		t.Fatalf("the instruction must end the request, got %q", last.TextContent())
	}
	if len(req.tools) == 0 {
		t.Fatal("the suggestion request carries no tools: it would not share the conversation's cached prefix")
	}

	after, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("the suggestion's reading changed the stored conversation: %d rows before, %d after", len(before), len(after))
	}
	for i := range before {
		if after[i].RowID != before[i].RowID || after[i].PartsJSON != before[i].PartsJSON {
			t.Fatalf("stored message %d changed:\nbefore: %+v\nafter:  %+v", i, before[i], after[i])
		}
	}

	// The contrast that matters: the next-request reading does write, and
	// settles the dangling call the suggestion's reading left for the resume.
	next := CompactionService(r, sessions).ConversationSummary(sid)
	if next == nil {
		t.Fatal("a loaded runner has no conversation summarizer")
	}
	if _, err := next(ctx, llm.UserMessage(llm.Text("summarize"))); err != nil {
		t.Fatal(err)
	}
	settled, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(settled) != len(before)-1 {
		t.Fatalf("the next-request reading repairs the store: %d rows before, %d after", len(before), len(settled))
	}
}

// TestWithSideQuestionPendingResults is the pure half: missing results are
// inserted at their own batch's boundary, including mid-history, while orphan
// and duplicate results stay out of this request alone.
func TestWithSideQuestionPendingResults(t *testing.T) {
	calls := llm.AssistantMessage(nil, llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "read_file"}}, llm.ToolCall{ID: "b", Function: llm.FunctionCall{Name: "shell"}})
	complete := []llm.Message{calls, llm.ToolResultMessage("a", llm.Text("1")), llm.ToolResultMessage("b", llm.Text("2"))}
	if got := withPendingToolResults(complete, sideQuestionPendingResult); len(got) != 3 {
		t.Fatalf("a complete list gained messages: %d", len(got))
	}
	if got := withPendingToolResults(nil, sideQuestionPendingResult); got != nil {
		t.Fatalf("nil became %+v", got)
	}
	plain := []llm.Message{llm.UserMessage(llm.Text("hi")), llm.AssistantMessage([]llm.ContentPart{llm.Text("hello")})}
	if got := withPendingToolResults(plain, sideQuestionPendingResult); len(got) != 2 {
		t.Fatalf("a list with no tool call gained messages: %d", len(got))
	}
	// Both calls unanswered: two placeholders, in the assistant's order.
	got := withPendingToolResults([]llm.Message{llm.UserMessage(llm.Text("hi")), calls}, sideQuestionPendingResult)
	if len(got) != 4 || got[2].ToolCallID != "a" || got[3].ToolCallID != "b" {
		t.Fatalf("unanswered calls: %+v", got)
	}
	for _, msg := range got[2:] {
		if msg.Role != llm.RoleTool || msg.TextContent() != sideQuestionPendingResult {
			t.Fatalf("placeholder = (%s, %q)", msg.Role, msg.TextContent())
		}
	}
	buried := []llm.Message{
		calls,
		llm.ToolResultMessage("a", llm.Text("1")),
		llm.ToolResultMessage("orphan", llm.Text("not in this batch")),
		llm.ToolResultMessage("a", llm.Text("duplicate")),
		llm.UserMessage(llm.Text("next turn")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("later answer")}),
	}
	got = withPendingToolResults(buried, sideQuestionPendingResult)
	if len(got) != 5 || got[0].Role != llm.RoleAssistant || got[1].ToolCallID != "a" ||
		got[2].ToolCallID != "b" || got[2].TextContent() != sideQuestionPendingResult ||
		got[3].Role != llm.RoleUser || got[4].Role != llm.RoleAssistant {
		t.Fatalf("mid-history projection = %+v", got)
	}
}

// TestSideQuestionReportsToolCallAndCutOff pins what the engine's board decides
// on: a response that asked for a tool, and one the output budget ended.
func TestSideQuestionReportsToolCallAndCutOff(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-flags"
	model := &sideQuestionScriptLLM{reply: func(n int) *llm.Result {
		if n == 0 {
			msg := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}})
			return &llm.Result{Message: &msg}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("cut shor")})
		return &llm.Result{Message: &msg, StopReason: llm.StopReasonOutputLimit}
	}}
	r, _ := newSideQuestionRunner(t, model, sid)
	toolCalled, err := AskSideQuestion(ctx, r, sid, "read the file?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !toolCalled.ToolCalled || toolCalled.Answer != "" || toolCalled.CutOff {
		t.Fatalf("tool-calling response = %+v", toolCalled)
	}
	cutOff, err := AskSideQuestion(ctx, r, sid, "long answer please", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cutOff.CutOff || cutOff.Answer != "cut shor" || cutOff.ToolCalled {
		t.Fatalf("cut-off response = %+v", cutOff)
	}
}

// TestAskSideQuestionRefusesWhatItCannotAsk pins the refusals before any
// request is made.
func TestAskSideQuestionRefusesWhatItCannotAsk(t *testing.T) {
	ctx := context.Background()
	model := &sideQuestionScriptLLM{}
	r, _ := newSideQuestionRunner(t, model, "cli-btw-refuse")
	if _, err := AskSideQuestion(ctx, r, "cli-btw-refuse", "   ", nil); err == nil {
		t.Fatal("a blank question was sent")
	}
	if _, err := AskSideQuestion(ctx, r, "  ", "why?", nil); err == nil {
		t.Fatal("a question without a conversation was sent")
	}
	if _, err := AskSideQuestion(ctx, &Runner{}, "cli-btw-refuse", "why?", nil); !errors.Is(err, ErrSideQuestionNotLoaded) {
		t.Fatalf("an unloaded runner answered %v, want ErrSideQuestionNotLoaded", err)
	}
	if model.count() != 0 {
		t.Fatalf("a refused question reached the model %d times", model.count())
	}
	// A failed request is the request's own error.
	failing := &sideQuestionScriptLLM{err: errors.New("provider down")}
	loaded, _ := newSideQuestionRunner(t, failing, "cli-btw-fail")
	if _, err := AskSideQuestion(ctx, loaded, "cli-btw-fail", "why?", nil); err == nil || err.Error() != "provider down" {
		t.Fatalf("a failed request came back as %v", err)
	}
}
