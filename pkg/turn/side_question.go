// Side questions (/btw): the engine's record of what a conversation was asked
// beside its turns, and the rules every surface shows the same way.
//
// A side question is answered by one request of its own (run.AskSideQuestion,
// injected here as Ask). It never enters the conversation: nothing is written
// to the transcript, no run starts, and the conversation's agent does not see
// it. What is kept is the exchange — the question and the answer — so the next
// side question of the same conversation reads the ones before it, and a
// surface can show them again.
package turn

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/google/uuid"
)

// sideQuestionHistoryLimit is how many exchanges a conversation keeps. The
// oldest leave first; an exchange that leaves is no longer read by a later
// side question.
const sideQuestionHistoryLimit = 20

// sideQuestionTimeout bounds one question even when its caller stays open.
// It is the same 660-second ceiling Claude Code gives its host-side request.
const sideQuestionTimeout = 660 * time.Second

// The sentences every surface shows, decided once here.
const (
	// SideQuestionUsage answers /btw with no question and nothing to show.
	SideQuestionUsage = "Usage: /btw <your question>"
	// SideQuestionNoService answers where no side-question service is installed.
	// It does not start with the command's name: a hinted example must never
	// read as a usage refusal (TestHintedCommandsAcceptTheirOwnHint).
	SideQuestionNoService = "Side questions cannot be answered here: this surface has no side-question service."
	// SideQuestionBusyReply answers a second question asked while the first is
	// still being answered.
	SideQuestionBusyReply = "A side question is already being answered. Run /btw to read it when it lands."
	// SideQuestionToolCallNotice replaces a response that asked for a tool.
	SideQuestionToolCallNotice = "(The model tried to call a tool instead of answering directly. Try rephrasing or ask in the main conversation.)"
	// SideQuestionNoResponse answers a response that said nothing.
	SideQuestionNoResponse = "No response received."
	// SideQuestionToolTextNotice follows an answer that wrote a tool call or
	// tool output as text: nothing in it was executed.
	SideQuestionToolTextNotice = "/btw cannot run tools: any tool calls or tool output shown above were not executed and may not reflect your actual files or data. Ask in the main conversation to check."
	// SideQuestionToolTextOmitted replaces, in a later side question's context,
	// an answer that wrote tool calls as text.
	SideQuestionToolTextOmitted = "(That answer wrote tool calls as text. Nothing was executed, so it is omitted here.)"
	// SideQuestionCutOffNote follows an answer the output budget ended early.
	SideQuestionCutOffNote = "(This answer was cut off before it finished. Ask again to retry.)"
)

// sideQuestionToolText matches a tool call or its output written as text —
// the markup of the function-calling protocols a provider may echo when it is
// asked to act and has no tool to call.
var sideQuestionToolText = regexp.MustCompile(`<(?:[A-Za-z_]+:)?(?:function_calls?>|invoke\b|tool_call\b|tool_use\b)|</(?:[A-Za-z_]+:)?(?:function_calls|invoke|tool_call|tool_use)>`)

// SideExchange is one side question a conversation kept, with its answer.
type SideExchange struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Omitted marks an answer a later side question must not read again; its
	// Answer is what the surface showed.
	Omitted bool `json:"omitted,omitempty"`
}

// SideQuestionStatus is how one side question ended.
type SideQuestionStatus string

const (
	// SideQuestionAnswered is an answer the conversation keeps.
	SideQuestionAnswered SideQuestionStatus = "answered"
	// SideQuestionSynthetic is a notice about the answer, not an answer: the
	// model asked for a tool. It is shown and not kept.
	SideQuestionSynthetic SideQuestionStatus = "synthetic"
	// SideQuestionFailed is a request that came back with nothing to show for
	// itself; Response says why.
	SideQuestionFailed SideQuestionStatus = "failed"
	// SideQuestionCancelled is a question withdrawn before it was answered.
	SideQuestionCancelled SideQuestionStatus = "cancelled"
	// SideQuestionBusy refuses a question asked while another is in flight.
	SideQuestionBusy SideQuestionStatus = "busy"
)

// SideQuestionOutcome is how one side question ended and what there is to
// show for it. Response is the answer, or the sentence that stands in for
// one.
type SideQuestionOutcome struct {
	ID       string             `json:"id"`
	Status   SideQuestionStatus `json:"status"`
	Question string             `json:"question"`
	Response string             `json:"response"`
	// Kept says the exchange joined the conversation's history, to be read by
	// its next side question.
	Kept bool `json:"kept"`
	// ToolText says the answer wrote a tool call or tool output as text. It is
	// shown with the notice that nothing in it ran, and the next side question
	// reads the sentence that says so in its place.
	ToolText bool `json:"tool_text,omitempty"`
}

// SideQuestionInFlight is a side question still being answered.
type SideQuestionInFlight struct {
	ID       string `json:"id"`
	Question string `json:"question"`
}

// SideQuestionSnapshot is a conversation's side questions as they stand: the
// ones kept, oldest first, and the one still being answered.
type SideQuestionSnapshot struct {
	Exchanges []SideExchange        `json:"exchanges"`
	InFlight  *SideQuestionInFlight `json:"in_flight,omitempty"`
}

// SideQuestionReply is what one side-question request came back with.
type SideQuestionReply struct {
	// Answer is the model's text; empty when it wrote none.
	Answer string
	// ToolCalled reports a response that asked for a tool instead of answering.
	ToolCalled bool
	// CutOff reports an answer the output budget ended early.
	CutOff bool
}

// SideQuestionAskFunc sends one side question against a conversation's own
// context. prior are the conversation's earlier exchanges, already reduced to
// the text the next question may read. The context's cancellation is the
// question being withdrawn.
type SideQuestionAskFunc func(ctx context.Context, sessionID, question string, prior []SideExchange) (SideQuestionReply, error)

// SideQuestionConfig installs the side-question request on a Service. Ask is
// built by the composition root (process.Environment.SideQuestionAsker): the
// conversation's own request chain is not this package's to reach.
type SideQuestionConfig struct {
	Ask SideQuestionAskFunc
}

// WithSideQuestions installs the side-question request on a Service.
func WithSideQuestions(cfg SideQuestionConfig) Option {
	return func(s *Service) {
		if s != nil {
			s.SetSideQuestions(cfg)
		}
	}
}

// SetSideQuestions installs the side-question request after construction.
// A nil Ask leaves the service with none, which is how /btw answers that it
// cannot run here.
func (s *Service) SetSideQuestions(cfg SideQuestionConfig) {
	if s == nil {
		return
	}
	if cfg.Ask == nil {
		s.sideQuestions = nil
		return
	}
	s.sideQuestions = &sideQuestionBoard{ask: cfg.Ask, sessions: map[string]*sideQuestionState{}, timeout: sideQuestionTimeout}
}

// SideQuestions reports a conversation's side questions. Nil exchanges means
// none were kept.
func (s *Service) SideQuestions(sessionID string) SideQuestionSnapshot {
	if s == nil || s.sideQuestions == nil {
		return SideQuestionSnapshot{}
	}
	return s.sideQuestions.snapshot(strings.TrimSpace(sessionID))
}

// ClearSideQuestions drops a conversation's kept exchanges. A question still
// being answered keeps running; only what was kept is dropped.
func (s *Service) ClearSideQuestions(sessionID string) {
	if s == nil || s.sideQuestions == nil {
		return
	}
	s.sideQuestions.clear(strings.TrimSpace(sessionID))
}

// AskSideQuestion asks one side question and returns how it ended. It blocks
// until the answer lands, the request fails, or ctx is cancelled; cancelling
// ctx withdraws the question. A conversation answers one side question at a
// time — a second asked meanwhile is refused as busy — and the exchanges it
// kept are the context the next one reads.
func (s *Service) AskSideQuestion(ctx context.Context, sessionID, question string) SideQuestionOutcome {
	question = strings.TrimSpace(question)
	if strings.TrimSpace(sessionID) == "" || s == nil || s.sideQuestions == nil {
		return SideQuestionOutcome{Status: SideQuestionFailed, Question: question, Response: SideQuestionNoService}
	}
	if question == "" {
		return SideQuestionOutcome{Status: SideQuestionFailed, Response: SideQuestionUsage}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		// Asked into a context that is already done — a surface whose loop is
		// ending, a request withdrawn before it went out: the question is
		// withdrawn before it is asked, and nothing reaches the model.
		return SideQuestionOutcome{Status: SideQuestionCancelled, Question: question}
	}
	sessionID = strings.TrimSpace(sessionID)
	id, prior, busy := s.sideQuestions.begin(sessionID, question)
	if busy {
		return SideQuestionOutcome{Status: SideQuestionBusy, Question: question, Response: SideQuestionBusyReply}
	}
	out := s.sideQuestions.settle(id, question, ctx, sessionID, prior)
	return out
}

// sideQuestionBoard is the record, one state per conversation. Nothing here
// blocks: the request runs outside the lock, so a surface can read and clear a
// conversation's exchanges while a question is being answered.
type sideQuestionBoard struct {
	ask      SideQuestionAskFunc
	timeout  time.Duration
	mu       sync.Mutex
	sessions map[string]*sideQuestionState
}

type sideQuestionState struct {
	exchanges []SideExchange
	inFlight  *SideQuestionInFlight
}

func (b *sideQuestionBoard) stateLocked(sessionID string) *sideQuestionState {
	st, ok := b.sessions[sessionID]
	if !ok {
		st = &sideQuestionState{}
		b.sessions[sessionID] = st
	}
	return st
}

// begin registers question as the conversation's side question in flight and
// returns its id and the exchanges the next question reads. busy refuses a
// question asked while another is still being answered.
func (b *sideQuestionBoard) begin(sessionID, question string) (id string, prior []SideExchange, busy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.stateLocked(sessionID)
	if st.inFlight != nil {
		return "", nil, true
	}
	id = uuid.NewString()
	st.inFlight = &SideQuestionInFlight{ID: id, Question: question}
	prior = replayableSideExchanges(st.exchanges)
	return id, prior, false
}

// replayableSideExchanges is what a later side question reads of the kept
// ones: an answer marked omitted is replaced by the sentence that says so.
func replayableSideExchanges(exchanges []SideExchange) []SideExchange {
	out := make([]SideExchange, 0, len(exchanges))
	for _, ex := range exchanges {
		if ex.Omitted {
			ex.Answer = SideQuestionToolTextOmitted
		}
		out = append(out, ex)
	}
	return out
}

// settle runs the request and records how it ended: the question leaves the
// in-flight slot whatever happens, and only an answer joins the history.
func (b *sideQuestionBoard) settle(id, question string, ctx context.Context, sessionID string, prior []SideExchange) SideQuestionOutcome {
	askCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	out := settleSideQuestion(id, question, func() (SideQuestionReply, error) {
		return b.ask(askCtx, sessionID, question, prior)
	})
	b.mu.Lock()
	st := b.sessions[sessionID]
	if st.inFlight != nil && st.inFlight.ID == id {
		st.inFlight = nil
	}
	if out.Kept {
		st.exchanges = append(st.exchanges, SideExchange{Question: question, Answer: out.Response, Omitted: out.ToolText})
		if len(st.exchanges) > sideQuestionHistoryLimit {
			st.exchanges = append([]SideExchange(nil), st.exchanges[len(st.exchanges)-sideQuestionHistoryLimit:]...)
		}
	}
	if st.inFlight == nil && len(st.exchanges) == 0 {
		delete(b.sessions, sessionID)
	}
	b.mu.Unlock()
	return out
}

func (b *sideQuestionBoard) snapshot(sessionID string) SideQuestionSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.sessions[sessionID]
	out := SideQuestionSnapshot{}
	if st == nil {
		return out
	}
	if len(st.exchanges) > 0 {
		out.Exchanges = append([]SideExchange(nil), st.exchanges...)
	}
	if st.inFlight != nil {
		flight := *st.inFlight
		out.InFlight = &flight
	}
	return out
}

func (b *sideQuestionBoard) clear(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.sessions[sessionID]
	if st == nil {
		return
	}
	st.exchanges = nil
	if st.inFlight == nil {
		delete(b.sessions, sessionID)
	}
}

// settleSideQuestion turns one request's result into the outcome a surface
// shows. Only a real answer is kept: a withdrawn question, a failed request
// and a notice about the answer leave nothing behind.
func settleSideQuestion(id, question string, ask func() (SideQuestionReply, error)) SideQuestionOutcome {
	out := SideQuestionOutcome{ID: id, Question: question}
	reply, err := ask()
	switch {
	case errors.Is(err, context.Canceled):
		out.Status = SideQuestionCancelled
		return out
	case err != nil:
		out.Status = SideQuestionFailed
		out.Response = "(API error: " + llm.ExplainError(err) + ")"
		return out
	case reply.ToolCalled:
		// A provider may return prose and a real tool call in the same message.
		// The call makes the whole response synthetic; the prose is not an answer
		// and must not enter later side-question context.
		out.Status = SideQuestionSynthetic
		out.Response = SideQuestionToolCallNotice
		return out
	case strings.TrimSpace(reply.Answer) == "":
		out.Status = SideQuestionFailed
		out.Response = SideQuestionNoResponse
		return out
	}
	out.Status = SideQuestionAnswered
	out.Response = strings.TrimSpace(reply.Answer)
	// An answer the budget cut short is shown with the sentence that says so
	// and is not kept: a fragment misleads the next question more than it helps.
	if reply.CutOff {
		out.Response += "\n\n" + SideQuestionCutOffNote
		return out
	}
	out.Kept = true
	out.ToolText = sideQuestionToolText.MatchString(out.Response)
	if out.ToolText {
		out.Response += "\n\n" + SideQuestionToolTextNotice
	}
	return out
}
