package run

import (
	"context"
	"fmt"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// memoryCitationReminderMarker is the reminder's own text marker. Reminders are
// persisted as IsMeta user messages, so counting this marker inside the turn's
// messages is what keeps it to one per turn, resume- and compaction-safe.
const memoryCitationReminderMarker = "Memory citation required"

// memoryCitationReminderMaxPaths caps how many paths the reminder lists.
const memoryCitationReminderMaxPaths = 8

// memoryCitationReminderText names the memory files this turn read and asks for
// the citation call before the reply. A reply that used none of them calls
// nothing: the reminder must never make the model invent a citation.
func memoryCitationReminderText(paths []string) string {
	listed := paths
	more := 0
	if len(listed) > memoryCitationReminderMaxPaths {
		more = len(listed) - memoryCitationReminderMaxPaths
		listed = listed[:memoryCitationReminderMaxPaths]
	}
	moreText := ""
	if more > 0 {
		moreText = fmt.Sprintf(" and %d more", more)
	}
	return memoryCitationReminderMarker + ": this turn you read memory files (" + strings.Join(listed, ", ") + moreText +
		") and have not reported which of them your reply used. Before you send the reply, call `" +
		memory.MemoryCitationToolName + "` once with one entry per memory file the reply actually relies on — that file's model-visible path, the 1-indexed inclusive line range you used, and a short note on how it shaped the reply. A reply that relies on none of them calls nothing."
}

// memoryCitationReminderLLM appends one reminder when this turn looked at
// memory files through a tool and has not reported which of them the reply
// used. The citation contract otherwise lives in the frozen memory instruction
// and the tool description, neither of which is anywhere near the answer.
//
// It joins the chain the way the other reminders do: appended at the end of the
// request so the cached prefix is untouched, adopted by the orchestration loop
// so the transcript keeps it (the marker is what stops a second one in the same
// turn), and built under the same gate as the memory instruction itself.
type memoryCitationReminderLLM struct {
	inner         llm.LLM
	workspaceRoot string
	projectKey    string
	sessions      *state.SessionStore
}

// wrapMemoryCitationReminderLLM returns inner unchanged when memory is off,
// when there is no session store to resolve the memory roots with, or when
// inner is nil — the same gate the memory instruction itself is built under.
func wrapMemoryCitationReminderLLM(inner llm.LLM, workspaceRoot, projectKey string, cfg *appcfg.Root, sessions *state.SessionStore) llm.LLM {
	if inner == nil || sessions == nil || memory.InstructionOptionsFromConfig(cfg).Empty() {
		return inner
	}
	return &memoryCitationReminderLLM{
		inner:         inner,
		workspaceRoot: strings.TrimSpace(workspaceRoot),
		projectKey:    strings.TrimSpace(projectKey),
		sessions:      sessions,
	}
}

func (w *memoryCitationReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	text, ok := w.reminder(ctx, msgs, tools)
	if !ok {
		return w.inner.Execute(ctx, msgs, tools)
	}
	message := planReminderMessage(text)
	recordReminderAdoption(ctx, message, len(msgs))
	// A failed call is not adopted by the orchestration loop, so the reminder
	// is absent from the next request's history and is offered again.
	return w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)
}

// reminder answers whether this request owes the model a citation reminder: the
// request offers the citation tool, the model has read memory content in this
// turn, and it has neither cited nor been reminded yet this turn.
func (w *memoryCitationReminderLLM) reminder(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (string, bool) {
	if !hasToolNamed(tools, memory.MemoryCitationToolName) {
		return "", false
	}
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sid == "" {
		return "", false
	}
	turn := currentTurnMessages(msgs)
	if len(turn) == 0 {
		return "", false
	}
	for _, m := range turn {
		if m.Role == llm.RoleUser && m.IsMeta && strings.Contains(llm.TextContent(m.Parts...), memoryCitationReminderMarker) {
			return "", false
		}
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, call := range m.ToolCalls {
			if strings.EqualFold(strings.TrimSpace(call.Function.Name), memory.MemoryCitationToolName) {
				return "", false
			}
		}
	}
	roots, err := memory.ResolveRootsForAgent(w.workspaceRoot)
	if err != nil {
		return "", false
	}
	collector, err := memory.NewRecallCollector(w.sessions, roots)
	if err != nil {
		return "", false
	}
	projectKey := w.projectKey
	if ctxKey := tool.ProjectKeyFromContext(ctx); ctxKey != "" {
		projectKey = ctxKey
	}
	paths := collector.TurnMemoryReads(ctx, sid, projectKey, turn)
	if len(paths) == 0 {
		return "", false
	}
	return memoryCitationReminderText(paths), true
}

// currentTurnMessages returns the messages after the last human turn (the same
// boundary the checklist reminder counts by). With no such message the whole
// request is the turn.
func currentTurnMessages(msgs []llm.Message) []llm.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if isSessionTodoTaskTurn(msgs[i]) {
			return msgs[i+1:]
		}
	}
	return msgs
}
