package process

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/pdf"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/session"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/google/uuid"
)

// OpenOptions controls process-wide runtime composition.
type OpenOptions struct {
	Home          string
	ConfigPath    string
	LaunchDir     string
	Config        *appcfg.Root
	SessionSource string
	// NoLaunchProject starts a process whose working directory carries no
	// business meaning (R4): the gateway serves sessions in many projects, so
	// the directory it happens to be started in is not a project, its trust,
	// or any session's default cwd. When set, LaunchDir is ignored, the
	// effective sandbox and approval policy are derived from an empty launch
	// project (fail closed: read-only, ask on request), and the base runner
	// carries no ProjectRoot.
	NoLaunchProject bool
	// ExactLaunchRoot starts a process whose launch directory IS its project
	// root (R2, the interactive surface): the directory the TUI was started
	// in is the project, never walked up to a .git ancestor. When set,
	// LaunchDir is resolved as a registered root (safety.ResolveRegisteredContext)
	// instead of a launch directory, so a TUI started in a checkout
	// subdirectory runs — and records trust and consent — as that
	// subdirectory's project.
	ExactLaunchRoot bool

	EnableUploads     bool
	EnableChannels    bool
	EnableTelemetry   bool
	EnableApprovalTTL bool
	// StepCards is the facts-first card renderer (tool.StepCardViews) the
	// composition edge injects (plan 521C): the surfaces read it back through
	// Environment.StepCards. Nil composes a process whose surfaces render
	// through the legacy producers — a test's process, or a wiring that
	// predates the injection.
	StepCards tool.StepCardViews
	// ReplicaKind is what this process records about itself in fb_run_owners
	// (plan 213 §3.1): state.RunOwnerKindGateway or
	// state.RunOwnerKindTerminal. Empty derives it from SessionSource.
	ReplicaKind string
	// OnSchemaMigration observes writable state schema migration stages. It is
	// called synchronously and must return promptly. Nil is a no-op.
	OnSchemaMigration func(state.SchemaMigrationEvent)
}

// Environment owns process-wide runtime dependencies.
type Environment struct {
	Root          string
	LaunchDir     string
	LaunchProject safety.ProjectContext
	// rawConfig is the configuration as loaded from disk, before any
	// project-scoped derivation (EffectiveConfig) or YOLO override. The base
	// runner stores the derived form in Deps.Config(); this is the one every
	// project runner is derived from — each project's sandbox and approval
	// policy come from its own trust decision, not the base runner's.
	// A whole Root copy is published by config applications while pool builds
	// and peer reads copy it on other goroutines, so the value rides an
	// atomic pointer: a reader copies a coherent snapshot, with no lock (the
	// pool's build path runs under the pool lock, which reloadMu-taking
	// accessors would invert against applyComposedConfigLocked's
	// reloadMu → pool-lock ordering). Accessed through SetRawConfig and
	// RawConfigValue; nothing writes a stored Root afterwards.
	rawConfig atomic.Pointer[appcfg.Root]
	// noLaunchProject records that this process was started with no project of
	// its own (OpenOptions.NoLaunchProject — the gateway). Such a process
	// cannot serve a conversation that belongs to no project: it has no runner
	// to run it on (R4). Every other process (the interactive surface) does
	// have one, its launch directory, and serves project-less conversations on
	// its base runner.
	noLaunchProject bool
	SQL             *sql.DB
	// Leases holds the fb_leases rows this process takes: one per long-
	// connection chat account, so that only one replica of a shared database
	// is connected to it (plan 213 §3.4). A single-replica install wins every
	// lease it asks for, so the machinery is inert there.
	Leases *Leases
	// Deps is the single owner of the path/config/store dependencies this
	// process shares with its primary Runner: Runner.Deps points at this very
	// field, so there is exactly one place that state lives (R6). A pointer —
	// the shared owner — because Deps carries the live configuration behind an
	// atomic pointer, which must never be copied by value (go vet copylocks);
	// Open installs it before anything reads it, and a hand-built Environment
	// installs its own. Subagents get their own Deps with StateDir overridden.
	Deps       *run.Deps
	Sandbox    *safety.Manager
	Runner     *run.Runner
	Hooks      *hook.AgentPipeline
	Files      *state.FileStore
	Channels   *channel.Registry
	Foreground *session.Locker
	Control    *run.Controller
	// tenants caches one immutable store bundle (and its own base runner) per
	// primary-agent id. env.Deps.SessionStore/MemoryStore are pointer-swapped
	// to the active tenant's instances on a foreground switch; no store in
	// this registry is ever rebound in place (plan 649 multi-active).
	tenantsMu          sync.Mutex
	tenants            map[string]*tenantSlot
	activeTenant       atomic.Value // string
	retiredRunnersMu   sync.Mutex
	retiredBaseRunners []*run.Runner
	sessionSource      string
	// stepCards is the facts-first card renderer the composition edge
	// injected (OpenOptions.StepCards); read through StepCards. It rides as
	// an interface value typed in pkg/tool, so no surface gains an import and
	// this package's own dependency set does not grow.
	stepCards tool.StepCardViews
	// ChannelMigrationNotes are the channels that were enabled when the retired
	// primary-agent-level configuration was removed at startup, so the startup
	// banner can say so once.
	ChannelMigrationNotes []string

	ConfigPath string
	// runtimeConfigFromDB records that this process composes its runtime
	// configuration from the state database — the production path, where Open
	// imported the file's sections into fb_config before the first compose.
	// An environment built around OpenOptions.Config (the test bypass that
	// supplies the whole configuration) keeps the file as its source, exactly
	// as before plan 187, and so does a hand-built Environment.
	runtimeConfigFromDB bool
	reloadMu            sync.Mutex
	// configFingerprint is the digest of the configuration snapshot currently
	// in force, guarded by reloadMu. SyncConfigFromDB compares a freshly
	// composed snapshot against it: equal means nothing changed and the sync
	// is a no-op, different means the full re-application runs. Open seeds it
	// from the first composed root.
	configFingerprint []byte
	// peerTreeMu guards the listeners that are told when the rendezvous
	// directory changes (plan 466). It is a lock of its own, never taken while
	// the registration's is: the watcher calls the listeners, and a listener
	// that waited for the registration's lock would hold up a mode switch.
	peerTreeMu        sync.Mutex
	peerTreeListeners []*peerTreeListener
	// processChangeMu guards the listeners told when a background process
	// starts or exits (plan 654). Same discipline as peerTreeMu: listeners
	// are copied under this lock and called outside it, because a listener
	// may take a process snapshot, which locks the tool registry.
	processChangeMu        sync.Mutex
	processChangeListeners []*processChangeListener
	poolOnce               sync.Once
	pool                   *RunnerPool
	// LSP is the process-wide language-server pool; lspManager is the
	// primary runner's view of it. Project runners get their own managers
	// from the same pool (see RunnerPool).
	LSP        *lsp.Pool
	lspManager *lsp.Manager
	cronOnce   sync.Once
	cron       *CronService
	// suggestionBackoff is the install-wide prompt-suggestion backoff state
	// (plan 344), built once on first use and shared by every surface this
	// process serves, so the unused-offer streak is one install-wide fact.
	suggestionBackoffOnce sync.Once
	suggestionBackoff     *suggestionBackoffStore
	rulesHook             *assembly.PreHook
	ctxHook               *assembly.Hook
	OnConfigReload        func(*appcfg.Root)
	// OnSubagentExecution reports every subagent execution's start and end to
	// the surface that opened the session, so it can arm the subagent's own
	// auto-continue. Nil — a one-shot run, a channel with nobody to cancel a
	// wait — schedules nothing, which is how "a channel never auto-continues"
	// is structural rather than a surface check.
	OnSubagentExecution *SubagentExecutionHooks
	telShutdown         func(context.Context) error
	approvalSweepStop   func()
	// peers is this process's peer registration (plan 195); Close stops it
	// before anything it reads from goes away.
	peers *peerService
	// browser is this process's browser bridge service (plan 547): the socket
	// and registration record the native-messaging host dials. StartBrowser
	// installs it and Close is the second, idempotent stop.
	browser *browser.Service
	// peerDelivery is the in-process delivery table (deliverPrimary). It is
	// wired even where the cross-process registration cannot run: a subagent
	// reporting to its own dispatcher is in-process work and must not depend
	// on the peer protocol being available (plan 306). Guarded by reloadMu: the
	// service is installed and read from several goroutines (plan 518).
	peerDelivery *peerInbox
	// exits is the process-exit dispatcher (plan 518): background processes'
	// natural exits queue here until a conversation accepts them. Built on
	// first use under exitsMu; Close cancels and waits for it before the peers
	// and stores it delivers through go away.
	exitsMu     sync.Mutex
	exits       *processExitDispatcher
	exitsClosed bool
	// peerOut is this process's port onto the other processes' agents (plan
	// 197): the peer tools reach it through Deps.Peers. It is built once and
	// outlives the registration, because the tool table sits in the prompt
	// prefix while a registration may start, switch modes and stop.
	peerOut *peerOutbound
	// ownerLeaseStop deregisters this process's run-owner lease. It runs
	// after the runners are closed and before the SQL handle is: while any
	// runner lives it may still settle runs under this owner, and the DELETE
	// needs the database.
	ownerLeaseStop func()
}

// SetRawConfig replaces the raw on-disk configuration. The stored Root is
// immutable from here on: compose a fresh value instead of writing through.
func (env *Environment) SetRawConfig(raw appcfg.Root) {
	if env == nil {
		return
	}
	stored := raw
	env.rawConfig.Store(&stored)
}

// RawConfigValue returns a copy of the raw on-disk configuration — a
// coherent snapshot, lock-free.

// deps returns the environment's Deps, installing an empty one the first
// time a hand-built Environment (a test fixture) touches it — the value
// field this replaced read as empty rather than nil-dereferencing, and
// process code keeps that tolerance. Open installs the real Deps long before
// any concurrent use, so the lazy install only ever runs single-threaded.
func (env *Environment) deps() *run.Deps {
	if env == nil {
		return &run.Deps{}
	}
	if env.Deps == nil {
		env.Deps = &run.Deps{}
	}
	return env.Deps
}

// WithDepsConfig installs cfg as the environment's live configuration — the
// literal-construction spelling for tests and composition roots:
// (&process.Environment{…}).WithDepsConfig(cfg).
func (env *Environment) WithDepsConfig(cfg *appcfg.Root) *Environment {
	if env == nil {
		return nil
	}
	if env.Deps == nil {
		env.Deps = &run.Deps{}
	}
	env.deps().SetConfig(cfg)
	return env
}

// WithRawConfig is SetRawConfig in construction form.
func (env *Environment) WithRawConfig(raw appcfg.Root) *Environment {
	if env == nil {
		return nil
	}
	env.SetRawConfig(raw)
	return env
}
func (env *Environment) RawConfigValue() appcfg.Root {
	if env == nil {
		return appcfg.Root{}
	}
	if stored := env.rawConfig.Load(); stored != nil {
		return *stored
	}
	return appcfg.Root{}
}

func (env *Environment) Close() {
	if env == nil {
		return
	}
	if env.approvalSweepStop != nil {
		env.approvalSweepStop()
	}
	// The exit dispatcher delivers through the peer delivery table and the
	// run store below: stop it first, cancelling any wait it is in, so no
	// worker is left delivering into a torn-down environment (plan 518).
	env.closeProcessExits()
	// The browser bridge reads nothing below, but its record and socket name
	// this process: stop it before the stores it answers about go away. The
	// surface's own stop is normally first; this is the fallback for a
	// teardown that skipped it.
	env.closeBrowser()
	// The peer registration reads the controller and the stores below; stop
	// it before they go. Its own stop is once-guarded, so the surface's
	// separate stop function stays safe to call.
	if svc := env.peers; svc != nil {
		svc.stop()
		env.peers = nil
	}
	// The primary Runner is closed exactly where the pooled ones are, and
	// before telemetry and SQL: its MCP sessions are children of this process,
	// and the state root they write accounting into is backed by the SQL handle
	// that is about to close. Leaving it out was how the primary agent's servers
	// outlived the install that started them.
	var bases []*run.Runner
	seenBase := map[*run.Runner]bool{}
	addBase := func(r *run.Runner) {
		if r == nil || seenBase[r] {
			return
		}
		seenBase[r] = true
		bases = append(bases, r)
	}
	addBase(env.Runner)
	env.tenantsMu.Lock()
	var slots []*tenantSlot
	for _, slot := range env.tenants {
		if slot != nil {
			slots = append(slots, slot)
		}
	}
	env.tenantsMu.Unlock()
	for _, slot := range slots {
		slot.mu.Lock()
		addBase(slot.baseRunner)
		slot.mu.Unlock()
	}
	env.retiredRunnersMu.Lock()
	for _, r := range env.retiredBaseRunners {
		addBase(r)
	}
	env.retiredBaseRunners = nil
	env.retiredRunnersMu.Unlock()
	for _, r := range bases {
		_ = r.Close()
	}
	env.CloseRunnerPool()
	// This process's runs are nobody's now: deregistering the lease makes
	// any run it failed to settle immediately readable as abandoned. It must
	// precede the SQL close below, which the DELETE and the renewal loop
	// both need.
	if env.ownerLeaseStop != nil {
		env.ownerLeaseStop()
	}
	// Language servers are children of this process too; they go after
	// every runner that could still ask them for something.
	if env.LSP != nil {
		_ = env.LSP.Close()
	}
	if env.telShutdown != nil && env.SQL != nil {
		_ = env.telShutdown(context.Background())
	}
	if env.SQL != nil {
		_ = env.SQL.Close()
	}
}

// ContextHook returns the shared context assembly hook.
func (env *Environment) ContextHook() *assembly.Hook {
	if env == nil {
		return nil
	}
	return env.ctxHook
}

// RulesHook returns the shared project-rules hook.
func (env *Environment) RulesHook() *assembly.PreHook {
	if env == nil {
		return nil
	}
	return env.rulesHook
}

// sessionPrimaryModel resolves one conversation's own model choice against
// the runner's live config, falling back to the runner's published selection.
// The context engine's per-session model limits need it: a shared runner may
// serve sessions on different models.
func sessionPrimaryModel(r *run.Runner, store *state.SessionStore) func(sessionID string) (string, string) {
	return func(sessionID string) (string, string) {
		return run.PrimaryModelForSession(r, store, sessionID)
	}
}

// sessionModelHit answers what one conversation's model may do, read from the
// configured row it runs on: the catalog's entry with that row's capabilities
// laid over it (owner 2026-11-10). The assembly's model limits read this, so a
// model page's context window applies to the row it was set on.
func sessionModelHit(r *run.Runner, store *state.SessionStore) func(sessionID string) (llm.Hit, bool) {
	return func(sessionID string) (llm.Hit, bool) {
		sel := run.PrimaryModelStateForSession(r, store, sessionID)
		return llm.LookupRow(sel.ModelID, sel.Provider, sel.Model)
	}
}

// ApprovalTTLFromEnv returns the configured approval auto-expire TTL parsed from
// FOREBRAIN_APPROVAL_TTL_SEC, or 0 when unset/invalid (disabled).
func ApprovalTTLFromEnv() time.Duration {
	v := strings.TrimSpace(os.Getenv("FOREBRAIN_APPROVAL_TTL_SEC"))
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

// effectiveFor derives the runtime configuration for one launch project from
// the raw on-disk configuration. ApplyYOLO runs first, because YOLO now forces
// the effective approval preset (plan 203) rather than patching a policy and a
// sandbox mode of its own: the derivation right after it turns that preset into
// the pair full access means, so a --yolo process runs exactly as a picked
// full-access preset does. EffectiveConfig then fills the approval policy and
// sandbox mode the preset implies for this project's trust decision. The order
// matches the base runner's own derivation in Open, so a project runner and the
// base runner see the same configured values, derived for different projects.
//
// The raw configuration is passed by value and never mutated: safety.EffectiveConfig
// returns a copy, and the pointer returned is the caller's to own.
func effectiveFor(raw appcfg.Root, launch safety.ProjectContext) *appcfg.Root {
	safety.ApplyYOLO(&raw)
	effective := safety.EffectiveConfig(raw, launch)
	out := new(appcfg.Root)
	*out = effective
	return out
}

func Open(ctx context.Context, options ...OpenOptions) (*Environment, error) {
	// Provider clients are Layer 0 and cannot reach pkg/telemetry, so the
	// composition root installs the observability implementations behind llm's
	// ports. Same shape, and same reason, as the skill ports below: skill
	// cannot import memory or tool directly (C7, and the
	// skill -> tool -> memory -> skill cycle that
	// memory.ListAuthoredSkillsForWorkspace would otherwise close). All four
	// are safe to repeat across multiple Open calls, since each always
	// registers the same implementation.
	llm.SetHTTPTransportWrapper(telemetry.WrapLLMHTTPTransport)
	llm.SetDebugLogger(telemetry.LogProviderDebug)
	skill.SetAuthoredSkillSource(memory.ListAuthoredSkillsForWorkspace)
	// Every record names who it belongs to. telemetry cannot import tool or
	// agent (both sit above it), so the scope a context already carries is
	// read here and handed over once per process (plan 285). worker is empty
	// when the subagent's transcript session is the conversation's own: the
	// two fields would then say the same thing twice.
	telemetry.RegisterScope(func(ctx context.Context) telemetry.Scope {
		conv := tool.ConversationSessionIDFromContext(ctx)
		worker := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
		if worker == conv {
			worker = ""
		}
		return telemetry.Scope{
			Project: tool.ProjectKeyFromContext(ctx),
			Session: conv,
			Worker:  worker,
			Run:     tool.RunIDFromContext(ctx),
			Agent:   agent.NameFromContext(ctx),
		}
	})

	opts := OpenOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	root := strings.TrimSpace(opts.Home)
	if root == "" {
		var err error
		root, err = home.Root()
		if err != nil {
			return nil, err
		}
	}
	if err := home.Ensure(root); err != nil {
		return nil, err
	}
	if err := Seed(root); err != nil {
		return nil, err
	}
	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" {
		var err error
		cfgPath, err = home.ResolveConfigPath(root)
		if err != nil {
			return nil, err
		}
	}
	var channelMigrationNotes []string
	var loaded appcfg.Root
	if opts.Config != nil {
		loaded = *opts.Config
	} else {
		channelMigrationNotes = MigrateLegacyChannels(cfgPath)
		var err error
		loaded, err = appcfg.Load(cfgPath)
		if err != nil {
			return nil, fmt.Errorf("load config %s: %w", cfgPath, err)
		}
	}
	// The launch project is resolved only when this process has one. The
	// gateway sets NoLaunchProject: the directory it is started in is not a
	// project, so neither its trust decision nor its default cwd apply to any
	// session it serves (R4). An empty launch project derives a read-only
	// sandbox and an ask-on-request approval policy.
	var launchDir string
	var launchProject safety.ProjectContext
	if !opts.NoLaunchProject {
		launchDir = strings.TrimSpace(opts.LaunchDir)
		if launchDir == "" {
			launchDir, _ = os.Getwd()
		}
		var trustErr error
		if opts.ExactLaunchRoot {
			// The launch directory is the project boundary (R2): resolve it
			// as a registered root so it is never relocated onto an enclosing
			// checkout's .git.
			launchProject, trustErr = safety.ResolveRegisteredContext(root, launchDir)
		} else {
			launchProject, trustErr = safety.ResolveProjectContext(root, launchDir)
		}
		if trustErr != nil {
			slog.Warn("project trust lookup failed; using read-only sandbox", "err", trustErr)
		}
	}
	// Background processes an earlier harness left behind are this launch's to
	// clean up (owner 2026-11-23, plans/358): a SIGKILL runs no teardown, and
	// only Linux's --die-with-parent ties a sandboxed child to the process that
	// started it. Best effort by contract — a missing or malformed ledger must
	// never stop an install from starting.
	tool.ReapOrphanProcesses(appcfg.ActiveStateRoot(root, &loaded))
	// The state database opens before anything consumes the runtime
	// configuration: the composed configuration reads every runtime section
	// from it (plan 187). Where the database is comes from the file's own
	// database section, which is the one thing the database cannot hold
	// (plan 209): nothing is read out of it to find it.
	databaseURL, err := appcfg.FileDatabaseURL(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("read database.url from %s: %w", cfgPath, err)
	}
	singleProcess, spErr := appcfg.FileDatabaseSingleProcess(cfgPath)
	if spErr != nil {
		return nil, fmt.Errorf("read database.single_process from %s: %w", cfgPath, spErr)
	}
	sqlDB, err := state.OpenStateFromHomeWithOptions(ctx, root, databaseURL, &state.OpenOptions{
		OnSchemaMigration: opts.OnSchemaMigration,
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// Every failure from here until the Environment owns the database handle
	// must close it itself: nothing has been handed it yet.
	if opts.Config == nil {
		if err := importLegacyConfigIfNeeded(ctx, sqlDB, root, cfgPath); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("import legacy configuration: %w", err)
		}
	}
	// The database-backed credential stores go in behind the Layer 0 ports
	// (plan 187 §1.4); those packages' own reads and writes keep using the
	// files until 188 switches them.
	installCredentialStores(sqlDB)
	// The write-side gate every section update runs (plan 188 §1): a
	// candidate must compose with this install's configuration and pass the
	// loader's value-domain checks before it lands.
	InstallConfigSectionValidator(cfgPath, sqlDB)
	// Every stored section gets the settings the database does not hold yet
	// (plan 207 §3.2): after the migration has cleaned the rows and after the
	// legacy import has put the file's values in, so the file wins over the
	// defaults and only the missing keys are filled. A new install and a
	// migrated one take this same path, which is what makes "an old install is
	// completed the way a new one is born" true rather than a second,
	// hand-written migration per setting.
	if opts.Config == nil {
		store, err := (&Environment{Root: root, ConfigPath: cfgPath, SQL: sqlDB}).configStore()
		if err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("open config store: %w", err)
		}
		if err := ensureStoredConfigDefaults(ctx, store); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("seed stored configuration defaults: %w", err)
		}
	}
	// The install-wide shared subagent registry becomes agent definitions (P3):
	// a content migration over the agents section, run once, after the import has
	// materialised a file-era section and before the model references are
	// rewritten — a merged definition's model reference is rewritten by that
	// pass. A registry the store does not hold is a no-op, which is what makes a
	// second start cheap and idempotent.
	if opts.Config == nil {
		if err := migrateSharedSubagents(ctx, sqlDB); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("merge shared subagents into agent definitions: %w", err)
		}
	}
	// The one-time final sync of plan 188 W12: the 187→188 transition kept
	// writing the login files and the MCP overlay tree, so whichever side is
	// newer wins into the database here — and nothing writes those files
	// again.
	if opts.Config == nil {
		if err := syncLegacyCredentialFilesIfNeeded(ctx, sqlDB, root); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("sync legacy credential files: %w", err)
		}
	}
	// The pre-table model references become row ids before anything reads the
	// configuration (plans 262, 315): a stored reference names a row of
	// fb_llm_models instead of a "provider/model" label. Gated on content, so a
	// legacy yaml imported into a fresh home later is migrated on the next
	// start.
	if opts.Config == nil {
		if err := migrateLegacyLLMModels(ctx, sqlDB); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("move model configurations into the state database: %w", err)
		}
	}
	// The home's .env is retired (owner 2026-11-07, plan 268): what it held
	// moves into the state database and the configuration file, and the file is
	// renamed aside. It runs after the model migration, which is the one reader
	// that still wants the file's values, and before anything composes the
	// configuration, so the composed ${ENV} references resolve from what this
	// step stored.
	if opts.Config == nil {
		if err := migrateLegacyDotEnv(ctx, sqlDB, root, cfgPath); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("move .env values into the state database: %w", err)
		}
	}
	var configFingerprint []byte
	if opts.Config == nil {
		// OpenOptions.Config keeps its bypass semantics: it supplies the
		// whole configuration and neither the file nor the database is
		// consulted — tests run on it.
		composed, cerr := composeConfig(ctx, &Environment{Root: root, ConfigPath: cfgPath, SQL: sqlDB})
		if cerr != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("compose config: %w", cerr)
		}
		loaded = composed
	}
	// The model layers the catalog lookup reads come from the configuration
	// this process starts on — composed from the database, or handed in whole
	// through OpenOptions.Config (plan 263).
	installModelOverrides(loaded)
	// The fingerprint of the configuration that starts the process: every
	// later SyncConfigFromDB compares against it, so the first turn does not
	// re-apply what Open just applied.
	if fp, ferr := configSnapshotFingerprint(loaded); ferr == nil {
		configFingerprint = fp
	}
	cfgRoot := effectiveFor(loaded, launchProject)
	// A sandbox is used when there is one and skipped when there is not (owner
	// 2026-10-31, plan 215 §0.1): a host without a usable bubblewrap runs in
	// full access rather than refusing to start, so this is an operations note
	// — the one line an operator reads in the log — and never a surface
	// notice. The probe behind it is a real run of the backend, which is why
	// the reason is worth recording even though nothing is refused.
	if !safety.SandboxAvailable() {
		slog.Info("no sandbox available; every conversation runs with full access", "platform", runtime.GOOS)
	}
	// Every per-agent seam below (sessions, memories, the runner's
	// workspace, the project channels) hangs off the active primary agent, so
	// resolve it once here. It reads the composed configuration.
	activeAgent := activePrimaryAgent(root, cfgRoot)

	if !opts.NoLaunchProject {
		// A launch folder that is a batch project needs no trust record (owner
		// 2026-11-25). Any other folder keeps the context resolved above: its
		// boundary may come from walking up to a .git marker, and a registered
		// root never walks up, so replacing it would move the project.
		projects := state.NewProjectStore(sqlDB, activeAgent.ID)
		p, ok, perr := projects.GetByRoot(ctx, launchProject.Project.Root)
		if perr == nil && !ok {
			// The launch directory may be spelled through a symlink, and the rows
			// hold canonical roots: look it up the way registration wrote it.
			// GetByRoot only trims; CanonicalPath also resolves symlinks.
			if registered, rerr := safety.ResolveRegisteredProject(launchDir); rerr == nil {
				p, ok, perr = projects.GetByRoot(ctx, registered.Root)
			}
		}
		if perr == nil && ok && state.NormalizeProjectType(p.ProjectType) == state.ProjectTypeBatch {
			launch, lerr := ProjectLaunchContext(root, p)
			if lerr != nil {
				// Same handling as the launch-context resolution above: the
				// startup continues on the context it has.
				slog.Warn("batch project trust lookup failed; using the resolved launch context", "err", lerr)
			} else {
				launchProject = launch
				// Everything derived from the launch project's trust decision —
				// the base runner's sandbox and approval policy, the LSP tool
				// decision, the session defaults — is derived again, or the
				// process would start read-only and load no project resources.
				cfgRoot = effectiveFor(loaded, launchProject)
			}
		}
	}

	var shutdownTel func(context.Context) error
	if opts.EnableTelemetry {
		shutdownTel, _ = telemetry.InitFromEnv("forebrain")
	}

	source := strings.TrimSpace(opts.SessionSource)
	if source == "" {
		source = memory.SessionSourceWebchat
	}
	env := &Environment{Root: root, LaunchDir: launchDir, LaunchProject: launchProject, noLaunchProject: opts.NoLaunchProject, SQL: sqlDB, Sandbox: safety.NewManager(), Foreground: session.NewLocker(), Control: run.NewController(), sessionSource: source, telShutdown: shutdownTel, ChannelMigrationNotes: channelMigrationBannerNotes(channelMigrationNotes), configFingerprint: configFingerprint, runtimeConfigFromDB: opts.Config == nil}
	// From here the environment owns the database handle and every child it
	// starts. A failure below must release them: Windows keeps the SQLite file
	// locked until the last handle closes, so a leaked handle turns the caller's
	// cleanup into an error and, for the multi-host refusal, hides the real
	// cause behind a busy file.
	opened := false
	defer func() {
		if !opened {
			env.Close()
		}
	}()
	env.setStepCards(opts.StepCards)
	env.SetRawConfig(loaded)
	// The environment's own runner is the primary agent's: it serves no
	// conversation — every conversation runs on its project's runner (see
	// RunnerPool) — so it never resolves or hosts an MCP list. Servers
	// started here would be a second copy of the ones the conversation
	// actually uses; a conversation that begins re-resolves on its project's
	// runner, never here.
	var mcpRes MCPResolution
	frozenMCP := mcpRes.Servers
	frozenAgentWorkspace := activeAgent.WorkspaceRoot

	actionSvc := &state.ActionService{DB: sqlDB}
	// The owner names this process to the shared database: the runs it creates
	// and resumes are stamped with it, and the lease it holds below is what
	// tells every other process on this machine that those runs are alive.
	runSvc := &state.RunStore{DB: sqlDB, Owner: source + "-" + uuid.NewString(), SingleProcess: singleProcess}
	if singleProcess {
		// Startup guard runs in registerReplica below via CheckSQLiteSingleHost.
		// Trade-off (N7): startup-time check + documentation discipline only; no
		// periodic recheck loop (terminals do not call this guard by design).
		slog.Info("single_process=true（形态 A 单进程纪律）：本机只允许一个进程打开此库，任何终端/运维工具不得打开同一 NAS 库", "kind", "database_guard")
	}
	env.Leases = &Leases{DB: sqlDB, Holder: runSvc.Owner}
	fileSvc := &state.FileStore{DB: sqlDB, Home: root, Cfg: state.LoadConfigFromEnv()}
	if v := strings.TrimSpace(os.Getenv("FOREBRAIN_WORK_ITEM_LEASE_SEC")); v != "" {
		if _, err := strconv.Atoi(v); err == nil {
			slog.Warn("ignoring FOREBRAIN_WORK_ITEM_LEASE_SEC: batch/taskrt runtime removed")
		}
	}
	// Both stores are tenant-scoped: they must know which primary agent owns the
	// sessions they record before the first one is written.
	sessStore := state.NewSessionStore(sqlDB, activeAgent.ID)
	memStore := memory.NewStore(sqlDB, activeAgent.ID)
	env.LSP = lsp.NewPool(cfgRoot)
	lspOpts := lsp.ManagerOptions{
		Home:           root,
		AgentID:        activeAgent.ID,
		AgentWorkspace: activeAgent.WorkspaceRoot,
		ProjectRoot:    launchProject.Project.Root,
		Trusted:        safety.TrustedRoot(launchProject) != "",
	}
	if lspOpts.ProjectRoot != "" {
		lspOpts.ProjectKey = state.ProjectKeyForRoot(lspOpts.ProjectRoot)
	}
	// pkg/lsp may not import the store's package, so the composition root
	// hands it the switch as an answer. The closure captures the workspace
	// and key by value: both are frozen for this manager's lifetime.
	ws, key := activeAgent.WorkspaceRoot, lspOpts.ProjectKey
	lspOpts.AutoAllowProject = func() bool {
		return mcp.ProjectAutoAllowed(ws, key)
	}
	lspOpts.ToolRegistered = lsp.ToolEnabled(cfgRoot, lspOpts)
	env.lspManager = env.LSP.NewManager(lspOpts)
	env.Deps = &run.Deps{
		Home:        root,
		Actions:     actionSvc,
		MCPServers:  frozenMCP,
		MCPProject:  mcpRes.ProjectRoot,
		MCPDisabled: mcpRes.Disabled,
		// The launch project and its trust decision are frozen with the
		// runtime, the same way the runner pool freezes them for project
		// runners: project skill roots are session state, and a runtime
		// without the frozen decision cannot resolve them at all.
		LaunchProject: launchProject,
		// The display hook reads the list the Runner runs now, not the one it
		// froze at startup: a session open re-resolves the list, and a hook
		// that closed over the startup list would keep describing a list the
		// session no longer runs.
		MCPDiagnostics: func(frozen []appcfg.MCPServerConfig) mcp.ProjectMCPScopeSummary {
			return InspectProjectMCP(frozenAgentWorkspace, frozen, launchProject)
		},
		// The re-resolution port: a conversation that is beginning asks for
		// the three scope layers again, which is the only place that knows
		// the consent store and the launch project's trust decision.
		MCPResolve: func(agentName, agentWorkspace string, launch safety.ProjectContext) (run.MCPServersResolution, error) {
			agents := env.deps().Config().Agents
			res := ResolveSessionMCP(root, agentWorkspace, agents, agentName, launch)
			return run.MCPServersResolution{Servers: res.Servers, Disabled: res.Disabled}, nil
		},
		// The language-server runtime is the same frozen shape: the pool is
		// process-wide, this manager is the primary runner's view of it, and
		// the tool decision is computed once and never recomputed on reload.
		CodeIntel:        env.lspManager,
		CodeIntelControl: env.lspManager,
		CodeIntelTool:    lspOpts.ToolRegistered,
		MemoryStore:      memStore,
		SessionStore:     sessStore,
		RunRT:            runSvc,
		// A PDF attachment is estimated by its pages, and the renderer's own
		// page counter is the one that knows them. The composition root is
		// the only layer that may import it (pkg/run may not), so it is
		// injected here and the runner pool copies it into every project
		// runner.
		PageCount: pdf.PageCount,
	}
	// No re-resolution either: the base runner never hosts MCP, so a
	// conversation that begins re-resolves on its project's runner, never
	// here.
	env.deps().SetConfig(cfgRoot)
	env.deps().MCPResolve = nil
	env.deps().MCPDiagnostics = nil
	// The same-tree guards (plan 198) read their port from the tool runtime the
	// load below builds, so it has to be there before that load: the port is
	// built once and outlives the registration, exactly as it does for the peer
	// tools, which read it again on every call.
	env.deps().Peers = env.peerDirectory()
	// The display port beside it: a delivered peer message is read for the
	// surface here, once, so the run package never derives a mark itself.
	env.deps().PeerDisplay = env.peerDisplay()
	// The exit-notification port (plan 518): the closure reads this
	// environment's dispatcher at call time, so the dispatcher — and the
	// delivery table StartPeers installs later — is looked up when a process
	// exits rather than frozen here.
	env.deps().ProcessExitNote = func(info tool.ProcessExitInfo) {
		if d := env.processExits(); d != nil {
			d.Enqueue(info)
		}
	}
	// The UI change port (plan 654): every start and observed exit tells the
	// surfaces watching this environment's processes.
	env.deps().ProcessChangeHook = env.notifyProcessChanged
	runner := &run.Runner{Deps: tenantRunnerDeps(env, activeAgent, cfgRoot, sessStore, memStore, env.lspManager, lspOpts.ToolRegistered, launchProject), Control: env.Control, SkillCommands: run.SkillCommandHooks{
		Refresh:   turn.RefreshSkills,
		IsBuiltin: turn.IsBuiltinName,
	}}
	// AgentName names the tenant this runner serves. It selects the agent's
	// own model choice and its channels, so leaving it unset would run a
	// non-main primary agent on main's model.
	runner.AgentName = activeAgent.ID
	runner.WorkspaceRoot = activeAgent.WorkspaceRoot
	publishLSPRecommendations(env.lspManager, runner)
	if launchProject.Project.Root != "" {
		runner.ProjectRoot = launchProject.Project.Root
		runner.ProjectKey = state.ProjectKeyForRoot(launchProject.Project.Root)
	}
	// Keep env.Deps's active-tenant mirror fields in step with what Open sets on
	// runner (runner now carries its own Deps so later active-store pointer
	// swaps never reach a runner that is executing a turn).
	env.Deps.AgentName = runner.AgentName
	env.Deps.WorkspaceRoot = runner.WorkspaceRoot
	env.Deps.ProjectRoot = runner.ProjectRoot
	env.Deps.ProjectKey = runner.ProjectKey
	// The session is filed under the directory it was launched in, which is the
	// same identity the read path uses: memory.ProjectKey resolves launchDir and
	// launchProject.Project.Root to one key, so what a session writes and what
	// it recalls land in the same scope. The agent workspace root is state, not
	// a project, and naming it here would send every extracted memory to a scope
	// nothing reads.
	sessStore.ConfigureMemoryDefaults(memory.SessionModeFor(cfgRoot), source, launchDir, memory.GitBranch(launchDir))
	// The global approval preset is the posture a session is born with (plan
	// 203 §2b): it is copied into each new session's own permission row, so a
	// later change here reaches only the sessions created afterwards.
	sessStore.SetApprovalPresetDefault(string(cfgRoot.ApprovalPreset.Effective()))
	// Store uploaded originals under the active agent's workspace so they fall
	// inside the agent's allowed roots and can be opened by its file tools.
	fileSvc.WorkspaceRoot = runner.WorkspaceRoot
	// A Runner that cannot be built is a startup failure, not a log line: the
	// alternative was an environment that came up with no agent behind it, and
	// every later symptom (no tools, no skills, an empty model) pointed at the
	// surface instead of at the load that actually failed. The one exception is
	// a home with no usable model yet: the gateway serves, and the first model
	// is added on the web's Settings › Models page — refusing to start would
	// leave that page unreachable (owner 2026-11-07, plan 268 revision). A turn
	// before that lands reports the missing model with that same pointer.
	if err := runner.Load(); err != nil {
		if !run.IsModelSetupIncomplete(err) {
			_ = env.LSP.Close()
			return nil, fmt.Errorf("process agent load: %w", err)
		}
		slog.Warn("no model is configured yet; sign in to the web UI and add one under Settings › Models", "err", err)
	}
	safety.UpdateManagerWithLocalConfig(env.Sandbox, root, cfgRoot, runner.PermissionSnapshot(), nil, runner.ProjectRoot)
	// Deny the other primaries' workspaces before the first turn: the file
	// tools' boundary was set by runner.Load above, but a shell command only
	// meets the boundary inside the sandbox.
	ApplySandboxIsolation(AgentDeps{
		Home: root, Cfg: cfgRoot, Runner: runner, Sandbox: env.Sandbox,
	}, activeAgent)
	env.SetActiveTenantID(activeAgent.ID)
	svc := skill.NewServiceForWorkspace(root, runner.WorkspaceRoot)
	svc.ProjectRoot = runner.ProjectRoot
	svc.OnRefresh = func() error { return turn.RefreshSkills(svc.Home, svc.Workspace(), env.LaunchProject) }
	svc.IsBuiltin = turn.IsBuiltinName
	_ = svc.Refresh()

	if opts.EnableChannels {
		env.Channels = channel.NewRegistry()
	}

	skillHub := skill.NewForWorkspace(root, runner.WorkspaceRoot, launchProject.Project.Root)
	ctxEngine := assembly.NewRuntimeHook(assembly.HookParams{
		Cfg:           cfgRoot,
		Home:          root,
		WorkspaceRoot: runner.WorkspaceRoot,
		Store:         sessStore,
		RunRT:         runSvc,
		SkillHub:      skillHub,
		PrimaryModel:  sessionPrimaryModel(runner, sessStore),
		ModelHit:      sessionModelHit(runner, sessStore),
		ReadStatesProvider: func() []tool.ReadState {
			tools := runner.Tools()
			if tools == nil {
				return nil
			}
			return tools.ReadStates()
		},
		SnapshotWriter: func(sessionID string, snapshot assembly.AssemblyResult) {
			tools := runner.Tools()
			if tools == nil {
				return
			}
			_ = tools.SetContextSnapshot(sessionID, snapshot)
		},
	})
	env.ctxHook = ctxEngine
	hooks := hook.NewAgentPipeline()
	rh := assembly.NewPreHook(cfgRoot, root, runner.WorkspaceRoot)
	env.rulesHook = rh
	rulesHook := rh.Hook()
	planHook := hook.NewPlanModeForWorkspace(root, runner.WorkspaceRoot)
	gitContextRoot := strings.TrimSpace(runner.WorkspaceRoot)
	if gitContextRoot == "" {
		gitContextRoot = root
	}
	hooks.AddCorePreHooks(hook.CorePreHooks{
		ForebrainRules: rulesHook,
		PlanMode:       planHook.Hook(),
		ContextEngine:  ctxEngine.Hook(),
		GitContext: assembly.GitPreHook(func(hook.HookContext) string {
			return gitContextRoot
		}),
	})
	env.ConfigPath = cfgPath
	env.Runner = runner
	env.Hooks = hooks
	if opts.EnableApprovalTTL {
		if ttl := ApprovalTTLFromEnv(); ttl > 0 {
			env.approvalSweepStop = state.StartExpireSweeper(ctx, actionSvc, state.ExpireSweeperConfig{
				TTL:    ttl,
				Reason: "approval_ttl_expired",
				OnExpired: func(c context.Context, actionID string) {
					if runSvc == nil {
						return
					}
					runID, _, ferr := runSvc.FindRunByAction(c, actionID)
					if ferr != nil || strings.TrimSpace(runID) == "" {
						return
					}
					_ = runSvc.ClearWait(c, runID)
					_ = runSvc.SetStatus(c, runID, state.RunStatusFailed)
				},
			})
		}
	}
	if opts.EnableUploads {
		env.Files = fileSvc
	}
	env.wireRunner(runner)
	// The lease is registered only once every failure path is behind us: the
	// renewal goroutine must not outlive an Open that is about to return an
	// error. From here the process is live — its runs are vouched for until
	// Close deregisters it.
	ownerStop, err := runSvc.HoldOwnerLease(ctx)
	if err != nil {
		return nil, fmt.Errorf("register run owner lease: %w", err)
	}
	env.ownerLeaseStop = ownerStop
	// The replica registration is what tells the other replicas of a shared
	// database whether a running conversation belongs here and, when it does
	// not, where to forward to (plan 213 §3.1). It rides on the lease row
	// HoldOwnerLease just created, so it cannot outlive the process either.
	kind, internalAddr := replicaRegistration(opts.ReplicaKind, source, loaded)
	if err := registerReplica(ctx, runSvc, kind, internalAddr, replicaHost()); err != nil {
		ownerStop()
		return nil, fmt.Errorf("register replica: %w", err)
	}
	opened = true
	return env, nil
}

// wireRunner attaches the two process-owned services every Runner needs and
// that a construction site must not have to remember individually: the
// file-reference resolver (upload IDs first, then absolute paths — see
// fileReferenceResolver) and this environment as the in-process subagent
// executor a subagent_run requires. Open wired the base Runner with both by
// hand; a per-project Runner the pool builds must receive the identical pair,
// or a gateway session running on its project's Runner loses subagent_run
// ("subagent requires an in-process executor") and cannot resolve file
// references. env.Files is nil when uploads are disabled, which
// fileReferenceResolver tolerates.
func (env *Environment) wireRunner(r *run.Runner) {
	r.FileResolver = fileReferenceResolver(env.Files, r.AgentName)
	r.SubagentExecutor = env
}

// publishLSPRecommendations hands recommendations from mgr to whichever
// surface is attached to runner when one is made. The sink is read at
// publish time: surfaces attach it after the runner is built, and a
// subagent or fork sharing the parent's manager still reaches the parent
// runner's surface — the reason this is wired here rather than in pkg/run,
// whose sub-runner Load would overwrite the parent's listener.
func publishLSPRecommendations(mgr *lsp.Manager, runner *run.Runner) {
	if mgr == nil || runner == nil {
		return
	}
	mgr.SetRecommendationListener(func(ctx context.Context, rec event.LSPRecommendation) {
		sink := runner.Events
		if sink == nil {
			return
		}
		_ = sink.Publish(context.WithoutCancel(ctx), event.NewRunEvent(
			rec.ID, tool.RunIDFromContext(ctx), tool.ConversationSessionIDFromContext(ctx),
			event.RunEventLSPRecommendation, rec, time.Now()))
	})
}

// fileReferenceResolver resolves the file_id of a persisted file_reference
// back to a path on disk.
//
// Both surfaces a process serves write file references, in two different
// file_id namespaces: the web surface uploads the file and records its upload
// ID, while a terminal attachment is recorded by absolute path because
// turn.BuildSurfaceUserPartsJSON deliberately never copies the bytes into the
// transcript. A resolver that understands only upload IDs therefore fails
// every replayed terminal attachment, and rehydration silently leaves the text
// placeholder — the model never sees the image the user attached. Both
// namespaces have to be covered, upload IDs first so a real upload is never
// mistaken for a path.
func fileReferenceResolver(fileSvc *state.FileStore, agentID string) run.FileReferenceResolver {
	return run.ChainResolver{
		run.FilertResolver{
			Resolve: func(ctx context.Context, fileID string) (string, bool) {
				if fileSvc == nil {
					return "", false
				}
				absPath, _, err := fileSvc.EnsureLocalFile(ctx, agentID, fileID)
				if err != nil || absPath == "" {
					return "", false
				}
				return absPath, true
			},
		},
		run.PathResolver{},
	}
}

// activePrimaryAgent resolves the primary agent this process serves. It falls
// back to the main agent's defaults exactly where config.ActiveStateRoot
// does, so the tenant recorded in the database always names the workspace the
// runtime is actually reading and writing.
func activePrimaryAgent(home string, cfg *appcfg.Root) appcfg.Summary {
	trimmed := strings.TrimSpace(home)
	if resolver, err := appcfg.NewResolver(trimmed, cfg); err == nil {
		if active, err := resolver.Active(); err == nil {
			return active
		}
	}
	return appcfg.Summary{
		ID:            appcfg.ActiveID(trimmed, cfg),
		WorkspaceRoot: appcfg.ActiveStateRoot(trimmed, cfg),
	}
}

// ActiveAgentWorkspace resolves the workspace root of the active primary
// agent using the cached runtime config. Startup prompts that record
// per-agent decisions before a session opens need it; loading it here rather
// than resolving the agent again keeps one definition of "active".
func ActiveAgentWorkspace() (string, error) {
	ctx, err := Resolve()
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(ctx.Home)
	if root == "" {
		var err error
		root, err = home.Root()
		if err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(activePrimaryAgent(root, &ctx.Config).WorkspaceRoot), nil
}
