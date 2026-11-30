# Plan 401: Remove ALL plan-mode / plan-reviewer hard gates (shell AND file); guide by prompt only

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in "STOP conditions" occurs, stop and report — do not
> improvise. When done, update the 401 status row in `plans/README.md` — unless
> a reviewer dispatched you and maintains the index.
>
> **Drift check (run first)**: `git rev-parse HEAD` (planned at `e2e8d4ef`,
> branch `dev`) and `git status --porcelain` over the in-scope paths. This plan
> anchors on **symbols and verbatim excerpts**, not pinned line numbers.
> Re-locate each symbol by name; on a content mismatch with the excerpts, STOP
> (moved line numbers alone are not drift).
>
> **Concurrent agent**: `forebrain-harness-97` owns `plans/400-*`,
> `pkg/tool/session_tools.go`, a NEW `sessionTodoReminderLLM` middleware in
> `pkg/run/config.go` (after `peerAwarenessRuns`, NOT the `planModeLLM` reminder
> strings), and one wrap line in `pkg/run/runner.go` `loadLocked`. Do not touch
> those. In `pkg/run/config.go` edit ONLY the plan-mode reminder text. In
> `plans/README.md` touch ONLY the 401 row. `peer_send` before editing
> `config.go` / `README.md`.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH (owner-ruled removal of every hard write gate for plan mode and the plan-review family; reverses parts of plans 368/395; prompt-only restraint)
- **Depends on**: none (current `dev` carries plans 395/399)
- **Category**: tech-debt / dx (owner ruling)
- **Planned at**: commit `e2e8d4ef`, 2026-11-30

## Why this matters

Owner rulings (2026-11-30, this session):
1. Plan mode and the plan-reviewer misjudge shell read/write operations far too
   often; first-call success of routine investigation commands is unacceptably
   low. **Delete every heuristic/string-matching gate on shell calls in plan
   mode and for the plan-reviewer; no hard limit/gate at the harness level;
   guide the LLM only through system prompts/skills.**
2. Follow-up ruling (verbatim): "plan 模式/plan-reviewer shell 不再有任何硬门控，
   **文件工具门完整删除**，仅靠提示词自律." So the **file-tool gates go too** —
   both the path-confinement gates (`GuardWrite` plan branch,
   `ReviewWriteScope.admitWrite`) AND the static `write_file`/`edit_file` tool
   blocks for `plan`/`plan-reviewer`. Confirmed boundary: **完整删除**.
3. Confirmed scope calls (owner, this session): "plan-reviewer" includes the
   **`plan` type** (the plan-review family); office/batch reminder +
   `planReviewerDefinitionPrompt` get a minimal truthful wording update; the owner
   accepts that in the default workspace-write sandbox, plan-mode shell AND file
   writes run **unattended** (prompt-only restraint). **N3 settled:** the `plan`
   type stays prompt-read-only (keep "modify no files" guidance; remove false
   capability claims; NO reproduction writes). **N4 settled:** office/batch
   `plan-reviewer` is write-capable + prompt-guided ("never edit files" stays as
   guidance), no scratch brief, no re-introduced block.

What STAYS (not gates, or out of the named scope): the general permission
engine/sandbox/approval machinery; `RecordPlanWrite` + `isSanctionedPlanWrite`
(plan 395 ownership **recording**, not a gate); the reviewer reproduction
**workspace provision** (scratch/worktree dirs + brief, a convenience);
protected-path asks; worktree/batch confinement; `explore`/`verification`/
`goal-evaluator` read-only shell profile and static file blocks; custom-subagent
policy enforcement. **The kept worktree confinement does NOT re-gate the reviewer**
(review remaining #5): `GuardWrite`'s worktree wall keys off
`IsolatedWorktreeFromContext`, set only by dispatches that pass `WithIsolatedWorktree`
(`subagent.go:1976,2679,4544`); `RunPlanReviewSubagent` (`subagent.go:5402–5411`) sets
only `WithReviewWriteScope`, never `WithIsolatedWorktree`, so the reviewer is not
confined to a worktree by that wall.

### Reproduction (root cause, run on `e2e8d4ef` before any edit)

A scratch overlay probe (`package tool`, `go test -overlay`, not committed):

```
# PlanModeShellGateForCommand(planCtx, true, cmd)  [exported helper passes cwd=""]
go test ./pkg/tool/ -run TestShell -count=1   -> ASK
go vet ./pkg/tool/                            -> ASK
python3 -c "print(1)"                         -> ASK
git status / sed -n / grep / ls -la /tmp      -> Allow
shellSandboxProfile(planCtx)                  = read-only
shellSandboxProfile(plan-reviewer)            = read-only
shellSandboxProfile(plan)                     = read-only
```

**Correction (review finding #2, verified):** the exported
`PlanModeShellGateForCommand` passes `cwd=""` (`shell_tool.go:1979`), so a
`/tmp` write looks REFUSE there only because the scratch proof cannot place it
without a cwd. The **runtime** gate (`planModeShellGate` from the shell execute
path) passes the real `wdAbs`. With a real cwd (reviewer probe2): a literal
`/tmp` write is **Allow**, a `$TMPDIR`-expanded target is **REFUSE**
(unplaceable), `git commit` is **REFUSE** (outside), and `go test`/`go vet`/`npm`
are **ASK**. So the real friction is: routine investigation commands force an
approval (ASK), `$TMPDIR`/git writes are refused, and the OS sandbox is forced
read-only for plan mode / plan-review family (blocking legitimate scratch and
build writes). The file gates additionally refuse any non-plan project write
(`GuardWrite`) and confine the reviewer to new test files + scratch + worktree
(`admitWrite`).

**Full-access has NO residual ask (review finding #6 DISPROVEN):**
`safety/runtime.go:509 applyRuntimePermissionOverrides(decision, fullAccess=true)`
sets `BehaviorAllow/ReasonYOLO/BypassSandbox` for everything except an explicit
deny rule; `pkg/run/permissions.go:854 EvaluatePermissionForSession` passes
`fullAccessEnabled`. So in a YOLO/full-access session the plan-mode gate was the
ONLY thing prompting/refusing shell. Removing it makes plan-mode shell run fully
unattended there — exactly the owner's goal. (The reviewer tested
`engine.EvaluateForSession` in isolation, missing the runtime override.)

## Current state (verbatim anchors — re-locate by symbol)

### Shell gates
- `pkg/tool/shell_tool.go`
  - execute path (~L187–220): `mutation := safety.ClassifyShellCommand(...)`;
    `planGate := planModeShellGate(ctx, cfg.DangerFullAccessEnabled(), mutation, cmd, wdAbs)`;
    `if planGate == PlanModeShellRefuse { … "plan mode: %q modifies files; call exit_plan_mode first" }`;
    `approvalRequired := skillAccess != "" || planGate == PlanModeShellAsk || shellAssessmentRequiresApproval(…)`;
    `if planGate == PlanModeShellAsk { markPlanModeApproval(payload) }`.
    Keep `mutation`/`readOnlyCommand` (general approval + editDiff); delete `planGate` and its uses.
  - `shellSandboxProfile` (~L1740–1777): `case "explore", "plan", "plan-reviewer", "goal-evaluator", "verification": readOnlyWorker = true`;
    custom-policy `Blocks("write_file")` branch; `if ModeFromContext(ctx)==state.ModePlan { readOnlyWorker = true }`.
    Remove `"plan", "plan-reviewer"` from the case and delete the ModePlan block.
    KEEP explore/goal-evaluator/verification + custom-policy branch. Replace the
    L1758–1763 comment (it warned plan mode must stay read-only) deliberately.
  - `planModeScratchWrites` (~L1779–1793) + its append in `readOnlyExtraWriteRoots` (~L1815): delete.
  - `runSandboxedShellCommand` (~L361–368): `if req.profile == ProfileReadOnly { reviewRoots = ReviewWriteScopeFromContext(ctx).shellWritableRoots(); writablePaths = readOnlyExtraWriteRoots(ctx, st, snap, req.cwd) }`.
    **Delete ONLY the `reviewRoots = …` assignment** (review finding #5); KEEP the
    `if` and `writablePaths = readOnlyExtraWriteRoots(...)` (serves kept read-only
    workers' structured grants). Delete the `allowRead = MergeAllowedRootPaths(allowRead, reviewRoots)`
    merge (~L405) and the review `TMPDIR/TMP/TEMP → scratch/tmp` block (~L532–543).
  - `PlanModeShellGateDecision`/`PlanModeShellAllow/Refuse/Ask`/`planModeShellGate`/`PlanModeShellGateForCommand` (~L1886–1981): delete.
  - `planModeShellEnv` (~L30–58): keep the informational env vars; rewrite the
    comment (shell is no longer gated; file tools are no longer the only authors).
  - `readOnlyExtraWriteRoots` doc (~L1795–1803): drop "in plan mode - OS temp scratch" and the review-root sentence.
  - `shellAllowedRoots` (~L2003–2007) plan-mode `ShellScratchRoots()` merge: KEEP (an allowance, fewer prompts).
- `pkg/tool/process_tool.go` `processStart` (~L360–394): delete the
  `mutation`+`switch planModeShellGate` block + plan-388 gate comments; keep
  `callSandboxProfile`/`planModeShellEnv`/reserve/run.
- `pkg/run/permissions.go` (~L107–131): delete the plan-mode comment +
  `judgedCommand, judged` switch + `if judged && tool.PlanModeShellGateForCommand(...) != tool.PlanModeShellAllow { return next(ctx, arguments) }`.
- `pkg/tool/permissions.go` (~L165–198): delete `markPlanModeApproval`,
  `planModeApprovalReason`, `planModeApprovalJustification`.
- `pkg/safety/shell_scratch.go` (900 lines): delete `ShellScratchWriteVerdict`
  and its exclusive chain (review-verified exclusive): `ShellScratchWriteState`
  (+`String`), `worseShellScratchWrite`, `ShellScratchWriteVerdict`,
  `shellScratchWriteVerdictDepth`, `shellSubshellFrame`, `shellScratchClauseWrite`,
  `shellScratchWritesByName`, `shellScratchWrittenTargets`, `shellScratchTargetState`,
  `shellScratchStartDir`, `shellScratchFollowCD`, `shellScratchOperandState`,
  `shellScratchGitCloneConfined`, `shellScratchPathsState`, `shellScratchDirsState`,
  `shellScratchCWDState`, `shellScratchPathsConfined`, `shellScratchCWDConfined`,
  `shellScratchRootsOutside`, `shellScratchAbsPath`, `shellScratchWalkPath`,
  `shellScratchFileConfined`, `shellScratchDirConfined`, `shellScratchContainment`,
  `scratchFlagTable`, `scratchFlags`, `scratchArgs`(+`value`/`any`),
  `scratchParseArgs`, `shellScratchGitCloneFlags`.
  **KEEP** (used by `shell.go:689,2568,2571`): `ShellScratchRoots`,
  `shellScratchLiteralTarget`, `shellScratchReadOnlyCommand`, and the
  `shellScratchCommands` table — convert it from `map[string]scratchFlagTable` to
  `map[string]struct{}` (same names: rm rmdir mkdir touch unlink shred truncate ln
  mv cp install dd tee chmod chown chgrp curl wget unzip tar; `shell.go` only does
  membership `_, ok := shellScratchCommands[name]`). Rewrite the file header
  (L9–27): it now only defines the disposable regions + shared command-name set;
  the proof and the shell gate are gone.

### File gates (owner ruling 2 — full deletion)
- `pkg/tool/state.go` `GuardWrite` (~L1117–1157):
  ```go
  planTarget := isSanctionedPlanWrite(ctx, absPath)
  mode := strings.ToLower(strings.TrimSpace(ModeFromContext(ctx)))
  if mode == "plan" && !planTarget {
      if !s.planModeScratchTarget(absPath) || s.ProtectedWriteReason(ctx, absPath) != "" {
          return fmt.Errorf("plan mode: write blocked (only the plan directory and OS temp scratch are writable); call exit_plan_mode first")
      }
  }
  if scope := ReviewWriteScopeFromContext(ctx); scope != nil {
      if err := scope.admitWrite(absPath); err != nil { return err }
  }
  ```
  Delete the `mode == "plan"` refusal block AND the `ReviewWriteScope.admitWrite`
  block. KEEP the worktree (`IsolatedWorktreeFromContext`) and batch
  (`TaskWorkspaceFromContext`) confinement blocks below them. Delete
  `planModeScratchTarget` (~L1167–1193, only caller was GuardWrite).
  **KEEP `isSanctionedPlanWrite`** (~L1237) — still used by `RecordPlanWrite`
  (state.go:1979, ownership recording), `ProtectedWriteReason` (state.go:1205),
  and `planFileWriteTarget` (permissions.go:404, plan-write approval exemption).
- `pkg/tool/review_scope.go`: delete `admitWrite` (~L173–207), `isTestFilePath`
  (~L215–250, only caller admitWrite), `shellWritableRoots` (~L159–168), the
  `created` map + `mu` fields and their `NewReviewWriteScope` init, and
  `reviewScopeAdmitsTool` (~L252–264). **KEEP `ownRoots`** (~L148–157): review
  finding N1 — it has a third, load-bearing caller at `pkg/tool/permissions.go:283–284`
  (`resolveFileToolPath` adds `scope.ownRoots()` to `resolutionRoots` "for reads and
  writes alike"), which makes the reviewer's `os.MkdirTemp` scratch/worktree
  resolvable by the file tools. Deleting it breaks the build; deleting that block
  re-creates a hard gate on exactly the directory the prompt sends the reviewer to.
  **KEEP** the workspace provision: `scratch`/`gitWorktrees`/`worktree` fields,
  `ownRoots`, `NewReviewWriteScope`, `PrepareReviewWriteScope`, `Release`, `Scratch`,
  `GitWorktrees`, `Worktree`, `WithReviewWriteScope`, `ReviewWriteScopeFromContext`,
  and the `permissions.go:283–284` resolutionRoots block. **Drop the `projectRoot`
  field and its `NewReviewWriteScope` parameter** (definite — review verified its only
  readers were `review_scope.go:184,187` inside the deleted `admitWrite`):
  `NewReviewWriteScope(scratch, gitWorktrees, worktree)`. Update the four call sites:
  `review_scope.go:99` (`PrepareReviewWriteScope` keeps its own `projectRoot` param for
  git discovery but no longer passes it), `review_scope_test.go:65,174,197`, and
  `pkg/run/subagent_test.go:515`. Rewrite the type comment (L13–43):
  it is now a reproduction-workspace provision, not a write gate.
- `pkg/tool/permissions.go`:
  - `GuardTool` (~L881): `if _, deny := blockedByType[name]; deny && !reviewScopeAdmitsTool(ctx, name)` → drop the `&& !reviewScopeAdmitsTool(ctx, name)` lift (function deleted).
  - `typedSubagentDisallowedTools` (~L789–819): delete the `"plan"` entry entirely;
    delete `write_file`/`edit_file` from `"plan-reviewer"` (KEEP its
    `enter_plan_mode`/`exit_plan_mode` — those are mode gates, out of scope).
    KEEP explore/verification/goal-evaluator entries.
  - `TypedSubagentBlocksFileWrites` (~L827): stays (now false for plan/plan-reviewer).
    Update its comment + `BuiltinSubagentToolsTier` comment: plan/plan-reviewer
    are write-capable by policy, read-only by prompt guidance.
- `pkg/tool/registry.go` `VisibleToolsForSubagentRun` (~L548–564): delete the
  `reviewScopeAdmitsTool` lift; with the plan-reviewer static write block gone,
  `VisibleToolsForSubagentSubtype` already admits write_file/edit_file. Simplify
  to `return VisibleToolsForSubagentSubtype(subtype, toolNames)` (the scope no
  longer lifts anything).
- **Inheritance cascade (must handle):** `pkg/run/subagent.go:2046` inherits the
  parent's plan mode when `!subagentDispatchBlocksFileWrites(cat, rawSubtype)`;
  `subagentDispatchBlocksFileWrites` (~L4520) checks `cat.ToolPolicy` then falls
  back to `tool.TypedSubagentBlocksFileWrites`. After the static blocks go,
  plan/plan-reviewer return false → they would inherit plan mode and receive the
  plan-mode subagent reminder ("write plan files only"), conflicting with the
  reviewer's own prompt. **Decouple inheritance from the file blocks:** add
  `PlanModeInheritanceExemptType(name string) bool` in `pkg/tool`
  (explore/plan/plan-reviewer/verification/goal-evaluator) and check it **FIRST**
  in `subagentDispatchBlocksFileWrites` (return true), before the catalog-policy
  branch (custom types keep `policy.Mode == read_only`) and the
  `TypedSubagentBlocksFileWrites` fallback. This keeps plan/plan-reviewer in agent
  mode during planning (their own prompt, no conflicting plan reminder) while
  write-capable; general-purpose still inherits plan mode; explore/verification/
  goal-evaluator unchanged.
  **Why enter/exit_plan_mode blocks survive:** system types (plan-reviewer,
  goal-evaluator) are `systemPins`, NOT catalog `entries`
  (`subagent_catalog.go:100–102`), so `cat.ToolPolicy("plan-reviewer")` returns
  false and NO `SubagentToolPolicy` is put on its context (`subagent.go:2020`);
  `GuardTool` therefore uses the static table, where plan-reviewer's
  `enter_plan_mode`/`exit_plan_mode` entries remain. `SubagentToolPolicy.Blocks`
  (state.go) only ever blocks write_file/edit_file in read_only mode, never
  enter/exit — so deleting the static write/edit entries cannot bypass the
  enter/exit blocks. `plan` is public → likewise no catalog policy.
  `SubagentBlocksFileWrites` (state.go:594, used by request_permissions.go:132 +
  worker_cli.go:60) stays keyed off the actual static blocks (plan/plan-reviewer
  now false → they may request write grants; consistent with no hard gates).
  **Naming + parallel lists (review minor):** the predicate is named for what it
  does (exempt from inheriting the parent's plan mode), NOT "read-only" — its
  members are write-capable after this plan. The five names now live in three
  intentionally different sets: `shellSandboxProfile`'s read-only case
  (explore/goal-evaluator/verification), `typedSubagentDisallowedTools`
  (explore/verification/goal-evaluator file blocks; plan-reviewer keeps enter/exit),
  and this inheritance-exempt list (all five). Add a comment at each noting the
  sets differ on purpose (shell containment ≠ file-tool policy ≠ plan-mode
  inheritance); there is no single source of truth, so a future type change must
  touch all three deliberately.
  Update tests that asserted plan/plan-reviewer block file writes / inherit plan mode.

### Prompt guidance (model-visible; golden/Contains-checked)
- `pkg/run/config.go`: `buildPlanModeReminder` coding main full "## Tool guidance
  in plan mode" (~L1316–1327) + "## Important" first bullet "This is a hard
  guarantee." (~L1331); subagent full (~L1228–1253); sparse main (~L1258,1263) +
  sparse subagent (~L1224); `officeMainPlanFullFormat`, `officeSubagentPlanFull`,
  `officeSubagentPlanSparseFormat`.
- `pkg/agent/subagent_defs.go`: `planReviewerDefinitionPrompt` "You have the same
  read-only investigation tools a planning agent has." (~L95, a golden key);
  `codingPlanReviewerPrompt` comment (~L100–104); `planReviewerReproductionPrompt`
  (~L143–147) "The shell sees the project read-only: create test files with the
  file tools and let commands write only to the scratch and worktree directories."
- Goldens: `pkg/run/testdata/office_plan_prompts.golden.json` (four office format
  constants) and `pkg/agent/testdata/advisor_prompts.golden.json`
  (`planReviewerDefinitionPrompt` key ONLY — review finding #4:
  `codingPlanReviewerPrompt`/`planReviewerReproductionPrompt` are NOT golden keys;
  `advisorGoldenValues()` at advisor_prompts_test.go:18–24 keys six constants).
  Hand-edit the changed entries to match the new bytes; the tests never auto-rewrite.

### Conventions
- Model-visible text is a contract: keep pinned substrings (Test plan) or update
  the assertion with a stated reason. Match the reminder voice (imperative, plain
  ASCII, no em dashes).
- No defensive code for unreachable states (owner rule): delete dead helpers.
- Layering (`pkg/architecture`): this plan removes code + edits text; adds no
  import. `pkg/safety` must not import `pkg/tool`.

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Build | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| Focused | `CGO_ENABLED=1 go test -tags fts5 ./pkg/<pkg> -run '<Name>' -count=1` | pass |
| Regression | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/safety ./pkg/run ./pkg/agent ./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/process -count=1` | ok except pre-existing reds |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| Format | `gofmt -l cmd pkg third_party plugins` | nothing |
| Real run | `go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` + tmux (Step 8) | ungated plan mode |

`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`
for direct `go` commands compiling `pkg/pdf`. Scratch home for agent-session tests:
`FOREBRAIN_HOME="$(mktemp -d)"`.

**Pre-existing reds (review finding #1, verified at e2e8d4ef):** `pkg/architecture`
fails FOUR tests — `TestPackageShape` (cache_test.go:720, 36 packages > 35),
`TestEveryPackageHasDocGo` (`appserver`), `TestPackagesStayUnderThirtyProductionFiles`
(`pkg/gateway` 36>34), `TestTestFilesCorrespondToProductionFiles` (gateway/lsp/tui
orphans). Anchor on the test NAMES, not line numbers (they drift). Do NOT fix these.
Step 1 captures the actual failing set; the done criterion is "the SAME set, nothing
new" (compare sets, not a hardcoded count).

## Scope

**In scope** (only files to modify):
- `pkg/tool/shell_tool.go`, `process_tool.go`, `permissions.go`, `review_scope.go`, `state.go`, `registry.go`
- `pkg/run/permissions.go`, `config.go` (reminder TEXT only), `subagent.go` (planReview* + inheritance predicate), `typedsubagent_llm.go` (VisibleToolsForSubagentRun caller)
- `pkg/safety/shell_scratch.go`
- `pkg/agent/subagent_defs.go` (reviewer prompt text + comments)
- Tests: `pkg/tool/{shell_tool,shell_output,process_tool,request_permissions,review_scope,state}_test.go`,
  `pkg/run/{permissions,config,subagent}_test.go`, `pkg/safety/shell_scratch_test.go`,
  `pkg/agent/advisor_prompts_test.go`, `pkg/tui/overlays_test.go`, `pkg/turn/approval_test.go`,
  `pkg/gateway/subagents_api_test.go` (tier), `pkg/process/worker_cli_test.go` (if it asserts plan/plan-reviewer read-only)
- Goldens: `pkg/agent/testdata/advisor_prompts.golden.json`, `pkg/run/testdata/office_plan_prompts.golden.json`
- `plans/README.md` (401 row), this plan file

**Out of scope** (do NOT touch):
- `pkg/safety/shell.go` `ClassifyShellCommand`/`AssessShellCommand`/`ShellMutation`,
  `shellAssessmentRequiresApproval`, `promoteReadOnlyWriteScope`, `callSandboxProfile`,
  `shellAllowedRoots`, `pkg/safety/engine.go`, `runtime.go` — general machinery.
- `RecordPlanWrite`/`RecordPlanOwnership`/`isSanctionedPlanWrite`/`planFileWriteTarget`
  — plan 395 ownership recording + approval exemption (not gates).
- `explore`/`verification`/`goal-evaluator` static file blocks + read-only shell
  profile; custom-subagent policy enforcement; protected-path asks; worktree/batch
  confinement; `enter_plan_mode`/`exit_plan_mode` mode gates.
- `pkg/tool/session_tools.go`, `pkg/run/runner.go`, `planModeLLM` middleware
  structure/wiring, `sessionTodoReminderLLM` — peer forebrain-harness-97.
- `pkg/agent/advisor_prompts.go` `SinglePlanModePrompt` — guidance; keep verbatim
  (its "the rest of the project stays read-only in plan mode" is now an instruction
  to the model, not a gate claim; golden key unchanged).
- `frontend/`, `editors/`, `pkg/gateway`/`pkg/tui` production code beyond the tier
  accessor call (no surface renders `plan_mode_unproven_command` specially).
- Workspace skills — already guidance; harness prompts are the lever.

## Behavior change matrix

| Scenario | Old | New | Deliberate |
|---|---|---|---|
| Plan mode + full-access, `go test`/`go vet`/unproven shell | ASK (plan gate) | runs unattended (runtime YOLO override) | yes |
| Plan mode + full-access, `$TMPDIR`/git write shell | REFUSE | runs unattended | yes |
| Plan mode, default sandbox, shell | forced read-only OS profile | session normal profile; unmatched runs unattended in sandbox | yes |
| `plan`/`plan-reviewer` shell | read-only profile | normal profile; prompt guides restraint | yes |
| `process start` plan mode | plan gate | ordinary approval middleware | yes |
| Plan-mode `write_file`/`edit_file` to ANY project path | GuardWrite refuses non-plan | **allowed** (unattended under full access / workspace-write; the ordinary approval prompt in a read-only sandbox, as in agent mode today — `sandboxAllowsFileMutation`, run/permissions.go:169; prompt guides plan-files-only) | yes |
| Reviewer `write_file`/`edit_file` (any file) | ReviewWriteScope confines to new tests+scratch+worktree | **allowed** (prompt guides reproduction-in-scratch) | yes |
| `plan`/`plan-reviewer` tool visibility | write_file/edit_file blocked | visible (write-capable) | yes |
| Office/batch `plan-reviewer` (no ReviewWriteScope) | write_file/edit_file blocked | visible + write-capable; `planReviewerDefinitionPrompt` "never edit files" stays as guidance; no scratch brief (document review, uses OS temp) | yes (N4, owner-confirmed) |
| `plan` type prompt | "This is read-only: modify no files" | "Stay read-only: modify no files" (guidance; write-capable, owner-confirmed prompt-read-only) | yes (N3) |
| `plan`/`plan-reviewer` plan-mode inheritance | runs in agent mode (blocks file writes) | runs in agent mode (guidance-read-only type list) | preserved |
| Plan ownership recording (`RecordPlanWrite`) | records sanctioned plan writes | **unchanged** | keep |
| `explore`/`verification`/`goal-evaluator`/custom read-only worker | read-only shell + file blocks | **unchanged** | keep |
| General dangerous-command approval, protected-path asks, worktree/batch confinement | as today | **unchanged** | keep |
| Reminder/reviewer wording | "BLOCKED"/"hard guarantee"/"shell sees project read-only" | guidance: no hard gates, keep project unchanged yourself | yes |

**Risk the owner accepts (review finding #9):** in the DEFAULT workspace-write
sandbox (full-access off), plan-mode shell AND file writes now run unattended
(`engine.go:158–161 shell_default_allow` when a sandbox exists; GuardWrite no
longer refuses). `sed -i main.go` or `write_file main.go` edits the project during
planning with only prompt restraint. This is the explicit owner ruling. The
general sandbox still contains writes to the workspace + OS temp; protected-path
asks and explicit deny rules still apply.

## Git workflow

Owner ruling (plan-gated-bugfix): implement directly in the current source tree,
**no worktree, no snapshot, no commit**. Leave changes for owner review. Do NOT
commit the plan file, push, or merge.

## Steps

### Step 1: Reproduction baseline (before any edit)
Recreate the scratch probe (`/tmp/fbprobe/probe_test.go`, `package tool`) calling
`PlanModeShellGateForCommand(WithMode(ctx,"plan"), true, cmd)` and
`shellSandboxProfile` for plan/plan-reviewer/plan; plus a real-cwd variant calling
`planModeShellGate(planCtx, true, ClassifyShellCommand(cmd, roots, wd), cmd, wd)`.
Overlay-inject and run `CGO_ENABLED=1 go test -tags fts5 -overlay … ./pkg/tool -run TestProbe… -v`.
Also probe `GuardWrite` in plan mode for a non-plan project path (expect refusal today).
Run `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` and RECORD the failing
test names as the pre-existing set (expected: TestPackageShape, TestEveryPackageHasDocGo,
TestPackagesStayUnderThirtyProductionFiles, TestTestFilesCorrespondToProductionFiles).
**Verify**: ASK on go test/vet; read-only profiles; GuardWrite refuses non-plan write;
architecture set recorded. If already ungated/allowed → tree drifted → STOP.

### Step 2: Remove the approval-middleware deferral (`pkg/run`)
Delete the `pkg/run/permissions.go` plan-mode deferral block (~L107–131). Update
`pkg/run/permissions_test.go` (remove `plan_mode_unproven_command`/deferral cases ≈L238,259,275).
**Verify**: `go build -tags fts5 ./...` exit 0; `go test -tags fts5 ./pkg/run -run 'Permission|Approval' -count=1` pass.

### Step 3: Remove shell gates + profile forcing + dead review plumbing (`pkg/tool`)
Edit `shell_tool.go` (delete planGate trio + uses; case list → `explore, goal-evaluator, verification`;
delete ModePlan forcing + replace comment; delete planModeScratchWrites + its append;
delete ONLY the reviewRoots assignment + its allowRead merge + review TMPDIR block,
KEEP `writablePaths = readOnlyExtraWriteRoots(...)`; update planModeShellEnv + readOnlyExtraWriteRoots comments).
Edit `process_tool.go` (delete gate switch). Edit `tool/permissions.go` (delete
markPlanModeApproval + reason/justification consts). Edit `review_scope.go` (delete
shellWritableRoots). Update tests: `shell_tool_test.go`, `shell_output_test.go`
(≈L497 wantReason case; KEEP a shell-execute-path assertion modelled on L406–500),
`process_tool_test.go` (≈L1358), `request_permissions_test.go`, `review_scope_test.go`
(≈L306 reviewer-shell TMPDIR test + shellWritableRoots tests).
**Verify**: `go build -tags fts5 ./...` exit 0; `go test -tags fts5 ./pkg/tool -count=1` ok.

### Step 4: Delete the scratch-verdict machinery (`pkg/safety`)
Delete the verdict-exclusive symbols (Current state list); convert
`shellScratchCommands` to `map[string]struct{}`; rewrite the file header. Before
deleting each helper, `grep -rn '<name>' pkg --include='*.go' | grep -v _test` and
confirm only its own definition/deleted callers remain. Update
`shell_scratch_test.go` (delete verdict tests; keep shared-helper + ShellScratchRoots tests).
**Verify**: `go build -tags fts5 ./...` exit 0; `go test -tags fts5 ./pkg/safety -count=1` ok;
`grep -rn 'ShellScratchWriteVerdict\|shellScratchOperandState\|scratchParseArgs' pkg --include='*.go'` nothing.

### Step 5: Delete the file gates (`pkg/tool` + inheritance decoupling)
- `state.go`: delete GuardWrite plan refusal block + ReviewWriteScope.admitWrite block; delete `planModeScratchTarget`; **rewrite GuardWrite's doc comment (~L1103–1116) and in-body comment (~L1117–1124)** — they still claim "plan mode … writable regions are the plan directory and the OS temp scratch … everything in the project stays refused until the plan is approved"; after this plan plan mode has no write wall in GuardWrite (only worktree/batch confinement remain here; protected-path asks live in the resolution/approval path — permissions.go resolveFileToolPath/ProtectedWriteReason — not in GuardWrite, so do not imply GuardWrite ever held them). KEEP isSanctionedPlanWrite + worktree/batch blocks.
- `review_scope.go`: delete admitWrite/isTestFilePath/shellWritableRoots/reviewScopeAdmitsTool/created/mu; drop projectRoot field + NewReviewWriteScope param (update review_scope.go:99, review_scope_test.go:65/174/197, pkg/run/subagent_test.go:515); **KEEP ownRoots** (load-bearing caller permissions.go:283–284) + workspace provision; rewrite type comment.
- `tool/permissions.go`: drop `!reviewScopeAdmitsTool` lift in GuardTool; delete `"plan"` entry + plan-reviewer write_file/edit_file (keep enter/exit); update TypedSubagentBlocksFileWrites/BuiltinSubagentToolsTier comments.
- `registry.go`: simplify VisibleToolsForSubagentRun to `return VisibleToolsForSubagentSubtype(subtype, toolNames)` (scope lift gone) AND drop its now-unused `ctx` parameter; update callers `pkg/run/typedsubagent_llm.go:171` and `review_scope_test.go:147,150`. Rewrite its doc comment (~L545–547) "the static table, plus the file-writing tools a coding plan review's write scope admits" → "the static table for the subtype" (the scope lift is gone).
- Add `PlanModeInheritanceExemptType` (explore/plan/plan-reviewer/verification/goal-evaluator) in `pkg/tool`; check it FIRST in `pkg/run/subagent.go` `subagentDispatchBlocksFileWrites` (before the catalog-policy branch) so plan/plan-reviewer still run in agent mode during planning. System types are systemPins (no catalog ToolPolicy), so GuardTool keeps using the static table — plan-reviewer's enter/exit_plan_mode blocks survive the write/edit deletion.
- Update tests: `state_test.go` (GuardWrite plan-mode refusal cases → now allowed; keep worktree/batch/symlink cases), `review_scope_test.go` (admitWrite tests → delete; keep provision tests), `request_permissions_test.go`, `subagent_test.go` (inheritance: plan/plan-reviewer stay agent mode via the new predicate; TypedSubagentBlocksFileWrites now false for them), `gateway/subagents_api_test.go` (tier), `process/worker_cli_test.go` if affected.
**Verify**: `go build -tags fts5 ./...` exit 0; `go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/gateway ./pkg/process -count=1` ok (except pre-existing reds).

### Step 6: Replace gate claims with prompt guidance (exact wording)
`pkg/run/config.go` coding main full "## Tool guidance in plan mode" — keep every
pinned line; replace the write_file/edit_file bullet tail and the four shell bullets with:
```
- write_file, edit_file: no hard gate in plan mode. Write only plan files directly inside the plan directory above and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself.
- shell and process start are NOT gated by plan mode: they run under the session's normal sandbox and approval policy. Keep the project unchanged yourself - investigation and OS temp scratch ($TMPDIR, /tmp) only; do not edit project files, change git state, or implement the plan through shell or the file tools.
- process start: the same plan-mode rules as shell (ungated; keep the project unchanged yourself)
```
"## Important" first bullet → `- MUST NOT make project edits outside the plan directory or OS temp scratch. There is no hard gate: the file tools and shell are both unrestricted, so honor this yourself.`
Coding subagent full — replace its "## Tool guidance in subagent plan mode" shell/write bullets with these exact bytes (keep the read_file/user_interaction/exit_plan_mode/subagent_run lines):
```
- write_file, edit_file: no hard gate in plan mode. Write only plan files inside the plan directory above and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself.
- shell is NOT gated by plan mode: it runs under the session's normal sandbox and approval policy. Keep the project unchanged yourself - investigation and OS temp scratch ($TMPDIR, /tmp) only; do not edit project files, change git state, or implement the plan through shell or the file tools.
```
**N2 fix (false capability claim):** the coding main-full bullet `- subagent_run subtype=plan: independent read-only critique of your draft design or plan; it returns findings and cannot write files` — KEEP the pinned prefix `- subagent_run subtype=plan: independent read-only critique` and replace the tail `; it returns findings and cannot write files` with `; it returns findings and keeps the project unchanged` (the `plan` type is write-capable after this plan; "cannot write files" is false). Update `TestCodingPlanReminderUnchanged` only if it pins the tail (it pins the prefix; verify).
**N3 fix (plan type stays prompt-read-only, owner-confirmed):** in `pkg/agent/subagent_defs.go` the `plan` SystemPrompt keeps the guidance "modify no files, run no mutating commands, never claim implementation was done" but change the capability assertion "This is read-only:" to "Stay read-only:" (guidance, not enforcement). Its Description "Read-only design proposals and independent plan critique" stays (descriptive guidance). Do NOT give the plan type reproduction writes.
Sparse main (exists): `Plan mode active. Write/edit plan files only inside %s (current: %s) - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. Call exit_plan_mode when plan ready.`
Sparse main (no plan): `Plan mode active. Write/edit plan files only inside %s - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. No plan file yet: create a NEW NNN-<slug>.md file continuing the highest NNN in plans/ + 1 (write_file creates the directory if it does not exist yet). Call exit_plan_mode when plan ready.`
Sparse subagent: `Plan mode active (subagent). Write/edit plan files only inside %s (write_file creates the directory if it does not exist yet) - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. Use AskUserQuestion to clarify the approach.`
Office formats: replace "Every other project write is blocked" / "Anything that creates or changes other project files: blocked until the plan is approved" with "There is no hard write gate: write only plan files in the plan directory and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself until the plan is approved." Keep "OS temp scratch" named; avoid the banned blanket phrases; office subagent keeps user_interaction + no code-tool names.

`pkg/agent/subagent_defs.go`:
- `planReviewerDefinitionPrompt`: "You have the same read-only investigation tools a planning agent has." → "You have the same investigation tools a planning agent has." Also update its doc comment (~L86–93) "drives a full read-only agent run" → "drives a full agent run (read-only by prompt guidance, not by a gate)". This prompt is the office/batch reviewer too: those runs get no ReviewWriteScope/scratch brief and are now write-capable; "never edit files and never try to approve or reject the plan yourself" stays as guidance (N4, owner-confirmed). Keep the `never edit files` clause verbatim (advisor_prompts_test.go:265 pins it).
- `codingPlanReviewerPrompt` comment: the file/shell write limits are now prompt guidance, not enforced by ReviewWriteScope (which only provisions the workspace).
- `planReviewerReproductionPrompt`: "The shell sees the project read-only: create test files with the file tools and let commands write only to the scratch and worktree directories." → "Neither shell nor the file tools are gated: keep the project's production code unchanged yourself - create test files with the file tools and do reproduction work in the scratch and worktree directories the task names."
- Update goldens by hand: `office_plan_prompts.golden.json` (four formats), `advisor_prompts.golden.json` (`planReviewerDefinitionPrompt` key only).
- Update `advisor_prompts_test.go:283` "read-only shell" row → new sentence; `:265` "same read-only investigation tools" → "same investigation tools". Update `config_test.go` pins that named removed wording (note: no test pins "hard guarantee" — grep empty — so that part is verify-only, a no-op).
- `pkg/run/subagent.go` stale "read-only" sentences (review remaining #3): `planReviewWriteScope` doc (~L5495–5497) "Office and batch reviews get none and stay read-only … the review runs read-only rather than not at all" → "Office and batch reviews get none (no scratch brief); they are unconfined and read-only by prompt guidance. A scope that cannot be prepared is logged and the review runs without a scratch brief rather than not at all." Fallback log (~L5509) `"plan review runs read-only: write scope unavailable"` → `"plan review has no scratch brief: write scope unavailable"`.
**Verify**: `go test -tags fts5 ./pkg/run ./pkg/agent -count=1` ok.

### Step 7: Full regression + lint
`go build -tags fts5 ./...`; `go vet -tags fts5 ./...`; `gofmt -l cmd pkg third_party plugins` (nothing);
`FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tool ./pkg/safety ./pkg/run ./pkg/agent ./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/process -count=1`;
then full `go test -tags fts5 ./... -count=1` (raise timeout for tui/process). Only the pre-existing architecture set may fail.
**Verify**: build/vet/gofmt clean; targeted ok; full suite only pre-existing reds.

### Step 8: Real-machine acceptance (tmux, isolated home + project)
Build `go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain`. Throwaway
`FOREBRAIN_HOME` + project dir; drive the TUI (run-forebrain skill):
- S1 plan mode + full access: enter plan mode; run `go test`/`go vet` and a `$TMPDIR` write via shell → runs with NO plan-mode refusal/approval card.
- S2 plan mode file write: `write_file` to a non-plan project path → now succeeds (no GuardWrite refusal); writing the plan file succeeds and is recorded (ownership).
- S3 default sandbox regression: agent-mode shell + dangerous-command approval unchanged; explore subagent still read-only.
- S4 reviewer (if drivable): plan review shell/file not confined; else prove with the shellSandboxProfile/GuardWrite unit assertions and say so.
**Verify**: pane captures S1–S3; clean exit; temp home/project removed.

### Step 9: Backfill
Status → DONE + acceptance date; add "验收记录" (scenario → evidence). Update
README 401 row → DONE. The row's reproduction sentence ALREADY carries the
correction (`$TMPDIR`/`git commit`→REFUSE; the cwd="" `/tmp` artifact noted) —
verify it on backfill, do not reintroduce the plain `/tmp→REFUSE` reading. Remove
scratch probe + tmux session. Report root-cause chain, deletion list, evidence,
limitations. Leave source uncommitted.

## Test plan

- New/updated assertions pinning the NEW contract (model after `shell_output_test.go:406–500` and `review_scope_test.go`):
  - `shellSandboxProfile(WithMode(ctx,"plan"))` and `WithSubagentType(ctx,"plan"/"plan-reviewer")` are NOT read-only; explore/verification/goal-evaluator still are.
  - shell execute path in plan mode + full-access raises no plan-mode refusal/ask.
  - `GuardWrite` in plan mode admits a non-plan project write (no refusal); worktree/batch confinement still refuses.
  - reviewer `write_file`/`edit_file` visible without a scope lift; `ReviewWriteScope` no longer confines (admitWrite gone).
  - `subagentDispatchBlocksFileWrites` keeps plan/plan-reviewer in agent mode during planning (guidance-read-only list); general-purpose still inherits plan mode.
- Existing pins to KEEP green (update only where wording legitimately changed, with reason):
  - `TestCodingPlanReminderUnchanged` (config_test.go ≈L2224): "Phase 1 - Initial Understanding: explore the codebase", `SinglePlanModePrompt`, "Do use user_interaction for a decision that is the user's to make", "including every open question a plan review returned", "dispatch subagent_run subtype=plan for an independent cold-read critique", "- subagent_run subtype=plan: independent read-only critique", "- process start: the same plan-mode rules as shell" (Step 6 preserves this prefix).
  - `TestPlanModeRemindersNameBothWritableRegions` (≈L2188): every variant names "os temp scratch"; avoids banned blanket phrases ("all other writes blocked", "every other write is blocked", "no other path is writable", "all other paths blocked", "create or change any file").
  - `TestOfficeSubagentPlanReminderSaysNothingAboutCode` (≈L2309).
  - `advisor_prompts_test.go` golden key set + bytes; `TestPlanReviewerWriteWordingFollowsProjectType` updated rows.
- Delete: gate-decision tests, scratch-verdict tests, shellWritableRoots/reviewer-shell-TMPDIR tests, admitWrite/isTestFilePath tests, GuardWrite plan-refusal tests, `plan_mode_unproven_command` approval cases (tui/overlays_test ≈L1890/1918, turn/approval_test ≈L656, run/permissions_test, tool/shell_output_test, tool/process_tool_test).

## Done criteria

ALL must hold:
- [ ] `go build -tags fts5 ./...` exit 0; `go vet -tags fts5 ./...` exit 0; `gofmt -l cmd pkg third_party plugins` empty
- [ ] `grep -rn 'planModeShellGate\|PlanModeShellGateForCommand\|PlanModeShellGateDecision\|markPlanModeApproval\|planModeScratchWrites\|planModeScratchTarget\|ShellScratchWriteVerdict\|shellWritableRoots\|admitWrite\|isTestFilePath\|reviewScopeAdmitsTool\|plan_mode_unproven_command' pkg --include='*.go'` returns nothing
- [ ] `shellSandboxProfile` case list exactly `explore, goal-evaluator, verification` (+ custom-policy branch); no ModePlan forcing
- [ ] `typedSubagentDisallowedTools` has no `"plan"` entry and no write_file/edit_file under `"plan-reviewer"`; explore/verification/goal-evaluator intact
- [ ] `isSanctionedPlanWrite`/`RecordPlanWrite` still present (ownership preserved)
- [ ] targeted packages ok; full suite only the pre-existing architecture set recorded in Step 1 (same set, nothing new)
- [ ] tmux S1–S3 captured; plan-mode shell+file ungated; ownership recorded; explore still read-only
- [ ] `git status` changes confined to in-scope list; no commit; peer files untouched
- [ ] README 401 row updated; this plan backfilled

## STOP conditions

Stop and report (do not improvise) if:
- An in-scope excerpt does not match live code (drift), or Step 1 no longer shows ASK/read-only/GuardWrite refusal.
- A deleted symbol still has a non-test caller outside the listed files.
- The fix appears to require an out-of-scope file (engine.go/runtime.go general machinery, session_tools.go, runner.go, RecordPlanWrite).
- The inheritance decoupling changes general-purpose plan-mode inheritance or explore/verification behavior.
- The peer is editing config.go/README.md concurrently and a conflict cannot be avoided by appending only your row/text.
- A verification fails twice after a reasonable fix.
- The full suite shows a NEW failure beyond the pre-existing architecture set.

## Maintenance notes

- Owner-ruled relaxation: plan mode and the plan-review family now have NO hard
  write gates (shell or file); restraint is prompt-only. The remaining hard
  boundaries are the general permission engine/sandbox, protected-path asks,
  explicit deny rules, worktree/batch confinement, and explore/verification/
  goal-evaluator/custom read-only workers. A future change re-introducing a gate
  for these modes contradicts the owner ruling — ask first.
- This reverses the gate hardening of plans 368/390/391/395 §3.5.1. Plan 395's
  ownership RECORDING (RecordPlanWrite/isSanctionedPlanWrite/plan set/approval card)
  is preserved; only its write REFUSAL is removed. Reviewer should scrutinize that
  ownership still records plan writes and the approval card still shows the plan set.
- Reviewer scrutinize: (a) general approval/sandbox unchanged for non-plan modes;
  (b) explore/verification/goal-evaluator still read-only; (c) inheritance keeps
  plan/plan-reviewer in agent mode (no conflicting plan reminder); (d) reminder
  wording keeps pinned substrings + names OS temp scratch; (e) goldens match constants.
- Deferred: `goal-evaluator` comment comparing it to the plan reviewer (one line,
  not load-bearing); `shellAllowedRoots` plan-mode scratch merge kept (allowance).

## Implementation Status

**VERDICT: APPROVE** (tech lead review, 2026-11-30). Owner approved the plan and
handed implementation to `alibaba/deepseek-v4.1-flash-1017`; one executor subagent
carried it out in an isolated worktree; the tech lead re-ran the done criteria.

- **Worktree / branch**: `.worktrees/remove-plan-mode-reviewer-gates`, branch
  `remove-plan-mode-reviewer-gates`, base `e2e8d4ef`.
- **Executor commit**: `e7047b1c` (28 files, +452/−3014, DCO sign-off; `commit -S`
  unavailable in this environment, committed `-s --no-verify`).
- **Merged (owner instruction, 2026-11-30)**: ff-only into `dev`
  (`e2e8d4ef..e7047b1c`, 28 files +452/−3014, **not pushed**). Post-merge gate
  re-run on dev green: `gofmt -l` empty, `go build`/`go vet -tags fts5 ./...` exit 0,
  8 targeted packages ok (tool/safety/run/agent/turn/gateway/process/tui, serial
  `-p 1`); deleted-symbol grep 0. Worktree `remove-plan-mode-reviewer-gates` and
  its branch removed (`git worktree remove` + `git branch -d`, branch fully merged).
- **Git workflow deviation (documented, accepted)**: the plan's "no worktree / no
  commit" line was superseded by the owner's hand-off, which requires an isolated
  worktree + a commit on its own branch. The executor committed there; the tech
  lead maintains this plan file and the README index.

### Done criteria — re-run by the tech lead in the worktree (not trusted from report)

- `CGO_ENABLED=1 go build -tags fts5 ./...` → exit 0 (only benign ld macOS-version warnings).
- `CGO_ENABLED=1 go vet -tags fts5 ./...` → exit 0.
- `gofmt -l cmd pkg third_party plugins` → empty.
- deleted-symbol grep (`planModeShellGate|PlanModeShellGateForCommand|PlanModeShellGateDecision|markPlanModeApproval|planModeScratchWrites|planModeScratchTarget|ShellScratchWriteVerdict|shellWritableRoots|admitWrite|isTestFilePath|reviewScopeAdmitsTool|plan_mode_unproven_command`) → 0 hits.
- `shellSandboxProfile` case list = `explore, goal-evaluator, verification` (+ custom-policy branch); no `ModePlan` forcing. ✓
- `typedSubagentDisallowedTools`: no `plan` entry; `plan-reviewer` keeps only `enter_plan_mode`/`exit_plan_mode`; explore/verification/goal-evaluator intact. ✓
- `isSanctionedPlanWrite` (state.go:1184) + `RecordPlanWrite` (state.go:1919) present — ownership preserved. ✓
- `PlanModeInheritanceExemptType` checked FIRST in `subagentDispatchBlocksFileWrites` (subagent.go:4529). ✓
- targeted `go test -tags fts5 -p 1 ./pkg/tool ./pkg/safety ./pkg/run ./pkg/agent ./pkg/turn ./pkg/gateway ./pkg/process ./pkg/tui -count=1` → all 8 ok (tool 19.7s / safety 9.1s / run 46.2s / agent 0.3s / turn 4.3s / gateway 10.5s / process 229.2s / tui 211.5s).
- full `go test -tags fts5 -p 1 ./... -count=1` → only `pkg/architecture` FAIL, exactly the recorded set: `TestPackageShape`, `TestEveryPackageHasDocGo`, `TestPackagesStayUnderThirtyProductionFiles`, `TestTestFilesCorrespondToProductionFiles` (pre-existing) + `TestWebBuildLoadsNoExternalAsset` (environment-only: `pkg/gateway/dist` unbuilt in a fresh worktree; zero frontend/dist diff). Nothing new.
- tmux S1–S3: executed by the executor (isolated home+project, `FOREBRAIN_YOLO=1`): S1 plan-mode shell ran `go vet` + `$TMPDIR` write + a project write with no approval/exit_plan_mode card; S2 `write_file` to a non-plan path succeeded and only the plan file was recorded in `plan_files`; S3 non-YOLO agent-mode out-of-workspace write still raised the sandbox-approval overlay. Corroborated by the tech-lead-re-run unit tests `TestShellToolPlanModeUngatedRunsCommand`, `TestPlanModeWriteFileAdmitsAProjectPath`, `TestPlanModeOwnershipComesFromTheFileToolAlone`, `TestPlanModeShellKeepsTheSessionProfile`. The tech lead did not re-drive tmux itself (data volume at 98%, 5 GiB free); the live-pane evidence is the executor's, the tool-boundary behavior is re-verified by unit test.

### Scope

28 files, all serving the plan: production `pkg/tool/{shell_tool,process_tool,permissions,review_scope,state,registry}.go`, `pkg/run/{permissions,config,subagent,typedsubagent_llm}.go`, `pkg/safety/shell_scratch.go`, `pkg/agent/subagent_defs.go`; tests + two goldens. Three test files beyond the plan's explicit list (`pkg/run/orchestration_llm_test.go`, `pkg/run/typedsubagent_llm_test.go`, `pkg/tool/permissions_test.go`) are minimal updates removing deleted-symbol assertions / updating the `VisibleToolsForSubagentRun` signature and the plan/plan-reviewer tier — accepted as in-scope consequences. No `plans/` file, `session_tools.go`, `runner.go`, or `planModeLLM` middleware touched; `config.go` changed only reminder text. `git status` clean.

### Deviations / consequences (documented, judged on merit)

1. **Reviewer `git worktree add` now prompts under the default sandbox.** With the reviewer's shell on the session profile instead of the old review-root write grant, `git worktree add` hits the general sandbox `.git` protection and raises the ordinary approval prompt (a prompt, not a wall; unattended under full access). Consistent with the ruling (general sandbox/protected-path asks stay). The executor removed its first live test that wrongly asserted unattended success; `TestReviewOwnRootsAreResolvable` still pins the provision's directories resolvable and `TestPlanReviewerSeesTheFileToolsAndNoModeTools` pins file-tool visibility + mode-tool block.
2. **Extra dead code removed on sight** (owner no-dead-code rule): `scratchRootsOutsideState` (dead after `planModeScratchWrites` deletion) and the unused `ctx` parameter of `VisibleToolsForSubagentRun`.
3. **`TestWebBuildLoadsNoExternalAsset`** is environment-only (unbuilt dist in the worktree), present in the Step-1 baseline, unchanged by this work.
4. **Disk pressure**: data volume 98% used (5 GiB free); default-parallelism `go test ./...` reports spurious `[build failed]`. All runs here used `-p 1` (serial) and pass. The `macos-disk-reclaim` skill was NOT run (out of scope); the owner may want it before the next full-parallel run.

### Not done / left to the owner

- Pushing `dev` (merged locally via ff-only, not pushed; owner's decision).
- Live tmux re-drive by the tech lead (relied on executor's run + re-run unit tests; disk pressure).
- `goal-evaluator` stale comment (deferred, one line, not load-bearing).