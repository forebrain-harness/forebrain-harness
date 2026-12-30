# Plan 648: Remove the worktree when a subagent dispatch fails after creating it

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row for this plan; do not edit the index unless told to.
>
> **Drift check (run first)**: `git diff --stat 8f398631 -- pkg/run/subagent.go pkg/tool/git_worktrees.go pkg/run/subagent_test.go pkg/tool/git_worktrees_test.go`
> and `git status --porcelain -- pkg/run/subagent.go pkg/tool/git_worktrees.go pkg/run/subagent_test.go pkg/tool/git_worktrees_test.go`.
> On a content mismatch with the "Current state" excerpts, STOP. Moved line
> numbers alone are not a mismatch.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `8f398631`, 2026-12-29

## Why this matters

A subagent dispatch with a `worktree` argument creates the git worktree (and a
branch of the same name) early in `prepareSubagentExecutionResolved`, before the
child run row, the subagent-type resolution, and the worker-session birth. Each
of those later steps can fail and return an error — but none of them removes the
worktree it just created. The result is an orphan worktree plus branch that no
ledger record or roster row references: `CreateWorktree` refuses an existing
name ("pick another name"), so the chosen name is permanently unusable for
future dispatches, and disk accumulates one orphan per failed attempt. The
tree is removed only on paths where nothing ever ran in it (it was created by
this same call), so no user work can be lost.

## Current state

Files (roles):

- `pkg/run/subagent.go` — `prepareSubagentExecutionResolved` creates the worktree
  (line 2173) inside `if name := strings.TrimSpace(d.worktree); name != "" {…}`
  (2169–2178); later error returns at 2194/2197 (child run row), 2256–2257
  (type resolution), 2435–2436 (worker-session birth). `worktreeDir := ""` is
  declared at function scope (2168). The success handoff sets `handedOver = true`
  at 2441, immediately before the single success return (2442).
- `pkg/tool/git_worktrees.go` — `CreateWorktree` (line 103) creates the worktree
  with `git worktree add -b <name> <dir> HEAD`; refuses an existing name
  (114–115). Helpers: `MainWorktreeRoot` (43), `WorktreesDirName` (28),
  `worktreeNamePattern` (93), `worktreeCreateTimeout = 60*time.Second` (87,
  UNEXPORTED, package `tool`), `shellDiffRun`, `shellDiffDiscoveryEnv`. There is
  no removal helper anywhere in non-test `pkg/`.
- `pkg/run/subagent_test.go` — `newDispatchFactory` (79), `subagentWorktreeRepo`
  (9316), `TestDispatchSubagentCreatesAndRunsInItsWorktree` (9337) are the
  worktree-dispatch test patterns. `pkg/agent/subagent_defs.go:161`
  `ResolvePublicSubtype` errors on an unknown subtype.

Excerpts as they exist today:

`pkg/run/subagent.go:2168-2178` — creation, ownership begins (note `name` is
block-scoped inside the `if`):
```go
worktreeDir := ""
if name := strings.TrimSpace(d.worktree); name != "" {
	if tool.TaskWorkspaceFromContext(baseCtx) != "" {
		return preparedSubagent{}, fmt.Errorf("a worktree dispatch needs an interactive session")
	}
	dir, err := tool.CreateWorktree(baseCtx, fac.projectRoot(), name)
	if err != nil {
		return preparedSubagent{}, err
	}
	worktreeDir = dir
}
```

`pkg/run/subagent.go:2253-2258` — a later failure that does not clean up:
```go
if t := resolvedSubagentType; t != "" {
	def, derr := d.resolve(t)
	if derr != nil {
		cancel()
		return preparedSubagent{}, derr
	}
```

`pkg/run/subagent.go:2434-2437` — another such failure:
```go
if err := ensureSubagentSession(baseCtx, fac, entry); err != nil {
	cancel()
	return preparedSubagent{}, fmt.Errorf("persist subagent session: %w", err)
}
```

`pkg/run/subagent.go:2294-2307` and `:2441` — the handoff pattern to mirror:
```go
var handedOver bool
defer func() {
	if handedOver {
		return
	}
	if q, _, ok := own.Control.Queue(childRunID); ok {
		q.Detach()
	}
	detach()
}()
...
handedOver = true   // line 2441, immediately before the success return
```

Conventions: git operations go through `shellDiffRun` with a timeout and
`shellDiffDiscoveryEnv()` (both unexported in `pkg/tool` — use them only inside
`RemoveWorktree`, which lives in `pkg/tool`). Errors are logged with `slog`
(imported at subagent.go:9) and returned, not panicked. Worktrees live at
`.worktrees/<name>` under the main worktree; removal is `git worktree remove
--force` then delete the branch. Go `-run` uses RE2 — anchor with `^`.

## Commands you will need

Run every `go` command in the worktree shell AFTER the bootstrap (see Git
workflow) and with `PKG_CONFIG_PATH` exported.

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | exit 0 |
| Worktree helper tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^(TestRemoveWorktree|TestCreateWorktree)' -count=1 -v` | ok; expected `--- PASS` for the new + existing cases |
| Dispatch cleanup test | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSubagentDispatchFailureRemovesWorktree$' -count=1 -v` | ok; 1 `--- PASS` |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` | exit 0 |
| Format | `gofmt -l pkg/run/subagent.go pkg/tool/git_worktrees.go pkg/run/subagent_test.go pkg/tool/git_worktrees_test.go` | prints nothing |

NOTE: `pkg/run` has 5 pre-existing environment test failures unrelated to this
plan (`TestActionHookRecordsTheRequestingSubagentOnTheAction`,
`TestAdoptedReminderCompactionUnique`, `TestEditInsideAnotherPrimaryWorkspaceStaysRefused`,
`TestEditOutsideWorkspaceAppliesAfterApproval`,
`TestEditOutsideWorkspaceFromSubagentAsksForApproval`), all in
`orchestration_llm_test.go`. None matches `^TestSubagent…`, so the focused gate
avoids them. If you run the whole `pkg/run` package, compare the failure NAME set
to that baseline (SAME-SET) rather than expecting zero failures.

## Scope

**In scope** (the only files you should modify):
- `pkg/run/subagent.go` (only `prepareSubagentExecutionResolved` + one new local const)
- `pkg/tool/git_worktrees.go` (add `RemoveWorktree`)
- `pkg/tool/git_worktrees_test.go` (add a `RemoveWorktree` case)
- `pkg/run/subagent_test.go` (add the dispatch-failure cleanup case)

**Out of scope** (do NOT touch):
- `CreateWorktree` — unchanged.
- The success path / `handedOver` controller-and-queue handoff — do not alter it;
  only add the parallel worktree-ownership flag cleared at the same line (2441).
- The 5 known environment-failing tests — not this plan's concern.
- Any other dispatch path that does not create a worktree.

## Git workflow

- Worktree `.worktrees/648-orphan-worktree-cleanup` under the project's main
  worktree, created from HEAD by the dispatch; never push or merge into the
  user's branch.
- **Bootstrap the worktree first**: `pkg/run`→`pkg/tool`→`pkg/pdf` (cgo go-pdfium
  via pkg-config) and `pkg/llm`→`hftok` (cgo libtokenizers). A fresh worktree
  lacks the gitignored `third_party/*` (.gitignore:15/19) and `pkg/gateway/dist`
  (.gitignore:43). From the main worktree, symlink `third_party/libtokenizers`,
  `third_party/pdfium`, `third_party/silk` into the worktree (or run the
  `scripts/fetch-*.sh`), and COPY `pkg/gateway/dist` (go:embed `all:dist` does
  not follow symlinks). Then export `PKG_CONFIG_PATH` as in
  Commands. Without this, every `go test`/`go vet` fails in the cgo step.
- Commit per logical unit; conventional style (`fix(run): remove the worktree when a dispatch fails after creating it`),
  `Signed-off-by` (DCO) + `Executed-by:` display model name.

## Steps

### Step 1: Add tool.RemoveWorktree

In `pkg/tool/git_worktrees.go`, add `RemoveWorktree(ctx context.Context, projectRoot, name string) error`
mirroring `CreateWorktree`'s helpers (all in package `tool`): validate `name`
with `worktreeNamePattern`, resolve `mainRoot := MainWorktreeRoot(ctx, projectRoot)`,
compute `dir := filepath.Join(mainRoot, WorktreesDirName, name)`, then run
`git -C mainRoot worktree remove --force dir` and `git -C mainRoot branch -D name`
via `shellDiffRun(ctx, shellDiffDiscoveryEnv(), worktreeCreateTimeout, nil, …)`.
Treat "already gone" as success (best-effort idempotent cleanup); return other
errors.

**Verify**: add `TestRemoveWorktree` in `pkg/tool/git_worktrees_test.go` (create a
worktree in a temp git repo via `CreateWorktree`, remove it, assert the directory
is gone and the branch is deleted; a second remove is a no-op).
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^TestRemoveWorktree$' -count=1 -v` → ok, 1 `--- PASS`.

### Step 2: Red regression test — a failed dispatch leaves an orphan

In `pkg/run/subagent_test.go`, add `TestSubagentDispatchFailureRemovesWorktree`,
modeled on `TestDispatchSubagentCreatesAndRunsInItsWorktree` (9337) with
`subagentWorktreeRepo` (9316) and `newDispatchFactory` (79). Force a
post-creation failure that IS reachable: set the dispatch's
`resolve: agent.ResolvePublicSubtype` and an UNKNOWN `subagent_type` — `startSubagent`
(4766) does not pre-validate the subtype, so `prepareSubagentExecutionResolved`
creates the worktree (2173) and then `d.resolve` fails at 2254, returning at
2257. Assert the dispatch returns an error AND the worktree directory under
`.worktrees/<name>` no longer exists AND the branch is gone. **Before the fix the
worktree remains** (red).

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSubagentDispatchFailureRemovesWorktree$' -count=1 -v` → FAIL (orphan worktree remains), confirming the bug reproduces.

### Step 3: Clean up the worktree on every error return after creation

In `pkg/run/subagent.go`:
1. Add a package-local bound near the other run constants:
   `const worktreeCleanupTimeout = 60 * time.Second` (do NOT reference
   `tool.worktreeCreateTimeout` — it is unexported in package `tool`).
2. At FUNCTION scope, beside `worktreeDir := ""` (2168), declare
   `worktreeName := ""` and `worktreeOwned := false`. Inside the existing
   `if name := …; name != "" {…}` block, after `worktreeDir = dir` (2177), set
   `worktreeName = name` and `worktreeOwned = true`. (Hoisting the name and the
   flag to function scope is required: the success handoff at 2441 is outside
   the `if` block, so a block-scoped flag could not be cleared there.)
3. Register the cleanup defer AFTER the `if` block (after line 2178), so it
   covers every later error return (2194/2197, 2256–2257, 2435–2436):
```go
defer func() {
	if !worktreeOwned || worktreeDir == "" {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), worktreeCleanupTimeout)
	defer cancel()
	if rmErr := tool.RemoveWorktree(cleanupCtx, fac.projectRoot(), worktreeName); rmErr != nil {
		slog.Warn("remove orphan worktree after failed subagent dispatch", "worktree", worktreeDir, "err", rmErr)
	}
}()
```
   `context.WithoutCancel(baseCtx)` keeps the cleanup alive even if the dispatch
   context is cancelled (the error paths call `cancel()` on the derived `cctx`,
   and the caller may cancel `baseCtx` when the turn ends); the timeout bounds it
   so a wedged git cannot hang shutdown.
4. At the success handoff (line 2441, beside `handedOver = true`), set
   `worktreeOwned = false` so a successful dispatch keeps its worktree.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSubagentDispatchFailureRemovesWorktree$' -count=1 -v` → PASS (1 `--- PASS`).

### Step 4: Gates

**Verify**:
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^(TestRemoveWorktree|TestCreateWorktree)' -count=1 -v` → ok
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestDispatchSubagent' -count=1 -v` → ok (the existing worktree-dispatch success test still keeps its worktree)
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` → exit 0
- `gofmt -l pkg/run/subagent.go pkg/tool/git_worktrees.go pkg/run/subagent_test.go pkg/tool/git_worktrees_test.go` → prints nothing

## Test plan

- `TestRemoveWorktree` in `pkg/tool/git_worktrees_test.go`: create→remove→gone,
  branch deleted, idempotent second remove.
- `TestSubagentDispatchFailureRemovesWorktree` in `pkg/run/subagent_test.go`:
  unknown subtype + `resolve: agent.ResolvePublicSubtype` → error returned,
  worktree dir + branch removed. Model on 9337/9316/79.
- Regression: `TestDispatchSubagentCreatesAndRunsInItsWorktree` (success keeps its
  worktree) stays green.
- Verification: focused commands in Steps 1/3 pass with the expected PASS counts.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] The Step 2 test failed before Step 3 and passes after (reproduce-then-fix proven).
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^TestRemoveWorktree$' -count=1` exits 0 (1 PASS).
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSubagentDispatchFailureRemovesWorktree$' -count=1` exits 0 (1 PASS).
- [ ] `TestDispatchSubagentCreatesAndRunsInItsWorktree` still passes (success keeps its worktree).
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` exits 0.
- [ ] `gofmt -l` on the four in-scope files prints nothing.
- [ ] `git status --porcelain -- pkg/run pkg/tool` shows only the four in-scope files (untracked sibling `plans/64x-*.md` from parallel sessions are expected, not a violation).
- [ ] The `plans/README.md` index row for this plan exists and reflects the final status (advisor maintains the index).

## STOP conditions

Stop and report back (do not improvise) if:

- The code at the locations in "Current state" doesn't match the excerpts.
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file.
- You discover a worktree cleanup already exists on these error paths
  (assumption false) — report its location.
- The Step 2 test passes BEFORE Step 3 (the unknown-subtype failure did not reach
  a post-creation return) — report; verify `resolve: agent.ResolvePublicSubtype`
  is set and the subtype is unknown.

## Maintenance notes

- The cleanup is best-effort and logged: a removal failure must not mask the
  original dispatch error. The worktree name stays unusable only if removal itself
  fails (e.g. git locked) — that is surfaced in the log.
- Reviewer should scrutinize: `worktreeName`/`worktreeOwned` are at FUNCTION scope
  (cleared at 2441 outside the `if` block); `context.WithoutCancel` + a
  pkg/run-local timeout (the dispatch context may be cancelled, and
  `tool.worktreeCreateTimeout` is unexported); a running subagent's tree is never
  removed.
- This mirrors the `handedOver` controller/queue handoff; keep the two flags
  cleared at the same line (2441) so ownership semantics stay consistent.

## Review notes

- Independent cold review (plan reviewer, baseline 8f398631): round 1 REVISE
  (F1 MAJOR `tool.worktreeCreateTimeout` unexported → pkg/run-local const,
  F2 MAJOR worktree cgo bootstrap, F3 MAJOR `worktreeOwned`/`name` must be
  function-scoped and the defer registered after the if-block, cleared at 2441,
  F4 MINOR scoped status / index, F5 MINOR `^`-anchored -run + PASS counts).
  All five folded in. Reviewer confirmed the red test IS reachable (startSubagent
  4766 does not pre-validate subtype; ResolvePublicSubtype errors at 2254 after
  creation) and the success handoff is at 2441.

## Implementation Status

- **Verdict**: APPROVE（执行阶段 0 修订轮；执行器 `qoqo/Kimi-K3.2-Flash`）
- **Executor worktree / branch**: `.worktrees/648-orphan-worktree-cleanup`（已随合入清理）
- **Commits / merge**: 原提交 `562cc059` rebase 到 `dev` `80b726ff` 后为 `9ba604e4`；rebase 前后 `git diff` 经 `cmp` 逐字节一致，`--ff-only` 落 `dev` `9ba604e4`。`check-commit-message.sh` 通过。
- **Documented deviations accepted**: `RemoveWorktree` 的幂等判断不依赖本地化 git stderr——`worktree remove` 失败仅当 `ctx.Err()==nil` 且 `os.Lstat(dir)` 确认路径不存在时忽略（`Lstat` 还防悬空 symlink 误判），`branch -D` 失败仅当 `show-ref --verify` 确认 ref 已不存在时忽略；测试额外断言 git `worktree list` 不再列出、删除后同名可重建、非法名/非 git 目录报错。全部仍在 4 个 in-scope 文件内，且 `CreateWorktree` 与 `handedOver` 语义未改。
- **Advisor verification (own runs)**: `TestRemoveWorktree`、`TestCreateWorktree`+`TestRemoveWorktree` 组、`TestSubagentDispatchFailureRemovesWorktree`、`^TestDispatchSubagent` 组全 PASS，`go vet ./pkg/run ./pkg/tool` exit 0、`gofmt -l` 空、scope 恰好 4 文件；一次性 detached worktree 中令清理 defer 提前返回，新派发失败测试如期 FAIL（孤儿目录残留），临时 worktree 已删除。按计划的 focused-gate 指引未跑整个 `pkg/run` 包（避开计划已列的 5 个环境失败用例）。