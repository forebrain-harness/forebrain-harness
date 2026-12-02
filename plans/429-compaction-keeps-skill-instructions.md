# Plan 429: A compaction keeps the skills the conversation activated

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 403e2c7e -- pkg/assembly/service.go pkg/assembly/service_test.go`
> and `git status --porcelain -- pkg/assembly`. Both must be empty. Parallel WIP
> elsewhere in the tree is not yours. Content mismatch against the excerpts
> below is a STOP condition; moved line numbers are not.
>
> HEAD may be ahead of `403e2c7e` (the tree was at `375529c8` when this plan was
> written); only a change in the in-scope paths matters, and there was none.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED (touches the compaction checkpoint that resume, replay and the
  context gauge all read)
- **Depends on**: none
- **Category**: correctness (spec conformance — skill context over time)
- **Planned at**: commit `403e2c7e`, 2026-12-02
- **Executed**: 2026-12-02 — worktree `.worktrees/exec-429-compaction-keeps-skill-instructions`,
  branch `exec-429-compaction-keeps-skill-instructions`, commits `b9bb3f03`/`02c3ac7e`, 基于 428（`59630f9d`）.
- **Verdict**: **APPROVE**. 评审亲自复跑：`./pkg/assembly ./pkg/run ./pkg/turn` 全 ok；`gofmt` 空、
  `vet` 退出 0；`preservedSkillInstructions` = 3、`preservedSkillLead` = 4、`func TestPreservedSkill` = 5；
  聚焦运行 5 PASS / 0 `no tests to run`；in-scope 仅 `service.go` 与 `service_test.go`。
  执行者另证承重：临时移除 step 2 接线后 1/2/4/5 号用例失败（3 号按设计两边都绿），已恢复。
- **Deviations**: 测试夹具一处偏离计划——计划给的 fixture 未播种 session 行，而 `compactLiveMessages`
  要写 checkpoint，空 store 会报 `sql: no rows in result set`（五例全红）；改为在
  `preservedSkillService` 里向 store 播种一行（被测 history 仍显式传入，不影响断言）。纯测试侧新增。

## Why this matters

The official client guide's last step — "Manage skill context over time",
`https://agentskills.io/client-implementation/adding-skills-support.md` — is
explicit: if an agent trims or summarizes old messages, **exempt skill content
from pruning**, because skill instructions are durable behavioral guidance and
losing them mid-conversation "silently degrades the agent's performance without
any visible error".

In forebrain the loss is complete and quiet. A skill loaded by the model
arrives as the `skill` tool's result (`pkg/run/skills.go:171-238`), i.e. a
tool-role message. The local compactor then replaces the whole history with
(a) recent *real user* messages and (b) one summary
(`pkg/assembly/service.go:553-555`, `:589-592`, `:613-617`); `retainedRealUserMessages`
skips any message where `msg.Role != llm.RoleUser || msg.IsMeta`
(`pkg/assembly/service.go:794-818`). A tool result is neither, and the summary
prompt (`DefaultPrompt`, `pkg/assembly/service.go:49-57`) never mentions
skills. So after the first compaction in a long turn the model keeps working,
no longer has the skill's instructions, and nothing says so.

The explicit slash path is not affected in the same way: its message is marked
`Ephemeral` and rebuilt from the slash context for each request of that turn
(`pkg/run/skills.go:660-683`, `pkg/run/transcript.go:178-183`). Only the
model-loaded skill is lost — which is the path the catalog protocol is built
around.

## Current state

- `pkg/assembly/service.go:401-485` — `compactMessages`, the single choke
  point every compaction goes through (`grep -n 's.compactMessages(' pkg/assembly/service.go`
  → `:215`, `:218`, `:386`). It computes `replacement` (remote at `:417-453`,
  local at `:454-461`), then builds `Result` at `:468-483`.
- `pkg/assembly/service.go:533-623` — `localCompact`; the three returns that
  build the replacement are at `:555`, `:591`, `:615`.
- `pkg/assembly/service.go:794-818` — `retainedRealUserMessages`, the filter
  quoted above.
- `pkg/assembly/service.go:49-57` — `DefaultPrompt`, the summary instruction.
- `pkg/assembly/service.go:19` — `localUserHistoryTokenBudget = 20_000`, the
  budget the retained-user-message pass uses; reuse it as the cap.
- `pkg/skill/activation.go:111-132` — the block a loaded skill produces, in the
  one shape everything can key on:

```go
return "<skill>\n<name>" + ctx.Name + "</name>\n<path>" + ctx.SkillFile + "</path>\n" +
    "<context>" + string(raw) + "</context>\n" +
    strings.TrimSpace(entry.body) + "\n</skill>"
```

- `pkg/run/skills.go:209-215` — the `skill` tool returns exactly that string as
  its result, so the tool-role message's content **starts with** `<skill>`.
- `pkg/llm/llm.go:346-358` — `IsMeta` and `Ephemeral` are the two flags the
  pipeline already understands. Three facts the design rests on, verified at
  `403e2c7e`: (a) an `IsMeta` user message **is sent to the model** — "LLM
  adapters serialize meta messages as ordinary user messages - IsMeta is an
  internal-only marker that never reaches the API" (`llm.go:349-350`); the
  explicit slash activation is the precedent (`pkg/run/skills.go:674`); (b)
  `IsMeta` is persisted as a structural part (`pkg/state/message_parts.go:293-294`,
  read back at `:383`), so the re-attached block survives a resume; (c)
  `Ephemeral` is never stored (`pkg/state/message_sync.go:126-127`).
  `injectInitialContext` (`pkg/assembly/service.go:820-850`) locates the
  re-insertion point with `Role == llm.RoleUser && !IsMeta`, so a meta message
  appended at the end does not disturb it.
- `Result.ReplacedTurns` (`service.go:474`) feeds the compaction card
  (`pkg/assembly/payload.go:13`, `ReplacedItems`); step 2 keeps it exact.
- Test patterns: `pkg/assembly/service_test.go:493` (`TestLocalClientSummarizesLocally`),
  `:446` (`TestCapableClientCompactsRemotelyWithoutASwitch`), `:283`
  (`TestLocalCompactShrinksHistoryUntilItFits`), `checkpointTestLLM{summary string}`
  (`:18`, implements `llm.LLM`), `realisticAgentHistory` (`:973`; used at
  `:1038-1050`) for a history that carries valid tool pairing — it builds
  `llm.AssistantMessage(…, llm.ToolCall{ID: …})` followed by
  `llm.ToolResultMessage(id, llm.Text(…))`, the exact shape step 3's history
  needs — and `providerLikeLLM` (`:991`) rejects an orphan tool result and a
  first-non-system message that is not a user turn.
  Tests are `package assembly`, so unexported functions are callable directly.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -count=1` | `ok` (baseline 2.1s) |
| Consumers | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/turn -count=1` | `ok` for each |
| Format / vet | `gofmt -l pkg/assembly` · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/assembly` | nothing · exit 0 |

Focused run (outside the table; the tests are named `TestPreservedSkill*` in
step 3 — a `-run` pattern that matches no test exits 0 with
`[no tests to run]`, so the gate is the count):

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run '^TestPreservedSkill' -count=1 -v | tee /tmp/assembly-preserved.log | grep -c '^--- PASS: TestPreservedSkill'
grep -c 'no tests to run' /tmp/assembly-preserved.log
```
→ **5** and **0** after step 3. Before step 3 the same commands print 0 PASS
lines and the `no tests to run` marker — which is exactly why the count, not
the exit status, is the gate.

## Scope

**In scope**:

- `pkg/assembly/service.go`
- `pkg/assembly/service_test.go`

**Out of scope**:

- `pkg/assembly/trim.go` — `trimHistoryToFit` shapes the *summarizer's input*,
  not the replacement; skills may be trimmed there and that is fine.
- `DefaultPrompt` — do not add "preserve skills" prose to the summary
  instruction. The instructions are re-attached verbatim below; asking the
  summarizer to paraphrase them would be a second, lossy copy.
- `pkg/run/**` — no change to how a skill is loaded, and no activation-dedup
  work (see maintenance notes).
- `pkg/state/**` — the checkpoint stores whatever replacement it is given;
  no schema change.

## Git workflow

- Worktree `.worktrees/exec-429-compaction-keeps-skill-instructions`, branch
  `exec-429-compaction-keeps-skill-instructions`, from HEAD.
- Two commits: the helper + wiring, then the tests (or one, your call; keep the
  conventional style, e.g. `fix(assembly): keep activated skill instructions
  across a compaction`).
- Do not push or merge.

## Steps

### Step 1: A helper that finds the activated skills in a history

Add to `pkg/assembly/service.go` (next to `retainedRealUserMessages`):

```go
// preservedSkillLead opens the message this file appends to a compaction so a
// later compaction can recognize its own output.
const preservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"

// preservedSkillInstructions returns one meta message carrying the skill
// blocks this history activated, or nil when it activated none.
//
// A compaction replaces the history with a summary, and skill instructions are
// durable behavioral guidance rather than conversation: losing them mid-run
// degrades the work with no visible error (agentskills.io client guide,
// "Manage skill context over time"). They are re-attached verbatim, deduped by
// skill name (the newest copy of a skill wins), bounded by budget, and marked
// meta so no later pass mistakes them for something the user typed.
func preservedSkillInstructions(messages []llm.Message, budget int, e llm.Estimator) []llm.Message
```

Behavior:

- Sources, newest first: a tool-role message whose trimmed content starts with
  `<skill>`, and a message whose trimmed content starts with
  `preservedSkillLead` (this file's own earlier output, whose blocks must
  survive the next compaction too).
- Extract every `<skill>…</skill>` block from a source; the skill name is the
  text between `<name>` and `</name>`. A block with no name is skipped (it
  could not be deduped or identified).
- First sighting of a name wins (that is the newest copy); emit the kept blocks
  oldest-first so the message reads in activation order.
- Stop adding blocks once `budget` (measured with `llm.EstimateTextWith(e, …)`)
  would be exceeded; never emit a partial block.
- Return nil when nothing was found — no message, no behavior change.
- The returned message: `llm.UserMessage(llm.Text(preservedSkillLead + "\n" + strings.Join(blocks, "\n")))`
  with `IsMeta = true`. Do not set `Ephemeral`: this message must be persisted
  with the checkpoint, not re-derived.

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/assembly` exits 0.

### Step 2: Wire it into the one choke point

In `compactMessages`, after `replacement` is final and before `result` is
assembled (`pkg/assembly/service.go:462-468`):

```go
// Provider-native compaction may already have kept the instructions; the
// check is cheap and a duplicate would double the skill's token cost.
preserved := []llm.Message(nil)
if !containsSkillBlock(replacement) {
    preserved = preservedSkillInstructions(messages, localUserHistoryTokenBudget, est)
    replacement = append(replacement, preserved...)
}
```

and keep the card's count honest: `Result.ReplacedTurns` (`:474`) is
`len(stripInitialContext(messages)) - len(replacement)`, and the appended
message is new rather than retained, so subtract it:

```go
ReplacedTurns: max(0, len(stripInitialContext(messages))-(len(replacement)-len(preserved))),
```

`TokensAfter` stays computed from the full `replacement` — the preserved block
is what the next request will carry.

Add `containsSkillBlock([]llm.Message) bool` beside the helper: any message
whose text contains the two-line marker `"<skill>\n<name>"` — the invariant
first two lines of every rendered block (`pkg/skill/activation.go:128`), so a
summary that merely *mentions* `<skill>` in prose does not count. Keep it a
loop with `strings.Contains`; no regexp.

Do not touch the three returns inside `localCompact`: they build the
replacement the same way for every trigger, and `compactMessages` is later for
all of them (verified by the three call sites at `:215`, `:218`, `:386`).

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -count=1` → `ok`,
including `TestLocalClientSummarizesLocally`,
`TestManualCompactPersistsReplacementCheckpoint`,
`TestResumeStartsAtLatestCheckpointAndReplaysSuffix` unchanged.

### Step 3: Tests that fail without the change

Add these five to `pkg/assembly/service_test.go`, named exactly as here, modeled
on the tests named in "Current state" (build the history with
`realisticAgentHistory`, then append a structured skill activation):

The entry point for cases 1, 2, 3 and 5 is `svc.compactLiveMessages(ctx,
history, "s1", false, nil)` (`service.go:373-395`): it always compacts, goes
through `compactMessages` (the call site at `:386`), persists the checkpoint
and returns the replacement **before** `injectInitialContext`. Do not call
`localCompact` directly — the wiring is in `compactMessages`, above it, so a
`localCompact`-level test would stay red with a correct implementation. The
service fixture is `TestLocalClientSummarizesLocally`'s (`:493-505`):
`Service{Sessions: newCompactTestStore(t), CompactLLM: func(context.Context)
llm.LLM { return checkpointTestLLM{summary: "handoff"} }, PrimaryModel:
func(context.Context) (string, string) { return "deepseek", "deepseek-chat" }}`.
The skill activation, appended to `realisticAgentHistory(3)`:

```go
history = append(history,
    llm.AssistantMessage([]llm.ContentPart{llm.Text("loading")},
        llm.ToolCall{ID: "s1", Type: "function", Function: llm.FunctionCall{Name: "skill", Arguments: `{"name":"review"}`}}),
    llm.ToolResultMessage("s1", llm.Text("<skill>\n<name>review</name>\n<path>/s/review/SKILL.md</path>\nReview carefully.\n</skill>")),
)
```

1. `TestPreservedSkillLocalCompactionKeepsIt` — the history above; the
   replacement's joined text contains `Review carefully.` exactly once; its
   first message is not tool-role; its **last** message is a user message with
   `IsMeta == true` whose text starts with `preservedSkillLead`; and
   `(&providerLikeLLM{limitTokens: 1 << 20}).Execute(ctx, replacement, nil)`
   returns no error (the replacement is a structurally valid request — no
   orphan tool result, first non-system message is a user turn).
2. `TestPreservedSkillNewestCopyWins` — two loads of `review` with different
   bodies (`Review carefully.` then `Review twice.`); the replacement carries
   only `Review twice.` and exactly one `<skill>` block.
3. `TestPreservedSkillNoneChangesNothing` — `realisticAgentHistory(4)` alone;
   the replacement is exactly two messages (the one user turn retained, then
   the summary), the last starts with `SummaryPrefix`, and no message starts
   with `preservedSkillLead`.
4. `TestPreservedSkillRemoteCompaction` — model on
   `opaqueRemoteCompactor` (`service_test.go`, the fake behind
   `TestCapableClientCompactsRemotelyWithoutASwitch` at `:446`; it implements
   both `llm.LLM` and `llm.ContextCompactor`). Two sub-cases through
   `svc.compactLiveMessages`: (a) a sibling fake whose `Compact` returns
   `[]llm.Message{llm.UserMessage(llm.Text(<the same block>))}` → afterwards
   the text contains `Review carefully.` exactly once (nothing appended);
   (b) `opaqueRemoteCompactor` as is → the opaque `Compaction` item is still
   the first message, untouched, and the preserved meta message follows it
   (an opaque replacement cannot be inspected, so the safe default is to
   append).
5. `TestPreservedSkillSurvivesASecondCompaction` — feed case 1's replacement
   back into `svc.compactLiveMessages`; the result has the same message count
   as its input and still exactly one `Review carefully.` (this is the case
   the lead-line detection exists for).

**Verify**: the focused run in "Commands you will need" → **5** and **0**.
Then confirm the tests are load-bearing: with the step-2 wiring temporarily
removed, cases 1, 2, 4 and 5 must fail (record the failing names in your
report; restore the wiring afterwards). Case 3 passes either way by design —
it pins the no-skill path, not the wiring.

## Test plan

- Five cases above in `pkg/assembly/service_test.go`.
- Structural pattern: `TestLocalClientSummarizesLocally` (`:493`) for the
  service fixture and the local path, `TestCapableClientCompactsRemotelyWithoutASwitch`
  (`:446`) for the remote path; `providerLikeLLM` (`:991`) is fed the
  *replacement* directly — that is the assertion that the re-attached block
  cannot break providers (no orphan tool result, first non-system message a
  user turn).
- Regression: `pkg/assembly`, `pkg/run`, `pkg/turn`.

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly ./pkg/run ./pkg/turn -count=1` exits 0
- [ ] `gofmt -l pkg/assembly` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/assembly` exits 0
- [ ] `grep -c 'preservedSkillInstructions' pkg/assembly/service.go` ≥ 2 (definition + call)
- [ ] `grep -c 'preservedSkillLead' pkg/assembly/service.go` ≥ 2 (const + producer/detector)
- [ ] `grep -c 'func TestPreservedSkill' pkg/assembly/service_test.go` = **5** (the five names in step 3)
- [ ] the focused run in "Commands you will need" prints **5** PASS lines and **0** `no tests to run`
- [ ] `git status --porcelain -- pkg/assembly` lists only `service.go` and `service_test.go`
- [ ] `plans/README.md` row for 429 updated

## STOP conditions

Stop and report back (do not improvise) if:

- `compactMessages` no longer matches the excerpt, or a fourth call site of
  `s.compactMessages(` exists (the single choke point is the whole design).
- A `pkg/state` or provider test fails because a checkpoint now carries an
  extra message and something asserts an exact message count — report the
  assertion instead of editing it.
- The remote path's replacement cannot be inspected cheaply (e.g. it is opaque
  bytes rather than `[]llm.Message`) — report and stop; do not re-implement the
  detection on serialized data.
- You find yourself needing to change `DefaultPrompt` or `trim.go`.
- A second compaction of a replacement does not shrink it (same message count
  and size) on a model whose window is smaller than retained user turns +
  summary + preserved skills — report the model and the numbers; do not lower
  either budget ad hoc.

## Maintenance notes

- The re-attached block is a *meta user message*, not a tool result: a tool
  result without its `tool_call` is a structural error every provider rejects
  (this is exactly what `pkg/assembly/trim.go:1-18` warns about).
- Future interaction: if the checkpoint start ever moves (a new provider-native
  compaction that returns a different message type), re-check
  `containsSkillBlock` — a provider that keeps skills itself makes the
  preservation a no-op, which is the intended state.
- Considered and deliberately not implemented: skipping a re-load of a skill
  that is already in context (the guide's optional "deduplicate activations").
  A second load is idempotent, the block is bounded, and a refusal could
  confuse a model that legitimately re-reads after a compaction.
- A reviewer should scrutinize: the message is `IsMeta` and not `Ephemeral`,
  the budget cap cannot emit a partial block, and no `plans/`-visible behavior
  changed for a conversation that never loaded a skill.
- Known trade-off: the skill cap reuses `localUserHistoryTokenBudget` (20k), a
  fixed number like the retained-user budget it sits beside — neither reads the
  model's window. On a 200k-window model the two together are noise; on a
  small-window local model a replacement could approach the window, and the
  next compaction would then make no progress (the STOP condition above). The
  pre-existing retained-user budget has the same property; this plan doubles
  the worst case rather than introducing it. If it ever bites, the fix is a
  window-relative cap for both, in its own plan.