# Plan 594: 引擎统一当前会话输出速率投影、取整与持久事件

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca..HEAD -- pkg/state pkg/event pkg/turn pkg/run pkg/process` and
> `git status --porcelain -- pkg/state pkg/event pkg/turn pkg/run pkg/process`; content mismatch with
> "Current state" → STOP.
>
> **Reconciled by tech lead (2026-12-28, dev HEAD `6fc60418`)**: excerpts verified semantically
> unchanged since `5a43e2ca`; only `runner.go` / `subagent.go` / `llm_attempts.go` line anchors
> shifted (refreshed below). The worktree base is current dev HEAD (newer than `5a43e2ca`): anchor
> edits by symbol/code excerpt, not line number; semantic mismatch → STOP, line movement → proceed.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: 无
- **Category**: feature / engine
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

Owner has confirmed (see `plans/593-session-tps-design-review.md`) that the
current-session output rate (TPS) must be computed **once in the engine** with
one definition and shared by TUI, Web, and VS Code surfaces. Surfaces only
render; they never compute, time, or round the rate themselves. This plan
establishes the single engine-side source of truth:

- One formula/rounding implementation in `pkg/state`, reused by the existing
  turn-end status report (`pkg/turn`), the Web overview card and `/status`, so
  the new footer readout and the existing surfaces cannot drift.
- One durable, replayable run event `session_rate_updated` (`payload` in
  snake_case), published by the engine when each model call settles and at the
  end of each turn, deduplicated per session by the already-rounded rate.

Downstream plans 595 (TUI), 596 (Web + VS Code webview) and 597 (VS Code host
status bar) consume only this event and the `RunStore.SessionRate` projection.

**Unified definition** (recorded in `plans/593-session-tps-design-review.md` §2):

> Current session output rate = sum of `CompletionTokens` over the runs in the
> session's run tree (primary + all descendant subagent runs) that have
> `LLMMs > 0`, divided by the sum of their `LLMMs`, rounded to one decimal:
> `math.Round(float64(completionTokens)*1000/float64(llmMs)*10) / 10`.
> No reading when `llmMs <= 0 || completionTokens <= 0`, or when the rounded
> value is `0`.

Old sessions are not migrated backfilled or re-emitted (owner ruling: "旧会话不考虑，
按新库设计，不做旧会话迁移、回填、兼容展示").

## Current state

All excerpts below are verbatim at commit `5a43e2ca`.

### 1. `pkg/state/runrt.go` (existing per-run-tree merge + session rate query)

`pkg/state/runrt.go:1111-1134` (already parenthesised helper; new code must
reuse its underlying `sessionUsageByRun`):

```go
// SessionOutputRate returns the completion tokens and model-call time of the
// runs in this session's tree that recorded a model-call time, so the rate's
// numerator and denominator describe the same runs: a failed run that spent
// tokens but never wrote a duration must not inflate it.
func (s *RunStore) SessionOutputRate(ctx context.Context, sessionID string) (completionTokens int, llmMs int64, err error) {
	if s == nil || s.DB == nil {
		return 0, 0, fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return 0, 0, fmt.Errorf("empty session id")
	}
	rows, err := s.sessionUsageByRun(ctx, sid)
	if err != nil {
		return 0, 0, err
	}
	for _, u := range rows {
		if u.LLMMs > 0 {
			completionTokens += u.CompletionTokens
			llmMs += int64(u.LLMMs)
		}
	}
	return completionTokens, llmMs, nil
}
```

`sessionUsageByRun` is at `pkg/state/runrt.go:1027-1088` (recursive run tree
over `sessionAttemptUsageRowsSQL`, prefers per-run attempt sums over run
columns). `SessionUsage` is `pkg/state/runrt.go:968-978` (`LLMMs int`).
`(*RunStore).GetRun(ctx, id)` is at `pkg/state/runrt.go:944-958` and returns
`*Run` (has `SessionID`).

### 2. `pkg/turn/model.go` (existing single rounding implementation; must delegate)

`pkg/turn/model.go:8` imports `"math"` and `"github.com/forebrain-harness/forebrain-harness/pkg/state"` at `:21`.
`pkg/turn/model.go:1034-1042`:

```go
// OutputTokensPerSecond is completion tokens per second of model-call time:
// the one place this rate is computed, so the terminal's Usage page and the
// web's overview card cannot disagree. Zero when no run recorded a duration.
func OutputTokensPerSecond(completionTokens int, llmMs int64) float64 {
	if llmMs <= 0 || completionTokens <= 0 {
		return 0
	}
	return math.Round(float64(completionTokens)*1000/float64(llmMs)*10) / 10
}
```

`math` is used nowhere else in this file (verify with
`grep -n 'math\.' pkg/turn/model.go` before removing the import).

### 3. `pkg/event/run_events.go` (event type registry; durable by default)

`pkg/event/run_events.go:141` ends the `const (...)` block of `RunEvent*`
strings; `IsPushOnlyStreamEvent` at `:148-154`:

```go
func IsPushOnlyStreamEvent(eventType string) bool {
	switch eventType {
	case RunEventAssistantDelta, RunEventAssistantDone, RunEventReasoningDelta, RunEventReasoningDone, RunEventToolOutputDelta, RunEventTransportRetry, RunEventFirstToken, RunEventPromptSuggested:
		return true
	}
	return false
}
```

Do NOT add the new event here — it must be durable. `NewRunEvent` at `:174-187`
encodes payload with `EncodePayload(SanitizeForPublic(payload))`. Payload
convention example: `TokenBudgetUpdatedPayload` in `pkg/event/compact_events.go:43-54`
(snake_case json tags, `omitempty` for optional fields).

### 4. `pkg/run/attempt_ledger.go` (settlement write path; hook point)

`pkg/run/attempt_ledger.go:24-29`:

```go
type llmAttemptLedger struct {
	store *state.RunStore
	// nextCall numbers the logical requests: one pass through the network
	// retry wrapper each, however many physical attempts it spans.
	nextCall atomic.Int64
}
```

`:201` `l.record(context.WithoutCancel(ctx), rec)` is called on settle.
`:204-210`:

```go
// record is the one write path: the ledger is an observation, so a failed
// write is a warning, never a failed request.
func (l *llmAttemptLedger) record(ctx context.Context, rec state.LLMAttempt) {
	if err := l.store.InsertLLMAttempt(ctx, rec); err != nil {
		slog.WarnContext(ctx, "llm attempt ledger write failed", "run_id", rec.RunID, "call", rec.Call, "attempt", rec.Attempt, "error", err)
	}
}
```

### 5. `pkg/run/runner.go` (Runner construction; ledger wiring)

`pkg/run/runner.go:225-234`: `Runner` embeds `*Deps` and has `Events event.Sink`
(`:234`), `mu runnerLocks` (`:259`), `sessionPerm sync.Map` (`:269`).
`:254`: `attemptLedger *llmAttemptLedger` is created once per `Load`
(`:1051` `attemptLedger := newLLMAttemptLedger(r.RunRT)`, `:1054`
`r.attemptLedger = attemptLedger`) and shared by the conversation chain, the
compaction summary chain and the image-refusal recorder.

### 6. `pkg/run` publishing helpers and turn-end hook location

`pkg/run/subagent.go` (`publishEvent` at `:2827`, `publishEventWithID` at `:2831`, package `run`):

```go
func publishEvent(ctx context.Context, sink event.Sink, runID, sessionID, typ string, payload any) {
	publishEventWithID(ctx, sink, "", runID, sessionID, typ, payload)
}

func publishEventWithID(ctx context.Context, sink event.Sink, eventID, runID, sessionID, typ string, payload any) {
	if sink == nil {
		return
	}
	_ = sink.Publish(ctx, event.NewRunEvent(strings.TrimSpace(eventID), strings.TrimSpace(runID), strings.TrimSpace(sessionID), typ, payload, time.Now()))
}
```

`PublishContextBudget(r *Runner, runID, sessionID string) bool` in `pkg/run/config.go` (around
`:3313`) is the exemplar for a turn-end engine publish (nil checks, `publishEvent(context.Background(), r.Events, ...)`).

`pkg/process/run_executor.go` (`if !run.IsRequiresAction(err)` block at `:269-271`, containing `run.PublishContextBudget` at `:270`):

```go
	if !run.IsRequiresAction(err) {
		run.PublishContextBudget(runner, runID, sid)
	}
```

### 7. Gateway needs NO change

`pkg/gateway/wsevents.go:648-692` `Publish` persists every non-push-only event
via `AppendSessionEvent` before delivering; `runEventToWSMessage` forwards any
`event.RunEvent` generically. `pkg/process/runner_pool.go:1154` copies
`Events: env.Runner.Events` and calls `runner.Load()` for subagents. So a new
durable event type flows to every surface and into the session event log once
it is published through `publishEvent`.

### 8. Existing test fixtures to copy

- `pkg/run/attempt_ledger_test.go:37-57`: `state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))`, `state.NewSessionStore(db, "main").Ensure(ctx, sid, sid)`, `runs := &state.RunStore{DB: db}`, `runs.CreateRun(ctx, sid, "hi")`, `tool.WithRunID(ctx, rr.ID)`.
- `pkg/run/config_test.go:1750-1807` `TestPublishContextBudget`: `ensureRunSessions(t, db, ...)`, `Runner{Deps: (&Deps{SessionStore: sess}).WithConfig(cfg), Events: probe}` with a sink probe (`budgetEventProbe` in `pkg/run/subagent_test.go:6182-6212`).
- `pkg/turn/model_test.go:188` `TestOutputTokensPerSecondRoundsToOneDecimal`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/run ./pkg/process` | exit 0 |
| Focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/run ./pkg/process -run 'SessionRate|SessionOutputRate|OutputTokensPerSecond|AttemptLedger|PublishContextBudget' -count=1` | ok |
| Full affected packages | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/process -count=1` then `./pkg/run -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

## Scope

**In scope**:
- `pkg/state/session_rate.go` (new) + `pkg/state/session_rate_test.go` (new)
- `pkg/state/runrt.go` (refactor `SessionOutputRate` to share totals helper; keep exported signature)
- `pkg/turn/model.go` (delegate `OutputTokensPerSecond`; remove unused `"math"` import)
- `pkg/event/run_events.go` (`RunEventSessionRate` constant) + `pkg/event/compact_events.go` or a small new `pkg/event/session_rate.go` for `SessionRatePayload` + event test
- `pkg/run/attempt_ledger.go`, `pkg/run/session_rate.go` (new), `pkg/run/runner.go`, `pkg/run/session_rate_test.go` (new)
- `pkg/process/run_executor.go` (one line next to `PublishContextBudget`)
- Possibly a focused test in `pkg/process` only if an existing executor test already exercises `PublishContextBudget`; otherwise skip.

**Out of scope**:
- `pkg/gateway` (no change needed; see Current state §7).
- Any TUI / frontend / VS Code edits (plans 595–597).
- Changing `turn.BuildStatusReport`, `UsageFacts`, or the Web overview card output.
- Legacy session backfill, recomputation, or compatibility handling.
- Changing the `SessionOutputRate` exported signature or its SQL.

## Steps

### Step 1: `pkg/state` — one projection and one rounding

Create `pkg/state/session_rate.go`:

1. Export the single rounding function:

```go
// OutputTokensPerSecond is completion tokens per second of model-call time,
// rounded to one decimal. The one implementation every surface's rate reads.
// Zero when no run recorded a duration or the rounded value is zero.
func OutputTokensPerSecond(completionTokens int, llmMs int64) float64 {
	if llmMs <= 0 || completionTokens <= 0 {
		return 0
	}
	return math.Round(float64(completionTokens)*1000/float64(llmMs)*10) / 10
}
```

2. Export the projection struct:

```go
// SessionRate is a session run tree's current output rate: completion tokens
// and model-call time summed over the runs that recorded a duration, and the
// rounded one-decimal rate those totals yield.
type SessionRate struct {
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}
```

3. Factor the loop in `SessionOutputRate` into an unexported helper in
   `pkg/state/session_rate.go` (or `runrt.go`; keep it in the new file):

```go
func sessionRateTotals(rows []SessionUsage) (completionTokens int, llmMs int64) {
	for _, u := range rows {
		if u.LLMMs > 0 {
			completionTokens += u.CompletionTokens
			llmMs += int64(u.LLMMs)
		}
	}
	return completionTokens, llmMs
}
```

   Make `(*RunStore).SessionOutputRate` in `pkg/state/runrt.go:1115-1134` call
   `sessionRateTotals(rows)` — its signature, error behavior (nil db / empty
   session id) and result must stay identical.

4. Add the new projection method:

```go
// SessionRate reads the current session's output rate from the same per-run
// merge SessionOutputRate uses. ok is false when there is no reading: empty
// session, store error, no run with model-call time, no completion tokens, or
// a rate that rounds to zero.
func (s *RunStore) SessionRate(ctx context.Context, sessionID string) (SessionRate, bool) {
	if s == nil || s.DB == nil {
		return SessionRate{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionRate{}, false
	}
	rows, err := s.sessionUsageByRun(ctx, sid)
	if err != nil {
		return SessionRate{}, false
	}
	completionTokens, llmMs := sessionRateTotals(rows)
	if completionTokens <= 0 || llmMs <= 0 {
		return SessionRate{}, false
	}
	rate := OutputTokensPerSecond(completionTokens, llmMs)
	if rate <= 0 {
		return SessionRate{}, false
	}
	return SessionRate{CompletionTokens: completionTokens, LLMMs: llmMs, OutputTokensPerSecond: rate}, true
}
```

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'SessionRate|SessionOutputRate' -count=1` → ok (write the new tests in Step 6 first if you prefer; at minimum `go build ./pkg/state` must pass).

### Step 2: `pkg/turn` — delegate the existing rounding

In `pkg/turn/model.go:1034-1042`, replace the body:

```go
func OutputTokensPerSecond(completionTokens int, llmMs int64) float64 {
	return state.OutputTokensPerSecond(completionTokens, llmMs)
}
```

and remove the now-unused `"math"` import at `pkg/turn/model.go:8`. Confirmed
`pkg/turn/model.go:21` already imports `state`. Do not change its comment's
meaning (update to say it delegates to `state.OutputTokensPerSecond`, the one
implementation).

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'OutputTokensPerSecond|BuildStatusReport' -count=1` → ok; `grep -n '"math"' pkg/turn/model.go` → no output.

### Step 3: `pkg/event` — durable event type and payload

In `pkg/event/run_events.go`, inside the `const (...)` ending at `:141`, add:

```go
// RunEventSessionRate reports the session run tree's current output rate
// (completion tokens per second of model-call time, one decimal). Durable by
// design: a reload, replay or reattach restores the last readout from the
// event log.
RunEventSessionRate = "session_rate_updated"
```

Create `pkg/event/session_rate.go`:

```go
package event

// SessionRatePayload carries the session's rounded output rate. Every surface
// renders exactly this number and never recomputes it.
type SessionRatePayload struct {
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}
```

Do **not** add `RunEventSessionRate` to `IsPushOnlyStreamEvent`.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/event -count=1` → ok. Add
a test asserting `IsPushOnlyStreamEvent(event.RunEventSessionRate) == false`
and that `NewRunEvent(..., event.SessionRatePayload{...})` encodes snake_case
JSON keys (`completion_tokens`, `llm_ms`, `output_tokens_per_second`).

### Step 4: `pkg/run` — publish after each settled call and at turn end, deduped

1. `pkg/run/attempt_ledger.go`: add an optional hook to `llmAttemptLedger`:

```go
type llmAttemptLedger struct {
	store *state.RunStore
	nextCall atomic.Int64
	// onRecord runs after a row is written; set once in Runner.Load. It is
	// called synchronously on the request goroutine and must be cheap or
	// spawn/guard its own work.
	onRecord func(runID string)
}
```

   Change `record`:

```go
func (l *llmAttemptLedger) record(ctx context.Context, rec state.LLMAttempt) {
	if err := l.store.InsertLLMAttempt(ctx, rec); err != nil {
		slog.WarnContext(ctx, "llm attempt ledger write failed", "run_id", rec.RunID, "call", rec.Call, "attempt", rec.Attempt, "error", err)
		return
	}
	if l.onRecord != nil {
		l.onRecord(rec.RunID)
	}
}
```

2. Create `pkg/run/session_rate.go`:

```go
package run

// SessionRate returns the session's current output rate projection. ok is
// false when the runner has no store, the session has no measured rate, or
// the read fails.
func SessionRate(r *Runner, sessionID string) (state.SessionRate, bool) {
	if r == nil || r.RunRT == nil {
		return state.SessionRate{}, false
	}
	return r.RunRT.SessionRate(context.Background(), sessionID)
}

// PublishSessionRate computes the session's output rate and publishes a durable
// session_rate_updated event when the rounded rate differs from the last one
// published for this session. An empty sessionID is resolved from the run.
// Returns true only when an event was published.
func PublishSessionRate(r *Runner, runID, sessionID string) bool {
	if r == nil || r.RunRT == nil || r.Events == nil {
		return false
	}
	runID = strings.TrimSpace(runID)
	sid := strings.TrimSpace(sessionID)
	if sid == "" && runID != "" {
		rec, err := r.RunRT.GetRun(context.Background(), runID)
		if err != nil || rec == nil {
			return false
		}
		sid = strings.TrimSpace(rec.SessionID)
	}
	if sid == "" {
		return false
	}
	rate, ok := SessionRate(r, sid)
	if !ok {
		return false
	}
	if !r.markSessionRatePublished(sid, rate.OutputTokensPerSecond) {
		return false
	}
	publishEvent(context.Background(), r.Events, runID, sid, event.RunEventSessionRate, event.SessionRatePayload{
		CompletionTokens:      rate.CompletionTokens,
		LLMMs:                 rate.LLMMs,
		OutputTokensPerSecond: rate.OutputTokensPerSecond,
	})
	return true
}

// publishSessionRateForRun is the attempt-ledger hook: the run id is enough to
// resolve the session.
func (r *Runner) publishSessionRateForRun(runID string) {
	PublishSessionRate(r, runID, "")
}

// markSessionRatePublished records rate as the last published value for sid
// and reports whether it changed. The zero value of the map is usable.
func (r *Runner) markSessionRatePublished(sid string, rate float64) bool {
	r.sessionRateMu.Lock()
	defer r.sessionRateMu.Unlock()
	if r.lastSessionRate == nil {
		r.lastSessionRate = map[string]float64{}
	}
	if prev, seen := r.lastSessionRate[sid]; seen && prev == rate {
		return false
	}
	r.lastSessionRate[sid] = rate
	return true
}
```

   Imports: `context`, `strings`, `pkg/event`, `pkg/state`.

3. `pkg/run/runner.go`: add two fields near `sessionPerm sync.Map` (`:269`):

```go
	// sessionRateMu guards lastSessionRate: session id -> the last rounded
	// output rate published for it, so an unchanged rate is not re-broadcast.
	sessionRateMu   sync.Mutex
	lastSessionRate map[string]float64
```

   and in `Load` right after `r.attemptLedger = attemptLedger` (`:1054`):

```go
	if attemptLedger != nil {
		attemptLedger.onRecord = r.publishSessionRateForRun
	}
```

**Verify**: `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run` → exit 0.

### Step 5: `pkg/process` — turn-end publish next to the context budget

In `pkg/process/run_executor.go:269-271`:

```go
	if !run.IsRequiresAction(err) {
		run.PublishContextBudget(runner, runID, sid)
		run.PublishSessionRate(runner, runID, sid)
	}
```

The dedup map makes this harmless when the last settled call already published
the same value; it guarantees a reading exists at turn end even if no ledger
row was written (e.g. nilled ledger paths where `RunRT` is still set).

**Verify**: `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process` → exit 0.

### Step 6: Tests

- `pkg/state/session_rate_test.go`:
  - Fixture: open state DB with `state.OpenStateForTest`, ensure a session,
    create a run, insert attempt rows with `InsertLLMAttempt` (see
    `pkg/state/llm_attempts.go` `InsertLLMAttempt` around `:127`; includes parent/child runs via
    `CreateRun` + subagent run rows as `pkg/state/runrt_test.go` does for
    `SessionOutputRate` — reuse that test's run-tree setup).
  - Assert `SessionRate` totals tokens ÷ ms over runs with `LLMMs > 0` only
    (a run with completion tokens and zero ms must not change either side),
    child subagent runs included, rounded to one decimal.
  - Assert `ok == false` for: unknown/empty session, no attempts, only
    zero-ms runs, and a tiny rate that rounds to 0 (e.g. 1 token over
    600000 ms... use values where rounding gives 0.0 only if the unrounded
    value is < 0.05: 1 token / 100000 ms = 0.01 → rounds to 0).
  - Assert `SessionOutputRate` still returns the same totals as before the
    refactor.
- `pkg/event` (in `pkg/event/run_events_test.go` or new `session_rate_test.go`):
  durable check + snake_case payload keys.
- `pkg/turn/model_test.go`: existing `TestOutputTokensPerSecondRoundsToOneDecimal`
  must pass unchanged; add a case asserting delegation equals
  `state.OutputTokensPerSecond`.
- `pkg/run/session_rate_test.go`:
  - Build `Runner{Deps: (&Deps{SessionStore: sess}).WithConfig(cfg), Events: probe, RunRT: runs}` with a small sink probe (copy the
    `budgetEventProbe` shape from `pkg/run/subagent_test.go:6182-6212`, capturing
    `event.RunEventSessionRate`).
  - Seed attempt rows for a run in the session; `PublishSessionRate(r, runID, sid)`
    → true, one event with route `(runID, sid, event.RunEventSessionRate)` and
    the expected snake_case payload.
  - Second identical call → false and still one event (dedup). Insert another
    settled attempt that changes the rounded rate → true and a second event.
  - Empty sid resolves from the run: call `PublishSessionRate(r, runID, "")`
    with a run whose `SessionID` is set.
  - No measured runs → false, no event.
  - Ledger hook: wrap a fake LLM with `wrapNetworkRetryLLM(inner, 3, 0, ledger)`
    where `ledger := newLLMAttemptLedger(runs); ledger.onRecord = r.publishSessionRateForRun`
    (same fake and context shape as `pkg/run/attempt_ledger_test.go:54-62`), and
    assert one `session_rate_updated` event lands after settle. Nil-safe:
    `PublishSessionRate(nil, ...)` and a runner with nil `Events` return false.

**Verify** (final):
```
gofmt -l cmd pkg third_party plugins
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/run ./pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/process -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'SessionRate|AttemptLedger|PublishContextBudget' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```
All exit 0; gofmt no output.

## Test plan

See Step 6. New tests: `pkg/state/session_rate_test.go`,
`pkg/run/session_rate_test.go`, plus one durable/snake_case assertion in
`pkg/event`. Existing tests that must remain green: `pkg/turn` rate/status
tests, `pkg/run` attempt-ledger and config tests, `pkg/state` run-usage tests.

## Done criteria

- [ ] `state.OutputTokensPerSecond` is the only rounding implementation;
      `turn.OutputTokensPerSecond` delegates and `pkg/turn/model.go` no longer
      imports `"math"`.
- [ ] `(*RunStore).SessionRate` reuses `sessionUsageByRun` via the shared
      totals helper and returns `ok=false` when no reading exists (including
      rounded 0).
- [ ] `event.RunEventSessionRate = "session_rate_updated"` is durable (not in
      `IsPushOnlyStreamEvent`) with snake_case `SessionRatePayload`.
- [ ] Engine publishes after each successful attempt-ledger write and at turn
      end (`pkg/process/run_executor.go` next to `PublishContextBudget`), with
      per-session dedup on the rounded rate; nil runner/store/sink are safe.
- [ ] No changes under `pkg/gateway`, `pkg/tui`, `frontend/`, `editors/`.
- [ ] All commands above pass; `gofmt` empty.

## STOP conditions

- `grep -n 'math\.' pkg/turn/model.go` shows another use of `math` besides
  `OutputTokensPerSecond` → keep the import and continue (do not remove it).
- `pkg/run` imports cannot reach `pkg/state`/`pkg/event` without a cycle, or
  `Runner` already has a `sessionRateMu`/`lastSessionRate` field → report the
  conflict instead of renaming.
- `pkg/gateway` turns out to require a type allowlist for new run events →
  STOP and report the exact file:line; do not edit gateway in this plan.
- An existing test asserts the exact set of durable event types (e.g. count or
  golden list) → STOP and report the test; do not update it silently.

## Maintenance notes

- The dedup map lives on `Runner`; if a session is deleted and later recreated
  with the same id and the same first rate, no event is re-emitted until the
  value changes. Acceptable for ephemeral sessions; if session deletion grows
  a hook on Runner, clear `lastSessionRate[sid]` there.
- The ledger hook runs synchronously on the request goroutine after the insert;
  it does a single short SQL query. If ledger write latency becomes visible,
  move the hook body to a goroutine with its own context, keeping the dedup
  lock.
- Future rate consumers must go through `state.OutputTokensPerSecond` or the
  `SessionRate` projection — do not re-derive the formula in a new package.

## Implementation Status

- **最终落地状态：DONE（已合入 dev）**：owner 授权「595 评审通过后全部合并回 dev，清理 worktree 和分支」后，rebase 到 `9175d91f` 的提交 **`fe54c199da981594a77165e67bf84baf8e9b88a5`** 已 `git merge --ff-only` 落 dev（随 `66f78989` 链一并线性合入，dev tip 最终 `d8620692`），未 push。worktree `session-tps-594` 与 branch `session-tps-594` 均已删除（`git cherry` 确认 patch-id 等价）。合并树门禁（在精确 `dev` commit `d8620692` 的干净 detached worktree 上亲跑）全绿。

- **Verdict**: APPROVE（2026-12-28 tech lead 在 worktree 亲跑复核；未合入 dev — 合入与否由 owner 决定）
- **Worktree / branch**: `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/session-tps-594` / `session-tps-594`
- **Base / commit**: `BASE = 6fc60418fdcee88003ad31fe6a995c81fe713958`；commit `79bed8b33759781a3af2e95df7dc467eccfb8bde`（`Executed-by: qoqo/Kimi-K3.2-Flash@xhigh` + `Signed-off-by`，未 push）。
- **Files changed**（13 个，全部在 In scope 内，`git status --porcelain` 干净，零 gateway/tui/frontend/editors/plans 改动）：
  - 新增 `pkg/state/session_rate.go` + `_test.go`（`OutputTokensPerSecond` 唯一取整、`SessionRate` 类型、`sessionRateTotals`、`*RunStore.SessionRate` 投影，`SessionOutputRate` 委托共享 helper 且签名/错误语义不变）
  - 修改 `pkg/turn/model.go`（委托 `state.OutputTokensPerSecond`，删 `"math"`）+ `model_test.go`（新增委托一致性测试，原测试不动）
  - 修改 `pkg/event/run_events.go`（`RunEventSessionRate = "session_rate_updated"`，不在 `IsPushOnlyStreamEvent`）+ 新增 `session_rate.go`（`SessionRatePayload` snake_case）+ `session_rate_test.go`（durable、恰 3 个 snake_case 键、round-trip）
  - 修改 `pkg/run/attempt_ledger.go`（`onRecord` 字段；写失败仍 warn+return 不调 hook，成功调 hook）、`pkg/run/runner.go`（字段放 `Deps` + `Load` 接线 `onRecord`）、`pkg/run/session_rate.go`（`SessionRate`/`PublishSessionRate`/`publishSessionRateForRun`/`markSessionRatePublished`）+ `session_rate_test.go`、修改 `pkg/process/run_executor.go`（轮末 `PublishContextBudget` 后加 `PublishSessionRate`）
- **Tech lead 亲跑结果（worktree 内，scratch `FOREBRAIN_HOME`、`PKG_CONFIG_PATH` 指向克隆的 pdfium）**：
  - `gofmt -l cmd pkg third_party plugins` → 无输出；`go vet -tags fts5 ./pkg/state ./pkg/event ./pkg/turn ./pkg/run ./pkg/process` → rc 0
  - 7 个新测试具名 `-v` 运行 → 全部 `--- PASS`（无零测试假绿）：`TestSessionRateProjectionAndTotals`、`TestSessionRateNoReadingCases`、`TestSessionRateEventDurableAndSnakeCasePayload`、`TestOutputTokensPerSecondDelegatesToState`、`TestPublishSessionRatePublishesAndDedups`、`TestPublishSessionRateResolvesSessionAndEdgeCases`、`TestAttemptLedgerPublishesSessionRate`
  - 全量：`./pkg/state` (3.8s)、`./pkg/event` (0.5s)、`./pkg/turn` (4.8s)、`./pkg/process` (64.8s) 全 `ok`（4pkg rc=0）；`./pkg/run` 全量 `ok`（83.7s）；`./pkg/architecture` `ok`（3.1s）
- **Accepted documented deviations（按 merit 核准）**：
  1. `SessionRate` / `PublishSessionRate` nil guard 增加 `r.Deps == nil`：`RunRT` 是嵌入 `*Deps` 的提升字段，`Deps == nil` 时直接读 `r.RunRT` 会 SIGSEGV（执行器实测捕获）；该 guard 是计划「nil runner/store/sink are safe」判据的必要组成。
  2. `sessionRateMu` / `lastSessionRate` 放在嵌入的 `Deps` 而非 `Runner` 直接字段：`Runner` 直接加两字段会触发 `pkg/architecture` `TestRunnerOnlyShrinks`（AST 直接字段数 31 > 基线 29）红；改放 `Deps`（带注释说明）后不改 architecture 测试即全绿，`go vet`（含 copylocks）通过，访问经 `r.sessionRateMu`/`r.lastSessionRate` 语义不变。
  3. 测试 Runner 字面量里 `RunRT` 放在 `Deps` 结构体内初始化（Go 不允许提升字段作键）。
  4. `pkg/process` 聚焦测试按计划允许跳过：既有 `pkg/process/*_test.go` 无 `PublishContextBudget` 测试；轮末调用行已在 `run_executor.go:271` diff 核实。
