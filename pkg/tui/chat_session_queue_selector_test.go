package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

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
		"❯ one",
		"  two",
		"  three",
		"",
		"  ↑/↓ to navigate enter to confirm esc",
		"  to cancel",
	}, filterBarPlain(40, "⌕", "Type to filter"))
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

func textSubmission(text string) ComposerSubmission {
	return ComposerSubmission{Text: text, Parts: []llm.ContentPart{llm.Text(text)}, DisplayText: text}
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
