package tui

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"
)

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal %q: %v", s, err)
	}
	return string(b)
}

// newTestActions wires the action service with the conversation its test
// actions belong to (s1 — the session these tests' runs live under).
func newTestActions(t *testing.T, db *sql.DB) *state.ActionService {
	t.Helper()
	if err := state.NewSessionStore(db, "main").Ensure(context.Background(), "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	return &state.ActionService{DB: db}
}

// Picking a model rewrites forebrain.yaml, and the session's live config is more
// than that file: the preset picked with /permissions is never written to it.
// Adopting the persisted form as the live config handed the sandbox back to
// whatever the file still said.
// modelLabel is the label /model offers for the model named prefix.
func modelLabel(t *testing.T, s *ChatSession, prefix string) string {
	t.Helper()
	res, ok := s.ExecuteSurfaceSlash(context.Background(), "s1", "/model")
	require.True(t, ok)
	require.NotNil(t, res.Picker, res.Reply)
	for _, item := range res.Picker.Items {
		if strings.HasPrefix(item.Label, prefix) {
			return item.Value
		}
	}
	t.Fatalf("/model offers no %s: %+v", prefix, res.Picker.Items)
	return ""
}

// heldInput takes the composer input the way a selector does and returns its
// release, which also runs at cleanup: the hold is process-wide, and a test
// that fails while holding it must not strand every approval after it.
func heldInput(t *testing.T, rs *rawSelector) func() {
	t.Helper()
	release, ok := rs.tryAcquireComposerInput()
	require.True(t, ok)
	var once sync.Once
	done := func() { once.Do(release) }
	t.Cleanup(done)
	return done
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

// fakeRawSelector creates a *rawSelector backed by a pipe so tests can
// inject key events by writing raw bytes to the write-end.
type fakeRawSelector struct {
	rs   *rawSelector
	pipe *os.File // write end
}

func newFakeRawSelector(t *testing.T) *fakeRawSelector {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	rs := &rawSelector{in: r}
	t.Cleanup(func() {
		r.Close()
		w.Close()
	})
	return &fakeRawSelector{rs: rs, pipe: w}
}

// write sends raw bytes into the pipe (the rawSelector reads them as key events).
func (f *fakeRawSelector) write(b []byte) {
	_, _ = f.pipe.Write(b)
}

// close closes the write end, causing the next readKey to return io.EOF.
func (f *fakeRawSelector) close() {
	_ = f.pipe.Close()
}

// runOverlay runs the overlay with injected keys synchronously. The caller is
// responsible for writing keys before calling runOverlay (or in a goroutine).
func runOverlayWithKeys(t *testing.T, req turn.ToolApprovalRequest, keys []byte) (turn.ToolApprovalDecision, error) {
	t.Helper()
	req = withServiceDecisions(req)
	f := newFakeRawSelector(t)
	// Write all keys then close so the overlay eventually terminates.
	f.write(keys)
	f.close()

	out := &strings.Builder{}
	// Bounded: an approval that cannot get the input waits for its request's
	// context, and a regression must fail this test, not hang the package.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	overlay := newApprovalOverlay(ctx, out, f.rs, req, nil)
	return overlay.Run()
}

func withServiceDecisions(req turn.ToolApprovalRequest) turn.ToolApprovalRequest {
	if len(req.AvailableDecisions) > 0 || isApprovalExitPlanMode(req) {
		return req
	}
	toolName := strings.TrimSpace(req.ToolName)
	if toolName == "" {
		toolName = strings.TrimSpace(req.PermissionToolName)
	}
	actionKind := strings.TrimSpace(req.ActionKind)
	if actionKind == "" {
		actionKind = toolName
	}
	var input any = req.ToolInputJSON
	if strings.TrimSpace(req.ToolInputJSON) == "" {
		input = map[string]any{
			"command":   req.ExactRuleContent,
			"file_path": req.ExactRuleContent,
		}
		if req.OneShotOnly {
			input.(map[string]any)["mcp_approval_mode"] = "writes"
		}
	}
	req.AvailableDecisions = safety.BuildApprovalDecisionOptions(actionKind, toolName, input)
	return req
}

// editApprovalRequest builds an Edit approval whose diff adds n lines, the
// shape that produced the "+57 −0" overlay in the report.
func editApprovalRequest(t *testing.T, n int) turn.ToolApprovalRequest {
	t.Helper()
	var body strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&body, "const added%03d = %d;\n", i, i)
	}
	input, err := json.Marshal(map[string]string{
		"file_path":  "/Users/dev/src/gateway/openresponses-ws.test.ts",
		"old_string": "",
		"new_string": body.String(),
	})
	if err != nil {
		t.Fatalf("marshal edit input: %v", err)
	}
	return withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Edit",
		PermissionToolName: "Edit",
		ToolInputJSON:      string(input),
	})
}

// sequencedLLM replays one scripted *llm.Result per Execute call, in order —
// for scenarios where the agent loop must see a tool call before it can
// produce its final text (P0-7's tool start/delta/complete scenario).
type sequencedLLM struct {
	mu      sync.Mutex
	results []*llm.Result
	calls   int
}

// Execute is called from the resumed run's own goroutine as well as the
// dispatching one, and (confirmed while chasing a real, intermittent test
// failure) occasionally overlaps with a concurrent call the wrapping chain
// Runner.Load installs makes on its own — a plain, unguarded counter here
// let one call's result get skipped or double-consumed under that overlap.
func (m *sequencedLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.calls >= len(m.results) {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg}, nil
	}
	res := m.results[m.calls]
	m.calls++
	return res, nil
}

// newCharacterizationSession builds a ChatSession wired the way production
// does (mirrors openProcessChatSession over a process.Environment), backed by a real
// temp SQLite store and a scripted LLM instead of a live provider. A nil
// client skips Runner.Load, for callers that need to set more Runner fields
// (e.g. ProjectRoot) before loading with their own SetLLMOverrideForTest call.
func newCharacterizationSession(t *testing.T, client llm.LLM) *ChatSession {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sessStore := state.NewSessionStore(db, "main")
	// The owner is the process identity resume claims are fenced under;
	// production stores carry one from process.Open.
	runStore := &state.RunStore{DB: db, Owner: "tui-test"}
	actions := newTestActions(t, db)

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main", APIKey: "test-key", BaseURL: "https://example.invalid",
	}), Agents: appcfg.AgentsSection{
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		},
	}}

	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", Actions: actions, SessionStore: sessStore, RunRT: runStore}).WithConfig(cfg), FileResolver: run.PathResolver{}}

	if client != nil {
		restore := run.SetLLMOverrideForTest(client)
		t.Cleanup(restore)
		if err := runner.Load(); err != nil {
			t.Fatalf("Runner.Load: %v", err)
		}
	}

	// A real process.Environment, because several behaviours branch on s.Env
	// and every one of them took the nil path before: the foreground lock in
	// chat_surface.go and the configuration the session reads its live copy
	// from. A suite built without Env was characterising a branch production
	// never runs.
	//
	// SQL is deliberately left off: the harness owns the database's lifetime
	// through t.Cleanup, and handing it to Environment.Close as well would let
	// any path that closes the environment pull the store out from under a
	// still-running test.
	// One controller shared by the environment and the session, exactly as
	// openProcessChatSession does. They must be the same instance: a run is
	// in flight for both of them or for neither, and two different controllers
	// would disagree about whether the surface still owns a run.
	control := run.NewController()
	// The hook pipeline and run store live on the environment, which is the
	// single owner the session reads through, exactly as openProcessChatSession
	// leaves them. The run executor reads them off the environment, so a
	// harness that gave the session its own copies would run every turn with no
	// hooks and no run store.
	pipe := hook.NewAgentPipeline()
	env := (&process.Environment{
		Deps: &run.Deps{
			Home: home,

			RunRT:        runStore,
			SessionStore: sessStore,
			Actions:      actions,
		},
		Root:       home,
		SQL:        db,
		ConfigPath: filepath.Join(home, "forebrain.yaml"),
		Runner:     runner,
		Control:    control,
		Foreground: session.NewLocker(),
		Hooks:      pipe,
	}).WithDepsConfig(cfg)
	runner.Deps = env.Deps
	s := &ChatSession{cards: testStepCards, Env: env, tuiControl: control}
	// Mirrors openProcessChatSession: Submit executes through the environment's
	// run executor, and the per-turn hook closes over the session.
	s.Core = turn.New(
		turn.WithSessionStore(sessStore),
		turn.WithSessionSource("characterization"),
		// No ForegroundLocker: unlike the gateway, the TUI's serialization
		// boundary is DispatchSurfaceTurn, which holds the foreground lock
		// across the dispatch AND the interactive approval loop that follows it.
		// That loop sits above Submit and cannot be covered by it, so the surface
		// owns the wider boundary. session.Locker is a capacity-1 channel
		// semaphore, not a reentrant mutex, so configuring one here too would
		// deadlock the second acquisition against the first.

		turn.WithRunExecutor(env.NewRunExecutor("characterization", process.RunExecutorOptions{
			PreviewMax: 4096,
			Finish:     s.tuiFinish,
			BeforeAgent: func(agentCtx context.Context, runID, sessionID, _ string) error {
				if hook := s.tuiTurnBeforeAgent(sessionID); hook != nil {
					return hook(agentCtx, runID)
				}
				return nil
			},
		})),
	)
	// Mirrors openProcessChatSession: the environment owns the application and
	// re-points the pointers the session handed out afterwards.
	env.OnConfigReload = func(next *appcfg.Root) {
		if next == nil {
			return
		}
		s.adoptConfig(next)
	}
	return s
}

// settleAsyncResumesOnCleanup registers teardown that drains the session's
// background approval resumes before the test's TempDir is removed (plan 522
// A2 runs an approval resume outside the foreground dispatch on a
// lifecycle-bound goroutine). Claiming the resume is not the end of that
// goroutine: it still clears the pending approval and re-reads the approval
// gate through the state database, so without this wait t.TempDir's RemoveAll
// can run while the goroutine still holds a SQLite connection in the home and
// the WAL sidecar files it writes make cleanup fail with "directory not empty".
// Cancel first so a resume still waiting for its conversation's Foreground slot
// unwinds instead of blocking the wait; register this after the home exists so
// LIFO runs it before the home's own cleanup.
func settleAsyncResumesOnCleanup(t *testing.T, cs *ChatSession) {
	t.Helper()
	t.Cleanup(func() {
		cs.cancelSessionLifecycle()
		cs.tuiAsyncResumeWG.Wait()
	})
}

type notifiedRecorder struct {
	mu    sync.Mutex
	items []any
}

func (r *notifiedRecorder) record(msg any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, msg)
}

func (r *notifiedRecorder) snapshot() []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]any(nil), r.items...)
}

// awaitStable waits for the notification dispatcher's queue to drain — the
// item count stops growing for 30ms straight — before returning what it
// collected, the same stability pattern awaitResumedRun uses for messages.
func (r *notifiedRecorder) awaitStable(t *testing.T) []any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	lastCount := -1
	var stableSince time.Time
	for {
		got := r.snapshot()
		if len(got) == lastCount {
			if !stableSince.IsZero() && time.Since(stableSince) >= 30*time.Millisecond {
				return got
			}
			if stableSince.IsZero() {
				stableSince = time.Now()
			}
		} else {
			lastCount = len(got)
			stableSince = time.Time{}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for UI notifications to settle: %d items", len(got))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func captureCharacterization(t *testing.T, s *ChatSession, sessionID string) testutil.ScenarioResult {
	t.Helper()
	result, err := testutil.CaptureScenario(context.Background(), testutil.ScenarioSource{
		Sessions: s.sessStore(),
		Runs:     s.runSvc(),
		Actions:  s.actionSvc(),
	}, sessionID)
	if err != nil {
		t.Fatalf("CaptureScenario: %v", err)
	}
	return result
}

// awaitResumedRun polls until the session's one run leaves "running" AND its
// message count has stopped growing for two consecutive polls, or fails the
// test after a short timeout. A resume triggered outside an active
// DispatchSurfaceTurn call — as completeSurfaceToolApprovalDecision is here,
// matching how a real approval UI calls it after the turn already returned
// its awaiting-approval error — runs on its own goroutine
// (the synchronous path is chosen by the dispatch context's foreground
// marker, which is only present while DispatchSurfaceTurn itself is on the
// stack — plan 522 A2), so the caller has no synchronous signal for when it
// finishes.
//
// The message-count stability check matters and is not defensive padding:
// the run's status can flip to done/failed slightly before its last message
// (the tool result, or the final assistant reply) is visible to a fresh
// read, since pkg/run/supervisor.go writes the terminal status as its own
// last internal step, before returning control to the caller
// (chat_session.go's dispatchUserTurnContent / chat_supervisor_turn.go's
// runResumeTurn), which then takes several more steps before the final
// message actually lands in the transcript table. Stopping at the first
// non-running status alone can read a transcript mid-write.
//
// A second, more serious version of this was chased down via this exact
// helper: under -race with this suite's full concurrent load, a genuine
// SQLite "database table is locked" error on the final appendMessage call
// was being silently discarded by a `_ = ...` call site, permanently
// dropping the run's last message rather than just delaying it — no
// stability window fixes a write that never happens. Root-caused to
// pkg/state/sqlite_driver.go's DSN setting cache=shared on a real on-disk
// file (unneeded there; shared-cache mode is for :memory: databases) which
// produces SQLITE_LOCKED errors that _busy_timeout does not cover, since
// that only retries SQLITE_BUSY. Fixed at the source (cache=shared removed)
// and the swallowed error now logged instead of discarded
// (appendAssistantOutcome). See docs/plan/TUI_FIRST_REFACTOR_PROGRESS.md for the full
// investigation. The stability window here guards the remaining, genuinely
// bounded ordering gap between the status and message writes.
func awaitResumedRun(t *testing.T, s *ChatSession, sessionID string) testutil.ScenarioResult {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var lastCount = -1
	var stableSince time.Time
	for {
		got := captureCharacterization(t, s, sessionID)
		// Only an ended run has settled. One still waiting on the action just
		// decided is about to resume: reading it then caught the transcript
		// before the resumed reply whenever the resume took longer to start
		// than the settle window.
		terminal := len(got.Runs) == 0
		if !terminal {
			switch got.Runs[0].Status {
			case state.RunStatusDone, state.RunStatusFailed, state.RunStatusCancelled:
				terminal = true
			}
		}
		if terminal {
			if len(got.Messages) == lastCount {
				if !stableSince.IsZero() && time.Since(stableSince) >= 30*time.Millisecond {
					return got
				}
				if stableSince.IsZero() {
					stableSince = time.Now()
				}
			} else {
				lastCount = len(got.Messages)
				stableSince = time.Time{}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for resumed run to settle: %+v", got.Runs)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// decideApproval calls completeSurfaceToolApprovalDecision and confirms the
// wait tied to actionID actually cleared, retrying the same decision call if
// not.
//
// This matters and is not defensive padding: completeSurfaceApproval
// discards resumeAfterApproval/resumeAfterDenial's bool return, so a decision
// that lands while ChatSession's in-memory run-phase controller has not yet
// caught up to a wait recorded moments earlier is silently swallowed —
// confirmed reproducible on a small fraction of runs (roughly 1 in 15-30
// under sustained load) even after adding a fixed settle delay before the
// call. A same-decision retry is safe here specifically because it goes
// through ApprovalService.Decide again: when the state read is stale enough
// that Decide still sees the action Pending, it re-runs the whole decide+
// resume path for real rather than hitting the Idempotent short-circuit.
func decideApproval(t *testing.T, s *ChatSession, sessionID, actionID string, decision turn.ToolApprovalDecision) {
	t.Helper()
	// The budget is the resumed run's startup, not a latency assertion: on a
	// loaded machine the run has to be picked up, its tool spawned and its
	// wait row cleared. A machine whose CPU is already spoken for measured
	// over ten seconds here, so the bound is generous on purpose.
	for attempt := 0; attempt < 60; attempt++ {
		if err := s.completeSurfaceToolApprovalDecision(context.Background(), actionID, decision); err != nil {
			t.Fatalf("completeSurfaceToolApprovalDecision (attempt %d): %v", attempt, err)
		}
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			got := captureCharacterization(t, s, sessionID)
			cleared := true
			for _, w := range got.Waits {
				if w.ActionID == actionID {
					cleared = false
				}
			}
			if cleared {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Fatalf("decision on action %s never cleared its wait after retries", actionID)
}

// capturingLLM returns a fixed reply and records the exact messages it was
// called with, so a test can inspect the model-facing form of a turn's
// input — as opposed to what gets persisted, which the other doubles in
// this file don't need to distinguish.
type capturingLLM struct {
	mu       sync.Mutex
	text     string
	received []llm.Message
}

func (m *capturingLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.received = append([]llm.Message(nil), messages...)
	m.mu.Unlock()
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(m.text)})
	return &llm.Result{Message: &msg}, nil
}

func (m *capturingLLM) lastReceived() []llm.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]llm.Message(nil), m.received...)
}

// newTestPNG writes a minimal valid 1x1 PNG to a temp file and returns its
// path — small enough to embed inline, but a real, decodable image so
// llm.ImageFile (which sniffs content type via http.DetectContentType, not
// just the extension) accepts it the same way a real screenshot would.
func newTestPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	path := filepath.Join(t.TempDir(), "probe.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return path
}

func queuePreviewPlainLines(p ComposerPendingInputPreview, termWidth int) []string {
	out := make([]string, 0, 8)
	for _, line := range formatComposerPendingInputPreview(p, termWidth) {
		out = append(out, strings.ReplaceAll(stripANSI(line), "\x1b[K", ""))
	}
	return out
}

func deliveredSteerTranscript(t *testing.T, r *Renderer) []string {
	t.Helper()
	out := []string{}
	for _, block := range r.vm.blocks {
		if block.frame.Kind == FrameUser {
			out = append(out, block.frame.Content)
		}
	}
	return out
}

func exitPlanReviewRequest(t *testing.T, plan string) turn.ToolApprovalRequest {
	t.Helper()
	planFile := filepath.Join(t.TempDir(), "implementation.md")
	if err := os.WriteFile(planFile, []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	return turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
		PlanFilePath:       planFile,
		PlanReviewModels: []turn.PlanReviewModelOption{
			{ID: "row-a", Provider: "anthropic", Model: "claude-opus-4-1", Current: true,
				Endpoint: "https://api.anthropic.com/v1/messages", EndpointTail: "/v1/messages"},
			{ID: "row-b", Provider: "openai", Model: "gpt-5.1",
				Endpoint: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions"},
		},
	}
}

func createTempLog(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatalf("create temp log: %v", err)
	}
	return f
}

// tinyPNG is a real, decodable 1×1 PNG, for fixtures that need an image a turn
// will actually carry. The image ladder reads a file's header before it may send
// its bytes verbatim (pkg/llm.ImagePartWithin), so a signature-only stub — the
// shape these fixtures used to write — is now refused as a truncated file, and
// the attachment degrades to a text note, which changes what the test is about.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode the PNG fixture: %v", err)
	}
	return buf.Bytes()
}

// writeTinyPNG writes tinyPNG at path, for the fixtures that need a file.
func writeTinyPNG(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, tinyPNG(t), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
}

type scriptedApprovalSink struct {
	decisions []turn.ToolApprovalDecision
	requests  []turn.ToolApprovalRequest
	// onPrompt runs while the run waits for the decision, before the
	// decision itself is answered.
	onPrompt func()
}

func (s *scriptedApprovalSink) PromptToolApproval(_ context.Context, req turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
	s.requests = append(s.requests, req)
	if s.onPrompt != nil {
		s.onPrompt()
	}
	idx := len(s.requests) - 1
	if idx >= len(s.decisions) {
		return turn.ToolApprovalDecision{}, fmt.Errorf("unexpected approval prompt %d", idx)
	}
	return s.decisions[idx], nil
}

type fakeSelector struct {
	selects              []string
	selectIdx            int
	selectLabels         []string
	selectOptions        [][]string
	selectDefaults       []string
	inputs               []string
	inputIdx             int
	inputLabels          []string
	confirms             []bool
	confirmIdx           int
	confirmLabels        []string
	multiSelects         [][]int
	multiIdx             int
	multiLabels          []string
	multiOptions         [][]string
	multiDefaults        [][]int
	reviews              []string
	reviewIdx            int
	reviewFacts          [][]turn.StatusFact
	reviewTitles         []string
	failUnexpectedSelect bool
}

// SelectRichTabbed answers the tabbed picker from the same script as SelectRich:
// the tabs are a shape, not a different answer.
func (s *fakeSelector) SelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error) {
	return s.SelectRich(label, items, opts.DefaultIdx)
}

// MultiSelectRichTabbed answers the offers page from the script: the next
// selection of row indices, or — once the script is spent — the rows the page
// opened on, the way pressing Enter on the defaults would.
func (s *fakeSelector) MultiSelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	s.multiLabels = append(s.multiLabels, label)
	options := make([]string, len(items))
	for i, item := range items {
		options[i] = item.Label
	}
	s.multiOptions = append(s.multiOptions, options)
	s.multiDefaults = append(s.multiDefaults, append([]int(nil), opts.Checked...))
	if s.multiIdx >= len(s.multiSelects) {
		return append([]int(nil), opts.Checked...), true, nil
	}
	chosen := s.multiSelects[s.multiIdx]
	s.multiIdx++
	return append([]int(nil), chosen...), true, nil
}

// MultiSelect satisfies the selector contract; the setup drives the tabbed
// form, so this answers the same rows the check boxes opened on.
func (s *fakeSelector) MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error) {
	s.multiLabels = append(s.multiLabels, label)
	return defaultOptions, true, nil
}

func (s *fakeSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	s.selectLabels = append(s.selectLabels, label)
	s.selectOptions = append(s.selectOptions, append([]string(nil), options...))
	s.selectDefaults = append(s.selectDefaults, defaultOption)
	if s.selectIdx >= len(s.selects) {
		if s.failUnexpectedSelect {
			return "", false, fmt.Errorf("unexpected select label %q", label)
		}
		if defaultOption == "" {
			return "", false, nil
		}
		return defaultOption, true, nil
	}
	value := s.selects[s.selectIdx]
	s.selectIdx++
	return value, true, nil
}

func (s *fakeSelector) Input(label string, defaultValue string) (string, bool, error) {
	s.inputLabels = append(s.inputLabels, label)
	if s.inputIdx >= len(s.inputs) {
		return defaultValue, true, nil
	}
	value := s.inputs[s.inputIdx]
	s.inputIdx++
	if value == "" {
		value = defaultValue
	}
	return value, true, nil
}

func (s *fakeSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

// SelectRich answers from the same script as Select: the next scripted
// answer names an item by its label, or by its label and description the way
// a row shows them.
func (s *fakeSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	options := make([]string, len(items))
	for i, item := range items {
		options[i] = item.Label
	}
	s.selectLabels = append(s.selectLabels, label)
	s.selectOptions = append(s.selectOptions, options)
	opensOn := ""
	if defaultIdx >= 0 && defaultIdx < len(items) {
		opensOn = items[defaultIdx].Label
	}
	s.selectDefaults = append(s.selectDefaults, opensOn)
	if s.selectIdx >= len(s.selects) {
		if s.failUnexpectedSelect {
			return -1, false, fmt.Errorf("unexpected select label %q", label)
		}
		return -1, false, nil
	}
	value := s.selects[s.selectIdx]
	s.selectIdx++
	return scriptedItem(items, value)
}

// Review answers with the next scripted action, or the first — saving — when
// the script names none.
func (s *fakeSelector) Review(label string, facts []turn.StatusFact, actions []string, _ int) (int, bool, error) {
	s.reviewTitles = append(s.reviewTitles, label)
	s.reviewFacts = append(s.reviewFacts, facts)
	if s.reviewIdx >= len(s.reviews) {
		return 0, true, nil
	}
	value := s.reviews[s.reviewIdx]
	s.reviewIdx++
	for i, action := range actions {
		if action == value {
			return i, true, nil
		}
	}
	return -1, false, nil
}

// scriptedItem is the item a scripted answer names.
func scriptedItem(items []SelectItem, value string) (int, bool, error) {
	for i, item := range items {
		if item.Label == value || item.Label+" — "+item.Description == value {
			return i, true, nil
		}
	}
	return -1, false, fmt.Errorf("no item %q", value)
}

func (s *fakeSelector) Confirm(label string, defaultValue bool) (bool, bool, error) {
	s.confirmLabels = append(s.confirmLabels, label)
	if s.confirmIdx >= len(s.confirms) {
		return defaultValue, true, nil
	}
	value := s.confirms[s.confirmIdx]
	s.confirmIdx++
	return value, true, nil
}

func newTestOverlay(form state.AskForm) *questionOverlay {
	answers := make([]map[int]bool, len(form.Questions))
	for i := range answers {
		answers[i] = make(map[int]bool)
	}
	otherText := make([]string, len(form.Questions))
	o := &questionOverlay{
		out:       &bytes.Buffer{},
		form:      form,
		answers:   answers,
		otherText: otherText,
	}
	o.syncOtherEditMode()
	return o
}

func sampleForm() state.AskForm {
	return state.AskForm{
		Title: "Pick options",
		Questions: []state.AskQuestion{
			{
				ID: "q1", Prompt: "Pick one",
				Options: []state.AskOption{
					{ID: "A", Label: "Alpha", Description: "first", Recommended: true},
					{ID: "B", Label: "Beta", Description: "second", Preview: "preview-b"},
				},
			},
		},
	}
}

// twoQuestionForm returns a multi-question form used to test tab navigation
// and the submit review view. Single-select, 2 options per question.
func twoQuestionForm() state.AskForm {
	return state.AskForm{
		Questions: []state.AskQuestion{
			{ID: "q1", Prompt: "p1", Options: []state.AskOption{{ID: "x", Label: "X"}, {ID: "y", Label: "Y"}}},
			{ID: "q2", Prompt: "p2", Options: []state.AskOption{{ID: "z", Label: "Z"}, {ID: "w", Label: "W"}}},
		},
	}
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

var allANSIPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func stripAllANSI(s string) string {
	return allANSIPattern.ReplaceAllString(s, "")
}

func ptrInt(v int) *int {
	return &v
}

func useANSI256ColorProfile(t *testing.T) {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
}

func renderToolCardFrame(f Frame) string {
	var out bytes.Buffer
	NewRenderer(&out, &out).renderCompactFrame(f, "tool", "214")
	return out.String()
}

// paintedScreen is the text the painter has on the physical screen: its shadow
// of every row, with styling stripped. Assertions about what the user can see
// belong here rather than on one paint's bytes, because a paint deliberately
// writes nothing for a row that has not changed.
func paintedScreen(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return stripANSI(strings.Join(r.vpPainted, "\n"))
}

func testConfig() appcfg.Root {
	return appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-4o",
		BaseURL:  "https://example.test",
		APIKey:   "secret",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
}

// registerTUISkill installs one skill-derived command so the inline picker has
// something to list; the dynamic registry is process-global, so the test resets
// it back.
func registerTUISkill(t *testing.T, name string) {
	t.Helper()
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	if err := turn.ReplaceDynamicSource("tui-test", []turn.DynamicCommand{{
		Command: turn.Command{
			Name: name, Description: name, Category: turn.SkillCategory,
			AllowedSurfaces: []turn.Surface{turn.SurfaceTUI, turn.SurfaceWebChat},
			Visibility:      turn.VisibilityPublic,
		},
		SkillPath: "/skills/" + name + "/SKILL.md",
		Handler: func(turn.Context, string, []string) turn.Result {
			return turn.Result{}
		},
	}}); err != nil {
		t.Fatalf("ReplaceDynamicSource: %v", err)
	}
}

// rowOfPrimaryText finds the screen row holding needle in the primary render.
func rowOfPrimaryText(t *testing.T, r *Renderer, needle string) int {
	t.Helper()
	for i, line := range r.vpLastRender.lines {
		if strings.Contains(stripANSI(line), needle) {
			return i
		}
	}
	t.Fatalf("no transcript row contains %q in:\n%s", needle, strings.Join(r.vpLastRender.lines, "\n"))
	return -1
}

func fanoutFrameForTest() Frame {
	fs := &fanoutState{
		StepID:  "fanout-1",
		Running: false,
		Tasks: []FanoutTaskState{
			{
				Title: "map the approval flow", AgentID: "task-a", Status: "done",
				ToolTotal:   3,
				RecentTools: []fanoutToolEntry{{Label: "read_file approval.go"}},
			},
			{
				Title: "check the sandbox profile", AgentID: "task-b", Status: "failed",
				Error: "sandbox denied the probe",
			},
			{Title: "not started yet", Status: "waiting"},
		},
	}
	return (&Reducer{}).emitFanoutFrame(fs)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newScrolledJumpToBottomRenderer(t *testing.T) (*Renderer, *bytes.Buffer) {
	t.Helper()
	setForcedTermSize(60, 14)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.BeginBatch()
	for i := 0; i < 40; i++ {
		r.RenderFrame(Frame{Kind: FrameStatus, Content: fmt.Sprintf("transcript row %02d", i)})
	}
	r.EndBatch()
	r.ViewportScroll(-6)
	if r.vpFollow {
		t.Fatal("test setup should leave follow mode")
	}
	return r, &out
}

// rowCellBackgrounds walks one painted row with a single SGR state machine and
// returns the active background sequence of every visible cell. Assertions on
// selection and hover decoration are about what the terminal ends up showing
// per cell, which reading the raw escape soup cannot establish.
func rowCellBackgrounds(line string) []string {
	bg := ""
	var cells []string
	for i := 0; i < len(line); {
		if line[i] == '\x1b' {
			j := escapeSeqEnd(line, i)
			seq := line[i:j]
			switch {
			case sgrIsFullReset(seq), seq == "\x1b[49m":
				bg = ""
			case sgrSetsBackground(seq):
				bg = seq
			}
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		w := lipgloss.Width(string(r))
		for k := 0; k < w && w > 0; k++ {
			cells = append(cells, bg)
		}
		i += size
	}
	return cells
}

// backtrackSelector presses Esc on a page the first backAt[title] times it
// opens, and records every page title it is shown.
type backtrackSelector struct {
	fakeSelector
	backAt map[string]int
	pages  []string
}

func (s *backtrackSelector) page(label string) bool {
	title, _, _ := strings.Cut(label, "\n")
	s.pages = append(s.pages, title)
	if s.backAt[title] > 0 {
		s.backAt[title]--
		return true
	}
	return false
}

func (s *backtrackSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	// Esc on the subagent authorization page (283) steps back like Esc on the
	// rich pages does; the answer given there is not consumed.
	if strings.HasPrefix(label, "Subagents\n") {
		if s.page(label) {
			return "", false, nil
		}
		return s.fakeSelector.Select(label, options, defaultOption)
	}
	s.page(label)
	return s.fakeSelector.Select(label, options, defaultOption)
}

func (s *backtrackSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if s.page(label) {
		return -1, false, nil
	}
	if strings.HasPrefix(label, "Channels\n") {
		return 0, true, nil
	}
	return s.fakeSelector.SelectRich(label, items, defaultIdx)
}

func (s *backtrackSelector) MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error) {
	if s.page(label) {
		return nil, false, nil
	}
	return s.fakeSelector.MultiSelect(label, options, defaultOptions)
}

func (s *backtrackSelector) MultiSelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	if s.page(label) {
		return nil, false, nil
	}
	return s.fakeSelector.MultiSelectRichTabbed(label, items, opts)
}

func (s *backtrackSelector) Confirm(label string, defaultValue bool) (bool, bool, error) {
	if s.page(label) {
		return false, false, nil
	}
	return s.fakeSelector.Confirm(label, defaultValue)
}

func (s *backtrackSelector) Secret(label string, defaultValue string) (string, bool, error) {
	if s.page(label) {
		return "", false, nil
	}
	return s.fakeSelector.Secret(label, defaultValue)
}

func (s *backtrackSelector) Review(label string, facts []turn.StatusFact, actions []string, _ int) (int, bool, error) {
	if s.page(label) {
		return -1, false, nil
	}
	return 0, true, nil
}

// sessionEnv describes the process.Environment a ChatSession under test reads
// through. P2-8 moved Home/Config/Sandbox/SQL/the stores/Runner/Pipe off the
// session and onto the environment, which is now their single owner; the field
// names here match what the session literal used to carry so the fixtures read
// the same way they did before.
type sessionEnv struct {
	Home        string
	Config      appcfg.Root
	Sandbox     *safety.Manager
	SQL         *sql.DB
	MemoryStore *memory.Store
	SessStore   *state.SessionStore
	ActionSvc   *state.ActionService
	Runner      *run.Runner
	Pipe        *hook.AgentPipeline
	RunSvc      *state.RunStore
}

// session builds the ChatSession over the described environment.
//
// A supplied Runner is re-pointed at the environment's Deps, because that is
// the invariant production establishes (process.Open hands the runner
// &Environment.Deps). A fixture that let the two hold separate Deps would pass
// while the real wiring diverged.
func (e sessionEnv) session() *ChatSession {
	env := &process.Environment{
		Root:    e.Home,
		SQL:     e.SQL,
		Sandbox: e.Sandbox,
		Runner:  e.Runner,
		Hooks:   e.Pipe,
		// The zero Deps this wiring always had when no runner supplied one.
		Deps: &run.Deps{},
	}
	if e.Home != "" {
		// process.Open always fills this in, and the environment's reload path
		// refuses to run without it.
		env.ConfigPath = filepath.Join(e.Home, "forebrain.yaml")
	}
	if e.Runner != nil && e.Runner.Deps != nil {
		env.Deps = e.Runner.Deps
	}
	cfg := e.Config
	if env.Deps.Config() == nil {
		env.Deps.SetConfig(&cfg)
	}
	if e.Home != "" {
		env.Deps.Home = e.Home
	}
	if e.MemoryStore != nil {
		env.Deps.MemoryStore = e.MemoryStore
	}
	if e.SessStore != nil {
		env.Deps.SessionStore = e.SessStore
	}
	if e.ActionSvc != nil {
		env.Deps.Actions = e.ActionSvc
	}
	if e.RunSvc != nil {
		// Every production store carries the process owner process.Open
		// stamped on it; the resume claims these tests drive are refused
		// without one.
		if strings.TrimSpace(e.RunSvc.Owner) == "" {
			e.RunSvc.Owner = "tui-test"
		}
		env.Deps.RunRT = e.RunSvc
	}
	if e.Runner != nil {
		e.Runner.Deps = env.Deps
	}
	// One controller, shared: the environment asks it whether a run is active
	// before applying a config reload, while the session asks it the same
	// question through tuiRunActive. Two controllers would disagree, and a
	// reload meant to be deferred would land mid-run.
	if env.Control == nil {
		env.Control = run.NewController()
	}
	return &ChatSession{cards: testStepCards, Env: env, tuiControl: env.Control}
}

// ptrTo publishes a config value into the environment, which owns it by
// pointer.
func ptrTo(v appcfg.Root) *appcfg.Root { return &v }

// test-only readers for a whole configuration document.

// loadDocumentForTest reads a whole configuration document — stored sections
// included — the way appcfg.Load read one before plan 207 narrowed forebrain.yaml
// to its supported keys: parse and normalize, then Load's tail (.env merge,
// ${ENV} expansion, validation). A test that assembles a runtime configuration
// in a file goes through here, because the file itself no longer carries those
// sections.
func loadDocumentForTest(path string) (appcfg.Root, error) {
	root, err := loadPersistedDocumentForTest(path)
	if err != nil {
		return appcfg.Root{}, err
	}
	if err := appcfg.FinishLoad(&root); err != nil {
		return appcfg.Root{}, err
	}
	return root, nil
}

// loadPersistedDocumentForTest is the same read without Load's tail: a ${ENV}
// reference stays a reference, as appcfg.LoadPersisted left it.
func loadPersistedDocumentForTest(path string) (appcfg.Root, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return appcfg.Root{}, err
	}
	return appcfg.ParseRootYAML(body)
}
