// Session-scoped tools: todos and memory tools.
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)

func registerSessionAndMemoryTools(a ToolAdder, st *State, rt *AgentToolRuntime) error {
	if a == nil || st == nil {
		return nil
	}
	if rt != nil {
		// Before the state-root guard: every project type, and a runtime
		// without a state root, can still ask how full its context is.
		cb, err := newContextBudgetTool(rt)
		if err != nil {
			return err
		}
		registerToolMeta(st, cb, contextBudgetMeta, "session", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true})
		if err := st.Register(a, cb); err != nil {
			return err
		}
		stateRoot := rt.StateRoot()
		if strings.TrimSpace(stateRoot) == "" {
			return registerProductTools(a, st, rt)
		}
		t1, err := newSessionTodoTool(st, stateRoot)
		if err != nil {
			return err
		}
		projectKey := strings.TrimSpace(rt.ProjectKey)
		// Office conversations never offer enter_plan_mode: the user enters
		// plan mode explicitly (hotkey, /plan, the web switch), and the model
		// cannot put itself there. A batch conversation offers neither plan
		// tool: its mode is fixed, nobody is there to approve a plan, and a
		// task that stopped to ask would stop for good (owner 2026-10-26).
		batch := rt.ProjectType == state.ProjectTypeBatch
		office := rt.ProjectType == state.ProjectTypeOffice
		var t3 *llm.Tool
		if !office && !batch {
			t3, err = newEnterPlanModeTool(st, stateRoot, projectKey)
			if err != nil {
				return err
			}
		}
		var t3b *llm.Tool
		if !batch {
			t3b, err = newExitPlanModeToolFor(st, stateRoot, projectKey, rt)
			if err != nil {
				return err
			}
		}
		t12, err := NewIntermediateTool(st, stateRoot)
		if err != nil {
			return err
		}
		registerToolMeta(st, t1, "Use when tracking step-by-step execution progress: a structured checklist with per-item status, rewritten in full on every update (for the prose strategy doc write/edit the plan file with write_file/edit_file)", "session", event.ToolMeta{})
		if t3 != nil {
			registerToolMeta(st, t3, "Use when switching the session into plan mode before implementing a non-trivial task", "session", event.ToolMeta{ReadOnly: true})
		}
		if t3b != nil {
			registerToolMeta(st, t3b, "Use when the plan is written and you're ready to leave plan mode for approval", "session", event.ToolMeta{ReadOnly: true})
		}
		registerToolMeta(st, t12, "Use when investigating or reviewing: save, read, or clear session-scoped working notes to synthesize later", "session", event.ToolMeta{})
		if err := st.Register(a, t1); err != nil {
			return err
		}
		if t3 != nil {
			if err := st.Register(a, t3); err != nil {
				return err
			}
		}
		if t3b != nil {
			if err := st.Register(a, t3b); err != nil {
				return err
			}
		}
		if err := st.Register(a, t12); err != nil {
			return err
		}
	}
	// A batch task has no memory: it runs for a business system, not for the
	// person whose preferences and history the memory tools serve.
	if rt != nil && memory.Enabled(rt.Cfg) && !batchProject(rt) {
		tools, err := newDedicatedMemoryTools(st, rt)
		if err != nil {
			return err
		}
		// The three readers are pure reads over the memories store: without
		// metadata the scheduler cannot see that and serializes every call.
		memoryMeta := map[string]struct {
			desc  string
			flags event.ToolMeta
		}{
			"memories_list":            {"Use when listing what memory files exist", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_read":            {"Use when reading a specific memory file", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_search":          {"Use when searching memories for the words a memory would contain", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
			"memories_add_ad_hoc_note": {"Use when the user asks Forebrain Harness to remember, forget, or update something, or states a standing rule about how to work that outlives the current task", event.ToolMeta{}},
			// The citation tool writes no memory: it records provenance and
			// bumps usage counters. Bookkeeping, not a mutation — it never
			// prompts and never serializes behind other reads.
			memory.MemoryCitationToolName: {"Report the memory files your answer actually used, once per answer", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
		}
		for _, t := range tools {
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			if err := st.Register(a, t); err != nil {
				return err
			}
		}
	}
	return registerProductTools(a, st, rt)
}

func sessionKey(ctx context.Context) (string, error) {
	sid := llm.AgentSessionIDFromContext(ctx)
	if sid == "" {
		return "", fmt.Errorf("agent session not bound")
	}
	return sid, nil
}

type sessionTodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status" jsonschema:"enum=pending,enum=in_progress,enum=completed,enum=cancelled"`
}

// Both fields are optional on the wire: the handler reads the checklist back
// when action is empty, and a list/clear call carries no rows. They are tagged
// `omitempty` so the reflected schema says so too — a required `items` pushes
// the model into sending a placeholder array on a read.
type sessionTodoInput struct {
	Action string            `json:"action,omitempty" jsonschema:"enum=set,enum=clear,enum=list" jsonschema_description:"set writes the list (implied when rows are sent), clear empties it, list reads it back."`
	Items  []sessionTodoItem `json:"items,omitempty" jsonschema_description:"The whole checklist after this update: rows with content and status (pending|in_progress|completed|cancelled). A row left out is deleted."`
}

// normalizeSessionTodoItems turns model input into the rows the checklist
// store keeps. Row ids are internal storage keys: the model sends content and
// status only, and the write replaces the whole list, so each row gets a fresh
// id from its position.
func normalizeSessionTodoItems(in sessionTodoInput) []state.Item {
	items := in.Items
	out := make([]state.Item, 0, len(items))
	for i, it := range items {
		status := state.TodoStatus(strings.TrimSpace(it.Status))
		if status == "" {
			status = state.StatusPending
		}
		out = append(out, state.Item{
			ID:      strconv.Itoa(i + 1),
			Content: it.Content,
			Status:  status,
		})
	}
	return out
}

// sessionTodoResultJSON renders the checklist the model sees: rows carry
// content and status only, matching the input contract. Row ids stay internal
// to the store and the plan payload.
func sessionTodoResultJSON(l state.List) string {
	type row struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	}
	out := struct {
		Items []row `json:"items"`
	}{Items: make([]row, 0, len(l.Items))}
	for _, it := range l.Items {
		out.Items = append(out.Items, row{Content: it.Content, Status: string(it.Status)})
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

// newSessionTodoTool: stateRoot is the per-agent state root (a workspace root)
// onto which todostore joins "state"; callers pass rt.StateRoot(), not rt.Home.
func newSessionTodoTool(st *State, stateRoot string) (*llm.Tool, error) {
	return llm.NewTool(
		"session_todo",
		"Track step-by-step progress as a checklist that drives the progress UI. Every write replaces the whole list: send every row that still applies and leave out the rest. Keep exactly one row in_progress. Update it as you work: mark a row completed as soon as its work is fully done, not in a batch later. Before your final answer, bring the list up to date: finished rows completed, dropped rows cancelled; only a row you could not finish stays open, and your reply says why. The checklist tracks this session's current work across rounds: when new work arrives after the list is finished (a new task, the next plan phase, a revision round), replace the finished list with a fresh checklist for the new work; a completed list is never a reason to stop updating. The plan's prose belongs in the plan file, not here.",
		func(ctx context.Context, in *sessionTodoInput) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if in == nil {
				in = &sessionTodoInput{}
			}
			sid, err := sessionKey(ctx)
			if err != nil {
				return "", err
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			// A read/list never carries rows. If rows were supplied the caller
			// intends to write the checklist, regardless of the action label —
			// the observed failing call sent the full list with action "list".
			// Treat any payload-bearing call as a write so the checklist is
			// never silently dropped. Explicit "clear" still wins.
			if act != "clear" && len(in.Items) > 0 {
				act = "set"
			}
			switch act {
			case "", "list":
				l, err := state.Load(stateRoot, sid)
				if err != nil {
					return "", err
				}
				emitPlanUpdateStep(ctx, st, l)
				return sessionTodoResultJSON(l), nil
			case "clear":
				l := state.List{Items: []state.Item{}}
				if err := state.Save(stateRoot, sid, l); err != nil {
					return "", err
				}
				emitPlanUpdateStep(ctx, st, l)
				return `{"ok":true,"cleared":true}`, nil
			case "set":
				l, err := state.Replace(stateRoot, sid, normalizeSessionTodoItems(*in))
				if err != nil {
					return "", err
				}
				emitPlanUpdateStep(ctx, st, l)
				return sessionTodoResultJSON(l), nil
			default:
				return "", fmt.Errorf("unknown action %q", in.Action)
			}
		},
	)
}

// singleLineText normalizes model-written text to the single line it
// semantically is: runs of any whitespace (spaces, tabs, newlines) collapse to
// one space. A content carrying a literal newline is not two rows of a plan —
// it is one row written carelessly — and letting the raw bytes reach the
// terminal breaks every row painted below it.
func singleLineText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func emitPlanUpdateStep(ctx context.Context, st *State, l state.List) {
	if st == nil {
		return
	}
	step := StepHookFromContext(ctx, st)
	if step == nil {
		return
	}
	payload := event.PlanUpdatedPayload{
		Title:     "Updated Plan",
		Items:     make([]event.PlanUpdateItem, 0, len(l.Items)),
		Completed: countTodoStatus(l.Items, state.StatusCompleted),
		Total:     countNonEmptyTodos(l.Items),
		// A subagent keeps its own todo list, so the card belongs in that
		// subagent's view rather than the conversation the parent is having.
		AgentID: strings.TrimSpace(HookAgentIDFromContext(ctx)),
	}
	for _, item := range l.Items {
		content := singleLineText(item.Content)
		if content == "" {
			continue
		}
		payload.Items = append(payload.Items, event.PlanUpdateItem{
			ID:      strings.TrimSpace(item.ID),
			Content: content,
			Status:  strings.TrimSpace(string(item.Status)),
		})
	}
	step(ctx, StepEvent{
		Kind:       event.RunEventPlanUpdated,
		StepID:     "plan-update-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		ToolName:   "session_todo",
		PlanUpdate: &payload,
		Output:     map[string]any{"title": payload.Title, "items": payload.Items},
	})
}

func countTodoStatus(items []state.Item, want state.TodoStatus) int {
	count := 0
	for _, item := range items {
		if strings.TrimSpace(item.Content) == "" {
			continue
		}
		if item.Status == want {
			count++
		}
	}
	return count
}

func countNonEmptyTodos(items []state.Item) int {
	count := 0
	for _, item := range items {
		if strings.TrimSpace(item.Content) != "" {
			count++
		}
	}
	return count
}

type enterPlanModeInput struct {
	Reason string `json:"reason,omitempty" jsonschema:"description=Optional one-line rationale for entering plan mode (logged in approval audit trail)."`
}

// memoriesAddAdHocNoteDescription carries where a note lands: the tool
// returns that path, and a later memories_read of the note — by that path or
// by its bare filename — reports the same stored path, so the read-back rule
// lives here with the tool.
const memoriesAddAdHocNoteDescription = "Save one append-only memory note when the user asks to remember, forget or update something, or states a standing rule about how to work that outlives the current task. Decisions about what to build (product behavior, UI, prototype or plan content) are not memory; they belong to the artifact that records them. It is stored under " + memory.AdHocNotesDir + "/ in the chosen scope; pass the returned path verbatim to memories_read."

const enterPlanModeDescription = `Use proactively before a non-trivial implementation: plan mode lets you explore and get the user's sign-off on an approach before writing code, which prevents wasted effort. Entering it requires the user's consent.

Use it when any of these holds:
- new functionality, or a change to existing behavior or structure;
- several valid approaches, or an architectural choice between patterns or technologies;
- likely more than 2-3 files;
- requirements you must explore before you understand the scope;
- a choice the user would care about - plan instead of asking with user_interaction.
When unsure, plan.

Skip it only for few-line fixes, a single function with clear requirements, tasks the user specified in detail, and pure research (use subagent_send with subagent_type="explore" or read directly).

In plan mode, explore the code and its existing patterns (explore subagents via subagent_send for parallel research), design the approach, ask the user only what they must decide, write the plan to the session plan file - the only file you may edit - and call exit_plan_mode when ready to implement. For a non-trivial design, dispatch a plan subagent with subagent_send(subagent_type="plan") to pressure-test your draft independently before you exit; do not block on subagent_run or subagent_wait - fold its findings in when its report arrives.`

const exitPlanModeDescription = `Ask the user to approve the plan you have written to the session plan file (its path is in the plan-mode reminder); this tool takes no plan content. Use it only when planning an implementation that writes code, not after research. Resolve open questions with user_interaction first, and never ask there whether the plan is okay - calling this tool is that question.`

// NewPlanModeTools returns the enter/exit plan-mode tools as a pair. Exposed
// for cross-package wiring and integration tests; production registration
// happens via registerSessionAndMemoryTools.
func NewPlanModeTools(st *State, stateRoot string) (enter, exit *llm.Tool, err error) {
	enter, err = newEnterPlanModeTool(st, stateRoot, "")
	if err != nil {
		return nil, nil, err
	}
	exit, err = newExitPlanModeTool(st, stateRoot, "")
	if err != nil {
		return nil, nil, err
	}
	return enter, exit, nil
}

func newEnterPlanModeTool(st *State, stateRoot string, projectKeys ...string) (*llm.Tool, error) {
	// The plan directory no longer depends on the project KEY: it is the
	// session's project root's plans/ directory, and the root is taken from the
	// execution context (WithProjectRoot), which is the one place the run path
	// sets it. The variadic key stays for the registration signature.
	_ = projectKeys
	return llm.NewTool(
		"enter_plan_mode",
		enterPlanModeDescription,
		func(ctx context.Context, in *enterPlanModeInput) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if in == nil {
				in = &enterPlanModeInput{}
			}
			sid, err := sessionKey(ctx)
			if err != nil {
				return "", err
			}
			if hook := st.ActionHook(); hook != nil {
				if ApprovedActionIDFromContext(ctx) == "" {
					id, ok, err := hook(ctx, "enter_plan_mode", map[string]any{
						"session_id": sid,
						"action":     "enter",
						"reason":     strings.TrimSpace(in.Reason),
					})
					if err != nil {
						return "", err
					}
					if ok && id != "" {
						return "", &RequiresActionError{
							ActionID:   id,
							ActionKind: "enter_plan_mode",
							ToolName:   "enter_plan_mode",
							ToolInput:  in,
						}
					}
				}
			}
			prev, _ := state.Get(stateRoot, sid)
			// Detect re-entry: the session previously left plan mode and is coming
			// back. Guide the LLM to evaluate the existing plan first. Read it
			// before the switch, which clears the flag.
			isReentry := prev.HasExitedPlan
			// state.Switch is the one definition of the transition: it stashes
			// the mode being left for exit_plan_mode to restore and clears the
			// exited flag, matching what a mode switch from the UI does.
			if _, err := state.Switch(stateRoot, sid, state.ModePlan); err != nil {
				return "", err
			}
			projectRoot := ProjectRootFromContext(ctx)
			planDir := state.PlanDir(projectRoot, stateRoot)
			st.SetRuntimeSessionMode(ctx, sid, string(state.ModePlan), planDir)
			// An episode starts with no plan files of its own (Switch clears the
			// ownership on agent -> plan), so there is never an existing plan to
			// read here: the directory is shared with the improve skill and with
			// other conversations, and none of what sits there is this
			// conversation's current plan.
			nextSteps := "Explore the codebase, design the approach, then create a NEW NNN-<slug>.md plan file inside plan_dir, continuing the highest NNN already in plans/ + 1 (choose a slug based on the task, e.g. '001-add-auth-validation.md'). Add its row to plans/README.md. Then call exit_plan_mode."
			if isReentry {
				// Re-entering plan mode starts a fresh planning episode: the
				// earlier plans stay on disk and in the index, but they are not
				// this episode's set unless the model edits one of them.
				nextSteps = "Re-entering plan mode starts a fresh planning episode. Earlier plans stay in plans/ and its README.md index. Read them first if this continues earlier work; editing a plan file brings it into this episode's set, and a NEW NNN-<slug>.md file (highest NNN + 1) starts a fresh plan. Then call exit_plan_mode."
			}
			b, _ := json.Marshal(map[string]any{
				"mode":       "plan",
				"plan_file":  "",
				"reason":     strings.TrimSpace(in.Reason),
				"next_steps": nextSteps,
			})
			return string(b), nil
		},
	)
}

func newExitPlanModeTool(st *State, stateRoot string, projectKeys ...string) (*llm.Tool, error) {
	projectKey := ""
	if len(projectKeys) > 0 {
		projectKey = strings.TrimSpace(projectKeys[0])
	}
	return newExitPlanModeToolFor(st, stateRoot, projectKey, nil)
}

// actionKeptPlanOnly is the tool-package twin of turn.ActionKeptPlanOnly
// (the turn package imports this one, so it cannot be used here): it reads
// the same plan_only field out of an approved action's answer JSON.
func actionKeptPlanOnly(act *state.Action) bool {
	if act == nil || act.Status != state.ActionApproved {
		return false
	}
	var answer struct {
		PlanOnly bool `json:"plan_only"`
	}
	_ = json.Unmarshal([]byte(act.AnswerJSON), &answer)
	return answer.PlanOnly
}

// actionHandOffModel is the tool-package twin of turn.ActionHandOffModel
// (the turn package imports this one, so it cannot be used here): it reads
// the hand_off_model object out of an approved action's answer JSON. ok is
// false when the decision carried no hand-off, or named no model.
func actionHandOffModel(act *state.Action) (state.PlanHandOff, bool) {
	if act == nil || act.Status != state.ActionApproved {
		return state.PlanHandOff{}, false
	}
	var answer struct {
		HandOffModel *struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
			Effort   string `json:"effort"`
		} `json:"hand_off_model"`
	}
	_ = json.Unmarshal([]byte(act.AnswerJSON), &answer)
	if answer.HandOffModel == nil {
		return state.PlanHandOff{}, false
	}
	handOff := state.PlanHandOff{
		ModelID:  strings.TrimSpace(answer.HandOffModel.ID),
		Provider: strings.TrimSpace(answer.HandOffModel.Provider),
		Model:    strings.TrimSpace(answer.HandOffModel.Model),
		Effort:   strings.TrimSpace(answer.HandOffModel.Effort),
	}
	if handOff.Model == "" {
		return state.PlanHandOff{}, false
	}
	return handOff, true
}

// planFileTitle returns the plan file's first "# " heading, falling back to
// the file name when it has none.
func planFileTitle(planFile, fallback string) string {
	b, err := os.ReadFile(planFile)
	if err != nil {
		return fallback
	}
	for _, line := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(t, "# "))
		}
	}
	return fallback
}

// registerKeptPlanArtifact registers the kept plan file as a conversation
// artifact with origin 'plan' so the user can preview or download it. A
// registration failure is a warning only — the plan is already on disk, so
// the exit must not fail because the ledger could not be updated.
func registerKeptPlanArtifact(ctx context.Context, rt *AgentToolRuntime, planFile string) (map[string]any, bool) {
	if rt == nil || rt.Sess == nil {
		return nil, false
	}
	info, err := os.Stat(planFile)
	if err != nil || info.IsDir() {
		return nil, false
	}
	sum, kind, mimeType, preview, err := hashAndClassifyFile(planFile)
	if err != nil {
		slog.WarnContext(ctx, "kept-plan artifact classification failed", "path", planFile, "err", err)
		return nil, false
	}
	name := filepath.Base(planFile)
	row, err := rt.Sess.AddArtifact(ctx, state.Artifact{
		SessionID:  ConversationSessionIDFromContext(ctx),
		RunID:      RunIDFromContext(ctx),
		ToolCallID: ToolUseIDFromContext(ctx),
		Path:       planFile,
		Name:       name,
		Title:      planFileTitle(planFile, name),
		Kind:       kind,
		MIME:       mimeType,
		Preview:    preview,
		Size:       info.Size(),
		MTimeNS:    info.ModTime().UnixNano(),
		SHA256:     sum,
		Origin:     state.ArtifactOriginPlan,
	})
	if err != nil {
		slog.WarnContext(ctx, "kept-plan artifact registration failed", "path", planFile, "err", err)
		return nil, false
	}
	return map[string]any{
		"id": row.ID, "name": row.Name, "kind": row.Kind, "preview": row.Preview, "size": row.Size,
	}, true
}

// planExecuteContractSection and planSelfReviewSection are the two halves of the
// execution contract that an approved plan and an approved plan set share
// verbatim: a set is executed and reviewed under exactly the rules a single plan
// is, so these words exist once. planExecutionContractFormat and
// planSetExecutionContractFormat splice them in; changing either section moves
// both contracts, so both pinned renderings must be re-checked together.
const planExecuteContractSection = `## Execute against the approved contract

1. Run the plan's drift check first and compare load-bearing current-state excerpts with the live project. If the plan declares dependencies, confirm they are complete. Any load-bearing content mismatch, stale plan or missing dependency is a STOP that requires returning for reconciliation; no adaptation is allowed on that path.
2. Follow the steps in order. Run every verification command and confirm its expected result before moving on. Touch only in-scope files or deliverables and preserve unrelated user work.
3. Stop immediately and report when a plan STOP condition occurs, a required change falls out of scope, a load-bearing assumption is false, or verification still fails after a focused diagnosis and one justified retry. Do not hide a failure by weakening its test.
4. Only a non-load-bearing detail that triggers no drift or STOP condition may be adapted, and only when intent, scope, public behavior and done criteria remain unchanged. Record the adaptation and its evidence; every other deviation returns for reconciliation instead of being patched locally.`

const planSelfReviewSection = `## Review your own work before claiming completion

- Re-run every done criterion; do not rely on an earlier step's success.
- Inspect the complete change set and compare it with the scope. Any unjustified out-of-scope change fails review.
- Read the actual changes and the new tests. Confirm they solve the stated problem, follow project conventions, and assert behavior that could regress rather than merely making a command pass.
- Use independent verification when available and useful, but the primary agent remains responsible for the verdict. After two edit-and-review cycles without convergence, stop and report instead of patching indefinitely.`

// planExecutionContractFormat is the one execution contract an approved plan
// hands back to the primary agent: it arrives immediately in the exit_plan_mode
// result and again as the recurring implementation reminder, so office
// conversations cannot drift onto a second, shorter set of rules. The two
// placeholders are the plan file path and state.ImplementationHeading.
const planExecutionContractFormat = `You are the primary executor of an approved plan. The plan file is:

  %s

It remains writable in this mode; keep the original plan readable beside the implementation record.

You own implementation and review in the current approved workspace. Do not create a separate executor, worktree, branch, commit, merge or push unless the user or approved plan explicitly requires it.` +
	"\n\n" + planExecuteContractSection +
	"\n\n" + planSelfReviewSection +
	"\n\n" + `## Close the plan loop

Before the final answer, mark each plan task done, partially done or not done and append exactly the heading %s. Record what landed and where, every deviation and why, anything not done, and each verification result. Update a backlog index only when the plan's own workflow assigns that status update to the executor.

Finish with this report structure; omit STOPPED BECAUSE unless stopped:

STATUS: COMPLETE | STOPPED
STEPS: per step — done/skipped + verification result
STOPPED BECAUSE: the exact condition and observation
FILES CHANGED: list
NOTES: deviations, surprises, judgment calls and anything left unresolved`

// ApprovedPlanExecutionPrompt is the contract the primary agent executes an
// approved plan under. It is returned to the model only: it never reaches a
// human-readable approval card.
func ApprovedPlanExecutionPrompt(planFile string) string {
	return fmt.Sprintf(planExecutionContractFormat, planFile, state.ImplementationHeading)
}

// planSetExecutionContractFormat is planExecutionContractFormat for a set: the
// same contract, closed over every phase. The placeholders are the index path
// (%[1]s), the phase paths in execution order (%[2]s, one two-space-indented
// path per line) and state.ImplementationHeading (%[3]s).
const planSetExecutionContractFormat = `You are the primary executor of an approved plan set. The index is:

  %[1]s

The phase files, in execution order:

%[2]s

They remain writable in this mode; keep each original plan readable beside its implementation record.

You own implementation and review in the current approved workspace. Do not create a separate executor, worktree, branch, commit, merge or push unless the user or approved plan explicitly requires it.

Run each phase's drift check when you start that phase; a later phase's baseline may assume earlier phases landed.` +
	"\n\n" + planExecuteContractSection +
	"\n\n" + planSelfReviewSection +
	"\n\n" + `## Close the plan loop

Work the phases in the order listed. Before the final answer, mark each plan task done, partially done or not done and append exactly the heading %[3]s to EACH phase file as you finish it. Record what landed and where, every deviation and why, anything not done, and each verification result. Update the README.md status table row for each phase as it lands (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours. The set is complete when every phase carries its record.

Finish with this report structure; omit STOPPED BECAUSE unless stopped:

STATUS: COMPLETE | STOPPED
STEPS: per phase, per step — done/skipped + verification result
STOPPED BECAUSE: the exact condition and observation
FILES CHANGED: list
NOTES: deviations, surprises, judgment calls and anything left unresolved`

// ApprovedPlanSetExecutionPrompt is the contract the primary agent executes an
// approved plan set under: the rules a single plan runs under, applied to every
// phase in NNN order and closed with an implementation record on each.
func ApprovedPlanSetExecutionPrompt(entry string, phases []string) string {
	return fmt.Sprintf(planSetExecutionContractFormat, entry, phasePathBlock(phases), state.ImplementationHeading)
}

// phasePathBlock renders phase files one per line, two spaces in, the way both
// set contracts list them.
func phasePathBlock(phases []string) string {
	lines := make([]string, 0, len(phases))
	for _, p := range phases {
		lines = append(lines, "  "+p)
	}
	return strings.Join(lines, "\n")
}

// The hand-off contract comes in two variants that differ in one thing:
// where the executor works. With a git history to start from, the executor
// works in a worktree of its own (plan 283); with none — the project sits
// outside any repository, or inside one that has no commit yet — it works
// in place, directly in the project directory (plan 439). Both variants are
// the twin of the execution contract above and move with it, and every
// sentence they share is written once here. planHandOffBeforeDispatchSection,
// planHandOffExecutorPreamble, planHandOffReportFormat, planHandOffReviewSection
// and planHandOffVerdictSection are the worktree variant's parts, spliced in
// whole by both the single-plan and the plan-set contract; their
// planHandOffInPlace… counterparts say the same things for the in-place
// variant. handOffWording names which set a rendering uses.
const planHandOffBeforeDispatchHeading = `## Before you dispatch

`

const planHandOffPreambleOpen = `You are the executor for the implementation plan below. `

const planHandOffPreambleSteps = ` Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles.`

const planHandOffPreambleSkipsIndex = ` Skip any instruction to update a backlog index or the plan file: your reviewer maintains them.`

const planHandOffPreambleBeforeReporting = ` Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.`

const planHandOffReportHead = `3. This report format:
   STATUS: COMPLETE | STOPPED
`

const planHandOffReportMiddle = `   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
`

const planHandOffReportTail = `   NOTES: deviations, surprises, judgment calls`

const planHandOffReviewHeading = `## Review: your real job

`

const planHandOffNeverFix = ` Never fix anything yourself.`

const planHandOffDoNotTrust = `. Do not trust the report: verify.`

const planHandOffOutOfScopeFails = ` Any change outside scope fails review.`

const planHandOffJudgeIt = ` Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.`

const planHandOffAuditAndDeviations = `4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.`

const planHandOffBeforeDispatchSection = planHandOffBeforeDispatchHeading + `1. Confirm the project is a git repository: "git rev-parse --show-toplevel" must succeed. If it does not, stop and tell the user this hand-off needs a git repository.
2. Run the plan's drift check yourself in the current checkout, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching.
3. Run "git status --porcelain". A new worktree starts from the last commit, so uncommitted changes in files the plan touches will not be in it. If there are any, ask the user with user_interaction whether to proceed from the last commit or to wait. Never commit, stash or discard their changes yourself.`

const planHandOffExecutorPreamble = planHandOffPreambleOpen + `Work only inside the git worktree named above.` + planHandOffPreambleSteps +
	` A fresh worktree has no installed dependencies or build output: install and build what the verification commands need first. Commit your work in the worktree, on its own branch, following the plan's git workflow when it has one; never push, merge or touch any other branch.` +
	planHandOffPreambleSkipsIndex + planHandOffPreambleBeforeReporting

const planHandOffReportFormat = planHandOffReportHead + `   WORKTREE: path and branch
` + planHandOffReportMiddle + `   FILES CHANGED: list
` + planHandOffReportTail

const planHandOffReviewSection = planHandOffReviewHeading + `Run your checks inside the executor's worktree; it is isolated and disposable.` + planHandOffNeverFix + `

1. Re-run every done criterion of the plan in the worktree` + planHandOffDoNotTrust + `
2. Scope: compare "git -C <worktree> diff --stat <base>..HEAD" and "git -C <worktree> status --porcelain" with the plan's in-scope list, where <base> is the commit the worktree started from.` + planHandOffOutOfScopeFails + `
3. Read the full diff.` + planHandOffJudgeIt + `
` + planHandOffAuditAndDeviations

const planHandOffVerdictSection = `## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.`

const planHandOffInPlaceBeforeDispatchSection = planHandOffBeforeDispatchHeading + `1. Run the plan's drift check yourself in the project directory, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching. If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.`

const planHandOffInPlaceExecutorPreamble = planHandOffPreambleOpen + `Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch.` + planHandOffPreambleSteps +
	` Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there.` +
	planHandOffPreambleSkipsIndex +
	` If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue.` +
	planHandOffPreambleBeforeReporting

const planHandOffInPlaceReportFormat = planHandOffReportHead + planHandOffReportMiddle + `   FILES CHANGED: list, with what changed in each file
` + planHandOffReportTail

const planHandOffInPlaceReviewSection = planHandOffReviewHeading + `Run your checks in the project directory, where the executor worked.` + planHandOffNeverFix + `

1. Re-run every done criterion of the plan there` + planHandOffDoNotTrust + `
2. Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list.` + planHandOffOutOfScopeFails + `
3. Read every changed file where the executor says it changed something.` + planHandOffJudgeIt + `
` + planHandOffAuditAndDeviations

// The sentences that differ between the two variants and say the same thing
// in the single-plan and the plan-set contract.
const planHandOffWorktreeWhere = `in its own git worktree`

const planHandOffInPlaceWhere = `directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work`

const planHandOffInPlaceLeadRule = `Never initialize a repository, commit or discard anything in the project yourself.`

const planHandOffWorktreeRecord = `the worktree path and branch, the executor's commits`

const planHandOffInPlaceWhereToWork = `1. Where to work. Do not pass a "worktree" argument: there is no git history to start one from, so the dispatch runs the executor directly in the project directory and every edit lands in the project's own files. Your brief tells the executor that it works in place; never ask it to create a repository, a worktree or a branch.`

// handOffWording is the part of the hand-off contract that says where the
// executor works. The two contract formats splice it in and hold every other
// sentence once; handOffInWorktree and handOffInPlace are the two sets.
type handOffWording struct {
	// leadWhere and setLeadWhere complete "One executor subagent … does, on
	// <model>, …" in the single-plan and the plan-set contract: where the
	// executor works. Only the worktree's set variant says "each", since
	// every phase gets a worktree of its own.
	leadWhere    string
	setLeadWhere string
	// leadRule and setLeadRule close the opening paragraph with what the tech
	// lead must never do itself.
	leadRule    string
	setLeadRule string
	// beforeDispatch is the whole "## Before you dispatch" section.
	beforeDispatch string
	// whereToWork and setWhereToWork are item 1 of the dispatch brief.
	whereToWork    string
	setWhereToWork string
	// preamble is item 2 of the dispatch brief, word for word.
	preamble string
	// reportFormat is item 3 of the dispatch brief.
	reportFormat string
	// review is the whole "## Review: your real job" section.
	review string
	// setPhaseHandover closes the plan set's per-phase waiting rule with where
	// the next phase starts from.
	setPhaseHandover string
	// record and setRecord are what "Record the verdict, …" names next.
	record    string
	setRecord string
	// changes and setChanges are the report line under VERDICT that says where
	// the work landed.
	changes    string
	setChanges string
}

var handOffInWorktree = handOffWording{
	leadWhere:        planHandOffWorktreeWhere,
	setLeadWhere:     `each ` + planHandOffWorktreeWhere,
	leadRule:         `Never merge, push, rebase or commit on the user's current branch, and never remove the executor's worktree or branch: merging is the user's decision.`,
	setLeadRule:      `Never merge, push, rebase or commit on the user's current branch, and never remove an executor's worktree or branch: merging is the user's decision.`,
	beforeDispatch:   planHandOffBeforeDispatchSection,
	whereToWork:      `1. Where to work. Pick a short kebab-case name after the plan (the plan file name is the natural source) and pass it as subagent_run's "worktree" argument. The dispatch creates <main worktree>/.worktrees/<name> on a new branch <name> from HEAD and runs the executor inside it: every read, edit, command and commit happens there and nowhere else. Your brief tells the executor it is already in that worktree; never ask it to create one.`,
	setWhereToWork:   `1. Where to work. Pick a short kebab-case name after the phase file (the phase file name is the natural source) and pass it as subagent_run's "worktree" argument. The dispatch creates <main worktree>/.worktrees/<name> on a new branch <name> from HEAD and runs the executor inside it: every read, edit, command and commit happens there and nowhere else. Your brief tells the executor it is already in that worktree; never ask it to create one.`,
	preamble:         planHandOffExecutorPreamble,
	reportFormat:     planHandOffReportFormat,
	review:           planHandOffReviewSection,
	setPhaseHandover: `When a phase depends on an earlier phase's work being merged into the checkout the next worktree starts from, tell the user it is ready to merge and wait for them with user_interaction; never merge it yourself.`,
	record:           planHandOffWorktreeRecord,
	setRecord:        planHandOffWorktreeRecord,
	changes:          `WORKTREE: path and branch (merging it is the user's decision)`,
	setChanges:       `WORKTREE: per phase — path and branch (merging them is the user's decision)`,
}

var handOffInPlace = handOffWording{
	leadWhere:        planHandOffInPlaceWhere,
	setLeadWhere:     planHandOffInPlaceWhere,
	leadRule:         planHandOffInPlaceLeadRule,
	setLeadRule:      planHandOffInPlaceLeadRule,
	beforeDispatch:   planHandOffInPlaceBeforeDispatchSection,
	whereToWork:      planHandOffInPlaceWhereToWork,
	setWhereToWork:   planHandOffInPlaceWhereToWork,
	preamble:         planHandOffInPlaceExecutorPreamble,
	reportFormat:     planHandOffInPlaceReportFormat,
	review:           planHandOffInPlaceReviewSection,
	setPhaseHandover: `Each phase's work is already in the project's files, so the next executor starts from them as they are.`,
	record:           `that the work was done in place with nothing committed`,
	setRecord:        `that the phase was done in place with nothing committed`,
	changes:          `CHANGES: in place in the project directory, nothing committed`,
	setChanges:       `CHANGES: per phase — in place in the project directory, nothing committed`,
}

// planHandOffContractFormat is the contract a handed-off plan runs under,
// written after the improve skill's execute variant (owner 2026-11-10): the
// primary agent stays as the tech lead, one executor subagent does the work
// on the chosen model, and the verdict is the tech lead's own review. Where
// the executor works — its own git worktree, or in place (plan 439) — is the
// wording's (handOffWording); the format holds only what both variants say
// alike. The placeholders are the plan file path (%[1]s), the model's display
// name (%[2]s, used twice), the model-and-level argument clause passed to
// subagent_run (%[3]s: always the configured row id, plus reasoning_effort
// when the approval named one), state.ImplementationHeading (%[4]s) and the
// wording, in field order (%[5]s to %[13]s).
const planHandOffContractFormat = `You are the tech lead for an approved plan. The user handed its implementation to another model, %[2]s. The plan file is:

  %[1]s

It remains writable in this mode; keep the original plan readable beside the implementation record.

You do not implement the plan yourself. One executor subagent does, on %[2]s, %[5]s. You dispatch it, review its work the way a tech lead reviews a pull request against its spec, and give the verdict. %[6]s

%[7]s

## Dispatch exactly one executor

Read the whole plan file now. Call subagent_run with subagent_type "general-purpose", %[3]s, a short title, and a task made of these four parts, in order:

The model and thinking level in that call are the user's own approval choices: pass them exactly as written. Never substitute another model or thinking level, and never add a thinking level the call does not name.

%[8]s
2. This preamble, word for word:
   %[9]s
%[10]s
4. The plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

%[11]s

` + planHandOffVerdictSection + `

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading %[4]s to the plan file. Record the verdict, %[12]s, every deviation and why, anything not done, and each verification result you ran yourself.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
%[13]s
CHECKS: each done criterion - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`

// handOffRunsInPlace decides where an approved hand-off's executor works.
// It is true — the executor works directly in the project directory — when
// the project root is outside any repository, or inside one that has no
// commit for a worktree to start from (a fresh `git init` answers
// `git worktree list` with a root and an all-zero HEAD, and the dispatch
// would then fail on `worktree add … HEAD`). A test swaps it to pin either
// contract without building a repository fixture.
var handOffRunsInPlace = defaultHandOffRunsInPlace

func defaultHandOffRunsInPlace(ctx context.Context, projectRoot string) bool {
	root := MainWorktreeRoot(ctx, projectRoot)
	return root == "" || !repoHasCommit(ctx, root)
}

// repoHasCommit reports whether the repository at dir has a commit a new
// worktree can be checked out from: HEAD resolves there.
func repoHasCommit(ctx context.Context, dir string) bool {
	out, err := shellDiffRun(ctx, shellDiffDiscoveryEnv(), worktreeGitTimeout, nil,
		"-C", dir, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil && strings.TrimSpace(out) != ""
}

// handOffWordingFor picks the wording of the variant an approved hand-off
// runs under.
func handOffWordingFor(inPlace bool) handOffWording {
	if inPlace {
		return handOffInPlace
	}
	return handOffInWorktree
}

// HandOffPlanExecutionPrompt is the contract the tech lead executes a handed-
// off plan under. modelRef is the configured row id, never a provider/model
// pair; effort is the level the user picked on the approval card ("" when
// they picked none). Both travel to the dispatch through this prompt: the
// model passes them as subagent_run's model and reasoning_effort arguments,
// and the dispatch never reads them back from session state. inPlace selects
// the variant whose executor works directly in the project directory; false
// is the variant whose executor works in its own git worktree.
func HandOffPlanExecutionPrompt(planFile, modelDisplay, modelRef, effort string, inPlace bool) string {
	w := handOffWordingFor(inPlace)
	return fmt.Sprintf(planHandOffContractFormat, planFile, modelDisplay, handOffArgs(modelRef, effort), state.ImplementationHeading,
		w.leadWhere, w.leadRule, w.beforeDispatch, w.whereToWork, w.preamble, w.reportFormat, w.review, w.record, w.changes)
}

// handOffArgs is the model-and-level clause every hand-off contract passes to
// subagent_run: always the configured row id, plus reasoning_effort when the
// approval named a level.
func handOffArgs(modelRef, effort string) string {
	args := fmt.Sprintf("model %q", modelRef)
	if effort = strings.TrimSpace(effort); effort != "" {
		args += fmt.Sprintf(", reasoning_effort %q", effort)
	}
	return args
}

// planSetHandOffContractFormat is planHandOffContractFormat for a set: one
// executor subagent per phase, dispatched in NNN order, reviewed and approved
// phase by phase, each in its own git worktree or each in place (plan 439).
// The placeholders are the index path (%[1]s), the model's display name
// (%[2]s, used twice), the phase paths in execution order (%[3]s), the
// model-and-level argument clause (%[4]s), state.ImplementationHeading (%[5]s)
// and the wording (%[6]s to %[15]s).
const planSetHandOffContractFormat = `You are the tech lead for an approved plan set. The user handed its implementation to another model, %[2]s. The index is:

  %[1]s

The phase files, in execution order:

%[3]s

They remain writable in this mode; keep each original plan readable beside its implementation record.

You do not implement the set yourself. One executor subagent per phase does, on %[2]s, %[6]s. You dispatch them in the order listed, review each one's work the way a tech lead reviews a pull request against its spec, and give the verdict. %[7]s

%[8]s

## Dispatch one executor per phase

Read the whole phase file now. For each phase in the order listed, call subagent_run with subagent_type "general-purpose", %[4]s, a short title naming the phase, and a task made of these four parts, in order:

The model and thinking level in every call are the user's own approval choices: pass them exactly as written, the same on every call. Never substitute another model or thinking level, and never add a thinking level the call does not name.

%[9]s
2. This preamble, word for word:
   %[10]s
%[11]s
4. The phase plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

Wait for each executor's report and give its verdict before dispatching the next phase. APPROVE: continue to the next phase. BLOCK: stop; do not dispatch the remaining phases. %[12]s

%[13]s

` + planHandOffVerdictSection + `

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading %[5]s to EACH phase file as its verdict lands. Record the verdict, %[14]s, every deviation and why, anything not done, and each verification result you ran yourself. Update the README.md status table row for each phase (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
%[15]s
CHECKS: each done criterion of each phase - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`

// HandOffPlanSetExecutionPrompt is the contract the tech lead executes a handed-
// off plan set under: the same model-and-level clause as the single-plan
// contract, applied per phase, and — as there — the user decides any merge
// when the executors worked in worktrees. inPlace selects the variant whose
// executors work directly in the project directory.
func HandOffPlanSetExecutionPrompt(entry string, phases []string, modelDisplay, modelRef, effort string, inPlace bool) string {
	w := handOffWordingFor(inPlace)
	return fmt.Sprintf(planSetHandOffContractFormat, entry, modelDisplay, phasePathBlock(phases), handOffArgs(modelRef, effort), state.ImplementationHeading,
		w.setLeadWhere, w.setLeadRule, w.beforeDispatch, w.setWhereToWork, w.preamble, w.reportFormat, w.setPhaseHandover, w.review, w.setRecord, w.setChanges)
}

// newExitPlanModeToolFor is newExitPlanModeTool for a concrete runtime. A nil
// rt keeps the historical coding behaviour; an office runtime refuses the
// call outside plan mode (the user enters plan mode explicitly, the wrapper
// only offers the tool while they are there) and honours a "keep the plan
// only" approval by leaving plan mode without asking the model to carry the
// plan out.
//
// projectKey stays as the registration seam's argument; the plan directory
// resolves from the session's project ROOT on the execution context
// (WithProjectRoot), not from the key, because plans now live inside the project
// rather than in a key-named directory under the state root.
func newExitPlanModeToolFor(st *State, stateRoot, projectKey string, rt *AgentToolRuntime) (*llm.Tool, error) {
	_ = projectKey
	return llm.NewTool(
		"exit_plan_mode",
		exitPlanModeDescription,
		func(ctx context.Context, in *struct{}) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			sid, err := sessionKey(ctx)
			if err != nil {
				return "", err
			}
			// Office guard, before any approval is requested: office only
			// offers exit_plan_mode while the user has the conversation in
			// plan mode, so a call in agent mode is the model hallucinating
			// the tool. A missing state file reads as agent mode and refuses
			// the same way.
			//
			// An approved replay is exempt: it is the engine finishing the
			// decision the user just made, not the model raising the gate on
			// its own. The gateway switches the conversation out of plan mode
			// as part of honouring the approval (turn.PlanModeForAction, in
			// resumeGatewayRun) and only then re-runs this call, so reading
			// the mode here would turn an approved exit into a failed call.
			// Skipping the guard for the replay does not widen the rule: a
			// call the model makes in agent mode still carries no approved
			// action id and is refused exactly as before.
			if rt != nil && rt.ProjectType == state.ProjectTypeOffice && strings.TrimSpace(ApprovedActionIDFromContext(ctx)) == "" {
				if cur, _ := state.Get(stateRoot, sid); cur.Mode != state.ModePlan {
					return "", fmt.Errorf("exit_plan_mode is only available while the user has this conversation in plan mode")
				}
			}
			hook := st.ActionHook()
			if hook == nil {
				return "", fmt.Errorf("exit_plan_mode approval unavailable")
			}
			id, ok, err := hook(ctx, "exit_plan_mode", map[string]any{
				"session_id":          sid,
				"action":              "exit",
				"force_tool_approval": true,
				"approval_reason":     "exit_plan_mode_requires_user_approval",
			})
			if err != nil {
				return "", err
			}
			if ok && id != "" {
				return "", &RequiresActionError{
					ActionID:   id,
					ActionKind: "exit_plan_mode",
					ToolName:   "exit_plan_mode",
					ToolInput:  nil,
				}
			}
			if strings.TrimSpace(id) == "" {
				return "", fmt.Errorf("exit_plan_mode approval unavailable")
			}
			prev, _ := state.Get(stateRoot, sid)
			restored := prev.PrePlanMode
			if strings.TrimSpace(string(restored)) == "" {
				restored = state.ModeAgent
			}
			planSID := PlanSessionIDFromContext(ctx)
			projectRoot := ProjectRootFromContext(ctx)
			planDir := state.PlanDir(projectRoot, stateRoot)
			// The exit is about the plan files THIS conversation wrote this
			// episode: ownership, never the newest file in the shared directory.
			planSet := state.PlanSetForSession(projectRoot, stateRoot, planSID)
			planFile := planSet.EntryPath()
			if rt != nil && rt.Actions != nil {
				actionID := strings.TrimSpace(id)
				if actionID == "" {
					actionID = ApprovedActionIDFromContext(ctx)
				}
				planOnly := false
				var handOff state.PlanHandOff
				handedOff := false
				if actionID != "" {
					if act, err := rt.Actions.Get(ctx, actionID); err == nil {
						planOnly = actionKeptPlanOnly(act)
						handOff, handedOff = actionHandOffModel(act)
					}
				}
				if handedOff {
					// The user handed the plan's implementation to another model:
					// leave plan mode the way an approved exit does and record the
					// row, so the recurring reminder is this contract rather than
					// the self-execution one. The conversation's own model stays —
					// the primary agent is the tech lead, the chosen row runs the
					// executor subagent.
					//
					// Where the executor works is settled here, once, from the
					// project root the plan was written under: with no repository
					// that can start a worktree, the hand-off runs in place (plan
					// 439), and the recurring reminder reads the recorded fact back.
					handOff.InPlace = handOffRunsInPlace(ctx, strings.TrimSpace(projectRoot))
					if _, err := state.HandOffPlan(stateRoot, sid, restored, handOff); err != nil {
						return "", err
					}
					st.SetRuntimeSessionMode(ctx, sid, string(restored), planDir)
					display := llm.FormatProviderModel(handOff.Provider, handOff.Model)
					ref := strings.TrimSpace(handOff.ModelID) // B1 guarantees a row id
					handOffModel := map[string]any{"id": handOff.ModelID, "provider": handOff.Provider, "model": handOff.Model}
					if eff := strings.TrimSpace(handOff.Effort); eff != "" {
						handOffModel["effort"] = eff
					}
					result := map[string]any{
						"mode":           string(restored),
						"plan_file":      planFile,
						"hand_off_model": handOffModel,
						"message":        "Exited plan mode. The user handed this plan to " + display + ": dispatch one executor subagent on that model to carry it out in its own git worktree, then review its work. Do not implement the plan yourself.",
						"on_completion":  HandOffPlanExecutionPrompt(planFile, display, ref, handOff.Effort, handOff.InPlace),
					}
					if planSet.IsSet() {
						result["plan_files"] = planSet.PhasePaths()
						result["message"] = "Exited plan mode. The user handed this plan set to " + display + ": dispatch one executor subagent per phase in NNN order on that model, each in its own git worktree, then review each one's work. Do not implement the plans yourself."
						result["on_completion"] = HandOffPlanSetExecutionPrompt(planFile, planSet.PhasePaths(), display, ref, handOff.Effort, handOff.InPlace)
					}
					if handOff.InPlace {
						// No git history to start a worktree from: the executor works
						// directly in the project directory (plan 439).
						result["message"] = "Exited plan mode. The user handed this plan to " + display + ": dispatch one executor subagent on that model to carry it out directly in the project directory, then review its work. Do not implement the plan yourself."
						if planSet.IsSet() {
							result["message"] = "Exited plan mode. The user handed this plan set to " + display + ": dispatch one executor subagent per phase in NNN order on that model, each directly in the project directory, then review each one's work. Do not implement the plans yourself."
						}
					}
					b, _ := json.Marshal(result)
					return string(b), nil
				}
				if planOnly {
					// The plan itself is the deliverable: leave plan mode the
					// way an approved exit does, but record that nothing
					// should nudge the model into implementing the plan.
					if _, err := state.KeepPlanOnly(stateRoot, sid, restored); err != nil {
						return "", err
					}
					st.SetRuntimeSessionMode(ctx, sid, string(restored), planDir)
					result := map[string]any{
						"mode":      string(restored),
						"plan_file": planFile,
						"plan_only": true,
						"message":   "The user kept this plan as the deliverable and does not want it carried out now. Do not start any of its tasks or create any other file. Reply in one or two sentences: where the plan is and that you can carry it out whenever they ask.",
					}
					if art, ok := registerKeptPlanArtifact(ctx, rt, planFile); ok {
						result["artifact"] = art
					}
					if planSet.IsSet() {
						arts := make([]map[string]any, 0, len(planSet.Phases))
						for _, phase := range planSet.Phases {
							if art, ok := registerKeptPlanArtifact(ctx, rt, phase.Path); ok {
								arts = append(arts, art)
							}
						}
						result["plan_files"] = planSet.PhasePaths()
						if len(arts) > 0 {
							result["artifacts"] = arts
						}
					}
					b, _ := json.Marshal(result)
					return string(b), nil
				}
			}
			// Switch records the exit so the next enter_plan_mode detects a
			// re-entry — but only when this actually left plan mode, so calling
			// exit_plan_mode outside plan mode no longer fakes one.
			if _, err := state.Switch(stateRoot, sid, restored); err != nil {
				return "", err
			}
			// Keep the plan directory writable in the restored mode so the agent
			// can close the loop by recording the implementation status in the
			// plan file once the work is done.
			st.SetRuntimeSessionMode(ctx, sid, string(restored), planDir)
			// Keep the LLM-facing payload minimal: only the restored mode, the
			// plan file reference, and a human-readable confirmation message.
			// The execution contract rides in on_completion, which is for the
			// model only and is rendered nowhere.
			result := map[string]any{
				"mode":          string(restored),
				"plan_file":     planFile,
				"message":       "Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan in " + planFile + ".",
				"on_completion": ApprovedPlanExecutionPrompt(planFile),
			}
			if planSet.IsSet() {
				result["plan_files"] = planSet.PhasePaths()
				result["message"] = "Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan set (" + strconv.Itoa(len(planSet.Phases)) + " phase files in NNN order); the index is " + planFile + "."
				result["on_completion"] = ApprovedPlanSetExecutionPrompt(planFile, planSet.PhasePaths())
			}
			b, _ := json.Marshal(result)
			return string(b), nil
		},
	)
}

type memoriesAddAdHocNoteInput struct {
	Filename string  `json:"filename" jsonschema:"minLength=4,maxLength=83,pattern=^[a-z0-9][a-z0-9-]*\\.md$" jsonschema_description:"Note filename: a lowercase-hyphen slug ending in .md (for example prefer-concise-updates.md). The tool adds the actual UTC timestamp and stores it under extensions/ad_hoc/notes/."`
	Note     string  `json:"note" jsonschema:"minLength=1,description=Verbatim Markdown note to append to the ad-hoc memory notes."`
	Scope    *string `json:"scope,omitempty" jsonschema:"enum=project,enum=global" jsonschema_description:"project (default) for this project; global only for the user's own preferences that apply in every project."`
}

// The optional fields below carry `json:",omitempty"` so the reflected schema
// leaves them out of `required` and the model may omit them. Without it every
// property is reflected as required, which forces the model to invent a value
// for parameters it does not want — most visibly `cursor`, whose only plausible
// "no cursor" string is `""`, which the backend then rejects as not a
// non-negative integer.
type memoriesListInput struct {
	Path       *string `json:"path,omitempty" jsonschema_description:"Directory or file path relative to this project's memory root (the base path shown in the memory instructions), e.g. extensions/ad_hoc/notes for the ad-hoc notes. Never include a memories/ or projects/<key>/ prefix. Omit to list the root."`
	Cursor     *string `json:"cursor,omitempty" jsonschema_description:"Verbatim next_cursor from a previous memories_list response. Omit to start at the first page."`
	MaxResults *int    `json:"max_results,omitempty" jsonschema:"minimum=1" jsonschema_description:"Maximum entries to return. Omit for the default page size."`
}

type memoriesReadInput struct {
	Path       string `json:"path" jsonschema_description:"File path relative to this project's memory root (the base path shown in the memory instructions), e.g. extensions/ad_hoc/notes/<filename>.md for an ad-hoc note. Never include a memories/ or projects/<key>/ prefix."`
	LineOffset *int   `json:"line_offset,omitempty" jsonschema:"minimum=1" jsonschema_description:"1-indexed line to start reading from. Omit to read from the first line."`
	MaxLines   *int   `json:"max_lines,omitempty" jsonschema:"minimum=1" jsonschema_description:"Maximum lines to return. Omit to read to the end of the file."`
}

type memoriesSearchInput struct {
	Queries []string `json:"queries" jsonschema:"minItems=1" jsonschema_description:"Words to search memories for. Each is split into terms, and a memory is recalled when it shares one."`
	Path    *string  `json:"path,omitempty" jsonschema_description:"Directory or file path relative to this project's memory root to restrict the search to, e.g. extensions/ad_hoc/notes for the ad-hoc notes. Never include a memories/ or projects/<key>/ prefix. Omit to search this project's memory; prefix global/ to search the user's cross-project preferences."`
}

// addAdHocNoteResponse hands the model back the path the note actually landed
// on. The tool takes a bare filename but the note is stored under
// extensions/ad_hoc/notes/, so without this the model reads back the filename
// it passed in and memories_read reports "was not found".
type addAdHocNoteResponse struct {
	Path string `json:"path"`
}

func newDedicatedMemoryTools(_ *State, runtime *AgentToolRuntime) ([]*llm.Tool, error) {
	backend, err := memoryBackend(runtime)
	if err != nil {
		return nil, err
	}
	// Empty for a session with no project identity, which keeps the scope
	// prefix fallback out of play rather than guessing a project.
	projectKey := strings.TrimSpace(runtime.ProjectKey)
	add, err := llm.NewTool("memories_add_ad_hoc_note", memoriesAddAdHocNoteDescription, func(ctx context.Context, input *memoriesAddAdHocNoteInput) (addAdHocNoteResponse, error) {
		if input == nil {
			return addAdHocNoteResponse{}, fmt.Errorf("input is required")
		}
		scope := memory.AdHocNoteScopeProject
		if input.Scope != nil {
			scope = memory.AddAdHocNoteScope(strings.TrimSpace(*input.Scope))
		}
		filename, err := memory.StampNoteFilename(input.Filename, time.Now())
		if err != nil {
			recordMemoryToolCall("add_ad_hoc_note", "ad_hoc_notes:"+string(scope), false, "unknown")
			return addAdHocNoteResponse{}, err
		}
		path, err := backend.AddAdHocNote(scope, filename, input.Note)
		recordMemoryToolCall("add_ad_hoc_note", "ad_hoc_notes:"+string(scope), err == nil, "unknown")
		return addAdHocNoteResponse{Path: path}, err
	})
	if err != nil {
		return nil, err
	}
	add.Use(strictMemoryArguments[memoriesAddAdHocNoteInput]())
	list, err := llm.NewTool("memories_list", "List immediate files and directories under a path in the Forebrain Harness memories store.", func(ctx context.Context, input *memoriesListInput) (memory.ListResponse, error) {
		if input == nil {
			input = &memoriesListInput{}
		}
		maxResults := memory.MaxListResults
		if input.MaxResults != nil {
			if *input.MaxResults < 1 {
				return memory.ListResponse{}, fmt.Errorf("max_results must be a positive integer")
			}
			maxResults = *input.MaxResults
		}
		listAt := func(path string) (memory.ListResponse, error) {
			return backend.List(memory.ListRequest{Path: &path, Cursor: input.Cursor, MaxResults: maxResults})
		}
		response, err := backend.List(memory.ListRequest{Path: input.Path, Cursor: input.Cursor, MaxResults: maxResults})
		scope := memoryToolOptionalScope(input.Path, "root")
		if input.Path != nil {
			var path string
			path, response, err = retryMemoryPath(*input.Path, projectKey, response, err, listAt)
			scope = memoryToolScope(path)
		}
		recordMemoryToolCall("list", scope, err == nil, memoryTruncatedTag(response.Truncated, err == nil))
		return response, memoryNotFoundHint(err)
	})
	if err != nil {
		return nil, err
	}
	list.Use(strictMemoryArguments[memoriesListInput]())
	read, err := llm.NewTool("memories_read", "Read a Forebrain Harness memory file by relative path, optionally starting at a 1-indexed line offset and limiting the number of lines returned. At most 2,000 tokens come back per call; narrow with line_offset/max_lines.", func(ctx context.Context, input *memoriesReadInput) (memory.ReadResponse, error) {
		if input == nil {
			return memory.ReadResponse{}, fmt.Errorf("input is required")
		}
		lineOffset := 1
		if input.LineOffset != nil {
			if *input.LineOffset < 1 {
				return memory.ReadResponse{}, fmt.Errorf("line_offset must be a 1-indexed line number")
			}
			lineOffset = *input.LineOffset
		}
		if input.MaxLines != nil && *input.MaxLines < 1 {
			return memory.ReadResponse{}, fmt.Errorf("max_lines must be a positive integer")
		}
		readAt := func(path string) (memory.ReadResponse, error) {
			return backend.Read(memory.ReadRequest{Path: path, LineOffset: lineOffset, MaxLines: input.MaxLines, MaxTokens: memory.ToolReadMaxTokens})
		}
		response, err := readAt(input.Path)
		path, response, err := retryMemoryPath(input.Path, projectKey, response, err, readAt)
		recordMemoryToolCall("read", memoryToolScope(path), err == nil, memoryTruncatedTag(response.Truncated, err == nil))
		return response, memoryNotFoundHint(err)
	})
	if err != nil {
		return nil, err
	}
	read.Use(strictMemoryArguments[memoriesReadInput]())
	search, err := llm.NewTool("memories_search", "Search memories by the words a memory would contain, not an exact phrase: any shared word recalls it, the most relevant few return and weak matches are dropped, so an empty result means nothing is stored on the subject. Each hit shows three lines around the match; read the file with memories_read for more.", func(ctx context.Context, input *memoriesSearchInput) (memory.SearchResponse, error) {
		if input == nil {
			return memory.SearchResponse{}, fmt.Errorf("input is required")
		}
		// How many memories a search returns is the operator's budget, not the
		// model's: it is configuration, so a turn cannot widen it by asking.
		topK := memory.MaxSearchResults
		if runtime != nil {
			topK = runtime.Cfg.EffectiveMemories().SearchTopK
		}
		searchAt := func(path *string) (memory.SearchResponse, error) {
			return backend.Search(memory.SearchRequest{Queries: input.Queries, Path: path, TopK: topK})
		}
		response, err := searchAt(input.Path)
		scope := memoryToolOptionalScope(input.Path, "all")
		if input.Path != nil {
			var path string
			path, response, err = retryMemoryPath(*input.Path, projectKey, response, err, func(candidate string) (memory.SearchResponse, error) {
				return searchAt(&candidate)
			})
			scope = memoryToolScope(path)
		}
		// A search is never truncated now: it returns its whole top K.
		recordMemoryToolCall("search", scope, err == nil, memoryTruncatedTag(false, err == nil))
		return response, memoryNotFoundHint(err)
	})
	if err != nil {
		return nil, err
	}
	search.Use(strictMemoryArguments[memoriesSearchInput]())
	// The citation tool joins the memories_* family under the same gate:
	// citations only exist where memories were surfaced to the model, and a
	// batch task (no memory) has nothing to cite. Its schema is its own —
	// strict by hand, because an invalid entry is dropped by the validator,
	// not a parse error that would lose the valid entries around it.
	citation, err := newMemoryCitationTool()
	if err != nil {
		return nil, err
	}
	return []*llm.Tool{add, list, read, search, citation}, nil
}

// retryMemoryPath re-runs a memory lookup against the paths a missed one could
// have meant. Two anchor mistakes are common enough to answer inside the call
// rather than with an error the model has to interpret:
//
//   - a bare ad-hoc note filename, which memories_add_ad_hoc_note takes but
//     stores one directory down;
//   - a path anchored at the memories base rather than this session's project
//     root, so it starts with projects/<this session's key>/ or
//     memories/projects/<this session's key>/.
//
// It returns the path the answer actually came from, so telemetry and the
// response echo the stored location.
//
// Only a missing path is retried: answering a symlink, non-UTF-8, or I/O
// refusal with a different file would turn a deliberate rejection into a
// silently wrong success.
func retryMemoryPath[T any](path, projectKey string, response T, err error, call func(string) (T, error)) (string, T, error) {
	if !errors.Is(err, memory.ErrNotFound) {
		return path, response, err
	}
	for _, candidate := range append(adHocNoteFallbackPaths(path), scopePrefixFallbackPaths(path, projectKey)...) {
		retried, retryErr := call(candidate)
		if retryErr == nil {
			return candidate, retried, nil
		}
	}
	return path, response, err
}

// scopePrefixFallbackPaths maps a path the model anchored at the memories base
// (projects/<key>/… or memories/projects/<key>/…) back onto this session's own
// project root. Only the session's own key is stripped: another project's key
// must keep failing, or the per-project isolation becomes a matter of prompt
// discipline again.
func scopePrefixFallbackPaths(path, projectKey string) []string {
	if projectKey == "" {
		return nil
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(path), "./")
	var candidates []string
	for _, prefix := range []string{"projects/" + projectKey, "memories/projects/" + projectKey} {
		if trimmed == prefix {
			candidates = append(candidates, "")
		} else if rest, ok := strings.CutPrefix(trimmed, prefix+"/"); ok {
			candidates = append(candidates, rest)
		}
	}
	return candidates
}

// memoryNotFoundHint tells the model the correct anchor when a memory path
// missed, so one failure is enough to correct the next call instead of
// repeating the same wrong anchor. It wraps rather than replaces the error, so
// errors.Is(err, memory.ErrNotFound) still identifies a miss.
func memoryNotFoundHint(err error) error {
	if !errors.Is(err, memory.ErrNotFound) {
		return err
	}
	return fmt.Errorf("%w; memory paths are relative to this project's memory root (e.g. MEMORY.md, rollout_summaries/<file>.md), never prefixed with memories/ or projects/<key>/; prefix global/ for the global scope", err)
}

// adHocNoteFallbackPaths maps a bare ad-hoc note filename to the stored paths
// it could name, project scope first and then global. Both are tried because a
// note is written to one scope or the other and the model has only the bare
// filename to go on; without the global candidate, a note the model just wrote
// with scope "global" would be unreadable by the name it used to write it.
// It only fires for a plain filename, so an explicit path the model gave still
// fails with the caller's own error.
func adHocNoteFallbackPaths(path string) []string {
	stored, ok := adHocNoteFallbackPath(path)
	if !ok {
		return nil
	}
	return []string{stored, "global/" + stored}
}

func adHocNoteFallbackPath(path string) (string, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(path), "./")
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\") || !strings.HasSuffix(trimmed, ".md") {
		return "", false
	}
	return memory.AdHocNotePath(trimmed), true
}

func recordMemoryToolCall(operation, scope string, success bool, truncated string) {
	status := "failed"
	if success {
		status = "succeeded"
	}
	telemetry.LogEvent("forebrain.memory.tool.call", telemetry.Metadata{
		"tool":      "memories/" + operation,
		"operation": operation,
		"scope":     scope,
		"status":    status,
		"truncated": truncated,
	})
}

func memoryToolOptionalScope(path *string, fallback string) string {
	if path == nil {
		return fallback
	}
	return memoryToolScope(*path)
}

func memoryToolScope(path string) string {
	path = strings.TrimPrefix(strings.Trim(strings.TrimSpace(path), "/"), "./")
	if path == "global" || strings.HasPrefix(path, "global/") {
		return "global"
	}
	switch {
	case path == "":
		return "root"
	case path == "MEMORY.md":
		return "memory_md"
	case path == "memory_summary.md":
		return "memory_summary"
	case path == "raw_memories.md":
		return "raw_memories"
	case path == "rollout_summaries" || strings.HasPrefix(path, "rollout_summaries/"):
		return "rollout_summaries"
	case path == "skills" || strings.HasPrefix(path, "skills/"):
		return "skills"
	case path == memory.AdHocNotesDir || strings.HasPrefix(path, memory.AdHocNotesDir+"/"):
		return "ad_hoc_notes"
	default:
		return "other"
	}
}

func memoryTruncatedTag(truncated, known bool) string {
	if !known {
		return "unknown"
	}
	if truncated {
		return "true"
	}
	return "false"
}

func strictMemoryArguments[T any]() llm.ToolMiddleware {
	return func(_ *llm.Tool, next llm.ToolHandler) llm.ToolHandler {
		return func(ctx context.Context, arguments string) (any, error) {
			if strings.TrimSpace(arguments) == "" {
				arguments = "{}"
			}
			decoder := json.NewDecoder(strings.NewReader(arguments))
			decoder.DisallowUnknownFields()
			var input T
			if err := decoder.Decode(&input); err != nil {
				return nil, fmt.Errorf("invalid memory tool arguments: %w", err)
			}
			var trailing any
			if err := decoder.Decode(&trailing); err != io.EOF {
				return nil, fmt.Errorf("invalid memory tool arguments: trailing content")
			}
			return next(ctx, arguments)
		}
	}
}

// memoryBackend binds the memory tools to the calling primary agent's own
// store, scoped to the calling session's project plus the agent's global
// preferences — never to every project the agent has ever seen. It resolves
// from StateRoot (the agent's workspace root), never from the shared Home: a
// primary agent is a tenant, and a home-derived root would hand every tenant
// the same memory.
//
// A session with no project identity (runtime.ProjectKey empty — the
// gateway/channel case with no launch directory) gets a backend whose primary
// root has nothing on it; it still reaches global/ but every project-scoped
// operation (including memories_add_ad_hoc_note's default scope) fails
// closed rather than falling back to a shared bucket.
func memoryBackend(runtime *AgentToolRuntime) (memory.Backend, error) {
	if runtime == nil || strings.TrimSpace(runtime.StateRoot()) == "" {
		return memory.Backend{}, fmt.Errorf("memory runtime unavailable")
	}
	roots, err := memory.ResolveRootsForAgent(runtime.StateRoot())
	if err != nil {
		return memory.Backend{}, err
	}
	projectRoot := ""
	if key := strings.TrimSpace(runtime.ProjectKey); key != "" {
		projectRoot = roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: key}).MemoryRoot
	}
	globalRoot := roots.Scope(memory.GlobalScope()).MemoryRoot
	backend := memory.NewScoped(projectRoot, globalRoot)
	// The BM25 index lives in the state database, which the session store owns
	// the handle to. Search is the index's job: a query recalls the memories
	// that share a term with it, most relevant first, and a backend given no
	// index answers a search with "memory search index unavailable" rather
	// than falling back to substring matching. Listing and reading need no
	// index.
	if runtime.Sess != nil {
		backend = backend.WithSearchIndex(runtime.Sess.DB())
	}
	return backend, nil
}
