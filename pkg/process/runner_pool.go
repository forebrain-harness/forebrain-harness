// The project runner pool: one Runner per (primary agent × project), so the
// things that hang off a Runner — the effective MCP list, project skills, the
// permission snapshot, the sandbox's view of it — can differ per project the
// way they already differ per agent.
//
// The TUI needs none of this: its launch project is the process's, and its
// one Runner is the pool's base entry. The gateway serves sessions in many
// projects with one process, so it resolves the Runner through the pool
// instead of holding a single one.
//
// Freezing rules, all derived from the session-freeze contract:
//
//   - A session is bound to a pool entry the first time it resolves a Runner.
//     A project edit afterwards creates a new entry for new sessions; the
//     bound session keeps the old one, so its instructions, memory scope and
//     MCP list do not move mid-session.
//   - A session freezes its project's type when it is born
//     (fb_sessions.project_type), and entries are keyed by that frozen type,
//     not the project's current one: a type edit creates a new generation for
//     new sessions only, and after a restart the session still resolves by its
//     birth type, so the prompt and tool table never drift under it.
//   - Each entry snapshots the project row it was built from and serves
//     per-session instruction snapshots from that copy.
//   - Eviction closes the entry's Runner — an evicted Runner's servers must not
//     keep running as orphans — and only ever evicts an entry none of whose
//     sessions is still live, because re-resolving a live session would hand it
//     a fresh tool table mid-conversation. Live means the session row has been
//     written within runnerPoolSessionEviction: a turn touches its session's
//     updated_at, so "recently talked to" is exactly what that column records,
//     and a session whose conversation has gone quiet for the threshold has no
//     provider cache prefix left to preserve — the thing the freeze protects
//     no longer exists.
//   - Between the last turn and eviction there is a gentler step: an entry that
//     goes unresolved for a while has its MCP connections released (they grow
//     back on the next request) while the entry, its runner and its frozen tool
//     table all stay, so an active conversation never notices and the subprocess
//     count does not grow without end.
package process

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// DefaultProjectRunnerPoolSize bounds how many project runners stay live.
// Each holds MCP sessions, so the bound exists to keep subprocess count
// finite; the base (no-project) runner is not counted.
const DefaultProjectRunnerPoolSize = 8

// RunnerPool serves the Runner a session should run on.
type RunnerPool struct {
	env *Environment
	max int

	mu sync.Mutex
	// entries is keyed by agentID + "\x00" + projectID + "\x00" + updatedAt,
	// so an edited project yields a fresh entry while sessions bound to the
	// old one keep it.
	entries map[string]*poolEntry
	// sessions binds sessionID → entry key, recorded at first resolution.
	sessions map[string]string
	// lru orders entries oldest-used first for eviction.
	lru []*poolEntry
	// stale holds entries invalidated by a scoped RebindAgent that could not
	// be closed immediately (bound to a session or running a turn). They are
	// detached from p.entries and p.sessions so no new resolution reaches them,
	// and are closed only once their runner is idle (or at pool Close).
	stale []*poolEntry
	// sweepMu guards sweepStop, the channel that ends the idle sweeper.
	sweepMu   sync.Mutex
	sweepStop chan struct{}
	// releaseIdleMCP is the call the sweeper makes on an idle entry's runner.
	// Production leaves it nil, which means the real call; tests substitute a
	// recorder so the sweeper can be observed without standing a real MCP
	// child up. Nil-safe by construction, never read without checking.
	releaseIdleMCP func(*run.Runner) bool
}

// The idle release's two clocks.
//
// An entry is a candidate when nobody resolved through it for
// runnerPoolIdleRelease; the runner underneath must additionally have run no
// foreground turn for runnerPoolForegroundSettle, so a long turn whose session
// stopped resolving mid-flight (a tool call that takes minutes, a subagent)
// cannot have its connections pulled out from under it. Both are vars rather
// than consts so a test can shrink them instead of sleeping in real time.
var (
	// runnerPoolSweepInterval is how often the sweeper looks. It is a floor on
	// nothing — release can only ever happen at or after the idle threshold,
	// and the interval only decides how promptly that is noticed.
	runnerPoolSweepInterval = time.Minute
	// runnerPoolIdleRelease is how long an entry goes unresolved before its
	// runner's MCP connections are worth giving back. Long enough that a
	// human-paced conversation (each turn re-resolving) never touches it;
	// short enough that a project visited this morning is not still holding a
	// child process tonight.
	runnerPoolIdleRelease = 30 * time.Minute
	// runnerPoolForegroundSettle is the quiet period the runner itself must
	// observe, measured from the end of its last foreground turn.
	runnerPoolForegroundSettle = time.Minute
	// runnerPoolSessionEviction is how long a session must have been quiet
	// before the entry it is bound to may be evicted. Hardcoded rather than
	// configurable: it is not a preference, it is the point at which the cache
	// prefix the freeze protects has already expired on the provider's side,
	// and exposing it would invite tuning it into a mid-conversation runner
	// swap. A var only so a test can shrink it.
	runnerPoolSessionEviction = 24 * time.Hour
)

type poolEntry struct {
	key     string
	agentID string
	stale   bool
	runner  *run.Runner
	project state.Project
	// cfgLaunch is the launch-project trust decision this entry's sandbox and
	// approval policy are derived from. For an ordinary project runner it is the
	// project's own context; for the primary agent's workshop entry it is the
	// (trusted) context of forebrain's own skill directory. It is retained so a
	// config reload re-derives each entry's effective config from its own trust,
	// not the base runner's.
	cfgLaunch safety.ProjectContext
	// lsp is this project's view of the environment's language-server pool.
	lsp *lsp.Manager
	// instructions freezes per-session project instructions.
	insMu        sync.Mutex
	instructions map[string]string
	lastUsed     time.Time
}

// RunnerForSessionOnEnv resolves the Runner one session should run on,
// creating the environment's pool on first use. The TUI's sessions belong to
// the launch directory's project, so their turns run on that project's
// runner; the base Runner only answers agent-level reads (status, slash
// commands, rosters), which are the same on any runner of the agent.
func (env *Environment) RunnerForSession(ctx context.Context, sessionID string) *run.Runner {
	if env == nil {
		return nil
	}
	if env.SQL == nil || env.deps().SessionStore == nil {
		return env.Runner
	}
	env.poolOnce.Do(func() {
		env.pool = NewRunnerPool(env, 0)
	})
	if env.pool == nil {
		return env.Runner
	}
	return env.pool.RunnerForSession(ctx, sessionID)
}

// BoundRunnerForSession answers what RunnerForTurn would pick for this
// session without building anything: the pooled project runner once the first
// turn has created it, the base Runner for a conversation with no project.
// ok is false while the conversation's project runner does not exist yet, so
// a read can resolve the model from the configuration instead of guessing.
func (env *Environment) BoundRunnerForSession(ctx context.Context, sessionID string) (*run.Runner, bool) {
	if env == nil {
		return nil, false
	}
	if env.SQL == nil || env.deps().SessionStore == nil {
		return env.Runner, env.Runner != nil
	}
	env.poolOnce.Do(func() {
		env.pool = NewRunnerPool(env, 0)
	})
	if env.pool == nil {
		return env.Runner, env.Runner != nil
	}
	return env.pool.BoundRunnerForSession(ctx, sessionID)
}

// BindConversation binds sessionID to projectID ahead of its first turn and
// returns the project's runner, building it — and so starting its MCP servers
// — when it does not exist yet. It is how a surface that opens a conversation
// before anything is said gets that conversation's runtime up front.
func (env *Environment) BindConversation(ctx context.Context, sessionID, projectID string) (*run.Runner, error) {
	if env == nil {
		return nil, nil
	}
	if env.SQL == nil {
		// No project registry: a harness with no project concept has only its
		// own runner.
		return env.Runner, nil
	}
	env.EnsureRunnerPool()
	if err := env.pool.BindSession(ctx, sessionID, projectID); err != nil {
		return nil, err
	}
	r, ok := env.BoundRunnerForSession(ctx, sessionID)
	if !ok || r == nil {
		return nil, fmt.Errorf("runner pool: session %s has no runner after binding", sessionID)
	}
	return r, nil
}

// ProjectLaunchContext resolves a registered project's launch context the way
// its type needs (owner 2026-11-25): a batch project carries no trust decision
// and needs none — its tasks run unattended on the project's skills, MCP
// servers and rules — so it reads as trusted without a record. Any other
// project reads its recorded decision. Callers freeze the result, as every
// launch context is. A context that did not resolve is never trusted.
func ProjectLaunchContext(home string, project state.Project) (safety.ProjectContext, error) {
	launch, err := safety.ResolveRegisteredContext(home, project.Root)
	if err != nil {
		return launch, err
	}
	if state.NormalizeProjectType(project.ProjectType) == state.ProjectTypeBatch {
		launch.TrustLevel = safety.LevelTrusted
	}
	return launch, nil
}

// RebindConversation binds sessionID to projectID again, dropping the binding it
// already holds. It is for a conversation that has no session row yet: an
// earlier binding followed the project's type at that moment, and a type edit
// since makes that pre-resolution stale — the row its first turn writes freezes
// the project's current type, so the runner has to be that type's as well.
// Call it only for such a conversation: a conversation that has a row is meant to
// keep the entry it is bound to.
func (env *Environment) RebindConversation(ctx context.Context, sessionID, projectID string) (*run.Runner, error) {
	if env == nil {
		return nil, nil
	}
	if env.SQL == nil {
		return env.Runner, nil
	}
	env.EnsureRunnerPool()
	// Dropping the stale pre-resolution first: BindSession resolves to the
	// entry the project's current type picks, and a binding left in place
	// would be answered from it (entryForSession returns a bound entry
	// before it looks at the project).
	_ = env.pool.BindSession(ctx, sessionID, "")
	return env.BindConversation(ctx, sessionID, projectID)
}

// ErrSessionHasNoProject reports a turn that cannot start: its conversation
// belongs to no project, and this process has none of its own to run it on.
var ErrSessionHasNoProject = errors.New("session has no project")

// ErrSessionDirectoryMissing reports a turn whose conversation's project root
// no longer exists on disk, so there is nowhere to run it.
type ErrSessionDirectoryMissing struct {
	Dir string
}

func (e ErrSessionDirectoryMissing) Error() string {
	return "session directory missing: " + strings.TrimSpace(e.Dir)
}

// RunnerForTurn resolves the Runner one turn must start on. It is the entry
// point every surface begins a turn through; RunnerForSession stays for
// agent-level reads (status, slash commands, rosters), which are the same on
// any runner of the agent.
//
// A turn belongs to a conversation, and R1 says a conversation runs on its
// project's runner. So RunnerForTurn does not fall back to the base runner for
// a conversation that HAS a project: a project runner that cannot be built, or
// whose project directory is gone, is refused with an error the caller reports
// rather than silently running on a sandbox derived from the wrong directory.
// The fallbacks it does keep are the ones a process that IS a project needs:
// no registry at all, or a project-less conversation in a process whose own
// launch directory is its project (the interactive surface). A gateway process
// — started with no project of its own (R4) — refuses a project-less
// conversation outright. The one project-less conversation that may always run
// is a primary-agent workshop task, on the agent's own workshop runner.
func (env *Environment) RunnerForTurn(ctx context.Context, sessionID string) (*run.Runner, error) {
	if env == nil {
		return nil, ErrSessionHasNoProject
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, ErrSessionHasNoProject
	}
	if env.SQL == nil || env.deps().SessionStore == nil {
		// No project registry to resolve against: there is no project concept
		// in this process, so the conversation runs on its own runner, exactly
		// as RunnerForSession answers. A served gateway always has the registry.
		return env.Runner, nil
	}
	env.poolOnce.Do(func() {
		env.pool = NewRunnerPool(env, 0)
	})
	if env.pool == nil {
		return nil, ErrSessionHasNoProject
	}
	return env.pool.RunnerForTurn(ctx, sessionID)
}

// RunnerPool exposes the environment's pool for surfaces that need more than
// the per-session runner (binding a new session, tearing down on an agent
// switch). Nil when it has not been created yet.
func (env *Environment) RunnerPool() *RunnerPool {
	if env == nil {
		return nil
	}
	return env.pool
}

// EnsureRunnerPool builds the pool eagerly. The gateway does this at startup
// so the first project session does not pay the build cost, and so a broken
// project configuration surfaces at startup rather than mid-conversation.
func (env *Environment) EnsureRunnerPool() {
	if env == nil || env.SQL == nil {
		return
	}
	env.poolOnce.Do(func() {
		env.pool = NewRunnerPool(env, 0)
	})
}

// CloseRunnerPool tears down the pool's runners. Called on process shutdown only.
func (env *Environment) CloseRunnerPool() {
	if env == nil {
		return
	}
	if p := env.pool; p != nil {
		p.Close()
	}
}

// NewRunnerPool builds the pool over one environment. max <= 0 means the
// default bound.
func NewRunnerPool(env *Environment, max int) *RunnerPool {
	if env == nil {
		return nil
	}
	if max <= 0 {
		max = DefaultProjectRunnerPoolSize
	}
	p := &RunnerPool{
		env:      env,
		max:      max,
		entries:  make(map[string]*poolEntry),
		sessions: make(map[string]string),
	}
	p.startSweep()
	return p
}

func (p *RunnerPool) tenantIDFor(ctx context.Context, sessionID string) string {
	if p == nil || p.env == nil {
		return ""
	}
	return p.env.tenantIDForSession(ctx, sessionID)
}

func (p *RunnerPool) projectsFor(tenantID string) *state.ProjectStore {
	if p == nil || p.env == nil {
		return nil
	}
	return p.env.tenantStoreRuntime(tenantID).ProjectStore
}

// startSweep runs the idle sweeper: every interval it releases the MCP
// connections of entries nobody has resolved through lately. Idempotent, so
// re-arming after a RebindAgent's teardown cannot start a second goroutine.
//
// The sweeper stops on Close — the pool's entries are gone by then — and is
// restarted by RebindAgent, which is a teardown-and-continue rather than an
// end: the pool object itself is reused for the next agent's entries.
func (p *RunnerPool) startSweep() {
	if p == nil {
		return
	}
	p.sweepMu.Lock()
	defer p.sweepMu.Unlock()
	if p.sweepStop != nil {
		return
	}
	stop := make(chan struct{})
	p.sweepStop = stop
	go func() {
		ticker := time.NewTicker(runnerPoolSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				p.sweepIdleEntries(time.Now())
				// Eviction and state cleanup are teardowns, not the tick's
				// siblings: give them their own context so a slow store read
				// cannot borrow the sweep's lifetime decisions, and its own
				// bound so a stuck query cannot stack up behind the ticker.
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				p.evictStaleEntries(ctx, time.Now())
				p.sweepToolState(ctx, time.Now())
				p.closeIdleRetiredEntries(time.Now())
				cancel()
			}
		}
	}()
}

// stopSweep ends the idle sweeper. Safe to call more than once and on a pool
// that never started one.
func (p *RunnerPool) stopSweep() {
	if p == nil {
		return
	}
	p.sweepMu.Lock()
	defer p.sweepMu.Unlock()
	if p.sweepStop != nil {
		close(p.sweepStop)
		p.sweepStop = nil
	}
}

// sweepIdleEntries releases the MCP connections of every entry that has gone
// unresolved past the idle threshold.
//
// The entries are only selected under the lock; the release happens outside it,
// because tearing a stdio connection down waits out the spec's terminate
// sequence and one slow server must not hold up every session trying to resolve
// a runner. Selection is by lastUsed alone — the runner's own quiet period is
// checked inside the release, where a load still in flight or a turn still
// running answers "no" for itself.
//
// Releasing is not eviction: the entry, its runner and its frozen tool table
// all stay, so a session bound to it keeps resolving to exactly what it always
// did. Only the resource nobody was using goes back.
func (p *RunnerPool) sweepIdleEntries(now time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	var idle []*poolEntry
	for _, entry := range p.entries {
		if entry == nil || entry.runner == nil {
			continue
		}
		if now.Sub(entry.lastUsed) < runnerPoolIdleRelease {
			continue
		}
		idle = append(idle, entry)
	}
	p.mu.Unlock()
	// The release hook is read under its own lock rather than the pool's: a
	// test substituting a recorder does so on a live pool, whose background
	// sweeper may be mid-sweep.
	p.sweepMu.Lock()
	release := p.releaseIdleMCP
	p.sweepMu.Unlock()
	for _, entry := range idle {
		if release != nil {
			_ = release(entry.runner)
		} else {
			entry.runner.MCPStartup().ReleaseIdleConnections(runnerPoolForegroundSettle)
		}
		// Nil-safe: ReleaseIdle on a nil *Manager does not dereference it.
		entry.lsp.ReleaseIdle()
	}
}

// evictStaleEntries closes the entries whose every session has gone quiet past
// the eviction threshold, and drops their bindings.
//
// The rule is about liveness, not recency of the entry: an entry survives as
// long as ANY session bound to it talked within runnerPoolSessionEviction, so
// an active session pins its runner however full the pool is — the opposite of
// an LRU, which would evict the busy entry of an unpopular project to make room
// for a popular one. Only when the whole conversation has been quiet past the
// threshold is the entry evictable, because the thing eviction could break —
// the session's frozen tool table matching a live provider cache prefix — has
// already expired on its own by then. A session coming back afterwards resolves
// a fresh entry and pays one MCP startup, which is what resuming a day-old
// conversation costs anyway.
//
// The session facts come from the store, not from the pool's own bookkeeping:
// every turn touches its session row's updated_at, so the database is the one
// place that knows when a conversation last happened. Sessions with no row do
// not veto — a binding whose conversation was never created (or was deleted)
// cannot hold a runner open forever — but the entry's own lastUsed must also be
// past the threshold, which is what keeps a session that resolved through the
// entry but has not spoken yet from losing its runner on its first day.
//
// The query and the close both happen outside the pool lock: one is a database
// round trip and the other waits out MCP teardown, and neither may hold up a
// session resolving its runner. lastUsed is re-checked under the lock before
// the entry is removed, so a resolution that arrived mid-query un-candidates
// the entry instead of being evicted out from under.
func (p *RunnerPool) evictStaleEntries(ctx context.Context, now time.Time) {
	if p == nil || p.env == nil || p.env.SQL == nil {
		return
	}
	p.mu.Lock()
	type candidate struct {
		entry    *poolEntry
		sessions []string
	}
	var candidates []candidate
	for key, entry := range p.entries {
		if entry == nil || entry.runner == nil {
			continue
		}
		if now.Sub(entry.lastUsed) < runnerPoolSessionEviction {
			continue
		}
		var sessions []string
		for sessionID, bound := range p.sessions {
			if bound == key {
				sessions = append(sessions, sessionID)
			}
		}
		candidates = append(candidates, candidate{entry: entry, sessions: sessions})
	}
	p.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	lastActive := make(map[string]int64, 32)
	for _, cand := range candidates {
		if len(cand.sessions) == 0 {
			continue
		}
		ss := p.env.tenantStoreRuntime(cand.entry.agentID).SessionStore
		if ss == nil {
			ss = p.env.deps().SessionStore
		}
		part, err := ss.LastActiveByIDs(ctx, cand.sessions)
		if err != nil {
			slog.Warn("runner pool eviction: read session activity", "err", err)
			return
		}
		for k, v := range part {
			lastActive[k] = v
		}
	}
	p.mu.Lock()
	var evicted []*poolEntry
	for _, cand := range candidates {
		key := cand.entry.key
		current, ok := p.entries[key]
		if !ok || current != cand.entry {
			continue
		}
		if !entryEvictableLocked(current, cand.sessions, lastActive, now) {
			continue
		}
		delete(p.entries, key)
		for i, e := range p.lru {
			if e == current {
				p.lru = append(p.lru[:i], p.lru[i+1:]...)
				break
			}
		}
		for sessionID, bound := range p.sessions {
			if bound == key {
				delete(p.sessions, sessionID)
			}
		}
		evicted = append(evicted, current)
	}
	p.mu.Unlock()
	if len(evicted) == 0 {
		return
	}
	slog.Info("runner pool evicted stale entries", "count", len(evicted))
	closePoolEntries(evicted)
}

// entryEvictableLocked is the eviction rule as one decision. Caller holds
// p.mu and passes the activity map read outside it.
//
// Three things can still save an entry at this point: a resolution arrived
// while the activity was being read (lastUsed moved past the threshold — the
// binding that resolved it stays), a session bound to it talked within the
// threshold (the live pin, however stale the entry), and a turn still running
// on its runner (the connections belong to it). Eviction is what is left.
func entryEvictableLocked(entry *poolEntry, sessions []string, lastActive map[string]int64, now time.Time) bool {
	if entry == nil || entry.runner == nil {
		return false
	}
	if now.Sub(entry.lastUsed) < runnerPoolSessionEviction {
		// Resolved through since the candidate pass: no longer a candidate.
		return false
	}
	cutoff := now.Add(-runnerPoolSessionEviction)
	for _, sessionID := range sessions {
		if updated, ok := lastActive[sessionID]; ok && time.Unix(updated, 0).After(cutoff) {
			return false
		}
	}
	// The runner's own say: a turn in flight on it outranks every clock here.
	return entry.runner.MCPStartup().IdleFor(runnerPoolForegroundSettle)
}

// sweepToolState cleans the per-session and per-path state that has outlived
// the conversation it belonged to, on every runner this process serves: the
// base runner — which carries every project-less session, so leaving it out
// would leak exactly the conversations the pool never sees — and each pooled
// entry's runner.
//
// The liveness fact is the session row again: a turn touches updated_at, so a
// row quiet past the eviction threshold belongs to a conversation whose state
// nothing will read (and whose provider cache is gone anyway), and a session
// with no row never had — or no longer has — a conversation to protect. The
// same threshold as eviction, deliberately: it is one rule about when a
// conversation's leftovers stop mattering, applied everywhere it does.
func (p *RunnerPool) sweepToolState(ctx context.Context, now time.Time) {
	if p == nil || p.env == nil || p.env.SQL == nil {
		return
	}
	p.mu.Lock()
	runners := make([]*run.Runner, 0, len(p.entries)+1)
	if p.env.Runner != nil {
		runners = append(runners, p.env.Runner)
	}
	for _, entry := range p.entries {
		if entry != nil && entry.runner != nil {
			runners = append(runners, entry.runner)
		}
	}
	p.mu.Unlock()
	for _, runner := range runners {
		st := runner.Tools()
		if st == nil {
			continue
		}
		ids := st.SessionIDs()
		if len(ids) > 0 {
			ss := runner.SessionStore
			if ss == nil {
				ss = p.env.deps().SessionStore
			}
			if ss == nil {
				continue
			}
			lastActive, err := ss.LastActiveByIDs(ctx, ids)
			if err != nil {
				slog.Warn("runner pool state sweep: read session activity", "err", err)
				continue
			}
			cutoff := now.Add(-runnerPoolSessionEviction)
			var quiet []string
			for _, sid := range ids {
				if updated, ok := lastActive[sid]; !ok || !time.Unix(updated, 0).After(cutoff) {
					quiet = append(quiet, sid)
				}
			}
			if dropped := st.DropSessions(quiet); dropped > 0 {
				slog.Debug("tool state dropped quiet sessions", "count", dropped)
			}
		}
		st.TrimRunKeyed(runnerPoolSessionEviction)
		st.TrimStaleReadStates(runnerPoolSessionEviction)
	}
}

// RunnerForSession resolves the Runner one session runs on. Sessions without
// a project — channel conversations, the base webchat — run on the
// environment's own Runner, exactly as before the pool existed.
func (p *RunnerPool) RunnerForSession(ctx context.Context, sessionID string) *run.Runner {
	if p == nil || p.env == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	tenantID := p.tenantIDFor(ctx, sessionID)
	t := p.env.Tenant(tenantID)
	base := t.BaseRunner
	if base == nil {
		base = p.env.Runner
	}
	projects := t.ProjectStore
	if sessionID == "" || projects == nil {
		return base
	}
	project, ok, err := projects.ProjectForSession(ctx, sessionID)
	if err != nil || !ok {
		return base
	}
	entry, err := p.entryForSession(ctx, sessionID, project, tenantID)
	if err != nil || entry == nil {
		return base
	}
	return entry.runner
}

// BoundRunnerForSession reports the Runner this session's next turn will use
// without creating one: the pooled entry of the session's project when that
// entry already exists, the base runner for a conversation with no project —
// the same runner RunnerForTurn returns for it in a process that serves its
// own launch project. ok is false when the conversation has a project whose
// runner the first turn will build, so a caller that must answer now has to
// resolve the model from the configuration instead.
//
// It exists so a read ("what model does this conversation run on") can answer
// with the runner the turn actually uses, instead of the base runner's
// startup pin. It deliberately does not touch the LRU, the session bindings or
// the entry bookkeeping: a read must not change what the pool holds.
func (p *RunnerPool) BoundRunnerForSession(ctx context.Context, sessionID string) (*run.Runner, bool) {
	if p == nil || p.env == nil {
		return nil, false
	}
	sessionID = strings.TrimSpace(sessionID)
	tenantID := p.tenantIDFor(ctx, sessionID)
	t := p.env.Tenant(tenantID)
	base := t.BaseRunner
	if base == nil {
		base = p.env.Runner
	}
	projects := t.ProjectStore
	if sessionID == "" || projects == nil {
		return base, base != nil
	}
	// A session bound ahead of its first turn (BindSession) has no row yet;
	// the binding itself is the answer (unless its entry went stale).
	p.mu.Lock()
	if key, ok := p.sessions[sessionID]; ok {
		if entry := p.entries[key]; entry != nil && !entry.stale && entry.runner != nil {
			p.mu.Unlock()
			return entry.runner, true
		}
	}
	p.mu.Unlock()
	project, ok, err := projects.ProjectForSession(ctx, sessionID)
	if err != nil || !ok {
		return base, base != nil
	}
	project = p.withSessionType(ctx, sessionID, project, tenantID)
	key := poolKey(tenantID, project)
	p.mu.Lock()
	entry := p.entries[key]
	p.mu.Unlock()
	if entry == nil || entry.runner == nil || entry.stale {
		return nil, false
	}
	return entry.runner, true
}

// RunnerForTurn resolves the Runner one conversation's turn must run on,
// creating it if necessary. It never falls back to the base runner for a
// conversation with a project — a project runner that cannot be built is
// reported, not papered over with the wrong sandbox.
func (p *RunnerPool) RunnerForTurn(ctx context.Context, sessionID string) (*run.Runner, error) {
	if p == nil || p.env == nil {
		return nil, ErrSessionHasNoProject
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, ErrSessionHasNoProject
	}
	tenantID := p.tenantIDFor(ctx, sessionID)
	t := p.env.Tenant(tenantID)
	projects := t.ProjectStore
	base := t.BaseRunner
	if base == nil {
		base = p.env.Runner
	}
	if projects == nil {
		if !p.env.noLaunchProject && base != nil {
			return base, nil
		}
		return nil, ErrSessionHasNoProject
	}
	project, ok, err := projects.ProjectForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if ok {
		if _, statErr := os.Stat(strings.TrimSpace(project.Root)); statErr != nil {
			return nil, ErrSessionDirectoryMissing{Dir: project.Root}
		}
		entry, berr := p.entryForSession(ctx, sessionID, project, tenantID)
		if berr != nil {
			return nil, berr
		}
		if entry == nil || entry.runner == nil {
			return nil, ErrSessionHasNoProject
		}
		return entry.runner, nil
	}
	// No project row: workshop tasks run on their tenant's workshop entry.
	source, serr := p.sessionSource(ctx, sessionID, tenantID)
	if serr != nil {
		return nil, serr
	}
	if strings.EqualFold(strings.TrimSpace(source), state.SessionSourceWorkshop) {
		entry, werr := p.workshopEntry(ctx, sessionID, tenantID)
		if werr != nil {
			return nil, werr
		}
		return entry.runner, nil
	}
	if !p.env.noLaunchProject {
		// Interactive surface project-less conversations run on their own
		// tenant's base runner (never another tenant's active base runner).
		return base, nil
	}
	// External agent WS conversations are born with source "agentws"
	// and Cwd = tenant workspace; they run on the tenant's base runner.
	if strings.EqualFold(strings.TrimSpace(source), "agentws") && base != nil {
		return base, nil
	}
	return nil, ErrSessionHasNoProject
}

// sessionSourceSQL reads one conversation's purpose, under its tenant.
var sessionSourceSQL = dbx.SQL{
	SQLite:   `SELECT source FROM fb_sessions WHERE id=? AND agent_id=?`,
	MySQL:    `SELECT source FROM fb_sessions WHERE id=? AND agent_id=?`,
	Postgres: `SELECT source FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
}

// sessionSource reads one conversation's purpose (fb_sessions.source). It is
// empty for an ordinary conversation, "workshop" for a primary-agent workshop
// task, "cron" for a scheduled fire. The project store owns the session table's
// project binding but exposes no single-row source read, and the pool needs this
// one fact (whether to route a project-less session to the workshop runner), so
// it is read here under the same agent scope every other pool read uses.
func (p *RunnerPool) sessionSource(ctx context.Context, sessionID string, tenantIDOpt ...string) (string, error) {
	if p == nil || p.env == nil || p.env.SQL == nil {
		return "", nil
	}
	agentID := ""
	if len(tenantIDOpt) > 0 {
		agentID = strings.TrimSpace(tenantIDOpt[0])
	}
	if agentID == "" {
		agentID = p.tenantIDFor(ctx, sessionID)
	}
	var source sql.NullString
	err := p.env.SQL.QueryRowContext(ctx, sessionSourceSQL.For(dbx.DialectOf(p.env.SQL)),
		strings.TrimSpace(sessionID), agentID).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !source.Valid {
		return "", nil
	}
	return source.String, nil
}

// workshopEntry resolves the primary agent's single workshop entry: one entry
// per agent, keyed separately from every project, whose runner serves
// project-less workshop conversations. It is built with an empty project
// context (no project MCP/LSP/skills) rooted at the agent's own skill
// directory, so the model can read and edit the skills it is working on.
func (p *RunnerPool) workshopEntry(ctx context.Context, sessionID string, tenantID string) (*poolEntry, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = p.tenantIDFor(ctx, sessionID)
	}
	key := workshopPoolKey(tenantID)
	p.mu.Lock()
	if entry, ok := p.entries[key]; ok && entry != nil && !entry.stale {
		p.sessions[strings.TrimSpace(sessionID)] = key
		entry.touchLocked()
		p.mu.Unlock()
		return entry, nil
	}
	p.mu.Unlock()
	t := p.env.Tenant(tenantID)
	agentWorkspace := strings.TrimSpace(t.Summary.WorkspaceRoot)
	if agentWorkspace == "" {
		return nil, ErrSessionHasNoProject
	}
	skillsDir := filepath.Join(agentWorkspace, "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		return nil, fmt.Errorf("runner pool: prepare workshop directory: %w", err)
	}
	p.mu.Lock()
	if entry, ok := p.entries[key]; ok && entry != nil && !entry.stale {
		p.sessions[strings.TrimSpace(sessionID)] = key
		entry.touchLocked()
		p.mu.Unlock()
		return entry, nil
	}
	entry, err := p.buildEntryLocked(ctx, state.Project{Root: skillsDir}, true, tenantID)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.entries[key] = entry
	p.lru = append(p.lru, entry)
	p.sessions[strings.TrimSpace(sessionID)] = key
	evicted := p.evictLocked()
	p.mu.Unlock()
	closePoolEntries(evicted)
	return entry, nil
}

func (p *RunnerPool) entryForSession(ctx context.Context, sessionID string, project state.Project, tenantID string) (*poolEntry, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = p.tenantIDFor(ctx, sessionID)
	}
	project = p.withSessionType(ctx, sessionID, project, tenantID)
	p.mu.Lock()
	if bound, ok := p.sessions[sessionID]; ok {
		if entry, ok := p.entries[bound]; ok && entry != nil && !entry.stale && entry.runner != nil {
			entry.touchLocked()
			p.mu.Unlock()
			return entry, nil
		}
		delete(p.sessions, sessionID)
	}
	key := poolKey(tenantID, project)
	entry, ok := p.entries[key]
	if !ok || entry == nil || entry.stale {
		var err error
		entry, err = p.buildEntryLocked(ctx, project, false, tenantID)
		if err != nil {
			p.mu.Unlock()
			return nil, err
		}
		entry.key = key
		p.entries[key] = entry
		p.lru = append(p.lru, entry)
	}
	p.sessions[sessionID] = key
	entry.touchLocked()
	evicted := p.evictLocked()
	p.mu.Unlock()
	// Closing a runner tears down its MCP sessions, and a stdio session's close
	// waits out the spec's terminate sequence: that must not happen under the
	// pool lock, or one unresponsive server would hold up every session trying
	// to resolve a runner.
	closePoolEntries(evicted)
	return entry, nil
}

// poolKey identifies one runner generation: the agent, the project, and a
// fingerprint of the fields a runner freezes (instructions, memory scope,
// resource access, identity). UpdatedAt alone is too coarse — two edits in
// the same second would silently share a generation — so the content itself
// is hashed. A session bound to an older generation keeps it; a new session
// after any edit resolves to the fresh one. The project type joins the
// fingerprint as the type the session froze at birth (see withSessionType),
// so a type edit is another generation, not a silent reuse.
func poolKey(agentID string, project state.Project) string {
	body := strings.Join([]string{
		strings.TrimSpace(project.ID),
		strings.TrimSpace(project.Name),
		strings.TrimSpace(project.Root),
		strings.TrimSpace(project.ProjectKey),
		strings.TrimSpace(project.Instructions),
		state.NormalizeProjectMemoryScope(project.MemoryScope),
		fmt.Sprintf("%t", project.ResourceAccess),
		fmt.Sprintf("%d", project.UpdatedAt),
		state.NormalizeProjectType(project.ProjectType),
		fmt.Sprintf("%t", project.BatchSandbox),
	}, "\x1f")
	sum := sha256.Sum256([]byte(body))
	return strings.TrimSpace(agentID) + "\x00" + strings.TrimSpace(project.ID) + "\x00" + hex.EncodeToString(sum[:])
}

// withSessionType returns project with ProjectType replaced by the type the
// session was born with. A conversation keeps its birth type across project
// edits and process restarts, so the entry it resolves to is chosen by that
// type, never by the project's current one.
//
// A session that has no row yet keeps the project's current type, because that
// is the type it is about to freeze when it is born: the birth reads the same
// project row. A surface binds the conversation before its first turn, which
// is what creates the row, so reading a missing row as anything else would run
// that first turn under a type the conversation never had.
func (p *RunnerPool) withSessionType(ctx context.Context, sessionID string, project state.Project, tenantID string) state.Project {
	projects := p.projectsFor(tenantID)
	if p == nil || projects == nil || strings.TrimSpace(sessionID) == "" {
		return project
	}
	t, found, err := projects.SessionProjectTypeKnown(ctx, sessionID)
	if err != nil || !found {
		return project
	}
	project.ProjectType = t
	return project
}

func (e *poolEntry) touchLocked() {
	e.lastUsed = time.Now()
}

// evictLocked drops the least-recently-used entries beyond the bound and
// returns them for the caller to close outside the lock.
//
// An entry a session is still bound to is never evicted. Evicting one makes
// that session re-resolve on its next turn, and re-resolving builds a fresh
// Runner whose MCP servers start from scratch — so the session's tool table,
// and the prompt prefix derived from it, would change mid-conversation. That is
// exactly the freeze the pool exists to protect, and it gets worse, not better,
// when a server is slow or failing. When every entry is bound the pool stays
// over its soft bound and says so.
func (p *RunnerPool) evictLocked() []*poolEntry {
	var evicted []*poolEntry
	scanned := 0
	for len(p.lru) > p.max && scanned < len(p.lru) {
		oldest := p.lru[0]
		if p.entryBoundLocked(oldest.key) {
			// Hold it: rotate to the back of the LRU order and consider the
			// next one, so a bound entry cannot pin the scan.
			p.lru = append(p.lru[1:], oldest)
			scanned++
			continue
		}
		p.lru = p.lru[1:]
		delete(p.entries, oldest.key)
		evicted = append(evicted, oldest)
		scanned = 0
	}
	if len(p.lru) > p.max {
		slog.Info("runner pool is over its soft bound: every entry is bound to a session",
			"entries", len(p.lru), "max", p.max)
	}
	return evicted
}

// entryBoundLocked reports whether any session still resolves through this
// entry. Caller holds p.mu.
func (p *RunnerPool) entryBoundLocked(key string) bool {
	if strings.TrimSpace(key) == "" {
		return false
	}
	for _, bound := range p.sessions {
		if bound == key {
			return true
		}
	}
	return false
}

// closePoolEntries closes evicted runners in parallel and outside the pool
// lock, with a total deadline: each close waits on that runner's MCP children,
// and one that ignores its cancellation must not hold up the pool. Each
// entry's language-server view is released after its runner: the manager
// itself does not block.
func closePoolEntries(entries []*poolEntry) {
	var closing []*run.Runner
	var managers []*lsp.Manager
	for _, entry := range entries {
		if entry == nil || entry.runner == nil {
			continue
		}
		closing = append(closing, entry.runner)
		if entry.lsp != nil {
			managers = append(managers, entry.lsp)
		}
	}
	if len(closing) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for _, runner := range closing {
			wg.Add(1)
			go func(r *run.Runner) {
				defer wg.Done()
				_ = r.Close()
			}(runner)
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(runnerPoolCloseDeadline):
		slog.Warn("runner pool close timed out", "runners", len(closing))
	}
	for _, m := range managers {
		m.Close()
	}
}

// runnerPoolCloseDeadline bounds how long the pool waits for its runners to
// shut down. Every connection a closing runner holds goes with its own MCP
// cancellation, so exceeding this means a server or transport ignored it.
const runnerPoolCloseDeadline = 20 * time.Second

// buildEntryLocked assembles one project runner. Caller holds p.mu. A workshop
// entry is the primary agent's own skill directory: it has no project row, no
// project MCP/LSP/skills, and its config is derived as trusted (forebrain's own
// directory), so it shares this branch with the ordinary per-project build.
func (p *RunnerPool) buildEntryLocked(ctx context.Context, project state.Project, workshop bool, tenantID string) (*poolEntry, error) {
	env := p.env
	baseDeps := env.Deps
	if baseDeps == nil || baseDeps.Config() == nil {
		return nil, fmt.Errorf("runner pool: environment has no config")
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = env.ActiveTenantID()
	}
	t := env.Tenant(tenantID)
	var launch, cfgLaunch safety.ProjectContext
	if workshop {
		cfgLaunch = safety.ProjectContext{TrustLevel: safety.LevelTrusted}
	} else {
		resolved, err := ProjectLaunchContext(env.Root, project)
		if err != nil {
			return nil, fmt.Errorf("runner pool: resolve project %s: %w", project.Root, err)
		}
		launch = resolved
		cfgLaunch = resolved
	}
	agentWorkspace := strings.TrimSpace(t.Summary.WorkspaceRoot)
	if agentWorkspace == "" {
		agentWorkspace = strings.TrimSpace(baseDeps.WorkspaceRoot)
	}
	cfg := baseDeps.Config()
	mcpRes := ResolveSessionMCP(env.Root, agentWorkspace, cfg.Agents, tenantID, launch)
	frozenProject := project
	frozenServers := mcpRes.Servers
	frozenAgentWorkspace := agentWorkspace
	entry := &poolEntry{
		project:      frozenProject,
		agentID:      tenantID,
		cfgLaunch:    cfgLaunch,
		instructions: make(map[string]string),
	}
	lspOpts := lsp.ManagerOptions{
		Home:           env.Root,
		AgentID:        tenantID,
		AgentWorkspace: agentWorkspace,
		ProjectRoot:    launch.Project.Root,
		ProjectKey:     project.ProjectKey,
		Trusted:        safety.TrustedRoot(launch) != "",
	}
	ws, key := agentWorkspace, lspOpts.ProjectKey
	lspOpts.AutoAllowProject = func() bool {
		return mcp.ProjectAutoAllowed(ws, key)
	}
	lspOpts.ToolRegistered = lsp.ToolEnabled(cfg, lspOpts)
	if env.LSP != nil {
		entry.lsp = env.LSP.NewManager(lspOpts)
	}
	deps := run.Deps{
		Home:          baseDeps.Home,
		WorkspaceRoot: agentWorkspace,
		ProjectKey:    project.ProjectKey,
		ProjectRoot:   project.Root,
		AgentName:     tenantID,
		StateDir:      "",
		Actions:       baseDeps.Actions,
		PageCount:     baseDeps.PageCount,
		MCPServers:    frozenServers,
		MCPProject:    mcpRes.ProjectRoot,
		MCPDisabled:   mcpRes.Disabled,
		MCPDiagnostics: func(frozen []appcfg.MCPServerConfig) mcp.ProjectMCPScopeSummary {
			return InspectProjectMCP(frozenAgentWorkspace, frozen, launch)
		},
		MCPResolve: func(agentName, agentWorkspace string, launch safety.ProjectContext) (run.MCPServersResolution, error) {
			agents := env.activeTenantConfig(nil).Agents
			res := ResolveSessionMCP(env.Root, agentWorkspace, agents, agentName, launch)
			return run.MCPServersResolution{Servers: res.Servers, Disabled: res.Disabled}, nil
		},
		LaunchProject:     launch,
		MemoryStore:       t.MemoryStore,
		SessionStore:      t.SessionStore,
		RunRT:             baseDeps.RunRT,
		ProcessExitNote:   baseDeps.ProcessExitNote,
		ProcessChangeHook: baseDeps.ProcessChangeHook,
		PeerDisplay:       baseDeps.PeerDisplay,
		Browser:           baseDeps.Browser,
		CodeIntelTool:     lspOpts.ToolRegistered,
	}
	deps.SetConfig(effectiveFor(env.RawConfigValue(), cfgLaunch))
	if entry.lsp != nil {
		deps.CodeIntel = entry.lsp
		deps.CodeIntelControl = entry.lsp
	}
	deps.ProjectMemoryOnly = state.NormalizeProjectMemoryScope(project.MemoryScope) == state.ProjectMemoryProjectOnly
	deps.ProjectType = state.NormalizeProjectType(project.ProjectType)
	deps.BatchSandbox = project.BatchSandbox
	deps.Peers = baseDeps.Peers
	deps.ProjectInstructionsFor = func(sessionID string) string {
		return entry.frozenInstructions(sessionID)
	}
	runner := &run.Runner{Deps: &deps, Control: env.Control, Events: env.eventSink(), SkillCommands: run.SkillCommandHooks{
		Refresh:   turn.RefreshSkills,
		IsBuiltin: turn.IsBuiltinName,
	}}
	publishLSPRecommendations(entry.lsp, runner)
	if err := runner.Load(); err != nil {
		if entry.lsp != nil {
			entry.lsp.Close()
		}
		return nil, fmt.Errorf("runner pool: load project runner: %w", err)
	}
	env.wireRunner(runner)
	entry.runner = runner
	if workshop {
		entry.key = workshopPoolKey(tenantID)
	} else {
		entry.key = poolKey(tenantID, project)
	}
	return entry, nil
}

// workshopPoolKey is the pool key of the primary agent's single workshop entry:
// one per agent, distinct from every project key (which begins with the agent
// id and two NUL separators), so it can never collide with a project's entry.
func workshopPoolKey(agentID string) string {
	return "agent:" + strings.TrimSpace(agentID) + ":workshop"
}

// frozenInstructions snapshots the project's instructions for one session on
// first use, from the project row this entry was built with.
func (e *poolEntry) frozenInstructions(sessionID string) string {
	if e == nil {
		return ""
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return e.project.Instructions
	}
	e.insMu.Lock()
	defer e.insMu.Unlock()
	if v, ok := e.instructions[sessionID]; ok {
		return v
	}
	v := e.project.Instructions
	e.instructions[sessionID] = v
	return v
}

// Close tears down every pooled runner. The base runner belongs to the
// environment and is not touched here. The idle sweeper stops here too: with no
// entries left it has nothing to do, and a pool being torn down must not leave
// a goroutine holding it alive.
func (p *RunnerPool) Close() {
	if p == nil {
		return
	}
	p.stopSweep()
	p.mu.Lock()
	entries := make([]*poolEntry, 0, len(p.entries))
	for _, entry := range p.entries {
		entries = append(entries, entry)
	}
	entries = append(entries, p.stale...)
	p.entries = make(map[string]*poolEntry)
	p.sessions = make(map[string]string)
	p.stale = nil
	p.lru = nil
	p.mu.Unlock()
	closePoolEntries(entries)
}

// PropagateConfig offers the raw, on-disk configuration to every live pool
// entry through its own LoadConfig transaction: pointer swap, pinned ordinary
// reload, rollback. raw is the configuration before any project-scoped
// derivation; each entry derives its own effective config from its own launch
// context, so a reload never overwrites a project runner's sandbox with the
// base runner's. An entry whose load fails keeps its previous configuration and
// runtime and is named in the joined error; an entry evicted concurrently (its
// runner already closed) is skipped — teardown is not a propagation failure.
// The pool lock is held only to collect entries, because LoadConfig rebuilds a
// chain and one slow entry must not hold up session resolution for every other
// project.
func (p *RunnerPool) PropagateConfig(ctx context.Context, raw appcfg.Root) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	entries := make([]*poolEntry, 0, len(p.entries))
	for _, entry := range p.entries {
		if entry == nil || entry.runner == nil {
			continue
		}
		entries = append(entries, entry)
	}
	p.mu.Unlock()
	var failed []error
	for _, entry := range entries {
		effective := effectiveFor(raw, entry.cfgLaunch)
		err := entry.runner.LoadConfig(effective)
		if err == nil || run.IsRunnerClosed(err) {
			continue
		}
		slog.Error("config reload: project runner kept its previous configuration",
			"project", strings.TrimSpace(entry.project.Name), "err", err)
		failed = append(failed, fmt.Errorf("project %s: %w", strings.TrimSpace(entry.project.Name), err))
	}
	return errors.Join(failed...)
}

// Runners returns every live runner in the pool, every generation still in
// it included, so a surface that changed the agent's own settings on disk can
// have every running session read them again.
func (p *RunnerPool) Runners() []*run.Runner {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*run.Runner
	for _, entry := range p.entries {
		if entry != nil && entry.runner != nil {
			out = append(out, entry.runner)
		}
	}
	return out
}

// LatestRunnerForProject returns the project's most recently used live runner,
// whichever generation it belongs to, without building one or touching
// lastUsed. It is the runner a page that reports "what this project's servers
// are doing" reads; a project with no live runner has nothing running.
func (p *RunnerPool) LatestRunnerForProject(projectID string) (*run.Runner, bool) {
	if p == nil {
		return nil, false
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *poolEntry
	for _, entry := range p.entries {
		if entry == nil || entry.runner == nil || strings.TrimSpace(entry.project.ID) != projectID {
			continue
		}
		if best == nil || entry.lastUsed.After(best.lastUsed) {
			best = entry
		}
	}
	if best == nil {
		return nil, false
	}
	return best.runner, true
}

// RunnersForProject returns the live runners built for one project, every
// generation still in the pool included, so a surface that changed that
// project's settings on disk can have its running sessions read them again.
func (p *RunnerPool) RunnersForProject(projectID string) []*run.Runner {
	if p == nil {
		return nil
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*run.Runner
	for _, entry := range p.entries {
		if entry != nil && entry.runner != nil && strings.TrimSpace(entry.project.ID) == projectID {
			out = append(out, entry.runner)
		}
	}
	return out
}

// BindSession records which project a new session belongs to, so the next
// RunnerForSession resolves without a second lookup, and stamps the session's
// cwd default with the project root.
func (p *RunnerPool) BindSession(ctx context.Context, sessionID, projectID string) error {
	sessionID = strings.TrimSpace(sessionID)
	projectID = strings.TrimSpace(projectID)
	if p == nil || p.env == nil || p.env.SQL == nil {
		return nil
	}
	if sessionID == "" {
		return nil
	}
	if projectID == "" {
		p.mu.Lock()
		delete(p.sessions, sessionID)
		p.mu.Unlock()
		return nil
	}
	tenantID := p.tenantIDFor(ctx, sessionID)
	projects := p.projectsFor(tenantID)
	if projects == nil {
		return nil
	}
	project, err := projects.Get(ctx, projectID)
	if err != nil {
		return err
	}
	// Pre-resolve so the binding (and the runner build) happens once, here,
	// rather than racing two turns of the same new session.
	_, err = p.entryForSession(ctx, sessionID, project, tenantID)
	return err
}

// RebindAgent invalidates one tenant's pool generation (plan 649 Step 2.4):
// other tenants' entries are untouched. Unbound entries are evicted and closed
// immediately; entries still bound to a session or with a turn in flight are
// marked stale, detached from resolution tables and NEVER closed underneath a
// running turn — they are closed once idle by the sweeper (or at pool Close).
// The pool and its sweeper stay alive.
func (p *RunnerPool) RebindAgent(agentID string) {
	if p == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	p.mu.Lock()
	var evictedNow []*poolEntry
	removedKeys := map[string]bool{}
	removedEntries := map[*poolEntry]bool{}
	for key, entry := range p.entries {
		if entry == nil || entry.agentID != agentID {
			continue
		}
		protected := p.entryBoundLocked(key) || (entry.runner != nil && !entry.runner.MCPStartup().IdleFor(0))
		removedKeys[key] = true
		removedEntries[entry] = true
		delete(p.entries, key)
		if protected {
			entry.stale = true
			p.stale = append(p.stale, entry)
		} else {
			evictedNow = append(evictedNow, entry)
		}
	}
	if len(removedEntries) > 0 {
		keptLRU := p.lru[:0]
		for _, e := range p.lru {
			if !removedEntries[e] {
				keptLRU = append(keptLRU, e)
			}
		}
		p.lru = keptLRU
		for sessionID, bound := range p.sessions {
			if removedKeys[bound] {
				delete(p.sessions, sessionID)
			}
		}
	}
	p.mu.Unlock()
	// Protected (bound or in-flight) entries in p.stale are NEVER closed here:
	// their turns keep running on the old runner pointer. The background
	// sweeper closes them later once their runner is idle past the settle window.
	closePoolEntries(evictedNow)
}

// closeIdleRetiredEntries closes stale entries whose runner has finished its
// work and settled past the quiet window. Never called with p.mu held.
func (p *RunnerPool) closeIdleRetiredEntries(now time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	var ready []*poolEntry
	kept := p.stale[:0]
	for _, entry := range p.stale {
		if entry == nil || entry.runner == nil {
			ready = append(ready, entry)
			continue
		}
		quiet := entry.runner.MCPStartup().IdleFor(runnerPoolForegroundSettle)
		// Entry's own lastUsed also moves on resolution; do not close one a
		// turn is touching right now.
		if quiet && now.Sub(entry.lastUsed) >= 0 {
			ready = append(ready, entry)
		} else {
			kept = append(kept, entry)
		}
	}
	p.stale = kept
	p.mu.Unlock()
	closePoolEntries(ready)
}

// SessionProject returns the project a session is bound to, for surfaces that
// need the entity (not just the runner) — the web project view, /status.
func (p *RunnerPool) SessionProject(ctx context.Context, sessionID string) (state.Project, bool) {
	if p == nil || p.env == nil {
		return state.Project{}, false
	}
	tenantID := p.tenantIDFor(ctx, sessionID)
	projects := p.projectsFor(tenantID)
	if projects == nil {
		return state.Project{}, false
	}
	project, ok, err := projects.ProjectForSession(ctx, strings.TrimSpace(sessionID))
	if err != nil {
		return state.Project{}, false
	}
	return project, ok
}

// workspaceRootFor resolves the agent workspace the way the environment does.
func workspaceRootFor(env *Environment) string {
	if env == nil {
		return ""
	}
	if r := env.Runner; r != nil {
		return r.WorkspaceRoot
	}
	return ""
}
