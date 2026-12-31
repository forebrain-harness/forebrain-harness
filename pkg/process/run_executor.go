package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// runExecutor adapts the Environment to turn.RunExecutor, which is the port
// turn.Service.Submit executes through.
//
// This is the piece the design's canonical turn path was missing: Submit,
// TurnRequest and RunExecutor were all defined, but nothing implemented the
// port, so every surface kept assembling run.Options itself. The adapter
// belongs in process rather than in either surface because process is the
// composition root — it is the only package that already holds the runner,
// the hook pipeline, the run store and the controller together, and the only
// one permitted to import concrete implementations.
//
// What it deliberately does NOT do:
//
//   - It does not take the foreground lock. Submit already serializes turns
//     per session through its ForegroundLocker, and session.Locker is a
//     per-id channel semaphore rather than a reentrant mutex, so locking here
//     as well would deadlock the second acquisition against the first.
//   - It does not call Controller.Finish on a run that stopped at an approval
//     gate. Such a run is paused, not finished, and the resume path claims it
//     later; finishing it would let a concurrent turn start against a session
//     that still has an open gate.
type runExecutor struct {
	env     *Environment
	surface string
	opts    RunExecutorOptions
}

// runSkillSelections converts the turn-facing skill selections to the run
// package's copy of the same pair. run must not import turn, so the two types
// stay separate and this is the one boundary that bridges them.
func runSkillSelections(selections []turn.SkillSelection) []run.SkillSelection {
	out := make([]run.SkillSelection, 0, len(selections))
	for _, selection := range selections {
		out = append(out, run.SkillSelection{Name: selection.Name, Path: selection.Path})
	}
	return out
}

// RunExecutorOptions carries the per-surface extension points that genuinely
// cannot be derived from a TurnRequest. Everything else the executor needs is
// either on the Environment or in the request itself; anything added here
// should be something one surface does and another legitimately does not.
type RunExecutorOptions struct {
	// PreviewMax bounds the stored input preview. Zero means run's default.
	PreviewMax int
	// BeforeAgent runs after the run row exists and before the agent starts.
	// The TUI uses it to attach its event mirror to the new run ID.
	BeforeAgent func(agentCtx context.Context, runID, sessionID, input string) error
	// Finish releases the run once it is no longer executing. A surface that
	// hangs its own bookkeeping off the controller's finished-transition
	// supplies it here, because that transition fires exactly once: the TUI
	// applies a config reload deferred during the run from it, and a second
	// Finish issued by the executor would consume the transition and strand
	// the reload forever. Nil releases through the environment's controller,
	// which is what a surface with no such bookkeeping wants.
	Finish func(runID string)
	// FailOnRequiredMCP makes a run whose MCP generation has a failed required
	// server fail before the agent starts, with every required failure
	// aggregated. It is what a non-interactive surface sets: nobody is watching
	// the status line there, so a required server that did not come up must stop
	// the run instead of quietly leaving its tools out. An interactive surface
	// leaves it false and reports the failure in its own status view, because
	// refusing every turn for the rest of the session would make that session
	// unusable rather than informative.
	FailOnRequiredMCP bool
}

// NewRunExecutor builds the turn.RunExecutor for this environment. surface
// names the caller for hook and telemetry purposes ("tui", "webchat",
// a channel id); it becomes HookContext.Channel, which hooks branch on.
func (env *Environment) NewRunExecutor(surface string, opts RunExecutorOptions) turn.RunExecutor {
	return &runExecutor{env: env, surface: strings.TrimSpace(surface), opts: opts}
}

func (x *runExecutor) Run(ctx context.Context, req turn.TurnRequest, started func(runID string)) (*agent.Result, error) {
	// A nil Runner or Hooks is deliberately NOT an error here. run.Run treats
	// that as "nothing is wired to run, so this turn is a no-op" and returns a
	// nil result with a nil error; a session with no agent behind it still
	// persists the user's message and reports success. Only a missing executor
	// is a wiring fault, so that is all this guards.
	if x == nil || x.env == nil {
		return nil, turn.ErrNoRunExecutor
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return nil, turn.ErrSessionID
	}
	// A run belongs to a conversation, and the run row references the session
	// row: the conversation is recorded for the bound primary agent before its
	// run is. A surface that opened the session already has it; the first
	// message of a channel conversation has not. The upsert is also the tenant
	// check — a session another agent owns is refused before any work.
	// Resolve the session's owning tenant store so tenant B's turn writes to
	// tenant B's store even while tenant A is the process's active preference.
	// A row that does not exist yet is born under the active tenant (or the
	// caller's pre-created row, as openclaw compat EnsureAt does).
	tenStore := x.env.sessionStoreFor(ctx, sid)
	if tenStore == nil {
		return nil, fmt.Errorf("session store unavailable for tenant session %s", sid)
	}
	if err := tenStore.Ensure(ctx, sid, sid); err != nil {
		return nil, err
	}

	channel := strings.TrimSpace(req.Origin.ChannelID)
	if channel == "" {
		channel = x.surface
	}
	trigger := strings.TrimSpace(req.Trigger)
	if trigger == "" {
		trigger = "user"
	}
	hc := hook.HookContext{
		SessionID: sid,
		Channel:   channel,
		Trigger:   trigger,
		RawInput:  req.RawInput,
	}

	// One shared context builder for every surface. A hand-rolled variant of
	// this is what once let one surface write plans to a directory other than
	// the one the plan-mode reminder names, so this must stay the only way an
	// agent context is seeded here.
	agBase := AgentContextForProject(ctx, x.env.stateRootForSession(ctx, sid), sid, x.env.SessionProjectKey(ctx, sid), x.env.SessionProjectRoot(ctx, sid))
	// The one place a turn's skills become run metadata, whatever surface
	// submitted it. A turn can name several skills (a leading command plus
	// mid-sentence references, or several references), so the list wins when
	// present and the single pair is the fallback for a caller that only has
	// one.
	if len(req.Skills) > 0 {
		agBase = run.WithExplicitSkillSelections(agBase, runSkillSelections(req.Skills))
	} else if req.SkillName != "" || req.SkillPath != "" {
		agBase = run.WithExplicitSkillSelection(agBase, req.SkillName, req.SkillPath)
	}
	// A cancelled or failed turn must still persist the tool calls and results
	// it already completed, otherwise the next turn rebuilds context from a
	// transcript that is missing work the user watched happen.
	//
	// A caller that installed its own capture keeps it. The TUI does exactly
	// that — it holds the capture in order to render and persist the partial
	// turn itself — and overwriting the context value here would leave that
	// one empty, so a cancelled turn would silently lose everything the user
	// had already watched happen.
	capture := run.PartialSessionCaptureFromContext(agBase)
	ownsCapture := capture == nil
	if ownsCapture {
		capture = run.NewPartialSessionCapture()
		agBase = run.WithPartialSessionCapture(agBase, capture)
	}

	var runID string

	// One resolution, one fact source: the barrier and the required-server check
	// below must be about the same Runner the turn executes on. The pooled
	// Runner is shared by every session in this project, so its generation is a
	// shared resource — this waits for it, and never cancels it.
	//
	// This is the start-a-turn resolution, so it never falls back to the base
	// runner: a conversation whose project directory is gone, or which belongs
	// to no project this process can serve, has no runner and the turn fails
	// rather than running on a sandbox derived from the wrong directory.
	runner, runnerErr := x.env.RunnerForTurn(ctx, sid)
	if runnerErr != nil {
		slog.Error("turn cannot start: no runner for the session", "session", sid, "err", runnerErr)
		return nil, runnerErr
	}
	// The turn's context carries the conversation's project type so the
	// process-wide hooks (rules injection) can vary by it without knowing
	// which runner serves the turn.
	agBase = tool.WithProjectType(agBase, runner.ProjectType())
	// A batch execution runs in its own task workspace, carries the task
	// context the model is told about, and takes no input: this is the one
	// place the turn's environment is built, so it is where all three are
	// fixed. A conversation that is not an execution has nothing to run — a
	// batch conversation without a task is refused rather than run somewhere
	// nobody can find its work.
	if runner.ProjectType() == state.ProjectTypeBatch {
		projects := x.env.Tenant(x.env.tenantIDForSession(ctx, sid)).ProjectStore
		if projects == nil {
			return nil, fmt.Errorf("project store unavailable for session %s", sid)
		}
		exec, task, ok, err := projects.ExecutionForSession(ctx, sid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &turn.BatchRefusal{Code: turn.BatchCodeNoTask, Message: "this batch conversation has no task execution"}
		}
		for _, dir := range []string{"inputs", "outputs", ".work"} {
			if err := os.MkdirAll(filepath.Join(exec.Workspace, dir), 0o755); err != nil {
				return nil, fmt.Errorf("task workspace %s: %w", exec.Workspace, err)
			}
		}
		agBase = tool.WithTaskWorkspace(agBase, exec.Workspace)
		agBase = tool.WithTaskContext(agBase, turn.BatchTaskContext(task, exec))
		// The execution's filesystem boundary travels with the turn, one value
		// for both enforcement layers: the OS sandbox pkg/safety builds and the
		// read/write checks of every in-process file tool (plans/216).
		agBase = tool.WithBatchBoundary(agBase, runner.BatchBoundaryFor(exec.Workspace))
		if x.env.Control != nil {
			x.env.Control.SessionQueue(sid).Close()
		}
	}
	if x.opts.FailOnRequiredMCP {
		if err := awaitRequiredMCP(ctx, runner); err != nil {
			return nil, err
		}
	}
	res, _, err := run.Run(run.Options{
		RunRT:                  x.env.deps().RunRT,
		Runner:                 runner,
		Hooks:                  x.env.Hooks,
		AgBase:                 agBase,
		HC:                     hc,
		Input:                  req.UserText,
		InputParts:             req.Parts,
		PreviewMax:             x.opts.PreviewMax,
		RunIDOut:               &runID,
		SuperviseExistingRunID: req.ExistingRunID,
		AgBaseIsRunContext:     req.AgentContextIsRunContext,
		ParentRunID:            req.ParentRunID,
		Control:                x.env.Control,
		InputRuntime:           run.TurnInputRuntimeFromContext(agBase),
		GoalObjective:          strings.TrimSpace(req.GoalObjective),
		BeforeAgent: func(agentCtx context.Context, id, sessionID, input string) error {
			// The run row exists by now, so this is the first moment the real
			// run ID is knowable. Submit publishes turn_started from here.
			if started != nil {
				started(id)
			}
			if x.opts.BeforeAgent != nil {
				return x.opts.BeforeAgent(agentCtx, id, sessionID, input)
			}
			return nil
		},
	})

	// A run that stopped at an approval gate is paused, not finished: the
	// resume path owns it from here and will finish it. Finishing it now would
	// free the session for a concurrent turn while a gate is still open.
	//
	// A caller that supplied its own run id owns that run's lifecycle and
	// finishes it itself. That is not a preference: the gateway's websocket
	// turn finalises its queued input before finishing, and Controller.Finish
	// clears the queue, so finishing here would make that finalisation a no-op
	// and silently drop the pending-input report.
	if !run.IsRequiresAction(err) && strings.TrimSpace(req.ExistingRunID) == "" {
		if x.opts.Finish != nil {
			x.opts.Finish(runID)
		} else {
			x.env.Control.Finish(runID)
		}
	}
	// The turn's measured context budget, filed once by the engine: the one row
	// every surface's reload reads and the one broadcast every footer's final
	// refresh follows (the terminal repaints from the event; the web receives it
	// as a run_event). Filed for every ended turn — completed, cancelled or
	// failed — but not for one paused at an approval gate: its run has not ended,
	// and the resume path files it when it does.
	if !run.IsRequiresAction(err) {
		run.PublishContextBudget(runner, runID, sid)
		run.PublishSessionRate(runner, runID, sid)
	}
	// Only persist what this executor owns. A caller that supplied its own
	// capture is persisting from it too, and doing both would write the same
	// partial turn to the transcript twice.
	if err != nil && ownsCapture {
		x.env.persistPartialTurn(sid, runID, capture)
	}
	// run and turn describe an approval gate with different types, and the
	// adapter is the seam that owns the translation: run raises
	// tool.RequiresActionError, while Submit recognises only turn.WaitingError
	// and would otherwise classify a perfectly normal approval pause as a
	// failed turn. Handing the error straight through is what made a gated
	// turn report status "failed" the first time this path was ever executed.
	if waiting := x.waitingError(sid, err); waiting != nil {
		return res, waiting
	}
	return res, err
}

// waitingError converts run's approval-gate error into turn's, projecting the
// typed approval request the surfaces render from. It returns nil when err is
// not an approval gate.
func (x *runExecutor) waitingError(sessionID string, err error) *turn.WaitingError {
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		return nil
	}
	request, _, _ := turn.BuildToolApprovalRequest(turn.ApprovalSource{
		SessionID:    sessionID,
		ActionID:     rae.ActionID,
		RunID:        rae.RunID,
		ToolName:     rae.ToolName,
		ActionKind:   rae.ActionKind,
		ToolInput:    rae.ToolInput,
		AgentID:      rae.AgentID,
		SubagentType: rae.SubagentType,
	}, x.env.Runner)
	return &turn.WaitingError{
		Request: &request,
		Resume: &turn.ApprovalResumeState{
			ActionID:        rae.ActionID,
			ToolName:        rae.ToolName,
			SessionSnapshot: rae.SessionSnapshot,
		},
		Cause: err,
	}
}

// stateRoot is the active primary agent's per-agent state root. Both surfaces
// derive it the same way; the executor uses the one on the Environment so a
// surface cannot supply a different one.
func (env *Environment) stateRoot() string {
	if env == nil {
		return ""
	}
	return appcfg.ActiveStateRoot(strings.TrimSpace(env.Root), env.deps().Config())
}

// sessionProject is the one resolution of the project a session belongs to, for
// both the key plan state lives under and the root its plans/ directory sits in.
func (env *Environment) stateRootForSession(ctx context.Context, sessionID string) string {
	if env == nil {
		return ""
	}
	t := env.Tenant(env.tenantIDForSession(ctx, sessionID))
	if root := strings.TrimSpace(t.Summary.WorkspaceRoot); root != "" {
		return root
	}
	return env.stateRoot()
}

func (env *Environment) sessionProject(ctx context.Context, sessionID string) (state.Project, bool) {
	if env == nil || env.SQL == nil {
		return state.Project{}, false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return state.Project{}, false
	}
	projects := env.Tenant(env.tenantIDForSession(ctx, sessionID)).ProjectStore
	if projects == nil {
		return state.Project{}, false
	}
	project, ok, err := projects.ProjectForSession(ctx, sessionID)
	if err != nil || !ok {
		return state.Project{}, false
	}
	return project, true
}

// SessionProjectKey is the key a session's project-scoped state lives under:
// its project's key (state.ProjectKeyForRoot of the project root), or "" when
// the session belongs to no project. A gateway process has no launch project of
// its own (OpenOptions.NoLaunchProject), so the base Runner.ProjectKey is empty
// while the session runs on a project runner whose key is set — reading the base
// runner's key would name a directory other than the one the session writes to.
//
// A workshop session (and any other project-less conversation) keeps "" — its
// plan files belong under the project-less directory, which is where they have
// always lived. A store that cannot be read also yields "".
func (env *Environment) SessionProjectKey(ctx context.Context, sessionID string) string {
	project, ok := env.sessionProject(ctx, sessionID)
	if !ok {
		return ""
	}
	return state.ProjectKeyForRoot(project.Root)
}

// SessionProjectRoot is the session's project root, which is what resolves the
// plans/ directory plan mode writes into. It is resolved from the session's own
// project for the same reason SessionProjectKey is: the process's launch project
// is not the session's.
func (env *Environment) SessionProjectRoot(ctx context.Context, sessionID string) string {
	project, ok := env.sessionProject(ctx, sessionID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(project.Root)
}

// persistPartialTurn writes the tool calls and results a failed or cancelled
// turn already completed. Without it a transient LLM error drops everything
// the assistant produced this turn: the session store holds only the user
// message, and the next turn rebuilds context from scratch, losing work the
// user watched happen.
func (env *Environment) persistPartialTurn(sessionID, runID string, capture *run.PartialSessionCapture) {
	if env == nil || capture == nil {
		return
	}
	pending := capture.Snapshot()
	if len(pending) == 0 {
		return
	}
	// Partial rows belong to the session's own tenant, never to whichever
	// agent is active when a background run stops. Errors are logged with
	// session and run identity instead of discarded.
	ss := env.sessionStoreFor(context.Background(), sessionID)
	if ss == nil {
		slog.Error("partial transcript store unavailable", "session_id", sessionID, "run_id", runID)
		return
	}
	if err := ss.AppendMessageSequenceForRun(context.Background(), sessionID, runID, pending, "", ""); err != nil {
		slog.Error("partial transcript append failed", "session_id", sessionID, "run_id", runID, "err", err)
	}
}

// Tools is the active primary agent's tool state.
//
// R4 makes the Environment the place callers ask for it, rather than reaching
// through the Runner. The Runner still builds it during Load — registering
// tools, MCP servers and skills is execution setup — but "which tool state
// does this process use" is a composition question, and routing every caller
// through the composition root is what lets the Runner eventually stop being
// the answer.
//
// Subagents are deliberately not served from here: Factory.NewIsolatedRunner
// gives each one its own state, because a subagent that shared the primary
// agent's would inherit approvals and filesystem policy scoped to a different
// workspace.
func (env *Environment) Tools() *tool.State {
	if env == nil || env.Runner == nil {
		return nil
	}
	return env.Runner.Tools()
}

// PlanReviewer runs the plan review as a first-class subagent: dispatched
// through the same path subagent_run uses, so it appears in the agent roster,
// owns a per-agent view the user can open from that roster, streams its
// assistant text, reasoning and tool calls into that view, and can be stopped
// from the roster row like any other subagent. The only differences are who
// asks for it (the exit-plan approval) and which model answers (the one the
// user picked).
//
// It implements turn.Reviewer for turn.RunPlanReview, the shared review flow
// both surfaces call. Everything review-specific that is genuinely a surface
// concern arrives as a field — the step hook that publishes the reviewer's
// tool steps, the approval func that answers its own tool gates — because a
// surface that passes neither would replay plan 015's bugs: a reviewer whose
// work is invisible and whose tools cannot be approved.
//
// The dispatch coordinates (conversation session, gated parent run, review
// id as the dispatching tool call) already travel on the context RunPlanReview
// hands Review; what this adds on top is only its own step hook.
type PlanReviewer struct {
	Runner    *run.Runner
	Model     turn.Model
	Config    *appcfg.Root
	AgentName string
	StepHook  tool.StepHook
	Approve   run.PlanReviewApprovalFunc
}

// Review runs one review to its verdict. A request that carries Again does
// not dispatch a new reviewer: it continues the previous review's subagent
// conversation, so the reviewer re-judges the revision with its earlier
// investigation already in context. The model row check is shared with the
// fresh path — both rounds run on the reviewer the user picked.
func (r *PlanReviewer) Review(ctx context.Context, req turn.Request) (turn.PlanReviewResult, error) {
	if r == nil || r.Runner == nil {
		return turn.PlanReviewResult{}, fmt.Errorf("plan review requires a runner")
	}
	if strings.TrimSpace(req.Plan) == "" {
		return turn.PlanReviewResult{}, turn.ErrNoPlan
	}
	modelID, err := planReviewModelRow(r.Config, r.AgentName, r.Model)
	if err != nil {
		return turn.PlanReviewResult{}, err
	}
	// The reviewer's own configuration is what an empty level leaves in charge
	// (run.ConfiguredModelClientWithEffort): a level picked on the approval
	// card's second screen is what overrides it.
	override := run.SubagentModelOverride{
		ModelID: modelID, Provider: r.Model.Provider, Model: r.Model.Model,
		Effort: strings.TrimSpace(r.Model.Effort),
	}
	task := turn.BuildReReviewPrompt(req)
	if req.Again == nil {
		task = turn.BuildPrompt(req)
	}
	runCtx := tool.WithStepHook(ctx, r.StepHook)
	started := time.Now()
	var text string
	if req.Again != nil {
		text, err = r.Runner.ContinuePlanReviewSubagent(runCtx, req.Again.TaskID, task, r.Approve)
	} else {
		text, err = r.Runner.RunPlanReviewSubagent(runCtx, task, override, r.Approve)
	}
	if err != nil {
		return turn.PlanReviewResult{}, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return turn.PlanReviewResult{}, fmt.Errorf("%s returned an empty review", r.Model.Display())
	}
	return turn.PlanReviewResult{Model: r.Model, Text: text, Duration: time.Since(started)}, nil
}

// planReviewModelRow names the configured row one review runs on: the row the
// user picked, or — for a request that carries no id (an approval recorded or
// a client built before ids existed) — the row its provider/model pair has
// always resolved to. The row is checked here, before the run opens, so a row
// that is no longer configured fails the review instead of quietly running a
// twin.
func planReviewModelRow(cfg *appcfg.Root, agentName string, model turn.Model) (string, error) {
	modelID := strings.TrimSpace(model.ID)
	if modelID == "" {
		modelID = run.ModelIDForAgentModel(cfg, agentName, model.Provider, model.Model)
	}
	// The row is resolved at the level the review will run at, so a level the
	// row's protocol cannot send fails here — before the run opens — instead of
	// reaching a client that would drop it.
	if _, err := run.ConfiguredModelClientWithEffort(cfg, agentName, modelID, model.Provider, model.Model, strings.TrimSpace(model.Effort)); err != nil {
		return "", err
	}
	return modelID, nil
}
