// The processes panel's engine accessors (plan 520): the running-only snapshot
// the panel lists, the one stop helper every entry point shares (the model's
// kill, the panel's stop and a runner's teardown), and the bounded log view.
// The process registry keeps every record it ever made — `list` still shows the
// history — so nothing here prunes it; the panel simply only reads what is
// running now.
package tool

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	// ProcessLogMaxTailLines is the most lines the log view returns. A deeper
	// read means opening the log file itself; the bound keeps one response
	// small however chatty the process was.
	ProcessLogMaxTailLines = 2000
	// ProcessLogTailBytes bounds what the log view reads from the end of the
	// file (plan 518's 64 KiB window, read through the same seek-tail helper
	// the exit note uses).
	ProcessLogTailBytes = 64 * 1024
)

var (
	// ErrProcessNotFound is the one answer for an id this harness does not
	// hold: one State's registry knows only the processes it started.
	ErrProcessNotFound = errors.New("no background process with that id in this harness")
	// ErrProcessStillRunning answers a stop that could not end the process
	// within the bounded settle. The caller must keep the row and report the
	// process as stopping — never remove it as if the stop succeeded.
	ErrProcessStillRunning = errors.New("the background process is still running after the stop")
)

// ProcessInfo is one background process as the processes panel (TUI, web,
// VS Code) reads it: identity, where it runs, whether it is still running, and
// the reason a stop gave. It carries the facts the model's `process list`
// action already reports, plus the stop reason that action now names too.
type ProcessInfo struct {
	ID          int    `json:"id"`
	PID         int    `json:"pid"`
	Command     string `json:"command"`
	WorkDir     string `json:"work_dir"`
	SessionID   string `json:"session"`
	LogPath     string `json:"log"`
	Running     bool   `json:"running"`
	StartedAtMS int64  `json:"started_ms"`
	ExitCode    int    `json:"exit_code"`
	ExitSignal  int    `json:"exit_signal"`
	LogBytes    int64  `json:"log_bytes"`
	KillReason  string `json:"kill_reason,omitempty"`
}

// ProcessLogView is one process's log tail as the panel shows it: at most
// ProcessLogTailBytes read from the end of the file and at most the requested
// number of lines (clamped to ProcessLogMaxTailLines). Bytes is the whole log's
// size, so a reader knows the tail is not all of it.
type ProcessLogView struct {
	ID        int    `json:"id"`
	Command   string `json:"command"`
	SessionID string `json:"session"`
	LogPath   string `json:"log"`
	Running   bool   `json:"running"`
	Bytes     int64  `json:"bytes"`
	Tail      string `json:"tail"`
	Lines     int    `json:"lines"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
}

// BackgroundProcesses is the processes panel's snapshot: every process this
// State started that is running right now, taken in one locked step so a stop
// landing mid-list is either in it — with the reason that ended it — or gone,
// never half-updated. Exited records stay in the registry for `list`; the
// panel does not show history. Rows are ordered by start time, then id.
func (s *State) BackgroundProcesses() []ProcessInfo {
	if s == nil {
		return nil
	}
	registry := s.processRegistryFor()
	registry.mu.Lock()
	out := make([]ProcessInfo, 0, len(registry.records))
	for _, rec := range registry.records {
		if info := processInfoLocked(rec); info.Running {
			out = append(out, info)
		}
	}
	registry.mu.Unlock()
	// The log size is file I/O: read outside the registry mutex, like reserve
	// reads the directory. The rows' facts are already a consistent snapshot.
	for i := range out {
		out[i].LogBytes = logBytesAt(out[i].LogPath)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAtMS != out[j].StartedAtMS {
			return out[i].StartedAtMS < out[j].StartedAtMS
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SetProcessChangeHook installs fn to run after a process starts or exits
// (plan 654). fn runs outside the registry mutex and must not block or take
// it; a nil fn removes the hook.
func (s *State) SetProcessChangeHook(fn func()) {
	if s == nil {
		return
	}
	r := s.processRegistryFor()
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

// KillBackgroundProcess stops one process this State started on behalf of the
// processes panel. It runs the one stop helper every stop entry point shares
// (killProcessRecord): the exit wake is suppressed, the reason lands under the
// registry lock, the process group is killed and the wait is bounded.
//
// Stopping a process that already exited is the state the caller asked for:
// success with Running false. An id this State never held is ErrProcessNotFound
// (the Environment routes the id across its runners on that answer). A process
// that survives the bounded settle comes back Running true with
// ErrProcessStillRunning — never a success the caller would remove the row for.
func (s *State) KillBackgroundProcess(id int, reason string) (ProcessInfo, error) {
	if s == nil || id <= 0 {
		return ProcessInfo{}, fmt.Errorf("%w: %d", ErrProcessNotFound, id)
	}
	registry := s.processRegistryFor()
	rec, ok := registry.get(id)
	if !ok {
		return ProcessInfo{}, fmt.Errorf("%w: %d", ErrProcessNotFound, id)
	}
	info, err := killProcessRecord(registry, rec, reason)
	info.LogBytes = logBytesAt(info.LogPath)
	return info, err
}

// BackgroundProcessLog reads the bounded tail of one process's log for the
// panel. An exited process the registry still remembers can be read — its log
// is the evidence of what it did — and its view says Running false. The tail
// is bounded by lines (1..ProcessLogMaxTailLines, 200 default) and by bytes
// (ProcessLogTailBytes) together; a missing log file is an empty tail, not an
// error, and a single line longer than the window keeps what the window read.
func (s *State) BackgroundProcessLog(id int, maxLines int) (ProcessLogView, error) {
	if s == nil || id <= 0 {
		return ProcessLogView{}, fmt.Errorf("%w: %d", ErrProcessNotFound, id)
	}
	rec, ok := s.processRegistryFor().get(id)
	if !ok {
		return ProcessLogView{}, fmt.Errorf("%w: %d", ErrProcessNotFound, id)
	}
	return processLogView(rec, maxLines)
}

// processLogView builds the bounded log view of one record. rec's identity
// fields are written once before the record is published; running is read from
// the lock-free handle.
func processLogView(rec *processRecord, maxLines int) (ProcessLogView, error) {
	if maxLines <= 0 {
		maxLines = defaultProcessTail
	}
	if maxLines > ProcessLogMaxTailLines {
		maxLines = ProcessLogMaxTailLines
	}
	view := ProcessLogView{
		ID: rec.id, Command: rec.command, SessionID: rec.sessionID, LogPath: rec.logPath,
		Running: rec.handle != nil && !rec.handle.Exited(),
	}
	window, size, err := readProcessLogTailWindow(rec.logPath, ProcessLogTailBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// The log is gone (an empty state root, or an operator removed
			// it): an empty tail is the answer.
			return view, nil
		}
		return ProcessLogView{}, err
	}
	view.Bytes = size
	text := string(window)
	tail, lines := tailLines(text, maxLines)
	view.Tail = tail
	view.Lines = lines
	view.Truncated = size > ProcessLogTailBytes || countLines(text) > lines
	if view.Truncated {
		view.Note = "this is the tail; read the log file at `log` for the rest"
	}
	return view, nil
}

// killProcessRecord is the one stop helper every entry point shares: the
// model's `process kill`, the panel's stop and a runner's teardown. The order
// is fixed (plan 520):
//
//	suppress/claim → reason under the registry lock → handle.Kill →
//	bounded settle → final snapshot.
//
// Suppressing the exit before the signal lands is what keeps a stop from
// waking a conversation (plan 518): the dispatcher's claim refuses a
// suppressed exit, and a claim that won the race settles first. The signal is
// the process group's (safety.ProcessHandle.Kill), never a bare PID. The wait
// is bounded: a process that ignores the kill leaves Running true and answers
// ErrProcessStillRunning.
func killProcessRecord(registry *processRegistry, rec *processRecord, reason string) (ProcessInfo, error) {
	if registry == nil || rec == nil {
		return ProcessInfo{}, ErrProcessNotFound
	}
	reason = strings.TrimSpace(reason)
	registry.mu.Lock()
	rec.exitSuppressed = true
	if reason != "" {
		rec.killReason = reason
	}
	registry.mu.Unlock()
	if rec.handle != nil && !rec.handle.Exited() {
		if err := rec.handle.Kill(); err != nil {
			return registry.snapshotOf(rec), err
		}
	}
	deadline := time.Now().Add(processKillSettleTimeout)
	for rec.handle != nil && !rec.handle.Exited() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if rec.settled != nil {
		awaitProcessSettled(rec, processKillSettleTimeout)
	}
	info := registry.snapshotOf(rec)
	if info.Running {
		return info, ErrProcessStillRunning
	}
	return info, nil
}

// snapshotOf is one record's ProcessInfo as the registry holds it now. Read
// under the registry mutex, so a stop's reason and the exit state land in one
// step for every reader.
func (r *processRegistry) snapshotOf(rec *processRecord) ProcessInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return processInfoLocked(rec)
}

// snapshotAll is every record's ProcessInfo, oldest first: `list` reads the
// same locked snapshot the panel does, so the kill reason a stop writes is
// never read half-updated alongside the running state.
func (r *processRegistry) snapshotAll() []ProcessInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ProcessInfo, 0, len(r.records))
	for _, rec := range r.records {
		out = append(out, processInfoLocked(rec))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// processInfoLocked fills one record's ProcessInfo. Caller holds the registry
// mutex: killReason and the exit state are settled there. The handle's own
// methods take only its own lock, never the registry's.
func processInfoLocked(rec *processRecord) ProcessInfo {
	info := ProcessInfo{
		ID: rec.id, Command: rec.command, WorkDir: rec.workDir, SessionID: rec.sessionID,
		LogPath: rec.logPath, StartedAtMS: rec.startedAt.UnixMilli(), KillReason: rec.killReason,
	}
	if rec.handle != nil {
		info.PID = rec.handle.PID()
		info.Running = !rec.handle.Exited()
		res, _ := rec.handle.Result()
		info.ExitCode = res.ExitCode
		info.ExitSignal = res.ExitSignal
	}
	return info
}

// logBytesAt is the current size of a log file, 0 when it cannot be stat'ed.
func logBytesAt(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}
