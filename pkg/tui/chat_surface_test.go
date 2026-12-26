package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func newSurfaceTestSession(t *testing.T) (*ChatSession, func()) {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	sess := sessionEnv{
		Home:      home,
		SQL:       db,
		SessStore: state.NewSessionStore(db, "main"),
	}.session()
	// No Runner: these tests exercise what the surface persists and hands on,
	// not what an agent does with it. run.Run treats a runner-less setup as a
	// no-op turn, so the dispatch still succeeds and only the user's message
	// is written -- which is exactly what they assert. The executor is still
	// wired, because Submit is the path under test.
	env := sess.Env
	env.Control = run.NewController()
	env.Foreground = session.NewLocker()
	sess.tuiControl = env.Control
	sess.Core = turn.New(
		turn.WithSessionStore(sess.sessStore()),
		turn.WithSessionSource(memory.SessionSourceTUI),
		turn.WithRunExecutor(env.NewRunExecutor(memory.SessionSourceTUI, process.RunExecutorOptions{
			PreviewMax: 4096,
			Finish:     sess.tuiFinish,
		})),
	)
	return sess, func() {
		_ = db.Close()
	}
}

// batchRunRecorder stands in for the agent run of a batch turn: it keeps the
// request the engine admitted and finishes at once. No provider and no project
// runner are involved, so what the terminal sent is the whole evidence.
type batchRunRecorder struct {
	mu    sync.Mutex
	reqs  []turn.TurnRequest
	onRun func()
}

func (r *batchRunRecorder) Run(_ context.Context, req turn.TurnRequest, started func(runID string)) (*agent.Result, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	hook := r.onRun
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if started != nil {
		started("run-batch-1")
	}
	return &agent.Result{}, nil
}

func (r *batchRunRecorder) requests() []turn.TurnRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]turn.TurnRequest(nil), r.reqs...)
}

func dispatchSurfaceText(ctx context.Context, s *ChatSession, sessionID, text string) error {
	return s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  text,
	})
}

type scriptedUsageLLM struct {
	result *llm.Result
	err    error
}

func (m scriptedUsageLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	return m.result, m.err
}

func requireUINotify(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for UI notification")
	}
}

func requireUIMessage[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(time.Second):
		var zero T
		t.Fatal("timed out waiting for UI notification")
		return zero
	}
}

func TestDispatchSurfaceTurnPermissionsOpensDialogWithoutTranscriptAppend(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	s.Env.Runner = &run.Runner{Deps: &run.Deps{Home: s.home()}}
	opened := make(chan struct{}, 1)
	s.PrependUINotify(func(msg any) {
		if _, ok := msg.(PermissionManagementRequestedMsg); ok {
			opened <- struct{}{}
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-1", "/permissions")
	require.NoError(t, err)
	requireUINotify(t, opened)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-1", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

// A subagent's ending must reach the surface exactly once. Its terminal state
// is recorded once — as the canonical run event persisted per session and
// replayed on resume — and the surface turns it into exactly one lifecycle
// notification; a second record of the same transition is what once built two
// closing cards and painted "subagent failed" twice in the subagent's own view.
func TestSubagentEndingReachesTheSurfaceOnce(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	const rosterKey = "subagent-5aae6b91"
	const failure = "the provider stopped accepting requests"
	notified := make(chan any, 8)
	s.PrependUINotify(func(msg any) {
		switch msg.(type) {
		case SubagentEndedMsg, RunEndedMsg:
			notified <- msg
		}
	})

	require.NoError(t, s.publishRunEvent(context.Background(), event.NewRunEvent(
		"subagent-lifecycle:run-child:exec-1:ended", "run-child", "linked-1", event.RunEventSubagentEnded,
		event.SubagentEndedPayload{
			AgentID: rosterKey, AgentType: "explore", TaskID: rosterKey,
			Status: "failed", Error: failure, ExecutionID: "exec-1",
		}, time.Now(),
	)))
	// The dispatcher is FIFO, so a second ending would arrive ahead of this
	// sentinel rather than after the test stopped looking.
	s.notifyUI(RunEndedMsg{RunID: "run-child"})

	ended, ok := requireUIMessage(t, notified).(SubagentEndedMsg)
	require.True(t, ok, "the ending must be announced before the sentinel")
	require.Equal(t, rosterKey, ended.AgentID)
	require.Equal(t, failure, ended.Error)
	require.Equal(t, "exec-1", ended.ExecutionID, "the canonical run event is the one that carries execution identity")
	_, sentinel := requireUIMessage(t, notified).(RunEndedMsg)
	require.True(t, sentinel, "a subagent's ending must be announced once")
}

func TestPrepareTUIAgentBaseForwardsReasoningDone(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	done := make(chan struct{}, 1)
	s.PrependUINotify(func(msg any) {
		if _, ok := msg.(ReasoningDoneMsg); ok {
			done <- struct{}{}
		}
	})

	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	sink := llm.StreamSinkFrom(ctx)
	require.NotNil(t, sink)
	require.NotNil(t, sink.OnReasoningDone)
	sink.OnReasoningDone()

	requireUINotify(t, done)
}

func TestPrepareTUIAgentBaseInstallsRuntimeBeforeTrack(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	rt := run.TurnInputRuntimeFromContext(ctx)
	require.NotNil(t, rt)

	s.tuiTrack("run-1", "sid", func() {})
	t.Cleanup(func() { s.tuiFinish("run-1") })
	require.True(t, s.SurfaceInputQueue("sid").Steer(run.Input{Parts: []llm.ContentPart{llm.Text("please adjust")}}))

	entries := rt.DrainSteers()
	require.Len(t, entries, 1)
	require.Equal(t, "please adjust", llm.TextContent(entries[0].Parts...))
}

func TestDispatchSurfaceTurnExitRequestsQuit(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	quitCh := make(chan QuitRequestedMsg, 1)
	s.PrependUINotify(func(msg any) {
		if q, ok := msg.(QuitRequestedMsg); ok {
			quitCh <- q
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-2", "/exit")
	require.NoError(t, err)
	quit := requireUIMessage(t, quitCh)
	require.Contains(t, quit.Reason, "Closing Forebrain Harness.")

	// R-model: the reply is UI output only — the transcript stays empty.
	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-2", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

// batchSurfaceSentinel marks the end of one dispatch's system messages: the
// surface's dispatcher is FIFO, so every message a dispatch sent arrives ahead
// of it.
const batchSurfaceSentinel = "batch-viewer-sentinel"

// batchSurfaceMessages collects the system messages the surface sends, and
// returns a flush that reports everything sent before its sentinel.
func batchSurfaceMessages(t *testing.T, s *ChatSession) (flush func() []string) {
	t.Helper()
	messages := make(chan string, 64)
	s.PrependUINotify(func(msg any) {
		switch m := msg.(type) {
		case NewMessageMsg:
			if m.Msg.Kind == MsgKindSystem {
				messages <- m.Msg.Content
			}
		case RunEndedMsg:
			if m.RunID == batchSurfaceSentinel {
				messages <- batchSurfaceSentinel
			}
		}
	})
	return func() []string {
		t.Helper()
		s.notifyUI(RunEndedMsg{RunID: batchSurfaceSentinel})
		var out []string
		for {
			next := requireUIMessage(t, messages)
			if next == batchSurfaceSentinel {
				return out
			}
			out = append(out, next)
		}
	}
}

// newBatchSurfaceTestSession is a surface launched in a batch project with one
// task and one execution of it, moved to status. It returns the execution's
// conversation id, which is what /resume and the viewer's own opening address,
// and the recorder that stands in for the agent run.
func newBatchSurfaceTestSession(t *testing.T, status string) (*ChatSession, string, *batchRunRecorder) {
	t.Helper()
	s, cleanup := newSurfaceTestSession(t)
	ctx := context.Background()
	// The project registry is per primary agent, and this fixture is the one
	// named "main" throughout (see newSurfaceTestSession's session store).
	s.Env.Deps.AgentName = "main"
	store := s.projectStoreFor()
	require.NotNil(t, store)
	root := t.TempDir()
	project, err := store.Create(ctx, state.CreateProjectInput{
		Name:        "batch",
		Root:        root,
		ProjectKey:  state.ProjectKeyForRoot(root),
		ProjectType: state.ProjectTypeBatch,
	})
	require.NoError(t, err)
	s.ProjectID = project.ID
	task, err := store.CreateTask(ctx, state.Task{ProjectID: project.ID, Title: "monthly report"})
	require.NoError(t, err)

	const sessionID = "batch-exec-1"
	require.NoError(t, s.sessStore().EnsureAt(ctx, sessionID, "monthly report", state.SessionBirth{
		ProjectID: project.ID,
		Source:    state.SessionSourceConversation,
	}))
	_, err = store.AddTaskExecution(ctx, task.ID, sessionID, root)
	require.NoError(t, err)
	if status != state.TaskStatusPending {
		_, err = store.StartTaskExecution(ctx, sessionID, state.TaskStatusPending, "", false)
		require.NoError(t, err)
		if status != state.TaskStatusRunning {
			require.NoError(t, store.MarkExecutionEnded(ctx, sessionID, status, "", ""))
		}
	}
	// The engine admits and settles batch executions, exactly as the real
	// surface wires it; the run itself is recorded rather than performed.
	runs := &batchRunRecorder{}
	s.Core = turn.New(
		turn.WithSessionStore(s.sessStore()),
		turn.WithSessionSource(memory.SessionSourceTUI),
		turn.WithRunExecutor(runs),
		turn.WithBatchTasks(store, s.sessStore(), nil),
	)
	t.Cleanup(cleanup)
	return s, sessionID, runs
}

// A batch project's terminal is a viewer: plain text starts no turn and is
// answered with the one sentence that says what may be typed instead.
func TestBatchViewerRefusesPlainText(t *testing.T) {
	s, sessionID, _ := newBatchSurfaceTestSession(t, state.TaskStatusCompleted)
	flush := batchSurfaceMessages(t, s)

	require.NoError(t, dispatchSurfaceText(context.Background(), s, sessionID, "write the report for me"))
	require.Equal(t, []string{batchReadOnlyNotice}, flush())

	turns, err := s.sessStore().ListRecentMessages(context.Background(), sessionID, 8)
	require.NoError(t, err)
	require.Len(t, turns, 0, "a refused line must not reach the transcript")
}

// Only the whitelisted commands reach the ordinary path: /status answers, and
// /plan and /model — both of which would change how this conversation runs —
// do not.
func TestBatchViewerAllowsWhitelistedCommands(t *testing.T) {
	s, sessionID, _ := newBatchSurfaceTestSession(t, state.TaskStatusCompleted)
	flush := batchSurfaceMessages(t, s)
	ctx := context.Background()

	require.NoError(t, dispatchSurfaceText(ctx, s, sessionID, "/status"))
	for _, text := range flush() {
		require.NotEqual(t, batchReadOnlyNotice, text, "/status is whitelisted")
	}

	for _, refused := range []string{"/plan do it again", "/model"} {
		require.NoError(t, dispatchSurfaceText(ctx, s, sessionID, refused))
		require.Equal(t, []string{batchReadOnlyNotice}, flush(), refused)
	}

	// A skill command is not a builtin, and is refused the same way.
	require.NoError(t, dispatchSurfaceText(ctx, s, sessionID, "/some-skill"))
	require.Equal(t, []string{batchReadOnlyNotice}, flush())

	turns, err := s.sessStore().ListRecentMessages(context.Background(), sessionID, 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

// /continue resumes a stopped execution here: the preview writes nothing, and
// the turn that runs is the engine's continuation prompt, started by Submit
// with the pre-admission text still empty.
func TestBatchContinueRunsAStoppedExecution(t *testing.T) {
	s, sessionID, runs := newBatchSurfaceTestSession(t, state.TaskStatusStopped)
	ctx := context.Background()
	store := s.projectStoreFor()
	before, _, ok, err := store.ExecutionForSession(ctx, sessionID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, state.TaskStatusStopped, before.Status)

	// The status the execution held at the instant the turn ran: the admission
	// preview alone never moves it, so this is Submit's own transition.
	statusAtRun := ""
	runs.onRun = func() {
		live, _, ok, err := store.ExecutionForSession(context.Background(), sessionID)
		if err == nil && ok {
			statusAtRun = live.Status
		}
	}
	require.NoError(t, dispatchSurfaceText(ctx, s, sessionID, "/continue"))

	require.Len(t, runs.requests(), 1, "a continuation runs exactly one turn")
	req := runs.requests()[0]
	require.Equal(t, turn.BatchContinuePrompt, req.UserText)
	require.Equal(t, "/continue", req.RawInput)
	require.NotNil(t, req.BatchInput, "the engine refuses a batch turn that did not pass admission")
	require.Empty(t, req.BatchInput.Text)
	require.False(t, req.BatchInput.HasAttachments)
	require.Equal(t, state.TaskStatusRunning, statusAtRun, "Submit starts the execution under the session lock")

	// A continuation carries no new task input, so the task's own input stayed
	// unrecorded: the turn carried an empty BatchInput, not the prompt.
	after, task, ok, err := store.ExecutionForSession(ctx, sessionID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEqual(t, state.TaskStatusStopped, after.Status, "Submit must start the execution")
	require.False(t, task.InputSet)
	require.Empty(t, task.InputText)

	turns, err := s.sessStore().ListRecentMessages(ctx, sessionID, 16)
	require.NoError(t, err)
	var inputs []string
	for _, turn := range turns {
		if turn.Role == "user" {
			inputs = append(inputs, turn.Content)
		}
	}
	// The row replays as the typed command, the same way every slash
	// continuation persists its raw line; the model input is the prompt above.
	require.Equal(t, []string{"/continue"}, inputs)

	// A finished execution refuses the command instead, and starts nothing.
	done, doneID, doneRuns := newBatchSurfaceTestSession(t, state.TaskStatusCompleted)
	flush := batchSurfaceMessages(t, done)
	require.NoError(t, dispatchSurfaceText(ctx, done, doneID, "/continue"))
	require.Equal(t, []string{"This execution has finished; start a new execution of the task from the web or the API."}, flush())
	require.Empty(t, doneRuns.requests(), "a refused continuation starts no turn")
	finished, err := done.sessStore().ListRecentMessages(ctx, doneID, 8)
	require.NoError(t, err)
	require.Len(t, finished, 0)
}

// /resume in a batch project reads as a task history: every execution of a
// task a person opened in the terminal is named, and the list says how each
// one ended.
func TestResumeListShowsExecutionStatus(t *testing.T) {
	s, sessionID, _ := newBatchSurfaceTestSession(t, state.TaskStatusStopped)
	ctx := context.Background()
	// A conversation with a message is what the list holds; the reader opened
	// this execution, which is all the row needs to appear.
	_, err := s.sessStore().AppendShellCommandTurn(ctx, sessionID, "ls", "", llm.ExecutionTiming{})
	require.NoError(t, err)

	rows, err := s.ListSessionsRecent(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "monthly report stopped", rows[0].Title)

	// The same suffix on the paged read the picker browses with.
	paged, err := s.ListSessionsRecentPaged(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, paged, 1)
	require.Equal(t, "monthly report stopped", paged[0].Title)

	// A conversation that is not an execution keeps the title the store gave
	// it: nothing is appended where there is no status to report.
	plain, plainCleanup := newSurfaceTestSession(t)
	t.Cleanup(plainCleanup)
	_, err = plain.sessStore().AppendShellCommandTurn(ctx, "linked-9", "ls", "", llm.ExecutionTiming{})
	require.NoError(t, err)
	plainRows, err := plain.ListSessionsRecent(ctx, 10)
	require.NoError(t, err)
	require.Len(t, plainRows, 1)
	require.NotContains(t, plainRows[0].Title, " · ")
}

func TestDispatchSurfaceTurnNewRequestsSessionSwitch(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	switchCh := make(chan SessionSwitchedMsg, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(SessionSwitchedMsg); ok {
			switchCh <- m
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-3", "/new")
	require.NoError(t, err)
	switched := requireUIMessage(t, switchCh)
	require.NotEmpty(t, switched.SessionID)
	require.Equal(t, "New Session", switched.Title)
	require.True(t, switched.Select)
}

func TestPrepareTUIAgentBasePreservesWhitespaceOnlyMarkdownDeltas(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	msgCh := make(chan Message, 8)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	ctx, _, _ := s.prepareTUIAgentBase("sid", context.Background())
	sink := llm.StreamSinkFrom(ctx)
	require.NotNil(t, sink)

	sink.OnDelta("Review: working tree\n")
	sink.OnDelta("\n")
	sink.OnDelta("### P1\n")
	sink.OnDelta("\n- item")

	var parts []string
	deadline := time.After(2 * time.Second)
	for len(parts) < 4 {
		select {
		case msg := <-msgCh:
			if msg.Kind == MsgKindAssistant {
				parts = append(parts, msg.Content)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for assistant deltas, got %q", strings.Join(parts, ""))
		}
	}

	got := strings.Join(parts, "")
	require.Equal(t, "Review: working tree\n\n### P1\n\n- item", got)
}

func TestPrepareTUIAgentBaseInternalUsageWrapperPublishesUsageDeltas(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	usageCh := make(chan TokenUsageDeltaMsg, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(TokenUsageDeltaMsg); ok {
			usageCh <- m
		}
	})

	ctx, _, _ := s.prepareTUIAgentBase("sid", context.Background())
	// The runner installs a run-scoped accumulator around the main agent LLM
	// call (RunContent). usageAccountingLLM only forwards usage to the TUI sink
	// when an accumulator is present - it suppresses sink reporting for
	// accumulator-less external calls such as the goal-continuation evaluator -
	// so simulate the runner scope here.
	ctx = run.WithInternalLLMUsageAccumulator(ctx, llm.NewUsageAccumulator())
	client := run.WrapUsageAccountingLLMForTest(scriptedUsageLLM{
		result: &llm.Result{
			Message: func() *llm.Message {
				msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
				return &msg
			}(),
			Usage: &llm.Usage{InputTokens: 9, OutputTokens: 4},
		},
	})
	_, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	require.NoError(t, err)

	select {
	case got := <-usageCh:
		require.Equal(t, 9, got.InputTokens)
		require.Equal(t, 4, got.OutputTokens)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for usage delta")
	}
}

func TestPrepareTUIAgentBaseUsesAbsoluteUsageSnapshotForTokenBudget(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	budgetCh := make(chan TokenBudgetUpdatedMsg, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(TokenBudgetUpdatedMsg); ok {
			budgetCh <- m
		}
	})

	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	sink := llm.StreamSinkFrom(ctx)
	require.NotNil(t, sink)
	require.NotNil(t, sink.OnUsage)
	require.NotNil(t, sink.OnUsageSnapshot)

	// Mirrors opus.log: Anthropic first reports the full cached prompt, then
	// only the newly generated output delta. The latter must not replace the
	// footer with a near-zero token count.
	sink.OnUsage(36412, 1)
	sink.OnUsageSnapshot(36412, 1)
	first := requireUIMessage(t, budgetCh)
	sink.OnUsage(0, 221)
	sink.OnUsageSnapshot(36412, 222)
	second := requireUIMessage(t, budgetCh)

	require.Equal(t, 36413, first.TokenUsage)
	require.Equal(t, 36634, second.TokenUsage)
	require.LessOrEqual(t, second.PercentLeft, first.PercentLeft)
}

// The composer resolves mentions before submitting: a picked file arrives as a
// bare path and a picked image arrives as an attachment. The surface must pass
// that through untouched rather than re-expanding anything.
func TestDispatchSurfaceTurnPassesResolvedMentionsThroughVerbatim(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("mention context"), 0o600))
	imgData, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	clip := filepath.Join(root, "clip.png")
	require.NoError(t, os.WriteFile(clip, imgData, 0o600))

	err = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: "linked-mention-image",
		UserText:  "review notes.txt",
		Attachments: []turn.InputAttachment{
			{Path: clip, MIMEType: "image/png", Label: "clip.png"},
		},
	})
	require.NoError(t, err)

	msgs, err := s.sessStore().ListTranscriptMessages(context.Background(), "linked-mention-image", 8)
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	require.Equal(t, llm.RoleUser, msgs[0].Role)
	require.NotEmpty(t, msgs[0].Parts)

	// The mentioned path costs nothing but its own characters, and what is
	// stored is byte-identical to what was sent, so the next turn replays this
	// one from a cached prefix instead of a perturbed one. The marker is the
	// row's display form: the model's own text is the typed words.
	require.Equal(t, "review notes.txt", msgs[0].Parts[0].Text)
	var rowContent string
	require.NoError(t, s.sessStore().DB().QueryRow(
		dbx.Rebind(dbx.DialectOf(s.sessStore().DB()),
			`SELECT content FROM fb_messages WHERE session_id=? AND role='user' ORDER BY id DESC LIMIT 1`),
		"linked-mention-image").Scan(&rowContent))
	require.Equal(t, "review notes.txt\n[Image #1]", rowContent)
	require.NotContains(t, llm.TextContent(msgs[0].Parts...), "mention context")

	// The image still rides along as an attachment, since no tool reads pixels.
	require.GreaterOrEqual(t, len(msgs[0].Parts), 2)
	require.Contains(t, llm.TextContent(msgs[0].Parts...), "[attachment]")
}

// requireJSONContainsPath asserts a stored parts JSON blob names path. A JSON
// string spells a Windows path with every backslash escaped, so the raw path
// is never a substring of it; the JSON spelling of the path is.
func requireJSONContainsPath(t *testing.T, blob, path string, msgAndArgs ...interface{}) {
	t.Helper()
	quoted, err := json.Marshal(path)
	require.NoError(t, err)
	require.Contains(t, blob, string(quoted), msgAndArgs...)
}

// A message whose image the session model cannot take is refused, but it is
// what the user said: it must stay in the conversation, image included. While
// the model is still text-only every later turn is refused the same way (the
// image is never dropped so the model can answer) and each of those messages
// is kept too; once /model picks a model that takes images, a plain
// "continue" sends the model the very image the refused message attached.
func TestDispatchSurfaceTurnKeepsImageMessageRefusedByTextOnlyModel(t *testing.T) {
	previous, err := llm.RepoModelsJSONForTest()
	require.NoError(t, err)
	t.Cleanup(func() {
		if restored, err := llm.Parse(previous); err == nil {
			llm.SetGlobalCatalogForTest(restored)
		}
	})
	setAttachment := func(accepts bool) {
		flag := "false"
		if accepts {
			flag = "true"
		}
		cat, err := llm.Parse([]byte(`{"openai/gpt-main":{"id":"openai/gpt-main","attachment":` + flag + `,"limit":{"context":200000,"output":8000}}}`))
		require.NoError(t, err)
		llm.SetGlobalCatalogForTest(cat)
	}
	setAttachment(false)

	model := &capturingLLM{text: "It is a red square."}
	s := newCharacterizationSession(t, model)
	ctx := context.Background()
	sid := "image-refused"
	img := newTestPNG(t)

	err = s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
		SessionID: sid,
		UserText:  "what color is this?",
		// The shape the @ picker submits: a bare path, no type.
		Attachments: []turn.InputAttachment{{Path: img, Label: "probe.png"}},
	})
	require.Error(t, err)
	var refused *run.ImageInputRefusedError
	require.ErrorAs(t, err, &refused)
	require.Contains(t, err.Error(), "does not accept image input")
	require.Contains(t, err.Error(), "/model")
	require.Empty(t, model.lastReceived(), "a refused turn must not send a request")

	rows := captureCharacterization(t, s, sid).Messages
	require.Len(t, rows, 1)
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "what color is this?\n[Image #1]", rows[0].Content)
	require.Contains(t, rows[0].PartsJSON, state.PartTypeFileReference)
	requireJSONContainsPath(t, rows[0].PartsJSON, img)
	require.Contains(t, rows[0].PartsJSON, `"mime_type":"image/png"`)

	err = s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sid, UserText: "continue"})
	require.Error(t, err, "the conversation still holds an image the model cannot take")
	require.Contains(t, err.Error(), "does not accept image input")
	require.Empty(t, model.lastReceived())
	rows = captureCharacterization(t, s, sid).Messages
	require.Len(t, rows, 2, "the refused follow-up is kept as well")
	require.Equal(t, "continue", rows[1].Content)

	setAttachment(true)
	require.NoError(t, s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{SessionID: sid, UserText: "continue"}))
	var imageMsg *llm.Message
	received := model.lastReceived()
	for i := range received {
		if received[i].Role == llm.RoleUser && strings.Contains(received[i].TextContent(), "what color is this?") {
			imageMsg = &received[i]
			break
		}
	}
	require.NotNil(t, imageMsg, "the refused message must reach the model once it can see images: %+v", received)
	sawImage := false
	for _, part := range imageMsg.Parts {
		if part.Type == llm.ContentTypeImageBase64 && strings.TrimSpace(part.ImageBase64) != "" {
			sawImage = true
		}
	}
	require.True(t, sawImage, "the refused message's image must be sent, not its placeholder: %+v", imageMsg.Parts)
}

// A refused message is kept without starting a run, so nothing downstream
// would ever discover that another surface is running this conversation: the
// refusal must ask the store first and withdraw the message the way a busy
// session withdraws any message, instead of writing it into a conversation
// someone else is mid-turn in.
func TestDispatchSurfaceTurnDoesNotKeepARefusedMessageInABusySession(t *testing.T) {
	previous, err := llm.RepoModelsJSONForTest()
	require.NoError(t, err)
	t.Cleanup(func() {
		if restored, err := llm.Parse(previous); err == nil {
			llm.SetGlobalCatalogForTest(restored)
		}
	})
	cat, err := llm.Parse([]byte(`{"openai/gpt-main":{"id":"openai/gpt-main","attachment":false,"limit":{"context":200000,"output":8000}}}`))
	require.NoError(t, err)
	llm.SetGlobalCatalogForTest(cat)

	model := &capturingLLM{text: "It is a red square."}
	s := newCharacterizationSession(t, model)
	ctx := context.Background()
	sid := "image-refused-busy"
	require.NoError(t, s.sessStore().Ensure(ctx, sid, sid))

	// Another surface is mid-turn in this conversation and still renews its
	// lease, which is what makes its run live.
	other := &state.RunStore{DB: s.sqlDB(), Owner: "other-surface"}
	stop, err := other.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	_, err = other.CreateRun(ctx, sid, "running elsewhere")
	require.NoError(t, err)

	err = s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
		SessionID:   sid,
		UserText:    "what color is this?",
		Attachments: []turn.InputAttachment{{Path: newTestPNG(t), Label: "probe.png"}},
	})
	require.ErrorIs(t, err, state.ErrSessionBusy)
	require.Empty(t, captureCharacterization(t, s, sid).Messages, "a busy session must not keep the refused message")
	require.Empty(t, model.lastReceived())
}

// TestBuildSurfaceUserPartsJSONPersistsCanonicalAttachmentParts moved to
// pkg/turn/input_parts_test.go (P5-2): it exercises turn.BuildSurfaceUserPartsJSON
// directly and has no ChatSession dependency.

func TestHydrateRunUsageLoadsPersistedFailedRunUsage(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	s.Env.Deps.RunRT = &state.RunStore{DB: s.sqlDB()}
	require.NoError(t, s.sessStore().Ensure(context.Background(), "sid", "sid"))
	run, err := s.runSvc().CreateRun(context.Background(), "sid", "review")
	require.NoError(t, err)
	require.NoError(t, s.runSvc().SetRunUsage(context.Background(), run.ID, state.LastRunUsage{PromptTokens: 7578, CompletionTokens: 111}))

	usage := runUsageCarrier{runID: run.ID}
	s.hydrateRunUsage(&usage)

	require.Equal(t, 7578, usage.in)
	require.Equal(t, 111, usage.out)
}

func TestDispatchSurfaceTurnBlocksLifecycleSlashDuringRun(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	s.tuiTrack("run-1", "sid", func() {})
	defer s.tuiFinish("run-1")

	err := dispatchSurfaceText(context.Background(), s, "linked-running", "/new")
	require.NoError(t, err)

	// R-model: the refusal is UI output only — the transcript stays empty.
	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-running", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestDispatchSurfaceTurnRenamePublishesSessionTitleUpdate(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	require.NoError(t, s.sessStore().Ensure(context.Background(), "linked-4", "Old title"))

	switchCh := make(chan SessionSwitchedMsg, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(SessionSwitchedMsg); ok {
			switchCh <- m
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-4", "/rename Better title")
	require.NoError(t, err)
	switched := requireUIMessage(t, switchCh)
	require.Equal(t, "linked-4", switched.SessionID)
	require.Equal(t, "Better title", switched.Title)
	require.False(t, switched.Select)
}

func TestDispatchSurfaceTurnModelOpensDialogWithoutTranscriptAppend(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-5"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), cfg))
	*s.cfg() = cfg

	opened := make(chan *turn.Picker, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(SlashPickerRequestedMsg); ok {
			opened <- m.Picker
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-model", "/model")
	require.NoError(t, err)
	select {
	case picker := <-opened:
		require.Equal(t, "model", picker.Command)
		require.NotEmpty(t, picker.Items)
	case <-time.After(2 * time.Second):
		t.Fatal("the /model picker was never asked for")
	}

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-model", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestDispatchSurfaceTurnResumeOpensDialogWithoutTranscriptAppend(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	require.NoError(t, s.sessStore().Ensure(context.Background(), "linked-resume", "Resume me"))

	opened := make(chan struct{}, 1)
	s.PrependUINotify(func(msg any) {
		if _, ok := msg.(SessionSelectionRequestedMsg); ok {
			opened <- struct{}{}
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-resume", "/resume")
	require.NoError(t, err)
	requireUINotify(t, opened)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-resume", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestDispatchSurfaceTurnTrustsSubmissionSkillsWithoutReparsing(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	runs := &batchRunRecorder{}
	s.Core = turn.New(
		turn.WithSessionStore(s.sessStore()),
		turn.WithSessionSource(memory.SessionSourceTUI),
		turn.WithRunExecutor(runs),
	)
	const sid = "trust-skills-1"
	require.NoError(t, s.sessStore().Ensure(context.Background(), sid, "trust skills"))

	err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID:   sid,
		UserText:    "expanded prompt without slash",
		DisplayText: "/improve 请 /audit 检查",
		RawInput:    "/improve 请 /audit 检查",
		SkillName:   "improve",
		SkillPath:   "/skills/improve/SKILL.md",
		Skills: []turn.SkillSelection{
			{Name: "improve", Path: "/skills/improve/SKILL.md"},
			{Name: "audit", Path: "/skills/audit/SKILL.md"},
		},
	})
	require.NoError(t, err)
	reqs := runs.requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "expanded prompt without slash", reqs[0].UserText)
	require.Equal(t, []turn.SkillSelection{
		{Name: "improve", Path: "/skills/improve/SKILL.md"},
		{Name: "audit", Path: "/skills/audit/SKILL.md"},
	}, reqs[0].Skills)
}

func TestDispatchSurfaceTurnSkillsOpensMenuWithoutTranscriptAppend(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	opened := make(chan struct{}, 1)
	s.PrependUINotify(func(msg any) {
		if _, ok := msg.(SkillSelectionRequestedMsg); ok {
			opened <- struct{}{}
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-skills", "/skills")
	require.NoError(t, err)
	requireUINotify(t, opened)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-skills", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestDispatchSurfaceTurnBangShellPersistsUserShellRecord(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	s.Env.Sandbox = safety.NewManager()
	s.refreshSandboxRuntime()

	messages := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			messages <- m.Msg
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-shell", "!printf hello")
	require.NoError(t, err)

	var toolMessages []Message
	require.Eventually(t, func() bool {
		for {
			select {
			case msg := <-messages:
				toolMessages = append(toolMessages, msg)
			default:
				return len(toolMessages) >= 3 &&
					toolMessages[len(toolMessages)-1].ToolMeta.Status == "completed"
			}
		}
	}, time.Second, 10*time.Millisecond)
	require.Equal(t, toolMessages[0].StepID, toolMessages[1].StepID)
	require.Equal(t, toolMessages[0].StepID, toolMessages[len(toolMessages)-1].StepID)
	require.NotEmpty(t, toolMessages[0].StepID)
	// The command's stdout arrives as a streamed delta. Earlier deltas may
	// exist: a shell's own startup can write to stderr (Git for Windows
	// initializes MSYS2 on its first run), and that is output too.
	stdoutDelta := -1
	for i, msg := range toolMessages {
		if msg.ToolOutputDelta && strings.Contains(msg.Content, "hello") {
			stdoutDelta = i
			break
		}
	}
	require.GreaterOrEqual(t, stdoutDelta, 0, "no streamed delta carried the command's stdout: %+v", toolMessages)
	completed := toolMessages[len(toolMessages)-1]
	require.Equal(t, "completed", completed.ToolMeta.Status)
	require.Greater(t, completed.Duration, time.Duration(0))

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-shell", 8)
	require.NoError(t, err)
	require.Len(t, turns, 2)
	require.Equal(t, "user", turns[0].Role)
	require.Equal(t, "!printf hello", turns[0].Content)
	require.Equal(t, "user", turns[1].Role)
	require.Contains(t, turns[1].Content, "<user_shell_command>")
	require.Contains(t, turns[1].Content, "<command>\nprintf hello\n</command>")
	require.Contains(t, turns[1].Content, "Exit code: 0")
	require.Contains(t, turns[1].Content, "Output:\nhello")
	require.Contains(t, turns[1].ToolMetaJSON, `"tool_name":"shell"`)
	require.Greater(t, turns[1].ExecDurationMs, int64(0))
	require.NotZero(t, turns[1].ExecStartedAtMs)
	require.NotZero(t, turns[1].ExecFinishedAtMs)
}

func TestDispatchSurfaceTurnBangShellHelpDoesNotAppendTranscript(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	msgCh := make(chan string, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			select {
			case msgCh <- m.Msg.Content:
			default:
			}
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-shell-help", "!")
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
	select {
	case msg := <-msgCh:
		t.Fatalf("expected foreground system help to be suppressed, got %q", msg)
	default:
	}

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-shell-help", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestDispatchSurfaceTurnUserPromptSubmitHookBlocksBeforeTranscriptAppend(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	s.Env.Deps.SetConfig(ptrTo(appcfg.Root{
		Hooks: appcfg.HooksSettings{
			"UserPromptSubmit": {{
				Hooks: []appcfg.HookCommand{{
					Type:    appcfg.HookTypeCommand,
					Command: "echo '{\"continue\":false,\"stopReason\":\"blocked in tui\"}'",
				}},
			}},
		},
	}))
	s.userHooks = &hook.Runtime{
		Home:          s.home(),
		WorkspaceRoot: s.StateRoot(),
		Cfg:           s.cfg(),
		Sess:          s.sessStore(),
	}

	msgCh := make(chan string, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			select {
			case msgCh <- m.Msg.Content:
			default:
			}
		}
	})

	err := dispatchSurfaceText(context.Background(), s, "linked-hook", "please run")
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
	select {
	case msg := <-msgCh:
		t.Fatalf("expected blocked hook foreground system message to be suppressed, got %q", msg)
	default:
	}

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "linked-hook", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
	// The transcript replays this agent's conversation, so it belongs to the
	// agent workspace; the shared home must stay empty of it.
	_, statErr := os.Stat(filepath.Join(s.userHooks.StateRoot(), "state", "hook-transcripts", "linked-hook.jsonl"))
	require.NoError(t, statErr)
	require.NoDirExists(t, filepath.Join(s.home(), "state", "hook-transcripts"))
}

func TestDispatchSurfaceTurnInitInjectsPromptNotRawSlash(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer func() { _ = os.Chdir(orig) }()

	s.Env.Runner = &run.Runner{Deps: &run.Deps{Home: s.home()}}
	s.Env.Hooks = hook.NewAgentPipeline()

	_ = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: "init-test",
		UserText:  "/init",
	})

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "init-test", 8)
	require.NoError(t, err)
	require.NotEmpty(t, turns, "expected at least one turn")
	require.Equal(t, "user", turns[0].Role)
	// content is display-only for user turns and is what resume replay shows, so
	// it must be the raw command the user typed.
	require.Equal(t, "/init", turns[0].Content, "resume replay must show the raw /init command the user typed")
	// The model context is reconstructed from PartsJSON, which must carry the
	// built prompt (not the raw command) so /init still injects its instructions.
	require.NotContains(t, turns[0].PartsJSON, `"/init"`, "PartsJSON must not carry the raw command as the model input")
	require.Contains(t, turns[0].PartsJSON, "FOREBRAIN.md", "PartsJSON must carry the built prompt for the model")
}

// TestDispatchSurfaceTurnDisplayTextNeverOverridesModelInput locks the
// tui-path fix: when the TUI feeds a prompt-inject result as
// UserText=<built prompt> with DisplayText="/init", the DisplayText must
// NOT override UserText as the model input.
func TestDispatchSurfaceTurnDisplayTextNeverOverridesModelInput(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer func() { _ = os.Chdir(orig) }()

	s.Env.Runner = &run.Runner{Deps: &run.Deps{Home: s.home()}}
	s.Env.Hooks = hook.NewAgentPipeline()

	// Simulate the tui path: UserText is the already-injected prompt,
	// DisplayText is the original "/init" shown in the TUI.
	_ = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID:   "init-tui",
		UserText:    "Please analyze this codebase and create a FOREBRAIN.md",
		DisplayText: "/init",
	})

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "init-tui", 8)
	require.NoError(t, err)
	require.NotEmpty(t, turns, "expected at least one turn")
	require.Equal(t, "user", turns[0].Role)
	require.NotEqual(t, "/init", turns[0].Content, "DisplayText must not override UserText as model input")
	require.Equal(t, "Please analyze this codebase and create a FOREBRAIN.md", turns[0].Content)
}

// TestDispatchSurfaceTurnRawInputPersistsRawCommand locks the resume-replay
// fix: when the tui/TUI path expands a slash command up front, it passes
// UserText=<built prompt> and RawInput="/init". The persisted content (what
// resume replay shows) must be the raw command the user typed, while PartsJSON
// (the model context) must carry the built prompt.
func TestClearSurfaceSessionPreservesReplayResetsModelContextAndFooter(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	ctx := context.Background()
	sid := "clear-preserve-replay"
	require.NoError(t, s.sessStore().Ensure(ctx, sid, "Keep this title"))
	_, err := s.sessStore().AppendStructuredMessage(ctx, sid, "user", "old question", "", state.MessagePartsJSON(llm.UserMessage(llm.Text("old question")), "old question"), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	_, err = s.sessStore().AppendStructuredMessage(ctx, sid, "assistant", "old answer", "", state.MessagePartsJSON(llm.AssistantMessage([]llm.ContentPart{llm.Text("old answer")}), "old answer"), "model", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	// The first user turn auto-generates a title; explicitly rename afterwards
	// so the test verifies clear preserves the established session title.
	require.NoError(t, s.sessStore().SetTitle(ctx, sid, "Keep this title"))

	budgetCh := make(chan TokenBudgetUpdatedMsg, 1)
	s.PrependUINotify(func(msg any) {
		if budget, ok := msg.(TokenBudgetUpdatedMsg); ok {
			budgetCh <- budget
		}
	})
	require.NoError(t, s.ClearSurfaceSession(ctx, sid))

	active, err := s.SurfaceActiveContextMessages(ctx, sid)
	require.NoError(t, err)
	require.Empty(t, active, "model context should be empty immediately after clear")
	full, err := s.SurfaceTranscriptMessages(ctx, sid)
	require.NoError(t, err)
	require.Len(t, full, 2, "resume replay must preserve every pre-clear turn")
	require.Equal(t, "old question", full[0].Content)
	require.Equal(t, "old answer", full[1].Content)

	resumedID, title, warning, err := s.ResumeSession(ctx, sid)
	require.NoError(t, err, "/resume and --resume lookup must still work")
	require.Empty(t, warning, "a resumed session with a configured model has no fallback warning")
	require.Equal(t, sid, resumedID)
	require.Equal(t, "Keep this title", title)

	select {
	case budget := <-budgetCh:
		require.Equal(t, 0, budget.TokenUsage)
		require.Equal(t, 100, budget.PercentLeft)
		require.Greater(t, budget.ContextWindow, 0)
	case <-time.After(time.Second):
		t.Fatal("clear did not publish token budget reset")
	}
}

func TestSurfaceTranscriptMessagesOmitsRuntimeGeneratedUserMessages(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	ctx := context.Background()
	sid := "runtime-meta-replay"
	realUser := llm.UserMessage(llm.Text("original user message"))
	_, err := s.sessStore().AppendStructuredMessage(ctx, sid, "user", realUser.TextContent(), "", state.MessagePartsJSON(realUser, realUser.TextContent()), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	runtimeUser := llm.UserMessage(llm.Text("<forebrain_environment_context>\nruntime only\n</forebrain_environment_context>"))
	runtimeUser.IsMeta = true
	_, err = s.sessStore().AppendStructuredMessage(ctx, sid, "user", runtimeUser.TextContent(), "", state.MessagePartsJSON(runtimeUser, runtimeUser.TextContent()), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	// A genuine user message is identified structurally, not by matching the
	// runtime tag text, so user-authored lookalike content remains visible.
	lookalike := llm.UserMessage(llm.Text("<forebrain_environment_context>user-authored</forebrain_environment_context>"))
	_, err = s.sessStore().AppendStructuredMessage(ctx, sid, "user", lookalike.TextContent(), "", state.MessagePartsJSON(lookalike, lookalike.TextContent()), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	assistant := llm.AssistantMessage([]llm.ContentPart{llm.Text("assistant reply")})
	_, err = s.sessStore().AppendStructuredMessage(ctx, sid, "assistant", assistant.TextContent(), "", state.MessagePartsJSON(assistant, assistant.TextContent()), "", "", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	modelTurns, err := s.sessStore().ListAllMessages(ctx, sid, 0)
	require.NoError(t, err)
	require.Len(t, modelTurns, 4, "runtime meta message must remain available to model context")

	replayTurns, err := s.SurfaceTranscriptMessages(ctx, sid)
	require.NoError(t, err)
	require.Len(t, replayTurns, 3)
	require.Equal(t, "original user message", replayTurns[0].Content)
	require.Equal(t, lookalike.TextContent(), replayTurns[1].Content)
	require.Equal(t, "assistant reply", replayTurns[2].Content)
}

// The context-clear anchor persists a copy of the gated assistant row for the
// model's sake — the provider needs the tool_call its replayed result answers —
// but no surface ever drew that copy: the live run rendered the pre-clear row
// once and the resume continued silently. The replay must paint the same
// picture: the anchor and its assistant copy stay out of the visual timeline.
func TestSurfaceTranscriptMessagesOmitsTheContextClearAnchorCopy(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	ctx := context.Background()
	sid := "cleared-anchor-replay"
	call := llm.ToolCall{ID: "call-exit-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`}}
	append := func(msg llm.Message, role string) {
		t.Helper()
		_, err := s.sessStore().AppendStructuredMessage(ctx, sid, role, msg.TextContent(), "", state.MessagePartsJSON(msg, msg.TextContent()), "", "", "", "", state.MessageExecTiming{})
		require.NoError(t, err)
	}
	append(llm.UserMessage(llm.Text("plan something")), "user")
	gated := llm.AssistantMessage([]llm.ContentPart{llm.Text("calling exit_plan_mode")}, call)
	append(gated, "assistant")

	anchor := llm.UserMessage(llm.Text("Context cleared by user. Proceed with the approved action."))
	anchor.IsMeta = true
	append(anchor, "user")
	gatedCopy := llm.AssistantMessage([]llm.ContentPart{llm.Text("calling exit_plan_mode")}, call)
	gatedCopy.IsMeta = true
	append(gatedCopy, "assistant")

	result := `{"message":"Exited plan mode. You can now make edits.","mode":"agent","plan_file":"/state/plans/proj/plan.md"}`
	append(llm.ToolResultMessage("call-exit-1", llm.Text(result)), "tool")
	append(llm.AssistantMessage([]llm.ContentPart{llm.Text("done")}), "assistant")

	modelTurns, err := s.sessStore().ListAllMessages(ctx, sid, 0)
	require.NoError(t, err)
	require.Len(t, modelTurns, 6, "the anchor pair must remain in the model transcript")

	replayTurns, err := s.SurfaceTranscriptMessages(ctx, sid)
	require.NoError(t, err)
	require.Len(t, replayTurns, 4, "the anchor and its assistant copy never rendered live")
	require.Equal(t, "calling exit_plan_mode", replayTurns[1].Content)

	// What the resume paints from those rows is the 1:1 property itself: the
	// gated assistant text appears exactly as many times as the live run
	// showed it — once.
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTurnsToRenderer(renderer, replayTurns)
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 30, 0, DiffThemeDark).lines, "\n"))
	if n := strings.Count(painted, "calling exit_plan_mode"); n != 1 {
		t.Fatalf("the gated assistant text painted %d times, want once (live rendered it once):\n%s", n, painted)
	}
}

func TestDispatchSurfaceTurnRawInputPersistsRawCommand(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	s.Env.Runner = &run.Runner{Deps: &run.Deps{Home: s.home()}}
	s.Env.Hooks = hook.NewAgentPipeline()

	// Simulate the tui path after slash expansion: UserText is the
	// built prompt fed to the model, RawInput is the "/init" the user typed.
	_ = s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: "raw-input-tui",
		UserText:  "Please analyze this codebase and create a FOREBRAIN.md",
		RawInput:  "/init",
	})

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "raw-input-tui", 8)
	require.NoError(t, err)
	require.NotEmpty(t, turns, "expected at least one turn")
	require.Equal(t, "user", turns[0].Role)
	// content is display-only for user turns and is what resume replay shows, so
	// it must be the raw command the user typed, not the expanded prompt.
	require.Equal(t, "/init", turns[0].Content, "resume replay must show the raw /init command the user typed")
	// PartsJSON is the model context and must carry the built prompt.
	require.Contains(t, turns[0].PartsJSON, "FOREBRAIN.md", "PartsJSON must carry the built prompt for the model")
	require.NotContains(t, turns[0].PartsJSON, `"/init"`, "PartsJSON must not carry the raw command as the model input")
}

func TestCapturedAssistantTextForCurrentTurn(t *testing.T) {
	t.Run("empty snapshot", func(t *testing.T) {
		require.Equal(t, "", turn.CapturedAssistantTextForTurn(nil))
		require.Equal(t, "", turn.CapturedAssistantTextForTurn([]llm.Message{}))
	})
	t.Run("no user message yields no window", func(t *testing.T) {
		msgs := []llm.Message{llm.AssistantMessage([]llm.ContentPart{llm.Text("hello")})}
		require.Equal(t, "", turn.CapturedAssistantTextForTurn(msgs))
	})
	t.Run("collects only text after the last user message", func(t *testing.T) {
		msgs := []llm.Message{
			llm.AssistantMessage([]llm.ContentPart{llm.Text("previous turn")}),
			llm.UserMessage(llm.Text("user input")),
			assistantWithToolCall("first response\n\n", "tc1"),
			llm.ToolResultMessage("tc1", llm.Text("result")),
			assistantWithToolCall("second response\n\n", "tc2"),
			llm.ToolResultMessage("tc2", llm.Text("result")),
		}
		require.Equal(t, "first response\n\nsecond response", turn.CapturedAssistantTextForTurn(msgs))
	})
	t.Run("meta user rows do not close the window", func(t *testing.T) {
		env := llm.UserMessage(llm.Text("<forebrain_environment_context>"))
		env.IsMeta = true
		msgs := []llm.Message{
			llm.UserMessage(llm.Text("real user")),
			env,
			assistantWithToolCall("response text", "tc1"),
		}
		require.Equal(t, "response text", turn.CapturedAssistantTextForTurn(msgs))
	})
}

// TestPersistCancelledTurnDropsFullyCapturedBuffer reproduces the resume-replay
// duplication: a buffer that spans the whole turn repeats the assistant text the
// partial capture already carries, so it must not be persisted a second time.
func TestPersistCancelledTurnDropsFullyCapturedBuffer(t *testing.T) {
	captured := []llm.Message{
		llm.UserMessage(llm.Text("user input")),
		assistantWithToolCall("openpyxl 缺失，先安装：\n\n", "tc1"),
		llm.ToolResultMessage("tc1", llm.Text("ok")),
		assistantWithToolCall("Switching to zipfile.\n\n", "tc2"),
		llm.ToolResultMessage("tc2", llm.Text("ok")),
	}
	buffered := strings.TrimSpace("openpyxl 缺失，先安装：\n\nSwitching to zipfile.\n\n")
	require.Equal(t, turn.CapturedAssistantTextForTurn(captured), buffered,
		"a whole-turn buffer must be recognised as already captured")
}

// TestPersistCancelledTurnKeepsInterruptedText covers the normal path: the
// orchestration loop cleared the buffer at the last response boundary, so what
// remains is text from the interrupted call that nothing else persists.
func TestPersistCancelledTurnKeepsInterruptedText(t *testing.T) {
	captured := []llm.Message{
		llm.UserMessage(llm.Text("user input")),
		assistantWithToolCall("first\n\n", "tc1"),
		llm.ToolResultMessage("tc1", llm.Text("ok")),
	}
	buffered := "partial text from the interrupted call"
	require.NotEqual(t, turn.CapturedAssistantTextForTurn(captured), buffered,
		"genuinely new interrupted text must survive and be persisted")
}

func assistantWithToolCall(text string, callID string) llm.Message {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	msg.ToolCalls = []llm.ToolCall{{ID: callID, Function: llm.FunctionCall{Name: "shell"}}}
	return msg
}

// A tool call an approval stands in front of reports several boundaries under
// one step id: the execution that ran before the gate and is kept as history,
// the gate itself, and the completion of the replay the granted approval
// starts. Each is its own event and must reach the surface carrying its own
// payload. While they all claimed "tool:<run>:<step>:<kind>", the session event
// log — idempotent by id — kept the first and handed its payload back for the
// two that followed, so the subagent's view painted the superseded sandbox
// attempt three times and never showed what the command actually returned.
func TestApprovalGatedToolBoundariesKeepTheirOwnIdentity(t *testing.T) {
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	s := sessionEnv{Home: home, SQL: db, RunSvc: runs}.session()
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "linked-1", "linked-1"))
	child, err := runs.CreateRun(ctx, "linked-1", "child")
	require.NoError(t, err)
	const (
		rosterKey = "subagent-b74a2164"
		stepID    = "call_yABz2DZUBq6P9yIjT6AfW4Ho"
		actionID  = "6190cdc6-4716-4920-b3fa-d09594ec9c57"
	)
	completed := make(chan NewMessageMsg, 8)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.ToolPhase == event.RunEventToolCompleted {
			completed <- m
		}
	})

	agentCtx := tool.WithHookAgentID(context.Background(), rosterKey)
	ids := map[string]struct{}{}
	publish := func(ctx context.Context, evt tool.StepEvent) {
		canonical, ok := tool.RunEventFromStep(ctx, "linked-1", child.ID, "tui", evt)
		require.True(t, ok, "a shell boundary must project into a run event")
		ids[canonical.ID] = struct{}{}
		require.NoError(t, s.publishRunEvent(context.Background(), canonical))
	}
	boundary := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: stepID, ToolName: "shell",
		Input: map[string]any{"command": "rg -n security src"},
	}

	attempt := boundary
	attempt.Output = map[string]any{"stdout": "the sandboxed attempt", "exit_code": 2, "sandbox_denied": true}
	attempt.RetainAsHistory = true
	attempt.Attempt = 1
	publish(agentCtx, attempt)

	gate := boundary
	gate.Output = map[string]any{"requires_action": true, "sandbox_retry": true}
	gate.ActionID = actionID
	gate.ActionKind = "shell"
	publish(agentCtx, gate)

	// The replay runs under the approval that authorised it, which is what
	// names its boundary apart from the gate's.
	result := boundary
	result.Output = map[string]any{"stdout": "what the command really returned", "exit_code": 0}
	publish(tool.WithApprovedActionID(agentCtx, actionID), result)

	require.Len(t, ids, 3, "each boundary of one call needs an event id of its own")

	first := requireUIMessage(t, completed).Msg
	require.True(t, first.RetainAsHistory, "the superseded attempt is the one kept as history")
	require.Contains(t, first.Content, "the sandboxed attempt")

	second := requireUIMessage(t, completed).Msg
	require.False(t, second.RetainAsHistory)
	require.NotContains(t, second.Content, "the sandboxed attempt", "the gate must not be echoed as the attempt")

	third := requireUIMessage(t, completed).Msg
	require.False(t, third.RetainAsHistory, "the real result must replace the card, not append beside it")
	require.Contains(t, third.Content, "what the command really returned")

	page, err := runs.ListSessionEvents(context.Background(), "linked-1", 0, 0, 16)
	require.NoError(t, err)
	require.Len(t, page.Events, 3, "every boundary must be recorded, so a resumed session replays the result")
}

// A tool call streams its output while it is still executing, and the delta
// that carries a chunk is a boundary of a running call. The subagent's view
// reached it through the canonical event, which serialized only the text — so
// the card it painted knew neither that the call was running nor which command
// it was running, and the header read "Ran" over output that was still
// arriving. The primary conversation, whose hook stamped the status itself,
// read "Running" for the same call.
func TestSubagentToolOutputDeltaReadsAsRunning(t *testing.T) {
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	s := sessionEnv{Home: home, SQL: db, RunSvc: runs}.session()
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "linked-1", "linked-1"))
	child, err := runs.CreateRun(ctx, "linked-1", "child")
	require.NoError(t, err)
	const rosterKey = "subagent-b74a2164"

	deltas := make(chan NewMessageMsg, 8)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.ToolOutputDelta {
			deltas <- m
		}
	})

	agentCtx := tool.WithHookAgentID(context.Background(), rosterKey)
	canonical, ok := tool.RunEventFromStep(agentCtx, "linked-1", child.ID, "tui", tool.StepEvent{
		Kind: event.RunEventToolOutputDelta, StepID: "call_stream", ToolName: "shell",
		Input:  map[string]any{"command": "node scripts/build-all.mjs"},
		Output: map[string]any{"chunk": "[build-all] tsdown\n"},
	})
	require.True(t, ok, "a streaming shell boundary must project into a run event")
	require.NoError(t, s.publishRunEvent(context.Background(), canonical))

	var got NewMessageMsg
	select {
	case got = <-deltas:
	case <-time.After(2 * time.Second):
		t.Fatal("the streaming boundary never reached the surface")
	}
	require.Equal(t, rosterKey, strings.TrimSpace(got.Msg.AgentID))

	var r Reducer
	frames := r.Reduce(got).Frames
	require.Len(t, frames, 1)
	require.Equal(t, "Running node scripts/build-all.mjs", ToolDisplayHeader(frames[0], home))
}

// Approval recovery is not silent bookkeeping: it fails the run it recovers and
// tells the user an approval of theirs was interrupted. The durable outbox it
// drains is shared by every conversation on the machine, so draining all of it
// through whichever surface happened to attach opened a brand-new session with
// two messages from an older one — and, for a continuation that was resumable
// rather than uncertain, would have replayed that conversation's tool call into
// it. The conversation the surface has open is the boundary.
func TestApprovalRecoveryReportsOnlyTheOpenConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	runs := &state.RunStore{DB: db}
	actions := &state.ActionService{DB: db}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "cli-earlier", "cli-earlier"))
	s := sessionEnv{Home: home, SQL: db, RunSvc: runs, ActionSvc: actions}.session()

	// An earlier conversation whose subagent was left waiting at a gate nobody
	// answered before the process it ran in went away.
	prior, err := runs.CreateRun(ctx, "cli-earlier", "review the diff")
	require.NoError(t, err)
	child, err := runs.CreateSubagentRun(ctx, prior.ID, "cli-earlier", "verification")
	require.NoError(t, err)
	action, err := actions.CreatePending(ctx, "cli-earlier", "shell", map[string]any{"session_id": "cli-earlier"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, child.ID, state.Wait{
		RunID: child.ID, ActionID: action.ID, ToolName: "shell", ToolInputJSON: "{}",
		AgentID: "subagent-ced9a279", SubagentType: "verification",
	}))
	expired, err := actions.ExpireIfPending(ctx, action.ID, "the process that asked is gone")
	require.NoError(t, err)
	require.True(t, expired)

	failures := make(chan NewMessageMsg, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindError {
			failures <- m
		}
	})

	s.StartApprovalRecovery("cli-fresh")
	select {
	case m := <-failures:
		t.Fatalf("a new session was told about another conversation's approval: %q", m.Msg.Content)
	case <-time.After(300 * time.Millisecond):
	}
	parked, err := runs.GetRun(ctx, child.ID)
	require.NoError(t, err)
	require.NotEqual(t, state.RunStatusFailed, parked.Status, "another conversation's run is not this surface's to end")

	// Opening the conversation that owns it is what reports it, in the place it
	// belongs.
	s.StartApprovalRecovery("cli-earlier")
	reported := requireUIMessage(t, failures)
	require.Contains(t, reported.Msg.Content, "the process that asked is gone")
	recovered, err := runs.GetRun(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusFailed, recovered.Status)
}

// ---- plan 127: the primary agent's gates answered where the call is ----

// inlineGateSession builds one session with a live run parked on a shell
// approval whose snapshot carries the parked call, and the RAE the hook
// receives for it.
func inlineGateSession(t *testing.T, kind string) (*ChatSession, *state.RunStore, *state.Action, string, *tool.RequiresActionError) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	actions := &state.ActionService{DB: db}
	runs := &state.RunStore{DB: db}
	runRow, err := runs.CreateRun(ctx, "s1", "inline gate")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("run it")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "call-inline", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: kind, Arguments: "{}"}}),
	}
	var act *state.Action
	if kind == "user_interaction" {
		form := state.AskForm{Kind: "user_interaction", SessionID: "s1", Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Pick one",
			Options: []state.AskOption{{ID: "A", Label: "Alpha"}, {ID: "B", Label: "Beta"}},
		}}}
		act, err = actions.CreateAsk(ctx, form)
	} else {
		act, err = actions.CreatePending(ctx, "s1", kind, map[string]any{"command": "echo hi"})
	}
	if err != nil {
		t.Fatalf("create action: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, runRow.ID, state.Wait{
		RunID: runRow.ID, ActionID: act.ID, ToolName: kind,
		ToolInputJSON: `{"command":"echo hi"}`, SessionSnapshot: snapshot,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	rae := &tool.RequiresActionError{
		RunID: runRow.ID, ActionID: act.ID, ActionKind: kind, ToolName: kind,
		ToolInput: map[string]any{"command": "echo hi"}, SessionSnapshot: snapshot,
	}
	return cs, runs, act, runRow.ID, rae
}

func inlineGateCtx(runID string) context.Context {
	return llm.WithAgentSessionID(tool.WithRunID(context.Background(), runID), "s1")
}

// The primary agent's own gate is approved where its call waits: the waiting
// call's context carries the approved action, the run stays the only run, and
// the conversation records the question (with its tool step) and the answer.
func TestInlineApprovalApprovesWithoutASecondRun(t *testing.T) {
	cs, runs, act, runID, rae := inlineGateSession(t, "shell")
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}})

	resumeCtx, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	if err != nil {
		t.Fatalf("resolveInlineApproval: %v", err)
	}
	if got := tool.ApprovedActionIDFromContext(resumeCtx); got != act.ID {
		t.Fatalf("approved action id = %q, want %q", got, act.ID)
	}
	list, err := runs.ListRunsBySession(context.Background(), "s1", 10)
	if err != nil {
		t.Fatalf("ListRunsBySession: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("runs = %d, want the one run the gate belongs to", len(list))
	}
	requested, err := runs.ListSessionEventsOfType(context.Background(), "s1", event.RunEventApprovalReq, 10)
	if err != nil {
		t.Fatalf("approval_requested events: %v", err)
	}
	if len(requested) != 1 {
		t.Fatalf("approval_requested events = %d, want 1", len(requested))
	}
	var reqPayload event.ApprovalRequestedPayload
	if err := json.Unmarshal(requested[0].Payload, &reqPayload); err != nil {
		t.Fatalf("unmarshal approval_requested: %v", err)
	}
	if reqPayload.ToolStepID != "call-inline" {
		t.Fatalf("approval_requested tool_step_id = %q, want the parked call's", reqPayload.ToolStepID)
	}
	resolved, err := runs.ListSessionEventsOfType(context.Background(), "s1", event.RunEventApprovalResolved, 10)
	if err != nil {
		t.Fatalf("approval_resolved events: %v", err)
	}
	if len(resolved) != 1 {
		t.Fatalf("approval_resolved events = %d, want 1", len(resolved))
	}
	// The wait row is what a crash recovery would resume from: it still parks
	// the run on the answered action, with the lease the answer left.
	wait, err := runs.GetWaitForRun(context.Background(), runID)
	if err != nil || wait == nil {
		t.Fatalf("wait row after the in-place answer: %v, %v", wait, err)
	}
	if wait.ActionID != act.ID {
		t.Fatalf("wait row action = %q, want the answered action", wait.ActionID)
	}
}

// A refusal without words answers the gate with the stop error: no resume
// dispatch, no second run — the waiting call stops the turn itself.
func TestInlineApprovalRefusalWithoutWordsStopsInPlace(t *testing.T) {
	cs, runs, _, runID, rae := inlineGateSession(t, "shell")
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Cancelled: true}}})

	resumeCtx, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	if !errors.Is(err, tool.ErrApprovalRejectedStop) {
		t.Fatalf("resolveInlineApproval err = %v, want ErrApprovalRejectedStop", err)
	}
	if resumeCtx != nil {
		t.Fatal("a refused gate returns no continuation context")
	}
	list, err := runs.ListRunsBySession(context.Background(), "s1", 10)
	if err != nil {
		t.Fatalf("ListRunsBySession: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("runs = %d, want the one run — no rejected-stop continuation", len(list))
	}
}

// A refusal written with words draws its card in place, and the card's meta
// carries the user's own sentence — the same words the runtime's denied step
// records for replay, so the live card and every replay of the refusal show
// them (plan 154).
func TestInlineApprovalRefusedCardCarriesTheUsersWords(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "shell")
	cards := make(chan NewMessageMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			cards <- m
		}
	})

	gate, ok := turn.SubagentApprovalGateFromError(rae)
	require.True(t, ok)
	cs.notifyInPlaceRefusedCard(gate, turn.ToolApprovalRequest{
		SessionID: "s1", RunID: runID, ToolName: "shell",
		ToolStepID: "call-inline", ToolInputJSON: `{"command":"echo hi"}`,
	}, turn.ToolApprovalDecision{Denied: true, DenyReason: "改成移到 trash/"})

	card := requireUIMessage(t, cards)
	require.Equal(t, "改成移到 trash/", card.Msg.ToolMeta.DenyFeedback)
}

// Cancelling an in-place gate is not refusing it: the call never ran, so its
// card reads as canceled with only the shared stopped sentence — the same card
// the finalize and the orphan rebuild draw, and the one the gate rule then
// leaves undrawn when it has nothing to say.
func TestInlineApprovalCancelledCardIsACancel(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "shell")
	cards := make(chan NewMessageMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			cards <- m
		}
	})

	gate, ok := turn.SubagentApprovalGateFromError(rae)
	require.True(t, ok)
	cs.notifyInPlaceRefusedCard(gate, turn.ToolApprovalRequest{
		SessionID: "s1", RunID: runID, ToolName: "shell",
		ToolStepID: "call-inline", ToolInputJSON: `{"command":"echo hi"}`,
	}, turn.ToolApprovalDecision{Cancelled: true})

	card := requireUIMessage(t, cards)
	require.Equal(t, "canceled", card.Msg.ToolMeta.Status)
	require.Empty(t, card.Msg.ToolMeta.DenyFeedback)
	require.Equal(t, testStoppedCallBody, card.Msg.Content)
}

// A question cancelled in place is the exception: its card is the refusal the
// runtime records for the call — "User declined to answer questions" over
// what was asked — the same card the replay draws. The question overlay prints
// no confirmation line, so a wordless canceled card, which the gate rule
// drops, left the transcript with nothing that said the question was
// cancelled.
func TestInlineApprovalCancelledAskKeepsTheRefusalCard(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "user_interaction")
	cards := make(chan NewMessageMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			cards <- m
		}
	})

	gate, ok := turn.SubagentApprovalGateFromError(rae)
	require.True(t, ok)
	cs.notifyInPlaceRefusedCard(gate, turn.ToolApprovalRequest{
		SessionID: "s1", RunID: runID, ToolName: "user_interaction",
		ToolStepID:    "call-inline",
		ToolInputJSON: `{"questions":[{"id":"q1","prompt":"Pick one","options":[{"id":"A","label":"Alpha"},{"id":"B","label":"Beta"}]}]}`,
	}, turn.ToolApprovalDecision{Cancelled: true})

	card := requireUIMessage(t, cards)
	require.Equal(t, "denied", card.Msg.ToolMeta.Status)
	require.Empty(t, card.Msg.ToolMeta.DenyFeedback)
	require.Equal(t, "Pick one (Alpha / Beta)", card.Msg.Content)
}

// A user_interaction question answered in place records the answer on the
// action and dispatches no resume: the waiting call reads it on its re-run.
func TestInlineApprovalAnswersAUserInteractionInPlace(t *testing.T) {
	cs, runs, act, runID, rae := inlineGateSession(t, "user_interaction")
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{
		Approved:      true,
		AskAnswerJSON: `{"answers":[{"question_id":"q1","option_ids":["A"]}]}`,
	}}})

	resumeCtx, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	if err != nil {
		t.Fatalf("resolveInlineApproval: %v", err)
	}
	if got := tool.ApprovedActionIDFromContext(resumeCtx); got != act.ID {
		t.Fatalf("approved action id = %q, want %q", got, act.ID)
	}
	answered, err := cs.actionSvc().Get(context.Background(), act.ID)
	if err != nil {
		t.Fatalf("reload action: %v", err)
	}
	if answered.Status != state.ActionAnswered {
		t.Fatalf("action status = %q, want answered", answered.Status)
	}
	if !strings.Contains(answered.AnswerJSON, "q1") || !strings.Contains(answered.AnswerJSON, `"A"`) {
		t.Fatalf("answer json = %q, want the submitted answer", answered.AnswerJSON)
	}
	list, err := runs.ListRunsBySession(context.Background(), "s1", 10)
	if err != nil {
		t.Fatalf("ListRunsBySession: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("runs = %d, want the one run — the ask resumed nothing", len(list))
	}
}

// With no interactive surface the gate comes back unchanged: the turn
// unwinds on it exactly as it did before in-place answering existed.
func TestInlineApprovalWithoutASinkHandsTheGateBack(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "shell")
	returned, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	if returned != nil {
		t.Fatal("a handed-back gate returns no continuation context")
	}
	var gate *tool.RequiresActionError
	if !errors.As(err, &gate) || gate == nil || gate.ActionID != rae.ActionID {
		t.Fatalf("resolveInlineApproval err = %v, want the gate itself handed back", err)
	}
}

// slashImageSession builds a session whose one model accepts images or, with
// accepts false, a catalog row that cannot — the shape a session model takes
// when the operator switched to a text-only one.
func slashImageSession(t *testing.T, accepts bool) (*ChatSession, *capturingLLM) {
	t.Helper()
	previous, err := llm.RepoModelsJSONForTest()
	require.NoError(t, err)
	t.Cleanup(func() {
		if restored, err := llm.Parse(previous); err == nil {
			llm.SetGlobalCatalogForTest(restored)
		}
	})
	flag := "false"
	if accepts {
		flag = "true"
	}
	cat, err := llm.Parse([]byte(`{"openai/gpt-main":{"id":"openai/gpt-main","attachment":` + flag + `,"limit":{"context":200000,"output":8000}}}`))
	require.NoError(t, err)
	llm.SetGlobalCatalogForTest(cat)
	model := &capturingLLM{text: "read."}
	return newCharacterizationSession(t, model), model
}

// oneImageIn counts the image parts in a message.
func oneImageIn(parts []llm.ContentPart) int {
	images := 0
	for _, part := range parts {
		if part.Type == llm.ContentTypeImageBase64 {
			images++
		}
	}
	return images
}

// A slash command's turn is the draft's turn: expanding the command rewrites
// only the model text, so the draft's image still reaches the model, and the
// row keeps a reference to it for the replay.
func TestDispatchSurfaceTurnSkillCommandKeepsImageAttachment(t *testing.T) {
	s, model := slashImageSession(t, true)
	ctx := context.Background()
	sid := "slash-image-kept"
	img := newTestPNG(t)

	require.NoError(t, s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
		SessionID:   sid,
		UserText:    "/init",
		Attachments: []turn.InputAttachment{{Path: img, Label: "probe.png"}},
	}))

	received := model.lastReceived()
	require.NotEmpty(t, received)
	var user *llm.Message
	for i := range received {
		if received[i].Role == llm.RoleUser && strings.Contains(received[i].TextContent(), "FOREBRAIN.md") {
			user = &received[i]
			break
		}
	}
	require.NotNil(t, user, "the expanded /init prompt must reach the model: %+v", received)
	require.Equal(t, 1, oneImageIn(user.Parts), "the draft's image must be sent exactly once: %+v", user.Parts)

	rows := captureCharacterization(t, s, sid).Messages
	require.NotEmpty(t, rows)
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "/init", rows[0].Content, "resume replay still shows the command the user typed")
	require.Contains(t, rows[0].PartsJSON, state.PartTypeFileReference)
	requireJSONContainsPath(t, rows[0].PartsJSON, img)
	require.NotContains(t, rows[0].PartsJSON, "base64", "the row references the file rather than carrying its bytes")
}

// The face of the field bug: a session model that cannot take images must
// refuse the slash turn and name /model, instead of running blind while the
// transcript looks illustrated.
func TestDispatchSurfaceTurnSkillCommandRefusedByTextOnlyModel(t *testing.T) {
	s, model := slashImageSession(t, false)
	ctx := context.Background()
	sid := "slash-image-refused"
	img := newTestPNG(t)

	err := s.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
		SessionID:   sid,
		UserText:    "/init",
		Attachments: []turn.InputAttachment{{Path: img, Label: "probe.png"}},
	})
	require.Error(t, err)
	var refused *run.ImageInputRefusedError
	require.ErrorAs(t, err, &refused)
	require.Contains(t, err.Error(), "does not accept image input")
	require.Contains(t, err.Error(), "/model")
	require.Empty(t, model.lastReceived(), "a refused turn must not send a request")

	rows := captureCharacterization(t, s, sid).Messages
	require.Len(t, rows, 1, "the refused message is kept")
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "/init", rows[0].Content)
	require.Contains(t, rows[0].PartsJSON, state.PartTypeFileReference)
	requireJSONContainsPath(t, rows[0].PartsJSON, img)
}

// A peer message is meta for the model and a letter for the reader: nobody at
// this terminal typed it, so the row carries the meta marker, and the live turn
// draws it as the sender's card. A resume must draw that same card — a
// transcript reader that skips every meta row drops the letter from the
// replayed conversation, while the runtime rows the marker was meant to hide
// (the environment context block) must stay hidden.
func TestResumeDrawsThePeerLetterItsSenderWrote(t *testing.T) {
	require := require.New(t)
	s, closeStore := newSurfaceTestSession(t)
	defer closeStore()
	ctx := context.Background()
	const sid = "peer-letter-resume"
	require.NoError(s.sessStore().Ensure(ctx, sid, sid))

	envelope := "<cross-session-message from=\"uds:/tmp/a.sock\" from-name=\"builder\">\n" +
		"please review line 12\n</cross-session-message>"
	// Written through the engine's own path, not by hand: the row a resume
	// reads is the row the delivered turn left behind.
	_, err := turn.PersistUserTurn(ctx, s.sessStore(), turn.UserTurn{
		SessionID: sid, ModelInput: envelope, Origin: state.MessageOriginPeer,
	})
	require.NoError(err)

	// A runtime row: meta too, and no surface ever drew it.
	runtimeRow := llm.UserMessage(llm.Text("<forebrain_environment_context>\nproject_root: /tmp\n</forebrain_environment_context>"))
	runtimeRow.IsMeta = true
	_, err = s.sessStore().AppendStructuredMessageForRun(ctx, sid, "", "user",
		runtimeRow.TextContent(), "", state.MessagePartsJSON(runtimeRow, runtimeRow.TextContent()),
		"", "", "", "", state.MessageExecTiming{})
	require.NoError(err)

	rows, err := s.SurfaceTranscriptMessages(ctx, sid)
	require.NoError(err)
	var letters int
	for _, row := range rows {
		if state.MessageOrigin(row.PartsJSON) == state.MessageOriginPeer {
			letters++
		}
		if strings.Contains(row.Content, "forebrain_environment_context") {
			t.Fatalf("a runtime meta row reached the replay: %q", row.Content)
		}
	}
	require.Equal(1, letters, "the peer letter must be among the rows a resume replays: %#v", rows)

	// And what those rows draw: the same card the live turn drew, one glyph.
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTurnsToRenderer(renderer, rows)
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("replayed blocks=%d want the letter alone", len(renderer.vm.blocks))
	}
	lines := renderFrameLines(renderer.vm.blocks[0].frame, 80, DiffThemeDark, 0)
	if len(lines) == 0 {
		t.Fatal("the replayed letter drew no lines")
	}
	if got := stripAllANSI(lines[0]); got != "↘ Received a message from builder" {
		t.Fatalf("replayed letter head = %q, want the sender's card", got)
	}
}

// ---- fix-user-interaction-subagent-ask: ask gates carry their form ----

// A subagent's user_interaction gate reaches its overlay through the RAE the
// interactor throws; the gate the surface builds from it must carry the ask
// form payload, or newQuestionOverlay refuses with "missing ask form payload"
// and the whole child run dies.
func TestSubagentAskGateCarriesTheForm(t *testing.T) {
	cs, _, act, runID, rae := inlineGateSession(t, "user_interaction")
	rae.AgentID = "worker-1"
	rae.SubagentType = "explore"
	// The interactor now throws the gate with its form; this line is the new
	// contract the subagent path consumes.
	rae.AskFormJSON = act.PayloadJSON
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)
	if _, err := cs.resolveSubagentApproval(inlineGateCtx(runID), rae); err != nil {
		t.Fatalf("resolveSubagentApproval: %v", err)
	}
	if len(sink.requests) != 1 {
		t.Fatalf("prompts=%d want 1", len(sink.requests))
	}
	got := strings.TrimSpace(sink.requests[0].AskFormJSON)
	if got == "" {
		t.Fatalf("subagent ask gate carried no form payload; overlay fails 'missing ask form payload'")
	}
	if got != strings.TrimSpace(act.PayloadJSON) {
		t.Fatalf("AskFormJSON=%q want action payload", got)
	}
}

type failingApprovalSink struct{ err error }

func (s *failingApprovalSink) PromptToolApproval(context.Context, turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
	return turn.ToolApprovalDecision{}, s.err
}

// When the in-place approval prompt itself fails (an overlay construction
// error, not an answer), the parked ask step must end as a failed card with
// the error on it — not stay pending to be swept into a lying "Canceled".
func TestInPlaceApprovalPromptFailureShowsFailedCard(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "user_interaction")
	cs.SetToolApprovalSink(&failingApprovalSink{err: errors.New("overlay boom")})
	failed := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool &&
			m.Msg.StepID == "call-inline" && strings.EqualFold(m.Msg.ToolMeta.Status, "failed") {
			failed <- m.Msg
		}
	})
	_, _ = cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	select {
	case m := <-failed:
		if !strings.Contains(m.Content, "overlay boom") {
			t.Fatalf("failed card body = %q, want the prompt error", m.Content)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("failed prompt left parked ask pending (swept Canceled); want failed card")
	}
}

// The failed card is not only painted live: its failed completion is filed on
// the run, because that row is what a resumed conversation replays. Without it
// the call has no result row and replayOrphanToolCallMessage sweeps it into a
// lying "Canceled (no output)" — the error the user caused nothing of.
func TestInPlaceApprovalPromptFailurePersistsFailedCompletion(t *testing.T) {
	cs, runs, _, runID, rae := inlineGateSession(t, "user_interaction")
	cs.SetToolApprovalSink(&failingApprovalSink{err: errors.New("overlay boom")})
	_, _ = cs.resolveInlineApproval(inlineGateCtx(runID), rae)

	completed, err := runs.ListSessionEventsOfType(context.Background(), "s1", event.RunEventToolCompleted, 10)
	require.NoError(t, err)
	var found *event.ToolCallCompletedPayload
	for i := range completed {
		var p event.ToolCallCompletedPayload
		require.NoError(t, json.Unmarshal(completed[i].Payload, &p))
		if p.StepID == "call-inline" && strings.EqualFold(p.ToolMeta.Status, "failed") && strings.Contains(p.Error, "overlay boom") {
			found = &p
			break
		}
	}
	require.NotNil(t, found, "no failed tool_completed row for call-inline; replay would draw Canceled")
}

// A subagent's gate fails its in-place prompt: the failed card must land in the
// child's own view (AgentID on the live message and on the filed completion),
// not the primary agent's. An empty AgentID is the primary's gate; this one is
// the child's, so the routing fact is the child id.
func TestInPlaceApprovalPromptFailureRoutesFailedCardToChild(t *testing.T) {
	cs, runs, act, runID, rae := inlineGateSession(t, "user_interaction")
	rae.AgentID = "worker-1"
	rae.SubagentType = "explore"
	rae.AskFormJSON = act.PayloadJSON
	// The subagent path files the completion on the dispatching conversation,
	// recovered from the durable dispatch ledger (startSubagent writes it at
	// spawn). Seed that record so the gate's run resolves to "s1"; without it
	// req.SessionID is empty and persistRunEvent silently skips the row.
	if err := agent.AppendHistory(cs.stateRoot(), agent.HistoryEntry{
		RunID: runID, SessionID: "s1", Status: agent.StatusRunning,
	}); err != nil {
		t.Fatalf("AppendHistory error: %v", err)
	}
	cs.SetToolApprovalSink(&failingApprovalSink{err: errors.New("overlay boom")})
	failed := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool &&
			m.Msg.StepID == "call-inline" && strings.EqualFold(m.Msg.ToolMeta.Status, "failed") {
			failed <- m.Msg
		}
	})
	_, _ = cs.resolveSubagentApproval(inlineGateCtx(runID), rae)
	select {
	case m := <-failed:
		require.Equal(t, "worker-1", strings.TrimSpace(m.AgentID), "live failed card must route to the child view")
		require.Contains(t, m.Content, "overlay boom")
	case <-time.After(2 * time.Second):
		t.Fatalf("subagent failed prompt drew no failed card")
	}

	completed, err := runs.ListSessionEventsOfType(context.Background(), "s1", event.RunEventToolCompleted, 10)
	require.NoError(t, err)
	var found *event.ToolCallCompletedPayload
	for i := range completed {
		var p event.ToolCallCompletedPayload
		require.NoError(t, json.Unmarshal(completed[i].Payload, &p))
		if p.StepID == "call-inline" && strings.EqualFold(p.ToolMeta.Status, "failed") {
			found = &p
			break
		}
	}
	require.NotNil(t, found, "no failed completion filed for the child's call")
	require.Equal(t, "worker-1", strings.TrimSpace(found.ToolMeta.AgentID), "filed completion must carry the child agent id")
}

// sessionGatingLLM holds the model call of one conversation until release is
// closed, so a test can keep that session's turn in flight while another
// session's turn runs (or waits) (plan 522 Stage A).
type sessionGatingLLM struct {
	hold    string
	entered chan string
	release chan struct{}
}

func (m *sessionGatingLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sid == "" {
		for _, msg := range messages {
			if strings.Contains(msg.TextContent(), "hold-"+m.hold) {
				sid = m.hold
				break
			}
		}
	}
	if sid == m.hold {
		select {
		case m.entered <- sid:
		default:
		}
		select {
		case <-m.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("reply from " + sid)})
	return &llm.Result{Message: &msg}, nil
}

// Two conversations must run their turns in parallel: keeping one session's
// model call in flight must not hold the other session's turn behind it (plan
// 522 A1: the per-session Foreground lock replaces the process-wide
// dispatchTurnMu).
func TestTurnLockDifferentSessionsRunConcurrently(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	gate := &sessionGatingLLM{hold: "sess-a", entered: make(chan string, 1), release: make(chan struct{})}
	restore := run.SetLLMOverrideForTest(gate)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	doneA := make(chan error, 1)
	go func() {
		doneA <- s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: "sess-a",
			UserText:  "hold-sess-a",
		})
	}()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("session A never reached the provider")
	}

	doneB := make(chan error, 1)
	go func() {
		doneB <- s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: "sess-b",
			UserText:  "run in sess-b",
		})
	}()
	select {
	case err := <-doneB:
		if err != nil {
			t.Fatalf("session B dispatch: %v", err)
		}
	case <-time.After(3 * time.Second):
		// The pre-522 tree serialized every session on dispatchTurnMu: release
		// session A so the blocked goroutine unwinds before failing.
		close(gate.release)
		select {
		case <-doneA:
		case <-time.After(5 * time.Second):
		}
		select {
		case <-doneB:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("session B's turn was head-of-line blocked behind session A")
	}

	close(gate.release)
	select {
	case err := <-doneA:
		if err != nil {
			t.Fatalf("session A dispatch: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("session A did not finish after release")
	}
}

// The same conversation stays serial: a second turn for a session whose first
// turn is still running waits for it, never running both at once.
func TestTurnLockSameSessionStaysSerial(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	gate := &sessionGatingLLM{hold: "sess-a", entered: make(chan string, 2), release: make(chan struct{})}
	restore := run.SetLLMOverrideForTest(gate)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	done1 := make(chan error, 1)
	go func() {
		done1 <- s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: "sess-a",
			UserText:  "hold-sess-a first",
		})
	}()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first turn never reached the provider")
	}

	done2 := make(chan error, 1)
	go func() {
		done2 <- s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: "sess-a",
			UserText:  "second turn",
		})
	}()
	select {
	case <-gate.entered:
		t.Fatal("a second turn for the same session reached the provider while the first was in flight")
	case err := <-done2:
		t.Fatalf("a second turn for the same session finished while the first was in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(gate.release)
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("first dispatch: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("first turn did not finish")
	}
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("second dispatch: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("second turn did not finish after the first")
	}
}

// A synchronous resume happens inside the dispatch that already holds the
// session's Foreground slot. The resume must run the locked body directly: a
// second Lock on the non-reentrant locker would deadlock the whole dispatch.
func TestTurnLockSynchronousResumeDoesNotDeadlock(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	s.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}})

	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	toolCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ran it")})
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: &toolCallMsg}, {Message: &finalMsg},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	sessionID := "sync-resume-no-deadlock"
	done := make(chan error, 1)
	go func() {
		done <- s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
			SessionID: sessionID,
			UserText:  "run echo hi with escalated permissions",
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("DispatchSurfaceTurn = %v, want nil", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("synchronous approval resume deadlocked inside DispatchSurfaceTurn")
	}
	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run", got.Runs)
	}
	if len(got.Waits) != 0 {
		t.Fatalf("Waits = %+v, want none after the synchronous resume", got.Waits)
	}
}

// An offscreen turn that parks on an approval gate must keep its session's
// input runtime and queue alive: the queued steer reaches the model on the
// final resume and only then is the dispatch-scoped state retired (plan 522
// A1/A3).
func TestTurnLockOffscreenRAEKeepsQueuedInputUntilResume(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	// sess-b is not the conversation on screen: the surface looks at sess-a.
	s.SetViewingSession("sess-a")

	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	toolCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
	finalMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done after resume")})
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{
		{Message: &toolCallMsg}, {Message: &finalMsg},
	}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	const sessionID = "offscreen-b"
	if err := s.DispatchPeerTurn(context.Background(), sessionID, "<peer>please run echo hi</peer>", state.MessageOriginPeer); err != nil {
		t.Fatalf("DispatchPeerTurn: %v", err)
	}
	pending := s.pendingApprovalFor(sessionID)
	if pending == nil {
		t.Fatal("the parked approval for the offscreen session was not recorded")
	}

	q := s.SurfaceInputQueue(sessionID)
	if q == nil || q.Runtime() == nil {
		t.Fatal("the offscreen RAE dropped the session's input runtime: queued steers would never reach the final resume")
	}
	if !q.Steer(run.Input{Parts: []llm.ContentPart{llm.Text("queued while parked")}}) {
		t.Fatal("could not queue a steer for the parked offscreen session")
	}

	decideApproval(t, s, sessionID, pending.ActionID, turn.ToolApprovalDecision{Approved: true})
	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run after the resume", got.Runs)
	}
	var sawSteer bool
	for _, msg := range got.Messages {
		if msg.Role == "user" && msg.Content == "queued while parked" {
			sawSteer = true
		}
	}
	if !sawSteer {
		t.Fatalf("the steer queued while the offscreen turn was parked never reached the resumed run: %+v", got.Messages)
	}
	if q.Runtime() != nil {
		t.Fatal("the dispatch-scoped input runtime was not retired after the final resume completed")
	}
}

// Cancelling an offscreen parked gate retires the dispatch-scoped input state
// that the RAE kept alive.
func TestTurnLockOffscreenRAECancelRetiresInputState(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	s.SetViewingSession("sess-a")

	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "test",
	})
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	toolCallMsg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
	restore := run.SetLLMOverrideForTest(&sequencedLLM{results: []*llm.Result{{Message: &toolCallMsg}}})
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	const sessionID = "offscreen-cancel-b"
	if err := s.DispatchPeerTurn(context.Background(), sessionID, "<peer>please run echo hi</peer>", state.MessageOriginPeer); err != nil {
		t.Fatalf("DispatchPeerTurn: %v", err)
	}
	pending := s.pendingApprovalFor(sessionID)
	if pending == nil {
		t.Fatal("the parked approval for the offscreen session was not recorded")
	}
	q := s.SurfaceInputQueue(sessionID)
	if q == nil || q.Runtime() == nil {
		t.Fatal("the offscreen RAE dropped the session's input runtime before the cancel")
	}
	if !s.abortPendingApproval(sessionID, pending.ActionID) {
		t.Fatal("abortPendingApproval reported nothing to cancel")
	}
	if q.Runtime() != nil {
		t.Fatal("cancelling the parked gate left the session's input runtime attached")
	}
}

// An asynchronous resume (a decision made outside the dispatch's synchronous
// execution context) must acquire the target conversation's Foreground slot
// before any side effect: while another execution holds that slot, nothing is
// taken, claimed or marked running, and a cancelled wait leaves no side effect
// behind even after the slot is freed (plan 522 A1/A2).
// ---- plan 522 B1/B2: background wake, consumer-time UI, approval ownership ----

// wakeBarrierLLM holds every model call until the test releases it and reports
// which prompt reached the provider, so a test can see which conversations are
// talking at the same time and in what order.
type wakeBarrierLLM struct {
	mu      sync.Mutex
	entered chan string
	release chan struct{}
}

func (m *wakeBarrierLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	label := ""
	for _, msg := range messages {
		text := msg.TextContent()
		for _, name := range []string{"wake-a1", "wake-a2", "wake-b1"} {
			if strings.Contains(text, name) {
				label = name
			}
		}
	}
	if m.entered != nil {
		select {
		case m.entered <- label:
		default:
		}
	}
	if m.release != nil {
		select {
		case <-m.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("reply to " + label)})
	return &llm.Result{Message: &msg}, nil
}

// attachedBackgroundWakeSession builds a session whose surface is attached (it has a UI
// sink, as the real loop always gives it) and runs one gated model call per
// turn. The gate is the test's own, so nothing here depends on a provider.
func attachedBackgroundWakeSession(t *testing.T, gate *wakeBarrierLLM) *ChatSession {
	t.Helper()
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	s.PrependUINotify(func(any) {})
	t.Cleanup(s.stopUINotificationDispatcher)
	restore := run.SetLLMOverrideForTest(gate)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}
	return s
}

// Two wakes owed to one conversation run one after the other, in the order they
// were accepted: the conversation has one queue and one worker (plan 522 B1).
func TestBackgroundWakeSameSessionRunsWakesInArrivalOrder(t *testing.T) {
	gate := &wakeBarrierLLM{entered: make(chan string, 4), release: make(chan struct{})}
	s := attachedBackgroundWakeSession(t, gate)
	const sessionID = "bg-fifo"
	if !s.StartBackgroundPeerTurn(process.PeerPrompt{SessionID: sessionID, Text: "wake-a1 first", Origin: state.MessageOriginProcess, MsgID: "m1", BackgroundWork: true}) {
		t.Fatal("the first background wake was refused")
	}
	if !s.StartBackgroundPeerTurn(process.PeerPrompt{SessionID: sessionID, Text: "wake-a2 second", Origin: state.MessageOriginProcess, MsgID: "m2", BackgroundWork: true}) {
		t.Fatal("the second background wake was refused")
	}
	// The first turn is running and blocked at the model; the second must not
	// have reached it.
	first := awaitEnteredLabel(t, gate.entered)
	if first != "wake-a1" {
		t.Fatalf("first model call = %q, want the first wake", first)
	}
	select {
	case got := <-gate.entered:
		t.Fatalf("model call %q ran beside the first wake of the same conversation", got)
	case <-time.After(200 * time.Millisecond):
	}
	// Nothing holds the turns now: the queue drains in arrival order.
	close(gate.release)
	second := awaitEnteredLabel(t, gate.entered)
	if second != "wake-a2" {
		t.Fatalf("second model call = %q, want the wake that arrived second", second)
	}
	s.waitBackgroundPeerTurns()
}

// Two conversations' background wakes run side by side: each holds its own
// Foreground slot, and one waiting on the model must not hold the other
// (plan 522 B1).
func TestBackgroundWakeTwoConversationsRunAtOnce(t *testing.T) {
	gate := &wakeBarrierLLM{entered: make(chan string, 4), release: make(chan struct{})}
	s := attachedBackgroundWakeSession(t, gate)
	for _, prompt := range []process.PeerPrompt{
		{SessionID: "bg-a", Text: "wake-a1", Origin: state.MessageOriginProcess, MsgID: "a1", BackgroundWork: true},
		{SessionID: "bg-b", Text: "wake-b1", Origin: state.MessageOriginProcess, MsgID: "b1", BackgroundWork: true},
	} {
		if !s.StartBackgroundPeerTurn(prompt) {
			t.Fatalf("background wake %q was refused", prompt.MsgID)
		}
	}
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case label := <-gate.entered:
			seen[label] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("both conversations' wakes did not reach the model together: saw %v", seen)
		}
	}
	if !seen["wake-a1"] || !seen["wake-b1"] {
		t.Fatalf("wakes in flight = %v, want one per conversation", seen)
	}
	close(gate.release)
	s.waitBackgroundPeerTurns()
}

func awaitEnteredLabel(t *testing.T, entered <-chan string) string {
	t.Helper()
	select {
	case label := <-entered:
		return label
	case <-time.After(5 * time.Second):
		t.Fatal("no background turn reached the model")
		return ""
	}
}

// An approval raised by an off-screen conversation is not put on this screen:
// the gate unwinds, its run parks with the durable wait row, and the surface's
// single-file approval lock and the approval sink are never touched (plan 522
// B2). The on-screen case still asks, so the guard is the conversation's and
// not a blanket refusal.
func TestApprovalOffscreenInlineGateDoesNotAskTheScreen(t *testing.T) {
	cs, _, _, runID, rae := inlineGateSession(t, "shell")
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)
	// The reader is looking at another conversation.
	cs.SetViewingSession("some-other-conversation")

	got, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae)
	if got != nil {
		t.Fatalf("resume context = %v, want none: an off-screen gate unwinds", got)
	}
	if err != rae {
		t.Fatalf("err = %v, want the gate itself handed back", err)
	}
	if len(sink.requests) != 0 {
		t.Fatalf("the approval sink was asked %d times for another conversation's gate", len(sink.requests))
	}

	// Back on the conversation that raised it, the same gate is asked.
	cs.SetViewingSession("s1")
	if _, err := cs.resolveInlineApproval(inlineGateCtx(runID), rae); err != nil {
		t.Fatalf("resolveInlineApproval on screen: %v", err)
	}
	if len(sink.requests) != 1 {
		t.Fatalf("the approval sink was asked %d times on screen, want 1", len(sink.requests))
	}
}

// A subagent's gate belongs to the conversation the child serves: off screen it
// unwinds instead of drawing over another conversation (plan 522 B2).
func TestApprovalOffscreenSubagentGateDoesNotAskTheScreen(t *testing.T) {
	cs, _, act, childRunID, rae := inlineGateSession(t, "shell")
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)
	// The child's execution belongs to the conversation that dispatched it
	// (the durable dispatch ledger startSubagent writes at spawn).
	if err := agent.AppendHistory(cs.stateRoot(), agent.HistoryEntry{
		RunID: childRunID, SessionID: "s1", Status: agent.StatusRunning,
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	cs.SetViewingSession("some-other-conversation")

	if got, err := cs.resolveSubagentApproval(inlineGateCtx(childRunID), rae); got != nil || err != rae {
		t.Fatalf("resolveSubagentApproval off screen = (%v, %v), want the gate handed back", got, err)
	}
	if len(sink.requests) != 0 {
		t.Fatalf("the approval sink was asked %d times for another conversation's subagent gate (action %s)", len(sink.requests), act.ID)
	}
}

// The plan reviewer's gate is answered on the conversation whose action it is:
// off screen the surface takes no answer and asks nothing (plan 522 B2).
func TestPlanReviewApprovalOffscreenDoesNotAskTheScreen(t *testing.T) {
	cs, _, act, _, rae := inlineGateSession(t, "shell")
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)
	cs.SetViewingSession("some-other-conversation")

	if got, err := cs.resolvePlanReviewApproval(inlineGateCtx(rae.RunID), "s1", rae); got != nil || err != rae {
		t.Fatalf("resolvePlanReviewApproval off screen = (%v, %v), want the gate handed back", got, err)
	}
	if len(sink.requests) != 0 {
		t.Fatalf("the approval sink was asked %d times for another conversation's plan review (action %s)", len(sink.requests), act.ID)
	}
}

// A plan review lands on the conversation its action belongs to, even when
// another conversation's gate was parked later (plan 522 B2): the action names
// the owner, the newest pending record does not.
func TestPlanReviewEventTargetFollowsTheActionNotTheLatestGate(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))
	require.NoError(t, store.Ensure(ctx, "s2", "s2"))
	actions := &state.ActionService{DB: db}
	runs := &state.RunStore{DB: db}
	cs := sessionEnv{Home: home, SessStore: store, ActionSvc: actions, RunSvc: runs}.session()

	// s1's gate is parked first, s2's second: the newest pending record is s2's.
	act1, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{"plan": "y"})
	require.NoError(t, err)
	cs.setPendingApproval(&chatApprovalResume{ActionID: act1.ID, RunID: "run-1", SessionID: "s1"})
	act2, err := actions.CreatePending(ctx, "s2", "exit_plan_mode", map[string]any{"plan": "x"})
	require.NoError(t, err)
	run2, err := runs.CreateRun(ctx, "s2", "other plan")
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, run2.ID, state.Wait{RunID: run2.ID, ActionID: act2.ID, ToolName: "exit_plan_mode"}))
	cs.setPendingApproval(&chatApprovalResume{ActionID: act2.ID, RunID: run2.ID, SessionID: "s2"})

	gotSession, gotRun := cs.planReviewEventTarget(act1.ID)
	if gotSession != "s1" || gotRun != "run-1" {
		t.Fatalf("planReviewEventTarget(%q) = (%q, %q), want the action's own conversation (s1, run-1)", act1.ID, gotSession, gotRun)
	}
	gotSession, gotRun = cs.planReviewEventTarget(act2.ID)
	if gotSession != "s2" || gotRun != run2.ID {
		t.Fatalf("planReviewEventTarget(%q) = (%q, %q), want (s2, %s)", act2.ID, gotSession, gotRun, run2.ID)
	}
}

// The conversation a notification belongs to travels with it from the producer
// to the loop: the surface reports it while the message is being delivered, the
// loop's sink stamps the message with it, and the consume-time filter compares
// the stamp against the conversation on screen (plan 522 B2). The sink itself
// still receives the message, not an envelope.
func TestPerSessionScopedUINotificationCarriesTheProducingConversation(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	type delivered struct {
		message any
		stamped any
		scope   string
	}
	got := make(chan delivered, 4)
	s.PrependUINotify(func(m any) {
		got <- delivered{message: m, stamped: scopedUINotification(s, m), scope: s.CurrentUINotificationSession()}
	})
	t.Cleanup(s.stopUINotificationDispatcher)

	s.notifyUIScoped("conv-b", RunStartedMsg{RunID: "run-b"})
	select {
	case d := <-got:
		if d.scope != "conv-b" {
			t.Fatalf("delivery scope = %q, want the producing conversation conv-b", d.scope)
		}
		if _, ok := d.message.(RunStartedMsg); !ok {
			t.Fatalf("the sink received %#v, want the message itself", d.message)
		}
		stamped, ok := d.stamped.(sessionScopedUIMsg)
		if !ok {
			t.Fatalf("the loop's sink did not stamp the message: %#v", d.stamped)
		}
		if stamped.SessionID != "conv-b" {
			t.Fatalf("stamp = %q, want conv-b", stamped.SessionID)
		}
		if _, dropped := consumeSessionScopedUIMsg(stamped, "conv-a"); dropped {
			t.Fatal("a message stamped for conv-b was consumed while conv-a was on screen")
		}
		inner, ok := consumeSessionScopedUIMsg(stamped, "conv-b")
		if !ok {
			t.Fatal("a message for the conversation on screen was dropped")
		}
		if started, isStart := inner.(RunStartedMsg); !isStart || started.RunID != "run-b" {
			t.Fatalf("consumed %#v, want the stamped message", inner)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the scoped notification never reached the sink")
	}
}

// ---- end plan 522 B1/B2 ----

func TestPerSessionResumeLockCancelHasNoSideEffects(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db, Owner: "tui-test"}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	require.NoError(t, err)
	rn, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell", ToolInputJSON: `{"command":"go test ./..."}`,
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell"},
		})},
	}))

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cs.Env.Foreground = session.NewLocker()
	cs.setPendingApproval(&chatApprovalResume{
		ActionID: act.ID, RunID: rn.ID, SessionID: "s1", ToolName: "shell",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell"},
		})},
	})

	// Another execution holds s1's foreground slot: the async resume spawned by
	// the decision must wait for it.
	unlock, err := cs.Env.Foreground.Lock(ctx, "s1")
	require.NoError(t, err)

	require.NoError(t, cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{Approved: true}))
	// Give the lifecycle-bound goroutine time to reach the lock wait.
	time.Sleep(100 * time.Millisecond)
	if p := cs.pendingApprovalForAction(act.ID); p == nil {
		t.Fatal("the waiting resume took the pending approval before it held the session's lock")
	}
	if _, ok := cs.tuiController().Get(rn.ID); ok {
		t.Fatal("the waiting resume claimed the run into the controller before the lock")
	}
	got, err := runs.GetRun(ctx, rn.ID)
	require.NoError(t, err)
	if got.Status != state.RunStatusWaitingAction {
		t.Fatalf("run status = %q while the resume waits for the lock, want %q", got.Status, state.RunStatusWaitingAction)
	}

	// Closing the session cancels the wait; the cancelled wait leaves nothing
	// behind even once the lock is released.
	cs.cancelSessionLifecycle()
	unlock()
	cs.tuiAsyncResumeWG.Wait()

	if p := cs.pendingApprovalForAction(act.ID); p == nil {
		t.Fatal("a cancelled lock wait consumed the pending approval")
	}
	if _, ok := cs.tuiController().Get(rn.ID); ok {
		t.Fatal("a cancelled lock wait claimed the run")
	}
	got, err = runs.GetRun(ctx, rn.ID)
	require.NoError(t, err)
	if got.Status != state.RunStatusWaitingAction {
		t.Fatalf("run status = %q after the cancelled wait, want %q", got.Status, state.RunStatusWaitingAction)
	}
}

// countingApprovalSink answers one approval and records every question it is
// asked, so a test can see a gate being re-asked while its decision is still
// in flight.
type countingApprovalSink struct {
	mu       sync.Mutex
	requests []turn.ToolApprovalRequest
}

func (s *countingApprovalSink) PromptToolApproval(_ context.Context, req turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if len(s.requests) > 1 {
		return turn.ToolApprovalDecision{}, errors.New("the answered gate was asked a second time")
	}
	return turn.ToolApprovalDecision{Approved: true}, nil
}

func (s *countingApprovalSink) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

// A switch-back re-ask runs outside any Foreground execution, so its answer
// resumes on a lifecycle-bound goroutine (plan 522 A2). The approval loop must
// let that resume consume the gate before it reads the gate again: re-reading
// while the resume still waits for the conversation's Foreground slot finds
// the gate just answered still pending and asks the same question a second
// time, leaving a stale overlay over the composer (plan 522 B3).
func TestSwitchBackParkedApprovalAsksOnceWhileItsResumeWaitsForForeground(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db, Owner: "tui-test"}
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	rn, err := runs.CreateRun(ctx, "s1", "run a gated command")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "echo gated"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"echo gated"}`,
	}))

	cs := sessionEnv{
		Home: home, ActionSvc: actions, RunSvc: runs,
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	settleAsyncResumesOnCleanup(t, cs)
	cs.Env.Foreground = session.NewLocker()
	cs.SetViewingSession("s1")
	cs.setPendingApproval(&chatApprovalResume{
		ActionID: act.ID, RunID: rn.ID, SessionID: "s1", ToolName: "shell",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"echo gated"}`},
		})},
	})
	sink := &countingApprovalSink{}
	cs.SetToolApprovalSink(sink)

	// Another execution holds s1's Foreground slot: the resume the answer
	// dispatches waits there, which is what leaves the answered gate
	// momentarily still pending while the loop decides whether to ask again.
	unlock, err := cs.Env.Foreground.Lock(ctx, "s1")
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cs.resumeParkedApproval(ctx, "s1")
	}()
	deadline := time.Now().Add(5 * time.Second)
	for sink.asked() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the conversation's parked gate was never re-asked on the screen")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The decision is taken and its resume is waiting on the Foreground slot.
	// The loop must wait with it instead of re-reading the still-pending gate.
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, 1, sink.asked(), "the answered gate was asked again while its resume waited for Foreground")
	select {
	case <-done:
		t.Fatal("the switch-back approval loop returned while its resume was still waiting for Foreground")
	default:
	}

	unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the switch-back approval loop never finished after its resume could run")
	}
	require.Equal(t, 1, sink.asked(), "the resume must consume the gate so the loop ends without a second question")
	got, err := actions.Get(ctx, act.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionApproved, got.Status)
}

// An image pasted at the start of the composer makes the line a plain message,
// not a slash command. The composer's first token is the image chip, so the
// idle loop classifies the line as text and sends it as a turn. Building the
// submission strips the chip and trims, leaving text that begins with "/" even
// though the user never typed a leading command; the surface must not re-read
// that trimmed text as a command. The attachment is what marks the line as the
// plain message it was: a real command typed in front of an image is expanded
// upstream before dispatch, so a "/"-leading UserText that still carries an
// attachment can only be this image-first message.
func TestImageFirstLineWithSlashTextIsPlainTextNotCommand(t *testing.T) {
	model := &capturingLLM{text: "I see the screenshot."}
	s := newCharacterizationSession(t, model)
	sessionID := "img-first-slash"
	imgPath := newTestPNG(t)

	err := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		Channel:   "tui",
		// The chip-stripped, trimmed text of a draft that began "[Image #1] /permissions".
		UserText: "/permissions",
		Attachments: []turn.InputAttachment{
			{Path: imgPath, Label: "probe.png", MIMEType: "image/png"},
		},
		// What runTurnWithDispatch computes from the image-first draft: the
		// composer classified the line as a plain message, so the surface must
		// not re-read its chip-stripped text as a command.
		LeadingImageChip: true,
	})
	require.NoError(t, err)

	// The plain turn reached the model: the words the user typed plus the image.
	received := model.lastReceived()
	var userMsg *llm.Message
	for i := range received {
		if received[i].Role == llm.RoleUser {
			userMsg = &received[i]
			break
		}
	}
	require.NotNil(t, userMsg, "the image-first message must run as a turn, not a slash command")
	var sawText, sawImage bool
	for _, part := range userMsg.Parts {
		switch part.Type {
		case llm.ContentTypeText:
			if part.Text == "/permissions" {
				sawText = true
			}
		case llm.ContentTypeImageBase64:
			sawImage = true
		}
	}
	require.True(t, sawText, "model must receive the user's words verbatim, got %+v", userMsg.Parts)
	require.True(t, sawImage, "model must receive the screenshot, got %+v", userMsg.Parts)

	// The transcript stores the plain message, display marker appended.
	rows := captureCharacterization(t, s, sessionID).Messages
	require.NotEmpty(t, rows)
	require.Equal(t, "user", rows[0].Role)
	require.Equal(t, "/permissions\n[Image #1]", rows[0].Content)
	require.Contains(t, rows[0].PartsJSON, "file_reference")
}

func TestCompleteSurfaceToolApprovalDecisionAppliesPermissionUpdate(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}

	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		Runner:    runner,
	}.session()
	decision := turn.ToolApprovalDecision{
		Approved: true,
		Update: &safety.PermissionUpdate{
			Type:        safety.UpdateAddRules,
			Destination: safety.DestinationSession,
			Behavior:    safety.BehaviorAllow,
			Rules: []safety.PermissionRuleValue{{
				ToolName:      "Bash",
				CommandPrefix: []string{"go", "test"},
				BypassSandbox: true,
			}},
		},
	}
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, decision); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision error: %v", err)
	}

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionApproved {
		t.Fatalf("expected approved action, got %s", got.Status)
	}
	if d := runner.EvaluatePermissionForSession("s1", "Bash", "go test ./..."); d.Behavior != safety.BehaviorAllow || d.Matched == nil || !d.BypassSandbox {
		t.Fatalf("expected current session to trust the approved command with sandbox bypass, got %+v", d)
	}
	if d := runner.EvaluatePermissionForSession("other-session", "Bash", "go test ./..."); d.Matched != nil {
		t.Fatalf("session command memory leaked to another session: %+v", d)
	}
	if d := runner.EvaluatePermissionForSession("s1", "Bash", "npm run test"); d.Matched != nil {
		t.Fatalf("approval widened to a different command: %+v", d)
	}
	if d := runner.EvaluatePermissionForSession("s1", "Bash", "git status"); d.Matched != nil {
		t.Fatalf("unrelated command unexpectedly matched the session rule: %+v", d)
	}

	// Command memory stays in memory for this session: local settings are an
	// agent-writable file and never hold a sandbox-widening command rule.
	if _, err := os.Stat(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no local settings file for command memory, err=%v", err)
	}
}

func TestAttachRunWaitForRequiresActionPersistsWait(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "sid", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("review request")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")},
			llm.ToolCall{
				ID:       "call-1",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
			},
			llm.ToolCall{
				ID:       "call-2",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git diff --stat"}`},
			},
		),
	}
	rae := &tool.RequiresActionError{
		ActionID:              "act-1",
		ToolName:              "shell",
		ToolInput:             map[string]any{"command": "git status --porcelain=v1 -b"},
		OriginatingToolCallID: "call-1",
		SessionSnapshot:       snapshot,
	}

	// The wait references a real action row, as the foreign key requires.
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','sid','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	cs.attachRunWaitForRequiresAction(run.ID, "sid", "tui", "review request", rae, time.Now())
	// The slot is per conversation now, so the approval is asked of the
	// conversation that raised it (plan 469).
	p := cs.pendingApprovalFor("sid")
	if p == nil {
		t.Fatal("expected pending approval")
	}
	if p.ToolStepID != "call-1" {
		t.Fatalf("pending tool step ID = %q, want explicit originating call-1", p.ToolStepID)
	}
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w == nil || w.ActionID != "act-1" || w.ToolName != "shell" {
		t.Fatalf("wait = %+v, want act-1/shell", w)
	}
	if len(w.SessionSnapshot) != len(snapshot) || w.SessionSnapshot[1].TextContent() != "checking status" {
		t.Fatalf("expected wait snapshot persisted, got %+v", w.SessionSnapshot)
	}
}

// TestRequiresActionErrorFromOutcomeCarriesApprovalFields guards a regression
// where the approval overlay showed "Command: null" and offered only the
// cancel option for every gate reached through Core.Submit (originally
// reported from a subagent's own alt-screen view, but the bug was not
// subagent-specific: the reconstruction below runs for every approval gate
// the interactive TUI hits). Submit reports a gate as a TurnOutcome with two
// separate pieces - Resume (bare execution state) and Approval (the
// surface-facing request, carrying the real tool input JSON, AgentID and
// SubagentType) - and rebuilding the error from Resume alone drops the
// latter. json.Marshal(nil) succeeds and returns the literal text "null"
// rather than erroring, so the dropped ToolInput silently became the string
// "null" instead of failing loudly.
func TestRequiresActionErrorFromOutcomeCarriesApprovalFields(t *testing.T) {
	outcome := turn.TurnOutcome{
		RunID:  "run-1",
		Status: turn.TurnWaitingApproval,
		Resume: &turn.ApprovalResumeState{
			ActionID: "act-1",
			ToolName: "shell",
		},
		Approval: &turn.ToolApprovalRequest{
			ActionKind:    "shell",
			ToolInputJSON: `{"command":"echo hi"}`,
			AgentID:       "agent-42",
			SubagentType:  "reviewer",
		},
	}
	rae := requiresActionErrorFromOutcome(outcome)
	if rae == nil {
		t.Fatal("expected a non-nil RequiresActionError")
	}
	if rae.AgentID != "agent-42" || rae.SubagentType != "reviewer" || rae.ActionKind != "shell" {
		t.Fatalf("rae = %+v, want AgentID/SubagentType/ActionKind carried from outcome.Approval", rae)
	}
	if rae.RunID != "run-1" {
		t.Fatalf("rae.RunID = %q, want the top-level outcome.RunID when Approval carries no RunID of its own", rae.RunID)
	}
	b, err := json.Marshal(rae.ToolInput)
	if err != nil {
		t.Fatalf("json.Marshal(rae.ToolInput) error: %v", err)
	}
	if got := string(b); got != `{"command":"echo hi"}` {
		t.Fatalf("marshaled tool input = %q, want the original command JSON (not \"null\")", got)
	}
}

// A gate raised inside a subagent's own tool call is tagged by run.Run with
// that subagent's own run ID (tagRAEWithRunID only fills an empty field, and
// the subagent's inner run.Run call fills it first), which
// process.run_executor's waitingError carries into Approval.RunID. The
// reconstructed error must prefer that over the top-level outcome.RunID, or
// resumeAgentContext has no way to find its way back to the subagent's live
// registry entry and its WorkerSessionID (see
// TestResumeContextForSubagentApprovalUsesTheSubagentsWorkerSession).
func TestRequiresActionErrorFromOutcomePrefersTheSubagentsOwnRunID(t *testing.T) {
	outcome := turn.TurnOutcome{
		RunID:  "top-level-run",
		Status: turn.TurnWaitingApproval,
		Resume: &turn.ApprovalResumeState{
			ActionID: "act-1",
			ToolName: "write_file",
		},
		Approval: &turn.ToolApprovalRequest{
			RunID:        "subagent-run-1",
			ActionKind:   "write_file",
			AgentID:      "agent-42",
			SubagentType: "general-purpose",
		},
	}
	rae := requiresActionErrorFromOutcome(outcome)
	if rae == nil {
		t.Fatal("expected a non-nil RequiresActionError")
	}
	if rae.RunID != "subagent-run-1" {
		t.Fatalf("rae.RunID = %q, want the subagent's own run ID from outcome.Approval.RunID, not the top-level run", rae.RunID)
	}
}

func TestTakePendingApprovalForActionRestoresRunWaitFallback(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	wantSnapshot := []llm.Message{
		llm.UserMessage(llm.Text("review request")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")}, llm.ToolCall{
			ID:       "call-1",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
		}),
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:           run.ID,
		ActionID:        "act-1",
		ToolName:        "shell",
		ToolInputJSON:   `{"command":"git status --porcelain=v1 -b"}`,
		SessionSnapshot: wantSnapshot,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected fallback pending approval")
	}
	if p.ActionID != "act-1" || p.RunID != run.ID || p.SessionID != "s1" {
		t.Fatalf("unexpected pending approval: %+v", p)
	}
	if len(p.SessionSnapshot) != len(wantSnapshot) || p.SessionSnapshot[1].TextContent() != "checking status" {
		t.Fatalf("expected fallback snapshot, got %+v", p.SessionSnapshot)
	}
}

// A gate raised inside a subagent must resume under that subagent's own
// WorkerSessionID even when the process restarted between the gate firing
// and the user approving it: the in-memory agent.Registry is gone, so this
// exercises the durable path — SubagentRunID persisted into state.Wait's
// source metadata, and agent.GetMerged recovering the WorkerSessionID from
// the on-disk subagent-history ledger startSubagent writes at spawn time
// (long before the subagent could reach an approval gate).
func TestTakePendingApprovalForActionRestoresSubagentSessionAcrossRestart(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "investigate model selector")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	subagentRun, err := runs.CreateSubagentRun(ctx, run.ID, "s1", "investigate")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-1",
		ToolName:      "write_file",
		ToolInputJSON: `{}`,
		AgentID:       "agent-42",
		SubagentType:  "general-purpose",
		SubagentRunID: subagentRun.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	// Simulates what startSubagent already wrote to the durable ledger when
	// this subagent spawned, well before it could reach an approval gate.
	// Deliberately NOT registered in agent.RegistryFor's in-memory index,
	// standing in for a process restart wiping it.
	if err := agent.AppendHistory(cs.stateRoot(), agent.HistoryEntry{
		RunID:           subagentRun.ID,
		WorkerSessionID: "main:s1:agent-1:worker-1",
		Status:          agent.StatusRunning,
	}); err != nil {
		t.Fatalf("AppendHistory error: %v", err)
	}

	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected fallback pending approval")
	}
	if p.SubagentRunID != subagentRun.ID {
		t.Fatalf("p.SubagentRunID = %q, want it restored from the persisted wait", p.SubagentRunID)
	}
	if got := cs.resumeSessionID(p); got != "main:s1:agent-1:worker-1" {
		t.Fatalf("resumeSessionID = %q, want the subagent's own worker session recovered from the durable ledger", got)
	}
}

func TestTakePendingApprovalRestoresClearedContext(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actions := newTestActions(t, db)
	// The action has to name the conversation whose plan file the fixture
	// wrote, and that conversation needs a session row for the action's
	// foreign key.
	if err := state.NewSessionStore(actions.DB, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	act, err := actions.CreatePending(ctx, "session-1", "exit_plan_mode", map[string]any{"session_id": "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = actions.ApproveWithAnswer(ctx, act.ID, "", `{"clear_context":true}`); err != nil {
		t.Fatal(err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	rn, err := runs.CreateRun(ctx, "s1", "exit plan")
	if err != nil {
		t.Fatal(err)
	}
	if err = runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "exit_plan_mode"}); err != nil {
		t.Fatal(err)
	}
	p := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).takePendingApprovalForAction(act.ID)
	if p == nil || !p.ClearedContext {
		t.Fatalf("pending approval=%+v", p)
	}
}

func TestTakePendingApprovalForActionPrefersExactPendingSnapshotOverLaterRunWait(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-1",
		ToolName:      "shell",
		ToolInputJSON: `{"command":"git status --short"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction act-1 error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-2','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-2",
		ToolName:      "shell",
		ToolInputJSON: `{"command":"git diff --stat"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction act-2 error: %v", err)
	}

	wantSnapshot := []llm.Message{llm.AssistantMessage([]llm.ContentPart{llm.Text("snapshot for act-1")})}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        "act-1",
		RunID:           run.ID,
		SessionID:       "s1",
		Channel:         "tui",
		Input:           "review request",
		SessionSnapshot: wantSnapshot,
	})

	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected pending approval")
	}
	if p.ActionID != "act-1" || p.RunID != run.ID || p.SessionID != "s1" {
		t.Fatalf("unexpected pending approval identity: %+v", p)
	}
	if len(p.SessionSnapshot) != len(wantSnapshot) || p.SessionSnapshot[0].TextContent() != "snapshot for act-1" {
		t.Fatalf("expected exact pending snapshot to survive, got %+v", p.SessionSnapshot)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesSandboxDenialReason(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "sandbox retry")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "go test ./...", "justification": "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?",
		"sandbox_denial_reason": "listen tcp 127.0.0.1:0: bind: operation not permitted",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"go test ./...","justification":"This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?","sandbox_denial_reason":"listen tcp 127.0.0.1:0: bind: operation not permitted"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	req, err := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	want := "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?"
	if req == nil || req.Reason != want {
		t.Fatalf("approval reason = %#v, want %q", req, want)
	}
	if req.Description != "" {
		t.Fatalf("sandbox retry must not masquerade as a command description: %#v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesShellSuggestions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "npm run build"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"npm run build"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "Bash" {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.PermissionInput != "npm run build" {
		t.Fatalf("unexpected permission input: %+v", req)
	}
	if req.ExactRuleContent != "npm run build" {
		t.Fatalf("unexpected exact rule: %+v", req)
	}
	if req.PrefixRuleContent != "npm run build:*" {
		t.Fatalf("unexpected prefix rule: %+v", req)
	}
	if len(req.DestinationOptions) != 1 || req.DestinationOptions[0] != safety.DestinationOperatorRules || req.SuggestedDestination != safety.DestinationOperatorRules {
		t.Fatalf("unexpected destination metadata: %+v", req)
	}
}

// The command shape the model emits most often — two clauses that each need
// approval — derives no prefix. Its prompt still has to offer a way to remember
// it, or the same approval is asked for on every call.
func TestBuildSurfaceToolApprovalRequestOffersExactCommandForCompoundCommands(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	command := "gofmt -w internal/a.go && go mod tidy"
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"gofmt -w internal/a.go && go mod tidy"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	req, err := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil || req == nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v (req %v)", err, req)
	}
	if req.PrefixRuleContent != "" || req.ExactRuleContent != command {
		t.Fatalf("unexpected rule suggestions: %+v", req)
	}
	if len(req.AvailableDecisions) != 3 ||
		req.AvailableDecisions[1].Decision != safety.DecisionAcceptAndRemember {
		t.Fatalf("available decisions = %#v", req.AvailableDecisions)
	}
	if req.SuggestedDestination != safety.DestinationOperatorRules || len(req.DestinationOptions) != 1 || req.DestinationOptions[0] != safety.DestinationOperatorRules {
		t.Fatalf("unexpected destination metadata: %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestUsesFullPrivilegedCommandSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "sudo ls"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"sudo ls"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PrefixRuleContent != "sudo ls:*" {
		t.Fatalf("expected full privileged command amendment, got %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesMCPSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	toolName := "mcp__code_review_graph__get_minimal_context_tool"
	act, err := actions.CreatePending(ctx, "s1", toolName, map[string]any{"repo_root": "/tmp/repo"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      toolName,
		ToolInputJSON: `{"repo_root":"/tmp/repo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != toolName {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.ExactRuleContent != "*" || req.PrefixRuleContent != "" {
		t.Fatalf("unexpected mcp rule suggestion: %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesRequestPermissionsSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	// The requested path is absolute in the host's own spelling: the
	// normalization keeps what it is given and a volume-less "/tmp/external"
	// is not absolute on Windows.
	external := "/tmp/external"
	if runtime.GOOS == "windows" {
		external = `C:\external`
	}
	payload := map[string]any{"request_permissions": true, "permissions": map[string]any{"file_system": map[string]any{"read": []string{external}}}}
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", payload)
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "request_permissions",
		ToolInputJSON: fmt.Sprintf(`{"request_permissions":true,"permissions":{"file_system":{"read":[%q]}}}`, external),
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "request_permissions" || req.PermissionInput != "request_permissions" {
		t.Fatalf("unexpected permission suggestion: %+v", req)
	}
	if req.RequestedPermissions == nil || req.RequestedPermissions.Scope != safety.GrantScopeTurn || len(req.RequestedPermissions.Permissions.FileSystem.Entries) != 1 {
		t.Fatalf("missing normalized request permissions: %+v", req.RequestedPermissions)
	}
	if req.RequestedPermissions.Permissions.FileSystem.Entries[0].Path.Path != external {
		t.Fatalf("unexpected requested path: %+v", req.RequestedPermissions)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesGenericToolExactSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "custom_tool", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "custom_tool",
		ToolInputJSON: `{}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "custom_tool" {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.PermissionInput != "custom_tool" {
		t.Fatalf("unexpected permission input: %+v", req)
	}
	if req.ExactRuleContent != "custom_tool" {
		t.Fatalf("unexpected exact rule: %+v", req)
	}
	if req.PrefixRuleContent != "" {
		t.Fatalf("generic tool should not suggest wildcard prefix: %+v", req)
	}
}

func TestSurfaceApprovalSinkAllowPrefixBuildsUpdateAndAppliesIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	runRow, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, runRow.ID, state.Wait{
		RunID:         runRow.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		RunSvc:    runs,
		Runner:    runner,
	}.session()
	settleAsyncResumesOnCleanup(t, cs)
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if len(req.AvailableDecisions) != 3 || req.AvailableDecisions[1].Decision != safety.DecisionAcceptWithExecPolicyAmendment ||
		!slices.Equal(req.AvailableDecisions[1].ExecPolicyAmendment, []string{"go", "test"}) {
		t.Fatalf("surface did not receive the service-proposed decisions: %#v", req.AvailableDecisions)
	}

	// The surface builds the command-memory decision itself; go through that
	// production path rather than a parallel one, so this test fails if the
	// approval a user grants stops producing the rule it promises.
	decision, err := buildRuleDecisionToDestination(*req, safety.DestinationOperatorRules)
	if err != nil {
		t.Fatalf("buildRuleDecisionToDestination error: %v", err)
	}
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected structured approval with update, got %+v", decision)
	}
	if decision.Update.Type != safety.UpdateAddRules ||
		decision.Update.Destination != safety.DestinationOperatorRules ||
		decision.Update.Behavior != safety.BehaviorAllow {
		t.Fatalf("unexpected permission update: %+v", decision.Update)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].ToolName != "Bash" ||
		decision.Update.Rules[0].RuleContent != "" ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test"}) {
		t.Fatalf("unexpected update rules: %+v", decision.Update.Rules)
	}
	if err := cs.completeSurfaceToolApprovalDecision(ctx, req.ActionID, turn.ToolApprovalDecision{
		Approved: decision.Approved,
		Update:   decision.Update,
	}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision error: %v", err)
	}
	if d := runner.EvaluatePermissionForSession("s1", "Bash", "go test ./..."); d.Behavior != safety.BehaviorAllow || d.Matched == nil || !d.BypassSandbox {
		t.Fatalf("expected approved command to be trusted with sandbox bypass, got %+v", d)
	}
	if d := runner.EvaluatePermissionForSession("s2", "Bash", "go test ./..."); d.Behavior != safety.BehaviorAllow || !d.BypassSandbox {
		t.Fatalf("expected persisted command rule to cover another conversation too, got %+v", d)
	}
	if d := runner.EvaluatePermissionForSession("s1", "Bash", "npm run test"); d.Matched != nil {
		t.Fatalf("approval widened to a different command: %+v", d)
	}
}

func TestCompleteSurfaceToolApprovalDecisionDeniedContinuesRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{Denied: true}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision deny error: %v", err)
	}
	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionDenied {
		t.Fatalf("expected denied after deny, got %s", got.Status)
	}
	if got.Error != "" {
		t.Fatalf("deny should not record cancel reason: %+v", got)
	}
	requireRunStatus(t, runs, run.ID, state.RunStatusRunning)
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w == nil || w.ActionID != act.ID {
		t.Fatalf("deny must retain the durable wait until continuation reaches a terminal state: %+v", w)
	}
}

func TestCompleteSurfaceToolApprovalDecisionCancelAbortsRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	var controllerCancelled atomic.Bool
	cs.tuiTrack(run.ID, "s1", func() { controllerCancelled.Store(true) })
	if !cs.tuiController().WaitApproval(run.ID) {
		t.Fatal("expected primary controller state to enter approval wait")
	}
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: run.ID, SessionID: "s1"})
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{Cancelled: true}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision cancel error: %v", err)
	}
	if !controllerCancelled.Load() {
		t.Fatal("expected primary controller cancellation callback")
	}
	if _, ok := cs.tuiController().Get(run.ID); ok {
		t.Fatal("primary approval cancellation must remove the controller entry")
	}
	if cs.tuiTurnInputRuntimeFor("s1") != nil {
		t.Fatal("primary approval cancellation must retire the turn input runtime")
	}
	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionCancelled {
		t.Fatalf("expected cancelled after cancel, got %s", got.Status)
	}
	if got.Error != "cancelled" {
		t.Fatalf("expected cancel reason, got %+v", got)
	}
	rn, err := runs.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.Status != state.RunStatusCancelled {
		t.Fatalf("cancel should abort the run, got status %s", rn.Status)
	}
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w != nil {
		t.Fatalf("cancel should clear waiting action: %+v", w)
	}
	eventPage, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 20)
	if err != nil {
		t.Fatalf("ListSessionEvents error: %v", err)
	}
	foundCanonicalCancelled := false
	for _, evt := range eventPage.Events {
		if evt.RunID == run.ID && evt.Type == event.RunEventTurnCancelled {
			foundCanonicalCancelled = true
		}
	}
	if !foundCanonicalCancelled {
		t.Fatalf("cancel should publish a canonical turn_cancelled event, got %+v", eventPage.Events)
	}
}

// A cancelled approval gate is where the parked run ends, so it owes the
// closing "Worked for …" line: the dispatch that parked the run suppressed its
// own RunEnded for the resume that now never happens, which left the cancelled
// card as the transcript's last word and the run open in the usage tracker.
func TestApprovalCancelEndsTheParkedRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	rn, err := runs.CreateRun(ctx, "s1", "pending question")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", map[string]any{"session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "user_interaction"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	ended := make(chan RunEndedMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})
	cs.tuiTrack(rn.ID, "s1", func() {})
	if !cs.tuiController().WaitApproval(rn.ID) {
		t.Fatal("expected the controller to enter approval wait")
	}
	startedAt := time.Now().Add(-4 * time.Second)
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: rn.ID, SessionID: "s1", TurnStartedAt: startedAt})

	if !cs.abortPendingApproval("s1", act.ID) {
		t.Fatal("expected the cancellation to be handled")
	}
	msg := requireUIMessage(t, ended)
	if msg.RunID != rn.ID {
		t.Fatalf("run ended for the wrong run: %q want %q", msg.RunID, rn.ID)
	}
	if msg.WorkedDuration < 4*time.Second {
		t.Fatalf("worked duration should span the parked turn, got %s", msg.WorkedDuration)
	}
}

// Approval recovery replays a decision an earlier process committed: there is
// no pending state and no controller entry, so no turn of this session is being
// closed and no closing line is owed.
func TestApprovalCancelRecoveryEndsNoRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	rn, err := runs.CreateRun(ctx, "s1", "pending question")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", map[string]any{"session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "user_interaction"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	ended := make(chan RunEndedMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})

	cs.abortPendingApproval("s1", act.ID)
	select {
	case msg := <-ended:
		t.Fatalf("recovery must not close a run of this session: %+v", msg)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestSubagentApprovalCancelDoesNotCancelForegroundParent(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	parent, err := runs.CreateRun(ctx, "s1", "parent work")
	if err != nil {
		t.Fatalf("CreateRun parent error: %v", err)
	}
	child, err := runs.CreateSubagentRun(ctx, parent.ID, "s1", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	action, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "dangerous", "session_id": "s1", "agent_id": "agent-child", "subagent_type": "explore",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parent.ID, state.Wait{
		RunID: parent.ID, ActionID: action.ID, ToolName: "shell", AgentID: "agent-child", SubagentType: "explore", SubagentRunID: child.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	var parentCancelled, childCancelled atomic.Bool
	ctl := cs.tuiController()
	parentRT := cs.ensureTUITurnInputRuntime("s1")
	parentRT.Enqueue(run.TurnInputModeFollowUp, []llm.ContentPart{llm.Text("keep parent input")})
	ctl.TrackRuntime(parent.ID, "s1", func() { parentCancelled.Store(true) }, parentRT)
	ctl.Track(child.ID, "s1", func() { childCancelled.Store(true) })
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("expected child controller state to enter approval wait")
	}
	cs.setPendingApproval(&chatApprovalResume{
		ActionID: action.ID, RunID: parent.ID, SubagentRunID: child.ID, SessionID: "s1", AgentID: "agent-child", SubagentType: "explore",
	})

	if !cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected subagent approval cancellation to be handled")
	}
	if !childCancelled.Load() {
		t.Fatal("expected the child run to be cancelled")
	}
	if parentCancelled.Load() {
		t.Fatal("subagent approval cancellation must not cancel the foreground parent")
	}
	if parentState, ok := ctl.Get(parent.ID); !ok || parentState.Phase() != run.Running {
		t.Fatalf("foreground parent should remain running, state=%+v ok=%t", parentState, ok)
	}
	if _, ok := ctl.Get(child.ID); ok {
		t.Fatal("subagent approval cancellation must remove the child controller entry")
	}
	if cs.tuiTurnInputRuntimeFor("s1") != parentRT {
		t.Fatal("subagent approval cancellation must preserve the parent turn input runtime")
	}
	queued := parentRT.Snapshot()
	if len(queued) != 1 || queued[0].Mode != run.TurnInputModeFollowUp || llm.TextContent(queued[0].Parts...) != "keep parent input" {
		t.Fatalf("parent queued input changed after child cancellation: %#v", queued)
	}
}

// codingDeliverableSession is one coding project's conversation with the
// deliverable engine wired the way the process wires it: the turn service reads
// its scope, its write ledger and its artifacts from the same stores.
type codingDeliverableSession struct {
	cs       *ChatSession
	sessions *state.SessionStore
	runs     *state.RunStore
	actions  *state.ActionService
	root     string
}

func newCodingDeliverableSession(t *testing.T) *codingDeliverableSession {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	projects := state.NewProjectStore(db, "main")
	project, err := projects.Create(ctx, state.CreateProjectInput{
		Name: "demo", Root: root, ProjectType: state.ProjectTypeCoding,
	})
	if err != nil {
		t.Fatalf("Create project error: %v", err)
	}
	sessions := state.NewSessionStore(db, "main")
	if err := sessions.EnsureAt(ctx, "s1", "s1", state.SessionBirth{ProjectID: project.ID}); err != nil {
		t.Fatalf("EnsureAt error: %v", err)
	}
	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs, SessStore: sessions}.session()
	cs.Core = turn.New(
		turn.WithSessionStore(sessions),
		turn.WithRunEventStore(runs),
		turn.WithBatchTasks(nil, sessions, nil),
		turn.WithSessionSource("tui-test"),
	)
	return &codingDeliverableSession{cs: cs, sessions: sessions, runs: runs, actions: actions, root: root}
}

// writeTracked writes one file into the project and records the write in the
// conversation's ledger, the way a file tool does.
func (e *codingDeliverableSession) writeTracked(t *testing.T, runID, rel string) string {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("written by the turn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: "s1", RunID: runID, Path: path,
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

// turnCancelledArtifacts reads back the delivered files the run's
// turn_cancelled frame carries.
func (e *codingDeliverableSession) turnCancelledArtifacts(t *testing.T, runID string) event.RunArtifacts {
	t.Helper()
	return e.frameArtifacts(t, runID, event.RunEventTurnCancelled)
}

func (e *codingDeliverableSession) frameArtifacts(t *testing.T, runID, eventType string) event.RunArtifacts {
	t.Helper()
	records, err := e.runs.ListRunEventsOfTypes(context.Background(), runID, eventType)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatalf("run %s has no %s frame", runID, eventType)
	}
	// The terminal payloads embed RunArtifacts, so the files ride the frame at
	// the top level.
	var payload struct {
		Artifacts []event.Artifact `json:"artifacts"`
	}
	if err := json.Unmarshal(records[len(records)-1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return event.RunArtifacts{Artifacts: payload.Artifacts}
}

func (e *codingDeliverableSession) runArtifacts(t *testing.T, runID string) []state.Artifact {
	t.Helper()
	rows, err := e.sessions.ListArtifactsForRun(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// deliveredRelPaths names the files a frame lists.
func deliveredRelPaths(artifacts event.RunArtifacts) []string {
	out := make([]string, 0, len(artifacts.Artifacts))
	for _, a := range artifacts.Artifacts {
		out = append(out, a.RelPath)
	}
	return out
}

// TestAbortPendingApprovalSettlesWrittenFilesButDeliversNothing pins the
// parked-cancel close: the gated run will never reach a turn end, so the
// surface settles its deliverables into the record — the artifact rows and the
// turn_cancelled event still carry the file the turn wrote. The cancel itself
// delivers nothing (owner 2026-11-23): the run-end that closes the turn says
// the run did not finish its work and carries no rows to draw.
func TestAbortPendingApprovalSettlesWrittenFilesButDeliversNothing(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	run, err := env.runs.CreateRun(ctx, "s1", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	env.writeTracked(t, run.ID, ".worktrees/demo/src/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test", "session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, run.ID, state.Wait{RunID: run.ID, ActionID: action.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	ended := make(chan RunEndedMsg, 4)
	env.cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})
	env.cs.tuiTrack(run.ID, "s1", func() {})
	if !env.cs.tuiController().WaitApproval(run.ID) {
		t.Fatal("expected the controller to enter approval wait")
	}
	env.cs.setPendingApproval(&chatApprovalResume{ActionID: action.ID, RunID: run.ID, SessionID: "s1"})

	if !env.cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected the cancellation to be handled")
	}
	rows := env.runArtifacts(t, run.ID)
	if len(rows) != 1 || rows[0].Origin != state.ArtifactOriginFallback || rows[0].RelPath != ".worktrees/demo/src/a.go" {
		t.Fatalf("artifacts = %+v, want the parked turn's write as a fallback row", rows)
	}
	if got := deliveredRelPaths(env.turnCancelledArtifacts(t, run.ID)); len(got) != 1 || got[0] != ".worktrees/demo/src/a.go" {
		t.Fatalf("turn_cancelled frame lists %v, want the parked turn's write", got)
	}
	msg := requireUIMessage(t, ended)
	if msg.EndedNormally {
		t.Fatal("a cancelled gate ended the run normally")
	}
	if got := deliveredRelPaths(msg.RunArtifacts); len(got) != 0 {
		t.Fatalf("run-ended frame lists %v, want no delivery from a cancelled turn", got)
	}
}

// TestSubagentApprovalCancelRegistersNoDeliverables pins the guard: a
// subagent's gate belongs to a child inside the still-running parent turn, so
// cancelling it settles nothing. The parent's own turn end still delivers the
// writes — a mid-write snapshot registered here would duplicate them.
func TestSubagentApprovalCancelRegistersNoDeliverables(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	parent, err := env.runs.CreateRun(ctx, "s1", "parent work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	child, err := env.runs.CreateSubagentRun(ctx, parent.ID, "s1", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	env.writeTracked(t, parent.ID, "src/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "dangerous", "session_id": "s1", "agent_id": "agent-child", "subagent_type": "explore",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, parent.ID, state.Wait{
		RunID: parent.ID, ActionID: action.ID, ToolName: "shell",
		AgentID: "agent-child", SubagentType: "explore", SubagentRunID: child.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	env.cs.tuiTrack(parent.ID, "s1", func() {})
	ctl := env.cs.tuiController()
	ctl.Track(child.ID, "s1", func() {})
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("expected child controller state to enter approval wait")
	}
	env.cs.setPendingApproval(&chatApprovalResume{
		ActionID: action.ID, RunID: parent.ID, SubagentRunID: child.ID, SessionID: "s1",
		AgentID: "agent-child", SubagentType: "explore",
	})

	if !env.cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected subagent approval cancellation to be handled")
	}
	if rows := env.runArtifacts(t, parent.ID); len(rows) != 0 {
		t.Fatalf("parent run holds %+v, want no settled rows from a child's gate", rows)
	}
	// The parent's own turn end still delivers the write, once, under its run.
	env.cs.Core.CollectRunDeliverables(ctx, "s1", parent.ID)
	rows := env.runArtifacts(t, parent.ID)
	if len(rows) != 1 || rows[0].RelPath != "src/a.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("parent run artifacts = %+v, want the write settled by the parent", rows)
	}
}

// TestRecoveredExpiredApprovalDeliversWrittenFiles pins the fenced-run path: a
// process died holding an approval, the action expired, and the recovery ends
// the run itself — so it settles the deliverables before the error frame that
// lists them.
func TestRecoveredExpiredApprovalDeliversWrittenFiles(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	run, err := env.runs.CreateRun(ctx, "s1", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	env.writeTracked(t, run.ID, ".worktrees/demo/pkg/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go build", "session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, run.ID, state.Wait{RunID: run.ID, ActionID: action.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	if _, err := env.actions.ExpireIfPending(ctx, action.ID, "approval ttl expired"); err != nil {
		t.Fatalf("ExpireIfPending error: %v", err)
	}

	env.cs.recoverResolvedApprovalWaitsOnce("s1")

	rows := env.runArtifacts(t, run.ID)
	if len(rows) != 1 || rows[0].RelPath != ".worktrees/demo/pkg/a.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("artifacts = %+v, want the fenced run's write as a fallback row", rows)
	}
	if got := deliveredRelPaths(env.frameArtifacts(t, run.ID, event.RunEventTurnError)); len(got) != 1 || got[0] != ".worktrees/demo/pkg/a.go" {
		t.Fatalf("turn_error frame lists %v, want the fenced run's write", got)
	}
}

func TestCancelActiveRunReturnsFalseForAlreadyFinishingController(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	ctl.Track("run-1", "s1", func() {})
	if !ctl.Cancel("run-1", context.Canceled) {
		t.Fatal("expected initial controller cancellation")
	}
	if cs.CancelActiveRun() {
		t.Fatal("already-finishing controller entry must not report new cancellation work")
	}
}

func TestApproveCallbackDeniedContinuesRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cb := cs.ApproveCallback()
	if cb == nil {
		t.Fatal("expected approve callback")
	}
	cb(ApprovalSubmit{ActionID: act.ID, Approved: false})

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionDenied {
		t.Fatalf("expected denied after deny, got %s", got.Status)
	}
	requireRunStatus(t, runs, run.ID, state.RunStatusRunning)
}

func TestApproveCallbackCancelAbortsRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cb := cs.ApproveCallback()
	if cb == nil {
		t.Fatal("expected approve callback")
	}
	cb(ApprovalSubmit{ActionID: act.ID, Cancelled: true})

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionCancelled {
		t.Fatalf("expected cancelled after cancel, got %s", got.Status)
	}
	rn, err := runs.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.Status != state.RunStatusCancelled {
		t.Fatalf("cancel should abort the run, got status %s", rn.Status)
	}
}

func TestBuildSurfaceToolApprovalRequestExitPlanModePlanPath(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{
		"session_id": "s1",
		"action":     "exit",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "exit_plan_mode",
		ToolInputJSON: `{}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()

	// The per-agent state root is the active agent's workspace root (<home>/workspace
	// for the main agent), which is DIFFERENT from home itself.
	stateRoot := cs.stateRoot()
	if stateRoot == "" {
		t.Fatalf("expected non-empty state root")
	}
	if stateRoot == home {
		t.Fatalf("state root should differ from home for this test to be meaningful: stateRoot=%q home=%q", stateRoot, home)
	}

	// Write the plan at the location the plan-mode tools actually use, and
	// record it as this conversation's own: ownership, not the newest file in
	// the shared directory, is what approval resolves.
	wantPlan := "# Plan\n1. Do the thing\n2. Verify"
	wantPath := filepath.Join(state.PlanDir("", stateRoot), "001-do-the-thing.md")
	if err := os.MkdirAll(filepath.Dir(wantPath), 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	if err := os.WriteFile(wantPath, []byte(wantPlan+"\n"), 0o600); err != nil {
		t.Fatalf("write plan file: %v", err)
	}
	if err := state.RecordPlanOwnership(stateRoot, "s1", wantPath); err != nil {
		t.Fatalf("RecordPlanOwnership error: %v", err)
	}

	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}

	// PlanFilePath must point at the state-root-based path, not the home-based one.
	if req.PlanFilePath != wantPath {
		t.Fatalf("PlanFilePath=%q want %q (stateRoot-based)", req.PlanFilePath, wantPath)
	}
	homePath := filepath.Join(state.PlanDir("", home), filepath.Base(wantPath))
	if req.PlanFilePath == homePath {
		t.Fatalf("PlanFilePath should NOT be the home-based path %q (this is the bug: plan written under stateRoot but read under home)", homePath)
	}

	// The plan file at the resolved path must actually be readable - this is what
	// the approval overlay does to render "Here is the plan".
	got, rerr := os.ReadFile(req.PlanFilePath)
	if rerr != nil {
		t.Fatalf("plan file not readable at resolved PlanFilePath %q: %v", req.PlanFilePath, rerr)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(wantPlan) {
		t.Fatalf("plan content mismatch: got %q want %q", got, wantPlan)
	}
}

func TestComposerBudgetUsesNinetyPercentThreshold(t *testing.T) {
	b := state.CalculateTokenBudget(90_000, "model", llm.Hit{ContextWindow: 100_000, DefaultMaxTokens: 20_000})
	if b.AutoCompactThreshold != 90_000 || !b.ShouldAutoCompact {
		t.Fatalf("budget=%+v", b)
	}
}

func TestResetMemoriesRequiresStoreBeforeClearingFiles(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, memory.MemoryDirName, "MEMORY.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, []byte("keep"), 0o600))
	session := sessionEnv{Home: home}.session()
	err := session.ResetMemories(context.Background(), true)
	require.ErrorContains(t, err, "memory reset unavailable")
	body, readErr := os.ReadFile(marker)
	require.NoError(t, readErr)
	require.Equal(t, "keep", string(body))
}

// The rule-editing and mode subcommands were removed in favour of the preset
// picker, so anything but explain has to fall through to usage rather than
// quietly doing nothing.
func TestHandlePermissionsSlashRejectsRemovedSubcommands(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home:    home,
		Config:  appcfg.Root{},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	for _, args := range [][]string{
		{"mode", "never", "localSettings"},
		{"allow", "Bash", "go test ./...", "session"},
		{"deny", "Bash", "terraform apply", "projectSettings"},
		{"remove", "deny", "Bash", "terraform apply", "projectSettings"},
		{"audit"},
	} {
		reply, handled := s.HandlePermissionsSlash("s1", "cli", args)
		require.True(t, handled, args)
		require.Contains(t, reply, "/permissions explain <tool> [input]", args)
	}

	snap := s.runner().PermissionSnapshotForSession("s1")
	require.Equal(t, safety.ModeOnRequest, snap.Mode)
	require.Empty(t, snap.Rules[safety.SourceProjectSettings][safety.BehaviorDeny])
	require.Empty(t, snap.Rules[safety.SourceSession][safety.BehaviorAllow])
}

func mustPreset(t *testing.T, id string) safety.ApprovalPreset {
	t.Helper()
	preset, ok := safety.ApprovalPresetByID(id)
	require.True(t, ok, id)
	return preset
}

func TestApplyPermissionPresetSetsSandboxAndApproval(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home: home,
		Config: appcfg.Root{
			SandboxMode: appcfg.SandboxModeWorkspaceWrite,
			LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
				Provider: "openai", Model: "gpt-old",
				APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
			}),
		},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	reply, err := s.ApplyPermissionPreset("s1", safety.PresetFullAccess)
	require.NoError(t, err)
	require.Equal(t, "Full Access for this session: "+mustPreset(t, safety.PresetFullAccess).Description, reply)

	// Both halves belong to s1 alone: the live config every other
	// conversation runs under keeps the configured sandbox.
	require.Equal(t, appcfg.SandboxModeWorkspaceWrite, s.cfg().SandboxMode)
	snap := s.runner().PermissionSnapshotForSession("s1")
	require.Equal(t, safety.ModeNever, snap.Mode)
	require.Equal(t, safety.ModeNever, snap.ApprovalPolicy.Mode)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, safety.ConfigForSnapshot(s.cfg(), snap).SandboxMode)
	_, current := s.PermissionPresets("s1")
	require.Equal(t, safety.PresetFullAccess, current)
	for _, call := range []struct {
		tool  string
		input string
	}{
		{tool: "edit_file", input: "/outside/project.go"},
		{tool: "shell", input: "rm -rf /tmp/build-output"},
	} {
		decision := s.runner().EvaluatePermissionForSession("s1", call.tool, call.input)
		require.Equal(t, safety.BehaviorAllow, decision.Behavior, call)
		require.Equal(t, safety.ReasonYOLO, decision.Reason, call)
		require.True(t, decision.BypassSandbox, call)
	}

	// Another session keeps asking and keeps its sandbox: neither half is
	// applied process-wide.
	other := s.runner().PermissionSnapshotForSession("s2")
	require.Equal(t, safety.ModeOnRequest, other.Mode)
	require.Empty(t, other.SandboxMode)
	_, otherCurrent := s.PermissionPresets("s2")
	require.Equal(t, safety.PresetWorkspaceWrite, otherCurrent)
	decision := s.runner().EvaluatePermissionForSession("s2", "shell", "rm -rf /tmp/build-output")
	require.NotEqual(t, safety.ReasonYOLO, decision.Reason)
	require.False(t, decision.BypassSandbox)

	// Nothing was written to forebrain.yaml.
	_, statErr := os.Stat(filepath.Join(home, "forebrain.yaml"))
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestApplyPermissionPresetRejectsUnknownID(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	_, err := s.ApplyPermissionPreset("s1", "yolo")
	require.ErrorContains(t, err, "unknown preset")
}

// --yolo outranks every session's row, so a pick would be reported as made
// while nothing changed: it is refused, and nothing reaches the permission
// store.
func TestApplyPermissionPresetRefusedUnderYOLO(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	_, err := s.ApplyPermissionPreset("s1", safety.PresetWorkspaceWrite)
	require.ErrorIs(t, err, errYOLOPresetFixed)
	require.Empty(t, s.runner().PermissionSnapshotForSession("s1").SandboxMode)
}

// A preset is never written to forebrain.yaml, so a reload of that file must not
// be able to hand the session's sandbox back to whatever the file still says —
// nor may the preset leak into the config the file is reloaded as.
func TestApplyPermissionPresetSurvivesConfigApply(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"sandbox_mode: workspace-write\n", // the model table is state, not a file section
	), 0o600))

	s := sessionEnv{
		Home: home,
		Config: appcfg.Root{
			SandboxMode: appcfg.SandboxModeWorkspaceWrite,
			LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
				Provider: "openai", Model: "gpt-old",
				APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
			}),
		},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	sessionSandbox := func() appcfg.SandboxMode {
		return safety.ConfigForSnapshot(s.cfg(), s.runner().PermissionSnapshotForSession("s1")).SandboxMode
	}
	// The session picks the default preset. This launch project is undecided, so
	// the preset means read-only here — the trust narrowing applies to the
	// session's own pick exactly as it does to the configuration — which is
	// what makes the survival assertions below mean something: the file is
	// about to say full access instead.
	_, err := s.ApplyPermissionPreset("s1", safety.PresetWorkspaceWrite)
	require.NoError(t, err)
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.SandboxModeReadOnly, s.cfg().SandboxMode)
	require.Equal(t, appcfg.SandboxModeReadOnly, sessionSandbox())

	// The file changing under the session does not undo the choice either: an
	// edit made elsewhere reaches the session through the same reload.
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"approval_preset: full_access\n",
	), 0o600))
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.ApprovalPresetFullAccess, s.cfg().ApprovalPreset)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, s.cfg().SandboxMode)
	require.Equal(t, appcfg.SandboxModeReadOnly, sessionSandbox(), "the session's own pick outranks the file's full access")
	decision := s.runner().EvaluatePermissionForSession("s1", "shell", "rm -rf /tmp/build-output")
	require.NotEqual(t, safety.ReasonYOLO, decision.Reason, "the session's own preset outranks the file's full access")

	// Picking another preset is how the choice moves, and it moves both halves.
	_, err = s.ApplyPermissionPreset("s1", safety.PresetFullAccess)
	require.NoError(t, err)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())
	_, current := s.PermissionPresets("s1")
	require.Equal(t, safety.PresetFullAccess, current)
}

func auditImageAttachment(t *testing.T, name string) InputAttachment {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	writeTinyPNG(t, path)
	return InputAttachment{Path: path, MIMEType: "image/png", Label: name}
}

func submissionWithImage(text string, att InputAttachment) ComposerSubmission {
	return ComposerSubmission{
		Text:        text,
		Parts:       []llm.ContentPart{llm.Text(text)},
		DisplayText: imageAttachmentPlaceholder(0) + " " + text,
		Attachments: []InputAttachment{att},
	}
}

func imagePartCount(parts []llm.ContentPart) int {
	n := 0
	for _, p := range parts {
		if p.Type != llm.ContentTypeText {
			n++
		}
	}
	return n
}

// Each queued message numbers its own attachments from #1. Merging them for an
// interrupted turn has to renumber against the merged list, or the composer
// resolves two "[Image #1]" markers against a two-attachment list, finds no
// "[Image #2]", and drops the second image on the next keystroke.
func TestMergedSubmissionsRenumberImagePlaceholders(t *testing.T) {
	first, second := auditImageAttachment(t, "first.png"), auditImageAttachment(t, "second.png")
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", submissionWithImage("first", first))
	session.enqueueFollowUp("s1", submissionWithImage("second", second))

	nextAutomaticSubmission(state, runTurnInterrupted)

	draft := state.composer.DraftText
	if !strings.Contains(draft, "[Image #1]") || !strings.Contains(draft, "[Image #2]") {
		t.Fatalf("merged draft must address both attachments: %q", draft)
	}
	// A keystroke re-syncs attachments against the draft's placeholders.
	state.syncAttachmentsWithDraft(draft)
	if got := len(state.composer.Attachments); got != 2 {
		t.Fatalf("expected both attachments to survive an edit, got %d", got)
	}
	submission, ok := state.currentDraftSubmission()
	if !ok {
		t.Fatal("expected the merged draft to be submittable")
	}
	if got := imagePartCount(submission.Parts); got != 2 {
		t.Fatalf("expected 2 image parts on resend, got %d", got)
	}
}

func TestRenumberImagePlaceholdersLeavesFirstSubmissionAlone(t *testing.T) {
	if got := renumberImagePlaceholders("[Image #1] a", 0, 1); got != "[Image #1] a" {
		t.Fatalf("offset 0 must not renumber, got %q", got)
	}
	// Two markers shifting by two must not collide as they pass each other.
	got := renumberImagePlaceholders("[Image #1] and [Image #2]", 2, 2)
	if got != "[Image #3] and [Image #4]" {
		t.Fatalf("unexpected renumbering: %q", got)
	}
}

// Switching sessions abandons queued input. The runtime copy has to go too:
// clearing only the local mirror leaves the outgoing run free to hand the steer
// to the model, with nothing left on this side to render it into the transcript.
func TestSessionSwitchRetractsQueuedSteersFromRuntime(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventLine, line: "queued work"}, nil)
	if len(session.rt.Snapshot()) != 1 {
		t.Fatalf("expected the steer to reach the runtime, got %#v", session.rt.Snapshot())
	}

	switchStreamSession(context.Background(), state, renderer, nil, "s2")

	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("expected the queue to be cleared, got %#v", preview)
	}
	if got := len(session.rt.Snapshot()); got != 0 {
		t.Fatalf("expected the runtime queue to be retracted, got %d entries", got)
	}
}

// Discarding queued messages without saying so is indistinguishable from losing
// them — the complaint this whole area exists to avoid.
func TestSessionSwitchReportsDiscardedQueueToUser(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", textSubmission("later"))
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	switchStreamSession(context.Background(), state, renderer, nil, "s2")

	var titles []string
	for _, block := range renderer.vm.blocks {
		titles = append(titles, block.frame.Title)
	}
	if !strings.Contains(strings.Join(titles, "|"), "queued input discarded") {
		t.Fatalf("expected the discard to be reported, got frames %#v", titles)
	}
}

func TestSessionSwitchStaysQuietWhenNothingWasQueued(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	switchStreamSession(context.Background(), state, renderer, nil, "s2")

	for _, block := range renderer.vm.blocks {
		if strings.Contains(block.frame.Title, "queued input discarded") {
			t.Fatal("an empty queue must not report a discard")
		}
	}
}

func TestPluralizeMessages(t *testing.T) {
	if got := pluralizeMessages(1); got != "1 queued message" {
		t.Fatalf("got %q", got)
	}
	if got := pluralizeMessages(3); got != "3 queued messages" {
		t.Fatalf("got %q", got)
	}
}

// Esc is a user-initiated interrupt regardless of what is queued. The
// cancellation error is swallowed downstream and surfaces as nil, so without an
// explicit flag runTurn reports "completed" and the queue is auto-submitted as
// an ordinary follow-up instead of being restored.
func TestEscInterruptWithOnlyQueuedTurnsRestoresInsteadOfSubmitting(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		cancelActive:    true,
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text:        "queued follow-up",
		DisplayText: "queued follow-up",
		Parts:       []llm.ContentPart{llm.Text("queued follow-up")},
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	go func() {
		disposition, _ := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}
	waitForCancelCalls(t, session, 1)
	close(dispatchWait)

	got := <-done
	if got != runTurnInterrupted {
		t.Fatalf("esc must report interrupted even with no pending steers, got %q", got)
	}
	next, ok := nextAutomaticSubmission(state, got)
	if ok {
		t.Fatalf("interrupted queue must not auto-submit, got %#v", next)
	}
	if draft := strings.TrimSpace(state.composer.DraftText); draft != "queued follow-up" {
		t.Fatalf("expected queued turn restored to composer, got %q", draft)
	}
}

// The end-to-end shape of the reported bug: a message typed while the agent
// works is queued through the run's real input runtime, then esc cancels the
// run before that runtime hands it to the model. The message must be resubmitted
// as a fresh turn - never rendered into the transcript as a sent user message,
// which is what left the user with a message card in history, no answer, and an
// empty queue.
func TestEscInterruptResubmitsSteerTheCancelledRunNeverDelivered(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &rtSession{
		fakeSession: &fakeSession{
			cancelActive:    true,
			dispatchStarted: dispatchStarted,
			dispatchWait:    dispatchWait,
		},
		rt: run.NewTurnInputRuntime(),
	}
	session.SurfaceInputQueue("s1").Attach(session.rt)
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 2)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	go func() {
		disposition, _ := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "run the build", "run the build", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted
	const queued = "不需要重新构建dist，我手动构建"
	events <- inputEvent{kind: inputEventLine, line: queued}
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}
	waitForCancelCalls(t, session.fakeSession, 1)
	close(dispatchWait)

	if got := <-done; got != runTurnInterrupted {
		t.Fatalf("expected interrupted, got %q", got)
	}
	// The runtime still holds it, so it was never handed to the model.
	if got := deliveredSteerTranscript(t, renderer); len(got) != 0 {
		t.Fatalf("an undelivered steer must not be rendered into history as sent, got %#v", got)
	}
	next, ok := nextAutomaticSubmission(state, runTurnInterrupted)
	if !ok {
		t.Fatalf("expected the queued message resubmitted after esc, got ok=false state=%#v", state)
	}
	if got := strings.TrimSpace(next.Text); got != queued {
		t.Fatalf("resubmitted turn=%q want %q", got, queued)
	}
}

// Same guarantee for rejected steers, which are drained by the completed branch
// as a merged replacement turn and would therefore also be silently sent.
func TestEscInterruptWithOnlyRejectedSteersRestoresInsteadOfSubmitting(t *testing.T) {
	dispatchStarted := make(chan struct{})
	dispatchWait := make(chan struct{})
	session := &fakeSession{
		cancelActive:    true,
		dispatchStarted: dispatchStarted,
		dispatchWait:    dispatchWait,
	}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueRejected("s1", ComposerSubmission{
		Text: "rejected", DisplayText: "rejected", Parts: []llm.ContentPart{llm.Text("rejected")},
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	events := make(chan inputEvent, 1)
	sigCh := make(chan os.Signal, 1)
	done := make(chan runTurnDisposition, 1)

	go func() {
		disposition, _ := runTurn(context.Background(), sigCh, events, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil)
		done <- disposition
	}()
	<-dispatchStarted
	events <- inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}
	waitForCancelCalls(t, session, 1)
	close(dispatchWait)

	if got := <-done; got != runTurnInterrupted {
		t.Fatalf("expected interrupted, got %q", got)
	}
	if next, ok := nextAutomaticSubmission(state, runTurnInterrupted); ok {
		t.Fatalf("interrupted rejected steer must not auto-submit, got %#v", next)
	}
	if draft := strings.TrimSpace(state.composer.DraftText); draft != "rejected" {
		t.Fatalf("expected rejected steer restored to composer, got %q", draft)
	}
}

// When esc cancels nothing (no active run), no interrupted boundary follows, so
// the flags must roll back rather than mislabel the next natural completion.
func TestEscInterruptRollsBackFlagsWhenNothingCancelled(t *testing.T) {
	session := &fakeSession{cancelActive: false}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{Text: "steer", Parts: []llm.ContentPart{llm.Text("steer")}, DisplayText: "steer"})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)

	if state.userInterrupted || state.submitPendingSteersAfterInterrupt {
		t.Fatalf("expected interrupt flags rolled back, got interrupted=%v submitSteers=%v",
			state.userInterrupted, state.submitPendingSteersAfterInterrupt)
	}
}

// Merging queued/rejected input must preserve the structured slash payload.
// Dropping it degrades /goal into a plain prompt (no continuation loop) and
// /skill into untrusted prompt text.
func TestMergePreservesStructuredSlashPayload(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueRejected("s1", ComposerSubmission{
		Text: "expanded goal prompt", DisplayText: "/goal ship it",
		RawInput: "/goal ship it", GoalObjective: "ship it",
		Parts: []llm.ContentPart{llm.Text("expanded goal prompt")},
	})
	session.enqueueRejected("s1", ComposerSubmission{
		Text: "second message", DisplayText: "second message",
		SkillName: "review", SkillPath: "trusted skill path",
		Parts: []llm.ContentPart{llm.Text("second message")},
	})

	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok {
		t.Fatal("expected merged rejected steers submitted")
	}
	if next.GoalObjective != "ship it" {
		t.Fatalf("GoalObjective dropped by merge: %q", next.GoalObjective)
	}
	if next.SkillName != "review" || next.SkillPath != "trusted skill path" {
		t.Fatalf("skill payload dropped by merge: name=%q path=%q", next.SkillName, next.SkillPath)
	}
	if !strings.Contains(next.RawInput, "/goal ship it") {
		t.Fatalf("RawInput dropped by merge: %q", next.RawInput)
	}
	if !strings.Contains(next.Text, "expanded goal prompt") || !strings.Contains(next.Text, "second message") {
		t.Fatalf("merged text lost content: %q", next.Text)
	}
}

// A user shell command is not steerable, so a plain message typed during one is
// queued as its own agent turn.
func TestPlainInputDuringUserShellRunIsQueuedNotSteered(t *testing.T) {
	session := &fakeSession{steerAccepted: true}
	state := &streamState{sessionID: "s1", session: session, activeRunIsUserShell: true}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventLine, line: "explain that output"}, nil)

	q := session.SurfaceInputQueue("s1")
	for _, entry := range q.Runtime().Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			t.Fatalf("plain input must not steer a user shell run, got %#v", entry)
		}
	}
	if preview := q.Preview(); len(preview.FollowUp) != 1 || preview.FollowUp[0] != "explain that output" {
		t.Fatalf("expected input queued as ordinary turn, got %#v", preview.FollowUp)
	}
}

// An agent turn still steers normally; the shell guard must not leak.
func TestPlainInputDuringAgentRunStillSteers(t *testing.T) {
	session := &fakeSession{steerAccepted: true}
	state := &streamState{sessionID: "s1", session: session, activeRunIsUserShell: false}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventLine, line: "also update the docs"}, nil)

	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.FollowUp) != 0 {
		t.Fatalf("agent-run input must steer, not queue: %#v", preview.FollowUp)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 {
		t.Fatalf("expected steer recorded, got %#v", preview.Steers)
	}
}

// runTurn must classify the in-flight turn so the shell guard is accurate.
func TestRunTurnMarksUserShellTurn(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	if _, err := runTurn(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, "!echo hi", "!echo hi", "", nil, "", nil, nil, nil); err != nil {
		t.Fatalf("runTurn returned error: %v", err)
	}
	if !state.onlyUserShellCommandsRunning() {
		t.Fatal("expected shell turn to mark activeRunIsUserShell")
	}

	if _, err := runTurn(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, "hello", "hello", "", nil, "", nil, nil, nil); err != nil {
		t.Fatalf("runTurn returned error: %v", err)
	}
	if state.onlyUserShellCommandsRunning() {
		t.Fatal("expected agent turn to clear activeRunIsUserShell")
	}
}

// A pending modal selection must not be raced by queue draining: the queued
// turn would run against settings the user is still choosing.
func TestSuppressedQueueAutosendBlocksDrainUntilSelectionApplied(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session, suppressQueueAutosend: true}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "follow up", DisplayText: "follow up", Parts: []llm.ContentPart{llm.Text("follow up")},
	})
	if next, ok := nextAutomaticSubmission(state, runTurnCompleted); ok {
		t.Fatalf("queue must not drain while a selection is pending, got %#v", next)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.FollowUp) != 1 {
		t.Fatalf("suppressed drain must leave the queue intact, got %#v", preview.FollowUp)
	}

	state.resumeQueueAutosend()
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || next.Text != "follow up" {
		t.Fatalf("expected queue to drain once the selection is applied, got ok=%v next=%#v", ok, next)
	}
}

// recallHarness drives the real input path so every queued message is stamped by
// the enqueue helpers, exactly as it would be in a live run.
type recallHarness struct {
	session  *rtSession
	state    *streamState
	renderer *Renderer
}

func newRecallHarness() *recallHarness {
	session := newRTSession()
	var out bytes.Buffer
	return &recallHarness{
		session:  session,
		state:    &streamState{sessionID: "s1", session: session},
		renderer: NewRenderer(&out, &out),
	}
}

func (h *recallHarness) dispatch(ev inputEvent) {
	handleActiveRunInput(context.Background(), h.session, h.renderer, nil, h.state, nil, ev, nil)
}

func (h *recallHarness) steer(text string) {
	h.dispatch(inputEvent{kind: inputEventDraft, draft: text, cursor: len([]rune(text))})
	h.dispatch(inputEvent{kind: inputEventLine, line: text})
}

func (h *recallHarness) queueFollowUp(text string) {
	h.dispatch(inputEvent{kind: inputEventDraft, draft: text, cursor: len([]rune(text))})
	h.dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyQueueFollowUp})
}

func (h *recallHarness) recall() {
	h.dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
}

// "Edit last queued message" must mean the last message queued, not the first
// queue that happens to be non-empty. A follow-up queued after a steer is the
// newer message and is what the user expects back.
func TestRecallPicksNewestAcrossQueues(t *testing.T) {
	h := newRecallHarness()
	h.steer("steer first")
	h.queueFollowUp("follow-up second")

	h.recall()

	if got := h.state.composer.DraftText; got != "follow-up second" {
		t.Fatalf("expected the newest queued message, got %q", got)
	}
	preview := h.session.SurfaceInputQueue("s1").Preview()
	if len(preview.Steers) != 1 {
		t.Fatalf("the older steer must stay queued: %#v", preview.Steers)
	}
	if len(preview.FollowUp) != 0 {
		t.Fatalf("the recalled follow-up must leave its queue: %#v", preview.FollowUp)
	}
}

// The reverse order must recall the steer, and retract it from the runtime so
// the agent cannot deliver a message the user is editing.
func TestRecallPicksNewestSteerQueuedAfterFollowUp(t *testing.T) {
	h := newRecallHarness()
	h.queueFollowUp("follow-up first")
	h.steer("steer second")

	h.recall()

	if got := h.state.composer.DraftText; got != "steer second" {
		t.Fatalf("expected the newest queued message, got %q", got)
	}
	if preview := h.session.SurfaceInputQueue("s1").Preview(); len(preview.FollowUp) != 1 {
		t.Fatalf("the older follow-up must stay queued: %#v", preview.FollowUp)
	}
	if got := len(h.session.rt.Snapshot()); got != 0 {
		t.Fatalf("recalled steer must be retracted from the runtime, got %d", got)
	}
}

// Repeated recalls walk backwards through the true enqueue order.
func TestRecallWalksBackwardsThroughEnqueueOrder(t *testing.T) {
	h := newRecallHarness()
	h.steer("one")
	h.queueFollowUp("two")
	h.steer("three")

	for _, want := range []string{"three", "two", "one"} {
		h.recall()
		if got := h.state.composer.DraftText; got != want {
			t.Fatalf("expected %q next, got %q", want, got)
		}
		// Clearing the composer cancels the recalled message, as the hint says.
		h.state.clearComposer()
	}
	if _, ok := h.session.SurfaceInputQueue("s1").Recall(); ok {
		t.Fatal("expected every queued message to have been recalled")
	}
}

// A steer the run already delivered cannot be recalled. The search must fall
// through to older messages in the other queues instead of giving up or
// spinning on the undeliverable entry.
func TestRecallSkipsDeliveredSteerAndFallsBackToOlderQueue(t *testing.T) {
	h := newRecallHarness()
	h.queueFollowUp("older follow-up")
	h.steer("newest steer")
	// The agent takes the steer at a tool boundary; it is no longer retractable.
	h.session.rt.DrainSteers()

	h.recall()

	if got := h.state.composer.DraftText; got != "older follow-up" {
		t.Fatalf("expected fallback to the older recallable message, got %q", got)
	}
}

// Nothing recallable at all must terminate rather than loop over the
// undeliverable pending steers forever.
func TestRecallTerminatesWhenOnlyDeliveredSteersRemain(t *testing.T) {
	h := newRecallHarness()
	h.steer("one")
	h.steer("two")
	h.session.rt.DrainSteers()

	if h.state.restoreLatestQueuedEditableSubmission(h.session) {
		t.Fatal("delivered steers must not be recallable")
	}
	if got := h.session.SurfaceInputQueue("s1").TakeDelivered(); len(got) != 2 {
		t.Fatalf("delivered steers must stay held for the boundary handler: %#v", got)
	}
}

// The enqueue clock has to be shared across queues; a per-queue counter would
// make messages from different queues compare equal.
func TestQueueSeqIsSharedAcrossQueues(t *testing.T) {
	h := newRecallHarness()
	h.steer("a")
	h.queueFollowUp("b")
	h.steer("c")

	// Recall walks backwards from the newest, so the shared clock reads as a
	// strictly decreasing sequence here — equal stamps from separate lanes
	// would make two of these compare equal and misorder the recall.
	var seqs []int
	for i := 0; i < 3; i++ {
		in, ok := h.session.SurfaceInputQueue("s1").Recall()
		if !ok {
			t.Fatalf("expected message %d to be recallable", i)
		}
		seqs = append(seqs, in.Seq)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] >= seqs[i-1] {
			t.Fatalf("enqueue clock must be shared across queues, got %v", seqs)
		}
	}
}

func TestRecalledQueueItemClearedDoesNotDispatchOrReappear(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text:        "delete me",
		DisplayText: "delete me",
		Parts:       []llm.ContentPart{llm.Text("delete me")},
	})
	if !state.restoreLatestQueuedEditableSubmission(nil) {
		t.Fatal("expected queued item to be recalled")
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); preview.Visible() {
		t.Fatalf("recalled item still queued: %#v", preview)
	}
	if !state.clearComposer() {
		t.Fatal("expected recalled draft to clear")
	}
	if next, ok := nextAutomaticSubmission(state, runTurnCompleted); ok || len(next.Parts) != 0 {
		t.Fatalf("cleared recalled item was resurrected: ok=%v next=%#v", ok, next)
	}
}

func TestUnchangedRecalledSubmissionPreservesStructuredPayload(t *testing.T) {
	original := ComposerSubmission{
		Text:          "expanded model prompt",
		DisplayText:   "/review",
		RawInput:      "/review",
		GoalObjective: "review the change",
		SkillName:     "review",
		SkillPath:     "trusted skill path",
		Parts:         []llm.ContentPart{llm.Text("expanded model prompt")},
	}
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", original)
	if !state.restoreLatestQueuedEditableSubmission(nil) {
		t.Fatal("expected recall")
	}
	got, ok := state.submissionFromCurrentDraft()
	if !ok {
		t.Fatal("expected unchanged recalled submission")
	}
	if got.Text != original.Text || got.DisplayText != original.DisplayText || got.RawInput != original.RawInput ||
		got.GoalObjective != original.GoalObjective || got.SkillName != original.SkillName || got.SkillPath != original.SkillPath {
		t.Fatalf("structured recalled payload changed: got %#v want %#v", got, original)
	}

	state.composer.DraftText = "/review this instead"
	got, ok = state.submissionFromCurrentDraft()
	if !ok || got.Text != "/review this instead" || got.RawInput != "" || got.SkillName != "" || got.SkillPath != "" {
		t.Fatalf("edited recall did not rebuild plain submission: %#v ok=%v", got, ok)
	}
}

func TestCompletedTurnPrefersRejectedSteersAndInterruptedRestoresShell(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueRejected("s1", ComposerSubmission{
		Text: "retry steer", DisplayText: "retry steer", Parts: []llm.ContentPart{llm.Text("retry steer")},
	})
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "ordinary", DisplayText: "ordinary", Parts: []llm.ContentPart{llm.Text("ordinary")},
	})
	next, ok := nextAutomaticSubmission(state, runTurnCompleted)
	if !ok || next.Text != "retry steer" || len(session.SurfaceInputQueue("s1").Preview().FollowUp) != 1 {
		t.Fatalf("rejected steer priority violated: next=%#v queued=%#v", next, session.SurfaceInputQueue("s1").Preview().FollowUp)
	}

	state = &streamState{sessionID: "s1", session: session}
	session.enqueueFollowUp("s1", ComposerSubmission{
		Text: "!echo deferred", DisplayText: "!echo deferred", Parts: []llm.ContentPart{llm.Text("!echo deferred")},
	})
	if next, ok := nextAutomaticSubmission(state, runTurnInterrupted); ok || len(next.Parts) != 0 {
		t.Fatalf("interrupted shell must not auto-run: ok=%v next=%#v", ok, next)
	}
	if !strings.Contains(state.composer.DraftText, "!echo deferred") {
		t.Fatalf("interrupted shell was not restored: %q", state.composer.DraftText)
	}
}

// A turn that dies on a provider error is still a terminal boundary for the
// queue: the message the user typed during it was never answered, so it has to
// be sent as its own turn. Leaving it in the mirror without resubmitting is the
// stall the user sees - the message sits in history looking sent while the
// conversation has stopped.
func TestFailedTurnResubmitsPendingSteer(t *testing.T) {
	session := &fakeSession{
		steerAccepted: true,
		dispatchErr:   errors.New("upstream provider error: 429 rate limited"),
	}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	session.enqueueSteer("s1", ComposerSubmission{
		Text:        "also update the changelog",
		DisplayText: "also update the changelog",
		Parts:       []llm.ContentPart{llm.Text("also update the changelog")},
	})

	disposition, err := runTurn(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, "run the build", "run the build", "", nil, "", nil, nil, nil)
	if err != nil {
		t.Fatalf("runTurn returned %v; a provider error is rendered in the transcript, not propagated as a fatal", err)
	}
	if disposition != runTurnCompleted {
		t.Fatalf("disposition=%q want %q: only a terminal boundary drains the queue", disposition, runTurnCompleted)
	}
	next, ok := nextAutomaticSubmission(state, disposition)
	if !ok {
		t.Fatal("the failed turn dropped the queued message: it is rendered in history as sent but no turn ever carries it to the model")
	}
	if got := llm.TextContent(next.Parts...); got != "also update the changelog" {
		t.Fatalf("resubmitted text=%q want the queued message", got)
	}
}

// The queue is what resubmits, so a failed turn must not let the end-of-run
// delivered-drain empty it. Nothing was delivered — a turn that died on a
// provider error never reached a tool boundary — which is not evidence that
// anything was answered.
func TestFailedTurnKeepsMirrorWhenSteerCountIsUnavailable(t *testing.T) {
	session := &fakeSession{
		steerAccepted:       true,
		pendingSteerCountOK: false,
		dispatchErr:         errors.New("upstream provider error: 500"),
	}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)

	session.enqueueSteer("s1", ComposerSubmission{
		Text:  "and run the tests",
		Parts: []llm.ContentPart{llm.Text("and run the tests")},
	})

	if _, err := runTurn(context.Background(), nil, nil, nil, nil, session, renderer, nil, state, "go", "go", "", nil, "", nil, nil, nil); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 {
		t.Fatalf("pending steers=%#v want the queued message preserved for resubmission", preview.Steers)
	}
}

func TestRawSelectorSelectHappyPath(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	// Write: Down, Down, Enter → select 3rd option
	go func() {
		// Down arrow: ESC [ B
		w.Write([]byte{0x1b, '[', 'B'})
		w.Write([]byte{0x1b, '[', 'B'})
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two", "three"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "three" {
		t.Fatalf("expected (three, true), got (%q, %v)", got, ok)
	}
}

func TestRawSelectorSelectRendersPanel(t *testing.T) {
	st := &selectState{
		options:  []string{"one", "two", "three"},
		filtered: []int{0, 1, 2},
		label:    "pick\nChoose one",
	}
	st.applyFilter()
	var plain []string
	for _, line := range st.panel().layout(40, 0, 0, false).lines {
		plain = append(plain, stripANSI(line))
	}
	want := withFilterBar(2, []string{
		"  pick",
		"  Choose one",
		"",
		"> one",
		"  two",
		"  three",
		"",
		"  ↑/↓ to navigate enter to confirm esc",
		"  to cancel",
	}, filterBarPlain(40, panelFilterGlyph, "Type to filter"))
	if strings.Join(plain, "\n") != strings.Join(want, "\n") {
		t.Fatalf("panel = %q, want %q", plain, want)
	}
}

func TestRawSelectorSelectFilter(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		// Type "thr" then Enter
		w.Write([]byte("thr"))
		w.Write([]byte{'\r'})
	}()

	// A list long enough to show the filter it is typed into.
	options := []string{"one", "two", "three"}
	for i := len(options); i < pickerFilterMinRows; i++ {
		options = append(options, fmt.Sprintf("filler-%d", i))
	}
	got, ok, err := sel.Select("pick", options, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "three" {
		t.Fatalf("expected (three, true), got (%q, %v)", got, ok)
	}
}

func TestRawSelectorSelectCancel(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		w.Write([]byte{0x1b}) // Escape — poll will timeout, treated as bare Esc
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if ok || got != "" {
		t.Fatalf("expected cancel, got (%q, %v)", got, ok)
	}
}

func TestRawSelectorSelectCtrlC(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		w.Write([]byte{0x03}) // Ctrl+C
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if ok || got != "" {
		t.Fatalf("expected cancel, got (%q, %v)", got, ok)
	}
}

func TestRawSelectorSelectDefault(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		// Just press Enter - the arrow should start on the supplied default option
		// ("two"), so Enter selects "two".
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two", "three"}, "two")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "two" {
		t.Fatalf("expected (two, true) - arrow must start on default option, got (%q, %v)", got, ok)
	}
}

func TestRawSelectorMemorySettingsStagesAndSaves(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	sel := newRawSelector(r, nil)
	go func() {
		_, _ = w.Write([]byte{' '})
		_, _ = w.Write([]byte{'\r'})
	}()
	result, err := sel.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsSave || !result.Enabled {
		t.Fatalf("result=%#v", result)
	}
}

func TestRawSelectorMemorySettingsConfirmationEscapeReturnsToSettings(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	sel := newRawSelector(r, nil)
	go func() {
		_, _ = w.Write([]byte{0x1b, '[', 'B'})
		_, _ = w.Write([]byte{'\r'})
		time.Sleep(75 * time.Millisecond)
		_, _ = w.Write([]byte{0x1b})
		time.Sleep(75 * time.Millisecond)
		_, _ = w.Write([]byte{0x1b})
	}()
	result, err := sel.SelectMemorySettings(true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsCancel {
		t.Fatalf("result=%#v", result)
	}
}

// The confirm submenu defaults to its last row, "Go back", so confirming
// either destructive reset always takes a deliberate Up before Enter.
func TestRawSelectorMemorySettingsConfirmsResetEverything(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	sel := newRawSelector(r, nil)
	go func() {
		_, _ = w.Write([]byte{0x1b, '[', 'B'})
		_, _ = w.Write([]byte{'\r'})
		_, _ = w.Write([]byte{0x1b, '[', 'A'})
		_, _ = w.Write([]byte{'\r'})
	}()
	result, err := sel.SelectMemorySettings(true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetAll {
		t.Fatalf("result=%#v", result)
	}
}

// One more Up than TestRawSelectorMemorySettingsConfirmsResetEverything lands
// on the first row instead, the project-scoped (default, less destructive) reset.
func TestRawSelectorMemorySettingsConfirmsResetProject(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	sel := newRawSelector(r, nil)
	go func() {
		_, _ = w.Write([]byte{0x1b, '[', 'B'})
		_, _ = w.Write([]byte{'\r'})
		_, _ = w.Write([]byte{0x1b, '[', 'A'})
		_, _ = w.Write([]byte{0x1b, '[', 'A'})
		_, _ = w.Write([]byte{'\r'})
	}()
	result, err := sel.SelectMemorySettings(true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetProject {
		t.Fatalf("result=%#v", result)
	}
}

func TestRawSelectorMultiSelectToggle(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		// Space (toggle first), Down, Space (toggle second), Enter
		w.Write([]byte{' '})
		w.Write([]byte{0x1b, '[', 'B'})
		w.Write([]byte{' '})
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.MultiSelect("pick", []string{"one", "two", "three"}, nil)
	if err != nil {
		t.Fatalf("MultiSelect error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok")
	}
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("expected [one, two], got %v", got)
	}
}

func TestRawSelectorInputWithDefault(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		// Just press Enter to accept default
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Input("name", "default-val")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || got != "default-val" {
		t.Fatalf("expected (default-val, true), got (%q, %v)", got, ok)
	}
}

func TestRawSelectorInputBackspace(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		// Type "abc", backspace, Enter → "ab"
		w.Write([]byte("abc"))
		w.Write([]byte{0x7f})
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Input("name", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || got != "ab" {
		t.Fatalf("expected (ab, true), got (%q, %v)", got, ok)
	}
}

func TestRawSelectorInputEditsBracketedPasteAtCursor(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		var input bytes.Buffer
		input.WriteString("\x1b[200~https://api.example/v1\x1b[201~")
		input.WriteString("\x1b[D\x1b[D") // move before the trailing "v1"
		input.WriteString("\x1b[200~beta-\x1b[201~")
		input.WriteByte('X')
		input.WriteString("\x1b[C") // move after the original "v"
		input.WriteByte(0x7f)       // remove that "v"
		input.WriteByte('\r')
		_, _ = w.Write(input.Bytes())
	}()

	got, ok, err := sel.Input("Base URL", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || got != "https://api.example/beta-X1" {
		t.Fatalf("expected cursor-edited URL, got (%q, %v)", got, ok)
	}
}

// An input is a panel: the question, the field, and the keys that answer it.
// The caret sits at the logical cursor, measured in display cells.
func TestInputPanelShowsQuestionFieldAndKeys(t *testing.T) {
	layout := inputPanel("Base URL", []rune("A界B"), 2, false, "esc to cancel", nil).layout(60, 0, 0, false)
	var plain []string
	for _, line := range layout.lines {
		plain = append(plain, stripANSI(line))
	}
	want := withFilterBar(1, []string{"  Base URL", "", "", "  enter to confirm esc to cancel"}, filterBarPlain(60, "›", "A界B"))
	if strings.Join(plain, "\n") != strings.Join(want, "\n") {
		t.Fatalf("panel = %q, want %q", plain, want)
	}
	// The text row is the bar's middle row, two rows under the title; the text
	// starts after the margin, the padding, the glyph and its gap — 7 columns
	// — and the caret is after "A界", 3 cells in.
	if layout.caretRow != 3 || layout.caretCol != 10 {
		t.Fatalf("field row %d, cursor column %d; want 3, 10", layout.caretRow, layout.caretCol)
	}
}

// Outside the viewport a prompt is a setup page drawn over the whole screen:
// the brand and the step on top, the progress rule, then the panel, with the
// hardware caret placed in the field at the logical cursor.
func TestStandalonePromptPaintsASetupPage(t *testing.T) {
	setForcedTermSize(60, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out strings.Builder
	sel := newStandaloneRawSelector(nil, &out)
	sel.SetupPage(2, 5)

	sel.showPanel(inputPanel("URL", []rune("A界B"), 2, false, sel.escHint(), nil))

	got := out.String()
	for _, want := range []string{"Forebrain Harness", "Step 2 of 5", "━", "  URL", "›  A界B", "esc to go back"} {
		if !strings.Contains(stripANSI(got), want) {
			t.Fatalf("page is missing %q:\n%s", want, stripANSI(got))
		}
	}
	// Four rows of page chrome, then the title: under it the blank row and the
	// bar's padded row, so the field's text is on row 8, its caret after the 7
	// columns of margin, padding, glyph and gap and the 3 cells of "A界" —
	// column 10, one-based 11 in the escape.
	if want := "\x1b[8;11H\x1b[?25h"; !strings.HasSuffix(got, want) {
		t.Fatalf("page = %q, want the caret placed with %q", got, want)
	}
}

// A secret is masked as it is typed, one dot per character so the caret
// still lands where it is, with its last four characters shown once there
// are enough hidden that they give nothing away.
func TestSecretFieldIsMasked(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"sk-1", "••••"},
		{"sk-proj-abcdef1234", "••••••••••••••1234"},
	} {
		layout := inputPanel("OpenAI API key", []rune(tc.value), len(tc.value), true, "esc to go back", nil).layout(60, 0, 0, false)
		if got := strings.TrimRight(stripANSI(layout.lines[layout.caretRow]), " "); got != "    ›  "+tc.want {
			t.Fatalf("secret %q shows %q, want %q", tc.value, got, "    ›  "+tc.want)
		}
	}
}

func TestRawSelectorConfirmYes(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		w.Write([]byte("y"))
	}()

	got, ok, err := sel.Confirm("proceed?", false)
	if err != nil {
		t.Fatalf("Confirm error: %v", err)
	}
	if !ok || !got {
		t.Fatalf("expected (true, true), got (%v, %v)", got, ok)
	}
}

func TestRawSelectorConfirmDefault(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	go func() {
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Confirm("proceed?", true)
	if err != nil {
		t.Fatalf("Confirm error: %v", err)
	}
	if !ok || !got {
		t.Fatalf("expected (true, true), got (%v, %v)", got, ok)
	}
}

func TestRawSelectorEmptyOptions(t *testing.T) {
	sel := newRawSelector(nil, nil)

	got, ok, err := sel.Select("pick", nil, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if ok || got != "" {
		t.Fatalf("expected empty result, got (%q, %v)", got, ok)
	}
}

func TestFilterOptions(t *testing.T) {
	st := &selectState{
		options:  []string{"Apple", "Banana", "Apricot", "Cherry"},
		filtered: make([]int, 0, 4),
	}
	st.filter = filterField{text: "ap", cursor: 2}
	st.applyFilter()
	if len(st.filtered) != 2 {
		t.Fatalf("expected 2 filtered, got %d", len(st.filtered))
	}
	if st.options[st.filtered[0]] != "Apple" || st.options[st.filtered[1]] != "Apricot" {
		t.Fatalf("unexpected filtered results: %v", st.filtered)
	}
}

// A filter lists the rows that match it best first — the one it names, then
// the ones starting with it, then a word starting with it, then anywhere in
// the label, then only in the description — in their own order within each.
func TestPickerFiltersRankTheBestMatchFirst(t *testing.T) {
	st := &selectState{
		options: []string{
			"context-restore: resumes from a context-save checkpoint",
			"precontext-saver",
			"context-save: saves the session context",
			"Context-Save",
		},
	}
	st.filter = filterField{text: "context-save", cursor: 12}
	st.applyFilter()
	var got []string
	for _, i := range st.filtered {
		got = append(got, strings.SplitN(st.options[i], ":", 2)[0])
	}
	if strings.Join(got, ",") != "Context-Save,context-save,context-restore,precontext-saver" {
		t.Fatalf("plain picker lists %v", got)
	}

	p := &richPickerState{items: []SelectItem{
		{Label: "context-restore", Description: "resumes from a context-save checkpoint", Category: "Skills"},
		{Label: "commit", Description: "saves your work", Category: "Commands"},
		{Label: "context-save", Description: "saves the session context", Category: "Skills"},
		{Label: "save-all", Category: "Commands"},
	}}
	p.filter = filterField{text: "context-save", cursor: 12}
	p.rebuildSelectable()
	got = got[:0]
	for _, i := range p.selectable {
		got = append(got, p.items[i].Label)
	}
	if strings.Join(got, ",") != "context-save,context-restore" {
		t.Fatalf("rich picker lists %v for context-save", got)
	}
	p.filter = filterField{text: "save", cursor: 4}
	p.rebuildSelectable()
	got = got[:0]
	for _, i := range p.selectable {
		got = append(got, p.items[i].Label)
	}
	// Commands holds the best match (save-all starts with it), so it leads,
	// and each category stays together under its one header.
	if strings.Join(got, ",") != "save-all,commit,context-save,context-restore" {
		t.Fatalf("rich picker lists %v for save", got)
	}
}

func TestFilterOptionsEmpty(t *testing.T) {
	st := &selectState{
		options:  []string{"Apple", "Banana", "Cherry"},
		filtered: make([]int, 0, 3),
	}
	st.filter = filterField{}
	st.applyFilter()
	if len(st.filtered) != 3 {
		t.Fatalf("expected all 3, got %d", len(st.filtered))
	}
}

// A recalled message sits in the composer with composer.Text deliberately empty
// so an interrupt cannot auto-submit it. The interrupted-turn path must still
// see it as work in progress: otherwise it restores the rest of the queue over
// the top of the draft and the recalled message is gone for good.
func TestInterruptKeepsRecalledDraftAlongsideQueuedWork(t *testing.T) {
	session := &fakeSession{steerRetracted: true}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", textSubmission("recalled steer"))
	session.enqueueFollowUp("s1", textSubmission("queued follow-up"))
	if !state.restoreLatestQueuedEditableSubmission(session) {
		t.Fatal("expected the pending steer to be recalled")
	}

	if _, ok := nextAutomaticSubmission(state, runTurnInterrupted); ok {
		t.Fatal("an interrupted turn must restore work into the composer, not resubmit it")
	}

	draft := state.composer.DraftText
	if !strings.Contains(draft, "recalled steer") {
		t.Fatalf("recalled message was lost at the interrupt boundary: %q", draft)
	}
	if !strings.Contains(draft, "queued follow-up") {
		t.Fatalf("queued follow-up was lost at the interrupt boundary: %q", draft)
	}
}

// Same boundary with nothing else queued: the recalled message is the only work
// left, so it must survive on its own too.
func TestInterruptKeepsRecalledDraftWithEmptyQueues(t *testing.T) {
	session := &fakeSession{steerRetracted: true}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", textSubmission("recalled steer"))
	if !state.restoreLatestQueuedEditableSubmission(session) {
		t.Fatal("expected the pending steer to be recalled")
	}

	nextAutomaticSubmission(state, runTurnInterrupted)

	if got := state.composer.DraftText; got != "recalled steer" {
		t.Fatalf("recalled message was lost at the interrupt boundary: %q", got)
	}
}

// A draft restored at a turn boundary carries only the display form of a folded
// large paste; the PendingPaste holding the content did not survive. Resending
// it unedited must still deliver the content, not the placeholder text.
func TestRestoredDraftResendsPastedContentNotPlaceholder(t *testing.T) {
	content := strings.Repeat("payload", 200)
	state := &streamState{sessionID: "s1"}

	state.restoreDraftSubmission(ComposerSubmission{
		Text:        content + " then commit",
		Parts:       []llm.ContentPart{llm.Text(content + " then commit")},
		DisplayText: "[Pasted Content 1400 chars] then commit",
	})

	if got := state.composer.DraftText; got != "[Pasted Content 1400 chars] then commit" {
		t.Fatalf("composer should show the folded placeholder, got %q", got)
	}
	submission, ok := state.submissionFromCurrentDraft()
	if !ok {
		t.Fatal("expected the restored draft to be resubmittable")
	}
	if !strings.Contains(submission.Text, content) {
		t.Fatalf("resend lost the pasted content: %q", submission.Text)
	}
	if strings.Contains(submission.Text, "[Pasted Content") {
		t.Fatalf("resend leaked the placeholder to the model: %q", submission.Text)
	}
}

// Editing a restored draft still rebuilds from what the user typed, so the
// preserved payload cannot resurrect text they deleted.
func TestEditedRestoredDraftRebuildsFromComposer(t *testing.T) {
	state := &streamState{sessionID: "s1"}
	state.restoreDraftSubmission(textSubmission("original plan"))

	state.composer.DraftText = "revised plan"
	state.composer.Cursor = len([]rune("revised plan"))

	submission, ok := state.submissionFromCurrentDraft()
	if !ok {
		t.Fatal("expected the edited draft to be submittable")
	}
	if submission.Text != "revised plan" {
		t.Fatalf("edited draft should be rebuilt from the composer, got %q", submission.Text)
	}
}
