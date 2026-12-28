// Tool runtime state: registry, context values, forks, and path helpers.
package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/invopop/jsonschema"
)

const (
	StepKindToolStarted           = event.RunEventToolStarted
	StepKindToolOutputDelta       = event.RunEventToolOutputDelta
	StepKindToolCompleted         = event.RunEventToolCompleted
	StepKindToolParallelStarted   = "tool_parallel_started"
	StepKindToolParallelCompleted = "tool_parallel_completed"
)

type ReadState struct {
	AbsPath   string
	ModTime   time.Time
	Size      int64
	SHA256Hex string
	ReadAt    time.Time
	TouchKind string
}

type ToolResultSpill struct {
	SessionID     string    `json:"session_id,omitempty"`
	RunID         string    `json:"run_id,omitempty"`
	ToolName      string    `json:"tool_name,omitempty"`
	CallID        string    `json:"call_id,omitempty"`
	Path          string    `json:"path,omitempty"`
	OriginalBytes int       `json:"original_bytes,omitempty"`
	OmittedBytes  int       `json:"omitted_bytes,omitempty"`
	TotalLines    int       `json:"total_lines,omitempty"`
	CreatedAt     time.Time `json:"created_at_utc,omitempty"`
}

type ContextTimelineEntry struct {
	Kind          string    `json:"kind,omitempty"`
	SessionID     string    `json:"session_id,omitempty"`
	RunID         string    `json:"run_id,omitempty"`
	CreatedAt     time.Time `json:"created_at_utc,omitempty"`
	Trigger       string    `json:"trigger,omitempty"`
	Strategy      string    `json:"strategy,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	BoundaryID    string    `json:"boundary_id,omitempty"`
	ReplacedItems int       `json:"replaced_items,omitempty"`
	WindowNumber  int       `json:"window_number,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	SummarySource string    `json:"summary_source,omitempty"`
	TokensBefore  int       `json:"tokens_before,omitempty"`
	TokensAfter   int       `json:"tokens_after,omitempty"`
	Reactive      bool      `json:"reactive,omitempty"`
	ToolName      string    `json:"tool_name,omitempty"`
	CallID        string    `json:"call_id,omitempty"`
	Path          string    `json:"path,omitempty"`
	OriginalBytes int       `json:"original_bytes,omitempty"`
	OmittedBytes  int       `json:"omitted_bytes,omitempty"`
	TotalLines    int       `json:"total_lines,omitempty"`
}

// FileChangeRecorder records a file tool's write so "rewind to before a
// message" (pkg/turn) and the workbench's changed-files list can find it. The
// runner injects the session store's implementation in Load; a state with no
// recorder records nothing.
type FileChangeRecorder interface {
	RecordFileChange(ctx context.Context, c state.FileChange) error
}

// ReadStateStore is where a read baseline outlives the process that took it.
// A conversation resumed in a new process has no in-memory read states, and
// without these two calls the file it read before the resume owes a fresh read
// before every edit — so the state persists a whole-file read and looks the
// baseline back up when an edit asks what this conversation has seen.
//
// It is a narrow interface, not the session store itself: pkg/tool needs
// exactly these two calls, and *state.SessionStore is one implementation of
// them.
type ReadStateStore interface {
	SaveFileReadState(ctx context.Context, in state.FileReadState) error
	FileReadStateForSession(ctx context.Context, sessionID, path string) (state.FileReadState, bool, error)
}

type State struct {
	mu                  sync.Mutex
	readFiles           map[string]ReadState
	toolMetas           map[string]event.ToolMeta
	loadedSkills        map[string]LoadedSkill
	skillDraftResolve   SkillDraftResolver
	contextShots        map[string]json.RawMessage
	toolSpills          map[string][]ToolResultSpill
	sessionSpills       map[string][]ToolResultSpill
	sessionRuntimeModes map[string]runtimeSessionMode
	// toolMiddlewares wrap every tool this state registers. They belong to the
	// runtime that built them, which is why they are here and not in a package
	// variable every runtime in the process would share.
	toolMiddlewares              []llm.ToolMiddleware
	inProgressTools              map[string]struct{}
	roots                        []string
	confinedRoot                 string
	primaryHomeRoot              string
	approvedWrites               map[string]time.Time
	primaryWorkspaceRoot         string
	siblingPrimaryWorkspaceRoots []string
	denyRead                     []string
	allowRead                    []string
	additionalReadRoots          []string
	allowWrite                   []string
	denyReadPatterns             []safety.FileSystemPermissionPath
	readPolicyCWD                string
	historyDir                   string
	toolResultDir                string
	fileChangeRecorder           FileChangeRecorder
	readStateStore               ReadStateStore
	runtimeValues                map[string]any
	// processes is this state's background processes (plans/358): the handles
	// the process tool owns, so its runner's teardown can kill what is left.
	processes            *processRegistry
	processStateRoot     string
	actionHook           func(ctx context.Context, kind string, payload any) (actionID string, ok bool, err error)
	planProvenanceHook   func(ctx context.Context, absPath string)
	subagentApprovalHook SubagentApprovalHook
	inlineApprovalHook   InlineApprovalHook
	stepHook             func(ctx context.Context, evt StepEvent)
	readObservers        map[string]func(ctx context.Context, absPath string, content []byte)
	// imageInputGate answers whether this session's model may be handed
	// pixels. It is nil unless a runtime installs one; a nil gate allows
	// every image (see ImageInputRefusal).
	imageInputGate func(ctx context.Context) string
}

// runtimeSessionMode is a mode transition a tool performed during a run, held
// only until that run ends. See State.SetRuntimeSessionMode.
type runtimeSessionMode struct {
	mode     string
	planPath string
	runID    string
}

type ctxKey string

const (
	ctxKeyRunID               ctxKey = "forebrain_run_id"
	ctxKeyConversationSession ctxKey = "forebrain_conversation_session_id"
	ctxKeyApprovedActionID    ctxKey = "forebrain_approved_action_id"
	ctxKeyMode                ctxKey = "forebrain_mode"
	ctxKeyAllowedPlanPath     ctxKey = "forebrain_allowed_plan_path"
	// ctxKeySubagentRun marks every context a subagent execution runs under,
	// regardless of kind (fork, typed, custom). It is the structural fact the
	// subagent-tool guards key on: only the primary agent may dispatch or
	// manage subagents, one level deep, ever.
	ctxKeySubagentRun          ctxKey = "forebrain_subagent_run"
	ctxKeyForkChild            ctxKey = "forebrain_subagent_fork_child"
	ctxKeySubagentType         ctxKey = "forebrain_subagent_type"
	ctxKeySubagentPolicy       ctxKey = "forebrain_subagent_tool_policy"
	ctxKeySubagentDefSrc       ctxKey = "forebrain_subagent_definition_source"
	ctxKeyReviewWriteScope     ctxKey = "forebrain_review_write_scope"
	ctxKeyProjectRoot          ctxKey = "forebrain_project_root"
	ctxKeyProjectType          ctxKey = "forebrain_project_type"
	ctxKeyTaskWorkspace        ctxKey = "forebrain_task_workspace"
	ctxKeyIsolatedWorktree     ctxKey = "forebrain_isolated_worktree"
	ctxKeyTaskContext          ctxKey = "forebrain_task_context"
	ctxKeyWorkspaceRoot        ctxKey = "forebrain_workspace_root"
	ctxKeyProjectKey           ctxKey = "forebrain_project_key"
	ctxKeyToolUseID            ctxKey = "forebrain_tool_use_id"
	ctxKeyToolStepID           ctxKey = "forebrain_tool_step_id"
	ctxKeyToolStepStartedAt    ctxKey = "forebrain_tool_step_started_at"
	ctxKeyTurnAnchorMessageID  ctxKey = "forebrain_turn_anchor_message_id"
	ctxKeyPolicyApproved       ctxKey = "forebrain_policy_approved"
	ctxKeySandboxBypass        ctxKey = "forebrain_sandbox_bypass_approved"
	ctxKeyHookAgentID          ctxKey = "forebrain_hook_agent_id"
	ctxKeyHookTranscript       ctxKey = "forebrain_hook_transcript_path"
	ctxKeySystemAddendum       ctxKey = "forebrain_system_addendum"
	ctxKeyToolCompletion       ctxKey = "forebrain_tool_completion_capture"
	ctxKeyRequestPermDeny      ctxKey = "forebrain_request_permissions_denied"
	ctxKeyPolicyApprovalReason ctxKey = "forebrain_policy_approval_reason_capture"
	ctxKeyStepHook             ctxKey = "forebrain_step_hook"
	ctxKeySubagentApprovalHook ctxKey = "forebrain_subagent_approval_hook"
	ctxKeyInlineApprovalHook   ctxKey = "forebrain_inline_approval_hook"
	ctxKeyApprovalSlotHolder   ctxKey = "forebrain_approval_slot_holder"
)

type StepEvent struct {
	Kind            string         `json:"kind"`
	StepID          string         `json:"step_id,omitempty"`
	ToolName        string         `json:"tool_name,omitempty"`
	ToolDescription string         `json:"tool_description,omitempty"`
	Input           map[string]any `json:"input,omitempty"`
	Output          map[string]any `json:"output,omitempty"`
	Error           string         `json:"error,omitempty"`
	ActionID        string         `json:"action_id,omitempty"`
	ActionKind      string         `json:"action_kind,omitempty"`
	Duration        time.Duration  `json:"duration,omitempty"`
	// StartedAt is when the call began executing. The code that dispatches a
	// call stamps it on the call's lifecycle events and hands it to the handler
	// through WithToolStepStartedAt, so a surface that only sees a later event
	// — an output delta, a replay — can still say how long the call has been
	// running.
	StartedAt  time.Time                 `json:"started_at,omitzero"`
	PlanUpdate *event.PlanUpdatedPayload `json:"plan_update,omitempty"`
	SuppressUI bool                      `json:"suppress_ui,omitempty"`
	// RetainAsHistory marks a completed execution attempt that must remain in
	// the transcript when another lifecycle event reuses the same StepID. Shell
	// commands use this when a sandboxed attempt finishes before an approval-gated
	// retry starts.
	RetainAsHistory bool `json:"retain_as_history,omitempty"`
	// Attempt numbers an execution that finished before the logical call did:
	// 1 for the first such attempt, 0 for the call's own completion. It is what
	// separates a preserved attempt's event identity from the completion that
	// supersedes it, both of which report the same StepID.
	Attempt         int  `json:"attempt,omitempty"`
	ExternalContext bool `json:"external_context,omitempty"`
	// SkillName, SkillPath and Category identify a step that loads a skill:
	// the model's own load — the skill tool, or a read_file of a loaded skill's
	// root SKILL.md — or an explicit user invocation preloaded by the runner.
	// They are display metadata; the file contents still travel through the
	// ordinary tool result, and skill activation bodies never ride on the event.
	SkillName string `json:"skill_name,omitempty"`
	SkillPath string `json:"skill_path,omitempty"`
	Category  string `json:"category,omitempty"`
	// Origin records which chain produced the skill step ("explicit" for a
	// user-selected skill, "llm-load" for one the model loaded itself). It is
	// audit metadata: it is projected into the canonical event payload and the
	// run ledger, never into ToolMeta, and no rendering layer may read it.
	Origin string `json:"origin,omitempty"`
	// Denied marks the completion of a call the user refused. The call never
	// ran: the runtime answered it with a denial result, and this event is
	// that answer's card - status "denied", body DeniedToolDisplayBody - so a
	// surface that only sees events draws exactly what the persisted row
	// replays.
	Denied bool `json:"denied,omitempty"`
	// DenyFeedback is the user's own words from that refusal, if any. It stays
	// empty for user_interaction: an ask's only refusal is "Chat about this",
	// whose reason is the engine's clarify text for the model and rides in the
	// denial result's content alone, never on the card.
	DenyFeedback string `json:"deny_feedback,omitempty"`
	// Canceled marks a call that ended because the run was stopped, not
	// because it failed: the executor reports the stop as its error, and this
	// flag is what tells a surface the difference. It is display-only — the
	// error text stays on the event for the audit and for the model.
	Canceled bool `json:"canceled,omitempty"`
}

type ToolCompletionPayload struct {
	Output     map[string]any `json:"output,omitempty"`
	Error      string         `json:"error,omitempty"`
	ActionID   string         `json:"action_id,omitempty"`
	ActionKind string         `json:"action_kind,omitempty"`
	Duration   time.Duration  `json:"duration,omitempty"`
}

type toolCompletionCapture struct {
	payload  *ToolCompletionPayload
	attempts []ToolCompletionPayload
}

func WithRunID(ctx context.Context, runID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyRunID, runID)
}

func RunIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyRunID).(string)
	return v
}

// WithConversationSessionID records the user-visible conversation separately
// from a subagent's worker transcript session. Permission grants and action
// ownership use this identity; model history continues to use
// llm.AgentSessionIDFromContext.
func WithConversationSessionID(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyConversationSession, strings.TrimSpace(sessionID))
}

func ConversationSessionIDFromContext(ctx context.Context) string {
	if ctx != nil {
		if value, _ := ctx.Value(ctxKeyConversationSession).(string); strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
}

// PlanSessionIDFromContext names the conversation whose plan files a call
// reads and writes. Plans belong to the user-visible conversation, not to a
// subagent's worker transcript: a subagent that inherits plan mode works in
// its parent conversation's plan directory, so the parent's exit_plan_mode
// sees what it wrote. Every plan directory derived from a context goes
// through here.
func PlanSessionIDFromContext(ctx context.Context) string {
	return ConversationSessionIDFromContext(ctx)
}

func WithApprovedActionID(ctx context.Context, actionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyApprovedActionID, actionID)
}

func ApprovedActionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyApprovedActionID).(string)
	return v
}

func WithMode(ctx context.Context, mode string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyMode, strings.TrimSpace(mode))
}

func ModeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyMode).(string)
	return strings.TrimSpace(v)
}

func WithSystemAddendum(ctx context.Context, s string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySystemAddendum, s)
}

func SystemAddendumFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeySystemAddendum).(string)
	return v
}

// SetRuntimeSessionMode records a mode transition made by a tool mid-run
// (enter_plan_mode / exit_plan_mode) together with the plan directory that
// belongs to it, so the remaining tool calls of that run observe the new mode
// instead of the one the context was built with at run start.
//
// The record is scoped to the run that made the change. Once the run ends, the
// persisted mode store — read into the context by sessionctx at the start of
// every run — is authoritative again. Without that scoping the in-memory value
// outlives its run and shadows every later switch made from the UI, a slash
// command, or the gateway (which all write only the mode store): a session
// switched back to plan mode would still be treated as agent mode, silently
// dropping the plan-mode write policy, and vice versa.
func (s *State) SetRuntimeSessionMode(ctx context.Context, sessionID, mode, planPath string) {
	if s == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	mode = strings.TrimSpace(mode)
	if sessionID == "" || mode == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionRuntimeModes == nil {
		s.sessionRuntimeModes = make(map[string]runtimeSessionMode)
	}
	s.sessionRuntimeModes[sessionID] = runtimeSessionMode{
		mode:     mode,
		planPath: strings.TrimSpace(planPath),
		runID:    RunIDFromContext(ctx),
	}
}

func (s *State) ContextWithRuntimeSessionMode(ctx context.Context) context.Context {
	if s == nil {
		return ctx
	}
	// Runtime mode is part of the executing agent's session state (like todos
	// and intermediate notes), not a permission grant shared by a conversation.
	sessionID := llm.AgentSessionIDFromContext(ctx)
	if sessionID == "" {
		return ctx
	}
	s.mu.Lock()
	entry, ok := s.sessionRuntimeModes[sessionID]
	s.mu.Unlock()
	// Only the run that made the transition may be corrected by it; see
	// SetRuntimeSessionMode.
	if !ok || entry.mode == "" || entry.runID != RunIDFromContext(ctx) {
		return ctx
	}
	ctx = WithMode(ctx, entry.mode)
	// The plan directory stays writable after the mode transition too: leaving
	// plan mode is where the agent starts implementing, and it must still be
	// able to write the implementation record back into the plan file.
	if entry.planPath != "" {
		ctx = WithAllowedPlanPath(ctx, entry.planPath)
	}
	return ctx
}

func WithAllowedPlanPath(ctx context.Context, absPlanPath string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyAllowedPlanPath, strings.TrimSpace(absPlanPath))
}

func WithProjectKey(ctx context.Context, projectKey string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyProjectKey, strings.TrimSpace(projectKey))
}

func ProjectKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyProjectKey).(string)
	return strings.TrimSpace(v)
}

func AllowedPlanPathFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyAllowedPlanPath).(string)
	return strings.TrimSpace(v)
}

func WithForkChild(ctx context.Context, on bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyForkChild, on)
}

func IsForkChildFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeyForkChild).(bool)
	return v
}

// WithSubagentRun tags a context as a subagent execution's own: set once in
// subagentExecContext for every agent kind, so "is this run a subagent" is one
// structural fact instead of a per-kind (or per-type) enumeration. The
// subagent-tool guards, the tool-list filters and GuardTool all key on it — a
// subagent may never dispatch or manage subagents of its own.
func WithSubagentRun(ctx context.Context, on bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySubagentRun, on)
}

// IsSubagentRunFromContext reports whether ctx belongs to a subagent execution
// (fork child, typed, or custom). The primary agent's own context returns
// false; that is the only context the subagent_* tools answer to.
func IsSubagentRunFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeySubagentRun).(bool)
	return v
}

func WithSubagentType(ctx context.Context, subagentType string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySubagentType, strings.ToLower(strings.TrimSpace(subagentType)))
}

func SubagentTypeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeySubagentType).(string)
	return strings.TrimSpace(v)
}

// SubagentToolPolicy is a custom subagent's tool policy, carried on its run's
// context. A built-in type's policy stays the static table in
// typedSubagentDisallowedTools, so a context without a policy behaves exactly
// as before custom subagents existed.
type SubagentToolPolicy struct {
	// Mode is config.SubagentToolsReadOnly, SubagentToolsEdit or
	// SubagentToolsPick.
	Mode string
	// Allowed is the chosen tool set when Mode is pick.
	Allowed map[string]struct{}
}

func WithSubagentToolPolicy(ctx context.Context, p SubagentToolPolicy) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySubagentPolicy, p)
}

func SubagentToolPolicyFromContext(ctx context.Context) (SubagentToolPolicy, bool) {
	if ctx == nil {
		return SubagentToolPolicy{}, false
	}
	p, ok := ctx.Value(ctxKeySubagentPolicy).(SubagentToolPolicy)
	return p, ok
}

// SubagentDefinitionSourceCustom is the definition source of a subagent a
// primary agent defines in its own configuration. Its tool policy is that
// configuration, carried on the run's context (see SubagentToolPolicy); no
// static table says anything about its name.
const SubagentDefinitionSourceCustom = "custom"

// CustomSubagentPolicyMissing reports a typed run whose definition is custom
// but whose tool policy never reached the context. Such a run is not a
// built-in the static table describes and not a custom one the policy
// describes: nothing says what it may call, so it may call nothing. Every entry
// point rebuilds the policy from the agent's configuration, which is exactly
// what is gone when the definition has been deleted; this is the net under any
// entry point that forgets to check first.
func CustomSubagentPolicyMissing(ctx context.Context) bool {
	if SubagentTypeFromContext(ctx) == "" || SubagentDefinitionSourceFromContext(ctx) != SubagentDefinitionSourceCustom {
		return false
	}
	_, ok := SubagentToolPolicyFromContext(ctx)
	return !ok
}

// Blocks reports whether this policy keeps the named tool from ever being
// called. Every mode refuses subagent_*: a subagent that could dispatch
// subagents turns one delegated task into an unbounded tree of them.
func (p SubagentToolPolicy) Blocks(toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if strings.HasPrefix(name, "subagent_") {
		return true
	}
	// Talking to the agent that dispatched this subagent is structural, not a
	// capability anyone configures: the dispatcher is the only one the worker
	// can address, and a worker that could not report back would leave its
	// dispatcher waiting on a task it can no longer ask about. So the peer_*
	// pair is never blocked, in any mode.
	if isPeerToolName(name) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.Mode)) {
	case appcfg.SubagentToolsReadOnly:
		return name == "write_file" || name == "edit_file"
	case appcfg.SubagentToolsPick:
		_, ok := p.Allowed[name]
		return !ok
	default:
		return false
	}
}

// SubagentBlocksFileWrites reports whether the run in ctx may not write files
// at all: the policy a custom subagent carries on its context, else the static
// table for its built-in type.
//
// It is TypedSubagentBlocksFileWrites for a run whose policy is configuration
// rather than a type name, and the two questions it answers — does this worker
// inherit the parent's plan mode, and may it be granted write access — are
// asked by readers that hold only the context.
func SubagentBlocksFileWrites(ctx context.Context) bool {
	if policy, ok := SubagentToolPolicyFromContext(ctx); ok {
		return policy.Blocks("write_file") && policy.Blocks("edit_file")
	}
	return TypedSubagentBlocksFileWrites(SubagentTypeFromContext(ctx))
}

func WithSubagentDefinitionSource(ctx context.Context, source string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySubagentDefSrc, strings.ToLower(strings.TrimSpace(source)))
}

func SubagentDefinitionSourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeySubagentDefSrc).(string)
	return strings.TrimSpace(v)
}

func WithProjectRoot(ctx context.Context, root string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyProjectRoot, strings.TrimSpace(root))
}

func ProjectRootFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyProjectRoot).(string)
	return strings.TrimSpace(v)
}

// WithProjectType records the conversation's project type on a turn's context
// (state.ProjectTypeOffice/Coding/Batch) for the process-wide hooks that do not
// know which runner serves the turn.
func WithProjectType(ctx context.Context, projectType string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyProjectType, strings.TrimSpace(projectType))
}

// ProjectTypeFromContext is the type WithProjectType recorded, "" when none.
func ProjectTypeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyProjectType).(string)
	return strings.TrimSpace(v)
}

// WithTaskWorkspace records a batch execution's task workspace. WorkingDir
// prefers it over the project root, so every tool of the turn runs there while
// the project root stays the turn's identity: FOREBRAIN.md, trust and the
// permission roots are still resolved from the project, never from this
// subdirectory.
func WithTaskWorkspace(ctx context.Context, dir string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyTaskWorkspace, strings.TrimSpace(dir))
}

// TaskWorkspaceFromContext is the task workspace WithTaskWorkspace recorded,
// "" when the turn is not a batch execution.
func TaskWorkspaceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyTaskWorkspace).(string)
	return strings.TrimSpace(v)
}

// WithIsolatedWorktree records the git worktree this run was dispatched into
// (owner 2026-11-10): its file tools resolve paths there and may write nowhere
// else, and the shell sandbox keeps its writes there too. It is NOT a task
// workspace: an isolated run still asks for approvals, so it must not reach
// the batch turn's unattended rule.
func WithIsolatedWorktree(ctx context.Context, dir string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyIsolatedWorktree, strings.TrimSpace(dir))
}

// IsolatedWorktreeFromContext is the worktree WithIsolatedWorktree recorded,
// "" for a run that works where its conversation does.
func IsolatedWorktreeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyIsolatedWorktree).(string)
	return strings.TrimSpace(v)
}

// WithTaskContext records the task context paragraph a batch turn's
// environment carries (task id, execution, workspace, input files). The rules
// hook wraps it in its own tag when it builds the turn's addendum.
func WithTaskContext(ctx context.Context, text string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyTaskContext, text)
}

// TaskContextFromContext is the task context WithTaskContext recorded, "" when
// the turn carries none.
func TaskContextFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyTaskContext).(string)
	return v
}

// WorkingDir is the directory a turn's tools act in: the git worktree a
// dispatched subagent was isolated into, else the batch execution's task
// workspace when the turn runs one, else the session's project root that the
// runner put on the context at the turn's entry. A context without any of them
// (a test, a command run outside any turn) falls back to the process
// directory. The result is absolute and cleaned.
func WorkingDir(ctx context.Context) (string, error) {
	if dir := IsolatedWorktreeFromContext(ctx); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return filepath.Clean(abs), nil
		}
		return filepath.Clean(dir), nil
	}
	if ws := TaskWorkspaceFromContext(ctx); ws != "" {
		if abs, err := filepath.Abs(ws); err == nil {
			return filepath.Clean(abs), nil
		}
		return filepath.Clean(ws), nil
	}
	if root := strings.TrimSpace(ProjectRootFromContext(ctx)); root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			return filepath.Clean(abs), nil
		}
		return filepath.Clean(root), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(wd); err == nil {
		return filepath.Clean(abs), nil
	}
	return filepath.Clean(wd), nil
}

// ResolvePath resolves p against the turn's WorkingDir. An absolute p is
// cleaned; a relative p is joined to the WorkingDir. It replaces filepath.Abs
// on a path the model supplied, which would otherwise resolve against the
// process directory rather than the session's project root.
func ResolvePath(ctx context.Context, p string) (string, error) {
	p = strings.TrimSpace(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	wd, err := WorkingDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, p), nil
}

func WithWorkspaceRoot(ctx context.Context, root string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyWorkspaceRoot, strings.TrimSpace(root))
}

func WorkspaceRootFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyWorkspaceRoot).(string)
	return strings.TrimSpace(v)
}

func WithToolUseID(ctx context.Context, toolUseID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyToolUseID, strings.TrimSpace(toolUseID))
}

func ToolUseIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyToolUseID).(string)
	return strings.TrimSpace(v)
}

func WithToolStepID(ctx context.Context, stepID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyToolStepID, strings.TrimSpace(stepID))
}

func ToolStepIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyToolStepID).(string)
	return strings.TrimSpace(v)
}

// WithToolStepStartedAt records when the call running under ctx began
// executing, so the events its handler emits while it runs (output deltas)
// carry the same StartedAt as the call's started event. The time belongs to
// the call, not to its StepID: step ids are provider-issued and are not unique
// across sessions sharing one process.
func WithToolStepStartedAt(ctx context.Context, startedAt time.Time) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyToolStepStartedAt, startedAt)
}

// ToolStepStartedAtFromContext returns the start recorded by
// WithToolStepStartedAt, or the zero time when the call has none.
func ToolStepStartedAtFromContext(ctx context.Context) time.Time {
	if ctx == nil {
		return time.Time{}
	}
	v, _ := ctx.Value(ctxKeyToolStepStartedAt).(time.Time)
	return v
}

// WithToolCompletionCapture opens the slot one tool call reports its own
// result through. Every call gets its own slot, including a call that runs
// inside another call's context.
//
// Reusing an existing slot when one was already in the context looked
// harmless — the orchestration layer is the only caller, and it opens one per
// tool call — but a subagent's whole run executes inside the parent's
// subagent_run call, so every tool the child ran found the parent's slot and
// shared it. Whatever the child ran last and captured (a shell command, say)
// stayed in that slot, and the next child tool that captures nothing of its
// own — intermediate_tool, session_todo — adopted it as its result: reading
// back saved notes returned a shell's exit_code/stdout map with no notes in
// it, so the card said there were none. The parent's own subagent_run result
// was overwritten by its child's last tool the same way.
func WithToolCompletionCapture(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyToolCompletion, &toolCompletionCapture{})
}

func CaptureToolCompletion(ctx context.Context, payload ToolCompletionPayload) {
	if ctx == nil {
		return
	}
	cap, _ := ctx.Value(ctxKeyToolCompletion).(*toolCompletionCapture)
	if cap == nil {
		return
	}
	cp := ToolCompletionPayload{
		Output:     cloneToolCompletionOutput(payload.Output),
		Error:      strings.TrimSpace(payload.Error),
		ActionID:   strings.TrimSpace(payload.ActionID),
		ActionKind: strings.TrimSpace(payload.ActionKind),
		Duration:   payload.Duration,
	}
	cap.payload = &cp
}

// CaptureToolAttempt records an execution that completed before the tool's
// logical call reached its final state. The orchestration layer emits these
// attempts immediately before the ordinary completion event, allowing the TUI
// to retain a sandbox-denied attempt while the same call waits for approval and
// is later replayed outside the sandbox.
func CaptureToolAttempt(ctx context.Context, payload ToolCompletionPayload) {
	if ctx == nil {
		return
	}
	cap, _ := ctx.Value(ctxKeyToolCompletion).(*toolCompletionCapture)
	if cap == nil {
		return
	}
	cap.attempts = append(cap.attempts, ToolCompletionPayload{
		Output:     cloneToolCompletionOutput(payload.Output),
		Error:      strings.TrimSpace(payload.Error),
		ActionID:   strings.TrimSpace(payload.ActionID),
		ActionKind: strings.TrimSpace(payload.ActionKind),
		Duration:   payload.Duration,
	})
}

// CaptureToolOutput hands a call's structured result to the completion slot.
// It is the one road a structured result takes out of a tool: the orchestration
// layer prefers it over the handler's return value, so a surface reads the
// facts as the map the tool built instead of re-parsing JSON text.
//
// One rule, two exits: a tool whose result is a structured object captures it
// here (present_files — its rows are the card); a tool whose result is text
// returns that text, which the layer wraps as {"output": <text>}. Text never
// gets pushed through here to be unwrapped later: a text result may legitimately
// look like JSON (a shell's stdout, an MCP result, a stored file), and a reader
// that splits it by shape would empty it.
func CaptureToolOutput(ctx context.Context, output map[string]any) {
	CaptureToolCompletion(ctx, ToolCompletionPayload{Output: output})
}

func CaptureToolError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	CaptureToolCompletion(ctx, ToolCompletionPayload{Error: err.Error()})
}

func CaptureToolRequiresAction(ctx context.Context, actionID, actionKind string, output map[string]any) {
	CaptureToolCompletion(ctx, ToolCompletionPayload{
		Output:     output,
		ActionID:   actionID,
		ActionKind: actionKind,
	})
}

func ToolCompletionFromContext(ctx context.Context) (ToolCompletionPayload, bool) {
	if ctx == nil {
		return ToolCompletionPayload{}, false
	}
	cap, _ := ctx.Value(ctxKeyToolCompletion).(*toolCompletionCapture)
	if cap == nil || cap.payload == nil {
		return ToolCompletionPayload{}, false
	}
	cp := *cap.payload
	cp.Output = cloneToolCompletionOutput(cp.Output)
	return cp, true
}

func ToolAttemptsFromContext(ctx context.Context) []ToolCompletionPayload {
	if ctx == nil {
		return nil
	}
	cap, _ := ctx.Value(ctxKeyToolCompletion).(*toolCompletionCapture)
	if cap == nil || len(cap.attempts) == 0 {
		return nil
	}
	out := make([]ToolCompletionPayload, 0, len(cap.attempts))
	for _, attempt := range cap.attempts {
		attempt.Output = cloneToolCompletionOutput(attempt.Output)
		out = append(out, attempt)
	}
	return out
}

func cloneToolCompletionOutput(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// WithPolicyApproved marks a tool call that has passed the unified permission
// middleware. PreToolUse hooks may rewrite or block a call, but cannot
// authorize it.
func WithPolicyApproved(ctx context.Context, on bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyPolicyApproved, on)
}

func PolicyApprovedFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeyPolicyApproved).(bool)
	return v
}

// WithRequestPermissionsDenied carries a policy-level empty-grant decision to
// request_permissions without turning it into a generic tool execution error.
func WithRequestPermissionsDenied(ctx context.Context, reason string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyRequestPermDeny, strings.TrimSpace(reason))
}

func RequestPermissionsDeniedFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	reason, ok := ctx.Value(ctxKeyRequestPermDeny).(string)
	return strings.TrimSpace(reason), ok
}

// policyApprovalReasonCapture records why a tool call was exempted from
// interactive approval so user-facing surfaces can explain auto-approvals.
// The permission middleware and the approval action hook run inside the tool
// invocation and cannot mutate the caller's context, so they write into this
// shared capture installed by the orchestration layer.
//
// The writer (permission middleware / action hook) and the reader (the tool
// body) can run on different goroutines for parallel tool batches, so the
// field is mutex-guarded.
type policyApprovalReasonCapture struct {
	mu     sync.Mutex
	reason string
}

func (c *policyApprovalReasonCapture) set(reason string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.reason = reason
	c.mu.Unlock()
}

func (c *policyApprovalReasonCapture) get() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.reason)
}

// WithPolicyApprovalReasonCapture installs a mutable capture that records the
// human-readable reason a tool call was auto-approved (exempt from an
// interactive approval prompt). Installing it twice returns the same capture.
func WithPolicyApprovalReasonCapture(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(ctxKeyPolicyApprovalReason).(*policyApprovalReasonCapture); ok {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyPolicyApprovalReason, &policyApprovalReasonCapture{})
}

// CapturePolicyApprovalReason records the human-readable reason a tool call
// was approved without an interactive approval prompt. It is a no-op when no
// capture is installed on the context or the reason is empty.
func CapturePolicyApprovalReason(ctx context.Context, reason string) {
	reason = strings.TrimSpace(reason)
	if ctx == nil || reason == "" {
		return
	}
	capture, _ := ctx.Value(ctxKeyPolicyApprovalReason).(*policyApprovalReasonCapture)
	capture.set(reason)
}

// PolicyApprovalReasonFromContext returns the captured auto-approval reason,
// or an empty string when nothing was captured.
func PolicyApprovalReasonFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	capture, _ := ctx.Value(ctxKeyPolicyApprovalReason).(*policyApprovalReasonCapture)
	return capture.get()
}

func WithSandboxBypassApproved(ctx context.Context, on bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySandboxBypass, on)
}

func SandboxBypassApprovedFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeySandboxBypass).(bool)
	return v
}

func WithHookAgentID(ctx context.Context, agentID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyHookAgentID, strings.TrimSpace(agentID))
}

func HookAgentIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyHookAgentID).(string)
	return strings.TrimSpace(v)
}

func HookTranscriptPathFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyHookTranscript).(string)
	return strings.TrimSpace(v)
}

// GuardWrite refuses the writes no approval can repair, which are the dispatch
// boundaries: a run isolated into a git worktree may work in its worktree and
// nowhere else, and a batch task may write only the workspace it was given. Both
// are contracts a dispatch was made under, so no approval widens them.
//
// Plan mode is deliberately not one of them: it is a phase the model honors by
// instruction, and its file tools write under the session's ordinary sandbox and
// approval policy (owner ruling 2026-11-30).
//
// Everything else a write can run into — agent metadata directories, FOREBRAIN_HOME,
// git”'s execution surfaces, a loaded skill”'s own files — is a question for the
// user rather than a wall, asked by the resolution path before this guard runs:
// see ProtectedWriteReason.
func (s *State) GuardWrite(ctx context.Context, absPath string) error {
	// Operator-approved persistent rules carry effective sandbox bypass, so no
	// tool may ever write their backing files — hard refusal, never a prompt.
	if home := s.PrimaryHome(); home != "" {
		rulesDir := safety.OperatorRulesDir(home)
		if PathWithinRoot(absPath, rulesDir) {
			return fmt.Errorf("operator permission rules in %s are managed by forebrain and cannot be written by tools", rulesDir)
		}
	}
	// A subagent dispatched into a worktree works there and nowhere else
	// (owner 2026-11-10): the isolation is the dispatch contract, so no
	// approval can widen it. pathWithinWorkspace is the same symlink-resolving
	// containment the batch rule below uses.
	if root := IsolatedWorktreeFromContext(ctx); root != "" && !pathWithinWorkspace(absPath, root) {
		return fmt.Errorf("worktree subagent: writes are confined to its worktree %s", root)
	}
	// A batch task's write set is the directory it was given, and nobody is
	// there to approve an exception (plans/150). The symlink resolution in
	// pathWithinWorkspace is what stops a link from carrying the write out of
	// it.
	if ws := strings.TrimSpace(TaskWorkspaceFromContext(ctx)); ws != "" && !pathWithinWorkspace(absPath, ws) {
		return fmt.Errorf("batch task: writes are confined to the task workspace %s", ws)
	}
	return nil
}

// pathWithinWorkspace reports whether absPath lands inside the batch task's
// directory, after resolving both sides: a symlink inside the workspace is a
// write outside it. PathWithinRoot normalizes through EvalSymlinks (and through
// the deepest existing parent when the target does not exist yet).
func pathWithinWorkspace(absPath, workspace string) bool {
	return PathWithinRoot(absPath, workspace)
}

// ProtectedWriteReason returns the one sentence the approval prompt shows for a
// write to a protected path, and "" when the write is an ordinary one.
//
// These paths were refusals once. A model that writes to any of them can
// rewrite the instructions it is about to be given, which is worth stopping
// for — but stopping for it means asking the user, not deciding for them: a
// refusal leaves the user unable to change a file they genuinely need to
// change, through the agent they are talking to. So each of these raises the
// approval overlay, and the sentence below is what it has to explain.
func (s *State) ProtectedWriteReason(ctx context.Context, absPath string) string {
	if isSanctionedPlanWrite(ctx, absPath) {
		return ""
	}
	clean := filepath.Clean(strings.TrimSpace(absPath))
	switch {
	case IsProtectedMetadataPath(absPath):
		return "Writing " + clean + " changes agent configuration and skills this project loads its instructions from."
	// FOREBRAIN_HOME by its real path, not by the name it happens to carry. The
	// default home is ~/.forebrain, which the check above already catches, but a
	// home relocated with --home or FOREBRAIN_HOME carries no such segment and
	// holds exactly the same skills, settings and agent state.
	case s.PathInsidePrimaryHome(absPath):
		return "Writing " + clean + " changes forebrain'''s own settings, state or skills under FOREBRAIN_HOME."
	case IsGitExecutionSurfacePath(absPath):
		return "Writing " + clean + " changes something git executes, so it runs on this machine the next time anyone runs git."
	}
	return ""
}

// isSanctionedPlanWrite reports whether absPath targets the plan region the
// context marks writable. The allowed plan region is a dedicated plan
// directory: permit any regular file directly inside it (the LLM may author new
// plan files with semantic names there) and reject the directory itself,
// sub-directories, and traversal outside it. Keep an exact-match fallback for
// any caller that still pins a single plan file path.
//
// The region is a place, not a spelling. A home reached through a symlinked
// ancestor names the plan directory two ways (macOS's /var and /private/var),
// and a model may write through either, so both sides are compared by the
// directory they really are. Only the file's parent is resolved, never the file
// itself: a write lands as an entry of that directory (atomicWrite renames into
// it), so the parent is what decides where the plan file ends up.
func isSanctionedPlanWrite(ctx context.Context, absPath string) bool {
	allowed := strings.TrimSpace(AllowedPlanPathFromContext(ctx))
	if allowed == "" || strings.TrimSpace(absPath) == "" {
		return false
	}
	cleanAbs := filepath.Clean(absPath)
	cleanAllowed := filepath.Clean(allowed)
	if isWithinDir(cleanAbs, cleanAllowed) || cleanAbs == cleanAllowed {
		return true
	}
	realTarget := filepath.Join(normalizeRootPath(filepath.Dir(cleanAbs)), filepath.Base(cleanAbs))
	return isWithinDir(realTarget, normalizeRootPath(cleanAllowed))
}

// protectedMetadataDirNames are the directories no tool may write into. They
// are exactly the places agent configuration and project skills live: forebrain
// loads skills out of .forebrain, .agents, .claude, and .codex, so a model that
// could write there could rewrite the instructions it is about to be given.
//
// These four are a naming convention a checkout carries, so a name is the only
// thing that identifies them. FOREBRAIN_HOME is not one of them even though the
// default home is spelled ".forebrain": it is a single known location, guarded by
// its real path in GuardWrite, so relocating it with --home keeps the guard.
//
// ".git" is deliberately absent: a project's repository metadata is an ordinary
// part of the workspace and follows the same read/write rules as the rest of
// its files. The two places git executes from are held back separately, by
// IsGitExecutionSurfacePath.
var protectedMetadataDirNames = map[string]struct{}{
	".agents":    {},
	".forebrain": {},
	".claude":    {},
	".codex":     {},
}

// IsGitExecutionSurfacePath reports whether path is one of the places git turns
// into a command: the hook scripts it runs on ordinary operations, the config
// files whose keys name a program (core.pager, core.sshCommand, core.hooksPath,
// filter.*.clean, alias.*), and the submodule repositories under .git/modules
// that carry their own copy of both. A payload written there executes on the
// host the next time anyone runs git, outside the sandbox and without an
// approval, which is why these survive as the one part of .git that is not
// ordinary workspace state. Everything else under .git — index locks, refs,
// objects, logs — is writable like any other project file.
func IsGitExecutionSurfacePath(path string) bool {
	segments := pathSegments(path)
	for i, segment := range segments {
		if segment != ".git" {
			continue
		}
		rest := segments[i+1:]
		for j, part := range rest {
			switch part {
			case "hooks", "modules":
				return true
			case "config", "config.worktree":
				if j == len(rest)-1 {
					return true
				}
			}
		}
	}
	return false
}

// pathSegments splits a filesystem path into its components, dropping the
// volume name so a Windows path compares the same way as a POSIX one.
func pathSegments(path string) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	clean = strings.TrimPrefix(clean, filepath.VolumeName(clean))
	return strings.FieldsFunc(clean, func(r rune) bool {
		return r == '/' || r == '\\'
	})
}

func IsProtectedMetadataPath(path string) bool {
	for _, part := range pathSegments(path) {
		if _, protected := protectedMetadataDirNames[part]; protected {
			return true
		}
	}
	return false
}

// isWithinDir reports whether absPath is a regular file located directly
// inside dir (one level deep, no subdirectories, no ".." traversal — a
// sibling whose *name* starts with ".." is not traversal). dir and absPath
// must already be filepath.Clean'd.
func isWithinDir(absPath, dir string) bool {
	if absPath == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, absPath)
	if err != nil {
		return false
	}
	if rel == "." || rel == "" {
		return false // the directory itself
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) ||
		strings.ContainsRune(rel, os.PathSeparator) {
		return false // escapes the dir or reaches into a subdirectory
	}
	return true
}

func NewState(allowedRoots ...string) *State {
	s := &State{
		readFiles:       make(map[string]ReadState),
		toolMetas:       make(map[string]event.ToolMeta),
		loadedSkills:    make(map[string]LoadedSkill),
		contextShots:    make(map[string]json.RawMessage),
		toolSpills:      make(map[string][]ToolResultSpill),
		sessionSpills:   make(map[string][]ToolResultSpill),
		inProgressTools: make(map[string]struct{}),
		runtimeValues:   make(map[string]any),
	}
	for _, r := range allowedRoots {
		r = filepath.Clean(r)
		if r == "" {
			continue
		}
		s.roots = append(s.roots, r)
	}
	return s
}

func (s *State) SetRuntimeValue(key string, value any) {
	if s == nil {
		return
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtimeValues == nil {
		s.runtimeValues = make(map[string]any)
	}
	s.runtimeValues[key] = value
}

func (s *State) RuntimeValue(key string) any {
	if s == nil {
		return nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtimeValues == nil {
		return nil
	}
	return s.runtimeValues[key]
}

func (s *State) SetContextSnapshot(sessionID string, snapshot any) error {
	if s == nil {
		return fmt.Errorf("nil state")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return fmt.Errorf("session id required")
	}
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contextShots[sid] = json.RawMessage(b)
	return nil
}

func (s *State) GetContextSnapshot(sessionID string) (json.RawMessage, bool) {
	if s == nil {
		return nil, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.contextShots[sid]
	if !ok {
		return nil, false
	}
	out := make(json.RawMessage, len(v))
	copy(out, v)
	return out, true
}

// GetContextSnapshotForRun is the session's snapshot with the run's context
// timeline folded in. Compactions are the conversation's own record of them,
// oldest first, as the session's event log holds them: the state only knows
// what this process saw, and a compaction is a fact about the conversation.
func (s *State) GetContextSnapshotForRun(sessionID, runID string, compactions []event.ContextCompactedPayload) (json.RawMessage, bool) {
	raw, ok := s.GetContextSnapshot(sessionID)
	if !ok || len(raw) == 0 {
		return raw, ok
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw, ok
	}
	compacts := trimContextCompactions(compactions, 16)
	for i := 0; i < len(compacts)/2; i++ {
		j := len(compacts) - 1 - i
		compacts[i], compacts[j] = compacts[j], compacts[i]
	}
	spills := s.ToolResultSpills(sessionID, runID)
	if len(spills) > 0 {
		obj["tool_result_spills"] = spills
	}
	timeline := buildContextTimeline(compacts, spills)
	if len(timeline) > 0 {
		obj["context_timeline"] = timeline
	}
	attribution := BuildTokenAttribution(compacts, spills)
	if attribution != (TokenAttribution{}) {
		obj["token_attribution"] = attribution
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return raw, ok
	}
	return json.RawMessage(b), true
}

func (s *State) ClearContextSnapshot(sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.contextShots, sid)
}

// approvedWriteTTL is how long a write authorization stays valid. The value it
// gates is consumed within one tool call — approve an edit, then the read the
// edit still owes happens seconds later — so the horizon only has to clear any
// turn; anything past it is not a grant the user is still standing behind.
const approvedWriteTTL = time.Hour

// SessionIDs reports every session this state holds session-keyed data for.
//
// The maps are the only place that knows which conversations ever ran through
// this runtime, which is why the cleanup reads them rather than some registry:
// a session the state has never heard of has nothing to collect.
func (s *State) SessionIDs() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.sessionSpills)+len(s.contextShots))
	seen := make(map[string]struct{}, cap(out))
	// Every session-keyed map is collected here, in one place: a map added to
	// the struct has to be added to exactly this list to be cleaned, which is
	// the one convention that keeps the next map from quietly opting out.
	for sid := range s.contextShots {
		seen[sid] = struct{}{}
	}
	for sid := range s.sessionSpills {
		seen[sid] = struct{}{}
	}
	for sid := range s.sessionRuntimeModes {
		seen[sid] = struct{}{}
	}
	for sid := range seen {
		if sid = strings.TrimSpace(sid); sid != "" {
			out = append(out, sid)
		}
	}
	sort.Strings(out)
	return out
}

// DropSessions removes every session-keyed entry for the given ids, and the
// run-keyed spill buckets that belong to them. It is the cleanup half of the
// state's session lifecycle: the caller decides when a conversation is over
// (the pool, from the session row's quietness) and this makes the state forget
// it. Idempotent, and an id the state never heard of is a no-op.
func (s *State) DropSessions(sessionIDs []string) int {
	if s == nil || len(sessionIDs) == 0 {
		return 0
	}
	drop := make(map[string]struct{}, len(sessionIDs))
	for _, sid := range sessionIDs {
		if sid = strings.TrimSpace(sid); sid != "" {
			drop[sid] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := 0
	for sid := range drop {
		before := false
		if _, ok := s.contextShots[sid]; ok {
			delete(s.contextShots, sid)
			before = true
		}
		if _, ok := s.sessionSpills[sid]; ok {
			delete(s.sessionSpills, sid)
			before = true
		}
		if _, ok := s.sessionRuntimeModes[sid]; ok {
			delete(s.sessionRuntimeModes, sid)
			before = true
		}
		if before {
			dropped++
		}
	}
	// Run-keyed spill buckets carry the session they ran in, so the runs of a
	// dropped conversation go with it; the run map of a live session keeps its
	// buckets.
	for rid, spills := range s.toolSpills {
		if len(spills) == 0 {
			continue
		}
		if _, ok := drop[spills[len(spills)-1].SessionID]; ok {
			delete(s.toolSpills, rid)
		}
	}
	return dropped
}

// TrimRunKeyed drops run-keyed spill buckets whose newest entry is older than
// maxAge, and write authorizations older than their TTL.
//
// Runs are supposed to end their spills; a run that
// failed mid-flight never does, and without a bound those buckets are the
// run-shaped version of the same leak. Age is read from the entries themselves
// — each carries a timestamp — so no bookkeeping of run order is needed.
func (s *State) TrimRunKeyed(maxAge time.Duration) int {
	if s == nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := 0
	for rid, spills := range s.toolSpills {
		if len(spills) == 0 {
			delete(s.toolSpills, rid)
			dropped++
			continue
		}
		// Newest last: a bucket whose latest spill is fresh stays, however old
		// its first one is.
		if spills[len(spills)-1].CreatedAt.Before(cutoff) {
			delete(s.toolSpills, rid)
			dropped++
		}
	}
	for path, granted := range s.approvedWrites {
		if time.Since(granted) > approvedWriteTTL {
			delete(s.approvedWrites, path)
			dropped++
		}
	}
	return dropped
}

// TrimStaleReadStates drops file-read baselines older than maxAge.
//
// A baseline exists to catch "the file changed since the agent last read it"
// on the next write. Losing one costs a re-read before that write — the safe
// direction — while keeping baselines for files the runtime will never touch
// again costs memory for the life of the process, which on a long-lived
// gateway is exactly the leak this trims.
func (s *State) TrimStaleReadStates(maxAge time.Duration) int {
	if s == nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := 0
	for path, st := range s.readFiles {
		if st.ReadAt.Before(cutoff) {
			delete(s.readFiles, path)
			dropped++
		}
	}
	return dropped
}

func (s *State) RecordToolResultSpill(spill ToolResultSpill) {
	if s == nil {
		return
	}
	runID := strings.TrimSpace(spill.RunID)
	sessionID := strings.TrimSpace(spill.SessionID)
	path := strings.TrimSpace(spill.Path)
	if runID == "" && sessionID == "" || path == "" {
		return
	}
	spill.RunID = runID
	spill.SessionID = sessionID
	spill.ToolName = strings.TrimSpace(spill.ToolName)
	spill.CallID = strings.TrimSpace(spill.CallID)
	spill.Path = filepath.Clean(path)
	if spill.CreatedAt.IsZero() {
		spill.CreatedAt = time.Now().UTC()
	} else {
		spill.CreatedAt = spill.CreatedAt.UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolSpills == nil {
		s.toolSpills = make(map[string][]ToolResultSpill)
	}
	if s.sessionSpills == nil {
		s.sessionSpills = make(map[string][]ToolResultSpill)
	}
	if runID != "" {
		s.toolSpills[runID] = trimToolResultSpills(append(s.toolSpills[runID], spill), 64)
	}
	if sessionID != "" {
		s.sessionSpills[sessionID] = trimToolResultSpills(append(s.sessionSpills[sessionID], spill), 64)
	}
}

func (s *State) ToolResultSpills(sessionID, runID string) []ToolResultSpill {
	if s == nil {
		return nil
	}
	rid := strings.TrimSpace(runID)
	sid := strings.TrimSpace(sessionID)
	if rid == "" && sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.toolSpills[rid]
	if len(in) == 0 && sid != "" {
		in = s.sessionSpills[sid]
	}
	if len(in) == 0 {
		return nil
	}
	out := trimToolResultSpills(in, 16)
	for i := 0; i < len(out)/2; i++ {
		j := len(out) - 1 - i
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func trimToolResultSpills(in []ToolResultSpill, limit int) []ToolResultSpill {
	if limit <= 0 || len(in) <= limit {
		out := make([]ToolResultSpill, len(in))
		copy(out, in)
		return out
	}
	out := make([]ToolResultSpill, limit)
	copy(out, in[len(in)-limit:])
	return out
}

func trimContextCompactions(in []event.ContextCompactedPayload, limit int) []event.ContextCompactedPayload {
	if limit <= 0 || len(in) <= limit {
		out := make([]event.ContextCompactedPayload, len(in))
		copy(out, in)
		return out
	}
	out := make([]event.ContextCompactedPayload, limit)
	copy(out, in[len(in)-limit:])
	return out
}

func buildContextTimeline(compacts []event.ContextCompactedPayload, spills []ToolResultSpill) []ContextTimelineEntry {
	out := buildContextTimelineEntries(compacts, spills)
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

type TokenAttribution struct {
	CheckpointTokens    int `json:"checkpoint_tokens,omitempty"`
	ToolReferenceTokens int `json:"tool_reference_tokens,omitempty"`
	FreedTokens         int `json:"freed_tokens,omitempty"`
}

func BuildTokenAttribution(compacts []event.ContextCompactedPayload, spills []ToolResultSpill) TokenAttribution {
	return buildTokenAttribution(compacts, spills)
}

func buildContextTimelineEntries(compacts []event.ContextCompactedPayload, spills []ToolResultSpill) []ContextTimelineEntry {
	out := make([]ContextTimelineEntry, 0, len(compacts)+len(spills))
	for _, item := range compacts {
		out = append(out, ContextTimelineEntry{
			Kind:          "compact",
			CreatedAt:     parseRFC3339(item.CreatedAtUTC),
			Trigger:       strings.TrimSpace(item.Trigger),
			Reason:        strings.TrimSpace(item.Reason),
			BoundaryID:    strings.TrimSpace(item.BoundaryID),
			ReplacedItems: item.ReplacedItems,
			WindowNumber:  item.WindowNumber,
			Summary:       strings.TrimSpace(item.Summary),
			Strategy:      strings.TrimSpace(item.Strategy),
			SummarySource: strings.TrimSpace(item.SummarySource),
			TokensBefore:  item.TokensBefore,
			TokensAfter:   item.TokensAfter,
			Reactive:      item.Reactive,
		})
	}
	for _, item := range spills {
		out = append(out, ContextTimelineEntry{
			Kind:          "tool_result_spill",
			SessionID:     strings.TrimSpace(item.SessionID),
			RunID:         strings.TrimSpace(item.RunID),
			CreatedAt:     item.CreatedAt,
			ToolName:      strings.TrimSpace(item.ToolName),
			CallID:        strings.TrimSpace(item.CallID),
			Path:          strings.TrimSpace(item.Path),
			OriginalBytes: item.OriginalBytes,
			OmittedBytes:  item.OmittedBytes,
			TotalLines:    item.TotalLines,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		left := out[i].CreatedAt
		right := out[j].CreatedAt
		if left.Equal(right) {
			if out[i].Kind == out[j].Kind {
				return i < j
			}
			return out[i].Kind < out[j].Kind
		}
		if left.IsZero() {
			return false
		}
		if right.IsZero() {
			return true
		}
		return left.After(right)
	})
	return out
}

func buildTokenAttribution(compacts []event.ContextCompactedPayload, spills []ToolResultSpill) TokenAttribution {
	attribution := TokenAttribution{}
	for _, item := range compacts {
		attribution.CheckpointTokens += estimateTokens(item.Summary)
	}
	for _, spill := range spills {
		attribution.ToolReferenceTokens += estimateTokens(spill.Path)
	}
	if freed := maxCompactTokenDelta(compacts); freed > 0 {
		attribution.FreedTokens = freed
	}
	return attribution
}

func maxCompactTokenDelta(compacts []event.ContextCompactedPayload) int {
	best := 0
	for _, item := range compacts {
		if item.TokensBefore <= 0 || item.TokensAfter < 0 {
			continue
		}
		if delta := item.TokensBefore - item.TokensAfter; delta > best {
			best = delta
		}
	}
	return best
}

func parseRFC3339(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return ts.UTC()
}

func estimateTokens(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	return int(math.Max(1, math.Ceil(float64(len(text))/4.0)))
}

func (s *State) RegisterToolMeta(meta event.ToolMeta) {
	if s == nil || strings.TrimSpace(meta.Name) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toolMetas[meta.Name] = meta
}

func (s *State) ToolMetas() []event.ToolMeta {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]event.ToolMeta, 0, len(s.toolMetas))
	for _, m := range s.toolMetas {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var schemaCache sync.Map // map[string]json.RawMessage

func SchemaForInputType(t reflect.Type) json.RawMessage {
	if t == nil {
		return nil
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	key := t.PkgPath() + "." + t.Name()
	if v, ok := schemaCache.Load(key); ok {
		if b, ok := v.(json.RawMessage); ok {
			return b
		}
	}
	r := jsonschema.Reflector{
		AllowAdditionalProperties: false,
		DoNotReference:            true,
	}
	s := r.ReflectFromType(t)
	b, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	out := json.RawMessage(b)
	schemaCache.Store(key, out)
	return out
}

func (s *State) SetHistoryDir(dir string) {
	if s == nil {
		return
	}
	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyDir = dir
}

// SetFileChangeRecorder installs the recorder file tools report their writes
// to. The runner sets it once per Load, from the session store.
func (s *State) SetFileChangeRecorder(rec FileChangeRecorder) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fileChangeRecorder = rec
}

// FileChangeRecorder returns the installed recorder, or nil.
func (s *State) FileChangeRecorder() FileChangeRecorder {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileChangeRecorder
}

// SetReadStateStore installs where read baselines are persisted. The runner
// sets it once per Load, from the session store; a state with no store keeps
// its baselines in memory only, the way every tool test and every embedded
// use without a conversation does.
func (s *State) SetReadStateStore(store ReadStateStore) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readStateStore = store
}

// ReadStateStore returns the installed baseline store, or nil.
func (s *State) ReadStateStore() ReadStateStore {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readStateStore
}

// RecordPlanWrite records that this conversation authored absPath as a plan
// file of its current planning episode. Approval, review and execution resolve
// the conversation's plan set from that record, never from "the newest .md in
// the directory": the project's plans/ directory is shared with the improve
// skill's backlog and with every other conversation planning in the same
// project.
//
// It records only a sanctioned plan write made in plan mode. Outside plan mode
// the plan directory stays writable for one purpose — appending the
// implementation record — and that edit must not promote a stray file into the
// set. README.md is the shared index, never a phase. A state with no state root,
// or a context with no conversation, records nothing: the write already landed,
// so this must never fail the tool call.
//
// The mutex is held across state.RecordPlanOwnership because that helper is a
// read-modify-write of the whole mode record; two concurrent subagent writes to
// different phases would otherwise lose one of them from the set.
func (s *State) RecordPlanWrite(ctx context.Context, absPath string) {
	if s == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	if strings.ToLower(strings.TrimSpace(ModeFromContext(ctx))) != "plan" {
		return
	}
	if !isSanctionedPlanWrite(ctx, absPath) {
		return
	}
	sid := strings.TrimSpace(PlanSessionIDFromContext(ctx))
	if sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stateRoot := strings.TrimSpace(s.processStateRoot)
	if stateRoot == "" {
		return
	}
	_ = state.RecordPlanOwnership(stateRoot, sid, absPath)
}

// SetPlanProvenanceHook installs the callback the file tools call after a
// sanctioned plan file is written outside plan mode: the audit skill writes
// plans directly with the file tools, with no exit_plan_mode delivery to
// stamp them, so this is where their delivery record gets written.
func (s *State) SetPlanProvenanceHook(fn func(ctx context.Context, absPath string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.planProvenanceHook = fn
	s.mu.Unlock()
}

// StampPlanProvenance gives one plan file the harness's provenance record
// after a sanctioned plan write outside plan mode. Plan mode's own writes are
// left for exit_plan_mode's delivery stamp. README.md stays the shared index,
// and the conversation's read baseline is refreshed to the stamped bytes so
// the next edit is not refused as an external change.
func (s *State) StampPlanProvenance(ctx context.Context, absPath string) {
	if s == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	if strings.EqualFold(strings.TrimSpace(ModeFromContext(ctx)), "plan") {
		return
	}
	if !isSanctionedPlanWrite(ctx, absPath) || !isPlanProvenanceTarget(absPath) {
		return
	}
	s.mu.Lock()
	hook := s.planProvenanceHook
	s.mu.Unlock()
	if hook == nil {
		return
	}
	hook(ctx, absPath)
	s.refreshWriteBaseline(absPath)
}

// isPlanProvenanceTarget reports whether absPath names a plan document rather
// than some other file inside the plan directory: a .md file, not hidden, and
// never the shared README.md index.
func isPlanProvenanceTarget(absPath string) bool {
	name := filepath.Base(filepath.Clean(absPath))
	if name == "" || strings.HasPrefix(name, ".") || strings.EqualFold(name, "README.md") {
		return false
	}
	return strings.HasSuffix(strings.ToLower(name), ".md")
}

// refreshWriteBaseline records the file as this process's own write so the
// conversation's next write_file/edit_file on it is checked against the bytes
// now on disk, not the pre-stamp ones.
func (s *State) refreshWriteBaseline(absPath string) {
	fi, err := os.Stat(absPath)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return
	}
	s.RememberWrite(absPath, fi.ModTime(), fi.Size(), raw)
}

// savepointEnabled reports whether this state records the savepoint ledger at
// all: a recorder installed, and a conversation whose project has a root and
// is not a batch project. Batch conversations and rootless ones write no
// ledger rows and no pre-write snapshots — their rewinds are chat-only.
func (s *State) savepointEnabled(ctx context.Context) bool {
	return s != nil && s.FileChangeRecorder() != nil &&
		state.SavepointScopeSupported(ProjectTypeFromContext(ctx), ProjectRootFromContext(ctx))
}

// stampFileChange stamps the conversation identity the context carries onto a
// ledger row and canonicalizes its path the way the ledger and the shell
// recorder both spell it.
func (s *State) stampFileChange(ctx context.Context, c *state.FileChange) {
	c.SessionID = strings.TrimSpace(ConversationSessionIDFromContext(ctx))
	c.RunID = RunIDFromContext(ctx)
	c.StepID = ToolStepIDFromContext(ctx)
	c.AnchorMessageID = TurnAnchorMessageIDFromContext(ctx)
	c.Path = resolveForLedger(c.Path)
}

// recordFileChange announces one file-tool write to the shared tool-writes
// ledger and, when savepoints are on, records it to the file-change ledger
// stamped with the conversation, run, step and anchor message the context
// carries. The announcement runs before the savepoint gate so a concurrent
// shell window in any process of this user subtracts the write even when this
// conversation records no ledger rows. A state with no recorder or a context
// with no conversation still announces; it records no ledger row. The write
// itself already landed, so a failed ledger append is not turned into a failed
// tool call.
func (s *State) recordFileChange(ctx context.Context, c state.FileChange) {
	noteToolFileWrite(c.Path, time.Now())
	if !s.savepointEnabled(ctx) {
		return
	}
	if strings.TrimSpace(c.Origin) == "" {
		c.Origin = "file_tool"
	}
	s.stampFileChange(ctx, &c)
	if strings.TrimSpace(c.SessionID) == "" {
		return
	}
	_ = s.FileChangeRecorder().RecordFileChange(ctx, c)
}

// fileChangeBatchRecorder is the batch write the store offers; a recorder
// that only implements the single-row port gets the loop.
type fileChangeBatchRecorder interface {
	RecordFileChanges(context.Context, []state.FileChange) error
}

// savepointGapRecorder is the port a store implements to persist the paths a
// savepoint's snapshot tracking could not cover.
type savepointGapRecorder interface {
	RecordSavepointGaps(context.Context, string, []state.SavepointGap) error
}

// writeShellLedgerRows stamps a shell command's ledger rows with the
// conversation identity the caller's (still live) context carries and writes
// them, batched when the recorder supports it.
func (s *State) writeShellLedgerRows(ctx context.Context, rows []state.FileChange) error {
	rec := s.FileChangeRecorder()
	if rec == nil || len(rows) == 0 {
		return nil
	}
	for i := range rows {
		s.stampFileChange(ctx, &rows[i])
	}
	if batch, ok := rec.(fileChangeBatchRecorder); ok {
		return batch.RecordFileChanges(ctx, rows)
	}
	for _, row := range rows {
		if err := rec.RecordFileChange(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// writeShellLedgerGaps persists the savepoint gaps a shell command reported,
// stamped with the turn's anchor message.
func (s *State) writeShellLedgerGaps(ctx context.Context, gaps []state.SavepointGap) error {
	rec := s.FileChangeRecorder()
	if rec == nil || len(gaps) == 0 {
		return nil
	}
	gapRec, ok := rec.(savepointGapRecorder)
	if !ok {
		return nil
	}
	for i := range gaps {
		gaps[i].AnchorMessageID = TurnAnchorMessageIDFromContext(ctx)
	}
	return gapRec.RecordSavepointGaps(ctx, strings.TrimSpace(ConversationSessionIDFromContext(ctx)), gaps)
}

// beforeRegularFileMode reads the git-style mode a file-tool row records:
// the regular-file permissions of the file whose bytes the tool snapshotted
// (os.Stat follows a symlink, matching both the snapshot and the atomic
// write that replaces the link with a regular file). A new, unreadable or
// non-regular path records as 0100644; never 0120000, since the snapshot
// holds regular bytes, not a link target.
func beforeRegularFileMode(path string, existed bool) int {
	if !existed {
		return 0o100644
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0o100644
	}
	return int(fi.Mode().Perm()) | 0o100000
}

// sha256Hex is the hex sha256 a file change records for what a tool wrote.
func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// WithTurnAnchorMessageID records the fb_messages row id of the user message
// the turn under ctx belongs to. File tools stamp it onto every recorded file
// change so a rewind can restore the files changed at or after that message.
func WithTurnAnchorMessageID(ctx context.Context, rowID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyTurnAnchorMessageID, rowID)
}

// TurnAnchorMessageIDFromContext returns the anchor user message row id
// recorded by WithTurnAnchorMessageID, or 0 when the turn has none.
func TurnAnchorMessageIDFromContext(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	v, _ := ctx.Value(ctxKeyTurnAnchorMessageID).(int64)
	return v
}

func (s *State) SetToolResultDir(dir string) {
	if s == nil {
		return
	}
	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toolResultDir = dir
	if dir == "" {
		return
	}
	for _, x := range s.roots {
		if filepath.Clean(x) == dir {
			return
		}
	}
	s.roots = append(s.roots, dir)
}

func (s *State) SetActionHook(h func(ctx context.Context, kind string, payload any) (actionID string, ok bool, err error)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actionHook = h
}

func (s *State) ActionHook() func(ctx context.Context, kind string, payload any) (actionID string, ok bool, err error) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actionHook
}

// SubagentApprovalHook resolves one approval a subagent raised while working on
// its task and returns the context that subagent's run resumes under, carrying
// the approved action id and the resume state.
//
// It is the in-place counterpart of the unwind-and-resume path the primary
// agent uses. A subagent dispatched from inside a running tool call cannot
// unwind: its dispatcher (subagent_fanout above all) is still holding the
// results of its siblings, and there is nothing above it that could replay the
// dispatch. So the surface is asked here, while the child's run stays alive.
type SubagentApprovalHook func(ctx context.Context, rae *RequiresActionError) (context.Context, error)

// InlineApprovalHook answers one of the primary agent's own approval gates
// where the call is, while the turn keeps running, and returns the context the
// call continues under: the approved action id and the resume state. Returning
// the gate itself (errors.Is(err, rae)) hands it back to the unwind-and-resume
// path.
type InlineApprovalHook func(ctx context.Context, rae *RequiresActionError) (context.Context, error)

type StepHook func(ctx context.Context, evt StepEvent)

// The gateway can run different conversations concurrently over one tool
// registry. Per-run hooks belong on the execution context; mutating State's
// process-wide hook would route one session's events or approval prompt to a
// different websocket. State hooks remain the fallback for the single-session
// TUI and existing embedders.
func WithSubagentApprovalHook(ctx context.Context, hook SubagentApprovalHook) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySubagentApprovalHook, hook)
}

func SubagentApprovalHookFromContext(ctx context.Context, fallback *State) SubagentApprovalHook {
	if ctx != nil {
		if hook, _ := ctx.Value(ctxKeySubagentApprovalHook).(SubagentApprovalHook); hook != nil {
			return hook
		}
	}
	if fallback == nil {
		return nil
	}
	return fallback.SubagentApprovalHook()
}

// The inline approval hook rides on the execution context for the same reason
// the subagent hook does: the gateway runs different conversations over one
// tool registry, and a State-level hook would route one conversation's
// question to another surface. State remains the fallback for the
// single-session TUI.
func WithInlineApprovalHook(ctx context.Context, hook InlineApprovalHook) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyInlineApprovalHook, hook)
}

func InlineApprovalHookFromContext(ctx context.Context, fallback *State) InlineApprovalHook {
	if ctx != nil {
		if hook, _ := ctx.Value(ctxKeyInlineApprovalHook).(InlineApprovalHook); hook != nil {
			return hook
		}
	}
	if fallback == nil {
		return nil
	}
	return fallback.InlineApprovalHook()
}

func WithStepHook(ctx context.Context, hook StepHook) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyStepHook, hook)
}

func StepHookFromContext(ctx context.Context, fallback *State) StepHook {
	if ctx != nil {
		if hook, _ := ctx.Value(ctxKeyStepHook).(StepHook); hook != nil {
			return hook
		}
	}
	if fallback == nil {
		return nil
	}
	return fallback.StepHook()
}

func (s *State) SetSubagentApprovalHook(h SubagentApprovalHook) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subagentApprovalHook = h
}

func (s *State) SubagentApprovalHook() SubagentApprovalHook {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subagentApprovalHook
}

func (s *State) SetInlineApprovalHook(h InlineApprovalHook) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inlineApprovalHook = h
}

func (s *State) InlineApprovalHook() InlineApprovalHook {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inlineApprovalHook
}

func (s *State) SetStepHook(h func(ctx context.Context, evt StepEvent)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stepHook = h
}

func (s *State) StepHook() func(ctx context.Context, evt StepEvent) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stepHook
}

// SetReadObserver installs the read observer under the default name. It stays
// the single-observer front door; further consumers install themselves under
// their own name through SetNamedReadObserver.
func (s *State) SetReadObserver(h func(ctx context.Context, absPath string, content []byte)) {
	s.SetNamedReadObserver("", h)
}

// SetImageInputGate installs — or, for a nil h, removes — the predicate that
// decides whether this session's model may be handed image pixels. It is the
// tool layer's view of the runner's ImageInputRefusal: a non-empty return is
// the reason the image is refused, "" allows it.
func (s *State) SetImageInputGate(h func(ctx context.Context) string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.imageInputGate = h
}

// ImageInputRefusal returns the reason this session's model may not be handed
// an image, or "" when it may. No gate installed means every image is allowed:
// an embedder that never sets one is not silently blocked from reading images.
func (s *State) ImageInputRefusal(ctx context.Context) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	gate := s.imageInputGate
	s.mu.Unlock()
	if gate == nil {
		return ""
	}
	return gate(ctx)
}

// SetNamedReadObserver installs — or, for a nil h, removes — one named read
// observer. Reads fan out to every installed observer, so the language-server
// runtime and any other consumer can watch the same reads without knowing
// about each other.
func (s *State) SetNamedReadObserver(name string, h func(ctx context.Context, absPath string, content []byte)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h == nil {
		delete(s.readObservers, name)
		return
	}
	if s.readObservers == nil {
		s.readObservers = make(map[string]func(ctx context.Context, absPath string, content []byte))
	}
	s.readObservers[name] = h
}

// ReadObserver returns a function that fans one read out to every installed
// observer, in name order so the fan-out is deterministic. Nil when no
// observer is installed. The observer set is snapshotted under the lock, so
// removing an observer cannot affect a fan-out already in flight.
func (s *State) ReadObserver() func(ctx context.Context, absPath string, content []byte) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.readObservers) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.readObservers))
	for name := range s.readObservers {
		names = append(names, name)
	}
	sort.Strings(names)
	observers := make([]func(ctx context.Context, absPath string, content []byte), 0, len(names))
	for _, name := range names {
		observers = append(observers, s.readObservers[name])
	}
	return func(ctx context.Context, absPath string, content []byte) {
		for _, observer := range observers {
			observer(ctx, absPath, content)
		}
	}
}

func (s *State) ToolResultDir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.toolResultDir
}

func (s *State) HistoryDir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyDir
}

// SetPrimaryWorkspaceBoundary records the forebrain home and the workspace roots
// that separate one primary agent from the next. home is FOREBRAIN_HOME itself,
// passed in rather than inferred: the home is what the write guards protect, so
// deriving it from the shape of a workspace path made the protection depend on
// what the directory happened to be called.
func (s *State) SetPrimaryWorkspaceBoundary(home string, active string, siblings []string) {
	if s == nil {
		return
	}
	active = normalizeRootPath(active)
	primaryHome := normalizeRootPath(home)
	normalizedSiblings := make([]string, 0, len(siblings))
	seenSiblings := map[string]struct{}{}
	for _, sibling := range siblings {
		sibling = normalizeRootPath(sibling)
		if sibling == "" || sibling == active {
			continue
		}
		if _, ok := seenSiblings[sibling]; ok {
			continue
		}
		seenSiblings[sibling] = struct{}{}
		normalizedSiblings = append(normalizedSiblings, sibling)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	oldActive := s.primaryWorkspaceRoot
	s.primaryHomeRoot = primaryHome
	s.primaryWorkspaceRoot = active
	s.siblingPrimaryWorkspaceRoots = normalizedSiblings
	if oldActive != "" && oldActive != active {
		// An approval belongs to the agent it was given to, the same way the
		// roots below and the safety store's runtime grants do.
		s.approvedWrites = nil
	}

	keepRoot := func(root string) bool {
		root = normalizeRootPath(root)
		if root == "" || root == active {
			return false
		}
		if oldActive != "" && oldActive != active && PathWithinRoot(root, oldActive) {
			return false
		}
		for _, sibling := range normalizedSiblings {
			if pathsOverlap(root, sibling) {
				return false
			}
		}
		return true
	}
	filteredRoots := make([]string, 0, len(s.roots)+1)
	seenRoots := map[string]struct{}{}
	for _, root := range s.roots {
		root = normalizeRootPath(root)
		if !keepRoot(root) {
			continue
		}
		if _, ok := seenRoots[root]; ok {
			continue
		}
		seenRoots[root] = struct{}{}
		filteredRoots = append(filteredRoots, root)
	}
	if active != "" {
		filteredRoots = append(filteredRoots, active)
	}
	s.roots = filteredRoots
}

// RememberApprovedWrite records that the user authorized a write to absPath, so
// the read that write needs does not ask them a second time.
//
// A write to a protected path is the decision; the read_file call that
// write_file and edit_file require first is a step on the way to it, not a
// separate thing to consent to. Reading a file the user has just agreed to have
// changed reveals nothing the approved change does not already imply.
func (s *State) RememberApprovedWrite(absPath string) {
	if s == nil {
		return
	}
	path := normalizeRootPath(absPath)
	if path == "" {
		return
	}
	s.mu.Lock()
	if s.approvedWrites == nil {
		s.approvedWrites = make(map[string]time.Time)
	}
	s.approvedWrites[path] = time.Now()
	s.mu.Unlock()
}

// ApprovedWrite reports whether the user has authorized a write to absPath.
func (s *State) ApprovedWrite(absPath string) bool {
	if s == nil {
		return false
	}
	path := normalizeRootPath(absPath)
	if path == "" {
		return false
	}
	s.mu.Lock()
	granted, ok := s.approvedWrites[path]
	if ok && time.Since(granted) > approvedWriteTTL {
		// The authorization answered a question of one tool call; a later one
		// asks again. Reading the check here keeps the horizon true even
		// between sweeps.
		delete(s.approvedWrites, path)
		ok = false
	}
	s.mu.Unlock()
	return ok
}

// ProtectedReadReason returns the one sentence the approval prompt shows for a
// read of forebrain's own home, and "" for an ordinary read.
//
// FOREBRAIN_HOME holds credentials — auth.json, the env file — so a read there is
// worth stopping for. It is the user's own home, though, and a user who asks
// the agent to look at their own settings has to be able to say yes: the stop
// is a prompt, not a refusal. Three things are already settled and are not
// asked about again: the active workspace and the skill catalog, each reachable
// by its own route, and a file whose write the user has already approved.
func (s *State) ProtectedReadReason(absPath string) string {
	if !s.PathInsidePrimaryHome(absPath) {
		return ""
	}
	if s.PathUnderPrimaryWorkspace(absPath) || s.PathUnderLoadedSkillRoot(absPath) {
		return ""
	}
	if s.ApprovedWrite(absPath) {
		return ""
	}
	return "Reading " + filepath.Clean(strings.TrimSpace(absPath)) + " reads forebrain's own settings and state under FOREBRAIN_HOME, which can hold credentials."
}

// PathInsidePrimaryHome reports whether path sits anywhere inside FOREBRAIN_HOME —
// the tree holding forebrain's own configuration, state and skills.
func (s *State) PathInsidePrimaryHome(path string) bool {
	if s == nil || strings.TrimSpace(path) == "" {
		return false
	}
	s.mu.Lock()
	home := s.primaryHomeRoot
	s.mu.Unlock()
	return home != "" && PathWithinRoot(path, home)
}

// PrimaryHome returns the primary agent's FOREBRAIN_HOME, the tree holding its
// configuration, state, skills and seeded assets, or "" when no boundary has
// been recorded. Tools that resolve assets by home (the PDF renderer's CJK
// fonts) read it here rather than from the process environment, so a --home
// override reaches them.
func (s *State) PrimaryHome() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.primaryHomeRoot
}

func (s *State) PathOverlapsSiblingPrimaryWorkspace(path string) bool {
	if s == nil || strings.TrimSpace(path) == "" {
		return false
	}
	path = normalizeRootPath(path)
	s.mu.Lock()
	siblings := append([]string(nil), s.siblingPrimaryWorkspaceRoots...)
	s.mu.Unlock()
	for _, sibling := range siblings {
		if pathsOverlap(path, sibling) {
			return true
		}
	}
	return false
}

func (s *State) PathUnderPrimaryWorkspace(file string) bool {
	if s == nil || strings.TrimSpace(file) == "" {
		return false
	}
	s.mu.Lock()
	root := s.primaryWorkspaceRoot
	s.mu.Unlock()
	if root == "" {
		return false
	}
	_, err := ResolveWithinRoots(file, []string{root})
	return err == nil
}

func normalizeRootPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if abs, err := filepath.Abs(raw); err == nil && abs != "" {
		raw = abs
	}
	raw = filepath.Clean(raw)
	if resolved, err := filepath.EvalSymlinks(raw); err == nil && strings.TrimSpace(resolved) != "" {
		raw = filepath.Clean(resolved)
	} else if resolved, ok := normalizeViaExistingParent(raw); ok {
		raw = resolved
	}
	return raw
}

func normalizeViaExistingParent(raw string) (string, bool) {
	parent := filepath.Clean(raw)
	for {
		if _, err := os.Stat(parent); err == nil {
			resolvedParent, resolveErr := filepath.EvalSymlinks(parent)
			if resolveErr != nil {
				return "", false
			}
			rel, relErr := filepath.Rel(parent, raw)
			if relErr != nil {
				return "", false
			}
			return filepath.Clean(filepath.Join(resolvedParent, rel)), true
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", false
		}
		parent = next
	}
}

// PathWithinRoot reports whether path lands inside root after both sides are
// normalized through EvalSymlinks (through the deepest existing parent when
// the target does not exist yet), so a symlinked spelling of one directory
// cannot part two answers about the same file. It is the one containment
// predicate the package shares.
func PathWithinRoot(path, root string) bool {
	path = normalizeRootPath(path)
	root = normalizeRootPath(root)
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func pathsOverlap(a, b string) bool {
	return PathWithinRoot(a, b) || PathWithinRoot(b, a)
}

func (s *State) AllowedRoots() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.roots))
	out = append(out, s.roots...)
	return out
}

// ConfineToRoot binds the file tools to a single directory, for an embedded
// agent that owns a folder rather than a workspace: memory consolidation is the
// first such caller. Confinement changes path resolution in two ways — a
// relative path is joined to dir instead of the process working directory, and
// a path outside dir is refused outright instead of being handed to the
// approval layer.
//
// Both halves matter for an agent with no operator attached. Such a run is
// policy-approved, so the "ask rather than refuse" fallback in
// resolveFileToolPath would otherwise write a bare `MEMORY.md` into whatever
// directory the CLI happened to be started in.
func (s *State) ConfineToRoot(dir string) {
	if s == nil {
		return
	}
	dir = normalizeRootPath(dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.confinedRoot = dir
}

// ConfinedRoot reports the directory the file tools are bound to, or "" when
// this State is not confined.
func (s *State) ConfinedRoot() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.confinedRoot
}

// SetReadPolicy records the sandbox deny_read / allow_read paths so in-process
// file tools (read_file, code_search) enforce the
// same read isolation the sandbox backends apply to shell commands. Without
// this, deny_read only constrains shelled-out commands and an agent could read
// a denied path directly through its own file tools.
func (s *State) SetReadPolicy(denyRead, allowRead, denyReadPatterns []string, cwd string) {
	if s == nil {
		return
	}
	norm := func(in []string) []string {
		out := make([]string, 0, len(in))
		seen := map[string]struct{}{}
		for _, raw := range in {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
			p = filepath.Clean(p)
			if resolved, err := filepath.EvalSymlinks(p); err == nil {
				p = resolved
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyRead = norm(denyRead)
	s.allowRead = norm(allowRead)
	s.denyReadPatterns = make([]safety.FileSystemPermissionPath, 0, len(denyReadPatterns))
	seenPatterns := map[string]struct{}{}
	for _, raw := range denyReadPatterns {
		pattern := strings.TrimSpace(raw)
		if pattern == "" {
			continue
		}
		if _, ok := seenPatterns[pattern]; ok {
			continue
		}
		seenPatterns[pattern] = struct{}{}
		s.denyReadPatterns = append(s.denyReadPatterns, safety.FileSystemPermissionPath{
			Type:    safety.FileSystemPermissionPathTypeGlobPattern,
			Pattern: pattern,
		})
	}
	s.readPolicyCWD = filepath.Clean(strings.TrimSpace(cwd))
}

func (s *State) SetAdditionalReadRoots(roots []string) {
	if s == nil {
		return
	}
	normalized := make([]string, 0, len(roots))
	for _, root := range roots {
		root = normalizeRootPath(root)
		if root != "" {
			normalized = MergeAllowedRootPaths(normalized, []string{root})
		}
	}
	s.mu.Lock()
	s.additionalReadRoots = normalized
	s.mu.Unlock()
}

func (s *State) SetWritePolicy(allowWrite []string) {
	if s == nil {
		return
	}
	normalized := make([]string, 0, len(allowWrite))
	for _, path := range allowWrite {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			normalized = MergeAllowedRootPaths(normalized, []string{abs})
		}
	}
	s.mu.Lock()
	s.allowWrite = normalized
	s.mu.Unlock()
}

func (s *State) PermissionRoots(access safety.FileSystemPermissionAccess) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var roots []string
	switch access {
	case safety.FileSystemAccessRead:
		roots = MergeAllowedRootPaths(s.allowRead, s.additionalReadRoots)
	case safety.FileSystemAccessWrite:
		roots = s.allowWrite
	}
	return append([]string(nil), roots...)
}

// ReadPathDenied reports whether reading the given path is forbidden by the
// configured deny_read policy. allow_read subpaths carve exceptions out of a
// denied subtree, matching the seatbelt/bubblewrap backend semantics. The
// check is deny-subtree based: a denied directory also denies everything under
// it unless an allow_read entry re-permits a more specific subpath.
func (s *State) ReadPathDenied(path string) bool {
	if s == nil {
		return false
	}
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	s.mu.Lock()
	deny := append([]string(nil), s.denyRead...)
	allow := MergeAllowedRootPaths(s.allowRead, s.additionalReadRoots)
	patterns := append([]safety.FileSystemPermissionPath(nil), s.denyReadPatterns...)
	cwd := s.readPolicyCWD
	s.mu.Unlock()
	for _, pattern := range patterns {
		if pattern.Matches(p, cwd) {
			return true
		}
	}
	if len(deny) == 0 {
		return false
	}
	if !pathWithinAny(p, deny) {
		return false
	}
	// Denied subtree. allow_read can re-permit a more specific subpath.
	if pathWithinAny(p, allow) {
		return false
	}
	return true
}

// ReadDirPrunable reports whether a directory can be skipped wholesale during a
// read walk: it is inside a denied subtree AND no allow_read carve-out lives at
// or beneath it. When an allow_read entry is nested under the directory, the
// walk must descend so the carve-out remains reachable.
func (s *State) ReadDirPrunable(dir string) bool {
	if s == nil {
		return false
	}
	p := strings.TrimSpace(dir)
	if p == "" {
		return false
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	s.mu.Lock()
	deny := append([]string(nil), s.denyRead...)
	allow := MergeAllowedRootPaths(s.allowRead, s.additionalReadRoots)
	patterns := append([]safety.FileSystemPermissionPath(nil), s.denyReadPatterns...)
	cwd := s.readPolicyCWD
	s.mu.Unlock()
	for _, pattern := range patterns {
		if pattern.Matches(p, cwd) {
			return true
		}
	}
	if len(deny) == 0 {
		return false
	}
	if !pathWithinAny(p, deny) {
		return false
	}
	// Denied dir. Do not prune if an allow_read carve-out sits at or under it.
	for _, a := range allow {
		a = filepath.Clean(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if a == p {
			return false
		}
		rel, err := filepath.Rel(p, a)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..") {
			return false
		}
	}
	return true
}

// ReadPathDeniedIn is ReadPathDenied with the batch task's read boundary
// applied (plans/216): a task may read the whole filesystem except the
// Forebrain home and the project root it was carved out of, where its own
// workspace and the project's skill directories are the exceptions. That is the
// same value the OS sandbox is handed, so the in-process tools refuse exactly
// what the sandbox would refuse. Outside a batch turn it is exactly
// ReadPathDenied, and the user's own deny_read list narrows both.
func (s *State) ReadPathDeniedIn(ctx context.Context, path string) bool {
	boundary, ok := BatchBoundaryFromContext(ctx)
	if !ok {
		return s.ReadPathDenied(path)
	}
	if s == nil {
		return true
	}
	if strings.TrimSpace(path) == "" {
		return false
	}
	return boundary.DeniesRead(path) || s.ReadPathDenied(path)
}

// ReadDirPrunableIn is ReadDirPrunable with the batch task's read boundary
// applied: a batch walk may skip any directory the boundary denies outright,
// while the ancestors of the workspace and of the skill roots — the project
// root, the Forebrain home — are walked so the exceptions stay reachable.
func (s *State) ReadDirPrunableIn(ctx context.Context, dir string) bool {
	boundary, ok := BatchBoundaryFromContext(ctx)
	if !ok {
		return s.ReadDirPrunable(dir)
	}
	if s == nil {
		return true
	}
	return boundary.PrunesReadDir(dir) || s.ReadDirPrunable(dir)
}

// pathWithinAny reports whether target equals or is nested under any of roots.
func pathWithinAny(target string, roots []string) bool {
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" {
			continue
		}
		if target == root {
			return true
		}
		rel, err := filepath.Rel(root, target)
		if err != nil {
			continue
		}
		if rel == "." {
			return true
		}
		if !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
			return true
		}
	}
	return false
}

// SnapshotBeforeWrite saves content as the pre-write snapshot of absPath and
// returns the snapshot path. When existed is false the file is new: there is
// no content to restore, so nothing is written and the path is empty.
//
// Snapshots live under a per-conversation directory — the conversation id from
// ctx, the same source the plan files and file changes use — so a rewind reads
// only its own conversation's history; a context with no conversation id keeps
// the flat layout older callers wrote. The file is named by the sha256 of the
// content, so the same bytes snapshot once and every later call reuses the
// same file: a rewind's undo snapshots and the tools' pre-write snapshots of
// one state dedupe to a single copy. The hard link is created atomically
// (create-if-absent); an existing target is reused only when it holds exactly
// these bytes.
func (s *State) SnapshotBeforeWrite(ctx context.Context, absPath string, content []byte, existed bool) (string, error) {
	if s == nil || !existed {
		return "", nil
	}
	dir := s.HistoryDir()
	if dir == "" {
		return "", nil
	}
	if sessionID := ConversationSessionIDFromContext(ctx); sessionID != "" {
		dir = filepath.Join(dir, snapshotDirComponent(sessionID))
	}
	sum := sha256.Sum256([]byte(absPath))
	key := hex.EncodeToString(sum[:8])
	targetDir := filepath.Join(dir, key)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}
	contentSum := sha256.Sum256(content)
	target := filepath.Join(targetDir, hex.EncodeToString(contentSum[:])+".snapshot")
	tmp, err := os.CreateTemp(targetDir, ".snap-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Link(tmpName, target); err != nil {
		if os.IsExist(err) {
			if fi, statErr := os.Stat(target); statErr == nil && fi.Size() == int64(len(content)) {
				return target, nil
			}
			return "", fmt.Errorf("snapshot %s exists with a different size", target)
		}
		return "", err
	}
	return target, nil
}

// snapshotDirComponent makes one directory name from a conversation id: every
// byte that is not a safe filename character becomes '_', so an id carved from
// an external channel can never escape the history directory.
func snapshotDirComponent(sessionID string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, strings.TrimSpace(sessionID))
}

func (s *State) RememberRead(absPath string, mod time.Time, size int64, content []byte) {
	s.rememberTouch(absPath, mod, size, content, "read")
}

// RememberReadForSession records a whole-file read for the conversation the
// context names: in memory, as RememberRead does, and — when a state store is
// installed and the context carries a conversation — in the state file first,
// so the next process to open this conversation resumes with the same baseline
// edit_file checks against.
//
// The durable half is written before the memory half on purpose: a read the
// model is told succeeded must not be one the next /resume silently forgets.
// A state store failure is therefore a failed read_file, not a log line.
func (s *State) RememberReadForSession(ctx context.Context, absPath string, mod time.Time, size int64, content []byte) error {
	if s == nil {
		return nil
	}
	rs := newReadState(absPath, mod, size, content, "read")
	if store := s.ReadStateStore(); store != nil {
		if sessionID := ConversationSessionIDFromContext(ctx); sessionID != "" {
			if err := store.SaveFileReadState(ctx, state.FileReadState{
				SessionID: sessionID,
				Path:      rs.AbsPath,
				ModTimeNS: rs.ModTime.UnixNano(),
				Size:      rs.Size,
				SHA256:    rs.SHA256Hex,
				ReadAtNS:  rs.ReadAt.UnixNano(),
				TouchKind: rs.TouchKind,
			}); err != nil {
				return fmt.Errorf("remember read of %s: %w", absPath, err)
			}
		}
	}
	s.rememberReadState(rs)
	return nil
}

// RememberWrite records a write for the writes this process makes. It is not
// persisted: a write's baseline follows from the content this process just
// wrote, and a conversation resuming in a new process owes the read of a file
// it never read, which is the safe direction.
func (s *State) RememberWrite(absPath string, mod time.Time, size int64, content []byte) {
	s.rememberTouch(absPath, mod, size, content, "write")
}

// newReadState is the one place a baseline is built, so the in-memory and the
// persisted halves can never hash or stamp a read differently.
func newReadState(absPath string, mod time.Time, size int64, content []byte, kind string) ReadState {
	sum := sha256.Sum256(content)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "read"
	}
	return ReadState{
		AbsPath:   absPath,
		ModTime:   mod,
		Size:      size,
		SHA256Hex: hex.EncodeToString(sum[:]),
		ReadAt:    time.Now(),
		TouchKind: kind,
	}
}

func (s *State) rememberTouch(absPath string, mod time.Time, size int64, content []byte, kind string) {
	if s == nil {
		return
	}
	s.rememberReadState(newReadState(absPath, mod, size, content, kind))
}

func (s *State) rememberReadState(rs ReadState) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readFiles[rs.AbsPath] = rs
}

// readStateForEdit returns the baseline an overwrite check may start from: the
// one this process took, else the one the conversation persisted before a
// resume. It is a candidate only — every caller still stats the file and
// compares its SHA-256, so a baseline restored from the state file cannot
// authorize overwriting a file that changed while no process was looking.
//
// A store failure is returned as an error and never as "not read": telling the
// model to re-read is a different answer from failing to open the state file,
// and only one of them is true.
func (s *State) readStateForEdit(ctx context.Context, absPath string) (ReadState, bool, error) {
	if rs, ok := s.GetReadState(absPath); ok {
		return rs, true, nil
	}
	store := s.ReadStateStore()
	if store == nil {
		return ReadState{}, false, nil
	}
	sessionID := ConversationSessionIDFromContext(ctx)
	if sessionID == "" {
		return ReadState{}, false, nil
	}
	persisted, ok, err := store.FileReadStateForSession(ctx, sessionID, absPath)
	if err != nil {
		return ReadState{}, false, err
	}
	if !ok {
		return ReadState{}, false, nil
	}
	return ReadState{
		AbsPath:   absPath,
		ModTime:   time.Unix(0, persisted.ModTimeNS),
		Size:      persisted.Size,
		SHA256Hex: persisted.SHA256,
		ReadAt:    time.Unix(0, persisted.ReadAtNS),
		TouchKind: persisted.TouchKind,
	}, true, nil
}

func (s *State) GetReadState(absPath string) (ReadState, bool) {
	if s == nil {
		return ReadState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.readFiles[absPath]
	return st, ok
}

func (s *State) ReadStates() []ReadState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReadState, 0, len(s.readFiles))
	for _, st := range s.readFiles {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ReadAt.Equal(out[j].ReadAt) {
			return out[i].AbsPath < out[j].AbsPath
		}
		return out[i].ReadAt.After(out[j].ReadAt)
	})
	return out
}

func readStateMatchesContent(st ReadState, content []byte) bool {
	if strings.TrimSpace(st.SHA256Hex) == "" {
		return true
	}
	sum := sha256.Sum256(content)
	return st.SHA256Hex == hex.EncodeToString(sum[:])
}

func statFile(absPath string) (os.FileInfo, error) {
	return os.Stat(absPath)
}

var ErrPathNotAllowed = home.ErrPathNotAllowed

// ErrPathReadDenied is returned when a path is blocked by the sandbox
// deny_read policy. It is distinct from ErrPathNotAllowed, which the file
// tools raise only for the boundaries no approval can lift: a
// request_permissions deny entry, another primary agent's workspace, the rest
// of FOREBRAIN_HOME, and a subagent reaching outside its roots. Both are hard
// policy refusals; neither may be turned into an approval prompt.
var ErrPathReadDenied = errors.New("path read denied by sandbox deny_read policy")

func ResolveWithinRoots(p string, roots []string) (string, error) {
	return home.ResolveWithinRoots(p, roots)
}

// ValidateArchiveRelPath forwards the archive-entry name check so surfaces
// that already reach the path guard through this package need no direct
// dependency on pkg/home for it.
func ValidateArchiveRelPath(p string) error {
	return home.ValidateArchiveRelPath(p)
}

// getenv is a var so tests can override environment lookups.
var getenv = os.Getenv

// tokens.go / util — small shared helpers.

// EstimateTokens converts a byte delta into an approximate token count using
// the same ~4-bytes-per-token heuristic Boost's tokens.Estimate uses.
func EstimateTokens(bytes int) int {
	if bytes <= 0 {
		return 0
	}
	return bytes / 4
}

var (
	ansiCSI = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	ansiOSC = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	ansiEsc = regexp.MustCompile(`\x1b[@-_]`)
)

// StripANSI removes terminal escape sequences (colors, cursor movement, OSC)
// so filters match plain text and models don't spend tokens on control bytes.
func StripANSI(s string) string {
	s = ansiOSC.ReplaceAllString(s, "")
	s = ansiCSI.ReplaceAllString(s, "")
	s = ansiEsc.ReplaceAllString(s, "")
	return s
}

var (
	defaultEngineOnce sync.Once
	defaultEngine     *Engine
	defaultErrs       []error
)

// DefaultEngine returns the process-wide engine built from the embedded
// builtin filters (lazily compiled on first use).
func DefaultEngine() (*Engine, []error) {
	defaultEngineOnce.Do(func() {
		defaultEngine, defaultErrs = NewEngine(BuiltinFilterDocs(), "builtin")
	})
	return defaultEngine, defaultErrs
}

// redact.go — secret/identity concealment applied before output is stored or
// shown, mirroring Boost's concealer/redact layer. Compression must never leak
// credentials that a noisy tool printed. Patterns are intentionally
// conservative: only high-confidence secret shapes are masked so legitimate
// output is not destroyed.

// RedactedMarker replaces secret values.
const RedactedMarker = "***REDACTED***"

// RedactionDisabledEnv lets operators turn redaction off (Boost equivalent:
// BOOST_DISABLE_OUTPUT_REDACTION).
const RedactionDisabledEnv = "FOREBRAIN_OUTPUT_FILTER_DISABLE_REDACTION"

type secretRule struct {
	re   *regexp.Regexp
	repl string
}

var secretRules = []secretRule{
	// key=value / key: value pairs whose key names a secret. Captures the
	// secret-looking value while keeping the key for context.
	{
		re:   regexp.MustCompile(`(?i)\b([a-z0-9_.-]*(token|secret|password|passwd|api_?key|access_?key|private_?key|credential)[a-z0-9_.-]*)\s*[:=]\s*("?[^\s"',;]{8,}"?)`),
		repl: "${1}=" + RedactedMarker,
	},
	// Bearer / Basic auth headers.
	{
		re:   regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9+/_\-.=]{16,}`),
		repl: "${1} " + RedactedMarker,
	},
	// Common provider token prefixes.
	{re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`), repl: RedactedMarker},                                   // GitHub
	{re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`), repl: RedactedMarker},                                 // GitHub fine-grained
	{re: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`), repl: RedactedMarker},                                 // Slack
	{re: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`), repl: RedactedMarker},                                        // OpenAI-style
	{re: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), repl: RedactedMarker},                                             // AWS access key id
	{re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), repl: RedactedMarker},                                        // Google API key
	{re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{5,}\b`), repl: RedactedMarker}, // JWT
}

// Redact masks high-confidence secrets in s. It is a no-op when s is empty.
func Redact(s string) string {
	if s == "" {
		return s
	}
	for _, rule := range secretRules {
		s = rule.re.ReplaceAllString(s, rule.repl)
	}
	return s
}

// RedactEnabled reports whether output redaction is active for this process.
func RedactEnabled() bool {
	return !envTruthy(RedactionDisabledEnv)
}

// redactForLog is what a log line may carry of text a command, its output or
// its denial produced: the same masking the model-facing output gets, unless
// the operator turned redaction off. Every slog attribute in this package that
// carries such text goes through it (TestToolLogLinesRedactCommandText).
func redactForLog(s string) string {
	if !RedactEnabled() {
		return s
	}
	return Redact(s)
}

func envTruthy(name string) bool {
	v := strings.ToLower(strings.TrimSpace(getenv(name)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
