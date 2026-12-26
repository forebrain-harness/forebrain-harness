// Turn input: the runtime, its queue, and steer/follow-up handling.
package run

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

type TurnInputMode string

const (
	TurnInputModeSteer    TurnInputMode = "steer"
	TurnInputModeFollowUp TurnInputMode = "follow_up"
)

type TurnInputEntry struct {
	Mode  TurnInputMode
	Parts []llm.ContentPart
	// Seq is the queue's shared enqueue clock, carried into the runtime so the
	// queue can reconcile its own lanes when the runtime reports a delivery.
	Seq int
	// Display is the message as its sender wrote it, for the surface to draw
	// when the entry is delivered. Parts are what the model reads, which for a
	// skill command is only the request it expanded into; empty when the
	// sender keeps no line of its own (the parts' text then stands in).
	Display string
	// SkillName and SkillPath carry the trusted explicit skill selection of a
	// steer typed as a skill command in a subagent's view: delivering the
	// steer activates that skill. Empty for every other entry.
	SkillName string
	SkillPath string
	// Skills carries every explicit skill this steer activates, in order,
	// matching Input.Skills. SkillName/SkillPath stay as the single-skill
	// compatibility fallback when Skills is empty.
	Skills []SkillSelection
	// Origin names who wrote this entry on the person's behalf when it was not
	// the person (state.MessageOrigin*): the message the model reads is marked
	// meta and carries it. Empty for everything a person typed here.
	Origin string
}

type TurnInputRuntime struct {
	mu      sync.Mutex
	pending []TurnInputEntry
	// inflight are the deliveries taken for a model call that have not settled.
	// A steer in one of them has left pending but is still the user's to take
	// back until its call commits (see RetractSteer).
	inflight []*SteerDelivery
	onChange []func(delivered []TurnInputEntry)
	// callAbort abandons the model call in flight; nil between calls. The
	// orchestration loop binds it for every request, not only the ones carrying
	// a steer, which is what lets Esc stop a call that is already streaming an
	// answer nobody asked to continue.
	callAbort func()
	// toolAborts abandon the tool calls the turn is executing, one per open
	// scope (see interruptibleTools): a streamed call, or the batch the turn
	// runs after its response. Esc reaches them the way it reaches the call,
	// because a command still running is exactly what the user chose not to
	// wait for.
	toolAborts map[int]func()
	toolSeq    int
	// sendNow records that the user pressed Esc to send what is queued (see
	// InterruptToSend). The next steer delivery this turn takes carries it, and
	// the loop then reports those entries as delivered at the handoff instead
	// of at the next call's first output: Esc is the user sending, so that is
	// the event the surface must show, not the model's answer to it.
	sendNow bool
	// retryWait records that the model call in flight is sleeping between retry
	// attempts (llm.RetryWaitObserver). The wait is not work: a steer arriving
	// while it runs ends it at once, so the message reaches the next request
	// instead of waiting out a back-off that grows without a cap.
	retryWait bool
	// steerArrived is a capacity-1 signal posted whenever a steer joins pending.
	// A wait tool that can yield without cancelling work (subagent_wait, a
	// process readiness wait) selects on it so an incoming peer or user message
	// ends the wait now instead of sleeping to its timeout. Lazily allocated
	// under mu so a bare &TurnInputRuntime{} literal also signals.
	steerArrived chan struct{}
}

func NewTurnInputRuntime() *TurnInputRuntime {
	return &TurnInputRuntime{}
}

func (r *TurnInputRuntime) Enqueue(mode TurnInputMode, parts []llm.ContentPart) {
	r.enqueueEntry(TurnInputEntry{Mode: mode, Parts: parts})
}

// enqueueEntry stamps the entry with the shared clock before it joins the
// runtime's pending list.
func (r *TurnInputRuntime) enqueueEntry(entry TurnInputEntry) {
	if r == nil || len(entry.Parts) == 0 {
		return
	}
	cloned := append([]llm.ContentPart(nil), entry.Parts...)
	r.mu.Lock()
	r.pending = append(r.pending, TurnInputEntry{Mode: entry.Mode, Parts: cloned, Seq: entry.Seq, Display: entry.Display, SkillName: entry.SkillName, SkillPath: entry.SkillPath, Skills: append([]SkillSelection(nil), entry.Skills...), Origin: entry.Origin})
	if entry.Mode == TurnInputModeSteer {
		if r.steerArrived == nil {
			r.steerArrived = make(chan struct{}, 1)
		}
		select {
		case r.steerArrived <- struct{}{}:
		default:
		}
	}
	// A steer typed while the call in flight sleeps between retry attempts
	// ends that wait at once, the way Esc's interrupt-to-send does: the
	// back-off is not work, and the message is what the next attempt is for.
	endWait := entry.Mode == TurnInputModeSteer && r.retryWait && r.callAbort != nil
	r.mu.Unlock()
	if endWait {
		r.InterruptToSend()
	}
}

func (r *TurnInputRuntime) DrainSteers() []TurnInputEntry {
	return r.drainSteers(nil)
}

func (r *TurnInputRuntime) drainSteers(ctx context.Context) []TurnInputEntry {
	out := r.takeSteers(ctx)
	r.notifyDelivered(out)
	return out
}

// takeSteers removes the queued steers without reporting them as delivered.
func (r *TurnInputRuntime) takeSteers(ctx context.Context) []TurnInputEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.takeSteersLocked(ctx)
}

func (r *TurnInputRuntime) takeSteersLocked(ctx context.Context) []TurnInputEntry {
	if len(r.pending) == 0 || (ctx != nil && ctx.Err() != nil) {
		return nil
	}
	out := make([]TurnInputEntry, 0, len(r.pending))
	rest := make([]TurnInputEntry, 0, len(r.pending))
	for _, entry := range r.pending {
		if entry.Mode == TurnInputModeSteer {
			out = append(out, TurnInputEntry{
				Mode:      entry.Mode,
				Parts:     append([]llm.ContentPart(nil), entry.Parts...),
				Seq:       entry.Seq,
				Display:   entry.Display,
				SkillName: entry.SkillName,
				SkillPath: entry.SkillPath,
				Skills:    append([]SkillSelection(nil), entry.Skills...),
				Origin:    entry.Origin,
			})
			continue
		}
		rest = append(rest, entry)
	}
	r.pending = rest
	return out
}

func (r *TurnInputRuntime) notifyDelivered(delivered []TurnInputEntry) {
	if r == nil || len(delivered) == 0 {
		return
	}
	r.mu.Lock()
	notify := append([]func([]TurnInputEntry){}, r.onChange...)
	r.mu.Unlock()
	for _, hook := range notify {
		if hook != nil {
			hook(delivered)
		}
	}
}

// SteerDelivery is one in-flight handoff of queued steers to the model. The
// entries have left the runtime's pending list, but they are not reported as
// delivered until Commit — and until then the user can still take one back
// (see TurnInputRuntime.RetractSteer): the call carrying it is abandoned and
// the orchestration loop sends what is left without it.
//
// Delivery is not settled by the drain itself. The orchestration loop drains at
// a tool boundary, appends the entries to the session, and only then makes the
// model call that carries them; that call can still fail before the provider
// responds (429, 5xx, network) or be cancelled. Reporting the drain as delivery
// strands the message: the surface takes "delivered" to mean the model has it,
// so it drops the message from the queue preview and renders it into the
// transcript as a sent user message - and then nothing answers it and no turn
// boundary resubmits it. The first model-output event commits delivery; failure
// before that boundary rolls it back.
//
// Esc's "send it now" is the one exception, and it is the user's own act: a
// delivery carrying that intent is committed where the turn takes the entries
// (see CommitNow), because nobody has to ask the model whether the message was
// sent — the user already sent it.
//
// A delivery's state lives under its runtime's lock, so a steer is always in
// exactly one place — pending, or an unsettled delivery — and a retraction
// can never slip between the two.
type SteerDelivery struct {
	rt        *TurnInputRuntime
	entries   []TurnInputEntry
	settled   bool
	retracted bool   // the user took a steer back out before the call settled
	abort     func() // abandons the model call carrying the delivery
	// onCommit runs once the entries are reported delivered (see Commit), on
	// the goroutine that committed, before the call's output reaches the
	// surface: the Skill card of a skill-carrying steer goes here, so the
	// person's message is drawn ahead of the activation it caused. A delivery
	// that rolls back never runs it.
	//
	// Every way a delivery commits runs it — the call's first output, a
	// non-streaming success, an incomplete response that is nevertheless the
	// answer, the retry layer's completed part, and Esc's CommitNow — because
	// they all settle through Commit.
	onCommit func()
	// sendNow carries the user's Esc "send it now" intent into this handoff
	// (see TurnInputRuntime.InterruptToSend): those entries are reported as
	// delivered where the turn takes them, not at the next call's first
	// output.
	sendNow bool
}

// OnCommit registers what to publish once this delivery commits. Set before the
// call carrying the entries begins, so it is in place under the runtime's lock
// by the time Commit reads it.
func (d *SteerDelivery) OnCommit(fn func()) {
	if d == nil || fn == nil {
		return
	}
	d.rt.mu.Lock()
	d.onCommit = fn
	d.rt.mu.Unlock()
}

// BeginSteerDelivery takes the queued steers for a model call that is about to
// be made, without yet reporting them as delivered. It returns nil when nothing
// is queued or ctx is already cancelled, so callers can treat a nil delivery as
// "no steers to carry". Every non-nil delivery must be settled with exactly one
// effective Commit (the call began producing output or returned successfully) or
// Rollback (it failed before either boundary).
//
// The cancellation check is a shortcut, not the safety net: a cancellation that
// lands after the entries are taken is caught by the failing call's Rollback
// like any other failure. It matters because the window is wide in practice -
// esc cancels the run while tools are executing, those tools return their
// context errors, and the loop reaches the tool boundary before the next model
// call observes the cancellation - so skipping the take avoids churning the
// queue on a turn that is already over.
func (r *TurnInputRuntime) BeginSteerDelivery(ctx context.Context) *SteerDelivery {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entries := r.takeSteersLocked(ctx)
	if len(entries) == 0 {
		return nil
	}
	d := &SteerDelivery{rt: r, entries: entries, sendNow: r.sendNow}
	r.sendNow = false
	r.inflight = append(r.inflight, d)
	return d
}

// Entries returns the steers this delivery is still carrying: a copy, since a
// retraction can shrink the delivery while its call is in flight.
func (d *SteerDelivery) Entries() []TurnInputEntry {
	if d == nil {
		return nil
	}
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return append([]TurnInputEntry(nil), d.entries...)
}

// Commit reports the entries as delivered. It is called before the first model
// output event is forwarded, or after a successful non-streaming
// call. It returns true only for the transition that committed the delivery.
// A delivery a steer was retracted from cannot commit: the call carrying it is
// being abandoned whatever it returns, and the loop re-sends the rest.
func (d *SteerDelivery) Commit() bool {
	if d == nil {
		return false
	}
	r := d.rt
	r.mu.Lock()
	if d.settled || d.retracted {
		r.mu.Unlock()
		return false
	}
	d.settled = true
	r.forgetDeliveryLocked(d)
	entries := d.entries
	fn := d.onCommit
	r.mu.Unlock()
	r.notifyDelivered(entries)
	if fn != nil {
		fn()
	}
	return true
}

// CommitNow commits the delivery when the user pressed Esc to send these
// entries now (see TurnInputRuntime.InterruptToSend): the surface shows the
// message at the handoff instead of at the next call's first output, which is
// what makes Esc feel immediate. Entries the user merely queued keep the
// ordinary boundary — the first model output — so a call that fails before
// answering them can still put them back in the queue. Callers run it after
// the entries are in the turn's session: a cancellation in between must not
// leave the surface showing a message the conversation does not carry.
func (d *SteerDelivery) CommitNow() bool {
	if d == nil || !d.sendNow {
		return false
	}
	return d.Commit()
}

// Rollback returns the entries to the queue because the call that was to carry
// them failed before establishing delivery, or was abandoned because the user
// retracted one of them. No change hook fires: the surface was never told they
// left the queue, so its mirror still holds them and the turn boundary — or the
// loop's re-send — takes them from there. It returns true only when this call
// won the settlement, even when a retraction left nothing to restore.
//
// Steers are drained FIFO, so entries that came out first must go back in
// first for the next drain to hand the model the same order the user typed.
func (d *SteerDelivery) Rollback() bool {
	if d == nil {
		return false
	}
	r := d.rt
	r.mu.Lock()
	defer r.mu.Unlock()
	if d.settled {
		return false
	}
	d.settled = true
	r.forgetDeliveryLocked(d)
	if len(d.entries) > 0 {
		restored := make([]TurnInputEntry, 0, len(d.entries)+len(r.pending))
		restored = append(restored, d.entries...)
		restored = append(restored, r.pending...)
		r.pending = restored
	}
	return true
}

// Retracted reports whether the user took a steer back out of this delivery
// before it settled. The call that carried it must not count as delivering
// anything: whatever it produced was produced with the retracted message in
// view, so it is discarded.
func (d *SteerDelivery) Retracted() bool {
	if d == nil {
		return false
	}
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return d.retracted && !d.settled
}

// bindAbort registers how to abandon the model call carrying this delivery.
// A retraction that landed before the call began aborts it at once.
func (d *SteerDelivery) bindAbort(abort func()) {
	if d == nil || abort == nil {
		return
	}
	d.rt.mu.Lock()
	d.abort = abort
	now := d.retracted && !d.settled
	d.rt.mu.Unlock()
	if now {
		abort()
	}
}

func (r *TurnInputRuntime) forgetDeliveryLocked(d *SteerDelivery) {
	for i, in := range r.inflight {
		if in == d {
			r.inflight = append(r.inflight[:i], r.inflight[i+1:]...)
			return
		}
	}
}

// RetractSteer takes back the steer the conversation queue stamped with seq,
// so the model never answers it. A steer still pending just leaves the list.
// One already taken for a model call that has not begun answering is
// retracted from that delivery: the call is aborted, and the orchestration
// loop re-sends what the delivery still carries without it. It returns false
// only when the steer is out of reach — committed, so the model is answering
// it — or was never queued here.
func (r *TurnInputRuntime) RetractSteer(seq int) bool {
	if r == nil || seq <= 0 {
		return false
	}
	r.mu.Lock()
	for i, entry := range r.pending {
		if entry.Mode == TurnInputModeSteer && entry.Seq == seq {
			r.pending = append(r.pending[:i], r.pending[i+1:]...)
			r.forgetSendNowLocked()
			r.mu.Unlock()
			return true
		}
	}
	for _, d := range r.inflight {
		for i, entry := range d.entries {
			if entry.Seq != seq {
				continue
			}
			d.entries = append(d.entries[:i], d.entries[i+1:]...)
			d.retracted = true
			r.forgetSendNowLocked()
			abort := d.abort
			r.mu.Unlock()
			if abort != nil {
				abort()
			}
			return true
		}
	}
	r.mu.Unlock()
	return false
}

// forgetSendNowLocked drops an Esc's "send it now" once nothing it was meant
// to send is left: a steer queued later is the user's ordinary message, not
// the one they pressed Esc for, and must neither cut a tool short nor skip its
// own delivery boundary.
func (r *TurnInputRuntime) forgetSendNowLocked() {
	if !r.steerWaitingLocked() {
		r.sendNow = false
	}
}

// steerWaitingLocked reports whether a steer is still waiting to be read:
// queued, or carried by a call that has not begun answering it (Commit retires
// the delivery). Every delivery carries steers only: the take filters them.
func (r *TurnInputRuntime) steerWaitingLocked() bool {
	for _, entry := range r.pending {
		if entry.Mode == TurnInputModeSteer {
			return true
		}
	}
	for _, d := range r.inflight {
		if !d.settled && len(d.entries) > 0 {
			return true
		}
	}
	return false
}

// bindCallAbort registers how to abandon the model call about to be made. The
// orchestration loop binds it before every request and retires it with endCall
// once that request returned, so the handle always describes exactly one call.
func (r *TurnInputRuntime) bindCallAbort(abort func()) {
	if r == nil || abort == nil {
		return
	}
	r.mu.Lock()
	r.callAbort = abort
	r.mu.Unlock()
}

// endCall retires the abandon handle of the call that just returned: the next
// request binds its own, and between calls there is nothing to abandon.
func (r *TurnInputRuntime) endCall() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.callAbort = nil
	r.mu.Unlock()
}

// RetryWaitBegun reports that the model call in flight has entered a retry
// back-off sleep (llm.RetryWaitObserver). The wait is not work: a steer that
// is already queued when the wait begins ends it at once — the same interrupt
// to send Esc presses — so the message reaches the next request instead of
// waiting out a back-off that grows without a cap.
func (r *TurnInputRuntime) RetryWaitBegun() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.retryWait = true
	waiting := r.pendingSteerLocked()
	r.mu.Unlock()
	if waiting {
		r.InterruptToSend()
	}
}

// RetryWaitEnded retires the wait RetryWaitBegun reported.
func (r *TurnInputRuntime) RetryWaitEnded() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.retryWait = false
	r.mu.Unlock()
}

// pendingSteerLocked reports whether a steer is waiting in the runtime's own
// list, not yet taken for any call. A delivery in flight belongs to the call
// being retried and must not end its wait: ending it there would turn the
// back-off into a tight loop.
func (r *TurnInputRuntime) pendingSteerLocked() bool {
	for _, entry := range r.pending {
		if entry.Mode == TurnInputModeSteer {
			return true
		}
	}
	return false
}

// InterruptToSend is Esc's "interrupt and send immediately" for the
// conversation's own turn: when a steer is waiting — queued, or carried by a
// call that has not settled — the call in flight is abandoned so the loop asks
// again carrying it, every tool call still executing is interrupted so the
// steer does not wait for it to end, and the turn keeps running. It reports
// false when nothing is waiting, so the surface can keep Esc's other meaning
// for that state: stop the run. Nothing waiting is the whole of that rule — a
// call streaming, a tool executing and an approval gate all read false on an
// empty queue, and Esc then cancels exactly as it does without this method.
//
// A waiting steer with nothing in flight still reports true: the message goes
// out at the turn's next boundary, which is what the user asked for, and the
// surface must not fall back to cancelling around it.
func (r *TurnInputRuntime) InterruptToSend() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	waiting := r.steerWaitingLocked()
	if !waiting {
		r.mu.Unlock()
		return false
	}
	// The next delivery this turn takes carries the user's intent: Esc is the
	// send, so the loop reports those entries as delivered where the turn
	// takes them instead of waiting for the next call to open its mouth.
	r.sendNow = true
	aborts := make([]func(), 0, len(r.toolAborts)+1)
	if r.callAbort != nil {
		aborts = append(aborts, r.callAbort)
	}
	for _, abort := range r.toolAborts {
		aborts = append(aborts, abort)
	}
	r.mu.Unlock()
	// Outside the lock: abandoning a call runs the caller's teardown, which
	// must not hold the runtime between the take above and this abort.
	for _, abort := range aborts {
		abort()
	}
	return true
}

// interruptibleTools opens a scope the turn's tool calls execute under: Esc's
// "interrupt and send immediately" cancels it with errInterruptToSend, so a
// command still running stops there and the steer goes out now rather than
// when the command would have ended. The release retires the scope once its
// calls have settled; every scope opened must be released.
//
// A scope opened after Esc already asked to send — its steer still waiting —
// is cancelled at once: the call would only be preempted at its boundary, and
// it must not slip into the gap between the press and that boundary.
func (r *TurnInputRuntime) interruptibleTools(ctx context.Context) (context.Context, func()) {
	toolCtx, cancel := context.WithCancelCause(ctx)
	if r == nil {
		return toolCtx, func() { cancel(nil) }
	}
	abort := func() { cancel(errInterruptToSend) }
	r.mu.Lock()
	if r.toolAborts == nil {
		r.toolAborts = make(map[int]func())
	}
	r.toolSeq++
	id := r.toolSeq
	r.toolAborts[id] = abort
	now := r.sendNow && r.steerWaitingLocked()
	r.mu.Unlock()
	if now {
		abort()
	}
	return toolCtx, func() {
		r.mu.Lock()
		delete(r.toolAborts, id)
		r.mu.Unlock()
		cancel(nil)
	}
}

func (r *TurnInputRuntime) DrainAll() []TurnInputEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if len(r.pending) == 0 {
		r.mu.Unlock()
		return nil
	}
	out := make([]TurnInputEntry, 0, len(r.pending))
	for _, entry := range r.pending {
		out = append(out, TurnInputEntry{
			Mode:      entry.Mode,
			Parts:     append([]llm.ContentPart(nil), entry.Parts...),
			Seq:       entry.Seq,
			Display:   entry.Display,
			SkillName: entry.SkillName,
			SkillPath: entry.SkillPath,
			Skills:    append([]SkillSelection(nil), entry.Skills...),
			Origin:    entry.Origin,
		})
	}
	r.pending = nil
	notify := append([]func([]TurnInputEntry){}, r.onChange...)
	r.mu.Unlock()
	for _, hook := range notify {
		if hook != nil {
			hook(out)
		}
	}
	return out
}

func (r *TurnInputRuntime) SetChangeHook(fn func(delivered []TurnInputEntry)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if fn == nil {
		r.onChange = nil
	} else {
		r.onChange = []func([]TurnInputEntry){fn}
	}
	r.mu.Unlock()
}

// AddChangeHook registers an additional delivery observer.
func (r *TurnInputRuntime) AddChangeHook(fn func(delivered []TurnInputEntry)) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	r.onChange = append(r.onChange, fn)
	r.mu.Unlock()
}

func (r *TurnInputRuntime) Snapshot() []TurnInputEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	out := make([]TurnInputEntry, 0, len(r.pending))
	for _, entry := range r.pending {
		out = append(out, TurnInputEntry{
			Mode:      entry.Mode,
			Parts:     append([]llm.ContentPart(nil), entry.Parts...),
			Seq:       entry.Seq,
			Display:   entry.Display,
			SkillName: entry.SkillName,
			SkillPath: entry.SkillPath,
			Skills:    append([]SkillSelection(nil), entry.Skills...),
			Origin:    entry.Origin,
		})
	}
	return out
}

// SteerArrived is the arrival signal for TurnInputModeSteer entries. Pair a
// receive from it with HasSteers(): the channel only says "something arrived",
// while HasSteers says whether a steer is still waiting to be delivered.
func (r *TurnInputRuntime) SteerArrived() <-chan struct{} {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.steerArrived == nil {
		r.steerArrived = make(chan struct{}, 1)
	}
	return r.steerArrived
}

func (r *TurnInputRuntime) HasSteers() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range r.pending {
		if entry.Mode == TurnInputModeSteer {
			return true
		}
	}
	return false
}

func (r *TurnInputRuntime) HasFollowUps() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range r.pending {
		if entry.Mode == TurnInputModeFollowUp {
			return true
		}
	}
	return false
}

type turnInputRuntimeCtxKey struct{}

func WithTurnInputRuntime(ctx context.Context, rt *TurnInputRuntime) context.Context {
	if rt == nil {
		return ctx
	}
	return context.WithValue(ctx, turnInputRuntimeCtxKey{}, rt)
}

func TurnInputRuntimeFromContext(ctx context.Context) *TurnInputRuntime {
	if ctx == nil {
		return nil
	}
	rt, _ := ctx.Value(turnInputRuntimeCtxKey{}).(*TurnInputRuntime)
	return rt
}

// QueuePreview is the transport-neutral view of queued turn input.
type QueuePreview struct {
	Steers   []string
	Rejected []string
	FollowUp []string
	// Editable reports whether the queue holds at least one message the person
	// wrote. Those are the only entries the recall key can hand back: everything
	// else here was written by another agent on their behalf.
	Editable bool
}

// Visible reports whether the preview contains queued input.
func (p QueuePreview) Visible() bool {
	return len(p.Steers) > 0 || len(p.Rejected) > 0 || len(p.FollowUp) > 0
}

// InputQueue is the queue semantics one conversation's user input follows:
// what steers the active turn, what was refused and waits as a rejected
// steer, what waits as an ordinary follow-up, and what comes back when a
// turn ends. The TUI's behavior is the spec (plan 004): one shared enqueue
// clock orders every message across the three lanes, recall picks the newest
// by that clock, and the boundary a turn ended on decides what is sent next
// versus restored to the composer. Surfaces render the preview and merge
// their own Payload; they never pick among queued messages themselves.
//
// The queue belongs to the conversation; the steer runtime belongs to the
// turn. Attach connects this turn's runtime at the turn's start and Detach
// retires it at the turn's end, so input queued for one turn can never be
// delivered into the next: the next turn attaches a fresh runtime, and a
// steer that arrives while no runtime is attached is refused into the
// rejected lane.
type InputQueue struct {
	mu        sync.Mutex
	rt        *TurnInputRuntime
	steers    []Input // undelivered steers in enqueue order; mirrors the attached runtime while one is attached
	rejected  []Input // steers the run refused or that outlived their turn
	followUp  []Input // ordinary follow-ups
	delivered []Input // steers the model received, waiting for the surface to render them
	seq       int
	hook      func()
	// closed marks a conversation that takes no input at all: a batch task
	// runs unattended and nobody may join it, as a steer or as a follow-up. A
	// closed queue keeps no rejected lane, because a batch turn has no "later"
	// to deliver into.
	closed bool
}

// NewInputQueue creates an empty, detached conversation queue.
func NewInputQueue() *InputQueue {
	return &InputQueue{}
}

// Close shuts the conversation to input for good. A batch task's turn runs
// unattended: nobody may steer it mid-flight and nobody may queue a message
// behind it, so both lanes refuse from here on. Closing is idempotent and
// wakes whoever watches the queue, so a surface showing "you can join this
// run" learns it cannot.
func (q *InputQueue) Close() {
	if q == nil {
		return
	}
	q.mu.Lock()
	already := q.closed
	q.closed = true
	hook := q.hook
	q.mu.Unlock()
	if !already && hook != nil {
		hook()
	}
}

// Closed reports whether the conversation refuses all input.
func (q *InputQueue) Closed() bool {
	if q == nil {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.closed
}

// Attach connects the queue to this turn's steer runtime: steers enqueued
// while it is attached reach the model at that turn's tool boundaries.
// Attach also retires a runtime still connected by a turn that ended without
// Detach, the same way Detach does.
func (q *InputQueue) Attach(rt *TurnInputRuntime) {
	if q == nil || rt == nil {
		return
	}
	q.mu.Lock()
	q.rt = rt
	hook := q.hook
	q.mu.Unlock()
	rt.AddChangeHook(q.steersDelivered)
	if hook != nil {
		hook()
	}
}

// Detach retires the attached turn's runtime. Undelivered steers stay in the
// queue — the turn's boundary decides what follows them — but without a
// runtime they can no longer reach any model: the next turn attaches a fresh
// runtime, so a steer queued for the ended turn is never delivered into the
// next one.
func (q *InputQueue) Detach() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.rt = nil
	hook := q.hook
	q.mu.Unlock()
	if hook != nil {
		hook()
	}
}

// steersDelivered reconciles the steer lane with what the attached runtime
// just handed to the model, moving those steers onto the delivered list so
// the surface can render them as the messages they are, whole (Payload
// included).
func (q *InputQueue) steersDelivered(entries []TurnInputEntry) {
	if q == nil || len(entries) == 0 {
		return
	}
	q.mu.Lock()
	var delivered []Input
	for _, entry := range entries {
		if entry.Mode != TurnInputModeSteer {
			continue
		}
		for i, in := range q.steers {
			if in.Seq != entry.Seq {
				continue
			}
			q.steers = append(q.steers[:i], q.steers[i+1:]...)
			delivered = append(delivered, in)
			break
		}
	}
	q.delivered = append(q.delivered, delivered...)
	hook := q.hook
	q.mu.Unlock()
	if len(delivered) > 0 && hook != nil {
		hook()
	}
}

// TakeDelivered hands the surface the steers the model has received, in
// delivery order, so it can render them into the transcript instead of
// letting them silently leave the queue preview.
func (q *InputQueue) TakeDelivered() []Input {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	out := q.delivered
	q.delivered = nil
	q.mu.Unlock()
	return out
}

// Runtime returns the steer runtime attached to the current turn, or nil
// between turns.
func (q *InputQueue) Runtime() *TurnInputRuntime {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rt
}

// SetChangeHook runs after the queue changes: a steer enqueued, refused,
// recalled or delivered, a follow-up queued, or a boundary consuming
// entries. Adapters use it to republish the queue preview.
func (q *InputQueue) SetChangeHook(hook func()) {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.hook = hook
	q.mu.Unlock()
}

// Steer queues a message to reach the model at the attached turn's next tool
// boundary. Any message with parts steers — what it attaches travels in
// Payload, so it can still be handed back whole; the old refusal of attached
// messages existed only because a steer could not carry them back, and the
// TUI (the spec) has always steered them. A queue with no attached runtime
// has no turn to deliver into: the message is kept as a rejected steer
// rather than waiting for a turn it was never queued for.
func (q *InputQueue) Steer(in Input) bool {
	return q.steer(in, true)
}

// SteerFromAgent delivers a message one of this conversation's own agents sent
// it — a subagent writing to the primary agent that dispatched it. It is Steer
// with one difference: a closed conversation still takes the message, because
// closing a conversation refuses people, not its own agents. A batch task runs
// unattended and nobody may join it, yet the agent working the task talks to
// the subagents it dispatched and hears them back; both sides go through here.
func (q *InputQueue) SteerFromAgent(in Input) bool {
	return q.steer(in, false)
}

// SteerIfAttached queues in as a steer only when this conversation's turn has
// a runtime attached right now (plan 518). True means the model will receive
// it at that turn's next tool boundary; false means nothing was queued at all
// — no rejected steer, no composer text — so a work signal that finds no turn
// to join falls back to the caller's own route instead of leaving an entry
// behind. The check and the enqueue happen under the queue's one lock, so a
// steer can never slip into the window between a turn's Detach and its end.
func (q *InputQueue) SteerIfAttached(in Input) bool {
	if q == nil {
		return false
	}
	in, ok := sanitizeSteerInput(in)
	if !ok {
		return false
	}
	q.mu.Lock()
	if q.closed || q.rt == nil {
		q.mu.Unlock()
		return false
	}
	q.seq++
	in.Seq = q.seq
	parts := steerParts(in)
	q.steers = append(q.steers, in)
	q.rt.enqueueEntry(TurnInputEntry{
		Mode: TurnInputModeSteer, Parts: parts, Seq: in.Seq, Display: strings.TrimSpace(in.Display),
		SkillName: strings.TrimSpace(in.SkillName), SkillPath: strings.TrimSpace(in.SkillPath),
		Skills: append([]SkillSelection(nil), in.Skills...),
		Origin: strings.TrimSpace(in.Origin),
	})
	hook := q.hook
	q.mu.Unlock()
	if hook != nil {
		hook()
	}
	return true
}

// sanitizeSteerInput prepares in the way every steer lane stores it; false
// when there is nothing to deliver.
func sanitizeSteerInput(in Input) (Input, bool) {
	in = cloneInput(in)
	in.Text = queuedInputText(in)
	if in.Text == "" {
		in.Text = strings.Join(strings.Fields(llm.TextWithoutImageSourceNotes(in.Parts)), " ")
	}
	in.Attachments = cleanAttachments(in.Attachments)
	in.MentionImages = cleanAttachments(in.MentionImages)
	if in.Text == "" && len(in.Parts) == 0 && len(in.Attachments) == 0 && len(in.MentionImages) == 0 {
		return in, false
	}
	return in, true
}

// steer is Steer and SteerFromAgent: the sanitizing and the enqueue, with
// respectClosed deciding whose message the closed gate refuses.
func (q *InputQueue) steer(in Input, respectClosed bool) bool {
	if q == nil {
		return false
	}
	in, ok := sanitizeSteerInput(in)
	if !ok {
		return false
	}
	q.mu.Lock()
	if q.closed && respectClosed {
		// A closed conversation takes nothing, and keeps nothing either: a
		// batch task has no later turn this message could be handed to.
		q.mu.Unlock()
		return false
	}
	q.seq++
	in.Seq = q.seq
	if q.rt == nil {
		in.Rejected = true
		q.rejected = append(q.rejected, in)
		hook := q.hook
		q.mu.Unlock()
		if hook != nil {
			hook()
		}
		return false
	}
	parts := steerParts(in)
	q.steers = append(q.steers, in)
	q.rt.enqueueEntry(TurnInputEntry{
		Mode: TurnInputModeSteer, Parts: parts, Seq: in.Seq, Display: strings.TrimSpace(in.Display),
		SkillName: strings.TrimSpace(in.SkillName), SkillPath: strings.TrimSpace(in.SkillPath),
		Skills: append([]SkillSelection(nil), in.Skills...),
		Origin: strings.TrimSpace(in.Origin),
	})
	hook := q.hook
	q.mu.Unlock()
	if hook != nil {
		hook()
	}
	return true
}

// steerParts is what a steer sends the model: its parts as given, with the
// image-only sentence in front when the person attached pictures and typed
// nothing (the queue's own text is the chip the popover shows).
func steerParts(in Input) []llm.ContentPart {
	parts := append([]llm.ContentPart(nil), in.Parts...)
	if len(parts) == 0 {
		return []llm.ContentPart{llm.Text(in.Text)}
	}
	if llm.CarriesOnlyImages(parts) {
		return append([]llm.ContentPart{llm.Text(llm.ImageOnlyUserText)}, parts...)
	}
	return parts
}

// FollowUp queues an input for after the current turn. An input marked
// Rejected is a steer the active run refused — an earlier failed delivery —
// and is kept in its own lane so the boundary sends it first.
func (q *InputQueue) FollowUp(in Input) bool {
	if q == nil {
		return false
	}
	in = cloneInput(in)
	in.Text = queuedInputText(in)
	in.Attachments = cleanAttachments(in.Attachments)
	in.MentionImages = cleanAttachments(in.MentionImages)
	if in.Text == "" && len(in.Attachments) == 0 && len(in.MentionImages) == 0 && len(in.Parts) == 0 {
		return false
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.seq++
	in.Seq = q.seq
	if in.Rejected {
		q.rejected = append(q.rejected, in)
	} else {
		q.followUp = append(q.followUp, in)
	}
	hook := q.hook
	q.mu.Unlock()
	if hook != nil {
		hook()
	}
	return true
}

type queueLane int

const (
	laneSteer queueLane = iota
	laneRejected
	laneFollowUp
)

// newestLocked returns the lane and index of the highest-sequence message the
// person wrote. Each lane is append-only in sequence order, so only its tail has
// to be considered — unless the newest entry there was written by another agent,
// which the recall key cannot hand back; then the walk continues to the newest
// entry that person did write.
func (q *InputQueue) newestLocked(skipSteers bool) (queueLane, int) {
	best := queueLane(-1)
	bestIdx, bestSeq := -1, 0
	consider := func(lane queueLane, idx, seq int) {
		if best < 0 || seq > bestSeq {
			best, bestIdx, bestSeq = lane, idx, seq
		}
	}
	considerLane := func(lane queueLane, entries []Input) {
		for i := len(entries) - 1; i >= 0; i-- {
			if state.IsPeerOrigin(entries[i].Origin) {
				continue
			}
			consider(lane, i, entries[i].Seq)
			return
		}
	}
	if !skipSteers {
		considerLane(laneSteer, q.steers)
	}
	considerLane(laneRejected, q.rejected)
	considerLane(laneFollowUp, q.followUp)
	return best, bestIdx
}

// Recall pulls the most recently queued message back out for editing.
// "Most recently queued" is decided by the shared enqueue clock, not by lane
// precedence: the lanes are separate FIFOs, so picking one of them first
// would recall an older message whenever the newest happened to land in
// another lane. While a runtime is attached a steer also lives there, so it is
// retracted from it first — from the pending list, or from the model call that
// is carrying it but has not begun answering, which is then abandoned and
// re-sent without it. A steer shows in the queue until that call commits, and
// it stays recallable for exactly as long. A retraction fails only once the
// model is answering the steer — and since the runtime delivers FIFO, every
// older steer is being answered too — so the whole steer lane is skipped
// rather than handing back an editable copy of a message that is being
// answered. A detached runtime leaves the steer only in the queue — delivery
// settles inside the run loop before the run can end, so it was never
// delivered — and the steer can be recalled directly.
func (q *InputQueue) Recall() (Input, bool) {
	if q == nil {
		return Input{}, false
	}
	q.mu.Lock()
	skipSteers := false
	for {
		lane, idx := q.newestLocked(skipSteers)
		if lane < 0 {
			q.mu.Unlock()
			return Input{}, false
		}
		var laneEntries *[]Input
		switch lane {
		case laneSteer:
			// While a runtime is attached the steer also lives there — pending,
			// or carried by a model call that has not begun answering — and must
			// be retracted from it too. When the runtime is detached, the steer
			// never left the queue (delivery settles inside the run loop before
			// the run can end, and Detach runs after that), so it can be recalled
			// directly.
			if q.rt != nil && !q.rt.RetractSteer(q.steers[idx].Seq) {
				skipSteers = true
				continue
			}
			laneEntries = &q.steers
		case laneRejected:
			laneEntries = &q.rejected
		default:
			laneEntries = &q.followUp
		}
		in := (*laneEntries)[idx]
		*laneEntries = append((*laneEntries)[:idx], (*laneEntries)[idx+1:]...)
		hook := q.hook
		q.mu.Unlock()
		if hook != nil {
			hook()
		}
		return in, true
	}
}

// Boundary is how one turn of a conversation ended, as far as its queue is
// concerned.
type Boundary int

const (
	// BoundaryCompleted means the turn ran to its end.
	BoundaryCompleted Boundary = iota
	// BoundaryInterruptToSend is an interrupt issued precisely to flush the
	// steers queued behind it: they are sent now, as one fresh turn.
	BoundaryInterruptToSend
	// BoundaryInterrupted is any other interruption or cancellation.
	BoundaryInterrupted
)

// Next decides what follows a turn that ended at b. Send is the input to run
// as the next turn, listed in engine order for the surface to merge into one
// message; Restore is every entry that goes back to the composer instead, in
// the order they were written. At most one of the two is non-empty.
func (q *InputQueue) Next(b Boundary) (send, restore []Input) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	changed := false
	switch b {
	case BoundaryCompleted:
		// Rejected steers are an earlier failed delivery, so they go first;
		// then the steers the ended turn never delivered; then the first
		// queued follow-up. The caller returns at the next boundary until
		// both are empty, which is what drains the queue one turn at a time.
		if len(q.rejected) > 0 {
			send, q.rejected, changed = q.rejected, nil, true
			break
		}
		if len(q.steers) > 0 {
			q.consumeSteersLocked()
			send, q.steers, changed = q.steers, nil, true
			break
		}
		if len(q.followUp) > 0 {
			send = q.followUp[:1]
			q.followUp = q.followUp[1:]
			changed = true
		}
	case BoundaryInterruptToSend:
		if len(q.steers) > 0 {
			q.consumeSteersLocked()
			send, q.steers, changed = q.steers, nil, true
		}
	case BoundaryInterrupted:
		// Everything goes back to the composer; the surface appends its own
		// live draft after these, in write order.
		restore = append(restore, q.rejected...)
		restore = append(restore, q.steers...)
		q.consumeSteersLocked()
		restore = append(restore, q.followUp...)
		q.rejected, q.steers, q.followUp = nil, nil, nil
		changed = len(restore) > 0
	}
	hook := q.hook
	q.mu.Unlock()
	if changed && hook != nil {
		hook()
	}
	return send, restore
}

// consumeSteersLocked removes the undelivered steers from the attached
// runtime without reporting them as delivered: a boundary is consuming them,
// so they must not also reach the model through the runtime they were queued
// for.
func (q *InputQueue) consumeSteersLocked() {
	if q.rt != nil {
		q.rt.takeSteers(context.Background())
	}
}

// Discard empties every lane and returns how many messages were dropped.
// Steers are retracted from the attached runtime first — pending, or carried
// by a model call that has not begun answering, which is then abandoned and
// re-sent without them: clearing only the queue would leave the runtime free
// to hand them to the model, with nothing left to render them into the
// transcript. A steer the model is already answering cannot be retracted and
// is not counted — the model has it, so it is not lost. With no runtime
// attached the steers never left the queue, so every one of them is dropped.
func (q *InputQueue) Discard() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	dropped := 0
	for _, in := range q.steers {
		if q.rt == nil || q.rt.RetractSteer(in.Seq) {
			dropped++
		}
	}
	dropped += len(q.rejected) + len(q.followUp)
	q.steers, q.rejected, q.followUp, q.delivered = nil, nil, nil, nil
	hook := q.hook
	q.mu.Unlock()
	if hook != nil {
		hook()
	}
	return dropped
}

// TakeAll removes every queued entry and returns them ordered by the shared
// enqueue clock — the order the user wrote them. Steers are retracted from
// the attached runtime first, so nothing that left the queue can still reach
// the model. The withdrawal path merges them with the withdrawn message and
// the live draft into one editable composer payload.
func (q *InputQueue) TakeAll() []Input {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	q.consumeSteersLocked()
	all := make([]Input, 0, len(q.steers)+len(q.rejected)+len(q.followUp))
	all = append(all, q.steers...)
	all = append(all, q.rejected...)
	all = append(all, q.followUp...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	q.steers, q.rejected, q.followUp, q.delivered = nil, nil, nil, nil
	hook := q.hook
	q.mu.Unlock()
	if len(all) > 0 && hook != nil {
		hook()
	}
	return all
}

// Preview returns a snapshot of queued input. Each entry's text is its
// surface's preview form: the TUI sets Text to its composer display text
// (keeping "[Image #1]"-style placeholders); the model-facing content is in
// Parts.
func (q *InputQueue) Preview() QueuePreview {
	if q == nil {
		return QueuePreview{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.previewLocked()
}

func (q *InputQueue) previewLocked() QueuePreview {
	out := QueuePreview{Steers: []string{}, Rejected: []string{}, FollowUp: []string{}}
	for _, in := range q.steers {
		if text := previewInput(in); text != "" {
			out.Steers = append(out.Steers, text)
			out.Editable = out.Editable || !state.IsPeerOrigin(in.Origin)
		}
	}
	for _, in := range q.rejected {
		if text := previewInput(in); text != "" {
			out.Rejected = append(out.Rejected, text)
			out.Editable = out.Editable || !state.IsPeerOrigin(in.Origin)
		}
	}
	for _, in := range q.followUp {
		if text := previewInput(in); text != "" {
			out.FollowUp = append(out.FollowUp, text)
			out.Editable = out.Editable || !state.IsPeerOrigin(in.Origin)
		}
	}
	return out
}

func cleanInputText(in Input) string { return strings.Join(strings.Fields(in.Text), " ") }

// queuedInputText is the text copy the queue keeps for display and for the
// parts-less fallback: human terminal input collapses to one line, while a
// peer letter is another agent's Markdown and keeps its newlines — the model
// reads Parts verbatim, and the letter card / a parked peer turn read this
// copy (the subagent view's publishInputDelivered reads the same source).
func queuedInputText(in Input) string {
	if state.IsPeerOrigin(in.Origin) {
		if t := strings.TrimSpace(in.Text); t != "" {
			return t
		}
		return strings.TrimSpace(llm.TextWithoutImageSourceNotes(in.Parts))
	}
	return cleanInputText(in)
}

func cleanAttachments(in []string) []string {
	out := make([]string, 0, len(in))
	for _, item := range in {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func previewInput(in Input) string {
	if in.Text != "" {
		return in.Text
	}
	switch attached := len(in.Attachments) + len(in.MentionImages); attached {
	case 1:
		return "1 attachment"
	case 0:
		return ""
	default:
		return strconv.Itoa(attached) + " attachments"
	}
}

func cloneInput(in Input) Input {
	in.Parts = append([]llm.ContentPart(nil), in.Parts...)
	in.Attachments = append([]string(nil), in.Attachments...)
	in.MentionImages = append([]string(nil), in.MentionImages...)
	in.Skills = append([]SkillSelection(nil), in.Skills...)
	return in
}
