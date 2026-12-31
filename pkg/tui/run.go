// The interactive run loop and its output helpers.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

var tuiReadInputEvents = readInputEventsAt

func Run(ctx context.Context, opts Options) error {
	if opts.Session == nil {
		return fmt.Errorf("stream terminal requires a chat session")
	}
	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	errOut := opts.Err
	if errOut == nil {
		errOut = os.Stderr
	}
	// The file the terminal is, before the writers that layer on it: what the
	// console font is settled against.
	rawOut := out
	out = newTTYNewlineWriter(out)
	errOut = newTTYNewlineWriter(errOut)
	var ttySession *rawTerminalSession
	var cancelInput context.CancelFunc
	// exitSessionID is captured by exit paths and printed after the
	// alt-screen is torn down so the hint lands on the normal screen.
	var exitSessionID string
	// sessionTouched tracks whether at least one user turn was dispatched.
	// A fresh session that was never used is not persisted in the store, so
	// offering a resume command for it would be misleading.
	var sessionTouched bool

	t := ResolveDiffTheme()
	ApplyDiffTheme(t)

	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if tty, ttyErr := newRawTerminalSession(f); ttyErr == nil && tty != nil {
			ttySession = tty
			// The font goes back last: after the terminal is handed back and
			// everything meant for the user is on the screen, so a font change
			// reflowing the buffer moves none of it.
			consoleFont := prepareConsoleFont(rawOut)
			defer consoleFont.Restore()
			_, _ = fmt.Fprint(out, enableBracketedPasteSeq+enableFocusReportingSeq+setComposerCursorColorSeq+enableMouseSeq)
			defer func() {
				shutdownTerminalInput(out, ttySession, cancelInput)
			}()
		}
	}
	if ttySession == nil {
		return fmt.Errorf("tui requires an interactive terminal")
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	// Wrap stdout/stderr in a shared syncWriter so concurrent producers
	// (renderer and transient status goroutine) never interleave bytes on the
	// terminal fd. Single mutex shared across all writers.
	outSync := newSyncWriter(out)
	var errSync io.Writer = outSync
	if errOut != out {
		errSync = newSyncWriter(errOut)
	}
	// The animated terminal window/tab title shares the synced stdout so its
	// OSC writes never interleave with renderer output. Cleared on exit so
	// the emulator falls back to its own title.
	titleAnimator := newTerminalTitleAnimator(outSync)
	defer titleAnimator.Clear()

	// Resolve and activate the initial session's model before any startup
	// chrome is drawn: the footer names the model every turn runs on, and the
	// token budget is sized by its context window, so both must read the
	// activated runner, not the pre-restore one.
	initialSessionID := strings.TrimSpace(opts.InitialSessionID)
	var initialSessionTitle string
	var resumeWarning string
	if initialSessionID != "" {
		resumedID, resumedTitle, warning, err := opts.Session.ResumeSession(ctx, initialSessionID)
		if err != nil {
			return err
		}
		if sid := strings.TrimSpace(resumedID); sid != "" {
			initialSessionID = sid
		}
		initialSessionTitle = strings.TrimSpace(resumedTitle)
		if initialSessionTitle == initialSessionID {
			initialSessionTitle = ""
		}
		resumeWarning = strings.TrimSpace(warning)
	}
	if initialSessionID == "" {
		initialSessionID = strings.TrimSpace(opts.Session.NewSessionID("cli"))
	}

	renderer := NewRenderer(outSync, errSync).WithDiffTheme(t).WithWorkingDir(strings.TrimSpace(opts.WorkingDirectory))
	state := streamState{
		sessionID:       initialSessionID,
		terminalFocused: true,
		home:            strings.TrimSpace(opts.Home),
		workspaceRoot:   strings.TrimSpace(opts.WorkspaceRoot),
		workingDir:      strings.TrimSpace(opts.WorkingDirectory),
		startupInfo: StartupInfo{
			Version:   strings.TrimSpace(opts.Version),
			Directory: startupWorkingDirectoryDisplay(opts.WorkingDirectory),
		},
		session:       opts.Session,
		titleAnimator: titleAnimator,
	}
	// The footer's two halves must read one conversation: the label resolves
	// currentSessionID(), the gauge takes the id as an argument.
	state.session.SetViewingSession(state.sessionID)
	renderer.SetComposerFooter(ComposerFooter{
		Model:           summarizeComposerModel(opts.Session),
		ReasoningEffort: summarizeComposerReasoningEffort(opts.Session),
		Directory:       startupWorkingDirectoryDisplay(opts.WorkingDirectory),
		ModelRowID:      opts.Session.CurrentModelRowID(),
	})
	renderer.SetComposerTokenStats("", measuredComposerTokenStats(opts.Session, initialSessionID))
	renderer.SetSessionOutputRate("", measuredSessionOutputRate(opts.Session, initialSessionID))
	// A resumed conversation's footer shows the memory recall counts of the
	// session it opened, read before the first paint (plan 585).
	refreshMemoryRecallFooter(renderer, opts.Session, initialSessionID)
	// features.copy_on_select is a renderer flag the session's composed
	// configuration seeds once here; later changes arrive through
	// CopyOnSelectMsg at the turn boundaries. The optional assertion keeps a
	// session type without the method (tests, embedders) on the default.
	if cf, ok := opts.Session.(interface{ CopyOnSelectEnabled() bool }); ok {
		renderer.SetCopyOnSelect(cf.CopyOnSelectEnabled())
	}
	// Seed the idle terminal title with the resumed session's title (or the
	// app name for a fresh session); turns animate it from here on.
	titleAnimator.Settle(initialSessionTitle)
	state.agentRoster = opts.Session.AgentRosterSnapshot(state.sessionID)
	if state.workingDir == "" {
		if wd, err := os.Getwd(); err == nil {
			state.workingDir = wd
		}
	}
	setMentionRoot(state.workingDir)
	go turn.Prewarm(state.workingDir)
	if planModeRequiredFromEnv() && strings.TrimSpace(state.stateRoot()) != "" && strings.TrimSpace(state.sessionID) != "" {
		if cur, _ := statepkg.Get(state.stateRoot(), state.sessionID); cur.Mode != statepkg.ModePlan {
			_, _ = statepkg.Switch(state.stateRoot(), state.sessionID, statepkg.ModePlan)
		}
	}
	syncPlanModeIndicator(renderer, &state)
	// The resumed session's model may have fallen back to the configured
	// default; say so once the startup chrome this note lives under is ready.
	if resumeWarning != "" {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "model", Content: resumeWarning, Final: true})
	}

	historyStore := newRawInputHistoryStore(opts.InputHistoryPath)
	state.inputHistoryStore = historyStore
	inputCtx, stopInput := context.WithCancel(ctx)
	cancelInput = stopInput
	events := tuiReadInputEvents(inputCtx, in, outSync, ttySession, historyStore, renderer.nowForEvent)
	readLine := func(ctx context.Context) (string, error) {
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case ev, ok := <-events:
				if !ok {
					return "", io.EOF
				}
				if ev.kind == inputEventDone {
					if ev.err != nil {
						return "", ev.err
					}
					return "", io.EOF
				}
				if ev.kind == inputEventLine {
					return ev.line, nil
				}
			}
		}
	}
	selector := NewSelector(out, readLine)
	if f, ok := in.(*os.File); ok {
		selector = NewInteractiveSelector(out, readLine, f, renderer)
	}
	// rawSel is the same selector when it owns the terminal: the held peer
	// prompt, like every other overlay, exists only where keys can be read.
	rawSel, _ := selector.(*rawSelector)
	cmds := newCommandController(opts.Session, renderer, selector, readLine, strings.TrimSpace(opts.Home))
	approvalSink := NewInteractiveApprovalSinkWithTTY(out, selector).WithRenderer(renderer).WithRecorder(opts.Session)
	if spt, ok := opts.Session.(interface{ SessionProjectType(string) string }); ok {
		approvalSink = approvalSink.WithProjectTypeOf(spt.SessionProjectType)
	}
	if notifier, ok := opts.Session.(interface{ NotifyUIMessage(any) }); ok {
		approvalSink.notify = notifier.NotifyUIMessage
	}
	cmds.openPanel = func(kind string) bool {
		if !renderer.viewportMode {
			return false
		}
		opened := false
		switch kind {
		case "status":
			opened = openStatusPanel(&state)
		case "mcp":
			opened = openMCPPanel(&state)
		case "lsp":
			opened = openLSPPanel(&state)
		case "processes":
			opened = openProcessesPanel(&state)
		case "shortcut":
			opened = openShortcutPanel(&state)
		}
		// Painted at once: a panel opened during a run has no idle-loop
		// iteration coming to draw it.
		if opened {
			drawUIPanel(renderer, &state)
		}
		return opened
	}
	// A replay replaces the screen (plan 099): /resume, /rewind and a fork all
	// draw the conversation from the store, and drawing it above what is already
	// there doubled it.
	cmds.resetScreen = func() {
		resetStreamTranscript(renderer, &state)
	}
	// A replay replaces the screen and blocks the loop while it loads and
	// redraws the conversation. A recall read that was started before it (by a
	// session switch) would race those reads while its deadline ticks; the
	// replay drops it and asks for a fresh read once it has finished drawing.
	cmds.beforeReplay = func() {
		state.abandonMemoryRecallRead()
	}
	// /peers picks a held message; its question is the idle loop's own, asked
	// here with the message the person chose. The message joins the state's
	// list first, so its settlement is reported and named the same way as one
	// the loop asked about itself.
	cmds.askHeldPeer = func(held process.HeldPeerMessage) {
		state.addHeldPeer(held)
		askHeldPeerMessage(ctx, out, rawSel, opts.Session, &state, renderer, held)
	}
	opts.Session.SetToolApprovalSink(approvalSink)

	tracker := NewTracker()

	var reducer Reducer
	reducer.WithTracker(tracker)
	// The surface holds the reducer so a session switch can drop the roster
	// rows of the conversation being left (plan 472).
	state.reducer = &reducer
	// A resumed conversation's cards are rebuilt by the replay's own reducer;
	// the live reducer takes them over, so a lifecycle event arriving after
	// the resume — the reaper settling a subagent the killed process left
	// running — settles the card on screen instead of opening an orphan.
	cmds.replayCardsTo = &reducer
	// The replayed conversation's running subagents reach this surface through
	// the replay's own tracker, which the cards handover does not carry: the
	// line that reports them is re-synced from what the replay adopted, and the
	// surface's roster is rebuilt from it, so a subagent that was still running
	// when the conversation was resumed is listed — and its view openable —
	// the way it was before. Without the roster refresh the adopted row would
	// live only in the reducer, which is not what draws the roster.
	// (/resume, /rewind and a restored session all arrive here.)
	cmds.afterReplay = func() {
		state.refreshAgentRoster(&reducer)
		state.agentWorking.sync(renderer, tracker)
		// The transcript on screen is the one the store holds (and after
		// /rewind, one whose hidden rows no longer count): read this
		// conversation's recall view again for the footer and an open overlay,
		// now that the replay no longer competes for the loop or the store.
		requestMemoryRecallRead(renderer, &state)
		// The ⚙ count is this conversation's share of the last snapshot: a
		// replay that brought another session on screen recomputes it at once
		// rather than waiting for the next start/exit (plan 654).
		renderer.SetProcessCount(sessionRunningProcessCount(state.processInfos, state.sessionID))
	}
	var turnWorkedStatus string

	// UI notifications are serialized through a queue and drained on the main
	// event loop. Producers (streaming tokens, tool events, subagent lifecycle)
	// deliver from whatever goroutine they run on; without serialization here
	// they race concurrently on the reducer (no mutex) and streamState (no
	// mutex), corrupt internal state, and can simultaneously trigger modal
	// selectors that deadlock competing for stdin.
	// Routing through the queue guarantees every notification is processed on
	// the single main-loop goroutine — the same goroutine that owns state and
	// the reducer — eliminating the data races and the selector deadlock.
	notifyQ := event.New[any]()
	notifyCh := notifyQ.Start(ctx)
	// The run loop's barrier at a turn's end: the session's dispatcher worker
	// is waited for first, so everything the finished turn notified is already
	// in the surface queue, and the queue's own idle signal is what the loop
	// then waits for before it hands the turn over (see runTurnWithDispatch).
	// A session without the flush keeps the old single poll: nothing it
	// notifies is owed to the loop.
	if flusher, ok := opts.Session.(interface {
		FlushUINotifications(context.Context)
	}); ok {
		state.flushNotifications = flusher.FlushUINotifications
		state.idleNotifications = notifyQ.Idle
	}
	// The footer's ⇄ roster is told, not polled: the rendezvous directory's own
	// watch says when a process arrived, left or rewrote its record (plan 466,
	// replacing plan 199 §3.5's clock). The walk happens off the main loop and
	// only its result is applied there.
	go watchPeerTreeCount(ctx, opts.Session, notifyQ)
	// The footer's ⚙ count is told the same way: the registry's change hook
	// says when a process started or exited, and the snapshot is read off the
	// main loop (plan 654).
	go watchProcessCount(ctx, opts.Session, notifyQ)
	// The MCP startup line, which is driven by status messages but has to keep
	// its own clock: the snapshot only changes when a server does, and a line
	// that says "0s" for the thirty seconds a server takes to answer is worse
	// than one that says nothing.
	mcpLine := &mcpStatusLine{}
	// Whether the migration card currently tracks the real import (true) or
	// the preview dry run (false): preview and run share one card, and this
	// is what titles it — the run's first checkpoint morphs the preview card
	// in place instead of opening a second one.
	migrationRunLive := false
	processUINotification := func(m any) {
		// Consume-time session filter (plan 522 B2). A message was queued for
		// the conversation that was on screen when its producer emitted it; by
		// the time the loop reads it the person may be looking at another one,
		// and a background turn's messages travel this same queue. The stamp
		// decides here, where the answer is current — the producer's own check
		// is only the fast path.
		var keep bool
		if m, keep = consumeSessionScopedUIMsg(m, state.sessionID); !keep {
			return
		}
		switch msg := m.(type) {
		case PanelCloseMsg:
			if state.panel != nil {
				closeUIPanel(renderer, &state)
				renderComposerWithState(renderer, &state)
			}
			if msg.Done != nil {
				close(msg.Done)
			}
			return
		case MCPStatusTickMsg:
			if state.panel != nil && state.panel.kind == "mcp" {
				state.panel.refreshInventory()
				drawUIPanel(renderer, &state)
			}
			return
		case LSPStatusTickMsg:
			if state.panel != nil && state.panel.kind == "lsp" {
				state.panel.refreshLSP()
				drawUIPanel(renderer, &state)
			}
			return
		case SideQuestionMsg:
			applySideQuestionOutcomeForRequest(renderer, &state, msg.RequestID, msg.Outcome)
			return
		case SideQuestionTickMsg:
			// A tick only repaints a spinner; it cannot settle or reopen anything.
			// An adopted request has no local requestID, so ticks are deliberately
			// not an ownership check (the outcome is).
			if panel := state.panel; panel != nil && panel.kind == "btw" && panel.btw != nil && panel.btw.live != nil && panel.btw.live.pending {
				drawUIPanel(renderer, &state)
			}
			return
		case MCPAuthMsg:
			if state.panel != nil {
				state.panel.applyAuth(msg)
				drawUIPanel(renderer, &state)
			}
			return
		case MCPResourcesMsg:
			if state.panel != nil {
				state.panel.applyResources(msg)
				drawUIPanel(renderer, &state)
			}
			return
		case SubagentInputReturnedMsg:
			// One execution of a subagent ended without taking everything the
			// user sent it, in a background goroutine; apply it on the main loop.
			handleSubagentInputReturnedMsg(renderer, &state, msg)
			return
		case SubagentQueueChangedMsg:
			handleSubagentQueueChangedMsg(renderer, &state, msg)
			return
		case CopyOnSelectMsg:
			// A turn boundary adopted the composed configuration; the flag
			// follows it. No repaint is needed — the flag only decides what a
			// later mouse release does.
			renderer.SetCopyOnSelect(msg.Enabled)
			return
		}
		if handlePeerWakeNotification(&state, m) {
			return
		}
		if handlePeerHoldNotification(renderer, &state, m) {
			return
		}
		if handlePeerTreeCountNotification(renderer, &state, m) {
			return
		}
		if handleProcessCountNotification(renderer, &state, m) {
			return
		}
		if handleAutoContinueNotification(renderer, &state, m) {
			return
		}
		if handlePromptSuggestionNotification(renderer, &state, m) {
			return
		}
		if handlePaidTierNotification(renderer, &state, m) {
			return
		}
		if handleMemoryRecallRead(renderer, &state, m) {
			return
		}
		if refreshMemoryRecallDuringRun(renderer, &state, m) {
			return
		}
		ev := reducer.Reduce(m)
		shouldRefreshWorking := false
		rosterChanged := false
		// A subagent's own view outlives its roster row, so the renderer is told
		// what agent it belongs to directly rather than inferring it from the
		// roster.
		if msg, ok := m.(SubagentSpawnedMsg); ok {
			noteSubagentSpawnedFacts(renderer, msg)
		}
		// The model entering or leaving Plan mode moves the footer at once,
		// not only when its turn ends.
		if nm, ok := m.(NewMessageMsg); ok && nm.Msg.ToolPhase == event.RunEventToolCompleted {
			if name := strings.TrimSpace(nm.Msg.ToolName); strings.EqualFold(name, "enter_plan_mode") || strings.EqualFold(name, "exit_plan_mode") {
				syncPlanModeIndicator(renderer, &state)
			}
		}
		switch m.(type) {
		case TokenUsageDeltaMsg:
			shouldRefreshWorking = true
		case RunEndedMsg:
			state.refreshAgentRoster(&reducer)
			// A turn is where this conversation tree's recall rows grow: what
			// the model read and what it cited are persisted by the time it
			// ends, so the footer's entry and an open recall overlay are read
			// again from here, off the loop (plan 629).
			requestMemoryRecallRead(renderer, &state)
			// The turn ended, but the conversation's background processes did
			// not: say so once, or the reader takes the ended turn for the
			// whole task being done (plan 654).
			renderTurnEndedProcessesNotice(renderer, &state)
			rosterChanged = true
		case SubagentSpawnedMsg:
			state.refreshAgentRoster(&reducer)
			// The subagents' own Working line follows their executions: a spawn
			// is one starting, and only that starts the line.
			state.agentWorking.sync(renderer, tracker)
			rosterChanged = true
		case SubagentEndedMsg:
			state.refreshAgentRoster(&reducer)
			// Completion changes lifecycle state, not navigation. Keep a user
			// who is reading this agent in its alt-screen VM; Escape/roster/card
			// navigation still returns to the primary conversation.
			state.agentWorking.sync(renderer, tracker)
			rosterChanged = true
		case SubagentPausedMsg, SubagentInputDeliveredMsg:
			// A paused execution is not working, and a delivered message resumes
			// one that was: the line is the subagents' own, so it starts and
			// stops on these two as well. Without them a subagent resumed while
			// the conversation sat idle kept no line at all, because nothing
			// else would install one between turns.
			state.agentWorking.sync(renderer, tracker)
			// The roster row says which of these it is — "paused" while the
			// execution waits for the reader — so the surface's own snapshot is
			// rebuilt from the reducer here, or the row would keep saying
			// "running" until some later lifecycle event happened to refresh it.
			state.refreshAgentRoster(&reducer)
			rosterChanged = true
		}
		// A switched result's success frames render only after the switch
		// succeeded, in the session they describe; a failed activation discards
		// them so the surface never says the user is somewhere they are not.
		holdFramesForSwitch := strings.TrimSpace(ev.SwitchSessionID) != ""
		// A transport failure killed the attempt mid-stream: withdraw its live
		// blocks, so the trailing-block walk still finds them and the retried
		// attempt's first delta starts a block of its own. A resend whose attempt
		// had finished thinking blocks withdraws those too, and one resending a
		// whole attempt (DropAttemptOutput) withdraws its finished text blocks as
		// well. Cleared withdraws too: at exhaustion it is the only notice the
		// final dead attempt ever gets, and on success it fires before the
		// retried stream's first token, when the blocks are already gone — a no-op.
		if retry, ok := m.(TransportRetryMsg); ok && !retry.turn.isWithdrawn() && renderer != nil {
			renderer.WithdrawDeadStreamBlocks(retry.AgentID, retry.DropFinishedThinking || retry.DropAttemptOutput)
		}
		if !holdFramesForSwitch {
			for _, frame := range ev.Frames {
				renderer.RenderFrame(frame)
			}
		}
		// When a run is aborted (user cancels approval, Ctrl+C, etc.) the
		// reducer's StreamResetMsg clears the assistant buffer but emits no
		// frames. Any in-flight tool frame (running / awaiting approval) is
		// now stale - finalize it so the transcript shows "Canceled" instead
		// of a perpetual "Running" block.
		if reset, ok := m.(StreamResetMsg); ok && !reset.turn.isWithdrawn() && renderer != nil {
			renderer.FinalizePendingTools()
		}
		// A subagent's execution ending is its own run ending: the tool cards
		// it left in flight in its view are stale the same way.
		if ended, ok := m.(SubagentEndedMsg); ok && renderer != nil {
			renderer.FinalizeAgentPendingTools(firstNonEmpty(strings.TrimSpace(ended.AgentID), strings.TrimSpace(ended.TaskID)))
		}
		if ev.WorkedStatus != "" {
			turnWorkedStatus = ev.WorkedStatus
			// Clear the live "Working" transient line before appending the
			// persistent "Worked for" status frame; otherwise both messages are
			// visible simultaneously at the end of a turn. Only the working
			// source is ended: an MCP startup still running keeps its line.
			renderer.FinishTransientStatus(transientSourceWorking)
			// Append to viewport history so "Worked for" persists
			// across turns and is visible in scrollback.
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: ev.WorkedStatus, Final: true})
			// The reducer reconciled session token totals in ObserveRunEndForRun
			// just before producing WorkedStatus. Refresh the composer footer's
			// in/out figures so they stay in lockstep with the "Worked for" line.
			// Without this the footer lags behind because TokenBudgetUpdatedMsg
			// (which otherwise drives footer updates) arrives *before* RunEndedMsg,
			// capturing the pre-reconciliation stream deltas instead of the final
			// authoritative provider usage.
			sess := tracker.SnapshotSession()
			renderer.RefreshComposerTokenUsage("", sess.InputTokens, sess.OutputTokens)
		}
		if ev.ComposerTokenStats != nil {
			stats := *ev.ComposerTokenStats
			if view := strings.TrimSpace(ev.ComposerTokenStatsAgent); view != "" {
				// A subagent's budget is its own; the conversation's tracker
				// counters are not this view's in/out, so they are not folded in.
				renderer.SetComposerTokenStats(view, stats)
			} else {
				snap := tracker.SnapshotSession()
				stats.InputTokens = snap.InputTokens
				stats.OutputTokens = snap.OutputTokens
				renderer.SetComposerTokenStats("", stats)
			}
		}
		if ev.SessionOutputRate != nil {
			renderer.SetSessionOutputRate(ev.SessionOutputRateAgent, *ev.SessionOutputRate)
		}
		if steerMsg, ok := m.(InputQueueChangedMsg); ok {
			if sid := strings.TrimSpace(steerMsg.SessionID); sid == "" || sid == state.sessionID {
				if ch := strings.TrimSpace(steerMsg.Channel); ch == "" || ch == "tui" {
					// Steers just delivered to the model move from the queue
					// preview into the transcript: take them off the queue's
					// delivered list and render them as user-history messages
					// so they don't silently disappear.
					deliveries, peers := state.takeDeliveredSteersForDisplay()
					renderDeliveredInputCards(renderer, peers)
					renderDeliveredSteerMessages(renderer, deliveries)
					renderComposerWithState(renderer, &state)
				}
			}
		}
		// MCP startup owns its own transient line for as long as it is running:
		// it is the reason the first frame is up before the servers are, and the
		// last thing the reader is waiting on before the model can answer.
		// Ending it is driven by the same state that installed it, so the line
		// disappears exactly when the last server settles.
		if mcpStatus, ok := m.(MCPStatusMsg); ok {
			mcpLine.apply(renderer, mcpStatus)
		}
		if shouldRefreshWorking {
			// Keep the composer footer's in/out in lockstep with the working
			// line. Both read the same per-turn token counters, but the footer
			// otherwise only refreshes on the (less frequent) budget message, so
			// it trailed the working line mid-turn. PercentLeft is preserved.
			// The working line itself needs no nudge: it is rendered from the
			// tracker on every paint.
			sess := tracker.SnapshotSession()
			renderer.RefreshComposerTokenUsage("", sess.InputTokens, sess.OutputTokens)
		}
		if rosterChanged {
			renderComposerWithState(renderer, &state)
		}
		if sid := strings.TrimSpace(ev.SwitchSessionID); sid != "" {
			switched, _, _ := switchStreamSession(ctx, &state, renderer, tracker, sid)
			if switched {
				for _, frame := range ev.Frames {
					renderer.RenderFrame(frame)
				}
			}
		}
		// A modal selection changes the settings the next turn will run under
		// (session, model, permissions, skills). Suppress queue autosend for the
		// duration so a queued follow-up cannot be drained into a turn that uses
		// settings the user is still choosing. Resume draining only after the
		// modal has been applied or dismissed.
		// These notifications are processed on the main loop, so a selection
		// raised mid-run resolves before the drain either way; the guard keeps
		// that ordering an explicit invariant instead of an incidental one.
		if ev.RequestSessionSelect || ev.RequestPicker != nil || ev.RequestPermissionMgmt || ev.RequestSkillSelect {
			state.deferQueueAutosendUntilSelectionApplied()
			// Released unconditionally: a stuck suppression would stall the queue
			// for the rest of the state.
			defer state.resumeQueueAutosend()
			if ev.RequestSessionSelect {
				if selected, ok := cmds.handleResume(context.Background(), state.sessionID); ok {
					if switched, _, _ := switchStreamSession(context.Background(), &state, renderer, tracker, selected); switched {
						cmds.printSessionResumeContext(state.sessionID)
					}
				}
			}
			if ev.RequestPicker != nil {
				// Like the skills menu below, a pick that produces work is
				// queued and drained like any other follow-up.
				if _, continueRun, sub, _ := runSlashPicker(ctx, cmds, renderer, tracker, &state, ev.RequestPicker); continueRun && len(sub.Parts) > 0 {
					state.sessionQueue().FollowUp(queueInput(sub))
				}
			}
			if ev.RequestPermissionMgmt {
				_ = cmds.handlePermissions(state.sessionID)
			}
			if ev.RequestSkillSelect {
				// This path has no direct turn to return into, so an action
				// that produces work (running a skill, handing off to the
				// workshop) is queued and drained like any other follow-up.
				if sub, ok := cmds.handleSkills(ctx); ok {
					state.sessionQueue().FollowUp(queueInput(sub))
				}
			}
		}
		if ev.QuitRequested {
			state.quitRequested = true
		}
		// Migration runs on its own goroutine and speaks through these
		// three notifications only. Preview and run share one progress
		// card above the composer — the compact card's bar, refreshed in
		// place — which the preview opens, the run's first checkpoint
		// retitles, and the done notice finally replaces with the report
		// the session already persisted (shown implies recorded).
		switch migration := m.(type) {
		case MigrationProgressMsg:
			title := migrationTitlePreviewing
			if migrationRunLive {
				title = migrationTitleMigrating
			}
			summary := migration.Stage
			if migration.Total > 0 {
				summary = fmt.Sprintf("%s %d/%d", migration.Stage, migration.Done, migration.Total)
			}
			if detail := strings.TrimSpace(migration.Detail); detail != "" {
				summary += " " + detail
			}
			renderer.RenderFrame(Frame{
				Kind: FrameMigration, StepID: migrationStepID,
				Title: title, Summary: summary, Progress: migration.Percent,
			})
		case MigrationPreviewMsg:
			planText := strings.TrimSpace(migration.Plan)
			var confirm bool
			var err error
			if overlay, ok := selector.(InfoOverlaySelector); ok {
				confirm, err = overlay.ConfirmInfo("Migration preview", planText, "import")
			} else {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "Migration preview", Content: planText, Final: true})
				confirm, _, err = selector.Confirm("Import now?", true)
			}
			switch {
			case err != nil:
				renderer.PrintError(err)
			case !confirm || migration.Run == nil:
				// Declined at the preview: the card the dry run opened
				// closes itself, in place, with the answer.
				renderer.RenderFrame(Frame{
					Kind: FrameMigration, StepID: migrationStepID, Final: true,
					Title: migrationTitleCancelled, Content: "Migration cancelled; nothing was imported.",
				})
			default:
				migrationRunLive = true
				migration.Run()
			}
		case MigrationDoneMsg:
			migrationRunLive = false
			// The report stays in the conversation, exactly as /resume
			// replays it: a modal would take it away with the next key.
			title := strings.TrimSpace(migration.Title)
			if migration.Err != nil {
				if title == "" {
					title = migrationTitleFailed
				}
				renderer.RenderFrame(Frame{
					Kind: FrameMigration, StepID: migrationStepID, Final: true,
					Title: title, Content: strings.TrimSpace(migration.Err.Error()),
				})
				return
			}
			renderer.RenderFrame(migrationLiveReportFrame(title, migration.Report))
		}
		// A language-server recommendation is a modal like the migration
		// preview: it can open mid-turn, the agent keeps working, and queued
		// input waits until the answer is applied. The install it can start
		// owns the transient line for as long as it runs.
		switch lspMsg := m.(type) {
		case LSPRecommendationMsg:
			if decider, ok := state.session.(lspRecommendationDecider); ok {
				handleLSPRecommendation(renderer, selector, &state, decider, lspMsg.Rec)
			}
		case LSPInstallProgressMsg:
			renderer.RenderTransientStatus(transientSourceLSP, "lsp: installing "+lspMsg.ServerID+" "+lspMsg.Line)
		case LSPInstallDoneMsg:
			renderer.FinishTransientStatus(transientSourceLSP)
			if lspMsg.Err != "" {
				renderer.RenderFrame(Frame{Kind: FrameError, Title: lspMsg.ServerID + " install failed", Content: lspMsg.Err, Final: true})
				return
			}
			if lspMsg.Text != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "lsp", Content: lspMsg.Text, Final: true})
			}
		}
		// A skill install runs in the background and owns one card in the
		// transcript: every checkpoint replaces it, and the finished install
		// replaces it a last time with its own result. Nothing about it
		// touches the composer, which stays live for the whole install.
		switch install := m.(type) {
		case SkillInstallProgressMsg:
			renderer.RenderFrame(Frame{
				Kind:     FrameSkillInstall,
				StepID:   strings.TrimSpace(install.ID),
				Title:    strings.TrimSpace(install.SourceRef),
				Summary:  "installing",
				Content:  strings.TrimSpace(install.Phase),
				Duration: install.Elapsed,
			})
		case SkillInstallDoneMsg:
			frame := Frame{
				Kind:     FrameSkillInstall,
				StepID:   strings.TrimSpace(install.ID),
				Title:    strings.TrimSpace(install.SourceRef),
				Summary:  strings.TrimSpace(install.Summary),
				Content:  strings.TrimSpace(install.Report),
				Duration: install.Elapsed,
				Final:    true,
			}
			if install.Err != nil {
				// The card body is the error exactly as it was reported. An
				// install fails for reasons only the underlying tool can name
				// — a private repository, a proxy, a bad reference — so the
				// surface adds nothing to it.
				frame.Summary = skillInstallFailedSummary
				frame.Content = strings.TrimSpace(install.Err.Error())
			}
			renderer.RenderFrame(frame)
		}
	}
	opts.Session.PrependUINotify(func(m any) {
		// Lossless enqueue. This is the ONLY entry point from the agent run
		// goroutines into the UI main loop. Dropping here loses control
		// messages (compact banner, footer budget refresh) that have no
		// later "next one will refresh" recovery - compaction fires once
		// per threshold crossing, so a dropped ContextCompactedMsg leaves
		// the footer stuck on the pre-compact budget forever. Push never
		// blocks on the consumer, so the agent run is not stalled.
		//
		// The message is stamped with the conversation its producer named
		// (plan 522 B2) on the way into the loop's queue: the loop checks the
		// stamp again when it consumes the message, because by then the person
		// may be looking at another conversation.
		notifyQ.Push(scopedUINotification(opts.Session, m))
	})

	// Enter the alt-screen virtual viewport for interactive terminals BEFORE
	// seeding the banner/startup info/hint and replaying any resumed
	// transcript, so all of that content lands inside the viewport (visible at
	// startup and scrollable) rather than on the normal scrollback that the
	// alt-screen hides. Non-TTY runs skip this and keep the plain append stream.
	if ttySession != nil {
		// Switch to a software-rendered caret so it keeps blinking during
		// streaming. Terminal.app/iTerm2 freeze the hardware caret solid on
		// continuous output; the software cursor bypasses that mechanism.
		// It is chosen before the viewport's first paint, which would
		// otherwise show the hardware caret for a frame.
		renderer.EnableSoftwareCursor()
		renderer.EnableViewportMode()
		defer installViewportSelectionProbe(renderer)()
		defer renderer.StartDrawerWarmer()()
		clipProbe, _ := opts.Clipboard.(ClipboardImageProbe)
		if opts.Clipboard == nil {
			clipProbe = systemClipboardImageReader{projectRoot: strings.TrimSpace(opts.WorkingDirectory)}
		}
		if clipProbe != nil {
			watchCtx, stopWatch := context.WithCancel(ctx)
			defer stopWatch()
			state.clipboardWatch = newClipboardImageWatcher(clipProbe, renderer)
			go state.clipboardWatch.run(watchCtx)
		}
		// Print resume hint AFTER DisableViewportMode exits the alt-screen
		// buffer; writing into the alt-screen is discarded when it closes.
		defer func() {
			if sessionTouched {
				printResumeHint(out, exitSessionID)
			}
		}()
		defer renderer.DisableViewportMode()
		defer func() {
			persistSurfaceBrowseState(opts.Session, renderer, state.sessionID)
		}()
		watchTerminalResize(inputCtx, renderer)
	}

	// Seed the welcome chrome into the viewport now that it owns the screen.
	// In non-viewport runs these fall back to inline writes.
	renderer.Banner(state.startupInfo)
	renderer.StartupInfo(state.startupInfo)
	renderer.StartupHint()

	if strings.TrimSpace(opts.InitialSessionID) != "" {
		cmds.printSessionResumeContext(state.sessionID)
	}

	// The TUI is drawn first, then its startup questions are asked, each after
	// the one before it: the trust decision, the folder's registration as a
	// project, the project's servers, the conversation's runtime.
	if err := startupQuestions(ctx, opts, cmds, renderer, &state, tracker); err != nil {
		return err
	}

	// After the replay, so an approval this session left unfinished is reported
	// below the history it belongs to rather than above it.
	opts.Session.StartApprovalRecovery(state.sessionID)

	// pendingWheelNonWheel holds a non-wheel event drained from the events
	// channel during mouse-wheel coalescing (see drainWheelCoalesce). It is
	// processed on the next idle-loop iteration instead of calling
	// awaitInputOrSignal again.
	var pendingNonWheel inputEvent
	var hasPendingNonWheel bool

	for {
		if state.quitRequested {
			exitSessionID = state.sessionID
			return nil
		}
		// Drain any notifications that arrived while the loop was processing
		// the previous iteration (e.g. while rendering or executing a slash
		// command). This prevents notification buildup between idle iterations.
		drainNotifications(notifyCh, processUINotification)
		// A conversation the reader came back to may still be working: its run
		// never stopped while it was off screen (plan 522 B3). The loop attaches
		// to what is already running instead of starting anything — the run has
		// its executor — so the Working line, the run's events and Esc / Ctrl+C
		// all reach it from here.
		if state.panel == nil {
			if err := adoptLiveConversationRun(ctx, sigCh, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, opts.Clipboard, cmds, &turnWorkedStatus); err != nil {
				return err
			}
		}
		// A usage limit that ended the last turn is announced now, below that
		// turn's own error, rather than above it while the turn was ending.
		state.announceAutoContinue(renderer)
		if state.panel != nil {
			state.panel.refreshInventory()
			state.panel.refreshProcesses()
			drawUIPanel(renderer, &state)
		} else {
			renderComposerWithState(renderer, &state)
		}
		// The limit has reset: the continuation runs as the next turn, the
		// way a message the reader sent would. It waits while a panel is open,
		// since the panel owns the keys a running turn would listen for.
		if state.panel == nil {
			if continuation, due := state.takeAutoContinueDue(); due {
				sessionTouched = true
				disposition, err := executeComposerSubmission(ctx, sigCh, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, continuation, opts.Clipboard, cmds, true, &turnWorkedStatus)
				if err != nil {
					return err
				}
				for {
					next, ok := nextAutomaticSubmission(&state, disposition)
					if !ok {
						break
					}
					disposition, err = executeComposerSubmission(ctx, sigCh, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, next, opts.Clipboard, cmds, true, &turnWorkedStatus)
					if err != nil {
						return err
					}
					continuation = next
				}
				postTurnCompletionNotification(outSync, disposition, state.terminalFocused, continuation)
				continue
			}
		}
		// A peer message waiting for this conversation runs the way a due
		// continuation does: the loop owns the turn, and the conversation has
		// no run, so nothing is waiting behind it. Whatever the queue held
		// behind the peer message — messages the boundary released while the
		// peer turn sat between them — runs at the peer turn's own boundary,
		// exactly as it would have after any other turn.
		if state.panel == nil {
			if prompt, due := state.takePeerDue(); due {
				sessionTouched = true
				disposition, err := executePeerTurn(ctx, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, prompt, opts.Clipboard, cmds, &turnWorkedStatus)
				if err != nil {
					return err
				}
				for {
					next, ok := nextAutomaticSubmission(&state, disposition)
					if !ok {
						break
					}
					disposition, err = executeComposerSubmission(ctx, sigCh, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, next, opts.Clipboard, cmds, true, &turnWorkedStatus)
					if err != nil {
						return err
					}
				}
				continue
			}
		}
		// A peer message the engine is holding is a question for the person,
		// and the idle loop is the only place that asks it: a turn — and so a
		// tool approval inside one — is never in flight here (plan 199 §3.3).
		// One message per pass, so a settlement or a key that arrived in
		// between is applied before the next question is put.
		if state.panel == nil && rawSel != nil {
			if held, waiting := state.nextHeldPeer(); waiting {
				askHeldPeerMessage(ctx, out, rawSel, opts.Session, &state, renderer, held)
				continue
			}
		}
		line := state.composer.Text
		// enteredLine records that this pass's text came from an Enter keypress
		// (the reader's line event), the only gesture the empty-composer ghost
		// direct-send answers; the event itself is scoped to the wait below.
		enteredLine := false
		if state.holdComposer {
			line = ""
		} else {
			state.composer.Text = ""
		}
		if strings.TrimSpace(line) == "" {
			state.resumeInputReadIfNeeded()
			var ev inputEvent
			var ok bool
			if hasPendingNonWheel {
				ev = pendingNonWheel
				hasPendingNonWheel = false
				ok = true
			} else {
				var err error
				ev, ok, err = awaitInputOrSignal(ctx, sigCh, events, notifyCh, processUINotification, state.idleWake)
				if err != nil {
					return err
				}
				if !ok {
					renderer.Newline()
					exitSessionID = state.sessionID
					return nil
				}
			}
			if ev.kind == inputEventWake {
				continue
			}
			if state.updateTerminalFocus(ev, renderer) {
				continue
			}
			if copySelectionOnHotkey(renderer, ev) {
				continue
			}
			if isMouseInputEvent(ev) && ev.kind != inputEventMouseWheel {
				state.handleMouse(renderer, ev)
				continue
			}
			if ev.kind == inputEventMouseWheel {
				// Coalesce consecutive wheel events to avoid O(n) render
				// thrashing when scrolling fast through a large state.
				// Each ViewportScrollAt triggers a full renderViewport that
				// iterates over ALL blocks; without coalescing, a burst of
				// wheel events (buffer 8) causes 8 full renders, blocking the
				// input pipeline. With coalescing, only one render runs per
				// idle-loop iteration.
				wheel := ev
				for {
					select {
					case ev2 := <-events:
						if ev2.kind == inputEventMouseWheel {
							ev2.wheelDelta += wheel.wheelDelta
							wheel = ev2
							continue
						}
						pendingNonWheel = ev2
						hasPendingNonWheel = true
					default:
					}
					break
				}
				renderer.HandleMouse(wheel)
				continue
			}
			if state.panel != nil {
				// The panel is the key target while it is open. It handles
				// navigation, tab switching, confirm and dismiss; any other
				// key is ignored, never fed to the composer underneath.
				if !handleUIPanelKey(renderer, &state, ev) {
					closeUIPanel(renderer, &state)
					renderComposerWithState(renderer, &state)
				}
				continue
			}
			if ev.kind == inputEventHotkey {
				if ev.hotkey == hotkeyOverlayUp || ev.hotkey == hotkeyOverlayDown {
					if state.handleOverlayNav(ev.hotkey, renderer) {
						renderComposerWithState(renderer, &state)
					}
					continue
				}
				if ev.hotkey == hotkeyEscapeInterrupt && state.composer.MentionOverlay != nil {
					state.composer.MentionOverlay = nil
					state.composer.MentionDismissedDraft = state.composer.DraftText
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyEscapeInterrupt && state.composer.SlashOverlay != nil {
					state.composer.SlashOverlay = nil
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyEscapeInterrupt && state.agentRosterFocused {
					state.agentRosterFocused = false
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyEscapeInterrupt && renderer.ActiveView() == "" && state.cancelAutoContinue(renderer) {
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyEscapeInterrupt && renderer.ActiveView() == "" && state.dismissPaidTierOffer(renderer) {
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyPaidTierSwitch && renderer.ActiveView() == "" && state.usePaidTierOffer(renderer) {
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.hotkey == hotkeyOverlayAccept {
					if newDraft, newCursor, ok := state.composer.AcceptSlashSelection(); ok {
						state.composer.DraftText = newDraft
						state.composer.Cursor = composerCursorClamp(newDraft, newCursor)
						state.composer.HandleDraftUpdate(newDraft, opts.Session)
						state.seedReader(newDraft, newCursor)
						renderComposerWithState(renderer, &state)
						continue
					}
					if acc, ok := state.composer.AcceptMentionSelection(); ok {
						state.applyMentionAcceptance(acc)
						renderComposerWithState(renderer, &state)
					}
					continue
				}
				if handleIdleHotkey(ctx, opts.Session, renderer, &state, opts.Clipboard, selector, ev.hotkey) {
					if state.quitRequested {
						renderer.Newline()
						exitSessionID = state.sessionID
						return nil
					}
					renderComposerWithState(renderer, &state)
					continue
				}
				continue
			} else {
				if ev.kind == inputEventDraft {
					draft, cursor := sanitizeTerminalDraft(ev.draft, ev.cursor)
					// Typing is the other way to cancel a pending continuation:
					// the reader is taking the conversation somewhere themselves.
					if strings.TrimSpace(draft) != "" {
						state.cancelAutoContinue(renderer)
						// The same gesture dismisses the next-step ghost: the
						// reader is writing their own next message, not taking
						// the offered one, and clearing back to empty must not
						// bring the offer back.
						state.dismissSuggestion()
					}
					state.releaseRosterFocusForEdit(draft, cursor)
					state.prepareHistoryDraft(ev, draft)
					state.syncPendingPastesWithDraft(draft)
					state.syncAttachmentsWithDraft(draft)
					state.composer.Cursor = composerCursorClamp(draft, cursor)
					state.composer.HandleDraftUpdate(draft, opts.Session)
					if state.holdComposer {
						state.holdComposer = false
						state.composer.Text = ""
					}
					renderComposerWithState(renderer, &state)
					continue
				}
				if ev.kind == inputEventLine {
					if acc, ok := state.composer.AcceptMentionSelection(); ok {
						state.applyMentionAcceptance(acc)
						renderComposerWithState(renderer, &state)
						continue
					}
				}
				line = ev.line
				if ev.kind == inputEventLine {
					enteredLine = true
					state.enrichSubmittedInputHistory(ev)
				}
				if ev.kind == inputEventLine && state.handleAgentRosterLineInput(opts.Session, renderer, tracker, strings.TrimSpace(line)) {
					renderComposerWithState(renderer, &state)
					continue
				}
			}
			if ev.kind == inputEventPaste {
				state.cancelAutoContinue(renderer)
				state.appendPaste(ev.paste)
				continue
			}
			if state.holdComposer && (strings.TrimSpace(state.composer.Text) != "" || len(state.composer.PendingPastes) > 0 || len(state.composer.Attachments) > 0) {
				// A prior paste merged content into state.composer.Text and set
				// holdComposer. The raw reader's line buffer only reflects the
				// chars it personally tracked (typically the typed prefix), so
				// prefer the merged composer text on submission.
				if merged := state.composer.Text; strings.TrimSpace(merged) != "" {
					line = merged
				}
				state.composer.Text = ""
				state.holdComposer = false
			}
		}
		if strings.TrimSpace(line) == "" && len(state.composer.Attachments) == 0 && len(state.composer.PendingPastes) == 0 {
			// Enter on an empty composer with a next-step ghost sends the ghost
			// directly (the decided Claude Code alignment): the offer becomes
			// this turn's text without a draft stop. Tab/Right still only fill
			// the draft. With no ghost the empty Enter stays the no-op it was.
			// A ghost naming the loop's own quit words is never direct-sent:
			// quitting takes a deliberate draft and Enter, not one keystroke
			// on an offer the reader may not have read.
			ghost := state.suggestionGhost()
			quitWord := strings.ToLower(strings.TrimSpace(ghost)) == "exit" || strings.ToLower(strings.TrimSpace(ghost)) == "quit"
			if enteredLine && ghost != "" && !quitWord {
				line = ghost
				state.suggestion = ""
			} else {
				state.resumeInputReadIfNeeded()
				renderComposerWithState(renderer, &state)
				continue
			}
		}
		if state.acceptInlineSlashEnter(opts.Session, line) {
			renderComposerWithState(renderer, &state)
			continue
		}
		// Enter on Active overlay substitutes the highlighted row from Visible
		// for the "/" or "/prefix" the user typed and dispatches that command,
		// keeping any message the prefix was typed in front of as its
		// arguments.
		if overlay := state.composer.SlashOverlay; overlay != nil && overlay.Active && !overlay.Inline &&
			len(overlay.Visible) > 0 && strings.HasPrefix(strings.TrimSpace(line), "/") {
			line = state.composer.SlashPickerSubmitLine(line)
		}
		lower := strings.ToLower(strings.TrimSpace(line))
		if lower == "exit" || lower == "quit" {
			state.resumeInputReadIfNeeded()
			exitSessionID = state.sessionID
			return nil
		}
		// A line typed in a subagent's own view belongs to that subagent: it is
		// routed to it before any conversation logic (plan 007 §3).
		if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
			subagentViewLine(ctx, sigCh, events, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, cmds, view, line)
			continue
		}
		toks := strings.Fields(line)
		// The line is now this loop's to execute, so the composer no longer
		// holds it. Take the submission it stands for, then clear and repaint
		// the composer before any handler runs. The reader does queue an empty
		// draft behind every submitted line, but that event is only processed
		// once the handler returns: a command that opens a picker or starts a
		// job would otherwise be presented behind a composer still showing the
		// text that launched it, under a slash popup that outlived its own
		// submission.
		state.resumeInputReadIfNeeded()
		state.composer.Text = line
		submission, submittable := state.submissionFromCurrentDraft()
		state.resetComposerForActiveRunDraft()
		renderComposerWithState(renderer, &state)
		if len(toks) > 0 && strings.HasPrefix(strings.TrimSpace(toks[0]), "/") {
			cmd := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(toks[0]), "/"))
			var handled, continueRun, exitRequested bool
			var slashSubmission ComposerSubmission
			if cmd == "compact" || cmd == "btw" {
				handled, continueRun, slashSubmission, exitRequested = dispatchCancelableStreamSlashCommand(
					ctx, sigCh, events, notifyCh, processUINotification,
					cmds, renderer, tracker, &state, line, submission,
				)
			} else {
				handled, continueRun, slashSubmission, exitRequested = dispatchStreamSlashCommand(ctx, cmds, renderer, tracker, &state, line, submission)
			}
			if handled {
				if exitRequested {
					exitSessionID = state.sessionID
					return nil
				}
				if continueRun {
					state.resumeInputReadIfNeeded()
					if len(slashSubmission.Parts) == 0 {
						renderComposerWithState(renderer, &state)
						continue
					}
					activeEvents := events
					sessionTouched = true
					disposition, err := executeComposerSubmission(ctx, sigCh, activeEvents, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, slashSubmission, opts.Clipboard, cmds, false, &turnWorkedStatus)
					if err != nil {
						return err
					}
					for {
						next, ok := nextAutomaticSubmission(&state, disposition)
						if !ok {
							break
						}
						disposition, err = executeComposerSubmission(ctx, sigCh, activeEvents, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, next, opts.Clipboard, cmds, true, &turnWorkedStatus)
						if err != nil {
							return err
						}
						slashSubmission = next
					}
					postTurnCompletionNotification(outSync, disposition, state.terminalFocused, slashSubmission)
					continue
				}
				state.resumeInputReadIfNeeded()
				renderComposerWithState(renderer, &state)
				continue
			}
		}
		if !submittable {
			continue
		}
		activeEvents := events
		sessionTouched = true
		disposition, err := executeComposerSubmission(ctx, sigCh, activeEvents, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, submission, opts.Clipboard, cmds, false, &turnWorkedStatus)
		if err != nil {
			return err
		}
		for {
			next, ok := nextAutomaticSubmission(&state, disposition)
			if !ok {
				break
			}
			disposition, err = executeComposerSubmission(ctx, sigCh, activeEvents, notifyCh, processUINotification, opts.Session, renderer, tracker, &state, next, opts.Clipboard, cmds, true, &turnWorkedStatus)
			if err != nil {
				return err
			}
			submission = next
		}
		postTurnCompletionNotification(outSync, disposition, state.terminalFocused, submission)
	}
}

type terminalInputShutdown interface {
	FlushInput() error
	Restore() error
}

// shutdownTerminalInput stops terminal-generated input before restoring the
// shell's termios state. A long blocking operation can leave SGR mouse reports
// queued behind the reader's event buffer; if those bytes survive teardown,
// the shell displays tails such as "64;52;32M" as apparent garbage.
func shutdownTerminalInput(out io.Writer, tty terminalInputShutdown, cancelInput context.CancelFunc) {
	if cancelInput != nil {
		cancelInput()
	}
	if out != nil {
		_, _ = fmt.Fprint(out, "\x1b[0m\x1b[?25h"+disableMouseSeq+disableFocusReportingSeq+disableBracketedPasteSeq+resetComposerCursorColorSeq)
	}
	if tty == nil {
		return
	}
	// Disable reports first so no new mouse/focus bytes can arrive between the
	// flush and Restore handing stdin back to the shell.
	_ = tty.FlushInput()
	_ = tty.Restore()
}

func planModeRequiredFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("FOREBRAIN_PLAN_MODE_REQUIRED")))
	switch v {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func startupWorkingDirectoryDisplay(workingDir string) string {
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		if cwd, err := os.Getwd(); err == nil {
			dir = cwd
		}
	}
	if dir == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Clean(dir)
	}
	return abbreviateHomePath(dir, home)
}

func summarizeComposerModel(session Session) string {
	if session == nil {
		return ""
	}
	if current := strings.TrimSpace(session.CurrentModelOption()); current != "" {
		return current
	}
	summary := strings.ReplaceAll(strings.TrimSpace(session.ModelSummaryString()), "\r", "")
	if summary == "" {
		return ""
	}
	var provider string
	var model string
	lines := strings.Split(summary, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "provider="); ok {
			provider = strings.TrimSpace(after)
			continue
		}
		if after, ok := strings.CutPrefix(line, "model="); ok {
			model = strings.TrimSpace(after)
			continue
		}
	}
	if provider != "" && model != "" {
		return provider + "/" + model
	}
	if model != "" {
		return model
	}
	return strings.Join(strings.Fields(summary), " ")
}

// noteSubagentSpawnedFacts records what one spawn announced about a subagent —
// the kind of agent it is and the model that execution runs on — so that
// subagent's view can be titled and its footer can name the model. Both faces
// that draw that view feed it from the same notification: the live loop as the
// spawn arrives, and the replay as it rebuilds a resumed conversation, since a
// resumed view is opened long after the spawn the store remembers and the
// roster row beside it is dropped the moment the subagent finishes.
func noteSubagentSpawnedFacts(renderer *Renderer, msg SubagentSpawnedMsg) {
	if renderer == nil {
		return
	}
	renderer.NoteSubagentSpawned(msg.AgentID, msg.AgentType, ComposerFooter{
		Model:           subagentModelFooterLabel(msg.ModelProvider, msg.Model, msg.CatalogProvider),
		ReasoningEffort: strings.TrimSpace(msg.ReasoningEffort),
	})
}

// subagentModelFooterLabel names the model one spawned execution runs on the
// way the composer footer does: the vendor listing's display name when it
// carries one (qodercn/gfmodel -> qodercn/GLM-5.3-Flash), the wire id otherwise,
// with the spacing a display string may carry normalized away. Empty when the
// spawn named no model — a view the spawn said nothing about names nothing
// rather than borrowing the conversation's.
func subagentModelFooterLabel(provider, model, catalogProvider string) string {
	provider = strings.TrimSpace(provider)
	model = strings.ReplaceAll(strings.TrimSpace(model), " / ", "/")
	if model == "" {
		return ""
	}
	return llm.FormatRowModelDisplay(provider, model, catalogProvider)
}

func summarizeComposerReasoningEffort(session Session) string {
	if session == nil {
		return ""
	}
	return strings.TrimSpace(session.CurrentModelReasoningEffort())
}

// measuredComposerTokenStats is the footer's budget for the conversation as the
// store measures it: the whole prompt of its last API response, the count every
// gauge (this footer, /status, /context, the web) is computed from. A context
// that has measured nothing yet — a new conversation, or one just cleared —
// reads as the full window, so a fresh screen still opens on "100%". A read
// that failed measured nothing: whether that keeps the figure already on
// screen or clears it is the caller's call, because only the caller knows
// which conversation the on-screen figure belongs to.
func measuredComposerTokenStats(session Session, sessionID string) ComposerTokenStats {
	if session == nil {
		return ComposerTokenStats{}
	}
	usage, ok := session.SurfaceContextOccupancy(sessionID)
	if !ok {
		return ComposerTokenStats{}
	}
	return session.SurfaceComposerTokenStats(sessionID, usage)
}

// measuredSessionOutputRate reads the engine's output-rate projection for the
// conversation as the store holds it. Zero when there is no reading or the
// read fails: callers write it unconditionally so a failed read clears the
// previous conversation's rate rather than leaving it on screen. Uses an
// optional interface so test and embedder sessions without the method stay
// valid.
func measuredSessionOutputRate(session Session, sessionID string) float64 {
	if session == nil {
		return 0
	}
	reader, ok := session.(interface {
		SurfaceSessionOutputRate(string) (float64, bool)
	})
	if !ok {
		return 0
	}
	rate, ok := reader.SurfaceSessionOutputRate(sessionID)
	if !ok || !(rate > 0) {
		return 0
	}
	return rate
}

func abbreviateHomePath(path string, home string) string {
	path = filepath.Clean(strings.TrimSpace(path))
	home = filepath.Clean(strings.TrimSpace(home))
	if path == "" || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	sepHome := home + string(os.PathSeparator)
	if strings.HasPrefix(path, sepHome) {
		// The tilde form is a prompt-style abbreviation, drawn the same way on
		// every platform: forward slashes, so a Windows path reads
		// ~/workspace/forebrain rather than ~\workspace\forebrain.
		return "~/" + filepath.ToSlash(strings.TrimPrefix(path, sepHome))
	}
	return path
}

// batchViewerSlashGate answers a slash line typed in a batch project's terminal
// (plan 152) before any handler sees it. handled says the viewer itself
// answered; fallsThrough says the line is /continue, which is a turn rather than
// a panel and belongs to the submission path, where the engine admits it.
func batchViewerSlashGate(renderer *Renderer, state *streamState, cmd string) (handled, fallsThrough bool) {
	if state == nil || !state.batchReadOnlySession() {
		return false, false
	}
	if cmd == "continue" {
		return false, true
	}
	if batchViewerCommands[cmd] {
		return false, false
	}
	if renderer != nil {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "batch", Content: batchReadOnlyNotice, Final: true})
	}
	return true, false
}

// draft is the composer submission the command was submitted from: the turn
// the command expands into is that draft's turn, so its images ride along, and
// the line's folded pastes are expanded before the command reads its arguments.
// runBusySource is the optional half of Session that answers whether one
// conversation is busy: its own run is running or parked on an approval
// gate, or it has a user shell going. The terminal asks the same question
// the engine asks for its during-run gate, so the two refuse the same
// commands for the same reason (plan 469).
type runBusySource interface {
	tuiRunBusyFor(sessionID string) bool
}

// conversationBusy reports whether the conversation on screen is busy.
func conversationBusy(session Session, sessionID string) bool {
	if session == nil {
		return false
	}
	src, ok := session.(runBusySource)
	if !ok {
		return false
	}
	return src.tuiRunBusyFor(sessionID)
}

// refuseDuringRun answers a command the engine would refuse while a task is
// running. The sentence and the table behind it are the engine's: turn.Find
// carries the engine's own judgment of the same command list, so the
// terminal and the engine refuse the same commands for the same reason
// (plan 469).
func refuseDuringRun(renderer *Renderer, cmd string, busy bool) bool {
	if !busy {
		return false
	}
	known, ok := turn.Find(cmd)
	if !ok || known.AvailableDuringRun {
		return false
	}
	if renderer != nil {
		renderer.RenderFrame(Frame{
			Kind:    FrameSystem,
			Title:   cmd,
			Content: fmt.Sprintf("/%s is unavailable while a task is running.", known.Name),
			Final:   true,
		})
	}
	return true
}

// dispatchStreamSlashCommand runs one slash line the terminal received.
func dispatchStreamSlashCommand(ctx context.Context, cmds *commandController, renderer *Renderer, tracker *Tracker, state *streamState, line string, draft ComposerSubmission) (handled bool, continueRun bool, submission ComposerSubmission, exitRequested bool) {
	if cmds == nil || state == nil {
		return false, false, ComposerSubmission{}, false
	}
	// /plan and a session change can move the conversation's mode.
	defer syncPlanModeIndicator(renderer, state)
	display := strings.TrimSpace(line)
	if display == "" || !strings.HasPrefix(display, "/") {
		return false, false, ComposerSubmission{}, false
	}
	line = slashCommandLine(display, draft.PendingPastes)
	toks := strings.Fields(line)
	cmd := ""
	if len(toks) > 0 {
		cmd = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(toks[0]), "/"))
	}
	// A batch project's terminal is a viewer (plan 152): of every command it
	// knows, only the whitelisted ones act here — everything else, builtin or
	// skill alike, is answered with the same sentence. /continue falls through
	// instead: it is a turn, not a panel, and the submission path is what admits
	// and starts it.
	if handled, fallsThrough := batchViewerSlashGate(renderer, state, cmd); handled || fallsThrough {
		return handled, false, ComposerSubmission{}, false
	}
	args := []string{}
	if len(toks) > 1 {
		args = toks[1:]
	}
	// The terminal drives some commands itself, before the engine is
	// consulted. Those commands are held to the engine's during-run gate, so
	// the terminal and the engine refuse the same commands for the same
	// reason (plan 469).
	busy := conversationBusy(cmds.session, state.sessionID)
	// A command that takes no inline arguments refuses them with the same
	// sentence on every surface, before any picker or panel opens.
	if reply, refuse := turn.InlineArgsRefusal(cmd, args); refuse {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: cmd, Content: reply, Final: true})
		return true, false, ComposerSubmission{}, false
	}
	switch cmd {
	case "":
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "commands", Content: turn.CommandCatalog(turn.SurfaceTUI, turn.DiscoveryOptions{}), Final: true})
		return true, false, ComposerSubmission{}, false
	case "resume":
		if selected, ok := cmds.handleResume(ctx, state.sessionID); ok {
			if switched, _, _ := switchStreamSession(ctx, state, renderer, tracker, selected); switched {
				cmds.printSessionResumeContext(state.sessionID)
			}
		}
		return true, false, ComposerSubmission{}, false
	case "permissions":
		// Bare /permissions is the preset picker; its one inline form,
		// explain <tool>, is answered as a report. With no sandbox there is no
		// preset to pick and nothing to explain, and the command is not in the
		// table either — this line falls through to the unknown-command answer
		// every other missing command gets (plan 215 §3.4).
		if !safety.SandboxAvailable() {
			break
		}
		if len(args) > 0 {
			_ = cmds.handlePermissionsReport(state.sessionID, args)
			return true, false, ComposerSubmission{}, false
		}
		_ = cmds.handlePermissions(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "skills":
		if sub, ok := cmds.handleSkills(ctx); ok {
			state.resetComposerForActiveRunDraft()
			return true, true, sub, false
		}
		return true, false, ComposerSubmission{}, false
	case "btw":
		// /btw is the terminal's side-question panel (plan 541): asked beside
		// the conversation and answered in the composer area, never sent to
		// the model — while a turn runs too, since an active run's slash line
		// goes through this dispatcher. With no panel to open (no viewport, a
		// session without the panel, or a modal owning the input) the line
		// falls through to the engine's text answer (plan 540).
		if opened, reply := openBtwPanelFromSlash(ctx, renderer, state, line, toks); opened || reply != "" {
			if reply != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: cmd, Content: reply, Final: true})
			}
			return true, false, ComposerSubmission{}, false
		}
	case "connect":
		_ = cmds.handleConnect(ctx, state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "sandbox":
		_ = cmds.handleSandbox(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "shortcut":
		_ = cmds.handleShortcut()
		return true, false, ComposerSubmission{}, false
	case "memories":
		if refuseDuringRun(renderer, cmd, busy) {
			return true, false, ComposerSubmission{}, false
		}
		_ = cmds.handleMemories(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "config":
		_ = cmds.handleConfig(ctx, args)
		return true, false, ComposerSubmission{}, false
	case "status":
		_ = cmds.handleStatus(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "project":
		_ = cmds.handleProject(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "mcp":
		_ = cmds.handleMCP(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "lsp":
		_ = cmds.handleLSP(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "processes":
		_ = cmds.handleProcesses(state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "peers":
		_ = cmds.handlePeers(ctx, state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "exit":
		// Exiting ends this process and every conversation it runs, the
		// background ones included, so a background conversation still
		// working is named before the app closes. The command's own
		// during-run gate stays the engine's: a run in this conversation
		// cannot be exited from, and the engine says so (plan 469).
		if !busy && !cmds.confirmExitWithBackgroundConversations(ctx, state.sessionID) {
			return true, false, ComposerSubmission{}, false
		}
	case "migrate":
		if refuseDuringRun(renderer, cmd, busy) {
			return true, false, ComposerSubmission{}, false
		}
		_ = cmds.handleMigrate(ctx, state.sessionID)
		return true, false, ComposerSubmission{}, false
	case "rewind":
		// /rewind's picker flow runs here, before the runtime dispatch: the
		// anchor message it restores goes back into the composer, and the
		// conversation is replayed from the store without the rewound part.
		if refuseDuringRun(renderer, cmd, busy) {
			return true, false, ComposerSubmission{}, false
		}
		anchor, applied := cmds.handleRewind(ctx, state.sessionID)
		if applied && strings.TrimSpace(anchor) != "" {
			state.composer.HandleDraftUpdate(anchor, cmds.session)
			renderComposerWithState(renderer, state)
		}
		return true, false, ComposerSubmission{}, false
	case "rename":
		// Bare /rename asks for the name in place, saying what the
		// conversation is called now, instead of answering with its usage.
		if len(args) == 0 && cmds.selector != nil {
			label := "Rename conversation type the new name"
			if current := lookupSessionTitle(ctx, cmds.session, state.sessionID); current != "" && current != state.sessionID {
				label = "Rename “" + current + "” type the new name"
			}
			name, ok, err := cmds.selector.Input(label, "")
			if err != nil {
				renderer.PrintError(err)
				return true, false, ComposerSubmission{}, false
			}
			if !ok || strings.TrimSpace(name) == "" {
				return true, false, ComposerSubmission{}, false
			}
			line = "/rename " + strings.TrimSpace(name)
		}
	}
	outcome, ok := cmds.session.ExecuteSurfaceSlash(ctx, state.sessionID, line)
	// Inject-prompt commands (/init, /plan <desc>, /goal <objective>) report
	// Handled:false with ShouldContinueRun:true — the built prompt is fed to
	// the model rather than answered inline. Gate on both so they are not
	// mistaken for unhandled input and sent to the LLM verbatim (mirrors the
	// gateway path, which checks ShouldContinueRun before Handled).
	if !ok || (!outcome.Handled && !outcome.ShouldContinueRun) {
		if _, known := turn.Find(cmd); !known {
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "commands", Content: turn.UnknownCommandReply(turn.SurfaceTUI, cmd, turn.DiscoveryOptions{}), Final: true})
			return true, false, ComposerSubmission{}, false
		}
		return false, false, ComposerSubmission{}, false
	}
	return applySlashOutcome(ctx, cmds, renderer, tracker, state, cmd, display, draft, outcome)
}

// slashCommandLine is the line a slash command runs on: the composer's line
// with every folded paste expanded to the text it stands for, as a plain
// message's turn expands it (composerSubmission). The placeholder is only the
// composer's chip, so a command that read its arguments from it — a skill's
// request, a /goal objective — handed the model "[Pasted Content N chars]".
func slashCommandLine(line string, pastes []PendingPaste) string {
	return strings.TrimSpace(expandComposerText(strings.TrimSpace(line), pastes))
}

// dispatchCancelableStreamSlashCommand keeps the TUI event loop alive while a
// blocking slash handler runs. Manual compaction can spend a long time reading
// a large transcript and waiting on the provider; executing it inline makes the
// viewport, input, and Ctrl+C handling appear frozen for that entire lifetime.
//
// Only the blocking slash (/compact, or /btw before plan 541) uses this path.
// Other slash commands are either immediate or own a modal selector and
// therefore must remain on the main UI goroutine. The slash handler receives
// opCtx, so Ctrl+C/Esc cancels the actual provider/database operation instead
// of merely queuing input for later.
func dispatchCancelableStreamSlashCommand(
	ctx context.Context,
	sigCh <-chan os.Signal,
	events <-chan inputEvent,
	notifyCh <-chan any,
	processNotify func(any),
	cmds *commandController,
	renderer *Renderer,
	tracker *Tracker,
	state *streamState,
	line string,
	draft ComposerSubmission,
) (handled bool, continueRun bool, submission ComposerSubmission, exitRequested bool) {
	if cmds == nil || cmds.session == nil || state == nil {
		return false, false, ComposerSubmission{}, false
	}
	display := strings.TrimSpace(line)
	line = slashCommandLine(display, draft.PendingPastes)
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false, false, ComposerSubmission{}, false
	}
	cmd := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if cmd != "compact" && cmd != "btw" {
		return false, false, ComposerSubmission{}, false
	}
	// /compact and the plan-540 text fallback for /btw run on this dispatcher,
	// so the viewer's gate is asked here too rather than only in the shared one.
	if handled, fallsThrough := batchViewerSlashGate(renderer, state, cmd); handled || fallsThrough {
		return handled, false, ComposerSubmission{}, false
	}
	if cmd == "btw" {
		// Plan 541 is panel-first on both the idle and active-run entries. If
		// no panel can open, keep plan 540's responsive text fallback below.
		if opened, reply := openBtwPanelFromSlash(ctx, renderer, state, line, fields); opened || reply != "" {
			if reply != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: cmd, Content: reply, Final: true})
			}
			return true, false, ComposerSubmission{}, false
		}
	}

	state.blockingSlashDepth++
	defer func() { state.blockingSlashDepth-- }()
	opCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type slashResult struct {
		outcome SlashOutcome
		ok      bool
	}
	resultCh := make(chan slashResult, 1)
	sessionID := state.sessionID
	go func() {
		outcome, ok := cmds.session.ExecuteSurfaceSlash(opCtx, sessionID, line)
		resultCh <- slashResult{outcome: outcome, ok: ok}
	}()

	ctxDone := ctx.Done()
	cancelRequested := false
	// The compaction's own card reports the cancellation when it lands, so
	// nothing is printed here.
	requestCancel := func() {
		if cancelRequested {
			return
		}
		cancelRequested = true
		cancel()
	}

	for {
		select {
		case result := <-resultCh:
			// The compact handler emits its completed/failed notification before
			// returning. Drain anything already forwarded so the running card is
			// replaced promptly; a notification still in the session dispatcher is
			// picked up by the normal idle loop on the next iteration.
			drainNotifications(notifyCh, processNotify)
			if !result.ok || (!result.outcome.Handled && !result.outcome.ShouldContinueRun) {
				return false, false, ComposerSubmission{}, false
			}
			return applySlashOutcome(ctx, cmds, renderer, tracker, state, cmd, display, draft, result.outcome)
		case <-ctxDone:
			// Keep waiting for the handler's synchronous cleanup/persistence
			// barrier, but do not spin on an already-closed context channel.
			ctxDone = nil
			requestCancel()
		case <-sigCh:
			requestCancel()
		case m, ok := <-notifyCh:
			if !ok {
				notifyCh = nil
				continue
			}
			if processNotify != nil {
				processNotify(m)
			}
		case ev, ok := <-events:
			if !ok || ev.kind == inputEventDone {
				events = nil
				requestCancel()
				continue
			}
			if handleBlockingSlashInput(cmds.session, renderer, state, ev) {
				requestCancel()
			}
		}
	}
}

// handleBlockingSlashInput processes the input that must stay responsive while
// the blocking slash (/compact, or /btw before plan 541) is in flight. It
// deliberately does not dispatch another command or turn concurrently with it;
// submitted text is retained in the composer and handled by the normal loop
// immediately after the blocking slash finishes.
// The return value requests cancellation of the blocking operation.
func handleBlockingSlashInput(session Session, renderer *Renderer, state *streamState, ev inputEvent) bool {
	if state == nil {
		return false
	}
	if state.updateTerminalFocus(ev, renderer) {
		return false
	}
	if copySelectionOnHotkey(renderer, ev) {
		return false
	}
	switch ev.kind {
	case inputEventMouseClick, inputEventMousePress, inputEventMouseDrag,
		inputEventMouseRelease, inputEventMouseMove, inputEventMouseWheel:
		state.handleMouse(renderer, ev)
	case inputEventDraft:
		draft, cursor := sanitizeTerminalDraft(ev.draft, ev.cursor)
		state.releaseRosterFocusForEdit(draft, cursor)
		state.prepareHistoryDraft(ev, draft)
		state.syncPendingPastesWithDraft(draft)
		state.syncAttachmentsWithDraft(draft)
		state.composer.Cursor = composerCursorClamp(draft, cursor)
		state.composer.HandleDraftUpdate(draft, session)
		state.composer.Text = ""
		renderComposerWithState(renderer, state)
	case inputEventPaste:
		state.appendPaste(ev.paste)
		renderComposerWithState(renderer, state)
	case inputEventLine:
		if strings.TrimSpace(ev.line) == "" {
			return false
		}
		state.enrichSubmittedInputHistory(ev)
		state.composer.Text = ev.line
		state.composer.DraftText = ev.line
		state.composer.Cursor = len([]rune(ev.line))
		state.composer.HandleDraftUpdate(ev.line, session)
		renderComposerWithState(renderer, state)
	case inputEventHotkey:
		// The drawer is the lowest-priority surface on screen, so a key the
		// menus above did not want closes it rather than cancelling the
		// blocking operation: closing the drawer is not an interrupt.
		if ev.hotkey == hotkeyEscapeInterrupt && closePlanDrawerOnEsc(renderer) {
			return false
		}
		switch ev.hotkey {
		case hotkeyInterrupt, hotkeyEscapeInterrupt:
			return true
		case hotkeyClearInput:
			state.clearComposer()
			renderComposerWithState(renderer, state)
		case hotkeyJumpToBottom:
			renderer.ViewportJumpToBottom()
		case hotkeyAnchorPrev:
			renderer.ViewportStepAnchor(-1)
		case hotkeyAnchorNext:
			renderer.ViewportStepAnchor(1)
		case hotkeyOpenAnchors:
			openAnchorsPanel(renderer, state)
		case hotkeyRedraw:
			renderer.ForceRepaint()
		}
	}
	return false
}

// errWithdrawNotDurable is what the user is told when Esc took the message out
// of the conversation but the store would not take it out of saved history. It
// says what is and is not true in one sentence and carries no transport detail:
// the store's own error text goes to the log instead.
var errWithdrawNotDurable = errors.New("the message was removed from this conversation but not from its saved history, so it may come back on resume; your draft is safe")

// foregroundTurn arbitrates Esc against the producer's first output, not the
// asynchronous UI queue. Its identity survives queued notifications and is never
// rebound to whichever run happens to be active when those notifications arrive.
type foregroundTurn struct {
	mu        sync.Mutex
	responded bool
	withdrawn bool
	finished  bool
	cancel    context.CancelFunc
	// adopted marks a turn that is not a submission of this loop: the loop
	// attached itself to a run already going for the conversation it just
	// switched back to (plan 522 B3). There is no message to withdraw, so Esc
	// does not withdraw one — it cancels the run the way Ctrl+C does.
	adopted bool

	// The remaining fields are owned exclusively by the UI loop.
	submission ComposerSubmission
	restored   bool
	stopStatus func()
}

type foregroundTurnKey struct{}

func foregroundTurnFrom(ctx context.Context) *foregroundTurn {
	t, _ := ctx.Value(foregroundTurnKey{}).(*foregroundTurn)
	return t
}

func (t *foregroundTurn) acknowledgeResponse() bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.withdrawn {
		return false
	}
	t.responded = true
	return true
}

func (t *foregroundTurn) withdraw() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.adopted {
		// An adopted turn withdrew nothing: the message it watches was sent
		// before the reader switched back, and Esc here means stop the run.
		return false
	}
	if t.withdrawn {
		return true
	}
	if t.responded || t.finished {
		return false
	}
	t.withdrawn = true
	if t.cancel != nil {
		t.cancel()
	}
	return true
}

func (t *foregroundTurn) isWithdrawn() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.withdrawn
}

// lspRecommendationDecider is the session slice of the recommendation
// modal: the answer goes back through the control plane, and the line it
// returns is the transcript's record of what was decided.
type lspRecommendationDecider interface {
	DecideLSPRecommendation(event.LSPRecommendation, event.LSPRecommendationChoice) (string, error)
}

// handleLSPRecommendation asks the recommendation's modal question and
// applies the answer. Like the migration preview, the modal can open while
// a turn runs: the agent keeps working, and queued input waits until the
// answer is applied. The result line goes to the transcript only — it never
// reaches the model's context.
func handleLSPRecommendation(renderer *Renderer, selector Selector, state *streamState, decider lspRecommendationDecider, rec event.LSPRecommendation) {
	state.deferQueueAutosendUntilSelectionApplied()
	defer state.resumeQueueAutosend()
	label := "LSP recommendation\nA language server gives the agent diagnostics after its edits and lets it find definitions and references by symbol. Enable this language server?"
	found := ""
	if rec.Mode == "install" {
		found = "Not installed. Install with: " + rec.InstallCommand
	} else {
		found = tildePath(rec.BinaryPath)
		if rec.Version != "" {
			found += " (" + rec.Version + ")"
		}
	}
	facts := []turn.StatusFact{
		{Label: "Server", Value: rec.DisplayName + " (" + strings.Join(rec.Languages, ", ") + ")"},
		{Label: "Found", Value: found},
		{Label: "Triggered by", Value: rec.TriggerExtension + " files"},
		{Label: "Runs", Value: "in this trusted project, on this machine"},
	}
	primaryAction, primaryChoice := "Yes, enable", event.LSPChoiceEnable
	defaultIdx := 0
	if rec.Mode == "install" {
		// Running an install command must not be one keypress away.
		primaryAction, primaryChoice = "Yes, install and enable", event.LSPChoiceInstall
		defaultIdx = 1
	}
	actions := []string{primaryAction, "No, not now", "Never for " + rec.ServerID, "Disable all LSP recommendations"}
	idx, confirmed, err := selector.Review(label, facts, actions, defaultIdx)
	choice := event.LSPChoiceNotNow
	switch {
	case err != nil:
		renderer.PrintError(err)
	case confirmed:
		switch idx {
		case 0:
			choice = primaryChoice
		case 2:
			choice = event.LSPChoiceNever
		case 3:
			choice = event.LSPChoiceDisableAll
		}
	}
	text, decideErr := decider.DecideLSPRecommendation(rec, choice)
	if decideErr != nil {
		renderer.PrintError(decideErr)
		return
	}
	if text != "" {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "lsp", Content: text, Final: true})
	}
}

// tildePath shortens the user's own home-directory prefix to ~, the way a
// prompt shows a path that lives there. The shortened form always reads with
// forward slashes, on every platform, like a prompt's ~ spelling.
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || p == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~/" + filepath.ToSlash(p[len(home)+len(string(filepath.Separator)):])
	}
	return p
}

// finish closes the withdrawal window before ordinary outcome persistence. If
// Esc won, the dispatcher must instead complete exact-row withdrawal cleanup.
func (t *foregroundTurn) finish() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished = true
	return t.withdrawn
}

type streamState struct {
	activeForeground *foregroundTurn
	sessionID        string
	session          Session
	composer         ComposerState
	// autoContinue is the continuation the engine armed after a usage limit,
	// per view ("" the conversation's, a roster key a subagent's), while it
	// waits; autoContinueDue is the conversation's own once its wait ended,
	// until the idle loop submits it. A subagent's due continuation is
	// delivered when its notice arrives, so it has no separate due slot.
	autoContinue    map[string]*autoContinueView
	autoContinueDue *ComposerSubmission
	// paidTier is the offer a spent free tier put in front of the reader (a
	// model row the product also sells as a paid twin), until they answer it.
	// It belongs to the conversation's own view: the allowance is the
	// conversation's, not a subagent's.
	paidTier *paidTierView
	// suggestion is the engine's next-step offer for the idle composer, drawn
	// as dim ghost text while the draft is empty. suggestionDismissed records
	// the reader typing over it (clearing the draft back to empty does not
	// restore it). The unused-offer backoff throttles generation in the engine
	// and is never mirrored here: a throttled offer is simply quieter.
	suggestion          string
	suggestionDismissed bool
	// peerDue are the peer messages waiting for a turn of this conversation,
	// oldest first: the engine wakes the surface once per accepted message, and
	// each is a turn of its own, so the idle loop runs them the way it runs a
	// due continuation — one per pass, in the order the senders were answered.
	peerDue []process.PeerPrompt
	// peerTree is the roster the last change delivered: the other agents in
	// this conversation's directory tree — what the footer's ⇄ counts and what
	// the panel it opens lists, so the two cannot disagree (plan 466).
	peerTree []tool.WorkTreePeer
	// processInfos is the engine's last process snapshot: every running
	// background process of this harness process. The footer's ⚙ counts this
	// conversation's share of it; the /processes panel lists all of it (plan 654).
	processInfos []tool.ProcessInfo
	// panel is the interactive slash panel (/status, /mcp) owned by this
	// loop. It is composer state, not a modal: keys arrive through the same
	// event stream, notifications keep flowing, and the transcript keeps
	// streaming above it.
	panel *uiPanel
	// blockingSlashDepth is non-zero while /compact or a /btw text fallback
	// owns the alternate input loop. An outcome arriving there must not open a
	// panel whose keys that loop does not route (plan 541).
	blockingSlashDepth int
	// heldPeers are the peer messages the engine is holding for this
	// conversation's person, oldest first. The idle loop asks about them one
	// at a time (askHeldPeerMessage) — never while a turn, and so never while
	// a tool approval, owns the keys.
	heldPeers []process.HeldPeerMessage
	// heldMarks is what the loop remembers about a held message beyond the
	// message itself, by message id.
	heldMarks map[string]heldPeerMark
	// terminalFocused follows CSI I / CSI O focus reports. It starts true so
	// terminals without focus-reporting support do not produce noisy bells.
	terminalFocused bool
	// clipboardWatch follows the same focus reports: it probes the clipboard
	// for the paste hint only while the terminal has focus. Nil when no
	// watcher runs (non-TTY sessions, tests).
	clipboardWatch                 *clipboardImageWatcher
	restoredQueuedSubmission       ComposerSubmission
	restoredQueuedSubmissionActive bool
	// composerView is the view the composer currently belongs to: "" for the
	// conversation's own, a roster key for a subagent's. viewDrafts keeps the
	// other views' in-progress composers so switching views never loses what
	// was typed (plan 007 §2). syncComposerToView is the only writer.
	composerView            string
	viewDrafts              map[string]composerDraft
	inputHistoryStore       rawInputHistoryStore
	historyDraftAttachments []InputAttachment
	historyDraftPastes      []PendingPaste
	quitRequested           bool
	resumeRawRead           func()
	nextPasteID             int
	holdComposer            bool
	home                    string
	workspaceRoot           string
	workingDir              string
	startupInfo             StartupInfo
	// titleAnimator drives the animated terminal window/tab title while a
	// turn is in flight; nil in tests that construct streamState directly.
	titleAnimator       *terminalTitleAnimator
	activeRunCtrlCArmed bool
	// activeRunCtrlCExitArmed is set once a Ctrl+C has asked the run to
	// cancel: a further Ctrl+C has nothing left to interrupt and goes to the
	// exit confirmation (confirmCtrlCExit).
	activeRunCtrlCExitArmed      bool
	activeRunCtrlCCancelNoReplay bool
	// ctrlCExitAt is when a Ctrl+C with nothing to interrupt or clear last
	// asked for the second press that exits; zero when none is pending.
	ctrlCExitAt             time.Time
	agentControlPrefixArmed bool
	// reducer is the live reducer the roster's subagent rows come from. It
	// is the loop's own reducer, held here so a session switch can drop the
	// rows of the conversation being left: those rows belong to the
	// conversation the reader just walked away from, and the event that would
	// have removed them is filtered out by the conversation now on screen.
	reducer *Reducer
	// agentRoster is what the surface paints: the conversation's own rows
	// (the primary agent, the subagents it can still open) merged with the
	// reducer's live subagent rows.
	agentRoster AgentRosterSnapshot
	// agentWorking is the subagents' own live Working line: started while any
	// of them runs, stopped with the last one, whatever the conversation's turn
	// is doing.
	agentWorking agentWorkingLine
	// agentRosterFocused is true once the user has moved keyboard focus onto
	// the roster panel via Down. While false the keyboard is in the composer:
	// arrows control input history as usual, the roster marks no row and shows
	// no per-row hint, and Enter/x on the roster are inert until focus is
	// entered. While true the roster's > marks the keyboard and the composer
	// shows no caret; editing the composer hands the keyboard back
	// (releaseRosterFocusForEdit). The row the focused cursor points at is the
	// renderer's (Renderer.RosterCursorRow), keyed by agent so it follows the
	// view rather than a row position.
	agentRosterFocused bool
	// userInterrupted is set when the user interrupts an active run with esc.
	// The run's cancellation error is swallowed downstream and surfaces as a nil
	// error, so runTurn relies on this flag to report runTurnInterrupted (which
	// restores queued work into the composer) instead of runTurnCompleted (which
	// would auto-submit it as an ordinary follow-up).
	userInterrupted bool
	// submitPendingSteersAfterInterrupt records whether pressing esc should
	// flush pending steers. When the user presses esc while
	// steers are still pending, the interrupt exists specifically to flush them,
	// so the next interrupted boundary merges those steers and submits them as
	// one fresh user turn instead of restoring them into the composer.
	submitPendingSteersAfterInterrupt bool
	// activeRunIsUserShell is true while the in-flight turn is a user shell
	// command (`!cmd`) rather than an agent turn. A plain message typed during a user
	// shell run cannot steer that run, so it is queued as an ordinary follow-up.
	activeRunIsUserShell bool
	// suppressQueueAutosend is set
	// when a slash command defers to a modal selection (session switch,
	// permissions, skills, model) so queued input is not drained into a turn
	// before the user's selection has been applied.
	suppressQueueAutosend bool
	// recordedModeSession and recordedMode are the last mode the surface filed
	// for the conversation it was showing. A mode_changed record is written
	// only when that same conversation's mode actually moves; the first look at
	// a conversation (startup, or a switch to another session) adopts its mode
	// silently rather than filing a switch nothing made.
	recordedModeSession string
	recordedMode        statepkg.Mode
	// flushNotifications and idleNotifications let the run loop wait for the
	// notifications a finished turn is still handing over. The session's
	// notifications reach the loop through two asynchronous hops — the
	// session's own dispatcher worker, then the surface queue's pump — while
	// the turn's return travels a direct channel, so a loop that only polls
	// its channel once the turn returned can find it empty with the turn's
	// last messages still in flight. flush waits for the session worker (so
	// every one of them is already in the surface queue); idle then hands
	// back the channel the queue closes once it has handed the loop
	// everything pushed so far. Both are nil where no such queue exists
	// (tests driving the loop by hand), and the loop then drains exactly as
	// it always did.
	flushNotifications func(ctx context.Context)
	idleNotifications  func() <-chan struct{}
	// memoryRecallRead is the one bounded read of this conversation's recall
	// view that may be in flight (plan 629): the footer's entry and an open
	// recall overlay take their figures from its answer, applied on this loop.
	memoryRecallRead memoryRecallReads
}

// stateRoot returns the per-agent state root (the active agent's workspace
// root) onto which the mode store joins "state". The plan-mode hotkey uses it
// so the TUI and the agent runtime agree on where mode lives. Falls back to
// <home>/workspace for the main agent when WorkspaceRoot was not provided.
func (s *streamState) stateRoot() string {
	if s == nil {
		return ""
	}
	if ws := strings.TrimSpace(s.workspaceRoot); ws != "" {
		return ws
	}
	if home := strings.TrimSpace(s.home); home != "" {
		return filepath.Join(home, "workspace")
	}
	return ""
}

// syncPlanModeIndicator reads the conversation's mode — which the hotkey,
// /plan, the model's enter_plan_mode and exit_plan_mode and a session change
// can all move — and has the footer show it. The same read answers whether the
// conversation is a batch execution and which approval preset it runs under,
// because all three are properties of the conversation on screen: a switch onto
// one — /resume in a batch project, the viewer's own opening — must move the
// footer with it.
func syncPlanModeIndicator(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || strings.TrimSpace(state.sessionID) == "" {
		return
	}
	st, _ := statepkg.Get(state.stateRoot(), state.sessionID)
	renderer.SetPlanMode(st.Mode == statepkg.ModePlan)
	renderer.SetBatchReadOnly(state.batchReadOnlySession())
	renderer.SetProjectType(state.sessionProjectType())
	// Full access is the preset in force, not a mode: it shows whether a person
	// picked it (/permissions, the shift+tab cycle), the environment forced it,
	// or the machine has no sandbox to run anything else in (plan 215 §3.6).
	fullAccess := false
	if state.session != nil {
		_, current := state.session.PermissionPresets(state.sessionID)
		fullAccess = current == safety.PresetFullAccess
	}
	renderer.SetFullAccess(fullAccess)
	state.recordModeChange(st)
}

// batchReadOnlySession reports whether the conversation on screen is a batch
// execution. The surface's own type assertion says so: the tests and the
// gateway build sessions that have no project registry, and those are never
// batch executions.
func (s *streamState) batchReadOnlySession() bool {
	return s.sessionProjectType() == statepkg.ProjectTypeBatch
}

// sessionProjectType reports the type the conversation on screen was born
// with. A session that cannot say — the tests and the gateway build sessions
// with no project registry — reads as coding, the engine's own default.
func (s *streamState) sessionProjectType() string {
	if s == nil {
		return statepkg.ProjectTypeCoding
	}
	types, ok := s.session.(interface{ SessionProjectType(string) string })
	if !ok {
		return statepkg.ProjectTypeCoding
	}
	return statepkg.NormalizeProjectType(types.SessionProjectType(s.sessionID))
}

// recordModeChange files a mode switch in the conversation's log when the
// conversation on screen actually moved mode — the hotkey, /plan and the
// enter/exit plan-mode tools all reach the store and are read back here. A
// first look at a conversation is not a switch: it adopts the mode it finds so
// that opening a session (or starting up) never files a mode_changed nothing
// made. The switch carries no run — a keyboard switch happens with no run in
// flight at all, which the gateway allows too.
func (s *streamState) recordModeChange(st statepkg.State) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(s.sessionID)
	if s.recordedModeSession != sid {
		s.recordedModeSession = sid
		s.recordedMode = st.Mode
		return
	}
	if s.recordedMode == st.Mode {
		return
	}
	s.recordedMode = st.Mode
	if recorder, ok := s.session.(interface {
		recordModeChanged(sessionID, mode, phase string)
	}); ok {
		recorder.recordModeChanged(sid, string(st.Mode), st.Phase)
	}
}

// resetStreamTranscript clears everything the terminal is showing for the
// conversation and re-seeds the chrome a fresh screen opens with: the banner and
// the footer. It is what a session switch does to the screen, and what a replay
// does to it before drawing the store: after it, nothing that was on screen
// before survives.
//
// Only a viewport owns the screen: a non-TTY run has no retained transcript to
// clear, and re-printing the banner into piped output would be noise, so the
// helper is a no-op there. A screen that already holds nothing but the banner is
// left alone as well — a replay right after a session switch would otherwise
// repaint the whole screen twice inside one iteration.
func resetStreamTranscript(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || !renderer.viewportMode || renderer.ScreenShowsOnlyBanner() {
		return
	}
	renderer.FinishAllTransientStatus()
	renderer.ViewportResetSession()
	renderer.Banner(state.startupInfo)
	refreshSessionFooter(renderer, state.session, state.sessionID)
}

// switchStreamSession activates the target session's own model selection and,
// only once that succeeded, moves the surface onto it. Activation happens
// before any outgoing UI state is persisted or queued input is dropped, so a
// failed activation leaves the outgoing session — its queued input, its
// browse state and its runtime — exactly as it was.
func switchStreamSession(ctx context.Context, state *streamState, renderer *Renderer, tracker *Tracker, sessionID string) (switched bool, warning string, err error) {
	if state == nil {
		return false, "", nil
	}
	next := strings.TrimSpace(sessionID)
	if next == "" || next == strings.TrimSpace(state.sessionID) {
		return false, "", nil
	}
	activationCtx, cancel := context.WithTimeout(ctx, sessionModelActivationTimeout)
	defer cancel()
	warning, err = state.session.ActivateSessionModel(activationCtx, next)
	if err != nil {
		if renderer != nil {
			content := "Could not open that conversation: " + err.Error() +
				"\nThe current conversation and its model are unchanged."
			if run.IsPrimaryModelRuntimeUncertain(err) {
				content = "Could not open that conversation, and the previous model could not be restored either: " + err.Error() +
					"\nReload the configuration or restart before sending another message."
			}
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "session switch failed", Content: content, Final: true})
		}
		return false, "", err
	}
	persistSurfaceBrowseState(state.session, renderer, state.sessionID)
	// Queued input belongs to the conversation it was typed into, so it cannot
	// follow the user to another state. Retract what the outgoing run has not
	// delivered yet — otherwise the mirror is cleared here while the runtime
	// still holds the steer, and it reaches the old session's model without ever
	// appearing in the transcript — then report what was dropped, because
	// silently discarding queued messages is indistinguishable from losing them.
	dropped := state.discardQueuedInput()
	// A subagent's queued input belongs to that subagent, and the subagent
	// belongs to this conversation: leaving the conversation abandons it by the
	// same rule, so it is discarded here too rather than lingering in a queue
	// whose subagent the user is no longer looking at.
	dropped += state.discardSubagentQueues(state.session)
	// A peer message parked for a turn belongs to the conversation being left
	// — its sender wrote to that session, and the engine already answered it as
	// delivered — so it is dropped here rather than carried along or left for
	// the next idle pass: either would run a turn in a conversation nobody is
	// looking at. Each drop is logged with its message id in discardPeerDue.
	dropped += state.discardPeerDue()
	// A continuation waiting on a usage limit belongs to the conversation
	// being left. It is cancelled rather than carried along: it would resume a
	// conversation the reader is no longer looking at.
	state.leaveAutoContinue()
	state.abandonMemoryRecallRead()
	if state.panel != nil && state.panel.kind == memoryRecallPanelKind {
		// The recall overlay names the conversation being left: it closes with
		// it, and a read still running for it cannot paint (plan 629).
		closeUIPanel(renderer, state)
	}
	if renderer != nil {
		// The footer's memories figures are the conversation's own, read from
		// its session tree: they leave with it, so the one now on screen never
		// wears the figures of the one before it — not even while its own read
		// is still running, and not if that read fails (plan 629).
		renderer.SetMemoryRecallCounts(0, 0)
	}
	state.sessionID = next
	// The event funnel gates painting on the conversation being looked at,
	// so the switch has to re-point it together with the surface.
	state.session.SetViewingSession(next)
	syncPlanModeIndicator(renderer, state)
	// The conversation's runtime follows the conversation: it is bound to its
	// project's runner here, and the status line — failures and progress —
	// watches that runner, not whatever the surface opened with.
	startConversationRuntime(ctx, state.session, renderer, next)
	if state.titleAnimator != nil {
		state.titleAnimator.Settle(lookupSessionTitle(context.Background(), state.session, next))
	}
	state.resetComposerForActiveRunDraft()
	if dropped > 0 && renderer != nil {
		renderer.RenderFrame(Frame{
			Kind:    FrameStatus,
			Title:   "queued input discarded",
			Content: fmt.Sprintf("%s not carried into the new session", pluralizeMessages(dropped)),
			Final:   true,
		})
	}
	state.quitRequested = false
	state.resumeInputReadIfNeeded()
	state.resetActiveRunCtrlCSequence()
	state.activeRunCtrlCCancelNoReplay = false
	state.agentControlPrefixArmed = false
	state.userInterrupted = false
	state.submitPendingSteersAfterInterrupt = false
	state.activeRunIsUserShell = false
	state.suppressQueueAutosend = false
	// The subagents of the conversation being left no longer exist; their view
	// drafts are forgotten with it (plan 007 §2).
	state.clearViewDrafts()
	// The roster rows the reducer holds are the subagents of the conversation
	// being left. The reducer only ever hears the events of the conversation
	// on screen, so the row of a subagent still running in the old one would
	// never be removed — its end event is filtered out — and the next
	// refresh would carry it onto the new conversation's roster (plan 472).
	state.reducer.ResetSession()
	if state.session != nil {
		state.agentRoster = state.session.AgentRosterSnapshot(next)
		// The conversation the surface speaks for has changed, so its own
		// unfinished approvals are now this surface's to recover.
		state.session.StartApprovalRecovery(next)
	} else {
		state.agentRoster = AgentRosterSnapshot{Rows: []AgentRosterRow{}}
	}
	state.agentRosterFocused = false
	if tracker != nil {
		tracker.Reset()
	}
	if renderer != nil {
		// The gauge belongs to the conversation on screen: a switch adopts the
		// target conversation's own measured occupancy — a fresh conversation
		// reads the full window — whatever the model labels are. The write is
		// unconditional for the same reason: on a failed read the footer shows
		// nothing rather than the outgoing conversation's number.
		renderer.SetComposerTokenStats("", measuredComposerTokenStats(state.session, state.sessionID))
		renderer.SetSessionOutputRate("", measuredSessionOutputRate(state.session, state.sessionID))
		// A session switch invalidates every line that was on screen: the MCP
		// startup, a migration and the previous session's working line all
		// belonged to the session that just went away.
		renderer.FinishAllTransientStatus()
		// The subagents of the conversation being left are not this surface's
		// any more: the tracker that was counting them has just been reset, so
		// their line stops here and the replay of the conversation being opened
		// re-syncs it from whatever that one has running.
		state.agentWorking.sync(renderer, tracker)
		renderer.ViewportResetSession()
		// Re-seed the welcome banner so a fresh session (e.g. /new) opens with
		// the same startup chrome the initial launch shows. ViewportResetSession
		// clears the retained banner block, so nothing else redraws it.
		renderer.Banner(state.startupInfo)
		// The activated session may run a different model (or a fallback with
		// a warning); the footer and the budget follow it at once.
		refreshSessionFooter(renderer, state.session, state.sessionID)
		if warning != "" {
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "model", Content: warning, Final: true})
		}
	}
	// The conversation's recall view is its own session tree's: the footer's
	// entry is read again for the one now on screen, once the switch's own
	// blocking work (runtime bind, screen reset) is done (plan 629). A replay
	// that follows drops this read and asks for its own when it has drawn.
	requestMemoryRecallRead(renderer, state)
	// The ⚙ count follows the conversation now on screen: the last snapshot's
	// share for this session, not the one the previous view counted (plan 654).
	renderer.SetProcessCount(sessionRunningProcessCount(state.processInfos, state.sessionID))
	// The conversation just brought on screen may owe the person an approval its
	// turn could not ask while it was off screen (plan 522 B2/B3): the same
	// surface approval loop a turn runs re-asks it here. Nothing is asked when
	// the conversation owes no answer.
	adoptSwitchedApprovals(ctx, state)
	return true, warning, nil
}

// sessionModelActivationTimeout bounds the store reads and the runner
// rebuild a session switch performs before the surface moves.
const sessionModelActivationTimeout = 30 * time.Second

// The two lines that say a run was stopped, split by who stopped it. Both are
// what the conversation says in place of a card the stop left nothing in, so
// the words matter: the first names the person, the second does not, because
// nothing on that path is theirs.
const (
	// userStoppedRunLine is what the conversation says where the user stopped
	// the run: /stop, Esc, Ctrl+C.
	userStoppedRunLine = "You stopped this run"
	// interruptStoppedRunLine is the same ending when it was not the user's
	// doing: the process context closed, or an OS interrupt (SIGINT) arrived —
	// which may come from a supervisor rather than a person, so it must not
	// claim to be one.
	interruptStoppedRunLine = "Run stopped"
	// rosterNothingToStopLine answers a stop asked of a row with no run left
	// to stop. It says why the press did nothing rather than naming a state.
	rosterNothingToStopLine = "Nothing to stop. This agent isn't running."
)

// rosterStoppedSubagentLine answers x on a subagent row. The press is the
// user's own, so the line names them, as userStoppedRunLine does for the
// conversation's run.
func rosterStoppedSubagentLine(row AgentRosterRow) string {
	if label := strings.TrimSpace(row.Label); label != "" {
		return "You stopped the " + label + " subagent"
	}
	return "You stopped this subagent"
}

// stoppedAllAgentsLine answers ctrl+x ctrl+k with what the press stopped. The
// tally is the same count the summary carries, said as a sentence.
func stoppedAllAgentsLine(summary AgentCancelSummary) string {
	subagents := ""
	switch summary.Subagents {
	case 0:
	case 1:
		subagents = "1 subagent"
	default:
		subagents = fmt.Sprintf("%d subagents", summary.Subagents)
	}
	switch {
	case summary.Main > 0 && subagents != "":
		return "You stopped this conversation and " + subagents
	case summary.Main > 0:
		return userStoppedRunLine
	case subagents != "":
		return "You stopped " + subagents
	default:
		return "Nothing to stop. No agent is running."
	}
}

func persistSurfaceBrowseState(session Session, renderer *Renderer, sessionID string) {
	if session == nil || renderer == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	saver, ok := session.(interface {
		SaveSurfaceBrowseState(context.Context, string, RendererBrowseState) error
	})
	if !ok {
		return
	}
	_ = saver.SaveSurfaceBrowseState(context.Background(), sessionID, renderer.SnapshotBrowseState())
}

// handleOverlayNav routes hotkeyOverlayUp and hotkeyOverlayDown to the active
// overlay (slash picker > mention picker > agent roster) and returns true if
// navigation occurred (so the caller can re-render). Shared between the idle
// event loop and handleActiveRunInput (live turn).
func (s *streamState) handleOverlayNav(hotkey inputHotkey, renderer *Renderer) bool {
	if s == nil {
		return false
	}
	delta := 1
	if hotkey == hotkeyOverlayUp {
		delta = -1
	}
	if overlay := s.composer.SlashOverlay; overlay != nil && overlay.Active && len(overlay.Visible) > 0 {
		overlay.SelectedIdx += delta
		if overlay.SelectedIdx < 0 {
			overlay.SelectedIdx = len(overlay.Visible) - 1
		}
		if overlay.SelectedIdx >= len(overlay.Visible) {
			overlay.SelectedIdx = 0
		}
		return true
	} else if overlay := s.composer.MentionOverlay; overlay != nil && overlay.Active && len(overlay.Visible) > 0 {
		overlay.MoveSelection(delta)
		return true
	} else if agentRosterOperable(s.agentRoster, s.composerReadOnlyView(renderer) == "") {
		if hotkey == hotkeyOverlayDown {
			if !s.agentRosterFocused {
				// Focus lands where the cursor already points — the agent whose
				// transcript is on screen, because every view change carries
				// the cursor — so taking the keyboard onto the roster does not
				// move it to a different agent.
				s.agentRosterFocused = true
			} else {
				renderer.MoveRosterCursor(s.agentRoster, +1)
			}
		} else { // hotkeyOverlayUp
			if s.agentRosterFocused {
				if row, ok := renderer.RosterCursorRow(s.agentRoster); ok && row == s.agentRoster.Rows[0] {
					s.agentRosterFocused = false
				} else {
					renderer.MoveRosterCursor(s.agentRoster, -1)
				}
			}
		}
		return true
	}
	return false
}

// rosterOwnsLine reports whether a submitted line is the roster's rather than
// the composer's. With the keyboard on the roster an empty Enter opens its row
// and "x" stops it; anything else is a message for the view on screen — also
// when the roster holds the keyboard, as it does on entering a subagent's view,
// where the draft that view kept is seeded into the reader without a draft event
// to hand the keyboard back.
func (s *streamState) rosterOwnsLine(line string) bool {
	if s == nil || !s.agentRosterFocused {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "x":
		return true
	}
	return false
}

// releaseRosterFocusForEdit hands the keyboard back to the composer when a
// draft changes what it holds — its text or its caret. The roster focus hides
// the composer's caret, so an edit that kept it would type into a composer the
// user cannot see, the way typing in a picker's list moves into its filter.
// The empty draft the raw reader sends after every submitted line changes
// nothing and leaves the focus where Enter put it.
func (s *streamState) releaseRosterFocusForEdit(draft string, cursor int) {
	if s == nil || !s.agentRosterFocused {
		return
	}
	if draft != s.composer.DraftText || composerCursorClamp(draft, cursor) != s.composer.Cursor {
		s.agentRosterFocused = false
	}
}

func (s *streamState) handleAgentRosterLineInput(session Session, renderer *Renderer, tracker *Tracker, line string) bool {
	if !s.agentRosterFocused {
		// Enter/x on the roster are inert until the user has actually
		// navigated onto it with Down, matching the focus-conditional hint.
		return false
	}
	line = strings.TrimSpace(line)
	row, ok := renderer.RosterCursorRow(s.agentRoster)
	if !ok {
		return false
	}
	switch strings.ToLower(line) {
	case "":
		// Enter on the selected roster row: switch the active viewport
		// view to that agent (primary "" or subagent by roster key).
		// Does NOT switch the chat state.
		viewKey := ""
		if strings.TrimSpace(row.Kind) == "subagent" {
			viewKey = strings.TrimSpace(row.ID)
		}
		renderer.SetActiveView(viewKey)
		return true
	case "x":
		switch strings.TrimSpace(row.Kind) {
		case "subagent":
			cancelled := session.CancelSubagent(SubagentControlQuery{
				AgentID: strings.TrimSpace(row.ID),
				RunID:   strings.TrimSpace(row.RunID),
			})
			if cancelled {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: rosterStoppedSubagentLine(row), Final: true})
			} else {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: rosterNothingToStopLine, Final: true})
			}
			return true
		case "primary":
			if session.CancelActiveRun() {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
			} else {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: rosterNothingToStopLine, Final: true})
			}
			return true
		}
	}
	return false
}

// refreshAgentRoster folds the reducer's subagent rows into the roster. Every
// message that can add or remove a row goes through here. The cursor needs no
// clamping: it is an agent key held by the renderer, so a row leaving the
// roster cannot slide it onto a different agent.
func (s *streamState) refreshAgentRoster(reducer *Reducer) {
	if s == nil || reducer == nil {
		return
	}
	s.agentRoster = mergeAgentRoster(s.agentRoster, reducer.AgentRosterSnapshot())
	// The roster is not painted once its last live subagent ends. Focus must
	// leave with it, or the reader's next empty line and "x" — which the roster
	// claims while focused — would be answered by a panel no longer on screen.
	if s.agentRosterFocused && !agentRosterHasLiveSubagent(s.agentRoster) {
		s.agentRosterFocused = false
	}
}

// mergeAgentRoster keeps the conversation's own roster rows and merges in the
// reducer's subagent rows. The reducer only tracks the subagents this process
// dispatched live, so replacing the whole roster would lose the primary entry
// and the conversation's own history (plan 472).
func mergeAgentRoster(current, fromReducer AgentRosterSnapshot) AgentRosterSnapshot {
	// A row the reducer already speaks for is left out: the reducer's row
	// carries that agent's live status, and keeping the session's copy would
	// list the same agent twice. The dedupe key names the agent by its run
	// when it has one, which is what both rows carry for the same subagent.
	live := make(map[string]bool, len(fromReducer.Rows))
	for _, row := range fromReducer.Rows {
		live[streamAgentRosterKey(row)] = true
	}
	out := AgentRosterSnapshot{
		Rows: make([]AgentRosterRow, 0, len(current.Rows)+len(fromReducer.Rows)),
	}
	for _, row := range current.Rows {
		if live[streamAgentRosterKey(row)] {
			continue
		}
		// A row the reducer supplied and no longer lists has ended: the surface
		// carries the previous merge forward, so this mark is the only evidence
		// that the row was not the conversation's own to keep. Leaving it would
		// carry a finished subagent — still reading "running" — forever.
		if row.fromReducer {
			continue
		}
		out.Rows = append(out.Rows, row)
	}
	out.Rows = append(out.Rows, fromReducer.Rows...)
	return out
}

type ComposerSubmission struct {
	PendingPastes []PendingPaste
	Text          string
	Parts         []llm.ContentPart
	DisplayText   string
	// RawInput carries the original slash command the user typed (e.g.
	// "/init") when Parts/Text already hold the expanded prompt fed to the
	// model. It flows to TurnSubmission.RawInput for display-only
	// persistence and is never sent to the model. Empty for plain messages.
	RawInput    string
	Attachments []InputAttachment
	// GoalObjective carries the /goal objective through the TUI surface path
	// so it reaches DispatchSurfaceTurn and enables goal continuation.
	GoalObjective string
	// SkillName and SkillPath carry the trusted explicit skill selection from
	// slash parsing to the surface dispatcher; the runner loads the skill.
	SkillName string
	SkillPath string
	// Skills carries every skill the message activates by name, in the order the
	// composer resolved them (leading command first). Empty keeps the single
	// SkillName/SkillPath fallback.
	Skills []turn.SkillSelection
}

func turnSkillSelectionsForSubmission(sub ComposerSubmission) []turn.SkillSelection {
	return normalizeTurnSkillSelections(sub.Skills, sub.SkillName, sub.SkillPath)
}

func normalizeTurnSkillSelections(skills []turn.SkillSelection, skillName, skillPath string) []turn.SkillSelection {
	var candidates []turn.SkillSelection
	if len(skills) > 0 {
		candidates = skills
	} else {
		candidates = []turn.SkillSelection{{Name: skillName, Path: skillPath}}
	}
	var out []turn.SkillSelection
	seen := make(map[string]struct{}, len(candidates))
	for _, sel := range candidates {
		name := strings.TrimSpace(sel.Name)
		path := strings.TrimSpace(sel.Path)
		if name == "" || path == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, turn.SkillSelection{Name: name, Path: path})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func runSkillSelectionsFromTurn(skills []turn.SkillSelection) []run.SkillSelection {
	var out []run.SkillSelection
	seen := make(map[string]struct{}, len(skills))
	for _, sel := range skills {
		name := strings.TrimSpace(sel.Name)
		path := strings.TrimSpace(sel.Path)
		if name == "" || path == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, run.SkillSelection{Name: name, Path: path})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *streamState) resumeInputReadIfNeeded() {
	if s == nil || s.resumeRawRead == nil {
		return
	}
	s.resumeRawRead()
	s.resumeRawRead = nil
}

// markUserInterrupt records that the user interrupted the active run with esc,
// so the next runTurn return reports runTurnInterrupted even when the
// cancellation error is swallowed downstream and surfaces as nil. The flag is
// the only evidence that the terminal boundary was user-initiated rather than
// natural completion.
func (s *streamState) markUserInterrupt() {
	if s != nil {
		s.userInterrupted = true
	}
}

// consumeUserInterrupt reads and clears the user-interrupt flag.
func (s *streamState) consumeUserInterrupt() bool {
	if s == nil {
		return false
	}
	v := s.userInterrupted
	s.userInterrupted = false
	return v
}

// markSubmitPendingSteersAfterInterrupt records that the pending esc interrupt
// exists to flush queued steers, so the interrupted boundary submits them
// immediately as one fresh turn.
func (s *streamState) markSubmitPendingSteersAfterInterrupt() {
	if s != nil {
		s.submitPendingSteersAfterInterrupt = true
	}
}

// consumeSubmitPendingSteersAfterInterrupt reads and clears the flag.
func (s *streamState) consumeSubmitPendingSteersAfterInterrupt() bool {
	if s == nil {
		return false
	}
	v := s.submitPendingSteersAfterInterrupt
	s.submitPendingSteersAfterInterrupt = false
	return v
}

// onlyUserShellCommandsRunning reports whether the in-flight work is limited to
// a user shell command.
func (s *streamState) onlyUserShellCommandsRunning() bool {
	return s != nil && s.activeRunIsUserShell
}

// deferQueueAutosendUntilSelectionApplied suppresses queue draining until a
// a pending modal selection has been applied.
func (s *streamState) deferQueueAutosendUntilSelectionApplied() {
	if s != nil {
		s.suppressQueueAutosend = true
	}
}

// resumeQueueAutosend clears the autosend suppression once the modal selection
// has been applied or dismissed.
func (s *streamState) resumeQueueAutosend() {
	if s != nil {
		s.suppressQueueAutosend = false
	}
}

func (s *streamState) clearComposer() bool {
	if s == nil {
		return false
	}
	cleared := false
	if strings.TrimSpace(s.composer.Text) != "" {
		s.composer.Text = ""
		cleared = true
	}
	if strings.TrimSpace(s.composer.DraftText) != "" {
		s.composer.DraftText = ""
		cleared = true
	}
	s.composer.Cursor = 0
	if len(s.composer.Attachments) > 0 {
		s.composer.Attachments = nil
		cleared = true
	}
	if len(s.composer.PendingPastes) > 0 {
		s.composer.PendingPastes = nil
		cleared = true
	}
	s.clearRestoredQueuedSubmission()
	if s.holdComposer {
		s.holdComposer = false
	}
	s.clearHistoryBrowse()
	return cleared
}

func (s *streamState) armActiveRunCtrlC() {
	if s != nil {
		s.activeRunCtrlCArmed = true
		s.activeRunCtrlCExitArmed = false
	}
}

func (s *streamState) armActiveRunCtrlCExit() {
	if s != nil {
		s.activeRunCtrlCArmed = false
		s.activeRunCtrlCExitArmed = true
	}
}

func (s *streamState) resetActiveRunCtrlCSequence() {
	if s != nil {
		s.activeRunCtrlCArmed = false
		s.activeRunCtrlCExitArmed = false
	}
}

func (s *streamState) isActiveRunCtrlCArmed() bool {
	return s != nil && s.activeRunCtrlCArmed
}

func (s *streamState) isActiveRunCtrlCExitArmed() bool {
	return s != nil && s.activeRunCtrlCExitArmed
}

// ctrlCExitWindow is how long a Ctrl+C with nothing left to interrupt or
// clear waits for the second press that exits — Claude Code's 800ms.
const ctrlCExitWindow = 800 * time.Millisecond

// confirmCtrlCExit is a Ctrl+C with nothing left to interrupt or clear, as in
// Claude Code: the first press only says "Press Ctrl-C again to exit", and a
// second within ctrlCExitWindow exits.
func (s *streamState) confirmCtrlCExit(renderer *Renderer) {
	now := time.Now()
	if !s.ctrlCExitAt.IsZero() && now.Sub(s.ctrlCExitAt) <= ctrlCExitWindow {
		s.ctrlCExitAt = time.Time{}
		s.quitRequested = true
		return
	}
	s.ctrlCExitAt = now
	renderer.ShowCtrlCExitHint(ctrlCExitWindow)
}

func (s *streamState) markActiveRunCtrlCCancelNoReplay() {
	if s != nil {
		s.activeRunCtrlCCancelNoReplay = true
	}
}

func (s *streamState) consumeActiveRunCtrlCCancelNoReplay() bool {
	if s == nil {
		return false
	}
	v := s.activeRunCtrlCCancelNoReplay
	s.activeRunCtrlCCancelNoReplay = false
	return v
}

func (s *streamState) composerDisplay() string {
	if s == nil {
		return ""
	}
	return buildComposerDisplayText(s.composer.DraftText, s.composer.PendingPastes, s.composer.Attachments)
}

func (s *streamState) composerDisplayCursor() int {
	if s == nil {
		return 0
	}
	cursor := composerCursorClamp(s.composer.DraftText, s.composer.Cursor)
	prefix := composerTextRunesPrefix(s.composer.DraftText, cursor)
	displayPrefix := renderInlineAttachmentPlaceholders(prefix, s.composer.Attachments, renderComposerImagePlaceholder)
	displayPrefix = renderInlinePastePlaceholders(displayPrefix, s.composer.PendingPastes, renderComposerPastePlaceholder)
	return len([]rune(displayPrefix)) + composerSplitChipStylingRunes(s.composer.DraftText, cursor, s.composer.PendingPastes, s.composer.Attachments)
}

// composerDraft is one view's in-progress composer, kept aside while another
// view is on screen. It is the composer state that is per-view; overlays and
// the committed Text are not, because they are rebuilt or consumed within one
// submission.
type composerDraft struct {
	DraftText     string
	Cursor        int
	Attachments   []InputAttachment
	PendingPastes []PendingPaste
	// restored is a recalled queue message the draft stands for, so an
	// unchanged resend is byte-for-byte the original. restoredReady mirrors
	// streamState.restoredQueuedSubmissionActive.
	restored      ComposerSubmission
	restoredReady bool
}

// syncComposerToView keeps the composer on the view that is on screen: when the
// active view changed, it saves the outgoing view's draft and restores the
// incoming one (empty when that view has nothing), reseeds the raw reader, and
// loads the incoming view's own footer gauge. It is a no-op while the view has
// not moved, so streaming a run does not churn the composer.
func (s *streamState) syncComposerToView(renderer *Renderer) {
	if s == nil || renderer == nil || s.session == nil {
		return
	}
	view := strings.TrimSpace(renderer.ActiveView())
	if view == s.composerView {
		s.composer.SubagentView = view != ""
		return
	}
	if s.viewDrafts == nil {
		s.viewDrafts = make(map[string]composerDraft)
	}
	s.viewDrafts[s.composerView] = s.currentComposerDraft()
	s.applyComposerDraft(s.viewDrafts[view])
	s.composerView = view
	s.composer.SubagentView = view != ""
	if view != "" && agentRosterIndexForView(s.agentRoster, view) >= 0 {
		// Entering a subagent's view, however the user got there — a click on
		// its card, Enter on its roster row — the keyboard is on that agent's
		// row of the roster: the renderer carried the roster's cursor onto the
		// view, and the focus is what makes the cursor a > with its hint and
		// takes the caret off the composer. A view whose row has left the roster
		// (a finished subagent, still opened from its card) has no row to hold it.
		s.agentRosterFocused = true
	}
	if view != "" {
		// A live per-response gauge may have arrived before the user opened
		// this view; the persisted occupancy the seed reads stays empty until
		// the execution finishes appending its rows, so seeding over a live
		// gauge repaints a mid-flight view as a fresh "100%". Seed only when
		// the view has no gauge yet.
		if !renderer.ComposerTokenStats(view).Active {
			renderer.SetComposerTokenStats(view, s.session.SubagentComposerTokenStats(s.sessionID, view))
		}
	}
}

// handleMouse gives a mouse event to the renderer and, when it moved the screen
// to another agent's view — a click on a subagent's card — brings the composer
// along with it. The renderer carries the roster's cursor onto the view by
// itself, but the keyboard focus, the composer's draft and its footer are this
// state's, and nothing repaints the composer after a click, so they would stay
// where the old view left them until the next key.
func (s *streamState) handleMouse(renderer *Renderer, ev inputEvent) {
	if renderer == nil {
		return
	}
	before := renderer.ActiveView()
	click := renderer.HandleMouse(ev)
	if s != nil && click.panelAction != "" {
		// A click on the panel's own clickable region is the panel's: it opens
		// or closes what it names and nothing under it moves.
		s.applyPanelAction(renderer, click.panelAction)
		return
	}
	if s != nil && click.peerCount {
		// The footer's ⇄ N is this loop's control, not the renderer's: the
		// renderer only reports the click, and the panel it opens is state.
		openPeerTreePanel(renderer, s)
		return
	}
	if s != nil && click.memoryRecall {
		// The footer's read-only memories entry opens the recall overlay the
		// same way (plan 585).
		openMemoryRecallPanel(renderer, s)
		return
	}
	if s != nil && click.processes {
		// The footer's ⚙ N opens the /processes panel the same way the slash
		// command does: openProcessesPanel builds it without drawing, so the
		// draw happens here (plan 654).
		if openProcessesPanel(s) {
			drawUIPanel(renderer, s)
		}
		return
	}
	if s != nil && renderer.ActiveView() != before {
		renderComposerWithState(renderer, s)
	}
}

// applyPanelAction acts on what a click on the panel's own clickable region
// names: the peers panel opens or closes the recent-write list of the agent
// the hit carried (owner 2026-12-12); the session-anchor list jumps to the
// clicked row's anchor and closes (plan 549).
func (s *streamState) applyPanelAction(renderer *Renderer, action string) {
	if s == nil || s.panel == nil {
		return
	}
	if s.panel.kind == memoryRecallPanelKind {
		// A click on a row is that row's: a list row opens its detail the way
		// Enter does, a citation row highlights the window it names.
		applyMemoryRecallClick(s.panel, action)
		drawUIPanel(renderer, s)
		return
	}
	if s.panel.kind == "anchors" {
		// A click on an anchor row jumps there and closes the list, the same
		// outcome Enter on the row has. A view switch while the list was open
		// leaves the row's index naming another view's anchor, so it closes
		// without jumping.
		idx, ok := parseAnchorJumpAction(action)
		if ok && renderer != nil && s.panel.anchorsView == renderer.ActiveView() {
			renderer.ViewportJumpToAnchor(idx)
		}
		closeUIPanel(renderer, s)
		renderComposerWithState(renderer, s)
		return
	}
	if s.panel.kind != "peers" {
		return
	}
	action = strings.TrimSpace(action)
	if action == "" {
		return
	}
	if s.panel.expanded == nil {
		s.panel.expanded = map[string]bool{}
	}
	s.panel.expanded[action] = !s.panel.expanded[action]
	drawUIPanel(renderer, s)
}

// clearViewDrafts forgets every other view's composer. A session switch changes
// which subagents exist, so the drafts of the outgoing conversation would
// address agent keys that no longer mean anything.
func (s *streamState) clearViewDrafts() {
	if s == nil {
		return
	}
	s.viewDrafts = nil
	s.composerView = ""
}

func (s *streamState) currentComposerDraft() composerDraft {
	return composerDraft{
		DraftText:     s.composer.DraftText,
		Cursor:        s.composer.Cursor,
		Attachments:   append([]InputAttachment(nil), s.composer.Attachments...),
		PendingPastes: append([]PendingPaste(nil), s.composer.PendingPastes...),
		restored:      cloneComposerSubmission(s.restoredQueuedSubmission),
		restoredReady: s.restoredQueuedSubmissionActive,
	}
}

func (s *streamState) applyComposerDraft(d composerDraft) {
	s.composer.DraftText = d.DraftText
	s.composer.Cursor = composerCursorClamp(d.DraftText, d.Cursor)
	s.composer.Attachments = append([]InputAttachment(nil), d.Attachments...)
	s.composer.PendingPastes = append([]PendingPaste(nil), d.PendingPastes...)
	s.composer.Text = ""
	s.composer.SlashOverlay = nil
	s.composer.MentionOverlay = nil
	s.holdComposer = false
	if d.restoredReady {
		s.restoredQueuedSubmission = cloneComposerSubmission(d.restored)
		s.restoredQueuedSubmissionActive = true
	} else {
		s.clearRestoredQueuedSubmission()
	}
	// The raw reader owns the line buffer, so switching views must reseed it or
	// the previous view's text would follow the user into this one.
	s.seedReader(s.composer.DraftText, seedCursorEnd)
}

// subagentViewRunning reports whether the subagent whose view is open has an
// execution in flight — the one thing that lets that view take input. A state
// with no session cannot answer, and keeps the composer: hiding it would be a
// claim it has no basis for.
func (s *streamState) subagentViewRunning(view string) bool {
	if s == nil || s.session == nil {
		return true
	}
	return s.session.SubagentRunning(s.sessionID, view)
}

// composerReadOnlyView returns the subagent whose view takes no input: the view
// on screen belongs to a subagent whose execution has ended. It is the single
// definition of that fact — composerReadOnly is stored from it and the agent
// roster's operability is derived from it — because a view that takes no input
// cannot operate anything on the roster either.
func (s *streamState) composerReadOnlyView(renderer *Renderer) string {
	if s == nil || renderer == nil {
		return ""
	}
	view := strings.TrimSpace(renderer.ActiveView())
	if view == "" || s.subagentViewRunning(view) {
		return ""
	}
	return view
}

func (s *streamState) composerPendingInputPreview() ComposerPendingInputPreview {
	if s == nil {
		return ComposerPendingInputPreview{}
	}
	// A subagent's view shows that subagent's own queued input, from its own
	// queue (plan 007 §6).
	if view := strings.TrimSpace(s.composerView); view != "" {
		if s.session == nil {
			return ComposerPendingInputPreview{}
		}
		return s.session.SubagentInputPreview(s.sessionID, view)
	}
	preview := run.QueuePreview{}
	if q := s.sessionQueue(); q != nil {
		preview = q.Preview()
	}
	return ComposerPendingInputPreview{
		PendingSteers:  preview.Steers,
		RejectedSteers: preview.Rejected,
		QueuedMessages: preview.FollowUp,
		Editable:       preview.Editable,
	}
}

// subagentViewMainOnlyReply is the one sentence a command hidden in a
// subagent's view answers with (D4 class ③), and what a `!shell` line answers
// with: both belong to the conversation, not to the subagent.
const subagentViewMainOnlyReply = "Run this from the main view (press esc to return)."

// subagentViewLine routes one line the user submitted inside a subagent's own
// view to that subagent. Everything typed there belongs to the subagent:
// ordinary text runs its next execution, a skill command is sent to it,
// /compact and /context act on it, and the commands hidden there answer with one
// sentence pointing back to the conversation (D4).
func subagentViewLine(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, cmds *commandController, view, line string) {
	if state == nil || renderer == nil {
		return
	}
	state.resetActiveRunCtrlCSequence()
	if acc, ok := state.composer.AcceptMentionSelection(); ok {
		state.applyMentionAcceptance(acc)
		renderComposerWithState(renderer, state)
		return
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	state.resumeInputReadIfNeeded()
	state.composer.Text = line
	submission, submittable := state.submissionFromCurrentDraft()
	state.resetComposerForActiveRunDraft()
	renderComposerWithState(renderer, state)

	switch {
	case strings.HasPrefix(line, "/"):
		subagentViewSlash(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, cmds, view, line, submission)
	case strings.HasPrefix(line, "!"):
		// A shell command is the conversation's, never the subagent's. The
		// line goes back with what its chips stand for, or a placeholder
		// would return to the composer with no paste or image behind it.
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "shell", Content: subagentViewMainOnlyReply, AgentID: view, Final: true})
		state.composer.DraftText = line
		state.composer.Cursor = len([]rune(line))
		state.composer.PendingPastes = append([]PendingPaste(nil), submission.PendingPastes...)
		state.composer.Attachments = append([]InputAttachment(nil), submission.Attachments...)
		state.seedReader(line, seedCursorEnd)
		renderComposerWithState(renderer, state)
	default:
		if submittable {
			sendSubagentViewSubmission(ctx, session, renderer, state, view, submission)
		}
	}
}

// subagentViewSlash dispatches a slash command typed in a subagent's view by
// its D4 class.
func subagentViewSlash(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, cmds *commandController, view, line string, draft ComposerSubmission) {
	fields := strings.Fields(strings.TrimSpace(line))
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	// The registry lists skill commands beside the built-ins, so a name it
	// finds may still be a skill: only the built-in table itself says
	// otherwise.
	if !turn.IsBuiltinName(name) {
		// A skill command acts on the subagent: it is expanded through the
		// shared slash path and sent to the subagent with the skill explicitly
		// activated.
		submission, ok := expandSubagentSkillCommand(ctx, session, state, line, draft)
		if !ok {
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "commands", Content: turn.UnknownCommandReply(turn.SurfaceTUI, name, turn.DiscoveryOptions{SubagentView: true}), AgentID: view, Final: true})
			return
		}
		sendSubagentViewSubmission(ctx, session, renderer, state, view, submission)
		return
	}
	builtin, _ := turn.Find(name)
	switch builtin.SubagentView {
	case turn.SubagentViewGlobal:
		// Runs exactly as it does in the conversation's view.
		dispatchStreamSlashCommand(ctx, cmds, renderer, tracker, state, line, draft)
	case turn.SubagentViewActs:
		switch name {
		case "context":
			reply, ok := session.SubagentContextReport(state.sessionID, view)
			if ok && strings.TrimSpace(reply) != "" {
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "context", Content: strings.TrimSpace(reply), AgentID: view, Final: true})
			}
		default:
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: name, Content: subagentViewMainOnlyReply, AgentID: view, Final: true})
		}
	default:
		// Hidden (class ③) or undeclared: point back to the conversation.
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: name, Content: subagentViewMainOnlyReply, AgentID: view, Final: true})
	}
}

// expandSubagentSkillCommand expands a skill command into the submission the
// subagent runs: the shared slash path builds the prompt, and the trusted skill
// selection rides along so the execution activates that skill. draft is the
// composer submission the line came from, as dispatchStreamSlashCommand takes it.
func expandSubagentSkillCommand(ctx context.Context, session Session, state *streamState, line string, draft ComposerSubmission) (ComposerSubmission, bool) {
	display := strings.TrimSpace(line)
	line = slashCommandLine(display, draft.PendingPastes)
	outcome, ok := session.ExecuteSurfaceSlash(ctx, state.sessionID, line)
	if !ok || !outcome.ShouldContinueRun {
		return ComposerSubmission{}, false
	}
	next := strings.TrimSpace(outcome.ContinueInput)
	if next == "" {
		return ComposerSubmission{}, false
	}
	sub, ok := buildComposerSubmission(stripComposerAttachmentPlaceholders(next, draft.Attachments), display, draft.Attachments)
	if !ok {
		return ComposerSubmission{}, false
	}
	sub.RawInput = line
	sub.PendingPastes = append([]PendingPaste(nil), draft.PendingPastes...)
	sub.SkillName = strings.TrimSpace(outcome.SkillName)
	sub.SkillPath = strings.TrimSpace(outcome.SkillPath)
	sub.Skills = append([]turn.SkillSelection(nil), outcome.Skills...)
	return sub, true
}

// sendSubagentViewSubmission hands one submission to the subagent whose view it
// was typed in, and keeps the composer honest: cleared on success. A refusal
// because the subagent has just finished is not a failure — the execution ended
// before it could take the message, so the text goes where the user can still
// use it, the conversation's composer.
func sendSubagentViewSubmission(ctx context.Context, session Session, renderer *Renderer, state *streamState, view string, submission ComposerSubmission) {
	if state == nil || renderer == nil {
		return
	}
	if _, err := session.SendToSubagent(state.sessionID, view, submission); err != nil {
		if errors.Is(err, run.ErrSubagentNotRunning) {
			state.resetComposerAfterQueue()
			returnToMainComposer(renderer, state, view, []ComposerSubmission{submission})
			renderComposerWithState(renderer, state)
			return
		}
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "subagent", Content: "Could not send this to the subagent: " + err.Error(), AgentID: view, Final: true})
		state.restoreDraftSubmission(submission)
		renderComposerWithState(renderer, state)
		return
	}
	state.resetComposerAfterQueue()
	renderComposerWithState(renderer, state)
}

// dispatchActiveRunInput routes one input event received during a running turn.
// A line submitted while a subagent's own view is on screen belongs to that
// subagent, not the conversation: it goes through subagentViewLine, which owns
// the slash classification and the cancelable compact path. The channels that
// handler needs are the loop's, not handleActiveRunInput's, which is why the
// routing sits here rather than inside it; every other event, and every line in
// the conversation's own view, is unchanged.
func dispatchActiveRunInput(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, clipboard ClipboardImageReader, ev inputEvent, cmds *commandController) {
	if ev.kind == inputEventLine && state != nil && !state.rosterOwnsLine(ev.line) && renderer != nil {
		if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
			subagentViewLine(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, cmds, view, ev.line)
			return
		}
	}
	if ev.kind == inputEventLine && state != nil && cmds != nil {
		fields := strings.Fields(strings.TrimSpace(ev.line))
		if len(fields) > 0 && strings.EqualFold(strings.TrimSpace(fields[0]), "/btw") {
			// Plan 540's text fallback also runs during a turn. Build the draft
			// before clearing it, then use the same cancellable dispatcher as
			// the idle path; plan 541 makes this branch panel-first.
			state.composer.Text = ev.line
			draft, _ := state.submissionFromCurrentDraft()
			state.resetComposerForActiveRunDraft()
			renderComposerWithState(renderer, state)
			handled, _, _, _ := dispatchCancelableStreamSlashCommand(ctx, sigCh, events, notifyCh, processNotify, cmds, renderer, tracker, state, ev.line, draft)
			if handled {
				return
			}
			state.restoreDraftSubmission(draft)
		}
	}
	handleActiveRunInput(ctx, session, renderer, tracker, state, clipboard, ev, cmds)
}

// handleSubagentViewEsc is Esc's behavior in a subagent's view (D1): interrupt
// to send the queued steers, else cancel the subagent's own pending
// continuation, else return to the conversation. Esc never cancels the subagent
// itself, and a message that has already left the composer is the subagent's to
// take — there is no withdrawing it (plan 142).
func handleSubagentViewEsc(session Session, renderer *Renderer, state *streamState, view string) {
	if state == nil || renderer == nil {
		return
	}
	if session.InterruptSubagentToSend(state.sessionID, view) {
		return
	}
	// A continuation this subagent is waiting on is the last thing Esc has to
	// act on before it leaves the view: "Esc with something in flight works on
	// that subagent" (D1).
	if state.cancelAutoContinue(renderer) {
		renderComposerWithState(renderer, state)
		return
	}
	renderer.SetActiveView("")
	state.syncComposerToView(renderer)
	renderComposerWithState(renderer, state)
}

// subagentViewOnScreen is the roster key of the subagent whose view is on
// screen, or "" in the conversation's own view.
func subagentViewOnScreen(renderer *Renderer) string {
	if renderer == nil {
		return ""
	}
	return strings.TrimSpace(renderer.ActiveView())
}

// handleSubagentViewCtrlC is Ctrl+C in a subagent's view once the composer has
// nothing left to clear (owner, 2026-11-05). It acts on that subagent alone —
// the agent that dispatched it is left running — the way Ctrl+C acts on the
// conversation's turn in its own view: the first press interrupts the
// subagent's current turn and keeps its execution waiting for the user's next
// message, which continues the same dispatch; the second stops the subagent, as
// x on its roster row does. It reports whether the key was spent; false means
// the subagent has nothing in flight for the key to act on.
func handleSubagentViewCtrlC(session Session, state *streamState, view string) bool {
	if session == nil || state == nil || view == "" {
		return false
	}
	if session.SubagentPaused(state.sessionID, view) {
		session.CancelSubagent(SubagentControlQuery{TaskID: view})
		return true
	}
	if !session.SubagentRunning(state.sessionID, view) {
		return false
	}
	// A running subagent spends the key even when the pause does not land —
	// between two attempts, or in a batch task that takes no input — so a
	// second press is never an exit the user did not ask for.
	session.PauseSubagent(state.sessionID, view)
	return true
}

// subagentUnsentReply is the line a subagent's view keeps when an execution
// ended before it took what the user had sent it: the text is not lost, and the
// sentence says where it went.
const subagentUnsentReply = "The subagent finished; your unsent text is in the main composer."

// handleSubagentInputReturnedMsg applies what an execution of a subagent ended
// without taking: the messages go back to the conversation's composer, in the
// order they were written, and the subagent's view says so.
func handleSubagentInputReturnedMsg(renderer *Renderer, state *streamState, m SubagentInputReturnedMsg) {
	view := strings.TrimSpace(m.AgentKey)
	if state == nil || renderer == nil || view == "" || len(m.Returned) == 0 {
		return
	}
	returnToMainComposer(renderer, state, view, m.Returned)
	renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "subagent", Content: subagentUnsentReply, AgentID: view, Final: true})
	renderComposerWithState(renderer, state)
}

// returnToMainComposer puts input a subagent never took into the conversation's
// composer. The conversation's own input box is on screen when its view is, so
// the text joins the draft the user already had; otherwise the draft waits for
// that view, ahead of whatever it holds. Either way it is one draft in written
// order, the shape the composer can edit and send.
//
// It is also where a message addressed to a subagent that has just finished
// goes, and where a draft left in an idle subagent's view ends up: an idle
// subagent takes no messages, and the user decides whether the dispatching agent
// hears about what they wrote.
func returnToMainComposer(renderer *Renderer, state *streamState, view string, items []ComposerSubmission) {
	if state == nil || len(items) == 0 {
		return
	}
	if renderer != nil && strings.TrimSpace(renderer.ActiveView()) == "" && strings.TrimSpace(state.composerView) == "" {
		merged := append([]ComposerSubmission(nil), items...)
		if draft, ok := state.currentDraftSubmission(); ok {
			merged = append(merged, draft)
		}
		state.restoreDraftSubmission(mergeComposerSubmissions(merged))
		return
	}
	state.prependRestoredToViewDraft("", items)
}

// handleSubagentQueueChangedMsg repaints the composer when the subagent whose
// queue changed is the view on screen, so its preview drops a steer the model
// already took. No other view's preview reads that queue.
func handleSubagentQueueChangedMsg(renderer *Renderer, state *streamState, m SubagentQueueChangedMsg) {
	if state == nil || renderer == nil {
		return
	}
	if sid := strings.TrimSpace(m.SessionID); sid != "" && sid != state.sessionID {
		return
	}
	if view := strings.TrimSpace(m.AgentKey); view == "" || view != strings.TrimSpace(state.composerView) {
		return
	}
	renderComposerWithState(renderer, state)
}

// prependRestoredToViewDraft keeps restored input for a subagent whose view is
// not on screen, ahead of whatever that view's composer already holds.
func (s *streamState) prependRestoredToViewDraft(view string, restored []ComposerSubmission) {
	if s == nil {
		return
	}
	if s.viewDrafts == nil {
		s.viewDrafts = make(map[string]composerDraft)
	}
	items := append([]ComposerSubmission(nil), restored...)
	if draft, ok := draftSubmissionFromComposerDraft(s.viewDrafts[view]); ok {
		items = append(items, draft)
	}
	merged := mergeComposerSubmissions(items)
	text := strings.TrimSpace(merged.DisplayText)
	if text == "" {
		text = strings.TrimSpace(merged.Text)
	}
	s.viewDrafts[view] = composerDraft{
		DraftText:     text,
		Cursor:        len([]rune(text)),
		Attachments:   append([]InputAttachment(nil), merged.Attachments...),
		PendingPastes: append([]PendingPaste(nil), merged.PendingPastes...),
		restored:      merged,
		restoredReady: len(merged.Parts) > 0,
	}
}

func draftSubmissionFromComposerDraft(d composerDraft) (ComposerSubmission, bool) {
	if strings.TrimSpace(d.DraftText) == "" && len(d.Attachments) == 0 {
		return ComposerSubmission{}, false
	}
	parts := []llm.ContentPart(nil)
	if text := strings.TrimSpace(d.DraftText); text != "" {
		parts = []llm.ContentPart{llm.Text(text)}
	}
	return ComposerSubmission{
		Text:          d.DraftText,
		DisplayText:   d.DraftText,
		Parts:         parts,
		Attachments:   append([]InputAttachment(nil), d.Attachments...),
		PendingPastes: append([]PendingPaste(nil), d.PendingPastes...),
	}, true
}

func composerSubmissionPreview(submission ComposerSubmission) string {
	text := strings.TrimSpace(submission.DisplayText)
	if text == "" {
		text = strings.TrimSpace(submission.Text)
	}
	if text != "" {
		return strings.Join(strings.Fields(text), " ")
	}
	if len(submission.Attachments) == 1 {
		return "1 attachment"
	}
	if len(submission.Attachments) > 1 {
		return fmt.Sprintf("%d attachments", len(submission.Attachments))
	}
	return ""
}

func (s *streamState) composerSubmission() (ComposerSubmission, bool) {
	if s == nil {
		return ComposerSubmission{}, false
	}
	attachments := append([]InputAttachment(nil), s.composer.Attachments...)
	textWithPastePlaceholders := buildComposerText(s.composer.Text, s.composer.PendingPastes, nil)
	displayText := buildComposerText(s.composer.Text, s.composer.PendingPastes, s.composer.Attachments)
	actualText := expandComposerText(textWithPastePlaceholders, s.composer.PendingPastes)
	actualText = stripComposerAttachmentPlaceholders(actualText, attachments)
	submission, ok := buildComposerSubmission(actualText, displayText, attachments)
	submission.PendingPastes = append([]PendingPaste(nil), s.composer.PendingPastes...)
	submission.Skills = turn.SkillReferences(actualText)
	return submission, ok
}

func buildComposerSubmission(actualText string, displayText string, attachments []InputAttachment) (ComposerSubmission, bool) {
	parts := make([]llm.ContentPart, 0, 1+len(attachments))
	if strings.TrimSpace(actualText) != "" {
		parts = append(parts, llm.Text(actualText))
	}
	for _, att := range attachments {
		if strings.TrimSpace(att.Path) == "" {
			continue
		}
		image, err := turn.AttachmentImageParts(att.Path, actualText)
		if err != nil {
			continue
		}
		parts = append(parts, image...)
	}
	if len(parts) == 0 {
		return ComposerSubmission{}, false
	}
	return ComposerSubmission{
		Text:        actualText,
		Parts:       parts,
		DisplayText: displayText,
		Attachments: append([]InputAttachment(nil), attachments...),
	}, true
}

func (s *streamState) commitDraftForSubmission() {
	if s == nil {
		return
	}
	// A recalled item was removed from its queue before it entered the
	// composer. Keep composer.Text empty until Enter/queue explicitly commits
	// it; otherwise an interrupted run can mistake the visible draft for an
	// automatic submission.
	if s.restoredQueuedSubmissionActive {
		return
	}
	if strings.TrimSpace(s.composer.Text) == "" {
		s.composer.Text = strings.TrimSpace(s.composer.DraftText)
	}
}

func (s *streamState) rememberRestoredQueuedSubmission(submission ComposerSubmission) {
	if s == nil {
		return
	}
	s.restoredQueuedSubmission = ComposerSubmission{
		PendingPastes: append([]PendingPaste(nil), submission.PendingPastes...),
		Text:          strings.TrimSpace(submission.Text),
		Parts:         append([]llm.ContentPart(nil), submission.Parts...),
		DisplayText:   strings.TrimSpace(submission.DisplayText),
		RawInput:      strings.TrimSpace(submission.RawInput),
		Attachments:   append([]InputAttachment(nil), submission.Attachments...),
		GoalObjective: strings.TrimSpace(submission.GoalObjective),
		SkillName:     strings.TrimSpace(submission.SkillName),
		SkillPath:     strings.TrimSpace(submission.SkillPath),
		Skills:        append([]turn.SkillSelection(nil), submission.Skills...),
	}
	s.restoredQueuedSubmissionActive = true
}

func (s *streamState) clearRestoredQueuedSubmission() {
	if s == nil {
		return
	}
	s.restoredQueuedSubmission = ComposerSubmission{}
	s.restoredQueuedSubmissionActive = false
}

func (s *streamState) restoreQueuedSubmission(submission ComposerSubmission) {
	if s == nil {
		return
	}
	s.resetComposerForActiveRunDraft()
	// DraftText is display state only. The original structured submission lives
	// in recall metadata and is selected explicitly on submit.
	s.composer.DraftText = strings.TrimSpace(submission.DisplayText)
	s.composer.Cursor = len([]rune(s.composer.DraftText))
	s.composer.Attachments = append([]InputAttachment(nil), submission.Attachments...)
	s.composer.PendingPastes = append([]PendingPaste(nil), submission.PendingPastes...)
	if s.composer.DraftText == "" {
		s.composer.DraftText = strings.TrimSpace(s.composer.Text)
		s.composer.Cursor = len([]rune(s.composer.DraftText))
	}
	s.rememberRestoredQueuedSubmission(submission)
}

// sessionQueue returns the conversation's input queue — the single
// implementation of queue semantics this surface operates. Nil when no
// session backs this state; the queue's own methods are nil-safe, so callers
// may use it unconditionally.
func (s *streamState) sessionQueue() *run.InputQueue {
	if s == nil || s.session == nil {
		return nil
	}
	return s.session.SurfaceInputQueue(s.sessionID)
}

// queueInput wraps a composer submission as the queue's record of it: the
// preview text the surface shows, the model-facing parts it steers with, and
// the submission itself as Payload so a recalled, released or restored
// message comes back whole — text, attachments, folded pastes and all.
func queueInput(submission ComposerSubmission) run.Input {
	return run.Input{
		Text:      composerSubmissionPreview(submission),
		Display:   strings.TrimSpace(submission.DisplayText),
		Parts:     append([]llm.ContentPart(nil), submission.Parts...),
		Payload:   submission,
		SkillName: strings.TrimSpace(submission.SkillName),
		SkillPath: strings.TrimSpace(submission.SkillPath),
		Skills:    runSkillSelectionsFromTurn(turnSkillSelectionsForSubmission(submission)),
	}
}

// rejectedQueueInput marks a submission as a steer the active run refused —
// an earlier failed delivery — so the turn's boundary sends it first.
func rejectedQueueInput(submission ComposerSubmission) run.Input {
	in := queueInput(submission)
	in.Rejected = true
	return in
}

// releasedSubmissions turns the entries a boundary released into the messages
// the person's next turn runs on: the ones the surface recorded, and a message
// an agent of this conversation queued with no surface record of its own, which
// runs on the words the queue holds. A peer message is not in this list — it is
// a turn of its own (parkQueuedPeerTurns).
func releasedSubmissions(inputs []run.Input) []ComposerSubmission {
	out := make([]ComposerSubmission, 0, len(inputs))
	for _, in := range inputs {
		if submission, ok := in.Payload.(ComposerSubmission); ok {
			out = append(out, submission)
			continue
		}
		if _, ok := in.Payload.(process.PeerPrompt); ok || statepkg.IsPeerOrigin(in.Origin) {
			continue
		}
		if text := strings.TrimSpace(in.Text); text != "" {
			out = append(out, ComposerSubmission{
				Text:        in.Text,
				DisplayText: in.Text,
				Parts:       append([]llm.ContentPart(nil), in.Parts...),
			})
		}
	}
	return out
}

// parkQueuedPeerTurns hands every released entry another agent wrote to the
// loop's pending peer turns: it is a wake of its own, and the idle loop runs it
// as the turn its sender was already answered for. Nothing of the person's is
// parked, and nothing is dropped. The payload keeps the sender's name when the
// producer attached one; a peer entry that carries only its origin is rebuilt
// from the words the queue holds.
func (s *streamState) parkQueuedPeerTurns(inputs []run.Input) {
	if s == nil {
		return
	}
	for _, in := range inputs {
		if prompt, ok := in.Payload.(process.PeerPrompt); ok {
			s.setPeerDue(prompt)
			continue
		}
		if statepkg.IsPeerOrigin(in.Origin) {
			s.setPeerDue(process.PeerPrompt{
				SessionID: s.sessionID,
				Text:      in.Text,
				Origin:    in.Origin,
				// A process exit note is work the conversation is owed, not a
				// letter somebody wrote it (plan 518/522 B1): rebuilt from the
				// queue alone, its origin is the only thing that still says so.
				BackgroundWork: strings.TrimSpace(in.Origin) == statepkg.MessageOriginProcess,
			})
		}
	}
}

// takeDeliveredSteers drains the steers the model has received and hands back
// the composer submissions among them, in delivery order. It is the queue's
// delivered list drained for the submission half only; takeDeliveredSteersForDisplay
// is the same drain for a caller that also renders, and drains the peer half.
func (s *streamState) takeDeliveredSteers() []ComposerSubmission {
	if s == nil {
		return nil
	}
	var submissions []ComposerSubmission
	for _, in := range s.sessionQueue().TakeDelivered() {
		if submission, ok := in.Payload.(ComposerSubmission); ok {
			submissions = append(submissions, submission)
		}
	}
	return submissions
}

// hasQueuedSteers reports whether the queue still holds steers the model has
// not received — the state Esc's interrupt-and-send exists to flush.
func (s *streamState) hasQueuedSteers() bool {
	q := s.sessionQueue()
	return q != nil && len(q.Preview().Steers) > 0
}

// takeDeliveredSteersForDisplay drains the queue's delivered list once and
// hands back both halves: the composer submissions the person typed, and the
// peer messages and delivery notes nobody typed here. The caller renders each
// half as what it is — a submission is a "you" row, a peer delivery is its own
// card — so the surface that takes them off the queue owns drawing them into
// the transcript. The submissions are also filed in the conversation's log, so
// a reload draws the same message.
func (s *streamState) takeDeliveredSteersForDisplay() ([]ComposerSubmission, []run.Input) {
	if s == nil {
		return nil, nil
	}
	var submissions []ComposerSubmission
	var peer []run.Input
	for _, in := range s.sessionQueue().TakeDelivered() {
		if submission, ok := in.Payload.(ComposerSubmission); ok {
			submissions = append(submissions, submission)
			continue
		}
		if statepkg.IsPeerOrigin(in.Origin) {
			peer = append(peer, in)
		}
	}
	if len(submissions) > 0 {
		if recorder, ok := s.session.(interface {
			recordDeliveredSteers(sessionID string, delivered []ComposerSubmission)
		}); ok {
			recorder.recordDeliveredSteers(s.sessionID, submissions)
		}
	}
	return submissions, peer
}

// releaseTUIRunID compare-and-deletes a conversation's run id once the turn's
// final delivered-steer drain has finished reading it (plan 522 A3). It is
// called exactly there — never at the dispatch boundary and never on an idle
// tick — so the drain still names the run that delivered the steers while a
// newer turn's id can never be cleared by an older turn's release. A session
// implementation that tracks no run ids is left alone.
func releaseTUIRunID(session Session, sessionID string) {
	holder, ok := session.(interface {
		currentTUIRunID(string) string
		releaseTUIRunID(string, string)
	})
	if !ok {
		return
	}
	if runID := holder.currentTUIRunID(sessionID); runID != "" {
		holder.releaseTUIRunID(sessionID, runID)
	}
}

// renderDeliveredInputCards draws the messages the model just received that
// nobody typed at this terminal: a peer message as its `↘ Received a message
// from <sender>` letter and a delivery note as its `Delivery` card — the same
// cards a resume of the conversation draws for the rows those inputs become, so
// a letter the model answered is never on screen in one form live and another
// form after a reload.
func renderDeliveredInputCards(renderer *Renderer, inputs []run.Input) {
	if renderer == nil {
		return
	}
	for _, in := range inputs {
		if card, ok := peerOriginCard(in.Origin, in.Text); ok {
			renderer.RenderFrame(Frame{
				Kind: FrameSystem, Title: card.Title, Content: card.Content,
				MarkdownBody: card.MarkdownBody, Marker: card.Marker, Final: true,
			})
		}
	}
}

// discardQueuedInput empties every queue and returns how many messages were
// discarded. Pending steers are retracted from the run's input runtime first:
// clearing only the queue would leave the runtime free to hand them to the
// model, with nothing left on this side to render them into the transcript.
// Steers already delivered cannot be retracted and are not counted — the model
// has them, so they are not lost.
func (s *streamState) discardQueuedInput() int {
	if s == nil {
		return 0
	}
	return s.sessionQueue().Discard()
}

// discardSubagentQueues empties the queued input of every subagent of this
// conversation, returning how many messages were dropped. It is the subagent
// half of discardQueuedInput: the subagents belong to the conversation being
// left, so their queues are abandoned with it rather than lingering for a view
// the reader is no longer looking at.
func (s *streamState) discardSubagentQueues(session Session) int {
	if s == nil || session == nil {
		return 0
	}
	total := 0
	for _, row := range s.agentRoster.Rows {
		if !strings.EqualFold(strings.TrimSpace(row.Kind), "subagent") {
			continue
		}
		if key := strings.TrimSpace(row.ID); key != "" {
			total += session.DiscardSubagentInput(s.sessionID, key)
		}
	}
	return total
}

func pluralizeMessages(n int) string {
	if n == 1 {
		return "1 queued message"
	}
	return fmt.Sprintf("%d queued messages", n)
}

// renderDeliveredSteerMessages renders each just-delivered steer as a user
// transcript message ("you", gray composer style) so a steer that was queued
// and then handed to the model at a tool boundary appears in history instead of
// silently vanishing from the pending preview. The queue's delivered list is
// consumed destructively, so whichever observer drains it first renders the
// messages and any other finds nothing left to render.
func renderDeliveredSteerMessages(renderer *Renderer, delivered []ComposerSubmission) {
	if renderer == nil {
		return
	}
	for _, submission := range delivered {
		if text := submissionTranscriptText(submission); text != "" {
			renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: text, Final: true, Anchor: true})
		}
	}
}

// submissionTranscriptText is what a submission looks like in history: the
// composer's display form, which keeps "[Image #1]" and "[Pasted Content N
// chars]" placeholders that Text/Parts have already stripped or expanded for the
// model. Falls back to the model-facing text only when there is no display form.
func submissionTranscriptText(submission ComposerSubmission) string {
	if text := strings.TrimSpace(submission.DisplayText); text != "" {
		return text
	}
	return strings.TrimSpace(submission.Text)
}

// restoreLatestQueuedEditableSubmission pulls the most recently queued message
// back into the composer for editing. "Most recently queued" is decided by the
// queue's shared enqueue clock, not by lane precedence: the lanes are separate
// FIFOs, so picking one of them first would recall an older message whenever
// the newest one happened to land in another. A pending steer the run already
// delivered is skipped rather than handed back editable, because it is being
// answered.
//
// The message is removed from its queue before it is restored, so clearing the
// composer afterwards cancels it rather than leaving a ghost submission behind.
func (s *streamState) restoreLatestQueuedEditableSubmission(session Session) bool {
	if s == nil {
		return false
	}
	in, ok := s.sessionQueue().Recall()
	if !ok {
		return false
	}
	submission, ok := submissionFromQueuedInput(in)
	if !ok {
		return false
	}
	s.restoreRecalledSubmission(submission)
	return true
}

func (s *streamState) restoreRecalledSubmission(submission ComposerSubmission) {
	s.restoreQueuedSubmission(submission)
	if strings.TrimSpace(s.composer.DraftText) != "" {
		s.seedReader(s.composer.DraftText, s.composer.Cursor)
	}
}

func (s *streamState) restoreDraftSubmission(submission ComposerSubmission) {
	if s == nil {
		return
	}
	s.resetComposerForActiveRunDraft()
	s.composer.DraftText = strings.TrimSpace(submission.DisplayText)
	s.composer.Cursor = len([]rune(s.composer.DraftText))
	s.composer.Attachments = append([]InputAttachment(nil), submission.Attachments...)
	s.composer.PendingPastes = append([]PendingPaste(nil), submission.PendingPastes...)
	if s.composer.DraftText == "" {
		s.composer.DraftText = strings.TrimSpace(submission.Text)
		s.composer.Cursor = len([]rune(s.composer.DraftText))
	}
	// Retain the original structured payload for an unchanged resend. Edited
	// drafts rebuild from the recovered attachment and folded-paste references.
	s.rememberRestoredQueuedSubmission(submission)
	s.holdComposer = true
	if strings.TrimSpace(s.composer.DraftText) != "" {
		s.seedReader(s.composer.DraftText, s.composer.Cursor)
	}
}

// withdrawSubmittedMessage takes a submitted message out of the conversation:
// the user card leaves the transcript, the working status stops, and the text
// — with anything queued behind it — returns to the composer as one editable
// draft. Esc reaches it through the withdrawal window, before the model has
// produced anything; a session the database refused because another live run
// owns it reaches it with the refusal, because that turn never started and
// has nothing to show for itself either.
func withdrawSubmittedMessage(session Session, renderer *Renderer, state *streamState, foreground *foregroundTurn) {
	if foreground == nil || foreground.restored {
		return
	}
	if foreground.stopStatus != nil {
		foreground.stopStatus()
	}
	renderer.FinishTransientStatus(transientSourceWorking)
	renderer.withdrawSubmission(foreground)
	state.restoreWithdrawnWork(session)
	renderComposerWithState(renderer, state)
}

// restoreWithdrawnWork recovers the withdrawn input, queued work in arrival
// order, and the newer draft as ONE editable draft. It is called immediately on
// Esc so the composer comes back without waiting for the run to drain, then
// again at the cleanup barrier to fold in anything that arrived while it
// drained.
//
// Merging rather than re-queuing is the deliberate choice. Every follow-up
// behind the withdrawn message was written as a follow-up TO it, so putting
// those back on the queue would leave them answering a message that no longer
// exists — and the recovery target is a composer, which has no way to hold
// several distinct pending turns around a hole. One draft in written order is
// the state the user can actually edit and resend.
//
// Ordinary cancellation is unchanged: it still restores the queue as a queue and
// still honours interrupt-and-send. This path is reached only by a withdrawal.
func (s *streamState) restoreWithdrawnWork(session Session) {
	foreground := s.activeForeground
	if foreground == nil {
		return
	}
	first := !foreground.restored
	// TakeAll empties the queue and retracts the pending steers from the
	// turn's runtime in the same step, ordered by the shared enqueue clock —
	// the order the user wrote them.
	all := s.sessionQueue().TakeAll()
	// A peer message was not written as a follow-up to the withdrawn message,
	// and it is not the person's to edit: it runs as its own turn instead of
	// being folded into the recovered draft (or dropped with the queue).
	s.parkQueuedPeerTurns(all)
	rest := releasedSubmissions(all)
	if !first && len(rest) == 0 {
		return
	}
	// oldest leads the merge. On the first pass that is the withdrawn message
	// itself; on a later pass it is whatever the first pass already recovered
	// into the composer, which predates everything queued since.
	var oldest []ComposerSubmission
	if first {
		original := cloneComposerSubmission(foreground.submission)
		if original.RawInput != "" {
			original.Text = original.RawInput
			original.DisplayText = original.RawInput
			original.Parts = []llm.ContentPart{llm.Text(original.RawInput)}
			original.RawInput, original.GoalObjective, original.SkillName, original.SkillPath = "", "", "", ""
			original.Skills = nil
		}
		oldest = append(oldest, original)
		foreground.restored = true
	} else if draft, ok := s.currentDraftSubmission(); ok {
		oldest = append(oldest, draft)
	}
	if first {
		// Uncommitted typing is the newest thing the user did, so it trails.
		if draft, ok := s.currentDraftSubmission(); ok {
			rest = append(rest, draft)
		}
	}
	s.submitPendingSteersAfterInterrupt = false
	s.userInterrupted = false
	s.restoreDraftSubmission(mergeComposerSubmissions(append(oldest, rest...)))
}

// currentDraftSubmission reads what the composer holds without committing it —
// the interrupted-turn path uses it to fold the visible draft into the work it
// restores. It must apply the same recall semantics as the submit path: a
// recalled message deliberately leaves composer.Text empty (so an interrupt
// cannot auto-submit it), so building straight from the composer would report
// "nothing here" and the interrupt would then overwrite the draft with the rest
// of the restored queue, losing the recalled message outright.
func (s *streamState) currentDraftSubmission() (ComposerSubmission, bool) {
	if s == nil {
		return ComposerSubmission{}, false
	}
	composer := s.composer
	hold := s.holdComposer
	submission, ok := s.submissionFromCurrentDraft()
	s.composer = composer
	s.holdComposer = hold
	return submission, ok
}

// submissionFromCurrentDraft explicitly commits a recalled draft. An unchanged
// recall returns the original structured payload; an edited recall is rebuilt
// from the current composer state. Empty text and attachments cancel cleanly.
func (s *streamState) submissionFromCurrentDraft() (ComposerSubmission, bool) {
	if s == nil {
		return ComposerSubmission{}, false
	}
	if s.restoredQueuedSubmissionActive {
		original := s.restoredQueuedSubmission
		display := buildComposerDisplayText(s.composer.DraftText, s.composer.PendingPastes, s.composer.Attachments)
		if strings.TrimSpace(display) == strings.TrimSpace(original.DisplayText) &&
			inputAttachmentsEqual(s.composer.Attachments, original.Attachments) {
			return cloneComposerSubmission(original), len(original.Parts) > 0
		}
		// The recalled item was edited. Build a new payload from the edited
		// draft, explicitly committing its text for this user action only.
		if strings.TrimSpace(s.composer.Text) == "" {
			s.composer.Text = strings.TrimSpace(s.composer.DraftText)
		}
	}
	composer := s.composer
	s.commitDraftForSubmission()
	submission, ok := s.composerSubmission()
	s.composer = composer
	return submission, ok
}

// acceptInlineSlashEnter accepts the highlighted skill when Enter is pressed
// with the inline picker open on the draft's current token. The line was not
// submitted; the composer keeps editing with "/<skill> " inserted.
func (s *streamState) acceptInlineSlashEnter(session Session, line string) bool {
	if s == nil {
		return false
	}
	o := s.composer.SlashOverlay
	if o == nil || !o.Inline || !o.Active || len(o.Visible) == 0 {
		return false
	}
	if strings.TrimSpace(line) != strings.TrimSpace(s.composer.DraftText) {
		return false
	}
	draft, cursor, ok := s.composer.AcceptSlashSelection()
	if !ok {
		return false
	}
	s.composer.DraftText = draft
	s.composer.Cursor = composerCursorClamp(draft, cursor)
	s.composer.HandleDraftUpdate(draft, session)
	s.seedReader(draft, cursor)
	return true
}

func cloneComposerSubmission(in ComposerSubmission) ComposerSubmission {
	in.PendingPastes = append([]PendingPaste(nil), in.PendingPastes...)
	in.Parts = append([]llm.ContentPart(nil), in.Parts...)
	in.Attachments = append([]InputAttachment(nil), in.Attachments...)
	in.Skills = append([]turn.SkillSelection(nil), in.Skills...)
	return in
}

func inputAttachmentsEqual(a, b []InputAttachment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// resetComposerForActiveRunDraft puts the composer back to an empty draft.
// It does not touch the raw reader's line buffer: a path whose text has left the
// composer without the reader emptying itself must reseed it — see
// resetComposerAfterQueue.
func (s *streamState) resetComposerForActiveRunDraft() {
	if s == nil {
		return
	}
	s.composer.Text = ""
	s.composer.DraftText = ""
	s.composer.Cursor = 0
	s.composer.PendingPastes = nil
	s.composer.Attachments = nil
	s.composer.SlashOverlay = nil
	// Both pickers are derived from the draft and the cursor, and the draft just
	// left the composer: clearing one of them is what left an @ menu hanging over
	// an empty composer.
	s.composer.MentionOverlay = nil
	s.holdComposer = false
	s.clearHistoryBrowse()
	s.clearRestoredQueuedSubmission()
	// The composer left the idle-empty state the ghost belongs to: whatever it
	// now holds (a submission, a restored queue) is the reader's own text, so
	// the offer must not survive it and reappear over an empty draft later.
	s.suggestion = ""
	s.suggestionDismissed = false
}

// resetComposerAfterQueue clears the composer once its text has left for a
// queue, and reseeds the raw reader with the empty draft in the same breath.
// The reader owns the other half of the composer text: a submitted line (Enter)
// is emptied by the reader itself, but the queue key (Tab) only publishes the
// hotkey and keeps its buffer, so a queue path that reset the surface state
// alone left the queued text in the reader — the next caret request (a click on
// the composer) or keystroke then republished it as a draft, and the queued
// message reappeared in the composer while still queued.
func (s *streamState) resetComposerAfterQueue() {
	if s == nil {
		return
	}
	s.resetComposerForActiveRunDraft()
	s.seedReader("", 0)
}

// renumberImagePlaceholders shifts a submission's "[Image #N]" markers by offset
// so they address the merged attachment list instead of the submission's own.
// One Replacer pass, so a rewritten marker is never re-matched by a later pair.
func renumberImagePlaceholders(display string, offset int, count int) string {
	if offset <= 0 || count <= 0 || display == "" {
		return display
	}
	pairs := make([]string, 0, 2*count)
	for i := 0; i < count; i++ {
		pairs = append(pairs, imageAttachmentPlaceholder(i), imageAttachmentPlaceholder(offset+i))
	}
	return strings.NewReplacer(pairs...).Replace(display)
}

func mergeComposerSubmissions(items []ComposerSubmission) ComposerSubmission {
	if len(items) == 0 {
		return ComposerSubmission{}
	}
	if len(items) == 1 {
		return items[0]
	}
	var displayParts []string
	var textParts []string
	var rawParts []string
	merged := ComposerSubmission{
		Parts:       make([]llm.ContentPart, 0),
		Attachments: make([]InputAttachment, 0),
	}
	skillSeen := make(map[string]struct{})
	for _, item := range items {
		if strings.TrimSpace(item.Text) != "" {
			textParts = append(textParts, strings.TrimSpace(item.Text))
		}
		if strings.TrimSpace(item.DisplayText) != "" {
			// Each item numbered its own placeholders from #1, so concatenating
			// display texts verbatim yields several "[Image #1]" and no "[Image
			// #2]". The composer resolves attachments by placeholder index, so
			// syncAttachmentsWithDraft would then drop every attachment past the
			// first as soon as the merged draft is edited. Renumber against the
			// merged attachment list instead.
			display := renumberImagePlaceholders(strings.TrimSpace(item.DisplayText), len(merged.Attachments), len(item.Attachments))
			// Folded pastes also have per-submission names. Rename in one pass,
			// longest first, so same-sized pastes remain independently editable.
			pastes := append([]PendingPaste(nil), item.PendingPastes...)
			sort.SliceStable(pastes, func(i, j int) bool { return len(pastes[i].Placeholder) > len(pastes[j].Placeholder) })
			var replacements []string
			for _, paste := range pastes {
				if paste.Placeholder == "" {
					continue
				}
				old := paste.Placeholder
				paste.Placeholder = nextLargePastePlaceholderForCount(len([]rune(paste.Content)), merged.PendingPastes)
				merged.PendingPastes = append(merged.PendingPastes, paste)
				replacements = append(replacements, old, paste.Placeholder)
			}
			if len(replacements) > 0 {
				display = strings.NewReplacer(replacements...).Replace(display)
			}
			displayParts = append(displayParts, display)
		}
		if strings.TrimSpace(item.RawInput) != "" {
			rawParts = append(rawParts, strings.TrimSpace(item.RawInput))
		}
		// A turn carries at most one goal objective, so keep the first. Explicit
		// skills merge across all items in appearance order, deduplicated by
		// lowercase name, so merging queued/rejected input never drops an extra
		// skill. The single SkillName/SkillPath pair still keeps the first
		// non-empty pair for legacy single-skill readers. Slash commands are
		// expanded before queueing, so the structured payload has to survive.
		if merged.GoalObjective == "" && strings.TrimSpace(item.GoalObjective) != "" {
			merged.GoalObjective = strings.TrimSpace(item.GoalObjective)
		}
		if merged.SkillName == "" && strings.TrimSpace(item.SkillName) != "" {
			merged.SkillName = strings.TrimSpace(item.SkillName)
			merged.SkillPath = strings.TrimSpace(item.SkillPath)
		}
		for _, sel := range turnSkillSelectionsForSubmission(item) {
			key := strings.ToLower(sel.Name)
			if _, dup := skillSeen[key]; dup {
				continue
			}
			skillSeen[key] = struct{}{}
			merged.Skills = append(merged.Skills, sel)
		}
		merged.Attachments = append(merged.Attachments, item.Attachments...)
	}
	merged.Text = strings.Join(textParts, "\n\n")
	merged.DisplayText = strings.Join(displayParts, "\n")
	merged.RawInput = strings.Join(rawParts, "\n")
	if merged.Text != "" {
		merged.Parts = append(merged.Parts, llm.Text(merged.Text))
	}
	for _, att := range merged.Attachments {
		if strings.TrimSpace(att.Path) == "" {
			continue
		}
		image, err := turn.AttachmentImageParts(att.Path, merged.Text)
		if err != nil {
			continue
		}
		merged.Parts = append(merged.Parts, image...)
	}
	return merged
}

// renderComposerWithState renders the composer plus any active slash overlay
// rows by translating SlashOverlay state into ComposerRenderState. Falls back
// to the legacy single-line composer render when the overlay is nil. Also
// keeps the slashOverlayActive atomic gate in sync with the live overlay so
// the raw reader routes arrow keys to overlay nav vs. history nav correctly.
// suggestionGhost is the next-step offer the idle composer may draw: only the
// conversation's own view, only an empty draft, only while no turn owns the
// keys, and only until the reader types over it.
func (s *streamState) suggestionGhost() string {
	if s == nil || s.suggestion == "" || s.suggestionDismissed {
		return ""
	}
	if s.composerView != "" || s.activeForeground != nil || s.agentRosterFocused {
		return ""
	}
	if strings.TrimSpace(s.composer.DraftText) != "" {
		return ""
	}
	return s.suggestion
}

// dismissSuggestion hides the offer for good because the reader started typing.
func (s *streamState) dismissSuggestion() {
	if s == nil {
		return
	}
	s.suggestion = ""
	s.suggestionDismissed = true
	// The engine stops generating too, so a prediction already in flight cannot
	// land and repaint the ghost the reader just typed over.
	if c, ok := s.session.(suggestionController); ok {
		c.DismissSuggestion(s.sessionID)
	}
}

// acceptSuggestionIntoDraft fills the composer with the offer without sending
// it: Tab / Right hand the reader a draft to edit, exactly as the ghost promises.
func (s *streamState) acceptSuggestionIntoDraft(session Session, renderer *Renderer) bool {
	ghost := s.suggestionGhost()
	if ghost == "" {
		return false
	}
	cursor := len([]rune(ghost))
	s.composer.DraftText = ghost
	s.composer.Cursor = composerCursorClamp(ghost, cursor)
	s.composer.HandleDraftUpdate(ghost, session)
	s.seedReader(ghost, cursor)
	s.suggestion = ""
	// Taking the offer is an acceptance: the engine clears its unused-offer
	// backoff, so generation resumes every turn (CC's onTabOnEmpty).
	if c, ok := s.session.(suggestionController); ok {
		c.AcceptSuggestion(s.sessionID)
	}
	renderComposerWithState(renderer, s)
	return true
}

func renderComposerWithState(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil {
		return
	}
	// The composer belongs to whichever view is on screen: repainting it is the
	// natural moment to move the per-view draft and the view's own footer gauge
	// (plan 007 §2). It is a no-op while the view has not changed.
	state.syncComposerToView(renderer)
	// A subagent's view takes input only while that subagent has an execution
	// running. An idle subagent is the dispatching agent's again — it takes no
	// messages (run.ErrSubagentNotRunning) — so its view draws no input box, the
	// raw reader accepts no edits, and anything typed there before it went idle
	// moves to the conversation's composer rather than being stranded.
	idle := state.composerReadOnlyView(renderer)
	composerReadOnly.Store(idle != "")
	if idle != "" {
		if draft, ok := state.currentDraftSubmission(); ok {
			state.resetComposerAfterQueue()
			returnToMainComposer(renderer, state, idle, []ComposerSubmission{draft})
		}
	}
	overlay := state.composer.SlashOverlay
	mentionOv := state.composer.MentionOverlay
	// A picker holds the keyboard only while it has rows to offer: with no
	// candidates it just says so, and ↑/↓/Tab belong to history and follow-up
	// again. It also stops suppressing the empty-draft echo on Enter, which is
	// what left a dead menu over the empty composer.
	slashOverlayActive.Store(overlay != nil && overlay.Active && len(overlay.Visible) > 0)
	mentionOverlayActive.Store(mentionOv != nil && mentionOv.Active && len(mentionOv.Visible) > 0)
	// Queue recall is handled by explicit modified key sequences; no global
	// bare-Up queue gate is maintained.
	rosterActive := agentRosterOperable(state.agentRoster, idle == "")
	if !rosterActive {
		// Guards against stale focus if the subagent finishes mid-navigation,
		// and against a view that takes no input keeping the keyboard on a
		// roster it does not paint.
		state.agentRosterFocused = false
	}
	agentRosterActive.Store(rosterActive)
	agentRosterFocused.Store(state.agentRosterFocused)
	// The stop key is armed with the draft on screen now: the raw reader stops
	// on x only while its line still equals it (see agentRosterStopArmed).
	var rosterStopArmed *string
	if state.agentRosterFocused && rosterActive {
		if row, ok := renderer.RosterCursorRow(state.agentRoster); ok && strings.EqualFold(strings.TrimSpace(row.Kind), "subagent") {
			draft := state.composer.DraftText
			rosterStopArmed = &draft
		}
	}
	agentRosterStopArmed.Store(rosterStopArmed)
	// The ghost and the accept gate live only in the bare idle composer: an open
	// slash or mention menu owns Tab/Right for its own acceptance first.
	ghost := state.suggestionGhost()
	if (overlay != nil && overlay.Active) || (mentionOv != nil && mentionOv.Active) {
		ghost = ""
	}
	suggestionAcceptActive.Store(ghost != "")
	if overlay == nil || !overlay.Active {
		var hint string
		if overlay != nil && overlay.HintCommand != nil && showArgumentHint(state.composer.DraftText, overlay.HintCommand) {
			hint = overlay.HintCommand.ArgumentHint
		}
		var rows []OverlayRow
		if mentionOv != nil && mentionOv.Active {
			rows = overlayRowsFromMention(mentionOv)
		}
		cursor := state.composerDisplayCursor()
		renderer.RenderComposerState(ComposerRenderState{
			Text:            state.composerDisplay(),
			Cursor:          &cursor,
			PendingInput:    state.composerPendingInputPreview(),
			AgentRoster:     state.agentRoster,
			RosterFocused:   state.agentRosterFocused,
			ArgumentHint:    hint,
			SuggestionGhost: ghost,
			OverlayRows:     rows,
			ReadOnly:        idle != "",
		})
		return
	}
	menu := slashMenuPanel(overlay)
	cursor := state.composerDisplayCursor()
	renderer.RenderComposerState(ComposerRenderState{
		Text:          state.composerDisplay(),
		Cursor:        &cursor,
		PendingInput:  state.composerPendingInputPreview(),
		AgentRoster:   state.agentRoster,
		RosterFocused: state.agentRosterFocused,
		SlashMenu:     &menu,
		ReadOnly:      idle != "",
	})
}

// slashMenuPanel is the slash menu as a slash panel under the composer: the
// built-in commands and the skills, each group under its heading, every
// command's description in one column beside the names.
func slashMenuPanel(o *SlashOverlay) slashPanel {
	b := newPanelBuilder()
	if o == nil || len(o.Visible) == 0 {
		// No rows to offer: ↑/↓/Tab have gone back to history and follow-up (see
		// the gates in renderComposerWithState), so the panel only has Enter (run
		// this line as a command) and Esc (close the panel, keep the draft) left.
		b.hint("Enter to run Esc to close")
		b.text(panelIndent, "No matching commands", nil)
		return b.panel()
	}
	b.hint("↑/↓ to navigate Tab to complete Enter to run Esc to close")
	nameWidth := 0
	for _, cmd := range o.Visible {
		nameWidth = max(nameWidth, runewidth.StringWidth("/"+cmd.Name))
	}
	group := ""
	for i, cmd := range o.Visible {
		if g := slashGroupOf(cmd); g != group {
			b.group(g)
			group = g
		}
		name := "/" + cmd.Name
		lead := name + strings.Repeat(" ", nameWidth-runewidth.StringWidth(name)+2)
		b.selectable(i == o.SelectedIdx, lead, strings.TrimSpace(cmd.Description))
	}
	return b.panel()
}

func (s *streamState) appendPaste(content string) {
	if s == nil {
		return
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	content = sanitizeTerminalInputText(content)
	if content == "" {
		return
	}
	s.agentRosterFocused = false
	// Paste invalidates slash overlay: text no longer starts with bare "/".
	s.composer.SlashOverlay = nil
	if shouldFoldLargePaste(content) {
		s.nextPasteID++
		placeholder := nextLargePastePlaceholderForCount(len([]rune(content)), s.composer.PendingPastes)
		s.composer.PendingPastes = append(s.composer.PendingPastes, PendingPaste{
			ID:          fmt.Sprintf("paste-%d", s.nextPasteID),
			Content:     content,
			Placeholder: placeholder,
		})
		// Insert the placeholder into the editable draft like image
		// attachments do: syncPendingPastesWithDraft drops any pending paste
		// whose placeholder is missing from the draft, so a placeholder that
		// lives only in PendingPastes would not survive the next draft event.
		line, cursor := insertRunesAtCursor([]rune(s.composer.DraftText), s.composer.Cursor, []rune(placeholder))
		s.composer.Text = ""
		s.composer.DraftText = string(line)
		s.composer.Cursor = cursor
		s.holdComposer = true
		s.seedReader(s.composer.DraftText, s.composer.Cursor)
		return
	}
	if strings.TrimSpace(s.composer.DraftText) == "" {
		s.composer.DraftText = content
		s.composer.Text = content
		s.composer.Cursor = len([]rune(s.composer.DraftText))
		s.holdComposer = true
		s.seedReader(s.composer.DraftText, s.composer.Cursor)
		return
	}
	line, cursor := insertRunesAtCursor([]rune(s.composer.DraftText), s.composer.Cursor, []rune(content))
	draft := string(line)
	s.composer.DraftText = draft
	s.composer.Text = draft
	s.composer.Cursor = cursor
	if s.composer.Cursor > len([]rune(draft)) {
		s.composer.Cursor = len([]rune(draft))
	}
	s.holdComposer = true
	s.seedReader(s.composer.DraftText, s.composer.Cursor)
}

// prepareHistoryDraft restores the non-text composer state associated with an
// arrow-key history item. The raw input buffer only contains its visible
// placeholders, so attachments and folded paste bodies must travel alongside
// the draft. When Down returns to the user's original draft, restore the
// metadata that was present before history browsing began.
func (s *streamState) prepareHistoryDraft(ev inputEvent, draft string) {
	if s == nil {
		return
	}
	if ev.historyNavigation {
		if ev.historyIndex >= 0 {
			if !s.composer.HistoryBrowsing {
				s.historyDraftAttachments = append([]InputAttachment(nil), s.composer.Attachments...)
				s.historyDraftPastes = append([]PendingPaste(nil), s.composer.PendingPastes...)
			}
			s.composer.HistoryBrowsing = true
			s.composer.Attachments = append([]InputAttachment(nil), ev.historyEntry.Attachments...)
			s.composer.PendingPastes = append([]PendingPaste(nil), ev.historyEntry.PendingPastes...)
			return
		}
		if s.composer.HistoryBrowsing {
			s.composer.Attachments = append([]InputAttachment(nil), s.historyDraftAttachments...)
			s.composer.PendingPastes = append([]PendingPaste(nil), s.historyDraftPastes...)
		}
		s.clearHistoryBrowse()
		return
	}
	// Cursor-only draft events do not leave history browsing. Actual editing
	// does, and subsequent sync calls prune metadata whose placeholder was
	// deleted by that edit.
	if s.composer.HistoryBrowsing && draft != s.composer.DraftText {
		s.clearHistoryBrowse()
	}
}

func (s *streamState) enrichSubmittedInputHistory(ev inputEvent) {
	if s == nil || !ev.historyEntryRecorded || ev.historyIndex < 0 {
		return
	}
	enrichRawInputHistory(s.inputHistoryStore, ev.historyIndex, rawInputHistoryEntry{
		Text:          ev.line,
		Attachments:   append([]InputAttachment(nil), s.composer.Attachments...),
		PendingPastes: append([]PendingPaste(nil), s.composer.PendingPastes...),
	})
}

// seedReader replaces the raw reader's line buffer with the composer's draft.
// The reader drops its history position whenever it is reseeded, so the
// composer's history browse ends with it: left running, HistoryBrowsing would
// keep the pickers shut over a draft that is no longer a recall until the next
// edit, and the stashed metadata could never be restored — Down no longer
// reaches the original draft. Every reseed from the composer goes through here.
func (s *streamState) seedReader(text string, cursor int) {
	s.clearHistoryBrowse()
	seedInteractiveInput(text, cursor)
}

func (s *streamState) clearHistoryBrowse() {
	if s == nil {
		return
	}
	s.composer.HistoryBrowsing = false
	s.historyDraftAttachments = nil
	s.historyDraftPastes = nil
}

func (s *streamState) syncPendingPastesWithDraft(draft string) {
	if s == nil || len(s.composer.PendingPastes) == 0 {
		return
	}
	draft = strings.TrimSpace(draft)
	if draft == "" {
		s.composer.PendingPastes = nil
		return
	}
	pastes := s.composer.PendingPastes
	for len(pastes) > 0 {
		placeholder := strings.TrimSpace(pastes[len(pastes)-1].Placeholder)
		if placeholder == "" {
			pastes = pastes[:len(pastes)-1]
			continue
		}
		if strings.Contains(draft, placeholder) {
			break
		}
		pastes = pastes[:len(pastes)-1]
	}
	s.composer.PendingPastes = pastes
}

func (s *streamState) syncAttachmentsWithDraft(draft string) {
	if s == nil || len(s.composer.Attachments) == 0 {
		return
	}
	draft = strings.TrimSpace(draft)
	if draft == "" {
		s.composer.Attachments = nil
		return
	}
	attachments := s.composer.Attachments
	for len(attachments) > 0 {
		if strings.Contains(draft, imageAttachmentPlaceholder(len(attachments)-1)) {
			break
		}
		attachments = attachments[:len(attachments)-1]
	}
	s.composer.Attachments = attachments
}

// applyMentionAcceptance installs an accepted mention into the composer. An
// image selection is attached rather than named, so its placeholder lands
// exactly where the token it replaced used to be.
func (s *streamState) applyMentionAcceptance(acc MentionAcceptance) {
	if s == nil {
		return
	}
	s.composer.DraftText = acc.Draft
	s.composer.Cursor = composerCursorClamp(acc.Draft, acc.Cursor)
	if strings.TrimSpace(acc.ImagePath) != "" {
		s.appendImageAttachment(InputAttachment{
			Path:  acc.ImagePath,
			Label: filepath.Base(acc.ImagePath),
		})
		return
	}
	s.seedReader(s.composer.DraftText, s.composer.Cursor)
}

func (s *streamState) appendImageAttachment(att InputAttachment) string {
	if s == nil {
		return ""
	}
	s.agentRosterFocused = false
	s.composer.SlashOverlay = nil
	s.composer.Attachments = append(s.composer.Attachments, att)
	placeholder := imageAttachmentPlaceholder(len(s.composer.Attachments) - 1)
	line, cursor := insertRunesAtCursor([]rune(s.composer.DraftText), s.composer.Cursor, []rune(placeholder))
	s.composer.Text = ""
	s.composer.DraftText = string(line)
	s.composer.Cursor = cursor
	s.holdComposer = true
	s.seedReader(s.composer.DraftText, s.composer.Cursor)
	return placeholder
}

// awaitInputOrSignal blocks until the reader does something, processing
// notifications while it waits. wake, when non-nil, is asked after each
// notification whether the loop has work of its own now — a continuation whose
// wait just ended — and a true answer returns an inputEventWake.
func awaitInputOrSignal(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), wake func() bool) (inputEvent, bool, error) {
	for {
		// Drain any pending event before checking notifications so that user
		// input is never starved by a burst of streaming-token notifications.
		select {
		case item, ok := <-events:
			if !ok {
				return inputEvent{}, false, nil
			}
			if item.kind == inputEventDone {
				if err := item.err; err != nil && !errors.Is(err, io.EOF) {
					return inputEvent{}, false, err
				}
				return inputEvent{}, false, nil
			}
			return item, true, nil
		default:
		}
		select {
		case <-ctx.Done():
			return inputEvent{}, false, nil
		case <-sigCh:
			return inputEvent{kind: inputEventHotkey, hotkey: hotkeyInterrupt}, true, nil
		case item, ok := <-events:
			if !ok {
				return inputEvent{}, false, nil
			}
			if item.kind == inputEventDone {
				if err := item.err; err != nil && !errors.Is(err, io.EOF) {
					return inputEvent{}, false, err
				}
				return inputEvent{}, false, nil
			}
			return item, true, nil
		case m := <-notifyCh:
			if processNotify != nil {
				processNotify(m)
			}
			if wake != nil && wake() {
				return inputEvent{kind: inputEventWake}, true, nil
			}
			continue
		}
	}
}

// drainNotifications processes all immediately-available notifications without
// blocking. Used at the top of each idle-loop iteration to flush notifications
// that arrived while the loop was busy with other work (rendering, slash
// commands, etc.).
func drainNotifications(notifyCh <-chan any, processNotify func(any)) {
	if notifyCh == nil || processNotify == nil {
		return
	}
	for {
		select {
		case m, ok := <-notifyCh:
			if !ok {
				return
			}
			processNotify(m)
		default:
			return
		}
	}
}

type runTurnDisposition string

const (
	runTurnCompleted   runTurnDisposition = "completed"
	runTurnInterrupted runTurnDisposition = "interrupted"
	runTurnCancelled   runTurnDisposition = "cancelled"
	runTurnWithdrawn   runTurnDisposition = "withdrawn"
)

// runTurnWithSkill drives one agent turn. resetCtrlCOnEntry normalizes the
// Ctrl+C cancel/quit escalation sequence at the start of the turn: true for
// every direct caller (a freshly started turn, isolated from whatever came
// before) and for a fresh user-initiated submission via
// executeComposerSubmission. It must be false only for a turn that
// executeComposerSubmission starts as an automatic continuation
// (preserveComposer true - a queued/pending submission replayed by
// nextAutomaticSubmission right after the previous turn ended), because that
// continuation is not a new user action: resetting there would silently
// discard cancel/quit progress the user already built up with Ctrl+C,
// forcing the escalation to restart from "cancel" on every chained turn and
// making sustained Ctrl+C presses unable to ever reach "quit".
func runTurnWithSkill(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, line string, displayText string, rawInput string, attachments []InputAttachment, goalObjective string, skillName string, skillPath string, skills []turn.SkillSelection, clipboard ClipboardImageReader, cmds *commandController, turnWorkedStatus *string, resetCtrlCOnEntry bool) (runTurnDisposition, error) {
	return runTurnWithDispatch(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, line, displayText, rawInput, attachments, goalObjective, skillName, skillPath, skills, nil, clipboard, cmds, turnWorkedStatus, resetCtrlCOnEntry)
}

// turnDispatch runs one turn's submission. It is a parameter because one kind of
// turn is not a sub-
// mission the conversation parses: a peer message goes to the conversation's
// turn as the envelope it is (plan 196 §3.5). Everything else about running a
// turn — the foreground record, cancellation, streaming, the worked line — is
// the same for both, so both come through here.
type turnDispatch func(ctx context.Context, session Session) error

// runTurnWithDispatch is runTurnWithSkill with the dispatch itself supplied.
func runTurnWithDispatch(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, line string, displayText string, rawInput string, attachments []InputAttachment, goalObjective string, skillName string, skillPath string, skills []turn.SkillSelection, dispatch turnDispatch, clipboard ClipboardImageReader, cmds *commandController, turnWorkedStatus *string, resetCtrlCOnEntry bool) (runTurnDisposition, error) {
	errCh := make(chan error, 1)
	ctxDone := ctx.Done()
	signalInterrupted := false
	sessionID := state.sessionID
	if state != nil {
		if resetCtrlCOnEntry {
			state.resetActiveRunCtrlCSequence()
		}
		state.activeRunCtrlCCancelNoReplay = false
		state.userInterrupted = false
		state.submitPendingSteersAfterInterrupt = false
		// Record whether this turn is a user shell command so input arriving
		// during it is queued rather than steered. A line carrying an image is a
		// plain message even when its chip-stripped text begins "!" (the composer
		// classified it as text), so it is not a shell turn.
		state.activeRunIsUserShell = strings.HasPrefix(strings.TrimSpace(line), "!") && len(attachments) == 0
	}
	if state != nil {
		renderComposerWithState(renderer, state)
	}
	// The footer names the model this turn runs on, and a turn is exactly when
	// that answer can have moved without this surface seeing it: another
	// surface's /model wrote the conversation's row. Repaint it here, from the
	// same resolution the request below will carry, so the line the user reads
	// while the turn runs cannot name a model the turn does not go to.
	refreshSessionFooter(renderer, session, sessionID)
	stopStatus := renderer.StartTimedTransientStatus(transientSourceWorking, workingStatusFormatter(tracker.SnapshotActiveRun))
	// Animate the terminal window/tab title for the duration of the turn,
	// mirroring the transient "Working" line. On exit, settle back to the
	// static session title — refreshed, because a first turn generates it.
	if state != nil && state.titleAnimator != nil {
		turnTitle := sessionTitleForTurn(ctx, session, sessionID, line)
		state.titleAnimator.Animate(turnTitle)
		defer func() {
			// Look the stored title up on a context this turn's own withdrawal
			// cannot close, and never settle back onto the provisional title
			// derived from a message that was withdrawn: the store has just
			// released the name that message gave the session, and the window
			// title is the last place it would otherwise survive.
			if t := lookupSessionTitle(context.WithoutCancel(ctx), session, sessionID); t != "" {
				turnTitle = t
			} else if foregroundTurnFrom(ctx).isWithdrawn() {
				turnTitle = ""
			}
			state.titleAnimator.Settle(turnTitle)
		}()
	}
	statusStopped := false
	stopStatusOnce := func() {
		if !statusStopped {
			statusStopped = true
			stopStatus("")
		}
	}
	defer func() {
		renderer.FinishTransientStatus(transientSourceWorking)
		// A turn is also when a session without a model row gains one: the
		// run entry adopts the most recently used model for a new session, or
		// writes the actually-used one for an older one (D9a). The footer was
		// repainted at submission from the pre-turn answer; repaint from the
		// row the turn just wrote so it names what the next turn runs on.
		refreshSessionFooter(renderer, session, sessionID)
	}()
	defer stopStatusOnce()
	foreground := foregroundTurnFrom(ctx)
	if foreground != nil {
		foreground.stopStatus = stopStatusOnce
	}
	go func() {
		// A line carrying an image is a plain message, not a shell command, even
		// when its chip-stripped text begins "!": the composer classified it as
		// text. Let it dispatch as an ordinary turn (the surface's own "!" gate
		// applies the same attachment guard) instead of dropping the image.
		if strings.HasPrefix(strings.TrimSpace(line), "!") && len(attachments) == 0 {
			errCh <- session.RunSurfaceShellCommand(ctx, sessionID, "tui", line)
			return
		}
		if dispatch != nil {
			err := dispatch(ctx, session)
			foreground.finish()
			errCh <- err
			return
		}
		err := session.DispatchSurfaceTurn(ctx, turn.TurnSubmission{
			SessionID:     sessionID,
			Channel:       "tui",
			UserText:      line,
			DisplayText:   "",
			RawInput:      rawInput,
			Attachments:   attachments,
			GoalObjective: goalObjective,
			SkillName:     skillName,
			SkillPath:     skillPath,
			Skills:        skills,
			// The draft led with an image chip: the composer classified it as a
			// plain message, so the surface must not re-read the chip-stripped
			// text as a command even when it now begins "/" or "!".
			LeadingImageChip: draftLeadsWithImageChip(displayText, attachments),
			// ChatSession returns runtime failures to this loop and leaves display
			// ownership here, avoiding a duplicate asynchronous MsgKindError.
			CallerRendersReturnedError: true,
		})
		foreground.finish()
		errCh <- err
	}()
	for {
		// Drain pending user input before notifications so that keyboard
		// and mouse events are never starved by streaming-token traffic.
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			dispatchActiveRunInput(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, ev, cmds)
			if state != nil && state.quitRequested {
				// A repeated Ctrl+C asks the TUI to quit, but DispatchSurfaceTurn
				// still owns the cancellation cleanup that persists streamed text,
				// reasoning, and completed tool messages. Stop accepting input and
				// wait for that goroutine to return before allowing the session DB
				// to close.
				events = nil
				continue
			}
			if state != nil {
				renderComposerWithState(renderer, state)
			}
			continue
		default:
		}
		select {
		case <-ctxDone:
			// Context shutdown is also a persistence barrier. The dispatch
			// cancellation branch writes its partial transcript synchronously,
			// so never abandon the dispatch goroutine here.
			ctxDone = nil
			if foreground.isWithdrawn() {
				continue
			}
			signalInterrupted = true
			if session.CancelActiveRun() {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: interruptStoppedRunLine})
			}
			continue
		case <-sigCh:
			signalInterrupted = true
			if session.CancelActiveRun() {
				if state != nil {
					state.markUserInterrupt()
					if state.hasQueuedSteers() {
						state.markSubmitPendingSteersAfterInterrupt()
					}
				}
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: interruptStoppedRunLine})
			}
			// As with keyboard Esc/Ctrl+C, wait for DispatchSurfaceTurn to
			// finish its durable cancellation cleanup before returning.
			sigCh = nil
			continue
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			dispatchActiveRunInput(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, ev, cmds)
			if state != nil && state.quitRequested {
				events = nil
				continue
			}
			if state != nil {
				renderComposerWithState(renderer, state)
			}
		case m, ok := <-notifyCh:
			if !ok {
				notifyCh = nil
				continue
			}
			// Stop the animated "Working" ticker as soon as the run ends so it
			// cannot repaint over the "Worked for" status that is about to be
			// rendered by processNotify.
			if ended, ok := m.(RunEndedMsg); ok && (ended.turn == nil || ended.turn == foreground) {
				stopStatusOnce()
			}
			processNotify(m)
		case err := <-errCh:
			// The turn has returned. Its notifications — the closing
			// "Worked for" line above all — are still travelling: they cross
			// the session's dispatcher and the surface queue's pump, while
			// this return came straight over a channel. Settle them first,
			// so the drain below reads a queue that already holds every one
			// of them and the loop cannot hand the turn over with its last
			// line still in flight — the line the next turn's first row must
			// follow, not precede.
			settleRunNotifications(ctx, state)
			events = drainActiveRunEvents(ctx, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, cmds)
			if errors.Is(err, statepkg.ErrSessionBusy) {
				// The database refused the session: another live process owns
				// its turn. This turn never started — there is no run to
				// report the end of — so the message is taken back the way Esc
				// takes one back, and the person is told the sentence instead
				// of an error block.
				withdrawSubmittedMessage(session, renderer, state, foreground)
				renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "session busy", Content: err.Error(), Final: true})
				return runTurnWithdrawn, nil
			}
			if foreground.isWithdrawn() {
				state.restoreWithdrawnWork(session)
				if err != nil && !errors.Is(err, context.Canceled) {
					renderer.PrintError(err)
				}
				renderComposerWithState(renderer, state)
				return runTurnWithdrawn, nil
			}
			// Last drain while the run's input runtime is still observable. A
			// steer delivered at the final tool boundary may still sit on the
			// queue's delivered list if its notification has not been consumed
			// yet; leaving it there makes the turn-boundary handler treat an
			// answered message as undelivered and resubmit it, so the model sees
			// it twice.
			deliveries, peers := state.takeDeliveredSteersForDisplay()
			renderDeliveredInputCards(renderer, peers)
			renderDeliveredSteerMessages(renderer, deliveries)
			// The drain above has finished naming the run that delivered the
			// steers, so the conversation's run id is released now by
			// (session, run) compare-and-delete (plan 522 A3). It is never
			// cleared at the dispatch boundary or on an idle tick: the drain
			// runs after the dispatch returned and still belongs to that run.
			releaseTUIRunID(session, state.sessionID)
			if state != nil {
				renderComposerWithState(renderer, state)
			}
			interrupted := state != nil && state.consumeUserInterrupt()
			cancelledNoReplay := state != nil && state.consumeActiveRunCtrlCCancelNoReplay()
			quitRequested := state != nil && state.quitRequested
			if err != nil && errors.Is(err, context.Canceled) {
				if cancelledNoReplay || quitRequested {
					return runTurnCancelled, nil
				}
				return runTurnInterrupted, nil
			}
			if err != nil {
				// An explicit skill load that failed already showed its own Skill
				// failure card before the first LLM request; a generic error card
				// would repeat the same news twice.
				var skillLoadErr *run.ExplicitSkillLoadError
				if errors.As(err, &skillLoadErr) {
					return runTurnCompleted, nil
				}
				// ChatSession delegates returned runtime errors to tui via
				// TurnSubmission.CallerRendersReturnedError. Generic Session
				// implementations and preflight failures also land here, so this
				// remains the single terminal-side fallback.
				renderer.PrintError(err)
			}
			// The run's cancellation error is swallowed downstream (surfaces as a
			// nil error), so a user-initiated cancel with queued steers must be
			// reported as interrupted here to resubmit them rather than completed
			// (which discards them).
			if interrupted && err == nil {
				return runTurnInterrupted, nil
			}
			if cancelledNoReplay && err == nil {
				return runTurnCancelled, nil
			}
			if quitRequested {
				return runTurnCancelled, nil
			}
			if signalInterrupted {
				return runTurnInterrupted, nil
			}
			return runTurnCompleted, nil
		}
	}
}

func executeComposerSubmission(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, submission ComposerSubmission, clipboard ClipboardImageReader, cmds *commandController, preserveComposer bool, turnWorkedStatus *string) (runTurnDisposition, error) {
	// The turn may have entered or left Plan mode; the footer follows.
	defer syncPlanModeIndicator(renderer, state)
	if turnWorkedStatus != nil {
		*turnWorkedStatus = ""
	}
	actualText := strings.TrimSpace(llm.TextWithoutImageSourceNotes(submission.Parts))
	displayText := submission.DisplayText
	attachments := append([]InputAttachment(nil), submission.Attachments...)
	var foreground *foregroundTurn
	// A user shell command is not a model turn and gets no foreground. An
	// image-bearing line whose chip-stripped text begins "!" is a plain message
	// (the composer classified it as text), so it gets one like any other turn.
	isUserShell := strings.HasPrefix(strings.TrimSpace(actualText), "!") && len(attachments) == 0
	if !isUserShell {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		foreground = &foregroundTurn{cancel: cancel, submission: cloneComposerSubmission(submission)}
		ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)
	}
	state.activeForeground = foreground
	defer func() { state.activeForeground = nil }()
	if !preserveComposer {
		state.resetComposerForActiveRunDraft()
	}
	renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: displayText, Final: true, turn: foreground, Anchor: true})
	// preserveComposer marks an automatically chained continuation (a
	// queued/pending submission nextAutomaticSubmission replays right after
	// the previous turn ended) rather than a fresh user action, so it must
	// not reset the Ctrl+C escalation sequence - see the comment on
	// runTurnWithSkill's resetCtrlCOnEntry parameter.
	return runTurnWithSkill(ctx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state, actualText, displayText, submission.RawInput, attachments, submission.GoalObjective, submission.SkillName, submission.SkillPath, turnSkillSelectionsForSubmission(submission), clipboard, cmds, turnWorkedStatus, !preserveComposer)
}

// peerTurnDispatcher is the optional half of Session that runs a peer message as
// a turn of its conversation without parsing it. Optional, so a surface without
// an engine behind it (tests, replay) need not grow a method it would stub.
//
// The origin is the prompt's own — "peer" for a letter, "peer_status" for a
// delivery note this process wrote — and it is carried rather than assumed: the
// row the turn leaves behind is what a resume replays, and a note stored as a
// letter replays as one, wrapper and all (plan 420).
type peerTurnDispatcher interface {
	DispatchPeerTurn(ctx context.Context, sessionID, envelope, origin string) error
}

// executePeerTurn runs one peer message as a turn of the conversation on screen.
// It is executeComposerSubmission's counterpart for a message nobody typed here:
// the transcript line says where the message came from, and the dispatch goes
// straight to the conversation's turn — no slash command, no skill reference, no
// attachment is read out of the envelope.
func executePeerTurn(ctx context.Context, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, prompt process.PeerPrompt, clipboard ClipboardImageReader, cmds *commandController, turnWorkedStatus *string) (runTurnDisposition, error) {
	dispatcher, ok := session.(peerTurnDispatcher)
	if !ok {
		return runTurnCompleted, nil
	}
	defer syncPlanModeIndicator(renderer, state)
	if turnWorkedStatus != nil {
		*turnWorkedStatus = ""
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel}
	ctx = context.WithValue(ctx, foregroundTurnKey{}, foreground)
	state.activeForeground = foreground
	defer func() { state.activeForeground = nil }()
	// The line names the sender: the reader is looking at a conversation that
	// started talking to someone else's session, and the row must not read as
	// something they typed. A peer message and its delivery note draw the card
	// they replay as (peerOriginCard), so the live transcript and a resume of
	// it never show the same message two different ways.
	frame := Frame{Kind: FrameUser, Title: "peer", Content: prompt.Text, Final: true, turn: foreground}
	if card, ok := peerOriginCard(prompt.Origin, prompt.Text); ok {
		frame = Frame{
			Kind: FrameSystem, Title: card.Title, Content: card.Content,
			MarkdownBody: card.MarkdownBody, Marker: card.Marker, Final: true,
		}
	} else if name := strings.TrimSpace(prompt.FromName); name != "" {
		frame.Title = "peer " + name
	}
	renderer.RenderFrame(frame)
	sessionID, envelope := strings.TrimSpace(prompt.SessionID), prompt.Text
	dispatch := func(ctx context.Context, session Session) error {
		return dispatcher.DispatchPeerTurn(ctx, sessionID, envelope, prompt.Origin)
	}
	return runTurnWithDispatch(ctx, nil, events, notifyCh, processNotify, session, renderer, tracker, state, envelope, "", "", nil, "", "", "", nil, dispatch, clipboard, cmds, turnWorkedStatus, false)
}

func drainActiveRunEvents(ctx context.Context, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, clipboard ClipboardImageReader, cmds *commandController) <-chan inputEvent {
	if events == nil && notifyCh == nil {
		return nil
	}
	// The queue's idle channel is taken once: a Push after the queue went
	// quiet reopens it, and the drain's question is about what was pushed
	// before the turn returned, not about what comes later.
	idle := runQueueIdle(state)
	if notifyCh == nil {
		idle = nil
	}
	for {
		select {
		case m, ok := <-notifyCh:
			if !ok {
				notifyCh = nil
				continue
			}
			if processNotify != nil {
				processNotify(m)
			}
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			if ev.kind == inputEventDone {
				return nil
			}
			if ev.kind == inputEventMouseWheel {
				// Coalesce consecutive wheel events so a fast scroll burst
				// triggers one viewport repaint instead of one per event.
				wheel := ev
				flush := func() {
					handleActiveRunInput(ctx, session, renderer, tracker, state, clipboard, wheel, cmds)
				}
			coalesceWheel:
				for {
					select {
					case ev2, ok2 := <-events:
						if !ok2 || ev2.kind == inputEventDone {
							flush()
							return nil
						}
						if ev2.kind == inputEventMouseWheel {
							ev2.wheelDelta += wheel.wheelDelta
							wheel = ev2
							continue
						}
						flush()
						dispatchActiveRunInput(ctx, nil, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, ev2, cmds)
						break coalesceWheel
					default:
						flush()
						break coalesceWheel
					}
				}
			} else {
				dispatchActiveRunInput(ctx, nil, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, ev, cmds)
			}
		default:
			// Nothing on either channel right now. Without a queue to ask,
			// that is the end of the drain. With one, it may only be the gap
			// before the pump hands over what it still holds — so the loop
			// waits, reading the channel (which is also what frees a pump
			// blocked on a full one) until the queue says it is quiet, and
			// takes one last look for the item the pump handed over last.
			// The turn's closing notification is thus never left for the
			// next turn to render after its own first row.
			if idle == nil {
				return events
			}
			if queueIdle(idle) {
				// The queue is already quiet; the pump's last hand-over may
				// still be sitting on the channel, so look once more.
				select {
				case m, ok := <-notifyCh:
					if ok && processNotify != nil {
						processNotify(m)
					}
				default:
				}
				return events
			}
			select {
			case m, ok := <-notifyCh:
				if !ok {
					notifyCh = nil
					continue
				}
				if processNotify != nil {
					processNotify(m)
				}
			case ev, ok := <-events:
				if !ok {
					return nil
				}
				if ev.kind == inputEventDone {
					return nil
				}
				dispatchActiveRunInput(ctx, nil, events, notifyCh, processNotify, session, renderer, tracker, state, clipboard, ev, cmds)
			case <-idle:
				select {
				case m, ok := <-notifyCh:
					if ok && processNotify != nil {
						processNotify(m)
					}
				default:
				}
				return events
			case <-ctx.Done():
				return events
			}
		}
	}
}

// queueIdle reports whether the surface queue has closed its idle channel.
func queueIdle(idle <-chan struct{}) bool {
	select {
	case <-idle:
		return true
	default:
		return false
	}
}

// settleRunNotifications waits for the finished turn's session worker to hand
// its notifications to the surface queue, when the surface has one to wait
// for. A loop driven without that queue (tests) has nothing to settle.
// attachedRunPollInterval is how often an adopted turn asks whether the run it
// attached to is still going. The run has its own executor and its end arrives
// as notifications; this is only the loop's way to notice the executor is gone.
var attachedRunPollInterval = 100 * time.Millisecond

// attachedRunWaiter is the optional half of Session that adopts a run already
// going for the conversation on screen (plan 522 B3). A surface with no
// controller behind it (tests, replay) simply does not have it.
type attachedRunWaiter interface {
	// LiveRunFor reports the run still executing for the conversation, when it
	// is running rather than parked on an approval.
	LiveRunFor(sessionID string) (runID string, ok bool)
	// WaitForLiveRun blocks until that run is no longer running, starting
	// nothing of its own.
	WaitForLiveRun(ctx context.Context, sessionID, runID string) error
}

// parkedApprovalReasker is the optional half of Session that puts a
// conversation's parked approval back on screen when the reader returns to it.
type parkedApprovalReasker interface {
	resumeParkedApproval(ctx context.Context, sessionID string)
}

// adoptLiveConversationRun attaches the idle loop to a run this process is
// still executing for the conversation on screen (plan 522 B3). A conversation
// switched back to may have kept working while it was off screen; the run has
// its executor already, so nothing is started here — the loop brings back what
// the reader needs to see and do: the Working line, the run's event drain, and
// Esc / Ctrl+C reaching this conversation's run through the same cancel the
// on-screen turns use. It returns when the run ends.
//
// The adoption and the worker that started the run are idempotent together: the
// only thing this emits is the loop's own Working/run-end handling for a run
// whose run-end has not been rendered in this conversation, and the worker's
// close-out owns the transcript row either way.
func adoptLiveConversationRun(ctx context.Context, sigCh <-chan os.Signal, events <-chan inputEvent, notifyCh <-chan any, processNotify func(any), session Session, renderer *Renderer, tracker *Tracker, state *streamState, clipboard ClipboardImageReader, cmds *commandController, turnWorkedStatus *string) error {
	if state == nil || session == nil || strings.TrimSpace(state.sessionID) == "" {
		return nil
	}
	waiter, ok := session.(attachedRunWaiter)
	if !ok {
		return nil
	}
	runID, live := waiter.LiveRunFor(state.sessionID)
	if !live || runID == "" {
		return nil
	}
	sessionID := state.sessionID
	adoptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	foreground := &foregroundTurn{cancel: cancel, adopted: true}
	adoptCtx = context.WithValue(adoptCtx, foregroundTurnKey{}, foreground)
	state.activeForeground = foreground
	defer func() { state.activeForeground = nil }()
	dispatch := func(ctx context.Context, _ Session) error {
		return waiter.WaitForLiveRun(ctx, sessionID, runID)
	}
	_, err := runTurnWithDispatch(adoptCtx, sigCh, events, notifyCh, processNotify, session, renderer, tracker, state,
		"", "", "", nil, "", "", "", nil, dispatch, clipboard, cmds, turnWorkedStatus, false)
	return err
}

// adoptSwitchedApprovals re-asks, on the conversation a switch just brought on
// screen, the approval its turn parked while it ran off screen (plan 522
// B2/B3). The question, the answer and the continuation are the ones a turn
// runs — the same surface approval loop — so an answer resumes through the
// shared resume path inside the conversation's Foreground slot.
func adoptSwitchedApprovals(ctx context.Context, state *streamState) {
	if state == nil || state.session == nil {
		return
	}
	reask, ok := state.session.(parkedApprovalReasker)
	if !ok {
		return
	}
	sid := strings.TrimSpace(state.sessionID)
	if sid == "" {
		return
	}
	go reask.resumeParkedApproval(ctx, sid)
}

// uiNotificationScopeProvider is the optional half of Session that names the
// conversation the notification being delivered belongs to (plan 522 B2).
type uiNotificationScopeProvider interface {
	CurrentUINotificationSession() string
}

// scopedUINotification stamps one UI message with the conversation the surface
// is delivering it for, when it can name one. A surface without the half (a
// test double) passes the message through untouched.
func scopedUINotification(session Session, m any) any {
	if _, stamped := m.(sessionScopedUIMsg); stamped {
		return m
	}
	provider, ok := session.(uiNotificationScopeProvider)
	if !ok {
		return m
	}
	sid := strings.TrimSpace(provider.CurrentUINotificationSession())
	if sid == "" {
		return m
	}
	return sessionScopedUIMsg{SessionID: sid, Msg: m}
}

// consumeSessionScopedUIMsg unwraps one queued UI message for the conversation
// on screen, reporting false when the message belongs to another one (plan 522
// B2). It is the consumer-time half of the session filter: the stamp was
// written when the message was produced and is checked here, where the answer
// to "which conversation is on screen" is the current one. A message with no
// stamp is consumed as it always was.
func consumeSessionScopedUIMsg(m any, showingSessionID string) (any, bool) {
	scoped, ok := m.(sessionScopedUIMsg)
	if !ok {
		return m, true
	}
	if sid := strings.TrimSpace(scoped.SessionID); sid != "" && !sameSessionID(sid, showingSessionID) {
		return nil, false
	}
	return scoped.Msg, true
}

func settleRunNotifications(ctx context.Context, state *streamState) {
	if state == nil || state.flushNotifications == nil {
		return
	}
	state.flushNotifications(ctx)
}

// runQueueIdle hands back the surface queue's idle channel for the drain, or
// nil when the loop has no queue to wait on.
func runQueueIdle(state *streamState) <-chan struct{} {
	if state == nil || state.idleNotifications == nil {
		return nil
	}
	return state.idleNotifications()
}

// nextAutomaticSubmission decides what follows a turn that just ended, by
// asking the conversation's queue how the turn ended. The queue owns the
// ordering — which messages merge into the next turn, which go back to the
// composer — so this function only merges what the engine listed and submits
// or restores it. A peer message another session wrote is neither: it is
// parked for a turn of its own (the loop runs it once the queue is idle), so
// it is never drawn as something the person typed and never dropped.
func nextAutomaticSubmission(state *streamState, disposition runTurnDisposition) (ComposerSubmission, bool) {
	if state == nil || state.quitRequested || disposition == runTurnWithdrawn {
		return ComposerSubmission{}, false
	}
	// A pending modal selection (session switch, permissions, skill, model) has
	// not been applied yet, so draining the queue now would run a turn against
	// settings the user is still choosing.
	if state.suppressQueueAutosend {
		return ComposerSubmission{}, false
	}
	q := state.sessionQueue()
	switch disposition {
	case runTurnInterrupted, runTurnCancelled:
		// When the interrupt was issued precisely to flush the steers queued
		// behind it ("esc to interrupt and send immediately"), those steers are
		// merged and submitted as one fresh turn. Everything else about an
		// interrupted boundary restores work into the composer instead.
		if state.consumeSubmitPendingSteersAfterInterrupt() && disposition == runTurnInterrupted {
			if send, _ := q.Next(run.BoundaryInterruptToSend); len(send) > 0 {
				state.parkQueuedPeerTurns(send)
				if merged := mergeComposerSubmissions(releasedSubmissions(send)); len(merged.Parts) > 0 {
					return merged, true
				}
			}
		}
		_, restore := q.Next(run.BoundaryInterrupted)
		state.parkQueuedPeerTurns(restore)
		items := releasedSubmissions(restore)
		// The visible composer draft is the newest thing the user wrote, so it
		// trails the restored work.
		if current, ok := state.currentDraftSubmission(); ok {
			items = append(items, current)
		}
		if merged := mergeComposerSubmissions(items); len(merged.Parts) > 0 {
			state.restoreDraftSubmission(merged)
		}
		return ComposerSubmission{}, false
	case runTurnCompleted:
		// Rejected steers are an earlier failed delivery, so they go first;
		// then the steers the ended turn never delivered; then the first
		// queued follow-up. One batch per call: the caller keeps calling at
		// each completed boundary until the queue is empty.
		send, _ := q.Next(run.BoundaryCompleted)
		if len(send) > 0 {
			state.parkQueuedPeerTurns(send)
			if merged := mergeComposerSubmissions(releasedSubmissions(send)); len(merged.Parts) > 0 {
				return merged, true
			}
		}
		return ComposerSubmission{}, false
	}
	return ComposerSubmission{}, false
}

func postTurnCompletionNotification(out io.Writer, disposition runTurnDisposition, terminalFocused bool, submission ComposerSubmission) bool {
	if out == nil || disposition != runTurnCompleted || terminalFocused {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(llm.TextContent(submission.Parts...)), "!") {
		return false
	}
	_, err := io.WriteString(out, "\x07")
	return err == nil
}

// updateTerminalFocus follows the terminal's focus reports (CSI I / CSI O).
// Besides the state they carry, gaining focus is the one signal a terminal
// gives for having just re-exposed its window, so the screen is repainted from
// a blank display then.
//
// Re-exposure is when a terminal can hand back pixels it filled from its own
// damaged backing store rather than from our bytes. macOS Terminal.app, on a
// tab or window switch, paints the rects it repaints with its window background
// (a light grey, not the profile background), which then shows through every
// cell that carries no background of its own — an empty spacer row between the
// live status line and the composer card, say — and through the strip outside
// the character grid. Nothing in our stream can paint those cells, and the
// shadow still calls them current, so a band left like that stays on screen for
// as long as that row's bytes do not change: the reported "white bar under the
// agent roster", which survived every later tab switch. Erasing the display and
// writing every row again refills those rects with the profile background.
func (s *streamState) updateTerminalFocus(ev inputEvent, renderer *Renderer) bool {
	if s == nil {
		return false
	}
	switch ev.kind {
	case inputEventFocusGained:
		s.terminalFocused = true
		s.clipboardWatch.SetFocused(true)
		renderer.ForceRepaint()
		return true
	case inputEventFocusLost:
		s.terminalFocused = false
		s.clipboardWatch.SetFocused(false)
		return true
	default:
		return false
	}
}

func printResumeHint(out io.Writer, sessionID string) {
	if out == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	_, _ = fmt.Fprintln(out, "Resume this session with:")
	_, _ = fmt.Fprintln(out, "forebrain resume "+sid)
}

// mcpStartupWatcher is the session-side half of the MCP status path: it records
// one runner's MCP startup against the conversation that is open. Looked up on
// the concrete session for the same reason as the skipper below.
type mcpStartupWatcher interface {
	WatchMCPStartup(sessionID string)
}

// conversationRuntimeBinder is the session half that brings a conversation's
// runtime up: its project's runner, built when it does not exist yet.
type conversationRuntimeBinder interface {
	BindConversationRuntime(ctx context.Context, sessionID string) error
}

// launchProjectAdopter is the session half that registers the launch directory
// as a project. The startup flow calls it only after the folder is trusted (or
// carried a decision already): choosing Quit at the trust question leaves no
// record behind.
type launchProjectAdopter interface {
	AdoptLaunchProject(ctx context.Context) error
}

// batchProjectViewer is the session half of the batch viewer (plan 152):
// whether the launch project is a batch project, and which execution the
// terminal opens with. A surface whose project type means something else — a
// gateway session serving many conversations — simply does not implement it.
type batchProjectViewer interface {
	BatchProject(ctx context.Context) bool
	LatestBatchExecution(ctx context.Context) string
}

// openLatestBatchExecution puts the terminal on the newest thing a batch
// project did — the latest execution of its most recently updated task — by the
// same switch /resume performs, history included. A batch project with no task
// yet has nothing to show, so the screen keeps its empty welcome and says so.
//
// The viewer is read-only from here on: the footer says so, and the submission
// path refuses everything but the whitelisted commands.
//
// It reports whether it took over the launch conversation. A switch brings the
// target conversation's runtime up itself, so the startup sequence starts the
// launch conversation's runtime only when nothing was taken over.
func openLatestBatchExecution(ctx context.Context, session Session, cmds *commandController, renderer *Renderer, state *streamState, tracker *Tracker) bool {
	viewer, ok := session.(batchProjectViewer)
	if !ok || state == nil || !viewer.BatchProject(ctx) {
		return false
	}
	renderer.SetBatchReadOnly(true)
	sid := strings.TrimSpace(viewer.LatestBatchExecution(ctx))
	if sid == "" {
		renderer.RenderFrame(Frame{
			Kind:    FrameSystem,
			Title:   "batch",
			Content: "No tasks yet in this batch project. Create one in the web project space; this screen only replays them.",
			Final:   true,
		})
		return false
	}
	switched, _, _ := switchStreamSession(ctx, state, renderer, tracker, sid)
	if !switched {
		return false
	}
	cmds.printSessionResumeContext(sid)
	return true
}

// startupQuestions asks, once the TUI is on screen, everything the first
// conversation depends on, in the order that makes each step safe: whether the
// launch folder may be worked in (until it is answered the environment stands
// on "not decided" — a read-only sandbox — and nothing the folder declares has
// run), the folder's registration as a project (a fresh launch only; a folder
// its operator quit on is never registered), the project's servers, and the
// conversation's runtime — its project runner is built last, reading the trust
// decision this sequence just recorded. An error ends the launch; ErrCancelled
// is the trust question's Quit.
//
// A batch project's viewer opens on the newest execution right after the
// folder is registered (plan 152): nothing is typed into it here, so there is
// no launch conversation to wait for.
func startupQuestions(ctx context.Context, opts Options, cmds *commandController, renderer *Renderer, state *streamState, tracker *Tracker) error {
	if quit, err := askWorkspaceTrust(cmds, renderer); quit {
		if err != nil {
			return err
		}
		return ErrCancelled
	}
	sessionID := ""
	if state != nil {
		sessionID = strings.TrimSpace(state.sessionID)
	}
	// The launch folder becomes a project only now, after it was trusted (or
	// carried a decision already): a folder its operator quit on is never
	// registered. A resumed session already adopted its project through
	// ResumeOnLaunchProject before the TUI opened.
	openedBatchViewer := false
	if strings.TrimSpace(opts.InitialSessionID) == "" {
		if a, ok := opts.Session.(launchProjectAdopter); ok {
			if err := a.AdoptLaunchProject(ctx); err != nil {
				return err
			}
			openedBatchViewer = openLatestBatchExecution(ctx, opts.Session, cmds, renderer, state, tracker)
		}
	}
	// The project's servers are asked about on one panel: the answer comes
	// before the project runner is built, so the servers allowed here are in
	// at its first startup.
	askProjectServers(cmds, renderer)
	// The conversation's runtime comes up last, strictly after the notify sink
	// exists: the MCP watch's subscription replays the runner's current state,
	// and a replay delivered before there is anywhere to deliver it is a status
	// line that simply never appears. A batch switch already brought its own
	// conversation's runtime up.
	if !openedBatchViewer {
		startConversationRuntime(ctx, opts.Session, renderer, sessionID)
	}
	return nil
}

// startConversationRuntime binds the conversation to its project's runner and
// points the MCP status line at that runner. A bind that fails is reported and
// the surface carries on: the conversation's first turn reports the same
// failure through RunnerForTurn.
func startConversationRuntime(ctx context.Context, session Session, renderer *Renderer, sessionID string) {
	if b, ok := session.(conversationRuntimeBinder); ok {
		if err := b.BindConversationRuntime(ctx, sessionID); err != nil && renderer != nil {
			renderer.PrintError(err)
		}
	}
	if w, ok := session.(mcpStartupWatcher); ok {
		w.WatchMCPStartup(sessionID)
	}
}

// mcpStartupSkipper is the optional half of the MCP ready barrier: cancelling
// the servers the run can do without. A surface that does not offer the skip (a
// gateway session, which shares its runner with other sessions) simply does not
// implement it.
type mcpStartupSkipper interface {
	SkipOptionalMCPStartup() bool
}

// mcpStatusLine owns the MCP startup status line for one terminal.
//
// The line is installed as a timed source rather than as fixed text because its
// two halves change on different clocks: the servers change when one of them
// settles, and the elapsed time changes continuously. Installing the rendered
// text on each status message froze the clock at whatever it read when the last
// server moved.
//
// apply runs only on the main loop, so stop needs no lock; snapshot and
// progress are read by the formatter on the renderer's paint goroutine, so they
// do.
type mcpStatusLine struct {
	mu       sync.Mutex
	snapshot run.MCPSnapshot
	progress run.MCPStartupProgress
	stop     func(finalText string)
}

// apply takes one status message: it starts the line when a startup is in
// flight and ends it when the generation settles.
func (l *mcpStatusLine) apply(renderer *Renderer, msg MCPStatusMsg) {
	if l == nil || renderer == nil {
		return
	}
	l.mu.Lock()
	l.snapshot, l.progress = msg.Snapshot, msg.Progress
	l.mu.Unlock()
	if msg.Progress.InFlight > 0 {
		if l.stop == nil {
			l.stop = renderer.StartTimedTransientStatus(transientSourceMCP, l.render)
		}
		return
	}
	if l.stop != nil {
		l.stop("")
		l.stop = nil
	}
	renderer.FinishTransientStatus(transientSourceMCP)
}

// render is the formatter the renderer evaluates on every paint. The elapsed
// time it reports is the generation's, not the line's: a line installed a
// second late must not restart the clock the reader is watching.
func (l *mcpStatusLine) render(time.Duration, int, string) string {
	l.mu.Lock()
	snapshot, progress := l.snapshot, l.progress
	l.mu.Unlock()
	return mcpStartupStatusText(progress, snapshot)
}

// mcpStartupStatusText renders the MCP startup line, or "" when there is
// nothing to say.
//
// It names the servers that are still connecting rather than only counting
// them: the reader is waiting on a specific server — the one they just added,
// usually — and a bare "2/3" does not tell them which one is slow. The skip
// hint is offered only when there is something to skip: with only required
// servers left, Escape cannot do what the line would be promising, so promising
// it would be worse than saying nothing.
func mcpStartupStatusText(progress run.MCPStartupProgress, snapshot run.MCPSnapshot) string {
	if progress.InFlight <= 0 {
		return ""
	}
	parts := make([]string, 0, 4)
	parts = append(parts, fmt.Sprintf("mcp %d/%d", progress.Settled(), progress.Total))
	names := make([]string, 0, 2)
	for _, rec := range snapshot.Servers {
		if rec.ConnStatus == mcp.ConnStatusConnecting {
			names = append(names, rec.Name)
		}
		if len(names) == 2 {
			break
		}
	}
	if len(names) > 0 {
		line := strings.Join(names, ", ")
		if progress.InFlight > len(names) {
			line += fmt.Sprintf(" +%d", progress.InFlight-len(names))
		}
		parts = append(parts, "connecting "+line)
	} else {
		parts = append(parts, "connecting")
	}
	if !progress.StartedAt.IsZero() {
		parts = append(parts, formatWorkingElapsed(time.Since(progress.StartedAt)))
	}
	if progress.CanSkipOptional() {
		parts = append(parts, "esc to skip")
	}
	return strings.Join(parts, " ")
}

// workingStatusFormatter renders the conversation's live status line: the clock
// of the turn the user is waiting on, that Escape interrupts it, and the run's
// counters.
//
// It says nothing inside a subagent's view. The transcript on screen there is
// that agent's work, not the conversation's, and the two agree about nothing:
// they started at different moments and spent different amounts. The subagents'
// own line (agentWorkingStatusFormatter) is what that view shows, from a source
// whose lifetime is theirs.
func workingStatusFormatter(counterSnapshot func() Counters) transientStatusFormatter {
	return func(elapsed time.Duration, tick int, view string) string {
		if strings.TrimSpace(view) != "" {
			return ""
		}
		counters := Counters{}
		if counterSnapshot != nil {
			counters = counterSnapshot()
		}
		if counters.Retry.Active() {
			return transportRetryStatusLine(tick, counters.Retry, time.Now())
		}
		working := "Working"
		switch {
		case counters.GoalEvaluating:
			working = fmt.Sprintf("Checking whether the goal is met after round %d", counters.GoalRound)
		case counters.GoalRound > 0:
			working = fmt.Sprintf("Working toward the goal round %d", counters.GoalRound)
		}
		title := transientSpinnerFrame(tick) + " " + working + " (" + formatWorkingElapsed(elapsed) + " • esc to interrupt)"
		if c := formatWorkingCounters(counters); c != "" {
			title += " " + c
		}
		return title
	}
}

// agentWorkingStatusFormatter renders one subagent's live status line, in that
// subagent's own view: its own clock and, when it runs one, its own checklist.
// The interrupt hint is dropped because Escape returns to the conversation from
// a subagent view rather than cancelling anything.
//
// A finished subagent shows no line at all: the "Worked for" status that closed
// its own transcript is the last word on it, and a line that kept counting
// would contradict it. Neither does one the user paused: it is waiting for
// them, not working, and its view already says so.
//
// In the conversation it says nothing: a running subagent is not what the
// reader of the conversation's transcript is waiting on, and the turn's own
// line (workingStatusFormatter) is the answer there.
func agentWorkingStatusFormatter(agentSnapshot func(string) (AgentRunSnapshot, bool)) transientStatusFormatter {
	return func(elapsed time.Duration, tick int, view string) string {
		view = strings.TrimSpace(view)
		if view == "" || agentSnapshot == nil {
			return ""
		}
		snap, ok := agentSnapshot(view)
		if !ok || snap.Ended || snap.Paused {
			return ""
		}
		if snap.Counters.Retry.Active() {
			return transportRetryStatusLine(tick, snap.Counters.Retry, time.Now())
		}
		title := transientSpinnerFrame(tick) + " Working (" + formatWorkingElapsed(snap.Elapsed) + ")"
		if counters := formatWorkingCounters(snap.Counters); counters != "" {
			title += " " + counters
		}
		return title
	}
}

// agentWorkingLine owns the subagents' live Working line. Its lifetime is the
// subagents' own executions — never the conversation's turn.
//
// One line used to serve both views, installed for the length of a turn: that
// bound was invisible while a subagent ran inside the turn that dispatched it,
// and wrong the moment the turn ended first, because the conversation's own
// ending deleted the subagent's line out from under a view that was still
// working. The turn installing or stopping its own line therefore says nothing
// about this one; only the subagents' lifecycle does, which is why every
// lifecycle notification syncs it.
type agentWorkingLine struct {
	stop func(finalText string)
}

// sync starts the subagents' line while any of them is running and stops it
// once the last one ends or pauses.
func (l *agentWorkingLine) sync(renderer *Renderer, tracker *Tracker) {
	if l == nil || renderer == nil || tracker == nil {
		return
	}
	if tracker.HasActiveAgentRun() {
		if l.stop == nil {
			l.stop = renderer.StartTimedTransientStatus(transientSourceAgentWorking,
				agentWorkingStatusFormatter(tracker.SnapshotAgentRun))
		}
		return
	}
	if l.stop != nil {
		l.stop("")
		l.stop = nil
	}
	renderer.FinishTransientStatus(transientSourceAgentWorking)
}

// transportRetryStatusLine renders the Working line while a network retry is
// pending: the reason, the countdown to the next attempt and the attempt
// counter. The reason is generic on every attempt — API error when the
// provider answered with an HTTP status, Network error when the transport
// itself died. The transport's own sentence (method, URL, socket address) is
// never shown here; the error the turn ends with keeps it.
func transportRetryStatusLine(tick int, s TransportRetryStatus, now time.Time) string {
	reason := "Network error"
	if s.Status > 0 {
		reason = "API error"
	}
	return transientSpinnerFrame(tick) + " " + reason + " Retrying in " + formatRetryCountdown(s.Deadline.Sub(now)) +
		" attempt " + strconv.Itoa(s.Retry) + "/" + strconv.Itoa(s.Total)
}

// formatRetryCountdown renders a remaining wait rounded up to the second:
// "8s" under a minute, "1m 05s" under five minutes, then only the largest
// unit. The minute band spells its seconds the way every other duration
// does; the larger bands stay coarse on purpose — the line ticks, and a
// countdown that counts its own seconds down to zero is noise.
func formatRetryCountdown(remaining time.Duration) string {
	if remaining < 0 {
		remaining = 0
	}
	secs := int(math.Ceil(remaining.Seconds()))
	switch {
	case secs < 60:
		return strconv.Itoa(secs) + "s"
	case secs < 300:
		return strconv.Itoa(secs/60) + "m " + fmt.Sprintf("%02ds", secs%60)
	case secs >= 86400:
		return strconv.Itoa(secs/86400) + "d"
	case secs >= 3600:
		return strconv.Itoa(secs/3600) + "h"
	default:
		return strconv.Itoa(secs/60) + "m"
	}
}

func formatWorkingCounters(c Counters) string {
	// The counters report the checklist and nothing else: ☑N/M progress. The
	// ☑ (U+2611) is plain standard Unicode — every terminal renders it with its
	// default text style and no font ships with the binary. Token spend and
	// tool/agent counts are tracked but no longer painted.
	if c.PlanTotal <= 0 {
		return ""
	}
	progress := "☑" + strconv.Itoa(c.PlanDone) + "/" + strconv.Itoa(c.PlanTotal)
	return progress
}

func formatTokensCompact(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	if n < 10000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	if n < 1000000 {
		return strconv.Itoa(n/1000) + "k"
	}
	// M tier for context windows and budgets at or above one million tokens;
	// trailing zeros are trimmed so 1,000,000 renders as "1M", 1,050,000 as "1.05M".
	m := fmt.Sprintf("%.2f", float64(n)/1e6)
	m = strings.TrimRight(m, "0")
	return strings.TrimRight(m, ".") + "M"
}

func handleActiveRunInput(ctx context.Context, session Session, renderer *Renderer, tracker *Tracker, state *streamState, clipboard ClipboardImageReader, ev inputEvent, cmds *commandController) {
	if state.updateTerminalFocus(ev, renderer) {
		return
	}
	if copySelectionOnHotkey(renderer, ev) {
		return
	}
	// A slash panel opened during the run is the key target exactly as it is
	// between runs: keys drive the panel — Esc and Ctrl+C close it rather than
	// interrupt the run — while the run keeps streaming above it. Mouse events
	// stay with the renderer, which scrolls a tall panel under the wheel.
	if state.panel != nil && !isMouseInputEvent(ev) {
		if handleUIPanelKey(renderer, state, ev) {
			drawUIPanel(renderer, state)
		} else {
			closeUIPanel(renderer, state)
		}
		return
	}
	// Drain steers the run has already delivered before acting on or rendering
	// the queue, so editing/resubmitting operates on what is genuinely pending.
	// This can observe a delivery before its notification reaches the loop, so
	// it owns moving those steers into the transcript too.
	deliveries, peers := state.takeDeliveredSteersForDisplay()
	renderDeliveredInputCards(renderer, peers)
	renderDeliveredSteerMessages(renderer, deliveries)
	// Shift+Left is decoded by the raw reader; bare Up remains history
	// navigation.
	switch ev.kind {
	case inputEventMouseClick, inputEventMousePress, inputEventMouseDrag,
		inputEventMouseRelease, inputEventMouseMove, inputEventMouseWheel:
		state.handleMouse(renderer, ev)
	case inputEventDraft:
		state.resetActiveRunCtrlCSequence()
		draft, cursor := sanitizeTerminalDraft(ev.draft, ev.cursor)
		state.releaseRosterFocusForEdit(draft, cursor)
		state.prepareHistoryDraft(ev, draft)
		state.syncPendingPastesWithDraft(draft)
		state.syncAttachmentsWithDraft(draft)
		state.composer.Cursor = composerCursorClamp(draft, cursor)
		state.composer.HandleDraftUpdate(draft, session)
		if state.holdComposer {
			state.holdComposer = false
			// Clear composer.Text (do NOT set it to the draft). The idle
			// loop's top reads composer.Text and auto-submits any non-empty
			// value as a new turn when the run ends. Setting it to the draft
			// here would auto-submit text the user typed during the run but
			// never submitted with Enter. The draft survives in DraftText
			// and the raw reader's line buffer (seeded by appendPaste /
			// appendImageAttachment), so Enter still submits the full text
			// via inputEventLine, which overwrites composer.Text with
			// ev.line. Mirrors the idle-path draft handler (line ~508).
			state.composer.Text = ""
		}
	case inputEventLine:
		state.resetActiveRunCtrlCSequence()
		state.enrichSubmittedInputHistory(ev)
		text := ev.line
		if state.agentRosterFocused {
			if state.handleAgentRosterLineInput(session, renderer, tracker, strings.TrimSpace(text)) {
				return
			}
		}
		if acc, ok := state.composer.AcceptMentionSelection(); ok {
			state.applyMentionAcceptance(acc)
			return
		}
		if strings.TrimSpace(text) == "" {
			return
		}
		commandText := strings.TrimSpace(text)
		if state.acceptInlineSlashEnter(session, text) {
			renderComposerWithState(renderer, state)
			return
		}
		if overlay := state.composer.SlashOverlay; overlay != nil && overlay.Active && !overlay.Inline &&
			len(overlay.Visible) > 0 && strings.HasPrefix(strings.TrimSpace(text), "/") {
			text = state.composer.SlashPickerSubmitLine(text)
			commandText = strings.TrimSpace(text)
			state.composer.DraftText = text
			state.composer.Cursor = len([]rune(text))
		}
		if strings.HasPrefix(commandText, "/") {
			// Same rule as the idle loop: the submitted line has left the
			// composer, so clear and repaint it before the handler runs
			// rather than leaving the command on screen underneath whatever
			// the handler puts up. The draft is taken first: the line only
			// names its folded pastes and images, and the composer is what
			// holds them.
			state.composer.Text = text
			draft, _ := state.submissionFromCurrentDraft()
			state.resetComposerForActiveRunDraft()
			renderComposerWithState(renderer, state)
			handleActiveRunSlash(ctx, session, renderer, tracker, state, cmds, commandText, draft)
			return
		}
		if strings.HasPrefix(commandText, "!") {
			// The command runs on what the folded pastes stand for, as an
			// idle "!" line does; the transcript shows the line as typed.
			command := expandComposerText(text, state.composer.PendingPastes)
			state.composer.Text = text
			state.composer.DraftText = text
			state.composer.SlashOverlay = nil
			renderer.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: text, Final: true, Anchor: true})
			go func(line string) {
				if err := session.RunSurfaceShellCommand(ctx, state.sessionID, "tui", line); err != nil && !errors.Is(err, context.Canceled) {
					renderer.PrintError(err)
				}
			}(command)
			state.resetComposerForActiveRunDraft()
			return
		}
		state.composer.Text = text
		state.composer.DraftText = text
		state.composer.SlashOverlay = nil
		state.composer.MentionOverlay = nil
		submission, ok := state.submissionFromCurrentDraft()
		if !ok {
			return
		}
		// A user shell command is not steerable: steering it would attach the
		// message to a shell invocation that never consults the model. Queue it as
		// an ordinary follow-up so it runs as its own agent turn.
		if state.onlyUserShellCommandsRunning() {
			state.sessionQueue().FollowUp(queueInput(submission))
			state.resetComposerForActiveRunDraft()
			return
		}
		if state.activeForeground.isWithdrawn() {
			state.sessionQueue().FollowUp(queueInput(submission))
			state.resetComposerForActiveRunDraft()
			return
		}
		// The queue decides admission: with this turn's runtime attached the
		// message steers at its next tool boundary; without one it is kept as
		// a refused steer for the boundary to send first.
		state.sessionQueue().Steer(queueInput(submission))
		state.resetComposerForActiveRunDraft()
	case inputEventPaste:
		state.resetActiveRunCtrlCSequence()
		state.appendPaste(ev.paste)
	case inputEventHotkey:
		if ev.hotkey == hotkeyOverlayDown || ev.hotkey == hotkeyOverlayUp {
			state.handleOverlayNav(ev.hotkey, renderer)
			return
		}
		if ev.hotkey == hotkeyOverlayAccept {
			if newDraft, newCursor, ok := state.composer.AcceptSlashSelection(); ok {
				state.composer.DraftText = newDraft
				state.composer.Cursor = composerCursorClamp(newDraft, newCursor)
				state.composer.HandleDraftUpdate(newDraft, session)
				state.seedReader(newDraft, newCursor)
				renderComposerWithState(renderer, state)
				return
			}
			if acc, ok := state.composer.AcceptMentionSelection(); ok {
				state.applyMentionAcceptance(acc)
				renderComposerWithState(renderer, state)
				return
			}
			return
		}
		if ev.hotkey == hotkeyEscapeInterrupt {
			if state.composer.MentionOverlay != nil {
				state.composer.MentionOverlay = nil
				state.composer.MentionDismissedDraft = state.composer.DraftText
				renderComposerWithState(renderer, state)
				return
			}
			if state.composer.SlashOverlay != nil {
				state.composer.SlashOverlay = nil
				renderComposerWithState(renderer, state)
				return
			}
			// When roster has focus, Esc unfocuses it rather than
			// cancelling the active run (matches idle-loop behaviour).
			if state.agentRosterFocused {
				state.agentRosterFocused = false
				return
			}
			// The open todo drawer is the next layer down: Esc closes it and
			// stops there, because closing a read-only panel must not cancel
			// the run the user is watching.
			if closePlanDrawerOnEsc(renderer) {
				return
			}
			// In a subagent's view, Esc takes back what this subagent has not
			// answered, else interrupts it to send the queued steers, else
			// leaves its view (D1); it never cancels the run.
			if renderer != nil {
				if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
					handleSubagentViewEsc(session, renderer, state, view)
					return
				}
			}
			state.resetActiveRunCtrlCSequence()
			// Esc while the MCP startup barrier is still open means "do not make
			// me wait for the servers I can do without": it skips the optional
			// ones and keeps this submission, so the turn proceeds now with the
			// tools that are ready. It sits above the withdraw branch below on
			// purpose — the barrier is waited on in exactly the window where a
			// submission has been committed and the model has produced nothing
			// yet, which is the window withdraw() claims — and it deliberately
			// does not withdraw or cancel the turn, because the user asked to
			// skip servers and not to take their message back.
			//
			// With nothing optional left to skip it falls through: a required
			// server cannot be skipped, and pretending otherwise would leave the
			// user believing tools were dropped when they were not.
			//
			// The method is looked up on the concrete session rather than added
			// to the Session interface: it is the MCP half of the runtime, not
			// part of what a surface must be able to do, and every
			// implementation of the interface would otherwise have to grow it.
			if skipper, ok := session.(mcpStartupSkipper); ok && skipper.SkipOptionalMCPStartup() {
				return
			}
			// Esc before the model has produced anything withdraws the
			// submission instead of cancelling around it: no
			// userStoppedRunLine, no user card left behind, and the text back
			// in the composer to edit. A repeated press while cleanup drains is
			// a no-op rather than a second recovery or a noisy cancel.
			if foreground := state.activeForeground; foreground.withdraw() {
				withdrawSubmittedMessage(session, renderer, state, foreground)
				// withdraw() already cancelled this turn's own context, which
				// is what stops a run that is not registered yet; this stops
				// one that is. Neither is enough on its own.
				session.CancelActiveRun()
				return
			}
			// Esc cancels the in-flight run once the engine has nothing waiting
			// to send. Discard only the committed
			// composer.Text (set by a paste/attachment via holdComposer) so
			// the idle loop does not auto-submit it as the next turn once the
			// run ends. The live draft (DraftText) and the raw reader's line
			// buffer are preserved so the user can keep editing the content
			// they were in the middle of typing. Pending steers and queued
			// turns are preserved and resubmitted via
			// nextAutomaticSubmission.
			state.composer.Text = ""
			state.holdComposer = false
			// Esc with a steer waiting is one operation the engine owns: the
			// call in flight is abandoned and this same turn goes on carrying
			// the steer — the meaning Esc already has in a subagent's view.
			// The run does not end, so there is no userStoppedRunLine and no
			// "Worked for" closing it, and the working clock keeps counting.
			// The two flags below stay untouched here on purpose: a set
			// userInterrupted makes the turn's end read as an interrupt
			// boundary that hands the queue back to the composer, and a set
			// submitPendingSteersAfterInterrupt resubmits it as a fresh turn.
			if session.InterruptToSend(state.sessionID) {
				return
			}
			// Every esc is a user-initiated interrupt. The flag must be set
			// regardless of what is queued: the cancellation error is swallowed
			// downstream and surfaces as nil, so without it runTurn reports
			// runTurnCompleted and the queue is auto-submitted as an ordinary
			// follow-up instead of being restored into the composer.
			state.markUserInterrupt()
			if state.hasQueuedSteers() {
				// "esc to interrupt and send immediately": the interrupt exists to
				// flush the pending steers, so they are submitted as one fresh turn
				// at the interrupted boundary.
				state.markSubmitPendingSteersAfterInterrupt()
				if !session.CancelActiveRun() {
					// Nothing was cancelled, so no interrupted boundary will arrive
					// to consume the flags, so roll them back immediately.
					state.submitPendingSteersAfterInterrupt = false
					state.userInterrupted = false
					return
				}
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
				return
			}
			if !session.CancelActiveRun() {
				state.userInterrupted = false
				return
			}
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
			return
		}
		if ev.hotkey == hotkeyInterrupt {
			if state.clearComposer() {
				state.armActiveRunCtrlC()
				return
			}
			// In a subagent's view Ctrl+C is that subagent's and never the
			// conversation's: cancelling the run here stopped the dispatching
			// agent and, with it, the subagent the user was talking to. With
			// nothing in the view to act on the key goes to the exit
			// confirmation, as a press after a cancel does in the
			// conversation's view.
			if view := subagentViewOnScreen(renderer); view != "" {
				if handleSubagentViewCtrlC(session, state, view) {
					state.resetActiveRunCtrlCSequence()
					return
				}
				state.confirmCtrlCExit(renderer)
				if state.quitRequested {
					state.resetActiveRunCtrlCSequence()
				}
				return
			}
			if state.isActiveRunCtrlCArmed() {
				state.armActiveRunCtrlCExit()
				state.markActiveRunCtrlCCancelNoReplay()
				if session.CancelActiveRun() {
					renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
				}
				return
			}
			if state.isActiveRunCtrlCExitArmed() {
				// The run's cancel is already asked for, so this press goes to
				// the exit confirmation. The arm outlives the turn it was set
				// on: a turn chained after the cancelled one has not been
				// cancelled yet, and is, the way a Ctrl+C interrupts any run;
				// the run already cancelling ignores a second cancel.
				if session.CancelActiveRun() {
					state.markActiveRunCtrlCCancelNoReplay()
					renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
				}
				state.confirmCtrlCExit(renderer)
				if state.quitRequested {
					state.resetActiveRunCtrlCSequence()
				}
				return
			}
			state.armActiveRunCtrlCExit()
			state.markActiveRunCtrlCCancelNoReplay()
			if session.CancelActiveRun() {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
			}
			return
		}
		if ev.hotkey == hotkeyClearInput {
			if state.clearComposer() {
				state.armActiveRunCtrlC()
			}
			return
		}
		if ev.hotkey == hotkeyQueueFollowUp {
			state.resetActiveRunCtrlCSequence()
			// In a subagent's view the two send keys mean the same thing: the
			// message steers that subagent's running execution. There is no
			// "after this one" to queue it for (plan 142).
			if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
				state.commitDraftForSubmission()
				submission, ok := state.submissionFromCurrentDraft()
				if !ok {
					return
				}
				sendSubagentViewSubmission(ctx, session, renderer, state, view, submission)
				return
			}
			state.commitDraftForSubmission()
			submission, ok := state.submissionFromCurrentDraft()
			if !ok {
				return
			}
			// A queued shell command runs as text alone when its turn comes: the
			// dispatcher routes a leading "!" to the user shell, which never
			// consults the model, so image parts folded into it would be noise.
			if strings.HasPrefix(strings.TrimSpace(submission.Text), "!") && len(submission.Attachments) == 0 {
				submission.Parts = []llm.ContentPart{llm.Text(submission.Text)}
			}
			state.sessionQueue().FollowUp(queueInput(submission))
			state.resetComposerAfterQueue()
			return
		}
		if ev.hotkey == hotkeyEditLastQueued {
			state.resetActiveRunCtrlCSequence()
			// In a subagent's view the recall key pulls back that subagent's own
			// newest queued message.
			if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
				if sub, ok := session.RecallSubagentInput(state.sessionID, view); ok {
					state.restoreRecalledSubmission(sub)
					renderComposerWithState(renderer, state)
				}
				return
			}
			state.restoreLatestQueuedEditableSubmission(session)
			return
		}
		if ev.hotkey == hotkeyBackground {
			state.resetActiveRunCtrlCSequence()
			// Ctrl+B belongs to a concrete foreground task. A global assistant
			// turn must never be detached as a substitute for that task path.
			return
		}
		if ev.hotkey == hotkeyRosterStop {
			// Bare 'x' intercepted by the raw reader while the roster is
			// focused on a subagent row. Delegate to the same cancel path
			// used by line-submission "x" + Enter.
			state.resetActiveRunCtrlCSequence()
			state.handleAgentRosterLineInput(session, renderer, tracker, "x")
			return
		}
		_ = handleIdleHotkey(ctx, session, renderer, state, clipboard, nil, ev.hotkey)
	}
}

// handleActiveRunSlash runs a slash line submitted while a turn is running.
// draft is the composer submission the line was taken from, before the
// composer was cleared: its images and folded pastes belong to the command,
// and it is the message itself when the line turns out not to be a command.
func handleActiveRunSlash(ctx context.Context, session Session, renderer *Renderer, tracker *Tracker, state *streamState, cmds *commandController, line string, draft ComposerSubmission) {
	if state == nil {
		return
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if cmds != nil {
		handled, continueRun, submission, _ := dispatchStreamSlashCommand(ctx, cmds, renderer, tracker, state, line, draft)
		if handled {
			if continueRun {
				// A user shell command is not steerable: steering it would
				// attach the message to a shell invocation that never consults
				// the model, so it waits for its own turn. Everything else the
				// command expands into steers - an explicit skill included: the
				// steer carries the trusted selection, the turn loads the skill
				// at the boundary that takes it, and the view shows the user's
				// line, the Skill card, then the answer, in both views alike.
				if state.onlyUserShellCommandsRunning() {
					state.sessionQueue().FollowUp(queueInput(submission))
					state.resetComposerForActiveRunDraft()
					return
				}
				state.sessionQueue().Steer(queueInput(submission))
				state.resetComposerForActiveRunDraft()
				return
			}
			state.resetComposerForActiveRunDraft()
			return
		}
	}
	if len(draft.Parts) == 0 {
		return
	}
	state.sessionQueue().FollowUp(rejectedQueueInput(draft))
	state.resetComposerForActiveRunDraft()
}

// runSlashPicker shows the picker a slash command offered and applies what
// is picked through the engine — the same choices, from the same data, the
// web shows as a card — following any picker the choice offers in turn. The
// model list also carries Ctrl+D Remove, which deletes the row under the
// cursor after a confirmation (plan 345).
func runSlashPicker(ctx context.Context, cmds *commandController, renderer *Renderer, tracker *Tracker, state *streamState, picker *turn.Picker) (handled bool, continueRun bool, submission ComposerSubmission, exitRequested bool) {
	selected := -1
	for {
		// The picker opens on the item in force; a list reopened after an
		// action stays on the row the user was on instead.
		items := make([]SelectItem, len(picker.Items))
		// -1 is "no row is in force": a conversation pinned to a level the
		// model row no longer sends is Current on nothing, and the cursor lands
		// on the first level.
		current := -1
		for i, item := range picker.Items {
			items[i] = SelectItem{Label: item.Label, Description: item.Description}
			if picker.Command == "model" {
				// The model list names a request URL, and a narrow column must not
				// cut its path off the end: the path is what tells two rows of one
				// provider apart (plan 267).
				items[i].ElideTail = item.EndpointTail
			}
			// The effort list draws the wire value alone — the id the request
			// carries, lower-cased (owner 2026-12-02), with nothing marking
			// which level the model row is configured with (owner 2026-12-03:
			// 把「模型设置」标签都删掉，对用户透明). An item drawn before the list
			// carried a display name keeps its plain label.
			if item.ValueLabel != "" {
				items[i].Label = item.ValueLabel
				items[i].Description = ""
			}
			if item.Current {
				current = i
			}
		}
		label := picker.Title
		if hint := strings.TrimSpace(picker.Hint); hint != "" {
			label += "\n" + hint
		}
		start := current
		if selected >= 0 {
			start = selected
			if start >= len(items) {
				start = len(items) - 1
			}
		}
		idx, ok := -1, false
		picked := false
		if picker.Command == "model" {
			remover, canRemove := cmds.session.(modelRemoveSession)
			actions, hasActions := cmds.selector.(ActionRichSelector)
			if canRemove && hasActions {
				res, err := actions.SelectRichActions(label, items, start, ActionOptions{
					FooterActions: []FooterAction{{
						Label: configRemoveActionLabel,
						// The list shows a filter from 8 rows on, where a bare
						// 'd' types into it; Ctrl+D fires in both modes, so the
						// footer names the key that always works (plan 345).
						Key:  "Ctrl+D",
						Kind: FooterActionRemove,
						// Every row is a configured model — all removable.
						// RowActive must be set: fireAction reports the cursor's
						// row only for an action that serves rows.
						RowActive: func(i int) bool { return i >= 0 && i < len(items) },
					}},
				})
				if err != nil {
					renderer.PrintError(err)
					return true, false, ComposerSubmission{}, false
				}
				if res.Row >= 0 && res.Row < len(items) {
					selected = res.Row
				}
				if res.Action == FooterActionRemove {
					if res.Row < 0 || res.Row >= len(picker.Items) {
						continue
					}
					// A row the configuration already refuses answers at the
					// click: confirming first would ask a question whose answer
					// is on the row (plan 422, the same rule the web and the
					// panel follow).
					if sentence, refused := remover.ModelRemoveRefusal(ctx, picker.Items[res.Row].Value); refused {
						renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "model", Content: sentence, Final: true})
						continue
					}
					if !confirmModelRemove(cmds.selector, renderer, items[res.Row]) {
						continue
					}
					reply, err := remover.DeleteConfiguredModel(ctx, picker.Items[res.Row].Value)
					if err != nil {
						renderer.PrintError(err)
						return true, false, ComposerSubmission{}, false
					}
					renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "model", Content: reply, Final: true})
					refreshSessionFooter(renderer, cmds.session, state.sessionID)
					// Re-open the list on the table as it now stands; an empty
					// table answers as the engine's own reply and closes.
					outcome, reran := cmds.session.ExecuteSurfaceSlash(ctx, state.sessionID, "/model")
					if reran && outcome.Picker != nil {
						picker = outcome.Picker
						continue
					}
					if text := strings.TrimSpace(outcome.Reply); text != "" {
						renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "model", Content: text, Final: true})
					}
					return true, false, ComposerSubmission{}, false
				}
				if !res.OK || res.Row < 0 || res.Row >= len(picker.Items) {
					return true, false, ComposerSubmission{}, false
				}
				idx, ok, picked = res.Row, true, true
			}
		}
		if !picked {
			var err error
			idx, ok, err = cmds.selector.SelectRich(label, items, start)
			if err != nil {
				renderer.PrintError(err)
				return true, false, ComposerSubmission{}, false
			}
			if !ok || idx < 0 || idx >= len(picker.Items) {
				return true, false, ComposerSubmission{}, false
			}
		}
		outcome := cmds.session.ChooseSurfaceSlash(ctx, state.sessionID, turn.SlashChoice{Command: picker.Command, Value: picker.Items[idx].Value})
		// A model, an effort or an agent may have changed under the footer.
		refreshSessionFooter(renderer, cmds.session, state.sessionID)
		// A picker choice authors a turn of its own: it has no draft, so nothing
		// is attached to it.
		return applySlashOutcome(ctx, cmds, renderer, tracker, state, strings.TrimSuffix(picker.Command, "-effort"), "", ComposerSubmission{}, outcome)
	}
}

// confirmModelRemove asks before a configured model is deleted (plan 345),
// the /config removal confirmation's shape (plan 326 D5): the heading names
// the row and where its requests go, Keep item is preselected so Enter alone
// changes nothing, and Esc keeps the row too. Remove item is the danger row.
func confirmModelRemove(sel Selector, renderer *Renderer, item SelectItem) bool {
	items := []SelectItem{
		{Label: configRemoveConfirmLabel, Danger: true},
		{Label: configKeepConfirmLabel},
	}
	idx, ok, err := selectRichPage(sel, "Remove "+item.Label+"?\n"+strings.TrimSpace(item.Description), items, 1)
	if err != nil {
		renderer.PrintError(err)
		return false
	}
	return ok && idx == 0
}

// refreshSessionFooter redraws what the footer says about the session: its
// model and effort, the subagents' models, and — when the model the footer
// names has moved, counting the configured row it runs on — the context
// budget, recomputed from the conversation's measured occupancy. An unchanged
// model leaves the budget exactly where the last response's live update left
// it: a turn is not a context reset, and the gauge must not flash a fresh
// "100%" while the request the turn started is still in flight. The budget is
// sized by the model's window, which is why it follows the model — the row
// included, because twin rows of one pair share a name and still swap the
// window — and nothing else.
func refreshSessionFooter(renderer *Renderer, session Session, sessionID string) {
	if renderer == nil || session == nil {
		return
	}
	model := summarizeComposerModel(session)
	row := session.CurrentModelRowID()
	footer := renderer.ComposerFooterSnapshot()
	modelMoved := strings.TrimSpace(model) != strings.TrimSpace(footer.Model) ||
		strings.TrimSpace(row) != strings.TrimSpace(footer.ModelRowID)
	renderer.SetComposerFooter(ComposerFooter{
		Model:           model,
		ReasoningEffort: summarizeComposerReasoningEffort(session),
		Directory:       footer.Directory,
		ModelRowID:      row,
	})
	if !modelMoved {
		return
	}
	// The figure on screen belongs to this conversation, so a read that failed
	// keeps it rather than fabricating a full window.
	if stats := measuredComposerTokenStats(session, sessionID); stats.Active {
		renderer.SetComposerTokenStats("", stats)
	}
}

// applySlashOutcome acts on what a slash command answered. rawLine is the
// command as the composer showed it, folded pastes still placeholders, and draft
// is the composer submission it came from (see dispatchStreamSlashCommand).
func applySlashOutcome(ctx context.Context, cmds *commandController, renderer *Renderer, tracker *Tracker, state *streamState, title string, rawLine string, draft ComposerSubmission, outcome SlashOutcome) (handled bool, continueRun bool, submission ComposerSubmission, exitRequested bool) {
	if state == nil {
		return false, false, ComposerSubmission{}, false
	}
	reply := Frame{Kind: FrameSystem, Title: strings.TrimSpace(title), Content: strings.TrimSpace(outcome.Reply), Final: true}
	if outcome.SessionSwitched && strings.TrimSpace(outcome.SessionID) != "" {
		// The project's servers are confirmed before the target conversation
		// is entered: the reconcile entering it runs against the project
		// runner, so an entry allowed here is up in the session being entered.
		askProjectServers(cmds, renderer)
		// The reply is only true once the switch itself succeeded: the
		// activation runs first, and a failure keeps the outgoing session —
		// reporting the created target as recoverable rather than entered.
		switched, _, switchErr := switchStreamSession(ctx, state, renderer, tracker, outcome.SessionID)
		if !switched {
			if switchErr == nil {
				// The switch was a no-op (same session): still say the reply.
				if reply.Content != "" && renderer != nil {
					renderer.RenderFrame(reply)
				}
				return true, false, ComposerSubmission{}, outcome.ExitRequested
			}
			if reply.Content != "" && renderer != nil {
				renderer.RenderFrame(Frame{
					Kind:    FrameSystem,
					Title:   reply.Title,
					Content: strings.TrimSpace(outcome.SessionTitle) + " was created but not entered; it stays in /resume and can be opened once the configuration is fixed.",
					Final:   true,
				})
			}
			return true, false, ComposerSubmission{}, outcome.ExitRequested
		}
		// The switch cleared the screen, so the reply is said in the
		// conversation it moved to: under the history a fork carries over,
		// or on its own in a new one.
		replayed := false
		if cmds != nil {
			cmds.replaySession(state.sessionID, func(int) *Frame {
				replayed = true
				if reply.Content == "" {
					return nil
				}
				return &reply
			})
		}
		if !replayed && reply.Content != "" && renderer != nil {
			renderer.RenderFrame(reply)
		}
	} else if reply.Content != "" && renderer != nil {
		renderer.RenderFrame(reply)
	}
	if outcome.SelectSession && cmds != nil {
		if selected, ok := cmds.handleResume(ctx, state.sessionID); ok && strings.TrimSpace(selected) != "" {
			if switched, _, _ := switchStreamSession(ctx, state, renderer, tracker, selected); switched {
				cmds.printSessionResumeContext(state.sessionID)
			}
		}
	}
	if outcome.ManagePermissions && cmds != nil {
		_ = cmds.handlePermissions(state.sessionID)
	}
	if outcome.SelectSkill && cmds != nil {
		if sub, ok := cmds.handleSkills(ctx); ok {
			state.resetComposerForActiveRunDraft()
			return true, true, sub, outcome.ExitRequested
		}
	}
	if outcome.Picker != nil && cmds != nil {
		return runSlashPicker(ctx, cmds, renderer, tracker, state, outcome.Picker)
	}
	if outcome.ShouldContinueRun {
		next := strings.TrimSpace(outcome.ContinueInput)
		if next == "" {
			return true, false, ComposerSubmission{}, outcome.ExitRequested
		}
		displayText := strings.TrimSpace(rawLine)
		if displayText == "" {
			displayText = next
		}
		// The turn is the draft's own turn with the command's prompt as its
		// model text, so the draft's attachments come with it: dropping them
		// sent slash-submitted screenshots nowhere, left the row looking
		// illustrated, and gave the text-only-model gate nothing to see.
		// stripComposerAttachmentPlaceholders removes the composer chip first,
		// because turn.SurfaceTurnContentParts appends one clean [Image #N]
		// marker per attachment that actually goes out (see
		// composerSubmission, same file).
		sub, ok := buildComposerSubmission(stripComposerAttachmentPlaceholders(next, draft.Attachments), displayText, draft.Attachments)
		if !ok {
			return true, false, ComposerSubmission{}, outcome.ExitRequested
		}
		// Carry the raw command (e.g. "/init") so it is persisted as the
		// display-only turn content and resume replay shows what the user
		// typed, while Parts keeps the expanded prompt for the model. The row
		// keeps what a folded paste stands for, as a plain message's row does:
		// its placeholder has no paste behind it once the composer lets go, so
		// a replay — or a /rewind back into the composer — would get the chip
		// and not the text.
		if raw := slashCommandLine(rawLine, draft.PendingPastes); raw != "" {
			sub.RawInput = raw
		}
		// The pastes travel with the submission, so a queued or recalled
		// command comes back to the composer as chips with their text.
		sub.PendingPastes = append([]PendingPaste(nil), draft.PendingPastes...)
		sub.SkillName = strings.TrimSpace(outcome.SkillName)
		sub.SkillPath = strings.TrimSpace(outcome.SkillPath)
		sub.Skills = append([]turn.SkillSelection(nil), outcome.Skills...)
		sub.GoalObjective = strings.TrimSpace(outcome.GoalObjective)
		state.resetComposerForActiveRunDraft()
		return true, true, sub, outcome.ExitRequested
	}
	return true, false, ComposerSubmission{}, outcome.ExitRequested
}

// copySelectionOnHotkey makes the copy a Ctrl+C over selected text asked for
// and reports whether ev was that key. Every loop asks it first: the key is a
// copy and nothing else, so no panel, menu, roster or run may take it as its
// own Ctrl+C.
func copySelectionOnHotkey(renderer *Renderer, ev inputEvent) bool {
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyCopySelection {
		return false
	}
	renderer.CopySelectionForCtrlC()
	return true
}

// closePlanDrawerOnEsc closes the todo drawer if it is open and reports whether
// the key is spent. The drawer is the lowest-priority surface on screen: the
// slash/@ menus, the roster, the bottom panels and the approval/question modals
// are all offered Esc before the paths that call this, and only when none of them
// wants the key does it reach the drawer. Closing it is a paint and nothing else
// — no turn cancellation, no draft change, no view switch, no session reset — so
// every path that would otherwise cancel the run has to call this first.
func closePlanDrawerOnEsc(renderer *Renderer) bool {
	if renderer == nil {
		return false
	}
	return renderer.ClosePlanDrawer()
}

func handleIdleHotkey(ctx context.Context, session Session, renderer *Renderer, state *streamState, clipboard ClipboardImageReader, selector Selector, hotkey inputHotkey) bool {
	switch hotkey {
	case hotkeyJumpToBottom:
		renderer.ViewportJumpToBottom()
		return true
	case hotkeyAnchorPrev:
		// Ctrl+U / Ctrl+D (and Alt+↑ / Alt+↓ where the terminal encodes Alt)
		// step the view's session anchors (plan 549). While any panel is open
		// its key handler owns the keys, so this runs only with the transcript
		// as the target.
		state.agentControlPrefixArmed = false
		renderer.ViewportStepAnchor(-1)
		return true
	case hotkeyAnchorNext:
		state.agentControlPrefixArmed = false
		renderer.ViewportStepAnchor(1)
		return true
	case hotkeyOpenAnchors:
		state.agentControlPrefixArmed = false
		openAnchorsPanel(renderer, state)
		return true
	case hotkeyRedraw:
		// Also reached mid-run: the active-run hotkey chain falls through to
		// here for every hotkey it does not consume itself.
		renderer.ForceRepaint()
		return true
	case hotkeyEscapeInterrupt:
		// An open todo drawer takes Esc before anything else here: it is a
		// read-only panel, so closing it consumes the key without touching the
		// draft, the session or the view.
		if closePlanDrawerOnEsc(renderer) {
			return true
		}
		// In a subagent's view, Esc takes back / interrupts-to-send / returns to
		// the conversation (D1).
		if renderer != nil {
			if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
				handleSubagentViewEsc(session, renderer, state, view)
				return true
			}
		}
		// The same skip the active-run path offers, for the window before the
		// first submission: the startup line is on screen from the moment the
		// servers begin connecting, and it says "esc to skip" there too. Offering
		// it only after a submission would make the hint a lie for exactly as long
		// as the user has not typed anything yet.
		if skipper, ok := session.(mcpStartupSkipper); ok && skipper.SkipOptionalMCPStartup() {
			return true
		}
		return true
	case hotkeyAcceptSuggestion:
		state.agentControlPrefixArmed = false
		// Tab / Right on the empty idle composer take the ghost into the draft
		// without sending it; with no ghost the key stays the no-op it was.
		state.acceptSuggestionIntoDraft(session, renderer)
		return true
	case hotkeyQueueFollowUp:
		state.agentControlPrefixArmed = false
		// Queueing a follow-up needs something to follow. In a subagent's view
		// the message steers that subagent's running execution instead: no
		// execution of a subagent has work queued behind it (plan 142). In the
		// conversation's view there is no run behind an idle composer, so the
		// key stays a no-op there, exactly as before.
		if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
			state.commitDraftForSubmission()
			submission, ok := state.submissionFromCurrentDraft()
			if !ok {
				return true
			}
			sendSubagentViewSubmission(ctx, session, renderer, state, view, submission)
			return true
		}
		return true
	case hotkeyEditLastQueued:
		state.agentControlPrefixArmed = false
		// The recall key pulls back the newest queued message of whichever
		// queue the composer faces — the subagent's own in its view, the
		// conversation's otherwise — with the same semantics the running-turn
		// path applies, because the main turn ending does not end a subagent's
		// queue.
		if view := strings.TrimSpace(renderer.ActiveView()); view != "" {
			if sub, ok := session.RecallSubagentInput(state.sessionID, view); ok {
				state.restoreRecalledSubmission(sub)
				renderComposerWithState(renderer, state)
			}
			return true
		}
		state.restoreLatestQueuedEditableSubmission(session)
		return true
	case hotkeyRosterStop:
		// Bare 'x' intercepted by the raw reader while the roster is focused on
		// a subagent row. The main turn ending does not end the subagents a
		// dispatch left running, so the idle composer must answer the key the
		// running-turn path answers (handleActiveRunInput) — through the same
		// cancel path as line-submission "x" + Enter. Inert, as there, until the
		// roster is focused: the press is then nobody's and the loop goes on.
		state.agentControlPrefixArmed = false
		return state.handleAgentRosterLineInput(session, renderer, nil, "x")
	case hotkeyBackground:
		// No backgroundable foreground task is focused at idle.
		state.agentControlPrefixArmed = false
		return true
	case hotkeyClearInput:
		state.agentControlPrefixArmed = false
		state.clearComposer()
		return true
	case hotkeyInterrupt:
		state.agentControlPrefixArmed = false
		// A subagent's view acts on that subagent (see handleSubagentViewCtrlC),
		// never on the conversation's run; with nothing there to act on, the key
		// is the conversation's idle Ctrl+C.
		if view := subagentViewOnScreen(renderer); view != "" {
			if state.clearComposer() || handleSubagentViewCtrlC(session, state, view) {
				return true
			}
			state.confirmCtrlCExit(renderer)
			return true
		}
		if session.CancelActiveRun() {
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: userStoppedRunLine})
			return true
		}
		if state.clearComposer() {
			return true
		}
		state.confirmCtrlCExit(renderer)
		return true
	case hotkeyAgentControlPrefix:
		state.agentControlPrefixArmed = true
		renderer.RenderFrame(Frame{Kind: FrameStatus, Title: "press ctrl+k to stop every agent"})
		return true
	case hotkeyAgentStopAll:
		if !state.agentControlPrefixArmed {
			return false
		}
		state.agentControlPrefixArmed = false
		summary := session.CancelAllAgents()
		renderer.RenderFrame(Frame{
			Kind:  FrameStatus,
			Title: stoppedAllAgentsLine(summary),
			Final: true,
		})
		return true
	case hotkeyCycleMode:
		state.agentControlPrefixArmed = false
		// A batch execution runs unattended: there is nobody to answer a plan
		// approval, so its mode is fixed (plan 152). The key says so instead of
		// moving a mode that would change nothing.
		if state.batchReadOnlySession() {
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: "mode", Content: "The mode is fixed in batch projects."})
			return true
		}
		// --yolo pins the approval preset to full access for the life of the
		// process (safety.ApplyYOLO); it does not pin plan/agent mode, which
		// /plan can still enter. The key therefore keeps the two mode stops
		// under --yolo and only skips the preset stops — freezing the whole
		// key here stranded plan mode with no manual way out (owner
		// 2026-12-20).
		yolo := safety.RuntimeYOLOEnabled()
		st, _ := statepkg.Get(state.stateRoot(), state.sessionID)
		currentPreset := ""
		if session != nil {
			_, currentPreset = session.PermissionPresets(state.sessionID)
		}
		fullAccess := currentPreset == safety.PresetFullAccess
		// Switch keeps the pre-plan mode and the exited-plan flag intact, so
		// moving by hotkey behaves like enter_plan_mode / exit_plan_mode.
		switchMode := func(target statepkg.Mode) bool {
			if _, err := statepkg.Switch(state.stateRoot(), state.sessionID, target); err != nil {
				renderer.PrintError(err)
				return false
			}
			return true
		}
		// The preset is written the way /permissions writes it — the session's
		// own row, applied to this conversation only — because the footer's
		// full-access segment and the next turn's posture must be the same
		// fact, whichever key put them there (plan 215 §3.6).
		setPreset := func(id string) bool {
			if session == nil {
				return false
			}
			if _, err := session.ApplyPermissionPreset(state.sessionID, id); err != nil {
				renderer.PrintError(err)
				return false
			}
			return true
		}
		switch {
		case st.Mode == statepkg.ModePlan:
			// Plan mode is the second stop of the cycle, so leaving it hands the
			// conversation to full access. With no sandbox the preset is already
			// the only one there is, and the cycle is just the two modes.
			target := st.PrePlanMode
			if strings.TrimSpace(string(target)) == "" {
				target = statepkg.ModeAgent
			}
			if !switchMode(target) {
				return true
			}
			if !yolo && safety.SandboxAvailable() && !fullAccess {
				setPreset(safety.PresetFullAccess)
			}
		case !yolo && fullAccess && safety.SandboxAvailable():
			// Full access is the third stop: the way out of it is the default
			// preset, which asks again outside the workspace.
			if !setPreset(safety.PresetWorkspaceWrite) {
				return true
			}
		default:
			if !switchMode(statepkg.ModePlan) {
				return true
			}
		}
		syncPlanModeIndicator(renderer, state)
		return true
	case hotkeyPasteImage:
		state.agentControlPrefixArmed = false
		if clipboard == nil {
			clipboard = DefaultClipboardImageReader(state.workingDir)
		}
		att, err := clipboard.ReadClipboardImage(ctx)
		if errors.Is(err, errClipboardNoImage) || (err == nil && strings.TrimSpace(att.Path) == "") {
			// The clipboard holds text rather than an image: ctrl+v is simply
			// not its paste key, so the keystroke does nothing at all.
			return true
		}
		if err != nil {
			renderer.PrintError(err)
			return true
		}
		if strings.TrimSpace(att.Label) == "" {
			att.Label = filepath.Base(att.Path)
		}
		placeholder := state.appendImageAttachment(att)
		if state == nil {
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: "image attached", Content: placeholder})
		}
		return true
	default:
		return false
	}
}

func transientSpinnerFrame(tick int) string {
	frames := []string{"|", "/", "-", `\`}
	if tick < 0 {
		tick = 0
	}
	return frames[tick%len(frames)]
}

func streamTimeAgo(ts int64) string {
	if ts <= 0 {
		return ""
	}
	d := time.Since(time.Unix(ts, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	default:
		return fmt.Sprintf("%dy ago", int(d.Hours()/24/365))
	}
}

// resumeSessionPageSize is the /resume picker's store page size. The picker
// loads one page up front and fetches the next one only when the cursor
// reaches the last loaded row (↓ at the bottom), so browsing the full history
// never materializes it in memory.
const resumeSessionPageSize = 20

// promptRecentSession is /resume's picker over the other sessions, newest
// first; current, the one this chat is in, is not listed (and is excluded in
// SQL on query-backed surfaces), since resuming it would change nothing.
// listed is false when there was nothing else to pick. Store errors are
// returned rather than reported as an empty conversation history.
func promptRecentSession(ctx context.Context, session Session, selector Selector, readLine func(context.Context) (string, error), current string) (sid string, listed bool, err error) {
	if session == nil || readLine == nil {
		return "", false, nil
	}
	current = strings.TrimSpace(current)
	toItems := func(page []SessionSummary) ([]SelectItem, []string) {
		options := make([]SelectItem, 0, len(page))
		ids := make([]string, 0, len(page))
		for _, item := range page {
			// current is already excluded in SQL on the query-backed path; the
			// fallback's unfiltered ListSessionsRecent still needs this skip.
			if strings.TrimSpace(item.ID) == current {
				continue
			}
			// A session still titled by its id has not been named by a first
			// message yet.
			title := strings.TrimSpace(item.Title)
			if title == "" || title == strings.TrimSpace(item.ID) {
				title = "New conversation"
			}
			ids = append(ids, strings.TrimSpace(item.ID))
			// Fixed-width time column ("just now" is the widest label) keeps
			// rows aligned across pages appended at different times.
			options = append(options, SelectItem{
				Label: fmt.Sprintf("%-8s %s", streamTimeAgo(item.UpdatedAt), title),
			})
		}
		return options, ids
	}

	// A query-backed surface + interactive selector searches and pages in the
	// store: the filter box asks the database, never just the loaded pages.
	if lister, ok := session.(interface {
		ListResumeSessionsPage(ctx context.Context, query, excludeID string, limit, offset int) ([]SessionSummary, error)
	}); ok {
		if searchSel, ok := selector.(RichSearchSelector); ok {
			var ids []string
			search := func(query string, offset int) ([]SelectItem, bool, error) {
				// Fetch one extra row for the lookahead instead of running a
				// COUNT over every matching session on each keystroke.
				rows, err := lister.ListResumeSessionsPage(ctx, query, current, resumeSessionPageSize+1, offset)
				if err != nil {
					return nil, false, err
				}
				hasMore := len(rows) > resumeSessionPageSize
				if hasMore {
					rows = rows[:resumeSessionPageSize]
				}
				page, pageIDs := toItems(rows)
				if offset == 0 {
					ids = pageIDs
				} else {
					ids = append(ids, pageIDs...)
				}
				return page, hasMore, nil
			}
			initial, hasMore, err := search("", 0)
			if err != nil {
				return "", false, err
			}
			if len(initial) == 0 {
				return "", false, nil
			}
			idx, okPick, err := searchSel.SelectRichSearch("Resume\nPick a conversation to continue", initial, hasMore, -1, search)
			if err != nil {
				return "", true, err
			}
			if !okPick || idx < 0 || idx >= len(ids) {
				return "", true, nil
			}
			return ids[idx], true, nil
		}
	}

	// Line-based and scripted selectors have no filter box to back with SQL:
	// keep the single-page recent list for them.
	list, err := session.ListSessionsRecent(ctx, resumeSessionPageSize)
	if err != nil {
		return "", false, err
	}
	options, sessionIDs := toItems(list)
	if len(options) == 0 {
		return "", false, nil
	}
	idx, okPick, err := selector.SelectRich("Resume\nPick a conversation to continue", options, -1)
	if err != nil {
		return "", true, err
	}
	if !okPick || idx < 0 || idx >= len(sessionIDs) {
		return "", true, nil
	}
	return sessionIDs[idx], true, nil
}

func (s *ChatSession) hydrateRunUsage(runUsage *runUsageCarrier) {
	if s == nil || s.runSvc() == nil || runUsage == nil {
		return
	}
	if runUsage.in > 0 || runUsage.out > 0 {
		return
	}
	runID := strings.TrimSpace(runUsage.runID)
	if runID == "" {
		return
	}
	rn, err := s.runSvc().GetRun(context.Background(), runID)
	if err != nil || rn == nil {
		return
	}
	if rn.UsagePromptTokens > 0 {
		runUsage.in = rn.UsagePromptTokens
	}
	if rn.UsageCompletionTokens > 0 {
		runUsage.out = rn.UsageCompletionTokens
	}
}

// --- interactive slash panels (/status, /mcp) ---

// uiPanelPageRows is how many rows one PgUp/PgDn moves.
const uiPanelPageRows = 10

// uiPanel is one interactive panel owned by the main loop. It is composer
// state, not a modal: keys arrive through the loop's own event stream, UI
// notifications keep flowing (so the transcript above keeps streaming), and
// the panel yields the moment an approval or question needs the composer area.
type uiPanel struct {
	kind string // "status" | "mcp" | "lsp" | "peers" | "processes" | "anchors" | "shortcut" | "memory-recall"
	tab  int    // status: 0 = Status, 1 = Usage; shortcut: the group shown
	// tabCount is the number of tabs switchTab cycles; 0 means the status
	// default of 2. The /shortcut panel sets it to len(shortcutGroups).
	tabCount int
	// peers are the "peers" panel's rows: the roster the last change delivered,
	// updated in place when another one arrives, so the panel and the footer's
	// count cannot disagree.
	peers []tool.WorkTreePeer
	// expanded are the agents whose recent-write list the peers panel shows
	// open, by name. A click on the count opens one, a click on the label
	// closes it again.
	expanded map[string]bool
	// mcp navigation: page is "list", "detail", "tools", "tool" or
	// "resources"; lsp: "list" or "detail"; cursor indexes the page's
	// selectable rows. server is the open server's id on both panels.
	page   string
	cursor int
	server string
	tool   string
	// top asks the next draw to show the page from its first row: a page just
	// opened or a tab just switched.
	top bool
	// Per-server results the detail page shows in place: the last
	// Disable/Enable reply, an OAuth flow's URL and outcome, a resource list.
	notice    map[string]string
	auth      map[string]*panelAuthFlow
	resources map[string]*panelResources

	status    *turn.StatusReport
	inv       *turn.MCPInventory
	cancelMCP func() // stops the MCP status subscription
	// lsp is the open /lsp panel's snapshot; lspSession runs its actions,
	// cancelLSP stops the snapshot subscription.
	lsp        *event.LSPSnapshot
	lspSession lspPanelSession
	cancelLSP  func()
	// processes is the /processes panel's rows: the running snapshot the
	// engine answered on the last refresh — the panel removes nothing itself,
	// it re-reads (plan 520). processID is the open process; processLog is the
	// bounded log view the log page shows; processSession runs the engine's
	// stop and log calls.
	processes      []tool.ProcessInfo
	processSession processPanelSession
	processID      int
	processLog     *tool.ProcessLogView
	// btw is the /btw panel's own state (plan 541); nil on every other panel.
	btw       *btwPanelState
	session   panelSession
	sessionID string
	// anchors is the session-anchor list's snapshot (kind "anchors"): the
	// view's anchors as they were when the panel opened — excerpts derived
	// then, never per paint — with cursor indexing them. Only the titles and
	// the selection are read from it; a jump resolves against the renderer's
	// current paint by the same index. anchorsView is the view that snapshot
	// was taken from: a click on a subagent card while the list is open
	// switches views, and an index of the old view means nothing in the new
	// one, so a mismatched list closes without jumping.
	anchors     []anchorEntry
	anchorsView string
	// memoryRecall is the read-only memory recall overlay's own state (plan
	// 585): the collector's answer, the list order and the open entry. Nil on
	// every other panel.
	memoryRecall *memoryRecallPanelState
}

// panelAuthFlow is one OAuth flow started from the panel.
type panelAuthFlow struct {
	url    string
	result string // the outcome sentence; empty while the flow runs
}

// panelResources is one server's resource list, fetched off the main loop.
type panelResources struct {
	loading bool
	items   []mcp.ResourceInfo
	err     string
}

// panelSession is what a session must expose for the panels. Nothing here
// blocks the main loop: the OAuth flow and the resource list run off it and
// report back as UI notifications.
type panelSession interface {
	PanelStatusReport(sessionID string) (turn.StatusReport, error)
	PanelMCPInventory() (*turn.MCPInventory, error)
	PanelAuthenticateMCP(serverName string)
	PanelSetMCPDisabled(serverName string, disable bool) (string, error)
	PanelListMCPResources(serverName string)
	SubscribeMCPStatusTick() (cancel func(), ok bool)
}

// lspPanelSession is what a session must expose for the /lsp panel. It is a
// separate interface so the status and mcp test doubles do not have to grow
// LSP methods; every call returns at once — an install runs in the background
// and reports through the snapshot.
type lspPanelSession interface {
	PanelLSPSnapshot() (event.LSPSnapshot, error)
	PanelSetLSPEnabled(serverID string, enabled bool) (string, error)
	PanelRestartLSP(serverID string) (string, error)
	PanelInstallLSP(serverID string) (string, error)
	PanelResetLSPRecommendations() (string, error)
	SubscribeLSPStatus() (cancel func(), ok bool)
}

// processPanelSession is what a session must expose for the /processes panel
// (plan 520): the engine's running snapshot, its one stop helper and its
// bounded log view — the same three calls the REST endpoints and the go code
// use, so the terminal and the web can never disagree about what is running.
// Every call returns at once: the stop's wait is bounded by the engine.
type processPanelSession interface {
	PanelProcesses() ([]tool.ProcessInfo, error)
	PanelStopProcess(id int, reason string) (tool.ProcessInfo, error)
	PanelProcessLog(id, tail int) (tool.ProcessLogView, error)
}

// openStatusPanel builds the /status panel. Called from the slash dispatch on
// the main loop. A panel never opens while a modal owns the input.
func openStatusPanel(state *streamState) bool {
	ps, ok := state.session.(panelSession)
	if !ok || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	rep, err := ps.PanelStatusReport(state.sessionID)
	if err != nil {
		return false
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "status", status: &rep, session: ps, sessionID: state.sessionID, top: true}
	return true
}

// openShortcutPanel builds the /shortcut panel. Like every panel it never
// opens while a modal owns the input; unlike /status it needs no session
// report — the list is the terminal's own static copy.
func openShortcutPanel(state *streamState) bool {
	if state == nil || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "shortcut", tabCount: len(shortcutGroups), top: true}
	return true
}

// openMCPPanel builds the /mcp panel and subscribes to MCP status changes so
// the list repaints in place while a startup settles.
func openMCPPanel(state *streamState) bool {
	ps, ok := state.session.(panelSession)
	if !ok || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	inv, err := ps.PanelMCPInventory()
	if err != nil {
		return false
	}
	setUIPanelActive(true)
	panel := &uiPanel{
		kind: "mcp", page: "list", inv: inv, session: ps, sessionID: state.sessionID, top: true,
		notice: map[string]string{}, auth: map[string]*panelAuthFlow{}, resources: map[string]*panelResources{},
	}
	if cancel, subscribed := ps.SubscribeMCPStatusTick(); subscribed {
		panel.cancelMCP = cancel
	}
	state.panel = panel
	return true
}

// openLSPPanel builds the /lsp panel and subscribes to snapshot changes so a
// starting, indexing or installing server repaints in place.
func openLSPPanel(state *streamState) bool {
	ls, ok := state.session.(lspPanelSession)
	if !ok || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	snap, err := ls.PanelLSPSnapshot()
	if err != nil {
		return false
	}
	setUIPanelActive(true)
	panel := &uiPanel{
		kind: "lsp", page: "list", lsp: &snap, lspSession: ls, sessionID: state.sessionID, top: true,
		notice: map[string]string{},
	}
	if cancel, subscribed := ls.SubscribeLSPStatus(); subscribed {
		panel.cancelLSP = cancel
	}
	state.panel = panel
	return true
}

// openProcessesPanel builds the /processes panel (plan 520) from the engine's
// running snapshot: what this harness process's runners have running right now.
// The panel holds the snapshot as its rows — nothing is filtered or removed on
// this side, so the panel can only show what the engine answered.
func openProcessesPanel(state *streamState) bool {
	ps, ok := state.session.(processPanelSession)
	if !ok || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	infos, err := ps.PanelProcesses()
	if err != nil {
		return false
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{
		kind: "processes", page: "list", processes: infos, processSession: ps,
		sessionID: state.sessionID, top: true, notice: map[string]string{},
	}
	return true
}

// renderTurnEndedProcessesNotice appends the one status line that says the
// turn ended while the conversation's background processes did not (plan 654).
// Nothing when the count is zero: an ended turn with no background work is the
// ordinary case, not a fact worth a line.
func renderTurnEndedProcessesNotice(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil {
		return
	}
	n := sessionRunningProcessCount(state.processInfos, state.sessionID)
	if n < 1 {
		return
	}
	renderer.RenderFrame(Frame{Kind: FrameStatus, Title: fmt.Sprintf("Turn ended — %d background processes still running (/processes to view)", n), Final: true})
}

// closeUIPanel tears the panel down and hands the composer block back:
// EndOverlay is what erases the panel's taller block before the composer
// repaints underneath it.
func closeUIPanel(renderer *Renderer, state *streamState) {
	setUIPanelActive(false)
	if state.panel != nil {
		if state.panel.cancelMCP != nil {
			state.panel.cancelMCP()
		}
		if state.panel.cancelLSP != nil {
			state.panel.cancelLSP()
		}
		if state.panel.kind == memoryRecallPanelKind {
			// The recall overlay's read dies with it: nothing it still returns
			// may paint into a panel the reader has closed (plan 629).
			state.abandonMemoryRecallRead()
		}
	}
	state.panel = nil
	if renderer != nil {
		renderer.EndOverlay()
	}
}

// openPeerTreePanel opens the panel the footer's ⇄ N names: the other agents
// working in this conversation's directory tree, one row each. It is composer
// state like the slash panels — the transcript keeps streaming above it — and
// reads nothing here: the rows are the ones the last change delivered, so the
// panel and the count cannot disagree.
func openPeerTreePanel(renderer *Renderer, state *streamState) {
	if state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 || len(state.peerTree) == 0 {
		// A command panel (or a modal) is open: the footer is not on screen,
		// and a click that was read before the panel opened must not open
		// this one either. The guard never replaces or closes the open panel
		// (owner 2026-12-08).
		return
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "peers", peers: state.peerTree, top: true}
	drawUIPanel(renderer, state)
}

// openAnchorsPanel opens the session-anchor list (Ctrl+O, plan 549): one
// selectable row per anchor of the view on screen, the cursor on the
// highlighted anchor (the navigation cursor when set, else the reading-line
// one). Like the peers panel it is composer state, never a modal — the
// transcript keeps streaming above it — and it is a no-op when another
// panel is open, a modal owns the input, or the view has no anchors.
func openAnchorsPanel(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
		return
	}
	entries := renderer.AnchorEntries()
	if len(entries) == 0 {
		return
	}
	cursor := renderer.HighlightedAnchorIndex()
	if cursor < 0 || cursor >= len(entries) {
		cursor = 0
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{
		kind:        "anchors",
		anchors:     entries,
		anchorsView: renderer.ActiveView(),
		cursor:      cursor,
		top:         true,
	}
	drawUIPanel(renderer, state)
}

// refreshInventory rebuilds the mcp panel's data from the session. Building it
// never waits on the MCP startup, so the main loop calls it before every draw.
func (panel *uiPanel) refreshInventory() {
	if panel == nil || panel.kind != "mcp" || panel.session == nil {
		return
	}
	if inv, err := panel.session.PanelMCPInventory(); err == nil {
		panel.inv = inv
	}
}

// refreshLSP re-reads the /lsp panel's snapshot. It never blocks: an install
// or a probe still in flight reports through the next LSPStatusTickMsg.
func (panel *uiPanel) refreshLSP() {
	if panel == nil || panel.kind != "lsp" || panel.lspSession == nil {
		return
	}
	if snap, err := panel.lspSession.PanelLSPSnapshot(); err == nil {
		panel.lsp = &snap
	}
}

// refreshProcesses re-reads the /processes panel's rows from the engine. The
// engine's snapshot is the only source of rows: a process leaves the list when
// it is no longer in the snapshot, never because the panel guessed (plan 520).
// A failed read keeps the rows already on screen and says why.
func (panel *uiPanel) refreshProcesses() {
	if panel == nil || panel.kind != "processes" || panel.processSession == nil {
		return
	}
	infos, err := panel.processSession.PanelProcesses()
	if err != nil {
		panel.setProcessNotice(err.Error())
		return
	}
	panel.processes = infos
}

// setProcessNotice records the one line the processes pages show under their
// content: a stop's reply, a still-stopping warning, or a read's error.
func (panel *uiPanel) setProcessNotice(text string) {
	if panel == nil {
		return
	}
	if panel.notice == nil {
		panel.notice = map[string]string{}
	}
	panel.notice[""] = text
}

// handleUIPanelKey routes one event into the panel. Returns true while the
// panel stays open; false closes it.
func handleUIPanelKey(renderer *Renderer, state *streamState, ev inputEvent) bool {
	panel := state.panel
	if panel == nil {
		return false
	}
	if ev.kind != inputEventHotkey {
		// The raw reader keeps text out of its buffer while a panel is open,
		// so nothing else reaches here that the panel could act on.
		return true
	}
	switch ev.hotkey {
	case hotkeyOpenAnchors:
		// Ctrl+O toggles the list: an open anchors list closes, any other
		// panel keeps the key as an ignored no-op.
		if panel.kind == "anchors" {
			return false
		}
		return true
	case hotkeyEscapeInterrupt:
		// Esc returns to the previous level and closes only at the top.
		return panel.back()
	case hotkeyInterrupt:
		// Ctrl+C closes outright from any depth. On the /btw panel that takes
		// back a question still being answered (plan 541), as Esc does.
		if panel.kind == "btw" && panel.btw != nil {
			panel.btw.cancelPending()
		}
		return false
	case hotkeyPanelLeft:
		if panel.kind == "btw" {
			// ← is the earlier question (plan 541).
			panel.btw.step(panel, 1)
			return true
		}
		if panel.kind == memoryRecallPanelKind {
			// ← is the previous citation of the open entry (plan 585).
			panel.memoryRecall.stepCitation(panel, -1)
			return true
		}
		if panel.kind == "status" || panel.kind == "shortcut" {
			panel.switchTab(-1)
			return true
		}
		panel.back()
		return true
	case hotkeyPanelRight, hotkeyPanelTab:
		if panel.kind == memoryRecallPanelKind {
			// → is the next citation; Tab does nothing here.
			if ev.hotkey == hotkeyPanelRight {
				panel.memoryRecall.stepCitation(panel, 1)
			}
			return true
		}
		if panel.kind == "btw" {
			if ev.hotkey == hotkeyPanelTab {
				panel.btw.toggleActions(panel)
			} else {
				// → is the later question.
				panel.btw.step(panel, -1)
			}
			return true
		}
		if panel.kind == "status" || panel.kind == "shortcut" {
			panel.switchTab(1)
		}
		return true
	case hotkeyOverlayUp, hotkeyOverlayDown, hotkeyPanelPageUp, hotkeyPanelPageDown:
		step := 1
		if ev.hotkey == hotkeyPanelPageUp || ev.hotkey == hotkeyPanelPageDown {
			step = uiPanelPageRows
		}
		if ev.hotkey == hotkeyOverlayUp || ev.hotkey == hotkeyPanelPageUp {
			step = -step
		}
		if panel.kind == memoryRecallPanelKind && panel.memoryRecall != nil && panel.memoryRecall.detail >= 0 {
			// On the detail these keys scroll the Source block; the citation
			// the detail highlights is picked with ←/→.
			recallScrollSource(renderer, panel, step)
			return true
		}
		if rows := panelSelectableRows(panel); len(rows) > 0 {
			panel.cursor = clampInt(panel.cursor+step, 0, len(rows)-1)
			return true
		}
		// A page without a selection scrolls its content instead.
		if renderer != nil {
			renderer.ViewportScrollOverlay(step)
		}
		return true
	case hotkeyPanelAccept:
		if panel.kind == "anchors" {
			// Jump only while the list still describes the view on screen:
			// a view switch under an open list leaves its index naming
			// another view's anchor, so the list just closes.
			if renderer != nil && panel.anchorsView == renderer.ActiveView() &&
				panel.cursor >= 0 && panel.cursor < len(panel.anchors) {
				renderer.ViewportJumpToAnchor(panel.cursor)
			}
			return false // the list closes once the jump is made (or is stale)
		}
		if panel.kind == "btw" {
			panelAcceptBtw(renderer, panel)
			return true
		}
		panelAccept(panel)
		return true
	}
	return true
}

// recallScrollSource moves the open recall detail's Source block by step rows
// — ↑/↓ one row, PgUp/PgDn one page. Side by side the Source pane keeps a
// window of its own and the move lands on the row the pane can still start
// at, so a held key stops at either end; where the panel stacks its rows the
// Source lines are the panel's own body, which the renderer scrolls and clamps
// for every panel alike.
func recallScrollSource(renderer *Renderer, panel *uiPanel, step int) {
	if renderer == nil || panel == nil || panel.memoryRecall == nil {
		return
	}
	width := renderer.layoutTermWidth()
	if width-viewportRightPadding < recallSplitMinContentWidth {
		renderer.ViewportScrollOverlay(step)
		return
	}
	st := panel.memoryRecall
	p := buildUIPanel(panel, "", width)
	layout := p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(termHeightOrDefault())-1, 0, false)
	// The pane's position is brought into the layout this key is read against
	// first: a resize moves where the pane can start, and a key moves the window
	// from where the reader sees it rather than from a row it can no longer
	// start at (plan 629).
	top := layout.sideTop
	if st.sourceTop >= 0 {
		top = clampInt(st.sourceTop, 0, layout.sideMaxScroll)
	}
	st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)
}

// back returns to the previous mcp or lsp page; at the top it reports false,
// which closes the panel.
func (panel *uiPanel) back() bool {
	if panel.kind == "btw" {
		return panel.btwBack()
	}
	if panel.kind == memoryRecallPanelKind {
		// Esc leaves the detail for the list; on the list it closes.
		return panel.memoryRecall.back(panel)
	}
	if panel.kind == "processes" {
		switch panel.page {
		case "log":
			// The log goes back to the process it belongs to.
			panel.page = "detail"
		case "detail", "confirm":
			panel.page = "list"
		default:
			return false
		}
		panel.cursor = 0
		panel.top = true
		return true
	}
	if panel.kind == "lsp" {
		if panel.page != "detail" {
			return false
		}
		panel.page = "list"
		panel.cursor = 0
		// The cursor lands back on the row that was opened.
		for i, row := range panelSelectableRows(panel) {
			if row.action == panelOpenDetail && row.value == panel.server {
				panel.cursor = i
				break
			}
		}
		panel.top = true
		return true
	}
	if panel.kind != "mcp" {
		return false
	}
	previous := map[string]string{"detail": "list", "tools": "detail", "resources": "detail", "tool": "tools"}
	to, ok := previous[panel.page]
	if !ok {
		return false
	}
	// The cursor lands back on the row that was opened.
	from := panel.page
	panel.page = to
	panel.cursor = 0
	for i, row := range panelSelectableRows(panel) {
		if (from == "detail" && row.value == panel.server && row.action == panelOpenDetail) ||
			(from == "tool" && row.value == panel.tool) ||
			(from == "tools" && row.action == panelOpenTools) ||
			(from == "resources" && row.action == panelOpenResources) {
			panel.cursor = i
			break
		}
	}
	panel.top = true
	return true
}

func (panel *uiPanel) switchTab(step int) {
	n := panel.tabCount
	if n < 2 {
		n = 2
	}
	panel.tab = ((panel.tab+step)%n + n) % n
	panel.top = true
}

// isMouseInputEvent reports whether ev is a pointer event, which stays with
// the renderer even while a panel is the key target.
func isMouseInputEvent(ev inputEvent) bool {
	switch ev.kind {
	case inputEventMouseClick, inputEventMouseWheel, inputEventMouseMove,
		inputEventMousePress, inputEventMouseDrag, inputEventMouseRelease:
		return true
	}
	return false
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// panelAccept runs the highlighted row's action on the mcp, lsp or processes
// panel.
func panelAccept(panel *uiPanel) {
	if panel.kind == memoryRecallPanelKind {
		// Enter on a citation row is the citation switch itself: nothing else
		// to open from the detail.
		panel.memoryRecall.accept(panel)
		return
	}
	if panel.kind == "lsp" {
		panelAcceptLSP(panel)
		return
	}
	if panel.kind == "processes" {
		panelAcceptProcesses(panel)
		return
	}
	if panel.kind != "mcp" {
		return
	}
	rows := panelSelectableRows(panel)
	if panel.cursor < 0 || panel.cursor >= len(rows) {
		return
	}
	row := rows[panel.cursor]
	open := func(page string) {
		panel.page = page
		panel.cursor = 0
		panel.top = true
	}
	switch row.action {
	case panelOpenDetail:
		panel.server = row.value
		open("detail")
	case panelOpenTools:
		open("tools")
	case panelOpenTool:
		panel.tool = row.value
		open("tool")
	case panelOpenResources:
		panel.resources[panel.server] = &panelResources{loading: true}
		panel.session.PanelListMCPResources(panel.server)
		open("resources")
	case panelDisable, panelEnable:
		reply, err := panel.session.PanelSetMCPDisabled(row.value, row.action == panelDisable)
		if err != nil {
			reply = err.Error()
		}
		panel.notice[row.value] = reply
		panel.refreshInventory()
	case panelAuth:
		panel.auth[row.value] = &panelAuthFlow{}
		panel.session.PanelAuthenticateMCP(row.value)
	}
}

// applyAuth records an OAuth flow's progress for the detail page.
func (panel *uiPanel) applyAuth(msg MCPAuthMsg) {
	if panel == nil || panel.kind != "mcp" {
		return
	}
	st := panel.auth[msg.Server]
	if st == nil {
		st = &panelAuthFlow{}
		panel.auth[msg.Server] = st
	}
	if msg.URL != "" {
		st.url = msg.URL
	}
	if msg.Result != "" {
		st.result = msg.Result
	}
}

// applyResources records a fetched resource list for the resources page.
func (panel *uiPanel) applyResources(msg MCPResourcesMsg) {
	if panel == nil || panel.kind != "mcp" {
		return
	}
	panel.resources[msg.Server] = &panelResources{items: msg.Items, err: msg.Err}
}

type panelRowAction string

const (
	panelOpenDetail    panelRowAction = "detail"
	panelOpenTools     panelRowAction = "tools"
	panelOpenTool      panelRowAction = "tool"
	panelOpenResources panelRowAction = "resources"
	panelAuth          panelRowAction = "auth"
	panelDisable       panelRowAction = "disable"
	panelEnable        panelRowAction = "enable"

	panelLSPEnable    panelRowAction = "lsp-enable"
	panelLSPDisable   panelRowAction = "lsp-disable"
	panelLSPRestart   panelRowAction = "lsp-restart"
	panelLSPInstall   panelRowAction = "lsp-install"
	panelLSPResetRecs panelRowAction = "lsp-reset-recommendations"

	// The /processes panel's rows (plan 520): open one process's detail, read
	// its log, ask to stop it, confirm the stop, cancel it or refresh the list.
	panelProcessOpen    panelRowAction = "process-open"
	panelProcessRefresh panelRowAction = "process-refresh"
	panelProcessLog     panelRowAction = "process-log"
	panelProcessStop    panelRowAction = "process-stop"
	panelProcessConfirm panelRowAction = "process-confirm"
	panelProcessCancel  panelRowAction = "process-cancel"

	// panelAnchorJump is a row of the Ctrl+O session-anchor list (plan 549):
	// its value is the anchor's index.
	panelAnchorJump panelRowAction = "anchor-jump"
)

// anchorsPanelRows is the session-anchor list's rows: one per anchor in
// transcript order; value is the anchor's index.
func anchorsPanelRows(panel *uiPanel) []panelRow {
	rows := make([]panelRow, 0, len(panel.anchors))
	for i, a := range panel.anchors {
		rows = append(rows, panelRow{label: a.title, action: panelAnchorJump, value: strconv.Itoa(i)})
	}
	return rows
}

// processPanelLogLines is the /processes panel's log tail request: the engine's
// default line count, bounded to 2000 lines and 64 KiB by the engine itself.
const processPanelLogLines = 200

// processPanelRows is the /processes panel's cursor-addressable rows per page:
// one row per running process and a refresh row on the list; the log and stop
// actions of one process on its detail page; the confirm/cancel pair on the
// confirm page; a refresh row on the log page.
func processPanelRows(panel *uiPanel) []panelRow {
	if panel == nil {
		return nil
	}
	switch panel.page {
	case "detail":
		return []panelRow{
			{label: "Read the log", action: panelProcessLog, value: strconv.Itoa(panel.processID)},
			{label: "Stop the process", action: panelProcessStop, value: strconv.Itoa(panel.processID)},
		}
	case "confirm":
		return []panelRow{
			{label: "Stop it", action: panelProcessConfirm, value: strconv.Itoa(panel.processID)},
			{label: "Cancel", action: panelProcessCancel, value: ""},
		}
	case "log":
		return []panelRow{
			{label: "Refresh the log", action: panelProcessLog, value: strconv.Itoa(panel.processID)},
		}
	default: // list
		rows := make([]panelRow, 0, len(panel.processes)+1)
		for _, info := range panel.processes {
			rows = append(rows, panelRow{
				label:  fmt.Sprintf("#%d %s", info.ID, info.Command),
				action: panelProcessOpen, value: strconv.Itoa(info.ID),
			})
		}
		// The refresh row is always there — even an empty list has one row.
		rows = append(rows, panelRow{label: "Refresh the list", action: panelProcessRefresh})
		return rows
	}
}

// panelAcceptProcesses runs the highlighted /processes row. Reading a log and
// refreshing read the engine; stopping cannot happen on one Enter: the stop
// first moves to the confirm page, and only Enter on "Stop it" runs it.
func panelAcceptProcesses(panel *uiPanel) {
	rows := panelSelectableRows(panel)
	if panel.cursor < 0 || panel.cursor >= len(rows) {
		return
	}
	row := rows[panel.cursor]
	switch row.action {
	case panelProcessOpen:
		id, err := strconv.Atoi(row.value)
		if err != nil {
			return
		}
		panel.processID = id
		panel.page = "detail"
		panel.cursor = 0
		panel.top = true
	case panelProcessRefresh:
		panel.refreshProcesses()
	case panelProcessLog:
		if panel.processSession == nil {
			return
		}
		view, err := panel.processSession.PanelProcessLog(panel.processID, processPanelLogLines)
		if err != nil {
			panel.setProcessNotice(err.Error())
			return
		}
		panel.processLog = &view
		panel.page = "log"
		panel.cursor = 0
		panel.top = true
	case panelProcessStop:
		panel.page = "confirm"
		panel.cursor = 0
		panel.top = true
	case panelProcessConfirm:
		panel.confirmStopProcess()
	case panelProcessCancel:
		panel.page = "list"
		panel.cursor = 0
		panel.top = true
	}
}

// confirmStopProcess stops the process the confirm page names through the
// engine's one stop helper, with the panel's reason. Nothing is deleted here:
// the rows are re-read from the engine's snapshot afterwards, so a process
// that is still running stays listed — marked stopping — and a process that
// ended leaves only because the engine no longer reports it (plan 520).
func (panel *uiPanel) confirmStopProcess() {
	if panel.processSession == nil {
		panel.page = "list"
		return
	}
	id := panel.processID
	info, err := panel.processSession.PanelStopProcess(id, process.DefaultStopReason)
	switch {
	case errors.Is(err, tool.ErrProcessStillRunning):
		panel.setProcessNotice(fmt.Sprintf("#%d is still stopping and stays listed until it ends.", id))
	case err != nil:
		panel.setProcessNotice(err.Error())
	case info.Running:
		panel.setProcessNotice(fmt.Sprintf("#%d is still stopping and stays listed until it ends.", id))
	default:
		panel.setProcessNotice(fmt.Sprintf("Stopped process #%d.", id))
	}
	panel.refreshProcesses()
	panel.page = "list"
	panel.cursor = 0
	panel.top = true
}

// panelAcceptLSP runs the highlighted /lsp row: navigation moves pages, every
// action goes through the session and lands its reply (or its error text) in
// the notice the page shows in place.
func panelAcceptLSP(panel *uiPanel) {
	rows := panelSelectableRows(panel)
	if panel.cursor < 0 || panel.cursor >= len(rows) {
		return
	}
	row := rows[panel.cursor]
	run := func(key string, reply string, err error) {
		if err != nil {
			reply = err.Error()
		}
		panel.notice[key] = reply
		panel.refreshLSP()
	}
	switch row.action {
	case panelOpenDetail:
		panel.server = row.value
		panel.page = "detail"
		panel.cursor = 0
		panel.top = true
	case panelLSPEnable, panelLSPDisable:
		reply, err := panel.lspSession.PanelSetLSPEnabled(row.value, row.action == panelLSPEnable)
		run(row.value, reply, err)
	case panelLSPRestart:
		reply, err := panel.lspSession.PanelRestartLSP(row.value)
		run(row.value, reply, err)
	case panelLSPInstall:
		reply, err := panel.lspSession.PanelInstallLSP(row.value)
		run(row.value, reply, err)
	case panelLSPResetRecs:
		reply, err := panel.lspSession.PanelResetLSPRecommendations()
		run("", reply, err)
	}
}

// panelRow is one selectable row of an mcp page.
type panelRow struct {
	label  string
	action panelRowAction
	value  string
}

// panelSelectableRows returns the page's cursor-addressable rows, and only
// those: text a row cannot act on (a group title, "Required by config") is
// drawn around them, never selected.
func panelSelectableRows(panel *uiPanel) []panelRow {
	if panel == nil {
		return nil
	}
	if panel.kind == "lsp" {
		return lspPanelRows(panel)
	}
	if panel.kind == "processes" {
		return processPanelRows(panel)
	}
	if panel.kind == "btw" {
		return btwPanelRows(panel)
	}
	if panel.kind == "anchors" {
		return anchorsPanelRows(panel)
	}
	if panel.kind == memoryRecallPanelKind {
		return memoryRecallRows(panel)
	}
	if panel.inv == nil {
		return nil
	}
	switch panel.page {
	case "list":
		var rows []panelRow
		for _, group := range panel.inv.Groups {
			for _, e := range group.Entries {
				rows = append(rows, panelRow{label: e.Name, action: panelOpenDetail, value: e.Name})
			}
		}
		return rows
	case "detail":
		entry := panel.inv.Entry(panel.server)
		if entry == nil {
			return nil
		}
		var rows []panelRow
		if entry.ToolCount > 0 {
			rows = append(rows, panelRow{label: "View tools", action: panelOpenTools, value: entry.Name})
		}
		if entry.Resources {
			rows = append(rows, panelRow{label: "View resources", action: panelOpenResources, value: entry.Name})
		}
		if entry.CanAuth {
			rows = append(rows, panelRow{label: "Authenticate", action: panelAuth, value: entry.Name})
		}
		switch {
		case entry.Required:
		case entry.DisabledNext:
			rows = append(rows, panelRow{label: "Enable (takes effect in a new session)", action: panelEnable, value: entry.Name})
		default:
			rows = append(rows, panelRow{label: "Disable (takes effect in a new session)", action: panelDisable, value: entry.Name})
		}
		return rows
	case "tools":
		entry := panel.inv.Entry(panel.server)
		if entry == nil {
			return nil
		}
		rows := make([]panelRow, 0, len(entry.Tools))
		for _, t := range entry.Tools {
			rows = append(rows, panelRow{label: t.Name, action: panelOpenTool, value: t.Name})
		}
		return rows
	}
	return nil
}

// lspPanelRows returns the /lsp panel's rows: the list offers one row per
// server (snapshot order, enabled first) plus the recommendations switch-back
// when they are off; the detail page offers only the actions its state makes
// sense of.
func lspPanelRows(panel *uiPanel) []panelRow {
	if panel.lsp == nil {
		return nil
	}
	switch panel.page {
	case "list":
		rows := make([]panelRow, 0, len(panel.lsp.Servers)+1)
		for _, s := range panel.lsp.Servers {
			rows = append(rows, panelRow{label: s.ID, action: panelOpenDetail, value: s.ID})
		}
		if panel.lsp.RecommendationsDisabled {
			rows = append(rows, panelRow{label: "Turn recommendations back on", action: panelLSPResetRecs})
		}
		return rows
	case "detail":
		s := lspPanelServer(panel)
		if s == nil {
			return nil
		}
		var rows []panelRow
		if !s.Enabled && s.State != event.LSPStateBlocked {
			rows = append(rows, panelRow{label: "Enable", action: panelLSPEnable, value: s.ID})
		}
		if s.Enabled {
			rows = append(rows, panelRow{label: "Disable", action: panelLSPDisable, value: s.ID})
		}
		if s.Enabled {
			switch s.State {
			case event.LSPStateReady, event.LSPStateIndexing, event.LSPStateStarting, event.LSPStateFailed:
				rows = append(rows, panelRow{label: "Restart", action: panelLSPRestart, value: s.ID})
			}
		}
		if s.State == event.LSPStateNotInstalled && s.InstallCommand != "" && !s.Installing {
			rows = append(rows, panelRow{label: "Install: " + s.InstallCommand, action: panelLSPInstall, value: s.ID})
		}
		return rows
	}
	return nil
}

// lspPanelServer finds the detail page's server in the current snapshot.
func lspPanelServer(panel *uiPanel) *event.LSPServerStatus {
	if panel == nil || panel.lsp == nil {
		return nil
	}
	for i := range panel.lsp.Servers {
		if panel.lsp.Servers[i].ID == panel.server {
			return &panel.lsp.Servers[i]
		}
	}
	return nil
}
