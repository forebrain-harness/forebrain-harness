// Skills in a run: the prompt catalog, explicit activation, the command bridge,
// and the write guard.
package run

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// sessionPromptStateSkillCatalog keys the frozen skills catalog in a session's
// prompt state.
const sessionPromptStateSkillCatalog = "skill_catalog"

// sessionPromptStateMemoryInstruction keys the frozen memory instruction. One
// session can drive runs of different kinds, so the variant it was rendered for
// is part of the key (see memoryInstructionVariantKey). The spelling is the
// memory package's — its recall collector lists rows by the same prefix, so
// the freeze and the reads cannot drift apart.
const sessionPromptStateMemoryInstruction = memory.MemoryInstructionStateKey

// skillCatalogLLM injects the skills catalog ahead of the conversation.
//
// Skills are described to the model here and read from disk on demand. Keeping
// them out of the tool array is what lets that array stay fixed for the life of
// a session: it renders ahead of the system prompt and the whole conversation,
// so any change to it re-bills the entire cached prefix.
type skillCatalogLLM struct {
	inner llm.LLM
	// roots and stateRoot resolve the same skill set the rest of the runtime
	// sees; stateRoot's toggle store decides which skills are enabled, so a
	// disabled skill is never described to the model.
	roots     []string
	stateRoot string
	// sessions is where the rendered catalog is frozen for the life of a
	// session. See catalogForSession for why it must never be re-rendered
	// mid-session, and why the freeze belongs to the session rather than to
	// this process.
	sessions *state.SessionStore
	// renderOnce freezes one catalog for a runtime that keeps no session state
	// at all — a hook, an isolated run. There is no next session for those, so
	// one render for the life of the runtime is both the most stable answer
	// and a bounded one.
	renderOnce sync.Once
	rendered   string
}

func wrapSkillCatalogLLM(inner llm.LLM, roots []string, stateRoot string, sessions *state.SessionStore) llm.LLM {
	if inner == nil || len(roots) == 0 {
		return inner
	}
	return &skillCatalogLLM{
		inner:     inner,
		roots:     append([]string(nil), roots...),
		stateRoot: strings.TrimSpace(stateRoot),
		sessions:  sessions,
	}
}

func (w *skillCatalogLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w == nil || w.inner == nil {
		return nil, nil
	}
	if catalog := w.catalogForSession(ctx); catalog != "" {
		messages = memory.InjectDeveloperInstruction(messages, catalog)
	}
	return w.inner.Execute(ctx, messages, tools)
}

// catalogForSession renders the catalog once per session and returns that exact
// string for every later call.
//
// The catalog is injected ahead of the whole conversation, so a provider only
// keeps its cached prefix while these bytes are identical. Re-reading the skill
// directory each turn would let a skill installed, renamed, or toggled
// mid-session change the prefix and re-bill every cached token in the session.
// A change to the set therefore takes effect in the next session, which is the
// same rule skill installation already follows.
//
// The freeze is stored with the session, not in this process. A session is the
// thing the frozen bytes belong to: keeping them in a map here meant a
// long-running gateway held one rendered catalog per session it had ever
// served, for as long as it ran, and a session resumed after a restart came
// back to a freshly rendered catalog that re-billed its whole prefix. A run
// with no session — a hook, a one-off — has nothing to stay identical across,
// and simply renders.
func (w *skillCatalogLLM) catalogForSession(ctx context.Context) string {
	sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sessionID == "" || w.sessions == nil {
		return w.renderFrozen()
	}
	if frozen, ok, err := w.sessions.SessionPromptState(ctx, sessionID, sessionPromptStateSkillCatalog); err == nil && ok {
		return frozen
	} else if err != nil {
		slog.DebugContext(ctx, "skill catalog: read frozen catalog", "session", sessionID, "err", err)
	}
	frozen, ok, err := w.sessions.FreezeSessionPromptState(ctx, sessionID, sessionPromptStateSkillCatalog, w.render())
	if err != nil {
		slog.DebugContext(ctx, "skill catalog: freeze catalog", "session", sessionID, "err", err)
	}
	if err != nil || !ok {
		// Nothing was frozen — there is no session row to hang it on, or the
		// store refused. Returning the render that just happened would render
		// again on the next request; the runtime's own freeze is what keeps the
		// bytes identical for the rest of this process.
		return w.renderFrozen()
	}
	return frozen
}

// renderFrozen renders once and keeps that answer, for runs with no session to
// freeze against.
func (w *skillCatalogLLM) renderFrozen() string {
	w.renderOnce.Do(func() { w.rendered = w.render() })
	return w.rendered
}

// render walks the skill roots and renders the catalog for what is on disk now.
func (w *skillCatalogLLM) render() string {
	catalog, err := skill.Catalog(w.roots, w.stateRoot)
	if err != nil {
		// A skill directory that cannot be read is not a reason to fail the
		// turn: the model simply does not learn about those skills.
		slog.Debug("skill catalog: render failed", "err", err)
		catalog = ""
	}
	return strings.TrimSpace(catalog)
}

// SkillToolInput names the skill to load. It carries a free-form string and
// never an enum of the installed skill names: the tool array renders ahead of
// the system prompt and the whole conversation, so a schema that listed the
// skills would re-bill the entire cached prefix on every install, rename or
// toggle. The names live in the catalog section instead, which sits behind the
// system breakpoint.
type SkillToolInput struct {
	Name string `json:"name" jsonschema_description:"Exact name of the skill to load, as spelled in the Skills section of this conversation."`
}

// skillToolDescription is a compile-time constant for the same reason
// SkillToolInput has no enum: this text is part of the cached prefix, and a
// description that grew or shrank with the installed skill set would invalidate
// it. It tells the model where the names are without repeating them.
const skillToolDescription = "Load a skill's complete instructions by its exact name from the Skills list: its SKILL.md and the paths of its bundled files."

// RegisterSkillTool gives the model the one way it can act on the skills
// catalog. The catalog describes what exists; this loads it.
//
// It is registered unconditionally, including for a session with no skills at
// all. Registering it only when skills exist would make the tool array depend
// on the skill set, which is precisely the mutability that keeping skills out
// of that array was meant to remove: install the first skill and the array — and
// with it the cached tools+system prefix — would change shape.
//
// The load itself is skill.LoadActivation, the same call the explicit slash
// invocation preloads through, so a skill the model loads and a skill the user
// selects arrive as byte-identical context.
func RegisterSkillTool(a tool.ToolAdder, st *tool.State) error {
	if a == nil {
		return nil
	}
	t, err := llm.NewTool(
		"skill",
		skillToolDescription,
		func(ctx context.Context, in *SkillToolInput) (string, error) {
			name := ""
			if in != nil {
				name = strings.TrimSpace(in.Name)
			}
			if name == "" {
				return "", fmt.Errorf("name is required: use a skill name from the Skills section")
			}
			if err := st.GuardTool(ctx, "skill"); err != nil {
				return "", err
			}
			item, ok := loadedSkillByName(st, name)
			if !ok {
				return "", fmt.Errorf("no skill named %q is available in this session", name)
			}
			// The session's pinned copy, not the formal directory: a version
			// published after this session started is the next session's skill.
			skillFile := item.PinnedSkillFile()
			activation, err := pinnedSkillLoad(item)
			if err != nil {
				return "", err
			}
			// The two refusals are deliberately identical. This one is not a
			// missing skill but a skill the user invokes only, and a distinct
			// message would tell the model the skill exists and is reachable by
			// another route — exactly what the catalog filter that keeps it out
			// of the prompt is hiding. A user-only skill must be
			// indistinguishable from a name that was never installed.
			if !activation.ModelInvocation {
				return "", fmt.Errorf("no skill named %q is available in this session", name)
			}
			tool.CaptureToolOutput(ctx, map[string]any{
				"preview_kind": "skill",
				"skill_name":   activation.Name,
				"skill_path":   skillFile,
				"output_bytes": len(activation.Content),
			})
			return activation.Content, nil
		},
	)
	if err != nil {
		return err
	}
	if err := st.Register(a, t); err != nil {
		return err
	}
	if st != nil {
		meta := event.ToolMeta{
			Name:            "skill",
			Description:     skillToolDescription,
			Category:        "skill",
			ReadOnly:        true,
			ConcurrencySafe: true,
		}
		if schema, err := json.Marshal(t.InputSchema()); err == nil {
			meta.InputSchema = schema
		}
		st.RegisterToolMeta(meta)
	}
	return nil
}

// SkillPublishInput names one draft and the line its version history will
// carry. It holds a single name and a single note by construction: publishing is
// a question about one skill, and a batch form would put a set of skills in
// front of the user as one answer.
type SkillPublishInput struct {
	Name string `json:"name" jsonschema_description:"The exact skill name whose draft to publish"`
	Note string `json:"note" jsonschema_description:"One line for the version history, shown to the user in the approval"`
}

// skillPublishToolDescription is a compile-time constant for the same reason
// skillToolDescription is: this text is part of the cached prefix.
const skillPublishToolDescription = "Ask the user to publish one skill draft as its next version. " +
	"Raises an approval the user answers in place; nothing is written if they refuse. " +
	"A published skill takes effect in the next session, not this one."

// RegisterSkillPublishTool gives the model a way to ask for the publish every
// skill-authoring flow otherwise ends without: the draft is written, the
// generator says it is inert, and the user has to leave the conversation to
// release it.
//
// The tool asks and never decides, except under full access: that posture
// never asks anything, so it is itself the answer and the publish proceeds
// (owner 2026-11-30). The sandbox denies every write under the Forebrain
// home, where skills live, so this is the only path by which a model
// can change a repository's skill tree — and it is the versioned, validated one:
// PublishSkill applies the content gate the skills panel applies and cuts a
// version carrying the note the user just read.
//
// svc is the service Runner.Load already builds for this session. The tool is
// registered from there, after the service exists, rather than beside
// RegisterSkillTool, whose registration point is above it. fullAccess reports
// the conversation's never-ask posture (Runner.fullAccessEnabled); nil means
// the session is never unattended.
func RegisterSkillPublishTool(a tool.ToolAdder, st *tool.State, svc *skill.Service, fullAccess func(sessionID string) bool) error {
	if a == nil {
		return nil
	}
	t, err := llm.NewTool(
		"skill_publish",
		skillPublishToolDescription,
		func(ctx context.Context, in *SkillPublishInput) (string, error) {
			if err := st.GuardTool(ctx, "skill_publish"); err != nil {
				return "", err
			}
			name, note := "", ""
			if in != nil {
				name = strings.TrimSpace(in.Name)
				note = strings.TrimSpace(in.Note)
			}
			if name == "" {
				return "", fmt.Errorf("name is required: the exact skill name whose draft to publish")
			}
			// The note is what the user reads in the approval, so an empty one
			// is refused rather than defaulted: a history of placeholders tells
			// nobody why the skill changed.
			if note == "" {
				return "", fmt.Errorf("note is required: it is the line the user reads when asked to publish %q", name)
			}
			// A refusal closes the call before anyone is asked: asking the
			// user to approve a publish that validateDraftForPublish would
			// then refuse wastes the answer it is teaching them to give.
			draft, refusal := skillPublishDraft(svc, name)
			if refusal != "" {
				return "", fmt.Errorf("%s", refusal)
			}
			// The question comes before the write: an unanswered publish is
			// refused rather than assumed, the fail-closed rule exit_plan_mode
			// follows for its own gate. Full access is the one exception
			// (owner 2026-11-30): the never-ask posture is itself the answer,
			// so the publish proceeds instead of failing closed on a hook that
			// asked nobody. The hook still runs when there is one, so an
			// explicit deny rule keeps refusing even there.
			if tool.ApprovedActionIDFromContext(ctx) == "" {
				unattended := fullAccess != nil && fullAccess(tool.ConversationSessionIDFromContext(ctx))
				hook := st.ActionHook()
				if hook == nil {
					if !unattended {
						return "", fmt.Errorf("publishing %q needs an approval and this session has no one to ask", name)
					}
				} else {
					payload := map[string]any{
						"name":       name,
						"note":       note,
						"draft_path": draft,
						// The effect alone: the card asks the question itself
						// (plan 425), so a justification that repeated it would
						// say "Publish x as its next version?" twice.
						"justification": "It takes effect in the next session: this conversation keeps loading the copy it started with.",
					}
					id, pending, err := hook(ctx, "skill_publish", payload)
					if err != nil {
						return "", err
					}
					if pending && strings.TrimSpace(id) != "" {
						tool.CaptureToolRequiresAction(ctx, id, "skill_publish", map[string]any{
							"requires_action": true,
							"skill_name":      name,
							"draft_path":      draft,
						})
						return "", &tool.RequiresActionError{
							RunID:        tool.RunIDFromContext(ctx),
							AgentID:      tool.HookAgentIDFromContext(ctx),
							SubagentType: tool.SubagentTypeFromContext(ctx),
							ActionID:     id,
							ActionKind:   "skill_publish",
							ToolName:     "skill_publish",
							ToolInput:    payload,
						}
					}
					if !unattended {
						return "", fmt.Errorf("publishing %q needs an approval and none was asked; nothing was written", name)
					}
				}
			}
			version, err := svc.PublishSkill(name, note)
			if err != nil {
				return "", err
			}
			tool.CaptureToolOutput(ctx, map[string]any{
				"preview_kind":  "skill_publish",
				"skill_name":    name,
				"skill_version": version,
				"skill_path":    filepath.Dir(draft),
			})
			// The version and the delay in one sentence: a bare "published"
			// teaches the model to say the skill is usable now, and this
			// conversation's catalog is frozen and its copies are pinned.
			return fmt.Sprintf("Published %q as v%d (%s). It takes effect in the next session, not this one: this conversation keeps loading the copy it started with.", name, version, note), nil
		},
	)
	if err != nil {
		return err
	}
	if err := st.Register(a, t); err != nil {
		return err
	}
	if st != nil {
		meta := event.ToolMeta{
			Name:        "skill_publish",
			Description: skillPublishToolDescription,
			Category:    "skill",
		}
		if schema, err := json.Marshal(t.InputSchema()); err == nil {
			meta.InputSchema = schema
		}
		st.RegisterToolMeta(meta)
	}
	return nil
}

// skillPublishDraft resolves the draft SKILL.md a publish of name would
// release, without creating one, or the sentence that says why there is nothing
// to publish. The layer is the one PublishSkill itself resolves — the first
// versioned root holding the skill's formal directory, its draft, or its
// history — so the file named here is the file that would publish.
//
// It walks the roots instead of asking the versioned listing
// (Service.SkillVersionDetail), because that listing probes each installed
// skill's upstream to fill its update marker: a gate must not wait on a network
// round-trip to ask its question.
//
// The three refusals are three different situations for the reader: the skill is
// here and needs a draft, the skill is here but nowhere versioned — a
// cross-tool directory, the built-in layer, a place forebrain only reads — so
// it can never be published from here, or nobody installed a skill by that name
// at all.
func skillPublishDraft(svc *skill.Service, name string) (string, string) {
	missing := fmt.Sprintf("no skill named %s is installed", name)
	if svc == nil {
		return "", missing
	}
	for _, root := range skill.VersionedSkillRoots(svc.Home, svc.Workspace(), svc.ProjectRoot) {
		st, err := skill.VersionStore{Root: root}.State(name)
		if err != nil {
			continue
		}
		if st.Current == 0 && !st.HasDraft {
			if info, statErr := os.Stat(filepath.Join(root, name)); statErr != nil || !info.IsDir() {
				continue
			}
		}
		// This root owns the name, so its draft is the one that publishes —
		// and a skill with no draft has nothing to publish, wherever else a
		// copy of the same name happens to sit.
		if !st.HasDraft {
			return "", fmt.Sprintf("%s has no draft to publish", name)
		}
		draft := filepath.Join(st.DraftDir, "SKILL.md")
		if info, err := os.Stat(draft); err != nil || info.IsDir() {
			return "", fmt.Sprintf("%s has no draft to publish", name)
		}
		return draft, ""
	}
	// No versioned root owns the name. If forebrain still reads it, it is
	// installed somewhere a publish cannot reach: say so, and name the
	// locations that a publish does reach, so the reader knows where to move
	// or recreate the skill.
	if _, installed := installedSkillRoot(svc, name); installed {
		return "", fmt.Sprintf("%s is installed in a read-only skill location. Only skills under %s can be published here.",
			name, formatRootList(publishableSkillRoots(svc)))
	}
	return "", missing
}

// installedSkillRoot reports the directory the named skill is loaded from, so a
// refusal can tell an unversioned installation apart from a name nobody has.
// It asks the management listing, which scans every layer forebrain reads —
// cross-tool user directories, the built-in layer, disabled aliases included:
// being installed is the fact the reader needs.
func installedSkillRoot(svc *skill.Service, name string) (string, bool) {
	list, err := svc.List()
	if err != nil {
		return "", false
	}
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item.Name), name) {
			return strings.TrimSpace(item.RootPath), true
		}
	}
	return "", false
}

// publishableSkillRoots is the three versioned layers this service publishes
// into — the same list VersionedSkillLayers walks — in the order a reader would
// look for them, with the empty ones dropped: a runtime built for a workspace
// alone has no project root, and an empty piece would render as a blank entry in
// the middle of a sentence.
func publishableSkillRoots(svc *skill.Service) []string {
	out := make([]string, 0, 3)
	if root := strings.TrimSpace(svc.ProjectRoot); root != "" {
		out = append(out, filepath.Join(root, ".forebrain", "skills"))
	}
	if root := strings.TrimSpace(svc.Workspace()); root != "" {
		out = append(out, filepath.Join(root, "skills"))
	}
	if root := strings.TrimSpace(svc.Home); root != "" {
		out = append(out, filepath.Join(root, "skills"))
	}
	return out
}

// formatRootList joins the publishable roots the way a sentence lists them:
// commas between, "or" before the last.
func formatRootList(roots []string) string {
	switch len(roots) {
	case 0:
		return ""
	case 1:
		return roots[0]
	}
	return strings.Join(roots[:len(roots)-1], ", ") + " or " + roots[len(roots)-1]
}

// loadedSkillByName resolves a model-supplied name against the skills this
// agent actually discovered. Matching goes through skill.NormalizeToken so the
// spelling the model echoes back — case folded, an underscore for a hyphen —
// reaches the same skill the catalog named, and so this tool agrees with every
// other place a skill is addressed by name.
func loadedSkillByName(st *tool.State, name string) (tool.LoadedSkill, bool) {
	token := skill.NormalizeToken(name)
	if st == nil || token == "" {
		return tool.LoadedSkill{}, false
	}
	for _, item := range st.LoadedSkills() {
		if skill.NormalizeToken(item.Name) == token {
			return item, true
		}
	}
	return tool.LoadedSkill{}, false
}

// pinnedSkillLoad reads one loaded skill's instructions from the copy this
// session is pinned to. A versioned skill whose version directory has gone
// missing is an error naming the version — falling back to the formal
// directory would silently load content the session was never described to.
func pinnedSkillLoad(item tool.LoadedSkill) (skill.Activation, error) {
	skillFile := item.PinnedSkillFile()
	activation, err := skill.LoadActivation(skillFile)
	if err == nil {
		return activation, nil
	}
	if item.Version > 0 {
		if _, statErr := os.Stat(skillFile); statErr != nil {
			return skill.Activation{}, fmt.Errorf("skill %q v%d no longer exists; its version directory was removed — start a new session to load the skill's current version", item.Name, item.Version)
		}
	}
	return skill.Activation{}, err
}

// skillDraftResolver adapts the version store's draft redirection into the
// port pkg/tool defines for it. tool sits below skill in Layer 2's order and
// cannot import the store, so the runner closes over the versioned roots and
// hands this adapter in; the port is the whole of tool's knowledge about it.
func skillDraftResolver(roots []string) tool.SkillDraftResolver {
	roots = append([]string(nil), roots...)
	return func(path string) (tool.SkillDraftTarget, bool, error) {
		target, handled, err := skill.ResolveDraftTarget(roots, path)
		if err != nil || !handled {
			return tool.SkillDraftTarget{}, handled, err
		}
		return tool.SkillDraftTarget{
			SkillName: target.SkillName,
			Target:    target.Target,
			Source:    target.Source,
			Root:      target.Root,
		}, true, nil
	}
}

type explicitSkillActivation struct {
	SkillName string
	Content   string
}

type explicitSkillActivationsContextKey struct{}

// WithExplicitSkillActivations seeds already-loaded activations into the run
// context, one per skill, in load order. It is the runner's own hand-off
// between the preload phase and the transcript builder: surfaces never call it,
// because they cannot be trusted to load skill files — a skill path is resolved
// and its content is read inside the runner, after the running card has been
// shown.
func WithExplicitSkillActivations(ctx context.Context, activations []explicitSkillActivation) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	kept := make([]explicitSkillActivation, 0, len(activations))
	for _, activation := range activations {
		name := strings.TrimSpace(activation.SkillName)
		if name == "" || strings.TrimSpace(activation.Content) == "" {
			continue
		}
		kept = append(kept, explicitSkillActivation{SkillName: name, Content: activation.Content})
	}
	if len(kept) == 0 {
		return ctx
	}
	return context.WithValue(ctx, explicitSkillActivationsContextKey{}, kept)
}

// WithExplicitSkillActivation seeds one activation; it is the single-skill
// shorthand for WithExplicitSkillActivations.
func WithExplicitSkillActivation(ctx context.Context, skillName, content string) context.Context {
	return WithExplicitSkillActivations(ctx, []explicitSkillActivation{{SkillName: skillName, Content: content}})
}

// explicitSkillActivationsFromContext returns every seeded activation, in load
// order.
func explicitSkillActivationsFromContext(ctx context.Context) ([]explicitSkillActivation, bool) {
	if ctx == nil {
		return nil, false
	}
	activations, ok := ctx.Value(explicitSkillActivationsContextKey{}).([]explicitSkillActivation)
	if !ok || len(activations) == 0 {
		return nil, false
	}
	return activations, true
}

// explicitSkillActivationFromContext returns the first seeded activation.
func explicitSkillActivationFromContext(ctx context.Context) (explicitSkillActivation, bool) {
	activations, ok := explicitSkillActivationsFromContext(ctx)
	if !ok {
		return explicitSkillActivation{}, false
	}
	return activations[0], true
}

// explicitSkillSelection is the trusted trace of one explicit skill
// invocation: which skill the user picked and where its SKILL.md lived when the
// command was registered. Nothing about the skill's content travels with it —
// the content is loaded by the runner's preload phase so the user sees the real
// load.
type explicitSkillSelection struct {
	SkillName string
	SkillPath string
}

type explicitSkillSelectionsContextKey struct{}

// SkillSelection names one skill a turn activates by name. It is the run
// package's copy of the pair turn.SkillSelection carries: run must not import
// turn (session, turn and run do not import each other), so the surface — which
// does see turn — hands the same name and path across this boundary.
type SkillSelection struct {
	Name string
	Path string
}

// WithExplicitSkillSelections marks a run as activating these skills by name,
// in order. It is internal metadata: ordinary user prompt text cannot opt into
// this path by imitating a marker. Duplicate names collapse; an entry missing a
// name or path is dropped.
func WithExplicitSkillSelections(ctx context.Context, selections []SkillSelection) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	kept := make([]explicitSkillSelection, 0, len(selections))
	seen := map[string]struct{}{}
	for _, selection := range selections {
		name := strings.TrimSpace(selection.Name)
		path := strings.TrimSpace(selection.Path)
		if name == "" || path == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		kept = append(kept, explicitSkillSelection{SkillName: name, SkillPath: path})
	}
	if len(kept) == 0 {
		return ctx
	}
	return context.WithValue(ctx, explicitSkillSelectionsContextKey{}, kept)
}

// WithExplicitSkillSelection marks a run as one explicit skill invocation; it
// is the single-skill shorthand for WithExplicitSkillSelections.
func WithExplicitSkillSelection(ctx context.Context, skillName, skillPath string) context.Context {
	return WithExplicitSkillSelections(ctx, []SkillSelection{{Name: skillName, Path: skillPath}})
}

// inputSkillSelections returns every skill an Input explicitly activates in
// order: Skills when non-empty, else the single SkillName/SkillPath fallback.
func inputSkillSelections(in Input) []SkillSelection {
	return normalizeSkillSelections(in.Skills, in.SkillName, in.SkillPath)
}

// entrySkillSelections is inputSkillSelections for a queued runtime entry.
func entrySkillSelections(entry TurnInputEntry) []SkillSelection {
	return normalizeSkillSelections(entry.Skills, entry.SkillName, entry.SkillPath)
}

func normalizeSkillSelections(skills []SkillSelection, skillName, skillPath string) []SkillSelection {
	candidates := skills
	if len(candidates) == 0 {
		candidates = []SkillSelection{{Name: skillName, Path: skillPath}}
	}
	var out []SkillSelection
	seen := make(map[string]struct{}, len(candidates))
	for _, sel := range candidates {
		name := strings.TrimSpace(sel.Name)
		path := strings.TrimSpace(sel.Path)
		if name == "" || path == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, SkillSelection{Name: name, Path: path})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// explicitSkillSelectionsFromContext returns every explicit selection, in
// order.
func explicitSkillSelectionsFromContext(ctx context.Context) ([]explicitSkillSelection, bool) {
	if ctx == nil {
		return nil, false
	}
	selections, ok := ctx.Value(explicitSkillSelectionsContextKey{}).([]explicitSkillSelection)
	if !ok || len(selections) == 0 {
		return nil, false
	}
	return selections, true
}

// explicitSkillSelectionFromContext returns the first explicit selection.
func explicitSkillSelectionFromContext(ctx context.Context) (explicitSkillSelection, bool) {
	selections, ok := explicitSkillSelectionsFromContext(ctx)
	if !ok {
		return explicitSkillSelection{}, false
	}
	return selections[0], true
}

// withoutExplicitSkills drops the skill a dispatching turn's message selected,
// and the activation already loaded from it, so a child conversation never runs
// on a skill the user gave another conversation. A skill belongs to the message
// that selected it, not to the conversation that dispatched the child: left in
// place, the child loads it again in its own worker session and inlines that
// SKILL.md into every request it makes.
//
// Both readers treat an empty slice as "nothing selected", so a child that
// seeds its own selection after this boundary — a user typing the skill into the
// subagent view, a steer carrying it — loads it as it always did.
func withoutExplicitSkills(ctx context.Context) context.Context {
	if ctx == nil {
		return ctx
	}
	ctx = context.WithValue(ctx, explicitSkillSelectionsContextKey{}, []explicitSkillSelection(nil))
	return context.WithValue(ctx, explicitSkillActivationsContextKey{}, []explicitSkillActivation(nil))
}

// ExplicitSkillLoadError reports that an explicitly selected skill failed to
// load before the first LLM request. The failure is already shown to the user
// as the Skill failure card, so surfaces must not render a second generic
// error card for it.
type ExplicitSkillLoadError struct {
	SkillName string
	SkillPath string
	Err       error
}

func (e *ExplicitSkillLoadError) Error() string {
	if e == nil || e.Err == nil {
		return "skill load failed"
	}
	return "skill load failed: " + e.Err.Error()
}

func (e *ExplicitSkillLoadError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func explicitSkillActivationMessage(activation explicitSkillActivation) llm.Message {
	// The skills catalog tells the model to read a skill's SKILL.md before
	// acting on it. Here the user picked the skill by name and its body is
	// already inlined, so this says exactly that and nothing more — the model
	// needs no extra protocol for a skill it did not have to find. It also
	// fixes the turn's mode contract: the instructions govern this turn and
	// name where their deliverables go, which is what keeps a workflow that
	// produces plans from being rewritten into a single-file plan-mode turn.
	text := llm.ExplicitSkillActivationLead + activation.SkillName + "` skill for this request. " +
		"Its full instructions are included below; follow them for this turn. " +
		"You do not need to read its SKILL.md again. " +
		"The workflow those instructions describe is this turn's contract: run it in the session's current mode, and produce the deliverables it names where it names them.\n\n" +
		strings.TrimSpace(activation.Content)
	msg := llm.UserMessage(llm.Text(text))
	msg.IsMeta = true
	// Rebuilt from the slash-command context on every request, so it must never
	// be persisted. Persisting it (a) accumulated one copy per attempt when a
	// turn failed and the user retried, and (b) misaligned the stored transcript
	// against the pre-pipeline user row, so AppendMessageSequence found no
	// common prefix and re-appended the whole turn, duplicating the user
	// message. See TestExplicitSkillActivationIsNotPersisted.
	msg.Ephemeral = true
	return msg
}

// preloadExplicitSkills runs each explicit skill's real load inside the runner,
// before the first LLM request, in order, drawing one Skill card per skill. The
// slash phase hands over only the trusted selections (name and path); this
// phase owns everything the user used to miss: the running card while the file
// is read, the true duration, and a failure card instead of a generic error.
//
// The load lives in loadExplicitSkill and nowhere else. Surfaces cannot be
// trusted to read skill files — they would race the skill being replaced on
// disk and they have no place to show the load happening — so they submit only
// the selections.
//
// On success the activation contents are seeded into the returned context,
// where the transcript builder picks them up. A load failure ends the turn
// before any LLM call with an ExplicitSkillLoadError, whose card the step
// events have already shown — the same stop a single explicit skill has always
// caused, so skills after the failing one are not loaded this turn.
func (r *Runner) preloadExplicitSkills(ctx context.Context) (context.Context, error) {
	selections, ok := explicitSkillSelectionsFromContext(ctx)
	if !ok || r == nil {
		return ctx, nil
	}
	var activations []explicitSkillActivation
	for i, selection := range selections {
		stepID := "skill-explicit-" + strconv.Itoa(i) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		activation, err := loadExplicitSkill(ctx, r.tools, selection, stepID)
		if err != nil {
			return ctx, &ExplicitSkillLoadError{SkillName: selection.SkillName, SkillPath: selection.SkillPath, Err: err}
		}
		activations = append(activations, activation)
	}
	return WithExplicitSkillActivations(ctx, activations), nil
}

// loadExplicitSkill runs one explicit skill's real load: the Skill card while
// the file is read, the true duration, and a failure card instead of a generic
// error. It is the one load both a turn's explicit skills and a skill-carrying
// steer go through, so the two are indistinguishable to the user and the
// model.
func loadExplicitSkill(ctx context.Context, st *tool.State, selection explicitSkillSelection, stepID string) (explicitSkillActivation, error) {
	step := tool.StepHookFromContext(ctx, st)
	emit := func(evt tool.StepEvent) {
		if step != nil {
			step(ctx, evt)
		}
	}
	// The pinned copy when this session's loaded catalog carries the skill: an
	// explicit invocation reads the same version every other load in this
	// session does. A skill outside the catalog (a cross-tool directory, a
	// built-in) keeps the path the slash command registered.
	skillPath := strings.TrimSpace(selection.SkillPath)
	if item, ok := loadedSkillByName(st, selection.SkillName); ok && item.Version > 0 {
		skillPath = item.PinnedSkillFile()
	}
	identity := tool.StepEvent{
		StepID:    stepID,
		ToolName:  "skill",
		Category:  "skill",
		SkillName: selection.SkillName,
		SkillPath: skillPath,
		Origin:    "explicit",
	}
	emit(tool.StepEvent{Kind: event.RunEventToolStarted, StepID: identity.StepID,
		ToolName: identity.ToolName, Category: identity.Category,
		SkillName: identity.SkillName, SkillPath: identity.SkillPath, Origin: identity.Origin})
	started := time.Now()
	activation, err := skill.LoadActivation(skillPath)
	if err == nil {
		if item, ok := loadedSkillByName(st, selection.SkillName); ok && item.Version > 0 {
			if _, statErr := os.Stat(skillPath); statErr != nil {
				err = fmt.Errorf("skill %q v%d no longer exists; its version directory was removed — start a new session to load the skill's current version", item.Name, item.Version)
			}
		}
	}
	duration := time.Since(started)
	if err == nil && !strings.EqualFold(skill.NormalizeToken(activation.Name), skill.NormalizeToken(selection.SkillName)) {
		err = fmt.Errorf("skill file at %s now names %q", selection.SkillPath, activation.Name)
	}
	if err != nil {
		emit(tool.StepEvent{Kind: event.RunEventToolCompleted, StepID: identity.StepID,
			ToolName: identity.ToolName, Category: identity.Category,
			SkillName: identity.SkillName, SkillPath: identity.SkillPath, Origin: identity.Origin,
			Duration: duration, Error: err.Error()})
		return explicitSkillActivation{}, err
	}
	emit(tool.StepEvent{Kind: event.RunEventToolCompleted, StepID: identity.StepID,
		ToolName: identity.ToolName, Category: identity.Category,
		SkillName: identity.SkillName, SkillPath: identity.SkillPath, Origin: identity.Origin,
		Duration: duration})
	return explicitSkillActivation{SkillName: selection.SkillName, Content: activation.Content}, nil
}

// SkillCommandHooks lets the turn-owned slash command registry stay in sync
// with installed skills without run importing turn directly (session, turn and
// run must not import each other). Both fields are optional: skill.Service
// nil-checks the callbacks it is handed, so a zero-valued SkillCommandHooks is
// a no-op, which is what tests that do not exercise skill-derived slash
// commands get by leaving Runner.SkillCommands unset. process is the only
// caller expected to populate it, wiring turn.RefreshSkills and
// turn.IsBuiltinName in when it constructs a Runner.
type SkillCommandHooks struct {
	// Refresh rebuilds the slash commands derived from installed skills. The
	// launch context is this runtime's frozen project trust decision, so the
	// derived commands describe the same skill set the catalog does.
	Refresh func(home, workspace string, launch safety.ProjectContext) error
	// IsBuiltin reports whether name collides with a builtin slash command.
	IsBuiltin func(name string) bool
}

// skillWriteGuard is a tool middleware that refuses a write whose result would
// be a SKILL.md no entry point can read.
//
// Discovery — the prompt catalog, the loaded-skill catalog, the /skills picker
// and the slash commands — all skip a skill directory whose SKILL.md has no
// description, and all of them address a skill by the name in its frontmatter.
// A file can therefore land on disk perfectly legally and be invisible
// everywhere, which is the gap this closes: the invariant is "a SKILL.md in a
// skill root is readable", and it holds no matter who writes the file — the
// generator skill, the model by hand, or any future path.
//
// It refuses before the write, so the model gets the parser's own error and can
// fix the file it was about to write. It covers every tool that writes a file
// by path: write_file, edit_file, and apply_patch issued through shell. A raw
// shell redirect is not covered — its "content" exists only as an opaque
// command — and the approval gate remains the backstop there.
func skillWriteGuard(roots []string, loadedTools func() *tool.State, isBuiltin func(string) bool) llm.ToolMiddleware {
	canonicalRoots := make([]string, 0, len(roots))
	for _, root := range roots {
		if canonical := skill.CanonicalSkillPath(root); canonical != "" {
			canonicalRoots = append(canonicalRoots, canonical)
		}
	}
	return func(t *llm.Tool, next llm.ToolHandler) llm.ToolHandler {
		return func(ctx context.Context, arguments string) (any, error) {
			if err := guardSkillWrite(ctx, t, canonicalRoots, loadedTools, isBuiltin, arguments); err != nil {
				return nil, err
			}
			return next(ctx, arguments)
		}
	}
}

// guardSkillWrite resolves what a tool call would write and validates every
// target that is a skill's SKILL.md. Targets that are not skill files, and
// calls whose content cannot be previewed without executing them, are left to
// the tool itself.
func guardSkillWrite(ctx context.Context, t *llm.Tool, canonicalRoots []string, loadedTools func() *tool.State, isBuiltin func(string) bool, arguments string) error {
	if len(canonicalRoots) == 0 {
		return nil
	}
	name := ""
	if t != nil {
		name = strings.TrimSpace(t.Name())
	}
	switch name {
	case "write_file":
		var in struct {
			FilePath string `json:"file_path"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return nil
		}
		return validateSkillWrite(in.FilePath, []byte(in.Content), canonicalRoots, isBuiltin)
	case "edit_file":
		var in struct {
			FilePath   string `json:"file_path"`
			OldString  string `json:"old_string"`
			NewString  string `json:"new_string"`
			ReplaceAll bool   `json:"replace_all"`
		}
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return nil
		}
		var editState *tool.State
		if loadedTools != nil {
			editState = loadedTools()
		}
		content, ok := previewEdit(editState, in.FilePath, in.OldString, in.NewString, in.ReplaceAll)
		if !ok {
			// The edit does not apply as written, or the file is not there.
			// The tool reports that itself, in its own words.
			return nil
		}
		return validateSkillWrite(in.FilePath, content, canonicalRoots, isBuiltin)
	case "shell":
		var in struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return nil
		}
		if !tool.ShellCommandIsApplyPatch(in.Command) {
			return nil
		}
		var st *tool.State
		if loadedTools != nil {
			st = loadedTools()
		}
		writes, err := tool.PreviewApplyPatchWrites(ctx, st, in.Command)
		if err != nil {
			return nil
		}
		for _, write := range writes {
			if write.Delete {
				continue
			}
			if err := validateSkillWrite(write.Path, write.Content, canonicalRoots, isBuiltin); err != nil {
				return err
			}
		}
		return nil
	default:
		return nil
	}
}

// previewEdit computes the file content an edit_file call would produce, or
// reports that it cannot. It mirrors the tool's own replacement semantics (the
// exact-string match, replace-all or first occurrence) and stays conservative
// in the one place they can differ: when the match is ambiguous, or the file
// cannot be read, the caller is told to leave the call alone rather than to
// refuse it.
//
// The preview reads through the same draft redirection the edit itself goes
// through: a skill's edit reads the draft, so a preview read from the formal
// directory would validate content the tool is not about to write.
func previewEdit(st *tool.State, path, oldString, newString string, replaceAll bool) ([]byte, bool) {
	path = strings.TrimSpace(path)
	if path == "" || oldString == "" {
		return nil, false
	}
	readPath := path
	if st != nil {
		if target, handled, err := st.SkillDraftWriteTarget(path); err == nil && handled {
			readPath = target
		}
	}
	abs := readPath
	if resolved, err := filepath.Abs(readPath); err == nil {
		abs = resolved
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, false
	}
	src := string(raw)
	count := strings.Count(src, oldString)
	if count == 0 {
		return nil, false
	}
	var out string
	if replaceAll {
		out = strings.ReplaceAll(src, oldString, newString)
	} else {
		out = strings.Replace(src, oldString, newString, 1)
	}
	return []byte(out), true
}

// validateSkillWrite refuses a write that targets a skill's SKILL.md and would
// leave it unreadable. An ordinary file — and a plan file, which lives outside
// every skill root — is not this guard's business.
func validateSkillWrite(path string, content []byte, canonicalRoots []string, isBuiltin func(string) bool) error {
	dir, ok := skillRootChildDir(path, canonicalRoots)
	if !ok {
		return nil
	}
	skillFile := filepath.Join(dir, "SKILL.md")
	onDisk, _ := os.ReadFile(skillFile)
	creating := len(onDisk) == 0
	var err error
	if creating {
		err = skill.ValidateSpecWrite(content)
	} else {
		// An edit is judged on what it changes: a skill that arrived off-spec
		// stays editable, a write that makes it worse is refused.
		err = skill.ValidateSpecEdit(onDisk, content)
	}
	if err != nil {
		// The parser's own error, unchanged: it names what is wrong with the
		// file, and the model fixes it rather than being told a story about
		// why it matters.
		return err
	}
	parsed, err := skill.Parse(strings.NewReader(string(content)))
	if err != nil || parsed == nil {
		return err
	}
	slug := filepath.Base(dir)
	name := strings.TrimSpace(parsed.Name)
	renamed := true
	if prior, perr := skill.Parse(strings.NewReader(string(onDisk))); !creating && perr == nil && prior != nil {
		renamed = name != strings.TrimSpace(prior.Name)
	}
	// Exact on creation and on a rename, as the spec states it. A mismatch the
	// file already carried is inherited — the model cannot rename a directory
	// with a file write — and the scan reports it.
	if name != "" && name != slug && (creating || renamed) {
		return fmt.Errorf("frontmatter name %q does not match the skill directory %q: a skill is addressed by the name in its frontmatter, so the two must be spelled the same", name, slug)
	}
	// A skill whose name collides with a builtin slash command would take that
	// command over, because a skill-derived command answers before the builtin
	// table does. Refused when the write would introduce the collision: a
	// SKILL.md that already exists under that name collides no less for being
	// refused, and refusing its edits would only make a shipped skill
	// uncorrectable.
	if isBuiltin != nil && isBuiltin(skill.NormalizeToken(slug)) {
		if _, statErr := os.Stat(filepath.Join(dir, "SKILL.md")); statErr != nil {
			return fmt.Errorf("skill name %q collides with a built-in slash command; pick another name, because a skill named this answers to /%s instead of the built-in command", slug, skill.NormalizeToken(slug))
		}
	}
	return nil
}

// skillRootChildDir reports whether path is a skill's SKILL.md — the formal
// directory (<skill root>/<name>/SKILL.md, one bundle level deeper included)
// or its draft (<skill root>/.drafts/<name>/SKILL.md) — and returns the
// directory the skill's name must match. Both sides are canonicalized first —
// symlink and all — so a path that only reaches the same file through a link
// is judged like the file it is.
func skillRootChildDir(path string, canonicalRoots []string) (string, bool) {
	canonical := skill.CanonicalSkillPath(path)
	if canonical == "" || !strings.EqualFold(filepath.Base(canonical), "SKILL.md") {
		return "", false
	}
	dir := filepath.Dir(canonical)
	parent := filepath.Dir(dir)
	for _, root := range canonicalRoots {
		if parent == root {
			return dir, true
		}
		// A bundled skill lives one level deeper inside a namespace directory
		// (a bundle's own subdirectory), which discovery also accepts.
		if filepath.Dir(parent) == root {
			return dir, true
		}
		// A draft lives in the root's .drafts directory; the directory name
		// beside the SKILL.md is the skill's name there too.
		if filepath.Base(parent) == ".drafts" && filepath.Dir(parent) == root {
			return dir, true
		}
	}
	return "", false
}
