// The process-exit dispatcher (plan 518): the one reliable route a background
// process's natural exit takes to the conversation that started it.
//
// The exit watcher in pkg/tool hands over metadata only; this file keeps it
// per conversation in FIFO order, claims the one delivery against the process
// registry that started it (kill, teardown and a wait that reported exited:true
// win before the claim; a claimed delivery is the only notification), steers a
// running subagent or the conversation's own turn atomically, or wakes the
// conversation as a turn of its own, retrying a busy or unavailable
// conversation with a bounded backoff until the dispatcher closes.
package process

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const (
	// processExitTailBytes and processExitTailLines bound the log excerpt an
	// exit note carries: at most 64 KiB read by seek from the end and at most
	// 40 lines of that window (tool.ReadProcessLogTail).
	processExitTailBytes = 64 * 1024
	processExitTailLines = 40
	// processExitAttemptTimeout bounds one delivery attempt — the busy check
	// and the wake each get a context that ends, so a slow store cannot pin a
	// worker.
	processExitAttemptTimeout = 15 * time.Second
	// processExitBackoffMin and processExitBackoffMax bound the wait between
	// attempts while a conversation is busy or its runner is not built yet:
	// short at first (a finishing run ends in moments), capped so a long turn
	// is polled cheaply.
	processExitBackoffMin = 100 * time.Millisecond
	processExitBackoffMax = 5 * time.Second
	// processExitCloseWait bounds how long Environment.Close waits for the
	// dispatcher's workers after cancelling them.
	processExitCloseWait = 5 * time.Second
	// processExitDeliveryIDPrefix names one exit note's delivery: the delivery
	// id is process-exit:<process id>, fixed so a retry keeps one identity.
	processExitDeliveryIDPrefix = "process-exit:"
)

// The model-facing note's fixed shape. The same literals are used to build the
// note and to read it back (ProcessExitNoteDisplay), so the writer and the one
// human reader cannot drift apart.
const (
	processExitNoteWrapperOpen  = "<system-reminder>"
	processExitNoteWrapperClose = "</system-reminder>"
	processExitNoteInstruction  = "Continue the task this process was doing: read the log if you need more output, then take the next step."
	processExitEmptyOutput      = "(no output)"
)

// processExitDeliveryID is the fixed delivery id of one process's exit note:
// retrying the same note keeps the same id.
func processExitDeliveryID(id int) string {
	return fmt.Sprintf("%s%d", processExitDeliveryIDPrefix, id)
}

// processExitOneLine flattens a command onto the note's one header line so
// every field line parses unambiguously.
func processExitOneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.Join(strings.Fields(s), " ")
}

// ProcessExitNoteText builds the model-facing note for one exit: what ran, how
// it ended, the bounded log tail, where the whole log is, and what to do next.
func ProcessExitNoteText(info tool.ProcessExitInfo) string {
	tail := tool.ReadProcessLogTail(info.LogPath, processExitTailBytes, processExitTailLines)
	if strings.TrimSpace(tail) == "" {
		tail = processExitEmptyOutput
	}
	var sb strings.Builder
	sb.WriteString(processExitNoteWrapperOpen)
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "Background process %d exited: %s\n", info.ID, processExitOneLine(info.Command))
	fmt.Fprintf(&sb, "exit_code: %d\n", info.ExitCode)
	fmt.Fprintf(&sb, "exit_signal: %d\n", info.ExitSignal)
	fmt.Fprintf(&sb, "log: %s\n", strings.TrimSpace(info.LogPath))
	sb.WriteString("recent_output:\n")
	sb.WriteString(tail)
	sb.WriteString("\n\n")
	sb.WriteString(processExitNoteInstruction)
	sb.WriteString("\n")
	sb.WriteString(processExitNoteWrapperClose)
	return sb.String()
}

// ProcessExitNote is a process exit note read for a person: the body a card
// shows, whether the exit failed, and the raw exit code and signal.
type ProcessExitNote struct {
	Body       string
	Failed     bool
	ExitCode   int
	ExitSignal int
}

// ProcessExitNoteDisplay is the one human reading of a process exit note
// (plan 518): the card body, whether the exit failed, and the exit code and
// signal. Every surface reads the note through it — no surface parses the
// model-facing wrapper itself. ok is false for content in any other shape.
func ProcessExitNoteDisplay(content string) (ProcessExitNote, bool) {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, processExitNoteWrapperOpen) || !strings.HasSuffix(trimmed, processExitNoteWrapperClose) {
		return ProcessExitNote{}, false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, processExitNoteWrapperOpen), processExitNoteWrapperClose))
	if !strings.HasSuffix(inner, processExitNoteInstruction) {
		return ProcessExitNote{}, false
	}
	inner = strings.TrimRight(strings.TrimSuffix(inner, processExitNoteInstruction), "\n")
	lines := strings.Split(inner, "\n")
	if len(lines) < 5 {
		return ProcessExitNote{}, false
	}
	const (
		headPrefix = "Background process "
		headSep    = " exited: "
	)
	head := lines[0]
	sepAt := strings.Index(head, headSep)
	if !strings.HasPrefix(head, headPrefix) || sepAt < 0 {
		return ProcessExitNote{}, false
	}
	command := strings.TrimSpace(head[sepAt+len(headSep):])
	if !strings.HasPrefix(lines[1], "exit_code: ") ||
		!strings.HasPrefix(lines[2], "exit_signal: ") ||
		!strings.HasPrefix(lines[3], "log: ") ||
		strings.TrimSpace(lines[4]) != "recent_output:" {
		return ProcessExitNote{}, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(lines[1], "exit_code: ")))
	if err != nil {
		return ProcessExitNote{}, false
	}
	signal, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(lines[2], "exit_signal: ")))
	if err != nil {
		return ProcessExitNote{}, false
	}
	logPath := strings.TrimSpace(strings.TrimPrefix(lines[3], "log: "))
	tail := strings.Join(lines[5:], "\n")
	if strings.TrimSpace(tail) == processExitEmptyOutput {
		tail = ""
	}
	var body strings.Builder
	if command != "" {
		fmt.Fprintf(&body, "`%s`\n", command)
	}
	body.WriteString(tool.ExplainProcessExitCode(code, signal))
	if strings.TrimSpace(tail) != "" {
		body.WriteString("\n\n")
		body.WriteString(tail)
	}
	if logPath != "" {
		body.WriteString("\n\nlog: ")
		body.WriteString(logPath)
	}
	return ProcessExitNote{
		Body:       body.String(),
		Failed:     code != 0 || signal != 0,
		ExitCode:   code,
		ExitSignal: signal,
	}, true
}

// processExitPrompt is the PeerPrompt one exit note travels as: the note's
// text, the process origin, and the fixed delivery id. The note is work the
// conversation is owed — it started the process and is waiting for the result —
// so it carries BackgroundWork: a surface showing another conversation runs the
// turn off screen instead of dropping the note (plan 522 B1).
func processExitPrompt(info tool.ProcessExitInfo, sessionID string) PeerPrompt {
	return PeerPrompt{
		SessionID:      sessionID,
		Text:           ProcessExitNoteText(info),
		Origin:         state.MessageOriginProcess,
		MsgID:          processExitDeliveryID(info.ID),
		BackgroundWork: true,
	}
}

// processExitDispatcher keeps background-process exit notes per conversation
// (FIFO, one worker per conversation, different conversations in parallel)
// until each is delivered.
type processExitDispatcher struct {
	env *Environment

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	closed  bool
	known   map[int]bool
	queues  map[string][]tool.ProcessExitInfo
	workers map[string]bool
	// kickCh is closed and replaced by Kick so every waiting worker wakes at
	// once (StartPeers kicks the notes queued before the table existed).
	kickCh chan struct{}
	// onAttempt, when set (tests), observes each attempt's outcome before the
	// worker acts on it.
	onAttempt func(sessionID string, info tool.ProcessExitInfo, delivered, retry bool)

	wg sync.WaitGroup
}

func newProcessExitDispatcher(env *Environment) *processExitDispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &processExitDispatcher{
		env:     env,
		ctx:     ctx,
		cancel:  cancel,
		known:   map[int]bool{},
		queues:  map[string][]tool.ProcessExitInfo{},
		workers: map[string]bool{},
		kickCh:  make(chan struct{}),
	}
}

// processExits is this environment's exit dispatcher, built on first use. Nil
// once the environment closed: an exit arriving during shutdown is dropped
// rather than delivered into torn-down stores.
func (env *Environment) processExits() *processExitDispatcher {
	if env == nil {
		return nil
	}
	env.exitsMu.Lock()
	defer env.exitsMu.Unlock()
	if env.exitsClosed {
		return nil
	}
	if env.exits == nil {
		env.exits = newProcessExitDispatcher(env)
	}
	return env.exits
}

// closeProcessExits stops the exit dispatcher before the tables it delivers
// through go away: cancel its waits and give its workers a bounded moment to
// return.
func (env *Environment) closeProcessExits() {
	if env == nil {
		return
	}
	env.exitsMu.Lock()
	env.exitsClosed = true
	d := env.exits
	env.exitsMu.Unlock()
	if d != nil {
		d.Close()
	}
}

// KickProcessExits wakes the exit dispatcher's waiting workers so notes queued
// before a delivery table existed are retried now.
func (env *Environment) KickProcessExits() {
	if env == nil {
		return
	}
	env.exitsMu.Lock()
	d := env.exits
	env.exitsMu.Unlock()
	if d != nil {
		d.Kick()
	}
}

// exitInbox is the in-process delivery table, read under the same lock
// StartPeers writes it with.
func (env *Environment) exitInbox() *peerInbox {
	if env == nil {
		return nil
	}
	env.reloadMu.Lock()
	defer env.reloadMu.Unlock()
	return env.peerDelivery
}

// Enqueue records a process exit for delivery to its conversation. It only
// keeps metadata and wakes the conversation's worker: no log read, no store
// access and no model call happens on the exit watcher's goroutine.
func (d *processExitDispatcher) Enqueue(info tool.ProcessExitInfo) {
	if d == nil {
		return
	}
	sessionID := strings.TrimSpace(info.SessionID)
	if info.ID <= 0 || sessionID == "" {
		slog.Debug("process exit note has no conversation; ignored", "id", info.ID)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.known[info.ID] {
		// The same process exits once: a duplicate enqueue must not queue a
		// second card or user row.
		return
	}
	d.known[info.ID] = true
	d.queues[sessionID] = append(d.queues[sessionID], info)
	if !d.workers[sessionID] {
		d.workers[sessionID] = true
		d.wg.Add(1)
		go d.work(sessionID)
	}
}

// Kick wakes every waiting worker.
func (d *processExitDispatcher) Kick() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.closed {
		close(d.kickCh)
		d.kickCh = make(chan struct{})
	}
	d.mu.Unlock()
}

// Close cancels every wait and stops the workers. It is idempotent.
func (d *processExitDispatcher) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	d.cancel()
	d.mu.Unlock()
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(processExitCloseWait):
		slog.Warn("process exit dispatcher did not stop in time", "wait", processExitCloseWait)
	}
}

// work is one conversation's worker: it delivers the head of the queue and
// only moves past it once the head was delivered or is dead (suppressed or
// already delivered), retrying a busy or unavailable conversation with a
// bounded backoff.
func (d *processExitDispatcher) work(sessionID string) {
	defer d.wg.Done()
	backoff := processExitBackoffMin
	for {
		info, ok := d.head(sessionID)
		if !ok {
			d.mu.Lock()
			if len(d.queues[sessionID]) > 0 && !d.closed {
				d.mu.Unlock()
				continue
			}
			delete(d.queues, sessionID)
			d.workers[sessionID] = false
			d.mu.Unlock()
			return
		}
		delivered, retry := d.attempt(sessionID, info)
		if d.onAttempt != nil {
			d.onAttempt(sessionID, info, delivered, retry)
		}
		if delivered || !retry {
			d.pop(sessionID, info.ID)
			backoff = processExitBackoffMin
			continue
		}
		if !d.wait(backoff) {
			return
		}
		backoff *= 2
		if backoff > processExitBackoffMax {
			backoff = processExitBackoffMax
		}
	}
}

func (d *processExitDispatcher) head(sessionID string) (tool.ProcessExitInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.queues[sessionID]
	if len(q) == 0 {
		return tool.ProcessExitInfo{}, false
	}
	return q[0], true
}

func (d *processExitDispatcher) pop(sessionID string, id int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.queues[sessionID]
	if len(q) == 0 || q[0].ID != id {
		return
	}
	q = q[1:]
	if len(q) == 0 {
		delete(d.queues, sessionID)
	} else {
		d.queues[sessionID] = q
	}
}

// wait sleeps for delay, or returns early when the dispatcher is kicked;
// false means it is closing and the worker must stop.
func (d *processExitDispatcher) wait(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	d.mu.Lock()
	kick := d.kickCh
	d.mu.Unlock()
	select {
	case <-d.ctx.Done():
		return false
	case <-kick:
		return true
	case <-timer.C:
		return true
	}
}

// attempt tries once to hand info's note to sessionID. delivered means a
// conversation accepted it; retry means the failure can clear (the run is
// finishing, the conversation is busy, its runner is not built yet, the wake
// is unavailable for now) so the head stays queued; neither means the note is
// dead — suppressed by kill/teardown/wait-exited, already delivered, or
// unknown to the process state that would claim it.
func (d *processExitDispatcher) attempt(sessionID string, info tool.ProcessExitInfo) (delivered, retry bool) {
	env := d.env
	if env == nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(d.ctx, processExitAttemptTimeout)
	defer cancel()
	runner, ok := env.BoundRunnerForSession(ctx, sessionID)
	if !ok || runner == nil {
		// The conversation's runner is not built yet: keep the note, the
		// first turn after the exit will build it.
		return false, true
	}
	st := runner.Tools()
	if st == nil {
		return false, true
	}
	if !st.ClaimProcessExitDelivery(info.ID) {
		// Suppressed (kill, teardown, a wait that reported exited:true),
		// already delivered, or unknown to this state: nothing to deliver.
		return false, false
	}
	defer func() {
		st.FinishProcessExitDelivery(info.ID, delivered)
	}()
	prompt := processExitPrompt(info, sessionID)
	// A process a subagent started goes to that subagent when it can take a
	// steer atomically; a finished, unknown or detached subagent falls back to
	// the conversation with nothing left behind in its queue.
	if key := strings.TrimSpace(info.AgentKey); key != "" {
		if run.TrySteerLiveSubagent(runner, sessionID, key, peerInput(prompt)) {
			delivered = true
			return true, false
		}
	}
	inbox := env.exitInbox()
	if inbox == nil {
		// StartPeers has not wired the delivery table yet (or tore it down):
		// keep the note; StartPeers kicks the queue once it is wired.
		return false, true
	}
	outcome, refusal := inbox.deliverPrimaryOutcome(ctx, sessionID, prompt, true)
	if outcome == peerDelivered {
		delivered = true
		return true, false
	}
	slog.Debug("process exit note kept for retry", "session_id", sessionID, "process_id", info.ID, "refusal", refusal)
	return false, true
}
