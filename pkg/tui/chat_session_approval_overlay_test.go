package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestPreferredSessionIDNilSession(t *testing.T) {
	var s *ChatSession
	sid := s.preferredSessionID()
	require.Equal(t, "default", sid)
}

func TestPreferredSessionIDEmptySession(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	sid := s.preferredSessionID()
	require.Equal(t, "default", sid)
}

func TestNotifyUIDispatcherIsNonblockingAndFIFO(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	delivered := make(chan string, 2)
	s.PrependUINotify(func(msg any) {
		m, ok := msg.(NewMessageMsg)
		if !ok {
			return
		}
		if m.Msg.Content == "first" {
			entered <- struct{}{}
			<-release
		}
		delivered <- m.Msg.Content
	})

	start := time.Now()
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "first"}})
	require.Less(t, time.Since(start), 100*time.Millisecond, "enqueue must not wait for callback")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not begin first callback")
	}

	start = time.Now()
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "second"}})
	require.Less(t, time.Since(start), 100*time.Millisecond, "later enqueue must not wait for blocked callback")

	close(release)
	var got []string
	for len(got) < 2 {
		select {
		case content := <-delivered:
			got = append(got, content)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for FIFO delivery, got %v", got)
		}
	}
	require.Equal(t, []string{"first", "second"}, got)
	s.stopUINotificationDispatcher()
}

func TestNotifyUIKeepsQueuedEventsWhenSinkChanges(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	firstDelivered := make(chan string, 1)
	secondDelivered := make(chan string, 1)
	s.PrependUINotify(func(msg any) {
		m, ok := msg.(NewMessageMsg)
		if !ok {
			return
		}
		entered <- struct{}{}
		<-release
		firstDelivered <- m.Msg.Content
	})

	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "first"}})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not begin first callback")
	}
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "second"}})
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			secondDelivered <- m.Msg.Content
		}
	})
	close(release)

	select {
	case got := <-firstDelivered:
		require.Equal(t, "first", got)
	case <-time.After(time.Second):
		t.Fatal("first callback did not complete")
	}
	select {
	case got := <-secondDelivered:
		require.Equal(t, "second", got)
	case <-time.After(time.Second):
		t.Fatal("queued event was not delivered to replacement sink")
	}
	s.stopUINotificationDispatcher()
}

func TestSlashExecutionSurfaceRejectsUnsupportedChannel(t *testing.T) {
	s := &ChatSession{cards: testStepCards}

	res, ok := s.slashCommandResult(context.Background(), "s1", "cli", "/plan")
	require.True(t, ok)
	require.True(t, res.Handled)
	require.False(t, res.ShouldContinueRun)
	require.Equal(t, `unsupported slash channel "cli"`, res.Reply)
}

func TestSlashExecutionSurfaceRejectsUnsupportedChannelTrimmed(t *testing.T) {
	s := &ChatSession{cards: testStepCards}

	res, ok := s.slashCommandResult(context.Background(), "s1", " cli ", "/plan")
	require.True(t, ok)
	require.True(t, res.Handled)
	require.False(t, res.ShouldContinueRun)
	require.Equal(t, `unsupported slash channel "cli"`, res.Reply)
}

// A publish's gate names the skill and its next version, never the tool: the
// generic tail would have answered "You approved forebrain to run …" with the
// call's JSON.
func TestSkillPublishApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "skill_publish",
		ToolInputJSON: `{"name":"run-forebrain","note":"fix driver"}`,
	}
	for _, tc := range []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved publishing run-forebrain", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve publishing run-forebrain"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You canceled publishing run-forebrain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tc.decision)
			if got != tc.want || approved != tc.approved {
				t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, tc.want, tc.approved)
			}
			if strings.Contains(got, "skill_publish") || strings.Contains(got, `"note"`) {
				t.Fatalf("confirmation leaked the tool name or its payload: %q", got)
			}
		})
	}
}

func TestMemoryNoteApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":"user-profile.md","note":"sensitive body"}`,
	}
	for _, tc := range []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved saving memory note user-profile.md", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve saving memory note user-profile.md"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You canceled saving memory note user-profile.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tc.decision)
			if got != tc.want || approved != tc.approved {
				t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, tc.want, tc.approved)
			}
			if strings.Contains(got, "sensitive body") || strings.Contains(got, `"note"`) {
				t.Fatalf("confirmation leaked note payload: %q", got)
			}
		})
	}
}

// Memory queries pass their whole argument JSON as the permission input, so the
// generic confirmation printed it back ("You approved forebrain to run
// {"path":"MEMORY.md",…} this time"). Every decision must name the action.
func TestMemoryQueryApprovalConfirmationText(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tool      string
		inputJSON string
		approved  string
		denied    string
		canceled  string
	}{
		{
			name:      "read",
			tool:      "memories_read",
			inputJSON: `{"path":"MEMORY.md","line_offset":80,"max_lines":30}`,
			approved:  "You approved reading memory MEMORY.md",
			denied:    "You did not approve reading memory MEMORY.md",
			canceled:  "You canceled reading memory MEMORY.md",
		},
		{
			name:      "search",
			tool:      "memories_search",
			inputJSON: `{"queries":["deploy","rollback"],"case_sensitive":false,"cursor":"0"}`,
			approved:  `You approved searching memories for "deploy", "rollback"`,
			denied:    `You did not approve searching memories for "deploy", "rollback"`,
			canceled:  `You canceled searching memories for "deploy", "rollback"`,
		},
		{
			name:      "list",
			tool:      "memories_list",
			inputJSON: `{"path":"rollout_summaries"}`,
			approved:  "You approved listing memories in rollout_summaries",
			denied:    "You did not approve listing memories in rollout_summaries",
			canceled:  "You canceled listing memories in rollout_summaries",
		},
		{
			name:      "read without a path",
			tool:      "memories_read",
			inputJSON: `{}`,
			approved:  "You approved reading this memory file",
			denied:    "You did not approve reading this memory file",
			canceled:  "You canceled reading this memory file",
		},
		{
			name:      "search without queries",
			tool:      "memories_search",
			inputJSON: "",
			approved:  "You approved searching your memories",
			denied:    "You did not approve searching your memories",
			canceled:  "You canceled searching your memories",
		},
		{
			name:      "list at the root",
			tool:      "memories_list",
			inputJSON: `{"cursor":"0"}`,
			approved:  "You approved listing your memories",
			denied:    "You did not approve listing your memories",
			canceled:  "You canceled listing your memories",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{
				ToolName:           tc.tool,
				PermissionToolName: tc.tool,
				ToolInputJSON:      tc.inputJSON,
				PermissionInput:    tc.inputJSON,
				ExactRuleContent:   tc.inputJSON,
			}
			for _, decision := range []struct {
				decision turn.ToolApprovalDecision
				want     string
				approved bool
			}{
				{turn.ToolApprovalDecision{Approved: true}, tc.approved, true},
				{turn.ToolApprovalDecision{Denied: true}, tc.denied, false},
				{turn.ToolApprovalDecision{Cancelled: true}, tc.canceled, false},
			} {
				got, approved := approvalConfirmationText(req, decision.decision)
				if got != decision.want || approved != decision.approved {
					t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, decision.want, decision.approved)
				}
				for _, forbidden := range []string{"run ", "{", "}", "cursor"} {
					if strings.Contains(got, forbidden) {
						t.Fatalf("memory confirmation uses generic/raw wording %q: %q", forbidden, got)
					}
				}
			}
		})
	}
}

func TestMemoryQueryApprovalOverlayDescribesActionNotJSON(t *testing.T) {
	for _, tc := range []struct {
		tool      string
		inputJSON string
		want      []string
	}{
		{
			tool:      "memories_read",
			inputJSON: `{"path":"MEMORY.md","line_offset":80,"max_lines":30}`,
			want:      []string{"Memory access approval", "Action: Read a memory file", "File: MEMORY.md", "Lines: 80-109"},
		},
		{
			tool:      "memories_search",
			inputJSON: `{"queries":["deploy"],"path":"rollout_summaries","cursor":"0"}`,
			want:      []string{"Memory access approval", "Action: Search memories", `Queries: "deploy"`, "Scope: rollout_summaries"},
		},
		{
			tool:      "memories_list",
			inputJSON: `{"cursor":"0"}`,
			want:      []string{"Memory access approval", "Action: List memories", "Folder: Memory root"},
		},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			overlay := &approvalOverlay{
				req:     turn.ToolApprovalRequest{ToolName: tc.tool, PermissionToolName: tc.tool, ToolInputJSON: tc.inputJSON},
				options: []overlayChoice{{label: "Yes, proceed"}},
			}
			lines, _ := overlay.buildApprovalContent(80)
			plain := stripANSI(strings.Join(lines, "\n"))
			for _, want := range tc.want {
				if !strings.Contains(plain, want) {
					t.Fatalf("overlay missing %q:\n%s", want, plain)
				}
			}
			for _, forbidden := range []string{"Input: {", `"cursor"`, "Tool: memories_"} {
				if strings.Contains(plain, forbidden) {
					t.Fatalf("overlay leaked raw arguments %q:\n%s", forbidden, plain)
				}
			}
		})
	}
}

func TestFileMutationApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "edit_file",
		PermissionToolName: "edit_file",
		PermissionInput:    "internal/memories/pollution_test.go",
		ExactRuleContent:   "internal/memories/pollution_test.go",
		PrefixRuleContent:  "internal/memories/*",
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{
			name:     "allow once",
			decision: turn.ToolApprovalDecision{Approved: true},
			want:     "You approved this change to `internal/memories/pollution_test.go`",
			approved: true,
		},
		{
			name:     "deny",
			decision: turn.ToolApprovalDecision{Denied: true},
			want:     "You did not approve this change to `internal/memories/pollution_test.go`",
		},
		{
			name:     "cancel",
			decision: turn.ToolApprovalDecision{Cancelled: true},
			want:     "You canceled this change to `internal/memories/pollution_test.go`",
		},
		{
			name: "session",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationSession, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "internal/memories/pollution_test.go"}},
			}},
			want:     "You approved changes to `internal/memories/pollution_test.go` for this session",
			approved: true,
		},
		{
			name: "persistent pattern",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "internal/memories/*"}},
			}},
			want:     "You approved changes to files matching `internal/memories/*`",
			approved: true,
		},
		{
			name: "persistent exact",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "forebrain.yaml"}},
			}},
			want:     "You approved changes to `forebrain.yaml`",
			approved: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tt.decision)
			if got != tt.want || approved != tt.approved {
				t.Fatalf("confirmation = %q, %v; want %q, %v", got, approved, tt.want, tt.approved)
			}
			if strings.Contains(got, "run") || strings.Contains(got, "command") {
				t.Fatalf("file confirmation uses command wording: %q", got)
			}
		})
	}
}

func TestFileMutationApprovalConfirmationAliases(t *testing.T) {
	for _, tool := range []string{"edit_file", "Edit", "write_file", "Write", "multi_edit", "MultiEdit"} {
		req := turn.ToolApprovalRequest{
			ToolName:           tool,
			PermissionToolName: tool,
			PermissionInput:    "forebrain.yaml",
		}
		got, ok := approvalConfirmationText(req, turn.ToolApprovalDecision{Approved: true})
		if !ok || got != "You approved this change to `forebrain.yaml`" {
			t.Errorf("%s confirmation = %q, %v", tool, got, ok)
		}
	}
}

func TestFileMutationApprovalConfirmationMissingPathFallback(t *testing.T) {
	for _, decision := range []turn.ToolApprovalDecision{
		{Approved: true}, {Denied: true}, {Cancelled: true},
	} {
		got, _ := approvalConfirmationText(turn.ToolApprovalRequest{
			ToolName:           "write_file",
			PermissionToolName: "write_file",
		}, decision)
		if strings.Contains(got, "run") || strings.Contains(got, "command") {
			t.Errorf("missing-path confirmation uses command wording: %q", got)
		}
	}
}

// TestApprovalOverlayQueuesBehindBusyInput pins D5: an approval that cannot
// get stdin while another modal holds it now waits — it is not declined. The
// wait is cancellable by the request's context, and while queued the overlay
// is counted so the holding surface can show "N approvals waiting".
func TestApprovalOverlayQueuesBehindBusyInput(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	rs := newRawSelector(nil, r)

	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}

	// Hold stdin the way a selector does. The hold is process-wide state
	// (the input pause depth), so it is released on every exit path: a
	// failure here must not leave every later approval test waiting for an
	// input nobody will ever give back.
	release := heldInput(t, rs)

	// A context wired but never cancelled: the overlay must queue, not decline.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	overlay := newApprovalOverlay(ctx, &out, rs, req, nil)

	done := make(chan turn.ToolApprovalDecision, 1)
	go func() { done <- <-runOverlayAsync(overlay) }()
	// Wait until the queued overlay is visible in the pending counter.
	waitFor(t, 2*time.Second, func() bool {
		return approvalQueueDepth.Load() == 1
	})
	// The renderer shows the count under whatever holds the input.
	r.mu.Lock()
	note := r.overlayNote
	r.mu.Unlock()
	if !strings.Contains(note, "1 approval waiting") {
		t.Fatalf("overlay note %q must report the queued approval", note)
	}

	// The holder releases; the queued approval must take over, which the
	// pending counter dropping to zero shows.
	release()
	waitFor(t, 5*time.Second, func() bool {
		return approvalQueueDepth.Load() == 0
	})
	cancel()

	// A cancelled context must not queue: while another holder owns stdin it
	// declines immediately, exactly like a cancelled approval always has.
	release2 := heldInput(t, rs)
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	overlay2 := newApprovalOverlay(ctx2, &out, rs, req, nil)
	decision, err := overlay2.Run()
	require.NoError(t, err)
	require.False(t, decision.Approved)
	release2()
}

// runOverlayAsync runs the overlay's Run on its own goroutine so the test can
// hold and release stdin around it. Run blocks in readKey once it owns input;
// closing the renderer's viewport mode unblocks it, which the cleanup does.
func runOverlayAsync(overlay *approvalOverlay) <-chan turn.ToolApprovalDecision {
	ch := make(chan turn.ToolApprovalDecision, 1)
	go func() {
		d, _ := overlay.Run()
		ch <- d
	}()
	return ch
}

func TestApprovalOverlay_ViewportModeHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Simulate the composer having a visible caret before the overlay appears.
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	// Create a raw selector wired to the viewport renderer.
	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay in option-selection mode should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "\x1b[?25l") {
		t.Fatalf("approval overlay should emit \\x1b[?25l to hide cursor, got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeQuestionHelpHidesCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()
	out.Reset()

	// Toggle help on and re-render.
	overlay.showHelp = true
	overlay.renderViewport()

	rendered := out.String()
	if !strings.Contains(rendered, "Keymap") {
		t.Fatalf("keymap pane not rendered; output:\n%s", rendered)
	}
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with help open should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeCursorAtOption2HidesCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	cmd := "CGO_ENABLED=1 go test -tags fts5 ./internal/gateway/... -run 'TestPersistCancel' 2>&1 | tail -20"
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":` + quoteJSON(t, cmd) + `,"description":"Run new gateway cancel persistence tests"}`,
		Description:   "Run new gateway cancel persistence tests",
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.cursor = 1 // option 2 selected, like the screenshot
	out.Reset()
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with option 2 selected should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeWithSoftwareCursorHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with software cursor should keep hardware cursor hidden (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_AfterSoftwareCursorHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay after software cursor should keep hardware cursor hidden (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_RunLoopHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	// Keys must arrive after the overlay's first paint: bytes queued earlier are
	// pre-open input that Run intentionally discards.
	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForPaint(t)
	// The no-decisions fallback is the No input row (plan 129): the first
	// Enter opens its editor, an empty second Enter refuses without words.
	if _, err := writeEnd.Write([]byte{'\r', '\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	rendered := out.String()
	footerIdx := strings.Index(rendered, "? for keys")
	if footerIdx < 0 {
		t.Fatalf("overlay output should show footer; got:\n%s", rendered)
	}
	// Look at the segment after the footer for any show-cursor sequence while
	// the overlay is still on screen (before EndOverlay re-shows the composer
	// caret). The footer itself is part of the last overlay line, so anything
	// after it within a reasonable window belongs to the same paint.
	window := rendered[footerIdx:]
	if len(window) > 200 {
		window = window[:200]
	}
	if strings.Contains(window, "\x1b[?25h") {
		t.Fatalf("approval overlay footer should not be followed by hardware cursor show (\\x1b[?25h), got:\n%s", window)
	}
}

func TestApprovalOverlay_RunLoopAfterNavHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: ptrInt(2)})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForPaint(t)
	// Move down to option 2, then back to option 1, then confirm — the
	// fallback's only row is the No input row (plan 129), so the confirm
	// opens its editor and an empty Enter refuses without words.
	if _, err := writeEnd.Write([]byte{'j', 'k', '\r', '\r'}); err != nil {
		t.Fatalf("write navigation: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	rendered := out.String()
	footerIdx := strings.Index(rendered, "? for keys")
	if footerIdx < 0 {
		t.Fatalf("overlay output should show footer; got:\n%s", rendered)
	}
	// After each navigation re-render the cursor must stay hidden while the
	// overlay is visible. Only the final EndOverlay restore may show it.
	window := rendered[footerIdx:]
	if len(window) > 400 {
		window = window[:400]
	}
	if strings.Contains(window, "\x1b[?25h") {
		t.Fatalf("approval overlay footer should not be followed by hardware cursor show (\\x1b[?25h) while navigating, got:\n%s", window)
	}
}

type signalWriter struct {
	wrote chan struct{}
	once  sync.Once
	mu    sync.Mutex
	buf   strings.Builder
}

func newSignalWriter() *signalWriter {
	return &signalWriter{wrote: make(chan struct{})}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.wrote)
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

// --- Tests ---

func TestApprovalOverlay_EnterOnAllowOnceApproves(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls -la"}`,
	}
	// cursor starts at 0 (Yes, proceed), Enter commits
	decision, err := runOverlayWithKeys(t, req, []byte{'\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once (no update): %#v", decision)
	}
}

func TestApprovalOverlayRequestPermissionsScopeChoices(t *testing.T) {
	requested := &safety.RequestPermissionsResponse{
		Scope: safety.GrantScopeSession,
		Permissions: safety.RequestPermissionProfile{FileSystem: &safety.FileSystemPermissionProfile{Entries: []safety.FileSystemPermissionEntry{{
			Path: safety.FileSystemPermissionPath{Path: "/tmp/external"}, Access: safety.FileSystemAccessRead,
		}}}},
	}
	req := turn.ToolApprovalRequest{ToolName: "request_permissions", RequestedPermissions: requested}
	turnDecision, err := runOverlayWithKeys(t, req, []byte{'\r'})
	if err != nil || !turnDecision.Approved || turnDecision.RequestPermissionsResponse == nil || turnDecision.RequestPermissionsResponse.Scope != safety.GrantScopeTurn {
		t.Fatalf("turn decision=%+v err=%v", turnDecision, err)
	}
	// Three rows and no reviewer (plan 203): a second row down is "for this
	// session".
	sessionDecision, err := runOverlayWithKeys(t, req, []byte{0x1b, '[', 'B', '\r'})
	if err != nil || !sessionDecision.Approved || sessionDecision.RequestPermissionsResponse == nil || sessionDecision.RequestPermissionsResponse.Scope != safety.GrantScopeSession {
		t.Fatalf("session decision=%+v err=%v", sessionDecision, err)
	}
	denyDecision, err := runOverlayWithKeys(t, req, []byte{'n'})
	if err != nil || !denyDecision.Denied {
		t.Fatalf("deny decision=%+v err=%v", denyDecision, err)
	}
}

func TestApprovalOverlayApplyPatchSessionChoiceCachesAffectedPaths(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "apply_patch",
		ToolInputJSON: `{"patch":"*** Begin Patch\\n*** End Patch","resolved_paths":["/repo/a.go","/repo/b.go"]}`,
	}
	decision, err := runOverlayWithKeys(t, req, []byte{0x1b, '[', 'B', '\r'})
	if err != nil || !decision.Approved || decision.Update == nil {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	if decision.Update.Destination != safety.DestinationSession || decision.Update.Behavior != safety.BehaviorAllow || len(decision.Update.Rules) != 2 {
		t.Fatalf("unexpected update: %+v", decision.Update)
	}
	for _, rule := range decision.Update.Rules {
		if rule.ToolName != "apply_patch" || !rule.BypassSandbox {
			t.Fatalf("unexpected rule: %+v", rule)
		}
	}
}

func TestApprovalOverlay_EscCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"rm -rf"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{0x1b})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Cancelled {
		t.Fatalf("expected cancelled: %#v", decision)
	}
}

func TestApprovalOverlay_CtrlCCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{0x03})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Cancelled {
		t.Fatalf("expected cancelled via Ctrl+C: %#v", decision)
	}
}

func TestApprovalOverlay_YShortcutApprovesAllowOnce(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{'y'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once via y: %#v", decision)
	}
}

func TestApprovalOverlay_NShortcutCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}
	// n opens the No row's editor; an empty Enter is the refusal without
	// words (plan 129).
	decision, err := runOverlayWithKeys(t, req, []byte{'n', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Denied || !decision.Cancelled {
		t.Fatalf("expected cancelled via n + empty enter: %#v", decision)
	}
}

func TestApprovalOverlayWebSearchUsesReadableQueryWithoutJSON(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:        "web_search",
		ToolInputJSON:   `{"query":"latest Go release notes","limit":5}`,
		PermissionInput: `{"query":"latest Go release notes","limit":5}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Web search approval",
		"Forebrain Harness wants to search the public web.",
		"Query: latest Go release notes",
		"Maximum results: 5",
		"Yes, search the web",
		"No",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web search overlay missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "don't search") {
		t.Fatalf("the No row is one word now (plan 129):\n%s", plain)
	}
	if strings.Contains(plain, `{"query"`) || strings.Contains(plain, `"limit"`) {
		t.Fatalf("web search overlay exposed raw JSON:\n%s", plain)
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"query"`) || strings.Contains(plain, `"limit"`) {
		t.Fatalf("web search explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlayWebFetchShowsThePageAsTheSubject(t *testing.T) {
	// The arguments carry the two keys older models still send (prompt,
	// max_bytes): the panel must read the page and nothing else from them.
	req := turn.ToolApprovalRequest{
		ToolName:      "web_fetch",
		ToolInputJSON: `{"url":"https://example.com/pricing","prompt":"Summarize the pricing tiers","max_bytes":1048576}`,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionCancel},
		},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Would you like me to fetch this page from the public web?",
		"https://example.com/pricing",
		"Yes, fetch the page",
		"No",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web fetch overlay missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "don't fetch") {
		t.Fatalf("the No row is one word now (plan 129):\n%s", plain)
	}
	for _, forbidden := range []string{
		"Web fetch approval",
		"Request details are unavailable",
		"Host:",
		`{"url"`,
		`"prompt"`,
		`"max_bytes"`,
		"URL:",
		"Instruction:",
		"Maximum download:",
		"Markdown",
		"Tool: web_fetch",
	} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("web fetch overlay must not show %q:\n%s", forbidden, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"https://example.com/pricing",
		"Access: Public web",
		"Redirects:",
		"Fails:",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web fetch explain pane missing %q:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{"Host:", `{"url"`} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("web fetch explain pane must not show %q:\n%s", forbidden, plain)
		}
	}
}

func TestApprovalOverlayWebFetchShowsALongURLEntirelyWithoutEllipsis(t *testing.T) {
	url := "https://example.com/docs/2026/very-long-path-segment-without-spaces-that-exceeds-the-overlay-width/and-more/segments?query=1"
	req := turn.ToolApprovalRequest{
		ToolName:      "web_fetch",
		ToolInputJSON: `{"url":"` + url + `"}`,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(48)
	plain := stripANSI(strings.Join(lines, ""))

	if !strings.Contains(plain, url) {
		t.Fatalf("long URL must survive whole across the wrapped lines:\n%s", plain)
	}
	for _, ellipsis := range []string{"…", "..."} {
		if strings.Contains(plain, ellipsis) {
			t.Fatalf("long URL was shortened with %q:\n%s", ellipsis, plain)
		}
	}
}

func TestApprovalOverlayGenericToolInputReadsAsFieldsNotJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "mcp__demo__search",
		ToolInputJSON: `{"query":"deploy","options":{"limit":10,"exact":true},"tags":["a","b"],"empty":"","items":[{"name":"x"}]}`,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionCancel},
		},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		// The title is the question in the reader's words; the tool's own
		// name is the engine's label for the call (owner 2026-12-05).
		"Call search on demo?",
		"Query: deploy",
		"Options:",
		"Limit: 10",
		"Exact: true",
		"Tags: a, b",
		"Empty: (empty)",
		"Items:",
		"- Name: x",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("generic tool overlay missing %q:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{`{"`, `"query"`, `"options"`, "Tool: ", "mcp__demo__search"} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("generic tool overlay exposed raw JSON (%s):\n%s", forbidden, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"query"`) {
		t.Fatalf("generic tool explain pane exposed raw JSON:\n%s", plain)
	}
}

// A write to a protected path is asked about rather than refused, so the overlay
// has to say what makes the path special: without it the user sees a diff and a
// path that look like any other write and cannot tell why they were stopped.
func TestApprovalOverlayShowsWhyAProtectedWriteWasStopped(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "write_file",
		ToolInputJSON: `{"file_path":"/home/u/.forebrain/skills/release/SKILL.md","resolved_file_path":"/home/u/.forebrain/skills/release/SKILL.md","content":"# Release\n","force_tool_approval":true,"approval_reason":"protected_path","justification":"Writing /home/u/.forebrain/skills/release/SKILL.md changes the \"release\" skill, whose files this session loads its instructions from."}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Create this file?",
		"Path: /home/u/.forebrain/skills/release/SKILL.md",
		"Reason: Writing",
		"loads its instructions from",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("protected-write overlay missing %q:\n%s", want, plain)
		}
	}
}

// An ordinary write carries no such reason and must not grow an empty row.
func TestApprovalOverlayOrdinaryWriteHasNoReasonLine(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "write_file",
		ToolInputJSON: `{"file_path":"/src/main.go","resolved_file_path":"/src/main.go","content":"package main\n"}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	if plain := stripANSI(strings.Join(lines, "\n")); strings.Contains(plain, "Reason:") {
		t.Fatalf("ordinary write overlay grew a reason row:\n%s", plain)
	}
}

// A permission request may carry the network alone. Its profile then has no
// file-system part, and the overlay used to read that part unconditionally —
// a nil dereference that took the terminal down on the request — while never
// naming the one thing a yes granted.
func TestApprovalOverlayNetworkOnlyPermissionRequestNamesTheNetwork(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName: "request_permissions",
		RequestedPermissions: &safety.RequestPermissionsResponse{
			Permissions: safety.RequestPermissionProfile{Network: safety.NewNetworkPermissionProfile(true)},
			Scope:       safety.GrantScopeTurn,
		},
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"Network: yes", "Yes, grant these permissions for this turn"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("network-only permission overlay missing %q:\n%s", want, plain)
		}
	}
}

// TestApprovalOverlaySkillPublishAsksAboutTheSkill pins the publish panel (plan
// 425 D6): a title for the skill, the question and the note in the body, and an
// Explain pane that adds the one fact the answer turns on. The tool's name and
// its JSON rows are all absent — a publish touches none of that. (The raw
// "Sandbox:" mode line the explain pane once carried is gone for every tool.)
func TestApprovalOverlaySkillPublishAsksAboutTheSkill(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "skill_publish",
		ToolInputJSON: `{"name":"run-forebrain","note":"fix driver","draft_path":"/w/skills/.drafts/run-forebrain/SKILL.md"}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Publish skill",
		"Publish run-forebrain as its next version",
		"Note: fix driver",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("publish overlay missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{"skill_publish", "draft_path", "Tool: ", "Sandbox:"} {
		if strings.Contains(plain, raw) {
			t.Fatalf("publish overlay exposed %q:\n%s", raw, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(80)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Publish run-forebrain as its next version",
		"Note: fix driver",
		"It takes effect in the next session",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("publish explain pane missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{"skill_publish", "Sandbox:", "draft_path"} {
		if strings.Contains(plain, raw) {
			t.Fatalf("publish explain pane exposed %q:\n%s", raw, plain)
		}
	}
}

func TestApprovalOverlayMemoryNoteRendersMarkdownWithoutRawJSON(t *testing.T) {
	note := "## User preference\n\n- Prefer **concise** updates."
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":"user-profile.md","note":"## User preference\n\n- Prefer **concise** updates."}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Memory note approval",
		"Action: Save durable memory note",
		"Filename: user-profile.md",
		"Note preview:",
		"User preference",
		"Prefer concise updates.",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("memory-note overlay missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{`"filename"`, `"note"`, `\n`, "Input: {", note} {
		if strings.Contains(plain, raw) {
			t.Fatalf("memory-note overlay exposed raw payload %q:\n%s", raw, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(80)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `"note"`) || strings.Contains(plain, `\n`) || strings.Contains(plain, "Tool input:") {
		t.Fatalf("memory-note explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlayMemoryNoteMalformedInputUsesSafeFallback(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(60)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "Memory note details are unavailable.") {
		t.Fatalf("missing malformed-input fallback:\n%s", plain)
	}
	if strings.Contains(plain, `{"filename":`) {
		t.Fatalf("malformed raw JSON leaked:\n%s", plain)
	}
}

func TestApprovalOverlay_DownArrowThenEnterPersistsSuggestedPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:             "Bash",
		ToolInputJSON:        `{"command":"go test ./..."}`,
		PermissionToolName:   "Bash",
		ExactRuleContent:     "go test ./...",
		PrefixRuleContent:    "go test:*",
		SuggestedDestination: safety.DestinationLocalSettings,
	}
	// Down once selects the persistent prefix choice.
	keys := []byte{0x1b, '[', 'B', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected persistent rule update: %#v", decision)
	}
	if decision.Update.Destination != safety.DestinationLocalSettings {
		t.Fatalf("expected local settings destination, got %s", decision.Update.Destination)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].RuleContent != "" ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test"}) {
		t.Fatalf("expected prefix rule, got %#v", decision.Update.Rules)
	}
}

func TestApprovalOverlay_NumberKey3Cancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Key 3 selects the No input row; Enter opens its editor and an empty
	// Enter refuses without words (plan 129).
	decision, err := runOverlayWithKeys(t, req, []byte{'3', '\r', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Denied || !decision.Cancelled {
		t.Fatalf("expected cancelled via key 3: %#v", decision)
	}
}

func TestApprovalOverlay_OutOfRangeNumberKeepsSelection(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{'5', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Denied || decision.Cancelled {
		t.Fatalf("expected unchanged allow selection via key 5: %#v", decision)
	}
}

func TestApprovalOverlay_CtrlEToggleDoesNotChangeDecision(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls -la"}`,
	}
	// Ctrl+E to show explain, Ctrl+E to hide, then Enter on option 0 (Yes, proceed)
	keys := []byte{0x05, 0x05, '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once unchanged after Ctrl+E: %#v", decision)
	}
}

func TestApprovalOverlay_DescriptionRenderedWhenSet(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"command -v forebrain","description":"Check Forebrain Harness availability"}`,
		Description:   "Check Forebrain Harness availability",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "Check Forebrain Harness availability") {
		t.Fatalf("description not rendered; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_ShellApprovalReasonExplainsSandboxEscalation(t *testing.T) {
	reason := "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?"
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"go test ./... -count=1","sandbox_permissions":"require_escalated"}`,
		Reason:        reason,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	lines, _ := overlay.buildApprovalContent(120)
	// The reason is folded at word boundaries, so it is read back with its
	// folds as the spaces they replaced.
	plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{"Reason: This command was blocked", "127.0.0.1:0", "full access?"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("sandbox escalation reason missing %q from overlay:\n%s", want, plain)
		}
	}
}

// TestApprovalOverlay_SandboxAsksSpeakPlainly pins the shell escalation panel
// (owner 2026-12-16): the question names what a yes grants in the picker's own
// words — full access, one write path, the network — and neither the sandbox
// concept nor the engine's profile names appear anywhere on the panel.
func TestApprovalOverlay_SandboxAsksSpeakPlainly(t *testing.T) {
	cases := []struct {
		name      string
		inputJSON string
		reason    string
		wantTitle string
	}{
		{
			name:      "the model asked for more reach",
			inputJSON: `{"command":"echo gate-approve","sandbox_permissions":"require_escalated"}`,
			reason:    "explore approval overlay",
			wantTitle: "Run this command with full access?",
		},
		{
			name:      "a refused command retries on the host",
			inputJSON: `{"command":"go test ./...","sandbox_permissions":"require_escalated","approval_reason":"sandbox_denied","sandbox_denial_reason":"listen tcp 127.0.0.1:0: bind: operation not permitted"}`,
			wantTitle: "Run this command with full access?",
		},
		{
			name:      "a scoped retry gains one write path",
			inputJSON: `{"command":"cp x /tmp/out","scoped_sandbox_retry":true,"additional_permissions":{"file_system":{"entries":[{"access":"write","path":{"path":"/tmp/out"}}]}}}`,
			wantTitle: "Let this command write /tmp/out and try again?",
		},
		{
			name:      "a scoped retry gains the network",
			inputJSON: `{"command":"curl example.com","scoped_sandbox_retry":true,"additional_permissions":{"network":{"enabled":true}}}`,
			wantTitle: "Let this command reach the network and try again?",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: tc.inputJSON, Reason: tc.reason}
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
			lines, _ := overlay.buildApprovalContent(120)
			plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
			if !strings.Contains(plain, tc.wantTitle) {
				t.Fatalf("title %q missing from panel:\n%s", tc.wantTitle, plain)
			}
			if strings.Contains(strings.ToLower(plain), "sandbox") {
				t.Fatalf("panel exposed the sandbox concept:\n%s", plain)
			}
		})
	}
	// A read-only worker's command: the panel states what a yes grants without
	// naming the engine's profiles.
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"touch out.txt"}`, ProfileElevation: true}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	lines, _ := overlay.buildApprovalContent(120)
	plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	if !strings.Contains(plain, "A yes lets this one command write files in the workspace.") {
		t.Fatalf("elevation fact missing from panel:\n%s", plain)
	}
	if strings.Contains(strings.ToLower(plain), "sandbox") {
		t.Fatalf("elevation panel exposed the sandbox concept:\n%s", plain)
	}
}

func TestApprovalOverlay_DescriptionSuppressedWhenEmpty(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
		Description:   "",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Description:") {
		t.Fatalf("description row should be absent when empty; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_FileMutationLabels(t *testing.T) {
	tests := []struct {
		name string
		tool string
	}{
		{name: "edit internal", tool: "edit_file"},
		{name: "edit alias", tool: "Edit"},
		{name: "write internal", tool: "write_file"},
		{name: "write alias", tool: "Write"},
		{name: "multi edit internal", tool: "multi_edit"},
		{name: "multi edit alias", tool: "MultiEdit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{
				ToolName:           tt.tool,
				PermissionToolName: tt.tool,
				PermissionInput:    "internal/memories/pollution_test.go",
				ExactRuleContent:   "internal/memories/pollution_test.go",
				PrefixRuleContent:  "internal/memories/*",
			}
			choices := buildOverlayChoices(withServiceDecisions(req), 0)
			want := []string{
				"Yes, proceed",
				"Yes, and don't ask again for these files",
				"No",
			}
			if len(choices) != len(want) {
				t.Fatalf("choices = %d, want %d", len(choices), len(want))
			}
			for i, label := range want {
				if choices[i].label != label {
					t.Errorf("choice %d = %q, want %q", i+1, choices[i].label, label)
				}
			}
		})
	}
}

func TestApprovalOverlay_FileMutationSessionChoice(t *testing.T) {
	choices := buildOverlayChoices(withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "write_file",
		PermissionToolName: "write_file",
		ExactRuleContent:   "forebrain.yaml",
	}), 0)
	if got, want := choices[1].label, "Yes, and don't ask again for these files"; got != want {
		t.Fatalf("session label = %q, want %q", got, want)
	}
	if choices[1].dst != safety.DestinationSession {
		t.Fatalf("destination = %q, want session", choices[1].dst)
	}
}

func TestApprovalOverlay_FileMutationDoesNotOfferRuleAmendment(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "edit_file",
		PermissionToolName: "edit_file",
		ExactRuleContent:   "internal/memories/pollution_test.go",
		PrefixRuleContent:  "internal/memories/*",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.cursor = 1
	overlay.showHelp = true
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := strings.Join(lines, "\n")
	for _, want := range []string{
		"y / Y      Yes, proceed (option 1)",
		"n / N      No (option 3)",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered help missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Tab        amend") {
		t.Fatalf("file mutation approval exposed rule amendment:\n%s", rendered)
	}
}

// TestApprovalOverlayRendersEveryChangedLine guards the property the overlay
// exists for: the user can read the whole change before approving it. The
// per-file auto-collapse is /diff's scrollback policy and must not reach a
// modal that asks for a decision — a file just past the threshold used to
// render as "▸ … (collapsed — 57 changed lines)" with no way to expand it.
func TestApprovalOverlayRendersEveryChangedLine(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 57), nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	if strings.Contains(plain, "collapsed") {
		t.Fatalf("approval overlay collapsed the diff it is asking about:\n%s", plain)
	}
	if strings.Contains(plain, "▸") {
		t.Fatalf("approval overlay showed a collapsed-file chevron:\n%s", plain)
	}
	for _, want := range []string{"const added000", "const added028", "const added056"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("approval overlay dropped %q from the diff:\n%s", want, plain)
		}
	}
	// The decision rows must still be part of the block, below the diff.
	if !strings.Contains(plain, "Yes, proceed") {
		t.Fatalf("approval overlay lost its options:\n%s", plain)
	}
}

// TestApprovalOverlayKeepsStyledRenderOnHugeDiff pins the removal of the old
// 500-line plain-text fallback: size changes nothing about how the diff is
// rendered, because the overlay scrolls and the render is cached.
func TestApprovalOverlayKeepsStyledRenderOnHugeDiff(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 900), nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	if strings.Contains(plain, "@@ ") || strings.Contains(plain, "+++ ") {
		t.Fatalf("huge diff fell back to raw unified-diff text:\n%s", firstLines(plain, 6))
	}
	if !strings.Contains(plain, "const added899") {
		t.Fatalf("huge diff was truncated before its last line:\n%s", firstLines(plain, 6))
	}
}

// TestApprovalOverlayCachesDiffBody covers the reason the size cap could be
// deleted: buildApprovalContent runs on every keystroke, so the styled render
// must happen once per width/theme instead of per key.
func TestApprovalOverlayCachesDiffBody(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 57), nil)
	if _, _ = overlay.buildApprovalContent(100); !overlay.diffBody.valid {
		t.Fatalf("first render did not populate the diff cache")
	}

	// Poison the cache: a second render at the same width must reuse it.
	overlay.diffBody.lines = []string{"CACHED-BODY"}
	lines, _ := overlay.buildApprovalContent(100)
	if !strings.Contains(strings.Join(lines, "\n"), "CACHED-BODY") {
		t.Fatalf("second render re-rendered the diff instead of reusing the cache")
	}

	// A width change must invalidate it, or a resize would keep stale rows.
	lines, _ = overlay.buildApprovalContent(120)
	if strings.Contains(strings.Join(lines, "\n"), "CACHED-BODY") {
		t.Fatalf("width change reused the diff rendered for the old width")
	}
}

// TestApprovalOverlayScrollKeysReleaseTheOptionAnchor checks the halves of the
// scroll contract: keys that change the selection re-anchor the block on its
// option rows, and the scroll keys — whose whole purpose is to move away from
// them — do not.
func TestApprovalOverlayScrollKeysReleaseTheOptionAnchor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), editApprovalRequest(t, 57), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()
	if !overlay.keepOptionsInView {
		t.Fatalf("a freshly opened overlay must show its options")
	}
	// The overlay opens pinned to the end of its content, so the keys are walked
	// in an order where each one has somewhere to go: up a page, back down a
	// page, up to the top, back down to the bottom. The anchor is re-armed
	// without repainting, which would pin the content back to the end.
	for _, key := range []parsedKey{{kind: rawKeyPageUp}, {kind: rawKeyPageDown}, {kind: rawKeyHome}, {kind: rawKeyEnd}} {
		overlay.keepOptionsInView = true
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("scroll key %v ended the overlay", key.kind)
		}
		if overlay.keepOptionsInView {
			t.Fatalf("scroll key %v snapped the overlay back to its options", key.kind)
		}
	}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyDown}); done {
		t.Fatalf("selection key ended the overlay")
	}
	if !overlay.keepOptionsInView {
		t.Fatalf("moving the selection must bring the options back into view")
	}
}

// The reviewer picker takes the page keys too, and until they released the
// anchor the render that followed each one pinned the overlay straight back to
// the end of its content, which made both keys look dead.
func TestPlanReviewPickerScrollKeysReleaseTheOptionAnchor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	req := exitPlanReviewRequest(t, "# Plan\n\n"+strings.Repeat("- a step of the plan\n", 60))
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(req), nil)
	overlay.resetFocusForOpen()
	overlay.enterPlanReviewMode()
	overlay.renderViewport()

	r.mu.Lock()
	pinned := r.overlayScrollOffset
	r.mu.Unlock()
	if pinned == 0 {
		t.Fatalf("the fixture must be tall enough to scroll")
	}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyPageUp}); done {
		t.Fatal("PageUp ended the overlay")
	}
	if overlay.keepOptionsInView {
		t.Fatal("PageUp in the reviewer picker must release the option anchor")
	}
	overlay.renderViewport()
	r.mu.Lock()
	scrolled := r.overlayScrollOffset
	r.mu.Unlock()
	if scrolled >= pinned {
		t.Fatalf("the render after PageUp pinned the overlay back to %d, want it above the pinned %d", scrolled, pinned)
	}
}

// A reviewer list taller than the overlay was pinned to the end of the content
// on every key, the way the short verdict list is, so the rows at its top — and
// the selection with them — were scrolled off the overlay: Down hid models 1 and
// 2 along with the arrow. The picker opens on its question and then scrolls
// only as far as the selection needs, in both directions — taking the question
// along at the first model and the key hint along at the last, which a scroll
// to the bare selection would leave off screen.
func TestPlanReviewPickerKeepsTheSelectionOnScreen(t *testing.T) {
	r := newComposerRenderer(t, 100, 30)
	req := exitPlanReviewRequest(t, "# Plan\n\n"+strings.Repeat("- a step of the plan\n", 10))
	req.PlanReviewModels = nil
	for i := 1; i <= 21; i++ {
		req.PlanReviewModels = append(req.PlanReviewModels, turn.PlanReviewModelOption{
			Provider: "opencode-go",
			Model:    fmt.Sprintf("model-%02d", i),
			Current:  i == 12,
		})
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(req), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()
	press := func(key parsedKey) string {
		t.Helper()
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("key %v ended the overlay", key.kind)
		}
		overlay.renderViewport()
		return paintedScreen(r)
	}
	const question = "Which model should review this plan?"
	// The rows carry the picker's cursor and the name, in two columns, with no
	// row number: a model is named, not numbered.
	selected := func(i int) string { return fmt.Sprintf("%s opencode-go/model-%02d", selectorCursorGlyph, i) }
	plainRow := func(i int) string { return fmt.Sprintf("  opencode-go/model-%02d", i) }

	screen := press(parsedKey{kind: rawKeyRune, r: 'm'})
	if !overlay.planReviewPicking {
		t.Fatal("m must open the reviewer picker")
	}
	if !strings.Contains(screen, question) || !strings.Contains(screen, selected(1)) {
		t.Fatalf("the picker must open on its question with model 1 selected:\n%s", screen)
	}

	screen = press(parsedKey{kind: rawKeyDown})
	if !strings.Contains(screen, selected(2)) {
		t.Fatalf("Down scrolled the selection off the overlay:\n%s", screen)
	}
	if !strings.Contains(screen, plainRow(1)) || !strings.Contains(screen, question) {
		t.Fatalf("Down moved a selection that was already on screen, hiding the rows above it:\n%s", screen)
	}
	for i := 3; i <= 21; i++ {
		if screen = press(parsedKey{kind: rawKeyDown}); !strings.Contains(screen, selected(i)) {
			t.Fatalf("model %d selected but not on screen:\n%s", i, screen)
		}
	}
	const hint = "esc to go back enter to request the review"
	if strings.Contains(screen, question) || !strings.Contains(screen, hint) {
		t.Fatalf("the last model must scroll the question away and bring the key hint along:\n%s", screen)
	}
	for i := 20; i >= 1; i-- {
		if screen = press(parsedKey{kind: rawKeyUp}); !strings.Contains(screen, selected(i)) {
			t.Fatalf("model %d selected but not on screen:\n%s", i, screen)
		}
	}
	if !strings.Contains(screen, question) || strings.Contains(screen, hint) {
		t.Fatalf("the first model must scroll the key hint away and bring the question along:\n%s", screen)
	}
}

// An overlay that already fits on screen has nowhere to scroll, so a scroll key
// must leave it anchored: releasing the anchor would stop pinning the option
// rows to the bottom, and in the feedback field it would hide the caret, both
// for a gesture that moved nothing.
func TestApprovalOverlayScrollKeysKeepTheAnchorWhenNothingMoves(t *testing.T) {
	setForcedTermSize(80, 40)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()

	for _, key := range []parsedKey{{kind: rawKeyPageUp}, {kind: rawKeyPageDown}, {kind: rawKeyHome}, {kind: rawKeyEnd}} {
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("scroll key %v ended the overlay", key.kind)
		}
		if !overlay.keepOptionsInView {
			t.Fatalf("scroll key %v released the anchor on an overlay that cannot scroll", key.kind)
		}
	}
}

func firstLines(s string, n int) string {
	rows := strings.Split(s, "\n")
	if len(rows) > n {
		rows = rows[:n]
	}
	return strings.Join(rows, "\n")
}

func TestApprovalOverlay_AlwaysLabelShowsPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:          "Bash",
		ToolInputJSON:     `{"command":"go test ./..."}`,
		PrefixRuleContent: "go test:*",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for commands that start with `go test`" {
		t.Fatalf("persistent label = %q, want prefix label", choices[1].label)
	}
	if choices[2].label != "No" || !choices[2].feedbackInput {
		t.Fatalf("cancel label = %q feedbackInput=%v, want the No input row (plan 129)", choices[2].label, choices[2].feedbackInput)
	}
}

// A compound command whose clauses yield no prefix at all offers the command
// itself instead of leaving "yes, this once" as the only way to approve it.
func TestApprovalOverlay_ExactCommandChoicePersistsThatCommandOnly(t *testing.T) {
	command := "gofmt -w internal/a.go && rm -rf /tmp/x"
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ToolInputJSON:      `{"command":"gofmt -w internal/a.go && rm -rf /tmp/x"}`,
		ExactRuleContent:   command,
		BypassSandbox:      true,
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d: %#v", len(choices), choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q", choices[1].label)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil || len(decision.Update.Rules) != 1 {
		t.Fatalf("decision did not persist a rule: %#v", decision)
	}
	rule := decision.Update.Rules[0]
	if decision.Update.Destination != safety.DestinationLocalSettings ||
		rule.Command != command || rule.RuleContent != "" || len(rule.CommandPrefix) != 0 || !rule.BypassSandbox {
		t.Fatalf("persisted rule = %+v (destination %q)", rule, decision.Update.Destination)
	}
	if msg, ok := approvalConfirmationText(req, decision); !ok || msg != "You approved forebrain to always run "+command {
		t.Fatalf("confirmation = %q (%v)", msg, ok)
	}
}

// Every persistent choice that covers one command and nothing else says so in
// the same words, whatever that command looks like. The command is displayed
// in full above the choices, so a row that repeated it added nothing and, on
// a long one, wrapped over several lines.
func TestApprovalOverlay_OneCommandScopeHasOneWording(t *testing.T) {
	const want = "Yes, and don't ask again for this command"
	for _, command := range []string{
		"gofmt -w internal/a.go && rm -rf /tmp/x",
		"gofmt -w internal/a.go && rm -rf /tmp/scratch/build/artifacts/generated/output",
		"gofmt -w internal/foo.go internal/bar.go",
		"sudo ls",
	} {
		req := withServiceDecisions(turn.ToolApprovalRequest{
			ToolName:           "Bash",
			PermissionToolName: "Bash",
			ToolInputJSON:      `{"command":` + quoteJSON(t, command) + `}`,
			ExactRuleContent:   command,
			BypassSandbox:      true,
		})
		choices := buildOverlayChoices(req, 0)
		if len(choices) != 3 || choices[1].label != want {
			t.Fatalf("%q persistent label = %q", command, choices[1].label)
		}
	}
}

// The model wraps its real work in the same scaffolding every call — an
// `export VAR=$(...)` in front, a `| tail -N` behind — and only the middle
// clause varies. The engine allows a compound command only when every clause
// that is not known-safe matches a rule of its own, so the persistent row has
// to store one rule per clause: the scaffolding verbatim, the work as a prefix.
// A single rule naming one clause would leave the prompt returning forever.
func TestApprovalOverlay_CompoundCommandPersistsOneRulePerClause(t *testing.T) {
	command := `export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean install -DskipTests 2>&1 | tail -12`
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ToolInputJSON:      `{"command":` + quoteJSON(t, command) + `}`,
		ExactRuleContent:   command,
		BypassSandbox:      true,
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d: %#v", len(choices), choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command or its `mvn clean` variants" {
		t.Fatalf("persistent label = %q", choices[1].label)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("decision did not persist a rule: %#v", decision)
	}
	want := []safety.PermissionRuleValue{
		{ToolName: "Bash", Command: "export JAVA_HOME=$(/usr/libexec/java_home -v 17)", BypassSandbox: true},
		{ToolName: "Bash", CommandPrefix: []string{"mvn", "clean"}, BypassSandbox: true},
	}
	if len(decision.Update.Rules) != len(want) {
		t.Fatalf("persisted rules = %+v", decision.Update.Rules)
	}
	for i, rule := range decision.Update.Rules {
		if rule.Command != want[i].Command || rule.RuleContent != want[i].RuleContent ||
			!slices.Equal(rule.CommandPrefix, want[i].CommandPrefix) || !rule.BypassSandbox {
			t.Fatalf("rule %d = %+v, want %+v", i, rule, want[i])
		}
	}
	// The remembered set is what the engine needs to stop asking: the same
	// command with a different pager, and a different mvn goal, both pass.
	store := safety.NewStore()
	store.ReplaceRules(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules)
	engine := &safety.Engine{}
	for _, next := range []string{
		command,
		`export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean install -DskipTests 2>&1 | tail -4`,
		`export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean package -q 2>&1 | head -20`,
	} {
		if d := engine.EvaluateForSession(store, "", "Bash", next); d.Behavior != safety.BehaviorAllow {
			t.Fatalf("%q evaluated as %s/%s, want allow", next, d.Behavior, d.Reason)
		}
	}
}

// exactCommandApproval builds the request/decision pair produced by choosing
// "don't ask again for this exact command" on a Bash prompt.
func exactCommandApproval(command string) (turn.ToolApprovalRequest, turn.ToolApprovalDecision) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ToolInputJSON:      `{"command":"git commit"}`,
		ExactRuleContent:   command,
		BypassSandbox:      true,
	})
	decision := turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationLocalSettings,
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: command, BypassSandbox: true}},
	}}
	return req, decision
}

// The confirmation names the approved command in full, so the sink — not the
// text builder — is what keeps it inside three display lines. Drives
// printApprovalConfirmation so removing the cap fails the test.
func TestApprovalSink_ConfirmationIsCappedAtThreeLines(t *testing.T) {
	setForcedTermSize(80, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	command := "git commit -m \"" + strings.Repeat("重构 approval ", 30) + "\""
	req, decision := exactCommandApproval(command)

	var buf bytes.Buffer
	NewInteractiveApprovalSinkWithTTY(&buf, nil).printApprovalConfirmation(req, decision)

	out := strings.TrimSpace(buf.String())
	lines := strings.Split(out, "\r\n")
	if len(lines) != approvalConfirmationMaxLines {
		t.Fatalf("expected %d display lines, got %d: %q", approvalConfirmationMaxLines, len(lines), out)
	}
	if !strings.HasSuffix(out, "…") {
		t.Fatalf("truncated confirmation missing ellipsis: %q", out)
	}
	if !strings.Contains(out, "always run git commit") {
		t.Fatalf("confirmation does not name the command: %q", out)
	}
	for _, line := range lines {
		if w := displayLineWidth(line); w > forcedTermWidth {
			t.Fatalf("line of %d columns exceeds the %d-column terminal: %q", w, forcedTermWidth, line)
		}
	}
}

// The approved command is model-authored, so it can carry terminal escapes and
// newlines. None of it may reach the terminal verbatim: a surviving CSI/OSC
// repaints or retitles the terminal, and an ESC also defeats the wrapper's
// width math, which is what the three-line cap rides on.
func TestApprovalSink_ConfirmationStripsTerminalControlSequences(t *testing.T) {
	setForcedTermSize(80, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	command := "echo hi\x1b[2J\x1b]0;pwned\x07 && \rrm -rf /\nsecond line\ttabbed‮gnitirw"
	req, decision := exactCommandApproval(command)

	var buf bytes.Buffer
	NewInteractiveApprovalSinkWithTTY(&buf, nil).printApprovalConfirmation(req, decision)

	// The leading ✔ is styled by the sink itself; strip that known-good SGR
	// pair before asserting no escapes survived from the command.
	out := strings.ReplaceAll(strings.ReplaceAll(buf.String(), "\x1b[32m", ""), "\x1b[0m", "")
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("escape sequence survived into the confirmation: %q", out)
	}
	// CRLF is the sink's own line separator; what must not survive is any
	// control character carried in from the command.
	body := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", " ")
	for _, bad := range []string{"\x07", "\n", "\r", "\t", "‮", "[2J", "0;pwned"} {
		if strings.Contains(body, bad) {
			t.Fatalf("control payload %q survived: %q", bad, out)
		}
	}
	if !strings.Contains(out, "echo hi") || !strings.Contains(out, "rm -rf /") {
		t.Fatalf("sanitizing dropped the command text itself: %q", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\r\n"); len(lines) > approvalConfirmationMaxLines {
		t.Fatalf("expected at most %d lines, got %d: %q", approvalConfirmationMaxLines, len(lines), out)
	}
}

func TestApprovalOverlay_WebFetchRemembersTheHost(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "WebFetch",
		PermissionToolName: "WebFetch",
		ToolInputJSON:      `{"url":"https://example.com/docs"}`,
		ExactRuleContent:   "https://example.com/docs",
		PrefixRuleContent:  "domain:example.com",
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 || choices[1].label != "Yes, and don't ask again for `example.com`" {
		t.Fatalf("webfetch choices = %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if decision.Update == nil || len(decision.Update.Rules) != 1 ||
		decision.Update.Rules[0].RuleContent != "domain:example.com" ||
		decision.Update.Destination != safety.DestinationLocalSettings {
		t.Fatalf("webfetch decision = %#v", decision)
	}
	if msg, ok := approvalConfirmationText(req, decision); !ok || msg != "You approved forebrain to always fetch example.com" {
		t.Fatalf("confirmation = %q (%v)", msg, ok)
	}
}

func TestApprovalOverlay_ReadRemembersThePathForTheSession(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Read",
		PermissionToolName: "Read",
		ToolInputJSON:      `{"file_path":"/tmp/notes.txt"}`,
		ExactRuleContent:   "/tmp/notes.txt",
		PrefixRuleContent:  "/tmp/*",
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 || choices[1].label != "Yes, and don't ask again for this file in this session" {
		t.Fatalf("read choices = %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if decision.Update == nil || decision.Update.Destination != safety.DestinationSession ||
		len(decision.Update.Rules) != 1 || decision.Update.Rules[0].RuleContent != "/tmp/notes.txt" {
		t.Fatalf("read decision = %#v", decision)
	}
}

func TestApprovalOverlay_CommandPolicyChoiceUsesServerProposedPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:             "Bash",
		PermissionToolName:   "Bash",
		PrefixRuleContent:    "go:*",
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationLocalSettings},
		SuggestedDestination: safety.DestinationLocalSettings,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionAcceptWithExecPolicyAmendment, ExecPolicyAmendment: safety.ExecPolicyAmendment{"go", "test", "./..."}},
			{Decision: safety.DecisionCancel},
		},
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 || !slices.Equal(choices[1].commandPrefix, []string{"go", "test", "./..."}) {
		t.Fatalf("choices did not preserve the service proposal: %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyTab}); done {
		t.Fatal("Tab must not commit or edit a command policy amendment")
	}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil || len(decision.Update.Rules) != 1 ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test", "./..."}) {
		t.Fatalf("decision did not preserve the server-proposed prefix: %#v", decision)
	}
}

// gofmt has no subcommand, so the prefix derived from the command keeps every
// word of it. Stored as a prefix rule that would still authorize "gofmt -w
// <those files> <anything else>", which is more than the row can promise, so
// the command itself is what gets remembered.
func TestApprovalOverlay_WholeWordPrefixPersistsTheCommandInstead(t *testing.T) {
	command := "gofmt -w internal/foo.go internal/bar.go"
	suggestion := safety.BuildToolApprovalSuggestion("shell", map[string]any{
		"command": command,
	})
	req := turn.ToolApprovalRequest{
		ToolName:             "shell",
		ToolInputJSON:        `{"command":"gofmt -w internal/foo.go internal/bar.go"}`,
		PermissionToolName:   suggestion.PermissionToolName,
		PermissionInput:      suggestion.PermissionInput,
		ExactRuleContent:     suggestion.ExactRuleContent,
		PrefixRuleContent:    suggestion.PrefixRuleContent,
		BypassSandbox:        true,
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationLocalSettings},
		SuggestedDestination: safety.DestinationLocalSettings,
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q, want the single-command label", choices[1].label)
	}
	if len(choices[1].commandPrefix) != 0 {
		t.Fatalf("persistent choice still carries a prefix amendment: %#v", choices[1].commandPrefix)
	}

	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected approved persistent update: %#v", decision)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].Command != command ||
		decision.Update.Rules[0].RuleContent != "" || len(decision.Update.Rules[0].CommandPrefix) != 0 ||
		!decision.Update.Rules[0].BypassSandbox {
		t.Fatalf("expected the command persisted as itself, got %#v", decision.Update.Rules)
	}

	// The grant covers the command the user saw and stops there.
	store := safety.NewStore()
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules[0])
	if d := safety.NewEngine().Evaluate(store, "Bash", command); d.Behavior != safety.BehaviorAllow {
		t.Fatalf("the remembered command does not authorize itself: %+v", d)
	}
	if d := safety.NewEngine().Evaluate(store, "Bash", command+" internal/extra.go"); d.Matched != nil {
		t.Fatalf("the grant leaked to a longer command: %+v", d)
	}
}

// The persistent choice for a subcommand-style tool names the reusable part of
// the command. Offering "git --no-pager revert cb9df32f --no-edit" remembered a
// rule for one commit that could never match again.
func TestApprovalOverlay_GitSuggestionDropsInvocationOperands(t *testing.T) {
	command := "git --no-pager revert cb9df32f --no-edit"
	suggestion := safety.BuildToolApprovalSuggestion("shell", map[string]any{"command": command})
	req := turn.ToolApprovalRequest{
		ToolName:             "shell",
		ToolInputJSON:        `{"command":` + quoteJSON(t, command) + `}`,
		PermissionToolName:   suggestion.PermissionToolName,
		PermissionInput:      suggestion.PermissionInput,
		ExactRuleContent:     suggestion.ExactRuleContent,
		PrefixRuleContent:    suggestion.PrefixRuleContent,
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationLocalSettings},
		SuggestedDestination: safety.DestinationLocalSettings,
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for commands that start with `git --no-pager revert`" {
		t.Fatalf("persistent label = %q, want the git revert prefix", choices[1].label)
	}
	if !slices.Equal(choices[1].commandPrefix, []string{"git", "--no-pager", "revert"}) {
		t.Fatalf("persistent choice amendment = %#v", choices[1].commandPrefix)
	}

	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if len(decision.Update.Rules) != 1 ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"git", "--no-pager", "revert"}) {
		t.Fatalf("persisted rule = %#v", decision.Update.Rules)
	}
	// The rule the user just agreed to has to authorize the command in front of
	// them, and the next revert too.
	store := safety.NewStore()
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules[0])
	for _, cmd := range []string{command, "git --no-pager revert HEAD~1"} {
		if d := safety.NewEngine().Evaluate(store, "Bash", cmd); d.Behavior != safety.BehaviorAllow {
			t.Errorf("Evaluate(%q) = %q, want allow", cmd, d.Behavior)
		}
	}
}

// "sudo" alone is a banned prefix, so the engine refuses to shorten the
// command and the derived prefix keeps every word. That is not a prefix worth
// storing as one, so the command is remembered as itself.
func TestApprovalOverlay_BannedWidePrefixOffersTheCommandItself(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "Bash",
		ToolInputJSON:      `{"command":"sudo ls"}`,
		PermissionToolName: "Bash",
		ExactRuleContent:   "sudo ls",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 || len(choices[1].commandPrefix) != 0 ||
		len(choices[1].commandRules) != 1 || choices[1].commandRules[0].Command != "sudo ls" {
		t.Fatalf("choices = %#v, want the command remembered as itself", choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q, want the single-command label", choices[1].label)
	}
	if !choices[0].allowOnce || !choices[2].cancel {
		t.Fatalf("choices=%+v", choices)
	}
}

func TestApprovalOverlay_DoesNotOfferPrefixAmendment(t *testing.T) {
	withPrefix := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ExactRuleContent:   "go test ./...",
		PrefixRuleContent:  "go test:*",
	}, nil)
	withPrefix.cursor = 1
	width, _ := withPrefix.termSize()
	lines, _ := withPrefix.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Tab to amend") {
		t.Fatalf("command policy amendment must be fixed to the server proposal; output:\n%s", rendered)
	}

	generic := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}, nil)
	generic.cursor = 1
	width, _ = generic.termSize()
	lines, _ = generic.buildApprovalContent(width)
	rendered = overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Tab to amend") {
		t.Fatalf("generic tool approval must not show prefix amend hint; output:\n%s", rendered)
	}
}

func TestShellInput_DescriptionFieldRoundTrips(t *testing.T) {
	// Verify the Description field JSON round-trips through encoding/decoding.
	// This simulates the agent emitting a description field and the approval
	// plumbing extracting it for the UI.
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls","description":"List files"}`,
		Description:   "List files",
	}, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "List files") {
		t.Fatalf("description 'List files' not in render; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_TabDoesNotAlterChoice(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Tab is ignored; Enter commits the selected decision.
	keys := []byte{'\t', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once after Tab no-op: %#v", decision)
	}
}

func TestApprovalOverlay_UpDoesNotWrapAtTop(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Up at cursor=0 → cursor stays at 0 → Enter → Yes, proceed
	keys := []byte{0x1b, '[', 'A', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once (no wrap at top): %#v", decision)
	}
}

func TestExitPlanChoicesOnlyControlContextAndProceeding(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "implementation.md")
	if err := os.WriteFile(plan, []byte("# Plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
		PlanFilePath:       plan,
	}
	choices := buildExitPlanChoices(req, 37)
	if len(choices) != 3 {
		t.Fatalf("choices=%d want 3", len(choices))
	}
	wantLabels := []string{
		"Yes, clear context (37% used) and proceed",
		"Yes, proceed",
		"No, keep planning",
	}
	for i, want := range wantLabels {
		if choices[i].label != want {
			t.Fatalf("choice %d label=%q want %q", i+1, choices[i].label, want)
		}
	}

	first := (&approvalOverlay{req: req, options: choices, cursor: 0}).commit()
	if !first.Approved || !first.ClearContext || first.Update != nil {
		t.Fatalf("first choice decision=%#v, want approve+clear without permission update", first)
	}
	second := (&approvalOverlay{req: req, options: choices, cursor: 1}).commit()
	if !second.Approved || second.ClearContext || second.Update != nil {
		t.Fatalf("second choice decision=%#v, want approve without clear or permission update", second)
	}
	third := (&approvalOverlay{req: req, options: choices, cursor: 2}).commit()
	if !third.Denied || third.Approved || third.Update != nil {
		t.Fatalf("third choice decision=%#v, want keep planning", third)
	}
}

func TestExitPlanChoicesRemainThreeWhenPlanFileIsMissing(t *testing.T) {
	choices := buildExitPlanChoices(turn.ToolApprovalRequest{
		ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode",
	}, 0)
	if len(choices) != 3 {
		t.Fatalf("choices=%d want 3", len(choices))
	}
	if got := choices[0].label; got != "Yes, clear context and proceed" {
		t.Fatalf("first label=%q", got)
	}
}

func TestRetrieveOutputApprovalOverlayShowsReadableFieldsNotJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "retrieve_output",
		PermissionToolName: "retrieve_output",
		ToolInputJSON:      `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
		PermissionInput:    `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Saved output approval",
		"Action: Search within saved output",
		"Saved output: #4",
		"Source: Shell command output",
		"Query: internal/clifacade/chat_session_permission_state.go",
		"Maximum matches: 5",
		"Reason: Recover the relevant diff.",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("approval overlay missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{`{"category"`, `"query":`, `"reason":`, "Tool input:"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("approval overlay exposed %q:\n%s", unwanted, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"category"`) || strings.Contains(plain, "Tool input:") {
		t.Fatalf("approval explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlay_PlanDenyEditLineHasNoPipeCursor(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		ToolInputJSON:      `{}`,
		PermissionToolName: "exit_plan_mode",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.feedback = feedbackPlanDeny
	overlay.feedbackBuf = []rune("please revise")
	overlay.feedbackCursor = len(overlay.feedbackBuf)
	width, _ := overlay.termSize()
	lines, cursorLine := overlay.buildApprovalContent(width)
	rendered := strings.Join(lines, "\n")

	if strings.Contains(rendered, "|") {
		t.Fatalf("plan-deny edit line should not contain '|' pipe indicator; output:\n%s", rendered)
	}
	if !strings.Contains(rendered, "> please revise") {
		t.Fatalf("plan-deny edit line should contain '> please revise'; output:\n%s", rendered)
	}
	if cursorLine < 0 {
		t.Fatalf("expected cursorLine >= 0 in plan-deny mode, got %d", cursorLine)
	}
}

func TestApprovalOverlay_PlanDenyBracketedPasteDoesNotSubmit(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		ToolInputJSON:      `{}`,
		PermissionToolName: "exit_plan_mode",
	}
	f := newFakeRawSelector(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, f.rs, req, nil)
	done := make(chan struct{})
	var decision turn.ToolApprovalDecision
	var runErr error
	go func() {
		decision, runErr = overlay.Run()
		close(done)
	}()

	// Choose "No, keep planning", then paste multiline feedback. The newline
	// inside the bracketed paste is content and must not act as Enter.
	f.write([]byte{'3', '\r'})
	f.write([]byte("\x1b[200~revise the API\nadd tests\x1b[201~"))

	select {
	case <-done:
		t.Fatalf("overlay submitted during paste: decision=%#v err=%v", decision, runErr)
	case <-time.After(100 * time.Millisecond):
	}

	// A separate, explicit Enter submits the feedback.
	f.write([]byte{'\r'})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overlay did not submit after explicit Enter")
	}
	if runErr != nil {
		t.Fatalf("overlay run failed: %v", runErr)
	}
	if !decision.Denied || decision.DenyReason != "revise the API\nadd tests" {
		t.Fatalf("unexpected denial decision: %#v", decision)
	}
}

func TestApprovalOverlay_QuestionMarkTogglesKeymap(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'?', '\r'}) // toggle help on, Enter → Yes, proceed
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved {
		t.Fatalf("expected approved after ?+Enter: %#v", decision)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "Keymap") {
		t.Fatalf("keymap pane not rendered after '?'; output:\n%s", rendered)
	}
	// The jump-key hint counts the visible rows (283: the exit-plan panel can
	// offer up to six), so it is asserted against this request's option count
	// rather than a fixed range.
	if !strings.Contains(rendered, fmt.Sprintf("1..%d", len(overlay.options))) {
		t.Fatalf("keymap missing 1..%d jump-key hint; output:\n%s", len(overlay.options), rendered)
	}
}

func TestApprovalOverlay_RunHoldsRendererMutexWhileAwaitingInput(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	f := newFakeRawSelector(t)
	renderMu := &sync.Mutex{}
	f.rs.mu = renderMu
	out := newSignalWriter()
	overlay := newApprovalOverlay(context.Background(), out, f.rs, req, nil)
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	select {
	case <-out.wrote:
	case <-time.After(time.Second):
		t.Fatal("approval overlay did not render")
	}
	if renderMu.TryLock() {
		renderMu.Unlock()
		t.Fatal("approval overlay should hold renderer mutex while waiting for input")
	}

	// The fallback row is the No input row (plan 129): the first Enter opens
	// its editor, an empty second Enter refuses without words.
	f.write([]byte{'\r', '\r'})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("overlay run failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("approval overlay did not finish")
	}
	if !renderMu.TryLock() {
		t.Fatal("approval overlay did not release renderer mutex after finishing")
	}
	renderMu.Unlock()
}

func TestApprovalOverlay_RerenderDoesNotStartWithBlankLine(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)

	width, _ := overlay.termSize()
	_, _ = overlay.buildApprovalContent(width)
	overlay.cursor = 1
	width, _ = overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.HasPrefix(rendered, "\r\n") {
		t.Fatalf("rerender must not start with leading blank line; output bytes: %q", rendered[:min(len(rendered), 20)])
	}
	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("rerender should contain overlay content; output:\n%q", rendered)
	}
}

func TestApprovalOverlay_RerenderAccountsForMultilineWrappedCommandRows(t *testing.T) {
	cmd := strings.Join([]string{
		"set -euo pipefail",
		"root=$(git rev-parse --show-toplevel)",
		"printf '%s' '" + strings.Repeat("x", 180) + "'",
	}, "\n")
	req := turn.ToolApprovalRequest{
		ToolName:           "Bash",
		ToolInputJSON:      `{"command":` + quoteJSON(t, cmd) + `}`,
		PermissionToolName: "Bash",
		PermissionInput:    cmd,
		ExactRuleContent:   "Bash",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	if len(lines) <= 5 {
		t.Fatalf("expected wrapped command to produce many visual lines, got %d", len(lines))
	}

	overlay.cursor = 1
	width, _ = overlay.termSize()
	lines, _ = overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "Run this command?") {
		t.Fatalf("rerender should contain overlay content; output:\n%q", rendered)
	}
}

func TestApprovalOverlay_RenderHidesCursorDuringOptionSelection(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.cursor = 1
	width, _ := overlay.termSize()
	lines, cursorLine := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")

	// During option selection the hardware cursor is hidden (cursorLine = -1);
	// the "> " arrow is the sole selection indicator.
	if cursorLine != -1 {
		t.Fatalf("expected cursorLine = -1 (cursor hidden) during option selection, got %d", cursorLine)
	}
	if !strings.Contains(rendered, "> ") {
		t.Fatalf("render should contain cursor indicator '> ', output:\n%s", rendered)
	}
}

func TestApprovalOverlay_RunClearsOverlayBeforeReturning(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'\r'})
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved {
		t.Fatalf("expected approved decision, got %#v", decision)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("expected overlay render, output:\n%s", rendered)
	}
}

// TestApprovalOverlay_UnknownToolAsksInPlainWords pins the overlay of a call
// with no shape of its own: the title is the question in the reader's words,
// and the tool's name — the engine's label for the call — appears nowhere in
// it (owner 2026-12-05).
func TestApprovalOverlay_UnknownToolAsksInPlainWords(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")

	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("title should be the question in plain words; output:\n%s", rendered)
	}
	for _, forbidden := range []string{"Tool approval", "Tool: ", "custom_tool", "Input: {}"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("overlay must not show %q; output:\n%s", forbidden, rendered)
		}
	}
}

func TestApprovalOverlay_NonBashToolDoesNotOfferPersistentChoice(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
		PrefixRuleContent:  "*",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 2 || !choices[0].allowOnce || !choices[1].cancel {
		t.Fatalf("choices=%+v", choices)
	}
}

func TestApprovalOverlay_OneShotOnly(t *testing.T) {
	choices := buildOverlayChoices(withServiceDecisions(turn.ToolApprovalRequest{
		ToolName: "mcp__demo__write", OneShotOnly: true,
	}), 0)
	if len(choices) != 2 || !choices[0].allowOnce || !choices[1].cancel {
		t.Fatalf("choices=%+v", choices)
	}
	for _, choice := range choices {
		if choice.dst != "" {
			t.Fatalf("one-shot choice persisted: %+v", choice)
		}
	}
}

func TestApprovalOverlay_MissingServiceDecisionsFailsClosed(t *testing.T) {
	choices := buildOverlayChoices(turn.ToolApprovalRequest{
		ToolName: "Bash", ToolInputJSON: `{"command":"go test ./..."}`,
	}, 0)
	if len(choices) != 1 || !choices[0].cancel {
		t.Fatalf("missing service decisions must expose only cancel: %#v", choices)
	}
}

// TestApprovalOverlay_ViewportModeSkipsLeadingBlankLine verifies that when the
// overlay is rendered from a cleared screen (viewport mode), the first render
// does NOT emit a leading \r\n — content starts from screen row 1 so no blank
// row sits above the approval block.
func TestApprovalOverlay_ViewportModeSkipsLeadingBlankLine(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}
	rs := &rawSelector{}
	overlay := newApprovalOverlay(context.Background(), io.Discard, rs, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	// The content should start with the separator line, NOT with a leading \r\n.
	if strings.HasPrefix(rendered, "\r\n") {
		t.Fatalf("viewport-mode first render must not start with leading \\r\\n; output: %q", rendered[:min(len(rendered), 30)])
	}
	if !strings.Contains(rendered, "Run this command?") {
		t.Fatalf("expected approval header in render; output:\n%s", rendered)
	}
}

// TestApprovalOverlay_NonViewportModeKeepsLeadingNewline verifies the
// non-viewport path still emits the separator line so the overlay doesn't
// overwrite the line the cursor was on (the composer line in normal buffer).
func TestApprovalOverlay_NonViewportModeKeepsLeadingNewline(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}
	rs := &rawSelector{}
	overlay := newApprovalOverlay(context.Background(), io.Discard, rs, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.HasPrefix(rendered, "\x1b[90m") {
		t.Fatalf("non-viewport first render should start with separator line; output: %q", rendered[:min(len(rendered), 30)])
	}
}

// The approval overlay folds its lines with the shared word wrap: a word that
// fits is never split, and a token wider than the overlay fills the columns.
func TestApprovalOverlayVisualLinesWrapAtWordBoundaries(t *testing.T) {
	lines := approvalOverlayVisualLines("hello world foo bar baz", 15)
	if want := []string{"hello world foo", "bar baz"}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	lines = approvalOverlayVisualLines("short "+strings.Repeat("x", 100), 20)
	for i, line := range lines {
		if width := displayLineWidth(line); width > 20 || (i < len(lines)-1 && width != 20) {
			t.Fatalf("line %d = %q (width %d), want every full row 20 wide", i, line, width)
		}
	}
	if !strings.HasPrefix(lines[0], "short x") {
		t.Fatalf("first line = %q, want the long token to start where it stands", lines[0])
	}
}

// TestArrowStartsOnDefaultOption_SelectWithDefault verifies that the raw selector
// (used by /model, /permissions, /skills, etc.) starts with the selection
// arrow (❯) on the supplied default option when one is provided.
func TestArrowStartsOnDefaultOption_SelectWithDefault(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	// Feed Enter immediately to accept whatever option the arrow is on.
	go func() {
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two", "three"}, "three")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	// The arrow must start on "three" (the provided default), not "one".
	if !ok || got != "three" {
		t.Fatalf("arrow must start on default option: expected (three, true), got (%q, %v)", got, ok)
	}
}

// A rich picker opens on the row it is given — the setting in force, or the
// answer given before on a page shown again — and on its first row when it
// is given none. No row says "(current)": the cursor already shows it.
func TestSelectRichOpensOnTheRowItIsGiven(t *testing.T) {
	items := []SelectItem{
		{Label: "session-A"},
		{Label: "session-B"},
		{Label: "session-C"},
	}
	for _, tc := range []struct {
		defaultIdx, want int
	}{{-1, 0}, {2, 2}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		sel := newRawSelector(r, nil)
		go func() { w.Write([]byte{'\r'}) }()
		idx, ok, err := sel.SelectRich("Select session", items, tc.defaultIdx)
		r.Close()
		w.Close()
		if err != nil || !ok || idx != tc.want {
			t.Fatalf("defaultIdx %d: picked %d (ok=%v err=%v), want %d", tc.defaultIdx, idx, ok, err, tc.want)
		}
	}
	p := &richPickerState{items: items}
	p.rebuildSelectable()
	p.cursor = 2
	if rows := strings.Join(p.panel("Select session").layout(60, 0, 0, false).lines, "\n"); strings.Contains(rows, "current") {
		t.Fatalf("a row is marked current:\n%s", stripANSI(rows))
	}
}

// TestArrowStartsOnFirstOption_SlashOverlayFilterReset verifies that when the
// slash overlay's filter changes, the SelectedIdx resets to 0 so the highlight
// is always on the first matching command.
func TestArrowStartsOnFirstOption_SlashOverlayFilterReset(t *testing.T) {
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 {
		t.Skip("registry has no visible commands")
	}

	// Simulate the user navigating down 3 options.
	o.SelectedIdx = 3
	if o.SelectedIdx >= len(o.Visible) {
		o.SelectedIdx = len(o.Visible) - 1
	}
	if o.SelectedIdx < 1 {
		t.Skip("registry too small for this test")
	}

	// Now filter - the cursor MUST reset to 0 (first match).
	o.FilterText = ""
	o.rebuildFiltered(nil)
	if o.SelectedIdx != 0 {
		t.Fatalf("after rebuildFiltered, SelectedIdx must be 0 (first option), got %d", o.SelectedIdx)
	}
}

// TestArrowStartsOnFirstOption_SelectFilterReset verifies that when the Select
// picker's filter changes (user types to filter), the cursor resets to 0 so the
// ❯ is always on the first matching option.
func TestArrowStartsOnFirstOption_SelectFilterReset(t *testing.T) {
	st := &selectState{
		options:  []string{"apple", "apricot", "banana", "cherry"},
		filtered: []int{},
		cursor:   0,
	}
	st.applyFilter()
	// Navigate cursor to index 2 (banana).
	st.cursor = 2

	// Filter by "ap" - only "apple" and "apricot" match.
	st.filter = filterField{text: "ap", cursor: 2}
	st.applyFilter()

	// Cursor must reset to 0 (first match = "apple").
	if st.cursor != 0 {
		t.Fatalf("after filter, cursor must be 0 (first match), got %d", st.cursor)
	}
	if len(st.filtered) != 2 {
		t.Fatalf("expected 2 filtered options, got %d", len(st.filtered))
	}
}

// TestArrowStartsOnFirstOption_RichPickerFilterReset verifies that SelectRich's
// filter reset behavior puts the cursor on the first matching item.
func TestArrowStartsOnFirstOption_RichPickerFilterReset(t *testing.T) {
	p := &richPickerState{
		items: []SelectItem{
			{Label: "apple"},
			{Label: "apricot"},
			{Label: "banana"},
			{Label: "cherry"},
		},
		selectable: make([]int, 0, 4),
	}
	p.rebuildSelectable()
	// Navigate cursor to 2.
	p.cursor = 2

	// Filter by "ap".
	p.filter = filterField{text: "ap", cursor: 2}
	p.rebuildSelectable()

	// Cursor must reset to 0 (first match).
	if p.cursor != 0 {
		t.Fatalf("after filter, cursor must be 0 (first match), got %d", p.cursor)
	}
	if len(p.selectable) != 2 {
		t.Fatalf("expected 2 selectable items, got %d", len(p.selectable))
	}
}
