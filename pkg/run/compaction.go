// Compaction: proactive trigger, chain, and adoption back into the session.
package run

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// compactModelLimit resolves the budget independently of the optional context
// snapshot. Resume and worker runs may never execute the interactive assembly
// hook, and a snapshot can describe a previously selected model.
//
// hit is the capability row the request actually goes to, resolved by the
// caller — the installed row table plus any dispatch-time override
// (SubagentModelOverride.Caps) — so the window this checkpoint fires at is the
// one the gauge reads (plan 452).
func compactModelLimit(snapshotRaw json.RawMessage, rowID, provider, model string, configContextTokens int, hit llm.Hit, known bool) int {
	if !known || hit.Limits().EffectiveInputLimit() <= 0 {
		if window := modelContextLimitFromSnapshot(snapshotRaw); window > 0 {
			return llm.EffectiveWindowForRow(rowID, provider, model, window)
		}
	}
	// Match the pre-turn path's fallback for uncatalogued models, including
	// the configured context window; a missing snapshot must not disable
	// compaction.
	return state.ResolveEffectiveWindow(rowID, provider, model, hit, configContextTokens)
}

// modelContextLimitFromSnapshot extracts the effective input window size used
// for compaction decisions. Older snapshots only carry the total context
// window, so keep that as a compatibility fallback.
func modelContextLimitFromSnapshot(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var snap struct {
		EffectiveInputTokens int `json:"effective_input_tokens"`
		ModelContextTokens   int `json:"model_context_tokens"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return 0
	}
	if snap.EffectiveInputTokens > 0 {
		return snap.EffectiveInputTokens
	}
	return snap.ModelContextTokens
}

type CompactChainDeps struct {
	// TryCompact checkpoints the live history — messages and tools are the
	// request the agent is about to make. Reactive marks a compaction forced by
	// the provider rejecting that request as too large. Occupancy is that
	// request's projected size, the number the decision was made on: the card
	// reports it as what the compaction fired at, so it reads the same as the
	// gauge and the threshold instead of a second, local estimate.
	TryCompact func(ctx context.Context, messages []llm.Message, tools []*llm.Tool, reactive bool, occupancy int) ([]llm.Message, bool, error)
	// AutoCompactPercent is the share of the effective input window at which
	// this checkpoint fires, and ConfigContextTokens the configured context
	// window used when the catalog knows none — the same two the pre-turn
	// checkpoint measures against, so both fire at the same real size.
	AutoCompactPercent  int
	ConfigContextTokens int
	// ActiveModel identifies the model the next call will use, so observed
	// context-window behaviour can be attributed to it. It takes the calling
	// context because a shared runner may serve conversations on different
	// models.
	ActiveModel func(ctx context.Context) (provider string, model string)
	// ActiveModelRow names the configured row ActiveModel's model comes from:
	// capabilities and observed window behaviour belong to the row, so two rows
	// naming one provider/model keep their own (owner 2026-11-10). "" falls back
	// to the pair, which is what a caller that knows no row has.
	ActiveModelRow func(ctx context.Context) string
	// ModelHit resolves the capability row the next call actually goes to: the
	// installed row table plus any dispatch-time override
	// (SubagentModelOverride.Caps), which LookupRow alone does not see. The
	// window this checkpoint fires at is therefore the one the gauge reads
	// (plan 452). Nil falls back to the installed row table.
	ModelHit func(ctx context.Context) (llm.Hit, bool)
}

func (d *CompactChainDeps) activeModel(ctx context.Context) (string, string) {
	if d == nil || d.ActiveModel == nil {
		return "", ""
	}
	return d.ActiveModel(ctx)
}

// activeModelRow is the row activeModel's model comes from, "" when unknown.
func (d *CompactChainDeps) activeModelRow(ctx context.Context) string {
	if d == nil || d.ActiveModelRow == nil {
		return ""
	}
	return d.ActiveModelRow(ctx)
}

// modelHit is the capability row this checkpoint's request goes to. A deps
// without ModelHit falls back to the installed row table, which is what every
// caller had before plan 452.
func (d *CompactChainDeps) modelHit(ctx context.Context) (llm.Hit, bool) {
	if d == nil {
		return llm.Hit{}, false
	}
	if d.ModelHit != nil {
		return d.ModelHit(ctx)
	}
	provider, model := d.activeModel(ctx)
	return llm.LookupRow(d.activeModelRow(ctx), provider, model)
}

func (d *CompactChainDeps) tryCompact(ctx context.Context, messages []llm.Message, tools []*llm.Tool, reactive bool, occupancy int) ([]llm.Message, bool) {
	if d == nil || d.TryCompact == nil {
		return nil, false
	}
	// A failed compaction has already reported itself through its lifecycle
	// events; the call it was made for goes ahead with the history unchanged.
	compacted, ok, err := d.TryCompact(llm.WithMutedForegroundStream(ctx), messages, tools, reactive, occupancy)
	return compacted, ok && err == nil
}

// compactIfNeeded implements the single checkpoint path. Crossing the
// configured percent of the window replaces the active history with one compact
// checkpoint.
//
// decision and checkpoint are different slices on purpose (plan 452): the
// decision measures the whole request the call is about to make, the provisional
// tail included, so a steer riding on it can push the request over the
// threshold; the checkpoint still compacts only the settled head, which is the
// only part a durable boundary may fold in. When there is no provisional tail
// the two are the same slice.
func compactIfNeeded(
	ctx context.Context,
	decision []llm.Message,
	checkpoint []llm.Message,
	snapshotRaw json.RawMessage,
	deps *CompactChainDeps,
	tools []*llm.Tool,
) ([]llm.Message, bool) {
	provider, model := deps.activeModel(ctx)
	hit, known := deps.modelHit(ctx)
	modelLimit := compactModelLimit(snapshotRaw, deps.activeModelRow(ctx), provider, model, deps.ConfigContextTokens, hit, known)
	if deps == nil || modelLimit <= 0 || deps.TryCompact == nil {
		return checkpoint, false
	}
	occupancy := requestOccupancy(ctx, deps.activeModelRow(ctx), provider, model, tools, decision)
	if !compactThresholdReached(occupancy, modelLimit, deps) {
		return checkpoint, false
	}
	compacted, ok := deps.tryCompact(ctx, checkpoint, tools, false, occupancy)
	if !ok {
		return checkpoint, false
	}
	return compacted, true
}

func shouldCompactMessages(ctx context.Context, messages []llm.Message, modelLimit int, deps *CompactChainDeps, tools []*llm.Tool, provider, model string) bool {
	if modelLimit <= 0 {
		return false
	}
	return compactThresholdReached(requestOccupancy(ctx, "", provider, model, tools, messages), modelLimit, deps)
}

// requestOccupancy is this request's projected size: the history plus the tool
// schemas every call carries, corrected by the overhead the provider has
// reported. The compaction threshold, the card and the gauge all read it, so
// they cannot state different sizes for the same request.
//
// This mid-turn checkpoint must count with the session's own model's estimator,
// the same one the pre-turn checkpoint (assembly.autoCompactDecision) and the
// observed overhead (RecordSuccessFor/RecordOverflow) use. The overhead is
// server-real minus local-estimate; if the decision counted with a different
// tokenizer than the observation measured against, the learned overhead would
// be added to the wrong base and the two checkpoints would fire at different
// real sizes. The agent session travels with it for the same reason: the
// overhead is that session's own invisible prefix (plan 452).
func requestOccupancy(ctx context.Context, rowID, provider, model string, tools []*llm.Tool, messages []llm.Message) int {
	return llm.ProjectRequestTokensForRow(rowID, provider, model, llm.EstimatorFor(provider, model), llm.AgentSessionIDFromContext(ctx), messages, tools)
}

// compactThresholdReached reports whether occupancy has crossed this
// checkpoint's firing point: the window itself, or the configured share of it.
func compactThresholdReached(occupancy, modelLimit int, deps *CompactChainDeps) bool {
	if modelLimit <= 0 {
		return false
	}
	if occupancy >= modelLimit {
		return true
	}
	threshold := modelLimit * autoCompactPercent(deps) / 100
	return occupancy >= threshold
}

// autoCompactPercent is the configured share of the window this checkpoint
// fires at. A deps value outside the range the setting accepts is clamped the
// same way the pre-turn checkpoint clamps it.
func autoCompactPercent(deps *CompactChainDeps) int {
	percent := appcfg.DefaultAutoCompactPercent
	if deps != nil && deps.AutoCompactPercent > 0 {
		percent = deps.AutoCompactPercent
	}
	return min(max(percent, appcfg.MinAutoCompactPercent), appcfg.MaxAutoCompactPercent)
}

// compactionAdoptionSink is a context-scoped, one-shot channel that lets an
// inner LLM wrapper (recoverableLLM) hand the compacted replacement history back
// to the enclosing tool-orchestration loop.
//
// A compaction must replace the live history, not just the request: when a
// mid-turn compaction replaces the model context, the LIVE session must adopt the
// compacted messages, otherwise the orchestration keeps growing an uncompacted
// slice that is later persisted verbatim — re-appending the pre-compaction
// history (and its summary) after every new checkpoint boundary and blowing the
// projected context back up on the next round.
//
// A context value is used instead of a Result field because several passthrough
// wrappers (guardrails, fork capture) sit between the orchestration loop and
// recoverableLLM; a context holder survives them all without each wrapper
// having to forward a new Result field.
type compactionAdoptionSink struct {
	mu       sync.Mutex
	replaced []llm.Message
	adopted  bool
}

func (s *compactionAdoptionSink) record(messages []llm.Message) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replaced = append([]llm.Message(nil), messages...)
	s.adopted = true
}

// peek returns the recorded compacted history without consuming it, so a writer
// that runs while the model call is still in flight can build its rows on the
// checkpoint instead of the pre-compaction history the loop has not replaced yet.
func (s *compactionAdoptionSink) peek() ([]llm.Message, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.adopted {
		return nil, false
	}
	return s.replaced, true
}

// take returns the recorded compacted history exactly once, clearing the sink so
// the next inner call starts fresh.
func (s *compactionAdoptionSink) take() ([]llm.Message, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.adopted {
		return nil, false
	}
	out := s.replaced
	s.replaced, s.adopted = nil, false
	return out, true
}

type compactionAdoptionSinkKey struct{}

func withCompactionAdoptionSink(ctx context.Context, sink *compactionAdoptionSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, compactionAdoptionSinkKey{}, sink)
}

func compactionAdoptionSinkFromContext(ctx context.Context) *compactionAdoptionSink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(compactionAdoptionSinkKey{}).(*compactionAdoptionSink)
	return sink
}

// recordCompactionAdoption publishes the compacted replacement history to the
// enclosing orchestration loop, if one installed a sink. No-op otherwise (e.g.
// direct LLM callers that keep no long-lived session).
func recordCompactionAdoption(ctx context.Context, messages []llm.Message) {
	if len(messages) == 0 {
		return
	}
	compactionAdoptionSinkFromContext(ctx).record(messages)
}

// provisionalTail marks the trailing messages of one model call that are not
// settled history yet: the queued steers riding on it — and, when they reopened
// a finished turn, the answer they follow — any of which the user can still
// retract until the call commits. recoverableLLM keeps them out of a
// checkpoint, which is durable: a retracted steer must never survive in it, and
// a steer rolled back after a failed call is sent again, so folding it in would
// send it twice.
type provisionalTail struct {
	sent    int             // length of the message slice the call was handed
	count   int             // how many of its trailing messages are provisional
	history string          // the history this tail belongs to (see historyKey)
	outer   context.Context // the orchestration context, without the call's retraction abort
}

type provisionalTailKey struct{}

// withProvisionalTail marks the last count of the sent messages handed to the
// call made under ctx as provisional. outer is the context the call's own was
// derived from: a compaction runs on its cancellation, not the call's, so a
// retraction that aborts the call does not throw away a checkpoint that never
// included the retracted steer.
func withProvisionalTail(ctx, outer context.Context, sent, count int) context.Context {
	if count <= 0 || count > sent {
		return ctx
	}
	return context.WithValue(ctx, provisionalTailKey{}, provisionalTail{
		sent: sent, count: count, history: historyKey(outer), outer: outer,
	})
}

// provisionalTailLen reports how many trailing messages of a sent slice are
// provisional, and whether they can be told apart at all. A call that carries no
// tail of its own has none: a context with no recorded tail says (0, true), and
// so does a tail recorded for another history — a subagent dispatched during a
// steered call inherits that call's context and is exactly that case, and it
// compacts its own history as it always did. A tail recorded for this very
// history whose length no longer matches the slice in hand was reshaped on the
// way from the orchestration loop: its provisional messages are somewhere in it,
// but no longer at a known place, so a checkpoint must not be taken from it.
func provisionalTailLen(ctx context.Context, sent int) (int, bool) {
	if ctx == nil {
		return 0, true
	}
	pt, ok := ctx.Value(provisionalTailKey{}).(provisionalTail)
	if !ok || pt.history != historyKey(ctx) {
		return 0, true
	}
	if pt.sent != sent {
		return 0, false
	}
	return pt.count, true
}

// compactionContext is ctx minus the call's retraction abort: it keeps every
// value, but it is cancelled only when the orchestration context is. Without a
// provisional tail there is nothing to retract, and ctx is returned as is.
func compactionContext(ctx context.Context) (context.Context, func()) {
	pt, ok := ctx.Value(provisionalTailKey{}).(provisionalTail)
	if !ok || pt.outer == nil {
		return ctx, func() {}
	}
	detached, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stop := context.AfterFunc(pt.outer, func() { cancel(context.Cause(pt.outer)) })
	return detached, func() {
		stop()
		cancel(nil)
	}
}

// joinProvisionalTail appends the provisional messages after a checkpoint, in a
// fresh slice so the checkpoint the run guard caches is never written through.
func joinProvisionalTail(head, tail []llm.Message) []llm.Message {
	if len(tail) == 0 {
		return head
	}
	out := make([]llm.Message, 0, len(head)+len(tail))
	out = append(out, head...)
	return append(out, tail...)
}

// CompactBudgetOptions is the budget every gauge and the compaction decision
// divide by: the configured auto-compaction percent and the configured context
// window, which stands in when the model catalog knows no window for a model.
// One reader for both surfaces, so the footer, /context and the checkpoint that
// fires cannot measure against different denominators.
func CompactBudgetOptions(cfg *appcfg.Root) state.TokenBudgetOptions {
	if cfg == nil {
		return state.TokenBudgetOptions{}
	}
	return state.TokenBudgetOptions{
		AutoCompactPercent:    cfg.Compact.EffectiveAutoCompactPercent(),
		FallbackContextTokens: cfg.Agents.Defaults.ContextInject.ModelContextTokens,
	}
}

// CompactionService assembles the compaction service for an explicit /compact.
//
// It was implemented twice, byte for byte, in the TUI and the gateway, and the
// only difference was how each surface named its session store. The wiring is a
// pure function of the Runner plus the session store, so it lives here rather
// than being duplicated wherever a surface draws a compact command.
func CompactionService(r *Runner, sessions *state.SessionStore) assembly.Service {
	out := assembly.Service{Sessions: sessions}
	if r == nil {
		return out
	}
	out.CompactLLM = r.agentCompactClientFor
	out.ModelProvider = r.ContextCompactModelProvider
	out.CompactLLMForModel = r.ContextCompactLLMForModel
	out.PrimaryModel = func(ctx context.Context) (string, string) { return r.agentModelFor(ctx) }
	// The manual /compact path reads the same row as the interactive run's auto-compaction; without these two the pair's catalog values and the shared observation bucket stay in force (plan 291).
	out.ModelHit = r.modelHitFor
	out.ModelRow = r.agentModelRowFor
	if r.Config() != nil {
		out.Prompt = r.Config().Compact.Prompt
		opts := CompactBudgetOptions(r.Config())
		out.AutoCompactPercent = opts.AutoCompactPercent
		out.ConfigContextTokens = opts.FallbackContextTokens
	}
	out.PreCompact = func(ctx context.Context, sid, trigger string) error {
		return r.RunCompactHook(ctx, "PreCompact", sid, trigger)
	}
	out.PostCompact = func(ctx context.Context, sid, trigger string) error {
		return r.RunCompactHook(ctx, "PostCompact", sid, trigger)
	}
	out.Events = event.SinkFunc(r.publishSurfaceEvent)
	out.ConversationSummary = r.conversationSummarizer
	out.SideQuestionSummary = r.sideQuestionSummarizer
	return out
}

// conversationModelSelection carries the conversation's own model choice into a
// request sent outside a turn. RunContent injects the session's stored row into
// the run's own context only, so a caller that keeps the turn's outer context —
// the idle composer's next-step suggestion, an explicit /compact — reaches the
// chain with no selection and falls through to the agent's configured default:
// another provider, with none of the cached prefix the request was shaped for.
// A context that already carries a selection keeps it, and a row the live
// config no longer offers injects nothing, so such a request runs as it did.
func (r *Runner) conversationModelSelection(ctx context.Context, sessionID string) context.Context {
	if r == nil || r.Deps == nil || r.Deps.SessionStore == nil {
		return ctx
	}
	if _, ok := SessionModelSelectionFromContext(ctx); ok {
		return ctx
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ctx
	}
	row, hasRow, err := r.Deps.SessionStore.SessionModelSelection(ctx, sid)
	if err != nil || !hasRow {
		return ctx
	}
	resolved, err := resolveSessionModelRow(r, row)
	if err != nil {
		return ctx
	}
	return WithSessionModelSelection(ctx, resolved)
}

// conversationSummarizer sends a stored conversation's summary request as its
// next request would be sent: the conversation's head and history, the
// agent's tools, through the chain that shapes a request's prefix — the same
// bytes every turn of the conversation starts with.
func (r *Runner) conversationSummarizer(sessionID string) assembly.ConversationSummarizer {
	r.mu.load.RLock()
	main, transcript, chain := r.main, r.transcript, r.summaryLLM
	r.mu.load.RUnlock()
	if main == nil || chain == nil || transcript.store == nil {
		// Not loaded yet: there is no conversation request to reproduce, and
		// the summary is asked for on its own.
		return nil
	}
	tools := main.Tools()
	return func(ctx context.Context, instruction llm.Message) (*llm.Result, error) {
		ctx = llm.WithAgentSessionID(ctx, sessionID)
		ctx = r.conversationModelSelection(ctx, sessionID)
		// A fork runs on the system frozen at its birth (decision D6), so its
		// head is that system and its tools are the fork runtime's — the same
		// prefix its continuation replays. Everything else starts at the
		// conversation's own head, whose system the typed wrappers substitute
		// per request.
		session := transcript
		headTools := tools
		head := transcript.head(ctx)
		if frozen, ok, ferr := transcript.store.SessionPromptState(ctx, sessionID, forkSystemPromptKey); ferr == nil && ok && strings.TrimSpace(frozen) != "" {
			session = transcriptSession{store: transcript.store, systemPrompt: frozen, resolver: r.FileResolver}
			head = []llm.Message{llm.SystemMessage(frozen)}
			headTools = r.LoadedTools()
		}
		history, err := session.history(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		return chain.Execute(ctx, append(append(head, history...), instruction), headTools)
	}
}

// sideQuestionSummarizer is conversationSummarizer for a request asked beside
// the conversation rather than as its next request — the prompt suggestion,
// which a turn's end launches while the surface is still persisting that turn.
// The head and the tools are the same; the history is read the way a side
// question reads it (sideQuestionPrefix), so nothing is written from the
// background request and a call no result answers yet gets a placeholder in
// this request alone. The next-request reading repaired the store first, and
// when that write failed — busy with the surface's own writes — the dangling
// row went out unrepaired and every strict endpoint refused it (MiniMax: "tool
// call result does not follow tool call (2013)"), which cost nothing but the
// suggestion, silently.
func (r *Runner) sideQuestionSummarizer(sessionID string) assembly.ConversationSummarizer {
	r.mu.load.RLock()
	main, transcript, chain := r.main, r.transcript, r.summaryLLM
	r.mu.load.RUnlock()
	if main == nil || chain == nil || transcript.store == nil {
		return nil
	}
	return func(ctx context.Context, instruction llm.Message) (*llm.Result, error) {
		ctx = llm.WithAgentSessionID(ctx, sessionID)
		ctx = r.conversationModelSelection(ctx, sessionID)
		prefix, tools, err := r.sideQuestionPrefix(ctx, transcript, main.Tools(), sessionID)
		if err != nil {
			return nil, err
		}
		return chain.Execute(ctx, append(prefix, instruction), tools)
	}
}
