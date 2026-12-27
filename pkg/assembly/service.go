package assembly

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/google/uuid"
)

const (
	ErrorMessageNotEnoughMessages = "not enough messages to compact"
	localUserHistoryTokenBudget   = 20_000
	// localCompactMaxAttempts bounds the halving retry loop. Each attempt halves
	// the budget, so this covers a ~1000x reduction.
	localCompactMaxAttempts = 10
	// summaryInputFraction leaves headroom for provider-side prompt scaffolding
	// the local estimator cannot see.
	summaryInputFraction = 0.85
)

// A checkpoint's strategy, as persisted in its boundary metadata. It says which
// compaction produced the checkpoint, which is what tells a reader whether the
// replacement history is portable: strategyRemote holds a provider-private
// opaque item that only its issuing provider can replay.
const (
	strategyLocal  = "local"
	strategyRemote = "remote_v2"
)

// reasonRemoteCheckpointProviderSwitch is the auto-compaction reason for the
// one case where a switch itself forces a checkpoint: the next request goes to
// a different provider than the one that produced the newest remote checkpoint.
const reasonRemoteCheckpointProviderSwitch = "remote_checkpoint_provider_switch"

// isRemoteCompactStrategy reports whether a checkpoint's strategy names a
// provider-native compaction. "remote_v1" is the retired spelling; checkpoints
// written by it are still on disk and are just as provider-private.
func isRemoteCompactStrategy(strategy string) bool {
	return strings.HasPrefix(strings.TrimSpace(strategy), "remote")
}

const DefaultPrompt = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- Exact file paths of user-provided screenshots and attachments (keep their [Image: source: ...] paths verbatim so they can be re-opened)
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.`

// SummaryPrefix re-exports state.CompactSummaryPrefix so the two layers can
// never drift: the compact writer and the session persistence/projection
// readers must agree on exactly what marks a handoff summary.
const SummaryPrefix = state.CompactSummaryPrefix

const WarningMessage = "Every compaction drops some detail, so a fresh conversation (/new) keeps long work accurate."

type Service struct {
	Sessions *state.SessionStore
	// PrimaryModel names the model the conversation being compacted runs on.
	// It takes the calling context because the answer is per conversation: a
	// shared runner may serve sessions on different models.
	PrimaryModel func(ctx context.Context) (provider string, model string)
	// ModelHit is PrimaryModel's capability answer, read from the configured
	// row the conversation runs on (owner 2026-11-10). nil — a service built
	// without a runner — leaves the pair's catalog values in force.
	ModelHit func(ctx context.Context) (llm.Hit, bool)
	// ModelRow names the configured row the conversation's model comes from:
	// observed window behaviour belongs to that row, so two rows naming one
	// provider/model do not share a learned cap (owner 2026-11-10). nil — or
	// "" — falls back to the pair.
	ModelRow           func(ctx context.Context) string
	CompactLLM         func(ctx context.Context) llm.LLM
	ModelProvider      func(model string) string
	CompactLLMForModel func(model string) llm.LLM
	Prompt             string
	// AutoCompactPercent is the share of the effective input window at which
	// automatic compaction starts; ConfigContextTokens is the configured
	// context window used when the model catalog knows no window for this
	// model. Both come from the runtime configuration and must match what the
	// context-pressure warning measures against, so the two agree.
	AutoCompactPercent  int
	ConfigContextTokens int
	PreCompact          func(context.Context, string, string) error
	PostCompact         func(context.Context, string, string) error
	// Events receives every compaction's lifecycle: started, progress, and
	// how it ended. It is the surface's own run-event sink.
	Events event.Sink
	// ConversationSummary returns the summarizer for a stored conversation,
	// or nil when the conversation's own requests cannot be reproduced. See
	// ConversationSummarizer.
	ConversationSummary func(sessionID string) ConversationSummarizer
	// SideQuestionSummary returns the summarizer for a request asked beside the
	// conversation rather than as its next request — the prompt suggestion —
	// or nil when the conversation's own requests cannot be reproduced. It
	// reads the history without writing a repair to the store (a request a
	// turn's end launches must not race the surface still persisting that
	// turn), and a call no result answers yet gets a placeholder in the request
	// alone, so the message list is one a provider accepts whatever state the
	// store is in. The suggestion prefers it; nil falls back to
	// ConversationSummary.
	SideQuestionSummary func(sessionID string) ConversationSummarizer
}

// ConversationSummarizer sends a compaction's summary request as the
// conversation's next request — the same system prompt, injected context,
// history and tools the conversation's own requests carry, sent through the
// same chain — with instruction as its final message. The provider then finds
// the conversation's cached prompt prefix and bills the summary request only
// for the instruction and the summary, instead of reading the whole history
// again at full price.
type ConversationSummarizer func(ctx context.Context, instruction llm.Message) (*llm.Result, error)

type Result struct {
	SessionID     string
	Trigger       string
	Strategy      string
	Reason        string
	SummarySource string
	Summary       string
	BoundaryID    string
	ReplacedTurns int
	WindowNumber  int
	TokensBefore  int
	TokensAfter   int
	// Reactive marks a compaction forced by the provider rejecting a request
	// as too large, as opposed to one the threshold scheduled.
	Reactive bool
	Duration time.Duration
}

type autoCompactDecision struct {
	Should        bool
	Usage         int
	Reason        string
	PreviousModel string
}

func (s Service) ManualCompactSession(ctx context.Context, sessionID, trigger string) (Result, error) {
	if s.Sessions == nil {
		return Result{}, errors.New("nil session store")
	}
	sid := normalizedSessionID(sessionID)
	trigger = normalizedTrigger(trigger)
	messages, err := s.Sessions.ListTranscriptMessages(ctx, sid, 5000)
	if err != nil {
		return Result{}, err
	}
	// The card reports the occupancy the user was looking at: the same count
	// the gauge shows and the pre-turn checkpoint decides on. A local estimate
	// taken here would be a second measure of the same history and read lower
	// by whatever the estimator cannot see.
	before := s.gaugeUsage(ctx, sid)
	if before <= 0 {
		before = llm.EstimateMessagesWith(s.estimator(ctx), messages)
	}
	ctx, run := s.beginCompaction(ctx, sid, trigger, before)
	res, err := s.compactSession(ctx, sid, messages, trigger, "", "", false)
	if err != nil {
		run.fail(err)
		return Result{}, err
	}
	res.TokensBefore = before
	return run.finish(res), nil
}

func (s Service) AutoCompactSession(ctx context.Context, sessionID, _ string) (Result, bool, error) {
	decision, err := s.autoCompactDecision(ctx, sessionID)
	if err != nil || !decision.Should {
		return Result{}, false, err
	}
	sid := normalizedSessionID(sessionID)
	messages, err := s.Sessions.ListTranscriptMessages(ctx, sid, 5000)
	if err != nil {
		return Result{}, false, err
	}
	ctx, run := s.beginCompaction(ctx, sid, "auto", decision.Usage)
	// A provider switch re-summarizes locally: its checkpoint must be portable.
	res, err := s.compactSession(ctx, sid, messages, "auto", decision.Reason, decision.PreviousModel, decision.Reason == reasonRemoteCheckpointProviderSwitch)
	if err != nil {
		run.fail(err)
		return Result{}, false, err
	}
	// The card reports the occupancy that triggered the compaction, the same
	// number the gauge reads — not a fresh local estimate that would disagree
	// with the decision the user is looking at.
	res.TokensBefore = decision.Usage
	return run.finish(res), true, nil
}

// compactSession replaces a stored session's history with one checkpoint. The
// previous model, when set, summarizes first: the history was written for it.
// local forces the portable summarizer, which a provider switch needs.
func (s Service) compactSession(ctx context.Context, sid string, messages []llm.Message, trigger, reason, previousModel string, local bool) (Result, error) {
	if len(messages) == 0 {
		return Result{}, errors.New(ErrorMessageNotEnoughMessages)
	}
	// The newest row this compaction covers, read before the summary request:
	// a context reset that lands while the model is summarizing is only
	// visible against the row the compaction started from.
	coveredRowID, err := s.Sessions.LastTranscriptRowID(ctx, sid)
	if err != nil {
		return Result{}, err
	}
	if s.PreCompact != nil {
		if err := s.PreCompact(ctx, sid, trigger); err != nil {
			return Result{}, err
		}
	}
	var previousClient llm.LLM
	if previousModel != "" && s.CompactLLMForModel != nil {
		previousClient = s.CompactLLMForModel(previousModel)
	}
	// The conversation's own requests are sent to the current model; a
	// compaction the previous model summarizes is a different request.
	var conversation ConversationSummarizer
	if s.ConversationSummary != nil {
		conversation = s.ConversationSummary(sid)
	}
	summarizeAsConversation := conversation
	if previousClient != nil {
		summarizeAsConversation = nil
	}
	// The summary request goes to the model the history was written for when
	// there is one, so that model's window is what sizes it — not the smaller
	// one the conversation runs on now.
	target := s.currentSummaryModel(ctx)
	if previousClient != nil {
		target = s.previousSummaryModel(previousModel)
	}
	replacement, res, err := s.compactMessages(ctx, messages, nil, sid, trigger, reason, previousClient, summarizeAsConversation, local, target)
	if err != nil && previousClient != nil {
		if _, remote := previousClient.(llm.ContextCompactor); remote && shouldRetryWithCurrentModel(err) {
			replacement, res, err = s.compactMessages(ctx, messages, nil, sid, trigger, reason, nil, conversation, local, s.currentSummaryModel(ctx))
		}
	}
	if err != nil {
		return Result{}, err
	}
	if res, err = s.persistCheckpoint(ctx, sid, replacement, res, coveredRowID); err != nil {
		return Result{}, err
	}
	s.runPostCompact(ctx, sid, trigger)
	return res, nil
}

// runPostCompact notifies the PostCompact hook of a checkpoint that is already
// committed. The hook cannot undo it: reporting its failure as a failed
// compaction would tell the caller the history is unchanged when it was
// replaced — and a mid-turn caller that believed that would keep growing the
// uncompacted slice and persist the compacted prefix after the new boundary.
func (s Service) runPostCompact(ctx context.Context, sid, trigger string) {
	if s.PostCompact == nil {
		return
	}
	if err := s.PostCompact(ctx, sid, trigger); err != nil {
		slog.WarnContext(ctx, "PostCompact hook failed after the checkpoint was committed", "session_id", sid, "trigger", trigger, "error", err)
	}
}

// ShouldAutoCompactSession deliberately ignores pending input.
// The explicit threshold is clamped to 90% of the window.
func (s Service) ShouldAutoCompactSession(ctx context.Context, sessionID, _ string) (bool, int, error) {
	decision, err := s.autoCompactDecision(ctx, sessionID)
	return decision.Should, decision.Usage, err
}

func (s Service) autoCompactDecision(ctx context.Context, sessionID string) (autoCompactDecision, error) {
	if s.Sessions == nil {
		return autoCompactDecision{}, nil
	}
	sid := normalizedSessionID(sessionID)
	turns, err := s.Sessions.ListRecentMessages(ctx, sid, 5000)
	if err != nil {
		return autoCompactDecision{}, err
	}
	// Resolve the model before measuring: the occupancy number the card
	// reports and the threshold both come from this session's own model's
	// tokenizer, not a process-wide default. The mid-turn checkpoint
	// (shouldCompactMessages) resolves the same way, so the two agree.
	provider, model := s.projectionModel(ctx)
	est := llm.EstimatorFor(provider, model)
	usage := state.TokenCountWithEstimationFor(turns, est)
	limits, _ := s.modelLimits(ctx, provider, model)
	budget := state.CalculateTokenBudgetWithOptions(usage, model, limits, state.TokenBudgetOptions{
		AutoCompactPercent:    s.AutoCompactPercent,
		FallbackContextTokens: s.ConfigContextTokens,
		// The same window the mid-turn checkpoint and the gauge divide by
		// (plan 452): the row's catalog entry, its effective input limit, the
		// configured fallback, and what the provider has demonstrated for it.
		EffectiveWindow: state.ResolveEffectiveWindow(s.modelRow(ctx), provider, model, limits, s.ConfigContextTokens),
	})
	previousModel := lastAssistantModel(turns)
	if previousModel != "" {
		previousProvider := ""
		if s.ModelProvider != nil {
			previousProvider = s.ModelProvider(previousModel)
		}
		modelChanged := !strings.EqualFold(previousModel, model)
		providerChanged := previousProvider != "" && provider != "" && !strings.EqualFold(previousProvider, provider)
		if modelChanged || providerChanged {
			// The previous model is known by its pair alone — the message row
			// carries no configured-row id — so its overrides apply only when
			// that pair names one row (owner 2026-11-10).
			previousLimits, previousKnown := llm.Lookup(previousProvider, previousModel)
			currentLimits, currentKnown := s.modelLimits(ctx, provider, model)
			if previousKnown && currentKnown {
				// Both sides go through the one window resolution (plan 452):
				// a downshift is judged against the windows the provider has
				// actually demonstrated, not the raw catalog limits.
				previousWindow := state.ResolveEffectiveWindow("", previousProvider, previousModel, previousLimits, s.ConfigContextTokens)
				currentWindow := state.ResolveEffectiveWindow(s.modelRow(ctx), provider, model, currentLimits, s.ConfigContextTokens)
				if reason := modelChangeCompactReason(usage, budget.AutoCompactThreshold, previousLimits, currentLimits, previousWindow, currentWindow); reason != "" {
					return autoCompactDecision{Should: true, Usage: usage, Reason: reason, PreviousModel: previousModel}, nil
				}
			}
			if providerChanged {
				// The newest checkpoint, when a provider-native compaction
				// produced it, carries an opaque item only its own provider can
				// replay. Handing it to the next provider would send bytes that
				// provider cannot read, so the history is summarized locally
				// first and the new provider starts from a portable checkpoint.
				_, checkpoint, checkpointErr := s.Sessions.LatestCompactBoundary(ctx, sid)
				if checkpointErr != nil {
					return autoCompactDecision{}, checkpointErr
				}
				if isRemoteCompactStrategy(checkpoint.Strategy) {
					return autoCompactDecision{Should: true, Usage: usage, Reason: reasonRemoteCheckpointProviderSwitch}, nil
				}
			}
			// Provider/model switch without compaction. The new provider's
			// cache has never seen this session's prefix, so the next request
			// is a guaranteed full miss of `usage` tokens. This is the
			// conservative posture: compaction is NOT forced (a checkpoint
			// shrinks Σprompt, which is cost-positive but hit-rate-neutral at
			// best); the switch is declared to the prefix tracker and called
			// out loudly enough that the cost is visible instead of silent.
			llm.RecordPrefixGeneration(sid, "provider_switch", usage, previousProvider+"/"+previousModel+"->"+provider+"/"+model)
			slog.WarnContext(ctx, "model switch starts a new prompt-cache generation: the new provider holds none of this session's cached prefix",
				"session_id", sid, "previous_model", previousModel, "model", model, "prompt_tokens", usage)
		}
	}
	threshold := budget.AutoCompactThreshold
	if usage >= budget.EffectiveContextWindow {
		return autoCompactDecision{Should: true, Usage: usage, Reason: "model_context_window_pressure"}, nil
	}
	return autoCompactDecision{Should: usage >= threshold, Usage: usage, Reason: "model_context_window_pressure"}, nil
}

// modelChangeCompactReason decides whether a model switch alone forces a
// checkpoint. previousWindow and currentWindow are the two sides resolved by
// state.ResolveEffectiveWindow, so a downshift is judged against the windows
// the provider has demonstrated for each model rather than their raw catalog
// limits (plan 452).
func modelChangeCompactReason(usage int, currentAutoLimit int, previous, current llm.Hit, previousWindow, currentWindow int) string {
	if previous.CompHash != "" && current.CompHash != "" && previous.CompHash != current.CompHash {
		return "comp_hash_changed"
	}
	if previousWindow <= currentWindow {
		return ""
	}
	if usage >= currentWindow {
		return "model_downshift"
	}
	if usage > currentAutoLimit {
		return "model_downshift"
	}
	return ""
}

// TryCompactOnMessages checkpoints a live agent's history mid-turn and returns
// the history the next request carries. Reactive marks a compaction forced by
// the provider rejecting the request as too large. Conversation, when set,
// sends the summary request as the request the agent was about to make.
// Occupancy is the projected size of the request the checkpoint fired on — the
// number the decision was made on, which the card reports; 0 falls back to a
// local estimate of the history.
func (s Service) TryCompactOnMessages(ctx context.Context, messages []llm.Message, tools []*llm.Tool, sessionID string, reactive bool, conversation ConversationSummarizer, occupancy int) ([]llm.Message, bool, error) {
	if s.Sessions == nil || s.CompactLLM == nil || strings.TrimSpace(sessionID) == "" || len(messages) == 0 {
		return nil, false, nil
	}
	before := occupancy
	if before <= 0 {
		before = llm.EstimateMessagesWith(s.estimator(ctx), messages)
	}
	// A compaction the provider forced is announced as what it is: the
	// lifecycle's trigger is the only place a surface learns the compaction was
	// reactive before its payload lands.
	trigger := "auto"
	if reactive {
		trigger = "reactive"
	}
	ctx, run := s.beginCompaction(ctx, sessionID, trigger, before)
	replacement, result, err := s.compactLiveMessages(ctx, messages, sessionID, reactive, conversation)
	if err != nil {
		run.fail(err)
		return nil, false, err
	}
	result.TokensBefore = before
	provider, model := s.projectionModel(ctx)
	result.TokensAfter = llm.ProjectRequestTokensForRow(s.modelRow(ctx), provider, model, s.estimator(ctx), llm.AgentSessionIDFromContext(ctx), replacement, tools)
	run.finish(result)
	// The checkpoint excludes initial instructions. Reinject current initial
	// context for the request that immediately follows a mid-turn compaction.
	return injectInitialContext(messages, replacement), true, nil
}

func (s Service) compactLiveMessages(ctx context.Context, messages []llm.Message, sessionID string, reactive bool, conversation ConversationSummarizer) ([]llm.Message, Result, error) {
	// The newest row this compaction covers, read before the summary request:
	// a context reset that lands while the model is summarizing is only
	// visible against the row the compaction started from.
	coveredRowID, err := s.Sessions.LastTranscriptRowID(ctx, normalizedSessionID(sessionID))
	if err != nil {
		return nil, Result{}, err
	}
	if s.PreCompact != nil {
		if err := s.PreCompact(ctx, sessionID, "auto"); err != nil {
			return nil, Result{}, err
		}
	}
	reason := ""
	if reactive {
		reason = "provider reported that the context window was exceeded"
		// The request the agent was about to make is the one the provider
		// just refused as too large; it cannot carry the summary either.
		conversation = nil
	}
	replacement, result, err := s.compactMessages(ctx, messages, nil, sessionID, "auto", reason, nil, conversation, false, s.currentSummaryModel(ctx))
	if err != nil {
		return nil, Result{}, err
	}
	result.Reactive = reactive
	if result, err = s.persistCheckpoint(ctx, sessionID, replacement, result, coveredRowID); err != nil {
		return nil, Result{}, err
	}
	s.runPostCompact(ctx, sessionID, "auto")
	return replacement, result, nil
}

// summaryRequestModel names the provider/model/row a compaction's summary
// request is actually sent to, which is what its input budget must be sized
// for. The conversation's own model carries its configured row; a downshift's
// previous model is known by its provider/model pair alone — the message row
// records no configured-row id for it — so its row is "".
type summaryRequestModel struct {
	provider string
	model    string
	row      string
}

// currentSummaryModel names the model the conversation's own requests go to.
func (s Service) currentSummaryModel(ctx context.Context) summaryRequestModel {
	provider, model := s.projectionModel(ctx)
	return summaryRequestModel{provider: provider, model: model, row: s.modelRow(ctx)}
}

// previousSummaryModel names the model a history was written for, which
// summarizes it when the conversation has since moved to another one.
func (s Service) previousSummaryModel(model string) summaryRequestModel {
	provider := ""
	if s.ModelProvider != nil {
		provider = s.ModelProvider(model)
	}
	return summaryRequestModel{provider: provider, model: model}
}

// compactMessages replaces a history with one checkpoint. local forces the
// portable path: a provider switch must not carry the previous provider's
// opaque item into its new checkpoint. target is the model the summary request
// goes to — client itself, which is not always the conversation's own model.
func (s Service) compactMessages(ctx context.Context, messages []llm.Message, tools []*llm.Tool, sessionID, trigger, reason string, client llm.LLM, conversation ConversationSummarizer, local bool, target summaryRequestModel) ([]llm.Message, Result, error) {
	if client == nil && s.CompactLLM != nil {
		client = s.CompactLLM(ctx)
	}
	if client == nil {
		return nil, Result{}, errors.New("compact: current model unavailable")
	}
	// One estimator for every size this compaction states or budgets with:
	// the card's numbers, the summary request's fit and its trimming.
	provider, model := s.projectionModel(ctx)
	est := s.estimator(ctx)
	before := llm.EstimateMessagesWith(est, messages)
	var replacement []llm.Message
	var summary, strategy, source string
	// A client that can compact natively does so: provider-native compaction is
	// on wherever the client supports it, and nowhere else.
	if remote, ok := client.(llm.ContextCompactor); ok && !local {
		// Provider-native compaction streams nothing: the whole call is
		// the model reading the history, and it ends with the reply.
		stopReading := startReadingProgress(ctx, before)
		out, err := remote.Compact(s.withRequestOutputRoom(ctx, target, messages, tools), messages, tools)
		stopReading()
		if err == nil && (out == nil || len(out.Messages) == 0) {
			err = errors.New("compact: provider returned empty replacement history")
		}
		var remoteReplacement []llm.Message
		if err == nil {
			// The emptiness check above runs on the raw reply, but what gets
			// checkpointed is the reply minus initial context. A reply made up
			// entirely of system messages survives that check and then strips to
			// nothing, which would persist a checkpoint the model-context readers
			// reject — leaving the session to re-summarize its whole history on
			// every later round. Treat it as a remote failure so the local
			// summarizer still produces a usable checkpoint.
			remoteReplacement = stripInitialContext(out.Messages)
			if len(remoteReplacement) == 0 {
				err = errors.New("compact: provider returned no replacement history beyond initial context")
			}
		}
		if err != nil {
			if fallback, fallbackSummary, fallbackErr := s.localFallbackAfterRemoteFailure(ctx, client, messages, conversation, err, est, target); fallbackErr == nil {
				replacement, summary = fallback, fallbackSummary
				strategy, source = strategyLocal, "model_summary"
			} else {
				return nil, Result{}, fallbackErr
			}
		} else {
			// Provider-native compaction streams nothing to measure; its
			// summarizing phase completes when the reply lands.
			replacement = remoteReplacement
			strategy, source = strategyRemote, "remote_compaction"
			reportCompactProgress(ctx, summaryEndPercent, event.CompactPhaseSummarizing)
		}
	} else {
		var err error
		replacement, summary, err = s.localCompact(ctx, client, messages, conversation, est, target)
		if err != nil {
			return nil, Result{}, err
		}
		strategy, source = strategyLocal, "model_summary"
	}
	// Provider-native compaction may already have kept the instructions; the
	// check is cheap and a duplicate would double the skill's token cost. The
	// local path never keeps them (its replacement is user turns and a
	// summary), so a summary that merely quotes the marker must not suppress
	// the preservation.
	preserved := []llm.Message(nil)
	if strategy != strategyRemote || !containsSkillBlock(replacement) {
		preserved = preservedSkillInstructions(messages, localUserHistoryTokenBudget, est)
		replacement = append(replacement, preserved...)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "model_context_window_pressure"
	}
	if trigger == "manual" {
		reason = "user_requested"
	}
	result := Result{
		SessionID:     normalizedSessionID(sessionID),
		Trigger:       trigger,
		Strategy:      strategy,
		Reason:        reason,
		SummarySource: source,
		Summary:       summary,
		ReplacedTurns: max(0, len(stripInitialContext(messages))-(len(replacement)-len(preserved))),
		TokensBefore:  before,
		// After is what the NEXT request will project to, not the bare text of
		// the replacement: the same basis Before is stated in, so the card's
		// two numbers can be read against each other. No tool schemas here —
		// the summary path does not carry them, which understates the next
		// request by that block (~2% of a window) and never overstates it.
		TokensAfter: llm.ProjectForRow(s.modelRow(ctx), provider, model, est.Name(), llm.AgentSessionIDFromContext(ctx), llm.EstimateMessagesWith(est, replacement)),
	}
	return replacement, result, nil
}

// summaryReplyInstruction closes every summary instruction. The conversation's
// own request carries its tools, and a summary is an answer, not a step.
const summaryReplyInstruction = "Reply with the summary itself as plain text. Do not call any tools."

type executeOnlyLLM struct{ inner llm.LLM }

func (w executeOnlyLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w.inner == nil {
		return nil, errors.New("compact: current model unavailable")
	}
	return w.inner.Execute(ctx, messages, tools)
}

func (s Service) localFallbackAfterRemoteFailure(ctx context.Context, client llm.LLM, messages []llm.Message, conversation ConversationSummarizer, remoteErr error, est llm.Estimator, target summaryRequestModel) ([]llm.Message, string, error) {
	if remoteErr == nil {
		return nil, "", errors.New("compact: remote compaction failed")
	}
	if errors.Is(remoteErr, context.Canceled) || errors.Is(remoteErr, context.DeadlineExceeded) {
		return nil, "", remoteErr
	}
	if !shouldRetryWithCurrentModel(remoteErr) {
		return nil, "", remoteErr
	}
	fallback, summary, localErr := s.localCompact(ctx, executeOnlyLLM{inner: client}, messages, conversation, est, target)
	if localErr == nil {
		return fallback, summary, nil
	}
	return nil, "", fmt.Errorf("compact: remote compaction failed: %v; local summary fallback failed: %w", remoteErr, localErr)
}

// localCompact summarizes messages with the given model.
//
// The history reaching this function is by definition too large for the model,
// so it is trimmed to a budget derived from the learned window before the first
// call rather than after a failed one. Each retry halves the budget, so the
// number of provider round-trips is logarithmic in the history size instead of
// linear in the message count.
//
// When the conversation's own request can carry the summary, it is asked for
// that way first: the history then fits, and the request reuses the
// conversation's cached prefix. The trimmed, stand-alone request below is for
// a history that does not fit, and for a model that answered the
// conversation's request with a tool call instead of the summary.
//
// est sizes the history against the budget — the session model's estimator,
// so "it fits" is judged in the unit the model's own tokenizer counts. target
// is the model the request goes to, which sizes that budget.
func (s Service) localCompact(ctx context.Context, model llm.LLM, messages []llm.Message, conversation ConversationSummarizer, est llm.Estimator, target summaryRequestModel) ([]llm.Message, string, error) {
	prompt := strings.TrimSpace(s.Prompt)
	if prompt == "" {
		prompt = DefaultPrompt
	}
	promptMsg := llm.UserMessage(llm.Text(prompt + "\n\n" + summaryReplyInstruction))
	// budget <= 0 means the window is unknown, in which case the full history is
	// tried first and only shrunk in response to an actual rejection.
	budget := s.summaryInputBudget(ctx, messages, target.provider, target.model, target.row)
	var lastErr error
	attempted := false
	// One observed context for every attempt, so a retry's output continues
	// the progress instead of restarting it.
	size := llm.EstimateMessagesWith(est, messages)
	summaryCtx, stopReading := withSummaryProgress(ctx, size)
	defer stopReading()
	if conversation != nil && (budget <= 0 || size <= budget) {
		res, err := conversation(s.withRequestOutputRoom(summaryCtx, target, append(append([]llm.Message(nil), messages...), promptMsg), nil), promptMsg)
		switch {
		case err == nil && res != nil && res.Message != nil && strings.TrimSpace(res.Message.TextContent()) != "":
			summary := strings.TrimSpace(res.Message.TextContent())
			retained := retainedRealUserMessages(messages, localUserHistoryTokenBudget, est)
			return append(retained, localSummaryMessage(messages, retained, summary)), summary, nil
		case err == nil:
			// Answered with a tool call, or with nothing: ask on its own below.
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			return nil, "", err
		case isContextWindowError(err) || isRecoverableStructuralError(err):
			lastErr = err
		default:
			return nil, "", err
		}
	}
	for attempt := 0; attempt < localCompactMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		input := messages
		if budget > 0 {
			input = trimHistoryToFit(messages, budget, est)
		}
		if len(input) == 0 {
			// Nothing fits at this budget; keep halving rather than giving up, so
			// a single oversized message cannot strand the loop.
			budget /= 2
			if budget <= 0 {
				break
			}
			continue
		}
		attempted = true
		attemptCtx := s.withRequestOutputRoom(summaryCtx, target, append(append([]llm.Message(nil), input...), promptMsg), nil)
		res, err := model.Execute(attemptCtx, append(input, promptMsg), nil)
		if err == nil {
			if res == nil || res.Message == nil || strings.TrimSpace(res.Message.TextContent()) == "" {
				return nil, "", errors.New("compact: model returned empty summary")
			}
			summary := strings.TrimSpace(res.Message.TextContent())
			retained := retainedRealUserMessages(messages, localUserHistoryTokenBudget, est)
			retained = append(retained, localSummaryMessage(messages, retained, summary))
			return retained, summary, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", err
		}
		lastErr = err
		if !isContextWindowError(err) && !isRecoverableStructuralError(err) {
			return nil, "", err
		}
		if budget <= 0 {
			// First attempt used the full history because the window was unknown.
			// The rejection reveals its size, so start halving from there.
			budget = llm.EstimateMessagesWith(est, input)
		}
		budget /= 2
	}
	// Every summarization attempt was rejected for size or shape. Rather than
	// surface the provider error and end the turn, fall back to a summary built
	// without the model: the user's own recent turns. This keeps the session
	// alive and preserves verbatim what the user actually asked for.
	if attempted && lastErr != nil {
		if retained := retainedRealUserMessages(messages, localUserHistoryTokenBudget, est); len(retained) > 0 {
			summary := digestWithoutModel(messages)
			out := append(retained, localSummaryMessage(messages, retained, summary))
			return out, summary, nil
		}
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("compact: unable to fit history in context window: %w", lastErr)
	}
	return nil, "", errors.New("compact: unable to fit history in context window")
}

// estimator returns the estimator of the model the conversation being
// compacted runs on (PrimaryModel) — the one the compaction decisions count
// with — or the default estimator when no model is named. Every size a
// compaction budgets with or reports comes from it.
func (s Service) estimator(ctx context.Context) llm.Estimator {
	if s.PrimaryModel == nil {
		return llm.DefaultEstimator()
	}
	return llm.EstimatorFor(s.PrimaryModel(ctx))
}

// projectionModel names the provider/model this service's occupancy numbers
// are projected with — the session's own model, the one estimator counts with.
// Empty when no model is named; ProjectFor then states the local estimate
// unchanged.
func (s Service) projectionModel(ctx context.Context) (string, string) {
	if s.PrimaryModel == nil {
		return "", ""
	}
	return s.PrimaryModel(ctx)
}

// gaugeUsage is the occupancy a surface's gauge shows for this session: the
// count the pre-turn checkpoint decides on. A compaction card states the number
// the user was looking at, so it reads this instead of a local estimate that
// would disagree with the gauge it sits next to. 0 when the history cannot be
// read.
func (s Service) gaugeUsage(ctx context.Context, sessionID string) int {
	if s.Sessions == nil {
		return 0
	}
	turns, err := s.Sessions.ListRecentMessages(ctx, normalizedSessionID(sessionID), 5000)
	if err != nil {
		return 0
	}
	return state.TokenCountWithEstimationFor(turns, s.estimator(ctx))
}

// modelRow is the configured row the conversation runs on, "" when the service
// was built without a runner.
func (s Service) modelRow(ctx context.Context) string {
	if s.ModelRow == nil {
		return ""
	}
	return s.ModelRow(ctx)
}

// modelLimits is what the primary model may do: the row's own capabilities when
// ModelHit answers (the runner names the conversation's row), else the pair's.
// The two readers — the decision and the summary budget — go through here so
// they cannot read different rows (owner 2026-11-10).
func (s Service) modelLimits(ctx context.Context, provider, model string) (llm.Hit, bool) {
	if s.ModelHit != nil {
		if hit, ok := s.ModelHit(ctx); ok {
			return hit, true
		}
	}
	return llm.Lookup(provider, model)
}

// summaryModelLimits answers what the model a summary request goes to may do.
// The conversation's configured row describes the conversation's own model, so
// that model's limits come from it; a request to another model is answered by
// its provider/model pair alone, because nothing records a configured row for
// it.
func (s Service) summaryModelLimits(ctx context.Context, provider, model string) (llm.Hit, bool) {
	if s.PrimaryModel != nil {
		if currentProvider, currentModel := s.PrimaryModel(ctx); !strings.EqualFold(currentProvider, provider) || !strings.EqualFold(currentModel, model) {
			return llm.Lookup(provider, model)
		}
	}
	return s.modelLimits(ctx, provider, model)
}

// summaryInputBudget returns the token budget for a summarization request,
// reserving room for the summary output. It is sized for the provider/model/row
// the request is actually sent to — a downshift summarizes with the previous
// model, whose window is not the one the conversation now runs on. It prefers
// the learned window for that model over the catalog value, and falls back to a
// fraction of the history when no model is known.
func (s Service) summaryInputBudget(ctx context.Context, messages []llm.Message, provider, model, row string) int {
	limits, _ := s.summaryModelLimits(ctx, provider, model)
	window := llm.EffectiveWindowForRow(row, provider, model, limits.Limits().EffectiveInputLimit())
	if window <= 0 {
		// Unknown window. Returning 0 tells the caller to send the full history
		// first: guessing a budget here would trim a history that may well have
		// fit, losing context for no reason.
		return 0
	}
	reserve := limits.Limits().EffectiveOutputReserve()
	if reserve <= 0 || reserve > window/2 {
		reserve = window / 4
	}
	budget := int(float64(window-reserve) * summaryInputFraction)
	if budget <= 0 {
		return localUserHistoryTokenBudget
	}
	return budget
}

// withRequestOutputRoom bounds one summary request's output budget to the room
// left in the target model's effective window after its projected input, so a
// large configured output cap cannot push input + max_tokens past the context
// window. The window is resolved the one way the compaction threshold and the
// gauge resolve it (state.ResolveEffectiveWindow).
func (s Service) withRequestOutputRoom(ctx context.Context, target summaryRequestModel, messages []llm.Message, tools []*llm.Tool) context.Context {
	limits, _ := s.summaryModelLimits(ctx, target.provider, target.model)
	window := state.ResolveEffectiveWindow(target.row, target.provider, target.model, limits, s.ConfigContextTokens)
	if window <= 0 {
		return ctx
	}
	est := llm.EstimatorFor(target.provider, target.model)
	occupancy := llm.ProjectRequestTokensForRow(target.row, target.provider, target.model, est, llm.AgentSessionIDFromContext(ctx), messages, tools)
	room := llm.RequestOutputRoom(window, occupancy)
	if room <= 0 {
		return ctx
	}
	return llm.WithRequestMaxTokens(ctx, room)
}

// digestWithoutModel builds a minimal handoff note when no model call can be
// completed. It states the situation plainly instead of fabricating progress
// the summarizer never got to read.
func digestWithoutModel(messages []llm.Message) string {
	return "The previous context exceeded the model's window and could not be " +
		"summarized by the model. The recent user turns above are preserved " +
		"verbatim; earlier assistant reasoning and tool output were dropped. " +
		"Re-read any files or re-run any searches you need instead of relying " +
		"on earlier results."
}

// isRecoverableStructuralError reports whether a provider rejection is a
// history-shape complaint that a smaller, re-trimmed history can resolve.
// Without this, a 400 from an orphaned tool result or a non-user opening turn
// aborts compaction and the raw provider error reaches the user.
func isRecoverableStructuralError(err error) bool {
	if err == nil {
		return false
	}
	return llm.IsStructuralRequestError(err)
}

// persistCheckpoint commits one compaction's checkpoint. coveredRowID is the
// newest transcript row the compaction read before it summarized: a context
// reset at or after that row supersedes everything the checkpoint would
// summarize, so it is refused rather than committed.
func (s Service) persistCheckpoint(ctx context.Context, sessionID string, replacement []llm.Message, result Result, coveredRowID int64) (Result, error) {
	if s.Sessions == nil {
		return Result{}, errors.New("nil session store")
	}
	// A boundary pointer must never reference an unusable checkpoint. The
	// model-context readers reject a checkpoint whose ReplacementHistory is
	// empty and fall back to the full transcript, which is indistinguishable
	// from "never compacted": the session re-reads its whole history and the
	// auto-compact check fires again on every later round. Validate here, at the
	// single place every compaction strategy funnels through, and before any row
	// is written — so a failure leaves no partial state behind.
	projected := cloneCompactMessages(stripInitialContext(replacement))
	if len(projected) == 0 {
		return Result{}, errors.New("compact: refusing to persist a checkpoint with no replacement history")
	}
	sid := normalizedSessionID(sessionID)
	// The boundary this checkpoint is written against travels with it: the
	// store refuses the write when another compaction has moved the boundary
	// since it was read, so two concurrent compactions of one session cannot
	// both claim the same window. The loser's summary request is already spent
	// and is not retried — a retry would only race the winner again. The
	// newest row the checkpoint covers travels with it for the same reason:
	// inside that transaction the store refuses a checkpoint a context reset
	// has overtaken, instead of a boundary that sits after the reset cursor
	// and hands the model a summary of history the user just cleared.
	previousRowID, previous, err := s.Sessions.LatestCompactBoundary(ctx, sid)
	if err != nil {
		return Result{}, err
	}
	windowID := uuid.Must(uuid.NewV7()).String()
	windowNumber, firstWindowID, previousWindowID := uint64(1), "", ""
	if previous.WindowNumber > 0 {
		windowNumber = previous.WindowNumber + 1
		firstWindowID = previous.FirstWindowID
		if firstWindowID == "" {
			firstWindowID = previous.WindowID
		}
		previousWindowID = previous.WindowID
	} else {
		initialWindowID, initialErr := s.Sessions.EnsureInitialWindowID(ctx, sid, uuid.Must(uuid.NewV7()).String())
		if initialErr != nil {
			return Result{}, initialErr
		}
		firstWindowID = initialWindowID
		previousWindowID = initialWindowID
	}
	text := strings.TrimSpace(result.Summary)
	// Saving is the checkpoint write itself, so the phase is reported after
	// the reads that precede it, right before the boundary transaction.
	reportCompactProgress(ctx, savingPercent, event.CompactPhaseSaving)
	if err := s.Sessions.AppendCompactCheckpoint(ctx, sid, text, state.CompactBoundaryPart{
		Trigger:            result.Trigger,
		Strategy:           result.Strategy,
		SummarySource:      result.SummarySource,
		ReplacementHistory: projected,
		WindowNumber:       windowNumber,
		FirstWindowID:      firstWindowID,
		PreviousWindowID:   previousWindowID,
		WindowID:           windowID,
	}, previousRowID, coveredRowID); err != nil {
		return Result{}, err
	}
	result.BoundaryID = windowID
	result.WindowNumber = int(windowNumber)
	return result, nil
}

// retainedRealUserMessages keeps the newest real user turns verbatim (parts
// included, so a retained turn's images and their source notes survive),
// oldest first, within budget as e counts them; the turn that crosses the
// budget is kept as truncated text (which still carries its source-note lines).
func retainedRealUserMessages(messages []llm.Message, budget int, e llm.Estimator) []llm.Message {
	selected := make([]llm.Message, 0, 8)
	remaining := budget
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role != llm.RoleUser || msg.IsMeta || strings.HasPrefix(strings.TrimSpace(msg.TextContent()), SummaryPrefix+"\n") {
			continue
		}
		if remaining <= 0 {
			break
		}
		cost := llm.EstimateMessageWith(e, msg)
		if cost > remaining {
			text := msg.TextContent()
			selected = append(selected, llm.UserMessage(llm.Text(truncateTextToTokenBudget(text, remaining))))
			break
		}
		remaining -= cost
		selected = append(selected, cloneMessage(msg))
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return selected
}

// localSummaryMessage wraps one handoff summary and deterministically appends
// the source notes of user images from turns the compaction replaced, so a
// screenshot path survives even when the summarizer's prose leaves it out. It
// stays inside the summary message (not result.Summary, which the UI card draws)
// and summary messages are skipped on the next compaction, so it never stacks.
func localSummaryMessage(messages, retained []llm.Message, summary string) llm.Message {
	kept := make(map[string]bool)
	for _, note := range imageSourceNotes(retained) {
		kept[note] = true
	}
	seen := make(map[string]bool)
	var notes []string
	for _, note := range imageSourceNotes(messages) {
		if kept[note] || seen[note] {
			continue
		}
		seen[note] = true
		notes = append(notes, note)
	}
	const maxImageSourceNotes = 50
	if len(notes) > maxImageSourceNotes {
		notes = notes[len(notes)-maxImageSourceNotes:]
	}
	text := SummaryPrefix + "\n" + summary
	if len(notes) > 0 {
		text += "\n\nUser images saved on disk from earlier turns (open these exact paths to view them again; never look under ~/.forebrain/attachments unless listed here):\n" + strings.Join(notes, "\n")
	}
	return llm.UserMessage(llm.Text(text))
}

// imageSourceNotes lists the [Image: source: ...] lines a user message's parts
// name: the note parts themselves, plus one for an image part carrying a
// SourcePath whose note is not beside it in parts.
func imageSourceNotes(messages []llm.Message) []string {
	var notes []string
	for _, msg := range messages {
		if msg.Role != llm.RoleUser || msg.IsMeta || strings.HasPrefix(strings.TrimSpace(msg.TextContent()), SummaryPrefix+"\n") {
			continue
		}
		for i, part := range msg.Parts {
			if llm.IsImageSourceNote(part) {
				notes = append(notes, part.Text)
				continue
			}
			if part.Type != llm.ContentTypeImageBase64 && part.Type != llm.ContentTypeImageURL {
				continue
			}
			if src := strings.TrimSpace(part.SourcePath); src != "" && (i+1 >= len(msg.Parts) || !llm.IsImageSourceNote(msg.Parts[i+1])) {
				notes = append(notes, llm.ImageSourceNote(src))
			}
		}
	}
	return notes
}

// preservedSkillLead is the opening line of the message this file appends; the
// constant is pkg/llm's because the memory transcript keys on it too.
const preservedSkillLead = llm.PreservedSkillLead

// preservedSkillInstructions returns one meta message carrying the skill
// blocks this history activated, or nil when it activated none.
//
// A compaction replaces the history with a summary, and skill instructions are
// durable behavioral guidance rather than conversation: losing them mid-run
// degrades the work with no visible error (agentskills.io client guide,
// "Manage skill context over time"). They are re-attached verbatim, deduped by
// skill name (the newest copy of a skill wins), bounded by budget, and marked
// meta so no later pass mistakes them for something the user typed.
//
// A source is recognized by what produced it, never by what it looks like:
// only the skill tool's own result carries an activation, only this file's own
// earlier message carries earlier activations, and only the runner's own meta
// message (llm.ExplicitSkillActivationLead) carries a skill the person
// selected by name — a turn opened with /<skill> … or a steer carrying one,
// whose instructions the live list holds as a message (the steer's copy is
// also a stored row; a turn-opening one is rebuilt per request). Any
// other tool can return text that opens with <skill> — a file the model read,
// an MCP response — and that is content, not an instruction the conversation
// adopted; nor does a message the person typed count, meta or not being the
// difference the lead alone cannot make.
func preservedSkillInstructions(messages []llm.Message, budget int, e llm.Estimator) []llm.Message {
	calls := make(map[string]string)
	for _, msg := range messages {
		for _, call := range msg.ToolCalls {
			calls[call.ID] = call.Function.Name
		}
	}
	seen := make(map[string]bool)
	kept := make([]string, 0, 4)
	remaining := budget
	keep := func(block string) bool {
		name := preservedSkillName(block)
		if name != "" && !seen[name] {
			cost := llm.EstimateTextWith(e, block)
			if cost > remaining {
				return false // ends the pass: never a partial or older copy
			}
			remaining -= cost
			seen[name] = true
			kept = append(kept, block)
		}
		return true
	}
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		text := strings.TrimSpace(msg.TextContent())
		switch {
		case msg.Role == llm.RoleTool:
			if calls[msg.ToolCallID] != skillToolName || !strings.HasPrefix(text, "<skill>") {
				continue
			}
			// The skill tool returns exactly one rendered block, opening tag to
			// closing tag: the whole result is the block, whatever the body says.
			if !keep(text) {
				return preservedSkillMessage(kept)
			}
		case msg.Role == llm.RoleUser && msg.IsMeta && strings.HasPrefix(text, preservedSkillLead):
			// This file's own earlier output: the blocks after the lead line,
			// each opening with the invariant marker. Read last-to-first so the
			// final reversal leaves them oldest-first.
			parts := strings.Split(strings.TrimPrefix(text, preservedSkillLead), "\n"+preservedSkillOpen)
			for j := len(parts) - 1; j >= 0; j-- {
				if strings.TrimSpace(parts[j]) == "" {
					continue
				}
				if !keep(preservedSkillOpen + parts[j]) {
					return preservedSkillMessage(kept)
				}
			}
		case msg.Role == llm.RoleUser && msg.IsMeta && strings.HasPrefix(text, llm.ExplicitSkillActivationLead):
			// The runner's message for a skill the person selected by name: a
			// lead paragraph, a blank line, then the one rendered block — the
			// same block the skill tool returns (a pinned test keeps the two
			// byte-identical), so the same name dedupe applies across sources.
			_, block, found := strings.Cut(text, "\n\n")
			if !found {
				continue
			}
			if !keep(strings.TrimSpace(block)) {
				return preservedSkillMessage(kept)
			}
		}
	}
	return preservedSkillMessage(kept)
}

// skillToolName is the tool whose result is a rendered skill block.
const skillToolName = "skill"

// preservedSkillOpen is the invariant two-line opening of every rendered block
// (pkg/skill/activation.go) and the join between the blocks of a preserved
// message.
const preservedSkillOpen = "<skill>\n<name>"

// preservedSkillName reads the name off a block's second line, or "" when the
// text does not open like a block or names nothing.
func preservedSkillName(block string) string {
	rest := strings.TrimPrefix(block, preservedSkillOpen)
	if len(rest) == len(block) {
		return ""
	}
	end := strings.Index(rest, "</name>")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

// preservedSkillMessage renders the kept blocks oldest-first as the meta
// message a compaction appends, or nil when nothing was kept.
func preservedSkillMessage(blocks []string) []llm.Message {
	if len(blocks) == 0 {
		return nil
	}
	for i, j := 0, len(blocks)-1; i < j; i, j = i+1, j-1 {
		blocks[i], blocks[j] = blocks[j], blocks[i]
	}
	msg := llm.UserMessage(llm.Text(preservedSkillLead + "\n" + strings.Join(blocks, "\n")))
	msg.IsMeta = true
	return []llm.Message{msg}
}

// containsSkillBlock reports whether any message already carries a rendered
// skill block. The two-line marker is the invariant opening of every block
// (pkg/skill/activation.go), so prose that merely mentions <skill> does not
// count.
func containsSkillBlock(messages []llm.Message) bool {
	for _, msg := range messages {
		if strings.Contains(msg.TextContent(), "<skill>\n<name>") {
			return true
		}
	}
	return false
}

func injectInitialContext(original, replacement []llm.Message) []llm.Message {
	initial := make([]llm.Message, 0, 2)
	for _, msg := range original {
		if msg.Role != llm.RoleSystem {
			break
		}
		initial = append(initial, cloneMessage(msg))
	}
	if len(initial) == 0 {
		return cloneCompactMessages(replacement)
	}
	lastUser := -1
	for i := len(replacement) - 1; i >= 0; i-- {
		if replacement[i].AgentMessage != nil && !agentMessageIsCompletion(replacement[i].AgentMessage) {
			lastUser = i
			break
		}
		if replacement[i].Role == llm.RoleUser && !replacement[i].IsMeta {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return append(initial, cloneCompactMessages(replacement)...)
	}
	out := make([]llm.Message, 0, len(initial)+len(replacement))
	out = append(out, cloneCompactMessages(replacement[:lastUser])...)
	out = append(out, initial...)
	out = append(out, cloneCompactMessages(replacement[lastUser:])...)
	return out
}

func agentMessageIsCompletion(message *llm.AgentMessageState) bool {
	return message != nil && len(message.Content) > 0 && message.Content[0].Type == "input_text" && strings.HasPrefix(message.Content[0].Text, "Message Type: FINAL_ANSWER\n")
}

func stripInitialContext(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == llm.RoleSystem {
			continue
		}
		out = append(out, cloneMessage(msg))
	}
	return out
}

func cloneCompactMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	for i := range messages {
		out[i] = cloneMessage(messages[i])
	}
	return out
}

func cloneMessage(msg llm.Message) llm.Message {
	msg.Parts = append([]llm.ContentPart(nil), msg.Parts...)
	msg.ToolCalls = append([]llm.ToolCall(nil), msg.ToolCalls...)
	if msg.Compaction != nil {
		state := *msg.Compaction
		msg.Compaction = &state
	}
	if msg.AgentMessage != nil {
		state := *msg.AgentMessage
		state.Content = append([]llm.AgentMessageContent(nil), msg.AgentMessage.Content...)
		msg.AgentMessage = &state
	}
	return msg
}

func truncateTextToTokenBudget(text string, budget int) string {
	maxBytes := max(0, budget*4)
	if maxBytes > 0 && len(text) <= maxBytes {
		return text
	}
	leftEnd := utf8PrefixBytes(text, maxBytes/2)
	rightStart := utf8SuffixStart(text, maxBytes-maxBytes/2)
	if rightStart < leftEnd {
		rightStart = leftEnd
	}
	removedTokens := max(0, (len(text)-maxBytes+3)/4)
	return text[:leftEnd] + fmt.Sprintf("…%d tokens truncated…", removedTokens) + text[rightStart:]
}

func utf8PrefixBytes(text string, budget int) int {
	if budget <= 0 {
		return 0
	}
	if len(text) <= budget {
		return len(text)
	}
	end := 0
	for i := range text {
		if i > budget {
			break
		}
		end = i
	}
	return end
}

func utf8SuffixStart(text string, budget int) int {
	if budget <= 0 {
		return len(text)
	}
	target := len(text) - budget
	if target <= 0 {
		return 0
	}
	for i := range text {
		if i >= target {
			return i
		}
	}
	return len(text)
}

func lastAssistantModel(turns []state.Message) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(turns[i].Role), string(llm.RoleAssistant)) {
			if model := strings.TrimSpace(turns[i].Model); model != "" {
				return model
			}
		}
	}
	return ""
}

func shouldRetryWithCurrentModel(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"invalid request", "unexpected status", "response ended with status", "context_length_exceeded", "context window",
		"expected exactly one compaction", "missing encrypted_content", "empty replacement history",
		"usage limit", "rate limit", "overloaded", "internal server", "retry limit",
		"status 400", "status 429", "status 500", "status 502", "status 503", "status 529",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func isContextWindowError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "context_length_exceeded") || strings.Contains(s, "context window") || strings.Contains(s, "prompt is too long") || strings.Contains(s, "maximum context")
}

func normalizedSessionID(s string) string {
	if strings.TrimSpace(s) == "" {
		return "default"
	}
	return strings.TrimSpace(s)
}
func normalizedTrigger(s string) string {
	if strings.TrimSpace(s) == "" {
		return "manual"
	}
	return strings.TrimSpace(s)
}
