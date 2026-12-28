# Plan 595: TUI composer footer 当前会话输出速率读数

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca..HEAD -- pkg/tui pkg/event` and
> `git status --porcelain -- pkg/tui pkg/event`; content mismatch with
> "Current state" → STOP.
>
> **Reconciled by tech lead (2026-12-28, against dev HEAD `6fc60418` + plan 594)**: excerpts
> verified against current code (`composerFooterLine` signature updated below for the
> `footerTokens` struct it now returns; line anchors refreshed). The worktree base includes
> plan 594 (provides `event.RunEventSessionRate`, `event.SessionRatePayload`,
> `(*state.RunStore).SessionRate`). Anchor edits by symbol/code excerpt, not line number:
> semantic mismatch → STOP, line movement → proceed.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW/MED
- **Depends on**: `plans/594-engine-session-tps-projection-and-event.md` (provides `event.RunEventSessionRate = "session_rate_updated"`, `event.SessionRatePayload`, and `(*state.RunStore).SessionRate`)
- **Category**: feature / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

Owner wants the current session's output rate (tok/s) visible in the TUI,
Web, and VS Code surfaces, computed once by the engine (plan 594) and only
rendered by the surfaces. The confirmed prototype is
`plans/593-session-tps-tui-prototype.html`; the design record is
`plans/593-session-tps-design-review.md`. This plan adds the TUI readout:

- Conversation footer right half shows `<rate> tok/s` **before** the existing
  context budget, separated by **two spaces**:
  `deepseek/deepseek-v4-flash medium   ⇄ 2   18.4 tok/s  94%/1M` — the footer is
  one line; left half unchanged, right half becomes `18.4 tok/s  94%/1M`.
- Pure readout: no click region, no Enter binding, no new menu.
- Shown ONLY in the conversation view (`activeView == ""`), not in a subagent
  view, not while the Ctrl+C exit hint is up, not while a notification clip
  occupies the right side.
- Hidden completely (no `0.0`, no placeholder) when there is no reading
  (`SetSessionOutputRate(0)`).
- When the terminal is too narrow to fit both left and the rate-prefixed
  right, the rate yields first and the footer falls back to exactly today's
  layout/truncation (never squeezes existing content to make room for the rate).
- Live updates come from the durable `session_rate_updated` run event; startup,
  session switch, and replay-end re-seed from the store projection
  (`state.RunStore.SessionRate`) unconditionally (a failed read clears the
  value so a previous session's reading cannot linger).

Do NOT compute or round the rate in `pkg/tui`: the engine already rounded it
to one decimal. The TUI only formats `%.1f tok/s`.

## Current state

All excerpts verbatim at commit `5a43e2ca`.

### Footer rendering — `pkg/tui/render.go`

Renderer fields: `composerTokens ComposerTokenStatsByView` is at `render.go:340`
(keep all neighboring fields/comments untouched).

`SetComposerTokenStats` / `ComposerTokenStats` around `:4696`; formatting
`formatComposerTokenStats` around `:4744`; layout `layoutComposerFooter` around
`:4762`:

```go
func layoutComposerFooter(left, right string, maxWidth int) string {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if maxWidth <= 0 {
		return ""
	}
	if right == "" {
		return runewidth.Truncate(left, maxWidth, "…")
	}
	if left == "" {
		return runewidth.Truncate(right, maxWidth, "…")
	}
	leftWidth := runewidth.StringWidth(left)
	rightWidth := runewidth.StringWidth(right)
	if leftWidth+3+rightWidth <= maxWidth {
		return left + strings.Repeat(" ", maxWidth-leftWidth-rightWidth) + right
	}
	if rightWidth+3 >= maxWidth {
		return runewidth.Truncate(right, maxWidth, "…")
	}
	return runewidth.Truncate(left, maxWidth-rightWidth-1, "…") + " " + right
}
```

`render.go` already imports `"math"`, `"fmt"`, `runewidth` (uses
`runewidth.StringWidth`/`Truncate`), `strings`.

### Footer composition — `pkg/tui/reducer.go`

`composerFooterText` at `reducer.go:4675` (calls `text, _ := r.composerFooterLine(termWidth)`);
`composerFooterLine` at `reducer.go:4694` now returns `(text string, tokens footerTokens)` where
`type footerTokens struct { peerStart, peerEnd int; peerShown bool; memoriesStart, memoriesEnd int; memoriesShown bool }`:

```go
func (r *Renderer) composerFooterLine(termWidth int) (text string, tokens footerTokens) {
	left, right := r.composerFooterSidesLocked()
	if r.ctrlCExitHint {
		left = ctrlCExitHintText
	}
	if left == "" {
		left = " "
	}
	footerMaxWidth := termWidth - sharedBlockFooterTruncateExtraRoom
	if footerMaxWidth > 0 {
		if clip := r.clipNotificationText(); clip != "" {
			right = clip
		}
		left = layoutComposerFooter(left, right, footerMaxWidth)
	}
	tokens.peerStart, tokens.peerEnd, tokens.peerShown = footerPeerToken(left)
	tokens.memoriesStart, tokens.memoriesEnd, tokens.memoriesShown = footerMemoriesToken(left)
	return left, tokens
}
```

Do NOT change this function's signature or the `footerTokens` assignments — Step 2 only replaces
the inside of `if footerMaxWidth > 0` and leaves `tokens.*` lines and `return left, tokens` untouched.

`composerFooterSidesLocked` (around `:4790`) returns subagent view
(`r.subagentFooterLeftLocked(view)`, `formatComposerTokenStats(r.composerTokens.get(view))`)
or conversation view (`joinFooterSegments(lead, r.footer.Model, effortFooterLabel(...),
memoryRecallFooterSegment(r.memoryRecall), peerTreeFooterSegment(r.peerCount))`,
`formatComposerTokenStats(r.composerTokens.get(""))`). Neither function is otherwise modified.

`EventResult` at `reducer.go:236-250`:

```go
type EventResult struct {
	Frames                []Frame
	WorkedStatus          string
	SwitchSessionID       string
	RequestPicker         *turn.Picker
	RequestSessionSelect  bool
	RequestPermissionMgmt bool
	RequestSkillSelect    bool
	QuitRequested         bool
	ComposerTokenStats    *ComposerTokenStats
	// ComposerTokenStatsAgent names the view the budget belongs to ("" for the
	// conversation's own, a roster key for a subagent's). The caller routes
	// the stats to that view's footer.
	ComposerTokenStatsAgent string
}
```

Reducer case for the sibling message at `reducer.go:1971-1975`:

```go
	case TokenBudgetUpdatedMsg:
		// A budget tagged with an agent is that subagent's own gauge; it
		// belongs to that subagent's view footer, never to the conversation's.
		stats := composerTokenStatsFromBudget(m)
		return EventResult{ComposerTokenStats: &stats, ComposerTokenStatsAgent: strings.TrimSpace(m.AgentID)}
```

### Notifications — `pkg/tui/notify.go`

`TokenBudgetUpdatedMsg` at `:464-474`. `publishRunEvent` persists every
non-push-only event (`:974-998`) and then switches on `evt.Type` (`:1007`);
budget case at `:1137-1144`:

```go
	case event.CompactEventBudgetUpdated:
		// A per-agent context budget (it carries the roster key) routes to
		// that subagent's own footer. The engine's turn-end primary record
		// (no agent id) refreshes the conversation's.
		var p event.TokenBudgetUpdatedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, tokenBudgetMsgFromPayload(p))
		}
```

`Session` interface at `notify.go:2018-2036` (contains `SurfaceContextOccupancy`
and `SurfaceComposerTokenStats`).

### ChatSession surface — `pkg/tui/chat_turn.go`, `chat_session.go`

`SurfaceComposerTokenStats` at `chat_turn.go:2102-2114`; `runSvc()` at
`chat_session.go:1485-1491` returns `d.RunRT` (`*state.RunStore`).
`commands.go:174-179` (replay end) seeds the footer:

```go
	activeTurns, activeErr := c.session.SurfaceActiveContextMessages(context.Background(), sid)
	if activeErr != nil {
		c.renderer.PrintError(fmt.Errorf("failed to load active session context: %w", activeErr))
	} else if stats := c.session.SurfaceComposerTokenStats(sid, state.TokenCountFromLastAPIResponse(activeTurns)); stats.Active {
		c.renderer.SetComposerTokenStats("", stats)
	}
```

### Main loop seeding & message handling — `pkg/tui/run.go`

- Startup seed `:152`: `renderer.SetComposerTokenStats("", measuredComposerTokenStats(opts.Session, initialSessionID))`
- Helper `:1370-1379`:

```go
func measuredComposerTokenStats(session Session, sessionID string) ComposerTokenStats {
	if session == nil {
		return ComposerTokenStats{}
	}
	usage, ok := session.SurfaceContextOccupancy(sessionID)
	if !ok {
		return ComposerTokenStats{}
	}
	return session.SurfaceComposerTokenStats(sessionID, usage)
}
```

- Switch-session seed `run.go:2403`: `renderer.SetComposerTokenStats("", measuredComposerTokenStats(state.session, state.sessionID))` (inside `if renderer != nil` in the session-switch helper).
- Main loop: `run.go:417` `ev := reducer.Reduce(m)`; `ComposerTokenStats` applied at `:519-531`:

```go
		if ev.ComposerTokenStats != nil {
			stats := *ev.ComposerTokenStats
			if view := strings.TrimSpace(ev.ComposerTokenStatsAgent); view != "" {
				renderer.SetComposerTokenStats(view, stats)
			} else {
				snap := tracker.SnapshotSession()
				stats.InputTokens = snap.InputTokens
				stats.OutputTokens = snap.OutputTokens
				renderer.SetComposerTokenStats("", stats)
			}
		}
```

  The loop repaints the composer after each message (`renderComposerWithState(renderer, &state)` later in the loop); setting renderer state is enough.

### Tests to copy

- Footer layout tests: `pkg/tui/input_events_test.go:5357-5457` (`NewRenderer(nil, nil)`, `SetComposerFooter`, `SetComposerTokenStats`, `setActiveViewLocked`, `stripANSI(r.composerFooterText(width))`, `displayLineWidth`).
- Real-store fixture: `pkg/tui/run_test.go:4118-4140` (`statepkg.OpenStateForTest`, `statepkg.NewSessionStore`, `&statepkg.RunStore{DB: db}`, `sessionEnv{SessStore: store, Runner: runner}.session()`).
- Notify capture: `pkg/tui/chat_surface_test.go:575-590` (`newSurfaceTestSession(t)`, `s.PrependUINotify(func(msg any) { ... })`).
- Replay test for session-rate seeding: add a focused test near the replay tests in `pkg/tui/commands_test.go` if present; otherwise test `replaySession` via `commandController` the same way the existing `SurfaceComposerTokenStats` replay test does.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0 |
| Focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'SessionOutputRate|SessionRate|ComposerFooter|SubagentFooter' -count=1` | ok |
| Full package | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

## Scope

**In scope**:
- `pkg/tui/render.go`, `pkg/tui/reducer.go`, `pkg/tui/notify.go`,
  `pkg/tui/run.go`, `pkg/tui/commands.go`, `pkg/tui/chat_turn.go`
- TUI tests (`pkg/tui/*_test.go`)

**Out of scope**:
- Any engine (`pkg/state`, `pkg/event`, `pkg/run`, `pkg/process`) change —
  plan 594 owns those; `pkg/tui` only consumes `event.RunEventSessionRate`,
  `event.SessionRatePayload`, and `(*state.RunStore).SessionRate`.
- Web / VS Code surfaces (plans 596, 597).
- TUI subagent view footer, click regions, Enter bindings, `/status`, Overview
  cards.
- Any rate computation/rounding beyond `fmt.Sprintf("%.1f tok/s", rate)`.

## Steps

### Step 1: Renderer state and formatting (`pkg/tui/render.go`)

1. Add a field next to `composerTokens` (`render.go:340`):

```go
	// sessionOutputRate is the current conversation's output rate in tok/s as
	// the engine rounded it. Zero when there is no reading; the footer then
	// shows no rate at all.
	sessionOutputRate float64
```

2. Add accessors next to `SetComposerTokenStats`/`ComposerTokenStats`
   (`render.go`, around `:4696`), same locking/nil-safety shape:

```go
// SetSessionOutputRate updates the conversation footer's output-rate readout.
// Zero or negative clears it: the footer then shows nothing for the rate.
func (r *Renderer) SetSessionOutputRate(rate float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.sessionOutputRate = rate
	r.mu.Unlock()
}

// SessionOutputRate returns the conversation footer's current output-rate reading.
func (r *Renderer) SessionOutputRate() float64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionOutputRate
}
```

3. Add a formatter next to `formatComposerTokenStats` (`render.go`, around `:4744`):

```go
// formatSessionOutputRate renders the engine's rounded reading. Anything that
// is not a positive finite number has no reading and renders nothing: no
// "0.0", no placeholder.
func formatSessionOutputRate(rate float64) string {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f tok/s", rate)
}
```

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` → exit 0.

### Step 2: Footer composition with yield-first width rule (`pkg/tui/reducer.go`)

Edit `composerFooterLine` (`reducer.go:4694`) as follows — only inside the
`if footerMaxWidth > 0` block, after the clip check:

```go
	footerMaxWidth := termWidth - sharedBlockFooterTruncateExtraRoom
	if footerMaxWidth > 0 {
		if clip := r.clipNotificationText(); clip != "" {
			right = clip
		} else if rate := formatSessionOutputRate(r.sessionOutputRate); rate != "" &&
			strings.TrimSpace(r.activeView) == "" && !r.ctrlCExitHint {
			leftTrimmed := strings.TrimSpace(left)
			combined := rate
			if rightTrimmed := strings.TrimSpace(right); rightTrimmed != "" {
				combined = rate + "  " + rightTrimmed
			}
			if leftTrimmed == "" || runewidth.StringWidth(leftTrimmed)+3+runewidth.StringWidth(combined) <= footerMaxWidth {
				right = combined
			}
		}
		left = layoutComposerFooter(left, right, footerMaxWidth)
	}
```

Rules encoded (do not deviate):

- `combined` uses **two spaces** between rate and the existing right half
  (`18.4 tok/s  94%/1M`), never a middle dot.
- Adopted only when the left half is effectively empty OR the whole line fits
  (`left + 3 + right <= footerMaxWidth`, the same threshold
  `layoutComposerFooter` uses in its `if leftWidth+3+rightWidth <= maxWidth` branch); otherwise `right` stays exactly as
  before, so the rate yields first and truncation is byte-for-byte today's.
- Not shown in a subagent view (`activeView != ""`), not under the Ctrl+C exit
  hint, not under a notification clip.
- `layoutComposerFooter` is unchanged — do not touch it.
- No click region or key handling is added; `footerPeerToken` and the peer
  click geometry are untouched.

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` → exit 0.

### Step 3: Event → message → reducer → renderer

1. `pkg/tui/notify.go`: add the message next to `TokenBudgetUpdatedMsg`
   (`:464-474`):

```go
// SessionRateUpdatedMsg carries the engine's current-session output-rate
// reading (already rounded to one decimal) for the conversation footer.
type SessionRateUpdatedMsg struct {
	RunID string
	Rate  float64
}
```

   Add a case at the end of the `switch evt.Type` in `publishRunEvent` (next to
   the budget case at `:1137-1144`):

```go
	case event.RunEventSessionRate:
		var p event.SessionRatePayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.OutputTokensPerSecond > 0 {
			s.notifyUIForSession(evt.SessionID, SessionRateUpdatedMsg{RunID: evt.RunID, Rate: p.OutputTokensPerSecond})
		}
```

   (`RunEventSessionRate` is not push-only, so the existing persistence block
   at `:974-998` already stores the event once and dedupes replays.)

2. `pkg/tui/reducer.go`: add to `EventResult` (`:236-250`):

```go
	// SessionOutputRate is the current session's output rate in tok/s from a
	// session_rate_updated message; nil when the message carried none.
	SessionOutputRate *float64
```

   Add a case next to `TokenBudgetUpdatedMsg` (`:1971-1975`):

```go
	case SessionRateUpdatedMsg:
		if !(m.Rate > 0) {
			return EventResult{}
		}
		rate := m.Rate
		return EventResult{SessionOutputRate: &rate}
```

3. `pkg/tui/run.go`: in the main loop right after the `ComposerTokenStats`
   block (`if ev.ComposerTokenStats != nil {` around `:522`), add:

```go
		if ev.SessionOutputRate != nil {
			renderer.SetSessionOutputRate(*ev.SessionOutputRate)
		}
```

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` → exit 0.

### Step 4: Store projection for seeding (`chat_turn.go`, `run.go`, `commands.go`)

1. `pkg/tui/chat_turn.go` (next to `SurfaceComposerTokenStats` around `:2105`):

```go
// SurfaceSessionOutputRate reads the conversation's current output rate from
// the engine's projection — the same reading the live session_rate_updated
// event carries. ok is false when the session has no measured rate.
func (s *ChatSession) SurfaceSessionOutputRate(sessionID string) (float64, bool) {
	if s == nil {
		return 0, false
	}
	svc := s.runSvc()
	if svc == nil {
		return 0, false
	}
	rate, ok := svc.SessionRate(context.Background(), sessionID)
	if !ok {
		return 0, false
	}
	return rate.OutputTokensPerSecond, true
}
```

   (`runSvc()` returns `*state.RunStore`; method `(*state.RunStore).SessionRate` is added in
   `pkg/state/session_rate.go` by plan 594. No new import needed: `context` is already
   imported in `chat_turn.go`.)

2. `pkg/tui/run.go`, next to `measuredComposerTokenStats` (around `:1373`):

```go
// measuredSessionOutputRate reads the engine's output-rate projection for the
// conversation as the store holds it. Zero when there is no reading or the
// read fails: callers write it unconditionally so a failed read clears the
// previous conversation's rate rather than leaving it on screen. Uses an
// optional interface so test and embedder sessions without the method stay
// valid.
func measuredSessionOutputRate(session Session, sessionID string) float64 {
	if session == nil {
		return 0
	}
	reader, ok := session.(interface {
		SurfaceSessionOutputRate(string) (float64, bool)
	})
	if !ok {
		return 0
	}
	rate, ok := reader.SurfaceSessionOutputRate(sessionID)
	if !ok || !(rate > 0) {
		return 0
	}
	return rate
}
```

3. Seed unconditionally at the three lifecycle points:

   - `run.go:152`, right after `renderer.SetComposerTokenStats("", ...)`:

     ```go
     renderer.SetSessionOutputRate(measuredSessionOutputRate(opts.Session, initialSessionID))
     ```

   - `run.go` session-switch helper (`renderer.SetComposerTokenStats("", measuredComposerTokenStats(state.session, state.sessionID))`, around `:2406`), right after that `SetComposerTokenStats` line:

     ```go
     renderer.SetSessionOutputRate(measuredSessionOutputRate(state.session, state.sessionID))
     ```

   - `commands.go` `replaySession`, after the `SetComposerTokenStats` block
     (`if activeErr != nil { ... } else if stats := ... { c.renderer.SetComposerTokenStats("", stats) }`, `PrintError` around `:180`) and before `if note != nil {`:

     ```go
     c.renderer.SetSessionOutputRate(measuredSessionOutputRate(c.session, sid))
     ```

     Unconditional (even when replaying an old session with no rate events: it
     writes 0, which hides the readout).

**Verify**: `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0.

### Step 5: Tests

Add tests (new file `pkg/tui/session_rate_test.go` is fine; existing files
work too):

1. Footer rendering (`NewRenderer(nil, nil)` pattern, existing footer tests around `input_events_test.go:5337-5460`):
   - `SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})`,
     `SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 94, ContextWindow: 1000000})`,
     `SetSessionOutputRate(18.4)`.
   - At width 140: `stripANSI(r.composerFooterText(140))` contains
     `18.4 tok/s  94%/1M` (exactly two spaces), does not contain `·`, and the
     left half still contains the model and effort.
   - `SetSessionOutputRate(0)` → footer equals the pre-rate footer (no
     `tok/s`, no `0.0`).
   - Subagent view: `setActiveViewLocked("subagent-...")` with a spawn → footer
     contains no `tok/s`.
   - Ctrl+C exit hint: set `r.ctrlCExitHint = true` (as existing footer tests do)
     → no `tok/s`.
   - Narrow width: pick a width where left + 3 + combined right exceeds
     `footerMaxWidth` (e.g. very small `termWidth`, or long model label at
     width 60) and assert the footer has no `tok/s` and matches the layout
     computed with the rate absent (same truncation behavior).
   - Notification clip: cover with whichever existing test helper sets a clip
     (`clipNotificationText` source); assert the clip text is shown with no
     `tok/s`.
2. Reducer: `(&Reducer{}).Reduce(SessionRateUpdatedMsg{RunID: "r1", Rate: 18.4})`
   → `EventResult.SessionOutputRate != nil && *... == 18.4`; rate `0` or
   `-1` → `SessionOutputRate == nil`.
3. Notify: follow `run_test.go:505-515`
   (`s := &ChatSession{cards: testStepCards}; s.PrependUINotify(...)`) and call
   `s.publishRunEvent(context.Background(), event.NewRunEvent("evt-rate", "run-1", "session-1", event.RunEventSessionRate, event.SessionRatePayload{CompletionTokens: 100, LLMMs: 5435, OutputTokensPerSecond: 18.4}, time.Now()))`.
   Assert one `SessionRateUpdatedMsg` with `Rate == 18.4`; a payload with
   `output_tokens_per_second: 0` produces none.
4. Store seeding: real-store fixture like `run_test.go` (`statepkg.OpenStateForTest` around `:4125` and `sessionEnv{...RunSvc: runSvc...}` around `:904`), with the
   run store wired through `sessionEnv.RunSvc` (see
   `chat_session_test.go:1595-1606` and `:1648-1656`, which sets
   `env.Deps.RunRT = e.RunSvc`):
   - `sessionEnv{SessStore: store, RunSvc: &statepkg.RunStore{DB: db}}.session()`
     → create a run via the run store and insert two settled
     `state.LLMAttempt` rows for it (`InsertLLMAttempt`, see
     `pkg/state/llm_attempts.go`) with output tokens and elapsed/LLM ms such
     that the rounded rate is e.g. 18.4 (e.g. 921 tokens over 50062 ms rounds
     to 18.4; verify with `state.OutputTokensPerSecond`); assert
     `s.SurfaceSessionOutputRate(sid)` returns `(18.4, true)`;
     `measuredSessionOutputRate(s, sid) == 18.4`.
   - Unknown/empty session → `(0, false)` and `measuredSessionOutputRate == 0`.
   - `measuredSessionOutputRate(nil, ...)` == 0; a `fakeSession` (no method) == 0.
5. Replay seeding: use the existing replay test harness in `pkg/tui`
   (`commandController` + `replaySession`) with a session whose store has a
   measured rate; assert after `replaySession` `renderer.SessionOutputRate()` is
   the projected value, and a session with no rate events/attempts resets it to
   0 (prime the renderer with a stale value first).

**Verify** (final):
```
gofmt -l cmd pkg third_party plugins
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'SessionOutputRate|SessionRate|ComposerFooter|SubagentFooter' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```
All exit 0; gofmt no output.

## Test plan

See Step 5. The key regression surface is the existing footer geometry tests
(`pkg/tui/input_events_test.go` around `:5357-5457`) and the subagent footer
tests — they must pass unchanged. The new tests pin: no-reading hidden,
two-space composition, subagent/clip/Ctrl+C exclusion, yield-first narrow
width, reducer/notify mapping, store seeding, and stale-clearing on replay.

## Done criteria

- [ ] Conversation footer shows `<rate> tok/s  94%/1M` (two spaces) only when
      the engine rate is > 0; otherwise the footer is byte-identical to today.
- [ ] Not shown in subagent view, under Ctrl+C exit hint, or under a
      notification clip.
- [ ] Narrow width drops the rate before truncating existing left/right
      content; `layoutComposerFooter` unchanged.
- [ ] No click region, Enter binding, or new menu.
- [ ] Live update via `event.RunEventSessionRate` → `SessionRateUpdatedMsg` →
      `EventResult.SessionOutputRate` → `renderer.SetSessionOutputRate`.
- [ ] Startup, session switch, and replay-end re-seed from the
      `(*state.RunStore).SessionRate` projection (`SurfaceSessionOutputRate`) unconditionally (failure clears to 0).
- [ ] `gofmt` empty, vet exit 0, focused/full TUI tests and architecture tests
      pass; no files outside Scope modified.

## STOP conditions

- `event.RunEventSessionRate` or `event.SessionRatePayload` (plan 594) is not
  present in `pkg/event` → STOP and report; do not define them in `pkg/tui`.
- `run.SessionRate` (plan 594) is not present in `pkg/run` → STOP and report.
- `pkg/tui` cannot import `pkg/run` or `pkg/state` without an import cycle
  (it already imports both; if a new cycle appears, report it).
- The footer's left/right composition is constructed elsewhere too (grep
  `composerFooterSidesLocked` and `composerFooterText` callers) and the rate
  rule cannot be applied in `composerFooterLine` alone without duplicating it
  → report the call sites.
- A test asserts the exact footer string for the conversation view with both
  model and token stats at wide width and would now fail because the rate is 0
  in that test — that is fine (rate 0 renders nothing); only STOP if a test
  fails for another reason.

## Maintenance notes

- The rate readout stays zero/absent for old sessions (owner ruling: no
  backfill). Do not add migration or recomputation-on-display.
- If footer segments change order (e.g. new right-half item), keep the rate as
  the first segment of the right half, joined by two spaces, and update the
  narrow-width test with it.
- Subagent views intentionally never show the session rate; per-subagent rates
  are out of scope.

## Implementation Status

- **最终落地状态：DONE（已合入 dev）**：owner 授权后 rebase 到 `9175d91f` 的提交 **`66f7898938e2451dda47c0b4d86f5491b9427b1c`** 已 `git merge --ff-only` 落 dev（与 594 的 `fe54c199` 同链一次 ff-only 落入），未 push。worktree `session-tps-595` 与 branch `session-tps-595` 均已删除。

- **Verdict**: APPROVE（2026-12-28 tech lead 在 worktree 亲跑复核，0 修订轮）→ owner 授权「595 评审通过后全部合并回 dev，清理 worktree 和分支」→ 已 `rebase` 到 dev `9175d91f` 并 `git merge --ff-only` 合入 dev。
- **原执行 worktree / branch**: `.worktrees/session-tps-595` / `session-tps-595`（从 594 原提交 `79bed8b3` 切出；执行提交 `cd5666c23d3277541bad733c24a33ea0c40f36a3`）。
- **合入 dev 的提交 SHA（rebase 到 dev `9175d91f` 后）**：见 `fe54c199`（594 对应 rebase 后提交）与本计划 595 的提交（`66f78989...`，完整 SHA 见最终合并报告/README 行）。
- **Files changed**（相对 594 `BASE = 79bed8b33759781a3af2e95df7dc467eccfb8bde`，10 个文件全在 Scope，+368/−2）：
  - 源文件 6 个：`pkg/tui/render.go`（`sessionOutputRate` 字段、`SetSessionOutputRate`/`SessionOutputRate` nil 安全锁保护存取、`formatSessionOutputRate` 仅输出 `%.1f tok/s` 拒非正/NaN/Inf）、`pkg/tui/reducer.go`（`composerFooterLine` 仅在 `if footerMaxWidth > 0` 内加 `else if` 拼接两空格 + 宽限判定，`layoutComposerFooter` 与 `footerTokens` 签名/字段不动；`EventResult.SessionOutputRate` 与 `SessionRateUpdatedMsg` case）、`pkg/tui/notify.go`（`SessionRateUpdatedMsg` 与 `event.RunEventSessionRate` unmarshal 后 `>0` 才 `notifyUIForSession`）、`pkg/tui/run.go`（live `ev.SessionOutputRate` 应用 + `measuredSessionOutputRate` 可选接口投影读取 + 启动/切换会话无条件播种）、`pkg/tui/commands.go`（`replaySession` 的 `SetComposerTokenStats` 分支后无条件 `SetSessionOutputRate`）、`pkg/tui/chat_turn.go`（`SurfaceSessionOutputRate` 调 `svc.SessionRate`）。
  - 测试 4 个（均为既有配对测试文件）：`reducer_test.go`（footer 9 子测试 + reducer 测试）、`notify_test.go`（publishRunEvent 消息投递与 0 不发）、`chat_turn_test.go`（真实库 store 播种与可选接口各分支）、`commands_test.go`（真实 `replaySession` 播种与陈旧值清零）。
- **Tech lead 亲跑结果（在 worktree，scratch `FOREBRAIN_HOME`、`PKG_CONFIG_PATH` 克隆 pdfium）**：
  - `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./pkg/tui` rc=0；`./pkg/architecture` `ok`（4.7s）。
  - 新测试 `-v` 具名：5 个顶层测试 + 9 个子测试全部 `--- PASS`（`TestSurfaceSessionOutputRateStoreSeeding`、`TestSessionOutputRateReplaySeeding`、`TestSessionOutputRatePublishRunEvent`、`TestSessionOutputRateComposerFooter`（9 子测试）、`TestSessionOutputRateReducer`），确认非零测试假绿。
  - 聚焦 `SessionOutputRate|SessionRate|ComposerFooter|SubagentFooter` `ok`；全量 `./pkg/tui` `ok`（**240.396s**，exit 0）。测试后 `git status --porcelain` 干净。
- **Accepted documented deviations（按 merit 核准）**：
  - 测试未放新文件 `session_rate_test.go`：会触发 `pkg/architecture` `TestTestFilesCorrespondToProductionFiles`（无同名 `pkg/tui/session_rate.go`），而新增源文件出 Scope；改放同名配对的 4 个既有 `*_test.go`（Scope 明确允许 `pkg/tui/*_test.go`），`architecture` 亲跑通过。
  - 回放测试给 session B 也写入 transcript 行：`replaySession` 在会话消息与事件同时为空时于 `commands.go:136` 提前返回（早于播种行），补一行 transcript 使无读数分支真实走到无条件播种并验证把预置的 `77.7` 清零为 `0`（测试意图成立且真实执行路径）。
