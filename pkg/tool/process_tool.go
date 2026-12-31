// The process tool: a command that outlives the call that started it, the log
// it writes, the readiness wait, and the kill.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

// ProcessInput is one action of the process tool. One tool with five actions,
// not five tools: the tool array renders ahead of the system prompt and sits in
// the cached prefix, so every entry costs every request.
type ProcessInput struct {
	Action       string `json:"action" jsonschema:"enum=start,enum=log,enum=wait,enum=kill,enum=list" jsonschema_description:"start a command in the background, read its log, wait for it to be ready, kill it, or list what is running."`
	ID           int    `json:"id,omitempty" jsonschema_description:"The id start returned; required by log, wait and kill."`
	Reason       string `json:"reason,omitempty" jsonschema:"description=kill: one line saying why the process is being stopped."`
	Command      string `json:"command,omitempty" jsonschema:"description=start: the command to run."`
	WorkDir      string `json:"work_dir,omitempty" jsonschema:"description=start: the directory to run it in. Defaults to the session's project directory."`
	TimeoutMs    int    `json:"timeout_ms,omitempty" jsonschema:"description=start with wait: give up on readiness after this long. wait: give up after this long. Default 120000."`
	Wait         string `json:"wait,omitempty" jsonschema:"enum=tcp,enum=http,enum=log" jsonschema_description:"Readiness probe mode: tcp, http or log. The target goes in address, not here: {\"wait\":\"tcp\",\"address\":\"localhost:8081\"} or {\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"}. start: optionally wait for readiness before returning."`
	Address      string `json:"address,omitempty" jsonschema_description:"The readiness target. wait tcp: host:port (localhost:8081). wait http: a URL (http://localhost:8081/health). Unused by wait log."`
	ExpectStatus int    `json:"expect_status,omitempty" jsonschema:"description=wait http: the status that means ready. Default 200."`
	Pattern      string `json:"pattern,omitempty" jsonschema_description:"wait log: a regex in the process output that means ready (e.g. \"Started Server\")."`
	Tail         int    `json:"tail,omitempty" jsonschema:"description=log: last N lines. Default 200."`
}

const processToolDescription = "Run a command that outlives this call, so a server or watcher can be started and driven: `start` returns immediately with an id and pid, `wait` polls until a port, an HTTP status or a log line says it is ready (returns early with steer_pending=true on an incoming peer or user message, process still running), `log` reads what it printed, `kill` ends it and takes a one-line `reason` saying why (the card shows it), `list` shows what is still running. A process lives until it is killed, the runner that started it is closed, or the harness exits - NOT until the session ends, and several conversations share one runner, so a process you started is visible to (and killable from) another one. Its output goes to <state root>/state/process/<id>.log. Prefer this over `shell` for anything that does not finish: `shell` kills a command at its timeout (default 120s), which is a build or a test but never a dev server. Readiness takes the probe mode in `wait` (tcp/http/log) and the target in `address`: {\"action\":\"wait\",\"id\":1,\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"}; `wait log` takes a `pattern` instead. A failed `wait` returns the log tail - read it first, it is the only evidence of why the server did not come up; a taken port shows up there as `address already in use`. Background processes report their exit to you proactively on completion and start returns immediately, so using process instead of a blocking shell call for long commands keeps you responsive to peer messages. Subagents too: a background exit note is steered to the subagent that started the process."

// defaultProcessWaitTimeout bounds a readiness wait when the caller names none,
// and defaultProcessTail bounds the log lines a failed wait carries.
const (
	defaultProcessWaitTimeout = 120 * time.Second
	defaultProcessTail        = 200
	processProbeTimeout       = 2 * time.Second
)

// processKillSettleTimeout bounds how long a stop waits for the process to
// exit and its watcher to settle (plan 520). A var rather than a const only so
// a test can shrink it and prove the bound — nothing in the product changes it.
var processKillSettleTimeout = 5 * time.Second

// processStateDir is where a process's log and the PID ledger live, mirroring
// the shell tool's state/tool-output convention.
func processStateDir(stateRoot string) string {
	root := strings.TrimSpace(stateRoot)
	if root == "" {
		root = os.TempDir()
	}
	return filepath.Join(root, "state", "process")
}

// ProcessExitInfo is the fact a background process's natural exit hands the
// engine (plan 518): who started it, what ran, where its log is, and how it
// ended. Metadata only — the bounded log tail is read when the note is built,
// so a note held for a busy conversation costs no log bytes.
type ProcessExitInfo struct {
	ID          int
	PID         int
	Command     string
	WorkDir     string
	SessionID   string
	AgentKey    string
	LogPath     string
	ExitCode    int
	ExitSignal  int
	StartedAtMS int64
	ExitedAtMS  int64
}

// processRecord is one process this State started and has not forgotten.
// settled closes once the exit watcher has run: the process is completely over,
// its log closed and its ledger entry gone.
//
// The exit-notification fields below are guarded by processRegistry.mu: the
// watcher goroutine, a wait call, a kill and the exit dispatcher's claim all
// compete on them, and that mutex is where the competition is settled.
type processRecord struct {
	id        int
	handle    *safety.ProcessHandle
	command   string
	workDir   string
	sessionID string
	// agentKey is the subagent roster key the start was issued from, empty for
	// the conversation's own agent: the exit note goes to the agent that
	// started the process first, and falls back to the conversation.
	agentKey  string
	logPath   string
	startedAt time.Time
	settled   chan struct{}
	// notifyExit is the exit port captured from the runtime that owns this
	// process tool; nil when that runtime carries none.
	notifyExit func(ProcessExitInfo)
	// exitObserved: the watcher has seen and recorded the exit.
	exitObserved bool
	// waitClaimed: a wait call is watching the exit and decides on return
	// whether it reports the exit itself or the note is still owed.
	waitClaimed bool
	// exitSuppressed: the exit must wake nobody — an explicit kill, a runner's
	// teardown, or a wait that already told the model exited:true.
	exitSuppressed bool
	// exitQueued: the exit note was handed to the port (or is owed by the
	// wait releasing its claim) exactly once.
	exitQueued bool
	// exitInFlight and exitDelivered are the exit dispatcher's claim over the
	// one note: in flight while a delivery is being attempted, delivered once
	// a conversation accepted it.
	exitInFlight  bool
	exitDelivered bool
	// exitResult and exitedAt are the exit the watcher recorded.
	exitResult safety.CommandResult
	exitedAt   time.Time
	// killReason is why a stop ended this process (the model's kill, the
	// processes panel or a teardown). Guarded by processRegistry.mu, like the
	// exit state: a snapshot reads it in the same locked step it reads whether
	// the process is still running (plan 520).
	killReason string
}

// processRegistry is the per-State list of processes, so the tool can name them
// by id and a runner's teardown can kill what is left. One mutex guards it: a
// wait polls while a kill may land.
type processRegistry struct {
	mu      sync.Mutex
	records map[int]*processRecord
	logs    map[int]*os.File
	// onChange is the UI change notification (plan 654): it runs after a
	// process starts or its exit is observed, always outside mu — the
	// listener may take a snapshot, which locks the registry again.
	onChange func()
}

func newProcessRegistry() *processRegistry {
	return &processRegistry{records: map[int]*processRecord{}, logs: map[int]*os.File{}}
}

// reserve hands out an id and the log file that id owns. The id is the log's
// name and the ledger's primary key, so it is never reused — across the runners
// of one state root and across harness restarts (owner 2026-11-24). A reused id
// appended one session's output to another session's log and overwrote its
// ledger record.
func (r *processRegistry) reserve(dir string) (int, *os.File, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, nil, "", err
	}
	// The candidate is read before taking r.mu: the directory scan is file I/O
	// and the registry mutex guards in-memory lookups a wait polls under, so
	// neither should wait on the other.
	next := nextProcessID(dir)
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := next; ; id++ {
		logPath := filepath.Join(dir, fmt.Sprintf("%d.log", id))
		// O_EXCL is what makes the id exclusive: a directory two harness
		// processes share is arbitrated by the filesystem, not by a mutex that
		// only spans one of them.
		file, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			r.logs[id] = file
			return id, file, logPath, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return 0, nil, "", err
		}
	}
}

// nextProcessID is the first id no process in dir has ever held: one past the
// highest id the ledger records and the log files name. Logs outlive their
// processes, so the directory's own files are the record of what was handed out
// — if they ever start being cleaned up, this allocator needs another source.
func nextProcessID(dir string) int {
	next := 1
	for _, rec := range readProcessLedger(dir) {
		if rec.ID >= next {
			next = rec.ID + 1
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return next
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSuffix(name, ".log"))
		if err != nil || id < next {
			continue
		}
		next = id + 1
	}
	return next
}

// abandon drops the id reserved for a start that failed.
func (r *processRegistry) abandon(id int) {
	r.mu.Lock()
	file := r.logs[id]
	delete(r.logs, id)
	r.mu.Unlock()
	if file != nil {
		_ = file.Close()
	}
}

func (r *processRegistry) add(rec *processRecord) {
	r.mu.Lock()
	r.records[rec.id] = rec
	r.mu.Unlock()
}

// addStarted installs a freshly started process record. A start that carries a
// readiness wait claims the exit decision in the same locked step the record
// becomes visible (plan 518): the exit watcher goroutine is started after this
// call, so it can never observe a fast exit with waitClaimed still false —
// which would hand the note to the exit port while the start's own wait is
// about to report exited:true and suppress it, waking a conversation the model
// was already told had exited.
func (r *processRegistry) addStarted(rec *processRecord, withWait bool) {
	r.mu.Lock()
	if withWait {
		rec.waitClaimed = true
	}
	r.records[rec.id] = rec
	fn := r.onChange
	r.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (r *processRegistry) get(id int) (*processRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[id]
	return rec, ok
}

// release closes the log of a process that has exited. The record stays, so
// `list` can still say what ran and where its log is.
func (r *processRegistry) release(id int) {
	r.mu.Lock()
	file := r.logs[id]
	delete(r.logs, id)
	r.mu.Unlock()
	if file != nil {
		_ = file.Close()
	}
}

// running is every process the registry holds that has not exited, newest
// first: teardown kills in reverse start order.
func (r *processRegistry) running() []*processRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*processRecord, 0, len(r.records))
	for _, rec := range r.records {
		if rec.handle != nil && !rec.handle.Exited() {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id > out[j].id })
	return out
}

// exitPort is the exit-notification port a process started from rt carries:
// the runtime's port captured at start, nil when it has none.
func exitPort(rt *AgentToolRuntime) func(ProcessExitInfo) {
	if rt == nil {
		return nil
	}
	return rt.ProcessExitNote
}

// handExit gives the recorded exit to the runtime's port. Called outside the
// registry mutex: the port only queues metadata and wakes a worker, but no
// lock is held across it anyway.
func (rec *processRecord) handExit(info ProcessExitInfo) {
	if rec == nil || rec.notifyExit == nil {
		return
	}
	rec.notifyExit(info)
}

// exitInfoLocked builds the note metadata for rec. Caller holds r.mu.
func (r *processRegistry) exitInfoLocked(rec *processRecord) ProcessExitInfo {
	res := rec.exitResult
	exitedAt := rec.exitedAt
	if exitedAt.IsZero() {
		exitedAt = time.Now()
	}
	return ProcessExitInfo{
		ID: rec.id, PID: rec.handle.PID(), Command: rec.command, WorkDir: rec.workDir,
		SessionID: rec.sessionID, AgentKey: rec.agentKey, LogPath: rec.logPath,
		ExitCode: res.ExitCode, ExitSignal: res.ExitSignal,
		StartedAtMS: rec.startedAt.UnixMilli(), ExitedAtMS: exitedAt.UnixMilli(),
	}
}

// observeExit records a process's exit after the watcher has finished its
// cleanup. It answers a note to hand to the port when no wait is watching the
// exit, nobody suppressed it and it was not queued yet — so an exit that lands
// while a wait is claimed is kept, not forgotten: the wait's own release
// (finishWait) hands it over when the wait did not report it.
func (r *processRegistry) observeExit(rec *processRecord, res safety.CommandResult, exitedAt time.Time) (ProcessExitInfo, bool) {
	r.mu.Lock()
	rec.exitResult = res
	rec.exitedAt = exitedAt
	rec.exitObserved = true
	fn := r.onChange
	if rec.waitClaimed || rec.exitSuppressed || rec.exitQueued {
		r.mu.Unlock()
		// A suppressed exit (kill, teardown) still flips Running: the UI
		// notification fires even though no wake note is handed over.
		if fn != nil {
			fn()
		}
		return ProcessExitInfo{}, false
	}
	rec.exitQueued = true
	info := r.exitInfoLocked(rec)
	r.mu.Unlock()
	if fn != nil {
		fn()
	}
	return info, true
}

// beginWait claims the exit decision for one wait call: while claimed, the
// watcher records the exit and leaves the notification to the wait's outcome.
func (r *processRegistry) beginWait(rec *processRecord) {
	r.mu.Lock()
	rec.waitClaimed = true
	r.mu.Unlock()
}

// finishWait releases a wait's claim. reportedExited means this wait already
// told the model the process exited, which suppresses any wake. Otherwise an
// exit that was observed while the wait was claimed is handed to the port
// here, exactly once.
func (r *processRegistry) finishWait(rec *processRecord, reportedExited bool) (ProcessExitInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec.waitClaimed = false
	if reportedExited {
		rec.exitSuppressed = true
		return ProcessExitInfo{}, false
	}
	if !rec.exitObserved || rec.exitSuppressed || rec.exitQueued {
		return ProcessExitInfo{}, false
	}
	rec.exitQueued = true
	return r.exitInfoLocked(rec), true
}

// suppressExit marks the exit as one that must wake nobody: an explicit kill,
// a runner's teardown, or a wait reporting exited itself. It is the competing
// half of the dispatcher's claim: whichever lands first decides, and a kill
// after a claim cannot produce a second notification.
func (r *processRegistry) suppressExit(rec *processRecord) {
	r.mu.Lock()
	rec.exitSuppressed = true
	r.mu.Unlock()
}

// ClaimProcessExitDelivery atomically claims the one exit notification for a
// process this State started: false when the exit was suppressed (kill,
// teardown, a wait that reported it), already delivered, or already in flight;
// true sets the in-flight claim the caller must settle with
// FinishProcessExitDelivery.
func (s *State) ClaimProcessExitDelivery(id int) bool {
	if s == nil || id <= 0 {
		return false
	}
	registry := s.processRegistryFor()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	rec, ok := registry.records[id]
	if !ok {
		return false
	}
	if rec.exitSuppressed || rec.exitDelivered || rec.exitInFlight {
		return false
	}
	rec.exitInFlight = true
	return true
}

// FinishProcessExitDelivery settles a claim: delivered marks the exit note
// handed over for good; false releases the claim so the next attempt retries.
func (s *State) FinishProcessExitDelivery(id int, delivered bool) {
	if s == nil || id <= 0 {
		return
	}
	registry := s.processRegistryFor()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	rec, ok := registry.records[id]
	if !ok {
		return
	}
	rec.exitInFlight = false
	if delivered {
		rec.exitDelivered = true
	}
}

// RunningProcessSessions reports the conversations with at least one process
// still running right now: read from the live registry only (no store read),
// and an exited process never counts (plan 518 — the background-session
// predicate in plan 522 reads this).
func (s *State) RunningProcessSessions() map[string]bool {
	out := map[string]bool{}
	if s == nil {
		return out
	}
	registry := s.processRegistryFor()
	if registry == nil {
		return out
	}
	for _, rec := range registry.running() {
		if sid := strings.TrimSpace(rec.sessionID); sid != "" {
			out[sid] = true
		}
	}
	return out
}

// processRegistryFor returns this State's registry, creating it on first use.
func (s *State) processRegistryFor() *processRegistry {
	if s == nil {
		return newProcessRegistry()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.processes == nil {
		s.processes = newProcessRegistry()
	}
	return s.processes
}

// ProcessStartedCommand is the command a process call acts on before it has a
// result: the id a wait, kill or log drives, resolved in this state's registry.
// "" for every other tool and action, and for an id this state does not hold — a
// process another runner started stays a number rather than becoming a guess. A
// record is kept after its process exits (so `list` can still say what ran), and a
// wait on such a process names its command too.
func (s *State) ProcessStartedCommand(toolName string, input map[string]any) string {
	if s == nil || !strings.EqualFold(strings.TrimSpace(toolName), "process") {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(stringFromAny(input["action"]))) {
	case "wait", "kill", "log":
	default:
		return ""
	}
	rec, ok := s.processRegistryFor().get(intFromAny(input["id"]))
	if !ok {
		return ""
	}
	return rec.command
}

// ProcessPID is the pid of the process a process call acts on, read before
// the call runs for the one thing that needs it: a kill is evaluated the way
// the shell evaluates `kill <pid>` (pkg/run/permissions.go). 0 for every other
// tool and action, and for an id this state does not hold.
func (s *State) ProcessPID(toolName string, input map[string]any) int {
	if s == nil || !strings.EqualFold(strings.TrimSpace(toolName), "process") ||
		!strings.EqualFold(strings.TrimSpace(stringFromAny(input["action"])), "kill") {
		return 0
	}
	rec, ok := s.processRegistryFor().get(intFromAny(input["id"]))
	if !ok {
		return 0
	}
	return rec.handle.PID()
}

// KillProcesses ends every process this State started that is still running,
// newest first: a runner's teardown owns the background processes its sessions
// started, because nothing else in the product does (owner 2026-11-23,
// plans/358). Killing what has already exited is a no-op.
//
// Every stop entry point runs the same helper (plan 520): the model's kill, the
// processes panel's stop, and this teardown — suppress the exit wake first,
// kill the process group, wait a bounded time.
func (s *State) KillProcesses() {
	if s == nil || s.processes == nil {
		return
	}
	registry := s.processRegistryFor()
	for _, rec := range registry.running() {
		// Teardown ends these processes itself: the exit is the teardown's
		// doing and wakes nobody (plan 518). No reason: a teardown is not a
		// user's stop.
		info, err := killProcessRecord(registry, rec, "")
		if err != nil && !errors.Is(err, ErrProcessStillRunning) {
			slog.Warn("background process kill failed", "id", rec.id, "pid", info.PID, "err", err)
			continue
		}
		slog.Info("killed background process on teardown", "id", rec.id, "pid", info.PID, "command", redactForLog(rec.command))
		removeProcessLedgerRecord(processStateDir(s.stateRootForProcess()), rec.id)
		registry.release(rec.id)
	}
}

// stateRootForProcess is the root the process tool writes under.
func (s *State) stateRootForProcess() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.processStateRoot
}

func (s *State) setProcessStateRoot(root string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.processStateRoot = strings.TrimSpace(root)
	s.mu.Unlock()
}

// NewProcessTool builds the process tool. It is registered unconditionally,
// like retrieve_output: a tool array whose shape depends on the project type
// re-bills every cached prefix.
func NewProcessTool(st *State, rt *AgentToolRuntime) (*llm.Tool, error) {
	if st != nil && rt != nil {
		st.setProcessStateRoot(rt.StateRoot())
	}
	tool, err := llm.NewTool(
		"process",
		processToolDescription,
		func(ctx context.Context, in *ProcessInput) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if err := st.GuardTool(ctx, "process"); err != nil {
				return "", err
			}
			if in == nil {
				return "", fmt.Errorf("input required")
			}
			switch strings.ToLower(strings.TrimSpace(in.Action)) {
			case "start":
				return processStart(ctx, st, rt, in)
			case "log":
				return processLog(st, in)
			case "wait":
				return processWait(ctx, st, in)
			case "kill":
				return processKill(st, in)
			case "list":
				return processList(st)
			case "":
				return "", fmt.Errorf("action required: start, log, wait, kill or list")
			default:
				return "", fmt.Errorf("action %q is not start, log, wait, kill or list", in.Action)
			}
		},
	)
	if err != nil {
		return nil, err
	}
	return tool, nil
}

func processStart(ctx context.Context, st *State, rt *AgentToolRuntime, in *ProcessInput) (string, error) {
	command := strings.TrimSpace(in.Command)
	if command == "" {
		return "", fmt.Errorf("command is required for action start")
	}
	// A malformed wait must fail before a process exists: the old order started
	// the command, then dropped the id/pid payload on a validation error, leaving
	// an orphan the model could not name and a port the retry would collide with.
	if strings.TrimSpace(in.Wait) != "" {
		if err := normalizeReadiness(in); err != nil {
			return "", err
		}
	}
	workDir := strings.TrimSpace(in.WorkDir)
	if workDir == "" {
		wd, err := WorkingDir(ctx)
		if err != nil {
			return "", err
		}
		workDir = wd
	}
	// The command is contained exactly like a shell command: the same config, the
	// same manager, and the same per-call profile. Reading the config profile
	// directly here meant a background start could carry a different boundary
	// than the identical shell call (plan 388). A background server is not a
	// reason to weaken containment.
	cfg := sessionConfig(ctx, st, rt)
	profile := callSandboxProfile(ctx, cfg)
	snap := permissionSnapshotForRun(permissionSnapshotForContext(ctx, st, rt), RunIDFromContext(ctx))
	manager := safety.NewManager()
	defer manager.Close()
	runtimeCfg := manager.UpdateConfig(cfg, shellToolSettingsSources(rt, cfg), snap, workDir, workDir, os.TempDir(), sandboxAdditionalDirs(ctx, st))
	env := append(planModeShellEnv(ctx, rt), agentRuntimeEnv(rt)...)
	dir := processStateDir(st.stateRootForProcess())
	registry := st.processRegistryFor()
	id, logFile, logPath, err := registry.reserve(dir)
	if err != nil {
		return "", err
	}
	var outputEmitter *shellOutputEmitter
	if step := StepHookFromContext(ctx, st); step != nil {
		stepID := ToolStepIDFromContext(ctx)
		startedAt := ToolStepStartedAtFromContext(ctx)
		outputEmitter = newShellOutputEmitter(func(stream safety.OutputStream, chunk []byte) {
			if len(chunk) == 0 {
				return
			}
			input := map[string]any{
				"action":  "start",
				"command": command,
				"id":      id,
			}
			// A start that carries a readiness wait keeps blocking this call, so
			// every delta has to say so: without it the first streamed chunk
			// redraws the card as a background start and the reader is told the
			// call returned (owner 2026-11-24).
			if waitMode := strings.TrimSpace(in.Wait); waitMode != "" {
				input["wait"] = waitMode
			}
			step(ctx, StepEvent{
				Kind:      StepKindToolOutputDelta,
				StepID:    stepID,
				ToolName:  "process",
				StartedAt: startedAt,
				Input:     input,
				Output: map[string]any{
					"stream": string(stream),
					"chunk":  string(chunk),
				},
			})
		})
	}
	defer outputEmitter.Close()
	// The log keeps every byte; the emitter is the lossy live preview beside it.
	// Writes go straight to the spool file: the callback runs on the command's
	// own pipe readers and must return quickly, so it formats nothing.
	onOutput := func(stream safety.OutputStream, chunk []byte) {
		_, _ = logFile.Write(chunk)
		outputEmitter.Push(stream, chunk)
	}
	// The write set, resolved exactly as the shell tool resolves it: a read-only
	// call keeps the project read-only and may still write its structured grants,
	// a plan review's scratch directories and OS temp scratch - and promotion
	// makes those the whole policy, so the exception cannot also hand over the
	// workspace. A Go build then gets the caches it needs without them.
	request := sandboxedShellRequest{profile: profile, cwd: workDir}
	var extraBinds, allowRead []string
	if profile == safety.ProfileReadOnly {
		extraBinds = readOnlyExtraWriteRoots(ctx, st, snap, workDir)
		allowRead = promoteReadOnlyWriteScope(&request, extraBinds, nil)
	}
	contained := manager.DecideShellCommand(cfg, command, safety.SandboxPermissionsUseDefault, request.profile, false).UseSandbox
	var goCache goCacheAccess
	if shellProfilePlumbsGoCache(request.profile, contained, runtimeCfg.Filesystem.AllowWrite, workDir) {
		goCache = resolveGoCacheAccess(ctx, rt, workDir)
		extraBinds = MergeAllowedRootPaths(extraBinds, goCache.Writable)
		allowRead = MergeAllowedRootPaths(allowRead, goCache.Readable)
		allowRead = promoteReadOnlyWriteScope(&request, extraBinds, allowRead)
	}
	req := safety.CommandRequest{
		ToolKind:                safety.ToolKindShell,
		Command:                 command,
		WorkDir:                 workDir,
		Profile:                 request.profile,
		AdditionalWritablePaths: extraBinds,
		ExclusiveWritablePaths:  request.exclusiveWritablePaths,
		AdditionalReadablePaths: allowRead,
		AllowNetwork:            runtimeCfg.NetworkEnabled,
		AllowLoopback:           runtimeCfg.NetworkLoopback,
		Env:                     shellAttemptEnv(env, goCache.Env, contained),
		OnOutput:                onOutput,
		OutputSpoolDir:          dir,
	}
	handle, err := manager.StartCommand(ctx, cfg, req)
	if err != nil {
		registry.abandon(id)
		return "", err
	}
	sessionID := ConversationSessionIDFromContext(ctx)
	withWait := strings.TrimSpace(in.Wait) != ""
	rec := &processRecord{
		id: id, handle: handle, command: command, workDir: workDir, sessionID: sessionID,
		agentKey: strings.TrimSpace(HookAgentIDFromContext(ctx)),
		logPath:  logPath, startedAt: time.Now(), settled: make(chan struct{}),
		notifyExit: exitPort(rt),
	}
	// A start-with-wait owns the exit decision from before the watcher exists:
	// the claim is set in the same locked step the record is installed, so a
	// fast-exiting command can never be queued before this call's own wait
	// reports or suppresses it (plan 518).
	registry.addStarted(rec, withWait)
	if err := writeProcessLedgerRecord(dir, processLedgerRecord{
		ID: id, PID: handle.PID(), Command: command, SessionID: sessionID,
		HarnessPID: os.Getpid(), StartToken: processStartToken(handle.PID()),
		HarnessStartToken: processStartToken(os.Getpid()),
	}); err != nil {
		slog.WarnContext(ctx, "process ledger record not written", "id", id, "err", err)
	}
	// The log closes and the ledger entry goes when the process exits, whether
	// or not anybody is still watching it. The order is fixed (plan 518):
	// done → reap result → release log and ledger → close(settled) → record the
	// exit state → hand the exit note to the port. settled is closed before any
	// engine work, so a caller waiting on it never waits for a wake.
	go func() {
		<-handle.Done()
		res, _ := handle.Result()
		exitedAt := time.Now()
		registry.release(id)
		removeProcessLedgerRecord(dir, id)
		close(rec.settled)
		if info, ok := registry.observeExit(rec, res, exitedAt); ok {
			rec.handExit(info)
		}
	}()

	payload := map[string]any{"id": id, "pid": handle.PID(), "log": logPath, "command": command, "running": !handle.Exited()}
	if !withWait {
		return marshalProcessResult(payload)
	}
	// The wait already claimed the exit decision before the watcher started:
	// while it holds the claim, the watcher keeps an observed exit for this
	// call to hand over — or suppresses it when the wait reports it — instead.
	reportedExited := false
	defer func() {
		if info, ok := registry.finishWait(rec, reportedExited); ok {
			rec.handExit(info)
		}
	}()
	readiness, err := processReadiness(ctx, rec, in)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			return "", err
		}
		// The turn was cancelled while the wait blocked. The process may still
		// be running, and the model never saw it exit: answer with the handle
		// it needs (id, pid, log, running) rather than swallowing it in an
		// error, and let the natural exit wake the conversation later.
		payload["running"] = !handle.Exited()
		payload["cancelled"] = true
		return marshalProcessResult(payload)
	}
	for key, value := range readiness {
		payload[key] = value
	}
	if exited, _ := readiness["exited"].(bool); exited {
		reportedExited = true
	}
	// The wait can end on the process's exit; running was snapshotted before it.
	payload["running"] = !handle.Exited()
	return marshalProcessResult(payload)
}

func processLog(st *State, in *ProcessInput) (string, error) {
	rec, err := processRecordFor(st, in)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(rec.logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return marshalProcessResult(map[string]any{"id": rec.id, "log": rec.logPath, "bytes": 0, "tail": ""})
		}
		return "", err
	}
	tail := in.Tail
	if tail <= 0 {
		tail = defaultProcessTail
	}
	lines, shown := tailLines(string(data), tail)
	payload := map[string]any{
		"id": rec.id, "command": rec.command, "log": rec.logPath,
		"bytes": len(data), "running": !rec.handle.Exited(),
		"tail": lines, "lines": shown,
	}
	if shown < countLines(string(data)) {
		payload["omitted_lines"] = countLines(string(data)) - shown
		payload["note"] = "this is the tail; read the log file at `log` for the rest"
	}
	return marshalProcessResult(payload)
}

func processKill(st *State, in *ProcessInput) (string, error) {
	rec, err := processRecordFor(st, in)
	if err != nil {
		return "", err
	}
	// The card can only say why this process is being stopped if the model says
	// it: a killed server is a decision the reader has to be able to follow
	// (owner 2026-11-24).
	if strings.TrimSpace(in.Reason) == "" {
		return "", fmt.Errorf("reason is required for kill: one line saying why the process is being stopped")
	}
	// Idempotent by design: killing a process that has already exited is the
	// state the caller asked for, not an error. The stop is the one helper the
	// processes panel and a runner's teardown share (plan 520): the exit wake
	// is suppressed before the signal — the card itself reports the outcome
	// (plan 518) — and the settle is bounded.
	alreadyExited := rec.handle == nil || rec.handle.Exited()
	info, killErr := killProcessRecord(st.processRegistryFor(), rec, in.Reason)
	if killErr != nil && !errors.Is(killErr, ErrProcessStillRunning) {
		return "", killErr
	}
	// A process that ignores its kill is still reported honestly as running,
	// the same answer the model always got.
	payload := map[string]any{
		"id": rec.id, "command": rec.command, "pid": info.PID,
		"killed": !alreadyExited, "running": info.Running, "exit_code": info.ExitCode,
	}
	if info.ExitSignal > 0 {
		payload["exit_signal"] = info.ExitSignal
	}
	return marshalProcessResult(payload)
}

// awaitProcessSettled waits until the exit watcher of rec has run, so a caller
// that ended the process returns with the ledger already free of it. The bound
// keeps a process that ignores its kill from hanging the caller: the watcher
// only takes the registry mutex and the ledger mutex and never waits on us.
func awaitProcessSettled(rec *processRecord, timeout time.Duration) {
	select {
	case <-rec.settled:
	case <-time.After(timeout):
	}
}

func processList(st *State) (string, error) {
	registry := st.processRegistryFor()
	// The same locked snapshot the processes panel reads, so the kill reason a
	// stop writes is never read half-updated alongside the running state.
	snapshots := registry.snapshotAll()
	entries := make([]map[string]any, 0, len(snapshots))
	for _, info := range snapshots {
		entry := map[string]any{
			"id": info.ID, "pid": info.PID, "command": info.Command,
			"work_dir": info.WorkDir, "session": info.SessionID, "log": info.LogPath,
			"running": info.Running, "started_ms": info.StartedAtMS,
		}
		if !info.Running {
			entry["exit_code"] = info.ExitCode
		}
		if info.KillReason != "" {
			entry["kill_reason"] = info.KillReason
		}
		if stat, err := os.Stat(info.LogPath); err == nil {
			entry["log_bytes"] = stat.Size()
		}
		entries = append(entries, entry)
	}
	return marshalProcessResult(map[string]any{"processes": entries, "count": len(entries)})
}

func processRecordFor(st *State, in *ProcessInput) (*processRecord, error) {
	if in == nil || in.ID <= 0 {
		return nil, fmt.Errorf("id is required (the number start returned)")
	}
	rec, ok := st.processRegistryFor().get(in.ID)
	if !ok {
		return nil, fmt.Errorf("no process with id %d in this runner", in.ID)
	}
	return rec, nil
}

// processLiveTailInterval is how often a blocking wait reads what its process
// appended to the log since the last read.
const processLiveTailInterval = 250 * time.Millisecond

// processLogTailer streams a log file forward from the moment a wait starts:
// the live card is a preview of what is happening now, and the output that
// predates the call belongs to `log`.
type processLogTailer struct {
	path   string
	offset int64
	seen   bool
}

// delta returns the bytes appended since the previous call, bounded per tick so
// a noisy process cannot make one read unbounded. The first call seeds the
// offset at the current end and returns nothing.
func (t *processLogTailer) delta() []byte {
	f, err := os.Open(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	if !t.seen {
		t.seen = true
		t.offset = info.Size()
		return nil
	}
	if info.Size() <= t.offset {
		return nil
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil
	}
	limit := info.Size() - t.offset
	if limit > liveOutputPendingBytes {
		limit = liveOutputPendingBytes
	}
	buf := make([]byte, limit)
	n, _ := io.ReadFull(f, buf)
	if n <= 0 {
		return nil
	}
	t.offset += int64(n)
	return buf[:n]
}

// startProcessLiveTail streams rec's log into the live card while a wait polls.
// The caller defers the returned stop. With no step hook it is a no-op, so a
// hookless wait behaves exactly as before.
func startProcessLiveTail(ctx context.Context, st *State, rec *processRecord, action string) func() {
	step := StepHookFromContext(ctx, st)
	if step == nil {
		return func() {}
	}
	stepID := ToolStepIDFromContext(ctx)
	startedAt := ToolStepStartedAtFromContext(ctx)
	emitter := newShellOutputEmitter(func(stream safety.OutputStream, chunk []byte) {
		if len(chunk) == 0 {
			return
		}
		step(ctx, StepEvent{
			Kind:      StepKindToolOutputDelta,
			StepID:    stepID,
			ToolName:  "process",
			StartedAt: startedAt,
			// The surfaces redraw a running card from each event's own
			// facts, so a delta that carried only the id left the head
			// saying "Calling process #1" over a wait (owner 2026-11-24).
			Input: map[string]any{"id": rec.id, "action": action, "command": rec.command},
			Output: map[string]any{
				"stream": string(stream),
				"chunk":  string(chunk),
			},
		})
	})
	tailer := &processLogTailer{path: rec.logPath}
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(processLiveTailInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if d := tailer.delta(); len(d) > 0 {
					// The log interleaves both streams; the card shows one preview.
					emitter.Push(safety.OutputStreamStdout, d)
				}
			}
		}
	}()
	return func() {
		close(stop)
		emitter.Close()
	}
}

// processWait polls readiness until it holds, the deadline passes or the
// process exits. A failed wait carries the log tail: it is the only evidence of
// why the server did not come up.
func processWait(ctx context.Context, st *State, in *ProcessInput) (string, error) {
	rec, err := processRecordFor(st, in)
	if err != nil {
		return "", err
	}
	// This wait owns the exit decision until it returns: an exit that lands
	// while it polls is either reported here (exited:true, which suppresses a
	// wake) or handed to the exit port when the wait ends without reporting it
	// (plan 518).
	registry := st.processRegistryFor()
	registry.beginWait(rec)
	reportedExited := false
	defer func() {
		if info, ok := registry.finishWait(rec, reportedExited); ok {
			rec.handExit(info)
		}
	}()
	if rec.handle.Exited() {
		reportedExited = true
		res, _ := rec.handle.Result()
		payload := map[string]any{
			"id": rec.id, "command": rec.command, "ready": false, "exited": true,
			"exit_code": res.ExitCode, "tail": logTail(rec.logPath, defaultProcessTail), "elapsed_ms": 0,
		}
		if res.ExitSignal > 0 {
			payload["exit_signal"] = res.ExitSignal
		}
		return marshalProcessResult(payload)
	}
	stopTail := startProcessLiveTail(ctx, st, rec, in.Action)
	defer stopTail()
	readiness, err := processReadiness(ctx, rec, in)
	if err != nil {
		return "", err
	}
	if exited, _ := readiness["exited"].(bool); exited {
		reportedExited = true
	}
	readiness["id"] = rec.id
	readiness["command"] = rec.command
	return marshalProcessResult(readiness)
}

// normalizeReadiness resolves the probe a wait carries into mode + target.
// Models routinely put the target itself in wait ("http://host/health",
// "tcp://host:port", "host:port") instead of the mode; those shapes are split
// here so the call is not lost to a validation error. It rewrites in.Wait and
// in.Address in place and is idempotent.
func normalizeReadiness(in *ProcessInput) error {
	raw := strings.TrimSpace(in.Wait)
	mode := strings.ToLower(raw)
	switch mode {
	case "tcp", "http", "log":
		// Only write when the value changes: a second call runs while a start's
		// live-tail callback reads in.Wait, and a no-op write is still a race.
		if in.Wait != mode {
			in.Wait = mode
		}
		return validateReadinessTarget(in, mode)
	case "":
		return nil
	}
	if strings.TrimSpace(in.Address) != "" {
		return fmt.Errorf("wait %q carries a target but address is already set; pass the mode alone in wait (tcp, http or log) and the target in address", in.Wait)
	}
	switch {
	case strings.HasPrefix(mode, "http://"), strings.HasPrefix(mode, "https://"):
		in.Wait, in.Address = "http", raw
	case strings.HasPrefix(mode, "tcp://"):
		in.Wait, in.Address = "tcp", strings.TrimSpace(raw[len("tcp://"):])
	case strings.HasPrefix(mode, "tcp:"):
		in.Wait, in.Address = "tcp", strings.TrimSpace(raw[len("tcp:"):])
	case processHostPort.MatchString(raw):
		in.Wait, in.Address = "tcp", raw
	default:
		return fmt.Errorf("wait %q is not a probe mode (tcp, http or log); pass the mode in wait and the target in address, e.g. {\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"} or {\"wait\":\"tcp\",\"address\":\"localhost:8081\"}", in.Wait)
	}
	return validateReadinessTarget(in, in.Wait)
}

// processHostPort matches a bare host:port (localhost:8081, 127.0.0.1:8081,
// [::1]:8081): no scheme, no path, numeric port.
var processHostPort = regexp.MustCompile(`^[^/\s]+:\d{1,5}$`)

func validateReadinessTarget(in *ProcessInput, mode string) error {
	switch mode {
	case "tcp", "http":
		if strings.TrimSpace(in.Address) == "" {
			return fmt.Errorf("address is required for wait %s (tcp: host:port, http: a URL)", mode)
		}
	case "log":
		pattern := strings.TrimSpace(in.Pattern)
		if pattern == "" {
			return fmt.Errorf("pattern is required for wait log")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("pattern: %w", err)
		}
	}
	return nil
}

// ProcessSteerWaiter lets a blocking process readiness wait yield to an
// incoming peer or user message without killing the process. pkg/tool defines
// the consumer-side port and pkg/run injects its turn input runtime into the
// tool context, so pkg/tool imports no higher-layer package.
type ProcessSteerWaiter interface {
	HasSteers() bool
	SteerArrived() <-chan struct{}
}

type processSteerWaiterCtxKey struct{}

// WithProcessSteerWaiter carries the turn's steer-arrival signal into process
// waits. A nil waiter leaves ctx unchanged.
func WithProcessSteerWaiter(ctx context.Context, waiter ProcessSteerWaiter) context.Context {
	if ctx == nil || waiter == nil {
		return ctx
	}
	return context.WithValue(ctx, processSteerWaiterCtxKey{}, waiter)
}

// ProcessSteerWaiterFromContext returns the steer port attached to a tool
// call's context, or nil when the caller is outside an orchestrated turn.
func ProcessSteerWaiterFromContext(ctx context.Context) ProcessSteerWaiter {
	if ctx == nil {
		return nil
	}
	waiter, _ := ctx.Value(processSteerWaiterCtxKey{}).(ProcessSteerWaiter)
	return waiter
}

// processReadiness runs the readiness poll for one process and reports what it
// found. Every branch that ends not-ready carries the log tail. When a peer or
// user message is waiting for the turn, it ends early with steer_pending=true
// and leaves the process running (plan 518's finishWait still hands an exit
// that lands after this return to the normal exit-note path).
func processReadiness(ctx context.Context, rec *processRecord, in *ProcessInput) (map[string]any, error) {
	if err := normalizeReadiness(in); err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(in.Wait))
	if mode == "" {
		return nil, fmt.Errorf("wait is required for a readiness poll: tcp, http or log")
	}
	address := strings.TrimSpace(in.Address)
	pattern := strings.TrimSpace(in.Pattern)
	expected := in.ExpectStatus
	if expected <= 0 {
		expected = 200
	}
	budget := defaultProcessWaitTimeout
	if in.TimeoutMs > 0 {
		budget = time.Duration(in.TimeoutMs) * time.Millisecond
	}
	startedAt := time.Now()
	deadline := startedAt.Add(budget)
	interval := 100 * time.Millisecond
	steerWaiter := ProcessSteerWaiterFromContext(ctx)
	steerPendingResult := func() map[string]any {
		return map[string]any{
			"ready": false, "exited": false, "steer_pending": true,
			"elapsed_ms": time.Since(startedAt).Milliseconds(),
			"tail":       logTail(rec.logPath, defaultProcessTail),
			"note":       "Returned early because a peer or user message arrived; the process is still running in the background.",
		}
	}
	for {
		if steerWaiter != nil && steerWaiter.HasSteers() {
			return steerPendingResult(), nil
		}
		ready := false
		switch mode {
		case "tcp":
			ready = probeTCP(address)
		case "http":
			ready = probeHTTP(ctx, address, expected)
		case "log":
			ready = probeLog(rec.logPath, pattern)
		}
		elapsed := time.Since(startedAt)
		if ready {
			return map[string]any{"ready": true, "elapsed_ms": elapsed.Milliseconds()}, nil
		}
		if rec.handle.Exited() {
			res, _ := rec.handle.Result()
			result := map[string]any{
				"ready": false, "exited": true, "exit_code": res.ExitCode,
				"elapsed_ms": elapsed.Milliseconds(), "tail": logTail(rec.logPath, defaultProcessTail),
			}
			if res.ExitSignal > 0 {
				result["exit_signal"] = res.ExitSignal
			}
			return result, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return map[string]any{
				"ready": false, "exited": false, "elapsed_ms": elapsed.Milliseconds(),
				"timeout_ms": budget.Milliseconds(), "tail": logTail(rec.logPath, defaultProcessTail),
			}, nil
		}
		if elapsed > 2*time.Second {
			interval = 500 * time.Millisecond
		}
		var steerCh <-chan struct{}
		if steerWaiter != nil {
			steerCh = steerWaiter.SteerArrived()
			select {
			case <-steerCh:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-steerCh:
			continue
		case <-time.After(interval):
		}
	}
}

func probeTCP(address string) bool {
	conn, err := net.DialTimeout("tcp", address, processProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func probeHTTP(ctx context.Context, address string, expected int) bool {
	url := address
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	probeCtx, cancel := context.WithTimeout(ctx, processProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == expected
}

func probeLog(path, pattern string) bool {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return re.Match(data)
}

// logTail is the last n lines of a log file, or the empty string when there is
// nothing to read.
func logTail(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	tail, _ := tailLines(string(data), n)
	return tail
}

// ReadProcessLogTail returns the end of a process log without reading the
// whole file: it seeks to the last maxBytes of the file and then keeps at most
// maxLines lines of that window (plan 518). Both bounds hold together, so the
// exit note built from a huge log stays small — no os.ReadFile of the whole log.
func ReadProcessLogTail(path string, maxBytes, maxLines int) string {
	if strings.TrimSpace(path) == "" || maxBytes <= 0 || maxLines <= 0 {
		return ""
	}
	window, _, err := readProcessLogTailWindow(path, maxBytes)
	if err != nil || len(window) == 0 {
		return ""
	}
	tail, _ := tailLines(string(window), maxLines)
	return tail
}

// readProcessLogTailWindow is the one bounded read of a log's end: it seeks to
// the last maxBytes of the file (dropping the partial leading line when the
// window opens mid-file) and returns that window with the file's whole size.
// The exit note (ReadProcessLogTail) and the processes panel's log view
// (processLogView, plan 520) share it, so both are read the same way. A missing
// or unreadable file is the error the caller decides on; an empty file is a nil
// window of size 0.
func readProcessLogTailWindow(path string, maxBytes int) ([]byte, int64, error) {
	if strings.TrimSpace(path) == "" || maxBytes <= 0 {
		return nil, 0, fs.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, 0, nil
	}
	start := size - int64(maxBytes)
	if start < 0 {
		start = 0
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return nil, size, err
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)))
	if err != nil {
		return nil, size, err
	}
	if start > 0 && len(data) > 0 {
		// The window opens mid-file: drop the first (partial) line so the
		// tail starts on a line boundary. A single line longer than the window
		// has no boundary to find and keeps what was read.
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 && idx+1 < len(data) {
			data = data[idx+1:]
		}
	}
	return data, size, nil
}

// tailLines returns the last n lines of text and how many lines that was.
func tailLines(text string, n int) (string, int) {
	if text == "" || n <= 0 {
		return "", 0
	}
	trimmed := strings.TrimSuffix(text, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), len(lines)
}

func countLines(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
}

func marshalProcessResult(payload map[string]any) (string, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// processLedgerRecord is one live process as a later launch reads it: the PID,
// the OS start time that guards against PID reuse, who started it, and the
// harness's own start time — so a launch can tell "the harness that started
// this died" from "it is running right now" (owner 2026-11-24).
type processLedgerRecord struct {
	ID                int    `json:"id"`
	PID               int    `json:"pid"`
	StartToken        string `json:"start_token,omitempty"`
	Command           string `json:"command"`
	SessionID         string `json:"session_id,omitempty"`
	HarnessPID        int    `json:"harness_pid"`
	HarnessStartToken string `json:"harness_start_token,omitempty"`
}

// processLedgerFile is the pre-<version> single document. Nothing writes it any
// more; migrateLegacyProcessLedger reads it once and the writer for the new
// shape is writeProcessLedgerRecord.
type processLedgerFile struct {
	Processes []processLedgerRecord `json:"processes"`
}

// processLedgerDir holds one file per live process: no shared document, so two
// harnesses on one state root never replace each other's record.
func processLedgerDir(dir string) string { return filepath.Join(dir, "ledger") }

// legacyProcessLedgerPath is the single document this version migrates away.
func legacyProcessLedgerPath(dir string) string { return filepath.Join(dir, "ledger.json") }

// readProcessLedger returns every record in dir/ledger. A file that is not
// "<id>.json" is not a record (temp files, strays); a record file that is torn
// or not JSON is skipped and logged — it names one process, so one bad file can
// no longer cost the whole kill list, which is what the old single document did.
func readProcessLedger(dir string) []processLedgerRecord {
	ledgerDir := processLedgerDir(dir)
	entries, err := os.ReadDir(ledgerDir)
	if err != nil {
		return nil
	}
	records := make([]processLedgerRecord, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if _, err := strconv.Atoi(strings.TrimSuffix(name, ".json")); err != nil {
			continue
		}
		path := filepath.Join(ledgerDir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec processLedgerRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			slog.Warn("process ledger record unreadable; ignoring it", "path", path, "err", err)
			continue
		}
		records = append(records, rec)
	}
	return records
}

// writeProcessLedgerRecord writes rec as its own file, <id>.json. Nothing is
// read back, so a harness writing at the same moment as another cannot replace
// its record; the rename keeps a crash mid-write from leaving half a record.
func writeProcessLedgerRecord(dir string, rec processLedgerRecord) error {
	if rec.ID == 0 {
		return nil
	}
	ledgerDir := processLedgerDir(dir)
	if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// The dot keeps an in-flight temp file out of the reader's way: it only
	// accepts "<digits>.json".
	tmp, err := os.CreateTemp(ledgerDir, ".record-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	target := filepath.Join(ledgerDir, fmt.Sprintf("%d.json", rec.ID))
	if err := os.Rename(tmpPath, target); err != nil {
		// Windows refuses a rename onto an existing file. The only way one is
		// there is this same id writing again, and replacing it is what the
		// caller means.
		_ = os.Remove(target)
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}
	return nil
}

// removeProcessLedgerRecord drops one record. A removal that fails (or a record
// already gone) leaves the file for the next launch's reap to judge again: a
// second kill attempt on a live process group is harmless.
func removeProcessLedgerRecord(dir string, id int) {
	if id == 0 {
		return
	}
	_ = os.Remove(filepath.Join(processLedgerDir(dir), fmt.Sprintf("%d.json", id)))
}

// migrateLegacyProcessLedger rewrites a pre-<version> ledger.json — one document
// for every live process — as the per-record files this version reads, and drops
// the document only when every record made it. A document it cannot parse is
// dropped (it names nothing anyone can kill); a record that fails to write keeps
// the document, so the next launch retries instead of losing the last clue.
//
// Only ReapOrphanProcesses calls it, i.e. only a launch that goes through
// pkg/process/open.go migrates; tests and other entry points read the new
// directory only.
func migrateLegacyProcessLedger(dir string) {
	path := legacyProcessLedgerPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var doc processLedgerFile
	if err := json.Unmarshal(data, &doc); err != nil {
		slog.Warn("legacy process ledger unreadable; dropping it", "path", path, "err", err)
		_ = os.Remove(path)
		return
	}
	migrated := true
	for _, rec := range doc.Processes {
		if err := writeProcessLedgerRecord(dir, rec); err != nil {
			slog.Warn("legacy process ledger record not migrated", "id", rec.ID, "err", err)
			migrated = false
		}
	}
	if migrated {
		_ = os.Remove(path)
	}
}

// processStartToken is the OS start time of pid, or the empty string when the
// platform cannot say — a record without one is never killed.
func processStartToken(pid int) string {
	token, ok := safety.ProcessStartToken(pid)
	if !ok {
		return ""
	}
	return token
}

// ReapOrphanProcesses kills the processes a crashed harness left behind, and is
// what closes the window a SIGKILL opens: only Linux's --die-with-parent ties a
// sandboxed child to the harness's death, so the next launch reads the ledger
// and ends what is still running. Windows has no reap — there is no cheap
// start-time check there, and a record without one is never killed.
//
// The OS start time is the guard that makes this safe: a PID the OS has recycled
// belongs to a different process, whose start time does not match the record,
// and that process is never touched.
//
// A record whose harness is still running is not an orphan either: its processes
// belong to that harness, which ends them on its own teardown, so a second
// harness starting on the same state root must leave them alone (owner
// 2026-11-24).
//
// It is best effort by contract: a missing or malformed ledger, an unreadable
// /proc, or a failed kill must never stop an install from starting.
func ReapOrphanProcesses(stateRoot string) []int {
	dir := processStateDir(stateRoot)
	migrateLegacyProcessLedger(dir)
	records := readProcessLedger(dir)
	if len(records) == 0 {
		return nil
	}
	self := os.Getpid()
	var killed []int
	for _, rec := range records {
		if rec.HarnessPID == self {
			// Nothing of this process is running yet, but a record that names
			// this PID is not ours to judge; leave it where it is.
			continue
		}
		if rec.HarnessPID > 0 {
			// The harness that wrote this record may still be running: its
			// processes are not orphans, whatever their PID says (owner
			// 2026-11-24). A record from an older version carries no harness
			// start time, so a live PID is all the evidence it can give — and a
			// live PID also means "pid recycled, the writer died", which without
			// the token cannot be told apart. Leave it: it becomes reapable the
			// moment that PID is gone (owner 2026-11-24, 升级窗口的旧记录).
			if token, ok := safety.ProcessStartToken(rec.HarnessPID); ok {
				if rec.HarnessStartToken == "" || token == rec.HarnessStartToken {
					continue
				}
			}
		}
		if rec.PID <= 0 || rec.StartToken == "" {
			removeProcessLedgerRecord(dir, rec.ID)
			continue
		}
		token, ok := safety.ProcessStartToken(rec.PID)
		if !ok || token != rec.StartToken {
			// Gone, or a recycled PID: never kill on the PID alone.
			removeProcessLedgerRecord(dir, rec.ID)
			continue
		}
		if err := safety.KillProcessGroupByPID(rec.PID); err != nil {
			slog.Warn("orphaned process reap failed", "pid", rec.PID, "err", err)
			continue
		}
		removeProcessLedgerRecord(dir, rec.ID)
		killed = append(killed, rec.PID)
		slog.Warn("reaped a background process an earlier harness left behind",
			"pid", rec.PID, "command", redactForLog(rec.Command), "session", rec.SessionID)
	}
	return killed
}
