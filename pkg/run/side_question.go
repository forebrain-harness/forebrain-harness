// Side questions (/btw): one question answered from a conversation's own
// context, sent the way that conversation's next request would have carried
// it, without entering the conversation. It is the engine's port of Claude
// Code's /btw — a separate lightweight exchange that shares the cached prefix
// and runs no tool.
package run

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// SideQuestionSource is the query source a side question's request runs under:
// the retry policy treats it as a foreground request, and no ledger counts it
// as a turn of the conversation.
const SideQuestionSource = "side_question"

// SideExchange is one earlier side question of a conversation and the answer
// the next one reads back as context.
type SideExchange struct {
	Question string
	Answer   string
}

// SideQuestionPrompt is the instruction ahead of the question in a side
// question's request. Like every text that reaches the model it is a
// compile-time constant, provider-neutral and byte-stable: nothing in it names
// a model, a tool or a vendor.
const SideQuestionPrompt = `This is a side question from the user about the conversation above. Answer it directly, in this one response.

- This is a separate exchange. The work in the main conversation is not paused and will not see it: do not describe yourself as interrupted, and do not mention what you were doing before the question.
- You have no tools here, and nothing you write is executed. Do not write tool calls or tool output as text. If the answer would need a file read, a command or a search, say that it cannot be checked from a side question and suggest asking in the main conversation.
- Use only what the conversation above already says. If it does not say, answer that you do not know, and do not offer to look it up.
- This is a single reply with no follow-up turns: do not promise a later action.`

// sideQuestionPendingResult stands in, for this request only, for the result
// of a call the running turn has not finished yet — one still executing, or
// one waiting at an approval gate. The conversation's own messages are not
// touched: the placeholder is appended to the side question's copy.
const sideQuestionPendingResult = "[No result yet: this call is still running in the main conversation]"

// ErrSideQuestionNotLoaded reports a conversation whose request chain is not
// built — a runner that has not loaded, or has no transcript store.
var ErrSideQuestionNotLoaded = errors.New("side question: the conversation is not loaded")

// SideQuestionResult is what one side-question request came back with.
type SideQuestionResult struct {
	// Answer is the model's text, trimmed. Empty when it wrote none.
	Answer string
	// ToolCalled reports a response that asked for a tool instead of
	// answering. Nothing ran: the chain a side question rides executes no
	// tool, so the request is what the conversation's own tools made of it.
	ToolCalled bool
	// CutOff reports an answer the output budget ended early.
	CutOff bool
}

// AskSideQuestion sends one side question as the conversation's next request
// would be sent: its head and history, its tools, through the chain that
// shapes a request's prefix — the same bytes every turn of the conversation
// starts with, so the provider's cache answers for all but the question.
//
// The context is the stored conversation, which a running turn writes as each
// of its blocks ends — so a question asked while the turn is still working
// reads everything the turn has completed so far, and never the response
// still streaming. A call the turn has not answered yet — one still
// executing, or one waiting at an approval gate — gets a placeholder result
// in this request alone, so the provider accepts the message list.
//
// prior are the conversation's earlier side questions, replayed as their own
// user and assistant turns before the question, so a follow-up reads what was
// asked before. Nothing is written to the transcript and no run is started:
// the conversation's agent never sees the exchange.
func AskSideQuestion(ctx context.Context, r *Runner, sessionID, question string, prior []SideExchange) (SideQuestionResult, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return SideQuestionResult{}, errors.New("side question: the question is empty")
	}
	sessionID = strings.TrimSpace(sessionID)
	if r == nil || sessionID == "" {
		return SideQuestionResult{}, ErrSideQuestionNotLoaded
	}
	r.mu.load.RLock()
	main, transcript, chain := r.main, r.transcript, r.summaryLLM
	r.mu.load.RUnlock()
	if main == nil || chain == nil || transcript.store == nil {
		return SideQuestionResult{}, ErrSideQuestionNotLoaded
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The conversation's own scope: its session, its stored model row (a
	// request sent outside a turn reaches the chain with no selection and
	// would fall through to the agent's default — another provider, with none
	// of the cached prefix), and the source the retry policy reads. The stream
	// is muted so nothing of this request reaches the foreground transcript.
	ctx = llm.WithAgentSessionID(ctx, sessionID)
	ctx = r.conversationModelSelection(ctx, sessionID)
	ctx = WithQuerySource(ctx, SideQuestionSource)
	ctx = llm.WithMutedForegroundStream(ctx)
	ctx = llm.WithoutOutputLimitContinuation(ctx)
	prefix, tools, err := r.sideQuestionPrefix(ctx, transcript, main.Tools(), sessionID)
	if err != nil {
		return SideQuestionResult{}, err
	}
	messages := sideQuestionMessages(prefix, question, prior)
	res, err := chain.Execute(ctx, messages, tools)
	if err != nil {
		slog.DebugContext(ctx, "side question failed", "session", sessionID, "err", err)
		return SideQuestionResult{}, err
	}
	if res == nil || res.Message == nil {
		return SideQuestionResult{}, nil
	}
	return SideQuestionResult{
		Answer:     strings.TrimSpace(res.Message.TextContent()),
		ToolCalled: len(res.Message.ToolCalls) > 0,
		CutOff:     llm.OutputLimitReached(res.StopReason),
	}, nil
}

// sideQuestionPrefix is the conversation a side question is asked beside,
// resolved the way a compaction's summary request resolves it
// (conversationSummarizer) so the request starts with the bytes the
// conversation's own requests start with.
func (r *Runner) sideQuestionPrefix(ctx context.Context, transcript transcriptSession, tools []*llm.Tool, sessionID string) ([]llm.Message, []*llm.Tool, error) {
	head := transcript.head(ctx)
	// A fork runs on the system frozen at its birth (decision D6), so its
	// head is that system and its tools are the fork runtime's — the same
	// prefix its continuation replays.
	if frozen, ok, ferr := transcript.store.SessionPromptState(ctx, sessionID, forkSystemPromptKey); ferr == nil && ok && strings.TrimSpace(frozen) != "" {
		head = []llm.Message{llm.SystemMessage(frozen)}
		tools = r.LoadedTools()
		transcript = transcriptSession{store: transcript.store, systemPrompt: frozen, resolver: r.FileResolver}
	}
	history, err := transcript.sideQuestionHistory(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	prefix := make([]llm.Message, 0, len(head)+len(history)+1)
	prefix = append(prefix, head...)
	prefix = append(prefix, r.withTurnActivations(sessionID, history)...)
	return withPendingToolResults(prefix, sideQuestionPendingResult), tools, nil
}

// sideQuestionHistory is the stored conversation as history reads it, minus
// the repair. A side question may be asked while the conversation waits at an
// approval gate, and the dangling tool_calls row that wait persisted must
// survive for the replay that resumes it; the placeholder results the side
// request needs are appended to its own copy instead.
func (t transcriptSession) sideQuestionHistory(ctx context.Context, sessionID string) ([]sideHistoryRow, error) {
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	out := make([]sideHistoryRow, 0, len(transcript))
	for i, msg := range transcript {
		out = append(out, sideHistoryRow{rowID: entries[i].RowID, msg: msg})
	}
	return out, nil
}

// sideHistoryRow is one stored row of the history a side question reads: the
// message the model is sent, and the row it came from.
type sideHistoryRow struct {
	rowID int64
	msg   llm.Message
}

// turnActivationBoard is what a conversation's in-flight turn carries that no
// stored row has: the explicit skill activations its requests are built with
// (explicitSkillActivationMessage — ephemeral by design, see
// TestExplicitSkillActivationMessageIsEphemeral). One slot per conversation, set
// when a turn's skills are loaded (beginTurnActivations) and cleared when the
// turn returns, so a side question asked beside the turn reads what the turn's
// own request reads, and one asked after it reads what the conversation's next
// turn would: nothing. Nothing here blocks a turn: the board has its own lock
// and is read only while a side request is being built.
type turnActivationBoard struct {
	mu    sync.Mutex
	slots map[string]turnActivations
}

// turnActivations is one in-flight turn's record. userRowID is the turn's own
// user row when the run could tell it was: the newest row when the run began
// was a user row (the surface stored it before the run — every surface does,
// turn.PersistUserTurn) whose text the turn's input carries, the test
// transcriptSession.build makes of the same row. startRowID is the newest row
// there was when the run began, so a run that stores its own user row at its
// first flush (RunText, a hook) finds it as the first user row the person
// typed after that row; startKnown is false when that row could not be read,
// and then nothing stored is searched at all.
type turnActivations struct {
	activations []explicitSkillActivation
	inputText   string
	userRowID   int64
	startRowID  int64
	startKnown  bool
}

func (b *turnActivationBoard) begin(sessionID string, rec turnActivations) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.slots == nil {
		b.slots = map[string]turnActivations{}
	}
	b.slots[sessionID] = rec
}

func (b *turnActivationBoard) end(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.slots, sessionID)
}

func (b *turnActivationBoard) forSession(sessionID string) (turnActivations, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.slots[sessionID]
	return rec, ok
}

// endTurnActivations ends whatever record a conversation's previous turn
// left: a new turn reads only its own skills. A resumed run is not a new turn
// — the approval gate paused the same one, and the record still names its user
// row — and neither is a child run of this Runner, which runs on a session of
// its own.
func (r *Runner) endTurnActivations(ctx context.Context) {
	if r == nil || tool.ToolApprovalResumeFromContext(ctx) != nil || tool.IsSubagentRunFromContext(ctx) {
		return
	}
	if sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sessionID != "" {
		r.turnActivations.end(sessionID)
	}
}

// beginTurnActivations records the turn's explicit skill activations for the
// side questions asked beside it; the returned func clears the record when the
// turn returns. Nil means the turn neither carries one nor owns one — a turn
// without a /<skill> selection, or a child of this Runner
// (withoutExplicitSkills) — so there is nothing to record and, crucially,
// nothing for its return to clear: a child never ends its parent's record.
//
// A resumed run is the same turn, paused at an approval gate: it keeps the
// record its first attempt made — that one still names the turn's user row,
// which a fresh one could not find, the parked tool_calls row being the newest
// row now — whether or not the resume carries the selection again, and it
// owns that record's end like the attempt that made it.
func (r *Runner) beginTurnActivations(ctx, preloaded context.Context, parts []llm.ContentPart) func() {
	if r == nil {
		return nil
	}
	// Keyed by the conversation whose transcript the turn's requests read —
	// the same id AskSideQuestion is asked against.
	sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sessionID == "" || r.SessionStore == nil {
		return nil
	}
	end := func() { r.turnActivations.end(sessionID) }
	if _, kept := r.turnActivations.forSession(sessionID); kept && tool.ToolApprovalResumeFromContext(ctx) != nil {
		return end
	}
	activations, ok := explicitSkillActivationsFromContext(preloaded)
	if !ok {
		return nil
	}
	rec := turnActivations{activations: activations, inputText: llm.TextContent(parts...)}
	if last, err := r.SessionStore.LastTranscriptRowID(ctx, sessionID); err == nil {
		rec.startRowID, rec.startKnown = last, true
		if anchor, err := r.SessionStore.LatestUserMessageRowID(ctx, sessionID); err == nil && anchor > 0 && anchor == last {
			rec.userRowID = anchor
		}
	}
	r.turnActivations.begin(sessionID, rec)
	return end
}

// withTurnActivations is the history a side question reads, with the in-flight
// turn's explicit skill activations where its own request carries them: ahead
// of the turn's user row (transcriptSession.build). The run's own user row is
// found by id, and trusted only while it still reads as that row
// (turnOwnsRow). Otherwise the activations go ahead of the first row the
// person typed after the run began — the row a run without a surface row
// stores at its first flush — and a history that has no such row, or whose
// rows could not be read when the run began (asked before that flush; a
// compaction has replaced it) gets them after everything stored: late is
// better than absent, and the question still follows them.
func (r *Runner) withTurnActivations(sessionID string, history []sideHistoryRow) []llm.Message {
	rec, ok := r.turnActivations.forSession(sessionID)
	out := make([]llm.Message, 0, len(history)+len(rec.activations))
	if !ok || len(rec.activations) == 0 {
		for _, row := range history {
			out = append(out, row.msg)
		}
		return out
	}
	pos := activationPosition(rec, history)
	for i := 0; i < pos; i++ {
		out = append(out, history[i].msg)
	}
	// Built per request, as the turn's own request builds them: the chain
	// this copy goes through may rewrite a message in place.
	for _, activation := range rec.activations {
		out = append(out, explicitSkillActivationMessage(activation))
	}
	for i := pos; i < len(history); i++ {
		out = append(out, history[i].msg)
	}
	return out
}

// activationPosition is the history index the in-flight turn's activations go
// ahead of; len(history) when nothing stored marks the turn's user row.
func activationPosition(rec turnActivations, history []sideHistoryRow) int {
	if rec.userRowID > 0 {
		for i := range history {
			if history[i].rowID == rec.userRowID {
				if turnOwnsRow(rec, history[i].msg) {
					return i
				}
				break
			}
		}
	}
	if !rec.startKnown {
		return len(history)
	}
	for i := range history {
		if history[i].rowID > rec.startRowID && history[i].msg.Role == llm.RoleUser && !history[i].msg.IsMeta {
			return i
		}
	}
	return len(history)
}

// turnOwnsRow is transcriptSession.build's own test of a stored user row —
// "this is the plain message the surface wrote for my input": the turn's
// input carries the row's text. A run entered without a surface row, over a
// conversation whose newest row is an older message the person typed, fails
// it and is placed by the row it stores itself.
func turnOwnsRow(rec turnActivations, msg llm.Message) bool {
	text := llm.TextContent(msg.Parts...)
	return text != "" && strings.Contains(rec.inputText, text)
}

// withPendingToolResults makes a provider-valid copy without repairing the
// stored transcript. For every assistant tool-call batch, answered results
// keep their place and each missing result is inserted before the next user or
// assistant message (or at the tail), carrying pendingResult. This covers both
// a live call at the tail and a dangling call buried in an interrupted older
// turn. Orphan and duplicate tool results are omitted only from this copy:
// RepairDanglingToolResults would exclude them from a normal turn too, but this
// function never writes that repair back. A complete list reaches the model byte
// for byte unchanged. It is how a side question reads a conversation waiting at
// an approval gate, and how any read falls back when that repair cannot be
// written (see transcriptSession.history).
func withPendingToolResults(messages []llm.Message, pendingResult string) []llm.Message {
	if len(messages) == 0 {
		return messages
	}
	out := make([]llm.Message, 0, len(messages))
	for i := 0; i < len(messages); {
		msg := messages[i]
		if msg.Role != llm.RoleAssistant || len(msg.ToolCalls) == 0 {
			// A tool result is valid only inside the batch handled below. One
			// outside it is an orphan and stays out of the side request.
			if msg.Role != llm.RoleTool {
				out = append(out, msg)
			}
			i++
			continue
		}
		out = append(out, msg)
		answered := make(map[string]bool, len(msg.ToolCalls))
		j := i + 1
		for ; j < len(messages) && messages[j].Role == llm.RoleTool; j++ {
			result := messages[j]
			known := false
			for _, call := range msg.ToolCalls {
				if call.ID == result.ToolCallID {
					known = true
					break
				}
			}
			if !known || answered[result.ToolCallID] {
				continue
			}
			answered[result.ToolCallID] = true
			out = append(out, result)
		}
		for _, call := range msg.ToolCalls {
			if !answered[call.ID] {
				out = append(out, llm.ToolResultMessage(call.ID, llm.Text(pendingResult)))
			}
		}
		i = j
	}
	return out
}

// sideQuestionMessages is the whole request: the conversation, then each
// earlier exchange as a user turn and an assistant turn, then the question
// behind the instruction.
func sideQuestionMessages(prefix []llm.Message, question string, prior []SideExchange) []llm.Message {
	out := make([]llm.Message, 0, len(prefix)+2*len(prior)+1)
	out = append(out, prefix...)
	for _, ex := range prior {
		q := strings.TrimSpace(ex.Question)
		a := strings.TrimSpace(ex.Answer)
		if q == "" || a == "" {
			continue
		}
		out = append(out, llm.UserMessage(llm.Text(q)))
		out = append(out, llm.AssistantMessage([]llm.ContentPart{llm.Text(a)}))
	}
	out = append(out, llm.UserMessage(llm.Text(SideQuestionPrompt+"\n\n"+question)))
	return out
}
