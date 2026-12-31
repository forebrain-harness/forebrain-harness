// Subagents: the tool surface, dispatch, model override, output, and host port.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/anthropic"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/opencode"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/google/uuid"
)

// newSubagentTaskID returns a globally unique subagent task id. The roster and
// on-disk history dedup on task_id, so this must be collision-free even when
// many fanout tasks are dispatched in the same instant. A previous
// time.Now().UnixNano() scheme collided under concurrent dispatch (the clock
// can return the same nanosecond to simultaneous goroutines), collapsing
// distinct subagents onto one row; uuid removes that failure mode.
func newSubagentTaskID() string {
	return "subagent-" + uuid.NewString()
}

// getSubagentFlight returns a buffered channel that acts as a concurrency
// semaphore to limit the number of simultaneously running agent.
//
// Mechanism:
//  1. The channel has capacity = maxParallelSubagentsFromFactory(fac). It is used
//     purely as a counter; the concrete values sent through it are irrelevant.
//  2. Sending (flight <- struct{}{}) acquires a slot. If the current concurrency
//     is below the cap the send succeeds immediately; if at the cap it blocks.
//  3. The caller simultaneously selects on ctx.Done() so that a blocked send
//     can be aborted on context cancellation (timeout / user interrupt).
//  4. The caller defers a receive (<-flight) to release the slot when the
//     subagent finishes, letting the next waiter proceed.
//
// As a safety net, a capacity ≤ 0 (which is separately guarded by
// guardSubagentTool) is clamped to 1 to avoid a zero-buffer channel that would
// deadlock when there is no receiver.
func getSubagentFlight(fac Factory) chan struct{} {
	r := fac.Owner
	if r == nil {
		cap := maxParallelSubagentsFromFactory(fac)
		if cap <= 0 {
			cap = 1
		}
		return make(chan struct{}, cap)
	}
	return r.subagentFlight.get(func() int { return maxParallelSubagentsFromFactory(fac) })
}

// subagentSemaphore is the lazily-sized concurrency limit for one Runner's
// subagents. It bundles the channel with the sync.Once that sizes it, so the
// two cannot be separated — a Runner holding the channel without its Once
// would re-make it per call and stop limiting anything.
type subagentSemaphore struct {
	once sync.Once
	ch   chan struct{}
}

// get returns the semaphore, sizing it on first use from capacity. A capacity
// of zero or less is clamped to 1: a zero-buffer channel would deadlock on the
// first send, since nothing receives until a subagent finishes.
func (s *subagentSemaphore) get(capacity func() int) chan struct{} {
	s.once.Do(func() {
		n := capacity()
		if n <= 0 {
			n = 1
		}
		s.ch = make(chan struct{}, n)
	})
	return s.ch
}

// The "worktree" sentence every dispatch tool carries is one fixed wording
// (not configuration), so the three arguments below spell it identically: a
// struct tag cannot name a constant.
type SubagentInput struct {
	Title        string `json:"title" jsonschema:"description=Short 3-6 word title naming this task. Shown in the agent roster and on the task card; the prompt itself is never shown there."`
	Task         string `json:"task" jsonschema:"description=Task for an isolated agent run with the same model configuration."`
	SubagentType string `json:"subagent_type,omitempty" jsonschema:"description=Optional subtype. Omit for fork-style run; set for fresh typed subagent."`
	// Worktree is described with jsonschema_description, not the key=value
	// form: the sentence carries a comma, and a jsonschema tag is truncated at
	// the first one (TestJSONSchemaDescriptionTagsSurviveReflection).
	Worktree string `json:"worktree,omitempty" jsonschema_description:"Optional git worktree to run this subagent in: a short kebab-case name. The worktree is created at <main worktree>/.worktrees/<name> on a new branch <name> from HEAD, and every file and shell tool of the subagent works inside it. Omit to run in the conversation's directory."`
	// Model is a configured row id, never a provider/model pair: two rows of
	// one pair are two models. The description is fixed text on purpose — it
	// must not enumerate the models or name the tool that lists them (that
	// tool rides a request only while the roster is non-empty), or a table
	// edit or the roster state would change the tool definition and every
	// cached prompt prefix with it.
	Model string `json:"model,omitempty" jsonschema_description:"Optional id of a configured model you may run a subagent on. Omit to use the model this subagent type is configured with, else the conversation's model."`
	// ReasoningEffort is fixed text for the same reason as Model: it names no
	// model and no tool, so the definition never moves with the table.
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema_description:"Optional thinking level for this subagent: one of the chosen model's levels, or a level for the conversation's own model when model is omitted. Omit to run at the model's default thinking level."`
}

type SubagentSendInput struct {
	Title        string `json:"title" jsonschema:"description=Short 3-6 word title naming this task. Shown in the agent roster and on the task card; the prompt itself is never shown there."`
	Task         string `json:"task" jsonschema:"description=Task for an isolated agent run that should continue asynchronously."`
	SubagentType string `json:"subagent_type,omitempty" jsonschema:"description=Optional subtype. Omit for fork-style run; set for fresh typed subagent."`
	// Worktree is described with jsonschema_description, not the key=value
	// form: the sentence carries a comma, and a jsonschema tag is truncated at
	// the first one (TestJSONSchemaDescriptionTagsSurviveReflection).
	Worktree string `json:"worktree,omitempty" jsonschema_description:"Optional git worktree to run this subagent in: a short kebab-case name. The worktree is created at <main worktree>/.worktrees/<name> on a new branch <name> from HEAD, and every file and shell tool of the subagent works inside it. Omit to run in the conversation's directory."`
	// Model is a configured row id; see SubagentInput.Model.
	Model string `json:"model,omitempty" jsonschema_description:"Optional id of a configured model you may run a subagent on. Omit to use the model this subagent type is configured with, else the conversation's model."`
	// ReasoningEffort is fixed text; see SubagentInput.ReasoningEffort.
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema_description:"Optional thinking level for this subagent: one of the chosen model's levels, or a level for the conversation's own model when model is omitted. Omit to run at the model's default thinking level."`
}

type SubagentContinueInput struct {
	TaskID  string `json:"task_id,omitempty" jsonschema:"description=Async subagent task id returned by subagent_send or subagent_run."`
	RunID   string `json:"run_id,omitempty" jsonschema:"description=Child run id when available."`
	Message string `json:"message" jsonschema:"description=Self-contained follow-up instructions for the selected subagent."`
	// Model is fixed text for the same reason as SubagentInput.Model: it names
	// no model and no tool, so the definition never moves with the table.
	Model string `json:"model,omitempty" jsonschema_description:"Optional id of a configured model to run this continuation on. Omit to keep the model the subagent already runs on."`
	// ReasoningEffort is fixed text; see SubagentInput.ReasoningEffort. The
	// continuation keeps its current level when this is empty (owner 2026-11-20).
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema_description:"Optional thinking level for this continuation, one of the levels the subagent's model supports. Omit to keep the level the subagent already runs at."`
	// RunInBackground runs the continuation with subagent_send's lifecycle
	// instead of blocking this tool call until it ends.
	RunInBackground bool `json:"run_in_background,omitempty" jsonschema_description:"When true, return immediately and run the continuation in the background: the final report arrives as a peer message on completion (waking you if your turn ended) and a usage-limit failure self-continues after reset. Use true for non-trivial follow-ups so peer messages stay prompt."`
}

type SubagentLookupInput struct {
	TaskID string `json:"task_id,omitempty" jsonschema:"description=Async subagent task id returned by subagent_send or subagent_run."`
	RunID  string `json:"run_id,omitempty" jsonschema:"description=Child run id when available."`
}

// SubagentWaitInput is the wait tool's input: the same lookup target plus the
// wait budget. status and close take SubagentLookupInput so they do not
// advertise a timeout they ignore.
type SubagentWaitInput struct {
	TaskID    string `json:"task_id,omitempty" jsonschema:"description=Async subagent task id returned by subagent_send or subagent_run."`
	RunID     string `json:"run_id,omitempty" jsonschema:"description=Child run id when available."`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"description=Optional wait timeout in milliseconds for subagent_wait (default 60000). Returns earlier on any incoming peer or user message."`
}

type SubagentListInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"description=Maximum number of subagents to return. Default 20."`
}

type FanoutInput struct {
	Tasks       []SubagentTask `json:"tasks" jsonschema:"minItems=1" jsonschema_description:"List of tasks to run concurrently in isolated agents."`
	MaxParallel int            `json:"max_parallel" jsonschema:"minimum=1" jsonschema_description:"Required positive number of tasks to run in parallel. Must be greater than 0. Capped by agents.defaults.execution.max_parallel_subagents."`
	FailFast    bool           `json:"fail_fast,omitempty" jsonschema:"description=If true stop all tasks on first failure. Default false (partial failure allowed)."`
}

type SubagentTask struct {
	Title        string `json:"title" jsonschema:"description=Short 3-6 word title naming this task. Shown in the agent roster and on the task card; the prompt itself is never shown there."`
	Prompt       string `json:"prompt" jsonschema:"description=Task prompt for the subagent."`
	SubagentType string `json:"subagent_type,omitempty" jsonschema:"description=Optional subtype for this task."`
	// Worktree is described with jsonschema_description, not the key=value
	// form: the sentence carries a comma, and a jsonschema tag is truncated at
	// the first one (TestJSONSchemaDescriptionTagsSurviveReflection).
	Worktree string `json:"worktree,omitempty" jsonschema_description:"Optional git worktree to run this subagent in: a short kebab-case name. The worktree is created at <main worktree>/.worktrees/<name> on a new branch <name> from HEAD, and every file and shell tool of the subagent works inside it. Omit to run in the conversation's directory."`
	// Model is a configured row id; see SubagentInput.Model.
	Model string `json:"model,omitempty" jsonschema_description:"Optional id of a configured model you may run a subagent on. Omit to use the model this subagent type is configured with, else the conversation's model."`
	// ReasoningEffort is fixed text; see SubagentInput.ReasoningEffort.
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema_description:"Optional thinking level for this subagent: one of the chosen model's levels, or a level for the conversation's own model when model is omitted. Omit to run at the model's default thinking level."`
}

func subagentTypeEnumValues(cat SubagentCatalog) []any {
	names := cat.publicNames()
	out := make([]any, 0, len(names))
	for _, name := range names {
		out = append(out, name)
	}
	return out
}

func patchSubagentTypeEnum(cat SubagentCatalog, schema map[string]any, fieldPath []string) error {
	prop, err := schemaObjectAt(schema, fieldPath...)
	if err != nil {
		return err
	}
	prop["enum"] = subagentTypeEnumValues(cat)
	prop["description"] = cat.EnumDescription()
	removeRequiredAtPath(schema, ownerPathForFieldPath(fieldPath), "subagent_type")
	return nil
}

func schemaObjectAt(schema map[string]any, path ...string) (map[string]any, error) {
	cur := any(schema)
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("subagent schema path %v reached non-object", path)
		}
		if _, exists := m[key]; !exists {
			if err := expandLocalSchemaRef(schema, m); err != nil {
				return nil, err
			}
		}
		cur = m[key]
	}
	prop, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("subagent schema path %v is not an object", path)
	}
	return prop, nil
}

func expandLocalSchemaRef(root, target map[string]any) error {
	raw, ok := target["$ref"].(string)
	if !ok || !strings.HasPrefix(raw, "#/") {
		return nil
	}
	resolved, err := resolveLocalSchemaRef(root, raw)
	if err != nil {
		return err
	}
	for k, v := range resolved {
		if _, exists := target[k]; !exists {
			target[k] = v
		}
	}
	delete(target, "$ref")
	return nil
}

func resolveLocalSchemaRef(root map[string]any, ref string) (map[string]any, error) {
	cur := any(root)
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("subagent schema ref %q reached non-object", ref)
		}
		next, ok := m[part]
		if !ok {
			return nil, fmt.Errorf("subagent schema ref %q missing %q", ref, part)
		}
		cur = next
	}
	resolved, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("subagent schema ref %q is not an object", ref)
	}
	return resolved, nil
}

func ownerPathForFieldPath(fieldPath []string) []string {
	if len(fieldPath) >= 2 && fieldPath[len(fieldPath)-2] == "properties" {
		return append([]string(nil), fieldPath[:len(fieldPath)-2]...)
	}
	return nil
}

func removeRequiredAtPath(schema map[string]any, ownerPath []string, field string) {
	owner, err := schemaObjectAt(schema, ownerPath...)
	if err != nil {
		return
	}
	required, ok := owner["required"].([]any)
	if !ok || len(required) == 0 {
		return
	}
	next := required[:0]
	for _, item := range required {
		if fmt.Sprint(item) != field {
			next = append(next, item)
		}
	}
	owner["required"] = next
}

func subagentSchemaRaw(cat SubagentCatalog, t reflect.Type, fieldPath []string) json.RawMessage {
	raw := tool.SchemaForInputType(t)
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return raw
	}
	if err := patchSubagentTypeEnum(cat, schema, fieldPath); err != nil {
		return raw
	}
	out, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return out
}

func applySubagentTypeEnumToTool(t *llm.Tool, cat SubagentCatalog, fieldPath []string) error {
	if t == nil {
		return nil
	}
	raw, err := json.Marshal(t.InputSchema())
	if err != nil {
		return err
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return err
	}
	if err := patchSubagentTypeEnum(cat, schema, fieldPath); err != nil {
		return err
	}
	if err := t.SetInputSchema(schema); err != nil {
		return err
	}
	removeRequiredAtPath(t.InputSchema(), ownerPathForFieldPath(fieldPath), "subagent_type")
	return nil
}

func lifecycleToolInputSchema(cat SubagentCatalog, name string, t reflect.Type) json.RawMessage {
	if name == "subagent_send" {
		return subagentSchemaRaw(cat, t, []string{"properties", "subagent_type"})
	}
	return tool.SchemaForInputType(t)
}

type FanoutResult struct {
	Index        int    `json:"index"`
	Title        string `json:"title,omitempty"`
	Task         string `json:"task"`
	SubagentType string `json:"subagent_type,omitempty"`
	Output       string `json:"output,omitempty"`
	Error        string `json:"error,omitempty"`
	OK           bool   `json:"ok"`
	// Status is "cancelled" for a task whose subagent the user stopped; empty
	// otherwise, when OK and Error tell the outcome.
	Status string `json:"status,omitempty"`
	// TaskID is set on success, subagent failure and stop; RanFor — the
	// elapsed the engine's own reading spells ("8h 32m 48s") — is set when it
	// succeeded or failed (a stopped task gets no RanFor). ResetsAt is set on
	// failure; Next is set on failure (how to continue) or on a stop (stop
	// advice). Plain-error, skipped or never-started tasks set none of these.
	TaskID   string `json:"task_id,omitempty"`
	RanFor   string `json:"ran_for,omitempty"`
	ResetsAt string `json:"resets_at,omitempty"`
	Next     string `json:"next,omitempty"`
	// Worktree is the git worktree this task's subagent ran in, empty when it
	// ran in the conversation's directory: the path the dispatcher reviews
	// that task's edits in.
	Worktree string `json:"worktree,omitempty"`
}

type subagentExecResult struct {
	AgentID     string
	RunID       string
	ParentRunID string
	SessionID   string
	Output      string
	// Worktree is the git worktree this execution ran in, empty when it ran
	// in the conversation's directory. The dispatch's receipt names it, so
	// the parent reviews the files that were actually edited.
	Worktree string
}

type preparedSubagent struct {
	ctx    context.Context
	cancel context.CancelFunc
	// stop cancels ctx with a stop cause (default errSubagentStopped): what
	// its live registry handle runs.
	stop            context.CancelCauseFunc
	detach          func()
	entry           agent.HistoryEntry
	superviseRunID  string
	parentRunID     string
	sessionID       string
	workerSessionID string
	task            string
	agentType       string
	subagentType    string
	agentKind       string
	runtimeKind     string
	defSource       string
}

func subagentQuerySource(agentKind, agentType, defSource string) string {
	kind := strings.ToLower(strings.TrimSpace(agentKind))
	typ := strings.ToLower(strings.TrimSpace(agentType))
	src := strings.ToLower(strings.TrimSpace(defSource))
	switch {
	case kind == "fork":
		return "agent:builtin:fork"
	case kind == "typed" && typ != "" && src == "built-in":
		return "agent:builtin:" + typ
	case kind == "typed":
		return "agent:custom"
	default:
		return "agent:default"
	}
}

const (
	// Blocking dispatches state their cost first and name subagent_send as the
	// default for anything non-trivial, so a trailing hedge never competes with
	// a positive "use when" instruction.
	subagentRunDescription           = "Run a bounded isolated agent for a subtask and return its final text output. Blocks your whole loop with no timeout until the child finishes, so peer messages wait. Reserve for short subtasks you must have back before any other step; for anything long, parallel or peer-interactive, prefer subagent_send (returns immediately and reports back on completion)."
	subagentRunCatalogDescription    = "Use for a short, tightly bounded subtask whose result you need immediately: runs an isolated agent and returns its final text output. Blocks with no timeout and delays peer and user messages until done. For long tasks, or to stay responsive to peer messages, prefer subagent_send (returns immediately; the report arrives on its own and wakes you if your turn ended)."
	subagentFanoutDescription        = "Run multiple subtasks concurrently in isolated agents and aggregate results. Returns a JSON array of results. This call blocks until all subtasks finish; to stay responsive to peer messages, prefer multiple subagent_send dispatches (returns immediately, each reports back on its own)."
	subagentFanoutCatalogDescription = "Run several independent subtasks concurrently and aggregate their results. Blocks until all subtasks finish, delaying peer messages meanwhile; for long tasks or peer responsiveness prefer multiple subagent_send dispatches instead (each returns immediately and reports back on completion)."
	subagentSendDescription          = "Start a subagent in the background so you keep working: launches an asynchronous isolated subagent and returns immediately with task and run identifiers. The subagent reports its final result to you proactively as a message on completion (waking you even if your turn has ended). Do not chain subagent_wait right after subagent_send: continue other work or end your turn and stay responsive to peer messages."
	subagentWaitDescription          = "Occasional bounded check on a previously dispatched subagent (task_id or run_id), not a polling loop. Blocks up to timeout_ms (default 60000), but returns early as soon as any peer, subagent or user message arrives (message_pending or message_from_subagent=true), leaving the subagent running. Avoid waiting right after subagent_send - completion reports arrive on their own."
	subagentContinueDescription      = "Continue an existing subagent by task_id or run_id with a self-contained brief. By default blocks until the follow-up finishes; pass run_in_background=true to return immediately and run it like subagent_send (proactive report on completion, self-continuation on usage limits). Prefer run_in_background=true for non-trivial follow-ups to stay responsive to peer messages."
)

func RegisterSubagentTool(a *agent.Agent, fac Factory) error {
	if a == nil {
		return nil
	}
	// Subagent capability is the primary agent's own switch when it has one,
	// and agents.defaults.enable_subagent otherwise. The tool surface is the
	// first thing it governs: with subagents off the subagent_* family is never
	// registered, so the model is never offered a tool whose only outcome would
	// be a refusal, and the tool table it is prompted with matches what the
	// session can actually do. A catalog with nothing dispatchable left — every
	// type this agent may dispatch is disabled — is the same case: there is no
	// type to offer, so the family is not offered either.
	cat := SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType())
	if !appcfg.SubagentsEnabledFor(fac.appConfig(), fac.AgentName) || len(cat.Public()) == 0 {
		return nil
	}
	t, err := llm.NewTool(
		"subagent_run",
		subagentRunDescription,
		func(ctx context.Context, in *SubagentInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_run"); err != nil {
				return "", err
			}
			task := ""
			subType := ""
			title := ""
			worktree := ""
			if in != nil {
				task = strings.TrimSpace(in.Task)
				subType = strings.TrimSpace(in.SubagentType)
				title = strings.TrimSpace(in.Title)
				worktree = strings.TrimSpace(in.Worktree)
			}
			if task == "" {
				b, _ := json.Marshal(map[string]any{
					"status": "skipped",
					"error":  "skipped: empty prompt",
				})
				return string(b), nil
			}
			if in != nil {
				pin, err := subagentModelOverrideForRef(ctx, fac, in.Model, in.ReasoningEffort)
				if err != nil {
					return "", err
				}
				ctx = WithSubagentModelOverride(ctx, pin)
			}
			taskID := newSubagentTaskID()
			execRes, err := execGeneralSubagent(ctx, fac, taskID, title, task, subType, worktree)
			if err != nil {
				var failed *subagentFailure
				if errors.As(err, &failed) {
					return "", errors.New(subagentFailureForModel(failed))
				}
				var stopped *subagentStopped
				if errors.As(err, &stopped) {
					return subagentStoppedRunResult(stopped.record), nil
				}
				return "", err
			}
			// One cut, here: the record keeps the raw report, the model gets
			// the budgeted inline text. The outer tool-result governor
			// exempts subagent_run, so without this a several-hundred-KB
			// report would enter the context whole.
			inline, _ := budgetSubagentReport(fac, taskID, execRes.Output, subagentReportInlineChars)
			agentKind := "fork"
			agentType := "fork"
			runtimeKind := "fork_subagent"
			defSource := "parent"
			if subType != "" {
				def, derr := cat.ResolvePublic(subType)
				if derr != nil {
					return "", derr
				}
				agentType = def.Name
				agentKind = "typed"
				runtimeKind = "typed_subagent"
				defSource = def.Source
			}
			resp := map[string]any{
				"agent_id":          execRes.AgentID,
				"task_id":           taskID,
				"run_id":            execRes.RunID,
				"parent_run_id":     execRes.ParentRunID,
				"session_id":        execRes.SessionID,
				"query_source":      subagentQuerySource(agentKind, agentType, defSource),
				"status":            agent.StatusOK,
				"output":            inline,
				"finished_at":       time.Now().Unix(),
				"agent_type":        agentType,
				"agent_kind":        agentKind,
				"runtime_kind":      runtimeKind,
				"definition_source": defSource,
			}
			// Only an isolated run names a tree: the parent reviews the files
			// that were actually edited, and its receipt is where it reads the
			// path from.
			if execRes.Worktree != "" {
				resp["worktree"] = execRes.Worktree
			}
			b, _ := json.Marshal(resp)
			return string(b), nil
		},
	)
	if err != nil {
		return err
	}
	if err := applySubagentTypeEnumToTool(t, cat, []string{"properties", "subagent_type"}); err != nil {
		return err
	}
	if err := fac.Tools.Register(a, t); err != nil {
		return err
	}
	if fac.Tools != nil {
		fac.Tools.RegisterToolMeta(event.ToolMeta{
			Name:        "subagent_run",
			Description: subagentRunCatalogDescription,
			Category:    "subagent",
			ReadOnly:    true,
			// Each call runs its own isolated agent, so several calls of one
			// answer start together — the model's parallel dispatch.
			ConcurrencySafe: true,
			InputSchema:     subagentSchemaRaw(cat, reflect.TypeOf(SubagentInput{}), []string{"properties", "subagent_type"}),
		})
	}
	// list_usable_models rides the same switch and the same gate as the
	// dispatch tools: it answers what the model argument accepts, so it is
	// offered exactly when dispatching is. It is not a subagent management
	// tool (subagentToolName below) — the roster tools manage running
	// subagents — and its guard refuses a call from inside a subagent the way
	// every other tool here does.
	usable, err := llm.NewTool("list_usable_models", listUsableModelsDescription,
		func(ctx context.Context, _ *struct{}) (string, error) {
			if err := guardSubagentTool(ctx, fac, "list_usable_models"); err != nil {
				return "", err
			}
			return listUsableModels(ctx, fac)
		})
	if err != nil {
		return err
	}
	if err := fac.Tools.Register(a, usable); err != nil {
		return err
	}
	if fac.Tools != nil {
		fac.Tools.RegisterToolMeta(event.ToolMeta{
			Name:            "list_usable_models",
			Description:     listUsableModelsDescription,
			Category:        "session",
			ReadOnly:        true,
			ConcurrencySafe: true,
			InputSchema:     tool.SchemaForInputType(reflect.TypeOf(struct{}{})),
		})
	}
	return registerFanoutTool(a, fac, cat)
}

// listUsableModelsDescription is fixed text on purpose: it names no model, so
// adding one or flipping an authorization switch never moves the tool
// definition (and every cached prompt prefix with it). The list itself is
// read live from the model table on every call.
const listUsableModelsDescription = "List the configured models you may run a subagent on, read live from the model table. Pass a model's id as the model argument of subagent_run, subagent_send or subagent_fanout. Pick a model by its id; the model field is the name a person reads. Each row lists the thinking levels it can run at (efforts) and the level it runs at by default (default_effort). Pass reasoning_effort on the dispatch to run the subagent at one of the chosen model's thinking levels; omit it to run at that model's default."

// listUsableModels answers what usableModels reads: the rows the agent may
// pick for a subagent, each under the name a person reads (the label, the
// wire id when no listing carries one), the thinking levels the row can run
// at and the level it runs at by default, and — only when true — whether it
// is the conversation's current row or a handed-off one. No key or any other
// credential ever appears in the answer.
func listUsableModels(ctx context.Context, fac Factory) (string, error) {
	models, err := usableModels(ctx, fac)
	if err != nil {
		return "", err
	}
	current := ""
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		current = strings.TrimSpace(sel.ModelID)
	}
	out := struct {
		Models []map[string]any `json:"models"`
		Note   string           `json:"note,omitempty"`
	}{}
	for _, m := range models {
		label := llm.ListingDisplayName(m.Entry.Provider, m.Entry.Model)
		if label == "" {
			label = m.Entry.Model
		}
		row := map[string]any{
			"id":       m.Entry.ID,
			"provider": m.Entry.Provider,
			"model":    label,
		}
		if current != "" && m.Row.ID == current {
			row["current"] = true
		}
		if m.HandedOff {
			row["handed_off"] = true
		}
		if efforts := usableModelEfforts(m); len(efforts) > 0 {
			row["efforts"] = efforts
			// The default is only worth reporting when it is a level the model
			// can actually be given: a default outside the sendable list would
			// teach the model a fake option.
			if def := appcfg.ReasoningEffort(m.Entry.Params); def != "" && slices.Contains(efforts, def) {
				row["default_effort"] = def
			}
		}
		out.Models = append(out.Models, row)
	}
	if len(out.Models) == 0 {
		out.Note = "No model is allowed for subagents you pick. Omit model to run on the conversation's model."
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func subagentToolName(name string) bool {
	switch strings.TrimSpace(name) {
	case "subagent_run", "subagent_fanout", "subagent_send", "subagent_status", "subagent_wait", "subagent_continue", "subagent_close", "subagent_list":
		return true
	default:
		return false
	}
}

// dropSubagentManagementTools implements the list gate of the one-level rule:
// a model running inside a subagent never even sees the subagent_* tools, so
// it cannot plan around calling them. Applied unconditionally to every
// subagent run — fork, typed, or custom — not only to runs with a subtype.
func dropSubagentManagementTools(ctx context.Context, tools []*llm.Tool) []*llm.Tool {
	if !tool.IsSubagentRunFromContext(ctx) || len(tools) == 0 {
		return tools
	}
	out := make([]*llm.Tool, 0, len(tools))
	for _, t := range tools {
		if t != nil && (subagentToolName(strings.TrimSpace(t.Name())) || tool.PrimaryOnlyToolName(t.Name())) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// subagentDispatchTool names the tools that block on subagents they dispatch
// and answer those subagents' approval gates in place (runAcrossApprovals)
// when the surface offers a hook for it, instead of stopping the turn.
func subagentDispatchTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "subagent_run", "subagent_fanout":
		return true
	default:
		return false
	}
}

func maxParallelSubagentsFromAppConfig(cfg *appcfg.Root) int {
	if cfg == nil {
		return appcfg.DefaultMaxParallelSubagents()
	}
	return cfg.Agents.Defaults.Execution.MaxParallelSubagentsValue()
}

// guardSubagentTool is the call gate every subagent_* tool passes first. The
// structural rule lives here, ahead of any per-type policy: only the primary
// agent may dispatch or manage subagents — a context that is itself a
// subagent execution (fork, typed or custom) is refused outright, so nesting
// is impossible rather than merely discouraged per type.
func guardSubagentTool(ctx context.Context, fac Factory, name string) error {
	if tool.IsSubagentRunFromContext(ctx) {
		return fmt.Errorf("subagent tools are only available to the primary agent")
	}
	if maxParallelSubagentsFromFactory(fac) <= 0 && subagentToolName(name) {
		return fmt.Errorf("subagent capacity is 0; main agent must execute this step directly")
	}
	if fac.Tools != nil {
		return fac.Tools.GuardTool(ctx, name)
	}
	return tool.GuardToolNameOnly(ctx, name)
}

func executeSubagent(ctx context.Context, fac Factory, record agent.HistoryEntry, task string, parts []llm.ContentPart, superviseExistingRunID, parentRunID, sessionID, workerSessionID, subagentType string) (string, error) {
	own := fac.Owner
	if own == nil || own.SubagentExecutor == nil {
		return "", fmt.Errorf("subagent requires an in-process executor")
	}
	telemetry.IncSubagentEnter()
	defer telemetry.IncSubagentExit()
	flight := getSubagentFlight(fac)
	select {
	case flight <- struct{}{}:
		defer func() { <-flight }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	// Every executor dispatch — typed, continued, plan review, and the fork path's
	// own fallback — passes through here, so this is where the child stops
	// speaking with the dispatching agent's voice. The record carries the
	// child's identity — the model it runs on above all, which its own context
	// gauge is sized by — and the supervised run id is the child's own run.
	ctx = subagentRunContext(ctx, own, own.Events, superviseExistingRunID, sessionID, record)
	return own.SubagentExecutor.RunSubagentExec(ctx, SubagentExecRequest{
		Task:            task,
		Parts:           parts,
		SuperviseRunID:  superviseExistingRunID,
		ParentRunID:     parentRunID,
		SessionID:       sessionID,
		WorkerSessionID: workerSessionID,
		SubagentType:    subagentType,
		Model:           strings.TrimSpace(record.Model),
	})
}

// errSubagentInterruptedToSend marks an execution stopped only so the steers
// queued behind it could be sent now; the channel's boundary carries that
// decision and the same execution resumes with them.
var errSubagentInterruptedToSend = errors.New("subagent interrupted to send")

// errSubagentPausedForUser marks an attempt the user stopped from the
// subagent's own view: the execution does not end, it waits for the user's
// next message and resumes with it.
var errSubagentPausedForUser = errors.New("subagent paused for the user")

// SubagentSurface is how the surface the user is talking to a subagent from
// takes part in that conversation.
type SubagentSurface struct {
	// Frame is applied to the context of every execution the surface starts:
	// the step hook and approval hooks the surface uses for its own turns.
	Frame func(ctx context.Context) context.Context
	// OnReturned receives, when an execution of the subagent ends, every
	// message the user sent it that it never took, in the order they were
	// written. The subagent is idle then and takes no messages, so the surface
	// gives them back to the user — in the conversation's own composer.
	OnReturned func(agentKey string, returned []Input)
	// OnQueueChanged receives the subagent's queue preview after every change
	// to it — a message queued, recalled, handed to the model, discarded, or
	// settled when an execution ends — so a surface that does not read the
	// queue on every paint can republish what its view shows. It can be called
	// while the channel's own lock is held (a withdrawal empties the queue
	// under it), so it must not call back into the channel: publishing the
	// preview is all it may do.
	OnQueueChanged func(agentKey string, preview QueuePreview)
}

// subagentChannel is the user's side of one subagent's conversation: the queue
// of what the user sent it, the one execution at a time that consumes it, and
// the surface the user is talking to it from. It is engine state — a surface
// reaches it only through the Subagent* functions below — and it lives for the
// life of the process, keyed by the subagent's worker session, the same way a
// conversation's queue lives in the run controller.
type subagentChannel struct {
	workerSessionID string
	agentKey        string
	// runID and sessionID are what the subagent's own events are published
	// on, read from the record the channel was built from.
	runID     string
	sessionID string
	store     *state.SessionStore
	queue     *InputQueue
	// control is the run controller that owns the queue. The channel reaches
	// the controller through it, and the eviction reaches the controller's
	// own map of queues through it too.
	control *Controller

	// exec is a one-slot semaphore: one execution of this subagent runs at a
	// time. A second caller — the model's subagent_continue colliding with a
	// user's message, or two messages the user sent — waits here rather than
	// writing the same worker session concurrently.
	exec chan struct{}
	// wake is signalled whenever a message is steered into the queue, so an
	// execution the user paused takes it the moment it arrives. One slot: a
	// paused execution re-reads the queue on every wake, so a signal that
	// finds the slot full has nothing to add.
	wake chan struct{}

	mu      sync.Mutex
	running *subagentExecution
	surface SubagentSurface
	// waiters counts this conversation's subagent_wait calls blocked on a
	// running execution of this subagent (mu-guarded): the execution-end report
	// reads it, because a dispatcher that is waiting already receives the final
	// record from its own call, so the automatic peer report would be the same
	// words twice (plan 338).
	waiters int
	// executions counts the executions attached to this channel — the one
	// holding the slot and every one waiting for it (mu-guarded). It keeps an
	// execution blocked on the semaphore from losing its channel to the idle
	// sweep, which would let another execution start on the same worker
	// session beside it.
	executions int
	// awaitedExecutions counts the attached executions a blocking call of the
	// dispatching agent is waiting for (mu-guarded). A background execution
	// that ends while one of these is queued or running is not reported to its
	// dispatcher: that call's own result carries the earlier report, so the
	// automatic peer message would arrive late, out of order, and duplicate it.
	awaitedExecutions int
	// title is the task title the record the channel was built from carried,
	// so a listing of live subagents (LiveSubagents) can show it without
	// re-reading the ledger. Written under subagentChannelsMu, the lock the
	// channel table itself sits under, and read under the same lock.
	title string
	// worktree is the git worktree the record named, on the same terms as
	// title: a live-subagent listing reports it as the agent's own tree.
	worktree string
	// firstTokenExecID/firstTokenStarted/firstTokenWait (mu-guarded) are the
	// first-token window of the execution that currently holds the channel's
	// exec slot: the window opens when the execution starts, the execution's
	// stream sink stamps the wait on the model's first output, and the ended
	// notification reads it back by execution id. The slot is single because
	// the exec semaphore already runs one execution at a time per channel.
	firstTokenExecID  string
	firstTokenStarted time.Time
	firstTokenWait    time.Duration
	// queueHookMu guards onQueueChanged apart from mu: the queue's change hook
	// fires from queue operations that run while mu is held (withdraw), so it
	// must not take mu.
	queueHookMu    sync.Mutex
	onQueueChanged func(agentKey string, preview QueuePreview)
}

// subagentExecution is one run of a subagent while it is in flight: one or more
// attempts on the subagent's own conversation, decided by how each attempt was
// stopped.
type subagentExecution struct {
	executionID string
	// started is when this execution took the channel's exec slot — the
	// moment a live-subagent listing reports the subagent as busy since.
	started time.Time
	// cancel stops the attempt running now; it is replaced at every attempt.
	cancel context.CancelCauseFunc
	// boundary is how the current attempt is being stopped, when it is; the
	// zero value means it ran to its end.
	boundary Boundary
	// attemptLive is set while an attempt runs, so a pause is only asked of an
	// attempt its cancel can still stop.
	attemptLive bool
	// paused is set from the moment the user stops the attempt to wait for
	// them until their next message resumes the execution.
	paused bool
}

var (
	subagentChannelsMu sync.Mutex
	subagentChannels   = map[string]*subagentChannel{}
	// subagentChannelsByTask indexes the same channels by what a surface names
	// a subagent with — the conversation and the task id — so the questions a
	// subagent's view asks on every input event are answered from memory. See
	// liveSubagentChannel.
	subagentChannelsByTask = map[subagentTaskKey]*subagentChannel{}
)

// subagentTaskKey is the conversation and task id one subagent is filed
// under: the same two fields the ledger lookup filters on.
type subagentTaskKey struct {
	conversationSessionID string
	taskID                string
}

// subagentChannelFor returns the channel of one subagent, creating it on first
// use. It is keyed by the worker session, which is unique to the subagent; the
// queue is the run controller's for that session, so the channel and the
// controller agree on one queue.
func subagentChannelFor(fac Factory, record agent.HistoryEntry) *subagentChannel {
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	return subagentChannelForLocked(fac, record)
}

// subagentChannelForLocked is subagentChannelFor with the channel table's
// lock already held. The execution path needs the channel and the lock in
// the same breath — it takes the channel's execution slot under the lock — so
// the body lives here.
func subagentChannelForLocked(fac Factory, record agent.HistoryEntry) *subagentChannel {
	workerSessionID := strings.TrimSpace(record.WorkerSessionID)
	ch := subagentChannels[workerSessionID]
	if ch == nil {
		ch = &subagentChannel{
			workerSessionID: workerSessionID,
			agentKey:        subagentRosterKey(record),
			runID:           strings.TrimSpace(record.RunID),
			sessionID:       strings.TrimSpace(record.SessionID),
			exec:            make(chan struct{}, 1),
			wake:            make(chan struct{}, 1),
		}
		if fac.Owner != nil {
			ch.store = fac.Owner.SessionStore
		}
		if control := fac.ownerControl(); control != nil {
			ch.control = control
			ch.queue = control.SessionQueue(workerSessionID)
			ch.queue.SetChangeHook(ch.queueChanged)
		}
		subagentChannels[workerSessionID] = ch
	}
	// Every path that creates or reuses a channel passes here with the record
	// it resolved, so the index always names the channel the ledger lookup
	// would have reached.
	if conv, task := strings.TrimSpace(record.SessionID), strings.TrimSpace(record.TaskID); conv != "" && task != "" {
		subagentChannelsByTask[subagentTaskKey{conversationSessionID: conv, taskID: task}] = ch
	}
	if title := strings.TrimSpace(record.Title); title != "" {
		ch.title = title
	}
	if dir := strings.TrimSpace(record.Worktree); dir != "" {
		ch.worktree = dir
	}
	return ch
}

// subagentChannelForExecution returns the channel of one subagent and takes
// its one execution slot in the same breath, so a concurrent sweep cannot
// drop the channel between finding it and taking the slot: a dropped channel
// would let a second execution start on the same worker session, which is the
// one thing the slot exists to prevent.
//
// The caller is attached to the channel before it waits for the slot, so the
// execution's presence — including an awaited one waiting behind another — is
// visible to the execution ending now, and the channel cannot be swept while
// the caller blocks on the semaphore.
//
// It reports false when the slot is already held — the caller then waits for
// it, outside the table lock.
func subagentChannelForExecution(fac Factory, record agent.HistoryEntry, awaited bool) (*subagentChannel, bool) {
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	ch := subagentChannelForLocked(fac, record)
	ch.attachExecution(awaited)
	select {
	case ch.exec <- struct{}{}:
		return ch, true
	default:
		return ch, false
	}
}

// attachExecution records one execution reaching this channel, before it
// takes the slot. awaited says a blocking call of the dispatching agent waits
// for it.
func (ch *subagentChannel) attachExecution(awaited bool) {
	ch.mu.Lock()
	ch.executions++
	if awaited {
		ch.awaitedExecutions++
	}
	ch.mu.Unlock()
}

// detachExecution drops one execution's attachment and lets the channel go
// when nothing reaches it any more. It is deferred after the slot is released,
// so it is the last thing the execution does to the channel.
func (ch *subagentChannel) detachExecution(awaited bool) {
	ch.mu.Lock()
	if ch.executions > 0 {
		ch.executions--
	}
	if awaited && ch.awaitedExecutions > 0 {
		ch.awaitedExecutions--
	}
	ch.mu.Unlock()
	evictIdleSubagentChannel(ch)
}

// hasAwaitedExecution reports whether a blocking call of the dispatching agent
// is waiting on an execution of this subagent right now — running, or queued
// behind the one ending. It is the execution-end report's other reason to stay
// silent: the awaited call's result is the report.
func (ch *subagentChannel) hasAwaitedExecution() bool {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.awaitedExecutions > 0
}

// evictable reports whether nothing reaches this channel any more, so it may
// be dropped. Every condition here is a keep-condition: a channel that fails
// one of them stays.
//
// The slot test is not implied by the running test. An execution takes the
// slot before it marks itself running, so a channel between the two holds
// the slot with no execution on it — dropping it then would let a second
// execution start on the same worker session. len is the test: a
// non-blocking receive would consume the slot and break the semaphore.
func (ch *subagentChannel) evictable() bool {
	if ch == nil {
		return false
	}
	ch.mu.Lock()
	running, waiters, executions := ch.running, ch.waiters, ch.executions
	ch.mu.Unlock()
	if running != nil {
		return false
	}
	if waiters > 0 || executions > 0 {
		return false
	}
	if len(ch.exec) != 0 {
		return false
	}
	if ch.queue == nil {
		return true
	}
	preview := ch.queue.Preview()
	if len(preview.Steers) > 0 || len(preview.Rejected) > 0 || len(preview.FollowUp) > 0 {
		return false
	}
	return ch.queue.Runtime() == nil
}

// evictIdleSubagentChannel drops one channel from the channel tables when
// nothing reaches it any more.
func evictIdleSubagentChannel(ch *subagentChannel) {
	if ch == nil {
		return
	}
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	if !ch.evictable() {
		return
	}
	evictSubagentChannel(ch)
}

// evictSubagentChannel removes one channel from the channel tables. The
// caller holds subagentChannelsMu.
//
// The queue's change hook comes off first: the queue belongs to the run
// controller and outlives the channel, so a hook still holding the channel
// would keep it reachable and the leak would stand.
func evictSubagentChannel(ch *subagentChannel) {
	if ch == nil {
		return
	}
	ch.queue.SetChangeHook(nil)
	delete(subagentChannels, ch.workerSessionID)
	// The index is cleaned by value, not by key: a later channel for the same
	// conversation and task overwrites the index with the new channel, so the
	// old one is unreachable by key while still in the table by worker
	// session. A key-only delete would leave that one behind.
	for key, indexed := range subagentChannelsByTask {
		if indexed == ch {
			delete(subagentChannelsByTask, key)
		}
	}
	if ch.control != nil {
		ch.control.forgetSessionLocked(ch.workerSessionID)
	}
}

// SweepIdleSubagentChannels drops the channels this process holds that no
// execution, waiter or queued message reaches any more. The channel tables
// are process-wide, so every subagent ever dispatched holds one for the life
// of the process unless something removes it; this is what removes it.
//
// It runs on the peers' own sweep beat, so it costs no timer of its own.
func SweepIdleSubagentChannels() {
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	for _, ch := range subagentChannels {
		if !ch.evictable() {
			continue
		}
		evictSubagentChannel(ch)
	}
}

// releaseExecSlot gives the channel's one execution slot back and then lets
// the channel go when nothing reaches it any more. The eviction comes after
// the release: the channel is only idle once the slot is free.
func (ch *subagentChannel) releaseExecSlot() {
	<-ch.exec
	evictIdleSubagentChannel(ch)
}

func (ch *subagentChannel) setSurface(surface SubagentSurface) {
	ch.mu.Lock()
	ch.surface = surface
	ch.mu.Unlock()
	ch.queueHookMu.Lock()
	ch.onQueueChanged = surface.OnQueueChanged
	ch.queueHookMu.Unlock()
}

// queueChanged hands the surface the subagent's queue as its view shows it.
// It is the queue's change hook, so it runs after the queue has released its
// own lock.
//
// It also empties the queue's delivered list. A subagent's view draws a
// delivered steer from the runtime's delivery hook (publishInputDelivered),
// so that list has no reader here: kept, it would hold every steer the user
// ever sent this subagent, attachments included, for the life of the process.
func (ch *subagentChannel) queueChanged() {
	ch.queue.TakeDelivered()
	ch.queueHookMu.Lock()
	notify := ch.onQueueChanged
	ch.queueHookMu.Unlock()
	if notify != nil {
		notify(ch.agentKey, ch.queue.Preview())
	}
}

func (ch *subagentChannel) surfaceFor() SubagentSurface {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.surface
}

func (ch *subagentChannel) setRunning(ex *subagentExecution) {
	ch.mu.Lock()
	ch.running = ex
	ch.mu.Unlock()
}

// addWaiter registers one subagent_wait call blocked on this channel's
// running execution, and removeWaiter releases it again. Every return path of
// the wait runs the removal (deferred), so the count only ever names waits that
// are actually blocked. It is clamped at zero because a stray removal must not
// drive it negative.
func (ch *subagentChannel) addWaiter() {
	ch.mu.Lock()
	ch.waiters++
	ch.mu.Unlock()
}

func (ch *subagentChannel) removeWaiter() {
	ch.mu.Lock()
	if ch.waiters > 0 {
		ch.waiters--
	}
	ch.mu.Unlock()
}

// hasLiveWait reports whether a dispatcher's subagent_wait is still blocked on
// this subagent at the moment the execution ends (plan 338).
func (ch *subagentChannel) hasLiveWait() bool {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.waiters > 0
}

// openFirstTokenWindow starts the first-token clock of the execution taking
// the channel's exec slot: the wait is measured from this moment to the
// model's first output, the same window the main turn's FirstTokenStore
// measures for a user turn. Called with the execution id the ended payload
// will read the wait back by.
func (ch *subagentChannel) openFirstTokenWindow(executionID string) {
	ch.mu.Lock()
	ch.firstTokenExecID = strings.TrimSpace(executionID)
	ch.firstTokenStarted = time.Now()
	ch.firstTokenWait = 0
	ch.mu.Unlock()
}

// observeFirstToken stamps the wait of the model's first output, once for the
// execution that opened the window. ok is false when there is no window or it
// already carries a wait — a resumed attempt is the same execution and keeps
// the wait its first answer had.
func (ch *subagentChannel) observeFirstToken() (time.Duration, bool) {
	if ch == nil {
		return 0, false
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if ch.firstTokenExecID == "" || ch.firstTokenWait > 0 || ch.firstTokenStarted.IsZero() {
		return 0, false
	}
	ch.firstTokenWait = time.Since(ch.firstTokenStarted)
	return ch.firstTokenWait, true
}

// firstTokenWaitOf returns the wait stamped for one execution, 0 when this
// execution never produced a first output or the window has since moved on to
// a later execution of the same channel.
func (ch *subagentChannel) firstTokenWaitOf(executionID string) time.Duration {
	if ch == nil {
		return 0
	}
	executionID = strings.TrimSpace(executionID)
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if executionID == "" || ch.firstTokenExecID != executionID || ch.firstTokenWait <= 0 {
		return 0
	}
	return ch.firstTokenWait
}

// beginAttempt opens one attempt of an execution: its own cancellation, and a
// fresh steer runtime attached to the channel's queue for its duration. A long
// execution makes several attempts — the user's interrupt-to-send ends one and
// starts the next — and each takes its own runtime, so a steer queued between
// two attempts is never delivered into the attempt it was not queued for.
func (ch *subagentChannel) beginAttempt(ctx context.Context, fac Factory, ex *subagentExecution) (context.Context, context.CancelCauseFunc) {
	execCtx, cancel := context.WithCancelCause(ctx)
	rt := NewTurnInputRuntime()
	ch.queue.Attach(rt)
	rt.AddChangeHook(func(delivered []TurnInputEntry) { ch.publishInputDelivered(fac, ex, delivered) })
	execCtx = WithTurnInputRuntime(execCtx, rt)
	ch.mu.Lock()
	ex.cancel = cancel
	ex.attemptLive = true
	ch.mu.Unlock()
	return execCtx, cancel
}

// publishInputDelivered draws each steer the runtime handed the model as a
// message in the subagent's own view. Its origin comes with it: the person's
// own interjection is their words, while a peer message is another agent's
// letter and has to be drawn as one. The text travels as it was written,
// newlines kept, so a letter's body reads the way its sender set it down.
func (ch *subagentChannel) publishInputDelivered(fac Factory, ex *subagentExecution, delivered []TurnInputEntry) {
	own := fac.Owner
	if own == nil || own.Events == nil {
		return
	}
	for _, entry := range delivered {
		if entry.Mode != TurnInputModeSteer {
			continue
		}
		// The person's message is drawn as they wrote it — the line with its
		// skill command and image chips — which is what the queue kept in
		// Display; the parts carry what the model reads, which for a skill
		// command is only its request. A peer letter travels as its envelope
		// either way.
		text := strings.TrimSpace(entry.Display)
		if text == "" {
			text = strings.TrimSpace(llm.TextWithoutImageSourceNotes(entry.Parts))
		}
		if text == "" {
			continue
		}
		origin := strings.TrimSpace(entry.Origin)
		payload := event.SubagentInputDeliveredPayload{
			AgentID:     ch.agentKey,
			ExecutionID: ex.executionID,
			Text:        text,
			Origin:      origin,
		}
		// A peer message delivered into a running subagent is that agent's
		// letter, and the view draws it as one — which needs the sender, the
		// identity block and the words inside the envelope, not just the
		// envelope itself. The derivation is the composition root's, through
		// the display port, the same read the conversation's own delivered
		// events carry; a nil port leaves the origin and text alone. A process
		// exit note is read through the same port's exit reading (plan 518).
		switch strings.TrimSpace(origin) {
		case state.MessageOriginProcess:
			if display := fac.peerDisplay(); display != nil {
				if note, ok := display.DescribeProcessExit(text); ok {
					payload.ProcessExitBody = note.Body
					payload.ProcessExitFailed = note.Failed
					payload.ProcessExitCode = note.ExitCode
					payload.ProcessExitSignal = note.ExitSignal
				}
			}
		default:
			if state.IsPeerOrigin(origin) {
				if display := fac.peerDisplay(); display != nil {
					if fromName, body, mark, tone, ok := display.Describe(text); ok {
						payload.FromName = fromName
						payload.PeerMark = mark
						payload.PeerTone = tone
						payload.PeerBody = body
					}
				}
			}
		}
		publishEvent(context.Background(), own.Events, ch.runID, ch.sessionID, event.RunEventSubagentInputDelivered, payload)
	}
}

// interruptToSend stops the attempt running now, precisely so the steers queued
// behind it are sent next: the boundary says the same execution resumes with
// them. It does nothing unless an execution is running and a steer is waiting
// to be delivered, so a surface can tell whether Esc has work for the subagent.
func (ch *subagentChannel) interruptToSend() bool {
	ch.mu.Lock()
	ex := ch.running
	if ex == nil || len(ch.queue.Preview().Steers) == 0 {
		ch.mu.Unlock()
		return false
	}
	ex.boundary = BoundaryInterruptToSend
	cancel := ex.cancel
	ch.mu.Unlock()
	if cancel != nil {
		cancel(errSubagentInterruptedToSend)
	}
	return true
}

// pauseForUser stops the attempt running now and holds the execution open for
// the user's next message — Ctrl+C in the subagent's own view. Nothing above
// the subagent is touched: whoever awaits the execution keeps waiting, and the
// answer it gets is the one the subagent gives after the user has spoken. It
// does nothing unless an attempt is running and the execution is not already
// paused, so a second press can mean stop instead.
func (ch *subagentChannel) pauseForUser() bool {
	ch.mu.Lock()
	ex := ch.running
	if ex == nil || ex.paused || !ex.attemptLive || ex.cancel == nil {
		ch.mu.Unlock()
		return false
	}
	ex.paused = true
	cancel := ex.cancel
	ch.mu.Unlock()
	cancel(errSubagentPausedForUser)
	return true
}

// paused reports whether the execution in flight waits for the user.
func (ch *subagentChannel) paused() bool {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.running != nil && ch.running.paused
}

// signalWake tells a paused execution that a message has been queued for it.
func (ch *subagentChannel) signalWake() {
	select {
	case ch.wake <- struct{}{}:
	default:
	}
}

// awaitUserMessage holds a paused execution until a message reaches the
// subagent's queue, and returns everything queued merged the way an
// interrupt-to-send resumes with its steers. A message sent while no attempt
// was attached waits in the queue's rejected lane rather than among the
// steers, so the whole queue is taken, in the order it was written. ok is
// false when the execution is stopped while it waits.
func (ch *subagentChannel) awaitUserMessage(ctx context.Context, fac Factory, ex *subagentExecution) (Input, []SkillSelection, bool) {
	for {
		if steers := ch.queue.TakeAll(); len(steers) > 0 {
			ch.mu.Lock()
			ex.paused = false
			ch.mu.Unlock()
			ch.publishInputDelivered(fac, ex, steerEntries(steers))
			in, skills := mergeSteers(steers)
			return in, skills, true
		}
		select {
		case <-ch.wake:
		case <-ctx.Done():
			return Input{}, nil, false
		}
	}
}

// publishPaused tells the surfaces that the execution stopped where it was and
// now waits for the user.
func (ch *subagentChannel) publishPaused(fac Factory, ex *subagentExecution) {
	own := fac.Owner
	if own == nil || own.Events == nil {
		return
	}
	publishEvent(context.Background(), own.Events, ch.runID, ch.sessionID, event.RunEventSubagentPaused, event.SubagentPausedPayload{
		AgentID:     ch.agentKey,
		ExecutionID: ex.executionID,
	})
}

// steerEntries is how steers released by an interrupt are reported delivered:
// the entries the queue would have handed the runtime at a tool boundary, skill
// selection included.
func steerEntries(steers []Input) []TurnInputEntry {
	out := make([]TurnInputEntry, 0, len(steers))
	for _, in := range steers {
		parts := steerParts(in)
		out = append(out, TurnInputEntry{
			Mode: TurnInputModeSteer, Parts: parts, Seq: in.Seq, Display: strings.TrimSpace(in.Display),
			SkillName: strings.TrimSpace(in.SkillName), SkillPath: strings.TrimSpace(in.SkillPath),
			Skills: append([]SkillSelection(nil), inputSkillSelections(in)...),
			Origin: strings.TrimSpace(in.Origin),
		})
	}
	return out
}

// mergeSteers is the one message an interrupt resumes the subagent with — the
// steers in the order the user wrote them, joined by a blank line, then what
// each of them carried after its words (its images, each followed by the line
// naming its file) — and every skill they selected.
func mergeSteers(steers []Input) (Input, []SkillSelection) {
	texts := make([]string, 0, len(steers))
	var carried []llm.ContentPart
	var selections []SkillSelection
	merged := Input{}
	skillSeen := make(map[string]struct{})
	for i, in := range steers {
		text, rest := steerTextAndCarried(in)
		if text != "" {
			texts = append(texts, text)
		}
		carried = append(carried, rest...)
		if i == 0 {
			merged = in
		} else {
			// Attachments and images of every steer travel with the one message
			// they are now part of.
			merged.Attachments = append(merged.Attachments, in.Attachments...)
			merged.MentionImages = append(merged.MentionImages, in.MentionImages...)
		}
		for _, sel := range inputSkillSelections(in) {
			key := strings.ToLower(sel.Name)
			if _, dup := skillSeen[key]; dup {
				continue
			}
			skillSeen[key] = struct{}{}
			selections = append(selections, sel)
		}
	}
	merged.Text = strings.Join(texts, "\n\n")
	merged.Parts = append([]llm.ContentPart{llm.Text(merged.Text)}, carried...)
	merged.Payload = nil
	merged.SkillName = ""
	merged.SkillPath = ""
	merged.Skills = nil
	return merged, selections
}

// steerTextAndCarried splits one steer into the words the model reads — its
// leading text part as sent, not the preview its queue shows — and what
// follows them. A steer with no text part of its own is the image-only
// sentence when it carries nothing but pictures, and otherwise its preview
// text, with all of its parts.
func steerTextAndCarried(in Input) (string, []llm.ContentPart) {
	if len(in.Parts) > 0 && in.Parts[0].Type == llm.ContentTypeText {
		return strings.TrimSpace(in.Parts[0].Text), in.Parts[1:]
	}
	// A message with no words of its own shows the chip in its queue; the
	// model reads the same sentence a turn would send for those pictures.
	if llm.CarriesOnlyImages(in.Parts) {
		return llm.ImageOnlyUserText, in.Parts
	}
	return strings.TrimSpace(in.Text), in.Parts
}

// subagentAttemptText is the words one resume attempt runs on: the image-only
// sentence when the message carries nothing but pictures, else the queue's
// preview text, else the parts' own text.
func subagentAttemptText(in Input) string {
	text := strings.TrimSpace(in.Text)
	if llm.CarriesOnlyImages(in.Parts) {
		text = llm.ImageOnlyUserText
	}
	if text == "" {
		text = strings.Join(strings.Fields(llm.TextWithoutImageSourceNotes(in.Parts)), " ")
	}
	return text
}

// subagentResumeAttempt runs a subagent once more on its own conversation,
// starting from in: a fork on its frozen system and worker transcript, a typed
// subagent through the executor with its worker session. skills are the
// explicit skills the message selected; both paths load them (plan 141).
func subagentResumeAttempt(fac Factory, record agent.HistoryEntry, in Input, skills []SkillSelection) func(context.Context) (string, error) {
	text := subagentAttemptText(in)
	parts := append([]llm.ContentPart(nil), in.Parts...)
	subagentType := ""
	if strings.TrimSpace(record.AgentKind) == "typed" {
		subagentType = strings.TrimSpace(record.AgentType)
	}
	return func(execCtx context.Context) (string, error) {
		if len(skills) > 0 {
			execCtx = WithExplicitSkillSelections(execCtx, skills)
		}
		approve := tool.SubagentApprovalHookFromContext(execCtx, factoryToolsState(fac))
		return runAcrossApprovals(execCtx, approve, record.RunID, "subagent", func(attemptCtx context.Context, superviseRunID string) (string, error) {
			if strings.TrimSpace(record.AgentKind) == "fork" {
				return continueForkSubagent(attemptCtx, fac, record, text)
			}
			return executeSubagent(attemptCtx, fac, record, text, parts, superviseRunID, record.ParentRunID, record.SessionID, record.WorkerSessionID, subagentType)
		})
	}
}

// runSubagentExecution runs one execution of a subagent through its channel: it
// waits for the subagent to be free, attaches the channel's steer runtime while
// the execution runs, and settles the channel's queue at the end. Every path
// that executes a subagent goes through it, so a user's steer always reaches the
// subagent — this installs the subagent's own runtime where the dispatching
// agent's would otherwise be inherited — and the model and the user never write
// the same worker session at once.
//
// The execution is announced here, not where it was dispatched: this call is
// what the spawn notification starts, and a continuation waiting for the
// channel is not running yet. Announcing it at dispatch reset the subagent's
// clock and opened its view ahead of the execution it was queued behind.
//
// An execution is one or more attempts. The user's interrupt-to-send stops the
// running attempt, and the steers queued behind it start the next one on the
// subagent's own conversation inside this same execution, so whoever awaits it —
// the dispatching tool call above all — still gets its answer (owner,
// 2026-10-26). The user's pause (Ctrl+C in the subagent's view) stops the
// running attempt the same way and waits for their next message to start the
// next one; stopping the subagent while it waits ends the execution as stopped
// (owner, 2026-11-05). When the execution ends, every message the user sent that the
// subagent never took goes back to the user: the subagent is idle then, and an
// idle subagent takes no messages.
//
// origin is who started the execution: "user" for a message the user sent the
// subagent, empty for a dispatch the agent made.
func runSubagentExecution(ctx context.Context, fac Factory, record agent.HistoryEntry, origin string,
	run func(execCtx context.Context) (string, error)) (string, error) {
	awaited := subagentAwaitedFromContext(ctx)
	ch, acquired := subagentChannelForExecution(fac, record, awaited)
	// Attached before the slot is waited for: an execution ending while this
	// one is queued reads the attachment, and the channel stays put until the
	// attachment is gone.
	defer ch.detachExecution(awaited)
	if acquired {
		defer ch.releaseExecSlot()
	} else {
		select {
		case ch.exec <- struct{}{}:
			defer ch.releaseExecSlot()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	// The slot can free up in the same instant the execution is stopped: a
	// stopped execution does not start.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	notifySubagentSpawnedDirect(fac, record, origin)
	executionID := strings.TrimSpace(record.ExecutionID)
	if executionID == "" {
		executionID = uuid.NewString()
	}
	ex := &subagentExecution{executionID: executionID, started: time.Now()}
	// The first-token window opens where the execution does — the same moment
	// the spawned notification announced it — so the wait a subagent view
	// shows is measured from the start its "Worked for" clock counts.
	ch.openFirstTokenWindow(executionID)
	attempt := run
	started := false
	for {
		execCtx, cancel := ch.beginAttempt(ctx, fac, ex)
		if !started {
			started = true
			ch.setRunning(ex)
			// The execution has taken the slot: any continuation the subagent
			// was waiting on is superseded, because the conversation moved on.
			reportSubagentExecutionStarting(fac, record)
		}
		out, err := attempt(execCtx)
		cancel(nil)
		ch.queue.Detach()
		ch.mu.Lock()
		boundary := ex.boundary
		ex.boundary = BoundaryCompleted
		ex.attemptLive = false
		paused := ex.paused
		surface := ch.surface
		ch.mu.Unlock()
		// An execution stopped while it was being interrupted to send stays
		// stopped: its steers go back to the user below instead of being
		// shown delivered to an attempt that cannot run.
		if boundary == BoundaryInterruptToSend && ch.store != nil && ctx.Err() == nil {
			if steers, _ := ch.queue.Next(BoundaryInterruptToSend); len(steers) > 0 {
				ch.mu.Lock()
				ex.paused = false
				ch.mu.Unlock()
				ch.publishInputDelivered(fac, ex, steerEntries(steers))
				in, skills := mergeSteers(steers)
				attempt = subagentResumeAttempt(fac, record, in, skills)
				continue
			}
		}
		// A pause that reached an attempt still running waits here for the
		// user's next message. One that came too late — the attempt had
		// already answered — lets the execution end with that answer.
		if paused && err != nil && ch.store != nil && ctx.Err() == nil {
			ch.publishPaused(fac, ex)
			if in, skills, ok := ch.awaitUserMessage(ctx, fac, ex); ok {
				attempt = subagentResumeAttempt(fac, record, in, skills)
				continue
			}
			// Stopped while it waited: the execution ends as the stop says,
			// not with the pause's own cancellation.
			out, err = "", ctx.Err()
		}
		if paused {
			ch.mu.Lock()
			ex.paused = false
			ch.mu.Unlock()
		}
		ch.mu.Lock()
		if ch.running == ex {
			ch.running = nil
		}
		ch.mu.Unlock()
		if _, returned := ch.queue.Next(BoundaryInterrupted); len(returned) > 0 && surface.OnReturned != nil {
			surface.OnReturned(ch.agentKey, returned)
		}
		// A dispatcher is already owed this execution's report when its own
		// blocking call returned it, or when an awaited call is still queued
		// behind this one and will carry it — a peer message now would be the
		// same words late and out of order.
		dispatcherWaiting := ch.hasLiveWait() || (!awaited && ch.hasAwaitedExecution())
		reportSubagentExecutionEnded(ctx, fac, record, err, awaited, dispatcherWaiting, out)
		return out, err
	}
}

// reportSubagentExecutionStarting tells the composition root that one execution
// of the subagent in record has begun. It is a no-op when no executor is wired
// (a bare test factory), and runs on a detached context because the report
// outlives nothing the execution context owns.
func reportSubagentExecutionStarting(fac Factory, record agent.HistoryEntry) {
	exec := subagentExecutorOf(fac)
	if exec == nil {
		return
	}
	exec.SubagentExecutionStarting(context.Background(), strings.TrimSpace(record.WorkerSessionID))
}

// reportSubagentExecutionEnded tells the composition root how one execution of
// the subagent in record finished. err is the execution's own error, so a
// usage-limit failure is recognized by the scheduler the same way a primary
// turn's is. awaited says the execution was run for a blocking call of the
// dispatching agent, which receives the failure and continues the subagent
// itself. dispatcherWaiting says a blocking call of the dispatcher still covers
// this subagent when the execution ends — a subagent_wait blocked on it, or an
// awaited execution queued behind it — so the report source emits no peer
// message (plan 338).
// output is the report the execution ended with, budgeted here — the
// one cut every report goes through — so the composition root hands its
// dispatcher the head plus the path to the whole of an over-budget one instead
// of growing a truncation of its own.
func reportSubagentExecutionEnded(ctx context.Context, fac Factory, record agent.HistoryEntry, err error, awaited, dispatcherWaiting bool, output string) {
	exec := subagentExecutorOf(fac)
	if exec == nil {
		return
	}
	inline, _ := budgetSubagentReport(fac, strings.TrimSpace(record.TaskID), output, subagentReportInlineChars)
	exec.SubagentExecutionEnded(context.Background(), SubagentExecutionEnd{
		ConversationSessionID: strings.TrimSpace(record.SessionID),
		WorkerSessionID:       strings.TrimSpace(record.WorkerSessionID),
		AgentKey:              subagentRosterKey(record),
		RunID:                 strings.TrimSpace(record.RunID),
		Err:                   err,
		Output:                inline,
		AwaitedByDispatcher:   awaited,
		ExecutionID:           strings.TrimSpace(record.ExecutionID),
		DispatcherWaiting:     dispatcherWaiting,
		// The attempt's own error is often a bare context.Canceled that dropped
		// the context cause; the execution context still carries it.
		StoppedByUser: errors.Is(context.Cause(ctx), errSubagentStoppedByUser),
	})
}

func subagentExecutorOf(fac Factory) SubagentExecutor {
	if fac.Owner == nil {
		return nil
	}
	return fac.Owner.SubagentExecutor
}

// subagentRunContext makes a subagent run its own: its own model-usage scope
// and its own foreground stream sink.
//
// Usage first. The child is a separate run with its own persisted row, so its
// calls must not roll up into the dispatching run's accumulator as well: the
// parent's persisted total would then include the child, and every sum over a
// run tree — /status's session usage, the cache hit rate — would count the
// child twice. Surfaces that show a turn's work including its subagents add
// the subagents' usage on top from the child's own tagged usage events.
//
// Then the stream sink: a subagent must never inherit the dispatching surface's sink. That sink
// belongs to the primary conversation and carries no AgentID, so every
// assistant and reasoning delta the child streams is attributed to the primary
// agent and retained in the main transcript instead of the subagent's own
// view. Its closing answer is the most visible casualty: nothing follows it
// inside the child to flush the surface's text buffer, so the child's whole
// spoken output surfaces in the parent conversation as one block the moment
// the parent's next tool call or turn end flushes that buffer — which is
// exactly where a user looking for the subagent's conclusion cannot see it.
//
// The replacement republishes the child's stream as roster-key-tagged run
// events, the only form the surfaces route per agent. The parent-owned
// callbacks are deliberately dropped rather than forwarded: Streamed (a child
// marking the parent's turn as streamed suppresses the parent's own final
// message) and OnResponseCompleted (the child does not own the text the parent
// has buffered; the OnResponseCompleted set below is this sink's own request
// boundary, not a forwarding of the parent's — it archives the child's gauge
// at one record per response). OnResponseStarted is replaced rather than
// dropped: it opens no parent state, and it is the moment the child's
// first-token wait ends — stamped once on the channel's execution window and
// published so the subagent views show the wait live, the same beat the main
// turn's callback reports for the conversation.
// OnUsageSnapshot is replaced, not dropped: the child's own usage
// snapshot is published tagged with its roster key, so the gauge in its view
// shows its context — the parent's footer never sees it.
func subagentRunContext(ctx context.Context, own *Runner, sink event.Sink, runID, sessionID string, record agent.HistoryEntry) context.Context {
	ctx = llm.WithoutUsageAccumulator(ctx)
	rosterKey := subagentRosterKey(record)
	if sink == nil || rosterKey == "" {
		return ctx
	}
	// The window lives on the channel; a test runner with no owner has none,
	// and a nil channel observes nothing.
	var ch *subagentChannel
	if own != nil {
		ch = subagentChannelFor(own.subagentFactory(), record)
	}
	var streamed bool
	stream := EventStreamSink(ctx, sink, runID, sessionID, rosterKey, &streamed, func() {
		if wait, ok := ch.observeFirstToken(); ok {
			publishEvent(ctx, sink, runID, sessionID, event.RunEventFirstToken, event.FirstTokenPayload{
				AgentID:      rosterKey,
				FirstTokenMs: wait.Milliseconds(),
			})
		}
	})
	stream.OnUsage = func(inputTokens, outputTokens int) {
		if inputTokens <= 0 && outputTokens <= 0 {
			return
		}
		publishEvent(ctx, sink, runID, sessionID, event.RunEventUsageDelta, event.UsageDeltaPayload{AgentID: rosterKey, InputTokens: inputTokens, OutputTokens: outputTokens})
	}
	// The child's context gauge: each response's absolute occupancy, budgeted
	// on the model the record says this subagent runs on. The event carries
	// the roster key and the child's run id, so it lands in the subagent's
	// view and nowhere else. OnUsageSnapshot is a live gauge a provider may
	// fire once per chunk, so the snapshot is only observed here and the
	// event is filed once at the request's end boundary — one record per
	// response, the unified token_budget_updated contract.
	budget := &llm.UsageSnapshotRecord{}
	flushBudget := func() {
		in, out, ok := budget.Take()
		if !ok {
			return
		}
		if payload, ok := ContextBudget(own, sessionID, &record, in+out); ok {
			publishEvent(ctx, sink, runID, sessionID, event.CompactEventBudgetUpdated, payload)
		}
	}
	stream.OnUsageSnapshot = func(inputTokens, outputTokens int) {
		if inputTokens <= 0 && outputTokens <= 0 {
			return
		}
		budget.Observe(inputTokens, outputTokens)
	}
	// This sink's own request boundaries: OnResponseCompleted files the
	// completed response's gauge, OnEnd also covers a cancelled request. Take
	// drains, so a response that hits both boundaries still yields one record.
	stream.OnResponseCompleted = func() { flushBudget() }
	stream.OnEnd = func() { flushBudget() }
	return llm.WithStreamSink(ctx, stream)
}

// EventStreamSink streams what the model says as run events on the
// conversation — its text, its reasoning, and the searches a provider runs
// for it — as it says them. It is how a surface that shows the conversation
// through its event log sees an answer being written: a subagent's view, and
// the web's conversation. agentID tags a subagent's stream and is empty for
// the primary agent's. streamed is set once anything was streamed.
// onResponseStarted, when given, fires the moment this sink's model begins
// producing output.
func EventStreamSink(ctx context.Context, sink event.Sink, runID, sessionID, agentID string, streamed *bool, onResponseStarted ...func()) *llm.StreamSink {
	agentID = strings.TrimSpace(agentID)
	stream := &llm.StreamSink{
		Streamed: streamed,
		OnDelta: func(text string) {
			if text != "" {
				publishEvent(ctx, sink, runID, sessionID, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: text, AgentID: agentID})
			}
		},
		OnReasoningDelta: func(text string) {
			if text != "" {
				publishEvent(ctx, sink, runID, sessionID, event.RunEventReasoningDelta, event.ReasoningDeltaPayload{Text: text, AgentID: agentID})
			}
		},
		OnReasoningDone: func() {
			publishEvent(ctx, sink, runID, sessionID, event.RunEventReasoningDone, event.ReasoningDonePayload{AgentID: agentID})
		},
		// An answer-text block ended inside the response: watching surfaces
		// seal the streamed assistant block they hold for it.
		OnTextBlockDone: func() {
			publishEvent(ctx, sink, runID, sessionID, event.RunEventAssistantDone, event.AssistantDonePayload{AgentID: agentID})
		},
		// The transport retry is published here and nowhere else: the failure and
		// the retry about to run (and, Cleared, its end) reach every watching
		// surface through the same event, cards on both ends driven by one
		// payload.
		OnTransportRetry: func(tr llm.TransportRetry) {
			errText := ""
			if tr.Err != nil {
				errText = tr.Err.Error()
			}
			publishEvent(ctx, sink, runID, sessionID, event.RunEventTransportRetry, event.TransportRetryPayload{
				Retry:                tr.Retry,
				Total:                tr.Total,
				WaitMs:               tr.Wait.Milliseconds(),
				Error:                errText,
				Status:               tr.Status,
				AgentID:              agentID,
				Cleared:              tr.Cleared,
				DropFinishedThinking: tr.DropFinishedThinking,
				DropAttemptOutput:    tr.DropAttemptOutput,
			})
		},
		// A line about the response itself — an answer finished from what
		// completed, a stream retried without streaming — belongs in the
		// conversation, so it is published as a stored event the surfaces
		// replay with it.
		OnResponseNotice: func(n llm.ResponseNotice) {
			publishEvent(ctx, sink, runID, sessionID, event.RunEventResponseNotice, event.ResponseNoticePayload{
				Kind:    string(n.Kind),
				Text:    n.Text,
				AgentID: agentID,
			})
		},
		// Provider-executed web search reaches a surface only through this
		// callback, so it is published as the tool step every surface already
		// renders. Its facts are built here beside the meta, once per boundary,
		// because this direct constructor bypasses RunEventFromStep.
		OnWebSearch: func(id, detail string, completed bool) {
			stepID := tool.ProviderWebSearchStepID(id)
			summary := tool.ProviderWebSearchSummary(detail, completed)
			meta := tool.ProviderWebSearchMeta(detail, completed, agentID)
			facts := tool.CardFactsJSONFromMeta(meta, completed)
			if !completed {
				publishEvent(ctx, sink, runID, sessionID, event.RunEventToolStarted, event.ToolCallStartedPayload{
					Kind:         event.RunEventToolStarted,
					StepID:       stepID,
					Description:  summary,
					ToolName:     tool.ProviderWebSearchToolName,
					DisplayFacts: facts,
					ToolMeta:     webSearchEventMeta(meta),
				})
				return
			}
			publishEvent(ctx, sink, runID, sessionID, event.RunEventToolCompleted, event.ToolCallCompletedPayload{
				Kind:         event.RunEventToolCompleted,
				StepID:       stepID,
				Description:  summary,
				ToolName:     tool.ProviderWebSearchToolName,
				DisplayFacts: facts,
				ToolMeta:     webSearchEventMeta(meta),
			})
		},
	}
	if len(onResponseStarted) > 0 && onResponseStarted[0] != nil {
		stream.OnResponseStarted = onResponseStarted[0]
	}
	return stream
}

// webSearchEventMeta carries a tool.ToolMeta across the event boundary, which
// has its own copy of the same shape. Only the fields a web search row needs
// cross here; present_files — the one call with delivered rows — is
// primary-agent only, so this path never carries any.
func webSearchEventMeta(meta tool.ToolMeta) event.ToolCallMeta {
	return event.ToolCallMeta{
		ToolName:   meta.ToolName,
		Status:     meta.Status,
		Purpose:    meta.Purpose,
		Invocation: meta.Invocation,
		Input:      meta.Input,
		AgentID:    meta.AgentID,
		AgentType:  meta.AgentType,
		AgentKind:  meta.AgentKind,
	}
}

func runForkSubagent(ctx context.Context, fac Factory, prep preparedSubagent) (subagentExecResult, error) {
	own := fac.Owner
	if own == nil {
		return subagentExecResult{}, fmt.Errorf("fork subagent requires runner")
	}
	telemetry.IncSubagentEnter()
	defer telemetry.IncSubagentExit()
	flight := getSubagentFlight(fac)
	select {
	case flight <- struct{}{}:
		defer func() { <-flight }()
	case <-ctx.Done():
		return subagentExecResult{}, ctx.Err()
	}
	started := time.Now()
	llmClient := own.ForkLLM()
	if llmClient == nil {
		return subagentExecResult{}, fmt.Errorf("fork llm unavailable")
	}
	cacheSafe, err := own.CacheSafeParamsForRun(ctx)
	if err != nil {
		return subagentExecResult{}, err
	}

	// State the file access scope in the fork subagent's rendered system prompt
	// so it knows where its default scope is, and how to leave it, from the
	// start. The project root is the user's cwd (first allowed root from the
	// tools state), NOT the forebrain home directory — using Home here would name
	// ~/.forebrain as the scope, hiding the actual project from the subagent.
	if projectRoot := fac.projectRoot(); projectRoot != "" {
		if wsRoot := strings.TrimSpace(fac.ActiveWorkspaceRoot()); wsRoot != "" {
			constraint := agent.FileAccessScopeSystemPrompt(projectRoot, wsRoot)
			cacheSafe.RenderedSystemPrompt = strings.TrimSpace(cacheSafe.RenderedSystemPrompt) + "\n\n" + constraint
			cacheSafe.SystemPrompt = strings.TrimSpace(cacheSafe.SystemPrompt) + "\n\n" + constraint
		}
	}
	parentMsgs, ok := forkRuntimeSnapshotFromContext(ctx)
	if ok && len(parentMsgs) > 0 {
		cacheSafe.ParentMessages = deepCloneMessages(parentMsgs)
		if len(parentMsgs) > 0 {
			last := parentMsgs[len(parentMsgs)-1]
			if last.Role == llm.RoleAssistant && len(last.ToolCalls) > 0 {
				cacheSafe.ParentAssistantToolMessage = cloneMessagePtr(&last)
				forked, ferr := BuildForkedMessages(prep.task, last)
				if ferr == nil {
					// Build per-agent execution context: child runID for step
					// recording, agent identity for step-hook tagging, and an
					// StreamSink so assistant/reasoning deltas stream to the
					// TUI tagged by the subagent's roster key.
					agentCtx := ctx
					agentCtx = tool.WithConversationSessionID(agentCtx, prep.sessionID)
					// Give each fork agent a distinct intermediate_tool session key
					// so concurrent subagents write to separate files instead of
					// sharing the parent session file.
					if prep.workerSessionID != "" {
						agentCtx = llm.WithAgentSessionID(agentCtx, prep.workerSessionID)
					}
					if entryRunID := strings.TrimSpace(prep.entry.RunID); entryRunID != "" {
						agentCtx = tool.WithRunID(agentCtx, entryRunID)
					}
					// Thread project root and workspace root through context so
					// typedsubagent_llm.go can state the file access scope in the
					// system prompt, and so the permission layer (permissions.go,
					// runner.go) can detect subagent context. The project root is
					// the user's cwd (first allowed root), not the forebrain home
					// directory.
					agentCtx = tool.WithProjectRoot(agentCtx, fac.projectRoot())
					// A subagent of a batch execution works in the same task
					// workspace its dispatcher does, and carries the same task
					// context: it is doing the task, not a conversation about
					// it.
					if ws := tool.TaskWorkspaceFromContext(ctx); ws != "" {
						agentCtx = tool.WithTaskWorkspace(agentCtx, ws)
						agentCtx = tool.WithTaskContext(agentCtx, tool.TaskContextFromContext(ctx))
						if boundary, ok := tool.BatchBoundaryFromContext(ctx); ok {
							agentCtx = tool.WithBatchBoundary(agentCtx, boundary)
						}
					}
					agentCtx = tool.WithWorkspaceRoot(agentCtx, fac.ActiveWorkspaceRoot())
					rosterKey := subagentRosterKey(prep.entry)
					if rosterKey != "" {
						agentCtx = tool.WithHookAgentID(agentCtx, rosterKey)
					}
					// Same detachment the executor path performs in
					// executeSubagent: the in-process fork agent speaks with
					// its own voice, not the dispatching agent's.
					agentCtx = subagentRunContext(agentCtx, own, own.Events, prep.entry.RunID, prep.sessionID, prep.entry)
					// The fork's system is frozen at birth and replays byte
					// for byte on every continuation (decision D6): the
					// frozen value is the system of the first request, so the
					// cached prefix survives. The store answers with the
					// already-frozen value when a sibling won the race; a
					// freeze that did not land (a store that cannot record
					// it) leaves the continuation to the legacy branch.
					_, _, _ = own.SessionStore.FreezeSessionPromptState(agentCtx, prep.workerSessionID, forkSystemPromptKey, cacheSafe.RenderedSystemPrompt)
					// The worker session's own partial capture: a cancelled
					// execution persists what it did, and installing it here
					// keeps the dispatching run's capture from collecting
					// the fork's rows.
					capture := NewPartialSessionCapture()
					agentCtx = WithPartialSessionCapture(agentCtx, capture)
					forkModel := forkAgentModel(own, prep)
					// The initial list lands in the worker session the moment
					// it exists, so a mid-run failure still leaves the full
					// prefix behind; the store's own tail-compare then skips
					// these rows when the finished execution persists.
					outcome, err := RunFork(agentCtx, RunParams{
						LLM:            llmClient,
						CacheSafe:      cacheSafe,
						PromptMessages: forked,
						CanUseTool:     func(string) bool { return true },
						Tools:          own.tools,
						AgentBaseName:  "subagent",
						AgentType:      "fork",
						AgentID:        prep.entry.AgentID,
						// Same root the SubagentStop hook reads back through
						// hook.SidechainTranscriptPath; both must resolve to
						// this agent's workspace or the hook gets a dead path.
						WorkspaceRoot: fac.workspaceRoot(),
						SessionID:     prep.sessionID,
						ParentRunID:   prep.parentRunID,
						ForkLabel:     "subagent",
						QuerySource:   prep.entry.QuerySource,
						OnInitialMessages: func(initial []llm.Message) {
							_ = own.SessionStore.AppendMessageSequenceForRun(context.Background(), prep.workerSessionID, prep.entry.RunID, initial, forkModel, "")
						},
						SidechainFrom: 0,
						RegisterTools: forkSubagentToolRegistrar(own),
					})
					// An executor-less runner is a legal assembly — the fork
					// fallback path is exactly what refuses one — so the
					// persistence rides on the same presence check the
					// fallback uses, not on a second convention.
					if own.SubagentExecutor != nil {
						own.SubagentExecutor.PersistSubagentTurn(agentCtx, SubagentTurn{
							WorkerSessionID: prep.workerSessionID,
							RunID:           prep.entry.RunID,
							Model:           forkModel,
							Result:          forkOutcomeResult(outcome),
							Partial:         capture.Snapshot(),
							Err:             err,
							Started:         started,
						})
					}
					if err != nil {
						return subagentExecResult{}, err
					}
					out := ""
					if outcome != nil && outcome.Result != nil {
						out = outcome.Result.TextContent()
					}
					return subagentExecResult{
						AgentID:     prep.entry.AgentID,
						RunID:       prep.entry.RunID,
						ParentRunID: prep.entry.ParentRunID,
						SessionID:   prep.entry.SessionID,
						Output:      out,
					}, nil
				}
			}
		}
	}
	// The fallback dispatches through the executor, which reads the roster key off
	// the context to route the child's frames; prep.ctx has not been tagged yet
	// on this branch.
	fallbackCtx := tool.WithConversationSessionID(ctx, prep.sessionID)
	fallbackCtx = tool.WithHookAgentID(tool.WithForkChild(fallbackCtx, true), subagentRosterKey(prep.entry))
	outText, err := executeSubagent(fallbackCtx, fac, prep.entry, prep.task, nil, prep.superviseRunID, prep.parentRunID, prep.sessionID, prep.workerSessionID, "")
	if err != nil {
		return subagentExecResult{}, err
	}
	return subagentExecResult{
		AgentID:     prep.entry.AgentID,
		RunID:       prep.entry.RunID,
		ParentRunID: prep.entry.ParentRunID,
		SessionID:   prep.entry.SessionID,
		Output:      outText,
	}, nil
}

// ensureSubagentSession opens the subagent's worker session in the state
// store, exactly once per dispatch: born a subagent conversation of the
// conversation that dispatched it, never renamed, never re-parented. The cwd
// and branch take the store defaults — a subagent works where its
// conversation works, and the conversation was born there.
func ensureSubagentSession(ctx context.Context, fac Factory, entry agent.HistoryEntry) error {
	if fac.Owner == nil || fac.Owner.SessionStore == nil {
		return nil
	}
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = strings.TrimSpace(entry.AgentType)
	}
	return fac.Owner.SessionStore.EnsureAt(ctx, entry.WorkerSessionID, title, state.SessionBirth{
		Source:          state.SessionSourceSubagent,
		ParentSessionID: entry.SessionID,
	})
}

// forkSystemPromptKey is the frozen system of a fork subagent's worker
// session: the exact system of its first request, kept for the life of the
// fork so a continuation replays the same prefix byte for byte (decision
// D6). Rewriting it would invalidate the cached prefix every continuation
// shares, which is why later changes to how a fork's system is composed
// reach only forks born after them.
const forkSystemPromptKey = "fork_system_prompt"

// worktreeCleanupTimeout bounds the removal of a worktree a dispatch created
// and never handed over to a running subagent.
const worktreeCleanupTimeout = 60 * time.Second

// forkSubagentToolRegistrar is the tool set a fork subagent runs with: the
// dispatching runtime's own tools, cloned per registry.
//
// The clone is load-bearing: LoadedTools returns the parent agent's shared
// *llm.Tool pointers, and both ToolRegistry.Add and tool.Register append
// middlewares to the receiver. Without cloning, concurrent fork subagents
// (subagent_fanout) race on the shared tools' middleware slices, corrupting
// registration and leaving subagents without usable tools. The clone shares
// the handler closure (same tool.State / allowed roots as the parent) but
// owns a fresh middleware slice.
func forkSubagentToolRegistrar(own *Runner) func(*ToolRegistry) error {
	return func(reg *ToolRegistry) error {
		for _, t := range own.LoadedTools() {
			if t == nil {
				continue
			}
			if err := reg.Add(t.Clone()); err != nil {
				return err
			}
		}
		return nil
	}
}

// forkOutcomeResult is the finished fork's result, nil on a failed one.
func forkOutcomeResult(outcome *RunOutcome) *agent.Result {
	if outcome == nil {
		return nil
	}
	return outcome.Result
}

// forkAgentModel names the model a fork ran on: the model this execution was
// pinned to at dispatch, which for a fork is the conversation's model as it
// stood then. A record with no model — a dispatch that resolved none — falls
// back to resolving it the way the primary session's rows do.
func forkAgentModel(own *Runner, prep preparedSubagent) string {
	if model := strings.TrimSpace(prep.entry.Model); model != "" {
		return model
	}
	if own == nil {
		return ""
	}
	_, model, _ := AgentModel(own, prep.sessionID, &agent.HistoryEntry{AgentKind: "fork"})
	return model
}

// prepareSubagentExecutionResolved is the shared body. It takes the dispatch
// whole, so a child's identity — its task id, the title it was named with, the
// prompt, the subtype — reaches the history entry in one piece instead of as a
// row of positional strings. d.resolve decides which definitions the caller may
// dispatch: the tool path passes the public resolver, while an internal
// dispatcher (plan review) passes the full one so it can run a built-in subtype
// that is deliberately absent from the enum the model sees.
func prepareSubagentExecutionResolved(baseCtx context.Context, fac Factory, d subagentDispatch) (preparedSubagent, error) {
	own := fac.Owner
	task := d.task
	rawSubtype := strings.TrimSpace(d.subtype)
	// Last-resort gate, below the call and list gates: a dispatch whose caller
	// is itself a subagent execution can never reach here legitimately, but a
	// future entry point that forgets the earlier gates must still be unable
	// to create a nested worker session or run row. Refuse before anything is
	// persisted.
	if tool.IsSubagentRunFromContext(baseCtx) {
		return preparedSubagent{}, fmt.Errorf("subagent tools are only available to the primary agent")
	}
	if own == nil {
		return preparedSubagent{}, fmt.Errorf("subagent requires runner")
	}
	if rawSubtype != "" && own.SubagentExecutor == nil {
		return preparedSubagent{}, fmt.Errorf("subagent requires an in-process executor")
	}
	// A dispatch may ask for a git worktree of its own (owner 2026-11-10).
	// It is created before the child run record, so the record, its spawned
	// event and the path the receipt answers with all name the same tree.
	// A batch task is refused: its unattended approval rule and an isolation
	// boundary cannot be mixed without one of them lying about the other.
	worktreeDir := ""
	worktreeName := ""
	worktreeOwned := false
	if name := strings.TrimSpace(d.worktree); name != "" {
		if tool.TaskWorkspaceFromContext(baseCtx) != "" {
			return preparedSubagent{}, fmt.Errorf("a worktree dispatch needs an interactive session")
		}
		dir, err := tool.CreateWorktree(baseCtx, fac.projectRoot(), name)
		if err != nil {
			return preparedSubagent{}, err
		}
		worktreeDir = dir
		worktreeName = name
		worktreeOwned = true
	}
	// A worktree created above belongs to this dispatch until it hands the run
	// over: every later error return removes the tree and its branch so a
	// failed dispatch leaves neither an orphan worktree nor a taken name.
	defer func() {
		if !worktreeOwned || worktreeDir == "" {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), worktreeCleanupTimeout)
		defer cancel()
		if rmErr := tool.RemoveWorktree(cleanupCtx, fac.projectRoot(), worktreeName); rmErr != nil {
			slog.Warn("remove orphan worktree after failed subagent dispatch", "worktree", worktreeDir, "err", rmErr)
		}
	}()
	cat := SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType())
	parent := strings.TrimSpace(tool.RunIDFromContext(baseCtx))
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(baseCtx))
	if sid == "" {
		sid = "default"
	}
	runCtx := baseCtx
	childRunID := ""
	parentRunID := ""
	if own.RunRT != nil && parent != "" {
		// Clipped without a marker, as before — but on a rune boundary: this
		// preview becomes the subagent run's title in the roster.
		preview := llm.TruncateBytes(strings.TrimSpace(task), 512, "")
		cr, createErr := own.RunRT.CreateSubagentRun(runCtx, parent, sid, preview)
		if createErr != nil {
			return preparedSubagent{}, fmt.Errorf("persist subagent run: %w", createErr)
		}
		if cr == nil || strings.TrimSpace(cr.ID) == "" {
			return preparedSubagent{}, fmt.Errorf("persist subagent run: empty run record")
		}
		childRunID = cr.ID
	} else if parent != "" {
		parentRunID = parent
	}
	// The child's own input runtime is attached by runSubagentExecution when it
	// runs; nothing here inherits the dispatching agent's.
	cctx, cancelCause := context.WithCancelCause(runCtx)
	cancel := func() { cancelCause(nil) }
	cctx = tool.WithConversationSessionID(cctx, sid)
	cacheKey := strings.TrimSpace(llm.PromptCacheKeyFromContext(baseCtx))
	if cacheKey == "" {
		cacheKey = sid
	}
	cctx = llm.WithPromptCacheKey(cctx, cacheKey)
	// Thread project root and workspace root through the subagent context so
	// the typed-subagent prompt middleware and the permission layer
	// (permissions.go, runner.go) can detect subagent boundaries. The
	// project root is the user's cwd (first allowed root from the tools
	// state), not the forebrain home directory — using Home here would name
	// ~/.forebrain as the subagent's scope, hiding the real project.
	if pr := fac.projectRoot(); pr != "" {
		cctx = tool.WithProjectRoot(cctx, pr)
	}
	// Every tool of this child — file tools, @-mentions, the shell's cwd,
	// shell-diff — resolves inside the worktree from here on, and GuardWrite
	// refuses a write outside it. It is not a task workspace: the child still
	// asks for approvals like any other run.
	if worktreeDir != "" {
		cctx = tool.WithIsolatedWorktree(cctx, worktreeDir)
	}
	// The task workspace and task context follow the dispatch: a subagent of a
	// batch execution works inside the execution's workspace, under the same
	// task facts its dispatcher was given.
	if ws := tool.TaskWorkspaceFromContext(baseCtx); ws != "" {
		cctx = tool.WithTaskWorkspace(cctx, ws)
		cctx = tool.WithTaskContext(cctx, tool.TaskContextFromContext(baseCtx))
		if boundary, ok := tool.BatchBoundaryFromContext(baseCtx); ok {
			cctx = tool.WithBatchBoundary(cctx, boundary)
		}
	}
	if wsRoot := strings.TrimSpace(fac.ActiveWorkspaceRoot()); wsRoot != "" {
		cctx = tool.WithWorkspaceRoot(cctx, wsRoot)
	}
	now := time.Now().Unix()
	resolvedSubagentType := ""
	if t := strings.TrimSpace(rawSubtype); t != "" {
		resolvedSubagentType = t
	}
	agentID := uuid.NewString()
	agentType := "fork"
	agentKind := "fork"
	runtimeKind := "fork_subagent"
	defSource := "parent"
	workerSessionID := fac.AgentName + ":" + sid + ":" + agentID + ":" + uuid.NewString()
	if t := resolvedSubagentType; t != "" {
		def, derr := d.resolve(t)
		if derr != nil {
			cancel()
			return preparedSubagent{}, derr
		}
		agentType = def.Name
		agentKind = "typed"
		runtimeKind = "typed_subagent"
		defSource = def.Source
		// A custom subagent's tool policy belongs to the run, not to a table
		// keyed by type name, so it travels on the execution's context: every
		// context derived from it — the exec context, the model calls, an
		// approval resume — answers GuardTool and the tool filter the same way.
		if policy, hasPolicy := cat.ToolPolicy(agentType); hasPolicy {
			cctx = tool.WithSubagentToolPolicy(cctx, policy)
		}
	}
	// Register the child's run against its worker session — the session whose
	// queue is this subagent's input channel — so the controller and the
	// channel resolve the same queue for it.
	//
	// The run is tagged a child of the *conversation*, read off the dispatching
	// context's conversation session — not off sid: inside a subagent's own
	// execution sid is the worker session, so a nested dispatch keyed on sid
	// would name a worker session as the parent conversation and a per-session
	// cancel or enumeration could never find the conversation that owns it.
	detach := func() {}
	if childRunID != "" && own.Control != nil {
		own.Control.TrackChild(childRunID, workerSessionID, tool.ConversationSessionIDFromContext(baseCtx), cancel, own.AgentName)
		detach = func() { own.Control.Finish(childRunID) }
	}
	// From here the child run is registered with the controller, and the
	// registration owns the worker session's queue: the queue carries the
	// runtime the registration attached, and a queue that carries one is
	// kept for the life of the process. A path that leaves without handing
	// the run over has to give both back — a run left registered is a run
	// LiveRuns lists forever, and a queue left attached is a queue nothing
	// will ever release. The defer does that for every early return, so a
	// new one cannot forget; the flag is the hand-over, after which the
	// caller owns the detach.
	var handedOver bool
	defer func() {
		if handedOver {
			return
		}
		// The dispatch never started the child, so the runtime on the
		// worker session's queue is still the registration's placeholder:
		// it goes with the run, or the queue stays for the life of the
		// process.
		if q, _, ok := own.Control.Queue(childRunID); ok {
			q.Detach()
		}
		detach()
	}()
	// If the parent agent is in plan mode, the child inherits it: its modestore
	// entry is set to plan mode so sessionctx.AgentContextForProject (called by
	// the subagent bridge) reads plan mode, wires AllowedPlanPath, and
	// planModeLLM (wrapped on the runner's LLM chain) injects plan reminders.
	// The typed workers with instructions of their own (explore, verification,
	// plan, plan-reviewer, goal-evaluator) are exempt: the parent's plan-mode
	// reminder would contradict what they were dispatched to do, and the plan
	// family writes files by its own prompt. A write-capable type without such
	// instructions, such as general-purpose, is NOT exempt, or spawning one
	// would be a way to edit the codebase mid-planning.
	//
	// The entry must be written to the workspace root, the per-agent state root
	// every reader resolves (Runner.StateRoot / primaryagent.ActiveStateRoot).
	// Writing it under fac.Home instead lands in ~/.forebrain/state/modes while the
	// bridge reads ~/.forebrain/workspace/state/modes, and the child silently runs
	// in agent mode.
	if tool.ModeFromContext(baseCtx) == string(state.ModePlan) &&
		!subagentDispatchBlocksFileWrites(cat, rawSubtype) {
		_ = state.Set(fac.workspaceRoot(), workerSessionID, state.State{
			Mode:          state.ModePlan,
			Phase:         "plan",
			PrePlanMode:   state.ModeAgent,
			PlanTurnCount: 0,
		})
	}
	taskText := strings.TrimSpace(task)
	entry := agent.HistoryEntry{
		AgentID:          agentID,
		AgentKind:        agentKind,
		TaskID:           strings.TrimSpace(d.taskID),
		RunID:            childRunID,
		ParentRunID:      parent,
		SessionID:        sid,
		WorkerSessionID:  workerSessionID,
		ParentToolCallID: strings.TrimSpace(tool.ToolUseIDFromContext(baseCtx)),
		TaskIndex:        subagentTaskIndexFromContext(baseCtx),
		ExecutionID:      childRunID,
		QuerySource:      subagentQuerySource(agentKind, agentType, defSource),
		Title:            tool.SubagentTaskTitle(d.title, taskText),
		Task:             taskText,
		Status:           agent.StatusRunning,
		StartedAt:        now,
		UpdatedAt:        now,
		AgentType:        agentType,
		RuntimeKind:      runtimeKind,
		DefSource:        defSource,
		Worktree:         worktreeDir,
	}
	// The model this run is pinned to is a property of the execution, decided
	// once, here: recorded with the entry, so its spawned event and every
	// surface reading that event name the model the run actually uses, and
	// pinned on the execution's context, so its requests go to that model and
	// nowhere else. A dispatch-time choice (plan review) comes first — the user
	// picked it — then the model this primary agent configures for the type,
	// then the model the agent runs on otherwise: the type's own chain, or the
	// conversation's. Resolving any of it again further down is how a run gets
	// announced as one model and served by another.
	pin := SubagentModelOverride{}
	// ModelLive is the model argument's mark, not any live row's: a
	// continuation rereads and re-authorizes that row (subagentRecordPin),
	// because the model argument is a choice the switch governs. A configured
	// type's row is read again at every dispatch by definition, so marking it
	// live would put a configured dispatch through that switch. The one
	// waiver persists: a row admitted as the conversation's current keeps
	// that authorization in the record (ModelAuthorizedAsCurrent), so a
	// continuation does not re-judge it against a later selection (plan 334).
	modelLive := false
	// The /goal evaluator takes its model from the settings page alone (plan 299):
	// a dispatch-time pin is a caller's choice, and the check is not the
	// caller's. Every other type keeps the three-level chain untouched — the
	// plan reviewer's pin is the user's pick in the approval card and stays
	// first for it (plan 283). Behind that pick sits the agent's own pin
	// (plan 352): the approval card offers it as the preferred row, and a run
	// started without a card — headless, gateway — reaches the same entry here
	// through cat.Model, so one chain answers both.
	if override, ok := SubagentModelOverrideFromContext(baseCtx); ok && agentType != GoalEvaluatorSubagentType {
		pin = override
		modelLive = pin.Entry != nil
	} else if modelID, provider, model, effort, ok := cat.Model(agentType); ok {
		pin = SubagentModelOverride{ModelID: modelID, Provider: provider, Model: model, Effort: effort}
		// The row behind that id is read live, with its version: the settings
		// page can move the row's default effort or its key and endpoint, and
		// the next dispatch follows it without waiting for the next adoption
		// (plan 304). The pair comes from the row too — the client is built
		// from it, so the recorded model must be the one the requests go to. A
		// row that is missing or unreadable leaves the pin on the snapshot,
		// which is what every dispatch of the type did before.
		if rowEntry, version, ok := configuredRowByID(baseCtx, fac, modelID); ok {
			pin.Provider = strings.TrimSpace(rowEntry.Provider)
			pin.Model = strings.TrimSpace(rowEntry.Model)
			pin.Entry, pin.Version = &rowEntry, version
		}
	} else if provider, model, effort := AgentModel(own, sid, &agent.HistoryEntry{
		AgentType: agentType, AgentKind: agentKind,
	}); strings.TrimSpace(model) != "" {
		// The effort is part of the model a run is pinned to, and this is the
		// one its requests ran at before they were pinned: the conversation's
		// own, when this dispatch carries its selection.
		if sel, ok := SessionModelSelectionFromContext(baseCtx); ok &&
			strings.TrimSpace(sel.Model) == strings.TrimSpace(model) && strings.TrimSpace(sel.Effort) != "" {
			effort = strings.TrimSpace(sel.Effort)
		}
		pin = SubagentModelOverride{Provider: provider, Model: model, Effort: effort}
		if sel, ok := SessionModelSelectionFromContext(baseCtx); ok && strings.TrimSpace(sel.Model) == strings.TrimSpace(model) {
			pin.ModelID = strings.TrimSpace(sel.ModelID)
		}
		if pin.ModelID == "" {
			pin.ModelID = ModelIDForAgentModel(own.Config(), own.activeAgentNameForModel(), provider, model)
		}
	}
	if pin.valid() {
		entry.ModelProvider = strings.TrimSpace(pin.Provider)
		entry.Model = strings.TrimSpace(pin.Model)
		entry.ModelID = strings.TrimSpace(pin.ModelID)
		entry.ReasoningEffort = strings.TrimSpace(pin.Effort)
		entry.ModelLive = modelLive
		entry.ModelAuthorizedAsCurrent = pin.AuthorizedAsCurrent
		cctx = WithSubagentModelOverride(cctx, pin)
	}
	// The worker session is born before anything can reference it. Its row is
	// what turns "a string in the ledger" into a session: every message row
	// this execution writes carries it as a foreign key. Birth is also what
	// carries the session-purpose identity plan 002 reads on: the
	// worker conversation is private to this subagent, its parent is the
	// conversation that dispatched it, and every conversation list filters it
	// out in SQL.
	if err := ensureSubagentSession(baseCtx, fac, entry); err != nil {
		cancel()
		return preparedSubagent{}, fmt.Errorf("persist subagent session: %w", err)
	}
	// The child run and its worker session's queue are the caller's from
	// here on: the deferred release above stands down, and the execution
	// releases the queue when it ends.
	handedOver = true
	worktreeOwned = false
	return preparedSubagent{
		ctx:             cctx,
		cancel:          cancel,
		stop:            cancelCause,
		detach:          detach,
		entry:           entry,
		superviseRunID:  childRunID,
		parentRunID:     parentRunID,
		sessionID:       sid,
		workerSessionID: workerSessionID,
		task:            taskText,
		agentType:       agentType,
		subagentType:    resolvedSubagentType,
		agentKind:       agentKind,
		runtimeKind:     runtimeKind,
		defSource:       defSource,
	}, nil
}

func finishSubagentExecution(fac Factory, handle *agent.Handle, entry agent.HistoryEntry) {
	entry = normalizeSubagentFinal(entry)
	if handle != nil {
		handle.Finish(entry)
	}
	if root := fac.subagentScopeRoot(); root != "" {
		_ = agent.AppendHistory(root, entry)
	}
}

func normalizeSubagentFinal(entry agent.HistoryEntry) agent.HistoryEntry {
	now := time.Now().Unix()
	if entry.UpdatedAt <= 0 {
		entry.UpdatedAt = now
	}
	if entry.StartedAt <= 0 {
		entry.StartedAt = entry.UpdatedAt
	}
	if entry.Status != agent.StatusRunning && entry.FinishedAt <= 0 {
		entry.FinishedAt = entry.UpdatedAt
	}
	if entry.Status == "" {
		entry.Status = agent.StatusFailed
	}
	return entry
}

// SubagentApprovalBudget bounds how many tool approvals one subagent run may
// ask the user for before the run is stopped. A worker that needs more than
// this has stopped making progress on its task and is only spending the
// operator's attention.
const SubagentApprovalBudget = 12

// runAcrossApprovals keeps one subagent run alive across its own tool
// approvals.
//
// An approval gate is a suspension point, not a failure: the child's run is
// parked, its pending action is on the queue, and the only thing missing is an
// answer. Everywhere a subagent is dispatched from inside a live tool call —
// subagent_run, subagent_fanout, the plan reviewer — that answer has to be
// obtained here, because the dispatcher cannot unwind. subagent_fanout is the
// clearest case: it is holding the in-flight results of every sibling task, and
// nothing above it can replay the dispatch, so unwinding one child's gate
// discards all of the fanout's work.
//
// approve puts the request to the user and returns the context the run resumes
// under. When the surface offers no such hook the error is returned unchanged,
// so the caller can fall back to the unwind-and-resume path the primary agent
// uses; a subagent is never refused a tool for lack of an approval path.
func runAcrossApprovals(
	ctx context.Context,
	approve tool.SubagentApprovalHook,
	initialSuperviseRunID string,
	label string,
	run func(runCtx context.Context, superviseRunID string) (string, error),
) (string, error) {
	runCtx := ctx
	superviseRunID := strings.TrimSpace(initialSuperviseRunID)
	for approvals := 0; ; approvals++ {
		out, err := run(runCtx, superviseRunID)
		if err == nil {
			return out, nil
		}
		var rae *tool.RequiresActionError
		if !errors.As(err, &rae) || rae == nil || approve == nil {
			return "", err
		}
		if approvals >= SubagentApprovalBudget {
			return "", fmt.Errorf("%s asked for more than %d tool approvals", label, SubagentApprovalBudget)
		}
		resumeCtx, aerr := approve(runCtx, rae)
		if aerr != nil {
			return "", aerr
		}
		if resumeCtx == nil {
			return "", fmt.Errorf("%s approval returned no resume context", label)
		}
		// The fence this resume must cross is crossed by the replay itself,
		// inside the child's orchestration loop. Crossing it here instead
		// covered the child's whole restart — prompt assembly, pre-hooks, a
		// possible compaction — with a phase that says the approved tool may
		// already have run.
		runCtx = resumeCtx
		// The gate was raised inside the child's own run, so that is the run the
		// replay must continue; run.Run tags the error with it before the id
		// reaches any caller.
		if rid := strings.TrimSpace(rae.RunID); rid != "" {
			superviseRunID = rid
		}
	}
}

func execGeneralSubagent(ctx context.Context, fac Factory, taskID, title, task, subagentType, worktree string) (subagentExecResult, error) {
	prep, output, err := dispatchSubagent(ctx, fac, subagentDispatch{
		taskID:   taskID,
		title:    title,
		task:     task,
		subtype:  subagentType,
		worktree: worktree,
		resolve:  SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType()).ResolvePublic,
		run: func(runCtx context.Context, fac Factory, prep preparedSubagent) (string, error) {
			// A gate this child hits is answered in place, while its run and its
			// dispatcher stay alive. Without the hook the error travels on
			// unchanged and the caller decides how to suspend.
			approve := tool.SubagentApprovalHookFromContext(runCtx, factoryToolsState(fac))
			label := "subagent " + strings.TrimSpace(prep.entry.AgentType)
			// The exec context carries this execution's channel runtime and the
			// model it was announced with; the wrapper below installs it in
			// place of the parent's.
			execCtx := subagentExecContext(prep)
			return runSubagentExecution(withSubagentAwaited(execCtx), fac, prep.entry, "", func(execCtx context.Context) (string, error) {
				if prep.agentKind == "fork" {
					return runAcrossApprovals(execCtx, approve, prep.superviseRunID, label,
						func(attemptCtx context.Context, _ string) (string, error) {
							execRes, forkErr := runForkSubagent(attemptCtx, fac, prep)
							return execRes.Output, forkErr
						})
				}
				return runAcrossApprovals(execCtx, approve, prep.superviseRunID, label,
					func(attemptCtx context.Context, superviseRunID string) (string, error) {
						return executeSubagent(
							attemptCtx, fac, prep.entry, prep.task, nil, superviseRunID, prep.parentRunID,
							prep.sessionID, prep.workerSessionID, prep.subagentType,
						)
					})
			})
		},
	})
	if err != nil {
		return subagentExecResult{}, err
	}
	return subagentExecResult{
		AgentID:     prep.entry.AgentID,
		RunID:       prep.entry.RunID,
		ParentRunID: prep.entry.ParentRunID,
		SessionID:   prep.entry.SessionID,
		Output:      output,
		Worktree:    prep.entry.Worktree,
	}, nil
}

// asyncSubagentContext rebuilds the context one fire-and-forget dispatch runs
// under: a fresh background context, because the execution outlives the turn
// that started it. Every fact of the dispatch that must cross that boundary
// crosses here explicitly — both what the child's own dispatch reads from its
// base context (the mode, a batch's workspace and task facts, the model pin,
// the session's model selection) and the dispatching turn's run-scoped hooks:
// the step hook that draws and records this child's tool cards (a background
// context inherits none, and the child's project runner has no process-wide
// fallback), and the three approval hooks that let a gated call inside the
// child be answered instead of failing the whole execution. The list has to
// stay in step with prepareSubagentExecutionResolved's reads. A hook the
// dispatcher does not carry stays absent: nothing is invented here.
func asyncSubagentContext(ctx context.Context) context.Context {
	base := context.Background()
	if sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sid != "" {
		base = llm.WithAgentSessionID(base, sid)
		base = tool.WithConversationSessionID(base, sid)
	}
	if cacheKey := strings.TrimSpace(llm.PromptCacheKeyFromContext(ctx)); cacheKey != "" {
		base = llm.WithPromptCacheKey(base, cacheKey)
	}
	if parent := strings.TrimSpace(tool.RunIDFromContext(ctx)); parent != "" {
		base = tool.WithRunID(base, parent)
	}
	// The dispatching call's id is the only fact a surface has to draw this
	// agent into that call's card; the async execution leaves the dispatching
	// context behind, so it has to be carried over explicitly.
	base = tool.WithToolUseID(base, tool.ToolUseIDFromContext(ctx))
	if hook := tool.StepHookFromContext(ctx, nil); hook != nil {
		base = tool.WithStepHook(base, hook)
	}
	if hook := tool.SubagentApprovalHookFromContext(ctx, nil); hook != nil {
		base = tool.WithSubagentApprovalHook(base, hook)
	}
	if hook := tool.InlineApprovalHookFromContext(ctx, nil); hook != nil {
		base = tool.WithInlineApprovalHook(base, hook)
	}
	// The facts the child's dispatch reads from its base context cross here
	// too. A dispatch is decided on the dispatching context and then runs on
	// this one, so a fact that is not moved is silently lost — the child does
	// not fail, it just behaves like something the caller never asked for:
	//
	//   - the mode (plan/agent): prepareSubagentExecutionResolved writes the
	//     child's own plan-mode entry from it, and GuardTool reads the same
	//     mode off the context — without it a write-capable child dispatched
	//     during planning could edit files;
	//   - a batch dispatch's workspace, task facts and boundary: the child
	//     works inside the execution's workspace under the same task;
	//   - the dispatch-time model pin: prepare records it and routes every
	//     request of the run on it (the model argument, or the plan review's
	//     pick) — dropped, the child runs the conversation's model and its
	//     record names that instead;
	//   - the session's model selection: the effort a child on the
	//     conversation's model runs at.
	//
	// The invariant: every fact a dispatching turn can carry that
	// prepareSubagentExecutionResolved reads from its base context has a line
	// here. A new one added there without one is a behaviour loss, not a
	// compile error. The one base-context read deliberately absent is the
	// fanout task index (subagentTaskIndexFromContext): only the synchronous
	// fanout sets it.
	if mode := strings.TrimSpace(tool.ModeFromContext(ctx)); mode != "" {
		base = tool.WithMode(base, mode)
	}
	if ws := strings.TrimSpace(tool.TaskWorkspaceFromContext(ctx)); ws != "" {
		base = tool.WithTaskWorkspace(base, ws)
		if text := strings.TrimSpace(tool.TaskContextFromContext(ctx)); text != "" {
			base = tool.WithTaskContext(base, text)
		}
		if boundary, ok := tool.BatchBoundaryFromContext(ctx); ok {
			base = tool.WithBatchBoundary(base, boundary)
		}
	}
	if override, ok := SubagentModelOverrideFromContext(ctx); ok {
		base = WithSubagentModelOverride(base, override)
	}
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		base = WithSessionModelSelection(base, sel)
	}
	return base
}

func spawnAsyncSubagent(ctx context.Context, fac Factory, taskID, title, task, subagentType, worktree string) (agent.HistoryEntry, error) {
	d := subagentDispatch{
		taskID:   taskID,
		title:    title,
		task:     task,
		subtype:  subagentType,
		worktree: worktree,
		resolve:  SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType()).ResolvePublic,
	}
	// The execution outlives the call that starts it, so it runs on the
	// background context built here rather than on the dispatching one: this is
	// the single place a fire-and-forget dispatch decides what crosses that
	// boundary, and every entry point that starts one comes through it.
	prep, handle, err := startSubagent(asyncSubagentContext(ctx), fac, d)
	if err != nil {
		return agent.HistoryEntry{}, err
	}
	go func() {
		defer prep.cancel()
		defer prep.detach()
		finished := false
		defer func() {
			if recovered := recover(); recovered != nil {
				telemetry.Log(fac.Home, "run.spawnAsyncSubagent", recovered)
				if !finished {
					finishSubagent(fac, d, prep, handle, "", fmt.Errorf("subagent panic: %v", recovered))
				}
			}
		}()
		// The caller has already returned, so the run builds from prep.ctx —
		// the context that outlives this call — never from the dispatching one.
		hostCtx := subagentExecContext(prep)
		approve := tool.SubagentApprovalHookFromContext(hostCtx, factoryToolsState(fac))
		label := "subagent " + strings.TrimSpace(prep.entry.AgentType)
		outText, runErr := runSubagentExecution(hostCtx, fac, prep.entry, "", func(execCtx context.Context) (string, error) {
			return runAcrossApprovals(execCtx, approve, prep.superviseRunID, label,
				func(attemptCtx context.Context, superviseRunID string) (string, error) {
					if prep.agentKind == "fork" {
						result, forkErr := runForkSubagent(attemptCtx, fac, prep)
						return result.Output, forkErr
					}
					return executeSubagent(
						attemptCtx, fac, prep.entry, prep.task, nil, superviseRunID, prep.parentRunID,
						prep.sessionID, prep.workerSessionID, prep.subagentType,
					)
				})
		})
		finished = true
		finishSubagent(fac, d, prep, handle, outText, runErr)
	}()
	return prep.entry, nil
}

func syncGeneralSubagentRunState(fac Factory, ctx context.Context, entry agent.HistoryEntry) {
	if fac.Owner == nil || fac.Owner.RunRT == nil || strings.TrimSpace(entry.RunID) == "" {
		return
	}
	status := state.RunStatusFailed
	switch entry.Status {
	case agent.StatusOK:
		status = state.RunStatusDone
	case agent.StatusCancelled:
		status = state.RunStatusCancelled
	}
	// A terminal child cannot leave an approval behind. This matters when the
	// approval budget is exhausted (or a panic/error occurs after a gate): the
	// last supervised attempt returned RequiresAction and deliberately retained
	// its wait, but the outer child lifecycle has now decided not to continue.
	bg := context.Background()
	if wait, _ := fac.Owner.RunRT.GetWaitForRun(bg, entry.RunID); wait != nil {
		var resolvedAction *state.Action
		if fac.Owner.Actions != nil && strings.TrimSpace(wait.ActionID) != "" {
			resolvedAction, _ = fac.Owner.Actions.Cancel(bg, wait.ActionID, "subagent ended before the approval could continue")
			if resolvedAction == nil {
				resolvedAction, _ = fac.Owner.Actions.Get(bg, wait.ActionID)
			}
		}
		if resolvedAction != nil && resolvedAction.Status != state.ActionPending {
			publishEventWithID(bg, fac.Owner.Events,
				"approval-resolved:"+resolvedAction.ID+":"+string(resolvedAction.Status), entry.RunID, entry.SessionID,
				event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
					ActionID: resolvedAction.ID, ActionKind: resolvedAction.Kind, Decision: string(resolvedAction.Status),
					Reason: resolvedAction.Error, AgentID: subagentRosterKey(entry), SubagentType: entry.AgentType,
				})
		}
		if clearErr := fac.Owner.RunRT.ClearWait(bg, entry.RunID); clearErr != nil {
			slog.ErrorContext(ctx, "clear subagent run wait", "run_id", entry.RunID, "err", clearErr)
		}
	}
	if statusErr := fac.Owner.RunRT.SetStatus(bg, entry.RunID, status); statusErr != nil {
		slog.ErrorContext(ctx, "set subagent run status", "run_id", entry.RunID, "status", string(status), "err", statusErr)
	}
}

// notifySubagentSpawnedDirect publishes a subagent execution starting. origin
// is who started it — "user" for a message the user sent the subagent, empty
// for a dispatch the agent made.
func notifySubagentSpawnedDirect(fac Factory, entry agent.HistoryEntry, origin string) {
	if fac.Owner == nil {
		return
	}
	provider, model, effort := AgentModel(fac.Owner, entry.SessionID, &entry)
	publishEventWithID(context.Background(), fac.Owner.Events, subagentLifecycleEventID(entry, "spawned"), entry.RunID, entry.SessionID, event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
		AgentID: subagentRosterKey(entry), AgentType: strings.TrimSpace(entry.AgentType),
		TaskID: strings.TrimSpace(entry.TaskID), Title: strings.TrimSpace(entry.Title), Task: strings.TrimSpace(entry.Task),
		WorkerSessionID: entry.WorkerSessionID, ParentRunID: entry.ParentRunID,
		ParentToolCallID: entry.ParentToolCallID, TaskIndex: entry.TaskIndex, ExecutionID: entry.ExecutionID,
		ModelProvider: provider, Model: model, ModelName: llm.ListingDisplayName(provider, model),
		// The row this execution's model is, read beside the pair the way the
		// subagent footer reads it: a custom row is named by its data provider.
		CatalogProvider: fac.Owner.catalogProviderForRow(AgentModelRow(fac.Owner, entry.SessionID, &entry)),
		ReasoningEffort: effort,
		Origin:          origin,
	})
}

// subagentFirstTokenWaitMs is the first-token wait one execution's ended
// payload carries, read from its channel's window. 0 when the execution
// produced no model output or its channel is unknown here.
func subagentFirstTokenWaitMs(entry agent.HistoryEntry) int64 {
	workerSessionID := strings.TrimSpace(entry.WorkerSessionID)
	if workerSessionID == "" {
		return 0
	}
	subagentChannelsMu.Lock()
	ch := subagentChannels[workerSessionID]
	subagentChannelsMu.Unlock()
	if ch == nil {
		return 0
	}
	return ch.firstTokenWaitOf(strings.TrimSpace(entry.ExecutionID)).Milliseconds()
}

func notifySubagentEndedDirect(fac Factory, entry agent.HistoryEntry) {
	if fac.Owner == nil {
		return
	}
	publishEventWithID(context.Background(), fac.Owner.Events, subagentLifecycleEventID(entry, "ended"), entry.RunID, entry.SessionID, event.RunEventSubagentEnded, event.SubagentEndedPayload{
		AgentID: subagentRosterKey(entry), AgentType: strings.TrimSpace(entry.AgentType),
		TaskID: strings.TrimSpace(entry.TaskID), Status: string(entry.Status), Error: strings.TrimSpace(entry.Error), Output: entry.Output,
		WorkerSessionID: entry.WorkerSessionID, ParentRunID: entry.ParentRunID,
		ParentToolCallID: entry.ParentToolCallID, TaskIndex: entry.TaskIndex, ExecutionID: entry.ExecutionID,
		FinishedAtMs: time.Now().UnixMilli(),
		FirstTokenMs: subagentFirstTokenWaitMs(entry),
	})
}

func publishEvent(ctx context.Context, sink event.Sink, runID, sessionID, typ string, payload any) {
	publishEventWithID(ctx, sink, "", runID, sessionID, typ, payload)
}

func publishEventWithID(ctx context.Context, sink event.Sink, eventID, runID, sessionID, typ string, payload any) {
	if sink == nil {
		return
	}
	_ = sink.Publish(ctx, event.NewRunEvent(strings.TrimSpace(eventID), strings.TrimSpace(runID), strings.TrimSpace(sessionID), typ, payload, time.Now()))
}

func subagentLifecycleEventID(entry agent.HistoryEntry, phase string) string {
	executionID := strings.TrimSpace(entry.ExecutionID)
	if executionID == "" {
		executionID = strings.TrimSpace(entry.TaskID)
	}
	return "subagent-lifecycle:" + strings.TrimSpace(entry.RunID) + ":" + executionID + ":" + strings.TrimSpace(phase)
}

// subagentRosterKey is the identity every surface files this subagent under —
// its roster row, its own transcript, and the HookAgentID its nested tool calls
// are tagged with. The rule itself lives in pkg/agent because a persisted step
// replayed after a reload has to resolve to the very same key.
func subagentRosterKey(entry agent.HistoryEntry) string {
	return agent.RosterKey(entry.TaskID, entry.AgentType)
}

// subagentRecordContext rebuilds the context a subagent's own calls run
// under from its record: its kind, type, definition source, roster key and
// model override, its worker session, and the conversation it belongs to.
// Everything that shapes the prefix of the subagent's requests is here, so a
// compaction or a continuation built from it reuses that prefix.
// subagentRecordPin rebuilds the model pin a record carries. A run pinned to
// a live row (ModelLive — the model argument named it) rereads that row: the
// continuation is a new execution, and the row may have been edited or
// withdrawn since the first one started, so the round runs on the row's
// current key and endpoint. A row that no longer resolves is an error — a
// continuation must fail loudly rather than quietly run on another model.
func subagentRecordPin(ctx context.Context, fac Factory, record agent.HistoryEntry) (SubagentModelOverride, error) {
	pin := SubagentModelOverride{}
	if strings.TrimSpace(record.Model) == "" {
		return pin, nil
	}
	modelID := strings.TrimSpace(record.ModelID)
	if modelID == "" {
		modelID = ModelIDForAgentModel(fac.appConfig(), fac.AgentName, record.ModelProvider, record.Model)
	}
	pin = SubagentModelOverride{
		ModelID:  modelID,
		Provider: record.ModelProvider, Model: record.Model, Effort: record.ReasoningEffort,
	}
	if !record.ModelLive || modelID == "" {
		return pin, nil
	}
	// The dispatch's current-row authorization persists for this record's
	// life: assert it for the re-read only, by naming the pinned row as the
	// selection this check sees. The continuation's request context is built
	// from ctx, never from rereadCtx, so nothing else reads this assertion.
	// Credentials are still checked — the waiver is the switch alone.
	rereadCtx := ctx
	if record.ModelAuthorizedAsCurrent {
		rereadCtx = WithSessionModelSelection(ctx, PrimaryModelState{ModelID: modelID})
	}
	reread, err := usableModelByID(rereadCtx, fac, modelID)
	if err != nil {
		return SubagentModelOverride{}, err
	}
	entry, caps := reread.Entry, reread.Caps
	// The dispatched level is part of the model this run was pinned to: a
	// continuation keeps it, exactly as the configured-type path freezes it.
	// Only a record that never named one falls back to the row's default.
	effort := strings.TrimSpace(record.ReasoningEffort)
	if effort == "" {
		effort = appcfg.ReasoningEffort(entry.Params)
	}
	return SubagentModelOverride{
		ModelID:  strings.TrimSpace(entry.ID),
		Provider: strings.TrimSpace(entry.Provider),
		Model:    strings.TrimSpace(entry.Model),
		Effort:   effort,
		Entry:    &entry,
		Version:  reread.Row.UpdatedAt,
		Caps:     caps,
	}, nil
}

func subagentRecordContext(ctx context.Context, fac Factory, record agent.HistoryEntry, pin SubagentModelOverride) context.Context {
	// Like every other parent-turn-only value here: the skill the dispatching
	// turn selected is not part of this subagent's record, so a continuation
	// built from the record must not carry it.
	//
	// Rebuilding a child's context must not turn it back into the primary
	// agent: the request tool filter keys on this marker before the model sees
	// any tools, so a continuation that lost it would offer the whole
	// subagent_* family again.
	hostCtx := tool.WithSubagentRun(withoutExplicitSkills(ctx), true)
	if strings.TrimSpace(record.AgentKind) == "fork" {
		hostCtx = tool.WithForkChild(hostCtx, true)
	} else if strings.TrimSpace(record.AgentKind) == "typed" {
		hostCtx = tool.WithSubagentType(hostCtx, strings.TrimSpace(record.AgentType))
		hostCtx = tool.WithSubagentDefinitionSource(hostCtx, strings.TrimSpace(record.DefSource))
	}
	// A dispatch-time model choice is a property of the record now: the
	// continuation runs on the same model the user picked for it, not on the
	// conversation's default. The record names the row the dispatch chose; only
	// a record written before ids existed carries the pair alone, and that pair
	// is resolved the way it always was. The caller resolves the pin once and
	// propagates any error; this function neither rereads the row nor swallows
	// a failure to resolve it.
	hostCtx = WithSubagentModelOverride(hostCtx, pin)
	if strings.TrimSpace(record.AgentKind) == "typed" {
		// The policy a custom subagent ran under on its first execution, for the
		// same reason: it is configuration, and the record's execution has to
		// answer to it again.
		if policy, ok := SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType()).ToolPolicy(record.AgentType); ok {
			hostCtx = tool.WithSubagentToolPolicy(hostCtx, policy)
		}
	}
	hostCtx = tool.WithHookAgentID(hostCtx, subagentRosterKey(record))
	// The permission layer scopes to the conversation, the model context to
	// the worker session — the same split a first dispatch prepares.
	if sid := strings.TrimSpace(record.SessionID); sid != "" {
		hostCtx = tool.WithConversationSessionID(hostCtx, sid)
	}
	if ws := strings.TrimSpace(record.WorkerSessionID); ws != "" {
		hostCtx = llm.WithAgentSessionID(hostCtx, ws)
	}
	// The same roots a first dispatch threads through its context: the
	// typed-prompt middleware states the file access scope with them and the
	// permission layer detects the subagent boundary with them.
	if pr := fac.projectRoot(); pr != "" {
		hostCtx = tool.WithProjectRoot(hostCtx, pr)
	}
	// A subagent dispatched into a worktree continues there: the record's tree
	// is its working directory and its write boundary, exactly as on its first
	// execution. A tree that no longer exists is refused by
	// subagentWorktreeMissing before anything runs — never silently swapped
	// for the conversation's directory.
	if dir := strings.TrimSpace(record.Worktree); dir != "" {
		hostCtx = tool.WithIsolatedWorktree(hostCtx, dir)
	}
	// A continued subagent keeps running where its execution runs: the task
	// workspace and task context its dispatch carried are restored here, so a
	// later attempt edits the same files under the same rules.
	if ws := tool.TaskWorkspaceFromContext(ctx); ws != "" {
		hostCtx = tool.WithTaskWorkspace(hostCtx, ws)
		hostCtx = tool.WithTaskContext(hostCtx, tool.TaskContextFromContext(ctx))
		if boundary, ok := tool.BatchBoundaryFromContext(ctx); ok {
			hostCtx = tool.WithBatchBoundary(hostCtx, boundary)
		}
	}
	if wsRoot := strings.TrimSpace(fac.ActiveWorkspaceRoot()); wsRoot != "" {
		hostCtx = tool.WithWorkspaceRoot(hostCtx, wsRoot)
	}
	// The cache key the dispatch carried, else the conversation id: the same
	// rule prepareSubagentExecutionResolved resolves it with.
	cacheKey := strings.TrimSpace(llm.PromptCacheKeyFromContext(ctx))
	if cacheKey == "" {
		cacheKey = strings.TrimSpace(record.SessionID)
	}
	hostCtx = llm.WithPromptCacheKey(hostCtx, cacheKey)
	// The query source the subagent's own calls run under, so a model
	// resolution from this context reads the same routing they read: the
	// dispatching turn's main-thread source would make the typed wrapper's
	// dispatch look like a main thread's.
	source := strings.TrimSpace(record.QuerySource)
	if source == "" {
		source = subagentQuerySource(record.AgentKind, record.AgentType, record.DefSource)
	}
	if source != "" {
		hostCtx = WithQuerySource(hostCtx, source)
	}
	return hostCtx
}

// subagentWorktreeMissing refuses a continuation whose recorded worktree is
// gone: its edits belong in that tree, and running it in the conversation's
// directory would put them where the record — and the reviewer reading it —
// does not look. A dispatch never deletes a worktree, so a missing one was
// removed by hand.
func subagentWorktreeMissing(record agent.HistoryEntry) error {
	dir := strings.TrimSpace(record.Worktree)
	if dir == "" {
		return nil
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return nil
	}
	return fmt.Errorf("subagent %s ran in worktree %s, which no longer exists", subagentRosterKey(record), dir)
}

// ErrSubagentRunning refuses a second execution of a subagent while one is
// still appending to its history: the continuation would then land behind that
// work rather than resume the stopped execution.
var ErrSubagentRunning = errors.New("subagent is running")

// ErrSubagentNotFound refuses an operation on an agent key this conversation
// does not name. Its tenancy is the lookup's: another conversation's subagent
// is not found here.
var ErrSubagentNotFound = errors.New("subagent not found")

// ErrSubagentNotRunning refuses a message to a subagent that is not running.
// An idle subagent takes no messages: the agent that dispatched it decides what
// it does next (owner, 2026-10-26).
var ErrSubagentNotRunning = errors.New("subagent is not running")

// ErrBatchTakesNoInput refuses every message into a batch task's conversation,
// including one addressed to a subagent view of it: a batch task runs
// unattended and nobody joins it, whatever door the message comes through.
var ErrBatchTakesNoInput = errors.New("batch tasks take no input")

// subagentChannelForConversation resolves an agent key to its channel in this
// conversation, or ErrSubagentNotFound. The lookup filters by conversation, so
// another conversation's subagent — and another tenant's — is not found.
func subagentChannelForConversation(r *Runner, conversationSessionID, agentKey string) (*subagentChannel, agent.HistoryEntry, error) {
	if r == nil {
		return nil, agent.HistoryEntry{}, ErrSubagentNotFound
	}
	fac := r.subagentFactory()
	record, ok, err := agent.GetMerged(fac.subagentScopeRoot(), agent.Query{SessionID: conversationSessionID, TaskID: agentKey})
	if err != nil {
		return nil, agent.HistoryEntry{}, err
	}
	if !ok {
		return nil, agent.HistoryEntry{}, ErrSubagentNotFound
	}
	return subagentChannelFor(fac, record), record, nil
}

// liveSubagentChannel returns the channel this process already holds for one
// subagent of a conversation, or nil when it holds none. It never reads the
// subagent ledger, and that is its point: a subagent's view asks what is
// queued on every repaint of its composer — once per input event — and the
// ledger lookup re-reads and re-decodes the whole workspace-wide history file
// each time, a cost that grows with every subagent ever run and, under a fast
// wheel scroll, held the view's input back for seconds.
//
// A subagent with no channel here has nothing queued and no execution running
// in this process: its queue and its executions exist only through a channel,
// which SendToSubagent and runSubagentExecution create first. So callers read
// nil as the empty answer. The key is the conversation and task id the ledger
// lookup filtered on, so another conversation's subagent is not found.
func liveSubagentChannel(r *Runner, conversationSessionID, agentKey string) *subagentChannel {
	if r == nil {
		return nil
	}
	key := subagentTaskKey{
		conversationSessionID: strings.TrimSpace(conversationSessionID),
		taskID:                strings.TrimSpace(agentKey),
	}
	if key.conversationSessionID == "" || key.taskID == "" {
		return nil
	}
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	return subagentChannelsByTask[key]
}

// SubagentDelivery says where a message the user sent a subagent went.
type SubagentDelivery string

const (
	// SubagentDeliverySteered: it is running; the message reaches it at its
	// next tool boundary.
	SubagentDeliverySteered SubagentDelivery = "steered"
	// SubagentDeliveryQueued: it is running and the message waits in the queue
	// for the attempt that will take it. No runtime is attached between two
	// attempts of an execution, so a message sent then is kept here and the
	// execution's end hands it back if no attempt took it.
	SubagentDeliveryQueued SubagentDelivery = "queued"
)

// SendToSubagent delivers a message the user sent a subagent through its
// channel: it steers the execution running now, and an idle subagent refuses it
// with ErrSubagentNotRunning — the subagent is the dispatching agent's, and
// once it has handed its result back, what it does next is that agent's
// decision, not the user's. The surface is the one the user is talking from;
// the first call installs it, and a later call replaces it so a reconnected
// surface takes over.
func SendToSubagent(ctx context.Context, r *Runner, surface SubagentSurface, conversationSessionID, agentKey string, in Input) (SubagentDelivery, error) {
	// A batch task's conversation takes no input at all, so a message to one
	// of its subagent views is refused here, below every surface: nobody is
	// watching a batch task and nobody may join it.
	if r != nil && r.ProjectType() == state.ProjectTypeBatch {
		return "", ErrBatchTakesNoInput
	}
	ch, record, err := subagentChannelForConversation(r, conversationSessionID, agentKey)
	if err != nil {
		return "", err
	}
	if err := refuseGoneCustomSubagent(r.subagentFactory(), record); err != nil {
		return "", err
	}
	ch.setSurface(surface)
	return steerRunningSubagent(ch, in)
}

// steerRunningSubagent delivers a message to a subagent that is running now:
// the execution takes it at its next tool boundary, or the queue keeps it for
// the attempt that will. An idle subagent takes no message — the agent that
// dispatched it decides what it does next — so the two callers that may speak
// to a subagent, the user's surface and the dispatching agent itself, answer
// that refusal the same way.
func steerRunningSubagent(ch *subagentChannel, in Input) (SubagentDelivery, error) {
	if ch == nil {
		return "", ErrSubagentNotRunning
	}
	ch.mu.Lock()
	running := ch.running
	ch.mu.Unlock()
	if running == nil {
		return "", ErrSubagentNotRunning
	}
	// A subagent's view only steers: an execution ends with nothing queued
	// behind it, so there is no "after" to queue a message for.
	if ch.queue.Steer(in) {
		return SubagentDeliverySteered, nil
	}
	// The message is queued; an execution the user paused is waiting for it.
	ch.signalWake()
	// No runtime is attached between two attempts of an execution: the queue
	// keeps the message, and the execution's end hands it back if no attempt
	// took it.
	return SubagentDeliveryQueued, nil
}

// SteerLiveSubagent delivers a message from another session to one of a
// conversation's subagents, through the channel this process already holds for
// it: the execution running now takes it at its next tool boundary. It is
// steerRunningSubagent with the lookup in front — no surface is involved and
// none is replaced, because the sender is another session rather than the
// person in front of that subagent's view. An execution that has ended refuses
// it with ErrSubagentNotRunning, and a key the ledger does not know answers
// ErrSubagentNotFound.
func SteerLiveSubagent(r *Runner, conversationSessionID, agentKey string, in Input) (SubagentDelivery, error) {
	ch, _, err := subagentChannelForConversation(r, conversationSessionID, agentKey)
	if err != nil {
		return "", err
	}
	return steerRunningSubagent(ch, in)
}

// TrySteerLiveSubagent delivers a message to a subagent whose execution has a
// turn attached right now, and reports whether it was taken (plan 518). It is
// the atomic form of SteerLiveSubagent for a sender that falls back to the
// conversation instead of queueing: true only when the steer reached the
// attached turn's runtime, and false — with nothing queued and no rejected
// entry left behind — when the subagent is unknown, not running, or between
// two attempts of its execution. An execution that ends after the lookup
// answers false for the same reason: the queue's own lock is where the look
// and the enqueue are settled together.
func TrySteerLiveSubagent(r *Runner, conversationSessionID, agentKey string, in Input) bool {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return false
	}
	ch.mu.Lock()
	running := ch.running != nil
	ch.mu.Unlock()
	if !running {
		return false
	}
	return ch.queue.SteerIfAttached(in)
}

// StartSubagentAutoContinue starts an execution of one subagent for its
// auto-continue prompt after a usage limit. It is the only way an execution
// begins that neither a tool call nor a message the user typed started: the
// scheduler that watched the failed execution resumes it, and no surface is
// asked. A running execution means the continuation would land behind that
// work rather than resume the stopped one, so it is refused with
// ErrSubagentRunning.
func StartSubagentAutoContinue(ctx context.Context, r *Runner, surface SubagentSurface, conversationSessionID, agentKey string, in Input) error {
	ch, record, err := subagentChannelForConversation(r, conversationSessionID, agentKey)
	if err != nil {
		return err
	}
	if err := refuseGoneCustomSubagent(r.subagentFactory(), record); err != nil {
		return err
	}
	ch.setSurface(surface)
	ch.mu.Lock()
	running := ch.running
	ch.mu.Unlock()
	if running != nil {
		return ErrSubagentRunning
	}
	fac := r.subagentFactory()
	go startSubagentContinuation(ctx, fac, ch, record, in)
	return nil
}

// SubagentInputPreview is the subagent's queued input as its view shows it.
// The view asks on every repaint of its composer, so it is answered from the
// live channel only (see liveSubagentChannel).
func SubagentInputPreview(r *Runner, conversationSessionID, agentKey string) QueuePreview {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return QueuePreview{}
	}
	return ch.queue.Preview()
}

// RecallSubagentInput pulls the newest queued message back out for editing,
// exactly as Recall does for the primary conversation's queue.
func RecallSubagentInput(r *Runner, conversationSessionID, agentKey string) (Input, bool) {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return Input{}, false
	}
	return ch.queue.Recall()
}

// InterruptSubagentToSend stops the running execution precisely to send the
// steers queued behind it — Esc's second meaning in a subagent's view. It
// returns false when no execution is running or no steer is waiting, so the
// surface can fall back to Esc's other meanings.
func InterruptSubagentToSend(r *Runner, conversationSessionID, agentKey string) bool {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return false
	}
	return ch.interruptToSend()
}

// PauseSubagent stops the subagent's running attempt and holds its execution
// open for the user's next message — Ctrl+C's first meaning in its view. The
// agent that dispatched it is not touched and keeps waiting for its answer. It
// returns false when nothing is running or the execution already waits, so the
// surface can give the key its next meaning: stop the subagent. A batch task
// takes no input, so a pause there could never be resumed and is refused.
func PauseSubagent(r *Runner, conversationSessionID, agentKey string) bool {
	if r != nil && r.ProjectType() == state.ProjectTypeBatch {
		return false
	}
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return false
	}
	return ch.pauseForUser()
}

// SubagentPaused reports whether the subagent's execution is paused, waiting
// for the user's next message.
func SubagentPaused(r *Runner, conversationSessionID, agentKey string) bool {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return false
	}
	return ch.paused()
}

// DiscardSubagentInput empties the subagent's queue and returns how many
// messages were dropped.
func DiscardSubagentInput(r *Runner, conversationSessionID, agentKey string) int {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return 0
	}
	return ch.queue.Discard()
}

// SubagentRunning reports whether this subagent has an execution in flight. It
// is the one definition of "running" for a subagent: the registry handle that
// used to answer it does not cover a user-driven execution.
func SubagentRunning(r *Runner, conversationSessionID, agentKey string) bool {
	ch := liveSubagentChannel(r, conversationSessionID, agentKey)
	if ch == nil {
		return false
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.running != nil
}

// LiveSubagent is one subagent of a conversation with an execution in flight,
// as a listing shows it (plan 195 §3.3): the roster key a surface names it by,
// the title its task carries, when this execution started, and the worker
// session it runs in — the identity that goes beside the key when the agent is
// addressed from outside this conversation.
type LiveSubagent struct {
	Key             string
	Title           string
	StartedAt       time.Time
	WorkerSessionID string
	// Worktree is the git worktree this subagent runs in, empty when it runs
	// in the conversation's directory. It is the agent's own tree: a peer
	// listing reports this path, not the tree its dispatcher sits in.
	Worktree string
}

// LiveSubagents lists the subagents of one conversation whose execution is in
// flight in this process, ordered by key for a stable listing. A subagent
// running in another process is not this process's to list, and one whose
// execution ended is not live — the channel table only holds what this
// process runs.
func LiveSubagents(r *Runner, conversationSessionID string) []LiveSubagent {
	conv := strings.TrimSpace(conversationSessionID)
	if r == nil || conv == "" {
		return nil
	}
	subagentChannelsMu.Lock()
	defer subagentChannelsMu.Unlock()
	var out []LiveSubagent
	for key, ch := range subagentChannelsByTask {
		if key.conversationSessionID != conv {
			continue
		}
		ch.mu.Lock()
		ex := ch.running
		workerSessionID := ch.workerSessionID
		ch.mu.Unlock()
		if ex == nil {
			continue
		}
		out = append(out, LiveSubagent{
			Key: ch.agentKey, Title: ch.title, StartedAt: ex.started,
			WorkerSessionID: workerSessionID, Worktree: ch.worktree,
		})
	}
	// Insertion sort keeps the listing stable without a new import — the
	// channel table is a map, and an unordered listing would re-order the
	// record that lists it on every read.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1].Key > out[j].Key; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// startSubagentContinuation runs one auto-continue prompt as the subagent's
// next execution: on the surface's own context, through the channel, with the
// lifecycle of any other execution. It publishes the spawn so the roster and
// the card exist while it runs, writes its result, and publishes its end. It
// never injects anything into the primary conversation (decision D3): the
// dispatching agent reads the result back through subagent_status/wait/list.
func startSubagentContinuation(ctx context.Context, fac Factory, ch *subagentChannel, record agent.HistoryEntry, in Input) {
	own := fac.Owner
	if own == nil || own.SubagentExecutor == nil {
		return
	}
	// The surface's own hooks frame this execution, then the record rebuilds
	// the identity its requests run under. A fresh background context: the
	// continuation outlives the request that started it.
	base := context.Background()
	if sid := strings.TrimSpace(record.SessionID); sid != "" {
		base = llm.WithAgentSessionID(base, sid)
	}
	if surface := ch.surfaceFor(); surface.Frame != nil {
		base = surface.Frame(base)
	}
	// Resolve the record's pin once, with the session id on base so the hand-off
	// exception is readable. A continuation whose row no longer resolves fails
	// its own execution with the refusal text instead of quietly running on the
	// conversation's default model; the error is settled into runErr below so
	// the spawned/ended events still pair up.
	pin, pinErr := subagentRecordPin(base, fac, record)
	hostCtx := base
	if pinErr == nil {
		hostCtx = subagentRecordContext(base, fac, record, pin)
	}
	// A skill command carries its trusted explicit selection here; the
	// execution activates that skill the same way a dispatched turn does. It is
	// threaded before the model call, so the skill's activation is injected
	// ahead of the first request.
	skills := inputSkillSelections(in)
	text := strings.TrimSpace(in.Text)
	if text == "" {
		text = strings.Join(strings.Fields(llm.TextContent(in.Parts...)), " ")
	}
	executionID := uuid.NewString()
	lifecycle := record
	lifecycle.ExecutionID = executionID
	lifecycle.Status = agent.StatusRunning
	lifecycle.Error = ""
	lifecycle.Task = text
	// This execution has no dispatching tool call and one task.
	lifecycle.ParentToolCallID = ""
	lifecycle.TaskIndex = 0
	now := time.Now().Unix()
	lifecycle.StartedAt = now
	lifecycle.UpdatedAt = now
	scopeRoot := fac.subagentScopeRoot()
	if scopeRoot != "" {
		_ = agent.AppendHistory(scopeRoot, lifecycle)
	}
	// The handle cancels the execution's own context rather than the attempt
	// running now: until the execution takes the channel, and between two of
	// its attempts, there is no attempt to stop, and a stop that reached
	// nothing still answered that it had.
	runCtx, cancelRun := context.WithCancelCause(hostCtx)
	defer cancelRun(nil)
	handle := agent.RegistryFor(scopeRoot).StartWithCancelCause(lifecycle, cancelRun, errSubagentStopped)
	if own.RunRT != nil && strings.TrimSpace(record.RunID) != "" {
		if statusErr := own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning); statusErr != nil {
			slog.ErrorContext(ctx, "set subagent run status", "run_id", record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)
		}
	}
	// A recorded worktree that is gone fails this execution instead of running
	// it in the conversation's directory. It never reaches the channel, so the
	// spawn runSubagentExecution would publish is announced here — the ended
	// event below still pairs with a start.
	var outText string
	runErr := subagentWorktreeMissing(record)
	if runErr == nil && pinErr != nil {
		runErr = pinErr
	}
	if runErr == nil {
		outText, runErr = runSubagentExecution(runCtx, fac, lifecycle, "user", subagentResumeAttempt(fac, record, in, skills))
	} else {
		notifySubagentSpawnedDirect(fac, lifecycle, "user")
	}
	previous := subagentPriorOutput(fac, record, executionID)
	now = time.Now().Unix()
	// The ended event must carry the identity the spawn announced, not the
	// original record's: this execution has no dispatching tool call, so its
	// ParentToolCallID is empty and its TaskIndex is 0. Reusing the original
	// record here would name the subagent_send/run call that first dispatched
	// this subagent, and the surface's card binding would settle that (already
	// finished) call instead — leaving this execution's own card stuck running
	// in the conversation.
	final := lifecycle
	final.UpdatedAt = now
	final.FinishedAt = now
	switch {
	case runErr == nil:
		final.Status = agent.StatusOK
		final.Error = ""
	case errors.Is(runErr, context.Canceled) || errors.Is(context.Cause(runCtx), context.Canceled):
		final.Status = agent.StatusCancelled
		final.Error = "cancelled"
	default:
		final.Status = agent.StatusFailed
		final.Error = llm.ExplainError(runErr)
	}
	final.Output = mergeContinuationOutput(previous, outText)
	finishSubagentExecution(fac, handle, final)
	syncGeneralSubagentRunState(fac, hostCtx, final)
	notifySubagentEndedDirect(fac, final)
	publishSubagentContextBudget(fac, final)
}

// mergedSubagentRecord resolves an agent key to the record it names in this
// conversation — the ledger's merged view, the same lookup a /compact from
// that subagent's view resolves its target with. A nil runner has no ledger:
// the agent key names nothing there.
func mergedSubagentRecord(r *Runner, conversationSessionID, agentKey string) (agent.HistoryEntry, bool, error) {
	if r == nil {
		return agent.HistoryEntry{}, false, fmt.Errorf("subagent %s not found", agentKey)
	}
	fac := r.subagentFactory()
	record, ok, err := agent.GetMerged(fac.subagentScopeRoot(), agent.Query{SessionID: conversationSessionID, TaskID: agentKey})
	if err != nil {
		return agent.HistoryEntry{}, false, err
	}
	if !ok {
		return agent.HistoryEntry{}, false, fmt.Errorf("subagent %s not found", agentKey)
	}
	return record, true, nil
}

// SubagentContextBudget is the gauge a subagent's view opens with: the
// subagent's own context, measured from its worker session, budgeted on the
// model that subagent runs on. A worker session that has recorded no usage
// yet reads as a fresh context — the whole window, the same read the primary
// footer gives a new conversation.
func SubagentContextBudget(ctx context.Context, r *Runner, conversationSessionID, agentKey string) (event.TokenBudgetUpdatedPayload, bool) {
	record, ok, err := mergedSubagentRecord(r, conversationSessionID, agentKey)
	if err != nil || !ok {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	var store *state.SessionStore
	if r != nil && r.Deps != nil {
		store = r.Deps.SessionStore
	}
	provider, model, _ := AgentModel(r, conversationSessionID, &record)
	usage, _ := ContextOccupancy(ctx, store, record.WorkerSessionID, llm.EstimatorFor(provider, model))
	return ContextBudget(r, conversationSessionID, &record, usage)
}

// SubagentContextGauge is what /context reports about a subagent's context
// when it is run from that subagent's view: the worker session the report
// reads, the model the gauge is sized by, the measured occupancy, and the
// budget the gauge divides by — the inputs the shared report builder and the
// primary session's HandleContextSlash are fed with.
func SubagentContextGauge(ctx context.Context, r *Runner, conversationSessionID, agentKey string) (workerSessionID, modelID, provider, model string, used int, budget state.TokenBudgetOptions, err error) {
	record, ok, err := mergedSubagentRecord(r, conversationSessionID, agentKey)
	if err != nil {
		return "", "", "", "", 0, state.TokenBudgetOptions{}, err
	}
	if !ok {
		return "", "", "", "", 0, state.TokenBudgetOptions{}, fmt.Errorf("subagent %s not found", agentKey)
	}
	provider, model, _ = AgentModel(r, conversationSessionID, &record)
	modelID = AgentModelRow(r, conversationSessionID, &record)
	var store *state.SessionStore
	if r != nil && r.Deps != nil {
		store = r.Deps.SessionStore
		budget = CompactBudgetOptions(r.Config())
	}
	used, _ = ContextOccupancy(ctx, store, record.WorkerSessionID, llm.EstimatorFor(provider, model))
	return record.WorkerSessionID, modelID, provider, model, used, budget, nil
}

// publishSubagentContextBudget pushes the gauge of a subagent's own context
// once an execution of it has finished appending to its worker session — the
// subagent's counterpart of the turn-end PublishContextBudget the primary
// session's footer gets. The event carries the roster key and the child's run
// id, so it lands in the subagent's view and nowhere else.
func publishSubagentContextBudget(fac Factory, record agent.HistoryEntry) {
	own := fac.Owner
	if own == nil || own.SessionStore == nil {
		return
	}
	// The turn-end refresh reports a measured context; a worker session with
	// nothing recorded yet has nothing to say that its view's opening gauge
	// has not already said.
	provider, model, _ := AgentModel(own, record.SessionID, &record)
	usage, ok := ContextOccupancy(context.Background(), own.SessionStore, record.WorkerSessionID, llm.EstimatorFor(provider, model))
	if !ok || usage <= 0 {
		return
	}
	payload, ok := ContextBudget(own, record.SessionID, &record, usage)
	if !ok {
		return
	}
	publishEvent(context.Background(), own.Events, record.RunID, record.SessionID, event.CompactEventBudgetUpdated, payload)
}

// refuseGoneCustomSubagent answers a message addressed to a custom subagent
// whose definition this primary agent no longer has. A custom subagent is the
// agent's configuration, so its record can outlive its type; with the entry
// gone nothing can rebuild the tool policy the run was held to, and a run
// without one must not start. A type that is merely disabled still has a
// definition and is not refused here — switching it off keeps the model from
// dispatching it, not the user from talking to it.
func refuseGoneCustomSubagent(fac Factory, record agent.HistoryEntry) error {
	if strings.TrimSpace(record.DefSource) != SubagentSourceCustom {
		return nil
	}
	if SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType()).configures(record.AgentType) {
		return nil
	}
	return fmt.Errorf("subagent type %q no longer exists for this agent", strings.TrimSpace(record.AgentType))
}

// applySubagentContinueModel re-pins a continuation's record to the model and
// thinking level the caller named (plan 336). A named model is resolved exactly
// as a dispatch resolves it (subagentModelOverrideForRef): authorization,
// protocol and membership checks, the normalized level, the current-row
// authorization flag. A level alone is judged against the record's own row when
// that row resolves, and applied unjudged when it does not — the same "a model
// this process knows no levels for is not judged" rule a dispatch follows
// (owner 2026-11-20: first-call success over harness gatekeeping). A record
// that names no model takes the model its run would use, at the given level.
// Empty model and level leave the record untouched: a continuation keeps what
// it runs on.
func applySubagentContinueModel(ctx context.Context, fac Factory, record agent.HistoryEntry, in *SubagentContinueInput) (agent.HistoryEntry, error) {
	if in == nil {
		return record, nil
	}
	model := strings.TrimSpace(in.Model)
	effort := strings.ToLower(strings.TrimSpace(in.ReasoningEffort))
	if model == "" && effort == "" {
		return record, nil
	}
	if model != "" {
		pin, err := subagentModelOverrideForRef(ctx, fac, model, effort)
		if err != nil {
			return agent.HistoryEntry{}, err
		}
		record.ModelProvider = pin.Provider
		record.Model = pin.Model
		record.ModelID = pin.ModelID
		record.ReasoningEffort = pin.Effort
		record.ModelLive = pin.Entry != nil
		record.ModelAuthorizedAsCurrent = pin.AuthorizedAsCurrent
		return record, nil
	}
	// A level alone: judge it against the record's own row when that row
	// resolves. A record that names no model at all takes the model its run
	// would use — the type's configured one, else the conversation's — pinned
	// onto the record so the level has a client to ride, and applied as given
	// (owner 2026-11-20: first-call success over harness gatekeeping).
	modelID := strings.TrimSpace(record.ModelID)
	if modelID == "" {
		modelID = ModelIDForAgentModel(fac.appConfig(), fac.AgentName, record.ModelProvider, record.Model)
	}
	if modelID == "" && strings.TrimSpace(record.Model) == "" {
		// The model an unpinned continuation runs on: the type's configured
		// one, else the conversation's — the turn's own selection first, the
		// same source the unpinned run's client chain reads. The row id comes
		// from the same source as the pair.
		provider, model := "", ""
		if ownID, p, m, _, ok := SubagentOwnModel(fac.Owner, record.AgentType); ok {
			modelID, provider, model = ownID, p, m
		} else if sel := currentSessionModelSelection(ctx, fac); strings.TrimSpace(sel.Model) != "" {
			modelID, provider, model = strings.TrimSpace(sel.ModelID), sel.Provider, sel.Model
		}
		if strings.TrimSpace(model) == "" {
			return record, nil
		}
		if modelID == "" {
			modelID = ModelIDForAgentModel(fac.appConfig(), fac.AgentName, provider, model)
		}
		record.ModelProvider = strings.TrimSpace(provider)
		record.Model = strings.TrimSpace(model)
		record.ModelID = modelID
		record.ReasoningEffort = effort
		return record, nil
	}
	if modelID != "" {
		// The dispatch's current-row authorization persists for this record's
		// life (plan 334): assert it for this read only, exactly as
		// subagentRecordPin does, so nothing else sees the assertion.
		readCtx := ctx
		if record.ModelAuthorizedAsCurrent {
			readCtx = WithSessionModelSelection(ctx, PrimaryModelState{ModelID: modelID})
		}
		if usable, err := usableModelByID(readCtx, fac, modelID); err == nil {
			if err := dispatchEffortRefused(usable.Entry, usable, effort); err != nil {
				return agent.HistoryEntry{}, err
			}
		}
	}
	record.ReasoningEffort = effort
	return record, nil
}

func continueSubagentExecution(ctx context.Context, fac Factory, in *SubagentContinueInput) (agent.HistoryEntry, error) {
	record, msg, err := validateSubagentContinue(ctx, fac, in)
	if err != nil {
		return agent.HistoryEntry{}, err
	}
	// The tool path passes no parts (its message is text alone) and no
	// approval hook: continueSubagentRecord takes the hook from the same
	// context it always did, derived from the record.
	final, _, err := continueSubagentRecord(ctx, fac, record, msg, nil, nil)
	return final, err
}

// validateSubagentContinue runs every refusal a subagent_continue call can
// answer before any execution starts, shared by the blocking and the
// background forms so both refuse the same inputs with the same error text.
func validateSubagentContinue(ctx context.Context, fac Factory, in *SubagentContinueInput) (agent.HistoryEntry, string, error) {
	msg := ""
	if in != nil {
		msg = strings.TrimSpace(in.Message)
	}
	if msg == "" {
		return agent.HistoryEntry{}, "", fmt.Errorf("message required")
	}
	lookup := &SubagentLookupInput{}
	if in != nil {
		lookup.TaskID = strings.TrimSpace(in.TaskID)
		lookup.RunID = strings.TrimSpace(in.RunID)
	}
	record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, lookup)
	if err != nil {
		return agent.HistoryEntry{}, "", err
	}
	if !ok {
		return agent.HistoryEntry{}, "", fmt.Errorf("subagent not found")
	}
	if strings.TrimSpace(record.DefSource) == SubagentSourceCustom {
		if err := refuseGoneCustomSubagent(fac, record); err != nil {
			return agent.HistoryEntry{}, "", err
		}
		if _, rerr := SubagentCatalogFor(fac.appConfig(), fac.AgentName).ForProjectType(fac.projectType()).ResolvePublic(record.AgentType); rerr != nil {
			return agent.HistoryEntry{}, "", rerr // disabled: the catalog's own reason
		}
	}
	// A deleted worktree is refused here, by name: the continuation belongs in
	// the tree the record names, and running it in the conversation's directory
	// would leave its edits where nobody looks for them.
	if err := subagentWorktreeMissing(record); err != nil {
		return agent.HistoryEntry{}, "", err
	}
	// A continuation may re-pin the model and level it runs on (plan 336): the
	// dispatcher's choice for this round, judged the way a fresh dispatch
	// judges it. The record copy carries the choice into continueSubagentRecord,
	// which pins from it and persists it on finish (finishSubagentExecution).
	record, err = applySubagentContinueModel(ctx, fac, record, in)
	if err != nil {
		return agent.HistoryEntry{}, "", err
	}
	return record, msg, nil
}

// subagentPriorOutput returns the report the subagent's ledger holds when this
// execution finishes. The record a continuation was dispatched with is only a
// snapshot: when it waited behind an execution that was still running then —
// subagent_continue on a background subagent — its Output is what that
// execution had written when the call was made, which is usually nothing.
// Reading the merged record now keeps that report in this round's result
// instead of losing it to a stale snapshot. The current execution has not been
// appended yet, so the merged record is the latest other one; the id check
// guards a re-read that races the append.
func subagentPriorOutput(fac Factory, record agent.HistoryEntry, executionID string) string {
	taskID := strings.TrimSpace(record.TaskID)
	root := fac.subagentScopeRoot()
	if root == "" || taskID == "" {
		return record.Output
	}
	latest, ok, err := agent.GetMerged(root, agent.Query{SessionID: strings.TrimSpace(record.SessionID), TaskID: taskID})
	if err != nil || !ok {
		return record.Output
	}
	if strings.TrimSpace(latest.ExecutionID) == strings.TrimSpace(executionID) {
		return record.Output
	}
	if out := strings.TrimSpace(latest.Output); out != "" {
		return out
	}
	return record.Output
}

// continueSubagentRecord runs one more round of an existing subagent's
// conversation: the follow-up lands in its worker session as a user message,
// the model, roster key and sessions come from the record, and a fresh
// execution id carries the round. It is the one continuation core every
// continuation caller shares — the subagent_continue tool (via
// continueSubagentExecution) and a plan review asked to look again (via
// Runner.ContinuePlanReviewSubagent) — so both run on the same treatment of
// the worker session, the registry handle and the end notifications.
//
// parts, when given, is the follow-up message's own parts (a review
// continuation carries the revised plan's images the way the first round
// carried the request's); the tool path passes nil. approve, when nil, is
// taken from the record's own context exactly as the tool path always did.
// The returned outText is this round's reply alone; final.Output merges it
// with everything before.
// subagentContinuation is one validated follow-up round, prepared on the
// caller's context before any background goroutine starts so preflight
// failures (unknown subagent, deleted worktree, unresolvable model pin) reach
// the model directly instead of failing silently inside a background run.
type subagentContinuation struct {
	record             agent.HistoryEntry
	lifecycle          agent.HistoryEntry
	msg                string
	input              string
	pin                SubagentModelOverride
	parts              []llm.ContentPart
	legacyConversation bool
	started            time.Time
}

func prepareSubagentContinuation(ctx context.Context, fac Factory, record agent.HistoryEntry, msg string, parts []llm.ContentPart) (subagentContinuation, error) {
	// The subagent's conversation lives in its worker session now. When the
	// session holds history — every subagent this runtime births — the
	// follow-up goes to that conversation as the message verbatim, and the
	// request the continuation sends is the previous execution's request
	// plus one user message. The stitched prompt below remains only for a
	// record born before persistence, or whose worker session an external
	// cause emptied: that prompt becomes the session's first user message,
	// and the subagent is on the new footing from then on. It is the
	// treatment of existing data, not a fallback on the live path.
	input := msg
	legacyConversation := false
	own := fac.Owner
	if own == nil || own.SessionStore == nil {
		input = buildSubagentContinuePrompt(record, msg)
		legacyConversation = true
	} else {
		entries, lerr := own.SessionStore.ListTranscriptMessages(ctx, record.WorkerSessionID, 1)
		if lerr != nil {
			return subagentContinuation{}, lerr
		}
		if len(entries) == 0 {
			input = buildSubagentContinuePrompt(record, msg)
			legacyConversation = true
			// A record born before persistence has no worker session row,
			// and the stitched prompt needs the row to land in. EnsureAt is
			// an upsert, so an already-born session is only touched.
			if err := ensureSubagentSession(ctx, fac, record); err != nil {
				return subagentContinuation{}, fmt.Errorf("persist subagent session: %w", err)
			}
		}
	}
	// Everything that shapes the subagent's own requests — its kind flags,
	// its model, its roster key, its two session ids, the roots, the cache
	// key and the query source its model resolution routes on — comes from
	// the record, once. A run pinned to a live row rereads it first: the row
	// that no longer resolves fails the continuation with the same refusal a
	// dispatch gets, rather than quietly running on another model.
	pin, perr := subagentRecordPin(ctx, fac, record)
	if perr != nil {
		return subagentContinuation{}, perr
	}
	executionID := uuid.NewString()
	lifecycle := record
	lifecycle.ExecutionID = executionID
	// ParentToolCallID and TaskIndex together say "which call's which task";
	// the continue call is a dispatch of its own with a single task, so both
	// speak of it, never of the original dispatch the record came from.
	lifecycle.ParentToolCallID = strings.TrimSpace(tool.ToolUseIDFromContext(ctx))
	lifecycle.TaskIndex = 0
	lifecycle.Task = msg
	lifecycle.Status = agent.StatusRunning
	lifecycle.Error = ""
	lifecycle.UpdatedAt = time.Now().Unix()
	return subagentContinuation{
		record: record, lifecycle: lifecycle, msg: msg, input: input, pin: pin,
		parts: parts, legacyConversation: legacyConversation, started: time.Now(),
	}, nil
}

type subagentContinuationRun struct {
	fac       Factory
	hostCtx   context.Context
	runCtx    context.Context
	cancelRun context.CancelCauseFunc
	handle    *agent.Handle
	prep      subagentContinuation
	approve   tool.SubagentApprovalHook
}

func openSubagentContinuationRun(ctx context.Context, fac Factory, prep subagentContinuation, approve tool.SubagentApprovalHook) *subagentContinuationRun {
	// The subagent's own input runtime is attached by runSubagentExecution; the
	// dispatching agent's is not inherited.
	hostCtx := subagentRecordContext(ctx, fac, prep.record, prep.pin)
	// The continuation is in the live registry like every other execution:
	// its handle is what the roster's stop, subagent_close and cancel-all
	// reach, and without one they found nothing running. The handle cancels
	// the execution's own context, so it stops it while it waits for the
	// channel as surely as in any attempt.
	runCtx, cancelRun := context.WithCancelCause(hostCtx)
	handle := agent.RegistryFor(fac.subagentScopeRoot()).StartWithCancelCause(prep.lifecycle, cancelRun, errSubagentStopped)
	if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(prep.record.RunID) != "" {
		if statusErr := fac.Owner.RunRT.SetStatus(hostCtx, prep.record.RunID, state.RunStatusRunning); statusErr != nil {
			slog.ErrorContext(ctx, "set subagent run status", "run_id", prep.record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)
		}
	}
	if approve == nil {
		approve = tool.SubagentApprovalHookFromContext(hostCtx, factoryToolsState(fac))
	}
	return &subagentContinuationRun{
		fac: fac, hostCtx: hostCtx, runCtx: runCtx, cancelRun: cancelRun,
		handle: handle, prep: prep, approve: approve,
	}
}

func continueSubagentRecord(
	ctx context.Context, fac Factory, record agent.HistoryEntry, msg string, parts []llm.ContentPart, approve tool.SubagentApprovalHook,
) (final agent.HistoryEntry, outText string, err error) {
	prep, err := prepareSubagentContinuation(ctx, fac, record, msg, parts)
	if err != nil {
		return record, "", err
	}
	return openSubagentContinuationRun(ctx, fac, prep, approve).run(true)
}

// spawnBackgroundSubagentContinuation starts a follow-up round that outlives
// this tool call. It returns once the round's live handle is registered, so
// subagent_close/status immediately see it, and the round itself runs on
// asyncSubagentContext without withSubagentAwaited: its report reaches the
// dispatcher as a peer message on completion and a usage-limit failure
// self-continues, the same lifecycle subagent_send has.
func spawnBackgroundSubagentContinuation(ctx context.Context, fac Factory, record agent.HistoryEntry, msg string) (agent.HistoryEntry, error) {
	prep, err := prepareSubagentContinuation(ctx, fac, record, msg, nil)
	if err != nil {
		return agent.HistoryEntry{}, err
	}
	run := openSubagentContinuationRun(asyncSubagentContext(ctx), fac, prep, nil)
	go func() {
		finished := false
		defer func() {
			if recovered := recover(); recovered != nil {
				telemetry.Log(fac.Home, "run.backgroundSubagentContinuation", recovered)
				if !finished {
					failed := prep.lifecycle
					failed.Status = agent.StatusFailed
					failed.FinishedAt = time.Now().Unix()
					failed.Error = fmt.Sprintf("subagent panic: %v", recovered)
					finishSubagentExecution(fac, run.handle, failed)
				}
			}
		}()
		_, _, _ = run.run(false)
		finished = true
	}()
	ack := prep.lifecycle
	ack.Output = ""
	ack.StartedAt = time.Now().Unix()
	ack.FinishedAt = 0
	return ack, nil
}

func (r *subagentContinuationRun) run(awaited bool) (final agent.HistoryEntry, outText string, err error) {
	defer r.cancelRun(nil)
	record := r.prep.record
	input := r.prep.input
	lifecycle := r.prep.lifecycle
	runCtx := r.runCtx
	fac := r.fac
	execCtx := runCtx
	if awaited {
		execCtx = withSubagentAwaited(runCtx)
	}
	subagentType := ""
	if strings.TrimSpace(record.AgentKind) == "typed" {
		subagentType = strings.TrimSpace(record.AgentType)
	}
	var runFork func(context.Context, string) (string, error)
	if strings.TrimSpace(record.AgentKind) == "fork" && !r.prep.legacyConversation {
		// A fork with its own conversation continues on it: the system it
		// was born with and the messages it holds, replayed as the inherited
		// prefix so the continuation's cached bytes are the previous
		// request's (decision D6). It runs in-process here, bypassing the
		// executor the way its first run did.
		runFork = func(attemptCtx context.Context, _ string) (string, error) {
			return continueForkSubagent(attemptCtx, fac, record, input)
		}
	}
	outText, runErr := runSubagentExecution(execCtx, fac, lifecycle, "", func(execCtx context.Context) (string, error) {
		return runAcrossApprovals(execCtx, r.approve, record.RunID, "subagent continuation",
			func(attemptCtx context.Context, superviseRunID string) (string, error) {
				if runFork != nil {
					return runFork(attemptCtx, superviseRunID)
				}
				return executeSubagent(attemptCtx, fac, record, input, r.prep.parts, superviseRunID, record.ParentRunID, record.SessionID, record.WorkerSessionID, subagentType)
			})
	})
	executionID := lifecycle.ExecutionID
	previous := subagentPriorOutput(fac, record, executionID)
	now := time.Now().Unix()
	final = record
	final.ExecutionID = executionID
	final.ParentToolCallID = lifecycle.ParentToolCallID
	final.TaskIndex = lifecycle.TaskIndex
	final.UpdatedAt = now
	final.FinishedAt = now
	switch {
	case runErr == nil:
		final.Status = agent.StatusOK
		final.Error = ""
	case errors.Is(runErr, context.Canceled) || errors.Is(context.Cause(runCtx), context.Canceled):
		// Stopped on purpose, as finishSubagent records it — not a failure
		// for the dispatcher to pick up.
		final.Status = agent.StatusCancelled
		final.Error = "cancelled"
	default:
		final.Status = agent.StatusFailed
		// Described rather than dumped, for the same reason finishSubagent
		// explains its own failure text.
		final.Error = llm.ExplainError(runErr)
	}
	// The record keeps everything the subagent has produced, whatever this
	// round did: the earlier report is as much its output as this round's
	// reply, and the dispatcher's next continuation reads it from here.
	final.Output = mergeContinuationOutput(previous, outText)
	finishSubagentExecution(fac, r.handle, final)
	syncGeneralSubagentRunState(fac, r.hostCtx, final)
	ended := final
	ended.Task = r.prep.msg
	ended.Output = outText
	notifySubagentEndedDirect(fac, ended)
	publishSubagentContextBudget(fac, final)
	if runErr != nil {
		// A gate is a suspension and a cancellation was asked for; only an
		// execution that ran and failed is the dispatcher's to pick up.
		if final.Status == agent.StatusFailed && !isRequiresActionError(runErr) {
			return final, outText, &subagentFailure{record: final, elapsed: time.Since(r.prep.started), err: runErr}
		}
		if final.Status == agent.StatusCancelled && subagentStoppedBy(runCtx) {
			return final, outText, &subagentStopped{record: final, err: runErr}
		}
		return final, outText, runErr
	}
	return final, outText, nil
}

func buildSubagentContinuePrompt(record agent.HistoryEntry, message string) string {
	var b strings.Builder
	b.WriteString("Continue the existing worker task with the follow-up instructions below.")
	if task := strings.TrimSpace(record.Task); task != "" {
		b.WriteString("\n\nOriginal task:\n")
		b.WriteString(task)
	}
	if out := strings.TrimSpace(record.Output); out != "" {
		b.WriteString("\n\nPrevious result:\n")
		b.WriteString(truncatePreviewText(out, 6000))
	}
	b.WriteString("\n\nFollow-up instructions:\n")
	b.WriteString(strings.TrimSpace(message))
	return b.String()
}

// continueForkSubagent continues a fork on its own conversation: the system
// frozen at its birth, and the worker session's transcript, replayed as the
// inherited prefix of one RunFork whose only new message is the follow-up.
// The store's tail-compare persists just that message, and the finished
// execution persists the rest — so the sidechain log keeps one copy per
// message (SidechainFrom skips the inherited history) and the next
// continuation's cached prefix is this request byte for byte.
func continueForkSubagent(ctx context.Context, fac Factory, record agent.HistoryEntry, input string) (string, error) {
	own := fac.Owner
	if own == nil || own.SubagentExecutor == nil {
		return "", fmt.Errorf("fork subagent requires runner")
	}
	llmClient := own.ForkLLM()
	if llmClient == nil {
		return "", fmt.Errorf("fork llm unavailable")
	}
	store := own.SessionStore
	frozen, ok, err := store.SessionPromptState(ctx, record.WorkerSessionID, forkSystemPromptKey)
	if err != nil {
		return "", err
	}
	if !ok || strings.TrimSpace(frozen) == "" {
		// Unreachable through continueSubagentExecution, which routes a
		// fork without a frozen system to the legacy branch; kept total so
		// the function states its own contract.
		return "", fmt.Errorf("fork continuation requires a frozen system prompt")
	}
	// The fork's pre-turn compaction runs before its new user message is
	// written, the way the conversation's own pre-turn compaction does. A
	// failure only logs — it must not stop the continuation it was making
	// room for, which is how chat_session's maybeAutoCompactBeforeAppend
	// treats a failure too.
	if _, _, cerr := CompactionService(own, store).AutoCompactSession(ctx, record.WorkerSessionID, ""); cerr != nil {
		slog.WarnContext(ctx, "fork subagent pre-turn compaction skipped", "session_id", record.WorkerSessionID, "err", cerr)
	}
	ts := transcriptSession{
		store:        store,
		systemPrompt: frozen,
		resolver:     own.FileResolver,
		nativeMedia: func(ctx context.Context) llm.NativeMediaKinds {
			return NativeMediaKinds(ctx, own, record.WorkerSessionID)
		},
		pageCount: own.pageCount(),
	}
	history, err := ts.history(ctx, record.WorkerSessionID)
	if err != nil {
		return "", err
	}
	model := forkAgentModel(own, preparedSubagent{sessionID: record.SessionID})
	started := time.Now()
	agentCtx := ctx
	// The continuation drives the fork's own run, so its requests speak for
	// that run: the compaction guard, the approval queue and the durable wait
	// row of every tool this execution runs all resolve their identity from the
	// run id in this context, and the dispatching turn's run id belongs to a
	// different history.
	if runID := strings.TrimSpace(record.RunID); runID != "" {
		agentCtx = tool.WithRunID(agentCtx, runID)
	}
	// The fork's own voice, the same one its first run had: its own usage
	// scope and its own stream sink. The continuation runs on the dispatching
	// turn's context, so without this it inherits that turn's sink — a sink
	// that carries no AgentID and therefore paints every delta the fork
	// streams as the conversation's own: the child's thinking and its closing
	// answer would be shown in the main view instead of the fork's, and the
	// child's tokens would roll up into the dispatching run's accumulator.
	// The replacement republishes the fork's stream as roster-key-tagged run
	// events, the only form the surfaces route per agent.
	agentCtx = subagentRunContext(agentCtx, own, own.Events, record.RunID, record.SessionID, record)
	capture := NewPartialSessionCapture()
	agentCtx = WithPartialSessionCapture(agentCtx, capture)
	prompt := []llm.Message{llm.UserMessage(llm.Text(input))}
	// A fork continues through RunFork, not the runner's RunContent, so the
	// explicit skills its message selected are loaded here — the same load,
	// card and activation a typed subagent's execution gets.
	if _, selected := explicitSkillSelectionsFromContext(agentCtx); selected {
		preloaded, perr := own.preloadExplicitSkills(agentCtx)
		if perr != nil {
			return "", perr
		}
		agentCtx = preloaded
		activations, _ := explicitSkillActivationsFromContext(agentCtx)
		head := make([]llm.Message, 0, len(activations)+1)
		for _, activation := range activations {
			head = append(head, explicitSkillActivationMessage(activation))
		}
		prompt = append(head, prompt...)
	}
	outcome, runErr := RunFork(agentCtx, RunParams{
		LLM: llmClient,
		CacheSafe: &CacheSafeParams{
			SystemPrompt:         frozen,
			RenderedSystemPrompt: frozen,
			ParentMessages:       history,
		},
		PromptMessages: prompt,
		CanUseTool:     func(string) bool { return true },
		Tools:          own.tools,
		AgentBaseName:  "subagent",
		AgentType:      "fork",
		AgentID:        record.AgentID,
		WorkspaceRoot:  fac.workspaceRoot(),
		SessionID:      record.SessionID,
		ParentRunID:    record.ParentRunID,
		ForkLabel:      "subagent",
		QuerySource:    record.QuerySource,
		OnInitialMessages: func(initial []llm.Message) {
			_ = store.AppendMessageSequenceForRun(context.Background(), record.WorkerSessionID, record.RunID, initial, model, "")
		},
		SidechainFrom: len(history),
		RegisterTools: forkSubagentToolRegistrar(own),
	})
	own.SubagentExecutor.PersistSubagentTurn(agentCtx, SubagentTurn{
		WorkerSessionID: record.WorkerSessionID,
		RunID:           record.RunID,
		Model:           model,
		Result:          forkOutcomeResult(outcome),
		Partial:         capture.Snapshot(),
		Err:             runErr,
		Started:         started,
	})
	if runErr != nil {
		return "", runErr
	}
	if outcome == nil || outcome.Result == nil {
		return "", nil
	}
	return outcome.Result.TextContent(), nil
}

// mergeContinuationOutput keeps the previous result and appends this
// execution's own, reserving room for the new text: truncating after the
// concatenation would drop the very output this continuation produced
// whenever the earlier report was long.
func mergeContinuationOutput(previous, next string) string {
	prev, cur := strings.TrimSpace(previous), strings.TrimSpace(next)
	// 24000 is the record's ceiling either way.
	const limit = 24000
	switch {
	case prev == "":
		return truncatePreviewText(cur, limit)
	case cur == "":
		return truncatePreviewText(prev, limit)
	}
	room := limit - len(cur) - len("\n\nContinuation result:\n")
	if room < 1000 { // 新结果已占满：保留新结果，旧报告只留开头
		return "Continuation result:\n" + truncatePreviewText(cur, limit)
	}
	return truncatePreviewText(prev, room) + "\n\nContinuation result:\n" + cur
}

func registerFanoutTool(a *agent.Agent, fac Factory, cat SubagentCatalog) error {
	t, err := llm.NewTool(
		"subagent_fanout",
		subagentFanoutDescription,
		func(ctx context.Context, in *FanoutInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_fanout"); err != nil {
				return "", err
			}
			if in == nil || len(in.Tasks) == 0 {
				return "", fmt.Errorf("tasks required")
			}
			maxP := in.MaxParallel
			if maxP <= 0 {
				return "", fmt.Errorf("subagent_fanout max_parallel must be positive; main agent must execute this fanout directly")
			}
			globalLimit := maxParallelSubagentsFromFactory(fac)
			if globalLimit <= 0 {
				return "", fmt.Errorf("subagent capacity is 0; main agent must execute this fanout directly")
			}
			if maxP > globalLimit {
				maxP = globalLimit
			}

			results := make([]FanoutResult, len(in.Tasks))
			sem := make(chan struct{}, maxP)
			var mu sync.Mutex
			var wg sync.WaitGroup
			var firstErr error
			// suspended holds an approval gate no surface answered in place.
			// It is not a task failure and must never be reported as one: the
			// fanout stops and the gate travels to a caller that can suspend.
			var suspended error
			fanoutCtx, fanoutCancel := context.WithCancel(ctx)
			defer fanoutCancel()

			// Every task's model resolves before any dispatch starts: one
			// unresolvable id fails the whole call, rather than half the
			// tasks running and the other half reporting a model error.
			taskPins := make([]SubagentModelOverride, len(in.Tasks))
			for i := range in.Tasks {
				pin, err := subagentModelOverrideForRef(ctx, fac, in.Tasks[i].Model, in.Tasks[i].ReasoningEffort)
				if err != nil {
					return "", err
				}
				taskPins[i] = pin
			}
			taskIDs := make([]string, len(in.Tasks))
			for i := range taskIDs {
				taskIDs[i] = newSubagentTaskID()
			}
			for i, item := range in.Tasks {
				task := strings.TrimSpace(item.Prompt)
				subType := strings.TrimSpace(item.SubagentType)
				title := strings.TrimSpace(item.Title)
				worktree := strings.TrimSpace(item.Worktree)
				if task == "" {
					results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: "skipped: empty prompt", OK: false}
					continue
				}

				select {
				case sem <- struct{}{}:
				case <-fanoutCtx.Done():
					results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: "skipped due to fail_fast", OK: false}
					continue
				}

				mu.Lock()
				if in.FailFast && firstErr != nil {
					mu.Unlock()
					<-sem
					results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: "skipped due to fail_fast", OK: false}
					continue
				}
				mu.Unlock()

				wg.Add(1)
				go func(i int, task, subType, title, worktree, taskID string) {
					defer wg.Done()
					defer func() { <-sem }()

					taskStart := time.Now()
					execRes, err := execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), fac, taskID, title, task, subType, worktree)
					// A task the user stopped is not a failure: fail_fast does
					// not take the other tasks down with it.
					var stopped *subagentStopped
					if errors.As(err, &stopped) {
						results[i] = FanoutResult{
							Index: i, Title: title, Task: task, SubagentType: subType, OK: false,
							Status: string(agent.StatusCancelled),
							Error:  stopped.record.Error,
							TaskID: stopped.record.TaskID,
							Next:   subagentStoppedAdvice,
							// A stopped run keeps its tree: the dispatcher
							// reviews what it left behind.
							Worktree: stopped.record.Worktree,
						}
						return
					}
					if err != nil {
						mu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						gate := isRequiresActionError(err)
						if gate && suspended == nil {
							suspended = err
						} else if gate {
							// Only one gate can be answered, so the rest are
							// withdrawn instead of being left pending on the
							// queue with nobody coming for them.
							cancelPendingAction(fac, err)
						}
						if in.FailFast || gate {
							fanoutCancel()
						}
						mu.Unlock()
						var failed *subagentFailure
						if errors.As(err, &failed) {
							results[i] = FanoutResult{
								Index: i, Title: title, Task: task, SubagentType: subType, OK: false,
								Error:    failed.reason(),
								TaskID:   failed.record.TaskID,
								RanFor:   formatRanFor(failed.elapsed),
								ResetsAt: failed.resetsAt(),
								Next:     failed.advice(),
								Worktree: failed.record.Worktree,
							}
							return
						}
						results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: err.Error(), OK: false}
						return
					}
					results[i] = FanoutResult{
						Index:        i,
						Title:        title,
						Task:         task,
						SubagentType: subType,
						TaskID:       taskID,
						RanFor:       formatRanFor(time.Since(taskStart)),
						// The raw report: budgeting happens once, where the fanout
						// text is rendered (renderFanoutReport), never here.
						Output:   execRes.Output,
						OK:       true,
						Worktree: execRes.Worktree,
					}
				}(i, task, subType, title, worktree, taskIDs[i])
			}
			wg.Wait()

			if suspended != nil {
				// The dispatching agent's own tool loop treats this as the
				// control-flow signal it is and suspends the turn, the same way
				// a gate raised by subagent_run does.
				return "", suspended
			}
			finish := func() string {
				report := renderFanoutReport(fac, results)
				// The card rows settle from this sidecar, not by parsing the
				// plain-text report the model reads: the facts ride the step
				// event, the report string stays the model's alone.
				tool.CaptureToolCompletion(ctx, tool.ToolCompletionPayload{
					Output: map[string]any{
						"output":  report,
						"results": fanoutCardFacts(results),
					},
				})
				return report
			}
			if in.FailFast && firstErr != nil {
				var failed *subagentFailure
				if errors.As(firstErr, &failed) {
					return finish(), errors.New(subagentFailureForModel(failed))
				}
				return finish(), firstErr
			}
			return finish(), nil
		},
	)
	if err != nil {
		return err
	}
	if err := applySubagentTypeEnumToTool(t, cat, []string{"properties", "tasks", "items", "properties", "subagent_type"}); err != nil {
		return err
	}
	if err := fac.Tools.Register(a, t); err != nil {
		return err
	}
	if fac.Tools != nil {
		fac.Tools.RegisterToolMeta(event.ToolMeta{
			Name:            "subagent_fanout",
			Description:     subagentFanoutCatalogDescription,
			Category:        "subagent",
			ReadOnly:        true,
			ConcurrencySafe: true,
			InputSchema:     subagentSchemaRaw(cat, reflect.TypeOf(FanoutInput{}), []string{"properties", "tasks", "items", "properties", "subagent_type"}),
		})
	}
	if err := registerSubagentLifecycleTools(a, fac, cat); err != nil {
		return err
	}
	return registerPeerTools(a, fac)
}

func maxParallelSubagentsFromFactory(fac Factory) int {
	return maxParallelSubagentsFromAppConfig(fac.appConfig())
}

func registerSubagentLifecycleTools(a *agent.Agent, fac Factory, cat SubagentCatalog) error {
	if err := addSubagentLifecycleTool(a, fac, cat, "subagent_send",
		subagentSendDescription,
		func(ctx context.Context, in *SubagentSendInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_send"); err != nil {
				return "", err
			}
			task := ""
			subType := ""
			title := ""
			worktree := ""
			if in != nil {
				task = strings.TrimSpace(in.Task)
				subType = strings.TrimSpace(in.SubagentType)
				title = strings.TrimSpace(in.Title)
				worktree = strings.TrimSpace(in.Worktree)
			}
			if task == "" {
				b, _ := json.Marshal(map[string]any{
					"status": "skipped",
					"error":  "skipped: empty prompt",
				})
				return string(b), nil
			}
			if in != nil {
				pin, err := subagentModelOverrideForRef(ctx, fac, in.Model, in.ReasoningEffort)
				if err != nil {
					return "", err
				}
				ctx = WithSubagentModelOverride(ctx, pin)
			}
			taskID := newSubagentTaskID()
			entry, err := spawnAsyncSubagent(ctx, fac, taskID, title, task, subType, worktree)
			if err != nil {
				return "", err
			}
			resp := map[string]any{
				"agent_id":          entry.AgentID,
				"task_id":           entry.TaskID,
				"run_id":            entry.RunID,
				"parent_run_id":     entry.ParentRunID,
				"session_id":        entry.SessionID,
				"worker_session_id": entry.WorkerSessionID,
				"query_source":      entry.QuerySource,
				"status":            entry.Status,
				"started_at":        entry.StartedAt,
				"agent_kind":        entry.AgentKind,
				"agent_type":        entry.AgentType,
				"runtime_kind":      entry.RuntimeKind,
			}
			if entry.Worktree != "" {
				resp["worktree"] = entry.Worktree
			}
			b, _ := json.Marshal(resp)
			return string(b), nil
		},
	); err != nil {
		return err
	}
	if err := addSubagentLifecycleTool(a, fac, cat, "subagent_list",
		"List recent subagents scoped to the current session and parent run when available, each with a short progress summary.",
		func(ctx context.Context, in *SubagentListInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_list"); err != nil {
				return "", err
			}
			limit := 20
			if in != nil && in.Limit > 0 {
				limit = in.Limit
			}
			list, err := agent.ListMerged(fac.subagentScopeRoot(), agent.Query{
				SessionID:   strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)),
				ParentRunID: strings.TrimSpace(tool.RunIDFromContext(ctx)),
				Limit:       limit,
			})
			if err != nil {
				return "", err
			}
			rows := make([]subagentListRow, 0, len(list))
			for _, record := range list {
				progress := subagentProgressShortOf(buildSubagentProgress(ctx, fac, record))
				rows = append(rows, subagentListRow{HistoryEntry: record, Progress: &progress})
			}
			b, _ := json.Marshal(map[string]any{"records": rows})
			return string(b), nil
		},
	); err != nil {
		return err
	}
	if err := addSubagentLifecycleTool(a, fac, cat, "subagent_status",
		"Use when checking on a subagent without interrupting it: returns its status and live progress (current step, recent steps, todos, latest message, token usage) by task_id or run_id. If both are empty, returns the latest scoped subagent.",
		func(ctx context.Context, in *SubagentLookupInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_status"); err != nil {
				return "", err
			}
			record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, in)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", fmt.Errorf("subagent not found")
			}
			b, _ := json.Marshal(map[string]any{
				"record":   record,
				"progress": buildSubagentProgress(ctx, fac, record),
			})
			return string(b), nil
		},
	); err != nil {
		return err
	}
	if err := addSubagentLifecycleTool(a, fac, cat, "subagent_wait",
		subagentWaitDescription,
		func(ctx context.Context, in *SubagentWaitInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_wait"); err != nil {
				return "", err
			}
			timeout := time.Duration(tool.SubagentWaitDefaultTimeoutMS) * time.Millisecond
			target := &SubagentLookupInput{}
			if in != nil {
				target.TaskID = strings.TrimSpace(in.TaskID)
				target.RunID = strings.TrimSpace(in.RunID)
				if in.TimeoutMS > 0 {
					timeout = time.Duration(in.TimeoutMS) * time.Millisecond
				}
			}
			query := lookupQueryFromContext(ctx, target)
			if handle, ok := agent.RegistryFor(fac.subagentScopeRoot()).Get(query); ok && handle != nil {
				// The wait is registered for its whole blocking life: the
				// execution-end report reads the count and emits no peer message
				// while a dispatcher is waiting, because that dispatcher gets
				// the final record from this call itself (plan 338). The defer
				// runs on every return path of this closure.
				ch := subagentChannelFor(fac, handle.Snapshot())
				ch.addWaiter()
				defer ch.removeWaiter()
				waitCtx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				wait := awaitSubagent(handle, waitCtx, tool.ConversationSessionIDFromContext(ctx), TurnInputRuntimeFromContext(ctx))
				record, redacted := redactHandedSubagentReport(wait.record)
				progress := buildSubagentProgress(ctx, fac, record)
				if redacted {
					// The 600-rune copy of the same report goes with the body.
					progress.LastMessage = ""
				}
				resp := map[string]any{
					"record":   record,
					"progress": progress,
				}
				if redacted {
					resp["report_already_delivered_as_message"] = true
				}
				if wait.timedOut {
					resp["timed_out"] = true
				}
				if wait.messaged {
					resp["message_from_subagent"] = true
				}
				if wait.steerPending {
					resp["message_pending"] = true
				}
				b, _ := json.Marshal(resp)
				return string(b), nil
			}
			record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, target)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", fmt.Errorf("subagent not found")
			}
			record, redacted := redactHandedSubagentReport(record)
			progress := buildSubagentProgress(ctx, fac, record)
			if redacted {
				progress.LastMessage = ""
			}
			resp := map[string]any{
				"record":   record,
				"progress": progress,
			}
			if redacted {
				resp["report_already_delivered_as_message"] = true
			}
			b, _ := json.Marshal(resp)
			return string(b), nil
		},
	); err != nil {
		return err
	}
	if err := addSubagentLifecycleTool(a, fac, cat, "subagent_continue",
		subagentContinueDescription,
		func(ctx context.Context, in *SubagentContinueInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_continue"); err != nil {
				return "", err
			}
			if in != nil && in.RunInBackground {
				record, msg, err := validateSubagentContinue(ctx, fac, in)
				if err != nil {
					return "", err
				}
				ack, err := spawnBackgroundSubagentContinuation(ctx, fac, record, msg)
				if err != nil {
					return "", err
				}
				b, _ := json.Marshal(map[string]any{
					"record":     ack,
					"background": true,
					"next":       "Continuation runs in the background; its report arrives as a peer message on completion. Do not poll with subagent_wait.",
				})
				return string(b), nil
			}
			record, err := continueSubagentExecution(ctx, fac, in)
			if err != nil {
				var failed *subagentFailure
				if errors.As(err, &failed) {
					return "", errors.New(subagentFailureForModel(failed))
				}
				var stopped *subagentStopped
				if errors.As(err, &stopped) {
					b, _ := json.Marshal(map[string]any{"record": stopped.record, "next": subagentStoppedAdvice})
					return string(b), nil
				}
				return "", err
			}
			b, _ := json.Marshal(map[string]any{"record": record})
			return string(b), nil
		},
	); err != nil {
		return err
	}
	return addSubagentLifecycleTool(a, fac, cat, "subagent_close",
		"Use when cancelling a running async subagent you no longer need: closes it by task_id or run_id (one is required — unlike status/wait there is no latest-scoped fallback). Returns its cancelled record if already stopped, and not-found if the subagent finished normally or does not exist.",
		func(ctx context.Context, in *SubagentLookupInput) (string, error) {
			if err := guardSubagentTool(ctx, fac, "subagent_close"); err != nil {
				return "", err
			}
			query := lookupQueryFromContext(ctx, in)
			if !agent.RegistryFor(fac.subagentScopeRoot()).Cancel(query) {
				// Idempotent for an already-cancelled subagent: a call that was
				// already in flight when the user pressed x must not fail or
				// trigger another repair round.
				if record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, in); err == nil && ok && record.Status == agent.StatusCancelled {
					b, _ := json.Marshal(map[string]any{
						"status": "already_stopped",
						"record": record,
						"next":   subagentStoppedAdvice,
					})
					return string(b), nil
				}
				return "", fmt.Errorf("running subagent not found")
			}
			record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, in)
			if err != nil {
				return "", err
			}
			if !ok {
				b, _ := json.Marshal(map[string]any{"status": "cancel_requested"})
				return string(b), nil
			}
			b, _ := json.Marshal(map[string]any{"status": "cancel_requested", "record": record})
			return string(b), nil
		},
	)
}

func addSubagentLifecycleTool[T any](a *agent.Agent, fac Factory, cat SubagentCatalog, name, desc string, fn func(context.Context, *T) (string, error)) error {
	t, err := llm.NewTool(name, desc, fn)
	if err != nil {
		return err
	}
	if name == "subagent_send" {
		if err := applySubagentTypeEnumToTool(t, cat, []string{"properties", "subagent_type"}); err != nil {
			return err
		}
	}
	if err := fac.Tools.Register(a, t); err != nil {
		return err
	}
	if fac.Tools != nil {
		var zero T
		fac.Tools.RegisterToolMeta(event.ToolMeta{
			Name:        name,
			Description: desc,
			Category:    "subagent",
			ReadOnly:    true,
			InputSchema: lifecycleToolInputSchema(cat, name, reflect.TypeOf(zero)),
		})
	}
	return nil
}

func lookupQueryFromContext(ctx context.Context, in *SubagentLookupInput) agent.Query {
	// An explicit task_id or run_id is the address. The lookup stays scoped to
	// the conversation — an entry of another conversation is not this one to
	// continue — but not to the turn that is asking: a continuation of a
	// subagent dispatched in an earlier turn would otherwise never be found,
	// because the asking turn's run id is not that subagent's parent run. The
	// current-run scoping is for the addressless lookups, where "the
	// subagents of this run" is exactly the question.
	query := agent.Query{
		SessionID: strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)),
		Limit:     1,
	}
	if in == nil || (strings.TrimSpace(in.TaskID) == "" && strings.TrimSpace(in.RunID) == "") {
		query.ParentRunID = strings.TrimSpace(tool.RunIDFromContext(ctx))
		return query
	}
	query.TaskID = strings.TrimSpace(in.TaskID)
	query.RunID = strings.TrimSpace(in.RunID)
	return query
}

func lookupSubagentRecord(workspaceRoot string, ctx context.Context, in *SubagentLookupInput) (agent.HistoryEntry, bool, error) {
	query := lookupQueryFromContext(ctx, in)
	if query.TaskID == "" && query.RunID == "" {
		list, err := agent.ListMerged(workspaceRoot, query)
		if err != nil {
			return agent.HistoryEntry{}, false, err
		}
		if len(list) == 0 {
			return agent.HistoryEntry{}, false, nil
		}
		return list[0], true, nil
	}
	return agent.GetMerged(workspaceRoot, query)
}

func truncatePreviewText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return llm.TruncateBytes(s, n, "…")
}

// subagentQueryTargetAddress is the address of the task an addressless
// subagent_* query acts on — the newest subagent of the asking run, which is
// the record the tool's own addressless lookup returns (the live index is
// never scanned for a "latest" match, so that lookup reads the ledger). It
// exists for the card: the executor stamps the address on the call's display
// input before it publishes the started event, because the lookup that
// resolves it happens inside the tool, after that frame is gone, and a card
// whose call named no task has nothing to draw a row with.
//
// Empty for every other tool, for a call that names its own target, and for
// one that resolves to nothing (the tool says so itself).
func subagentQueryTargetAddress(ctx context.Context, fac Factory, toolName string, input map[string]any) (string, string) {
	switch strings.TrimSpace(toolName) {
	case "subagent_status", "subagent_wait", "subagent_continue":
	default:
		return "", ""
	}
	if firstStringInMap(input, "task_id", "run_id") != "" {
		return "", ""
	}
	record, ok, err := lookupSubagentRecord(fac.subagentScopeRoot(), ctx, &SubagentLookupInput{})
	if err != nil || !ok {
		return "", ""
	}
	return strings.TrimSpace(record.TaskID), strings.TrimSpace(record.RunID)
}

// subagentDispatch describes one subagent run: which definitions it may adopt
// and how its executor is invoked. That is the whole of what differs between
// the ways a subagent starts — the tool's blocking run, the tool's background
// spawn, and plan review — so everything else happens once, in startSubagent
// and finishSubagent.
type subagentDispatch struct {
	taskID string
	// title is the short name the dispatching agent gave this task: what the
	// roster row and the task card show, as opposed to task, the whole prompt
	// that only the subagent's own view prints.
	title   string
	task    string
	subtype string
	// worktree is the kebab-case name a dispatch asked to be isolated into,
	// empty for the conversation's own directory. prepareSubagentExecutionResolved
	// creates it and the child run works there for its whole life.
	worktree string
	// resolve decides which definitions this dispatcher may name. The tool
	// paths pass the public resolver so a model cannot reach a reserved
	// subtype; an internal dispatcher passes the full one.
	resolve func(string) (agent.Definition, error)
	// run executes the prepared subagent and returns its final text. It
	// receives the dispatching context (the fork path reads the parent's
	// runtime snapshot from it); a background run must build from prep.ctx
	// instead, which outlives the call that started it.
	run func(ctx context.Context, fac Factory, prep preparedSubagent) (string, error)
}

// startSubagent prepares a subagent: its history entry and live registry
// handle (what makes the roster's stop work). The spawn notification is not
// published here — runSubagentExecution publishes it when the execution
// actually takes the channel, so a dispatch that has to wait is not announced
// as running.
//
// The caller owns prep.cancel and prep.detach from here on.
func startSubagent(ctx context.Context, fac Factory, d subagentDispatch) (preparedSubagent, *agent.Handle, error) {
	prep, err := prepareSubagentExecutionResolved(ctx, fac, d)
	if err != nil {
		return preparedSubagent{}, nil, err
	}
	if root := fac.subagentScopeRoot(); root != "" {
		_ = agent.AppendHistory(root, prep.entry)
	}
	handle := agent.RegistryFor(fac.subagentScopeRoot()).StartWithCancelCause(prep.entry, prep.stop, errSubagentStopped)
	return prep, handle, nil
}

type subagentTaskIndexKey struct{}

func withSubagentTaskIndex(ctx context.Context, index int) context.Context {
	return context.WithValue(ctx, subagentTaskIndexKey{}, index)
}

func subagentTaskIndexFromContext(ctx context.Context) int {
	if index, ok := ctx.Value(subagentTaskIndexKey{}).(int); ok {
		return index
	}
	return 0
}

type subagentAwaitedKey struct{}

// withSubagentAwaited marks an execution a blocking tool call of the
// dispatching agent is waiting for: subagent_run, subagent_fanout,
// subagent_continue. That agent receives the execution's failure as the
// call's result and continues the subagent itself, so a usage limit that
// stops the execution arms no continuation of the subagent's own (owner,
// 2026-10-26): one would resume the subagent beside the agent about to
// continue it, and its result would reach no one.
func withSubagentAwaited(ctx context.Context) context.Context {
	return context.WithValue(ctx, subagentAwaitedKey{}, true)
}

func subagentAwaitedFromContext(ctx context.Context) bool {
	awaited, _ := ctx.Value(subagentAwaitedKey{}).(bool)
	return awaited
}

// errSubagentStopped is the cause a subagent's live registry handle cancels its
// execution with: someone stopped the subagent — the user from the agent
// roster, cancel-all, subagent_close — rather than the dispatching turn ending.
// It wraps context.Canceled, so every check for a cancellation still sees one.
var errSubagentStopped = fmt.Errorf("subagent stopped: %w", context.Canceled)

// errSubagentStoppedByUser marks a subagent stop initiated by the person, not by
// a tool call or by the dispatching turn ending. It wraps errSubagentStopped so
// every existing subagentStoppedBy / context.Canceled check still holds.
var errSubagentStoppedByUser = fmt.Errorf("subagent stopped by user: %w", errSubagentStopped)

// SubagentStopTarget addresses one live subagent the way surfaces do: by task
// id, run id, or roster agent id (matched against live handles).
type SubagentStopTarget struct {
	TaskID  string
	RunID   string
	AgentID string
}

// StopSubagent stops the live executions target names and reports whether one
// was still running to stop. byUser distinguishes a person's own manual stop
// (which the dispatching agent is later told about when it was not awaiting the
// execution) from internal or tool-driven stops such as subagent_close and
// cancel-all. All lookups use the exact resolution the terminal roster has
// always used.
func StopSubagent(workspaceRoot string, target SubagentStopTarget, byUser bool) bool {
	reg := agent.RegistryFor(workspaceRoot)
	cause := errSubagentStopped
	if byUser {
		cause = errSubagentStoppedByUser
	}
	cancel := func(q agent.Query) bool { return reg.CancelCause(q, cause) }
	taskID := strings.TrimSpace(target.TaskID)
	runID := strings.TrimSpace(target.RunID)
	agentID := strings.TrimSpace(target.AgentID)
	if taskID != "" && cancel(agent.Query{TaskID: taskID}) {
		return true
	}
	if runID != "" && cancel(agent.Query{RunID: runID}) {
		return true
	}
	if agentID == "" {
		return false
	}
	for _, entry := range reg.List(agent.Query{Limit: 500}) {
		if entry.AgentID != agentID && entry.TaskID != agentID && entry.RunID != agentID {
			continue
		}
		if strings.TrimSpace(entry.TaskID) != "" && cancel(agent.Query{TaskID: entry.TaskID}) {
			return true
		}
		if strings.TrimSpace(entry.RunID) != "" && cancel(agent.Query{RunID: entry.RunID}) {
			return true
		}
	}
	return false
}

// subagentStoppedBy reports whether ctx was cancelled by a stop of its
// subagent (errSubagentStopped) rather than by anything above it.
func subagentStoppedBy(ctx context.Context) bool {
	return ctx != nil && errors.Is(context.Cause(ctx), errSubagentStopped)
}

// subagentStopped is an awaited subagent execution that was stopped before it
// finished, as the call that awaited it receives it. It unwraps to the
// execution's error, so a caller that only passes it on — plan review, the
// goal evaluator — reads a cancellation as before; the dispatching tools answer
// the model with the stop and subagentStoppedAdvice instead of a bare "context canceled",
// which a model read as a transient error and retried, restarting the
// subagent the user had just stopped.
type subagentStopped struct {
	record agent.HistoryEntry
	err    error
}

func (s *subagentStopped) Error() string { return s.err.Error() }

func (s *subagentStopped) Unwrap() error { return s.err }

// subagentStoppedAdvice is what a dispatching agent reads when a subagent it
// awaited was stopped. It is runtime text that reaches the model, so it is
// constant and byte-stable.
const subagentStoppedAdvice = "The user stopped this subagent before it finished. Do not continue it or redo its task unless the user asks you to."

// subagentStoppedRunResult is subagent_run's answer for a subagent the user
// stopped: its outcome in the shape of the call's result, which the card
// settles the task from, and what to do about it.
func subagentStoppedRunResult(record agent.HistoryEntry) string {
	b, _ := json.Marshal(map[string]any{
		"task_id":     record.TaskID,
		"run_id":      record.RunID,
		"agent_type":  record.AgentType,
		"status":      agent.StatusCancelled,
		"error":       record.Error,
		"finished_at": record.FinishedAt,
		"next":        subagentStoppedAdvice,
	})
	return string(b)
}

// subagentFailure is a subagent execution that started and then failed, as
// the call that awaited it receives it: the execution's record as it ended,
// how long it ran, and the error it stopped on. Error() is that error's own
// text, so a caller that only passes it on — plan review, the goal evaluator —
// reads what it always read; the dispatching tools turn it into the account
// the model needs to pick the task up again (subagentFailureForModel).
type subagentFailure struct {
	record  agent.HistoryEntry
	elapsed time.Duration
	err     error
}

func (f *subagentFailure) Error() string { return f.err.Error() }

func (f *subagentFailure) Unwrap() error { return f.err }

// What a dispatching agent reads when a subagent it awaited failed partway.
// It is runtime text that reaches the model, so it is constant and
// byte-stable.
const (
	subagentFailedLead     = "The subagent started and then failed before it finished its task."
	subagentWorkKept       = "Its conversation and every change it already made (file edits, commands it ran) are kept."
	subagentContinueAdvice = "To finish the task, call subagent_continue with this task_id and a message saying what is left to do. Do not dispatch a new subagent for it: a new one starts from nothing and would redo or overwrite this one's work."
	subagentResetAdvice    = "Continuing before resets_at fails the same way."
)

// reason is the failure as every surface describes it, on one line.
func (f *subagentFailure) reason() string {
	return strings.Join(strings.Fields(llm.ExplainError(f.err)), " ")
}

// resetsAt is when the provider said its limit resets, empty when it did not.
func (f *subagentFailure) resetsAt() string {
	if explanation, ok := llm.Explain(f.err); ok && !explanation.ResetAt.IsZero() {
		return explanation.ResetAt.UTC().Format(time.RFC3339)
	}
	return ""
}

// advice is what the dispatching agent should do next.
func (f *subagentFailure) advice() string {
	if f.resetsAt() != "" {
		return subagentContinueAdvice + " " + subagentResetAdvice
	}
	return subagentContinueAdvice
}

// formatRanFor spells how long a subagent ran for its dispatcher. A task that
// failed within one clock tick still ran: an empty reading would tell the
// dispatcher the subagent never started, which is the misreading this account
// exists to prevent. Only a non-positive measurement gets the shortest
// reading; FormatDuration keeps its own "unknown is empty" contract elsewhere.
func formatRanFor(elapsed time.Duration) string {
	if s := tool.FormatDuration(elapsed); s != "" {
		return s
	}
	return tool.FormatDurationShortest
}

// subagentFailureForModel is the account a dispatching agent receives when a
// subagent it awaited started and then failed: which task, how long it ran,
// why it stopped, and how to pick it up. With only the provider's raw error
// the agent concluded the subagent never ran, and dispatched a fresh one that
// redid — and overwrote — the work this one had done.
func subagentFailureForModel(f *subagentFailure) string {
	var b strings.Builder
	b.WriteString(subagentFailedLead)
	line := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			b.WriteString("\n" + key + ": " + value)
		}
	}
	line("task_id", f.record.TaskID)
	line("subagent_type", f.record.AgentType)
	line("title", f.record.Title)
	line("ran_for", formatRanFor(f.elapsed))
	line("error", f.reason())
	line("resets_at", f.resetsAt())
	b.WriteString("\n" + subagentWorkKept)
	b.WriteString("\n" + f.advice())
	return b.String()
}

// finishSubagent turns a run's outcome into the subagent's terminal state:
// status and output on the history entry, the run-state sync that closes its
// child run, the registry handle's completion, and the end notification that
// removes its roster row. Returns the final entry so a caller can report it.
func finishSubagent(
	fac Factory, d subagentDispatch, prep preparedSubagent, handle *agent.Handle, output string, runErr error,
) agent.HistoryEntry {
	final := prep.entry
	final.UpdatedAt = time.Now().Unix()
	switch {
	case runErr == nil:
		final.Status = agent.StatusOK
		// The raw report, ungoverned: subagent_status, continuation prompts
		// and the end event all read this record, and each of those surfaces
		// budgets the text where it hands it to the model — the subagent_run
		// and subagent_fanout tools here, through budgetSubagentReport.
		final.Output = output
	case errors.Is(runErr, context.Canceled) || errors.Is(context.Cause(prep.ctx), context.Canceled):
		final.Status = agent.StatusCancelled
		final.Error = "cancelled"
	default:
		final.Status = agent.StatusFailed
		// This text is what every surface shows for the failure — the fanout
		// card, the roster row, the closing frame in the subagent's own view,
		// the run record — so a provider refusal is described rather than
		// dumped as the raw HTTP body it arrives as. The untouched error still
		// reaches the log.
		final.Error = llm.ExplainError(runErr)
	}
	syncGeneralSubagentRunState(fac, prep.ctx, final)
	finishSubagentExecution(fac, handle, final)
	notifySubagentEndedDirect(fac, final)
	publishSubagentContextBudget(fac, final)
	return final
}

// dispatchSubagent runs a subagent to completion in the caller's goroutine and
// returns its governed output. A panic in the subagent becomes an error rather
// than taking the calling turn down with it.
func dispatchSubagent(
	ctx context.Context, fac Factory, d subagentDispatch,
) (prep preparedSubagent, output string, err error) {
	var handle *agent.Handle
	// This outer guard also covers a panic while resolving/preparing the child,
	// before a registry handle exists. Once started, the inner guard below runs
	// before cancel/detach so panic cleanup is recorded as failed, not cancelled.
	defer func() {
		if recovered := recover(); recovered != nil {
			telemetry.Log(fac.Home, "run.dispatchSubagent", recovered)
			output = ""
			err = fmt.Errorf("subagent panic: %v", recovered)
		}
	}()
	prep, handle, err = startSubagent(ctx, fac, d)
	if err != nil {
		return preparedSubagent{}, "", err
	}
	// The failure's ran_for counts from here; the spawn that opens the card is
	// published when the execution takes the channel inside d.run.
	started := time.Now()
	defer prep.cancel()
	defer prep.detach()
	defer func() {
		if recovered := recover(); recovered != nil {
			telemetry.Log(fac.Home, "run.dispatchSubagent", recovered)
			panicErr := fmt.Errorf("subagent panic: %v", recovered)
			finishSubagent(fac, d, prep, handle, "", panicErr)
			output = ""
			err = panicErr
		}
	}()

	output, runErr := d.run(ctx, fac, prep)
	final := finishSubagent(fac, d, prep, handle, output, runErr)
	if runErr != nil {
		// A gate is a suspension, not a failure, and a cancelled execution was
		// stopped on purpose: both travel on as they are.
		if final.Status == agent.StatusFailed && !isRequiresActionError(runErr) {
			return prep, "", &subagentFailure{record: final, elapsed: time.Since(started), err: runErr}
		}
		if final.Status == agent.StatusCancelled && subagentStoppedBy(prep.ctx) {
			return prep, "", &subagentStopped{record: final, err: runErr}
		}
		return prep, "", runErr
	}
	return prep, final.Output, nil
}

// subagentDispatchBlocksFileWrites answers, for a dispatch, whether the child
// runs in agent mode while the parent session is planning. Plan-mode inheritance
// keys off it, and a dispatch has no run context yet to ask.
//
// The typed workers with instructions of their own come first: explore,
// verification, the plan type and the plan-review family keep the agent mode
// their dispatch started in, or the parent's plan-mode reminder would tell them
// to write plan files instead of doing their own job. A custom subagent's
// read-only policy, and a built-in whose static policy forbids both writing
// tools, follow.
func subagentDispatchBlocksFileWrites(cat SubagentCatalog, subagentType string) bool {
	if tool.PlanModeInheritanceExemptType(subagentType) {
		return true
	}
	if policy, ok := cat.ToolPolicy(subagentType); ok {
		return strings.EqualFold(strings.TrimSpace(policy.Mode), appcfg.SubagentToolsReadOnly)
	}
	return tool.TypedSubagentBlocksFileWrites(subagentType)
}

// subagentExecContext builds the context one subagent execution runs under: the
// prepared context — which carries the model this execution was pinned to at
// dispatch, and for a fork the dispatching runtime's snapshot — tagged with
// everything that shapes the child's own view, system prompt and tool policy: a
// typed run's subtype and definition source, and the roster key that routes its
// frames into its own view. Every dispatch path builds it here, because a path
// that reassembled the context from the dispatching one dropped the pin and ran
// on a model nobody announced.
func subagentExecContext(prep preparedSubagent) context.Context {
	// The dispatching turn's explicit skill stays with it: the child runs on
	// the skills its own messages select, and this is where the child's
	// context leaves the parent's.
	hostCtx := withoutExplicitSkills(prep.ctx)
	// An isolated run works in the worktree its dispatch created, wherever the
	// dispatch's own context carried it: every tool of this execution resolves
	// there, and an approval replay resumes on this very context.
	if dir := strings.TrimSpace(prep.entry.Worktree); dir != "" {
		hostCtx = tool.WithIsolatedWorktree(hostCtx, dir)
	}
	// Every subagent execution — fork, typed or custom — carries one marker:
	// this run is a subagent. It is set here, the single place every dispatch
	// path builds the child's context from, so the subagent-tool guards and
	// tool-list filters below key on one structural fact: a subagent can never
	// dispatch or manage subagents of its own, whatever its kind or type.
	hostCtx = tool.WithSubagentRun(hostCtx, true)
	switch prep.agentKind {
	case "fork":
		// A fork child is a fork child on every dispatch path: the marker is
		// what keeps plan mode's reminder addressed to a child rather than
		// the plan's owner, and what tags its tool cards. Like the model pin
		// below, it is derived from the prepared dispatch itself, because a
		// path that had to remember it separately is a path that could
		// forget.
		hostCtx = tool.WithForkChild(hostCtx, true)
	default:
		hostCtx = tool.WithSubagentType(hostCtx, prep.agentType)
		hostCtx = tool.WithSubagentDefinitionSource(hostCtx, prep.defSource)
	}
	// The record, not a fresh resolution, names the model: one decision at
	// dispatch, read by everything downstream. A record with no model — a
	// dispatch whose configuration leaves nothing to resolve — pins nothing,
	// and the routing wrappers answer as they did before. The row id is the
	// same decision: the record has no id column, so it rides the pin the
	// dispatch already put on the prepared context rather than being resolved
	// a second time here.
	pin := SubagentModelOverride{
		Provider: prep.entry.ModelProvider,
		Model:    prep.entry.Model,
		Effort:   prep.entry.ReasoningEffort,
	}
	if dispatched, ok := SubagentModelOverrideFromContext(prep.ctx); ok && strings.TrimSpace(dispatched.Model) == strings.TrimSpace(pin.Model) {
		pin.ModelID = dispatched.ModelID
		// The live row the dispatch resolved rides along: the client for this
		// run is built from that row, and the cache keys on its version.
		pin.Entry = dispatched.Entry
		pin.Version = dispatched.Version
		pin.Caps = dispatched.Caps
	}
	hostCtx = WithSubagentModelOverride(hostCtx, pin)
	return tool.WithHookAgentID(hostCtx, subagentRosterKey(prep.entry))
}

// SubagentModelOverride names the model one subagent run must use: chosen at
// dispatch time (plan review lets the user pick the reviewing model in the
// approval overlay) or configured for the type by the primary agent that owns
// it. ModelID names the configured row that model is — the same pair may be
// configured more than once — and is empty for a pin recorded before ids
// existed, which reads by provider+model. Effort is the reasoning effort that
// model runs at, empty when the model's own configuration decides.
type SubagentModelOverride struct {
	ModelID  string
	Provider string
	Model    string
	Effort   string
	// Entry is the row a live dispatch read from the model table, projected
	// the way the snapshot view projects it. It is set only by the model
	// argument's resolution (and a continuation rereading that row): the row
	// was added after this turn's configuration was adopted, so the client is
	// built from it directly rather than from the snapshot, whose next
	// adoption is a turn boundary away. nil = resolve from the snapshot.
	Entry *appcfg.AgentLLMProviderConfig
	// Version is the row's updated_at when Entry was read: the client cache
	// keys on it, so a row edited mid-run (new key, new endpoint) gets a new
	// client instead of the stale one.
	Version int64
	// Caps is the same row's capability projection: the context window, output
	// reserve, image support and thinking levels this run reads, so a model
	// added after this turn's configuration was adopted runs on its own
	// settings rather than on the catalog's alone (owner 2026-11-10).
	Caps *llm.ModelOverride
	// AuthorizedAsCurrent says the resolution admitted a switch-off row as
	// the conversation's current model (plan 331): the one exception that
	// lives on the dispatch ctx alone, so the dispatch records it for the
	// continuation (plan 334).
	AuthorizedAsCurrent bool
}

func (o SubagentModelOverride) valid() bool {
	return strings.TrimSpace(o.Model) != ""
}

// ModelIDForAgentModel names the configured row a provider+model pair is for
// this agent, "" when the pair names no configured model. It is how a pin
// that was decided as a pair — a recorded dispatch, a live selection
// published before ids existed — still records which row it means; an empty
// answer leaves readers on the pair, the way an old row is read.
func ModelIDForAgentModel(cfg *appcfg.Root, agentName, provider, model string) string {
	ref := strings.TrimSpace(provider) + "/" + strings.TrimSpace(model)
	if strings.TrimSpace(model) == "" {
		return ""
	}
	entry, ok := appcfg.ResolveModelRef(cfg, agentName, ref)
	if !ok {
		return ""
	}
	return strings.TrimSpace(entry.ID)
}

// configuredRow projects one stored row the way the snapshot view projects a
// configured model: the entry a client is built from, and the capability
// override its calls are read at. It decides nothing — no switch, no hand-off
// exception, no credential rule — so the authorized read (usableModelByID) and
// the configuration's own pin (a type's configured model) project a row the
// same way, and the snapshot view (ConfiguredLLMs) agrees with both.
func configuredRow(row state.LLMModel) (appcfg.AgentLLMProviderConfig, *llm.ModelOverride, error) {
	configRow, err := row.ConfigRow()
	if err != nil {
		return appcfg.AgentLLMProviderConfig{}, nil, err
	}
	caps, hasCaps := state.ModelOverrideFromCaps(configRow.Caps, configRow.CatalogProvider, configRow.Model)
	var override *llm.ModelOverride
	if hasCaps {
		override = &caps
	}
	return appcfg.ProviderFromModelRow(configRow), override, nil
}

// configuredRowByID reads one row by id and projects it with its version, for
// a pin that came from the configuration rather than from the model argument
// (plan 304). The row is the authority for what the configured model is right
// now: the model page can move its default effort or its key and endpoint, and
// the next dispatch on it follows without a reload. It authorizes nothing — a
// configured row is not a choice the model made, so the switch, the hand-off
// exception and the credential rule stay in usableModelByID. A row that is
// missing, unreadable, or read with no store answers ok=false and the caller
// keeps the snapshot's own view.
func configuredRowByID(ctx context.Context, fac Factory, id string) (appcfg.AgentLLMProviderConfig, int64, bool) {
	id = strings.TrimSpace(id)
	if id == "" || fac.Owner == nil || fac.Owner.Deps == nil || fac.Owner.Deps.SessionStore == nil {
		return appcfg.AgentLLMProviderConfig{}, 0, false
	}
	row, err := (&state.LLMModelStore{DB: fac.Owner.Deps.SessionStore.DB()}).Get(ctx, id)
	if err != nil {
		return appcfg.AgentLLMProviderConfig{}, 0, false
	}
	entry, _, err := configuredRow(row)
	if err != nil {
		return appcfg.AgentLLMProviderConfig{}, 0, false
	}
	return entry, row.UpdatedAt, true
}

// usableModel is one row the agent may pick for a subagent: the stored row,
// its projection into the configuration view (entry and capabilities), and —
// for the row this conversation's hand-off named — the flag that says so.
// Caps is nil when no row was read (the hand-off row a pre-table configuration
// entry named), which is the same answer the projection gives a row that
// carries no capability.
type usableModel struct {
	Row       state.LLMModel
	Entry     appcfg.AgentLLMProviderConfig
	Caps      *llm.ModelOverride
	HandedOff bool
}

// usableModels answers, live from the model table, which rows the agent may
// pick for a subagent on its own through the model argument: the switch is on
// (owner 2026-11-10) and credentials exist (a stored key, or a provider whose
// login is the credential). The conversation's hand-off row joins the list
// without the switch — the user picked it themselves — flagged so the model
// can tell why it is there; so does the conversation's current row, the
// user's own choice for this conversation, unflagged because it needs no
// explaining. This and usableModelByID are the one query pair behind both
// list_usable_models and the dispatch's own check, so what the model sees
// listed is exactly what it may dispatch on.
func usableModels(ctx context.Context, fac Factory) ([]usableModel, error) {
	if fac.Owner == nil || fac.Owner.Deps == nil || fac.Owner.Deps.SessionStore == nil {
		return nil, fmt.Errorf("model store unavailable")
	}
	rows, err := (&state.LLMModelStore{DB: fac.Owner.Deps.SessionStore.DB()}).List(ctx)
	if err != nil {
		return nil, err
	}
	handOff := handOffModelID(ctx, fac)
	current := ""
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		current = strings.TrimSpace(sel.ModelID)
	}
	out := make([]usableModel, 0, len(rows))
	for _, row := range rows {
		entry, caps, cerr := configuredRow(row)
		if cerr != nil {
			continue
		}
		credentialed := strings.TrimSpace(row.APIKey) != "" || appcfg.CredentialsBackedProvider(row.Provider)
		if strings.TrimSpace(row.ID) == handOff && handOff != "" {
			// The hand-off exception (语义 8): the user picked this row for
			// this conversation's plan, so the agent may dispatch on it for
			// that purpose without the switch. It still needs credentials —
			// a row nobody can call is not a model to run on.
			if !credentialed {
				continue
			}
			out = append(out, usableModel{Row: row, Entry: entry, Caps: caps, HandedOff: true})
			continue
		}
		if current != "" && strings.TrimSpace(row.ID) == current {
			// The conversation's own model is the user's own choice for this
			// conversation — the switch's "only the user's own choices use it"
			// (owner 2026-11-10) already admits it, the same family as the
			// hand-off exception. It still needs credentials: a row nobody can
			// call is not a model to run on.
			if !credentialed {
				continue
			}
			out = append(out, usableModel{Row: row, Entry: entry, Caps: caps})
			continue
		}
		if !row.SubagentAllowed || !credentialed {
			continue
		}
		out = append(out, usableModel{Row: row, Entry: entry, Caps: caps})
	}
	return out, nil
}

// modelPickGuidance tails every model-argument refusal: while the roster has a
// row to pick, list_usable_models is the honest pointer; with an empty roster
// the tool rides no request, so pointing at it would teach the model to call a
// tool it cannot see and the only honest guidance is omitting the argument. A
// store that cannot answer keeps the pointer — the roster is unknown, not
// known-empty.
func modelPickGuidance(ctx context.Context, fac Factory) string {
	usable, err := usableModels(ctx, fac)
	if err != nil || len(usable) > 0 {
		return "call list_usable_models, or omit model to use the conversation's model."
	}
	return "omit model to use the conversation's model."
}

// usableModelByID resolves one row id the way usableModels lists it, with the
// three refusal texts the model reads (语义 9): an unknown id, a row the
// switch does not allow, a row without credentials. The hand-off row resolves
// without the switch, exactly as it lists; so does the conversation's current
// row — the user's own choice for this conversation — so the pair never
// teaches the model an id the dispatch would refuse.
func usableModelByID(ctx context.Context, fac Factory, id string) (usableModel, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return usableModel{}, fmt.Errorf("no configured model has id %q; %s", id, modelPickGuidance(ctx, fac))
	}
	if fac.Owner == nil || fac.Owner.Deps == nil || fac.Owner.Deps.SessionStore == nil {
		return usableModel{}, fmt.Errorf("model store unavailable")
	}
	row, err := (&state.LLMModelStore{DB: fac.Owner.Deps.SessionStore.DB()}).Get(ctx, id)
	if err != nil {
		if errors.Is(err, state.ErrLLMModelNotFound) {
			// A hand-off id recorded against a pre-table configuration entry
			// never had a row: resolve it against the snapshot so the
			// hand-off the user made themselves still runs (语义 9).
			if handOffID := handOffModelID(ctx, fac); handOffID == id {
				if entry, ok := appcfg.ResolveModelRef(fac.appConfig(), fac.AgentName, id); ok && strings.TrimSpace(entry.Model) != "" {
					// The hand-off exception waives the switch, not the credential rule:
					// list_usable_models only lists rows that can actually be called, and a
					// dispatch must agree with it (语义 9).
					credentialed := strings.TrimSpace(entry.APIKey) != "" || appcfg.CredentialsBackedProvider(entry.Provider)
					if !credentialed {
						return usableModel{}, fmt.Errorf("model %q (provider/model) has no credentials; %s", llm.FormatProviderModel(entry.Provider, entry.Model), modelPickGuidance(ctx, fac))
					}
					return usableModel{Entry: entry, HandedOff: true}, nil
				}
			}
			return usableModel{}, fmt.Errorf("no configured model has id %q; %s", id, modelPickGuidance(ctx, fac))
		}
		return usableModel{}, err
	}
	entry, caps, err := configuredRow(row)
	if err != nil {
		return usableModel{}, err
	}
	credentialed := strings.TrimSpace(row.APIKey) != "" || appcfg.CredentialsBackedProvider(row.Provider)
	handedOff := strings.TrimSpace(row.ID) == handOffModelID(ctx, fac) && handOffModelID(ctx, fac) != ""
	isCurrent := false
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		isCurrent = strings.TrimSpace(row.ID) != "" && strings.TrimSpace(sel.ModelID) == strings.TrimSpace(row.ID)
	}
	if !handedOff && !isCurrent && !row.SubagentAllowed {
		return usableModel{}, fmt.Errorf("model %q (provider/model) is not one you may pick for subagents; %s", llm.FormatProviderModel(row.Provider, row.Model), modelPickGuidance(ctx, fac))
	}
	if !credentialed {
		return usableModel{}, fmt.Errorf("model %q (provider/model) has no credentials; %s", llm.FormatProviderModel(row.Provider, row.Model), modelPickGuidance(ctx, fac))
	}
	return usableModel{Row: row, Entry: entry, Caps: caps, HandedOff: handedOff}, nil
}

// dispatchEffortOrder mirrors turn.effortLevelOrder: the one order every
// effort picker draws its levels in. pkg/run cannot import pkg/turn (the
// package graph pins Layer 3's zero same-layer edges), so the order lives
// here too; TestSendableEffortLevelsMatchThePickerSetup pins the parity.
var dispatchEffortOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// orderedEffortLevels mirrors turn.OrderedEfforts: lower-case, de-duplicate,
// rank by dispatchEffortOrder, unknown levels after the known ones in their
// original relative order; no levels yields nil. The input is never modified.
func orderedEffortLevels(levels []string) []string {
	if len(levels) == 0 {
		return nil
	}
	rank := make(map[string]int, len(dispatchEffortOrder))
	for i, level := range dispatchEffortOrder {
		rank[level] = i
	}
	present := make(map[string]bool, len(levels))
	extra := make([]string, 0, len(levels))
	for _, level := range levels {
		level = strings.ToLower(strings.TrimSpace(level))
		if level == "" || present[level] {
			continue
		}
		present[level] = true
		if _, known := rank[level]; !known {
			extra = append(extra, level)
		}
	}
	out := make([]string, 0, len(present))
	for _, level := range dispatchEffortOrder {
		if present[level] {
			out = append(out, level)
		}
	}
	return append(out, extra...)
}

// sendableEffortLevels mirrors turn.SetupReasoningEfforts: order the levels,
// then keep only what the client this row speaks can put on the wire
// (opencode.ClientProtocol is the same decision pkg/run/config.go builds the
// client with). Google's generateContent carries no effort parameter;
// Anthropic's Messages client drops the levels AcceptsEffort rejects, none
// excepted: it is sent as no effort parameter at all.
func sendableEffortLevels(provider, model, apiPath string, levels []string) []string {
	levels = orderedEffortLevels(levels)
	switch opencode.ClientProtocol(provider, model, apiPath) {
	case opencode.ProtocolGoogle:
		return nil
	case opencode.ProtocolAnthropic:
		out := make([]string, 0, len(levels))
		for _, level := range levels {
			if level == "none" || anthropic.AcceptsEffort(level) {
				out = append(out, level)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return append([]string(nil), levels...)
}

// usableModelRawLevels is the row's level list before the protocol trim, merged
// the way the picker's lookup merges it (llm.applyModelOverride, owner
// 2026-11-16): the catalog's vendor levels are the single source when it
// documents discrete levels and the provider is not login-backed; the row's own
// CapEfforts only fill a gap the catalog leaves or override a login-backed
// provider. The live capability projection is read directly so a row added
// mid-turn — not yet in the installed override registry — still answers, but it
// never shadows the catalog's documented levels (a stale ["high"] must not hide
// the none/low/high/xhigh the model actually runs at).
func usableModelRawLevels(m usableModel) []string {
	var override llm.ModelOverride
	if m.Caps != nil {
		override = *m.Caps
	}
	levels, _ := llm.ReasoningEffortsWithOverride(m.Entry.Provider, m.Entry.Model, override)
	return levels
}

// usableModelEfforts is what list_usable_models reports: the levels this
// build can actually send for the row, in picker order.
func usableModelEfforts(m usableModel) []string {
	return sendableEffortLevels(m.Entry.Provider, m.Entry.Model, m.Entry.APIPath, usableModelRawLevels(m))
}

// handOffModelID names the row this conversation's approved hand-off recorded,
// from the session's mode state; "" when the conversation handed nothing off
// or the state cannot be read.
func handOffModelID(ctx context.Context, fac Factory) string {
	if fac.Owner == nil {
		return ""
	}
	sid := llm.AgentSessionIDFromContext(ctx)
	if strings.TrimSpace(sid) == "" {
		return ""
	}
	st, err := state.Get(fac.Owner.StateRoot(), sid)
	if err != nil || st.PlanHandOff == nil {
		return ""
	}
	return strings.TrimSpace(st.PlanHandOff.ModelID)
}

// currentSessionModelSelection answers which model this conversation's primary
// agent runs on: the selection the turn carries, else the session's own choice
// resolved the way every surface reads it (PrimaryModelStateForSession).
func currentSessionModelSelection(ctx context.Context, fac Factory) PrimaryModelState {
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		return sel
	}
	var store *state.SessionStore
	if fac.Owner != nil && fac.Owner.Deps != nil {
		store = fac.Owner.Deps.SessionStore
	}
	return PrimaryModelStateForSession(fac.Owner, store, llm.AgentSessionIDFromContext(ctx))
}

// subagentModelOverrideForRef resolves the model argument's row id into the
// pin a dispatch runs under: the row read live, its client entry and its
// version carried along, so this subagent's requests go to exactly this row
// even when it joined the table after this turn's configuration was adopted.
// An empty id is no statement — the zero override leaves the dispatch on its
// ordinary model chain. effort is the caller's reasoning_effort argument: the
// user's approval choices reach it through the prompt, never through session
// state (owner 2026-11-20); empty runs at the row's own default level. An
// effort without a model is a level for the conversation's own model: the
// dispatch pins the row the primary agent runs on and applies the level as
// given, unjudged — the caller asked for a thinking level, not for a model
// pick (owner 2026-11-20: first-call success over harness gatekeeping).
func subagentModelOverrideForRef(ctx context.Context, fac Factory, id, effort string) (SubagentModelOverride, error) {
	id = strings.TrimSpace(id)
	// The argument is free text from the model, not a picker value: judge it
	// in the canonical case the level lists and the wire params already use
	// (WithReasoningEffort lowercases), so "High" is the level "high".
	effort = strings.ToLower(strings.TrimSpace(effort))
	levelOnly := id == "" && effort != ""
	if levelOnly {
		sel := currentSessionModelSelection(ctx, fac)
		id = strings.TrimSpace(sel.ModelID)
		if id == "" {
			id = ModelIDForAgentModel(fac.appConfig(), fac.AgentName, sel.Provider, sel.Model)
		}
		if id == "" {
			// No row to read (a hand-built configuration names no ids): the
			// pair is the pin, resolved against the configuration the same
			// way an unpinned dispatch's model is.
			return SubagentModelOverride{
				Provider: strings.TrimSpace(sel.Provider),
				Model:    strings.TrimSpace(sel.Model),
				Effort:   effort,
			}, nil
		}
		// The defaulted row is the conversation's own choice: name it as the
		// selection this resolution sees, so the switch admits it exactly as
		// it admits the current row — the same assertion subagentRecordPin
		// makes for a persisted authorization. Nothing else reads it: the
		// caller's context is never this copy.
		ctx = WithSessionModelSelection(ctx, PrimaryModelState{ModelID: id})
	}
	if id == "" {
		return SubagentModelOverride{}, nil
	}
	usable, err := usableModelByID(ctx, fac, id)
	if err != nil {
		return SubagentModelOverride{}, err
	}
	// A switch-off row that resolved at all was admitted as the
	// conversation's current model — the only way past the switch for a
	// non-hand-off row — so record that authorization for the continuation.
	authorizedAsCurrent := !usable.HandedOff && !usable.Row.SubagentAllowed
	entry, caps := usable.Entry, usable.Caps
	if effort == "" {
		effort = appcfg.ReasoningEffort(entry.Params)
	} else if !levelOnly {
		if err := dispatchEffortRefused(entry, usable, effort); err != nil {
			return SubagentModelOverride{}, err
		}
	}
	return SubagentModelOverride{
		ModelID:  strings.TrimSpace(entry.ID),
		Provider: strings.TrimSpace(entry.Provider),
		Model:    strings.TrimSpace(entry.Model),
		Effort:   effort,
		Entry:    &entry,
		Version:  usable.Row.UpdatedAt,
		Caps:     caps,
		// The flag stands apart from the row's live data: it records how the
		// dispatch was admitted, not what the row is.
		AuthorizedAsCurrent: authorizedAsCurrent,
	}, nil
}

// dispatchEffortRefused judges one reasoning_effort argument with the same
// semantics the gateway's subagentLevelRefused applies to a saved config:
// the protocol check always runs; the membership check only when the row's
// level list is known and non-empty — a model this process knows no levels
// for is not judged, and guessing would refuse a level the client can send.
func dispatchEffortRefused(entry appcfg.AgentLLMProviderConfig, usable usableModel, effort string) error {
	display := llm.FormatProviderModel(entry.Provider, entry.Model)
	if len(sendableEffortLevels(entry.Provider, entry.Model, entry.APIPath, []string{effort})) == 0 {
		return fmt.Errorf("model %q (provider/model) cannot send thinking level %q on its protocol; omit reasoning_effort to run at the model's default thinking level.", display, effort)
	}
	if raw := usableModelRawLevels(usable); len(raw) > 0 {
		levels := sendableEffortLevels(entry.Provider, entry.Model, entry.APIPath, raw)
		if !slices.Contains(levels, effort) {
			return fmt.Errorf("model %q (provider/model) does not offer thinking level %q; it runs at: %s. Omit reasoning_effort to run at the model's default thinking level.", display, effort, strings.Join(levels, ", "))
		}
	}
	return nil
}

type subagentModelOverrideKey struct{}

// WithSubagentModelOverride pins the model for the run started under ctx. It
// applies to every LLM call that run makes, including the ones its own tool
// loop issues.
func WithSubagentModelOverride(ctx context.Context, override SubagentModelOverride) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !override.valid() {
		return ctx
	}
	return context.WithValue(ctx, subagentModelOverrideKey{}, override)
}

// SubagentModelOverrideFromContext reports the dispatch-time model override
// pinned on ctx, if any. It is the same fact the run's LLM chain routes on;
// surfaces and persistence read it to name the model a run actually uses.
func SubagentModelOverrideFromContext(ctx context.Context) (SubagentModelOverride, bool) {
	if ctx == nil {
		return SubagentModelOverride{}, false
	}
	override, ok := ctx.Value(subagentModelOverrideKey{}).(SubagentModelOverride)
	if !ok || !override.valid() {
		return SubagentModelOverride{}, false
	}
	return override, true
}

// subagentModelOverrideLLM routes a run pinned by WithSubagentModelOverride to
// that model's client. It sits above typedSubagentProviderLLM so an explicit
// per-run choice wins over the per-type provider configuration, and below the
// prompt and tool-filter wrappers so the subagent's system prompt and tool
// policy still apply on top of the substituted model.
type subagentModelOverrideLLM struct {
	inner llm.LLM
	build func(SubagentModelOverride) (llm.LLM, error)

	mu sync.Mutex
	// clients is keyed by model — and by the row's version when the pin
	// carries a live row. current is that key per model: the newest client a
	// model has, so an edited row replaces its own stale client instead of
	// leaving one behind per edit for the life of the runner.
	clients map[string]llm.LLM
	current map[string]string
}

func wrapSubagentModelOverrideLLM(inner llm.LLM, build func(SubagentModelOverride) (llm.LLM, error)) llm.LLM {
	if inner == nil || build == nil {
		return inner
	}
	return &subagentModelOverrideLLM{inner: inner, build: build, clients: map[string]llm.LLM{}, current: map[string]string{}}
}

func (w *subagentModelOverrideLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	override, ok := SubagentModelOverrideFromContext(ctx)
	if !ok {
		return w.inner.Execute(ctx, messages, tools)
	}
	client, err := w.clientFor(override)
	if err != nil {
		// The user picked this model on purpose. Silently answering with the
		// session's own model would return a "second opinion" from the model
		// that wrote the plan, so the run fails instead.
		return nil, err
	}
	return client.Execute(ctx, messages, tools)
}

// clientFor reuses one client per model for the life of the runner: a review is
// a whole agent run, and building a fresh HTTP client for every step of its
// tool loop would throw away connection reuse for no reason. The row id is
// part of the key: twin rows of one pair are different clients.
func (w *subagentModelOverrideLLM) clientFor(override SubagentModelOverride) (llm.LLM, error) {
	modelKey := strings.ToLower(strings.TrimSpace(override.ModelID) + "/" + strings.TrimSpace(override.Provider) + "/" + strings.TrimSpace(override.Model))
	key := modelKey
	// The effort a pin names is built into its client, so it is part of the
	// key: moving the level a model runs at must not keep the client the old
	// level was built into.
	if effort := strings.ToLower(strings.TrimSpace(override.Effort)); effort != "" {
		key += "/e" + effort
	}
	// A live row's client is keyed by its version too: the row can be edited
	// mid-run (new key, new endpoint, a new default effort), and the next
	// dispatch on it must build a new client rather than reuse the stale one.
	if override.Entry != nil {
		key += fmt.Sprintf("/v%d", override.Version)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if client, ok := w.clients[key]; ok && client != nil {
		return client, nil
	}
	client, err := w.build(override)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, fmt.Errorf("model %s is not configured for this session", subagentModelDisplay(override))
	}
	// One client per model. A runner lives as long as its conversation, and a
	// person who changes a row's settings a dozen times must not leave a dozen
	// clients behind: the version is in the key so an edit replaces the entry,
	// and this map is what says which entry the model's newest one is.
	if prev, ok := w.current[modelKey]; ok && prev != key {
		delete(w.clients, prev)
	}
	w.clients[key] = client
	w.current[modelKey] = key
	return client, nil
}

func subagentModelDisplay(override SubagentModelOverride) string {
	return llm.FormatProviderModelDisplay(override.Provider, override.Model)
}

// ConfiguredModelClient builds the client for one provider/model pair out of an
// agent's configured provider chain. The pair must be configured for that
// agent: a model the session holds no credentials for is an error, never a
// silent fallback to a different model — the user picked this one on purpose.
func ConfiguredModelClient(cfg *appcfg.Root, agentType, provider, model string) (llm.LLM, error) {
	return ConfiguredModelClientWithEffort(cfg, agentType, "", provider, model, "")
}

// ConfiguredModelClientWithEffort is ConfiguredModelClient with the reasoning
// effort the pin also names, overlaid the way a session's own selection
// overlays it, and with the configured row the pin names. modelID is empty for
// a pin recorded before ids existed, which resolves by provider+model. An
// empty effort leaves the effort the chain entry configures for that model in
// place: a pin that names only a model is a statement about the model, not
// about how hard it should think.
func ConfiguredModelClientWithEffort(cfg *appcfg.Root, agentType, modelID, provider, model, effort string) (llm.LLM, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("a model is required")
	}
	entry, err := resolveAgentProvider(cfg, agentType, modelSelector{id: modelID, provider: provider, model: model})
	if errors.Is(err, errModelNotConfigured) {
		return nil, fmt.Errorf("model %s is not configured for this session",
			subagentModelDisplay(SubagentModelOverride{Provider: provider, Model: model}))
	}
	if err != nil {
		return nil, err
	}
	if effort = strings.TrimSpace(effort); effort != "" {
		entry.Params = appcfg.WithReasoningEffort(entry.Params, effort)
	}
	return modelClientFromEntry(entry, "")
}

// subagentOverrideClient builds the client a pin's requests go through. A pin
// carrying its own entry — the model argument's live row, or a configured
// type's row read at dispatch (plan 304) — is built from that row, not from
// this turn's snapshot: the row may have been edited or added after the
// configuration was adopted. Every other pin resolves against the snapshot.
func (r *Runner) subagentOverrideClient(override SubagentModelOverride) (llm.LLM, error) {
	if override.Entry != nil {
		return modelClientFromEntry(*override.Entry, override.Effort)
	}
	return ConfiguredModelClientWithEffort(r.Config(), r.activeAgentNameForModel(), override.ModelID, override.Provider, override.Model, override.Effort)
}

// modelClientFromEntry builds the client for one resolved configuration
// entry. It is the tail every client builder shares: the snapshot path
// (ConfiguredModelClientWithEffort) resolves its entry first and lands here,
// and a live row the model argument named skips the snapshot entirely and
// starts here — a row added after this turn's configuration was adopted is
// dispatchable without waiting for the next adoption. effort overlays the
// entry's params the way a session's own selection overlays them.
func modelClientFromEntry(entry appcfg.AgentLLMProviderConfig, effort string) (llm.LLM, error) {
	if effort = strings.TrimSpace(effort); effort != "" {
		entry.Params = appcfg.WithReasoningEffort(entry.Params, effort)
	}
	chain := llmYAMLsFromResolved([]appcfg.AgentLLMProviderConfig{entry})
	if len(chain) == 0 || chain[0] == nil {
		return nil, fmt.Errorf("model %s is not configured for this session", subagentModelDisplay(SubagentModelOverride{Provider: entry.Provider, Model: entry.Model}))
	}
	return NewLLMFromYAML(chain[0])
}

// cancelPendingAction withdraws the approval request behind err. A fanout can
// only carry one gate to the surface, and an approval left pending would sit on
// the queue for a run that has already been cancelled.
func cancelPendingAction(fac Factory, err error) {
	fac.Owner.withdrawPendingAction(err, "the fanout that requested it was stopped at another approval")
}

// withdrawPendingAction cancels the approval request behind err, so a gate
// nobody is going to answer does not sit on the queue.
func (r *Runner) withdrawPendingAction(err error, reason string) {
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		return
	}
	actionID := strings.TrimSpace(rae.ActionID)
	if r == nil || r.Deps == nil || r.Actions == nil || actionID == "" {
		return
	}
	_, _ = r.Actions.Cancel(context.Background(), actionID, reason)
}

func factoryToolsState(fac Factory) *tool.State {
	if fac.Tools != nil {
		return fac.Tools
	}
	if fac.Owner != nil && fac.Owner.tools != nil {
		return fac.Owner.tools
	}
	return nil
}

// SubagentExecRequest is one subagent execution's dispatch: its input, the
// run it belongs to, and the sessions it runs in. It replaced a row of
// positional string parameters so a user's message can travel with the parts
// it was written with — an image the surface attached included — instead of
// as text alone.
type SubagentExecRequest struct {
	// Task is the input's text, as the dispatch always carried it.
	Task string
	// Parts is the input as parts (images included) when the surface sent
	// more than text; Task is its text. Empty for a dispatch the model made
	// from text alone.
	Parts []llm.ContentPart
	// SuperviseRunID continues an existing child run instead of starting a
	// new one; ParentRunID names the parent when no child run exists yet.
	SuperviseRunID string
	ParentRunID    string
	// SessionID is the conversation the subagent belongs to; WorkerSessionID
	// is the subagent's own.
	SessionID       string
	WorkerSessionID string
	SubagentType    string
	// Model is the model this execution was pinned to at dispatch, as its
	// record states it. The worker records its transcript under this value
	// instead of resolving a model again: an execution announced with one
	// model must not be written under another.
	Model string
}

type SubagentExecutor interface {
	RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error)

	// PersistSubagentTurn writes what one subagent execution produced into
	// the subagent's own worker session, exactly as a primary turn is
	// written: the rows of the run's message list the session does not hold
	// yet. Err is the execution's error; a failed or cancelled execution
	// writes the partial session it captured and answers the calls it
	// interrupted.
	PersistSubagentTurn(ctx context.Context, turn SubagentTurn)

	// SubagentExecutionStarting and SubagentExecutionEnded report one
	// execution of a subagent to whatever schedules its continuations. Every
	// execution goes through runSubagentExecution, so a start supersedes a
	// continuation the subagent was waiting on (the conversation moved on)
	// and an end arms a new one when the execution stopped on a usage limit.
	SubagentExecutionStarting(ctx context.Context, workerSessionID string)
	SubagentExecutionEnded(ctx context.Context, end SubagentExecutionEnd)
}

// SubagentExecutionEnd reports one finished subagent execution. The
// composition root translates it into whatever its scheduler takes; the
// surface the subagent's conversation belongs to is supplied there, since the
// engine has no reliable source for it on the execution's context.
type SubagentExecutionEnd struct {
	// ConversationSessionID is the conversation the subagent belongs to: the
	// session the continuation's lifecycle events are filed under.
	ConversationSessionID string
	// WorkerSessionID is the subagent's own session, which keys its
	// continuation.
	WorkerSessionID string
	// AgentKey is the subagent's roster key, carried on the events so the
	// surface draws the notice in that subagent's view.
	AgentKey string
	// RunID is the run this execution ran as.
	RunID string
	// Err is how the execution ended; nil when it succeeded.
	Err error
	// Output is the execution's final report, already budgeted (over-budget
	// reports carry the cut head and the path to the whole). The composition
	// root delivers it to the dispatching conversation when nobody awaited the
	// execution; an awaited one received it through the blocking tool already.
	Output string
	// AwaitedByDispatcher is true when a blocking call of the dispatching
	// agent was waiting for this execution (subagent_run, subagent_fanout,
	// subagent_continue). That agent receives the failure and owns the
	// continuation, so the scheduler arms none for the subagent itself.
	AwaitedByDispatcher bool
	// ExecutionID is the execution this end reports. It is the latch key for
	// "this report already reached the dispatcher as a peer message": a wait
	// that arrives after a delivery reads it back and omits the body instead of
	// repeating it (plan 338).
	ExecutionID string
	// DispatcherWaiting is true when a blocking call of the dispatcher already
	// covers this subagent at the moment the execution ended — a subagent_wait
	// blocked on it, or an awaited execution (subagent_continue) queued behind
	// it. That call receives the final record itself, and the queued one
	// carries this execution's report forward, so the automatic peer report
	// would be the same words twice, late and out of order. Unlike
	// AwaitedByDispatcher it carries no continuation ownership — a usage-limit
	// failure must still arm the subagent's own continuation.
	DispatcherWaiting bool
	// StoppedByUser is true when a person manually stopped this subagent
	// (roster x, subagent view's second Ctrl+C, or the surface's stop control),
	// rather than subagent_close or a parent-turn cancellation. Unlike other
	// cancellations, a non-awaited execution's stop is reported to the
	// dispatcher so it never calls subagent_close for a subagent already gone.
	StoppedByUser bool
}

// SubagentTurn is what one subagent execution produced, handed to the
// composition root for persistence into the subagent's own worker session.
// The execution's own view of the conversation — the same list the
// orchestration loop assembled — is what gets written, so a continuation
// rebuilds the exact context this execution had.
type SubagentTurn struct {
	// WorkerSessionID is the session the execution ran in: the one its
	// dispatch birthed for it.
	WorkerSessionID string
	// RunID is the supervised run of this execution; the rows it writes are
	// bound to it, and the run's clock is stamped from Started.
	RunID string
	// Model names the model the execution ran on, the way the primary
	// session's rows do — a dispatch-time override wins, then a typed
	// subagent's own provider chain, then the conversation's model.
	Model string
	// Result is the finished execution's result. Nil when Err is set.
	Result *agent.Result
	// Partial is the session the execution captured up to its failure or
	// cancellation. Empty on success, where Result.Session carries
	// everything.
	Partial []llm.Message
	// Err is the execution's outcome: nil for finished, an approval-gate
	// error while the run is parked (nothing is written), anything else for
	// failed or cancelled.
	Err error
	// Started is when the execution began. A zero value reads as "the whole
	// window is unknown"; the store stamps what it can.
	Started time.Time
}

// PlanReviewSubagentType is the built-in definition the plan reviewer runs as.
// It is reserved, never offered in the subagent_run enum: the reviewer is
// dispatched by the exit-plan approval, not by the model.
const PlanReviewSubagentType = "plan-reviewer"

// PlanReviewApprovalFunc is called when the review run suspends on a tool
// approval. It must resolve the pending action and return the context to resume
// with — carrying the approved action id and the resume state — or an error to
// abort the review. Returning an error leaves the run cancelled and reported.
//
// It is an alias of the general seam every subagent's approvals travel on, so
// the plan reviewer and a model-dispatched subagent are resolved by one
// implementation on the surface side rather than two.
type PlanReviewApprovalFunc = tool.SubagentApprovalHook

// PlanReviewApprovalBudget bounds how many tool approvals one review may ask the
// user for. A review that needs more than this is not reviewing any more.
const PlanReviewApprovalBudget = SubagentApprovalBudget

// RunPlanReviewSubagent dispatches the plan reviewer through dispatchSubagent,
// the same path the subagent tools use: history entry, live registry handle,
// the spawn/end notifications the agent roster is built from, and a context
// tagged with the roster key so the surface routes the reviewer's assistant
// text, reasoning and tool frames into that agent's own view.
//
// What differs from a model-dispatched subagent is only who asks for it and
// which model answers: the approval overlay asks, and override pins the model
// the user picked. Everything the UI keys off — roster row, per-agent screen,
// cancel-by-row — therefore behaves exactly as it does for subagent_run.
func (r *Runner) RunPlanReviewSubagent(
	ctx context.Context, task string, override SubagentModelOverride, approve PlanReviewApprovalFunc,
) (string, error) {
	if r == nil {
		return "", fmt.Errorf("plan review requires a runner")
	}
	if r.SubagentExecutor == nil {
		return "", fmt.Errorf("plan review requires the in-process subagent executor")
	}
	// The override is pinned before the dispatch — not inside the run
	// callback — so the execution's own record reads it from the context it
	// derives from: the history entry and the spawned event name the model
	// the user picked, the way they name the dispatch's tool-use id. Every
	// context below (the prepared execution's, the reviewer's calls) derives
	// from this one, so the pinning reaches the whole run.
	ctx = WithSubagentModelOverride(ctx, override)
	scope := r.planReviewWriteScope(ctx)
	if scope != nil {
		ctx = tool.WithReviewWriteScope(ctx, scope)
		defer scope.Release()
	}
	task = planReviewTask(task, scope)
	// agents.defaults.enable_subagent governs the subagents the model may
	// spawn; the reviewer is dispatched only because the user asked for it
	// from the approval overlay, so that switch does not apply here.
	_, output, err := dispatchSubagent(ctx, r.subagentFactory(), subagentDispatch{
		taskID:  newSubagentTaskID(),
		title:   "Plan review",
		task:    task,
		subtype: PlanReviewSubagentType,
		// The reviewer is a reserved definition, absent from the enum the model
		// sees, so it resolves against every built-in rather than the public set.
		resolve: agent.ResolveSubtype,
		run: func(_ context.Context, fac Factory, prep preparedSubagent) (string, error) {
			return r.runPlanReviewAcrossApprovals(subagentExecContext(prep), fac, prep, approve)
		},
	})
	if err != nil {
		return "", err
	}
	return output, nil
}

// ContinuePlanReviewSubagent runs one more round of a previous plan review in
// the same reviewer subagent's conversation (语义 6): the model, roster key
// and worker session come from the record, so the reviewer investigates the
// revision with its earlier review already in context instead of starting
// over. This entry point is the approval overlay's review-again round: it
// carries the round's write scope and approval hook and announces the review
// as it runs, and it accepts nothing but a plan-reviewer record. The model's
// own subagent_continue accepts a reviewer record too — it continues on the
// record's own worktree and scratch brief without opening a new review round
// (no PlanReviewStarted), so the overlay's LastPlanReview reads undisturbed.
//
// The write scope and the workspace brief follow the fresh review's rules
// (RunPlanReviewSubagent): a coding conversation's reviewer gets a new
// scratch directory and worktree for the round, named in the task's tail.
func (r *Runner) ContinuePlanReviewSubagent(
	ctx context.Context, taskID, task string, approve PlanReviewApprovalFunc,
) (string, error) {
	if r == nil {
		return "", fmt.Errorf("plan review requires a runner")
	}
	if r.SubagentExecutor == nil {
		return "", fmt.Errorf("plan review requires the in-process subagent executor")
	}
	record, ok, err := lookupSubagentRecord(r.subagentFactory().subagentScopeRoot(), ctx, &SubagentLookupInput{TaskID: strings.TrimSpace(taskID)})
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("the previous plan review is no longer available")
	}
	if strings.TrimSpace(record.AgentType) != PlanReviewSubagentType {
		return "", fmt.Errorf("subagent_type %q is not a plan review", strings.TrimSpace(record.AgentType))
	}
	if record.Status == agent.StatusRunning {
		return "", fmt.Errorf("the previous plan review is still running")
	}
	scope := r.planReviewWriteScope(ctx)
	if scope != nil {
		ctx = tool.WithReviewWriteScope(ctx, scope)
		defer scope.Release()
	}
	task = planReviewTask(task, scope)
	// No model override here: the round runs on the model the record carries,
	// which is the reviewer the user picked the first time.
	_, out, err := continueSubagentRecord(ctx, r.subagentFactory(), record, task, nil, approve)
	if err != nil {
		return "", err
	}
	return out, nil
}

// planReviewWriteScope prepares the reproduction workspace a coding
// conversation's plan reviewer works in: its own scratch directory and a git
// worktree under the repository's .worktrees. Office and batch reviews get none
// (no scratch brief); they are unconfined and read-only by prompt guidance. A
// scope that cannot be prepared is logged and the review runs without a scratch
// brief rather than not at all.
func (r *Runner) planReviewWriteScope(ctx context.Context) *tool.ReviewWriteScope {
	if r.ProjectType() != state.ProjectTypeCoding {
		return nil
	}
	root, err := tool.WorkingDir(ctx)
	if err == nil {
		var scope *tool.ReviewWriteScope
		if scope, err = tool.PrepareReviewWriteScope(ctx, root); err == nil {
			return scope
		}
	}
	slog.WarnContext(ctx, "plan review has no scratch brief: write scope unavailable", "error", err)
	return nil
}

// planReviewTask appends the review's workspace brief to the task: the brief
// names the scratch directory and worktree this round may write in, and its
// rules are in the coding reviewer's system prompt.
//
// The text is trimmed exactly as the worker trims it before it stores and
// sends it (pkg/process/worker_cli.go:104/121).
func planReviewTask(task string, scope *tool.ReviewWriteScope) string {
	task = strings.TrimSpace(task)
	if scope != nil {
		task += planReviewWorkspaceBrief(scope)
	}
	return task
}

// planReviewWorkspaceBrief names the paths of one review's write scope. The
// rules for using them are in the coding reviewer's system prompt; only the
// paths change from review to review.
func planReviewWorkspaceBrief(scope *tool.ReviewWriteScope) string {
	var b strings.Builder
	b.WriteString("\n\n## Your reproduction workspace\n\nScratch directory: ")
	b.WriteString(scope.Scratch())
	if worktree := scope.Worktree(); worktree != "" {
		fmt.Fprintf(&b, "\nWorktree directory: %s\nTo change any file freely, create a worktree there: git worktree add --detach %s HEAD", worktree, worktree)
	} else {
		b.WriteString("\nNo git worktree is available for this review.")
	}
	return b.String()
}

// runGoalEvaluator dispatches a goal's check as a subagent of the turn working
// toward it, and returns the check's final answer. It is dispatched the way
// the subagent_run tool dispatches one — on the roster, with a view of its own,
// its tool approvals answered in place — except that it is reserved (absent
// from the enum the model sees) and runs whether or not the model may spawn
// subagents, because the user asked for it with /goal.
func (r *Runner) runGoalEvaluator(ctx context.Context, task string) (output, agentID string, err error) {
	if r.SubagentExecutor == nil {
		return "", "", fmt.Errorf("the Goal Evaluator requires the in-process subagent executor")
	}
	prep, output, err := dispatchSubagent(ctx, r.subagentFactory(), subagentDispatch{
		taskID:  newSubagentTaskID(),
		title:   "Goal Evaluator",
		task:    task,
		subtype: GoalEvaluatorSubagentType,
		resolve: agent.ResolveSubtype,
		run: func(runCtx context.Context, fac Factory, prep preparedSubagent) (string, error) {
			approve := tool.SubagentApprovalHookFromContext(runCtx, factoryToolsState(fac))
			// Blocking dispatch: the goal loop reads the verdict from this call
			// and owns what follows it (same as execGeneralSubagent).
			return runSubagentExecution(withSubagentAwaited(subagentExecContext(prep)), fac, prep.entry, "", func(execCtx context.Context) (string, error) {
				return runAcrossApprovals(execCtx, approve, prep.superviseRunID, "Goal Evaluator",
					func(attemptCtx context.Context, superviseRunID string) (string, error) {
						return executeSubagent(
							attemptCtx, fac, prep.entry, prep.task, nil, superviseRunID, prep.parentRunID,
							prep.sessionID, prep.workerSessionID, prep.subagentType,
						)
					})
			})
		},
	})
	return output, subagentRosterKey(prep.entry), err
}

// runPlanReviewAcrossApprovals keeps the review run alive across its own tool approvals.
// The reviewer investigates the repository, so it hits the same gates any agent
// hits; the plan approval that started it is off screen while it runs, so its
// request can be put to the user in that place and the run resumed with the
// answer. A reviewer is never refused a tool for lack of an approval path.
func (r *Runner) runPlanReviewAcrossApprovals(
	ctx context.Context, fac Factory, prep preparedSubagent, approve PlanReviewApprovalFunc,
) (string, error) {
	// Blocking dispatch: the approval that asked for the review reads it from
	// this call, so it receives the report and owns what follows (same as
	// execGeneralSubagent).
	return runSubagentExecution(withSubagentAwaited(ctx), fac, prep.entry, "", func(execCtx context.Context) (string, error) {
		return runAcrossApprovals(execCtx, approve, prep.superviseRunID, "plan review",
			func(runCtx context.Context, superviseRunID string) (string, error) {
				return executeSubagent(
					runCtx, fac, prep.entry, prep.task, nil, superviseRunID, prep.parentRunID,
					prep.sessionID, prep.workerSessionID, prep.subagentType,
				)
			})
	})
}
