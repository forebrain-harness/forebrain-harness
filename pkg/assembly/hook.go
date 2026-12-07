package assembly

import (
	"context"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

type Hook struct {
	Cfg                 *appcfg.Root
	Home                string
	WorkspaceRoot       string
	Store               *state.SessionStore
	RunRT               *state.RunStore
	SkillHub            *skill.Hub
	ReadStatesProvider  func() []tool.ReadState
	ModeProvider        func(sessionID string) (mode string, phase string)
	SnapshotWriter      func(sessionID string, snapshot AssemblyResult)
	ModelLimitsProvider func(sessionID string) (llm.Limits, bool)
	// EstimatorProvider returns the estimator of the model one session runs
	// on, so the context panel counts the conversation in the unit the
	// compaction decision does. Nil counts with the default estimator.
	EstimatorProvider func(sessionID string) llm.Estimator
	// ModelProvider names the provider/model one session's conversation runs
	// on and ModelHitProvider answers the capability row it comes from, so the
	// pressure warning divides by the same window the compaction checkpoints do
	// (plan 452). Nil leaves the catalog window in force.
	ModelProvider    func(sessionID string) (string, string)
	ModelHitProvider func(sessionID string) (llm.Hit, bool)
}

func NewHook(cfg *appcfg.Root, store *state.SessionStore) *Hook {
	return &Hook{
		Cfg:   cfg,
		Store: store,
	}
}

func (h *Hook) Hook() hook.AgentHook {
	return h.run
}

func (h *Hook) Assemble(ctx context.Context, hc hook.HookContext, text string) (AssemblyResult, bool, error) {
	if h == nil {
		return AssemblyResult{}, false, nil
	}
	if !hook.InteractiveTrigger(hc.Trigger) {
		return AssemblyResult{}, false, nil
	}
	promptText := strings.TrimSpace(text)
	query := strings.TrimSpace(hc.RawInput)
	if query == "" {
		query = promptText
	}
	if promptText == "" || strings.HasPrefix(promptText, "/") {
		return AssemblyResult{}, false, nil
	}
	sid := strings.TrimSpace(hc.SessionID)
	if sid == "" {
		sid = "default"
	}
	mode := "agent"
	if h.ModeProvider != nil {
		m, _ := h.ModeProvider(sid)
		if strings.TrimSpace(m) != "" {
			mode = strings.TrimSpace(m)
		}
	}
	// The runner stamps the session project root on the turn's context; the
	// git source reads it as "the current directory" instead of the process
	// directory. Empty (assembly outside a turn) falls back to the process
	// directory inside WorkingDir.
	workingDir, _ := tool.WorkingDir(ctx)
	req := AssemblyRequest{
		SessionID:   sid,
		RunID:       strings.TrimSpace(hc.RunID),
		Channel:     hc.Channel,
		RunKind:     hc.RunKind,
		AgentID:     hc.AgentID,
		Mode:        mode,
		Query:       query,
		LimitTokens: 0,
		MaxItems:    0,
		Now:         time.Now().UTC(),
		WorkingDir:  workingDir,
	}
	ApplyRetrievalPlan(&req)
	engine := New()
	if h.ReadStatesProvider != nil {
		engine.Register(RecentFilesSource{ReadStatesProvider: h.ReadStatesProvider})
	}
	engine.Register(GitContextSource{})
	// Skills reach the model through the prompt catalog, not an index source.
	res := engine.Build(req)
	if h.Cfg != nil {
		rr := safety.ResolveFromRoot(h.Cfg)
		var nextItems []ContextItem
		for _, it := range res.Items {
			chunks := safety.ContextItemsToChunks(it.SourceID, it.Content)
			kept, _ := safety.EvaluateRetrieval(rr, chunks)
			if len(kept) == 0 {
				continue
			}
			it.Content = kept[0].Text
			nextItems = append(nextItems, it)
		}
		res.Items = nextItems
		// Resolve the model's real token limits (models.json) so auto-compaction
		// triggers against the actual context window, not the small RAG-injection
		// budget. Config ModelContextTokens is a fallback when the catalog misses.
		var limits llm.Limits
		if h.ModelLimitsProvider != nil {
			if l, ok := h.ModelLimitsProvider(sid); ok {
				limits = l
			}
		}
		if limits.Context <= 0 {
			limits.Context = h.Cfg.Agents.Defaults.ContextInject.ModelContextTokens
		}
		res.ModelContextTokens = limits.Context
		res.MaxOutputTokens = limits.EffectiveOutputReserve()
		// The same denominator the auto-compaction threshold divides by, so the
		// warning and the checkpoint agree on how full the window is — resolved
		// the one way (state.ResolveEffectiveWindow), so it also carries what
		// the provider has demonstrated for this row (plan 452).
		provider, model := "", ""
		if h.ModelProvider != nil {
			provider, model = h.ModelProvider(sid)
		}
		rowID := ""
		if h.Store != nil {
			if sel, ok, err := h.Store.SessionModelSelection(context.Background(), sid); err == nil && ok {
				rowID = strings.TrimSpace(sel.ModelID)
			}
		}
		hit, hitKnown := llm.Hit{}, false
		if h.ModelHitProvider != nil {
			hit, hitKnown = h.ModelHitProvider(sid)
		}
		if !hitKnown {
			// No row-aware provider: the limits this hook already resolved are
			// the catalog side of the window.
			hit = llm.Hit{
				ContextWindow:    int64(limits.Context),
				InputTokenLimit:  int64(limits.Input),
				DefaultMaxTokens: int64(limits.Output),
			}
		}
		effInput := state.ResolveEffectiveWindow(rowID, provider, model, hit, h.Cfg.Agents.Defaults.ContextInject.ModelContextTokens)
		res.EffectiveInputTokens = effInput
		// Conversation size: the whole prompt the model last reported (cache
		// reads and writes included) plus its output, then a local estimate of
		// what was appended since — or of everything, before any usage came
		// back. Read from the session's own messages with the same function and
		// the same row limit the pre-turn checkpoint decides on, so the warning
		// and that checkpoint cannot state different sizes (plan 452).
		if h.Store != nil {
			if turns, err := h.Store.ListRecentMessages(context.Background(), sid, 5000); err == nil {
				if h.EstimatorProvider != nil {
					res.ConversationTokens = state.TokenCountWithEstimationFor(turns, h.EstimatorProvider(sid))
				} else {
					res.ConversationTokens = state.TokenCountWithEstimation(turns)
				}
			}
		}
		if effInput > 0 {
			// Project the next request: prior conversation + this turn's injected
			// context + query. Conservative (slightly over-counts) so we compact
			// before the provider rejects the call.
			projected := res.ConversationTokens + res.ProjectedContextTokens
			remaining := effInput - projected
			res.ProjectedContextTokens = projected
			res.RemainingContextTokens = remaining
			// Two levels only: the warning says room is running out, and the
			// compaction threshold — the same window at a larger share — is what
			// acts on it.
			warnAt := effInput * h.Cfg.Agents.Defaults.ContextInject.EffectiveWarnRemainingPercent() / 100
			if remaining < warnAt {
				res.ContextPressure = "warn"
			} else {
				res.ContextPressure = "ok"
			}
		}
	}
	return res, true, nil
}

func (h *Hook) run(ctx context.Context, phase string, hc hook.HookContext, text string) (hook.PreHookResult, error) {
	out := hook.PreHookResult{Text: text}
	if h == nil || phase != "pre" {
		return out, nil
	}
	res, ok, err := h.Assemble(ctx, hc, text)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, nil
	}
	if h.SnapshotWriter != nil {
		h.SnapshotWriter(strings.TrimSpace(res.SessionID), res)
	}
	return out, nil
}
