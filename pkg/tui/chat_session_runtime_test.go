package tui

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// seedConfigFromFile makes the fixture session run on its home's
// forebrain.yaml: the file is read, YOLO and the launch project's trust are
// applied, the sandbox startup check runs, the runner adopts the result, and
// the environment takes it as the live configuration.
//
// Production has no such path any more (plan 189): a running process adopts a
// changed configuration at the turn boundary, from the state database, and a
// hand-edited file waits for a restart. A fixture has no turn to run and no
// database to compose, so a test that wants a session running on the file it
// just wrote seeds it here — once at construction, or again after rewriting
// the file when the test is about what an application does to a session's own
// state (a preset, a pinned model, a rollback).
func seedConfigFromFile(s *ChatSession) error {
	if s == nil || s.Env == nil {
		return fmt.Errorf("chat session has no environment")
	}
	path := strings.TrimSpace(s.Env.ConfigPath)
	if path == "" {
		return fmt.Errorf("chat session has no config path")
	}
	loaded, err := loadDocumentForTest(path)
	if err != nil {
		return fmt.Errorf("load %s: %w", path, err)
	}
	// The model table is state, not a file section (plan 315): the file
	// contributes everything else, and the rows a fixture gave the environment
	// survive the reload.
	if cfg := s.cfg(); cfg != nil && len(cfg.LLMModels) > 0 {
		loaded.LLMModels = cfg.LLMModels
	}
	safety.ApplyYOLO(&loaded)
	effective := safety.EffectiveConfig(loaded, s.LaunchProject)
	if r := s.runner(); r != nil {
		if err := r.LoadConfig(&effective); err != nil {
			return fmt.Errorf("load runner: %w", err)
		}
	}
	s.Env.AdoptConfig(&effective)
	// AdoptConfig re-reads the file for the raw configuration the project pool
	// derives from, and forebrain.yaml carries only its supported keys (plan
	// 207 §3.6) — the fixture keeps the whole document it just read, which is
	// what this session is meant to run on.
	s.Env.SetRawConfig(loaded)
	s.adoptConfig(&effective)
	if st := s.sessStore(); st != nil {
		st.SetMemoryMode(memory.SessionModeFor(s.cfg()))
	}
	return nil
}

// The second half of the reported bug: three fanout subagents were shown as
// failed on the fanout card, but opening any one of them showed its last
// assistant message and nothing else — the reason it stopped was in the one
// place the user was not looking. The closing frame is tagged with the roster
// key, so it belongs to that subagent's own view, and the fanout card in the
// primary transcript keeps its own account of the same event.
func TestSubagentFailureLandsInItsOwnView(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-plan-1"
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "primary answer"})
	r.RenderFrame(Frame{
		Kind:    FrameError,
		Title:   "subagent failed",
		Content: "the sandbox blocked git grep",
		AgentID: rosterKey,
		Final:   true,
	})

	primary := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if strings.Contains(primary, "the sandbox blocked git grep") {
		t.Fatalf("a subagent's own failure must not be retained on the primary transcript:\n%s", primary)
	}
	vm, ok := r.perAgentVM[rosterKey]
	if !ok || vm == nil {
		t.Fatalf("expected per-agent VM for roster key %q, got %v", rosterKey, r.perAgentVM)
	}
	painted := stripANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "the sandbox blocked git grep") {
		t.Fatalf("the subagent's view must end on why it stopped, got:\n%s", painted)
	}
}

// A terminal error that belongs to no subagent stays global: it is retained on
// the primary transcript and mirrored into whichever subagent view is open.
func TestUnownedErrorStaysGlobal(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.RenderFrame(Frame{Kind: FrameError, Title: "error", Content: "the provider refused the request", Final: true})
	primary := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(primary, "the provider refused the request") {
		t.Fatalf("an unowned error must stay on the primary transcript:\n%s", primary)
	}
}

// The reported bug: a subagent stopped by a usage limit fails the turn that
// dispatched it with the very same sentence. With that subagent's view open,
// the view read "subagent failed: <limit>", its "Worked for" line, and then
// "error: <limit>" again — the turn's error mirrored in as global news the
// view had just shown. The view says it once, from its own ending; the primary
// transcript keeps the turn's error; and an ownerless error saying something
// else does not enter the view either (owner 2026-11-17: the views are
// independent, so the conversation's failures stay in the conversation).
func TestTurnErrorRepeatingSubagentFailureIsNotMirroredTwice(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	red := &Reducer{tracker: NewTracker()}
	render := func(res EventResult) {
		for _, f := range res.Frames {
			r.RenderFrame(f)
		}
	}

	const rosterKey = "subagent-b5133178"
	const limit = "Usage limit reached for this account — available again in 138h 6m, at 2026-10-12 07:08 CST."
	render(red.Reduce(RunStartedMsg{RunID: "run-parent"}))
	render(red.Reduce(SubagentSpawnedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Timestamp: time.Now()}))
	r.SetActiveView(rosterKey)
	render(red.Reduce(SubagentEndedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Status: "failed", Error: limit, Timestamp: time.Now()}))
	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: limit, Timestamp: time.Now()}}))

	paint := func(vm *viewModel) string {
		return stripANSI(strings.Join(renderViewport(vm, 80, 40, 1<<30, DiffThemeDark).lines, "\n"))
	}
	view := paint(r.perAgentVM[rosterKey])
	if !strings.Contains(view, "subagent failed") || !strings.Contains(view, "Worked for") {
		t.Fatalf("the subagent's view must end on its own failure and worked line:\n%s", view)
	}
	if got := strings.Count(view, "Usage limit reached"); got != 1 {
		t.Fatalf("the subagent's view must say the limit once, said it %d times:\n%s", got, view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "Usage limit reached") {
		t.Fatalf("the turn's error must stay on the primary transcript:\n%s", primary)
	}

	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: "config reload failed: bad yaml", Timestamp: time.Now()}}))
	if view := paint(r.perAgentVM[rosterKey]); strings.Contains(view, "config reload failed: bad yaml") {
		t.Fatalf("an ownerless error entered the open subagent view:\n%s", view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "config reload failed: bad yaml") {
		t.Fatalf("an ownerless error must still land on the primary transcript:\n%s", primary)
	}
}

// plans/257: an approval-interrupted subagent's own view closes on the quiet
// stop line carrying its reason, and the turn error the interruption published
// — the same sentence, mirrored in as global news — is not said there twice.
func TestInterruptedSubagentViewSaysItsReasonOnce(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	red := &Reducer{tracker: NewTracker()}
	render := func(res EventResult) {
		for _, f := range res.Frames {
			r.RenderFrame(f)
		}
	}

	const rosterKey = "subagent-int257"
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	render(red.Reduce(RunStartedMsg{RunID: "run-parent"}))
	render(red.Reduce(SubagentSpawnedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Timestamp: time.Now()}))
	r.SetActiveView(rosterKey)
	render(red.Reduce(SubagentEndedMsg{AgentID: rosterKey, AgentType: "general-purpose", TaskID: rosterKey, Status: "interrupted", Error: reason, Timestamp: time.Now()}))
	render(red.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: reason, Timestamp: time.Now()}}))

	paint := func(vm *viewModel) string {
		return stripANSI(strings.Join(renderViewport(vm, 80, 40, 1<<30, DiffThemeDark).lines, "\n"))
	}
	view := paint(r.perAgentVM[rosterKey])
	if !strings.Contains(view, subagentInterruptedLine) {
		t.Fatalf("the subagent's view must close on the interrupted stop line:\n%s", view)
	}
	if strings.Contains(view, "subagent failed") {
		t.Fatalf("a stop is not a failure; the view must not say it failed:\n%s", view)
	}
	if got := strings.Count(view, "approval continuation was interrupted"); got != 1 {
		t.Fatalf("the subagent's view must say the reason once, said it %d times:\n%s", got, view)
	}
	if primary := paint(&r.vm); !strings.Contains(primary, "approval continuation was interrupted") {
		t.Fatalf("the turn's error must stay on the primary transcript:\n%s", primary)
	}
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

// OpenChatSessionWithConfig is a variant of OpenChatSession that accepts a
// pre-loaded config, skipping the redundant loadDocumentForTest() call inside
// openChatSession. Use this when the caller (e.g. the TUI startup flow) has
// already loaded the config via process.Resolve().
func OpenChatSessionWithConfig(ctx context.Context, cfg appcfg.Root) (*ChatSession, error) {
	return openProcessChatSession(ctx, &cfg, "", nil)
}

func (s *ChatSession) sqlDB() *sql.DB {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.SQL
}

func (s *ChatSession) tuiTrack(runID, sessionID string, cancel context.CancelFunc) {
	if s == nil {
		return
	}
	// The turn's runtime connects to the conversation's queue the way
	// ensureTUITurnInputRuntime does, so a steer the test enqueues reaches it.
	rt := s.ensureTUITurnInputRuntime(sessionID)
	ctl := s.tuiController()
	ctl.TrackRuntime(runID, sessionID, cancel, rt)
	s.notifyUI(RunStartedMsg{RunID: runID})
}

func SupportedProviders() []string {
	seen := make(map[string]struct{}, len(providerGroups))
	out := make([]string, 0, len(providerGroups))
	for _, group := range providerGroups {
		for _, choice := range group.Options {
			provider := strings.TrimSpace(choice.Provider)
			if provider == "" {
				continue
			}
			if _, ok := seen[provider]; ok {
				continue
			}
			seen[provider] = struct{}{}
			out = append(out, provider)
		}
	}
	return out
}

func exactCatalogMatch(token string) (llm.Model, bool) {
	needle := strings.ToLower(strings.TrimSpace(token))
	if needle == "" {
		return llm.Model{}, false
	}
	for _, m := range llm.AllModels() {
		if strings.EqualFold(m.ID, needle) || strings.EqualFold(m.APIModel, needle) {
			return m, true
		}
	}
	return llm.Model{}, false
}

func TestCatalogModelsHaveAPIModelWhenMatchedByID(t *testing.T) {
	for _, m := range llm.AllModels() {
		got, ok := exactCatalogMatch(m.ID)
		if !ok {
			t.Fatalf("expected id match for %q", m.ID)
		}
		if got.ID != m.ID {
			t.Fatalf("id=%q model=%+v", m.ID, got)
		}
		if strings.TrimSpace(got.APIModel) == "" {
			t.Fatalf("catalog model %q has blank APIModel", m.ID)
		}
	}
}

// Saving a memory note is something Forebrain Harness does alongside the user's request,
// never the request itself, so refusing it must leave the run alive. The
// overlay's negative row is therefore a denial, and the "n" key reaches it.
func TestMemoryApprovalOverlayRefusalDeniesWithoutCancellingTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		toolName  string
		inputJSON string
		wantLabel string
	}{
		{
			name:      "note",
			toolName:  "memories_add_ad_hoc_note",
			inputJSON: `{"filename":"2026-09-11T08-54-34-superchat-kb.md","note":"# Endpoint"}`,
			wantLabel: "No, don't save this note",
		},
		{
			name:      "read",
			toolName:  "memories_read",
			inputJSON: `{"path":"MEMORY.md"}`,
			wantLabel: "No, continue without reading memory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := withServiceDecisions(turn.ToolApprovalRequest{ToolName: tc.toolName, ToolInputJSON: tc.inputJSON})
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

			plain := stripANSI(strings.Join(func() []string { lines, _ := overlay.buildApprovalContent(80); return lines }(), "\n"))
			if !strings.Contains(plain, tc.wantLabel) {
				t.Fatalf("overlay missing %q:\n%s", tc.wantLabel, plain)
			}
			for _, option := range overlay.options {
				if option.cancel {
					t.Fatalf("memory approval offered a turn-cancelling row: %#v", overlay.options)
				}
			}

			decision, done := overlay.handleKey(parsedKey{kind: rawKeyRune, r: 'n'})
			if !done || !decision.Denied || decision.Cancelled || decision.Approved {
				t.Fatalf("refusal decision = %#v done=%v", decision, done)
			}
			if choice := approvalChoice(&state.Action{Kind: tc.toolName}, decision); choice != "deny" {
				t.Fatalf("refusal choice = %q, want deny", choice)
			}
		})
	}
}

// A declined memory note keeps the run alive, so its card must say the note
// was denied. Reporting a cancel there told the user the whole turn had been
// torn down when Forebrain Harness was already carrying on without the note.
func TestResumeAfterDenialMarksMemoryNoteCardDenied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "memories_add_ad_hoc_note", map[string]any{"filename": "2026-09-11T08-54-34-note.md"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "remember the endpoint")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "note-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{
				Name: "memories_add_ad_hoc_note", Arguments: `{"filename":"2026-09-11T08-54-34-note.md","note":"# Endpoint"}`,
			}},
		),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "memories_add_ad_hoc_note",
		ToolStepID:      "note-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.ToolName != "memories_add_ad_hoc_note" || event.Msg.ToolMeta.Status != "denied" {
			t.Fatalf("notification = %#v", event.Msg)
		}
		action, _, _ := toolDisplayParts(Frame{
			Kind: FrameTool, Title: event.Msg.ToolName, ToolMeta: event.Msg.ToolMeta, Final: true,
		}, "", home)
		if action != "Memory note save denied" {
			t.Fatalf("card action = %q", action)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied memory-note notification")
	}
}

// A refused call never ran, so its card must not report it in the past tense.
// Tools that phrase their own refusal keep it; everything else falls back to
// the same flat verdict the canceled path already used.
func TestToolCardRefusalNeverClaimsTheCallRan(t *testing.T) {
	for _, tc := range []struct {
		title string
		meta  tool.ToolMeta
		want  string
	}{
		{title: "shell", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"command": "rm -rf /tmp/x"}}, want: "Denied"},
		{title: "write_file", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"file_path": "/repo/main.go"}}, want: "Denied"},
		{title: "exit_plan_mode", meta: tool.ToolMeta{Status: "denied"}, want: "Kept planning"},
		{title: "memories_add_ad_hoc_note", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"filename": "note.md"}}, want: "Memory note save denied"},
		{title: "memories_read", meta: tool.ToolMeta{Status: "denied", Input: map[string]any{"path": "MEMORY.md"}}, want: "Memory read denied"},
	} {
		action, _, suffix := toolDisplayParts(Frame{Kind: FrameTool, Title: tc.title, ToolMeta: tc.meta, Final: true}, "", "/repo")
		if action != tc.want {
			t.Fatalf("%s denied action = %q, want %q", tc.title, action, tc.want)
		}
		if tc.want == "Denied" && suffix != "" {
			t.Fatalf("%s denied card kept a suffix %q", tc.title, suffix)
		}
	}
}

// Esc dismisses the prompt, and which refusal that is belongs to the request:
// a memory note or a permission request is declined so the run survives, while
// a request that offers a cancel is still torn down. ctrl+c stays the terminal
// interrupt in every case.
func TestApprovalOverlayEscapeRefusesTheWayTheRequestDoes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		req      turn.ToolApprovalRequest
		wantDeny bool
		wantHint string
	}{
		{
			name:     "memory note",
			req:      turn.ToolApprovalRequest{ToolName: "memories_add_ad_hoc_note", ToolInputJSON: `{"filename":"2026-09-11T08-54-34-note.md","note":"# Note"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "memory read",
			req:      turn.ToolApprovalRequest{ToolName: "memories_read", ToolInputJSON: `{"path":"MEMORY.md"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "request_permissions",
			req:      turn.ToolApprovalRequest{ToolName: "request_permissions", ActionKind: "request_permissions", ToolInputJSON: `{"reason":"inspect"}`},
			wantDeny: true,
			wantHint: "esc to decline",
		},
		{
			name:     "shell",
			req:      turn.ToolApprovalRequest{ToolName: "shell", ToolInputJSON: `{"command":"ls"}`},
			wantDeny: false,
			wantHint: "esc to cancel",
		},
		{
			name:     "exit_plan_mode",
			req:      turn.ToolApprovalRequest{ToolName: "exit_plan_mode", ActionKind: "exit_plan_mode", ToolInputJSON: `{"action":"exit"}`},
			wantDeny: false,
			wantHint: "esc to cancel",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(tc.req), nil)

			decision, done := overlay.handleKey(parsedKey{kind: rawKeyEscape})
			if !done || decision.Denied != tc.wantDeny || decision.Cancelled == tc.wantDeny {
				t.Fatalf("escape decision = %#v done=%v", decision, done)
			}
			interrupt, done := overlay.handleKey(parsedKey{kind: rawKeyCtrlC})
			if !done || !interrupt.Cancelled {
				t.Fatalf("ctrl+c decision = %#v done=%v", interrupt, done)
			}

			lines, _ := overlay.buildApprovalContent(80)
			if plain := stripANSI(strings.Join(lines, "\n")); !strings.Contains(plain, tc.wantHint) {
				t.Fatalf("overlay hint missing %q:\n%s", tc.wantHint, plain)
			}
		})
	}
}

// ---- approval display records: what a surface showed must be replayable ----

// sessionEventsForTest reads a session's display history in cursor order.
func sessionEventsForTest(t *testing.T, runs *state.RunStore, sessionID string) []state.SessionEvent {
	t.Helper()
	page, err := runs.ListSessionEvents(context.Background(), sessionID, 0, 0, 200)
	if err != nil {
		t.Fatalf("ListSessionEvents error: %v", err)
	}
	return page.Events
}

func approvalEventsOfType(t *testing.T, runs *state.RunStore, sessionID, eventType string) []state.SessionEvent {
	t.Helper()
	var out []state.SessionEvent
	for _, e := range sessionEventsForTest(t, runs, sessionID) {
		if strings.TrimSpace(e.Type) == eventType {
			out = append(out, e)
		}
	}
	return out
}

// A canceled plan-mode gate says what was canceled. Without a branch of its own
// it fell through to the generic "the request to run <permission input>" wording,
// which for plan mode is the tool's whole argument JSON - the plan document
// itself - printed back at the user as the thing they had just refused.
func TestPlanModeCancellationNamesTheActionNotItsInputJSON(t *testing.T) {
	for _, tc := range []struct{ tool, want string }{
		{"exit_plan_mode", "You canceled forebrain's request to exit plan mode"},
		{"enter_plan_mode", "You canceled forebrain's request to enter plan mode"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			req := withServiceDecisions(turn.ToolApprovalRequest{
				ToolName: tc.tool, ActionKind: tc.tool, ToolInputJSON: `{"plan":"do the thing"}`,
			})
			decision := turn.ToolApprovalDecision{Cancelled: true}
			got, ok := approvalConfirmationText(req, decision)
			if got != tc.want || ok {
				t.Fatalf("cancel confirmation = %q (%v), want %q (false)", got, ok, tc.want)
			}
			if strings.Contains(got, "do the thing") || strings.ContainsAny(got, "{}") {
				t.Fatalf("the confirmation carried the tool's input JSON: %q", got)
			}
			if line, lineOK := approvalConfirmationLine(req, decision); line != "✗ "+tc.want || lineOK {
				t.Fatalf("confirmation line = %q (%v)", line, lineOK)
			}
		})
	}
}

// The gate is recorded before the overlay is drawn and the answer before the
// line is printed, so a user who answers a prompt and quits - or is interrupted
// while it is open - still finds both in the session's display history.
func TestApprovalSinkPersistsTheGateAndTheCancelThatAnswerIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "plan the work")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{"plan": "do the thing"})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "exit_plan_mode",
		ToolInputJSON: `{"plan":"do the thing"}`,
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("plan the work")),
			llm.AssistantMessage([]llm.ContentPart{llm.Text("thinking")}, llm.ToolCall{
				ID: "call-exit", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{"plan":"do the thing"}`},
			}),
		},
	}))

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, req)
	// The wait row's snapshot is the durable source for the parked call, and the
	// card identity has to survive to the surface for the record to anchor.
	if req.ToolStepID != "call-exit" {
		t.Fatalf("approval request ToolStepID = %q, want the parked call", req.ToolStepID)
	}

	f := newFakeRawSelector(t)
	f.write([]byte{0x1b})
	f.close()

	var out bytes.Buffer
	sink := NewInteractiveApprovalSinkWithTTY(&out, f.rs).WithRecorder(cs)
	decision, err := sink.PromptToolApproval(ctx, *req)
	require.NoError(t, err)
	require.True(t, decision.Cancelled, "esc must cancel a plan-mode gate: %#v", decision)

	gates := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalReq)
	require.Len(t, gates, 1, "the gate the user saw must be recorded exactly once")
	var requested event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(gates[0].Payload, &requested))
	if requested.ActionID != act.ID || requested.ActionKind != "exit_plan_mode" || requested.ToolStepID != "call-exit" {
		t.Fatalf("gate record = %+v", requested)
	}

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1)
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.Decision != string(state.ActionCancelled) || p.ToolStepID != "call-exit" {
		t.Fatalf("resolved record = %+v", p)
	}
	want := "✗ You canceled forebrain's request to exit plan mode"
	if p.Confirmation != want {
		t.Fatalf("confirmation = %q, want %q", p.Confirmation, want)
	}
	if !strings.Contains(stripANSI(out.String()), want) {
		t.Fatalf("the persisted line is not what the terminal showed: %q", out.String())
	}
	// The event id is the one the post-decision publish builds from the action,
	// which is what keeps the two writes one record.
	if !strings.HasSuffix(strings.TrimSpace(resolved[0].ID), ":"+string(state.ActionCancelled)) {
		t.Fatalf("resolved event id = %q", resolved[0].ID)
	}
}

// Asking a second model to review the plan decides nothing: the gate stays open
// and the user answers it again afterwards. The line is still shown, so it is
// still recorded - but under its own id and saying what it is, rather than as a
// resolution with no decision in it.
func TestPlanReviewRequestIsRecordedAsItselfNotAsAResolution(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ActionID: "act-1", ActionKind: "exit_plan_mode", ToolName: "exit_plan_mode", ToolStepID: "call-exit",
	}
	review := turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5"}

	id, reported, ok := approvalDisplayRecord(req.ActionID, req.ActionKind, turn.ToolApprovalDecision{RequestPlanReview: &review}, "")
	require.True(t, ok, "a printed line must have a record")
	if strings.HasPrefix(id, "approval-resolved:") {
		t.Fatalf("a review request claimed a resolution id: %q", id)
	}
	if reported != approvalDisplayDecisionReviewRequested {
		t.Fatalf("review request decision = %q, want %q", reported, approvalDisplayDecisionReviewRequested)
	}
	// The gate is answered afterwards, and that answer is the resolution: its id
	// is the one the post-decision publish builds, so the two writes stay one.
	resolvedID, resolved, ok := approvalDisplayRecord(req.ActionID, req.ActionKind, turn.ToolApprovalDecision{Approved: true}, "")
	require.True(t, ok)
	if resolvedID == id {
		t.Fatalf("the review note and the decision share one record id: %q", id)
	}
	if resolved != string(state.ActionApproved) {
		t.Fatalf("resolution decision = %q", resolved)
	}
}

// Two rows of one provider/model are two reviewers, so asking each of them for
// a review leaves two records rather than one; a selection recorded before ids
// existed keeps the id it has always had.
func TestPlanReviewRequestRecordNamesTheRow(t *testing.T) {
	const actionID = "act-1"
	first := turn.PlanReviewModelOption{ID: "row-1", Provider: "openai", Model: "gpt-5"}
	second := turn.PlanReviewModelOption{ID: "row-2", Provider: "openai", Model: "gpt-5"}

	firstID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &first}, "")
	require.True(t, ok)
	secondID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &second}, "")
	require.True(t, ok)
	if firstID == secondID {
		t.Fatalf("the twin rows share one record id: %q", firstID)
	}
	require.Contains(t, firstID, "row-1")
	require.Contains(t, secondID, "row-2")

	// A selection with no row id — an approval replayed from before ids — keeps
	// the chain it has always had.
	anonymous := turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5"}
	anonymousID, _, ok := approvalDisplayRecord(actionID, "exit_plan_mode", turn.ToolApprovalDecision{RequestPlanReview: &anonymous}, "")
	require.True(t, ok)
	require.Equal(t, "approval-review:"+actionID+":openai:gpt-5", anonymousID)
}

// The record is written by the same function that prints the line, so "shown
// implies recorded" cannot be split by a later confirmFn call site.
func TestApprovalSinkRecordsTheLineBeforeItPrintsIt(t *testing.T) {
	setForcedTermSize(120, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	recorder := &drawProbeApprovalRecorder{out: &out}
	req, decision := exactCommandApproval("go test ./...")

	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).WithRecorder(recorder).printApprovalConfirmation(req, decision)

	if recorder.confirmation == "" {
		t.Fatal("the sink recorded no confirmation")
	}
	if recorder.printedAtRecord {
		t.Fatal("the confirmation was already drawn when it was recorded")
	}
	if !strings.Contains(stripANSI(out.String()), recorder.confirmation) {
		t.Fatalf("recorded %q but printed %q", recorder.confirmation, out.String())
	}
}

// drawProbeApprovalRecorder remembers whether the renderer had already drawn the
// line by the time the sink asked it to persist it.
type drawProbeApprovalRecorder struct {
	out             *bytes.Buffer
	confirmation    string
	printedAtRecord bool
}

func (r *drawProbeApprovalRecorder) RecordApprovalGate(turn.ToolApprovalRequest) {}

func (r *drawProbeApprovalRecorder) RecordApprovalDecision(_ turn.ToolApprovalRequest, _ turn.ToolApprovalDecision, confirmation string) {
	r.confirmation = confirmation
	r.printedAtRecord = strings.Contains(stripANSI(r.out.String()), strings.TrimPrefix(confirmation, "✔ "))
}

// One action, one display record. The recorder writes the answer before the
// action service applies it, and the post-decision publish then writes the same
// id from the stored action: if the status the recorder derived ever drifted
// from the status the action takes, resume would show two records for one
// decision.
func TestApprovalDisplayRecordCollapsesWithThePostDecisionPublish(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       string
		payload    map[string]any
		decision   turn.ToolApprovalDecision
		wantStatus string
	}{
		{"cancel", "exit_plan_mode", map[string]any{"plan": "do the thing"}, turn.ToolApprovalDecision{Cancelled: true}, string(state.ActionCancelled)},
		{"deny", "shell", map[string]any{"command": "ls"}, turn.ToolApprovalDecision{Denied: true}, string(state.ActionDenied)},
		{"approve", "shell", map[string]any{"command": "ls"}, turn.ToolApprovalDecision{Approved: true}, string(state.ActionApproved)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
			require.NoError(t, err)
			defer db.Close()

			actions := newTestActions(t, db)
			runs := &state.RunStore{DB: db}
			run, err := runs.CreateRun(ctx, "s1", "gated work")
			require.NoError(t, err)
			act, err := actions.CreatePending(ctx, "s1", tc.kind, tc.payload)
			require.NoError(t, err)
			require.NoError(t, runs.SetWaitingAction(ctx, run.ID, state.Wait{
				RunID: run.ID, ActionID: act.ID, ToolName: tc.kind, ToolInputJSON: `{"command":"ls"}`,
			}))

			cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
			req := turn.ToolApprovalRequest{
				SessionID: "s1", RunID: run.ID, ActionID: act.ID, ToolName: tc.kind,
				ActionKind: tc.kind, ToolInputJSON: `{"command":"ls"}`, ToolStepID: "call-1",
			}

			cs.RecordApprovalGate(req)
			cs.RecordApprovalDecision(req, tc.decision, "✗ one line")
			require.NoError(t, cs.completeSurfaceApproval(ctx, act.ID, tc.decision, nil))

			resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
			require.Len(t, resolved, 1, "one decision must leave one display record")
			var p event.ApprovalResolvedPayload
			require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
			if p.Decision != tc.wantStatus {
				t.Fatalf("record decision = %q, want %q", p.Decision, tc.wantStatus)
			}
			// The first writer wins the id, so the payload a resume replays is
			// the one carrying the line the user read.
			if p.Confirmation != "✗ one line" || p.ToolStepID != "call-1" {
				t.Fatalf("record = %+v", p)
			}
		})
	}
}

// A subagent's approval is recorded first, so it has to carry the agent that
// owns it: the store keeps the first event for an id, and a record without one
// routes the child's own decision into the conversation view.
func TestSubagentApprovalRecordKeepsItsAgentRouting(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "child work")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "ls"})
	require.NoError(t, err)

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	req := turn.ToolApprovalRequest{
		SessionID: "s1", RunID: run.ID, ActionID: act.ID, ToolName: "shell", ActionKind: "shell",
		ToolInputJSON: `{"command":"ls"}`, AgentID: "subagent-42", SubagentType: "explore",
	}

	cs.RecordApprovalGate(req)
	cs.RecordApprovalDecision(req, turn.ToolApprovalDecision{Approved: true}, "✔ one line")

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1)
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.AgentID != "subagent-42" || p.SubagentType != "explore" {
		t.Fatalf("subagent record lost its routing: %+v", p)
	}
	if p.Confirmation != "✔ one line" {
		t.Fatalf("subagent record lost its confirmation: %+v", p)
	}
	gates := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalReq)
	require.Len(t, gates, 1)
	var requested event.ApprovalRequestedPayload
	require.NoError(t, json.Unmarshal(gates[0].Payload, &requested))
	if requested.AgentID != "subagent-42" {
		t.Fatalf("subagent gate lost its routing: %+v", requested)
	}
}

// An answered AskUserQuestion is display history too: the overlay prints no
// confirmation line and the sink has no decision hook for it, so without its own
// record a resume shows questions that were asked and never that they were
// answered.
func TestAskUserQuestionAnswerIsRecordedAsAnswered(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "ask the user")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", state.AskForm{
		SessionID: "s1",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "which?", Options: []state.AskOption{{ID: "one", Label: "one"}, {ID: "two", Label: "two"}},
		}},
	})
	require.NoError(t, err)
	require.NoError(t, runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "user_interaction",
	}))

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	answer, err := json.Marshal(state.AskAnswer{Answers: []state.AskAnswerItem{{QuestionID: "q1", OptionIDs: []string{"one"}}}})
	require.NoError(t, err)

	require.NoError(t, cs.completeSurfaceApproval(ctx, act.ID, turn.ToolApprovalDecision{
		Approved: true, AskAnswerJSON: string(answer),
	}, nil))

	stored, err := actions.Get(ctx, act.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionAnswered, stored.Status)

	resolved := approvalEventsOfType(t, runs, "s1", event.RunEventApprovalResolved)
	require.Len(t, resolved, 1, "an answered question must be recorded")
	var p event.ApprovalResolvedPayload
	require.NoError(t, json.Unmarshal(resolved[0].Payload, &p))
	if p.Decision != string(state.ActionAnswered) || p.ActionKind != "user_interaction" {
		t.Fatalf("answered record = %+v", p)
	}
	// The overlay drew no line, so a replay must not invent one.
	if p.Confirmation != "" {
		t.Fatalf("answered record invented a confirmation: %q", p.Confirmation)
	}
}

// The live surface already drew the conversation's gate as a tool card and its
// answer as the confirmation line. The notify branches that turn approval events
// into messages must therefore stay subagent-only, or the same decision lands
// twice on screen.
func TestConversationApprovalEventsDoNotNotifyTheSurfaceTwice(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()

	runs := &state.RunStore{DB: db}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	notified := make(chan any, 8)
	cs.PrependUINotify(func(msg any) {
		select {
		case notified <- msg:
		default:
		}
	})

	for _, evt := range []event.RunEvent{
		event.NewRunEvent("approval-requested:act-1", "", "s1", event.RunEventApprovalReq,
			event.ApprovalRequestedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", ToolStepID: "call-1"}, time.Now()),
		event.NewRunEvent("approval-resolved:act-1:cancelled", "", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "cancelled", ToolStepID: "call-1", Confirmation: "✗ You canceled forebrain's request to exit plan mode"}, time.Now()),
	} {
		require.NoError(t, cs.publishRunEvent(ctx, evt))
	}

	select {
	case msg := <-notified:
		if m, ok := msg.(NewMessageMsg); ok {
			t.Fatalf("a conversation approval notified the surface again: %#v", m.Msg)
		}
	case <-time.After(50 * time.Millisecond):
	}
}

// TestForeignSessionEventsStayOffTheScreen pins the event funnel's session
// gate: every event is persisted to its own conversation's log, but only the
// conversation this surface is looking at may paint. Without the gate, a
// process-wide reaper and another conversation's async subagents drew ghost
// cards on whichever screen happened to be open.
func TestForeignSessionEventsStayOffTheScreen(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	sessions := state.NewSessionStore(db, "main")
	require.NoError(t, sessions.Ensure(ctx, "sess-A", "sess-A"))
	require.NoError(t, sessions.Ensure(ctx, "sess-B", "sess-B"))

	var painted atomic.Int32
	cs.PrependUINotify(func(msg any) {
		painted.Add(1)
	})
	// publish sends one subagent_ended through the funnel and returns how
	// many UI messages it painted. No run id: the ending belongs to the
	// conversation, not to one turn (and a fabricated one would violate the
	// events table's run foreign key).
	publish := func(evtID, sessionID string) int32 {
		t.Helper()
		painted.Store(0)
		require.NoError(t, cs.publishRunEvent(ctx, event.NewRunEvent(evtID, "", sessionID,
			event.RunEventSubagentEnded, event.SubagentEndedPayload{
				AgentID: "agent-1", AgentType: "general-purpose", Status: "failed",
			}, time.Now())))
		waitForQueuedNotifications(t, cs)
		return painted.Load()
	}

	// The surface is looking at sess-A: sess-B's ending must stay off the
	// screen while still landing in sess-B's own log.
	cs.SetViewingSession("sess-A")
	if n := publish("ended-b1", "sess-B"); n != 0 {
		t.Fatalf("another conversation's subagent_ended painted %d message(s) on this screen", n)
	}
	bEnded, err := runs.ListSessionEventsOfType(ctx, "sess-B", event.RunEventSubagentEnded, 10)
	require.NoError(t, err)
	require.Len(t, bEnded, 1, "the foreign event must still be persisted to its own session's log")

	// The viewed conversation's own ending paints.
	if n := publish("ended-a1", "sess-A"); n != 1 {
		t.Fatalf("the viewed conversation's subagent_ended must paint once, got %d", n)
	}

	// An unattached surface keeps the old behavior: events paint.
	cs.SetViewingSession("")
	if n := publish("ended-b2", "sess-B"); n != 1 {
		t.Fatalf("an unattached surface must still paint, got %d", n)
	}

	// An event from before any conversation existed has no session to gate on.
	if n := publish("ended-void", ""); n != 1 {
		t.Fatalf("a sessionless event must still paint, got %d", n)
	}
}

// TestForeignToolStepPaintsAcrossSessions pins the session gate on the tool
// step funnel: the hook that observes a turn's tool executions draws their
// cards itself (the canonical event is only persisted alongside), so a turn
// the surface switched away from mid-run would otherwise keep painting its
// tool cards on whichever conversation is open now.
func TestForeignToolStepPaintsAcrossSessions(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	var painted atomic.Int32
	s.PrependUINotify(func(msg any) { painted.Add(1) })

	step := func(evtID string, kind string) tool.StepEvent {
		if kind == tool.StepKindToolParallelStarted {
			return tool.StepEvent{
				Kind: kind, StepID: evtID, ToolName: "read_file",
				Output: map[string]any{"summary": "Read 2 files"},
			}
		}
		return tool.StepEvent{
			Kind: kind, StepID: evtID, ToolName: "read_file",
			Input:  map[string]any{"file_path": "hello.go"},
			Output: map[string]any{"preview_text": "1|package hello", "preview_kind": "file"},
		}
	}
	// send pushes one step through the funnel and returns how many UI
	// messages it painted.
	send := func(sessionID, evtID, kind string) int32 {
		t.Helper()
		painted.Store(0)
		s.notifyToolStepHooks(tool.WithRunID(context.Background(), "run-1"), sessionID, "run-1", "tui", step(evtID, kind))
		waitForQueuedNotifications(t, s)
		return painted.Load()
	}

	// The surface is looking at sess-A: sess-B's tool card and parallel batch
	// summary must both stay off this screen.
	s.SetViewingSession("sess-A")
	if n := send("sess-B", "tool-b1", event.RunEventToolCompleted); n != 0 {
		t.Fatalf("another conversation's tool card painted %d message(s)", n)
	}
	if n := send("sess-B", "batch-b1", tool.StepKindToolParallelStarted); n != 0 {
		t.Fatalf("another conversation's parallel batch summary painted %d message(s)", n)
	}
	// The viewed conversation's own steps paint.
	if n := send("sess-A", "tool-a1", event.RunEventToolCompleted); n != 1 {
		t.Fatalf("the viewed conversation's tool card must paint once, got %d", n)
	}
	if n := send("sess-A", "batch-a1", tool.StepKindToolParallelStarted); n != 1 {
		t.Fatalf("the viewed conversation's parallel batch summary must paint once, got %d", n)
	}
}

// TestSkillCardHeaderIsNotTheReasoningColor pins the two cards apart. A Skill
// card and a "Thought for …" card sit next to each other in almost every turn
// that loads a skill, and both used foreground 147 for their glyph and header —
// so the tint that is supposed to say "this loaded a skill" said nothing.
func TestSkillCardHeaderIsNotTheReasoningColor(t *testing.T) {
	useANSI256ColorProfile(t)
	const reasoning = reasoningHeaderColor
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, "", 50*time.Millisecond))
	header := strings.SplitN(rendered, "\n", 2)[0]
	if !strings.Contains(header, "38;5;"+skillCardHeaderColor) {
		t.Fatalf("skill header is not painted %s:\n%q", skillCardHeaderColor, header)
	}
	if strings.Contains(header, "38;5;"+reasoning) {
		t.Fatalf("skill header reuses the reasoning card's color %s:\n%q", reasoning, header)
	}
	if skillCardHeaderColor == reasoning {
		t.Fatal("the skill tint must not be the reasoning tint")
	}
	// It must also stay distinct from the ordinary tool tint, or the signal is
	// gone in the other direction.
	if skillCardHeaderColor == ordinaryToolHeaderColor {
		t.Fatal("the skill tint must not be the ordinary tool tint")
	}
}

// TestSkillCardOutputMatchesOtherToolOutputBrightness pins the skill body to
// the one foreground every tool's output block uses. It carried an extra Faint
// on top of that block color, which made it the only output in the transcript
// rendered at two levels of dimming.
func TestSkillCardOutputMatchesOtherToolOutputBrightness(t *testing.T) {
	useANSI256ColorProfile(t)
	rendered, _ := renderExplicitSkillStepCard(t, explicitSkillStep(tool.StepKindToolCompleted, "", 50*time.Millisecond))
	_, body, ok := strings.Cut(rendered, "\n")
	if !ok || strings.TrimSpace(stripANSI(body)) == "" {
		t.Fatalf("skill card rendered no output block:\n%q", rendered)
	}
	// \x1b[2m is the faint attribute. Ordinary tool output never carries it.
	if strings.Contains(body, "\x1b[2m") {
		t.Fatalf("skill output is faint; it must read like every other tool's output:\n%q", body)
	}
	var reference bytes.Buffer
	NewRenderer(&reference, &reference).renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "shell",
		Content:  "Loaded from /tmp/skills/review-agent/SKILL.md",
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed"},
	}, "tool", "214")
	_, refBody, refOK := strings.Cut(reference.String(), "\n")
	if !refOK {
		t.Fatalf("reference tool card rendered no output block:\n%q", reference.String())
	}
	if got, want := outputBlockColors(body), outputBlockColors(refBody); got != want {
		t.Fatalf("skill output foreground %q, want the ordinary tool output foreground %q", got, want)
	}
}

// outputBlockColors collects the SGR foreground codes an output block opens its
// lines with, which is what "the same color as the other tool cards" means.
func outputBlockColors(block string) string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(block, "\n"), "\n") {
		code := ""
		if rest, found := strings.CutPrefix(line, "\x1b[38;5;"); found {
			if digits, _, cut := strings.Cut(rest, "m"); cut {
				code = digits
			}
		}
		if !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return strings.Join(out, ",")
}

// A folded read_file card must count logical file lines, not rendered rows:
// the engine reports how many content lines the result holds
// (ToolMeta.ResultLines) and long lines wrap into extra terminal rows at
// narrow widths, which used to be counted as extra file lines.
func TestViewportCollapsedReadFileCountsLogicalLinesNotWrappedRows(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 200; i++ {
		if i%20 == 0 {
			// The engine prefixes every content line with its "N|" gutter;
			// these long lines wrap into several rendered rows.
			body.WriteString(fmt.Sprintf("%d|%s", i, strings.Repeat("x", 300)))
		} else {
			body.WriteString(fmt.Sprintf("%d|line %d", i, i))
		}
		body.WriteByte('\n')
	}
	content := "path: `/repo/big.py`\n\n```python\n" + strings.TrimRight(body.String(), "\n") + "\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "read_file",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName:     "read_file",
			Status:       "completed",
			ResultLines:  200,
			ResultOffset: 0,
			Input: map[string]any{
				"file_path": "/repo/big.py",
				"offset":    float64(0),
				"limit":     float64(220),
			},
		},
	})

	collapsed := renderViewport(&r.vm, 100, 40, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(collapsed.lines, "\n"))
	if !strings.Contains(plain, "197 more lines (click to expand)") {
		t.Fatalf("fold hint must report the engine's remaining logical lines (200-3=197), got:\n%s", plain)
	}
	// The preview shows exactly the first three logical file lines.
	if !strings.Contains(plain, "line 3") {
		t.Fatalf("collapsed preview should show the third logical line:\n%s", plain)
	}
	if strings.Contains(plain, "line 4") {
		t.Fatalf("collapsed preview must stop after three logical lines:\n%s", plain)
	}

	// Expanding shows every logical line and no hint.
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	expanded := renderViewport(&r.vm, 100, 400, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if strings.Contains(expandedPlain, "more lines (click to expand)") {
		t.Fatalf("expanded card must not keep the fold hint:\n%s", expandedPlain)
	}
	if !strings.Contains(expandedPlain, "199| line 199") || !strings.Contains(expandedPlain, "200|") {
		t.Fatalf("expanded card should show the last logical line:\n%s", expandedPlain)
	}
}

// The header range describes the page the engine returned, never the range
// the caller asked for: a limit beyond the 200-line ceiling used to print
// "lines 1-220" for a 200-line page.
func TestToolDisplayHeaderReadFileUsesResultLineFacts(t *testing.T) {
	tests := []struct {
		name        string
		resultLines int
		resultOff   int
		want        string
	}{
		{name: "top of file", resultLines: 200, resultOff: 0, want: "lines 1-200"},
		{name: "paged", resultLines: 200, resultOff: 200, want: "lines 201-400"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := ToolDisplayHeader(Frame{
				Kind:  FrameTool,
				Title: "read_file",
				Final: true,
				ToolMeta: tool.ToolMeta{
					ToolName:     "read_file",
					Status:       "completed",
					ResultLines:  tt.resultLines,
					ResultOffset: tt.resultOff,
					Input: map[string]any{
						"file_path": "/repo/big.py",
						"offset":    float64(tt.resultOff),
						"limit":     float64(220),
					},
				},
			}, "")
			if !strings.Contains(header, tt.want) {
				t.Fatalf("header = %q, want it to contain %q", header, tt.want)
			}
			if strings.Contains(header, "lines 1-220") {
				t.Fatalf("header must not show the requested range: %q", header)
			}
		})
	}
}

// TestPlanReviewRunIsAChildOfTheGatedRun pins that the reviewer's run row is a
// subagent run of the run parked at the exit_plan_mode gate, recorded in the
// conversation: a top-level run under the reviewer's worker session names a
// session that has no row, and the database refuses it.
func TestPlanReviewRunIsAChildOfTheGatedRun(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: ship it.", nil },
	}}
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(context.Background(), "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	runs := &state.RunStore{DB: db}
	gate, err := runs.CreateRun(context.Background(), "session-1", "plan the change")
	if err != nil {
		t.Fatal(err)
	}
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"},
	)
	cs := sessionEnv{
		Home:      home,
		ActionSvc: newTestActions(t, db),
		Runner:    &run.Runner{Deps: (&run.Deps{Home: home, ProjectRoot: home, RunRT: runs}).WithConfig(cfg), SubagentExecutor: executor},
	}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "session-1", RunID: gate.ID})
	// The shared flow reads the plan from the session's own plan file.
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")
	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}

	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, gate.ID, reviewer, nil); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(executor.calls) != 1 || executor.calls[0].superviseRunID == "" {
		t.Fatalf("review must supervise a child run of the gated run, calls = %+v", executor.calls)
	}
	child, err := runs.GetRun(context.Background(), executor.calls[0].superviseRunID)
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentRunID != gate.ID || child.SessionID != "session-1" {
		t.Fatalf("review run = parent %q session %q, want a child of %q in session-1", child.ParentRunID, child.SessionID, gate.ID)
	}
}

// newModelSelectionTestSession builds a characterization-style session whose
// runner is loaded and pinned, with two reasoning-capable providers under
// main, both rows ensured.
func newModelSelectionTestSession(t *testing.T) *ChatSession {
	t.Helper()
	t.Setenv("FOREBRAIN_MODEL_SELECTION_TEST_KEY", "test-key")
	s := newCharacterizationSession(t, nil)
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_MODEL_SELECTION_TEST_KEY}"
	second := s.cfg().LLMModels[0]
	second.ID = "llm-2"
	second.Model = "gpt-other"
	second.Params = appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`)
	s.cfg().LLMModels = append(s.cfg().LLMModels, second)
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	// The pinned runtime follows the file the fixture just wrote.
	require.NoError(t, seedConfigFromFile(s))
	ctx := context.Background()
	for _, sid := range []string{"sess-a", "sess-b"} {
		require.NoError(t, s.sessStore().Ensure(ctx, sid, sid))
	}
	return s
}

func (s *ChatSession) storedSelection(t *testing.T, sid string) state.SessionModelSelection {
	t.Helper()
	sel, ok, err := s.sessStore().SessionModelSelection(context.Background(), sid)
	require.NoError(t, err)
	require.True(t, ok, "session %s has no stored selection", sid)
	return sel
}

func requireRunnerModel(t *testing.T, s *ChatSession, provider, model, effort string) {
	t.Helper()
	sel := run.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, provider, sel.Provider)
	require.Equal(t, model, sel.Model)
	require.Equal(t, effort, sel.Effort)
}

// newSwitchState builds the stream state the main loop switches through.
func newSwitchState(s *ChatSession, sid string) *streamState {
	return &streamState{sessionID: sid, session: s}
}

func TestInteractiveResumeRestoresSessionModelSelection(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// Two pinned sessions and one empty one. sess-a's write comes last, so
	// it is the agent's most recently used model.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-main"}, nil))
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")

	// A → B: B's own stored row is restored exactly, no effort.
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// B → A: the stored selection is restored exactly, effort included.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// A → C: a session with no row of its own opens on the agent's most
	// recently used model (owner 2026-10-23) — not the file default.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-c")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// C → A → C again stays deterministic.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, "sess-c")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
}

// TestNewSessionOpensOnTheLeftConversationsModel pins owner's ruling
// (2026-12-18): /new opens on the model the conversation it was typed in
// runs on, pinned as the new session's own row at /new time. A newer row of
// another conversation — the agent's most recently used one, the reading
// /new used to follow — must not steal the default.
func TestNewSessionOpensOnTheLeftConversationsModel(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// Another conversation chooses a different model later: its row is now
	// the agent's most recently used one.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-main"}, nil))

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-b")
	// Back on sess-a: its own stored choice is restored.
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)

	// The new conversation's row is pinned at /new with sess-a's model and
	// effort — not left to the newest row of the agent.
	row := s.storedSelection(t, res.SessionID)
	require.Equal(t, "gpt-other", row.Model)
	require.Equal(t, "high", row.Effort)
	// The conversations it came from keep their own choices untouched.
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-b").Model)

	// Entering it opens on the inherited model, effort included.
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, res.SessionID)
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-other", "high")
}

// TestNewConversationOpensOnTheLeftConversationsModelAndFooterNamesIt pins
// both halves of owner's ruling (2026-12-18): /new opens on the model the
// conversation it was typed in runs on — pinned as the new session's own row
// at /new time — and the composer footer names exactly that model.
//
// The reading is the left conversation's own model, so it keeps working after
// the user edits the configured default: the third conversation still opens
// on the model the second one runs on, not whatever the configured default
// says now.
func TestNewConversationOpensOnTheLeftConversationsModelAndFooterNamesIt(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// sess-a runs the entry that does not sit at the file's default position.
	for i := range s.cfg().LLMModels {
		if s.cfg().LLMModels[i].Model == "gpt-main" {
			s.cfg().LLMModels[i].Params = appcfg.LLMRequestParams(`{"reasoning":{"effort":"low"}}`)
		}
	}
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	require.NoError(t, seedConfigFromFile(s))
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// setConfiguredDefault is the user's own action on the file — the one
	// thing that may change the configured default.
	setConfiguredDefault := func(model string) {
		at := -1
		for i := range s.cfg().LLMModels {
			if s.cfg().LLMModels[i].Model == model {
				at = i
			}
		}
		require.NotEqual(t, -1, at, "model %s is not configured", model)
		s.cfg().LLMModels[0], s.cfg().LLMModels[at] = s.cfg().LLMModels[at], s.cfg().LLMModels[0]
		require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
		require.NoError(t, seedConfigFromFile(s))
	}
	setConfiguredDefault("gpt-other")
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")

	// The second conversation opens on the model sess-a runs on, and the
	// footer says so. The row is pinned at /new itself — the inheritance is
	// the new session's own choice from the start, not an adoption deferred
	// to its first message.
	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	second := res.SessionID
	require.Equal(t, "gpt-other", s.storedSelection(t, second).Model)
	require.Equal(t, "high", s.storedSelection(t, second).Effort)
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, second)
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "openai/gpt-other", renderer.footer.Model)
	require.Equal(t, "high", renderer.footer.ReasoningEffort)

	// The user then moves the configured default away from it.
	setConfiguredDefault("gpt-main")
	require.Equal(t, "gpt-main", s.cfg().LLMModels[0].Model)

	// A third conversation, opened from the second, still opens on the model
	// the second one runs on — and sess-a keeps its own stored choice.
	res, ok = s.ExecuteSurfaceSlash(ctx, second, "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	third := res.SessionID
	require.Equal(t, "gpt-other", s.storedSelection(t, third).Model)
	switched, _, err = switchStreamSession(ctx, state, renderer, nil, third)
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "openai/gpt-other", renderer.footer.Model)
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model)
}

// TestNewSessionOpensThroughTheSessionEntryPoint pins where the MCP list is
// resolved again: entering a conversation re-resolves it, a model change in
// the middle of a conversation does not.
func TestNewSessionOpensThroughTheSessionEntryPoint(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	var resolves int
	s.Env.Deps.MCPResolve = func(string, string, safety.ProjectContext) (run.MCPServersResolution, error) {
		resolves++
		return run.MCPServersResolution{}, nil
	}

	// /model is not a session opening: the MCP half is replayed from the
	// cache, so no server list is resolved again.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	require.Equal(t, 0, resolves, "a model switch must not re-resolve the MCP list")

	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/new")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	require.Equal(t, 0, resolves, "creating the conversation must not resolve the list by itself")

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, res.SessionID)
	require.NoError(t, err)
	require.True(t, switched)
	require.Greater(t, resolves, 0, "entering a conversation must re-resolve the MCP list")
}

// consentSession is a session that offers the project-servers consent half:
// the entries nobody decided about yet, the answers it was given, and the
// order in which the surface asked and activated.
type consentSession struct {
	*fakeSession
	pending    []projectServerItem
	decided    [][]projectServerItem
	answers    []projectServersAnswer
	reconciles int
	order      []string
}

func (s *consentSession) PendingProjectServers() []projectServerItem {
	return s.pending
}

func (s *consentSession) DecideProjectServers(items []projectServerItem, answer projectServersAnswer) error {
	s.decided = append(s.decided, append([]projectServerItem(nil), items...))
	s.answers = append(s.answers, answer)
	s.order = append(s.order, "decide")
	return nil
}

func (s *consentSession) ReconcileSessionMCP() error {
	s.reconciles++
	return nil
}

func (s *consentSession) ActivateSessionModel(ctx context.Context, sessionID string) (string, error) {
	s.order = append(s.order, "activate")
	return s.fakeSession.ActivateSessionModel(ctx, sessionID)
}

// TestNewSessionAsksForProjectServersBeforeSwitching pins the order of the
// two halves: the project's undecided servers are asked about on one panel
// before the surface enters the target conversation, so the answer is what
// that conversation's own reconcile reads and the allowed server is up in the
// session being entered rather than one session later.
func TestNewSessionAsksForProjectServersBeforeSwitching(t *testing.T) {
	session := &consentSession{
		fakeSession: &fakeSession{},
		pending: []projectServerItem{
			{Kind: projectServerMCP, Name: "stub2", Detail: "runs /tmp/mcpstub", Fingerprint: "fp"},
		},
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &projectServersRecordingSelector{
		answer: projectServersAnswer{Decided: true, Allowed: []bool{true}},
	}
	cmds := newCommandController(session, renderer, selector, nil, t.TempDir())
	state := &streamState{sessionID: "sess-a", session: session}

	handled, _, _, _ := applySlashOutcome(context.Background(), cmds, renderer, nil, state, "/new", "/new", ComposerSubmission{}, SlashOutcome{
		Handled:         true,
		Reply:           "Started a new conversation.",
		SessionChanged:  true,
		SessionSwitched: true,
		SessionID:       "sess-b",
	})
	require.True(t, handled)
	require.Equal(t, 1, selector.reviews, "the panel must be shown exactly once")
	require.Len(t, selector.listed[0], 1)
	require.Equal(t, "runs /tmp/mcpstub", selector.listed[0][0].Detail,
		"the panel must show what the entry would run")
	require.Len(t, session.decided, 1, "the answer must be recorded exactly once")
	require.True(t, session.answers[0].Allowed[0], "the checked entry must be recorded as allowed")
	require.Equal(t, []string{"decide", "activate"}, session.order,
		"the consent must be asked before the conversation is entered")
	require.Equal(t, 0, session.reconciles,
		"the answer is read by the switch's own re-resolution, so no extra reconcile is needed")
}

func TestForkCopiesSessionModelSelection(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// The source never ran /model: its runtime pin has no durable row. The
	// fork must still inherit the live selection.
	requireRunnerModel(t, s, "openai", "gpt-main", "")
	res, ok := s.ExecuteSurfaceSlash(ctx, "sess-a", "/fork")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	target := res.SessionID

	// The fork materialized the source's live selection before copying.
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-a").Model)
	require.Equal(t, "gpt-main", s.storedSelection(t, target).Model)

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-a")
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, target)
	require.NoError(t, err)
	require.True(t, switched)
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// A source with an explicit non-default selection passes it on.
	require.NoError(t, s.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	res, ok = s.ExecuteSurfaceSlash(ctx, "sess-b", "/fork")
	require.True(t, ok)
	require.True(t, res.SessionSwitched)
	require.Equal(t, "gpt-other", s.storedSelection(t, res.SessionID).Model)
	require.Equal(t, "high", s.storedSelection(t, res.SessionID).Effort)
}

// TestFooterNamesWhatAProjectConversationAdoptsBeforeAnyProjectRunner pins the
// second half of the footer fix. A conversation bound to a project runs its
// turns on the project runner, which the pool builds from the live
// configuration on the first turn. Before that happens there is no runner to
// read, and the terminal used to answer from its base runner — loaded at
// process start, so it could name a model no request of this conversation ever
// carried. The answer is what that first turn adopts instead: a conversation
// that never chose follows the agent's most recently used model (owner
// ruling, 2026-10-23), resolved against the live configuration.
//
// The three candidate answers are made to differ on purpose: the most
// recently used model is gpt-other, while this process's base-runner pin and
// the configured default are both gpt-main. Either old reading fails here.
func TestFooterNamesWhatAProjectConversationAdoptsBeforeAnyProjectRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// sess-a picks the non-default entry: it is now the agent's most recently
	// used model, effort included.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	requireRunnerModel(t, s, "openai", "gpt-other", "high")

	// The base runner is then put back on the configured default without
	// writing any session row, so "what this process pinned" and "what the
	// newest row says" are no longer the same answer.
	require.NoError(t, s.runner().SetPrimaryModel("openai", "gpt-main", nil))
	requireRunnerModel(t, s, "openai", "gpt-main", "")

	// The same agent scope the environment's pool resolves projects under.
	s.Env.Deps.AgentName = "main"
	projects := state.NewProjectStore(s.Env.SQL, "main")
	project, err := projects.Create(ctx, state.CreateProjectInput{Name: "footer-adopts", Root: s.home()})
	require.NoError(t, err)
	require.NoError(t, projects.BindSession(ctx, "sess-b", project.ID))

	bound := s.sessionModelState("sess-b")
	require.True(t, bound.Set)
	require.Equal(t, "gpt-other", bound.Model, "the footer must name the model the first turn will adopt")
	require.Equal(t, "high", bound.Effort, "the adopted effort travels with the adopted model")
	s.SetViewingSession("sess-b")
	require.Equal(t, "openai/gpt-other", summarizeComposerModel(s))
}

func TestResumeMissingStoredModelOpensWithWarning(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))

	// Remove the pinned pair from the config; the stored row is now stale.
	s.cfg().LLMModels = s.cfg().LLMModels[:1]
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))
	require.NoError(t, seedConfigFromFile(s))

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := newSwitchState(s, "sess-b")
	switched, warning, err := switchStreamSession(ctx, state, renderer, nil, "sess-a")
	require.NoError(t, err)
	require.True(t, switched)
	// The conversation still opens (on the config default, which always
	// resolves), warns that the next message will be refused, and keeps the
	// row exactly as the user wrote it.
	require.NotEmpty(t, warning, "the staleness must be visible to the user")
	require.Contains(t, warning, "no longer configured")
	require.Contains(t, warning, "/model")
	requireRunnerModel(t, s, "openai", "gpt-main", "")
	require.Equal(t, "gpt-other", s.storedSelection(t, "sess-a").Model, "the stored row must not be rewritten")
	_, err = s.ActivateSessionModel(ctx, "sess-a")
	require.NoError(t, err)
}

func TestModelPersistenceFailureRollsBackRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	// The session row is ensured while the database is still open; the save
	// then fails because the database is closed underneath it. The runner
	// itself does not need the database to rebuild, so the rollback runs.
	db := s.sessStore().DB()
	require.NoError(t, db.Close())

	err := s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil)
	require.Error(t, err)
	// The rollback succeeded, so the outcome is a plain failure — not
	// uncertain, and the runner is back on the previous model.
	require.Equal(t, turn.ModelNotApplied, turn.SelectionApplyOutcome(err))
	requireRunnerModel(t, s, "openai", "gpt-main", "")
}

// TestSwitchFailureKeepsQueuedInputAndSession aborts the switch before any
// outgoing UI state moves: a failed activation must not drop queued input or
// change the active session id.
func TestSwitchFailureKeepsQueuedInputAndSession(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	// Pin the live runtime on the second provider first, so the target's
	// stored choice is not already what the runner runs.
	require.NoError(t, s.SelectModel(ctx, "sess-a", turn.ModelChoice{Provider: "openai", Model: "gpt-other"}, nil))
	// sess-b's stored pair is the first provider's original model id.
	_, err := s.sessStore().SaveSessionModelSelection(ctx, "sess-b", state.SessionModelSelection{
		Provider: "openai", Model: "gpt-main", Effort: "",
	})
	require.NoError(t, err)
	// Remove that pair from the live config: the stored choice is stale.
	s.cfg().LLMModels[0].Model = "gpt-renamed"
	require.NoError(t, appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()))

	state := newSwitchState(s, "sess-a")
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	// Queue input as the live surface would, through the conversation's queue.
	if q := state.sessionQueue(); q != nil {
		q.FollowUp(queueInput(textSubmission("still mine")))
	}
	switched, warning, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	// The stored pair is gone: the conversation still opens — on the config
	// default (always resolvable), so /model stays reachable — warns that the
	// next message will be refused, and the switch still happens.
	require.NoError(t, err)
	require.True(t, switched)
	require.Contains(t, warning, "no longer configured")
	requireRunnerModel(t, s, "openai", "gpt-renamed", "")
	require.Equal(t, "gpt-main", s.storedSelection(t, "sess-b").Model, "the stored row must not be rewritten")
	if q := s.SurfaceInputQueue("sess-a"); q != nil {
		require.False(t, q.Preview().Visible(), "a successful switch still discards queued input")
	}
	require.Equal(t, "sess-b", state.sessionID)
}

// stub usage to keep the llm import referenced when fixtures change shape.
var _ = llm.FormatProviderModel

// crossProcessFixture is two independently loaded runtimes — two Runners, two
// Environments — over one shared home and config file, the way two processes
// see the same installation. Both load before any switch, so each holds its
// own published pin.
type crossProcessFixture struct {
	home    string
	cfgPath string
	cfg     *appcfg.Root
	a       *ChatSession
	b       *ChatSession
}

func writeCrossProcessConfig(t *testing.T, path string, cfg *appcfg.Root) {
	t.Helper()
	require.NoError(t, appcfg.Save(path, *cfg))
}

func newCrossProcessFixture(t *testing.T) *crossProcessFixture {
	t.Helper()
	t.Setenv("FOREBRAIN_CROSS_PROCESS_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: key, BaseURL: "http://m1.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	writeCrossProcessConfig(t, cfgPath, cfg)
	return &crossProcessFixture{home: home, cfgPath: cfgPath, cfg: cfg}
}

// loadRuntime builds one process's runtime: its own Deps over the shared
// home, its own loaded Runner, its own Environment and ChatSession. Loading
// reads the file as it stands, exactly as a process start does.
func (f *crossProcessFixture) loadRuntime(t *testing.T, sessionID string) *ChatSession {
	t.Helper()
	loaded, err := loadDocumentForTest(f.cfgPath)
	require.NoError(t, err)
	loaded.LLMModels = f.cfg.LLMModels
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(f.home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessStore := state.NewSessionStore(db, "main")
	require.NoError(t, sessStore.Ensure(context.Background(), sessionID, sessionID))
	deps := &run.Deps{
		Home:         f.home,
		AgentName:    "main",
		SessionStore: sessStore,
	}
	deps.SetConfig(&loaded)
	env := &process.Environment{Root: f.home, ConfigPath: f.cfgPath, Deps: deps}
	runner := &run.Runner{Deps: env.Deps}
	env.Runner = runner
	require.NoError(t, runner.Load())
	return &ChatSession{cards: testStepCards, Env: env, tuiControl: run.NewController()}
}

// applyFileIn is the user's edit of the shared document: the file is
// rewritten, and the model table the edit names is published to this process
// the way a write path stores it (plan 315: the table is state, never a file
// section).
func (f *crossProcessFixture) applyFileIn(t *testing.T, s *ChatSession, cfg *appcfg.Root) {
	t.Helper()
	writeCrossProcessConfig(t, f.cfgPath, cfg)
	s.cfg().LLMModels = cfg.LLMModels
	require.NoError(t, seedConfigFromFile(s))
	f.cfg = cfg
}

func requireModel(t *testing.T, s *ChatSession, provider, model, effort string) {
	t.Helper()
	sel := run.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, provider, sel.Provider)
	require.Equal(t, model, sel.Model)
	require.Equal(t, effort, sel.Effort)
}

// TestModelChoiceDoesNotLeakToSecondProcess is the headline bug: process A
// switching models must not move process B, any other conversation, or the
// shared configuration file. The choice is a conversation fact — it lives on
// A's session row — so the file stays byte-identical, and B only follows a
// default the user edited into the file itself.
func TestModelChoiceDoesNotLeakToSecondProcess(t *testing.T) {
	f := newCrossProcessFixture(t)
	ctx := context.Background()
	f.a = f.loadRuntime(t, "sess-a")
	f.b = f.loadRuntime(t, "sess-b")
	requireModel(t, f.a, "openai", "gpt-m1", "")
	requireModel(t, f.b, "openai", "gpt-m1", "")

	// B's conversation picks its own model, effort included.
	high := "high"
	require.NoError(t, f.b.SelectModel(ctx, "sess-b", turn.ModelChoice{Provider: "openai", Model: "gpt-m1"}, &high))
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	before, err := os.ReadFile(f.cfgPath)
	require.NoError(t, err)

	// A switches m1 → m2 through the real /model flow.
	require.Equal(t, "Switched to openai/gpt-m2.",
		f.a.ChooseSurfaceSlash(ctx, "sess-a", turn.SlashChoice{Command: "model", Value: "openai/gpt-m2"}).Reply)
	requireModel(t, f.a, "openai", "gpt-m2", "")
	// A's switch is immediately durable for A's own session.
	sel, ok, err := f.a.sessStore().SessionModelSelection(ctx, "sess-a")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "gpt-m2", sel.Model)
	// The row names the configured row the pick chose, not just the pair it
	// carries: two rows of one provider/model are told apart only by the id
	// (plan 261), which is what a later read routes the conversation by.
	require.Equal(t, "llm-2", sel.ModelID)

	// The shared file is byte-identical: this is the channel that used to
	// carry A's pick into every other process, every fresh runner, and every
	// conversation that had not chosen yet.
	after, err := os.ReadFile(f.cfgPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after), "A's /model rewrote the shared config file:\nbefore:\n%s\nafter:\n%s", before, after)
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	// The user then edits the file itself — the one action that may change a
	// configured default. B's own conversation keeps its row; a conversation
	// in B that never chose opens on the agent's most recently used model
	// (owner 2026-10-23): A's switch left gpt-m2 as the newest session row,
	// which is what a fresh conversation follows — the edited file default
	// (gpt-m3) is only the fallback, not the decider.
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	edited := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m3", APIKey: key, BaseURL: "http://m3.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: key, BaseURL: "http://m1.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, edited)
	requireModel(t, f.b, "openai", "gpt-m1", "high")

	fresh := f.loadRuntime(t, "sess-fresh")
	require.NoError(t, func() error { _, err := fresh.ActivateSessionModel(ctx, "sess-fresh"); return err }())
	requireModel(t, fresh, "openai", "gpt-m2", "")
	require.Equal(t, "gpt-m2", fresh.sessionModelState("sess-fresh").Model, "the footer of a conversation that never chose")
}

// TestCrossProcessProviderDetailsStillRefresh pins the other half of the
// contract: a pin is identity, not a frozen provider record. B's credentials
// and base URL refresh from the file on every reload.
func TestCrossProcessProviderDetailsStillRefresh(t *testing.T) {
	f := newCrossProcessFixture(t)
	f.a = f.loadRuntime(t, "sess-a")
	f.b = f.loadRuntime(t, "sess-b")
	requireModel(t, f.b, "openai", "gpt-m1", "")
	require.Equal(t, "http://m1.test/v1", run.PrimaryEndpoint(f.b.runner()))

	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	rotated := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m1", APIKey: "rotated-key", BaseURL: "http://rotated.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, rotated)
	requireModel(t, f.b, "openai", "gpt-m1", "")
	require.Equal(t, "http://rotated.test/v1", run.PrimaryEndpoint(f.b.runner()))

	// Removing B's pair keeps B on the SAME model (the published snapshot's
	// entry) — reload never fails on a missing pin and never switches models
	// either; the conversation that pinned it is refused at its next turn.
	withoutPair := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-m2", APIKey: key, BaseURL: "http://m2.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	f.applyFileIn(t, f.b, withoutPair)
	requireModel(t, f.b, "openai", "gpt-m1", "")
}

// TestCrossProcessAgentSwitchDropsOldPin pins the /agent rule at the
// Environment level: switching a loaded runtime to another primary agent
// adopts that agent's default; the previous agent's pin is not carried in.
func TestCrossProcessAgentSwitchDropsOldPin(t *testing.T) {
	f := newCrossProcessFixture(t)
	key := "${FOREBRAIN_CROSS_PROCESS_TEST_KEY}"
	f.cfg.LLMModels = append(f.cfg.LLMModels, appcfg.LLMModelConfig{
		ID: "llm-review", Provider: "openai", Model: "gpt-review", APIKey: key, BaseURL: "http://review.test/v1",
	})
	f.cfg.Agents.Definitions["reviewer"] = appcfg.AgentDefinition{DefaultModel: "llm-review"}
	writeCrossProcessConfig(t, f.cfgPath, f.cfg)
	f.a = f.loadRuntime(t, "sess-a")
	requireModel(t, f.a, "openai", "gpt-m1", "")

	// ApplyAgent mutates the shared runner's tenant fields and reloads; the
	// pin must follow the new agent's default, not survive as main's.
	require.NoError(t, process.ApplyAgent(f.a.agentSwitchDeps(), appcfg.Summary{ID: "reviewer", WorkspaceRoot: filepath.Join(f.home, "workspace")}))
	requireModel(t, f.a, "openai", "gpt-review", "")
}

var _ = os.Setenv

// The three model/config rollback invariants the process reload path pins in
// pkg/run, mirrored here for the TUI's own reload seam: a failed reload
// leaves the session on its previous config, a rollback failure is visible
// rather than discarded, and a live model selection concurrent with a config
// reload never corrupts the published selection.

func TestApplyConfigFromDiskKeepsServingWhenProvidersEmptied(t *testing.T) {
	t.Setenv("FOREBRAIN_TUI_RELOAD_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	good := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-a",
		APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(cfgPath, good))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := sessionEnv{
		Home: home, SQL: db, SessStore: state.NewSessionStore(db, "main"),
		Config: appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "gpt-a",
			APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
		})},
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	require.NoError(t, seedConfigFromFile(s))
	live := s.cfg()
	require.Equal(t, "gpt-a", live.LLMModels[0].Model)

	// A config whose providers list is emptied parses and passes the startup
	// check, and a reload must not fail on the missing pin either: the runner
	// keeps serving the published snapshot's model (no switch, no torn
	// write). The error lands at the use point — a session that pinned the
	// gone pair is refused at its next turn, where the user can re-choose.
	require.NoError(t, os.WriteFile(cfgPath, []byte("agents:\n  definitions:\n    main: {}\n"), 0o600))
	require.NoError(t, seedConfigFromFile(s))
	require.NotSame(t, live, s.cfg(), "a successful reload adopts the new config pointer")
	sel := run.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, "gpt-a", sel.Model, "the runner keeps serving the snapshot's model")
}

func TestSelectModelConcurrentWithConfigApply(t *testing.T) {
	t.Setenv("FOREBRAIN_TUI_CONCURRENT_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://a.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://b.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(cfgPath, cfg))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := sessionEnv{
		Home: home, SQL: db, SessStore: state.NewSessionStore(db, "main"),
		Config: appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "gpt-a",
			APIKey: "${FOREBRAIN_TUI_RELOAD_TEST_KEY}", BaseURL: "http://a.test/v1",
		})},
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	require.NoError(t, seedConfigFromFile(s))

	var wg sync.WaitGroup
	const rounds = 6
	// Each round writes its own config objects: appcfg.Save normalizes in
	// place, so two goroutines sharing one Root would race inside the save
	// itself — a test bug, not the seam under test.
	newReordered := func() appcfg.Root {
		return appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://b.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: "${FOREBRAIN_TUI_CONCURRENT_TEST_KEY}", BaseURL: "http://a.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}}}
	}
	for range rounds {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = s.SelectModel(context.Background(), "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil)
		}()
		go func() {
			defer wg.Done()
			require.NoError(t, appcfg.Save(cfgPath, newReordered()))
			_ = seedConfigFromFile(s)
		}()
	}
	wg.Wait()
	// Whatever interleaving won, the published selection is a coherent
	// configured pair and the runner still serves.
	sel := run.PrimaryModelSelection(s.runner())
	require.True(t, sel.Set)
	require.Equal(t, "openai", sel.Provider)
	require.Contains(t, []string{"gpt-a", "gpt-b"}, sel.Model)
	require.NotNil(t, s.runner().Agent())
}

// A recovered approval that cannot continue fails its run with one error
// block: publishing the turn error is what draws it, so nothing draws it a
// second time beside it.
func TestFailedRecoveredApprovalDrawsItsErrorOnce(t *testing.T) {
	ctx := context.Background()
	s := newCharacterizationSession(t, nil)
	sessionID := "char-recovered-failure"
	if err := s.sessStore().Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	rn, err := s.runSvc().CreateRun(ctx, sessionID, "continue")
	if err != nil {
		t.Fatal(err)
	}
	act, err := s.actionSvc().CreatePending(ctx, sessionID, "shell", map[string]any{"session_id": sessionID, "command": "ls"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runSvc().SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "shell"}); err != nil {
		t.Fatal(err)
	}
	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	s.failRecoveredApproval(sessionID, act.ID, "approval action failed")

	errorsDrawn := 0
	for _, msg := range rec.awaitStable(t) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindError {
			errorsDrawn++
		}
	}
	if errorsDrawn != 1 {
		t.Fatalf("error blocks drawn = %d, want exactly one", errorsDrawn)
	}
}

// panelLSPControlStub is the control plane the /lsp panel tests drive: it
// records the actions and answers a fixed snapshot.
type panelLSPControlStub struct {
	snapshot  event.LSPSnapshot
	enabled   []string
	restarts  []string
	installs  []string
	recResets int
	err       error
}

func (c *panelLSPControlStub) Snapshot() event.LSPSnapshot { return c.snapshot }
func (c *panelLSPControlStub) Subscribe(func(event.LSPSnapshot)) func() {
	return func() {}
}
func (c *panelLSPControlStub) SetEnabled(serverID string, enabled bool) error {
	c.enabled = append(c.enabled, fmt.Sprintf("%v %s", enabled, serverID))
	return c.err
}
func (c *panelLSPControlStub) Restart(serverID string) error {
	c.restarts = append(c.restarts, serverID)
	return c.err
}
func (c *panelLSPControlStub) Install(context.Context, string, func(string)) error {
	c.installs = append(c.installs, "")
	return c.err
}
func (c *panelLSPControlStub) SetRecommendationListener(func(context.Context, event.LSPRecommendation)) {
}
func (c *panelLSPControlStub) DecideRecommendation(string, event.LSPRecommendationChoice) error {
	return nil
}
func (c *panelLSPControlStub) ResetRecommendations() error {
	c.recResets++
	return c.err
}

// Every /lsp panel action goes through the runner's control plane: without
// one the panel is unavailable, with one the reply is the sentence the panel
// shows, verbatim.
func TestPanelLSPSessionMethods(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	if _, err := s.PanelLSPSnapshot(); err != errPanelUnavailable {
		t.Fatalf("snapshot without control = %v, want errPanelUnavailable", err)
	}
	if _, err := s.PanelSetLSPEnabled("gopls", true); err != errPanelUnavailable {
		t.Fatalf("enable without control = %v", err)
	}
	if _, err := s.PanelRestartLSP("gopls"); err != errPanelUnavailable {
		t.Fatalf("restart without control = %v", err)
	}
	if _, err := s.PanelInstallLSP("gopls"); err != errPanelUnavailable {
		t.Fatalf("install without control = %v", err)
	}
	if _, err := s.PanelResetLSPRecommendations(); err != errPanelUnavailable {
		t.Fatalf("reset without control = %v", err)
	}
	if _, ok := s.SubscribeLSPStatus(); ok {
		t.Fatal("subscribe without control must report false")
	}

	ctl := &panelLSPControlStub{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{{ID: "gopls", Enabled: true, State: event.LSPStateReady, InstallCommand: "go install gopls"}},
	}}
	s = sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()

	snap, err := s.PanelLSPSnapshot()
	require.NoError(t, err)
	require.Equal(t, "/proj", snap.ProjectRoot)

	reply, err := s.PanelSetLSPEnabled("gopls", true)
	require.NoError(t, err)
	require.Equal(t, "Enabled. Diagnostics start with the next edit; the lsp tool appears in new sessions.", reply)
	reply, err = s.PanelSetLSPEnabled("gopls", false)
	require.NoError(t, err)
	require.Equal(t, "Disabled. Its instances in this project have stopped.", reply)
	reply, err = s.PanelRestartLSP("gopls")
	require.NoError(t, err)
	require.Equal(t, "Restarting…", reply)
	reply, err = s.PanelInstallLSP("gopls")
	require.NoError(t, err)
	require.Equal(t, "Installing: go install gopls", reply)
	reply, err = s.PanelResetLSPRecommendations()
	require.NoError(t, err)
	require.Equal(t, "Recommendations are back on.", reply)
	require.Equal(t, []string{"true gopls", "false gopls"}, ctl.enabled)
	require.Equal(t, []string{"gopls"}, ctl.restarts)
	require.Equal(t, 1, ctl.recResets)

	cancel, ok := s.SubscribeLSPStatus()
	require.True(t, ok)
	cancel()
}

// The text fallback of /lsp renders the control plane's snapshot; without a
// control plane it says so.
func TestHandleLSPSlashRendersSnapshot(t *testing.T) {
	home := t.TempDir()
	empty := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	reply, handled := empty.HandleLSPSlash("s1", "cli")
	require.True(t, handled)
	require.Equal(t, "lsp: unavailable", reply)

	ctl := &panelLSPControlStub{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{{ID: "gopls", Enabled: true, State: event.LSPStateReady, Languages: []string{"Go"}}},
	}}
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	reply, handled = s.HandleLSPSlash("s1", "cli")
	require.True(t, handled)
	require.Contains(t, reply, "Language servers 1 configured, 1 enabled")
	require.Contains(t, reply, "gopls")
}

// lspInstallWatchStub is the control plane the install watch drives: it
// hands the subscriber to the test, which feeds it the snapshots an
// install's lifecycle produces.
type lspInstallWatchStub struct {
	panelLSPControlStub
	subscribed   func(event.LSPSnapshot)
	unsubscribed bool
}

func (c *lspInstallWatchStub) Subscribe(fn func(event.LSPSnapshot)) func() {
	c.subscribed = fn
	return func() { c.unsubscribed = true }
}

// Every answer returns the transcript line the spec spells out, and the
// not-now line says when five dismissals turned recommendations off.
func TestDecideLSPRecommendationTexts(t *testing.T) {
	home := t.TempDir()
	rec := event.LSPRecommendation{
		ID: "lsprec-1", ServerID: "gopls", DisplayName: "gopls",
		Languages: []string{"Go", "Go Workspaces"}, TriggerExtension: ".go",
		Mode: "enable", InstallCommand: "go install golang.org/x/tools/gopls@latest",
	}
	newSession := func(snap event.LSPSnapshot) *ChatSession {
		ctl := &lspInstallWatchStub{}
		ctl.snapshot = snap
		return sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	}

	text, err := newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceEnable)
	require.NoError(t, err)
	require.Equal(t, "gopls enabled for Go, Go Workspaces. Diagnostics start with the next edit.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.Equal(t, "Installing gopls: go install golang.org/x/tools/gopls@latest", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceNotNow)
	require.NoError(t, err)
	require.Equal(t, "Not now. No language server will be suggested again in this session.", text)

	disabled := event.LSPSnapshot{RecommendationsDisabled: true}
	text, err = newSession(disabled).DecideLSPRecommendation(rec, event.LSPChoiceNotNow)
	require.NoError(t, err)
	require.Equal(t, "Language server recommendations are now off (dismissed 5 times in a row). Turn them back on in /lsp.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceNever)
	require.NoError(t, err)
	require.Equal(t, "gopls will not be suggested again. /lsp can still enable it.", text)

	text, err = newSession(event.LSPSnapshot{}).DecideLSPRecommendation(rec, event.LSPChoiceDisableAll)
	require.NoError(t, err)
	require.Equal(t, "Language server recommendations are off. Turn them back on in /lsp.", text)

	// Without a control plane there is no line and no decision.
	bare := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	_, err = bare.DecideLSPRecommendation(rec, event.LSPChoiceEnable)
	require.ErrorIs(t, err, errPanelUnavailable)
}

// The install answer decides first and subscribes after, so the watch never
// observes a pre-start snapshot, and every line the install prints and its
// outcome reach the UI: progress as the transient line, the result as one
// frame.
func TestDecideLSPRecommendationInstallReportsDone(t *testing.T) {
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	var got []any
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
	})

	rec := event.LSPRecommendation{
		ID: "lsprec-2", ServerID: "gopls", DisplayName: "gopls",
		Languages: []string{"Go"}, TriggerExtension: ".go", Mode: "install",
		InstallCommand: "go install golang.org/x/tools/gopls@latest",
	}
	text, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.Equal(t, "Installing gopls: go install golang.org/x/tools/gopls@latest", text)
	require.NotNil(t, ctl.subscribed, "the install watch never subscribed")

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"downloading"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"downloading", "linking"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, got, LSPInstallProgressMsg{ServerID: "gopls", Line: "downloading"})
	require.Contains(t, got, LSPInstallProgressMsg{ServerID: "gopls", Line: "linking"})
	require.Contains(t, got, LSPInstallDoneMsg{ServerID: "gopls", Text: "gopls installed and enabled for Go. Diagnostics start with the next edit."})
}

// A failed install reports the failure text the snapshot carries.
func TestDecideLSPRecommendationInstallReportsFailure(t *testing.T) {
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	var got []any
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
	})
	rec := event.LSPRecommendation{ID: "lsprec-3", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"fetching"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", InstallError: "exit status 1: no network"}}})
	waitForQueuedNotifications(t, s)
	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, got, LSPInstallDoneMsg{ServerID: "gopls", Err: "exit status 1: no network"})
}

// installWatchEnv wires a session to a stub control that records delivery
// and unsubscription, with the notify collector attached.
func installWatchEnv(t *testing.T) (*ChatSession, *lspInstallWatchStub, *[]any) {
	t.Helper()
	home := t.TempDir()
	ctl := &lspInstallWatchStub{}
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home, CodeIntelControl: ctl}}}.session()
	var mu sync.Mutex
	got := &[]any{}
	s.PrependUINotify(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		*got = append(*got, m)
	})
	return s, ctl, got
}

// An install that already carries its failure in the first frame the watcher
// sees — it finished between two snapshots, or never truly started — reports
// the failure and unsubscribes without having observed Installing.
func TestInstallWatchFailureWithoutRunningFrame(t *testing.T) {
	s, ctl, got := installWatchEnv(t)
	rec := event.LSPRecommendation{ID: "lsprec-4", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)
	require.NotNil(t, ctl.subscribed, "the install watch never subscribed")

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", InstallError: "exit status 1: no network"}}})
	waitForQueuedNotifications(t, s)
	require.Contains(t, *got, LSPInstallDoneMsg{ServerID: "gopls", Err: "exit status 1: no network"})
	require.True(t, ctl.unsubscribed, "the failure terminal must unsubscribe")

	// The watch is over: later frames change nothing.
	*got = nil
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true}}})
	waitForQueuedNotifications(t, s)
	require.Empty(t, *got)
}

// A first frame that is neither running nor failed keeps the watch waiting:
// the install may simply not have started yet.
func TestInstallWatchQuietFirstFrameKeepsWaiting(t *testing.T) {
	s, ctl, got := installWatchEnv(t)
	rec := event.LSPRecommendation{ID: "lsprec-5", ServerID: "gopls", DisplayName: "gopls", Languages: []string{"Go"}, Mode: "install", InstallCommand: "go install golang.org/x/tools/gopls@latest"}
	_, err := s.DecideLSPRecommendation(rec, event.LSPChoiceInstall)
	require.NoError(t, err)

	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)
	require.Empty(t, *got, "a quiet first frame must not report anything")
	require.False(t, ctl.unsubscribed)

	// The lifecycle that follows still reports normally.
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls", Installing: true, InstallLog: []string{"linking"}}}})
	ctl.subscribed(event.LSPSnapshot{Servers: []event.LSPServerStatus{{ID: "gopls"}}})
	waitForQueuedNotifications(t, s)
	require.Contains(t, *got, LSPInstallProgressMsg{ServerID: "gopls", Line: "linking"})
	require.Contains(t, *got, LSPInstallDoneMsg{ServerID: "gopls", Text: "gopls installed and enabled for Go. Diagnostics start with the next edit."})
}

func (h *fakeSubagentExecutor) PersistSubagentTurn(context.Context, run.SubagentTurn)            {}
func (h *fakeSubagentExecutor) SubagentExecutionStarting(context.Context, string)                {}
func (h *fakeSubagentExecutor) SubagentExecutionEnded(context.Context, run.SubagentExecutionEnd) {}

// TestImageRejectedEventDrawsOneLineAndReplaysTheSame pins the two surfaces of a
// provider image refusal: live, the run event becomes one system line; a second
// observation of the same event (same id) draws nothing, because the store has
// already recorded it; and a resumed session replays exactly that line, since
// live and replay share one sentence builder.
func TestImageRejectedEventDrawsOneLineAndReplaysTheSame(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	const sid = "char-image-rejected"
	if err := s.Env.Deps.SessionStore.Ensure(context.Background(), sid, sid); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)
	// The event row names its run, so the run must exist: one turn's row, the
	// way the surface creates it before a run starts.
	runRecord, err := s.Env.Deps.RunRT.CreateRun(context.Background(), sid, "look at this")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	payload := event.ImageRejectedPayload{
		Code: "image_rejected_by_provider", Provider: "acme", Model: "vision-model", Reason: "unsupported image",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	evt := event.RunEvent{
		ID: "image-rejected:" + runRecord.ID, RunID: runRecord.ID, SessionID: sid,
		Type: event.RunEventImageRejected, Payload: raw, CreatedAt: time.Now().UTC(),
	}
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The same fact observed again — a reconnected surface, a repeated tool-loop
	// refusal — is not a second occurrence.
	if err := s.publishRunEvent(context.Background(), evt); err != nil {
		t.Fatalf("publish again: %v", err)
	}

	var lines []Message
	for _, n := range rec.awaitStable(t) {
		if m, ok := n.(NewMessageMsg); ok && m.Msg.Kind == MsgKindSystem {
			lines = append(lines, m.Msg)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("%d system lines, want exactly one: %+v", len(lines), lines)
	}
	if !strings.Contains(lines[0].Content, "rejected") || !strings.Contains(lines[0].Content, "acme/vision-model") {
		t.Fatalf("line = %q, want it to name what refused", lines[0].Content)
	}
	if !strings.Contains(lines[0].Content, "unsupported image") || !strings.Contains(lines[0].Content, "/model") {
		t.Fatalf("line = %q, want the provider's reason and the way out", lines[0].Content)
	}
	if strings.Contains(lines[0].Content, "[image omitted") {
		t.Fatalf("line = %q: the note that replaced the image belongs to the request, not the UI", lines[0].Content)
	}
	if lines[0].RunID != runRecord.ID {
		t.Fatalf("line run = %q, want the run it belongs to", lines[0].RunID)
	}

	// Replay produces the same message, word for word: one sentence builder.
	replayed, ok := imageRejectedMessage(evt)
	if !ok {
		t.Fatal("the event did not rebuild into a replay message")
	}
	msg, isMsg := replayed.(NewMessageMsg)
	if !isMsg {
		t.Fatalf("replay produced %T, want the same NewMessageMsg the live path drew", replayed)
	}
	if msg.Msg.Kind != lines[0].Kind || msg.Msg.Content != lines[0].Content || msg.Msg.RunID != lines[0].RunID {
		t.Fatalf("replay = %+v\nlive   = %+v", msg.Msg, lines[0])
	}
	// An unrelated event does not become this line: the type is the gate.
	if _, ok := imageRejectedMessage(event.RunEvent{Type: event.RunEventToolCompleted, Payload: raw}); ok {
		t.Fatal("an unrelated event decoded into an image-rejected line")
	}
}

// newConversationRuntimeProject gives the session the one thing a
// conversation's runtime needs: a project of its own under the same agent
// scope the environment's pool resolves projects under.
func newConversationRuntimeProject(t *testing.T, s *ChatSession, name string) state.Project {
	t.Helper()
	s.Env.Deps.AgentName = "main"
	projects := state.NewProjectStore(s.Env.SQL, "main")
	project, err := projects.Create(context.Background(), state.CreateProjectInput{Name: name, Root: s.home()})
	require.NoError(t, err)
	s.ProjectID = project.ID
	return project
}

// TestConversationRunnerFollowsTheBoundProjectRunner pins the read half of
// plans/111: once a conversation is bound to its project's runner — before
// anything is said in it — every session-level runtime read (conversationRunner
// and what the surface looks at, sessionRunner) answers that runner, never the
// environment's own.
func TestConversationRunnerFollowsTheBoundProjectRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	newConversationRuntimeProject(t, s, "convrunner")

	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	bound := s.conversationRunner("sess-x")
	require.NotNil(t, bound)
	require.NotSame(t, s.runner(), bound, "the conversation's runner is its project's, not the environment's own")

	s.SetViewingSession("sess-x")
	require.Same(t, bound, s.sessionRunner())
}

// TestWatchMCPStartupFollowsARunnerChange pins the second half of the watch
// fix: the same session id whose binding changed runners re-arms the MCP watch
// on the new runner. The session-id match alone must not short-circuit it.
func TestWatchMCPStartupFollowsARunnerChange(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	// The pool the first watch builds reads the agent scope at creation time,
	// so the fixture names the agent before anything touches the pool.
	s.Env.Deps.AgentName = "main"

	// Unbound: the watch falls back to the environment's own runner.
	s.WatchMCPStartup("sess-x")
	require.Same(t, s.runner(), s.mcpWatchRunner)

	newConversationRuntimeProject(t, s, "watchchange")
	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	bound := s.conversationRunner("sess-x")
	require.NotSame(t, s.runner(), bound)

	s.WatchMCPStartup("sess-x")
	require.Same(t, bound, s.mcpWatchRunner, "the watch must follow the conversation's runner change")
}

// bindOrderSession records when the switch path binds the conversation's
// runtime and when it arms the MCP watch. Embedding the real session satisfies
// the Session interface; the two overrides only record.
type bindOrderSession struct {
	*ChatSession
	calls []string
}

func (b *bindOrderSession) BindConversationRuntime(ctx context.Context, sessionID string) error {
	b.calls = append(b.calls, "bind:"+sessionID)
	return nil
}

func (b *bindOrderSession) WatchMCPStartup(sessionID string) {
	b.calls = append(b.calls, "watch:"+sessionID)
}

// TestSwitchStreamSessionBindsBeforeWatching pins the order the switch path
// brings a conversation's runtime up: bind first — the runner exists and its
// servers are starting — then point the MCP watch at it. Both exactly once.
func TestSwitchStreamSessionBindsBeforeWatching(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()

	rec := &bindOrderSession{ChatSession: s}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	state := &streamState{sessionID: "sess-a", session: rec}
	switched, _, err := switchStreamSession(ctx, state, renderer, nil, "sess-b")
	require.NoError(t, err)
	require.True(t, switched)

	require.Equal(t, []string{"bind:sess-b", "watch:sess-b"}, rec.calls,
		"the conversation's runtime must be bound before the MCP watch is armed")
}

// TestPanelMCPInventoryReadsTheConversationRunner pins where the /mcp panel's
// inventory comes from: the conversation's runner. The environment's own runner
// hosts none (plans/111), so an inventory read from it would be empty however
// much the project's runner serves.
func TestPanelMCPInventoryReadsTheConversationRunner(t *testing.T) {
	s := newModelSelectionTestSession(t)
	ctx := context.Background()
	t.Cleanup(s.Env.CloseRunnerPool)
	// A shared entry every project runner inherits; the fixture's base runner
	// was built without it.
	s.Env.Deps.Config().Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{{
		Name: "global-srv", Transport: "stdio", Command: "/usr/bin/true",
	}}

	newConversationRuntimeProject(t, s, "panelinv")
	require.NoError(t, s.BindConversationRuntime(ctx, "sess-x"))
	s.SetViewingSession("sess-x")

	require.Empty(t, s.runner().MCPServers, "contrast: the environment's own runner hosts no MCP servers")
	inv, err := s.PanelMCPInventory()
	require.NoError(t, err)
	require.NotNil(t, inv.Entry("global-srv"), "the panel's inventory comes from the conversation's runner")
}

// escalatedShellCall builds the assistant message that asks for one
// escalated shell call — the approval gate every refusal test here lands on.
func escalatedShellCall(callID string) llm.Message {
	toolArgs, err := json.Marshal(map[string]string{
		"command": "echo hi", "description": "probe",
		"sandbox_permissions": "require_escalated", "justification": "characterization test",
	})
	if err != nil {
		panic(err)
	}
	return llm.AssistantMessage(nil, llm.ToolCall{
		ID: callID, Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: string(toolArgs)},
	})
}

// A refusal without words (plan 129) records the refusal on the parked call
// and stops the turn: the transcript keeps the assistant tool_calls row with
// a RejectedStopText result beside it — nothing is stripped — the run ends
// cancelled, and the model is never asked anything else.
func TestCharacterizationRefusalWithoutWordsStopsTheTurn(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	sessionID := "char-reject-stop"
	s.SetToolApprovalSink(&scriptedApprovalSink{
		decisions: []turn.ToolApprovalDecision{{Cancelled: true}},
	})
	toolCallMsg := escalatedShellCall("call-1")
	llmDouble := &steerInjectingLLM{results: []*llm.Result{{Message: &toolCallMsg}}}
	restore := run.SetLLMOverrideForTest(llmDouble)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil (the refusal ends the turn inside the dispatch)", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusCancelled {
		t.Fatalf("Runs = %+v, want exactly 1 cancelled run (the refusal stopped the turn)", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d and no model reply behind them: %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if got.Messages[2].Content != tool.RejectedStopText {
		t.Fatalf("refused call result = %q, want RejectedStopText (RepairDanglingToolResults must keep the assistant row it answers)", got.Messages[2].Content)
	}
}

// A refusal with words refuses that one call and keeps the turn going (plan
// 129): the refusal result carries the user's words, the model answers after
// it, and the run completes.
func TestCharacterizationRefusalWithWordsContinuesTheTurn(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	s.runner().ProjectRoot = s.home()
	sessionID := "char-reject-words"
	s.SetToolApprovalSink(&scriptedApprovalSink{
		decisions: []turn.ToolApprovalDecision{{Denied: true, DenyReason: "use echo instead"}},
	})
	final := llm.AssistantMessage([]llm.ContentPart{llm.Text("skipped it as asked")})
	toolCallMsg := escalatedShellCall("call-1")
	llmDouble := &steerInjectingLLM{results: []*llm.Result{
		{Message: &toolCallMsg},
		{Message: &final},
	}}
	restore := run.SetLLMOverrideForTest(llmDouble)
	t.Cleanup(restore)
	if err := s.runner().Load(); err != nil {
		t.Fatalf("Runner.Load: %v", err)
	}

	dispatchErr := s.DispatchSurfaceTurn(context.Background(), turn.TurnSubmission{
		SessionID: sessionID,
		UserText:  "run echo hi with escalated permissions",
	})
	if dispatchErr != nil {
		t.Fatalf("DispatchSurfaceTurn = %v, want nil", dispatchErr)
	}

	got := awaitResumedRun(t, s, sessionID)
	if len(got.Runs) != 1 || got.Runs[0].Status != state.RunStatusDone {
		t.Fatalf("Runs = %+v, want exactly 1 done run (the refusal continues the turn)", got.Runs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	if len(got.Messages) != len(wantRoles) {
		t.Fatalf("Messages = %d, want %d: %+v", len(got.Messages), len(wantRoles), got.Messages)
	}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Fatalf("Messages[%d].Role = %q, want %q (full transcript: %+v)", i, got.Messages[i].Role, want, got.Messages)
		}
	}
	if want := tool.RejectionText(false, "use echo instead"); got.Messages[2].Content != want {
		t.Fatalf("refused call result = %q, want %q", got.Messages[2].Content, want)
	}
	if got.Messages[3].Content != "skipped it as asked" {
		t.Fatalf("Messages[3].Content = %q, want the model's post-refusal answer", got.Messages[3].Content)
	}
}

// The No row is an input field (plan 129): n opens its editor, and what Enter
// submits depends on whether anything was written — the primary agent's empty
// refusal stops the turn, a written one refuses that call alone, a subagent's
// empty refusal denies its own call and carries on. Esc is the refusal
// without words wherever the editor is open.
func TestApprovalOverlayNoRowRefusalSemantics(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}

	// Empty Enter on the primary agent's No row: refuse without words.
	decision, err := runOverlayWithKeys(t, req, []byte{'n', '\r'})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("empty refusal = %+v err=%v, want cancelled without words", decision, err)
	}
	// Written Enter: refuse that one call with the words attached.
	decision, err = runOverlayWithKeys(t, req, []byte{'n', 'u', 's', 'e', ' ', 'e', 'c', 'h', 'o', '\r'})
	if err != nil || !decision.Denied || decision.Cancelled || decision.DenyReason != "use echo" {
		t.Fatalf("written refusal = %+v err=%v, want denied with the words", decision, err)
	}
	// Esc in the editor: the refusal without words.
	decision, err = runOverlayWithKeys(t, req, []byte{'n', 0x1b})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("esc refusal = %+v err=%v, want cancelled without words", decision, err)
	}

	// A subagent's own gate: the empty refusal denies its call and the
	// subagent carries on; Esc aborts it.
	subReq := req
	subReq.AgentID = "agent-7"
	subReq.SubagentType = "explore"
	decision, err = runOverlayWithKeys(t, subReq, []byte{'n', '\r'})
	if err != nil || !decision.Denied || decision.Cancelled || decision.DenyReason != "" {
		t.Fatalf("subagent empty refusal = %+v err=%v, want a wordless denial", decision, err)
	}
	decision, err = runOverlayWithKeys(t, subReq, []byte{'n', 0x1b})
	if err != nil || decision.Denied || !decision.Cancelled {
		t.Fatalf("subagent esc = %+v err=%v, want cancelled (the subagent stops)", decision, err)
	}
}

// keep planning requires words (plan 129): an empty Enter submits nothing and
// stays in the editor, a written Enter denies with them, and Esc in the editor
// is the refusal without words that stops the turn.
func TestApprovalOverlayKeepPlanningRequiresWords(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "exit_plan_mode", ToolInputJSON: `{}`}

	// Enter on "No, keep planning" opens the editor; an empty Enter keeps it
	// open — done=false, no decision.
	f := newFakeRawSelector(t)
	out := &strings.Builder{}
	overlay := newApprovalOverlay(context.Background(), out, f.rs, withServiceDecisions(req), nil)
	decision, done := overlay.handleKey(parsedKey{kind: rawKeyRune, r: '3'})
	if done || decision.Denied || decision.Cancelled {
		t.Fatalf("keep planning opened with decision=%+v done=%v", decision, done)
	}
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEnter})
	if done || decision.Denied || decision.Cancelled {
		t.Fatalf("empty enter must not submit: decision=%+v done=%v", decision, done)
	}
	if overlay.feedback != feedbackPlanDeny {
		t.Fatalf("feedback kind = %v, want the editor still open", overlay.feedback)
	}
	// Words, then Enter: the denial carries them.
	for _, r := range "write tests first" {
		overlay.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !decision.Denied || decision.DenyReason != "write tests first" {
		t.Fatalf("written enter = %+v done=%v, want denied with the words", decision, done)
	}

	// Esc in the editor stops the turn without words.
	overlay = newApprovalOverlay(context.Background(), out, f.rs, withServiceDecisions(req), nil)
	overlay.handleKey(parsedKey{kind: rawKeyRune, r: '3'})
	decision, done = overlay.handleKey(parsedKey{kind: rawKeyEscape})
	if !done || decision.Denied || !decision.Cancelled {
		t.Fatalf("editor esc = %+v done=%v, want cancelled without words", decision, done)
	}
}

// The No row renders as its label alone until selected; selected, it shows
// the invitation its editor opens with (plan 129), and the empty editor shows
// the same placeholder dimmed as its field.
func TestApprovalOverlayNoRowShowsThePlaceholder(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "\n  3. No\n") {
		t.Fatalf("the unselected No row must read as its label alone:\n%s", plain)
	}
	if strings.Contains(plain, approvalRefusalPlaceholder) {
		t.Fatalf("the placeholder belongs to the selected row only:\n%s", plain)
	}

	overlay.cursor = feedbackInputChoiceIndex(overlay.options)
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "No "+approvalRefusalPlaceholder) {
		t.Fatalf("the selected No row must show the invitation:\n%s", plain)
	}

	// The open editor states the same invitation as its empty field.
	overlay.enterFeedbackMode(feedbackRefusal)
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "> "+approvalRefusalPlaceholder) {
		t.Fatalf("the empty editor must show the placeholder:\n%s", plain)
	}
}

// The level the user picked on the picker's second screen travels with the
// decision: the surface names it on the review it dispatches, so the reviewer
// runs at that level rather than at whatever the row configures. The hand-off
// reply carries it the same way.
func TestExitPlanReviewPickerPassesTheEffortItChose(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: rework.", nil },
	}}
	cs, actions := newReviewRunSession(t, executor)
	ctx := context.Background()
	// The action has to name the conversation whose plan file the fixture
	// wrote, and that conversation needs a session row for the action's
	// foreign key.
	if err := state.NewSessionStore(actions.DB, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	act, err := actions.CreatePending(ctx, "session-1", "exit_plan_mode", map[string]any{"session_id": "session-1"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	// No row id: the fixture configures its models as a pre-table list, whose
	// ids are generated, so the pair is what names the row here.
	selection := turn.PlanReviewModelOption{Provider: "anthropic", Model: "claude-sonnet-4"}
	if err := cs.completeSurfacePlanReviewRequest(ctx, act.ID, selection, "xhigh"); err != nil {
		t.Fatalf("completeSurfacePlanReviewRequest: %v", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("subagent calls=%d want 1", len(executor.calls))
	}
	override, ok := run.SubagentModelOverrideFromContext(executor.calls[0].ctx)
	if !ok {
		t.Fatal("the review dispatched no model override")
	}
	if override.Effort != "xhigh" {
		t.Fatalf("override effort=%q, want the level the picker chose", override.Effort)
	}
	if override.Provider != "anthropic" || override.Model != "claude-sonnet-4" {
		t.Fatalf("override model=%s/%s, want the reviewer the picker chose", override.Provider, override.Model)
	}

	// The hand-off reply carries the same level: it is what the executor
	// subagent is dispatched under after the approval.
	handOff := handOffModelOf(&turn.PlanReviewModelOption{ID: "row-3", Provider: "openai", Model: "gpt-4o"}, "medium")
	if handOff == nil || handOff.Effort != "medium" || handOff.ID != "row-3" {
		t.Fatalf("hand-off model=%#v, want the row with the picked level", handOff)
	}
	if bare := handOffModelOf(&turn.PlanReviewModelOption{ID: "row-3", Provider: "openai", Model: "gpt-4o"}, ""); bare.Effort != "" {
		t.Fatalf("hand-off without a level = %q, want the empty one", bare.Effort)
	}
}

// A queued peer note waiting its turn rides the in-process agent-message
// element, and the queue preview shows the letter's own words — never the
// element the model will read. The body stays within the preview's line
// limit, so what is asserted on is the preview, not its ellipsis.
func TestQueuePreviewUnwrapsAgentMessageSteer(t *testing.T) {
	envelope := "<agent-message from=\"subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f\">\nplease review the probe report\n</agent-message>"
	lines := queuePreviewPlainLines(ComposerPendingInputPreview{PendingSteers: []string{envelope}}, 100)
	rendered := strings.Join(lines, "\n")
	if strings.Contains(rendered, "<agent-message") {
		t.Fatalf("queue preview kept the agent-message markup:\n%s", rendered)
	}
	if !strings.Contains(rendered, "please review the probe report") {
		t.Fatalf("queue preview dropped the letter's words:\n%s", rendered)
	}
}

// TestDeleteConfiguredModelRefusesTheDefaultAndRemovesTheRest drives /model's
// Remove capability against a real model table (plan 345): the row an agent
// defaults to and the row a setting pins are both refused with a sentence the
// surface says, the rows survive, the configuration keeps composing either
// way, an unreferenced row is removed, and a second to remove of the same id says
// it is gone.
func TestDeleteConfiguredModelRefusesTheDefaultAndRemovesTheRest(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte("gateway:\n  http_addr: 127.0.0.1:9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state", "forebrain.state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	models := &state.LLMModelStore{DB: db}
	kept, err := models.Create(ctx, state.LLMModel{Provider: "openai", Model: "gpt-main", BaseURL: "https://api.openai.com", APIPath: "/v1/chat/completions"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := models.Create(ctx, state.LLMModel{Provider: "deepseek", Model: "r1", BaseURL: "https://api.deepseek.com", APIPath: "/v1/chat/completions"})
	if err != nil {
		t.Fatal(err)
	}
	process.InstallConfigSectionValidator(cfgPath, db)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	env := &process.Environment{Root: home, SQL: db}
	env.ConfigPath = cfgPath
	session := &ChatSession{cards: testStepCards, Env: env}

	defaultSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}}}`)
	if err := session.UpdateConfigSection(ctx, "agents", defaultSeed); err != nil {
		t.Fatalf("the seed must be a definition the loader accepts: %v", err)
	}

	// The row main runs on is refused, and stays.
	reply, err := session.DeleteConfiguredModel(ctx, kept.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is the default model of main; choose another default first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, kept.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}

	// A row that is both an agent's default and a pinned setting says both
	// clauses in one sentence — the case the branch audit found Error()
	// dropping the pins from.
	bothSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}},"plan_reviewer":{"model":"` + kept.ID + `"}}`)
	if err := session.UpdateConfigSection(ctx, "agents", bothSeed); err != nil {
		t.Fatalf("the both-case seed must be a configuration the loader accepts: %v", err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, kept.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is the default model of main and is referenced by plan review; point those settings elsewhere first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, kept.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}

	// A row a built-in subagent type pins is refused too: the loader requires
	// that reference to resolve, so removing the row would leave the composed
	// configuration refused.
	pinnedSeed := json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"` + kept.ID + `"}},"subagent_models":{"explore":{"model":"` + other.ID + `"}}}`)
	if err := session.UpdateConfigSection(ctx, "agents", pinnedSeed); err != nil {
		t.Fatalf("the pin must be a row the loader resolves: %v", err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, other.ID)
	if err != nil {
		t.Fatalf("a refused delete is a reply, not an error: %v", err)
	}
	if want := "it is still referenced by subagent explore; point those settings elsewhere first"; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, other.ID); err != nil {
		t.Fatalf("the refused row must survive: %v", err)
	}
	if _, err := env.ComposedPersistedConfig(ctx); err != nil {
		t.Fatalf("the configuration must still compose: %v", err)
	}
	if err := session.UpdateConfigSection(ctx, "agents", defaultSeed); err != nil {
		t.Fatalf("clear the pin: %v", err)
	}

	// A row nothing references is removed, and the reply names it the way the
	// picker had.
	third, err := models.Create(ctx, state.LLMModel{Provider: "anthropic", Model: "claude-x", BaseURL: "https://api.anthropic.com", APIPath: "/v1/messages"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err = session.DeleteConfiguredModel(ctx, third.ID)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if want := "Removed " + llm.FormatProviderModelDisplay(third.Provider, third.Model) + "."; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if _, err := models.Get(ctx, third.ID); !errors.Is(err, state.ErrLLMModelNotFound) {
		t.Fatalf("the row after the delete = %v, want ErrLLMModelNotFound", err)
	}

	// The same Remove again reports the row as gone rather than failing.
	reply, err = session.DeleteConfiguredModel(ctx, third.ID)
	if err != nil {
		t.Fatalf("an already-gone row is a reply, not an error: %v", err)
	}
	if want := "This model is no longer configured."; reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
}

// A gate the user cancelled is a cancel, not a refusal: the action's own status
// says so, and the reason the cancel wrote ("cancelled") is the engine's
// fallback word, never the user's. Recording it as a denial with that word as
// feedback is what made the card outlive the confirmation line that already
// said the same thing.
func TestCancelledApprovalCardIsACancelWithNoWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	if _, err := actions.Cancel(ctx, actionID, "cancelled"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, actionID)
	select {
	case got := <-toolCards:
		if got.ToolMeta.Status != "canceled" {
			t.Fatalf("cancelled gate card status = %q, want canceled", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("the cancel's fallback word leaked into the card as the user's words: %q", got.ToolMeta.DenyFeedback)
		}
		if got.Content != testStoppedCallBody {
			t.Fatalf("a cancelled card carries the shared stopped sentence, got %q", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the cancelled card")
	}
}

// A cancelled question is the one gate whose card is not wordless: the ask's
// refusal body is what it asked, and it is the card the runtime records for
// the call and the replay draws ("User declined to answer questions" over
// the questions). The question overlay prints no confirmation line, so a
// canceled card with no words — which the reducer drops — left the live
// transcript with nothing but "Worked for" after an Esc, while a resume of
// the same session drew the declined card.
func TestCancelledAskKeepsTheRefusalCardTheRuntimeRecords(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	actions := newTestActions(t, db)
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	form := state.AskForm{Kind: "user_interaction", SessionID: "session-1", Questions: []state.AskQuestion{{
		ID: "q1", Prompt: "Which database?",
		Options: []state.AskOption{{ID: "a", Label: "Postgres"}, {ID: "b", Label: "MySQL"}},
	}}}
	act, err := actions.CreateAsk(ctx, form)
	if err != nil {
		t.Fatalf("CreateAsk: %v", err)
	}
	if _, err := actions.Cancel(ctx, act.ID, "cancelled"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	args, err := json.Marshal(map[string]any{"questions": []map[string]any{{
		"id": "q1", "header": "DB", "prompt": "Which database?",
		"options": []map[string]any{{"id": "a", "label": "Postgres"}, {"id": "b", "label": "MySQL"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{}
	if err := json.Unmarshal(args, &input); err != nil {
		t.Fatal(err)
	}
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "user_interaction",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "user_interaction", Arguments: string(args)},
		})},
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, act.ID)
	select {
	case got := <-toolCards:
		// The runtime's own card: DeniedToolStep with no words — the cancel's
		// "cancelled" is the engine's fallback word, never the user's.
		if got.ToolMeta.Status != "denied" {
			t.Fatalf("cancelled ask card status = %q, want the runtime's denied", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("the cancel's fallback word leaked into the card as the user's words: %q", got.ToolMeta.DenyFeedback)
		}
		if want, _ := cardBodyForTest(tool.DeniedToolStep("call-1", "user_interaction", input, "")); got.Content != want || !strings.Contains(got.Content, "Which database?") {
			t.Fatalf("cancelled ask card body = %q, want what it asked: %q", got.Content, want)
		}
		// The reducer draws it, and it says what happened.
		var r Reducer
		frames := r.Reduce(NewMessageMsg{Msg: got}).Frames
		cards := 0
		for _, f := range frames {
			if f.Kind != FrameTool {
				continue
			}
			cards++
			if header := tool.DisplayHeader(tool.DisplayFrame{Title: "user_interaction", Meta: f.ToolMeta, Final: true, Content: f.Content}, ""); header != "User declined to answer questions" {
				t.Fatalf("card header = %q, want the declined ask's", header)
			}
		}
		if cards != 1 {
			t.Fatalf("card count = %d, want the cancelled ask's one card: %#v", cards, frames)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the cancelled ask's card")
	}
}

// When the action cannot be read the verdict is unknown, and the card keeps the
// shape it has always had — a denial with no words — rather than guessing. It
// draws nothing (the gate rule drops a wordless refusal), which loses nothing:
// this card never carried anything but "(no output)", and the confirmation line
// is drawn from its own record, not from this read.
func TestUnreadableApprovalKeepsTheWordlessDenial(t *testing.T) {
	cs, _, _ := newPlanReviewSession(t, &stubReviewer{})
	p := &chatApprovalResume{
		ActionID: "no-such-action", RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, "no-such-action")
	select {
	case got := <-toolCards:
		if got.ToolMeta.Status != "denied" {
			t.Fatalf("unreadable action card status = %q, want denied", got.ToolMeta.Status)
		}
		if got.ToolMeta.DenyFeedback != "" {
			t.Fatalf("an unreadable action must not invent the user's words: %q", got.ToolMeta.DenyFeedback)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the card")
	}
}

// A subagent's ending settles what it left pending, and a settled card with
// nothing to say is removed rather than left on screen as "Canceled / (no
// output)". A card that names its call is settled in place: it is the record of
// what that agent was doing when it stopped.
func TestFinalizeAgentPendingToolsDropsTheCardThatSaysNothing(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "agent-empty"
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "user_interaction", StepID: "ask-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "user_interaction", Status: "running", AgentID: agentID},
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "shell-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "running", AgentID: agentID, Input: map[string]any{"command": "sleep 30"}},
	})

	r.FinalizeAgentPendingTools(agentID)

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 {
		t.Fatalf("the agent's view must keep only the card that names its call: %#v", vm)
	}
	if got := vm.blocks[0].frame.ToolMeta.Status; got != "canceled" {
		t.Fatalf("the named card status = %q, want canceled", got)
	}
	if !strings.Contains(ToolDisplayHeader(vm.blocks[0].frame, vm.blocks[0].frame.Summary), "sleep 30") {
		t.Fatalf("the card must still name its call: %#v", vm.blocks[0].frame)
	}
}

// Settling another agent's view removes a block there; it must not drop the
// hover row or the selection the reader has in the view they are looking at.
func TestSettlingAnotherAgentsViewKeepsTheActiveViewsPointerState(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "agent-behind"
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "user_interaction", StepID: "ask-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "user_interaction", Status: "running", AgentID: agentID},
	})
	r.activeView = ""
	r.vpHoverRow = 7
	r.selectStartRow, r.selectEndRow = 3, 5
	r.selectStartCol, r.selectEndCol = 1, 2

	r.FinalizeAgentPendingTools(agentID)

	if vm := r.perAgentVM[agentID]; vm == nil || len(vm.blocks) != 0 {
		t.Fatalf("the settled empty card must be gone: %#v", vm)
	}
	if r.vpHoverRow != 7 || r.selectStartRow != 3 || r.selectEndRow != 5 {
		t.Fatalf("a removal in another view cleared the reader's own pointer state: hover=%d sel=%d-%d",
			r.vpHoverRow, r.selectStartRow, r.selectEndRow)
	}
}

// newProjectTypeSession opens a session whose launch project is a fresh plain
// directory (office, by the launch default) and returns it with its project
// store, so a test can drive /project's two reads and its one write.
func newProjectTypeSession(t *testing.T) (*ChatSession, *state.ProjectStore, context.Context) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), t.TempDir())
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	t.Cleanup(func() { s.Close() })
	return s, state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName), ctx
}

// TestProjectTypeStateTellsABornConversationFromOneThatHasNotStarted pins the
// two facts /project's sentences depend on: a conversation with no row has
// frozen nothing, and one with a row carries the type it was born with.
func TestProjectTypeStateTellsABornConversationFromOneThatHasNotStarted(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)

	st, err := s.ProjectTypeState(ctx, "not-started")
	require.NoError(t, err)
	require.Equal(t, s.ProjectID, st.ProjectID)
	require.Equal(t, state.ProjectTypeOffice, st.ProjectType)
	require.False(t, st.Born, "a conversation with no row has not started")
	require.Empty(t, st.SessionType, "it has frozen nothing")

	// A row exists: born, with the project's type at that moment.
	require.NoError(t, s.sessStore().Ensure(ctx, "born-office", "born-office"))
	require.NoError(t, sessions.BindSession(ctx, "born-office", s.ProjectID))
	born, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.True(t, born.Born)
	require.Equal(t, state.ProjectTypeOffice, born.SessionType)

	// The project's type moves; the born conversation keeps its own.
	coding := state.ProjectTypeCoding
	_, err = sessions.Update(ctx, s.ProjectID, state.UpdateProjectInput{ProjectType: &coding})
	require.NoError(t, err)
	moved, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeCoding, moved.ProjectType)
	require.Equal(t, state.ProjectTypeOffice, moved.SessionType)

	// A session with no project at all reads as one.
	s.ProjectID = ""
	none, err := s.ProjectTypeState(ctx, "born-office")
	require.NoError(t, err)
	require.Empty(t, none.ProjectID)
}

// TestSetProjectTypeKeepsABornConversationOnItsBirthType pins the freeze: the
// project's row moves, the conversation's runtime does not, and the reply says
// which conversation does get the new type.
func TestSetProjectTypeKeepsABornConversationOnItsBirthType(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	require.NoError(t, s.sessStore().Ensure(ctx, "born-office", "born-office"))
	require.NoError(t, sessions.BindSession(ctx, "born-office", s.ProjectID))
	// The surface binds the conversation it opens, which is what the pool
	// answers from; a born conversation resolves by its own frozen type.
	require.NoError(t, s.BindConversationRuntime(ctx, "born-office"))
	bound, ok := s.Env.BoundRunnerForSession(ctx, "born-office")
	require.True(t, ok)
	require.NotNil(t, bound)
	require.Equal(t, state.ProjectTypeOffice, bound.ProjectType())

	reply, err := s.SetProjectType(ctx, "born-office", state.ProjectTypeCoding)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Coding. This conversation keeps Office work; /new starts a Coding conversation.", reply)

	project, err := sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeCoding, project.ProjectType)
	kept, ok := s.Env.BoundRunnerForSession(ctx, "born-office")
	require.True(t, ok)
	require.Same(t, bound, kept, "a born conversation keeps the runner it froze with")
	require.Equal(t, state.ProjectTypeOffice, kept.ProjectType())
}

// TestSetProjectTypeRebindsAConversationThatHasNotStarted pins the other half:
// a conversation with no row follows the project, so its runner is re-bound to
// the new type — the row its first turn writes freezes that type.
func TestSetProjectTypeRebindsAConversationThatHasNotStarted(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	const sid = "not-started"
	require.NoError(t, s.BindConversationRuntime(ctx, sid))
	before, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.Equal(t, state.ProjectTypeOffice, before.ProjectType())

	reply, err := s.SetProjectType(ctx, sid, state.ProjectTypeCoding)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Coding. This conversation takes the new type when it starts.", reply)

	after, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.NotSame(t, before, after, "an unstarted conversation is re-bound")
	require.Equal(t, state.ProjectTypeCoding, after.ProjectType())

	// The conversation is still unborn: nothing was frozen by the change.
	st, err := s.ProjectTypeState(ctx, sid)
	require.NoError(t, err)
	require.False(t, st.Born)
	require.Equal(t, state.ProjectTypeCoding, st.ProjectType)
	_ = sessions
}

// TestSetProjectTypeToBatchSeedsTheSwitchAndWritesNoTrustRecord pins the batch
// half of the write: the sandbox switch is seeded from the install default, and
// no trust record is written — a batch project needs none (owner 2026-11-25).
func TestSetProjectTypeToBatchSeedsTheSwitchAndWritesNoTrustRecord(t *testing.T) {
	s, sessions, ctx := newProjectTypeSession(t)
	reply, err := s.SetProjectType(ctx, "not-started", state.ProjectTypeBatch)
	require.NoError(t, err)
	require.Equal(t, "Project type is now Batch runs. Batch projects take tasks created on the web; the terminal only views them.", reply)

	project, err := sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeBatch, project.ProjectType)
	require.True(t, project.BatchSandbox, "a project that becomes batch takes the install default")
	trusted, err := safety.IsTrusted(s.home(), safety.Project{Root: project.Root})
	require.NoError(t, err)
	require.False(t, trusted, "the change writes no trust record")

	// And back out: the switch and the row's task settings stay, the type moves.
	out, err := s.SetProjectType(ctx, "not-started", state.ProjectTypeCoding)
	require.NoError(t, err)
	require.Contains(t, out, "This conversation takes the new type when it starts.")
	project, err = sessions.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeCoding, project.ProjectType)
	require.True(t, project.BatchSandbox, "the switch stays with the project")
}

// TestSetProjectTypeFailureChangesNothing pins the failure path: the store error
// reaches the caller with no reply to render, and the row is untouched.
func TestSetProjectTypeFailureChangesNothing(t *testing.T) {
	s, _, ctx := newProjectTypeSession(t)
	s.ProjectID = "prj-missing"
	reply, err := s.SetProjectType(ctx, "not-started", state.ProjectTypeCoding)
	require.Error(t, err)
	require.Contains(t, err.Error(), "project type was not changed")
	require.Empty(t, reply, "a failed write answers no reply frame")
}

// TestPlanSeamsResolveTheSameProjectRoot pins §3.6's one answer for the TUI: the
// directory the model is told to write plan files into and the directory
// approval, review and status read back come from the runner the CONVERSATION
// runs on, never from the surface's own runner. The two really can differ — a
// conversation bound to a project other than the one the surface opened with —
// and when they do, navigating by the surface's runner plans into one plans/
// directory while the approval card reads another, which is exactly how a card
// ends up saying "No plan found." while the plan sits on disk.
func TestPlanSeamsResolveTheSameProjectRoot(t *testing.T) {
	s, _, ctx := newProjectTypeSession(t)
	const sid = "plan-root"
	require.NoError(t, s.BindConversationRuntime(ctx, sid))
	bound, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.NotNil(t, bound)
	boundRoot := strings.TrimSpace(bound.ProjectRoot)
	require.NotEmpty(t, boundRoot, "the fixture must bind a project runner for this test to mean anything")

	// Make the surface's own runner a different project, so "the conversation's
	// project" and "the environment's project" cannot both be right.
	require.NotNil(t, s.Env.Runner)
	surfaceRoot := filepath.Join(t.TempDir(), "surface-project")
	require.NoError(t, os.MkdirAll(surfaceRoot, 0o755))
	s.Env.Runner.ProjectRoot = surfaceRoot
	require.NotEqual(t, runnerProjectRoot(s.Env.Runner), boundRoot, "the two sources must differ for this test to discriminate")

	// The seam the plan-directory wiring is handed: the conversation's project.
	require.Equal(t, boundRoot, s.planProjectRoot(sid))
	require.NotEqual(t, runnerProjectRoot(s.Env.Runner), s.planProjectRoot(sid))

	// The seam approval reads: the same value, through the shared gate.
	gate := s.approvalGate()
	require.NotNil(t, gate)
	require.Equal(t, boundRoot, gate.ProjectRoot(ctx, sid), "approval must resolve the project the write wiring plans into")

	// And the plan a turn writes there is the plan approval resolves.
	planDir := state.PlanDir(boundRoot, s.stateRoot())
	planPath := filepath.Join(planDir, "001-plan.md")
	require.NoError(t, os.MkdirAll(planDir, 0o755))
	require.NoError(t, os.WriteFile(planPath, []byte("# 001 Plan\n"), 0o600))
	require.NoError(t, state.RecordPlanOwnership(s.stateRoot(), sid, planPath))
	require.Equal(t, planDir, state.PlanDir(gate.ProjectRoot(ctx, sid), s.stateRoot()))
	require.Equal(t, planPath, state.PlanSetForSession(gate.ProjectRoot(ctx, sid), s.stateRoot(), sid).EntryPath())
	// The surface's own project holds no plan: that is the wrong directory, and
	// the one a caller navigating by s.runner() would have used.
	require.NotEqual(t, state.PlanDir(surfaceRoot, s.stateRoot()), state.PlanDir(gate.ProjectRoot(ctx, sid), s.stateRoot()))
}

// TestDeliveredPeerCardKeepsLetterNewlines pins the live letter card (plan
// 397): the queue keeps a peer letter's newlines, so the card draws the report
// as written instead of one flattened paragraph. The delivery drain needs no
// hand repair of the text — the queue hands it over whole.
func TestDeliveredPeerCardKeepsLetterNewlines(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "first line\n\nsecond line"})
	queue.SteerFromAgent(run.Input{
		Text:   envelope,
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
	})
	if drained := queue.Runtime().DrainSteers(); len(drained) != 1 {
		t.Fatalf("expected the steer delivered, got %#v", drained)
	}
	_, letters := st.takeDeliveredSteersForDisplay()
	if len(letters) != 1 {
		t.Fatalf("expected the one letter back, got %#v", letters)
	}
	if !strings.Contains(letters[0].Text, "\n\nsecond line") {
		t.Fatalf("the queue flattened the letter: %q", letters[0].Text)
	}

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredInputCards(renderer, letters)
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("expected one card, got %d", len(renderer.vm.blocks))
	}
	content := renderer.vm.blocks[0].frame.Content
	if !strings.Contains(content, "\n") || !strings.Contains(content, "second line") {
		t.Fatalf("the letter card flattened its body: %q", content)
	}
}

// TestParkedQueuedPeerTurnKeepsNewlines pins the queued peer letter (plan 397):
// with no runtime to take it, the letter falls into the refused lane and the
// next boundary parks it as the turn to run. The parked prompt carries the
// report as written, so the model and the card both get whole Markdown again.
func TestParkedQueuedPeerTurnKeepsNewlines(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	// No runtime attached: the message is refused and waits for the boundary.
	queue.Detach()
	const letter = "<agent-message from=\"x\">line one\n\nline two\n</agent-message>"
	if queue.SteerFromAgent(run.Input{
		Text:   letter,
		Parts:  []llm.ContentPart{llm.Text(letter)},
		Origin: state.MessageOriginPeer,
	}) {
		t.Fatal("a queue with no runtime must not take the steer")
	}
	send, _ := queue.Next(run.BoundaryCompleted)
	if len(send) != 1 {
		t.Fatalf("expected the refused letter released at the boundary, got %#v", send)
	}
	st.parkQueuedPeerTurns(send)
	prompt, ok := st.takePeerDue()
	if !ok {
		t.Fatal("the released letter was not parked as a peer turn")
	}
	if !strings.Contains(prompt.Text, "\n\nline two") {
		t.Fatalf("the parked peer turn lost the letter's newlines: %q", prompt.Text)
	}
}

// FlushUINotifications returns only once the session's dispatcher worker has
// handed the surface callback every notification enqueued so far — including
// one the worker is inside the callback for when the flush is called. A
// producer that reports completion after the flush therefore guarantees its
// reader that nothing it notified is still in flight.
func TestFlushUINotificationsWaitsForTheDispatcher(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	t.Cleanup(func() { _ = s.Close() })

	var mu sync.Mutex
	var delivered []string
	entered := make(chan struct{})
	release := make(chan struct{})
	s.PrependUINotify(func(m any) {
		if text, ok := m.(string); ok {
			mu.Lock()
			delivered = append(delivered, text)
			mu.Unlock()
		}
		if m == "slow" {
			close(entered)
			<-release
		}
	})

	s.notifyUI("slow")
	<-entered
	s.notifyUI("after")

	flushed := make(chan struct{})
	go func() {
		s.FlushUINotifications(context.Background())
		close(flushed)
	}()
	// The worker is parked inside the callback for "slow", so the flush must
	// not return yet — "after" is still queued behind it.
	select {
	case <-flushed:
		t.Fatal("FlushUINotifications returned while a notification was still being delivered")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-flushed:
	case <-time.After(5 * time.Second):
		t.Fatal("FlushUINotifications did not return after the worker went idle")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 2 || delivered[0] != "slow" || delivered[1] != "after" {
		t.Fatalf("delivered = %q, want [slow after]", delivered)
	}
}

// A flush whose context ends first returns rather than waiting on a worker
// that is stuck in a surface callback for good.
func TestFlushUINotificationsReturnsWhenContextEnds(t *testing.T) {
	s := newCharacterizationSession(t, nil)
	t.Cleanup(func() { _ = s.Close() })

	entered := make(chan struct{})
	s.PrependUINotify(func(m any) {
		if m == "stuck" {
			close(entered)
			<-time.After(time.Hour)
		}
	})
	s.notifyUI("stuck")
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-time.After(20 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	s.FlushUINotifications(ctx)
	if time.Since(started) > 2*time.Second {
		t.Fatalf("flush ignored its context: took %s", time.Since(started))
	}
}

// TestTuiRunActiveForIsScopedToOneConversation pins the guard that decides
// whether a slash command runs mid-turn: it reads the conversation it was
// asked in, not whichever run the controller's map happened to yield.
func TestTuiRunActiveForIsScopedToOneConversation(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-s1", "s1", func() {}) || !ctl.Track("run-s2", "s2", func() {}) {
		t.Fatal("track")
	}
	if !cs.tuiRunActiveFor("s1") || !cs.tuiRunActiveFor("s2") {
		t.Fatal("both conversations are mid-turn")
	}
	if !ctl.Finish("run-s1") {
		t.Fatal("finish")
	}
	if cs.tuiRunActiveFor("s1") {
		t.Fatal("an idle conversation was reported busy by another one's run")
	}
	if !cs.tuiRunActiveFor("s2") {
		t.Fatal("the running conversation was reported idle")
	}
	// A run parked on its approval gate is Waiting, and a parked run is not a
	// busy conversation here: what it needs is the gate, not a guard.
	if !ctl.Track("run-s3", "s3", func() {}) || !ctl.WaitApproval("run-s3") {
		t.Fatal("track/wait")
	}
	if cs.tuiRunActiveFor("s3") {
		t.Fatal("a run parked on its approval gate counted as running")
	}
	// A user shell makes its own conversation busy and no other one.
	cs.beginUserShellExecution("s4", func() {}, false)
	if !cs.tuiRunActiveFor("s4") {
		t.Fatal("the conversation running a user shell reported idle")
	}
	if cs.tuiRunActiveFor("s5") {
		t.Fatal("another conversation's user shell made this one busy")
	}
	// A surface that never recorded a conversation runs one, so the wider
	// meaning still applies to it.
	if !cs.tuiRunActiveFor("") {
		t.Fatal("with a run live, an unnamed conversation reported nothing running")
	}
}

// TestCancelSessionRunStopsOnlyThatConversation pins the per-conversation
// stop: the named conversation's run is cancelled, and nothing else is.
func TestCancelSessionRunStopsOnlyThatConversation(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	here, other := 0, 0
	if !ctl.Track("run-here", "s1", func() { here++ }) || !ctl.Track("run-other", "s2", func() { other++ }) {
		t.Fatal("track")
	}
	if !cs.CancelSessionRun("s1") {
		t.Fatal("the named conversation reported nothing stopped")
	}
	if here != 1 || other != 0 {
		t.Fatalf("cancel calls = here %d, other %d; want the named conversation only", here, other)
	}
	if _, phase, ok := ctl.Find("s2"); !ok || phase != run.Running {
		t.Fatalf("the other conversation = %q/%v, want it still running", phase, ok)
	}
	if cs.CancelSessionRun("s1") {
		t.Fatal("a run already winding down reported new work")
	}
	if cs.CancelSessionRun("   ") {
		t.Fatal("a cancel naming no conversation stopped something")
	}
	if _, phase, ok := ctl.Find("s2"); !ok || phase != run.Running {
		t.Fatalf("an unnamed cancel reached the other conversation (%q/%v)", phase, ok)
	}
}

// TestCancelActiveRunLeavesOtherConversationsAlone pins the three faces a user
// interrupt reaches: it stops the conversation on screen — its run, its own
// user shell, and a plan review answering its approval gate — and nothing
// belonging to a conversation running in the background.
func TestCancelActiveRunLeavesOtherConversationsAlone(t *testing.T) {
	cs := sessionEnv{}.session()
	cs.SetViewingSession("s1")
	ctl := cs.tuiController()
	runHere, runOther, shellHere, shellOther, reviewOther := 0, 0, 0, 0, 0
	if !ctl.Track("run-here", "s1", func() { runHere++ }) || !ctl.Track("run-other", "other", func() { runOther++ }) {
		t.Fatal("track")
	}
	cs.beginUserShellExecution("s1", func() { shellHere++ }, false)
	cs.beginUserShellExecution("other", func() { shellOther++ }, false)
	// The in-flight review answers the background conversation's gate.
	cs.setPendingApproval(&chatApprovalResume{ActionID: "a-1", SessionID: "other"})
	reviewOtherCancel := cs.trackPlanReviewCancel("other", "a-1", func() { reviewOther++ })
	if !cs.CancelActiveRun() {
		t.Fatal("the conversation on screen had work to stop")
	}
	if runHere != 1 || shellHere != 1 {
		t.Fatalf("this conversation: run %d, shell %d; want 1 and 1", runHere, shellHere)
	}
	if runOther != 0 || shellOther != 0 || reviewOther != 0 {
		t.Fatalf("background conversation: run %d, shell %d, review %d; want none", runOther, shellOther, reviewOther)
	}
	if _, phase, ok := ctl.Find("other"); !ok || phase != run.Running {
		t.Fatalf("the background run = %q/%v, want it still running", phase, ok)
	}

	// The same interrupt does reach a review of its own conversation.
	cs.forgetPlanReviewCancel("other", reviewOtherCancel)
	cs.setPendingApproval(&chatApprovalResume{ActionID: "a-2", SessionID: "s1"})
	reviewHere := 0
	reviewHereCancel := cs.trackPlanReviewCancel("s1", "a-2", func() { reviewHere++ })
	if !cs.CancelActiveRun() || reviewHere != 1 {
		t.Fatalf("a review of this conversation: cancel=%v calls=%d", reviewHere == 1, reviewHere)
	}
	cs.forgetPlanReviewCancel("s1", reviewHereCancel)
}

// A background conversation that was stopped leaves the list at once. The
// cancel asks the run's own executor to unwind, and the run stays in the
// controller's table until that executor finishes it, so a list built from
// the table alone would keep naming a conversation the user just stopped
// (owner 2026-12-12).
func TestBackgroundConversationsDropsAStoppedConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	stopped := make(chan struct{})
	if !ctl.Track("run-a", "conv-a", func() { close(stopped) }) {
		t.Fatal("track the background run")
	}
	if got := cs.BackgroundConversations("conv-cur"); len(got) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", got)
	}
	if !cs.CancelSessionRun("conv-a") {
		t.Fatal("the stop reported nothing stopped")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the run was not cancelled")
	}
	// The run is still in the controller's table — its own executor is what
	// releases it — but it is no longer work this process is doing.
	if _, ok := ctl.Get("run-a"); !ok {
		t.Fatal("the controller released the run itself")
	}
	if got := cs.BackgroundConversations("conv-cur"); len(got) != 0 {
		t.Fatalf("the background list = %+v, want the stopped conversation gone", got)
	}
}

// A background conversation parked on an approval gate is stopped for real:
// the durable wait is cleared, the run is cancelled and the controller entry
// is gone. The parked run has no executor of its own — the turn that raised
// the gate returned at it — so a cancel that only flipped the entry to
// Finishing would leave the conversation listed as busy forever, and its next
// turn would park on the wait row that was never cleared.
func TestCancelSessionRunFinalizesAParkedBackgroundConversation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	runs := &state.RunStore{DB: db}
	parked, err := runs.CreateRun(ctx, "conv-a", "do it")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	// The wait row references the action row it waits on.
	act, err := (&state.ActionService{DB: db}).CreatePending(ctx, "conv-a", "tool_approval", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parked.ID, state.Wait{RunID: parked.ID, ActionID: act.ID}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	if !ctl.Track(parked.ID, "conv-a", func() {}) {
		t.Fatal("track the parked run")
	}
	if !ctl.WaitApproval(parked.ID) {
		t.Fatal("park the run on its approval gate")
	}

	if !cs.CancelSessionRun("conv-a") {
		t.Fatal("the stop reported nothing stopped")
	}
	if _, ok := ctl.Get(parked.ID); ok {
		t.Fatalf("the controller still holds the parked run %s", parked.ID)
	}
	wait, err := runs.GetWaitForRun(ctx, parked.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if wait != nil {
		t.Fatalf("the durable wait survived the stop: %+v", wait)
	}
	got, err := runs.GetRun(ctx, parked.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if got.Status != state.RunStatusCancelled {
		t.Fatalf("run status = %q, want %q", got.Status, state.RunStatusCancelled)
	}
}

// The conversation on screen still cancels its gate through the approval
// card's own path: the in-memory record is cleared and the run is retired.
// The parked path above is for the conversations the surface is not showing.
func TestCancelActiveRunAbortsTheGateOnScreen(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	if err := sessions.Ensure(ctx, "conv-a", "conv-a"); err != nil {
		t.Fatalf("Ensure error: %v", err)
	}
	runs := &state.RunStore{DB: db}
	parked, err := runs.CreateRun(ctx, "conv-a", "do it")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-a")
	ctl := cs.tuiController()
	if !ctl.Track(parked.ID, "conv-a", func() {}) {
		t.Fatal("track the parked run")
	}
	if !ctl.WaitApproval(parked.ID) {
		t.Fatal("park the run on its approval gate")
	}
	cs.setPendingApproval(&chatApprovalResume{ActionID: "act-1", RunID: parked.ID, SessionID: "conv-a"})

	if !cs.CancelActiveRun() {
		t.Fatal("the stop reported nothing stopped")
	}
	if p := cs.pendingApprovalFor("conv-a"); p != nil {
		t.Fatalf("the gate's record survived the stop: %+v", p)
	}
	if _, ok := ctl.Get(parked.ID); ok {
		t.Fatalf("the controller still holds the stopped run %s", parked.ID)
	}
}

// A run parked on an approval gate is Waiting, not Running — and the
// conversation is still busy: the commands that write its own history must
// wait for the answer. The session-switching commands are not among them:
// the user may leave while the gate is open, and the run keeps going as a
// background conversation (plan 469).
func TestAWaitingRunKeepsTheHistoryCommandsRefused(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	if err := sessions.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatalf("Ensure error: %v", err)
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-1", "s1", func() {}) {
		t.Fatal("track the run")
	}
	if !ctl.WaitApproval("run-1") {
		t.Fatal("park the run on its approval gate")
	}

	slashCtx, err := cs.slashContext(ctx, "s1", "tui")
	if err != nil {
		t.Fatalf("slashContext: %v", err)
	}
	if !slashCtx.DuringRun {
		t.Fatal("a run waiting on an approval must count as busy")
	}
	if cs.tuiRunActiveFor("s1") {
		t.Fatal("a waiting run is not a running one: tuiRunActiveFor keeps its own meaning")
	}

	outcome, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/compact")
	if !ok {
		t.Fatal("/compact must be answered")
	}
	if outcome.Reply != "/compact is unavailable while a task is running." {
		t.Fatalf("/compact answered %q want the engine's refusal", outcome.Reply)
	}

	switched, ok := cs.ExecuteSurfaceSlash(ctx, "s1", "/new")
	if !ok {
		t.Fatal("/new must be answered")
	}
	if strings.Contains(switched.Reply, "is unavailable while a task is running") {
		t.Fatalf("/new answered %q want it to stay available while a task is running", switched.Reply)
	}
	if !switched.SessionChanged {
		t.Fatalf("/new did not start a conversation: %+v", switched)
	}
}

// The background list is what makes a conversation the user left behind
// visible and stoppable: every conversation this process is still working on
// except the one on screen, in conversation-id order, with the phase the run
// is in and the subagents it dispatched (plan 469).
func TestBackgroundConversationsListsTheConversationsLeftBehind(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	ctl.Track("run-b", "conv-b", func() {})
	ctl.Track("run-a", "conv-a", func() {})
	ctl.Track("run-cur", "conv-cur", func() {})
	// A subagent the background conversation dispatched.
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() {})
	// A run parked on an approval gate is still working.
	if !ctl.WaitApproval("run-a") {
		t.Fatal("park the run on its approval gate")
	}
	// A subagent of the background conversation, live in the registry.
	agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		SessionID: "conv-b",
		TaskID:    "task-1",
		RunID:     "sub-run-1",
		Title:     "Do the thing",
	}, func() {})

	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 2 {
		t.Fatalf("background conversations=%d want the two the user left: %+v", len(background), background)
	}
	if background[0].SessionID != "conv-a" || background[1].SessionID != "conv-b" {
		t.Fatalf("background order=%+v want conversation id ascending", background)
	}
	if background[0].Phase != "waiting" {
		t.Fatalf("a run parked on an approval gate reads %q want waiting", background[0].Phase)
	}
	if background[1].Phase != "running" {
		t.Fatalf("a running conversation reads %q want running", background[1].Phase)
	}
	if background[1].Title != "conv-b" {
		t.Fatalf("background title=%q want the conversation's own", background[1].Title)
	}
	if len(background[1].Subagents) != 1 {
		t.Fatalf("background subagents=%+v want the dispatched one", background[1].Subagents)
	}
	sub := background[1].Subagents[0]
	if sub.TaskID == "" || sub.RunID != "sub-run-1" {
		t.Fatalf("background subagent=%+v want the ids stopping it needs", sub)
	}
	// The conversation on screen is not a background conversation.
	for _, bg := range background {
		if bg.SessionID == "conv-cur" {
			t.Fatalf("the conversation on screen is listed as background: %+v", bg)
		}
	}
}

// A background conversation wears this process's own age: the age of the
// registration that speaks for it, which is the same number the peer roster
// shows for this process's agents (owner 2026-12-12).
func TestBackgroundConversationsWearThisProcessesOwnAge(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-a", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	stopped := make(chan struct{})
	if !ctl.Track("run-a", "conv-a", func() { close(stopped) }) {
		t.Fatal("track the background run")
	}
	t.Cleanup(func() { _ = cs.CancelSessionRun("conv-a") })

	// With no registration this process has no age to show, and says nothing.
	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", background)
	}
	if background[0].ActiveAgo != "" {
		t.Fatalf("an unregistered process wears an age: %q", background[0].ActiveAgo)
	}

	// Registered, the row carries this process's own age — the one the peer
	// roster shows for this process's agents.
	// The peer service registers only where its directories are set, so the
	// test gives it its own.
	base := t.TempDir()
	t.Setenv("FOREBRAIN_PEERS_DIR", filepath.Join(base, "peers"))
	t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", filepath.Join(base, "sockets"))
	stop := cs.Env.StartPeers(ctx, process.PeerSurface{Kind: "tui"})
	t.Cleanup(stop)
	want := cs.Env.SelfActiveAgo()
	if want == "" {
		t.Fatal("a registered process has no age of its own")
	}
	background = cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", background)
	}
	if background[0].ActiveAgo != want {
		t.Fatalf("the background row wears %q, want this process's own age %q",
			background[0].ActiveAgo, want)
	}
}

// A conversation whose own turn has ended while the subagents it dispatched
// still run is still work this process is doing: it stays in the background
// list, with the phase its children are in and no run of its own to cancel.
func TestBackgroundConversationsListsADetachedConversationsSubagents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	ctl := cs.tuiController()
	// conv-b has no run of its own left: only the subagent it dispatched runs.
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() {})
	// A subagent of that conversation, live in the registry.
	agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		SessionID: "conv-b",
		TaskID:    "task-1",
		RunID:     "sub-run-1",
		Title:     "Do the thing",
	}, func() {})

	background := cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("background conversations=%d want the detached one: %+v", len(background), background)
	}
	bg := background[0]
	if bg.SessionID != "conv-b" {
		t.Fatalf("background session=%q want conv-b", bg.SessionID)
	}
	if bg.Phase != "running" {
		t.Fatalf("the detached conversation reads %q want running", bg.Phase)
	}
	if bg.RunID != "" {
		t.Fatalf("the detached conversation carries run %q want none: its own turn is over", bg.RunID)
	}
	if len(bg.Subagents) != 1 {
		t.Fatalf("background subagents=%+v want the dispatched one", bg.Subagents)
	}
	if bg.Subagents[0].TaskID != "task-1" || bg.Subagents[0].RunID != "sub-run-1" {
		t.Fatalf("background subagent=%+v want the ids stopping it needs", bg.Subagents[0])
	}
	// A second child parked on its gate does not change the phase: running wins.
	ctl.TrackChild("run-sub-2", "worker-2", "conv-b", func() {})
	if !ctl.WaitApproval("run-sub-2") {
		t.Fatal("park the second child on its approval gate")
	}
	background = cs.BackgroundConversations("conv-cur")
	if len(background) != 1 {
		t.Fatalf("background conversations=%d want the detached one: %+v", len(background), background)
	}
	if background[0].Phase != "running" {
		t.Fatalf("the detached conversation reads %q want running", background[0].Phase)
	}
	// The conversation on screen is not a background conversation.
	for _, row := range cs.BackgroundConversations("conv-b") {
		if row.SessionID == "conv-b" {
			t.Fatalf("the conversation on screen is listed as background: %+v", row)
		}
	}
}

// Stopping a conversation whose own turn has ended stops the subagents it
// dispatched: they are the work left behind, and no own run is left to cancel.
func TestCancelSessionRunStopsADetachedConversationsSubagents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	cs := sessionEnv{Home: home, SessStore: sessions}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	cancelled := make(chan struct{})
	ctl.TrackChild("run-sub", "worker-1", "conv-b", func() { close(cancelled) })

	if !cs.CancelSessionRun("conv-b") {
		t.Fatal("the stop reported nothing stopped")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the subagent is still running")
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID != "run-sub" {
			continue
		}
		// The cancel only flips the phase: the subagent's own executor is
		// what finishes it.
		if live.Phase != run.Finishing {
			t.Fatalf("the child run is %q want finishing", live.Phase)
		}
		return
	}
	t.Fatal("the child run is gone from the controller")
}

// A child run parked on its approval gate has no executor: cancelling the
// controller entry alone would leave it finishing forever. The parked path
// settles it for real, durably.
func TestCancelSessionRunFinalizesAParkedChildRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, id := range []string{"conv-b", "conv-cur"} {
		if err := sessions.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s error: %v", id, err)
		}
	}
	runs := &state.RunStore{DB: db}
	parent, err := runs.CreateRun(ctx, "conv-b", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	child, err := runs.CreateSubagentRun(ctx, parent.ID, "conv-b", "child")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}

	cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()
	cs.SetViewingSession("conv-cur")
	ctl := cs.tuiController()
	ctl.TrackChild(child.ID, "worker-1", "conv-b", func() {})
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("park the child run on its approval gate")
	}

	if !cs.CancelSessionRun("conv-b") {
		t.Fatal("the stop reported nothing stopped")
	}
	if _, ok := ctl.Get(child.ID); ok {
		t.Fatalf("the controller still holds the parked child run %s", child.ID)
	}
	got, err := runs.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if got.Status != state.RunStatusCancelled {
		t.Fatalf("run status = %q, want %q", got.Status, state.RunStatusCancelled)
	}
}

// requireRunStatus polls until the run reaches want. An approval resume that
// runs outside the surface's synchronous execution context acquires the
// conversation's Foreground slot on a lifecycle-bound goroutine (plan 522 A2),
// so its ClaimResume and SetStatusRunning land asynchronously.
func requireRunStatus(t *testing.T, runs *state.RunStore, runID string, want state.RunStatus) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last state.RunStatus
	for {
		rn, err := runs.GetRun(context.Background(), runID)
		if err == nil && rn != nil {
			last = rn.Status
			if rn.Status == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s status = %q, want %q", runID, last, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Per-session input runtimes: two conversations each own their runtime and
// their queue attachment; one conversation's runtime is never installed on
// another conversation's queue (plan 522 A3).
func TestPerSessionInputRuntimesDoNotCross(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	rtA := s.ensureTUITurnInputRuntime("sess-a")
	rtB := s.ensureTUITurnInputRuntime("sess-b")
	if rtA == nil || rtB == nil {
		t.Fatal("ensureTUITurnInputRuntime returned nil")
	}
	if rtA == rtB {
		t.Fatal("sessions A and B share one turn input runtime: a steer for one reaches the other")
	}
	qA := s.SurfaceInputQueue("sess-a")
	qB := s.SurfaceInputQueue("sess-b")
	if qA == nil || qB == nil {
		t.Fatal("SurfaceInputQueue returned nil")
	}
	if qA.Runtime() != rtA {
		t.Fatalf("session A's queue runtime = %p, want rtA %p", qA.Runtime(), rtA)
	}
	if qB.Runtime() != rtB {
		t.Fatalf("session B's queue runtime = %p, want rtB %p", qB.Runtime(), rtB)
	}
}

// An old turn's outer defer landing after a newer turn installed its runtime
// for the same conversation must not detach that newer runtime; and discarding
// one conversation never touches another's (plan 522 A3).
func TestPerSessionOldTurnDeferDoesNotDetachNewRuntime(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	oldRT := s.ensureTUITurnInputRuntime("sid")
	if oldRT == nil {
		t.Fatal("ensureTUITurnInputRuntime returned nil")
	}
	s.discardTUITurnInput("sid", oldRT)

	newRT := s.ensureTUITurnInputRuntime("sid")
	if newRT == oldRT {
		t.Fatal("a fresh turn must install a fresh runtime after the old one was retired")
	}
	otherRT := s.ensureTUITurnInputRuntime("other")

	// The old turn's outer defer lands late.
	s.discardTUITurnInput("sid", oldRT)
	if got := s.SurfaceInputQueue("sid").Runtime(); got != newRT {
		t.Fatalf("queue runtime = %p, want the newer turn's %p", got, newRT)
	}
	if got := s.tuiTurnInputRuntimeFor("sid"); got != newRT {
		t.Fatalf("session runtime = %p, want %p", got, newRT)
	}
	if got := s.SurfaceInputQueue("other").Runtime(); got != otherRT {
		t.Fatal("discarding one conversation detached another conversation's runtime")
	}

	// Retiring the new runtime leaves the other conversation alone as well.
	s.discardTUITurnInput("sid", newRT)
	if got := s.SurfaceInputQueue("other").Runtime(); got != otherRT {
		t.Fatal("discarding one conversation detached another conversation's runtime")
	}
	if got := s.SurfaceInputQueue("sid").Runtime(); got != nil {
		t.Fatal("the retired conversation kept its runtime attached")
	}
}

// The per-session run id: A and B do not overwrite each other, the final
// delivered-steer drain still reads the original run id, and the release is a
// compare-and-delete by (session, run) (plan 522 A3).
func TestPerSessionRunStateIsolation(t *testing.T) {
	ctx, s, runSvc, runID := turnLifecycleRig(t)
	// turnLifecycleRig created session "sid" and its run; sess-b is a second
	// conversation whose run id must stay separate.
	s.noteTUIRunID("sid", runID)
	s.noteTUIRunID("sess-b", "run-b")
	require.Equal(t, runID, s.currentTUIRunID("sid"))
	require.Equal(t, "run-b", s.currentTUIRunID("sess-b"))

	// The final drain files the delivered steer under the run that produced
	// it, after the dispatch body has already returned.
	s.recordDeliveredSteers("sid", []ComposerSubmission{{DisplayText: "also run lint"}})
	events := turnLifecycleEvents(t, runSvc, "sid")
	delivered := turnLifecycleEventsOfType(events, event.RunEventInputDelivered)
	require.Len(t, delivered, 1)
	require.Equal(t, runID, delivered[0].RunID)

	// After the drain the id is released; a stale release from an earlier run
	// cannot clear a newer turn's id, and one conversation's release does not
	// touch another's.
	s.releaseTUIRunID("sid", runID)
	require.Equal(t, "", s.currentTUIRunID("sid"))
	require.Equal(t, "run-b", s.currentTUIRunID("sess-b"))
	s.noteTUIRunID("sid", "run-next")
	s.releaseTUIRunID("sid", runID)
	require.Equal(t, "run-next", s.currentTUIRunID("sid"))
	_ = ctx
}

// blockingPlanReviewer parks a plan review until its context is cancelled or
// the test lets it finish.
type blockingPlanReviewer struct {
	started   chan struct{}
	proceed   chan struct{}
	cancelled chan struct{}
	once      sync.Once
}

func (r *blockingPlanReviewer) Review(ctx context.Context, _ turn.Request) (turn.PlanReviewResult, error) {
	r.once.Do(func() { close(r.started) })
	select {
	case <-ctx.Done():
		close(r.cancelled)
		return turn.PlanReviewResult{}, ctx.Err()
	case <-r.proceed:
		return turn.PlanReviewResult{Text: "Verdict: approve."}, nil
	}
}

// A plan review's cancel lives on the conversation it answers: a cancel of
// another conversation never reaches it, and the review's own conversation can
// still stop it (plan 522 A3).
func TestPerSessionPlanReviewStillCancellable(t *testing.T) {
	reviewer := &blockingPlanReviewer{started: make(chan struct{}), proceed: make(chan struct{}), cancelled: make(chan struct{})}
	cs, _ := newReviewRunSession(t, &fakeSubagentExecutor{})
	cs.SetViewingSession("session-1")
	cs.planReviewerFactory = func(turn.Model) (turn.Reviewer, error) { return reviewer, nil }

	done := make(chan struct{})
	go func() {
		defer close(done)
		cs.runPlanReview(context.Background(), "plan-action", turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-4o"}, nil, "")
	}()
	select {
	case <-reviewer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("plan review never started")
	}

	// Another conversation's cancel must not reach this conversation's review.
	if cs.cancelConversation("other-session", true) {
		t.Fatal("cancelling another conversation reported this review's conversation as cancelled")
	}
	select {
	case <-reviewer.cancelled:
		t.Fatal("cancelling another conversation cancelled this conversation's plan review")
	default:
	}

	// The reviewing conversation's own cancel still stops it.
	if !cs.cancelConversation("session-1", true) {
		t.Fatal("cancelling the reviewing conversation did not report the review cancelled")
	}
	select {
	case <-reviewer.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the plan review was not cancelled by its own conversation")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runPlanReview did not return after its cancel")
	}
}
