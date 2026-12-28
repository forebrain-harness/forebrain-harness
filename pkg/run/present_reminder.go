package run

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// presentFilesReminderMarker is the reminder's own text marker.
const presentFilesReminderMarker = "Deliverables not presented"

// presentFilesReminderMaxPaths caps how many paths the reminder lists.
const presentFilesReminderMaxPaths = 8

// presentFilesReminderText renders the verbatim per-project-type reminder.
// state.NormalizeProjectType keeps office and batch as themselves and maps
// everything else to coding; the default arm is coding's set rule. Batch
// conversations never reach it: they record no ledger rows, so the reminder
// has nothing to trigger on (their delivery is the outputs/ scan). The list is
// strings.Join(first 8, ", ") followed by " and N more" (no parentheses) when
// there are more than 8 paths.
func presentFilesReminderText(projectType string, paths []string) string {
	listed := paths
	more := 0
	if len(listed) > presentFilesReminderMaxPaths {
		more = len(listed) - presentFilesReminderMaxPaths
		listed = listed[:presentFilesReminderMaxPaths]
	}
	moreText := ""
	if more > 0 {
		moreText = fmt.Sprintf(" and %d more", more)
	}
	list := strings.Join(listed, ", ") + moreText
	call := "`" + tool.PresentFilesToolName + "`"
	switch state.NormalizeProjectType(projectType) {
	case state.ProjectTypeOffice:
		return presentFilesReminderMarker + ": this turn wrote or changed these paths (not all of them are deliverables): " + list +
			"; you have not called " + call + " yet. Do not call it while you are still working. When the finished work is complete and final, call " + call +
			" once with the finished deliverables only — never helper scripts, intermediate data or scratch files unless the user explicitly asked for them, and only files inside the project directory. If the user's message named the files to deliver, present exactly those. Never present a deleted file."
	default:
		return presentFilesReminderMarker + ": this turn you wrote or changed " + list +
			"; you have not called " + call + " yet. Do not call it while you are still working. When the work is complete and the files are final, call " + call +
			" once with every file the turn created or modified, each with a short title and description. If another session is working in the same directory, present only what this conversation itself produced. If the user's message named the files to deliver, present exactly those — no others and none missing. Never present a deleted file."
	}
}

// presentFilesReminderRunState is what one run has already done, remembered
// across mid-turn compactions that fold transcript reminders and tool calls
// into the summary.
type presentFilesReminderRunState struct {
	reminded  bool
	presented bool
}

// presentFilesReminderLLM appends at most one deliverable reminder per run when
// this turn's write ledger holds undeleted paths and the model has not presented
// files. It never registers deliverables itself and never fails a request.
type presentFilesReminderLLM struct {
	inner       llm.LLM
	sessions    *state.SessionStore
	projectType string

	mu   sync.Mutex
	runs map[string]presentFilesReminderRunState
	// order holds insertion order of runs keys for bounded FIFO eviction; a
	// run has no end callback at this layer, same as peerAwarenessRuns.
	order []string
}

// wrapPresentFilesReminderLLM returns inner unchanged when inner or sessions is
// nil. present_files is registered for every project type, so the gate is the
// request's own tool table (subagents never carry it — it is primary-only).
func wrapPresentFilesReminderLLM(inner llm.LLM, sessions *state.SessionStore, projectType string) llm.LLM {
	if inner == nil || sessions == nil {
		return inner
	}
	return &presentFilesReminderLLM{
		inner:       inner,
		sessions:    sessions,
		projectType: state.NormalizeProjectType(projectType),
		runs:        make(map[string]presentFilesReminderRunState),
	}
}

func (w *presentFilesReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	// Only this turn's history counts: a present_files call from an earlier
	// turn belongs to another run, and must not silence this one.
	if runID != "" && messagesCallPresentFiles(currentTurnMessages(msgs)) {
		w.record(runID, false, true)
	}
	text, ok := w.reminder(ctx, msgs, tools)
	send := msgs
	if ok {
		message := planReminderMessage(text)
		recordReminderAdoption(ctx, message, len(msgs))
		send = append(append([]llm.Message(nil), msgs...), message)
	}
	res, err := w.inner.Execute(ctx, send, tools)
	if err == nil {
		presented := res != nil && res.Message != nil && toolCallsIncludePresentFiles(res.Message.ToolCalls)
		w.record(runID, ok, presented)
	}
	return res, err
}

func (w *presentFilesReminderLLM) reminder(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (string, bool) {
	if !hasToolNamed(tools, tool.PresentFilesToolName) {
		return "", false
	}
	// Match the ledger writer's session key: stampFileChange stamps
	// tool.ConversationSessionIDFromContext, falling back to AgentSessionID.
	sid := strings.TrimSpace(tool.ConversationSessionIDFromContext(ctx))
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	if sid == "" || runID == "" {
		return "", false
	}
	turn := currentTurnMessages(msgs)
	if len(turn) == 0 {
		return "", false
	}
	if reminded, presented := w.flags(runID); reminded || presented {
		return "", false
	}
	for _, m := range turn {
		if m.Role == llm.RoleUser && m.IsMeta && strings.Contains(llm.TextContent(m.Parts...), presentFilesReminderMarker) {
			return "", false
		}
	}
	if messagesCallPresentFiles(turn) {
		return "", false
	}
	rows, err := w.sessions.FileChangesForRunTree(ctx, sid, runID)
	if err != nil {
		return "", false
	}
	paths := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Deleted || strings.TrimSpace(row.Path) == "" {
			continue
		}
		if _, dup := seen[row.Path]; dup {
			continue
		}
		seen[row.Path] = struct{}{}
		paths = append(paths, row.Path)
	}
	if len(paths) == 0 {
		return "", false
	}
	return presentFilesReminderText(w.projectType, paths), true
}

func (w *presentFilesReminderLLM) flags(runID string) (reminded, presented bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.runs[runID]
	return st.reminded, st.presented
}

func (w *presentFilesReminderLLM) record(runID string, reminded, presented bool) {
	if runID == "" || (!reminded && !presented) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	st, exists := w.runs[runID]
	if !exists {
		w.order = append(w.order, runID)
		for len(w.order) > reminderRunCacheCap {
			oldest := w.order[0]
			w.order = w.order[1:]
			delete(w.runs, oldest)
		}
	}
	st.reminded = st.reminded || reminded
	st.presented = st.presented || presented
	w.runs[runID] = st
}

func messagesCallPresentFiles(msgs []llm.Message) bool {
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		if toolCallsIncludePresentFiles(m.ToolCalls) {
			return true
		}
	}
	return false
}

func toolCallsIncludePresentFiles(calls []llm.ToolCall) bool {
	for _, call := range calls {
		if strings.EqualFold(strings.TrimSpace(call.Function.Name), tool.PresentFilesToolName) {
			return true
		}
	}
	return false
}
