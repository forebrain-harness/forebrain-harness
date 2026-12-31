package run

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func TestControllerSerializesSessionAndAllowsOtherSessions(t *testing.T) {
	c := NewController()
	if _, err := c.Begin(context.Background(), "r1", "s1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Begin(ctx, "r2", "s1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("same session error = %v", err)
	}
	if _, err := c.Begin(context.Background(), "r3", "s2"); err != nil {
		t.Fatalf("other session: %v", err)
	}
	if !c.Finish("r1") || !c.Finish("r3") {
		t.Fatal("finish failed")
	}
}

func TestControllerCancelAndQueue(t *testing.T) {
	c := NewController()
	if _, err := c.Begin(context.Background(), "r1", "s1"); err != nil {
		t.Fatal(err)
	}
	if !c.Steer("r1", Input{Text: "first"}) || !c.FollowUp("r1", Input{Text: "next"}) {
		t.Fatal("queue failed")
	}
	q, _, ok := c.Queue("r1")
	if !ok {
		t.Fatal("queue")
	}
	// Recall takes the newest by the shared clock — the follow-up, queued
	// after the steer.
	if in, ok := q.Recall(); !ok || in.Text != "next" {
		t.Fatalf("recall = %#v, %v", in, ok)
	}
	if in, ok := q.Recall(); !ok || in.Text != "first" {
		t.Fatalf("recall = %#v, %v", in, ok)
	}
	if !c.Cancel("r1", context.Canceled) || c.Cancel("r1", context.Canceled) {
		t.Fatal("cancel must be idempotent")
	}
	if c.Steer("r1", Input{Text: "late"}) {
		t.Fatal("steer accepted after cancellation")
	}
	if p := c.SessionQueue("s1").Preview(); len(p.Rejected) != 0 || len(p.FollowUp) != 0 {
		t.Fatalf("a refused steer must not linger in the queue: %#v", p)
	}
}

func TestControllerSteersWhileParkedOnApproval(t *testing.T) {
	c := NewController()
	if _, err := c.Begin(context.Background(), "r1", "s1"); err != nil {
		t.Fatal(err)
	}
	if !c.WaitApproval("r1") {
		t.Fatal("park")
	}
	// The peer path does Find then Steer; the phase can flip between the two
	// steps, and a turn parked on its approval must still take the steer.
	if _, phase, ok := c.Find("s1"); !ok || phase != Waiting {
		t.Fatal("find")
	}
	if !c.Steer("r1", Input{Text: "peer", Parts: []llm.ContentPart{llm.Text("peer")}}) {
		t.Fatal("steer refused while parked on approval")
	}
	p := c.SessionQueue("s1").Preview()
	if len(p.Steers) != 1 || len(p.Rejected) != 0 || len(p.FollowUp) != 0 {
		t.Fatalf("parked steer lanes = %#v, want 1 steer and nothing demoted", p)
	}
	if !c.Resume("r1") {
		t.Fatal("resume")
	}
	entries := c.SessionQueue("s1").Runtime().DrainSteers()
	if len(entries) != 1 || llm.TextContent(entries[0].Parts...) != "peer" {
		t.Fatalf("drained = %#v, want the peer steer", entries)
	}
}

func TestControllerKeepsQueueAcrossApproval(t *testing.T) {
	c := NewController()
	if !c.Track("r1", "s1", func() {}) {
		t.Fatal("track")
	}
	q, _, ok := c.Queue("r1")
	if !ok || !q.FollowUp(Input{Text: "after approval"}) {
		t.Fatal("queue input")
	}
	if !c.WaitApproval("r1") || !c.Resume("r1") {
		t.Fatal("approval transition")
	}
	q, _, ok = c.Queue("r1")
	if !ok {
		t.Fatal("queue lost")
	}
	send, restore := q.Next(BoundaryCompleted)
	if len(restore) != 0 || len(send) != 1 || send[0].Text != "after approval" {
		t.Fatalf("next = %#v, %#v", send, restore)
	}
}

// TestControllerNextListsRejectedInputWhole pins that input the run could not
// take as a steer is listed by the boundary with everything each piece
// attached, not reduced to its text; merging the entries into one message is
// the surface's job.
func TestControllerNextListsRejectedInputWhole(t *testing.T) {
	c := NewController()
	// No run is tracked, so the queue's runtime is not attached: a steer is
	// refused into the rejected lane, which is the queue's own refusal rule.
	q := c.SessionQueue("s1")
	q.Steer(Input{Text: "look at this", MentionImages: []string{"shots/a.png"}})
	q.Steer(Input{Attachments: []string{"file-1"}})
	send, _ := q.Next(BoundaryCompleted)
	if len(send) != 2 || !send[0].Rejected || send[0].Text != "look at this" || send[0].MentionImages[0] != "shots/a.png" ||
		!send[1].Rejected || send[1].Attachments[0] != "file-1" {
		t.Fatalf("next = %#v", send)
	}
	if more, _ := q.Next(BoundaryCompleted); len(more) != 0 {
		t.Fatalf("a rejected input was left behind the boundary: %#v", more)
	}
}

func TestControllerClaimsResumeOnce(t *testing.T) {
	c := NewController()
	if _, err := c.Begin(context.Background(), "r1", "s1"); err != nil {
		t.Fatal(err)
	}
	if !c.WaitApproval("r1") || !c.ClaimResume("r1", "s1") || c.ClaimResume("r1", "s1") {
		t.Fatal("resume claim must be exclusive")
	}
	if !c.ClaimResume("r2", "s2") {
		t.Fatal("persisted run was not restored")
	}
}

func TestControllerInterruptToSendReachesTheRunRuntime(t *testing.T) {
	c := NewController()
	rt := NewTurnInputRuntime()
	if !c.TrackRuntime("r-1", "s1", func() {}, rt) {
		t.Fatal("track")
	}
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	// An empty queue is the owner's rule: Esc there cancels the run the way it
	// always has, so the engine answers false and the surface falls back.
	if c.InterruptToSend("r-1") {
		t.Fatal("a run with nothing waiting reported something to send")
	}
	if aborted != 0 {
		t.Fatalf("abort called %d times with an empty queue; want 0", aborted)
	}
	q := c.SessionQueue("s1")
	if !q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
		t.Fatal("steer")
	}
	if !c.InterruptToSend("r-1") {
		t.Fatal("a queued steer did not reach the run's runtime")
	}
	if aborted != 1 {
		t.Fatalf("abort called %d times; want 1", aborted)
	}
	if c.InterruptToSend("missing") {
		t.Fatal("an unknown run reported something to send")
	}
	// A finished run has no turn left to send into, even with a steer queued:
	// that message belongs to the next turn.
	if !c.Finish("r-1") {
		t.Fatal("finish")
	}
	if c.InterruptToSend("r-1") {
		t.Fatal("a finished run reported something to send")
	}
}

// TestControllerInterruptToSendReportsFalseWhileParked pins Esc's meaning
// while the run is parked on an approval — the window a plan review answering
// the gate runs in: the run's Submit has returned, so no executor is left to
// carry a queued steer and no call or tool is in flight to abandon.
// Interrupt-to-send must report false there, leaving the surface Esc's stop
// meaning (which settles the gate, stops the review and resubmits the queue at
// the interrupted boundary). Reporting true swallows Esc with nothing to
// abort and no boundary to deliver at: no visible effect at all.
func TestControllerInterruptToSendReportsFalseWhileParked(t *testing.T) {
	c := NewController()
	rt := NewTurnInputRuntime()
	if !c.TrackRuntime("r-1", "s1", func() {}, rt) {
		t.Fatal("track")
	}
	q := c.SessionQueue("s1")
	if !q.Steer(Input{Text: "stop and send", Parts: []llm.ContentPart{llm.Text("stop and send")}}) {
		t.Fatal("steer")
	}
	if !c.WaitApproval("r-1") {
		t.Fatal("park")
	}
	if c.InterruptToSend("r-1") {
		t.Fatal("a parked run with a queued steer reported something to send; Esc is swallowed with nothing in flight")
	}
	// Resumed, the same steer is interrupt-to-send's again: the run has an
	// executor and its next boundary carries the message.
	if !c.Resume("r-1") {
		t.Fatal("resume")
	}
	if !c.InterruptToSend("r-1") {
		t.Fatal("a resumed run did not report the waiting steer")
	}
}

func TestControllerTracksProvidedInputRuntime(t *testing.T) {
	c := NewController()
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("keep")})
	if !c.TrackRuntime("r1", "s1", func() {}, rt) {
		t.Fatal("track")
	}
	q, _, ok := c.Queue("r1")
	if !ok || q.Runtime() != rt {
		t.Fatal("runtime was replaced")
	}
	if got := q.Runtime().DrainSteers(); len(got) != 1 {
		t.Fatalf("steers = %#v", got)
	}
}

// TestControllerReleaseDecidesOneTurnAtATime pins that a finishing run's
// release decides only the next turn: the undelivered steer goes first, the
// queued follow-ups wait in the conversation's queue for the releases that
// follow theirs, and the run takes nothing more once it has been released —
// so no message can be dropped with the run.
func TestControllerReleaseDecidesOneTurnAtATime(t *testing.T) {
	c := NewController()
	if !c.Track("r1", "s1", func() {}) {
		t.Fatal("track")
	}
	if !c.Steer("r1", Input{Text: "later"}) {
		t.Fatal("steer")
	}
	if !c.FollowUp("r1", Input{Text: "next", Attachments: []string{"file-1"}, MentionImages: []string{"a.png"}}) || !c.FollowUp("r1", Input{Text: "after that"}) {
		t.Fatal("follow up")
	}
	send, restore := c.Release("r1", BoundaryCompleted)
	if len(restore) != 0 || len(send) != 1 || send[0].Text != "later" || send[0].Rejected {
		t.Fatalf("first release = %#v, %#v", send, restore)
	}
	if c.Steer("r1", Input{Text: "too late"}) || c.FollowUp("r1", Input{Text: "too late"}) {
		t.Fatal("a released run took more input, which would be dropped with it")
	}
	if send, restore = c.Release("r1", BoundaryCompleted); send != nil || restore != nil {
		t.Fatalf("released twice: %#v, %#v", send, restore)
	}
	// What the release did not send belongs to the conversation and outlives
	// the run: its queue decides, one turn at a time, with each entry whole.
	q := c.SessionQueue("s1")
	send, _ = q.Next(BoundaryCompleted)
	if len(send) != 1 || send[0].Text != "next" || send[0].Attachments[0] != "file-1" || send[0].MentionImages[0] != "a.png" {
		t.Fatalf("second turn = %#v", send)
	}
	send, _ = q.Next(BoundaryCompleted)
	if len(send) != 1 || send[0].Text != "after that" {
		t.Fatalf("third turn = %#v", send)
	}
	if send, _ = q.Next(BoundaryCompleted); len(send) != 0 {
		t.Fatalf("queue should be empty: %#v", send)
	}
}

func TestControllerFindsRunsBySession(t *testing.T) {
	c := NewController()
	if !c.Track("r1", "s1", func() {}) || !c.Track("r2", "s2", func() {}) {
		t.Fatal("track")
	}
	id, phase, ok := c.Find(" s2 ")
	if !ok || id != "r2" || phase != Running {
		t.Fatalf("find = %q, %q, %v", id, phase, ok)
	}
	if _, _, ok := c.Find("missing"); ok {
		t.Fatal("found missing session")
	}
}

func TestOptionsControlKeepsRunUntilCallerFinishes(t *testing.T) {
	ctl := NewController()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	o := Options{Control: ctl}
	o.trackRun("r1", "s1", cancel)
	if ctx.Err() != nil {
		t.Fatal("track cancelled context")
	}
	if ctl.Active() != 1 {
		t.Fatal("track")
	}
	o.suspendRun("r1")
	state, ok := ctl.Get("r1")
	if !ok || state.Phase() != Waiting {
		t.Fatalf("state = %#v, %v", state, ok)
	}
	if ctl.Active() != 1 {
		t.Fatal("controller run ended before caller finalized input")
	}
	if !ctl.Finish("r1") {
		t.Fatal("finish")
	}
}

func TestControllerConcurrentLifecycle(t *testing.T) {
	c := NewController()
	var calls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		id := "r" + string(rune('a'+i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Track(id, "s"+id, func() { calls.Add(1) })
			c.Cancel(id, context.Canceled)
			c.Untrack(id)
		}()
	}
	wg.Wait()
	if calls.Load() != 32 {
		t.Fatalf("cancel calls = %d, want 32", calls.Load())
	}
	if got := c.Active(); got != 0 {
		t.Fatalf("active = %d, want 0", got)
	}
}

// P6-4 requires that a concurrent double cancel produce exactly one cancelled
// event. TestControllerCancelAndQueue only covers the sequential case (cancel,
// then cancel again on the same goroutine), and TestControllerConcurrentLifecycle
// cancels 32 *distinct* runs once each — neither can catch two goroutines both
// passing the phase check on the *same* run and both firing the stop callback.
// Cancel guards that with a phase transition to Finishing under state.mu; this
// pins it, and is meaningful under -race in particular.
func TestControllerConcurrentCancelFiresExactlyOnce(t *testing.T) {
	const racers = 16
	for attempt := 0; attempt < 50; attempt++ {
		c := NewController()
		var fired atomic.Int32
		if !c.Track("r1", "s1", func() { fired.Add(1) }) {
			t.Fatal("Track failed")
		}

		var wonCount atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if c.Cancel("r1", context.Canceled) {
					wonCount.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := wonCount.Load(); got != 1 {
			t.Fatalf("attempt %d: %d concurrent Cancel calls reported success, want exactly 1", attempt, got)
		}
		if got := fired.Load(); got != 1 {
			t.Fatalf("attempt %d: the cancel callback fired %d times, want exactly 1 cancelled event", attempt, got)
		}
		c.Untrack("r1")
	}
}

// P7-9 requires a concurrent decision test proving only one resume is started
// for a run awaiting approval. ClaimResume enforces that with a CAS under
// state.mu — only the caller that observes phase == Waiting flips it to
// Running — but TestControllerClaimsResumeOnce exercises it sequentially, so a
// lost guard would still look correct there: the second call arrives after the
// phase is already Running and returns false for the wrong reason. Racing the
// claimants is what distinguishes the two.
func TestControllerConcurrentClaimResumeStartsExactlyOneResume(t *testing.T) {
	const racers = 16
	for attempt := 0; attempt < 50; attempt++ {
		c := NewController()
		if _, err := c.Begin(context.Background(), "r1", "s1"); err != nil {
			t.Fatalf("attempt %d: Begin: %v", attempt, err)
		}
		if !c.WaitApproval("r1") {
			t.Fatalf("attempt %d: WaitApproval did not park the run", attempt)
		}

		var claimed atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if c.ClaimResume("r1", "s1") {
					claimed.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := claimed.Load(); got != 1 {
			t.Fatalf("attempt %d: %d concurrent ClaimResume calls succeeded, want exactly 1 resume started", attempt, got)
		}
		c.Untrack("r1")
	}
}

func TestControllerTracksAdapterCancelOnce(t *testing.T) {
	c := NewController()
	var calls int
	if !c.Track("run-1", "session-1", func() { calls++ }) {
		t.Fatal("track")
	}
	if !c.Cancel("run-1", context.Canceled) || c.Cancel("run-1", context.Canceled) {
		t.Fatal("cancel must be idempotent")
	}
	if calls != 1 {
		t.Fatalf("cancel calls = %d", calls)
	}
	if !c.Untrack("run-1") || c.Active() != 0 {
		t.Fatal("untrack")
	}
}

// TestControllerTrackChildKindAndParent pins what each registration says
// about what a run is: Track and TrackRuntime register a conversation's own
// turn (primary, no parent), TrackChild registers a subagent's execution
// tagged with the conversation that dispatched it.
func TestControllerTrackChildKindAndParent(t *testing.T) {
	c := NewController()
	if !c.Track("r-primary", "s1", func() {}) {
		t.Fatal("track")
	}
	if !c.TrackRuntime("r-runtime", "s2", func() {}, nil) {
		t.Fatal("track runtime")
	}
	if !c.TrackChild("r-child", "main:s1:agent-1:exec-1", "s1", func() {}) {
		t.Fatal("track child")
	}
	for _, tc := range []struct {
		runID  string
		kind   RunKind
		parent string
	}{
		{"r-primary", RunKindPrimary, ""},
		{"r-runtime", RunKindPrimary, ""},
		{"r-child", RunKindSubagent, "s1"},
	} {
		state, ok := c.Get(tc.runID)
		if !ok {
			t.Fatalf("%s is not tracked", tc.runID)
		}
		if state.kind != tc.kind || state.parentSessionID != tc.parent {
			t.Fatalf("%s = %q/%q, want %q/%q", tc.runID, state.kind, state.parentSessionID, tc.kind, tc.parent)
		}
	}
}

// TestControllerDispatchTagsTheChildWithTheConversation runs the live dispatch
// path with the context shape a subagent's own execution carries — the
// conversation on the conversation-session key, a worker session on the
// agent-session key — and pins that the child run is tagged with the
// conversation. Tagging it with the agent session instead names a worker
// session as the parent conversation, and a per-conversation cancel or
// enumeration can then never reach the conversation that dispatched it.
func TestControllerDispatchTagsTheChildWithTheConversation(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runSvc := &state.RunStore{DB: db}
	// The dispatch persists its child run under the agent session, so both
	// sessions must exist: the conversation, and the worker session the
	// dispatching execution runs under.
	workerSession := "main:conv-1:agent-1:exec-1"
	ensureRunSessions(t, db, "conv-1", workerSession)
	parent, err := runSvc.CreateRun(ctx, workerSession, "parent")
	if err != nil {
		t.Fatal(err)
	}
	owner := &Runner{Deps: &Deps{RunRT: runSvc}, SubagentExecutor: usageObservingSubagentExecutor{}, Control: NewController()}
	// sid reads the agent session here, so a dispatch keyed on it would record
	// this worker session as the parent instead of the conversation.
	base := toolpkg.WithConversationSessionID(
		toolpkg.WithRunID(llm.WithAgentSessionID(ctx, workerSession), parent.ID),
		"conv-1",
	)
	prep, err := prepareSubagentExecution(base, Factory{AgentName: "main", Owner: owner, Home: t.TempDir()}, "task-1", "do work", "general-purpose")
	if err != nil {
		t.Fatal(err)
	}
	childRunID := strings.TrimSpace(prep.entry.RunID)
	if childRunID == "" {
		t.Fatal("the dispatch created no child run")
	}
	state, ok := owner.Control.Get(childRunID)
	if !ok {
		t.Fatal("the child run is not tracked")
	}
	if state.kind != RunKindSubagent {
		t.Fatalf("child kind = %q, want %q", state.kind, RunKindSubagent)
	}
	if state.parentSessionID != "conv-1" {
		t.Fatalf("child parent = %q, want the conversation id conv-1", state.parentSessionID)
	}
	if session := controllerRunSession(owner.Control, childRunID); session != prep.workerSessionID {
		t.Fatalf("child session = %q, want the worker session %q", session, prep.workerSessionID)
	}
	if prep.workerSessionID == "" || prep.workerSessionID == "conv-1" {
		t.Fatalf("worker session = %q; the dispatch must run under its own", prep.workerSessionID)
	}
}

// TestControllerRegistrationAndEnumerationDoNotDeadlock pins the lock order
// of the controller. A registration takes the run's own lock and then the
// controller's; an enumeration takes the controller's and then the run's. In
// that order the two are a deadlock: one goroutine holds the run's lock and
// waits for the controller's, the other holds the controller's and waits for
// the run's. The pair is not exotic — a subagent dispatch registers a child
// run while a surface lists what is running — so the two locks are never
// held together, and this test holds them apart under load.
//
// The test fails rather than hangs: a deadlock that never releases the test
// would be a hung CI job rather than a reported failure.
func TestControllerRegistrationAndEnumerationDoNotDeadlock(t *testing.T) {
	c := NewController()
	// The controller's table holds a crowd of runs, so an enumeration walks
	// it for long enough to overlap a registration.
	for i := 0; i < 200; i++ {
		if !c.TrackChild(fmt.Sprintf("held-%d", i), fmt.Sprintf("ws-held-%d", i), "conv-1", func() {}) {
			t.Fatal("track")
		}
	}
	const workers = 6
	const rounds = 300
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				runID := fmt.Sprintf("run-%d-%d", worker, round)
				c.TrackChild(runID, fmt.Sprintf("ws-%d", worker), "conv-1", func() {})
				c.LiveRuns()
				c.Find("conv-1")
				c.Current()
				c.Get(runID)
				c.Finish(runID)
			}
		}(worker)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the controller deadlocked: a registration and an enumeration each held one lock and waited for the other")
	}
}

// TestControllerLiveRunsSnapshotsEveryRunInIDOrder pins the enumeration a
// surface sees: every run this controller holds, the conversation's own turn
// apart from its children, in run-ID order so the same controller answers the
// same way twice, and a finished run is no longer listed.
func TestControllerLiveRunsSnapshotsEveryRunInIDOrder(t *testing.T) {
	c := NewController()
	if c.LiveRuns() != nil {
		t.Fatal("an empty controller lists no runs")
	}
	if !c.TrackChild("child-b", "main:s1:b", "s1", func() {}) ||
		!c.Track("run-1", "s1", func() {}) ||
		!c.TrackChild("child-a", "main:s1:a", "s1", func() {}) ||
		!c.Track("run-2", "s2", func() {}) {
		t.Fatal("track")
	}
	want := []LiveRun{
		{RunID: "child-a", SessionID: "main:s1:a", ParentSessionID: "s1", Phase: Running, Kind: RunKindSubagent},
		{RunID: "child-b", SessionID: "main:s1:b", ParentSessionID: "s1", Phase: Running, Kind: RunKindSubagent},
		{RunID: "run-1", SessionID: "s1", Phase: Running, Kind: RunKindPrimary},
		{RunID: "run-2", SessionID: "s2", Phase: Running, Kind: RunKindPrimary},
	}
	// Map iteration is randomly ordered, so one snapshot proves nothing.
	for attempt := 0; attempt < 20; attempt++ {
		if got := c.LiveRuns(); !reflect.DeepEqual(got, want) {
			t.Fatalf("attempt %d: LiveRuns = %+v, want %+v", attempt, got, want)
		}
	}
	if !c.WaitApproval("run-1") {
		t.Fatal("wait")
	}
	want[2].Phase = Waiting
	if got := c.LiveRuns(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after the gate = %+v, want %+v", got, want)
	}
	if !c.Finish("run-1") {
		t.Fatal("finish")
	}
	for _, r := range c.LiveRuns() {
		if r.RunID == "run-1" {
			t.Fatal("a finished run is still listed")
		}
	}
	if !c.Untrack("child-a") {
		t.Fatal("untrack")
	}
	for _, r := range c.LiveRuns() {
		if r.RunID == "child-a" {
			t.Fatal("an untracked run is still listed")
		}
	}
}

// TestControllerCurrentPrefersTheConversationTurn pins the target a caller
// with no run ID gets: the user's Esc reaches the conversation's own turn even
// though a child run is live in the same map and sorts ahead of it.
func TestControllerCurrentPrefersTheConversationTurn(t *testing.T) {
	c := NewController()
	if !c.TrackChild("a-child", "main:s1:a", "s1", func() {}) {
		t.Fatal("track child")
	}
	if !c.Track("b-turn", "s1", func() {}) {
		t.Fatal("track")
	}
	for attempt := 0; attempt < 20; attempt++ {
		id, sessionID, phase, ok := c.Current()
		if !ok || id != "b-turn" || sessionID != "s1" || phase != Running {
			t.Fatalf("attempt %d: Current = %q/%q/%v/%v", attempt, id, sessionID, phase, ok)
		}
	}
	if !c.Finish("b-turn") {
		t.Fatal("finish")
	}
	// The turn is gone; the child is all that is left to name.
	if id, _, _, ok := c.Current(); !ok || id != "a-child" {
		t.Fatalf("Current with only a child = %q/%v", id, ok)
	}
	if !c.Finish("a-child") {
		t.Fatal("finish child")
	}
	if _, _, _, ok := c.Current(); ok {
		t.Fatal("an empty controller has no current run")
	}
}

// TestControllerFindNamesOneLiveRunPerSession pins the invariant the
// per-conversation cancel and aggregation rest on: a conversation's id names
// one live run — its own turn — and its children are reachable through the
// parent tag instead of by mistaking a worker session for a conversation.
func TestControllerFindNamesOneLiveRunPerSession(t *testing.T) {
	c := NewController()
	if !c.Track("run-1", "s1", func() {}) ||
		!c.TrackChild("child-a", "main:s1:a", "s1", func() {}) ||
		!c.TrackChild("child-b", "main:s1:b", "s1", func() {}) {
		t.Fatal("track")
	}
	id, phase, ok := c.Find("s1")
	if !ok || id != "run-1" || phase != Running {
		t.Fatalf("Find(s1) = %q/%v/%v, want the conversation's own run", id, phase, ok)
	}
	own := 0
	children := 0
	for _, r := range c.LiveRuns() {
		if r.SessionID == "s1" {
			own++
		}
		if r.Kind == RunKindSubagent && r.ParentSessionID == "s1" {
			children++
		}
	}
	if own != 1 {
		t.Fatalf("live runs named s1 = %d, want exactly 1", own)
	}
	if children != 2 {
		t.Fatalf("children of s1 = %d, want 2", children)
	}
}

// controllerHasQueue reports whether the controller's own map still holds the
// queue of a session.
func controllerHasQueue(c *Controller, sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.inputs[sessionID]
	return ok
}

// controllerRunSession reads the session a run belongs to under the
// controller's lock, which is where a run's session is written.
func controllerRunSession(c *Controller, runID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.runs[runID]
	if !ok {
		return ""
	}
	return state.SessionID
}

// TestControllerForgetSessionDropsTheQueueOfAnIdleSession pins what the
// controller's map may drop: the queue of a session nothing reaches — no run,
// no channel, no message — and nothing else.
func TestControllerForgetSessionDropsTheQueueOfAnIdleSession(t *testing.T) {
	c := NewController()
	if q := c.SessionQueue("ws-idle"); q == nil {
		t.Fatal("SessionQueue must create the queue")
	}
	if !controllerHasQueue(c, "ws-idle") {
		t.Fatal("the queue must be in the controller's map")
	}

	// A live run of a session keeps its queue, even a settled one.
	c.Track("run-live", "ws-live", func() {})
	live := c.SessionQueue("ws-live")
	live.Detach()
	c.forgetSession("ws-live")
	if !controllerHasQueue(c, "ws-live") {
		t.Fatal("a session with a live run must keep its queue")
	}

	// The idle session's queue goes.
	c.forgetSession("ws-idle")
	if controllerHasQueue(c, "ws-idle") {
		t.Fatal("an idle session's queue must be gone")
	}

	// The session table is the foreground slot table, and this plan leaves it
	// alone.
	c.mu.Lock()
	sessions := len(c.sessions)
	c.mu.Unlock()
	if sessions != 0 {
		t.Fatalf("sessions = %d, want the table left alone", sessions)
	}
}

// TestControllerForgetSessionKeepsAQueueThatStillHoldsSomething pins the two
// conditions that keep a queue: a message the user queued in it, and a turn
// still attached to it.
func TestControllerForgetSessionKeepsAQueueThatStillHoldsSomething(t *testing.T) {
	c := NewController()
	queued := c.SessionQueue("ws-queued")
	queued.Steer(Input{Text: "still here"})
	c.forgetSession("ws-queued")
	if !controllerHasQueue(c, "ws-queued") {
		t.Fatal("a queue holding a message must be kept")
	}

	live := c.SessionQueue("ws-runtime")
	live.Attach(NewTurnInputRuntime())
	c.forgetSession("ws-runtime")
	if !controllerHasQueue(c, "ws-runtime") {
		t.Fatal("a queue with a turn attached must be kept")
	}
}

// TestControllerFinishReleasesASubagentWorkerSession: a subagent's worker
// session keeps its queue only as long as its run does, while a conversation's
// own queue outlives its turns — that is what a conversation is.
func TestControllerFinishReleasesASubagentWorkerSession(t *testing.T) {
	c := NewController()
	c.TrackChild("child-1", "ws-child", "conv-1", func() {})
	child := c.SessionQueue("ws-child")
	child.Detach()
	if !controllerHasQueue(c, "ws-child") {
		t.Fatal("the worker session's queue must be there while its run lives")
	}
	c.Finish("child-1")
	if controllerHasQueue(c, "ws-child") {
		t.Fatal("a finished subagent run must release its worker session's queue")
	}

	c.Track("run-primary", "session-primary", func() {})
	c.SessionQueue("session-primary")
	c.Finish("run-primary")
	if !controllerHasQueue(c, "session-primary") {
		t.Fatal("a conversation's own queue must outlive its turns")
	}
}

func TestControllerLiveRunsAndCancelByTenantAgent(t *testing.T) {
	c := NewController()
	var aCancelled, bCancelled, childCancelled bool
	c.Track("r-a", "s-a", func() { aCancelled = true }, "sa-a")
	c.Track("r-b", "s-b", func() { bCancelled = true }, "sa-b")
	c.TrackChild("r-child", "worker-1", "s-a", func() { childCancelled = true }, "sa-a")
	defer c.Finish("r-a")
	defer c.Finish("r-b")
	defer c.Finish("r-child")

	aRuns := c.LiveRunsForAgent("sa-a")
	if len(aRuns) != 2 || aRuns[0].AgentID != "sa-a" || aRuns[1].AgentID != "sa-a" {
		t.Fatalf("LiveRunsForAgent(sa-a) = %+v", aRuns)
	}
	if n := c.CancelForAgent("sa-b", context.Canceled); n != 1 {
		t.Fatalf("CancelForAgent(sa-b) = %d, want 1", n)
	}
	if !bCancelled || aCancelled || childCancelled {
		t.Fatalf("cancel leaked across tenants: a=%v b=%v child=%v", aCancelled, bCancelled, childCancelled)
	}
	if n := c.CancelForAgent("sa-a", context.Canceled); n != 2 {
		t.Fatalf("CancelForAgent(sa-a) = %d, want 2 (primary + child)", n)
	}
	if !aCancelled || !childCancelled {
		t.Fatalf("own tenant runs were not cancelled: a=%v child=%v", aCancelled, childCancelled)
	}
}
