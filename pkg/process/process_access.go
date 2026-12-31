// The processes panel's Environment-level aggregation (plan 520): the runners
// of this harness process — the base runner and every pooled project runner —
// read through one snapshot, with stop and log routed by id to the state that
// holds the record. Subagents ride their conversation's runner, so the same
// aggregation covers them. Nothing here reaches across harness processes or
// gateway replicas: the panel's scope is this process only, and the UI says so.
package process

import (
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// DefaultStopReason is the reason a stop from the processes panel records when
// the caller names none.
const DefaultStopReason = "stopped by the user from the processes panel"

// processToolStates is the tool state of every runner this process serves: the
// base runner and the pooled project runners. The pool's slice is taken under
// the pool's own lock and the states are read outside it; a nil environment,
// runner or pool answers nothing. The same state is listed once — the base
// runner is never also a pool entry, but a caller may hand the same state
// twice, and a snapshot must not duplicate a row for it.
func (env *Environment) processToolStates() []*tool.State {
	if env == nil {
		return nil
	}
	var states []*tool.State
	seen := map[*tool.State]bool{}
	add := func(r *run.Runner) {
		if r == nil {
			return
		}
		st := r.Tools()
		if st == nil || seen[st] {
			return
		}
		seen[st] = true
		states = append(states, st)
	}
	add(env.Runner)
	for _, r := range env.RunnerPool().Runners() {
		add(r)
	}
	return states
}

// ListBackgroundProcesses is the processes panel's snapshot for this harness
// process: every running background process across the base runner and the
// pooled project runners, ordered by start time and id and deduplicated by id.
// Only running processes are listed; an exited one stays readable through
// BackgroundProcessLog, never listed.
func (env *Environment) ListBackgroundProcesses() []tool.ProcessInfo {
	var out []tool.ProcessInfo
	seenID := map[int]bool{}
	for _, st := range env.processToolStates() {
		for _, info := range st.BackgroundProcesses() {
			if seenID[info.ID] {
				continue
			}
			seenID[info.ID] = true
			out = append(out, info)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAtMS != out[j].StartedAtMS {
			return out[i].StartedAtMS < out[j].StartedAtMS
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// processChangeListener is one subscriber to background-process changes
// (plan 654). It is a pointer so cancelling can find its own registration:
// two closures are never equal.
type processChangeListener struct {
	fn func()
}

// SubscribeProcessChanges calls fn whenever a background process of this
// harness process starts or exits (plan 654). fn runs on the goroutine that
// changed the registry: it must not block and must not take the tool
// registry's lock. cancel removes it. Mirrors SubscribePeerTree.
func (env *Environment) SubscribeProcessChanges(fn func()) (cancel func()) {
	if env == nil || fn == nil {
		return func() {}
	}
	listener := &processChangeListener{fn: fn}
	env.processChangeMu.Lock()
	env.processChangeListeners = append(env.processChangeListeners, listener)
	env.processChangeMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			env.processChangeMu.Lock()
			defer env.processChangeMu.Unlock()
			kept := env.processChangeListeners[:0]
			for _, entry := range env.processChangeListeners {
				if entry != listener {
					kept = append(kept, entry)
				}
			}
			env.processChangeListeners = kept
		})
	}
}

// notifyProcessChanged is what the tool registry's change hook calls: a copy
// of the listeners under the change lock, each called outside it — a listener
// may take a process snapshot, which locks the registry that called us.
func (env *Environment) notifyProcessChanged() {
	if env == nil {
		return
	}
	env.processChangeMu.Lock()
	listeners := make([]func(), 0, len(env.processChangeListeners))
	for _, entry := range env.processChangeListeners {
		listeners = append(listeners, entry.fn)
	}
	env.processChangeMu.Unlock()
	for _, fn := range listeners {
		fn()
	}
}

// SessionBackgroundProcesses is the chat surface's session-scoped snapshot
// (plan 654): the running processes that belong to one conversation. A
// subagent's processes carry its parent conversation's session id, so the
// filter covers them too. An empty session id answers nothing.
func (env *Environment) SessionBackgroundProcesses(sessionID string) []tool.ProcessInfo {
	sid := strings.TrimSpace(sessionID)
	if env == nil || sid == "" {
		return nil
	}
	var out []tool.ProcessInfo
	for _, info := range env.ListBackgroundProcesses() {
		if info.SessionID == sid {
			out = append(out, info)
		}
	}
	return out
}

// KillBackgroundProcess stops one background process by id, whichever runner of
// this harness process started it: ids are handed out globally by O_EXCL on the
// shared state root, so exactly one state holds the record. A stop that leaves
// the process running answers tool.ErrProcessStillRunning with the snapshot; an
// unknown id answers tool.ErrProcessNotFound.
func (env *Environment) KillBackgroundProcess(id int, reason string) (tool.ProcessInfo, error) {
	if env == nil || id <= 0 {
		return tool.ProcessInfo{}, tool.ErrProcessNotFound
	}
	if strings.TrimSpace(reason) == "" {
		reason = DefaultStopReason
	}
	for _, st := range env.processToolStates() {
		info, err := st.KillBackgroundProcess(id, reason)
		if errors.Is(err, tool.ErrProcessNotFound) {
			continue
		}
		return info, err
	}
	return tool.ProcessInfo{}, tool.ErrProcessNotFound
}

// BackgroundProcessLog reads the bounded log tail of one background process by
// id, routed to the state that holds the record. The process may be running or
// already exited.
func (env *Environment) BackgroundProcessLog(id, maxLines int) (tool.ProcessLogView, error) {
	if env == nil || id <= 0 {
		return tool.ProcessLogView{}, tool.ErrProcessNotFound
	}
	for _, st := range env.processToolStates() {
		view, err := st.BackgroundProcessLog(id, maxLines)
		if errors.Is(err, tool.ErrProcessNotFound) {
			continue
		}
		return view, err
	}
	return tool.ProcessLogView{}, tool.ErrProcessNotFound
}
