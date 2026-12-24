package run

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

func TestRetractSteerRemovesThePendingSteerItNames(t *testing.T) {
	rt := NewTurnInputRuntime()
	rt.enqueueEntry(TurnInputEntry{Mode: TurnInputModeSteer, Parts: []llm.ContentPart{llm.Text("first steer")}, Seq: 1})
	rt.enqueueEntry(TurnInputEntry{Mode: TurnInputModeFollowUp, Parts: []llm.ContentPart{llm.Text("a follow up")}, Seq: 2})
	rt.enqueueEntry(TurnInputEntry{Mode: TurnInputModeSteer, Parts: []llm.ContentPart{llm.Text("second steer")}, Seq: 3})

	if !rt.RetractSteer(3) {
		t.Fatalf("expected the named steer to be retracted")
	}

	remaining := rt.Snapshot()
	if len(remaining) != 2 {
		t.Fatalf("expected two entries left, got %#v", remaining)
	}
	if remaining[0].Mode != TurnInputModeSteer || llm.TextContent(remaining[0].Parts...) != "first steer" {
		t.Fatalf("expected earlier steer preserved, got %#v", remaining[0])
	}
	if remaining[1].Mode != TurnInputModeFollowUp || llm.TextContent(remaining[1].Parts...) != "a follow up" {
		t.Fatalf("expected follow-up preserved, got %#v", remaining[1])
	}
}

func TestTurnInputRuntimeNotifiesAllDeliveryHooks(t *testing.T) {
	rt := NewTurnInputRuntime()
	var first, second int
	rt.SetChangeHook(func([]TurnInputEntry) { first++ })
	rt.AddChangeHook(func([]TurnInputEntry) { second++ })
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("one")})
	rt.DrainSteers()
	if first != 1 || second != 1 {
		t.Fatalf("hooks = %d, %d", first, second)
	}
}

func TestRetractSteerLeavesFollowUpsAlone(t *testing.T) {
	rt := NewTurnInputRuntime()
	rt.enqueueEntry(TurnInputEntry{Mode: TurnInputModeFollowUp, Parts: []llm.ContentPart{llm.Text("just a follow up")}, Seq: 1})

	if rt.RetractSteer(1) {
		t.Fatalf("a follow-up is not a steer to retract")
	}
	if remaining := rt.Snapshot(); len(remaining) != 1 {
		t.Fatalf("expected follow-up untouched, got %#v", remaining)
	}

	var nilRT *TurnInputRuntime
	if nilRT.RetractSteer(1) {
		t.Fatalf("expected nil runtime to report no steer")
	}
}

func TestTurnInputRuntimeChangeHookFiresWhenPendingChanges(t *testing.T) {
	rt := NewTurnInputRuntime()
	var calls int
	var lastDelivered []TurnInputEntry
	rt.SetChangeHook(func(delivered []TurnInputEntry) {
		calls++
		lastDelivered = delivered
	})

	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("first")})
	rt.Enqueue(TurnInputModeFollowUp, []llm.ContentPart{llm.Text("later")})
	if calls != 0 {
		t.Fatalf("expected enqueue to be caller-synchronized, got %d hook calls", calls)
	}

	rt.DrainSteers()
	if calls != 1 {
		t.Fatalf("expected drain hook, got %d", calls)
	}
	if len(lastDelivered) != 1 || lastDelivered[0].Mode != TurnInputModeSteer {
		t.Fatalf("expected delivered steer passed to hook, got %#v", lastDelivered)
	}

	if rt.RetractSteer(1) {
		t.Fatalf("expected no steer left to retract")
	}
	if calls != 1 {
		t.Fatalf("expected no hook when retract changes nothing, got %d", calls)
	}

	rt.DrainAll()
	if calls != 2 {
		t.Fatalf("expected drain-all hook, got %d", calls)
	}
}

// Engine-side queue semantics (SUBAGENT_CONVERSATION plan 004, step 2). The
// surface-side halves of Q1–Q12 are pinned by the characterization tests in
// pkg/tui; these pin the engine's own behavior.

// Q1: steer admission follows the TUI rule — any message with parts steers,
// attachments included, because Payload carries what it attached back whole.
// A queue with no attached runtime has no turn to deliver into: the message
// is kept as a rejected steer instead of waiting for the next turn.
func TestInputQueueSteerAdmission(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "look", Attachments: []string{"file-1"}, MentionImages: []string{"shots/a.png"}, Payload: "surface record"}) {
		t.Fatal("an attached message must steer")
	}
	if got := rt.Snapshot(); len(got) != 1 || got[0].Mode != TurnInputModeSteer {
		t.Fatalf("steer did not reach the runtime: %#v", got)
	}
	send, _ := q.Next(BoundaryCompleted)
	if len(send) != 1 || send[0].Payload != "surface record" || send[0].Attachments[0] != "file-1" {
		t.Fatalf("payload did not travel with the steer: %#v", send)
	}

	q.Detach()
	if q.Steer(Input{Text: "missed the turn"}) {
		t.Fatal("a detached queue must not accept a steer")
	}
	send, restore := q.Next(BoundaryInterrupted)
	if len(send) != 0 || len(restore) != 1 || !restore[0].Rejected || restore[0].Text != "missed the turn" {
		t.Fatalf("detached steer = %#v, %#v", send, restore)
	}
}

// A closed conversation refuses people and still hears its own agents. A batch
// task's queue is closed so nobody joins the run, yet the subagent working that
// task reports to the agent that dispatched it, and that delivery is the
// message this conversation was waiting for.
func TestInputQueueSteerFromAgentPassesTheClosedGate(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Close()
	if q.Steer(Input{Text: "a person joining a batch task"}) {
		t.Fatal("a closed queue must refuse a person's steer")
	}
	if !q.SteerFromAgent(Input{Text: "<agent-message from=\"task-1\">found it</agent-message>"}) {
		t.Fatal("a closed queue must take a message from its own agent")
	}
	got := rt.Snapshot()
	if len(got) != 1 || got[0].Mode != TurnInputModeSteer {
		t.Fatalf("agent steer did not reach the runtime: %#v", got)
	}
	send, _ := q.Next(BoundaryCompleted)
	if len(send) != 1 || !strings.Contains(send[0].Text, "found it") {
		t.Fatalf("agent steer did not land in the steer lane: %#v", send)
	}
}

// Q4: recall picks the newest message by the shared enqueue clock, whichever
// lane it landed in. A steer the model is already answering is skipped —
// and because the runtime delivers FIFO, so is the whole steer lane.
func TestInputQueueRecallPicksNewestByLane(t *testing.T) {
	t.Run("newest is a pending steer", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.FollowUp(Input{Text: "older follow-up"})
		q.Steer(Input{Text: "newest steer"})
		in, ok := q.Recall()
		if !ok || in.Text != "newest steer" {
			t.Fatalf("recall = %#v, %v", in, ok)
		}
		if got := rt.Snapshot(); len(got) != 0 {
			t.Fatalf("retracted steer still in the runtime: %#v", got)
		}
	})
	t.Run("newest lands in the rejected lane", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.Steer(Input{Text: "older steer"})
		q.FollowUp(Input{Text: "newest rejected", Rejected: true})
		in, ok := q.Recall()
		if !ok || in.Text != "newest rejected" {
			t.Fatalf("recall = %#v, %v", in, ok)
		}
		if preview := q.Preview(); len(preview.Steers) != 1 {
			t.Fatalf("older steer must stay queued: %#v", preview)
		}
	})
	t.Run("in-flight steer is retracted from its delivery", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.FollowUp(Input{Text: "older follow-up"})
		q.Steer(Input{Text: "in flight"})
		// The runtime took the steer for a model call that has not begun
		// answering: it still shows in the queue, so it is still the user's.
		delivery := rt.BeginSteerDelivery(context.Background())
		if delivery == nil {
			t.Fatal("expected an in-flight delivery")
		}
		in, ok := q.Recall()
		if !ok || in.Text != "in flight" {
			t.Fatalf("recall = %#v, %v", in, ok)
		}
		if delivery.Commit() {
			t.Fatal("the call that carried a recalled steer must not commit it")
		}
	})
	t.Run("steer the model is answering is skipped", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.FollowUp(Input{Text: "older follow-up"})
		q.Steer(Input{Text: "being answered"})
		// Stand in for the instant between the commit and the queue hearing
		// of it: the steer still shows, but the model is answering it.
		rt.SetChangeHook(nil)
		delivery := rt.BeginSteerDelivery(context.Background())
		if delivery == nil || !delivery.Commit() {
			t.Fatal("expected a committed delivery")
		}
		in, ok := q.Recall()
		if !ok || in.Text != "older follow-up" {
			t.Fatalf("recall = %#v, %v", in, ok)
		}
	})
	t.Run("empty queue", func(t *testing.T) {
		if _, ok := (&InputQueue{}).Recall(); ok {
			t.Fatal("an empty queue recalls nothing")
		}
	})
}

// A steer still queued when the turn's runtime detached was never
// delivered — the run's deliveries settle before it can end — so it must
// stay editable, and once recalled the boundary must not send it either.
func TestRecallSteerAfterRuntimeDetach(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "test message", Parts: []llm.ContentPart{llm.Text("test message")}}) {
		t.Fatal("Steer failed")
	}

	q.Detach()
	if q.Runtime() != nil {
		t.Fatal("expected runtime to be nil after Detach")
	}

	in, ok := q.Recall()
	if !ok {
		t.Fatal("Recall failed after runtime detach, but the steer was never delivered")
	}
	if in.Text != "test message" {
		t.Fatalf("recalled %q, want %q", in.Text, "test message")
	}
	if preview := q.Preview(); len(preview.Steers) != 0 {
		t.Fatalf("expected 0 steers after recall, got %d", len(preview.Steers))
	}
	if send, _ := q.Next(BoundaryCompleted); len(send) != 0 {
		t.Fatalf("a recalled steer must not be sent by the boundary: %#v", send)
	}
}

// A steer taken for a model call that has not committed is still the user's:
// retracting it shrinks the delivery, aborts the call carrying it, and keeps
// that call from committing; rolling back returns only what is left.
func TestRetractSteerTakesItBackFromAnInFlightDelivery(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "first"})
	q.Steer(Input{Text: "second"})
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil || len(delivery.Entries()) != 2 {
		t.Fatalf("expected both steers in flight, got %#v", delivery.Entries())
	}
	aborted := 0
	delivery.bindAbort(func() { aborted++ })
	if !rt.RetractSteer(2) {
		t.Fatal("a steer whose call has not begun answering must be retractable")
	}
	if aborted != 1 {
		t.Fatalf("aborts=%d want 1: the call carrying the steer must be abandoned", aborted)
	}
	if got := delivery.Entries(); len(got) != 1 || got[0].Seq != 1 {
		t.Fatalf("delivery still carries %#v, want only the first steer", got)
	}
	if !delivery.Retracted() {
		t.Fatal("the delivery must report the retraction")
	}
	if delivery.Commit() {
		t.Fatal("a delivery a steer was retracted from must not commit")
	}
	if rt.RetractSteer(2) {
		t.Fatal("the same steer was retracted twice")
	}
	if !delivery.Rollback() {
		t.Fatal("rollback must settle the abandoned delivery")
	}
	if got := rt.Snapshot(); len(got) != 1 || got[0].Seq != 1 {
		t.Fatalf("rollback restored %#v, want only the steer that is left", got)
	}
	if delivery.Retracted() {
		t.Fatal("a settled delivery is no longer in flight")
	}
}

// A retraction can land between the tool boundary that took the steer and the
// start of the call that will carry it; binding the call's abort then fires it
// at once, so that call is never made with the steer.
func TestRetractSteerBeforeTheCallStartsAbortsItOnBind(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "only"})
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("expected a delivery")
	}
	if !rt.RetractSteer(1) {
		t.Fatal("expected the in-flight steer to be retractable")
	}
	aborted := 0
	delivery.bindAbort(func() { aborted++ })
	if aborted != 1 {
		t.Fatalf("aborts=%d want 1", aborted)
	}
}

// Once the model is answering a steer it is out of reach.
func TestRetractSteerFailsOnceCommitted(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "answered"})
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil || !delivery.Commit() {
		t.Fatal("expected a committed delivery")
	}
	if rt.RetractSteer(1) {
		t.Fatal("a committed steer was retracted")
	}
	if rt.RetractSteer(0) {
		t.Fatal("seq 0 never names a queued steer")
	}
}

// Q5, Q6, Q7: the boundary decides what follows a turn.
func TestInputQueueNextBoundaries(t *testing.T) {
	t.Run("completed drains one batch per turn", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.FollowUp(Input{Text: "rejected one", Rejected: true})
		q.FollowUp(Input{Text: "rejected two", Rejected: true})
		q.Steer(Input{Text: "undelivered steer"})
		q.FollowUp(Input{Text: "first follow-up"})
		q.FollowUp(Input{Text: "second follow-up"})
		q.Detach()
		var batches []string
		for {
			send, restore := q.Next(BoundaryCompleted)
			if len(restore) != 0 {
				t.Fatalf("a completed boundary restores nothing: %#v", restore)
			}
			if len(send) == 0 {
				break
			}
			texts := make([]string, 0, len(send))
			for _, in := range send {
				texts = append(texts, in.Text)
			}
			batches = append(batches, strings.Join(texts, "|"))
		}
		want := []string{"rejected one|rejected two", "undelivered steer", "first follow-up", "second follow-up"}
		if !reflect.DeepEqual(batches, want) {
			t.Fatalf("batches = %#v, want %#v", batches, want)
		}
	})
	t.Run("interrupt to send flushes the steers", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.Steer(Input{Text: "flush me"})
		q.FollowUp(Input{Text: "waits instead"})
		send, restore := q.Next(BoundaryInterruptToSend)
		if len(restore) != 0 || len(send) != 1 || send[0].Text != "flush me" {
			t.Fatalf("send = %#v, restore = %#v", send, restore)
		}
		if preview := q.Preview(); len(preview.FollowUp) != 1 {
			t.Fatalf("the follow-up must wait its turn: %#v", preview)
		}
	})
	t.Run("interrupted restores every lane in order", func(t *testing.T) {
		q := NewInputQueue()
		rt := NewTurnInputRuntime()
		q.Attach(rt)
		q.Steer(Input{Text: "a steer"})
		q.FollowUp(Input{Text: "b follow-up"})
		q.FollowUp(Input{Text: "a rejected", Rejected: true})
		send, restore := q.Next(BoundaryInterrupted)
		if len(send) != 0 {
			t.Fatalf("an interrupted boundary sends nothing: %#v", send)
		}
		texts := make([]string, 0, len(restore))
		for _, in := range restore {
			texts = append(texts, in.Text)
		}
		if want := []string{"a rejected", "a steer", "b follow-up"}; !reflect.DeepEqual(texts, want) {
			t.Fatalf("restore order = %#v, want %#v", texts, want)
		}
	})
}

// Q8: TakeAll returns everything in the order it was written, across lanes,
// and leaves nothing queued for the model or the composer.
func TestInputQueueTakeAllWrittenOrder(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.FollowUp(Input{Text: "first"})
	q.Steer(Input{Text: "second"})
	q.FollowUp(Input{Text: "third", Rejected: true})
	q.FollowUp(Input{Text: "fourth"})
	all := q.TakeAll()
	texts := make([]string, 0, len(all))
	for _, in := range all {
		texts = append(texts, in.Text)
	}
	if want := []string{"first", "second", "third", "fourth"}; !reflect.DeepEqual(texts, want) {
		t.Fatalf("take-all = %#v, want %#v", texts, want)
	}
	if got := rt.Snapshot(); len(got) != 0 {
		t.Fatalf("steers left in the runtime: %#v", got)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("queue not emptied: %#v", preview)
	}
}

// Q10: Discard retracts pending steers from the runtime before clearing, and
// counts what was actually dropped; delivered steers are not counted.
func TestInputQueueDiscardCountsWhatItDrops(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "steer"})
	q.FollowUp(Input{Text: "rejected", Rejected: true})
	q.FollowUp(Input{Text: "follow-up"})
	if dropped := q.Discard(); dropped != 3 {
		t.Fatalf("dropped = %d, want 3", dropped)
	}
	if got := rt.Snapshot(); len(got) != 0 {
		t.Fatalf("steer left in the runtime: %#v", got)
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("queue not emptied: %#v", preview)
	}

	// A steer taken for a model call that has not begun answering is still
	// the user's: discarding retracts it from that call and counts it.
	q2 := NewInputQueue()
	rt2 := NewTurnInputRuntime()
	q2.Attach(rt2)
	q2.Steer(Input{Text: "in flight"})
	delivery := rt2.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("expected an in-flight delivery")
	}
	q2.FollowUp(Input{Text: "follow-up"})
	if dropped := q2.Discard(); dropped != 2 {
		t.Fatalf("dropped = %d, want 2: the in-flight steer was never answered", dropped)
	}
	if delivery.Commit() {
		t.Fatal("the call carrying a discarded steer must not commit it")
	}

	// A steer the model is already answering is out of reach and not counted.
	q3 := NewInputQueue()
	rt3 := NewTurnInputRuntime()
	q3.Attach(rt3)
	q3.Steer(Input{Text: "being answered"})
	// Stand in for the instant between the commit and the queue hearing of it.
	rt3.SetChangeHook(nil)
	if d := rt3.BeginSteerDelivery(context.Background()); d == nil || !d.Commit() {
		t.Fatal("expected a committed delivery")
	}
	q3.FollowUp(Input{Text: "follow-up"})
	if dropped := q3.Discard(); dropped != 1 {
		t.Fatalf("a steer the model is answering must not be counted as dropped, got %d", dropped)
	}

	// With the runtime detached the steers never left the queue: all count.
	q4 := NewInputQueue()
	q4.Attach(NewTurnInputRuntime())
	q4.Steer(Input{Text: "never sent"})
	q4.Detach()
	if dropped := q4.Discard(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1: a steer left behind by a detached runtime was never delivered", dropped)
	}
}

// Q11: the preview shows each lane's entry text.
func TestInputQueuePreviewShowsEntryTexts(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	q.Steer(Input{Text: "steer preview"})
	q.FollowUp(Input{Text: "rejected preview", Rejected: true})
	q.FollowUp(Input{Text: "follow-up preview"})
	got := q.Preview()
	if !reflect.DeepEqual(got.Steers, []string{"steer preview"}) ||
		!reflect.DeepEqual(got.Rejected, []string{"rejected preview"}) ||
		!reflect.DeepEqual(got.FollowUp, []string{"follow-up preview"}) {
		t.Fatalf("preview = %#v", got)
	}
}

// The recall key hands back only what the person wrote. A peer message queued
// after their own stays in the queue for the turn its sender was answered for:
// it is not theirs to edit, and handing it to the composer would drop it from
// the boundary that runs it.
func TestRecallSkipsPeerEntries(t *testing.T) {
	q := NewInputQueue()
	q.Attach(NewTurnInputRuntime())
	q.FollowUp(Input{Text: "person A"})
	envelope := `<cross-session-message from="uds:/tmp/peer.sock" from-name="router-peer"> please confirm </cross-session-message>`
	if !q.FollowUp(Input{Text: envelope, Origin: state.MessageOriginPeer}) {
		t.Fatal("peer message was not queued")
	}

	in, ok := q.Recall()
	if !ok || in.Text != "person A" {
		t.Fatalf("recall = %#v, %v, want the person's own message", in, ok)
	}
	if preview := q.Preview(); !reflect.DeepEqual(preview.FollowUp, []string{envelope}) {
		t.Fatalf("the peer message must stay queued: %#v", preview)
	}
	if _, ok := q.Recall(); ok {
		t.Fatal("recall handed back the peer message")
	}
	if preview := q.Preview(); !reflect.DeepEqual(preview.FollowUp, []string{envelope}) {
		t.Fatalf("a refused recall touched the queue: %#v", preview)
	}
}

// Editable is the preview's honest answer to "is there anything here the
// person can recall": a peer message is not theirs, so a queue holding only one
// advertises no recall, and their own message makes it true again.
func TestPreviewEditableTracksThePersonOnly(t *testing.T) {
	q := NewInputQueue()
	envelope := `<cross-session-message from="uds:/tmp/peer.sock" from-name="router-peer"> please confirm </cross-session-message>`
	q.FollowUp(Input{Text: envelope, Origin: state.MessageOriginPeer})
	if q.Preview().Editable {
		t.Fatal("a queue holding only another agent's message advertises recall")
	}
	q.FollowUp(Input{Text: "typed by the person"})
	if !q.Preview().Editable {
		t.Fatal("a queued message the person wrote must advertise recall")
	}
}

// Q3 (engine half): a delivery the runtime commits leaves the steer lane and
// waits on the delivered list for the surface to render, whole.
func TestInputQueueDeliveryReachesDeliveredList(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	q.Steer(Input{Text: "delivered", Payload: "surface record"})
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("expected a delivery")
	}
	if !delivery.Commit() {
		t.Fatal("expected the delivery to commit")
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("delivered steer still previews as pending: %#v", preview)
	}
	delivered := q.TakeDelivered()
	if len(delivered) != 1 || delivered[0].Text != "delivered" || delivered[0].Payload != "surface record" {
		t.Fatalf("delivered = %#v", delivered)
	}
	if again := q.TakeDelivered(); len(again) != 0 {
		t.Fatalf("delivered list must drain: %#v", again)
	}
}

func TestClosedQueueTakesNothing(t *testing.T) {
	q := NewInputQueue()
	if q.Closed() {
		t.Fatal("a fresh queue is closed")
	}
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "before"}) {
		t.Fatal("an open queue refused a steer")
	}
	q.Close()
	if !q.Closed() {
		t.Fatal("Close did not close the queue")
	}
	if q.Steer(Input{Text: "steer after close"}) {
		t.Fatal("a closed queue accepted a steer")
	}
	if q.FollowUp(Input{Text: "follow-up after close"}) {
		t.Fatal("a closed queue accepted a follow-up")
	}
	// Nothing landed anywhere: a batch turn has no rejected lane and no
	// follow-up lane to deliver from later.
	if p := q.Preview(); len(p.Steers) != 1 || len(p.Rejected) != 0 || len(p.FollowUp) != 0 {
		t.Fatalf("lanes after close = %d steers, %d rejected, %d follow-ups; want the one steer taken before the close only", len(p.Steers), len(p.Rejected), len(p.FollowUp))
	}
	// Closing is idempotent.
	q.Close()
	if p := q.Preview(); len(p.Steers) != 1 || len(p.Rejected) != 0 || len(p.FollowUp) != 0 {
		t.Fatalf("a second Close changed the lanes: %d/%d/%d", len(p.Steers), len(p.Rejected), len(p.FollowUp))
	}
}

func TestInterruptToSendReportsFalseWithNothingWaiting(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	if rt.InterruptToSend() {
		t.Fatal("an empty runtime reported something to send")
	}
	// A follow-up is not a steer: it waits for the turn boundary by definition,
	// so Esc keeps its other meaning.
	rt.Enqueue(TurnInputModeFollowUp, []llm.ContentPart{llm.Text("a follow up")})
	if rt.InterruptToSend() {
		t.Fatal("a follow-up alone reported something to send")
	}
	if aborted != 0 {
		t.Fatalf("abort called %d times with nothing waiting; want 0", aborted)
	}
}

func TestInterruptToSendAbortsTheCallInFlight(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("keep going")})
	rt.bindCallAbort(func() { aborted++ })
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer reported nothing to send")
	}
	if aborted != 1 {
		t.Fatalf("abort called %d times; want 1", aborted)
	}
	// The handle belongs to the call until the loop retires it, so a second
	// press abandons that same call again rather than going quiet.
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer stopped reporting something to send")
	}
	if aborted != 2 {
		t.Fatalf("abort called %d times after a second press; want 2", aborted)
	}
	rt.endCall()
	if !rt.InterruptToSend() {
		t.Fatal("the steer is still waiting after the call was retired")
	}
	if aborted != 2 {
		t.Fatalf("abort called %d times after endCall; want the retired handle left alone", aborted)
	}
}

func TestInterruptToSendWithoutACallStillReportsTrue(t *testing.T) {
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("keep going")})
	// With no call and no tool in flight — an approval gate waiting — there is
	// no handle to fire, but the message still goes out at the next boundary,
	// so the surface must not fall back to cancelling.
	if !rt.InterruptToSend() {
		t.Fatal("a waiting steer between calls reported nothing to send")
	}
}

func TestInterruptToSendSeesASteerItsCallIsCarrying(t *testing.T) {
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("keep going")})
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("the queued steer was not taken for the call")
	}
	// Out of pending, but unsettled: the model has not begun answering it.
	if !rt.InterruptToSend() {
		t.Fatal("a steer riding an unsettled call reported nothing to send")
	}
	delivery.Commit()
	if rt.InterruptToSend() {
		t.Fatal("a committed steer still reported something to send")
	}
}

// Esc with a steer waiting reaches the tool calls the turn is executing, not
// only its model call: a command still running is what the steer would
// otherwise wait out.
func TestInterruptToSendInterruptsTheToolsExecuting(t *testing.T) {
	rt := NewTurnInputRuntime()
	first, releaseFirst := rt.interruptibleTools(context.Background())
	second, releaseSecond := rt.interruptibleTools(context.Background())
	defer releaseSecond()
	done, releaseDone := rt.interruptibleTools(context.Background())
	releaseDone()

	if rt.InterruptToSend() {
		t.Fatal("an empty runtime reported something to send")
	}
	if first.Err() != nil || second.Err() != nil {
		t.Fatal("Esc with nothing waiting interrupted a tool; it must cancel the run instead")
	}

	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop that")})
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer reported nothing to send")
	}
	for name, ctx := range map[string]context.Context{"first": first, "second": second} {
		if !errors.Is(context.Cause(ctx), errInterruptToSend) {
			t.Fatalf("%s tool scope cause = %v, want the interrupt to send", name, context.Cause(ctx))
		}
	}
	if errors.Is(context.Cause(done), errInterruptToSend) {
		t.Fatal("a released scope was interrupted again")
	}
	releaseFirst()
	releaseFirst() // releasing twice is harmless
}

// A tool scope opened after Esc asked to send, while its steer still waits,
// is cancelled at once: the call would be preempted at its boundary anyway and
// must not slip into the gap. Taking the steer ends that state.
func TestToolScopeOpenedAfterEscIsInterruptedAtOnce(t *testing.T) {
	rt := NewTurnInputRuntime()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("stop that")})
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer reported nothing to send")
	}
	late, releaseLate := rt.interruptibleTools(context.Background())
	defer releaseLate()
	if !errors.Is(context.Cause(late), errInterruptToSend) {
		t.Fatalf("late scope cause = %v, want the interrupt to send", context.Cause(late))
	}
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil || !delivery.CommitNow() {
		t.Fatal("the steer Esc sent was not committed at the handoff")
	}
	after, releaseAfter := rt.interruptibleTools(context.Background())
	defer releaseAfter()
	if after.Err() != nil {
		t.Fatalf("a scope opened after the steer went out was cancelled: %v", context.Cause(after))
	}
}

// Taking back the steer Esc was pressed for also takes back the "send it
// now": a steer queued later is an ordinary one — it neither cuts a tool
// short nor skips its own delivery boundary.
func TestRetractingTheSteerForgetsEscsSendNow(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "never mind", Parts: []llm.ContentPart{llm.Text("never mind")}}) {
		t.Fatal("the running turn refused the steer")
	}
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer reported nothing to send")
	}
	if _, ok := q.Recall(); !ok {
		t.Fatal("the steer could not be recalled")
	}
	if !q.Steer(Input{Text: "later", Parts: []llm.ContentPart{llm.Text("later")}}) {
		t.Fatal("the running turn refused the later steer")
	}
	scope, release := rt.interruptibleTools(context.Background())
	defer release()
	if scope.Err() != nil {
		t.Fatalf("an ordinary steer cut a tool short: %v", context.Cause(scope))
	}
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("the later steer was not taken")
	}
	if delivery.CommitNow() {
		t.Fatal("an ordinary steer was committed at the handoff as if Esc had sent it")
	}
}

// Esc is the user sending: the delivery that carries the queued steer is
// reported as delivered where the turn takes it, so the surface moves the
// message into the transcript at the handoff instead of at the next call's
// first output.
func TestInterruptToSendCommitsTheSteerAtTheHandoff(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	rt.bindCallAbort(func() {})
	if !q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
		t.Fatal("the running turn refused the steer")
	}
	if !rt.InterruptToSend() {
		t.Fatal("a queued steer reported nothing to send")
	}
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("the queued steer was not taken for the call")
	}
	if !delivery.CommitNow() {
		t.Fatal("the delivery carrying Esc's intent did not commit at the handoff")
	}
	if preview := q.Preview(); preview.Visible() {
		t.Fatalf("queue still shows the steer Esc sent: %#v", preview)
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "keep going" {
		t.Fatalf("delivered = %#v, want the steer Esc sent", delivered)
	}
	// Settled at the handoff: the boundary the next call reaches has nothing
	// left to commit.
	if delivery.Commit() {
		t.Fatal("the handoff commit left the delivery still to settle")
	}
}

// A steer the user merely queued keeps the ordinary boundary — the model's
// first output — so a call that fails before answering it can still put it
// back in the queue. Esc's intent is what changed the moment, nothing else.
func TestAQueuedSteerWaitsForTheAnswerWithoutEsc(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "keep going", Parts: []llm.ContentPart{llm.Text("keep going")}}) {
		t.Fatal("the running turn refused the steer")
	}
	delivery := rt.BeginSteerDelivery(context.Background())
	if delivery == nil {
		t.Fatal("the queued steer was not taken for the call")
	}
	if delivery.CommitNow() {
		t.Fatal("a delivery that carries no Esc intent committed at the handoff")
	}
	if p := q.Preview(); len(p.Steers) != 1 || p.Steers[0] != "keep going" {
		t.Fatalf("the steer left the preview before the model answered it: %#v", p)
	}
	if delivered := q.TakeDelivered(); len(delivered) != 0 {
		t.Fatalf("delivered = %#v, want nothing until the model answers", delivered)
	}
	// The ordinary boundary still reports it, exactly as before.
	if !delivery.Commit() {
		t.Fatal("the call's first output did not commit the steer")
	}
	if delivered := q.TakeDelivered(); len(delivered) != 1 || delivered[0].Text != "keep going" {
		t.Fatalf("delivered = %#v, want the steer the model answered", delivered)
	}
}

// A peer message reaches the model as a meta message carrying its origin, all
// the way through the queue: the entry the runtime hands the model keeps what
// the surface put on the input (plan 196 §3.1). The origin is what tells the
// surface the row was not typed here, and it must not be lost between the
// queue's steer lane and the request.
func TestInputQueuePeerOriginReachesTheModel(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	envelope := "<cross-session-message from=\"uds:/tmp/fb-socks-1/9.sock\">\nhi\n</cross-session-message>"
	if !q.Steer(Input{Text: envelope, Parts: []llm.ContentPart{llm.Text(envelope)}, Origin: state.MessageOriginPeer}) {
		t.Fatal("the peer message did not steer")
	}
	entries := rt.DrainSteers()
	if len(entries) != 1 {
		t.Fatalf("drained %d entries, want 1", len(entries))
	}
	if entries[0].Origin != state.MessageOriginPeer {
		t.Fatalf("entry origin = %q, want %q", entries[0].Origin, state.MessageOriginPeer)
	}
	var w toolOrchestrationLLM
	msgs, _ := w.steerMessages(context.Background(), entries)
	if len(msgs) != 1 {
		t.Fatalf("steerMessages produced %d messages, want 1", len(msgs))
	}
	if !msgs[0].IsMeta {
		t.Fatal("a peer message must reach the model as meta")
	}
	if msgs[0].Origin != state.MessageOriginPeer {
		t.Fatalf("model message origin = %q, want %q", msgs[0].Origin, state.MessageOriginPeer)
	}
	if got := msgs[0].TextContent(); got != envelope {
		t.Fatalf("model message text = %q, want the envelope", got)
	}

	// A message the person typed is untouched: no meta marker, no origin.
	if !q.Steer(Input{Text: "typed here"}) {
		t.Fatal("the typed message did not steer")
	}
	plain, _ := w.steerMessages(context.Background(), rt.DrainSteers())
	if len(plain) != 1 || plain[0].IsMeta || plain[0].Origin != "" {
		t.Fatalf("typed steer = %+v, want a plain user message", plain)
	}
}

// A steer keeps the line its sender wrote: the queue holds it while the message
// waits and the model call's delivery carries it, so a surface draws the message
// as typed rather than as the parts the model reads.
func TestSteerCarriesItsDisplayTextToTheModelCall(t *testing.T) {
	q := NewInputQueue()
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.Steer(Input{Text: "/probe go", Display: "/probe go", Parts: []llm.ContentPart{llm.Text("go")}}) {
		t.Fatal("the skill command did not steer")
	}
	snapshot := rt.Snapshot()
	if len(snapshot) != 1 || snapshot[0].Display != "/probe go" {
		t.Fatalf("snapshot = %+v, want the line as typed", snapshot)
	}
	entries := rt.BeginSteerDelivery(context.Background()).Entries()
	if len(entries) != 1 || entries[0].Display != "/probe go" {
		t.Fatalf("delivery entries = %+v, want the line as typed", entries)
	}
}

// A steer that carries pictures and no words sends the model the same sentence
// a turn does: the queue's own text is the chip its popover shows, never the
// prompt. Words the person typed are sent exactly as they are.
func TestSteerPartsImageOnlyAddsTheSentence(t *testing.T) {
	imageOnly := Input{
		Text: "[Image #1]",
		Parts: []llm.ContentPart{
			llm.ImageBase64("image/png", "iVBORw0KGgo="),
			llm.Text(llm.ImageSourceNote("/tmp/b.png")),
		},
	}
	got := steerParts(imageOnly)
	if len(got) != 3 || got[0].Type != llm.ContentTypeText || got[0].Text != llm.ImageOnlyUserText {
		t.Fatalf("parts = %#v, want the image-only sentence in front", got)
	}
	if got[1] != imageOnly.Parts[0] || got[2] != imageOnly.Parts[1] {
		t.Fatalf("parts = %#v, want the image and its note untouched behind the sentence", got)
	}

	typed := Input{Text: "make it blue", Parts: []llm.ContentPart{llm.Text("make it blue")}}
	if got := steerParts(typed); len(got) != 1 || got[0].Text != "make it blue" {
		t.Fatalf("typed steer parts = %#v, want them as given", got)
	}
}

// A peer letter is another agent's Markdown, not words typed at this terminal:
// the queue keeps the copy it shows and falls back to whole, newlines and all,
// so the letter card and a parked peer turn read the report as written (plan
// 397). A person's own input still collapses to one line.
func TestSteerFromAgentKeepsPeerLetterNewlines(t *testing.T) {
	const letter = "<agent-message from=\"x\">line one\n\nline two\n</agent-message>"
	peerInput := func() Input {
		return Input{Text: letter, Parts: []llm.ContentPart{llm.Text(letter)}, Origin: state.MessageOriginPeer}
	}

	t.Run("steer", func(t *testing.T) {
		q := NewInputQueue()
		q.Attach(NewTurnInputRuntime())
		if !q.SteerFromAgent(peerInput()) {
			t.Fatal("a peer steer must be taken")
		}
		if got := q.Runtime().DrainSteers(); len(got) != 1 {
			t.Fatalf("drained %#v, want the one steer", got)
		}
		delivered := q.TakeDelivered()
		if len(delivered) != 1 {
			t.Fatalf("delivered %#v, want one entry", delivered)
		}
		if !strings.Contains(delivered[0].Text, "\n\nline two") {
			t.Fatalf("peer letter lost its newlines: %q", delivered[0].Text)
		}
	})

	t.Run("follow-up", func(t *testing.T) {
		q := NewInputQueue()
		if !q.FollowUp(peerInput()) {
			t.Fatal("a peer follow-up must be taken")
		}
		send, _ := q.Next(BoundaryCompleted)
		if len(send) != 1 || !strings.Contains(send[0].Text, "\n\nline two") {
			t.Fatalf("peer follow-up lost its newlines: %#v", send)
		}
	})

	t.Run("a person's text still collapses", func(t *testing.T) {
		q := NewInputQueue()
		q.Attach(NewTurnInputRuntime())
		if !q.Steer(Input{Text: "line one\n\nline two"}) {
			t.Fatal("a person's steer must be taken")
		}
		q.Runtime().DrainSteers()
		delivered := q.TakeDelivered()
		if len(delivered) != 1 || delivered[0].Text != "line one line two" {
			t.Fatalf("typed steer = %#v, want the old one-line copy", delivered)
		}
	})
}

// SteerIfAttached is the atomic check-and-enqueue the process-exit dispatcher
// relies on (plan 518): it steers only into an attached turn runtime, and a
// detached queue keeps nothing — no rejected steer, no composer text.
func TestInputQueueSteerIfAttachedLeavesNothingWhenDetached(t *testing.T) {
	q := NewInputQueue()
	if q.SteerIfAttached(Input{Text: "no turn yet"}) {
		t.Fatal("a detached queue accepted SteerIfAttached")
	}
	if got := q.Preview(); got.Visible() || len(q.TakeAll()) != 0 {
		t.Fatalf("a detached SteerIfAttached left input behind: %#v", got)
	}
	rt := NewTurnInputRuntime()
	q.Attach(rt)
	if !q.SteerIfAttached(Input{Text: "the process exited", Origin: state.MessageOriginProcess}) {
		t.Fatal("an attached queue refused SteerIfAttached")
	}
	entries := rt.Snapshot()
	if len(entries) != 1 || entries[0].Mode != TurnInputModeSteer || entries[0].Origin != state.MessageOriginProcess {
		t.Fatalf("attached steer = %#v, want the process-origin steer", entries)
	}
	// The Detach window: after the turn detached, the same call refuses and
	// still leaves no rejected steer and no queued lane behind.
	q.Detach()
	if q.SteerIfAttached(Input{Text: "arrived in the detach window"}) {
		t.Fatal("SteerIfAttached was accepted after Detach")
	}
	if got := q.Preview(); len(got.Rejected) != 0 || len(got.FollowUp) != 0 || len(got.Steers) != 1 {
		t.Fatalf("the detach window changed the queue: %#v", got)
	}

	closed := NewInputQueue()
	closed.Attach(NewTurnInputRuntime())
	closed.Close()
	if closed.SteerIfAttached(Input{Text: "closed"}) {
		t.Fatal("a closed queue accepted SteerIfAttached")
	}
	if got := closed.Preview(); got.Visible() {
		t.Fatalf("a closed queue kept SteerIfAttached input: %#v", got)
	}
}

// A retry back-off wait is not work: a steer that arrives while the model
// call in flight sleeps between attempts ends that wait at once — the same
// interrupt to send Esc presses — so the message reaches the next request
// instead of waiting out a back-off that grows without a cap.
func TestASteerEndsTheRetryWaitInFlight(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	rt.RetryWaitBegun()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("continue")})
	if aborted != 1 {
		t.Fatalf("abort called %d times for a steer queued during the retry wait; want 1", aborted)
	}
	if !rt.sendNow {
		t.Fatal("the steer that ended the wait must be sent now, not at the next output boundary")
	}
	rt.endCall()
}

// A steer already queued when the wait begins ends it at once.
func TestARetryWaitEndsForASteerAlreadyQueued(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("continue")})
	rt.RetryWaitBegun()
	if aborted != 1 {
		t.Fatalf("abort called %d times for a steer queued before the retry wait; want 1", aborted)
	}
	rt.endCall()
}

// A steer the retrying call already carries does not end its wait: it belongs
// to that call, and ending the wait for it would turn the back-off into a
// tight loop.
func TestASteerInFlightDoesNotEndTheRetryWait(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("continue")})
	if rt.BeginSteerDelivery(context.Background()) == nil {
		t.Fatal("the queued steer was not taken for the call")
	}
	rt.RetryWaitBegun()
	if aborted != 0 {
		t.Fatalf("abort called %d times for a steer the retrying call already carries; want 0", aborted)
	}
	rt.endCall()
}

// Once the wait is over a steer is an ordinary one again: it waits for the
// next tool boundary and does not stop the call in flight.
func TestASteerAfterTheRetryWaitDoesNotInterrupt(t *testing.T) {
	rt := NewTurnInputRuntime()
	aborted := 0
	rt.bindCallAbort(func() { aborted++ })
	rt.RetryWaitBegun()
	rt.RetryWaitEnded()
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("continue")})
	if aborted != 0 {
		t.Fatalf("abort called %d times after the wait ended; want 0", aborted)
	}
	rt.endCall()
}

// SteerArrived is the signal wait tools select on: only steer entries ring it,
// and a steer waiting when a wait begins is visible through HasSteers before
// any signal is read.
func TestTurnInputRuntimeSteerArrivedSignalsSteersOnly(t *testing.T) {
	var nilRT *TurnInputRuntime
	if ch := nilRT.SteerArrived(); ch != nil {
		t.Fatal("nil runtime SteerArrived must be a nil channel")
	}
	rt := &TurnInputRuntime{} // zero-value literal, not the constructor
	ch := rt.SteerArrived()
	rt.Enqueue(TurnInputModeFollowUp, []llm.ContentPart{llm.Text("later")})
	select {
	case <-ch:
		t.Fatal("a follow-up must not signal SteerArrived")
	default:
	}
	rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("peer letter")})
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("a steer must signal SteerArrived promptly")
	}
	if !rt.HasSteers() {
		t.Fatal("the steer is still pending until drained")
	}
	rt.DrainSteers()
	if rt.HasSteers() {
		t.Fatal("DrainSteers must leave no pending steers")
	}
}
