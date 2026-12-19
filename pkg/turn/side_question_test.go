package turn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// sideQuestionPortFunc adapts a function to the engine's side-question port.
type sideQuestionPortFunc func(ctx context.Context, sessionID, question string) SideQuestionOutcome

func (f sideQuestionPortFunc) AskSideQuestion(ctx context.Context, sessionID, question string) SideQuestionOutcome {
	return f(ctx, sessionID, question)
}

// askSpy is a scripted Ask: what it was asked, with which earlier exchanges,
// and what it answers.
type askSpy struct {
	mu      sync.Mutex
	asks    []string
	priors  [][]SideExchange
	reply   SideQuestionReply
	err     error
	unblock <-chan struct{}
}

func (a *askSpy) ask(ctx context.Context, _ string, question string, prior []SideExchange) (SideQuestionReply, error) {
	a.mu.Lock()
	a.asks = append(a.asks, question)
	a.priors = append(a.priors, append([]SideExchange(nil), prior...))
	a.mu.Unlock()
	if a.unblock != nil {
		// A blocked request ends when the test releases it, or when the
		// question is withdrawn — the way a real request reports its context.
		select {
		case <-a.unblock:
		case <-ctx.Done():
			return SideQuestionReply{}, ctx.Err()
		}
	}
	return a.reply, a.err
}

func (a *askSpy) asked() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.asks)
}

func newSideQuestionService(ask *askSpy) *Service {
	return New(WithSideQuestions(SideQuestionConfig{Ask: ask.ask}))
}

// TestAskSideQuestionKeepsAnAnswerAndReplaysIt: an answer is kept, shown as
// answered, and read by the conversation's next side question.
func TestAskSideQuestionKeepsAnAnswerAndReplaysIt(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "  a side answer\n"}}
	svc := newSideQuestionService(spy)
	first := svc.AskSideQuestion(context.Background(), "s1", "  why this approach?  ")
	if first.Status != SideQuestionAnswered || !first.Kept || first.Response != "a side answer" || first.Question != "why this approach?" || first.ID == "" {
		t.Fatalf("first outcome = %+v", first)
	}
	second := svc.AskSideQuestion(context.Background(), "s1", "and the second one?")
	if second.Status != SideQuestionAnswered || !second.Kept {
		t.Fatalf("second outcome = %+v", second)
	}
	if len(spy.asks) != 2 || spy.asks[0] != "why this approach?" || spy.asks[1] != "and the second one?" {
		t.Fatalf("questions asked = %q", spy.asks)
	}
	if len(spy.priors[0]) != 0 {
		t.Fatalf("a first question reads earlier exchanges: %+v", spy.priors[0])
	}
	if len(spy.priors[1]) != 1 || spy.priors[1][0] != (SideExchange{Question: "why this approach?", Answer: "a side answer"}) {
		t.Fatalf("the second question did not read the first exchange: %+v", spy.priors[1])
	}
	snap := svc.SideQuestions("s1")
	if len(snap.Exchanges) != 2 || snap.InFlight != nil {
		t.Fatalf("snapshot = %+v", snap)
	}
	// Another conversation's questions are its own.
	if other := svc.SideQuestions("s2"); len(other.Exchanges) != 0 || other.InFlight != nil {
		t.Fatalf("another conversation's snapshot = %+v", other)
	}
	// The wire shape a surface reads.
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"status":"answered"`, `"kept":true`, `"question":"why this approach?"`, `"response":"a side answer"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("outcome JSON %s lacks %s", raw, want)
		}
	}
}

// TestAskSideQuestionRefusesASecondQuestionInFlight: one question at a time
// per conversation. The one in flight is reported while it runs and forgotten
// when it lands.
func TestAskSideQuestionRefusesASecondQuestionInFlight(t *testing.T) {
	unblock := make(chan struct{})
	spy := &askSpy{reply: SideQuestionReply{Answer: "the answer"}, unblock: unblock}
	svc := newSideQuestionService(spy)
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(context.Background(), "s1", "the first") }()
	deadline := time.After(5 * time.Second)
	for spy.asked() == 0 {
		select {
		case <-deadline:
			t.Fatal("the first question never reached the request")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if snap := svc.SideQuestions("s1"); snap.InFlight == nil || snap.InFlight.Question != "the first" {
		t.Fatalf("in flight = %+v, want the first question", snap.InFlight)
	}
	busy := svc.AskSideQuestion(context.Background(), "s1", "the second")
	if busy.Status != SideQuestionBusy || busy.Kept || busy.Response != SideQuestionBusyReply {
		t.Fatalf("second outcome = %+v, want busy", busy)
	}
	if spy.asked() != 1 {
		t.Fatalf("a refused question reached the request: %d asks", spy.asked())
	}
	close(unblock)
	first := <-done
	if first.Status != SideQuestionAnswered || !first.Kept {
		t.Fatalf("first outcome = %+v", first)
	}
	if snap := svc.SideQuestions("s1"); snap.InFlight != nil || len(snap.Exchanges) != 1 {
		t.Fatalf("snapshot after the answer = %+v", snap)
	}
	// The conversation is free again.
	again := svc.AskSideQuestion(context.Background(), "s1", "the second")
	if again.Status != SideQuestionAnswered {
		t.Fatalf("third outcome = %+v", again)
	}
}

// TestAskSideQuestionKeepsOnlyAnswers: a failed request, a notice about the
// answer and a withdrawn question are shown and leave nothing behind.
func TestAskSideQuestionKeepsOnlyAnswers(t *testing.T) {
	cases := []struct {
		name   string
		spy    *askSpy
		cancel bool
		status SideQuestionStatus
		reply  string
	}{
		{name: "failed", spy: &askSpy{err: errors.New("provider down")}, status: SideQuestionFailed, reply: "(API error: provider down)"},
		{name: "tool call", spy: &askSpy{reply: SideQuestionReply{ToolCalled: true}}, status: SideQuestionSynthetic, reply: SideQuestionToolCallNotice},
		{name: "text and tool call", spy: &askSpy{reply: SideQuestionReply{Answer: "I will read it", ToolCalled: true}}, status: SideQuestionSynthetic, reply: SideQuestionToolCallNotice},
		{name: "silent", spy: &askSpy{}, status: SideQuestionFailed, reply: SideQuestionNoResponse},
		{name: "cancelled", spy: &askSpy{err: context.Canceled}, status: SideQuestionCancelled, reply: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSideQuestionService(tc.spy)
			out := svc.AskSideQuestion(context.Background(), "s", "why?")
			if out.Status != tc.status || out.Kept || out.Response != tc.reply {
				t.Fatalf("outcome = %+v, want (%s, %q)", out, tc.status, tc.reply)
			}
			if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
				t.Fatalf("a non-answer left something behind: %+v", snap)
			}
		})
	}
	// A question withdrawn through its context: the request reports the
	// cancellation and the outcome says so, with nothing kept.
	spy := &askSpy{reply: SideQuestionReply{Answer: "too late"}, unblock: make(chan struct{})}
	svc := newSideQuestionService(spy)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(ctx, "s", "withdrawn?") }()
	for spy.asked() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	out := <-done
	if out.Status != SideQuestionCancelled || out.Kept || out.Response != "" {
		t.Fatalf("withdrawn outcome = %+v", out)
	}
	if snap := svc.SideQuestions("s"); snap.InFlight != nil || len(snap.Exchanges) != 0 {
		t.Fatalf("a withdrawn question left something behind: %+v", snap)
	}
}

// TestAskSideQuestionMarksToolTextAndCutOffAnswers: an answer that wrote tool
// calls as text is shown with the notice and read back as omitted; a cut-off
// answer is shown with its note and not kept.
func TestAskSideQuestionMarksToolTextAndCutOffAnswers(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "Let me read it.\n<invoke name=\"read_file\">\n{\"path\":\"a.go\"}\n</invoke>"}}
	svc := newSideQuestionService(spy)
	toolText := svc.AskSideQuestion(context.Background(), "s", "what is in a.go?")
	if !toolText.Kept || !toolText.ToolText {
		t.Fatalf("tool-text outcome = %+v", toolText)
	}
	if !strings.HasPrefix(toolText.Response, "Let me read it.") || !strings.HasSuffix(toolText.Response, SideQuestionToolTextNotice) {
		t.Fatalf("tool-text response = %q", toolText.Response)
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 1 || !snap.Exchanges[0].Omitted {
		t.Fatalf("kept exchange = %+v", snap.Exchanges)
	}
	spy.reply = SideQuestionReply{Answer: "cut short", CutOff: true}
	cutOff := svc.AskSideQuestion(context.Background(), "s", "a long one please")
	if cutOff.Status != SideQuestionAnswered || cutOff.Kept || cutOff.Response != "cut short\n\n"+SideQuestionCutOffNote {
		t.Fatalf("cut-off outcome = %+v", cutOff)
	}
	// The next question reads the tool-text answer as omitted, and the cut-off
	// answer not at all.
	spy.reply = SideQuestionReply{Answer: "fine"}
	svc.AskSideQuestion(context.Background(), "s", "and now?")
	if len(spy.priors) != 3 {
		t.Fatalf("asks = %d", len(spy.priors))
	}
	prior := spy.priors[2]
	if len(prior) != 1 || prior[0].Answer != SideQuestionToolTextOmitted || prior[0].Question != "what is in a.go?" {
		t.Fatalf("the third question read %+v", prior)
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 2 {
		t.Fatalf("kept exchanges = %+v, want the tool-text answer and the fine one", snap.Exchanges)
	}
}

// TestSideQuestionHistoryKeepsTheLatestTwenty: the oldest exchange leaves.
func TestSideQuestionHistoryKeepsTheLatestTwenty(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	for i := 0; i < sideQuestionHistoryLimit+3; i++ {
		question := "q" + strings.Repeat("x", i)
		spy.reply = SideQuestionReply{Answer: "a" + strings.Repeat("y", i)}
		if out := svc.AskSideQuestion(context.Background(), "s", question); !out.Kept {
			t.Fatalf("question %d was not kept: %+v", i, out)
		}
	}
	snap := svc.SideQuestions("s")
	if len(snap.Exchanges) != sideQuestionHistoryLimit {
		t.Fatalf("kept %d exchanges, want %d", len(snap.Exchanges), sideQuestionHistoryLimit)
	}
	if snap.Exchanges[0].Question != "q"+strings.Repeat("x", 3) || snap.Exchanges[len(snap.Exchanges)-1].Question != "q"+strings.Repeat("x", sideQuestionHistoryLimit+2) {
		t.Fatalf("the wrong exchanges left: first %q, last %q", snap.Exchanges[0].Question, snap.Exchanges[len(snap.Exchanges)-1].Question)
	}
}

// TestClearSideQuestionsDropsTheKeptOnes: a surface's clear empties the
// history, and the next question starts with no earlier exchanges.
func TestClearSideQuestionsDropsTheKeptOnes(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	svc.AskSideQuestion(context.Background(), "s", "first?")
	svc.ClearSideQuestions("s")
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 {
		t.Fatalf("exchanges survived the clear: %+v", snap.Exchanges)
	}
	svc.AskSideQuestion(context.Background(), "s", "second?")
	if len(spy.priors[1]) != 0 {
		t.Fatalf("the next question read the cleared exchanges: %+v", spy.priors[1])
	}
	// Clearing a conversation with none, and on a service with none, is a
	// no-op rather than a panic.
	svc.ClearSideQuestions("nobody")
	(*Service)(nil).ClearSideQuestions("s")
	if snap := (*Service)(nil).SideQuestions("s"); snap.Exchanges != nil || snap.InFlight != nil {
		t.Fatalf("a nil service answered %+v", snap)
	}
}

// TestServiceWithoutSideQuestionsSaysSo: /btw on a service that was given no
// request answers that it cannot run here, and asks nothing.
func TestServiceWithoutSideQuestionsSaysSo(t *testing.T) {
	out := New().AskSideQuestion(context.Background(), "s", "why?")
	if out.Status != SideQuestionFailed || out.Response != SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
	if out := (*Service)(nil).AskSideQuestion(context.Background(), "s", "why?"); out.Response != SideQuestionNoService {
		t.Fatalf("nil service outcome = %+v", out)
	}
	spy := &askSpy{}
	svc := newSideQuestionService(spy)
	if out := svc.AskSideQuestion(context.Background(), "s", "   "); out.Status != SideQuestionFailed || out.Response != SideQuestionUsage {
		t.Fatalf("blank question outcome = %+v", out)
	}
	if out := svc.AskSideQuestion(context.Background(), "", "why?"); out.Response != SideQuestionNoService {
		t.Fatalf("no conversation outcome = %+v", out)
	}
	if spy.asked() != 0 {
		t.Fatalf("a refused question reached the request %d times", spy.asked())
	}
}

// TestAskSideQuestionIntoACancelledContextIsWithdrawn: a question asked into
// a context that is already done never reaches the request and is settled as
// withdrawn — the same outcome a question withdrawn on the way gets.
func TestAskSideQuestionIntoACancelledContextIsWithdrawn(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "never sent"}}
	svc := newSideQuestionService(spy)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := svc.AskSideQuestion(ctx, "s", "too late?")
	if out.Status != SideQuestionCancelled || out.Kept || out.Response != "" || out.Question != "too late?" {
		t.Fatalf("outcome = %+v, want withdrawn with nothing kept", out)
	}
	if spy.asked() != 0 {
		t.Fatalf("a withdrawn question reached the request %d times", spy.asked())
	}
	if snap := svc.SideQuestions("s"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
		t.Fatalf("a withdrawn question left something behind: %+v", snap)
	}
	// The conversation is free for the next question all the same.
	spy.reply = SideQuestionReply{Answer: "fine"}
	if again := svc.AskSideQuestion(context.Background(), "s", "and now?"); !again.Kept {
		t.Fatalf("the next question = %+v", again)
	}
}

// TestSideQuestionStateIsAllocatedOnlyWhileItHasSomethingToKeep: reads and
// clear do not allocate arbitrary session ids, and an empty settled state is
// removed instead of living for the rest of the process.
func TestSideQuestionStateIsAllocatedOnlyWhileItHasSomethingToKeep(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "answer"}}
	svc := newSideQuestionService(spy)
	svc.SideQuestions("random")
	svc.ClearSideQuestions("random")
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("reads allocated sessions: %+v", svc.sideQuestions.sessions)
	}
	spy.err = errors.New("provider down")
	if out := svc.AskSideQuestion(context.Background(), "failed", "why?"); out.Status != SideQuestionFailed {
		t.Fatalf("failed outcome = %+v", out)
	}
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("an empty failed session was retained: %+v", svc.sideQuestions.sessions)
	}
	spy.err = nil
	if out := svc.AskSideQuestion(context.Background(), "kept", "why?"); !out.Kept {
		t.Fatalf("kept outcome = %+v", out)
	}
	svc.ClearSideQuestions("kept")
	if len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("clear retained an empty session: %+v", svc.sideQuestions.sessions)
	}
}

// TestAskSideQuestionHasAFiniteDeadline: a caller that never closes cannot
// leave one question in flight forever. The request observes the deadline and
// the board becomes empty and ready for another question.
func TestAskSideQuestionHasAFiniteDeadline(t *testing.T) {
	spy := &askSpy{unblock: make(chan struct{})}
	svc := newSideQuestionService(spy)
	svc.sideQuestions.timeout = 10 * time.Millisecond
	done := make(chan SideQuestionOutcome, 1)
	go func() { done <- svc.AskSideQuestion(context.Background(), "s", "slow?") }()
	select {
	case out := <-done:
		if out.Status != SideQuestionFailed || out.Kept || !strings.Contains(out.Response, "context deadline exceeded") {
			t.Fatalf("deadline outcome = %+v", out)
		}
	case <-time.After(time.Second):
		t.Fatal("the side question did not end at its deadline")
	}
	if snap := svc.SideQuestions("s"); snap.InFlight != nil || len(snap.Exchanges) != 0 || len(svc.sideQuestions.sessions) != 0 {
		t.Fatalf("deadline left state behind: %+v", snap)
	}
}

// TestExecBtwAnswersThroughThePort is the baseline every surface has: a /btw
// line answered through the port the surface installed, with the question's
// inner spacing kept and nothing sent to the model.
func TestExecBtwAnswersThroughThePort(t *testing.T) {
	spy := &askSpy{reply: SideQuestionReply{Answer: "the answer"}}
	svc := newSideQuestionService(spy)
	ctx := Context{SessionID: "s1", SideQuestion: svc, Surface: SurfaceWebChat}
	res := Execute(ctx, "/btw why  this   approach?")
	if !res.Handled || res.Reply != "the answer" || res.ShouldContinueRun {
		t.Fatalf("result = %+v", res)
	}
	if spy.asks[0] != "why  this   approach?" {
		t.Fatalf("question asked = %q, want the line after the command with its spacing", spy.asks[0])
	}
	// No question is a usage line.
	if res := Execute(ctx, "/btw"); !res.Handled || res.Reply != SideQuestionUsage {
		t.Fatalf("bare result = %+v", res)
	}
	if res := Execute(ctx, "/btw   "); !res.Handled || res.Reply != SideQuestionUsage {
		t.Fatalf("blank result = %+v", res)
	}
	// No port, or no conversation, says so rather than reaching the model.
	if res := Execute(Context{SessionID: "s1", Surface: SurfaceWebChat}, "/btw why?"); !res.Handled || res.Reply != SideQuestionNoService {
		t.Fatalf("no-port result = %+v", res)
	}
	if res := Execute(Context{SideQuestion: svc, Surface: SurfaceWebChat}, "/btw why?"); !res.Handled || res.Reply != SideQuestionNoService {
		t.Fatalf("no-session result = %+v", res)
	}
	if spy.asked() != 1 {
		t.Fatalf("asks = %d, want 1", spy.asked())
	}
	// A withdrawn question has one sentence of its own.
	spy.err = context.Canceled
	if res := Execute(ctx, "/btw withdrawn?"); !res.Handled || res.Reply != "The side question was cancelled." {
		t.Fatalf("cancelled result = %+v", res)
	}
	// The question runs on the CommandContext the surface hands in: one
	// already cancelled withdraws the question before any answer.
	blocked := &askSpy{reply: SideQuestionReply{Answer: "never"}, unblock: make(chan struct{})}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = Execute(Context{SessionID: "s1", SideQuestion: newSideQuestionService(blocked), Surface: SurfaceTUI, CommandContext: cctx}, "/btw too late?")
	if !res.Handled || res.Reply != "The side question was cancelled." {
		t.Fatalf("a cancelled command context result = %+v", res)
	}
}

// TestBtwCommandIsOfferedWhereAConversationIsTyped pins the registry: the
// terminal and the web chat (the VS Code panel's socket runs as the web
// chat), never a channel; usable while a turn runs; hidden in a subagent's
// own view.
func TestBtwCommandIsOfferedWhereAConversationIsTyped(t *testing.T) {
	cmd, ok := Find("btw")
	if !ok {
		t.Fatal("/btw is not a built-in command")
	}
	if !cmd.SupportsInlineArgs || cmd.ArgumentHint != "[question]" || cmd.Visibility != VisibilityPublic {
		t.Fatalf("registry entry = %+v", cmd)
	}
	if cmd.Category != "general" || cmd.ActionKind != "immediate" {
		t.Fatalf("category %q, action kind %q", cmd.Category, cmd.ActionKind)
	}
	listed := func(surface Surface, opts DiscoveryOptions) bool {
		for _, c := range VisibleWithOptions(surface, opts) {
			if c.Name == "btw" {
				return true
			}
		}
		return false
	}
	if !listed(SurfaceTUI, DiscoveryOptions{}) || !listed(SurfaceWebChat, DiscoveryOptions{}) {
		t.Fatal("/btw must be offered on the terminal and the web chat")
	}
	if !listed(SurfaceTUI, DiscoveryOptions{DuringRun: true}) || !listed(SurfaceWebChat, DiscoveryOptions{DuringRun: true}) {
		t.Fatal("/btw must stay offered while a turn runs")
	}
	if listed(SurfaceChannel, DiscoveryOptions{}) {
		t.Fatal("/btw must not be offered to a channel adapter")
	}
	if listed(SurfaceTUI, DiscoveryOptions{SubagentView: true}) {
		t.Fatal("/btw must be hidden in a subagent's own view")
	}
	if res := Execute(Context{Surface: SurfaceWebChat, SessionSource: state.SessionSourceWorkshop, SessionID: "s"}, "/btw why?"); res.Handled {
		t.Fatalf("Workshop handled /btw as a side question: %+v", res)
	}
	// On a channel it is not a command: the line is the user's own text.
	if res := Execute(Context{Surface: SurfaceChannel, SessionID: "s"}, "/btw why?"); res.Handled || res.Reply != "" {
		t.Fatalf("a channel result = %+v, want pass-through", res)
	}
	// Inline arguments are the question, so there is nothing to refuse.
	if _, refuse := InlineArgsRefusal("btw", []string{"why?"}); refuse {
		t.Fatal("/btw refused its own question")
	}
	if !IsBuiltinName("btw") {
		t.Fatal("a skill named btw must not take the name")
	}
}
