package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// ServeOptions is what the command line hands the gateway when it starts.
type ServeOptions struct {
	// Out receives the startup banner.
	Out io.Writer
	// Version is this build's version, printed under the banner.
	Version string
	// PrintToken prints the gateway token and a sign-in URL that carries it.
	// The command sets it only for a token the gateway generated for this
	// run: stdout is the one place that token can be read from. A token the
	// operator configured is theirs already and is never printed.
	PrintToken bool
	// Notes are startup notices of the command's own, printed under the banner
	// with the ones the runtime reports.
	Notes []string
	// StepCards is the facts-first card renderer (tool.StepCardViews) the
	// composition edge injects (plan 521C); the tool-step notifications the
	// server renders read it through the environment. Nil keeps every
	// notification on its legacy renderer.
	StepCards tool.StepCardViews
}

// CoreOptions configures one core server: the process environment plus the
// Server assembled around its turn engine. RunServeBlocking and the VS Code
// app server build the same thing; only their surface choices differ.
type CoreOptions struct {
	// OpenOptions is handed to process.Open unchanged.
	OpenOptions process.OpenOptions
	// TurnSessionSource is the ID-prefix source for new sessions
	// (turn.WithSessionSource). It never writes fb_sessions.source.
	TurnSessionSource string
	// RunSurface labels the runs this server starts and the events it
	// publishes.
	RunSurface turn.Surface
	// ExecutorLabel is the run-executor surface label recorded on runs.
	ExecutorLabel string
	// PeerKind is the PeerSurface kind this process registers under.
	PeerKind string
	// EnableStandingWork binds the cron/heartbeat scheduler at startup and
	// on a primary-agent switch. A per-window surface runs none.
	EnableStandingWork bool
	// FailOnRequiredMCP fails a run whose required MCP server did not start,
	// instead of reporting it in a status view. An unattended surface sets it.
	FailOnRequiredMCP bool
}

// CoreServer is one assembled gateway core: the Server and the process
// Environment behind it, plus the stop that tears both down.
type CoreServer struct {
	Server *Server
	Env    *process.Environment
	stop   func()
}

// Close stops the background loops and closes the environment. Idempotent.
func (c *CoreServer) Close() {
	if c == nil || c.stop == nil {
		return
	}
	c.stop()
}

// BuildCoreServer opens the process environment and assembles the gateway
// Server around its turn engine: everything RunServeBlocking did before it
// bound an HTTP listener. The caller owns the result — Close stops the
// reaper, peer service, approval sweeper and auto-continue loop, then closes
// the environment, in the reverse of the order they were started.
func BuildCoreServer(ctx context.Context, opts CoreOptions) (*CoreServer, error) {
	h, err := process.Open(ctx, opts.OpenOptions)
	if err != nil {
		return nil, err
	}
	root := h.Root
	runner := h.Runner
	hooks := h.Hooks
	actionSvc := h.Deps.Actions
	runSvc := h.Deps.RunRT
	fileSvc := h.Files
	memStore := h.Deps.MemoryStore
	sessStore := h.Deps.SessionStore
	chReg := h.Channels
	skillHub := skill.NewForWorkspace(root, runner.WorkspaceRoot, runner.LaunchProject.Project.Root)
	staticDist := strings.TrimSpace(os.Getenv("FOREBRAIN_STATIC_DIST"))
	notifier := event.NewNotifier()
	// gw is declared before the engine so the batch end-of-execution hook can
	// be handed over at construction and still reach the server it serves: the
	// engine outlives every request, so the callback reads the variable, and
	// the assignment below happens before the first turn can run.
	var gw *Server
	core := turn.New(
		turn.WithWorkspaceRoot(runner.StateRoot()),
		// Every turn adopts the current composed configuration before it
		// starts (plan 187): a change written through any surface becomes
		// effective on the next turn here — the websocket, a channel, an
		// approval continuation, a cron fire alike, since all of them run
		// through Submit.
		turn.WithConfigSync(h.SyncConfigFromDB),
		turn.WithPermissionFacade(runner),
		turn.WithRunEventStore(runSvc),
		turn.WithChildRunStore(runSvc),
		turn.WithSessionStore(sessStore),
		// The engine stamps each run's own first-token wait onto fb_runs; the
		// web reload reads it back as the worked line's segment.
		turn.WithFirstTokenStore(sessStore),
		turn.WithForegroundLocker(h.Foreground),
		turn.WithSessionSource(opts.TurnSessionSource),
		// The web /models listing discovers ChatGPT models on this node's own
		// credentials, exactly like /connect does in the terminal.
		turn.WithChatGPTModels(process.NewChatGPTModelsSource(root)),
		// The same node-level discovery for OpenCode: the Console catalog needs
		// no login, and the Go catalog uses whatever this machine is signed in
		// to, so the web model picker shows what this node can actually run.
		turn.WithOpenCodeModels(process.NewOpenCodeModelsSource(root)),
		// The run executor is installed below, once gw exists: its options
		// close over the Server for the goal evaluator.
		// P5-4: refuse to start a turn against a session that is still parked
		// on an approval. Submit has had this gate all along but nothing
		// supplied one, so a channel message arriving while a gate was open
		// started a second run against that session. submitChannelTurn already
		// knows how to report the wait to the user.
		turn.WithApprovalGate(approvalGateOn(root, h.Deps.Config(), runner, runSvc, actionSvc, state.NewProjectStore(h.SQL, runner.AgentName), sessStore)),
		// A batch task's execution is admitted and settled by the engine, so
		// every door into a batch conversation — the websocket, a detached
		// turn, a channel, a scheduled fire — answers with the same codes. Its
		// end is also what tells an integrating system the task finished: the
		// notification goes back through the channel the task came in by, or
		// to the project's own targets (plan 151).
		turn.WithBatchTasks(state.NewProjectStore(h.SQL, runner.AgentName), sessStore, func(endCtx context.Context, end turn.BatchExecutionEnd) {
			if gw != nil {
				gw.notifyBatchExecutionEnd(endCtx, end)
			}
		}),
		// A batch execution's state is the engine's own fact, so the engine
		// publishes it: recorded on the conversation's durable event log and
		// pushed to every page watching it. A page showing a running task then
		// draws the state it was sent instead of asking the task every few
		// seconds, and a page that opens mid-run replays the last one from the
		// snapshot it binds with. gw is read through the variable for the same
		// reason the end hook is: the bus belongs to the server this call
		// builds.
		turn.WithRunEventPublisher(func(pubCtx context.Context, evt event.RunEvent) error {
			if gw == nil {
				return nil
			}
			return gw.RunEvents().Publish(pubCtx, evt)
		}),
	)
	// The pool is built before the first request so project sessions are
	// served by per-project runners from the start.
	h.EnsureRunnerPool()
	gw = &Server{
		Home:   root,
		Core:   core,
		Runner: runner,
		Env:    h,
		// The gateway's own launch project: the global skill routes act on it,
		// as they did when they implicitly resolved the process directory.
		LaunchProject:      h.LaunchProject,
		Projects:           state.NewProjectStore(h.SQL, runner.AgentName),
		Actions:            actionSvc,
		RunRT:              runSvc,
		Files:              fileSvc,
		MemoryStore:        memStore,
		Sessions:           sessStore,
		Hooks:              hooks,
		SkillHub:           skillHub,
		Channels:           chReg,
		Notifier:           notifier,
		StaticDist:         staticDist,
		runControl:         h.Control,
		enableStandingWork: opts.EnableStandingWork,
	}
	if staticDist == "" {
		if fsys, ok := FS(); ok {
			gw.StaticFS = fsys
		}
	}
	// The same wire the terminal makes: the runtime publishes the subagent
	// stream — lifecycle, assistant text, reasoning, usage, provider web search —
	// into a surface sink. The gateway's sink is a bus because it serves more
	// than one connection.
	runner.Events = gw.RunEvents()
	// Every process reaps the runs whose owners stopped renewing: a crashed
	// gateway replica, a terminal that was killed mid-turn. The reap is a
	// compare-and-swap, so whichever process gets there first settles the run,
	// and its ending is reported exactly once, through the session's own event
	// funnel — the same way every other ending is.
	// Lifecycle loops are stopped only by CoreServer.stop (stopOnce) on Close:
	// deferring their stops here in BuildCoreServer would run them immediately
	// on the successful return below and kill every replica's reaper/peers/expiry.
	stopReaper := turn.AbandonedRunReaper{
		Runs:    runSvc,
		Publish: gw.publishGatewayRunEvent,
		Recover: func(context.Context) { gw.recoverResolvedApprovalWaitsOnce() },
		Settle: func(ctx context.Context, sid, rid string) {
			if gw.Core != nil {
				gw.Core.CollectRunDeliverables(ctx, sid, rid)
			}
		},
	}.Start(ctx)
	// The gateway keeps the in-process half of the peer service (plan 195,
	// narrowed by 46022f7c): a conversation's own agents deliver to each other
	// through it, but the gateway registers no peer record, so no other
	// process can address it. Stopped with the reaper, before the environment
	// goes away.
	stopPeers := h.StartPeers(ctx, gw.PeerSurface(opts.PeerKind, opts.RunSurface))
	// The browser bridge (plan 547): this process's socket and record, which
	// the native-messaging host Chrome starts dials. Stopped with the peer
	// registration, before the environment goes away.
	stopBrowser := h.StartBrowser(ctx, "gateway")
	stopApprovalExpiry := state.StartExpireSweeper(ctx, actionSvc, state.ExpireSweeperConfig{
		TTL:    process.ApprovalTTLFromEnv(),
		Reason: "approval_ttl_expired",
		OnExpired: func(expireCtx context.Context, actionID string) {
			gw.expireGatewayApproval(expireCtx, actionID)
		},
	})
	// P8-3/P5-12: both the channel inbound turn and the websocket turn submit
	// through Core.Submit, so the executor is wired here. The label is only the
	// fallback surface — a channel turn carries its own channel id on the
	// request Origin. The goal evaluator is read per turn because it is built
	// from the live config.
	core.SetRunExecutor(h.NewRunExecutor(opts.ExecutorLabel, process.RunExecutorOptions{
		PreviewMax: 4096,
		// An unattended surface (the gateway) sets this: nobody is watching a
		// status line and nobody can press Escape, so a required MCP server that
		// did not come up fails the run — with every required failure named at
		// once — instead of quietly leaving its tools out of the tool table. An
		// interactive surface leaves it false and reports the same failure in
		// its own status view; refusing every turn for the rest of a session
		// nobody can intervene in would be worse than saying what is wrong.
		FailOnRequiredMCP: opts.FailOnRequiredMCP,
	}))
	// A web turn stopped by a spent usage allowance continues by itself once
	// the allowance returns; the engine keeps the wait, and every page watching
	// the session shows it and can cancel it.
	core.SetAutoContinue(gw.autoContinueConfig())
	// The web composer's next-step ghost uses the same engine state machine as
	// the terminal's; the offer and its backoff notice reach every page through
	// the run-event bus (push-only, never replayed).
	core.SetPromptSuggestions(gw.promptSuggestionConfig())
	// /btw (plan 540): the engine keeps each conversation's side questions,
	// and the request one is answered by rides the conversation's own runner.
	// Installed here, the same wiring serves the web page and the VS Code
	// panel.
	core.SetSideQuestions(turn.SideQuestionConfig{Ask: h.SideQuestionAsker()})
	h.OnConfigReload = func(next *config.Root) {
		if next == nil {
			return
		}
		core.SetPromptSuggestionsEnabled(next.EffectiveFeatures().PromptSuggestions)
	}
	// Every subagent execution reports its start and end here, so the engine
	// arms that subagent's own auto-continue the way it arms the
	// conversation's. The surface is declared at registration because the
	// execution's context carries no reliable surface of its own.
	h.OnSubagentExecution = &process.SubagentExecutionHooks{
		Starting: func(workerSessionID string) {
			core.SubagentExecutionStarting(context.Background(), workerSessionID)
		},
		Ended: func(end run.SubagentExecutionEnd) {
			core.SubagentExecutionEnded(context.Background(), turn.SubagentExecutionEnd{
				ConversationSessionID: end.ConversationSessionID,
				WorkerSessionID:       end.WorkerSessionID,
				AgentKey:              end.AgentKey,
				RunID:                 end.RunID,
				Origin:                turn.Origin{Surface: opts.RunSurface},
				Err:                   end.Err,
				AwaitedByDispatcher:   end.AwaitedByDispatcher,
			})
		},
	}
	svc := skill.NewServiceForWorkspace(root, runner.WorkspaceRoot)
	svc.ProjectRoot = runner.LaunchProject.Project.Root
	svc.OnRefresh = func() error { return turn.RefreshSkills(svc.Home, svc.Workspace(), runner.LaunchProject) }
	svc.IsBuiltin = turn.IsBuiltinName
	_ = svc.Refresh()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			// Reverse of the order they were started in, and the environment
			// last: whatever took what it reads away must wait until the loops
			// that read it have stopped.
			core.StopAutoContinue()
			stopApprovalExpiry()
			stopBrowser()
			stopPeers()
			stopReaper()
			h.Close()
		})
	}
	return &CoreServer{Server: gw, Env: h, stop: stop}, nil
}

func RunServeBlocking(ctx context.Context, opts ServeOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	core, err := BuildCoreServer(ctx, CoreOptions{
		OpenOptions: process.OpenOptions{
			EnableUploads:   true,
			EnableChannels:  true,
			EnableTelemetry: true,
			// The gateway starts the sweeper after its durable event bus is wired,
			// so expiration can be observed live instead of only changing SQLite.
			EnableApprovalTTL: false,
			SessionSource:     "webchat",
			// The gateway is the only process that serves the internal endpoints
			// the other replicas forward to (plan 213 §3.1), so it is the only one
			// whose registration carries an address.
			ReplicaKind: state.RunOwnerKindGateway,
			// The gateway serves sessions in many projects with one process: the
			// directory it was started in is not a project, so neither its trust
			// nor its default cwd applies to any session here (R4). Every session
			// runs on its own project's runner instead.
			NoLaunchProject: true,
			StepCards:       opts.StepCards,
		},
		TurnSessionSource:  "web",
		RunSurface:         turn.SurfaceWebChat,
		ExecutorLabel:      "webchat",
		PeerKind:           "gateway",
		EnableStandingWork: true,
		FailOnRequiredMCP:  true,
	})
	if err != nil {
		return err
	}
	defer core.Close()
	gw := core.Server
	h := core.Env
	addr := strings.TrimSpace(h.Deps.Config().Gateway.HTTPAddr)
	if addr == "" {
		addr = "127.0.0.1:6060"
	}
	httpSrv := NewRestServer(addr)
	gw.AttachREST(httpSrv)
	gddHandler := httpSrv.Handler
	chain, err := ServeHTTPChain(h, gw, gddHandler)
	if err != nil {
		return err
	}
	httpSrv.Handler = chain

	signInToken := ""
	if opts.PrintToken {
		signInToken = strings.TrimSpace(h.Deps.Config().Gateway.Auth.Token)
	}
	banner := startupBanner{
		Version:     opts.Version,
		SignInToken: signInToken,
		WebUI:       gw.resolveStaticFS() != nil,
		Notes:       append(append([]string(nil), opts.Notes...), h.ChannelMigrationNotes...),
	}
	return httpSrv.Run(func(a net.Addr) {
		banner.Addr = a
		if opts.Out != nil {
			writeStartupBanner(opts.Out, banner)
		}
	})
}

// bannerArt is the wordmark printed when the gateway starts.
const bannerArt = " _____              _               _\n" +
	"|  ___|__  _ __ ___| |__  _ __ __ _(_)_ __\n" +
	"| |_ / _ \\| '__/ _ \\ '_ \\| '__/ _` | | '_ \\\n" +
	"|  _| (_) | | |  __/ |_) | | | (_| | | | | |\n" +
	"|_|  \\___/|_|  \\___|_.__/|_|  \\__,_|_|_| |_|\n"

type startupBanner struct {
	Version     string   // this build's version, "" prints no version line suffix
	Addr        net.Addr // the address actually bound
	SignInToken string   // set only for a generated token: it and its sign-in link are printed
	WebUI       bool     // true when the web UI is being served
	// Notes are one-off startup notices, printed under the banner. The
	// primary-agent-level channel removal is the first: a channel that was
	// enabled when plan 035 retired the section is named once here.
	Notes []string
}

// displayHost maps an unspecified bind address to loopback for the clickable
// URLs: a browser cannot connect to "0.0.0.0" as a destination.
func displayHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// signInFragmentValue encodes the token for the link's #token= fragment the
// way the sign-in page decodes it (decodeURIComponent): a configured token is
// free text, and an unescaped "&", "#" or "%" in it would cut or corrupt the
// value the page reads back.
func signInFragmentValue(token string) string {
	return strings.ReplaceAll(url.QueryEscape(token), "+", "%20")
}

func writeStartupBanner(w io.Writer, b startupBanner) {
	var out strings.Builder
	out.WriteString(bannerArt)
	if strings.TrimSpace(b.Version) != "" {
		fmt.Fprintf(&out, "Forebrain Harness Gateway %s\n", b.Version)
	} else {
		out.WriteString("Forebrain Harness Gateway\n")
	}

	out.WriteString("\n")
	base := "http://" + displayHost(b.Addr.String())
	if b.WebUI {
		fmt.Fprintf(&out, "Web UI       %s/\n", base)
	}
	// A token generated for this run is printed — the value the sign-in page
	// asks for and an API client sends, and the link that signs a browser in
	// with it. A configured token is not: the banner only says one is required.
	if b.SignInToken != "" {
		fmt.Fprintf(&out, "Sign in      %s/login#token=%s\n", base, signInFragmentValue(b.SignInToken))
		fmt.Fprintf(&out, "Token        %s\n", b.SignInToken)
	} else {
		fmt.Fprintf(&out, "Auth         token\n")
	}
	fmt.Fprintf(&out, "Listening on http://%s\n", b.Addr.String())
	for _, note := range b.Notes {
		if n := strings.TrimSpace(note); n != "" {
			fmt.Fprintf(&out, "Note         %s\n", n)
		}
	}
	_, _ = io.WriteString(w, out.String())
}
