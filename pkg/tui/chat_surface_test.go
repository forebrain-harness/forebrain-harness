package tui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
