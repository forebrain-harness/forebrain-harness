package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func TestExitPlanProceedChoicesPreserveCurrentPermissions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	sessions := state.NewSessionStore(db, "main")
	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	chat := sessionEnv{Home: home, ActionSvc: actions, SessStore: sessions, Runner: runner}.session()

	for _, tc := range []struct {
		name         string
		sessionID    string
		mode         safety.PermissionMode
		clearContext bool
		wantTurns    int
	}{
		{name: "clear context and proceed", sessionID: "clear-and-proceed", mode: safety.ModeNever, clearContext: true, wantTurns: 0},
		{name: "proceed", sessionID: "proceed", mode: safety.ModeUnlessTrusted, wantTurns: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := sessions.Append(ctx, tc.sessionID, "user", "plan this change"); err != nil {
				t.Fatal(err)
			}
			action, err := actions.CreatePending(ctx, tc.sessionID, "exit_plan_mode", map[string]any{
				"session_id": tc.sessionID,
				"action":     "exit",
			})
			if err != nil {
				t.Fatal(err)
			}
			runner.ApplyPermissionUpdate(safety.PermissionUpdate{
				Type:        safety.UpdateSetMode,
				Destination: safety.DestinationSession,
				SessionID:   tc.sessionID,
				Mode:        tc.mode,
			})

			decision := turn.ToolApprovalDecision{Approved: true, ClearContext: tc.clearContext}
			if err := chat.completeSurfaceToolApprovalDecision(ctx, action.ID, decision); err != nil {
				t.Fatal(err)
			}
			if got := runner.PermissionSnapshotForSession(tc.sessionID).Mode; got != tc.mode {
				t.Fatalf("permission mode=%s want unchanged %s", got, tc.mode)
			}
			stored, err := actions.Get(ctx, action.ID)
			if err != nil || stored.Status != state.ActionApproved {
				t.Fatalf("action=%+v err=%v", stored, err)
			}
			turns, err := chat.SurfaceActiveContextMessages(ctx, tc.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if len(turns) != tc.wantTurns {
				t.Fatalf("active context turns=%d want %d", len(turns), tc.wantTurns)
			}
		})
	}
}

func TestExitPlanClearContextValidation(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actions := newTestActions(t, db)
	chat := sessionEnv{ActionSvc: actions}.session()

	for _, tc := range []struct {
		name     string
		kind     string
		decision turn.ToolApprovalDecision
	}{
		{name: "non exit action", kind: "shell", decision: turn.ToolApprovalDecision{Approved: true, ClearContext: true}},
		{name: "unapproved exit", kind: "exit_plan_mode", decision: turn.ToolApprovalDecision{Denied: true, ClearContext: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action, err := actions.CreatePending(ctx, "s1", tc.kind, map[string]any{"session_id": "s1"})
			if err != nil {
				t.Fatal(err)
			}
			if err := chat.completeSurfaceToolApprovalDecision(ctx, action.ID, tc.decision); err == nil {
				t.Fatal("invalid clear-context decision was accepted")
			}
			stored, err := actions.Get(ctx, action.ID)
			if err != nil || stored.Status != state.ActionPending {
				t.Fatalf("action=%+v err=%v", stored, err)
			}
		})
	}
}

func TestApprovalConfirmationTextExitPlanApproval(t *testing.T) {
	for _, toolName := range []string{"exit_plan_mode", "ExitPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, decision := range []turn.ToolApprovalDecision{
				{Approved: true},
				{Approved: true, Update: &safety.PermissionUpdate{
					Type: safety.UpdateSetMode,
					Mode: safety.ModeOnRequest,
				}},
			} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
				}, decision)
				if !approved {
					t.Fatal("approved plan exit must be reported as approved")
				}
				if want := "You approved forebrain to exit plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
			}
		})
	}
}

func TestApprovalConfirmationTextExitPlanDenial(t *testing.T) {
	for _, toolName := range []string{"exit_plan_mode", "ExitPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, reason := range []string{"", "Please revise the validation section."} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
				}, turn.ToolApprovalDecision{Denied: true, DenyReason: reason})
				if approved {
					t.Fatal("denied plan exit must not be reported as approved")
				}
				if want := "You did not approve forebrain to exit plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
				if strings.Contains(msg, reason) && reason != "" {
					t.Fatalf("confirmation must not repeat feedback: %q", msg)
				}
			}
		})
	}

	msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{ToolName: "shell", PermissionInput: "git status"}, turn.ToolApprovalDecision{Denied: true})
	if approved || msg != "You did not approve forebrain to run git status" {
		t.Fatalf("ordinary denial changed: approved=%t msg=%q", approved, msg)
	}
}

func TestApprovalConfirmationTextWebSearchNeverShowsJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:        "web_search",
		ToolInputJSON:   `{"query":"terminal UI patterns","limit":3}`,
		PermissionInput: `{"query":"terminal UI patterns","limit":3}`,
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved a web search for “terminal UI patterns”", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve a web search for “terminal UI patterns”"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You did not approve a web search for “terminal UI patterns”"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tt.decision)
			if got != tt.want || approved != tt.approved {
				t.Fatalf("confirmation=%q approved=%v; want %q, %v", got, approved, tt.want, tt.approved)
			}
			if strings.Contains(got, "{") || strings.Contains(got, `"query"`) {
				t.Fatalf("confirmation exposed raw JSON: %q", got)
			}
		})
	}
}

// A tool with no command of its own — peer_list — carries its gate facts as a
// JSON object, and a subagent's request adds its ids to it. The confirmation
// names the tool, in both views and for a remembered rule alike, and never
// prints that object.
func TestApprovalConfirmationTextNamesAToolWhoseInputIsJSON(t *testing.T) {
	primary := turn.ToolApprovalRequest{ToolName: "peer_list", PermissionInput: `{"category":"session"}`}
	subagent := turn.ToolApprovalRequest{
		ToolName:        "peer_list",
		AgentID:         "subagent-67fad623-5159-431e-a1c4-503e8b72931f",
		PermissionInput: `{"agent_id":"subagent-67fad623-5159-431e-a1c4-503e8b72931f","category":"session","subagent_type":"general-purpose"}`,
	}
	always := turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Behavior: safety.BehaviorAllow, Destination: safety.DestinationSession,
		Rules: []safety.PermissionRuleValue{{ToolName: "peer_list", RuleContent: `{"category":"session"}`}},
	}}
	tests := []struct {
		name     string
		req      turn.ToolApprovalRequest
		decision turn.ToolApprovalDecision
		want     string
	}{
		{"primary approved", primary, turn.ToolApprovalDecision{Approved: true}, "You approved forebrain to run peer_list this time"},
		{"subagent approved", subagent, turn.ToolApprovalDecision{Approved: true}, "You approved forebrain to run peer_list this time"},
		{"denied", primary, turn.ToolApprovalDecision{Denied: true}, "You did not approve forebrain to run peer_list"},
		{"always this session", primary, always, "You approved forebrain to run peer_list every time this session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := approvalConfirmationText(tt.req, tt.decision)
			if got != tt.want {
				t.Fatalf("confirmation=%q; want %q", got, tt.want)
			}
		})
	}
}

func TestApprovalConfirmationTextRetrieveOutputNeverShowsJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "retrieve_output",
		PermissionToolName: "retrieve_output",
		ToolInputJSON:      `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
		PermissionInput:    `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{
			name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, approved: true,
			want: "You approved Forebrain Harness to search saved output #4 for “internal/clifacade/chat_session_permission_state.go” this time",
		},
		{
			name: "denied", decision: turn.ToolApprovalDecision{Denied: true},
			want: "You did not approve Forebrain Harness to search saved output #4 for “internal/clifacade/chat_session_permission_state.go”",
		},
		{
			name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true},
			want: "You canceled the request to search saved output #4 for “internal/clifacade/chat_session_permission_state.go”",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, test.decision)
			if got != test.want || approved != test.approved {
				t.Fatalf("confirmation=%q approved=%v; want %q, %v", got, approved, test.want, test.approved)
			}
			if strings.Contains(got, "{") || strings.Contains(got, `"query"`) {
				t.Fatalf("confirmation exposed raw JSON: %q", got)
			}
		})
	}
}

func TestApprovalConfirmationTextEnterPlanApproval(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "EnterPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
				ToolName:           toolName,
				PermissionToolName: toolName,
				PermissionInput:    `{"reason":"Need an implementation plan."}`,
			}, turn.ToolApprovalDecision{Approved: true})
			if !approved {
				t.Fatal("approved plan entry must be reported as approved")
			}
			if want := "You approved forebrain to enter plan mode"; msg != want {
				t.Fatalf("confirmation = %q, want %q", msg, want)
			}
		})
	}
}

func TestApprovalConfirmationTextEnterPlanDenial(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "EnterPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, reason := range []string{"", "Use a smaller scope."} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
					PermissionInput:    `{"reason":"Need an implementation plan."}`,
				}, turn.ToolApprovalDecision{Denied: true, DenyReason: reason})
				if approved {
					t.Fatal("denied plan entry must not be reported as approved")
				}
				if want := "You did not approve forebrain to enter plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
				if reason != "" && strings.Contains(msg, reason) {
					t.Fatalf("confirmation must not repeat feedback: %q", msg)
				}
			}
		})
	}
}

func TestExitPlanModeDeniedToolFrameStandsAlone(t *testing.T) {
	var reducer Reducer
	// The gate's wait paints no card on any surface, so the denial the user
	// made is the first and only frame the step produces: it stands alone.
	denied := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "exit-call-1",
		ToolName: "exit_plan_mode",
		Content:  "Please split the plan into milestones.",
		// The words are what makes the card draw: a wordless refusal is the
		// answer the surface already stated in its own confirmation line.
		ToolMeta:  tool.ToolMeta{ToolName: "exit_plan_mode", Status: "denied", DenyFeedback: "Please split the plan into milestones."},
		ToolPhase: "tool_call_completed",
		Timestamp: time.Now(),
	}}).Frames
	if len(denied) != 1 || !strings.Contains(ToolDisplayHeader(denied[0], ""), "Kept planning") {
		t.Fatalf("denied = %#v", denied)
	}
	if got := summaryToolBody(denied[0], "exit_plan_mode"); got != "Please split the plan into milestones." {
		t.Fatalf("denied body = %q", got)
	}
	if toolStatusPending(denied[0]) || !toolStatusDenied(denied[0]) {
		t.Fatalf("denied status not terminal: %#v", denied[0].ToolMeta)
	}
	if denied[0].Duration != 0 {
		t.Fatalf("Kept planning must not carry executor duration: %#v", denied[0])
	}

	empty := denied[0]
	empty.Content = ""
	if got := summaryToolBody(empty, "exit_plan_mode"); got != "" {
		t.Fatalf("empty denial body = %q", got)
	}
}

func TestAllowedRootDeniedReadFrameReplacesPendingCard(t *testing.T) {
	var reducer Reducer
	pending := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "read-call-1",
		ToolName: "read_file",
		ToolMeta: tool.ToolMeta{
			ToolName: "read_file",
			Status:   "awaiting approval",
			Input:    map[string]any{"file_path": "/outside/note.txt", "offset": float64(0), "limit": float64(20)},
		},
		Timestamp: time.Now(),
	}}).Frames
	if len(pending) != 1 || !toolStatusPending(pending[0]) {
		t.Fatalf("pending = %#v", pending)
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	renderer.RenderFrame(pending[0])
	if len(renderer.vm.blocks) != 1 || !toolStatusPending(renderer.vm.blocks[0].frame) {
		t.Fatalf("pending viewport blocks = %#v", renderer.vm.blocks)
	}

	canceled := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "read-call-1",
		ToolName:  "read_file",
		FilePath:  "/outside/note.txt",
		ToolMeta:  tool.ToolMeta{ToolName: "read_file", Status: "canceled", Input: pending[0].ToolMeta.Input},
		ToolPhase: "tool_call_completed",
		Timestamp: time.Now(),
	}}).Frames
	if len(canceled) != 1 || canceled[0].StepID != pending[0].StepID {
		t.Fatalf("canceled = %#v", canceled)
	}
	if toolStatusPending(canceled[0]) || !toolStatusCanceled(canceled[0]) {
		t.Fatalf("canceled status not terminal: %#v", canceled[0].ToolMeta)
	}
	if canceled[0].Duration != 0 || canceled[0].FilePath != "/outside/note.txt" {
		t.Fatalf("canceled frame metadata = %#v", canceled[0])
	}
	if header := ToolDisplayHeader(canceled[0], ""); !strings.Contains(header, "Canceled") || !strings.Contains(header, "/outside/note.txt") {
		t.Fatalf("canceled header = %q", header)
	}
	renderer.RenderFrame(canceled[0])
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("same-step completion appended instead of replacing: %#v", renderer.vm.blocks)
	}
	if toolStatusPending(renderer.vm.blocks[0].frame) || !toolStatusCanceled(renderer.vm.blocks[0].frame) {
		t.Fatalf("viewport block did not become terminal: %#v", renderer.vm.blocks[0].frame)
	}
}

func TestExitPlanChoicesOfferReviewOnlyWhenModelsAreConfigured(t *testing.T) {
	withModels := buildExitPlanChoices(exitPlanReviewRequest(t, "# Plan\n"), 0)
	if len(withModels) != 4 {
		t.Fatalf("choices=%d want 4", len(withModels))
	}
	if got := withModels[3].label; got != "Ask another model to review this plan" {
		t.Fatalf("review label=%q", got)
	}
	if !withModels[3].isPlanReview || withModels[3].allowOnce || withModels[3].denyOnce || withModels[3].cancel {
		t.Fatalf("review choice must decide nothing: %#v", withModels[3])
	}
	// The three verdicts keep their positions so the number keys do not move.
	if withModels[0].label != "Yes, clear context and proceed" || withModels[1].label != "Yes, proceed" ||
		withModels[2].label != "No, keep planning" {
		t.Fatalf("verdict rows moved: %#v", withModels[:3])
	}
	if denyChoiceIndex(withModels) != 2 {
		t.Fatalf("n must still select keep planning, got index %d", denyChoiceIndex(withModels))
	}

	withoutModels := buildExitPlanChoices(turn.ToolApprovalRequest{
		ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode",
	}, 0)
	if len(withoutModels) != 3 {
		t.Fatalf("choices without configured models=%d want 3", len(withoutModels))
	}
	if planReviewChoiceIndex(withoutModels) >= 0 {
		t.Fatal("a session with no configured reviewer must not offer the review row")
	}
}

func TestExitPlanOverlayPicksReviewerWithoutDecidingApproval(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	// "4" selects the review row, Enter opens the picker, "2" picks the model
	// that is not the current one, Enter requests the review.
	decision, err := runOverlayWithKeys(t, req, []byte{'4', '\r', '2', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Approved || decision.Denied || decision.Cancelled {
		t.Fatalf("requesting a review must not decide the approval: %#v", decision)
	}
	if decision.RequestPlanReview == nil {
		t.Fatal("expected a plan review request")
	}
	if got := *decision.RequestPlanReview; got.Provider != "openai" || got.Model != "gpt-5.1" {
		t.Fatalf("selected reviewer=%#v", got)
	}
	if got := decision.RequestPlanReview.ID; got != "row-b" {
		t.Fatalf("selected row=%q, want the id the picker drew", got)
	}
}

// The picker hands over the row it was on, not the first row of the pair it
// shares: two rows of one provider/model are two reviewers, and the row is what
// decides which endpoint and key serve the review.
func TestExitPlanReviewPickerPassesTheRowItChose(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "row-1", Provider: "openai", Model: "gpt-4o",
			Endpoint: "http://one.test/v1", EndpointTail: "/v1"},
		{ID: "row-2", Provider: "openai", Model: "gpt-4o",
			Endpoint: "http://two.test/v1", EndpointTail: "/v1"},
	}
	// "4" selects the review row, Enter opens the picker on the first row, "j"
	// moves to the second, Enter requests the review from that one.
	decision, err := runOverlayWithKeys(t, req, []byte{'4', '\r', 'j', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a plan review request, got %#v", decision)
	}
	if got := decision.RequestPlanReview.ID; got != "row-2" {
		t.Fatalf("selected row=%q, want row-2 — the row the cursor was on", got)
	}
	if got := decision.RequestPlanReview.Endpoint; got != "http://two.test/v1" {
		t.Fatalf("selected endpoint=%q, want the second row's", got)
	}
}

func TestExitPlanOverlayReviewShortcutDefaultsToAnotherModel(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	// "m" opens the picker directly; Enter takes the pre-selected row, which is
	// the first model that is not the one that wrote the plan.
	decision, err := runOverlayWithKeys(t, req, []byte{'m', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a plan review request, got %#v", decision)
	}
	if got := decision.RequestPlanReview.Model; got != "gpt-5.1" {
		t.Fatalf("default reviewer=%q, want the non-current model", got)
	}
}

func TestExitPlanOverlayEscapeLeavesPickerWithApprovalIntact(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	f := newFakeRawSelector(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, f.rs, req, nil)
	done := make(chan struct{})
	var decision turn.ToolApprovalDecision
	var runErr error
	go func() {
		decision, runErr = overlay.Run()
		close(done)
	}()

	// Each write is spaced out because a bare Esc is only recognised as one
	// when no byte follows it within the escape-sequence window.
	f.write([]byte{'m'})
	time.Sleep(120 * time.Millisecond)
	f.write([]byte{0x1b})
	time.Sleep(120 * time.Millisecond)
	// Back on the choice list: pick "Yes, proceed" and commit.
	f.write([]byte{'2', '\r'})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("overlay did not return after leaving the reviewer picker")
	}
	if runErr != nil {
		t.Fatalf("overlay run failed: %v", runErr)
	}
	if decision.RequestPlanReview != nil {
		t.Fatalf("escaping the picker must not request a review: %#v", decision)
	}
	if !decision.Approved || decision.ClearContext {
		t.Fatalf("expected plain approval after leaving the picker: %#v", decision)
	}
}

func TestExitPlanOverlayRendersPickerAndCollectedReviews(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	req.PlanReviews = []turn.PlanReviewNote{{
		Provider: "openai",
		Model:    "gpt-5.1",
		Text:     "Verdict: rework. The plan never says how the change is verified.",
		Duration: 4 * time.Second,
	}}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Here is the plan:",
		"Review by openai/gpt-5.1",
		"never says how the change is verified",
		"Ask another model to review this plan",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("overlay missing %q:\n%s", want, plain)
		}
	}

	overlay.enterPlanReviewMode()
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Which model should review this plan?",
		"anthropic/claude-opus-4-1 ●",
		"openai/gpt-5.1",
		"enter to request the review",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("reviewer picker missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "Yes, proceed") {
		t.Fatalf("picker must replace the verdict rows:\n%s", plain)
	}
}

// A re-submitted plan's approval collected no review of its own — the delivery
// closed the action that did — so it shows the conclusion line of the review
// the planner just absorbed, and it still asks whether to proceed on a plan
// whose file the panel could not read.
func TestExitPlanOverlayRendersLatestReviewVerdict(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	req.LatestReviewVerdict = &turn.PlanReviewVerdict{
		Provider: "openai",
		Model:    "gpt-5.1",
		Line:     "**Verdict: approve with changes** — one test needs its expected output pinned.",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Review by openai/gpt-5.1",
		"Verdict: approve with changes",
		"one test needs its expected output pinned",
		"Would you like to proceed?",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("overlay missing %q:\n%s", want, plain)
		}
	}

	// The verdict is what the panel has to ask about when the plan file is
	// gone: the question belongs to the conclusion line, not to the file.
	empty := exitPlanReviewRequest(t, "")
	empty.LatestReviewVerdict = req.LatestReviewVerdict
	lines, _ = newApprovalOverlay(context.Background(), io.Discard, nil, empty, nil).buildApprovalContent(100)
	if plain := stripANSI(strings.Join(lines, "\n")); !strings.Contains(plain, "Would you like to proceed?") {
		t.Fatalf("verdict-only panel must still ask to proceed:\n%s", plain)
	}
}

// The picker asks its own question in the verdict line's place instead of below
// it: the panel asks one thing at a time, and the proceed question is not
// answerable while the model list holds the keys. A blank line separates the
// question from the models it asks about.
func TestExitPlanReviewPickerQuestionTakesTheVerdictLine(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	lines := func(picking bool) []string {
		overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
		if picking {
			overlay.enterPlanReviewMode()
		}
		rendered, _ := overlay.buildApprovalContent(100)
		out := make([]string, len(rendered))
		for i, line := range rendered {
			out[i] = stripANSI(line)
		}
		return out
	}
	at := func(lines []string, want string) int {
		for i, line := range lines {
			if strings.Contains(line, want) {
				return i
			}
		}
		return -1
	}
	const (
		proceed  = "Would you like to proceed?"
		question = "Which model should review this plan?"
	)
	verdict, picking := lines(false), lines(true)
	proceedAt := at(verdict, proceed)
	if proceedAt < 0 {
		t.Fatalf("the verdict list must ask %q:\n%s", proceed, strings.Join(verdict, "\n"))
	}
	if got := at(picking, proceed); got >= 0 {
		t.Fatalf("the picker repeated the verdict question on line %d:\n%s", got, strings.Join(picking, "\n"))
	}
	questionAt := at(picking, question)
	if questionAt != proceedAt {
		t.Fatalf("the question is on line %d, want the verdict line %d:\n%s",
			questionAt, proceedAt, strings.Join(picking, "\n"))
	}
	if questionAt+1 >= len(picking) || strings.TrimSpace(picking[questionAt+1]) != "" {
		t.Fatalf("no blank line between the question and the models:\n%s", strings.Join(picking, "\n"))
	}
	if questionAt+2 >= len(picking) || !strings.Contains(picking[questionAt+2], "anthropic/claude-opus-4-1") {
		t.Fatalf("the model rows do not start under the blank line:\n%s", strings.Join(picking, "\n"))
	}
}

// exitPlanReviewPickerLines draws the reviewer picker the way the overlay does
// and returns its lines with their styling stripped.
func exitPlanReviewPickerLines(t *testing.T, req turn.ToolApprovalRequest, width int) []string {
	t.Helper()
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanReviewMode()
	rendered, _ := overlay.buildApprovalContent(width)
	lines := make([]string, len(rendered))
	for i, line := range rendered {
		lines[i] = stripANSI(line)
	}
	return lines
}

// The reviewer picker is the model list's two columns: the provider/model, then
// where that model's requests go — two rows of one provider tell each other
// apart by it — and every endpoint starts at the same display column.
func TestExitPlanReviewPickerRendersTwoColumns(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n\nStep one.\n"), 120)
	endpoints := map[string]string{
		"openai/gpt-5.1":            "https://api.openai.com/v1/chat/completions",
		"anthropic/claude-opus-4-1": "https://api.anthropic.com/v1/messages",
	}
	column := -1
	for name, endpoint := range endpoints {
		line := ""
		for _, candidate := range lines {
			if strings.Contains(candidate, name) && strings.Contains(candidate, endpoint) {
				line = candidate
			}
		}
		if line == "" {
			t.Fatalf("%q does not share a line with its endpoint %q:\n%s", name, endpoint, strings.Join(lines, "\n"))
		}
		at := displayLineWidth(line[:strings.Index(line, endpoint)])
		if column == -1 {
			column = at
			continue
		}
		if at != column {
			t.Fatalf("endpoint columns differ: %d and %d\n%s", column, at, strings.Join(lines, "\n"))
		}
	}
	// The name column is the names alone: the endpoint column clears the
	// model-in-force mark by one cell — the lead, the widest name, the fixed
	// gap and that one cell. A name that fills the column would otherwise hand
	// the ● the whole gap.
	longest := "anthropic/claude-opus-4-1"
	if want := displayLineWidth(panelIndent) + displayLineWidth(longest) +
		planReviewMarkRoom() + 1; column != want {
		t.Fatalf("endpoint column = %d, want %d (lead + marked name cell + 1)\n%s", column, want, strings.Join(lines, "\n"))
	}
	// …and the ● keeps one cell of its own before the endpoint: the mark ends
	// the name cell instead of eating the column gap.
	marked := ""
	for _, line := range lines {
		if strings.Contains(line, longest+" "+selectorCheckedGlyph) && strings.Contains(line, "https://") {
			marked = line
		}
	}
	if marked == "" {
		t.Fatalf("no marked row names %q and its endpoint:\n%s", longest, strings.Join(lines, "\n"))
	}
	glyphAt := displayLineWidth(marked[:strings.Index(marked, selectorCheckedGlyph)])
	urlAt := displayLineWidth(marked[:strings.Index(marked, "https://")])
	if gap := urlAt - glyphAt - displayLineWidth(selectorCheckedGlyph); gap < 1 {
		t.Fatalf("%d cells stand between the ● and the URL, want at least 1: %q", gap, marked)
	}
}

// The model in force carries the ● the pickers use, right after its name, in
// the accent colour; no row spells out "(current)".
func TestExitPlanReviewPickerMarksCurrentWithGlyph(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n"), 120)
	for _, line := range lines {
		switch {
		case strings.Contains(line, "anthropic/claude-opus-4-1"):
			if !strings.Contains(line, "claude-opus-4-1 "+selectorCheckedGlyph) {
				t.Fatalf("the model in force carries no ●: %q", line)
			}
		case strings.Contains(line, "openai/gpt-5.1"):
			if strings.Contains(line, selectorCheckedGlyph) {
				t.Fatalf("a model that is not in force carries the ●: %q", line)
			}
		}
	}
	if plain := strings.Join(lines, "\n"); strings.Contains(plain, "(current)") {
		t.Fatalf("the picker spells out the current model instead of marking it:\n%s", plain)
	}
}

// The picker has no row numbers: nothing left to number, and no digit to jump
// to one.
func TestExitPlanReviewPickerHasNoRowNumbers(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n"), 120)
	plain := strings.Join(lines, "\n")
	if !strings.Contains(plain, "anthropic/claude-opus-4-1") || !strings.Contains(plain, "openai/gpt-5.1") {
		t.Fatalf("the picker does not draw its models:\n%s", plain)
	}
	for _, numbered := range []string{"1. anthropic/claude-opus-4-1", "2. openai/gpt-5.1", "1. openai/gpt-5.1", "2. anthropic/claude-opus-4-1", "1. "} {
		if strings.Contains(plain, numbered) {
			t.Fatalf("the picker numbers its rows (%q):\n%s", numbered, plain)
		}
	}
}

// Narrow, the list stacks whole: each name takes its own line and its endpoint
// hangs under it, at the cursor's width, never beside a name it cannot line up
// with.
func TestExitPlanReviewPickerStacksWhenNarrow(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{Provider: "anthropic", Model: "claude-opus-4-1-reasoning-long",
			Endpoint: "https://api.anthropic.com/v1/messages", EndpointTail: "/v1/messages"},
		{Provider: "openai", Model: "gpt-5.1",
			Endpoint: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions"},
	}
	const width = 68
	lines := exitPlanReviewPickerLines(t, req, width)
	for _, name := range []string{"anthropic/claude-opus-4-1-reasoning-long", "openai/gpt-5.1"} {
		at := -1
		for i, line := range lines {
			if strings.Contains(line, name) {
				at = i
			}
		}
		if at < 0 {
			t.Fatalf("%q is not drawn:\n%s", name, strings.Join(lines, "\n"))
		}
		if strings.Contains(lines[at], "https://") {
			t.Fatalf("%q shares its line with an endpoint:\n%s", name, strings.Join(lines, "\n"))
		}
		if at+1 >= len(lines) || !strings.Contains(lines[at+1], "https://") {
			t.Fatalf("%q has no endpoint under it:\n%s", name, strings.Join(lines, "\n"))
		}
		if !strings.HasPrefix(lines[at+1], "  https://") {
			t.Fatalf("the endpoint under %q is not hung at the cursor's width: %q", name, lines[at+1])
		}
	}
	for _, line := range lines {
		if got := displayLineWidth(line); got > width {
			t.Fatalf("row %q is %d columns wide, want at most %d", line, got, width)
		}
	}
}

// The digits are no shortcuts here any more: only ↑/↓ and j/k move the
// selection, so the number a user reads on a keyboard hints nothing it cannot do.
func TestExitPlanReviewPickerIgnoresDigitKeys(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{Provider: "anthropic", Model: "claude-opus-4-1", Current: true},
		{Provider: "zhipuai", Model: "glm-5.3"},
		{Provider: "deepseek", Model: "deepseek-v4-flash"},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanReviewMode()
	// The picker opens on the first model that is not the one in force.
	if overlay.planReviewCursor != 1 {
		t.Fatalf("cursor = %d, want the first model that is not in force", overlay.planReviewCursor)
	}
	for _, r := range []rune{'1', '2', '3', '9'} {
		if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyRune, r: r}); done {
			t.Fatalf("%q ended the picker", r)
		}
		if overlay.planReviewCursor != 1 {
			t.Fatalf("%q moved the cursor to %d", r, overlay.planReviewCursor)
		}
	}
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown}); done || overlay.planReviewCursor != 2 {
		t.Fatalf("Down left the cursor at %d (done=%v)", overlay.planReviewCursor, done)
	}
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyUp}); done || overlay.planReviewCursor != 1 {
		t.Fatalf("Up left the cursor at %d (done=%v)", overlay.planReviewCursor, done)
	}
}

func TestExitPlanOverlayFeedbackSaysTheReviewIsSentAlong(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviews = []turn.PlanReviewNote{{Provider: "openai", Model: "gpt-5.1", Text: "Verdict: rework."}}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.feedback = feedbackPlanDeny

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "The review above is sent to Forebrain Harness with your feedback.") {
		t.Fatalf("feedback editor must say the review travels with it:\n%s", plain)
	}
}

func TestApprovalConfirmationTextPlanReviewRequest(t *testing.T) {
	msg, ok := approvalConfirmationText(
		turn.ToolApprovalRequest{ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode"},
		turn.ToolApprovalDecision{RequestPlanReview: &turn.PlanReviewModelOption{
			Provider: "openai", Model: "gpt-5.1",
		}},
	)
	if !ok {
		t.Fatal("a review request is not a rejection")
	}
	if want := "You asked openai/gpt-5.1 to review the plan"; msg != want {
		t.Fatalf("confirmation = %q, want %q", msg, want)
	}
}

// stubRawInputController is defined in run_test.go.

// TestNestedAcquireComposerInputIsRefused pins the ownership contract: a
// modal owns the terminal for its whole lifetime, not just while a read is in
// flight, so a second modal that asks for it while the first is open is told
// it is busy. Letting it in through the gaps between the first modal's reads
// is what used to put two readers on one fd — the split-escape freeze — and
// an inner release then resumed the reader under the still-open outer modal.
// The owner's release is the one that resumes the reader.
func TestNestedAcquireComposerInputIsRefused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Start from a known-clean state: force-resume the reader and reset the
	// nestable pause depth so a stale depth from a prior test can't interfere.
	resumeInteractiveInputRead()
	interactiveInputPauseDepth.Store(0)
	t.Cleanup(func() {
		interactiveInputPauseDepth.Store(0)
		resumeInteractiveInputRead()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	defer cancel()
	// Drain events in the background so the middle goroutine never blocks the
	// inner reader on ch<- (mimicking the main loop consuming events).
	go func() {
		for range events {
		}
	}()

	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	rs := newRawSelector(r, renderer)

	// Outer selector acquires stdin (pauses the background reader).
	releaseOuter, err := rs.acquireComposerInput()
	if err != nil {
		t.Fatalf("outer acquireComposerInput: %v", err)
	}
	defer releaseOuter()
	if !interactiveInputPaused.Load() {
		t.Fatal("expected reader paused after outer acquireComposerInput")
	}

	// A second modal asking for the terminal while the first owns it is
	// refused — the caller surfaces "another dialog is active" instead of
	// interleaving its reads with the owner's.
	if release, err := rs.acquireComposerInput(); !errors.Is(err, errStdinBusy) {
		release()
		t.Fatalf("nested acquireComposerInput = %v, want %v", err, errStdinBusy)
	}
	if !interactiveInputPaused.Load() {
		t.Fatal("a refused nested acquire must leave the reader paused")
	}

	// The owner's release resumes the reader.
	releaseOuter()
	// Give the reader a moment to observe the resume.
	deadline := time.Now().Add(time.Second)
	for interactiveInputPaused.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if interactiveInputPaused.Load() {
		t.Fatal("expected reader resumed after outer release")
	}
}

// TestPendingEscapeClearedOnPause reproduces the freeze caused by a partial SGR
// mouse escape sequence left in the middle goroutine's pendingEscape buffer
// when a modal overlay (approval overlay, slash selector) opens via
// acquireComposerInput and consumes the remaining bytes via readKey.
//
// Scenario:
//  1. A partial SGR mouse report (ESC [ < 6) arrives and is stored in
//     pendingEscape by the middle goroutine, which waits for the M/m
//     terminator.
//  2. A modal overlay opens (acquireComposerInput), pausing the background
//     reader. The overlay's readKey() consumes the remaining bytes (4;10;5M)
//     directly from stdin.
//  3. The overlay closes (releaseInteractiveInputPause), resuming the reader.
//  4. New keyboard input arrives, but pendingEscape still holds the stale
//     partial SGR prefix. isSGRMousePrefix returns true, sgrMouseComplete
//     returns false, and the unconditional continue swallows EVERY
//     subsequent byte. The TUI is permanently frozen: no keyboard, no
//     mouse, no Ctrl+C.
//
// The fix clears pendingEscape when the reader is paused (in the middle
// goroutine's time.After case), so the stale partial sequence is discarded
// before new input arrives. A 32-byte length guard provides defense-in-depth.
func TestPendingEscapeClearedOnPause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start from a known-clean state.
	resumeInteractiveInputRead()
	interactiveInputPauseDepth.Store(0)
	t.Cleanup(func() {
		interactiveInputPauseDepth.Store(0)
		resumeInteractiveInputRead()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	defer cancel()

	// Drain events in the background, counting input events (draft/line).
	eventCount := make(chan inputEvent, 64)
	go func() {
		for ev := range events {
			eventCount <- ev
		}
		close(eventCount)
	}()

	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	rs := newRawSelector(r, renderer)

	// 1. Write a partial SGR mouse sequence. The middle goroutine stores it
	//    in pendingEscape and waits for the M/m terminator.
	partialSGR := []byte{0x1b, '[', '<', '6'}
	if _, err := w.Write(partialSGR); err != nil {
		t.Fatalf("write partial SGR: %v", err)
	}
	// Wait for the inner reader to read and the middle goroutine to process.
	time.Sleep(100 * time.Millisecond)

	// 2. Simulate a modal overlay: pause the reader, consume the remaining
	//    bytes via readKey, then resume.
	release, acquired := rs.tryAcquireComposerInput()
	if !acquired {
		t.Fatal("tryAcquireComposerInput failed")
	}
	// Wait for the middle goroutine's time.After case to clear pendingEscape
	// (the root-cause fix). 5ms is enough since the timer fires every 1ms.
	time.Sleep(50 * time.Millisecond)

	// 3. Write the remaining bytes of the SGR mouse sequence. The reader is
	//    paused, so readKey() will consume them directly from the pipe.
	rest := []byte("4;10;5M")
	if _, err := w.Write(rest); err != nil {
		t.Fatalf("write rest: %v", err)
	}
	// Consume the remaining bytes via readKey (simulating the approval
	// overlay reading from stdin).
	for i := 0; i < len(rest); i++ {
		if _, err := rs.readKey(); err != nil {
			t.Fatalf("readKey %d: %v", i, err)
		}
	}

	// 4. Release the reader (approval overlay closes).
	release()

	// 5. Write normal keyboard input. A carriage return produces an
	//    inputEventLine that the main loop would consume.
	if _, err := w.Write([]byte("hi\r")); err != nil {
		t.Fatalf("write hi: %v", err)
	}

	// 6. Verify that keyboard events are produced (not swallowed by a stale
	//    pendingEscape buffer). Without the fix, every byte of "hi\r" would
	//    be appended to pendingEscape (which starts with ESC [ <), and
	//    isSGRMousePrefix would swallow them all - no events would ever be
	//    produced.
	gotEvent := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case ev, ok := <-eventCount:
			if !ok {
				break
			}
			// Accept any user-input event: line (Enter), draft (typed char),
			// paste (burst-flushed), or hotkey.
			if ev.kind != inputEventDone && ev.kind != inputEventMouseClick &&
				ev.kind != inputEventMouseWheel && ev.kind != inputEventMouseMove &&
				ev.kind != inputEventMousePress && ev.kind != inputEventMouseDrag &&
				ev.kind != inputEventMouseRelease {
				gotEvent = true
			}
		case <-time.After(50 * time.Millisecond):
		}
		if gotEvent {
			break
		}
	}
	if !gotEvent {
		t.Fatal("BUG REPRODUCED: no input events produced after modal overlay - " +
			"pendingEscape corruption froze the input pipeline")
	}
}

func TestLineSelectorSelectByIndex(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "2", nil
	})
	got, ok, err := selector.Select("pick", []string{"one", "two"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "two" {
		t.Fatalf("unexpected select result: ok=%v value=%q", ok, got)
	}
}

func TestLineSelectorSelectFallsBackToDefault(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "", nil
	})
	got, ok, err := selector.Select("pick", []string{"one", "two"}, "one")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "one" {
		t.Fatalf("unexpected select result: ok=%v value=%q", ok, got)
	}
}

func TestLineSelectorSelectOutputUsesCRLF(t *testing.T) {
	var out strings.Builder
	selector := NewSelector(&out, func(context.Context) (string, error) {
		return "", nil
	})

	_, _, err := selector.Select("Command", []string{"/model", "/permissions", "/skills"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}

	got := out.String()
	if strings.Contains(got, "\n") {
		for i := 0; i < len(got); i++ {
			if got[i] == '\n' && (i == 0 || got[i-1] != '\r') {
				t.Fatalf("selector output contains bare newline: %q", got)
			}
		}
	}
}

// A picker lists each option on one line and answers with the option itself,
// trimmed; blank options are not listed.
func TestPickerOptionsListOneLineAndAnswerTheOption(t *testing.T) {
	display, values := pickerOptions([]string{"  alpha\tbeta  ", "  ", "alpha beta", "line1\nline2"})
	if strings.Join(display, "|") != "alpha beta|alpha beta|line1 line2" {
		t.Fatalf("display = %q", display)
	}
	if strings.Join(values, "|") != "alpha\tbeta|alpha beta|line1\nline2" {
		t.Fatalf("values = %q", values)
	}
}

func TestLineSelectorInputAndConfirm(t *testing.T) {
	lines := []string{" typed  ", "y"}
	i := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		if i >= len(lines) {
			return "", errors.New("unexpected read")
		}
		v := lines[i]
		i++
		return v, nil
	})
	value, ok, err := selector.Input("name", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || value != "typed" {
		t.Fatalf("unexpected input result: ok=%v value=%q", ok, value)
	}
	confirmed, ok, err := selector.Confirm("confirm", false)
	if err != nil {
		t.Fatalf("Confirm error: %v", err)
	}
	if !ok || !confirmed {
		t.Fatalf("unexpected confirm result: ok=%v value=%v", ok, confirmed)
	}
}

func TestLineSelectorInputAllowsEmptyValue(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "", nil
	})
	value, ok, err := selector.Input("optional", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || value != "" {
		t.Fatalf("unexpected empty input result: ok=%v value=%q", ok, value)
	}
}

func TestLineSelectorMemorySettingsTransactionalFlow(t *testing.T) {
	lines := []string{"1", "save"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsSave || !result.Enabled {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetGoBackRetainsStagedSettings(t *testing.T) {
	// 1=toggle the switch, 2=open the reset submenu, 3=go back within it, save.
	lines := []string{"1", "2", "3", "save"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsSave || !result.Enabled {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetConfirmsProjectScope(t *testing.T) {
	lines := []string{"2", "1"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetProject {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetConfirmsEverything(t *testing.T) {
	lines := []string{"2", "2"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetAll {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMultiSelectByIndexAndDefault(t *testing.T) {
	t.Run("select by comma separated indexes", func(t *testing.T) {
		selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
			return "1, 3", nil
		})
		got, ok, err := selector.MultiSelect("pick many", []string{"one", "two", "three"}, []string{"two"})
		if err != nil {
			t.Fatalf("MultiSelect error: %v", err)
		}
		if !ok {
			t.Fatalf("expected ok")
		}
		if strings.Join(got, ",") != "one,three" {
			t.Fatalf("unexpected multi select result: %q", strings.Join(got, ","))
		}
	})

	t.Run("empty input keeps defaults", func(t *testing.T) {
		selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
			return "", nil
		})
		got, ok, err := selector.MultiSelect("pick many", []string{"one", "two", "three"}, []string{"two"})
		if err != nil {
			t.Fatalf("MultiSelect error: %v", err)
		}
		if !ok {
			t.Fatalf("expected ok")
		}
		if strings.Join(got, ",") != "two" {
			t.Fatalf("unexpected defaults result: %q", strings.Join(got, ","))
		}
	})
}

func TestPlanTitle(t *testing.T) {
	t.Parallel()
	if got := planTitle(event.PlanUpdatedPayload{}); got != "Updated Plan" {
		t.Fatalf("got %q", got)
	}
	if got := planTitle(event.PlanUpdatedPayload{Title: "  My Plan  "}); got != "My Plan" {
		t.Fatalf("got %q", got)
	}
}

func TestPlanText(t *testing.T) {
	t.Parallel()
	got := planText(event.PlanUpdatedPayload{
		Items: []event.PlanUpdateItem{
			{Status: "done", Content: "ship"},
			{Status: "in_progress", Content: "build"},
			{Status: "", Content: "todo"},
		},
	})
	want := "✓ ship\n▣ build\n□ todo"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestTextEmptyPlanAndBlankItems(t *testing.T) {
	t.Parallel()
	if got := planText(event.PlanUpdatedPayload{}); got != "(empty plan)" {
		t.Fatalf("got %q", got)
	}
	if got := planText(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{{Content: "   "}}}); got != "(empty plan)" {
		t.Fatalf("got %q", got)
	}
}

func TestStatusGlyphVariants(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"completed":   "✓",
		"done":        "✓",
		"in-progress": "▣",
		"active":      "▣",
		"cancelled":   "✕",
		"canceled":    "✕",
		"unknown":     "□",
	}
	for in, want := range cases {
		if got := statusGlyph(in); got != want {
			t.Fatalf("%q => %q, want %q", in, got, want)
		}
	}
}

type stubReviewer struct {
	text string
	err  error
	seen turn.Request
}

func (s *stubReviewer) Review(_ context.Context, req turn.Request) (turn.PlanReviewResult, error) {
	s.seen = req
	if s.err != nil {
		return turn.PlanReviewResult{}, s.err
	}
	return turn.PlanReviewResult{Model: req.Model, Text: s.text, Duration: time.Second}, nil
}

// newPlanReviewSession builds a session holding one pending exit_plan_mode
// approval and a plan file on disk, with the reviewer stubbed out.
func newPlanReviewSession(t *testing.T, reviewer turn.Reviewer) (*ChatSession, *state.ActionService, string) {
	t.Helper()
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
	// The parked run the approval gate holds, with the run store the review's
	// events persist to: the reviews live on the conversation now, so both
	// must exist exactly as they do in production.
	runs := &state.RunStore{DB: db}
	parkedRun, err := runs.CreateRun(ctx, "session-1", "plan the work")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parkedRun.ID, state.Wait{
		RunID: parkedRun.ID, ActionID: act.ID, ToolName: "exit_plan_mode", ToolInputJSON: "{}",
	}); err != nil {
		t.Fatalf("SetWaitingAction: %v", err)
	}

	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		RunSvc:    runs,
		Runner:    &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	settleAsyncResumesOnCleanup(t, cs)
	// The production wiring (notify.go) routes the runner's events back into
	// the session's own notification path; the review's card travels on it.
	cs.runner().Events = event.SinkFunc(cs.publishRunEvent)
	cs.planReviewerFactory = func(turn.Model) (turn.Reviewer, error) {
		return reviewer, nil
	}
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")
	return cs, actions, act.ID
}

// appendPlanReviewedEvent stores one plan_reviewed event the way a finished
// reviewer publishes it, for races constructed deterministically.
func appendPlanReviewedEvent(t *testing.T, runs *state.RunStore, sessionID, actionID, reviewID, text string) {
	t.Helper()
	payload, err := json.Marshal(event.PlanReviewedPayload{
		ActionID: actionID, ReviewID: reviewID,
		Provider: "openai", Model: "gpt-5.1",
		Text: text, DurationMs: 125000, Outcome: "done",
	})
	if err != nil {
		t.Fatalf("marshal plan_reviewed: %v", err)
	}
	if _, err := runs.AppendSessionEvent(context.Background(), state.SessionEvent{
		ID: "plan-review:" + reviewID + ":reviewed", SessionID: sessionID,
		Type: event.RunEventPlanReviewed, Payload: payload,
	}); err != nil {
		t.Fatalf("append plan_reviewed: %v", err)
	}
}

// listApprovalResolvedEvents reads one conversation's approval_resolved
// records back exactly as a reload would.
func listApprovalResolvedEvents(t *testing.T, runs *state.RunStore, sessionID string) []event.ApprovalResolvedPayload {
	t.Helper()
	records, err := runs.ListSessionEventsOfType(context.Background(), sessionID, event.RunEventApprovalResolved, 0)
	if err != nil {
		t.Fatalf("list approval_resolved: %v", err)
	}
	out := make([]event.ApprovalResolvedPayload, 0, len(records))
	for _, record := range records {
		var payload event.ApprovalResolvedPayload
		if json.Unmarshal(record.Payload, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

// Behavior contract, revised 2026-10-08: a completed review delivers itself.
// The approval closes as a marker denial the moment the reviewer finishes, so
// the planner revises against the review and re-submits its own exit_plan_mode
// — what the user approves from then on has already absorbed the review. A
// deny the user submits after that lands on a resolved action: it converges
// idempotently and never overwrites the marker.
func TestPlanReviewAutoDeliversAndALateUserDenyConverges(t *testing.T) {
	ctx := context.Background()
	reviewer := &stubReviewer{text: "Verdict: rework. No verification step."}
	cs, actions, actionID := newPlanReviewSession(t, reviewer)

	err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{ID: "row-2", Provider: "openai", Model: "gpt-5.1"},
	})
	if err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	if !strings.Contains(reviewer.seen.Plan, "1. Ship it.") {
		t.Fatalf("reviewer did not receive the plan: %#v", reviewer.seen)
	}
	if reviewer.seen.Model.Model != "gpt-5.1" {
		t.Fatalf("reviewer model = %#v", reviewer.seen.Model)
	}
	if reviewer.seen.Model.ID != "row-2" {
		t.Fatalf("reviewer row = %q, want the row the picker chose", reviewer.seen.Model.ID)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("a completed review delivers itself; status=%s error=%q", act.Status, act.Error)
	}
	awaitResumeClaimed(t, cs, "session-1")

	// The gate the delivery closed does not come back: the next approval the
	// user sees is the revised plan's own.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}

	// A deny the user submits after the delivery — the race window where they
	// answered while the reviewer was finishing — lands on the resolved
	// action. It must converge without error and leave the stored marker
	// alone: the delivery already told the planner everything.
	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		Denied: true, DenyReason: "I disagree about the verification step.",
	}); err != nil {
		t.Fatalf("a late deny must converge idempotently: %v", err)
	}
	act, err = actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("the late deny overwrote the delivery; status=%s error=%q", act.Status, act.Error)
	}
}

// The race the other way round — the user's typed deny commits while the
// reviewer is still finishing — keeps the old composition: the resume ranks
// the user's words above the review, and the stored row keeps only the words.
func TestDeniedExitPlanResumeRanksTheUsersWordsAboveTheReview(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})

	if _, err := actions.Deny(ctx, actionID, "I disagree about the verification step."); err != nil {
		t.Fatalf("deny: %v", err)
	}
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", "Verdict: rework. No verification step.")

	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if !strings.Contains(resumeState.DenyReason, "No verification step") ||
		!strings.Contains(resumeState.DenyReason, "I disagree about the verification step.") {
		t.Fatalf("the resumed denial lost the review or the user's words: %q", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "I disagree about the verification step." {
		t.Fatalf("DenyFeedback = %q, want only the user's words", resumeState.DenyFeedback)
	}
}

func TestPlanReviewReachesThePlannerWhenTheUserTypesNothing(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework."})

	// The user's deny wins the race with an in-flight review: the review lands
	// after the decision, its delivery finds nothing pending, and the plain
	// denial the user made is what resumes. Constructed directly — deny, then
	// the review event the finished reviewer would have published — so the
	// race is deterministic.
	if _, err := actions.Deny(ctx, actionID, ""); err != nil {
		t.Fatalf("deny: %v", err)
	}
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", "Verdict: rework.")
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Error != "" {
		t.Fatalf("a denial with no typed feedback stores no words, got %q", act.Error)
	}

	// A plain denial still carries the review to the planner: the resume
	// composes it even when the user said nothing of their own.
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	if got := tool.ToolApprovalResumeFromContext(agBase).DenyReason; !strings.Contains(got, "Verdict: rework.") {
		t.Fatalf("a plain denial must still carry the review: %q", got)
	}
}

// A completed review is delivered, not displayed and forgotten: the approval
// closes as a denial carrying the delivery marker, the planner's resume leads
// with the delivery instruction and carries the review, and neither the marker
// nor a user's words the user never typed reach anyone.
func TestPlanReviewAutoDeliversToPlannerAfterDone(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework the cache story."})

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied {
		t.Fatalf("a completed review delivers itself to the planner; status=%s", act.Status)
	}
	if act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("stored denial = %q, want the delivery marker", act.Error)
	}

	// The delivery is durable: the resolution event names the denial, so a
	// reload replays the handoff instead of re-prompting the old approval.
	resolved := listApprovalResolvedEvents(t, cs.runSvc(), "session-1")
	if len(resolved) != 1 {
		t.Fatalf("approval_resolved events = %d, want the delivery's one", len(resolved))
	}
	if resolved[0].Decision != string(state.ActionDenied) || resolved[0].Reason != turn.PlanReviewDeliveredReason {
		t.Fatalf("delivery event = %#v, want the marker denial", resolved[0])
	}
	awaitResumeClaimed(t, cs, "session-1")

	// The gate no longer re-prompts: the planner is revising, and the approval
	// the user will see next is the revised plan's own.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}

	// The resume the planner runs under: instruction header plus the review,
	// never the marker, and no user feedback claimed.
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if !strings.Contains(resumeState.DenyReason, "The plan review you asked for has returned.") ||
		!strings.Contains(resumeState.DenyReason, "Verdict: rework the cache story.") ||
		strings.Contains(resumeState.DenyReason, turn.PlanReviewDeliveredReason) {
		t.Fatalf("the delivered resume lost the review or leaked the marker: %q", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "" {
		t.Fatalf("DenyFeedback = %q, want empty: delivery claims no user words", resumeState.DenyFeedback)
	}
	if !resumeState.DeliveredReview {
		t.Fatal("the delivered resume must carry the delivery flag: its display half has no user words")
	}
}

func TestPlanReviewFailureKeepsTheApprovalAndReportsIt(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{err: errors.New("upstream 429")})
	notified := make(chan any, 8)
	cs.PrependUINotify(func(msg any) {
		notified <- msg
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("a failed review must not fail the turn: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionPending {
		t.Fatalf("status=%s want the approval still pending", act.Status)
	}
	// A failed review is a report, not a review: the next prompt for this
	// approval offers none.
	var notes []turn.PlanReviewNote
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		notes = prompted.PlanReviews
	}
	if len(notes) != 0 {
		t.Fatal("a failed review must not be stored as a review")
	}

	// The review's own card reports the failure — the old "Plan review by …
	// failed" notice is gone, because saying it twice is repetition.
	var started *PlanReviewStartedMsg
	var reviewed *PlanReviewReviewedMsg
	deadline := time.After(2 * time.Second)
	for reviewed == nil {
		select {
		case msg := <-notified:
			switch m := msg.(type) {
			case PlanReviewStartedMsg:
				started = &m
			case PlanReviewReviewedMsg:
				reviewed = &m
			case NewMessageMsg:
				if m.Msg.Kind == MsgKindError {
					t.Fatalf("a second failure notice was printed beside the card: %q", m.Msg.Content)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for the review card events")
		}
	}
	if started == nil || started.ReviewID != reviewed.ReviewID {
		t.Fatalf("the review events do not share one id: %#v %#v", started, reviewed)
	}
	var r Reducer
	_ = r.Reduce(*started)
	card := lastFanoutFrame(t, r.Reduce(*reviewed))
	if card.Summary != "Failed to start 1 plan-reviewer task" {
		t.Fatalf("card header = %q, want Failed to start 1 plan-reviewer task", card.Summary)
	}
	if !strings.Contains(card.FanoutCallError, "upstream 429") {
		t.Fatalf("card error = %q, want the failure reason", card.FanoutCallError)
	}
}

func TestPlanReviewRefusedForAnApprovalThatIsNotAnExitPlan(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "ls"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()

	err = cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	})
	if err == nil || !strings.Contains(err.Error(), "only valid for an exit-plan decision") {
		t.Fatalf("error = %v, want a refusal for a non-exit-plan action", err)
	}
}

// Every review announces itself and closes itself: the started event is what
// lets a surface draw a "Starting … plan-reviewer task" card whose failure
// before the run opens still has a record, and the ended event carries the
// outcome. The review id ties them, and the reviewer's spawned event points
// back at it the way any subagent's points at the call that dispatched it.
func TestPlanReviewPublishesItsStartAndEnd(t *testing.T) {
	ctx := context.Background()
	type reviewEvt struct {
		typ, reviewID, outcome, text string
	}
	collect := func(cs *ChatSession) *[]reviewEvt {
		events := &[]reviewEvt{}
		cs.runner().Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
			switch evt.Type {
			case event.RunEventPlanReviewStarted:
				var p event.PlanReviewStartedPayload
				if json.Unmarshal(evt.Payload, &p) == nil {
					*events = append(*events, reviewEvt{typ: evt.Type, reviewID: p.ReviewID})
				}
			case event.RunEventPlanReviewed:
				var p event.PlanReviewedPayload
				if json.Unmarshal(evt.Payload, &p) == nil {
					*events = append(*events, reviewEvt{typ: evt.Type, reviewID: p.ReviewID, outcome: p.Outcome, text: p.Text})
				}
			}
			return nil
		})
		return events
	}

	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{err: errors.New("upstream 429")})
	failed := collect(cs)
	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("a failed review must not fail the turn: %v", err)
	}
	if act, err := actions.Get(ctx, actionID); err != nil || act.Status != state.ActionPending {
		t.Fatalf("a failed review must leave the approval pending, got %v %v", act, err)
	}
	if len(*failed) != 2 ||
		(*failed)[0].typ != event.RunEventPlanReviewStarted ||
		(*failed)[1].typ != event.RunEventPlanReviewed ||
		(*failed)[0].reviewID != (*failed)[1].reviewID ||
		(*failed)[1].outcome != "failed" {
		t.Fatalf("a failed review must publish a started/reviewed pair with one id, got %#v", *failed)
	}

	okSession, okActions, okAction := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework. No verification step."})
	done := collect(okSession)
	if err := okSession.completeSurfaceToolApprovalDecision(ctx, okAction, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	// Contract revised 2026-10-08: a completed review no longer leaves the
	// approval pending — it delivers itself, closing the gate as the marker
	// denial so the planner revises against it.
	if act, err := okActions.Get(ctx, okAction); err != nil ||
		act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("a completed review delivers itself, got %v %v", act, err)
	}
	if len(*done) != 2 ||
		(*done)[1].outcome != "done" ||
		!strings.Contains((*done)[1].text, "No verification step") {
		t.Fatalf("a completed review must publish done with its text, got %#v", *done)
	}

	// The shared review flow carries the review id as the run's tool-use id,
	// which is what the reviewer's spawned event names as its parent.
	var capturedToolUseID string
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(c context.Context) (string, error) {
			capturedToolUseID = tool.ToolUseIDFromContext(c)
			return "Verdict: fine.", nil
		},
	}}
	real, _ := newReviewRunSession(t, executor)
	reviewer, err := real.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, real, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("run the shared review flow: %v", err)
	}
	if len(flowEvents) != 2 {
		t.Fatalf("the flow must publish a started/reviewed pair, got %#v", flowEvents)
	}
	var started event.PlanReviewStartedPayload
	if json.Unmarshal(flowEvents[0].Payload, &started) != nil {
		t.Fatalf("started payload: %s", flowEvents[0].Payload)
	}
	if capturedToolUseID != started.ReviewID {
		t.Fatalf("review run tool-use id = %q, want the review id %q", capturedToolUseID, started.ReviewID)
	}
}

// The reviewer's answer belongs to its own view. The main conversation gets
// the lifecycle card, and the approval overlay gets the review to decide
// with — but a third copy printed as a plan card in the conversation is a
// leak of the reviewer's transcript into a conversation it never joined.
func TestPlanReviewAnswerStaysInTheReviewersView(t *testing.T) {
	ctx := context.Background()
	cs, _, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework. No verification step."})
	planCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindPlan {
			planCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	select {
	case got := <-planCards:
		t.Fatalf("the review was printed into the main conversation as a plan card: %#v", got)
	case <-time.After(100 * time.Millisecond):
	}

	// Contract revised 2026-10-08: the review no longer waits on the next
	// approval prompt — it is handed straight to the planner, the gate it
	// informed closes, and the reviewer's own card is where the user read it.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}
	notes, nerr := turn.PlanReviewsForAction(ctx, cs.runSvc(), "session-1", actionID)
	if nerr != nil || len(notes) != 1 || !strings.Contains(notes[0].Text, "No verification step") {
		t.Fatalf("reviews the conversation holds = %#v (%v), want the finished review", notes, nerr)
	}
}

// A denial stores the user's own words; the reviews reach the model when the
// denial is resumed, not in the stored row, and the card the conversation
// shows for the refused call says only what the user said.
func TestDeniedExitPlanCardShowsOnlyTheUsersWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	// The user's typed deny commits while the reviewer is still finishing —
	// deny first, then the review event the finished reviewer publishes — so
	// the words, not the delivery, own the stored row.
	if _, err := actions.Deny(ctx, actionID, "改成先写测试"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	reviewText := "Verdict: rework. The plan skips the tests."
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", reviewText)
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Error != "改成先写测试" {
		t.Fatalf("action error = %q, want only the user's words", act.Error)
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
		if got.Content != "改成先写测试" {
			t.Fatalf("denied card = %q, want the user's words", got.Content)
		}
		if strings.Contains(got.Content, "<review") {
			t.Fatalf("denied card leaked the review: %q", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the denied card")
	}

	// The model's denial still carries the review: the resume composes it from
	// the conversation's events, exactly as the denial reason did before the
	// split.
	reviewed := turn.Model{Provider: "openai", Model: "gpt-5.1"}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if resumeState == nil || !resumeState.Denied {
		t.Fatalf("resume state = %#v, want a denial", resumeState)
	}
	want := turn.ComposeDenyFeedback([]turn.PlanReviewResult{{Model: reviewed, Text: reviewText}}, "改成先写测试")
	if resumeState.DenyReason != want || !strings.Contains(resumeState.DenyReason, "<review model=") {
		t.Fatalf("model-facing deny reason = %q, want the composed review and feedback", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "改成先写测试" {
		t.Fatalf("deny feedback = %q, want the user's words alone", resumeState.DenyFeedback)
	}

	// The collision the marker invites: the user literally types the plumbing
	// string as their deny feedback. The row carries no delivery stamp, so the
	// card says their words — not the delivered-review line.
	markerSession, markerActions, markerAction := newPlanReviewSession(t, &stubReviewer{})
	if _, err := markerActions.Deny(ctx, markerAction, turn.PlanReviewDeliveredReason); err != nil {
		t.Fatalf("deny with the marker string: %v", err)
	}
	markerP := &chatApprovalResume{
		ActionID: markerAction, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	markerCards := make(chan Message, 4)
	markerSession.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			markerCards <- m.Msg
		}
	})
	t.Cleanup(markerSession.stopUINotificationDispatcher)
	markerSession.notifyToolApprovalDenied(markerP, markerAction)
	select {
	case got := <-markerCards:
		if got.Content != turn.PlanReviewDeliveredReason {
			t.Fatalf("typed-marker card = %q, want the user's typed words", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the typed-marker denied card")
	}
}

// The parked refusal's card message carries the user's words on its meta —
// the same field the runtime's own denied step records and the in-place
// answer's card already carries — so the live card, a reload and the web all
// draw the refusal's sentence from one place (plan 154).
func TestDeniedApprovalCardMetaCarriesTheUsersWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	if _, err := actions.Deny(ctx, actionID, "改成移到 trash/"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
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
		if got.ToolMeta.DenyFeedback != act.Error {
			t.Fatalf("denied card meta words = %q, want the action's own %q", got.ToolMeta.DenyFeedback, act.Error)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the denied card")
	}
}

// An approval retry that converges on the already-committed decision is still
// an approval: the in-flight review the first response should have stopped
// must not outlive it just because the retry took the idempotent path.
func TestIdempotentApproveStillCancelsInFlightReview(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	// The decision is already committed: the surface call below is the retry
	// a dropped continuation dispatch recovers through.
	if _, err := actions.Approve(ctx, actionID, "approved"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	cancelled := make(chan struct{})
	reviewCancel := cs.trackPlanReviewCancel("session-1", actionID, func() { close(cancelled) })
	t.Cleanup(func() { cs.forgetPlanReviewCancel("session-1", reviewCancel) })
	// Retire the parked run's wait row so the retry's resume dispatch exits on
	// its first lookup instead of spawning a background resume that would
	// race this test's temp dir cleanup.
	fenceRunID, _, findErr := cs.runSvc().FindRunByAction(ctx, actionID)
	if findErr != nil || fenceRunID == "" {
		t.Fatalf("FindRunByAction: runID=%q err=%v", fenceRunID, findErr)
	}
	if err := cs.runSvc().ClearWait(ctx, fenceRunID); err != nil {
		t.Fatalf("ClearWait: %v", err)
	}

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{Approved: true}); err != nil {
		t.Fatalf("approve retry error: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("an approved retry must still stop the review running against the plan")
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionApproved {
		t.Fatalf("action status = %s, want the committed approval kept", act.Status)
	}
}

func TestPlanReviewOptionsDedupeAndMarkTheCurrentModel(t *testing.T) {
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4"},
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"},
		appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4"},
	)
	cs := sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(cfg)}}.session()

	options := planReviewOptionsFor(cs)
	if len(options) != 2 {
		t.Fatalf("options=%#v, want the duplicate entry collapsed", options)
	}
	if !options[0].Current || options[0].Model != "claude-sonnet-4" {
		t.Fatalf("first option must be the model the session runs on: %#v", options[0])
	}
	if options[1].Current || options[1].Model != "gpt-4o" {
		t.Fatalf("second option = %#v", options[1])
	}
}

func TestPlanReviewOptionsAreOnlyOfferedForExitPlanApprovals(t *testing.T) {
	cfg := planReviewConfig(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"})
	cs := sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(cfg)}}.session()
	if len(planReviewOptionsFor(cs)) == 0 {
		t.Fatal("a configured session must offer at least one reviewer")
	}
	if len(planReviewOptionsFor(&ChatSession{cards: testStepCards})) != 0 {
		t.Fatal("a session with no configured model must offer no reviewer")
	}
}

// Plan review is the user's own request, so it is offered whatever
// agents.defaults.enable_subagent says: on, off, or unset.
func TestPlanReviewIsOfferedRegardlessOfSubagentSwitch(t *testing.T) {
	base := planReviewConfig(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"})
	on, off := true, false
	for name, sw := range map[string]*bool{"enabled": &on, "disabled": &off, "unset": nil} {
		cfg := *base
		cfg.Agents.Defaults.EnableSubagent = sw
		if got := planReviewOptionsFor(sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(&cfg)}}.session()); len(got) == 0 {
			t.Fatalf("enable_subagent %s: a configured model must be offered as reviewer", name)
		}
	}
}

// planReviewOptionsFor reads the review models the shared layer offers this
// session's configuration — the same inputs the gate's ReviewModels injection
// passes, gathered for the tests that used to call the surface's own method.
func planReviewOptionsFor(cs *ChatSession) []turn.PlanReviewModelOption {
	provider, model := run.PrimaryModel(cs.runner())
	// No row id: these tests read the offer list by provider/model, the way a
	// selection recorded before row ids existed does.
	return turn.PlanReviewModelOptions(modelConfigFromChatSession(cs), chatSessionActiveAgentName(cs), "", provider, model)
}

// runSharedReview drives one review through turn.RunPlanReview with the
// reviewer the surface builds, the way runPlanReview does. The plan comes from
// the session's plan file, which is the review's whole material.
func runSharedReview(
	t *testing.T, cs *ChatSession, model turn.Model, runID string, reviewer turn.Reviewer, events *[]event.RunEvent,
) error {
	t.Helper()
	return turn.RunPlanReview(context.Background(), turn.PlanReviewRun{
		ActionID: "plan-action", Model: model,
		SessionID: "session-1", RunID: runID,
		StateRoot:   cs.stateRoot(),
		ProjectRoot: runnerProjectRoot(cs.runner()),
		Reviewer:    reviewer,
		Publish: func(_ context.Context, evt event.RunEvent) error {
			if events != nil {
				*events = append(*events, evt)
			}
			return nil
		},
	})
}

// fakeSubagentExecutor records how each review run was dispatched and replays a
// scripted outcome per call.
type fakeSubagentExecutor struct {
	replies []func(ctx context.Context) (string, error)
	calls   []fakeSubagentCall
}

type fakeSubagentCall struct {
	ctx             context.Context
	task            string
	superviseRunID  string
	sessionID       string
	workerSessionID string
	subagentType    string
}

func (h *fakeSubagentExecutor) RunSubagentExec(ctx context.Context, req run.SubagentExecRequest) (string, error) {
	h.calls = append(h.calls, fakeSubagentCall{
		ctx: ctx, task: req.Task, superviseRunID: req.SuperviseRunID,
		sessionID: req.SessionID, workerSessionID: req.WorkerSessionID, subagentType: req.SubagentType,
	})
	idx := len(h.calls) - 1
	if idx >= len(h.replies) {
		return "", fmt.Errorf("unexpected subagent call %d", idx)
	}
	return h.replies[idx](ctx)
}

// planReviewConfig is a session that can run plan review: models configured.
// The subagent switch is left unset because plan review does not depend on it.
func planReviewConfig(providers ...appcfg.AgentLLMProviderConfig) *appcfg.Root {
	return &appcfg.Root{
		LLMModels: modelRowsForTest(providers...),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{"main": {Primary: true}},
		},
	}
}

func newReviewRunSession(t *testing.T, executor run.SubagentExecutor) (*ChatSession, *state.ActionService) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"},
		appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4", APIKey: "key", BaseURL: "https://example.invalid"},
	)
	actions := newTestActions(t, db)
	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		Runner:    &run.Runner{Deps: (&run.Deps{Home: home, ProjectRoot: home}).WithConfig(cfg), SubagentExecutor: executor},
	}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "session-1"})
	// The shared flow reads the plan from the session's own plan file.
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")
	return cs, actions
}

func TestPlanReviewRunsAsAPlanReviewerSubagentOnTheChosenModel(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: rework. internal/x.go:12 says otherwise.", nil },
	}}
	cs, _ := newReviewRunSession(t, executor)
	model := turn.Model{Provider: "anthropic", Model: "claude-sonnet-4"}
	reviewer, err := cs.planReviewerFor(model)
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, cs, model, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(flowEvents) != 2 {
		t.Fatalf("the flow must publish a started/reviewed pair, got %#v", flowEvents)
	}
	var reviewed event.PlanReviewedPayload
	if json.Unmarshal(flowEvents[1].Payload, &reviewed) != nil || !strings.Contains(reviewed.Text, "Verdict: rework") {
		t.Fatalf("review text = %q", reviewed.Text)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("subagent calls=%d want 1", len(executor.calls))
	}
	call := executor.calls[0]

	if call.subagentType != run.PlanReviewSubagentType ||
		tool.SubagentTypeFromContext(call.ctx) != run.PlanReviewSubagentType {
		t.Fatalf("review must run as the plan-reviewer subtype: param=%q ctx=%q",
			call.subagentType, tool.SubagentTypeFromContext(call.ctx))
	}
	// The reviewer keeps its own transcript: appending its investigation to the
	// user's session would both pollute the conversation and disturb the prompt
	// prefix the next turn is cached on.
	if call.workerSessionID == "" || call.workerSessionID == call.sessionID {
		t.Fatalf("reviewer must get its own worker session: worker=%q session=%q",
			call.workerSessionID, call.sessionID)
	}
	// It is dispatched under the conversation's session, like a subagent spawned
	// mid-turn, which is what links it to this conversation and keeps it in the
	// parent's prompt-cache bucket rather than opening one of its own.
	if call.sessionID != "session-1" {
		t.Fatalf("review dispatched under session %q, want the conversation's", call.sessionID)
	}
	if key := llm.PromptCacheKeyFromContext(call.ctx); key != "session-1" {
		t.Fatalf("prompt cache key = %q, want the parent bucket every subagent shares", key)
	}
	// Roster identity: the run is tagged with the key the roster row and the
	// per-agent view are built from.
	if strings.TrimSpace(tool.HookAgentIDFromContext(call.ctx)) == "" {
		t.Fatal("review run must carry a roster key or it cannot open an agent view")
	}
	if root := tool.ProjectRootFromContext(call.ctx); strings.TrimSpace(root) == "" {
		t.Fatal("reviewer must be pointed at the project root or it cannot read the code")
	}
	if !strings.Contains(call.task, "1. Ship it.") {
		t.Fatalf("review task missing the plan:\n%s", call.task)
	}
	if strings.Contains(call.task, "<request") {
		t.Fatalf("the review task carries the plan alone, not the conversation's request:\n%s", call.task)
	}
	if !strings.Contains(call.task, "Investigate the project sources this plan touches") {
		t.Fatalf("review task must order investigation before judgement:\n%s", call.task)
	}
}

func TestPlanReviewRefusesAModelTheSessionHasNotConfigured(t *testing.T) {
	executor := &fakeSubagentExecutor{}
	cs, _ := newReviewRunSession(t, executor)
	model := turn.Model{Provider: "openai", Model: "o3"}
	reviewer, err := cs.planReviewerFor(model)
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}

	err = runSharedReview(t, cs, model, "", reviewer, nil)
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v, want a refusal for an unconfigured model", err)
	}
	if len(executor.calls) != 0 {
		t.Fatal("no run should start for a model that cannot be built")
	}
}

func TestPlanReviewToolApprovalIsShownAndTheRunResumes(t *testing.T) {
	ctx := context.Background()
	pendingActionID := ""
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)

	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg exit_plan_mode"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	pendingActionID = act.ID
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: pendingActionID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-1",
				ToolInput:       map[string]any{"command": "rg exit_plan_mode"},
				SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1"})},
			}
		},
		func(context.Context) (string, error) { return "Verdict: approve with changes.", nil },
	}
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	var reviewed event.PlanReviewedPayload
	if json.Unmarshal(flowEvents[len(flowEvents)-1].Payload, &reviewed) != nil || !strings.Contains(reviewed.Text, "approve with changes") {
		t.Fatalf("review text = %q", reviewed.Text)
	}

	// The reviewer's tool request reached the user rather than being refused.
	if len(sink.requests) != 1 {
		t.Fatalf("approval prompts=%d want 1", len(sink.requests))
	}
	if got := sink.requests[0]; got.ToolName != "shell" || got.ActionID != pendingActionID ||
		got.SubagentType != run.PlanReviewSubagentType || !strings.Contains(got.ToolInputJSON, "rg exit_plan_mode") {
		t.Fatalf("approval request = %#v", got)
	}

	// The action was resolved and the same run continued with the approval.
	stored, err := actions.Get(ctx, pendingActionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if stored.Status != state.ActionApproved {
		t.Fatalf("action status = %s want approved", stored.Status)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("subagent calls=%d want the run resumed", len(executor.calls))
	}
	resumed := executor.calls[1]
	if resumed.superviseRunID != "review-run-1" {
		t.Fatalf("resume must continue the same run, got %q", resumed.superviseRunID)
	}
	if tool.ApprovedActionIDFromContext(resumed.ctx) != pendingActionID {
		t.Fatal("resumed run must carry the approved action id")
	}
	state := tool.ToolApprovalResumeFromContext(resumed.ctx)
	if state == nil || state.Denied || len(state.Session) == 0 {
		t.Fatalf("resume state = %#v", state)
	}
}

func TestPlanReviewDeniedToolResumesWithTheDenial(t *testing.T) {
	ctx := context.Background()
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "curl example.com"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-2",
				ToolInput:       map[string]any{"command": "curl example.com"},
				SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1"})},
			}
		},
		func(context.Context) (string, error) {
			return "Verdict: approve. Could not check the network claim.", nil
		},
	}
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{
		{Denied: true, DenyReason: "no network during review"},
	}})

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err != nil {
		t.Fatalf("a denied tool must not fail the review: %v", err)
	}
	state := tool.ToolApprovalResumeFromContext(executor.calls[1].ctx)
	if state == nil || !state.Denied || state.DenyReason != "no network during review" {
		t.Fatalf("resume state = %#v, want the denial and its reason", state)
	}
}

func TestPlanReviewStopsWhenTheUserCancelsATooLApproval(t *testing.T) {
	ctx := context.Background()
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-3",
				ToolInput: map[string]any{"command": "rg foo"},
			}
		},
	}
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Cancelled: true}}})

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	err = runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil)
	// The reviewer's gate carries no agent id, so a cancel answers it as the
	// refusal without words (plan 127): the review still stops, its run is
	// never resumed, and the error names the refusal.
	if !errors.Is(err, tool.ErrApprovalRejectedStop) {
		t.Fatalf("err = %v, want the refusal-without-words stop", err)
	}
	if len(executor.calls) != 1 {
		t.Fatal("a cancelled approval must not resume the review run")
	}
}

func TestPlanReviewPropagatesRunFailure(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "", errors.New("upstream 429") },
	}}
	cs, _ := newReviewRunSession(t, executor)
	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err == nil ||
		!strings.Contains(err.Error(), "upstream 429") {
		t.Fatalf("err = %v", err)
	}
}

// The runner records a wait row for every approval it raises, including the
// reviewer's. This loop owns the live resume while retaining the durable row
// for process-restart recovery.
func TestPlanReviewFencesItsRunWaitSoNothingElseResumesIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "plan-reviewer:session-1:agent", "plan-reviewer:session-1:agent"); err != nil {
		t.Fatal(err)
	}
	reviewRun, err := runs.CreateRun(ctx, "plan-reviewer:session-1:agent", "review the plan")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, reviewRun.ID, state.Wait{
		RunID: reviewRun.ID, ActionID: act.ID, ToolName: "shell", ToolInputJSON: `{"command":"rg foo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction: %v", err)
	}

	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: reviewRun.ID,
				ToolInput: map[string]any{"command": "rg foo"},
			}
		},
		func(context.Context) (string, error) { return "Verdict: approve.", nil },
	}}
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"},
	)
	cs := sessionEnv{
		Home: home, ActionSvc: actions, RunSvc: runs,
		Runner: &run.Runner{Deps: (&run.Deps{Home: home, ProjectRoot: home}).WithConfig(cfg), SubagentExecutor: executor},
	}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "session-1"})
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}})
	// The shared flow reads the plan from the session's own plan file.
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("subagent calls=%d want exactly one resume", len(executor.calls))
	}
	// The wait row is retained and fenced to this live session.
	runID, wait, ferr := runs.FindRunByAction(ctx, act.ID)
	if ferr != nil || strings.TrimSpace(runID) != reviewRun.ID || wait == nil || wait.ResumeOwner != cs.approvalResumeOwner() {
		t.Fatalf("review run durable fence missing: run=%q wait=%#v err=%v", runID, wait, ferr)
	}
	// The plan's own approval is untouched by the reviewer's. The slot is
	// per conversation now, so the question is asked of the conversation the
	// plan approval belongs to (plan 469).
	if p := cs.pendingApprovalFor("session-1"); p == nil || p.ActionID != "plan-action" {
		t.Fatalf("pending plan approval = %#v", p)
	}
}

// The in-memory approval path fences the wait row before it resumes. When the
// in-memory controller claim then fails, that fence must be relinquished: the
// pending record is already consumed, so a retained same-owner lease makes the
// user's next attempt and the recovery scanner both decline the resolved
// approval for the rest of the lease window.
func TestFailedApprovalResumeReleasesTheDurableFenceItTook(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	rn, err := runs.CreateRun(ctx, "session-1", "rg foo")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell", ToolInputJSON: `{"command":"rg foo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: rn.ID, SessionID: "session-1"})
	// A tracked run is Running rather than Waiting, so ClaimResume declines it.
	cs.tuiController().Track(rn.ID, "session-1", func() {})

	// The approval decision reaches the resume inside the foreground-locked
	// dispatch context, which is the held-lock path that reports the failed
	// claim synchronously (plan 522 A2).
	if err := cs.withForegroundExecution(context.Background(), "session-1", func(ctx context.Context) error {
		if cs.resumeAfterApproval(ctx, act.ID) {
			t.Fatalf("resumeAfterApproval must report failure while the controller refuses the claim")
		}
		return nil
	}); err != nil {
		t.Fatalf("withForegroundExecution: %v", err)
	}
	_, wait, ferr := runs.FindRunByAction(ctx, act.ID)
	if ferr != nil || wait == nil {
		t.Fatalf("FindRunByAction: wait=%#v err=%v", wait, ferr)
	}
	if owner := strings.TrimSpace(wait.ResumeOwner); owner != "" {
		t.Fatalf("durable fence still owned by %q after the resume failed", owner)
	}
	if claimed, err := runs.ClaimWaitResume(ctx, rn.ID, act.ID, cs.approvalResumeOwner()); err != nil || !claimed {
		t.Fatalf("recovery claim after the failed resume: claimed=%v err=%v", claimed, err)
	}
}

// The reviewer must be a first-class subagent in the UI: it announces itself
// with the same spawn/end notifications the agent roster is built from, and it
// registers a live handle so the roster's "x" stops it like any other subagent.
func TestPlanReviewShowsInTheAgentRosterAndCanBeStoppedFromIt(t *testing.T) {
	executor := &fakeSubagentExecutor{}
	cs, _ := newReviewRunSession(t, executor)

	var notes []any
	cs.runner().Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
		switch evt.Type {
		case event.RunEventSubagentSpawned:
			var p event.SubagentSpawnedPayload
			if json.Unmarshal(evt.Payload, &p) == nil {
				notes = append(notes, SubagentSpawnedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Task: p.Task, Timestamp: evt.CreatedAt})
			}
		case event.RunEventSubagentEnded:
			var p event.SubagentEndedPayload
			if json.Unmarshal(evt.Payload, &p) == nil {
				notes = append(notes, SubagentEndedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Status: p.Status, Error: p.Error, Timestamp: evt.CreatedAt})
			}
		}
		return nil
	})

	var spawned SubagentSpawnedMsg
	stopped := false
	executor.replies = []func(context.Context) (string, error){
		func(ctx context.Context) (string, error) {
			for _, msg := range notes {
				if m, ok := msg.(SubagentSpawnedMsg); ok {
					spawned = m
				}
			}
			// This is exactly what pressing "x" on the roster row does.
			stopped = cs.CancelSubagent(SubagentControlQuery{AgentID: spawned.AgentID})
			<-ctx.Done()
			return "", ctx.Err()
		},
	}

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err == nil {
		t.Fatal("a stopped review must report that it did not finish")
	}

	if strings.TrimSpace(spawned.AgentID) == "" || spawned.AgentID != spawned.TaskID {
		t.Fatalf("spawn notification = %#v, want a roster key matching the task id", spawned)
	}
	if spawned.AgentType != run.PlanReviewSubagentType {
		t.Fatalf("roster label = %q, want %q", spawned.AgentType, run.PlanReviewSubagentType)
	}
	if !stopped {
		t.Fatal("the roster must be able to stop the review; no live registry handle was found")
	}

	var ended SubagentEndedMsg
	for _, msg := range notes {
		if m, ok := msg.(SubagentEndedMsg); ok {
			ended = m
		}
	}
	if ended.AgentID != spawned.AgentID {
		t.Fatalf("end notification = %#v, want the row %q removed", ended, spawned.AgentID)
	}
	if !strings.EqualFold(strings.TrimSpace(ended.Status), "cancelled") {
		t.Fatalf("end status = %q, want cancelled", ended.Status)
	}
	// The run is tagged with the roster key, which is what routes its assistant
	// text, reasoning and tool frames into that agent's own view.
	if key := tool.HookAgentIDFromContext(executor.calls[0].ctx); key != spawned.AgentID {
		t.Fatalf("run roster key = %q, want %q", key, spawned.AgentID)
	}
}
