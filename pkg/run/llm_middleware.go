// LLM middleware chain: retry, fallback, recovery, guardrails, and usage.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const (
	baseRetryDelay          = 500 * time.Millisecond
	persistentMaxRetryDelay = 5 * time.Minute
	foreground529RetryCap   = 2
)

var foregroundRetrySources = map[string]struct{}{
	"repl_main_thread":                         {},
	"repl_main_thread:outputStyle:custom":      {},
	"repl_main_thread:outputStyle:Explanatory": {},
	"repl_main_thread:outputStyle:Learning":    {},
	"sdk":                                      {},
	"agent:custom":                             {},
	"agent:default":                            {},
	"agent:builtin":                            {},
	"hook_agent":                               {},
	"hook_prompt":                              {},
	"verification_agent":                       {},
	"side_question":                            {},
	"auto_mode":                                {},
}

type querySourceKey struct{}

func WithQuerySource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, querySourceKey{}, strings.TrimSpace(source))
}

func QuerySourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(querySourceKey{}).(string)
	return strings.TrimSpace(v)
}

func ShouldRetryStatus529(querySource string) bool {
	querySource = strings.TrimSpace(querySource)
	if querySource == "" {
		return true
	}
	if strings.HasPrefix(querySource, "agent:builtin:") {
		return true
	}
	_, ok := foregroundRetrySources[querySource]
	return ok
}

func RetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := baseRetryDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= persistentMaxRetryDelay {
			return persistentMaxRetryDelay
		}
	}
	return delay
}

func Foreground529RetryCap() int {
	return foreground529RetryCap
}

func isStatus529(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "529") || strings.Contains(msg, "overloaded")
}

func NewLLMForAgentConfig(cfg *AgentConfigYAML) (llm.LLM, error) {
	if cfg == nil {
		return nil, fmt.Errorf("nil agent config")
	}
	if len(cfg.LLMChain) == 0 {
		// The same fact as an unresolvable selection: this agent has no model
		// to run a turn on.
		return nil, errModelNotConfigured
	}
	return NewLLMFromYAML(cfg.LLMChain[0])
}

// llm.NewRetry counts the first call as an attempt; 4 attempts gives
// the requested initial call plus 3 blank-output retries.
const blankOutputRetryAttempts = 4

type recoverableLLM struct {
	inner       llm.LLM
	snapshot    func(context.Context) (json.RawMessage, bool)
	compactDeps *CompactChainDeps
	runGuard    *compactRunGuard
}

// compactRunGuard caches the latest checkpoint and prefix token baseline for
// one model history. The orchestration loop adopts each replacement through the
// compaction sink. Later calls still check the growing history and may compact
// again when the next threshold is reached.
//
// One entry per history: a Runner's single recoverableLLM serves many histories
// at once, and a run identity is not one of them, so keying by run id alone let
// one history's checkpoint be spliced into another's request. The map is
// bounded; when it is full the oldest entry is dropped, which costs that
// history only its cached base until its next compaction.
type compactRunGuard struct {
	mu      sync.Mutex
	entries map[string]compactRunGuardEntry
	order   []string
}

type compactRunGuardEntry struct {
	compactedBase []llm.Message
	baseLen       int
}

// compactRunGuardCap bounds the number of histories one Runner's guard
// remembers. A Runner serves its primary conversation plus the subagents
// running on it; the cap is far above that, and a dropped entry is harmless.
const compactRunGuardCap = 64

func newCompactRunGuard() *compactRunGuard {
	return &compactRunGuard{entries: make(map[string]compactRunGuardEntry)}
}

// historyKey names the model history a call is carrying: the run it belongs to
// and the conversation whose history it is. A run identity alone does not name
// one history — one Runner serves the primary chain, the fork chains and every
// typed child with a single recoverableLLM (see Runner.Load), and a child
// dispatched without a run row of its own borrows the dispatching run's id — so
// the guard's key carries the same conversation identity compaction itself is
// scoped to. Empty when the call names no run: such a call caches nothing, as
// before.
func historyKey(ctx context.Context) string {
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	if runID == "" {
		return ""
	}
	return runID + "\x00" + strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
}

// get returns the cached compacted base for the given history, along with the
// original message-count at compaction time. Returns ok=false when no
// compaction has been cached for this history (or when the key is empty).
func (g *compactRunGuard) get(key string) (base []llm.Message, baseLen int, ok bool) {
	if g == nil || key == "" {
		return nil, 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.entries[key]
	if !ok || len(entry.compactedBase) == 0 {
		return nil, 0, false
	}
	return entry.compactedBase, entry.baseLen, true
}

// forget drops the cached base for a history whose next request no longer
// starts with it: nobody adopted the replacement, so splicing it in would
// repeat the checkpoint's head inside the request.
func (g *compactRunGuard) forget(key string) {
	if g == nil || key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.entries[key]; !ok {
		return
	}
	delete(g.entries, key)
	for i, k := range g.order {
		if k == key {
			g.order = append(g.order[:i], g.order[i+1:]...)
			break
		}
	}
}

// guardBaseIsAdopted reports whether a request starts with exactly the base the
// guard cached for it, message for message.
func guardBaseIsAdopted(base, messages []llm.Message, baseLen int) bool {
	if baseLen > len(messages) {
		return false
	}
	for i := 0; i < baseLen; i++ {
		if !sameHistoryMessage(base[i], messages[i]) {
			return false
		}
	}
	return true
}

// sameHistoryMessage is the strict identity two copies of one conversation
// message are recognised by: the run guard splicing a cached checkpoint into a
// request, and an approval-gate snapshot being replayed over the projection.
// It reads the same keys pkg/state's messagesAlign reconciles on — a tool row
// by the call it answers, an assistant row by the id of the call it made,
// everything else by its text — and deliberately leaves out the fuzzy
// containment that function allows a user row: here "the user typed it again"
// must not read as "this is the same message".
func sameHistoryMessage(cached, message llm.Message) bool {
	if cached.Compaction != nil || message.Compaction != nil {
		return cached.Compaction != nil && message.Compaction != nil &&
			strings.TrimSpace(cached.Compaction.ID) == strings.TrimSpace(message.Compaction.ID)
	}
	if strings.TrimSpace(cached.Role) != strings.TrimSpace(message.Role) {
		return false
	}
	switch strings.TrimSpace(cached.Role) {
	case llm.RoleTool:
		id := strings.TrimSpace(cached.ToolCallID)
		return id != "" && id == strings.TrimSpace(message.ToolCallID)
	case llm.RoleAssistant:
		if len(cached.ToolCalls) > 0 || len(message.ToolCalls) > 0 {
			if len(cached.ToolCalls) == 0 || len(message.ToolCalls) == 0 {
				return false
			}
			return strings.TrimSpace(cached.ToolCalls[0].ID) == strings.TrimSpace(message.ToolCalls[0].ID)
		}
	}
	text := strings.TrimSpace(llm.TextContent(cached.Parts...))
	return text != "" && text == strings.TrimSpace(llm.TextContent(message.Parts...))
}

// set caches the compacted base for the given history.
//
// baseLen is stored as the compacted length because the orchestration loop
// adopts the compacted history (see compactionAdoptionSink): the next call's
// message slice therefore starts with exactly this base, so combining
// base + messages[baseLen:] is an identity that appends only genuinely-new
// messages. Anchoring on the pre-compaction length instead would, on an
// unusually long turn, slice past newly produced messages and drop them.
func (g *compactRunGuard) set(key string, compacted []llm.Message) {
	if g == nil || key == "" || len(compacted) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.entries[key]; !exists {
		g.order = append(g.order, key)
		for len(g.order) > compactRunGuardCap {
			oldest := g.order[0]
			g.order = g.order[1:]
			delete(g.entries, oldest)
		}
	}
	g.entries[key] = compactRunGuardEntry{
		compactedBase: compacted,
		baseLen:       len(compacted),
	}
}

// withImageHeal attaches the one retry a refused image gets: when the
// provider rejects a request because of an image, the request is re-sent once
// with every image degraded to a line of text.
//
// Both chains need it. The main chain is obvious; the summary chain is the one
// that turns "a conversation with one unsendable image" into a dead end — a
// compaction whose request is refused has no second way to ask, so the history
// keeps growing until nothing fits and every later turn fails too.
//
// It is safe to attach to the summary chain because it changes nothing on the
// success path: the wrapper calls inner with exactly the messages and tools it
// was given, and only a rejected call is retried, with the degraded copy
// belonging to that call alone. The stored conversation keeps its images.
func withImageHeal(inner llm.LLM) llm.LLM {
	if inner == nil {
		return nil
	}
	return llm.Use(inner, llm.NewImageHeal())
}

// withMediaRefusalReport attaches the report a refused native media part gets:
// the kind the provider's answer names is told to whoever asked, and nothing
// else happens — the call still ends with the provider's error and is not
// retried.
//
// It goes on above withImageHeal, not below it, because an image refusal is the
// heal's to answer: by the time a failure reaches this wrapper the picture it
// was about has been replaced with text, so what is left to report is the PDF,
// clip or video travelling beside it.
func withMediaRefusalReport(inner llm.LLM) llm.LLM {
	if inner == nil {
		return nil
	}
	return llm.Use(inner, llm.NewMediaRefusalReporter())
}

func WrapRecoverableLLM(
	inner llm.LLM,
	snapshot func(context.Context) (json.RawMessage, bool),
	compactDeps *CompactChainDeps,
	networkRetryMax int,
	streamIdle time.Duration,
	withLedger ...*llmAttemptLedger,
) llm.LLM {
	if inner == nil {
		return nil
	}
	var ledger *llmAttemptLedger
	if len(withLedger) > 0 {
		ledger = withLedger[0]
	}
	// Below the blank-output retry and the orchestration wrapper (which is what
	// builds Result.Session): a provider that refuses an image gets one retry
	// with that image degraded to text, and the degraded request is this call
	// only — the transcript keeps its images. The native-media report sits just
	// above it: a refusal the heal did not answer is the kind's own.
	inner = withImageHeal(inner)
	inner = withMediaRefusalReport(inner)
	inner = wrapBlankOutputRetryLLM(inner, ledger)
	// The network retry goes on last, i.e. outermost: it is the boundary a
	// request first succeeds or dies on, and it owns the discard/retry
	// notification every surface renders.
	inner = wrapNetworkRetryLLM(inner, networkRetryMax, streamIdle, withLedger...)
	return recoverableLLM{
		inner:       inner,
		snapshot:    snapshot,
		compactDeps: compactDeps,
		runGuard:    newCompactRunGuard(),
	}
}

func wrapBlankOutputRetryLLM(inner llm.LLM, ledger *llmAttemptLedger) llm.LLM {
	retryMW, err := llm.NewRetry(
		blankOutputRetryAttempts,
		llm.WithShouldRetry(llm.APIErrorIsBlankModelOutput),
		llm.WithResendGuard(),
		llm.WithRetryNotify(func(ctx context.Context, tr llm.TransportRetry) {
			// Ledger only: blank-output resends stay invisible to the user
			// (plan 175's transparency contract); the row is where the
			// double-billed input of a discarded attempt becomes explainable.
			if ledger != nil {
				ledger.noteFailure(ctx, tr)
			}
			if !tr.Cleared {
				// Invisible means no retry line, not that the dead attempt's
				// thinking stays behind: reasoning blocks already finished —
				// and written to the transcript as they ended — are withdrawn
				// through the same Cleared + DropFinishedThinking notice the
				// transport retry's silent thinking-only resend uses. Cleared
				// keeps every surface's status line idle.
				if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnTransportRetry != nil {
					sink.OnTransportRetry(llm.TransportRetry{Cleared: true, DropFinishedThinking: true})
				}
			}
		}),
	)
	if err != nil {
		return inner
	}
	// The blank-result check sits directly under the resend, so a response
	// that settled empty after billing output is re-sent like the Responses
	// "completed without output" error always was (plans/273).
	return llm.Use(inner, retryMW, llm.NewBlankResultAsError())
}

// streamProgressIsNothing reports whether the request recorded for ctx had
// produced nothing when it failed: no record at all — a muted nested
// request — reads as nothing too.
func streamProgressIsNothing(ctx context.Context) bool {
	p := llm.StreamProgressFrom(ctx)
	return p == nil || p.Snapshot().Kind == llm.ProgressNothing
}

// wrapNetworkRetryLLM attaches the stream-failure retry loop. Each failure is
// decided from what the request had already produced: a stream cut before any
// answer text or tool call finished is re-sent as a stream (exponential back-off
// capped at 30m plus 0–25% upward jitter), a request the stream cannot serve is
// re-sent without streaming, a server error/overload/timeout mid-response is
// retried on the network budget while no tool call is ready (once a tool call
// is ready, or after other post-output failures, the response finishes from
// what completed), and a request-level rejection is returned to the layers
// above. Every retry is
// announced through the stream sink so each surface can drop the dead
// attempt's text and show the retry cards. It is applied last of the chain
// inside WrapRecoverableLLM, making it the outermost retry: transport is the
// first boundary a request succeeds or dies on, and the recovery layers above
// (compaction, blank-output, 529) re-enter the whole inner stack on their own
// retries, inheriting this protection.
//
// maxRetries is the retry cap (agents.defaults.network_retry_max, default
// 100; no upper bound). streamIdle is the stream-stall
// watchdog window (agents.defaults.stream_idle_timeout_seconds): when it is
// positive every Execute arms it, so a request that goes silent is aborted
// and reported as a dropped connection. 0 disables the watchdog. maxRetries
// 0 disables the retry loop but keeps the wrapper — the watchdog still fires,
// the stall simply surfaces as the call's error.
func wrapNetworkRetryLLM(inner llm.LLM, maxRetries int, streamIdle time.Duration, withLedger ...*llmAttemptLedger) llm.LLM {
	if inner == nil {
		return nil
	}
	var ledger *llmAttemptLedger
	if len(withLedger) > 0 {
		ledger = withLedger[0]
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	retryCore := inner
	if maxRetries > 0 {
		retryMW := llm.NewStreamRetry(
			maxRetries,
			llm.WithMaxBackoff(30*time.Minute),
			llm.WithUpwardJitter(),
			// A server that answered with Retry-After sets the wait itself;
			// no duration caps the wait or ends the retries — only the
			// retry-count budget does.
			llm.WithRetryAfter(llm.RetryAfterOf, 0),
			llm.WithRetryNotify(func(ctx context.Context, tr llm.TransportRetry) {
				// The attempt ledger reads the failure before anything else:
				// a muted stream suppresses the cards, not the record.
				if ledger != nil {
					ledger.noteFailure(ctx, tr)
				}
				if sink := llm.StreamSinkFrom(ctx); sink != nil && sink.OnTransportRetry != nil {
					sink.OnTransportRetry(tr)
				}
			}),
		)
		retryCore = llm.Use(inner, retryMW)
	}
	return networkRetryLLM{inner: retryCore, maxRetries: maxRetries, streamIdle: streamIdle, ledger: ledger}
}

// networkRetryLLM arms the stream-stall watchdog on every call and rewrites
// the retry loop's exhaustion into the sentence a user reads when the network
// never came back.
type networkRetryLLM struct {
	inner      llm.LLM
	maxRetries int
	streamIdle time.Duration
	// ledger, when set, records each physical attempt this boundary sees:
	// failures as the retry loop announces them, and the settling attempt on
	// return. Nil leaves the chain exactly as it was.
	ledger *llmAttemptLedger
}

func (n networkRetryLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if n.streamIdle > 0 {
		ctx = llm.WithStreamWatchdog(ctx, n.streamIdle)
	}
	ctx = n.ledger.arm(ctx)
	res, err := n.inner.Execute(ctx, messages, tools)
	n.ledger.settle(ctx, res, err)
	if err != nil && llm.IsPartialResponse(err) {
		// The stream-retry layer already decided how this response ends;
		// the orchestration above finishes it from what completed.
		return res, err
	}
	// Only a mounted retry loop can exhaust: with maxRetries 0 the inner
	// chain is the raw LLM, and an exhaustion error bubbling out of it is
	// another layer's business, not a network give-up. The loop's own
	// exhaustion is its direct return — an inner layer's (the blank-output
	// retry's) passing through unwrapped is not a network give-up either.
	if n.maxRetries > 0 {
		if exhausted, ok := err.(*llm.MaxAttemptsExceededError); ok {
			return nil, fmt.Errorf("network error, gave up after %s: %w", retriesPhrase(exhausted.Attempts-1), exhausted.Err)
		}
	}
	return res, err
}

// retriesPhrase counts the retries a give-up made, numbered as the retry lines
// number them — never the configured cap.
func retriesPhrase(n int) string {
	if n == 1 {
		return "1 retry"
	}
	return fmt.Sprintf("%d retries", n)
}

func (r recoverableLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	// Resolve the estimator once, for this call's own model, and thread it
	// through every occupancy number this call produces: the compaction
	// decision (compactIfNeeded -> shouldCompactMessages), the prefix baseline
	// cached in the run guard, and the estimate the observation is calibrated
	// against (observeSuccess/observeOverflow). The learned overhead is
	// server-real minus local-estimate, so all three must count in the same
	// unit or the overhead is added to a base it was never measured against.
	provider, model := r.compactDeps.activeModel(ctx)
	est := llm.EstimatorFor(provider, model)

	// Each LLM call is a pre-turn or mid-turn auto-compact checkpoint.
	messages, tail, compacted := r.applyRunScopedCompact(ctx, messages, tools, est)
	if compacted {
		// A mid-turn compaction just replaced the model context. Hand the
		// compacted history back to the enclosing orchestration loop so its live
		// session adopts it. Without this the
		// orchestration keeps growing an uncompacted slice that is persisted
		// verbatim, re-appending the pre-compaction history after the new
		// checkpoint boundary and re-inflating the next round's context.
		recordCompactionAdoption(ctx, messages)
	}

	sent := llm.EstimateRequestTokens(est, messages, tools)
	// Bound max_tokens to the room the request leaves inside the window; the
	// configured output cap may otherwise make the provider count input +
	// max_tokens over its context window even though the prompt alone fits.
	baseCtx := ctx
	ctx = r.withOutputRoom(baseCtx, messages, tools)
	res, err := r.inner.Execute(ctx, messages, tools)
	if err == nil {
		r.observeSuccess(ctx, res, est, sent)
		return res, nil
	}
	if errors.Is(err, context.Canceled) {
		return nil, err
	}
	if llm.IsPartialResponse(err) {
		// The stream-retry layer already decided how this response ends; the
		// compaction and 529 resends below must not re-ask the question.
		return nil, err
	}
	lastErr := err
	// resend is the list every later retry of this turn sends. A reactive
	// compaction replaces it: the checkpoint is committed and the loop has been
	// handed the replacement, so a 529 retry that re-sent `messages` would ask
	// the provider for the pre-compaction history again and leave the new
	// checkpoint behind.
	resend := messages

	if isContextWindowExceeded(lastErr) {
		// The provider just told us this prompt does not fit. That is the only
		// authoritative statement about the real window we ever get, so record it
		// before recovering: overflow errors carry no limit number, and the
		// catalog's window may be wrong in either direction.
		r.observeOverflow(baseCtx, lastErr, est, sent)
		// A provider overflow uses the same replacement-checkpoint operation as
		// proactive compaction. Never recover by silently dropping exchanges.
		if compacted, ok := r.forceCompact(baseCtx, messages, tail, tools, est); ok {
			recordCompactionAdoption(ctx, compacted)
			resend = compacted
			if !llm.ResendSafe(ctx) {
				// The failed request had produced something a resend would
				// duplicate; the caller finishes from it.
				return nil, lastErr
			}
			// The compacted request is a different, smaller request: its room
			// for output must be measured again rather than inheriting the
			// failed request's bound.
			ctx = r.withOutputRoom(baseCtx, compacted, tools)
			llm.ResetStreamProgress(ctx)
			if res2, err2 := r.inner.Execute(ctx, compacted, tools); err2 == nil {
				r.observeSuccess(ctx, res2, est, llm.EstimateRequestTokens(est, compacted, tools))
				return res2, nil
			} else {
				lastErr = err2
			}
		}
	}

	if llm.APIErrorIsBlankModelOutput(lastErr) {
		return nil, blankOutputError(lastErr)
	}
	// The 529 recovery re-asks a request that had produced nothing; one that
	// already showed output keeps what it showed (the stream-retry layer
	// decided), and the error goes up as it is.
	if isStatus529(lastErr) && streamProgressIsNothing(ctx) && ShouldRetryStatus529(QuerySourceFromContext(ctx)) {
		for attempt := 1; attempt <= Foreground529RetryCap(); attempt++ {
			timer := time.NewTimer(RetryDelay(attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			if !llm.ResendSafe(ctx) {
				return nil, lastErr
			}
			llm.ResetStreamProgress(ctx)
			if res2, err2 := r.inner.Execute(ctx, resend, tools); err2 == nil {
				return res2, nil
			} else {
				lastErr = err2
				if llm.APIErrorIsBlankModelOutput(lastErr) {
					return nil, blankOutputError(lastErr)
				}
			}
			if !isStatus529(lastErr) {
				break
			}
		}
	}
	return nil, lastErr
}

// blankOutputMessage is what a turn ends with when the model delivered nothing
// usable: after the blank-output resends ran out, and at the engine's own
// empty-answer check. One sentence for both, so the user meets one wording.
const blankOutputMessage = "model returned a blank output; this turn was stopped. Please retry or switch to another model."

func blankOutputError(err error) error {
	return llm.WithUsageError(
		errors.New(blankOutputMessage),
		llm.UsageFromError(err),
	)
}

// applyRunScopedCompact keeps the checkpoint this history's later calls start
// from as the base for the model context, then appends messages produced after
// that checkpoint. It reports whether a new compaction happened on this call so
// the caller can propagate the replacement history to the orchestration loop,
// and how many trailing messages are provisional (see provisionalTail): those
// stay out of the checkpoint and follow it verbatim. A negative tail means the
// provisional messages cannot be told apart, and the call must not be compacted
// at all.
func (r recoverableLLM) applyRunScopedCompact(ctx context.Context, messages []llm.Message, tools []*llm.Tool, est llm.Estimator) ([]llm.Message, int, bool) {
	key := historyKey(ctx)
	if key != "" && compactionAdoptionSinkFromContext(ctx) == nil {
		// A call that names a run but carries no adoption sink has nobody to
		// take the replacement a compaction produces. Compacting anyway commits
		// a boundary no session adopts: the conversation keeps the
		// pre-compaction history while every reader projects from the
		// checkpoint, and the two stop describing one conversation. Not
		// compacting is the only outcome that leaves them agreeing.
		slog.WarnContext(ctx, "compaction skipped: this call has no adopter for its replacement",
			"run_id", strings.TrimSpace(tool.RunIDFromContext(ctx)), "messages", len(messages))
		return messages, 0, false
	}
	tail, separable := provisionalTailLen(ctx, len(messages))
	if base, baseLen, ok := r.runGuard.get(key); ok {
		if guardBaseIsAdopted(base, messages, baseLen) {
			newMsgs := messages[baseLen:]
			if tail > len(newMsgs) {
				// A cached base reaching into the provisional messages is not the
				// history the orchestration loop described.
				separable = false
			}
			combined := make([]llm.Message, 0, len(base)+len(newMsgs))
			combined = append(combined, base...)
			combined = append(combined, newMsgs...)
			messages = combined
		} else {
			// Nobody adopted the replacement this entry caches, so this request
			// does not start with it: splicing would repeat the checkpoint's head
			// inside the request. Drop the entry and compact this call on its own
			// history.
			r.runGuard.forget(key)
		}
	}
	if !separable {
		// A checkpoint is durable, and a steer riding on this call is still the
		// user's to take back: once its tail cannot be told apart from settled
		// history, compacting would fold it in. This call goes out uncompacted —
		// its provisional messages settle with it, and the next call compacts as
		// usual. A negative tail also tells the overflow path not to compact
		// (see forceCompact): the same call must not fold the steer in through
		// the reactive route either.
		slog.WarnContext(ctx, "compaction skipped: provisional messages cannot be told apart",
			"run_id", strings.TrimSpace(tool.RunIDFromContext(ctx)), "messages", len(messages))
		return messages, -1, false
	}
	head, provisional := messages[:len(messages)-tail], messages[len(messages)-tail:]
	var snapshotRaw json.RawMessage
	if r.snapshot != nil {
		if raw, ok := r.snapshot(ctx); ok {
			snapshotRaw = raw
		}
	}
	compactCtx, release := compactionContext(ctx)
	head, compacted := compactIfNeeded(compactCtx, messages, head, snapshotRaw, r.compactDeps, tools)
	release()
	if !compacted {
		return messages, tail, false
	}
	r.runGuard.set(key, head)
	return joinProvisionalTail(head, provisional), tail, true
}

// observeSuccess records the provider's own prompt size for an accepted call.
// This is the ground truth the local estimator is calibrated against, and it
// proves a lower bound on the real window. estimated is est's size of the
// request, and the overhead is learned under est's name — the estimator the
// compaction decision projects with (shouldCompactMessages).
func (r recoverableLLM) observeSuccess(ctx context.Context, res *llm.Result, est llm.Estimator, estimated int) {
	if res == nil || res.Usage == nil {
		return
	}
	provider, model := r.compactDeps.activeModel(ctx)
	realInput := res.Usage.InputTokens + res.Usage.CacheReadInputTokens + res.Usage.CacheCreationInputTokens
	if res.BilledUsage != nil {
		// A length-continue made several requests and the usage it settled on
		// is the last one, which carries the answer the earlier rounds produced
		// on top of messages. estimated sized messages alone, so the gap between
		// the two is that answer, not the provider's framing — and the overhead
		// is a ratchet that would keep it for every later request of this model.
		// The settled size was still accepted, which is all the window needs.
		estimated = 0
	}
	llm.RecordSuccessForRow(r.compactDeps.activeModelRow(ctx), provider, model, est.Name(), llm.AgentSessionIDFromContext(ctx), realInput, estimated)
}

// observeOverflow records a rejected prompt size as an upper bound on the real
// window. Providers report overflow without a limit number, so the size Forebrain Harness
// sent is the only measurement available.
//
// The bound is stated in the unit occupancy is stated in (plan 452): the
// provider's own count when the error carried usage, else the size this request
// projects to. A bare local estimate is a different quantity and would cap the
// window below the size the same request is measured against.
func (r recoverableLLM) observeOverflow(ctx context.Context, err error, est llm.Estimator, estimated int) {
	provider, model := r.compactDeps.activeModel(ctx)
	row := r.compactDeps.activeModelRow(ctx)
	realInput := 0
	// The last attempt's input is the measurement: a retried request's error
	// carries the sum over dead attempts, which would inflate the bound.
	if usage := llm.LastAttemptUsageFromError(err); usage != nil {
		realInput = usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	}
	projected := llm.ProjectForRow(row, provider, model, est.Name(), llm.AgentSessionIDFromContext(ctx), estimated)
	llm.RecordOverflowForRow(row, provider, model, realInput, projected)
}

func (r recoverableLLM) forceCompact(ctx context.Context, messages []llm.Message, tail int, tools []*llm.Tool, est llm.Estimator) ([]llm.Message, bool) {
	if historyKey(ctx) != "" && compactionAdoptionSinkFromContext(ctx) == nil {
		// Same rule as applyRunScopedCompact: a reactive checkpoint with no
		// adopter commits a boundary nobody takes.
		slog.WarnContext(ctx, "reactive compaction skipped: this call has no adopter for its replacement",
			"run_id", strings.TrimSpace(tool.RunIDFromContext(ctx)), "messages", len(messages))
		return messages, false
	}
	if tail < 0 {
		return messages, false
	}
	head, provisional := messages[:len(messages)-tail], messages[len(messages)-tail:]
	provider, model := r.compactDeps.activeModel(ctx)
	// The rejected request is this one: its projected size — the provisional
	// tail included, the size the decision is made on — is what the compaction
	// card reports as the occupancy it fired at. The checkpoint still folds in
	// only the settled head.
	occupancy := requestOccupancy(ctx, r.compactDeps.activeModelRow(ctx), provider, model, tools, messages)
	compactCtx, release := compactionContext(ctx)
	compacted, ok := r.compactDeps.tryCompact(compactCtx, head, tools, true, occupancy)
	release()
	if !ok {
		return messages, false
	}
	r.runGuard.set(historyKey(ctx), compacted)
	return joinProvisionalTail(compacted, provisional), true
}

// guardrailRunDedup tracks which run IDs have already had their input rails
// evaluated, so the input guard fires once per foreground user turn rather than
// once per agent-loop iteration. Bounded to avoid unbounded growth.
type guardrailRunDedup struct {
	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
}

const guardrailRunDedupCap = 512

func newGuardrailRunDedup() *guardrailRunDedup {
	return &guardrailRunDedup{seen: make(map[string]struct{})}
}

// markChecked returns true the first time it sees a non-empty runID, false on
// repeats. An empty runID always returns true (cannot dedup; check every time).
func (d *guardrailRunDedup) markChecked(runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seen[runID]; ok {
		return false
	}
	d.seen[runID] = struct{}{}
	d.order = append(d.order, runID)
	if len(d.order) > guardrailRunDedupCap {
		old := d.order[0]
		d.order = d.order[1:]
		delete(d.seen, old)
	}
	return true
}

// wrapGuardrailsLLM composes the guardrails middleware around the shared agent
// LLM client:
//   - deterministic input rails (length / blocklist) run once
//     per foreground main-thread turn, on the turn-initiating call only.
//
// There is no output rail: answers are not scanned, and nothing holds an answer
// back to judge it whole.
//
// Gating applies to explicit foreground main-thread queries and skips empty or
// slash-command input.
// dedup makes the input rail fire once per turn instead of once per loop
// iteration. Returns inner unchanged when guardrails resolve to nil.
func wrapGuardrailsLLM(inner llm.LLM, cfg *appcfg.Root, dedup *guardrailRunDedup) llm.LLM {
	if inner == nil {
		return inner
	}
	r := safety.ResolveFromRoot(cfg)
	if r == nil {
		return inner
	}

	inputGuard := func(ctx context.Context, messages []llm.Message) error {
		if !explicitMainThreadQuerySource(QuerySourceFromContext(ctx)) {
			return nil
		}
		if dedup != nil && !dedup.markChecked(tool.RunIDFromContext(ctx)) {
			return nil
		}
		q := strings.TrimSpace(latestSentUserText(messages))
		if q == "" || strings.HasPrefix(q, "/") {
			return nil
		}
		if err := safety.RunInputRules(r, q); err != nil {
			return err
		}
		return nil
	}

	mw := safety.NewGuardrails(
		safety.WithMessageGuard("input-rail", inputGuard),
	)
	return llm.Use(inner, mw)
}

// latestSentUserText returns the most recent non-empty user message text that
// the person actually sent. The runtime's injected environment block rides as
// a user message too (IsMeta), and it arrives after the person's own message,
// so picking the last user row unchecked made the input rail scan that block
// instead of what was typed.
func latestSentUserText(messages []llm.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != llm.RoleUser || messages[i].IsMeta {
			continue
		}
		if text := strings.TrimSpace(messages[i].TextContent()); text != "" {
			return text
		}
	}
	return ""
}

type internalLLMUsageAccumulator = llm.UsageAccumulator

func WithInternalLLMUsageAccumulator(ctx context.Context, acc *internalLLMUsageAccumulator) context.Context {
	return llm.WithUsageAccumulator(ctx, acc)
}

func internalLLMUsageAccumulatorFrom(ctx context.Context) *internalLLMUsageAccumulator {
	return llm.UsageAccumulatorFrom(ctx)
}

type internalLLMUsageObserver struct {
	sink *llm.StreamSink
	mu   sync.Mutex
	seen bool
}

func newInternalLLMUsageObserver(sink *llm.StreamSink) *internalLLMUsageObserver {
	if sink == nil {
		return nil
	}
	return &internalLLMUsageObserver{sink: sink}
}

func (o *internalLLMUsageObserver) wrapContext(ctx context.Context) context.Context {
	if o == nil || o.sink == nil {
		return ctx
	}
	wrapped := *o.sink
	origOnUsage := wrapped.OnUsage
	wrapped.OnUsage = func(inputTokens int, outputTokens int) {
		if inputTokens > 0 || outputTokens > 0 {
			o.mu.Lock()
			o.seen = true
			o.mu.Unlock()
		}
		if origOnUsage != nil {
			origOnUsage(inputTokens, outputTokens)
		}
	}
	return llm.WithStreamSink(ctx, &wrapped)
}

func (o *internalLLMUsageObserver) reportFinalIfNeeded(usage *llm.Usage) {
	if o == nil || o.sink == nil || usage == nil {
		return
	}
	totalInput := usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	if totalInput <= 0 && usage.OutputTokens <= 0 {
		return
	}
	o.mu.Lock()
	seen := o.seen
	o.mu.Unlock()
	if seen {
		return
	}
	if o.sink.OnUsage != nil {
		o.sink.OnUsage(totalInput, usage.OutputTokens)
	}
	if o.sink.OnUsageSnapshot != nil {
		o.sink.OnUsageSnapshot(totalInput, usage.OutputTokens)
	}
}

func cloneUsage(usage *llm.Usage) *llm.Usage {
	if usage == nil {
		return nil
	}
	cp := *usage
	return &cp
}

func attachUsageToError(err error, usage *llm.Usage) error {
	if err == nil || usage == nil {
		return err
	}
	return llm.NewExecuteError(err, cloneUsage(usage))
}

type usageAccountingLLM struct {
	inner llm.LLM
}

func wrapUsageAccountingLLM(inner llm.LLM) llm.LLM {
	if inner == nil {
		return nil
	}
	accounting := &usageAccountingLLM{inner: inner}
	if _, ok := inner.(llm.ContextCompactor); ok {
		return &usageAccountingCompactor{usageAccountingLLM: accounting}
	}
	return accounting
}

func WrapUsageAccountingLLMForTest(inner llm.LLM) llm.LLM {
	return wrapUsageAccountingLLM(inner)
}

func (w *usageAccountingLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w == nil || w.inner == nil {
		return nil, nil
	}
	return w.executeWithAccounting(ctx, func(callCtx context.Context) (*llm.Result, error) {
		return w.inner.Execute(callCtx, messages, tools)
	})
}

func (w *usageAccountingLLM) ExecuteStructured(ctx context.Context, messages []llm.Message, spec llm.StructuredOutputSpec) (*llm.Result, error) {
	if w == nil || w.inner == nil {
		return nil, nil
	}
	structured, ok := w.inner.(llm.StructuredOutputLLM)
	if !ok {
		return nil, fmt.Errorf("provider does not support strict structured output")
	}
	return w.executeWithAccounting(ctx, func(callCtx context.Context) (*llm.Result, error) {
		return structured.ExecuteStructured(callCtx, messages, spec)
	})
}

func (w *usageAccountingLLM) executeWithAccounting(ctx context.Context, execute func(context.Context) (*llm.Result, error)) (*llm.Result, error) {
	// Usage is forwarded to the TUI live stream (StreamSink.OnUsage, which
	// drives the "Working" line and the cumulative composer footer) only when
	// this Execute runs inside a run's accounting scope - i.e. a
	// UsageAccumulator is present in ctx, so the same usage also reaches
	// res.Summary.Usage (the "Worked for" final). Calls that carry a TUI sink
	// but no accumulator (e.g. the goal-continuation evaluator running in the
	// supervisor runCtx) would otherwise leak into the live token stream
	// without ever reaching the authoritative final, making "Working" overshoot
	// "Worked for" and, after end-of-run reconciliation, collapsing the
	// cumulative footer onto the single-run final. Suppress OnUsage for those
	// so streamed and final stay in lockstep.
	hasAcc := internalLLMUsageAccumulatorFrom(ctx) != nil
	sink := llm.StreamSinkFrom(ctx)
	var observer *internalLLMUsageObserver
	switch {
	case hasAcc && sink != nil:
		observer = newInternalLLMUsageObserver(sink)
		if observer != nil {
			ctx = observer.wrapContext(ctx)
		}
	case !hasAcc && sink != nil:
		muted := *sink
		muted.OnUsage = nil
		ctx = llm.WithStreamSink(ctx, &muted)
	}
	res, err := execute(ctx)
	// Billing observes every physical request the call made: a
	// length-continue re-sends the prompt per round, and the run's totals
	// (Summary.Usage, the cache hit-rate behind /status, a gateway's session
	// totals) are what those rounds cost. Occupancy readers — the compaction
	// threshold, the gauge, the overhead calibration — stay on res.Usage,
	// which states only the settled request; the accumulator keeps both apart
	// so LastResponse is still that request rather than a bill.
	billed := billedUsageCopy(res)
	if billed == nil {
		billed = llm.UsageFromError(err)
	}
	settled := usageCopy(res)
	if settled == nil {
		settled = billed
	}
	if billed != nil {
		if acc := internalLLMUsageAccumulatorFrom(ctx); acc != nil {
			acc.ObserveUsageWithBilling(*billed, *settled)
		}
	}
	if observer != nil {
		observer.reportFinalIfNeeded(billed)
	}
	return res, err
}

// billedUsageCopy is what a call was billed for — every physical request it
// made — as a copy the caller may keep.
func billedUsageCopy(res *llm.Result) *llm.Usage {
	if res == nil {
		return nil
	}
	return cloneUsage(res.Billed())
}

// usageAccountingCompactor is returned only when the wrapped client really
// supports provider-side compaction. Keeping Compact off the base wrapper is
// important: callers use the ContextCompactor interface as the capability
// check that selects remote versus local compaction.
type usageAccountingCompactor struct {
	*usageAccountingLLM
}

func (w *usageAccountingCompactor) Compact(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.CompactResult, error) {
	if w == nil || w.usageAccountingLLM == nil || w.inner == nil {
		return nil, nil
	}
	compactor := w.inner.(llm.ContextCompactor)
	result, err := compactor.Compact(ctx, messages, tools)
	if result != nil && result.Usage != nil {
		if acc := internalLLMUsageAccumulatorFrom(ctx); acc != nil {
			acc.ObserveUsage(*result.Usage)
		}
	}
	return result, err
}

func isContextWindowExceeded(err error) bool {
	return llm.IsExceeded(err)
}
