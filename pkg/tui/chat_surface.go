// The chat surface: turn dispatch, approvals, attachments, and plan review.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// foregroundExecution marks a context as running inside this surface's
// foreground-locked execution for one conversation. The conversation's
// Foreground slot is held by the call that put the marker there, so an
// approval resume reached through that context must run the locked resume body
// directly instead of acquiring the (non-reentrant) lock again (plan 522
// A1/A2). It replaces the old process-wide surfaceSyncResume flag: synchrony
// is a property of the current dispatch context, not of the process.
type foregroundExecution struct {
	sessionID string
}

type foregroundExecutionKey struct{}

// foregroundExecutionSession reports the conversation whose foreground-locked
// execution ctx belongs to, when ctx carries the marker.
func foregroundExecutionSession(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	exec, ok := ctx.Value(foregroundExecutionKey{}).(*foregroundExecution)
	if !ok || exec == nil {
		return "", false
	}
	return exec.sessionID, true
}

// withForegroundMark returns base carrying the foreground-execution marker of
// src when src has one. Cancellation is deliberately not inherited.
func withForegroundMark(base, src context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if sid, ok := foregroundExecutionSession(src); ok {
		return context.WithValue(base, foregroundExecutionKey{}, &foregroundExecution{sessionID: sid})
	}
	return base
}

// lockForeground waits for one conversation's single Foreground slot. A
// surface with no locker configured runs without one. A cancelled wait
// returns the context's cause before anything has run (plan 522 A1).
func (s *ChatSession) lockForeground(ctx context.Context, sessionID string) (func(), error) {
	if s == nil || s.Env == nil || s.Env.Foreground == nil {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	unlock, err := s.Env.Foreground.Lock(ctx, strings.TrimSpace(sessionID))
	if err != nil {
		return nil, err
	}
	return unlock, nil
}

// withForegroundExecution is the one outer execution boundary a turn runs
// under (plan 522 A1): the normal surface dispatch and a detached wake both
// enter here, acquiring the conversation's single Foreground slot before the
// body runs. Every lock wait uses the caller's lifecycle context, so a
// cancelled wait leaves nothing behind — no user row, no approval take, no
// resume claim, no status change. The context handed to fn carries the
// session-id marker the approval paths read to know they are already inside
// the execution that holds the lock.
func (s *ChatSession) withForegroundExecution(ctx context.Context, sessionID string, fn func(ctx context.Context) error) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sid := strings.TrimSpace(sessionID)
	unlock, err := s.lockForeground(ctx, sid)
	if err != nil {
		return err
	}
	defer unlock()
	return fn(context.WithValue(ctx, foregroundExecutionKey{}, &foregroundExecution{sessionID: sid}))
}

func (s *ChatSession) DispatchSurfaceTurn(ctx context.Context, submission turn.TurnSubmission) error {
	if s == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	// Runner.Load and an applied configuration can replace the tool registry
	// after the UI installed its approval sink. Rebind at the turn boundary so
	// inline network and subagent approvals cannot silently degrade into hard
	// denials.
	s.syncToolApprovalHooks()
	sessionID := strings.TrimSpace(submission.SessionID)
	ch := strings.TrimSpace(submission.Channel)
	if ch == "" {
		ch = "tui"
	}
	// This call owns the whole turn, including the approval loop inside
	// dispatchSurfaceContent and the synchronous resume runs it drives, and
	// the conversation's single Foreground slot covers all of it.
	return s.withForegroundExecution(ctx, sessionID, func(ctx context.Context) error {
		// The dispatch-scoped turn input is retired at the end of the whole
		// dispatch+approval, still inside Foreground; an offscreen turn that
		// parked on an approval gate keeps it until its final resume or cancel
		// (plan 522 A1/A3).
		defer s.finishSurfaceExecution(sessionID)
		// A batch project's terminal is a viewer (plan 152): nothing typed here
		// starts or joins a conversation, so only the whitelisted commands reach
		// the ordinary path below.
		if s.batchSession(sessionID) || (sessionID == "" && s.BatchProject(ctx)) {
			return s.dispatchBatchViewerLine(ctx, sessionID, ch, submission)
		}
		return s.dispatchSurfaceContent(ctx, sessionID, ch, submission, nil)
	})
}

// DispatchPeerTurn runs a peer message as a turn of its conversation (plan 196
// §3.5). The envelope goes to the model exactly as it arrived, and nothing about
// it is parsed: not a slash command, not a skill reference, not an attachment.
// That is the whole difference from DispatchSurfaceTurn, and the reason a peer
// message enters here rather than there — the sender is another session, not
// somebody typing in this one.
//
// The row the turn leaves behind is meta with the prompt's own origin: "peer"
// for another session's letter, "peer_status" for a delivery note this process
// wrote, so a replay draws each as the card it was delivered as. The origin is
// the caller's, not a constant, because both prompts reach this one dispatch and
// a note stored as a letter replays as one, wrapper and all (plan 420).
//
// It is a detached-wake entry as well as the on-screen peer turn, so it is the
// same outer execution boundary the normal surface uses (plan 522 A1).
func (s *ChatSession) DispatchPeerTurn(ctx context.Context, sessionID, envelope, origin string) error {
	if s == nil {
		return nil
	}
	s.syncToolApprovalHooks()
	sid := strings.TrimSpace(sessionID)
	return s.withForegroundExecution(ctx, sid, func(ctx context.Context) error {
		defer s.finishSurfaceExecution(sid)
		text := strings.TrimSpace(envelope)
		if text == "" {
			return nil
		}
		parts := []llm.ContentPart{llm.Text(text)}
		row := llm.UserMessage(parts...)
		row.IsMeta = true
		row.Origin = origin
		return s.dispatchUserTurnContent(ctx, sid, "peer", text, text, text, parts,
			state.MessagePartsJSON(row, text), nil, "", "", "", nil, nil, false, "peer", io.Discard)
	})
}

// finishSurfaceExecution retires the dispatch-scoped state at the end of a
// surface dispatch, while the conversation's Foreground slot is still held. A
// turn that parked on an approval gate while its conversation was offscreen
// keeps its input runtime and queue alive: its final resume or cancel retires
// them (plan 522 A1/A3).
func (s *ChatSession) finishSurfaceExecution(sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if s.offscreenAwaitingApproval(sid) {
		return
	}
	s.discardTUITurnInput(sid, nil)
}

// offscreenAwaitingApproval reports whether sessionID is not the conversation
// on screen and its own turn is still parked on an approval gate.
func (s *ChatSession) offscreenAwaitingApproval(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return false
	}
	viewing := s.currentSessionID()
	if viewing == "" || viewing == sid {
		return false
	}
	return s.sessionAwaitingApproval(sid)
}

// sessionAwaitingApproval reports whether one conversation still holds a
// pending approval gate: the surface's in-memory record or the durable wait
// row the engine wrote.
func (s *ChatSession) sessionAwaitingApproval(sessionID string) bool {
	if s == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	if s.pendingApprovalFor(sid) != nil {
		return true
	}
	if gate := s.approvalGate(); gate != nil {
		return gate.Waiting(context.Background(), sid)
	}
	return false
}

// dispatchSurfaceContent is everything a submission does once it is allowed to
// be one: the slash command table, the skills a plain message names, its
// attachments, and the turn itself.
//
// batchInput rides along untouched to the engine. It is the whole turn's
// answer to "what did the surface send before it prepared the prompt", and the
// engine's admission check reads it instead of the prepared text.
func (s *ChatSession) dispatchSurfaceContent(ctx context.Context, sessionID, ch string, submission turn.TurnSubmission, batchInput *turn.BatchTurnInput) error {
	userText := submission.UserText
	if strings.HasPrefix(strings.TrimSpace(userText), "!") && len(submission.Attachments) == 0 {
		return s.RunSurfaceShellCommand(ctx, sessionID, ch, userText)
	}
	s.ensureSessionStartHooks(sessionID)
	// The tui/TUI path expands a slash command before dispatch, passing
	// the built prompt as UserText and the raw command (e.g. "/init") as
	// RawInput. Seed rawInput from it so the raw command is persisted as the
	// display-only content for resume replay, while UserText stays the model input.
	rawInput := strings.TrimSpace(submission.RawInput)
	// When the TUI surface path already parsed a /goal slash command
	// upstream, the submission carries the objective directly; prefer it
	// so the goal continuation loop fires without re-parsing.
	goalObjective := strings.TrimSpace(submission.GoalObjective)
	skillName := strings.TrimSpace(submission.SkillName)
	skillPath := strings.TrimSpace(submission.SkillPath)
	var skills []turn.SkillSelection
	// An image pasted at the start of the composer makes the line a plain
	// message: the composer's first token is the chip, so it classifies the draft
	// as text. Stripping the chip can leave UserText beginning "/" (or "!")
	// without the user having typed a leading command, so the surface must not
	// re-read it as one. LeadingImageChip carries that composer classification;
	// a command actually typed in front of an image is expanded upstream and does
	// not set it. A mid-sentence "/name" still names a skill below.
	res, ok := turn.Result{}, false
	if !submission.LeadingImageChip {
		res, ok = s.slashCommandResult(ctx, sessionID, ch, userText)
	}
	if ok {
		if res.ShouldContinueRun {
			skills = res.Skills
			next := strings.TrimSpace(res.ContinueInput)
			if next != "" {
				rawInput = userText
				userText = next
				submission.DisplayText = ""
				goalObjective = strings.TrimSpace(res.GoalObjective)
				skillName = strings.TrimSpace(res.SkillName)
				skillPath = strings.TrimSpace(res.SkillPath)
			}
		} else if res.Handled {
			if res.SelectSession {
				s.notifyUI(SessionSelectionRequestedMsg{})
			}
			if res.ManagePermissions {
				s.notifyUI(PermissionManagementRequestedMsg{})
			}
			if res.SelectSkill {
				s.notifyUI(SkillSelectionRequestedMsg{})
			}
			if res.Picker != nil {
				s.notifyUI(SlashPickerRequestedMsg{Picker: res.Picker})
			}
			if strings.TrimSpace(res.Reply) == "" &&
				!res.SessionChanged &&
				!res.ExitRequested &&
				!res.SelectSession &&
				!res.ManagePermissions &&
				!res.SelectSkill &&
				res.Picker == nil {
				return nil
			}
			// Slash replies are UI output only (R-model): never appended to
			// the transcript, never sent to the model. They surface as a
			// system report frame, not an assistant message — except when the
			// same result also switches the session: that reply travels with
			// the switch below and renders in the target session only after
			// the switch succeeded, so a failed activation cannot leave a
			// success line behind in the outgoing one.
			if strings.TrimSpace(res.Reply) != "" && !res.SessionSwitched {
				s.notifyUI(NewMessageMsg{Msg: Message{
					Kind:      MsgKindSystem,
					Content:   res.Reply,
					Timestamp: time.Now(),
				}})
			}
			if res.SessionChanged {
				s.notifyUI(SessionSwitchedMsg{
					SessionID: strings.TrimSpace(res.SessionID),
					Title:     strings.TrimSpace(res.SessionTitle),
					Reason:    strings.TrimSpace(res.Reply),
					Select:    res.SessionSwitched,
				})
			}
			if res.ExitRequested {
				s.notifyUI(QuitRequestedMsg{Reason: res.Reply})
			}
			return nil
		}
	} else {
		// A plain message is not a slash command, but a mid-sentence "/name"
		// still names a skill: the message runs as ordinary text and the
		// runner loads the named skills first (see turn.SkillReferences).
		skills = turn.SkillReferences(userText)
	}
	// @ mentions are resolved in the composer, not here: picking a file leaves
	// a bare path in the draft and picking an image attaches it outright, so a
	// submitted turn carries no mention syntax left to expand.
	parts := []llm.ContentPart(nil)
	userPartsJSON := ""
	displayText := strings.TrimSpace(submission.DisplayText)
	modelText := strings.TrimSpace(userText)
	if len(submission.Attachments) > 0 {
		var err error
		var warnings []string
		parts, modelText, displayText, warnings, err = turn.SurfaceTurnContentParts(userText, displayText, submission.Attachments, run.NativeMediaKinds(ctx, s.runner(), sessionID))
		if err != nil {
			return err
		}
		// An attachment the image ladder could not send is not a failed turn:
		// it was degraded to a note in the prompt, and the user is told the
		// same sentence here, so nobody waits for a picture that never left.
		if len(warnings) > 0 {
			s.notifyUI(NewMessageMsg{Msg: Message{
				Kind:      MsgKindSystem,
				Content:   strings.Join(warnings, "\n"),
				Timestamp: time.Now(),
			}})
		}
	}
	// Mentions add nothing to the prompt beyond the path the user typed, so
	// the model text is the submitted words and nothing else. Persisting
	// exactly that text as the stored parts is what lets the next turn replay
	// this one from a cached prefix instead of a perturbed one.
	rowContent := turn.DisplayTextOrUserText(userText, displayText)
	if len(submission.Attachments) > 0 {
		userPartsJSON = turn.BuildSurfaceUserPartsJSON(modelText, submission.Attachments)
	}
	// The conversation's Foreground slot is held by the outer
	// withForegroundExecution boundary in DispatchSurfaceTurn, across this
	// dispatch AND the interactive approval loop below (plan 522 A1).
	// The same gate read_file applies: a text-only session model refuses a
	// turn whose request would carry an image — attached now or already in
	// the conversation — with one actionable sentence, instead of sending a
	// request the provider would reject or dropping the image. Only the
	// request is refused: the message is still stored, so after /model the
	// conversation continues with every image in it.
	imageRefusal := run.ImageTurnRefusal(ctx, s.runner(), sessionID, len(submission.Attachments) > 0)
	if err := s.dispatchUserTurnContent(ctx, sessionID, ch, modelText, rowContent, rawInput, parts, userPartsJSON, imageRefusal, goalObjective, skillName, skillPath, skills, batchInput, submission.CallerRendersReturnedError, "", io.Discard); err != nil {
		return err
	}
	return s.runSurfaceApprovalLoop(ctx, sessionID)
}

// runSurfaceApprovalLoop puts this conversation's parked approval questions to
// the person, one at a time, until it owes no answer. It is the one approval
// loop of this surface: the dispatch calls it at the end of a turn that parked
// on a gate, and a switch back to a conversation that parked while off screen
// calls it again to re-ask what its turn could not (plan 522 B2/B3).
//
// A conversation this terminal is not showing is never asked here: the
// question stays parked, with the durable wait row its park already wrote, for
// the screen that shows that conversation. That is what keeps a background
// turn's gate from drawing over the conversation the reader is looking at.
func (s *ChatSession) runSurfaceApprovalLoop(ctx context.Context, sessionID string) error {
	sink := s.toolApprovalSinkGet()
	for s.surfaceNeedsToolApproval(ctx, sessionID) {
		if !s.approvalOnScreen(sessionID) {
			return nil
		}
		req, err := s.buildSurfaceToolApprovalRequest(ctx, sessionID)
		if err != nil {
			return err
		}
		if req == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		if sink == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		decision, perr := sink.PromptToolApproval(ctx, *req)
		if perr != nil {
			return perr
		}
		if err := s.completeSurfaceToolApprovalDecision(ctx, req.ActionID, decision); err != nil {
			return err
		}
		// The decision may have dispatched its continuation on a
		// lifecycle-bound resume goroutine (plan 522 A2) when this loop runs
		// outside the conversation's Foreground execution — the switch-back
		// re-ask path does. Let that resume consume the gate before reading it
		// again: re-reading an in-flight decision finds the gate still pending
		// and asks the same question a second time (plan 522 B3).
		s.awaitAsyncResumes(ctx, sessionID)
	}
	return nil
}

// resumeParkedApproval re-asks, on the screen that now shows sessionID, the
// approval its turn parked while the reader was looking elsewhere (plan 522
// B2/B3). It runs the same surface approval loop a turn runs, so the question,
// the answer and the continuation are the ones the person already knows: an
// approval resumes through the shared resume path, taking the conversation's
// Foreground slot before it does anything.
//
// Nothing is asked when the conversation owes no answer, so switching to a
// conversation that is simply idle costs nothing.
func (s *ChatSession) resumeParkedApproval(ctx context.Context, sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" || !s.approvalOnScreen(sid) {
		return
	}
	if !s.surfaceNeedsToolApproval(ctx, sid) {
		return
	}
	// One conversation owes one answer: a second switch back before this
	// question is answered must not put the same gate on screen twice.
	if !s.beginParkedApprovalAsk(sid) {
		return
	}
	defer s.endParkedApprovalAsk(sid)
	if err := s.runSurfaceApprovalLoop(ctx, sid); err != nil {
		telemetry.Emit(ctx, slog.LevelDebug, "log", "parked approval re-ask ended",
			slog.String("session", sid), slog.Any("err", err))
	}
}

// The batch viewer's vocabulary (plan 152). The terminal is English like the
// rest of it: one sentence for everything it refuses, and one for the command
// that replaces the ordinary submission.
const (
	// batchReadOnlyNotice answers anything that is not a whitelisted command.
	batchReadOnlyNotice = "Batch projects are read-only here. /resume opens a task execution, /continue resumes a stopped one."
	// batchContinueCommand resumes a stopped execution in this process.
	batchContinueCommand = "/continue"
)

// batchViewerCommands are the commands a batch project's terminal still obeys,
// by their bare names: looking at what ran, and closing the app. Everything
// else — every other builtin, every skill — is answered with
// batchReadOnlyNotice.
//
// The terminal enforces this in two places because it reaches a command through
// two doors: the composer's own slash dispatcher handles a typed line before any
// turn exists, and DispatchSurfaceTurn sees every other submission.
var batchViewerCommands = map[string]bool{
	"resume":   true,
	"status":   true,
	"project":  true,
	"help":     true,
	"exit":     true,
	"continue": true,
}

// batchViewerCommandName is the bare command name a submitted line names, ""
// when the line names none. It is the same first-token reading the slash
// dispatcher does, so both doors agree on what "/status now" asks for.
func batchViewerCommandName(line string) string {
	toks := strings.Fields(strings.TrimSpace(line))
	if len(toks) == 0 || !strings.HasPrefix(toks[0], "/") {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(toks[0], "/"))
}

// dispatchBatchViewerLine is the submission path in a batch project: a
// conversation nobody types into. A whitelisted command takes the ordinary
// path; /continue resumes a stopped execution here; anything else — plain
// text, another command, an attachment — is refused with one sentence.
func (s *ChatSession) dispatchBatchViewerLine(ctx context.Context, sessionID, ch string, submission turn.TurnSubmission) error {
	line := strings.TrimSpace(submission.UserText)
	// An attachment is a turn's payload whatever the text beside it says, and
	// a batch project takes none from a viewer.
	if len(submission.Attachments) > 0 {
		s.notifyBatchViewerNotice(batchReadOnlyNotice)
		return nil
	}
	name := batchViewerCommandName(line)
	if line == batchContinueCommand {
		return s.dispatchBatchContinue(ctx, sessionID, ch, submission)
	}
	if batchViewerCommands[name] {
		return s.dispatchSurfaceContent(ctx, sessionID, ch, submission, nil)
	}
	s.notifyBatchViewerNotice(batchReadOnlyNotice)
	return nil
}

// dispatchBatchContinue resumes a stopped execution of the task this
// conversation is, in this process, as an ordinary turn: it streams while it
// runs and is still unattended and sandboxed.
//
// The admission is read-only — it never records input and never moves the
// execution's status — and the transition itself happens inside Submit, under
// the session lock. That is why the turn carries an empty BatchInput: the
// engine's admission is the only thing that may start the execution.
func (s *ChatSession) dispatchBatchContinue(ctx context.Context, sessionID, ch string, submission turn.TurnSubmission) error {
	store := s.projectStoreFor()
	adm, err := turn.AdmitBatchTurn(ctx, store, sessionID, "", false)
	if err != nil {
		s.notifyBatchViewerNotice(batchAdmissionSentence(err))
		return nil
	}
	if adm.Kind != turn.BatchTurnContinue {
		// Only a stopped execution continues: a pending one has not started
		// yet, and starting it is the business system's call, not this
		// terminal's.
		s.notifyBatchViewerNotice("This execution is not open for a turn yet.")
		return nil
	}
	submission.UserText = adm.Input
	submission.RawInput = batchContinueCommand
	// Nothing of the typed line is shown: the turn on screen is the
	// continuation prompt the engine chose, exactly as a resumed run replays.
	submission.DisplayText = ""
	return s.dispatchSurfaceContent(ctx, sessionID, ch, submission, &turn.BatchTurnInput{Text: "", HasAttachments: false})
}

// batchAdmissionSentence is how the viewer answers an admission the engine
// refused: the three states a reader can meet in a batch project get a
// sentence of the terminal's own, and anything else keeps the engine's.
func batchAdmissionSentence(err error) string {
	var refusal *turn.BatchRefusal
	if !errors.As(err, &refusal) || refusal == nil {
		return err.Error()
	}
	switch refusal.Code {
	case turn.BatchCodeRunning:
		return "This execution is still running."
	case turn.BatchCodeFinished:
		return "This execution has finished; start a new execution of the task from the web or the API."
	case turn.BatchCodeNoTask:
		return "This conversation is not a task execution."
	default:
		return refusal.Message
	}
}

// notifyBatchViewerNotice says one thing to the reader without touching the
// transcript's conversation: the same system frame the slash replies use.
func (s *ChatSession) notifyBatchViewerNotice(text string) {
	if s == nil {
		return
	}
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindSystem,
		Content:   text,
		Timestamp: time.Now(),
	}})
}

func (s *ChatSession) EnsureSurfaceTranscript(ctx context.Context, sessionID string) error {
	if s == nil || s.sessStore() == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	return s.sessStore().Ensure(ctx, sid, sid)
}

func (s *ChatSession) PreferredSurfaceTranscriptSessionID(ctx context.Context) string {
	if s == nil || s.sessStore() == nil {
		return ""
	}
	sid, err := s.sessStore().SessionIDWithLatestMessage(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sid)
}

func (s *ChatSession) ClearSurfaceSession(ctx context.Context, sessionID string) error {
	if s == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}

	if s.sessStore() != nil {
		var snapshots turn.SnapshotStore
		if s.runner() != nil && s.Env.Tools() != nil {
			snapshots = s.Env.Tools()
		}
		if err := turn.ClearContext(ctx, s.sessStore(), snapshots, sid); err != nil {
			return err
		}
	}

	// The token budget footer shows the whole window again until the next
	// assembly measures it.
	if postMsg, ok := s.tokenBudgetResetMessage(sid); ok {
		s.notifyUI(postMsg)
	}

	return nil
}

func (s *ChatSession) ListSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error) {
	if s == nil || s.sessStore() == nil {
		return nil, nil
	}
	// A session bound to a project lists only that project's conversations:
	// /resume continues one in the project this surface is running, never a
	// conversation from another directory.
	if projectID := strings.TrimSpace(s.ProjectID); projectID != "" {
		rows, err := s.sessStore().ListSessionsForProject(ctx, projectID, limit, 0)
		if err != nil {
			return nil, err
		}
		return s.withExecutionStatuses(ctx, rows), nil
	}
	rows, err := s.sessStore().ListSessionsRecent(ctx, limit)
	if err != nil {
		return nil, err
	}
	return s.withExecutionStatuses(ctx, rows), nil
}

// SessionTitle names one session by id — "" when it has none — the same
// store contract the /resume picker and the terminal title read.
func (s *ChatSession) SessionTitle(ctx context.Context, id string) (string, error) {
	if s == nil || s.sessStore() == nil {
		return "", nil
	}
	return s.sessStore().SessionTitle(ctx, id)
}

// ListSessionsRecentPaged backs the /resume picker's lazy browsing: it reads
// one LIMIT/OFFSET page per call so an arbitrarily long session history can be
// scrolled without ever loading it whole. Like ListSessionsRecent it is
// scoped to the session's own project when it has one.
func (s *ChatSession) ListSessionsRecentPaged(ctx context.Context, limit, offset int) ([]state.SessionSummary, error) {
	if s == nil || s.sessStore() == nil {
		return nil, nil
	}
	if projectID := strings.TrimSpace(s.ProjectID); projectID != "" {
		rows, err := s.sessStore().ListSessionsForProject(ctx, projectID, limit, offset)
		if err != nil {
			return nil, err
		}
		return s.withExecutionStatuses(ctx, rows), nil
	}
	rows, err := s.sessStore().ListSessionsRecentPaged(ctx, limit, offset)
	if err != nil {
		return nil, err
	}
	return s.withExecutionStatuses(ctx, rows), nil
}

// withExecutionStatuses appends how each batch execution among rows ended
// (` running` and the like), so /resume in a batch project reads as a task
// history rather than a list of identical titles. Everything else — an
// ordinary conversation, a conversation in another kind of project — is left
// exactly as the store returned it.
func (s *ChatSession) withExecutionStatuses(ctx context.Context, rows []state.SessionSummary) []state.SessionSummary {
	if s == nil || len(rows) == 0 || !s.BatchProject(ctx) {
		return rows
	}
	store := s.projectStoreFor()
	if store == nil {
		return rows
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	statuses, err := store.ExecutionStatuses(ctx, ids)
	if err != nil || len(statuses) == 0 {
		return rows
	}
	for i := range rows {
		if status := strings.TrimSpace(statuses[rows[i].ID]); status != "" {
			rows[i].Title = strings.TrimSpace(rows[i].Title) + " " + status
		}
	}
	return rows
}

// displayTextOrUserText moved to pkg/turn.DisplayTextOrUserText (P5-2): a
// pure function with no ChatSession dependency, so it belongs in the lower
// layer that owns canonical turn input normalization.

func (s *ChatSession) SetToolApprovalSink(sink turn.ToolApprovalDecisionSink) {
	if s == nil {
		return
	}
	s.toolApprovalMu.Lock()
	s.toolApprovalSink = sink
	s.toolApprovalMu.Unlock()
	s.syncToolApprovalHooks()
}

func (s *ChatSession) syncToolApprovalHooks() {
	if s.runner() == nil || s.Env.Tools() == nil {
		return
	}
	sink := s.toolApprovalSinkGet()
	if sink == nil {
		s.Env.Tools().SetSubagentApprovalHook(nil)
		s.Env.Tools().SetInlineApprovalHook(nil)
		return
	}
	// A subagent that hits an approval gate is asked here too, so its run and
	// the tool call that dispatched it both stay alive while the user answers.
	s.Env.Tools().SetSubagentApprovalHook(s.resolveSubagentApproval)
	// The primary agent's own gates are asked here as well, where the call is,
	// so the turn keeps running while the user answers (plan 127).
	s.Env.Tools().SetInlineApprovalHook(s.resolveInlineApproval)
}

func (s *ChatSession) baseApprovalRequest(src turn.ApprovalSource) (turn.ToolApprovalRequest, safety.ToolApprovalSuggestion, bool) {
	return turn.BuildToolApprovalRequest(src, s.approvalEvaluator())
}

// approvalEvaluator supplies the permission explanation an approval request
// carries. Nil when there is no runner, which leaves the request unexplained
// rather than wrongly explained.
func (s *ChatSession) approvalEvaluator() turn.ApprovalEvaluator {
	if s == nil || s.runner() == nil {
		return nil
	}
	return s.runner()
}

func (s *ChatSession) toolApprovalSinkGet() turn.ToolApprovalDecisionSink {
	if s == nil {
		return nil
	}
	s.toolApprovalMu.Lock()
	defer s.toolApprovalMu.Unlock()
	return s.toolApprovalSink
}

func (s *ChatSession) surfaceNeedsToolApproval(ctx context.Context, sessionID string) bool {
	if s == nil {
		return false
	}
	if s.hasPendingToolApproval() {
		return true
	}
	return s.approvalGate().Waiting(ctx, sessionID)
}

// approvalGate is the shared pending-approval lookup, pointed at this
// session's stores. The in-memory approval the TUI is already holding names
// the parked run, which saves the store search on the common path.
func (s *ChatSession) approvalGate() *turn.PendingApprovalGate {
	if s == nil || s.runSvc() == nil {
		return nil
	}
	gate := &turn.PendingApprovalGate{
		Runs: s.runSvc(),
		RunIDHint: func() string {
			if p := s.peekPendingApproval(); p != nil {
				return p.RunID
			}
			return ""
		},
		// The plan a parked plan gate is asking about resolves against the
		// per-agent state root (workspace root), NOT s.home(), and through the
		// ownership record: state.PlanSetForSession(projectRoot, stateRoot,
		// sessionID) is the same resolution the plan-mode LLM wrapper,
		// enter/exit_plan_mode tools and write_file/edit_file gating all use.
		// The main agent's root is <home>/workspace, so using s.home() here
		// would resolve a different directory and the overlay would show
		// "No plan found". The project root comes from the same runner
		// accessor ProjectRoot below uses.
		PlanScope: func(context.Context, string) (string, string) {
			return s.stateRoot(), runnerProjectKey(s.runner())
		},
		// The models a review may be handed to come from the active agent's
		// configured provider chain, with the model in force for the
		// conversation under review marked current.
		ReviewModels: func(sessionID string) []turn.PlanReviewModelOption {
			sel := s.sessionModelState(sessionID)
			return turn.PlanReviewModelOptions(
				modelConfigFromChatSession(s), chatSessionActiveAgentName(s), sel.ModelID, sel.Provider, sel.Model,
			)
		},
		// The project root the plan-directory wiring uses. A hand-off no longer depends on it (plan 439).
		ProjectRoot: func(_ context.Context, sessionID string) string {
			// The same accessor the plan-directory wiring uses: approval reads the
			// directory the model was told to write into.
			return s.planProjectRoot(strings.TrimSpace(sessionID))
		},
	}
	if s.actionSvc() != nil {
		gate.Actions = s.actionSvc()
	}
	if s.runner() != nil {
		gate.Evaluator = s.runner()
	}
	return gate
}

func (s *ChatSession) buildSurfaceToolApprovalRequest(ctx context.Context, sessionID string) (*turn.ToolApprovalRequest, error) {
	// Everything the request carries — the parked call's identity, the plan
	// file path, the review models, the reviews already collected — comes
	// from the shared gate; nothing here is this surface's own.
	return s.approvalGate().Pending(ctx, sessionID)
}

func (s *ChatSession) completeSurfaceToolApprovalDecision(ctx context.Context, actionID string, decision turn.ToolApprovalDecision) (err error) {
	return s.completeSurfaceApproval(ctx, actionID, decision, nil)
}

// completeInPlaceApprovalDecision completes the decision of a gate answered
// where its call waits: the turn never stopped on it, so nothing below may
// dispatch a resume or cancel the run — the waiting call itself proceeds on
// the outcome the hook carries back.
func (s *ChatSession) completeInPlaceApprovalDecision(ctx context.Context, actionID string, decision turn.ToolApprovalDecision, inPlace bool) (err error) {
	return s.completeSurfaceApproval(ctx, actionID, decision, &ApprovalSubmit{InPlace: inPlace})
}

func (s *ChatSession) completeSurfaceApproval(ctx context.Context, actionID string, decision turn.ToolApprovalDecision, audit *ApprovalSubmit) (err error) {
	if s == nil || s.actionSvc() == nil {
		return fmt.Errorf("nil session or action service")
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return fmt.Errorf("empty action id")
	}
	if decision.RequestPlanReview != nil {
		return s.completeSurfacePlanReviewRequest(ctx, actionID, *decision.RequestPlanReview, decision.Effort)
	}
	if decision.RequestPlanReviewAgain {
		return s.completeSurfacePlanReviewAgain(ctx, actionID)
	}
	act, aerr := s.actionSvc().Get(ctx, actionID)
	if aerr != nil || act == nil {
		return fmt.Errorf("load action: %w", aerr)
	}
	sub := ApprovalSubmit{
		ActionID:  actionID,
		Approved:  decision.Approved,
		Cancelled: decision.Cancelled,
		KeyChord:  "forebrain-tui-permission",
	}
	if audit != nil {
		sub = *audit
		sub.ActionID = actionID
		sub.Approved = decision.Approved
		sub.Cancelled = decision.Cancelled
		if strings.TrimSpace(sub.KeyChord) == "" {
			sub.KeyChord = "forebrain-tui-permission"
		}
	}
	// The surface knows the conversation this gate belongs to, so the cancel
	// dispatch names it rather than looking it up from the run.
	abort := func(_ context.Context, id string) bool { return s.abortPendingApproval(act.SessionID, id) }
	// A cancelled gate of the primary agent's own turn does not tear the run
	// down: the refusal without words is recorded on the parked call and the
	// turn ends there, finished like a cancel (plan 129). Everything else a
	// cancel can mean — a subagent's own gate, an inline network question —
	// keeps the direct abort. An in-place answer never cancels anything: the
	// call waiting on it ends the turn itself.
	cancelDispatch := abort
	if agentID, _ := turn.ActionSubagent(act); agentID == "" && !actionNetworkInline(act) && !sub.InPlace {
		cancelDispatch = func(dctx context.Context, id string) bool {
			if s.resumeAfterRejectedStop(dctx, id) {
				return true
			}
			// No pending state, or a wait row too old to carry a snapshot:
			// nothing to record the refusal on, so the direct cancel those
			// rows always had is what ends the run.
			return abort(dctx, id)
		}
	}
	if act != nil && act.Kind == "user_interaction" {
		sub.PolicyKind = "user_interaction"
		sub.AskAnswerJSON = strings.TrimSpace(decision.AskAnswerJSON)
	}
	if act.Kind == "user_interaction" && decision.Approved {
		s.submitAskUserQuestionApproval(ctx, sub)
		return nil
	}
	choice := approvalChoice(act, decision)
	service := turn.ApprovalService{Actions: s.actionSvc(), Policy: s.runner()}
	result, err := service.Decide(ctx, actionID, turn.ApprovalReply{
		Choice: choice, Update: decision.Update,
		// The stored reason is the user's own words: it is what the denial
		// card and the approval-resolved event print. The reviews a denied
		// plan collected reach the model when the denial is resumed, composed
		// there (resumeAgentContext), so the conversation never displays them.
		Permissions: decision.RequestPermissionsResponse, Reason: decision.DenyReason, ClearContext: decision.ClearContext, PlanOnly: decision.PlanOnly,
		AskAnswerJSON: decision.AskAnswerJSON,
		HandOffModel:  handOffModelOf(decision.HandOffModel, decision.Effort),
	})
	if err != nil {
		return err
	}
	if result.Idempotent {
		// An approved answer's retry is still an approval: it ends any review
		// still running against the plan, exactly as the first response did.
		if result.Approved && strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
			s.cancelInFlightPlanReview(actionID)
		}
		if sub.InPlace {
			// The waiting call carries this outcome itself; an in-place
			// answer has no continuation to redispatch.
			return nil
		}
		if result.Cancelled {
			s.retryResumeDispatch(ctx, actionID, "cancel", cancelDispatch)
		} else if result.Denied {
			s.retryResumeDispatch(ctx, actionID, "deny", s.resumeAfterDenial)
		} else {
			s.retryResumeDispatch(ctx, actionID, "approve", s.resumeAfterApproval)
		}
		return nil
	}
	if result.Action != nil {
		agentID, subagentType := turn.ActionSubagent(result.Action)
		runID := ""
		sessionID := result.Action.SessionID
		if s.runSvc() != nil {
			if foundRunID, _, findErr := s.runSvc().FindRunByAction(ctx, result.Action.ID); findErr == nil {
				runID = strings.TrimSpace(foundRunID)
				if sessionID == "" {
					if runRecord, runErr := s.runSvc().GetRun(ctx, runID); runErr == nil && runRecord != nil {
						sessionID = strings.TrimSpace(runRecord.SessionID)
					}
				}
			}
		}
		_ = s.publishRunEvent(ctx, event.NewRunEvent(
			"approval-resolved:"+result.Action.ID+":"+string(result.Action.Status), runID, sessionID,
			event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
				ActionID: result.Action.ID, ActionKind: result.Action.Kind, Decision: string(result.Action.Status),
				Reason: result.Action.Error, AgentID: agentID, SubagentType: subagentType,
			}, time.Now(),
		))
	}
	if result.Approved {
		// Approving the plan a review is second-guessing ends the review: its
		// result has no decision left to inform, so stop it rather than let it
		// deliver against a gate that is already closed.
		if strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
			s.cancelInFlightPlanReview(actionID)
		}
		if s.runner() != nil {
			s.refreshSandboxRuntime()
		}
	}
	if decision.ClearContext {
		if sid := act.SessionID; sid != "" {
			if cerr := s.ClearSurfaceSession(ctx, sid); cerr != nil {
				telemetry.Emit(ctx, slog.LevelWarn, "log", "tool approval clear context failed",
					slog.String("session", sid), slog.Any("err", cerr))
			}
		}
		s.markPendingApprovalClearedContext(actionID)
	}
	if sub.InPlace {
		// The decision is recorded; the call waiting in place proceeds on it.
		// Dispatching a resume here would start a second execution of the
		// same run while the hook's caller is still inside its turn.
		return nil
	}
	if result.Cancelled {
		s.retryResumeDispatch(ctx, actionID, "cancel", cancelDispatch)
	} else if result.Denied {
		s.retryResumeDispatch(ctx, actionID, "deny", s.resumeAfterDenial)
	} else {
		s.retryResumeDispatch(ctx, actionID, "approve", s.resumeAfterApproval)
	}
	return nil
}

// retryResumeDispatch retries dispatch (one of abortPendingApproval,
// resumeAfterDenial, resumeAfterApproval) a few times before giving up.
//
// The decision this action just received (service.Decide, above) has already
// been persisted by the time this runs — only the in-process dispatch that
// turns it into an actual resumed run can still fail. dispatch returns false
// when takePendingApprovalForAction can't find the pending state yet, or
// when run.Controller.ClaimResume finds the run's in-memory phase hasn't
// caught up to Waiting — both are narrow timing windows relative to the wait
// this same decision is resolving, not a permanent condition, so retrying
// the same dispatch call (not re-deciding) is the correct recovery: without
// it, a decision that lands in that window is silently dropped and the run
// is left waiting on an action that will never be decided again, which is a
// real defect a live user could hit, not just a test-timing artifact
// (found while stress-testing pkg/tui's characterization suite under -race).
//
// The dispatch context rides along: the resume paths read its
// foreground-execution marker to tell a synchronous resume inside the
// dispatch (which already holds the conversation's lock) from an asynchronous
// one (which must acquire it first) — plan 522 A2.
func (s *ChatSession) retryResumeDispatch(ctx context.Context, actionID, label string, dispatch func(context.Context, string) bool) {
	if dispatch(ctx, actionID) {
		return
	}
	const attempts = 5
	for i := 1; i < attempts; i++ {
		time.Sleep(20 * time.Millisecond)
		if dispatch(ctx, actionID) {
			return
		}
	}
	telemetry.Emit(context.Background(), slog.LevelError, "log", "tool approval dispatch failed",
		slog.String("label", label), slog.Int("attempts", attempts), slog.String("action_id", actionID))
}

// actionNetworkInline reports whether an action is an inline network
// permission question — the one cancel kind that owns no turn to stop, so a
// refusal of it stays a plain cancel.
func actionNetworkInline(act *state.Action) bool {
	if act == nil {
		return false
	}
	var payload struct {
		NetworkInline bool `json:"network_inline"`
	}
	return json.Unmarshal([]byte(act.PayloadJSON), &payload) == nil && payload.NetworkInline
}

func approvalChoice(act *state.Action, decision turn.ToolApprovalDecision) string {
	if decision.AskClarify {
		// The ask's clarify is its own decision: the engine composes the words
		// and records the denial, so it must not read as an ordinary refuse.
		return "clarify"
	}
	if decision.Cancelled {
		return "cancel"
	}
	if !decision.Approved {
		return "deny"
	}
	if act != nil && strings.EqualFold(act.Kind, "request_permissions") {
		if response := decision.RequestPermissionsResponse; response != nil {
			if response.Scope == safety.GrantScopeSession {
				return "grant_for_session"
			}
		}
		return "grant_for_turn"
	}
	return "accept"
}

// approvalDecisionActionStatus is the status the action service stores for a
// decision, derived here rather than read back afterwards.
//
// The display record of an approval has to be written before the decision is
// applied - it is what the user just watched happen - so the recorder cannot
// wait for the action row to name its own status. The event id it derives
// (approval-resolved:<action>:<status>) is the same id the post-decision
// publish uses, and the store keeps whichever arrived first, so a mapping that
// drifted by one status would show one decision twice on resume.
//
// Empty means the decision resolves nothing, which only a plan-review request
// does; approvalDisplayRecord is what turns that into a record of its own.
func approvalDecisionActionStatus(actionKind string, decision turn.ToolApprovalDecision) string {
	switch {
	case decision.RequestPlanReview != nil, decision.RequestPlanReviewAgain:
		return ""
	case decision.Cancelled:
		return string(state.ActionCancelled)
	case decision.Denied:
		return string(state.ActionDenied)
	case decision.Approved && strings.EqualFold(strings.TrimSpace(actionKind), "user_interaction"):
		return string(state.ActionAnswered)
	case decision.Approved:
		return string(state.ActionApproved)
	default:
		return ""
	}
}

// approvalDisplayDecisionReviewRequested is the decision a plan-review record
// carries. It is not an action status and never will be: the action is still
// pending when the line is printed. It exists so the record says what happened
// rather than leaving the field blank for a reader to guess at.
const approvalDisplayDecisionReviewRequested = "review_requested"

// approvalDisplayRecord names the display record one decision produces: the
// event id it is stored under and the decision it reports.
//
// A resolution borrows the id the post-decision publish builds from the stored
// action, so the two writes collapse into one event. A plan-review request is
// not a resolution - it leaves the gate open and the user answers it again
// afterwards - but it does print a line, so it gets an id of its own, keyed by
// the model that was asked, rather than claiming a decision nobody made. ok is
// false when the decision names no record at all.
func approvalDisplayRecord(actionID, actionKind string, decision turn.ToolApprovalDecision, previousReviewID string) (id string, reportedDecision string, ok bool) {
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return "", "", false
	}
	if review := decision.RequestPlanReview; review != nil {
		// The row the request names joins the chain when the view gave one, so
		// asking twin rows of one provider/model for a review leaves two
		// records rather than one; a selection recorded before ids existed
		// keeps the chain it has always had.
		id := "approval-review:" + actionID + ":"
		if row := strings.TrimSpace(review.ID); row != "" {
			id += row + ":"
		}
		return id + strings.TrimSpace(review.Provider) + ":" + strings.TrimSpace(review.Model),
			approvalDisplayDecisionReviewRequested, true
	}
	if decision.RequestPlanReviewAgain {
		// The same chain a review request uses, keyed by the review it
		// continues: asking twice — review, revise, review again — leaves one
		// record per ask rather than overwriting the first.
		if previousReviewID == "" {
			return "", "", false
		}
		return "approval-review:" + actionID + ":again:" + previousReviewID,
			approvalDisplayDecisionReviewRequested, true
	}
	status := approvalDecisionActionStatus(actionKind, decision)
	if status == "" {
		return "", "", false
	}
	return approvalResolvedEventID(actionID, status), status, true
}

// approvalResolvedEventID is the identity of an approval's display record. It
// is deliberately the same string chain the post-decision publish builds from
// the stored action, so the two writes collapse into one event.
func approvalResolvedEventID(actionID, actionStatus string) string {
	return "approval-resolved:" + strings.TrimSpace(actionID) + ":" + strings.TrimSpace(actionStatus)
}

func (s *ChatSession) SurfaceTranscriptMessages(ctx context.Context, sessionID string) ([]state.Message, error) {
	if s == nil || s.sessStore() == nil {
		return nil, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, nil
	}
	// Resume replay shows the user their full scrollable history, so read the
	// entire on-disk transcript rather than ListRecentMessages' compacted/cleared
	// model-context projection. The model transcript also contains runtime
	// meta messages the live conversation never rendered: the cached
	// <forebrain_environment_context> block, and the context-clear anchor's
	// copy of the gated assistant row. IsMeta is persisted structurally in
	// PartsJSON; do not infer this from message text, because a user may
	// legitimately type the same tags themselves. The marker is role-blind for
	// the same reason it is text-blind: it means "no surface drew this row",
	// whichever role carries it — and the row it does not name is the peer
	// letter, meta for the model and a card for the reader (state keeps that
	// one rule, so this replay and the web's history cannot disagree).
	turns, err := s.sessStore().ListAllMessages(ctx, sid, 0)
	if err != nil {
		return nil, err
	}
	visible := make([]state.Message, 0, len(turns))
	for _, turn := range turns {
		if !state.MessageDrawnOnSurface(turn.PartsJSON) {
			continue
		}
		visible = append(visible, turn)
	}
	return visible, nil
}

// SurfaceActiveContextMessages returns only the active model-context projection.
// TUI uses this for the resume footer budget while it independently
// replays SurfaceTranscriptMessages in full for visual history.
func (s *ChatSession) SurfaceActiveContextMessages(ctx context.Context, sessionID string) ([]state.Message, error) {
	if s == nil || s.sessStore() == nil {
		return nil, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, nil
	}
	return s.sessStore().ListRecentMessages(ctx, sid, 0)
}

// SurfaceSessionEvents returns the immutable display history independently of
// the compactable model context.
func (s *ChatSession) SurfaceSessionEvents(ctx context.Context, sessionID string) ([]event.RunEvent, error) {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	var out []event.RunEvent
	var cursor, highWater int64
	for {
		page, err := s.runSvc().ListSessionEvents(ctx, sessionID, cursor, highWater, 1000)
		if err != nil {
			return nil, err
		}
		if highWater == 0 {
			highWater = page.HighWater
		}
		for _, evt := range page.Events {
			out = append(out, turn.RunEventFromRecord(evt))
		}
		if !page.HasMore || page.NextCursor <= cursor {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// SurfaceSessionPlanUpdates returns the plan cards the conversation's own
// session_todo calls emitted, in the order they were emitted.
//
// The canonical session event log carries every plan update; the ones the
// conversation's own agent raised have no agent id, while a subagent's belong
// to that subagent's view and replay from its own stream. Reading the plan from
// the same log every other fact is read from is what keeps a replay from
// rebuilding the raw tool result the live run never showed.
func (s *ChatSession) SurfaceSessionPlanUpdates(ctx context.Context, sessionID string) ([]event.PlanUpdatedPayload, error) {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	records, err := s.runSvc().ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanUpdated, 5000)
	if err != nil {
		return nil, err
	}
	out := make([]event.PlanUpdatedPayload, 0)
	for _, record := range records {
		var p event.PlanUpdatedPayload
		if err := json.Unmarshal(record.Payload, &p); err != nil {
			continue
		}
		// A subagent's plan update is published to the canonical session
		// event log and replays from there into that subagent's own view.
		if strings.TrimSpace(p.AgentID) != "" {
			continue
		}
		if len(p.Items) == 0 && strings.TrimSpace(p.Title) == "" && p.Total == 0 {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *ChatSession) SurfaceTranscript(ctx context.Context, sessionID string, limit int) (string, error) {
	if s == nil || s.sessStore() == nil {
		return "", nil
	}
	if limit <= 0 {
		limit = 200
	}
	turns, err := s.sessStore().ListRecentMessages(ctx, sessionID, limit)
	if err != nil {
		return "", err
	}
	if len(turns) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("session: ")
	b.WriteString(strings.TrimSpace(sessionID))
	for _, turn := range turns {
		role := strings.TrimSpace(turn.Role)
		if role == "" {
			role = "message"
		}
		b.WriteString("\n\n")
		b.WriteString(role)
		b.WriteString(":\n")
		b.WriteString(strings.TrimSpace(turn.Content))
	}
	return b.String(), nil
}

// surfaceTurnContentParts and buildSurfaceUserPartsJSON moved to
// pkg/turn.SurfaceTurnContentParts / pkg/turn.BuildSurfaceUserPartsJSON
// (P5-2): both are pure functions over pkg/llm/pkg/turn/pkg/state types with
// no ChatSession dependency, so they belong in the lower layer that owns
// canonical turn input normalization, not the TUI surface.

// completeSurfacePlanReviewRequest handles the one decision that is not a
// verdict: the user asked another model to review the plan first. The action
// stays pending, so the surface's approval loop prompts again once the review
// is in — with the review attached to the rebuilt request.
func (s *ChatSession) completeSurfacePlanReviewRequest(ctx context.Context, actionID string, selection turn.PlanReviewModelOption, effort string) error {
	act, err := s.actionSvc().Get(ctx, actionID)
	if err != nil || act == nil {
		return fmt.Errorf("load action: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
		return fmt.Errorf("plan review is only valid for an exit-plan decision")
	}
	if strings.TrimSpace(selection.Model) == "" {
		return fmt.Errorf("plan review requires a model")
	}
	s.runPlanReview(ctx, actionID, selection, nil, effort)
	return nil
}

// handOffModelOf projects the picked option into the reply's model shape:
// nil stays nil, the fields are trimmed, and the effort rides along so the
// executor subagent runs at the level the user picked (empty = the row's own).
func handOffModelOf(option *turn.PlanReviewModelOption, effort string) *turn.Model {
	if option == nil {
		return nil
	}
	return &turn.Model{
		ID:       strings.TrimSpace(option.ID),
		Provider: strings.TrimSpace(option.Provider),
		Model:    strings.TrimSpace(option.Model),
		Effort:   strings.TrimSpace(effort),
	}
}

// completeSurfacePlanReviewAgain continues the previous review's own
// subagent conversation (语义 6): the reviewer the user last asked looks at
// the revised plan with its earlier investigation already in context. The
// previous review is re-read from the gate — never trusted from the screen —
// so a restart or a rebuild cannot continue the wrong reviewer.
func (s *ChatSession) completeSurfacePlanReviewAgain(ctx context.Context, actionID string) error {
	act, err := s.actionSvc().Get(ctx, actionID)
	if err != nil || act == nil {
		return fmt.Errorf("load action: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
		return fmt.Errorf("plan review is only valid for an exit-plan decision")
	}
	req, err := s.approvalGate().Pending(ctx, act.SessionID)
	if err != nil {
		return err
	}
	if req == nil || req.PreviousPlanReview == nil {
		return fmt.Errorf("there is no earlier review to continue")
	}
	prev := req.PreviousPlanReview
	// A continuation runs on the reviewer the record carries, at the level the
	// record carries: "review it again" opens no picker, so it passes no
	// effort (§0.1 of plan 310).
	s.runPlanReview(ctx, actionID, prev.Model, &prev.PlanReviewAgain, "")
	return nil
}

// runPlanReview asks the selected model to review the pending plan and records
// the result against the approval, which stays pending: the review is material
// for the user's decision, not a decision of its own.
//
// A failed review is reported to the user and leaves the approval untouched. It
// must not return an error, which would abort the whole turn and take the
// pending approval down with it over a second opinion that did not arrive.
//
// The review announces itself before it starts and closes itself on every path
// out of the shared flow (turn.RunPlanReview), and its closing event is also
// its storage: this surface no longer keeps the result anywhere, so a restart
// or another surface reading the conversation serves the same review.
func (s *ChatSession) runPlanReview(ctx context.Context, actionID string, selection turn.PlanReviewModelOption, again *turn.PlanReviewAgain, effort string) {
	if s == nil {
		return
	}
	model := turn.Model{
		ID:       strings.TrimSpace(selection.ID),
		Provider: strings.TrimSpace(selection.Provider),
		Model:    strings.TrimSpace(selection.Model),
		Effort:   strings.TrimSpace(effort),
		// From the offer the user picked, so the reviewer is named by its
		// data provider on every card and event it raises.
		CatalogProvider: strings.TrimSpace(selection.CatalogProvider),
	}
	reviewer, err := s.planReviewerFor(model)
	if err != nil {
		// The reviewer never opened. Failing it through the review flow keeps
		// the approval pending and leaves the same trace any reviewer failure
		// leaves, rather than aborting the turn over a second opinion that did
		// not arrive.
		reviewer = planReviewConstructionError{err}
	}
	sessionID, runID := s.planReviewEventTarget(actionID)
	// No "review started" notice is emitted here: the surface already printed
	// the approval confirmation naming the reviewer, and the review run opens
	// its own subagent block in the transcript, which is where its progress is
	// visible while it reads the code.
	//
	// The review runs between two approval prompts, when the run that asked
	// for the approval has already returned, so a user interrupt has nothing
	// else to cancel: the review's own context is what Esc reaches.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reviewCancel := s.trackPlanReviewCancel(sessionID, actionID, cancel)
	defer s.forgetPlanReviewCancel(sessionID, reviewCancel)
	reviewErr := turn.RunPlanReview(ctx, turn.PlanReviewRun{
		ActionID:    actionID,
		Model:       model,
		SessionID:   sessionID,
		RunID:       runID,
		StateRoot:   s.stateRoot(),
		ProjectRoot: runnerProjectRoot(s.runner()),
		Reviewer:    reviewer,
		Again:       again,
		Publish: func(ctx context.Context, evt event.RunEvent) error {
			if s == nil || s.runner() == nil || s.runner().Events == nil {
				return nil
			}
			return s.runner().Events.Publish(ctx, evt)
		},
	})
	// A review that finished delivers itself: the planner revises against it
	// and submits a fresh exit_plan_mode, so the approval the user answers
	// next has already absorbed the review. A review that failed keeps the
	// approval exactly where it was: the gate re-prompts through its own
	// sink, and the transcript paints nothing — the wait has no card.
	if reviewErr == nil {
		s.deliverCompletedPlanReview(ctx, actionID)
	}
}

// deliverCompletedPlanReview hands a finished review to the planning model:
// the approval closes as the marker denial, the resolution event lands on the
// conversation, and the denied resume, the same path a user's deny takes,
// carries the review into the parked run. Nothing is printed: the handoff is
// internal plumbing, so the planner revises silently and submits a fresh
// exit_plan_mode. An approval the
// user already decided on reports ErrNotPending and the delivery stops there:
// the user's decision keeps the last word.
func (s *ChatSession) deliverCompletedPlanReview(ctx context.Context, actionID string) {
	if s == nil || s.actionSvc() == nil {
		return
	}
	act, err := turn.DeliverPlanReview(ctx, s.actionSvc(), actionID)
	if errors.Is(err, state.ErrNotPending) {
		return
	}
	if err != nil || act == nil {
		telemetry.Emit(ctx, slog.LevelError, "log", "plan review deliver failed",
			slog.String("action_id", actionID), slog.Any("err", err))
		return
	}
	runID := ""
	sessionID := act.SessionID
	if s.runSvc() != nil {
		if foundRunID, _, findErr := s.runSvc().FindRunByAction(ctx, act.ID); findErr == nil {
			runID = strings.TrimSpace(foundRunID)
			if sessionID == "" && runID != "" {
				if runRecord, runErr := s.runSvc().GetRun(ctx, runID); runErr == nil && runRecord != nil {
					sessionID = strings.TrimSpace(runRecord.SessionID)
				}
			}
		}
	}
	_ = s.publishRunEvent(ctx, event.NewRunEvent(
		approvalResolvedEventID(act.ID, string(act.Status)), runID, sessionID,
		event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: act.ID, ActionKind: act.Kind, Decision: string(act.Status),
			Reason: act.Error,
		}, time.Now(),
	))
	s.retryResumeDispatch(ctx, act.ID, "deny", s.resumeAfterDenial)
}

// cancelInFlightPlanReview stops a review this process is still running for
// one approval action: the user approved the plan the review was
// second-guessing, so its result has no decision left to inform. The cancel
// lives on the conversation the review answers (plan 522 A3), found by the
// action it reviews. Best-effort by design — if the review finishes first, its
// delivery finds nothing pending and the review stays a card.
func (s *ChatSession) cancelInFlightPlanReview(actionID string) {
	if s == nil {
		return
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return
	}
	var cancels []context.CancelFunc
	for _, st := range s.tuiTurnStatesSnapshot() {
		st.mu.Lock()
		if st.planReviewCancel != nil && st.planReviewCancel.actionID == actionID && st.planReviewCancel.cancel != nil {
			cancels = append(cancels, st.planReviewCancel.cancel)
		}
		st.mu.Unlock()
	}
	for _, cancel := range cancels {
		cancel()
	}
}

// planReviewConstructionError lets a reviewer that could not be built fail
// through the review flow every reviewer failure takes.
type planReviewConstructionError struct{ err error }

func (e planReviewConstructionError) Review(context.Context, turn.Request) (turn.PlanReviewResult, error) {
	return turn.PlanReviewResult{}, e.err
}

// planReviewEventTarget names the conversation and run a review belongs to:
// the conversation whose approval action the review answers. The action names
// it — an action id belongs to one gate, and the gate names the conversation
// that raised it — so a review of a background conversation's plan lands on
// that conversation whatever this screen is showing (plan 522 B2). The parked
// record is only the fallback for an action this surface never stored (a test
// double with no action service).
func (s *ChatSession) planReviewEventTarget(actionID string) (sessionID, runID string) {
	actionID = strings.TrimSpace(actionID)
	if s.actionSvc() != nil && actionID != "" {
		if act, err := s.actionSvc().Get(context.Background(), actionID); err == nil && act != nil {
			sid := strings.TrimSpace(act.SessionID)
			if sid != "" {
				if p := s.pendingApprovalForAction(actionID); p != nil && strings.TrimSpace(p.SessionID) == sid {
					return sid, strings.TrimSpace(p.RunID)
				}
				return sid, ""
			}
		}
	}
	if p := s.pendingApprovalForAction(actionID); p != nil {
		if sid := strings.TrimSpace(p.SessionID); sid != "" {
			return sid, strings.TrimSpace(p.RunID)
		}
	}
	return "", ""
}

// trackPlanReviewCancel publishes the review's cancel func on the conversation
// the review answers, so a user interrupt reaches it through the same key the
// rest of that conversation's turn answers to (plan 522 A3). The returned
// handle lets the owner clear only its own slot.
func (s *ChatSession) trackPlanReviewCancel(sessionID, actionID string, cancel context.CancelFunc) *planReviewCancelState {
	if s == nil {
		return nil
	}
	h := &planReviewCancelState{actionID: strings.TrimSpace(actionID), cancel: cancel}
	st := s.tuiTurnStateFor(sessionID)
	st.mu.Lock()
	st.planReviewCancel = h
	st.mu.Unlock()
	return h
}

func (s *ChatSession) forgetPlanReviewCancel(sessionID string, h *planReviewCancelState) {
	if s == nil || h == nil {
		return
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.planReviewCancel == h {
		st.planReviewCancel = nil
	}
	st.mu.Unlock()
}

// planReviewCancelFor is the in-flight plan review cancel installed for one
// conversation, nil when it has none.
func (s *ChatSession) planReviewCancelFor(sessionID string) context.CancelFunc {
	if s == nil {
		return nil
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.planReviewCancel == nil {
		return nil
	}
	return st.planReviewCancel.cancel
}

// allPlanReviewCancels is every conversation's in-flight plan review cancel,
// for an unscoped cancel of a surface that runs a single conversation.
func (s *ChatSession) allPlanReviewCancels() []context.CancelFunc {
	if s == nil {
		return nil
	}
	var out []context.CancelFunc
	for _, st := range s.tuiTurnStatesSnapshot() {
		st.mu.Lock()
		if st.planReviewCancel != nil && st.planReviewCancel.cancel != nil {
			out = append(out, st.planReviewCancel.cancel)
		}
		st.mu.Unlock()
	}
	return out
}

// planReviewerFor builds the reviewer for one model. The factory field is the
// seam tests use to drive the approval flow without a provider; a session that
// has not set one gets the shared reviewer in pkg/process, which runs as a
// plan-reviewer agent with the repository in front of it. What the surface
// contributes are its own seams: the step hook that publishes the reviewer's
// tool steps, and the approval func that answers the reviewer's own tool
// gates in the place the plan approval left.
func (s *ChatSession) planReviewerFor(model turn.Model) (turn.Reviewer, error) {
	if s.planReviewerFactory != nil {
		return s.planReviewerFactory(model)
	}
	sessionID := planReviewSessionID(s)
	return &process.PlanReviewer{
		Runner:    s.runner(),
		Model:     model,
		Config:    modelConfigFromChatSession(s),
		AgentName: chatSessionActiveAgentName(s),
		StepHook:  s.runAuditStepHook(sessionID, s.currentStepHook),
		Approve: func(runCtx context.Context, rae *tool.RequiresActionError) (context.Context, error) {
			return s.resolvePlanReviewApproval(runCtx, sessionID, rae)
		},
	}, nil
}

// resolvePlanReviewApproval puts one of the reviewer's tool requests to the
// user and returns the context the run resumes under. The plan approval that
// started the review is off screen at this point, so the reviewer's request
// takes that place rather than being refused.
//
// A review answering a conversation this terminal is not showing takes no
// answer here (plan 522 B2): the gate unwinds, the run parks with its durable
// wait row, and the question is asked on the screen that shows that
// conversation — before anything is drawn, and before the surface's
// single-file approval lock is taken.
func (s *ChatSession) resolvePlanReviewApproval(
	ctx context.Context, sessionID string, rae *tool.RequiresActionError,
) (context.Context, error) {
	if s == nil || rae == nil {
		return nil, fmt.Errorf("nil plan review approval")
	}
	// The action names the conversation the reviewer is answering, so the
	// off-screen decision is made on that conversation and not on whichever
	// gate happens to be parked last. The reviewer's own conversation is the
	// fallback for a surface that never stored the action.
	target := strings.TrimSpace(sessionID)
	if s.actionSvc() != nil && strings.TrimSpace(rae.ActionID) != "" {
		if act, err := s.actionSvc().Get(context.Background(), rae.ActionID); err == nil && act != nil {
			if sid := strings.TrimSpace(act.SessionID); sid != "" {
				target = sid
			}
		}
	}
	if !s.approvalOnScreen(target) {
		return nil, rae
	}
	s.subagentApprovalMu.Lock()
	defer s.subagentApprovalMu.Unlock()
	sink := s.toolApprovalSinkGet()
	if sink == nil {
		_, _ = s.actionSvc().Cancel(context.Background(), rae.ActionID, "no interactive surface for the plan review")
		return nil, fmt.Errorf("the reviewer needs approval to run %s and this surface cannot ask for it", strings.TrimSpace(rae.ToolName))
	}
	gate, _ := turn.SubagentApprovalGateFromError(rae)
	return s.answerInPlaceApproval(ctx, sink, gate, s.planReviewToolApprovalRequest(sessionID, rae), "the plan review", turn.SubagentApprovalDescription(gate))
}

// resolveSubagentApproval is the seam a model-dispatched subagent's approvals
// travel on. It is installed on the tool state alongside the approval sink, so
// pkg/run can ask this surface without knowing it exists.
//
// The reason a subagent's gate is answered here rather than unwound the way the
// primary agent's is: the dispatching tool call is still in flight. For
// subagent_fanout that call is holding every sibling task's work — eight
// minutes of it in the report this was written for — and there is nothing above
// it that could replay the dispatch, so unwinding turns a question into three
// failed tasks. The run stays parked, the user answers, the child continues.
func (s *ChatSession) resolveSubagentApproval(
	ctx context.Context, rae *tool.RequiresActionError,
) (context.Context, error) {
	if s == nil || rae == nil {
		return nil, fmt.Errorf("nil subagent approval")
	}
	gate, ok := turn.SubagentApprovalGateFromError(rae)
	if !ok {
		return nil, fmt.Errorf("nil subagent approval")
	}
	// The conversation the child serves is the one a question would be asked
	// in. When it is not the one on screen the gate unwinds and the run parks
	// with its durable wait row, so the question is asked where the reader
	// sees it — and the surface's single-file approval lock is never held for
	// a screen nobody is looking at (plan 522 B2).
	if !s.approvalOnScreen(s.dispatchingSessionIDForRun(gate.RunID)) {
		return nil, rae
	}
	s.subagentApprovalMu.Lock()
	defer s.subagentApprovalMu.Unlock()
	sink := s.toolApprovalSinkGet()
	if sink == nil {
		// Returning the gate unchanged leaves the caller free to fall back to
		// the unwind-and-resume path. Refusing the tool here instead would
		// deny a subagent something the primary agent is allowed to ask for.
		return nil, rae
	}
	req := turn.SubagentApprovalRequest(gate, s.dispatchingSessionIDForRun(gate.RunID), s.approvalEvaluator())
	return s.answerInPlaceApproval(ctx, sink, gate, req, "the subagent", turn.SubagentApprovalDescription(gate))
}

// resolveInlineApproval is the seam the primary agent's own approval gates
// travel on (plan 127): the question is put to the user where the call is,
// while the turn keeps running, and the call proceeds on the answer —
// re-running approved, refused with the user's words, or stopped by a refusal
// without them. Gates that cannot be answered this way — a subagent's own
// gate, exit_plan_mode, or a surface with no sink — come back unchanged and
// unwind the turn the way it always did.
func (s *ChatSession) resolveInlineApproval(
	ctx context.Context, rae *tool.RequiresActionError,
) (context.Context, error) {
	if s == nil || rae == nil {
		return nil, rae
	}
	// The gate belongs to the conversation whose run raised it, resolved from
	// the run — never from the screen. A gate of a conversation this terminal
	// is not showing unwinds instead of drawing: the run parks with its
	// durable wait row, and the question is put on the screen that shows that
	// conversation when the reader goes back to it (plan 522 B2). Nothing is
	// drawn and the surface's single-file approval lock is not taken.
	if strings.EqualFold(strings.TrimSpace(rae.ActionKind), "exit_plan_mode") || rae.AgentID != "" {
		return nil, rae
	}
	if !s.approvalOnScreen(s.runSessionIDForRun(rae.RunID)) {
		return nil, rae
	}
	s.subagentApprovalMu.Lock()
	defer s.subagentApprovalMu.Unlock()
	sink := s.toolApprovalSinkGet()
	if sink == nil {
		return nil, rae
	}
	// The wait row the action hook wrote carries the gate; the snapshot it
	// holds is refreshed to everything this response has produced, so a crash
	// while the question is open resumes from the truth rather than repeating
	// calls that already finished.
	if s.runSvc() != nil {
		if err := s.runSvc().SetWaitSessionSnapshot(context.Background(), rae.RunID, rae.ActionID, rae.SessionSnapshot); err != nil {
			return nil, rae
		}
	}
	sessionID := tool.ConversationSessionIDFromContext(ctx)
	g := s.approvalGate()
	if g != nil {
		g.RunIDHint = func() string { return strings.TrimSpace(rae.RunID) }
	}
	req, err := g.PendingForRun(ctx, sessionID, rae.RunID)
	if err != nil || req == nil {
		return nil, rae
	}
	if strings.TrimSpace(req.ToolStepID) == "" {
		req.ToolStepID = turn.ApprovalToolStepID(rae)
	}
	gate, _ := turn.SubagentApprovalGateFromError(rae)
	return s.answerInPlaceApproval(ctx, sink, gate, *req, "the tool call", firstNonEmpty(req.Description, req.Reason))
}

// answerInPlaceApproval is the terminal half the in-place approval paths
// share — a subagent's gate and the primary agent's own alike: put the
// request on screen, resolve the pending action with the answer, and hand
// back the context the waiting run resumes under. Everything in it that is
// not "how this surface asks" lives in pkg/turn, so the web surface answers
// the same gate the same way.
func (s *ChatSession) answerInPlaceApproval(
	ctx context.Context, sink turn.ToolApprovalDecisionSink,
	gate turn.SubagentApprovalGate, req turn.ToolApprovalRequest, who, message string,
) (context.Context, error) {
	owner := s.approvalResumeOwner()
	if s.runSvc() != nil {
		if err := s.runSvc().MarkWaitResumeOwner(context.Background(), gate.RunID, gate.ActionID, owner); err != nil {
			return nil, fmt.Errorf("claim subagent approval continuation: %w", err)
		}
	}
	promptCtx, cancelPrompt := context.WithCancel(ctx)
	defer cancelPrompt()
	leaseLost := make(chan error, 1)
	if s.runSvc() != nil {
		stopLease := make(chan struct{})
		leaseDone := make(chan struct{})
		go func() {
			defer close(leaseDone)
			ticker := time.NewTicker(state.WaitResumeLease / 3)
			defer ticker.Stop()
			for {
				select {
				case <-stopLease:
					return
				case <-promptCtx.Done():
					return
				case <-ticker.C:
					if err := s.runSvc().MarkWaitResumeOwner(context.Background(), gate.RunID, gate.ActionID, owner); err != nil {
						select {
						case leaseLost <- err:
						default:
						}
						cancelPrompt()
						return
					}
				}
			}
		}()
		// The renewal goroutine's lifetime ends here: a renewal already in
		// flight must finish before the caller moves on, or its write lands
		// after the caller (or a closing session) has torn the store down.
		defer func() {
			close(stopLease)
			<-leaseDone
		}()
	}
	_ = s.publishRunEvent(ctx, event.NewRunEvent(
		"approval-requested:"+gate.ActionID, gate.RunID, req.SessionID, event.RunEventApprovalReq,
		event.ApprovalRequestedPayload{
			ActionID: gate.ActionID, ActionKind: gate.ActionKind, AgentID: gate.AgentID,
			SubagentType: gate.SubagentType, ToolStepID: strings.TrimSpace(req.ToolStepID), Message: message,
		}, time.Now(),
	))
	decision, err := sink.PromptToolApproval(promptCtx, req)
	if err != nil {
		select {
		case leaseErr := <-leaseLost:
			// The lease moved: another surface owns the question now and the
			// child continues under it. Drawing Failed here would lie about a
			// question that is still being asked somewhere else.
			return nil, fmt.Errorf("refresh subagent approval continuation: %w", leaseErr)
		default:
		}
		// The prompt itself failed (an overlay the surface could not build, not
		// an answer). The parked ask step must end as a failed card with the
		// error on it before anything sweeps the still-pending step into a
		// lying "Canceled (no output)".
		s.notifyInPlaceFailedCard(ctx, gate, req, err)
		_, _ = s.actionSvc().Cancel(context.Background(), gate.ActionID, "approval for "+who+" failed")
		return nil, err
	}
	if s.runSvc() != nil {
		owned, ownErr := s.runSvc().WaitResumeOwnedBy(context.Background(), gate.RunID, gate.ActionID, owner)
		if ownErr != nil || !owned {
			if ownErr == nil {
				ownErr = fmt.Errorf("continuation lease was transferred")
			}
			return nil, ownErr
		}
	}
	// Released before the answer is applied: completeSurfaceApproval would
	// otherwise start its own resume of this run in parallel with the
	// dispatcher's own loop, executing the child twice.
	turn.ReleaseSubagentApprovalWait(context.Background(), s.runSvc(), s.tuiController(), gate.RunID)
	// The primary agent's own gate is answered where its call is waiting: the
	// decision completes as an in-place answer — no abort, no resume dispatch —
	// and the waiting call itself proceeds on the outcome.
	inPlace := gate.AgentID == ""
	if err := s.completeInPlaceApprovalDecision(ctx, gate.ActionID, decision, inPlace); err != nil {
		return nil, err
	}
	if inPlace && decision.Denied {
		// Refused with words, answered where the call waits: the runtime's
		// denied step is recorded for replay but drawn by nothing (the step
		// hook's rule), so this surface draws the card the parked path draws
		// from its resume.
		s.notifyInPlaceRefusedCard(gate, req, decision)
	}
	if inPlace && decision.Cancelled {
		// "No" with nothing written, Esc, Ctrl+C: the call reads the stop
		// sentence, the calls behind it never start, the turn ends (129).
		s.notifyInPlaceRefusedCard(gate, req, decision)
		return nil, tool.ErrApprovalRejectedStop
	}
	reason := decision.DenyReason
	if decision.AskClarify {
		// The clarify instruction is composed where the denial is recorded (the
		// engine owns its words); the decision that asked for it carries none.
		act, err := s.actionSvc().Get(ctx, gate.ActionID)
		if err != nil {
			return nil, fmt.Errorf("clarify ask %s: %w", gate.ActionID, err)
		}
		if act == nil || strings.TrimSpace(act.Error) == "" {
			// Never fall through with an empty reason: the model would read the
			// generic deny sentence instead of the clarify instruction, and the
			// person would think their "chat about this" asked something it did
			// not. The waiting call fails visibly instead.
			return nil, fmt.Errorf("clarify ask %s: the engine stored no clarify reason", gate.ActionID)
		}
		reason = strings.TrimSpace(act.Error)
	}
	resumeCtx, resumeErr := turn.SubagentApprovalResumeContext(ctx, gate, turn.ApprovalResume{
		Session:  gate.Session,
		Approved: decision.Approved,
		Denied:   decision.Denied,
		Reason:   reason,
	}, who)
	if resumeErr != nil {
		return nil, resumeErr
	}
	if resume := tool.ToolApprovalResumeFromContext(resumeCtx); resume != nil && s.runSvc() != nil {
		// The question has been answered, so the child is running again. This
		// no longer rides on the execution fence: the fence now covers only the
		// replay itself, which a denial never reaches, and a denied child would
		// otherwise sit at waiting_action for the rest of its run.
		_ = s.runSvc().SetStatus(context.Background(), gate.RunID, state.RunStatusRunning)
		turn.BindApprovalContinuationFence(resume, s.runSvc(), gate.RunID, gate.ActionID, owner)
	}
	return resumeCtx, nil
}

// notifyInPlaceRefusedCard draws the refused call's card for a gate the
// surface answered where the call waits. The parked path draws the same card
// from its resume (notifyToolApprovalDenied); the in-place path owns it here,
// because the runtime's own denied step is recorded for replay but drawn by
// nothing — the step hook leaves denied steps to the surface that heard the
// words.
// notifyInPlaceFailedCard ends a parked ask step with the error that killed its
// in-place prompt, live and on the replay. The step hook's same-StepID rule
// replaces the pending card with this failed one, and the persisted canonical
// completion is what a resumed conversation draws — so the error the user
// caused nothing of is not swept into a lying "Canceled (no output)".
func (s *ChatSession) notifyInPlaceFailedCard(ctx context.Context, gate turn.SubagentApprovalGate, req turn.ToolApprovalRequest, promptErr error) {
	if s == nil || promptErr == nil {
		return
	}
	stepID := strings.TrimSpace(req.ToolStepID)
	toolName := strings.TrimSpace(req.ToolName)
	if stepID == "" || toolName == "" {
		return
	}
	input := map[string]any{}
	if raw := strings.TrimSpace(req.ToolInputJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			input = map[string]any{"raw": raw}
		}
	}
	failed := tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   stepID,
		ToolName: toolName,
		Input:    input,
		Error:    promptErr.Error(),
	}
	// Under the child's own agent id the card lands in its view; an empty one
	// is the primary agent's gate and stays in the main view.
	stepCtx := tool.WithHookAgentID(ctx, strings.TrimSpace(gate.AgentID))
	// The canonical failed completion, filed on the run that owns the call:
	// the replay reads the same row the live card came from.
	for _, canonical := range turn.CanonicalEventsFromStep(stepCtx, req.SessionID, gate.RunID, "tui", failed) {
		if !event.IsPushOnlyStreamEvent(canonical.Type) {
			s.persistRunEvent(stepCtx, canonical)
		}
	}
	s.notifyToolStepHooks(stepCtx, req.SessionID, gate.RunID, "tui", failed)
}

func (s *ChatSession) notifyInPlaceRefusedCard(gate turn.SubagentApprovalGate, req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) {
	if s == nil {
		return
	}
	stepID := strings.TrimSpace(req.ToolStepID)
	toolName := strings.TrimSpace(req.ToolName)
	if stepID == "" || toolName == "" {
		return
	}
	input := map[string]any{}
	if raw := strings.TrimSpace(req.ToolInputJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			input = map[string]any{"raw": raw}
		}
	}
	// A cancelled question keeps the refusal card the runtime records for the
	// call, as the parked path does (notifyToolApprovalDenied): the question
	// overlay prints no confirmation line, so its body — what it asked — is
	// the one account of the cancelled ask.
	cancelled := decision.Cancelled && !isAskTool(toolName)
	var refused tool.StepEvent
	if cancelled {
		// Cancelling and refusing are different decisions: the call never ran
		// either way, but a cancel is the run being stopped, not the user
		// answering this call with words. Its card reads as canceled with no
		// words on it — the same card the finalize and the orphan rebuild draw.
		refused = tool.StepEvent{
			Kind:     tool.StepKindToolCompleted,
			StepID:   stepID,
			ToolName: toolName,
			Input:    input,
			Canceled: true,
		}
	} else {
		refused = tool.DeniedToolStep(stepID, toolName, input, strings.TrimSpace(decision.DenyReason))
	}
	meta := tool.BuildToolMeta(refused)
	// BuildToolMeta reads Denied/DenyFeedback off the event, so the card and
	// its meta are the same refusal the runtime draws on the parked path —
	// no second, differently-shaped card for the in-place answer.
	if meta.Status == "" {
		meta.Status = "denied"
	}
	if cancelled {
		meta.Status = "canceled"
	}
	factsJSON := tool.CardFactsJSON(refused)
	body := s.renderToolStepBody(factsJSON, refused)
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    stepID,
		ToolName:  toolName,
		FilePath:  extractFilePathFromInput(input),
		Content:   body,
		Facts:     factsJSON,
		ToolMeta:  meta,
		ToolPhase: event.RunEventToolCompleted,
		RunID:     gate.RunID,
		Timestamp: time.Now(),
	}})
}

// approvalOnScreen reports whether an approval raised for sessionID may be put
// to the user here and now: the conversation it belongs to is the one on
// screen. A request that names no conversation at all stays where it is — it
// has nowhere else to go — while one that names another conversation is that
// conversation's to ask when its reader is looking (plan 522 B2).
func (s *ChatSession) approvalOnScreen(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return true
	}
	viewing := s.currentSessionID()
	if viewing == "" {
		return true
	}
	return viewing == sid
}

// runSessionIDForRun resolves a run back to the conversation it belongs to, for
// the UI messages whose producer knows only the run. The controller holds every
// run this process started; the run store answers for one it no longer holds
// (a run that ended while its message was in flight). Never the screen: the
// conversation a run belongs to cannot change, and the screen can (plan 522
// B2).
func (s *ChatSession) runSessionIDForRun(runID string) string {
	runID = strings.TrimSpace(runID)
	if s == nil || runID == "" {
		return ""
	}
	if ctl := s.tuiController(); ctl != nil {
		for _, live := range ctl.LiveRuns() {
			if strings.TrimSpace(live.RunID) == runID {
				return strings.TrimSpace(live.SessionID)
			}
		}
	}
	if svc := s.runSvc(); svc != nil {
		if record, err := svc.GetRun(context.Background(), runID); err == nil && record != nil {
			return strings.TrimSpace(record.SessionID)
		}
	}
	return ""
}

// dispatchingSessionIDForRun resolves a subagent run back to the conversation
// that dispatched it, through the same durable subagent-history ledger the
// approval resume path reads (agent.GetMerged), so it also answers after a
// restart. It falls back to the empty string, which leaves the request
// evaluated against no session-scoped grants rather than against the wrong
// session's.
func (s *ChatSession) dispatchingSessionIDForRun(runID string) string {
	runID = strings.TrimSpace(runID)
	if s == nil || runID == "" {
		return ""
	}
	entry, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{RunID: runID})
	if err != nil || !ok {
		return ""
	}
	return strings.TrimSpace(entry.SessionID)
}

// planReviewToolApprovalRequest describes one tool the reviewer wants to run.
// It is built from the requires-action error rather than a run-wait row: the
// review run is driven here, not through the surface's approval loop, so no
// wait row is ever recorded for it.
func (s *ChatSession) planReviewToolApprovalRequest(sessionID string, rae *tool.RequiresActionError) turn.ToolApprovalRequest {
	req, _, _ := s.baseApprovalRequest(turn.ApprovalSource{
		SessionID:    sessionID,
		ActionID:     rae.ActionID,
		RunID:        rae.RunID,
		ToolName:     rae.ToolName,
		ActionKind:   rae.ActionKind,
		ToolInput:    rae.ToolInput,
		AgentID:      rae.AgentID,
		SubagentType: run.PlanReviewSubagentType,
		ToolStepID:   turn.ApprovalToolStepID(rae),
	})
	req.Description = "Requested by the plan reviewer."
	// The reviewer's ask overlay reads the same form the gate parked with;
	// without it the reviewer's question dies like a subagent's did.
	req.AskFormJSON = strings.TrimSpace(rae.AskFormJSON)
	return req
}

func planReviewSessionID(s *ChatSession) string {
	if p := s.peekPendingApproval(); p != nil {
		if sid := strings.TrimSpace(p.SessionID); sid != "" {
			return sid
		}
	}
	return "default"
}
