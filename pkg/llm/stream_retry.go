// The streamed-request retry loop: each failure is classified and decided
// from the request's stream progress.
package llm

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// NewStreamRetry is the network retry for streamed model requests. Each
// failure is classified and decided from the request's StreamProgress:
// re-send as a stream, re-send without streaming, finish from what completed,
// or fail.
func NewStreamRetry(maxRetries int, opts ...RetryOption) LLMMiddleware {
	if maxRetries < 0 {
		maxRetries = 0
	}
	cfg := &retryConfig{
		maxAttempts:    1 + maxRetries,
		initialBackoff: defaultInitialBackoff,
		maxBackoff:     defaultMaxBackoff,
		shouldRetry:    func(error) bool { return true },
	}
	for _, o := range opts {
		o(cfg)
	}
	return func(next LLM) LLM {
		return &streamRetryLLM{inner: next, cfg: cfg}
	}
}

type streamRetryLLM struct {
	inner LLM
	cfg   *retryConfig
}

// streamingFallbackWarned makes the non-streaming fallback a once-per-process
// warning: the first resend that follows a truncation or a stream that never
// opened tells the user, the rest stay quiet.
var streamingFallbackWarned atomic.Bool

// retryAnnounceNumber is the number a retry announcement carries: the retry's
// own 1-based ordinal among the announced retries. Silent resends are never
// charged to the shared budget (silentResend), so its spend counts announced
// retries only; a machine that slept through the request gets up to
// maxSleptThrough announced retries on an allowance of its own, hence the sum.
// An announcement numbered 0 is read downstream as no retry at all: the
// pending notice would never be armed, so its Cleared would never fire and the
// status line would outlive the recovery until the turn ended. Clamped to the
// cap the line divides by, which the slept-through retries sit past. A give-up
// counts its retries with the same number, so its sentence agrees with the
// last retry line.
func retryAnnounceNumber(c streamRetryCounts, maxRetries int) int {
	return min(c.retries+c.sleptThrough, maxRetries)
}

// silentResend reports a resend that withdraws the dead attempt without a
// retry line: the non-streaming fallback, a resend after only thinking had
// finished, and the resend after the watchdog's stall abort. None of them is
// one of the N retries the line counts, so none is charged to the shared
// budget; each kind stays bounded by its own counter (one stall, two resends
// after thinking, three overloads, one non-streaming attempt).
func silentResend(d StreamDecision, snap StreamProgressSnapshot, cause StreamFailureCause) bool {
	switch d {
	case DecideRetryWithoutStreaming:
		return true
	case DecideRetry:
		return snap.Kind == ProgressThinkingOnly || cause == CauseStalled
	}
	return false
}

// resendableAfterFallbacks reports an end the table reaches once its silent
// fallbacks are spent — a give-up, or a turn finished from nothing but
// thinking, which leaves the user no answer — that the loop instead retries,
// now with a retry line, while the budget lasts. Only for transport and
// server trouble a resend can still fix, at a point where the resend
// duplicates nothing the user keeps (no answer text, no dispatched tool). An
// overloaded server keeps its own cap of three, and an error that is not the
// network's (malformed, bad request, unknown) is not retried past the table.
func resendableAfterFallbacks(d StreamDecision, cause StreamFailureCause, snap StreamProgressSnapshot) bool {
	if snap.Kind == ProgressOutput || snap.ToolDispatched {
		return false
	}
	switch d {
	case DecideFail:
	case DecideKeepPartial:
		if snap.Kind != ProgressThinkingOnly {
			return false
		}
	default:
		return false
	}
	switch cause {
	case CauseConnectionLost, CauseSuspended, CauseTruncated, CauseStalled, CauseServerError, CauseTimedOut:
		return true
	}
	return false
}

// serverMidResponseOnBudget reports a keep-partial failure that would end on
// "Server error mid-response. The response above may be incomplete." — a
// server error, overload or server timeout with visible answer text — before
// any tool call became ready or dispatched. Before a tool call is ready the
// streaming tool executor holds nothing and no provisional assistant row was
// written, so the whole attempt can be withdrawn and re-sent on the shared
// network retry budget instead of ending the turn on half an answer. Once a
// tool call is ready, resending the request could run it twice; the caller
// keeps the completed exchange and continues instead.
func serverMidResponseOnBudget(d StreamDecision, cause StreamFailureCause, snap StreamProgressSnapshot) bool {
	if d != DecideKeepPartial || snap.ToolDispatched || snap.ToolCallReady {
		return false
	}
	shown := snap.Kind == ProgressOutput || snap.Kind == ProgressPartialOutput || snap.ToolDispatched
	if !shown {
		return false
	}
	switch cause {
	case CauseServerError, CauseOverloaded, CauseTimedOut:
		return true
	}
	return false
}

func (r *streamRetryLLM) Execute(ctx context.Context, messages []Message, tools []*Tool) (*Result, error) {
	maxRetries := r.cfg.maxAttempts - 1
	if maxRetries < 0 {
		maxRetries = 0
	}
	policy := streamRetryPolicy{
		maxRetries:        maxRetries,
		maxSleptThrough:   min(maxRetries, 10),
		maxOverloaded:     3,
		allowNonStreaming: true,
	}
	counts := streamRetryCounts{}
	nonStreaming := false
	backoff := r.cfg.initialBackoff

	// Notifications ride the caller's own context: the callback must never
	// observe the wrapped sink installed below (kept as retryLLM keeps it).
	notifyCtx := ctx
	var pendingRetry atomic.Int64 // retry number awaiting its Cleared notice, 0 = none
	clearPending := func() {
		if n := pendingRetry.Swap(0); n > 0 {
			r.cfg.notify(notifyCtx, TransportRetry{Retry: int(n), Total: maxRetries, Cleared: true})
		}
	}
	if r.cfg.notify != nil {
		// Every return path ends the retry in flight, if one is.
		defer clearPending()
		// The retry is over the moment the retried request produces anything,
		// a tool call included: a reply made only of calls fires the response
		// start without any delta.
		if sink := StreamSinkFrom(ctx); sink != nil {
			wrapped := *sink
			if down := wrapped.OnResponseStarted; down != nil {
				wrapped.OnResponseStarted = func() {
					clearPending()
					down()
				}
			}
			if down := wrapped.OnDelta; down != nil {
				wrapped.OnDelta = func(text string) {
					if text != "" {
						clearPending()
					}
					down(text)
				}
			}
			if down := wrapped.OnReasoningDelta; down != nil {
				wrapped.OnReasoningDelta = func(text string) {
					if text != "" {
						clearPending()
					}
					down(text)
				}
			}
			ctx = WithStreamSink(ctx, &wrapped)
		}
	}

	// finish hands the caller the completed part of a response that failed
	// mid-flight: what the user keeps is what had finished. The catch-up
	// Cleared withdraws the in-flight blocks of the dead attempt when its
	// own first token never consumed a pending notice. The error carries
	// the whole attempt accounting: the dead attempts' tokens are spent
	// whether the response is kept or not.
	acct := attemptAccounting{}
	finish := func(p *PartialResponseError) (*Result, error) {
		spent := pendingRetry.Load() == 0
		clearPending()
		if r.cfg.notify != nil && spent {
			r.cfg.notify(notifyCtx, TransportRetry{Total: maxRetries, Cleared: true})
		}
		return nil, acct.fail(p)
	}
	// withdraw takes back everything the dead attempt showed before a
	// resend: the block still being streamed, and — when all it finished was
	// thinking — those finished thinking blocks too.
	withdraw := func(snap StreamProgressSnapshot) {
		clearPending()
		if r.cfg.notify != nil {
			r.cfg.notify(notifyCtx, TransportRetry{Total: maxRetries, Cleared: true, DropFinishedThinking: snap.Kind == ProgressThinkingOnly})
		}
	}
	// withdrawAttempt takes back everything one dead attempt showed — finished
	// and in-flight answer text and thinking alike — before a whole-request
	// resend or its budget-exhaustion give-up. Both flags travel together so
	// the reasoning rows already written to the transcript are deleted too.
	withdrawAttempt := func() {
		clearPending()
		if r.cfg.notify != nil {
			r.cfg.notify(notifyCtx, TransportRetry{Total: maxRetries, Cleared: true, DropFinishedThinking: true, DropAttemptOutput: true})
		}
	}
	warnOnce := func() {
		// A sink that cannot show the warning does not spend the one
		// warning this process has.
		sink := StreamSinkFrom(ctx)
		if sink == nil || sink.OnResponseNotice == nil {
			return
		}
		if streamingFallbackWarned.CompareAndSwap(false, true) {
			sink.OnResponseNotice(ResponseNotice{Kind: ResponseNoticeStreamingFallback, Text: StreamingFallbackWarning})
		}
	}
	snapshot := func() StreamProgressSnapshot {
		if p := StreamProgressFrom(ctx); p != nil {
			return p.Snapshot()
		}
		return StreamProgressSnapshot{}
	}
	wait := func(d time.Duration) error {
		return waitRetryWait(ctx, d)
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, acct.fail(err)
		}
		// Captured before the fallback consumes its flag below: this is the
		// "this attempt goes out without streaming" decision of the attempt
		// about to run, so a later streaming attempt's failure does not
		// announce a stale true.
		attemptNonStreaming := nonStreaming
		attemptCtx := ctx
		if nonStreaming {
			attemptCtx = WithNonStreamingRequest(ctx)
			// One attempt, not a mode: consumed here so the attempt after this
			// one is streamed again — and back under the watchdog.
			nonStreaming = false
		}
		acct.attempts++
		result, err := r.inner.Execute(attemptCtx, messages, tools)
		if err == nil {
			// The settled attempt's own usage stays as Result.Usage; the
			// every-attempt billing lives on the accounting path. What the
			// caller learns here is how many physical requests it took.
			result.Attempts = acct.attempts
			return result, nil
		}
		acct.note(err)
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return nil, acct.fail(err) // cancellation is returned exactly as it arrived
		}
		if IsPartialResponse(err) {
			return nil, acct.fail(err) // an inner layer already finished this response
		}
		snap := snapshot()

		var cause StreamFailureCause
		var dec streamDecision
		if d, pass, ok := requestLevelDecision(err, snap, counts, policy); ok {
			if pass {
				return nil, acct.fail(err) // the layers above own this error
			}
			dec = d
		} else {
			cause = ClassifyStreamFailure(err, snap)
			if completeDespiteError(cause, snap) {
				// The response had fully arrived; finish as a success.
				return finish(&PartialResponseError{Err: err, Progress: snap, Cause: cause, Complete: true})
			}
			dec = decideStreamFailure(cause, snap, snap.Elapsed >= NonStreamingTimeout, counts, policy)
		}
		// Mid-response server trouble before any tool call is ready spends the
		// shared network budget in announced streaming retries instead of the
		// table's keep-partial verdict; once the budget runs out it gives up
		// as a network error rather than ending on half an answer.
		midResponseRetry := serverMidResponseOnBudget(dec.d, cause, snap)
		if midResponseRetry {
			dec = retryOr(counts, policy, failWith(counts))
		}
		if silentResend(dec.d, snap, cause) {
			// Not one of the retries the line counts: the budget gets back
			// what the table charged, so the announced retries run 1..N with
			// no gaps and the loop gives up only after N/N.
			dec.c.retries = counts.retries
		}
		// The table ends the request once its silent fallbacks are spent —
		// giving up, or finishing from nothing but thinking — but the budget
		// may not be: a failure a resend can still fix goes on as an
		// announced retry, and the table's end stands only after N/N.
		announce := false
		if resendableAfterFallbacks(dec.d, cause, snap) && dec.c.retries < policy.maxRetries {
			dec.c.retries++
			dec.d = DecideRetry
			announce = true
		}
		counts = dec.c

		switch dec.d {
		case DecideFail:
			if midResponseRetry && policy.maxRetries > 0 {
				// The budget is spent. Take back the final dead attempt's
				// output and end as a network give-up numbered like the retry
				// lines the user saw, never as an incomplete-answer sentence.
				withdrawAttempt()
				return nil, &MaxAttemptsExceededError{Attempts: 1 + retryAnnounceNumber(counts, maxRetries), Err: acct.fail(err)}
			}
			if snap.Kind == ProgressOutput || snap.ToolDispatched {
				// The completed part stays; the notice is the error itself.
				return finish(&PartialResponseError{Err: err, Progress: snap, Cause: cause, Failed: true})
			}
			if announced := retryAnnounceNumber(counts, maxRetries); announced > 0 {
				clearPending()
				// The give-up names the retries the lines announced — the
				// number the last one showed, never the cap an early
				// give-up did not reach. Silent resends are not counted.
				return nil, &MaxAttemptsExceededError{Attempts: 1 + announced, Err: acct.fail(err)}
			}
			// Only silent resends happened: no retry line was ever shown,
			// so there is no count to give up after.
			return nil, acct.fail(err)
		case DecideKeepPartial:
			return finish(&PartialResponseError{Err: err, Progress: snap, Cause: cause})
		case DecideRetryWithoutStreaming:
			withdraw(snap)
			if cause == CauseTruncated || errors.Is(err, ErrStreamNoEvents) {
				warnOnce()
			}
			nonStreaming = true
			ResetStreamProgress(ctx)
			continue
		case DecideRetry:
			switch {
			case !announce && snap.Kind == ProgressThinkingOnly:
				// Only thinking finished: the resend withdraws it, and the
				// wait stays out of the status line.
				withdraw(snap)
				switch cause {
				case CauseStalled:
					// The watchdog already waited; go again at once.
				case CauseServerError, CauseTimedOut, CauseOverloaded:
					sleep, giveUp := r.cfg.waitFor(backoff, err)
					if giveUp {
						return nil, acct.fail(err)
					}
					if werr := wait(sleep); werr != nil {
						return nil, acct.fail(werr)
					}
					backoff *= 2
					if backoff > r.cfg.maxBackoff {
						backoff = r.cfg.maxBackoff
					}
				default:
					// Connection-class: a short fixed wait per thinking-only
					// retry.
					if werr := wait(100 * time.Millisecond * time.Duration(counts.afterThinkingOnly)); werr != nil {
						return nil, acct.fail(werr)
					}
				}
				ResetStreamProgress(ctx)
				continue
			case !announce && cause == CauseStalled:
				// The watchdog's abort re-sends at any progress, with no
				// wait and no status line.
				withdraw(snap)
				ResetStreamProgress(ctx)
				continue
			default:
				sleep, giveUp := r.cfg.waitFor(backoff, err)
				if giveUp {
					return nil, acct.fail(err)
				}
				if r.cfg.notify != nil {
					retryNo := retryAnnounceNumber(counts, maxRetries)
					r.cfg.notify(notifyCtx, TransportRetry{
						Retry:        retryNo,
						Total:        maxRetries,
						Wait:         sleep,
						Err:          err,
						Status:       statusOf(err),
						NonStreaming: attemptNonStreaming,
						// A retry past silent fallbacks, or a mid-response
						// server retry, withdraws the finished thinking it
						// leaves behind; the latter withdraws the attempt's
						// answer text blocks as well.
						DropFinishedThinking: snap.Kind == ProgressThinkingOnly || midResponseRetry,
						DropAttemptOutput:    midResponseRetry,
					})
					pendingRetry.Store(int64(retryNo))
				}
				if werr := wait(sleep); werr != nil {
					return nil, acct.fail(werr)
				}
				ResetStreamProgress(ctx)
				backoff *= 2
				if backoff > r.cfg.maxBackoff {
					backoff = r.cfg.maxBackoff
				}
				continue
			}
		}
	}
}
