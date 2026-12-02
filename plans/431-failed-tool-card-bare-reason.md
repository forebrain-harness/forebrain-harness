# 431 — Failed tool cards show the bare reason on every surface, replay included; the model reads the tool name once

**Status**: **DONE, MERGED into dev** (`b11ae562`, owner 2026-12-02: 「合并回主树dev分支，再删除worktree和同名分支」). Executed in `.worktrees/exec-431-failed-card-bare-reason` (base `a8f15653`; the nine in-scope files are content-identical to `02d773a0`), verdict **APPROVE**, then rebased onto dev `30d0bc27` and fast-forwarded; the worktree and its branch are removed.
**Priority / size / risk**: P2 / S / LOW
**Baseline**: dev `02d773a0` (2026-12-02, plan 425 merged into dev at this commit)
**Planned at**: 2026-12-02 by an `audit`/`plan` session (read-only; the only files it wrote are this plan and its row in `plans/README.md`). Cold-read by a fresh-context reviewer the same day; its findings are folded in (§12). Amended the same day with D4 on the owner's word (below).

**Owner's words (2026-12-02, with a terminal screenshot)**:

```
✗ Could not send a message to forebrain-harness-70 0.4s
  └ tool peer_send: No agent named "forebrain-harness-70". Run peer_list to see who is reachable.
```

「全面评审forebrain harness 所有工具调用的失败消息卡的output区域文案，删掉所有的"tool 工具名:"前缀，web端、vscode插件端同类问题必须本期一并修复」

Follow-up the same day, after asking whether dropping the prefix **on the model side too** hurts the model's understanding or task execution (answer: no — §2.7): 「加进 431」.

## Binding rulings

| # | Ruling | Where it comes from |
|---|---|---|
| R1 | **Every** failed tool card, on every surface, shows the bare reason: the `tool <name>: ` prefix is stripped from the user-facing text. | [425](425-tool-card-wording-skill-publish.md) R3 (owner 2026-12-02) |
| R2 | A card body never repeats an identity its header already states; no tool internal names in user-facing sentences. | approval-card copy rule (owner 2026-10-20: 「不出现工具内部名」; 「别处已经表达过的不要重复」) |
| R3 | **The model-facing text drops the inner `tool <name>: ` too**; the outer `Error executing tool '<name>':` wrapper stays, so the model still reads the tool name once. Supersedes 425 R3's 「模型侧不动」. | owner 2026-12-02: 「模型侧文本去掉 tool x:」 → 「加进 431」 |

## 1. Why — reproduced

The owner's screenshot is a **live** terminal card drawn by a binary from before 425 merged (pre-merge `1908ee04`): a `-overlay` probe (no file added to the tree) feeding the engine's then-wrapped error through the shared formatter and the terminal's own renderer printed exactly the two lines above.

On the baseline `02d773a0` the live card is already bare on all three surfaces (425 D1 is generic — `pkg/run/orchestration_llm_test.go` `TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason` uses an ordinary tool `explode`). What still shows the prefix or names the tool in a failure text:

1. **Terminal replay of a row persisted before 425 D1, on two cards.** The stored display body keeps the model's prefix inside its fence. The terminal strips the envelope heading and nothing else:
   - the ordinary tool card (`renderCompactFrame`) prints `└ tool peer_send: …` again;
   - a `subagent_*` call's **fanout card** keeps the same text as its call-error line under the header (`reducer.go:1067` → `fanoutDrawnCallError` → `renderFanout`), so a replayed failed dispatch reads `tool subagent_send: …`.

   The web and the VS Code webview reload the same rows clean (425 D2, `pkg/gateway/api_extra.go:2484-2488`). Probes on the baseline, through the terminal's own functions:

   ```
   replayToolMessage + renderToolCardFrame:
       ✗ Could not send a message to forebrain-harness-70 0.1s
         └ tool peer_send: No agent named "forebrain-harness-70". Run
           peer_list to see who is reachable.
   applySubagentCallCompletion + fanoutDrawnCallError:
       tool subagent_send: No agent named "forebrain-harness-70". Run peer_list to see who is reachable.
   --- FAIL
   ```

   Planning-time evidence only — the probe files are not in the repo and you do not need them: Step 0.5 writes both scenarios as permanent tests, and Step 0 tells you how to see them red on the untouched baseline first if you want to. For the record, each probe was a `_test.go` kept under `$TMPDIR` and mapped into the package with Go's `-overlay` (`{"Replace": {"<worktree>/pkg/tui/zz_repro_test.go": "<the file>"}}`), so the tree stayed clean:
   `FOREBRAIN_HOME="$(mktemp -d)" PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 go test -tags fts5 -overlay <overlay.json> ./pkg/tui -run '^TestRepro' -count=1 -v`

2. **One engine sentence opens a failure text with the tool's own name and is not a `toolHandlerError`**, so 425 D1 never bares it: `pkg/run/orchestration_llm.go:2280` (`tool <name> raised too many approval gates in one call`, the approval-resume loop's last resort). The card body under a header that already names the call starts with `tool <name> raised …`.

3. **The model reads the tool name twice** in every failed call: `Error executing tool 'peer_send': tool peer_send: No agent named …` (`toolResultMessage` `:2574` wraps what `toolHandlerError.Error()` `:2495` already prefixed). The inner prefix carries nothing the outer wrapper and the protocol do not carry (§2.7).

4. **No test on any surface pins the owner's exact scenario end to end** (`peer_send` → `No agent named …` on the card body). The terminal has a table test for the envelope strip but no card-level test, no replay test and no fanout test; the web has a `toContain('no agent named')` assertion; the VS Code webview test only checks a `status` prop.

Cost: every session recorded before 2026-12-02 reads wrong on the terminal for as long as it is reopened; the three surfaces disagree about the same row; every failed call spends the tool name twice on the model. Value after the plan: one sentence, the same on live and replay, terminal, web and VS Code, and once on the model.

## 2. Current state (verbatim, `02d773a0`)

### 2.1 Engine — the producer

`pkg/run/orchestration_llm.go`:

```go
// 2379-2383 (inside executeOneToolCall, after executeToolHandler returned err)
// A call the run's own context stopped ended early; it did not fail.
// executeToolHandler wraps the handler's error with %w, so the stop is
// still reachable through errors.Is. A deadline is a timeout, not a
// stop, and stays a failure.
Canceled: errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded),

// 2485-2497 (425 D1)
type toolHandlerError struct { name string; err error }
func (e *toolHandlerError) Error() string { return "tool " + e.name + ": " + e.err.Error() }
func (e *toolHandlerError) Unwrap() error { return e.err }

// 2499-2510
func executeToolHandler(ctx context.Context, toolMap map[string]*llm.Tool, call llm.ToolCall) (any, []llm.ContentPart, llm.ExecutionTiming, error) {
	name := strings.TrimSpace(call.Function.Name)
	tool := toolMap[name]
	if tool == nil {
		return nil, nil, llm.ExecutionTiming{}, fmt.Errorf("unknown tool %q", name)
	}
	execution, err := tool.Execute(ctx, call.Function.Arguments)
	if err != nil {
		return execution.Result, nil, execution.Timing, &toolHandlerError{name: name, err: err}
	}
	return execution.Result, toolResultContentParts(execution.Result), execution.Timing, nil
}

// 2574 (toolResultMessage): the model's sentence
text := fmt.Sprintf("Error executing tool '%s': %v", result.call.Function.Name, result.err)

// 2754-2763 (inside toolCompletedPayload): the card's words, bared
var req *tool.RequiresActionError
errText := errorString(err)
// The card's own words, not the model's: a handler failure carries the
// tool's name for the model alone, so the reason the user reads is bare.
var handlerErr *toolHandlerError
if errors.As(err, &handlerErr) {
	errText = handlerErr.err.Error()
}

// 2280 — the approval-resume loop's last resort (NOT a toolHandlerError; the only construction site of
// toolHandlerError is :2507)
return orchestratedToolResult{index: index, call: call, err: fmt.Errorf("tool %s raised too many approval gates in one call", strings.TrimSpace(call.Function.Name))}, false
```

`toolHandlerError` has no reference outside these lines (`grep -rn toolHandlerError pkg --include='*.go'` → `orchestration_llm.go` `:2485` (its doc comment), `:2490`, `:2495`, `:2497`, `:2507`, `:2760-2762` only). The base agent loop's own path (`pkg/agent/agent.go:421`, `:456`) formats the same outer wrapper from the raw error and never had the inner prefix.

### 2.2 Shared envelope

`pkg/tool/format.go` `FormatToolStepResult` error branch: `**error** (<tool>)\n\n```\n<evt.Error>\n```` (425 kept it; consumers: the terminal strips the heading, the web never renders it — live uses `error`, reload uses D2 — notification hooks and channels read `DisplayBody` as their message). `FailedToolDisplayReason` (`:237-266`) is its inverse, used by the gateway.

### 2.3 Terminal — live, two card shapes

Ordinary tool card: `pkg/tui/notify.go:621-678` → `Message.Content = rendered.DisplayBody`; `pkg/tui/render.go:2185-2193`:

```go
func (r *Renderer) renderCompactFrame(f Frame, fallbackTitle string, color string) {
	title := strings.TrimSpace(f.Title)
	if title == "" {
		title = strings.TrimSpace(fallbackTitle)
	}
	content := strings.TrimSpace(f.Content)
	if toolStatusFailed(f) {
		content = normalizeFailedToolContent(content)   // :2192
	}
```

Fanout card (a `subagent_*` call): `pkg/tui/reducer.go:1060-1068`:

```go
func (r *Reducer) applySubagentCallCompletion(fs *fanoutState, msg Message) {
	status := strings.TrimSpace(msg.ToolMeta.Status)
	call := msg.ToolMeta.SubagentCall
	switch {
	case strings.EqualFold(status, "canceled"):
		fs.CallStatus = "canceled"
	case strings.EqualFold(status, "failed"):
		fs.CallError = normalizeFailedToolContent(strings.TrimSpace(msg.Content))   // :1067
	}
```

→ `fanoutDrawnCallError` (`reducer.go:1198-1208`) → `renderFanout` (`render.go:5621-5623`) prints each line under the header. `msg.ToolName` is set on both the live message (`notify.go:668`) and the replayed one (`commands.go:2144`).

`render.go:2739-2772` `normalizeFailedToolContent(content string)`: when the content opens with `**error**`, returns the fenced body (or the plain remainder, or the inline detail after `(…)`); a plain error is returned unchanged. **It never looks at `tool <name>: `, and it has exactly two callers: `render.go:2192` and `reducer.go:1067`.** The fold (`foldBlockLines` → `toolBodyLines`) works on `renderCompactFrame`'s output.

### 2.4 Terminal — replay

`pkg/tui/commands.go:2076-2154` `replayToolMessage(turn state.Message, meta tool.ToolMeta, callIndex map[string]replayToolCall, subagentCalls map[string]event.SubagentCall) (Message, string, bool)`: `:2090` reads the stored display part, `:2096` `displayBody = strings.TrimSpace(storedDisplay.Body)` → `Message.Content` → the same two renderers. A row recorded before 425 D1 carries `**error** (peer_send)\n\n```\ntool peer_send: No agent named …\n``` ` with `summary` `failed: tool peer_send: …` (the engine stores `tool.SummarizeToolStep(evt)`, which prefixes `failed: ` for any step with an `Error`) and a `tool_meta_json` carrying `tool_name`, `status: "failed"`, `invocation` and `input`.

### 2.5 Web and VS Code — already bare, live and reload

- Live: `pkg/gateway/server.go:2763-2773` → `gatewayToolCompletedStepData(..., evt.Error, ...)` → `"error": strings.TrimSpace(errText)` (`server.go:473`; `evt.Error` is bare since D1) → `frontend/src/composables/useChatStream.ts:1090-1091` (`output` = `displayBody`, `error` = `payload.error`) → `frontend/src/components/chat/ToolCallCard.vue:169-173` `<ToolOutput :output="step.output ?? ''" :error-text="isSkill ? '' : step.error" />` → `ai-elements-vue/packages/elements/src/tool/ToolOutput.vue:55-58` renders `errorText` alone, verbatim (class `tool-body-error`).
- Reload: `pkg/gateway/api_extra.go:2484-2488` attaches `m.Error` to every failed tool row (envelope inverted, `tool <name>: ` trimmed — generic, pinned by `api_extra_test.go` `TestToolRowFailureCarriesTheBareReason` incl. the pre-D1 row); `toolStepFromRow` maps `row.error`.
- VS Code: `editors/vscode/webview/src/components/ThreadView.vue:93-97` mounts the same `ToolCallCard.vue` (vite alias `@` → `frontend/src`, `vite.config.ts:34`), fed by the same `useChatStream` (`App.vue:363`). No VS Code-specific code path touches the error text.

### 2.6 Tests that exist today

| Test | Pins | Baseline |
|---|---|---|
| `pkg/run/orchestration_llm_test.go:13614` `TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason` | 425 D1: model text `tool explode: boom`, card reason `boom`, a stop survives the wrapper, a gate blanks the reason | PASS |
| `pkg/run/orchestration_llm_test.go:4464` `TestCancelledToolCallReportsTheStopNotAFailure` | a cancelled call's step is `Canceled` and keeps `context canceled` in `Error` | PASS |
| `pkg/gateway/api_extra_test.go` `TestToolRowFailureCarriesTheBareReason` | D2: reload row `error`, incl. pre-D1 `tool shell: …` row | PASS |
| `pkg/tui/chat_session_test.go:19882` `TestNormalizeFailedToolContent` | envelope strip only; 5 rows, no tool name, no prefix case | PASS |
| `pkg/tui/reducer_test.go:2190` `TestFailedDispatchCardSaysWhyOnceOnTheTaskRow` | a fanout card with a prefixed raw call error draws the task row's reason once (not the call error) | PASS; its input keeps a prefixed `Error`, which stays a valid input after D1 |
| `frontend/src/components/chat/ToolCallCard.test.ts:135-149` | failed `peer_send` card: `toContain('no agent named')` | PASS (33 tests in file) |
| `editors/vscode/webview/src/components/ThreadView.test.ts:67-74` | failed call drawn through `ToolCallCard`; checks `status` prop only | PASS (15 tests in file) |

No test reaches `orchestration_llm.go:2280` today (`grep -rn 'approval gates' pkg --include='*_test.go'` → nothing). The only test asserting the engine's wrapped text is `:13638` (`handlerErr.Error() == "tool explode: boom"`); `pkg/tui/commands_test.go:4959` and `pkg/tool/format_test.go:4048` use prefixed strings as **stored-row inputs**, which stay valid.

### 2.7 How a tool result is bound to its call (why the inner prefix is redundant for the model)

- Anthropic: `tool_result` carries `tool_use_id` (`pkg/llm/anthropic/agent_llm.go:28` comment, `:721` `ToolUseID`).
- OpenAI chat compat: the tool message carries `tool_call_id` (`pkg/llm/openai/compat_llm.go:1686`, `:1785`).
- OpenAI Responses: `call_id` (`pkg/llm/openai/responses_llm.go:958`).
- Google Gemini: a `functionResponse` is paired with its `functionCall` **by name** (`pkg/llm/google/agent_llm.go:384-387`, the call-id → name map).
- No adapter degrades a tool result to id-less text; nothing in `cmd`/`pkg` parses the `tool <name>: ` text (the one `TrimPrefix` is the display side, `api_extra.go:2486`); `ToolExecutionError` and `RequiresActionError` are matched by type. Gate and stop detection are typed (`errors.As` / `errors.Is`).
- Reference from another harness on this machine: Claude Code's real transcripts send tool errors as `<tool_use_error>…` with **no tool name at all** (8 samples in `~/.claude/projects`), bound by `tool_use_id` alone.

## 3. Design

### D1. Terminal parity with the web, both card shapes (R1, R2)

`pkg/tui/render.go`: `normalizeFailedToolContent` gains the card's tool name and strips the model's own prefix after the envelope — the exact rule the gateway applies on reload (`api_extra.go:2486`), so a row persisted before 425 D1 reads the same on the terminal as on the web:

```go
// normalizeFailedToolContent turns a failed tool's body into the sentence the
// card shows: the Markdown notification envelope removed, then the model's
// own "tool <name>: " prefix — a row persisted before the executor stopped
// writing one (plan 425 D1) — removed the same way the gateway removes it
// when the web reloads that row (plan 425 D2). A reason that merely begins
// with another tool's prefix is a sentence, and stays.
func normalizeFailedToolContent(toolName, content string) string {
	reason := failedToolEnvelopeBody(content)
	if name := strings.TrimSpace(toolName); name != "" {
		reason = strings.TrimPrefix(reason, "tool "+name+": ")
	}
	return reason
}
```

`failedToolEnvelopeBody` is today's function body unchanged (the five branches). Both callers pass the name the prefix carries:
- `render.go:2192` → `normalizeFailedToolContent(title, content)` (`title` is the frame's tool name for a tool frame — see `:2236` `lowerTitle == "peer_send"`);
- `reducer.go:1067` → `normalizeFailedToolContent(strings.TrimSpace(msg.ToolName), strings.TrimSpace(msg.Content))` — live that is `evt.ToolName`, on replay the stored call name.

Strict name match on purpose: an error whose text legitimately starts with `tool other: …` is left alone, exactly as `api_extra.go:2486` leaves it.

### D2. The approval-gate sentence (`orchestration_llm.go:2280`)

```go
return orchestratedToolResult{index: index, call: call, err: errors.New("raised too many approval gates in one call")}, false
```

Model reading `Error executing tool '<name>': raised too many approval gates in one call` (the name once, from the wrapper); card body `raised too many approval gates in one call` through the existing `toolCompletedPayload` path. Lower case on purpose, like `unknown tool %q` beside it. `errors` is already imported.

### D3. The model reads the tool name once (R3; `executeToolHandler`, `toolCompletedPayload`)

```go
// 2499-2510: the handler's error is returned as it is
execution, err := tool.Execute(ctx, call.Function.Arguments)
if err != nil {
	return execution.Result, nil, execution.Timing, err
}

// 2754-2757: the errors.As(err, &handlerErr) block and its comment go; what remains is
var req *tool.RequiresActionError
errText := errorString(err)
```

- Delete the `toolHandlerError` type (`:2485-2497`); after that `grep -c 'toolHandlerError' pkg/run/orchestration_llm.go` → `0`.
- `toolResultMessage` (`:2574`) is untouched: the model now reads `Error executing tool '<name>': <reason>`.
- The comment at `:2379-2381` becomes: `// executeToolHandler returns the handler's error as it is, so the stop is` / `// still reachable through errors.Is. A deadline is a timeout, not a` — the `Canceled` line does not change.
- `pkg/run/orchestration_llm_test.go`: rewrite `TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason` (`:13614-13674`, same fixtures `explode` / `stopper` / `gate`) as `TestFailedCallNamesTheToolOnceForTheModelAndBaresTheCardReason`: `handlerErr.Error()` must be `boom`; `llm.TextContent(toolResultMessage(orchestratedToolResult{index: 0, call: call("explode"), err: handlerErr}).Parts...)` must be `Error executing tool 'explode': boom`; `toolCompletedPayload(context.Background(), nil, nil, handlerErr, nil)` must return errText `boom`; the stop case keeps `errors.Is(stopErr, context.Canceled)` and adds errText `context canceled`; the gate case is unchanged. Update the comment at `:4478` to `the tool returns the run's context error as it is`. `TestCancelledToolCallReportsTheStopNotAFailure` needs no change (`context canceled` is still in `Error`).

### D4. Tests on all three surfaces pin the owner's scenario

- Terminal, ordinary card, live: body is the bare sentence, no `(peer_send)` heading, no prefix (green on the baseline — it pins the contract D1 must not break).
- Terminal, ordinary card, replay of a pre-D1 row (red on the baseline).
- Terminal, fanout card, replay of a pre-D1 `subagent_send` row (red on the baseline).
- Web: the failed `peer_send` case asserts the error line **is** the reason verbatim and the card text carries neither `tool peer_send:` nor `error (peer_send)`.
- VS Code webview: mounts `ToolCallCard` directly with `open: true` and the same failed step; same assertions. This is the proof the owner asked for that the extension's own build of the shared card shows the bare sentence.

## 4. Out of scope / consequences recorded

- **Model-facing text**: D2 and D3 are the whole change (R3). The outer wrapper `Error executing tool '<name>':` (`toolResultMessage`; `pkg/agent/agent.go:421`) stays. Rows stored before D3 keep the double name in their `content` — data, like the card case; the display strips it (D1 / 425 D2). `pkg/run/subagent_test.go:3895` narrates a past bug with the old string and is left as history.
- **`orchestration_llm.go:1932-1936`** — the parallel-group completion writes `results[index].err.Error()` into the group step's `Error`. After D3 that is the bare reason already. The field is neither drawn nor persisted (`tool_parallel_completed` has no case in `RunEventFromStep` — `pkg/tool/notification.go:142-143` returns false — and the terminal's batch card `notify.go:699-722` carries only the status); no change.
- **`orchestration_llm.go:2988`** (`tool %q not allowed in forked subagent`): a failure text that names the tool in quoted form, reachable only if a tool's registration changes between `canUseTool` (`:2982`) and the call. Outside R1's literal prefix; left as is.
- **The `**error** (<name>)` envelope** in `FormatToolStepResult`: read by notification hooks and channels as their message (`BuildRenderedToolStepNotification` → `Message`), stripped by the terminal, never rendered by the web. A channel-format decision, not a card one.
- **Rows with no display part** (`hasStoredDisplay == false`, `commands.go:2100-2102`): they carry no status of their own — `replayToolMeta` stamps them `completed` (`format.go:2795-2839` via `BuildToolMeta(StepEvent{Kind: completed})`) — and draw as completed cards (the probe's legacy case printed `● Sent a message to forebrain-harness-70` with no body), so they are not failed cards. `replayToolDisplayBody` returning the model-facing content verbatim is a separate decision about pre-display-part rows.
- **Transport labels** `description: "tool <name>"` (`server.go:2744/2770`, `notification.go:109/135`) and `tool %s requires approval` (`server.go:2849`): step `description` is a summary fallback for subagent steps with neither summary nor invocation (`useChatStream.ts:2100`), never a failure body; the approval sentence belongs to the gate, not to a failure card.
- Channel adapters (`pkg/channel`) and the notification hook wording: unchanged except that D2/D3's sentences no longer carry the inner tool name inside the envelope.

## 5. Files to change (the only ones)

- `pkg/tui/render.go` — D1 (function + the `:2192` call site)
- `pkg/tui/reducer.go` — D1 (the `:1067` call site)
- `pkg/tui/chat_session_test.go` — D4 (`TestNormalizeFailedToolContent` table gains a tool-name column and three rows; the live-card test beside it, using `renderToolCardFrame` defined in this file)
- `pkg/tui/commands_test.go` — D4 replay test (beside the other `replay*` tests; models on `TestReplayContinueCardNamesTheSubagentsLastCall`'s row building)
- `pkg/tui/reducer_test.go` — D4 fanout test (beside `TestFailedDispatchCardSaysWhyOnceOnTheTaskRow`)
- `pkg/run/orchestration_llm.go` — D2, D3
- `pkg/run/orchestration_llm_test.go` — D3 (one test rewritten, one comment)
- `frontend/src/components/chat/ToolCallCard.test.ts` — D4 web assertion
- `editors/vscode/webview/src/components/ThreadView.test.ts` — D4 webview test

Test-only on the web and in the extension: their code already shows the bare reason (§2.5); the tests are what prove it and keep it.

## 6. Commands you will need

Run Go commands from the worktree root; the two exports are required (cgo pdfium, scratch home):

```bash
export FOREBRAIN_HOME="$(mktemp -d)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Terminal focused tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestNormalizeFailedToolContent$|^TestFailedToolCardBodyIsTheBareReason$|^TestReplayFailedToolRowReadsTheBareReason$|^TestReplayFailedFanoutCallErrorIsBare$' -count=1 -v` | `--- PASS:` for all four (`TestNormalizeFailedToolContent` with its subtests), final `ok` |
| Engine focused tests (baseline name, Step 0) | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason$' -count=1 -v` | `--- PASS`, `ok` |
| Engine focused tests (after Step 2) | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestFailedCallNamesTheToolOnceForTheModelAndBaresTheCardReason$|^TestCancelledToolCallReportsTheStopNotAFailure$' -count=1 -v` | `--- PASS:` ×2, `ok` |
| Gateway reload test | `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestToolRowFailureCarriesTheBareReason$' -count=1 -v` | `--- PASS`, `ok` (baseline: PASS) |
| Go packages | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool ./pkg/tui ./pkg/gateway -count=1` | four `ok` lines (tui ≈ 3–4 min) |
| Format / vet | `gofmt -l cmd pkg third_party plugins` ; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tui` | gofmt prints nothing; vet silent |
| Web tests | `cd frontend && pnpm exec vitest run src/components/chat/ToolCallCard.test.ts src/composables/useChatStream.test.ts` | `Test Files 2 passed`, `Tests 250 passed` at baseline (same count after — you add assertions to an existing test) |
| Web typecheck | `cd frontend && pnpm typecheck` | exit 0 |
| Webview tests | `cd editors/vscode/webview && pnpm exec vitest run src/components/ThreadView.test.ts` | `Tests 15 passed` at baseline, 16 with your new test |
| Webview typecheck | `cd editors/vscode/webview && pnpm typecheck` | exit 0 |
| D2 + D3 landed | `grep -c 'tool %s raised' pkg/run/orchestration_llm.go` ; `grep -c 'toolHandlerError' pkg/run/orchestration_llm.go` ; `grep -n 'raised too many approval gates' pkg/run/orchestration_llm.go` | `0` ; `0` ; exactly one line, `errors.New("raised too many approval gates in one call")` |
| Wrapper untouched | `git diff 02d773a0 -- pkg/run/orchestration_llm.go \| grep '^[+-].*Error executing'` | no output |
| No other producer | `grep -n '"tool %s' pkg/run/*.go \| grep -v _test.go` | no output |

All rows were run on the baseline while writing this plan (the three Go focused tests PASS; web 250, webview 15; gofmt empty).

## 7. Steps (each ends with a check; the project stays usable between steps)

0. **Drift check and baseline gates** in the worktree (§Git workflow): `git diff --stat 02d773a0 -- <the nine files>` prints nothing (the worktree is created from that commit), compare the §11 excerpts against the live code, then run the baseline engine row, the gateway row, the two vitest rows and `TestNormalizeFailedToolContent` of §6. **Verify**: every row matches its expected result. Any mismatch in a §11 excerpt is STOP 1. Optional, to see the defects on the untouched baseline before writing anything: put the Step 0.5 tests' source in a file **outside** the tree, write `<overlay.json>` = `{"Replace": {"<worktree>/pkg/tui/zz_repro_test.go": "<that file>"}}` (same imports as Step 0.5 lists), and run `go test -tags fts5 -overlay <overlay.json> ./pkg/tui -run '^TestReplay' -count=1 -v` with the two exports of §6 → the two replay tests FAIL with the §1 output. Nothing is added to the tree.
0.5. **Write the three terminal tests first and see the two replay ones red.**
   - `TestFailedToolCardBodyIsTheBareReason` in `pkg/tui/chat_session_test.go`, beside `TestNormalizeFailedToolContent` (its `renderToolCardFrame` helper is `:18450` in this file): a `tool.StepEvent{Kind: event.RunEventToolCompleted, StepID: "call-1", ToolName: "peer_send", Input: map[string]any{"to": "forebrain-harness-70", "message": "hi"}, Error: "No agent named \"forebrain-harness-70\". Run peer_list to see who is reachable.", Duration: 120 * time.Millisecond}` → `rendered, ok := tool.BuildRenderedToolStepNotification("s", "r", "terminal", evt)` (`if !ok { t.Fatal(...) }`) → `Frame{Kind: FrameTool, Title: "peer_send", StepID: "call-1", Content: rendered.DisplayBody, Summary: toolStepSummary(evt), ToolMeta: tool.BuildToolMeta(evt), Duration: evt.Duration}` → `stripANSI(renderToolCardFrame(frame))`. Want: contains `└ No agent named "forebrain-harness-70"`, contains neither `tool peer_send:` nor `(peer_send)`.
   - `TestReplayFailedToolRowReadsTheBareReason` in `pkg/tui/commands_test.go`: `state.Message{RunID: "run-1", Role: "tool", ToolStepID: "call-1", ExecDurationMs: 120, Content: "Error executing tool 'peer_send': tool peer_send: No agent named …", PartsJSON: <parts>}` where `<parts>` is `json.Marshal` of `[]any{map[string]any{"type": "tool_result_meta", "tool_call_id": "call-1"}, map[string]any{"type": "tool_display", "body": "**error** (peer_send)\n\n```\ntool peer_send: No agent named \"forebrain-harness-70\". Run peer_list to see who is reachable.\n```", "summary": "failed: tool peer_send: No agent named \"forebrain-harness-70\". Run peer_list to see who is reachable.", "tool_meta_json": "{\"tool_name\":\"peer_send\",\"status\":\"failed\",\"invocation\":\"forebrain-harness-70\",\"input\":{\"to\":\"forebrain-harness-70\",\"message\":\"hi\"}}"}}` — the shape §2.4 describes a pre-D1 row has; `callIndex := map[string]replayToolCall{"call-1": {name: "peer_send", args: `{"to":"forebrain-harness-70","message":"hi"}`}}`; `msg, name, ok := replayToolMessage(turn, tool.ToolMeta{ToolName: "peer_send"}, callIndex, nil)` → `Frame{Kind: FrameTool, Title: name, StepID: "call-1", Content: msg.Content, Summary: msg.Summary, ToolMeta: msg.ToolMeta, Duration: msg.Duration}` → `stripANSI(renderToolCardFrame(frame))`. Want: the same two assertions (the header then reads `✗ Could not send a message to forebrain-harness-70`).
   - `TestReplayFailedFanoutCallErrorIsBare` in `pkg/tui/reducer_test.go`: `r := &Reducer{}; fs := &fanoutState{}; r.applySubagentCallCompletion(fs, Message{ToolName: "subagent_send", Content: "**error** (subagent_send)\n\n```\ntool subagent_send: No agent named \"x\". Run peer_list to see who is reachable.\n```", ToolMeta: tool.ToolMeta{ToolName: "subagent_send", Status: "failed"}})` → `fanoutDrawnCallError(fs)` must equal `No agent named "x". Run peer_list to see who is reachable.`.
   **Verify**: the terminal focused row of §6 → the two replay tests FAIL with the §1 output (`└ tool peer_send: …` and `tool subagent_send: …`), `TestFailedToolCardBodyIsTheBareReason` and the table test PASS.
1. **D1.** Change `normalizeFailedToolContent` per §3 (rename today's body `failedToolEnvelopeBody`, add the wrapper), update both call sites (`render.go:2192` passes `title`; `reducer.go:1067` passes `strings.TrimSpace(msg.ToolName)`). Extend the `TestNormalizeFailedToolContent` table with a `toolName` column (existing rows: `"shell"`, wants unchanged) and three rows: `{"pre-D1 envelope", "shell", "**error** (shell)\n\n```\ntool shell: context deadline exceeded\n```", "context deadline exceeded"}`, `{"stored fenced text with the prefix", "shell", "tool shell: permission denied", "permission denied"}`, `{"another tool's prefix is a sentence", "shell", "**error** (shell)\n\n```\ntool other: boom\n```", "tool other: boom"}`. **Verify**: the terminal focused row of §6 → all four PASS, subtests included.
2. **D2 + D3** in `pkg/run/orchestration_llm.go` and `pkg/run/orchestration_llm_test.go` per §3 (the `:2280` sentence; delete `toolHandlerError`; `executeToolHandler` returns `err`; drop the `errors.As` block in `toolCompletedPayload`; the `:2379-2381` comment; rewrite the test at `:13614-13674` and the comment at `:4478`). **Verify**: the four engine rows of §6 (`0` / `0` / one `errors.New` line / no `Error executing` diff) ; `grep -n '"tool %s' pkg/run/*.go | grep -v _test.go` → no output; the after-Step-2 engine focused row → `--- PASS` ×2.
3. **Web and webview assertions.** `ToolCallCard.test.ts:135-149`: keep `toContain('no agent named')`, add `expect(failed.find('.tool-body-error').text()).toBe('no agent named "x"')`, `expect(failed.text()).not.toContain('tool peer_send:')`, `expect(failed.text()).not.toContain('error (peer_send)')`. `ThreadView.test.ts`: a new `it('shows a failed call\'s reason verbatim — no tool-name prefix, no error heading', () => { const card = mount(ToolCallCard, { props: { open: true, step: { stepId: 's3', toolName: 'peer_send', summary: 'Could not send a message to x', status: 'failed', error: 'no agent named "x"' } } }); expect(card.find('.tool-body-error').text()).toBe('no agent named "x"'); expect(card.text()).not.toContain('tool peer_send:'); expect(card.text()).not.toContain('error (peer_send)') })` (`mount` and `ToolCallCard` are already imported in this file; the card's two `inject`s have defaults, as the 15 existing cases rely on). **Verify**: the two vitest rows of §6 → pass (webview 16).
4. **Broader gates.** The Go packages row, gofmt/vet row, both typecheck rows of §6. **Verify**: all `ok` / exit 0 / silent.
5. **Real run** with the project's `run-forebrain` skill (load it first; driver `D=.forebrain/skills/run-forebrain/driver.sh`, isolated home by default): `$D start tool '{"name":"peer_send","arguments":{"to":"forebrain-harness-nobody","message":"hi"}}'`, `$D submit 'send it'`, `$D wait 'No agent named' 30`, `$D screen`. **Verify**: the screen shows `✗ Could not send a message to forebrain-harness-nobody` and under it `└ No agent named "forebrain-harness-nobody"`; `$D screen | grep -c 'tool peer_send:'` → `0`. Then `$D db "SELECT content FROM fb_messages WHERE role='tool' ORDER BY created_at DESC LIMIT 1;"` → **Verify** it reads `Error executing tool 'peer_send': No agent named "forebrain-harness-nobody"…` with no inner `tool peer_send: ` (D3 on the model-facing column). Then reopen the recorded session — `RESUME_ID=$($D sid) $D start hang`, wait for the transcript — and read the same card: **Verify** the two lines again (D1 on the ordinary replay path with a row written by the new engine). Rows written *before* D1 cannot be produced by this harness; those are Step 0.5's two replay tests. If the harness cannot script a `peer_send` call, run the `db` query or reopen the session, say so and stop at the unit tests — do not fake the run.

## Git workflow

- Worktree `.worktrees/exec-431-failed-card-bare-reason` on branch `exec-431-failed-card-bare-reason`, created from dev `02d773a0` by the dispatch.
- Commit per step, conventional commits as the repo's log (`git log --oneline -5`: `fix(425): …`, `feat(425): …`), e.g. `fix(431): the terminal replays a failed call's bare reason (D1)`.
- Do NOT push, merge into `dev`, or touch the main worktree; the owner decides the merge after review.

## 8. Working-tree coordination

- Agent `forebrain-harness-2f` executes plans 426–430 in `.worktrees/exec-426-*` (busy at planning time); none of 426–430 edits the nine files above. If your drift check shows otherwise, STOP 1.
- The main worktree carries another session's **uncommitted** edits to `plans/README.md` and `plans/425-tool-card-wording-skill-publish.md`. Not yours: never stage, stash, discard or commit them.

## 9. STOP conditions

Stop and report (do not improvise) if:

1. A §11 excerpt no longer matches the live code (drift), or the nine files carry changes beyond what §11 describes.
2. Step 0.5's replay tests do not fail with the §1 output — the premise of D1 is false; report what the cards printed instead.
3. A step's verification fails twice after a reasonable fix attempt.
4. The fix appears to need touching an out-of-scope file (§4), or a model-facing string other than D2's `:2280` sentence and D3's inner prefix.
5. You find another engine site that writes a failure text starting with the tool's name into a step, beyond the sites named here (`grep -n '"tool %s' pkg/run/*.go | grep -v _test.go` → output) — report it with the line, do not extend the plan.

## 10. Done criteria

- [ ] The §6 terminal focused row → `--- PASS` ×4 (table subtests included); the after-Step-2 engine row → `--- PASS` ×2
- [ ] `grep -c 'tool %s raised' pkg/run/orchestration_llm.go` → `0`; `grep -c 'toolHandlerError' pkg/run/orchestration_llm.go` → `0`; `grep -n 'raised too many approval gates' pkg/run/orchestration_llm.go` → one `errors.New` line; `grep -n '"tool %s' pkg/run/*.go | grep -v _test.go` → no output; `git diff 02d773a0 -- pkg/run/orchestration_llm.go | grep '^[+-].*Error executing'` → no output
- [ ] Go packages row, gofmt, vet → clean; web tests incl. the new assertions pass; `cd frontend && pnpm typecheck` exit 0; webview tests 16 pass; `cd editors/vscode/webview && pnpm typecheck` exit 0
- [ ] `git status --porcelain` in the worktree lists exactly the nine files of §5
- [ ] Step 5's checks recorded in the report — the live card, the stored `content` column, the reopened card (or the harness limitation that blocked them, stated)
- [ ] The row for 431 in `plans/README.md` updated (unless the reviewer maintains the index)

## 11. Content baseline (drift anchors, `02d773a0`)

- `pkg/tui/render.go:2191-2193` — `if toolStatusFailed(f) { content = normalizeFailedToolContent(content) }`
- `pkg/tui/render.go:2739` — `func normalizeFailedToolContent(content string) string {` … `const errorHeading = "**error**"` (`:2741`), returns `body` from `extractAnyFencedBody(remainder)` (`:2752-2754`)
- `pkg/tui/reducer.go:1067` — `fs.CallError = normalizeFailedToolContent(strings.TrimSpace(msg.Content))` (inside `applySubagentCallCompletion`, `:1060`)
- `pkg/tui/chat_session_test.go:19882` — `func TestNormalizeFailedToolContent(t *testing.T) {`, rows `plain error` / `fenced envelope` / `heading with plain remainder` / `unclosed fence` / `inline detail`; `:18450` — `func renderToolCardFrame(f Frame) string {`
- `pkg/tui/reducer_test.go:2190` — `func TestFailedDispatchCardSaysWhyOnceOnTheTaskRow(t *testing.T) {` (the fanout test pattern)
- `pkg/tui/commands.go:2076` — `func replayToolMessage(turn state.Message, meta tool.ToolMeta, callIndex map[string]replayToolCall, subagentCalls map[string]event.SubagentCall) (Message, string, bool) {`; `:2096` — `displayBody = strings.TrimSpace(storedDisplay.Body)`
- `pkg/run/orchestration_llm.go:2280` — `err: fmt.Errorf("tool %s raised too many approval gates in one call", …)`; `:2379-2381` — `// executeToolHandler wraps the handler's error with %w, so the stop is` / `// still reachable through errors.Is. A deadline is a timeout, not a`; `:2490` — `type toolHandlerError struct {`; `:2507` — `return execution.Result, nil, execution.Timing, &toolHandlerError{name: name, err: err}`; `:2574` — `text := fmt.Sprintf("Error executing tool '%s': %v", result.call.Function.Name, result.err)`; `:2757` — `errText := errorString(err)` followed by the `errors.As(err, &handlerErr)` block (`:2760-2763`)
- `pkg/run/orchestration_llm_test.go:4478` — `// error, which executeToolHandler wraps as "tool shell: …".`; `:13614` — `func TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason(t *testing.T) {`; `:13638` — `if got, want := handlerErr.Error(), "tool explode: boom"; got != want {`
- `frontend/src/components/chat/ToolCallCard.test.ts:143` — `error: 'no agent named "x"',`; `:149` — `expect(failed.text()).toContain('no agent named')`
- `editors/vscode/webview/src/components/ThreadView.test.ts:67-74` — `it('draws a failed call through the same card, whose danger colouring is the card\'s own', …)` with `status: 'failed', error: 'boom'`

Line numbers may drift; a mismatch in content is STOP 1, a moved line is not.

## 12. Maintenance notes

- Reviewer: check that `failedToolEnvelopeBody` is byte-for-byte today's function; that both callers (`render.go:2192`, `reducer.go:1067`) pass the name the prefix carries; that `toolResultMessage`'s wrapper line is untouched (`git diff … | grep '^[+-].*Error executing'` → nothing); and that the gate/stop detection still works by type (`TestFailedCallNamesTheToolOnceForTheModelAndBaresTheCardReason` + `TestCancelledToolCallReportsTheStopNotAFailure`). No test reaches `:2280`; the grep rows of §6 are its only check.
- A future adapter that degrades tool results to id-less text would need the tool name in the text; none does today (§2.7). If one appears, put the name in that adapter, not back into every error.
- Future surfaces read a failed call's reason from `StepEvent.Error` / `ToolCallCompletedPayload.Error` (bare since 425 D1, and now for every producer) or from the stored body through `tool.FailedToolDisplayReason` **plus** the same `tool <name>: ` trim — the terminal (D1) and the gateway (`api_extra.go:2486`) now both do; a fourth reader should reuse one of them rather than parse the envelope itself.
- The envelope heading `**error** (<name>)` stays for channels; if the owner ever wants it gone there too, that is a `FormatToolStepResult` change with its own golden tests (`pkg/tool/format_test.go` `**error** (shell)` / `(read_file)` assertions) and a look at every `NotificationHook` consumer.
- Follow-ups explicitly deferred (§4): the parallel-group step's `Error` field (not drawn or persisted), `:2988`'s quoted tool name (practically unreachable), and pre-display-part rows, which draw from their model-facing content verbatim and as completed cards — a decision about legacy rows, not about this prefix.
- Cold read (2026-12-02, fresh-context reviewer, folded in): the second `normalizeFailedToolContent` caller `reducer.go:1067` and the fanout card it feeds; the parallel-group `Error` is not persisted (the first draft claimed it was); the STOP 5 grep needed `grep -v _test.go`; the replay fixture now carries the summary and `input` a real row has. D3 (model-side prefix) was added afterwards on the owner's word; its evidence is §2.7, not a model-behaviour A/B — none was run.

## 13. Execution record (2026-12-02)

**APPROVE, then merged.** Executor: one `general-purpose` subagent in `.worktrees/exec-431-failed-card-bare-reason`, base `a8f15653`; three commits — `7e9f1e95 fix(431): the terminal replays a failed call's bare reason (D1)`, `db8cefda fix(431): a failed call names the tool once for the model (D2, D3)`, `b11ae562 test(431): pin the bare failed reason on the web card and the webview` (their pre-rebase hashes were `5b2dcda7`/`4901cd03`/`b49fa47a`). Diff: nine files, +202/−61, exactly §5; `git status --porcelain` empty.

**Merge (2026-12-02, owner's word).** dev was at `30d0bc27` (plans 432 and 433 already fast-forwarded in by their own session) and no in-scope file differed there from `a8f15653` (`git diff --stat a8f15653..dev -- <nine files>` empty), so the branch was rebased onto `30d0bc27` and `git merge --ff-only` landed it: dev `30d0bc27..b11ae562`. Merged-state gates re-run in the main checkout: `gofmt` empty, `vet ./pkg/run ./pkg/tui` silent, seven packages `ok` (`run` 50.5s, `tool` 33.5s, `tui` 215.4s, `gateway` 21.3s, `skill` 21.2s, `assembly` 3.5s, `memory` 9.6s), web `250 passed` + typecheck 0, webview `16 passed` + typecheck 0. The worktree and the branch of the same name are removed; other sessions' plans WIP was neither committed nor discarded. Not pushed.

**Reviewer's own runs (not the executor's report):**

- Terminal focused row → PASS ×4; `TestNormalizeFailedToolContent` with 8 subtests. Engine focused row → PASS ×2. Gateway reload row → PASS.
- `0` / `0` / one `errors.New("raised too many approval gates in one call")` line / no `"tool %s` producer / no `Error executing` line in the diff.
- `./pkg/run ./pkg/tool ./pkg/tui ./pkg/gateway` → four `ok` (46.7s / 19.9s / 211.1s / 11.1s); `gofmt -l cmd pkg third_party plugins` empty; `vet ./pkg/run ./pkg/tui` silent.
- Web `ToolCallCard.test.ts` + `useChatStream.test.ts` → `Tests 250 passed`; `pnpm typecheck` exit 0. Webview `ThreadView.test.ts` → `Tests 16 passed`; `pnpm typecheck` exit 0.
- **Red-before, independently:** `-overlay` swapped `render.go`, `reducer.go` and `chat_session_test.go` back to their `a8f15653` versions and ran the two new replay tests: both FAIL with §1's text (`replayed card body is not the bare reason: … └ tool peer_send: …` and `drawn call error = "tool subagent_send: …"`). The tests bear the fix; nothing was written to the tree.
- **Real run** (project's `run-forebrain` skill, isolated home/port): live card `✗ Could not send a message to forebrain-harness-nobody` / `└ No agent named "forebrain-harness-nobody". Run peer_list to see who is reachable.`, `grep -c 'tool peer_send:'` → `0`; `fb_messages` model column → `Error executing tool 'peer_send': No agent named …` with no inner prefix (D3 on a real row); after `RESUME_ID=… start hang` the same two lines replay.

**Deviations, all judged on merit and accepted:**

1. Step 0's two vitest baseline rows were not run *before* the edit (the worktree needed `pnpm install` first, later than the Go rows). The after-edit counts match §6's baseline (web 250) and the web/webview diffs touch only test files, so the missing pre-edit run changed nothing.
2. The `toolHandlerError` type deletion left a three-line doc comment on `executeToolHandler` (not spelled out in §3); it states the error is returned as it is and deliberately avoids the literal `Error executing`, so §6's wrapper-untouched grep stays empty.
3. Fresh-worktree prerequisites, expected and gitignored: symlinks to the main tree's `third_party/pdfium` and `third_party/libtokenizers`, and one `pnpm install --frozen-lockfile` in `frontend/` (its workspace includes `editors/vscode/webview`).
4. Real-run environment facts the skill did not record at the time: `peer_send`/`peer_list` are registered only with `ENABLE_SUBAGENT=1`, `peer_send` is a `session`-category gated tool (one Enter at its approval), and the default port was held by another session (used 8795).
